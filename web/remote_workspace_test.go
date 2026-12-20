package web

import (
	"strings"
	"testing"
)

// A minimal DOM: elements are plain objects, selects keep their options.
const remoteJSStub = `
function tr (s) { return s }
function h (tag, attrs, ...kids) {
  const a = attrs || {}
  const el = { tag, attrs: a, dataset: {}, kids: kids.flat(Infinity).filter(k => k != null && k !== false), hidden: false, value: a.value || '', label: a.label }
  for (const k of Object.keys(a)) if (k.startsWith('data-')) el.dataset[k.slice(5)] = a[k]
  if (tag === 'option' || tag === 'optgroup') el.tagName = tag.toUpperCase()
  el.prepend = (...c) => { el.kids.unshift(...c) }
  return el
}
function makeSelect () {
  const s = { options: [], value: '', tagName: 'SELECT' }
  s.replaceChildren = (...kids) => {
    s.options = kids.flatMap(k => k.tagName === 'OPTGROUP' ? k.kids : [k])
    s.value = s.options.length ? s.options[0].value : ''
    s.selectedOptions = [s.options[0]]
  }
  Object.defineProperty(s, 'selectedOptions', { get () { return [s.options.find(o => o.value === s.value && !o.hidden) || s.options[0]] }, set () {}, configurable: true })
  return s
}
const els = { nsWs: makeSelect(), nsWt: { checked: true, disabled: false, dataset: {} }, nsWtRow: { hidden: false }, nsRemoteNote: { hidden: true }, nsErr: { textContent: '' }, nsGo: { disabled: false }, nsProv: { options: [], value: 'claude' }, nsModelRow: { hidden: false }, nsModel: { replaceChildren () {}, value: '' }, nsName: { value: '' }, nsPrompt: { value: '' }, newSessDlg: { showModal () { this.shown = true }, close () {} } }
function $ (id) { return els[id] }
let __user = true
function isUser () { return __user }
function api () { return Promise.resolve({ rules: {} }) }
const st = { snap: null, as: '' }
`

type optOut struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Host  string `json:"host"`
	Path  string `json:"path"`
	Room  string `json:"room"`
}

func TestNewSessionDialogOffersRemoteFirstAndSelected(t *testing.T) {
	var got struct {
		Opts      []optOut `json:"opts"`
		Selected  string   `json:"selected"`
		WtHidden  bool     `json:"wtHidden"`
		WtOff     bool     `json:"wtOff"`
		WtDisable bool     `json:"wtDisable"`
		Note      bool     `json:"noteHidden"`
	}
	runChipJSWith(t, remoteJSStub, []string{"remoteText", "remoteListOf", "syncNewSessionRemote", "openNewSession"}, `
st.snap = { workspaces: [{ name: 'work', dir: '/home/example-room/work', dirExists: true }], remoteWorkspace: { host: 'demo-host', path: '/home/demo_app' } }
openNewSession()
const s = els.nsWs
console.log(JSON.stringify({
  opts: s.options.map(o => ({ value: o.value, label: o.kids.join(''), host: o.dataset.host || '', path: o.dataset.path || '', room: o.dataset.room || '' })),
  selected: s.selectedOptions[0].value,
  wtHidden: els.nsWtRow.hidden, wtOff: !els.nsWt.checked, wtDisable: els.nsWt.disabled, noteHidden: els.nsRemoteNote.hidden
}))`, &got)
	if len(got.Opts) != 2 {
		t.Fatalf("options = %+v, want the remote one and the local folder", got.Opts)
	}
	if o := got.Opts[0]; o.Value != "remote:0" || o.Label != "demo-host:/home/demo_app (remote, over ssh)" || o.Host != "demo-host" || o.Path != "/home/demo_app" {
		t.Errorf("first option = %+v", o)
	}
	if got.Opts[1].Value != "work" {
		t.Errorf("second option = %+v", got.Opts[1])
	}
	if got.Selected != "remote:0" {
		t.Errorf("selected %q, want remote:0", got.Selected)
	}
	if !got.WtHidden || !got.WtOff || !got.WtDisable || got.Note {
		t.Errorf("worktree must be hidden, off and disabled for it: %+v", got)
	}
}

func TestNewSessionDialogWithoutRemoteIsAsBefore(t *testing.T) {
	var got struct {
		N        int    `json:"n"`
		Selected string `json:"selected"`
		WtHidden bool   `json:"wtHidden"`
		WtOn     bool   `json:"wtOn"`
	}
	runChipJSWith(t, remoteJSStub, []string{"remoteText", "remoteListOf", "syncNewSessionRemote", "openNewSession"}, `
st.snap = { workspaces: [{ name: 'work', dir: '/home/x/work', dirExists: true }] }
openNewSession()
console.log(JSON.stringify({ n: els.nsWs.options.length, selected: els.nsWs.selectedOptions[0].value, wtHidden: els.nsWtRow.hidden, wtOn: els.nsWt.checked }))`, &got)
	if got.N != 1 || got.Selected != "work" || got.WtHidden || !got.WtOn {
		t.Errorf("local-only dialog changed: %+v", got)
	}
}

