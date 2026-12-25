# V6 relay v2: OS-native TLS 1.3 through the blind relay

- Date: 2026-12-20. Branch `feat/relay-tls-v2`, off `poc/relay-native-tls`.
- Status: phase 1 (Go host and Worker). Phones (Swift, Kotlin) are phase 2. Not deployed, not enabled by default, no real data.
- Replaces for new phones: the hand-written Noise IK/IKpsk2 of `internal/relaycrypto`. v1 is not touched and keeps serving existing phones and the browser.
- Inputs: `V6_RELAY_NATIVE_TLS_POC.md` (the proof of concept and its Apple and Android interop run), `V6_RELAY_PHASE1.md`, `V6_RELAY_G2_DESIGN.md`, `V6_VECTORS.md`.
- Review language: any review of this design is an AI-assisted review, not an independent cryptographic audit. Nothing here may be quoted publicly as "audited".

## 1. What v2 is, in one page

The phone and the host run a standard TLS 1.3 session with mutual authentication. The relay Worker only forwards the bytes of that session between two WebSockets; it has no key and never terminates TLS. Nothing in the repository implements a handshake, a record layer or a key schedule: `crypto/tls` on the host, `Network.framework` on Apple, platform `SSLSocket` on Android.

| Piece | v1 (Noise) | v2 (this document) |
|---|---|---|
| Channel | Noise IK / IKpsk2, own code | TLS 1.3, mTLS, OS stacks |
| Host identity | X25519 + Ed25519 keys, id from both | per-host P-256 CA (name-constrained), id from the CA pin |
| Device identity | X25519 static key | P-256 key in Keychain/Keystore, self-signed clientAuth certificate |
| Pairing secret in the key schedule | yes (IKpsk2 psk = ticket) | no (accepted delta, section 8) |
| Pairing check | SAS from the handshake hash | SAS from the TLS exporter, bound to the ticket |
| Worker route | `/v0/server/<id>`, `/v0/device/<id>` | `/v2/server/<id>`, `/v2/device/<id>` |
| App protocol on top | relaymux frames, Noise-sealed | the same relaymux frames, carried inside TLS |
| Host flag | `--relay-noise` | `--relay-tls` (also `AIAGENT_RELAY_TLS=1`), off by default |

## 2. Keys and names

