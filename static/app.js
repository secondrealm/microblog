const $ = (selector, root = document) => root.querySelector(selector)
const all = (selector, root = document) => [...root.querySelectorAll(selector)]
const toggle = $('#theme-toggle')
if (toggle) {
  const system = matchMedia('(prefers-color-scheme: dark)')
  function sync() {
    const theme = document.documentElement.dataset.theme
    const dark = theme === 'dark' || (theme === 'system' && system.matches)
    toggle.setAttribute('aria-pressed', dark)
    toggle.setAttribute('aria-label', dark ? 'Switch to light theme' : 'Switch to dark theme')
  }
  toggle.hidden = false
  sync()
  system.addEventListener('change', sync)
  window.addEventListener('pageshow', sync)
  toggle.onclick = () => {
    const theme = toggle.getAttribute('aria-pressed') === 'true' ? 'light' : 'dark'
    document.documentElement.dataset.theme = theme
    try { localStorage.setItem('microblog-theme', theme) } catch {}
    sync()
  }
}
let messageTimer
function feedback(message) {
  clearTimeout(messageTimer)
  $('#feedback').textContent = message
  messageTimer = setTimeout(() => $('#feedback').textContent = '', 3500)
}
function expand(button, open) {
  const entry = button.closest('article')
  $('.short',entry).hidden = open
  $('.full',entry).hidden = !open
  button.textContent = open ? 'Show less' : 'Show more'
  button.setAttribute('aria-expanded', open)
}
function enhance(root) {
  for (const button of all('.expand[hidden]',root)) {
    button.hidden = false
    expand(button,false)
    button.onclick = () => expand(button,button.getAttribute('aria-expanded') !== 'true')
  }
  for (const actions of all('.actions[hidden]',root)) {
    actions.hidden = false
    const trigger = $('.trigger',actions)
    const list = $('.action-list',actions)
    const url = new URL(actions.dataset.url, $('link[rel=canonical]').href).href
    trigger.onclick = () => {
      const opening = list.hidden
      closeActions()
      if (!opening) return
      activeActions = actions
      list.hidden = false
      trigger.setAttribute('aria-expanded','true')
      const rect = trigger.getBoundingClientRect()
      list.classList.toggle('above',innerHeight - rect.bottom < list.offsetHeight && rect.top > list.offsetHeight)
      $('button',list).focus({preventScroll:true})
    }
    async function copyLink() {
      try { await navigator.clipboard.writeText(url); feedback('Link copied') }
      catch { prompt('Copy this link',url) }
    }
    $('.copy-link',list).onclick = () => { closeActions(true); copyLink() }
    $('.share',list).onclick = async () => {
      closeActions(true)
      if (navigator.share) {
        try { await navigator.share({url}); return } catch (e) { if (e.name === 'AbortError') return }
      }
      await copyLink()
    }
    const form = $('form',list)
    if (form) form.onsubmit = () => {
      const approved = confirm('Permanently delete this entry? This cannot be undone.')
      closeActions(true)
      return approved
    }
  }
}
let activeActions
function closeActions(restoreFocus = false) {
  if (!activeActions) return
  const trigger = $('.trigger',activeActions)
  $('.action-list',activeActions).hidden = true
  trigger.setAttribute('aria-expanded','false')
  activeActions = null
  if (restoreFocus) trigger.focus({preventScroll:true})
}
for (const event of ['click','focusin']) {
  document.addEventListener(event,e=>{
    if (activeActions && !activeActions.contains(e.target)) closeActions()
  })
}
document.addEventListener('keydown',e=>{
  if (!activeActions) return
  if (e.key === 'Escape') { e.preventDefault(); closeActions(true); return }
  if (!['ArrowUp','ArrowDown'].includes(e.key)) return
  e.preventDefault()
  const items = all('.action-list :is(a,button)',activeActions)
  const delta = e.key === 'ArrowDown' ? 1 : -1
  items[(items.indexOf(document.activeElement)+delta+items.length)%items.length].focus()
})
window.addEventListener('pagehide',()=>closeActions())
enhance(document)
const feed = $('#feed')
let here = location.pathname + location.search
const progressKey = 'microblog-return'
let saved
try { saved = JSON.parse(sessionStorage.getItem(progressKey)) } catch {}
const back = $('.back[href="/blog"]:not(.admin a)')
if (back && saved?.target === location.pathname && /^\/(blog|notes|posts|archive(?:\/\d{4}\/\d{2})?|tags\/[-a-z0-9]+|search)(\?|$)/.test(saved.from)) {
  back.href = saved.from
  back.onclick = e => {
    if (!e.metaKey && !e.ctrlKey && !e.shiftKey && !e.altKey && document.referrer === back.href && history.length > 1) {
      e.preventDefault()
      history.back()
    }
  }
}
if (feed) {
  const status = $('#loading')
  const months = all('.month-toggle',feed)
  const openMonths = () => months.filter(link=>link.getAttribute('aria-expanded')==='true')
  async function showMonth(link,open) {
    const panel = document.getElementById(link.getAttribute('aria-controls'))
    link.setAttribute('aria-expanded',String(open))
    panel.hidden = !open
    if (!open || panel.querySelector('.entry') || panel.hasAttribute('aria-busy')) return
    panel.setAttribute('aria-busy','true')
    panel.textContent = 'Loading…'
    try {
      const response = await fetch(link.pathname+'?partial=1')
      if (!response.ok) throw Error()
      const template = document.createElement('template')
      template.innerHTML = await response.text()
      if (!template.content.querySelector('.entry')) throw Error()
      enhance(template.content)
      panel.replaceChildren(template.content)
    } catch {
      const retry = document.createElement('button')
      retry.textContent = 'Unable to load entries. Retry'
      retry.onclick = () => showMonth(link,true)
      panel.replaceChildren(retry)
    } finally { panel.removeAttribute('aria-busy') }
  }
  for (const link of months) {
    link.onclick = e => {
      if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
      e.preventDefault()
      const open = link.getAttribute('aria-expanded') !== 'true'
      showMonth(link,open)
      here = (open ? link : openMonths()[0])?.pathname || '/archive'
      history.replaceState(null,'',here)
    }
    link.onkeydown = e => {
      if (e.key===' ') { e.preventDefault(); link.click() }
    }
  }
  let busy = false, batches = 1, restoring = false
  const observer = 'IntersectionObserver' in window && !location.pathname.startsWith('/archive') ?
    new IntersectionObserver(([item]) => {
      if (item.isIntersecting && !restoring) load(false)
    }, {rootMargin:'400px'}) : null
  function observe() {
    observer?.disconnect()
    const next = $('.next',feed)
    if (next) observer?.observe(next)
  }
  async function load(keyboard) {
    const next = $('.next',feed)
    if (!next || busy) return false
    busy = true
    observer?.disconnect()
    status.textContent = 'Loading…'
    feed.setAttribute('aria-busy','true')
    try {
      const url = new URL(next.href)
      url.searchParams.set('partial','1')
      const response = await fetch(url)
      if (!response.ok) throw Error()
      const fragment = document.createElement('template')
      fragment.innerHTML = await response.text()
      const content = fragment.content
      for (const item of all('.entry',content)) {
        if (document.getElementById(item.id)) {
          item.nextElementSibling?.remove()
          item.remove()
        }
      }
      const first = $('.permalink',content)
      enhance(content)
      next.replaceWith(content)
      batches++
      status.textContent = ''
      if (keyboard) first?.focus()
      if (!restoring) observe()
      return true
    } catch {
      next.textContent = 'Retry'
      status.textContent = 'Unable to load more entries.'
      return false
    } finally { busy = false; feed.removeAttribute('aria-busy') }
  }
  feed.onclick = e => {
    if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || e.defaultPrevented) return
    if (e.target.closest('.next')) { e.preventDefault(); load(e.detail === 0); return }
    const entry = e.target.closest('.entry')
    if (!entry || e.target.closest('.actions,button,a:not(.permalink),input,summary') || !getSelection().isCollapsed) return
    const state = {from:here,months:openMonths().map(link=>link.pathname),target:entry.dataset.path,y:scrollY,batches:Math.min(batches,25),
      offset:entry.getBoundingClientRect().top,id:entry.id,
      expanded:all('.expand[aria-expanded=true]').map(b=>b.closest('article').id).slice(-500)}
    try {
      sessionStorage.setItem(progressKey,JSON.stringify(state))
      history.replaceState(state,'')
    } catch {}
    if (!e.target.closest('a')) location.assign(entry.dataset.path)
  }
  async function restore() {
    const state = history.state?.from === here ? history.state :
      (saved?.from === here && document.referrer === location.origin + saved.target ? saved : null)
    if (state) {
      restoring = true
      await Promise.all(months.filter(link=>state.months?.includes(link.pathname)).map(link=>showMonth(link,true)))
      while (batches < state.batches && await load(false)) {}
      for (const id of state.expanded) {
        const button = document.getElementById(id)?.querySelector('.expand')
        if (button) expand(button,true)
      }
      await document.fonts.ready
      await Promise.race([Promise.all(all('img').map(i=>i.decode().catch(()=>{}))),new Promise(resolve=>setTimeout(resolve,1000))])
      const entry = document.getElementById(state.id)
      scrollTo(0,entry ? scrollY + entry.getBoundingClientRect().top - state.offset : state.y)
      restoring = false
    } else {
      openMonths()[0]?.scrollIntoView({block:'start'})
    }
    observe()
  }
  restore()
}

