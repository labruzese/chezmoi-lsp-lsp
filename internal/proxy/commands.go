package proxy

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/jsonrpc"
)

// commands lists the commands this program handles itself.
func (s *Server) commands() []any {
	if s.opts.Dialect != chezmoi.Chezmoi {
		return nil
	}
	out := []any{ChoicesCommand, InactiveCommand}
	if s.opts.Chezmoi != "" {
		out = append(out, PreviewCommand, TargetCommand)
	}
	return out
}

// command runs one of this program's own commands. It returns false if the
// command belongs to the wrapped server.
func (s *Server) command(id json.RawMessage, name string, args []any, post func(func())) bool {
	switch name {
	case PreviewCommand, TargetCommand, ChoicesCommand, InactiveCommand:
	default:
		return false
	}
	var d *document
	if len(args) > 0 {
		d = s.docs[uriKey(asString(args[0]))]
	}
	if d == nil {
		s.fail(id, jsonrpc.RequestFailed, "not an open template")
		return true
	}
	overrides := object{}
	if len(args) > 1 {
		overrides = asObject(args[1])
		for key := range overrides {
			if key == "" || key == "chezmoi" || strings.HasPrefix(key, "chezmoi.") {
				s.fail(id, jsonrpc.RequestFailed, "chezmoi's own data cannot be overridden")
				return true
			}
		}
	}

	var answer func()
	switch name {
	case ChoicesCommand:
		answer = func() { s.respond(id, s.context(d).Choices()) }
	case InactiveCommand:
		var data map[string]any
		if len(overrides) > 0 {
			data = chezmoi.Nest(overrides) // nothing else is known of other machines
		}
		answer = func() { s.respond(id, object{"version": d.version, "ranges": s.context(d).Inactive(data)}) }
	}
	if answer != nil {
		if d.loading > 0 {
			d.waiting = append(d.waiting, answer)
		} else {
			answer()
		}
		return true
	}

	if s.opts.Chezmoi == "" {
		s.fail(id, jsonrpc.RequestFailed, "this needs the chezmoi command")
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.previews[string(id)] = cancel
	env, config, path, text := d.env, d.file.Config, d.path, d.doc.Text
	go func() {
		var result object
		var err error
		if name == PreviewCommand {
			var out string
			out, err = s.cli.Preview(ctx, env, config, overrides, text)
			result = object{"text": out}
		} else {
			var out string
			out, err = s.cli.Target(ctx, env, path)
			result = object{"path": out}
		}
		cancel()
		post(func() {
			delete(s.previews, string(id))
			if err != nil {
				s.fail(id, jsonrpc.RequestFailed, err.Error())
				return
			}
			s.respond(id, result)
		})
	}()
	return true
}
