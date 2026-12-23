package chezmoi

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Place is a line in a file, counted from zero.
type Place struct {
	Path string
	Line int
}

// FindKey returns the lines on which a key of the template data is set, in
// chezmoi's config file or .chezmoidata. It reads the files line by line, so
// it misses unusual ways to write a key.
func FindKey(env Env, path []string) []Place {
	var out []Place
	look := func(file string, path []string) {
		text, err := os.ReadFile(file)
		if err != nil {
			return
		}
		if line, ok := findKey(filepath.Ext(file), string(text), path); ok {
			out = append(out, Place{file, line})
		}
	}
	if own, ok := env.Data["chezmoi"].(map[string]any); ok {
		if file, _ := own["configFile"].(string); file != "" {
			look(file, append([]string{"data"}, path...))
		}
	}
	if env.Root.Dir != "" {
		files, _ := filepath.Glob(filepath.Join(env.Root.Dir, ".chezmoidata.*"))
		for _, file := range files {
			look(file, path)
		}
		filepath.WalkDir(filepath.Join(env.Root.Dir, ".chezmoidata"), func(file string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				look(file, path)
			}
			return nil
		})
	}
	return out
}

func findKey(ext, text string, path []string) (line int, ok bool) {
	switch ext {
	case ".toml":
		return findTOML(text, path)
	case ".yaml", ".yml":
		return findYAML(text, path)
	case ".json", ".jsonc":
		return findJSON(text, path)
	}
	return 0, false
}

// splitKey splits a dotted TOML key.
func splitKey(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ".") {
		out = append(out, unquote(strings.TrimSpace(part)))
	}
	return out
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

func startsWith(path, prefix []string) bool {
	if len(prefix) > len(path) {
		return false
	}
	for i := range prefix {
		if path[i] != prefix[i] {
			return false
		}
	}
	return true
}

func findTOML(text string, path []string) (int, bool) {
	var table []string
	multiline := ""
	for i, l := range strings.Split(text, "\n") {
		if multiline != "" {
			if strings.Contains(l, multiline) {
				multiline = ""
			}
			continue
		}
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			if end := strings.IndexByte(l, ']'); end > 0 && !strings.HasPrefix(l, "[[") {
				table = splitKey(l[1:end])
				if len(table) == len(path) && startsWith(path, table) {
					return i, true
				}
			} else {
				table = []string{"[["} // matches nothing
			}
			continue
		}
		key, value, isPair := strings.Cut(l, "=")
		if !isPair || strings.HasPrefix(l, "#") {
			continue
		}
		full := append(append([]string{}, table...), splitKey(key)...)
		if len(full) == len(path) && startsWith(path, full) {
			return i, true
		}
		value = strings.TrimSpace(value)
		if startsWith(path, full) && strings.HasPrefix(value, "{") {
			return i, true // an inline table
		}
		for _, quotes := range []string{`"""`, "'''"} {
			if strings.HasPrefix(value, quotes) && !strings.Contains(value[3:], quotes) {
				multiline = quotes
			}
		}
	}
	return 0, false
}

func findYAML(text string, path []string) (int, bool) {
	type level struct {
		indent int
		match  bool
	}
	var stack []level
	block := -1 // indentation of the key of a block scalar
	for i, l := range strings.Split(text, "\n") {
		body := strings.TrimLeft(l, " ")
		indent := len(l) - len(body)
		body = strings.TrimSpace(body)
		if body == "" || body[0] == '#' {
			continue
		}
		if block >= 0 {
			if indent > block {
				continue
			}
			block = -1
		}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		key, value, isPair := strings.Cut(body+" ", ": ")
		if !isPair {
			if key, isPair = strings.CutSuffix(body, ":"); !isPair {
				continue
			}
		}
		n := len(stack)
		match := (n == 0 || stack[n-1].match) && n < len(path) && unquote(key) == path[n]
		value = strings.TrimSpace(value)
		if match && (n == len(path)-1 || strings.HasPrefix(value, "{")) {
			return i, true
		}
		stack = append(stack, level{indent, match})
		if strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") {
			block = indent
		}
	}
	return 0, false
}

func findJSON(text string, path []string) (int, bool) {
	dec := json.NewDecoder(strings.NewReader(text))
	depth := 0 // of path matched so far
	for {
		t, err := dec.Token()
		if err != nil || t != json.Delim('{') {
			return 0, false
		}
		for {
			t, err := dec.Token()
			if err != nil || t == json.Delim('}') {
				return 0, false
			}
			if t == path[depth] {
				if depth++; depth == len(path) {
					return bytes.Count([]byte(text[:dec.InputOffset()]), []byte("\n")), true
				}
				break
			}
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				return 0, false
			}
		}
	}
}
