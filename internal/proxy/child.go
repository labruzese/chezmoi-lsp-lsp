package proxy

import (
	"encoding/json"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
)

// Handling of messages from the wrapped server.

func (s *Server) initialize(m *jsonrpc.Message) {
	params := asObject(decode(m.Params))
	if params == nil {
		params = object{}
	}
	caps := asObject(params["capabilities"])
	if caps == nil {
		caps = object{}
		params["capabilities"] = caps
	}
	general := asObject(caps["general"])
	if general == nil {
		general = object{}
		caps["general"] = general
	}
	// Masking preserves UTF-16 offsets, not those of other encodings.
	general["positionEncodings"] = []string{"utf-16"}
	s.init = jsonrpc.Marshal(params)
	s.initID = m.ID
	if s.child == nil {
		s.finishInitialize(nil)
		return
	}
	s.requests[string(m.ID)] = pending{method: "initialize"}
	s.child.send(&jsonrpc.Message{JSONRPC: "2.0", ID: m.ID, Method: m.Method, Params: s.init})
}

// finishInitialize answers the editor's initialize request with the
// capabilities of both servers combined. result is nil if the wrapped server
// is not available.
func (s *Server) finishInitialize(result object) {
	id := s.initID
	s.initID = nil
	s.childCaps = asObject(result["capabilities"])
	caps := clone(s.childCaps)
	caps["positionEncoding"] = "utf-16"

	sync := object{"openClose": true, "change": 1}
	switch v := caps["textDocumentSync"].(type) {
	case json.Number:
		if n, _ := asInt(v); n > 0 {
			sync["change"] = n
			sync["save"] = true
		}
	case object:
		sync = clone(v)
		sync["openClose"] = true
		if n, _ := asInt(sync["change"]); n == 0 {
			sync["change"] = 1
		}
	}
	if sync["save"] == nil || sync["save"] == false {
		sync["save"] = true // saving refreshes the template data
	}
	caps["textDocumentSync"] = sync

	extend := func(name, list string, chars ...string) {
		provider := clone(asObject(caps[name]))
		all := append([]any{}, asList(provider[list])...)
		for _, c := range chars {
			known := false
			for _, have := range all {
				known = known || have == c
			}
			if !known {
				all = append(all, c)
			}
		}
		provider[list] = all
		caps[name] = provider
	}
	extend("completionProvider", "triggerCharacters", ".", "$", `"`)
	extend("signatureHelpProvider", "triggerCharacters", " ", "(")
	for _, name := range []string{"hoverProvider", "definitionProvider", "referencesProvider"} {
		if caps[name] == nil || caps[name] == false {
			caps[name] = true
		}
	}
	if own := s.commands(); len(own) > 0 {
		commands := clone(asObject(caps["executeCommandProvider"]))
		commands["commands"] = append(append([]any{}, asList(commands["commands"])...), own...)
		caps["executeCommandProvider"] = commands
	}
	if tokens := asObject(caps["semanticTokensProvider"]); tokens != nil {
		caps["semanticTokensProvider"] = withoutDelta(tokens)
	}

	name := "chezmoi-lsp-lsp"
	if child := asString(asObject(result["serverInfo"])["name"]); child != "" {
		name += " (" + child + ")"
	}
	out := clone(result)
	out["capabilities"] = caps
	out["serverInfo"] = object{"name": name, "version": s.opts.Version}
	s.respond(id, out)
	if s.child == nil && len(s.opts.Command) > 0 {
		s.showMessage(1, "cannot run "+s.opts.Command[0]+"; only template features are available")
	}
}

// withoutDelta removes support for incremental semantic tokens, which cannot
// be filtered.
func withoutDelta(options object) object {
	if full := asObject(options["full"]); full != nil {
		options = clone(options)
		options["full"] = true
	}
	return options
}

