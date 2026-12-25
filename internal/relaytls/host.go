package relaytls

import (
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DirName is the folder inside the state directory that holds the host CA.
const DirName = "relay-tls"

const (
	caKeyFile  = "ca.key"
	caCertFile = "ca.crt"
	// renewBefore is how long before a leaf expires a new one is made.
	renewBefore = 24 * time.Hour
)

// Host is the host's v2 identity: the per-host CA (persisted) and the current leaf (in memory only, remade
// when it nears its end). The CA private key is a 0600 file in the state directory (gate S13).
type Host struct {
	CA  *HostCA
	Now func() time.Time

	mu   sync.Mutex
	leaf *tls.Certificate
	end  time.Time
}

// LoadOrCreateHost reads the CA from <stateDir>/relay-tls, creating it (0600, crypto/rand) on first use. A key
// readable by others, a key that does not match its certificate, or an expired CA is refused, not repaired.
func LoadOrCreateHost(stateDir string, now func() time.Time) (*Host, error) {
	if stateDir == "" {
		return nil, errors.New("relaytls: no state directory")
	}
	if now == nil {
		now = time.Now
	}
	dir := filepath.Join(stateDir, DirName)
	keyPath, certPath := filepath.Join(dir, caKeyFile), filepath.Join(dir, caCertFile)
	if _, err := os.Stat(keyPath); err == nil {
		ca, err := readCA(keyPath, certPath, now())
		if err != nil {
			return nil, err
		}
		return &Host{CA: ca, Now: now}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("relaytls: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("relaytls: %w", err)
	}
	ca, err := NewHostCA(now())
	if err != nil {
		return nil, err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(ca.Key)
	if err != nil {
		return nil, err
	}
	// Certificate first, key last: the key file is the "exists" marker, so a crash between the two leaves a
	// start that makes a fresh CA rather than one that reads half of one.
	if err := writeFile0600(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Cert.Raw})); err != nil {
		return nil, err
	}
	if err := writeFile0600(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})); err != nil {
		return nil, err
	}
	return &Host{CA: ca, Now: now}, nil
}

func writeFile0600(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".relay-tls-*")
	if err != nil {
		return fmt.Errorf("relaytls: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("relaytls: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("relaytls: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("relaytls: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("relaytls: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("relaytls: %w", err)
	}
	return nil
}

func readCA(keyPath, certPath string, now time.Time) (*HostCA, error) {
	st, err := os.Stat(keyPath)
	if err != nil {
		return nil, fmt.Errorf("relaytls: %w", err)
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("relaytls: CA key is not a regular file")
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("relaytls: %s is readable by others; chmod 600 it", keyPath)
	}
	kp, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("relaytls: %w", err)
	}
	cp, err := os.ReadFile(certPath)
	if err != nil {
		return nil, fmt.Errorf("relaytls: %w", err)
	}
	kb, _ := pem.Decode(kp)
	cb, _ := pem.Decode(cp)
	if kb == nil || cb == nil || kb.Type != "PRIVATE KEY" || cb.Type != "CERTIFICATE" {
		return nil, errors.New("relaytls: CA files are not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(kb.Bytes)
	if err != nil {
		return nil, errors.New("relaytls: CA key is not PKCS#8")
	}
	key, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("relaytls: CA key is not ECDSA")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, errors.New("relaytls: CA certificate does not parse")
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&key.PublicKey) {
		return nil, errors.New("relaytls: CA key does not match its certificate")
	}
	if !cert.IsCA || now.After(cert.NotAfter) || now.Before(cert.NotBefore) {
		return nil, errors.New("relaytls: CA certificate is not valid now")
	}
	return &HostCA{Cert: cert, Key: key}, nil
}

// ServerID is the relay room of this host.
func (h *Host) ServerID() string { return h.CA.ServerID() }

// Leaf returns the current server certificate, making a new one when it is missing or near its end.
func (h *Host) Leaf() (*tls.Certificate, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.Now()
	if h.leaf != nil && now.Add(renewBefore).Before(h.end) {
		return h.leaf, nil
	}
	l, err := h.CA.IssueLeaf(now, LeafValidity)
	if err != nil {
		return nil, err
	}
	h.leaf, h.end = &l, now.Add(LeafValidity)
	return h.leaf, nil
}
