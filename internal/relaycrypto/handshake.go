package relaycrypto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/flynn/noise"
)

// Cipher suite: X25519, ChaCha20-Poly1305, SHA-256 (spec 41 §4.3). SHA-256
// over BLAKE2s because WebCrypto has SHA-256 natively and every Dart/JS
// crypto package has it, so the later web and Flutter ports need no extra
// hash implementation; Noise allows either.
var suite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

const (
	// ProtocolPairing and ProtocolReconnect are the full Noise protocol names.
	ProtocolPairing   = "Noise_IKpsk2_25519_ChaChaPoly_SHA256"
	ProtocolReconnect = "Noise_IK_25519_ChaChaPoly_SHA256"

	// PairingWindow is how long a pairing secret P is valid.
	PairingWindow = 10 * time.Minute

	pskPlacement = 2
	prologueBase = "aiagent-relay-v1\x00"
	sasLabel     = "aiagent-relay-sas-v1\x00"
	// pairConfirmLabel is the device's first transport frame after IKpsk2.
	// Under psk2 the server cannot tell a wrong P from message 1; only a
	// device that knew P can produce this frame.
	pairConfirmLabel = "aiagent-pair-confirm-v1"
)

var (
	ErrNoPairing        = errors.New("relaycrypto: no pairing window open (expired, used or never opened)")
	ErrHandshake        = errors.New("relaycrypto: handshake failed")
	ErrNotAllowed       = errors.New("relaycrypto: device is not on the allowlist")
	ErrSASMismatch      = errors.New("relaycrypto: confirmation code does not match")
	ErrPairingExpired   = errors.New("relaycrypto: pairing window expired before confirmation")
	ErrUnknownDevice    = errors.New("relaycrypto: no pending pairing for this device")
	ErrServerIDMismatch = errors.New("relaycrypto: serverId does not match the server public key")
	ErrEarlyData        = errors.New("relaycrypto: handshake message carries a payload; 0-RTT data is refused")
)

// Prologue binds every handshake to the protocol version and the serverId.
func Prologue(serverID string) []byte { return []byte(prologueBase + serverID) }

// deriveSAS turns the handshake hash into 6 decimal digits. In IKpsk2 the
// hash has P mixed in (MixKeyAndHash(psk)), so a relay without P cannot
// compute it. The 64-bit to 10^6 reduction bias is about 2^-44.
func deriveSAS(h []byte) string {
	m := sha256.Sum256(append([]byte(sasLabel), h...))
	return fmt.Sprintf("%06d", binary.BigEndian.Uint64(m[:8])%1_000_000)
}

// --- server ---------------------------------------------------------------

// Options are the server's injectable dependencies.
type Options struct {
	Now  func() time.Time // nil: time.Now
	Rand io.Reader        // nil: crypto/rand
	// Store persists the allowlist (A4). With it, the allowlist is loaded from the store at start, and
	// AllowBoundDevice and Revoke write through to it. nil: in memory only, as in T1.
	Store *DeviceStore
}

// PairingTicket is what goes into the QR code / link fragment.
type PairingTicket struct {
	ServerID            string
	ServerPublic        []byte            // X25519, pinned for Noise
	ServerSigningPublic ed25519.PublicKey // Ed25519, part of serverId
	Secret              []byte            // P, 32 bytes
	ExpiresAt           time.Time
}

type pairWindow struct {
	secret  []byte
	expires time.Time
}

type pendingDevice struct {
	pub     []byte
	sas     string
	expires time.Time
	session *Session
}

// Server holds the server identity, the one open pairing window, devices
// waiting for Confirm, the allowlist and the live sessions per device.
type Server struct {
	id   *ServerIdentity
	now  func() time.Time
	rand io.Reader

	mu      sync.Mutex
	window  *pairWindow
	pending map[string]*pendingDevice
	allow   map[string][]byte
	live    map[string]map[*Session]struct{}
	store   *DeviceStore
}

