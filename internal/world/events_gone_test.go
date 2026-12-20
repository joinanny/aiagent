package world

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// goneConn is the server end of an in-process connection that can say when its client has gone, as the relay
// bridge's connection does (V6 relay slice A6).
type goneConn struct {
	net.Conn
	gone chan struct{}
	once sync.Once
}

func (g *goneConn) CloseNotify() <-chan struct{} { return g.gone }

// An event stream served over a connection that reports its client gone ends at once: the subscription is
// freed without waiting for the next keepalive write (20 s) to fail. A TCP connection has no such signal and
// is unchanged (TestEventsTellWhatChanged and friends).
func TestEventStreamEndsWhenItsConnectionSaysGone(t *testing.T) {
	e := newEnv(t)
	admin, _ := e.store.Enable("t")
	srv, cli := net.Pipe()
	gc := &goneConn{Conn: srv, gone: make(chan struct{})}
	_ = e.app.Handler() // builds the routes, as a listener would
	served := make(chan struct{})
	go func() { _ = e.app.Server().ServeConn(gc); close(served) }()
	t.Cleanup(func() { cli.Close(); <-served })

	if _, err := cli.Write([]byte("GET " + apiPrefix + "/events HTTP/1.1\r\nHost: localhost\r\n" + TokenHeader + ": " + admin + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(cli), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "event: hello") {
		t.Fatalf("first line %q %v", line, err)
	}
	if n := e.svc.openStreams(); n != 1 {
		t.Fatalf("open streams %d", n)
	}
	gc.once.Do(func() { close(gc.gone) })
	_ = cli.Close()
	deadline := time.Now().Add(time.Second) // far below the 20 s keepalive
	for e.svc.openStreams() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := e.svc.openStreams(); n != 0 {
		t.Fatalf("the subscription is still open %s after its connection went away", time.Second)
	}
}
