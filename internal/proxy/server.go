// Package proxy sits between an editor and a language server and hides
// template actions from the latter.
package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/features"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/lang"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// Commands for workspace/executeCommand. The first argument is always the URI
// of an open template.
const (
	// PreviewCommand renders the file. The second argument may be an object
	// that maps data keys, joined with dots, to other values.
	PreviewCommand = "chezmoi-lsp-lsp.preview"
	// TargetCommand returns the path of the file that chezmoi writes.
	TargetCommand = "chezmoi-lsp-lsp.target"
	// ChoicesCommand lists the data keys that templates compare with strings.
	ChoicesCommand = "chezmoi-lsp-lsp.choices"
	// InactiveCommand lists the ranges that do not apply to this machine or,
	// with a second argument as above, to another one.
	InactiveCommand = "chezmoi-lsp-lsp.inactive"
)

// Options configure a Server.
type Options struct {
	// Command starts the wrapped server. If it is empty there are only the
	// template features.
	Command []string
	Dialect chezmoi.Dialect
	// MaxVariants limits how many combinations of branches are checked;
	// below 2 the checker is off.
	MaxVariants int
	// Chezmoi is the chezmoi binary, or empty.
	Chezmoi string
	// Zsh is the zsh binary that checks zsh templates, or empty.
	Zsh  string
	Logf func(format string, args ...any)
	// Stderr receives the wrapped server's standard error.
	Stderr io.Writer
	// Version is reported to the editor.
	Version string
}

// document is an open template file.
type document struct {
	*snapshot
	base snapshot // fields that do not depend on the text
	env  chezmoi.Env
	// loading counts the queries for env under way, waiting holds what needs
	// their result.
	loading int
	waiting []func()

	templates   map[string]string
	templatesAt time.Time

	// childDiagnostics is what the wrapped server last said about the view,
	// variantDiagnostics what the checker found.
	childDiagnostics   []any
	variantDiagnostics []any
	branching          bool

	zshDiagnostics []any
	cancelZsh      context.CancelFunc
}

// pending is a request forwarded to the wrapped server.
type pending struct {
	method string
	snap   *snapshot // of the document it is about, if that is a template
}

// Server is one session. Apart from the channels all fields belong to the
// goroutine of Run.
type Server struct {
	opts   Options
	client *jsonrpc.Writer
	events chan func()
	// postEvent runs a function on the goroutine of Run.
	postEvent func(func())
	index     features.Index
	cli       *chezmoi.CLI

	child     *process
	childCaps object
	dynamic   map[string]bool // methods registered dynamically by the child
	initID    json.RawMessage
	init      json.RawMessage // the client's initialize params

	docs    map[string]*document // by uriKey of the client's URI
	byChild map[string]*document // by uriKey of the child's URI
	plain   map[string]bool      // uriKeys of open files that are no templates

	requests      map[string]pending         // client to child
	childRequests map[string]string          // child to client: method
	checkRequests map[string]json.RawMessage // checker to client: original ID
	previews      map[string]context.CancelFunc
	nextID        int

	checker       *checker
	checkerFailed bool
	checkers      sync.WaitGroup // all that still have a process

	lastCompletion *snapshot
	shutdown       bool
	done           bool
	exitCode       int
}

// New returns a Server.
func New(opts Options) *Server {
	if opts.Logf == nil {
		opts.Logf = func(string, ...any) {}
	}
	if opts.Dialect != chezmoi.Chezmoi {
		opts.Chezmoi = ""
	}
	return &Server{
		opts:    opts,
		events:  make(chan func(), 64),
		cli:     &chezmoi.CLI{Path: opts.Chezmoi, Logf: opts.Logf},
		docs:    map[string]*document{},
		byChild: map[string]*document{},
		plain:   map[string]bool{},
		dynamic: map[string]bool{}, requests: map[string]pending{}, childRequests: map[string]string{},
		checkRequests: map[string]json.RawMessage{}, previews: map[string]context.CancelFunc{},
	}
}

// post runs f on the main goroutine. It gives up when the session is over.
func (s *Server) post(quit <-chan struct{}, f func()) {
	select {
	case s.events <- f:
	case <-quit:
	}
}