- **Host CA.** P-256, 5 years, `IsCA`, `MaxPathLen=0`, `PermittedDNSDomains = [<serverId>.host.aiagent.invalid]`. Made once, stored in `<state>/relay-tls/` (section 11).
- **Pin.** `SHA-256(SubjectPublicKeyInfo of the CA)`.
- **serverId** (the relay room): the first 128 bits of the pin as 26 lowercase base32 characters (`[a-z2-7]{26}`, the same shape as a v1 id, so the Worker routes it unchanged). It is derived, never chosen: a link whose `s` does not match the CA it carries is refused by the phone.
- **Host leaf.** P-256 serverAuth leaf for `<serverId>.host.aiagent.invalid`, 7 days, made in memory and remade 24 hours before its end. Never stored.
- **Device identity.** The phone makes a non-exportable P-256 key and a self-signed clientAuth certificate (2 years) around it. The host knows the device by `SHA-256(SPKI)`; its lowercase hex is also the relay `deviceHash` (the same 64-hex shape as v1, so the Worker's allow list, pair window and `deny` work unchanged).
- `.invalid` can never be issued publicly. Trust comes from the pin, never from DNS or the system roots; the phone must not consult them.

## 3. Wire and how the blind Worker carries TLS bytes

```
phone (TLS client)                   Worker + Durable Object                 host (TLS server)
 TLS records -> WS binary payload --> [connId u32 || payload] ------------->  Pipe -> crypto/tls
 TLS records <- WS binary payload <-- payload (connId removed) <-----------   crypto/tls -> Pipe
```

- The Worker framing is the v1 framing: device to server `connId(4, big endian) || payload`, server to device `connId || payload` with the id removed on the way out, control messages as JSON text frames (`register`, `allow`, `pair`, `deny`, `close`), 64 KiB cap per payload. The Worker never reads a payload beyond the 4-byte id.
- WebSocket payload boundaries mean nothing. The host feeds payloads into a byte stream (`relaytls.Pipe`) for `crypto/tls` and cuts what TLS writes into payloads of at most 16 KiB. The phone does the same with its TLS stack (Option A of the proposal: a byte-stream adapter between the WebSocket and the TLS API). TLS records and payloads never line up and need not.
- After the handshake the stream carries **length-prefixed messages** (4 bytes big endian, at most 70 KiB; larger is a protocol error). Inside them:
  - pairing: JSON `{"op":"redeem",...}` and the host's JSON answer (section 6);
  - runtime: relaymux frames, unchanged (`internal/relaymux`), with a null sealer (16 zero bytes in the place of the Noise tag, no protection of its own: TLS protects). The mux's headers, limits, windows and the `Bridge` (route allow list, token binding, GET `/me`, `/snapshot`, `/events`) are the same code as v1.
- The relay sees: serverId (in the URL), deviceHash (in the subprotocol offer), the TLS server name in the ClientHello (that is the same serverId, already known to it), sizes and timing. It sees neither certificates nor application bytes (TLS 1.3 encrypts the certificates).
- Route and marker: `/v2/server/<id>` (server key header, trust on first use, as v1); `/v2/device/<id>` with `Sec-WebSocket-Protocol: aiagent.relay.v2, aiagent.device.<64 hex>`. The Worker answers with `aiagent.relay.v2` only. A v1 marker on a v2 route, or the reverse, is a 404; the legacy `?device=` query is refused on v2 always.
- **Isolation.** The v2 route uses its own Durable Object (`idFromName("v2:" + serverId)`), so a v1 room and a v2 room never share an allow list, a pair window, a server key or a socket, even for the same id string. The Worker code path after routing is the same (budgets, caps, hibernation, entitlement, quota).

## 4. Version negotiation and coexistence

There is no in-band negotiation (so nothing to downgrade). The version is the route.

- A host runs `--relay-noise`, `--relay-tls`, or both. Each has its own relay client, serverId, state files and revoke handling. A world device revoke calls both (`store.OnDevicesRevoked` is chained, not replaced).
- A phone chooses by the pairing link it was given: `v=1&...` is v1, `v=2&...` is v2 (section 6). An existing v1 phone never opens `/v2/`. A v2 phone never falls back to v1 by itself: a refused v2 connection is a refusal.
- v1 is unchanged in code path and in tests. The only shared edits are `Bridge.Store` and `CheckTokenBinding` taking a small interface (`TokenBinder`) so both device lists plug in, and `Client.V2` selecting the route.
- Rollout: deploy the Worker with the v2 route (additive; v1 clients cannot hit it), enable `--relay-tls` on one host, pair a v2 phone, then widen. Rollback is the flag; `wrangler rollback` for the Worker.

## 5. Host start

`aiagent serve --relay-url wss://relay.joinanny.com --relay-tls` (off by default). `StartTLS` validates the options, loads or creates the CA, opens the device list, starts the relay client on `/v2/server/<serverId>` in its own goroutine and returns without waiting for the relay, as `StartNoise` does. Local serving never waits on the relay.

## 6. Pairing

1. The owner asks for a pairing ticket (the existing flow; the world issues `pair_<43 chars>`). The world offers it to the v2 pairing (`OfferPairTicket`), which keeps only its SHA-256 and tells the relay to open the pair window (the existing `pair` control message, at most 540 s).
2. The pairing link, shown as a QR code or text, is the v2 fragment:
   `v=2&s=<serverId>&c=<base64url of the CA certificate, DER>&t=<ticket>&r=<relay origin>`
   Fixed order, no padding, no percent-encoding. The ticket is the only secret in it. The phone checks `s == base32(SHA-256(SPKI of c)[:16])` and that `r` is a canonical `wss://` origin (same rule as v1).
3. The phone makes a fresh device key and certificate, dials `/v2/device/<serverId>` offering `SHA-256(SPKI)` as its deviceHash (the Worker admits it only because the pair window is open), and starts TLS 1.3: server name `<serverId>.host.aiagent.invalid`, trust anchor = only the CA from the link, pin check, client certificate = the new one. Resumption and 0-RTT are off.
4. The host accepts the handshake for an unenrolled key only while a ticket is open (`admit`). Proof of possession of the device key is CertificateVerify. The session is a **pairing session**: it may do nothing but redeem a ticket.
5. The phone sends, as the first message, `{"op":"redeem","ticket":"pair_...","name":"...","platform":"...","model":"..."}`. It then derives the SAS: `ExportKeyingMaterial("EXPORTER-aiagent-pair-sas-v1", SHA-256(ticket), 32)`, six digits by rejection sampling, and shows it.
6. The host takes the ticket in one atomic step (first its own book, then the world's `TakePairTicket`: the same take as the HTTP redeem, so a ticket pairs once, over HTTP or over the relay, never both), derives the same SAS from its side of the connection, and waits for the owner (3 minutes).
7. The owner types the six digits shown on the phone into aiagent (`POST /connect/pair/confirm`, existing route). One attempt: a wrong code ends this pairing for good.
8. Only now: the world mints the device token (`mint`), the host enrolls `SHA-256(SPKI)` with `{deviceId, name, SHA-256(token)}` in `relay-tls-devices.json`, tells the relay (`allow`), closes the pair window, and answers `{"ok":true,"token":"...","deviceId":"..."}` inside the session. The session ends.
9. One pairing in flight at a time; the slot is taken before the ticket, so a second phone cannot burn a ticket it cannot finish. Unfinished handshakes are capped at 8.

## 7. Device enrollment and runtime connect

- Enrollment is step 8 above. The device list holds the SPKI hash, the world device id, a name and the hash of the device token; never a token or a key. 0600, atomic replace (temp file, fsync, rename), at most 64 devices.
- Runtime connect: the phone dials `/v2/device/<serverId>` (the Worker admits only an allow-listed hash), TLS 1.3 with the same key. The host's handshake check (`VerifyPeerCertificate`) admits the key only if it is enrolled and not revoked; otherwise the handshake fails. After the handshake the host registers the live session under the device hash, re-checks that the device is still active (a revoke between the two cannot slip through), and serves the mux through the `Bridge` with `deviceHash = SPKI hash`.
- Every request still carries the device token (`X-Aiagent-Token`); the bridge refuses a token that is not bound to the session's device (another device's token, the root token, none). The TLS identity and the token protect each other: a stolen token without the key, and the reverse, are both useless.
- The relay client's handshake deadline (10 s) and idle timeout (5 min) apply to v2 connections as they do to v1 ones.

## 8. The PSK delta (accepted by the owner)

`crypto/tls` has no API for a TLS 1.3 external PSK, so the pairing ticket cannot be mixed into the key schedule as Noise IKpsk2 does. The owner has accepted this known delta for v2 (decision recorded 2026-12-20, together with the approval of v2). Writing our own PSK key schedule or using a non-standard TLS stack stays out of scope.

What binds pairing instead:

- the QR-pinned host CA (the phone trusts exactly one CA and the fixed name; a relay with any other certificate, including a publicly trusted one, is refused);
- device proof of possession (CertificateVerify with the new key);
- the ticket sent inside the verified session, single use, short lived;
- the exporter-bound SAS that the owner compares and types into the host.

The property that differs from IKpsk2: an attacker who holds the host CA's private key AND sits in the relay during the pairing window could complete the handshake as the host. IKpsk2 would additionally need the ticket. The SAS still exposes this (the attacker's session has a different exporter, so the six digits on the phone do not match what the real host expects), so the protection moves from the key schedule to the owner's check, and to the secrecy of the CA key (section 11). The one-attempt rule and the window limit what a guess can do.

