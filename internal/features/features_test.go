package features

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// setup scans text, in which "|" marks the cursor.
func setup(text string) (*Context, int) {
	off := strings.Index(text, "|>")
	if off >= 0 {
		text = text[:off] + text[off+2:]
	}
	c := &Context{
		Doc: tmpl.Scan(text, tmpl.Options{Directives: true}), Dialect: chezmoi.Chezmoi,
		Env: chezmoi.Env{Root: chezmoi.Root{Dir: "/src"}, Data: map[string]any{
			"name":    "me",
			"a-b":     "x",
			"git":     map[string]any{"user": "u", "port": json.Number("1")},
			"chezmoi": map[string]any{"os": "linux"},
		}},
		Templates: map[string]string{"shared": "/src/.chezmoitemplates/shared"},
	}
	return c, off
}

func TestComplete(t *testing.T) {
	tests := []struct {
		in       string
		has, not string
		applied  string // text after accepting the first item in has
	}{
		{"{{ .|> }}", "name git chezmoi", "a-b include", "{{ .name }}"},
		{"{{ .na|> }}", "name", "include", "{{ .name }}"},
		{"{{ .git.|> }}", "user port", "name", "{{ .git.user }}"},
		{"{{ .git.us|>", "user", "name", "{{ .git.user"},
		{"{{ $.git.|> }}", "user", "name", ""},
		{"{{ with .git }}{{ .|> }}{{ end }}", "user", "name", ""},
		{"{{ range .git }}{{ .|> }}{{ end }}", "", "user name", ""},
		{"{{ range .git }}{{ $.|> }}{{ end }}", "name", "user", ""},
		{"{{ $g := .git }}{{ $g.|> }}", "user", "name", ""},
		{"{{ $foo := 1 }}{{ $|> }}", "$foo", "include", "{{ $foo := 1 }}{{ $foo }}"},
		{"{{ .chezmoi.|> }}", "os arch sourceDir", "name", ""},
		{"{{ |> }}", "if include .name", "promptString break", "{{ if }}"},
		{"{{ inc|> }}", "include includeTemplate", ".name", "{{ include }}"},
		{"{{ if tr|>im }}", "trim", "if", "{{ if trim }}"},
		{"{{ else |> }}", "if with", "include", ""},
		{"{{ range .git }}{{ br|> }}{{ end }}", "break", "", ""},
		{`{{ template "|>" . }}`, "shared", "include", `{{ template "shared" . }}`},
		{`{{ define "own" }}{{ end }}{{ includeTemplate "s|>h" . }}`, "shared own", "", `{{ define "own" }}{{ end }}{{ includeTemplate "shared" . }}`},
		{`{{ template "|>`, "shared", "", `{{ template "shared`},
		{`{{ include "|>" }}`, "", "shared name", ""},
		{`{{/* |> */}}`, "", "include", ""},
		{"# chezmoi:template:|>", "left-delimiter missing-key", "include", "# chezmoi:template:left-delimiter="},
		{"# chezmoi:template:encoding=utf-16-le missing-key=|>", "zero error", "utf-8", "# chezmoi:template:encoding=utf-16-le missing-key=zero"},
	}
	for _, tt := range tests {
		c, off := setup(tt.in)
		items := map[string]CompletionItem{}
		for _, i := range c.Complete(off) {
			items[i.Label] = i
		}
		for _, label := range strings.Fields(tt.has) {
			if _, ok := items[label]; !ok {
				t.Errorf("%s: %s is missing", tt.in, label)
			}
		}
		for _, label := range strings.Fields(tt.not) {
			if _, ok := items[label]; ok {
				t.Errorf("%s: %s should not be offered", tt.in, label)
			}
		}
		if tt.applied != "" {
			e := items[strings.Fields(tt.has)[0]].TextEdit
			s := c.Doc.Lines.Span(e.Range)
			if got := c.Doc.Text[:s.Start] + e.NewText + c.Doc.Text[s.End:]; got != tt.applied {
				t.Errorf("%s: became %q", tt.in, got)
			}
		}
	}
}

func TestHover(t *testing.T) {
	for in, want := range map[string]string{
		"{{ incl|>ude \"x\" }}":                  "include filename",
		"{{ i|>f .x }}{{ end }}":                 "is not empty",
		"{{ .git.u|>ser }}":                      `"u"`,
		"{{ .g|>it.user }}":                      `"port": 1`,
		"{{ .chezmoi.o|>s }}":                    "Operating system",
		"{{ .chezmoi.ar|>ch }}":                  "Architecture",
		"{{ with .git }}{{ .us|>er }}{{ end }}":  `.git.user`,
		"{{ template \"sha|>red\" }}":            "/src/.chezmoitemplates/shared",
		"{{ .unkn|>own }}":                       "",
		"{{ range .git }}{{ .na|>me }}{{ end }}": "",
		"{{ no|>pe }}":                           "",
	} {
		c, off := setup(in)
		h := c.Hover(off)
		if h == nil && want != "" || h != nil && (want == "" || !strings.Contains(h.Contents.Value, want)) {
			t.Errorf("%s: got %+v, want %q", in, h, want)
		}
	}
}