// sendClient forwards a message with the wrapped server's names for template
// files replaced by the real ones.
func (s *Server) sendClient(m *jsonrpc.Message) {
	if len(s.byChild) == 0 {
		s.client.Send(m)
		return
	}
	c := *m
	c.Raw = nil
	if m.Params != nil {
		c.Params = jsonrpc.Marshal(s.toClientURIs(decode(m.Params)))
	}
	if m.Result != nil {
		c.Result = jsonrpc.Marshal(s.toClientURIs(decode(m.Result)))
	}
	s.client.Send(&c)
}

func (s *Server) toClientURIs(v any) any {
	return mapURIs(v, func(uri string) (string, bool) {
		if d := s.byChild[uriKey(uri)]; d != nil {
			return d.uri, true
		}
		return "", false
	})
}

func (s *Server) fromChild(m *jsonrpc.Message) {
	switch {
	case m.IsResponse():
		s.childResponse(m)
	case m.IsRequest():
		s.childRequest(m)
	case m.Method == "textDocument/publishDiagnostics":
		params := asObject(decode(m.Params))
		d := s.byChild[uriKey(asString(params["uri"]))]
		if d == nil {
			s.sendClient(m)
			return
		}
		// Out-of-date diagnostics are kept too: a server may stay silent if
		// the next version has the same ones.
		d.childDiagnostics = asList(s.toClientURIs(params["diagnostics"]))
		if !s.checking(d) {
			s.publish(d)
		}
	default:
		s.sendClient(m)
	}
}

func (s *Server) childRequest(m *jsonrpc.Message) {
	switch m.Method {
	case "client/registerCapability":
		params := asObject(decode(m.Params))
		for _, v := range asList(params["registrations"]) {
			r := asObject(v)
			s.dynamic[asString(r["method"])] = true
			if options := asObject(r["registerOptions"]); options != nil && asString(r["method"]) == "textDocument/semanticTokens" {
				r["registerOptions"] = withoutDelta(options)
			}
		}
		c := *m
		c.Raw, c.Params = nil, jsonrpc.Marshal(params)
		m = &c
	case "client/unregisterCapability":
		for _, v := range asList(asObject(decode(m.Params))["unregisterations"]) {
			delete(s.dynamic, asString(asObject(v)["method"]))
		}
	case "workspace/applyEdit":
		params := asObject(s.toClientURIs(decode(m.Params)))
		if !s.filterWorkspaceEdit(asObject(params["edit"]), nil) {
			s.child.send(jsonrpc.Response(m.ID, object{"applied": false, "failureReason": refusal}))
			s.showMessage(2, refusal)
			return
		}
		s.childRequests[string(m.ID)] = m.Method
		s.client.Send(&jsonrpc.Message{JSONRPC: "2.0", ID: m.ID, Method: m.Method, Params: jsonrpc.Marshal(params)})
		return
	}
	s.childRequests[string(m.ID)] = m.Method
	s.sendClient(m)
}

const refusal = "refused an edit that would change template code"

func (s *Server) childResponse(m *jsonrpc.Message) {
	id := string(m.ID)
	p, ok := s.requests[id]
	if !ok {
		return // already answered
	}
	delete(s.requests, id)
	if p.method == "initialize" {
		if m.Error != nil {
			s.client.Send(m)
			return
		}
		s.finishInitialize(asObject(decode(m.Result)))
		return
	}
	if m.Error != nil || len(s.byChild) == 0 && p.snap == nil {
		s.client.Send(m)
		return
	}
	result := s.toClientURIs(decode(m.Result))
	result, message := s.filterResult(p, result)
	if message != "" {
		if p.method == "textDocument/rename" {
			s.fail(m.ID, jsonrpc.RequestFailed, message)
			return
		}
		s.showMessage(2, message)
	}
	s.respond(m.ID, result)
}

