//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

const lua = `local M = {}
{{ if eq .chezmoi.os "linux" }}
local clipboard = "wl-copy"
{{ else }}
local clipboard = "pbcopy"
{{ end }}

---@param name string
---@return string
function M.greet(name)
  return "hi " .. name .. {{ .email | quote }}
end

M.size = {{ if eq .chezmoi.hostname "big" }}14{{ else }}11{{ end }}
M.user = {
  email = "{{ .email }}",
  name = {{ .git.name | quote }},
  {{ range .chezmoi }}{{ end }}
}
print(clipboard, M.greet("x"))
return M
`

func TestLua(t *testing.T) {
	need(t, "lua-language-server", "chezmoi")
	t.Parallel()
	h := newHome(t, nil)
	c := h.start(t, object{}, "--", "lua-language-server")
	f := c.open(h, "dot_config/nvim/init.lua.tmpl", "lua", lua)
	// Until its workspace is loaded the server answers with the progress.
	for deadline := time.Now().Add(20 * time.Second); strings.Contains(f.hover("print(clipboard, M.gree"), "Workspace loading"); {
		if time.Now().After(deadline) {
			t.Fatal("the workspace is still loading")
		}
		time.Sleep(100 * time.Millisecond)
	}
	f.expect()

	if s := f.hover("print(clipboard, M.gree"); !strings.Contains(s, "name: string") {
		t.Errorf("hover: %s", s)
	}
	if got := f.labels("print(clipboard, M.gree"); !got["greet"] && !got["greet(name)"] {
		t.Errorf("completion: %v", got)
	}
	if got := f.labels("{{ .git.na"); !got["name"] || len(got) != 1 {
		t.Errorf("data completion: %v", got)
	}

	f.change(strings.Replace(lua, "return M\n", "return M.nope(undefined_name)\n", 1))
	f.expect(`20:14 undefined-global .*undefined_name`)
	// An error in one branch only.
	f.change(strings.Replace(lua, `"pbcopy"`, `= "pbcopy"`, 1))
	f.expect(`4:17 miss-exp`, `4:18 unknown-symbol`, `4:20 exp-in-action`)
	f.change(lua)
	f.expect()
}
