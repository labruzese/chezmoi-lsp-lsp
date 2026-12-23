package tmpl

import (
	"regexp"
	"strings"
)

// NeedsVariants reports whether the arms of the document exclude each other,
// so that showing all of them at once can produce bogus diagnostics.
func (d *Doc) NeedsVariants() bool {
	for i := range d.Chains {
		if d.Chains[i].branches() && (len(d.Chains[i].Arms) > 1 || d.contradicted(i)) {
			return true
		}
	}
	return false
}

func (c *Chain) branches() bool { return c.Kind != Define && c.Kind != Block }

// Variants returns up to limit selections, each a combination of arms that can
// be active together, which between them show as many arms as possible.
func (d *Doc) Variants(limit int) []Selection {
	exclusive := make([]bool, len(d.Chains))
	covered := make([][]bool, len(d.Chains))
	for i := range d.Chains {
		c := &d.Chains[i]
		covered[i] = make([]bool, len(c.Arms))
		exclusive[i] = c.branches() && len(c.Arms) == 1 && d.contradicted(i)
	}
	children := make([][]int, len(d.Chains))
	for i, c := range d.Chains {
		if c.Parent >= 0 {
			children[c.Parent] = append(children[c.Parent], i)
		}
	}
	var pending func(i, arm int) bool
	pending = func(i, arm int) bool {
		if !covered[i][arm] {
			return true
		}
		for _, k := range children[i] {
			if d.Chains[k].ParentArm != arm || len(d.Chains[k].Arms) == 1 && !exclusive[k] {
				continue
			}
			for a := range d.Chains[k].Arms {
				if pending(k, a) {
					return true
				}
			}
		}
		return false
	}

	var out []Selection
	for len(out) < limit {
		sel, known, progress := Selection{}, newFacts(), false
		for i := range d.Chains {
			c := &d.Chains[i]
			if !c.branches() || !d.reachable(i, sel) {
				continue
			}
			candidates, open := known.candidates(c)
			pick := NoArm
			if len(candidates) > 0 {
				pick = candidates[0]
				for _, a := range candidates {
					if pending(i, a) {
						pick = a
						break
					}
				}
				if open && exclusive[i] && !pending(i, pick) {
					pick = NoArm // give the blocks it excludes a turn
				}
			}
			if len(c.Arms) == 1 && !exclusive[i] {
				if pick == NoArm {
					sel[i] = NoArm
				}
				continue
			}
			sel[i] = pick
			known.choose(c, pick)
			if pick != NoArm && !covered[i][pick] {
				covered[i][pick] = true
				progress = true
			}
		}
		if !progress && len(out) > 0 {
			break
		}
		out = append(out, sel)
	}
	return out
}

// reachable reports whether the chain is inside visible arms only.
func (d *Doc) reachable(i int, sel Selection) bool {
	for c := d.Chains[i]; c.Parent >= 0; c = d.Chains[c.Parent] {
		if arm, ok := sel[c.Parent]; ok && arm != c.ParentArm {
			return false
		}
	}
	return true
}

// contradicted reports whether some other block can only be active when the
// single-armed chain i is not.
func (d *Doc) contradicted(i int) bool {
	cond := d.Chains[i].Arms[0].Cond
	if cond == "" {
		return false
	}
	for j := range d.Chains {
		if i == j || !d.Chains[j].branches() {
			continue
		}
		for _, arm := range d.Chains[j].Arms {
			if arm.Cond == "" {
				continue
			}
			f := newFacts()
			f.assert(arm.Cond, true)
			if v, ok := f.eval(cond); ok && !v {
				return true
			}
		}
	}
	return false
}

// facts are conditions known to hold or not to hold in a variant.
type facts struct {
	known  map[string]bool
	equals map[string]string
}

func newFacts() *facts { return &facts{map[string]bool{}, map[string]string{}} }

// candidates lists the arms that can be active. open is set if none of them
// has to be.
func (f *facts) candidates(c *Chain) (arms []int, open bool) {
	for i, arm := range c.Arms {
		if arm.Cond == "" {
			return append(arms, i), false
		}
		v, ok := f.eval(arm.Cond)
		if !ok {
			arms = append(arms, i)
		} else if v {
			return append(arms, i), false
		}
	}
	return arms, true
}

func (f *facts) choose(c *Chain, pick int) {
	for i, arm := range c.Arms {
		if i == pick {
			if arm.Cond != "" {
				f.assert(arm.Cond, true)
			}
			return
		}
		f.assert(arm.Cond, false)
	}
}

func (f *facts) eval(cond string) (value, ok bool) {
	c := canonical(cond)
	if v, ok := f.known[c.key]; ok {
		return v != c.negated, true
	}
	if lit, ok := f.equals[c.subject]; ok && c.subject != "" && lit != c.literal {
		return c.negated, true
	}
	return false, false
}

func (f *facts) assert(cond string, value bool) {
	if cond == "" {
		return
	}
	c := canonical(cond)
	value = value != c.negated
	f.known[c.key] = value
	if value && c.subject != "" {
		f.equals[c.subject] = c.literal
	}
}

type condition struct {
	key, subject, literal string
	negated               bool
}

var (
	compareRe        = regexp.MustCompile(`^(eq|ne) (\S+) ("[^"\\]*")$`)
	compareReverseRe = regexp.MustCompile(`^(eq|ne) ("[^"\\]*") (\S+)$`)
)

// canonical recognises "not X", "eq X lit" and "ne X lit", which cover most
// conditions in dotfiles. Anything else is compared as text.
func canonical(cond string) condition {
	cond = strings.TrimSpace(cond)
	if rest, ok := strings.CutPrefix(cond, "not "); ok {
		if inner, ok := unparen(rest); ok {
			rest = inner
		} else if strings.Contains(rest, " ") {
			return condition{key: cond}
		}
		c := canonical(rest)
		c.negated = !c.negated
		return c
	}
	if inner, ok := unparen(cond); ok {
		return canonical(inner)
	}
	var op, subject, literal string
	if m := compareRe.FindStringSubmatch(cond); m != nil {
		op, subject, literal = m[1], m[2], m[3]
	} else if m := compareReverseRe.FindStringSubmatch(cond); m != nil {
		op, subject, literal = m[1], m[3], m[2]
	} else {
		return condition{key: cond}
	}
	return condition{key: "eq " + subject + " " + literal, subject: subject, literal: literal, negated: op == "ne"}
}

// unparen strips one pair of parentheses that encloses all of s.
func unparen(s string) (string, bool) {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return "", false
	}
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '`', '\'':
			return "", false
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i < len(s)-1 {
				return "", false
			}
		}
	}
	return strings.TrimSpace(s[1 : len(s)-1]), true
}

// Visible reports whether the literal text at off is shown in the view.
func (v *View) Visible(off int) bool { return !inside(v.Hidden, off) }
