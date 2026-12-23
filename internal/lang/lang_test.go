package lang

import (
	"testing"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

func TestFill(t *testing.T) {
	tests := []struct{ lang, in, want string }{
		{"sh", "A={{ .a }}\n{{ template \"x\" }}\n", "A=xxxxxxxx\n                  \n"},
		{"sh", "f() {\n  {{ .a }}\n}", "f() {\n  xxxxxxxx\n}"},
		{"sh", "if x; then\n{{ .a }}\nfi", "if x; then\nxxxxxxxx\nfi"},
		{"lua", "x = {{ .a }}\n{{ .b }}", "x = xxxxxxxx\n        "},
		{"lua", "x =\n  {{ .a }}", "x =\n  xxxxxxxx"},
		{"json", `{"a": {{ .a }}, "b": "{{ .b }}"}`, `{"a": "xxxxxx", "b": "xxxxxxxx"}`},
		{"toml", "a = {{ .a }}\n{{ .b }}", "a = \"xxxxxx\"\n        "},
		{"yaml", "a: {{ .a }}\n{{ .b }}", "a: xxxxxxxx\n        "},
	}
	for _, tt := range tests {
		d := tmpl.Scan(tt.in, tmpl.Options{})
		if got := d.Render(nil, For(tt.lang).Fill).Text; got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.lang, got, tt.want)
		}
	}
}

func TestLanguage(t *testing.T) {
	for _, tt := range [][3]string{
		{"zsh.chezmoitmpl", "dot_zshrc", "zsh"}, {"gotmpl", "a.lua", "lua"}, {"", "a.sh", "sh"},
		{"template", "a.unknown", "template"}, {"lua", "x", "lua"},
	} {
		if got := Language(tt[0], tt[1]); got != tt[2] {
			t.Errorf("Language(%q, %q) = %q", tt[0], tt[1], got)
		}
	}
}
