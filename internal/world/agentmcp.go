// internal/world/agentmcp.go
//
// `aiagent mcp`: the MCP server every session aiagent starts gets (Claude Code
// through --mcp-config, Codex through -c mcp_servers.aiagent.*). It runs on
// stdio, spawned by the agent CLI itself, and gives the agent a few tools:
//
//	list_sessions  the other sessions this one may hand work to
//	delegate       send a task to another session; the answer comes back here
//	file_review    file pictures (or an HTML page) on the Review page
//	get_result     where a delegated task stands; can wait a little
//	report_result  the worker's answer to a task that needs no review
//
// The tools only describe what the agent wants. Who may do what is decided by
// the local aiagent service (delegations.go): the caller is the session whose
// process started this server, never a name the agent passes. Its only way
// out is the service on loopback; its only credential is the key file in the
// state directory, never written to stdout or the log.
package world

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// AgentTools is what the MCP server needs from the aiagent service.
type AgentTools interface {
	Sessions(ctx context.Context) ([]PeerSession, error)
	Delegate(ctx context.Context, req DelegateRequest) (Delegation, error)
	FileReview(ctx context.Context, req AgentReview) (AgentReviewResult, error)
	Result(ctx context.Context, taskID string, wait time.Duration) (Delegation, error)
	Report(ctx context.Context, taskID, text string, files []string) (Delegation, error)
	HandbackAdd(ctx context.Context, taskID, path string) (HandbackFile, error)
	HandbackList(ctx context.Context, taskID string) (HandbackList, error)
}

// DelegateRequest is what delegate asks for: an existing session, or a new
// one opened for the task.
type DelegateRequest struct {
	Session     string      `json:"session,omitempty"`
	Task        string      `json:"task"`
	Attachments []string    `json:"attachments,omitempty"`
	NewSession  *NewSession `json:"newSession,omitempty"`
	// Needs: capabilities the worker must have; with no session named,
	// aiagent picks a live one that has them all.
	Needs []string `json:"needs,omitempty"`
}

// PeerSession is one session a caller may hand work to.
type PeerSession struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Agent   string `json:"agent"` // claude | codex | agy
	State   string `json:"state"` // working | waiting | idle | finished
	Folder  string `json:"folder,omitempty"`
	CanTake bool   `json:"canTakeWork"`
	// Capabilities: shell, files, vision, image, handback (capabilities.go).
	Capabilities []string `json:"capabilities"`
}

// AgentReview is what file_review asks for. Paths are the agent's own files.
type AgentReview struct {
	Title    string   `json:"title"`
	Summary  string   `json:"summary,omitempty"`
	Images   []string `json:"images,omitempty"`
	HTMLFile string   `json:"html_file,omitempty"`
	TaskID   string   `json:"task_id,omitempty"`
}

// AgentReviewResult is what file_review answers.
type AgentReviewResult struct {
	ReviewID string `json:"reviewId"`
	TaskID   string `json:"taskId,omitempty"`
	Round    int    `json:"round,omitempty"`
}

const agentMCPInstructions = `Tools of AI Agent World, the app this session's owner uses on their phone or the web. ` +
	`Use delegate to hand a task to another session of the same owner (list_sessions shows which; for pictures, a Codex session can generate images). ` +
	`The answer comes back to this session as a message starting with [aiagent · task ...]; get_result tells where a task stands. ` +
	`Use file_review to put pictures or an HTML page on the owner's Review page, where they mark each one pass or needs fix. ` +
	`When a message hands you a task with a task_id, finish it with file_review (pictures, pages) or report_result (anything else), passing that task_id.`

// agentMCPWaitMax caps get_result's wait. Codex gives a tool 60 s unless its
// config says more; aiagent sets 120 s, and this stays well inside both.
const agentMCPWaitMax = 50 * time.Second

type agentTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}
func listProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func object(props map[string]any, required ...string) map[string]any {
	o := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		o["required"] = required
	}
	return o
}

