package gpunode

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Version is reported in initialize.
const Version = "0.1.0"

// mcpVersions are the protocol versions served, newest first.
var mcpVersions = []string{"2025-06-18", "2025-03-26"}

const (
	maxBody       = 1 << 20
	lockoutTries  = 10
	lockoutWindow = 5 * time.Minute
	maxTracked    = 4096
)

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Server is the MCP endpoint at /mcp (Streamable HTTP, JSON responses only).
type Server struct {
	store *Store
	gpu   GPU
	mgr   *Manager

	failMu sync.Mutex
	fails  map[string][]time.Time
}

func NewServer(store *Store, gpu GPU) *Server {
	return &Server{store: store, gpu: gpu, fails: map[string][]time.Time{}}
}

// SetManager turns on the train, deploy and dataset tools and the predict route.
func (s *Server) SetManager(m *Manager) { s.mgr = m }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.serveMCP)
	mux.HandleFunc("POST /d/{id}/predict", s.servePredict)
	return mux
}

// clientAddr is the caller's address. Behind cloudflared the peer is loopback
// and Cf-Connecting-Ip names the client; anyone on the box can set that
// header, which is why a lockout never stops a valid token.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if cf := r.Header.Get("Cf-Connecting-Ip"); cf != "" {
			return cf
		}
	}
	return host
}

func (s *Server) lockedOut(addr string, now time.Time) bool {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	return len(s.recent(addr, now)) >= lockoutTries
}

func (s *Server) noteFailure(addr string, now time.Time) {
	s.failMu.Lock()
	defer s.failMu.Unlock()
	if _, known := s.fails[addr]; !known && len(s.fails) >= maxTracked {
		// drop the address with the fewest failures (oldest first among equals),
		// so a flood of new addresses cannot push out a locked-out guesser
		victim, fewest, last := "", 0, time.Time{}
		for a, ts := range s.fails {
			n, l := len(ts), time.Time{}
			if n > 0 {
				l = ts[n-1]
			}
			if victim == "" || n < fewest || (n == fewest && l.Before(last)) {
				victim, fewest, last = a, n, l
			}
		}
		delete(s.fails, victim)
	}
	s.fails[addr] = append(s.recent(addr, now), now)
}

// recent drops failures older than the window. Callers hold failMu.
func (s *Server) recent(addr string, now time.Time) []time.Time {
	kept := s.fails[addr][:0]
	for _, t := range s.fails[addr] {
		if now.Sub(t) < lockoutWindow {
			kept = append(kept, t)
		}
	}
	s.fails[addr] = kept
	return kept
}

func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "use POST", http.StatusMethodNotAllowed)
		return
	}
	id, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	var m rpcMsg
	if err := json.Unmarshal(body, &m); err != nil {
		writeRPC(w, rpcMsg{ID: json.RawMessage("null"), Error: &rpcError{-32700, "parse error"}})
		return
	}
	if len(m.ID) == 0 || string(m.ID) == "null" {
		// notification or response: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPC(w, s.handle(r, id, m))
}

// authenticate checks the bearer token; on failure it has written the response.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (Identity, bool) {
	// MCP clients are not browsers; a browser Origin means DNS rebinding or a page
	// trying to borrow the network position.
	if r.Header.Get("Origin") != "" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return Identity{}, false
	}
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, ok := s.store.Identify(strings.TrimSpace(tok))
	if !ok {
		addr, now := clientAddr(r), time.Now()
		if s.lockedOut(addr, now) {
			http.Error(w, "too many wrong tokens", http.StatusTooManyRequests)
			return Identity{}, false
		}
		s.noteFailure(addr, now)
		w.Header().Set("WWW-Authenticate", `Bearer realm="gpunode"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return Identity{}, false
	}
	return id, true
}

func writeRPC(w http.ResponseWriter, m rpcMsg) {
	m.JSONRPC = "2.0"
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(m)
}

func (s *Server) handle(r *http.Request, id Identity, m rpcMsg) rpcMsg {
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
		return rpcMsg{ID: m.ID, Result: map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "gpunode", "version": Version},
			"instructions":    instructions,
		}}
	case "ping":
		return rpcMsg{ID: m.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcMsg{ID: m.ID, Result: map[string]any{"tools": toolsFor(id.Role)}}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return rpcMsg{ID: m.ID, Error: &rpcError{-32602, "invalid params"}}
		}
		t, ok := findTool(id.Role, p.Name)
		if !ok {
			return rpcMsg{ID: m.ID, Error: &rpcError{-32602, "unknown tool " + p.Name}}
		}
		args := p.Arguments
		if len(args) == 0 || string(args) == "null" {
			args = json.RawMessage("{}")
		}
		return rpcMsg{ID: m.ID, Result: t.run(s, r, id, args)}
	default:
		return rpcMsg{ID: m.ID, Error: &rpcError{-32601, "method not found"}}
	}
}