// An admin at the top sees a room's remote workspace first inside that
// room's group, with the room to send it to.
func TestNewSessionDialogAdminRoomGroupsCarryRemote(t *testing.T) {
	var got []optOut
	runChipJSWith(t, remoteJSStub, []string{"remoteText", "remoteListOf", "syncNewSessionRemote", "openNewSession"}, `
__user = false
st.snap = { workspaces: [], roomWorkspaces: [{ room: 'example-room', name: 'work', dir: '/home/example-room/work', dirExists: true }],
  roomRemotes: { 'example-room': { host: 'demo-host', path: '/home/demo_app' }, other: [{ host: 'h2', path: '/srv/x' }] } }
openNewSession()
console.log(JSON.stringify(els.nsWs.options.map(o => ({ value: o.value, label: o.kids.join(''), host: o.dataset.host || '', path: o.dataset.path || '', room: o.dataset.room || '' }))))`, &got)
	if len(got) != 3 || got[0].Value != "remote:0" || got[0].Room != "example-room" || got[1].Value != "work" || got[2].Value != "remote:0" || got[2].Room != "other" {
		t.Fatalf("options = %+v", got)
	}
}

func TestSubmitNewSessionSendsRemoteTypeNotAPath(t *testing.T) {
	var got struct {
		Calls []struct {
			Path string                 `json:"path"`
			As   string                 `json:"as"`
			Body map[string]interface{} `json:"body"`
		} `json:"calls"`
	}
	stub := remoteJSStub + `
const calls = []
async function api (path, o) { calls.push({ path, as: o && o.as, body: o && o.body }); return { sessionId: 's' } }
function toast () {}
async function poll () {}
function select () {}
`
	runChipJSWith(t, stub+"\n"+asyncFn(t, "submitNewSession"), []string{"remoteText"}, `
(async () => {
  const mk = (value, ds) => ({ value, dataset: ds })
  els.nsWs.value = 'remote'
  Object.defineProperty(els.nsWs, 'selectedOptions', { value: [mk('remote:1', { remote: '1', host: 'demo-host', path: '/home/demo_app_api', index: '1', room: 'example-room' })], configurable: true })
  els.nsWt.checked = true
  await submitNewSession({ preventDefault () {} })
  Object.defineProperty(els.nsWs, 'selectedOptions', { value: [mk('work', {})], configurable: true })
  els.nsWs.value = 'work'
  await submitNewSession({ preventDefault () {} })
  console.log(JSON.stringify({ calls }))
})()`, &got)
	if len(got.Calls) != 2 {
		t.Fatalf("calls = %+v", got.Calls)
	}
	r := got.Calls[0]
	rem, _ := r.Body["remote"].(map[string]interface{})
	if r.Body["workspaceType"] != "remote" || rem["host"] != "demo-host" || rem["path"] != "/home/demo_app_api" || rem["index"] != float64(1) || r.Body["worktree"] != false || r.As != "example-room" {
		t.Errorf("remote request = %+v", r)
	}
	if _, has := r.Body["workspace"]; has {
		t.Errorf("a remote request carries a local workspace: %+v", r.Body)
	}
	l := got.Calls[1]
	if l.Body["workspace"] != "work" || l.Body["worktree"] != true || l.Body["workspaceType"] != nil {
		t.Errorf("local request = %+v", l)
	}
}

// asyncFn is `async function name` of app.js (jsFunc starts at "function").
func asyncFn(t *testing.T, name string) string {
	t.Helper()
	return "async " + jsFunc(t, readWebFile(t, "app.js"), name) + "\n}\n"
}

func TestRemoteChipAndText(t *testing.T) {
	var got []string
	stub := `function tr (s) { return s }
function h (tag, attrs, ...kids) { return { tag, attrs: attrs || {}, kids } }
`
	runChipJSWith(t, stub, []string{"remoteText", "remoteShown", "remoteChip"}, `
const c = remoteChip({ remoteWorkspace: { host: 'demo-host', path: '/home/demo_app' } })
console.log(JSON.stringify([remoteText({ host: 'a', path: '/b' }), remoteText(null), remoteText({ host: 'a' }), remoteChip({}) === null ? 'null' : 'chip', c.kids.join(''), c.attrs.class]))`, &got)
	want := []string{"a:/b", "", "", "null", "⇄ demo-host:/home/demo_app", "remoteChip"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestRemoteWorkspaceIsWiredIntoTheSettingsAndLists(t *testing.T) {
	app := readWebFile(t, "app.js")
	for fn, want := range map[string][]string{
		"remoteWorkspacesField": {"'/rooms/' + room + '/remote-workspaces'", "method: 'PUT'", "{ entries }", "err.textContent = e.message", "Remote workspaces (host · path · label)", "MAX = 10", "addBtn.disabled = rows.length >= MAX"},
		"openRulesEditor":       {"remote-workspaces", "d.room"},
		"rulesEditor":           {"remoteWorkspacesField(room, remote)"},
		"sessionCard":           {"remoteChip(sess)"},
	} {
		body := jsFunc(t, app, fn)
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %s", fn, w)
			}
		}
	}
	html := readWebFile(t, "index.html")
	if !strings.Contains(html, `id="nsWtRow"`) || !strings.Contains(html, `id="nsRemoteNote"`) {
		t.Error("the dialog has no worktree row id or remote note")
	}
	// the five languages know every new text
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		src := readWebFile(t, f)
		for _, k := range []string{"'Remote workspaces (host · path · label)'", "'remote, over ssh'", "'บันทึก remotes'", "'+ เพิ่ม remote'", "'ชื่อห้องไม่ถูกต้อง'", "'remote workspace ได้ไม่เกิน 10 รายการต่อห้อง'", "'รายการที่ '"} {
			if !strings.Contains(src, k) {
				t.Errorf("%s lacks %s", f, k)
			}
		}
	}
}
