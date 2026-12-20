package relayclient

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"

	"github.com/hotkhwan/aiagent/internal/relaycrypto"
)

type httpHeader = http.Header

func tokenHashHex(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// newStorePub returns a fresh device public key as hex plus its deviceHash.
func newStorePub(t *testing.T) (string, string) {
	t.Helper()
	k, err := relaycrypto.GenerateDeviceKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(k.Public), relaycrypto.DeviceHash(k.Public)
}
