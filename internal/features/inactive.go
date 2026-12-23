package features

import (
	"encoding/json"
	"sort"
	"strconv"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// Inactive lists the parts of the file that data rules out: the contents of
// branches that are certainly not taken. A nil data means that of this
// machine.
func (c *Context) Inactive(data map[string]any) []tmpl.Range {
	if data == nil {
		data = c.Env.Data
	}
	d := c.Doc
	var spans []tmpl.Span
	for i := range d.Chains {
		chain := &d.Chains[i]
		if chain.Kind != tmpl.If && chain.Kind != tmpl.With {
			continue
		}
		taken := false
		for _, arm := range chain.Arms {
			active, known := true, true
			if arm.Cond != "" {
				// A shared template can be given any data.
				scope := d.ScopeAt(arm.Head, c.File.Shared)
				active, known = evaluate(&scope, data, d.Tokens(&d.Actions[arm.Head]))
			}
			if taken || known && !active {
				spans = append(spans, arm.Body)
			}
			taken = taken || known && active
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].Start < spans[j].Start })
	out := []tmpl.Range{}
	end := 0
	for _, s := range spans { // leave out those inside others
		if s.Start >= end && s.Start < s.End {
			out = append(out, d.Lines.Range(s))
			end = s.End
		}
	}
	return out
}

// evaluate works out a condition as far as that is possible without running
// the template.
func evaluate(scope *tmpl.Scope, data map[string]any, tokens []tmpl.Token) (value, known bool) {
	for len(tokens) > 0 && tokens[0].Kind == tmpl.TokIdent && (tokens[0].Text == "else" || tokens[0].Text == "if" || tokens[0].Text == "with") {
		tokens = tokens[1:]
	}
	for _, t := range tokens {
		if t.Kind == tmpl.TokPipe || t.Kind == tmpl.TokOther || t.Unterminated {
			return false, false
		}
	}
	e := evaluator{scope, data, tokens}
	v, ok := e.command()
	if !ok || len(e.tokens) > 0 {
		return false, false
	}
	return truth(v)
}

type evaluator struct {
	scope  *tmpl.Scope
	data   map[string]any
	tokens []tmpl.Token
}

// unknown is a value that cannot be worked out.
type unknown struct{}

// command evaluates up to the end or a closing parenthesis. ok is false if
// the syntax is not understood.
func (e *evaluator) command() (v any, ok bool) {
	if len(e.tokens) == 0 {
		return nil, false
	}
	name := ""
	if t := e.tokens[0]; t.Kind == tmpl.TokIdent && t.Text != "true" && t.Text != "false" {
		name = t.Text
		e.tokens = e.tokens[1:]
	}
	var args []any
	for len(e.tokens) > 0 && e.tokens[0].Kind != tmpl.TokRParen {
		a, ok := e.argument()
		if !ok {
			return nil, false
		}
		args = append(args, a)
	}
	switch name {
	case "":
		if len(args) != 1 {
			return nil, false
		}
		return args[0], true
	case "eq", "ne":
		if len(args) < 2 || name == "ne" && len(args) != 2 {
			return unknown{}, true
		}
		result, certain := false, true
		for _, a := range args[1:] {
			same, known := equal(args[0], a)
			if known && same {
				result, certain = true, true
				break
			}
			certain = certain && known
		}
		if !certain {
			return unknown{}, true
		}
		return result == (name == "eq"), true
	case "not":
		if len(args) == 1 {
			if v, known := truth(args[0]); known {
				return !v, true
			}
		}
	case "and", "or":
		// One operand can decide. The result is only used as a condition.
		decisive := name == "or"
		certain := len(args) > 0
		for _, a := range args {
			v, known := truth(a)
			if known && v == decisive {
				return decisive, true
			}
			certain = certain && known
		}
		if certain {
			return !decisive, true
		}
	}
	return unknown{}, true
}

func (e *evaluator) argument() (any, bool) {
	t := e.tokens[0]
	switch t.Kind {
	case tmpl.TokString:
		e.tokens = e.tokens[1:]
		return t.Value(), true
	case tmpl.TokNumber:
		e.tokens = e.tokens[1:]
		return json.Number(t.Text), true
	case tmpl.TokIdent:
		e.tokens = e.tokens[1:]
		switch t.Text {
		case "true", "false":
			return t.Text == "true", true
		}
		return unknown{}, true // a function without arguments
	case tmpl.TokLParen:
		e.tokens = e.tokens[1:]
		v, ok := e.command()
		if !ok || len(e.tokens) == 0 {
			return nil, false
		}
		e.tokens = e.tokens[1:]
		if len(e.tokens) > 0 && e.tokens[0].Joined && e.tokens[0].Kind == tmpl.TokField {
			return nil, false // a field of the result
		}
		return v, true
	case tmpl.TokDot, tmpl.TokField, tmpl.TokVariable:
		p := tmpl.Paths(e.tokens)[0]
		for len(e.tokens) > 0 && e.tokens[0].Start < p.Span.End {
			e.tokens = e.tokens[1:]
		}
		base := e.scope.Resolve(p)
		if !base.Known {
			return unknown{}, true
		}
		path := append(append([]string{}, base.Path...), fieldNames(p.Fields)...)
		if v, found, _ := lookup(e.data, path); found {
			return v, true
		}
		return unknown{}, true
	}
	return nil, false
}

// truth is the rule for conditions in Go templates: empty values are false.
func truth(v any) (value, known bool) {
	switch v := v.(type) {
	case nil:
		return false, true
	case bool:
		return v, true
	case string:
		return v != "", true
	case json.Number:
		f, err := strconv.ParseFloat(v.String(), 64)
		return f != 0, err == nil
	case []any:
		return len(v) > 0, true
	case map[string]any:
		return len(v) > 0, true
	}
	return false, false
}

// equal compares values of the same basic type. Go templates fail for others.
func equal(a, b any) (same, known bool) {
	switch a := a.(type) {
	case string:
		b, ok := b.(string)
		return a == b, ok
	case bool:
		b, ok := b.(bool)
		return a == b, ok
	case json.Number:
		b, ok := b.(json.Number)
		return a.String() == b.String(), ok && a.String() == b.String()
	}
	return false, false
}
