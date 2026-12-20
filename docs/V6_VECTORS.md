# V6 relay test vectors (version 2)

File: `internal/relaycrypto/testdata/vectors.json`. Slice V1 of `V6_RELAY_PHASE1_BACKLOG.md`.
AI-assisted work, not an independent cryptographic audit. **Every key, nonce and ephemeral in the
file is a fixed public TEST ONLY value** (the file says so in `testOnly`); never use one for a real
device or server. The deterministic values exist only inside the generator.

The web (Node, slice V2) and Dart (slice V3) harnesses replay this file. A port is "interop
passing" only when it reproduces every positive byte and rejects every negative vector with the
same class. Passing the vectors is evidence of interoperability, not of security.

## Regenerate and check

```
go test ./internal/relaycrypto -run TestGenerateVectors -update   # rewrites the file, byte for byte reproducible
go test ./internal/relaycrypto -run TestVectors                    # CI check: regenerates and compares, no -update
go test ./internal/relaycrypto -run 'TestVectorsV2|TestVectorsIndependent'   # replays the stored file only
```

`TestGenerateVectors` does nothing without `-update`, so `go test ./...` never touches the file.
Version 1 fields (`pairing`, `reconnect`, keys, labels) are unchanged; version 2 adds `version`,
`testOnly` and the section `v2`.

## Wire facts the vectors pin down

- Outer header, every WebSocket binary payload: `ver(1) type(1)`; `ver = 01`, `type = 10` for DATA
  (`v2.header`). Handshake types 01..04 are listed there for reference.
- DATA wire = `01 10 || AEAD(ciphertext)`. The two header bytes are the **associated data**:
  ChaCha20-Poly1305, key from the Noise transport CipherState, nonce = 64-bit counter per direction,
  `ad = 0110`, plaintext = one mux frame. Version 1 frames used empty AD; a version 2 receiver must
  not fall back to it (`empty_ad_v1_frame`).
- Mux frame = `kind(1) streamId(4, big endian) flags(1) body` (docs/V6_RELAY_PHASE1.md 4.3).
  Kinds: 1 HEADERS (also called OPEN when it is the first frame of a client stream), 2 DATA,
  3 WINDOW_UPDATE, 4 CANCEL, 5 ERROR, 6 PING, 7 PONG. Flag bit 0 = END_STREAM (also called END).
  Body at most `limits.maxMuxBody` = 65000 bytes. Ciphertext at most `limits.maxCiphertext` = 65535.

## Vector classes

| Class (JSON path) | What it holds | How another language checks it |
|---|---|---|
| `header` | ver, DATA type, the AD bytes, handshake type codes | constants only |
| `limits` | mux header length, max body, max ciphertext, tag length | use as constants in the decoder |
| `muxFrames` (positive) | `name`, `frame` (hex), parsed `kind`, `streamId`, `flags`, `body` | parse `frame`; fields must equal; re-encoding the fields must give `frame` |
| `muxNegative` | `frame` (hex) or `frameRepeat` (`prefix` hex followed by `byte` repeated up to `totalLength`), and `error` class | decoder must refuse it with the same class |
| `dataCases` | a fresh session pair from the file's `reconnect` handshake, then `steps` of `wire` (or `wireRepeat`), `expect` ok/reject, plaintext or `rejectClass` | build the sessions from the handshake keys, ephemerals and messages; feed steps in order to the receiver for `direction`; after any reject the session is closed, so later steps give `session_closed` |
| `handshakeNegative` | a handshake message with a flipped last bit, or a genuine message 2 read by a device holding a different psk (`receiverPsk`) | the named `receiver` (`server` or `device`) must fail the handshake |
| `handshakeSets` | further complete sets (3): server and device keys, psk and four ephemerals, with `pairing` (IKpsk2, SAS, confirmation frame, transport) and `reconnect` (IK, transport) like the top-level ones | same replay as `pairing` and `reconnect` with that set's keys; also with the device's static key held as a non-extractable WebCrypto key where the platform has one |
| `handshakeFaults` | 64 messages a receiver must refuse, each with `fault` and the `reason` it must refuse for: `bitflip` (one bit flipped at byte 0, 31, 32, 63, 64, 95 of message 1 and 0, 31, 32, 47 of message 2), `low_order` (message 1 or 2 with the ephemeral key replaced by zero, one, an order-8 point or p-1), `low_order_static` (a well-formed message 1 whose encrypted static key is low order), `wrong_prologue`, `truncated` (message 1 below 96 bytes, message 2 below 48), `extended` (one extra byte), `payload` (a valid message carrying one byte); each in IK and IKpsk2 | the named `receiver` must fail the handshake with class `handshake` AND the reason `reason` |
| `transcripts` | `get_snapshot` (request, response, credits) and `sse_three_events_then_cancel` (GET `/events`, three events, ping/pong, CANCEL): per step `direction`, mux fields, `plaintext` (the mux frame) and `wire` | one session pair; open each `wire` in its direction and compare `plaintext`, then parse the mux frame and compare fields; sealing the plaintext yourself must give the same wire bytes |

