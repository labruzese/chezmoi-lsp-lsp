--- The user commands. They talk to chezmoi-lsp-lsp through
--- workspace/executeCommand.
local M = {}

local PREFIX = 'chezmoi-lsp-lsp.'

---@param message string
local function complain(message)
  vim.notify('chezmoi: ' .. message, vim.log.levels.ERROR)
end

--- The client that handles one of our commands for a buffer.
---@param bufnr integer
---@param command string
---@return vim.lsp.Client?
local function find_client(bufnr, command)
  for _, client in ipairs(vim.lsp.get_clients({ bufnr = bufnr })) do
    local provider = client.server_capabilities.executeCommandProvider
    if provider and vim.list_contains(provider.commands or {}, PREFIX .. command) then
      return client
    end
  end
end

---@param command string
---@param bufnr integer
---@param overrides table<string, any>?
local function request_params(command, bufnr, overrides)
  local arguments = { vim.uri_from_bufnr(bufnr) } ---@type any[]
  if overrides and next(overrides) then
    arguments[2] = overrides
  end
  return { command = PREFIX .. command, arguments = arguments }
end

---@param command string
---@param bufnr integer
---@param overrides table<string, any>?
---@param callback fun(result: any)
local function run(command, bufnr, overrides, callback)
  local client = find_client(bufnr, command)
  if not client then
    complain('chezmoi-lsp-lsp is not attached to this buffer, or has no chezmoi')
    return
  end
  client:request('workspace/executeCommand', request_params(command, bufnr, overrides), function(err, result)
    if err then
      complain(err.message)
    else
      callback(result)
    end
  end, bufnr)
end

--- Turns arguments such as "laptop" or "machine=laptop" into data.
---@param args string[]
---@param choices { key: string, values: string[], current: string? }[]
---@return table<string, any>? overrides
---@return string? problem
local function parse(args, choices)
  local out = {}
  for _, arg in ipairs(args) do
    local key, value = arg:match('^%.?([%w_.]+)=(.*)$')
    if key then
      if value == 'true' or value == 'false' then
        out[key] = value == 'true'
      else
        out[key] = value
      end
    else
      local keys, known = {}, {}
      for _, choice in ipairs(choices) do
        local values = vim.list_extend({ choice.current }, choice.values)
        vim.list_extend(known, choice.values)
        if vim.list_contains(values, arg) then
          table.insert(keys, choice.key)
        end
      end
      if #keys == 0 then
        return nil, ('no template compares anything with %q; known are: %s'):format(arg, table.concat(known, ', '))
      elseif #keys > 1 then
        return nil, ('%q could be %s; use key=value'):format(arg, table.concat(keys, ' or '))
      end
      out[keys[1]] = arg
    end
  end
  return out
end

---@param args string[]
---@param bufnr integer
---@param callback fun(overrides: table<string, any>)
local function with_overrides(args, bufnr, callback)
  if #args == 0 then
    callback({})
    return
  end
  run('choices', bufnr, nil, function(choices)
    local overrides, problem = parse(args, choices)
    if overrides then
      callback(overrides)
    else
      complain(problem --[[@as string]])
    end
  end)
end

---@param lead string
---@return string[]
local function complete(lead)
  local bufnr = vim.api.nvim_get_current_buf()
  local client = find_client(bufnr, 'choices')
  local response = client and client:request_sync('workspace/executeCommand', request_params('choices', bufnr), 1000, bufnr)
  local out = {}
  for _, choice in ipairs(response and response.result or {}) do
    for _, value in ipairs(choice.values) do
      if value:find('^[%w_.-]+$') then
        table.insert(out, value)
        table.insert(out, choice.key .. '=' .. value)
      end
    end
  end
  table.sort(out)
  return vim.tbl_filter(function(s)
    -- key=value is offered once the key has been started.
    return vim.startswith(s, lead) and (lead ~= '' or not s:find('=', 1, true))
  end, vim.fn.uniq(out) --[[@as string[] ]])
end

