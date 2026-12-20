package relayclient

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/gofiber/fiber/v3"
)

// R7-M1: a request whose context is already canceled must not reach the app.
func TestR7FiberAppSkipsCanceledContext(t *testing.T) {
	var hits atomic.Int32
	app := fiber.New()
	app.Get("/snapshot", func(c fiber.Ctx) error { hits.Add(1); return c.SendString("x") })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := FiberApp(app, "localhost")(ctx, Request{Method: "GET", Path: "/snapshot", Header: http.Header{}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("the app handler ran for a canceled request")
	}
}
