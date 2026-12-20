package relayclient

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"
)

func pairUntilOf(t *testing.T, fr frame) (int64, bool) {
	t.Helper()
	if fr.t != Text {
		return 0, false
	}
	var m struct {
		Op    string `json:"op"`
		Until int64  `json:"until"`
	}
	if json.Unmarshal(fr.b, &m) != nil || m.Op != "pair" {
		return 0, false
	}
	return m.Until, true
}

func pairMessages(t *testing.T, fc *fakeConn) []int64 {
	t.Helper()
	var out []int64
	for _, fr := range fc.written() {
		if u, ok := pairUntilOf(t, fr); ok {
			out = append(out, u)
		}
	}
	return out
}

func TestSetPairWindowReachesALiveSessionAndClosesIt(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	c := newTestClient(t, d)
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	fc.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
	if got := pairMessages(t, fc); len(got) != 0 {
		t.Fatalf("a pair message was sent with no ticket open: %v", got)
	}
	c.SetPairWindow(now.Add(5 * time.Minute))
	fc.waitWritten(t, isText(`{"op":"pair","until":`+itoa(now.Add(5*time.Minute).Unix())+`}`))
	c.SetPairWindow(time.Time{})
	fc.waitWritten(t, isText(`{"op":"pair","until":0}`))
}

func TestSetPairWindowIsClampedBelowTheWorkersLimit(t *testing.T) {
	fc := newFakeConn()
	d, _ := fakeDialer(fc)
	c := newTestClient(t, d)
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return now }
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	fc.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
	c.SetPairWindow(now.Add(10 * time.Minute))
	want := now.Add(maxPairWindow).Unix()
	fc.waitWritten(t, isText(`{"op":"pair","until":`+itoa(want)+`}`))
	if want >= now.Add(10*time.Minute).Unix() {
		t.Fatal("the clamp does not leave room under the Worker's 10 minutes")
	}
}

func TestPairWindowIsSentAgainAfterAReconnectWhileOpen(t *testing.T) {
	a, b := newFakeConn(), newFakeConn()
	d, _ := fakeDialer(a, b)
	c := newTestClient(t, d)
	c.Sleep = func(ctx2 context.Context, d time.Duration) error { return nil } // reconnect at once
	now := time.Now()
	c.Now = func() time.Time { return now }
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	a.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
	c.SetPairWindow(now.Add(5 * time.Minute))
	want := `{"op":"pair","until":` + itoa(now.Add(5*time.Minute).Unix()) + `}`
	a.waitWritten(t, isText(want))
	a.Close() // the relay connection drops
	b.waitWritten(t, isText(want))
}

func TestPairWindowIsNotSentAfterItExpired(t *testing.T) {
	a, b := newFakeConn(), newFakeConn()
	d, _ := fakeDialer(a, b)
	c := newTestClient(t, d)
	c.Sleep = func(ctx2 context.Context, d time.Duration) error { return nil }
	clk := &pairClock{t: time.Now()}
	now := clk.Now()
	c.Now = clk.Now
	cancel, done := runBG(c)
	defer stop(t, cancel, done)
	a.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
	c.SetPairWindow(now.Add(time.Minute))
	a.waitWritten(t, isText(`{"op":"pair","until":`+itoa(now.Add(time.Minute).Unix())+`}`))
	clk.Advance(2 * time.Minute) // the window is over
	a.Close()
	b.waitWritten(t, isText(`{"op":"allow","devices":[]}`))
	time.Sleep(50 * time.Millisecond)
	if got := pairMessages(t, b); len(got) != 0 {
		t.Fatalf("an expired window was sent again: %v", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