--- A buffer that is never written anywhere, because it may show secrets.
---@param name string
---@param text string
---@param filetype string
---@return integer
local function scratch(name, text, filetype)
  local lines = vim.split(text, '\n', { plain = true })
  if lines[#lines] == '' then
    table.remove(lines)
  end
  local bufnr = vim.fn.bufnr('^' .. vim.fn.escape(name, '\\*?[]{}^$.~') .. '$')
  if bufnr == -1 then
    bufnr = vim.api.nvim_create_buf(false, true)
    vim.api.nvim_buf_set_name(bufnr, name)
  end
  vim.bo[bufnr].buftype = 'nofile'
  vim.bo[bufnr].bufhidden = 'wipe'
  vim.bo[bufnr].swapfile = false
  vim.bo[bufnr].undofile = false
  vim.bo[bufnr].modifiable = true
  vim.api.nvim_buf_set_lines(bufnr, 0, -1, false, lines)
  vim.bo[bufnr].modifiable = false
  -- Highlighting without the filetype, which would start language servers.
  vim.bo[bufnr].syntax = filetype
  return bufnr
end

---@param overrides table<string, any>
---@return string
local function describe(overrides)
  local out = {}
  for key, value in pairs(overrides) do
    table.insert(out, key .. '=' .. tostring(value))
  end
  table.sort(out)
  return table.concat(out, ',')
end

--- Shows two buffers in a new tab as a diff.
---@param left integer
---@param right integer
local function diff(left, right)
  vim.cmd.tabnew()
  local empty = vim.api.nvim_get_current_buf()
  vim.api.nvim_win_set_buf(0, left)
  if empty ~= left then
    pcall(vim.api.nvim_buf_delete, empty, {})
  end
  vim.cmd.diffthis()
  vim.api.nvim_open_win(right, true, { split = 'right' })
  vim.cmd.diffthis()
end

---@param base_filetype fun(filetype: string): string
function M.setup(base_filetype)
  local function filetype_of(bufnr)
    return base_filetype(vim.bo[bufnr].filetype)
  end

  --- Shows what chezmoi makes of a buffer. This executes the template.
  ---@param bufnr? integer
  ---@param args? string[] such as "laptop" or "machine=laptop"
  function M.preview(bufnr, args)
    bufnr = bufnr or vim.api.nvim_get_current_buf()
    with_overrides(args or {}, bufnr, function(overrides)
      run('preview', bufnr, overrides, function(result)
        local name = 'chezmoi-preview://' .. describe(overrides) .. vim.api.nvim_buf_get_name(bufnr)
        local preview = scratch(name, result.text, filetype_of(bufnr))
        if vim.fn.bufwinid(preview) == -1 then
          vim.api.nvim_open_win(preview, false, { split = 'right' })
        end
      end)
    end)
  end

  --- Compares what the current template becomes with two sets of data. This
  --- executes the template twice.
  ---@param first string
  ---@param second? string default: the data of this machine
  function M.compare(first, second)
    local bufnr = vim.api.nvim_get_current_buf()
    with_overrides({ first }, bufnr, function(a)
      with_overrides({ second }, bufnr, function(b)
        run('preview', bufnr, a, function(left)
          run('preview', bufnr, b, function(right)
            local file, filetype = vim.api.nvim_buf_get_name(bufnr), filetype_of(bufnr)
            if left.text == right.text then
              vim.notify('chezmoi: both results are the same')
              return
            end
            local tag = 'chezmoi-compare://'
            diff(
              scratch(tag .. describe(a) .. file, left.text, filetype),
              scratch(tag .. describe(b) .. file, right.text, filetype)
            )
          end)
        end)
      end)
    end)
  end

  --- Compares the file in the home directory with what the current buffer
  --- would become. This executes the template.
  function M.diff()
    local bufnr = vim.api.nvim_get_current_buf()
    run('target', bufnr, nil, function(target)
      run('preview', bufnr, nil, function(result)
        local text = ''
        if vim.uv.fs_stat(target.path) then
          local file, problem = io.open(target.path, 'rb')
          if not file then
            complain(problem or 'cannot read ' .. target.path)
            return
          end
          text = file:read('*a')
          file:close()
        else
          vim.notify('chezmoi: ' .. target.path .. ' does not exist yet')
        end
        if text == result.text then
          vim.notify('chezmoi: ' .. target.path .. ' is up to date')
          return
        end
        local filetype = filetype_of(bufnr)
        diff(
          scratch('chezmoi-current://' .. target.path, text, filetype),
          scratch('chezmoi-new://' .. target.path, result.text, filetype)
        )
      end)
    end)
  end

  local namespace = vim.api.nvim_create_namespace('chezmoi_lsp_dim')
  local group = vim.api.nvim_create_augroup('chezmoi_lsp_dim', {})
  vim.api.nvim_set_hl(0, 'ChezmoiInactive', { link = 'Comment', default = true })

  ---@param bufnr integer
  ---@param overrides table<string, any>
  local function refresh(bufnr, overrides)
    if not vim.api.nvim_buf_is_loaded(bufnr) or not find_client(bufnr, 'inactive') then
      return
    end
    local tick = vim.api.nvim_buf_get_changedtick(bufnr)
    run('inactive', bufnr, overrides, function(result)
      if not vim.api.nvim_buf_is_loaded(bufnr) or vim.api.nvim_buf_get_changedtick(bufnr) ~= tick then
        return -- the change has its own refresh
      end
      vim.api.nvim_buf_clear_namespace(bufnr, namespace, 0, -1)
      if M.dimming ~= overrides then
        return
      end
      local function column(position)
        local line = vim.api.nvim_buf_get_lines(bufnr, position.line, position.line + 1, false)[1] or ''
        return vim.str_byteindex(line, 'utf-16', position.character, false)
      end
      for _, range in ipairs(result.ranges) do
        vim.api.nvim_buf_set_extmark(bufnr, namespace, range.start.line, column(range.start), {
          end_row = range['end'].line,
          end_col = column(range['end']),
          hl_group = 'ChezmoiInactive',
          priority = 150, -- above syntax trees (100) and semantic tokens (125)
          strict = false,
        })
      end
    end)
  end

  --- Fades the branches that are not taken on this machine, or with the given
  --- data. nil ends that.
  ---@param args? string[] such as "laptop" or "machine=laptop"
  function M.dim(args)
    vim.api.nvim_clear_autocmds({ group = group })
    if not args then
      M.dimming = nil
      for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
        vim.api.nvim_buf_clear_namespace(bufnr, namespace, 0, -1)
      end
      return
    end
    with_overrides(args, vim.api.nvim_get_current_buf(), function(overrides)
      M.dimming = overrides
      local timers = {} ---@type table<integer, uv.uv_timer_t>
      vim.api.nvim_create_autocmd({ 'LspAttach', 'TextChanged', 'TextChangedI', 'BufWritePost' }, {
        group = group,
        callback = function(ev)
          if timers[ev.buf] then
            timers[ev.buf]:stop()
            timers[ev.buf]:close()
          end
          timers[ev.buf] = vim.defer_fn(function()
            timers[ev.buf] = nil
            if M.dimming == overrides then
              refresh(ev.buf, overrides)
            end
          end, 150)
        end,
      })
      for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
        refresh(bufnr, overrides)
      end
    end)
  end

  local command = vim.api.nvim_create_user_command
  command('ChezmoiPreview', function(o)
    M.preview(nil, o.fargs)
  end, { nargs = '*', complete = complete, desc = 'Execute the current chezmoi template and show the result' })
  command('ChezmoiCompare', function(o)
    if #o.fargs > 2 then
      complain('give one or two machines')
      return
    end
    M.compare(o.fargs[1], o.fargs[2])
  end, { nargs = '+', complete = complete, desc = 'Compare the results for two machines' })
  command('ChezmoiDiff', M.diff, { desc = 'Compare the deployed file with the result of the current template' })
  command('ChezmoiDim', function(o)
    M.dim(not o.bang and o.fargs or nil)
  end, { nargs = '*', bang = true, complete = complete, desc = 'Fade branches that do not apply; ! to stop' })
end

return M
