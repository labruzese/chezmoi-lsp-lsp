package proxy

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// editor is a minimal client.
type editor struct {
	t        *testing.T
	in       *io.PipeWriter
	out      *jsonrpc.Writer
	messages chan *jsonrpc.Message
	code     chan int
	id       int
	backlog  []*jsonrpc.Message
	caps     object
	latest   map[string][]string // diagnostics by URI
}

type envWriter struct{ t *testing.T }

func (w envWriter) Write(p []byte) (int, error) { return len(p), nil }

func startEditor(t *testing.T, mode string, opts Options) *editor {
	t.Helper()
	if opts.Command == nil {
		opts.Command = []string{"env", "GORACE=atexit_sleep_ms=0", "FAKE_SERVER=" + mode, os.Args[0]}
	}
	if opts.Dialect == "" {
		opts.Dialect = chezmoi.Chezmoi
	}
	if opts.MaxVariants == 0 {
		opts.MaxVariants = 4
	}
	opts.Stderr = envWriter{t}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	e := &editor{t: t, in: inW, out: jsonrpc.NewWriter(inW), messages: make(chan *jsonrpc.Message, 1000), code: make(chan int, 1), latest: map[string][]string{}}
	go func() {
		code := New(opts).Run(inR, outW)
		outW.Close()
		e.code <- code
	}()
	go func() {
		r := jsonrpc.NewReader(outR)
		for {
			m, err := r.Read()
			if err != nil {
				close(e.messages)
				return
			}
			e.messages <- m
		}
	}()
	result := e.request("initialize", object{"capabilities": object{"general": object{"positionEncodings": []string{"utf-8", "utf-16"}}}})
	e.caps = asObject(asObject(result)["capabilities"])
	e.notify("initialized", object{})
	return e
}

func (e *editor) notify(method string, params any) { e.out.Send(jsonrpc.Notification(method, params)) }

const patience = 8 * time.Second

// receive returns the next message, keeping track of diagnostics.
func (e *editor) receive(what string, timeout <-chan time.Time) *jsonrpc.Message {
	e.t.Helper()
	select {
	case m, ok := <-e.messages:
		if !ok {
			e.t.Fatalf("connection closed while waiting for %s", what)
		}
		if m.Method == "textDocument/publishDiagnostics" {
			p := asObject(decode(m.Params))
			got := []string{}
			for _, v := range asList(p["diagnostics"]) {
				d := asObject(v)
				r, _ := asRange(d["range"])
				got = append(got, fmt.Sprintf("%d:%d %s", r.Start.Line, r.Start.Character, asString(d["message"])))
			}
			e.latest[asString(p["uri"])] = got
		}
		return m
	case <-timeout:
		e.t.Fatalf("timeout waiting for %s; diagnostics are %q", what, e.latest)
	}
	return nil
}

// until returns the first message f accepts and keeps the others for later.
func (e *editor) until(what string, f func(*jsonrpc.Message) bool) *jsonrpc.Message {
	e.t.Helper()
	for i, m := range e.backlog {
		if f(m) {
			e.backlog = append(e.backlog[:i:i], e.backlog[i+1:]...)
			return m
		}
	}
	timeout := time.After(patience)
	for {
		m := e.receive(what, timeout)
		if f(m) {
			return m
		}
		e.backlog = append(e.backlog, m)
	}
}

func (e *editor) call(method string, params any) *jsonrpc.Message {
	e.t.Helper()
	e.id++
	id := fmt.Sprint(e.id)
	e.out.Send(jsonrpc.Request(json.RawMessage(id), method, params))
	return e.until("response to "+method, func(m *jsonrpc.Message) bool { return m.IsResponse() && string(m.ID) == id })
}

func (e *editor) request(method string, params any) any {
	e.t.Helper()
	m := e.call(method, params)
	if m.Error != nil {
		e.t.Fatalf("%s: %v", method, m.Error)
	}
	return decode(m.Result)
}

func (e *editor) open(uri, language, text string) {
	e.notify("textDocument/didOpen", object{"textDocument": object{"uri": uri, "languageId": language, "version": 1, "text": text}})
}

