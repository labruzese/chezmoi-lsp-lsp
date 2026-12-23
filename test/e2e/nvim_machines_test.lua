-- Run by TestNeovimMachines in the source directory of a throwaway home.
vim.opt.runtimepath:prepend(vim.env.REPO)
vim.opt.runtimepath:append(vim.env.GOTMPL)
vim.cmd('filetype on')

-- A config like many people's: a handler of their own starts tree-sitter, and
-- there is no config for bashls.
vim.api.nvim_create_autocmd('FileType', {
  callback = function(ev)
    pcall(vim.treesitter.start, ev.buf)
  end,
})
vim.lsp.config('lua_ls', { cmd = { 'lua-language-server' }, filetypes = { 'lua' }, root_markers = { '.luarc.json', '.git' } })
vim.lsp.enable('lua_ls')
-- Found in the plugin's directory, in $GOBIN and in ~/go/bin as well.
vim.env.GOBIN = vim.fs.dirname(vim.env.WRAPPER)
require('chezmoi_lsp').setup({ servers = { 'lua_ls', 'bashls' }, highlight = true })

local failures = 0
local function check(what, ok, detail)
  if not ok then
    failures = failures + 1
    print('FAIL ' .. what .. ': ' .. vim.inspect(detail))
  end
end

local function wait_for(what, f, detail)
  local ok = vim.wait(10000, f, 50)
  check(what, ok, detail and detail())
end

local function lines_of(bufnr)
  return vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)
end

local function clients(bufnr)
  return vim.tbl_map(function(c)
    return c.name
  end, vim.lsp.get_clients({ bufnr = bufnr }))
end

local function messages(bufnr)
  return vim.tbl_map(function(d)
    return d.lnum .. ' ' .. d.message
  end, vim.diagnostic.get(bufnr))
end

local buffers = {}
for name, want in pairs({
  ['.chezmoiignore'] = { 'gitignore', 'chezmoi' },
  ['dot_config/wm/wm.lua.tmpl'] = { 'lua', 'lua_ls_chezmoi' },
  ['dot_config/foot/foot.ini.tmpl'] = { 'dosini', 'chezmoi' },
  ['dot_config/waybar/config.json.tmpl'] = { 'json', 'chezmoi' },
  ['dot_zshrc.tmpl'] = { 'zsh', 'bashls_chezmoi' },
  ['script.sh'] = { 'sh', 'bashls' },
}) do
  vim.cmd.edit(vim.fn.fnameescape(name))
  local bufnr = vim.api.nvim_get_current_buf()
  buffers[name] = bufnr
  check('filetype of ' .. name, vim.bo[bufnr].filetype == want[1], vim.bo[bufnr].filetype)
  wait_for('client of ' .. name, function()
    return vim.deep_equal(clients(bufnr), { want[2] })
  end, function()
    return clients(bufnr)
  end)
end

-- The stubs named in the .luarc.json next to the template are used: wm is
-- known, and it is known not to have this function.
local wm = buffers['dot_config/wm/wm.lua.tmpl']
check('root', vim.endswith(vim.lsp.get_clients({ bufnr = wm })[1].root_dir, '/dot_config/wm'), vim.lsp.get_clients({ bufnr = wm })[1].root_dir)
wait_for('diagnostics of wm.lua.tmpl', function()
  local m = messages(wm)
  return #m == 1 and m[1]:find('15 Undefined field `nope`', 1, true) ~= nil
end, function()
  return messages(wm)
end)
wait_for('diagnostics of dot_zshrc.tmpl', function()
  local m = messages(buffers['dot_zshrc.tmpl'])
  return #m == 1 and m[1]:find("2 parse error near `done'", 1, true) ~= nil
end, function()
  return messages(buffers['dot_zshrc.tmpl'])
end)

-- Highlighting.
local function captures(bufnr, text)
  for i, line in ipairs(lines_of(bufnr)) do
    local column = line:find(text, 1, true)
    if column then
      return vim.tbl_map(function(c)
        return c.lang .. ':' .. c.capture
      end, vim.treesitter.get_captures_at_pos(bufnr, i - 1, column - 1))
    end
  end
end
local highlighter = vim.treesitter.highlighter.active[wm]
check('language of the syntax tree', highlighter and highlighter.tree:lang() == 'gotmpl', highlighter and highlighter.tree:lang())
if highlighter then
  highlighter.tree:parse(true)
  local broken, count = 0, 0
  highlighter.tree:for_each_tree(function(tree, language_tree)
    if language_tree:lang() == 'lua' then
      count = count + 1
      broken = broken + (tree:root():has_error() and 1 or 0)
    end
  end)
  check('one Lua tree without errors', count == 1 and broken == 0, { count, broken })
  check('Lua is highlighted', vim.list_contains(captures(wm, 'local gaps') or {}, 'lua:keyword'), captures(wm, 'local gaps'))
  check('actions are highlighted', vim.list_contains(captures(wm, '.machine') or {}, 'gotmpl:property'), captures(wm, '.machine'))