### Handshake refusal reasons (`handshakeFaults`)

| Reason | Meaning |
|---|---|
| `auth` | an AEAD tag did not verify: a flipped bit, a wrong prologue, a wrong key schedule, extra bytes that are not a valid payload |
| `dh` | a Diffie-Hellman input was low order (an all-zero or weak shared secret) |
| `length` | the message is shorter than the handshake allows (96 bytes for message 1, 48 for message 2) |
| `payload` | the message verified but carries data; the relay's handshakes carry none (no 0-RTT data) |

Go's own error for a truncated message is an AEAD failure, so `length` is checked by size there; a JavaScript or Dart port
should report `length` for anything shorter than the minimum. The Go replay (`TestVectorsV2HandshakeFaults`) refuses every
fault through the real `Server` and `Device` and compares `auth`, `dh` and `payload` with what a raw Noise receiver says.

### Error classes

Mux decoder, checked in this order (a frame is refused by the first rule it breaks):

| Order | Class | Rule |
|---|---|---|
| 1 | `truncated` | fewer than 6 bytes |
| 2 | `oversize` | body longer than 65000 |
| 3 | `unknown_kind` | kind not in 1..7 |
| 4 | `bad_flags` | any bit but bit 0, or END_STREAM on a kind other than HEADERS or DATA |
| 5 | `bad_stream_id` | HEADERS, DATA, CANCEL: 0 or even; WINDOW_UPDATE, ERROR: even nonzero; PING, PONG: not 0 |
| 6 | `bad_length`, `bad_value`, `empty_data` | HEADERS body empty; WINDOW_UPDATE and ERROR body not 4 bytes; CANCEL body not empty; PING and PONG body not 8; WINDOW_UPDATE credit 0 or above 2^31-1 (`bad_value`); ERROR code outside 1..7 (`bad_value`); DATA empty without END_STREAM (`empty_data`) |

DATA wire receiver, in this order: `truncated` (under 2 bytes, or ciphertext under 16), `header`
(`ver != 01` or `type != 10`; checked before decrypting, so a frame whose AEAD would verify under
another type is still refused), `oversize` (ciphertext above 65535, before decrypting), `auth` (AEAD
failure: tampered tag, wrong AD, replayed, reordered or reflected frame), `session_closed`.
A real implementation maps these to its own errors; the class names are only the shared labels.

## How the vectors were checked here

`vectors_v2_test.go` holds a separate spec-level mux parser and a reference receiver, and replays
the stored file without any generator state. Mutation check: dropping the AD from `OpenAD` turns
`TestVectorsV2DataCases` and `TestVectorsV2Transcripts` red.

## Not covered (known gaps)

- A wrong prologue is now a fault vector (`wrong_prologue`, message 1 only: a reply to a message 1 read under another prologue cannot exist).
- Whole-session limits (24 h, 2^20 frames, 512 MiB) and flow-control sequences: those are behaviour of
  `internal/relaymux` (slice A2), tested there, not byte-level vectors.
- Nonce exhaustion (2^48 in the JavaScript client) is a unit test with a lowered limit, not a vector.
- The file proves Go reproduces itself; independent conformance needs the Node and Dart replays (V2, V3).

## Added for the browser client (slice W2, ADR 0004 condition 2)

`handshakeSets` and `handshakeFaults` are additions to `v2`; the first 68 results (identity, constants, the one
pairing and reconnect, mux layouts, data cases, the five original handshake negatives, transcripts) are unchanged
and the file stays at `version: 2`. The JavaScript harness (`web/relay/vectors.test.mjs`) replays 149 results: the 68,
3 sets x 3, the main set and each set through a non-extractable WebCrypto key (2 x 4), and 64 faults. The JS to Go
cross-check (`internal/relaycrypto/xcheck_node_test.go`, 359 negative rows, in `go test`) is separate from the file.
Mutation check (`web/relay/xcheck/mutate.sh`): dropping the M2 length check, the payload check of message 1 or of
message 2, or the psk mix now fails the harness; before this round the first three survived.
