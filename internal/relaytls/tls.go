// Package relaytls is relay v2: standard crypto/tls 1.3 with mutual authentication, carried as an opaque byte
// stream through the blind relay Worker (route /v2/). It replaces the hand-written Noise IK of relaycrypto for
// clients that ask for v2; v1 stays as it is. Design and gates: docs/V6_RELAY_TLS_V2.md.
//
// There is no hand-written handshake, record layer or key schedule here, only configuration of the standard
// library and the checks around it.
package relaytls

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// SASLabel is the TLS exporter label of the pairing confirmation code (RFC 8446 7.5, RFC 5705). The context is
// SHA-256 of the pairing ticket, so the code binds this exact TLS connection and the ticket the owner issued.
const SASLabel = "EXPORTER-aiagent-pair-sas-v1"

// Validity of the certificates this package makes.
const (
	CAValidity     = 5 * 365 * 24 * time.Hour
	LeafValidity   = 7 * 24 * time.Hour
	DeviceValidity = 2 * 365 * 24 * time.Hour
)

// ServerIDFromPin is the relay room name: the first 128 bits of the CA pin as 26 lowercase base32 characters
// (the same shape as a v1 serverId, so the Worker routes it unchanged). It is derived, never chosen, so a link
// that names a serverId and a pin that do not belong together is refused by the phone.
func ServerIDFromPin(pin [32]byte) string {
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(pin[:16]))
}

// HostName is the logical name every host leaf carries. Trust comes from the per-host CA pin in the QR code,
// never from DNS, so one fixed name per host is enough. ".invalid" can never be issued publicly.
func HostName(serverID string) string { return serverID + ".host.aiagent.invalid" }

// HostCA is the per-host private CA. Its private key never leaves the host.
type HostCA struct {
	Cert *x509.Certificate
	Key  *ecdsa.PrivateKey
}

// Pin is what the QR code carries: SHA-256 of the CA's SubjectPublicKeyInfo.
func (c *HostCA) Pin() [32]byte { return sha256.Sum256(c.Cert.RawSubjectPublicKeyInfo) }

// ServerID is this host's relay id.
func (c *HostCA) ServerID() string { return ServerIDFromPin(c.Pin()) }

// NewHostCA makes a P-256 CA, name-constrained to this host's one logical name.
func NewHostCA(now time.Time) (*HostCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	pin := sha256.Sum256(mustSPKI(&key.PublicKey))
	sid := ServerIDFromPin(pin)
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "aiagent host CA " + sid},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(CAValidity),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		PermittedDNSDomains:   []string{HostName(sid)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &HostCA{Cert: cert, Key: key}, nil
}

func mustSPKI(pub *ecdsa.PublicKey) []byte {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		panic(err)
	}
	return der
}

// IssueLeaf makes a short-lived serverAuth leaf under the CA.
func (c *HostCA) IssueLeaf(now time.Time, validity time.Duration) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	name := HostName(c.ServerID())
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(validity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.Cert, &key.PublicKey, c.Key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// NewDeviceCert is the phone's identity: a self-signed P-256 clientAuth certificate. In production the key is a
// non-exportable Keychain/Keystore key made by the phone; this exists for Go clients and tests. The host
// trusts the certificate by SPKI pin after the owner confirms pairing, not through any CA.
func NewDeviceCert(now time.Time) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: "aiagent device"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(DeviceValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// SPKIHash is the device identity the host stores (and the relay's deviceHash is its lowercase hex).
func SPKIHash(der []byte) ([32]byte, error) {
	c, err := x509.ParseCertificate(der)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(c.RawSubjectPublicKeyInfo), nil
}

var (
	errNoDeviceCert   = errors.New("relaytls: no device certificate")
	errNotAdmitted    = errors.New("relaytls: device not enrolled and no pairing is open")
	errBadDeviceCert  = errors.New("relaytls: device certificate not usable")
	errHostPinFailure = errors.New("relaytls: host CA does not match the paired pin")
)

// ServerConfig is TLS 1.3 only, mutual authentication required, no session tickets (so no resumption and no
// 0-RTT). admit says whether a device key may complete the handshake at all: an enrolled device, or any key
// while a pairing window is open. What the session may then do is decided by the caller after the handshake
// (an enrolled device runs the app; a new one may only redeem a ticket). cert supplies the current leaf.
func ServerConfig(cert func() (*tls.Certificate, error), admit func(spki [32]byte) bool, now func() time.Time) *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		MaxVersion:             tls.VersionTLS13,
		GetCertificate:         func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return cert() },
		ClientAuth:             tls.RequireAnyClientCert,
		SessionTicketsDisabled: true,
		Time:                   now,
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) != 1 {
				return errNoDeviceCert
			}
			c, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return errBadDeviceCert
			}
			t := now()
			if t.Before(c.NotBefore) || t.After(c.NotAfter) || !hasEKU(c, x509.ExtKeyUsageClientAuth) {
				return errBadDeviceCert
			}
			if k, ok := c.PublicKey.(*ecdsa.PublicKey); !ok || k.Curve != elliptic.P256() {
				return errBadDeviceCert
			}
			// The self-signature only proves the certificate is well formed; possession of the key is proven
			// by CertificateVerify in the handshake.
			if err := c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature); err != nil {
				return errBadDeviceCert
			}
			if !admit(sha256.Sum256(c.RawSubjectPublicKeyInfo)) {
				return errNotAdmitted
			}
			return nil
		},
	}
}

// ClientConfig trusts exactly one host CA (from the QR pin) and the fixed logical host name. It never
// consults the system roots, so a relay holding a publicly trusted certificate still fails. It is used by Go
// clients and tests; the phones build the same thing with their platform APIs.
func ClientConfig(ca *x509.Certificate, pin [32]byte, device tls.Certificate, now func() time.Time) *tls.Config {
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		MaxVersion:             tls.VersionTLS13,
		ServerName:             HostName(ServerIDFromPin(pin)),
		RootCAs:                roots,
		Certificates:           []tls.Certificate{device},
		SessionTicketsDisabled: true,
		Time:                   now,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if cs.Version != tls.VersionTLS13 || len(cs.VerifiedChains) == 0 {
				return errHostPinFailure
			}
			chain := cs.VerifiedChains[0]
			if sha256.Sum256(chain[len(chain)-1].RawSubjectPublicKeyInfo) != pin {
				return errHostPinFailure
			}
			return nil
		},
	}
}

// SAS derives the six-digit owner confirmation code from the TLS exporter. Rejection sampling keeps the
// digits uniform.
func SAS(cs tls.ConnectionState, ticket []byte) (string, error) {
	ctx := sha256.Sum256(ticket)
	out, err := cs.ExportKeyingMaterial(SASLabel, ctx[:], 32)
	if err != nil {
		return "", err
	}
	return sasDigits(out)
}

// sasDigits turns exporter bytes into six uniform digits: the first 32-bit word below the largest multiple of
// one million, modulo one million (rejection sampling, no modulo bias).
func sasDigits(out []byte) (string, error) {
	const limit = (1 << 32) / 1_000_000 * 1_000_000
	for i := 0; i+4 <= len(out); i += 4 {
		if v := binary.BigEndian.Uint32(out[i:]); v < limit {
			return fmt.Sprintf("%06d", v%1_000_000), nil
		}
	}
	return "", errors.New("relaytls: SAS rejection sampling exhausted")
}

func hasEKU(c *x509.Certificate, want x509.ExtKeyUsage) bool {
	for _, u := range c.ExtKeyUsage {
		if u == want {
			return true
		}
	}
	return false
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		panic(err)
	}
	return n
}
