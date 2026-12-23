// Command gendocs regenerates internal/chezmoi/functions.json from the
// documentation of chezmoi and sprig. Run it from this directory:
//
//	go run . -out ../../internal/chezmoi/functions.json
package main

import (
	"encoding/json"
	"flag"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Masterminds/sprig/v3"
)

type function struct {
	Name string `json:"name"`
	// Signature is the call as documented, such as "include filename".
	Signature string   `json:"signature"`
	Params    []string `json:"params,omitempty"`
	Doc       string   `json:"doc,omitempty"`
	URL       string   `json:"url,omitempty"`
	Origin    string   `json:"origin"`
	Init      bool     `json:"init,omitempty"`
}

type variable struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Doc  string `json:"doc"`
}

type output struct {
	ChezmoiVersion string     `json:"chezmoiVersion"`
	SprigVersion   string     `json:"sprigVersion"`
	Functions      []function `json:"functions"`
	Variables      []variable `json:"variables"`
}

func moduleDir(module string) (dir, version string) {
	out, err := exec.Command("go", "mod", "download", "-json", module).Output()
	if err != nil {
		log.Fatalf("go mod download %s: %v\n%s", module, err, out)
	}
	var info struct{ Dir, Version string }
	if err := json.Unmarshal(out, &info); err != nil {
		log.Fatal(err)
	}
	return info.Dir, info.Version
}