func (e *editor) change(uri string, version int, text string) {
	e.notify("textDocument/didChange", object{"textDocument": object{"uri": uri, "version": version}, "contentChanges": []object{{"text": text}}})
}

func (e *editor) at(uri string, line, char int) object {
	return object{"textDocument": object{"uri": uri}, "position": object{"line": line, "character": char}}
}

// diagnostics waits until the published messages are as given.
func (e *editor) diagnostics(uri string, want ...string) {
	e.t.Helper()
	timeout := time.After(patience)
	for {
		if got, ok := e.latest[uri]; ok && strings.Join(got, "|") == strings.Join(want, "|") {
			return
		}
		e.backlog = append(e.backlog, e.receive(fmt.Sprintf("diagnostics %q", want), timeout))
	}
}

func (e *editor) quit() {
	e.t.Helper()
	e.request("shutdown", nil)
	e.notify("exit", nil)
	select {
	case code := <-e.code:
		if code != 0 {
			e.t.Errorf("exit code %d", code)
		}
	case <-time.After(10 * time.Second):
		e.t.Error("did not exit")
	}
}

// apply applies text edits to text.
func apply(t *testing.T, text string, edits any) string {
	t.Helper()
	lines := tmpl.NewLines(text)
	list := asList(edits)
	for i := len(list) - 1; i >= 0; i-- { // the filter keeps them in order
		r, _ := asRange(asObject(list[i])["range"])
		s := lines.Span(r)
		text = text[:s.Start] + asString(asObject(list[i])["newText"]) + text[s.End:]
	}
	return text
}

func (e *editor) received(method string) []object {
	e.t.Helper()
	var out []object
	for _, v := range asList(decode(json.RawMessage(asString(e.request("fake/received", object{}))))) {
		if m := asObject(v); asString(m["method"]) == method {
			out = append(out, asObject(m["params"]))
		}
	}
	return out
}

func TestCapabilities(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{Chezmoi: "/nonexistent"})
	defer e.quit()
	if e.caps["positionEncoding"] != "utf-16" || e.caps["hoverProvider"] != true || e.caps["renameProvider"] != true {
		t.Errorf("capabilities: %v", e.caps)
	}
	if got := fmt.Sprint(asObject(e.caps["completionProvider"])["triggerCharacters"]); got != `[- . $ "]` {
		t.Errorf("trigger characters: %v", got)
	}
	if asObject(e.caps["semanticTokensProvider"])["full"] != true {
		t.Error("semantic token deltas must be off")
	}
	encodings := asObject(asObject(e.received("initialize")[0]["capabilities"])["general"])["positionEncodings"]
	if fmt.Sprint(encodings) != "[utf-16]" {
		t.Errorf("encodings: %v", encodings)
	}
}

func TestPassthrough(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{})
	defer e.quit()
	const uri = "file:///p/a.sh"
	e.open(uri, "sh", "{{ BAD }}")
	e.diagnostics(uri, "0:3 BAD")
	if text := asObject(e.received("textDocument/didOpen")[0]["textDocument"])["text"]; text != "{{ BAD }}" {
		t.Errorf("text was changed to %q", text)
	}
	if e.request("textDocument/hover", e.at(uri, 0, 0)) != nil {
		t.Error("hover should be empty: the server does not support it")
	}
	// A trigger character of the template language.
	p := e.at(uri, 0, 0)
	p["context"] = object{"triggerKind": 2, "triggerCharacter": "."}
	if r := e.request("textDocument/completion", p); r != nil {
		t.Errorf("completion: %v", r)
	}
}

