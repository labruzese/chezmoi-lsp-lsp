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
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("nvim", "--headless", "--clean", "-n", "-l", filepath.Join(repo, "test/e2e/nvim_test.lua"))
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
