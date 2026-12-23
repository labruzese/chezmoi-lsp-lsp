package proxy

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// Timing of the checker.
var (
	checkDebounce = 300 * time.Millisecond // after the last edit
	settleTime    = 250 * time.Millisecond // after a publish, for more to come
	silentTime    = 10 * time.Second       // give up on a server that never publishes
	startTimeout  = 60 * time.Second       // initialisation and workspace loading
)

// checkJob asks for the diagnostics of every variant of a snapshot.
type checkJob struct {
	snap  *snapshot
	views []*tmpl.View
	due   time.Time
}

// checkResult holds the raw diagnostics per view; nil means unknown.
type checkResult struct {
	job         *checkJob
	diagnostics [][]any
}

// checker runs a second copy of the wrapped server to which it shows one
// variant of a file at a time. It has its own goroutine.
type checker struct {
	command []string
	stderr  io.Writer
	// init holds the client's initialize params.
	init json.RawMessage
	// forward passes a request of the server on to the client.
	forward func(*jsonrpc.Message)
	// report delivers a result, failed the end of the checker.
	report func(checkResult)
	failed func(error)
	// stopped is called when the checker's process is gone.
	stopped func()

	mu     sync.Mutex
	jobs   map[string]*checkJob // by document URI
	extra  []*jsonrpc.Message   // configuration notifications to pass on
	wake   chan struct{}
	quit   chan struct{}
	closed sync.Once

	// Owned by the goroutine.
	proc      *process
	messages  chan *jsonrpc.Message
	nextID    int
	version   int
	noPull    bool // textDocument/diagnostic is not implemented
	versioned bool // publishes carry a version
}

func (c *checker) start() {
	c.jobs = map[string]*checkJob{}
	c.wake = make(chan struct{}, 1)
	c.quit = make(chan struct{})
	c.messages = make(chan *jsonrpc.Message, 64)
	go c.run()
}

func (c *checker) stop() { c.closed.Do(func() { close(c.quit) }) }

func (c *checker) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *checker) submit(j *checkJob) {
	j.due = time.Now().Add(checkDebounce)
	c.mu.Lock()
	c.jobs[j.snap.uri] = j
	c.mu.Unlock()
	c.signal()
}

func (c *checker) cancel(uri string) {
	c.mu.Lock()
	delete(c.jobs, uri)
	c.mu.Unlock()
}

// notify passes a notification such as didChangeConfiguration on.
func (c *checker) notify(m *jsonrpc.Message) {
	c.mu.Lock()
	c.extra = append(c.extra, m)
	c.mu.Unlock()
	c.signal()
}

// respond delivers the client's answer to a forwarded request.
func (c *checker) respond(m *jsonrpc.Message) {
	c.notify(m)
}

type checkerError struct{ msg string }

func (e checkerError) Error() string { return e.msg }

func (c *checker) run() {
	err := c.loop()
	if c.proc != nil {
		c.proc.send(jsonrpc.Request(json.RawMessage(`"shutdown"`), "shutdown", nil))
		c.proc.send(jsonrpc.Notification("exit", nil))
		go func() { // keep draining so the server can exit
			for range c.messages {
			}
		}()
		c.proc.stop(exitGrace)
	}
	c.stopped()
	if err != nil {
		c.failed(err)
	}
}

func (c *checker) loop() error {
	for {
		job, wait := c.next()
		if job == nil {
			if _, err := c.pump(wait); err != nil {
				return err
			}
			if c.stopping() {
				return nil
			}
			continue
		}
		if c.proc == nil {
			if err := c.launch(); err != nil {
				return err
			}
			if c.stopping() {
				return nil
			}
		}
		result, err := c.check(job)
		if err != nil {
			return err
		}
		if c.stopping() {
			return nil
		}
		if result != nil {
			c.mu.Lock()
			if c.jobs[job.snap.uri] == job {
				delete(c.jobs, job.snap.uri)
			}
			c.mu.Unlock()
			c.report(*result)
		}
	}
}

