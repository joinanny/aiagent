package world

import "testing"

// A phone keyboard can add a zero-width space; the CLI transcript drops it.
// The delivery key must match either way, or the message stays "queued".
func TestDeliveryKeyIgnoresZeroWidthChars(t *testing.T) {
	sent := "ทดสอบสั่งงาน​ Bravo vms บนมือถือ"
	read := "ทดสอบสั่งงาน Bravo vms บนมือถือ"
	if got, want := deliveryKey(sent), deliveryKey(read); got != want {
		t.Fatalf("deliveryKey(sent)=%q, deliveryKey(read)=%q", got, want)
	}
	if !sameMessage(deliveryKey(read), deliveryKey(sent)) {
		t.Fatal("sameMessage false for a ZWSP-only difference")
	}
}
