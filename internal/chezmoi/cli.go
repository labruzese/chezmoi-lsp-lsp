package chezmoi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Env is what is known about the source tree a template belongs to.
type Env struct {
	Root Root
	// Data is the template data, or nil if it is unknown.
	Data map[string]any
}

// CLI runs the chezmoi binary. Only Preview ever executes a template.
type CLI struct {
	// Path is the binary to run; empty disables the CLI.
	Path string
	// Logf reports problems. It never receives template data.
	Logf func(format string, args ...any)

	mu     sync.Mutex
	source *string // result of "chezmoi source-path"
	cache  map[string]cached
}

type cached struct {
	data map[string]any
	at   time.Time
}

const (
	queryTimeout   = 10 * time.Second
	previewTimeout = 30 * time.Second
	dataTTL        = time.Minute
)

// run executes chezmoi without a terminal, so that nothing it starts can
// prompt over the editor's screen.
func (c *CLI) run(ctx context.Context, stdin string, args ...string) (stdout, stderr string, err error) {
	cmd := exec.CommandContext(ctx, c.Path, append([]string{"--no-tty", "--no-pager", "--color=false"}, args...)...)
	var out, errOut bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errOut
	cmd.WaitDelay = time.Second
	detach(cmd)
	err = cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return out.String(), errOut.String(), err
}

// Env returns the environment of the file at path. It may take seconds. fresh
// ignores cached data.
func (c *CLI) Env(path string, fresh bool) Env {
	root := FindRoot(path)
	if c.Path == "" {
		return Env{Root: root}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()

	if c.source == nil {
		out, _, err := c.run(ctx, "", "source-path")
		dir := strings.TrimSpace(out)
		if err != nil {
			c.Logf("chezmoi source-path: %v", err)
			dir = ""
		}
		c.source = &dir
	}
	args := []string{"data", "--format=json"}
	key := ""
	switch {
	case *c.source != "" && Within(*c.source, path):
		root = Root{Dir: *c.source, Special: true}
	case root.Special:
		key = root.Source
		args = append([]string{"--source", root.Source}, args...)
	}
	if e, ok := c.cache[key]; ok && !fresh && time.Since(e.at) < dataTTL {
		return Env{root, e.data}
	}
	out, _, err := c.run(ctx, "", args...)
	var data map[string]any
	if err == nil {
		dec := json.NewDecoder(strings.NewReader(out))
		dec.UseNumber()
		if err = dec.Decode(&data); err != nil {
			// The decoder's message can quote the input, which is private.
			err = errors.New("invalid output")
			data = nil
		}
	}
	if err != nil {
		// stderr may mention values, so only the exit status is logged.
		c.Logf("chezmoi data: %v", err)
	}
	if c.cache == nil {
		c.cache = map[string]cached{}
	}
	c.cache[key] = cached{data, time.Now()}
	return Env{root, data}
}

// Preview renders text with "chezmoi execute-template". This runs whatever
// the template asks for, including password managers and commands.
//
// overrides maps keys, joined with dots, to values that replace those of this
// machine.
func (c *CLI) Preview(ctx context.Context, env Env, config bool, overrides map[string]any, text string) (string, error) {
	if c.Path == "" {
		return "", errors.New("chezmoi is not available")
	}
	ctx, cancel := context.WithTimeout(ctx, previewTimeout)
	defer cancel()
	var args []string
	if len(overrides) > 0 {
		data, err := json.Marshal(Nest(overrides))
		if err != nil {
			return "", err
		}
		args = append(args, "--override-data="+string(data))
	}
	if env.Root.Special && env.Root.Source != "" {
		args = append(args, "--source", env.Root.Source)
	}
	args = append(args, "execute-template")
	if config {
		args = append(args, "--init")
	}
	out, stderr, err := c.run(ctx, text, args...)
	if errors.Is(err, context.DeadlineExceeded) {
		return "", fmt.Errorf("timed out after %v", previewTimeout)
	}
	if err != nil {
		if msg := strings.TrimSpace(stderr); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return out, nil
}

// Nest turns keys joined with dots into nested maps.
func Nest(flat map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range flat {
		m := out
		parts := strings.Split(key, ".")
		for _, part := range parts[:len(parts)-1] {
			next, ok := m[part].(map[string]any)
			if !ok {
				next = map[string]any{}
				m[part] = next
			}
			m = next
		}
		m[parts[len(parts)-1]] = value
	}
	return out
}

// Target returns the path of the file that chezmoi writes for a source file.
func (c *CLI) Target(ctx context.Context, env Env, path string) (string, error) {
	if c.Path == "" {
		return "", errors.New("chezmoi is not available")
	}
	rel, err := filepath.Rel(env.Root.Dir, path)
	if env.Root.Dir == "" || err != nil || strings.HasPrefix(rel, ".") {
		return "", errors.New("chezmoi does not deploy this file")
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	var args []string
	if env.Root.Special && env.Root.Source != "" {
		args = append(args, "--source", env.Root.Source)
	}
	out, stderr, err := c.run(ctx, "", append(args, "target-path", path)...)
	if err != nil {
		if msg := strings.TrimSpace(stderr); msg != "" {
			return "", errors.New(msg)
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}
