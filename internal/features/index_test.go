package features

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// tree writes a source tree and returns a Context for text as main.tmpl in it,
// on a machine that is a "desktop".
func tree(t *testing.T, text string, files map[string]string) (*Context, int) {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c, off := setup(text)
	c.Path = filepath.Join(dir, "main.tmpl")
	c.Env.Root.Dir = dir
	c.Env.Data["machine"] = "desktop"
	x := &Index{}
	c.Uses = func() []Use { return x.Uses(dir, map[string]*tmpl.Doc{c.Path: c.Doc}) }
	return c, off
}

var machines = map[string]string{
	"a.tmpl":           `{{ if eq .machine "laptop" }}1{{ else if eq .machine "server" "desktop" }}2{{ end }}`,
	"b/dot_b.tmpl":     `{{ if (ne "laptop" $.machine) }}1{{ end }}{{ .git.user }}`,
	"main.tmpl":        `{{ if eq .machine "stale" }}{{ end }}`, // open, so the text on disk does not count
	"plain.sh":         `{{ if eq .machine "plain" }}{{ end }}`,
	"modify_x":         "# chezmoi:modify-template\n" + `{{ if eq .machine "server" }}{{ end }}`,
	".git/x.tmpl":      `{{ if eq .machine "git" }}{{ end }}`,
	".chezmoiignore":   `{{ if eq .chezmoi.os "linux" }}{{ end }}`,
	".chezmoidata.yml": "machine: x\n",
}

func TestValueCompletion(t *testing.T) {
	tests := []struct{ in, want, applied string }{
		{`{{ if eq .machine "|>" }}`, "laptop:2 files server:2 files desktop:this machine", `{{ if eq .machine "laptop" }}`},
		{`{{ if eq .machine "la|>p" }}`, "laptop:2 files server:2 files desktop:this machine", `{{ if eq .machine "laptop" }}`},
		{`{{ if eq .machine "|>`, "laptop:2 files server:2 files desktop:this machine", `{{ if eq .machine "laptop`},
		{`{{ if or (eq .machine "x") (ne .machine "|>") }}`, "laptop:2 files server:2 files desktop:this machine x:1 file", ""},
		{`{{ with .git }}{{ if eq .user "|>" }}{{ end }}{{ end }}`, "u:this machine", ""},
		{`{{ if eq (lower .machine) "|>" }}`, "", ""},
		{`{{ if contains .machine "|>" }}`, "", ""},
	}
	for _, tt := range tests {
		c, off := tree(t, tt.in, machines)
		var got []string
		items := c.Complete(off)
		for _, i := range items {
			got = append(got, i.Label+":"+i.Detail)
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s: %q", tt.in, got)
		}
		if tt.applied != "" && len(items) > 0 {
			s := c.Doc.Lines.Span(items[0].TextEdit.Range)
			if got := c.Doc.Text[:s.Start] + items[0].TextEdit.NewText + c.Doc.Text[s.End:]; got != tt.applied {
				t.Errorf("%s: applied: %s", tt.in, got)
			}
		}
	}
}

func TestReferences(t *testing.T) {
	tests := []struct{ in, want string }{
		{`{{ .mach|>ine }}`, "a.tmpl:0:9 a.tmpl:0:44 b/dot_b.tmpl:0:19 main.tmpl:0:3 modify_x:1:9"},
		{`{{ if eq .machine "lap|>top" }}{{ end }}`, "a.tmpl:0:18 b/dot_b.tmpl:0:10 main.tmpl:0:18"},
		{`{{ .gi|>t.user }}`, "b/dot_b.tmpl:0:45 main.tmpl:0:3"},
		{`{{ .gi|>t }}`, "b/dot_b.tmpl:0:45 main.tmpl:0:3"},
		{`{{ inc|>lude "x" }}`, ""},
		{`{{ include "|>x" }}`, ""},
	}
	for _, tt := range tests {
		c, off := tree(t, tt.in, machines)
		var got []string
		for _, l := range c.References(off) {
			rel, _ := filepath.Rel(c.Env.Root.Dir, l.Path)
			got = append(got, fmt.Sprintf("%s:%d:%d", filepath.ToSlash(rel), l.Range.Start.Line, l.Range.Start.Character))
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s: %q", tt.in, got)
		}
	}
}

func TestValueHover(t *testing.T) {
	c, off := tree(t, `{{ .mach|>ine }}`, machines)
	h := c.Hover(off)
	if h == nil {
		t.Fatal("nothing")
	}
	for _, want := range []string{`"desktop"`, "Compared with:", "`\"laptop\"` in 2 files", "`\"desktop\"` in 1 file"} {
		if !strings.Contains(h.Contents.Value, want) {
			t.Errorf("no %s in %s", want, h.Contents.Value)
		}
	}
	c, off = tree(t, `{{ if eq .machine "lap|>top" }}{{ end }}`, machines)
	if h := c.Hover(off); h == nil || !strings.Contains(h.Contents.Value, "in 3 files") || !strings.Contains(h.Contents.Value, `On this machine it is `+"`\"desktop\"`") {
		t.Errorf("%+v", h)
	}
	c, off = tree(t, `{{ .other|> }}{{ if eq .other "a" }}{{ end }}`, nil)
	if h := c.Hover(off - 1); h == nil || !strings.Contains(h.Contents.Value, "Not in the template data") {
		t.Errorf("%+v", h)
	}
}

