// Package features answers editor requests about the template language.
package features

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// Context is everything known about a template file.
type Context struct {
	Doc     *tmpl.Doc
	Dialect chezmoi.Dialect
	File    chezmoi.File
	Path    string
	Env     chezmoi.Env
	// Templates maps the names of shared templates to paths.
	Templates map[string]string
	// Uses lists the uses of data keys in the source tree. If it is nil only
	// those in this file are known.
	Uses func() []Use
}

// LSP result types, reduced to the fields used here.
type (
	// Markup is Markdown text.
	Markup struct {
		Kind  string `json:"kind"`
		Value string `json:"value"`
	}
	// TextEdit replaces a range.
	TextEdit struct {
		Range   tmpl.Range `json:"range"`
		NewText string     `json:"newText"`
	}
	// CompletionItem is one suggestion.
	CompletionItem struct {
		Label         string         `json:"label"`
		Kind          int            `json:"kind"`
		Detail        string         `json:"detail,omitempty"`
		Documentation *Markup        `json:"documentation,omitempty"`
		FilterText    string         `json:"filterText,omitempty"`
		SortText      string         `json:"sortText,omitempty"`
		TextEdit      TextEdit       `json:"textEdit"`
		Data          map[string]any `json:"data"`
	}
	// Hover is a tooltip.
	Hover struct {
		Contents Markup     `json:"contents"`
		Range    tmpl.Range `json:"range"`
	}
	// SignatureHelp describes the function being called.
	SignatureHelp struct {
		Signatures      []Signature `json:"signatures"`
		ActiveSignature int         `json:"activeSignature"`
		ActiveParameter int         `json:"activeParameter"`
	}
	// Signature is one way to call a function.
	Signature struct {
		Label         string      `json:"label"`
		Documentation *Markup     `json:"documentation,omitempty"`
		Parameters    []Parameter `json:"parameters"`
	}
	// Parameter is a span of the label in UTF-16 units.
	Parameter struct {
		Label [2]int `json:"label"`
	}
	// Location is a range in a file. An empty Path means the file itself.
	Location struct {
		Path  string
		Range tmpl.Range
	}
	// Diagnostic is a problem.
	Diagnostic struct {
		Range    tmpl.Range `json:"range"`
		Severity int        `json:"severity"`
		Code     string     `json:"code,omitempty"`
		Source   string     `json:"source"`
		Message  string     `json:"message"`
	}
)

// Marker identifies completion items made by this program.
const Marker = "chezmoi-lsp-lsp"

// Completion item kinds.
const (
	kindFunction = 3
	kindField    = 5
	kindVariable = 6
	kindModule   = 9
	kindProperty = 10
	kindValue    = 12
	kindKeyword  = 14
	kindFile     = 17
)

func markdown(s string) *Markup {
	if s == "" {
		return nil
	}
	return &Markup{"markdown", s}
}

// lookup walks the data. found is false if a key is missing from a map; ok is
// false if a value on the way is not a map or the data is unknown.
func lookup(data map[string]any, path []string) (value any, found, ok bool) {
	if data == nil {
		return nil, false, false
	}
	value = data
	for _, key := range path {
		m, isMap := value.(map[string]any)
		if !isMap {
			return nil, false, false
		}
		if value, found = m[key]; !found {
			return nil, false, true
		}
	}
	return value, true, true
}

func typeName(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "bool"
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return "float"
		}
		return "int"
	case []any:
		return "list"
	case map[string]any:
		return "map"
	}
	return "value"
}

const maxValue = 600

func formatValue(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if enc.Encode(v) != nil {
		return ""
	}
	s := strings.TrimSpace(b.String())
	if len(s) > maxValue {
		n := maxValue
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n] + "\n…"
	}
	return s
}

// target is what the cursor is on.
type target struct {
	action *tmpl.Action
	index  int
	tokens []tmpl.Token
	scope  tmpl.Scope
}

func (c *Context) at(off int) *target {
	i := c.Doc.ActionIndex(off)
	if i < 0 {
		return nil
	}
	a := &c.Doc.Actions[i]
	return &target{a, i, c.Doc.Tokens(a), c.scope(i)}
}