## 9. Revocation

- World revoke of a device token (`store.OnDevicesRevoked`) calls `TLSRuntime.DevicesRevoked(ids)`: for every v2 device of that world device id the host marks it revoked and relay-pending, ends its live sessions (`Server.CloseDevice`) and pushes the allow list and a `deny` to the relay now. The relay closes the device's sockets (1008) and answers `denied`; only then is the pending mark cleared (it survives a restart and is retried).
- A revoked key cannot complete a runtime handshake (the host refuses it) even if the relay's allow list is stale, and its token binding is gone.
- A revoked key may pair again only through a new ticket and a new owner confirmation, and starts clean.

## 10. Gate list S1 to S15

Each gate is a check that must hold before v2 may carry real data. Tests are in `internal/relaytls` unless stated.

| Gate | What must hold | Test |
|---|---|---|
| S1 | The relay sees only ciphertext: a 12 KB payload through a re-chunking relay arrives intact and the transcript has no plaintext marker | `TestS1RelaySeesOnlyCiphertext` |
| S2 | A relay MITM is refused by the phone: other CA with the victim's name, relay CA trusted but real pin kept, real CA signing another serverId | `TestS2RelayMITMRefused` |
| S3 | The host refuses unknown keys, a missing client certificate and an expired one; an enrolled key passes | `TestS3DeviceNotEnrolledRefused` |
| S4 | Revocation ends live sessions at once, the key cannot reconnect, the relay removal stays pending until confirmed; through the real Worker as well | `TestS4RevokedDeviceLosesLiveSessionAndCannotReconnect`, `TestTLSHandlerServesBridgeWithTokenBinding`, `TestTLSOverRealWorker` (relayclient) |
| S5 | The SAS binds the connection and the ticket: same session gives one code, another ticket or another connection a different one; phone and host agree | `TestS5SASBindsConnectionAndTicket`, `TestPairingEndToEnd` |
| S6 | TLS 1.3 only, no TLS 1.2, no session tickets, no resumption, no 0-RTT | `TestS6NoDowngradeNoResumption` |
| S7 | A ticket redeems once: unknown, already taken (HTTP path), expired, withdrawn and malformed tickets are refused and nothing is enrolled | `TestS7TicketRules` |
| S8 | The owner's confirmation is one attempt; a wrong code, no answer, a second phone while one is pairing: nothing enrolled, nothing minted, no ticket burned by the refused phone | `TestS8OwnerConfirmationIsOneAttempt` |
| S9 | The token is bound to the device key: own token passes; another device's, the root token, none, an unknown or revoked device are refused with one error; through the bridge too | `TestS9TokenBinding`, `TestTLSHandlerServesBridgeWithTokenBinding` |
| S10 | The host CA can only vouch for its own name (name constraint, no sub-CA); serverId is 26 base32 characters derived from the pin | `TestS10CAIsNameConstrained`, `TestServerIDFromPin` |
| S11 | The Worker is blind: a v2 route forwards bytes unchanged both ways (a TLS-looking record included), selects only the v2 marker, keeps v1 and v2 rooms apart, needs the server key | `relay/test/v2.test.ts` |
| S12 | Resource limits: at most 8 unfinished handshakes, a silent peer is dropped at the handshake timeout, an inbox flood is refused, payloads are cut at 16 KiB, a framed message over the cap is refused; Worker 64 KiB frame cap on v2 | `TestS12ResourceLimits`, `relay/test/v2.test.ts` |
| S13 | Key storage: CA key and device list are 0600 and refused when loose, a key that does not match its certificate or an expired CA is refused, the leaf is remade before it ends | `TestS13KeyStorage` |
| S14 | v2 is off unless asked; off opens no connection, writes no CA, installs no hook; v1 behaves as before (its whole suite) and the shared interface accepts the Noise store and refuses nil and typed nil | `TestRelayTLSIsOffUnlessAskedFor`, `TestTLSFlagOffOpensNoConnectionAndWritesNoCA` (cmd/aiagent), `TestBridgeStoreAcceptsNoiseStoreAndNil` (relayclient), full `go test -race ./...` |
| S15 | The SAS is six uniform digits (rejection sampling known answers) and the exporter label is fixed; a phone that cannot export (Android below API 31) must not pair over v2 (phone-side check, phase 2) | `TestS15SASDigits`; phase 2 on-device |

