--- Highlights templates by parsing them as Go templates, with the text around
--- the actions injected as the language of the file they produce.
local M = {}

---@param lang string
---@return boolean
local function has_parser(lang)
  local ok, added = pcall(vim.treesitter.language.add, lang)
  return ok and added == true
end

--- Switches a buffer over. Without the gotmpl parser nothing changes.
---@param bufnr integer
---@param filetype string filetype of the resulting file
function M.start(bufnr, filetype)
  if not has_parser('gotmpl') or not vim.treesitter.query.get('gotmpl', 'highlights') then
    return
  end
  local lang = vim.treesitter.language.get_lang(filetype)
  local host = lang and has_parser(lang) and vim.treesitter.query.get(lang, 'highlights') and lang or nil
  vim.b[bufnr].chezmoi_host = host
  vim.treesitter.start(bufnr, 'gotmpl')
  if not host and filetype ~= '' then
    -- Keep the regular syntax highlighting for the rest of the file.
    vim.bo[bufnr].syntax = filetype
  end
end

---@param is_template fun(bufnr: integer): boolean
---@param base_filetype fun(filetype: string): string
function M.setup(is_template, base_filetype)
  vim.treesitter.query.add_directive('chezmoi-host!', function(_, _, source, _, metadata)
    if type(source) == 'number' then
      metadata['injection.language'] = vim.b[source].chezmoi_host
    end
  end, { force = true })

  local function start(bufnr)
    if vim.api.nvim_buf_is_loaded(bufnr) and vim.bo[bufnr].buftype == '' and is_template(bufnr) then
      M.start(bufnr, base_filetype(vim.bo[bufnr].filetype))
    end
  end
  vim.api.nvim_create_autocmd('FileType', {
    group = vim.api.nvim_create_augroup('chezmoi_lsp_highlight', {}),
    callback = function(ev)
      -- Later than other handlers, which may start the highlighter too.
      vim.schedule(function()
        start(ev.buf)
      end)
    end,
  })
  for _, bufnr in ipairs(vim.api.nvim_list_bufs()) do
    if vim.bo[bufnr].filetype ~= '' then
      start(bufnr)
    end
  end
end

return M