for (const button of all('[data-confirm]')) button.onclick = () => confirm(button.dataset.confirm)
if ($('#links')) {
  const links = $('#links')
  for (const button of all('.delete-link',links)) button.hidden = false
  const blank = links.lastElementChild.cloneNode(true)
  $('#addLink').onclick = () => {
    const row = blank.cloneNode(true)
    for (const i of all('input,select',row)) i.value = i.name === 'visible' ? 'yes' : ''
    $('#links').append(row)
    $('input',row).focus()
  }
  links.onclick = e => {
    const row = e.target.closest('.linkrow')
    if (!row) return
    if (e.target.matches('.up')) {
      let previous = row.previousElementSibling
      while (previous && !previous.matches('.linkrow')) previous = previous.previousElementSibling
      previous?.before(row)
    }
    if (!e.target.matches('.delete-link')) return
    const notice = document.createElement('div')
    notice.className = 'row link-removed'
    const message = document.createElement('small')
    const name = $('[name=label]',row).value.trim()
    message.textContent = name ? '“' + name + '” will be deleted when saved.' : 'Link removed.'
    const undo = document.createElement('button')
    undo.type = 'button'
    undo.textContent = 'Undo'
    undo.onclick = () => {
      notice.replaceWith(row)
      $('.delete-link',row).focus()
    }
    notice.append(message,undo)
    row.replaceWith(notice)
    undo.focus()
  }
}
const editor = $('#editor')
if (editor) {
  const body = $('#body'), preview = $('#preview'), status = $('#status')
  const fields = editor.elements
  const draft = !!$('button[value=draft]')
  let timer, pending, submitting = false, revision = 0, savedRevision = 0
  const params = () => new URLSearchParams(new FormData(editor))
  const linkBox = $('#link-preview')
  const hiddenURL = fields.hiddenURL
  let linkTimer, request
  function schedulePreview(delay = 550) {
    clearTimeout(linkTimer)
    request?.abort()
    const description = fields.description?.value || ''
    if (!/https?:\/\/|www\./i.test(body.value+' '+description)) {
      linkBox.replaceChildren()
      hiddenURL.value = ''
      return
    }
    linkTimer = setTimeout(async () => {
      const controller = new AbortController()
      request = controller
      if (!linkBox.querySelector('.preview-control')) {
        const loading = document.createElement('small')
        loading.textContent = 'Checking link preview…'
        linkBox.replaceChildren(loading)
      }
      const data = new URLSearchParams({csrf:fields.csrf.value,id:fields.namedItem('id').value,
        body:body.value,description,hiddenURL:hiddenURL.value})
      try {
        const response = await fetch('/admin/link-preview',{method:'POST',body:data,signal:controller.signal})
        if (!response.ok || response.redirected) throw Error()
        const html = await response.text()
        if (controller.signal.aborted) return
        linkBox.innerHTML = html
        if ($('.preview-control',linkBox)?.dataset.url !== hiddenURL.value) hiddenURL.value = ''
      } catch {
        if (!controller.signal.aborted) linkBox.textContent = 'Could not load the link preview.'
      }
    },delay)
  }
  body.addEventListener('input',()=>schedulePreview())
  fields.description?.addEventListener('input',()=>schedulePreview())
  if (!$('.link-card',linkBox) && !hiddenURL.value) schedulePreview(0)
  linkBox.onclick = e => {
    const action = e.target.closest('[data-preview]')
    if (!action) return
    hiddenURL.value = action.dataset.preview === 'remove' ? action.closest('.preview-control').dataset.url : ''
    hiddenURL.dispatchEvent(new Event('input',{bubbles:true}))
    linkBox.replaceChildren()
    schedulePreview(0)
  }
  function count() {
    const s = body.value.trim()
    $('#counter').textContent = (s ? s.split(/\s+/).length : 0) + ' words · ' + [...body.value].length + ' characters'
  }
  count()
  async function save() {
    if (submitting || !draft || revision === savedRevision || pending) return
    const current = revision
    status.textContent = 'Saving…'
    const data = params()
    data.set('action','draft')
    data.set('auto','1')
    pending = fetch('/admin/save',{method:'POST',body:data}).then(async response => {
      if (!response.ok) throw Error()
      const e = await response.json()
      fields.namedItem('id').value = e.ID
      fields.modified.value = e.Modified
      $('#destructive').hidden = false
      history.replaceState(null,'','/admin/edit?id='+e.ID)
      savedRevision = current
      status.textContent = current === revision ? 'Draft saved' : 'Unsaved changes'
      return true
    }).catch(() => { status.textContent = 'Autosave failed. Copy your changes before reloading.'; return false })
    const ok = await pending
    pending = null
    if (ok && current !== revision) schedule()
  }
  function schedule() { clearTimeout(timer); timer=setTimeout(save,800) }
  editor.oninput = e => {
    if (!e.target.name) return
    count()
    revision++
    status.textContent = 'Unsaved changes'
    if (draft) schedule()
  }
  window.addEventListener('beforeunload',e=>{
    if (!submitting && revision !== savedRevision) { e.preventDefault(); e.returnValue = true }
  })
  editor.onsubmit = async e => {
    const submitter = e.submitter
    if (!submitter || submitting) { e.preventDefault(); return }
    if (['publish','update'].includes(submitter.value) &&
      (!body.value.trim() || (fields.kind.value==='post' && (!fields.namedItem('title').value.trim() || !fields.description.value.trim())))) {
      e.preventDefault()
      status.textContent = 'Add a body and, for posts, a title and social description.'
      return
    }
    submitting = true
    clearTimeout(timer)
    if (pending) {
      e.preventDefault()
      if (!await pending) { submitting=false; return }
      submitting = false
      editor.requestSubmit(submitter)
    }
  }
  $('.bar').hidden = false
  function insert(before,after = '') {
    const start=body.selectionStart, end=body.selectionEnd
    body.setRangeText(before+body.value.slice(start,end)+after,start,end,'end')
    body.focus()
    body.dispatchEvent(new Event('input',{bubbles:true}))
  }
  for (const b of all('[data-wrap]')) b.onclick = () => insert(b.dataset.wrap,b.dataset.wrap==='[' ? '](https://)' : b.dataset.wrap)
  $('#previewButton').onclick = async e => {
    const button = e.currentTarget
    if (preview.hidden) {
      try {
        const res = await fetch('/admin/preview',{method:'POST',body:params()})
        if (!res.ok || res.redirected) throw Error()
        preview.innerHTML = await res.text()
      } catch { feedback('Preview unavailable'); return }
    }
    preview.hidden = !preview.hidden
    body.hidden = !preview.hidden
    button.textContent = preview.hidden ? 'Preview' : 'Edit'
  }
  function image(name,alt) {
    if (!preview.hidden) $('#previewButton').click()
    insert('!['+alt.replaceAll(']','\\]')+'](/media/'+name+')')
  }
  for (const b of all('[data-image]')) b.onclick = () => image(b.dataset.image,b.dataset.alt)
  const inline = $('#inline')
  inline.hidden = false
  $('button',inline).onclick = async () => {
    const data = new FormData()
    data.set('csrf',fields.csrf.value)
    data.set('inline','1')
    data.set('image',$('input',inline).files[0])
    data.set('alt',$('input[placeholder]',inline).value)
    try {
      const response = await fetch('/admin/media',{method:'POST',body:data})
      if (!response.ok) throw Error()
      const m = await response.json()
      image(m.Name,m.Alt)
    } catch { feedback('Check the image size, type and alt text.') }
  }
}

const tagFilter = $('#tag-filter')
if (tagFilter) {
  const sections = all('.tag-index section').map(section => ({
    section, links: all('a',section).map(link => [link,link.firstElementChild.textContent.slice(1)])
  }))
  function filterTags() {
    const query = tagFilter.value.trim().toLowerCase().replace(/^#/,'').replace(/\s+/g,'-')
    let total = 0
    for (const {section,links} of sections) {
      const before = total
      for (const [link,name] of links) {
        link.hidden = !name.includes(query)
        if (!link.hidden) total++
      }
      section.hidden = total === before
    }
    $('#tag-total').textContent = total.toLocaleString() + (total === 1 ? ' tag' : ' tags')
    $('#no-tags').hidden = total !== 0
  }
  tagFilter.parentElement.hidden = false
  tagFilter.oninput = filterTags
  window.addEventListener('pageshow',filterTags)
}
const picker = $('.tag-picker')
if (picker) {
  picker.ontoggle = () => {
    if (picker.open) tagFilter.focus({preventScroll:true})
  }
  picker.onkeydown = e => {
    if (e.key === 'Escape' && !tagFilter.value) {
      picker.open = false
      $('summary',picker).focus()
    }
  }
}