func TestMisspelt(t *testing.T) {
	for in, want := range map[string]string{
		`{{ if eq .machine "latpop" }}{{ end }}`:                                     `did you mean "laptop"`,
		`{{ if eq .machine "dekstop" }}{{ end }}`:                                    `did you mean "desktop"`,
		`{{ if eq .machine "laptop" }}{{ end }}`:                                     "",
		`{{ if eq .machine "phone" }}{{ end }}`:                                      "",
		`{{ if eq .machine "latpop" }}{{ end }}{{ if eq .machine "latpop" }}{{end}}`: "", // used twice, so probably meant
		`{{ if eq .name "latpop" }}{{ end }}`:                                        "",
	} {
		c, _ := tree(t, in, machines)
		var got []string
		for _, d := range c.Diagnose() {
			got = append(got, d.Message)
		}
		if s := strings.Join(got, "\n"); want == "" && s != "" || !strings.Contains(s, want) {
			t.Errorf("%s: %q", in, got)
		}
	}
	for _, p := range [][2]string{{"server1", "server2"}, {"work", "word"}, {"laptop", "desktop"}} {
		if nearMiss(p[0], p[1]) {
			t.Errorf("%q", p)
		}
	}
}

func TestChoices(t *testing.T) {
	c, _ := tree(t, "", machines)
	desktop := "desktop"
	want := []Choice{{"machine", []string{"desktop", "laptop", "server"}, &desktop}}
	if got := c.Choices(); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

func TestIndexNoticesChanges(t *testing.T) {
	c, _ := tree(t, "", machines)
	x := &Index{}
	dir := c.Env.Root.Dir
	before := len(x.Uses(dir, nil))
	os.WriteFile(filepath.Join(dir, "a.tmpl"), []byte("{{ .name }}"), 0o644)
	if n := len(x.Uses(dir, nil)); n != before {
		t.Errorf("read again too soon: %d, %d", before, n)
	}
	x.at = x.at.Add(-indexTTL)
	if n := len(x.Uses(dir, nil)); n >= before {
		t.Errorf("not read again: %d, %d", before, n)
	}
}

func TestInactive(t *testing.T) {
	data := map[string]any{"machine": "desktop", "gui": true, "git": map[string]any{"user": ""}}
	laptop := map[string]any{"machine": "laptop"}
	// Capitals are inactive.
	tests := []struct {
		in   string
		data map[string]any
	}{
		{`{{ if eq .machine "laptop" }}A{{ else }}b{{ end }}`, data},
		{`{{ if eq .machine "laptop" }}a{{ else }}B{{ end }}`, laptop},
		{`{{ if eq .machine "server" }}A{{ else if eq "desktop" .machine }}b{{ else if .x }}C{{ else }}D{{ end }}`, data},
		{`{{ if .x }}a{{ else if eq .machine "laptop" }}B{{ else }}c{{ end }}`, data},
		{`{{ if .x }}a{{ else if eq .machine "desktop" }}b{{ else }}C{{ end }}`, data},
		{`{{ if .gui }}a{{ if eq .machine "laptop" }}B{{ end }}c{{ else }}D{{ if .x }}E{{ end }}{{ end }}`, data},
		{`{{ if .gui }}a{{ else }}b{{ end }}`, laptop}, // unknown there
		{`{{ if not .gui }}A{{ end }}{{ if not (eq .machine "desktop") }}B{{ end }}`, data},
		{`{{ if and .gui (ne .machine "desktop") }}A{{ end }}{{ if and .x (ne .machine "desktop") }}B{{ end }}`, data},
		{`{{ if or .x .gui }}a{{ else }}B{{ end }}{{ if or .x .y }}a{{ else }}b{{ end }}`, data},
		{`{{ if eq .machine "laptop" "desktop" }}a{{ else }}B{{ end }}`, data},
		{`{{ if eq .machine .x "desktop" }}a{{ else }}B{{ end }}{{ if eq .machine .x "laptop" }}a{{ else }}b{{ end }}`, data},
		{`{{ if lookPath "x" }}a{{ else }}b{{ end }}{{ if .machine | eq "laptop" }}a{{ end }}`, data},
		{`{{ if eq (lower .machine) "laptop" }}a{{ end }}{{ if (index . "x").y }}a{{ end }}`, data},
		{`{{ with .git.user }}A{{ else }}b{{ end }}{{ with $m := .machine }}a{{ else }}b{{ end }}`, data},
		{`{{ range .git }}{{ if eq .machine "laptop" }}a{{ end }}{{ if eq $.machine "laptop" }}B{{ end }}{{ end }}`, data},
		{`{{ if eq .machine 1 }}a{{ end }}{{ if 0 }}B{{ end }}{{ if (eq .machine "laptop" }}a{{ end }}`, data},
		{`{{ if eq .machine "laptop" }}A`, data},
	}
	for _, tt := range tests {
		c, _ := setup(tt.in)
		c.Env.Data = data
		var got strings.Builder
		for _, r := range c.Inactive(tt.data) {
			s := c.Doc.Lines.Span(r)
			got.WriteString(c.Doc.Text[s.Start:s.End])
		}
		for _, r := range tt.in {
			if r >= 'A' && r <= 'E' && !strings.ContainsRune(got.String(), r) {
				t.Errorf("%s: %c should be inactive, got %q", tt.in, r, got.String())
			}
		}
		if s := stripActions(got.String()); strings.ToUpper(s) != s {
			t.Errorf("%s: got %q", tt.in, s)
		}
	}
	c, _ := setup(tests[0].in)
	c.Env.Data, c.File = nil, chezmoi.File{}
	if got := c.Inactive(nil); len(got) != 0 {
		t.Errorf("without data: %v", got)
	}
}

func stripActions(s string) string {
	d := tmpl.Scan(s, tmpl.Options{})
	return strings.ReplaceAll(d.Render(tmpl.Selection{}, func(tmpl.FillContext) tmpl.Style { return tmpl.Blank }).Text, " ", "")
}