func (c *checker) stopping() bool {
	select {
	case <-c.quit:
		return true
	default:
		return false
	}
}

// next returns a job that is due, or how long to wait for one.
func (c *checker) next() (*checkJob, time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	wait := time.Hour
	for _, j := range c.jobs {
		d := time.Until(j.due)
		if d <= 0 {
			return j, 0
		}
		wait = min(wait, d)
	}
	return nil, wait
}

func (c *checker) superseded(j *checkJob) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.jobs[j.snap.uri] != j
}

// pump waits for the next message that is of interest to the caller, handling
// requests of the server on the way. It returns nil after the timeout, or when
// woken up.
func (c *checker) pump(timeout time.Duration) (*jsonrpc.Message, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		c.flush()
		select {
		case m, ok := <-c.messages:
			if !ok {
				return nil, checkerError{"the second copy of the server exited"}
			}
			if m.IsRequest() {
				c.answer(m)
				continue
			}
			return m, nil
		case <-c.wake:
			c.flush()
			return nil, nil
		case <-timer.C:
			return nil, nil
		case <-c.quit:
			return nil, nil
		}
	}
}

func (c *checker) flush() {
	if c.proc == nil {
		return
	}
	c.mu.Lock()
	extra := c.extra
	c.extra = nil
	c.mu.Unlock()
	for _, m := range extra {
		c.proc.send(m)
	}
}

// answer responds to a request of the server. Only questions about the
// configuration reach the client; everything else is none of its business.
func (c *checker) answer(m *jsonrpc.Message) {
	switch m.Method {
	case "workspace/configuration", "workspace/workspaceFolders":
		c.forward(m)
	case "workspace/applyEdit":
		c.proc.send(jsonrpc.Response(m.ID, object{"applied": false}))
	default:
		c.proc.send(jsonrpc.Response(m.ID, nil))
	}
}

// wait pumps until f accepts a message or the deadline passes. abort is
// polled whenever the checker is woken up.
func (c *checker) wait(timeout time.Duration, abort func() bool, f func(*jsonrpc.Message) bool) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 || c.stopping() || abort != nil && abort() {
			return false, nil
		}
		m, err := c.pump(left)
		if err != nil {
			return false, err
		}
		if m != nil && f(m) {
			return true, nil
		}
	}
}

func (c *checker) request(method string, params any) string {
	c.nextID++
	id := fmt.Sprintf(`"check-%d"`, c.nextID)
	c.proc.send(jsonrpc.Request(json.RawMessage(id), method, params))
	return id
}

func (c *checker) launch() error {
	messages := c.messages
	p, err := startProcess(c.command, c.stderr,
		func(m *jsonrpc.Message) { messages <- m },
		func(error) { close(messages) })
	if err != nil {
		return err
	}
	c.proc = p
	id := c.request("initialize", c.init)
	var failure *jsonrpc.Error
	ok, err := c.wait(startTimeout, nil, func(m *jsonrpc.Message) bool {
		if string(m.ID) != id {
			return false
		}
		failure = m.Error
		return true
	})
	switch {
	case err != nil:
		return err
	case failure != nil:
		return failure
	case !ok && !c.stopping():
		return checkerError{"the second copy of the server did not start"}
	}
	c.proc.send(jsonrpc.Notification("initialized", object{}))
	return nil
}

// check returns nil without an error if the job is out of date.
func (c *checker) check(j *checkJob) (*checkResult, error) {
	result := &checkResult{job: j}
	for _, view := range j.views {
		diagnostics, err := c.checkView(j, view)
		if err != nil || c.superseded(j) || c.stopping() {
			return nil, err
		}
		result.diagnostics = append(result.diagnostics, diagnostics)
	}
	return result, nil
}

