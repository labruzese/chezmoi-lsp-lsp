-- Run by TestNeovim in the source directory of a throwaway home.
vim.opt.runtimepath:prepend(vim.env.REPO)
vim.cmd('filetype on')

vim.lsp.config('bashls', { cmd = { 'bash-language-server', 'start' }, filetypes = { 'bash', 'sh' }, root_markers = { '.git' } })
vim.lsp.config('lua_ls', { cmd = { 'lua-language-server' }, filetypes = { 'lua' }, root_markers = { '.luarc.json' } })
vim.lsp.enable({ 'bashls', 'lua_ls' })

local M = require('chezmoi_lsp')
M.setup({ servers = { 'bashls', 'lua_ls' }, cmd = { vim.env.WRAPPER } })

local failures = 0
local function check(what, ok, detail)
  if not ok then
    failures = failures + 1
    print('FAIL ' .. what .. ': ' .. vim.inspect(detail))
  end
end

local function open(name)
  vim.cmd.edit(vim.fn.fnameescape(name))
  return vim.api.nvim_get_current_buf()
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

local function wait_for(what, f, detail)
  local ok = vim.wait(20000, f, 50)
  check(what, ok, detail())
end

for path, want in pairs({
  ['/s/private_dot_config/exact_nvim/init.lua.tmpl'] = '/s/.config/nvim/init.lua',
  ['/s/run_onchange_before_a.sh.tmpl'] = '/s/a.sh',
  ['/s/literal_dot_a.tmpl'] = '/s/dot_a',
  ['/s/dot_x/dot_y'] = '/s/.x/.y',
}) do
  check('target path', M.target_path(path) == want, M.target_path(path))
end

local cases = {
  { 'dot_zshrc.tmpl', 'zsh', 'bashls_chezmoi' },
  { 'dot_bashrc.tmpl', { 'bash', 'sh' }, 'bashls_chezmoi' },
  { 'private_dot_config/exact_nvim/init.lua.tmpl', 'lua', 'lua_ls_chezmoi' },
  { 'run_once_setup.tmpl', { 'bash', 'sh' }, 'bashls_chezmoi' },
  { 'plain.sh', { 'bash', 'sh' }, 'bashls' },
  { 'modify_dot_foo.sh', { 'bash', 'sh' }, 'bashls_chezmoi' },
  { '.chezmoitemplates/part.lua', 'lua', 'lua_ls_chezmoi' },
}
local buffers = {}
for _, case in ipairs(cases) do
  local bufnr = open(case[1])
  buffers[case[1]] = bufnr
  local filetypes = type(case[2]) == 'table' and case[2] or { case[2] }
  check('filetype of ' .. case[1], vim.list_contains(filetypes, vim.bo[bufnr].filetype), vim.bo[bufnr].filetype)
end
for _, case in ipairs(cases) do
  local bufnr = buffers[case[1]]
  wait_for('client of ' .. case[1], function()
    return vim.deep_equal(clients(bufnr), { case[3] })
  end, function()
    return clients(bufnr)
  end)
end

local bashrc = buffers['dot_bashrc.tmpl']
-- bash-language-server only lints the last of the files opened while it
-- starts, wrapped or not. An edit makes it look again.
vim.api.nvim_buf_set_lines(bashrc, 2, 2, false, { 'true' })
wait_for('diagnostics of dot_bashrc.tmpl', function()
  local m = table.concat(messages(bashrc), '\n')
  return m:find('1 oops is referenced', 1, true) ~= nil and not m:find('0 ', 1, true)
end, function()
  return messages(bashrc)
end)
local init = buffers['private_dot_config/exact_nvim/init.lua.tmpl']
wait_for('diagnostics of init.lua.tmpl', function()
  local m = messages(init)
  return #m == 1 and m[1]:find('1 Undefined global `nope`', 1, true) ~= nil
end, function()
  return messages(init)
end)

-- Unsaved text is previewed, in a buffer that leaves no traces.
vim.api.nvim_set_current_buf(bashrc)
vim.api.nvim_buf_set_lines(bashrc, 1, -1, false, { 'echo unsaved' })
vim.cmd('ChezmoiPreview')
local preview
wait_for('preview', function()
  preview = vim.iter(vim.api.nvim_list_bufs()):find(function(b)
    return vim.startswith(vim.api.nvim_buf_get_name(b), 'chezmoi-preview://')
  end)
  return preview ~= nil
end, function()
  return vim.fn.execute('messages')
end)
if preview then
  local lines = vim.api.nvim_buf_get_lines(preview, 0, -1, false)
  check('preview text', vim.deep_equal(lines, { '# me@example.com', 'echo unsaved' }), lines)
  check('preview buffer', vim.bo[preview].buftype == 'nofile' and not vim.bo[preview].swapfile, vim.bo[preview].buftype)
  vim.cmd('ChezmoiPreview') -- reuses the window
  vim.wait(1500)
  check('one preview window', #vim.api.nvim_list_wins() == 2, #vim.api.nvim_list_wins())
end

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