func TestTemplate(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{})
	defer e.quit()
	const uri = "file:///p/dot%20a.lua.tmpl"
	e.open(uri, "lua.chezmoitmpl", "a = {{ .x }} BAD {{ \"BAD\" }}\n")
	e.diagnostics(uri, "0:13 BAD")
	doc := asObject(e.received("textDocument/didOpen")[0]["textDocument"])
	if doc["uri"] != "file:///p/dot%20a.lua" || doc["languageId"] != "lua" || doc["text"] != "a = xxxxxxxx BAD xxxxxxxxxxx\n" {
		t.Errorf("wrapped server got %v", doc)
	}

	loc := asObject(e.request("textDocument/definition", e.at(uri, 0, 0)))
	if loc["uri"] != uri {
		t.Errorf("definition: %v", loc)
	}
	items := asList(e.request("textDocument/completion", e.at(uri, 0, 1)))
	if len(items) != 1 || asObject(items[0])["label"] != "good" {
		t.Errorf("completion: %v", items)
	}
	inside := asList(asObject(e.request("textDocument/completion", e.at(uri, 0, 8)))["items"])
	if len(inside) == 0 || asObject(asObject(inside[0])["data"])["chezmoi-lsp-lsp"] != true {
		t.Errorf("template completion: %v", inside)
	}
	if r := asObject(e.request("completionItem/resolve", inside[0])); r["label"] != asObject(inside[0])["label"] {
		t.Errorf("resolve: %v", r)
	}

	// Incremental change with UTF-16 positions.
	e.notify("textDocument/didChange", object{"textDocument": object{"uri": uri, "version": 2}, "contentChanges": []object{
		{"range": object{"start": object{"line": 0, "character": 0}, "end": object{"line": 0, "character": 1}}, "text": "😀b"},
		{"range": object{"start": object{"line": 0, "character": 2}, "end": object{"line": 0, "character": 3}}, "text": "WARN"},
	}})
	e.diagnostics(uri, "0:2 WARN", "0:18 BAD")

	p := e.at(uri, 0, 0)
	p["fakeData"] = []int{0, 0, 2, 1, 0, 0, 9, 4, 1, 0, 0, 9, 3, 2, 0}
	if r := asObject(e.request("textDocument/semanticTokens/full", object{"textDocument": p["textDocument"], "fakeData": p["fakeData"]})); fmt.Sprint(r["data"]) != "[0 0 2 1 0 0 18 3 2 0]" {
		t.Errorf("tokens: %v", r)
	}

	e.notify("textDocument/didClose", object{"textDocument": object{"uri": uri}})
	e.diagnostics(uri)
}

func TestNameCollision(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{})
	defer e.quit()
	e.open("file:///p/a.lua.tmpl", "lua", "BAD")
	e.diagnostics("file:///p/a.lua.tmpl", "0:0 BAD")
	e.open("file:///p/a.lua", "lua", "WARN")
	e.diagnostics("file:///p/a.lua", "0:0 WARN")
	e.diagnostics("file:///p/a.lua.tmpl", "0:0 BAD")
	opened := e.received("textDocument/didOpen")
	if len(opened) != 3 || asObject(opened[1]["textDocument"])["uri"] != "file:///p/a__template0.lua" {
		t.Errorf("opened: %v", opened)
	}
}

