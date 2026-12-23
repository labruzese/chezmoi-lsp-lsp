--- Neovim integration for chezmoi-lsp-lsp. See the README for the options.
local M = {}

---@class chezmoi_lsp.ServerOptions
---@field filetypes? string[] filetypes to use the server for, default: its own

---@class chezmoi_lsp.Options
---@field servers? (string|chezmoi_lsp.ServerOptions)[] names, or names mapped to options
---@field cmd? string[] how to run chezmoi-lsp-lsp, including flags
---@field filetype? boolean detect the filetype of templates, default true
---@field highlight? boolean highlight templates with tree-sitter, default false

local SUFFIX = '_chezmoi'

-- Used for servers that have no config of their own.
local DEFAULTS = {
  bashls = {
    cmd = { 'bash-language-server', 'start' },
    filetypes = { 'bash', 'sh' },
    root_markers = { '.git' },
    settings = { bashIde = { globPattern = '*@(.sh|.inc|.bash|.command)' } },
  },
}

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
    -- Close enough: patterns, comments, and ! to negate.
    filename = { ['.chezmoiignore'] = 'gitignore', ['.chezmoiremove'] = 'gitignore' },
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

--- The source tree, or failing that the directory, of a template.
---@param bufnr integer
---@return string
local function source_root(bufnr)
  return vim.fs.root(bufnr, { '.chezmoiroot', '.chezmoitemplates', '.git' })
    or vim.fs.dirname(vim.fs.normalize(vim.api.nvim_buf_get_name(bufnr)))
end

--- Sets up a wrapped copy of a server for templates and keeps the original
--- away from them.
---@param name string
---@param options chezmoi_lsp.ServerOptions
---@param wrapper string[]? nil if chezmoi-lsp-lsp is not installed
---@return (fun(filetype: string): boolean)? handles whether it is used for a filetype
local function wrap(name, options, wrapper)
  local base = vim.lsp.config[name]
  local own = not base and DEFAULTS[name] ~= nil
  if own then
    vim.lsp.config(name, DEFAULTS[name])
    base = vim.lsp.config[name]
  end
  if not base or type(base.cmd) ~= 'table' then
    vim.notify(
      ('chezmoi_lsp: %s'):format(base and name .. ' has no plain command line to wrap' or 'no LSP config named ' .. name),
      vim.log.levels.ERROR
    )
    return
  end
  base = vim.deepcopy(base)

  -- Keep the unwrapped server away from templates.
  vim.lsp.config(name, {
    root_dir = function(bufnr, on_dir)
      if not M.is_template(bufnr) then
        find_root(base, bufnr, on_dir)
      end
    end,
  })
  if vim.fn.executable(base.cmd[1]) == 0 then
    return -- the template features work without it
  end
  if own then
    vim.lsp.enable(name)
  end
  if not wrapper then
    return
  end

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
    -- The server's own rule first: it finds settings such as .luarc.json.
    find_root(base, bufnr, function(dir)
      on_dir(dir or source_root(bufnr))
    end)
  end
  local get_language_id = base.get_language_id
  wrapped.get_language_id = function(bufnr, filetype)
    filetype = without_marker(filetype)
    return get_language_id and get_language_id(bufnr, filetype) or filetype
  end
  vim.lsp.config(name .. SUFFIX, wrapped)
  vim.lsp.enable(name .. SUFFIX)
  return function(filetype)
    return not filetypes or vim.list_contains(filetypes, filetype)
  end
end

--- Runs chezmoi-lsp-lsp on its own for templates that no server handles.
---@param wrapper string[]
---@param handled (fun(filetype: string): boolean)[]
local function add_template_only(wrapper, handled)
  vim.lsp.config('chezmoi', {
    cmd = wrapper,
    root_dir = function(bufnr, on_dir)
      if not M.is_template(bufnr) then
        return
      end
      for _, handles in ipairs(handled) do
        if handles(vim.bo[bufnr].filetype) then
          return
        end
      end
      on_dir(source_root(bufnr))
    end,
    get_language_id = function(_, filetype)
      return without_marker(filetype)
    end,
  })
  vim.lsp.enable('chezmoi')
end

--- Finds chezmoi-lsp-lsp, also where Go installs programs and where a plugin
--- manager may have built it.
---@return string?
local function find_binary()
  local name = 'chezmoi-lsp-lsp'
  local candidates = {
    name,
    vim.fs.joinpath(vim.fs.dirname(debug.getinfo(1, 'S').source:sub(2)), '../../bin', name),
  }
  if vim.env.GOBIN then
    table.insert(candidates, vim.fs.joinpath(vim.env.GOBIN, name))
  end
  local gopath = vim.env.GOPATH and vim.split(vim.env.GOPATH, ':')[1] or vim.fs.joinpath(vim.uv.os_homedir(), 'go')
  table.insert(candidates, vim.fs.joinpath(gopath, 'bin', name))
  for _, path in ipairs(candidates) do
    if vim.fn.executable(path) == 1 then
      return path
    end
  end
end

--- Call this after configuring the servers with vim.lsp.config().
---@param options? chezmoi_lsp.Options
function M.setup(options)
  options = options or {}
  if vim.fn.has('nvim-0.11') == 0 then
    vim.notify('chezmoi_lsp needs Neovim 0.11 or later', vim.log.levels.ERROR)
    return
  end
  if options.filetype ~= false then
    add_filetypes()
  end
  if options.highlight then
    require('chezmoi_lsp.highlight').setup(M.is_template, without_marker)
  end

  local wrapper = options.cmd
  if not wrapper then
    local binary = find_binary()
    wrapper = binary and { binary }
  elseif vim.fn.executable(wrapper[1]) == 0 then
    wrapper = nil
  end
  if not wrapper then
    local name = options.cmd and options.cmd[1] or 'chezmoi-lsp-lsp'
    vim.notify('chezmoi_lsp: cannot find ' .. name .. ', see the README', vim.log.levels.WARN)
  end
  local handled = {}
  for key, value in pairs(options.servers or {}) do
    if type(key) == 'number' then
      handled[#handled + 1] = wrap(value --[[@as string]], {}, wrapper)
    else
      handled[#handled + 1] = wrap(key, value, wrapper)
    end
  end
  if wrapper then
    add_template_only(wrapper, handled)
  end
  local commands = require('chezmoi_lsp.commands')
  commands.setup(without_marker)
  M.preview, M.compare, M.diff, M.dim = commands.preview, commands.compare, commands.diff, commands.dim
end

return M