// Run serves the editor until it exits and returns the exit code.
func (s *Server) Run(in io.Reader, out io.Writer) int {
	s.client = jsonrpc.NewWriter(struct{ io.Writer }{out})
	quit := make(chan struct{})
	postEvent := func(f func()) { s.post(quit, f) }
	s.postEvent = postEvent
	s.exitCode = 1 // unless the editor shuts down properly

	if len(s.opts.Command) > 0 {
		child, err := startProcess(s.opts.Command, s.opts.Stderr,
			func(m *jsonrpc.Message) { postEvent(func() { s.fromChild(m) }) },
			func(err error) { postEvent(func() { s.childExited(err) }) })
		if err != nil {
			s.opts.Logf("cannot start %s: %v", s.opts.Command[0], err)
		}
		s.child = child
	}

	go func() {
		r := jsonrpc.NewReader(in)
		for {
			m, err := r.Read()
			if err != nil {
				if err != io.EOF {
					s.opts.Logf("reading from the editor: %v", err)
				}
				postEvent(func() { s.done = true })
				return
			}
			postEvent(func() { s.fromClient(m, postEvent) })
		}
	}()

	for !s.done {
		(<-s.events)()
	}
	close(quit)
	for _, cancel := range s.previews {
		cancel()
	}
	for _, d := range s.docs {
		if d.cancelZsh != nil {
			d.cancelZsh()
		}
	}
	s.stopChecker()
	if s.child != nil {
		s.child.send(jsonrpc.Notification("exit", nil))
		s.child.stop(exitGrace)
	}
	s.checkers.Wait() // or its process would outlive this one
	s.client.Close()
	select {
	case <-s.client.Done():
	case <-time.After(time.Second):
	}
	return s.exitCode
}

// ---- Editor to server ----

func (s *Server) fromClient(m *jsonrpc.Message, post func(func())) {
	switch {
	case m.IsResponse():
		s.clientResponse(m)
	case m.IsRequest():
		s.clientRequest(m, post)
	default:
		s.clientNotification(m, post)
	}
}

func (s *Server) clientResponse(m *jsonrpc.Message) {
	id := string(m.ID)
	if original, ok := s.checkRequests[id]; ok {
		delete(s.checkRequests, id)
		if s.checker != nil {
			s.checker.respond(&jsonrpc.Message{JSONRPC: "2.0", ID: original, Result: m.Result, Error: m.Error})
		}
		return
	}
	if _, ok := s.childRequests[id]; ok {
		delete(s.childRequests, id)
		s.toChild(m)
	}
}

func (s *Server) respond(id json.RawMessage, result any) { s.client.Send(jsonrpc.Response(id, result)) }

func (s *Server) fail(id json.RawMessage, code int, message string) {
	s.client.Send(jsonrpc.ErrorResponse(id, code, message))
}

func (s *Server) showMessage(severity int, message string) {
	s.client.Send(jsonrpc.Notification("window/showMessage", object{"type": severity, "message": "chezmoi-lsp-lsp: " + message}))
}

// toChild forwards a message with the URIs of template files replaced.
func (s *Server) toChild(m *jsonrpc.Message) {
	if s.child == nil {
		return
	}
	if len(s.docs) == 0 {
		s.child.send(m)
		return
	}
	f := func(uri string) (string, bool) {
		if d := s.docs[uriKey(uri)]; d != nil {
			return d.childURI, true
		}
		return "", false
	}
	c := *m
	c.Raw = nil
	if m.Params != nil {
		c.Params = jsonrpc.Marshal(mapURIs(decode(m.Params), f))
	}
	if m.Result != nil {
		c.Result = jsonrpc.Marshal(mapURIs(decode(m.Result), f))
	}
	s.child.send(&c)
}

func (s *Server) forward(m *jsonrpc.Message, snap *snapshot) {
	s.requests[string(m.ID)] = pending{m.Method, snap}
	s.toChild(m)
}

