package relayclient

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hotkhwan/aiagent/internal/relaymux"
	"github.com/hotkhwan/aiagent/internal/world"
)

// Second review, item 8: the app counts wrong tokens per client address. Every request through FiberApp
// has the same in-memory peer, so one device whose token the world revoked (the relay store not yet told)
// must not lock the other devices out.
func TestG2R2WrongTokenLockoutIsNotSharedBetweenDevices(t *testing.T) {
	f, b, _, hAdmin, hUser := worldBridge(t)
	if err := f.store.RevokeDevice(world.Identity{Role: world.RoleAdmin}, f.adminDev.ID); err != nil {
		t.Fatal(err)
	}
	locked := false
	for i := 0; i < 60; i++ {
		r := b.DoBody(context.Background(), hAdmin, req("GET", "/me", f.adminTok), nil)
		if r.Status == 429 {
			locked = true
			readBody(t, r)
			break
		}
		readBody(t, r)
	}
	t.Logf("revoked device reached the lockout: %v", locked)
	r := b.DoBody(context.Background(), hUser, req("GET", "/me", f.userTok), nil)
	body := readBody(t, r)
	if r.Status != 200 {
		t.Fatalf("another device got %d %s after the first one's wrong tokens", r.Status, body)
	}
}

func TestG2R2CancelWhileTheAppRunsNeverRunsTwice(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	var mu sync.Mutex
	ran := 0
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	app.resp = nil
	b.App = func(ctx context.Context, r Request) (Response, error) {
		mu.Lock()
		ran++
		mu.Unlock()
		started <- struct{}{}
		select {
		case <-release:
			return Response{Status: 201, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"made":1}`))}, nil
		case <-ctx.Done(): // an app that notices the stream is gone, after it may already have acted
			return Response{}, ctx.Err()
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan Result, 1)
	go func() {
		first <- b.DoBody(ctx, hA, reqK("POST", "/sessions", tokA, key1), strings.NewReader(`{"w":1}`))
	}()
	<-started
	cancel() // the mux ended the stream (30 s) or the network dropped
	retry := make(chan Result, 1)
	go func() {
		retry <- b.DoBody(context.Background(), hA, reqK("POST", "/sessions", tokA, key1), strings.NewReader(`{"w":1}`))
	}()
	time.Sleep(100 * time.Millisecond)
	close(release)
	r1, r2 := <-first, <-retry
	readBody(t, r1)
	b2 := readBody(t, r2)
	mu.Lock()
	defer mu.Unlock()
	if ran != 1 {
		t.Fatalf("the action ran %d times (first %d, retry %d %q)", ran, r1.Status, r2.Status, b2)
	}
	if r2.Status != 201 && !(r2.Status == 409 && code(b2) == CodeIdemNoReplay) {
		t.Fatalf("retry: %d %q", r2.Status, b2)
	}
}

func TestG2R2StoreNeverEvictsAnUnexpiredKey(t *testing.T) {
	// answers fill the byte cap: the oldest keys lose their stored answer but are never run again
	b, app, _, hA, _ := bridgeEnv(t)
	big := strings.Repeat("x", idemMaxBody-10)
	app.resp = func(Request) Response {
		return Response{Status: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(big))}
	}
	for i := 0; i < 50; i++ {
		do(t, b, hA, reqK("POST", "/messages", tokA, fmt.Sprintf("bigkey-%08d", i)), fmt.Sprintf(`{"i":%d}`, i))
	}
	before := app.count()
	for i := 0; i < 50; i++ {
		do(t, b, hA, reqK("POST", "/messages", tokA, fmt.Sprintf("bigkey-%08d", i)), fmt.Sprintf(`{"i":%d}`, i))
	}
	if app.count() != before {
		t.Fatalf("%d keys ran again after the byte cap", app.count()-before)
	}
	// the entry cap: past it a new key is refused, an old one still replays
	b, app, _, hA, _ = bridgeEnv(t)
	for i := 0; i < idemMaxEntries; i++ {
		do(t, b, hA, reqK("POST", "/messages", tokA, fmt.Sprintf("cntkey-%08d", i)), fmt.Sprintf(`{"i":%d}`, i))
	}
	n := app.count()
	s, body, _ := do(t, b, hA, reqK("POST", "/messages", tokA, "cntkey-new-00001"), `{"n":1}`)
	if s != 429 || code(body) != CodeBusy || app.count() != n {
		t.Fatalf("new key at the cap: %d %q", s, body)
	}
	if s, _, _ := do(t, b, hA, reqK("POST", "/messages", tokA, "cntkey-00000000"), `{"i":0}`); s != 200 || app.count() != n {
		t.Fatalf("oldest key after the cap: %d calls %d", s, app.count()-n)
	}
}

func TestG2R2UploadSlotsPerDeviceAndHeldUntilTheReaderEnds(t *testing.T) {
	b, app, _, hA, hB := bridgeEnv(t)
	b.BodyTimeout = 100 * time.Millisecond
	pr, pw := io.Pipe() // a reader that never ends by itself
	r := b.DoBody(context.Background(), hA, reqK("POST", "/uploads", tokA, key1), pr)
	readBody(t, r)
	if r.Status != 408 {
		t.Fatalf("slow upload: %d", r.Status)
	}
	// the timed-out reader is still reading: its device's slot stays taken, another device is not starved
	if s, body, _ := do(t, b, hA, reqK("POST", "/uploads", tokA, "key-other-00001"), "abc"); s != 429 || code(body) != CodeBusy {
		t.Fatalf("same device, reader still alive: %d %q", s, body)
	}
	if s, _, _ := do(t, b, hB, reqK("POST", "/uploads", tokB, "key-other-00002"), "abc"); s != 200 {
		t.Fatalf("other device: %d", s)
	}
	pw.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if s, _, _ := do(t, b, hA, reqK("POST", "/uploads", tokA, "key-other-00003"), "abc"); s == 200 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slot never came back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = app
	// the global ceiling
	var u upSlots
	for i := 0; i < maxUploadsInFlight; i++ {
		if !u.acquire(fmt.Sprint("dev", i)) {
			t.Fatalf("slot %d refused", i)
		}
	}
	if u.acquire("one-more") {
		t.Fatal("global ceiling not enforced")
	}
}

func TestG2R2HeadersThatChangeMeaningAreRefused(t *testing.T) {
	for _, h := range []string{"X-Aiagent-As", "X-Aiagent-Creator", "X-Aiagent-Max-Sessions", "X-Aiagent-Remote-Host", "X-Aiagent-Forwarded", "x-aiagent-client"} {
		for _, m := range [][2]string{{"POST", "/sessions"}, {"POST", "/messages"}} {
			b, app, _, hA, _ := bridgeEnv(t)
			s, body, _ := do(t, b, hA, reqK(m[0], m[1], tokA, key1, h, "room1"), `{}`[:map[bool]int{true: 2, false: 0}[m[0] == "POST"]])
			if s != 400 || code(body) != CodeHeaderUnsupported || app.count() != 0 {
				t.Fatalf("%s on %s %s: %d %q calls %d", h, m[0], m[1], s, body, app.count())
			}
		}
	}
}

func TestG2R2ReplayDoesNotShareTheHeaderMap(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	app.resp = func(Request) Response {
		return Response{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}
	}
	for round := 0; round < 40; round++ {
		k := fmt.Sprintf("race-key-%06d", round)
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := b.DoBody(context.Background(), hA, reqK("POST", "/messages", tokA, k), strings.NewReader(`{}`))
				readBody(t, r)
				for j := 0; j < 50; j++ {
					r.Header["mine"] = "x" // the caller owns what it was given
				}
			}()
		}
		wg.Wait()
	}
}

func TestG2R2PartlyReadAnswerIsNeverStoredAsComplete(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	app.resp = func(Request) Response {
		return Response{Status: 200, Header: http.Header{}, Body: io.NopCloser(io.MultiReader(strings.NewReader(`{"half":`), errReader{io.ErrUnexpectedEOF}))}
	}
	s1, _, _ := do(t, b, hA, reqK("POST", "/sessions", tokA, key1), `{}`)
	s2, body, _ := do(t, b, hA, reqK("POST", "/sessions", tokA, key1), `{}`)
	if s1 != 502 || s2 != 409 || code(body) != CodeIdemNoReplay || app.count() != 1 {
		t.Fatalf("first %d, retry %d %q, calls %d", s1, s2, body, app.count())
	}
}

func TestG2R2ExpiredEntriesOfIdleDevicesAreSweptAndRevokeWins(t *testing.T) {
	b, _, _, hA, hB := bridgeEnv(t)
	now := time.Unix(1_800_000_000, 0)
	b.Now = func() time.Time { return now }
	do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	now = now.Add(16 * time.Minute)
	do(t, b, hB, reqK("POST", "/messages", tokB, key1), `{"m":1}`) // another device's call sweeps A's
	if n := b.idem().size(hA); n != 0 {
		t.Fatalf("idle device A still holds %d entries", n)
	}
	// a key still running when its device is dropped is not stored when it finishes
	st := b.idem()
	e, out, _ := st.begin(context.Background(), hB, "/messages", "late-key-000001", [32]byte{1}, b.now)
	if out != idemRun {
		t.Fatal("not claimed")
	}
	st.dropDevice(hB)
	st.finish(hB, "/messages", "late-key-000001", e, 200, nil, []byte("{}"), true, b.now())
	if n := st.size(hB); n != 0 {
		t.Fatalf("an answer that finished after the revoke was stored (%d)", n)
	}
}

func TestG2R2DoNeverRunsAMutation(t *testing.T) {
	b, app, _, hA, _ := bridgeEnv(t)
	for _, body := range []bool{true, false} {
		r := b.Do(context.Background(), hA, reqK("POST", "/messages", tokA, key1), body)
		readBody(t, r)
		if app.count() != 0 {
			t.Fatalf("Do(hasBody=%v) ran a mutation", body)
		}
	}
}

func TestG2R2DuplicateWaitIsBoundedBelowTheMuxTimeout(t *testing.T) {
	if idemWait > 25*time.Second {
		t.Fatalf("a duplicate may wait %v, the mux cuts a stream at 30 s", idemWait)
	}
	old := idemWait
	idemWait = 100 * time.Millisecond
	defer func() { idemWait = old }()
	b, app, _, hA, _ := bridgeEnv(t)
	release := make(chan struct{})
	app.resp = func(Request) Response {
		<-release
		return Response{Status: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}
	}
	go do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`)
	for app.count() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if s, body, _ := do(t, b, hA, reqK("POST", "/messages", tokA, key1), `{"m":1}`); s != 429 || code(body) != CodeBusy {
		t.Fatalf("waiting duplicate: %d %q", s, body)
	}
	close(release)
}

func TestG2R2UploadCapFitsTheStreamWindow(t *testing.T) {
	// one 64 KiB stream window per round trip: at 300 ms that is about 218 KB/s, so 4 MiB takes about 19 s
	// (8 MiB would take 38 s, over the 25 s body timeout)
	if maxRelayUpload > 4<<20 {
		t.Fatalf("relay upload cap %d", maxRelayUpload)
	}
	if got := relaymux.DefaultLimits().MaxRequestBody; got != maxRelayUpload+64<<10 {
		t.Fatalf("mux request-body default %d", got)
	}
}

// A phone sends its pictures one after the other: the slot of a finished upload is free at once.
func TestG2R2BackToBackUploadsOfOneDeviceAreNotRefused(t *testing.T) {
	b, _, _, hA, _ := bridgeEnv(t)
	for i := 0; i < 300; i++ {
		if s, body, _ := do(t, b, hA, reqK("POST", "/uploads", tokA, fmt.Sprintf("seq-key-%08d", i)), fmt.Sprintf("file %d", i)); s != 200 {
			t.Fatalf("upload %d: %d %q", i, s, body)
		}
	}
}
