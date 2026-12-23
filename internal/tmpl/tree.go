package tmpl

import "strings"

// Arm is one alternative of a Chain.
type Arm struct {
	// Head is the index of the action that starts the arm.
	Head int
	// Cond is the whitespace-normalised condition, empty for {{ else }}.
	Cond string
	Body Span
}

// Chain is a block with all its alternatives, from the opening action to
// {{ end }}.
type Chain struct {
	Kind Kind
	Arms []Arm
	// End is the index of the {{ end }} action, or -1 if it is missing.
	End int
	// Parent and ParentArm locate the enclosing arm; Parent is -1 at top level.
	Parent, ParentArm int
}

// Span returns the byte range from the opening action to the end action.
func (d *Doc) chainSpan(c *Chain) Span {
	s := Span{d.Actions[c.Arms[0].Head].Start, c.Arms[len(c.Arms)-1].Body.End}
	if c.End >= 0 {
		s.End = d.Actions[c.End].End
	}
	return s
}

func (d *Doc) buildChains() {
	var stack []int
	hasElse := map[int]bool{}
	problem := func(a Action, msg string) { d.Problems = append(d.Problems, Problem{a.Span, msg}) }
	for i, a := range d.Actions {
		switch {
		case a.Kind.Opens():
			parent, arm := -1, 0
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
				arm = len(d.Chains[parent].Arms) - 1
			}
			d.Chains = append(d.Chains, Chain{
				Kind: a.Kind, End: -1, Parent: parent, ParentArm: arm,
				Arms: []Arm{{Head: i, Cond: d.cond(a), Body: Span{a.End, len(d.Text)}}},
			})
			stack = append(stack, len(d.Chains)-1)
		case a.Kind == Else || a.Kind == ElseIf || a.Kind == End:
			word := "{{ else }}"
			if a.Kind == End {
				word = "{{ end }}"
			}
			if len(stack) == 0 {
				problem(a, "unexpected "+word+": no open block")
				continue
			}
			top := stack[len(stack)-1]
			c := &d.Chains[top]
			c.Arms[len(c.Arms)-1].Body.End = a.Start
			if a.Kind == End {
				c.End = i
				stack = stack[:len(stack)-1]
				continue
			}
			if c.Kind == Define || c.Kind == Block {
				problem(a, "unexpected {{ else }} in "+keyword(c.Kind))
			} else if hasElse[top] {
				problem(a, "unexpected {{ else }}: the block already has one")
			}
			if a.Kind == Else {
				hasElse[top] = true
			}
			c.Arms = append(c.Arms, Arm{Head: i, Cond: d.cond(a), Body: Span{a.End, len(d.Text)}})
		}
	}
	for _, i := range stack {
		c := d.Chains[i]
		problem(d.Actions[c.Arms[0].Head], "unclosed "+keyword(c.Kind)+": missing {{ end }}")
	}
}

func keyword(k Kind) string {
	switch k {
	case If:
		return "if"
	case With:
		return "with"
	case Loop:
		return "range"
	case Define:
		return "define"
	case Block:
		return "block"
	}
	return "block"
}

// cond returns the normalised condition of an if-like action. Only "if"
// conditions are comparable between blocks; others keep their keyword.
func (d *Doc) cond(a Action) string {
	if a.Kind == Else {
		return ""
	}
	fields := strings.Fields(d.Clean[a.Inner.Start:a.Inner.End])
	if len(fields) > 0 && fields[0] == "else" {
		fields = fields[1:]
	}
	if len(fields) > 0 && fields[0] == "if" {
		fields = fields[1:]
	}
	return strings.Join(fields, " ")
}