// capable reports whether the wrapped server handles a method for which this
// program advertises support itself.
func (s *Server) capable(method string) bool {
	if s.child == nil {
		return false
	}
	if s.dynamic[method] {
		return true
	}
	has := func(name string) bool { v := s.childCaps[name]; return v != nil && v != false }
	switch method {
	case "textDocument/completion":
		return has("completionProvider")
	case "completionItem/resolve":
		return asObject(s.childCaps["completionProvider"])["resolveProvider"] == true
	case "textDocument/hover":
		return has("hoverProvider")
	case "textDocument/signatureHelp":
		return has("signatureHelpProvider")
	case "textDocument/definition":
		return has("definitionProvider")
	case "textDocument/references":
		return has("referencesProvider")
	case "workspace/executeCommand":
		return has("executeCommandProvider")
	}
	return true
}

func (s *Server) clientRequest(m *jsonrpc.Message, post func(func())) {
	switch m.Method {
	case "initialize":
		s.initialize(m)
		return
	case "shutdown":
		s.shutdown = true
		if s.child == nil {
			s.respond(m.ID, nil)
			return
		}
		s.forward(m, nil)
		time.AfterFunc(3*time.Second, func() {
			post(func() { // the wrapped server hangs
				if _, waiting := s.requests[string(m.ID)]; waiting {
					delete(s.requests, string(m.ID))
					s.respond(m.ID, nil)
				}
			})
		})
		return
	}

	params := asObject(decode(m.Params))
	if m.Method == "workspace/executeCommand" && s.command(m.ID, asString(params["command"]), asList(params["arguments"]), post) {
		return
	}
	if m.Method == "completionItem/resolve" {
		if asObject(params["data"])[features.Marker] == true || !s.capable(m.Method) {
			s.respond(m.ID, params)
			return
		}
		s.forward(m, s.lastCompletion)
		return
	}

	d := s.docs[uriKey(asString(asObject(params["textDocument"])["uri"]))]
	if d == nil {
		if !s.capable(m.Method) || s.foreignTrigger(m.Method, params) {
			s.respond(m.ID, nil)
			return
		}
		s.forward(m, nil)
		return
	}

	if pos, ok := asPosition(params["position"]); ok {
		off := d.doc.Lines.Offset(pos)
		if d.doc.ActionAt(off) != nil || d.doc.InDirective(off) {
			s.respond(m.ID, s.templateRequest(d, m.Method, off))
			return
		}
	}
	if m.Method == "textDocument/diagnostic" && s.checking(d) {
		// The checker's findings are pushed.
		s.respond(m.ID, object{"kind": "full", "items": []any{}})
		return
	}
	if !s.capable(m.Method) || s.foreignTrigger(m.Method, params) {
		s.respond(m.ID, nil)
		return
	}
	if diagnostics := asList(asObject(params["context"])["diagnostics"]); len(diagnostics) > 0 {
		// The wrapped server must not see this program's own diagnostics.
		kept := []any{}
		for _, v := range diagnostics {
			if src := asString(asObject(v)["source"]); src != string(s.opts.Dialect) {
				kept = append(kept, v)
			}
		}
		asObject(params["context"])["diagnostics"] = kept
		c := *m
		c.Raw, c.Params = nil, jsonrpc.Marshal(params)
		m = &c
	}
	if m.Method == "textDocument/completion" {
		s.lastCompletion = d.snapshot
	}
	s.forward(m, d.snapshot)
}

// foreignTrigger reports whether a completion or signature request was caused
// by a character that only means something in templates.
func (s *Server) foreignTrigger(method string, params object) bool {
	provider := map[string]string{
		"textDocument/completion":    "completionProvider",
		"textDocument/signatureHelp": "signatureHelpProvider",
	}[method]
	ctx := asObject(params["context"])
	if kind, _ := asInt(ctx["triggerKind"]); provider == "" || kind != 2 || s.dynamic[method] {
		return false
	}
	char, caps := asString(ctx["triggerCharacter"]), asObject(s.childCaps[provider])
	for _, name := range []string{"triggerCharacters", "retriggerCharacters"} {
		for _, c := range asList(caps[name]) {
			if asString(c) == char {
				return false
			}
		}
	}
	return true
}

