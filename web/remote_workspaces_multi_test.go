package web

import (
	"strings"
	"testing"
)

func TestNewSessionDialogListsEveryRemoteEntryFirstThenLocal(t *testing.T) {
	var got struct {
		Opts     []optOut `json:"opts"`
		Selected string   `json:"selected"`
		Idx      []string `json:"idx"`
	}
	runChipJSWith(t, remoteJSStub, []string{"remoteText", "remoteListOf", "syncNewSessionRemote", "openNewSession"}, `
st.snap = { workspaces: [{ name: 'work', dir: '/home/example-room/work', dirExists: true }],
  remoteWorkspace: { host: 'demo-host', path: '/home/demo_app' },
  remoteWorkspaces: [{ host: 'demo-host', path: '/home/demo_app' }, { host: 'demo-host', path: '/home/demo_app_api', label: 'API' }, { host: 'other', path: '/srv/x' }] }
openNewSession()
const s = els.nsWs
console.log(JSON.stringify({
  opts: s.options.map(o => ({ value: o.value, label: o.kids.join(''), host: o.dataset.host || '', path: o.dataset.path || '' })),
  idx: s.options.map(o => o.dataset.index || ''),
  selected: s.selectedOptions[0].value
}))`, &got)
	if len(got.Opts) != 4 {
		t.Fatalf("options = %+v", got.Opts)
	}
	want := []string{"remote:0|demo-host:/home/demo_app (remote, over ssh)", "remote:1|API · demo-host:/home/demo_app_api (remote, over ssh)", "remote:2|other:/srv/x (remote, over ssh)"}
	for i, w := range want {
		if o := got.Opts[i]; o.Value+"|"+o.Label != w {
			t.Errorf("option %d = %q, want %q", i, o.Value+"|"+o.Label, w)
		}
	}
	if got.Opts[1].Host != "demo-host" || got.Opts[1].Path != "/home/demo_app_api" || got.Opts[3].Value != "work" {
		t.Errorf("options = %+v", got.Opts)
	}
	if strings.Join(got.Idx, ",") != "0,1,2," {
		t.Errorf("indexes = %v", got.Idx)
	}
	if got.Selected != "remote:0" {
		t.Errorf("selected %q, want the first remote", got.Selected)
	}
}

func TestNewSessionDialogAdminShowsEachRoomsList(t *testing.T) {
	var got []optOut
	runChipJSWith(t, remoteJSStub, []string{"remoteText", "remoteListOf", "syncNewSessionRemote", "openNewSession"}, `
__user = false
st.snap = { workspaces: [], roomWorkspaces: [{ room: 'example-room', name: 'work', dir: '/home/example-room/work', dirExists: true }],
  roomRemotes: { 'example-room': [{ host: 'demo-host', path: '/home/demo_app' }, { host: 'demo-host', path: '/home/demo_app_api' }], other: [{ host: 'h2', path: '/srv/x' }] } }
openNewSession()
console.log(JSON.stringify(els.nsWs.options.map(o => ({ value: o.value, host: o.dataset.host || '', path: o.dataset.path || '', room: o.dataset.room || '' }))))`, &got)
	if len(got) != 4 || got[0].Value != "remote:0" || got[1].Value != "remote:1" || got[1].Path != "/home/demo_app_api" || got[1].Room != "example-room" || got[2].Value != "work" || got[3].Room != "other" {
		t.Fatalf("options = %+v", got)
	}
}

func TestRemoteLabelShownInChipAndText(t *testing.T) {
	var got []string
	stub := `function tr (s) { return s }
function h (tag, attrs, ...kids) { return { tag, attrs: attrs || {}, kids } }
`
	runChipJSWith(t, stub, []string{"remoteText", "remoteShown", "remoteChip", "remoteListOf"}, `
const a = remoteChip({ remoteWorkspace: { host: 'demo-host', path: '/home/demo_app_api', label: 'API' } })
const b = remoteChip({ remoteWorkspace: { host: 'demo-host', path: '/home/demo_app' } })
console.log(JSON.stringify([a.kids.join(''), b.kids.join(''), String(remoteListOf(null).length), String(remoteListOf({ host: 'a', path: '/b' }).length), String(remoteListOf([{ host: 'a', path: '/b' }, {}, null]).length)]))`, &got)
	if strings.Join(got, "|") != "⇄ demo-host:/home/demo_app_api (API)|⇄ demo-host:/home/demo_app|0|1|1" {
		t.Errorf("got %q", got)
	}
}

// A small DOM: elements are objects with a tree, so the editor can be driven
// the way a person does: type in a row, press add / remove / save.
const remoteEditorStub = `
function tr (s) { return s }
function h (tag, attrs, ...kids) {
  const a = attrs || {}
  const e = { tag, attrs: a, cls: a.class || '', kids: [], value: a.value || '', disabled: !!a.disabled, textContent: '', title: a.title || '', parent: null }
  e.append = (...k) => { for (const x of k.flat(Infinity)) { if (x == null || x === false) continue; if (typeof x === 'object') x.parent = e; e.kids.push(x) } }
  e.remove = () => { if (e.parent) e.parent.kids = e.parent.kids.filter(k => k !== e) }
  e.append(...kids)
  return e
}
function all (root, cls, out = []) { if (root && typeof root === 'object') { if ((root.cls || '').split(' ').includes(cls)) out.push(root); (root.kids || []).forEach(k => all(k, cls, out)) } return out }
const calls = []
let reply = null
async function api (path, o) { calls.push({ path, method: o && o.method, body: o && o.body }); if (reply instanceof Error) throw reply; return reply }
const toasts = []
function toast (m) { toasts.push(m) }
`

