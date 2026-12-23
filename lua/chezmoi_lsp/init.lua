--- Neovim integration for chezmoi-lsp-lsp. See the README for the options.
local M = {}

---@class chezmoi_lsp.ServerOptions
---@field filetypes? string[] filetypes to use the server for, default: its own

---@class chezmoi_lsp.Options
---@field servers? (string|chezmoi_lsp.ServerOptions)[] names, or names mapped to options
---@field cmd? string[] how to run chezmoi-lsp-lsp, including flags
---@field filetype? boolean detect the filetype of templates, default true

local PREVIEW = 'chezmoi-lsp-lsp.preview'
local SUFFIX = '_chezmoi'

-- Attributes that chezmoi encodes in file and directory names.
local ATTRIBUTES = {
  'after_', 'before_', 'create_', 'empty_', 'encrypted_', 'exact_', 'executable_', 'external_',
  'modify_', 'once_', 'onchange_', 'private_', 'readonly_', 'remove_', 'run_', 'symlink_',
}

local ALWAYS_TEMPLATES = {
  ['.chezmoiignore'] = true,
  ['.chezmoiremove'] = true,
  ['.chezmoiexternal.json'] = true,
  ['.chezmoiexternal.jsonc'] = true,
  ['.chezmoiexternal.toml'] = true,
  ['.chezmoiexternal.yaml'] = true,
}

