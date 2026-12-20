// internal/world/agentmcp_http.go
//
// The `aiagent mcp` process's side: AgentTools over the local service's
// /aiagent/mcp routes (delegations.go). A review is filed here, as the agent's
// own user, exactly as `aiagent review` files one; the service is then told
// which task it answers.
package world

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ReviewFiler files a page as the agent's user and returns the review id.
type ReviewFiler func(title, summary, sessionID, runtime, cwd string, page []byte) (string, error)

// AgentToolsHTTP implements AgentTools against the local service.
type AgentToolsHTTP struct {
	BaseURL  string // loopback only
	StateDir string
	Pid      int // this process: the service finds the calling session from it
	Client   *http.Client
	File     ReviewFiler
}

type mcpCallError struct{ msg string }

func (e *mcpCallError) Error() string { return e.msg }

func (h *AgentToolsHTTP) post(ctx context.Context, path string, body, out any) error {
	key, err := ReadAgentMCPKey(h.StateDir)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(h.BaseURL, "/")+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(AgentMCPKeyHeader, key)
	req.Header.Set(AgentMCPPidHeader, strconv.Itoa(h.Pid))
	resp, err := h.Client.Do(req)
	if err != nil {
		return errors.New("the aiagent service is not reachable")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var env struct {
		Message string          `json:"message"`
		Details json.RawMessage `json:"details"`
	}
	_ = json.Unmarshal(data, &env)
	if resp.StatusCode != 200 {
		if resp.StatusCode == 404 && env.Message == "" {
			return errors.New("the aiagent service has these tools off (update aiagent, or it is a room instance)")
		}
		if env.Message == "" {
			env.Message = fmt.Sprintf("the aiagent service answered %d", resp.StatusCode)
		}
		return &mcpCallError{env.Message}
	}
	if out != nil {
		return json.Unmarshal(env.Details, out)
	}
	return nil
}

// Sessions implements AgentTools.
func (h *AgentToolsHTTP) Sessions(ctx context.Context) ([]PeerSession, error) {
	var out struct {
		Sessions []PeerSession `json:"sessions"`
	}
	err := h.post(ctx, "/aiagent/mcp/sessions", map[string]any{}, &out)
	return out.Sessions, err
}

// Delegate implements AgentTools.
func (h *AgentToolsHTTP) Delegate(ctx context.Context, req DelegateRequest) (Delegation, error) {
	var d Delegation
	err := h.post(ctx, "/aiagent/mcp/delegate", req, &d)
	return d, err
}

// Result implements AgentTools.
func (h *AgentToolsHTTP) Result(ctx context.Context, taskID string, wait time.Duration) (Delegation, error) {
	var d Delegation
	err := h.post(ctx, "/aiagent/mcp/result", map[string]any{"taskId": taskID, "wait": int(wait / time.Second)}, &d)
	return d, err
}

// Report implements AgentTools.
func (h *AgentToolsHTTP) Report(ctx context.Context, taskID, text string, files []string) (Delegation, error) {
	var d Delegation
	err := h.post(ctx, "/aiagent/mcp/report", map[string]any{"taskId": taskID, "text": text, "files": files}, &d)
	return d, err
}

// HandbackAdd implements AgentTools.
func (h *AgentToolsHTTP) HandbackAdd(ctx context.Context, taskID, path string) (HandbackFile, error) {
	var f HandbackFile
	err := h.post(ctx, "/aiagent/mcp/handback/add", map[string]any{"taskId": taskID, "path": path}, &f)
	return f, err
}

// HandbackList implements AgentTools.
func (h *AgentToolsHTTP) HandbackList(ctx context.Context, taskID string) (HandbackList, error) {
	var l HandbackList
	err := h.post(ctx, "/aiagent/mcp/handback/list", map[string]any{"taskId": taskID}, &l)
	return l, err
}

// FileReview implements AgentTools: build the page, file it as this user
// under the calling session, then link it to the task.
func (h *AgentToolsHTTP) FileReview(ctx context.Context, req AgentReview) (AgentReviewResult, error) {
	var me struct {
		SessionID string `json:"sessionId"`
		Runtime   string `json:"runtime"`
		Cwd       string `json:"cwd"`
	}
	if err := h.post(ctx, "/aiagent/mcp/whoami", map[string]any{}, &me); err != nil {
		return AgentReviewResult{}, err
	}
	var page []byte
	var err error
	if len(req.Images) > 0 {
		page, err = ImageReviewPage(req.Title, req.Summary, req.Images)
	} else {
		if !filepath.IsAbs(req.HTMLFile) {
			return AgentReviewResult{}, errors.New("html_file must be an absolute path")
		}
		page, err = os.ReadFile(req.HTMLFile)
	}
	if err != nil {
		return AgentReviewResult{}, err
	}
	cwd := me.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	id, err := h.File(req.Title, req.Summary, me.SessionID, me.Runtime, cwd, page)
	if err != nil {
		return AgentReviewResult{}, err
	}
	out := AgentReviewResult{ReviewID: id}
	var d Delegation
	if err := h.post(ctx, "/aiagent/mcp/review", map[string]any{"reviewId": id, "taskId": req.TaskID, "files": req.Images}, &d); err != nil {
		// filed all the same: say so, so it is not filed twice
		return out, fmt.Errorf("filed review %s, but could not link it to the task: %v", id, err)
	}
	if d.ID != "" {
		out.TaskID, out.Round = d.ID, len(d.Reviews)
	}
	return out, nil
}
