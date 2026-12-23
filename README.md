# chezmoi-lsp-lsp

Use your normal language servers on [chezmoi](https://www.chezmoi.io) templates.

`dot_bashrc.tmpl` is a shell script with Go template actions in it, and shell
tooling chokes on the `{{ … }}`. This program sits between your editor and any
stdio language server:

- **The wrapped server sees valid code.** Every template action is replaced by
  filler of the same size, so completion, hover, rename, formatting and
  diagnostics keep working around the templates, at the right positions.
- **You get language features inside the actions too:** completion of functions,
  template names and your real data (`.chezmoi.os`, `.email`), hover with
  chezmoi's and sprig's documentation, signature help, go to definition, and
  diagnostics for syntax errors, unknown functions, templates and data keys.

It is tuned for shell and Lua and has basic rules for JSON and TOML. Any other
language gets generic treatment.

## Install

```sh
go install github.com/labruzese/chezmoi-lsp-lsp@latest
```

Make sure `$(go env GOPATH)/bin` is on your `PATH`.

## Neovim (0.11 or later)

Install this repository as a plugin and call `setup` **after** configuring the
servers. With lazy.nvim:

```lua
{
  "labruzese/chezmoi-lsp-lsp",
  dependencies = { "neovim/nvim-lspconfig" },
  build = "go install .",
  lazy = false,
  config = function()
    require("chezmoi_lsp").setup({ servers = { "bashls", "lua_ls" } })
  end,
}
```

For every server listed there is an additional one, such as `bashls_chezmoi`,
with your settings and the command wrapped. It attaches to templates only, and
the original is kept away from them, so normal files never go through the
wrapper.

`:ChezmoiPreview` executes the template in the current buffer, including unsaved
changes, and shows the result in a split.

| Option | Default | |
|---|---|---|
| `servers` | `{}` | Names of LSP configs, or `name = { filetypes = { … } }` to choose the filetypes |
| `cmd` | `{ "chezmoi-lsp-lsp" }` | The wrapper command, for adding flags |
| `filetype` | `true` | Detect `dot_zshrc.tmpl` as `zsh` and so on |

This does not highlight the template parts.
[chezmoi.vim](https://github.com/alker0/chezmoi.vim) does, and works together
with this plugin. Set `vim.g["chezmoi#use_tmp_buffer"] = true` before it loads,
or it may not recognise the filetype.

`bashls` is also used for zsh templates. It offers completion and navigation
there, but no diagnostics, because ShellCheck does not support zsh.

## Other editors

Put the wrapper in front of the server's command line and make sure that
templates open with the language of the file they produce:

```sh
chezmoi-lsp-lsp [flags] -- bash-language-server start
```

For Helix, in `languages.toml`:

```toml
[language-server.bash-chezmoi]
command = "chezmoi-lsp-lsp"
args = ["--", "bash-language-server", "start"]

[[language]]
name = "bash-chezmoi"
scope = "source.bash"
grammar = "bash"
file-types = [{ glob = "*.sh.tmpl" }, { glob = "dot_bash*.tmpl" }]
language-servers = ["bash-chezmoi"]
language-id = "shellscript"
```

Only the Neovim plugin is covered by tests.

| Flag | |
|---|---|
| `--no-chezmoi` | Never run chezmoi |
| `--chezmoi path` | Use this chezmoi binary |
| `--no-variants` | Do not check branches separately (see below) |
| `--max-variants n` | Check at most this many combinations of branches, default 4 |
| `--dialect gotmpl` | Plain Go templates (`.tmpl`, `.gotmpl`, `.gotxt`, `.gohtml`, `.tpl`) without anything specific to chezmoi |
| `--log-file path` | Log to a file |

## When does it run chezmoi?

On its own, it only runs `chezmoi source-path` and `chezmoi data`, to learn your
template data. Neither executes your templates. If you have configured chezmoi
[hooks](https://www.chezmoi.io/reference/configuration-file/hooks/) for these
commands, chezmoi runs them as always. The data is never logged, but it is shown
when you hover over it.

Templates are executed only when you ask for a preview. That can run commands
and query password managers. chezmoi gets no terminal and is stopped after 30
seconds, so a password manager that wants to prompt has to be unlocked first.

## How it treats branches

```sh
{{ if eq .chezmoi.os "linux" }}
alias open=xdg-open
{{ else }}
alias open=open
{{ end }}
```

Completion, hover and so on work in both branches. Diagnostics would be wrong if
the server saw both at once, so while a file with exclusive branches is open, a
second copy of the server checks one combination of branches at a time. Errors
in any branch are reported. Warnings about code shared by several branches are
reported only if they hold for all of them.

## Limitations

- An action that produces part of a word, or half of a construct such as an
  opening `if`, can still confuse the wrapped server.
- If a whole `if`/`else` is on one line, the wrapped server's completion and hover
  see only the first branch with content. Diagnostics cover all branches.
- With more branches than `--max-variants`, the rest get no diagnostics from the
  wrapped server.
- Trim markers (`{{-`) do not join text in what the wrapped server sees.
- Edits that would change template code are refused. When formatting, whitespace
  on the lines of hidden actions stays as it is.
- The wrapped server knows other templates of the project only while they are
  open.
- In the preview, `.chezmoi.sourceFile` and `.chezmoi.targetFile` have no real
  values.
- Unknown data keys are judged by the data of the machine you are on, and are
  not reported in `.chezmoitemplates`, inside `range`, or in files that set
  `missing-key`.

## Development

```sh
go test -race ./...                     # unit tests
go test -tags e2e ./test/e2e            # needs the real servers, see ci.yml
cd tools/gendocs && go run . -out ../../internal/chezmoi/functions.json
```

`internal/tmpl` scans and masks templates, `internal/proxy` is the language
server proxy, `internal/features` handles requests inside actions, and
`internal/lang` holds the rules per language.
