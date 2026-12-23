//go:build e2e

// Package e2e runs the program with real language servers, chezmoi and
// Neovim. The tools must be on the PATH; see the CI workflow for versions.
package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

type object = map[string]any

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "e2e")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "chezmoi-lsp-lsp")
	if out, err := exec.Command("go", "build", "-race", "-o", binary, "../..").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "%s%v\n", out, err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// need fails the test if a tool is missing: a skipped test proves nothing.
func need(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatal(err)
		}
	}
}

// home sets up an isolated home directory with a chezmoi source tree.
type home struct {
	dir, source string
	env         []string
}

func newHome(t *testing.T, files map[string]string) *home {
	t.Helper()
	dir := t.TempDir()
	h := &home{dir: dir, source: filepath.Join(dir, ".local/share/chezmoi")}
	h.env = append(os.Environ(), "HOME="+dir, "XDG_CONFIG_HOME="+dir+"/.config", "XDG_DATA_HOME="+dir+"/.local/share",
		"XDG_STATE_HOME="+dir+"/.local/state", "XDG_CACHE_HOME="+dir+"/.cache", "GORACE=atexit_sleep_ms=0")
	h.write(t, ".config/chezmoi/chezmoi.toml", "[data]\nemail = \"me@example.com\"\nmachine = \"desktop\"\n[data.git]\nname = \"Me\"\n")
	h.write(t, ".local/share/chezmoi/.chezmoitemplates/shared", "echo shared\n")
	for name, text := range files {
		h.write(t, ".local/share/chezmoi/"+name, text)
	}
	return h
}