--- Translates one component of a source path to its target name.
---@param name string
---@return string
local function target_component(name)
  local changed = true
  while changed do
    changed = false
    for _, attribute in ipairs(ATTRIBUTES) do
      if vim.startswith(name, attribute) and #name > #attribute then
        name = name:sub(#attribute + 1)
        changed = true
      end
    end
  end
  if vim.startswith(name, 'literal_') then
    return (name:sub(#'literal_' + 1))
  end
  return (name:gsub('^dot_', '.'))
end

--- The path a source file is applied to, as far as its type is concerned.
---@param path string
---@return string
function M.target_path(path)
  local parts = vim.split(vim.fs.normalize(path), '/', { plain = true })
  for i, part in ipairs(parts) do
    parts[i] = target_component(part)
  end
  return (table.concat(parts, '/'):gsub('%.tmpl$', ''))
end

--- Whether chezmoi-lsp-lsp treats a buffer as a template.
---@param bufnr integer
---@return boolean
function M.is_template(bufnr)
  local path = vim.fs.normalize(vim.api.nvim_buf_get_name(bufnr))
  local name = vim.fs.basename(path)
  if name:match('.%.tmpl$') or path:find('/.chezmoitemplates/', 1, true) or path:find('/.chezmoiexternals/', 1, true) then
    return true
  end
  if ALWAYS_TEMPLATES[name] then
    return true
  end
  if name:find('modify_', 1, true) then
    for _, line in ipairs(vim.api.nvim_buf_get_lines(bufnr, 0, -1, false)) do
      if line:find('chezmoi:modify-template', 1, true) then
        return true
      end
    end
  end
  return false
end

local detecting = false

--- The filetype of the file a template produces.
---@param path string
---@param bufnr? integer
---@return string?
local function detect(path, bufnr)
  if detecting or not bufnr then
    return nil -- called from vim.filetype.match() below
  end
  -- Skip leading template lines, so that a #! line below them counts.
  local lines = vim.api.nvim_buf_get_lines(bufnr, 0, 50, false)
  while lines[1] and (lines[1]:match('^%s*{{.*}}%s*$') or lines[1]:match('^%s*$') or lines[1]:find('chezmoi:template:', 1, true)) do
    table.remove(lines, 1)
  end
  detecting = true
  -- Some detectors for file names need the buffer; the contents take
  -- precedence over it when nothing is known about the name.
  local ok, filetype = pcall(vim.filetype.match, {
    filename = M.target_path(path),
    buf = bufnr,
    contents = #lines > 0 and lines or { '' },
  })
  detecting = false
  return ok and filetype or nil
end

local function add_filetypes()
  -- chezmoi.vim does this too, and highlights the template parts.
  if vim.g['chezmoi#_loaded'] then
    return
  end
  vim.filetype.add({
    pattern = {
      ['.*%.tmpl'] = { detect, { priority = 10 } },
      ['.*/%.chezmoitemplates/.*'] = { detect, { priority = 10 } },
    },
  })
end

---@param filetype string
---@return string
local function without_marker(filetype)
  return (filetype:gsub('%.chezmoitmpl$', ''))
end

---@param config vim.lsp.Config
---@param bufnr integer
---@param on_dir fun(dir?: string)
local function find_root(config, bufnr, on_dir)
  if type(config.root_dir) == 'function' then
    config.root_dir(bufnr, on_dir)
  elseif config.root_dir then
    on_dir(config.root_dir --[[@as string]])
  else
    on_dir(config.root_markers and vim.fs.root(bufnr, config.root_markers) or nil)
  end
end

---@param name string
---@param options chezmoi_lsp.ServerOptions
---@param wrapper string[]
local function wrap(name, options, wrapper)
  local base = vim.lsp.config[name]
  if not base or type(base.cmd) ~= 'table' then
    vim.notify(
      ('chezmoi_lsp: %s'):format(base and name .. ' has no plain command line to wrap' or 'no LSP config named ' .. name),
      vim.log.levels.ERROR
    )
    return
  end
  base = vim.deepcopy(base)

  local filetypes = vim.deepcopy(options.filetypes or base.filetypes)
  if filetypes then
    if name == 'bashls' and not options.filetypes and not vim.list_contains(filetypes, 'zsh') then
      table.insert(filetypes, 'zsh')
    end
    for _, filetype in ipairs(vim.deepcopy(filetypes)) do
      table.insert(filetypes, filetype .. '.chezmoitmpl')
    end
  end

  local wrapped = vim.deepcopy(base) --[[@as vim.lsp.Config]]
  wrapped.name = nil
  wrapped.cmd = vim.list_extend(vim.list_extend(vim.deepcopy(wrapper), { '--' }), base.cmd --[[@as string[] ]])
  wrapped.filetypes = filetypes
  wrapped.root_dir = function(bufnr, on_dir)
    if not M.is_template(bufnr) then
      return
    end
    -- The source tree is a better root than whatever the server looks for.
    local root = vim.fs.root(bufnr, { '.chezmoiroot', '.chezmoitemplates', '.git' })
    if root then
      on_dir(root)
    else
      find_root(base, bufnr, on_dir)
    end
  end
  local get_language_id = base.get_language_id
  wrapped.get_language_id = function(bufnr, filetype)
    filetype = without_marker(filetype)
    return get_language_id and get_language_id(bufnr, filetype) or filetype
  end
  vim.lsp.config(name .. SUFFIX, wrapped)

  -- Keep the unwrapped server away from templates.
  vim.lsp.config(name, {
    root_dir = function(bufnr, on_dir)
      if not M.is_template(bufnr) then
        find_root(base, bufnr, on_dir)
      end
    end,
  })
  vim.lsp.enable(name .. SUFFIX)
end

--- Shows what chezmoi makes of the current buffer. This executes the template.
---@param bufnr? integer
function M.preview(bufnr)
  bufnr = bufnr or vim.api.nvim_get_current_buf()
  local client ---@type vim.lsp.Client?
  for _, c in ipairs(vim.lsp.get_clients({ bufnr = bufnr })) do
    local provider = c.server_capabilities.executeCommandProvider
    if provider and vim.list_contains(provider.commands or {}, PREVIEW) then
      client = c
      break
    end
  end
  if not client then
    vim.notify('chezmoi_lsp: no wrapped language server with preview support is attached', vim.log.levels.ERROR)
    return
  end
  local filetype = without_marker(vim.bo[bufnr].filetype)
  local params = { command = PREVIEW, arguments = { vim.uri_from_bufnr(bufnr) } }
  client:request('workspace/executeCommand', params, function(err, result)
    if err then
      vim.notify('chezmoi: ' .. err.message, vim.log.levels.ERROR)
      return
    end
    local lines = vim.split(result.text, '\n', { plain = true })
    if lines[#lines] == '' then
      table.remove(lines)
    end
    local name = 'chezmoi-preview://' .. vim.api.nvim_buf_get_name(bufnr)
    local preview = vim.fn.bufnr('^' .. vim.fn.escape(name, '\\*?[]{}^$.~') .. '$')
    if preview == -1 then
      preview = vim.api.nvim_create_buf(false, true)
      vim.api.nvim_buf_set_name(preview, name)
    end
    -- The result may hold secrets: keep it out of swap, undo and shada files.
    vim.bo[preview].buftype = 'nofile'
    vim.bo[preview].bufhidden = 'wipe'
    vim.bo[preview].swapfile = false
    vim.bo[preview].undofile = false
    vim.bo[preview].modifiable = true
    vim.api.nvim_buf_set_lines(preview, 0, -1, false, lines)
    vim.bo[preview].modifiable = false
    if vim.fn.bufwinid(preview) == -1 then
      vim.api.nvim_open_win(preview, false, { split = 'right' })
    end
    -- Highlighting without the filetype, which would start language servers.
    vim.bo[preview].syntax = filetype
  end, bufnr)
end

--- Call this after configuring the servers with vim.lsp.config().
---@param options? chezmoi_lsp.Options
function M.setup(options)
  options = options or {}
  if vim.fn.has('nvim-0.11') == 0 then
    vim.notify('chezmoi_lsp needs Neovim 0.11 or later', vim.log.levels.ERROR)
    return
  end
  local wrapper = options.cmd or { 'chezmoi-lsp-lsp' }
  if vim.fn.executable(wrapper[1]) == 0 then
    vim.notify('chezmoi_lsp: cannot run ' .. wrapper[1], vim.log.levels.ERROR)
    return
  end
  if options.filetype ~= false then
    add_filetypes()
  end
  for key, value in pairs(options.servers or {}) do
    if type(key) == 'number' then
      wrap(value --[[@as string]], {}, wrapper)
    else
      wrap(key, value, wrapper)
    end
  end
  vim.api.nvim_create_user_command('ChezmoiPreview', function()
    M.preview()
  end, { desc = 'Execute the current chezmoi template and show the result' })
end

return M
