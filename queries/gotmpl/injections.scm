; extends

; Everything between the actions of a chezmoi template is one document in the
; language of the file it produces. The directive is defined in
; lua/chezmoi_lsp/highlight.lua and does nothing for other files.
((text) @injection.content
  (#chezmoi-host! @injection.content)
  (#set! injection.combined))
