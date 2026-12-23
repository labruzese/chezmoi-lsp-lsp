package tmpl

// Ref is what the dot or a variable stands for: a path from the root data, if
// that is known.
type Ref struct {
	Known bool
	Path  []string
}

// Var is a declared variable.
type Var struct {
	Name string
	Decl Span
	Ref  Ref
}

// Scope is the environment in which an action is evaluated.
type Scope struct {
	Dot, Root Ref
	Vars      []Var
	// InLoop is set inside {{ range }}.
	InLoop bool
}

// Var finds the innermost declaration of a variable.
func (s *Scope) Var(name string) *Var {
	for i := len(s.Vars) - 1; i >= 0; i-- {
		if s.Vars[i].Name == name {
			return &s.Vars[i]
		}
	}
	return nil
}

// Resolve returns what p refers to before its fields are applied.
func (s *Scope) Resolve(p Path) Ref {
	switch {
	case p.Base == TokDot:
		return s.Dot
	case p.Base == TokVariable && p.Var == "$":
		return s.Root
	case p.Base == TokVariable:
		if v := s.Var(p.Var); v != nil {
			return v.Ref
		}
	}
	return Ref{}
}

// ScopeAt returns the environment of the action with the given index, or the
// one at the end of the file. shared marks a file whose root data is unknown
// because other templates decide what to pass to it.
func (d *Doc) ScopeAt(index int, shared bool) Scope {
	root := Ref{Known: !shared}
	cur := Scope{Dot: root, Root: root}
	type frame struct{ outer, head Scope }
	var stack []frame
	for i := 0; i < len(d.Actions) && i < index; i++ {
		a := &d.Actions[i]
		switch a.Kind {
		case Assign:
			d.declare(&cur, a)
		case If, With, Loop, Define, Block:
			outer := cur
			// Variables declared in the head stay visible in every arm.
			cur.Vars = append([]Var{}, cur.Vars...)
			dot := d.declare(&cur, a)
			stack = append(stack, frame{outer, cur})
			enter(&cur, a.Kind, dot)
		case Else, ElseIf:
			if len(stack) == 0 {
				continue
			}
			top := &stack[len(stack)-1]
			cur = top.head
			cur.Vars = append([]Var{}, cur.Vars...)
			if a.Kind == ElseIf {
				dot := d.declare(&cur, a)
				top.head = cur
				if toks := d.Tokens(a); len(toks) > 1 && toks[1].Text == "with" {
					enter(&cur, With, dot)
				}
			}
		case End:
			if len(stack) > 0 {
				cur = stack[len(stack)-1].outer
				stack = stack[:len(stack)-1]
			}
		}
	}
	return cur
}

func enter(s *Scope, k Kind, dot Ref) {
	switch k {
	case With:
		s.Dot = dot
	case Loop:
		s.Dot = Ref{}
		s.InLoop = true
	case Define, Block:
		*s = Scope{}
	}
}

// declare adds the variables an action declares to s and returns what its
// pipeline refers to.
func (d *Doc) declare(s *Scope, a *Action) Ref {
	toks := d.Tokens(a)
	for len(toks) > 0 && toks[0].Kind == TokIdent {
		switch toks[0].Text {
		case "if", "else", "with", "range", "define", "block":
			toks = toks[1:]
			continue
		}
		break
	}
	var names []Token
	rest := toks
	for i, t := range toks {
		if t.Kind == TokVariable {
			names = append(names, t)
			continue
		}
		if t.Kind == TokOther && t.Text == "," {
			continue
		}
		if t.Kind == TokOther && t.Text == ":=" {
			rest = toks[i+1:]
		} else {
			names = nil
		}
		break
	}
	if len(rest) == len(toks) {
		names = nil
	}
	ref := Ref{}
	if p := Paths(rest); len(p) == 1 && len(rest) > 0 && p[0].Span.Start == rest[0].Start && p[0].Span.End == rest[len(rest)-1].End {
		if base := s.Resolve(p[0]); base.Known {
			ref = Ref{Known: true, Path: append([]string{}, base.Path...)}
			for _, f := range p[0].Fields {
				ref.Path = append(ref.Path, f.Text[1:])
			}
		}
	}
	for _, n := range names {
		v := Var{Name: n.Text, Decl: n.Span}
		if a.Kind != Loop {
			v.Ref = ref
		}
		s.Vars = append(s.Vars, v)
	}
	return ref
}

// ActionIndex returns the index of the action returned by ActionAt, or -1.
func (d *Doc) ActionIndex(off int) int {
	a := d.ActionAt(off)
	for i := range d.Actions {
		if a == &d.Actions[i] {
			return i
		}
	}
	return -1
}