func TestEdits(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{})
	defer e.quit()
	const uri = "file:///p/a.sh.tmpl"
	doc := object{"textDocument": object{"uri": uri}}
	text := "foo   \n{{ if .a }}   \n   foo {{ .é }}   \n\n\n\n{{ end }}\nz\n"
	e.open(uri, "sh", text)
	got := apply(t, text, e.request("textDocument/formatting", doc))
	// Whitespace next to a hidden action is left alone.
	if want := "foo\n{{ if .a }}   \n\tfoo {{ .é }}\n\n\n\n{{ end }}\nz\n"; got != want {
		t.Errorf("formatted: %q, want %q", got, want)
	}

	rename := func(pattern, name string) *jsonrpc.Message {
		return e.call("textDocument/rename", object{"textDocument": object{"uri": uri}, "position": object{"line": 0, "character": 0}, "newName": name, "fakePattern": pattern})
	}
	edits := asObject(asObject(decode(rename("foo", "bar").Result))["changes"])[uri]
	if got := apply(t, text, edits); strings.Count(got, "bar") != 2 || strings.Contains(got, "foo") {
		t.Errorf("renamed: %q", got)
	}
	if m := rename("foo x+", "bar"); m.Error == nil {
		t.Errorf("rename across an action was not refused: %s", m.Result)
	}
	if m := rename("foo", "{{ .b }}"); m.Error == nil {
		t.Errorf("rename that adds an action was not refused: %s", m.Result)
	}

	edit := func(start, end int) object {
		return object{"textDocument": object{"uri": uri}, "edits": []object{{
			"range":   object{"start": object{"line": 2, "character": start}, "end": object{"line": 2, "character": end}},
			"newText": "bar",
		}}}
	}
	e.request("fake/applyEdit", edit(3, 6))
	m := e.until("applyEdit", func(m *jsonrpc.Message) bool { return m.Method == "workspace/applyEdit" })
	if asObject(asObject(asObject(decode(m.Params))["edit"])["changes"])[uri] == nil {
		t.Errorf("applyEdit: %s", m.Params)
	}
	e.out.Send(jsonrpc.Response(m.ID, object{"applied": true}))
	e.request("fake/applyEdit", edit(3, 9))
	e.until("refusal", func(m *jsonrpc.Message) bool { return m.Method == "window/showMessage" })
}

const branches = "WARN BAD\n{{ if .a }}\nBAD\n{{ else }}\nWARN\n{{ end }}\n{{ if .a }}\nWARN\n{{ end }}\n"

func TestVariants(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"plain", "lua"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			e := startEditor(t, mode, Options{})
			defer e.quit()
			const uri = "file:///p/a.sh.tmpl"
			e.open(uri, "sh", branches)
			e.diagnostics(uri, "0:0 WARN", "0:5 BAD", "2:0 BAD", "4:0 WARN", "7:0 WARN")

			// A mix of clean and dirty variants, then all clean.
			change := func(version int, text string) {
				e.notify("textDocument/didChange", object{"textDocument": object{"uri": uri, "version": version}, "contentChanges": []object{{"text": text}}})
			}
			change(2, "{{ if .a }}\nBAD\n{{ else }}\nok\n{{ end }}\n")
			e.diagnostics(uri, "1:0 BAD")
			change(3, "{{ if .a }}\nfine\n{{ else }}\nok\n{{ end }}\n")
			e.diagnostics(uri)
			change(4, "BAD")
			e.diagnostics(uri, "0:0 BAD")
		})
	}
}

func TestVariantDisagreement(t *testing.T) {
	// A warning about shared text that only one variant has is dropped, an
	// error is kept.
	d := newSnapshot(snapshot{profile: langGeneric()}, 1, "W E\n{{ if .a }}\n1\n{{ else }}\n2\n{{ end }}\n")
	job := &checkJob{snap: d}
	for _, sel := range d.doc.Variants(4) {
		job.views = append(job.views, d.doc.Render(sel, d.profile.Fill))
	}
	diag := func(line, char, severity int) any {
		return object{"range": object{"start": object{"line": line, "character": char}, "end": object{"line": line, "character": char + 1}}, "severity": severity}
	}
	got, ok := mergeVariants(checkResult{job, [][]any{{diag(0, 0, 2), diag(0, 2, 1), diag(2, 0, 2)}, {}}})
	if !ok || len(got) != 2 {
		t.Errorf("got %v", got)
	}
	if got, _ = mergeVariants(checkResult{job, [][]any{{diag(0, 0, 2)}, nil}}); len(got) != 1 {
		t.Errorf("an unchecked variant must not count: %v", got)
	}
	if _, ok = mergeVariants(checkResult{job, [][]any{nil, nil}}); ok {
		t.Error("nothing was checked")
	}
}