// NewServer makes a server. Without Options.Store it is in-memory only; with one, the allowlist starts
// as the store's active (not revoked) devices.
func NewServer(id *ServerIdentity, o Options) *Server {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Rand == nil {
		o.Rand = rand.Reader
	}
	s := &Server{
		id: id, now: o.Now, rand: o.Rand,
		pending: map[string]*pendingDevice{},
		allow:   map[string][]byte{},
		live:    map[string]map[*Session]struct{}{},
		store:   o.Store,
	}
	if o.Store != nil {
		for h, pub := range o.Store.activeKeys() {
			s.allow[h] = pub
		}
	}
	return s
}

// OpenPairing creates a fresh one-time P valid for PairingWindow. It
// replaces any earlier unused P.
func (s *Server) OpenPairing() (PairingTicket, error) {
	p := make([]byte, keyLen)
	if _, err := io.ReadFull(s.rand, p); err != nil {
		return PairingTicket{}, fmt.Errorf("relaycrypto: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.window != nil {
		clear(s.window.secret)
	}
	exp := s.now().Add(PairingWindow)
	s.window = &pairWindow{secret: clone(p), expires: exp}
	return PairingTicket{
		ServerID: s.id.ServerID(), ServerPublic: s.id.StaticPublic(), ServerSigningPublic: s.id.SigningPublic(),
		Secret: p, ExpiresAt: exp,
	}, nil
}

// takeWindow consumes the open P, whatever happens next.
func (s *Server) takeWindow() (*pairWindow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.window
	s.window = nil
	if w == nil {
		return nil, ErrNoPairing
	}
	if !s.now().Before(w.expires) {
		clear(w.secret)
		return nil, ErrNoPairing
	}
	return w, nil
}

func (s *Server) responder(psk []byte) (*noise.HandshakeState, error) {
	cfg := noise.Config{
		CipherSuite:   suite,
		Random:        s.rand,
		Pattern:       noise.HandshakeIK,
		Initiator:     false,
		Prologue:      Prologue(s.id.ServerID()),
		StaticKeypair: s.id.dh,
	}
	if psk != nil {
		cfg.PresharedKey = psk
		cfg.PresharedKeyPlacement = pskPlacement
	}
	return noise.NewHandshakeState(cfg)
}

// ServerPairing is a pairing handshake the server answered but the device
// has not yet proven it knew P.
type ServerPairing struct {
	srv        *Server
	deviceHash string
	devicePub  []byte
	sas        string
	expires    time.Time
	session    *Session
}

// AcceptPairing reads IKpsk2 message 1 and returns message 2. P is consumed
// by this call whether or not the handshake later succeeds.
func (s *Server) AcceptPairing(msg1 []byte) ([]byte, *ServerPairing, error) {
	w, err := s.takeWindow()
	if err != nil {
		return nil, nil, err
	}
	defer clear(w.secret)
	return s.acceptPairing(msg1, w.secret, w.expires)
}

// AcceptPairingWith is AcceptPairing for a secret the caller owns (slice A3: the secret is the world's
// pairing ticket, whose single use the caller has already taken). It does not touch the server's own
// pairing window. The caller's secret is not kept; a secret already past expires is refused.
func (s *Server) AcceptPairingWith(msg1, secret []byte, expires time.Time) ([]byte, *ServerPairing, error) {
	if len(secret) != keyLen || !s.now().Before(expires) {
		return nil, nil, ErrNoPairing
	}
	return s.acceptPairing(msg1, secret, expires)
}

func (s *Server) acceptPairing(msg1, secret []byte, expires time.Time) ([]byte, *ServerPairing, error) {
	hs, err := s.responder(secret)
	if err != nil {
		return nil, nil, err
	}
	payload, _, _, err := hs.ReadMessage(nil, msg1)
	if err != nil {
		return nil, nil, ErrHandshake
	}
	if len(payload) != 0 {
		return nil, nil, ErrEarlyData
	}
	msg2, cs1, cs2, err := hs.WriteMessage(nil, nil)
	if err != nil || cs1 == nil {
		return nil, nil, ErrHandshake
	}
	pub := clone(hs.PeerStatic())
	dh := DeviceHash(pub)
	h := hs.ChannelBinding()
	return msg2, &ServerPairing{
		srv: s, deviceHash: dh, devicePub: pub, sas: deriveSAS(h), expires: expires,
		session: newSession(cs2, cs1, h, dh),
	}, nil
}

// DeviceHash names the device that sent message 1.
func (p *ServerPairing) DeviceHash() string { return p.deviceHash }

// Complete checks the device's key-confirmation frame (proof it knew P) and
// parks the device until the owner calls Server.Confirm. The device is NOT
// on the allowlist yet.
func (p *ServerPairing) Complete(confirmFrame []byte) error {
	pt, err := p.session.Open(confirmFrame)
	if err != nil || subtle.ConstantTimeCompare(pt, []byte(pairConfirmLabel)) != 1 {
		p.session.Close()
		return ErrHandshake
	}
	s := p.srv
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.now().Before(p.expires) {
		p.session.Close()
		return ErrPairingExpired
	}
	if old := s.pending[p.deviceHash]; old != nil {
		old.session.Close()
	}
	s.pending[p.deviceHash] = &pendingDevice{pub: p.devicePub, sas: p.sas, expires: p.expires, session: p.session}
	return nil
}

// Confirm is the owner typing the 6 digits shown on the phone into aiagent.
// A match adds the device to the allowlist and returns the server side of
// the pairing session. One attempt only: a mismatch drops the pending device
// and it must pair again with a new P.
func (s *Server) Confirm(deviceHash, sas string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[deviceHash]
	if p == nil {
		return nil, ErrUnknownDevice
	}
	delete(s.pending, deviceHash)
	if !s.now().Before(p.expires) {
		p.session.Close()
		return nil, ErrPairingExpired
	}
	if subtle.ConstantTimeCompare([]byte(sas), []byte(p.sas)) != 1 {
		p.session.Close()
		return nil, ErrSASMismatch
	}
	s.allow[deviceHash] = p.pub
	s.trackLocked(deviceHash, p.session)
	return p.session, nil
}

// ConfirmBound is Confirm for a server with a device store (slice A3): the owner typed the 6 digits, and
// only a match calls bind, which mints the device token and returns its binding. The binding is then
// persisted and the device allowed, in that order (an entry that could not be stored is not allowed). If the
// store refuses, unbind (may be nil) is called with the binding so the caller can take the token back.
// One attempt only: the pending device is gone whatever happens. A mismatch, an expired window or an
// unknown device never calls bind.
func (s *Server) ConfirmBound(deviceHash, sas string, bind func() (DeviceBinding, error), unbind func(DeviceBinding)) (*Session, error) {
	if s.store == nil {
		return nil, errors.New("relaycrypto: ConfirmBound needs a device store")
	}
	s.mu.Lock()
	p := s.pending[deviceHash]
	if p == nil {
		s.mu.Unlock()
		return nil, ErrUnknownDevice
	}
	delete(s.pending, deviceHash)
	s.mu.Unlock()
	if !s.now().Before(p.expires) {
		p.session.Close()
		return nil, ErrPairingExpired
	}
	if subtle.ConstantTimeCompare([]byte(sas), []byte(p.sas)) != 1 {
		p.session.Close()
		return nil, ErrSASMismatch
	}
	// bind runs without s.mu: it calls into the world, which may call back into a revoke.
	b, err := bind()
	if err != nil {
		p.session.Close()
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.Put(deviceHash, DeviceRecord{PublicKey: hex.EncodeToString(p.pub), DeviceID: b.DeviceID, Name: b.Name, TokenHash: b.TokenHash}); err != nil {
		p.session.Close()
		if unbind != nil {
			unbind(b)
		}
		return nil, err
	}
	s.allow[deviceHash] = p.pub
	s.trackLocked(deviceHash, p.session)
	return p.session, nil
}

// DropPending forgets a device that finished the handshake but was never confirmed (its connection ended).
// Unlike Revoke it never touches the allowlist, so a device that is already paired is left alone.
func (s *Server) DropPending(deviceHash string) {
	s.mu.Lock()
	p := s.pending[deviceHash]
	delete(s.pending, deviceHash)
	s.mu.Unlock()
	if p != nil {
		p.session.Close()
	}
}

// AllowDevice puts a device's X25519 public key on the allowlist without a
// pairing, for keys the operator or a test provisioned out of band (relay
// slice T1). It does no key confirmation: whoever calls it vouches for the
// key. Returns the deviceHash. Revoke undoes it.
//
// On a server with a store this is refused: an entry with no token binding
// would vanish at the next start. Use AllowBoundDevice.
func (s *Server) AllowDevice(devicePub []byte) (string, error) {
	if len(devicePub) != keyLen {
		return "", errors.New("relaycrypto: device key must be 32 bytes")
	}
	if s.store != nil {
		return "", errors.New("relaycrypto: this server persists its allowlist; use AllowBoundDevice")
	}
	dh := DeviceHash(devicePub)
	s.mu.Lock()
	s.allow[dh] = clone(devicePub)
	s.mu.Unlock()
	return dh, nil
}

// DeviceBinding ties a relay device to the device token it was paired with.
type DeviceBinding struct {
	DeviceID  string // the id of the token record in internal/world
	Name      string
	TokenHash string // hex SHA-256 of the device token; never the token
}

// AllowBoundDevice persists the device (public key, binding) and puts it on the allowlist. The write
// comes first: a device whose entry could not be stored is not allowed. Needs Options.Store.
func (s *Server) AllowBoundDevice(devicePub []byte, b DeviceBinding) (string, error) {
	if s.store == nil {
		return "", errors.New("relaycrypto: AllowBoundDevice needs a device store")
	}
	if len(devicePub) != keyLen {
		return "", errors.New("relaycrypto: device key must be 32 bytes")
	}
	dh := DeviceHash(devicePub)
	// One lock for the write and the insert, so a Revoke cannot slip between them and be undone.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.Put(dh, DeviceRecord{PublicKey: hex.EncodeToString(devicePub), DeviceID: b.DeviceID, Name: b.Name, TokenHash: b.TokenHash}); err != nil {
		return "", err
	}
	s.allow[dh] = clone(devicePub)
	return dh, nil
}

// AcceptReconnect reads IK message 1 from an allowlisted device and returns
// message 2 plus the server session. Message 1 is 0-RTT and replayable, so
// any payload in it is refused.
func (s *Server) AcceptReconnect(msg1 []byte) ([]byte, *Session, error) {
	hs, err := s.responder(nil)
	if err != nil {
		return nil, nil, err
	}
	payload, _, _, err := hs.ReadMessage(nil, msg1)
	if err != nil {
		return nil, nil, ErrHandshake
	}
	pub := hs.PeerStatic()
	dh := DeviceHash(pub)
	s.mu.Lock()
	known, ok := s.allow[dh]
	s.mu.Unlock()
	if !ok || subtle.ConstantTimeCompare(known, pub) != 1 {
		return nil, nil, ErrNotAllowed
	}
	if len(payload) != 0 {
		return nil, nil, ErrEarlyData
	}
	msg2, cs1, cs2, err := hs.WriteMessage(nil, nil)
	if err != nil || cs1 == nil {
		return nil, nil, ErrHandshake
	}
	sess := newSession(cs2, cs1, hs.ChannelBinding(), dh)
	s.mu.Lock()
	if _, still := s.allow[dh]; !still { // revoked while we were answering
		s.mu.Unlock()
		sess.Close()
		return nil, nil, ErrNotAllowed
	}
	s.trackLocked(dh, sess)
	s.mu.Unlock()
	if s.store != nil {
		s.store.Touch(dh)
	}
	return msg2, sess, nil
}

func (s *Server) trackLocked(dh string, sess *Session) {
	if s.live[dh] == nil {
		s.live[dh] = map[*Session]struct{}{}
	}
	s.live[dh][sess] = struct{}{}
	sess.onClose = func() {
		s.mu.Lock()
		delete(s.live[dh], sess)
		if len(s.live[dh]) == 0 {
			delete(s.live, dh)
		}
		s.mu.Unlock()
	}
}

// IsAllowed reports whether deviceHash is on the allowlist.
func (s *Server) IsAllowed(deviceHash string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.allow[deviceHash]
	return ok
}

// Revoke removes a device from the allowlist and pending list and closes its
// live sessions at once, without asking the relay. Reports whether the
// device was known.
func (s *Server) Revoke(deviceHash string) bool {
	known, _ := s.RevokeDevice(deviceHash)
	return known
}

// RevokeDevice is Revoke that also persists: the allowlist entry and the live sessions go first (so
// the device is refused in this process whatever happens next), then the store marks it revoked and
// pending for the relay. A non-nil error means the file could not be written; the revoke still
// holds in memory and the caller must retry or report it. It is safe to call twice.
func (s *Server) RevokeDevice(deviceHash string) (bool, error) {
	known, finish, err := s.RevokeDeviceDeferred(deviceHash)
	finish()
	return known, err
}

// RevokeDeviceDeferred is RevokeDevice with the closing of the live Noise sessions held back: the allowlist entry,
// the pending pairing and the store are changed at once (the device is refused from this call on, so a new IK of it
// fails), and finish() closes what was live. Between the two a caller can still seal one last frame on a live
// session, for example the mux ERROR(0, E_REVOKED) that tells the device why it is being cut off (review W3).
// finish must always be called; it is safe to call twice.
func (s *Server) RevokeDeviceDeferred(deviceHash string) (known bool, finish func(), err error) {
	s.mu.Lock()
	_, allowed := s.allow[deviceHash]
	p := s.pending[deviceHash]
	delete(s.allow, deviceHash)
	delete(s.pending, deviceHash)
	var live []*Session
	for sess := range s.live[deviceHash] {
		live = append(live, sess)
	}
	delete(s.live, deviceHash)
	var storeErr error
	var storeKnew bool
	if s.store != nil {
		// Under s.mu, so AllowBoundDevice cannot interleave and undo it.
		storeKnew, storeErr = s.store.Revoke(deviceHash)
	}
	s.mu.Unlock()
	finish = func() {
		if p != nil {
			p.session.Close()
		}
		for _, sess := range live {
			sess.Close()
		}
	}
	return allowed || p != nil || storeKnew, finish, storeErr
}

// --- device ---------------------------------------------------------------

// Device is the phone/web side: its static key and the pinned server
// identity (both public keys and the serverId derived from them).
type Device struct {
	static        noise.DHKey
	serverPub     []byte
	serverSignPub ed25519.PublicKey
	serverID      string
	rand          io.Reader
}

// NewDevice pins the server identity from the pairing link. The serverId
// must be derived from BOTH public keys, so a link (or relay) cannot pair
// the victim's X25519 key with a different Ed25519 key, or either key under
// someone else's id. rng nil means crypto/rand.
func NewDevice(static noise.DHKey, serverID string, serverPub []byte, serverSignPub ed25519.PublicKey, rng io.Reader) (*Device, error) {
	if len(serverPub) != keyLen || len(static.Private) != keyLen || len(static.Public) != keyLen {
		return nil, errors.New("relaycrypto: keys must be 32 bytes")
	}
	if len(serverSignPub) != ed25519.PublicKeySize {
		return nil, errors.New("relaycrypto: server signing key must be 32 bytes")
	}
	if ServerID(serverPub, serverSignPub) != serverID {
		return nil, ErrServerIDMismatch
	}
	if rng == nil {
		rng = rand.Reader
	}
	return &Device{
		static: static, serverPub: clone(serverPub), serverSignPub: clone(serverSignPub),
		serverID: serverID, rand: rng,
	}, nil
}

// ServerSigningPublic is the pinned server Ed25519 key.
func (d *Device) ServerSigningPublic() ed25519.PublicKey { return clone(d.serverSignPub) }

// Hash is this device's deviceHash.
func (d *Device) Hash() string { return DeviceHash(d.static.Public) }

func (d *Device) initiator(psk []byte) (*noise.HandshakeState, error) {
	cfg := noise.Config{
		CipherSuite:   suite,
		Random:        d.rand,
		Pattern:       noise.HandshakeIK,
		Initiator:     true,
		Prologue:      Prologue(d.serverID),
		StaticKeypair: d.static,
		PeerStatic:    d.serverPub,
	}
	if psk != nil {
		cfg.PresharedKey = psk
		cfg.PresharedKeyPlacement = pskPlacement
	}
	return noise.NewHandshakeState(cfg)
}

// deviceHandshake is an in-flight device handshake.
type deviceHandshake struct {
	d  *Device
	hs *noise.HandshakeState
}

// DevicePairing is an in-flight IKpsk2 pairing on the device.
type DevicePairing struct{ deviceHandshake }

// DeviceReconnect is an in-flight IK reconnect on the device.
type DeviceReconnect struct{ deviceHandshake }

// StartPairing writes IKpsk2 message 1 using P from the pairing link.
func (d *Device) StartPairing(secret []byte) (*DevicePairing, []byte, error) {
	if len(secret) != keyLen {
		return nil, nil, errors.New("relaycrypto: pairing secret must be 32 bytes")
	}
	h, msg1, err := d.start(secret)
	if err != nil {
		return nil, nil, err
	}
	return &DevicePairing{h}, msg1, nil
}

// StartReconnect writes IK message 1 (no payload).
func (d *Device) StartReconnect() (*DeviceReconnect, []byte, error) {
	h, msg1, err := d.start(nil)
	if err != nil {
		return nil, nil, err
	}
	return &DeviceReconnect{h}, msg1, nil
}

func (d *Device) start(psk []byte) (deviceHandshake, []byte, error) {
	hs, err := d.initiator(psk)
	if err != nil {
		return deviceHandshake{}, nil, err
	}
	msg1, _, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		return deviceHandshake{}, nil, err
	}
	return deviceHandshake{d: d, hs: hs}, msg1, nil
}

