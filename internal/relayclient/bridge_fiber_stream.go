package relayclient

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

// FiberStream serves a stream route (GET /events) against a fiber app in memory, through the app's own
// server and handler chain (the same router and middleware as the listener and FiberApp), over an
// in-process connection instead of a socket. Unlike FiberApp, which waits for the whole body, it returns as
// soon as the response headers are written; the Body yields the events as the app writes them. Closing the
// Body closes the connection and tells the app's event stream at once (CloseNotify), so the subscription
// ends without waiting for the next keepalive. host is the Host header the app sees; the client never
// chooses it.
func FiberStream(app *fiber.App, host string) AppFunc {
	return func(ctx context.Context, r Request) (Response, error) {
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		for _, vs := range r.Header {
			for _, v := range vs {
				if !printable(v) {
					return Response{}, errors.New("relay: header value not printable")
				}
			}
		}
		_ = app.Handler() // builds the routes, as Listen and Test do
		srv, cli := net.Pipe()
		sc := &streamConn{Conn: srv, gone: make(chan struct{})}
		go func() { _ = app.Server().ServeConn(sc) }()
		body := &streamBody{conn: cli, sc: sc}
		stop := context.AfterFunc(ctx, func() { _ = body.Close() })
		defer stop()

		var req bytes.Buffer
		req.WriteString("GET " + r.Path + " HTTP/1.1\r\nHost: " + host + "\r\n")
		if err := r.Header.Write(&req); err != nil {
			_ = body.Close()
			return Response{}, err
		}
		req.WriteString("\r\n")
		_ = cli.SetDeadline(time.Now().Add(appTimeout)) // request out and response headers in
		if _, err := cli.Write(req.Bytes()); err != nil {
			_ = body.Close()
			return Response{}, err
		}
		resp, err := http.ReadResponse(bufio.NewReader(cli), nil)
		if err != nil {
			_ = body.Close()
			return Response{}, err
		}
		_ = cli.SetDeadline(time.Time{}) // the body is long-lived; the stream's own limits bound it
		body.rc = resp.Body
		return Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
	}
}

// streamConn is the app's end of the in-process connection; CloseNotify fires when the bridge is done.
type streamConn struct {
	net.Conn
	gone chan struct{}
	once sync.Once
}

func (c *streamConn) CloseNotify() <-chan struct{} { return c.gone }

func (c *streamConn) notify() { c.once.Do(func() { close(c.gone) }) }

// streamBody is the response body of a FiberStream request.
type streamBody struct {
	conn net.Conn
	sc   *streamConn
	rc   io.ReadCloser
}

func (b *streamBody) Read(p []byte) (int, error) {
	if b.rc == nil {
		return 0, io.ErrClosedPipe
	}
	return b.rc.Read(p)
}

// Close ends the app's subscription and unblocks a pending Read. Safe to call more than once.
func (b *streamBody) Close() error {
	b.sc.notify()
	_ = b.sc.Conn.Close()
	return b.conn.Close()
}