func (c *checker) checkView(j *checkJob, view *tmpl.View) ([]any, error) {
	c.version++
	version := c.version
	uri := j.snap.childURI
	document := object{"uri": uri}
	// Reopening makes servers that only publish changes start afresh.
	c.proc.send(jsonrpc.Notification("textDocument/didOpen", object{"textDocument": object{
		"uri": uri, "languageId": j.snap.language, "version": version, "text": view.Text,
	}}))
	defer c.proc.send(jsonrpc.Notification("textDocument/didClose", object{"textDocument": document}))

	abort := func() bool { return c.superseded(j) }
	var published []any
	seen, blank := false, false
	// collect records publishes for this view.
	collect := func(m *jsonrpc.Message) bool {
		if m.Method != "textDocument/publishDiagnostics" {
			return false
		}
		p := asObject(decode(m.Params))
		if uriKey(asString(p["uri"])) != uriKey(uri) {
			return false
		}
		list := asList(p["diagnostics"])
		if v, ok := asInt(p["version"]); ok {
			c.versioned = true
			if v != version {
				return false
			}
		} else if len(list) == 0 {
			// This may be the server clearing the previous view.
			blank = !c.versioned
			return false
		} else if c.versioned {
			return false
		}
		if list == nil {
			list = []any{}
		}
		published, seen = list, true
		return true
	}

	if !c.noPull {
		// lua-language-server does not advertise this request, but it is the
		// only way to learn that a file is clean. A server that answers
		// "unchanged" has published its findings before.
		id := c.request("textDocument/diagnostic", object{"textDocument": document})
		var response *jsonrpc.Message
		ok, err := c.wait(startTimeout, abort, func(m *jsonrpc.Message) bool {
			collect(m)
			if string(m.ID) == id {
				response = m
				return true
			}
			return false
		})
		if err != nil || abort() || c.stopping() {
			return nil, err
		}
		if ok && response.Error == nil {
			report := asObject(decode(response.Result))
			if asString(report["kind"]) == "full" {
				if items := asList(report["items"]); len(items) > 0 || !seen {
					published = items
				}
			}
			if published == nil {
				published = []any{}
			}
			return published, nil
		}
		c.noPull = true
	}

	if !seen {
		if _, err := c.wait(silentTime, abort, func(m *jsonrpc.Message) bool { return collect(m) || blank }); err != nil {
			return nil, err
		}
	}
	for {
		quiet := settleTime
		if !seen {
			if !blank {
				return nil, nil // silence
			}
			quiet = 4 * settleTime
		}
		more, err := c.wait(quiet, abort, collect)
		if err != nil {
			return nil, err
		}
		if !more {
			break
		}
	}
	if !seen {
		return []any{}, nil
	}
	return published, nil
}

// mergeVariants combines the diagnostics of all variants. Errors count if any
// variant has them, the rest only if all variants that show the text agree: a
// variable that is unused on one machine but used on another is fine. ok is
// false if no variant could be checked.
func mergeVariants(r checkResult) (merged []any, ok bool) {
	s := r.job.snap
	type entry struct {
		diagnostic object
		start      int
		count      int
	}
	var order []string
	entries := map[string]*entry{}
	for i, list := range r.diagnostics {
		if list == nil {
			continue
		}
		ok = true
		inView := map[string]bool{}
		for _, v := range list {
			d := asObject(v)
			if !s.keepDiagnostic(r.job.views[i], d) {
				continue
			}
			key := string(jsonrpc.Marshal([]any{d["range"], d["code"], d["message"], d["severity"]}))
			if inView[key] {
				continue
			}
			inView[key] = true
			if entries[key] == nil {
				rng, _ := asRange(d["range"])
				entries[key] = &entry{diagnostic: d, start: s.doc.Lines.Offset(rng.Start)}
				order = append(order, key)
			}
			entries[key].count++
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return entries[order[i]].start < entries[order[j]].start })
	merged = []any{}
	for _, key := range order {
		e := entries[key]
		visible := 0
		for i, view := range r.job.views {
			if r.diagnostics[i] != nil && view.Visible(e.start) {
				visible++
			}
		}
		if severity, given := asInt(e.diagnostic["severity"]); !given || severity == 1 || e.count >= visible {
			merged = append(merged, e.diagnostic)
		}
	}
	return merged, ok
}
