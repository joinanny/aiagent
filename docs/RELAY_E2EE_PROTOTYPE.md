# Relay E2EE prototype (task C04)

Status: **PROTOTYPE FOR EXTERNAL SECURITY REVIEW. It has NOT had an independent
review and must not carry real data.** It is not wired into the relay client
(`internal/relayclient`), the HTTP API, or any default code path; nothing in the
module imports `internal/relaycrypto`. Nothing is deployed.

Inputs: spec draft 41 (relay protocol), threat model 43 (abuse cases A1-A8,
reviewer questions in §7), v0 transport contract 42 (no E2EE, TOFU; not copied).

Pattern-level Noise Explorer / ProVerif results for `IK` and `IKpsk2` (not a code
audit): `docs/RELAY_NOISE_EXPLORER.md`.

## What is built

Package `internal/relaycrypto` (Go, about 800 lines plus 850 lines of tests):

| File | What |
|---|---|
| `identity.go` | Server identity (static X25519 + Ed25519), `ServerID`, `DeviceHash`, 0600 atomic key storage, relay challenge sign/verify |
| `handshake.go` | `Server` (pairing window, pending devices, `Confirm`, allowlist, `Revoke`, IK reconnect) and `Device` (pins the server key, pairs, reconnects) |
| `session.go` | `Session`: Noise transport CipherStates, 64 KiB frame cap, fail-closed decryption |
| `testdata/vectors.json` | Deterministic interop vectors for Dart/JS ports |

### Flow

Pairing (Noise `IKpsk2`):

1. `srv.OpenPairing()` makes a 32-byte random P valid for 10 minutes and returns
   a `PairingTicket` (`serverId`, server X25519 **and** Ed25519 public keys, P,
   expiry) for the QR code or link fragment. A new ticket replaces any unused
   earlier one.
2. `NewDevice(key, serverId, serverPub, serverSignPub)` pins both server keys and
   refuses a link whose `serverId` is not `ServerID(serverPub, serverSignPub)`.
   `dev.StartPairing(P)` writes message 1 (empty payload).
3. `srv.AcceptPairing(msg1)` **consumes P on this call**, whether the handshake
   later succeeds or not, then writes message 2 (empty payload).
4. `devicePairing.Finish(msg2)` returns the session, the 6-digit SAS to show on
   the phone, and a key-confirmation frame (the transport encryption of
   `aiagent-pair-confirm-v1`). Under psk2 the server cannot tell a wrong P from
   message 1; this frame is the device's proof that it knew P.
5. `serverPairing.Complete(frame)` checks that proof and parks the device as
   *pending*. It is **not** on the allowlist.
6. `srv.Confirm(deviceHash, sas)`: the owner types the code shown on the phone
   into aiagent. A match adds the device to the allowlist and returns the
   server's session. A mismatch drops the pending device (one attempt; pair again
   with a new P). Pending devices expire with the pairing window.

Reconnect (Noise `IK`): `dev.StartReconnect()` → `srv.AcceptReconnect(msg1)` →
`deviceReconnect.Finish(msg2)`. The server refuses a device whose static key is
not on the allowlist (`ErrNotAllowed`) and any message 1 that carries a payload
(`ErrEarlyData`).

Revocation: `srv.Revoke(deviceHash)` removes the device from the allowlist and
the pending list and closes every live session of that device at once, without
asking the relay. Its next IK handshake fails.

Transport: `Session.Seal`/`Open`. Frames are at most `MaxFrameLen` = 65535 bytes
(Noise's message limit, under the relay's 64 KiB), so a payload is at most 65519
bytes. Nonces are implicit 64-bit counters (flynn/noise `CipherState`), so a
replayed, reordered, dropped, reflected or tampered frame fails authentication.
**Any failure closes the session** (fail closed); the peer must handshake again.

## Choices

- **Cipher suite: `25519_ChaChaPoly_SHA256`** (as in spec 41). SHA-256 rather
  than BLAKE2s because WebCrypto provides SHA-256 natively and every mainstream
  Dart and JS crypto package has it; the web and Flutter ports then need no extra
  hash implementation. Security-wise Noise treats both as fine.
- **Prologue:** `"aiagent-relay-v1" || 0x00 || serverId`, binding every
  handshake to the protocol version and the server identity.
