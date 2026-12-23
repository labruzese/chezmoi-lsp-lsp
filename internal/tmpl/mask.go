package tmpl

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// Style says what replaces an action that produces output.
type Style uint8

// The filler styles.
const (
	Blank  Style = iota // spaces
	Ident               // an identifier made of FillerChar
	Quoted              // a double-quoted string
)

// FillerChar is repeated to form filler identifiers.
const FillerChar = 'x'

// FillContext describes where an output action sits.
type FillContext struct {
	// Before is the masked text so far, After the raw text that follows.
	Before, After string
	// Alone is set if the line holds nothing but actions and whitespace.
	Alone bool
}

// FillFunc chooses the filler for an output action.
type FillFunc func(FillContext) Style

// Selection maps chain indexes to the arm that is visible, or NoArm. Chains
// that are absent show all their arms.
type Selection map[int]int

// NoArm hides every arm of a chain.
const NoArm = -1

// View is a masked copy of a document. Every line has the same length in
// UTF-16 units as in the original, so positions are interchangeable.
type View struct {
	Text  string
	Lines *Lines
	// Protected lists the masked parts of the original, sorted and disjoint.
	Protected []Span
	// Hidden lists the parts of Protected that are literal text in an arm that
	// is not visible.
	Hidden []Span
}

// MainSelection shows every arm, except that a chain which fits on one line
// shows only its first non-empty arm: "x = 1 2" helps nobody.
func (d *Doc) MainSelection() Selection {
	sel := Selection{}
	for i := range d.Chains {
		c := &d.Chains[i]
		if len(c.Arms) < 2 {
			continue
		}
		s := d.chainSpan(c)
		if d.Lines.LineOf(s.Start) != d.Lines.LineOf(s.End) {
			continue
		}
		sel[i] = 0
		for j, arm := range c.Arms {
			if strings.TrimSpace(d.Text[arm.Body.Start:arm.Body.End]) != "" {
				sel[i] = j
				break
			}
		}
	}
	return sel
}

// Render masks the document.
func (d *Doc) Render(sel Selection, fill FillFunc) *View {
	var hidden []Span
	for i, arm := range sel {
		for j, a := range d.Chains[i].Arms {
			if j != arm && a.Body.Start < a.Body.End {
				hidden = append(hidden, a.Body)
			}
		}
	}
	hidden = merge(hidden)

	var b strings.Builder
	b.Grow(len(d.Text))
	pos, h, dl := 0, 0, 0
	// literal copies text up to end, blanking hidden parts and directives.
	literal := func(end int) {
		for pos < end {
			for h < len(hidden) && hidden[h].End <= pos {
				h++
			}
			for dl < len(d.DirectiveLines) && d.DirectiveLines[dl].End <= pos {
				dl++
			}
			next, blank := end, false
			for _, s := range [][]Span{hidden[h:], d.DirectiveLines[dl:]} {
				if len(s) == 0 {
					continue
				}
				if s[0].Start <= pos {
					blank = true
					next = min(next, s[0].End)
				} else {
					next = min(next, s[0].Start)
				}
			}
			if blank {
				writeFiller(&b, d.Text[pos:next], Blank)
			} else {
				b.WriteString(d.Text[pos:next])
			}
			pos = next
		}
	}
	for _, a := range d.Actions {
		literal(a.Start)
		style := Blank
		if a.Kind == Output && !inside(hidden, a.Start) {
			style = fill(FillContext{Before: b.String(), After: d.Text[a.End:], Alone: d.alone(a)})
		}
		writeFiller(&b, d.Text[a.Start:a.End], style)
		pos = a.End
	}
	literal(len(d.Text))

	protected := append([]Span{}, hidden...)
	protected = append(protected, d.DirectiveLines...)
	for _, a := range d.Actions {
		protected = append(protected, a.Span)
	}
	text := b.String()
	return &View{Text: text, Lines: NewLines(text), Protected: merge(protected), Hidden: hidden}
}

// writeFiller writes the filler for src: the same newlines and the same number
// of UTF-16 units on each line. Only the first line carries the style; the
// others are blank.
func writeFiller(b *strings.Builder, src string, style Style) {
	first := src
	if i := strings.IndexAny(src, "\r\n"); i >= 0 {
		first = src[:i]
	}
	n := Len16(first)
	switch {
	case style == Ident:
		b.WriteString(strings.Repeat(string(FillerChar), n))
	case style == Quoted && n >= 2:
		b.WriteByte('"')
		b.WriteString(strings.Repeat(string(FillerChar), n-2))
		b.WriteByte('"')
	default:
		b.WriteString(strings.Repeat(" ", n))
	}
	for i := len(first); i < len(src); {
		r, size := utf8.DecodeRuneInString(src[i:])
		switch {
		case r == '\n' || r == '\r':
			b.WriteByte(src[i])
		case width16(r) == 2:
			b.WriteString("  ")
		default:
			b.WriteByte(' ')
		}
		i += size
	}
}

// alone reports whether the lines touched by a contain only actions and
// whitespace.
func (d *Doc) alone(a Action) bool {
	start := d.Lines.LineSpan(d.Lines.LineOf(a.Start)).Start
	end := d.Lines.LineSpan(d.Lines.LineOf(a.End)).End
	i := sort.Search(len(d.Actions), func(i int) bool { return d.Actions[i].End > start })
	pos := start
	for ; i < len(d.Actions) && d.Actions[i].Start < end; i++ {
		if pos < d.Actions[i].Start && strings.TrimSpace(d.Text[pos:d.Actions[i].Start]) != "" {
			return false
		}
		pos = max(pos, d.Actions[i].End)
	}
	return pos >= end || strings.TrimSpace(d.Text[pos:end]) == ""
}

func merge(spans []Span) []Span {
	sort.Slice(spans, func(i, j int) bool { return spans[i].Start < spans[j].Start })
	var out []Span
	for _, s := range spans {
		if n := len(out); n > 0 && s.Start <= out[n-1].End {
			// Touching spans stay separate so that an insertion between two
			// adjacent actions remains possible.
			if s.Start < out[n-1].End {
				out[n-1].End = max(out[n-1].End, s.End)
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

func inside(spans []Span, off int) bool {
	i := sort.Search(len(spans), func(i int) bool { return spans[i].End > off })
	return i < len(spans) && spans[i].Start <= off
}

// Touches reports whether replacing s could change a protected part. An
// insertion or replacement that merely borders one is fine.
func (v *View) Touches(s Span) bool {
	for _, p := range v.Protected {
		if s.Start < p.End && p.Start < s.End {
			return true
		}
		// Insertion strictly inside.
		if s.Start == s.End && p.Start < s.Start && s.Start < p.End {
			return true
		}
	}
	return false
}

// Within reports whether s lies entirely in protected parts.
func (v *View) Within(s Span) bool {
	for _, p := range v.Protected {
		if p.Start <= s.Start && s.End <= p.End {
			return s.Start != s.End || p.Start < s.Start && s.Start < p.End
		}
	}
	return false
}