// scope returns the scope of an action. In a shared template the root is
// assumed to be the template data, which is only good enough for suggestions.
func (c *Context) scope(i int) tmpl.Scope {
	return c.Doc.ScopeAt(i, c.Dialect == chezmoi.GoTmpl)
}

func fieldNames(fields []tmpl.Token) []string {
	out := []string{}
	for _, f := range fields {
		out = append(out, f.Text[1:])
	}
	return out
}

var keywords = map[string]string{
	"if":       "`{{ if pipeline }} … {{ else }} … {{ end }}`\n\nRenders the first part if the value is not empty.",
	"else":     "`{{ else }}`, `{{ else if pipeline }}` or `{{ else with pipeline }}`",
	"end":      "`{{ end }}` closes the innermost block.",
	"range":    "`{{ range pipeline }} … {{ end }}`\n\nRepeats the block with `.` set to each element. `{{ range $key, $value := pipeline }}` declares variables instead. An `{{ else }}` part is used if there are no elements.",
	"with":     "`{{ with pipeline }} … {{ end }}`\n\nIf the value is not empty, renders the block with `.` set to it.",
	"define":   "`{{ define \"name\" }} … {{ end }}` defines a named template.",
	"block":    "`{{ block \"name\" pipeline }} … {{ end }}` defines a template and executes it in place.",
	"template": "`{{ template \"name\" pipeline }}` executes a named template with `.` set to the value. Without a value, `.` is nil.",
	"break":    "`{{ break }}` ends the innermost `range`.",
	"continue": "`{{ continue }}` starts the next iteration of the innermost `range`.",
}

var directives = map[string]struct {
	doc    string
	values []string
}{
	"left-delimiter":      {"Left delimiter for this file, instead of `{{`.", nil},
	"right-delimiter":     {"Right delimiter for this file, instead of `}}`.", nil},
	"encoding":            {"Encoding of the result.", []string{"utf-8", "utf-8-bom", "utf-16-be", "utf-16-be-bom", "utf-16-le", "utf-16-le-bom"}},
	"format-indent":       {"Indent used by `toJson`, `toToml` and `toYaml`, as a string.", nil},
	"format-indent-width": {"Indent used by `toJson`, `toToml` and `toYaml`, as a number of spaces.", nil},
	"line-endings":        {"Line endings of the result.", []string{"crlf", "lf", "native"}},
	"missing-key":         {"What to do if a map has no such key.", []string{"error", "invalid", "zero"}},
}

