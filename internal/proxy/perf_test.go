package proxy

import (
	"strings"
	"testing"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/features"
)

// TestLargeFile guards against quadratic behaviour: everything done per
// keystroke has to stay well below what a user notices.
func TestLargeFile(t *testing.T) {
	block := "export A={{ .chezmoi.os }}\n{{ if eq .chezmoi.os \"linux\" }}\n  alias x=y\n{{ else }}\n  alias x=z\n{{ end }}\n" + strings.Repeat("  echo hello  world\n", 14)
	text := strings.Repeat(block, 250) // 5000 lines, 1000 actions
	timed := func(what string, f func()) {
		start := time.Now()
		f()
		d := time.Since(start)
		t.Logf("%s: %v", what, d)
		if d > 2*time.Second {
			t.Errorf("%s took %v", what, d)
		}
	}
	var s *snapshot
	timed("scan and mask", func() { s = newSnapshot(snapshot{profile: langGeneric()}, 1, text) })
	timed("diagnose", func() {
		c := features.Context{Doc: s.doc, Dialect: chezmoi.Chezmoi, Env: chezmoi.Env{Data: map[string]any{"a": "b"}}}
		c.Diagnose()
	})
	timed("variants", func() {
		for _, sel := range s.doc.Variants(4) {
			s.doc.Render(sel, s.profile.Fill)
		}
	})
	timed("format", func() {
		out := strings.ReplaceAll(strings.ReplaceAll(s.view.Text, "  echo", "\techo"), "hello  world", "hello world")
		if _, ok := s.filterEdits([]any{object{"range": toRange(s.view.Lines.Range(spanOf(s.view.Text))), "newText": out}}); !ok {
			t.Error("refused")
		}
	})
}
