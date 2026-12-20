package world

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setOriginNow pins the clock the counter reads, for the retention test.
func setOriginNow(t *testing.T, now time.Time) {
	t.Helper()
	prev := originNow
	originNow = func() time.Time { return now }
	t.Cleanup(func() { originNow = prev })
}

func TestOriginCountsCountEachOrigin(t *testing.T) {
	c := newOriginCounts(t.TempDir())
	c.Add("s1", originHuman)
	c.Add("s1", originHuman)
	c.Add("s1", originPM)
	c.Add("s1", "somewhere-else") // not a known origin: not counted
	c.Add("", originHuman)        // no session id: not counted
	c.wait()

	if h, p := c.Get("s1"); h != 2 || p != 1 {
		t.Fatalf("s1 = human %d pm %d; want human 2 pm 1", h, p)
	}
	if h, p := c.Get("nobody"); h != 0 || p != 0 {
		t.Fatalf("an unknown session = human %d pm %d; want 0 0", h, p)
	}
}

func TestOriginCountsPersistAndReloadWithSafeMode(t *testing.T) {
	dir := t.TempDir()
	c := newOriginCounts(dir)
	c.Add("s1", originHuman)
	c.Add("s1", originPM)
	c.wait()

	again := newOriginCounts(dir)
	if h, p := again.Get("s1"); h != 1 || p != 1 {
		t.Fatalf("after reload s1 = human %d pm %d; want 1 1", h, p)
	}
	info, err := os.Stat(filepath.Join(dir, originCountsFile))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("file mode = %o; want 600", mode)
	}
}

// A corrupt file must never crash the service: it starts empty and the next
// save replaces the bad file.
func TestOriginCountsCorruptFileStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, originCountsFile), "{not json")

	c := newOriginCounts(dir)
	if h, p := c.Get("s1"); h != 0 || p != 0 {
		t.Fatalf("corrupt file gave human %d pm %d; want 0 0", h, p)
	}
	c.Add("s1", originHuman)
	c.wait()
	if h, _ := newOriginCounts(dir).Get("s1"); h != 1 {
		t.Fatalf("after a corrupt start the count is %d; want 1", h)
	}
}

// Sessions untouched for more than 90 days are dropped when the file is loaded
// and at the next save, so the file cannot grow without bound.
func TestOriginCountsDropsSessionsInactiveForNinetyDays(t *testing.T) {
	now := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	setOriginNow(t, now)
	dir := t.TempDir()
	old := now.Add(-91 * 24 * time.Hour).Format(time.RFC3339)
	recent := now.Add(-89 * 24 * time.Hour).Format(time.RFC3339)
	writeFile(t, filepath.Join(dir, originCountsFile),
		fmt.Sprintf(`{"sessions":{"old":{"human":3,"pm":0,"updated":%q},"recent":{"human":2,"pm":1,"updated":%q}}}`, old, recent))

	c := newOriginCounts(dir)
	if h, p := c.Get("old"); h != 0 || p != 0 {
		t.Fatalf("a session idle for 91 days was kept: human %d pm %d", h, p)
	}
	if h, p := c.Get("recent"); h != 2 || p != 1 {
		t.Fatalf("a session idle for 89 days was dropped: human %d pm %d", h, p)
	}
	c.Add("recent", originHuman)
	c.wait()
	raw, err := os.ReadFile(filepath.Join(dir, originCountsFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"old"`) {
		t.Fatalf("the saved file still lists the expired session: %s", raw)
	}
}