Not covered by a gate yet and tracked in section 13: real iPhone and Android Keychain/Keystore keys (non-exportable), the WebSocket byte-stream adapter on a phone, a load test of v2 on the production Worker.

## 11. Key storage

- **Host CA key:** `<state>/relay-tls/ca.key` (PKCS#8 PEM) and `ca.crt`, directory 0700, files 0600, written by atomic replace. A key readable by others, a key that does not match its certificate, a non-ECDSA key or an expired CA stops the start; nothing is repaired silently. Certificate first, key last, so a crash leaves a start that makes a fresh CA, never half of one. Losing the CA means a new serverId and re-pairing every phone. The CA key is the root of host identity: it belongs in the host backup rules next to `relay-server.key`.
- **Host leaf key:** memory only.
- **Device list:** `<state>/relay-tls-devices.json`, 0600, atomic replace, no secrets.
- **Relay server key** (the Worker's trust-on-first-use key for the room): `<state>/relay-tls-server.key`, its own file so v1 and v2 rooms are independent.
- **Phone:** the device key is created inside Keychain/Secure Enclave or Android Keystore and is non-exportable; the certificate is built around it; only the token (as today) and the pinned CA live in the app's secure storage. Phase 2.
- **Clock:** leaf and device certificates are checked against the clock. A phone with a badly wrong clock fails the handshake; this is by design and shown to the owner as a connection failure.

## 12. Platform requirements

- **Android: API 31 (Android 12) minimum for v2 pairing.** The TLS exporter is public only from API 31 (`SSLSockets.exportKeyingMaterial`, per the PoC). The app's `minSdk` is lower. A device on API 30 or below must stay on v1; the phone checks the API level before it offers v2 pairing.
- **Apple:** `Network.framework` with `NWProtocolTLS` (TLS 1.3 only, tickets off), `SecIdentity` for the device key, anchor-only trust of the pinned CA, exporter through `sec_protocol_metadata_create_secret_with_context`. Minimum OS to be confirmed on a device in phase 2 (the PoC ran on macOS 27 with the same API).
- **Host:** Go standard library only (`crypto/tls`, `crypto/x509`). No new dependency.

## 13. Decisions

Decided by the owner on 2026-12-20 (defaults confirmed, recorded here):

1. **Link size: decided.** The v2 link keeps the whole CA certificate (about 520 characters). A pin-only link is not built.
2. **How a v2 link reaches a phone while v1 is also on.** Still open. With both flags on the world hands out the v1 link; the v2 link appears when `--relay-tls` is on alone. A per-pairing switch (or a second QR) is not built.
3. **Browser client: decided.** The web page stays on v1 (it cannot run TLS over a WebSocket without a JavaScript TLS stack, which v2 exists to avoid). So v1 cannot be removed while the page needs the relay.
4. **v1 end of life: decided, no date.** There is no sunset date for v1. It stays until the owner sets one.
5. **Host CA key in a file: decided, accepted.** The 0600 file in `<state>/relay-tls/` is accepted. Keychain/DPAPI storage on the host is not built.
6. **Entitlement for the v2 id: done.** The Worker already binds a token to the room's id, and the v2 room is `v2:<id>` with the id derived from the host CA, so a token for the v2 id is accepted and a token for any other id (the host's v1 id included) is refused with `entitlement wrong server` (`relay/test/v2_entitlement.test.ts`: bind, refuse, no token, v1 room isolated). On the host, v2 presents the token from its own file `<state>/relay-tls-entitlement.token` (`EntitlementFileNameV2`), never the v1 file `relay-entitlement.token`, because a host that runs both has two ids and a token names one (`TestTLSPresentsItsOwnEntitlementFile`). Still to do outside this repo: the push Worker that signs tokens must issue one for the v2 id and write that file (the issuer is not built, as for v1).
7. **The v1 bind proof** (`bindproof_http.go`) is not ported: the TLS handshake proves the host to a v2 phone, and a v2-only host leaves that route answering 503. Nothing else needs it (not contradicted).
8. **Export compliance.** v2 uses the OS TLS stack; whether `ITSAppUsesNonExemptEncryption` can change is an owner and legal question. Not changed here.
9. **Production deploy** of the Worker's v2 route and a cost measurement on `relay.joinanny.com`: not done; not mine to do.
10. **Independent review.** The PSK delta is accepted by the owner; a qualified reviewer's opinion is still absent (as for v1).

## 14. What phase 2 (Swift and Kotlin plugins) must build

- A pairing-link parser for `v=2` (exact field order, canonical origin check, serverId derived from the CA certificate).
- A WebSocket to byte-stream adapter on each platform: binary payloads in and out, no assumption that boundaries match TLS records, payloads out at most 16 KiB.
- Apple: `NWConnection` over a custom framer (or a stream bridge) with `NWProtocolTLS`; TLS 1.3 only, session tickets and resumption off, anchor-only trust of the pinned CA, server name `<serverId>.host.aiagent.invalid`, pin check of the CA SPKI, Secure Enclave or Keychain P-256 key and a self-signed clientAuth certificate around it, exporter with label `EXPORTER-aiagent-pair-sas-v1` and context `SHA-256(ticket)`.
- Android: `SSLContext("TLSv1.3")` with a `KeyManager` over an Android Keystore key, PKIX trust of only the pinned CA, endpoint identification set before the client certificate is sent, `SSLSockets.exportKeyingMaterial`; API 31 minimum; stay on v1 below it.
- The SAS: six digits from the 32 exporter bytes by rejection sampling (`limit = 4_294_000_000`, take the first 4-byte big-endian word below it, modulo one million, zero padded). Known answers are in `TestS15SASDigits`.
- The message layer after the handshake: 4-byte length prefix then the message; pairing JSON (`redeem` and the `{"ok",...}` answer); runtime = the existing mux client with a null sealer (16 zero bytes in the tag position).
- Reconnect, token handling and revoke behaviour as v1 (a refusal is final, no silent fallback to v1).
- The gate S15 phone side, and tests with a real device key that is non-exportable.
