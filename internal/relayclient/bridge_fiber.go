package relayclient

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
)

// appTimeout bounds one in-process request (a snapshot is read from disk and tmux).
const appTimeout = 30 * time.Second

// FiberApp runs requests against a fiber app in memory (fiber's Test path: the same router and middleware as
// the listener, no socket). host is the Host header the app sees; "localhost" always passes the app's
// allowed-hosts check. The client never chooses it.
func FiberApp(app *fiber.App, host string) AppFunc {
	return func(ctx context.Context, r Request) (Response, error) {
		// app.Test ignores ctx once it runs: a request canceled before it starts must not start (R7-M1).
		if err := ctx.Err(); err != nil {
			return Response{}, err
		}
		var body io.Reader
		if r.Body != nil {
			body = bytes.NewReader(r.Body)
		}
		hr, err := http.NewRequestWithContext(ctx, r.Method, "http://"+host+r.Path, body)
		if err != nil {
			return Response{}, err
		}
		hr.Header = r.Header.Clone()
		resp, err := app.Test(hr, fiber.TestConfig{Timeout: appTimeout, FailOnTimeout: true})
		if err != nil {
			return Response{}, err
		}
		return Response{Status: resp.StatusCode, Header: resp.Header, Body: resp.Body}, nil
	}
}
