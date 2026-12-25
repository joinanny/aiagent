# V6 relay: OS-native TLS 1.3 PoC (P0, Go host half)

- Date: 2026-12-20. Branch `poc/relay-native-tls`, off `main` `c5883e6`.
- Proposal: "AI Agent World — OS-Native TLS 1.3 + Blind Relay" v0.3.1.
- Status: PoC only. Not wired into the relay client, HTTP API, Worker or any default path. Not reviewed. No real data.
- Code (not kept in this repository; the shipped version is `internal/relaytls`): `internal/relaytlspoc/` (standard library only: `crypto/tls`, `crypto/x509`, `crypto/ecdsa`).

## What was built

| Piece | How |
|---|---|
| Host trust | Per-host P-256 CA, name-constrained to `<serverId>.host.aiagent.invalid`; short-lived serverAuth leaf. Phone trusts only that CA and checks its SPKI against the QR pin (`ClientConfig`). System roots are never used. |
| Device identity | P-256 self-signed clientAuth cert (stand-in for Keychain/Keystore key). Host trusts it by SPKI pin (`ModeRuntime`); `ModePairing` accepts any well-formed one for ticket redemption only. |
| Channel | TLS 1.3 only, mTLS required, session tickets off (no resumption, no 0-RTT). |
| SAS | `ExportKeyingMaterial("EXPORTER-aiagent-pair-sas-v1", SHA-256(ticket), 32)`, six digits by rejection sampling. |
| Relay | Test relay re-chunks bytes randomly in both directions (WSS boundaries never match TLS records) and records everything it forwards. |

## Results (`go test -race -count=3 ./internal/relaytlspoc/`: PASS)

| Gate | Test | Result |
|---|---|---|
| S1 E2EE | `TestS1RelaySeesOnlyCiphertext`: 12 KB payload through the re-chunking relay | PASS: payload intact, relay transcript has no plaintext marker |
| S2 MITM | `TestS2RelayMITMRefused`: relay leaf from another CA with the same serverId; phone trusting the relay CA but holding the real QR pin; leaf for another serverId | PASS: all refused by the phone |
| S3 device | `TestS3DeviceAuth`: unknown device, no client cert, expired device cert | PASS: all refused by the host |
| S4/S5 SAS | `TestSASBindsConnectionAndTicket` | PASS: phone and host derive the same code; another ticket or another connection gives a different code |
| S6 downgrade | `TestS6NoDowngradeNoResumption`: TLS 1.2 client; client offering resumption | PASS: TLS 1.2 refused, no resumption |

## Critical finding: Go has no TLS 1.3 external PSK

`crypto/tls` (Go 1.27.4) exposes only resumption PSKs. There is no API to feed an external PSK (the pairing ticket) into the TLS 1.3 key schedule. So the host cannot reproduce what Noise IKpsk2 does today: mix the ticket into the handshake keys.

What the PoC gives instead: QR-pinned host CA + device proof of possession (CertificateVerify) + ticket sent inside the verified TLS session + exporter-bound SAS confirmed by the owner.

Property that differs from IKpsk2 (§5 of the proposal): an attacker who has stolen the host's TLS signing key AND can sit in the relay during the pairing window can complete the handshake as the host; IKpsk2 would additionally need the ticket. The SAS still catches this only if the owner compares the code on the host screen (the attacker's session has a different exporter), so the protection moves from the key schedule to the owner's check.

Per the proposal: a qualified security reviewer must decide whether this alternative is acceptable. If PSK contribution is a hard requirement, the answer is **NO-GO** for replacing IKpsk2. Writing our own PSK key schedule or using a non-standard TLS library is out of scope.

## Native client interop (run 2026-12-20)

Host: `internal/relaytlspoc/pocserver` (Go, loopback only, pairing mode). Device key: throwaway P-256 self-signed clientAuth cert in a PKCS12 file, standing in for Keychain/Keystore.

| Client | Where | Result |
|---|---|---|
| Apple `Network.framework` + `Security.framework` (`internal/relaytlspoc/apple/TLSHarness.swift`): `NWProtocolTLS` TLS 1.3 only, tickets and resumption off, in-memory `SecIdentity`, anchor-only trust of the pinned CA, exporter via `sec_protocol_metadata_create_secret_with_context` | macOS (Darwin 27), same API as iOS | **PASS**: TLS 1.3 `TLS_AES_128_GCM_SHA256`, mTLS accepted, phone SAS = host SAS. Wrong pin: refused before connecting. Wrong host name: refused by `SecTrust` (-67602). |
| Android platform TLS (`internal/relaytlspoc/android/Harness.java`, run with `app_process`): `SSLContext("TLSv1.3")`, PKIX trust of only the pinned CA, `KeyManagerFactory` from PKCS12, exporter via `android.net.ssl.SSLSockets.exportKeyingMaterial` | MuMu Player, Android 15 (API 35), x86_64, via `adb reverse` to Go on a second machine | **PASS**: provider `AndroidOpenSSL` (Conscrypt), TLS 1.3, mTLS accepted, phone SAS = host SAS. |

Findings from the interop run:

1. The exporter is public on both platforms, but on Android only from **API 31 (Android 12)** (`SSLSockets`/`SSLEngines.exportKeyingMaterial`, per `api-versions.xml`). The app's `minSdk` is `flutter.minSdkVersion`, which is lower. v2 pairing on Android 7–11 would have no channel-bound SAS: either require API 31+ for v2 or keep those devices on v1.
2. The Android harness checks the host name after the handshake; production must set endpoint identification (or an equivalent check) before the client certificate is sent.
3. Not yet run: a real iPhone, Keychain/Secure Enclave and Android Keystore keys (non-exportable), the WSS byte-stream adapter (Option A) on a phone, `SSLEngine` instead of `SSLSocket`.

## Go/no-go for the PoC so far

- Go host half: feasible with the standard library.
- Native clients: TLS 1.3 + mTLS + exporter SAS interoperate with Go on Apple and Android (API 31+).
- Whole migration: **blocked on the PSK decision** above, then on real-device key storage and the Option A adapter.
- Export compliance: unchanged. Build 73 still ships Noise; `ITSAppUsesNonExemptEncryption` stays `true`.