// templateRequest answers a request about a position inside an action.
func (s *Server) templateRequest(d *document, method string, off int) any {
	c := s.context(d)
	switch method {
	case "textDocument/completion":
		return object{"isIncomplete": false, "items": c.Complete(off)}
	case "textDocument/hover":
		if h := c.Hover(off); h != nil {
			return h
		}
	case "textDocument/signatureHelp":
		if h := c.Signature(off); h != nil {
			return h
		}
	case "textDocument/definition":
		return s.locations(d, c.Definition(off))
	case "textDocument/references":
		return s.locations(d, c.References(off))
	}
	return nil
}

func (s *Server) locations(d *document, list []features.Location) []object {
	uris := map[string]string{"": d.uri}
	for _, open := range s.docs {
		uris[open.path] = open.uri
	}
	out := []object{}
	for _, l := range list {
		uri, ok := uris[l.Path]
		if !ok {
			uri = pathURI(l.Path)
		}
		out = append(out, object{"uri": uri, "range": l.Range})
	}
	return out
}

const templatesTTL = 5 * time.Second

func (s *Server) context(d *document) *features.Context {
	if s.opts.Dialect == chezmoi.Chezmoi && time.Since(d.templatesAt) > templatesTTL {
		d.templates, d.templatesAt = chezmoi.Templates(d.env.Root.Dir), time.Now()
	}
	c := &features.Context{Doc: d.doc, Dialect: s.opts.Dialect, File: d.file, Path: d.path, Env: d.env, Templates: d.templates}
	if root := d.env.Root.Dir; root != "" && s.opts.Dialect == chezmoi.Chezmoi {
		c.Uses = func() []features.Use {
			open := map[string]*tmpl.Doc{}
			for _, o := range s.docs {
				if o == d || chezmoi.Within(root, o.path) {
					open[o.path] = o.doc
				}
			}
			return s.index.Uses(root, open)
		}
	}
	return c
}

func (s *Server) clientNotification(m *jsonrpc.Message, post func(func())) {
	switch m.Method {
	case "exit":
		s.done = true
		if s.shutdown {
			s.exitCode = 0
		}
		return
	case "$/cancelRequest":
		id := string(jsonrpc.Marshal(asObject(decode(m.Params))["id"]))
		if cancel := s.previews[id]; cancel != nil {
			cancel()
		} else if _, ok := s.requests[id]; ok {
			s.toChild(m)
		}
		return
	case "textDocument/didOpen", "textDocument/didChange", "textDocument/didClose", "textDocument/didSave":
		if s.syncDocument(m, post) {
			return
		}
	case "workspace/didChangeConfiguration", "workspace/didChangeWorkspaceFolders", "workspace/didChangeWatchedFiles":
		if s.checker != nil {
			s.checker.notify(m)
		}
	}
	s.toChild(m)
}

// ---- Documents ----