- **Empty handshake payloads.** Nothing rides in message 1 or 2. Message 1 of IK
  is 0-RTT and replayable (see below), so it carries nothing; the server refuses a
  non-empty one.
- **Key confirmation after IKpsk2.** psk2 means the PSK enters only in message 2,
  so the server learns whether the device knew P only from the device's first
  transport frame. The prototype makes that frame explicit (`Complete`).
- **SAS:** `decimal(uint64_be(SHA-256("aiagent-relay-sas-v1" || 0x00 || h)[0:8]) mod 10^6)`,
  zero-padded to 6 digits, where `h` is the final Noise handshake hash (channel
  binding). In IKpsk2 `h` has P mixed in (`MixKeyAndHash(psk)`), so a relay that
  does not know P cannot compute the code. Reduction bias about 2^-44. Direction:
  the phone **shows** the code and the owner **types** it into aiagent; typing is
  harder to click through than a yes/no prompt. One attempt per pairing.
- **Server key storage:** one JSON file `relay-identity.json`
  (`{version, x25519Private, ed25519Seed}`, hex) in the given state dir, written
  as a 0600 temp file in the same dir, fsynced, then hard-linked into place
  (`os.Link`, which fails if the file exists, so two racing first starts cannot
  overwrite each other; the loser loads the winner's key), then the dir is
  fsynced. A file with any group/other permission bit is refused, not repaired.
  Plaintext at rest, like the v0 key; OS keychain storage is not done.
- **`serverId`** (PM decision on F1, 2026-12-03):
  `lowercase(base32_nopad(SHA-256("aiagent-server-id-v1" || 0x00 || x25519Pub || ed25519Pub)))[0:26]`
  (130 bits, domain-separated). Both keys are fixed 32 bytes, so the
  concatenation is unambiguous. **`deviceHash`:** `hex(SHA-256(deviceX25519Pub))`.
- **Relay challenge (spec 41 §5):** Ed25519 signature over
  `"aiagent-relay-challenge-v1" || 0x00 || serverId || x25519Pub || ed25519Pub || challenge`.
  `VerifyRelayChallenge` checks that `serverId` derives from **both** presented
  keys, then the signature under the Ed25519 key. The relay does not learn that the
  signer also holds the X25519 private key and does not need to: the id commits to
  both keys, and only the X25519 holder can complete Noise with devices.
- **Allowlist is in memory only.** Persisting it (and binding it to the
  `X-Aiagent-Token` issued at pairing) is integration work, not done.

## Library: github.com/flynn/noise v1.1.0

- **Version:** v1.1.0 (latest tag found by `go list -m -versions`), pinned in
  `go.mod` with its `go.sum` hash. Its own `golang.org/x/crypto` requirement is
  raised by MVS to the module's existing v0.58.0.
- **Licence:** BSD 3-Clause ("Copyright (c) 2015 Prime Directive, Inc."), read
  from the module's `LICENSE` file. Permissive; keep the notice in redistributions.
- **Audit status, as found:** no dedicated audit of flynn/noise was found. It was
  reviewed **indirectly** as a dependency in Cure53's 2021 audit of the dnstt /
  Turbo Tunnel DNS tunnel (commissioned by UC Berkeley). That audit found two
  nonce-handling bugs (nonce wrap after 2^64 messages; `Decrypt` advancing the
  nonce on failure, a DoS), published as CVE-2021-4239 / GHSA-g9mp-8g3h-3c5c /
  GO-2022-0425, fixed in v1.0.0. v1.1.0 includes the fix: the source checks
  `n > MaxNonce` and only increments the nonce after a successful decrypt. Sources:
  <https://github.com/flynn/noise/security/advisories/GHSA-g9mp-8g3h-3c5c>,
  <https://pkg.go.dev/vuln/GO-2022-0425>, <https://www.cve.org/CVERecord?id=CVE-2021-4239>,
  <https://cure53.de/pentest-report_turbotunnel.pdf> (not opened by us; cited by
  the advisory and the dnstt author).
- **Conformance:** flynn's own suite (`go test` on the module, 17 gocheck tests,
  including 1920 handshake vectors with 4 `IKpsk2_25519_ChaChaPoly_SHA256` cases)
  passed on this machine. Caveat: those vectors are generated by flynn's own
  `vectorgen`, so they prove stability, not independent conformance. We did
  **not** cross-check against cacophony or snow vectors.
