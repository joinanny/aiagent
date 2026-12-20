# Relay E2EE: Noise Explorer evidence for IK and IKpsk2

Status: **pattern-level, symbolic evidence only. This is NOT a code audit and NOT
a security review.** It says what the published Noise Explorer / ProVerif
analysis proves about the two Noise handshake patterns the prototype in
`internal/relaycrypto` uses (see `docs/RELAY_E2EE_PROTOTYPE.md`). It says
nothing about whether our Go code, flynn/noise, or our additions are correct.

Date: 2026-12-03. Chosen by the owner as the free alternative to a paid audit.

## What was verified, and what was not

Verified (by Noise Explorer, and re-run locally, see below):

- The two handshake **patterns**, as Noise Explorer models them:
  - pairing: `IKpsk2` (`<- s ... -> e, es, s, ss  <- e, ee, se, psk  ->  <-`)
  - reconnect: `IK` (`<- s ... -> e, es, s, ss  <- e, ee, se  ->  <-`)
- In the **symbolic** (Dolev-Yao) model in ProVerif: perfect cryptography, the
  attacker controls the network.
- Against an **active attacker**, who may also compromise long-term static keys
  (and, for IKpsk2, the PSK) before or after the session (`LeakS`, `LeakPsk`
  events in phase 0 / phase 1).
- Per message: four authentication grades and five confidentiality grades of the
  message **payload** (`msg_a` ... `msg_d`). Messages A and B are the handshake
  messages; C and D are the first transport messages in each direction.

Not verified by this work:

- **Our Go code** (`internal/relaycrypto`) and its state machine (pairing window,
  one-time P, pending list, allowlist, `Revoke`, fail-closed sessions).
- **flynn/noise v1.1.0**, or that it implements the spec Noise Explorer models.
  Noise Explorer models the specification (revision 34), not any library.
- **Our additions on top of the patterns**: the key-confirmation frame after
  IKpsk2, the 6-digit SAS derived from the handshake hash and its one-attempt
  confirmation, the "no payload in handshake messages" rule, the prologue
  contents (`"aiagent-relay-v1" || 0x00 || serverId`; the model mixes an
  abstract prologue), `serverId` derivation and the relay challenge.
- **Ephemeral-key compromise.** The model has `LeakS` and `LeakPsk` events
  only; there is no event that leaks an ephemeral private key. Every result
  below assumes ephemeral private keys stay secret and are fresh.
- **Replay.** All authentication queries are non-injective
  (`event(...) ==> event(...)`; the generated models contain no `inj-event`),
  so they prove "someone sent this message", not "it was accepted once".
- **Identity hiding.** Noise Explorer has no identity-hiding queries. The only
  statement below comes from the Noise specification, not from a proof.
- **Side channels**, timing, randomness quality, key storage, memory zeroing,
  denial of service, metadata (sizes, timing, `deviceHash` at the relay).
- Computational (as opposed to symbolic) security.

## Results

Levels are the pairs Noise Explorer prints for each message, read as
(authentication, confidentiality). Authentication runs 0-4 and confidentiality
0-5; higher is stronger. Grades 1-4 / 1-5 are the individual ProVerif queries on
each message's detail page.

### IK (reconnect)

Source: <https://noiseexplorer.com/patterns/IK/> and
`/patterns/IK/A.html` ... `/patterns/IK/D.html`.

| Msg | Dir | Tokens | Level (auth, conf) | Auth grades 1-4 | Conf grades 1-5 | Noise Explorer's wording (quoted) |
|---|---|---|---|---|---|---|
| A | device -> server | `e, es, s, ss` | **1, 2** | pass, fail, pass, fail | pass, pass, fail, fail, fail | "benefits from receiver authentication but is vulnerable to Key Compromise Impersonation"; "message secrecy and some forward secrecy" |
| B | server -> device | `e, ee, se` | **4, 4** | pass x4 | pass x4, fail | "sender and receiver authentication ... resistant to Key Compromise Impersonation"; "weak forward secrecy under an active attacker" |
| C | device -> server | (transport) | **4, 5** | pass x4 | pass x5 | "strong forward secrecy" |
| D | server -> device | (transport) | **4, 5** | pass x4 | pass x5 | "strong forward secrecy" |

### IKpsk2 (pairing)

Source: <https://noiseexplorer.com/patterns/IKpsk2/> and
`/patterns/IKpsk2/A.html` ... `/patterns/IKpsk2/D.html`.

| Msg | Dir | Tokens | Level (auth, conf) | Auth grades 1-4 | Conf grades 1-5 | Noise Explorer's wording (quoted) |
|---|---|---|---|---|---|---|
| A | device -> server | `e, es, s, ss` | **0, 0** published; local re-run with current queries: 1, 2 (see below) | fail x4 (local: pass, fail, pass, fail) | fail x5 (local: pass, pass, fail, fail, fail) | "does not benefit from sender authentication and does not provide message integrity"; "do not benefit from message secrecy" |
| B | server -> device | `e, ee, se, psk` | **4, 3** | pass x4 | pass x3, fail, fail | "sender and receiver authentication ... resistant to Key Compromise Impersonation"; "weak forward secrecy under a passive attacker" |
| C | device -> server | (transport) | **4, 5** | pass x4 | pass x5 | "strong forward secrecy" |
| D | server -> device | (transport) | **4, 5** | pass x4 | pass x5 | "strong forward secrecy" |

