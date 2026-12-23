//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestNeovim runs nvim_test.lua in a headless Neovim.
func TestNeovim(t *testing.T) {
	need(t, "nvim", "bash-language-server", "shellcheck", "lua-language-server", "chezmoi")
	t.Parallel()
	h := newHome(t, map[string]string{
		"dot_zshrc.tmpl":  "setopt autocd\n",
		"dot_bashrc.tmpl": "# {{ .email }}\necho $oops\n",
		"private_dot_config/exact_nvim/init.lua.tmpl": "local x = {{ .email | quote }}\nprint(x, nope)\n",
		"run_once_setup.tmpl":                         "{{ if true -}}\n#!/bin/bash\n{{ end -}}\necho hi\n",
		"plain.sh":                                    "#!/bin/bash\necho $oops\n",
		"modify_dot_foo.sh":                           "# chezmoi:modify-template\n{{ .email }}\n",
		".chezmoitemplates/part.lua":                  "return {{ .x }}\n",
	})
	runNeovim(t, h, "nvim_test.lua")
}

// TestNeovimMachines runs nvim_machines_test.lua on templates that differ
// between machines. GOTMPL is a directory for the runtimepath that has the
// gotmpl parser and its highlight query.
func TestNeovimMachines(t *testing.T) {
	need(t, "nvim", "bash-language-server", "shellcheck", "lua-language-server", "chezmoi", "zsh")
	if _, err := os.Stat(filepath.Join(os.Getenv("GOTMPL"), "parser/gotmpl.so")); err != nil {
		t.Fatal(err)
	}
	t.Parallel()
	h := newHome(t, map[string]string{
		".chezmoiignore": "README.md\n{{ if ne .machine \"server\" }}\n.config/server\n{{ end }}\n",
		"dot_config/wm/wm.lua.tmpl": `{{ if eq .machine "laptop" }}
local gaps = 0
{{- else }}
local gaps = 2
{{- end }}
wm.config({
  gaps = gaps,
  touchpad = {
    {{- if eq .machine "laptop" }}
    natural = true,
    {{- else }}
    natural = false,
    {{- end }}
  },
})
wm.nope()
`,
		"dot_config/foot/foot.ini.tmpl":      "# über\n{{- if eq .machine \"laptop\" }}\nsize=8\n{{- else }}\nsize=10\n{{- end }}\n",
		"dot_config/waybar/config.json.tmpl": "{\n  \"right\": [\n    \"memory\"\n    {{- if eq .machine \"laptop\" }},\n    \"battery\"\n    {{- end }}\n  ],\n  {{ if eq .machine \"laptop\" }}\"eDP-1\"{{ else }}\"DP-3\"{{ end }}: [1]\n}\n",
		"dot_zshrc.tmpl":                     "alias ls='ls -l'\n{{ if eq .machine \"laptop\" }}\ndone\n{{ end }}\n",
		"script.sh":                          "#!/bin/sh\necho $oops\n",
	})
	h.write(t, "stubs/wm.lua", "---@meta\n---@class WM\nwm = {}\n---@param t table\nfunction wm.config(t) end\n")
	h.write(t, ".local/share/chezmoi/dot_config/wm/.luarc.json", `{"workspace": {"library": ["`+h.dir+`/stubs"]}}`)
	h.write(t, ".config/foot/foot.ini", "# über\nsize=9\n")
	runNeovim(t, h, "nvim_machines_test.lua")
}

func runNeovim(t *testing.T, h *home, script string) {
	t.Helper()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("nvim", "--headless", "--clean", "-n", "-l", filepath.Join(repo, "test/e2e", script))
	cmd.Dir = h.source
	cmd.Env = append(h.env, "REPO="+repo, "WRAPPER="+binary)
	timer := time.AfterFunc(60*time.Second, func() { cmd.Process.Signal(os.Interrupt) })
	defer timer.Stop()
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil || !strings.Contains(string(out), "all passed") {
		t.Fatalf("nvim: %v", err)
	}
}
