package world

import (
	"strings"
	"testing"
)

// A long message (a pasted spec, a log, a review note) of 10 000 characters
// is taken: messages are pasted into the agent as one bracketed paste, so the
// old 4 000-character cap only got in the way ("text is longer than 4000").
func TestATenThousandCharacterMessageIsTaken(t *testing.T) {
	long := strings.Repeat("ก", 10000)
	got, err := cleanText(long)
	if err != nil {
		t.Fatalf("a 10 000-character message was refused: %v", err)
	}
	if len([]rune(got)) != 10000 {
		t.Fatalf("message cut to %d runes", len([]rune(got)))
	}
	if _, err := cleanText(strings.Repeat("ก", maxTextRunes+1)); err == nil {
		t.Fatal("a message over the cap was taken")
	}
}
