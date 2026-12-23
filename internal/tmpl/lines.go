package tmpl

import (
	"sort"
	"unicode/utf8"
)

// Position is an LSP position: zero-based line and UTF-16 code unit offset.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Before reports whether p comes strictly before q.
func (p Position) Before(q Position) bool {
	return p.Line < q.Line || p.Line == q.Line && p.Character < q.Character
}

// Range is a half-open LSP range.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Span is a half-open byte range.
type Span struct{ Start, End int }

// Lines converts between byte offsets and LSP positions for one text.
type Lines struct {
	text   string
	starts []int
}

// NewLines indexes text. "\n", "\r\n" and a lone "\r" all end a line, as the
// LSP specification requires.
func NewLines(text string) *Lines {
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\n':
			starts = append(starts, i+1)
		case '\r':
			if i+1 >= len(text) || text[i+1] != '\n' {
				starts = append(starts, i+1)
			}
		}
	}
	return &Lines{text: text, starts: starts}
}

// Count returns the number of lines.
func (l *Lines) Count() int { return len(l.starts) }

// LineOf returns the line containing the byte offset off.
func (l *Lines) LineOf(off int) int {
	return sort.Search(len(l.starts), func(i int) bool { return l.starts[i] > off }) - 1
}

// LineSpan returns the byte range of line n without its line terminator.
func (l *Lines) LineSpan(n int) Span {
	if n < 0 {
		return Span{0, 0}
	}
	if n >= len(l.starts) {
		return Span{len(l.text), len(l.text)}
	}
	end := len(l.text)
	if n+1 < len(l.starts) {
		end = l.starts[n+1]
		for end > l.starts[n] && (l.text[end-1] == '\n' || l.text[end-1] == '\r') {
			end--
		}
	}
	return Span{l.starts[n], end}
}

// Offset converts a position to a byte offset, clamping it to the text.
func (l *Lines) Offset(p Position) int {
	if p.Line >= len(l.starts) {
		return len(l.text)
	}
	s := l.LineSpan(p.Line)
	units := 0
	for i, r := range l.text[s.Start:s.End] {
		if units >= p.Character {
			return s.Start + i
		}
		units += width16(r)
	}
	return s.End
}

// Position converts a byte offset to a position.
func (l *Lines) Position(off int) Position {
	off = max(0, min(off, len(l.text)))
	line := l.LineOf(off)
	return Position{line, Len16(l.text[l.starts[line]:off])}
}

// Range converts a byte span to a range.
func (l *Lines) Range(s Span) Range { return Range{l.Position(s.Start), l.Position(s.End)} }

// Span converts a range to a byte span.
func (l *Lines) Span(r Range) Span {
	s := Span{l.Offset(r.Start), l.Offset(r.End)}
	if s.End < s.Start {
		s.End = s.Start
	}
	return s
}

// Len16 returns the length of s in UTF-16 code units.
func Len16(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if s[i] < utf8.RuneSelf {
			i++
			n++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		n += width16(r)
	}
	return n
}

func width16(r rune) int {
	if r > 0xFFFF {
		return 2
	}
	return 1
}
