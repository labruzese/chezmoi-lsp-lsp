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