func TestCheckerConfiguration(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "config", Options{})
	defer e.quit()
	isConfig := func(m *jsonrpc.Message) bool { return m.Method == "workspace/configuration" }
	m := e.until("configuration", isConfig)
	if string(m.ID) != "7" {
		t.Errorf("id %s", m.ID)
	}
	e.out.Send(jsonrpc.Response(m.ID, []any{nil}))
	e.open("file:///p/a.sh.tmpl", "sh", branches)
	m = e.until("configuration for the checker", isConfig)
	if string(m.ID) == "7" {
		t.Error("the checker's request ID can clash")
	}
	e.out.Send(jsonrpc.Response(m.ID, []any{nil}))
	e.diagnostics("file:///p/a.sh.tmpl", "0:0 WARN", "0:5 BAD", "2:0 BAD", "4:0 WARN", "7:0 WARN")
}

func TestNoVariants(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{MaxVariants: 1})
	defer e.quit()
	e.open("file:///p/a.sh.tmpl", "sh", branches)
	e.diagnostics("file:///p/a.sh.tmpl", "0:0 WARN", "0:5 BAD", "2:0 BAD", "4:0 WARN", "7:0 WARN")
}

func TestCrash(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{})
	const uri = "file:///p/a.sh.tmpl"
	e.open(uri, "sh", "BAD {{ include }}")
	e.diagnostics(uri, "0:0 BAD")
	if m := e.call("fake/crash", object{}); m.Error == nil {
		t.Errorf("got %s", m.Result)
	}
	e.diagnostics(uri)
	if h := e.request("textDocument/hover", e.at(uri, 0, 8)); !strings.Contains(fmt.Sprint(h), "literal contents") {
		t.Errorf("hover after crash: %v", h)
	}
	e.quit()
}

func TestMissingServer(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "", Options{Command: []string{"/nonexistent/server"}})
	e.until("message", func(m *jsonrpc.Message) bool { return m.Method == "window/showMessage" })
	const uri = "file:///p/a.sh.tmpl"
	e.open(uri, "sh", "{{ if }}")
	e.diagnostics(uri, "0:0 unclosed if: missing {{ end }}", "0:0 missing value for if")
	e.quit()
}

func TestHangingShutdown(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{})
	e.id++
	e.out.Send(jsonrpc.Request(json.RawMessage(`"h"`), "fake/hang", object{}))
	e.notify("$/cancelRequest", object{"id": "h"})
	if n := len(e.received("$/cancelRequest")); n != 1 {
		t.Errorf("cancellations: %d", n)
	}
	e.in.Close() // the editor dies
	select {
	case code := <-e.code:
		if code == 0 {
			t.Error("exit code 0 without shutdown")
		}
	case <-time.After(10 * time.Second):
		t.Error("did not exit")
	}
}

// TestNoOrphans checks that both copies of a server that ignores every request
// to exit are gone when the session ends.
func TestNoOrphans(t *testing.T) {
	t.Parallel()
	pids := t.TempDir()
	e := startEditor(t, "", Options{Command: []string{"env", "FAKE_PIDS=" + pids, "FAKE_SERVER=stubborn", os.Args[0]}})
	e.open("file:///p/a.sh.tmpl", "sh", branches)
	e.diagnostics("file:///p/a.sh.tmpl", "0:0 WARN", "0:5 BAD", "2:0 BAD", "4:0 WARN", "7:0 WARN")
	e.in.Close()
	select {
	case <-e.code:
	case <-time.After(10 * time.Second):
		t.Fatal("did not exit")
	}
	entries, _ := os.ReadDir(pids)
	if len(entries) != 2 {
		t.Errorf("%d servers were started, want 2", len(entries))
	}
	for _, entry := range entries {
		if exec.Command("kill", "-0", entry.Name()).Run() == nil {
			t.Errorf("server %s is still running", entry.Name())
			exec.Command("kill", "-9", entry.Name()).Run()
		}
	}
}

func TestPlainGoTemplates(t *testing.T) {
	t.Parallel()
	e := startEditor(t, "plain", Options{Dialect: chezmoi.GoTmpl})
	defer e.quit()
	const uri = "file:///p/a.yaml.gotmpl"
	e.open(uri, "gotmpl", "a: {{ custom .x }} BAD")
	e.diagnostics(uri, "0:19 BAD")
	if doc := asObject(e.received("textDocument/didOpen")[0]["textDocument"]); doc["uri"] != "file:///p/a.yaml" || doc["languageId"] != "yaml" {
		t.Errorf("got %v", doc)
	}
}