func (h *home) write(t *testing.T, name, text string) {
	t.Helper()
	path := filepath.Join(h.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

type client struct {
	t        *testing.T
	out      *jsonrpc.Writer
	messages chan *jsonrpc.Message
	cmd      *exec.Cmd
	id       int
	settings object
	latest   map[string][]string
	raw      map[string][]any
}

func (h *home) start(t *testing.T, settings object, args ...string) *client {
	t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env, cmd.Dir = h.env, h.source
	var log strings.Builder
	cmd.Stderr = &log
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, out: jsonrpc.NewWriter(stdin), messages: make(chan *jsonrpc.Message, 10000), cmd: cmd,
		settings: settings, latest: map[string][]string{}, raw: map[string][]any{}}
	go func() {
		r := jsonrpc.NewReader(stdout)
		for {
			m, err := r.Read()
			if err != nil {
				close(c.messages)
				return
			}
			c.messages <- m
		}
	}()
	t.Cleanup(func() {
		c.request("shutdown", nil)
		c.out.Send(jsonrpc.Notification("exit", nil))
		if err := cmd.Wait(); err != nil {
			t.Errorf("exit: %v", err)
		}
		if t.Failed() || strings.Contains(log.String(), "DATA RACE") {
			t.Errorf("log:\n%s", log.String())
		}
	})
	root := "file://" + h.source
	c.request("initialize", object{
		"processId": os.Getpid(), "rootUri": root, "workspaceFolders": []object{{"uri": root, "name": "src"}},
		"capabilities": object{
			"workspace": object{"configuration": true, "applyEdit": true, "workspaceFolders": true},
			"textDocument": object{
				"publishDiagnostics": object{"versionSupport": true},
				"hover":              object{"contentFormat": []string{"markdown"}},
				"rename":             object{"prepareSupport": true},
			},
		},
	})
	c.out.Send(jsonrpc.Notification("initialized", object{}))
	return c
}

func (c *client) receive(what string, timeout <-chan time.Time) *jsonrpc.Message {
	c.t.Helper()
	select {
	case m, ok := <-c.messages:
		if !ok {
			c.t.Fatalf("connection closed while waiting for %s", what)
		}
		var p object
		json.Unmarshal(m.Params, &p)
		switch {
		case m.Method == "workspace/configuration":
			var out []any
			for _, item := range p["items"].([]any) {
				section, _ := item.(object)["section"].(string)
				out = append(out, c.settings[section])
			}
			c.out.Send(jsonrpc.Response(m.ID, out))
		case m.IsRequest():
			c.out.Send(jsonrpc.Response(m.ID, nil))
		case m.Method == "textDocument/publishDiagnostics":
			var got []string
			list, _ := p["diagnostics"].([]any)
			for _, v := range list {
				d := v.(object)
				start := d["range"].(object)["start"].(object)
				got = append(got, fmt.Sprintf("%v:%v %v %v", start["line"], start["character"], d["code"], d["message"]))
			}
			uri, _ := p["uri"].(string)
			c.latest[uri], c.raw[uri] = got, list
		}
		return m
	case <-timeout:
		c.t.Fatalf("timeout waiting for %s; diagnostics are %q", what, c.latest)
	}
	return nil
}

func (c *client) request(method string, params any) any {
	c.t.Helper()
	c.id++
	id := fmt.Sprint(c.id)
	c.out.Send(jsonrpc.Request(json.RawMessage(id), method, params))
	timeout := time.After(30 * time.Second)
	for {
		m := c.receive(method, timeout)
		if m.IsResponse() && string(m.ID) == id {
			if m.Error != nil {
				c.t.Fatalf("%s: %v", method, m.Error)
			}
			var v any
			json.Unmarshal(m.Result, &v)
			return v
		}
	}
}

// file is an open document.
type file struct {
	c       *client
	uri     string
	text    string
	version int
}

func (c *client) open(h *home, name, language, text string) *file {
	f := &file{c, "file://" + filepath.Join(h.source, name), text, 1}
	c.out.Send(jsonrpc.Notification("textDocument/didOpen", object{"textDocument": object{
		"uri": f.uri, "languageId": language, "version": 1, "text": text,
	}}))
	return f
}

func (f *file) change(text string) {
	f.text = text
	f.version++
	f.c.out.Send(jsonrpc.Notification("textDocument/didChange", object{
		"textDocument": object{"uri": f.uri, "version": f.version}, "contentChanges": []object{{"text": text}},
	}))
}

// at returns parameters for the position after the first occurrence of what.
func (f *file) at(what string) object {
	f.c.t.Helper()
	i := strings.Index(f.text, what)
	if i < 0 {
		f.c.t.Fatalf("no %q", what)
	}
	return object{"textDocument": object{"uri": f.uri}, "position": tmpl.NewLines(f.text).Position(i + len(what))}
}

func (f *file) labels(what string) map[string]bool {
	f.c.t.Helper()
	r := f.c.request("textDocument/completion", f.at(what))
	if o, ok := r.(object); ok {
		r = o["items"]
	}
	out := map[string]bool{}
	list, _ := r.([]any)
	for _, i := range list {
		out[i.(object)["label"].(string)] = true
	}
	return out
}

func (f *file) hover(what string) string {
	f.c.t.Helper()
	b, _ := json.Marshal(f.c.request("textDocument/hover", f.at(what)))
	return string(b)
}

func (f *file) apply(edits any) string {
	text, lines := f.text, tmpl.NewLines(f.text)
	list, _ := edits.([]any)
	for i := len(list) - 1; i >= 0; i-- {
		var e struct {
			Range   tmpl.Range
			NewText string
		}
		b, _ := json.Marshal(list[i])
		json.Unmarshal(b, &e)
		s := lines.Span(e.Range)
		text = text[:s.Start] + e.NewText + text[s.End:]
	}
	return text
}

// expect waits until the diagnostics match the patterns one to one and stay
// that way for a moment.
func (f *file) expect(patterns ...string) {
	f.c.t.Helper()
	timeout := time.After(20 * time.Second)
	ok := func() bool {
		got, seen := f.c.latest[f.uri]
		if !seen || len(got) != len(patterns) {
			return false
		}
		for i, p := range patterns {
			if !regexp.MustCompile(p).MatchString(got[i]) {
				return false
			}
		}
		return true
	}
	for {
		for !ok() {
			f.c.receive(fmt.Sprintf("diagnostics %q", patterns), timeout)
		}
		quiet := time.After(1500 * time.Millisecond)
		for settled := false; !settled && ok(); {
			select {
			case m, open := <-f.c.messages:
				if !open {
					f.c.t.Fatal("connection closed")
				}
				back := make(chan *jsonrpc.Message, 1)
				back <- m
				saved := f.c.messages
				f.c.messages = back
				f.c.receive("", nil)
				f.c.messages = saved
			case <-quiet:
				settled = true
			}
		}
		if ok() {
			return
		}
	}
}
