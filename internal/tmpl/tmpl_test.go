package tmpl

import (
	"fmt"
	"strings"
	"testing"
)

func identFill(FillContext) Style { return Ident }

// checkView verifies the invariants every view must have.
func checkView(t *testing.T, d *Doc, v *View) {
	t.Helper()
	if d.Lines.Count() != v.Lines.Count() {
		t.Fatalf("line count %d != %d\n%q\n%q", d.Lines.Count(), v.Lines.Count(), d.Text, v.Text)
	}
	for i := 0; i < d.Lines.Count(); i++ {
		a, b := d.Lines.LineSpan(i), v.Lines.LineSpan(i)
		if x, y := Len16(d.Text[a.Start:a.End]), Len16(v.Text[b.Start:b.End]); x != y {
			t.Fatalf("line %d: %d units != %d\n%q\n%q", i, x, y, d.Text, v.Text)
		}
	}
	for i := 1; i < len(v.Protected); i++ {
		if v.Protected[i-1].End > v.Protected[i].Start {
			t.Fatalf("protected spans overlap: %v", v.Protected)
		}
	}
	// Literal text must be untouched.
	pos := 0
	for _, p := range append(append([]Span{}, v.Protected...), Span{len(d.Text), len(d.Text)}) {
		if pos < p.Start {
			r := d.Lines.Range(Span{pos, p.Start})
			s := v.Lines.Span(r)
			if d.Text[pos:p.Start] != v.Text[s.Start:s.End] {
				t.Fatalf("literal changed: %q != %q", d.Text[pos:p.Start], v.Text[s.Start:s.End])
			}
		}
		pos = p.End
	}
}

func TestScan(t *testing.T) {
	tests := []struct {
		name, in string
		opts     Options
		want     []string // kind:source
		problems int
	}{
		{"output", `a {{ .x }} b`, Options{}, []string{`0:{{ .x }}`}, 0},
		{"trim", "{{- .x -}}", Options{}, []string{`0:{{- .x -}}`}, 0},
		{"string with delimiter", `{{ "}}" }}x`, Options{}, []string{`0:{{ "}}" }}`}, 0},
		{"raw string", "{{ `}}\n` }}x", Options{}, []string{"0:{{ `}}\n` }}"}, 0},
		{"escaped quote", `{{ "\"}}" }}x`, Options{}, []string{`0:{{ "\"}}" }}`}, 0},
		{"comment", `{{/* }} " */}}x`, Options{}, []string{`2:{{/* }} " */}}`}, 0},
		{"unclosed at eol", "a {{ .x\nb", Options{}, []string{`0:{{ .x`}, 1},
		{"unclosed before next", `{{ .x {{ .y }}`, Options{}, []string{`0:{{ .x `, `0:{{ .y }}`}, 1},
		{"half typed string", "{{ include \"a }}\nb \"", Options{}, []string{`0:{{ include "a }}`}, 0},
		{"assign", `{{ $x := 1 }}{{ $x = 2 }}{{ $x }}`, Options{}, []string{`1:{{ $x := 1 }}`, `1:{{ $x = 2 }}`, `0:{{ $x }}`}, 0},
		{"identifier like keyword", `{{ iffy }}`, Options{}, []string{`0:{{ iffy }}`}, 0},
		{"directive", "# chezmoi:template:left-delimiter=\"# [[\" right-delimiter=]]\n# [[ .x ]]{{ }}", Options{Directives: true}, []string{`0:# [[ .x ]]`}, 0},
		{"directive off", "# chezmoi:template:left-delimiter=[[\n[[ .x ]]", Options{}, nil, 0},
		{"empty delimiter", "chezmoi:template:left-delimiter=\"\"\n{{ .x }}", Options{Directives: true}, []string{`0:{{ .x }}`}, 0},
		{"unclosed if", `{{ if .x }}`, Options{}, []string{`3:{{ if .x }}`}, 1},
		{"stray end", `{{ end }}`, Options{}, []string{`10:{{ end }}`}, 1},
		{"lone left", `{{`, Options{}, []string{`0:{{`}, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Scan(tt.in, tt.opts)
			var got []string
			for _, a := range d.Actions {
				got = append(got, fmt.Sprintf("%d:%s", a.Kind, d.Text[a.Start:a.End]))
			}
			if strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			if len(d.Problems) != tt.problems {
				t.Errorf("problems: %v", d.Problems)
			}
			checkView(t, d, d.Render(d.MainSelection(), identFill))
		})
	}
}

func TestRender(t *testing.T) {
	d := Scan("a={{ .x }}😀{{ \"😀\" }}\n{{ if a }}\r\nb\r\n{{ else }}\r\nc\r\n{{ end }}\nv={{ if a }}1{{ else }}2{{ end }}\n", Options{})
	v := d.Render(d.MainSelection(), identFill)
	checkView(t, d, v)
	want := "a=xxxxxxxx😀xxxxxxxxxx\n          \r\nb\r\n          \r\nc\r\n         \nv=          1                    \n"
	if v.Text != want {
		t.Errorf("got  %q\nwant %q", v.Text, want)
	}
}

func arms(d *Doc, sels []Selection) []string {
	var out []string
	for _, s := range sels {
		v := d.Render(s, func(FillContext) Style { return Blank })
		out = append(out, strings.Join(strings.Fields(v.Text), " "))
	}
	return out
}

