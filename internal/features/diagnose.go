package features

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"text/template/parse"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// Severities.
const (
	severityError   = 1
	severityWarning = 2
)

var (
	parseErrorRe = regexp.MustCompile(`(?s)^template: .*?:(\d+):(?:\d+:)? (.*)$`)
	quotedRe     = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"|<([^>]+)>`)
	// mutatesRootRe matches calls that may add keys to the template data.
	mutatesRootRe = regexp.MustCompile(`\b(set|setValueAtPath|merge|mustMerge|mergeOverwrite|mustMergeOverwrite)\s+(\.|\$)[\s)]`)
)

// Diagnose finds problems in the template code.
func (c *Context) Diagnose() []Diagnostic {
	out := []Diagnostic{}
	d := c.Doc
	source := string(c.Dialect)
	add := func(span tmpl.Span, severity int, code, message string) {
		out = append(out, Diagnostic{d.Lines.Range(span), severity, code, source, message})
	}
	for _, p := range d.Problems {
		add(p.Span, severityError, "syntax", p.Message)
	}

	functions := chezmoi.Functions(c.Dialect)
	defined := c.defined()
	checkKeys := c.checkKeys()
	var uses []Use
	for i := range d.Actions {
		a := &d.Actions[i]
		if !a.Closed || a.Kind == tmpl.Comment {
			continue // reported above
		}
		scope := c.scope(i)
		tokens := d.Tokens(a)
		if message, span := c.parseAction(a, &scope, tokens); message != "" {
			add(span, severityError, "syntax", message)
			continue
		}
		for j, t := range tokens {
			switch t.Kind {
			case tmpl.TokIdent:
				if c.Dialect != chezmoi.Chezmoi || t.Text == "true" || t.Text == "false" || t.Text == "nil" {
					continue
				}
				if _, isKeyword := keywords[t.Text]; isKeyword {
					continue
				}
				f := functions[t.Text]
				if f == nil {
					add(t.Span, severityWarning, "unknown-function", "unknown function "+t.Text)
				} else if f.Init && !c.File.Config {
					add(t.Span, severityWarning, "init-function", t.Text+" is only available in the config file template")
				}
			case tmpl.TokString:
				if j != 1 || tokens[0].Text != "template" || c.Dialect != chezmoi.Chezmoi || c.Env.Root.Dir == "" {
					continue
				}
				name := t.Value()
				if _, ok := defined[name]; !ok && c.Templates[name] == "" {
					add(t.Span, severityError, "unknown-template", "template "+t.Text+" is neither defined here nor in "+chezmoi.TemplatesDir)
				}
			}
		}
		if checkKeys {
			c.checkPaths(&scope, tokens, add)
		}
		if c.Dialect != chezmoi.Chezmoi {
			continue
		}
		for _, cmp := range comparisons(&scope, tokens) {
			if uses == nil {
				uses = c.uses()
			}
			key := strings.Join(cmp.key, ".")
			for _, v := range cmp.values {
				if meant, ok := c.misspelt(uses, key, v.Value()); ok {
					add(v.Span, severityWarning, "unusual-value", fmt.Sprintf(".%s is compared with %q only here; did you mean %q?", key, v.Value(), meant))
				}
			}
		}
	}

	// Whatever is left, such as a misplaced break, comes from the real parser.
	hasError := false
	for _, o := range out {
		hasError = hasError || o.Severity == severityError
	}
	if !hasError {
		if line, message := parseFile(d); message != "" {
			span := d.Lines.LineSpan(line)
			for _, a := range d.Actions {
				if d.Lines.LineOf(a.Start) <= line && line <= d.Lines.LineOf(a.End) {
					span = a.Span
				}
			}
			add(span, severityError, "syntax", message)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Range.Start.Before(out[j].Range.Start) })
	return out
}

func newTree() *parse.Tree {
	t := parse.New("t")
	t.Mode = parse.SkipFuncCheck
	return t
}

