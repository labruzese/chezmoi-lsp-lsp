package proxy

import (
	"math/rand"
	"strings"
	"testing"
)

func applyHunks(a string, hunks []hunk) string {
	var b strings.Builder
	pos := 0
	for _, h := range hunks {
		b.WriteString(a[pos:h.start])
		b.WriteString(h.text)
		pos = h.end
	}
	return b.String() + a[pos:]
}

func TestDiff(t *testing.T) {
	if h := diff("if x;then\n   a\nfi\n", "if x; then\n\ta\nfi\n"); len(h) != 2 {
		t.Errorf("want 2 small hunks, got %+v", h)
	}
	r := rand.New(rand.NewSource(1))
	text := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString([]string{"a", "bb", " ", "\n", "é", "(", "x\n"}[r.Intn(7)])
		}
		return b.String()
	}
	for i := 0; i < 5000; i++ {
		a, b := text(r.Intn(40)), text(r.Intn(40))
		if got := applyHunks(a, diff(a, b)); got != b {
			t.Fatalf("diff(%q, %q) gives %q", a, b, got)
		}
	}
	a, b := text(6000), text(6000)
	if applyHunks(a, diff(a, b)) != b {
		t.Error("large diff is wrong")
	}
}
