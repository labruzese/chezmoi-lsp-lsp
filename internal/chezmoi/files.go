// Package chezmoi knows chezmoi's file layout, template functions and
// command-line interface.
package chezmoi

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// TemplatesDir is the name of the directories holding shared templates.
const TemplatesDir = ".chezmoitemplates"

// Dialect selects between chezmoi's templates and plain Go templates.
type Dialect string

// The dialects.
const (
	Chezmoi Dialect = "chezmoi"
	GoTmpl  Dialect = "gotmpl"
)

// File describes the role of a template file.
type File struct {
	// Shared is set for files in .chezmoitemplates, whose data is chosen by
	// the caller.
	Shared bool
	// Config is set for .chezmoi.<format>.tmpl, which is executed by
	// "chezmoi init" before any data exists.
	Config bool
	// Modify is set for modify_ files that are templates themselves.
	Modify bool
	// Name is the base name without the template suffix.
	Name string
	// Suffix is the template suffix that was removed.
	Suffix string
}

var (
	configRe   = regexp.MustCompile(`^\.chezmoi\.(json|jsonc|toml|yaml)\.tmpl$`)
	externalRe = regexp.MustCompile(`^\.chezmoiexternal\.(json|jsonc|toml|yaml)$`)
	modifyRe   = regexp.MustCompile(`(?m)^.*chezmoi:modify-template.*$`)
)

var goSuffixes = []string{".tmpl", ".gotmpl", ".gotxt", ".gohtml", ".tpl"}

// Classify reports whether the file is a template, and of which kind.
func Classify(dialect Dialect, path, text string) (File, bool) {
	slash := filepath.ToSlash(path)
	base := slash[strings.LastIndexByte(slash, '/')+1:]
	f := File{Name: base}
	if dialect == GoTmpl {
		for _, s := range goSuffixes {
			if len(base) > len(s) && strings.HasSuffix(base, s) {
				f.Name, f.Suffix = strings.TrimSuffix(base, s), s
				return f, true
			}
		}
		return f, false
	}
	f.Shared = strings.Contains(slash, "/"+TemplatesDir+"/")
	f.Config = configRe.MatchString(base)
	if len(base) > len(".tmpl") && strings.HasSuffix(base, ".tmpl") {
		f.Name, f.Suffix = strings.TrimSuffix(base, ".tmpl"), ".tmpl"
		return f, true
	}
	if f.Shared || base == ".chezmoiignore" || base == ".chezmoiremove" {
		return f, true
	}
	if externalRe.MatchString(base) || strings.Contains(slash, "/.chezmoiexternals/") {
		return f, true
	}
	if strings.Contains(base, "modify_") && modifyRe.MatchString(text) {
		f.Modify = true
		return f, true
	}
	return f, false
}

// Root is a chezmoi source tree.
type Root struct {
	// Dir is the directory that source paths are relative to.
	Dir string
	// Source is what chezmoi's --source flag expects. It differs from Dir if
	// there is a .chezmoiroot file.
	Source string
	// Special is set if the tree holds files that only chezmoi uses.
	Special bool
}

// FindRoot returns the source tree containing path. Without a .chezmoiroot
// file that is the outermost directory of the repository that holds one of
// chezmoi's special files, or else the repository itself.
func FindRoot(path string) Root {
	var best Root
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if data, err := os.ReadFile(filepath.Join(dir, ".chezmoiroot")); err == nil {
			root := filepath.Join(dir, filepath.FromSlash(strings.TrimSpace(string(data))))
			if Within(root, path) {
				return Root{root, dir, true}
			}
		}
		if special, _ := filepath.Glob(filepath.Join(dir, ".chezmoi*")); len(special) > 0 {
			best = Root{dir, dir, true}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			if best.Dir == "" {
				best = Root{Dir: dir, Source: dir}
			}
			return best
		}
		if dir == filepath.Dir(dir) {
			return best
		}
	}
}

// Within reports whether path is dir or below it.
func Within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Templates maps the names of all shared templates below root to their paths.
func Templates(root string) map[string]string {
	out := map[string]string{}
	if root == "" {
		return out
	}
	filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if e.IsDir() && e.Name() == ".git" {
			return filepath.SkipDir
		}
		if !e.IsDir() || e.Name() != TemplatesDir {
			return nil
		}
		filepath.WalkDir(path, func(file string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				if rel, err := filepath.Rel(path, file); err == nil {
					out[filepath.ToSlash(rel)] = file
				}
			}
			return nil
		})
		return filepath.SkipDir
	})
	return out
}
