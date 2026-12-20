//go:build browser

// The smallest DevTools client the browser tests share: start a headless
// Chrome, evaluate in the page, wait for a condition, sign in. Nothing leaves
// the machine. It needs Chrome, so the tests sit behind the "browser" build
// tag and `go test ./...` never builds them:
//
//	go test -tags browser -run InBrowser ./internal/relayclient/ -count=1
//
// AIAGENT_CHROME names the Chrome binary when it is not in a usual place.
package relayclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func chromePath(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("AIAGENT_CHROME"); p != "" {
		return p
	}
	for _, p := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, n := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(n); err == nil {
			return p
		}
	}
	t.Skip("no Chrome found; set AIAGENT_CHROME")
	return ""
}

// cdpPage is the smallest DevTools client the test needs: send a command,
// wait for its answer, and keep every console line and uncaught exception.
type cdpPage struct {
	conn    *websocket.Conn
	mu      sync.Mutex
	seq     int
	waiting map[int]chan json.RawMessage
	console []string
}

func startChrome(t *testing.T) *cdpPage {
	t.Helper()
	bin := chromePath(t)
	profile := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, bin,
		"--headless=new", "--remote-debugging-port=0", "--user-data-dir="+profile,
		"--no-first-run", "--no-default-browser-check", "--disable-background-networking",
		"--disable-component-update", "--disable-sync", "--disable-extensions",
		"--disable-default-apps", "--metrics-recording-only", "--lang=en-US",
		"--window-size=1400,1000", "about:blank")
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start chrome: %v", err)
	}
	t.Cleanup(func() { cancel(); _ = cmd.Wait() })

	var port string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		b, err := os.ReadFile(filepath.Join(profile, "DevToolsActivePort"))
		if err == nil {
			if line, _, _ := strings.Cut(string(b), "\n"); line != "" {
				port = line
				break
			}
		}
	}
	if port == "" {
		t.Fatal("chrome never wrote DevToolsActivePort")
	}
	var targets []struct{ Type, WebSocketDebuggerURL string }
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		resp, err := http.Get("http://127.0.0.1:" + port + "/json/list")
		if err != nil {
			continue
		}
		_ = json.NewDecoder(resp.Body).Decode(&targets)
		resp.Body.Close()
		if len(targets) > 0 {
			break
		}
	}
	var wsURL string
	for _, tg := range targets {
		if tg.Type == "page" {
			wsURL = tg.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		t.Fatalf("no page target: %+v", targets)
	}
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial devtools: %v", err)
	}
	conn.SetReadLimit(64 << 20)
	p := &cdpPage{conn: conn, waiting: map[int]chan json.RawMessage{}}
	go p.read(ctx)
	p.call(t, "Runtime.enable", nil)
	p.call(t, "Page.enable", nil)
	return p
}

func (p *cdpPage) read(ctx context.Context) {
	for {
		_, b, err := p.conn.Read(ctx)
		if err != nil {
			return
		}
		var m struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		p.mu.Lock()
		switch {
		case m.ID != 0:
			if ch := p.waiting[m.ID]; ch != nil {
				if m.Error != nil {
					ch <- append(json.RawMessage(`{"cdpError":`), append(m.Error, '}')...)
				} else {
					ch <- m.Result
				}
				delete(p.waiting, m.ID)
			}
		case m.Method == "Runtime.consoleAPICalled" || m.Method == "Runtime.exceptionThrown":
			p.console = append(p.console, string(m.Params))
		}
		p.mu.Unlock()
	}
}

func (p *cdpPage) call(t *testing.T, method string, params any) json.RawMessage {
	t.Helper()
	p.mu.Lock()
	p.seq++
	id := p.seq
	ch := make(chan json.RawMessage, 1)
	p.waiting[id] = ch
	p.mu.Unlock()
	msg, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := p.conn.Write(ctx, websocket.MessageText, msg); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	select {
	case r := <-ch:
		if strings.HasPrefix(string(r), `{"cdpError":`) {
			t.Fatalf("%s: %s", method, r)
		}
		return r
	case <-ctx.Done():
		t.Fatalf("%s: no answer", method)
	}
	return nil
}

// eval runs an expression in the page (awaiting a promise) and decodes its
// JSON value into out.
func (p *cdpPage) eval(t *testing.T, expr string, out any) {
	t.Helper()
	r := p.call(t, "Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true})
	var v struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(r, &v); err != nil {
		t.Fatal(err)
	}
	if v.ExceptionDetails != nil {
		t.Fatalf("page threw on %q: %s", expr, v.ExceptionDetails)
	}
	if out != nil {
		if err := json.Unmarshal(v.Result.Value, out); err != nil {
			t.Fatalf("decode %s: %v", v.Result.Value, err)
		}
	}
}

// waitFor polls a boolean expression until it is true.
func (p *cdpPage) waitFor(t *testing.T, what, expr string) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		var ok bool
		p.eval(t, "!!("+expr+")", &ok)
		if ok {
			return
		}
	}
	var html string
	p.eval(t, "document.body ? document.body.innerText.slice(0, 2000) : ''", &html)
	t.Fatalf("timed out waiting for %s; page text:\n%s", what, html)
}

func (p *cdpPage) consoleText() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.console, "\n")
}

// signIn opens the page fresh and signs in through the real login form.
func (p *cdpPage) signIn(t *testing.T, base, token string) {
	t.Helper()
	p.call(t, "Page.navigate", map[string]any{"url": base + "/aiagent/?lang=en"})
	p.waitFor(t, "the app script", "document.readyState === 'complete' && typeof signIn === 'function'")
	// a clean browser: no token, view or language left by an earlier sign-in
	p.eval(t, "localStorage.clear(), sessionStorage.clear(), true", nil)
	p.call(t, "Page.navigate", map[string]any{"url": base + "/aiagent/?lang=en"})
	p.waitFor(t, "the login dialog", "document.readyState === 'complete' && document.getElementById('login') && document.getElementById('login').open")
	p.eval(t, fmt.Sprintf(`(() => {
  document.getElementById('loginToken').value = %q
  document.getElementById('loginForm').requestSubmit()
  return true
})()`, token), nil)
	p.waitFor(t, "sign-in", "!document.getElementById('login').open && st.me && st.snap")
}
