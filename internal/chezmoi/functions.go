package chezmoi

import (
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

//go:embed functions.json
var functionsJSON []byte

// Function documents a template function.
type Function struct {
	Name      string   `json:"name"`
	Signature string   `json:"signature"`
	Params    []string `json:"params"`
	Doc       string   `json:"doc"`
	URL       string   `json:"url"`
	Origin    string   `json:"origin"`
	// Init marks functions that only exist in the config file template.
	Init bool `json:"init"`
}

// Variable documents a member of .chezmoi.
type Variable struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Doc  string `json:"doc"`
}

var builtins = []Function{
	{Name: "and", Signature: "and arg...", Params: []string{"arg..."}, Doc: "Returns the first empty argument or the last argument. Evaluation stops at the first empty argument."},
	{Name: "or", Signature: "or arg...", Params: []string{"arg..."}, Doc: "Returns the first non-empty argument or the last argument. Evaluation stops at the first non-empty argument."},
	{Name: "not", Signature: "not arg", Params: []string{"arg"}, Doc: "Returns the boolean negation of its argument."},
	{Name: "call", Signature: "call func [arg...]", Params: []string{"func", "[arg...]"}, Doc: "Calls a function value with the remaining arguments."},
	{Name: "html", Signature: "html arg...", Params: []string{"arg..."}, Doc: "Returns the escaped HTML equivalent of its arguments' text."},
	{Name: "js", Signature: "js arg...", Params: []string{"arg..."}, Doc: "Returns the escaped JavaScript equivalent of its arguments' text."},
	{Name: "urlquery", Signature: "urlquery arg...", Params: []string{"arg..."}, Doc: "Returns its arguments' text escaped for use in a URL query."},
	{Name: "index", Signature: "index collection key...", Params: []string{"collection", "key..."}, Doc: "Indexes a map, slice or array by the following arguments: `index x 1 2` is `x[1][2]`. This is the way to reach keys that are not valid identifiers."},
	{Name: "slice", Signature: "slice value [from] [to]", Params: []string{"value", "[from]", "[to]"}, Doc: "Slices a string, slice or array: `slice x 1 2` is `x[1:2]`."},
	{Name: "len", Signature: "len value", Params: []string{"value"}, Doc: "Returns the length of its argument."},
	{Name: "print", Signature: "print arg...", Params: []string{"arg..."}, Doc: "Formats like Go's `fmt.Sprint`."},
	{Name: "printf", Signature: "printf format arg...", Params: []string{"format", "arg..."}, Doc: "Formats like Go's `fmt.Sprintf`."},
	{Name: "println", Signature: "println arg...", Params: []string{"arg..."}, Doc: "Formats like Go's `fmt.Sprintln`."},
	{Name: "eq", Signature: "eq arg1 arg2...", Params: []string{"arg1", "arg2..."}, Doc: "Reports whether `arg1` equals any of the other arguments."},
	{Name: "ne", Signature: "ne arg1 arg2", Params: []string{"arg1", "arg2"}, Doc: "Reports whether `arg1 != arg2`."},
	{Name: "lt", Signature: "lt arg1 arg2", Params: []string{"arg1", "arg2"}, Doc: "Reports whether `arg1 < arg2`."},
	{Name: "le", Signature: "le arg1 arg2", Params: []string{"arg1", "arg2"}, Doc: "Reports whether `arg1 <= arg2`."},
	{Name: "gt", Signature: "gt arg1 arg2", Params: []string{"arg1", "arg2"}, Doc: "Reports whether `arg1 > arg2`."},
	{Name: "ge", Signature: "ge arg1 arg2", Params: []string{"arg1", "arg2"}, Doc: "Reports whether `arg1 >= arg2`."},
}

var tables = sync.OnceValue(func() (t struct {
	chezmoi, builtin map[string]*Function
	variables        []Variable
}) {
	var data struct {
		Functions []Function
		Variables []Variable
	}
	if err := json.Unmarshal(functionsJSON, &data); err != nil {
		panic(err) // the file is embedded, so this is a build defect
	}
	t.chezmoi, t.builtin = map[string]*Function{}, map[string]*Function{}
	for i := range builtins {
		f := &builtins[i]
		f.Origin, f.URL = "text/template", "https://pkg.go.dev/text/template#hdr-Functions"
		t.chezmoi[f.Name], t.builtin[f.Name] = f, f
	}
	for i := range data.Functions {
		t.chezmoi[data.Functions[i].Name] = &data.Functions[i]
	}
	t.variables = data.Variables
	return t
})

// Functions returns the functions of a dialect by name.
func Functions(d Dialect) map[string]*Function {
	if d == GoTmpl {
		return tables().builtin
	}
	return tables().chezmoi
}

// FindVariable returns the documentation of a path such as chezmoi.os.
func FindVariable(path []string) *Variable {
	name := "." + strings.Join(path, ".")
	for i, v := range tables().variables {
		if v.Name == name {
			return &tables().variables[i]
		}
	}
	return nil
}

// Variables returns the documented variables.
func Variables() []Variable { return tables().variables }
