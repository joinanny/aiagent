package world

import (
	"path/filepath"
	"testing"
	"unsafe"
)

// fiber's c.Params("id") is a string over the request buffer, and fasthttp
// reuses that buffer for the next request. A key stored from it changes under
// the map, the map can no longer find it, and the JSON v2 encoder (go1.27
// encoding/json, deterministic map order) panicked with "reflect.Value.Set on
// zero Value" in saveLoop, taking the whole service down (2026-12-03).
func TestOriginCountsKeepTheirOwnCopyOfTheSessionID(t *testing.T) {
	c := newOriginCounts(t.TempDir())
	buf := []byte("9c1d9e4e-1faa-48d7-b88b-1714732f00c1")
	id := unsafe.String(&buf[0], len(buf)) // what c.Params returns
	c.Add(id, originHuman)
	c.wait()

	copy(buf, "ffffffff-ffff-ffff-ffff-ffffffffffff") // the next request reuses the buffer
	c.Add("other", originPM)                          // a save marshals the map again
	c.wait()

	if h, _ := c.Get("9c1d9e4e-1faa-48d7-b88b-1714732f00c1"); h != 1 {
		t.Fatalf("the counted session lost its count after the request buffer was reused: human = %d; want 1", h)
	}
}

// Whatever goes wrong while saving, the counts are not worth the service: the
// writer logs and stops, and the next change starts it again.
func TestOriginCountsSurviveAPanicWhileSaving(t *testing.T) {
	prev := originMarshal
	t.Cleanup(func() { originMarshal = prev })
	panics := true
	originMarshal = func(v any) ([]byte, error) {
		if panics {
			panic("reflect: call of reflect.Value.Set on zero Value")
		}
		return prev(v)
	}

	c := newOriginCounts(t.TempDir())
	c.Add("s1", originHuman)
	c.wait() // must return: the writer is not left marked as running

	panics = false
	c.Add("s1", originHuman)
	c.wait()
	again := newOriginCounts(filepath.Dir(c.path))
	if h, _ := again.Get("s1"); h != 2 {
		t.Fatalf("after a failed save, the next save wrote human = %d; want 2", h)
	}
}
