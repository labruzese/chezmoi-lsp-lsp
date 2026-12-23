package proxy

import "strings"

// hunk replaces old[start:end] with text.
type hunk struct {
	start, end int
	text       string
}

// diff returns small hunks that turn a into b. Lines are paired up regardless
// of their whitespace, because that is what formatters change, and then
// compared word by word.
func diff(a, b string) []hunk {
	la, lb := splitLines(a), splitLines(b)
	keepA, keepB := match(stripped(la), stripped(lb))
	var out []hunk
	pos := 0
	words := func(old, text string) {
		if old != text {
			wa, wb := splitWords(old), splitWords(text)
			keepA, keepB := match(wa, wb)
			out = append(out, hunks(pos, wa, wb, keepA, keepB)...)
		}
		pos += len(old)
	}
	for i, j := 0, 0; i < len(la) || j < len(lb); {
		if i < len(la) && keepA[i] && j < len(lb) && keepB[j] {
			words(la[i], lb[j])
			i++
			j++
			continue
		}
		var old, text strings.Builder
		for ; i < len(la) && !keepA[i]; i++ {
			old.WriteString(la[i])
		}
		for ; j < len(lb) && !keepB[j]; j++ {
			text.WriteString(lb[j])
		}
		words(old.String(), text.String())
	}
	return out
}

func stripped(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.Join(strings.Fields(l), "")
	}
	return out
}

func splitLines(s string) []string {
	return strings.SplitAfter(s, "\n")
}

// splitWords splits into words and single other characters.
func splitWords(s string) []string {
	var out []string
	isWord := func(c byte) bool {
		return c == '_' || c >= 0x80 || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for i := 0; i < len(s); {
		j := i + 1
		if isWord(s[i]) {
			for j < len(s) && isWord(s[j]) {
				j++
			}
		}
		out = append(out, s[i:j])
		i = j
	}
	return out
}

// hunks lists the differences given the tokens that a and b have in common.
func hunks(pos int, a, b []string, keepA, keepB []bool) []hunk {
	var out []hunk
	for i, j := 0, 0; i < len(a) || j < len(b); {
		if i < len(a) && keepA[i] && j < len(b) && keepB[j] {
			pos += len(a[i])
			i++
			j++
			continue
		}
		h := hunk{start: pos}
		for ; i < len(a) && !keepA[i]; i++ {
			pos += len(a[i])
		}
		for ; j < len(b) && !keepB[j]; j++ {
			h.text += b[j]
		}
		h.end = pos
		out = append(out, h)
	}
	return out
}

// maxEdits bounds the work of match; beyond it only the common ends count.
const maxEdits = 1500

// match finds a longest common subsequence with Myers' algorithm. The kept
// tokens of a and b correspond in order.
func match(a, b []string) (keepA, keepB []bool) {
	keepA, keepB = make([]bool, len(a)), make([]bool, len(b))
	lo := 0
	for lo < len(a) && lo < len(b) && a[lo] == b[lo] {
		keepA[lo], keepB[lo] = true, true
		lo++
	}
	n, m := len(a), len(b)
	for n > lo && m > lo && a[n-1] == b[m-1] {
		n--
		m--
		keepA[n], keepB[m] = true, true
	}
	a, b = a[lo:n], b[lo:m]
	n, m = len(a), len(b)
	if n == 0 || m == 0 {
		return keepA, keepB
	}

	limit := min(n+m, maxEdits)
	v := make([]int, 2*limit+3)
	at := func(k int) int { return k + limit + 1 }
	var trace [][]int // v before each step d, for k in [-d-1, d+1]
	found := -1
	for d := 0; d <= limit && found < 0; d++ {
		trace = append(trace, append([]int(nil), v[at(-d)-1:at(d)+2]...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || k != d && v[at(k-1)] < v[at(k+1)] {
				x = v[at(k+1)]
			} else {
				x = v[at(k-1)] + 1
			}
			for x < n && x-k < m && a[x] == b[x-k] {
				x++
			}
			v[at(k)] = x
			if x >= n && x-k >= m {
				found = d
				break
			}
		}
	}

	x, y := n, m
	for d := found; d >= 0; d-- {
		get := func(k int) int { return trace[d][k+d+1] }
		k := x - y
		pk := k - 1
		if k == -d || k != d && get(k-1) < get(k+1) {
			pk = k + 1
		}
		px := get(pk)
		py := px - pk
		if d == 0 {
			px, py = 0, 0
		}
		for x > px && y > py {
			x--
			y--
			keepA[lo+x], keepB[lo+y] = true, true
		}
		x, y = px, py
	}
	return keepA, keepB
}
