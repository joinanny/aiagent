package world

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeTools struct {
	delegated []string
	waited    time.Duration
	review    AgentReview
}

func (f *fakeTools) Sessions(context.Context) ([]PeerSession, error) {
	return []PeerSession{{ID: "ws-codex", Name: "Codex", Agent: "codex", State: "idle", CanTake: true}}, nil
}
func (f *fakeTools) Delegate(_ context.Context, r DelegateRequest) (Delegation, error) {
	f.delegated = append(f.delegated, r.Session+"|"+r.Task+"|"+strings.Join(r.Attachments, ","))
	if r.NewSession != nil {
		f.delegated[len(f.delegated)-1] += "|new:" + r.NewSession.Agent
	}
	return Delegation{ID: "t000000000001", Status: "sent"}, nil
}
func (f *fakeTools) FileReview(_ context.Context, r AgentReview) (AgentReviewResult, error) {
	f.review = r
	return AgentReviewResult{ReviewID: "r1", TaskID: r.TaskID, Round: 1}, nil
}
func (f *fakeTools) Result(_ context.Context, id string, wait time.Duration) (Delegation, error) {
	f.waited = wait
	return Delegation{ID: id, Status: "approved"}, nil
}
func (f *fakeTools) Report(context.Context, string, string, []string) (Delegation, error) {
	return Delegation{}, errors.New("that task was not handed to this session")
}

func (f *fakeTools) HandbackAdd(context.Context, string, string) (HandbackFile, error) {
	return HandbackFile{}, errors.New("not handed to this session")
}
func (f *fakeTools) HandbackList(context.Context, string) (HandbackList, error) {
	return HandbackList{}, nil
}

// mcpSession runs the server over a pipe and returns one call per request.
func mcpSession(t *testing.T, tools AgentTools) (func(string) map[string]any, func()) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- RunAgentMCP(context.Background(), inR, outW, io.Discard, tools)
		outW.Close()
	}()
	rd := bufio.NewReader(outR)
	call := func(line string) map[string]any {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatal(err)
		}
		b, err := rd.ReadBytes('\n')
		if err != nil {
			t.Fatalf("no answer to %s: %v", line, err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("not JSON: %s", b)
		}
		return m
	}
	return call, func() {
		inW.Close()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

func toolText(t *testing.T, m map[string]any) (string, bool) {
	t.Helper()
	res, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", m)
	}
	isErr, _ := res["isError"].(bool)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), isErr
}

func TestAgentMCPHandshakeOffersToolsOnly(t *testing.T) {
	call, stop := mcpSession(t, &fakeTools{})
	defer stop()
	m := call(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"codex","version":"0"}}}`)
	res := m["result"].(map[string]any)
	if res["protocolVersion"] != "2025-06-18" {
		t.Fatalf("version: %v", res["protocolVersion"])
	}
	caps := res["capabilities"].(map[string]any)
	if _, ok := caps["tools"]; !ok || len(caps) != 1 {
		t.Fatalf("capabilities: %v; want tools only (no channel)", caps)
	}
	m = call(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var names []string
	for _, x := range m["result"].(map[string]any)["tools"].([]any) {
		tool := x.(map[string]any)
		names = append(names, tool["name"].(string))
		if tool["inputSchema"].(map[string]any)["type"] != "object" {
			t.Errorf("%s: schema is not an object", tool["name"])
		}
	}
	if strings.Join(names, ",") != "list_sessions,delegate,handback_add,handback_list,file_review,get_result,report_result" {
		t.Fatalf("tools: %v", names)
	}
	if m := call(`{"jsonrpc":"2.0","id":3,"method":"ping"}`); m["error"] != nil {
		t.Fatalf("ping: %v", m)
	}
	if m := call(`{"jsonrpc":"2.0","id":4,"method":"resources/list"}`); m["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Fatalf("unknown method: %v", m)
	}
	if m := call(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"rm_rf","arguments":{}}}`); m["error"] == nil {
		t.Fatalf("unknown tool was run: %v", m)
	}
}