// TestChezmoiCommands runs a script in place of chezmoi that records its
// arguments.
func TestChezmoiCommands(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(src, 0o755)
	log := filepath.Join(dir, "log")
	script := filepath.Join(dir, "chezmoi")
	os.WriteFile(script, []byte(`#!/bin/sh
echo "$*" >>`+log+`
case "$*" in
*source-path*) echo `+src+` ;;
*data*) sleep 0.3; echo '{"name": "me", "chezmoi": {"os": "linux"}}' ;;
*execute-template*) printf 'rendered:'; cat ;;
*target-path*) echo /home/me/.a.sh ;;
esac
`), 0o755)
	e := startEditor(t, "plain", Options{Chezmoi: script})
	uri := pathURI(filepath.Join(src, "dot_a.sh.tmpl"))
	// This has to wait for the data.
	early := pathURI(filepath.Join(src, "dot_b.sh.tmpl"))
	e.open(early, "sh", `{{ if eq .name "you" }}x{{ end }}`)
	r := asObject(e.request("workspace/executeCommand", object{"command": InactiveCommand, "arguments": []any{early}}))
	if len(asList(r["ranges"])) != 1 {
		t.Errorf("inactive: %v", r)
	}
	e.open(uri, "sh", "{{ .name }}{{ .nam }}{{ output \"touch\" \"x\" }}")
	e.diagnostics(uri, "0:14 .nam is not in the template data of this machine")
	calls, _ := os.ReadFile(log)
	if strings.Contains(string(calls), "execute-template") {
		t.Fatalf("a template was executed without being asked: %s", calls)
	}
	r = asObject(e.request("workspace/executeCommand", object{"command": PreviewCommand, "arguments": []any{uri}}))
	if !strings.HasPrefix(asString(r["text"]), "rendered:{{ .name }}") {
		t.Errorf("preview: %v", r)
	}
	if m := e.call("workspace/executeCommand", object{"command": PreviewCommand, "arguments": []any{"file:///x"}}); m.Error == nil {
		t.Error("preview of an unknown file")
	}
	run := func(args ...any) *jsonrpc.Message {
		return e.call("workspace/executeCommand", object{"command": args[0], "arguments": args[1:]})
	}
	if m := run(PreviewCommand, uri, object{"machine": "laptop", "git.name": "x"}); m.Error != nil {
		t.Error(m.Error)
	}
	calls, _ = os.ReadFile(log)
	if want := `--override-data={"git":{"name":"x"},"machine":"laptop"} execute-template`; !strings.Contains(string(calls), want) {
		t.Errorf("no %s in %s", want, calls)
	}
	if m := run(PreviewCommand, uri, object{"chezmoi.os": "x"}); m.Error == nil {
		t.Error("chezmoi's data was overridden")
	}
	if m := run(TargetCommand, uri); !strings.Contains(string(m.Result), "/home/me/.a.sh") {
		t.Errorf("target: %s, %v", m.Result, m.Error)
	}
	e.quit()
}

