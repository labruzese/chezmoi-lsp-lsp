// Package tmpl understands the structure of Go template files well enough to
// hide the template parts from another language server. Unlike
// text/template/parse it never fails: half-typed input yields a best effort.
package tmpl

import (
	"regexp"
	"strconv"
	"strings"
)

// Kind classifies an action.
type Kind uint8

// The kinds of action.
const (
	Output Kind = iota // produces text: {{ .x }}, {{ template "x" }}, {{ include "x" }}
	Assign             // {{ $x := 1 }}, {{ $x = 2 }}
	Comment
	If
	ElseIf // also {{ else with }}
	Else
	With
	Loop
	Define
	Block
	End
	Break // also {{ continue }}
)

// Opens reports whether k starts a block that needs an {{ end }}.
func (k Kind) Opens() bool {
	return k == If || k == With || k == Loop || k == Define || k == Block
}

// Action is one {{ … }}.
type Action struct {
	Span
	// Inner is the content between the delimiters and trim markers.
	Inner  Span
	Kind   Kind
	Closed bool
}

// Directive is one key=value pair of a chezmoi:template: line.
type Directive struct {
	Key, Value string
	Span       Span // of key=value
}

// Options control how a file is scanned.
type Options struct {
	// Directives enables chezmoi:template: lines.
	Directives bool
	// ModifyTemplate marks a modify_ file, whose chezmoi:modify-template lines
	// are removed by chezmoi.
	ModifyTemplate bool
}

// Doc is a scanned template file. It is immutable.
type Doc struct {
	Text        string
	Lines       *Lines
	Left, Right string
	Actions     []Action
	Chains      []Chain
	Directives  []Directive
	// DirectiveLines are the lines chezmoi removes before parsing.
	DirectiveLines []Span
	// Clean is Text with the directive lines blanked, byte for byte.
	Clean string
	// Problems are structural errors found while scanning.
	Problems []Problem
}

// Problem is a structural error.
type Problem struct {
	Span    Span
	Message string
}

var (
	directiveRe      = regexp.MustCompile(`(?m)^.*?chezmoi:template:(.*)$`)
	directivePairRe  = regexp.MustCompile(`\s*(\S+?)=("(?:[^"\\]|\\.)*"|\S+)`)
	modifyTemplateRe = regexp.MustCompile(`(?m)^.*chezmoi:modify-template.*$`)
)

// Scan analyses text.
func Scan(text string, opts Options) *Doc {
	d := &Doc{Text: text, Lines: NewLines(text), Left: "{{", Right: "}}", Clean: text}
	if opts.Directives {
		d.scanDirectives(opts)
	}
	d.scanActions()
	d.buildChains()
	return d
}