func read(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

var (
	paramRe      = regexp.MustCompile(`\[?\*[^*]+\*\]?(\.\.\.)?\]?`)
	admonitionRe = regexp.MustCompile(`^(?:!!!|\?\?\?) (\w+)(?: "(.*)")?$`)
	refLinkRe    = regexp.MustCompile(`\[([^\]\[]+)\]\[[^\]]*\]`)
	refDefRe     = regexp.MustCompile(`(?m)^\[[^\]]+\]: .*\n?`)
	localLinkRe  = regexp.MustCompile(`\]\((/[^)]*?)(?:index)?\.md(#[^)]*)?\)`)
	includeRe    = regexp.MustCompile(`(?m)^\s*--8<--.*\n?`)
)

// markdown turns MkDocs extensions into plain Markdown.
func markdown(s string) string {
	s = refDefRe.ReplaceAllString(s, "")
	s = refLinkRe.ReplaceAllString(s, "$1")
	s = localLinkRe.ReplaceAllString(s, "](https://www.chezmoi.io$1/$2)")
	s = includeRe.ReplaceAllString(s, "")
	var out []string
	indented := false
	for _, line := range strings.Split(s, "\n") {
		if m := admonitionRe.FindStringSubmatch(line); m != nil {
			title := m[2]
			if title == "" {
				title = strings.ToUpper(m[1][:1]) + m[1][1:]
			}
			out = append(out, "**"+title+"**")
			indented = true
			continue
		}
		if indented {
			if rest, ok := strings.CutPrefix(line, "    "); ok {
				line = rest
			} else if line != "" {
				indented = false
			}
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func chezmoiFunctions(dir string) (functions []function, variables []variable) {
	docs := filepath.Join(dir, "assets/chezmoi.io/docs/reference/templates")
	byName := map[string]function{}
	filepath.WalkDir(docs, func(path string, e os.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".md") || e.Name() == "index.md" || filepath.Dir(path) == docs {
			return err
		}
		title, body, _ := strings.Cut(read(path), "\n")
		name := strings.TrimSuffix(e.Name(), ".md")
		if i := strings.Index(title, "`"); i >= 0 {
			title = title[i:]
		} else {
			title = strings.TrimPrefix(title, "# ")
		}
		f := function{Name: name, Doc: markdown(body), Origin: "chezmoi"}
		clean := func(s string) string { return strings.NewReplacer("*", "", "`", "").Replace(s) }
		for _, p := range paramRe.FindAllString(title, -1) {
			f.Params = append(f.Params, clean(p))
		}
		f.Signature = strings.Join(append([]string{name}, f.Params...), " ")
		category := filepath.Base(filepath.Dir(path))
		f.Init = category == "init-functions"
		f.URL = "https://www.chezmoi.io/reference/templates/" + category + "/" + name + "/"
		byName[name] = f
		return nil
	})

	// The source is authoritative for which functions exist.
	source := read(filepath.Join(dir, "internal/cmd/config.go"))
	start := strings.Index(source, "// The completion template function is added")
	end := start + strings.Index(source[start:], "c.addTemplateFunc(")
	if start < 0 || end <= start {
		log.Fatal("cannot find the function table in config.go")
	}
	for _, m := range regexp.MustCompile(`(?m)^\t\t"(\w+)":`).FindAllStringSubmatch(source[start:end], -1) {
		if _, ok := byName[m[1]]; !ok {
			log.Printf("undocumented: %s", m[1])
			byName[m[1]] = function{Name: m[1], Signature: m[1] + " …", Origin: "chezmoi"}
		}
	}
	for _, f := range byName {
		functions = append(functions, f)
	}

	for _, line := range strings.Split(read(filepath.Join(docs, "variables.md")), "\n") {
		cells := strings.Split(line, "|")
		if len(cells) != 5 || !strings.HasPrefix(strings.TrimSpace(cells[1]), "`.") {
			continue
		}
		variables = append(variables, variable{
			Name: strings.Trim(strings.TrimSpace(cells[1]), "`"),
			Type: strings.TrimSpace(cells[2]),
			Doc:  markdown(strings.TrimSpace(cells[3])),
		})
	}
	return functions, variables
}

func sprigFunctions(dir string) []function {
	docs := map[string]string{}
	pages := map[string]string{}
	files, _ := filepath.Glob(filepath.Join(dir, "docs", "*.md"))
	heading := regexp.MustCompile(`(?m)^#{2,3} (.+)$`)
	for _, file := range files {
		text := read(file)
		at := heading.FindAllStringSubmatchIndex(text, -1)
		for i, m := range at {
			end := len(text)
			if i+1 < len(at) {
				end = at[i+1][0]
			}
			for _, name := range regexp.MustCompile(`,\s*| and `).Split(text[m[2]:m[3]], -1) {
				docs[name] = strings.TrimSpace(text[m[1]:end])
				pages[name] = strings.TrimSuffix(filepath.Base(file), ".md")
			}
		}
	}
	var out []function
	for name, fn := range sprig.TxtFuncMap() {
		t := reflect.TypeOf(fn)
		f := function{Name: name, Origin: "sprig", Doc: docs[name]}
		if page := pages[name]; page != "" {
			f.URL = "https://masterminds.github.io/sprig/" + page + ".html"
		}
		for i := 0; i < t.NumIn(); i++ {
			p := strings.ReplaceAll(t.In(i).String(), "interface {}", "any")
			if t.IsVariadic() && i == t.NumIn()-1 {
				p = strings.ReplaceAll(t.In(i).Elem().String(), "interface {}", "any") + "..."
			}
			f.Params = append(f.Params, p)
		}
		f.Signature = strings.Join(append([]string{name}, f.Params...), " ")
		if t.NumOut() > 0 {
			f.Signature += " → " + strings.ReplaceAll(t.Out(0).String(), "interface {}", "any")
		}
		out = append(out, f)
	}
	return out
}

func main() {
	log.SetFlags(0)
	out := flag.String("out", "functions.json", "output `file`")
	version := flag.String("chezmoi", "latest", "chezmoi `version`")
	flag.Parse()

	chezmoiDir, chezmoiVersion := moduleDir("chezmoi.io/chezmoi/v2@" + *version)
	sprigDir, sprigVersion := moduleDir("github.com/Masterminds/sprig/v3")
	result := output{ChezmoiVersion: chezmoiVersion, SprigVersion: sprigVersion}
	seen := map[string]bool{}
	result.Functions, result.Variables = chezmoiFunctions(chezmoiDir)
	for i, f := range result.Functions {
		seen[f.Name] = f.Doc != ""
		if f.Doc == "" {
			result.Functions[i].Name = "" // chezmoi overrides it without documenting it
		}
	}
	for _, f := range sprigFunctions(sprigDir) {
		if !seen[f.Name] {
			seen[f.Name] = true
			result.Functions = append(result.Functions, f)
		}
	}
	result.Functions = slices.DeleteFunc(result.Functions, func(f function) bool {
		if f.Name == "" && !seen[strings.Fields(f.Signature)[0]] {
			log.Fatalf("no documentation for %s", f.Signature)
		}
		return f.Name == ""
	})
	sort.Slice(result.Functions, func(i, j int) bool { return result.Functions[i].Name < result.Functions[j].Name })

	file, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	enc := json.NewEncoder(file)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(result); err != nil {
		log.Fatal(err)
	}
	if err := file.Close(); err != nil {
		log.Fatal(err)
	}
	log.Printf("%d functions, %d variables", len(result.Functions), len(result.Variables))
}