// parseFile runs the real parser over the file. The line is zero-based.
func parseFile(d *tmpl.Doc) (line int, message string) {
	_, err := newTree().Parse(d.Clean, d.Left, d.Right, map[string]*parse.Tree{})
	if err == nil {
		return 0, ""
	}
	return parseError(err)
}

func parseError(err error) (line int, message string) {
	m := parseErrorRe.FindStringSubmatch(err.Error())
	if m == nil {
		return 0, err.Error()
	}
	for _, c := range m[1] {
		line = line*10 + int(c-'0')
	}
	return line - 1, m[2]
}

// parseAction runs the real parser over one action, so that several errors can
// be found in a file and their place is known.
func (c *Context) parseAction(a *tmpl.Action, scope *tmpl.Scope, tokens []tmpl.Token) (string, tmpl.Span) {
	inner := c.Doc.Clean[a.Inner.Start:a.Inner.End]
	var b strings.Builder
	for _, v := range scope.Vars {
		if v.Name != "$" {
			b.WriteString("{{" + v.Name + " := 1}}")
		}
	}
	switch a.Kind {
	case tmpl.End, tmpl.Else:
		word := "end"
		if a.Kind == tmpl.Else {
			word = "else"
		}
		if len(tokens) > 1 {
			return "unexpected " + tokens[1].Text + " in " + word, tokens[1].Span
		}
		return "", tmpl.Span{}
	case tmpl.Break:
		return "", tmpl.Span{} // needs its surroundings
	case tmpl.ElseIf:
		b.WriteString("{{if 1}}{{" + inner + "}}{{end}}")
	case tmpl.Define:
		b.Reset() // must be at top level
		b.WriteString("{{" + inner + "}}{{end}}")
	default:
		b.WriteString("{{" + inner + "}}")
		if a.Kind.Opens() {
			b.WriteString("{{end}}")
		}
	}
	_, err := newTree().Parse(b.String(), "", "", map[string]*parse.Tree{})
	if err == nil {
		return "", tmpl.Span{}
	}
	_, message := parseError(err)
	// Narrow the range down to the token the message talks about.
	for _, m := range quotedRe.FindAllStringSubmatch(message, -1) {
		for _, t := range tokens {
			if t.Text == m[1] || t.Text == m[2] || t.Kind == tmpl.TokString && m[1] != "" && t.Text == strings.ReplaceAll(m[1], `\"`, `"`) {
				return message, t.Span
			}
		}
	}
	return message, a.Span
}

// checkKeys decides whether missing keys can be reported at all.
func (c *Context) checkKeys() bool {
	if c.Dialect != chezmoi.Chezmoi || c.File.Shared || c.File.Config || c.Env.Data == nil {
		return false
	}
	if v, ok := c.Doc.Directive("missing-key"); ok && v != "error" {
		return false
	}
	if options, _, _ := lookup(c.Env.Data, []string{"chezmoi", "config", "template", "options"}); options != nil {
		list, _ := options.([]any)
		for _, o := range list {
			if s, _ := o.(string); strings.HasPrefix(s, "missingkey=") && s != "missingkey=error" {
				return false
			}
		}
	}
	return !mutatesRootRe.MatchString(c.Doc.Clean)
}

func (c *Context) checkPaths(scope *tmpl.Scope, tokens []tmpl.Token, add func(tmpl.Span, int, string, string)) {
	for _, p := range tmpl.Paths(tokens) {
		base := scope.Resolve(p)
		if !base.Known {
			continue
		}
		path := append([]string{}, base.Path...)
		for _, f := range p.Fields {
			path = append(path, f.Text[1:])
			if path[0] == "chezmoi" {
				break // some members only exist while a file is applied
			}
			if _, found, ok := lookup(c.Env.Data, path); !found {
				if ok {
					add(f.Span, severityWarning, "unknown-key", "."+strings.Join(path, ".")+" is not in the template data of this machine")
				}
				break
			}
		}
	}
}
