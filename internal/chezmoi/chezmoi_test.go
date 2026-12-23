package chezmoi

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	for path, want := range map[string]string{
		"/s/dot_a.sh.tmpl": "dot_a.sh", "/s/a.sh": "", "/s/.tmpl": "", "/s/.chezmoiignore": ".chezmoiignore",
		"/s/.chezmoitemplates/x/y": "y", "/s/.chezmoiexternal.toml": ".chezmoiexternal.toml", "/s/.chezmoidata.toml": "",
		"/s/modify_a": "modify_a", "/s/a.tmpl.literal": "",
	} {
		f, ok := Classify(Chezmoi, path, "# chezmoi:modify-template\n")
		if ok != (want != "") || ok && f.Name != want {
			t.Errorf("%s: %+v %v", path, f, ok)
		}
	}
	if f, _ := Classify(Chezmoi, "/s/.chezmoi.toml.tmpl", ""); !f.Config {
		t.Error("config file template not recognised")
	}
	if _, ok := Classify(Chezmoi, "/s/modify_a", "x"); ok {
		t.Error("a plain modify script is not a template")
	}
}

func TestRootAndTemplates(t *testing.T) {
	dir := t.TempDir()
	touch := func(name, text string) string {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o644)
		return path
	}
	touch("repo/.git/config", "")
	touch("repo/.chezmoiroot", "home\n")
	shared := touch("repo/home/.chezmoitemplates/a/b", "")
	file := touch("repo/home/dot_config/x.tmpl", "")
	home := filepath.Join(dir, "repo/home")
	if r := FindRoot(file); r != (Root{home, filepath.Join(dir, "repo"), true}) {
		t.Errorf("with .chezmoiroot: %+v", r)
	}
	if m := Templates(home); len(m) != 1 || m["a/b"] != shared {
		t.Errorf("templates: %v", m)
	}
	touch("other/.git/config", "")
	if r := FindRoot(touch("other/a/x.tmpl", "")); r != (Root{filepath.Join(dir, "other"), filepath.Join(dir, "other"), false}) {
		t.Errorf("plain repository: %+v", r)
	}
	touch("other/.chezmoiignore", "")
	touch("other/a/.chezmoiignore", "")
	if r := FindRoot(filepath.Join(dir, "other/a/x.tmpl")); r.Dir != filepath.Join(dir, "other") || !r.Special {
		t.Errorf("nested special files: %+v", r)
	}
}

func TestFunctions(t *testing.T) {
	f := Functions(Chezmoi)
	for _, name := range []string{"include", "quote", "trunc", "eq", "output", "promptStringOnce"} {
		if f[name] == nil || f[name].Signature == "" || f[name].Doc == "" {
			t.Errorf("%s: %+v", name, f[name])
		}
	}
	if Functions(GoTmpl)["include"] != nil {
		t.Error("include is not a Go builtin")
	}
}

func TestFindKey(t *testing.T) {
	tests := []struct {
		ext, text, path string
		line            int
	}{
		{".toml", "[data]\nmachine = \"x\"\n", "data.machine", 1},
		{".toml", "a = 1\n# data.machine = 2\ndata.machine = 1\n", "data.machine", 2},
		{".toml", "[data]\nx = \"\"\"\nmachine = 1\n\"\"\"\n\"machine\" = 2", "data.machine", 4},
		{".toml", "[data]\n[data.git] # x\nname = 1\n[other]\nname = 2", "data.git.name", 2},
		{".toml", "[data]\n[data.git]\nname = 1", "data.git", 1},
		{".toml", "[data]\ngit = { name = 1 }", "data.git.name", 1},
		{".toml", "[edit]\nmachine = 1\n[[data]]\nmachine = 1", "data.machine", -1},
		{".yaml", "edit:\n  machine: x\ndata:\n  # c\n  machine: y\n", "data.machine", 4},
		{".yaml", "data:\n    git:\n        user: x\n    user: y\n", "data.user", 3},
		{".yaml", "data:\n  text: |\n    machine: no\n\n  \"machine\": y\n", "data.machine", 4},
		{".yaml", "machine: x\n", "data.machine", -1},
		{".json", "{\n \"edit\": {\"machine\": [1, {}]},\n \"data\": {\n  \"a\": 1,\n  \"machine\": \"x\"\n }\n}", "data.machine", 4},
		{".json", "{\n // comment\n \"data\": {\"machine\": 1}}", "data.machine", -1},
		{".ini", "machine=1", "machine", -1},
	}
	for _, tt := range tests {
		line, ok := findKey(tt.ext, tt.text, strings.Split(tt.path, "."))
		if !ok {
			line = -1
		}
		if line != tt.line {
			t.Errorf("%s %q %s: got %d, want %d", tt.ext, tt.text, tt.path, line, tt.line)
		}
	}

	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(text), 0o644)
		return path
	}
	config := write("config/chezmoi.toml", "[data]\nmachine = 1")
	a := write("src/.chezmoidata.yaml", "machine: 1")
	b := write("src/.chezmoidata/x/y.json", "{\n\"machine\": 1}")
	env := Env{Root: Root{Dir: filepath.Join(dir, "src")}, Data: map[string]any{"chezmoi": map[string]any{"configFile": config}}}
	if got, want := FindKey(env, []string{"machine"}), []Place{{config, 1}, {a, 0}, {b, 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestNest(t *testing.T) {
	got := Nest(map[string]any{"a": "1", "g.x": "2", "g.y.z": "3"})
	want := map[string]any{"a": "1", "g": map[string]any{"x": "2", "y": map[string]any{"z": "3"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
