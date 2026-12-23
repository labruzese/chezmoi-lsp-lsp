// Package lang holds the per-language rules for hiding template actions.
package lang

import (
	"path"
	"strings"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// Profile adapts masking to one language.
type Profile struct {
	Name string
	// Ext is the extension a file must have for language servers to recognise
	// it, or empty.
	Ext string
	// Fill chooses the filler for actions that produce output.
	Fill tmpl.FillFunc
	// noise lists diagnostic codes that are meaningless when they touch filler,
	// lineNoise those that are when there is filler on the same line.
	noise, lineNoise map[string]bool
}

// Noise reports whether a diagnostic with this code should be dropped when its
// range touches a template action (touch) or when there is an action on one of
// its lines (line).
func (p *Profile) Noise(code string) (touch, line bool) {
	code = strings.TrimPrefix(code, "SC")
	return p.noise[code], p.lineNoise[code]
}

func set(items ...string) map[string]bool {
	m := map[string]bool{}
	for _, i := range items {
		m[i] = true
	}
	return m
}

var (
	shellNoise = set(
		"2034", "2154", // unused, unassigned
		"2037", "2209", "2288", // looks like a command name
	)
	// ShellCheck reports these at the operator, not at the operand.
	shellLineNoise = set(
		"2050", "2078", "2157", "2158", "2159", "2160", "2161", // constant tests
		"2170", "2193", "2194", // not a number, never equal, constant case word
		"2043", "2066", // loop runs once
	)
)

var (
	shell = &Profile{Name: "shell", Fill: fillShell, noise: shellNoise, lineNoise: shellLineNoise}
	zsh   = &Profile{Name: "zsh", Ext: ".zsh", Fill: fillShell, noise: shellNoise, lineNoise: shellLineNoise}
	lua   = &Profile{Name: "lua", Ext: ".lua", Fill: fillLua, noise: set(
		"undefined-global", "lowercase-global", "undefined-field", "need-check-nil",
		"param-type-mismatch", "assign-type-mismatch", "return-type-mismatch", "cast-local-type",
		"trailing-space",
	)}
	data    = &Profile{Name: "data", Fill: fillData}
	generic = &Profile{Name: "generic", Fill: fillGeneric}
)

var profiles = map[string]*Profile{
	"sh": shell, "bash": shell, "shellscript": shell, "ksh": shell, "zsh": zsh,
	"lua": lua, "luau": lua,
	"json": data, "jsonc": data, "json5": data, "toml": data,
}

var extensions = map[string]string{
	".sh": "sh", ".bash": "bash", ".zsh": "zsh", ".lua": "lua",
	".json": "json", ".jsonc": "jsonc", ".toml": "toml", ".yaml": "yaml", ".yml": "yaml",
	".css": "css", ".html": "html", ".py": "python", ".rb": "ruby", ".md": "markdown",
}

// Language removes template markers from a language ID, such as the
// "zsh.chezmoitmpl" that chezmoi.vim uses. If nothing is left it guesses from
// the file name, which must not include the .tmpl suffix.
func Language(id, name string) string {
	for _, part := range strings.Split(id, ".") {
		switch part {
		case "", "chezmoitmpl", "gotmpl", "gotexttmpl", "gohtmltmpl", "template", "go-template":
		default:
			return part
		}
	}
	if l := extensions[strings.ToLower(path.Ext(name))]; l != "" {
		return l
	}
	return id
}

// For returns the profile for a language returned by Language.
func For(language string) *Profile {
	if p := profiles[language]; p != nil {
		return p
	}
	return generic
}

func lastWord(s string) string {
	i := len(s)
	for i > 0 && (s[i-1] == '_' || s[i-1] >= '0' && s[i-1] <= '9' || s[i-1] >= 'a' && s[i-1] <= 'z' || s[i-1] >= 'A' && s[i-1] <= 'Z') {
		i--
	}
	return s[i:]
}

// expects reports whether the text before the filler demands that something
// follows: it ends in one of the characters or words.
func expects(before, chars string, words ...string) bool {
	before = strings.TrimSpace(before)
	if before == "" {
		return false
	}
	if strings.IndexByte(chars, before[len(before)-1]) >= 0 {
		return true
	}
	last := lastWord(before)
	for _, w := range words {
		if w == last {
			return true
		}
	}
	return false
}

func fillGeneric(c tmpl.FillContext) tmpl.Style {
	if c.Alone {
		return tmpl.Blank
	}
	return tmpl.Ident
}

// fillShell keeps otherwise empty bodies valid: "then" and "{" need a command.
func fillShell(c tmpl.FillContext) tmpl.Style {
	if c.Alone && !expects(c.Before, `{()\|&!`, "then", "do", "else", "elif", "if", "while", "until") {
		return tmpl.Blank
	}
	return tmpl.Ident
}

func fillLua(c tmpl.FillContext) tmpl.Style {
	if c.Alone && !expects(c.Before, `=,({[+-*/%^#<>~&|.`, "return", "and", "or", "not", "in") {
		return tmpl.Blank
	}
	return tmpl.Ident
}

// fillData handles formats in which a bare word is not a value.
func fillData(c tmpl.FillContext) tmpl.Style {
	if c.Alone && !expects(c.Before, `:=[,`) {
		return tmpl.Blank
	}
	line := c.Before[strings.LastIndexByte(c.Before, '\n')+1:]
	if strings.Count(strings.ReplaceAll(line, `\"`, ""), `"`)%2 == 1 {
		return tmpl.Ident
	}
	joined := func(s string) bool { return s != "" && strings.IndexByte(" \t\r\n,:=[]{}", s[0]) < 0 }
	if joined(c.After) || line != "" && joined(line[len(line)-1:]) {
		return tmpl.Ident
	}
	return tmpl.Quoted
}