type editorOut struct {
	Rows    int      `json:"rows"`
	Count   string   `json:"count"`
	AddOff  bool     `json:"addOff"`
	RowErrs []string `json:"rowErrs"`
	Calls   []struct {
		Path   string                 `json:"path"`
		Method string                 `json:"method"`
		Body   map[string]interface{} `json:"body"`
	} `json:"calls"`
	Err    string   `json:"err"`
	Toasts []string `json:"toasts"`
	Vals   []string `json:"vals"`
}

func runEditor(t *testing.T, body string) editorOut {
	t.Helper()
	var got editorOut
	runChipJSWith(t, remoteEditorStub, []string{"remoteRowProblem", "remoteListOf", "remoteWorkspacesField"}, `
const snap = () => ({
  rows: all(f, 'remoteRow').length, count: all(f, 'remoteCount')[0].textContent, addOff: all(f, 'remoteAdd')[0].disabled,
  rowErrs: all(f, 'remoteRowErr').map(e => e.textContent), calls, err: all(f, 'remoteErr')[0].textContent, toasts,
  vals: all(f, 'remoteRow').map(r => [all(r, 'remoteHost')[0].value, all(r, 'remotePath')[0].value, all(r, 'remoteLabel')[0].value].join('|'))
})
const type = (row, cls, v) => { const i = all(row, cls)[0]; i.value = v; i.attrs.oninput() }
const press = cls => all(f, cls)[0].attrs.onclick()
`+body, &got)
	return got
}

func TestRemoteEditorShowsRowsCountAndKeepsOneHostWithSeveralPaths(t *testing.T) {
	got := runEditor(t, `
const f = remoteWorkspacesField('example-room', [{ host: 'demo-host', path: '/home/demo_app', label: 'main' }, { host: 'demo-host', path: '/home/demo_app_api' }])
console.log(JSON.stringify(snap()))`)
	if got.Rows != 2 || got.Count != "remote ที่ตั้งไว้: 2 / 10" || got.AddOff {
		t.Fatalf("%+v", got)
	}
	if strings.Join(got.Vals, ",") != "demo-host|/home/demo_app|main,demo-host|/home/demo_app_api|" {
		t.Errorf("rows = %v", got.Vals)
	}
	if got.RowErrs[0] != "" || got.RowErrs[1] != "" {
		t.Errorf("one host with two paths is fine: %v", got.RowErrs)
	}
}

func TestRemoteEditorAddIsDisabledAtTenAndRemoveFreesIt(t *testing.T) {
	got := runEditor(t, `
const f = remoteWorkspacesField('r', [])
for (let i = 0; i < 12; i++) press('remoteAdd')
const full = snap()
all(f, 'remoteRm')[3].attrs.onclick()
console.log(JSON.stringify(Object.assign(snap(), { vals: [String(full.rows), String(full.addOff), full.count] })))`)
	if strings.Join(got.Vals, ",") != "10,true,remote ที่ตั้งไว้: 10 / 10" {
		t.Errorf("at the limit: %v", got.Vals)
	}
	if got.Rows != 9 || got.AddOff || got.Count != "remote ที่ตั้งไว้: 9 / 10" {
		t.Errorf("after remove: %+v", got)
	}
}

func TestRemoteEditorInlineErrorsAndNoRequestWhenARowIsWrong(t *testing.T) {
	got := runEditor(t, `
const f = remoteWorkspacesField('r', [{ host: 'a', path: '/srv' }])
for (let i = 0; i < 5; i++) press('remoteAdd')
const rows = all(f, 'remoteRow')
type(rows[1], 'remoteHost', '-oProxyCommand=x'); type(rows[1], 'remotePath', '/srv')
type(rows[2], 'remoteHost', 'b'); type(rows[2], 'remotePath', '/a/../b')
type(rows[3], 'remoteHost', 'a'); type(rows[3], 'remotePath', '/srv/')
type(rows[4], 'remoteHost', 'c'); type(rows[4], 'remotePath', '/ok'); type(rows[4], 'remoteLabel', 'bad;label')
press('remoteSave')
setTimeout(() => console.log(JSON.stringify(snap())), 10)`)
	if len(got.Calls) != 0 {
		t.Fatalf("a wrong row was sent: %+v", got.Calls)
	}
	if len(got.RowErrs) != 6 || got.RowErrs[0] != "" || !strings.HasPrefix(got.RowErrs[1], "host ไม่ถูกต้อง") || !strings.HasPrefix(got.RowErrs[2], "path ห้ามมี") || !strings.HasPrefix(got.RowErrs[3], "ซ้ำกับแถวก่อนหน้า") || !strings.HasPrefix(got.RowErrs[4], "label ใช้ได้เฉพาะ") {
		t.Fatalf("row errors = %q", got.RowErrs)
	}
	if got.RowErrs[5] != "" || got.Err == "" {
		t.Errorf("the empty row is no error and the form says to fix: %q / %q", got.RowErrs[5], got.Err)
	}
}