func TestSignature(t *testing.T) {
	for in, want := range map[string]string{
		`{{ includeTemplate |> }}`:               "includeTemplate 0",
		`{{ includeTemplate "x" |> }}`:           "includeTemplate 1",
		`{{ includeTemplate "x" .a.b|> }}`:       "includeTemplate 1",
		`{{ output "a" "b" "c" |> }}`:            "output 1",
		`{{ include (joinPath .a |>) }}`:         "joinPath 0",
		`{{ includeTemplate (joinPath .a) |> }}`: "includeTemplate 1",
		`{{ .x | trunc |> }}`:                    "trunc 0",
		`{{ if eq .a |> }}{{ end }}`:             "eq 1",
		`{{ $x := include |> }}`:                 "include 0",
		`{{ inclu|> }}`:                          "",
		`{{ .x |> }}`:                            "",
	} {
		c, off := setup(in)
		got := ""
		if h := c.Signature(off); h != nil {
			got = fmt.Sprintf("%s %d", strings.Fields(h.Signatures[0].Label)[0], h.ActiveParameter)
			for _, p := range h.Signatures[0].Parameters {
				if p.Label[0] >= p.Label[1] {
					t.Errorf("%s: bad parameter %v", in, p)
				}
			}
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestDefinition(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "file"), nil, 0o644)
	for in, want := range map[string]string{
		`{{ $x := 1 }}{{ $|>x }}`:                       "0:3",
		`{{ template "sha|>red" }}`:                     "/src/.chezmoitemplates/shared 0:0",
		`{{ define "d" }}{{ end }}{{ template "d|>" }}`: "0:10",
		`{{ include "fi|>le" }}`:                        dir + "/file 0:0",
		`{{ include "../nope|>" }}`:                     "",
		`{{ .na|>me }}`:                                 "",
	} {
		c, off := setup(in)
		c.Env.Root.Dir = dir
		got := ""
		for _, l := range c.Definition(off) {
			got = strings.TrimSpace(fmt.Sprintf("%s %d:%d", l.Path, l.Range.Start.Line, l.Range.Start.Character))
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestDiagnose(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"{{ .name }}{{ .chezmoi.sourceFile }}{{ index . \"a-b\" }}{{ .git.user | quote }}", ""},
		{"{{ .nope }}", "3 unknown-key"},
		{"{{ .git.nope }}", "7 unknown-key"},
		{"{{ .name.sub }}", ""},
		{"{{ range .git }}{{ .nope }}{{ $.nope }}{{ end }}", "31 unknown-key"},
		{"{{ with .git }}{{ .nope }}{{ else }}{{ .nope }}{{ end }}", "18 unknown-key,39 unknown-key"},
		{"# chezmoi:template:missing-key=zero\n{{ .nope }}", ""},
		{"{{ $_ := set . \"nope\" 1 }}{{ .nope }}", ""},
		{"{{ nope 1 }}", "3 unknown-function"},
		{"{{ promptString \"x\" }}", "3 init-function"},
		{"{{ template \"none\" . }}{{ template \"shared\" }}", "12 unknown-template"},
		{"{{ define \"x\" }}{{ end }}{{ template \"x\" }}", ""},
		{"{{ if }}{{ end }}", "0 syntax"},
		{"{{ $x }}", "3 syntax"},
		{"{{ if $x := .name }}{{ $x }}{{ else }}{{ $x }}{{ end }}", ""},
		{"{{ if .name }}{{ $y := 1 }}{{ end }}{{ $y }}", "39 syntax"},
		{"{{ .name", "0 syntax"},
		{"{{ if .name }}", "0 syntax"},
		{"{{ end }}", "0 syntax"},
		{"{{ break }}", "0 syntax"},
		{"{{ range .git }}{{ break }}{{ end }}", ""},
		{"{{ .a | | quote }}{{ .name ) }}", "6 syntax,18 syntax"},
		{"{{/* nope */}}{{- /* x */ -}}", ""},
		{"{{ if .name -}}\n{{ else if .git -}}\n{{ else -}}\n{{ end -}}", ""},
	}
	for _, tt := range tests {
		c, _ := setup(tt.in)
		var got []string
		for _, d := range c.Diagnose() {
			got = append(got, fmt.Sprintf("%d %s", d.Range.Start.Character, d.Code))
		}
		if strings.Join(got, ",") != tt.want {
			t.Errorf("%s: got %v, want %q\n%+v", tt.in, got, tt.want, c.Diagnose())
		}
	}
	c, _ := setup("{{ .nope }}{{ custom }}{{ if }}{{ end }}")
	c.Dialect = chezmoi.GoTmpl
	if d := c.Diagnose(); len(d) != 1 || d[0].Code != "syntax" {
		t.Errorf("gotmpl: %+v", d)
	}
	c, _ = setup("{{ .nope }}")
	c.File.Shared = true
	if d := c.Diagnose(); len(d) != 0 {
		t.Errorf("shared: %+v", d)
	}
	c, _ = setup("{{ promptString \"x\" }}{{ .nope }}")
	c.File.Config = true
	if d := c.Diagnose(); len(d) != 0 {
		t.Errorf("config: %+v", d)
	}
}
