package proxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/lang"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// The test binary doubles as the wrapped server.
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_SERVER"); mode != "" {
		fakeServer(mode)
		return
	}
	os.Exit(m.Run())
}

var fakeWords = regexp.MustCompile(`BAD|WARN|x{4,}`)

// fakeServer reports BAD as an error, WARN as a warning and filler as noise.
// In "lua" mode it behaves like lua-language-server: silent about clean files
// and unchanged results, but with a diagnostic request that acts as a barrier.
func fakeServer(mode string) {
	if dir := os.Getenv("FAKE_PIDS"); dir != "" {
		os.WriteFile(filepath.Join(dir, strconv.Itoa(os.Getpid())), nil, 0o644)
	}
	out := jsonrpc.NewWriter(os.Stdout)
	in := jsonrpc.NewReader(os.Stdin)
	type doc struct {
		text    string
		version any
	}
	docs := map[string]*doc{}
	last := map[string]string{}
	var received []any

	publish := func(uri string) {
		d := docs[uri]
		lines := tmpl.NewLines(d.text)
		list := []object{}
		for _, m := range fakeWords.FindAllStringIndex(d.text, -1) {
			word := d.text[m[0]:m[1]]
			severity := 2
			if word == "BAD" {
				severity = 1
			}
			list = append(list, object{"range": lines.Range(tmpl.Span{Start: m[0], End: m[1]}), "severity": severity, "code": word, "message": word, "source": "fake"})
		}
		if mode == "lua" {
			key := string(jsonrpc.Marshal(list))
			if key == last[uri] || len(list) == 0 && last[uri] == "" {
				return
			}
			last[uri] = key
		}
		out.Send(jsonrpc.Notification("textDocument/publishDiagnostics", object{"uri": uri, "version": d.version, "diagnostics": list}))
	}

	for {
		m, err := in.Read()
		if mode == "stubborn" && (err != nil || m.Method == "exit") {
			time.Sleep(time.Minute)
		}
		if err != nil {
			return
		}
		received = append(received, json.RawMessage(m.Raw))
		p := asObject(decode(m.Params))
		uri := asString(asObject(p["textDocument"])["uri"])
		whole := func() tmpl.Range {
			return tmpl.NewLines(docs[uri].text).Range(tmpl.Span{Start: 0, End: len(docs[uri].text)})
		}
		switch m.Method {
		case "initialize":
			out.Send(jsonrpc.Response(m.ID, object{"serverInfo": object{"name": "fake"}, "capabilities": object{
				"textDocumentSync": 1, "renameProvider": true, "documentFormattingProvider": true, "definitionProvider": true,
				"completionProvider":     object{"triggerCharacters": []string{"-"}},
				"semanticTokensProvider": object{"full": object{"delta": true}},
			}}))
		case "initialized":
			if mode == "config" {
				out.Send(jsonrpc.Request(json.RawMessage(`7`), "workspace/configuration", object{"items": []object{{"section": "fake"}}}))
			}
		case "textDocument/didOpen", "textDocument/didChange":
			d := asObject(p["textDocument"])
			text := asString(d["text"])
			if changes := asList(p["contentChanges"]); changes != nil {
				text = asString(asObject(changes[0])["text"])
			}
			docs[uri] = &doc{text, d["version"]}
			publish(uri)
		case "textDocument/didClose":
			delete(docs, uri)
			delete(last, uri)
			out.Send(jsonrpc.Notification("textDocument/publishDiagnostics", object{"uri": uri, "diagnostics": []any{}}))
		case "textDocument/diagnostic":
			if mode == "lua" {
				publish(uri)
				out.Send(jsonrpc.Response(m.ID, object{"kind": "unchanged", "resultId": "x"}))
			} else {
				out.Send(jsonrpc.ErrorResponse(m.ID, jsonrpc.MethodNotFound, "unhandled"))
			}
		case "textDocument/formatting":
			// Trims lines, indents with a tab and drops repeated blank lines.
			var lines []string
			for _, l := range strings.Split(docs[uri].text, "\n") {
				body := strings.TrimSpace(l)
				if body != "" && strings.HasPrefix(l, " ") {
					body = "\t" + body
				}
				if body == "" && len(lines) > 0 && lines[len(lines)-1] == "" {
					continue
				}
				lines = append(lines, body)
			}
			out.Send(jsonrpc.Response(m.ID, []object{{"range": whole(), "newText": strings.Join(lines, "\n")}}))
		case "textDocument/rename":
			lines := tmpl.NewLines(docs[uri].text)
			edits := []object{}
			for _, at := range regexp.MustCompile(asString(p["fakePattern"])).FindAllStringIndex(docs[uri].text, -1) {
				edits = append(edits, object{"range": lines.Range(tmpl.Span{Start: at[0], End: at[1]}), "newText": p["newName"]})
			}
			out.Send(jsonrpc.Response(m.ID, object{"changes": object{uri: edits}}))
		case "textDocument/completion":
			at := object{"start": p["position"], "end": p["position"]}
			out.Send(jsonrpc.Response(m.ID, []object{
				{"label": "good", "textEdit": object{"range": at, "newText": "good"}},
				{"label": "xxxxxxxx"},
				{"label": "bad", "textEdit": object{"range": whole(), "newText": "x"}},
			}))
		case "textDocument/definition":
			out.Send(jsonrpc.Response(m.ID, object{"uri": uri, "range": whole()}))
		case "textDocument/semanticTokens/full":
			out.Send(jsonrpc.Response(m.ID, object{"data": p["fakeData"]}))
		case "fake/received":
			out.Send(jsonrpc.Response(m.ID, string(jsonrpc.Marshal(received)))) // as a string, so that nothing is translated
		case "fake/applyEdit":
			out.Send(jsonrpc.Request(json.RawMessage(`"edit"`), "workspace/applyEdit", object{"edit": object{"changes": object{uri: p["edits"]}}}))
			out.Send(jsonrpc.Response(m.ID, nil))
		case "fake/hang":
		case "fake/crash":
			os.Exit(3)
		case "shutdown":
			out.Send(jsonrpc.Response(m.ID, nil))
		case "exit":
			out.Close()
			<-out.Done()
			os.Exit(0)
		}
	}
}

func langGeneric() *lang.Profile { return lang.For("") }

func spanOf(text string) tmpl.Span { return tmpl.Span{Start: 0, End: len(text)} }