var agentTools = []agentTool{
	{
		Name:        "list_sessions",
		Description: "List the other agent sessions of this owner that this session may hand work to: id, name, agent (claude, codex, agy), state and whether it can take work now.",
		InputSchema: object(map[string]any{}),
	},
	{
		Name: "delegate",
		Description: "Hand a task to another session (by id or name from list_sessions), or open a new session just for it with new_session. It arrives there as a message that names this session as the one who asked. " +
			"Returns a task_id. Results come back to this session as a message; get_result shows the state. " +
			"For pictures ask a Codex session, and ask it to save the files and file them for review. " +
			"A session opened with new_session belongs to this one: the app shows it under this session, not in the list.",
		InputSchema: object(map[string]any{
			"session": strProp("id or name of the target session (or use new_session)"),
			"new_session": object(map[string]any{
				"agent":     map[string]any{"type": "string", "enum": []string{"codex", "claude", "agy"}, "description": "which agent to open"},
				"workspace": strProp("workspace to open it in (default: this session's)"),
				"name":      strProp("a short name for it"),
				"worktree":  map[string]any{"type": "boolean", "description": "work in its own git worktree (default false)"},
			}, "agent"),
			"needs":       listProp("capabilities the worker must have: shell, files, vision, image, handback. With no session, one that has them all is picked; if none does, the answer says why"),
			"task":        strProp("what to do, in plain words; include everything the other session needs"),
			"attachments": listProp("optional absolute paths of files the task refers to (reference pictures and so on)"),
		}, "task"),
	},
	{
		Name:        "handback_add",
		Description: "Worker: give a file back to the session that ordered task_id. The file must be inside this session's own folder (no links, plain file, up to 100 MB; 50 files and 100 MB per task; one add a second). aiagent copies it and records sha256 in manifest.json; a path you only mention is NOT delivered.",
		InputSchema: object(map[string]any{
			"task_id": strProp("the task_id of the delegated task"),
			"path":    strProp("absolute path of the file"),
		}, "task_id", "path"),
	},
	{
		Name:        "handback_list",
		Description: "The files handed back for task_id, checked again against their sha256: delivered (with a path you can open) and notDelivered (with why). Only delivered files count.",
		InputSchema: object(map[string]any{"task_id": strProp("the task_id delegate returned")}, "task_id"),
	},
	{
		Name: "file_review",
		Description: "Put work on the owner's Review page in AI Agent World. Pass images (absolute paths of PNG, JPEG or GIF files, up to 6) to show each picture as its own item " +
			"the owner marks pass or needs fix with a note; or html_file for a page you wrote. Their verdict comes back to this session as a message. " +
			"If you are working on a delegated task, pass its task_id so whoever asked is told too. After a needs-fix verdict, fix and call file_review again with the same task_id.",
		InputSchema: object(map[string]any{
			"title":     strProp("what is being checked, short"),
			"summary":   strProp("one or two sentences shown in the list"),
			"images":    listProp("absolute paths of the pictures to check"),
			"html_file": strProp("absolute path of an HTML page to check, instead of images"),
			"task_id":   strProp("the task_id of the delegated task this answers, if any"),
		}, "title"),
	},
	{
		Name:        "get_result",
		Description: "Where a delegated task stands: sent, in_review, revise, approved, done or failed, with the review rounds, approved files and answer. wait_seconds (up to 50) waits for a change first.",
		InputSchema: object(map[string]any{
			"task_id":      strProp("the task_id delegate returned"),
			"wait_seconds": map[string]any{"type": "integer", "minimum": 0, "maximum": 50, "description": "wait this long for the task to change before answering"},
		}, "task_id"),
	},
	{
		Name:        "report_result",
		Description: "Finish a task that was delegated to this session and needs no review: the answer goes back to the session that asked.",
		InputSchema: object(map[string]any{
			"task_id": strProp("the task_id from the message that handed you the task"),
			"text":    strProp("the answer, in plain words"),
			"files":   listProp("optional absolute paths of files you made"),
		}, "task_id", "text"),
	},
}

type agentMCPServer struct {
	tools AgentTools
	logw  io.Writer
	outM  sync.Mutex
	out   io.Writer
	wg    sync.WaitGroup
}

// RunAgentMCP serves MCP on in/out until in ends or ctx is done.
func RunAgentMCP(ctx context.Context, in io.Reader, out io.Writer, logw io.Writer, tools AgentTools) error {
	s := &agentMCPServer{tools: tools, out: out, logw: logw}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var m rpcMsg
		if err := json.Unmarshal(line, &m); err != nil {
			s.send(rpcMsg{ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}})
			continue
		}
		s.handle(ctx, m)
	}
	// answer the calls still running before stdout goes away
	s.wg.Wait()
	return sc.Err()
}

func (s *agentMCPServer) send(m rpcMsg) {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	s.outM.Lock()
	defer s.outM.Unlock()
	_, _ = s.out.Write(append(b, '\n'))
}