**How to read IKpsk2 message A = 0, 0.** This is not a weakness that IK
message A lacks; the tokens are identical. In the PSK models every query's
"allowed compromise" clause requires the static key **and** the PSK to leak
(simplified from the detail page, `event(...)` wrappers dropped; auth grade 1:
`RecvMsg(bob,alice,a,m) ==> SendMsg(alice,c,a,m) || (LeakS(phase0,alice) && LeakPsk(phase0,alice,bob)) || (LeakS(phase0,bob) && LeakPsk(phase0,alice,bob))`;
conf grade 1: `attacker_p1(msg_a(alice,bob,sid_a)) ==> (LeakS(phase0,bob) && LeakPsk(phase0,alice,bob)) || ...`).
Message A does not use the PSK (psk2 mixes it in message B), so leaking the
server's static key alone already breaks it, and the queries that IK message A
passes "cannot be proved" here because they now demand a PSK leak as well (the
KCI grades 2 and 4 fail for the same reason as in IK). Message A of IKpsk2 has
the same protection as message A of IK (1, 2), **with no benefit from P**; the
local re-run with the current generator, whose message-A queries no longer
mention the PSK, gives exactly that (see "Local reproduction"). Practically: message A carries no payload in our design, and the
server learns whether the device knew P only from the key-confirmation frame
(transport message C), which is (4, 5).

## Local reproduction

Run on 2026-12-03, macOS 27.2.1 arm64, in a scratch directory outside any repo.

| Step | Command (abridged) | Result |
|---|---|---|
| ProVerif via Homebrew | `brew install proverif` | no such formula ("Did you mean prover9?") |
| opam | `brew install opam` | exit 0, 12 s (opam 2.6.1) |
| OCaml | `OPAMROOT=<scratch>/opamroot opam init -y --bare --disable-sandboxing --no-setup`; `opam switch create pv ocaml-base-compiler.4.14.2 -y` | exit 0 / exit 0, 1 min 19 s; no sudo |
| ProVerif 2.05 | opam's `proverif` package depends on `lablgtk` (GTK), so instead: the same source tarball opam uses, `https://proverif.inria.fr/proverif2.05.tar.gz`, sha256 `4871f53c32ab4a04669a060c4886ba5d9080496963fb980a9a62d2c429ceabc4` (matches opam's checksum), built with `./build -nointeract` (no GTK simulator) | exit 0, 8 s |
| Noise Explorer | `git clone https://github.com/symbolicsoft/noiseexplorer`, commit `76dec0fa6399b019451bf42c3d091a7958b78e17` (`v1.0.7-1-g76dec0fa`, 2026-04-07); `npm install --ignore-scripts`; `pegjs -o parser/noiseParser.js parser/noiseParser.pegjs` | exit 0 |
| Models | in `src/`: `node noiseExplorer.js --generate=pv --attacker=active --pattern=../patterns/IK.noise` (and `IKpsk2.noise`) | exit 0; output byte-identical to the committed `models/IK.noise.active.pv` (sha256 `5ed3beaa...5e3042`) and `models/IKpsk2.noise.active.pv` (`ece1a4f3...3668c3`) |
| Verify IK | `proverif IK.noise.active.pv` | exit 0, **90 s**, 37 `RESULT` lines |
| Verify IKpsk2 | `proverif IKpsk2.noise.active.pv` | exit 0, **173 s**, 37 `RESULT` lines |