// syncDocument handles a document notification. It returns false if the
// document is not a template and the message should be passed on.
func (s *Server) syncDocument(m *jsonrpc.Message, post func(func())) bool {
	params := asObject(decode(m.Params))
	doc := asObject(params["textDocument"])
	uri := asString(doc["uri"])
	key := uriKey(uri)
	version, _ := asInt(doc["version"])

	if m.Method == "textDocument/didOpen" {
		text := asString(doc["text"])
		path := uriPath(uri)
		file, ok := chezmoi.Classify(s.opts.Dialect, path, text)
		if path == "" || !ok {
			s.plain[key] = true
			if d := s.byChild[key]; d != nil {
				s.rename(d) // the real file takes precedence
			}
			return false
		}
		s.open(key, uri, path, asString(doc["languageId"]), version, text, file, post)
		return true
	}

	d := s.docs[key]
	if d == nil {
		if m.Method == "textDocument/didClose" {
			delete(s.plain, key)
		}
		if m.Method == "textDocument/didSave" && strings.Contains(uriPath(uri), "chezmoi") {
			// Possibly .chezmoidata or the config file.
			for _, d := range s.docs {
				s.loadEnv(d, true, post)
			}
		}
		return false
	}
	switch m.Method {
	case "textDocument/didChange":
		text, lines := d.doc.Text, d.doc.Lines
		for _, c := range asList(params["contentChanges"]) {
			change := asObject(c)
			if r, ok := asRange(change["range"]); ok {
				span := lines.Span(r)
				text = text[:span.Start] + asString(change["text"]) + text[span.End:]
			} else {
				text = asString(change["text"])
			}
			lines = tmpl.NewLines(text)
		}
		d.snapshot = newSnapshot(d.base, version, text)
		s.sendChild("textDocument/didChange", object{
			"textDocument":   object{"uri": d.childURI, "version": version},
			"contentChanges": []object{{"text": d.view.Text}},
		})
		s.check(d)
		s.checkZsh(d)
		s.publish(d)
	case "textDocument/didSave":
		save := object{"textDocument": object{"uri": d.childURI}}
		if _, ok := params["text"]; ok {
			save["text"] = d.view.Text
		}
		s.sendChild(m.Method, save)
		d.templatesAt = time.Time{}
		s.loadEnv(d, false, post)
		s.publish(d)
	case "textDocument/didClose":
		s.sendChild(m.Method, object{"textDocument": object{"uri": d.childURI}})
		delete(s.docs, key)
		delete(s.byChild, uriKey(d.childURI))
		if d.cancelZsh != nil {
			d.cancelZsh()
		}
		if s.checker != nil {
			s.checker.cancel(d.uri)
			if !s.anyBranching() {
				s.stopChecker()
			}
		}
		s.client.Send(jsonrpc.Notification("textDocument/publishDiagnostics", object{"uri": d.uri, "diagnostics": []any{}}))
	}
	return true
}

func (s *Server) sendChild(method string, params any) {
	if s.child != nil {
		s.child.send(jsonrpc.Notification(method, params))
	}
}

func (s *Server) open(key, uri, path, languageID string, version int, text string, file chezmoi.File, post func(func())) {
	language := lang.Language(languageID, file.Name)
	base := snapshot{
		uri: uri, path: path, file: file, language: language, profile: lang.For(language),
		opts: tmpl.Options{Directives: s.opts.Dialect == chezmoi.Chezmoi, ModifyTemplate: file.Modify},
	}
	base.childURI = s.childURI(&base, false)
	d := &document{base: base, env: chezmoi.Env{Root: chezmoi.FindRoot(path)}}
	d.snapshot = newSnapshot(base, version, text)
	s.docs[key] = d
	s.byChild[uriKey(base.childURI)] = d
	s.openChild(d)
	s.loadEnv(d, false, post)
	s.check(d)
	s.checkZsh(d)
	s.publish(d)
}

func (s *Server) openChild(d *document) {
	s.sendChild("textDocument/didOpen", object{"textDocument": object{
		"uri": d.childURI, "languageId": d.language, "version": d.version, "text": d.view.Text,
	}})
}

// childURI chooses the name under which the wrapped server gets to know a
// file: without the template suffix, with the extension the language needs,
// and different from any other open file.
func (s *Server) childURI(b *snapshot, forceUnique bool) string {
	uri := b.uri[:len(b.uri)-len(b.file.Suffix)]
	ext := b.profile.Ext
	if ext != "" && len(uri) >= len(ext) && uri[len(uri)-len(ext):] == ext {
		uri = uri[:len(uri)-len(ext)]
	} else if ext == "" {
		// Keep whatever extension there is at the end.
		for i := len(uri) - 1; i > 0 && uri[i] != '/'; i-- {
			if uri[i] == '.' && uri[i-1] != '/' {
				uri, ext = uri[:i], uri[i:]
				break
			}
		}
	}
	candidate := uri + ext
	for i := 0; forceUnique || s.plain[uriKey(candidate)] || s.byChild[uriKey(candidate)] != nil; i++ {
		forceUnique = false
		candidate = fmt.Sprintf("%s__template%d%s", uri, i, ext)
	}
	return candidate
}