func (s *agentMCPServer) handle(ctx context.Context, m rpcMsg) {
	isRequest := len(m.ID) > 0 && string(m.ID) != "null"
	switch m.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(m.Params, &p)
		version := mcpVersions[0]
		for _, v := range mcpVersions {
			if v == p.ProtocolVersion {
				version = v
			}
		}
		s.send(rpcMsg{ID: m.ID, Result: map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "aiagent", "version": Version},
			"instructions":    agentMCPInstructions,
		}})
	case "tools/list":
		if isRequest {
			s.send(rpcMsg{ID: m.ID, Result: map[string]any{"tools": agentTools}})
		}
	case "tools/call":
		if !isRequest {
			return
		}
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			s.send(rpcMsg{ID: m.ID, Error: &rpcError{-32602, "invalid params"}})
			return
		}
		if !knownTool(p.Name) {
			s.send(rpcMsg{ID: m.ID, Error: &rpcError{-32602, "unknown tool " + p.Name}})
			return
		}
		// a wait in get_result must not hold up the other calls
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.send(rpcMsg{ID: m.ID, Result: s.call(ctx, p.Name, p.Arguments)})
		}()
	case "ping":
		if isRequest {
			s.send(rpcMsg{ID: m.ID, Result: map[string]any{}})
		}
	case "notifications/initialized", "notifications/cancelled":
	default:
		if isRequest {
			s.send(rpcMsg{ID: m.ID, Error: &rpcError{-32601, "method not found"}})
		}
	}
}

func knownTool(name string) bool {
	for _, t := range agentTools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// call runs one tool. A failure is a tool result with isError, so the agent
// reads why; only a malformed request is a protocol error.
func (s *agentMCPServer) call(ctx context.Context, name string, raw json.RawMessage) map[string]any {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	var a struct {
		Session     string      `json:"session"`
		Task        string      `json:"task"`
		Attachments []string    `json:"attachments"`
		NewSession  *NewSession `json:"new_session"`
		Needs       []string    `json:"needs"`
		Path        string      `json:"path"`
		TaskID      string      `json:"task_id"`
		WaitSeconds int         `json:"wait_seconds"`
		Text        string      `json:"text"`
		Files       []string    `json:"files"`
		AgentReview
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return toolError("the arguments are not valid JSON for " + name)
	}
	a.AgentReview.TaskID = a.TaskID
	var v any
	var err error
	switch name {
	case "list_sessions":
		var list []PeerSession
		list, err = s.tools.Sessions(ctx)
		if list == nil {
			list = []PeerSession{}
		}
		v = map[string]any{"sessions": list}
	case "delegate":
		if (strings.TrimSpace(a.Session) == "") == (a.NewSession == nil) || strings.TrimSpace(a.Task) == "" {
			return toolError("delegate needs a task and either session or new_session")
		}
		v, err = s.tools.Delegate(ctx, DelegateRequest{Session: a.Session, Task: a.Task, Attachments: a.Attachments, NewSession: a.NewSession, Needs: a.Needs})
	case "handback_add":
		if a.TaskID == "" || a.Path == "" {
			return toolError("handback_add needs task_id and path")
		}
		v, err = s.tools.HandbackAdd(ctx, a.TaskID, a.Path)
	case "handback_list":
		if a.TaskID == "" {
			return toolError("handback_list needs task_id")
		}
		v, err = s.tools.HandbackList(ctx, a.TaskID)
	case "file_review":
		if strings.TrimSpace(a.Title) == "" {
			return toolError("file_review needs a title")
		}
		if (len(a.Images) == 0) == (strings.TrimSpace(a.HTMLFile) == "") {
			return toolError("file_review needs either images or html_file")
		}
		v, err = s.tools.FileReview(ctx, a.AgentReview)
	case "get_result":
		if a.TaskID == "" {
			return toolError("get_result needs task_id")
		}
		wait := time.Duration(max(0, a.WaitSeconds)) * time.Second
		v, err = s.tools.Result(ctx, a.TaskID, min(wait, agentMCPWaitMax))
	case "report_result":
		if a.TaskID == "" || strings.TrimSpace(a.Text) == "" {
			return toolError("report_result needs task_id and text")
		}
		v, err = s.tools.Report(ctx, a.TaskID, a.Text, a.Files)
	}
	if err != nil {
		if s.logw != nil {
			fmt.Fprintf(s.logw, "aiagent mcp: %s: %v\n", name, err)
		}
		return toolError(err.Error())
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}}
}

func toolError(msg string) map[string]any {
	return map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": msg}}}
}