Comparison with the published results (the repo's committed
`results/*.noise.active.txt`, which the site's detail pages show), query by query
in output order:

- **IK: all 37 verdicts match.** The query text differs only in notation: the
  current models write a phase wildcard (`LeakS(px,bob)`) where the published
  results enumerate `LeakS(phase0,bob) || LeakS(phase1,bob)`; with two phases
  these are the same condition. The published IK levels (1,2 / 4,4 / 4,5 / 4,5)
  are reproduced.
- **IKpsk2: 34 of 37 match; the 3 that differ are all message A, and the
  difference is in the queries, not the protocol.** The current generator no
  longer adds the PSK to message A's queries and asks the same questions as for
  IK. Locally: auth grade 1
  `RecvMsg(bob,alice,a,m) ==> SendMsg(alice,c,a,m) || LeakS(phase0,alice) || LeakS(phase0,bob)`
  **is true**, grade 2 (KCI) cannot be proved, grade 3 **is true**, grade 4
  cannot be proved; conf grades 1/2 `attacker_p1(msg_a(alice,bob,sid_a)) ==> LeakS(px,bob)`
  **is true**, grades 3/4 and 5 cannot be proved. That is the grade pattern of
  IK message A, i.e. **(1, 2)** if read the way the site turns grades into a
  level (our derivation; the site still shows 0, 0 because it was rendered from
  the older queries). Messages B, C, D match the published 4,3 / 4,5 / 4,5.
- In both runs the reachability check `not event(RecvEnd(true))` "cannot be
  proved", i.e. an honest run completes and the model is not vacuous.

The ProVerif version behind the published results is not recorded in the repo;
ours is 2.05. Scratch files (models, raw ProVerif output, comparison scripts)
were not committed.

## What this means for the reviewer questions

Threat model 43 §7.1 and `RELAY_E2EE_PROTOTYPE.md` "Questions for the external
reviewer" 1, 4 and 6.

- **KCI.** Confirmed at pattern level and matches what the prototype doc already
  states. IK message A is vulnerable to KCI (auth grade 2 and 4 fail: if the
  **server's** static key leaks, an attacker can forge message A as coming from
  any device). From message B on, both patterns pass the KCI-resistant grades
  (2 and 4). In our design message A carries nothing and the server acts on
  nothing before the device's first transport frame, and that frame (C) is KCI
  resistant (4). An attacker holding the server's static key can impersonate the
  server to devices anyway, so this adds little; it should still be listed.
- **IK message 1 replay / 0-RTT.** **Not covered by Noise Explorer.** Its
  authentication queries are non-injective, so they cannot show or rule out
  replay. That IK message 1 is replayable (no server freshness) is a known
  property of the pattern and is demonstrated in our own test
  (`TestReplayedFirstIKMessage`), not here. What the results do support: the
  replayer cannot read message B or produce an accepted message C, because C
  reaches (4, 5) only for the party holding the device's ephemeral and static
  private keys. Mitigations remain ours: empty handshake payloads, act only after
  the first transport frame, optional ephemeral cache.
- **Forward secrecy of IK message 1.** Confidentiality 2: secret, but readable by
  whoever later obtains the server's static private key. Payload is empty in our
  design, so only the device's static public key is exposed (see next point).
- **Identity hiding.** Not analysed by Noise Explorer. The Noise specification
  (revision 34, §7.8, <https://noiseprotocol.org/noise.html#identity-hiding>)
  lists `IK` as initiator **4** ("Encrypted to responder's static public key,
  without forward secrecy. If an attacker learns the responder's private key they
  can decrypt the initiator's public key.") and responder **3** ("Not
  transmitted, but a passive attacker can check candidates for the responder's
  private key ... An attacker could also replay a previously-recorded message to
  a new responder and determine whether the two responders are the 'same'").
  For us: a recorded handshake reveals which device key connected once the
  server's X25519 key leaks. The spec table lists no psk variants; since IKpsk2
  sends `s` in message A before the PSK is mixed, we expect the same initiator
  property there (our reasoning, unproven).
- **psk2 vs psk1/psk0 (question 4).** The results show why the key-confirmation
  frame is needed: under psk2 nothing in message A depends on P, so the server
  cannot reject a wrong P before message C. Whether psk1/psk0 would be better is
  not answered here; we did not run those patterns.

## What an outside reviewer still has to look at

1. That `internal/relaycrypto` really runs these patterns: the protocol name
   strings, the prologue, PSK placement, that no handshake payload is accepted,
   and that nothing is acted on before the first transport frame.
2. flynn/noise conformance against an independent implementation's vectors
   (cacophony/snow), not only its own.
3. The key-confirmation frame and the SAS (derivation, bias, one attempt,
   direction, UX of the owner typing it). Neither is in any model.
4. Replay of IK message 1 and whether to cache ephemerals or switch reconnect to
   a pattern with server freshness.
5. Ephemeral-key compromise and RNG failure, which no model here covers.
6. Session and state handling around the patterns: pairing window, consume-on-use
   P, pending expiry, allowlist persistence, revoke racing live traffic, token
   binding (A3).
7. Side channels, key storage on server and phone, metadata exposure at the relay.

## Sources

- Noise Explorer pattern pages, fetched 2026-12-03:
  <https://noiseexplorer.com/patterns/IK/>,
  <https://noiseexplorer.com/patterns/IKpsk2/>, and their `A.html` ... `D.html`
  detail pages (same paths).
- Paper: Nadim Kobeissi, Georgio Nicolas, Karthikeyan Bhargavan, "Noise
  Explorer: Fully Automated Modeling and Verification for Arbitrary Noise
  Protocols", <https://eprint.iacr.org/2018/766> (not re-read for this note; the
  numbers above come from the site and the local run).
- Noise Explorer source: <https://github.com/symbolicsoft/noiseexplorer>.
- Noise Protocol Framework, revision 34: <https://noiseprotocol.org/noise.html>.
- ProVerif: <https://proverif.inria.fr/>.
