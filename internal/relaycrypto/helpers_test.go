package relaycrypto

import "testing"

// unsafeReconnectWithEarlyData builds an IK message 1 that carries a 0-RTT
// payload, which the real Device API never does. Test-only.
func (d *Device) unsafeReconnectWithEarlyData(t *testing.T, payload []byte) []byte {
	t.Helper()
	hs, err := d.initiator(nil)
	if err != nil {
		t.Fatal(err)
	}
	msg1, _, _, err := hs.WriteMessage(nil, payload)
	if err != nil {
		t.Fatal(err)
	}
	return msg1
}