- **Things a reviewer should know about the library:** it does not zero key
  material (Go cannot guarantee that anyway); X25519 goes through
  `golang.org/x/crypto/curve25519.X25519`, which returns an error on a low-order
  (all-zero) shared secret, so an invalid peer key fails the handshake.

Judgement: suitable for a prototype, so we did not hand-roll Noise. Not a
substitute for review.

## Threat-model gaps: closed here, and still open

Closed by this prototype (in code, with tests):

| Gap | How | Test |
|---|---|---|
| **A2** serverId squatting via TOFU (device and relay) | self-certifying `serverId` over both public keys; the device refuses a link whose id does not hash from both keys; Noise pins the X25519 key, so an impostor cannot complete a handshake; the relay accepts a challenge only from the Ed25519 key the id commits to (F1, closed) | `TestDeviceRejectsServerIDMismatch`, `TestServerIDIsSelfCertifying`, `TestRelayChallenge`, `TestSquatterWithOwnSigningKeyIsRejected` |
| **A3** stolen phone: revocation | `Revoke` removes from the allowlist and closes live sessions at once, no relay involved | `TestRevokedDeviceCannotIK`, `TestConcurrentTrafficAndRevoke` |
| **A4** pairing link intercepted | P one-time and consumed on first use, 10-minute window, superseded by a new ticket; device must prove P; **owner must type the phone's 6-digit code** before the device is allowed | `TestPairingWrongSecretFails`, `TestPairingExpiredSecretFails`, `TestPairingSecretReusedFails`, `TestSASMismatchNeverAddsDevice`, `TestUnconfirmedDeviceCannotIK` |
| **A6** homemade Noise in Dart/JS | `testdata/vectors.json` (fixed keys, P, prologue, ephemerals, messages, transport ciphertexts, handshake hash, SAS, ids) that a port must reproduce byte for byte | `TestVectors`, `TestVectorsIndependentCheck` |
| Transport integrity | AEAD + counter nonces; tamper, replay, reorder, reflect, oversize all rejected; fail closed | `TestTamperedFrameRejected`, `TestReplayedFrameRejected`, `TestReorderedFrameRejected`, `TestReflectedFrameRejected`, `TestFrameOver64KiBRejected` |

**F1, closed.** Spec 41's `serverId = base32(SHA-256(x25519Pub))[:26]` did not
bind the Ed25519 key. The X25519 public key is in every pairing link, so anyone
could present the victim's X25519 key with their own Ed25519 key and pass the
relay challenge: confidentiality held (the squatter cannot complete Noise), but
the relay slot could be squatted, the availability half of A2. Fixed by the PM's
decision: the id now hashes both public keys under the label
`aiagent-server-id-v1`, the pairing link and the device's pinned identity carry
both keys, the device rejects an id that does not match both, and the relay
challenge verifies the Ed25519 key against that same id.
`TestSquatterWithOwnSigningKeyIsRejected` shows the squatter now fails at the
relay (`ErrServerIDMismatch`), fails to sign for the victim's Ed25519 key, and is
refused by the device.

Partly closed or open:

- **A3, token half:** revoking the transport key does not revoke the
  `X-Aiagent-Token` issued at pairing. Integration must bind the token to the
  `deviceHash` (one token per device) and revoke both together.
- **A4, residual:** whoever uses P first wins (by design); the relay itself can
  burn P with a junk message 1 (DoS only, the owner sees the code never arrives
  and makes a new ticket). The SAS defends against an approver who clicks through,
  not against an owner who types a code read off the attacker's screen.
- **A5** tenant DoS at the relay: out of scope here.
- **A7 web client:** open. Browser JS that does the decryption is served by us;
  XSS or a changed bundle exposes keys in IndexedDB and plaintext. Not addressed.
- **A8 SSE / HTTP-over-frames flow control:** open. This package only seals and
  opens frames; windows, max concurrent streams per connection and backpressure
  are not designed.
- **Metadata:** the relay still sees `serverId`, `deviceHash`, timing and sizes.
  No padding. Not a goal of spec 41.
- **`deviceHash` in the URL (v0 `?device=`):** should not carry over. The relay
  needs `deviceHash` only to filter; it should arrive in the first WebSocket frame
  after upgrade (or a header for native clients), never in the query string, which
  ends up in edge/access logs. In IK the device static key is encrypted inside
  message 1, so the relay cannot derive `deviceHash` itself; sending it is a
  separate, deliberate disclosure for filtering.
