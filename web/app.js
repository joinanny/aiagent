'use strict'
// AI Agent World — read live snapshots, draw the village, send work via
// the token-gated API. Every value from the server goes through textContent,
// nothing is ever injected as HTML.

// A "Relay (test)" pairing link opened as this page's own fragment is read ONCE, here at load, and removed from the
// address bar and the history entry at once, whether or not the switch is on and whoever is signed in (it is
// never sent to a server). It reaches the Relay (test) panel only when the switch is on, and never pairs without a
// click on the panel (see relayTestBoot).
let relayPendingFragment = ''
// takeRelayFragment reads a pairing link out of the address bar and removes it at once; true when there was one.
function takeRelayFragment () {
  try {
    if (/(^#|&)v=1(&|$)/.test(location.hash) && /(^#|&)t=pair_/.test(location.hash)) {
      relayPendingFragment = location.hash
      history.replaceState(null, '', location.pathname + location.search)
      return true
    }
  } catch (e) { /* no history API: the fragment stays where it is */ }
  return false
}
takeRelayFragment()
// a link pasted into the address bar of a tab that is already open (no reload) is taken the same way: shown for
// a click when the switch is on, dropped otherwise, and never left in the address bar or the history
window.addEventListener('hashchange', () => { if (takeRelayFragment() && st.me) relayTestBoot() })

const tokenKey = 'aiagentToken'
const roleKey = 'aiagentRole'
const pollMs = 4000
const staleMs = 12000
const ns = 'http://www.w3.org/2000/svg'

const st = {
  token: safeGet(tokenKey),
  snap: null,
  lastOk: 0,
  // the list is home: it is the view that holds any number of sessions
  view: 'list',
  sel: null,
  detail: null,
  runLog: null,
  timer: null
}

// The token lives in sessionStorage by default, so closing the tab forgets
// it. That is the right default on a shared desktop and the wrong one for a
// home-screen PWA, which gets a fresh session on every cold start and would
// ask for the token every time you glanced at your phone. So "remember on
// this device" is offered at login and, when ticked, uses localStorage.
// Reading checks both; logging out clears both.
function safeGet (k) {
  try { return sessionStorage.getItem(k) || localStorage.getItem(k) || '' } catch (e) { return '' }
}
function safeSet (k, v, persist) {
  try {
    sessionStorage.removeItem(k)
    localStorage.removeItem(k)
    if (v) (persist ? localStorage : sessionStorage).setItem(k, v)
  } catch (e) { /* storage unavailable: token lives in memory only */ }
}

const $ = id => document.getElementById(id)
function h (tag, attrs, ...kids) {
  const e = document.createElement(tag)
  for (const k in (attrs || {})) {
    if (k === 'class') e.className = attrs[k]
    else if (k.startsWith('on')) { e.addEventListener(k.slice(2), attrs[k]); e._on = true } else if (attrs[k] !== undefined && attrs[k] !== null && attrs[k] !== false) e.setAttribute(k, attrs[k])
  }
  for (const kid of kids.flat()) {
    if (kid === null || kid === undefined || kid === false) continue
    e.append(kid instanceof Node ? kid : document.createTextNode(String(kid)))
  }
  return e
}
// patch puts kids into box the way replaceChildren would, but keeps every old
// node that equals its new one, so a refresh rebuilds only what changed and
// the place being read does not move. A node with a listener of its own is
// kept only when it is equal as a whole: its handler may name other data.
function patch (box, ...kids) {
  const top = box.scrollTop
  const want = kids.flat(Infinity).filter(k => k !== null && k !== undefined && k !== false && k !== '')
    .map(k => k instanceof Node ? k : document.createTextNode(String(k)))
  patchKids(box, want)
  if (box.scrollTop !== top) box.scrollTop = top
}
function patchKids (box, want) {
  const old = [...box.childNodes]
  want.forEach((n, i) => {
    const o = old[i]
    if (!o) { box.append(n); return }
    if (o.isEqualNode(n)) return
    if (o.nodeType === 1 && n.nodeType === 1 && o.tagName === n.tagName && !o._on && !n._on && sameAttrs(o, n)) {
      patchKids(o, [...n.childNodes])
      return
    }
    box.replaceChild(n, o)
  })
  for (let i = old.length - 1; i >= want.length; i--) old[i].remove()
}
function sameAttrs (a, b) {
  if (a.attributes.length !== b.attributes.length) return false
  for (const at of a.attributes) if (b.getAttribute(at.name) !== at.value) return false
  return true
}
function s (tag, attrs, parent) {
  const e = document.createElementNS(ns, tag)
  for (const k in attrs) e.setAttribute(k, attrs[k])
  if (parent) parent.appendChild(e)
  return e
}

// ---------- labels ----------
const activityLabel = {
  codeEdit: tr('กำลังเขียนโค้ด'),
  testRun: tr('กำลังทดสอบ'),
  deploy: tr('กำลัง Deploy'),
  research: tr('กำลังอ่าน/วิเคราะห์'),
  command: tr('กำลังรันคำสั่ง'),
  planning: tr('กำลังวางแผน'),
  idle: tr('ว่าง รอคำสั่ง'),
  unknown: tr('กำลังทำงาน')
}
const statusLabel = { running: tr('ทำงานอยู่'), idle: tr('ว่าง รอคำสั่ง'), ended: tr('จบ session แล้ว'), needsInput: tr('รอคุณตอบ'), completed: tr('เสร็จแล้ว') }
// A background job the CLI still lists as done is shown as completed, not ended.
// A main agent the server can wake (resumable) is not finished: it is idle.
function cliDone (sess) { return !sess.live && !sess.resumable && sess.kind === 'bg' && sess.agentState === 'done' }
function resumable (sess) { return !sess.live && !!sess.resumable }
// usable: live, or asleep but wakeable by a message
function usable (sess) { return !!sess.live || resumable(sess) }
// canMessage: a session the server routes a message to — live, or a finished
// background job it attaches to (messageVia without live) — or a resumable one
// (the server wakes it on send). The server sets messageVia only when it has a
// route, so a finished job with one is not read-only (owner, 2026-12-03).
function canMessage (sess) { return !!(sess.messageVia || resumable(sess)) }
// resumeFirst: a finished session the admin pinned. A message never wakes it,
// so the composer offers Resume (resumeToSend) instead of a dead end.
function resumeFirst (sess) { return !!sess && !sess.live && !!sess.resumeFirst }
// routeName is the short route shown beside an agent: how a message reaches it
// (owner, 2026-12-06: no machinery words; a message simply goes to the agent)
function routeName (x) {
  return resumable(x) && !x.messageVia ? tr('พัก · ส่งแล้วทำงานต่อเอง') : tr('ส่งได้')
}
// ----- a CLI's own failure (clierror.go) -----
// The server sends kind, cli, resetsAt; the words are composed here so they
// follow the page language. A line from the CLI itself is never shown as is.
const cliErrLabel = { claude: 'Claude Code', codex: 'Codex', agy: 'Antigravity' }
function cliErrReason (kind) {
  return {
    quota: tr('โควต้าเต็ม'),
    login: tr('ยังไม่ได้ล็อกอิน'),
    rate: tr('ถูกจำกัดความเร็วหรือระบบแน่น'),
    network: tr('ต่อเครือข่ายไม่ได้'),
    model: tr('ใช้โมเดลนี้ไม่ได้')
  }[kind] || tr('เกิดข้อผิดพลาดจาก API')
}
function cliErrOptions (kind) {
  return {
    quota: tr('รอให้รีเซ็ต ใช้บัญชีอื่น หรือเปลี่ยนโมเดล'),
    login: tr('ล็อกอิน CLI นี้ใหม่ที่เครื่องของ agent แล้วส่งอีกครั้ง'),
    rate: tr('รอสักครู่แล้วส่งอีกครั้ง'),
    network: tr('ตรวจเครือข่ายของเครื่อง agent แล้วส่งอีกครั้ง'),
    model: tr('เปลี่ยนโมเดล หรือใช้บัญชีที่มีสิทธิ์ใช้โมเดลนี้')
  }[kind] || tr('ส่งอีกครั้ง ถ้ายังเป็นอยู่ให้แจ้งผู้ดูแล')
}
// cliErrDur: how long until iso, as "64 h" or "25 min"; '' when it has passed.
function cliErrDur (iso) {
  const mins = Math.round((Date.parse(iso) - Date.now()) / 60000)
  if (!(mins > 0)) return ''
  return mins >= 60 ? Math.floor(mins / 60) + ' ' + tr('ชม.') : mins + ' ' + tr('นาที')
}
function cliErrClock (iso) {
  return new Date(iso).toLocaleString(localeTag(), { weekday: 'short', hour: '2-digit', minute: '2-digit' })
}
// the chip on the list row and the header: "Antigravity · โควต้าเต็ม · รีเซ็ตใน 64 ชม."
function cliErrChip (e) {
  const dur = e.resetsAt ? cliErrDur(e.resetsAt) : ''
  return (cliErrLabel[e.cli] || 'agent') + ' · ' + cliErrReason(e.kind) + (dur ? ' · ' + tr('รีเซ็ตใน ') + dur : '')
}
// the sentence in the conversation, with the reset clock time and the options
function cliErrBanner (e) {
  const dur = e.resetsAt ? cliErrDur(e.resetsAt) : ''
  return (cliErrLabel[e.cli] || 'agent') + tr(' ตอบไม่ได้: ') + cliErrReason(e.kind) + '. ' +
    (dur ? tr('รีเซ็ตในอีกประมาณ ') + dur + ' (' + cliErrClock(e.resetsAt) + '). ' : '') +
    tr('ทางเลือก: ') + cliErrOptions(e.kind) + '.'
}
function stateText (sess) {
  if (sess.lastError && sess.live && sess.status === 'idle') return cliErrChip(sess.lastError)
  if (cliDone(sess)) return statusLabel.completed
  if (resumable(sess)) return tr('พัก')
  if (!sess.live) return statusLabel.ended
  if (sess.status === 'running') return activityLabel[sess.activityType] || statusLabel.running
  return statusLabel[sess.status] || sess.status
}
const runLabel = {
  RUNNING: tr('กำลังทำ'),
  WAITING_DECISION: tr('รอคุณตัดสินใจ'),
  READY: tr('เสร็จ รอตรวจ'),
  DONE: tr('เสร็จแล้ว'),
  PAUSED: tr('พัก (บันทึกไว้)'),
  ABORTED: tr('ยกเลิกแล้ว')
}
const modeLabel = { normal: tr('ปกติ'), eco: tr('ประหยัด'), critical: tr('วิกฤต'), reserve: tr('สำรองไว้'), guarded: tr('ไม่ทราบ') }
const providerName = { openai: 'Codex', anthropic: 'Claude', google: 'Antigravity' }
const runtimeName = { claudeCode: 'Claude Code', codexCli: 'Codex CLI', agyCli: 'Antigravity' }
const evidenceLabel = {
  'pid+procStart': tr('ยืนยันจาก process (pid + เวลาเริ่ม)'),
  openFileHandle: tr('ยืนยันจาก process ที่เปิดไฟล์ session'),
  processCwd: tr('มี process codex ในโฟลเดอร์เดียวกัน'),
  none: tr('ไม่มี process ทำงานอยู่')
}

function fmtTime (iso) {
  if (!iso) return '—'
  const d = new Date(iso)
  if (isNaN(d)) return '—'
  return d.toLocaleTimeString(localeTag(), { hour: '2-digit', minute: '2-digit' })
}
function ago (iso) {
  if (!iso) return '—'
  const sec = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000))
  if (sec < 60) return sec + tr(' วินาทีที่แล้ว')
  if (sec < 3600) return Math.round(sec / 60) + tr(' นาทีที่แล้ว')
  if (sec < 86400) return Math.round(sec / 3600) + tr(' ชั่วโมงที่แล้ว')
  return Math.round(sec / 86400) + tr(' วันที่แล้ว')
}
function num (n) {
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M'
  if (n >= 1e3) return Math.round(n / 1e3) + 'k'
  return String(n)
}
function shortId (id) { return id && id.length > 14 ? id.slice(0, 8) + '…' + id.slice(-4) : (id || '—') }
function agentColor (sess) { return sess.runtimeType === 'codexCli' ? 'var(--codex)' : 'var(--claude)' }
function agentHex (sess) { return sess.runtimeType === 'codexCli' ? '#5CC8F0' : '#E48D62' }

// ---------- api ----------
// The menu starts without the admin's entries and opens when the role is known,
// so a user never sees them flash. An admin's last role is remembered beside
// the token, so a refresh does not make the admin wait either. It only paints
// the menu: the server decides every request by the token.
function safeLocal (k) { try { return !!localStorage.getItem(k) } catch (e) { return false } }
// Users know a protected session only as "admin"; the admin sees the same word
// first, then its own name.
function nameOf (sess) {
  return sess.protected && !isUser() ? 'admin · ' + sess.displayName.replace(/\s*\(admin\)$/, '') : sess.displayName
}
function showMenu (role) {
  for (const id of ['viewPM', 'viewTasks', 'releaseBtn']) $(id).hidden = role !== 'admin'
  // a room user opens sessions in their own room, within their rules (the
  // server decides; userrules.go)
  $('newSessBtn').hidden = !(role === 'admin' || (role === 'user' && st.me && st.me.osUser))
  // Users need the account button too so they can sign out (and sign into their
  // own AI accounts when Business Mode is enabled).
  $('accountsBtn').hidden = !role
  $('roleChip').textContent = role === 'admin' ? 'admin' : role ? tr('ผู้ใช้') : ''
  $('roleChip').classList.toggle('role-admin', role === 'admin')
  if (role !== 'admin') { st.relChecked = false; clearTimeout(st.relTimer); return }
  if (!st.relChecked) { st.relChecked = true; checkRelease(true) }
}
// a vibe user: own agents only, no PM, no task board (the server refuses both)
function isUser () { return !!st.me && st.me.role === 'user' }
// st.as: the user whose workspace an admin is looking at
// X-Aiagent-Client names the web page as the channel of a command (the
// Dashboard counts commands by channel); the token decides what it may do.
function authHeaders (as) { as = st.as || as; return as ? { 'X-Aiagent-Token': st.token, 'X-Aiagent-As': as, 'X-Aiagent-Client': 'web' } : { 'X-Aiagent-Token': st.token, 'X-Aiagent-Client': 'web' } }
function viewAs (name) {
  st.as = name
  st.snap = null; quotaBaseline = null; st.accSig = ''; st.models = null; st.sel = null
  st.tasks = undefined; st.pm = undefined; st.policy = undefined; st.actions = undefined; st.night = undefined; st.nqDraft = undefined; st.revAt = 0; st.taskDetailFor = ''
  renderRoomChip()
  showPreview()
  $('accountsDlg').close()
  poll()
}
// A room's page, on its own host: a user's own room, or the one an admin is in.
function previewRoom () { return !st.me || !st.me.preview ? '' : isUser() ? st.me.osUser : st.as }
// The room a session's preview belongs to: a room's own session, when
// previews are on. The admin's own sessions have no room page.
function sessPreviewRoom (sess) {
  // a room's session carries its OS user as both owner and repoId
  if (!st.me || !st.me.preview || !sess || !sess.owner || sess.owner === 'root' || sess.repoId !== sess.owner) return ''
  return isUser() ? st.me.osUser : sess.owner
}
function showPreview () { $('previewBtn').hidden = !previewRoom() }
async function openPreview (room) {
  // opened before the request, or the browser takes it for a popup
  const w = window.open('', '_blank')
  if (w) w.opener = null
  try {
    const { url } = await api('/preview/ticket', { method: 'POST', body: { room } })
    const to = url + '&l=' + LANG
    if (!w) { previewLink(room, to); return }
    w.location.replace(to)
    // Some browsers leave the pre-opened tab blank instead of navigating it
    // (seen on Chrome 157: a ticket was issued and the room was never
    // loaded). A tab still on about:blank is ours to read; then hand the
    // same one-use link over as a plain link the user clicks.
    setTimeout(() => {
      let blank = false
      try { blank = !w.closed && w.location.href === 'about:blank' } catch (e) { /* it navigated away: fine */ }
      if (blank) { try { w.close() } catch (e) { /* fine */ } previewLink(room, to) }
    }, 2500)
  } catch (e) { if (w) w.close(); toast(tr('ไม่สำเร็จ: ') + e.message, true) }
}
// previewLink offers the one-use preview link as a link to click, for when
// the tab could not be opened or navigated for the user.
function previewLink (room, to) {
  const dlg = h('dialog', { class: 'dlg previewLinkDlg' })
  const close = () => { dlg.close(); dlg.remove() }
  dlg.append(
    h('p', null, tr('เปิดแท็บพรีวิวให้อัตโนมัติไม่ได้ กดลิงก์นี้เพื่อเปิดหน้าของห้อง ') + room + tr(' (ใช้ได้ครั้งเดียว ภายใน 1 นาที)')),
    h('div', { class: 'dlgBtns' },
      h('a', { href: to, target: '_blank', rel: 'noopener noreferrer', class: 'btnLink pri', onclick: () => setTimeout(close, 0) }, tr('🖥 เปิดพรีวิว')),
      h('button', { type: 'button', class: 'ghost', onclick: close }, tr('ปิด'))))
  document.body.append(dlg)
  dlg.showModal()
}
async function api (path, opts) {
  const res = await fetch('/aiagent/api' + path, {
    method: (opts && opts.method) || 'GET',
    headers: Object.assign(authHeaders(opts && opts.as), opts && opts.body ? { 'Content-Type': 'application/json' } : {}),
    body: opts && opts.body ? JSON.stringify(opts.body) : undefined,
    cache: 'no-store'
  })
  let body = null
  try { body = await res.json() } catch (e) { body = null }
  // Two different 429s: AIAGENT_LOCKED is wrong tokens and asks for one again.
  // AIAGENT_SLOW_DOWN is two writes inside a second — the caller reports it
  // and the user stays signed in.
  const slow = res.status === 429 && body && body.code === 'AIAGENT_SLOW_DOWN'
  if (res.status === 401 || (res.status === 429 && !slow)) {
    showLogin(body && serverText(body.message))
    throw new Error('auth')
  }
  if (!res.ok) {
    // no JSON reason: a proxy in front (Cloudflare) answered for the server
    const err = new Error((body && serverText(body.message)) || (tr('ไม่ได้รับเหตุผลจากเซิร์ฟเวอร์ (HTTP ') + res.status + tr(') — proxy ที่อยู่ข้างหน้าอาจตอบแทน ดูเหตุผลจริงใน audit log ของเครื่อง')))
    err.code = body && body.code
    err.status = res.status
    throw err
  }
  return body ? body.details : null
}

// The version that served this page (index.html, http.go indexPage). A tab
// that sat on its sign-in screen across an upgrade still runs the old app.js
// though /me and the stream already name the new release, so the check is
// against the page's own version. Once per version: a proxy that keeps
// serving an old index.html must not reload the tab forever.
const pageVersion = ((document.querySelector('meta[name="aiagent-version"]') || {}).content) || ''
function reloadIfOld (served) {
  const mine = pageVersion || (st.me && st.me.version) || ''
  if (!served || !mine || served === mine) return false
  try {
    if (sessionStorage.getItem('aiagentReloadedFor') === served) return false
    sessionStorage.setItem('aiagentReloadedFor', served)
  } catch (e) { /* no storage: reload anyway */ }
  location.reload()
  return true
}

// ---------- polling ----------
async function poll () {
  clearTimeout(st.timer)
  if (!st.token) { showLogin(); return }
  try {
    if (st.meFor !== st.token) {
      st.as = ''
      st.me = await api('/me')
      if (reloadIfOld(st.me.version)) return
      st.meFor = st.token
      st.tasks = undefined; st.pm = undefined; st.policy = undefined; st.actions = undefined; st.night = undefined; st.nqDraft = undefined; st.revAt = 0; st.taskDetailFor = ''
      showMenu(st.me.role)
      showPreview()
      resetRelayTest() // another identity on this page: nothing of the previous user's relay client stays
      relayTestBoot()
      safeSet(roleKey, st.me.role, safeLocal(tokenKey))
      if (isUser() && (st.view === 'pm' || st.view === 'tasks')) setView('list')
    }
    st.snap = await api('/snapshot')
    st.lastOk = Date.now()
    noteQuotaAlerts()
    if (!st.revAt || Date.now() - st.revAt > 10000) {
      st.revAt = Date.now()
      try { st.reviews = (await api('/reviews')).reviews || [] } catch (e) { /* keep */ }
      await loadAdminActions()
      await loadNightQueue()
    }
    await loadBoard()
    render()
    ensureEvents()
  } catch (e) {
    if (e.message === 'auth') return
    // Anything that is not an auth failure is a bug in here, not a network
    // problem, and swallowing it is how a null `runs` turned into a blank
    // list view that reported nothing for weeks. A broken render must still
    // say so, and must not stop the next poll.
    if (!(e instanceof Error) || !/HTTP \d|fetch|NetworkError|Failed to fetch/i.test(e.message)) {
      console.error('render failed:', e)
    }
  }
  renderConn()
  // a hidden tab polls slowly (less work for the box and the browser); while
  // the live stream is up it says what changed for every view, and this is
  // only a safety net.
  st.timer = setTimeout(poll, document.hidden ? 30000 : streamUp() ? safetyMs : pollMs)
}
// a hidden tab gives its stream back (a token has only a few) and polls slowly
document.addEventListener('visibilitychange', () => { if (document.hidden) stopEvents(); else if (st.token) poll() })

// ---------- live events ----------
// GET /api/events tells what changed (snapshot, one session's messages,
// reviews, tasks, pm, policy) and never what it says; the page then refetches
// only that. EventSource cannot send X-Aiagent-Token, so each connection first
// POSTs /api/events/ticket for a single-use 30 s ticket and opens EventSource
// with ?ticket=. On error the EventSource is closed immediately so the browser
// never retries a spent ticket, and the poll above runs at its normal pace
// until a fresh ticket reconnects.
const safetyMs = 60000
function streamUp () { return !!st.ev && st.ev.up && (st.ev.relay ? true : !!st.ev.es && st.ev.es.readyState === EventSource.OPEN) }
function ensureEvents () {
  // Relay (test) switch on: the same events come over the relay when this browser is paired (V6 slice W3)
  const viaRelay = relayTestOn() && !st.as
  if (!st.token || document.hidden || (!viaRelay && typeof EventSource === 'undefined')) return
  if (st.ev && st.ev.token === st.token && st.ev.as === st.as) return
  stopEvents()
  const ev = { token: st.token, as: st.as, up: false, fails: 0, ctl: null, es: null, relay: null }
  st.ev = ev
  if (viaRelay) runRelayEvents(ev)
  else runEvents(ev)
}
// runRelayEvents: GET /events over the end-to-end encrypted relay, handed to the same onEvent as EventSource.
// The relay client reconnects by itself (backoff, fresh handshake); here a stream that is not streaming only
// means the poll runs at its normal pace. Not paired, an unsupported browser or another tab holding the stream:
// the HTTP stream below, unchanged.
async function runRelayEvents (ev) {
  let r = null
  try {
    await loadRelayTest()
    if (st.ev !== ev) return
    r = await window.AiagentRelayUI.attachEvents(relayIdentity(), {
      onEvent: e => { if (st.ev === ev) onEvent(ev, e.name, e.data) },
      onStatus: s => relayEventsStatus(ev, s)
    })
  } catch (e) { r = null }
  if (st.ev !== ev) { if (r) r.stop(); return }
  if (!r) { runEvents(ev); return }
  ev.relay = r
}
function relayEventsStatus (ev, s) {
  if (st.ev !== ev || s.state === 'streaming' || s.state === 'opening') return
  // down (reconnecting, revoked, failed, off): poll at the normal pace again; the relay client decides about retries
  const wasUp = ev.up
  ev.up = false
  ev.fails = Math.max(1, ev.fails)
  if (wasUp) { clearTimeout(st.timer); st.timer = setTimeout(poll, pollMs) }
  renderConn()
}
// the pairing appeared or went away (panel): pick the event source again
document.addEventListener('aiagent-relay-changed', () => { if (st.token && st.ev && !document.hidden) { stopEvents(); ensureEvents() } })
function stopEvents () {
  clearTimeout(st.evRetry)
  for (const k in soonTimers) { clearTimeout(soonTimers[k]); delete soonTimers[k] }
  if (st.ev && st.ev.ctl) st.ev.ctl.abort()
  if (st.ev && st.ev.es) st.ev.es.close()
  if (st.ev && st.ev.relay) st.ev.relay.stop() // CANCEL to the server, the tab's stream lock released, timers cleared
  st.ev = null
}
async function runEvents (ev) {
  const down = () => {
    if (st.ev !== ev) return
    // down: poll at the normal pace again, and reconnect with backoff and a fresh ticket
    const wasUp = ev.up
    ev.up = false
    if (wasUp) { clearTimeout(st.timer); st.timer = setTimeout(poll, pollMs) }
    const wait = Math.min(30000, 1000 * Math.pow(2, ev.fails)) + Math.round(Math.random() * 500)
    ev.fails = wasUp ? 0 : ev.fails + 1
    clearTimeout(st.evRetry)
    st.evRetry = setTimeout(() => { if (st.ev === ev) runEvents(ev) }, wait)
  }
  ev.ctl = new AbortController()
  let res = null
  try {
    res = await fetch('/aiagent/api/events/ticket', { method: 'POST', headers: authHeaders(), cache: 'no-store', signal: ev.ctl.signal })
  } catch (e) { res = null }
  if (st.ev !== ev) return
  // a refused token is the poll's to report; the stream just stops
  if (res && res.status === 401) { stopEvents(); return }
  let ticket = ''
  if (res && res.ok) {
    try {
      const body = await res.json()
      ticket = (body && ((body.details && body.details.ticket) || body.ticket)) || ''
    } catch (e) { ticket = '' }
  }
  ev.ctl = null
  if (st.ev !== ev) return
  if (!ticket) { down(); return }
  const es = new EventSource('/aiagent/api/events?ticket=' + encodeURIComponent(ticket))
  ev.es = es
  for (const name of ['hello', 'snapshot', 'session', 'sent', 'reviews', 'tasks', 'pm', 'policy']) {
    es.addEventListener(name, e => {
      if (st.ev !== ev || ev.es !== es) return
      onEvent(ev, name, e.data)
    })
  }
  es.addEventListener('error', () => {
    es.close()
    if (st.ev !== ev || ev.es !== es) return
    ev.es = null
    down()
  })
}
function onEvent (ev, name, data) {
  let d = {}
  try { d = JSON.parse(data || '{}') } catch (e) { return }
  if (name === 'hello') {
    // The stream comes back after the service restarts. Another release than
    // the one that served this page: load the page again, or this tab keeps
    // the old app.js (example-aiagent-host, 2026-12-09: a tab open across v1.28.1 still
    // had no rooms in its new-session form).
    if (reloadIfOld(d.version)) return
    ev.up = true
    ev.fails = 0
    // whatever happened while the stream was down; also slows poll to safetyMs
    soon('poll', poll)
  } else if (name === 'snapshot') {
    soon('snapshot', refreshSnapshot)
  } else if (name === 'reviews') {
    soon('reviews', reloadReviews)
  } else if (name === 'tasks') {
    soon('tasks', refreshTasks)
  } else if (name === 'pm') {
    soon('pm', refreshPM)
  } else if (name === 'policy') {
    soon('policy', refreshPolicy)
  } else if (name === 'session') {
    if (st.sel && st.sel.kind === 'session' && st.sel.id === d.id) updateChat()
  } else if (name === 'sent') {
    if (st.sel && st.sel.kind === 'session' && st.sel.id === d.id) soon('sent', loadSent)
  }
}
// soon coalesces a burst of events per topic without dropping another topic
const soonTimers = {}
function soon (key, fn) {
  clearTimeout(soonTimers[key])
  soonTimers[key] = setTimeout(() => { delete soonTimers[key]; fn() }, 150)
}
async function refreshSnapshot () {
  if (!st.token) return
  try {
    st.snap = await api('/snapshot')
    st.lastOk = Date.now()
    noteQuotaAlerts()
    render()
  } catch (e) {
    if (e.message === 'auth') return
  }
  renderConn()
}
async function reloadReviews () {
  if (!st.token) return
  try {
    st.revAt = Date.now()
    st.reviews = (await api('/reviews')).reviews || []
    await loadAdminActions()
    await loadNightQueue()
    if (st.snap) render()
  } catch (e) { /* keep last known */ }
}
// what rooms ask the admin to do next; a service without it keeps the list empty
async function loadAdminActions () {
  try { st.actions = (await api('/admin-actions')).actions || [] } catch (e) { /* keep last known */ }
}
// the night queue is the main service's and the admin's own: none while an
// admin views a room, and a phone's token is refused it
async function loadNightQueue () {
  if (isUser() || st.as) { st.night = undefined; return }
  try { st.night = await api('/night-queue') } catch (e) { /* keep last known */ }
}
function nightQueueCard () {
  const q = st.night
  if (!q || isUser() || st.as) return null
  const words = {
    pending: tr('รออนุมัติ'), approved: tr('อนุมัติแล้ว รอพิมพ์ให้ agent'), running: tr('agent กำลังทำ'),
    review: tr('รอตรวจ'), failed: tr('ไม่สำเร็จ'), cancelled: tr('ยกเลิกแล้ว')
  }
  const why = { timeout: tr('เกิน 3 ชั่วโมง'), session_gone: tr('session ปิดไปก่อนส่งงาน'), send_uncertain: tr('ไม่แน่ใจว่าข้อความถึง agent ไหม ระบบจะไม่ส่งซ้ำ') }
  let card = null
  const post = (tail, body, done) => onceFor('night', async () => {
    const ok = await act('/night-queue' + tail, body, () => done)
    await loadNightQueue()
    const next = nightQueueCard()
    if (next && card.isConnected) card.replaceWith(next)
    return ok
  })
  // only the main service's own Claude sessions can take a task
  const own = allSessions().filter(x => x.live && x.pinnable && x.runtimeType === 'claudeCode')
  const now = q.sessionNow || q.sessionId
  const chosen = own.find(x => x.sessionId === now) || own.find(x => x.sessionId === q.sessionId)
  const sel = h('select', { 'aria-label': tr('session ที่ทำงานในคิว') },
    h('option', { value: '' }, tr('เลือก session')),
    q.sessionId && !chosen ? h('option', { value: q.sessionId }, tr('session ที่เลือกไว้ (ไม่ได้ทำงานอยู่)')) : null,
    own.map(x => h('option', { value: x.sessionId }, x.displayName)))
  sel.value = chosen ? chosen.sessionId : q.sessionId || ''
  const on = h('input', { type: 'checkbox' })
  on.checked = !!q.enabled
  const save = () => {
    if (on.checked && !sel.value) { on.checked = false; toast(tr('เลือก session ก่อนเปิดคิว'), true); return }
    post('/settings', { enabled: on.checked, sessionId: sel.value }, on.checked ? tr('เปิดคิวกลางคืนแล้ว') : tr('ปิดคิวกลางคืนแล้ว'))
  }
  on.addEventListener('change', save)
  sel.addEventListener('change', () => { if (!sel.value) on.checked = false; save() })
  st.nqDraft = st.nqDraft || { title: '', bug: '' }
  const title = h('input', { type: 'text', maxlength: 120, placeholder: tr('หัวข้อบั๊ก'), 'aria-label': tr('หัวข้อบั๊ก'), oninput: e => { st.nqDraft.title = e.currentTarget.value } })
  title.value = st.nqDraft.title
  const bug = h('textarea', { rows: 3, maxlength: 4000, placeholder: tr('อาการ และวิธีทำให้เกิดซ้ำ'), 'aria-label': tr('อาการ และวิธีทำให้เกิดซ้ำ'), oninput: e => { st.nqDraft.bug = e.currentTarget.value } })
  bug.value = st.nqDraft.bug
  const add = () => {
    if (!title.value.trim() || !bug.value.trim()) { toast(tr('ใส่หัวข้อและรายละเอียดก่อน'), true); return }
    const body = { title: title.value, bug: bug.value }
    onceFor('nightadd', async () => {
      if (!await act('/night-queue', body, () => tr('เพิ่มงานแล้ว รออนุมัติ'))) return
      st.nqDraft = { title: '', bug: '' }
      await loadNightQueue()
      const next = nightQueueCard()
      if (next && card.isConnected) card.replaceWith(next)
    })
  }
  // unfinished ones in the order they run, then the last few that ended
  const open = q.tasks.filter(t => ['pending', 'approved', 'running'].includes(t.status))
  const ended = q.tasks.filter(t => !open.includes(t)).slice(-5).reverse()
  const row = t => h('div', { class: 'nightTask' },
    h('b', null, t.id + ' · ' + t.title),
    h('small', null, (words[t.status] || t.status) + (t.reason ? ' · ' + (why[t.reason] || t.reason) : '')),
    // the admin approves the words that will be typed, so a waiting one shows them
    h('details', { open: t.status === 'pending' }, h('summary', null, tr('รายละเอียด')), h('p', { class: 'nightBug' }, t.bug)),
    t.status === 'approved' && t.waiting ? h('p', null, serverText(t.waiting)) : null,
    h('div', { class: 'actionBtns' },
      t.status === 'pending' ? h('button', { type: 'button', class: 'pri', onclick: () => post('/' + t.id + '/approve', {}, tr('อนุมัติแล้ว')) }, tr('อนุมัติ')) : null,
      open.includes(t) ? h('button', { type: 'button', class: 'ghost', onclick: () => post('/' + t.id + '/cancel', {}, tr('ยกเลิกแล้ว')) }, tr('ยกเลิก')) : null,
      t.status === 'review' && t.reviewId && !($('reviewDlg').open) ? h('button', { type: 'button', class: 'ghost', onclick: () => openReview(t.reviewId) }, tr('เปิดหน้าตรวจ')) : null))
  card = h('div', { class: 'actionCard nightQueue' },
    h('b', null, tr('คิวกลางคืน')),
    h('label', { class: 'uatPick' }, on, tr('เปิดคิวกลางคืน')),
    sel,
    h('p', { class: 'note' }, tr('บริการพิมพ์งานที่อนุมัติให้ session ที่เลือกทีละงานเมื่อว่าง บริการไม่ push หรือ merge เอง ส่วนการห้าม agent push เป็นคำสั่งในข้อความ')),
    title, bug,
    h('div', { class: 'actionBtns' }, h('button', { type: 'button', class: 'pri', onclick: add }, tr('เพิ่มงาน'))),
    open.length || ended.length ? open.concat(ended).map(row) : h('p', { class: 'note' }, tr('ยังไม่มีงานในคิว')))
  return card
}
// the buttons a request offers: only the admin answers one
function adminActionButtons (a, userRole) {
  if (userRole) return []
  if (a.status === 'pending') return ['approve', 'reject']
  // an approved one is sent by the service itself; a failed one, or a sent one
  // never reported, needs a person
  if (a.status === 'approved') return ['close']
  return ['failed', 'sent', 'doing'].includes(a.status) ? ['retry', 'close'] : []
}
function adminActionCard (a) {
  const words = {
    pending: tr('รออนุมัติ MR'), approved: tr('อนุมัติแล้ว รอส่งให้ admin'), sent: tr('ส่งให้ session admin แล้ว'), doing: tr('admin กำลังทำ'),
    done: tr('เสร็จแล้ว'), failed: tr('ไม่สำเร็จ'), rejected: tr('ไม่อนุมัติแล้ว'), superseded: tr('ถูกแทนที่แล้ว')
  }
  const buttons = adminActionButtons(a, isUser())
  let card = null
  const answer = (tail, body) => onceFor('action:' + a.id, async () => {
    if (!await act('/admin-actions/' + a.id + tail, body, res => (words[res.action && res.action.status] || '') + ': ' + a.project + ' · ' + a.branch)) return
    await loadAdminActions()
    const now = (st.actions || []).find(x => x.id === a.id)
    if (now && card.isConnected) card.replaceWith(adminActionCard(now))
    reloadReviews()
  })
  st.rejectDraft = st.rejectDraft || {}
  const refuse = buttons.find(b => b === 'reject' || b === 'close')
  const whyLabel = refuse === 'close' ? tr('เหตุผลที่ปิดรายการ') : tr('เหตุผลที่ไม่อนุมัติ')
  const why = h('textarea', { rows: 2, placeholder: whyLabel, 'aria-label': whyLabel, oninput: e => { st.rejectDraft[a.id] = e.currentTarget.value } })
  why.value = st.rejectDraft[a.id] || ''
  const row = (k, v) => v ? [h('dt', null, k), h('dd', { class: 'mono' }, v)] : null
  const uat = h('input', { type: 'checkbox' })
  card = h('div', { class: 'actionCard ' + a.status },
    h('b', null, a.repo.split('/').pop() + ' · ' + a.branch),
    h('small', null, tr('จากห้อง ') + a.room + ' · ' + (words[a.status] || a.status) + ' · ' + ago(a.createdAt)),
    a.passedBy === 'room' && !isUser() ? h('p', { class: 'passedByRoom' }, tr('ห้องตรวจผ่านเอง ยังไม่มี admin ตรวจ — เปิดดูโค้ดที่แก้ก่อนอนุมัติ')) : null,
    !isUser() && !($('reviewDlg').open) ? h('button', { type: 'button', class: 'ghost', onclick: () => openReview(a.reviewId) }, tr('เปิดหน้ารีวิวและโค้ดที่แก้')) : null,
    h('dl', { class: 'kv' }, row('project', a.project), row('target', a.target), row('commit', a.commit),
      row('MR', a.mrIid ? '!' + a.mrIid : ''), row('merge', a.mergeCommit), row('UAT', a.uat !== 'na' ? a.uat : ''), row('image', a.image), row('error', a.failCode)),
    a.reason ? h('p', null, a.reason) : null,
    a.status === 'approved' && a.waiting ? h('p', null, serverText(a.waiting)) : null,
    a.deployUat ? h('p', null, tr('สั่ง deploy ขึ้น UAT หลัง merge ด้วย')) : null,
    buttons.includes('approve') ? h('label', { class: 'uatPick' }, uat, tr('หลัง merge ให้ deploy ขึ้น UAT ด้วย')) : null,
    refuse ? why : null,
    buttons.length ? h('div', { class: 'actionBtns' },
      buttons.includes('approve') ? h('button', { type: 'button', class: 'pri', onclick: () => answer('/approve', { commit: a.commit, uat: uat.checked }) }, tr('อนุมัติ MR')) : null,
      refuse ? h('button', { type: 'button', class: 'warn', onclick: () => {
        if (!why.value.trim()) { why.focus(); toast(tr('ใส่เหตุผลก่อน'), true); return }
        answer('/reject', { reason: why.value.trim() })
      } }, refuse === 'close' ? tr('ปิดรายการ') : tr('ไม่อนุมัติ')) : null,
      buttons.includes('retry') ? h('button', { type: 'button', class: 'ghost', onclick: async () => {
        if (!await confirmBox(tr('ส่งคำสั่งอีกครั้ง?'), tr('admin session อาจได้รับคำสั่งเดิมไปแล้ว คำสั่งรอบใหม่จะบอกให้ตรวจ branch, MR และการ merge ที่มีอยู่ก่อนทำ'), a.project + ' · ' + a.branch + ' · ' + a.commit, tr('ส่งอีกครั้ง'))) return
        answer('/retry', {})
      } }, tr('ส่งอีกครั้ง')) : null) : null)
  return card
}
// what an answered review says about its merge request
function decisionNote (res) {
  const a = res && res.adminAction
  if (!a) return ''
  return a.id ? tr('สร้างรายการรออนุมัติ MR แล้ว') : tr('review ผ่านแล้ว แต่ไม่มีรายการ MR: ') + serverText(a.reason)
}
async function refreshTasks () {
  if (!st.token || isUser()) return
  try {
    await fetchTasks()
    st.taskDetailFor = ''
    if (st.snap) render()
  } catch (e) { /* keep last known */ }
}
async function refreshPM () {
  if (!st.token || isUser()) return
  try {
    await fetchPM()
    if (st.snap) render()
  } catch (e) { /* keep last known */ }
}
async function refreshPolicy () {
  if (!st.token || isUser()) return
  try {
    await fetchPolicy()
    if (st.snap && !st.sel && !st.filter) renderInspector()
  } catch (e) { /* keep last known */ }
}

function renderConn () {
  const c = $('conn')
  const fresh = streamUp() || (st.lastOk && Date.now() - st.lastOk < staleMs)
  $('stage').classList.toggle('stale', !fresh)
  // only polling: no stream (none tried, or one has failed). A first attempt
  // still connecting counts as live, so a page load does not flash the mark.
  const polling = fresh && !streamUp() && (!st.ev || st.ev.fails > 0)
  if (fresh && polling) {
    c.className = 'conn ok poll'
    c.textContent = tr('ไม่สด · อัปเดตทุก 4 วิ')
    c.title = tr('การอัปเดตสดเชื่อมต่อไม่ได้ หน้านี้ดึงข้อมูลเองเป็นระยะแทน · ล่าสุด ') + fmtTime(st.snap && st.snap.generatedAt)
  } else if (fresh) {
    // Connected is the uninteresting case, and the clock next to it repeated
    // the one on the phase chip just below. A green dot is the whole message;
    // the exact time stays in the title for anyone who wants it.
    c.className = 'conn ok live'
    c.textContent = ''
    c.title = tr('สด · ') + fmtTime(st.snap && st.snap.generatedAt)
  } else {
    c.className = 'conn bad'
    c.title = ''
    c.textContent = st.lastOk ? tr('ขาดการเชื่อมต่อ · ข้อมูลล่าสุด ') + fmtTime(new Date(st.lastOk).toISOString()) : tr('ยังเชื่อมต่อไม่ได้')
  }
  const b = $('banner')
  if (!fresh && st.lastOk) {
    b.hidden = false
    b.className = 'banner bad'
    b.textContent = tr('ขาดการเชื่อมต่อกับบริการ — ภาพด้านล่างเป็นข้อมูลเก่า ไม่ใช่สถานะปัจจุบัน')
  } else if (st.snap) {
    renderBanner()
  }
}

// The quota pill warns, then goes: its ✕, or by itself after QUOTA_PILL_MS.
// It stays gone until the level changes (owner, 2026-12-09); the top bar's
// Quota badge is the number that is always there.
const QUOTA_PILL_MS = 8000
const quotaSeenKey = 'aiagentQuotaSeen'
// A new mode (critical → reserve) or a new window (a reset) is a new warning;
// a few more percent at the same mode is not.
function quotaLevel (q) {
  return [q.providerId, q.windowMinutes || 0, q.mode, String(q.resetsAt || '').slice(0, 13)].join('|')
}
function quotaSeen (level) {
  try { localStorage.setItem(quotaSeenKey, level) } catch (e) { /* hidden for this page at least */ }
  clearTimeout(st.quotaPillTimer)
  st.quotaPillTimer = null
  st.quotaPillHidden = level
  if (st.snap) renderBanner()
}

function renderBanner () {
  const b = $('banner')
  const q = (st.snap.quotas || []).filter(x => x.confidence === 'actual')
  // From critical (30% or less left) only, and as a slim pill: a full-width bar
  // at eco (69% used) cost the conversation a row. Below that the top bar's
  // Quota badge carries the number (owner, 2026-12-09).
  const worst = q.find(x => x.mode === 'reserve') || q.find(x => x.mode === 'critical')
  const level = worst ? quotaLevel(worst) : ''
  let seen = st.quotaPillHidden || ''
  try { seen = localStorage.getItem(quotaSeenKey) || seen } catch (e) { /* the page's own memory */ }
  const warn = (st.snap.warnings || [])[0]
  if (worst && level !== seen) {
    b.hidden = false
    b.className = 'banner quotaPill ' + worst.mode
    b.replaceChildren(
      h('span', null, providerName[worst.providerId] + tr(' ใช้ไป ') + Math.round(worst.usedPercent) + '%' + (worst.windowMinutes ? ' (' + windowName(worst.windowMinutes) + ')' : '') + (worst.resetsAt ? tr(' · รีเซ็ต ') + new Date(worst.resetsAt).toLocaleString(localeTag(), { dateStyle: 'short', timeStyle: 'short' }) : '')),
      h('button', { type: 'button', class: 'ghost quotaClose', title: tr('ปิด'), 'aria-label': tr('ปิด'), onclick: () => quotaSeen(level) }, '✕'))
    if (st.quotaPillFor !== level) {
      st.quotaPillFor = level
      clearTimeout(st.quotaPillTimer)
      st.quotaPillTimer = setTimeout(() => quotaSeen(level), QUOTA_PILL_MS)
    }
  } else if (warn) {
    b.hidden = false
    b.className = 'banner'
    b.textContent = warn
  } else {
    b.hidden = true
  }
}

// ---------- render ----------
function render () {
  const snap = st.snap
  // rule change requests waiting for an admin (userrules.go)
  $('rulesDot').hidden = !(snap.ruleRequests > 0)
  renderRoomChip()
  // The machine name may shrink to "S…" (its tooltip has it whole); the
  // version is a chip of its own that never does (owner, 2026-12-09).
  const hostKey = (snap.host || '') + '|' + (snap.version || '')
  if ($('host').dataset.key !== hostKey) {
    $('host').dataset.key = hostKey
    $('host').replaceChildren(
      h('span', { class: 'hostName', title: snap.host || '' }, snap.host || ''),
      snap.version ? h('span', { class: 'verChip' }, 'v' + snap.version) : '')
  }
  const live = snap.sessions.filter(x => x.live)
  const reach = live.filter(x => x.dispatchVia).length
  const hs = st.house ? { name: tr('บ้าน Agent'), sub: live.length + tr(' agent บนเครื่องนี้') } : null
  const rf = hs && st.roomFocus && roomTitle[st.roomFocus]
  $('stageTitle').textContent = rf ? hs.name + ' · ' + rf : hs ? hs.name : tr('หมู่บ้าน Agent')
  applyPhase()
  $('stageBack').hidden = !hs
  $('stageSub').textContent = rf
    ? tr('จอมอนิเตอร์ห้อง · ข้อความล่าสุดของ agent ในห้องนี้ · คลิก agent เพื่อเปิดแชต · Esc/← กลับ')
    : hs
    ? hs.sub + tr(' · คลิกห้องเพื่อซูม · คลิก agent เพื่อดูบทสนทนา · อัปเดต ') + ago(snap.generatedAt)
    : live.length + ' agent · ' + taskSummary() + reach + tr(' รับข้อความจากเว็บได้ (● เขียว) · ') + snap.summary.needsInput + tr(' รอคุณตอบ · คลิกบ้านเพื่อเข้าไปดู')
  applyWeather()
  checkLaunches()
  renderEnergy()
  renderStats()
  renderComposerTargets()
  renderNavBadges()
  if (st.view === 'map') renderMap()
  else if (st.view === 'tasks') renderTasks()
  else if (st.view === 'dash') renderDash()
  else if (st.view === 'pm') renderPM()
  else if (st.view === 'review') renderTaskReview()
  else renderList()
  renderTaskStrip()
  renderInspector()
  followTick()
}

// The header's quota chips: one per CLI with an actual reading (Claude, Codex,
// Gemini), the higher of its 5-hour and 7-day share used. The colour follows the
// token-budget thresholds (internal/world/quotafeed.go budgetMode): careful from
// 70% of 5h or 75% of 7d, tight from 85% / 88%, and 95% reads as tight too.
const QUOTA_CLI = { anthropic: 'claude', openai: 'codex', google: 'agy' }
const QUOTA_CLI_ORDER = ['anthropic', 'openai', 'google']
const quotaCliName = { claude: 'Claude', codex: 'Codex', agy: 'Gemini' }
const quotaCliShort = { claude: 'Cl', codex: 'Cx', agy: 'Gm' }

function quotaWindowKind (minutes) {
  return minutes >= 1440 ? '7d' : '5h'
}

function quotaWindowLevel (pct, kind) {
  if (pct >= 95 || pct >= (kind === '7d' ? 88 : 85)) return 'tight'
  if (pct >= (kind === '7d' ? 75 : 70)) return 'careful'
  return 'normal'
}

// quotaCliChips: [{ cli, providerId, pct, level, windows: [{ label, pct, level, resetsAt }] }],
// in the order claude, codex, agy. Only readings with confidence "actual" count.
function quotaCliChips (quotas) {
  const rank = { normal: 0, careful: 1, tight: 2 }
  const out = []
  for (const pid of QUOTA_CLI_ORDER) {
    const ws = (quotas || []).filter(q => q && q.providerId === pid && q.confidence === 'actual' && q.usedPercent != null)
      .map(q => {
        const label = quotaWindowKind(q.windowMinutes || 0)
        const pct = Math.round(q.usedPercent)
        return { label, pct, level: quotaWindowLevel(pct, label), resetsAt: q.resetsAt || '', minutes: q.windowMinutes || 0 }
      })
      .sort((a, b) => a.minutes - b.minutes)
    if (!ws.length) continue
    out.push({
      cli: QUOTA_CLI[pid],
      providerId: pid,
      pct: Math.max(...ws.map(w => w.pct)),
      level: ws.reduce((l, w) => rank[w.level] > rank[l] ? w.level : l, 'normal'),
      windows: ws.map(w => ({ label: w.label, pct: w.pct, level: w.level, resetsAt: w.resetsAt }))
    })
  }
  return out
}

function quotaResetText (iso) {
  return iso ? new Date(iso).toLocaleString(localeTag(), { dateStyle: 'short', timeStyle: 'short' }) : ''
}

// One chip per CLI so the header says which plan is running low; the rows with
// both windows and their reset times are behind a click (and in the tooltip).
// On a narrow header the chips collapse into one summary chip (CSS).
function renderEnergy () {
  const box = $('energy')
  const byProv = {}
  for (const q of st.snap.quotas) (byProv[q.providerId] = byProv[q.providerId] || []).push(q)
  const chips = quotaCliChips(st.snap.quotas)
  const rank = { normal: 0, careful: 1, tight: 2 }
  const worst = chips.reduce((l, c) => rank[c.level] > rank[l] ? c.level : l, chips.length ? 'normal' : 'guarded')
  const top = chips.length ? Math.max(...chips.map(c => c.pct)) : null
  const rows = ['anthropic', 'openai'].filter(x => byProv[x]).concat(Object.keys(byProv).filter(x => x !== 'anthropic' && x !== 'openai')).map(pid =>
    h('div', { class: 'qRow' }, h('b', null, providerName[pid] || pid),
      ...byProv[pid].map(q => h('span', { class: 'pill ' + (q.confidence === 'actual' ? q.mode : 'guarded'), title: q.confidence === 'actual' ? q.source : tr('ยังไม่มีค่าโควต้าของบัญชีนี้') }, h('i'),
        (q.windowMinutes ? windowName(q.windowMinutes) + ' ' : '') + (q.confidence === 'actual' ? Math.round(q.usedPercent) + '%' : q.confidence === 'stale' ? tr('รีเซ็ตแล้ว') : tr('ไม่ทราบ')),
        q.confidence === 'actual' && q.resetsAt ? h('small', null, tr(' · รีเซ็ต ') + quotaResetText(q.resetsAt)) : null))))
  const open = box.classList.contains('open')
  const pop = h('div', { class: 'qPop' }, ...rows, h('p', { class: 'note' }, tr('ตัวเลขคือส่วนที่ใช้ไป ป้ายแสดงค่าที่สูงสุด')))
  pop.hidden = !open
  // fixed, placed under the chips: the header clips what overflows it
  const at = box.getBoundingClientRect()
  pop.style.top = Math.round(at.bottom + 8) + 'px'
  pop.style.right = Math.max(8, Math.round(window.innerWidth - at.right)) + 'px'
  const toggle = e => { e.stopPropagation(); box.classList.toggle('open'); renderEnergy() }
  const tip = c => (providerName[c.providerId] || c.cli) + ' · ' + c.windows.map(w => windowName(w.label === '7d' ? 10080 : 300) + ' ' + w.pct + '%' + (w.resetsAt ? tr(' · รีเซ็ต ') + quotaResetText(w.resetsAt) : '')).join(' | ')
  box.replaceChildren(
    ...chips.map(c => h('button', { type: 'button', class: 'pill qBadge qCli ' + c.level, 'aria-expanded': String(open), title: tip(c), onclick: toggle },
      icon('quota-s'), h('span', { class: 'qName' }, quotaCliName[c.cli]), h('span', { class: 'qInit' }, quotaCliShort[c.cli]), h('b', null, c.pct + '%'))),
    h('button', { type: 'button', class: 'pill qBadge qSum ' + worst + (chips.length ? '' : ' only'), 'aria-expanded': String(open), title: tr('ดู quota ของแต่ละเจ้า'), onclick: toggle },
      icon('quota-s'), h('span', { class: 'qName' }, 'Quota '), h('b', null, top == null ? tr('ไม่ทราบ') : top + '%')),
    ...[tokenChipNode()].filter(Boolean),
    pop)
  pollTokenChip()
}

// The header's token chip: tokens used today (input + output), admin only.
// GET /usage is an admin route, so a 403 hides the chip for good. At most one
// fetch a minute; a failed fetch keeps the last text.
const tokenChip = { at: 0, loading: false, denied: false, text: '' }

function tokenChipText (data) {
  return data && data.totals ? tokenText(tokensOf(data.totals)) : ''
}

function pollTokenChip () {
  if (isUser() || tokenChip.denied || tokenChip.loading) return
  if (tokenChip.at && Date.now() - tokenChip.at < usageTtlMs) return
  tokenChip.loading = true
  api('/usage?days=1').then(
    data => { tokenChip.text = tokenChipText(data) },
    e => { if (e && e.status === 403) tokenChip.denied = true }
  ).then(() => { tokenChip.loading = false; tokenChip.at = Date.now(); renderEnergy() })
}

function tokenChipNode () {
  if (isUser() || tokenChip.denied || !tokenChip.text) return null
  return h('button', { type: 'button', class: 'pill tokChip', title: tr('token ที่ใช้วันนี้ (เข้า+ออก) — กดเพื่อดูรายละเอียด'), onclick: e => { e.stopPropagation(); openTokenPanel() } },
    h('i'), tokenChip.text + ' tok')
}

// openTokenPanel: the overview panel, where the Token use section is
function openTokenPanel () {
  if (st.view === 'pm' || st.view === 'review' || st.view === 'tasks') goView('list')
  st.sel = null
  st.filter = null
  st.inspKey = ''
  st.blockReason = ''
  st.chat = null
  usageDays = 1
  if (isPhone()) openPanelSheet()
  render()
}
document.addEventListener('click', e => {
  const b = $('energy')
  if (b.classList.contains('open') && !b.contains(e.target)) { b.classList.remove('open'); if (st.snap) renderEnergy() }
})
function windowName (m) {
  if (m >= 10080) return tr('รายสัปดาห์')
  if (m >= 1440) return Math.round(m / 1440) + tr(' วัน')
  return Math.round(m / 60) + tr(' ชม.')
}

function renderStats () {
  const sm = st.snap.summary
  const items = [
    ['running', sm.running, tr('กำลังทำงาน'), ''],
    ['needsInput', sm.needsInput, tr('รอคุณตอบ'), sm.needsInput ? 'warn' : ''],
    ['rest', sm.idle + sm.completed, tr('ว่าง / เสร็จแล้ว'), ''],
    ['runsDone', sm.runsDoneToday, tr('งานเสร็จวันนี้ (agcmd)'), ''],
    ['waitingApproval', sm.waitingApproval, tr('รอตัดสินใจ'), sm.waitingApproval ? 'warn' : ''],
    ['lost', sm.lost, tr('ขาดการเชื่อมต่อ'), sm.lost ? 'bad' : '']
  ]
  $('stats').replaceChildren(...items.map(([key, n, l, c]) => h('button', { type: 'button', class: 'stat ' + c + (st.filter === key && !st.sel ? ' on' : ''), onclick: () => openFilter(key), 'aria-label': l + ' ' + n + tr(' — ดูรายการ') }, h('b', null, n), h('span', null, l))))
}

function openFilter (key) {
  st.filter = key
  st.sel = null
  st.inspKey = ''
  render()
}

const filterTitle = { running: tr('กำลังทำงาน'), needsInput: tr('รอคุณตอบ'), rest: tr('ว่าง / เสร็จแล้ว'), runsDone: tr('งาน agcmd เสร็จวันนี้'), waitingApproval: tr('รอตัดสินใจ (agcmd)'), lost: tr('ขาดการเชื่อมต่อ') }


function filterPanel (key) {
  const snap = st.snap
  const since = new Date()
  since.setHours(0, 0, 0, 0)
  let cards = []
  if (key === 'running' || key === 'needsInput' || key === 'rest') {
    const want = key === 'rest' ? ['idle', 'completed'] : [key]
    // a sleeping (resumable) agent is idle, so it belongs in the rest group
    cards = snap.sessions.filter(x => (x.live && want.includes(x.status)) || (key === 'rest' && resumable(x))).map(sess => {
      const ex = h('div', { class: 'excerpt', 'data-sid': sess.sessionId }, key === 'needsInput' ? tr('กำลังโหลดข้อความล่าสุด…') : (sess.title || ''))
      return h('div', { class: 'card ' + (key === 'needsInput' ? 'warn' : ''), tabindex: 0, onclick: () => { st.tab = 'chat'; flyTo('session', sess.sessionId) }, onkeydown: e => { if (e.key === 'Enter') { st.tab = 'chat'; flyTo('session', sess.sessionId) } } },
        h('b', null, nameOf(sess)),
        h('small', null, (sess.repoId || '—') + ' · ' + stateText(sess) + ' · ' + ago(sess.lastEventAt) + (sess.messageVia ? tr(' · ตอบจากเว็บได้') : tr(' · ดูได้อย่างเดียว'))),
        ex)
    })
  } else {
    const runs = snap.runs.filter(r => key === 'lost' ? r.lost : key === 'waitingApproval' ? r.status === 'WAITING_DECISION' : (['DONE', 'READY'].includes(r.status) && new Date(r.updatedAt) >= since))
    cards = runs.map(run => h('div', { class: 'card', tabindex: 0, onclick: () => select('run', run.id) }, h('b', null, run.id + ' · ' + run.workspace), h('small', null, (runLabel[run.status] || run.status) + ' · ' + ago(run.updatedAt)), h('div', { class: 'excerpt' }, run.task.slice(0, 160))))
  }
  if (key === 'needsInput') loadExcerpts()
  return [
    h('button', { type: 'button', class: 'ghost', onclick: () => { st.filter = null; render() } }, tr('← ภาพรวม')),
    h('h2', null, filterTitle[key] + ' (' + cards.length + ')'),
    cards.length ? cards : h('p', { class: 'note' }, tr('ไม่มีรายการ')),
    key === 'needsInput' ? h('p', { class: 'note' }, tr('คลิกรายการเพื่อเปิดบทสนทนาแล้วพิมพ์ตอบได้ทันที')) : null
  ]
}

async function loadExcerpts () {
  for (const sess of st.snap.sessions.filter(x => x.live && x.status === 'needsInput')) {
    try {
      const res = await api('/sessions/' + encodeURIComponent(sess.sessionId) + '/messages?limit=4')
      const last = (res.messages || []).filter(m => m.role === 'assistant').pop()
      const el = document.querySelector('.excerpt[data-sid="' + sess.sessionId + '"]')
      if (el) el.textContent = last ? last.text.slice(0, 220) : tr('ไม่มีข้อความ')
    } catch (e) { /* keep placeholder */ }
  }
}

function renderComposerTargets () {
  const sel = $('askWs')
  const cur = st.target !== undefined ? st.target : sel.value
  sel.replaceChildren()
  const ready = st.snap.workspaces.filter(w => w.agentReady)
  // Sessions the web can already type to directly — a background session the
  // service relays through `claude attach`. They were left out of this list,
  // so with no tmux workspace configured the composer said "no agent ready"
  // while two agents were in fact reachable; the only way to reach them was to
  // click the character first, which is not where the composer sends you.
  const live = (st.snap.sessions || []).filter(canMessage)
  sel.append(h('option', { value: '' }, ready.length || live.length ? tr('— เลือกปลายทาง —') : tr('ไม่มี agent พร้อมรับงาน')))
  // The PM is a target like the others, and the only one that reaches no agent.
  if (st.pm) sel.append(h('option', { value: 'pm' }, tr('PM กลาง · วางแผนงาน (ยังไม่ส่งให้ agent)')))
  if (live.length) {
    const g = h('optgroup', { label: tr('agent ที่กำลังทำงาน') })
    for (const x of live) {
      g.append(h('option', { value: 'session:' + x.sessionId }, x.displayName + ' · ' + routeName(x)))
    }
    sel.append(g)
  }
  const usable = isUser() ? [] : st.snap.workspaces.filter(w => w.dirExists)
  if (usable.length) {
    const g = h('optgroup', { label: 'workspace (agcmd)' })
    for (const w of usable) {
      const label = w.name + (w.agentReady ? ' · ' + w.agentCommand + ' (tmux ' + w.tmuxSession + ')' : w.tmuxAlive ? tr(' · ไม่มี agent (shell)') : tr(' · ปิดอยู่'))
      g.append(h('option', { value: w.name, disabled: !w.agentReady }, label))
    }
    sel.append(g)
  }
  const pg = h('optgroup', { label: tr('ส่งตาม provider (งานใหม่)') })
  for (const [id, label] of [['auto', tr('อัตโนมัติ · agent ที่เหลือ quota มากกว่า')], ['claude', 'Claude'], ['codex', 'Codex'], ['gemini', 'Gemini']]) {
    pg.append(h('option', { value: 'provider:' + id }, label))
  }
  if (!isUser()) sel.append(pg)
  // never pick a target for the operator: only an explicit choice or the
  // selected agent's own workspace
  const stillThere = cur && ((cur === 'pm' && st.pm) || cur.startsWith('provider:') || ready.some(w => w.name === cur) || live.some(x => 'session:' + x.sessionId === cur))
  // a user has one room, so their only agent is the obvious target
  // reading someone else's room: typing is off, so nothing meant for them
  // lands in the user's own agent
  const look = isUser() && st.sel && st.sel.kind === 'session' && allSessions().find(x => x.sessionId === st.sel.id && !canMessage(x))
  $('askText').disabled = sel.disabled = $('askClip').disabled = !!look
  sel.value = look ? '' : stillThere ? cur : isUser() && live.length === 1 ? 'session:' + live[0].sessionId : ''
  updateComposerHint()
}

function composerSession () {
  if (!st.sel || st.sel.kind !== 'session' || !st.snap) return null
  const sess = allSessions().find(x => x.sessionId === st.sel.id)
  return sess && canMessage(sess) ? sess : null
}

// Placeholders are written for a desktop composer. On a phone the textarea is
// one line tall, so a 44-character hint wraps and the second line is cut off
// inside the box — which is what "the chat box overflows" looks like. Each
// hint gets a short form for narrow screens.
const hint = (long, short) => (isPhone() ? short : long)

function updateComposerHint () {
  const sess = composerSession()
  if (isPhone()) drawSheetComposer()
  if (!sess) st.suggest = []
  setTimeout(drawSuggest, 0)
  const chip = $('askTarget')
  $('askWs').hidden = !!sess
  $('askMode').hidden = isUser() || !!sess
  chip.hidden = !sess
  if (sess) {
    chip.replaceChildren(h('span', null, tr('ส่งถึง: ') + sess.displayName), h('small', null, routeName(sess)), h('button', { type: 'button', class: 'ghost', title: tr('เปลี่ยนเป็นส่งตาม workspace'), onclick: () => { back() } }, '×'))
    // a finished session has no live route yet: say the send resumes it first
    $('askText').placeholder = !sess.live ? hint(tr('ส่งแล้วจะเปิด session นี้ต่อ (Resume) ก่อน แล้วส่งงานให้'), tr('ส่งแล้วจะเปิดต่อก่อน…')) : tr('พิมพ์ถึง ') + sess.displayName +
      hint(tr('… (Enter ส่ง · Shift+Enter ขึ้นบรรทัด · วาง/ลากรูปได้)'), '…')
    $('askGo').disabled = sendingIn.has($('askText'))
    return
  }
  const rf = st.sel && st.sel.kind === 'session' && st.snap && allSessions().find(x => x.sessionId === st.sel.id)
  if (resumeFirst(rf)) {
    // pinned by the admin: a message never wakes it, so one prominent Resume;
    // once it runs, the composer above takes the work
    const busy = st.resuming === rf.sessionId
    $('askWs').hidden = true
    $('askMode').hidden = true
    chip.hidden = false
    chip.replaceChildren(h('span', null, tr('ส่งถึง: ') + rf.displayName),
      h('button', { type: 'button', class: 'pri', disabled: busy, onclick: () => resumeToSend(rf) }, busy ? tr('กำลังเปิดต่อ…') : tr('เปิดต่อเพื่อส่งงาน')),
      h('button', { type: 'button', class: 'ghost', title: tr('เปลี่ยนเป็นส่งตาม workspace'), onclick: () => { back() } }, '×'))
    $('askText').placeholder = hint(tr('session นี้จบแล้ว — กด "เปิดต่อเพื่อส่งงาน" ก่อน แล้วพิมพ์งานได้เลย'), tr('กด เปิดต่อ ก่อน'))
    $('askGo').disabled = true
    return
  }
  const ws = $('askWs').value
  const picked = targetSession(ws)
  const w = ws && st.snap && st.snap.workspaces.find(x => x.name === ws)
  const input = $('askText')
  if (st.blockReason) {
    input.placeholder = hint(st.blockReason, tr('ส่งจากเว็บไม่ได้'))
  } else if (picked) {
    input.placeholder = tr('พิมพ์ถึง ') + picked.displayName +
      hint(tr('… (Enter ส่ง · Shift+Enter ขึ้นบรรทัด)'), '…')
  } else if (ws === 'pm') {
    input.placeholder = hint(tr('เล่าให้ PM ฟังว่าอยากได้อะไร… (Enter ส่ง)'), tr('บอก PM…'))
  } else if (ws.startsWith('provider:')) {
    input.placeholder = hint(tr('งานใหม่ให้ agent ที่ว่าง…'), '…')
  } else if (w) {
    input.placeholder = tr('ส่งถึง ') + w.name +
      hint(' (' + w.agentCommand + tr(' ใน tmux ') + w.tmuxSession + ')…', '…')
  } else {
    input.placeholder = hint(tr('เลือกปลายทางก่อน หรือคลิกตัวละครที่รับงานได้'), tr('เลือกปลายทางก่อน'))
  }
  // A mission is an agcmd run and needs a workspace; a session can only be
  // messaged, so hide the mode picker rather than offer a choice that fails.
  // A provider target is routed only as a new job, so it has no choice either.
  $('askMode').hidden = isUser() || !!picked || ws === 'pm' || ws.startsWith('provider:')
  // A provider target and the PM are sendable too. Send used to be disabled
  // for "by provider", which left a phone — no Enter-to-send — unable to use it.
  $('askGo').disabled = sendingIn.has($('askText')) || (!w && !picked && ws !== 'pm' && !ws.startsWith('provider:'))
}

// targetSession resolves a "session:<id>" value from the target picker.
function targetSession (value) {
  if (!value || !value.startsWith('session:') || !st.snap) return null
  const id = value.slice('session:'.length)
  const x = (st.snap.sessions || []).find(y => y.sessionId === id)
  return x && canMessage(x) ? x : null
}

// ---------- world: village of houses + house interiors (HTML scenes) ----------
// Scenes are fixed-size boards built from the image assets and scaled to the
// stage. Agents are persistent actors: on entering a house they are already
// at their places; they only walk when something changes while you watch.

const A = name => '/aiagent/assets/' + name + '.png'
const ns2 = 'http://www.w3.org/2000/svg'

function hash (s) {
  let x = 0
  for (let i = 0; i < s.length; i++) x = (x * 31 + s.charCodeAt(i)) >>> 0
  return x
}

function img (name, x, y, w, extra) {
  const e = document.createElement('img')
  e.src = A(name)
  e.alt = ''
  e.draggable = false
  e.className = 'sprite' + (extra && extra.cls ? ' ' + extra.cls : '')
  e.style.left = x + 'px'
  e.style.top = y + 'px'
  e.style.width = w + 'px'
  if (extra && extra.z !== undefined) e.style.zIndex = extra.z
  if (extra && extra.flip) e.style.transform = 'scaleX(-1)'
  return e
}

function box (cls, x, y, w, hgt) {
  const e = document.createElement('div')
  e.className = cls
  e.style.left = x + 'px'
  e.style.top = y + 'px'
  if (w) e.style.width = w + 'px'
  if (hgt) e.style.height = hgt + 'px'
  return e
}

// The village is one house. Sessions come and go and there is no limit on how
// many there are, so dividing five painted buildings between them never held —
// the list view is where you pick one agent out of many. Here the whole place
// is entered at once and everyone is inside, standing in the room that matches
// what they are doing.
const HOUSE = 'village'
// the lit plaza at the middle of the painting, which is what you click
const ENTRANCE = { x: 560, y: 300, w: 520, h: 340 }

const roomOfActivity = {
  codeEdit: 'code', testRun: 'test', deploy: 'deploy', command: 'ops', research: 'library', planning: 'plan', unknown: 'plan', idle: 'lounge'
}
const earColors = ['#F26D7D', '#6C8CF5', '#9B7BE0', '#F2A65A', '#3FC1C9', '#F08CC0', '#7BC96F', '#E8C547']

// Everyone live on this box, plus the sub-agents they spawned and the agcmd
// runs waiting on you.
function actorsFor () {
  const out = []
  for (const sess of st.snap.sessions) {
    if (!usable(sess)) continue
    const s2 = sess.status
    // a resumable session is asleep in the lounge: the server wakes it on a message
    const asleep = resumable(sess)
    const waiting = !asleep && s2 === 'needsInput'
    const resting = asleep || s2 === 'idle' || s2 === 'completed'
    const ci = asleep ? null : (sess.watches || []).find(w => w.ci)
    const rev = asleep ? 0 : openReviewsOf(sess.sessionId).length
    const room = waiting ? 'approval' : (resting && ci) ? 'deploy' : (resting && rev) ? 'test' : resting ? 'lounge' : (roomOfActivity[sess.activityType] || 'plan')
    out.push({
      kind: 'session',
      id: sess.sessionId,
      room,
      runtime: sess.runtimeType,
      mood: waiting ? 'ask' : (resting && ci) ? 'work' : (resting && rev) ? 'ask' : resting ? 'sleep' : 'work',
      label: waiting ? tr('รอคุณตอบ') : (resting && ci) ? tr('รอ CI: ') + ci.label : (resting && rev) ? tr('รอคุณตรวจงาน (') + rev + ')' : asleep ? tr('พัก') : s2 === 'completed' ? tr('เสร็จแล้ว') : resting ? tr('ว่าง') : activityLabel[sess.activityType],
      watches: sess.watches || [],
      name: (sess.dispatchVia ? '@' + sess.dispatchVia + ' ' : '') + nameOf(sess) + (subTally(sess).running ? ' +' + subTally(sess).running : ''),
      canTake: canMessage(sess)
    })
    // a sub-agent is never an agent of its own (owner, 2026-12-06): it is
    // counted on its main agent and listed in the main agent's panel
  }
  for (const run of st.snap.runs) {
    if (run.status === 'WAITING_DECISION') out.push({ kind: 'run', id: run.id, room: 'approval', runtime: 'claudeCode', mood: 'ask', label: tr('รอคุณตัดสินใจ'), name: run.id })
    else if (run.lost) out.push({ kind: 'run', id: run.id, room: 'ops', runtime: 'claudeCode', mood: 'lost', label: tr('ขาดการเชื่อมต่อ'), name: run.id })
  }
  return out
}

// ----- scenes -----
const VW = 1660
const VH = 940

function sceneBoard (w, hgt, cls) {
  const v = $('village')
  v.replaceChildren()
  const board = box('board ' + cls, 0, 0, w, hgt)
  v.append(board)
  st.board = { el: board, w, h: hgt }
  applyZoom()
  return board
}

// On a phone the whole village fits the width at about a quarter size, too
// small to see who is who, so it opens at 2x and the child pans across it.
function zoomLevel () { return st.zoom ?? (isPhone() ? 2 : 1) }

function applyZoom () {
  const v = $('village')
  const b = st.board
  if (!b || !b.el.isConnected) return
  const inRoom = st.house && st.roomFocus
  // On a desktop nothing scrolls under the composer, so a room must fit both
  // ways or its floor is cut off; a phone pans, so there it fills the width.
  // The heading's height varies (chips, wrapping), so the scene starts below it.
  if (window.matchMedia('(min-width: 901px)').matches) {
    const head = document.querySelector('.stageHead')
    v.style.top = head.offsetTop + head.offsetHeight + 8 + 'px'
  } else v.style.top = ''
  const fit = (inRoom && isPhone() ? v.clientWidth / b.w : Math.min(v.clientWidth / b.w, v.clientHeight / b.h)) || 1
  const zl = zoomLevel()
  const z = fit * zl
  b.el.style.transform = 'translate(' + Math.max(0, (v.clientWidth - b.w * z) / 2) + 'px,' + Math.max(0, (v.clientHeight - b.h * z) / 2) + 'px) scale(' + z + ')'
  v.classList.toggle('zoomed', zl > 1)
  if (zl > 1 && st.zoomShown !== zl) {
    st.zoomShown = zl
    v.scrollLeft = Math.max(0, (b.w * z - v.clientWidth) / 2)
    v.scrollTop = Math.max(0, (b.h * z - v.clientHeight) / 2)
  }
  $('zoomVal').textContent = Math.round(zl * 100) + '%'
}

function renderMap () {
  if (st.house && st.roomFocus) renderRoomFocus()
  else if (st.house) renderInterior()
  else renderVillage()
}

function renderVillage () {
  const list = actorsFor()
  const sig = list.map(a => a.mood + a.room).join(',') + '|' + entranceTaskPills().map(p => p && p.textContent).join('|')
  if (st.drawn === 'village' && st.villageSig === sig) return
  st.villageSig = sig
  // the scenery is drawn once; a status change only redraws the entrance
  if (st.drawn === 'village' && st.vBoard && st.vBoard.isConnected) {
    for (const el of st.vBoard.querySelectorAll('.houseHit')) el.remove()
    drawVillageEntrance(st.vBoard, list)
    return
  }
  st.drawn = 'village'
  st.actors = {}
  const b = sceneBoard(VW, VH, 'village')
  st.vBoard = b
  drawVillageScenery(b)
  drawVillageEntrance(b, list)
}

function drawVillageScenery (b) {
  let seed = 11
  // The painted village floor. It replaces the SVG island and the CSS sky —
  // both are still drawn below for the pieces that move (stars, clouds,
  // petals, fireflies, the weather tint), but the ground is art now, so the
  // island and its pastel grass are skipped when the background is present.
  const bg = document.createElement('img')
  bg.src = A2('bg-village.jpg')
  bg.alt = ''
  bg.className = 'villageBg'
  b.append(bg)
  b.classList.add('painted')
  b.append(box('weatherFx', 0, 0, VW, VH))
  const fx = box('ambient', 0, 0, VW, VH)
  for (let i = 0; i < 16; i++) {
    const p = h('i', { class: 'petal' })
    p.style.left = Math.round((i * 97) % VW) + 'px'
    p.style.animationDelay = (-(i * 1.3) % 14).toFixed(1) + 's'
    p.style.animationDuration = (10 + (i % 5) * 1.7).toFixed(1) + 's'
    fx.append(p)
  }
  for (let i = 0; i < 14; i++) {
    const f = h('i', { class: 'firefly' })
    f.style.left = (180 + (i * 113) % 1300) + 'px'
    f.style.top = (380 + (i * 61) % 420) + 'px'
    f.style.animationDelay = (-(i * 0.9)).toFixed(1) + 's'
    fx.append(f)
  }
  b.append(fx)
  const rnd = () => { seed = (seed * 1103515245 + 12345) % 2147483648; return seed / 2147483648 }
  for (let i = 0; i < 80; i++) {
    const s = box('star', Math.round(rnd() * VW), Math.round(rnd() * 230), 0, 0)
    s.style.opacity = 0.25 + (i % 4) * 0.15
    b.append(s)
  }
  b.append(h('div', { class: 'sunmoon' }))
  // Daytime cartoon clouds over a painted night skyline read as grey smudges.
  if (!b.classList.contains('painted')) {
    b.append(img('cloud1', 40, 120, 170, { cls: 'drift' }), img('cloud2', 1440, 90, 150, { cls: 'drift slow' }), img('cloud1', 980, 40, 120, { cls: 'drift slow' }), img('cloud2', 330, 60, 110, { cls: 'drift' }))
  }
  // terraced island: shadow, two stone tiers with brick lines, grass top, plaza and paths
  const isl = document.createElementNS(ns2, 'svg')
  isl.setAttribute('viewBox', '0 0 ' + VW + ' ' + VH)
  isl.setAttribute('class', 'island')
  const top = 'M90 560 Q 70 380 300 300 L 700 215 Q 830 190 960 215 L 1360 300 Q 1600 380 1575 560 L 1560 650 Q 1520 820 1120 880 L 540 880 Q 140 820 105 650 Z'
  isl.innerHTML = '<defs>' +
    '<linearGradient id="gr2" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#9AD982"/><stop offset=".55" stop-color="#7CC56B"/><stop offset="1" stop-color="#66B05C"/></linearGradient>' +
    '<linearGradient id="st2" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#E9D6BE"/><stop offset="1" stop-color="#BFA58A"/></linearGradient>' +
    '<pattern id="brick" width="56" height="22" patternUnits="userSpaceOnUse"><path d="M0 11h56M28 0v11M0 11v11M56 11v11" stroke="#A88E74" stroke-width="2" fill="none" opacity=".55"/></pattern>' +
    '<radialGradient id="plaza" cx=".5" cy=".5" r=".5"><stop offset="0" stop-color="#FBF0E2"/><stop offset="1" stop-color="#EBD9C4"/></radialGradient></defs>' +
    '<ellipse cx="830" cy="905" rx="760" ry="40" fill="rgba(20,20,50,.35)"/>' +
    '<path transform="translate(0,58)" d="' + top + '" fill="url(#st2)"/><path transform="translate(0,58)" d="' + top + '" fill="url(#brick)"/>' +
    '<path transform="translate(0,30)" d="' + top + '" fill="#D9C2A6"/><path transform="translate(0,30)" d="' + top + '" fill="url(#brick)" opacity=".7"/>' +
    '<path d="' + top + '" fill="url(#gr2)"/>' +
    '<path d="' + top + '" fill="none" stroke="#F3E6D2" stroke-width="10" opacity=".9"/>' +
    '<g fill="#F1E3D1" stroke="#E2CDB4" stroke-width="3">' +
    '<path d="M330 470 Q 520 560 640 610 L 660 640 Q 520 600 300 500 Z"/>' +
    '<path d="M1330 470 Q 1140 560 1020 610 L 1000 640 Q 1140 600 1360 500 Z"/>' +
    '<path d="M300 690 Q 480 690 600 670 L 610 700 Q 470 720 300 720 Z"/>' +
    '<path d="M1360 690 Q 1180 690 1060 670 L 1050 700 Q 1190 720 1360 720 Z"/>' +
    '<path d="M790 480 L 870 480 L 880 540 L 780 540 Z"/>' +
    '<path d="M780 760 L 880 760 L 930 900 L 730 900 Z"/></g>' +
    '<ellipse cx="830" cy="650" rx="250" ry="118" fill="url(#plaza)" stroke="#E2CDB4" stroke-width="4"/>'
  // The island is the pastel ground. With a painted floor it is redundant,
  // and drawing it over the art would put a green hill on a neon plaza.
  if (!b.classList.contains('painted')) b.append(isl)
  // No prop sprites are placed on top. The map is a finished painting — its own
  // trees, lamps, railings, water and fountain — so the pastel set that used to
  // stand here was a second copy of everything, in the wrong style.
}

// ----- A1 weather follows the plan usage -----
function applyWeather () {
  const used = (st.snap.quotas || []).filter(q => q.confidence === 'actual' && q.usedPercent != null).map(q => q.usedPercent)
  const worst = used.length ? Math.max(...used) : -1
  const w = worst < 0 ? 'clear' : worst >= 85 ? 'storm' : worst >= 50 ? 'cloudy' : 'clear'
  document.body.dataset.weather = w
  const chip = $('phaseChip')
  if (chip && worst >= 0) chip.title = tr('อากาศตาม quota: ใช้ไปสูงสุด ') + Math.round(worst) + '% (' + ({ clear: tr('แดดใส'), cloudy: tr('เมฆมาก'), storm: tr('พายุ') })[w] + ')'
  if (chip && w !== 'clear' && !chip.textContent.includes(w === 'storm' ? '⛈' : '☁')) chip.textContent += w === 'storm' ? ' · ⛈' : ' · ☁'
}

// ----- A2 the Deploy rocket reacts to finished CI -----
function checkLaunches () {
  st.launched = st.launched || {}
  const fresh = []
  for (const sess of st.snap.sessions) {
    const ci = sess.lastCI
    if (!ci || ci.ok == null) continue
    const key = sess.sessionId + '|' + ci.eventAt
    if (st.launched[key]) continue
    st.launched[key] = true
    // only events from the last 2 minutes animate (not old ones on page load)
    if (st.launchReady && Date.now() - new Date(ci.eventAt).getTime() < 120000) fresh.push(Object.assign({ who: sess.displayName }, ci))
  }
  st.launchReady = true
  for (const ci of fresh) launch(ci)
}
function launch (ci) {
  toast((ci.ok ? tr('🚀 CI ผ่าน: ') : tr('💨 CI ไม่ผ่าน: ')) + ci.label + ' · ' + ci.who, !ci.ok)
  for (const r of document.querySelectorAll('.rocketItem')) {
    r.classList.remove('launch', 'fizzle')
    void r.offsetWidth
    r.classList.add(ci.ok ? 'launch' : 'fizzle')
    setTimeout(() => r.classList.remove('launch', 'fizzle'), 4200)
  }
  const dep = document.querySelector('.houseHit')
  if (dep && st.board) {
    const x = parseFloat(dep.style.left) + 140
    const y = parseFloat(dep.style.top) + 20
    const rk = img('rocket', x, y, 70, { cls: ci.ok ? 'villageRocket' : 'villageRocket fizzle' })
    st.board.el.append(rk)
    setTimeout(() => rk.remove(), 4300)
  }
}

function drawVillageEntrance (b, list) {
  const busy = list.filter(a => a.mood === 'work').length
  const ask = list.filter(a => a.mood === 'ask').length
  const g = box('houseHit', ENTRANCE.x, ENTRANCE.y, ENTRANCE.w, ENTRANCE.h)
  g.dataset.key = HOUSE
  g.style.zIndex = ENTRANCE.y + 200
  g.tabIndex = 0
  g.setAttribute('role', 'button')
  g.setAttribute('aria-label', tr('เข้าไปในบ้าน Agent') + ' — ' + list.length + ' agent')
  g.append(h('i', { class: 'houseLit' + (busy ? ' busy' : '') }))
  g.append(h('div', { class: 'hcard green' },
    h('div', { class: 'hicon' }, iconSvg('lounge')),
    h('div', { class: 'htext' },
      h('b', null, h('i', { class: 'dot' }), tr('บ้าน Agent') + ' · ' + list.length),
      h('span', null, tr('คลิกเพื่อเข้าไปดูทุกห้อง')),
      h('div', { class: 'hrow' },
        ask ? h('em', { class: 'pill ask' }, '⏸ ' + ask + tr(' รอคุณตอบ')) : '',
        busy ? h('em', { class: 'pill work' }, '✦ ' + busy + tr(' กำลังทำงาน')) : '',
        ...entranceTaskPills(),
        !ask && !busy ? h('em', { class: 'pill idle' }, list.length ? tr('ว่างทั้งหมด') : tr('ไม่มี agent')) : '')),
    h('span', { class: 'pin' })))
  const enter = () => {
    stopFollow()
    st.house = HOUSE; st.sel = null; st.inspKey = ''; render()
  }
  g.addEventListener('click', enter)
  g.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); enter() } })
  b.append(g)
}

// One glyph per room key, plus the three house markers on the map. These are
// paths and not PNGs on purpose (docs/REDESIGN_SPEC.md §2): the colour has to
// come from the room through currentColor, which a drawn icon cannot do.
//
// Each is a single path, stroke only, inside the 20x20 safe area of the 24x24
// box so it still reads at the 20px the workflow stepper draws it at.
const iconPaths = {
  plan: 'M8 4h8 M9 3h6v3H9z M7 5H5v16h14V5h-2 M8 11l1.5 1.5L12 10 M14 11h3 M8 16l1.5 1.5L12 15 M14 16h3',
  library: 'M12 5v15 M12 6c-2.5-2-5.2-2.1-9-1v14c3.7-1.2 6.5-.9 9 1 M12 6c2.5-2 5.2-2.1 9-1v14c-3.7-1.2-6.5-.9-9 1',
  code: 'M9 7L4 12l5 5 M15 7l5 5-5 5',
  test: 'M9 3h6 M11 3v7l-6.9 9.7A1.5 1.5 0 0 0 5.3 22h13.4a1.5 1.5 0 0 0 1.2-2.3L13 10V3 M7 17h10',
  ops: 'M10 2h4l.6 2.1 1.7.7 1.9-1.1 2.8 2.8-1.1 1.9.7 1.7L23 10v4l-2.1.6-.7 1.7 1.1 1.9-2.8 2.8-1.9-1.1-1.7.7L14 23h-4l-.6-2.1-1.7-.7-1.9 1.1L3 18.5l1.1-1.9-.7-1.7L1 14v-4l2.1-.6.7-1.7L2.7 5.8 5.5 3l1.9 1.1 1.7-.7L10 2z M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6z',
  deploy: 'M14 3c3 1 6 4 7 7-1 4-4 7-8 9l-5-5C10 10 11 6 14 3z M8 14l-4 1-2 5 5-2 1-4 M12 19l-1 3-5 0 1-4 M14 9a1.4 1.4 0 1 0 0 2.8A1.4 1.4 0 0 0 14 9z',
  approval: 'M12 2L21 6v6c0 5-3.2 8.2-9 10-5.8-1.8-9-5-9-10V6z M7.5 12l3 3 6-6',
  lounge: 'M4 8h13v7a5 5 0 0 1-5 5H9a5 5 0 0 1-5-5z M17 9h2a3 3 0 0 1 0 6h-2 M3 21h17',
  // house markers: the map keeps its own three, which are not room glyphs
  term: 'M4 7l5 5-5 5M12 17h8',
  layers: 'M12 3l9 5-9 5-9-5zM3 13l9 5 9-5',
  rocket: 'M12 3c3 2 5 6 4 10l-4 4-4-4c-1-4 1-8 4-10zM9 17l-2 4M15 17l2 4M12 9.5v.1'
}

// The gear is drawn teeth-to-edge, 1 to 23, so beside the other seven it
// renders a notch larger and crowds them in the stepper. Fit it back into the
// 20x20 safe area about the centre: 12 + (v - 12) * 10/11.
const iconFit = { ops: 'translate(1.0909 1.0909) scale(0.90909)' }

function iconSvg (kind) {
  const v = document.createElementNS(ns2, 'svg')
  v.setAttribute('viewBox', '0 0 24 24')
  const d = iconPaths[kind] || 'M4 12h16'
  const t = iconFit[kind] ? ' transform="' + iconFit[kind] + '"' : ''
  v.innerHTML = '<path d="' + d + '"' + t + ' fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/>'
  return v
}

// ----- interior (room scenes from the art) -----
// The house is one workflow: 1 plan → 2 research → 3 code → 4 test on the
// top row, then 5 infra → 6 deploy → 7 waiting → 8 lounge below. One hall
// runs between the rows; agents come and go through the side door on its
// left. Wide (≈1.85:1) so it fills the stage with or without the panel.
const CW = 440
const CH = 275
const IW = 2060
const IH = 1130
const hallA = 586
const sideX = 40
const rooms2 = {
  plan: { col: 0, row: 0, step: 1 },
  library: { col: 1, row: 0, step: 2 },
  code: { col: 2, row: 0, step: 3 },
  test: { col: 3, row: 0, step: 4 },
  ops: { col: 0, row: 1, step: 5 },
  deploy: { col: 1, row: 1, step: 6 },
  approval: { col: 2, row: 1, step: 7 },
  lounge: { col: 3, row: 1, step: 8 }
}
const roomDesc = {
  plan: tr('กำหนดเป้าหมาย วางแผนงาน และแบ่งงาน'),
  library: tr('ค้นคว้า รวบรวมข้อมูล และวิเคราะห์'),
  code: tr('พัฒนาและปรับปรุงตามแผน'),
  test: tr('ทดสอบการทำงาน ตรวจสอบคุณภาพ'),
  ops: tr('ดูแลระบบ สภาพแวดล้อม และทรัพยากร'),
  deploy: tr('เตรียม Build และ Deploy ขึ้นใช้งาน'),
  approval: tr('รอคำตอบหรือการยืนยันจากคุณ'),
  lounge: tr('พักและเตรียมพร้อมสำหรับงานถัดไป')
}
const roomShort = { plan: tr('วางแผน'), library: tr('วิจัย'), code: tr('พัฒนา'), test: tr('ทดสอบ'), ops: tr('ระบบ'), deploy: 'Deploy', approval: tr('รอคุณตอบ'), lounge: tr('พัก') }
for (const k in rooms2) {
  const r = rooms2[k]
  r.x = 92 + r.col * (CW + 52)
  r.y = r.row ? 660 : 236
  r.top = r.row > 0
  r.hall = hallA
  r.door = r.x + CW * 0.84
}
const frontDoor = { x: sideX, y: hallA }

function roomSeats () {
  const out = []
  for (const i of [0, 2, 4, 1, 3]) out.push([90 + i * 140, 410], [160 + i * 140, 472])
  return out
}

function seatsOf (key) {
  const r = rooms2[key]
  const k = CW / RW
  return roomSeats().map(([x, y]) => [r.x + x * k, r.y + y * k])
}

// ----- composed rooms on painted empty rooms -----
// bg: empty room art (800×500 space). screen: [frame, x, y, w, title]
// the message area sits inside the frame's glass (screenGlass fractions).
const RW = 800
const RH = 500
const screenGlass = {
  'scr-lamp': [0.07, 0.25, 0.93, 0.88], 'scr-blue': [0.09, 0.2, 0.91, 0.84], 'scr-bunny': [0.07, 0.33, 0.93, 0.88],
  'scr-white': [0.06, 0.1, 0.94, 0.84], 'scr-robot': [0.1, 0.25, 0.9, 0.85], 'scr-tablet': [0.1, 0.12, 0.9, 0.75]
}
const screenRatio = { 'scr-lamp': 0.57, 'scr-blue': 0.57, 'scr-bunny': 0.77, 'scr-white': 0.63, 'scr-robot': 0.55, 'scr-tablet': 0.77 }
const roomDefs = {
  code: { th: tr('ห้องพัฒนา'), en: 'Development', bg: 'bg-code', screen: ['scr-robot', 348, 92, 340, '</> Dev Monitor'], clock: [70, 150, 38],
    items: [['plant-big', 6, 330, 74], ['desk-blue2', 64, 296, 180], ['desk-pink2', 310, 296, 180], ['desk-white2', 556, 296, 180], ['cactus', 742, 404, 48]] },
  test: { th: tr('ห้องทดสอบ'), en: 'Testing', bg: 'bg-test', screen: ['scr-blue', 230, 70, 340, '▶ Test Runner'],
    items: [['filing-blue', 600, 214, 70], ['desk-white2', 70, 290, 180], ['desk-blue2', 300, 290, 180], ['printer2', 640, 310, 116], ['hydrangea', 14, 404, 64]] },
  library: { th: tr('ห้องวิจัย'), en: 'Research', bg: 'bg-library', screen: ['scr-white', 180, 78, 320, '📖 Research Notes'],
    items: [['shelf-big', 70, 176, 210], ['shelf-tall', 566, 190, 96], ['globe', 680, 296, 56], ['table-meet', 284, 292, 232], ['plant-stand', 30, 380, 66], ['books2', 600, 420, 70]] },
  plan: { th: tr('ห้องวางแผน'), en: 'Planning', bg: 'bg-plan', screen: ['scr-white', 368, 45, 340, '◷ Plan Board'], clock: [745, 150, 40],
    items: [['desk-boss2', 70, 270, 240], ['table-meet', 450, 296, 226], ['plant-big', 8, 362, 70], ['calendar', 720, 420, 56]] },
  approval: { th: tr('รอคุณตอบ'), en: 'Waiting for Reply', bg: 'bg-approval', screen: ['scr-bunny', 250, 40, 300, tr('💬 รอคุณตอบ')],
    items: [['reception2', 34, 312, 260], ['sofa-yellow2', 480, 330, 270], ['water', 734, 268, 58], ['flowers-pot', 330, 420, 52], ['pillow-bunny', 520, 352, 52]] },
  ops: { th: tr('ห้องระบบ'), en: 'Infrastructure', bg: 'bg-ops', screen: ['scr-robot', 213, 62, 340, '◉ System Monitor'],
    items: [['servers2', 22, 200, 196], ['filing-blue', 700, 262, 66], ['desk-white2', 300, 316, 180], ['printer2', 556, 362, 104], ['plant-big', 722, 380, 70]] },
  deploy: { th: tr('ห้อง Deploy'), en: 'Deploy', bg: 'bg-deploy', screen: ['scr-lamp', 367, 70, 350, '🚀 Deployment Board'],
    items: [['desk-pink2', 24, 324, 176], ['desk-pink2', 600, 324, 176], ['rug-pink2', 240, 404, 320], ['rocket', 352, 352, 96], ['bean-pink', 266, 404, 84], ['bean-yellow', 452, 404, 84], ['box-pallet', 220, 320, 74], ['handtruck', 528, 316, 54]] },
  lounge: { th: tr('ห้องพัก'), en: 'Lounge', bg: 'bg-lounge', screen: ['scr-tablet', 255, 40, 290, '☕ TV'], clock: [736, 214, 34],
    items: [['rug-cloud', 196, 418, 250], ['sofa-pink2', 52, 318, 276], ['armchair2', 352, 330, 112], ['hammock2', 494, 318, 236], ['bean-purple', 290, 424, 76], ['water', 742, 296, 52], ['plant-stand', 8, 392, 58]] },
  entrance: { th: tr('ทางเข้า'), en: 'Entrance', garden: true,
    items: [['signboard', 40, 160, 120], ['sakura2', 280, 70, 240], ['bench2', 560, 230, 190], ['flowerbox3', 40, 380, 150], ['lamppost', 720, 210, 46], ['bush2b', 560, 400, 160]] }
}

function composeRoom (host, key, scale, withScreen) {
  const R = roomDefs[key]
  const inner = box('roomInner', 0, 0, RW, RH)
  inner.style.transform = 'scale(' + scale + ')'
  if (R.bg) {
    const bg = document.createElement('img')
    bg.src = A2(R.bg + '.jpg')
    bg.alt = ''
    bg.className = 'roomBg'
    inner.append(bg)
    // the window sky follows the time of day (mask = sky pixels of the art)
    const sky = box('skyLayer', 0, 0, RW, RH)
    const m = 'url(' + A('sky-' + key) + ')'
    sky.style.maskImage = m
    sky.style.webkitMaskImage = m
    inner.append(sky)
  } else {
    inner.append(box('floor fl-grass', 0, 0, RW, RH))
  }
  let screen = null
  if (R.screen) {
    const [frame, sx, sy, sw, title] = R.screen
    const sh = sw * screenRatio[frame]
    const wrap = box('screenWrap', sx, sy, sw, sh)
    wrap.append(img(frame, 0, 0, sw, { cls: 'scrFrame' }))
    const g = screenGlass[frame]
    screen = box('wallScreen', g[0] * sw, g[1] * sh, (g[2] - g[0]) * sw, (g[3] - g[1]) * sh)
    screen.append(h('div', { class: 'scrHead' }, h('i'), title), h('div', { class: 'scrBody' }, h('b'), h('b'), h('b')))
    wrap.append(screen)
    inner.append(wrap)
  }
  if (R.clock) inner.append(clockEl(R.clock[0], R.clock[1], R.clock[2]))
  for (const [n, x, y, w] of R.items) inner.append(img(n, x, y, w, n === 'rocket' ? { cls: 'rocketItem' } : undefined))
  if (npcs[key]) inner.append(npcEl(key, withScreen))
  host.append(inner)
  const step = rooms2[key] && rooms2[key].step
  host.append(h('div', { class: 'rlabel2' }, step ? h('em', { class: 'step' }, String(step)) : null,
    iconPaths[key] ? h('span', { class: 'rlIcon' }, iconSvg(key)) : null,
    h('b', null, R.th), h('span', null, R.en)))
  return withScreen ? screen : null
}

// NPC guides: one resident per room who explains what the room is for
const npcs = {
  plan: ['cx-kid6', 742, tr('สวัสดี! ที่นี่ห้องวางแผน 📋'), tr('agent ที่กำลังวางแผน แตกงานเป็นขั้น หรือส่งงานให้ sub-agent จะมาอยู่ที่นี่')],
  library: ['cx-kid1', 560, tr('ห้องวิจัยค่ะ 🔎'), tr('agent ที่กำลังอ่านไฟล์ ค้นโค้ด หรือค้นข้อมูลจากเว็บ (Read · Grep · WebSearch) จะมานั่งค้นคว้าที่นี่')],
  code: ['cx-kid0', 754, tr('ห้องพัฒนา </>'), tr('agent ที่กำลังแก้ไฟล์โค้ดจริง (Edit · Write) จะมานั่งโต๊ะคอมที่นี่')],
  test: ['cx-kid4', 556, tr('ห้องทดสอบ 🧪'), tr('agent ที่กำลังรันเทส เช่น go test, bun test, playwright จะมาที่นี่ ผ่านแล้วค่อยไปห้อง Deploy')],
  ops: ['cx-kid5', 650, tr('ห้องระบบ ⚙️'), tr('agent ที่กำลังรันคำสั่งทั่วไปใน shell เช่น ตรวจเครื่อง ดู log จัดการไฟล์ จะมาอยู่ที่นี่')],
  deploy: ['cx-fox', 560, tr('ห้อง Deploy 🚀'), tr('agent ที่กำลัง build / deploy หรือรอ Jenkins · CI อยู่ จะมานั่งที่นี่ จอจะโชว์งาน CI และสถานะล่าสุด')],
  approval: ['cx-kid7', 440, tr('ห้องรอคุณตอบ 💬'), tr('agent ที่ถามคำถามหรือรอให้คุณยืนยัน จะมารอที่นี่ — คลิก agent แล้วตอบได้จากช่องด้านล่าง')],
  lounge: ['cx-panda', 470, tr('ห้องพัก ☕'), tr('agent ที่ทำงานเสร็จแล้วหรือว่างรอคำสั่งใหม่ จะมาพักที่นี่')]
}
// The bubble is kept inside the room: a guide near a wall would lose its text.
const NPC_SAY_W = 300
function npcEl (key, big) {
  const [ch, x, title, text] = npcs[key]
  const n = box('npc', x - 40, 360, 80, 140)
  n.append(img(ch, 0, 0, 80, { cls: 'npcImg' }))
  if (!big) n.title = title + ' — ' + text
  else {
    n.setAttribute('aria-label', title + ' — ' + text)
    const say = h('div', { class: 'npcSay' }, h('b', null, title), h('p', null, text))
    say.style.width = NPC_SAY_W + 'px'
    say.style.left = Math.max(10, Math.min(RW - NPC_SAY_W - 10, x - NPC_SAY_W / 2)) - (x - 40) + 'px'
    n.append(say)
    n.addEventListener('click', e => { e.stopPropagation(); n.classList.toggle('talk') })
    setTimeout(() => n.classList.add('talk'), 400)
    setTimeout(() => n.classList.remove('talk'), 6000)
  }
  return n
}

function A2 (file) { return '/aiagent/assets/' + file }

function drawInterior () {
  const b = sceneBoard(IW, IH, 'interior')
  // house: roof, body, workflow banner
  b.append(box('houseRoof', 0, -40, IW, 240), box('houseBody', 30, 168, IW - 60, IH - 188))
  for (const [n, x, y, w] of [['sakura2', -60, 760, 190], ['tree1', IW - 140, 760, 190], ['bush2', -30, 1010, 120], ['bush3', IW - 110, 1020, 120]]) b.append(img(n, x, y, w, { cls: 'houseDeco' }))
  const banner = box('wfBanner', IW / 2 - 330, 52, 660, 128)
  banner.append(h('b', null, 'AI Agent Workflow'), h('span', null, tr('ลำดับการทำงานของ Agent ตั้งแต่การวางแผนจนถึงพัก')), img('cx-bunny', -36, 6, 70, { cls: 'wfBunny' }))
  b.append(banner)
  b.append(box('hall', 70, hallA - 30, IW - 140, 60))
  b.append(box('sideDoor', 26, hallA - 46, 48, 92))
  b.append(box('flowLine', rooms2.ops.door, hallA - 3, rooms2.test.door - rooms2.ops.door, 6))
  b.append(img('arr-turn', rooms2.test.door - 30, hallA - 46, 60, { cls: 'flowTurn' }))
  for (const key in rooms2) {
    const r = rooms2[key]
    const card = box('roomCard', r.x, r.y, CW, CH)
    composeRoom(card, key, CW / RW, false)
    const door = box('doorGap ' + (r.top ? 'top' : 'bottom'), CW * 0.84 - 32, r.top ? -9 : CH - 7, 64, 16)
    door.append(h('i', { class: 'leaf l' }), h('i', { class: 'leaf r' }))
    r.doorEl = door
    card.append(door)
    card.append(h('div', { class: 'roomCaption' }, roomDesc[key]))
    r.cardEl = card
    r.sigEl = h('button', { type: 'button', class: 'roomSig', hidden: true, title: tr('เปิดห้องดูรายละเอียด'), onclick: e => { e.stopPropagation(); openRoom(key) } })
    card.append(r.sigEl)
    // the tasks at this step of the flow; fillRoomTasks keeps it current
    r.taskEl = h('div', { class: 'roomTasks' })
    card.append(r.taskEl)
    card.classList.add('zoomable')
    card.title = tr('คลิกเพื่อซูมเข้าห้อง · จอมอนิเตอร์ข้อความ')
    card.addEventListener('click', e => { if (!e.target.closest('.actor')) openRoom(key) })
    b.append(card)
    const plq = img('plq-' + key, r.x + 14, r.y - 40, 214, { cls: 'plaque' })
    const stepEl = box('plqStep', r.x - 4, r.y - 30, 34, 34)
    stepEl.textContent = String(r.step)
    b.append(plq, stepEl)
    // A drawn chevron rather than arr-pill.png: that asset is a pale lilac
    // pill from the pastel set and was the last thing in the house still
    // wearing it. Drawn here, it takes the room's own neon.
    if (r.col < 3) b.append(box('flowArrow2 cssArrow', r.x + CW + 6, r.y + CH / 2 - 20, 40, 40))
  }
  // overview strip: click a step to open that room
  const strip = box('flowStrip', 92, IH - 110, IW - 184, 70)
  strip.append(h('b', { class: 'fsTitle' }, tr('ภาพรวมการทำงาน')))
  for (const key of Object.keys(rooms2).sort((x, y) => rooms2[x].step - rooms2[y].step)) {
    strip.append(h('button', { type: 'button', class: 'fsStep s' + rooms2[key].step, onclick: () => openRoom(key) }, h('i', null, String(rooms2[key].step)), h('span', { class: 'fsIcon' }, iconSvg(key)), roomShort[key]))
    if (rooms2[key].step < 8) strip.append(h('span', { class: 'fsArr' }, '→'))
  }
  b.append(strip)
  const layer = box('actors', 0, 0, IW, IH)
  b.append(layer)
  return layer
}

function doorPoint (key, inside) {
  const r = rooms2[key]
  return r.top ? [r.door, r.y + (inside ? 30 : -6)] : [r.door, r.y + CH + (inside ? -30 : 6)]
}

function routeTo (act, roomKey, target) {
  const pts2 = []
  if (act.room && rooms2[act.room]) pts2.push(doorPoint(act.room, true), doorPoint(act.room, false), [rooms2[act.room].door, hallA])
  else pts2.push([frontDoor.x + 30, hallA])
  if (roomKey === 'out') { pts2.push([frontDoor.x, hallA]); return pts2 }
  const to = rooms2[roomKey]
  pts2.push([to.door, hallA], doorPoint(roomKey, false), doorPoint(roomKey, true), target)
  return pts2
}

const fxFor = { ask: 'fx-bang', sleep: 'fx-zz', lost: 'fx-q', think: 'fx-bulb', done: 'fx-check' }

const chars = ['dev', 'tester', 'infra', 'deploy', 'research', 'designer']
const stillChars = ['claude', 'codex', 'gemini'].map(x => 'cx-' + x)
  .concat([...Array(9).keys()].map(i => 'cx-kid' + i))
  .concat(['bunny', 'cat', 'husky', 'panda', 'penguin', 'fox', 'bear', 'deer', 'elephant'].map(x => 'cx-' + x))
  .concat([...Array(24).keys()].map(i => 'cx-bot' + (i + 1)))
const charPool = chars.concat(stillChars)
const animSpec = { walkR: [6, 0.62], walkL: [6, 0.62], work: [4, 0.9], think: [4, 1.6], rest: [4, 2.4], cheer: [4, 1.2] }

// A character the grown-up chose for one agent in this browser; otherwise the
// one its id hashes to.
// A look saved on the server is the same on every browser and for every role;
// one picked before that existed stays in this browser.
function sharedLook (id) {
  const s = st.snap && st.snap.sessions && allSessions().find(x => x.sessionId === id)
  return s ? s.look || '' : ''
}
const charKey = id => 'aiagentChar:' + id
function charFor (id) {
  const sh = sharedLook(id)
  if (charPool.includes(sh)) return sh
  let pick = ''
  try { pick = localStorage.getItem(charKey(id)) || '' } catch (e) { pick = '' }
  if (charPool.includes(pick)) {
    liftLook(id, pick)
    return pick
  }
  return chars[hash(id) % chars.length]
}

// A pick that lives only in this browser (made before looks were saved on the
// server) is saved there once, so the phone app and other browsers show it too.
const lifted = new Set()
function liftLook (id, c) {
  if (lifted.has(id)) return
  const own = st.snap && st.snap.sessions && allSessions().find(x => x.sessionId === id)
  if (!own || own.look || own.readOnly || (own.protected && isUser())) return
  lifted.add(id)
  own.look = c
  api('/sessions/' + encodeURIComponent(id) + '/look', { method: 'POST', body: JSON.stringify({ look: c }) })
    .catch(() => { own.look = '' })
}

function repaintActor (act) {
  if (!act || !act.spr) return
  act.char = charFor(act.id)
  act.anim2 = ''
  setAnim(act, act.walking ? act.walkDir || 'walkR' : act.mood || 'rest')
}

function chooseChar (id, c) {
  const own = st.snap && st.snap.sessions && allSessions().find(x => x.sessionId === id)
  if (own && !own.readOnly && !(own.protected && isUser())) {
    own.look = c
    api('/sessions/' + encodeURIComponent(id) + '/look', { method: 'POST', body: JSON.stringify({ look: c }) }).catch(e => toast(e.message))
  }
  try {
    if (c) localStorage.setItem(charKey(id), c)
    else localStorage.removeItem(charKey(id))
  } catch (e) { /* private mode: the pick lasts this visit */ }
  repaintActor(st.actors && st.actors[id])
  repaintActor(st.focus && st.focus.actors[id])
  render()
}

function moodAnim (a) {
  if (a.mood === 'work') return a.label === activityLabel.planning || a.label === activityLabel.research ? 'think' : 'work'
  if (a.mood === 'ask') return 'think'
  if (a.label === tr('เสร็จแล้ว')) return 'cheer'
  return 'rest'
}

function setAnim (act, anim) {
  if (!act.spr || act.anim2 === anim) return
  act.anim2 = anim
  if (act.char.startsWith('cx-')) {
    // still art: the pose is a CSS motion (hop, sway, doze) on one image
    act.spr.style.backgroundImage = 'url(' + A(act.char) + ')'
    act.spr.className = 'spr still a-' + anim
    return
  }
  const [n, d] = animSpec[anim]
  act.spr.style.backgroundImage = 'url(' + A('ch-' + act.char + '-' + anim) + ')'
  act.spr.style.setProperty('--n', n)
  act.spr.style.setProperty('--d', d + 's')
  act.spr.style.backgroundSize = (n * 100) + '% 100%'
  // restart the strip so a new pose starts on its first frame
  act.spr.classList.remove('play')
  void act.spr.offsetWidth
  act.spr.classList.add('play')
}

function actorNode (a) {
  const d = document.createElement('div')
  d.tabIndex = 0
  d.setAttribute('role', 'button')
  return d
}

function fillActor (act, a) {
  const d = act.el
  const sel = st.sel && st.sel.id === a.id
  d.className = 'actor m-' + a.mood + (sel ? ' sel' : '') + (act.walking ? ' walking' : '') + (a.sub ? ' sub' : '') + (a.runtime === 'codexCli' ? ' rt-codex' : ' rt-claude')
  d.setAttribute('aria-label', a.name + ' — ' + a.label)
  d.title = a.name + ' — ' + a.label
  d.replaceChildren()
  const fx = a.mood === 'ask' ? fxFor.ask : a.mood === 'lost' ? fxFor.lost : a.label === tr('เสร็จแล้ว') ? fxFor.done : ''
  if (sel || a.mood === 'lost') d.append(h('div', { class: 'say ' + a.mood }, a.label))
  else if (fx) d.append(img(fx, 0, 0, 26, { cls: 'fx' }))
  act.spr = h('div', { class: 'spr play' })
  act.anim2 = ''
  d.append(act.spr)
  d.append(h('span', { class: 'rtBadge', title: runtimeName[a.runtime] || '', 'aria-hidden': 'true' }, a.runtime === 'codexCli' ? '>_' : a.runtime === 'agyCli' ? '▲' : '✻'))
  const nm = a.name.length > 12 ? a.name.slice(0, 11) + '…' : a.name
  d.append(h('div', { class: 'tag' + (a.canTake ? ' reach' : '') + (a.runtime === 'codexCli' ? ' codex' : '') }, a.canTake ? h('i') : null, nm))
  act.mood = moodAnim(a)
  setAnim(act, act.walking ? act.walkDir || 'walkR' : act.mood)
}

// ----- room focus: one room large + a live message monitor -----
const roomTitle = {
  code: tr('ห้องพัฒนา'), test: tr('ห้องทดสอบ'), library: tr('ห้องวิจัย'), plan: tr('ห้องบริหาร · วางแผน'), approval: tr('รอคุณตอบ'),
  ops: tr('ห้องระบบ'), deploy: tr('ห้อง Deploy'), lounge: tr('ห้องพัก'), entrance: tr('ทางเข้า')
}
const FW = 1520
const FH = 950

function flyTo (kind, id) {
  const a = actorsFor().find(x => x.id === id)
  if (st.view !== 'map') setView('map')
  st.house = HOUSE
  st.roomFocus = null
  st.drawn = ''
  render()
  if (!a || !rooms2[a.room]) return select(kind, id)
  const r = rooms2[a.room]
  const b = st.board
  const v = $('village')
  requestAnimationFrame(() => {
    const z = Math.min(v.clientWidth / (CW * 1.5), v.clientHeight / (CH * 1.5))
    b.el.style.transition = 'transform .8s cubic-bezier(.2,.8,.2,1)'
    b.el.style.transform = 'translate(' + (v.clientWidth / 2 - (r.x + CW / 2) * z) + 'px,' + (v.clientHeight / 2 - (r.y + CH / 2) * z) + 'px) scale(' + z + ')'
    setTimeout(() => {
      b.el.style.transition = ''
      st.roomFocus = a.room
      st.drawn = ''
      select(kind, id)
    }, 850)
  })
}

function openRoom (key, byFollow) {
  if (!byFollow && st.follow && followActor() && followActor().room !== key) stopFollow()
  st.roomFocus = key
  st.drawn = ''
  render()
}


// ----- living rooms: points of interest, roaming, drag & drop, real clock, day phases -----
// Spots are in room coordinates (feet position). pose: work | sit | lie | stand
const roomPois = {
  code: [[146, 455, 'work'], [392, 455, 'work'], [638, 455, 'work'], [270, 486, 'stand'], [514, 488, 'stand'], [760, 486, 'stand']],
  test: [[148, 448, 'work'], [378, 448, 'work'], [560, 470, 'stand'], [260, 488, 'stand'], [60, 488, 'stand'], [720, 488, 'stand']],
  library: [[318, 448, 'sit'], [484, 448, 'sit'], [400, 490, 'stand'], [150, 470, 'stand'], [660, 480, 'stand']],
  plan: [[190, 410, 'work'], [478, 450, 'sit'], [650, 450, 'sit'], [340, 488, 'stand'], [748, 486, 'stand']],
  approval: [[164, 400, 'work'], [560, 420, 'sit'], [650, 420, 'sit'], [710, 420, 'sit'], [380, 484, 'stand'], [80, 486, 'stand'], [300, 470, 'stand']],
  ops: [[378, 476, 'work'], [120, 420, 'stand'], [600, 486, 'stand'], [240, 486, 'stand'], [740, 486, 'stand']],
  deploy: [[100, 476, 'work'], [676, 476, 'work'], [308, 470, 'sit'], [494, 470, 'sit'], [400, 492, 'stand'], [200, 488, 'stand']],
  lounge: [[132, 400, 'sit'], [210, 400, 'sit'], [290, 400, 'sit'], [408, 412, 'sit'], [612, 392, 'lie'], [328, 482, 'sit'], [470, 488, 'stand'], [60, 488, 'stand']],
  entrance: [[200, 470, 'stand'], [400, 480, 'stand'], [650, 360, 'sit'], [720, 470, 'stand']]
}
const doorSpot = [400, 520]

function focusPoiXY (key, i) {
  const p = roomPois[key][i]
  return [p[0] * st.focus.FS, p[1] * st.focus.FS]
}

function poseFor (a) {
  if (a.mood === 'work') return ['work', 'stand']
  if (a.mood === 'ask') return ['stand', 'sit']
  return ['sit', 'lie', 'stand']
}

function pickPoi (act, a) {
  const pois = roomPois[st.focus.key]
  const taken = new Set(Object.values(st.focus.actors).filter(o => o !== act && o.poi >= 0).map(o => o.poi))
  const prefs = poseFor(a)
  for (const pose of prefs) {
    const free = pois.map((p, i) => i).filter(i => pois[i][2] === pose && !taken.has(i) && i !== act.poi)
    if (free.length) return free[Math.floor(Math.random() * free.length)]
  }
  const any = pois.map((p, i) => i).filter(i => !taken.has(i))
  return any.length ? any[Math.floor(Math.random() * any.length)] : -1
}

function applyPose (act) {
  const pois = roomPois[st.focus.key]
  const pose = act.poi >= 0 ? pois[act.poi][2] : 'stand'
  act.el.classList.toggle('lie', pose === 'lie')
  act.el.classList.toggle('sitting', pose === 'sit')
  place(act)
  act.mood = pose === 'work' ? 'work' : pose === 'stand' ? (act.a.mood === 'sleep' && act.a.label === tr('เสร็จแล้ว') ? 'cheer' : 'think') : 'rest'
  setAnim(act, act.mood)
}

function goPoi (act, idx, instant) {
  act.poi = idx
  const [x, y] = idx >= 0 ? focusPoiXY(st.focus.key, idx) : [doorSpot[0] * st.focus.FS, 470 * st.focus.FS]
  act.el.classList.remove('lie', 'sitting')
  if (instant) {
    act.x = x
    act.y = y
    place(act)
    applyPose(act)
  } else {
    walk(act, [[x, y]], () => applyPose(act))
  }
}

function renderRoomFocus () {
  const key = st.roomFocus
  const want = actorsFor().filter(a => a.room === key)
  const fresh = st.drawn !== 'focus:' + key || !st.focus || !st.focus.stage.isConnected
  if (fresh) {
    st.drawn = 'focus:' + key
    st.actors = {}
    const b = sceneBoard(FW, FH, 'focus')
    const FS = 1500 / RW
    const stageEl = box('focusRoom', 10, 6, 1500, RH * FS)
    const screen = composeRoom(stageEl, key, FS, true)
    if (screen) {
      screen.classList.add('live')
      screen.querySelector('.scrBody').replaceChildren(h('p', { class: 'scrNote' }, want.length ? tr('กำลังโหลดข้อความ…') : tr('ไม่มี agent ในห้องนี้')))
      const tv = screen.closest('.screenWrap') || screen
      tv.classList.add('tvLive')
      tv.title = tr('คลิกเพื่อขยายจอ')
      tv.setAttribute('role', 'button')
      tv.tabIndex = 0
      tv.append(h('span', { class: 'zoomBadge' }, tr('⤢ ขยาย')))
      tv.addEventListener('click', () => openScreenPop(key))
      tv.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); openScreenPop(key) } })
    }
    b.append(stageEl)
    b.append(box('focusHint', 10, RH * FS - 34, 1500, 0))
    b.querySelector('.focusHint').textContent = tr('ลาก agent ไปวางที่โซฟา เก้าอี้ เปล หรือจุดไหนก็ได้ · คลิก agent เพื่อเปิดแชต · คลิกจอเพื่อขยาย · ← หรือ Esc กลับ')
    st.focus = { key, stage: stageEl, FS, actors: {} }
    tickClocks()
  }
  const F = st.focus
  for (const a of want) {
    let act = F.actors[a.id]
    if (!act) {
      act = F.actors[a.id] = { id: a.id, kind: a.kind, char: charFor(a.id), poi: -1, sig: '', a }
      act.el = actorNode(a)
      F.stage.append(act.el)
      wireActor(act)
      act.x = doorSpot[0] * F.FS
      act.y = doorSpot[1] * F.FS
    }
    act.a = a
    const sig = [a.mood, a.label, a.name, a.canTake, st.sel && st.sel.id === a.id].join('|')
    if (sig !== act.sig) {
      const moodChanged = act.sig && act.sig.split('|')[0] !== a.mood
      act.sig = sig
      fillActor(act, a)
      act.el.classList.add('big')
      if (act.tag) act.tag.remove()
      act.tag = act.el.querySelector('.tag')
      act.tag.classList.add('big')
      act.tagW = 0
      F.stage.append(act.tag)
      if (act.poi >= 0) place(act)
      if (act.poi >= 0) applyPose(act)
      if (moodChanged && !act.dragging) { act.nextMove = 0 }
    }
    if (act.poi < 0 && !act.walking) {
      goPoi(act, pickPoi(act, a), fresh)
      act.nextMove = Date.now() + 6000 + Math.random() * 8000
    }
  }
  for (const id in F.actors) {
    if (want.some(a => a.id === id)) continue
    const act = F.actors[id]
    if (act.leaving) continue
    act.leaving = true
    act.poi = -1
    walk(act, [[doorSpot[0] * F.FS, doorSpot[1] * F.FS]], () => { act.el.remove(); if (act.tag) act.tag.remove(); delete F.actors[id]; placeTags() })
  }
  updateMonitor(want)
}

function roamTick () {
  const F = st.focus
  if (!F || !F.stage.isConnected || st.drawn !== 'focus:' + F.key) return
  const now = Date.now()
  for (const id in F.actors) {
    const act = F.actors[id]
    if (act.walking || act.dragging || act.leaving || now < (act.nextMove || 0)) continue
    const work = act.a.mood === 'work'
    const idx = pickPoi(act, act.a)
    if (idx >= 0 && !(work && act.poi >= 0 && roomPois[F.key][act.poi][2] === 'work' && Math.random() < 0.7)) goPoi(act, idx, false)
    act.nextMove = now + (work ? 20000 : 8000) + Math.random() * (work ? 20000 : 9000)
  }
}
setInterval(roamTick, 1000)

function wireActor (act) {
  const el = act.el
  el.classList.add('big')
  el.style.touchAction = 'none'
  let start = null
  el.addEventListener('pointerdown', e => {
    if (e.button !== 0) return
    start = { x: e.clientX, y: e.clientY }
    el.setPointerCapture(e.pointerId)
  })
  el.addEventListener('pointermove', e => {
    if (!start) return
    // A finger drifts several pixels during a tap; past 6px a tap became a drag and no details opened.
    const slop = e.pointerType === 'touch' ? 16 : 6
    if (!act.dragging && Math.hypot(e.clientX - start.x, e.clientY - start.y) < slop) return
    act.dragging = true
    act.route = []
    el.classList.add('dragging')
    el.classList.remove('lie', 'sitting')
    const rect = st.focus.stage.getBoundingClientRect()
    const k = rect.width / 1500
    act.x = Math.max(30, Math.min(1470, (e.clientX - rect.left) / k))
    act.y = Math.max(120, Math.min(RH * st.focus.FS, (e.clientY - rect.top) / k + 50))
    place(act)
    setAnim(act, 'cheer')
  })
  const end = () => {
    if (!start) return
    start = null
    if (!act.dragging) return
    act.dragging = false
    act.justDragged = Date.now()
    el.classList.remove('dragging')
    // snap to the nearest free spot within reach, else stand where dropped
    const pois = roomPois[st.focus.key]
    const taken = new Set(Object.values(st.focus.actors).filter(o => o !== act && o.poi >= 0).map(o => o.poi))
    let best = -1
    let bestD = 120
    pois.forEach((p, i) => {
      if (taken.has(i)) return
      const d = Math.hypot(p[0] * st.focus.FS - act.x, p[1] * st.focus.FS - act.y)
      if (d < bestD) { best = i; bestD = d }
    })
    if (best >= 0) goPoi(act, best, true)
    else { act.poi = -2; act.el.classList.remove('lie', 'sitting'); act.mood = 'think'; setAnim(act, 'think') }
    act.nextMove = Date.now() + 60000
  }
  el.addEventListener('pointerup', end)
  el.addEventListener('pointercancel', end)
  el.addEventListener('click', e => {
    if (act.justDragged && Date.now() - act.justDragged < 400) { e.stopPropagation(); return }
    select(act.kind, act.id)
  })
  el.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); select(act.kind, act.id) } })
}

// real wall clocks
function clockEl (x, y, w) {
  const c = box('clockLive', x, y, w, w)
  c.append(h('i', { class: 'hh' }), h('i', { class: 'mh' }), h('i', { class: 'sh' }), h('b'))
  for (let k = 0; k < 12; k++) {
    const t = h('u')
    t.style.transform = 'rotate(' + (k * 30) + 'deg)'
    c.append(t)
  }
  return c
}
function tickClocks () {
  const d = new Date()
  const m = d.getMinutes() + d.getSeconds() / 60
  const hr = (d.getHours() % 12) + m / 60
  for (const c of document.querySelectorAll('.clockLive')) {
    c.querySelector('.hh').style.transform = 'rotate(' + (hr * 30) + 'deg)'
    c.querySelector('.mh').style.transform = 'rotate(' + (m * 6) + 'deg)'
    c.querySelector('.sh').style.transform = 'rotate(' + (d.getSeconds() * 6) + 'deg)'
  }
}
setInterval(tickClocks, 1000)

// day phases
const phases = [
  { key: 'night', from: 0, label: tr('ดึก'), icon: '🌙' },
  { key: 'morning', from: 6, label: tr('เช้า'), icon: '🌅' },
  { key: 'late', from: 9, label: tr('สาย'), icon: '🌤' },
  { key: 'afternoon', from: 12, label: tr('บ่าย'), icon: '☀️' },
  { key: 'evening', from: 16, label: tr('เย็น'), icon: '🌇' },
  { key: 'night', from: 19, label: tr('ดึก'), icon: '🌙' }
]
function applyPhase () {
  const d = new Date()
  const hr = d.getHours()
  let p = phases[0]
  for (const x of phases) if (hr >= x.from) p = x
  document.body.dataset.phase = p.key
  const chip = $('phaseChip')
  if (chip) chip.textContent = p.icon + ' ' + p.label + ' · ' + d.toLocaleTimeString(localeTag(), { hour: '2-digit', minute: '2-digit' })
}
setInterval(applyPhase, 30000)

function monitorCards (want, msgsById, big) {
  if (!want.length) return [h('p', { class: 'scrNote' }, tr('ไม่มี agent ในห้องนี้'))]
  return want.map(a => h('div', big ? { class: 'scrItem ' + a.mood, tabindex: 0, onclick: e => { e.stopPropagation(); st.tab = 'chat'; select(a.kind, a.id) } } : { class: 'scrItem ' + a.mood },
    h('div', { class: 'scrTop' }, h('b', null, a.name), h('em', null, a.kind === 'sub' ? 'sub-agent' : a.label)),
    ...(big && a.kind === 'session' ? openReviewsOf(a.id).map(r => h('button', { type: 'button', class: 'pri revOpen', onclick: e => { e.stopPropagation(); $('screenPop').close(); openReview(r.id) } }, tr('🧪 เปิดตรวจงาน: ') + r.title)) : []),
    ...((a.watches || []).filter(w => w.ci).slice(0, big ? 6 : 2).map(w => h('div', { class: 'scrJob' }, h('i'), h('b', null, w.label), h('span', null, (w.event || tr('รอผล…')) + (w.eventAt && !w.eventAt.startsWith('0001') ? ' · ' + fmtTime(w.eventAt) : ''))))),
    ...((msgsById[a.id] || []).slice(big ? -3 : -1).map(m => h('div', { class: 'scrMsg ' + m.role }, h('span', null, (m.role === 'user' ? tr('ผู้ใช้') : 'agent') + ' · ' + fmtTime(m.at)), big ? mdBody(m.text) : h('p', null, m.text.slice(0, 160)), big ? msgImages(m.text) : null)))))
}

// The live wall shows two lines in the room, so the Testing room puts the
// waiting reviews first and the agents after them.
function liveWallCards (key, want) {
  const open = key === 'test' ? (st.reviews || []).filter(r => r.status === 'open') : []
  const head = open.length ? [h('div', { class: 'scrItem revWall' }, h('b', null, '🧪 ' + tr('งานรอตรวจ (') + open.length + ')'), h('p', null, open[0].title))] : []
  return [...head, ...monitorCards(want, st.monMsgs, false)]
}

async function updateMonitor (want) {
  const now = Date.now()
  if (st.monAt && now - st.monAt < 3500) return
  st.monAt = now
  st.monMsgs = st.monMsgs || {}
  st.monSeen = st.monSeen || {}
  for (const a of want.slice(0, 10)) {
    if (a.kind !== 'session') continue
    // only agents with something new since the last read
    const sess = allSessions().find(x => x.sessionId === a.id)
    const mark = sess ? (sess.lastEventAt || '') + '|' + sess.status : ''
    if (st.monMsgs[a.id] && st.monSeen[a.id] === mark) continue
    st.monSeen[a.id] = mark
    try {
      const res = await api('/sessions/' + encodeURIComponent(a.id) + '/messages?limit=3')
      st.monMsgs[a.id] = res.messages || []
    } catch (e) { /* keep last */ }
  }
  const body = document.querySelector('.wallScreen.live .scrBody')
  if (body) body.replaceChildren(...liveWallCards(st.roomFocus, want))
  if ($('screenPop').open && st.popRoom === st.roomFocus) {
    $('screenPopBody').replaceChildren(...popContent(st.popRoom, want))
    drawPopComposer(want)
  }
}

// popContent: the Testing room's screen always starts with the reviews
function popContent (key, want) {
  return [...(key === 'test' ? [reviewBox()] : []), ...monitorCards(want, st.monMsgs || {}, true)]
}

// A picture copied to the clipboard is attached like a picked file; text pastes
// through untouched.
function pasteImages (e, thumbs) {
  const files = [...(e.clipboardData ? e.clipboardData.items : [])].filter(i => i.kind === 'file').map(i => i.getAsFile())
  if (!files.length) return
  e.preventDefault()
  addFiles(files, thumbs)
}

// The monitor's own composer. It is built into the dialog footer and left alone
// by the refresh above, so what you are typing survives the room updating under
// you — only a change of who is in the room rebuilds it.
function drawPopComposer (want) {
  const foot = $('screenPopFoot')
  const targets = want
    .filter(a => a.kind === 'session' && a.canTake)
    .map(a => allSessions().find(s => s.sessionId === a.id))
    .filter(Boolean)
  const sig = targets.map(s => s.sessionId).join(',')
  if (foot.dataset.sig === sig) return
  foot.dataset.sig = sig
  if (!targets.length) {
    foot.replaceChildren(h('p', { class: 'note' }, tr('ไม่มี agent ในห้องนี้ที่รับข้อความจากเว็บได้')))
    return
  }
  const ta = h('textarea', { rows: 1, maxlength: 20000, placeholder: tr('พิมพ์ถึง agent ในห้องนี้…'), 'aria-label': tr('ข้อความ') })
  ta.addEventListener('input', () => { ta.style.height = 'auto'; ta.style.height = Math.min(160, ta.scrollHeight + 2) + 'px' })
  const thumbs = h('div', { class: 'thumbs' })
  const pick = targets.length > 1
    ? h('select', { 'aria-label': tr('เลือก agent ที่จะส่งถึง') }, targets.map(s => h('option', { value: s.sessionId }, s.displayName)))
    : null
  const targetOf = () => (pick ? targets.find(s => s.sessionId === pick.value) : targets[0]) || targets[0]
  const file = h('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp,.zip,application/zip,application/x-zip-compressed,.md,.markdown,.txt,text/markdown,text/plain', multiple: true, hidden: true })
  file.addEventListener('change', () => { addFiles(file.files, thumbs); file.value = '' })
  ta.addEventListener('paste', e => { pasteImages(e, thumbs); foldPaste(e, ta) })
  const go = h('button', { type: 'button', class: 'pri' }, tr('ส่ง'))
  const send = () => { sendOnce(ta, go, () => sendChat(targetOf(), ta, thumbs)).then(() => { ta.style.height = '' }); return false }
  go.addEventListener('click', send)
  ta.addEventListener('keydown', e => {
    pasteBlockKey(e, ta)
    if (e.key === 'Enter' && !e.shiftKey && !isPhone()) { e.preventDefault(); if (!e.repeat) send() }
  })
  const last = [...(st.monMsgs[targets[0].sessionId] || [])].reverse().find(m => m.role === 'assistant')
  const sugs = suggestFrom(last ? last.text : '').slice(0, 3)
  foot.replaceChildren(
    sugs.length ? h('div', { class: 'suggest' }, sugs.map(v => h('button', { type: 'button', class: 'sug', onclick: () => { ta.value = v; ta.focus() } }, v))) : '',
    h('div', { class: 'spAsk' },
      pick || '',
      h('button', { type: 'button', class: 'ghost clip', 'aria-label': tr('แนบรูป'), onclick: () => file.click() }, '📎'),
      thumbs, file,
      h('div', { class: 'spTa' }, ta),
      go)
  )
  drawThumbs(thumbs)
}

// The detail sheet covers the page, and the page composer is inert under that
// modal, so a session open in the sheet carries its own composer.
function drawSheetComposer () {
  const foot = $('panelPopFoot')
  const sess = composerSession()
  const rf = !sess && st.sel && st.sel.kind === 'session' && st.snap && allSessions().find(x => x.sessionId === st.sel.id)
  const busy = !!rf && st.resuming === rf.sessionId
  const sig = sess ? sess.sessionId : resumeFirst(rf) ? 'resume:' + rf.sessionId + (busy ? ':busy' : '') : ''
  if (foot.dataset.sig === sig) return
  foot.dataset.sig = sig
  foot.replaceChildren()
  if (resumeFirst(rf)) {
    // the phone's composer offers the same Resume as the desktop one
    foot.hidden = false
    foot.append(h('div', { class: 'spAsk' },
      h('button', { type: 'button', class: 'pri', disabled: busy, onclick: () => resumeToSend(rf) }, busy ? tr('กำลังเปิดต่อ…') : tr('เปิดต่อเพื่อส่งงาน'))))
    return
  }
  foot.hidden = !sess
  if (!sess) return
  const ta = h('textarea', { rows: 1, maxlength: 4000, placeholder: tr('พิมพ์ถึง ') + sess.displayName + '…', 'aria-label': tr('ข้อความ') })
  ta.addEventListener('input', () => { ta.style.height = 'auto'; ta.style.height = Math.min(160, ta.scrollHeight + 2) + 'px' })
  const thumbs = h('div', { class: 'thumbs' })
  const file = h('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp,.zip,application/zip,application/x-zip-compressed,.md,.markdown,.txt,text/markdown,text/plain', multiple: true, hidden: true })
  file.addEventListener('change', () => { addFiles(file.files, thumbs); file.value = '' })
  ta.addEventListener('paste', e => { pasteImages(e, thumbs); foldPaste(e, ta) })
  ta.addEventListener('keydown', e => pasteBlockKey(e, ta))
  const go = h('button', { type: 'button', class: 'pri' }, tr('ส่ง'))
  const send = () => {
    const now = composerSession()
    if (now) sendOnce(ta, go, () => sendChat(now, ta, thumbs)).then(() => { ta.style.height = '' })
    return false
  }
  go.addEventListener('click', send)
  const sheetSug = h('div', { class: 'suggest', id: 'sheetSuggest', hidden: true })
  foot.append(sheetSug, h('div', { class: 'spAsk' },
    h('button', { type: 'button', class: 'ghost clip', 'aria-label': tr('แนบรูป'), onclick: () => file.click() }, '📎'),
    thumbs, file,
    h('div', { class: 'spTa' }, ta),
    go))
  drawThumbs(thumbs)
  drawSuggest()
}

function openScreenPop (key) {
  st.popRoom = key
  const R = roomDefs[key]
  const t = R.screen ? R.screen[4] : ''
  $('screenPopTitle').textContent = t.includes(R.th) ? t : t + ' · ' + R.th
  const want = actorsFor().filter(a => a.room === key)
  $('screenPopBody').replaceChildren(...popContent(key, want))
  $('screenPopFoot').dataset.sig = ''
  drawPopComposer(want)
  $('screenPop').showModal()
}


function renderInterior () {
  const fresh = st.drawn !== 'house:' + st.house || !st.actorLayer || !st.actorLayer.isConnected
  if (fresh) {
    st.drawn = 'house:' + st.house
    st.actors = {}
    st.actorLayer = drawInterior()
  }
  fillRoomTasks()
  fillRoomSignals()
  const layer = st.actorLayer
  const want = actorsFor()
  const taken = {}
  for (const id in st.actors) {
    const act = st.actors[id]
    if (want.some(a => a.id === id) && act.room) (taken[act.room] = taken[act.room] || new Set()).add(act.seat)
  }
  for (const a of want) {
    let act = st.actors[a.id]
    const isNew = !act
    if (isNew) {
      act = st.actors[a.id] = { id: a.id, x: frontDoor.x, y: frontDoor.y, room: null, seat: -1, sig: '', char: charFor(a.id) }
      act.el = actorNode(a)
      act.el.addEventListener('click', () => select(act.kind, act.id))
      act.el.addEventListener('keydown', e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); select(act.kind, act.id) } })
      layer.append(act.el)
    }
    act.kind = a.kind
    const sig = [a.mood, a.label, a.name, a.canTake, st.sel && st.sel.id === a.id].join('|')
    if (sig !== act.sig) {
      act.sig = sig
      fillActor(act, a)
    }
    if (act.room !== a.room) {
      const used = taken[a.room] = taken[a.room] || new Set()
      const seats = seatsOf(a.room)
      let seat = seats.findIndex((_, i) => !used.has(i))
      if (seat < 0) seat = seats.length + (hash(a.id) % 8)
      used.add(seat)
      const r = rooms2[a.room]
      const target = seats[seat] || [r.x + 40 + (seat % 8) * 40, r.y + CH - 20]
      if (fresh) {
        // entering the house: everyone is already in place — no replay
        act.x = target[0]
        act.y = target[1]
        place(act)
      } else {
        walk(act, routeTo(act, a.room, target))
      }
      act.room = a.room
      act.seat = seat
    }
  }
  for (const id in st.actors) {
    if (want.some(a => a.id === id)) continue
    const act = st.actors[id]
    if (act.leaving) continue
    act.leaving = true
    walk(act, routeTo(act, 'out'), () => { act.el.remove(); delete st.actors[id] })
  }
}

const doorTimers = {}
function openDoor (el, id) {
  if (!el) return
  el.classList.add('open')
  clearTimeout(doorTimers[id])
  doorTimers[id] = setTimeout(() => el.classList.remove('open'), 650)
}

function doorsNear (x, y) {
  for (const key in rooms2) {
    const r = rooms2[key]
    const dy = r.top ? r.y : r.y + CH
    if (Math.abs(x - r.door) < 44 && Math.abs(y - dy) < 46) openDoor(r.doorEl, key)
  }
  const sd = document.querySelector('.sideDoor')
  if (sd && Math.abs(x - frontDoor.x) < 60 && Math.abs(y - hallA) < 50) openDoor(sd, 'side')
}

// tagY is how far below an agent's spot its name starts: under the feet.
const tagH = 40
function tagY (act) {
  const c = act.el.classList
  return c.contains('lie') ? -40 : c.contains('sitting') ? 24 : 2
}

// placeTags puts the names of a room's agents in one layer over everybody, so
// neither their own feet nor a neighbour covers one, and stacks those that
// would lie on each other.
function placeTags () {
  const F = st.focus
  const done = []
  const acts = Object.values(F.actors).filter(a => a.tag && a.vx !== undefined).sort((a, b) => b.y - a.y)
  for (const act of acts) {
    const w = act.tagW = act.tagW || act.tag.offsetWidth || 160
    const x = Math.max(w / 2 + 8, Math.min(1492 - w / 2, act.vx))
    let y = act.vy + tagY(act)
    for (const o of done) if (Math.abs(o.x - x) < (o.w + w) / 2 && Math.abs(o.y - y) < tagH) y = o.y - tagH
    done.push({ x, y, w })
    act.tag.style.transform = 'translate(' + (x - w / 2).toFixed(1) + 'px,' + y.toFixed(1) + 'px)'
  }
}

function place (act) {
  if (act.tag) {
    // keep the agent, and the name under it, inside the room
    const c = act.el.classList
    act.vx = Math.max(90, Math.min(1410, act.x))
    act.vy = Math.min(RH * st.focus.FS - tagH - (c.contains('lie') ? 0 : 26), act.y)
    act.el.style.transform = 'translate(' + act.vx.toFixed(1) + 'px,' + act.vy.toFixed(1) + 'px)'
    act.el.style.zIndex = Math.round(act.vy)
    placeTags()
    return
  }
  act.el.style.transform = 'translate(' + act.x.toFixed(1) + 'px,' + act.y.toFixed(1) + 'px)'
  act.el.style.zIndex = Math.round(act.y)
}

function walk (act, route, done) {
  act.route = route.slice()
  act.done = done
  act.walking = true
  act.el.classList.add('walking')
  if (act.anim) return
  let last = performance.now()
  const step = now => {
    const dt = Math.min(0.05, (now - last) / 1000)
    last = now
    let budget = (reduceMotion() ? 5000 : 170) * dt
    while (budget > 0 && act.route.length) {
      const [tx, ty] = act.route[0]
      const dx = tx - act.x
      const dy = ty - act.y
      const d = Math.hypot(dx, dy)
      if (Math.abs(dx) > 0.5) {
        act.walkDir = dx < 0 ? 'walkL' : 'walkR'
        setAnim(act, act.walkDir)
      }
      if (d <= budget) {
        act.x = tx
        act.y = ty
        act.route.shift()
        budget -= d
      } else {
        act.x += dx / d * budget
        act.y += dy / d * budget
        budget = 0
      }
    }
    place(act)
    doorsNear(act.x, act.y)
    if (act.route.length && act.el.isConnected) {
      act.anim = requestAnimationFrame(step)
    } else {
      act.anim = null
      act.walking = false
      act.el.classList.remove('walking')
      setAnim(act, act.mood || 'rest')
      if (act.done) act.done()
    }
  }
  act.anim = requestAnimationFrame(step)
}

function reduceMotion () {
  try { return window.matchMedia('(prefers-reduced-motion: reduce)').matches } catch (e) { return false }
}

// ---------- list view ----------
// The session list is the home screen: one card per main agent. It is the only
// view that does not run out of room, which the five-house map did as soon as a
// sixth session started.
// The role the admin gave: admin (on the guard's admin list) or the room's duty.
const roleIcon = { admin: '🛡️', frontend: '🎨', backend: '⚙️', fullstack: '🧩', tester: '🧪', external: '🌐' }
function roleBadge (role) {
  if (!roleIcon[role]) return null
  return h('span', { class: 'roleBadge role-' + role, title: tr('บทบาท: ') + dutyLabel(role) }, roleIcon[role] + ' ' + dutyLabel(role))
}

// Who opened a session from the web or app (createdBy, v1.29.0). A click
// on the chip shows only that person's sessions; nothing for older ones.
function creatorChip (x) {
  if (!x || !x.createdBy) return null
  const label = x.createdByRole === 'admin' ? tr('admin หลัก') : x.createdBy
  return h('span', {
    class: 'creatorChip role-' + (x.createdByRole || 'user'),
    title: tr('เปิดโดย ') + label + tr(' · กดเพื่อดูเฉพาะของคนนี้'),
    onclick: e => { e.stopPropagation(); st.creatorFilter = st.creatorFilter === x.createdBy ? '' : x.createdBy; renderList() }
  }, '👤 ' + label)
}

// The machine and folder a session works on over ssh (remoteWorkspace, v1.32.8):
// the entry it was opened with, which may carry a label (v1.32.12).
function remoteText (rw) {
  return (rw && rw.host && rw.path) ? rw.host + ':' + rw.path : ''
}
function remoteShown (rw) {
  const t = remoteText(rw)
  return t && rw.label ? t + ' (' + rw.label + ')' : t
}
// A room's remote entries as a list, whatever shape the server sent: a list
// (v1.32.12), one object (v1.32.8) or nothing.
function remoteListOf (v) {
  if (Array.isArray(v)) return v.filter(x => x && x.host && x.path)
  return v && v.host && v.path ? [v] : []
}
function remoteChip (x) {
  const t = remoteShown(x && x.remoteWorkspace)
  if (!t) return null
  return h('span', { class: 'remoteChip', title: tr('ทำงานบนเครื่องอื่นผ่าน ssh') + ' · ' + t }, '⇄ ' + t)
}

function sessionCard (sess) {
  const waiting = sess.status === 'needsInput'
  const resting = sess.status === 'idle' || sess.status === 'completed'
  const failed = !!sess.lastError && sess.live && sess.status === 'idle'
  const tone = failed ? 'err' : cliDone(sess) || resumable(sess) ? 'idle' : !sess.live ? 'off' : waiting ? 'ask' : resting ? 'idle' : 'work'
  const state = failed ? cliErrChip(sess.lastError) : cliDone(sess) ? statusLabel.completed
    : resumable(sess) ? tr('พัก')
      : !sess.live ? statusLabel.ended
    : waiting ? tr('รอคุณตอบ')
      : sess.status === 'completed' ? tr('เสร็จแล้ว')
        : sess.status === 'idle' ? tr('ว่าง')
          : activityLabel[sess.activityType]
  const subs = [subTallyText(sess), childTallyText(sess)].filter(Boolean).join(' · ')
  const revs = openReviewsOf(sess.sessionId).length
  const ava = h('div', { class: 'ava' }, avatarFace(sess))
  ava.style.background = 'color-mix(in srgb, ' + agentColor(sess) + ' 18%, transparent)'
  return h('button', {
    type: 'button',
    class: 'sCard' + (usable(sess) || cliDone(sess) ? '' : ' off'),
    'data-sid': sess.sessionId,
    onclick: () => select('session', sess.sessionId)
  },
  ava,
  h('div', { class: 'sMain' },
    h('b', null, nameOf(sess), roleBadge(sess.role), pmBadge(sess), creatorChip(sess)),
    h('span', { class: 'sMeta' },
      runtimeName[sess.runtimeType] + ' · ' + (sess.repoId || '—') + (sess.gitBranch ? ' · ' + sess.gitBranch : ''),
      sess.model ? h('span', { class: 'sModel', title: sess.model }, ' · 🧠 ' + modelName(sess.model)) : null),
    sess.remoteWorkspace ? h('span', { class: 'sRemote' }, remoteChip(sess)) : null,
    commandsLine(sess) ? h('small', { class: 'note sCmds' }, commandsLine(sess)) : null),
  h('div', { class: 'sRight' },
    h('em', { class: 'pill ' + tone, title: failed ? cliErrBanner(sess.lastError) : undefined }, failed ? icon('alert-s') : null, state),
    resumable(sess) ? h('small', { class: 'sleepTag', title: tr('agent นี้พักอยู่ — ส่งข้อความแล้ว agent จะทำงานต่อเอง') }, tr('หลับอยู่')) : null,
    h('span', { class: 'sNums' },
      pendingOf(sess.sessionId).length ? '⏳ ' + tr('รอส่ง ') + pendingOf(sess.sessionId).length + ' · ' : '',
      subs,
      subs && revs ? ' · ' : '',
      revs ? revs + tr(' รอตรวจ') : '',
      (subs || revs) ? ' · ' : '',
      ago(sess.lastEventAt))))
}

// A session opened from here (+ New session, or a job's fallback) whose agent
// has stopped stays on the List, by the name the user gave it, with how it
// ended and its last lines, until an admin removes it. One that simply
// vanished left the owner nothing to go on (2026-12-03). The tmux name is
// only in Details: users do not know tmux.
const cliName = { claude: 'Claude Code', codex: 'Codex CLI', agy: 'Antigravity' }
function endedState (e) {
  if (e.gone) return tr('ปิดไปแล้ว ไม่มีหน้าจอให้อ่าน')
  if (e.command) return tr('agent ไม่ได้รันอยู่ (') + e.command + ')'
  if (typeof e.exitStatus === 'number' && e.exitStatus !== 0) return tr('หยุดผิดปกติ (exit ') + e.exitStatus + ')'
  return tr('จบการทำงานแล้ว')
}

function endedCard (e) {
  const lines = e.lastLines && e.lastLines.length
    ? h('pre', { class: 'endedLines' }, e.lastLines.join('\n'))
    : h('small', { class: 'note' }, e.gone ? tr('tmux ปิด session นี้ไปแล้ว (เช่น เครื่องรีสตาร์ต) จึงไม่มีข้อความสุดท้ายให้ดู') : tr('ไม่มีข้อความบนหน้าจอ'))
  return h('div', { class: 'sCard static endedCard', 'data-sid': e.sessionId },
    h('div', { class: 'sMain' },
      h('b', null, e.displayName, creatorChip(e), remoteChip(e)),
      h('span', { class: 'sMeta' }, (cliName[e.provider] || e.provider) + ' · ' + (e.workspace || '—') + (e.branch ? ' · ' + e.branch : '')),
      lines,
      h('details', { class: 'endedMore' }, h('summary', null, tr('รายละเอียด')),
        h('dl', { class: 'kv' },
          h('dt', null, tr('โฟลเดอร์')), h('dd', { class: 'mono' }, e.workDir || '—'),
          e.branch ? h('dt', null, 'branch') : '', e.branch ? h('dd', { class: 'mono' }, e.branch) : '',
          h('dt', null, 'tmux'), h('dd', { class: 'mono' }, e.tmuxSession)),
        h('small', { class: 'note' }, tr('ลบออกจากรายการแล้ว worktree และ branch ยังอยู่ งานที่ agent ทำไว้ไม่หาย')))),
    h('div', { class: 'sRight' },
      h('em', { class: 'pill ' + (e.exitStatus > 0 ? 'ask' : 'off') }, endedState(e)),
      e.startedAt ? h('span', { class: 'sNums' }, tr('เปิดเมื่อ ') + ago(e.startedAt)) : '',
      isUser() ? '' : h('button', { type: 'button', class: 'ghost', onclick: () => doRemoveEnded(e) }, tr('ลบออกจากรายการ'))))
}

async function doRemoveEnded (e) {
  if (!await confirmBox(tr('ลบ ') + e.displayName + tr(' ออกจากรายการ?'), tr('จะปิดหน้าต่างที่ค้างไว้ของ session นี้และเอาออกจากรายการ worktree และ branch ยังอยู่'), (e.lastLines || []).join('\n'), tr('ลบออกจากรายการ'))) return
  act('/sessions/' + encodeURIComponent(e.sessionId) + '/remove', null, () => tr('ลบ ') + e.displayName + tr(' ออกจากรายการแล้ว'))
}

// doRemoveStopped: a stopped session off the lists; its conversation stays on
// the machine and it is listed again once it runs
async function doRemoveStopped (sess) {
  if (!await confirmBox(tr('ลบ ') + nameOf(sess) + tr(' ออกจากรายการ?'), tr('session นี้หยุดแล้ว จะเอาออกจากรายการ บทสนทนายังเก็บไว้ในเครื่อง ถ้าเปิดใช้อีกจะกลับมาในรายการเอง'), sess.title || '', tr('ลบออกจากรายการ'))) return
  const ok = await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/remove', null, () => tr('ลบ ') + nameOf(sess) + tr(' ออกจากรายการแล้ว'))
  if (ok) back()
}

// restartCommand is what starts a workspace's agent again on this machine,
// for an admin's Details; "session:window" names a window of a session.
function restartCommand (w) {
  const q = s => "'" + String(s).replace(/'/g, "'\\''") + "'"
  const i = w.tmuxSession.indexOf(':')
  return (i < 0
    ? 'tmux new-session -d -s ' + w.tmuxSession + ' -n agent -c ' + q(w.dir)
    : 'tmux new-window -t ' + w.tmuxSession.slice(0, i) + ' -n ' + w.tmuxSession.slice(i + 1) + ' -c ' + q(w.dir)) + ' <claude|codex|agy>'
}

// A configured workspace whose agent is not running is listed, not left out:
// work sent to it would reach no one.
function notRunningWorkspaces (list) {
  return (list || []).filter(w => !w.tmuxAlive || !w.agentReady).map(w => ({
    name: w.name,
    tmuxSession: w.tmuxSession,
    dir: w.dir,
    state: !w.tmuxAlive ? tr('ไม่ได้รัน') : tr('เปิดอยู่แต่ไม่มี agent'),
    hint: !w.dirExists
      ? tr('ไม่พบโฟลเดอร์ของ workspace นี้บนเครื่อง ให้ผู้ดูแลแก้ dir ใน workspaces.json')
      : tr('งานที่ส่งมาที่ workspace นี้จะไม่ถึง agent: กด + New session แล้วเลือก workspace นี้เพื่อเปิด agent ใหม่ หรือให้ผู้ดูแลเครื่องเริ่ม agent ของ workspace นี้อีกครั้ง'),
    command: restartCommand(w)
  }))
}

function workspaceOffCard (x) {
  return h('div', { class: 'sCard static wsOff' },
    h('div', { class: 'sMain' },
      h('b', null, x.name),
      h('small', { class: 'note' }, x.hint),
      isUser() ? '' : h('details', { class: 'endedMore' }, h('summary', null, tr('รายละเอียด')),
        h('dl', { class: 'kv' },
          h('dt', null, tr('โฟลเดอร์')), h('dd', { class: 'mono' }, x.dir),
          h('dt', null, 'tmux'), h('dd', { class: 'mono' }, x.tmuxSession),
          h('dt', null, tr('เปิดใหม่')), h('dd', { class: 'mono' }, x.command)))),
    h('div', { class: 'sRight' }, h('em', { class: 'pill off' }, x.state)))
}

function renderList () {
  const box = $('list')
  const rowR = run => h('tr', { tabindex: 0, onclick: () => select('run', run.id), onkeydown: e => { if (e.key === 'Enter') select('run', run.id) } },
    h('td', { class: 'mono' }, run.id),
    h('td', null, run.workspace),
    h('td', null, run.lost ? tr('ขาดการเชื่อมต่อ') : (runLabel[run.status] || run.status)),
    h('td', null, run.task.slice(0, 120)))
  const head = (...cols) => h('thead', null, h('tr', null, cols.map(c => h('th', null, c))))
  // the creator chip's filter (creatorChip)
  const mine = x => !st.creatorFilter || x.createdBy === st.creatorFilter
  const live = st.snap.sessions.filter(usable).filter(mine)
  const done = st.snap.sessions.filter(cliDone).filter(mine)
  const ended = st.snap.sessions.filter(x => !usable(x) && !cliDone(x)).filter(mine)
  const stopped = (st.snap.endedSessions || []).filter(mine)
  const offWs = notRunningWorkspaces(st.snap.workspaces)
  patch(box,
    st.creatorFilter ? h('p', { class: 'creatorFilter' }, tr('แสดงเฉพาะ session ที่เปิดโดย ') + st.creatorFilter + ' ', h('button', { type: 'button', class: 'ghost', onclick: () => { st.creatorFilter = ''; renderList() } }, tr('แสดงทั้งหมด'))) : '',
    h('h3', null, tr('Agent ที่ออนไลน์ (') + live.length + ')'),
    live.length ? h('div', { class: 'sCards' }, live.map(sessionCard)) : h('p', { class: 'note' }, tr('ยังไม่มี agent ที่ออนไลน์')),
    stopped.length ? h('h3', null, tr('Session ที่หยุดไปแล้ว (') + stopped.length + ')') : '',
    stopped.length ? h('div', { class: 'sCards' }, stopped.map(endedCard)) : '',
    offWs.length ? h('h3', null, tr('Workspace ที่ไม่ได้รัน (') + offWs.length + ')') : '',
    offWs.length ? h('div', { class: 'sCards' }, offWs.map(workspaceOffCard)) : '',
    done.length ? h('h3', null, tr('Session ที่เสร็จแล้ว (') + done.length + ')') : '',
    done.length ? h('div', { class: 'sCards' }, done.map(sessionCard)) : '',
    isUser() ? '' : h('h3', null, tr('งาน agcmd (') + st.snap.runs.length + ')'),
    isUser() ? '' : h('table', { class: 'runs' }, head('Run', 'Workspace', tr('สถานะ'), tr('งาน')), h('tbody', null, st.snap.runs.map(rowR))),
    h('h3', null, tr('Session ที่จบแล้ววันนี้ (') + ended.length + ')'),
    ended.length ? h('div', { class: 'sCards' }, ended.map(sessionCard)) : h('p', { class: 'note' }, tr('ยังไม่มี'))
  )
}

// ---------- inspector ----------
function targetFor (kind, id) {
  st.blockReason = ''
  if (kind === 'session') {
    const sess = allSessions().find(x => x.sessionId === id)
    if (sess && sess.dispatchVia) return sess.dispatchVia
    // a session the server routes to, or wakes, is a message target of its own
    // (composerSession), not a workspace; one to resume first offers Resume
    if (sess && (canMessage(sess) || resumeFirst(sess))) return ''
    // the server says why in plain words; it never names the plumbing
    if (sess && sess.messageBlocked) { st.blockReason = serverText(sess.messageBlocked); return '' }
    st.blockReason = (sess ? sess.displayName : tr('agent นี้')) + tr(' รับงานจากเว็บไม่ได้ — กด + เปิด session เพื่อเริ่มงานใหม่')
    return ''
  }
  const run = st.snap.runs.find(x => x.id === id)
  const w = run && st.snap.workspaces.find(x => x.name === run.workspace)
  return w && w.agentReady ? w.name : ''
}

// A phone has no room for a 380px column beside the stage, so the detail
// opens as a sheet there instead. It is the same panel element either way —
// openPanelSheet moves it rather than building a second one.
const isPhone = () => window.matchMedia('(max-width: 700px)').matches

async function select (kind, id) {
  if (isPhone()) openPanelSheet()
  st.target = targetFor(kind, id)
  setTimeout(updateComposerHint, 0)
  if (!st.sel || st.sel.id !== id) { st.chatSig = ''; st.inspKey = ''; st.attach = [] }
  st.sel = { kind, id }
  if (kind === 'session' || kind === 'sub') { st.follow = id; clearTimeout(st.followTimer); st.followTimer = null }
  st.detail = null
  st.runLog = null
  render()
  try {
    if (kind === 'session') st.detail = await api('/sessions/' + encodeURIComponent(id))
    else st.runLog = (await api('/runs/' + encodeURIComponent(id) + '/log')).lines
  } catch (e) { /* inspector shows what the snapshot has */ }
  if (st.sel && st.sel.id === id) renderInspector()
}

function renderInspector () {
  const box = $('insp')
  const sel = st.sel
  if (sel && sel.kind === 'session') {
    const sess = allSessions().find(x => x.sessionId === sel.id)
    if (sess) {
      const tab = st.tab || 'chat'
      const key = [sess.sessionId, charFor(sess.sessionId), tab, sess.prompt ? sess.prompt.question + sess.prompt.options.length + (sess.prompt.ask ? '|' + sess.prompt.ask.active + (sess.prompt.ask.review ? 'r' : '') + (sess.prompt.ask.questions || []).length + sess.prompt.ask.tabs.map(t => t.answered ? 1 : 0).join('') : '') : '', sess.status, sess.activityType, sess.messageVia, sess.stopVia, sess.live, sess.role, sess.pinnable, sess.pm, sess.model || '', sess.cliInstalled, sess.cliRestart].join('|')
      if (tab === 'chat' && st.inspKey === key && box.querySelector('.chatLog')) {
        refreshNotices(sess)
        updateChat()
        return
      }
      st.inspKey = key
      // The same session's panel redrawn (its state or prompt changed) keeps
      // its conversation and where the reader is in it, and the panel's own
      // scroll: only a new session starts at the foot of its chat.
      const oldLog = box.querySelector('.chatLog')
      const keepLog = tab === 'chat' && oldLog && oldLog.dataset.sid === sess.sessionId ? oldLog : null
      const top = box.scrollTop
      const logTop = keepLog ? keepLog.scrollTop : 0
      box.replaceChildren(...sessionPanel(sess, tab).flat().filter(Boolean))
      if (keepLog) {
        const fresh = box.querySelector('.chatLog')
        if (fresh) fresh.replaceWith(keepLog)
        keepLog.scrollTop = logTop
        box.scrollTop = top
        chatPin(keepLog) // the new panel may leave the chat a smaller box
      }
      if (tab === 'chat') updateChat(!keepLog)
      return
    }
  }
  st.inspKey = ''
  if (!sel && st.filter) return box.replaceChildren(...filterPanel(st.filter).flat().filter(Boolean))
  if (sel && sel.kind === 'sub') {
    const [pid, sid] = sel.id.split(':')
    const parent = allSessions().find(x => x.sessionId === pid)
    const sa = parent && (parent.subAgents || []).find(x => x.id === sid)
    if (sa) return box.replaceChildren(...subPanel(parent, sa).flat().filter(Boolean))
  }
  if (sel && sel.kind === 'run') {
    const run = st.snap.runs.find(x => x.id === sel.id)
    if (run) return box.replaceChildren(...runPanel(run).flat().filter(Boolean))
  }
  box.replaceChildren(...overviewPanel().flat().filter(Boolean))
}

function back () { stopFollow(); st.sel = null; st.blockReason = ''; st.chat = null; st.inspKey = ''; render(); updateComposerHint() }

function subPanel (parent, sa) {
  return [
    h('button', { type: 'button', class: 'ghost', onclick: back }, tr('← ภาพรวม')),
    h('h3', null, tr('Sub-agent · ดูได้อย่างเดียว')),
    h('h2', null, sa.description),
    h('dl', { class: 'kv' },
      h('dt', null, tr('ชนิด')), h('dd', null, sa.type || '—'),
      h('dt', null, tr('สถานะ')), h('dd', null, sa.status === 'running' ? tr('กำลังทำ · ') + (activityLabel[sa.activityType] || sa.activityType) : subStatusText(sa)),
      h('dt', null, tr('เริ่ม')), h('dd', null, fmtTime(sa.startedAt)),
      h('dt', null, tr('เสร็จ')), h('dd', null, fmtTime(sa.finishedAt)),
      h('dt', null, 'Tokens'), h('dd', null, 'Input ' + tokenText(sa.in) + ' · Output ' + tokenText(sa.out) + ' · ' + tr('แคช') + ' ' + tokenText(sa.cache)),
      h('dt', null, tr('โมเดล')), h('dd', null, subModelChip(sa) || '—', sa.model && !sa.model.startsWith('<') ? h('small', null, ' ' + sa.model) : null),
      h('dt', null, tr('เครื่องมือล่าสุด')), h('dd', null, sa.lastTool || '—'),
      h('dt', null, tr('อัปเดต')), h('dd', null, ago(sa.lastEventAt)),
      h('dt', null, tr('agent แม่')), h('dd', null, parent.displayName)
    ),
    sa.task ? h('div', { class: 'subBlock' }, h('h3', null, tr('งานที่ได้รับจาก agent แม่')), h('p', null, sa.task)) : null,
    sa.latest ? h('div', { class: 'subBlock' }, h('h3', null, tr('รายงานล่าสุด')), h('p', null, sa.latest)) : null,
    h('p', { class: 'note' }, tr('sub-agent ทำงานแทน agent แม่ และรายงานผลกลับไปที่ agent แม่ — สั่งงานแทรกไม่ได้ ถ้าจะสั่งให้พิมพ์ถึง agent แม่')),
    h('button', { type: 'button', class: 'pri', onclick: () => { st.tab = 'chat'; select('session', parent.sessionId) } }, tr('ไปที่ agent แม่: ') + parent.displayName)
  ]
}

// allSessions: the List's sessions and the ones folded under their parent
// (a session another session opened), so a child's own page still opens.
function allSessions () {
  if (!st.snap) return []
  return (st.snap.sessions || []).concat(st.snap.foldedSessions || [])
}

// childTallyText: "2 sessions it opened (1 working)" from the server's childTally
function childTallyText (sess) {
  const t = sess.childTally
  const total = t ? (t.running || 0) + (t.done || 0) : 0
  if (!total) return ''
  return total + tr(' session ย่อย') + (t.running ? ' (' + tr('ทำอยู่ ') + t.running + ')' : '')
}

function childCards (sess) {
  const kids = sess.childSessions || []
  if (!kids.length) return null
  return h('div', { class: 'subCards' }, kids.map(k => h('button', { type: 'button', class: 'subCard ' + (k.live ? 'run' : 'done'), onclick: () => { st.tab = 'chat'; select('session', k.sessionId) } },
    h('div', { class: 'subTop' }, h('i'), h('b', null, k.name || k.sessionId), h('em', null, !k.live ? tr('เสร็จแล้ว') : k.status === 'running' ? tr('กำลังทำ') : tr('ว่าง'))),
    h('small', null, (runtimeName[k.agent === 'codex' ? 'codexCli' : k.agent === 'claude' ? 'claudeCode' : ''] || k.agent || '') + (k.startedAt ? ' · ' + tr('เริ่ม') + ' ' + fmtTime(k.startedAt) : '')),
    k.title ? h('p', null, k.title) : null)))
}

// subTally: how many sub-agents a main agent launched, running and finished
// (the server's subAgentTally; an older server sends only the list).
function subTally (sess) {
  const t = sess.subAgentTally
  if (t) return { running: t.running || 0, done: t.done || 0, total: (t.running || 0) + (t.done || 0) }
  const subs = sess.subAgents || []
  const running = subs.filter(x => x.status === 'running').length
  return { running, done: subs.length - running, total: subs.length }
}

// subTallyText: "3 sub-agents (1 running)"
function subTallyText (sess) {
  const t = subTally(sess)
  if (!t.total) return ''
  return t.total + tr(' ตัวช่วย') + (t.running ? ' (' + tr('ทำอยู่ ') + t.running + ')' : '')
}

// subModelShort: "Haiku 5.5" for the model a sub-agent ran on; '' before its
// first reply and for what is not a model ("<synthetic>"). The full id is the chip's tooltip.
function subModelShort (sa) {
  const m = sa && typeof sa.model === 'string' ? sa.model.trim() : ''
  if (!m || m[0] === '<') return ''
  return modelName(m.replace(/\[.*$/, ''))
}

// subModelTier: small | mid | top | ''. The server's modelTier (the admin's
// tiers) when it sends one; an older server sends none, so guess by the family.
function subModelTier (sa) {
  if (!sa || !subModelShort(sa)) return ''
  if (typeof sa.modelTier === 'string') return sa.modelTier
  const f = /^(?:claude-)?(haiku|sonnet|opus|fable)(?:-|$)/.exec(sa.model)
  return f ? { haiku: 'small', sonnet: 'mid', opus: 'top', fable: 'top' }[f[1]] : ''
}

function subModelChip (sa) {
  const txt = subModelShort(sa)
  if (!txt) return null
  const tier = subModelTier(sa)
  return h('span', { class: 'modelChip' + (tier ? ' tier-' + tier : ''), title: sa.model }, txt)
}

// subTierText: "small 3 · mid 1 · top 0"; '' when no sub-agent has a model yet
function subTierText (sess) {
  const subs = (sess && sess.subAgents) || []
  const t = sess && sess.subAgentTally && sess.subAgentTally.tiers
  let n
  if (t) n = { small: t.small || 0, mid: t.mid || 0, top: t.top || 0 }
  else {
    n = { small: 0, mid: 0, top: 0 }
    for (const sa of subs) { const k = subModelTier(sa); if (k) n[k]++ }
  }
  if (!subs.some(sa => subModelShort(sa))) return ''
  return 'small ' + n.small + ' · mid ' + n.mid + ' · top ' + n.top
}

function subStatusText (sa) {
  return sa.status === 'done' ? tr('เสร็จแล้ว') : sa.status === 'stale' ? tr('เงียบไป') : (activityLabel[sa.activityType] || tr('กำลังทำ'))
}

// subWhenText: started and finished times, and tokens (input · output)
function subWhenText (sa) {
  return tr('เริ่ม') + ' ' + fmtTime(sa.startedAt) + (sa.finishedAt ? ' · ' + tr('เสร็จ') + ' ' + fmtTime(sa.finishedAt) : '') +
    ' · ' + tokenText(sa.in) + ' / ' + tokenText(sa.out) + ' / ' + tokenText(sa.cache) + ' tokens'
}

function subCards (sess) {
  const subs = sess.subAgents || []
  if (!subs.length) return null
  const tiers = subTierText(sess)
  return h('div', { class: 'subCards' }, tiers ? h('small', { class: 'subTiers' }, tiers) : null, subs.map(sa => h('button', { type: 'button', class: 'subCard ' + (sa.status === 'running' ? 'run' : 'done'), onclick: () => select('sub', sess.sessionId + ':' + sa.id) },
    h('div', { class: 'subTop' }, h('i'), h('b', null, sa.description || sa.type), subModelChip(sa), h('em', null, subStatusText(sa) + (sa.status === 'running' && sa.lastTool ? ' · ' + sa.lastTool : ''))),
    h('small', null, (sa.type ? sa.type + ' · ' : '') + subWhenText(sa)),
    sa.task ? h('p', null, h('u', null, tr('งาน: ')), sa.task) : null,
    sa.latest ? h('p', { class: 'latest' }, h('u', null, tr('ล่าสุด: ')), sa.latest) : null)))
}

function subList (sess) {
  const subs = sess.subAgents || []
  if (!subs.length) return null
  return h('div', { class: 'tl' }, h('h3', null, tr('Sub-agents ที่ช่วยอยู่ (') + subTally(sess).total + tr(') · ดูได้อย่างเดียว'), subTierText(sess) ? h('small', { class: 'subTiers' }, ' · ' + subTierText(sess)) : null),
    subs.map(sa => h('div', null, h('span', null, sa.status === 'running' ? '●' : '✓'), h('span', null, (sa.type ? sa.type + ' · ' : '') + sa.description + (sa.lastTool ? ' — ' + sa.lastTool : '')), subModelChip(sa))))
}

// The admin puts one of the main service's own sessions on the guard's admin
// list by hand, or takes it off (adminlist.go). Room sessions get admin from
// their room's duty, so the service marks only its own as pinnable; a user
// never sees this.
function adminToggle (sess) {
  if (isUser() || st.as || !sess.pinnable) return null
  const on = sess.role !== 'admin'
  return h('button', { type: 'button', class: on ? 'pill work' : 'pill ask', title: tr('รายชื่อ admin ที่ guard ของเครื่องอ่าน (protected.json)'), onclick: () => setSessionAdmin(sess, on) }, on ? tr('ตั้งเป็น admin') : tr('เลิกเป็น admin'))
}
async function setSessionAdmin (sess, on) {
  const body = on
    ? tr('session นี้จะอยู่ในรายชื่อ admin (protected.json) ที่ guard ของเครื่องอ่าน ผู้ใช้จะเห็นแค่ว่ามี session นี้ และ /clear ใน session เดิมจะยังเป็น admin ต่อ')
    : tr('session นี้จะออกจากรายชื่อ admin ที่ guard อ่าน')
  if (!await confirmBox(on ? tr('ตั้งเป็น admin') : tr('เลิกเป็น admin'), body, nameOf(sess), on ? tr('ตั้งเป็น admin') : tr('เลิกเป็น admin'))) return
  act('/sessions/' + encodeURIComponent(sess.sessionId) + '/admin', { on },
    r => r.admin === on ? nameOf(sess) + (on ? tr(' เป็น admin แล้ว') : tr(' ไม่เป็น admin แล้ว')) : nameOf(sess) + tr(' ยังเป็น admin เพราะอยู่ใน workspace ที่ป้องกันไว้ และบทบาทของคุณคือ admin'))
}

// The PM session: the one session the admin makes this machine's PM. The badge
// and the button are for the admin only; a user's session list never carries sess.pm.
function pmBadge (sess) {
  if (!sess.pm) return null
  return h('span', { class: 'roleBadge role-admin', title: tr('session นี้เป็น PM ของเครื่อง รับงานจาก admin แล้วส่งต่อให้ worker') }, 'PM')
}
function pmToggle (sess) {
  if (isUser() || st.as || sess.protected || !sess.live) return null
  return h('button', { type: 'button', class: sess.pm ? 'pill ask' : 'pill work', title: tr('session นี้จะรับงานจาก admin แล้วส่งต่อให้ worker ของเครื่อง'), onclick: () => setPMSession(sess, !sess.pm) }, sess.pm ? tr('เลิกเป็น PM') : tr('ตั้งเป็น PM'))
}
async function setPMSession (sess, on) {
  const body = on
    ? tr('session นี้จะอ่านบรีฟแล้วส่งงานให้ worker ของเครื่อง และ PM มีได้ครั้งละ 1 session')
    : tr('session นี้จะหยุดเป็น PM')
  if (!await confirmBox(on ? tr('ตั้งเป็น PM') : tr('เลิกเป็น PM'), body, nameOf(sess), on ? tr('ตั้งเป็น PM') : tr('เลิกเป็น PM'))) return
  act('/pm/session', { sessionId: sess.sessionId, on },
    r => nameOf(sess) + (r.pm === sess.sessionId ? tr(' เป็น PM แล้ว') + (r.delivered ? '' : tr(' · ส่งข้อความไม่ได้ ลองใหม่อีกครั้ง')) : tr(' ไม่ได้เป็น PM แล้ว')))
}

function sessionHeader (sess) {
  const ava = h('button', { type: 'button', class: 'ava avaPick', title: tr('เปลี่ยนตัวละคร'), 'aria-label': tr('เปลี่ยนตัวละคร'), onclick: () => openCharPicker(sess) }, avatarFace(sess))
  ava.style.background = 'color-mix(in srgb, ' + agentColor(sess) + ' 18%, transparent)'
  const stateDot = h('i')
  stateDot.style.background = sess.lastError && sess.live && sess.status === 'idle' ? 'var(--rose)' : !sess.live ? 'var(--line)' : sess.status === 'running' ? 'var(--brand)' : sess.status === 'needsInput' ? 'var(--amber)' : 'var(--muted)'
  return [
    // one row (owner, 2026-12-09): the back arrow, the session, its chips,
    // the model and mode controls and the bell; a narrow pane wraps it
    h('div', { class: 'sessTop' },
      h('button', { type: 'button', class: 'ghost backBtn', title: tr('← ภาพรวม'), 'aria-label': tr('← ภาพรวม'), onclick: back }, '←'),
      h('div', { class: 'who' }, ava, h('div', null,
        h('h2', { class: 'nameRow' }, h('span', null, nameOf(sess)), pmBadge(sess), creatorChip(sess), remoteChip(sess),
          sess.readOnly || sess.protected && isUser() ? null : h('button', { type: 'button', class: 'ghost renameBtn', title: tr('เปลี่ยนชื่อที่แสดงในเว็บ'), 'aria-label': tr('เปลี่ยนชื่อ'), onclick: () => renameSession(sess) }, '✎')),
        h('p', null, runtimeName[sess.runtimeType] + ' · ' + (sess.repoId || '—')))),
      h('div', { class: 'state' + (sess.lastError && sess.live && sess.status === 'idle' ? ' err' : ''), title: sess.lastError && sess.live && sess.status === 'idle' ? cliErrBanner(sess.lastError) : undefined }, stateDot, stateText(sess),
        !sess.live && sess.runtimeType === 'claudeCode' && sess.cwd ? h('button', { type: 'button', class: 'pill work', title: tr('เปิดบทสนทนานี้ต่อ โดยไม่พิมพ์ข้อความเข้าไป'), onclick: () => doResume(sess) }, tr('เปิดต่อ')) : null,
        !sess.live && !isUser() ? h('button', { type: 'button', class: 'ghost', title: tr('เอาออกจากรายการ บทสนทนายังเก็บไว้ในเครื่อง'), onclick: () => doRemoveStopped(sess) }, tr('ลบออกจากรายการ')) : null,
        adminToggle(sess),
        pmToggle(sess),
        (sess.subAgents || []).length
        ? h('button', { type: 'button', class: 'pill work subToggle' + (st.subsOpen ? ' on' : ''), 'aria-expanded': String(!!st.subsOpen), onclick: () => { st.subsOpen = !st.subsOpen; st.inspKey = ''; renderInspector() } }, subTallyText(sess) + ' ' + (st.subsOpen ? '▴' : '▾'))
        : null,
        (sess.childSessions || []).length
          ? h('button', { type: 'button', class: 'pill work subToggle' + (st.kidsOpen ? ' on' : ''), 'aria-expanded': String(!!st.kidsOpen), onclick: () => { st.kidsOpen = !st.kidsOpen; st.inspKey = ''; renderInspector() } }, childTallyText(sess) + ' ' + (st.kidsOpen ? '▴' : '▾'))
          : null),
      modelRow(sess), modeSwitch(sess), noticesCtl(sess)),
    st.subsOpen ? subCards(sess) : null,
    st.kidsOpen ? childCards(sess) : null,
    promptBox(sess)
  ]
}

// The session's notices: its open review pages and the agent's live line.
// They stacked one full-width row each above the conversation and left it
// three readable lines (owner, 2026-12-04), so they are one bell in the pane
// header with a number, and a list that opens from it. The number is the open
// reviews plus the live line when it is new since the list was last opened.
function sessionNotices (sess) {
  const items = openReviewsOf(sess.sessionId).map(r => ({ kind: 'review', id: r.id, title: r.title }))
  const d = sess.doing && sess.live && sess.status === 'running' ? sess.doing : null
  if (d) items.push({ kind: 'event', text: d.detail, at: d.at })
  return items
}
function noticesUnread (sess, items) {
  const seen = (st.noticeSeen || {})[sess.sessionId]
  return items.filter(x => x.kind === 'review' || x.at !== seen).length
}
function noticesCtl (sess) {
  const items = sessionNotices(sess)
  if (!items.length) return null
  const sid = sess.sessionId
  const open = st.noticesOpen === sid
  const n = noticesUnread(sess, items)
  const label = tr('การแจ้งเตือนของ session นี้')
  const badge = n ? h('span', { class: 'noticesBadge', 'aria-hidden': 'true' }, String(n)) : null
  const btn = h('button', { type: 'button', class: 'noticesBtn', title: label, 'aria-label': label + (n ? ' (' + n + ')' : ''), 'aria-haspopup': 'true', 'aria-expanded': String(open), onclick: () => toggleNotices(sess, !(st.noticesOpen === sid)) }, '🔔', badge)
  const row = x => x.kind === 'review'
    ? h('button', { type: 'button', class: 'noticeItem rev', title: x.title, onclick: () => { closeNotices(); openReview(x.id) } }, h('span', null, x.title), h('em', null, tr('เปิดตรวจ →')))
    : h('div', { class: 'noticeItem ev' }, h('i'), h('span', null, x.text), h('small', null, ago(x.at)))
  const reviews = items.filter(x => x.kind === 'review').length
  const pop = h('div', { class: 'noticesPop', role: 'group', 'aria-label': label, tabindex: '-1', hidden: !open },
    reviews ? h('b', { class: 'noticesHead' }, tr('🧪 รอคุณตรวจงาน'), ' (' + reviews + ')') : null,
    items.map(row))
  return h('div', { class: 'notices', 'data-sig': [sid, open, n, items.map(x => x.kind === 'review' ? x.id + x.title : x.at + x.text).join('|')].join('#'), onkeydown: e => {
    if (e.key !== 'Escape' || st.noticesOpen !== sid) return
    e.preventDefault()
    e.stopPropagation()
    closeNotices(true)
  } }, btn, pop)
}
function toggleNotices (sess, open) {
  if (!open) return closeNotices(true)
  st.noticesOpen = sess.sessionId
  // opening the list is reading the live line
  const ev = sessionNotices(sess).find(x => x.kind === 'event')
  if (ev) (st.noticeSeen = st.noticeSeen || {})[sess.sessionId] = ev.at
  refreshNotices(sess)
  const pop = document.querySelector('.notices .noticesPop')
  if (pop) (pop.querySelector('button') || pop).focus()
}
function closeNotices (focusBtn) {
  if (!st.noticesOpen) return
  const sess = st.snap && allSessions().find(x => x.sessionId === st.noticesOpen)
  st.noticesOpen = ''
  if (sess) refreshNotices(sess)
  const btn = document.querySelector('.notices .noticesBtn')
  if (focusBtn && btn) btn.focus()
}
// Swaps the bell for a fresh one when what it shows changed, without
// rebuilding the pane (the conversation keeps its place).
function refreshNotices (sess) {
  const bar = $('insp').querySelector('.sessTop')
  if (!bar) return
  const old = bar.querySelector('.notices')
  const now = noticesCtl(sess)
  if (old && now && old.dataset.sig === now.dataset.sig) return
  if (old) old.remove()
  if (now) bar.append(now)
}
document.addEventListener('pointerdown', e => {
  if (st.noticesOpen && !(e.target.closest && e.target.closest('.notices'))) closeNotices(false)
})

// A question on the agent's screen, with its choices as buttons.
function promptBox (sess) {
  const p = sess.prompt
  if (!p || sess.readOnly || (sess.protected && isUser())) return null
  if (p.ask) return askBox(sess, p)
  const view = promptView(p)
  const pick = o => onceFor('answer:' + sess.sessionId, async () => {
    if (!await confirmBox(tr('ตอบ agent'), p.question || '', o.n + '. ' + o.label + (o.detail ? '\n' + o.detail : ''), tr('เลือกข้อนี้'))) return
    await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/answer', { option: o.n, sendId: newSendId() }, () => tr('ตอบแล้ว: ') + o.n + '. ' + o.label)
  })
  if (p.trust && !p.readOnly) return trustBox(p, pick)
  return h('div', { class: 'promptBox' },
    h('b', null, tr('agent ถามและรอคำตอบ')),
    p.question ? h('p', null, p.question) : null,
    // a menu with a search box or a slider: shown, picked in the terminal
    p.readOnly ? h('small', null, p.note || '') : null,
    // a menu driven with keys: the whole screen and the keys that move in it
    view.keypad ? menuKeys(sess, view.screen) : null,
    ...(view.showOptions ? p.options : []).map(o => h('button', { type: 'button', class: 'ghost', disabled: !!o.needsText || !!p.readOnly, title: o.needsText ? tr('ข้อนี้ต้องพิมพ์ข้อความ ตอบใน terminal') : '', onclick: () => pick(o) },
      h('b', null, o.n + '. ' + o.label), o.detail ? h('small', null, o.detail) : null)))
}

// Claude Code's folder-trust question as two real buttons with a warning that
// names the folder. Each button answers through the same endpoint as any other
// menu (pick: the service moves the cursor and presses Enter on the row, never
// a bare Enter on "No, exit").
function trustBox (p, pick) {
  const yes = p.options.find(o => /^Yes, I trust this folder/.test(o.label))
  const no = p.options.find(o => /^No, exit/.test(o.label))
  const folder = (p.trust && p.trust.folder) || ''
  return h('div', { class: 'promptBox trustBox' },
    h('b', null, tr('agent ถามและรอคำตอบ')),
    h('p', null, tr('Claude Code ถามว่าเชื่อถือโฟลเดอร์นี้หรือไม่')),
    folder ? h('code', { class: 'trustFolder' }, folder) : null,
    h('p', { class: 'trustWarn' }, tr('เชื่อถือแล้ว Claude Code จะอ่าน แก้ไข และรันไฟล์ในโฟลเดอร์นี้ได้ เลือกเมื่อเชื่อถือโฟลเดอร์นี้จริงเท่านั้น')),
    p.trust.home ? h('p', { class: 'trustHome' }, tr('นี่คือโฟลเดอร์หลักของผู้ใช้ (home): Yes มีผลเฉพาะ session นี้เท่านั้น')) : null,
    h('div', { class: 'trustBtns' },
      yes ? h('button', { type: 'button', class: 'pri trustYes', onclick: () => pick(yes) }, 'Yes, I trust this folder') : null,
      no ? h('button', { type: 'button', class: 'trustNo', onclick: () => pick(no) }, 'No, exit') : null))
}

// What the card shows for a prompt: the menu's screen, whether it is a menu
// driven with keys, and whether its numbered options are trustworthy enough to
// show (the service sends none for a partial menu).
function promptView (p) {
  return { screen: p.screen || '', keypad: !!p.keypad, showOptions: !p.partial }
}

// The keys a focused menu takes from the keyboard, named as the service names
// them. Shift+Tab is BTab; plain Tab keeps moving focus. Anything else is null.
function menuKeyFor (e) {
  switch (e.key) {
    case 'ArrowUp': return 'Up'
    case 'ArrowDown': return 'Down'
    case 'ArrowLeft': return 'Left'
    case 'ArrowRight': return 'Right'
    case 'Enter': return 'Enter'
    case 'Escape': return 'Escape'
    case 'Tab': return e.shiftKey ? 'BTab' : null
    case 'PageUp': return 'PageUp'
    case 'PageDown': return 'PageDown'
    default: return null
  }
}

// A menu the agent shows in the terminal (Claude Code's /mcp, for one): the
// whole screen, scrolled, and a row of the keys that move through it. The
// screen is focusable, so the same keys work from the keyboard. One key at a
// time; the screen is read again about 400 ms after each press.
function menuKeys (sess, screen) {
  const id = sess.sessionId
  const row = h('div', { class: 'menuKeys' })
  const press = key => onceFor('menu:' + id, async () => {
    const btns = [...row.querySelectorAll('button')]
    btns.forEach(b => { b.disabled = true })
    try {
      await api('/sessions/' + encodeURIComponent(id) + '/keys', { method: 'POST', body: { key } })
      await new Promise(r => setTimeout(r, 400))
      poll()
    } catch (e) {
      if (e.message === 'auth') return
      if (e.status === 409) toast(tr('ไม่มีเมนูบนหน้าจอแล้ว'), false)
      else if (e.code === 'AIAGENT_SLOW_DOWN') toast(tr('กดเร็วเกินไป รอสักครู่แล้วกดใหม่'), false)
      else toast(tr('ส่งไม่สำเร็จ: ') + e.message, true)
      poll()
    } finally {
      btns.forEach(b => { b.disabled = false })
    }
  })
  const key = (label, name, title) => h('button', { type: 'button', class: 'ghost menuKey', title: tr(title), 'aria-label': tr(title), onclick: () => press(name) }, label)
  row.append(
    key('↑', 'Up', 'เลื่อนขึ้น'),
    key('↓', 'Down', 'เลื่อนลง'),
    key('←', 'Left', 'เลื่อนซ้าย'),
    key('→', 'Right', 'เลื่อนขวา'),
    key('⏎ Enter', 'Enter', 'เลือกรายการนี้'),
    key('Back (Esc)', 'Escape', 'ย้อนกลับ'),
    key('Tab', 'Tab', 'ไปแท็บถัดไป'),
    key('PgUp', 'PageUp', 'หน้าขึ้น'),
    key('PgDn', 'PageDown', 'หน้าลง'))
  const pre = h('pre', { class: 'promptScreen', tabindex: 0, 'aria-label': tr('หน้าจอของเมนู ใช้ลูกศร Enter และ Esc ได้'), onkeydown: e => {
    const name = menuKeyFor(e)
    if (!name) return
    e.preventDefault()
    press(name)
  } }, screen)
  return h('div', { class: 'menuBox' }, pre, row)
}

// Claude Code's AskUserQuestion: every question at once (radio for one
// choice, boxes for several, a line for "Type something"), one Send for all of
// them, and "Chat about this" on its own. What the user picked is kept per
// session for as long as the same questions are on screen, and dropped as
// soon as they change. The service presses the keys and checks the screen
// before each one (ask.go).
const askPicks = new Map()

// askQuestions is every question the page can answer: all of them when the
// transcript gave them, else only the one on screen.
function askQuestions (p) {
  const a = p.ask
  if (a.questions && a.questions.length) {
    return a.questions.map((q, i) => ({ tab: i, header: q.header, question: q.question, multi: !!q.multiSelect, freeText: !!q.freeText, options: q.options }))
  }
  if (a.review || a.active < 0 || a.active >= a.tabs.length) return []
  return [{
    tab: a.active,
    header: a.header,
    question: a.question,
    multi: !!a.multiSelect,
    freeText: !!a.textOption,
    options: p.options.filter(o => o.n !== a.textOption).map(o => ({ label: o.label, detail: o.detail }))
  }]
}

function askStateFor (sess, p, qs) {
  const sig = JSON.stringify([p.ask.tabs.map(t => t.header), qs.map(q => [q.tab, q.question, q.options.map(o => o.label)])])
  let st0 = askPicks.get(sess.sessionId)
  if (!st0 || st0.sig !== sig) {
    st0 = { sig, picks: {}, sendId: '', sentBody: '' }
    // what the screen already shows ticked on the question in front
    const a = p.ask
    const on = qs.find(q => q.tab === a.active)
    if (on && on.multi) {
      const sel = p.options.filter(o => o.selected && o.n !== a.textOption).map(o => o.label)
      if (sel.length) st0.picks[on.tab] = { options: sel, text: '' }
    }
    askPicks.set(sess.sessionId, st0)
  }
  return st0
}

function askAnswered (pk) { return !!pk && ((pk.options || []).length > 0 || !!(pk.text || '').trim()) }

function askBox (sess, p) {
  const a = p.ask
  // on the Submit tab the answers are in already: show them and confirm
  const qs = a.review ? [] : askQuestions(p)
  const state = askStateFor(sess, p, qs)
  const tabs = a.tabs.map(t => t.header)
  const path = '/sessions/' + encodeURIComponent(sess.sessionId) + '/answer'
  const sendBtn = h('button', { type: 'button', class: 'pri askSend' }, a.review && !qs.length ? tr('ยืนยันส่งคำตอบ') : tr('ส่งคำตอบ'))
  const note = h('small', { class: 'askNote' })
  // questions on other tabs that this page cannot show must already be answered
  const othersDone = a.tabs.every((t, i) => t.answered || qs.some(q => q.tab === i))
  const refresh = () => {
    const missing = qs.filter(q => !askAnswered(state.picks[q.tab])).map(q => q.header)
    let why = ''
    if (missing.length) why = tr('ยังไม่ได้ตอบ: ') + missing.join(', ')
    else if (!othersDone) why = tr('มีคำถามที่ต้องตอบใน terminal ก่อน')
    else if (a.review && !qs.length && a.unanswered) why = tr('ยังมีคำถามที่ยังไม่ได้ตอบ')
    sendBtn.disabled = !!why
    note.textContent = why
  }
  const body = () => {
    const answers = qs.map(q => {
      const pk = state.picks[q.tab] || {}
      return { tab: q.tab, question: q.question, options: pk.options || [], text: (pk.text || '').trim() }
    })
    return { tabs, answers, submit: othersDone }
  }
  const send = () => onceFor('answer:' + sess.sessionId, async () => {
    const ask = body()
    const summary = ask.answers.map(x => qs.find(q => q.tab === x.tab).header + ': ' + x.options.concat(x.text ? [x.text] : []).join(', ')).join('\n')
    if (!await confirmBox(tr('ตอบ agent'), tr('ส่งคำตอบทั้งหมดนี้ให้ agent'), summary || (a.summary || []).map(x => x.question + ': ' + x.answer).join('\n'), tr('ส่งคำตอบ'))) return
    // the same answers sent again reuse their id: the service then answers
    // with the first result instead of pressing the keys twice
    const key = JSON.stringify(ask)
    if (state.sentBody !== key) { state.sentBody = key; state.sendId = newSendId() }
    await sendOnce(sendBtn, sendBtn, () => act(path, { ask, sendId: state.sendId }, () => tr('ส่งคำตอบแล้ว')))
  })
  sendBtn.addEventListener('click', send)
  const chat = () => onceFor('answer:' + sess.sessionId, async () => {
    if (!await confirmBox(tr('คุยเรื่องนี้'), tr('agent จะยกเลิกคำถามชุดนี้แล้วถามว่าอยากคุยเรื่องอะไร คำตอบที่เลือกไว้จะไม่ถูกส่ง'), '', tr('คุยเรื่องนี้'))) return
    await act(path, { ask: { tabs, chat: true }, sendId: newSendId() }, () => tr('เลือก "คุยเรื่องนี้" แล้ว พิมพ์ต่อในช่องข้อความได้เลย'))
  })

  const name = 'ask-' + sess.sessionId
  const questionBox = q => {
    const pk = state.picks[q.tab] || (state.picks[q.tab] = { options: [], text: '' })
    const kind = q.multi ? 'checkbox' : 'radio'
    const set = (label, on) => {
      if (q.multi) pk.options = on ? pk.options.filter(x => x !== label).concat([label]) : pk.options.filter(x => x !== label)
      else { pk.options = on ? [label] : []; if (on) { pk.text = ''; textIn.value = '' } }
      refresh()
    }
    const textIn = h('input', { type: 'text', class: 'askText', maxlength: '500', placeholder: tr('พิมพ์คำตอบเอง'), 'aria-label': tr('พิมพ์คำตอบเอง') + ' · ' + q.header })
    textIn.value = pk.text || ''
    textIn.addEventListener('input', () => {
      pk.text = textIn.value.replace(/[\r\n]+/g, ' ')
      // one choice: typing replaces the picked option
      if (!q.multi && pk.text.trim()) {
        pk.options = []
        for (const r of box.querySelectorAll('input[type=radio]')) r.checked = false
      }
      refresh()
    })
    const tab = a.tabs[q.tab] || {}
    const box = h('fieldset', { class: 'askQ' + (q.tab === a.active ? ' on' : '') },
      h('legend', null, (tab.answered ? '☒ ' : '☐ ') + q.header, q.multi ? h('small', null, tr(' · เลือกได้หลายข้อ')) : null),
      h('p', null, q.question),
      ...q.options.map(o => {
        const inp = h('input', { type: kind, name: name + '-' + q.tab, value: o.label })
        inp.checked = pk.options.includes(o.label)
        inp.addEventListener('change', () => set(o.label, inp.checked))
        return h('label', { class: 'askOpt' }, inp,
          h('span', null, h('b', null, o.label), o.detail ? h('small', null, o.detail) : null, o.preview ? h('pre', { class: 'askPreview' }, o.preview) : null))
      }),
      q.freeText ? textIn : null)
    return box
  }

  const reviewList = a.review && !qs.length
    ? h('ul', { class: 'askSummary' }, (a.summary || []).map(x => h('li', null, h('span', null, x.question), h('b', null, '→ ' + x.answer))))
    : null
  refresh()
  return h('div', { class: 'promptBox askBox' },
    h('b', null, tr('agent ถามและรอคำตอบ')),
    a.tabs.length > 1 ? h('p', { class: 'askTabs' }, a.tabs.map(t => (t.answered ? '☒ ' : '☐ ') + t.header).join('  ·  ')) : null,
    reviewList ? h('p', null, tr('คำตอบอยู่ที่หน้าสรุปแล้ว รอกดยืนยันส่ง')) : null,
    reviewList,
    ...qs.map(questionBox),
    // the note says why Send is off, so it stays beside it in the sticky row
    h('div', { class: 'btns askBtns' }, sendBtn,
      a.chat && !a.review ? h('button', { type: 'button', class: 'ghost', onclick: chat }, tr('คุยเรื่องนี้')) : null,
      note))
}

function sessionTabs () {
  return h('div', { class: 'tabs', role: 'tablist' },
    h('button', { type: 'button', role: 'tab', class: (st.tab || 'chat') === 'chat' ? 'on' : '', 'aria-selected': String((st.tab || 'chat') === 'chat'), onclick: () => { st.tab = 'chat'; st.inspKey = ''; renderInspector() } }, tr('บทสนทนา')),
    h('button', { type: 'button', role: 'tab', class: st.tab === 'detail' ? 'on' : '', 'aria-selected': String(st.tab === 'detail'), onclick: () => { st.tab = 'detail'; st.inspKey = ''; renderInspector() } }, tr('รายละเอียด')))
}

function sessionPanel (sess, tab) {
  if (tab === 'chat') return [...sessionHeader(sess), h('div', { class: 'chatFrame' }, sessionTabs(), chatPanel(sess))]
  const ws = sess.dispatchVia && st.snap.workspaces.find(w => w.name === sess.dispatchVia)
  const usage = sess.usage || {}
  let tokens = tr('ไม่ได้นับ')
  if (usage.source !== 'notCounted') tokens = num(usage.inputTokens) + tr(' เข้า · ') + num(usage.outputTokens) + tr(' ออก · cache ') + num(usage.cachedTokens) + (usage.complete ? '' : tr(' (กำลังนับ… ยังไม่ครบ)'))
  const tl = (st.detail && st.detail.session.sessionId === sess.sessionId) ? st.detail.timeline : null
  const reach = resumable(sess) ? tr('ได้ — agent พักอยู่ ส่งแล้วจะทำงานต่อเอง')
    : sess.messageVia ? tr('ได้') : tr('ไม่ได้ — ') + (sess.messageBlocked || tr('ไม่มีช่องทางที่ปลอดภัย'))
  return [
    ...sessionHeader(sess),
    sessionTabs(),
    sess.title ? h('p', null, sess.title) : null,
    h('dl', { class: 'kv' },
      h('dt', null, 'Session'), h('dd', { class: 'mono', title: sess.sessionId }, shortId(sess.sessionId)),
      h('dt', null, tr('เจ้าของ')), h('dd', null, sess.owner, sessPreviewRoom(sess) ? [' ', h('button', { type: 'button', class: 'ghost', title: tr('หน้าที่ agent ของห้องกำลังสร้าง'), onclick: () => openPreview(sessPreviewRoom(sess)) }, tr('🖥 พรีวิว'))] : null),
      h('dt', null, tr('โฟลเดอร์')), h('dd', { class: 'mono' }, sess.cwd || '—'),
      h('dt', null, 'Branch'), h('dd', { class: 'mono' }, sess.gitBranch || '—'),
      sess.remoteWorkspace ? [h('dt', null, tr('เครื่องที่ทำงาน (ssh)')), h('dd', { class: 'mono' }, remoteShown(sess.remoteWorkspace))] : null,
      h('dt', null, tr('เริ่ม')), h('dd', null, sess.startedAt ? fmtTime(sess.startedAt) + ' · ' + ago(sess.startedAt) : '—'),
      h('dt', null, tr('เหตุการณ์ล่าสุด')), h('dd', null, ago(sess.lastEventAt)),
      h('dt', null, tr('หลักฐาน')), h('dd', null, (evidenceLabel[sess.liveEvidence] || sess.liveEvidence) + (sess.pid ? ' · pid ' + sess.pid : '')),
      h('dt', null, tr('ส่งข้อความจากเว็บ')), h('dd', null, reach),
      h('dt', null, tr('ดูในเครื่อง')), h('dd', null, localCmd(sess)),
      h('dt', null, 'Tokens'), h('dd', null, tokens),
      commandsLine(sess) ? h('dt', null, tr('คำสั่งที่ส่ง')) : null, commandsLine(sess) ? h('dd', null, commandsLine(sess)) : null,
      h('dt', null, tr('เครื่องมือล่าสุด')), h('dd', null, sess.lastTool || '—')
    ),
    sess.live && sess.stopVia
      ? h('button', { type: 'button', class: 'warn', onclick: () => doStop(sess) }, sess.stopVia === 'claudeStop' ? tr('หยุด agent (claude stop)') : tr('หยุด agent (agcmd restart)'))
      : (sess.live && sess.stopBlocked ? h('p', { class: 'note' }, tr('หยุดจากเว็บไม่ได้: ') + sess.stopBlocked) : null),
    sess.prs && sess.prs.length ? h('div', { class: 'btns' }, sess.prs.map(pr => h('a', { href: pr.url, target: '_blank', rel: 'noopener noreferrer', class: 'pill' }, 'PR #' + pr.number + ' · ' + pr.repository))) : null,
    subList(sess),
    tl ? h('div', { class: 'tl' }, h('h3', null, tr('ลำดับงานล่าสุด (ชื่อเครื่องมือเท่านั้น)')), tl.slice().reverse().slice(0, 14).map(t => h('div', null, h('span', null, fmtTime(t.at)), h('span', null, (activityLabel[t.activityType] || t.activityType) + ' · ' + t.tool)))) : h('p', { class: 'note' }, tr('กำลังโหลดลำดับงาน…'))
  ]
}

// commandsLine: who sent this session its commands, a person or the PM. Empty
// when the server sent no counts (commands is omitted while both are zero).
function commandsLine (sess) {
  const c = sess && sess.commands
  if (!c) return ''
  return tr('คุณพิมพ์ ') + (Number(c.human) || 0) + ' · ' + tr('PM ส่งให้ ') + (Number(c.pm) || 0)
}

function localCmd (sess) {
  const cmd = sess.dispatchVia ? 'agcmd attach ' + sess.dispatchVia : sess.kind === 'bg' ? 'claude attach ' + sess.sessionId.slice(0, 8) : ''
  if (!cmd) return tr('เปิดอยู่ในเทอร์มินัล/VS Code ของผู้ใช้')
  return h('span', { class: 'cmd' }, h('code', null, cmd), h('button', { type: 'button', class: 'ghost copy', onclick: e => { copyText(cmd, e.currentTarget) } }, tr('คัดลอก')))
}

// secret: the text holds a token, so a failed copy never shows it on the button
function copyText (text, btn, secret) {
  const done = () => { btn.textContent = tr('คัดลอกแล้ว'); setTimeout(() => { btn.textContent = tr('คัดลอก') }, 1500) }
  const failed = () => { btn.textContent = secret ? tr('คัดลอกไม่ได้') : text }
  try {
    navigator.clipboard.writeText(text).then(done, failed)
  } catch (e) { failed() }
}

// ----- staying on the newest message -----
// The chat follows its newest message until the reader scrolls up, and again
// once they are back at the foot. "At the foot" cannot be read off the
// distance alone: the box also changes size by itself (the full window while
// typing, a line more in the header, a picture or font that arrives late), and
// that was taken for the reader scrolling up.
const chatFoot = 80
// chatFollow: whether to go on following, from the box before and now
// ({ top, view, height }). Only a reader moves the top back while the foot is
// out of sight; a box that grows or shrinks by itself leaves the top alone.
function chatFollow (follow, was, now) {
  if (now.height - now.top - now.view < chatFoot) return true
  return now.top < was.top ? false : follow
}
const chatBoxOf = log => ({ top: log.scrollTop, view: log.clientHeight, height: log.scrollHeight })
// chatPin puts a followed chat back at its foot; toFoot goes there anyway.
function chatPin (log, toFoot) {
  // a scroll whose event has not come yet counts too
  log._follow = toFoot || chatFollow(log._follow, log._was, chatBoxOf(log))
  if (log._follow) log.scrollTop = log.scrollHeight
  log._was = chatBoxOf(log)
  showLatestBtn()
}
// chatEdit changes what is in the chat. Taking messages out and putting others
// in moves the top for a moment; only what the reader did before counts.
function chatEdit (log, change) {
  log._follow = chatFollow(log._follow, log._was, chatBoxOf(log))
  change()
  if (log._follow) log.scrollTop = log.scrollHeight
  log._was = chatBoxOf(log)
  showLatestBtn()
}
function showLatestBtn () {
  const log = $('insp').querySelector('.chatLog')
  const btn = $('insp').querySelector('.toLatest')
  if (log && btn) btn.hidden = !!log._follow
}
function followChat (log) {
  log._follow = true
  log._was = chatBoxOf(log)
  log.addEventListener('scroll', () => {
    const now = chatBoxOf(log)
    log._follow = chatFollow(log._follow, log._was, now)
    log._was = now
    showLatestBtn()
  }, { passive: true })
  // the box itself, and every message in it: a picture, a font or a line that
  // arrives late grows one after it was drawn
  const sizes = new ResizeObserver(() => chatPin(log))
  sizes.observe(log)
  new MutationObserver(list => {
    for (const m of list) {
      for (const n of m.removedNodes) if (n.nodeType === 1) sizes.unobserve(n)
      for (const n of m.addedNodes) if (n.nodeType === 1) sizes.observe(n)
    }
    chatPin(log)
  }).observe(log, { childList: true })
}
function chatPanel (sess) {
  const log = h('div', { class: 'chatLog', 'aria-live': 'polite', 'data-sid': sess.sessionId }, h('p', { class: 'note' }, tr('กำลังโหลดบทสนทนา…')))
  followChat(log)
  const latest = h('button', { type: 'button', class: 'toLatest', hidden: '', onclick: () => {
    const now = $('insp').querySelector('.chatLog') // a redraw keeps the old log
    if (now) chatPin(now, true)
  } }, '↓ ' + tr('ล่าสุด'))
  const parts = [h('div', { class: 'chatLogWrap' }, log, latest)]
  // A held message the agent later refused is not "waiting": it is never
  // tried again, and saying "will type when free" hid that it never went.
  // a message this page or the app sent has its own status and queue bar
  // (drawOutgoing, drawQueueBar); this block is for what else was queued
  const ledger = new Set(((st.snap && st.snap.sent) || []).map(x => x.id))
  const all = pendingOf(sess.sessionId).filter(p => !ledger.has(p.id))
  const failed = all.filter(p => p.state === 'failed' || p.state === 'unknown')
  const waiting = all.filter(p => !failed.includes(p))
  if (waiting.length) {
    parts.push(h('div', { class: 'queued' },
      h('b', null, '⏳ ' + tr('รอส่ง ') + waiting.length + tr(' ข้อความ')),
      h('span', null, tr('agent กำลังทำงาน — จะพิมพ์ให้เองเมื่อว่าง')),
      h('button', { type: 'button', class: 'ghost', onclick: () => cancelPending(sess) }, tr('ยกเลิกที่รออยู่'))))
  }
  for (const p of failed) {
    parts.push(h('div', { class: 'queued bad' },
      h('b', null, '⚠ ' + tr('ส่งข้อความที่รอไว้ไม่สำเร็จ — จะไม่ลองใหม่เอง')),
      h('span', null, serverText(p.lastError || '')),
      p.message ? h('button', { type: 'button', class: 'ghost', onclick: () => resendStuck(sess, { kind: 'pending', text: p.message, pending: p }) }, tr('ส่งซ้ำ')) : null,
      h('button', { type: 'button', class: 'ghost', onclick: () => cancelPending(sess) }, tr('ล้างรายการ'))))
  }
  parts.push(h('div', { class: 'queueBar', 'data-sid': sess.sessionId }))
  return h('div', { class: 'chat' }, parts)
}

// drawSending shows the message being sent at the foot of its session's chat.
// A send waits for the transcript to show it (up to ~8 s on the server), and
// the chat looked frozen meanwhile. updateChat calls this again after every
// refresh of the log; the transcript's own copy replaces it once st.sending
// is cleared.
function drawSending (follow) {
  const log = $('insp').querySelector('.chatLog')
  if (!log) return
  const old = log.querySelector('.msg.sending')
  const s = st.sending
  const show = s && st.sel && st.sel.id === s.sid
  if (!old && !show) return
  const lost = show && s.sent && s.delivery === 'unknown'
  const next = show && h('div', { class: 'msg user sending' + (s.sent ? ' sent' : '') + (lost ? ' lost' : '') },
    h('div', { class: 'who2' }, tr('ผู้ใช้') + ' · ' + (lost ? '⚠ ' + tr('ยังไม่ยืนยันว่าถึง agent') : s.sent ? tr('ส่ง agent แล้ว') : tr('กำลังส่ง…'))),
    mdBody(s.text, 'body'))
  chatEdit(log, () => {
    if (old) old.remove()
    if (next) log.append(next)
  })
  // a message just sent is shown; a reader scrolled up while it waits stays
  // where they are when the chat refreshes
  if (next && !(old && follow === false)) chatPin(log, true)
}

// ----- what became of each sent message (sent.go) -----
// GET /sessions/:id/sent lists the session's recent messages with a status:
// queued (held here, position N) → sending → delivered (in the CLI's own
// queue) → started (the agent picked it up); failed and cancelled end it.
// unknown: typed into a CLI that logs no queue (Codex) and not started in
// 30 minutes; it may have arrived, and may still turn started.
// Every text here is the user's own or the server's and goes in as a text
// node (h), never as markup.
function sentOf (sid) { return st.sent && st.sent.sid === sid ? st.sent.list : [] }
async function loadSent () {
  const sel = st.sel
  if (!sel || sel.kind !== 'session') return
  const id = sel.id
  let r
  try { r = await api('/sessions/' + encodeURIComponent(id) + '/sent') } catch (e) { return }
  if (!st.sel || st.sel.id !== id) return
  st.sent = { sid: id, list: (r && r.messages) || [] }
  drawOutgoing()
  drawQueueBar()
}
function sentChip (m) {
  const label = {
    queued: '🕓 ' + tr('อยู่ในคิว') + (m.position ? ' (' + tr('ลำดับที่ ') + m.position + ')' : ''),
    sending: '🕓 ' + tr('กำลังส่ง'),
    delivered: '✓ ' + tr('ถึง agent แล้ว'),
    started: '✓ ' + tr('agent เริ่มทำแล้ว'),
    failed: m.cliError ? '⚠️ ' + tr('agent ตอบไม่ได้: ') + cliErrReason(m.cliError.kind) : '⚠️ ' + tr('ส่งไม่สำเร็จ'),
    unknown: '❔ ' + tr('ไม่ทราบสถานะ — ข้อความอาจถึงแล้ว'),
    cancelled: tr('ยกเลิกแล้ว')
  }[m.status] || m.status
  return h('span', { class: 'sentChip ' + m.status, title: m.cliError ? cliErrBanner(m.cliError) : m.error ? serverText(m.error) : undefined }, label)
}
const sentKey = t => (t || '').replace(/\s+/g, ' ').trim()
// sentFrom says which route a sent message came by (sent.go Source*): a chat
// message is the user's; the others say so.
function sentFrom (m) {
  return {
    review: tr('คำตอบรีวิว'),
    delegation: tr('งานจาก agent อื่น'),
    pm: 'PM',
    workspace: tr('ข้อความถึง workspace')
  }[m.source] || tr('ผู้ใช้')
}
// drawOutgoing shows, at the foot of the chat, each message not yet picked up
// with its status, and marks the conversation's own copy of a started one ✓.
function drawOutgoing () {
  const log = $('insp').querySelector('.chatLog')
  if (!log || !st.sel) return
  chatEdit(log, () => {
    log.querySelectorAll('.msg.outgoing, .msg .sentRow, .msg .who2 .sentChip').forEach(el => el.remove())
    const list = sentOf(st.sel.id)
    const users = [...log.querySelectorAll('.msg.user')].filter(el => el._k)
    for (const m of list.filter(x => x.status === 'started' || (x.status === 'failed' && x.cliError))) {
      const el = [...users].reverse().find(u => sentKey(u._text) === sentKey(m.text))
      // on the first line, beside "You · time"
      const head = el && el.querySelector('.who2')
      if (head) head.append(sentChip(m))
      else if (el) el.append(h('div', { class: 'sentRow' }, sentChip(m)))
    }
    const sess = allSessions().find(x => x.sessionId === st.sel.id)
    // failed and unknown both offer send again and clear
    const retryable = m => m.status === 'failed' || m.status === 'unknown'
    for (const m of list.filter(x => ['queued', 'sending', 'delivered', 'failed', 'unknown'].includes(x.status) && !(x.status === 'failed' && x.cliError))) {
      log.append(h('div', { class: 'msg user outgoing ' + m.status },
        h('div', { class: 'who2' }, sentFrom(m) + ' · ' + fmtTime(m.sentAt)),
        h('div', { class: 'body plain' }, m.text),
        h('div', { class: 'sentRow' }, sentChip(m),
          m.status === 'failed' && m.error ? h('small', null, serverText(m.error)) : null,
          m.resentAs ? h('small', null, tr('ส่งซ้ำแล้ว — เก็บรายการนี้ไว้ให้ดูว่าซ้ำหรือไม่')) : null,
          retryable(m) && sess && !m.resentAs ? h('button', { type: 'button', class: 'ghost', onclick: () => resendSent(sess, m) }, tr('ส่งอีกครั้ง')) : null,
          retryable(m) && m.canCancel ? h('button', { type: 'button', class: 'ghost', onclick: () => cancelSent(m, true) }, tr('ล้างรายการ')) : null)))
    }
  })
}
// queuePreview is the one line the queue card shows for a message: its first
// 80 characters without the attachment lines the composer appends, or, when
// only pictures were sent, how many.
function queuePreview (m) {
  const text = String((m && m.text) || '')
  const lines = text.split('\n')
  const body = lines.filter(l => !/\/uploads\//.test(l)).join(' ').replace(/\s+/g, ' ').trim()
  const pics = (text.match(uploadRef) || []).length
  const chars = Array.from(body)
  if (chars.length) return chars.length > 80 ? chars.slice(0, 80).join('') + '…' : body
  if (pics) return '🖼 ' + pics + tr(' รูป')
  return text.trim() ? tr('ดูไฟล์ที่แนบ') : ''
}
// queueBarParts is what the queue card holds: the head, and the list when it
// is open. Never a null: replaceChildren turns one into the text "null", which
// the card showed for hours under "Queue: 1 message(s)" (owner, 2026-12-11).
function queueBarParts (list, open) {
  const prev = queuePreview(list[0])
  const parts = [h('button', { type: 'button', class: 'ghost queueHead', 'aria-expanded': String(!!open), onclick: () => { st.queueOpen = !st.queueOpen; drawQueueBar() } },
    '🕓 ' + tr('คิว ') + list.length + tr(' ข้อความ'),
    prev ? h('span', { class: 'qPrev' }, ' · ' + prev) : null)]
  if (open) parts.push(h('ol', { class: 'queueList' }, list.map(queueItem)))
  return parts
}
// drawQueueBar is the "คิว N ข้อความ" bar above the composer; it opens the
// list where a queued message can be edited or cancelled.
function drawQueueBar () {
  const bar = $('insp').querySelector('.queueBar')
  if (!bar || !st.sel) return
  const list = sentOf(st.sel.id).filter(m => ['queued', 'sending', 'delivered'].includes(m.status))
  if (!list.length) { st.queueOpen = false; bar.replaceChildren(); return }
  bar.replaceChildren(...queueBarParts(list, st.queueOpen))
}
function sentPath (m) { return '/sessions/' + encodeURIComponent(m.sessionId) + '/sent/' + encodeURIComponent(m.id) }
function queueItem (m) {
  if (st.editingSent === m.id && m.canEdit) {
    const ta = h('textarea', { rows: 3, maxlength: 20000, 'aria-label': tr('แก้ข้อความ') })
    ta.value = m.text
    const save = async () => {
      const text = ta.value.trim()
      if (!text) return
      if (await act(sentPath(m) + '/edit', { message: text }, () => tr('แก้ข้อความในคิวแล้ว'))) st.editingSent = null
      loadSent()
    }
    return h('li', { class: 'editing' }, ta, h('div', { class: 'row' },
      h('button', { type: 'button', onclick: save }, tr('บันทึก')),
      h('button', { type: 'button', class: 'ghost', onclick: () => { st.editingSent = null; drawQueueBar() } }, tr('ไม่แก้แล้ว'))))
  }
  return h('li', null, m.source && m.source !== 'message' ? h('small', null, sentFrom(m) + ' · ') : null, h('span', { class: 'qText' }, m.text), sentChip(m),
    m.canEdit ? h('button', { type: 'button', class: 'ghost', onclick: () => { st.editingSent = m.id; drawQueueBar() } }, tr('แก้')) : null,
    m.canCancel ? h('button', { type: 'button', class: 'ghost', onclick: () => cancelSent(m) }, tr('ยกเลิก')) : null)
}
async function cancelSent (m, quiet) {
  if (!quiet && !await confirmBox(tr('ยกเลิกข้อความที่รอส่ง'), tr('ข้อความนี้จะถูกทิ้ง ไม่ถูกส่งให้ agent'), m.text, tr('ทิ้งเลย'))) return
  await act(sentPath(m) + '/cancel', {}, () => tr('ยกเลิกข้อความแล้ว'))
  loadSent()
}
// resendSent sends a failed message's text again as a NEW message. The failed
// one stays (the server marks it sent again), so a duplicate is visible; it
// is cleared by hand.
async function resendSent (sess, m) {
  await onceFor('resend:' + m.id, async () => {
    await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/message', { message: m.text, sendId: newSendId(), resend: true, resendOf: m.id }, () => tr('ส่งอีกครั้งแล้ว'))
    loadSent()
  })
}

// drawMessages brings the log to msgs without rebuilding what it already
// shows: new messages are appended, a changed tail is redrawn, and when the
// oldest scroll out of the window the reader's place is kept.
function msgKey (m) { return m.role + '|' + m.at + '|' + m.text.length + '|' + m.text.slice(-60) }
function msgNode (m) {
  if (m.type === 'cli_error') {
    const el = h('div', { class: 'msg assistant cliErr ' + m.kind },
      h('div', { class: 'who2' }, 'agent · ' + fmtTime(m.at)),
      h('div', { class: 'body' }, icon('alert-s'), h('span', null, cliErrBanner(m))),
      m.errorId ? h('small', { class: 'note' }, tr('รหัสข้อผิดพลาด ') + m.errorId) : null)
    el._k = msgKey(m)
    el._text = m.text
    return el
  }
  const el = h('div', { class: 'msg ' + m.role },
    h('div', { class: 'who2' }, (m.role === 'user' ? tr('ผู้ใช้') : 'agent') + ' · ' + fmtTime(m.at)),
    mdBody(m.text, 'body'), msgImages(m.text))
  el._k = msgKey(m)
  el._text = m.text
  return el
}
function drawMessages (log, msgs) {
  const sending = log.querySelector('.msg.sending')
  if (sending) sending.remove()
  // drawn again by drawOutgoing; left in, they would force a full redraw
  log.querySelectorAll('.msg.outgoing').forEach(el => el.remove())
  const shown = [...log.children].filter(el => el._k)
  const keys = msgs.map(msgKey)
  if (!msgs.length || shown.length !== log.children.length || !shown.length) {
    // first draw, or nothing to keep (a placeholder note). A reader who had
    // scrolled up keeps their distance from the foot, not the top of the box.
    const fromFoot = log.scrollHeight - log.scrollTop
    log.replaceChildren(...(msgs.length ? msgs.map(msgNode) : [h('p', { class: 'note' }, tr('ยังไม่มีข้อความ'))]))
    if (sending) log.append(sending)
    log.scrollTop = log._follow ? log.scrollHeight : Math.max(0, log.scrollHeight - fromFoot)
    return
  }
  // the window moved on: the oldest shown messages are gone from it
  let cut = shown.findIndex(el => el._k === keys[0])
  if (cut < 0) cut = shown.length
  if (cut > 0) {
    const before = log.scrollHeight
    for (const el of shown.slice(0, cut)) el.remove()
    log.scrollTop = Math.max(0, log.scrollTop - (before - log.scrollHeight))
  }
  const rest = shown.slice(cut)
  let same = 0
  while (same < rest.length && same < keys.length && rest[same]._k === keys[same]) same++
  for (const el of rest.slice(same)) el.remove()
  for (const m of msgs.slice(same)) log.append(msgNode(m))
  // the message being sent stays at the foot; drawSending redraws it
  if (sending) log.append(sending)
}

// settleSending drops an unconfirmed message once the transcript shows it.
function settleSending (id, msgs) {
  const s = st.sending
  if (!s || !s.sent || s.sid !== id) return
  const key = t => t.replace(/\s+/g, ' ').trim().slice(0, 60)
  if (!msgs.some(m => m.role === 'user' && Date.parse(m.at) >= s.at - 5000 && key(m.text) === key(s.text))) return
  st.sending = null
  drawSending()
  drawSuggest()
}

async function updateChat (force) {
  const sel = st.sel
  if (!sel || sel.kind !== 'session') return
  const id = sel.id
  try {
    const res = await api('/sessions/' + encodeURIComponent(id) + '/messages?limit=60')
    if (!st.sel || st.sel.id !== id) return
    const msgs = res.messages || []
    settleSending(id, msgs)
    // the queue bar is redrawn from what is known, then brought up to date
    drawQueueBar()
    loadSent()
    const sig = msgs.length + ':' + (msgs.length ? msgs[msgs.length - 1].at + msgs[msgs.length - 1].text.length : '')
    const log = $('insp').querySelector('.chatLog')
    if (!log || (!force && st.chatSig === sig)) return
    st.chatSig = sig
    chatEdit(log, () => drawMessages(log, msgs))
    if (force) chatPin(log, true)
    drawSending(log._follow)
    drawOutgoing()
    const lastAgent = [...msgs].reverse().find(m => m.role === 'assistant')
    st.suggest = suggestFrom(lastAgent ? lastAgent.text : '')
    drawSuggest()
    // AI prediction like the CLI (cached per agent message on the server)
    const key = id + ':' + (lastAgent ? lastAgent.at : '')
    if (lastAgent && st.sugKey !== key) {
      st.sugKey = key
      api('/sessions/' + encodeURIComponent(id) + '/suggest').then(r => {
        if (!r || !r.suggestion || st.sugKey !== key) return
        st.suggest = [r.suggestion, ...(st.suggest || []).filter(x => x !== r.suggestion)].slice(0, 4)
        drawSuggest()
      }).catch(() => { st.sugKey = '' })
    }
  } catch (e) {
    const log = $('insp').querySelector('.chatLog')
    // a failed refresh keeps the conversation already on screen
    if (log && e.message !== 'auth' && !log.querySelector('.msg')) log.replaceChildren(h('p', { class: 'note' }, tr('โหลดบทสนทนาไม่ได้: ') + e.message))
  }
}

// attachments take a fixed-size stack in the row; the full list opens as a
// tray above the composer so the text box never shrinks
// A zip has no picture to show: it is drawn as a tile carrying its name.
function attTile (a, attrs) {
  if (a.kind === 'zip') return h('span', { class: 'zipTile', title: a.name || 'zip' }, h('b', null, 'ZIP'), h('small', null, a.name || ''))
  if (a.kind === 'text') return h('span', { class: 'zipTile', title: a.name || 'text' }, h('b', null, 'TXT'), h('small', null, a.name || ''))
  return h('img', Object.assign({ src: a.url }, attrs || {}))
}
// The lines a message carries for its attachments: the agent reads the paths.
function attachLines (files) {
  let pics = 0
  let zips = 0
  let texts = 0
  return files.map(f => f.kind === 'zip'
    ? tr('ไฟล์ zip แนบ ') + (++zips) + ': ' + f.path
    : f.kind === 'text'
      ? tr('ไฟล์ข้อความแนบ ') + (++texts) + ': ' + f.path
      : tr('รูปแนบ ') + (++pics) + ': ' + f.path).join('\n')
}
const maxZipBytes = 50 * 1024 * 1024
function isZipFile (f) { return /^application\/(zip|x-zip-compressed)$/.test(f.type || '') || /\.zip$/i.test(f.name || '') }
function isZipPath (p) { return /\.zip$/i.test(p || '') }
// A Markdown or plain-text file: taken as text (never rendered), up to 1 MB.
const maxTextBytes = 1024 * 1024
function isTextFile (f) { return !/^image\//.test(f.type || '') && (/^text\/(plain|markdown)$/.test(f.type || '') || /\.(md|markdown|txt)$/i.test(f.name || '')) }
function isTextPath (p) { return /\.(md|txt)$/i.test(p || '') }
// The service stores Markdown as .md and everything else as .txt; it takes only these two words.
function textHint (name) { return /\.(md|markdown)$/i.test(name || '') ? 'md' : 'txt' }
function drawThumbs (thumbs) {
  // Two composers share one attachment list — the page footer and the monitor
  // dialog — so the tray has to be redrawn into whichever one is on screen.
  st.thumbsEl = thumbs
  const list = st.attach || []
  if (!list.length) { st.trayOpen = false; return thumbs.replaceChildren() }
  const stack = h('button', { type: 'button', class: 'attStack', 'aria-expanded': String(!!st.trayOpen), title: tr('ดู/จัดการรูปแนบ'), onclick: () => { st.trayOpen = !st.trayOpen; drawThumbs(thumbs) } },
    ...list.slice(-3).map(a => attTile(a, { alt: '' })), h('b', null, String(list.length)))
  const tray = st.trayOpen ? h('div', { class: 'attTray', role: 'dialog', 'aria-label': tr('รูปแนบ') },
    h('div', { class: 'trayHead' }, h('b', null, tr('รูปแนบ ') + list.length + '/10'), h('span', null, tr('คลิกรูปเพื่อดูใหญ่')),
      list.length < 10 ? h('button', { type: 'button', class: 'ghost', onclick: () => $('askFile').click() }, tr('+ เพิ่มรูป')) : null,
      h('button', { type: 'button', class: 'ghost', 'aria-label': tr('ปิด'), onclick: () => { st.trayOpen = false; drawThumbs(thumbs) } }, '✕')),
    h('div', { class: 'trayGrid' }, list.map((a, i) => h('div', { class: 'thumb' },
      attTile(a, { alt: tr('รูปแนบ ') + (i + 1), title: tr('คลิกเพื่อดูภาพใหญ่'), onclick: () => openLightbox(a.url) }),
      h('button', { type: 'button', 'aria-label': tr('ลบรูป ') + (i + 1), onclick: () => { if (a.url) URL.revokeObjectURL(a.url); st.attach.splice(i, 1); drawThumbs(thumbs); saveDraft() } }, '×'))))) : null
  thumbs.replaceChildren(stack, tray || '')
}
document.addEventListener('click', e => {
  if (st.trayOpen && e.target.isConnected && !e.target.closest('.thumbs') && !e.target.closest('#lightbox') && !e.target.closest('.clip')) { st.trayOpen = false; drawThumbs(st.thumbsEl || $('askThumbs')) }
})
// closing the monitor hands the attachments back to the composer in the footer
$('screenPop').addEventListener('close', () => { $('screenPopFoot').dataset.sig = ''; drawThumbs($('askThumbs')) })

// A photo off an iPad is routinely over the 3.5MB the service accepts, so the
// browser re-encodes it first. createImageBitmap is the direct way and is what
// this used to assume — but Safari has shipped versions that reject a Blob
// there, and on those every photo from the library failed to send. An <img>
// decodes everywhere, so it is the fallback.
async function decodeImage (blob) {
  if (typeof createImageBitmap === 'function') {
    try { return { src: await createImageBitmap(blob), done: () => {} } } catch (e) { /* fall through */ }
  }
  const url = URL.createObjectURL(blob)
  const im = new Image()
  try {
    await new Promise((resolve, reject) => {
      im.onload = resolve
      im.onerror = () => reject(new Error(tr('เปิดไฟล์รูปไม่ได้')))
      im.src = url
    })
  } catch (e) {
    URL.revokeObjectURL(url)
    throw e
  }
  return { src: im, done: () => URL.revokeObjectURL(url) }
}

async function shrink (blob) {
  if (blob.size <= 3400000) return blob
  const { src, done } = await decodeImage(blob)
  try {
    const k = Math.sqrt(3000000 / blob.size)
    const c = document.createElement('canvas')
    c.width = Math.max(1, Math.round(src.width * k))
    c.height = Math.max(1, Math.round(src.height * k))
    c.getContext('2d').drawImage(src, 0, 0, c.width, c.height)
    // toBlob hands back null when the canvas could not be encoded, which on
    // iOS happens under memory pressure. Uploading null fails far from here.
    const out = await new Promise(resolve => c.toBlob(resolve, 'image/jpeg', 0.85))
    if (!out) throw new Error(tr('ย่อรูปไม่สำเร็จ — ลองเลือกรูปที่เล็กกว่านี้'))
    return out
  } finally { done() }
}

// raw: send the bytes as they are. A zip or a text file must not go through
// shrink(), which re-encodes a picture. hint ('md' or 'txt') names a text file's extension.
async function uploadFile (blob, raw, hint) {
  const body = raw ? blob : await shrink(blob)
  const headers = { ...authHeaders(), 'Content-Type': body.type || 'application/octet-stream' }
  if (hint) headers['X-Upload-Hint'] = hint
  const res = await fetch('/aiagent/api/uploads', { method: 'POST', headers, body, cache: 'no-store' })
  let j = null
  try { j = await res.json() } catch (e) { j = null }
  if (!res.ok) throw new Error((j && serverText(j.message)) || ('HTTP ' + res.status))
  return j.details.path
}

const uploadRef = /\/uploads\/([0-9]{8}-[0-9]{6}-[0-9a-f]{16}\.(?:png|jpg|gif|webp))/g
st.imgCache = {}
function msgImages (text) {
  const names = [...text.matchAll(uploadRef)].map(m => m[1])
  if (!names.length) return null
  const wrap = h('div', { class: 'msgImgs' })
  for (const n of names.slice(0, 10)) {
    const im = h('img', { alt: n, title: tr('คลิกเพื่อดูภาพใหญ่') })
    im.addEventListener('click', () => { if (im.src) openLightbox(im.src) })
    wrap.append(im)
    loadUpload(n).then(u => { if (u) im.src = u }, () => {})
  }
  return wrap
}
async function loadUpload (name) {
  if (st.imgCache[name]) return st.imgCache[name]
  const res = await fetch('/aiagent/api/uploads/' + encodeURIComponent(name), { headers: authHeaders() })
  if (!res.ok) return ''
  st.imgCache[name] = URL.createObjectURL(await res.blob())
  return st.imgCache[name]
}

async function cancelPending (sess) {
  if (!await confirmBox(tr('ยกเลิกข้อความที่รอส่ง'), tr('ข้อความที่เก็บไว้ให้ ') + sess.displayName + tr(' จะถูกทิ้ง ไม่ถูกส่งให้ agent'), '', tr('ทิ้งเลย'))) return
  await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/pending/cancel', {}, r => tr('ยกเลิกแล้ว ') + (r.cancelled || 0) + tr(' ข้อความ'))
}

// clearedNote is what a /message reply says was cleared from the agent's input
// box before the message was typed (clearedDraft: short, redacted), or ''.
function clearedNote (r) {
  return r && r.clearedDraft ? ' · ' + tr('ลบข้อความ/รูปที่ค้างในช่องพิมพ์ของ agent ออกก่อนส่ง: ') + r.clearedDraft : ''
}

async function sendChat (sess, ta, thumbs) {
  let text = expandPastes(ta.value).trim()
  const files = st.attach || []
  if (!text && !files.length) return
  st.confirmedChat = st.confirmedChat || {}
  if (!st.confirmedChat[sess.sessionId]) {
    const how = resumable(sess) ? tr('agent นี้พักอยู่ — ส่งแล้ว agent จะทำงานต่อเอง') : tr('ข้อความจะถึง agent เหมือนคุณพิมพ์เอง')
    if (!await confirmBox(tr('ส่งข้อความถึง ') + sess.displayName, how + tr(' · ยืนยันครั้งเดียวต่อ agent ในแท็บนี้'), text + (files.length ? tr('\n\n+ รูปแนบ ') + files.length + tr(' รูป') : ''), tr('ส่ง'))) return
    st.confirmedChat[sess.sessionId] = true
  }
  if (files.some(f => f.busy || !f.path)) { toast(tr('รูปยังอัปโหลดไม่เสร็จ — รออีกครู่แล้วกดส่งอีกที'), true); return }
  if (files.length) {
    text = (text || tr('ดูไฟล์ที่แนบ')) + '\n\n' + attachLines(files)
  }
  const withPics = files.length ? tr(' พร้อมรูป ') + files.length + tr(' รูป') : ''
  const mine = st.sending = { sid: sess.sessionId, text, sent: false, at: Date.now() }
  drawSending()
  const ok = await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/message', { message: text, sendId: draftSendId(ta, sess.sessionId + '\n' + text) }, r => { mine.messageId = r.messageId; return (r.queued
    ? sess.displayName + tr(' กำลังทำงานอยู่ — เก็บข้อความไว้ให้แล้ว จะส่งเองเมื่อว่าง') + withPics
    : (mine.delivery = r.delivery) === 'unknown'
      ? tr('พิมพ์ส่งให้ ') + sess.displayName + tr(' แล้ว') + withPics
      : r.delivery === 'held'
        ? sess.displayName + tr(' กำลังทำงานอยู่ — ข้อความอยู่ในคิวของ agent แล้ว จะอ่านเมื่อถึงคิว') + withPics
        : tr('ส่ง agent แล้ว') + ': ' + sess.displayName + withPics) + clearedNote(r) })
  if (!ok && st.sending === mine) { st.sending = null; drawSending(); drawSuggest() }
  if (ok && mine.messageId && st.sending === mine) {
    // the message has an id now: its status chip takes over from here
    st.sending = null
    loadSent()
  }
  if (ok) {
    mine.sent = true
    drawSending()
    drawSuggest()
    forgetSendId(ta)
    // only this box's pastes: another composer may hold its own
    clearPastes(ta.value)
    ta.value = ''
    clearDraft()
    for (const f of files) { if (f.url) URL.revokeObjectURL(f.url) }
    st.attach = []
    if (thumbs) drawThumbs(thumbs)
    growText()
    setTimeout(() => {
      // a message nobody saw arrive stays on screen, marked, until it shows up
      if (st.sending === mine && mine.delivery !== 'unknown') st.sending = null
      updateChat(true)
      drawSuggest()
    }, 1500)
  }
  ta.focus()
}

function runPanel (run) {
  const waiting = run.status === 'WAITING_DECISION'
  const done = ['DONE', 'ABORTED', 'ARCHIVED'].includes(run.status)
  const answerInput = h('input', { maxlength: 4000, placeholder: tr('พิมพ์คำตอบ…'), 'aria-label': tr('คำตอบ') })
  return [
    h('button', { type: 'button', class: 'ghost', onclick: back }, tr('← ภาพรวม')),
    h('h3', { class: 'mono' }, run.id + ' · ' + run.workspace),
    h('h2', null, run.lost ? tr('ขาดการเชื่อมต่อ') : (runLabel[run.status] || run.status)),
    h('p', null, run.task),
    h('dl', { class: 'kv' },
      h('dt', null, 'tmux'), h('dd', null, run.tmuxSession + (run.tmuxAlive ? tr(' · เปิดอยู่') : tr(' · ไม่พบ session'))),
      h('dt', null, tr('สร้าง')), h('dd', null, fmtTime(run.createdAt) + ' · ' + ago(run.createdAt)),
      h('dt', null, tr('อัปเดต')), h('dd', null, ago(run.updatedAt)),
      h('dt', null, tr('ที่มาของสถานะ')), h('dd', null, tr('agent/ผู้ใช้รายงานผ่าน agcmd (ไม่ได้วัดจาก process)'))
    ),
    waiting && run.decision ? h('div', { class: 'card warn' },
      h('b', null, run.decision.question),
      h('div', { class: 'btns' }, (run.decision.options || []).map(o => h('button', { type: 'button', onclick: () => doAnswer(run, o) }, o))),
      h('div', { class: 'answer' }, answerInput, h('button', { type: 'button', class: 'pri', onclick: () => doAnswer(run, answerInput.value) }, tr('ตอบ')))
    ) : null,
    done ? null : h('div', { class: 'btns' },
      h('button', { type: 'button', class: 'pri', onclick: () => doRunStatus(run, 'approve') }, tr('อนุมัติ (ตั้งเป็น READY)')),
      h('button', { type: 'button', class: 'warn', onclick: () => doRunStatus(run, 'abort') }, tr('ยกเลิกงาน'))
    ),
    h('p', { class: 'note' }, tr('อนุมัติ/ยกเลิก เปลี่ยนสถานะใน agcmd เท่านั้น — ไม่ merge, ไม่ deploy และไม่ปิด process')),
    h('h3', null, tr('บันทึกของงาน')),
    h('div', { class: 'log mono' }, st.runLog ? (st.runLog.join('\n') || tr('(ว่าง)')) : tr('กำลังโหลด…'))
  ]
}

function overviewPanel () {
  const snap = st.snap
  const needs = []
  for (const sess of snap.sessions) {
    if (sess.status === 'needsInput') needs.push(h('div', { class: 'card warn', tabindex: 0, onclick: () => { st.tab = 'chat'; flyTo('session', sess.sessionId) } }, h('b', null, sess.displayName + tr(' รอคุณตอบ')), h('small', null, (sess.messageVia ? tr('ตอบจากเว็บได้ · ') : tr('ดูได้อย่างเดียว · ')) + ago(sess.lastEventAt))))
  }
  for (const run of snap.runs) {
    if (run.status === 'WAITING_DECISION') needs.push(h('div', { class: 'card warn', tabindex: 0, onclick: () => select('run', run.id) }, h('b', null, (run.decision && run.decision.question) || run.task.slice(0, 120)), h('small', null, run.id + ' · ' + run.workspace + ' · ' + ago(run.updatedAt))))
    else if (run.lost) needs.push(h('div', { class: 'card bad', tabindex: 0, onclick: () => select('run', run.id) }, h('b', null, run.id + tr(' ขาดการเชื่อมต่อ')), h('small', null, tr('สถานะ RUNNING แต่ไม่พบ tmux ') + run.tmuxSession)))
  }
  const quotas = snap.quotas.map(q => {
    const fill = h('div', { class: 'fill' })
    if (q.confidence === 'actual') {
      fill.style.width = Math.max(0, Math.min(100, q.remainingPercent)) + '%'
      fill.style.background = q.mode === 'normal' ? 'var(--brand)' : q.mode === 'reserve' ? 'var(--rose)' : 'var(--amber)'
    } else {
      fill.style.width = '0'
    }
    const right = q.confidence === 'actual' ? tr('ใช้ไป ') + Math.round(q.usedPercent) + '%' : (q.confidence === 'stale' ? tr('รีเซ็ตแล้ว') : tr('ไม่ทราบ'))
    const note = q.confidence === 'actual'
      ? tr('รอบ') + windowName(q.windowMinutes) + (q.resetsAt ? tr(' · รีเซ็ต ') + new Date(q.resetsAt).toLocaleString(localeTag(), { dateStyle: 'short', timeStyle: 'short' }) : '') + tr(' · อ่านเมื่อ ') + ago(q.observedAt)
      : q.source
    const pace = q.confidence === 'actual' ? paceLine(q) : null
    return h('div', { class: 'quota' }, h('span', null, (providerName[q.providerId] || q.providerId) + (q.planType ? ' · ' + q.planType : '')), h('b', { title: q.confidence === 'actual' ? undefined : tr('ยังไม่มีค่าโควต้าของบัญชีนี้') }, right), h('div', { class: 'track' }, fill), h('small', { class: 'note' }, note),
      pace ? h('small', { class: 'pace ' + pace.cls }, pace.text) : null)
  })
  return [
    ...pmOverview(),
    h('h2', null, tr('ภาพรวมวันนี้')),
    h('h3', null, tr('ต้องให้คุณช่วย (') + needs.length + ')'),
    needs.length ? needs : h('p', { class: 'note' }, tr('ไม่มีงานที่รอคุณ')),
    reviewList(false),
    h('h3', null, tr('พลังงาน AI')),
    quotas,
    quotaAdvice(),
    isUser() ? null : usagePanel(),
    isUser() ? null : policySlot(),
    h('p', { class: 'note' }, tr('ตัวเลข quota มาจากผู้ให้บริการเท่านั้น ถ้าไม่มีข้อมูลจะแสดง “ไม่ทราบ” ไม่ประมาณเอง')),
    h('h3', null, tr('วิธีใช้')),
    h('p', { class: 'note' }, tr('คลิกตัวละครหรือแถวในมุมมองรายการเพื่อดูรายละเอียด · ช่องด้านล่างใช้สั่งงานไปยัง agent ใน workspace ของ agcmd'))
  ]
}

// quotaAdvice: how to get a Claude reading, or which agents to move to a
// cheaper model when the plan window is running low
function quotaAdvice () {
  const qs = st.snap.quotas.filter(q => q.providerId === 'anthropic')
  if (qs.every(q => q.confidence === 'unknown')) {
    return h('div', { class: 'advice' }, h('b', null, tr('เปิดการอ่าน % ของ Claude')),
      h('p', null, tr('Claude Code ส่งตัวเลข % ให้เฉพาะ status line — ตั้งครั้งเดียวใน ~/.claude/settings.json:')),
      h('code', null, '"statusLine": {"type": "command", "command": "aiagent statusline"}'),
      h('p', { class: 'note' }, tr('ตัวเลขอัปเดตเมื่อมี Claude session ที่เปิดหน้าจออยู่อย่างน้อยหนึ่งตัว')))
  }
  // every provider's actual quota counts, not only Claude's
  const worst = st.snap.quotas.filter(q => q.confidence === 'actual' && q.usedPercent != null).sort((a, b) => b.usedPercent - a.usedPercent)[0]
  if (!worst || worst.usedPercent < 60) return null
  if (isUser()) return null
  const day = loadUsage(1)
  return h('div', { class: 'advice warn' }, h('b', null, (providerName[worst.providerId] || worst.providerId) + ' ' + tr('ใช้ไป ') + Math.round(worst.usedPercent) + '% (' + windowName(worst.windowMinutes) + ')'),
    h('p', null, tr('agent ที่ใช้ token มากสุดใน 24 ชม. — ระบบไม่เปลี่ยน model ให้เอง')),
    adviceBody(day, adviceRows(st.snap.quotas, day.data ? day.data.byAgent : null)))
}

// adviceBody: the agent rows of the quota card, or a line while the last day loads
function adviceBody (day, rows) {
  if (!day.data) return h('p', { class: 'note' }, day.error ? tr('โหลดไม่สำเร็จ') : tr('กำลังโหลด…'))
  return rows.map(r => adviceRowNode(r))
}

function adviceRowNode (r) {
  if (r.empty) return h('p', { class: 'note' }, tr('ยังไม่มี agent ที่ใช้ token ใน 24 ชม. ที่ผ่านมา'))
  // the one-click switch needs a live session the box can type into; otherwise it is text only
  const sess = r.button ? allSessions().find(x => x.sessionId === r.sid) : null
  const canSwitch = !!(sess && sess.live && sess.messageVia)
  return h('div', { class: 'usageRow' }, h('b', null, r.name + ' · ' + modelName(r.model) + ' · ' + tokenText(r.tokens)),
    h('small', { class: 'note' }, canSwitch ? tr('เปลี่ยนเป็น Sonnet เพื่อยืดโควตา — กดปุ่มเองเท่านั้น') : tr('ลองใช้ model เล็กลง หรือส่งงานให้ agent ที่ไม่ค่อยใช้')),
    canSwitch ? h('button', { type: 'button', class: 'ghost', onclick: () => switchModel(sess, 'sonnet') }, sess.displayName + ' → Sonnet') : null)
}

// tokenText: a token count as the usage panel shows it: 999, 1.2k, 12.3k, 4.5M
function tokenText (n) {
  const v = Math.max(0, Math.round(Number(n) || 0))
  if (v < 1000) return String(v)
  if (v < 1e6) return (v / 1e3).toFixed(1) + 'k'
  return (v / 1e6).toFixed(1) + 'M'
}

// tokensOf: input plus output tokens; the cache count is shown apart, not added in
function tokensOf (r) { return (Number(r && r.in) || 0) + (Number(r && r.out) || 0) }

// topUsers: the n rows with the most tokens, largest first
function topUsers (rows, n) {
  return (Array.isArray(rows) ? rows.slice() : []).sort((a, b) => tokensOf(b) - tokensOf(a)).slice(0, n)
}

// adviceRows: the agents the quota card names, or [] when no provider's actual
// quota is at 60% used or more. The card never changes a model: a row only
// names the agent, and the button (Claude opus/fable only) is pressed by a person.
function adviceRows (quotas, byAgent) {
  if (!(quotas || []).some(q => q && q.confidence === 'actual' && q.usedPercent >= 60)) return []
  const top = topUsers(byAgent, 3)
  if (!top.length) return [{ empty: true }]
  return top.map(r => ({
    sid: r.sid,
    name: r.name || r.sid,
    model: r.model || '',
    prov: r.prov,
    tokens: tokensOf(r),
    button: r.prov === 'anthropic' && /opus|fable/i.test(r.model || ''),
    empty: false
  }))
}

// Token use per agent, from GET /usage?days=N. A fetch is kept 60 seconds per
// period; while one is in flight the same period is not asked again. The panel
// shows the period the grown-up picks; the advice always reads the last day.
const usageCache = {}
const usageTtlMs = 60000
let usageDays = 7

function usageKey (days) { return 'days=' + Number(days) }

function loadUsage (days) {
  const key = usageKey(days)
  const old = usageCache[key]
  if (old && (old.loading || Date.now() - old.at < usageTtlMs)) return old
  const entry = { at: 0, data: old ? old.data : null, error: false, loading: true }
  usageCache[key] = entry
  api('/usage?days=' + days).then(
    data => { entry.data = data; entry.error = false },
    () => { entry.error = true }
  ).then(() => { entry.loading = false; entry.at = Date.now(); render() })
  return entry
}

// usagePanel: token use per agent for the chosen period. Estimates from the
// agents' transcripts, never a bill; Antigravity has no token numbers at all.
function usagePanel () {
  const pick = [1, 7, 30].map(d => h('button', { type: 'button', class: d === usageDays ? 'pri' : 'ghost', onclick: () => { usageDays = d; render() } }, String(d)))
  const entry = loadUsage(usageDays)
  return [
    h('h3', null, tr('การใช้ token')),
    h('div', { class: 'modelRow' }, h('small', { class: 'note' }, tr('ช่วง (วัน)')), ...pick),
    ...(entry.data ? usageContent(entry.data) : [h('p', { class: 'note' }, entry.error ? tr('โหลดไม่สำเร็จ') : tr('กำลังโหลด…'))]),
    h('p', { class: 'note' }, tr('ตัวเลขเป็นค่าประมาณจาก transcript ของ agent ไม่ใช่ใบแจ้งหนี้')),
    ...notCountedNote(entry.data)
  ]
}

function usageContent (data) {
  const t = data.totals || {}
  const agents = topUsers(data.byAgent, 8)
  const max = agents.length ? tokensOf(agents[0]) : 0
  const days = Array.isArray(data.byDay) ? data.byDay : []
  const dayMax = Math.max(1, ...days.map(tokensOf))
  return [
    h('div', { class: 'usageRow' }, h('b', null, tr('รวม') + ' ' + tokenText(tokensOf(t))), h('small', { class: 'note' }, tr('เข้า') + ' ' + tokenText(t.in) + ' · ' + tr('ออก') + ' ' + tokenText(t.out) + ' · ' + tr('แคช') + ' ' + tokenText(t.cache))),
    h('p', { class: 'note' }, (data.byProvider || []).map(p => (providerName[p.prov] || p.prov) + ' ' + tokenText(tokensOf(p))).join(' · ')),
    ...(agents.length ? agents.map(r => agentRowNode(r, max)) : [h('p', { class: 'note' }, tr('ยังไม่มีการใช้ token ในช่วงนี้'))]),
    days.length ? h('div', null, h('small', { class: 'note' }, tr('รายวัน')), usageStrip(days, dayMax)) : null
  ]
}

function agentRowNode (r, max) {
  const fill = h('div', { class: 'fill' })
  fill.style.width = (max > 0 ? Math.round(tokensOf(r) / max * 100) : 0) + '%'
  return h('div', { class: 'quota' }, h('span', null, r.name + ' · ' + modelName(r.model)), h('b', null, tokenText(tokensOf(r))), h('div', { class: 'track' }, fill),
    h('small', { class: 'note' }, tr('เข้า') + ' ' + tokenText(r.in) + ' · ' + tr('ออก') + ' ' + tokenText(r.out) + ' · ' + tr('ใช้ล่าสุด') + ' ' + ago(r.lastAt)))
}

function usageStrip (days, dayMax) {
  const bars = days.map(d => {
    const bar = h('div', { class: 'usageDay', title: d.day + ' · ' + tokenText(tokensOf(d)) })
    bar.style.height = Math.max(4, Math.round(tokensOf(d) / dayMax * 100)) + '%'
    return bar
  })
  return h('div', { class: 'usageStrip' }, bars)
}

function notCountedNote (data) {
  const list = data && Array.isArray(data.notCounted) ? data.notCounted : []
  if (!list.length) return []
  const names = list.map(p => providerName[p] || p.charAt(0).toUpperCase() + p.slice(1)).join(', ')
  return [h('p', { class: 'note' }, tr('ไม่มีตัวเลข token จาก') + ' ' + names + ' ' + tr('— มีแค่เปอร์เซ็นต์ quota'))]
}

// durationText: minutes as "35 นาที", "2 ชม. 10 นาที" or "3 วัน 4 ชม."
function durationText (minutes) {
  const m = Math.max(0, Math.round(Number(minutes) || 0))
  if (m < 60) return m + tr(' นาที')
  if (m < 1440) return Math.floor(m / 60) + tr(' ชม.') + (m % 60 ? ' ' + (m % 60) + tr(' นาที') : '')
  const hrs = Math.floor((m % 1440) / 60)
  return Math.floor(m / 1440) + tr(' วัน') + (hrs ? ' ' + hrs + tr(' ชม.') : '')
}

// paceLine: one line under a quota saying when the window resets and whether the
// current pace uses the window up or runs out early. Null when there is no pace.
function paceLine (q) {
  const p = q && q.pace
  if (!p) return null
  const reset = tr('รีเซ็ตใน ') + durationText(p.minutesToReset)
  if (p.state === 'under') return { text: reset + tr(' · ตามจังหวะนี้จะใช้ทั้งรอบประมาณ ') + Math.round(p.projectedPercent) + '%' + tr(' — เหลือให้ใช้เพิ่มได้'), cls: 'pace-under' }
  if (p.state === 'on') return { text: reset + tr(' · ตามจังหวะนี้จะใช้ทั้งรอบประมาณ ') + Math.round(p.projectedPercent) + '%', cls: 'pace-on' }
  if (p.state === 'over') {
    // the server leaves minutesToExhaust out when it is 0 (a plan already at 100%)
    const exhaust = typeof p.minutesToExhaust === 'number' ? p.minutesToExhaust : 0
    const early = Math.max(1, Math.round(p.minutesToReset - exhaust))
    return { text: reset + tr(' · ตามจังหวะนี้จะหมดประมาณ ') + durationText(early) + tr(' ก่อนรีเซ็ต'), cls: 'pace-over' }
  }
  return null
}

// localeTag: the language tag for dates and times, from the page language
function localeTag () {
  return { th: 'th-TH', ja: 'ja-JP', ru: 'ru-RU' }[currentLang()] || 'en-GB'
}

// quotaBandCrossings: which quota alerts a new snapshot raises. prev is the
// baseline from the last snapshot (null on the first). Each quota keeps one flag
// per alert: it is set when the alert fires and cleared only on recovery, so a
// value that stays low raises one alert, not one per poll. A quota seen for the
// first time, or a window reset (remaining jumps up), sets the baseline silently.
function quotaBandCrossings (prev, quotas) {
  const next = {}
  const events = []
  for (const q of quotas || []) {
    if (!q || q.confidence !== 'actual' || q.remainingPercent == null) continue
    const key = q.providerId + '|' + q.windowMinutes
    const rem = q.remainingPercent
    const state = q.pace ? q.pace.state : undefined
    const old = prev && prev[key]
    // a rise of 20 points or more is a new window; a small rise is not
    if (!old || rem > old.remaining + 20) {
      next[key] = { remaining: rem, fired: { low40: rem <= 40, low15: rem <= 15, over: state === 'over' } }
      continue
    }
    const fired = Object.assign({}, old.fired)
    if (rem > 45) fired.low40 = false
    if (rem > 20) fired.low15 = false
    if (state === 'under' || state === 'on') fired.over = false
    const event = (kind) => ({ key, providerId: q.providerId, windowMinutes: q.windowMinutes, kind, remainingPercent: rem, pace: q.pace })
    if (rem <= 15 && !fired.low15) { fired.low15 = true; events.push(event('low15')) }
    if (state === 'over' && !fired.over) { fired.over = true; events.push(event('over')) }
    if (rem <= 40 && !fired.low40) { fired.low40 = true; events.push(event('low40')) }
    next[key] = { remaining: rem, fired }
  }
  return { events, next }
}

// quotaAlertText: the toast for one alert, naming the plan and the window
function quotaAlertText (ev) {
  const head = (providerName[ev.providerId] || ev.providerId) + tr(' · รอบ ') + windowName(ev.windowMinutes)
  const reset = ev.pace && typeof ev.pace.minutesToReset === 'number' ? tr(' · รีเซ็ตใน ') + durationText(ev.pace.minutesToReset) : ''
  if (ev.kind === 'over') return head + tr(' · ตามจังหวะนี้จะหมดก่อนรีเซ็ต') + reset
  return head + tr(' · เหลือ ') + Math.round(ev.remainingPercent) + '%' + reset
}

// quotaBaseline is the last snapshot's quota readings, as quotaBandCrossings keeps them
let quotaBaseline = null
// noteQuotaAlerts raises the quota alerts of a new snapshot: at most two, the most
// urgent last, because toast() shows one banner and the last call is the one on screen
function noteQuotaAlerts () {
  if (!st.snap) return
  const r = quotaBandCrossings(quotaBaseline, st.snap.quotas)
  quotaBaseline = r.next
  const rank = { low15: 0, over: 1, low40: 2 }
  const urgent = r.events.slice().sort((a, b) => rank[a.kind] - rank[b.kind]).slice(0, 2)
  for (const ev of urgent.reverse()) toast(quotaAlertText(ev), true)
}

function modelName (id) {
  if (!id) return tr('ไม่ทราบ')
  const m = /^claude-([a-z]+)-(\d+)(?:-(\d+))?/.exec(id)
  if (m) return m[1][0].toUpperCase() + m[1].slice(1) + ' ' + m[2] + (m[3] && m[3].length < 3 ? '.' + m[3] : '')
  if (/^[a-z]+$/.test(id)) return id[0].toUpperCase() + id.slice(1)
  return id
}

// Shift+Tab in the session's own pane, the admin's way to put the mode back after a
// session was recreated. Shown only where the message box works (live, typed into
// through tmux), and never for a protected session, which the service refuses.
function modeSwitch (sess) {
  if (isUser() || !sess.live || !sess.messageVia || sess.readOnly || sess.protected) return null
  const note = sess.runtimeType === 'agyCli' ? tr('Antigravity: กดแล้วสลับ accept-edits → auto → plan')
    : sess.runtimeType === 'codexCli' ? tr('Codex: ปุ่มนี้สลับ plan mode ไม่ใช่โหมดการอนุมัติ')
      : tr('Claude Code: สลับโหมดสิทธิ์ของ Claude Code ตามที่ CLI กำหนด')
  // the hint is the tooltip: as a line of its own it took the header's width
  const btn = h('button', { type: 'button', class: 'ghost modeBtn', title: tr('ส่ง Shift+Tab เข้า session นี้ครั้งเดียว') + ' · ' + note, onclick: () => switchMode(sess, btn) }, tr('สลับโหมด (Shift+Tab)'))
  return btn
}

// one press; the button is off while the request runs, and the result is the toast
async function switchMode (sess, btn) {
  btn.disabled = true
  try {
    await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/mode', { action: 'cycle' }, res => tr('โหมดตอนนี้: ') + (res.mode === 'unknown' ? tr('ไม่ทราบ') : res.mode || tr('ค่าเริ่มต้น')) + (res.footer ? ' · ' + res.footer : ''))
  } finally {
    btn.disabled = false
  }
}

async function switchModel (sess, alias) {
  const ok = await confirmBox(tr('เปลี่ยน model'), tr('จะพิมพ์ /model ') + alias + tr(' เข้า ') + sess.displayName + ' — ' + tr('มีผลกับข้อความถัดไปของ agent ตัวนี้'), tr('ปัจจุบัน: ') + modelName(sess.model) + ' → ' + modelName(alias), tr('เปลี่ยนเลย'))
  if (!ok) return
  await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/model', { model: alias }, () => tr('เปลี่ยน ') + sess.displayName + tr(' เป็น ') + modelName(alias) + tr(' แล้ว'))
}

// room: the OS user whose Codex home the answer is about ('' = this service's own).
// With --os-users every room runs its own Codex as its own user, so the admin's
// request goes to that room's instance (X-Aiagent-As), which writes that user's home.
async function loadModels (room) {
  room = st.as ? '' : (room || '')
  const key = st.models && st.models.room || ''
  if (st.models && key === room && Date.now() - st.models.at < 60000) return st.models
  try { st.models = Object.assign({ at: Date.now(), room }, await api('/models', { as: room })) } catch (e) { st.models = (st.models && key === room && st.models) || { claude: [], agy: [], codex: [], at: 0, room } }
  return st.models
}

// the room a session lives in, as seen from the admin's own list ('' = the service's own)
function sessRoom (sess) {
  if (st.as) return ''
  // the server names the room (sess.room); the repoId === owner guess is only for an older server
  if (sess.room) return sess.room
  return sess.owner && sess.owner !== 'root' && sess.repoId === sess.owner ? sess.owner : ''
}

function userMayPickModel (sess) {
  const b = st.me && st.me.business
  if (!b || !b.enabled || sess.readOnly || sess.protected) return false
  if (sess.runtimeType === 'codexCli') return !!b.codex
  if (sess.runtimeType === 'agyCli') return !!b.agy
  return !!b.claude
}

// The session still runs the Claude Code from before an update, so the newer
// models in the list are unknown to it until it is restarted. The server says
// whether the web may restart it (cliRestart) and whether it is working.
function cliStaleNote (sess) {
  if (!sess.cliOutdated) return null
  const busy = sess.cliRestart === 'busy'
  const box = h('div', { class: 'cliStale' }, h('small', { class: 'note' },
    '🔄 ' + tr('มี Claude Code ใหม่') + ' (' + sess.cliInstalled + ') · ' + tr('session นี้ยังรัน') + ' ' + sess.cliVersion + ' — ' + tr('model ใหม่ใช้ได้หลังเริ่มใหม่')))
  if (isUser() || sess.readOnly) return box
  if (!sess.cliRestart) {
    box.append(h('small', { class: 'note' }, tr('เริ่มใหม่จากเว็บไม่ได้ — ปิดแล้วเปิดใหม่จากที่ที่รันอยู่')))
    return box
  }
  box.append(h('button', { type: 'button', class: 'pill work', disabled: busy, onclick: () => doRestart(sess) }, tr('เริ่มใหม่ด้วยเวอร์ชันใหม่')))
  if (busy) box.append(h('small', { class: 'note' }, tr('รอให้ทำงานเสร็จก่อน')))
  return box
}

function modelRow (sess) {
  const row = h('div', { class: 'modelRow' }, h('span', { class: 'modelChip', title: sess.model || '' }, '🧠 ' + modelName(sess.model)))
  // the model was returned to the session's default (cleared, or work handed in)
  const mr = sess.modelRevert
  if (mr) row.append(h('small', { class: 'note', title: mr.at || '' }, tr('ปรับ model กลับเป็นค่าเริ่มต้น') + ' (' + modelName(mr.from) + ' → ' + modelName(mr.to) + ')' + (mr.applied === 'nextStart' ? ' · ' + tr('มีผลเมื่อเริ่ม session ครั้งถัดไป') : '')))
  const stale = cliStaleNote(sess)
  if (stale) row.append(stale)
  if (isUser() && !userMayPickModel(sess)) { row.append(h('small', { class: 'note' }, tr('admin เป็นผู้กำหนด model'))); return row }
  const codex = sess.runtimeType === 'codexCli'
  // Antigravity: never the Claude list, and nothing is typed into its pane
  if (sess.runtimeType === 'agyCli') { row.append(h('small', { class: 'note' }, tr('model ของ Antigravity เลือกตอนเริ่ม session — เปลี่ยนระหว่างรันไม่ได้'))); return row }
  const can = sess.live && !codex && sess.messageVia
  const room = codex && !isUser() ? sessRoom(sess) : ''
  loadModels(room).then(ms => {
    const where = isUser() ? tr('ห้องของคุณ') : room ? tr('ห้อง ') + room : tr('ของบริการหลัก')
    if (codex) {
      row.append(h('select', {
        'aria-label': tr('model เริ่มต้นของ Codex'),
        title: where,
        onchange: async e => {
          const v = e.target.value
          e.target.value = ''
          if (!v || !await confirmBox(tr('เปลี่ยน model เริ่มต้นของ Codex'), tr('ใช้กับ Codex session ใหม่ที่ aiagent เปิด — session ที่รันอยู่ยังใช้ model เดิม') + ' · ' + where, tr('เป็น ') + v, tr('เปลี่ยน'))) return
          try {
            await api('/codex/model', { method: 'POST', body: { model: v }, as: room })
            toast(tr('Codex ') + where + tr(' จะใช้ ') + v + tr(' กับ session ใหม่ที่ aiagent เปิด — session ที่รันอยู่ยังใช้ model เดิม'))
          } catch (err) { if (err.message !== 'auth') toast(tr('ส่งไม่สำเร็จ') + ' (' + where + '): ' + err.message, true) }
          st.models = null
          poll()
        }
      }, h('option', { value: '' }, tr('model เริ่มต้น') + ' (' + where + '): ' + (ms.codexDefault || '—')), ...(ms.codex || []).filter(m => m.id !== ms.codexDefault).map(m => h('option', { value: m.id }, m.label))))
    } else if (can) {
      const cur = (sess.model || '').toLowerCase()
      row.append(h('select', { 'aria-label': tr('เปลี่ยน model'), onchange: e => { const v = e.target.value; e.target.value = ''; if (v) switchModel(sess, v) } },
        h('option', { value: '' }, tr('เปลี่ยน model…')),
        ...(ms.claude || []).filter(m => m.id !== cur).map(m => h('option', { value: m.id }, m.label))))
    } else {
      row.append(h('small', { class: 'note' }, tr('เปลี่ยนได้เฉพาะ agent ที่รับข้อความจากเว็บ')))
    }
  })
  return row
}

// ----- admin model defaults & idle policy (overview panel) -----
function policySlot () {
  const slot = h('div', { class: 'policySlot' })
  policyBox().then(el => slot.replaceChildren(el))
  return slot
}
async function policyBox () {
  const boxEl = h('div', { class: 'advice policy' }, h('b', null, tr('🧠 Model เริ่มต้น (ตั้งโดย admin)')))
  let p, ms, roots
  try {
    if (st.policy === undefined) await fetchPolicy()
    const r = st.policy
    if (!r) return boxEl
    p = r.policy
    roots = r.trustedRoots || []
    ms = await loadModels()
  } catch (e) { return boxEl }
  const defs = p.defaults || {}
  const makeDl = (id, items) => {
    const seen = new Set()
    return h('datalist', { id }, ...(items || []).filter(m => m && m.id && !seen.has(m.id) && seen.add(m.id)).map(m => h('option', { value: m.id }, m.label)))
  }
  const claudeDl = makeDl('mainModelOpts', ms.claude)
  const agyDl = makeDl('agyModelOpts', ms.agy)
  const codexDl = makeDl('codexModelOpts', ms.codex)
  const ca = h('input', { type: 'text', list: 'mainModelOpts', maxlength: 64, value: defs.claudeAdmin || 'claude-sonnet-5-5' })
  const cn = h('input', { type: 'text', list: 'mainModelOpts', maxlength: 64, value: defs.claudeNew || 'claude-sonnet-5-5' })
  const ag = h('input', { type: 'text', list: 'agyModelOpts', maxlength: 64, value: defs.agy || 'gemini-4-hydrogen-medium' })
  const cx = h('input', { type: 'text', list: 'codexModelOpts', maxlength: 64, value: defs.codex || 'gpt-6.1-terra' })
  const saveDefaults = async () => {
    try {
      const res = await api('/policy/defaults', {
        method: 'POST',
        body: {
          claudeAdmin: ca.value.trim(),
          claudeNew: cn.value.trim(),
          agy: ag.value.trim(),
          codex: cx.value.trim()
        }
      })
      if (st.policy && res && res.policy) st.policy = Object.assign({}, st.policy, { policy: res.policy })
      const nd = (res && res.policy && res.policy.defaults) || {}
      if (nd.claudeAdmin) ca.value = nd.claudeAdmin
      if (nd.claudeNew) cn.value = nd.claudeNew
      if (nd.agy) ag.value = nd.agy
      if (nd.codex) cx.value = nd.codex
      st.models = null
      toast(tr('บันทึก model เริ่มต้นแล้ว'))
      poll()
    } catch (e) { toast(tr('บันทึกไม่ได้: ') + e.message, true) }
  }
  boxEl.append(
    claudeDl, agyDl, codexDl,
    h('label', { class: 'polRow' }, h('span', null, tr('Claude (admin / PM) →')), ca),
    h('label', { class: 'polRow' }, h('span', null, tr('Claude (ห้องผู้ใช้ / session ใหม่) →')), cn),
    h('label', { class: 'polRow' }, h('span', null, 'Antigravity (agy) →'), ag),
    h('label', { class: 'polRow' }, h('span', null, 'Codex →'), cx),
    h('p', { class: 'note' }, tr('ใช้เมื่อเปิด session ใหม่ตามผู้ให้บริการและบทบาท · ระบบไม่สลับหรือลด model อัตโนมัติเมื่อ quota เต็ม')),
    h('button', { type: 'button', class: 'pri', onclick: saveDefaults }, tr('บันทึก')))
  const tiers = p.tiers || {}
  const tierIn = (key, list) => h('input', { type: 'text', list, maxlength: 64, value: tiers[key] || '', 'data-tier': key })
  const tierIns = [tierIn('claudeTop', 'mainModelOpts'), tierIn('claudeSmall', 'mainModelOpts'), tierIn('codexTop', 'codexModelOpts'), tierIn('codexSmall', 'codexModelOpts'), tierIn('agyTop', 'agyModelOpts'), tierIn('agySmall', 'agyModelOpts')]
  // sub-agent cap: Off / Sonnet / Haiku / a custom id, shown only when chosen
  const capNow = tiers.claudeSubagentCap || ''
  const capSel = h('select', { 'data-cap': 'select' }, h('option', { value: '' }, tr('ไม่ใช้เพดาน')), h('option', { value: 'sonnet' }, 'Sonnet'), h('option', { value: 'haiku' }, 'Haiku'), h('option', { value: '*' }, tr('กำหนดเอง')))
  const capCustom = h('input', { type: 'text', list: 'mainModelOpts', maxlength: 64, value: '', 'data-cap': 'custom' })
  capSel.value = ['', 'sonnet', 'haiku'].includes(capNow) ? capNow : '*'
  if (capSel.value === '*') capCustom.value = capNow
  const syncCap = () => { capCustom.style.display = capSel.value === '*' ? '' : 'none' }
  capSel.onchange = syncCap
  syncCap()
  const capValue = () => capSel.value === '*' ? capCustom.value.trim() : capSel.value
  // context cap: no limit, or the tokens at which a Claude session compacts itself
  const winNow = Number(tiers.claudeCompactWindow) || 0
  const winSteps = [200000, 300000, 400000, 600000]
  const winSel = h('select', { 'data-window': 'select' }, h('option', { value: '0' }, tr('ไม่จำกัด')),
    winSteps.concat(winNow && !winSteps.includes(winNow) ? [winNow] : []).map(n => h('option', { value: String(n) }, (n / 1000) + 'K')))
  winSel.value = String(winNow)
  const saveTiers = async () => {
    try {
      const body = {}
      tierIns.forEach(i => { body[i.getAttribute('data-tier')] = i.value.trim() })
      body.claudeSubagentCap = capValue()
      body.claudeCompactWindow = Number(winSel.value) || 0
      const res = await api('/policy/tiers', { method: 'POST', body })
      if (st.policy && res && res.policy) st.policy = Object.assign({}, st.policy, { policy: res.policy })
      st.models = null
      toast(tr('บันทึกระดับ model แล้ว'))
    } catch (e) { toast(tr('บันทึกไม่ได้: ') + e.message, true) }
  }
  boxEl.append(h('hr'), h('b', null, tr('🪜 ระดับ model (งานยาก / งานย่อย)')),
    h('label', { class: 'polRow' }, h('span', null, tr('Claude: ตัวบน / ตัวเล็ก →')), tierIns[0], tierIns[1]),
    h('label', { class: 'polRow' }, h('span', null, tr('Codex: ตัวบน / ตัวเล็ก →')), tierIns[2], tierIns[3]),
    h('label', { class: 'polRow' }, h('span', null, tr('Antigravity: ตัวบน / ตัวเล็ก →')), tierIns[4], tierIns[5]),
    h('label', { class: 'polRow capRow' }, h('span', null, tr('เพดาน model ของ sub-agent (Claude) →')), capSel, capCustom),
    h('p', { class: 'note' }, tr('เมื่อเปิด ทุก sub-agent ของทุก session Claude ที่ aiagent เริ่มจะรันด้วย model นี้ตรง ๆ แม้คำสั่งขอ model อื่นหรือขอตัวเล็กกว่า จึงเป็นทั้งเพดานและพื้น · มีผลเมื่อ session เริ่มหรือเริ่มใหม่ · ปิดไว้คือใช้ model ตัวเล็กเป็นค่าเริ่มต้นโดยไม่บังคับ')),
    h('label', { class: 'polRow capRow' }, h('span', null, tr('เพดาน context ของ session (Claude) →')), winSel),
    h('p', { class: 'note' }, tr('เมื่อถึงจำนวน token นี้ session Claude ที่ aiagent เริ่มจะย่อ context เอง แทนที่จะโตจนเต็มหน้าต่างของ model แล้วอ่านซ้ำทุกรอบ · มีผลเมื่อ session เริ่มหรือเริ่มใหม่')),
    h('p', { class: 'note' }, tr('ตัวกลางคือ model เริ่มต้นด้านบน · session ที่ถูกยกขึ้นเกินค่าเริ่มต้นจะกลับค่าเริ่มต้นเมื่อล้าง context หรือส่งงานเข้ารีวิวเท่านั้น ไม่มีการจับเวลา · ช่องที่เว้นว่างคือยังไม่กำหนด')),
    h('button', { type: 'button', class: 'pri', onclick: saveTiers }, tr('บันทึก')))
  const aa = h('input', { type: 'checkbox' })
  aa.checked = p.autoApproveStart !== false
  const saveAutoApprove = async () => {
    try {
      const res = await api('/policy/autoapprove', { method: 'POST', body: { enabled: aa.checked } })
      if (st.policy && res && res.policy) st.policy = Object.assign({}, st.policy, { policy: res.policy })
      toast(aa.checked ? tr('เปิดโหมดอนุมัติอัตโนมัติตอนเริ่ม session แล้ว') : tr('ปิดโหมดอนุมัติอัตโนมัติตอนเริ่ม session แล้ว'))
    } catch (e) { aa.checked = !aa.checked; toast(tr('บันทึกไม่ได้: ') + e.message, true) }
  }
  boxEl.append(h('hr'), h('b', null, tr('✅ อนุมัติอัตโนมัติตอนเริ่ม session')),
    h('label', { class: 'polRow' }, aa, h('span', null, tr('เริ่ม session ใหม่ในโหมดอนุมัติอัตโนมัติของ CLI'))),
    h('p', { class: 'note' }, tr('ใช้โหมดปลอดภัยของแต่ละ CLI เท่านั้น (ไม่ปิด sandbox) · session ที่รันอยู่ไม่เปลี่ยน · ปิดแล้วจะใช้ค่าเริ่มต้นของ CLI')),
    h('button', { type: 'button', class: 'pri', onclick: saveAutoApprove }, tr('บันทึก')))
  const io = h('input', { type: 'checkbox' })
  io.checked = !!p.idleIdeas
  const im = h('input', { type: 'number', min: 10, max: 1440, step: 5, value: p.idleMinutes || 30 })
  const iq = h('input', { type: 'number', min: 5, max: 95, step: 5, value: p.idleMaxQuota || 50 })
  const wsList = (st.snap.workspaces || []).map(w => w.name)
  const iw = h('select', null, ...(wsList.length ? wsList : [p.idleTarget].filter(Boolean)).map(n => h('option', { value: n }, n)))
  iw.value = p.idleTarget || ''
  const saveIdle = async () => {
    try {
      const res = await api('/policy/idle', { method: 'POST', body: { enabled: io.checked, minutes: Number(im.value), maxQuota: Number(iq.value), target: iw.value } })
      if (st.policy && res && res.policy) st.policy = Object.assign({}, st.policy, { policy: res.policy })
      toast(io.checked ? tr('เปิดงานช่วงว่าง: ว่างเกิน ') + im.value + tr(' นาที และ quota ต่ำกว่า ') + iq.value + '%' : tr('ปิดงานช่วงว่างแล้ว'))
    } catch (e) { toast(tr('บันทึกไม่ได้: ') + e.message, true) }
  }
  boxEl.append(h('hr'), h('b', null, tr('💡 ใช้ช่วงว่างคิดงาน (เสนอก่อน รออนุมัติ)')),
    h('label', { class: 'polRow' }, io, h('span', null, tr('เปิดใช้'))),
    h('label', { class: 'polRow' }, h('span', null, tr('ว่างเกิน')), im, h('span', null, tr('นาที'))),
    h('label', { class: 'polRow' }, h('span', null, tr('และ quota ต่ำกว่า')), iq, h('span', null, '%')),
    h('label', { class: 'polRow' }, h('span', null, tr('ให้ agent ใน workspace')), iw),
    h('p', { class: 'note' }, tr('agent จะคิดไอเดียเกม asset และจุดเสี่ยง/ช้า (ปรึกษา Codex แบบอ่านอย่างเดียวได้) แล้วส่งเป็นหน้าตรวจงานในห้องทดสอบ — ห้ามแก้โค้ดจนกว่าคุณอนุมัติ · สูงสุด 1 ครั้งต่อ 6 ชม. และไม่ส่งซ้ำถ้ายังมีข้อเสนอรอตรวจ')),
    p.lastIdeaAt ? h('p', { class: 'note' }, tr('ส่งล่าสุด ') + ago(p.lastIdeaAt)) : '',
    h('button', { type: 'button', class: 'pri', onclick: saveIdle }, tr('บันทึก')))
  // read-only: roots are changed with `aiagent trust-roots` on the machine
  boxEl.append(h('hr'), h('b', null, tr('📂 โฟลเดอร์ที่เชื่อถืออัตโนมัติ (trusted roots)')),
    roots.length ? h('ul', null, ...roots.map(r => h('li', null, h('code', null, r)))) : h('p', { class: 'note' }, tr('ยังไม่ได้ตั้ง — ไม่มีโฟลเดอร์ไหนถูกเชื่อถืออัตโนมัติ')),
    h('p', { class: 'note' }, tr('แก้ได้ที่เครื่องด้วย aiagent trust-roots add|remove|list')))
  return boxEl
}

// ----- composer suggestions (Tab to accept), from the agent's last message -----
function suggestFrom (text) {
  const out = []
  const add = v => { v = v.trim().replace(/[.。]$/, ''); if (v && v.length <= 120 && !out.includes(v)) out.push(v) }
  const t = text || ''
  const ask0 = (t.match(/needs input:\s*([^\n]+)/) || [])[1] || (t.trim().split('\n').filter(Boolean).pop() || '')
  for (const m of ask0.matchAll(/\(([ก-ฮa-c])\)\s*([^(\n]{2,80})/g)) add('(' + m[1] + ') ' + m[2].replace(/[\s,]*(หรือ|และ|or|and)?[\s,]*$/i, ''))
  for (const m of t.matchAll(/`([^`\n]{3,80})`/g)) {
    const c = m[1].trim()
    if (/^(!|approve |merge |deploy |ทำต่อ|ตกลง|ok\b|yes\b|ใช่)/i.test(c)) add(c)
  }
  // the question the agent is waiting on: prefer its own example answer
  const ask = (t.match(/needs input:\s*([^\n]+)/) || [])[1] || (t.trim().split('\n').filter(Boolean).pop() || '')
  for (const m of ask.matchAll(/\((?:เช่น|ตัวอย่าง|e\.g\.,?)\s*([^)]{2,80})\)/gi)) add(tr('ใช่ ') + m[1])
  if (/ไหม|หรือไม่|ใช่ไหม|\?\s*$/.test(ask)) { add(tr('ใช่')); add(tr('ไม่')) }
  if (!out.length && t) add(tr('ทำต่อได้เลย'))
  if (t) add(tr('สรุปสถานะล่าสุดให้หน่อย'))
  return out.slice(0, 4)
}
// stuckMessageOf returns an unconfirmed or failed message currently stuck on
// session sid — either this browser's own unconfirmed send (st.sending with
// delivery === 'unknown') or a server-held message whose send failed/unknown.
function stuckMessageOf (sid) {
  if (!sid) return null
  const s = st.sending
  if (s && s.sid === sid && s.sent && s.delivery === 'unknown') {
    return { kind: 'sending', text: s.text, send: s }
  }
  const p = pendingOf(sid).find(x => x.state === 'failed' || x.state === 'unknown')
  if (p) return { kind: 'pending', text: p.message || '', pending: p }
  return null
}

async function resendStuck (sess, stuck) {
  if (!sess || !stuck || !stuck.text) return
  await onceFor('stuck:' + sess.sessionId, async () => {
    const text = stuck.text
    if (stuck.kind === 'pending') {
      await api('/sessions/' + encodeURIComponent(sess.sessionId) + '/pending/cancel', { method: 'POST', body: {} }).catch(() => {})
    }
    const mine = st.sending = { sid: sess.sessionId, text, sent: false, at: Date.now() }
    drawSending()
    drawSuggest()
    const ok = await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/message', { message: text, sendId: newSendId(), resend: true }, r => (r.queued
      ? sess.displayName + tr(' กำลังทำงานอยู่ — เก็บข้อความไว้ให้แล้ว จะส่งเองเมื่อว่าง')
      : (mine.delivery = r.delivery) === 'unknown'
        ? tr('พิมพ์ส่งให้ ') + sess.displayName + tr(' แล้ว')
        : r.delivery === 'held'
          ? sess.displayName + tr(' กำลังทำงานอยู่ — ข้อความอยู่ในคิวของ agent แล้ว จะอ่านเมื่อถึงคิว')
          : tr('ส่ง agent แล้ว') + ': ' + sess.displayName) + clearedNote(r))
    if (!ok && st.sending === mine) {
      // Keep the message marked as stuck so the user can still retry or cancel.
      mine.sent = true
      mine.delivery = 'unknown'
      drawSending()
      drawSuggest()
      return
    }
    if (ok) {
      mine.sent = true
      drawSending()
      drawSuggest()
      setTimeout(() => {
        if (st.sending === mine && mine.delivery !== 'unknown') st.sending = null
        updateChat(true)
        drawSuggest()
      }, 1500)
    }
  })
}

async function cancelStuck (sess, stuck) {
  if (!sess || !stuck) return
  if (stuck.kind === 'sending') {
    if (st.sending === stuck.send) st.sending = null
    drawSending()
    drawSuggest()
    toast(tr('ยกเลิกข้อความที่ค้างแล้ว'))
    return
  }
  await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/pending/cancel', {}, r => tr('ยกเลิกแล้ว ') + (r.cancelled || 0) + tr(' ข้อความ'))
  drawSuggest()
}

function suggestChips (sess, list, targetTa) {
  const chips = []
  const stuck = sess ? stuckMessageOf(sess.sessionId) : null
  if (stuck) {
    const preview = stuck.text ? (stuck.text.length > 36 ? stuck.text.slice(0, 36) + '…' : stuck.text) : ''
    if (stuck.text) {
      chips.push(h('button', {
        type: 'button',
        class: 'sug retry',
        title: tr('ส่งข้อความที่ค้างซ้ำ: ') + stuck.text,
        onclick: () => resendStuck(sess, stuck)
      }, h('span', { class: 'sugTag' }, '↻'), tr('ส่งซ้ำ') + (preview ? ' · ' + preview : '')))
    }
    chips.push(h('button', {
      type: 'button',
      class: 'sug cancel',
      title: tr('ยกเลิกข้อความที่ค้างไว้'),
      onclick: () => cancelStuck(sess, stuck)
    }, h('span', { class: 'sugTag' }, '✕'), tr('ยกเลิกข้อความที่ค้าง')))
  }
  for (let i = 0; i < list.length; i++) {
    const v = list[i]
    chips.push(h('button', {
      type: 'button',
      class: 'sug' + (i === 0 ? ' first' : ''),
      title: i === 0 ? tr('กด Tab เพื่อใช้') : tr('คลิกเพื่อใช้'),
      onclick: () => useSuggest(v, targetTa)
    }, i === 0 && !targetTa ? h('kbd', null, 'Tab') : '', v))
  }
  return chips
}

function drawSuggest () {
  const sess = composerSession()
  const list = sess ? (st.suggest || []) : []
  const pairs = [[$('suggest'), null], [$('sheetSuggest'), $('panelPopFoot') ? $('panelPopFoot').querySelector('textarea') : null]]
  for (const [box, ta] of pairs) {
    if (!box) continue
    const chips = suggestChips(sess, list, ta)
    box.hidden = !chips.length
    box.replaceChildren(...chips)
  }
}
function useSuggest (v, targetTa) {
  const ta = targetTa || $('askText')
  ta.value = v
  ta.focus()
  ta.setSelectionRange(v.length, v.length)
  if (ta === $('askText')) growText()
  else { ta.style.height = 'auto'; ta.style.height = Math.min(160, ta.scrollHeight + 2) + 'px' }
}

// ----- reviews: HTML pages agents file for the operator to check -----
// Messages the service is holding for this agent because it was busy.
function pendingOf (sid) {
  return ((st.snap && st.snap.pending) || []).filter(p => p.sessionId === sid)
}

function openReviewsOf (sid) {
  return (st.reviews || []).filter(r => r.status === 'open' && r.sessionId && sid.startsWith(r.sessionId.slice(0, 8)) && r.sessionId.startsWith(sid.slice(0, 8)))
}
function openPages () {
  return (st.reviews || []).filter(r => r.status === 'open')
}
function sessOfReview (r) {
  return r.sessionId ? allSessions().find(x => x.sessionId.startsWith(r.sessionId) || r.sessionId.startsWith(x.sessionId)) : null
}
// the running sessions that can take an answer whose own session cannot be
// reached: those of the review's own room (the service's own for the rest),
// admins first
function reviewTakers (r, sessions) {
  return sessions.filter(x => x.live && x.messageVia && !x.readOnly && (x.room || '') === (r.owner || ''))
    .sort((a, b) => (b.role === 'admin') - (a.role === 'admin'))
}
// the requests that have not ended; an ended one stays on its review's own page
function shownRequests (actions) {
  return actions.filter(a => ['pending', 'approved', 'sent', 'doing', 'failed'].includes(a.status))
}
// several pinned admin sessions: which one takes the requests is the admin's to
// say, once; until then every approved request waits
function takerPicker (actions) {
  if (isUser() || !actions.some(a => a.status === 'approved' && a.waiting === 'มี session admin ที่ปักหมุดและทำงานอยู่มากกว่าหนึ่ง')) return null
  const sel = h('select', { 'aria-label': tr('session ที่รับคำขอ') }, ...(st.snap.sessions || []).filter(x => x.live && x.role === 'admin' && x.runtimeType === 'claudeCode' && !x.room)
    .map(x => h('option', { value: x.sessionId }, x.displayName)))
  return h('div', { class: 'actionCard approved' },
    h('b', null, tr('ปักหมุด session admin ไว้หลายตัว เลือกตัวที่รับคำขอ MR')),
    h('p', { class: 'note' }, tr('เลือกครั้งเดียว คำขอที่รออยู่จะถูกส่งต่อทีละงาน')),
    sel,
    h('div', { class: 'actionBtns' }, h('button', { type: 'button', class: 'pri', onclick: () => onceFor('actionsession', async () => {
      if (!sel.value || !await act('/admin-actions/session', { sessionId: sel.value }, () => tr('คำขอ MR จะส่งให้ ') + sel.selectedOptions[0].textContent)) return
      setTimeout(reloadReviews, 21000) // the next round sends the first one
    }) }, tr('ใช้ session นี้'))))
}
// What the review list shows: only what still waits (each page load starts
// there), or the finished work too.
function reviewFilter (redraw) {
  const opt = (value, label) => h('option', { value, selected: (value === 'all') === !!st.revAll }, label)
  return h('select', { class: 'revFilter', 'aria-label': tr('เลือกงานที่แสดง'), onchange: e => { st.revAll = e.currentTarget.value === 'all'; redraw() } },
    opt('open', tr('เฉพาะที่ค้างอยู่')), opt('all', tr('ทั้งหมด')))
}
// the list with its choice, for the test room's screen
function reviewBox () {
  const box = h('div')
  const draw = () => box.replaceChildren(reviewFilter(draw), reviewList(st.revAll, true))
  draw()
  return box
}
function reviewList (withPast, alone) {
  const all = st.reviews || []
  const open = all.filter(r => r.status === 'open')
  const past = withPast ? all.filter(r => r.status !== 'open') : []
  const row = r => {
    const sess = sessOfReview(r)
    return h('button', { type: 'button', class: 'revItem ' + r.status, onclick: () => { if ($('screenPop').open) $('screenPop').close(); openReview(r.id) } },
      h('b', null, (r.status === 'open' ? '🧪 ' : r.status === 'approved' ? '✅ ' : r.status === 'superseded' ? '↪ ' : '✏️ ') + r.title),
      r.supersededBy ? h('span', { class: 'revBadge' }, tr('แทนที่ด้วย ') + reviewTitleOf(r.supersededBy)) : null,
      r.supersedes && r.supersedes.length ? h('span', { class: 'revBadge merged' }, tr('รวมรอบก่อนหน้า {n} รอบ').replace('{n}', r.supersedes.length)) : null,
      h('small', null, (r.owner ? tr('จากห้อง ') + r.owner + ' · ' : '') + (sess ? sess.displayName : r.runtime === 'codexCli' ? 'Codex' : tr('ไม่ระบุ session')) + ' · ' + ago(r.createdAt)),
      r.summary ? h('p', null, r.summary) : null)
  }
  const actions = shownRequests(st.actions || [])
  const ended = withPast ? (st.actions || []).filter(a => !actions.includes(a)) : []
  return h('div', { class: 'revList' },
    actions.length ? h('h3', null, tr('คำขอให้ admin ทำต่อ')) : null,
    takerPicker(actions), actions.map(a => adminActionCard(a)),
    h('h3', null, tr('งานรอตรวจ (') + open.length + ')' + (alone ? '' : tr(' · ห้องทดสอบ'))),
    open.length ? open.map(row) : h('p', { class: 'note' }, tr('ยังไม่มีหน้าตรวจงาน — ให้ agent สร้างหน้า HTML สรุปงานแล้วรัน: aiagent review --title "…" page.html')),
    ended.length ? h('h3', null, tr('คำขอที่จบแล้ว')) : null, ended.map(a => adminActionCard(a)),
    past.length ? h('h3', null, tr('ตรวจแล้วล่าสุด')) : null, past.map(row))
}

function reviewTitleOf (id) {
  const r = (st.reviews || []).find(x => x.id === id)
  return r ? r.title : id
}
// On the page that replaced earlier rounds of the same work (r.supersedes):
// those rounds, each opening its own page, and what they asked to fix
// (r.carried, from the answers the service recorded) as a list to tick off,
// plus needs-fix notes still drafted in this browser on a replaced page.
function reviewRounds (r) {
  const ids = r.supersedes || []
  if (!ids.length) return null
  const asked = (r.carried || []).map(c => ({ from: c.reviewTitle, item: c.item, note: c.note }))
  for (const id of ids) {
    let draft = null
    try { draft = JSON.parse(localStorage.getItem('aiagentReviewDraft:' + id) || 'null') } catch (e) { /* private mode */ }
    for (const it of Array.isArray(draft) ? draft : []) {
      if (it && it.verdict === 'revise' && (it.note || '').trim()) asked.push({ from: reviewTitleOf(id) + tr(' (ร่างที่ยังไม่ได้ส่ง)'), item: it.title, note: it.note.trim() })
    }
  }
  return h('div', { class: 'revRounds' },
    h('b', null, tr('รวมรอบก่อนหน้า {n} รอบ').replace('{n}', ids.length)),
    h('ul', null, ...ids.map(id => h('li', null, h('button', { type: 'button', class: 'ghost revLink', onclick: () => openReview(id) }, reviewTitleOf(id))))),
    asked.length ? h('b', null, tr('สิ่งที่ขอแก้ในรอบก่อน (ตรวจว่าแก้ครบ)')) : null,
    asked.length ? h('ul', { class: 'revCarried' }, ...asked.map(a => h('li', null, h('label', null, h('input', { type: 'checkbox' }), ' ', h('span', null, h('b', null, a.item || tr('ทั้งหน้า')), ' — ' + a.note, h('small', null, ' · ' + a.from)))))) : null)
}

// After a review's message went to its agent: close the review popup and open
// that session on its chat tab, so the owner sees the message that went in.
// A stopped session that was just resumed may not be in the snapshot yet, and
// the transcript can lag the send, so it looks again a few times.
// After a review is answered: read the list again now, and once more a few
// seconds later (a busy agent gets the answer from the outbox, and a room's
// list is read through its own instance), so the answered one leaves the list
// without a manual refresh.
function refreshReviews () {
  st.revAt = 0
  poll()
  setTimeout(() => { st.revAt = 0; poll() }, 6000)
}
// to: the session the admin picked instead of the review's own
function sentToSession (r, to) {
  if ($('reviewDlg').open) $('reviewDlg').close()
  let tries = 0
  const look = () => {
    const sess = to ? sessOfReview({ sessionId: to }) : sessOfReview(r)
    if (!sess) {
      if (++tries < 8) setTimeout(look, 2000)
      return
    }
    st.tab = 'chat'
    select('session', sess.sessionId)
    for (const ms of [1500, 5000]) setTimeout(() => { if (st.sel && st.sel.id === sess.sessionId) updateChat(true) }, ms)
  }
  look()
}

// reviewCard is one item of the review window's list: a real button inside the
// card, so Enter and Space work and the focus shows; pressing it asks the
// framed page to scroll to that item's section. The current item says so in
// words too (revHere), not by colour alone.
function reviewCard (it, i, cur, pick) {
  return h('li', { class: 'revCheck ' + (it.verdict || 'todo') + (cur ? ' cur' : '') },
    h('button', { type: 'button', class: 'revCheckBtn', 'aria-current': cur ? 'true' : null, title: tr('ไปที่ข้อนี้ในหน้า'), onclick: () => pick(i) },
      h('b', null, (i + 1) + '. ' + it.title),
      h('span', null, it.verdict === 'approve' ? '✅ ' + tr('ผ่าน') : it.verdict === 'revise' ? '✏️ ' + tr('ต้องแก้ไข') : tr('ยังไม่ตรวจ')),
      h('span', { class: 'revHere', hidden: cur ? null : '' }, '📍 ' + tr('ข้อนี้')),
      it.verdict === 'revise' && it.note ? h('small', null, it.note) : null))
}
// reviewFocusOf: the item a message from the framed page names as the one a
// verdict was just pressed in, or -1. The page is sandboxed and untrusted:
// only a whole number that names an item counts.
function reviewFocusOf (data, n) {
  const f = data ? data.focus : undefined
  return typeof f === 'number' && Number.isInteger(f) && f >= 0 && f < n ? f : -1
}
async function openReview (id) {
  const r = (st.reviews || []).find(x => x.id === id)
  if (!r) return
  const sess = sessOfReview(r)
  const open = r.status === 'open'
  // The service sends to the session stored on the review: a running one
  // through its own channel, a stopped Claude Code one by resuming it.
  const resumable = r.runtime === 'claudeCode' && !!r.sessionId
  const canSend = open && !!r.sessionId && (sess && sess.live ? !!sess.messageVia : resumable)
  // not only when canSend is false: a stopped session may turn out to be gone
  const takers = open && !isUser() && !(sess && sess.live && sess.messageVia) ? reviewTakers(r, allSessions()) : []
  let sendTo = ''
  const maySend = () => canSend || !!sendTo
  // answered, typed, but never seen in the transcript: it may not have arrived
  const unconfirmed = !open && !!r.sentAt && r.delivery === 'unknown' && r.sentVia !== 'queued' && !!(r.sentTo || r.sessionId)
  const cantSendWhy = unconfirmed
    ? tr('ผลตรวจนี้พิมพ์ให้ agent ไปแล้วแต่ยังไม่ยืนยันว่าถึง — เปิด session ดูก่อน ถ้าไม่ถึงกดส่งซ้ำ')
    : r.status === 'superseded'
    ? tr('หน้านี้ถูกแทนที่ด้วยหน้าใหม่แล้ว — ตรวจหน้าล่าสุดแทน')
    : !open
    ? tr('งานนี้ตรวจไปแล้ว — ส่งซ้ำไม่ได้ (คัดลอกข้อความได้)')
    : !r.sessionId
      ? tr('หน้านี้ไม่ได้บอกว่ามาจาก session ไหน — กดคัดลอกแล้ววางใน Claude / Codex เอง')
      : sess && sess.live
        ? tr('ส่งตรงไม่ได้: ') + (sess.messageBlocked || tr('session นี้รับข้อความจากเว็บไม่ได้')) + tr(' — กดคัดลอกแล้ววางเอง')
        : tr('session นี้ไม่ได้รันอยู่และเปิดต่อจากเว็บไม่ได้ — กดคัดลอกแล้ววางเอง')
  // The result of a send, shown in the dialog itself: the page banner sits
  // under this modal, so a toast alone was invisible and the button looked dead.
  const sendState = h('p', { class: 'revSendState', role: 'status', 'aria-live': 'polite', hidden: true })
  const showSend = (text, kind) => {
    sendState.hidden = false
    sendState.className = 'revSendState ' + (kind || '')
    sendState.textContent = text
  }
  const taker = () => sendTo ? takers.find(x => x.sessionId === sendTo) : sess
  const takerName = () => taker() ? taker().displayName : (sendTo || r.sentTo || r.sessionId || '').slice(0, 8)
  const sentText = res => res.queued
    ? tr('⏳ ') + (takerName() || tr('agent')) + tr(' กำลังทำงานอยู่ — เก็บข้อความไว้แล้ว จะพิมพ์ให้อัตโนมัติเมื่อว่าง')
    : (res.delivery === 'unknown' ? tr('⚠ พิมพ์ให้ ') + takerName() + tr(' แล้ว') : '✅ ' + tr('ส่ง agent แล้ว') + ': ' + takerName()) +
      (res.status ? ' · ' + sentChip(res).textContent : res.delivery === 'acked' ? tr(' · agent ได้รับแล้ว') : res.delivery === 'held' ? tr(' · อยู่ในคิวของ agent แล้ว') : tr(' · ยังไม่ยืนยันว่าถึง agent — เปิด session ดูก่อนส่งซ้ำ'))
  // sent but not recorded: saying "send again" would type it twice
  const failText = e => e.code === 'AIAGENT_REVIEW_SENT_UNSAVED'
    ? '⚠ ' + e.message
    : tr('❌ ส่งไม่สำเร็จ: ') + e.message + tr(' — งานยังไม่ถูกปิด กดส่งใหม่ หรือคัดลอกแล้ววางเองได้')
  const sendingText = tr('กำลังส่งให้ agent… (ถ้าต้องเปิด session ต่ออาจใช้ครึ่งนาที)')
  // the commit this dialog shows: a pass asks for the merge of this one only
  const shownCommit = r.code ? r.code.commit : ''
  const action = (st.actions || []).find(a => a.reviewId === r.id)
  // after an answer: say what became of the merge request
  const withNote = (msg, res) => decisionNote(res) ? msg + ' · ' + decisionNote(res) : msg
  let busy = false
  let items = null
  let confirmed = false
  let ready = false
  let timer = 0
  let seq = 0
  // The verdicts are kept per review in this browser until the answer is
  // recorded, so closing the dialog or reloading loses nothing. The framed
  // page cannot keep them itself: it is sandboxed without same-origin.
  const draftKey = 'aiagentReviewDraft:' + id
  const dropDraft = () => { try { localStorage.removeItem(draftKey) } catch (e) { /* private mode */ } }
  const readDraft = () => { try { return JSON.parse(localStorage.getItem(draftKey) || 'null') } catch (e) { return null } }
  const saveDraft = list => {
    try {
      if (list.some(it => it.verdict || (it.note || '').trim())) localStorage.setItem(draftKey, JSON.stringify(list))
      else localStorage.removeItem(draftKey)
    } catch (e) { /* private mode: the verdicts live as long as the dialog */ }
  }
  // a replaced page keeps its draft: the page that replaced it lists it
  if (!open && r.status !== 'superseded') dropDraft()
  $('reviewTitle').textContent = tr('🧪 ตรวจงาน · ') + r.title
  $('reviewFrame').removeAttribute('src')
  $('reviewFrame').classList.remove('rvFull')
  reviewTabs(r)

  const note = h('textarea', { rows: 2 })
  // Pictures for the note: a screenshot with the mistake circled says more
  // than a sentence. They are uploaded like a composer picture and their
  // paths ride in the note, which is what the service sends to the agent.
  const pics = []
  const picsBusy = () => pics.some(p => p.busy)
  const noteText = () => {
    const done = pics.filter(p => p.path)
    return note.value + (done.length ? (note.value.trim() ? '\n\n' : '') + attachLines(done) : '')
  }
  const picGrid = h('div', { class: 'trayGrid' })
  const picInput = h('input', { type: 'file', accept: 'image/png,image/jpeg,image/gif,image/webp,.zip,application/zip,application/x-zip-compressed,.md,.markdown,.txt,text/markdown,text/plain', multiple: '', hidden: '' })
  const sizeText = n => n >= 1048576 ? (n / 1048576).toFixed(1) + ' MB' : Math.max(1, Math.round(n / 1024)) + ' KB'
  const picBtn = h('button', { type: 'button', class: 'ghost', disabled: !open, onclick: () => picInput.click() }, tr('📎 แนบภาพ'))
  const drawPics = () => {
    picGrid.replaceChildren(...pics.map((p, i) => h('div', { class: 'thumb' + (p.busy ? ' busy' : '') + (p.kind === 'zip' ? ' zipChip' : '') },
      p.kind
        ? h('span', { class: 'zipTile', title: p.name }, h('b', null, p.kind === 'text' ? 'TXT' : 'ZIP'), h('small', null, p.name + ' · ' + sizeText(p.size)))
        : h('img', { src: p.url, alt: tr('รูปแนบ ') + (i + 1), title: tr('คลิกเพื่อดูภาพใหญ่'), onclick: () => openLightbox(p.url) }),
      h('button', { type: 'button', 'aria-label': tr('ลบรูป ') + (i + 1), onclick: () => { if (p.url) URL.revokeObjectURL(p.url); pics.splice(pics.indexOf(p), 1); drawPics(); picsChanged() } }, '×'))))
    picBtn.disabled = !open || pics.length >= 10
  }
  const addPics = async list => {
    let skipped = 0
    const fresh = []
    for (const f of list) {
      if (!f) continue
      const zip = isZipFile(f)
      const text = !zip && isTextFile(f)
      if ((!zip && !text && !/^image\/(png|jpeg|gif|webp)$/.test(f.type)) || (zip && f.size > maxZipBytes) || (text && f.size > maxTextBytes) || pics.length + fresh.length >= 10) { skipped++; continue }
      fresh.push(zip
        ? { blob: f, url: '', path: '', busy: true, kind: 'zip', name: f.name || 'zip', size: f.size || 0 }
        : text
          ? { blob: f, url: '', path: '', busy: true, kind: 'text', name: f.name || 'text', size: f.size || 0 }
          : { blob: f, url: URL.createObjectURL(f), path: '', busy: true })
    }
    if (skipped) toast(tr('แนบไม่ได้ ') + skipped + tr(' ไฟล์ — ช่องนี้รับเฉพาะ PNG, JPEG, GIF, WebP, zip และไฟล์ข้อความ .md / .txt (ไม่เกิน 50 MB, ข้อความไม่เกิน 1 MB) รวมไม่เกิน 10 ไฟล์'), true)
    if (!fresh.length) return
    pics.push(...fresh)
    drawPics()
    paint()
    for (const p of fresh) {
      try {
        p.path = await uploadFile(p.blob, p.kind === 'zip' || p.kind === 'text', p.kind === 'text' ? textHint(p.name) : '')
      } catch (e) {
        const i = pics.indexOf(p)
        if (i >= 0) pics.splice(i, 1)
        if (p.url) URL.revokeObjectURL(p.url)
        toast(tr('อัปโหลดไม่สำเร็จ: ') + e.message, true)
      }
      p.busy = false
      drawPics()
      picsChanged()
    }
  }
  picInput.addEventListener('change', () => { addPics(picInput.files); picInput.value = '' })
  note.addEventListener('paste', e => {
    const files = [...(e.clipboardData ? e.clipboardData.items : [])].filter(i => i.kind === 'file').map(i => i.getAsFile())
    if (!files.length || !open) return
    e.preventDefault()
    addPics(files)
  })
  const picRow = h('div', { class: 'revPics' }, h('div', { class: 'revPicsHead' }, picBtn, picInput, h('span', { class: 'note' }, tr('วงจุดที่ผิดในภาพแล้วแนบ หรือวางภาพลงในช่องหมายเหตุได้ รับไฟล์ zip ด้วย (เช่นชุดไอคอน ไม่เกิน 50 MB)'))), picGrid)
  const checks = h('ul', { class: 'revChecks' })
  const status = h('p', { class: 'note' }, tr('กำลังอ่านหน้าตรวจ…'))
  const queue = h('pre', { class: 'revQueue' }, tr('ยังไม่ได้ยืนยันผลตรวจ — ตรวจทุกข้อในหน้าแล้วกดยืนยัน'))
  const out = h('pre', { class: 'revReply', hidden: true })
  const confirmBtn = h('button', { type: 'button', class: 'pri', disabled: true, onclick: () => confirmItems() }, tr('ยืนยันผลตรวจ'))
  const sendBtn = h('button', { type: 'button', class: 'pri', disabled: true, onclick: () => finish(true) }, tr('ส่งให้ agent'))
  const copyBtn = h('button', { type: 'button', class: 'ghost', disabled: true, onclick: () => finish(false) }, tr('คัดลอกและปิดงาน'))
  const itemsBox = h('div', { class: 'revItems', hidden: true },
    h('p', { class: 'note' }, tr('ตรวจทีละข้อในหน้า (ผ่าน / ต้องแก้ไข) แล้วกดยืนยันผลตรวจ')),
    checks,
    confirmBtn,
    h('h3', null, tr('ข้อความรอส่ง')),
    queue,
    h('p', { class: 'note' }, tr('แก้ผลข้อไหน ข้อความรอส่งจะอัปเดตให้เอง')),
    h('div', { class: 'revBtns' }, sendBtn, copyBtn))
  const decideLegacy = async (decision, sendIt) => {
    if (decision === 'revise' && !noteText().trim()) { note.focus(); toast(tr('บอกสิ่งที่ต้องแก้ก่อน'), true); return }
    if (picsBusy()) { toast(tr('รูปยังอัปโหลดไม่เสร็จ — รออีกครู่แล้วกดส่งอีกที'), true); return }
    if (busy) return
    busy = true
    const sends = [...legacyBox.querySelectorAll('button.pri, button.warn')]
    sends.forEach(b => { b.disabled = true })
    if (sendIt) showSend(sendingText, 'busy')
    try {
      const res = await call('/decision', { decision, note: noteText(), send: sendIt, sendTo: sendIt ? sendTo : '', expectCommit: shownCommit })
      out.hidden = false
      out.textContent = res.reply
      if (!sendIt) copyText(res.reply, { textContent: '' })
      const msg = withNote(sendIt ? sentText(res) : tr('คัดลอกข้อความตอบกลับแล้ว — วางใน session ได้เลย'), res)
      showSend(msg, 'ok')
      toast(msg)
      refreshReviews()
      if (sendIt) sentToSession(r, sendTo)
    } catch (e) {
      showSend(failText(e), 'bad')
      toast(failText(e), true)
      busy = false
      sends.forEach(b => { b.disabled = !maySend() })
    }
  }
  const legacyBox = h('div', { hidden: true },
    h('div', { class: 'revBtns' },
      h('b', null, tr('✅ ตกลง ปิดงาน')),
      h('button', { type: 'button', class: 'ghost', onclick: () => decideLegacy('approve', false) }, tr('คัดลอกข้อความ')),
      h('button', { type: 'button', class: 'pri', disabled: !canSend, onclick: () => decideLegacy('approve', true) }, tr('ส่งให้ agent'))),
    h('div', { class: 'revBtns' },
      h('b', null, tr('✏️ ขอแก้ไขเพิ่มเติม')),
      h('button', { type: 'button', class: 'ghost', onclick: () => decideLegacy('revise', false) }, tr('คัดลอกข้อความ')),
      h('button', { type: 'button', class: 'warn', disabled: !canSend, onclick: () => decideLegacy('revise', true) }, tr('ส่งให้ agent'))))

  const call = (path, body) => api('/reviews/' + encodeURIComponent(id) + path, { method: 'POST', body })
  const paint = () => {
    if (items === null) { status.hidden = false; itemsBox.hidden = true; legacyBox.hidden = true; return }
    status.hidden = true
    const list = items.length > 0
    itemsBox.hidden = !list
    legacyBox.hidden = list
    note.placeholder = list ? tr('หมายเหตุรวมถึงผู้ทำงาน (ไม่บังคับ)') : tr('หมายเหตุ / สิ่งที่ต้องแก้ (ถ้าขอแก้ต้องใส่)')
    if (!list) return
    checks.replaceChildren(...items.map((it, i) => reviewCard(it, i, i === cur, jumpTo)))
    const judged = items.every(it => it.verdict)
    confirmBtn.disabled = !judged || !open || confirmed
    confirmBtn.textContent = confirmed ? tr('ยืนยันผลตรวจแล้ว') : tr('ยืนยันผลตรวจ')
    sendBtn.disabled = !maySend() || !ready || busy || picsBusy()
    copyBtn.disabled = !open || !ready || busy || picsBusy()
  }
  // Jump: pressing a card scrolls the framed page to that item's section (the
  // frame does it: it is sandboxed, only a message reaches it). Where the
  // layout stacks, the frame is above the list, so it is brought into view
  // first. The card is marked current in place, so its focus is kept.
  let cur = -1
  const calm = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches
  const stacked = () => window.matchMedia('(max-width: 900px)').matches
  const markCur = i => {
    cur = i
    ;[...checks.children].forEach((li, k) => {
      li.classList.toggle('cur', k === i)
      const here = li.querySelector('.revHere')
      if (here) here.hidden = k !== i
      const b = li.querySelector('.revCheckBtn')
      if (b) { if (k === i) b.setAttribute('aria-current', 'true'); else b.removeAttribute('aria-current') }
    })
  }
  const jumpTo = i => {
    markCur(i)
    if ($('reviewFrame').hidden) $('rvTabPage').click()
    if (stacked()) $('reviewFrame').scrollIntoView({ behavior: calm() ? 'auto' : 'smooth', block: 'start' })
    const w = $('reviewFrame').contentWindow
    if (w) w.postMessage({ aiagentReviewJump: i }, '*')
  }
  // the other way: a verdict pressed in the page shows its card as current
  // and, where the list sits beside the page, brings it into view
  const focusCard = i => {
    markCur(i)
    if (!stacked() && checks.children[i]) checks.children[i].scrollIntoView({ behavior: calm() ? 'auto' : 'smooth', block: 'nearest' })
  }
  const composeNow = async () => {
    timer = 0
    const mine = ++seq
    const missing = items.findIndex(it => it.verdict === 'revise' && !(it.note || '').trim())
    if (missing >= 0) {
      ready = false
      queue.textContent = tr('ใส่สิ่งที่ต้องแก้ในข้อ ') + (missing + 1) + tr(' ก่อน')
      paint()
      return
    }
    try {
      const res = await call('/compose', { items, note: noteText() })
      if (mine !== seq) return
      ready = true
      queue.textContent = res.reply
    } catch (e) {
      if (mine !== seq) return
      ready = false
      queue.textContent = tr('ร่างข้อความไม่ได้: ') + e.message
    }
    paint()
  }
  const later = () => { clearTimeout(timer); timer = setTimeout(composeNow, 250) }
  // once confirmed, the message to send is below the list: bring the send
  // button into view instead of leaving the owner to scroll for it
  const confirmItems = async () => {
    confirmed = true
    await composeNow()
    sendBtn.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }
  // The reply went out once but no transcript showed it: the service refuses
  // a second press (AIAGENT_REVIEW_UNCONFIRMED) and sends it again only when
  // the operator says so here, as a composer's "send again" does.
  const sendAgain = async (why) => {
    if (!await confirmBox(tr('ผลตรวจนี้ส่งไปแล้ว'), why, r.reply || '', tr('ส่งซ้ำ'))) {
      toast(tr('ไม่ได้ส่งซ้ำ — ข้อความเดิมส่งไปแล้ว'), true)
      return null
    }
    showSend(sendingText, 'busy')
    return call('/decision', { send: true, resend: true })
  }
  const sentAgain = res => {
    const msg = sentText(res)
    showSend(msg, 'ok')
    toast(msg)
    refreshReviews()
    sentToSession(r, r.sentTo)
  }
  const finish = async (sendIt) => {
    if (!ready || busy) return
    busy = true
    paint()
    if (sendIt) showSend(sendingText, 'busy')
    try {
      let res
      try {
        res = await call('/decision', { items, note: noteText(), send: sendIt, sendTo: sendIt ? sendTo : '', expectCommit: shownCommit })
      } catch (refused) {
        if (!sendIt || refused.code !== 'AIAGENT_REVIEW_UNCONFIRMED') throw refused
        res = await sendAgain(refused.message)
        if (!res) { sendState.hidden = true; busy = false; paint(); return }
      }
      dropDraft()
      queue.textContent = res.reply
      ready = false
      confirmBtn.disabled = true
      let msg
      if (sendIt) msg = sentText(res)
      else { copyText(res.reply, { textContent: '' }); msg = tr('คัดลอกข้อความตอบกลับแล้ว — วางใน session ได้เลย') }
      msg = withNote(msg, res)
      showSend(msg, 'ok')
      toast(msg)
      refreshReviews()
      if (sendIt) sentToSession(r, sendTo)
    } catch (e) {
      showSend(failText(e), 'bad')
      toast(failText(e), true)
      busy = false
      paint()
    }
  }
  note.addEventListener('input', () => { if (confirmed) later() })
  // a picture added or removed changes the message waiting to be sent
  function picsChanged () { paint(); if (confirmed && items && items.length) later() }

  if (st.reviewMsg) window.removeEventListener('message', st.reviewMsg)
  st.reviewMsg = e => {
    if (e.source !== $('reviewFrame').contentWindow || !e.data) return
    // the page opened its enlarge view: give it the whole window, not the frame
    if (typeof e.data.aiagentReviewFull === 'boolean') { $('reviewFrame').classList.toggle('rvFull', e.data.aiagentReviewFull); return }
    if (e.data.aiagentReview !== true) return
    // the framed page cannot read the page language: hand it the bar's words
    e.source.postMessage({ aiagentReviewLabels: { ok: tr('ผ่าน'), fix: tr('ต้องแก้ไข'), placeholder: tr('ต้องแก้อะไร (บังคับเมื่อเลือกต้องแก้ไข)'), here: tr('ตรงนี้'), grip: tr('ลากมุมขวาล่างของช่องเพื่อขยาย') } }, '*')
    items = e.data.items || []
    // A freshly loaded page reports every item unjudged (its buttons cannot
    // unjudge one): hand it the draft instead of saving over the draft.
    const draft = open && items.every(it => !it.verdict) ? readDraft() : null
    if (Array.isArray(draft) && draft.some(it => it && it.verdict)) e.source.postMessage({ aiagentReviewRestore: true, items: draft }, '*')
    else if (open) saveDraft(items)
    paint()
    const at = reviewFocusOf(e.data, items.length)
    if (at >= 0) focusCard(at)
    if (confirmed) later()
  }
  window.addEventListener('message', st.reviewMsg)

  // A room's page the admin has approved can be handed to the admin's own
  // session, which is the one allowed to push and open the merge request. It
  // is a second, separate act: approving answers the room and nothing more.
  const adminSess = isUser() ? [] : st.snap.sessions.filter(x => (x.role === 'admin' || x.protected) && x.live && x.messageVia)
  let handOver = null
  // a page passed before without a request (or one refused then): ask for it now.
  // A recorded request replaces the hand-over: two ways would push twice.
  const askMerge = (r.owner || isUser()) && r.status === 'approved' && r.code && !action
    ? h('div', { class: 'handOver' },
        h('b', null, tr('ขอ MR ของงานที่ผ่านแล้ว')),
        h('p', { class: 'note' }, isUser() ? tr('ส่งคำขอ MR ของ commit นี้ให้ admin อนุมัติ') : tr('สร้างรายการรออนุมัติ MR ของ commit นี้ แล้วกดอนุมัติในรายการอีกครั้ง ระบบจึงส่งให้ session admin')),
        h('button', { type: 'button', class: 'pri', onclick: () => onceFor('askmerge:' + r.id, async () => {
          if (!await act('/admin-actions', { reviewId: r.id, commit: shownCommit }, () => tr('สร้างรายการรออนุมัติ MR แล้ว'))) {
            if (handOver) handOver.hidden = false
            return
          }
          await loadAdminActions()
          reloadReviews()
          openReview(r.id)
        }) }, tr('สร้างรายการขอ MR')))
    : null
  if (r.owner && r.status === 'approved' && adminSess.length && !action) {
    const pick = h('select', { 'aria-label': tr('session ของ admin') }, ...adminSess.map(x => h('option', { value: x.sessionId }, x.displayName)))
    // the older way, by free text: only when no request can be made
    handOver = h('div', { class: 'handOver', hidden: askMerge ? true : null },
      h('b', null, tr('ส่งต่อให้ session admin')),
      h('p', { class: 'note' }, tr('ให้ session ของ admin ตรวจ diff แล้ว push และเปิด merge request ตามกติกาของ repo การกดผ่านอย่างเดียวไม่ได้ push')),
      adminSess.length > 1 ? pick : null,
      h('button', { type: 'button', class: 'pri', onclick: () => onceFor('handover:' + r.id, async () => {
        const target = adminSess.find(x => x.sessionId === pick.value) || adminSess[0]
        const text = tr('คำขอจากห้อง ') + r.owner + tr(' ผ่านการตรวจบนเว็บแล้ว: ') + r.title + (r.summary ? '\n' + r.summary : '') +
          tr('\nงานอยู่ในห้องนั้น (commit ในเครื่อง) ให้ตรวจ diff ทุกไฟล์ secret และ version ที่ bump แล้ว push และเปิด merge request ตามกติกาของ repo นี้ ถ้าพบปัญหาให้หยุดและรายงาน')
        if (!await confirmBox(tr('ส่งต่อให้ ') + target.displayName, tr('session นี้จะได้รับคำสั่งให้ตรวจ แล้ว push และเปิด merge request'), text, tr('ส่งคำสั่ง'))) return
        if (await act('/sessions/' + encodeURIComponent(target.sessionId) + '/message', { message: text, sendId: newSendId() }, r => tr('ส่งคำสั่งให้ ') + target.displayName + tr(' แล้ว') + clearedNote(r))) $('reviewDlg').close()
      }) }, tr('ให้ admin push และเปิด MR')))
  }
  $('reviewSide').replaceChildren(...[
    h('dl', { class: 'kv' },
      h('dt', null, tr('จาก')), h('dd', null, (r.owner ? tr('จากห้อง ') + r.owner + ' · ' : '') + (sess ? sess.displayName : (r.runtime === 'codexCli' ? 'Codex' : tr('ไม่ระบุ session')))),
      h('dt', null, tr('ส่งเมื่อ')), h('dd', null, fmtTime(r.createdAt) + ' · ' + ago(r.createdAt)),
      h('dt', null, tr('สถานะ')), h('dd', null, r.status === 'open' ? tr('รอตรวจ') : r.status === 'approved' ? tr('ตกลงแล้ว') : r.status === 'superseded' ? tr('ถูกแทนที่แล้ว') : tr('ขอแก้แล้ว')),
      r.supersededBy ? h('dt', null, tr('แทนที่ด้วย ')) : null,
      r.supersededBy ? h('dd', null, h('button', { type: 'button', class: 'ghost revLink', onclick: () => openReview(r.supersededBy) }, reviewTitleOf(r.supersededBy))) : null,
      r.cwd ? h('dt', null, tr('โฟลเดอร์')) : null, r.cwd ? h('dd', { class: 'mono' }, r.cwd) : null,
      r.sessionId ? h('dt', null, tr('session')) : null, r.sessionId ? h('dd', { class: 'mono' }, r.sessionId.slice(0, 8)) : null,
      r.code ? h('dt', null, 'commit') : null, r.code ? h('dd', { class: 'mono' }, (r.code.branch ? r.code.branch + ' · ' : '') + shownCommit) : null,
      r.sentAt ? h('dt', null, tr('ส่งให้ agent')) : null,
      r.sentAt ? h('dd', null, fmtTime(r.sentAt) + ' · ' + (r.sentVia === 'queued' ? tr('รอส่งเมื่อ agent ว่าง') : tr('ส่ง agent แล้ว') + (r.delivery === 'acked' ? tr(' · ได้รับแล้ว') : r.delivery === 'held' ? tr(' · อยู่ในคิวของ agent แล้ว') : r.delivery === 'unknown' ? tr(' · ยังไม่ยืนยันว่าถึง agent') : ''))) : null),
    r.summary ? h('p', null, r.summary) : null,
    action ? adminActionCard(action) : null,
    reviewRounds(r),
    status,
    isUser() && open ? h('p', { class: 'note' }, tr('ตรวจงานของห้องตัวเองได้เลย กดผ่านแล้วระบบส่งคำขอ MR ให้ admin อนุมัติ merge เอง')) : null,
    note,
    picRow,
    itemsBox,
    legacyBox,
    sendState,
    askMerge,
    handOver,
    canSend ? null : h('p', { class: 'note' }, cantSendWhy),
    takers.length ? h('label', { class: 'revTaker' }, tr('หรือส่งให้ session ที่รันอยู่แทน'),
      h('select', { onchange: e => { sendTo = e.currentTarget.value; legacyBox.querySelectorAll('button.pri, button.warn').forEach(b => { b.disabled = !maySend() }); paint() } },
        h('option', { value: '' }, tr('เลือก session')),
        ...takers.map(x => h('option', { value: x.sessionId }, x.displayName + (x.role === 'admin' ? ' · admin' : ''))))) : null,
    unconfirmed ? h('div', { class: 'revBtns' }, h('button', { type: 'button', class: 'warn', onclick: e => { const btn = e.currentTarget; onceFor('review:' + r.id, async () => {
      btn.disabled = true
      try {
        const res = await sendAgain(tr('ผลตรวจนี้พิมพ์ให้ agent ไปแล้วแต่ยังไม่ยืนยันว่าถึง ถ้าเปิดดูแล้วไม่ถึงให้กด "ส่งซ้ำ"'))
        if (res) sentAgain(res)
      } catch (err) {
        showSend(failText(err), 'bad')
        toast(failText(err), true)
      } finally { btn.disabled = false }
    }) } }, tr('ส่งซ้ำ'))) : null,
    canSend && !(sess && sess.live) ? h('p', { class: 'note' }, tr('session นี้ไม่ได้รันอยู่ — กดส่งแล้ว aiagent จะเปิด session ต่อ (claude --resume) ในโฟลเดอร์ของมันแล้วพิมพ์ข้อความให้')) : null,
    out].filter(Boolean))
  paint()
  try {
    const t = await api('/reviews/' + encodeURIComponent(id) + '/view', { method: 'POST' })
    $('reviewFrame').src = t.url
  } catch (e) { toast(tr('เปิดหน้าตรวจไม่ได้: ') + e.message, true) }
  $('reviewDlg').showModal()
}

// The review dialog's two views: the page the agent wrote, and the change it
// describes (the commit `aiagent review --repo` recorded), read from the
// room's checkout. The preview button opens what the room is running now.
function reviewRoom (r) {
  if (!st.me || !st.me.preview) return ''
  return r.owner || (isUser() ? st.me.osUser : st.as) || ''
}
function reviewTabs (r) {
  const page = $('rvTabPage'); const code = $('rvTabCode'); const box = $('reviewCode')
  let loaded = false
  const show = which => {
    page.setAttribute('aria-selected', String(which === 'page'))
    code.setAttribute('aria-selected', String(which === 'code'))
    $('reviewFrame').hidden = which !== 'page'
    box.hidden = which !== 'code'
    if (which === 'code' && !loaded) { loaded = true; loadReviewCode(r, box) }
  }
  page.onclick = () => show('page')
  code.onclick = () => show('code')
  const room = reviewRoom(r)
  $('rvPreview').hidden = !room
  $('rvPreview').onclick = () => openPreview(room)
  box.replaceChildren()
  show('page')
}
async function loadReviewCode (r, box) {
  box.replaceChildren(h('p', { class: 'tmeta' }, tr('กำลังอ่านโค้ด…')))
  let d
  try { d = await api('/reviews/' + encodeURIComponent(r.id) + '/code') } catch (e) {
    box.replaceChildren(h('div', { class: 'twarn' }, tr('อ่านโค้ดไม่ได้: ') + e.message)); return
  }
  const c = d.code
  const head = c ? h('div', { class: 'rvCodeHead' },
    h('div', null, h('small', null, tr('repo')), ' ', h('code', null, c.repo)),
    c.branch ? h('div', null, h('small', null, tr('branch')), ' ', h('code', null, c.branch)) : null,
    h('div', null, h('small', null, tr('เทียบ')), ' ', h('code', null, (c.baseRef || '') + ' ' + c.base.slice(0, 8)), ' → ', h('code', null, c.commit.slice(0, 8))),
    d.branchHead ? h('div', { class: 'twarn' }, tr('branch นี้มี commit ใหม่กว่าหน้าที่ส่งตรวจ (') + d.branchHead.slice(0, 8) + tr(') — ที่เห็นคือโค้ด ณ ตอนส่งตรวจ')) : null) : null
  if (!c) {
    box.replaceChildren(h('div', { class: 'rvCard unknown wide' }, h('b', null, tr('ไม่มีโค้ดให้ดู')), h('div', { class: 'tmeta' }, tr('ให้ agent ส่งหน้าตรวจใหม่ด้วย aiagent review --repo <โฟลเดอร์ repo> แล้วแท็บนี้จะแสดง diff ของ commit นั้น'))))
    return
  }
  const v = { files: d.files, diff: d.diff, diffTruncated: d.diffTruncated, diffError: d.error || '' }
  box.replaceChildren(...[head, reviewFiles(v, box), reviewDiff(v)].filter(Boolean))
}

// ----- accounts: switch the Claude / Codex sign-in on this box -----
const accountName = { claude: 'Claude Code', codex: 'Codex', agy: 'Google Antigravity' }
$('accTop').addEventListener('click', () => {
  const dlg = $('accountsDlg')
  dlg.scrollTo({ top: 0, behavior: 'smooth' })
  for (const el of dlg.querySelectorAll('.spBody')) if (el.scrollTop) el.scrollTo({ top: 0, behavior: 'smooth' })
})
$('accClose').addEventListener('click', () => $('accountsDlg').close())
$('accLogout').addEventListener('click', async () => {
  if (!await confirmBox(tr('ออกจากระบบ'), tr('หน้านี้จะลืม token และกลับไปหน้าเข้าสู่ระบบ token ยังใช้ได้ตามเดิม'), '', tr('ออกจากระบบ'))) return
  signOut()
})
// Sign this tab out: forget the token here (both storages) and show the login.
// The token itself stays valid; revoking it is done on the tokens page.
function signOut () {
  // the pairing code of an open dialog ends on the server while the token is still ours to ask with (after the
  // token is cleared the cancel would answer 401 and the code, with its relay link, would live out its 10 minutes)
  cancelPairCode()
  stopEvents() // every stream, the relay one included (CANCEL, lock, timers), before the relay client is reset
  resetRelayTest() // the Relay (test) client, its connection and its in-memory state belong to the signed-in user
  st.token = ''
  st.me = null
  st.meFor = '' // signing in again with the same token must load /me again (it was left set, so st.me stayed null)
  st.snap = null
  st.tasks = undefined; st.pm = undefined; st.policy = undefined; st.actions = undefined; st.night = undefined; st.nqDraft = undefined; st.revAt = 0; st.taskDetailFor = ''
  safeSet(tokenKey, '')
  safeSet(roleKey, '')
  showMenu('')
  for (const d of document.querySelectorAll('dialog[open]')) d.close()
  showLogin()
}
$('accJump').addEventListener('click', e => {
  const id = e.target && e.target.dataset && e.target.dataset.jump
  if (id && $(id)) $(id).scrollIntoView({ behavior: 'smooth', block: 'start' })
})
async function openAccounts () {
  const user = isUser()
  const adminBodies = ['updateBody', 'cliBody', 'tokenBody', 'envBody', 'roomBody']
  for (const id of adminBodies) $(id).hidden = user
  // a room user keeps its own room's tokens for outside services (v1.29.1)
  const roomVault = user && !!(st.me && st.me.osUser)
  $('vaultBody').hidden = user && !roomVault
  if (user) $('vaultBody').replaceChildren()
  for (const b of $('accJump').querySelectorAll('[data-jump]')) {
    b.hidden = user && b.dataset.jump !== 'accountsBody' && b.dataset.jump !== 'rulesBody' && !(roomVault && b.dataset.jump === 'vaultBody')
  }
  $('accountsDlg').showModal()
  st.accAdd = ''
  if (user) {
    st.accSig = ''
    drawMyRules()
    await drawUserAccounts()
    if (roomVault) await drawVault()
    return
  }
  drawUpdate()
  drawRuleRequests()
  await drawAccounts()
  await drawCLIs()
  await drawTokens()
  await drawVault()
  await drawEnvironments()
  await drawRooms()
}

async function drawUserAccounts () {
  clearTimeout(st.accTimer)
  if (!$('accountsDlg').open) return
  const me = st.me || {}
  const profile = h('div', { class: 'accCard' },
    h('div', { class: 'accTop' },
      h('b', null, (me.name || tr('บัญชีผู้ใช้'))),
      h('span', { class: 'pill normal' }, h('i'), me.duty ? dutyLabel(me.duty) : tr('ผู้ใช้'))),
    me.osUser ? h('p', { class: 'note' }, tr('ห้องทำงาน: ') + me.osUser) : null,
    h('div', { class: 'accRow' },
      h('button', { type: 'button', class: 'warn', onclick: () => $('accLogout').click() }, tr('ออกจากระบบ'))))
  let d, accs
  try { d = await api('/accounts'); accs = d.accounts } catch (e) {
    $('accountsBody').replaceChildren(profile, h('p', { class: 'note' }, tr('อ่านสถานะบัญชีไม่ได้: ') + e.message))
    return
  }
  noteClaudeSwitch(accs)
  const sig = ownSig(d) + (st.accAdd || '') + '¦' + accs.map(accSig).join('¦')
  if (sig !== st.accSig) {
    st.accSig = sig
    $('accountsBody').replaceChildren(...[profile, ownAccountsCard(d), ...accountList(accs)].filter(Boolean))
  }
  for (const a of accs) setAccOut(a)
  const running = accs.some(a => a.login && a.login.running)
  if (running || st.accRunning) st.accTimer = setTimeout(drawUserAccounts, running ? 2500 : 1500)
  st.accRunning = running
}

// ----- vault: access tokens for GitLab, GitHub and others. A value is shown to
// the server once and never read back; the list shows names and purposes only.
// What was typed survives a refused save: only a saved form is cleared.
// Whose vault: a room user's is its own room's; an admin viewing a room
// (st.as) manages that room's; otherwise root's (v1.29.1).
async function drawVault (editing) {
  if (!$('accountsDlg').open) return
  const room = isUser() ? ((st.me && st.me.osUser) || '') : (st.as || '')
  let list
  try { list = (await api('/vault')).entries } catch (e) { $('vaultBody').replaceChildren(h('p', { class: 'note' }, tr('อ่านรายการ token ไม่ได้: ') + e.message)); return }
  const name = h('input', { type: 'text', id: 'vaultName', maxlength: '60', placeholder: tr('ชื่อ เช่น gitlab-my-app-ui'), autocomplete: 'off' })
  const prov = h('select', { id: 'vaultProv', 'aria-label': tr('ประเภท') }, h('option', { value: 'gitlab' }, 'GitLab'), h('option', { value: 'github' }, 'GitHub'), h('option', { value: 'other' }, tr('อื่นๆ')))
  const purpose = h('input', { type: 'text', id: 'vaultPurpose', maxlength: '300', placeholder: tr('ใช้กับอะไร เช่น push my-app-ui และเปิด MR'), autocomplete: 'off' })
  const value = h('input', { type: 'password', id: 'vaultValue', maxlength: '400', placeholder: editing ? tr('ค่า token ใหม่ (เว้นว่าง = ใช้ค่าเดิม)') : tr('ค่า token (แสดงครั้งเดียว ไม่มีการอ่านกลับ)'), autocomplete: 'new-password', spellcheck: 'false' })
  const err = h('p', { class: 'vaultErr', role: 'alert' })
  if (editing) { name.value = editing.name; prov.value = editing.provider; purpose.value = editing.purpose }
  const save = async () => {
    err.textContent = ''
    try {
      await api(editing ? '/vault/' + editing.id + '/edit' : '/vault', { method: 'POST', body: { name: name.value.trim(), provider: prov.value, purpose: purpose.value.trim(), value: value.value.trim() } })
    } catch (e) { err.textContent = tr('ไม่สำเร็จ: ') + e.message; return }
    toast(tr('บันทึก token แล้ว'))
    drawVault()
  }
  const remove = async e => {
    if (!await confirmBox(tr('ลบ token'), tr('ระบบที่ใช้ token นี้จะใช้ไม่ได้จนกว่าจะใส่ใหม่'), e.name, tr('ลบ'))) return
    try { await api('/vault/' + e.id + '/remove', { method: 'POST', body: {} }) } catch (x) { toast(tr('ไม่สำเร็จ: ') + x.message, true) }
    drawVault()
  }
  $('vaultBody').replaceChildren(h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('Token ของบริการภายนอก')), room ? h('span', { class: 'pill normal' }, h('i'), tr('ห้อง ') + room) : null),
    list.length ? h('ul', null, ...list.map(e => h('li', null, h('b', null, e.name), ' · ' + e.provider + ' · ' + e.purpose,
      e.lastUsed ? h('span', { class: 'note' }, ' · ' + tr('ใช้ล่าสุด ') + ago(e.lastUsed)) : null, ' ',
      h('button', { type: 'button', class: 'ghost', onclick: () => drawVault(e) }, tr('แก้ไข')), ' ',
      h('button', { type: 'button', class: 'warn', onclick: () => remove(e) }, tr('ลบ'))))) : h('p', { class: 'note' }, tr('ยังไม่มี token')),
    h('b', null, editing ? tr('แก้ไข ') + editing.name : tr('เพิ่ม token')),
    h('div', { class: 'accRow' }, name, prov),
    h('div', { class: 'accRow' }, purpose),
    h('div', { class: 'accRow' }, value, h('button', { type: 'button', class: 'pri', onclick: save }, tr('บันทึก')), editing ? h('button', { type: 'button', class: 'ghost', onclick: () => drawVault() }, tr('ยกเลิก')) : null),
    err,
    h('p', { class: 'note' }, tr('ชื่อ: ตัวอักษร ตัวเลข เว้นวรรค . _ / - ไม่เกิน 60 ตัว · ใช้กับอะไร: 3-300 ตัว · ค่า token: 16-400 ตัว ไม่มีเว้นวรรค')),
    room
      ? h('p', { class: 'note' }, tr('เก็บในห้องนี้เท่านั้น ห้องอื่นและ root ไม่เห็น · git ในห้องใช้ได้ด้วย ') + "git -c credential.helper='!aiagent git-credential --name " + tr('ชื่อ') + "' push")
      : h('p', { class: 'note' }, tr('ห้องของ user ไม่เห็นค่า token นี้ ใช้ได้เฉพาะระบบของ admin เช่น การส่ง MR และ CI'))))
}

// ----- environments: which environment is dev, uat or prod, and the variables
// a program there needs. A value is sent once and never read back; the list
// says only whether it is set. dev and uat go to the builders' rooms as files,
// prod never leaves the admin (docs/ENVIRONMENTS.md).
// st.edit: the environment being edited; st.open: the one whose variables
// show; st.editVar: the variable being changed.
const envTierLabel = { dev: 'dev', uat: 'uat', prod: 'prod' }
async function drawEnvironments (st) {
  if (!$('accountsDlg').open) return
  st = st || {}
  const box = $('envBody')
  let list
  try { list = (await api('/environments')).environments } catch (e) { box.replaceChildren(h('p', { class: 'note' }, tr('อ่านรายการ environment ไม่ได้: ') + e.message)); return }
  const badge = t => h('span', { class: 'envTier tier-' + t }, envTierLabel[t] || t)
  const reach = t => t === 'prod' ? tr('ไม่ส่งให้ห้องใดเลย งาน prod ผ่าน admin') : tr('ส่งให้ห้อง frontend, backend, fullstack และ admin')
  const name = h('input', { type: 'text', id: 'envName', maxlength: '40', placeholder: tr('ชื่อ เช่น my-app-dev'), autocomplete: 'off', spellcheck: 'false' })
  const tier = h('select', { id: 'envTier', 'aria-label': tr('tier') }, h('option', { value: 'dev' }, 'dev'), h('option', { value: 'uat' }, 'uat'), h('option', { value: 'prod' }, 'prod'))
  const note = h('input', { type: 'text', id: 'envNote', maxlength: '300', placeholder: tr('หมายเหตุ เช่น cluster ไหน ใครดูแล'), autocomplete: 'off' })
  const err = h('p', { class: 'vaultErr', role: 'alert' })
  if (st.edit) { name.value = st.edit.name; tier.value = st.edit.tier; note.value = st.edit.note || '' }
  const save = async () => {
    err.textContent = ''
    try {
      await api(st.edit ? '/environments/' + st.edit.id + '/edit' : '/environments', { method: 'POST', body: { name: name.value.trim(), tier: tier.value, note: note.value.trim() } })
    } catch (e) { err.textContent = tr('ไม่สำเร็จ: ') + e.message; return }
    toast(tr('บันทึก environment แล้ว'))
    drawEnvironments({ open: st.open })
  }
  const remove = async en => {
    if (!await confirmBox(tr('ลบ environment'), tr('ตัวแปรและค่าทั้งหมดของ environment นี้จะหายไป และไฟล์ในห้องจะถูกลบในรอบถัดไป'), en.name, tr('ลบ'))) return
    try { await api('/environments/' + en.id + '/remove', { method: 'POST', body: {} }) } catch (x) { toast(tr('ไม่สำเร็จ: ') + x.message, true) }
    drawEnvironments()
  }
  const varsOf = en => {
    const key = h('input', { type: 'text', id: 'envVarKey', maxlength: '64', placeholder: tr('ชื่อตัวแปร เช่น DATABASE_URL'), autocomplete: 'off', spellcheck: 'false' })
    const desc = h('input', { type: 'text', id: 'envVarDesc', maxlength: '200', placeholder: tr('ใช้ทำอะไร'), autocomplete: 'off' })
    const value = h('input', { type: 'password', id: 'envVarValue', maxlength: '4096', placeholder: st.editVar ? tr('ค่าใหม่ (เว้นว่าง = ใช้ค่าเดิม)') : tr('ค่า (ส่งครั้งเดียว ไม่มีการอ่านกลับ)'), autocomplete: 'new-password', spellcheck: 'false' })
    const verr = h('p', { class: 'vaultErr', role: 'alert' })
    if (st.editVar) { key.value = st.editVar.key; key.disabled = true; desc.value = st.editVar.description || '' }
    const saveVar = async () => {
      verr.textContent = ''
      try {
        await api('/environments/' + en.id + '/vars', { method: 'POST', body: { key: key.value.trim(), description: desc.value.trim(), value: value.value } })
      } catch (e) { verr.textContent = tr('ไม่สำเร็จ: ') + e.message; return }
      value.value = ''
      toast(tr('บันทึกตัวแปรแล้ว'))
      drawEnvironments({ open: en.id })
    }
    const removeVar = async v => {
      if (!await confirmBox(tr('ลบตัวแปร'), tr('ค่าของตัวแปรนี้จะหายไป และหายจากไฟล์ในห้องในรอบถัดไป'), v.key, tr('ลบ'))) return
      try { await api('/environments/' + en.id + '/vars/' + encodeURIComponent(v.key) + '/remove', { method: 'POST', body: {} }) } catch (x) { toast(tr('ไม่สำเร็จ: ') + x.message, true) }
      drawEnvironments({ open: en.id })
    }
    return h('div', { class: 'envVars' },
      en.vars.length ? h('ul', null, ...en.vars.map(v => h('li', null, h('code', null, v.key),
        v.description ? ' · ' + v.description : '', ' ',
        h('span', { class: 'envSet ' + (v.set ? 'on' : 'off') }, v.set ? tr('ตั้งค่าแล้ว') : tr('ยังไม่ตั้งค่า')), ' ',
        h('button', { type: 'button', class: 'ghost', onclick: () => drawEnvironments({ open: en.id, editVar: v }) }, tr('เปลี่ยนค่า')), ' ',
        h('button', { type: 'button', class: 'warn', onclick: () => removeVar(v) }, tr('ลบ'))))) : h('p', { class: 'note' }, tr('ยังไม่มีตัวแปร')),
      h('div', { class: 'accRow' }, key, desc),
      h('div', { class: 'accRow' }, value, h('button', { type: 'button', class: 'pri', onclick: saveVar }, st.editVar ? tr('บันทึก') : tr('เพิ่มตัวแปร')), st.editVar ? h('button', { type: 'button', class: 'ghost', onclick: () => drawEnvironments({ open: en.id }) }, tr('ยกเลิก')) : null),
      verr,
      h('p', { class: 'note' }, tr('ชื่อตัวแปร: A-Z 0-9 _ ขึ้นต้นด้วยตัวอักษร · ค่า: บรรทัดเดียว ไม่เกิน 4096 ไบต์ · หน้าเว็บไม่แสดงค่าที่บันทึกแล้ว')))
  }
  box.replaceChildren(h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('Environment'))),
    list.length ? h('ul', { class: 'envList' }, ...list.map(en => h('li', null,
      h('b', null, en.name), ' ', badge(en.tier), en.note ? ' · ' + en.note : '',
      h('span', { class: 'note' }, ' · ' + en.vars.length + tr(' ตัวแปร') + ' · ' + reach(en.tier)), ' ',
      h('button', { type: 'button', class: 'ghost', onclick: () => drawEnvironments({ open: st.open === en.id ? '' : en.id }) }, st.open === en.id ? tr('ซ่อนตัวแปร') : tr('ตัวแปร')), ' ',
      h('button', { type: 'button', class: 'ghost', onclick: () => drawEnvironments({ edit: en, open: st.open }) }, tr('แก้ไข')), ' ',
      h('button', { type: 'button', class: 'warn', onclick: () => remove(en) }, tr('ลบ')),
      st.open === en.id ? varsOf(en) : null))) : h('p', { class: 'note' }, tr('ยังไม่มี environment')),
    h('b', null, st.edit ? tr('แก้ไข ') + st.edit.name : tr('เพิ่ม environment')),
    h('div', { class: 'accRow' }, name, tier),
    h('div', { class: 'accRow' }, note, h('button', { type: 'button', class: 'pri', onclick: save }, tr('บันทึก')), st.edit ? h('button', { type: 'button', class: 'ghost', onclick: () => drawEnvironments({ open: st.open }) }, tr('ยกเลิก')) : null),
    err,
    h('p', { class: 'note' }, tr('ชื่อ: a-z 0-9 และขีดกลาง ไม่เกิน 40 ตัว · dev และ uat: ห้อง frontend, backend, fullstack และ admin ได้รับเป็นไฟล์ ~/.config/aiagent/env/<ชื่อ>.env · ห้อง tester ไม่ได้รับ')),
    h('p', { class: 'note' }, tr('prod: บันทึกไว้ให้ admin รู้ว่าอันไหนคือ prod ค่าของ prod ไม่ถูกส่งให้ห้องใดเลย'))))
}

// ----- user tokens: the server refuses these calls without an admin token -----
async function drawRooms () {
  const box = $('roomBody')
  let r
  try { r = await api('/rooms') } catch (e) { box.replaceChildren(); return }
  const biz = (r.policy && r.policy.business) || {}
  const bizOn = h('input', { type: 'checkbox', id: 'bizOn' })
  bizOn.checked = !!biz.enabled
  const bizClaude = h('input', { type: 'checkbox', id: 'bizClaude' })
  bizClaude.checked = !!biz.claude
  const bizCodex = h('input', { type: 'checkbox', id: 'bizCodex' })
  bizCodex.checked = !!biz.codex
  const bizAgy = h('input', { type: 'checkbox', id: 'bizAgy' })
  bizAgy.checked = !!biz.agy
  const bizSubs = h('div', { class: 'bizSubs' },
    h('label', { class: 'remember' }, bizClaude, ' Claude Code'),
    h('label', { class: 'remember' }, bizCodex, ' Codex'),
    h('label', { class: 'remember' }, bizAgy, ' Gemini / Antigravity'))
  const syncBiz = () => {
    const off = !bizOn.checked
    bizClaude.disabled = bizCodex.disabled = bizAgy.disabled = off
    bizSubs.classList.toggle('off', off)
  }
  bizOn.addEventListener('change', syncBiz)
  syncBiz()
  const save = async () => {
    const business = { enabled: bizOn.checked, claude: bizClaude.checked, codex: bizCodex.checked, agy: bizAgy.checked }
    try {
      await api('/rooms', { method: 'POST', body: { business } })
      toast(tr('บันทึกการตั้งค่าห้องแล้ว'))
    } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    drawRooms()
  }
  box.replaceChildren(
    h('div', { class: 'accCard' },
      h('div', { class: 'accTop' }, h('b', null, tr('Model ของห้อง user'))),
      h('p', null, tr('ตอนนี้: ') + modelName(r.model || 'claude-haiku-5-5') + ' · ' + tr('ใช้รายสัปดาห์: ') + (r.weekly === undefined ? tr('ไม่ทราบ') : Math.round(r.weekly) + '%')),
      h('p', { class: 'note' }, tr('ตั้งค่า model เริ่มต้นของห้องได้ที่แผงตั้งค่าของ admin · ผู้ใช้ที่ได้เปิด Business Mode เปลี่ยน model ของตัวเองได้'))),
    h('div', { class: 'accCard' },
      h('div', { class: 'accTop' }, h('b', null, tr('Business Mode (แยกบัญชี AI ของผู้ใช้)'))),
      h('label', { class: 'remember' }, bizOn, ' ', tr('เปิด Business Mode ให้ผู้ใช้แยก login บัญชี AI ของตัวเองได้')),
      bizSubs,
      h('p', { class: 'note' }, tr('เลือกเปิด/ปิดแยกตาม AI ได้ ถ้าปิด (ทั้งหมดหรือบางตัว) ห้องผู้ใช้จะกลับไปใช้บัญชี AI ที่ admin login ไว้')),
      h('div', { class: 'accRow' }, h('button', { type: 'button', class: 'pri', onclick: save }, tr('บันทึก')))))
}
// ----- the phone app: a token just made is handed over as a pairing code -----
// Never the token itself in a QR: the code holds a one-time ticket (pair.go,
// POST /tokens/:id/pair), ten minutes, and the phone that scans it gets a
// device token of its own in that user's scope. The QR is drawn by this
// service, never by an outside one.
async function freshPairCard (fresh) {
  const p = await api('/tokens/' + encodeURIComponent(fresh.id) + '/pair', { method: 'POST', body: { token: fresh.token, origin: location.origin } })
  // never count past ten minutes, even if this computer's clock runs behind
  const ends = Math.min(Date.parse(p.expiresAt), Date.now() + 10 * 60 * 1000)
  const img = h('img', { src: p.qr, alt: tr('QR รหัสจับคู่แอป'), class: 'connectQR' })
  const left = h('p', { class: 'pairLeft' })
  const save = h('a', { class: 'pairSave', download: 'aiagent-pair.png', href: p.qr }, tr('บันทึกภาพ'))
  let timer = 0
  const tick = () => {
    const sec = Math.max(0, Math.round((ends - Date.now()) / 1000))
    if (!left.isConnected && timer) { clearInterval(timer); return }
    if (sec > 0) {
      left.textContent = tr('ใช้ได้อีก ') + Math.floor(sec / 60) + ':' + String(sec % 60).padStart(2, '0')
      return
    }
    clearInterval(timer)
    img.classList.add('expired')
    save.remove()
    left.textContent = tr('รหัสนี้หมดอายุแล้ว กดออก token ใหม่')
  }
  tick()
  timer = setInterval(tick, 1000)
  return h('div', { class: 'connectCard' }, img,
    h('div', null,
      h('p', null, tr('ให้ผู้ใช้สแกน QR ด้วยแอป AI Agent World หรือบันทึกภาพแล้วส่งให้ทางช่องทางส่วนตัว')),
      left,
      h('div', { class: 'accRow pairRow' }, save),
      h('p', { class: 'note' }, tr('รหัสนี้ใช้ได้ครั้งเดียว ภายใน 10 นาที แอปจะได้ token ของตัวเอง สิทธิ์เท่ากับผู้ใช้นี้'))))
}
// The header's phone dialog shows a one-time pairing code (pair.go), never the
// token: the QR holds a ticket the app trades once for the token, within ten
// minutes, so a photo of it opens nothing afterwards.
function openConnect () {
  // the reach card makes the dialog tall: side by side on a wide screen
  $('connectDlg').classList.toggle('wide', phoneCannotReach())
  $('connectDlg').showModal()
  $('connectReach').replaceChildren(...(phoneCannotReach() ? [reachCard()] : []))
  drawPair()
}
// The pairing QR carries the page's own origin. Opened as 127.0.0.1, localhost
// or plain http, that is an address the phone cannot open (the app takes
// https only), so the dialog first says how to get one. On an https address
// that is not loopback nothing changes.
function phoneCannotReach () {
  const host = location.hostname
  return location.protocol !== 'https:' || host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === '[::1]'
}
// Instructions an agent can follow (docs/PUBLIC_URL.md). They name this
// page's address and nothing secret: never the token, never a credential.
// The link is the copy tagged with the running version, not main: the agent
// runs what it says, so a later change to the branch must not reach it.
function publicUrlDoc () {
  const v = st.snap && st.snap.version
  return v ? 'docs/PUBLIC_URL.md (https://github.com/joinanny/aiagent/blob/v' + v + '/docs/PUBLIC_URL.md)' : 'docs/PUBLIC_URL.md'
}
function reachWays () {
  const where = tr('\naiagent นี้เปิดอยู่ที่ ') + location.origin + '/aiagent/'
  return [
    { id: 'try', label: tr('ลองตอนนี้'), about: tr('Cloudflare Quick Tunnel ไม่ต้องมีบัญชี ได้ที่อยู่สุ่ม *.trycloudflare.com ที่เปลี่ยนทุกครั้งที่เริ่มใหม่'),
      text: tr('ทำตาม ') + publicUrlDoc() + tr(' หัวข้อ A เพื่อเปิด Cloudflare Quick Tunnel ชั่วคราวให้ aiagent นี้ ให้มือถือเปิดผ่าน https ได้ บอกฉันก่อนว่าจะเปิดอะไรออกอินเทอร์เน็ตและรอให้ฉันตอบตกลง เปิดเฉพาะ aiagent เท่านั้น ห้ามเปิด ssh หรือพอร์ตอื่น และห้ามแสดง token หรือ credential ใด ๆ') + where },
    { id: 'own', label: tr('ที่อยู่ของคุณเอง'), about: tr('Cloudflare Tunnel บนบัญชี Cloudflare ของคุณกับโดเมนของคุณ ที่อยู่ถาวร'),
      text: tr('ทำตาม ') + publicUrlDoc() + tr(' หัวข้อ B เพื่อให้ aiagent นี้มีที่อยู่ https สาธารณะบนบัญชี Cloudflare ของฉันเอง ถามฉันก่อนเปิดอะไรออกอินเทอร์เน็ต และหยุดรอให้ฉันล็อกอิน Cloudflare ในเบราว์เซอร์เอง ห้ามขอรหัสผ่านหรือ API token ห้ามเปิด ssh หรือพอร์ตอื่น และห้ามแสดง token หรือ credential ใด ๆ') + where },
    { id: 'cloud', label: tr('Cloud server'), about: tr('เครื่องที่มี IP สาธารณะ ใช้ reverse proxy ที่ทำ HTTPS ให้เอง เช่น Caddy'),
      text: tr('ทำตาม ') + publicUrlDoc() + tr(' หัวข้อ C เพื่อให้ aiagent บน server นี้เปิดผ่าน https ได้ ถามฉันก่อนเปิดพอร์ตหรือแก้ firewall เปิดเฉพาะพอร์ต 443 ห้ามแตะการตั้งค่า ssh ที่มีอยู่ ห้ามเปิดพอร์ต 8890 ออกนอกเครื่อง และห้ามแสดง token หรือ credential ใด ๆ') + where }
  ]
}
// Agents the person may message, by the same rule as the composer's picker
// (live, with a way to type to it). Only the admin is offered this: putting
// the machine on the internet is the admin's call, and a user's room may be
// someone else's sandbox. It sends through the ordinary message path, nothing
// the admin could not have typed into the chat.
function reachTargets () {
  if (isUser() || !st.snap) return []
  return (st.snap.sessions || []).filter(x => x.live && x.messageVia && !x.readOnly)
}
function reachCard () {
  const ways = reachWays()
  const targets = reachTargets()
  const btns = ways.map(w => h('button', { type: 'button', class: 'ghost', 'aria-pressed': 'false', onclick: () => pick(w) }, w.label))
  const about = h('p', { class: 'note' })
  const text = h('pre', { class: 'reachText' })
  const sel = h('select', { 'aria-label': tr('agent ที่จะส่งให้') }, ...targets.map(x => h('option', { value: x.sessionId }, x.displayName)))
  let cur = ways[0]
  const copy = h('button', { type: 'button', class: 'ghost', onclick: e => copyText(cur.text, e.currentTarget) }, tr('คัดลอกคำสั่ง'))
  const send = targets.length ? h('button', { type: 'button', class: 'pri', onclick: () => sendReach(cur.text, targets, sel.value) }, tr('ส่งให้ agent')) : null
  function pick (w) {
    cur = w
    btns.forEach((b, i) => b.setAttribute('aria-pressed', ways[i] === w ? 'true' : 'false'))
    about.textContent = w.about
    text.textContent = w.text
  }
  pick(cur)
  return h('div', { class: 'reachCard' },
    h('b', null, tr('ทำให้มือถือเปิดถึงได้')),
    h('p', null, tr('หน้านี้เปิดจาก ') + location.origin + tr(' ซึ่งมือถือเปิดไม่ถึง แอปต้องใช้ที่อยู่ https ที่มือถือเข้าถึงได้ เลือกวิธี แล้วให้ agent ของคุณตั้งให้ หรือคัดลอกคำสั่งไปทำเอง')),
    h('div', { class: 'reachWays', role: 'group', 'aria-label': tr('วิธีเปิดให้มือถือเข้าถึง') }, ...btns),
    about, text,
    h('div', { class: 'accRow' }, targets.length > 1 ? sel : null, send, copy),
    targets.length ? null : h('p', { class: 'note' }, isUser() ? tr('ให้คนที่ดูแลเครื่องนี้ตั้งให้ หรือคัดลอกคำสั่งไปให้เขา') : tr('ไม่มี agent ที่ส่งข้อความจากเว็บได้ตอนนี้ คัดลอกคำสั่งไปวางใน agent เอง')),
    h('p', { class: 'note' }, tr('QR ด้านล่างสร้างจากที่อยู่นี้ จึงใช้บนมือถือไม่ได้ เปิดหน้านี้ผ่านที่อยู่ https ใหม่แล้วกด 📱 แอป อีกครั้ง')))
}
// A message the admin could have typed: confirmed first, then the same
// /sessions/<id>/message call the chat uses.
async function sendReach (text, targets, id) {
  const target = targets.find(x => x.sessionId === id) || targets[0]
  await onceFor('reach:' + target.sessionId, async () => {
    if (!await confirmBox(tr('ส่งให้ ') + target.displayName, tr('agent จะได้รับคำสั่งนี้ และต้องถามคุณก่อนเปิดอะไรออกอินเทอร์เน็ต'), text, tr('ส่งคำสั่ง'))) return
    await act('/sessions/' + encodeURIComponent(target.sessionId) + '/message', { message: text, sendId: newSendId() }, r => tr('ส่งคำสั่งให้ ') + target.displayName + tr(' แล้ว') + clearedNote(r))
  })
}
// Ends the code this dialog showed, by the id its issue answered with: never
// another browser's code, even one signed in with the same token.
function cancelPairCode (id = st.pairId) {
  if (id === st.pairId) st.pairId = ''
  if (id) api('/connect/pair/cancel', { method: 'POST', body: { id } }).catch(() => {})
}
async function drawPair () {
  clearInterval(st.pairTimer)
  // "new code" replaces the one on screen: that one ends now
  cancelPairCode()
  const seq = st.pairSeq = (st.pairSeq || 0) + 1
  const box = $('connectBody')
  const again = h('button', { type: 'button', class: 'ghost', onclick: () => drawPair() }, tr('รหัสใหม่'))
  box.replaceChildren(h('p', { class: 'note' }, tr('กำลังสร้างรหัส…')))
  let p
  try {
    p = await api('/connect/pair', { method: 'POST', body: { origin: location.origin } })
  } catch (e) {
    if (seq === st.pairSeq) box.replaceChildren(h('p', { class: 'note' }, tr('สร้างรหัสไม่ได้: ') + e.message), again)
    return
  }
  // a newer request, or a closed dialog, owns the box now: this code is shown nowhere
  if (seq !== st.pairSeq || !$('connectDlg').open) { cancelPairCode(p.id); return }
  st.pairId = p.id
  // never count past ten minutes, even if this computer's clock runs behind
  const ends = Math.min(Date.parse(p.expiresAt), Date.now() + 10 * 60 * 1000)
  const img = h('img', { src: p.qr, alt: tr('QR รหัสจับคู่แอป'), class: 'connectQR' })
  const left = h('p', { class: 'pairLeft' })
  const save = h('a', { class: 'pairSave', download: 'aiagent-pair.png', href: p.qr }, tr('บันทึกภาพ'))
  const tick = () => {
    const sec = Math.max(0, Math.round((ends - Date.now()) / 1000))
    if (sec > 0) {
      left.textContent = tr('ใช้ได้อีก ') + Math.floor(sec / 60) + ':' + String(sec % 60).padStart(2, '0')
      return
    }
    clearInterval(st.pairTimer)
    img.classList.add('expired')
    save.remove()
    left.textContent = tr('รหัสนี้หมดอายุแล้ว กดรหัสใหม่')
  }
  box.replaceChildren(h('div', { class: 'connectCard' }, img,
    h('div', null,
      h('p', null, tr('สแกน QR ด้วยแอป AI Agent World หรือบันทึกภาพไว้ แล้วเปิดภาพจาก Photos หรือ Files ในแอป')),
      left,
      h('div', { class: 'accRow pairRow' }, save, again),
      h('p', { class: 'note' }, tr('รหัสนี้ใช้ได้ครั้งเดียว ภายใน 10 นาที แอปจะได้ token ของตัวเอง สิทธิ์เท่ากับหน้านี้ เพิกถอนได้จากปุ่มอุปกรณ์ที่จับคู่')))))
  tick()
  if (Date.now() < ends) st.pairTimer = setInterval(tick, 1000)
  const relayBox = relayOwnerBox(p, ends)
  if (relayBox) box.append(relayBox)
  drawDevices(box)
}
// The icon and its name for a device's platform (devices.go): what the app
// said it runs on, "web" for a browser signed in by QR.
function deviceIcon (platform) {
  if (platform === 'ios') return { icon: '🍎', label: 'iOS' }
  if (platform === 'android') return { icon: '🤖', label: 'Android' }
  if (platform === 'web') return { icon: '🌐', label: tr('เว็บ') }
  return { icon: '📱', label: tr('ไม่ทราบ') }
}
// The paired phones in this page's scope, each with its own token (the list
// carries none), and a way to end one: a lost phone costs one revoke. The
// dialog shows only a button with the count; the rows open in their own
// popup, so the pairing dialog keeps to one screen.
async function drawDevices (box) {
  const btn = h('button', { type: 'button', class: 'ghost devicesBtn' }, tr('📱 อุปกรณ์ที่จับคู่ ') + '…')
  box.append(btn)
  const body = $('devicesBody')
  let list = []
  const fill = () => {
    btn.textContent = tr('📱 อุปกรณ์ที่จับคู่ ') + '(' + list.length + ')'
    if (!list.length) {
      body.replaceChildren(h('p', { class: 'note' }, tr('ยังไม่มีอุปกรณ์ที่จับคู่')))
      return
    }
    body.replaceChildren(...list.map(d => {
      const revoke = h('button', { type: 'button', class: 'ghost' }, tr('เพิกถอน'))
      revoke.addEventListener('click', async () => {
        if (!await confirmBox(tr('เพิกถอนอุปกรณ์นี้?'), d.name + ' · ' + d.owner, '', tr('เพิกถอน'))) return
        try {
          await api('/connect/devices/' + encodeURIComponent(d.id) + '/revoke', { method: 'POST', body: {} })
        } catch (e) {
          body.append(h('p', { class: 'note' }, tr('เพิกถอนไม่ได้: ') + e.message))
          return
        }
        list = list.filter(x => x.id !== d.id)
        fill()
      })
      // a device's name and model are text its app sent: text nodes only (h)
      const p = deviceIcon(d.platform)
      return h('div', { class: 'accRow deviceRow' },
        h('span', null,
          h('span', { class: 'deviceIcon', title: p.label, 'aria-label': p.label, role: 'img' }, p.icon), ' ',
          h('b', null, d.name), d.current ? ' (' + tr('เครื่องนี้') + ')' : '',
          h('br'), h('small', null, [d.model, tr('เจ้าของ') + ': ' + d.owner].filter(Boolean).join(' · ')),
          h('br'), h('small', null, tr('จับคู่เมื่อ ') + new Date(d.createdAt).toLocaleString() + (d.pairedFrom ? tr(' · จาก ') + d.pairedFrom : ''))),
        revoke)
    }))
  }
  btn.addEventListener('click', () => { fill(); $('devicesDlg').showModal() })
  // an admin-duty account lists its own phones; it may also manage every
  // user's (never the root admin's)
  const roomAdmin = st.me && st.me.role === 'admin' && st.me.osUser
  const all = h('input', { type: 'checkbox' })
  if (roomAdmin) {
    box.append(h('label', { class: 'remember' }, all, ' ', tr('แสดงอุปกรณ์ของผู้ใช้ทุกคน')))
    all.addEventListener('change', async () => {
      try { list = (await api('/connect/devices' + (all.checked ? '?scope=all' : ''))).devices || [] } catch (e) { toast(tr('อ่านรายการอุปกรณ์ไม่ได้: ') + e.message, true); return }
      fill()
    })
  }
  try {
    list = (await api('/connect/devices')).devices || []
  } catch (e) {
    btn.textContent = tr('อ่านรายการอุปกรณ์ไม่ได้: ') + e.message
    btn.disabled = true
    return
  }
  fill()
}
$('connectDlg').addEventListener('close', () => {
  clearRelayOwner()
  clearInterval(st.pairTimer)
  // the code on screen is a key to this page's token: end it with the dialog
  cancelPairCode()
  st.pairSeq = (st.pairSeq || 0) + 1
  $('connectBody').replaceChildren()
  $('connectReach').replaceChildren()
})

// Shared mode (no --os-users): a user token works in the admin's own account
// and can type into the admin's sessions. The panel says so before anything
// else; the server refuses new user tokens (AIAGENT_SHARED_MODE).
function sharedModeBanner (shared) {
  const lines = [h('b', null, tr('โหมดใช้ร่วม: บัญชีที่เป็น user สั่งงาน session ของ admin ได้ จึงสร้างไม่ได้ เปิด --os-users เพื่อให้แต่ละคนมีห้องของตัวเอง'))]
  if (shared.n > 0) lines.push(h('p', null, tr('ตอนนี้มี token ของผู้ใช้ ') + shared.n + tr(' ใบที่ยังสั่งงาน session ของ admin ได้ ควรเพิกถอนทิ้ง')))
  if (shared.allowed) lines.push(h('p', { class: 'note' }, tr('เปิดทางเลือกไว้ด้วย AIAGENT_ALLOW_SHARED_USERS=1 จึงสร้างได้ แต่ไม่ปลอดภัย')))
  return h('div', { class: 'sharedWarn', role: 'alert' }, ...lines)
}

async function drawTokens (fresh) {
  if (!$('accountsDlg').open) return
  let list, osUsers, duties, self, shared
  try { const r = await api('/tokens'); list = r.tokens; osUsers = r.osUsers; duties = r.duties; self = r.self; shared = { on: r.sharedMode, allowed: r.sharedAllowed, n: r.sharedUserTokens } } catch (e) { $('tokenBody').replaceChildren(h('p', { class: 'note' }, tr('อ่านรายการ token ไม่ได้: ') + e.message)); return }
  // a refused create is not silent: the control is off and says why (the banner)
  const refusing = !!shared.on && !shared.allowed
  const name = h('input', { type: 'text', id: 'tokenName', maxlength: '40', placeholder: osUsers ? tr('ชื่อผู้ใช้ (a-z, 0-9, -)') : tr('ชื่อผู้ใช้'), autocomplete: 'off' })
  const duty = dutySelect('', tr('บทบาทของห้องใหม่'))
  const create = async () => {
    try { drawTokens(await api('/tokens', { method: 'POST', body: { name: name.value.trim(), duty: duties ? duty.value : '' } })) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
  }
  const setDuty = async (t, value) => {
    if (value === 'admin' && !await confirmBox(tr('ตั้ง ') + t.name + tr(' เป็น admin'), tr('session ของห้องนี้จะอยู่ในรายชื่อ admin (protected.json) ที่ guard ของเครื่องอ่าน และห้องอื่นจะอ่านบทสนทนาของห้องนี้ไม่ได้'), t.name, tr('ตั้งเป็น admin'))) { drawTokens(); return }
    try { await api('/tokens/' + t.id + '/duty', { method: 'POST', body: { duty: value } }); toast(t.name + tr(' เป็น ') + dutyLabel(value)) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    drawTokens()
  }
  const revoke = async t => {
    if (!await confirmBox(tr('เพิกถอน token'), t.osUser ? tr('ลบ OS user และหยุด agent ทุกตัวของผู้ใช้นี้ ไฟล์จะถูกเก็บสำรองไว้บนเครื่องก่อนลบ') : tr('ผู้ใช้นี้จะเข้าใช้งานไม่ได้ทันที'), t.name, tr('เพิกถอน'))) return
    try { await api('/tokens/' + t.id + '/revoke', { method: 'POST', body: {} }) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    drawTokens()
  }
  const reissue = async t => {
    if (!await confirmBox(tr('ออก token ใหม่'), tr('token เดิมของผู้ใช้นี้จะใช้ไม่ได้ทันที ห้องและงานในห้องอยู่เหมือนเดิม token ใหม่แสดงครั้งเดียว'), t.name, tr('ออก token ใหม่'))) return
    try { drawTokens(await api('/tokens/' + t.id + '/reissue', { method: 'POST', body: {} })) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
  }
  // a fresh token also shows a one-time pairing code, for the user's phone
  const freshQR = fresh ? h('div', { class: 'connectSlot' }) : null
  if (fresh) freshPairCard(fresh).then(card => freshQR.replaceChildren(card), e => freshQR.replaceChildren(h('p', { class: 'note' }, tr('สร้าง QR ไม่ได้: ') + e.message)))
  $('tokenBody').replaceChildren(h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('Token ของผู้ใช้'))),
    shared.on ? sharedModeBanner(shared) : null,
    fresh ? h('p', null, fresh.name + ': ', h('code', { class: 'devCode' }, fresh.token), ' ', h('button', { type: 'button', class: 'ghost', onclick: e => copyText(fresh.token, e.currentTarget, true) }, tr('คัดลอก'))) : null,
    fresh ? h('p', { class: 'note' }, tr('token นี้แสดงครั้งเดียว ส่งให้ผู้ใช้ทางช่องทางส่วนตัว')) : null,
    freshQR,
    self ? h('ul', { class: 'selfToken' }, h('li', null, h('b', null, tr('token ของคุณ (admin)')), ' ', h('span', { class: 'note' }, self.room), ' ', roleBadge(self.duty || 'admin'))) : null,
    list.length ? h('ul', null, ...list.map(t => h('li', null, h('b', null, t.name), duties && t.osUser && !t.removing ? [' ', dutySelect(t.duty || '', tr('บทบาทของ ') + t.name, v => setDuty(t, v))] : null, t.removing ? h('span', { class: 'note' }, ' · ' + tr('ลบไม่สำเร็จ กดเพิกถอนอีกครั้ง')) : null, ' ', t.osUser && !t.removing ? h('button', { type: 'button', class: 'ghost', onclick: () => viewAs(t.osUser) }, tr('เข้าห้อง / login')) : null, ' ', t.osUser && !t.removing && st.me.preview ? h('button', { type: 'button', class: 'ghost', onclick: () => openPreview(t.osUser) }, tr('พรีวิว')) : null, ' ', t.removing ? null : h('button', { type: 'button', class: 'ghost', title: tr('ขอบเขตและกฎของผู้ใช้นี้ (เซิร์ฟเวอร์บังคับ)'), onclick: () => openRulesEditor(t) }, tr('กฎ')), ' ', t.removing ? null : h('button', { type: 'button', class: 'ghost', title: tr('ใช้เมื่อลืม token: ดู token เดิมไม่ได้ เพราะระบบเก็บแค่ hash'), onclick: () => reissue(t) }, tr('ออก token ใหม่')), ' ', h('button', { type: 'button', class: 'warn', onclick: () => revoke(t) }, tr('เพิกถอน'))))) : h('p', { class: 'note' }, tr('ยังไม่มี token ของผู้ใช้')),
    osUsers ? h('p', { class: 'note' }, tr('สร้าง token = สร้าง OS user และห้องทำงานแยกบนเครื่องนี้ ใช้เวลาราว 10 วินาที จากนั้นเข้าห้องเพื่อ login Claude ให้ผู้ใช้')) : null,
    duties ? h('p', { class: 'note' }, tr('บทบาท: dev หน้าเว็บ = รัน dev server ให้ดูที่ dev/<ห้อง> · backend = มีพรีวิวด้วย: dev server ของตัวเองที่ dev/<ห้อง> แสดง Swagger/OpenAPI หรือหน้าเล็ก ๆ ของตัวเอง พร้อมเทสต์ · fullstack = frontend + backend + service ที่ใช้ บน dev/UAT · tester = ไม่รันแอป ทดสอบบน UAT · admin = อยู่ในรายชื่อ admin ที่ guard อ่าน · ทุกบทบาทส่ง merge request ผ่าน admin · agent ของห้องอ่านบทบาทนี้จากคู่มือห้อง')) : null,
    h('div', { class: 'accRow' }, name, duties ? duty : null, h('button', { type: 'button', class: 'pri', onclick: create, disabled: refusing }, tr('สร้าง token')))),
    h('div', { id: 'rulesEdit' }))
}

// ----- rules per user token (userrules.go): admins edit them; the server
// enforces the scope; the text goes to every CLI of the room, read-only -----
const listText = xs => (xs || []).join(', ')
const textList = v => v.split(/[\s,]+/).map(x => x.trim()).filter(Boolean)
// What is wrong with one row of the remote list ('' = nothing; a row with
// nothing in it is skipped). The same rules as the server's, so a mistake shows
// at the row; the server still checks everything again.
function remoteRowProblem (r) {
  const host = (r.host || '').trim()
  const path = (r.path || '').trim()
  const label = (r.label || '').trim()
  if (!host && !path && !label) return ''
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$/.test(host)) return tr('host ไม่ถูกต้อง: ใช้ A-Z a-z 0-9 . _ - ไม่เกิน 63 ตัว ขึ้นต้นด้วยตัวอักษรหรือตัวเลข')
  const p = path.length > 1 ? path.replace(/\/$/, '') : path
  if (!/^\/[A-Za-z0-9._/@+-]{1,200}$/.test(p)) return tr('path ไม่ถูกต้อง: ต้องขึ้นต้นด้วย / ใช้ A-Z a-z 0-9 . _ / @ + - ไม่เกิน 200 ตัว')
  if (p.slice(1).split('/').some(x => x === '' || x === '.' || x === '..')) return tr('path ห้ามมี .. หรือ . หรือ //')
  if (label && !/^[A-Za-z0-9][A-Za-z0-9 ._-]{0,39}$/.test(label)) return tr('label ใช้ได้เฉพาะ A-Z a-z 0-9 เว้นวรรค . _ - ไม่เกิน 40 ตัว')
  return ''
}
// The room's remote workspaces (v1.32.8 one, v1.32.12 up to 10): rows of ssh
// Host alias, folder on that machine and a short label. One host may have
// several folders. Saved on their own, not with the rules, as a whole list;
// the server validates, and its reason is shown here.
function remoteWorkspacesField (room, remotes) {
  const MAX = 10
  const rows = []
  const list = h('div', { class: 'remoteRows' })
  const count = h('small', { class: 'note remoteCount' })
  const err = h('p', { class: 'err remoteErr', role: 'alert' })
  const url = '/rooms/' + room + '/remote-workspaces'
  const values = () => rows.map(r => ({ host: r.host.value, path: r.path.value, label: r.label.value }))
  const refresh = () => {
    const seen = new Set()
    rows.forEach(r => {
      const v = { host: r.host.value, path: r.path.value, label: r.label.value }
      let msg = remoteRowProblem(v)
      const key = v.host.trim() + ':' + v.path.trim().replace(/(.)\/$/, '$1')
      if (!msg && (v.host.trim() || v.path.trim())) {
        if (seen.has(key)) msg = tr('ซ้ำกับแถวก่อนหน้า (host และ path เดียวกัน)')
        seen.add(key)
      }
      r.err.textContent = msg
    })
    count.textContent = tr('remote ที่ตั้งไว้: ') + rows.length + ' / ' + MAX
    addBtn.disabled = rows.length >= MAX
    addBtn.title = rows.length >= MAX ? tr('ครบ 10 รายการแล้ว') : ''
  }
  const addRow = e => {
    const input = (cls, val, max, ph, label) => h('input', { type: 'text', class: cls, maxlength: max, value: val || '', placeholder: ph, autocomplete: 'off', spellcheck: 'false', 'aria-label': label, oninput: refresh })
    const row = {
      host: input('remoteHost', e.host, '63', 'demo-host', tr('host (ชื่อ Host ใน ssh config)')),
      path: input('remotePath', e.path, '200', '/home/demo_app', tr('path บนเครื่องนั้น')),
      label: input('remoteLabel', e.label, '40', tr('label (ไม่บังคับ)'), tr('label (ไม่บังคับ)')),
      err: h('p', { class: 'err remoteRowErr', role: 'alert' }),
      el: null
    }
    row.el = h('div', { class: 'remoteRow' },
      h('div', { class: 'remoteRowIn' }, row.host, h('b', { class: 'remoteDot' }, '·'), row.path, row.label,
        h('button', { type: 'button', class: 'ghost remoteRm', 'aria-label': tr('ลบ remote นี้'), title: tr('ลบ remote นี้'), onclick: () => { rows.splice(rows.indexOf(row), 1); row.el.remove(); refresh() } }, '✕')),
      row.err)
    rows.push(row)
    list.append(row.el)
    refresh()
  }
  const addBtn = h('button', { type: 'button', class: 'ghost remoteAdd', onclick: () => { err.textContent = ''; if (rows.length < MAX) addRow({}) } }, tr('+ เพิ่ม remote'))
  const draw = l => {
    rows.splice(0).forEach(r => r.el.remove())
    remoteListOf(l).forEach(addRow)
    refresh()
  }
  const save = async () => {
    err.textContent = ''
    refresh()
    if (rows.some(r => r.err.textContent)) { err.textContent = tr('แก้แถวที่มีข้อความสีแดงก่อนบันทึก'); return }
    const entries = values().map(v => ({ host: v.host.trim(), path: v.path.trim(), label: v.label.trim() })).filter(v => v.host || v.path || v.label)
      .map(v => v.label ? v : { host: v.host, path: v.path })
    try {
      const d = await api(url, { method: 'PUT', body: { entries } })
      draw(d.remoteWorkspaces)
      toast(tr(entries.length ? 'บันทึก remote workspace ของ ' : 'ลบ remote workspace ของ ') + room + tr(' แล้ว'))
    } catch (e) { err.textContent = e.message }
  }
  draw(remotes)
  return h('div', { class: 'dlgField remoteWs' },
    h('span', null, tr('Remote workspaces (host · path · label)')),
    list,
    h('div', { class: 'remoteWsRow' }, addBtn, h('button', { type: 'button', class: 'ghost remoteSave', onclick: save }, tr('บันทึก remotes')), count),
    h('small', { class: 'note' }, tr('รายการว่าง = ไม่มี · agent ของห้องต่อ ssh ไปทำงานเอง ด้วย key ของผู้ใช้ เซิร์ฟเวอร์ไม่ได้ต่อ ssh เอง')),
    err)
}
async function openRulesEditor (t, request) {
  const box = $('rulesEdit')
  if (!box) return
  let r, room, remote
  try {
    const d = await api('/tokens/' + t.id + '/rules')
    r = d.rules
    room = d.room
    if (room) { const rd = await api('/rooms/' + room + '/remote-workspaces'); remote = remoteListOf(rd.remoteWorkspaces || rd.remoteWorkspace) }
  } catch (e) { toast(tr('อ่านกฎไม่ได้: ') + e.message, true); return }
  box.replaceChildren(rulesEditor(t, r, request, room, remote))
  box.scrollIntoView({ block: 'nearest' })
}
// request: approving it applies these rules in the same step
function rulesEditor (t, r, request, room, remote) {
  const allow = h('input', { type: 'checkbox', checked: !!r.allowNewSessions })
  const ws = h('input', { type: 'text', value: listText(r.workspaces), placeholder: tr('ว่าง = ทุก workspace ของห้อง'), 'aria-label': 'workspaces' })
  const provs = ['claude', 'codex', 'agy'].map(p => ({ p, box: h('input', { type: 'checkbox', checked: (r.providers || []).includes(p) }) }))
  const models = h('input', { type: 'text', value: listText(r.models), placeholder: tr('ว่าง = ทุก model'), 'aria-label': 'models' })
  const max = h('input', { type: 'number', min: '0', max: '32', value: String(r.maxSessions || 0), 'aria-label': tr('session พร้อมกันสูงสุด') })
  const text = h('textarea', { rows: '8', maxlength: '8000', placeholder: tr('บทบาท: ทำอะไร ห้ามอะไร ไปที่ไหนได้ (agent ทุกตัวของห้องอ่าน แก้ไม่ได้)') })
  text.value = r.text || ''
  // topics: named sections of the rules (code-style, api, testing); same size cap in total
  const topicRows = []
  const topicBox = h('div', { class: 'ruleTopics' })
  const addTopic = (t) => {
    const name = h('input', { type: 'text', maxlength: '40', pattern: '[a-z0-9-]{1,40}', value: t.name || '', placeholder: tr('ชื่อหัวข้อ (a-z 0-9 -)'), 'aria-label': tr('ชื่อหัวข้อ (a-z 0-9 -)') })
    const txt = h('textarea', { rows: '4', maxlength: '8000', 'aria-label': tr('ข้อความของหัวข้อ') })
    txt.value = t.text || ''
    const row = { name, txt, el: null }
    row.el = h('div', { class: 'ruleTopic' }, name, txt,
      h('button', { type: 'button', class: 'ghost', onclick: () => { topicRows.splice(topicRows.indexOf(row), 1); row.el.remove(); addBtn.disabled = false } }, tr('ลบหัวข้อ')))
    topicRows.push(row)
    topicBox.append(row.el)
    addBtn.disabled = topicRows.length >= 10
  }
  const addBtn = h('button', { type: 'button', class: 'ghost', onclick: () => addTopic({}) }, tr('+ เพิ่มหัวข้อ'))
  ;(r.topics || []).forEach(addTopic)
  const body = () => ({
    allowNewSessions: allow.checked,
    workspaces: textList(ws.value),
    providers: provs.filter(x => x.box.checked).map(x => x.p),
    models: textList(models.value),
    maxSessions: Number(max.value) || 0,
    text: text.value,
    topics: topicRows.map(x => ({ name: x.name.value.trim(), text: x.txt.value }))
  })
  const save = async () => {
    try {
      if (request) {
        // the room's main session restarts on new rules (agent-loop.sh)
        const d = await api('/rules/requests/' + request.id + '/approve', { method: 'POST', body: { rules: body(), note: note.value } })
        toast(tr('อนุมัติและบันทึกกฎของ ') + t.name + tr(' แล้ว') + (d && d.roomRestart ? tr(' — ห้องกำลังเริ่มใหม่') : ''))
        drawRuleRequests()
      } else {
        const d = await api('/tokens/' + t.id + '/rules', { method: 'POST', body: body() })
        toast(tr('บันทึกกฎของ ') + t.name + tr(' แล้ว') + (d && d.roomRestart ? tr(' — ห้องกำลังเริ่มใหม่') : ''))
      }
      $('rulesEdit').replaceChildren()
    } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
  }
  const note = h('input', { type: 'text', maxlength: '2000', placeholder: tr('หมายเหตุถึงผู้ใช้ (ไม่บังคับ)') })
  const field = (label, ...el) => h('label', { class: 'dlgField' }, h('span', null, label), ...el)
  const rwBox = room ? remoteWorkspacesField(room, remote) : null
  return h('div', { class: 'accCard rulesCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('กฎของ ') + t.name), r.updatedBy ? h('span', { class: 'note' }, tr('แก้ล่าสุดโดย ') + r.updatedBy) : null),
    request ? h('p', { class: 'note' }, tr('คำขอ: ') + request.message) : null,
    h('label', { class: 'remember' }, allow, ' ' + tr('เปิด session ใหม่ได้')),
    field(tr('workspace ที่เปิดได้ (คั่นด้วย ,)'), ws),
    h('div', { class: 'dlgField' }, h('span', null, tr('CLI ที่ใช้ได้ (ไม่เลือก = ทุกตัว)')), ...provs.map(x => h('label', { class: 'remember' }, x.box, ' ' + (cliName[x.p] || x.p)))),
    field(tr('model ที่ใช้ได้ (คั่นด้วย ,)'), models),
    field(tr('session พร้อมกันสูงสุด (0 = ไม่จำกัด)'), max),
    field(tr('กฎ (ข้อความ)'), text),
    h('div', { class: 'dlgField' }, h('span', null, tr('หัวข้อกฎ (แยกเป็นหัวข้อ เช่น code-style, api, testing — ขนาดรวมกับข้อความด้านบนไม่เกิน 8000 ตัวอักษร)')), topicBox, addBtn),
    rwBox,
    request ? note : null,
    h('p', { class: 'note' }, tr('เซิร์ฟเวอร์บังคับขอบเขตเอง · ข้อความกฎส่งให้ Claude, Codex และ Antigravity ของห้องเป็นไฟล์ที่ห้องแก้ไม่ได้ แต่ agent ยังอ่านไฟล์ในโปรเจกต์ที่ผู้ใช้เขียนได้ด้วย')),
    h('div', { class: 'accRow' },
      h('button', { type: 'button', class: 'pri', onclick: save }, request ? tr('บันทึกและอนุมัติ') : tr('บันทึกกฎ')),
      h('button', { type: 'button', class: 'ghost', onclick: () => $('rulesEdit').replaceChildren() }, tr('ยกเลิก'))))
}
// Admins: the change requests users sent (pending first).
async function drawRuleRequests () {
  const box = $('rulesBody')
  if (!box || !$('accountsDlg').open || isUser()) return
  let d
  try { d = await api('/rules/requests') } catch (e) { box.replaceChildren(h('p', { class: 'note' }, tr('อ่านคำขอไม่ได้: ') + e.message)); return }
  const reqs = d.requests || []
  const notes = {}
  const decide = async (q, approve) => {
    const note = notes[q.id].value
    if (!await confirmBox(approve ? tr('อนุมัติคำขอของ ') + q.name : tr('ปฏิเสธคำขอของ ') + q.name, q.message, note, approve ? tr('อนุมัติ') : tr('ปฏิเสธ'))) return
    try { await api('/rules/requests/' + q.id + (approve ? '/approve' : '/reject'), { method: 'POST', body: { note } }); toast(approve ? tr('อนุมัติแล้ว') : tr('ปฏิเสธแล้ว')) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    drawRuleRequests()
  }
  const edit = q => openRulesEditor({ id: q.tokenId, name: q.name }, q)
  box.replaceChildren(h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('คำขอเปลี่ยนกฎ')), d.pending ? h('span', { class: 'pill ask' }, h('i'), d.pending + tr(' รอตอบ')) : null),
    reqs.length ? h('ul', { class: 'ruleReqs' }, ...reqs.map(q => h('li', null,
      h('b', null, q.name), ' ', h('span', { class: 'note' }, ago(q.createdAt) + ' · ' + ruleStatus(q.status)),
      h('p', null, q.message),
      q.note ? h('p', { class: 'note' }, tr('หมายเหตุ: ') + q.note + (q.decidedBy ? ' — ' + q.decidedBy : '')) : null,
      q.status === 'pending' ? (notes[q.id] = h('input', { type: 'text', maxlength: '2000', placeholder: tr('หมายเหตุถึงผู้ใช้ (ไม่บังคับ)') })) : null,
      q.status === 'pending' ? h('div', { class: 'accRow' },
        h('button', { type: 'button', class: 'pri', onclick: () => edit(q) }, tr('แก้กฎแล้วอนุมัติ')),
        h('button', { type: 'button', class: 'ghost', onclick: () => decide(q, true) }, tr('อนุมัติ (ไม่แก้กฎ)')),
        h('button', { type: 'button', class: 'warn', onclick: () => decide(q, false) }, tr('ปฏิเสธ'))) : null))) : h('p', { class: 'note' }, tr('ยังไม่มีคำขอ'))))
}
function ruleStatus (s) { return { pending: tr('รอ admin'), approved: tr('อนุมัติแล้ว'), rejected: tr('ปฏิเสธแล้ว') }[s] || s }
// A user: their rules, read-only, and a change request.
async function drawMyRules () {
  const box = $('rulesBody')
  if (!box || !$('accountsDlg').open) return
  let d
  try { d = await api('/rules/mine') } catch (e) { box.replaceChildren(h('p', { class: 'note' }, tr('อ่านกฎไม่ได้: ') + e.message)); return }
  const r = d.rules || {}
  const any = xs => (xs && xs.length) ? xs.join(', ') : tr('ทั้งหมด')
  const msg = h('textarea', { rows: '3', maxlength: '2000', placeholder: tr('อยากให้เปลี่ยนอะไร เพราะอะไร') })
  const send = async () => {
    if (!msg.value.trim()) return
    try { await api('/rules/requests', { method: 'POST', body: { message: msg.value } }); toast(tr('ส่งคำขอถึง admin แล้ว')); msg.value = '' } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    drawMyRules()
  }
  const text = h('pre', { class: 'rulesText' })
  text.textContent = r.text || tr('admin ยังไม่ได้เขียนกฎ')
  box.replaceChildren(h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('กฎของฉัน')), h('span', { class: 'note' }, tr('ตั้งโดย admin · แก้เองไม่ได้'))),
    h('ul', null,
      h('li', null, tr('เปิด session ใหม่: ') + (r.allowNewSessions ? tr('ได้') : tr('ไม่ได้'))),
      h('li', null, tr('workspace: ') + any(r.workspaces)),
      h('li', null, 'CLI: ' + any(r.providers)),
      h('li', null, 'model: ' + any(r.models)),
      r.maxSessions ? h('li', null, tr('session พร้อมกันสูงสุด: ') + r.maxSessions) : null),
    text,
    ...(r.topics || []).map(t => h('div', null, h('b', null, tr('หัวข้อ: ') + t.name), h('pre', { class: 'rulesText' }, t.text))),
    h('b', null, tr('ขอเปลี่ยนกฎ')), msg,
    h('div', { class: 'accRow' }, h('button', { type: 'button', class: 'pri', onclick: send }, tr('ส่งคำขอ'))),
    (d.requests || []).length ? h('ul', { class: 'ruleReqs' }, ...d.requests.map(q => h('li', null,
      h('span', { class: 'note' }, ago(q.createdAt) + ' · ' + ruleStatus(q.status)), h('p', null, q.message),
      q.note ? h('p', { class: 'note' }, tr('หมายเหตุจาก admin: ') + q.note) : null))) : null))
}

// A room's duty: what the person behind the token does (roomduties.go).
function dutyLabel (v) {
  return { frontend: tr('dev หน้าเว็บ'), backend: tr('backend'), fullstack: tr('fullstack'), tester: tr('tester'), admin: tr('admin'), external: tr('external (คนนอก)') }[v] || tr('ยังไม่กำหนดบทบาท')
}
// required: the admin's own token always has a duty (unset reads as admin)
function dutySelect (value, label, onchange, required) {
  return h('select', { 'aria-label': label, onchange: onchange ? e => onchange(e.target.value) : null },
    ...(required ? [] : ['']).concat(['frontend', 'backend', 'fullstack', 'tester', 'admin', 'external']).map(v => h('option', { value: v, selected: v === value }, dutyLabel(v))))
}

// ----- aiagent itself: see whether a newer release is out and install it -----
// The service fetches its own checkout's upstream; an update is offered only as
// a clean fast-forward. It restarts itself, so the page waits for the new
// version to answer and then reloads.
async function drawUpdate (fresh) {
  const box = $('updateBody')
  if (!box || !$('accountsDlg').open) return
  let u
  try { u = await api('/update' + (fresh ? '?fresh=1' : '')) } catch (e) { box.replaceChildren(h('div', { class: 'accCard' }, h('b', null, tr('อัปเดต aiagent')), h('p', { class: 'note' }, tr('ตรวจเวอร์ชันไม่ได้: ') + e.message))); return }
  const status = u.status || {}
  const run = async () => {
    const list = (u.commits || []).map(c => c.sha + '  ' + c.subject).join('\n')
    if (!await confirmBox(tr('อัปเดต aiagent เป็น v') + (u.latest || '?'), tr('ดึงโค้ดจาก origin ติดตั้ง แล้วเริ่ม service ใหม่ หน้านี้จะโหลดใหม่เองเมื่อเสร็จ (ราว 1-2 นาที)'), list, tr('อัปเดตเลย'))) return
    try { await api('/update', { method: 'POST', body: { sha: u.upstreamSha } }) } catch (e) { toast(tr('อัปเดตไม่ได้: ') + e.message, true); drawUpdate(true); return }
    waitForNewVersion(u.current)
    drawUpdate()
  }
  const head = h('div', { class: 'accTop' }, h('b', null, tr('อัปเดต aiagent')),
    h('button', { type: 'button', class: 'ghost', disabled: status.running, onclick: () => drawUpdate(true) }, tr('ตรวจอีกครั้ง')))
  const lines = [h('p', null, tr('เวอร์ชันนี้ v') + u.current + (u.latest && u.latest !== u.current ? tr(' · ล่าสุด v') + u.latest : ''))]
  if (status.running) lines.push(h('p', { class: 'note' }, tr('กำลังอัปเดต… หน้านี้จะโหลดใหม่เองเมื่อเสร็จ')))
  else if (u.error) lines.push(h('p', { class: 'note' }, u.error))
  else if (u.canUpdate) {
    lines.push(h('p', { class: 'note' }, tr('มีของใหม่ ') + u.behind + tr(' commit')))
    if ((u.commits || []).length) lines.push(h('ul', null, ...u.commits.map(c => h('li', null, h('code', null, c.sha), ' ' + c.subject))))
    lines.push(h('button', { type: 'button', class: 'pri', onclick: run }, tr('อัปเดตเป็น v') + (u.latest || '?')))
  } else if (u.reason) lines.push(h('p', { class: 'note' }, u.reason))
  const rel = u.release || {}
  if (rel.newer && !status.running) lines.push(h('p', null, h('button', { type: 'button', class: 'ghost', onclick: () => { $('accountsDlg').close(); openRelease() } }, tr('🔔 มี release ใหม่ ') + rel.latest)))
  if (!status.running && status.at && !status.ok && status.log) lines.push(h('details', null, h('summary', null, tr('การอัปเดตครั้งล่าสุดไม่สำเร็จ')), h('pre', { class: 'mono' }, status.log)))
  box.replaceChildren(h('div', { class: 'accCard' }, head, ...lines))
  if (status.running) { clearTimeout(st.updTimer); st.updTimer = setTimeout(() => drawUpdate(), 4000) }
}
// The service goes away while it restarts: keep asking until it answers with
// another version, then load the new page.
function waitForNewVersion (from) {
  const started = Date.now()
  const tick = async () => {
    if (Date.now() - started > 10 * 60 * 1000) return
    try {
      const snap = await api('/snapshot')
      if (snap.version && snap.version !== from) { location.reload(); return }
    } catch (e) { /* restarting */ }
    setTimeout(tick, 4000)
  }
  setTimeout(tick, 6000)
}

// ----- the 🔔: a newer published release, installed from its signed files -----
// The server asks GitHub at most every few hours; the dot shows when the latest
// release is newer than this one. Installing needs no Go and no checkout: the
// service downloads the release, checks its signature and checksums, swaps the
// binaries and restarts. The notes are the release's own text, shown as text.
async function checkRelease (fresh) {
  clearTimeout(st.relTimer)
  st.relTimer = setTimeout(() => checkRelease(false), 60 * 60 * 1000)
  let u
  try { u = await api('/update/release' + (fresh ? '?fresh=1' : '')) } catch (e) { st.relChecked = false; return }
  const r = u.release || {}
  $('releaseDot').hidden = !r.newer
  $('releaseBtn').title = r.newer ? tr('มีเวอร์ชันใหม่: ') + r.latest : tr('เวอร์ชันใหม่ของ aiagent')
}
function openRelease () {
  $('releaseDlg').showModal()
  drawRelease()
}
async function drawRelease (fresh) {
  const box = $('releaseBody')
  clearTimeout(st.relDrawTimer)
  if (!box || !$('releaseDlg').open) return
  let u
  try { u = await api('/update/release' + (fresh ? '?fresh=1' : '')) } catch (e) { box.replaceChildren(h('p', { class: 'note' }, tr('ตรวจเวอร์ชันไม่ได้: ') + e.message)); return }
  const r = u.release || {}
  const status = u.status || {}
  $('releaseDot').hidden = !r.newer
  const run = async () => {
    if (!await confirmBox(tr('อัปเดต aiagent เป็น ') + r.latest, tr('ดาวน์โหลด release ตรวจลายเซ็นและ checksum ติดตั้ง แล้วเริ่ม service ใหม่ หน้านี้จะโหลดใหม่เองเมื่อเสร็จ'), r.notes || '', tr('อัปเดตเลย'))) return
    try { await api('/update', { method: 'POST', body: { release: r.latest } }) } catch (e) { toast(tr('อัปเดตไม่ได้: ') + e.message, true); drawRelease(true); return }
    waitForNewVersion(u.current)
    drawRelease()
  }
  const lines = [h('p', null, tr('เวอร์ชันนี้ v') + u.current + (r.latest ? tr(' · ล่าสุด ') + r.latest : ''))]
  if (status.running) {
    lines.push(h('p', { class: 'note' }, tr('กำลังอัปเดต… หน้านี้จะโหลดใหม่เองเมื่อเสร็จ')))
    if (status.log) lines.push(h('pre', { class: 'mono' }, status.log))
  } else if (r.error) lines.push(h('p', { class: 'note' }, r.error))
  else if (r.newer) {
    if (r.notes) lines.push(h('pre', { class: 'relNotes' }, r.notes))
    lines.push(h('button', { type: 'button', class: 'pri', onclick: run }, tr('อัปเดตเป็น ') + r.latest))
  } else lines.push(h('p', { class: 'note' }, tr('เป็นเวอร์ชันล่าสุดแล้ว')))
  if (r.url) lines.push(h('p', { class: 'note' }, h('a', { href: r.url, target: '_blank', rel: 'noopener noreferrer' }, tr('ดู release บน GitHub'))))
  if (!status.running && status.at && !status.ok && status.log) lines.push(h('details', null, h('summary', null, tr('การอัปเดตครั้งล่าสุดไม่สำเร็จ')), h('pre', { class: 'mono' }, status.log)))
  lines.push(h('button', { type: 'button', class: 'ghost', disabled: status.running, onclick: () => drawRelease(true) }, tr('ตรวจอีกครั้ง')))
  box.replaceChildren(...lines)
  if (status.running) st.relDrawTimer = setTimeout(() => drawRelease(), 4000)
}

// ----- agent CLIs: one button updates every installed CLI, the model menu follows -----
async function drawCLIs () {
  clearTimeout(st.cliTimer)
  if (!$('accountsDlg').open) return
  let res
  try { res = await api('/clis') } catch (e) { $('cliBody').replaceChildren(h('p', { class: 'note' }, tr('อ่านรายการ CLI ไม่ได้: ') + e.message)); return }
  const { clis, update } = res
  const busy = update.running
  const run = async () => {
    if (!await confirmBox(tr('อัปเดต CLI ทั้งหมด'), tr('รันตัวอัปเดตของแต่ละ CLI ที่ติดตั้งบนเครื่องนี้ ใช้เวลาหลายนาที'), '', tr('เริ่มอัปเดต'))) return
    try { await api('/clis/update', { method: 'POST', body: {} }) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    drawCLIs()
  }
  const line = (name, text, note) => h('li', null, h('b', null, name), ' ' + text, note ? h('span', { class: 'note' }, ' · ' + note) : null)
  $('cliBody').replaceChildren(h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('CLI บนเครื่องนี้')), h('button', { type: 'button', class: 'pri', disabled: busy, onclick: run }, busy ? tr('กำลังอัปเดต…') : tr('อัปเดตทุก CLI'))),
    clis.length ? h('ul', null, ...clis.map(c => line(c.name, c.version || '?', c.method + ' · ' + c.path + (c.rooms ? ' · ' + tr('ห้องใช้ตัวนี้') : '')))) : h('p', { class: 'note' }, tr('ไม่พบ CLI ที่รู้จักบนเครื่องนี้')),
    update.results.length ? h('ul', null, ...update.results.map(r => line(r.name, (r.before || '?') + ' → ' + (r.after || '?'), (r.path ? r.path + ' · ' : '') + (r.error || tr('เสร็จ'))))) : null,
    h('p', { class: 'note' }, tr('เมื่ออัปเดตเสร็จ รายการ model จะตามเวอร์ชันใหม่ของ CLI โดยไม่ต้องแก้โค้ด'))))
  if (st.cliBusy && !busy) st.models = null
  st.cliBusy = busy
  if (busy) st.cliTimer = setTimeout(drawCLIs, 2500)
}
async function drawAccounts () {
  clearTimeout(st.accTimer)
  if (!$('accountsDlg').open) return
  let d, accs
  try { d = await api('/accounts'); accs = d.accounts } catch (e) { st.accSig = ''; $('accountsBody').replaceChildren(h('p', { class: 'note' }, tr('อ่านสถานะบัญชีไม่ได้: ') + e.message)); return }
  // The sign-in screen is polled while it runs, but rebuilding the card mid-flow
  // wiped the pasted code and swallowed the click on "confirm", so only a change
  // of shape redraws; the CLI's output is updated in place.
  noteClaudeSwitch(accs)
  const sig = ownSig(d) + (st.accAdd || '') + '¦' + accs.map(accSig).join('¦')
  if (sig !== st.accSig) {
    st.accSig = sig
    // null entries out: replaceChildren(null) writes "null" (v1.28.x, no rooms)
    $('accountsBody').replaceChildren(...[ownAccountsCard(d), ...accountList(accs), h('p', { class: 'note' }, tr('สลับบัญชี = เปิดหน้า login ของผู้ให้บริการ (ใช้ขั้นตอนของ CLI เอง ไม่ผ่าน shell) · ทุกขั้นบันทึก audit')), st.as ? null : h('div', { class: 'accCard', id: 'apiJobsCard' })].filter(Boolean))
    st.apiSig = ''
  }
  for (const a of accs) setAccOut(a)
  drawApiJobs()
  const running = accs.some(a => a.login && a.login.running)
  // one more read after the flow ends: the CLI writes the new account as it exits
  if (running || st.accRunning) st.accTimer = setTimeout(drawAccounts, running ? 2500 : 1500)
  st.accRunning = running
}
// A room's Claude sign-in that changed (a code accepted, a sign-out) restarts
// the room's main session (agent-loop.sh): say so once, per room.
function noteClaudeSwitch (accs) {
  const a = accs.find(x => x.provider === 'claude')
  if (!a || !a.roomRestart) return
  const room = st.as || (st.me && st.me.osUser) || ''
  const key = [a.loggedIn, !!a.shared, a.email || ''].join('|')
  const prev = st.claudeSwitch
  st.claudeSwitch = { room, key }
  if (prev && prev.room === room && prev.key !== key) toast(tr('บัญชี Claude ของห้องเปลี่ยนแล้ว — กำลังเริ่ม session หลักของห้องใหม่'))
}
// A room's "use my own AI accounts" switch (POST /accounts/own). Off, the
// default: the room inherits the root admin's AI accounts (Claude, and Codex
// through the API key the admin set; Antigravity cannot be handed on). Either way the room's main
// session restarts on the account now in use. Not shown outside a room.
function ownSig (d) { return typeof d.ownAccounts === 'boolean' ? d.room + ':' + d.ownAccounts + ':' + !!d.ownAccountsLocked + '¦' : '' }
function ownAccountsCard (d) {
  if (typeof d.ownAccounts !== 'boolean') return null
  const on = d.ownAccounts
  // an external room: always its own accounts; only an admin changing the
  // room's duty unlocks it (ownaccounts.go)
  const locked = !!d.ownAccountsLocked
  const box = h('input', { type: 'checkbox', checked: on, disabled: locked, 'aria-label': tr('ใช้บัญชี AI ของตัวเอง') })
  box.addEventListener('change', async () => {
    const want = box.checked
    const ok = await confirmBox(tr('ใช้บัญชี AI ของตัวเอง'),
      want ? tr('ห้องนี้จะใช้บัญชีที่ login ไว้เองในห้อง (login ด้านล่าง) แทนบัญชีของ root') : tr('ห้องนี้จะกลับไปใช้บัญชี AI ของ root'),
      tr('session หลักของห้องจะเริ่มใหม่ทันที'), want ? tr('เปิดสวิตช์') : tr('ปิดสวิตช์'))
    if (!ok) { box.checked = on; return }
    try {
      await api('/accounts/own', { method: 'POST', body: { on: want, room: d.room } })
      toast(tr('เปลี่ยนแล้ว — กำลังเริ่ม session หลักของห้องใหม่'))
    } catch (e) { box.checked = on; toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    st.accSig = ''
    if (isUser()) drawUserAccounts(); else drawAccounts()
  })
  return h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('label', { title: locked ? tr('ล็อกไว้สำหรับห้อง external') : null }, box, ' ', h('b', null, (locked ? '🔒 ' : '') + tr('ใช้บัญชี AI ของตัวเอง'))), h('span', { class: 'pill ' + (on ? 'normal' : 'reserve') }, h('i'), on ? tr('บัญชีของห้องเอง') : tr('บัญชีของ root'))),
    h('p', { class: 'note' }, locked
      ? tr('ห้อง external: ใช้บัญชี AI ที่ login ไว้เองในห้องเสมอ ไม่ได้รับบัญชีของ root เปลี่ยนไม่ได้ (admin เปลี่ยนบทบาทของห้องก่อน)')
      : on
      ? tr('เปิดอยู่: ห้องนี้ใช้บัญชีที่ login ไว้เองในห้อง ปิดเพื่อกลับไปใช้บัญชีของ root')
      : tr('ปิดอยู่: ห้องนี้ใช้บัญชี Claude ของ root และ OpenAI API key ที่ admin ตั้งให้ Codex โดยไม่ต้อง login · Antigravity ของ root ส่งต่อให้ห้องไม่ได้ ห้องต้อง login เอง')))
}
function accSig (a) {
  const f = a.login || {}
  return [a.provider, a.loggedIn, !!a.shared, a.inherit, a.apiKey, a.email, a.method, a.org, a.expiresAt, a.detail, !!a.login, f.running, f.needsCode, f.url, f.code, (a.logins || []).map(l => l.key + l.inUse).join()].join('·')
}
const accEls = {}
function setAccOut (a) {
  const el = accEls[a.provider]
  if (!el) return
  const text = (a.login && a.login.output) || ''
  el.out.textContent = text
  el.box.hidden = !text
  // while it runs the link and the code are what matter; once it has failed,
  // what the CLI said is the reason
  const failed = !!(a.login && !a.login.running)
  el.sum.textContent = failed ? tr('login ไม่สำเร็จ — ข้อความจาก CLI') : tr('ข้อความจาก CLI')
  if (failed) el.box.open = true
}
// two Claude sign-ins on this Mac: the keychain one, which Claude Code uses,
// and the file one a web login wrote when it could not write the keychain;
// the button puts the file one in the keychain (claude_keychain.go)
function claudeLoginsNote (logins) {
  const name = l => (l.where === 'keychain' ? 'Keychain' : '~/.claude/.credentials.json') + (l.plan ? ' · ' + l.plan : '') + ' · #' + l.key.slice(0, 6)
  const used = logins.find(l => l.inUse)
  const other = logins.find(l => !l.inUse)
  return h('div', { class: 'note' },
    h('p', null, h('b', null, tr('Claude มี login 2 ชุดบนเครื่องนี้'))),
    used ? h('p', null, tr('session ของ Claude Code ใช้: ') + name(used)) : null,
    other ? h('p', null, tr('อีกชุดที่ยังไม่ถูกใช้ (มักเป็น login จากหน้าเว็บ): ') + name(other)) : null,
    h('p', null, tr('อีเมลด้านบนมาจากการ login ครั้งล่าสุด อาจไม่ใช่บัญชีที่ session ใช้อยู่')),
    h('p', null, tr('กดปุ่มด้านล่างเพื่อให้ Claude Code ใช้ login จากหน้าเว็บ: login เดิมใน Keychain จะถูกเก็บสำรองเป็น "Claude Code-credentials.aiagent-backup" แล้วแทนที่ด้วย login จากหน้าเว็บ')),
    other ? h('button', { type: 'button', class: 'pri', onclick: async () => {
      try { await api('/accounts/claude/keychain', { method: 'POST', body: { key: other.key } }); toast(tr('สลับเป็น login จากหน้าเว็บแล้ว')) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
      drawAccounts()
    } }, tr('ใช้ login จากหน้าเว็บ')) : null)
}
function accountCard (a) {
  const p = a.provider
  const f = a.login
  // on root's handed-down Claude (or waiting for it): signing in here waits for the switch
  const inheriting = a.inherit === 'root' || a.inherit === 'waiting'
  if (!accEls[p]) {
    accEls[p] = {
      email: h('input', { type: 'email', placeholder: tr('อีเมลบัญชีที่จะใช้ (ไม่บังคับ)'), autocomplete: 'off' }),
      code: h('input', { type: 'text', placeholder: tr('วางโค้ดที่ได้หลัง login'), autocomplete: 'off', spellcheck: 'false' }),
      out: h('pre', { class: 'accOut' }),
      sum: h('summary', null, '')
    }
    accEls[p].box = h('details', { class: 'accCli' }, accEls[p].sum, accEls[p].out)
  }
  const { email, code, box: out } = accEls[p]
  const call = async (path, body, msg) => {
    try { await api('/accounts/' + p + '/' + path, { method: 'POST', body: body || {} }); if (msg) toast(msg) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    if (isUser()) drawUserAccounts(); else drawAccounts()
  }
  const start = async () => {
    const warn = p === 'codex'
      ? tr('Codex จะ logout ทันทีที่เริ่ม (เป็นพฤติกรรมของ codex เอง) — agent Codex ทุกตัวบนเครื่องจะใช้ไม่ได้จนกว่า login ใหม่เสร็จ')
      : p === 'agy' ? tr('login ด้วยบัญชี Google ของคุณเอง ข้อกำหนดของ Antigravity ห้ามใช้เครื่องมือภายนอกเข้าถึงบริการ ตรวจก่อนให้ agent อื่นสั่งงาน')
      : tr('บัญชีเดิมยังใช้ได้จนกว่าจะวางโค้ดสำเร็จ — หลังสลับ session ที่เปิดอยู่จะใช้บัญชีใหม่เมื่อรีเฟรช token')
    if (!await confirmBox(tr('สลับบัญชี ') + accountName[p], warn, a.email ? tr('ปัจจุบัน: ') + a.email : serverText(a.detail || ''), tr('เริ่ม login'))) return
    call('login', { email: email.value.trim() })
  }
  const logout = async () => {
    if (!await confirmBox('Logout ' + accountName[p], 'agent ' + accountName[p] + tr(' ทุกตัวบนเครื่องนี้จะหยุดใช้งานได้จนกว่าจะ login ใหม่'), a.email || a.method || '', 'Logout')) return
    call('logout', null, 'logout ' + accountName[p] + tr(' แล้ว') + (a.roomRestart ? tr(' — กำลังเริ่ม session หลักของห้องใหม่') : ''))
  }
  return h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, accountName[p]), h('span', { class: 'pill ' + (a.loggedIn || a.shared ? 'normal' : 'reserve') }, h('i'), a.shared ? tr('ใช้บัญชีของ root') : a.loggedIn ? tr('login อยู่') : tr('ยังไม่ได้ login'))),
    // a room that inherits root's Claude: no sign-in of its own until its switch is on
    inheriting ? null : a.roomRestart ? h('p', { class: 'note' }, tr('login หรือ logout Claude ของห้องนี้จะเริ่ม session หลักของห้องใหม่ทันที')) : null,
    a.inherit === 'root' ? h('p', { class: 'note' }, p === 'codex' ? tr('ห้องนี้ใช้ OpenAI API key ที่ admin ตั้งไว้ให้ห้อง ไม่ต้อง login · เปิด "ใช้บัญชี AI ของตัวเอง" เพื่อใช้บัญชีของคุณเอง') : tr('ห้องนี้ใช้บัญชี Claude ของ root อยู่ ไม่ต้อง login · เปิด "ใช้บัญชี AI ของตัวเอง" เพื่อใช้บัญชีของคุณเอง')) : null,
    a.inherit === 'waiting' ? h('p', { class: 'note' }, p === 'codex' ? tr('รอ API key ของ Codex: admin ยังไม่ได้ตั้ง OpenAI API key ให้ห้อง หรือยังส่งต่อมาไม่ถึง (ไม่เกิน 1 นาที)') : tr('รอบัญชี Claude ของ root: root ยังไม่ได้ login Claude บนเครื่องนี้ หรือยังส่งต่อมาไม่ถึง (ไม่เกิน 1 นาที)')) : null,
    a.inherit === 'unavailable' ? h('p', { class: 'note' }, a.inheritNote ? serverText(a.inheritNote) : tr('บัญชีนี้ของ root ส่งต่อให้ห้องไม่ได้ ห้องต้อง login เอง')) : null,
    inheriting ? null : a.loggedIn ? h('p', null, [a.email, a.method, a.org].filter(Boolean).join(' · ') + (a.expiresAt ? tr(' · หมดอายุ ') + new Date(a.expiresAt).toLocaleString(localeTag(), { dateStyle: 'short', timeStyle: 'short' }) : '')) : h('p', { class: 'note' }, a.detail ? serverText(a.detail) : tr('ยังไม่มีบัญชีบนเครื่องนี้ กด Login เพื่อเริ่ม')),
    a.logins && a.logins.length > 1 ? claudeLoginsNote(a.logins) : null,
    f && f.running
      ? h('div', { class: 'accFlow' },
        h('p', null, tr('1) เปิดลิงก์นี้แล้ว sign in ด้วยบัญชีที่ต้องการ')),
        f.url ? h('a', { href: f.url, target: '_blank', rel: 'noopener noreferrer', class: 'pri accLink' }, tr('เปิดหน้า login ↗')) : h('p', { class: 'note' }, tr('กำลังรอลิงก์…')),
        f.code ? h('p', null, tr('2) กรอกรหัสนี้ในหน้านั้น: '), h('code', { class: 'devCode' }, f.code), ' ', h('button', { type: 'button', class: 'ghost', onclick: e => copyText(f.code, e.currentTarget) }, tr('คัดลอก'))) : null,
        p !== 'codex' ? h('div', { class: 'accRow' }, h('span', null, tr('2) วางโค้ดที่หน้าเว็บแสดง:')), code, h('button', { type: 'button', class: 'pri', onclick: () => call('code', { code: code.value }, tr('ส่งโค้ดแล้ว กำลังตรวจ…') + (a.roomRestart ? tr(' — เมื่อสำเร็จ session หลักของห้องจะเริ่มใหม่') : '')) }, tr('ยืนยันโค้ด'))) : h('p', { class: 'note' }, tr('Codex จะเสร็จเองเมื่อกรอกรหัสบนเว็บแล้ว')),
        out,
        h('button', { type: 'button', class: 'ghost', onclick: () => call('cancel', null, tr('ยกเลิกแล้ว')) }, tr('ยกเลิก login')))
      : inheriting ? null : h('div', { class: 'accRow' },
        p === 'claude' ? email : null,
        p === 'agy' && a.loggedIn ? null : h('button', { type: 'button', class: 'pri', onclick: start }, a.loggedIn ? tr('สลับบัญชี') : 'Login'),
        a.loggedIn ? h('button', { type: 'button', class: 'warn', onclick: logout }, 'Logout') : null),
    f && !f.running ? out : null)
}
// The one "AI Account" list (owner, 2026-12-09): only what is signed in or
// inherited (labelled on its card), and "+ เพิ่มบัญชี AI" to sign in another
// provider. The rooms' Codex key (main service with rooms) has its own card.
function accountShown (a) {
  return !!(a.loggedIn || a.shared || a.inherit === 'root' || (a.login && a.login.running) || st.accAdd === a.provider)
}
function accountList (accs) {
  const shown = accs.filter(accountShown)
  const others = accs.filter(a => !accountShown(a))
  const redraw = () => { st.accSig = ''; if (isUser()) drawUserAccounts(); else drawAccounts() }
  const picker = h('div', { class: 'accRow accPick', hidden: true },
    ...others.map(a => h('button', { type: 'button', class: 'ghost', onclick: () => { st.accAdd = a.provider; redraw() } }, accountName[a.provider] || a.provider)))
  const head = h('div', { class: 'accCard' },
    h('div', { class: 'accTop' }, h('b', null, tr('AI Account')),
      others.length ? h('button', { type: 'button', class: 'pri', 'aria-expanded': 'false', onclick: e => { picker.hidden = !picker.hidden; e.currentTarget.setAttribute('aria-expanded', String(!picker.hidden)) } }, tr('+ เพิ่มบัญชี AI')) : null),
    shown.length ? null : h('p', { class: 'note' }, tr('ยังไม่มีบัญชี AI ที่ login ไว้ กด + เพิ่มบัญชี AI เพื่อเริ่ม')),
    others.length ? picker : null)
  const key = accs.find(a => a.provider === 'codex' && typeof a.apiKey === 'boolean')
  return [head, ...shown.map(accountCard), key ? h('div', { class: 'accCard' }, codexKeyBox(key.apiKey)) : null]
}
// The OpenAI API key the rooms' Codex inherits (POST /accounts/codex/api-key).
// Root's own Codex keeps its sign-in above. The key is sent once and never
// shown again: the server answers only whether one is set.
function codexKeyBox (set) {
  const key = h('input', { type: 'password', placeholder: 'sk-...', autocomplete: 'off', spellcheck: 'false', 'aria-label': 'OpenAI API key' })
  const send = async body => {
    try {
      await api('/accounts/codex/api-key', { method: 'POST', body })
      toast(body.remove ? tr('ลบ API key แล้ว') : tr('บันทึก API key แล้ว — ห้องจะได้รับภายใน 1 นาที'))
    } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    key.value = ''
    st.accSig = ''
    drawAccounts()
  }
  const save = () => { const v = key.value.trim(); key.value = ''; if (v) send({ key: v }) }
  const remove = async () => {
    if (!await confirmBox(tr('ลบ API key ของ Codex'), tr('ห้องที่ใช้บัญชีของ root จะใช้ Codex ไม่ได้จนกว่าจะตั้ง key ใหม่'), '', tr('ลบ'))) return
    send({ remove: true })
  }
  return h('div', { class: 'accFlow' },
    h('p', null, h('b', null, tr('API key สำหรับห้อง')), ' ', h('span', { class: 'pill ' + (set ? 'normal' : 'reserve') }, h('i'), set ? tr('ตั้งไว้แล้ว') : tr('ยังไม่ได้ตั้ง'))),
    h('p', { class: 'note' }, tr('ห้องที่ใช้บัญชีของ root จะใช้ Codex ด้วย OpenAI API key นี้ (คิดเงินตามการใช้ API) · Codex ของ root เองยังใช้ login ด้านบนเหมือนเดิม · key จะไม่ถูกแสดงอีก')),
    h('div', { class: 'accRow' }, key,
      h('button', { type: 'button', class: 'pri', onclick: save }, set ? tr('เปลี่ยน key') : tr('บันทึก key')),
      set ? h('button', { type: 'button', class: 'warn', onclick: remove }, tr('ลบ key')) : null))
}
// The API keys for read-only research and review jobs (/api-jobs, /api-jobs/keys,
// apijobs_http.go). Root admin only. Many keys per provider; one is active per
// provider (the one jobs use; none = the CLI's login subscription). A key is
// sent once, in a password field that is cleared at once; the server answers
// provider, label, last four, date and the active mark, never the key.
// Built from text nodes only; nothing the server sends is parsed as HTML.
const API_PROVIDERS = [['anthropic', 'Claude'], ['openai', 'ChatGPT'], ['google', 'Gemini'], ['deepseek', 'DeepSeek'], ['other', null]]
const apiProvName = p => { const x = API_PROVIDERS.find(a => a[0] === p); return x ? (x[1] || tr('ผู้ให้บริการอื่น')) : p }
async function drawApiJobs () {
  const box = $('apiJobsCard')
  if (!box) return
  let d
  try { d = await api('/api-jobs') } catch (e) {
    box.replaceChildren(h('p', { class: 'note' }, tr('อ่านการตั้งค่า key ไม่ได้: ') + e.message))
    st.apiSig = ''
    return
  }
  const sig = JSON.stringify(d)
  if (sig === st.apiSig && box.firstChild) return
  // never rebuild under a typing hand, except after the owner's own save/remove/switch (the button they
  // pressed still has the focus, and the new list must show without a page reload)
  if (box.contains(document.activeElement) && box.firstChild && !st.apiForce) return
  st.apiForce = false
  st.apiSig = sig
  const redraw = () => { st.apiSig = ''; st.apiForce = true; drawApiJobs() }
  const key = h('input', { type: 'password', placeholder: 'sk-...', autocomplete: 'off', spellcheck: 'false', 'aria-label': tr('API key ใหม่') })
  const label = h('input', { type: 'text', maxlength: '60', placeholder: tr('ชื่อเรียก เช่น promo Dec'), autocomplete: 'off', 'aria-label': tr('ชื่อเรียกของ key') })
  const prov = h('select', { 'aria-label': tr('ผู้ให้บริการ') }, ...API_PROVIDERS.map(([v]) => h('option', { value: v }, apiProvName(v))))
  const send = async (path, method, body, done) => {
    try { await api(path, { method, body }); toast(done) } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    key.value = ''
    redraw()
  }
  const add = () => {
    const v = key.value.trim(); key.value = ''
    if (v) send('/api-jobs/keys', 'POST', { provider: prov.value, label: label.value.trim(), key: v }, tr('บันทึก key แล้ว'))
    label.value = ''
  }
  const remove = async k => {
    if (!await confirmBox(tr('ลบ API key ของ ') + apiProvName(k.provider), tr('ลบ key ') + (k.label ? k.label + ' ' : '') + k.last4 + ' · ' + tr('งานของผู้ให้บริการนี้จะกลับไปใช้ login (subscription) จนกว่าจะเลือก key ที่ใช้'), '', tr('ลบ'))) return
    send('/api-jobs/keys/' + encodeURIComponent(k.id), 'DELETE', null, tr('ลบ API key แล้ว'))
  }
  const setActive = k => send('/api-jobs/keys/' + encodeURIComponent(k.id) + '/active', 'PUT', null, tr('เปลี่ยน key ที่ใช้แล้ว'))
  const num = (v, step, max) => h('input', { type: 'number', value: String(v), min: '0', max: String(max), step: String(step), inputmode: 'decimal' })
  const perJob = num(d.config.perJobUsd, 0.5, d.hardMaxJobUsd)
  const daily = num(d.config.dailyCapUsd, 1, d.hardMaxDailyUsd)
  const conc = num(d.config.maxConcurrent, 1, 4)
  const model = h('select', null, ...['opus', 'sonnet', 'haiku'].map(m => h('option', { value: m, selected: m === d.config.model }, m)))
  const saveCfg = async () => {
    try {
      await api('/api-jobs/config', { method: 'PUT', body: { perJobUsd: Number(perJob.value), dailyCapUsd: Number(daily.value), maxConcurrent: Number(conc.value), model: model.value } })
      toast(tr('บันทึกการตั้งค่าแล้ว'))
    } catch (e) { toast(tr('ไม่สำเร็จ: ') + e.message, true) }
    redraw()
  }
  const field = (lab, input) => h('label', { class: 'apiField' }, h('span', null, tr(lab)), input)
  const usd = n => '$' + Number(n || 0).toFixed(2)
  const dateOf = t => { const x = new Date(t); return isNaN(x) ? '' : x.toLocaleDateString() }
  const keys = d.keys || []
  const provBlock = p => {
    const ps = (d.providers || []).find(x => x.provider === p) || {}
    const mine = keys.filter(k => k.provider === p)
    const act = mine.find(k => k.active)
    const pill = act ? h('span', { class: 'pill normal' }, h('i'), tr('ใช้ key') + ' ' + act.last4)
      : h('span', { class: 'pill reserve' }, h('i'), tr('ใช้ login (subscription)'))
    return h('div', { class: 'apiProv' },
      h('p', { class: 'apiProvHead' }, h('b', null, apiProvName(p)), ' ', pill, ' ',
        ps.runner ? null : h('span', { class: 'pill reserve' }, h('i'), tr('เก็บไว้ ยังไม่มี runner')), ' ',
        h('span', { class: 'note apiProvSpend' }, tr('ใช้ไปเดือนนี้') + ' ' + usd(ps.spentMonth))),
      ...mine.map(k => h('div', { class: 'apiKeyRow' },
        h('span', { class: 'apiKeyName' }, k.label || tr('(ไม่มีชื่อ)')), ' ',
        h('span', { class: 'note' }, k.last4 + ' · ' + dateOf(k.addedAt) + ' · ' + usd(k.spentMonth)), ' ',
        k.active ? h('span', { class: 'pill normal' }, h('i'), tr('ใช้อยู่')) : h('button', { type: 'button', class: 'ghost', onclick: () => setActive(k) }, tr('ใช้ key นี้')),
        h('button', { type: 'button', class: 'warn', onclick: () => remove(k) }, tr('ลบ')))))
  }
  box.replaceChildren(h('div', { class: 'accFlow apiJobs' },
    h('p', null, h('b', null, tr('API key สำหรับงานวิจัยและรีวิว'))),
    h('p', { class: 'note' }, tr('เพิ่มได้หลาย key ต่อผู้ให้บริการ แต่ละผู้ให้บริการใช้ได้ทีละ key · ไม่มี key = ใช้ login (subscription) ของ CLI นั้น · ตอนนี้รันงานได้เฉพาะ Claude (claude -p อ่านอย่างเดียว) key ของที่อื่นถูกเก็บไว้ก่อน · key จะไม่ถูกแสดงอีก')),
    ...API_PROVIDERS.map(([p]) => provBlock(p)),
    h('div', { class: 'accRow apiAdd' }, prov, label, key,
      h('button', { type: 'button', class: 'pri', onclick: add }, tr('บันทึก key'))),
    h('div', { class: 'accRow apiCfg' },
      field('งบต่อหนึ่งงาน (USD)', perJob), field('เพดานต่อวัน (USD)', daily), field('งานพร้อมกันสูงสุด', conc), field('โมเดลเริ่มต้นของงาน', model),
      h('button', { type: 'button', class: 'ghost', onclick: saveCfg }, tr('บันทึกการตั้งค่า'))),
    h('p', { class: 'note' }, tr('เพดานต่อวันนับแยกตามผู้ให้บริการ')),
    h('p', { class: 'note apiSpend' }, tr('ใช้ไปวันนี้') + ' ' + usd(d.spentToday) + ' / ' + usd(d.config.dailyCapUsd) + ' · ' + tr('ใช้ไปเดือนนี้') + ' ' + usd(d.spentMonth) + (d.running ? ' · ' + tr('กำลังรัน') + ' ' + d.running : ''))))
}
// ----- header menus -----
// One menu at a time, opened under the button that asked for it; a click
// anywhere else or Esc closes it. The Help, room and account buttons use it.
const SVGNS = 'http://www.w3.org/2000/svg'
function icon (name, cls) {
  const svg = document.createElementNS(SVGNS, 'svg')
  svg.setAttribute('class', 'ic' + (cls ? ' ' + cls : ''))
  svg.setAttribute('aria-hidden', 'true')
  const use = document.createElementNS(SVGNS, 'use')
  use.setAttribute('href', '#ic-' + name)
  svg.append(use)
  return svg
}
function closeMenu () { for (const p of document.querySelectorAll('.menuPop')) p.remove() }
function openMenu (anchor, cls, ...kids) {
  const old = document.querySelector('.menuPop')
  const same = !!old && old.dataset.menu === cls
  closeMenu()
  if (same) return null
  const pop = h('div', { class: 'qPop menuPop ' + cls, 'data-menu': cls }, ...kids)
  const at = anchor.getBoundingClientRect()
  pop.style.top = Math.round(at.bottom + 8) + 'px'
  if (window.innerWidth <= 700) { pop.style.left = '8px'; pop.style.right = '8px' } // a phone: the menu takes the row
  else if (cls === 'roomPop') pop.style.left = Math.max(8, Math.round(at.left)) + 'px'
  else pop.style.right = Math.max(8, Math.round(window.innerWidth - at.right)) + 'px'
  document.body.append(pop)
  return pop
}
document.addEventListener('click', e => { const p = document.querySelector('.menuPop'); if (p && !p.contains(e.target)) p.remove() })
document.addEventListener('keydown', e => { if (e.key === 'Escape') closeMenu() })
const menuRow = (ic, label, onclick, extra) => h('button', { type: 'button', class: 'mi', onclick: () => { closeMenu(); onclick() } }, ic, h('span', null, label), extra || null)

// ---------- Relay (test), V6 slice W2 ----------
// A test path for the browser's end-to-end encrypted relay client. OFF by default, remembered per user in this
// browser, and the client (relay/relay-client.js, relay/relay-ui.js) is only fetched while it is on. Test data
// only (gate G1); it reads /me and /snapshot through the relay and carries no mutation.
function relayIdentity () {
  const me = st.me || {}
  return [me.role, me.name, me.osUser].map(x => x || '').join(':')
}
function relayTestKey () { return 'aiagentRelayTest:' + relayIdentity() }
function relayTestOn () { try { return localStorage.getItem(relayTestKey()) === '1' } catch (e) { return false } }
function setRelayTest (on) {
  try { if (on) localStorage.setItem(relayTestKey(), '1'); else localStorage.removeItem(relayTestKey()) } catch (e) { /* private mode: the switch stays off */ }
  if (!on) resetRelayTest()
  else if (st.token && st.ev && !st.ev.relay) { stopEvents(); ensureEvents() } // paired: the page moves to the relay stream
}
let relayTestLoading = null
function loadRelayTest () {
  if (window.AiagentRelayUI) return Promise.resolve()
  if (!relayTestLoading) {
    const load = f => new Promise((resolve, reject) => {
      const el = document.createElement('script')
      el.src = '/aiagent/relay/' + f
      el.onload = resolve
      el.onerror = () => reject(new Error(f))
      document.head.append(el)
    })
    relayTestLoading = load('relay-client.js').then(() => load('relay-ui.js')).catch(e => { relayTestLoading = null; throw e })
  }
  return relayTestLoading
}
function openRelayTest (fragment) {
  const who = relayIdentity()
  loadRelayTest().then(() => window.AiagentRelayUI.start(who, fragment || '', (st.me && st.me.relayServerId) || '')).catch(() => toast(tr('โหลดไคลเอนต์รีเลย์ทดสอบไม่ได้'), true))
}
// Closes the client's connection, drops its in-memory state and its panel (sign-out, another user, switch off).
function resetRelayTest () {
  clearRelayOwner()
  if (window.AiagentRelayUI) window.AiagentRelayUI.reset()
  // the page was fed by the relay stream: take the normal one again (sign-out has no token and stays quiet)
  if (st.ev && st.ev.relay) { stopEvents(); ensureEvents() }
}
// The owner's side of a relay pairing, inside the pairing dialog. Shown only to an admin page, only when the server
// answered with a relayLink (the server runs --relay-noise) and the "Relay (test)" switch is on. It shows the link
// (and its QR) for the OTHER device and takes the 6 digits that device shows, one POST to /connect/pair/confirm.
// The digits live only in the input and in that one request: not in st, not in storage, not in a log, and the
// input is emptied after the request, when the dialog closes and on sign-out. The server answers every refusal
// the same way (wrong digits, expired ticket, nobody waiting) so this page cannot tell them apart; a wrong try
// also ends that pairing, so it says to ask for a new code. Strings are test strings (machine-translated).
let relayOwnerSas = null
function clearRelayOwner () {
  if (relayOwnerSas) relayOwnerSas.value = ''
  relayOwnerSas = null
}
function relayOwnerBox (p, ends) {
  // fails closed: nothing until /me says this page is an admin's (a null st.me is not an admin)
  if (!p.relayLink || !st.me || st.me.role !== 'admin') return null
  // a v2 link (the phone's app, OS TLS) is not the browser's relay client: it shows without the Relay (test) switch
  const v2 = relayLinkIsV2(p.relayLink)
  if (!v2 && !relayTestOn()) return null
  const msg = h('p', { class: 'note relayOwnerMsg', id: 'relayOwnerMsg', role: 'status', 'aria-live': 'polite' })
  const link = h('input', { type: 'text', class: 'relayOwnerLink', id: 'relayOwnerLink', readonly: '', value: p.relayLink, 'aria-label': tr('ลิงก์จับคู่รีเลย์ (ทดสอบเท่านั้น)') })
  const copy = h('button', { type: 'button', class: 'ghost copy', onclick: e => { copyText(p.relayLink, e.currentTarget, true) } }, tr('คัดลอก'))
  const sas = h('input', { type: 'text', class: 'relayOwnerSas', id: 'relayOwnerSas', inputmode: 'numeric', autocomplete: 'off', maxlength: '6', pattern: '[0-9]{6}', spellcheck: 'false', 'aria-label': tr('เลข 6 หลักจากอีกเครื่อง') })
  relayOwnerSas = sas
  const ok = h('button', { type: 'submit', class: 'primary', id: 'relayOwnerConfirm' }, tr('ยืนยัน'))
  const form = h('form', { class: 'relayOwnerForm', onsubmit: async e => {
    e.preventDefault()
    const digits = sas.value
    msg.classList.remove('bad')
    if (!/^[0-9]{6}$/.test(digits)) { msg.classList.add('bad'); msg.textContent = tr('ต้องเป็นเลข 6 หลัก'); return }
    if (Date.now() >= ends) { sas.value = ''; msg.classList.add('bad'); msg.textContent = tr('รหัสนี้หมดอายุแล้ว กดรหัสใหม่'); return }
    ok.disabled = true
    try {
      await api('/connect/pair/confirm', { method: 'POST', body: { sas: digits } })
      msg.textContent = tr('จับคู่สำเร็จ อุปกรณ์อีกเครื่องได้รับสิทธิ์แล้ว')
    } catch (err) {
      msg.classList.add('bad')
      // the server's one answer for wrong digits, an expired ticket and nobody waiting; one try per pairing
      msg.textContent = err.status === 404 ? tr('ไม่รับเลขนี้: เลขผิด รหัสหมดอายุ หรือไม่มีเครื่องรออยู่ ลองได้ครั้งเดียวต่อรหัส ถ้าเลขผิดให้กดรหัสใหม่') : tr('ส่งเลขไม่ได้: ') + err.message
    } finally {
      sas.value = '' // never kept after the request
      ok.disabled = false
    }
  } },
  h('label', { for: 'relayOwnerSas' }, tr('อุปกรณ์อีกเครื่องแสดงเลข 6 หลัก พิมพ์ที่นี่')),
  h('div', { class: 'relayOwnerRow' }, sas, ok))
  if (v2) {
    return h('div', { class: 'relayOwner', id: 'relayOwner' },
      h('b', null, tr('จับคู่โทรศัพท์ (รีเลย์)')),
      h('p', { class: 'note' }, tr('สแกน QR นี้ด้วยแอป AI Agent World (เมนูสแกน QR) โทรศัพท์จะแสดงเลข 6 หลัก พิมพ์ที่ช่องด้านล่าง')),
      relayPhoneSwitch(),
      h('img', { src: p.relayQr, alt: tr('QR ลิงก์จับคู่รีเลย์'), class: 'relayOwnerQR' }),
      h('div', { class: 'relayOwnerRow' }, link, copy),
      form, msg)
  }
  return h('div', { class: 'relayOwner', id: 'relayOwner' },
    h('b', null, tr('ลิงก์จับคู่รีเลย์ (ทดสอบเท่านั้น)')),
    h('p', { class: 'note' }, tr('เปิดลิงก์นี้ในเบราว์เซอร์อีกเครื่องที่ล็อกอินแล้ว และเปิดสวิตช์ Relay (test) ใช้ได้ครั้งเดียว หมดอายุพร้อมรหัสด้านบน ใช้กับข้อมูลทดสอบเท่านั้น')),
    h('div', { class: 'relayOwnerRow' }, link, copy),
    h('img', { src: p.relayQr, alt: tr('QR ลิงก์จับคู่รีเลย์'), class: 'relayOwnerQR' }),
    form, msg)
}
// Whether a relay link is the v2 one (v=2 first in the fragment): the phone's app handles it, not the browser.
function relayLinkIsV2 (link) {
  const i = String(link || '').indexOf('#')
  return i >= 0 && link.slice(i + 1).startsWith('v=2&')
}
// The host's own relay switch (Policy.UseRelay, off by default), read from /relay/status. Off: say so and offer
// to turn it on (one POST to /relay/enable, admin only), because the phone cannot reach a host that is not
// dialling the relay.
function relayPhoneSwitch () {
  const box = h('div', { class: 'relayPhoneSwitch', id: 'relayPhoneSwitch', role: 'status', 'aria-live': 'polite' })
  const draw = on => {
    if (on) { box.replaceChildren(h('p', { class: 'note' }, tr('รีเลย์ของเครื่องนี้เปิดอยู่'))); return }
    const turn = h('button', { type: 'button', class: 'primary', id: 'relayPhoneEnable', onclick: async () => {
      turn.disabled = true
      try {
        await api('/relay/enable', { method: 'POST', body: { enabled: true } })
        draw(true)
      } catch (e) {
        turn.disabled = false
        box.append(h('p', { class: 'note bad' }, tr('เปิดรีเลย์ไม่ได้: ') + e.message))
      }
    } }, tr('เปิดรีเลย์'))
    box.replaceChildren(h('p', { class: 'note bad' }, tr('รีเลย์ของเครื่องนี้ปิดอยู่ โทรศัพท์จะต่อเข้ามาไม่ได้')), turn)
  }
  api('/relay/status').then(r => draw(!!r.enabled)).catch(() => {})
  return box
}
// A pairing link opened in this browser starts the panel when the switch is on, with the link ONLY as something
// to confirm (the panel shows the server id and relay host and waits for a click). Off: the link is dropped.
function relayTestBoot () {
  const frag = relayPendingFragment
  relayPendingFragment = ''
  if (frag && relayTestOn()) openRelayTest(frag)
}

// Help: the usage page in the service (/guide); its foot has the manuals to download.
function helpMenu () {
  const row = (label, href, extra) => h('button', { type: 'button', class: 'ghost', onclick: () => { closeMenu(); window.open(href, '_blank', 'noopener') } }, icon('docs', 'sm'), h('span', null, label), extra || null)
  openMenu($('helpBtn'), 'helpPop',
    row(tr('วิธีใช้งาน'), '/guide?lang=' + currentLang()),
    ...(isUser() ? [] : [h('b', null, tr('สำหรับผู้ดูแล')), row(tr('วิธีใช้งาน'), '/guide?lang=' + currentLang() + '#admin', h('span', { class: 'roleBadge role-admin' }, 'admin'))]),
    h('button', { type: 'button', class: 'ghost', id: 'relayTestSwitch', role: 'switch', 'aria-checked': relayTestOn() ? 'true' : 'false', onclick: () => { closeMenu(); const on = !relayTestOn(); setRelayTest(on); if (on) openRelayTest() } },
      icon('docs', 'sm'), h('span', null, 'Relay (test)'), h('span', { class: 'roleBadge' }, relayTestOn() ? tr('เปิดอยู่') : tr('ปิดอยู่'))),
    ...(relayTestOn() ? [h('button', { type: 'button', class: 'ghost', id: 'relayTestOpen', onclick: () => { closeMenu(); openRelayTest() } }, icon('docs', 'sm'), h('span', null, tr('เปิดแผง Relay (test)')))] : []))
}
$('helpBtn').addEventListener('click', e => { e.stopPropagation(); helpMenu() })

// The room chip: which room and workspace this page is in. An admin looking at
// another room sees it in amber, with the way back; a user sees their own room.
function currentRoom () {
  if (isUser()) return (st.me && st.me.osUser) || ''
  return st.as || ''
}
function currentWorkspace () {
  const sel = $('askWs')
  const ws = (st.snap && st.snap.workspaces) || []
  const want = st.target !== undefined && st.target !== '' ? st.target : (sel && sel.value) || ''
  const w = ws.find(x => x.name === want) || ws.find(x => x.dirExists) || ws[0]
  return w ? w.name : ''
}
function renderRoomChip () {
  const chip = $('roomChip')
  if (!chip) return
  const role = st.me && st.me.role
  if (!role || !st.snap) { chip.hidden = true; return }
  const room = currentRoom() || tr('ห้อง admin')
  chip.hidden = false
  chip.classList.toggle('as', !!st.as)
  $('roomAs').hidden = !st.as
  $('roomName').textContent = room
  $('wsName').textContent = currentWorkspace()
}
function roomMenu () {
  const rooms = []
  if (!isUser()) {
    const seen = new Set()
    for (const w of ((st.snap && st.snap.roomWorkspaces) || [])) if (w.room && !seen.has(w.room)) { seen.add(w.room); rooms.push(w.room) }
  }
  const cur = currentRoom()
  const ws = ((st.snap && st.snap.workspaces) || []).filter(w => w.dirExists)
  const curWs = currentWorkspace()
  const kids = []
  if (rooms.length || st.as) {
    kids.push(h('b', { class: 'qHead' }, tr('ห้อง')))
    for (const r of rooms) kids.push(menuRow(icon('village'), r, () => viewAs(r), h('span', { class: 'e on' }, r === cur ? '✓' : '')))
    if (st.as) kids.push(menuRow(icon('village'), tr('กลับห้อง admin'), () => viewAs(''), h('span', { class: 'roleBadge role-admin' }, 'admin')))
    kids.push(h('div', { class: 'sep' }))
  }
  kids.push(h('b', { class: 'qHead' }, 'workspace'))
  if (!ws.length) kids.push(h('p', { class: 'note' }, tr('ยังไม่มี workspace')))
  for (const w of ws) kids.push(menuRow(icon('jobs'), w.name, () => { st.target = w.name; $('askWs').value = w.name; updateComposerHint(); renderRoomChip() }, h('span', { class: 'e on' }, w.name === curWs ? '✓' : '')))
  openMenu($('roomChip'), 'roomPop', ...kids)
}
$('roomChip').addEventListener('click', e => { e.stopPropagation(); roomMenu() })

// The account menu: who this page is signed in as, the account things that
// were scattered in the header, and the language.
const LANG_CHOICES = [
  ['th', 'ไทย'],
  ['en', 'English'],
  ['ja', '日本語'],
  ['ru', 'Русский'],
  ['zh', '中文']
]
function languageSection () {
  const now = LANG_CHOICES.find(c => c[0] === currentLang()) || LANG_CHOICES[1]
  const box = h('div', { class: 'ls' })
  const list = h('ul', { class: 'ls-list' }, ...LANG_CHOICES.map(([code, name]) => h('li', null, h('button', { type: 'button', 'data-l': code, class: code === now[0] ? 'on' : '', onclick: () => { closeMenu(); setLang(code) } }, name))))
  const cur = h('button', { type: 'button', class: 'ls-cur', 'aria-expanded': 'false', onclick: () => { box.classList.toggle('open'); cur.setAttribute('aria-expanded', String(box.classList.contains('open'))) } },
    icon('language'), h('span', null, tr('ภาษา')), h('b', { class: 'cur' }, now[1]), h('i', { class: 'chev' }, '▾'))
  box.append(cur, list)
  return box
}
function openDevicesFromMenu () {
  openConnect()
  let tries = 0
  const t = setInterval(() => {
    const b = document.querySelector('#connectBody .devicesBtn')
    if (b) { clearInterval(t); b.click() } else if (++tries > 20) clearInterval(t)
  }, 150)
}
function accountMenu () {
  const me = st.me || {}
  const role = me.role === 'admin' ? 'admin' : tr('ผู้ใช้')
  const name = me.name || (me.role === 'admin' ? 'admin' : tr('บัญชีผู้ใช้'))
  const reqs = (st.snap && st.snap.ruleRequests) || 0
  const where = [currentRoom() || tr('ห้อง admin'), currentWorkspace()].filter(Boolean).join(' › ')
  const kids = [
    h('div', { class: 'pgp' },
      h('span', { class: 'av' }, (name[0] || '?').toUpperCase()),
      h('div', null, h('b', null, name),
        h('small', null, tr('ลงชื่อเข้าใช้ด้วยโทเคนนี้')),
        h('small', null, icon('village', 'sm'), ' ' + where),
        h('span', { class: 'roleBadge' + (me.role === 'admin' ? ' role-admin' : '') }, role))),
    menuRow(icon('account'), tr('บัญชี AI'), openAccounts, h('span', { class: 'e' }, 'Claude · Codex')),
    menuRow(icon('device'), tr('อุปกรณ์ที่จับคู่แล้ว'), openDevicesFromMenu)
  ]
  if (!isUser()) {
    kids.push(menuRow(h('span', { class: 'ico' }, icon('bell'), reqs ? h('span', { class: 'navBadge' }, badgeText(reqs)) : null), tr('คำขอเปลี่ยนกฎ'),
      async () => { await openAccounts(); const r = $('rulesBody'); if (r) r.scrollIntoView({ block: 'start' }) }))
  }
  kids.push(menuRow(icon('qr'), tr('เชื่อมต่อแอปมือถือ'), openConnect), h('div', { class: 'sep' }), languageSection())
  openMenu($('accountsBtn'), 'acctPop', ...kids)
}
$('accountsBtn').addEventListener('click', e => { e.stopPropagation(); accountMenu() })
$('releaseBtn').addEventListener('click', openRelease)
$('newSessBtn').addEventListener('click', openNewSession)
$('nsCancel').addEventListener('click', () => $('newSessDlg').close())
$('newSessForm').addEventListener('submit', submitNewSession)

function openNewSession () {
  const wsSel = $('nsWs')
  const seen = new Set()
  const opts = []
  for (const w of ((st.snap && st.snap.workspaces) || [])) {
    if (!w.dirExists || seen.has(w.dir)) continue
    seen.add(w.dir)
    opts.push(h('option', { value: w.name }, w.name + ' (' + w.dir + ')'))
  }
  // an admin may open one in any room's workspace: it goes to that room
  // (X-Aiagent-As); the root admin's own service may have none at all
  if (!isUser() && !st.as) {
    const rooms = new Map()
    for (const w of ((st.snap && st.snap.roomWorkspaces) || [])) {
      if (!w.dirExists) continue
      if (!rooms.has(w.room)) rooms.set(w.room, [])
      rooms.get(w.room).push(h('option', { value: w.name, 'data-room': w.room }, w.name + ' (' + w.dir + ')'))
    }
    for (const [room, list] of rooms) opts.push(h('optgroup', { label: tr('ห้อง ') + room }, ...list))
  }
  // a room with remote workspaces (v1.32.8; many since v1.32.12) offers all of
  // them first, in the admin's order, the first selected: the agent works
  // there over ssh, so there is no worktree and no local folder
  const rwOpt = (rw, i, room) => h('option', Object.assign({ value: 'remote:' + i, 'data-remote': '1', 'data-host': rw.host, 'data-path': rw.path, 'data-index': String(i) }, room ? { 'data-room': room } : {}), (rw.label ? rw.label + ' · ' : '') + remoteText(rw) + ' (' + tr('remote, over ssh') + ')')
  const rwOpts = (l, room) => remoteListOf(l).map((rw, i) => rwOpt(rw, i, room))
  if ((isUser() || st.as) && st.snap) opts.unshift(...rwOpts(st.snap.remoteWorkspaces || st.snap.remoteWorkspace))
  if (!isUser() && !st.as && st.snap && st.snap.roomRemotes) {
    for (const o of opts) {
      if (o.tagName !== 'OPTGROUP') continue
      const room = o.label.replace(tr('ห้อง '), '')
      if (st.snap.roomRemotes[room]) o.prepend(...rwOpts(st.snap.roomRemotes[room], room))
    }
    // a room that has remote workspaces and no local one
    const have = new Set(opts.filter(o => o.tagName === 'OPTGROUP').map(o => o.label.replace(tr('ห้อง '), '')))
    for (const room of Object.keys(st.snap.roomRemotes).sort()) {
      const os = rwOpts(st.snap.roomRemotes[room], room)
      if (!have.has(room) && os.length) opts.push(h('optgroup', { label: tr('ห้อง ') + room }, ...os))
    }
  }
  wsSel.replaceChildren(...(opts.length ? opts : [h('option', { value: '' }, tr('ยังไม่มี workspace'))]))
  wsSel.onchange = syncNewSessionRemote
  $('nsErr').textContent = ''
  // a user's form follows their rules; the server holds them anyway
  for (const o of $('nsProv').options) o.hidden = false
  $('nsModelRow').hidden = true
  $('nsModel').replaceChildren(h('option', { value: '' }, tr('ค่าเริ่มต้น')))
  if (isUser()) {
    api('/rules/mine').then(d => {
      const r = d.rules || {}
      if (!r.allowNewSessions) { $('nsErr').textContent = tr('admin ไม่ได้อนุญาตให้เปิด session ใหม่ (ดูกฎของฉัน)'); $('nsGo').disabled = true }
      if ((r.workspaces || []).length) for (const o of wsSel.options) o.hidden = !o.dataset.remote && !r.workspaces.includes(o.value)
      if ((r.providers || []).length) for (const o of $('nsProv').options) o.hidden = !r.providers.includes(o.value)
      const first = [...$('nsProv').options].find(o => !o.hidden)
      if (first && $('nsProv').selectedOptions[0].hidden) $('nsProv').value = first.value
      const firstWs = [...wsSel.options].find(o => !o.hidden)
      if (firstWs && wsSel.selectedOptions[0] && wsSel.selectedOptions[0].hidden) wsSel.value = firstWs.value
      if ((r.models || []).length) {
        $('nsModel').replaceChildren(...r.models.map(m => h('option', { value: m }, m)))
        $('nsModelRow').hidden = false
      }
    }, () => {})
  }
  $('nsName').value = ''
  $('nsPrompt').value = ''
  $('nsWt').checked = true
  $('nsGo').disabled = !opts.length
  // the first option is the remote one when the room has it, and is selected
  if (wsSel.options.length && !wsSel.options[0].dataset.remote) {
    const r0 = [...wsSel.options].find(o => o.dataset.remote && !o.dataset.room)
    if (r0) wsSel.value = r0.value
  }
  syncNewSessionRemote()
  $('newSessDlg').showModal()
}

// A remote workspace has no git worktree: the box is off and hidden for it.
function syncNewSessionRemote () {
  const pick = $('nsWs').selectedOptions[0]
  const remote = !!(pick && pick.dataset.remote)
  $('nsWt').disabled = remote
  $('nsWtRow').hidden = remote
  if (remote) $('nsWt').checked = false
  else if ($('nsWt').dataset.was === '1') $('nsWt').checked = true
  $('nsWt').dataset.was = remote ? '1' : ''
  $('nsRemoteNote').hidden = !remote
}

async function submitNewSession (e) {
  e.preventDefault()
  const btn = $('nsGo')
  const err = $('nsErr')
  err.textContent = ''
  btn.disabled = true
  try {
    const pick = $('nsWs').selectedOptions[0]
    const remote = !!(pick && pick.dataset.remote)
    const res = await api('/sessions', {
      method: 'POST',
      as: (pick && pick.dataset.room) || undefined,
      body: Object.assign({
        provider: $('nsProv').value,
        model: $('nsModel').value,
        name: $('nsName').value.trim(),
        prompt: $('nsPrompt').value.trim()
      }, remote
        // the server holds this to the room's own setting; no local path goes
        ? { workspaceType: 'remote', remote: { host: pick.dataset.host, path: pick.dataset.path, index: Number(pick.dataset.index) }, worktree: false }
        : { workspace: $('nsWs').value, worktree: $('nsWt').checked })
    })
    $('newSessDlg').close()
    toast(tr('เปิด session ') + (res.displayName || res.provider || '') + (res.branch ? ' (' + res.branch + ')' : '') + tr(' แล้ว'))
    await poll()
    if (res && res.sessionId) select({ kind: 'session', id: res.sessionId })
  } catch (ex) {
    err.textContent = ex.message || tr('เปิด session ไม่สำเร็จ')
  } finally {
    btn.disabled = false
  }
}
$('connectBtn').addEventListener('click', openConnect)
$('previewBtn').addEventListener('click', () => openPreview(previewRoom()))

// The agent's own face, cropped out of the walking sprite it already uses in
// the village, so the panel and the room show the same character (owner,
// 2026-11-13: "เอาหน้าตัวละครไปใส่ avatar ของ agent ทางขวา"). The rest sheet is
// four 128px frames in a row; this is the first frame, zoomed to the head.
const AVA_PX = 48      // .ava is 48px square
const AVA_ZOOM = 2.3   // how much of the 128px frame the head should fill
function avatarFace (sess) {
  const el = h('i', { class: 'avaFace' })
  const c = charFor(sess.sessionId)
  if (c.startsWith('cx-')) {
    el.style.backgroundImage = 'url(' + A(c) + ')'
    el.style.backgroundSize = (AVA_PX * 1.5) + 'px auto'
    el.style.backgroundPosition = 'center 25%'
    return el
  }
  // One frame, scaled. Percentages cannot express this: a negative background
  // position in % is measured against (box - image), which walks the sheet the
  // wrong way and lands on an empty frame.
  const f = AVA_PX * AVA_ZOOM
  el.style.backgroundImage = 'url(' + A('ch-' + c + '-rest') + ')'
  el.style.backgroundSize = (f * 4) + 'px ' + f + 'px'
  el.style.backgroundPosition = (AVA_PX / 2 - f / 2) + 'px ' + (AVA_PX / 2 - f * 0.28) + 'px'
  return el
}

// ----- pick the character that stands for one agent -----
let pickingFor = ''
function charPreview (c) {
  const el = h('i', { class: 'charImg' })
  if (c.startsWith('cx-')) {
    el.style.backgroundImage = 'url(' + A(c) + ')'
    el.style.backgroundSize = 'contain'
    el.style.backgroundPosition = 'center'
  } else {
    el.style.backgroundImage = 'url(' + A('ch-' + c + '-rest') + ')'
    el.style.backgroundSize = '400% 100%'
    el.style.backgroundPosition = '0 0'
  }
  return el
}

function openCharPicker (sess) {
  pickingFor = sess.sessionId
  const cur = charFor(sess.sessionId)
  $('charGrid').replaceChildren(...charPool.map(c => h('button', {
    type: 'button',
    class: 'charOpt' + (c === cur ? ' on' : ''),
    title: c,
    'aria-pressed': String(c === cur),
    onclick: () => pickChar(c)
  }, charPreview(c))))
  $('charPicker').showModal()
}
function pickChar (c) {
  markCharOption(c)
  chooseChar(pickingFor, c)
}
function markCharOption (c) {
  for (const o of $('charGrid').children) {
    const on = o.title === c
    o.classList.toggle('on', on)
    o.setAttribute('aria-pressed', String(on))
  }
}
$('charReset').addEventListener('click', () => {
  chooseChar(pickingFor, '')
  markCharOption(charFor(pickingFor))
})


// ---------- actions ----------
function confirmBox (title, body, text, okLabel) {
  return new Promise(resolve => {
    const d = $('confirm')
    $('confirmTitle').textContent = title
    $('confirmBody').textContent = body
    $('confirmText').textContent = text || ''
    $('confirmText').hidden = !text
    $('confirmOk').textContent = okLabel || tr('ยืนยัน')
    d.returnValue = ''
    d.addEventListener('close', () => resolve(d.returnValue === 'ok'), { once: true })
    d.showModal()
  })
}

// The banner is part of the page, so an open dialog covers it: a refused save
// inside one looked like nothing happened. The same text is also shown in the
// browser's top layer, above any dialog, and goes away by itself.
let toastTimer = 0
function toast (msg, bad) {
  const b = $('banner')
  b.hidden = false
  b.className = bad ? 'banner bad' : 'banner'
  b.textContent = msg
  const t = $('topToast')
  t.className = 'topToast' + (bad ? ' bad' : '')
  t.setAttribute('role', bad ? 'alert' : 'status')
  t.textContent = (bad ? '⚠ ' : '✓ ') + msg
  // just under the top bar, so no tab or header button is covered (the bar is two rows on a phone)
  const bar = document.querySelector('header.top')
  if (bar) t.style.top = Math.ceil(bar.getBoundingClientRect().bottom) + 10 + 'px'
  try {
    if (t.matches(':popover-open')) t.hidePopover()
    t.showPopover() // shown again each time, so it is above a dialog opened since
    clearTimeout(toastTimer)
    toastTimer = setTimeout(() => { if (t.matches(':popover-open')) t.hidePopover() }, bad ? 9000 : 4000)
  } catch (e) { /* older browser: the banner only */ }
}

async function act (path, body, okMsg) {
  try {
    let res
    try {
      res = await api(path, { method: 'POST', body })
    } catch (e) {
      // the service refused the same words to the same place a moment ago:
      // say so, and send only if the user means it (sendonce.go)
      if (e.code !== 'AIAGENT_DUPLICATE_SEND' || !body || body.resend) throw e
      if (!await confirmBox(tr('ข้อความนี้เพิ่งส่งไป'), e.message, body.message || body.task || body.answer || body.text || '', tr('ส่งซ้ำ'))) {
        toast(tr('ไม่ได้ส่งซ้ำ — ข้อความเดิมส่งไปแล้ว'), true)
        return false
      }
      res = await api(path, { method: 'POST', body: Object.assign({}, body, { resend: true }) })
    }
    const lost = !!res && res.delivery === 'unknown'
    const again = res && res.replayed ? tr(' (ส่งไปแล้วก่อนหน้านี้ ไม่ได้พิมพ์ซ้ำ)') : ''
    toast(okMsg(res || {}) + again + (lost ? tr(' — ยังไม่ยืนยันว่าถึง agent (ไม่พบในบทสนทนา) ตรวจก่อนส่งซ้ำ') : ''), lost)
    poll()
    return true
  } catch (e) {
    if (e.message !== 'auth') toast(tr('ส่งไม่สำเร็จ: ') + e.message, true)
    return false
  }
}

// ----- one send at a time -----
// A send waits seconds for the agent's transcript. The Send button used to
// work meanwhile, and a long message reached an agent twice in the same minute
// (owner, 2026-11-25). From the press until the service answers, the composer
// is locked: the button is disabled and says so, Enter does nothing, and the
// draft stays where it is until the send has succeeded.
const sendingIn = new WeakSet()
async function sendOnce (ta, btn, fn) {
  if (sendingIn.has(ta)) return false
  sendingIn.add(ta)
  const label = btn ? btn.textContent : ''
  ta.readOnly = true
  ta.setAttribute('aria-busy', 'true')
  if (btn) { btn.disabled = true; btn.classList.add('sending'); btn.textContent = tr('กำลังส่ง…') }
  try {
    return await fn()
  } finally {
    sendingIn.delete(ta)
    ta.readOnly = false
    ta.removeAttribute('aria-busy')
    if (btn) { btn.disabled = false; btn.classList.remove('sending'); btn.textContent = label }
    if (ta === $('askText')) updateComposerHint()
  }
}
// The same for a button that answers rather than a composer: one at a time
// per key (the session or run being answered).
const sendingKeys = new Set()
async function onceFor (key, fn) {
  if (sendingKeys.has(key)) return false
  sendingKeys.add(key)
  try { return await fn() } finally { sendingKeys.delete(key) }
}
// Each draft gets a random id the first time it is sent, and keeps it while it
// is the same draft: sending it again after a failure or a lost answer is then
// answered by the service with the first result instead of typing it twice.
function newSendId () {
  if (crypto.randomUUID) return crypto.randomUUID()
  return [...crypto.getRandomValues(new Uint8Array(16))].map(b => b.toString(16).padStart(2, '0')).join('')
}
const draftIds = new WeakMap()
function draftSendId (ta, key) {
  const d = draftIds.get(ta)
  if (d && d.key === key) return d.id
  const id = newSendId()
  draftIds.set(ta, { key, id })
  return id
}
function forgetSendId (ta) { draftIds.delete(ta) }

function focusComposer (ws, mode) {
  st.target = ws
  st.blockReason = ''
  $('askWs').value = ws
  updateComposerHint()
  $('askMode').value = mode
  $('askText').focus()
}

$('askWs').addEventListener('change', () => { st.target = $('askWs').value; st.blockReason = ''; updateComposerHint() })
// Pressing Send must not take the focus from the box. With the box focused the
// bar is taller (growText's floor); losing focus on mousedown collapsed it at
// once, the button moved away from under the pointer, the mouseup landed on
// the bar and the press did nothing — so people pressed again.
$('askGo').addEventListener('mousedown', e => e.preventDefault())
$('ask').addEventListener('submit', e => {
  e.preventDefault()
  sendOnce($('askText'), $('askGo'), sendFromComposer)
})
async function sendFromComposer () {
  const sess = composerSession()
  const ta = $('askText')
  if (sess) return sendChat(sess, ta, $('askThumbs'))
  const ws = $('askWs').value
  const picked = targetSession(ws)
  if (picked) return sendChat(picked, ta, $('askThumbs'))
  if (ws === 'pm') return sendToPM(ta)
  let text = expandPastes(ta.value).trim()
  const files = st.attach || []
  if (!ws || (!text && !files.length)) return
  const prov = ws.startsWith('provider:') ? ws.slice('provider:'.length) : ''
  // a provider can only take a new job; its mode picker is hidden
  const mode = prov ? 'mission' : $('askMode').value
  const w = st.snap && st.snap.workspaces.find(x => x.name === ws)
  const where = prov ? (prov === 'auto' ? tr('agent ที่เหลือ quota มากกว่า') : prov) : ws + (w ? ' (tmux ' + w.tmuxSession + ', ' + w.agentCommand + ')' : '')
  const ok = await confirmBox(
    mode === 'mission' ? tr('สร้างงานใหม่') : tr('ส่งข้อความถึง agent'),
    tr('ข้อความนี้จะถูกพิมพ์เข้า agent ใน ') + where + (mode === 'mission' ? tr(' และติดตามเป็นงาน agcmd eng') : ''),
    text + (files.length ? tr('\n\n+ รูปแนบ ') + files.length + tr(' รูป') : ''),
    tr('ส่งเลย')
  )
  if (!ok) return
  if (files.some(f => f.busy || !f.path)) { toast(tr('รูปยังอัปโหลดไม่เสร็จ — รออีกครู่แล้วกดส่งอีกที'), true); return }
  if (files.length) {
    text = (text || tr('ดูไฟล์ที่แนบ')) + '\n\n' + attachLines(files)
  }
  const sendId = draftSendId(ta, mode + '\n' + ws + '\n' + text)
  const sent = mode === 'mission'
    ? await act('/missions', prov ? { provider: prov, task: text, sendId } : { workspace: ws, task: text, sendId }, r => r.sessionId
      ? tr('เปิด session ') + (r.provider || '') + (r.branch ? ' (' + r.branch + ')' : '') + tr(' ใน ') + (r.workspace || ws) + tr(' แล้ว')
      : tr('สร้างงาน ') + (r.runId || '') + tr(' ใน ') + (r.workspace || ws) + tr(' แล้ว'))
    : await act('/messages', { workspace: ws, message: text, sendId }, r => tr('ส่งข้อความถึง ') + ws + tr(' แล้ว') + (r.status ? ' · ' + sentChip(r).textContent : ''))
  if (sent) {
    forgetSendId(ta)
    // only this box's pastes: another composer may hold its own
    clearPastes(ta.value)
    ta.value = ''
    clearDraft()
    for (const f of files) { if (f.url) URL.revokeObjectURL(f.url) }
    st.attach = []
    drawThumbs($('askThumbs'))
    growText()
  }
}

// Pictures are uploaded the moment they are picked, not when Send is pressed.
// On an iPad the photo library is a system screen, and coming back from it can
// reload a standalone (home-screen) app from scratch — which used to take the
// picture and the half-typed command with it. Once the bytes are on the service
// all that has to survive the reload is a path, which the draft below keeps.
async function addFiles (list, thumbs) {
  const el = thumbs || $('askThumbs')
  let skipped = 0
  const fresh = []
  for (const f of list) {
    if (!f) continue
    const zip = isZipFile(f)
    const text = !zip && isTextFile(f)
    if (!zip && !text && !/^image\/(png|jpeg|gif|webp)$/.test(f.type)) { skipped++; continue }
    if ((zip && f.size > maxZipBytes) || (text && f.size > maxTextBytes)) { skipped++; continue }
    if ((st.attach || []).length + fresh.length >= 10) { skipped++; continue }
    fresh.push(zip
      ? { blob: f, url: '', path: '', busy: true, kind: 'zip', name: f.name || 'zip' }
      : text
        ? { blob: f, url: '', path: '', busy: true, kind: 'text', name: f.name || 'text' }
        : { blob: f, url: URL.createObjectURL(f), path: '', busy: true })
  }
  // A photo library can hand back HEIC, which the service does not take. Saying
  // nothing left the picture simply missing with no reason given.
  if (skipped) toast(tr('แนบไม่ได้ ') + skipped + tr(' ไฟล์ — รับเฉพาะ PNG, JPEG, GIF, WebP, zip และไฟล์ข้อความ .md / .txt (ไม่เกิน 50 MB, ข้อความไม่เกิน 1 MB) รวมไม่เกิน 10 ไฟล์'), true)
  if (!fresh.length) return drawThumbs(el)
  st.attach = (st.attach || []).concat(fresh)
  drawThumbs(el)
  for (const a of fresh) {
    try {
      a.path = await uploadFile(a.blob, a.kind === 'zip' || a.kind === 'text', a.kind === 'text' ? textHint(a.name) : '')
    } catch (e) {
      const i = st.attach.indexOf(a)
      if (i >= 0) st.attach.splice(i, 1)
      if (a.url) URL.revokeObjectURL(a.url)
      toast(tr('อัปโหลดไม่สำเร็จ: ') + e.message, true)
    }
    a.busy = false
    drawThumbs(el)
    saveDraft()
  }
}

// What is in the composer, kept where a reload cannot reach it. Only the text
// and the uploaded paths are stored — never the image bytes.
const draftKey = 'aiagentDraft'
function saveDraft () {
  const text = $('askText') ? $('askText').value : ''
  const paths = (st.attach || []).map(a => a.path).filter(Boolean)
  // a folded paste is only a token in the box; without its text a reload
  // turned the draft into a message that says "[Pasted text #1 +40 lines]"
  const pastes = {}
  for (const tok in st.pastes || {}) if (text.includes(tok)) pastes[tok] = st.pastes[tok]
  try {
    if (!text && !paths.length) localStorage.removeItem(draftKey)
    else localStorage.setItem(draftKey, JSON.stringify({ text, paths, pastes, pasteSeq: st.pasteSeq || 0 }))
  } catch (e) { /* storage unavailable: the draft is simply not kept */ }
}
function clearDraft () { try { localStorage.removeItem(draftKey) } catch (e) { /* see above */ } }
function restoreDraft () {
  let d = null
  try { d = JSON.parse(localStorage.getItem(draftKey) || 'null') } catch (e) { d = null }
  if (!d) return
  if (d.text && $('askText') && !$('askText').value) {
    st.pastes = d.pastes || {}
    st.pasteSeq = d.pasteSeq || 0
    // a draft kept before pastes were: a token whose text is gone says nothing
    $('askText').value = d.text.replace(/\[Pasted text #\d+ \+\d+ lines\]/g, t => t in st.pastes ? t : '')
    growText()
  }
  for (const p of (d.paths || []).slice(0, 10)) {
    const a = { blob: null, url: '', path: p, busy: false }
    ;(st.attach = st.attach || []).push(a)
    // a stored zip is never served back, and there is nothing to preview
    if (isZipPath(p)) { a.kind = 'zip'; a.name = 'zip'; continue }
    if (isTextPath(p)) { a.kind = 'text'; a.name = 'text'; continue }
    loadUpload(p.split('/').pop()).then(u => { a.url = u; drawThumbs(st.thumbsEl || $('askThumbs')) }, () => {})
  }
  if (st.attach && st.attach.length) drawThumbs($('askThumbs'))
}
function growText () {
  const ta = $('askText')
  const keep = ta.scrollTop
  const atEnd = ta.selectionEnd >= ta.value.length - 1
  ta.style.height = 'auto'
  // While you are actually typing the box opens up to a few lines, so a command
  // long enough to be worth checking can be read before it is sent. It falls
  // back to the content height on blur.
  const floor = document.activeElement === ta ? 124 : 0
  ta.style.height = Math.min(240, Math.max(floor, ta.scrollHeight + 2)) + 'px'
  // The textarea is absolute and anchored to the bottom of a 44px wrapper, so
  // growing it used to send it up over the scene. Grow the wrapper with it:
  // the bar gets taller, the stage gets shorter, and nothing is covered.
  ta.parentElement.style.height = ta.style.height
  ta.scrollTop = atEnd ? ta.scrollHeight : keep
  const multi = ta.value.includes('\n') || ta.scrollHeight > 52
  ta.classList.toggle('multi', multi)
  const n = ta.value ? ta.value.split('\n').length : 0
  if (multi) ta.parentElement.dataset.lines = (n > 1 ? n + tr(' บรรทัด') : tr('ยาว')) + ' ↕'
  else delete ta.parentElement.dataset.lines
  // The bar just changed height, so the scene has less room than it had.
  // Refit it, or the board keeps its old scale and its bottom edge sits
  // under the composer.
  applyZoom()
}
// Typing mode: while the composer has focus the scene steps aside and the
// conversation takes the window. On an iPad the keyboard already covers half
// the screen, and what was left of it was a picture of a village with four
// lines of chat squeezed down the side.
function setTyping (on) {
  document.body.classList.toggle('typing', on)
  growText()
  requestAnimationFrame(applyZoom)
}
$('askText').addEventListener('focus', () => setTyping(true))
// Leaving the box does NOT end typing mode. It used to, and pressing on a
// message to drag-select it for copying took the focus, so the window shrank
// back under the pointer and the selection never happened. The box still
// settles to its content height; the ✕ (or changing view) brings the scene back.
$('askText').addEventListener('blur', () => setTimeout(growText, 150))
$('typingClose').addEventListener('click', () => {
  $('askText').blur()
  setTyping(false)
})
$('askText').addEventListener('input', () => { growText(); saveDraft() })
$('askText').addEventListener('keydown', e => {
  pasteBlockKey(e, $('askText'))
  if (e.defaultPrevented) return
  if (e.key === 'Tab' && !e.shiftKey && (st.suggest || []).length && composerSession()) {
    const v = st.suggest[0]
    const cur = $('askText').value
    if (!cur.trim() || v.startsWith(cur)) { e.preventDefault(); useSuggest(v); return }
  }
  // a held-down Enter repeats; only the first press sends
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (!e.repeat) $('ask').requestSubmit() }
})
$('askText').addEventListener('paste', e => {
  const files = [...(e.clipboardData ? e.clipboardData.items : [])].filter(i => i.kind === 'file').map(i => i.getAsFile())
  if (files.length) { e.preventDefault(); addFiles(files); return }
  foldPaste(e, $('askText'))
})

// foldPaste: long pasted text (3 lines or more, or over 200 characters)
// collapses into a chip-like token, as in the CLI; the full text is put back
// when the message is sent (expandPastes). A short paste stays plain text.
function foldPaste (e, ta) {
  if (e.defaultPrevented) return
  const text = e.clipboardData ? e.clipboardData.getData('text/plain') : ''
  const lines = text.split('\n').length
  if (lines < 3 && text.length <= 200) return
  e.preventDefault()
  st.pastes = st.pastes || {}
  st.pasteSeq = (st.pasteSeq || 0) + 1
  const tok = '[Pasted text #' + st.pasteSeq + ' +' + lines + ' lines]'
  st.pastes[tok] = text
  editBox(ta, ta.selectionStart, ta.selectionEnd, tok)
}

// editBox puts text in place of start..end through the browser's own editing,
// so Ctrl+Z undoes it and the box's input handlers run; setRangeText only
// where execCommand is not there.
function editBox (ta, start, end, text) {
  ta.focus()
  ta.setSelectionRange(start, end)
  const done = document.execCommand && document.execCommand(text ? 'insertText' : 'delete', false, text)
  if (!done) {
    ta.setRangeText(text, start, end, 'end')
    ta.dispatchEvent(new Event('input', { bubbles: true }))
  }
}

// pasteBlockKey: a folded paste is one block. Backspace or Delete that would
// take one character of its token, or a selection that cuts into it, takes
// the whole token (owner, 2026-12-08); a cut token was no longer expanded and
// reached the agent as broken text. Text that only looks like a token, never
// pasted here, is left to the browser.
function pasteBlockKey (e, ta) {
  if ((e.key !== 'Backspace' && e.key !== 'Delete') || e.isComposing) return
  let start = ta.selectionStart
  let end = ta.selectionEnd
  const caret = start === end
  let hit = false
  for (const m of ta.value.matchAll(/\[Pasted text #\d+ \+\d+ lines\]/g)) {
    if (!(m[0] in (st.pastes || {}))) continue
    const a = m.index
    const b = a + m[0].length
    const touches = caret
      ? (e.key === 'Backspace' ? ta.selectionStart > a && ta.selectionStart <= b : ta.selectionStart >= a && ta.selectionStart < b)
      : ta.selectionStart < b && ta.selectionEnd > a
    if (touches) { start = Math.min(start, a); end = Math.max(end, b); hit = true }
  }
  if (!hit) return
  e.preventDefault()
  editBox(ta, start, end, '')
}

// expandPastes swaps collapsed paste tokens back to their text
function expandPastes (text) {
  for (const tok in st.pastes || {}) text = text.split(tok).join(st.pastes[tok])
  return text
}
// clearPastes forgets the pasted texts whose token is in text
function clearPastes (text) {
  for (const tok in st.pastes || {}) if (text.includes(tok)) delete st.pastes[tok]
}
$('askClip').addEventListener('click', () => $('askFile').click())
$('askFile').addEventListener('change', () => { addFiles($('askFile').files); $('askFile').value = '' })
$('ask').addEventListener('dragover', e => { e.preventDefault(); $('ask').classList.add('drop') })
$('ask').addEventListener('dragleave', () => $('ask').classList.remove('drop'))
$('ask').addEventListener('drop', e => { e.preventDefault(); $('ask').classList.remove('drop'); addFiles(e.dataTransfer.files) })

function fitLightbox () {
  const img = $('lightboxImg')
  if (!img.naturalWidth) return
  const k = Math.min(innerWidth * 0.92 / img.naturalWidth, innerHeight * 0.88 / img.naturalHeight)
  img.style.width = Math.round(img.naturalWidth * k) + 'px'
  img.style.height = Math.round(img.naturalHeight * k) + 'px'
}
$('lightboxImg').addEventListener('load', fitLightbox)
addEventListener('resize', () => { if ($('lightbox').open) fitLightbox() })
function openLightbox (src) {
  $('lightboxImg').src = src
  $('lightboxImg').hidden = false
  $('lightbox').showModal()
}
$('lightbox').addEventListener('click', e => { if (e.target === $('lightbox') || e.target === $('lightboxImg')) $('lightbox').close() })

function doAnswer (run, answer) {
  answer = (answer || '').trim()
  if (!answer) return
  return onceFor('run:' + run.id, async () => {
    if (!await confirmBox(tr('ตอบ ') + run.id, tr('คำตอบจะถูกพิมพ์เข้า agent ใน ') + run.tmuxSession, answer, tr('ส่งคำตอบ'))) return
    await act('/runs/' + encodeURIComponent(run.id) + '/answer', { answer, sendId: newSendId() }, () => tr('ส่งคำตอบให้ ') + run.id + tr(' แล้ว'))
  })
}

async function doStop (sess) {
  const short = sess.sessionId.slice(0, 8)
  const how = sess.stopVia === 'claudeStop'
    ? tr('จะรัน claude stop ') + short + tr(' — หยุด background session นี้ บทสนทนายังเก็บไว้ เปิดต่อได้ด้วย claude attach ') + short
    : tr('จะรัน agcmd restart ') + sess.dispatchVia + tr(' — ส่ง Escape ขัดงานรอบนี้ โปรแกรม agent ยังเปิดอยู่และสั่งต่อได้')
  if (!await confirmBox(tr('หยุด ') + sess.displayName + '?', how, sess.title || '', tr('หยุด agent'))) return
  act('/sessions/' + encodeURIComponent(sess.sessionId) + '/stop', null, r => tr('หยุด ') + sess.displayName + tr(' แล้ว (') + (r.via || '') + ')')
}

// resumeToSend: the composer's Resume for a session a message does not wake.
// No confirm box: the button says what it does. act() shows the server's reason
// if the resume fails; once the session runs, the composer takes the work.
async function resumeToSend (sess) {
  if (st.resuming === sess.sessionId) return
  st.resuming = sess.sessionId
  updateComposerHint()
  const ok = await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/resume', null, r => (r.state === 'running' ? tr('ทำงานอยู่แล้ว') : tr('เปิดต่อแล้ว')) + ' · ' + sess.displayName + tr(' — พิมพ์งานได้เลย'))
  const done = () => { if (st.resuming === sess.sessionId) { st.resuming = ''; updateComposerHint() } }
  if (!ok) return done()
  // the daemon lists the session a few seconds later; poll() redraws then
  setTimeout(done, 30000)
}

async function doResume (sess) {
  if (!await confirmBox(tr('เปิดต่อ') + ' ' + sess.displayName + '?', tr('จะเปิดบทสนทนานี้ต่อด้วย claude --resume ในโฟลเดอร์เดิม โดยไม่พิมพ์ข้อความใดเข้าไป'), sess.cwd || '', tr('เปิดต่อ'))) return
  act('/sessions/' + encodeURIComponent(sess.sessionId) + '/resume', null, r => (r.state === 'running' ? tr('ทำงานอยู่แล้ว') : tr('เปิดต่อแล้ว')) + ' · ' + sess.displayName)
}

function doRestart (sess) {
  return onceFor('restart:' + sess.sessionId, async () => {
    if (!await confirmBox(tr('เริ่มใหม่ด้วยเวอร์ชันใหม่') + ' · ' + sess.displayName, tr('จะหยุดแล้วเปิดบทสนทนาเดิมต่อด้วย Claude Code เวอร์ชันใหม่ คุยต่อจากจุดเดิมได้ งานเบื้องหลังที่ค้างอยู่จะถูกหยุด'), sess.cwd || '', tr('เริ่มใหม่'))) return
    await act('/sessions/' + encodeURIComponent(sess.sessionId) + '/restart', null, () => tr('เริ่มใหม่แล้ว') + ' · ' + sess.displayName)
  })
}

async function doRunStatus (run, action) {
  const label = action === 'approve' ? tr('อนุมัติ') : tr('ยกเลิก')
  if (!await confirmBox(label + ' ' + run.id, tr('เปลี่ยนสถานะงานใน agcmd เป็น ') + (action === 'approve' ? 'READY' : 'ABORTED') + tr(' (ไม่ปิด process ของ agent)'), run.task.slice(0, 300), label)) return
  act('/runs/' + encodeURIComponent(run.id) + '/' + action, null, () => label + ' ' + run.id + tr(' แล้ว'))
}

// ---------- login / views ----------
function showLogin (msg) {
  clearTimeout(st.timer)
  stopEvents()
  resetRelayTest() // a login screen means no signed-in user: the relay client and its token go too (sign-out, a refused token)
  { const pd = $('connectDlg'); if (pd.open) pd.close() } // no pairing code or link stays on screen behind the sign-in
  const d = $('login')
  $('loginErr').textContent = msg || ''
  const petals = $('loginPetals')
  if (!petals.childElementCount) {
    for (let i = 0; i < 14; i++) {
      const p = h('i')
      p.style.left = Math.round(i * 7 + 3) + '%'
      p.style.animationDelay = (i * 0.9).toFixed(1) + 's'
      p.style.animationDuration = (10 + (i % 5) * 1.6).toFixed(1) + 's'
      petals.append(p)
    }
  }
  if (!d.open) {
    d.showModal()
    // the token form is the default; a QR is made only when asked for
    $('loginQR').hidden = true
    $('loginQRAsk').hidden = false
  }
  $('loginToken').focus()
}
function signIn (t) {
  st.loginQRSeq = (st.loginQRSeq || 0) + 1 // any QR still polling stops
  clearTimeout(st.loginQRTimer)
  st.token = t
  safeSet(roleKey, '')
  showMenu('')
  safeSet(tokenKey, t, $('loginRemember') && $('loginRemember').checked)
  $('loginToken').value = ''
  $('login').close()
  poll()
}
$('loginQRAsk').addEventListener('click', () => {
  $('loginQRAsk').hidden = true
  startLoginQR()
})
$('loginForm').addEventListener('submit', e => {
  e.preventDefault()
  const t = $('loginToken').value.trim()
  if (!t) return
  signIn(t)
})
// QR login (loginqr.go): the page asks for a one-time request, shows its QR,
// and polls with the nonce the server gave it. The nonce lives only in this
// closure: never in the QR, the URL or storage, so a photo of the QR cannot
// collect the token. The request lasts two minutes and opens once.
async function startLoginQR () {
  clearTimeout(st.loginQRTimer)
  const seq = st.loginQRSeq = (st.loginQRSeq || 0) + 1
  const box = $('loginQR')
  const img = $('loginQRImg')
  const left = $('loginQRLeft')
  const again = $('loginQRNew')
  let r
  try {
    const res = await fetch('/aiagent/login-qr', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ origin: location.origin }), cache: 'no-store' })
    const body = await res.json().catch(() => null)
    if (!res.ok || !body || body.code !== 'SUCCESS') throw new Error('login-qr ' + res.status)
    r = body.details
  } catch (e) {
    // no QR on this address (plain http, an older server, too many asks): the token form still works
    if (seq === st.loginQRSeq) box.hidden = true
    return
  }
  if (seq !== st.loginQRSeq || !$('login').open) return
  // never count past two minutes, even if this computer's clock runs behind
  const ends = Math.min(Date.parse(r.expiresAt), Date.now() + 2 * 60 * 1000)
  const over = text => {
    img.classList.add('expired')
    left.textContent = text
    again.hidden = false
  }
  img.src = r.qr
  img.classList.remove('expired')
  again.hidden = true
  box.hidden = false
  const step = async () => {
    if (seq !== st.loginQRSeq || !$('login').open) return
    const sec = Math.max(0, Math.round((ends - Date.now()) / 1000))
    if (!sec) { over(tr('QR นี้หมดอายุแล้ว กด QR ใหม่')); return }
    left.textContent = tr('ใช้ได้อีก ') + Math.floor(sec / 60) + ':' + String(sec % 60).padStart(2, '0')
    let res = null
    let body = null
    try {
      res = await fetch('/aiagent/login-qr/' + encodeURIComponent(r.id), { headers: { 'X-Aiagent-Login-Nonce': r.nonce }, cache: 'no-store' })
      body = await res.json().catch(() => null)
    } catch (e) { res = null }
    if (seq !== st.loginQRSeq || !$('login').open) return
    const d = body && body.details
    if (res && res.ok && d && d.status === 'approved' && d.token) { signIn(d.token); return }
    if (res && res.status === 404) { over(tr('QR นี้ใช้ไม่ได้แล้ว กด QR ใหม่')); return }
    st.loginQRTimer = setTimeout(step, 2000)
  }
  step()
}
$('loginQRNew').addEventListener('click', () => startLoginQR())
$('login').addEventListener('cancel', e => e.preventDefault())
// One row per view: its nav button, the name kept in localStorage, its pane.
// web/assets_test.go checks every row against index.html.
const views = [
  ['viewMap', 'map', 'village'],
  ['viewList', 'list', 'list'],
  ['viewPM', 'pm', 'pm'],
  ['viewTasks', 'tasks', 'tasks'],
  ['viewDash', 'dash', 'dash'],
  ['viewReview', 'review', 'review']
]
function setView (view) {
  st.view = view
  for (const [id, v, pane] of views) {
    $(id).classList.toggle('on', view === v)
    $(id).setAttribute('aria-pressed', String(view === v))
    // the village is not hidden but switched off, so it keeps its size
    if (v !== 'map') $(pane).hidden = view !== v
  }
  $('village').classList.toggle('off', view !== 'map')
  $('sceneTools').hidden = view !== 'map'
  // The stage carries the time-of-day sky and the village heading. Neither
  // belongs behind a table, so the list and task views say so on the body
  // and the stylesheet turns them off from there.
  document.body.classList.toggle('listView', view !== 'map')
  // The PM and review pages bring their own side column, so the detail panel
  // steps aside and the page gets the whole width.
  document.body.classList.toggle('fullView', view === 'pm' || view === 'review' || view === 'dash')
  if (view === 'pm') {
    // The composer follows the page: here it talks to the PM, not to whoever
    // was selected in the village.
    stopFollow()
    st.sel = null
    st.chat = null
    st.inspKey = ''
    st.blockReason = ''
    st.target = 'pm'
    st.pmStick = true
  }
  if (st.snap) render()
}
$('stageBack').addEventListener('click', () => goBack())

// On a phone the village opens as the list, not the map. The board is 2060px
// wide and lands near 19% on a 390px screen — a picture of a village rather
// than something you can read. The map is still one tap away; this only
// chooses what you land on, and only the first time, so a deliberate switch
// sticks.
// The list is home on every screen now; the map is one tap away. A deliberate
// switch still sticks, so someone who picks the map keeps landing on it.
try {
  const saved = localStorage.getItem('aiagentView')
  const role = st.token ? safeGet(roleKey) : ''
  showMenu(role)
  const adminOnly = saved === 'pm' || saved === 'tasks'
  setView(views.some(row => row[1] === saved) && (role === 'admin' || !adminOnly) ? saved : 'list')
} catch (e) { setView('list') }
for (const [id, v] of views) $(id).addEventListener('click', () => goView(v))
// ----- follow the selected agent from room to room -----
function followActor () {
  const id = st.follow
  if (!id) return null
  const sess = allSessions().find(x => x.sessionId === id.split(':')[0])
  if (!sess || !sess.live) return null
  const a = actorsFor().find(x => x.id === id)
  return a ? Object.assign({ house: HOUSE }, a) : null
}
function stopFollow () {
  st.follow = null
  clearTimeout(st.followTimer)
  st.followTimer = null
  $('followChip').hidden = true
}
function followTick () {
  const chip = $('followChip')
  const a = followActor()
  if (!a || st.view !== 'map' || !rooms2[a.room]) { chip.hidden = true; return }
  chip.hidden = false
  chip.textContent = tr('📍 ติดตาม ') + (a.name.length > 22 ? a.name.slice(0, 21) + '…' : a.name) + ' · ' + (roomTitle[a.room] || '') + '  ✕'
  if (st.house === a.house && st.roomFocus === a.room) { clearTimeout(st.followTimer); st.followTimer = null; return }
  if (st.followTimer) return
  // first visit jumps straight in; later moves wait so the walk out is seen
  const delay = st.house === a.house && st.roomFocus ? 1400 : 0
  st.followTimer = setTimeout(() => {
    st.followTimer = null
    const b = followActor()
    if (!b || !rooms2[b.room]) return
    st.house = b.house
    openRoom(b.room, true)
  }, delay)
}
$('followChip').addEventListener('click', stopFollow)

function goBack () {
  stopFollow()
  if (st.roomFocus) st.roomFocus = null
  else st.house = null
  st.drawn = ''
  render()
}
$('zoomIn').addEventListener('click', () => { st.zoom = Math.min(3, zoomLevel() + 0.2); applyZoom() })
$('zoomOut').addEventListener('click', () => { st.zoom = Math.max(0.6, zoomLevel() - 0.2); applyZoom() })
$('fullBtn').addEventListener('click', () => {
  // The body, not the stage: fullscreening the stage alone left the composer
  // outside it, so there was no way to answer without leaving fullscreen
  // first. The header hides itself in fullscreen (see styles.css) so the
  // scene still gets nearly all of the extra room.
  try {
    if (document.fullscreenElement) document.exitFullscreen()
    else document.body.requestFullscreen()
  } catch (e) { /* fullscreen not allowed */ }
})
window.addEventListener('resize', () => applyZoom())
try { const ro = new ResizeObserver(() => applyZoom()); ro.observe($('village')); ro.observe(document.querySelector('.stageHead')) } catch (e) { /* older browser: window resize only */ }
// The panel element itself lives in the sheet while it is open, so it has to
// be put back when the sheet closes — including on Esc and on the backdrop.
$('panelPop').addEventListener('close', closePanelSheet)
document.addEventListener('fullscreenchange', () => setTimeout(applyZoom, 50))
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape' || document.querySelector('dialog[open]')) return
  if (st.sel) back()
  else if (st.house) goBack()
})
setInterval(renderConn, 2000)
// a standalone app on iOS can be reloaded out from under the composer
restoreDraft()
poll()

// ---------- markdown ----------
//
// Agents write markdown; the terminal renders it and the web used to show the
// raw characters. This turns it into DOM nodes.
//
// Built with createElement/createTextNode only — never innerHTML. The text is
// written by an agent, which may be relaying something it read on the
// internet, so it is untrusted input; building nodes means a stray "<script>"
// is characters on the screen and can never be anything else. It also keeps
// the strict CSP intact.

const MD_LINK = /\[([^\]\n]+)\]\(([^)\s]+)\)/g
const MD_CODE = /`([^`\n]+)`/g
const MD_BOLD = /\*\*([^*\n]+)\*\*/g
const MD_ITAL = /(^|[\s(])[*_]([^*_\n]+)[*_](?=[\s).,!?:;]|$)/g
const MD_STRIKE = /~~([^~\n]+)~~/g

// A private-use character as the placeholder: it cannot occur in text an
// agent writes, so a message containing the literal digits of a slot index
// can never be mistaken for one.
const MD_SLOT = '\uE000'

// mdInline renders one line's inline marks into a fragment.
function mdInline (text) {
  const frag = document.createDocumentFragment()
  const slots = []
  const hold = node => {
    slots.push(node)
    return MD_SLOT + (slots.length - 1) + MD_SLOT
  }
  // Code spans come out first and go back as nodes, so markers inside them —
  // a ** in a shell command, say — are never treated as formatting.
  let s = String(text).replace(MD_CODE, (_, code) => hold(h('code', null, code)))
  s = s.replace(MD_LINK, (whole, label, url) =>
    // Only real web links become links. Anything else (javascript:, data:, a
    // bare path) stays as the characters the agent wrote.
    /^https?:\/\//i.test(url) ? hold(h('a', { href: url, target: '_blank', rel: 'noopener noreferrer' }, label)) : whole)
  s = s.replace(MD_BOLD, (_, t) => hold(h('strong', null, t)))
  s = s.replace(MD_STRIKE, (_, t) => hold(h('del', null, t)))
  s = s.replace(MD_ITAL, (_, lead, t) => lead + hold(h('em', null, t)))

  for (const piece of s.split(MD_SLOT)) {
    if (piece === '') continue
    if (/^\d+$/.test(piece) && slots[Number(piece)]) frag.append(slots[Number(piece)])
    else frag.append(document.createTextNode(piece))
  }
  return frag
}

function mdTableRow (line) {
  return line.replace(/^\s*\|/, '').replace(/\|\s*$/, '').split('|').map(c => c.trim())
}

// renderMd turns markdown into a fragment of block elements.
function renderMd (text) {
  const frag = document.createDocumentFragment()
  const lines = String(text == null ? '' : text).replace(/\r\n/g, '\n').split('\n')
  let i = 0
  let para = []
  const flush = () => {
    if (!para.length) return
    const p = h('p', { class: 'mdP' })
    para.forEach((l, n) => { if (n) p.append(h('br')); p.append(mdInline(l)) })
    frag.append(p)
    para = []
  }

  while (i < lines.length) {
    const line = lines[i]

    // Fenced code is kept verbatim: no inline parsing inside, because the
    // whole point of a code block is that the characters are the content.
    const fence = /^\s*```(\S*)\s*$/.exec(line)
    if (fence) {
      flush()
      const lang = fence[1]
      const body = []
      i++
      while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) body.push(lines[i++])
      i++ // closing fence
      const pre = h('pre', { class: 'mdPre' }, h('code', null, body.join('\n')))
      if (lang) pre.setAttribute('data-lang', lang)
      frag.append(pre)
      continue
    }

    if (/^\s*(---+|\*\*\*+|___+)\s*$/.test(line)) { flush(); frag.append(h('hr', { class: 'mdHr' })); i++; continue }

    const head = /^(#{1,6})\s+(.*)$/.exec(line)
    if (head) {
      flush()
      // Never above h3: these land inside a side panel, and an agent's "#"
      // should not outrank the panel's own heading.
      const tag = 'h' + Math.min(6, head[1].length + 2)
      frag.append(h(tag, { class: 'mdH' }, mdInline(head[2])))
      i++
      continue
    }

    // Table: a header row followed by a |---|---| separator.
    if (/^\s*\|.*\|\s*$/.test(line) && i + 1 < lines.length && /^\s*\|[\s:|-]+\|\s*$/.test(lines[i + 1])) {
      flush()
      const table = h('table', { class: 'mdTable' })
      table.append(h('thead', null, h('tr', null, ...mdTableRow(line).map(c => h('th', null, mdInline(c))))))
      i += 2
      const tbody = h('tbody')
      while (i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i])) {
        tbody.append(h('tr', null, ...mdTableRow(lines[i]).map(c => h('td', null, mdInline(c)))))
        i++
      }
      table.append(tbody)
      frag.append(table)
      continue
    }

    const bullet = /^\s*[-*+]\s+(.*)$/.exec(line)
    const numbered = /^\s*\d+[.)]\s+(.*)$/.exec(line)
    if (bullet || numbered) {
      flush()
      const ordered = !!numbered
      const list = h(ordered ? 'ol' : 'ul', { class: 'mdList' })
      while (i < lines.length) {
        const m = ordered ? /^\s*\d+[.)]\s+(.*)$/.exec(lines[i]) : /^\s*[-*+]\s+(.*)$/.exec(lines[i])
        if (!m) break
        list.append(h('li', null, mdInline(m[1])))
        i++
      }
      frag.append(list)
      continue
    }

    const quote = /^\s*>\s?(.*)$/.exec(line)
    if (quote) {
      flush()
      const box = h('blockquote', { class: 'mdQuote' })
      while (i < lines.length) {
        const m = /^\s*>\s?(.*)$/.exec(lines[i])
        if (!m) break
        if (box.childNodes.length) box.append(h('br'))
        box.append(mdInline(m[1]))
        i++
      }
      frag.append(box)
      continue
    }

    if (line.trim() === '') { flush(); i++; continue }
    para.push(line)
    i++
  }
  flush()
  return frag
}

// mdBody is the element a message's text goes in.
function mdBody (text, cls) {
  const box = h('div', { class: 'md' + (cls ? ' ' + cls : '') })
  box.append(renderMd(text))
  return box
}

// ---------- reading room: bigger, wider, resizable ----------
//
// Agent output is long. The terminal gives it the whole width; the web used to
// give it a fixed 380px column and a small dialog. These let the reader take
// the space the text needs: a full-screen toggle and a drag corner on every
// dialog, a drag edge on the side panel, and a way to throw the panel up as a
// full-size sheet.
//
// Sizes are remembered in localStorage, per browser, because a reading width
// is a preference and re-dragging it on every visit is the annoyance this is
// meant to remove.

const UI_PREF = 'aiagentUi'

function uiPrefs () {
  try { return JSON.parse(localStorage.getItem(UI_PREF) || '{}') } catch (e) { return {} }
}
function uiPref (key, value) {
  const p = uiPrefs()
  if (value === undefined) return p[key]
  p[key] = value
  try { localStorage.setItem(UI_PREF, JSON.stringify(p)) } catch (e) { /* private mode: live without it */ }
}

// enhanceDialogs adds a full-screen toggle to every dialog that has a header.
// Done once, in JS, rather than repeated in the markup, so a new dialog gets
// it for free.
function enhanceDialogs () {
  for (const dlg of document.querySelectorAll('dialog.screenPop')) {
    const head = dlg.querySelector('.spHead')
    if (!head || head.querySelector('.fullToggle')) continue
    const btn = h('button', {
      type: 'button',
      class: 'ghost fullToggle',
      'aria-pressed': 'false',
      title: tr('เต็มจอ (F)'),
      'aria-label': tr('สลับเต็มจอ'),
      onclick: () => toggleDialogFull(dlg)
    }, '⤢')
    head.insertBefore(btn, head.querySelector('form'))
    if (uiPref('dlgFull')) toggleDialogFull(dlg, true)
  }
}

function toggleDialogFull (dlg, force) {
  const on = force === undefined ? !dlg.classList.contains('full') : force
  dlg.classList.toggle('full', on)
  const btn = dlg.querySelector('.fullToggle')
  if (btn) {
    btn.setAttribute('aria-pressed', String(on))
    btn.textContent = on ? '⤡' : '⤢'
  }
  // A size dragged by hand would otherwise fight the full-screen rule.
  if (on) { dlg.style.width = ''; dlg.style.height = '' }
  uiPref('dlgFull', on)
}

// F toggles full screen while a dialog is open — but never while the operator
// is typing, or "f" would stop reaching the message box.
document.addEventListener('keydown', e => {
  if (e.key !== 'f' && e.key !== 'F') return
  if (e.metaKey || e.ctrlKey || e.altKey) return
  const t = e.target
  if (t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.isContentEditable)) return
  const open = document.querySelector('dialog.screenPop[open]')
  if (!open) return
  e.preventDefault()
  toggleDialogFull(open)
})

// ---------- side panel width ----------

const INSP_MIN = 320
const INSP_MAX_FRAC = 0.8

function applyInspWidth (px) {
  const max = Math.round(window.innerWidth * INSP_MAX_FRAC)
  const w = Math.max(INSP_MIN, Math.min(max, Math.round(px)))
  document.documentElement.style.setProperty('--inspW', w + 'px')
  return w
}

function initPanelResize () {
  const main = document.querySelector('.main')
  if (!main || main.querySelector('.panelGrip')) return
  const saved = uiPref('inspW')
  if (saved) applyInspWidth(saved)

  const grip = h('div', {
    class: 'panelGrip',
    role: 'separator',
    'aria-orientation': 'vertical',
    'aria-label': tr('ลากเพื่อปรับความกว้างแผงขวา'),
    tabindex: 0,
    title: tr('ลากเพื่อปรับความกว้าง · ดับเบิลคลิกเพื่อรีเซ็ต')
  })

  let dragging = false
  const widthFrom = clientX => window.innerWidth - clientX

  grip.addEventListener('pointerdown', e => {
    dragging = true
    grip.setPointerCapture(e.pointerId)
    document.body.classList.add('resizing')
    e.preventDefault()
  })
  grip.addEventListener('pointermove', e => {
    if (!dragging) return
    applyInspWidth(widthFrom(e.clientX))
  })
  const stop = e => {
    if (!dragging) return
    dragging = false
    document.body.classList.remove('resizing')
    try { grip.releasePointerCapture(e.pointerId) } catch (err) { /* already gone */ }
    uiPref('inspW', applyInspWidth(widthFrom(e.clientX)))
  }
  grip.addEventListener('pointerup', stop)
  grip.addEventListener('pointercancel', stop)
  grip.addEventListener('dblclick', () => { uiPref('inspW', applyInspWidth(380)) })
  // Keyboard: the same control, for anyone not using a pointer.
  grip.addEventListener('keydown', e => {
    const step = e.shiftKey ? 48 : 16
    const cur = parseInt(getComputedStyle(document.documentElement).getPropertyValue('--inspW')) || 380
    if (e.key === 'ArrowLeft') uiPref('inspW', applyInspWidth(cur + step))
    else if (e.key === 'ArrowRight') uiPref('inspW', applyInspWidth(cur - step))
    else return
    e.preventDefault()
  })
  main.append(grip)
}

// ---------- panel as a sheet ----------
//
// Moves the live panel element into a dialog rather than copying its contents,
// so everything inside keeps working: the chat keeps updating, buttons keep
// their handlers, and no state is duplicated.

function openPanelSheet () {
  const dlg = $('panelPop')
  const insp = $('insp')
  if (!dlg || !insp) return
  const body = $('panelPopBody')
  body.replaceChildren(insp)
  insp.classList.add('inSheet')
  dlg.showModal()
}

function closePanelSheet () {
  const insp = $('insp')
  const main = document.querySelector('.main')
  if (!insp || !main || !insp.classList.contains('inSheet')) return
  insp.classList.remove('inSheet')
  main.append(insp)
}

// renameSession renames in the CLI when it can reach the session, and keeps a
// local alias only when it cannot. There is no `claude rename` on the command
// line, so /rename typed into the session is the only way the two can agree —
// an alias always disagrees with one side or the other. Either way an empty
// answer clears the alias and shows the CLI's own name again.
async function renameSession (sess) {
  const current = sess.displayName || ''
  const next = window.prompt(
    tr('ตั้งชื่อ session นี้\n') +
    tr('ถ้า agent รับข้อความจากเว็บได้ จะส่ง /rename เข้าไปให้ ชื่อใน CLI เปลี่ยนตามด้วย\n') +
    tr('เว้นว่างเพื่อกลับไปใช้ชื่อเดิม'),
    current)
  if (next === null) return
  try {
    const r = await api('/sessions/' + encodeURIComponent(sess.sessionId) + '/name', { method: 'POST', body: { name: next } })
    st.inspKey = ''
    await poll()
    // Say which of the two happened. Saying nothing is what made the old
    // behaviour confusing: the name changed on screen and nowhere else.
    // cliPending: the session is not running (or is busy), and the server
    // types /rename in once it is back and idle.
    if (next.trim()) {
      toast(r && r.syncedToCli
        ? tr('เปลี่ยนชื่อใน Claude Code ด้วยแล้ว — ถ้า agent กำลังทำงานอยู่ จะมีผลเมื่อรอบนี้จบ')
        : r && r.cliPending
          ? tr('บันทึกชื่อในเว็บแล้ว — จะเปลี่ยนชื่อใน Claude Code ให้เมื่อ session กลับมาทำงานและว่าง')
          : tr('เปลี่ยนเฉพาะในเว็บ — ส่งเข้า CLI ไม่ได้ (agent รับข้อความจากเว็บไม่ได้)'))
    }
  } catch (e) {
    if (e.message !== 'auth') toast(tr('เปลี่ยนชื่อไม่ได้: ') + e.message)
  }
}

// ---------- tasks: the PM's board ----------
// Everything here reads /api/tasks and acts through the user's own moves.
// Nothing shows a percentage: a task is in a state, on an attempt, with the
// evidence the orchestrator recorded — never an invented progress figure.
const taskStatusLabel = {
  queued: tr('รอคิว'),
  ready: tr('พร้อมเริ่ม'),
  running: tr('กำลังทำ'),
  verifying: tr('กำลังตรวจ'),
  awaitingReview: tr('รอคุณตรวจ'),
  completed: tr('เสร็จแล้ว'),
  blocked: tr('ติดขัด'),
  failed: tr('ล้มเหลว'),
  cancelled: tr('ยกเลิก')
}
const attemptLabel = {
  starting: tr('กำลังส่ง'),
  running: tr('agent ได้รับงานแล้ว'),
  unknown: tr('ไม่ทราบว่า agent ได้รับหรือยัง'),
  reported: tr('agent รายงานว่าเสร็จ'),
  failed: tr('ล้มเหลว'),
  cancelled: tr('ยกเลิก'),
  orphaned: tr('ขาดการติดต่อ')
}
const actorLabel = { user: tr('คุณ'), orchestrator: tr('ระบบ'), pm: 'PM', worker: 'agent' }
const boardCols = ['queued', 'ready', 'running', 'verifying', 'awaitingReview', 'completed']
const laneStatuses = ['blocked', 'failed', 'cancelled']
let tasksSeq = 0

// stalledAttempt is the running task's attempt once its lease has run out.
// The orchestrator renews the lease while the agent's transcript moves and
// requeues nothing by itself, so a session stopped from a terminal leaves its
// task "running" for good: this is what tells it from a task being worked on.
function stalledAttempt (t) {
  const a = t.attempts[t.attempts.length - 1]
  if (t.status !== 'running' || !a || !a.leaseExpiresAt) return null
  return new Date(a.leaseExpiresAt).getTime() < Date.now() ? a : null
}

// quietLine says only what is known. With a session, its transcript stopped
// moving then. An attempt confirmed by hand names no session, so nothing
// watches it and its lease runs out while the agent may be hard at work.
function quietLine (a) {
  if (!a.sessionId) return tr('ไม่รู้ว่า agent ยังทำอยู่หรือไม่ — งานนี้ไม่ได้ผูกกับ session')
  return tr('agent เงียบตั้งแต่ ') + ago(a.heartbeatAt) + tr(' — อาจหยุดไปแล้ว')
}

// ---------- Dashboard ----------
// One page from GET /dashboard: tokens, sessions, commands by channel and
// reviews over 1, 7 or 30 days, then one row per session. The admin sees every
// session and the task records; a user token sees its own sessions (the server
// cuts it). A number nobody measured reads Unknown; nothing is estimated.
const briefStatusLabel = {
  assigned: tr('มอบหมายแล้ว'),
  running: tr('กำลังทำ'),
  reportedDone: tr('รายงานว่าเสร็จ'),
  evidenceVerified: tr('หลักฐานผ่านแล้ว'),
  humanAccepted: tr('คุณรับงานแล้ว'),
  delivered: tr('ส่งมอบแล้ว'),
  blocked: tr('ติดขัด'),
  failed: tr('ไม่สำเร็จ'),
  needsChanges: tr('ต้องแก้'),
  rejected: tr('ไม่รับงาน'),
  cancelled: tr('ยกเลิก')
}
const briefNextLabel = {
  verify: tr('ตรวจหลักฐานของงานนี้'),
  accept: tr('รับงานหรือขอให้แก้'),
  unblock: tr('แก้สิ่งที่ติดขัด หรือยกเลิก'),
  retry: tr('ลองใหม่หรือยกเลิก'),
  rework: tr('รอแก้ตามที่ขอ')
}
const dashCache = { days: 7, at: 0, data: null, error: false, loading: 0 }

function loadDash (force) {
  const days = dashCache.days
  if (dashCache.loading === days || (!force && dashCache.at && dashCache.data && dashCache.data.days === days && Date.now() - dashCache.at < 30000)) return dashCache
  dashCache.loading = days
  api('/dashboard?days=' + days).then(
    d => { if (dashCache.days === days) { dashCache.data = d; dashCache.error = false } },
    e => { if (dashCache.days === days && (!e || e.message !== 'auth')) dashCache.error = true }
  ).then(() => {
    if (dashCache.loading === days) dashCache.loading = 0
    dashCache.at = Date.now()
    if (st.view === 'dash') render()
  })
  return dashCache
}

function setDashDays (n) {
  if (dashCache.days === n) return
  dashCache.days = n
  dashCache.data = null
  dashCache.error = false
  loadDash(true)
  render()
}

function renderDash () {
  const entry = loadDash(false)
  const d = entry.data && entry.data.days === entry.days ? entry.data : null
  patch($('dash'),
    h('div', { class: 'dashHead' },
      h('h2', null, 'Dashboard', h('span', { class: 'dashSub' }, ' | ' + tr('ภาพรวมการใช้งานทีม Agent'))),
      h('div', { class: 'dashRange', role: 'group', 'aria-label': tr('ช่วงเวลา') },
        [1, 7, 30].map(n => h('button', { type: 'button', class: n === entry.days ? 'on' : null, 'aria-pressed': String(n === entry.days), onclick: () => setDashDays(n) }, tr(n + ' วัน'))),
        h('button', { type: 'button', class: 'ghost', onclick: () => { loadDash(true); render() } }, tr('รีเฟรช')))),
    ...(d ? dashBody(d) : [h('p', { class: 'note' }, entry.error ? tr('โหลดไม่สำเร็จ') : tr('กำลังโหลด…'))]))
}

// dashSum: the commands of one channel map, every channel added
function dashSum (m) { let n = 0; for (const k in (m || {})) n += Number(m[k]) || 0; return n }

// dashPct: a whole-number share, or '' when there is nothing to share
function dashPct (n, total) { return total > 0 ? Math.round(n * 100 / total) + '%' : '' }

// dashSince: the "counted since" note, only while counting started inside the
// range (before that, the range has commands nobody counted)
function dashSince (d) {
  if (!d.commandsSince) return tr('ไม่ทราบ')
  if (!(Date.parse(d.commandsSince) > Date.parse(d.rangeStart))) return ''
  // the time too: counting that began today must say when (owner, 2026-12-06)
  const at = new Date(d.commandsSince)
  const pad = n => String(n).padStart(2, '0')
  return tr('เริ่มเก็บตั้งแต่ ') + at.getFullYear() + '-' + pad(at.getMonth() + 1) + '-' + pad(at.getDate()) + ' ' + pad(at.getHours()) + ':' + pad(at.getMinutes())
}

// dashChannelRows: the channels a person sends from, measured or Unknown.
// The app's rows from an older release (no platform) and other tokens show
// only when they have commands.
function dashChannelRows (d) {
  const c = d.commands || {}
  const rows = [
    { key: 'web', label: 'Web', n: c.web || 0 },
    { key: 'ios', label: 'iOS', n: c.ios || 0 },
    { key: 'android', label: 'Android', n: c.android || 0 }
  ]
  if (c.app) rows.push({ key: 'app', label: tr('แอป (ไม่ทราบระบบ)'), n: c.app })
  rows.push({ key: 'terminal', label: 'Terminal', n: d.terminal == null ? null : d.terminal })
  if (c.api) rows.push({ key: 'api', label: tr('อื่น ๆ (API)'), n: c.api })
  return rows
}

// dashBar: a horizontal bar; its length is set through the CSSOM because the
// page's CSP forbids style attributes.
function dashBar (frac, cls) {
  const fill = h('span', { class: 'dashFill ' + (cls || '') })
  fill.style.width = Math.max(0, Math.min(100, frac * 100)) + '%'
  return h('span', { class: 'dashTrack', 'aria-hidden': 'true' }, fill)
}

function dashTile (label, value, sub) {
  return h('div', { class: 'dashTile' }, h('small', null, label), h('b', null, value), sub ? h('small', { class: 'note' }, sub) : null)
}

// dashDayChart: tokens per day, input and output stacked, the total over each
// bar. A 30-day range labels every fifth day and the biggest bar only.
function dashDayChart (days) {
  const max = Math.max(1, ...days.map(x => tokensOf(x)))
  const many = days.length > 7
  const top = days.reduce((m, x, i) => tokensOf(x) > tokensOf(days[m]) ? i : m, 0)
  const cols = days.map((x, i) => {
    const total = tokensOf(x)
    const seg = (v, cls) => { const e = h('span', { class: 'dashSeg ' + cls }); e.style.height = (v / max * 100) + '%'; return e }
    const bar = h('span', { class: 'dashStack' }, seg(x.out || 0, 'out'), seg(x.in || 0, 'in'))
    const label = total && (!many || i === top) ? tokenText(total) : ''
    return h('div', { class: 'dashCol', title: x.day + ' · Input ' + tokenText(x.in) + ' · Output ' + tokenText(x.out) },
      h('small', { class: 'dashVal' }, label), bar,
      h('small', { class: 'dashDay' }, !many || i % 5 === 0 || i === days.length - 1 ? x.day.slice(5) : ''))
  })
  const sum = days.reduce((a, x) => { a.in += x.in || 0; a.out += x.out || 0; return a }, { in: 0, out: 0 })
  return h('figure', { class: 'dashChart' },
    h('div', { class: 'dashLegend' },
      h('span', null, h('i', { class: 'sw in' }), 'Input'), h('span', null, h('i', { class: 'sw out' }), 'Output')),
    h('div', { class: 'dashCols', role: 'img', 'aria-label': tr('token รายวัน') + ': Input ' + tokenText(sum.in) + ', Output ' + tokenText(sum.out) }, cols))
}

function dashSessionTable (d) {
  const rows = d.sessions || []
  if (!rows.length) return h('p', { class: 'note' }, tr('ยังไม่มีการใช้งานในช่วงนี้'))
  const other = rows.some(r => (r.commands.app || 0) + (r.commands.api || 0) > 0)
  const max = Math.max(1, ...rows.map(r => tokensOf(r)))
  const cell = n => h('td', { class: 'num' }, String(n || 0))
  return h('div', { class: 'dashTableWrap' },
    h('table', { class: 'runs dashTable' },
      h('thead', null, h('tr', null, ['Session', 'Tokens', 'Web', 'iOS', 'Android', 'Terminal'].concat(other ? [tr('อื่น ๆ')] : [], [tr('ตรวจแล้ว')]).map(c => h('th', null, c)))),
      h('tbody', null, rows.map(r => h('tr', null,
        h('td', { class: 'dashWho' }, h('b', null, r.name), r.room ? [' ', h('span', { class: 'roleBadge' }, r.room)] : null,
          h('small', { class: 'note dashTopic' }, r.title || r.branch || '—'),
          r.subAgents ? h('small', { class: 'note dashSubs' }, r.subAgents + tr(' ตัวช่วย') + ' (sub-agent)') : null,
          r.childSessions ? h('small', { class: 'note dashSubs' }, r.childSessions + tr(' session ย่อย')) : null),
        h('td', { class: 'num' }, tokenText(tokensOf(r)), dashBar(tokensOf(r) / max, 'in')),
        cell(r.commands.web), cell(r.commands.ios), cell(r.commands.android),
        h('td', { class: 'num note', title: tr('ไม่ทราบ') }, '—'),
        other ? cell((r.commands.app || 0) + (r.commands.api || 0)) : null,
        cell(r.reviewed))))))
}

function dashRecords (rec) {
  const missions = rec.missions || []
  const need = rec.needsDecision || []
  return h('section', { class: 'dashSec' }, h('h3', null, tr('งานที่บันทึกไว้ (task records)')),
    missions.length ? missions.map(m => h('div', { class: 'card briefRow' }, h('b', null, m.missionId || '—'),
      h('small', { class: 'note' }, Object.keys(m.counts).map(k => (briefStatusLabel[k] || k) + ' ' + m.counts[k]).join(' · '))))
      : h('p', { class: 'note' }, tr('ไม่มีงานที่บันทึกไว้ — agent บันทึกด้วยคำสั่ง aiagent records')),
    need.length ? [h('small', { class: 'note' }, tr('รอตัดสินใจ / ติดขัด / ไม่สำเร็จ')), ...need.map(briefTaskRow)] : null)
}

function dashBody (d) {
  const t = d.totals || {}
  const cmds = dashSum(d.commands)
  const rv = d.reviews || {}
  const checked = (rv.approved || 0) + (rv.revise || 0)
  const ch = dashChannelRows(d)
  const chMax = Math.max(1, ...ch.map(r => r.n || 0))
  const rvAll = checked + (rv.open || 0)
  const notCounted = (d.notCounted || []).map(p => providerName[p] || p.charAt(0).toUpperCase() + p.slice(1))
  const since = dashSince(d)
  return [
    h('div', { class: 'dashTiles' },
      dashTile(tr('Tokens รวม'), tokenText(tokensOf(t)), 'Input ' + tokenText(t.in) + ' · Output ' + tokenText(t.out)),
      dashTile(tr('เซสชันที่ใช้งาน'), String(d.sessionsActive || 0), null),
      dashTile(tr('คำสั่งทั้งหมด'), String(cmds), since || null),
      dashTile(tr('ตรวจแล้ว'), String(checked), tr('อนุมัติ') + ' ' + (rv.approved || 0) + ' · ' + tr('ขอแก้') + ' ' + (rv.revise || 0))),
    h('section', { class: 'dashSec' }, h('h3', null, tr('token รายวัน')), dashDayChart(d.byDay || [])),
    h('div', { class: 'dashTwo' },
      h('section', { class: 'dashSec' }, h('h3', null, tr('การใช้งานตามช่องทางคำสั่ง')),
        ch.map(r => h('div', { class: 'dashRow' },
          h('span', { class: 'dashLbl' }, r.label),
          r.n == null ? h('span', { class: 'dashTrack' }) : dashBar(r.n / chMax, 'in'),
          h('span', { class: 'dashNum' }, r.n == null ? tr('ไม่ทราบ') : r.n + (cmds ? ' · ' + dashPct(r.n, cmds) : '')))),
        h('p', { class: 'note' }, (since ? since + ' · ' : '') + tr('Terminal: คำสั่งที่พิมพ์ใน CLI เองแยกจากที่ aiagent พิมพ์ให้ไม่ได้ จึงไม่ทราบ'))),
      h('section', { class: 'dashSec' }, h('h3', null, tr('ผลการรีวิว')),
        [['approved', tr('อนุมัติ'), 'ok'], ['revise', tr('ขอแก้'), 'warn'], ['open', tr('รอตรวจ'), 'wait']].map(([k, label, cls]) =>
          h('div', { class: 'dashRow' }, h('span', { class: 'dashLbl' }, label), dashBar((rv[k] || 0) / Math.max(1, rvAll), cls),
            h('span', { class: 'dashNum' }, (rv[k] || 0) + (rvAll ? ' · ' + dashPct(rv[k] || 0, rvAll) : '')))),
        h('p', { class: 'note' }, tr('อนุมัติ/ขอแก้ นับที่ตอบในช่วงนี้ · รอตรวจ นับทั้งหมดที่ยังเปิดอยู่')))),
    h('section', { class: 'dashSec' }, h('h3', null, tr('การใช้งานรายเซสชัน')), dashSessionTable(d)),
    d.records ? dashRecords(d.records) : null,
    h('p', { class: 'note' }, tr('token จาก transcript ของ agent ไม่ใช่ใบแจ้งหนี้ · ไม่มีข้อมูลจะแสดง ไม่ทราบ ไม่ประมาณเอง') +
      (notCounted.length ? ' · ' + tr('ไม่มีตัวเลข token จาก') + ' ' + notCounted.join(', ') : ''))
  ]
}

function briefTaskRow (t) {
  return h('div', { class: 'card briefRow' },
    h('b', null, t.taskId), h('span', null, ' · ' + t.goal + ' '),
    h('span', { class: 'tpill s-' + t.status }, briefStatusLabel[t.status] || t.status),
    t.next ? h('small', { class: 'note' }, tr('ต้องตัดสินใจ: ') + (briefNextLabel[t.next] || t.next)) : null,
    t.note ? h('small', { class: 'note' }, t.note) : null)
}

function taskPill (status) {
  return h('span', { class: 'tpill s-' + status }, taskStatusLabel[status] || status)
}

async function renderTasks () {
  const box = $('tasks')
  // a poll must not rebuild the night queue's form under the person typing
  const typing = document.activeElement
  if (typing && box.contains(typing) && typing.matches('.nightQueue input[type=text], .nightQueue textarea')) return
  const seq = ++tasksSeq
  if (st.tasks === undefined) {
    try { await fetchTasks() } catch (e) { if (e.message === 'auth' || seq !== tasksSeq) return }
    if (seq !== tasksSeq) return
  }
  if (!st.tasks) {
    // replaceChildren, unlike h(), would print a null as the text "null"
    box.replaceChildren(...[nightQueueCard(), h('div', { class: 'tasksEmpty' }, tr('ระบบงานยังไม่เปิดบนเครื่องนี้ — อัปเดต aiagent แล้ว restart service'))].filter(Boolean))
    return
  }
  const tasks = st.tasks
  const openTaskObj = st.taskOpen ? tasks.find(t => t.taskId === st.taskOpen) : null
  const wantDetail = openTaskObj ? openTaskObj.taskId + '@' + openTaskObj.updatedAt + ':' + openTaskObj.taskRevision : ''
  if (!openTaskObj) {
    st.taskOpen = null
    st.taskDetailData = null
    st.taskDetailFor = ''
  } else if (st.taskDetailFor !== wantDetail || !st.taskDetailData) {
    try {
      const detail = await api('/tasks/' + encodeURIComponent(openTaskObj.taskId))
      if (seq !== tasksSeq) return
      st.taskDetailData = detail
      st.taskDetailFor = wantDetail
    } catch (e) {
      if (e.message === 'auth' || seq !== tasksSeq) return
      st.taskDetailData = null
    }
  }
  if (seq !== tasksSeq) return
  if (!st.taskForm) st.taskForm = taskForm()
  const newestFirst = [...tasks].sort((a, b) => (a.updatedAt < b.updatedAt ? 1 : -1))
  const filterKey = st.taskFilter || 'all'
  const matched = filterTasks(newestFirst, filterKey)
  const perPage = st.taskPerPage || 10
  const pg = pageTasks(matched, st.taskPage || 1, perPage)
  st.taskPage = pg.page
  const head = h('div', { class: 'tasksHead' },
    h('h2', {}, tr('กระดานงาน')),
    h('button', { type: 'button', class: 'pri', onclick: () => { st.taskFormOpen = !st.taskFormOpen; renderTasks() } },
      st.taskFormOpen ? tr('ปิดฟอร์ม') : tr('+ งานใหม่')))
  const filters = h('div', { class: 'tfilters' }, [['all', tr('ทั้งหมด')], ['active', tr('กำลังทำ')], ['done', tr('เสร็จแล้ว')], ['cancelled', tr('ยกเลิก')]].map(([k, label]) =>
    h('button', { type: 'button', class: 'tfilter' + (k === filterKey ? ' on' : ''), onclick: () => { st.taskFilter = k; st.taskPage = 1; renderTasks() } }, label, ' ', h('span', {}, String(filterTasks(newestFirst, k).length)))))
  const pager = h('div', { class: 'tpager' },
    h('button', { type: 'button', class: 'ghost', disabled: pg.page <= 1, onclick: () => { st.taskPage = pg.page - 1; renderTasks() } }, tr('ก่อนหน้า')),
    h('span', {}, tr('หน้า ') + pg.page + ' / ' + pg.pages),
    h('button', { type: 'button', class: 'ghost', disabled: pg.page >= pg.pages, onclick: () => { st.taskPage = pg.page + 1; renderTasks() } }, tr('ถัดไป')),
    h('label', {}, tr('ต่อหน้า '), h('select', { onchange: e => { st.taskPerPage = Number(e.target.value); st.taskPage = 1; renderTasks() } },
      [10, 20, 50].map(n => h('option', { value: n, selected: n === perPage }, String(n))))))
  const cols = boardCols.map(s => {
    const mine = pg.items.filter(t => t.status === s)
    return h('div', { class: 'tcol' },
      h('div', { class: 'tcolHead' }, taskPill(s), h('span', { class: 'tcount' }, String(matched.filter(t => t.status === s).length))),
      mine.length ? mine.map(taskCard) : h('div', { class: 'tnone' }, tr('ไม่มีงาน')))
  })
  const lane = pg.items.filter(t => laneStatuses.includes(t.status))
  // replaceChildren, unlike h(), would print a null as the text "null".
  box.replaceChildren(...[
    // the admin's night queue: work handed out while nobody watches
    nightQueueCard(),
    head,
    st.taskFormOpen ? st.taskForm : null,
    tasks.length ? null : h('div', { class: 'tasksEmpty' }, tr('ยังไม่มีงาน — กด + งานใหม่ เพื่อสร้างงานแรก')),
    // one toolbar: what to show on the left, which page on the right
    tasks.length ? h('div', { class: 'tasksToolbar' }, filters, pager) : null,
    tasks.length && !matched.length ? h('div', { class: 'tasksEmpty' }, tr('ไม่มีงานในตัวกรองนี้')) : null,
    h('div', { class: 'tboard' }, cols),
    lane.length ? h('div', { class: 'tlane' }, h('h3', { class: 'tlaneHead' }, tr('ติดขัด / ล้มเหลว / ยกเลิก'), h('span', { class: 'tcount' }, String(lane.length))), h('div', { class: 'tlaneCards' }, lane.map(t => h('div', { class: 'tlaneItem' },
      taskCard(t),
      t.status === 'cancelled' ? h('button', { type: 'button', class: 'warn tdelBadge', onclick: () => deleteTask(t) }, tr('ลบงาน')) : null)))) : null,
    st.taskDetailData ? taskDetail(st.taskDetailData) : null
  ].filter(Boolean))
}

function filterTasks (list, key) {
  if (key === 'active') return list.filter(t => openStatuses.includes(t.status))
  if (key === 'done') return list.filter(t => t.status === 'completed')
  if (key === 'cancelled') return list.filter(t => t.status === 'cancelled')
  return list
}

function pageTasks (list, page, perPage) {
  const pages = Math.max(1, Math.ceil(list.length / perPage))
  const at = Math.min(Math.max(1, page), pages)
  return { page: at, pages, items: list.slice((at - 1) * perPage, at * perPage) }
}

function taskCard (t) {
  const a = t.attempts[t.attempts.length - 1]
  const quiet = stalledAttempt(t)
  return h('button', {
    type: 'button',
    class: 'tcard s-' + t.status + (st.taskOpen === t.taskId ? ' sel' : ''),
    onclick: async () => {
      st.taskOpen = st.taskOpen === t.taskId ? null : t.taskId
      await renderTasks()
      // The panel opens under the board, which can be a screen away.
      const panel = st.taskOpen && document.querySelector('.tdetail')
      if (panel) panel.scrollIntoView({ block: 'start', behavior: 'smooth' })
    }
  },
  h('div', { class: 'tcardTop' }, h('span', { class: 'tid' }, t.taskId), taskPill(t.status)),
  h('div', { class: 'ttitle' }, t.title),
  h('div', { class: 'tmeta' }, t.projectId + (t.provider ? ' · ' + t.provider : '') + (a ? ' · ' + tr('ครั้งที่ ') + t.attempts.length + '/' + t.maxAttempts : '') + ' · ' + ago(t.updatedAt)),
  a && a.status === 'unknown' ? h('div', { class: 'tcall' }, tr('ไม่ทราบว่า agent ได้รับหรือยัง — คลิกเพื่อยืนยัน')) : null,
  t.status === 'ready' ? h('div', { class: 'tcall' }, tr('รอคุณอนุมัติเริ่มงาน — คลิกเพื่อเปิด')) : null,
  quiet ? h('div', { class: 'tcall' }, quietLine(quiet) + tr(' · คลิกเพื่อยกเลิกหรือรอ')) : null,
  t.status === 'awaitingReview' ? h('div', { class: 'tcall' }, tr('รอคุณตรวจ — คลิกเพื่อดูหลักฐาน')) : null,
  t.blockedReason ? h('div', { class: 'tmeta' }, t.blockedReason) : null)
}

// lastEvidence is what the orchestrator recorded when the task last moved
// with evidence — the commit and, for review, the tests and changed files.
function lastEvidence (events) {
  for (let i = events.length - 1; i >= 0; i--) {
    const d = events[i].data || {}
    if (d.evidence) return d.evidence
  }
  return null
}

function eventLine (e) {
  const d = e.data || {}
  let what = e.type
  if (e.type === 'taskCreated') what = tr('สร้างงาน')
  else if (e.type === 'taskTransitioned') what = (taskStatusLabel[d.from] || d.from) + ' → ' + (taskStatusLabel[d.to] || d.to) + (d.reason ? ' · ' + d.reason : '')
  else if (e.type === 'attemptStarting') what = tr('เริ่ม ') + e.attemptId + (d.workspace ? ' · ' + d.workspace : '')
  else if (e.type === 'attemptRunning') what = attemptLabel.running
  else if (e.type === 'attemptUnknown') what = attemptLabel.unknown
  else if (e.type === 'attemptEnded') what = (attemptLabel[d.status] || d.status) + (d.reason ? ' · ' + d.reason : '')
  return h('li', {}, h('span', { class: 'twhen' }, new Date(e.at).toLocaleString()), ' ', h('b', {}, actorLabel[e.actor] || e.actor), ' · ', what)
}

function taskDetail (data) {
  const t = data.task
  const a = t.attempts[t.attempts.length - 1]
  const ev = lastEvidence(data.events)
  const quiet = stalledAttempt(t)
  const actions = []
  const move = (to, label, needReason, cls) => actions.push(h('button', {
    type: 'button',
    class: cls || '',
    onclick: async () => {
      let reason = ''
      if (needReason) {
        reason = (window.prompt(label + tr(' — เหตุผล')) || '').trim()
        if (!reason) return
      }
      await act('/tasks/' + encodeURIComponent(t.taskId) + '/transition', { to, reason }, () => t.taskId + ' → ' + taskStatusLabel[to])
    }
  }, label))
  if (t.status === 'ready') {
    actions.push(h('button', {
      type: 'button',
      class: 'pri',
      onclick: async () => {
        if (!window.confirm(tr('อนุมัติเริ่มงาน ') + t.taskId + tr('? ระบบจะพิมพ์คำสั่งเข้า session ของ agent ที่เลือก'))) return
        await act('/tasks/' + encodeURIComponent(t.taskId) + '/dispatch', {}, r => tr('ส่งงานแล้ว · ') + (r.workspace || '') + ' · ' + (attemptLabel[r.status] || r.status))
      }
    }, tr('อนุมัติเริ่มงาน')))
  }
  if (a && a.status === 'unknown') {
    actions.push(h('button', {
      type: 'button',
      class: 'pri',
      onclick: () => act('/tasks/' + encodeURIComponent(t.taskId) + '/attempts/' + encodeURIComponent(a.attemptId) + '/confirm', {}, () => tr('ยืนยันแล้ว — agent ได้รับงาน'))
    }, tr('ยืนยันว่า agent ได้รับงานแล้ว')))
  }
  if (t.status === 'awaitingReview') {
    actions.push(h('button', { type: 'button', onclick: () => openTask(t) }, tr('ดู diff ที่หน้ารีวิว')))
    move('completed', tr('อนุมัติ — เสร็จแล้ว'), false, 'pri')
    move('queued', tr('ขอแก้'), true)
  }
  if (t.status === 'blocked') move('queued', tr('ปลดบล็อก'), false)
  if (t.status === 'failed') move('queued', tr('ส่งกลับเข้าคิว'), false)
  if (t.status !== 'completed' && t.status !== 'cancelled') move('cancelled', tr('ยกเลิกงาน'), true, 'warn')
  if (t.status === 'cancelled') actions.push(h('button', { type: 'button', class: 'warn', onclick: () => deleteTask(t) }, tr('ลบงาน')))

  const evRows = ev
    ? [
        ev.tests ? h('div', { class: ev.tests.startsWith('passed') ? 'tok' : 'twarn' }, tr('ผลเทสต์: '), ev.tests) : null,
        ev.commit ? h('div', {}, 'commit: ', h('code', {}, ev.commit)) : null,
        ev.changedFiles ? h('div', {}, tr('ไฟล์ที่แก้: '), ev.changedFiles) : null,
        ev.needsHumanReview ? h('div', { class: 'twarn' }, tr('แตะไฟล์ที่ต้องให้คนดู: '), ev.needsHumanReview) : null
      ]
    : [h('div', { class: 'tmeta' }, tr('ยังไม่มีหลักฐาน'))]

  return h('section', { class: 'tdetail' },
    h('div', { class: 'tcardTop' }, h('span', { class: 'tid' }, t.taskId), taskPill(t.status), h('span', { class: 'tmeta' }, tr('รุ่นที่ ') + t.taskRevision)),
    h('h3', {}, t.title),
    // The buttons come before the long part: a task that waits for the user
    // must show what it waits for without scrolling.
    actions.length ? h('div', { class: 'tactions' }, actions) : null,
    quiet ? h('div', { class: 'twarn' }, quietLine(quiet) + ' · ' + tr('งานนี้ไม่ย้ายเอง: ยกเลิกงาน หรือรอ agent กลับมารายงาน')) : null,
    h('div', { class: 'tcols2' },
      h('div', {},
        h('h4', {}, tr('เกณฑ์ผ่าน')),
        h('ul', {}, t.acceptanceCriteria.map(c => h('li', {}, c))),
        t.allowedPaths && t.allowedPaths.length ? h('div', { class: 'tmeta' }, tr('แก้ได้เฉพาะ: ') + t.allowedPaths.join(', ')) : null,
        h('h4', {}, tr('ไทม์ไลน์')),
        h('ul', { class: 'ttimeline' }, data.events.filter(e => e.type !== 'attemptHeartbeat').map(eventLine))),
      h('div', {},
        h('h4', {}, tr('ความพยายาม')),
        t.attempts.length
          ? h('ul', {}, t.attempts.map(x => h('li', {}, x.attemptId + ' · ' + (x.provider || '') + ' ' + (x.workspace || '') + ' · ' + (attemptLabel[x.status] || x.status) + (x.exitReason ? ' · ' + x.exitReason : ''))))
          : h('div', { class: 'tmeta' }, '—'),
        h('h4', {}, tr('หลักฐาน')),
        evRows,
        t.status === 'awaitingReview' ? h('div', { class: 'tmeta' }, tr('การอนุมัติไม่ใช่การ deploy')) : null)))
}

function taskForm () {
  const sel = (name, opts) => h('select', { name }, opts.map(([v, l]) => h('option', { value: v }, l)))
  const f = h('form', { class: 'tform' },
    h('label', {}, tr('ชื่องาน'), h('input', { name: 'title', required: 'required', maxlength: '300' })),
    h('label', {}, tr('โปรเจกต์'), h('input', { name: 'projectId', required: 'required', maxlength: '100', value: 'aiagent' })),
    h('label', {}, tr('ให้ใครทำ'), sel('provider', [['', tr('อัตโนมัติ (ตาม quota)')], ['claude', 'Claude'], ['codex', 'Codex'], ['gemini', 'Gemini']])),
    h('label', {}, tr('ชนิดงาน'), sel('kind', [['feature', 'feature'], ['bug', 'bug'], ['ux', 'ux'], ['regression', 'regression'], ['chore', 'chore']])),
    h('label', { class: 'wide' }, tr('เกณฑ์ผ่าน (บรรทัดละข้อ)'), h('textarea', { name: 'criteria', required: 'required', rows: '3' })),
    h('label', { class: 'wide' }, tr('แก้ได้เฉพาะ path (บรรทัดละข้อ · เว้นว่าง = ทั้ง repo)'), h('textarea', { name: 'paths', rows: '2', placeholder: 'internal/world/**' })),
    h('button', { type: 'submit', class: 'pri' }, tr('สร้างงาน')))
  f.addEventListener('submit', async e => {
    e.preventDefault()
    const v = n => f.elements[n].value
    const lines = s => s.split('\n').map(x => x.trim()).filter(Boolean)
    const ok = await act('/tasks', {
      title: v('title'),
      projectId: v('projectId'),
      provider: v('provider'),
      kind: v('kind'),
      acceptanceCriteria: lines(v('criteria')),
      allowedPaths: lines(v('paths')),
      idempotencyKey: 'web-' + Date.now() + '-' + Math.random().toString(36).slice(2)
    }, r => tr('สร้างงาน ') + (r.taskId || '') + tr(' แล้ว'))
    if (ok) {
      f.reset()
      f.elements.projectId.value = 'aiagent'
      st.taskFormOpen = false
    }
  })
  return f
}

// ---------- PM, review, and tasks in the village ----------
// The task list and the PM thread are read beside the snapshot. Either can be
// off on a machine — the routes answer 404 — and that is null here. Everything
// below reads null as "not available", never as "none": an empty board and a
// board that could not be read are different things to tell the user.
async function fetchTasks () {
  if (isUser()) { st.tasks = null; return }
  try {
    const t = await api('/tasks')
    if (t) st.tasks = t.tasks || []
  } catch (e) {
    if (e.message === 'auth') throw e
    if (st.tasks === undefined) st.tasks = null
  }
}
async function fetchPM () {
  if (isUser()) { st.pm = null; return }
  try {
    const pm = await api('/pm')
    if (pm) st.pm = pm
  } catch (e) {
    if (e.message === 'auth') throw e
    if (st.pm === undefined) st.pm = null
  }
}
async function fetchPolicy () {
  if (isUser()) { st.policy = null; return }
  try {
    const p = await api('/policy')
    if (p) st.policy = p
  } catch (e) {
    if (e.message === 'auth') throw e
    if (st.policy === undefined) st.policy = null
  }
}
async function loadBoard () {
  if (isUser()) { st.tasks = null; st.pm = null; st.policy = null; return }
  await Promise.all([fetchTasks(), fetchPM(), fetchPolicy()])
}

// The service takes one write a second (writeSpacing in http.go) and refuses
// the next. Two quick taps — confirm one proposal, then the one under it — are
// normal here, so writes from these views wait their turn instead.
let writeQueue = Promise.resolve()
let lastWrite = 0
function spaced (fn) {
  const run = async () => {
    const wait = 1100 - (Date.now() - lastWrite)
    if (wait > 0) await new Promise(resolve => setTimeout(resolve, wait))
    try { return await fn() } finally { lastWrite = Date.now() }
  }
  writeQueue = writeQueue.then(run, run)
  return writeQueue
}

const openStatuses = ['awaitingReview', 'verifying', 'running', 'ready', 'queued', 'blocked', 'failed']
// designBrief §10: the room a task sits in, by its state. A finished or
// cancelled task has left the house.
const taskRoom = { queued: 'plan', ready: 'plan', running: 'code', verifying: 'test', awaitingReview: 'approval', blocked: 'ops', failed: 'ops' }
const providerTitle = { claude: 'Claude', codex: 'Codex', gemini: 'Gemini' }
const agentStateLabel = { ready: tr('พร้อม'), notReady: tr('ยังไม่พร้อม'), notConfigured: tr('ยังไม่ได้ตั้งค่า') }
const taskKinds = ['bug', 'feature', 'ux', 'regression', 'security', 'chore']

function openTasks () {
  return (st.tasks || []).filter(t => openStatuses.includes(t.status))
    .sort((a, b) => openStatuses.indexOf(a.status) - openStatuses.indexOf(b.status) || (a.updatedAt < b.updatedAt ? 1 : -1))
}
function countTasks (status) { return (st.tasks || []).filter(t => t.status === status).length }
function openProposals () {
  let n = 0
  for (const m of (st.pm && st.pm.messages) || []) n += (m.proposals || []).filter(p => p.state === 'open').length
  return n
}

function goView (v) {
  // typing mode hides the stage, so a view picked from the header would open
  // behind it; picking a view is also a way out of typing mode
  if (document.body.classList.contains('typing')) setTyping(false)
  try { localStorage.setItem('aiagentView', v) } catch (e) { /* the view is still switched */ }
  setView(v)
}

async function deleteTask (t) {
  if (!await confirmBox(tr('ลบงานนี้?'), t.taskId + ' · ' + t.title + tr(' จะหายจากกระดาน ประวัติยังเก็บไว้ในบันทึก'), '', tr('ลบเลย'))) return
  st.taskOpen = null
  await act('/tasks/' + encodeURIComponent(t.taskId) + '/delete', {}, () => tr('ลบงานแล้ว'))
}

// A task waiting for the user opens on the review page, where the diff is;
// any other opens on the board, where its history is.
function openTask (t) {
  if (t.status === 'awaitingReview') {
    st.rvOpen = t.taskId
    goView('review')
  } else {
    st.taskOpen = t.taskId
    goView('tasks')
  }
}

// A badge sits on its button's corner and has room for one digit: 1-9, then 9+.
function badgeText (n) { return n > 9 ? '9+' : String(n) }
function renderNavBadges () {
  const wait = countTasks('awaitingReview') + openPages().length
  const rb = $('reviewBadge')
  rb.hidden = !wait
  rb.textContent = wait ? badgeText(wait) : ''
  const thinking = !!(st.pm && st.pm.thinking)
  const open = openProposals()
  const pb = $('pmBadge')
  pb.hidden = !thinking && !open
  pb.textContent = thinking ? '…' : badgeText(open)
}

function taskRow (t) {
  const go = () => openTask(t)
  return h('div', {
    class: 'trow s-' + t.status,
    tabindex: 0,
    role: 'button',
    onclick: go,
    onkeydown: e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); go() } }
  },
  h('div', { class: 'trowTop' }, h('span', { class: 'tid' }, t.taskId), h('span', { class: 'trowTitle' }, t.title)),
  h('div', { class: 'trowBot' }, taskPill(t.status),
    t.status === 'awaitingReview' ? h('span', { class: 'trowGo' }, tr('ตรวจงาน')) : h('span', { class: 'tmeta' }, ago(t.updatedAt))))
}

// The PM block at the top of the overview panel: what is open, and what is
// waiting for the user.
function pmOverview () {
  if (!st.tasks && !st.pm) return []
  const open = openTasks()
  const wait = countTasks('awaitingReview')
  return [
    h('div', { class: 'pmHead side' }, pmAvatar(),
      h('div', null,
        h('h2', null, tr('PM กลาง'), ' ', st.pm ? h('span', { class: 'pmAdapter' }, st.pm.adapter) : h('span', { class: 'pmAdapter off' }, tr('ยังไม่เปิด'))),
        h('p', { class: 'note' }, !st.tasks ? tr('ไม่ทราบจำนวนงาน — ระบบงานยังไม่เปิด') : wait ? tr('ตอนนี้ ') + wait + tr(' งานรอคุณตรวจ') : tr('ไม่มีงานรอคุณตรวจ')))),
    st.tasks ? h('h3', null, tr('งานของ PM (') + open.length + ')') : null,
    st.tasks ? (open.length ? open.slice(0, 5).map(taskRow) : h('p', { class: 'note' }, tr('ยังไม่มีงานที่เปิดอยู่'))) : null,
    h('div', { class: 'pmSideActs' },
      st.pm ? h('button', { type: 'button', class: 'pri', onclick: () => goView('pm') }, tr('คุยกับ PM')) : null,
      st.tasks ? h('button', { type: 'button', onclick: () => goView('tasks') }, tr('กระดานงาน')) : null,
      wait ? h('button', { type: 'button', onclick: () => goView('review') }, tr('ไปหน้ารีวิว')) : null)
  ]
}

// ----- tasks on the map -----
function taskSummary () {
  const wait = countTasks('awaitingReview')
  const run = countTasks('running') + countTasks('verifying')
  return (wait ? wait + tr(' งานรอคุณตรวจ · ') : '') + (run ? run + tr(' งานกำลังทำ · ') : '')
}

function entranceTaskPills () {
  const wait = countTasks('awaitingReview')
  const run = countTasks('running') + countTasks('verifying')
  return [
    wait ? h('em', { class: 'pill review' }, '◆ ' + wait + tr(' งานรอคุณตรวจ')) : '',
    run ? h('em', { class: 'pill work' }, run + tr(' งานกำลังทำ')) : ''
  ]
}

// Lights and symbols on the house rooms: a room is lit when it has a review
// waiting (Testing), a task at its step, or an agent working in it.
function fillRoomSignals () {
  const open = openTasks()
  const agents = actorsFor()
  const reviews = (st.reviews || []).filter(r => r.status === 'open').length
  for (const key in rooms2) {
    const r = rooms2[key]
    if (!r.sigEl || !r.sigEl.isConnected) continue
    const parts = []
    if (key === 'test' && reviews) parts.push(['🧪', reviews, tr('งานรอตรวจ')])
    const tasks = open.filter(t => taskRoom[t.status] === key).length
    if (tasks) parts.push(['📋', tasks, tr('งานที่ค้างในห้องนี้')])
    const busy = agents.filter(a => a.room === key && (a.mood === 'work' || a.mood === 'ask')).length
    if (busy) parts.push(['🤖', busy, tr('agent ทำงานอยู่ในห้องนี้')])
    const sig = parts.map(p => p.join(':')).join('|')
    r.cardEl.classList.toggle('lit', parts.length > 0)
    r.cardEl.classList.toggle('pending', !!reviews && key === 'test')
    if (r.sigEl.dataset.sig === sig) continue
    r.sigEl.dataset.sig = sig
    r.sigEl.hidden = !parts.length
    r.sigEl.title = parts.map(p => p[0] + ' ' + p[1] + ' ' + p[2]).join('\n')
    r.sigEl.replaceChildren(...parts.map(p => h('span', { class: 'sigChip' }, p[0] + ' ' + p[1])))
  }
}

// Chips on the rooms of the house: which task is at which step.
function fillRoomTasks () {
  const open = openTasks()
  for (const key in rooms2) {
    const el = rooms2[key].taskEl
    if (!el || !el.isConnected) continue
    const mine = open.filter(t => taskRoom[t.status] === key)
    const sig = mine.map(t => t.taskId + t.status).join(',')
    if (el.dataset.sig === sig) continue
    el.dataset.sig = sig
    el.replaceChildren(...mine.slice(0, 2).map(t => h('button', {
      type: 'button',
      class: 'rtChip s-' + t.status,
      title: t.title,
      onclick: e => { e.stopPropagation(); openTask(t) }
    }, h('i', { class: 'dot' }), t.taskId + ' · ' + taskStatusLabel[t.status])),
    ...(mine.length > 2 ? [h('span', { class: 'rtChip more' }, '+' + (mine.length - 2))] : []))
  }
}

// The strip under the village: the tasks that moved last.
function renderTaskStrip () {
  const el = $('taskStrip')
  const show = st.view === 'map' && !st.house && !!st.tasks && st.tasks.length > 0
  const recent = show ? [...st.tasks].sort((a, b) => (a.updatedAt < b.updatedAt ? 1 : -1)).slice(0, 2) : []
  const key = show ? JSON.stringify(recent.map(t => [t.taskId, t.status, t.title, t.updatedAt])) : ''
  if (el.hidden === !show && key === st.stripKey) return
  st.stripKey = key
  const was = el.hidden
  el.hidden = !show
  $('stage').classList.toggle('hasStrip', show)
  if (show) {
    el.replaceChildren(
      h('div', { class: 'tsHead' }, h('b', null, tr('งานในหมู่บ้าน (ล่าสุด)')),
        h('button', { type: 'button', class: 'ghost', onclick: () => goView('tasks') }, tr('ดูทั้งหมด ›'))),
      ...recent.map(t => {
        const room = taskRoom[t.status]
        const go = () => openTask(t)
        return h('div', {
          class: 'tsRow',
          tabindex: 0,
          role: 'button',
          onclick: go,
          onkeydown: e => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); go() } }
        },
        h('span', { class: 'tid' }, t.taskId),
        h('span', { class: 'tsTitle' }, t.title),
        taskPill(t.status),
        h('span', { class: 'tsRoom' }, room ? roomShort[room] : '—'),
        h('span', { class: 'tmeta' }, tr('อัปเดต ') + fmtTime(t.updatedAt)),
        h('span', { class: 'tsGo' }, '›'))
      }))
  }
  // the village is fitted to the space the strip leaves it
  if (was !== el.hidden) applyZoom()
}

// ----- the PM view -----
function pmAvatar () {
  return h('img', { class: 'pmAvatar', src: A('cx-cat'), alt: '' })
}

function renderPM () {
  const box = $('pm')
  const pm = st.pm
  if (!pm) {
    st.pmKey = ''
    box.replaceChildren(h('div', { class: 'tasksEmpty' }, tr('PM กลางยังไม่เปิดบนเครื่องนี้ — อัปเดต aiagent แล้ว restart service')))
    return
  }
  const msgs = pm.messages || []
  // Rebuilding the thread on every poll would drop a text selection and an
  // open edit form's focus, so nothing is touched while nothing has changed.
  const key = JSON.stringify([pm, (st.tasks || []).map(t => [t.taskId, t.status, t.title]), st.pmEdit && st.pmEdit.id, pm.thinking && ago(pm.thinkingSince)])
  if (key === st.pmKey && box.childElementCount) return
  st.pmKey = key
  const thread = h('div', { class: 'pmThread' },
    msgs.length
      ? msgs.map(pmMessage)
      : h('div', { class: 'tasksEmpty' },
        h('b', null, tr('เล่าให้ PM ฟังว่าอยากได้อะไร')),
        h('div', null, tr('พิมพ์ที่ช่องด้านล่าง (ปลายทาง: PM กลาง) เช่น “อยากให้ส่งข้อความถึง agent ได้แน่นอน และไม่ส่งซ้ำ” — PM จะแตกเป็นงานพร้อมเกณฑ์ผ่านให้คุณตรวจ แล้วคุณเป็นคนกดยืนยันทีละงาน'))),
    pm.thinking
      ? h('div', { class: 'pmMsg' }, pmAvatar(), h('div', { class: 'pmBody' },
        h('div', { class: 'pmBubble thinking' }, h('i', { class: 'dot' }), tr('PM กำลังคิด… เริ่ม ') + ago(pm.thinkingSince)),
        h('div', { class: 'tmeta' }, tr('ใช้ claude ของเครื่องนี้ (subscription) — ปกติไม่เกินหนึ่งนาที'))))
      : null)
  const head = h('div', { class: 'pmHead' }, pmAvatar(),
    h('div', null,
      h('h2', null, tr('PM กลาง'), ' ', h('span', { class: 'pmAdapter' }, pm.adapter)),
      h('p', { class: 'note' }, tr('วางแผนและติดตามงานกับทีมของคุณ · PM เสนอ คุณเป็นคนยืนยัน'))))
  // On a desktop the thread and the side column each scroll, and both are
  // rebuilt here: carry their positions over, or a poll would jump the page.
  const keep = {}
  for (const q of ['.pmMain', '.pmRail']) {
    const el = box.querySelector(q)
    keep[q] = el ? el.scrollTop : 0
  }
  box.replaceChildren(h('div', { class: 'pmCols' }, h('div', { class: 'pmMain' }, head, thread), pmRail(pm)))
  for (const q in keep) box.querySelector(q).scrollTop = keep[q]
  const n = msgs.length + (pm.thinking ? 1 : 0)
  if (st.pmSeen !== n || st.pmStick) {
    st.pmSeen = n
    st.pmStick = false
    // The last message, not the pane's scrollTop: on a tablet the pane sits in
    // the page's flow and it is the page that scrolls — and there the composer
    // is the row under the thread, so go all the way down to it.
    const last = thread.lastElementChild
    const toEnd = () => {
      if (!last || !last.isConnected) return
      last.scrollIntoView({ block: 'end' })
      const page = document.scrollingElement
      if (page && page.scrollHeight > page.clientHeight) page.scrollTop = page.scrollHeight
    }
    toEnd()
    // The text is measured again once the web font arrives, and grows.
    if (document.fonts && document.fonts.status !== 'loaded') document.fonts.ready.then(toEnd)
  }
}

function pmMessage (m) {
  if (m.role === 'user') {
    return h('div', { class: 'pmMsg me' }, h('div', { class: 'pmBody' }, h('div', { class: 'pmBubble' }, m.text), h('time', null, fmtTime(m.at))))
  }
  const call = m.call
  const props = m.proposals || []
  return h('div', { class: 'pmMsg' }, pmAvatar(), h('div', { class: 'pmBody' },
    m.failed
      ? h('div', { class: 'pmBubble bad' },
        h('b', null, tr('PM ตอบไม่สมบูรณ์')),
        h('div', null, m.text || tr('ไม่ทราบสาเหตุ')),
        h('div', { class: 'tmeta' }, tr('ไม่มีงานถูกสร้าง — ส่งคำขอใหม่ได้ หรือสร้างงานเองที่แท็บ งาน')))
      : m.text ? h('div', { class: 'pmBubble' }, m.text) : null,
    props.map((p, i) => proposalCard(p, i + 1, props)),
    m.questions && m.questions.length
      ? h('div', { class: 'pmAsk' }, h('b', null, tr('PM ถามกลับ')), h('ul', null, m.questions.map(q => h('li', null, q))))
      : null,
    h('div', { class: 'pmFoot' },
      call && call.skill ? h('span', { class: 'pmSkill' }, tr('ทักษะ: ') + call.skill + ' ' + call.version + (call.tries > 1 ? tr(' · ลอง ') + call.tries + tr(' รอบ') : '') + (call.millis ? ' · ' + Math.round(call.millis / 1000) + tr(' วินาที') : '')) : null,
      h('time', null, fmtTime(m.at)))))
}

function proposalCard (p, n, siblings) {
  if (st.pmEdit && st.pmEdit.id === p.id && p.state === 'open') return st.pmEdit.form
  const line = (label, value) => h('div', { class: 'ppLine' }, h('span', null, label), h('div', null, value))
  const who = p.provider ? (providerTitle[p.provider] || p.provider) : tr('อัตโนมัติ (ตาม quota)')
  const deps = (p.dependsOn || []).map(i => tr('ขั้นที่ ') + i + (siblings[i - 1] ? ' (' + siblings[i - 1].title + ')' : ''))
    .concat(p.blockedBy || [])
  let acts
  if (p.state === 'open') {
    acts = [
      h('button', { type: 'button', class: 'pri', onclick: () => confirmProposal(p, null) }, tr('ยืนยันสร้างงาน')),
      h('button', { type: 'button', onclick: () => { st.pmEdit = { id: p.id, form: proposalForm(p, n) }; renderPM() } }, tr('แก้ไข')),
      h('button', { type: 'button', class: 'ghost', onclick: () => dismissProposal(p) }, tr('ไม่เอา'))
    ]
  } else if (p.state === 'confirmed') {
    acts = [
      h('span', { class: 'tok' }, tr('สร้างเป็นงาน ') + p.taskId + tr(' แล้ว')),
      h('button', { type: 'button', onclick: () => { st.taskOpen = p.taskId; goView('tasks') } }, tr('เปิดงาน'))
    ]
  } else {
    acts = [h('span', { class: 'tmeta' }, tr('ไม่เอาข้อเสนอนี้'))]
  }
  return h('section', { class: 'ppCard k-' + p.kind + ' p-' + p.state },
    h('div', { class: 'ppTop' }, h('b', null, n + '. ' + p.title), h('span', { class: 'ppKind' }, p.kind)),
    h('div', { class: 'ppGrid' },
      h('div', { class: 'ppLines' },
        line(tr('โครงการ'), p.projectId),
        line(tr('ผู้ทำ'), who + (p.providerReason ? ' — ' + p.providerReason : '')),
        line(tr('เกณฑ์ผ่าน'), h('ul', null, (p.acceptanceCriteria || []).map(c => h('li', null, c)))),
        p.allowedPaths && p.allowedPaths.length ? line(tr('แก้ได้เฉพาะ'), p.allowedPaths.join(', ')) : null,
        deps.length ? line(tr('ขึ้นกับ'), deps.join(', ')) : null,
        p.riskLabels && p.riskLabels.length ? line(tr('ต้องดูใกล้ชิด'), h('span', { class: 'twarn' }, p.riskLabels.join(', '))) : null),
      h('div', { class: 'ppActs' }, acts)))
}

async function confirmProposal (p, edits) {
  const ok = await spaced(() => act('/pm/proposals/' + encodeURIComponent(p.id) + '/confirm', edits || {},
    r => tr('สร้างงาน ') + ((r.task && r.task.taskId) || '') + tr(' แล้ว — ยังไม่ส่งให้ agent จนกว่าคุณจะอนุมัติเริ่มงานที่แท็บ งาน')))
  if (ok && st.pmEdit && st.pmEdit.id === p.id) {
    st.pmEdit = null
    if (st.view === 'pm') renderPM()
  }
  return ok
}

async function dismissProposal (p) {
  await spaced(() => act('/pm/proposals/' + encodeURIComponent(p.id) + '/dismiss', {}, () => tr('ไม่เอาข้อเสนอนี้แล้ว')))
}

// The edit form is built once and kept in st.pmEdit, so a poll that redraws
// the thread puts the same node back and nothing typed is lost.
function proposalForm (p, n) {
  const pick = (name, opts, cur) => {
    const sel = h('select', { name }, opts.map(([v, l]) => h('option', { value: v }, l)))
    sel.value = cur || opts[0][0]
    return sel
  }
  const area = (name, lines, rows) => {
    const ta = h('textarea', { name, rows: String(rows) })
    ta.value = (lines || []).join('\n')
    return ta
  }
  const f = h('form', { class: 'ppCard ppForm k-' + p.kind },
    h('div', { class: 'ppTop' }, h('b', null, n + '. ' + tr('แก้ข้อเสนอก่อนสร้างงาน'))),
    h('label', { class: 'wide' }, tr('ชื่องาน'), h('input', { name: 'title', required: 'required', maxlength: '300', value: p.title })),
    h('label', null, tr('โปรเจกต์'), h('input', { name: 'projectId', required: 'required', maxlength: '100', value: p.projectId })),
    h('label', null, tr('ให้ใครทำ'), pick('provider', [['', tr('อัตโนมัติ (ตาม quota)')], ['claude', 'Claude'], ['codex', 'Codex'], ['gemini', 'Gemini']], p.provider)),
    h('label', null, tr('ชนิดงาน'), pick('kind', taskKinds.map(k => [k, k]), p.kind)),
    h('label', { class: 'wide' }, tr('เกณฑ์ผ่าน (บรรทัดละข้อ)'), area('criteria', p.acceptanceCriteria, 4)),
    h('label', { class: 'wide' }, tr('แก้ได้เฉพาะ path (บรรทัดละข้อ · เว้นว่าง = ทั้ง repo)'), area('paths', p.allowedPaths, 2)),
    h('div', { class: 'ppActs wide' },
      h('button', { type: 'submit', class: 'pri' }, tr('ยืนยันสร้างงาน')),
      h('button', { type: 'button', onclick: () => { st.pmEdit = null; renderPM() } }, tr('ยกเลิกการแก้'))))
  f.addEventListener('submit', e => {
    e.preventDefault()
    const v = name => f.elements[name].value
    const lines = s => s.split('\n').map(x => x.trim()).filter(Boolean)
    confirmProposal(p, {
      title: v('title'),
      projectId: v('projectId'),
      provider: v('provider'),
      kind: v('kind'),
      acceptanceCriteria: lines(v('criteria')),
      allowedPaths: lines(v('paths'))
    })
  })
  return f
}

function pmRail (pm) {
  const ctx = pm.context || {}
  const projects = ctx.projects || []
  const agents = ctx.agents || []
  const open = openTasks()
  return h('aside', { class: 'pmRail' },
    h('h3', null, tr('บริบทและแผนงาน')),
    h('div', { class: 'pmCtx' },
      h('div', { class: 'pmCtxRow' }, h('span', null, tr('โครงการที่ PM รู้จัก')), h('b', null, projects.length ? projects.join(', ') : tr('ยังไม่มี'))),
      agents.map(a => h('div', { class: 'pmCtxRow' },
        h('span', null, 'Worker: ' + (providerTitle[a.provider] || a.provider)),
        h('b', { class: 'ag ' + a.state }, h('i', { class: 'dot' }), agentStateLabel[a.state] || tr('ไม่ทราบ'))))),
    h('h3', null, tr('งานปัจจุบัน (') + (st.tasks ? open.length : '?') + ')'),
    !st.tasks
      ? h('p', { class: 'note' }, tr('ไม่ทราบ — ระบบงานยังไม่เปิดบนเครื่องนี้'))
      : open.length ? open.slice(0, 6).map(taskRow) : h('p', { class: 'note' }, tr('ยังไม่มีงานที่เปิดอยู่')),
    h('h3', null, tr('แจ้งเตือน')),
    h('div', { class: 'pmNotice' },
      h('b', null, tr('ต้องยืนยันก่อนส่ง worker')),
      h('span', null, tr('PM แค่เสนอ — งานถูกสร้างเมื่อคุณกด “ยืนยันสร้างงาน” และถูกส่งให้ agent เมื่อคุณกด “อนุมัติเริ่มงาน” ที่แท็บ งาน'))),
    h('p', { class: 'note' }, tr('PM อ่านรูปแนบและไฟล์ในเครื่องไม่ได้ — เห็นเฉพาะข้อความ รายชื่อโครงการ งานที่เปิดอยู่ และสถานะ agent')),
    h('h3', null, 'SOW'),
    h('p', { class: 'note' }, tr('SOW (ไฟล์ .md ไม่เกิน 64 KB) ที่ออกแบบจากที่อื่น: PM ใช้เป็นแหล่งเดียวแล้วแตกเป็น PLAN.md')),
    sowPicker(),
    h('button', { type: 'button', class: 'ghost', disabled: pm.thinking || !(pm.messages || []).length, onclick: resetPM }, tr('เริ่มบทสนทนาใหม่')))
}

// Hands the PM a SOW (scope of work) file: saved as SOW.md in the PM state folder
function sowPicker () {
  const f = h('input', { type: 'file', accept: '.md,.txt,text/markdown,text/plain', hidden: true })
  f.onchange = async () => {
    const file = f.files && f.files[0]
    f.value = ''
    if (!file) return
    if (file.size > 64 * 1024) { toast(tr('SOW ใหญ่เกิน 64 KB'), true); return }
    let text
    try { text = await file.text() } catch (e) { toast(tr('อ่านไฟล์ไม่ได้'), true); return }
    await spaced(() => act('/pm/sow', { text }, () => tr('ส่ง SOW ให้ PM แล้ว')))
  }
  const template = async () => {
    try {
      const res = await fetch('/aiagent/api/sow-template', { headers: authHeaders(), cache: 'no-store' })
      if (!res.ok) throw new Error(String(res.status))
      const url = URL.createObjectURL(await res.blob())
      const a = h('a', { href: url, download: 'SOW_TEMPLATE.md' })
      document.body.append(a); a.click(); a.remove()
      setTimeout(() => URL.revokeObjectURL(url), 10000)
    } catch (e) { toast(tr('ดาวน์โหลดไม่สำเร็จ: ') + e.message, true) }
  }
  return h('div', { class: 'accRow' }, f,
    h('button', { type: 'button', class: 'ghost', onclick: () => f.click() }, tr('ส่ง SOW ให้ PM')),
    h('button', { type: 'button', class: 'ghost', onclick: template }, tr('ดาวน์โหลดแม่แบบ SOW')))
}

async function resetPM () {
  const ok = await confirmBox(tr('เริ่มบทสนทนาใหม่กับ PM'), tr('PM จะลืมบทสนทนานี้ และข้อเสนอที่ยังไม่ยืนยันจะหายจากหน้านี้ · งานที่สร้างไปแล้วยังอยู่ครบ'), '', tr('เริ่มใหม่'))
  if (!ok) return
  st.pmEdit = null
  await spaced(() => act('/pm/reset', {}, () => tr('เริ่มบทสนทนาใหม่แล้ว')))
}

// The composer with "PM กลาง" picked. Nothing is confirmed first: a message to
// the PM creates nothing and reaches no agent.
async function sendToPM (ta) {
  const text = expandPastes(ta.value).trim()
  if (!text) return
  if ((st.attach || []).length) { toast(tr('PM ยังอ่านรูปแนบไม่ได้ — เอารูปออกก่อน หรือส่งรูปให้ agent โดยตรง'), true); return }
  if (st.pm && st.pm.thinking) { toast(tr('PM ยังคิดคำตอบก่อนหน้าอยู่ — รอสักครู่'), true); return }
  const sendId = draftSendId(ta, 'pm\n' + text)
  const ok = await spaced(() => act('/pm/messages', { text, sendId }, () => tr('ส่งถึง PM แล้ว — กำลังคิด')))
  if (!ok) return
  forgetSendId(ta)
  // only this box's pastes: another composer may hold its own
  clearPastes(ta.value)
  ta.value = ''
  clearDraft()
  growText()
  st.pmStick = true
  if (st.view !== 'pm') goView('pm')
}

// ----- the review view -----
// One task at a time: what changed, read from the checkout, and the decision
// that only the user makes.
function renderTaskReview () {
  const box = $('review')
  const pages = openPages()
  const listed = pages.length || shownRequests(st.actions || []).length || st.revAll
  if (!st.tasks) {
    // drawn again only for news or a new minute: a poll must not shut an open choice
    const key = JSON.stringify(['pages', isUser(), st.reviews, st.actions, st.revAll, Math.floor(Date.now() / 60000)])
    if (key === st.rvKey && box.childElementCount) return
    st.rvKey = key
    // users have no task board: their review tab is the pages agents filed
    if (isUser()) { box.replaceChildren(reviewFilter(renderTaskReview), reviewList(st.revAll, true)); return }
    box.replaceChildren(reviewFilter(renderTaskReview), listed ? reviewList(st.revAll) : '', h('div', { class: 'tasksEmpty' }, tr('ระบบงานยังไม่เปิดบนเครื่องนี้ — อัปเดต aiagent แล้ว restart service')))
    return
  }
  const byNew = (a, b) => (a.updatedAt < b.updatedAt ? 1 : -1)
  const waiting = st.tasks.filter(t => t.status === 'awaitingReview').sort(byNew)
  const done = st.revAll ? st.tasks.filter(t => t.status === 'completed').sort(byNew) : []
  if (st.rvOpen && !st.tasks.some(t => t.taskId === st.rvOpen)) st.rvOpen = null
  if (!st.rvOpen && waiting.length) st.rvOpen = waiting[0].taskId
  const cur = st.tasks.find(t => t.taskId === st.rvOpen)
  const want = cur ? cur.taskId + '@' + cur.updatedAt : ''
  const have = st.rvData && cur && st.rvData.task.taskId === cur.taskId ? st.rvData : null
  const running = have && have.advisory && have.advisory.state === 'running'
  // The diff is read from git, so it is fetched when the task changes and
  // while a second opinion is on its way — not on every poll.
  if (cur && !st.rvLoading && (st.rvFor !== want || running)) loadTaskReview(want, cur.taskId)
  const key = JSON.stringify([waiting.map(t => [t.taskId, t.title]), done.map(t => t.taskId), (st.revAll ? st.reviews || [] : pages).map(r => [r.id, r.title, r.status]), st.actions, st.revAll, st.rvOpen, st.rvErr, have, running && ago(have.advisory.at)])
  if (key === st.rvKey && box.childElementCount) return
  st.rvKey = key
  const card = t => h('button', {
    type: 'button',
    class: 'tcard s-' + t.status + (st.rvOpen === t.taskId ? ' sel' : ''),
    onclick: () => { st.rvOpen = t.taskId; renderTaskReview() }
  },
  h('div', { class: 'tcardTop' }, h('span', { class: 'tid' }, t.taskId), taskPill(t.status)),
  h('div', { class: 'ttitle' }, t.title),
  h('div', { class: 'tmeta' }, t.projectId + (t.provider ? ' · ' + t.provider : '') + ' · ' + ago(t.updatedAt)))
  const list = h('div', { class: 'rvList' },
    h('h2', null, tr('รอคุณตรวจ (') + (waiting.length + pages.length) + ')'),
    reviewFilter(renderTaskReview),
    waiting.length ? waiting.map(card) : pages.length ? null : h('div', { class: 'tasksEmpty' }, tr('ไม่มีงานรอตรวจ — งานจะมาที่นี่เมื่อ agent รายงานว่าเสร็จและระบบตรวจขั้นแรกผ่าน')),
    listed ? reviewList(st.revAll) : null,
    done.length ? h('h3', null, tr('อนุมัติแล้วล่าสุด')) : null,
    done.map(card))
  let detail
  if (!cur) detail = h('div', { class: 'tasksEmpty' }, tr('เลือกงานทางซ้ายเพื่อดูสิ่งที่เปลี่ยน'))
  else if (have) detail = reviewDetail(have)
  else if (st.rvErr && st.rvFor === want) detail = h('div', { class: 'rvCard unknown' }, h('b', null, tr('ไม่ทราบ — อ่านหน้ารีวิวของงานนี้ไม่ได้')), h('div', null, st.rvErr))
  else detail = h('div', { class: 'tasksEmpty' }, tr('กำลังอ่าน diff จาก checkout…'))
  box.replaceChildren(h('div', { class: 'rvCols' }, list, h('div', { class: 'rvMain' }, detail)))
}

async function loadTaskReview (want, id) {
  st.rvLoading = true
  try {
    st.rvData = await api('/tasks/' + encodeURIComponent(id) + '/review')
    st.rvErr = ''
  } catch (e) {
    st.rvLoading = false
    if (e.message === 'auth') return
    st.rvData = null
    st.rvErr = e.message
  }
  st.rvFor = want
  st.rvLoading = false
  if (st.view === 'review') renderTaskReview()
}

const baseLabel = {
  current: ['ok', tr('ฐานตรงกับ mainline ล่าสุด')],
  behind: ['warn', tr('ฐานเก่ากว่า mainline — มี commit ใหม่กว่าที่งานนี้ยังไม่มี')],
  diverged: ['warn', tr('ฐานแยกจาก mainline')],
  unknown: ['unknown', tr('ไม่ทราบ')]
}
const testsLabel = {
  passed: ['ok', tr('เทสต์ผ่าน')],
  notRun: ['warn', tr('ไม่ได้รันเทสต์')],
  unknown: ['unknown', tr('ไม่ทราบ')]
}
const severityLabel = { info: tr('ข้อสังเกต'), warn: tr('ควรดู'), risk: tr('เสี่ยง') }
const shortSha = s => (s ? s.slice(0, 10) : '—')

function reviewDetail (d) {
  const t = d.task
  const a = d.attempt
  const fact = (title, state, label, detail) => h('div', { class: 'rvCard ' + state }, h('small', null, title), h('b', null, label), detail ? h('div', { class: 'tmeta' }, detail) : null)
  const [testCls, testText] = testsLabel[d.tests.state] || testsLabel.unknown
  const [baseCls, baseText] = baseLabel[d.base.state] || baseLabel.unknown
  const guarded = (d.files || []).filter(f => f.protected)
  const baseDetail = [d.base.commit ? tr('ฐาน ') + shortSha(d.base.commit) : '', d.base.mainlineRef ? d.base.mainlineRef + ' ' + shortSha(d.base.mainlineCommit) : ''].filter(Boolean).join(' · ')
  return h('section', { class: 'rvDetail' },
    h('div', { class: 'tcardTop' }, h('span', { class: 'tid' }, t.taskId), taskPill(t.status), t.kind ? h('span', { class: 'ppKind' }, t.kind) : null),
    h('h3', null, t.title),
    h('div', { class: 'tmeta' }, t.projectId +
      (a ? ' · ' + (providerTitle[a.provider] || a.provider || '—') + ' · ' + (a.workspace || '—') + ' · ' + a.attemptId + ' · commit ' + shortSha(a.commit) : tr(' · ยังไม่มีความพยายามที่รายงาน commit'))),
    reviewDecision(d, guarded),
    h('div', { class: 'rvFacts' },
      fact(tr('เทสต์'), testCls, testText, d.tests.detail),
      fact(tr('ฐานของงาน'), baseCls, baseText, baseDetail),
      fact(tr('สแกนความปลอดภัย'), 'unknown', tr('ไม่ได้สแกน'), tr('ยังไม่มีตัวสแกนในระบบนี้ — ไม่ได้แปลว่าปลอดภัย')),
      d.diffError
        ? fact(tr('ไฟล์ที่ต้องให้คนดู'), 'unknown', tr('ไม่ทราบ'), tr('อ่าน diff ไม่ได้'))
        : guarded.length
          ? fact(tr('ไฟล์ที่ต้องให้คนดู'), 'warn', guarded.length + tr(' ไฟล์'), guarded.map(f => f.path).join(', '))
          : fact(tr('ไฟล์ที่ต้องให้คนดู'), 'ok', tr('ไม่มี'), '')),
    t.riskLabels && t.riskLabels.length ? h('div', { class: 'twarn' }, tr('งานนี้ติดป้ายความเสี่ยง: ') + t.riskLabels.join(', ')) : null,
    h('h4', null, tr('เกณฑ์ผ่าน')),
    h('ul', { class: 'rvCriteria' }, (t.acceptanceCriteria || []).map(c => h('li', null, c))),
    t.allowedPaths && t.allowedPaths.length ? h('div', { class: 'tmeta' }, tr('แก้ได้เฉพาะ: ') + t.allowedPaths.join(', ')) : null,
    advisoryCard(d),
    reviewFiles(d),
    reviewDiff(d))
}

// The reason box is one node kept across redraws, like the PM edit form.
function reviewReason (id) {
  if (!st.rvReason || st.rvReason.id !== id) {
    st.rvReason = { id, el: h('textarea', { rows: '2', maxlength: '2000', placeholder: tr('เหตุผล — ต้องมีเมื่อขอแก้ · agent จะได้รู้ว่าต้องแก้อะไร') }) }
  }
  return st.rvReason.el
}

function reviewDecision (d, guarded) {
  const t = d.task
  if (t.status !== 'awaitingReview') {
    return h('div', { class: 'rvDecide past' }, tr('งานนี้อยู่ในสถานะ “') + (taskStatusLabel[t.status] || t.status) + tr('” — ดูย้อนหลังได้ ไม่มีอะไรให้ตัดสิน'))
  }
  const reason = reviewReason(t.taskId)
  const decide = async to => {
    const why = reason.value.trim()
    if (to === 'queued' && !why) {
      toast(tr('ขอแก้ต้องบอกเหตุผล — agent จะได้รู้ว่าต้องแก้อะไร'), true)
      reason.focus()
      return
    }
    if (to === 'completed') {
      const flags = [
        d.diffError ? tr('• ไม่ทราบว่าเปลี่ยนอะไร — อ่าน diff ไม่ได้') : '',
        d.tests.state !== 'passed' ? tr('• ไม่มีหลักฐานว่าเทสต์ผ่าน') : '',
        d.base.state !== 'current' ? tr('• ฐานของงานไม่ตรงกับ mainline ล่าสุด หรือไม่ทราบ') : '',
        guarded.length ? tr('• แตะไฟล์ที่ต้องให้คนดู: ') + guarded.map(f => f.path).join(', ') : '',
        tr('• ไม่ได้สแกนความปลอดภัย')
      ].filter(Boolean).join('\n')
      const ok = await confirmBox(tr('อนุมัติว่างานนี้เสร็จแล้ว'), t.taskId + ' · ' + t.title + tr(' — การอนุมัติไม่ใช่การ deploy และไม่ merge ให้'), flags, tr('อนุมัติ'))
      if (!ok) return
    }
    const sent = await spaced(() => act('/tasks/' + encodeURIComponent(t.taskId) + '/transition', { to, reason: why }, () => t.taskId + ' → ' + taskStatusLabel[to]))
    if (sent) {
      st.rvReason = null
      st.rvOpen = null
    }
  }
  return h('div', { class: 'rvDecide' },
    h('h4', null, tr('การตัดสินใจของคุณ')),
    reason,
    h('div', { class: 'ppActs' },
      h('button', { type: 'button', class: 'pri', onclick: () => decide('completed') }, tr('อนุมัติ — เสร็จแล้ว')),
      h('button', { type: 'button', class: 'warn', onclick: () => decide('queued') }, tr('ขอแก้ — ส่งกลับเข้าคิว')),
      h('span', { class: 'tmeta' }, tr('มีแต่คุณที่อนุมัติได้ · การอนุมัติไม่ใช่การ deploy'))))
}

function advisoryCard (d) {
  const adv = d.advisory
  const t = d.task
  const ask = label => h('button', {
    type: 'button',
    disabled: !!d.diffError,
    title: d.diffError ? tr('ไม่มี diff ให้อ่าน') : '',
    onclick: async () => {
      const ok = await spaced(() => act('/tasks/' + encodeURIComponent(t.taskId) + '/advisory', {}, () => tr('ขอความเห็นที่สองแล้ว — กำลังอ่าน diff')))
      if (ok) st.rvFor = ''
    }
  }, label)
  let body
  if (!d.advisoryAvailable) {
    body = [h('div', { class: 'tmeta' }, tr('ยังไม่เปิด — ต้องเปิด PM กลางบนเครื่องนี้ก่อน'))]
  } else if (!adv) {
    body = [h('div', { class: 'tmeta' }, tr('ยังไม่ได้ขอ — ให้ AI อีกตัวอ่าน diff แล้วบอกว่าควรดูตรงไหน')), ask(tr('ขอความเห็นที่สอง'))]
  } else if (adv.state === 'running') {
    body = [h('div', { class: 'pmBubble thinking' }, h('i', { class: 'dot' }), tr('กำลังอ่าน diff… เริ่ม ') + ago(adv.at))]
  } else if (adv.state === 'failed') {
    body = [h('div', { class: 'twarn' }, tr('ขอความเห็นไม่สำเร็จ: ') + (adv.error || tr('ไม่ทราบสาเหตุ'))), ask(tr('ขออีกครั้ง'))]
  } else {
    const adv2 = adv.advice || {}
    const concerns = adv2.concerns || []
    const checks = adv2.checks || []
    body = [
      h('p', null, adv2.summary || ''),
      concerns.length
        ? h('ul', { class: 'rvConcerns' }, concerns.map(c => h('li', { class: 'sev-' + c.severity },
          h('span', { class: 'sev' }, severityLabel[c.severity] || c.severity), c.file ? h('code', null, c.file) : null, ' ', c.note)))
        : h('div', { class: 'tmeta' }, tr('ไม่มีข้อสังเกต — ไม่ได้แปลว่าไม่มีปัญหา')),
      checks.length ? h('div', null, h('b', null, tr('ลองเองก่อนตัดสินใจ')), h('ul', null, checks.map(c => h('li', null, c)))) : null,
      h('div', { class: 'pmFoot' },
        adv.call && adv.call.skill ? h('span', { class: 'pmSkill' }, tr('ทักษะ: ') + adv.call.skill + ' ' + adv.call.version) : null,
        h('time', null, fmtTime(adv.at)),
        ask(tr('ขอใหม่')))
    ]
  }
  return h('div', { class: 'rvAdvisory' },
    h('h4', null, tr('คำแนะนำ (advisory) — ไม่ใช่ผู้ตัดสิน')),
    body,
    h('div', { class: 'tmeta' }, tr('ความเห็นจาก AI ที่อ่าน diff อย่างเดียว ไม่ได้รันโค้ด · คุณเป็นคนตัดสิน')))
}

function reviewFiles (d, root) {
  if (d.diffError) {
    return h('div', { class: 'rvCard unknown wide' }, h('small', null, tr('ไฟล์ที่เปลี่ยน')), h('b', null, tr('ไม่ทราบ — อ่าน diff ไม่ได้')), h('div', { class: 'tmeta' }, d.diffError))
  }
  const files = d.files || []
  const jump = path => {
    for (const el of (root || $('review')).querySelectorAll('.rvDiff .f')) {
      if (el.dataset.file === path) { el.scrollIntoView({ block: 'start' }); return }
    }
  }
  return h('div', null,
    h('h4', null, tr('ไฟล์ที่เปลี่ยน (') + files.length + ')'),
    files.length
      ? h('ul', { class: 'rvFiles' }, files.map(f => h('li', null,
        h('button', { type: 'button', class: 'ghost', onclick: () => jump(f.path) }, h('code', null, f.path)),
        f.binary ? h('span', { class: 'tmeta' }, 'binary') : [h('span', { class: 'add' }, '+' + f.added), h('span', { class: 'del' }, '−' + f.deleted)],
        f.protected ? h('span', { class: 'sev' }, tr('ต้องให้คนดู')) : null)))
      : h('div', { class: 'tmeta' }, tr('commit นี้ไม่ได้เปลี่ยนไฟล์ใด')))
}

function reviewDiff (d) {
  if (d.diffError) return null
  if (!d.diff) return h('div', { class: 'tmeta' }, tr('ไม่มีบรรทัดที่เปลี่ยน'))
  const pre = h('pre', { class: 'rvDiff' })
  for (const line of d.diff.split('\n')) {
    let cls = ''
    if (line.startsWith('diff --git ')) cls = 'f'
    else if (line.startsWith('@@')) cls = 'hunk'
    else if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('index ')) cls = 'meta'
    else if (line.startsWith('+')) cls = 'add'
    else if (line.startsWith('-')) cls = 'del'
    const row = h('span', { class: cls }, line || ' ')
    if (cls === 'f') {
      const at = line.lastIndexOf(' b/')
      if (at > 0) row.dataset.file = line.slice(at + 3)
    }
    pre.append(row)
  }
  return h('div', null,
    h('h4', null, 'diff'),
    d.diffTruncated ? h('div', { class: 'twarn' }, tr('diff ยาวเกินที่หน้านี้แสดง — เห็นเฉพาะส่วนต้น ดูทั้งหมดด้วย git diff ใน workspace')) : null,
    pre)
}

// Run last: these use the const bindings declared above them, which are in the
// temporal dead zone until this point in the script. Calling them earlier
// threw a ReferenceError before the page had drawn anything.
enhanceDialogs()
initPanelResize()