func (h *deviceHandshake) finish(msg2 []byte) (*Session, error) {
	payload, cs1, cs2, err := h.hs.ReadMessage(nil, msg2)
	if err != nil || cs1 == nil {
		return nil, ErrHandshake
	}
	if len(payload) != 0 {
		return nil, ErrHandshake
	}
	return newSession(cs1, cs2, h.hs.ChannelBinding(), h.d.Hash()), nil
}

// Finish (pairing) reads message 2 and returns the session, the 6-digit code
// to show the owner, and the key-confirmation frame to send to the server.
func (h *DevicePairing) Finish(msg2 []byte) (*Session, string, []byte, error) {
	sess, err := h.finish(msg2)
	if err != nil {
		return nil, "", nil, err
	}
	frame, err := sess.Seal([]byte(pairConfirmLabel))
	if err != nil {
		return nil, "", nil, err
	}
	return sess, deriveSAS(sess.handshakeHash), frame, nil
}

// Finish (reconnect) reads IK message 2.
func (h *DeviceReconnect) Finish(msg2 []byte) (*Session, error) { return h.finish(msg2) }

// PublicKeys returns the server's X25519 (Noise) and Ed25519 (relay challenge) public keys, which the pairing
// link carries (PairLinkFragment). Public values only.
func (s *Server) PublicKeys() (x25519Pub, ed25519Pub []byte) {
	return s.id.StaticPublic(), s.id.SigningPublic()
}