// Complete returns suggestions at off, which must be inside an action or on a
// directive line.
func (c *Context) Complete(off int) []CompletionItem {
	items := []CompletionItem{}
	if c.Doc.InDirective(off) {
		return c.completeDirective(off)
	}
	t := c.at(off)
	if t == nil || t.action.Kind == tmpl.Comment {
		return items
	}
	add := func(span tmpl.Span, item CompletionItem) {
		item.TextEdit = TextEdit{c.Doc.Lines.Range(span), item.Label}
		item.Data = map[string]any{Marker: true}
		items = append(items, item)
	}
	var cur *tmpl.Token
	before := t.tokens
	for i := range t.tokens {
		if t.tokens[i].Start >= off {
			before = t.tokens[:i]
			break
		}
		if t.tokens[i].Start < off && off <= t.tokens[i].End {
			cur = &t.tokens[i]
			before = t.tokens[:i+1]
			break
		}
	}

	if cur != nil && cur.Kind == tmpl.TokString {
		if off == cur.End && !cur.Unterminated {
			return items
		}
		if len(before) >= 2 && takesTemplate(before[len(before)-2]) {
			end := cur.End
			if !cur.Unterminated {
				end--
			} else {
				end = off
			}
			for _, name := range c.templateNames() {
				kind := kindFile
				if c.Templates[name] == "" {
					kind = kindModule
				}
				add(tmpl.Span{Start: cur.Start + 1, End: end}, CompletionItem{Label: name, Kind: kind})
			}
		} else if key, ok := comparedAt(t, *cur); ok {
			end := off
			if !cur.Unterminated {
				end = cur.End - 1
			}
			c.completeValue(key, tmpl.Span{Start: cur.Start + 1, End: end}, add)
		}
		return items
	}
	if cur != nil && cur.Kind == tmpl.TokNumber {
		return items
	}

	// A path: complete its last field.
	if cur != nil && (cur.Kind == tmpl.TokField || cur.Kind == tmpl.TokDot) {
		all := tmpl.Paths(before)
		path := all[len(all)-1]
		base := t.scope.Resolve(path)
		fields := fieldNames(path.Fields)
		start := cur.Start + 1
		if cur.Kind == tmpl.TokField {
			fields = fields[:len(fields)-1]
		} else if cur.Joined && len(before) >= 2 {
			// "$x." and ".a." end in a lone dot.
			switch prev := before[len(before)-2]; prev.Kind {
			case tmpl.TokVariable, tmpl.TokField, tmpl.TokRParen:
				path = all[len(all)-2]
				base = t.scope.Resolve(path)
				fields = fieldNames(path.Fields)
			}
		}
		if !base.Known {
			return items
		}
		end := cur.End
		for _, m := range c.members(append(append([]string{}, base.Path...), fields...)) {
			add(tmpl.Span{Start: start, End: end}, m)
		}
		return items
	}

	span := tmpl.Span{Start: off, End: off}
	if cur != nil && (cur.Kind == tmpl.TokIdent || cur.Kind == tmpl.TokVariable) {
		span = cur.Span
		before = before[:len(before)-1]
	}
	if cur == nil || cur.Kind != tmpl.TokIdent {
		seen := map[string]bool{}
		for i := len(t.scope.Vars) - 1; i >= 0; i-- {
			if v := t.scope.Vars[i]; !seen[v.Name] {
				seen[v.Name] = true
				item := CompletionItem{Label: v.Name, Kind: kindVariable, SortText: "0" + v.Name}
				if v.Ref.Known {
					item.Detail = "." + strings.Join(v.Ref.Path, ".")
				}
				add(span, item)
			}
		}
		if cur != nil && cur.Kind == tmpl.TokVariable {
			return items
		}
	}
	if len(before) == 0 {
		for word, doc := range keywords {
			if (word == "break" || word == "continue") && !t.scope.InLoop {
				continue
			}
			add(span, CompletionItem{Label: word, Kind: kindKeyword, Documentation: markdown(doc), SortText: "1" + word})
		}
	} else if before[0].Text == "else" && len(before) == 1 {
		for _, word := range []string{"if", "with"} {
			add(span, CompletionItem{Label: word, Kind: kindKeyword, SortText: "1" + word})
		}
		return items
	}
	for _, f := range chezmoi.Functions(c.Dialect) {
		if f.Init && !c.File.Config {
			continue
		}
		add(span, CompletionItem{Label: f.Name, Kind: kindFunction, Detail: f.Signature, Documentation: markdown(functionDoc(f)), SortText: "2" + f.Name})
	}
	if span.Start == span.End && t.scope.Dot.Known {
		for _, m := range c.members(t.scope.Dot.Path) {
			m.FilterText = "." + m.Label
			m.Label = "." + m.Label
			m.SortText = "0" + m.Label
			add(span, m)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].SortText < items[j].SortText })
	return items
}

// completeValue offers what key is compared with elsewhere, and its value on
// this machine.
func (c *Context) completeValue(key string, span tmpl.Span, add func(tmpl.Span, CompletionItem)) {
	here := c.Doc.Lines.Range(tmpl.Span{Start: span.Start - 1, End: span.Start}).Start
	var uses []Use
	for _, u := range c.uses() {
		if u.Path != c.Path || u.Range.Start != here { // not what is being typed
			uses = append(uses, u)
		}
	}
	current, known := c.current(key)
	values := valuesOf(uses, key)
	if known {
		found := false
		for _, v := range values {
			found = found || v.Value == current
		}
		if !found {
			values = append(values, Value{Value: current})
		}
	}
	for i, v := range values {
		if v.Value == "" || strings.ContainsAny(v.Value, "\"\\`\n") {
			continue
		}
		item := CompletionItem{Label: v.Value, Kind: kindValue, SortText: fmt.Sprintf("%04d", i)}
		if known && v.Value == current {
			item.Detail = "this machine"
		} else {
			item.Detail = countFiles(v.Files)
		}
		add(span, item)
	}
}

