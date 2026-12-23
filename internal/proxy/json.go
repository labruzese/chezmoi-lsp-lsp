package proxy

import (
	"bytes"
	"encoding/json"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// object is a decoded JSON object. Messages of the wrapped server are handled
// as generic JSON so that fields this program does not know survive.
type object = map[string]any

func decode(raw json.RawMessage) any {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep large integers intact
	var v any
	if dec.Decode(&v) != nil {
		return nil
	}
	return v
}

func asObject(v any) object { o, _ := v.(object); return o }
func asList(v any) []any    { l, _ := v.([]any); return l }
func asString(v any) string { s, _ := v.(string); return s }

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil {
			return int(f), true
		}
	case int:
		return n, true
	case float64:
		return int(n), true
	}
	return 0, false
}

func asPosition(v any) (tmpl.Position, bool) {
	o := asObject(v)
	line, ok1 := asInt(o["line"])
	char, ok2 := asInt(o["character"])
	return tmpl.Position{Line: line, Character: char}, ok1 && ok2
}

func asRange(v any) (tmpl.Range, bool) {
	o := asObject(v)
	start, ok1 := asPosition(o["start"])
	end, ok2 := asPosition(o["end"])
	return tmpl.Range{Start: start, End: end}, ok1 && ok2
}

func clone(o object) object {
	c := make(object, len(o))
	for k, v := range o {
		c[k] = v
	}
	return c
}

// codeString returns a diagnostic code as text.
func codeString(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case json.Number:
		return c.String()
	}
	return ""
}
