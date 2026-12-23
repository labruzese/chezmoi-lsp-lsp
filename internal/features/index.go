package features

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// Use is one mention of a data key in a template.
type Use struct {
	// Path is the file, Range the place of the key or, if Compared is set, of
	// the string.
	Path  string
	Range tmpl.Range
	// Key is the full path of the key, joined with dots.
	Key string
	// Compared is set for a string that the key is compared with.
	Compared bool
	Value    string
}

// comparison is a call such as eq .machine "laptop".
type comparison struct {
	key    []string
	values []tmpl.Token
}

// comparisons finds the calls of eq and ne that compare one data key with
// strings.
func comparisons(scope *tmpl.Scope, tokens []tmpl.Token) []comparison {
	paths := map[int]tmpl.Path{}
	for _, p := range tmpl.Paths(tokens) {
		paths[p.Span.Start] = p
	}
	var out []comparison
	for i, t := range tokens {
		if t.Kind != tmpl.TokIdent || t.Text != "eq" && t.Text != "ne" {
			continue
		}
		var c comparison
		for j, depth := i+1, 0; j < len(tokens) && depth >= 0; j++ {
			switch a := tokens[j]; a.Kind {
			case tmpl.TokLParen:
				depth++
			case tmpl.TokRParen:
				depth--
			case tmpl.TokPipe:
				if depth == 0 {
					depth = -1
				}
			case tmpl.TokString:
				if depth == 0 {
					c.values = append(c.values, a)
				}
			case tmpl.TokDot, tmpl.TokField, tmpl.TokVariable:
				p, ok := paths[a.Start]
				if !ok || depth != 0 || c.key != nil {
					continue
				}
				if base := scope.Resolve(p); base.Known {
					c.key = append(append([]string{}, base.Path...), fieldNames(p.Fields)...)
				}
			}
		}
		if len(c.key) > 0 && len(c.values) > 0 {
			out = append(out, c)
		}
	}
	return out
}

// usesIn lists the uses in one document. Shared templates are assumed to get
// the template data, as in the rest of this package.
func usesIn(path string, d *tmpl.Doc) []Use {
	var out []Use
	for i := range d.Actions {
		tokens := d.Tokens(&d.Actions[i])
		if len(tokens) == 0 {
			continue
		}
		scope := d.ScopeAt(i, false)
		for _, p := range tmpl.Paths(tokens) {
			base := scope.Resolve(p)
			if !base.Known || len(p.Fields) == 0 {
				continue
			}
			key := append(append([]string{}, base.Path...), fieldNames(p.Fields)...)
			out = append(out, Use{Path: path, Range: d.Lines.Range(p.Span), Key: strings.Join(key, ".")})
		}
		for _, c := range comparisons(&scope, tokens) {
			for _, v := range c.values {
				if v.Unterminated {
					continue
				}
				out = append(out, Use{path, d.Lines.Range(v.Span), strings.Join(c.key, "."), true, v.Value()})
			}
		}
	}
	return out
}

// Index knows how the templates of a source tree use the data. It is not safe
// for concurrent use.
type Index struct {
	root  string
	at    time.Time
	files map[string]indexed
	docs  map[string]indexedDoc
}

type indexed struct {
	modified time.Time
	size     int64
	uses     []Use
}

type indexedDoc struct {
	doc  *tmpl.Doc
	uses []Use
}

const (
	indexTTL     = 5 * time.Second
	maxIndexSize = 1 << 20
)

