function restoreTheme() {
  try {
    const theme = localStorage.getItem('microblog-theme')
    if (['light','dark'].includes(theme)) document.documentElement.dataset.theme = theme
  } catch {}
}

restoreTheme()
window.addEventListener('pageshow', event => {
  if (event.persisted) restoreTheme()
})
