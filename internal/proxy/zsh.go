package proxy

import (
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/tmpl"
)

// ShellCheck does not know zsh, so zsh itself looks for syntax errors.

const (
	zshDelay   = 300 * time.Millisecond
	zshTimeout = 5 * time.Second
)

var zshErrorRe = regexp.MustCompile(`(?m)^/dev/stdin:(\d+): (.+)$`)

// checkZsh starts a syntax check of every variant of a zsh template once the
// document has not changed for a moment.
func (s *Server) checkZsh(d *document) {
	if s.opts.Zsh == "" || d.language != "zsh" {
		return
	}
	if d.cancelZsh != nil {
		d.cancelZsh()
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancelZsh = cancel
	snap := d.snapshot
	views := []*tmpl.View{snap.view}
	if snap.doc.NeedsVariants() {
		if s.opts.MaxVariants < 2 {
			return // the view shows branches that exclude each other
		}
		views = nil
		for _, selection := range snap.doc.Variants(s.opts.MaxVariants) {
			views = append(views, snap.doc.Render(selection, snap.profile.Fill))
		}
	}
	post := s.postEvent
	go func() {
		defer cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(zshDelay):
		}
		found := []any{}
		seen := map[string]bool{}
		for _, view := range views {
			line, message, bad := runZsh(ctx, s.opts.Zsh, view)
			if ctx.Err() != nil {
				return
			}
			if key := strconv.Itoa(line) + message; bad && !seen[key] {
				seen[key] = true
				found = append(found, object{
					"range": lineRange(view, line), "severity": 1, "source": "zsh", "message": message,
				})
			}
		}
		post(func() {
			if s.docs[uriKey(d.uri)] == d && d.snapshot == snap {
				d.zshDiagnostics = found
				s.publish(d)
			}
		})
	}()
}

// runZsh has zsh parse the text. With -n it executes nothing, not even its
// startup files. It reports the first error only.
func runZsh(ctx context.Context, zsh string, view *tmpl.View) (line int, message string, bad bool) {
	ctx, cancel := context.WithTimeout(ctx, zshTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, zsh, "-f", "-n", "/dev/stdin")
	cmd.Stdin = strings.NewReader(view.Text)
	cmd.WaitDelay = time.Second
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if cmd.Run() == nil || ctx.Err() != nil {
		return 0, "", false
	}
	m := zshErrorRe.FindStringSubmatch(stderr.String())
	if m == nil {
		return 0, "", false
	}
	line, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, "", false
	}
	line--
	// Something unfinished is reported after the end of the file.
	last := view.Lines.LineOf(len(view.Text))
	line = max(0, min(line, last))
	blank := func(i int) bool {
		s := view.Lines.LineSpan(i)
		return strings.TrimSpace(view.Text[s.Start:s.End]) == ""
	}
	atEnd := true
	for i := line; i <= last && atEnd; i++ {
		atEnd = blank(i)
	}
	for line > 0 && blank(line) {
		line--
	}
	message = m[2]
	if atEnd && message == "parse error near `\\n'" {
		message = "parse error: unexpected end of file"
	}
	return line, message, true
}

// lineRange covers the text of a line without its indentation.
func lineRange(view *tmpl.View, line int) object {
	s := view.Lines.LineSpan(line)
	text := view.Text[s.Start:s.End]
	s.Start += len(text) - len(strings.TrimLeft(text, " \t"))
	s.End -= len(text) - len(strings.TrimRight(text, " \t\r"))
	if s.End < s.Start {
		s.End = s.Start
	}
	return toRange(view.Lines.Range(s))
}