- **IK message 1 replay (reviewer question 7.1):** IK's first message is 0-RTT
  and has no server freshness, so a relay that recorded it can replay it and the
  server **will** answer with a fresh message 2 (`TestReplayedFirstIKMessage`).
  Impact is bounded because (1) the server refuses any payload in message 1, so a
  replay triggers no action; (2) the replayer lacks the device's ephemeral and
  static private keys, so it cannot read message 2 or any server frame and cannot
  produce one frame the server accepts (the captured frame fails on the new keys).
  Residual: a replay costs the server a handshake (DoS) and reveals that the
  device key is still accepted. Rules for integration: never act on anything before
  the device's first transport frame; optionally cache recent device ephemerals.
- **KCI:** IK is vulnerable to key-compromise impersonation of the device to the
  server if the **server's** static key leaks (standard Noise property). Then the
  attacker has everything anyway, but it should be stated.
- **No forward-secrecy statement for message 1 of IK** (encrypted only to the
  server static): standard Noise property, payload is empty here.
- **Rekeying:** not done; `ErrMaxNonce` would surface after 2^64-1 frames.
- **Key storage on the server** is plaintext 0600; on devices it is not built.

## Proposed changes to spec 41

Found while building this prototype. The prototype already behaves this way;
spec 41 should say so.

1. **§3 identity: `serverId` hashes both public keys** (F1, PM decision):
   `lowercase(base32_nopad(SHA-256("aiagent-server-id-v1" || 0x00 || x25519Pub || ed25519Pub)))[:26]`.
   §4.2's pairing link must carry the Ed25519 public key as well as the X25519 one.
2. **§4 pairing: add an explicit key-confirmation step.** With `IKpsk2` the PSK
   enters only in message 2, so the server cannot tell a wrong P from message 1.
   It learns that the device knew P only when the device's first transport frame
   decrypts. The spec should require that frame (here the encryption of
   `aiagent-pair-confirm-v1`) and the owner's SAS confirmation **before** §4.4
   records the device or issues any `X-Aiagent-Token`.
3. **§4 reconnect: IK message 1 is 0-RTT and replayable.** The spec should forbid
   any payload in handshake messages and require that the server acts on nothing
   until the device's first transport frame authenticates.
4. **§5 frame size: "≤ 64 KiB" cannot be exact.** Noise caps a message at 65535
   bytes, not 65536. The encrypted frame is at most 65535 bytes, so a frame carries
   at most 65519 bytes of payload (16-byte tag). The HTTP-over-frames layer (§6)
   must chunk to that.

## Questions for the external reviewer

1. Is `IKpsk2` (pair) + `IK` (reconnect) right for this threat model, or should
   reconnect use `XK`/`XX` with a server-issued nonce to remove 0-RTT replay?
2. F1 was closed by hashing both public keys into `serverId`. Is that enough, or
   should the relay challenge also prove possession of the X25519 private key?
3. Is the SAS derivation (SHA-256 over a label and `h`, 6 digits, one attempt,
   owner types the phone's code) sound? Should it use HKDF, or Noise's
   `GetHandshakeHash` through a split-derived key instead?
4. Is an explicit key-confirmation frame after psk2 the right way to learn that
   the device knew P, or should the PSK move to `psk1`/`psk0`, losing the
   property that P is not needed to build message 1?
5. Fail closed on any frame error: acceptable, given that the relay can force a
   reconnect anyway?
6. Should we cache device ephemerals from IK message 1 for the life of the
   pairing to drop replays, and is it worth the state?
7. flynn/noise: is its indirect review (Cure53 2021, via dnstt) enough for this
   use, and should we add cross-implementation vectors (cacophony/snow) to CI?
8. Key storage: plaintext 0600 JSON on the server; Keychain/Keystore access
   control on the phone (threat model 43 §7.5).
9. Binding `X-Aiagent-Token` to `deviceHash`, and revoking both together (A3).
10. How `deviceHash` should reach the relay (first frame vs header) without
    becoming a stable tracking identifier across tenants.

## How to run

```bash
go test -race ./internal/relaycrypto/
go vet ./internal/relaycrypto/
go build ./...
# regenerate vectors after an intended protocol change:
go test ./internal/relaycrypto -run 'TestVectors$' -update
```
