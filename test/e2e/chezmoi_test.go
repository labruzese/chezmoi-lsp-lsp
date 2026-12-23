//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChezmoi(t *testing.T) {
	need(t, "bash-language-server", "chezmoi")
	t.Parallel()
	h := newHome(t, map[string]string{"lib/part.sh": "echo part\n", ".chezmoidata.yaml": "colors: {fg: red}\n"})
	marker := filepath.Join(h.dir, "executed")
	c := h.start(t, object{}, "--", "bash-language-server", "start")
	text := "# {{ output \"touch\" \"" + marker + "\" }}{{ .email }}\n" +
		"# {{ .colors.fg }} {{ .colors.bg }} {{ template \"shared\" }} {{ template \"none\" }} {{ include \"lib/part.sh\" }}\n"
	f := c.open(h, "dot_profile.tmpl", "sh", text)
	f.expect(`1:29 unknown-key`, `1:72 unknown-template`)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the template was executed without being asked")
	}

	locate := func(what string) string {
		list, _ := c.request("textDocument/definition", f.at(what)).([]any)
		if len(list) != 1 {
			return ""
		}
		return list[0].(object)["uri"].(string)
	}
	if got := locate(`template "sha`); !strings.HasSuffix(got, "/.chezmoitemplates/shared") {
		t.Errorf("definition of a template: %q", got)
	}
	if got := locate(`include "lib`); !strings.HasSuffix(got, "/lib/part.sh") {
		t.Errorf("definition of an included file: %q", got)
	}

	f.change("# {{ output \"touch\" \"" + marker + "\" }}{{ .email }} unsaved\n")
	r := c.request("workspace/executeCommand", object{"command": "chezmoi-lsp-lsp.preview", "arguments": []any{f.uri}}).(object)
	if r["text"] != "# me@example.com unsaved\n" {
		t.Errorf("preview: %q", r["text"])
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the preview did not execute the template")
	}
}

// TestMachines uses the template features on their own.
func TestMachines(t *testing.T) {
	need(t, "chezmoi")
	t.Parallel()
	const foot = `{{- if eq .machine "laptop" }}
size=8
{{- else }}
size=10
{{- end }}
name={{ .git.name }}
`
	h := newHome(t, map[string]string{
		"private_dot_config/foot/foot.ini.tmpl": foot,
		"dot_zshenv.tmpl":                       "{{ if eq .machine \"laptop\" }}{{ else if eq .machine \"server\" }}{{ end }}\n",
		".chezmoiignore":                        "{{ if ne .machine \"laptop\" }}\nx\n{{ end }}\n",
	})
	c := h.start(t, object{})
	f := c.open(h, "private_dot_config/foot/foot.ini.tmpl", "dosini", foot)
	f.expect()
	if got := f.labels(`eq .machine "`); !got["laptop"] || !got["server"] || !got["desktop"] || len(got) != 3 {
		t.Errorf("completion: %v", got)
	}
	if s := f.hover("eq .mach"); !strings.Contains(s, "desktop") || !strings.Contains(s, "in 3 files") {
		t.Errorf("hover: %s", s)
	}
	p := f.at("eq .mach")
	p["context"] = object{"includeDeclaration": false}
	if list, _ := c.request("textDocument/references", p).([]any); len(list) != 4 {
		t.Errorf("references: %v", list)
	}
	list, _ := c.request("textDocument/definition", f.at("eq .mach")).([]any)
	if len(list) != 1 || !strings.HasSuffix(list[0].(object)["uri"].(string), "/.config/chezmoi/chezmoi.toml") ||
		list[0].(object)["range"].(object)["start"].(object)["line"] != 2.0 {
		t.Errorf("definition: %v", list)
	}

	run := func(command string, args ...any) object {
		r, _ := c.request("workspace/executeCommand", object{"command": "chezmoi-lsp-lsp." + command, "arguments": append([]any{f.uri}, args...)}).(object)
		return r
	}
	if r := run("preview"); r["text"] != "\nsize=10\nname=Me\n" {
		t.Errorf("preview: %q", r["text"])
	}
	if r := run("preview", object{"machine": "laptop", "git.name": "You"}); r["text"] != "\nsize=8\nname=You\n" {
		t.Errorf("preview for another machine: %q", r["text"])
	}

	if r := run("target"); r["path"] != filepath.Join(h.dir, ".config/foot/foot.ini") {
		t.Errorf("target: %v", r)
	}

	f.change("{{ if eq .machine \"latpop\" }}{{ end }}\n")
	f.expect(`0:18 unusual-value .*"laptop"`)
}
