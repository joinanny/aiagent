package relaymux

import (
	"errors"
	"time"
)

// Limits are the per-session limits of plan 4.3/4.5. The defaults are the
// plan's numbers; a caller (a test) may only lower them: a value above the
// default is refused, so no configuration can raise a limit.
type Limits struct {
	MaxFrameBody    int           // largest body of one frame (default MaxBody)
	MaxStreams      int           // open streams per session (8)
	StreamWindow    int           // initial per-stream window (64 KiB)
	ConnWindow      int           // initial connection window (256 KiB)
	MaxHeaderBytes  int           // HEADERS body (8 KiB)
	MaxRequestBody  int           // request body bytes per stream (4 MiB + 64 KiB, G2; the bridge caps each route lower)
	MaxQueue        int           // frames waiting to be written (1024)
	MaxTombstones   int           // remembered locally reset stream ids (256)
	ResponseTimeout time.Duration // request HEADERS to first response HEADERS (30 s)
	IdleTimeout     time.Duration // no frame on a stream (5 min)
	PingInterval    time.Duration // PING while any stream is open (30 s)

	// Session lifetime (plan 4.5): past any of these the session ends with a fatal ERROR E_LIMIT and the
	// client reconnects with a fresh handshake. Local only: nothing on the wire sets or resets them.
	MaxSessionAge    time.Duration // since NewConn (24 h)
	MaxSessionFrames int           // frames per direction, the closing ERROR included (2^20)
	MaxSessionBytes  int           // wire bytes, both directions together (512 MiB)
}

// ErrLimitRaised is returned when a limit is negative or above its default.
var ErrLimitRaised = errors.New("relaymux: limit below zero or above its default (limits can only be lowered)")

// DefaultLimits returns the plan's numbers.
func DefaultLimits() Limits {
	return Limits{
		MaxFrameBody: MaxBody, MaxStreams: 8, StreamWindow: 64 << 10, ConnWindow: 256 << 10,
		MaxHeaderBytes: 8 << 10, MaxRequestBody: 4<<20 + 64<<10, MaxQueue: 1024, MaxTombstones: 256,
		MaxSessionAge: 24 * time.Hour, MaxSessionFrames: 1 << 20, MaxSessionBytes: 512 << 20,
		ResponseTimeout: 30 * time.Second, IdleTimeout: 5 * time.Minute, PingInterval: 30 * time.Second,
	}
}

// resolve fills zero fields with the defaults and refuses anything above them.
func (l Limits) resolve() (Limits, error) {
	d := DefaultLimits()
	ints := []struct{ v, def *int }{
		{&l.MaxFrameBody, &d.MaxFrameBody}, {&l.MaxStreams, &d.MaxStreams}, {&l.StreamWindow, &d.StreamWindow},
		{&l.ConnWindow, &d.ConnWindow}, {&l.MaxHeaderBytes, &d.MaxHeaderBytes}, {&l.MaxRequestBody, &d.MaxRequestBody},
		{&l.MaxQueue, &d.MaxQueue}, {&l.MaxTombstones, &d.MaxTombstones},
		{&l.MaxSessionFrames, &d.MaxSessionFrames}, {&l.MaxSessionBytes, &d.MaxSessionBytes},
	}
	for _, x := range ints {
		switch {
		case *x.v == 0:
			*x.v = *x.def
		case *x.v < 0 || *x.v > *x.def:
			return Limits{}, ErrLimitRaised
		}
	}
	for _, x := range []struct{ v, def *time.Duration }{{&l.ResponseTimeout, &d.ResponseTimeout}, {&l.IdleTimeout, &d.IdleTimeout}, {&l.PingInterval, &d.PingInterval}, {&l.MaxSessionAge, &d.MaxSessionAge}} {
		switch {
		case *x.v == 0:
			*x.v = *x.def
		case *x.v < 0 || *x.v > *x.def:
			return Limits{}, ErrLimitRaised
		}
	}
	return l, nil
}
