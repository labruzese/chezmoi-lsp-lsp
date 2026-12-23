package chezmoi

import (
	"os"
	"path/filepath"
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
