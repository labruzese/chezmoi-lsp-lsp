package proxy

import (
	"sort"
	"strings"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/lang"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// snapshot is one version of a template document. It is immutable.
type snapshot struct {
	uri, path string
	childURI  string // what the wrapped server calls the file
	version   int
	file      chezmoi.File
	language  string
	profile   *lang.Profile
	opts      tmpl.Options
	doc       *tmpl.Doc
	view      *tmpl.View // what the wrapped server sees
}

func newSnapshot(base snapshot, version int, text string) *snapshot {
	s := base
	s.version = version
	s.doc = tmpl.Scan(text, s.opts)
	s.view = s.doc.Render(s.doc.MainSelection(), s.profile.Fill)
	return &s
}

func (s *snapshot) span(r tmpl.Range) tmpl.Span { return s.doc.Lines.Span(r) }

func toRange(r tmpl.Range) object {
	pos := func(p tmpl.Position) object { return object{"line": p.Line, "character": p.Character} }
	return object{"start": pos(r.Start), "end": pos(r.End)}
}

// filterEdits returns the edits with everything removed that would change a
// template action. ok is false if that is impossible without tearing an edit
// apart, in which case none may be applied.
func (s *snapshot) filterEdits(edits []any) (out []any, ok bool) {
	out = []any{}
	type change struct {
		span tmpl.Span
		text string
	}
	var changes []change
	for _, e := range edits {
		edit := asObject(e)
		r, valid := asRange(edit["range"])
		if !valid {
			return nil, false
		}
		text := asString(edit["newText"])
		span := s.span(r)
		if !s.view.Touches(span) {
			out = append(out, e)
			changes = append(changes, change{span, text})
			continue
		}
		// Split the edit; what it does to the filler is of no interest as long
		// as that is only whitespace.
		masked := s.view.Lines.Span(r)
		old := s.view.Text[masked.Start:masked.End]
		if strings.Contains(old, "\r\n") && !strings.Contains(text, "\r") {
			text = strings.ReplaceAll(text, "\n", "\r\n")
		}
		for _, h := range diff(old, text) {
			hr := s.view.Lines.Range(tmpl.Span{Start: masked.Start + h.start, End: masked.Start + h.end})
			span := s.span(hr)
			if s.view.Touches(span) {
				if strings.TrimSpace(old[h.start:h.end]) != "" || strings.TrimSpace(h.text) != "" {
					return nil, false
				}
				continue
			}
			ne := clone(edit)
			ne["range"], ne["newText"] = toRange(hr), h.text
			out = append(out, ne)
			changes = append(changes, change{span, h.text})
		}
	}

	// Belt and braces: apply the edits and check that every action survived.
	sort.SliceStable(changes, func(i, j int) bool { return changes[i].span.Start < changes[j].span.Start })
	var b strings.Builder
	pos := 0
	for _, c := range changes {
		if c.span.Start < pos {
			return nil, false // overlapping
		}
		b.WriteString(s.doc.Text[pos:c.span.Start])
		b.WriteString(c.text)
		pos = c.span.End
	}
	b.WriteString(s.doc.Text[pos:])
	after := tmpl.Scan(b.String(), s.opts)
	if len(after.Actions) != len(s.doc.Actions) || len(after.DirectiveLines) != len(s.doc.DirectiveLines) {
		return nil, false
	}
	for i, a := range s.doc.Actions {
		if s.doc.Text[a.Start:a.End] != after.Text[after.Actions[i].Start:after.Actions[i].End] {
			return nil, false
		}
	}
	return out, true
}

// keepDiagnostic decides whether a diagnostic of the wrapped server, given for
// the view, says anything about the real file.
func (s *snapshot) keepDiagnostic(view *tmpl.View, d object) bool {
	r, ok := asRange(d["range"])
	if !ok {
		return false
	}
	span := s.span(r)
	if view.Within(span) {
		return false
	}
	touch, line := s.profile.Noise(codeString(d["code"]))
	if touch && view.Touches(span) {
		return false
	}
	if line {
		first := s.doc.Lines.LineSpan(r.Start.Line)
		last := s.doc.Lines.LineSpan(r.End.Line)
		return !view.Touches(tmpl.Span{Start: first.Start, End: last.End})
	}
	return true
}

func (s *snapshot) filterDiagnostics(diagnostics []any) []any {
	out := []any{}
	for _, d := range diagnostics {
		if s.keepDiagnostic(s.view, asObject(d)) {
			out = append(out, d)
		}
	}
	return out
}

// touchesRange reports whether the range field of an item overlaps an action.
func (s *snapshot) touchesRange(v any) bool {
	r, ok := asRange(v)
	return ok && s.view.Touches(s.span(r))
}

// isFiller reports whether a name is nothing but filler.
func isFiller(name string) bool {
	return len(name) >= 4 && strings.Trim(name, string(tmpl.FillerChar)) == ""
}

// filterCompletion drops items that would edit an action or that merely
// complete filler. It accepts all three result shapes.
func (s *snapshot) filterCompletion(result any) any {
	filter := func(items []any) []any {
		out := []any{}
		for _, i := range items {
			item := asObject(i)
			if isFiller(asString(item["label"])) {
				continue
			}
			if e := asObject(item["textEdit"]); e != nil &&
				(s.touchesRange(e["range"]) || s.touchesRange(e["insert"]) || s.touchesRange(e["replace"])) {
				continue
			}
			if extra := asList(item["additionalTextEdits"]); len(extra) > 0 {
				kept, ok := s.filterEdits(extra)
				if !ok {
					continue
				}
				item["additionalTextEdits"] = kept
			}
			out = append(out, i)
		}
		return out
	}
	switch v := result.(type) {
	case []any:
		return filter(v)
	case object:
		if defaults := asObject(v["itemDefaults"]); defaults != nil {
			e := defaults["editRange"]
			o := asObject(e)
			if s.touchesRange(e) || s.touchesRange(o["insert"]) || s.touchesRange(o["replace"]) {
				delete(defaults, "editRange")
			}
		}
		v["items"] = filter(asList(v["items"]))
	}
	return result
}

// filterTokens removes semantic tokens inside actions.
func (s *snapshot) filterTokens(result any) any {
	o := asObject(result)
	data := asList(o["data"])
	if o == nil || len(data)%5 != 0 {
		return result
	}
	out := make([]any, 0, len(data))
	var cur, last tmpl.Position
	for i := 0; i < len(data); i += 5 {
		dl, _ := asInt(data[i])
		dc, _ := asInt(data[i+1])
		n, _ := asInt(data[i+2])
		if dl > 0 {
			cur = tmpl.Position{Line: cur.Line + dl, Character: dc}
		} else {
			cur.Character += dc
		}
		r := tmpl.Range{Start: cur, End: tmpl.Position{Line: cur.Line, Character: cur.Character + n}}
		if s.view.Touches(s.span(r)) {
			continue
		}
		dl, dc = cur.Line-last.Line, cur.Character
		if dl == 0 {
			dc -= last.Character
		}
		out = append(out, dl, dc, data[i+2], data[i+3], data[i+4])
		last = cur
	}
	o["data"] = out
	delete(o, "resultId") // deltas are not supported
	return o
}

// restoreNames replaces filler in symbol names by the template source.
func (s *snapshot) restoreNames(symbols []any) {
	for _, v := range symbols {
		sym := asObject(v)
		where := sym["selectionRange"]
		if where == nil {
			where = asObject(sym["location"])["range"]
		}
		if r, ok := asRange(where); ok && r.Start.Line == r.End.Line && s.touchesRange(where) &&
			strings.Contains(asString(sym["name"]), "xxxx") {
			span := s.span(r)
			if name := strings.TrimSpace(s.doc.Text[span.Start:span.End]); name != "" {
				sym["name"] = name
			}
		}
		s.restoreNames(asList(sym["children"]))
	}
}

// filterByPosition drops items whose range or position lies in an action.
func (s *snapshot) filterByPosition(result any) any {
	list, ok := result.([]any)
	if !ok {
		return result
	}
	out := []any{}
	for _, v := range list {
		item := asObject(v)
		if s.touchesRange(item["range"]) {
			continue
		}
		if p, ok := asPosition(item["position"]); ok {
			off := s.doc.Lines.Offset(p)
			if s.view.Touches(tmpl.Span{Start: off, End: off}) {
				continue
			}
		}
		out = append(out, v)
	}
	return out
}