// Uses returns the uses in all templates below root. open holds the documents
// that are being edited, by path, which count with their current text.
func (x *Index) Uses(root string, open map[string]*tmpl.Doc) []Use {
	if x.files == nil || root != x.root || time.Since(x.at) > indexTTL {
		x.refresh(root)
	}
	docs := map[string]indexedDoc{}
	var out []Use
	for path, d := range open {
		e := x.docs[path]
		if e.doc != d {
			e = indexedDoc{d, usesIn(path, d)}
		}
		docs[path] = e
		out = append(out, e.uses...)
	}
	x.docs = docs
	for path, f := range x.files {
		if _, ok := open[path]; !ok {
			out = append(out, f.uses...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Range.Start.Before(out[j].Range.Start)
	})
	return out
}

func (x *Index) refresh(root string) {
	old := x.files
	x.root, x.at, x.files = root, time.Now(), map[string]indexed{}
	if root == "" {
		return
	}
	filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() {
			if e.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() {
			return nil
		}
		// Only modify_ files need their contents to be recognised.
		_, ok := chezmoi.Classify(chezmoi.Chezmoi, path, "")
		if !ok && !strings.Contains(e.Name(), "modify_") {
			return nil
		}
		info, err := e.Info()
		if err != nil || info.Size() > maxIndexSize {
			return nil
		}
		if f, ok := old[path]; ok && f.modified.Equal(info.ModTime()) && f.size == info.Size() {
			x.files[path] = f
			return nil
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		f := indexed{info.ModTime(), info.Size(), nil}
		if file, ok := chezmoi.Classify(chezmoi.Chezmoi, path, string(text)); ok {
			f.uses = usesIn(path, tmpl.Scan(string(text), tmpl.Options{Directives: true, ModifyTemplate: file.Modify}))
		}
		x.files[path] = f
		return nil
	})
}

// Value is a string that a data key is compared with.
type Value struct {
	Value string
	// Count is the number of comparisons, Files that of the files with one.
	Count, Files int
}

// valuesOf lists what key is compared with, most used first.
func valuesOf(uses []Use, key string) []Value {
	var out []Value
	index := map[string]int{}
	last := map[string]string{}
	for _, u := range uses {
		if !u.Compared || u.Key != key {
			continue
		}
		i, ok := index[u.Value]
		if !ok {
			i = len(out)
			index[u.Value] = i
			out = append(out, Value{Value: u.Value})
		}
		out[i].Count++
		if last[u.Value] != u.Path { // uses are sorted by path
			last[u.Value] = u.Path
			out[i].Files++
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// Choice is a data key that decides between branches.
type Choice struct {
	Key    string   `json:"key"`
	Values []string `json:"values"`
	// Current is the value on this machine, if it is a known string.
	Current *string `json:"current,omitempty"`
}

// Choices lists the keys that templates compare with strings, except
// chezmoi's own, which cannot be overridden one by one.
func (c *Context) Choices() []Choice {
	out := []Choice{}
	uses := c.uses()
	seen := map[string]bool{}
	for _, u := range uses {
		if !u.Compared || seen[u.Key] || u.Key == "chezmoi" || strings.HasPrefix(u.Key, "chezmoi.") {
			continue
		}
		seen[u.Key] = true
		choice := Choice{Key: u.Key, Values: []string{}}
		if s, ok := c.current(u.Key); ok {
			choice.Current = &s
		}
		for _, v := range valuesOf(uses, u.Key) {
			choice.Values = append(choice.Values, v.Value)
		}
		sort.Strings(choice.Values)
		out = append(out, choice)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (c *Context) uses() []Use {
	if c.Uses == nil {
		return usesIn(c.Path, c.Doc)
	}
	return c.Uses()
}

// current returns the string value of a key on this machine.
func (c *Context) current(key string) (string, bool) {
	v, found, _ := lookup(c.Env.Data, strings.Split(key, "."))
	s, ok := v.(string)
	return s, found && ok
}

// comparedAt returns the comparison whose string token is tok.
func comparedAt(t *target, tok tmpl.Token) (key string, ok bool) {
	for _, c := range comparisons(&t.scope, t.tokens) {
		for _, v := range c.values {
			if v.Start == tok.Start {
				return strings.Join(c.key, "."), true
			}
		}
	}
	return "", false
}

// References lists every use of the key, or of the value, at off.
func (c *Context) References(off int) []Location {
	t := c.at(off)
	if t == nil {
		return nil
	}
	var match func(Use) bool
	for _, tok := range t.tokens {
		if tok.Kind == tmpl.TokString && tok.Start <= off && off <= tok.End {
			if key, ok := comparedAt(t, tok); ok {
				value := tok.Value()
				match = func(u Use) bool { return u.Compared && u.Key == key && u.Value == value }
			}
		}
	}
	if match == nil {
		path, _ := c.pathAt(t, off)
		if len(path) == 0 {
			return nil
		}
		key := strings.Join(path, ".")
		match = func(u Use) bool { return !u.Compared && (u.Key == key || strings.HasPrefix(u.Key, key+".")) }
	}
	var out []Location
	for _, u := range c.uses() {
		if match(u) {
			out = append(out, Location{u.Path, u.Range})
		}
	}
	return out
}

// misspelt returns the value that was probably meant if value looks like a
// typing error: it is used once, and differs a little from one that is used
// elsewhere or that this machine has.
func (c *Context) misspelt(uses []Use, key, value string) (string, bool) {
	current, known := c.current(key)
	if known && value == current {
		return "", false
	}
	values := valuesOf(uses, key)
	for _, v := range values {
		if v.Value == value && v.Count > 1 {
			return "", false
		}
	}
	if known {
		values = append([]Value{{Value: current, Count: 2}}, values...)
	}
	for _, v := range values {
		if v.Count > 1 && nearMiss(value, v.Value) {
			return v.Value, true
		}
	}
	return "", false
}

// nearMiss reports whether a looks like a misspelling of b. Names that differ
// in their digits only, such as web1 and web2, do not.
func nearMiss(a, b string) bool {
	digits := func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}
		return r
	}
	x, y := []rune(a), []rune(b)
	n := min(len(x), len(y))
	if n < 5 || strings.Map(digits, a) == strings.Map(digits, b) {
		return false
	}
	limit := 1
	if n >= 8 {
		limit = 2
	}
	// Optimal string alignment distance.
	rows := make([][]int, len(x)+1)
	for i := range rows {
		rows[i] = make([]int, len(y)+1)
		rows[i][0] = i
	}
	for j := range rows[0] {
		rows[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d := min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d = min(d, rows[i-2][j-2]+1)
			}
			rows[i][j] = d
		}
	}
	return rows[len(x)][len(y)] <= limit
}
