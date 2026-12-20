// internal/world/remotews.go
//
// A room's remote workspaces (v1.32.8, many since v1.32.12): the room's
// agents work on ANOTHER machine, reached with `ssh <host>` using the user's
// own ssh config and key as before. An admin sets a list (at most 10) of
// {host, path, label?} per room, one host may have several paths; a new
// session is opened "on" exactly one of them.
//
// What the server does with it: validates it strictly, stores it with the
// room's rules (user-rules.json, 0600), and tells the agent, as instructions
// text only. What the server never does: connect to the host, read a key or an
// ssh config, put the values in a shell string, or trust a host/path a
// browser sent (it is compared with the stored value). The session itself
// starts in the room's own local default work folder.
package world

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
)

const (
	// the main service tells a room which remote workspace a new session is
	// for; a room trusts them as it trusts creatorHeader (only the main
	// service holds the room's token; a browser's own are never passed on)
	remoteHostHeader = "X-Aiagent-Remote-Host"
	remotePathHeader = "X-Aiagent-Remote-Path"
	// the chosen entry's label, and the room's other entries ("h:/p,h2:/p2")
	remoteLabelHeader = "X-Aiagent-Remote-Label"
	remoteAlsoHeader  = "X-Aiagent-Remote-Also"

	// a key an answer may carry to put words (counts only) in its audit record
	auditNoteKey = "_audit"

	// most entries one room may have
	maxRemoteEntries = 10
)

// RemoteWorkspace is an ssh Host alias and an absolute folder on that host,
// with an optional short label for the screens. Two entries are the same when
// host and path are equal (the label is only a name).
type RemoteWorkspace struct {
	Host  string `json:"host"`
	Path  string `json:"path"`
	Label string `json:"label,omitempty"`
}

func (r RemoteWorkspace) same(o RemoteWorkspace) bool { return r.Host == o.Host && r.Path == o.Path }