func TestRemoteEditorSavesTheWholeListAndSkipsEmptyRows(t *testing.T) {
	got := runEditor(t, `
reply = { remoteWorkspaces: [{ host: 'a', path: '/srv', label: 'S' }, { host: 'a', path: '/srv/api' }] }
const f = remoteWorkspacesField('example-room', [{ host: 'a', path: '/srv' }])
for (let i = 0; i < 3; i++) press('remoteAdd')
const rows = all(f, 'remoteRow')
type(rows[0], 'remoteLabel', ' S ')
type(rows[1], 'remoteHost', ' a '); type(rows[1], 'remotePath', ' /srv/api ')
press('remoteSave')
setTimeout(() => console.log(JSON.stringify(snap())), 10)`)
	if len(got.Calls) != 1 || got.Calls[0].Path != "/rooms/example-room/remote-workspaces" || got.Calls[0].Method != "PUT" {
		t.Fatalf("calls = %+v", got.Calls)
	}
	es, _ := got.Calls[0].Body["entries"].([]interface{})
	if len(es) != 2 {
		t.Fatalf("entries = %v (the empty rows must be skipped)", es)
	}
	e0, _ := es[0].(map[string]interface{})
	e1, _ := es[1].(map[string]interface{})
	if e0["host"] != "a" || e0["path"] != "/srv" || e0["label"] != "S" || e1["host"] != "a" || e1["path"] != "/srv/api" || e1["label"] != nil {
		t.Errorf("entries = %v", es)
	}
	if got.Rows != 2 || len(got.Toasts) != 1 {
		t.Errorf("rows are redrawn from the answer: %+v", got)
	}
}

func TestRemoteEditorEmptyListMeansNoneAndServerErrorsShow(t *testing.T) {
	got := runEditor(t, `
reply = { remoteWorkspaces: [] }
const f = remoteWorkspacesField('r', [{ host: 'a', path: '/srv' }])
all(f, 'remoteRm')[0].attrs.onclick()
press('remoteSave')
setTimeout(() => {
  reply = new Error('ห้องนี้ไม่มี remote workspace')
  press('remoteAdd')
  type(all(f, 'remoteRow')[0], 'remoteHost', 'h'); type(all(f, 'remoteRow')[0], 'remotePath', '/p')
  press('remoteSave')
  setTimeout(() => console.log(JSON.stringify(snap())), 10)
}, 10)`)
	if len(got.Calls) != 2 {
		t.Fatalf("calls = %+v", got.Calls)
	}
	if es, ok := got.Calls[0].Body["entries"].([]interface{}); !ok || len(es) != 0 {
		t.Errorf("an empty list must be sent as entries: [] (%v)", got.Calls[0].Body)
	}
	if got.Err != "ห้องนี้ไม่มี remote workspace" || got.Rows != 1 {
		t.Errorf("server reason: %q rows %d", got.Err, got.Rows)
	}
}

func TestRemoteRowProblemMirrorsTheServer(t *testing.T) {
	var got []string
	runChipJSWith(t, "function tr (s) { return s }\n", []string{"remoteRowProblem"}, `
const c = (h, p, l) => remoteRowProblem({ host: h, path: p, label: l || '' }) ? 'bad' : 'ok'
console.log(JSON.stringify([c('', '', ''), c('demo-host', '/home/demo_app'), c('demo-host', '/home/demo_app/'), c('a', '/x', 'API server'),
  c('-v', '/x'), c('me@h', '/x'), c('h h', '/x'), c('h', 'x'), c('h', '/'), c('h', '/a//b'), c('h', '/a/./b'), c('h', '/a/..'), c('h', '/a b'), c('h', '/a;b'), c('h', "/a'b"), c('h', '/a$b'), c('h', '/x', 'a;b'), c('h', '/x', '-x'), c('', '/x'), c('h', ''), c('', '', 'only label'), c('a'.repeat(64), '/x'), c('h', '/' + 'a'.repeat(201)), c('h', '/x', 'a'.repeat(41))]))`, &got)
	want := "ok,ok,ok,ok" + strings.Repeat(",bad", 20)
	if strings.Join(got, ",") != want {
		t.Errorf("got %v", got)
	}
}

func TestRemoteEditorIsNarrowSafe(t *testing.T) {
	css := readWebFile(t, "styles.css")
	for _, w := range []string{".remoteRowIn", "@media (max-width: 640px)", "minmax(0, 1fr)", ".remoteRm { min-width: 36px; min-height: 36px"} {
		if !strings.Contains(css, w) {
			t.Errorf("styles.css lacks %q", w)
		}
	}
}