func (d *Doc) scanDirectives(opts Options) {
	blank := func(start, end int) {
		for end > start && d.Text[end-1] == '\r' {
			end--
		}
		d.DirectiveLines = append(d.DirectiveLines, Span{start, end})
	}
	if opts.ModifyTemplate {
		for _, m := range modifyTemplateRe.FindAllStringIndex(d.Text, -1) {
			blank(m[0], m[1])
		}
	}
	for _, m := range directiveRe.FindAllStringSubmatchIndex(d.Text, -1) {
		blank(m[0], m[1])
		for _, p := range directivePairRe.FindAllStringSubmatchIndex(d.Text[m[2]:m[3]], -1) {
			key := d.Text[m[2]+p[2] : m[2]+p[3]]
			value := d.Text[m[2]+p[4] : m[2]+p[5]]
			if v, err := strconv.Unquote(value); err == nil {
				value = v
			}
			d.Directives = append(d.Directives, Directive{key, value, Span{m[2] + p[2], m[2] + p[5]}})
			switch key {
			case "left-delimiter":
				d.Left = value
				if value == "" {
					d.Left = "{{"
				}
			case "right-delimiter":
				d.Right = value
				if value == "" {
					d.Right = "}}"
				}
			}
		}
	}
	if len(d.DirectiveLines) == 0 {
		return
	}
	b := []byte(d.Text)
	for _, s := range d.DirectiveLines {
		for i := s.Start; i < s.End; i++ {
			b[i] = ' '
		}
	}
	d.Clean = string(b)
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

func (d *Doc) scanActions() {
	text := d.Clean
	for pos := 0; ; {
		i := strings.Index(text[pos:], d.Left)
		if i < 0 {
			return
		}
		a := d.scanAction(pos + i)
		if !a.Closed {
			d.Problems = append(d.Problems, Problem{a.Span, "unclosed action: missing " + d.Right})
		}
		d.Actions = append(d.Actions, a)
		pos = a.End
	}
}

func (d *Doc) scanAction(start int) Action {
	text := d.Clean
	open := start + len(d.Left)
	if open+1 < len(text) && text[open] == '-' && isSpace(text[open+1]) {
		open++
	}
	finish := func(at int) Action {
		inner := Span{open, at}
		if at-1 > open && text[at-1] == '-' && isSpace(text[at-2]) {
			inner.End = at - 1
		}
		a := Action{Span: Span{start, at + len(d.Right)}, Inner: inner, Closed: true}
		a.Kind = classify(text[inner.Start:inner.End])
		return a
	}

	pos := open
	if strings.HasPrefix(text[pos:], "/*") {
		if i := strings.Index(text[pos+2:], "*/"); i >= 0 {
			pos += 2 + i + 2
		} else {
			return d.unclosed(start, open)
		}
	}
	for pos < len(text) {
		rest := text[pos:]
		switch {
		case strings.HasPrefix(rest, d.Right):
			return finish(pos)
		case strings.HasPrefix(rest, d.Left):
			return d.unclosed(start, open)
		case rest[0] == '"' || rest[0] == '\'':
			n, ok := quoted(rest)
			if !ok {
				// Half-typed string: prefer a delimiter on the same line over
				// swallowing the rest of the file.
				if i := strings.Index(rest[:n], d.Right); i >= 0 {
					return finish(pos + i)
				}
				return d.unclosed(start, open)
			}
			pos += n
		case rest[0] == '`':
			if i := strings.IndexByte(rest[1:], '`'); i >= 0 {
				pos += i + 2
				continue
			}
			line := rest
			if i := strings.IndexByte(rest, '\n'); i >= 0 {
				line = rest[:i]
			}
			if i := strings.Index(line, d.Right); i >= 0 {
				return finish(pos + i)
			}
			return d.unclosed(start, open)
		default:
			pos++
		}
	}
	return d.unclosed(start, open)
}

// unclosed ends an unterminated action at the end of its line or at the next
// left delimiter, whichever comes first.
func (d *Doc) unclosed(start, open int) Action {
	text := d.Clean
	end := len(text)
	if i := strings.IndexAny(text[start:], "\r\n"); i >= 0 {
		end = start + i
	}
	if open < end {
		if i := strings.Index(text[open:end], d.Left); i >= 0 {
			end = open + i
		}
	}
	end = max(end, min(start+len(d.Left), len(text)))
	open = min(open, end)
	return Action{Span: Span{start, end}, Inner: Span{open, end}, Kind: classify(text[open:end])}
}

// quoted returns the length of the quoted string at the start of s. If it is
// not terminated on its line, it returns the rest of the line and false.
func quoted(s string) (int, bool) {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) && s[i+1] != '\n' {
				i++
			}
		case '\n':
			return i, false
		case s[0]:
			return i + 1, true
		}
	}
	return len(s), false
}

var assignRe = regexp.MustCompile(`^\$\w*\s*(,\s*\$\w*\s*)?:?=`)

func classify(inner string) Kind {
	inner = strings.TrimSpace(inner)
	if strings.HasPrefix(inner, "/*") {
		return Comment
	}
	if assignRe.MatchString(inner) {
		return Assign
	}
	word, rest := firstWord(inner)
	switch word {
	case "if":
		return If
	case "else":
		if next, _ := firstWord(strings.TrimSpace(rest)); next == "if" || next == "with" {
			return ElseIf
		}
		return Else
	case "with":
		return With
	case "range":
		return Loop
	case "define":
		return Define
	case "block":
		return Block
	case "end":
		return End
	case "break", "continue":
		return Break
	}
	return Output
}

func firstWord(s string) (word, rest string) {
	i := 0
	for i < len(s) && isWord(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

func isWord(c byte) bool {
	return c == '_' || c >= 0x80 || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// ActionAt returns the action that the cursor offset off is inside of, or nil.
// The positions just before the left and just after the right delimiter are
// outside, except that the end of an unclosed action is still inside.
func (d *Doc) ActionAt(off int) *Action {
	for i := range d.Actions {
		a := &d.Actions[i]
		if a.Start < off && (off < a.End || off == a.End && !a.Closed) {
			return a
		}
		if a.Start >= off {
			break
		}
	}
	return nil
}

// InDirective reports whether off is on a directive line.
func (d *Doc) InDirective(off int) bool {
	for _, s := range d.DirectiveLines {
		if s.Start <= off && off <= s.End {
			return true
		}
	}
	return false
}

// Directive returns the last value given for a directive key.
func (d *Doc) Directive(key string) (string, bool) {
	for i := len(d.Directives) - 1; i >= 0; i-- {
		if d.Directives[i].Key == key {
			return d.Directives[i].Value, true
		}
	}
	return "", false
}
