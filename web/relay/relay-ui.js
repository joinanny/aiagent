// The "Relay (test)" panel (slice W2). Loaded by app.js only when the Relay (test) switch is on, after
// relay-client.js. TEST PATH ONLY: test data, GET /me and /snapshot, no mutation, nothing real over it.
// Plain DOM, no inline handlers or style attributes (CSP). No secret is written to the DOM: the panel shows
// the 6-digit code, a status and the server's JSON answer, never the ticket, token or any key.
// Slice W3: with the switch on and a pairing stored, the page takes its live events (GET /events) over the relay
// instead of EventSource (app.js asks attachEvents); the panel shows the stream's state. One stream per tab, and
// one tab per signed-in user at a time (a Web Lock); the other tabs keep the normal stream.
// The panel belongs to one signed-in user: app.js calls reset() on sign-out, on a change of user and when the
// switch goes off, which closes the connection and drops everything held in memory.
/* global AiagentRelay, tr, h */
(function () {
  'use strict'
  let client = null
  let who = ''
  let ownServerId = '' // this page's own server id (GET /me relayServerId): a link for another server is refused
  let dlg = null
  let body = null
  let lastResult = null
  let busy = false
  let note = ''
  let pending = null // {link, serverId, relayHost, replaces}: a link from the address bar, waiting for a click
  let evCtl = null // the client's event stream controller while this tab owns the stream
  let evHooks = null // {onEvent, onStatus} of app.js
  let evRelease = null // releases this tab's Web Lock for the stream
  let evStatus = { state: 'off', class: '', retryInMs: 0 }
  let evOther = false // another tab holds the stream
  let evGen = 0
  let clientReady = Promise.resolve()

  const MAX_SHOWN = 4000

  function errorText (cls) {
    switch (cls) {
      case 'bad_link': return tr('ลิงก์ไม่ถูกต้อง วางใหม่อีกครั้ง')
      case 'wrong_server': return tr('ลิงก์นี้ทำไว้สำหรับเซิร์ฟเวอร์อื่น ไม่ใช่เซิร์ฟเวอร์ที่ให้หน้านี้ จึงไม่จับคู่')
      case 'already_paired': return tr('เบราว์เซอร์นี้จับคู่ไว้แล้ว ลืมการจับคู่เดิมก่อน')
      case 'handshake': return tr('รหัสจับคู่ผิดหรือถูกใช้ไปแล้ว ขอลิงก์ใหม่จากเจ้าของ')
      case 'refused':
      case 'closed': return tr('เจ้าของไม่ยืนยัน หรือเลข 6 หลักไม่ตรง')
      case 'timeout': return tr('รอนานเกินไป')
      case 'connect': return tr('เชื่อมต่อรีเลย์ไม่ได้')
      case 'route': return tr('เซิร์ฟเวอร์ไม่มี route นี้ (404)')
      default: return tr('ไม่สำเร็จ')
    }
  }

  function stateBadge (s) {
    const text = {
      unsupported: tr('ไม่รองรับเบราว์เซอร์นี้'),
      not_paired: tr('ยังไม่ได้จับคู่'),
      pairing: tr('กำลังจับคู่…'),
      sas: tr('รอเจ้าของยืนยัน'),
      connecting: tr('กำลังเชื่อมต่อ…'),
      connected: tr('เชื่อมต่อแล้ว'),
      revoked: tr('ถูกเพิกถอนแล้ว'),
      lost: tr('เชื่อมต่อล้มเหลวหรือถูกเพิกถอน'),
      failed: tr('ไม่สำเร็จ')
    }[s] || s
    return h('span', { class: 'relayState relayState-' + s, 'data-state': s, role: 'status' }, text)
  }

  // what the stream's state says in words (state names are the eventstream.mjs ones)
  const EV_TEXT = () => ({
    off: tr('ปิดอยู่'),
    opening: tr('กำลังเปิดสตรีม…'),
    streaming: tr('กำลังรับข้อมูลสด'),
    reconnecting: tr('กำลังเชื่อมต่อใหม่'),
    revoked: tr('ถูกเพิกถอนแล้ว'),
    failed: tr('หยุดแล้ว')
  })
  function eventsReason (st) {
    if (st.state === 'reconnecting') {
      const wait = tr('เชื่อมต่อใหม่ใน') + ' ' + Math.max(1, Math.round((st.retryInMs || 0) / 1000)) + ' s'
      return st.class === 'busy' ? tr('รีเลย์ขอให้รอ (1013)') + ' · ' + wait : wait
    }
    if (st.state === 'failed') {
      if (st.class === 'refused') return tr('รีเลย์ไม่รับการเชื่อมต่อ หรืออุปกรณ์ถูกเพิกถอนแล้ว')
      if (st.class === 'gave_up') return tr('ล้มเหลวหลายครั้งติดกัน จึงหยุด')
      if (st.class === 'not_paired') return tr('ยังไม่ได้จับคู่')
    }
    return ''
  }
  function eventsRow () {
    const row = [h('span', { class: 'relayEvLabel' }, tr('ข้อมูลสดผ่านรีเลย์')), h('span', { class: 'relayEvState relayEvState-' + evStatus.state, id: 'relayEventsState', 'data-state': evStatus.state, role: 'status' }, EV_TEXT()[evStatus.state] || evStatus.state)]
    const out = [h('div', { class: 'relayRow relayEvRow' }, ...row)]
    const why = eventsReason(evStatus)
    if (why) out.push(h('p', { class: 'note relayEvWhy', id: 'relayEventsWhy' }, why))
    if (evStatus.state === 'failed' && evCtl) out.push(h('div', { class: 'relayRow' }, h('button', { type: 'button', class: 'ghost', id: 'relayEventsRetry', onclick: () => { try { evCtl.start() } catch (e) { /* stopped */ } } }, tr('ลองใหม่'))))
    return out
  }

  async function run (fn) {
    if (busy) return
    busy = true
    note = ''
    render()
    // lost and revoked already say what happened in their own alert; a second, generic line would mislead
    try { await fn() } catch (e) { note = (client.state === 'lost' || client.state === 'revoked') ? '' : errorText(e && e.class) }
    busy = false
    render()
  }

  function render () {
    if (!body || !client) return
    const s = client.state
    const kids = [
      h('p', { class: 'note relayTestNote' }, tr('ทดสอบเท่านั้น: ใช้ข้อมูลทดสอบ ห้ามใช้ข้อมูลจริงของลูกค้า')),
      h('div', { class: 'relayRow' }, stateBadge(s))
    ]
    if (pending) {
      // a link from the address bar: nothing is sent until the person clicks, and replacing needs its own warning
      kids.push(
        h('p', { class: 'relayMsg' }, tr('จับคู่กับเซิร์ฟเวอร์นี้ไหม')),
        h('p', { class: 'relayMsg' }, tr('รหัสเซิร์ฟเวอร์') + ': ', h('code', { class: 'relayId', id: 'relayPendingId' }, pending.serverId)),
        h('p', { class: 'relayMsg' }, tr('รหัสเซิร์ฟเวอร์ของหน้านี้') + ': ', h('code', { class: 'relayId', id: 'relayOwnId' }, ownServerId)),
        h('p', { class: 'relayMsg' }, tr('โฮสต์ของรีเลย์') + ': ', h('code', { class: 'relayId', id: 'relayPendingHost' }, pending.relayHost)),
        h('p', { class: 'note' }, tr('ลิงก์นี้มาจากที่อยู่ของหน้านี้ ตรวจรหัสเซิร์ฟเวอร์ก่อนกดจับคู่'))
      )
      if (pending.replaces) kids.push(h('p', { class: 'relayMsg bad', role: 'alert' }, tr('การจับคู่นี้จะแทนที่การจับคู่เดิมของเบราว์เซอร์นี้ และตัดการเชื่อมต่อเดิม')))
      kids.push(h('div', { class: 'relayRow' },
        h('button', { type: 'button', class: 'relayPair', id: 'relayConfirmPair', disabled: busy ? '' : null, onclick: () => { const p = pending; pending = null; run(async () => { await client.pair(p.link, { replace: p.replaces, onSas: () => render(), expectServerId: ownServerId }); changed() }) } }, tr('จับคู่')),
        h('button', { type: 'button', class: 'ghost', id: 'relayCancelPair', onclick: () => { pending = null; render() } }, tr('ยกเลิก'))))
      body.replaceChildren(...kids)
      return
    }
    if (s === 'unsupported') {
      kids.push(h('p', { class: 'relayMsg' }, tr('เบราว์เซอร์นี้ไม่มี X25519 ใน WebCrypto จึงใช้รีเลย์ทดสอบไม่ได้ (ไม่มีทางสำรอง) ใช้เบราว์เซอร์รุ่นใหม่')))
    } else if (s === 'not_paired' || s === 'failed') {
      if (note) kids.push(h('p', { class: 'relayMsg bad', role: 'alert' }, note))
      const input = h('input', { type: 'text', class: 'relayLink', id: 'relayLink', autocomplete: 'off', spellcheck: 'false', placeholder: tr('วางลิงก์จับคู่ที่ได้จากเจ้าของ'), 'aria-label': tr('ลิงก์จับคู่') })
      kids.push(
        h('label', { class: 'relayField', for: 'relayLink' }, h('span', null, tr('ลิงก์จับคู่')), input),
        h('div', { class: 'relayRow' }, h('button', {
          type: 'button',
          class: 'relayPair',
          disabled: busy ? '' : null,
          onclick: () => { const v = input.value; input.value = ''; run(async () => { await client.pair(v, { onSas: () => render(), expectServerId: ownServerId }); changed() }) }
        }, tr('จับคู่')))
      )
      if (evCtl && s === 'failed') kids.push(...eventsRow()) // the stream may be the reason the client is failed: say so
    } else if (s === 'pairing') {
      kids.push(h('p', { class: 'relayMsg' }, tr('กำลังจับคู่…')))
    } else if (s === 'sas') {
      kids.push(
        h('p', { class: 'relayMsg' }, tr('รหัส 6 หลัก (SAS)')),
        h('p', { class: 'relaySas', id: 'relaySas', 'aria-live': 'polite' }, client.detail.sas),
        h('p', { class: 'note' }, tr('บอกเลขนี้กับเจ้าของ แล้วให้เจ้าของพิมพ์ยืนยันที่หน้าเชื่อมต่อของเซิร์ฟเวอร์'))
      )
    } else if (s === 'connected' || s === 'connecting' || s === 'revoked' || s === 'lost') {
      if (s === 'revoked') kids.push(h('p', { class: 'relayMsg bad', role: 'alert' }, tr('เซิร์ฟเวอร์แจ้งว่าอุปกรณ์นี้ถูกเพิกถอนแล้ว จับคู่ใหม่ได้')))
      if (s === 'lost') kids.push(h('p', { class: 'relayMsg bad', role: 'alert' }, tr('เซิร์ฟเวอร์ไม่รับอุปกรณ์นี้อีกแล้ว หรือรีเลย์ปิดอยู่ จับคู่ใหม่ได้')))
      if (note) kids.push(h('p', { class: 'relayMsg bad', role: 'alert' }, note))
      const call = (path) => run(async () => { const r = await client.get(path); lastResult = { path, status: r.status, json: r.json } })
      kids.push(h('div', { class: 'relayRow' },
        h('button', { type: 'button', class: 'relayGet', id: 'relayGetMe', disabled: busy ? '' : null, onclick: () => call('/me') }, tr('โหลด /me')),
        h('button', { type: 'button', class: 'relayGet', id: 'relayGetSnapshot', disabled: busy ? '' : null, onclick: () => call('/snapshot') }, tr('โหลด /snapshot')),
        h('button', { type: 'button', class: 'ghost relayForget', id: 'relayForget', onclick: () => run(async () => { lastResult = null; await client.forget(); changed() }) }, tr('ลืมการจับคู่นี้'))
      ))
      if (evCtl) kids.push(...eventsRow())
      else if (evOther) kids.push(h('p', { class: 'note', id: 'relayEventsOther' }, tr('แท็บอื่นของเบราว์เซอร์นี้รับข้อมูลสดผ่านรีเลย์อยู่ หน้านี้ใช้ช่องทางปกติ')))
      if (lastResult) {
        let text = ''
        try { text = JSON.stringify(lastResult.json, null, 1) } catch (e) { text = '' }
        if (text.length > MAX_SHOWN) text = text.slice(0, MAX_SHOWN) + ' …'
        kids.push(h('p', { class: 'relayMsg', id: 'relayResultHead' }, 'GET ' + lastResult.path + ' → ' + lastResult.status), h('pre', { class: 'relayResult', id: 'relayResult' }, text))
      }
    }
    body.replaceChildren(...kids)
  }

  function build () {
    if (dlg) return
    body = h('div', { class: 'spBody relayBody' })
    dlg = h('dialog', { id: 'relayDlg', class: 'screenPop relayDlg' },
      h('div', { class: 'spHead' }, h('h2', null, 'Relay (test)'),
        h('form', { method: 'dialog' }, h('button', { class: 'ghost', 'aria-label': tr('ปิด') }, '✕'))),
      body)
    document.body.append(dlg)
  }

  async function open () {
    build()
    if (!dlg.open) dlg.showModal()
    render()
  }

  // changed tells app.js that the pairing appeared or went away, so the page picks the right event source
  function changed () {
    try { document.dispatchEvent(new CustomEvent('aiagent-relay-changed')) } catch (e) { /* no CustomEvent */ }
  }

  function ensureClient (identity) {
    if (client && who !== identity) reset() // never carry a client over to another user
    if (client) return clientReady // a second caller waits for the first one's init (the stored pairing is read once)
    const R = AiagentRelay
    who = identity
    client = R.createRelayClient({
      store: R.browserStore(identity),
      onState: () => render(),
      onEventsState: (s) => {
        evStatus = { state: s.state, class: s.class || '', retryInMs: s.retryInMs || 0 }
        render()
        if (evHooks) { try { evHooks.onStatus(evStatus) } catch (e) { /* the page's own handler */ } }
      }
    })
    clientReady = client.init().catch(() => {})
    return clientReady
  }

  // One tab per signed-in user holds the stream: a Web Lock named for the identity (role:name:osUser, no
  // secret). A tab that cannot take it (another tab has it) keeps the normal stream. Without the Locks API
  // there is no guard and every tab takes its own stream (the server caps a token at 4 streams).
  function takeLock (identity) {
    const L = typeof navigator !== 'undefined' && navigator.locks
    if (!L || typeof L.request !== 'function') return Promise.resolve(function () {})
    return new Promise(function (resolve) {
      L.request('aiagent-relay-events:' + identity, { ifAvailable: true }, function (lock) {
        if (!lock) { resolve(null); return undefined }
        return new Promise(function (release) { resolve(function () { release() }) }) // held until released
      }).catch(function () { resolve(function () {}) })
    })
  }

  function detachEvents () {
    if (evCtl) { try { evCtl.stop() } catch (e) { /* already stopped */ } }
    evCtl = null
    if (evRelease) { try { evRelease() } catch (e) { /* already released */ } }
    evRelease = null
    evHooks = null
    evStatus = { state: 'off', class: '', retryInMs: 0 }
    if (body) render()
  }

  // attachEvents(identity, {onEvent, onStatus}): the page's event source over the relay. Resolves to
  // {stop()} when this tab now owns the stream, or null: not paired, an unsupported browser, or another tab
  // holds it. The caller then keeps its normal EventSource. onEvent({name, data, id}) is called for each SSE event.
  async function attachEvents (identity, hooks) {
    const my = ++evGen
    detachEvents()
    await ensureClient(identity)
    if (my !== evGen || !client) return null
    if (client.state === 'not_paired' || client.state === 'unsupported') return null
    const release = await takeLock(identity)
    if (my !== evGen || !client) { if (release) release(); return null }
    if (!release) { evOther = true; if (body) render(); return null }
    evOther = false
    evRelease = release
    evHooks = hooks
    evCtl = client.events({ onEvent: (e) => { if (evHooks) evHooks.onEvent(e) } })
    evCtl.start()
    if (body) render()
    return Object.freeze({ stop: () => { if (my === evGen) { evGen++; detachEvents() } } })
  }

  // reset: sign-out, another user, the switch turned off. The connection is closed, the client and every
  // in-memory value (pending link, last answer, note) are dropped, the panel is removed. The stored pairing
  // stays in this user's own database.
  function reset () {
    evGen++ // an attach still waiting for the lock or the store gives up
    detachEvents() // the stream stops first, so nothing reconnects while the connection goes
    evOther = false
    if (client) { try { client.close() } catch (e) { /* already closed */ } }
    client = null
    who = ''
    ownServerId = ''
    lastResult = null
    pending = null
    note = ''
    busy = false
    if (dlg) { try { dlg.close() } catch (e) { /* not open */ } dlg.remove() }
    dlg = null
    body = null
  }

  // start(identity, fragment, ownId): ownId is the page's own relay server id; identity names the signed-in user (its own key store); fragment is a pairing
  // link from the address bar, which is only SHOWN for confirmation, never used without a click.
  async function start (identity, fragment, ownId) {
    ownServerId = typeof ownId === 'string' ? ownId : ''
    await ensureClient(identity)
    if (fragment) {
      try {
        const p = AiagentRelay.previewPairLink(fragment, { expectServerId: ownServerId })
        pending = { link: fragment, serverId: p.serverId, relayHost: p.relayHost, replaces: !!(await client.paired()) }
      } catch (e) { note = errorText(e && e.class) }
    }
    await open()
    if (!pending && client.state === 'connecting') run(() => client.connect())
  }

  window.AiagentRelayUI = Object.freeze({ start, open, reset, attachEvents, state: () => (client ? client.state : 'off'), eventsState: () => evStatus.state })
})()