var (
	// a Host alias of ~/.ssh/config: never a user@, never a leading dash
	remoteHostRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	remotePathRE = regexp.MustCompile(`^/[A-Za-z0-9._/@+-]{1,200}$`)
	// a label is only shown: letters, digits, space . _ -
	remoteLabelRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,39}$`)
)

// cleanRemoteWorkspace validates host and path and gives the stored form
// (path without a trailing slash). Nothing here is ever quoted or escaped:
// what does not match is refused.
func cleanRemoteWorkspace(host, path string) (RemoteWorkspace, error) {
	host, path = strings.TrimSpace(host), strings.TrimSpace(path)
	if !remoteHostRE.MatchString(host) {
		return RemoteWorkspace{}, ErrBadRequest("host ต้องเป็นชื่อ Host ใน ssh config (A-Z a-z 0-9 . _ - ไม่เกิน 63 ตัว ขึ้นต้นด้วยตัวอักษรหรือตัวเลข)")
	}
	if len(path) > 1 {
		path = strings.TrimSuffix(path, "/")
	}
	if !remotePathRE.MatchString(path) {
		return RemoteWorkspace{}, ErrBadRequest("path ต้องเป็น path เต็มที่ขึ้นต้นด้วย / ใช้ได้เฉพาะ A-Z a-z 0-9 . _ / @ + - ไม่เกิน 200 ตัว")
	}
	for _, seg := range strings.Split(path[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return RemoteWorkspace{}, ErrBadRequest("path ห้ามมี .. หรือ . หรือ // ")
		}
	}
	return RemoteWorkspace{Host: host, Path: path}, nil
}

// cleanRemoteLabel: "" is no label; the rest is trimmed and must match.
func cleanRemoteLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label != "" && !remoteLabelRE.MatchString(label) {
		return "", ErrBadRequest("label ใช้ได้เฉพาะ A-Z a-z 0-9 เว้นวรรค . _ - ไม่เกิน 40 ตัว")
	}
	return label, nil
}

// cleanRemoteEntry is one entry as an admin sent it.
func cleanRemoteEntry(e RemoteWorkspace) (RemoteWorkspace, error) {
	rw, err := cleanRemoteWorkspace(e.Host, e.Path)
	if err != nil {
		return RemoteWorkspace{}, err
	}
	if rw.Label, err = cleanRemoteLabel(e.Label); err != nil {
		return RemoteWorkspace{}, err
	}
	return rw, nil
}

func indexOfRemote(list []RemoteWorkspace, rw RemoteWorkspace) int {
	for i, e := range list {
		if e.same(rw) {
			return i
		}
	}
	return -1
}

// cleanRemoteEntries validates a whole list, strictly: the first bad entry,
// a repeated host+path or more than maxRemoteEntries refuses the list. The
// order is kept.
func cleanRemoteEntries(in []RemoteWorkspace) ([]RemoteWorkspace, error) {
	if len(in) > maxRemoteEntries {
		return nil, ErrBadRequest("remote workspace ได้ไม่เกิน 10 รายการต่อห้อง")
	}
	out := make([]RemoteWorkspace, 0, len(in))
	for i, e := range in {
		rw, err := cleanRemoteEntry(e)
		if err != nil {
			return nil, ErrBadRequest("รายการที่ " + strconv.Itoa(i+1) + ": " + err.Error())
		}
		if indexOfRemote(out, rw) >= 0 {
			return nil, ErrBadRequest("รายการที่ " + strconv.Itoa(i+1) + " ซ้ำกับรายการก่อนหน้า (host และ path เดียวกัน)")
		}
		out = append(out, rw)
	}
	return out, nil
}

// remoteList is a room's entries as stored. Reading accepts the v1.32.8 shape
// (one {host, path} object) as a list of one, and keeps only entries that
// pass the validators, without repeats, at most maxRemoteEntries: a file edited
// by hand cannot put anything else in front of an agent. Writing is the list.
type remoteList []RemoteWorkspace

func (l *remoteList) UnmarshalJSON(b []byte) error {
	var raw []RemoteWorkspace
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '{' {
		var one RemoteWorkspace
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		raw = []RemoteWorkspace{one}
	} else if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	out := remoteList{}
	for _, e := range raw {
		rw, err := cleanRemoteEntry(e)
		if err != nil || indexOfRemote(out, rw) >= 0 || len(out) >= maxRemoteEntries {
			continue
		}
		out = append(out, rw)
	}
	*l = out
	return nil
}

// remoteInstructionBlock is the fixed text added to the instructions of a
// session on a remote workspace: the chosen entry is the primary target, the
// room's other entries are listed as allowed after asking. All values have
// been through the validators; the block grants nothing the room rules do not.
func remoteInstructionBlock(rw RemoteWorkspace, also []RemoteWorkspace) string {
	b := "Work on " + rw.Host + " over ssh: use `ssh " + rw.Host + "` and stay inside " + rw.Path + ". "
	if len(also) > 0 {
		parts := make([]string, 0, len(also))
		for _, o := range also {
			parts = append(parts, o.Host+":"+o.Path)
		}
		b += "Also allowed (ask the user before moving): " + strings.Join(parts, ", ") + ". "
	}
	return b +
		"This folder on this machine is only your launch folder. Do not look at anything else on this machine. " +
		"The room rules above stay authoritative; this note only says where the code is."
}

// ---- storage: beside the rules, same file and mode ----

// remotesFor is a room's remote workspaces, in order. A file that cannot be
// read gives none: a session is then refused, not sent anywhere.
func (s *Service) remotesFor(room string) []RemoteWorkspace {
	rulesMu.Lock()
	defer rulesMu.Unlock()
	f, err := s.loadRulesFile()
	if err != nil {
		return nil
	}
	return append([]RemoteWorkspace(nil), f.Remotes[room]...)
}

func (s *Service) remotesNow() map[string][]RemoteWorkspace {
	rulesMu.Lock()
	defer rulesMu.Unlock()
	f, err := s.loadRulesFile()
	if err != nil || len(f.Remotes) == 0 {
		return nil
	}
	out := make(map[string][]RemoteWorkspace, len(f.Remotes))
	for k, v := range f.Remotes {
		if len(v) > 0 {
			out[k] = append([]RemoteWorkspace(nil), v...)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// editRemotes reads a room's list, lets fn change it and saves the answer (the
// new shape: a list; an empty list removes the room's key). It gives the
// list as it was and as it is.
func (s *Service) editRemotes(room string, fn func(cur []RemoteWorkspace) ([]RemoteWorkspace, error)) (before, after []RemoteWorkspace, err error) {
	rulesMu.Lock()
	defer rulesMu.Unlock()
	f, err := s.loadRulesFile()
	if err != nil {
		return nil, nil, err
	}
	before = append([]RemoteWorkspace(nil), f.Remotes[room]...)
	after, err = fn(append([]RemoteWorkspace(nil), before...))
	if err != nil {
		return before, before, err
	}
	if len(after) == 0 {
		delete(f.Remotes, room)
	} else {
		if f.Remotes == nil {
			f.Remotes = map[string]remoteList{}
		}
		f.Remotes[room] = remoteList(after)
	}
	if err := s.saveRulesFile(f); err != nil {
		return before, before, err
	}
	return before, after, nil
}

func (s *Service) setRemotes(room string, list []RemoteWorkspace) error {
	_, _, err := s.editRemotes(room, func([]RemoteWorkspace) ([]RemoteWorkspace, error) { return list, nil })
	return err
}

// ---- routes: admin and admin-duty accounts only (a user's route list has none) ----

// knownRoom: a room of a live token, from the token store.
func (s *Service) knownRoom(room string) error {
	if !osUserRE.MatchString(room) {
		return ErrBadRequest("ชื่อห้องไม่ถูกต้อง")
	}
	st, err := s.Store.Load()
	if err != nil {
		return err
	}
	for _, u := range st.Users {
		if u.OSUser == room && u.Hash != "" {
			return nil
		}
	}
	return ErrNotFound("ไม่พบห้องนี้")
}

// remoteAnswer: the list, and for the single-entry clients of v1.32.8 the
// first entry as remoteWorkspace and as host / path. note goes to the audit
// record only (audited removes it).
func remoteAnswer(room string, list []RemoteWorkspace, note string) fiber.Map {
	m := fiber.Map{"room": room, "remoteWorkspaces": nonNilRemotes(list), "count": len(list), "remoteWorkspace": nil}
	if len(list) > 0 {
		m["remoteWorkspace"], m["host"], m["path"] = list[0], list[0].Host, list[0].Path
	}
	if note != "" {
		m[auditNoteKey] = note
	}
	return m
}

func nonNilRemotes(l []RemoteWorkspace) []RemoteWorkspace {
	if l == nil {
		return []RemoteWorkspace{}
	}
	return l
}

func (s *Service) handleGetRemote(c fiber.Ctx) error {
	room := strings.Clone(c.Params("room"))
	if err := s.knownRoom(room); err != nil {
		return s.fail(c, err)
	}
	return c.JSON(okEnv(remoteAnswer(room, s.remotesFor(room), "")))
}

// remoteChange is one write: the audit name, what is hashed, and the change.
func (s *Service) remoteChange(c fiber.Ctx, rpc string, params []string, fn func(cur []RemoteWorkspace) ([]RemoteWorkspace, error)) error {
	room := strings.Clone(c.Params("room"))
	return s.mutate(c, rpc, append([]string{room}, params...), func() (any, error) {
		if err := s.knownRoom(room); err != nil {
			return nil, err
		}
		before, after, err := s.editRemotes(room, fn)
		if err != nil {
			return nil, err
		}
		return remoteAnswer(room, after, "before="+strconv.Itoa(len(before))+" after="+strconv.Itoa(len(after))), nil
	})
}

// handleSetRemote is the v1.32.8 call: one {host, path}; it replaces the list.
func (s *Service) handleSetRemote(c fiber.Ctx) error {
	var body RemoteWorkspace
	if err := c.Bind().Body(&body); err != nil {
		return s.fail(c, ErrBadRequest("ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	body = RemoteWorkspace{Host: strings.Clone(body.Host), Path: strings.Clone(body.Path), Label: strings.Clone(body.Label)}
	return s.remoteChange(c, "aiagent.remoteWorkspaceSet", []string{body.Host, body.Path}, func([]RemoteWorkspace) ([]RemoteWorkspace, error) {
		return cleanRemoteEntries([]RemoteWorkspace{body})
	})
}

// handleReplaceRemotes: {entries:[{host, path, label?}]} replaces the list.
func (s *Service) handleReplaceRemotes(c fiber.Ctx) error {
	var body struct {
		Entries *[]RemoteWorkspace `json:"entries"`
	}
	if err := c.Bind().Body(&body); err != nil || body.Entries == nil {
		return s.fail(c, ErrBadRequest("ต้องส่ง {\"entries\":[{host,path,label?}]}"))
	}
	entries := make([]RemoteWorkspace, len(*body.Entries))
	for i, e := range *body.Entries {
		entries[i] = RemoteWorkspace{Host: strings.Clone(e.Host), Path: strings.Clone(e.Path), Label: strings.Clone(e.Label)}
	}
	params := make([]string, 0, len(entries)*2)
	for _, e := range entries {
		params = append(params, e.Host, e.Path)
	}
	return s.remoteChange(c, "aiagent.remoteWorkspaceReplace", params, func([]RemoteWorkspace) ([]RemoteWorkspace, error) {
		return cleanRemoteEntries(entries)
	})
}

// handleAddRemote appends one entry.
func (s *Service) handleAddRemote(c fiber.Ctx) error {
	var body RemoteWorkspace
	if err := c.Bind().Body(&body); err != nil {
		return s.fail(c, ErrBadRequest("ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
	}
	body = RemoteWorkspace{Host: strings.Clone(body.Host), Path: strings.Clone(body.Path), Label: strings.Clone(body.Label)}
	return s.remoteChange(c, "aiagent.remoteWorkspaceAdd", []string{body.Host, body.Path}, func(cur []RemoteWorkspace) ([]RemoteWorkspace, error) {
		return cleanRemoteEntries(append(cur, body))
	})
}

// handleClearRemotes: DELETE with neither host nor path clears the list; with
// both (query or JSON body) it removes that one entry.
func (s *Service) handleClearRemotes(c fiber.Ctx) error {
	host, path := strings.Clone(c.Query("host")), strings.Clone(c.Query("path"))
	if host == "" && path == "" && len(bytes.TrimSpace(c.Body())) > 0 {
		var body RemoteWorkspace
		if err := json.Unmarshal(c.Body(), &body); err != nil {
			return s.fail(c, ErrBadRequest("ข้อมูลที่ส่งมาไม่ใช่ JSON ที่ถูกต้อง"))
		}
		host, path = strings.Clone(body.Host), strings.Clone(body.Path)
	}
	if host == "" && path == "" {
		return s.remoteChange(c, "aiagent.remoteWorkspaceDelete", nil, func([]RemoteWorkspace) ([]RemoteWorkspace, error) { return nil, nil })
	}
	return s.remoteChange(c, "aiagent.remoteWorkspaceRemove", []string{host, path}, func(cur []RemoteWorkspace) ([]RemoteWorkspace, error) {
		rw, err := cleanRemoteWorkspace(host, path)
		if err != nil {
			return nil, err
		}
		i := indexOfRemote(cur, rw)
		if i < 0 {
			return nil, ErrNotFound("ไม่พบ remote workspace นี้ในห้อง")
		}
		return append(cur[:i], cur[i+1:]...), nil
	})
}

// handleRemoveRemoteAt removes the entry at a position (0 is the first).
func (s *Service) handleRemoveRemoteAt(c fiber.Ctx) error {
	idx := strings.Clone(c.Params("index"))
	return s.remoteChange(c, "aiagent.remoteWorkspaceRemove", []string{idx}, func(cur []RemoteWorkspace) ([]RemoteWorkspace, error) {
		i, err := strconv.Atoi(idx)
		if err != nil || i < 0 || len(idx) > 3 {
			return nil, ErrBadRequest("index ต้องเป็นเลขลำดับตั้งแต่ 0")
		}
		if i >= len(cur) {
			return nil, ErrNotFound("ไม่มี remote workspace ลำดับนี้")
		}
		return append(cur[:i], cur[i+1:]...), nil
	})
}

func (s *Service) mountRemote(api fiber.Router) {
	for _, p := range []string{"/rooms/:room/remote-workspace", "/rooms/:room/remote-workspaces"} {
		api.Get(p, s.handleGetRemote)
	}
	api.Put("/rooms/:room/remote-workspace", s.handleSetRemote)
	api.Delete("/rooms/:room/remote-workspace", s.handleClearRemotes)
	api.Put("/rooms/:room/remote-workspaces", s.handleReplaceRemotes)
	api.Post("/rooms/:room/remote-workspaces", s.handleAddRemote)
	api.Delete("/rooms/:room/remote-workspaces", s.handleClearRemotes)
	api.Delete("/rooms/:room/remote-workspaces/:index", s.handleRemoveRemoteAt)
}

// ---- opening a session on one entry ----

// remoteSessionRequest runs in the main service on a new-session request for
// `room`. A request that names a remote workspace is held to the stored list:
// host and path must equal one stored entry exactly (no prefix, no
// normalising; a different one, or none stored, is 400; an index, when sent,
// must be that entry's), its worktree is forbidden, and the room is told the
// target and the other entries in headers; the body it gets has no local
// workspace. Any other request goes on unchanged.
func (s *Service) remoteSessionRequest(body []byte, room string, extra map[string]string) ([]byte, map[string]string, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return body, extra, nil // the room answers a body that is not JSON
	}
	var typ string
	if raw, ok := m["workspaceType"]; ok && json.Unmarshal(raw, &typ) != nil {
		return nil, nil, ErrBadRequest("workspaceType ต้องเป็นข้อความ")
	}
	switch typ {
	case "", "local":
		delete(m, "workspaceType")
		delete(m, "remote")
		out, err := json.Marshal(m)
		return out, extra, err
	case "remote":
	default:
		return nil, nil, ErrBadRequest("workspaceType ต้องเป็น local หรือ remote")
	}
	stored := s.remotesFor(room)
	if len(stored) == 0 {
		return nil, nil, ErrBadRequest("ห้องนี้ไม่มี remote workspace")
	}
	var got struct {
		Host  string `json:"host"`
		Path  string `json:"path"`
		Index *int   `json:"index"`
	}
	dec := json.NewDecoder(bytes.NewReader(m["remote"]))
	dec.DisallowUnknownFields()
	bad := ErrBadRequest("remote workspace ที่ขอไม่ตรงกับที่ admin ตั้งไว้ให้ห้องนี้")
	if err := dec.Decode(&got); err != nil {
		return nil, nil, bad
	}
	at := -1
	for i, e := range stored {
		if e.Host == got.Host && e.Path == got.Path {
			at = i
			break
		}
	}
	if at < 0 || (got.Index != nil && *got.Index != at) {
		return nil, nil, bad
	}
	want := stored[at]
	if raw, ok := m["worktree"]; ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("false")) && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil, ErrBadRequest("remote workspace ใช้ git worktree ไม่ได้")
	}
	m["workspace"] = json.RawMessage(`""`)
	m["worktree"] = json.RawMessage(`false`)
	delete(m, "remote")
	out, err := json.Marshal(m)
	if err != nil {
		return nil, nil, err
	}
	hdr := map[string]string{}
	for k, v := range extra {
		hdr[k] = v
	}
	hdr[remoteHostHeader], hdr[remotePathHeader] = want.Host, want.Path
	if want.Label != "" {
		hdr[remoteLabelHeader] = want.Label
	}
	var also []string
	for i, e := range stored {
		if i != at {
			also = append(also, e.Host+":"+e.Path)
		}
	}
	if len(also) > 0 {
		hdr[remoteAlsoHeader] = strings.Join(also, ",")
	}
	return out, hdr, nil
}

// remoteFromHeaders is what a room reads from the main service: the target
// of a "remote" new session and the room's other entries, validated again.
func remoteFromHeaders(host, path, label, also string) (*RemoteWorkspace, []RemoteWorkspace, error) {
	rw, err := cleanRemoteWorkspace(host, path)
	if err != nil {
		return nil, nil, err
	}
	if rw.Label, err = cleanRemoteLabel(label); err != nil {
		return nil, nil, err
	}
	var others []RemoteWorkspace
	if strings.TrimSpace(also) != "" {
		for _, part := range strings.Split(also, ",") {
			h, p, ok := strings.Cut(part, ":")
			if !ok {
				return nil, nil, ErrBadRequest("รายการ remote workspace อื่นไม่ถูกต้อง")
			}
			o, err := cleanRemoteWorkspace(h, p)
			if err != nil {
				return nil, nil, err
			}
			if o.same(rw) || indexOfRemote(others, o) >= 0 || len(others) >= maxRemoteEntries-1 {
				return nil, nil, ErrBadRequest("รายการ remote workspace อื่นซ้ำหรือมากเกินไป")
			}
			others = append(others, o)
		}
	}
	return &rw, others, nil
}

// withRemote puts remoteWorkspaces (the list) and remoteWorkspace (the first
// entry, for clients that know one) into a room's snapshot answer.
func withRemote(b []byte, list []RemoteWorkspace) []byte {
	var env struct {
		Code    string                     `json:"code"`
		Details map[string]json.RawMessage `json:"details"`
	}
	if json.Unmarshal(b, &env) != nil || env.Details == nil || len(list) == 0 {
		return b
	}
	jl, err1 := json.Marshal(list)
	j0, err2 := json.Marshal(list[0])
	if err1 != nil || err2 != nil {
		return b
	}
	env.Details["remoteWorkspaces"], env.Details["remoteWorkspace"] = jl, j0
	out, err := json.Marshal(env)
	if err != nil {
		return b
	}
	return out
}
