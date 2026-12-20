// The usage page (/guide). It is static; the only live part is the manuals at
// its foot, which the service gives to a signed-in token only, so the links
// appear when this browser holds one (the page's own storage key).
(function () {
  var KEY = 'aiagentToken'
  var LANG_KEY = 'aiagentLang'
  var LANGS = ['en', 'th', 'ja', 'ru', 'zh']
  function token () {
    try { return sessionStorage.getItem(KEY) || localStorage.getItem(KEY) || '' } catch (e) { return '' }
  }
  var page = document.documentElement.lang
  // the page is served in the language of ?lang=; with none it is English, so
  // a browser whose product language is another one asks for that once
  if (!/[?&]lang=/.test(location.search)) {
    var saved = ''
    try { saved = localStorage.getItem(LANG_KEY) || '' } catch (e) { /* none saved */ }
    if (LANGS.indexOf(saved) >= 0 && saved !== page) {
      location.replace(location.pathname + '?lang=' + saved + location.hash)
      return
    }
  }
  var t = token()
  if (!t) return
  var headers = { 'X-Aiagent-Token': t, 'X-Aiagent-Client': 'web' }
  var links = document.querySelectorAll('a[data-guide]')
  var note = document.getElementById('dlNote')
  var err = document.getElementById('dlErr')

  function download (name) {
    err.hidden = true
    fetch('/aiagent/api/guides/' + name, { headers: headers, cache: 'no-store' }).then(function (res) {
      if (!res.ok) throw new Error(String(res.status))
      return res.blob()
    }).then(function (blob) {
      var url = URL.createObjectURL(blob)
      var a = document.createElement('a')
      a.href = url
      a.download = 'aiagent-' + name + '.pdf'
      document.body.appendChild(a)
      a.click()
      a.remove()
      setTimeout(function () { URL.revokeObjectURL(url) }, 10000)
    }).catch(function () { err.hidden = false })
  }
  function show (admin) {
    if (note) note.hidden = true
    for (var i = 0; i < links.length; i++) {
      var name = links[i].getAttribute('data-guide')
      if (name.indexOf('admin-') === 0 && !admin) continue
      links[i].hidden = false
      links[i].addEventListener('click', function (e) { e.preventDefault(); download(this.getAttribute('data-guide')) })
    }
  }
  // the admin part is its own response, for the admin token only
  function adminPart () {
    fetch('/aiagent/api/guide-admin?lang=' + encodeURIComponent(page), { headers: headers, cache: 'no-store' }).then(function (res) {
      if (!res.ok) throw new Error(String(res.status))
      return res.text()
    }).then(function (html) {
      var tpl = document.createElement('template')
      tpl.innerHTML = html
      var toc = document.querySelector('.toc')
      var items = tpl.content.querySelectorAll('.tocAdmin li')
      for (var i = 0; i < items.length; i++) toc.appendChild(items[i])
      var main = tpl.content.querySelector('.adminMain')
      if (main) document.getElementById('adminGuide').appendChild(main)
      if (location.hash === '#admin') { var a = document.getElementById('admin'); if (a) a.scrollIntoView() }
    }).catch(function () { /* the admin part stays out */ })
  }
  fetch('/aiagent/api/me', { headers: headers, cache: 'no-store' }).then(function (res) {
    if (!res.ok) throw new Error(String(res.status))
    return res.json()
  }).then(function (d) {
    var me = (d && (d.details || d.data)) || d || {}
    show(me.role === 'admin')
    if (me.role === 'admin') adminPart()
  }).catch(function () { /* not signed in here: the note stays */ })
})()
