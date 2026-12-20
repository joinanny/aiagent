package world

import (
	"strings"
	"testing"
)

// A page that takes the place of earlier rounds is a modification: its push
// says so, so the reviewer knows to recheck rather than read it as new work.
func TestPushItemsMarkAReReviewedPageAsModified(t *testing.T) {
	first := Review{ID: "r20261215-100000-aaaaaaaa", Title: "Pricing v3", Status: "open"}
	again := Review{ID: "r20261215-110000-bbbbbbbb", Title: "Pricing v3.1", Status: "open", Replaces: []string{first.ID}}
	superseding := Review{ID: "r20261215-120000-cccccccc", Title: "Pricing v3.2", Status: "open", Supersedes: []string{first.ID}}
	items := pushItems(Snapshot{}, []Review{first, again, superseding})
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3: %+v", len(items), items)
	}
	if strings.Contains(items[0].Text, "แก้ไขแล้ว") {
		t.Errorf("a first page must not say modified: %q", items[0].Text)
	}
	for _, it := range items[1:] {
		if !strings.HasPrefix(it.Text, "✏️ แก้ไขแล้ว: ") {
			t.Errorf("a re-filed page's push text = %q, want the modified marker", it.Text)
		}
	}
}