func TestVariants(t *testing.T) {
	tests := []struct {
		name, in string
		need     bool
		want     []string
	}{
		{"no else", `{{ if .a }}A{{ end }}`, false, []string{"A"}},
		{"else", `x {{ if .a }}A{{ else }}B{{ end }}`, true, []string{"x A", "x B"}},
		{"same condition", `{{ if .a }}A{{ else }}B{{ end }} {{ if .a }}C{{ else }}D{{ end }}`, true, []string{"A C", "B D"}},
		{"negated condition", `{{ if .a }}A{{ else }}B{{ end }} {{ if not .a }}C{{ else }}D{{ end }}`, true, []string{"A D", "B C"}},
		{"eq chain", `{{ if eq .os "l" }}L{{ else if eq .os "d" }}D{{ else }}O{{ end }} {{ if eq .os "d" }}d{{ end }}`, true, []string{"L", "D d", "O"}},
		{"exclusive singles", `{{ if eq .os "l" }}L{{ end }}{{ if eq .os "d" }}D{{ end }}`, true, []string{"L", "D"}},
		{"ne single", `{{ if eq .os "l" }}L{{ end }}{{ if ne .os "l" }}N{{ end }}`, true, []string{"L", "N"}},
		{"nested", `{{ if .a }}A{{ if .b }}B{{ else }}C{{ end }}{{ else }}D{{ end }}`, true, []string{"A B", "A C", "D"}},
		{"independent", `{{ if .a }}A{{ else }}B{{ end }} {{ if .b }}C{{ else }}D{{ end }}`, true, []string{"A C", "B D"}},
		{"with else", `{{ with .a }}A{{ else }}B{{ end }}`, true, []string{"A", "B"}},
		{"define", `{{ define "x" }}A{{ end }}`, false, []string{"A"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Scan(tt.in, Options{})
			if d.NeedsVariants() != tt.need {
				t.Errorf("NeedsVariants = %v", !tt.need)
			}
			got := arms(d, d.Variants(8))
			if strings.Join(got, "|") != strings.Join(tt.want, "|") {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	if n := len(Scan(strings.Repeat(`{{ if .a }}`, 1)+`{{ else if .b }}{{ else if .c }}{{ else if .d }}{{ else }}{{ end }}`, Options{}).Variants(4)); n != 4 {
		t.Errorf("limit: got %d variants", n)
	}
}

func TestScope(t *testing.T) {
	d := Scan(`{{ $a := .chezmoi }}{{ with .x.y }}{{ range $i, $v := .z }}{{ end }}{{ else }}{{ end }}{{ define "d" }}{{ end }}`, Options{})
	show := func(i int) string {
		s := d.ScopeAt(i, false)
		var names []string
		for _, v := range s.Vars {
			names = append(names, v.Name)
		}
		return fmt.Sprintf("%v %v %v %s %v", s.Dot.Known, s.Dot.Path, s.Root.Known, strings.Join(names, ","), s.InLoop)
	}
	for i, want := range []string{
		"true [] true  false",
		"true [] true $a false",
		"true [x y] true $a false",
		"false [] true $a,$i,$v true",
		"true [x y] true $a false",
		"true [] true $a false",
		"true [] true $a false",
		"false [] false  false",
	} {
		if got := show(i); got != want {
			t.Errorf("action %d: got %q, want %q", i, got, want)
		}
	}
	if s := d.ScopeAt(1, false); fmt.Sprint(s.Var("$a").Ref.Path) != "[chezmoi]" {
		t.Errorf("alias: %v", s.Var("$a"))
	}
}

func TestTouches(t *testing.T) {
	d := Scan("ab{{ x }}cd", Options{})
	v := d.Render(nil, identFill)
	for s, want := range map[Span]bool{{0, 2}: false, {2, 2}: false, {9, 9}: false, {1, 3}: true, {5, 5}: true, {8, 11}: true, {9, 11}: false} {
		if v.Touches(s) != want {
			t.Errorf("Touches(%v) = %v", s, !want)
		}
	}
}

func FuzzRender(f *testing.F) {
	for _, s := range []string{
		"a {{ .x }} b\n{{ if x }}\r\n😀{{ else }}\n{{ end }}", "{{", "{{ \"", "{{/*", "{{- `\n` -}}", "\r\r\n{{\r}}",
		"# chezmoi:template:left-delimiter=<< right-delimiter=>>\n<< .é >>", "x chezmoi:template:left-delimiter=x\nxxx",
		"{{ if eq .a \"b\" }}1{{ else if .c }}2{{ else }}3{{ end }}{{ if ne .a \"b\" }}{{ end }}",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		s = strings.ToValidUTF8(s, "?")
		d := Scan(s, Options{Directives: true, ModifyTemplate: true})
		sels := append(d.Variants(4), nil, d.MainSelection())
		for _, sel := range sels {
			for _, style := range []Style{Blank, Ident, Quoted} {
				checkView(t, d, d.Render(sel, func(FillContext) Style { return style }))
			}
		}
		for i := range d.Actions {
			d.Tokens(&d.Actions[i])
			d.ScopeAt(i, false)
		}
	})
}