func TestAgentMCPToolCalls(t *testing.T) {
	f := &fakeTools{}
	call, stop := mcpSession(t, f)
	text, isErr := toolText(t, call(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_sessions"}}`))
	if isErr || !strings.Contains(text, `"ws-codex"`) {
		t.Fatalf("list_sessions: %s", text)
	}
	text, isErr = toolText(t, call(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delegate","arguments":{"session":"Codex","task":"draw a bunny","attachments":["/tmp/ref.png"]}}}`))
	if isErr || !strings.Contains(text, "t000000000001") || f.delegated[0] != "Codex|draw a bunny|/tmp/ref.png" {
		t.Fatalf("delegate: %s %v", text, f.delegated)
	}
	if _, isErr := toolText(t, call(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"delegate","arguments":{"session":"Codex"}}}`)); !isErr {
		t.Fatal("delegate without a task was not refused")
	}
	if _, isErr := toolText(t, call(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"file_review","arguments":{"title":"x","images":["/a.png"],"html_file":"/a.html"}}}`)); !isErr {
		t.Fatal("file_review with both images and html_file was not refused")
	}
	text, isErr = toolText(t, call(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"file_review","arguments":{"title":"bunny","images":["/a.png"],"task_id":"t000000000001"}}}`))
	if isErr || f.review.TaskID != "t000000000001" || f.review.Images[0] != "/a.png" {
		t.Fatalf("file_review: %s %+v", text, f.review)
	}
	if _, isErr := toolText(t, call(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_result","arguments":{"task_id":"t000000000001","wait_seconds":600}}}`)); isErr || f.waited != agentMCPWaitMax {
		t.Fatalf("get_result wait %s, want capped at %s", f.waited, agentMCPWaitMax)
	}
	text, isErr = toolText(t, call(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"report_result","arguments":{"task_id":"t1","text":"x"}}}`))
	if !isErr || !strings.Contains(text, "not handed") {
		t.Fatalf("a service refusal must come back as a tool error: %s", text)
	}
	stop()
}

func writePNG(t *testing.T, path string, w, h int, noisy bool) {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewSource(1))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBA{200, 150, 220, 255}
			if noisy {
				c = color.NRGBA{uint8(r.Intn(256)), uint8(r.Intn(256)), uint8(r.Intn(256)), 255}
			}
			img.Set(x, y, c)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestImageReviewPageGivesEachPictureItsOwnVerdict(t *testing.T) {
	dir := t.TempDir()
	small, big := filepath.Join(dir, "small.png"), filepath.Join(dir, "big<1>.png")
	writePNG(t, small, 64, 64, false)
	writePNG(t, big, 2048, 1024, true) // a few MB: must be shrunk
	page, err := ImageReviewPage(`Bunny "v1"`, "two pictures", []string{small, big})
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	if strings.Count(s, "data-item=") != 2 || !strings.Contains(s, `data-item="ภาพ 1 · small.png"`) {
		t.Fatalf("each picture must be its own item: %.300s", s)
	}
	if !strings.Contains(s, "data:image/png;base64,") || !strings.Contains(s, "data:image/jpeg;base64,") {
		t.Fatal("small picture kept as PNG, big one shrunk to JPEG expected")
	}
	if strings.Contains(s, "big<1>") || strings.Contains(s, `"v1"</h1>`) {
		t.Fatal("names are not escaped")
	}
	if len(page) > reviewMaxHTML {
		t.Fatalf("page %d bytes, over the limit", len(page))
	}
	for _, bad := range [][]string{{"relative.png"}, {filepath.Join(dir, "missing.png")}, {}} {
		if _, err := ImageReviewPage("x", "", bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	txt := filepath.Join(dir, "notes.png")
	_ = os.WriteFile(txt, []byte("not a picture"), 0o600)
	if _, err := ImageReviewPage("x", "", []string{txt}); err == nil {
		t.Error("a text file was accepted as a picture")
	}
}
