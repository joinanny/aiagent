package relaytls

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"net"
)

func sha256Sum(b []byte) [32]byte { return sha256.Sum256(b) }

func net_pipe() (net.Conn, net.Conn) { return net.Pipe() }

func pemCert(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func mustHash32(h string) [32]byte {
	var out [32]byte
	b, _ := hex.DecodeString(h)
	copy(out[:], b)
	return out
}