end
local foot = buffers['dot_config/foot/foot.ini.tmpl']
check('syntax without a parser', vim.bo[foot].syntax == 'dosini' and vim.treesitter.highlighter.active[foot], vim.bo[foot].syntax)
check('normal files are left alone', vim.bo[buffers['script.sh']].syntax ~= '' or not vim.treesitter.highlighter.active[buffers['script.sh']])

-- Commands.
vim.api.nvim_set_current_buf(foot)
check('completion', vim.deep_equal(vim.fn.getcompletion('ChezmoiPreview ', 'cmdline'), { 'laptop', 'server' }), vim.fn.getcompletion('ChezmoiPreview ', 'cmdline'))
check('completion of keys', vim.deep_equal(vim.fn.getcompletion('ChezmoiPreview machine=l', 'cmdline'), { 'machine=laptop' }))

local function find(prefix)
  for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
    if vim.startswith(vim.api.nvim_buf_get_name(bufnr), prefix) then
      return bufnr
    end
  end
end
vim.cmd('ChezmoiPreview laptop')
wait_for('preview', function()
  return find('chezmoi-preview://machine=laptop')
end)
local preview = find('chezmoi-preview://machine=laptop')
check('preview text', preview and vim.deep_equal(lines_of(preview), { '# über', 'size=8' }), preview and lines_of(preview))
vim.cmd('only')

local function diffed(command, left, right)
  vim.cmd(command)
  wait_for(command, function()
    local windows = vim.api.nvim_tabpage_list_wins(0)
    return #vim.api.nvim_list_tabpages() == 2 and #windows == 2 and vim.wo[windows[2]].diff
  end, function()
    return vim.fn.execute('messages')
  end)
  local got = vim.tbl_map(function(w)
    return lines_of(vim.api.nvim_win_get_buf(w))[2]
  end, vim.api.nvim_tabpage_list_wins(0))
  check(command, vim.deep_equal(got, { left, right }), got)
  vim.cmd('tabclose')
end
diffed('ChezmoiCompare laptop', 'size=8', 'size=10')
diffed('ChezmoiDiff', 'size=9', 'size=10')
check('deployed file is untouched', vim.fn.readfile(vim.env.HOME .. '/.config/foot/foot.ini')[2] == 'size=9')
check('nothing left behind', not find('chezmoi-'), find('chezmoi-') and vim.api.nvim_buf_get_name(find('chezmoi-')))

vim.cmd('ChezmoiPreview laptob')
wait_for('unknown machine', function()
  return vim.fn.execute('messages'):find('known are: laptop, server', 1, true)
end)

-- Dimming.
local namespace = vim.api.nvim_create_namespace('chezmoi_lsp_dim')
local function dimmed(bufnr)
  return vim.tbl_map(function(m)
    return m[2] .. ':' .. m[3] .. '-' .. m[4].end_row .. ':' .. m[4].end_col
  end, vim.api.nvim_buf_get_extmarks(bufnr, namespace, 0, -1, { details = true }))
end
local function expect_dimmed(what, bufnr, want)
  wait_for(what, function()
    return vim.deep_equal(dimmed(bufnr), want)
  end, function()
    return dimmed(bufnr)
  end)
end
vim.cmd('ChezmoiDim')
expect_dimmed('this machine', wm, { '0:29-2:0', '8:34-10:4' })
vim.cmd('ChezmoiDim laptop')
expect_dimmed('laptop', wm, { '2:11-4:0', '10:15-12:4' })
expect_dimmed('one line', buffers['dot_config/waybar/config.json.tmpl'], { '7:48-7:54' })
vim.api.nvim_buf_set_lines(foot, 0, 0, false, { '{{ if eq .machine "server" }}ü😀{{ end }}' })
vim.api.nvim_exec_autocmds('TextChanged', { buffer = foot }) -- scripts have no main loop that would do it
expect_dimmed('edited', foot, { '0:29-0:35', '4:11-6:0' })
vim.cmd('ChezmoiDim!')
check('off', #dimmed(wm) + #dimmed(foot) == 0, dimmed(wm))
check('no diagnostics from dimming', #vim.diagnostic.get(foot) == 0, messages(foot))

for _, client in ipairs(vim.lsp.get_clients()) do
  client:stop()
end
vim.wait(5000, function()
  return #vim.lsp.get_clients() == 0
end, 50)
check('clients stop', #vim.lsp.get_clients() == 0, #vim.lsp.get_clients())

if failures > 0 then
  os.exit(1)
end
print('all passed')
os.exit(0)
