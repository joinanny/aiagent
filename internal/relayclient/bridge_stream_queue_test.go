package relayclient

import (
	"bytes"
	"context"
	"testing"
)

// Bytes the mux already accepted must stop counting against the queue bound. Before the fix a popped chunk
// counted in full until the whole chunk was written, so a chunk that was half inside the stream window
// shrank the queue by that half, and the cancel point moved with scheduling (flaky
// TestSlowSSEReaderStallsOnlyItsStream: 91-125 KiB instead of 128 KiB).
func TestStreamQueueReleasesBytesTheMuxAccepted(t *testing.T) {
	q := &streamQueue{limit: 64 << 10, wake: make(chan struct{}, 1)}
	if !q.push(bytes.Repeat([]byte("x"), 60<<10)) {
		t.Fatal("push within the limit refused")
	}
	chunk, err := q.pop(context.Background())
	if err != nil || len(chunk) != 60<<10 {
		t.Fatalf("pop: %d %v", len(chunk), err)
	}
	if q.push(make([]byte, 8<<10)) {
		t.Fatal("push past the limit accepted while the whole chunk is still held")
	}
	q.consume(56 << 10) // the mux took 56 KiB of the chunk; 4 KiB remain held
	if !q.push(make([]byte, 60<<10)) {
		t.Fatal("bytes already written to the mux still count against the queue")
	}
	if q.push(make([]byte, 1)) {
		t.Fatal("bound passed: held 4 KiB + queued 60 KiB is the full 64 KiB")
	}
}