func countFiles(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprint(n, " files")
}

func takesTemplate(t tmpl.Token) bool {
	return t.Kind == tmpl.TokIdent && (t.Text == "template" || t.Text == "includeTemplate")
}

// members lists the keys below a path of the data.
func (c *Context) members(path []string) []CompletionItem {
	var out []CompletionItem
	seen := map[string]bool{}
	value, _, _ := lookup(c.Env.Data, path)
	m, _ := value.(map[string]any)
	for key, v := range m {
		if !isIdentifier(key) {
			continue // only reachable with index
		}
		seen[key] = true
		item := CompletionItem{Label: key, Kind: kindField, Detail: typeName(v)}
		if _, isMap := v.(map[string]any); isMap {
			item.Kind = kindModule
		}
		if doc := chezmoi.FindVariable(append(append([]string{}, path...), key)); doc != nil {
			item.Documentation = markdown(doc.Doc)
		}
		out = append(out, item)
	}
	if c.Dialect == chezmoi.Chezmoi {
		prefix := strings.Join(append([]string{""}, path...), ".") + "."
		for _, v := range chezmoi.Variables() {
			rest, ok := strings.CutPrefix(v.Name, prefix)
			if !ok {
				continue
			}
			key, tail, nested := strings.Cut(rest, ".")
			if seen[key] || tail != "" && !nested {
				continue
			}
			seen[key] = true
			item := CompletionItem{Label: key, Kind: kindField, Detail: v.Type, Documentation: markdown(v.Doc)}
			if nested {
				item.Kind, item.Detail, item.Documentation = kindModule, "object", nil
			}
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out
}

func isIdentifier(s string) bool {
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= 0x80 || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return s != ""
}

func (c *Context) completeDirective(off int) []CompletionItem {
	items := []CompletionItem{}
	line := c.Doc.Lines.LineSpan(c.Doc.Lines.LineOf(off))
	text := c.Doc.Text[line.Start:off]
	i := strings.LastIndex(text, "chezmoi:template:")
	if i < 0 {
		return items
	}
	text = text[i+len("chezmoi:template:"):]
	word := text[strings.LastIndexByte(text, ' ')+1:]
	key, value, hasValue := strings.Cut(word, "=")
	add := func(label, prefix, insert, doc string, kind int) {
		items = append(items, CompletionItem{
			Label: label, Kind: kind, Documentation: markdown(doc), Data: map[string]any{Marker: true},
			TextEdit: TextEdit{c.Doc.Lines.Range(tmpl.Span{Start: off - len(prefix), End: off}), insert},
		})
	}
	if hasValue {
		for _, v := range directives[key].values {
			add(v, value, v, "", kindValue)
		}
		return items
	}
	for name, d := range directives {
		add(name, word, name+"=", d.doc, kindProperty)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}

// templateNames lists shared templates and those defined in the file.
func (c *Context) templateNames() []string {
	var out []string
	for name := range c.Templates {
		out = append(out, name)
	}
	for name := range c.defined() {
		if c.Templates[name] == "" {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// defined maps the names of the file's own templates to their name tokens.
func (c *Context) defined() map[string]tmpl.Span {
	out := map[string]tmpl.Span{}
	for i := range c.Doc.Actions {
		a := &c.Doc.Actions[i]
		if a.Kind != tmpl.Define && a.Kind != tmpl.Block {
			continue
		}
		if toks := c.Doc.Tokens(a); len(toks) > 1 && toks[1].Kind == tmpl.TokString {
			out[toks[1].Value()] = toks[1].Span
		}
	}
	return out
}

func functionDoc(f *chezmoi.Function) string {
	doc := f.Doc
	if f.Init {
		doc = "*Only available in the config file template.*\n\n" + doc
	}
	if f.URL != "" {
		doc = strings.TrimSpace(doc + "\n\n[" + f.Origin + " documentation](" + f.URL + ")")
	}
	return doc
}

// Hover describes the token at off.
func (c *Context) Hover(off int) *Hover {
	t := c.at(off)
	if t == nil {
		return nil
	}
	for i, tok := range t.tokens {
		if off < tok.Start || off >= tok.End {
			continue
		}
		show := func(span tmpl.Span, text string) *Hover {
			return &Hover{Markup{"markdown", text}, c.Doc.Lines.Range(span)}
		}
		switch tok.Kind {
		case tmpl.TokIdent:
			if doc := keywords[tok.Text]; doc != "" && (i == 0 || i == 1 && t.tokens[0].Text == "else") {
				return show(tok.Span, doc)
			}
			if f := chezmoi.Functions(c.Dialect)[tok.Text]; f != nil {
				return show(tok.Span, "```\n"+f.Signature+"\n```\n\n"+functionDoc(f))
			}
		case tmpl.TokString:
			if i > 0 && takesTemplate(t.tokens[i-1]) {
				if path := c.Templates[tok.Value()]; path != "" {
					return show(tok.Span, "Shared template `"+path+"`")
				}
			}
			if key, ok := comparedAt(t, tok); ok {
				return show(tok.Span, c.describeValue(key, tok.Value()))
			}
		case tmpl.TokField, tmpl.TokVariable:
			return c.hoverPath(t, off, show)
		}
	}
	return nil
}

// pathAt returns the full path of the key at off, up to the cursor, and its
// place. It is nil if there is none whose origin is known.
func (c *Context) pathAt(t *target, off int) ([]string, tmpl.Span) {
	for _, p := range tmpl.Paths(t.tokens) {
		if off < p.Span.Start || off >= p.Span.End {
			continue
		}
		base := t.scope.Resolve(p)
		if !base.Known {
			break
		}
		path := append([]string{}, base.Path...)
		span := p.Span
		for _, f := range p.Fields {
			if f.Start > off {
				break
			}
			path = append(path, f.Text[1:])
			span.End = f.End
		}
		return path, span
	}
	return nil, tmpl.Span{}
}

func (c *Context) hoverPath(t *target, off int, show func(tmpl.Span, string) *Hover) *Hover {
	path, span := c.pathAt(t, off)
	if path == nil {
		return nil
	}
	if len(path) == 0 {
		return show(span, "The template data")
	}
	key := strings.Join(path, ".")
	text := "`." + key + "`"
	value, found, _ := lookup(c.Env.Data, path)
	doc := chezmoi.FindVariable(path)
	if c.Dialect != chezmoi.Chezmoi {
		doc = nil
	}
	var compared []string
	for _, v := range valuesOf(c.uses(), key) {
		compared = append(compared, fmt.Sprintf("- `%q` in %s", v.Value, countFiles(v.Files)))
	}
	switch {
	case found:
		text += " " + typeName(value) + "\n\n```json\n" + formatValue(value) + "\n```"
	case doc != nil:
		text += " " + doc.Type
	case len(compared) == 0:
		return nil
	case c.Env.Data != nil:
		text += "\n\nNot in the template data of this machine."
	}
	if doc != nil {
		text += "\n\n" + doc.Doc
	}
	if len(compared) > 0 {
		text += "\n\nCompared with:\n" + strings.Join(compared, "\n")
	}
	return show(span, text)
}

// describeValue explains a string that key is compared with.
func (c *Context) describeValue(key, value string) string {
	files := 0
	for _, v := range valuesOf(c.uses(), key) {
		if v.Value == value {
			files = v.Files
		}
	}
	text := fmt.Sprintf("`.%s` is compared with `%q` in %s.", key, value, countFiles(files))
	if current, ok := c.current(key); ok {
		if current == value {
			text += "\n\nThis is the value on this machine."
		} else {
			text += fmt.Sprintf("\n\nOn this machine it is `%q`.", current)
		}
	}
	return text
}

// Signature describes the innermost function call around off.
func (c *Context) Signature(off int) *SignatureHelp {
	t := c.at(off)
	if t == nil {
		return nil
	}
	type call struct {
		f    *chezmoi.Function
		args int
		any  bool
	}
	stack := []call{{}}
	for i, tok := range t.tokens {
		if tok.Start >= off {
			break
		}
		top := &stack[len(stack)-1]
		switch tok.Kind {
		case tmpl.TokLParen:
			stack = append(stack, call{})
			continue
		case tmpl.TokRParen:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
				top = &stack[len(stack)-1]
			}
		case tmpl.TokPipe:
			*top = call{}
			continue
		case tmpl.TokOther:
			if tok.Text == ":=" || tok.Text == "=" {
				*top = call{}
			}
			continue
		}
		if tok.Joined && (tok.Kind == tmpl.TokField || tok.Kind == tmpl.TokDot) && i > 0 {
			continue // continues the previous argument
		}
		if !top.any {
			if tok.Kind == tmpl.TokIdent {
				if _, isKeyword := keywords[tok.Text]; isKeyword {
					continue
				}
				top.f = chezmoi.Functions(c.Dialect)[tok.Text]
			}
			top.any = true
			if off <= tok.End {
				top.f = nil // still typing the name
			}
			continue
		}
		end := tok.End
		for _, next := range t.tokens[i+1:] {
			if !next.Joined || next.Kind != tmpl.TokField && next.Kind != tmpl.TokDot {
				break
			}
			end = next.End
		}
		if off > end {
			top.args++
		}
	}
	for i := len(stack) - 1; i >= 0; i-- {
		f := stack[i].f
		if f == nil || len(f.Params) == 0 {
			if stack[i].any {
				return nil
			}
			continue
		}
		sig := Signature{Label: f.Signature, Documentation: markdown(functionDoc(f))}
		pos := len(f.Name)
		for _, p := range f.Params {
			at := pos + strings.Index(f.Signature[pos:], p)
			start := tmpl.Len16(f.Signature[:at])
			sig.Parameters = append(sig.Parameters, Parameter{[2]int{start, start + tmpl.Len16(p)}})
			pos = at + len(p)
		}
		active := stack[i].args
		if last := len(f.Params) - 1; active > last && strings.Contains(f.Params[last], "...") {
			active = last
		}
		return &SignatureHelp{Signatures: []Signature{sig}, ActiveParameter: active}
	}
	return nil
}

// Definition finds where the thing at off is defined.
func (c *Context) Definition(off int) []Location {
	t := c.at(off)
	if t == nil {
		return nil
	}
	if path, _ := c.pathAt(t, off); len(path) > 0 && path[0] != "chezmoi" && c.Dialect == chezmoi.Chezmoi {
		var out []Location
		for _, p := range chezmoi.FindKey(c.Env, path) {
			line := tmpl.Position{Line: p.Line}
			out = append(out, Location{p.Path, tmpl.Range{Start: line, End: line}})
		}
		if out != nil {
			return out
		}
	}
	for i, tok := range t.tokens {
		if off < tok.Start || off > tok.End {
			continue
		}
		switch {
		case tok.Kind == tmpl.TokVariable && tok.Text != "$":
			if v := t.scope.Var(tok.Text); v != nil {
				return []Location{{Range: c.Doc.Lines.Range(v.Decl)}}
			}
			return []Location{{Range: c.Doc.Lines.Range(tok.Span)}}
		case tok.Kind == tmpl.TokString && i > 0 && t.tokens[i-1].Kind == tmpl.TokIdent:
			name, function := tok.Value(), t.tokens[i-1].Text
			if function == "template" {
				if span, ok := c.defined()[name]; ok {
					return []Location{{Range: c.Doc.Lines.Range(span)}}
				}
			}
			if function == "template" || function == "includeTemplate" {
				if path := c.Templates[name]; path != "" {
					return []Location{{Path: path}}
				}
			}
			if (function == "include" || function == "includeTemplate") && c.Dialect == chezmoi.Chezmoi && name != "" {
				path := filepath.FromSlash(name)
				if !filepath.IsAbs(path) {
					if c.Env.Root.Dir == "" {
						return nil
					}
					path = filepath.Join(c.Env.Root.Dir, path)
				}
				if info, err := os.Stat(path); err == nil && !info.IsDir() {
					return []Location{{Path: path}}
				}
			}
		}
	}
	return nil
}