// filterResult removes from a result whatever does not apply to the real
// file. A message means that the result was refused.
func (s *Server) filterResult(p pending, result any) (any, string) {
	if result == nil {
		return nil, ""
	}
	// These can concern any file.
	switch p.method {
	case "textDocument/rename":
		if !s.filterWorkspaceEdit(asObject(result), p.snap) {
			return nil, refusal
		}
		return result, ""
	case "textDocument/codeAction":
		out := []any{}
		for _, v := range asList(result) {
			if edit := asObject(asObject(v)["edit"]); edit == nil || s.filterWorkspaceEdit(edit, p.snap) {
				out = append(out, v)
			}
		}
		return out, ""
	case "codeAction/resolve":
		if edit := asObject(asObject(result)["edit"]); edit != nil && !s.filterWorkspaceEdit(edit, nil) {
			delete(asObject(result), "edit")
			return result, refusal
		}
		return result, ""
	}
	if p.snap == nil {
		return result, ""
	}
	switch p.method {
	case "textDocument/completion":
		return p.snap.filterCompletion(result), ""
	case "completionItem/resolve":
		if kept, ok := p.snap.filterCompletion([]any{result}).([]any); ok && len(kept) == 0 {
			delete(asObject(result), "additionalTextEdits")
			delete(asObject(result), "textEdit")
		}
		return result, ""
	case "textDocument/formatting", "textDocument/rangeFormatting", "textDocument/rangesFormatting",
		"textDocument/onTypeFormatting", "textDocument/willSaveWaitUntil":
		edits, ok := p.snap.filterEdits(asList(result))
		if !ok {
			return nil, "not formatted: the result would change template code"
		}
		return edits, ""
	case "textDocument/semanticTokens/full", "textDocument/semanticTokens/range":
		return p.snap.filterTokens(result), ""
	case "textDocument/documentSymbol":
		p.snap.restoreNames(asList(result))
	case "textDocument/diagnostic":
		if report := asObject(result); report["items"] != nil {
			report["items"] = p.snap.filterDiagnostics(asList(report["items"]))
		}
	case "textDocument/inlayHint", "textDocument/documentHighlight", "textDocument/documentLink", "textDocument/documentColor":
		return p.snap.filterByPosition(result), ""
	case "textDocument/prepareRename":
		o := asObject(result)
		if p.snap.touchesRange(result) || p.snap.touchesRange(o["range"]) {
			return nil, ""
		}
	}
	return result, ""
}

// filterWorkspaceEdit filters the edits of all open templates in place. It
// returns false if the edit cannot be applied as a whole. snap is the version
// of its document that the edit was made for.
func (s *Server) filterWorkspaceEdit(edit object, snap *snapshot) bool {
	filter := func(uri string, edits []any) ([]any, bool) {
		key := uriKey(uri)
		if snap != nil && uriKey(snap.uri) == key {
			return snap.filterEdits(edits)
		}
		if d := s.docs[key]; d != nil {
			return d.filterEdits(edits)
		}
		return edits, true
	}
	changes := asObject(edit["changes"])
	for uri, v := range changes {
		kept, ok := filter(uri, asList(v))
		if !ok {
			return false
		}
		changes[uri] = kept
	}
	for _, v := range asList(edit["documentChanges"]) {
		change := asObject(v)
		if change["edits"] == nil {
			continue // creates, renames or deletes a file
		}
		kept, ok := filter(asString(asObject(change["textDocument"])["uri"]), asList(change["edits"]))
		if !ok {
			return false
		}
		change["edits"] = kept
	}
	return true
}

// childExited keeps the session going with only the template features.
func (s *Server) childExited(err error) {
	s.child = nil
	s.stopChecker()
	if s.initID != nil {
		s.finishInitialize(nil)
	}
	for id, p := range s.requests {
		if p.method == "initialize" {
			continue
		}
		if p.method == "shutdown" {
			s.respond(json.RawMessage(id), nil)
		} else {
			s.fail(json.RawMessage(id), jsonrpc.InternalError, "the wrapped language server exited")
		}
	}
	s.requests = map[string]pending{}
	if s.shutdown {
		return
	}
	s.opts.Logf("wrapped server exited: %v", err)
	s.showMessage(1, s.opts.Command[0]+" exited; only template features are left")
	for _, d := range s.docs {
		d.childDiagnostics, d.variantDiagnostics = nil, nil
		s.publish(d)
	}
}
