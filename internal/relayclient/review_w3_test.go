package relayclient

import (
	"testing"
	"time"

	"github.com/joinanny/aiagent/internal/relaymux"
)

// W3 review: revoking a device must tell the device E_REVOKED (session ERROR) before the socket closes.
// Today RevokeDevice calls ms.conn.Close() (no frame) and CloseConn, so the browser only sees a closed socket.
func TestW3RevokeDeliversEREVOKEDToTheDevice(t *testing.T) {
	r := newWireRig(t)
	if s, body := r.get(t, "/me", tokA); s != 200 {
		t.Fatalf("first request: %d %q", s, body)
	}
	if _, err := r.h.RevokeDevice(r.hash); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.client.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end")
	}
	code, ok := relaymux.CodeOf(r.client.Err())
	t.Logf("client session ended with err=%v code=%v ok=%v", r.client.Err(), code, ok)
	if !ok || code != relaymux.CodeRevoked {
		t.Fatalf("device was not told E_REVOKED: err=%v", r.client.Err())
	}
}
