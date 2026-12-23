package tmpl

import (
	"strconv"
	"strings"
)

// TokenKind classifies a token inside an action.
type TokenKind uint8

// The kinds of token.
const (
	TokIdent    TokenKind = iota // include, if, true
	TokField                     // .name, including the dot
	TokDot                       // a lone .
	TokVariable                  // $ or $name
	TokString                    // "…" or `…`
	TokNumber                    // also character constants
	TokLParen
	TokRParen
	TokPipe
	TokOther // := = , and anything invalid
)

// Token is one token inside an action.
type Token struct {
	Span
	Kind TokenKind
	Text string
	// Joined is set if no space separates the token from the previous one.
	Joined bool
	// Unterminated is set for a string without its closing quote.
	Unterminated bool
}

// Value returns the contents of a string token.
func (t Token) Value() string {
	if v, err := strconv.Unquote(t.Text); err == nil {
		return v
	}
	if t.Text == "" {
		return ""
	}
	s := t.Text[1:]
	if !t.Unterminated && s != "" {
		s = s[:len(s)-1]
	}
	return s
}

// Tokens splits the inside of an action. Comments have no tokens.
func (d *Doc) Tokens(a *Action) []Token {
	if a.Kind == Comment {
		return nil
	}
	var out []Token
	text := d.Clean[:a.Inner.End]
	last := -1
	for pos := a.Inner.Start; pos < len(text); {
		c := text[pos]
		if isSpace(c) {
			pos++
			continue
		}
		start, kind, unterminated := pos, TokOther, false
		word := func(i int) int {
			for i < len(text) && isWord(text[i]) {
				i++
			}
			return i
		}
		switch {
		case c == '.':
			if end := word(pos + 1); end > pos+1 {
				if text[pos+1] >= '0' && text[pos+1] <= '9' {
					kind = TokNumber
				} else {
					kind = TokField
				}
				pos = end
			} else {
				kind = TokDot
				pos++
			}
		case c == '$':
			kind = TokVariable
			pos = word(pos + 1)
		case c == '"' || c == '\'':
			kind = TokString
			if c == '\'' {
				kind = TokNumber
			}
			n, ok := quoted(text[pos:])
			unterminated = !ok
			pos += n
		case c == '`':
			kind = TokString
			if i := strings.IndexByte(text[pos+1:], '`'); i >= 0 {
				pos += i + 2
			} else {
				unterminated = true
				pos = len(text)
			}
		case c == '(':
			kind = TokLParen
			pos++
		case c == ')':
			kind = TokRParen
			pos++
		case c == '|':
			kind = TokPipe
			pos++
		case c >= '0' && c <= '9' || (c == '-' || c == '+') && pos+1 < len(text) && text[pos+1] >= '0' && text[pos+1] <= '9':
			kind = TokNumber
			for pos++; pos < len(text) && (isWord(text[pos]) || text[pos] == '.'); {
				pos++
			}
		case isWord(c):
			kind = TokIdent
			pos = word(pos)
		case c == ':' && pos+1 < len(text) && text[pos+1] == '=':
			pos += 2
		default:
			pos++
		}
		out = append(out, Token{Span{start, pos}, kind, text[start:pos], start == last, unterminated})
		last = pos
	}
	return out
}

// Path is a chain of field accesses such as .chezmoi.os or $x.name.
type Path struct {
	// Base is TokDot for paths relative to the dot, TokVariable for $… and
	// TokRParen for a parenthesised expression.
	Base TokenKind
	// Var is the variable name including the $.
	Var string
	// Fields are the TokField tokens.
	Fields []Token
	Span   Span
}

// Paths finds all field chains in tokens.
func Paths(tokens []Token) []Path {
	var out []Path
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		var p Path
		switch t.Kind {
		case TokDot:
			p = Path{Base: TokDot, Span: t.Span}
		case TokField:
			p = Path{Base: TokDot, Span: t.Span, Fields: []Token{t}}
		case TokVariable:
			p = Path{Base: TokVariable, Var: t.Text, Span: t.Span}
		case TokRParen:
			p = Path{Base: TokRParen, Span: t.Span}
		default:
			continue
		}
		for i+1 < len(tokens) && tokens[i+1].Joined && tokens[i+1].Kind == TokField {
			i++
			p.Fields = append(p.Fields, tokens[i])
			p.Span.End = tokens[i].End
		}
		out = append(out, p)
	}
	return out
}
