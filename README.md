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
  chezmoi's and sprig's documentation, signature help, go to definition,
  references, and diagnostics for syntax errors, unknown functions, templates
  and data keys. This part needs no wrapped server, so it works in every kind of
  template.
- **It knows your machines.** From comparisons such as `eq .machine "laptop"` in
  your templates it learns which values there are. It completes them, warns about
  `"latpop"`, and shows what a template becomes on another machine.

It is tuned for shell and Lua and has basic rules for JSON and TOML. Any other
language gets generic treatment.

## Install

```sh
go install github.com/labruzese/chezmoi-lsp-lsp@latest
```

The Neovim plugin finds the program in `$(go env GOPATH)/bin`. For other editors
that directory has to be on your `PATH`.

## Neovim (0.11 or later)

Install this repository as a plugin and call `setup` **after** configuring the
servers.

With `vim.pack` (Neovim 0.12):

```lua
-- Before vim.pack.add(), so that it also runs for the first installation.
vim.api.nvim_create_autocmd("PackChanged", {
  callback = function(ev)
    if ev.data.spec.name == "chezmoi-lsp-lsp" and ev.data.kind ~= "delete" then
      vim.system({ "go", "build", "-o", "bin/", "." }, { cwd = ev.data.path }):wait()
    end
  end,
})
vim.pack.add({ "https://github.com/labruzese/chezmoi-lsp-lsp" }, { load = true })

require("chezmoi_lsp").setup({ servers = { "bashls", "lua_ls" }, highlight = true })
```

With lazy.nvim:

```lua
{
  "labruzese/chezmoi-lsp-lsp",
  build = "go build -o bin/ .",
  lazy = false,
  config = function()
    require("chezmoi_lsp").setup({ servers = { "bashls", "lua_ls" }, highlight = true })
  end,
}
```

| Option | Default | |
|---|---|---|
| `servers` | `{}` | Names of LSP configs, or `name = { filetypes = { … } }` to choose the filetypes |
| `highlight` | `false` | Highlight templates with tree-sitter (see below) |
| `filetype` | `true` | Detect `dot_zshrc.tmpl` as `zsh` and so on |
| `cmd` | | The wrapper command, for adding flags. By default it is searched on the `PATH`, in the plugin's `bin` directory and where Go installs programs |

For every server listed there is an additional one, such as `bashls_chezmoi`,
with your settings and the command wrapped. It attaches to templates only, and
the original is kept away from them, so normal files never go through the
wrapper. Templates that none of these servers handle get a client called
`chezmoi`, which has the template features only.

If you have no config for `bashls`, a default one is used, for normal shell
files too. A server that is not installed is skipped. If chezmoi-lsp-lsp itself
is missing there is one warning, so the same config works on machines without
it.

### Commands

| Command | |
|---|---|
| `:ChezmoiPreview [laptop]` | Show what the buffer becomes, on this machine or another one |
| `:ChezmoiCompare laptop [desktop]` | Compare the results for two machines; the second defaults to this one |
| `:ChezmoiDiff` | Compare the deployed file with what the buffer would become |
| `:ChezmoiDim [laptop]` | Fade the branches that are not taken; `:ChezmoiDim!` stops |

They use the buffer with its unsaved changes, and write nothing. The first three
execute the template.

A plain word such as `laptop` stands for the data key that your templates
compare with it. Otherwise use `key=value`, as in `git.name=me`. Only that key
changes: `.chezmoi.os`, for example, still describes the machine you are on, and
cannot be changed. Branches that depend on such data are not faded for other
machines. The highlight group for fading is `ChezmoiInactive`.

### Highlighting

With `highlight = true` templates are parsed as Go templates, with the real
language in between. This needs the `gotmpl` parser and its queries, for example
from [nvim-treesitter](https://github.com/nvim-treesitter/nvim-treesitter):

```lua
require("nvim-treesitter").install({ "gotmpl" })
```

Install the parser of the file's language too. Without it, that part keeps
Neovim's regular syntax highlighting. If `gotmpl` is missing nothing changes.

Alternatively, [chezmoi.vim](https://github.com/alker0/chezmoi.vim) works
together with this plugin. Leave `highlight` off then, and set
`vim.g["chezmoi#use_tmp_buffer"] = true` before it loads, or it may not recognise
the filetype.

### zsh

`bashls` offers completion and navigation for zsh templates, but no diagnostics,
because ShellCheck does not support zsh. Instead, `zsh -n` checks the syntax of
each combination of branches. It only parses: neither the file nor your startup
files are executed.

### Example: a config with `lsp/*.lua` files and `vim.pack`

If your config enables every file in `lsp/`, loads that before the plugins, and
builds telescope-fzf-native in a `PackChanged` handler:

1. Add the `chezmoi-lsp-lsp` case above to that handler, and the repository to
   the list in `vim.pack.add()`.
2. After it, install the `gotmpl` parser and call `setup` as above.
3. Remove code of your own that sets the filetype of `*.tmpl` files or injects
   `gotmpl` into `ERROR` nodes. It does no harm, but is not needed any more.

On Arch Linux the programs come from
`pacman -S --needed go lua-language-server bash-language-server shellcheck shfmt`.

A `.luarc.json` in the source directory, such as `dot_config/hypr/.luarc.json`
with the path of Hyprland's stubs, applies to the templates next to it. chezmoi
ignores files that start with a dot, so it is not deployed.

## Other editors

Put the wrapper in front of the server's command line and make sure that
templates open with the language of the file they produce:

```sh
chezmoi-lsp-lsp [flags] -- bash-language-server start
```

Without a server command there are only the template features.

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
| `--no-zsh`, `--zsh path` | Never run zsh, or use this one |
| `--dialect gotmpl` | Plain Go templates (`.tmpl`, `.gotmpl`, `.gotxt`, `.gohtml`, `.tpl`) without anything specific to chezmoi |
| `--log-file path` | Log to a file |

The commands of the Neovim plugin are available to other editors through
`workspace/executeCommand`, see `internal/proxy/server.go`.

## When does it run chezmoi?

On its own, it only runs `chezmoi source-path` and `chezmoi data`, to learn your
template data. Neither executes your templates. If you have configured chezmoi
[hooks](https://www.chezmoi.io/reference/configuration-file/hooks/) for these
commands, chezmoi runs them as always. The data is never logged, but it is shown
when you hover over it.

Templates are executed only when you ask for a preview, a comparison or a diff.
That can run commands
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
- The values of data keys are learnt from `eq` and `ne` with a literal string. A
  value counts as misspelt only if it is used once and a similar one is used more
  often or belongs to this machine.
- zsh reports one syntax error per combination of branches. Options that change
  the syntax, such as `setopt`, have no effect on the check.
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