// TestTemplateOnly runs without a wrapped server.
func TestTemplateOnly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".chezmoiignore"), []byte(`{{ if eq .machine "laptop" }}{{ end }}`), 0o644)
	e := startEditor(t, "", Options{Command: []string{}})
	defer e.quit()
	uri, other := pathURI(filepath.Join(dir, "foot.ini.tmpl")), pathURI(filepath.Join(dir, "b.css.tmpl"))
	e.open(uri, "dosini", "a={{ if eq .machine \"lap\" }}1{{ else }}2{{ end }}\n{{ nope }}")
	e.diagnostics(uri, "1:3 unknown function nope")
	e.open(other, "css", `{{ if eq .machine "desktop" }}{{ end }}`)

	labels := func(at object) (out []string) {
		for _, i := range asList(asObject(e.request("textDocument/completion", at))["items"]) {
			out = append(out, asString(asObject(i)["label"]))
		}
		return out
	}
	if got := fmt.Sprint(labels(e.at(uri, 0, 21))); got != "[desktop laptop]" {
		t.Errorf("completion: %s", got)
	}
	if r := e.request("textDocument/hover", e.at(uri, 0, 0)); r != nil {
		t.Errorf("hover outside of an action: %v", r)
	}
	if r := asList(e.request("textDocument/references", e.at(uri, 0, 12))); len(r) != 3 || asObject(r[1])["uri"] != other {
		t.Errorf("references: %v", r)
	}
	r := asObject(e.request("workspace/executeCommand", object{"command": InactiveCommand, "arguments": []any{uri, object{"machine": "x"}}}))
	if len(asList(r["ranges"])) != 1 {
		t.Errorf("inactive: %v", r)
	}
	if r := e.request("workspace/executeCommand", object{"command": ChoicesCommand, "arguments": []any{uri}}); !strings.Contains(fmt.Sprint(r), "[desktop lap laptop]") {
		t.Errorf("choices: %v", r)
	}
	if m := e.call("textDocument/formatting", object{"textDocument": object{"uri": uri}}); m.Error != nil {
		t.Error(m.Error)
	}
}

// TestZsh uses a script in place of zsh that fails for texts with "bad" and
// proves how it is called.
func TestZsh(t *testing.T) {
	t.Parallel()
	script := filepath.Join(t.TempDir(), "zsh")
	os.WriteFile(script, []byte(`#!/bin/sh
[ "$*" = "-f -n /dev/stdin" ] || { echo "/dev/stdin:1: called with $*" >&2; exit 1; }
n=$(grep -n -m1 -e bad -e open)
case "$n" in
*bad*) echo "/dev/stdin:${n%%:*}: parse error near bad" >&2; exit 1 ;;
*open*) printf "%s\n" "/dev/stdin:5: parse error near `+"\\`\\\\n'"+`" >&2; exit 1 ;;
esac
`), 0o755)
	e := startEditor(t, "", Options{Command: []string{}, Zsh: script})
	defer e.quit()
	const uri = "file:///p/dot_zshrc.tmpl"
	text := "a\n{{ if .x }}\n  bad 1\n{{ else }}\nbad 2 {{ .y }}\n{{ end }}\nbad 3\n"
	e.open(uri, "zsh", text)
	e.diagnostics(uri, "2:2 parse error near bad", "4:0 parse error near bad")
	e.change(uri, 2, "open\n{{ .y }}\n\n")
	e.diagnostics(uri, "0:0 parse error: unexpected end of file")
	e.change(uri, 3, "fine {{ .bad }}\n")
	e.diagnostics(uri)
	e.open("file:///p/a.sh.tmpl", "sh", "bad")
	e.diagnostics("file:///p/a.sh.tmpl")
}

func FuzzFilterEdits(f *testing.F) {
	f.Add("a {{ .x }} b\n{{ if y }}\n  c\n{{ end }}\n", "a xxxxxxxx b\n\tc\n", 0, 40)
	f.Add("{{a}}{{b}}", "", 0, 10)
	f.Fuzz(func(t *testing.T, text, replacement string, start, end int) {
		text, replacement = strings.ToValidUTF8(text, "?"), strings.ToValidUTF8(replacement, "?")
		s := newSnapshot(snapshot{profile: langGeneric()}, 1, text)
		if start < 0 || end < start || end > len(s.view.Text) {
			return
		}
		r := s.view.Lines.Range(tmpl.Span{Start: start, End: end})
		edits, ok := s.filterEdits([]any{object{"range": toRange(r), "newText": replacement}})
		if !ok {
			return
		}
		after := tmpl.Scan(apply(t, text, edits), s.opts)
		if len(after.Actions) != len(s.doc.Actions) {
			t.Fatalf("%q became %q", text, after.Text)
		}
		for i, a := range s.doc.Actions {
			if b := after.Actions[i]; text[a.Start:a.End] != after.Text[b.Start:b.End] {
				t.Fatalf("%q became %q", text, after.Text)
			}
		}
	})
}