// rename moves a document to another name in the wrapped server.
func (s *Server) rename(d *document) {
	s.sendChild("textDocument/didClose", object{"textDocument": object{"uri": d.childURI}})
	delete(s.byChild, uriKey(d.childURI))
	d.base.childURI = s.childURI(&d.base, true)
	d.snapshot = newSnapshot(d.base, d.version, d.doc.Text)
	s.byChild[uriKey(d.childURI)] = d
	s.openChild(d)
	s.check(d)
}

func (s *Server) loadEnv(d *document, fresh bool, post func(func())) {
	if s.opts.Chezmoi == "" {
		return
	}
	path := d.path
	d.loading++
	go func() {
		env := s.cli.Env(path, fresh)
		post(func() {
			d.env, d.templatesAt = env, time.Time{}
			if s.docs[uriKey(d.uri)] == d {
				s.publish(d)
			}
			if d.loading--; d.loading == 0 {
				for _, f := range d.waiting {
					f()
				}
				d.waiting = nil
			}
		})
	}()
}

// ---- Diagnostics ----

// checking reports whether the checker is responsible for a document.
func (s *Server) checking(d *document) bool {
	return d.branching && !s.checkerFailed && s.child != nil
}

func (s *Server) anyBranching() bool {
	for _, d := range s.docs {
		if d.branching {
			return true
		}
	}
	return false
}

// check has the variants of a document checked if it needs that.
func (s *Server) check(d *document) {
	d.branching = s.opts.MaxVariants >= 2 && d.doc.NeedsVariants()
	if !s.checking(d) {
		d.variantDiagnostics = nil
		if s.checker != nil {
			s.checker.cancel(d.uri)
		}
		return
	}
	job := &checkJob{snap: d.snapshot}
	for _, selection := range d.doc.Variants(s.opts.MaxVariants) {
		job.views = append(job.views, d.doc.Render(selection, d.profile.Fill))
	}
	if s.checker == nil {
		s.startChecker()
	}
	s.checker.submit(job)
}

func (s *Server) startChecker() {
	c := &checker{command: s.opts.Command, stderr: s.opts.Stderr, init: s.init}
	// The callbacks run on the checker's goroutines. If the checker has been
	// replaced in the meantime they have no effect.
	post := func(f func()) {
		select {
		case s.events <- func() {
			if s.checker == c {
				f()
			}
		}:
		case <-c.quit:
		}
	}
	c.forward = func(m *jsonrpc.Message) {
		post(func() {
			s.nextID++
			id := fmt.Sprintf(`"chezmoi-lsp-lsp-%d"`, s.nextID)
			s.checkRequests[id] = m.ID
			fwd := *m
			fwd.Raw, fwd.ID = nil, json.RawMessage(id)
			s.sendClient(&fwd)
		})
	}
	c.report = func(r checkResult) {
		post(func() {
			d := s.docs[uriKey(r.job.snap.uri)]
			if d == nil || d.snapshot != r.job.snap {
				return
			}
			if merged, ok := mergeVariants(r); ok {
				d.variantDiagnostics = merged
			} else {
				d.variantDiagnostics = d.filterDiagnostics(d.childDiagnostics)
			}
			s.publish(d)
		})
	}
	c.failed = func(err error) {
		post(func() {
			s.opts.Logf("branch checker stopped: %v", err)
			s.checkerFailed = true
			s.stopChecker()
			for _, d := range s.docs {
				d.variantDiagnostics = nil
				s.publish(d)
			}
		})
	}
	s.checker = c
	s.checkers.Add(1)
	c.stopped = s.checkers.Done
	c.start()
}

func (s *Server) stopChecker() {
	if s.checker != nil {
		s.checker.stop()
		s.checker = nil
	}
}

// publish sends all diagnostics of a template to the editor.
func (s *Server) publish(d *document) {
	all := []any{}
	for _, own := range s.context(d).Diagnose() {
		all = append(all, own)
	}
	if s.checking(d) {
		for _, v := range d.variantDiagnostics {
			all = append(all, v)
		}
	} else {
		all = append(all, d.filterDiagnostics(d.childDiagnostics)...)
	}
	all = append(all, d.zshDiagnostics...)
	s.client.Send(jsonrpc.Notification("textDocument/publishDiagnostics", object{
		"uri": d.uri, "version": d.version, "diagnostics": all,
	}))
}
