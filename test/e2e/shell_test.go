//go:build e2e

package e2e

import (
	"os"
	"strings"
	"testing"
)

const shell = `#!/bin/bash
# deploy things
greet() {
  {{ template "shared" . }}
}
{{ if eq .chezmoi.os "linux" -}}
editor_cmd=nvim
{{ else if eq .chezmoi.os "darwin" -}}
editor_cmd=code
{{ else -}}
editor_cmd=micro
{{ end -}}
email={{ .email | quote }}
if [ {{ .chezmoi.uid }} -eq 0 ]; then
  echo "root on {{ .chezmoi.hostname }}"
fi
greet "$editor_cmd" "$email"
echo $undefined_thing
`

func TestShell(t *testing.T) {
	need(t, "bash-language-server", "shellcheck", "shfmt", "chezmoi")
	t.Parallel()
	h := newHome(t, nil)
	settings := object{"bashIde": object{"shellcheckPath": "shellcheck", "shfmt": object{"path": "shfmt"}}}
	c := h.start(t, settings, "--", "bash-language-server", "start")
	f := c.open(h, "run_deploy.sh.tmpl", "sh", shell)
	// Only the real problem on the last line is left.
	f.expect(`17:5 .*2154`, `17:5 .*2086`)

	if s := f.hover("fi\ngree"); !strings.Contains(s, "greet") {
		t.Errorf("hover in shell: %s", s)
	}
	if s := f.hover("eq .chezmoi.o"); !strings.Contains(s, "linux") {
		t.Errorf("hover on data: %s", s)
	}
	if got := f.labels("greet \"$ed"); !got["editor_cmd"] {
		t.Errorf("shell completion: %v", got)
	}
	for label := range f.labels("greet \"$ed") {
		if strings.Contains(label, "xxxx") {
			t.Errorf("filler offered as completion: %s", label)
		}
	}
	if got := f.labels("{{ .ema"); !got["email"] || !got["chezmoi"] {
		t.Errorf("data completion: %v", got)
	}

	p := f.at("editor_cm")
	p["newName"] = "ed"
	edit := c.request("textDocument/rename", p).(object)
	var edits any
	if changes, ok := edit["changes"].(object); ok {
		edits = changes[f.uri]
	} else {
		edits = edit["documentChanges"].([]any)[0].(object)["edits"]
	}
	if got := f.apply(edits); got != strings.ReplaceAll(shell, "editor_cmd", "ed") {
		t.Errorf("rename: %s", got)
	}

	messy := strings.Replace(shell, "  echo \"root", "      echo    \"root", 1)
	f.change(messy)
	got := f.apply(c.request("textDocument/formatting", object{"textDocument": object{"uri": f.uri}, "options": object{"tabSize": 2, "insertSpaces": true}}))
	if got != shell {
		t.Errorf("formatted:\n%s", got)
	}

	f.change("{{ if .email }}\nif true; then\n{{ end }}\n{{ nope }}\n")
	f.expect(`3:3 unknown-function`, `1:0 SC1046`, `1:0 SC1073`, `4:0 SC1047`, `4:0 SC1072`)
	f.change("{{ if eq .chezmoi.os \"linux\" }}\nA=1\n{{ else }}\nif true; then\n{{ end }}\necho \"$A\"\n")
	// Reported although the other branch is fine.
	f.expect(`3:0 SC1046`, `3:0 SC1073`, `6:0 SC1047`, `6:0 SC1072`)
}

func TestZsh(t *testing.T) {
	need(t, "bash-language-server", "shellcheck", "zsh")
	t.Parallel()
	h := newHome(t, nil)
	c := h.start(t, object{}, "--", "bash-language-server", "start")
	f := c.open(h, "dot_zshrc.tmpl", "zsh.chezmoitmpl", "setopt autocd\nalias -g G='| grep'\ngreet() { echo ${(U)1} }\nexport E={{ .email }}\n")
	f.expect()
	if got := f.labels("gree"); !got["greet"] {
		t.Errorf("completion: %v", got)
	}

	// The real zsh checks each branch, and executes nothing.
	marker := h.dir + "/executed"
	rc := `export TERM=foot
plugins=(
    vi-mode
    extract
)
{{- if eq .machine "desktop" }}
[[ ! -r "$HOME/init.zsh" ]] || source "$HOME/init.zsh"
{{- else if eq .machine "laptop" }}
if [ -z "${SSH_CONNECTION}" ]; then
    echo laptop
fi
{{- else if eq .machine "server" }}
{{- end }}
PROMPT='%(?.%f.%F{red}<%?>%f)'"$PROMPT"
x=$(touch ` + marker + `)
touch ` + marker + `
`
	f.change(rc)
	f.expect()
	f.change(strings.Replace(rc, "    echo laptop\nfi\n", "    echo laptop\n", 1))
	f.expect(`14:0 .*unexpected end of file`)
	f.change(strings.Replace(rc, "    echo laptop\nfi\n", "    echo laptop\nfi\ndone\n", 1))
	f.expect("11:0 .*parse error near `done'")
	if _, err := os.Stat(marker); err == nil {
		t.Error("checking the syntax executed the file")
	}
}
