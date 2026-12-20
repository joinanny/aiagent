# V6 relay slice A3: pairing over the relay

Status: branch `feat/relay-a3` (from main 16dc321, v1.32.24). Server side Go only: no Worker change, no web UI,
no Flutter app, no login or paywall change. Gate G1 is NOT passed: `--relay-noise` stays default off, test
payloads only, no real customer data. No mutation route is carried over the relay (G2); the relay's route
allowlist is still `GET /me`, `/snapshot`, `/events`. No production Worker (G3). AI-assisted work, not an
independent cryptographic audit; the review pack (backlog section 4) has not been run on this slice.

## What it does

A device that is not on any allow list pairs through the relay with Noise IKpsk2, using the same one-time ticket
the QR code carries as the pre-shared key, and gets a device token minted by the same code the HTTP redeem uses.

```
owner page --POST /connect/pair--> world: issue ticket (pair.go)  --OfferPairTicket--> PairGate (newest offer only)
                                                                       |--SetPairWindow(until)--> Worker: pair window opens
device --WS (aiagent.device.<hash>)--> Worker admits it (window open) --> server
device --PAIR_M1 (01 01 || IKpsk2 msg1)--> PairGate.begin:
            replay memory, caps, then ONE atomic take of the ticket in the world (pairState.take, the HTTP redeem's step)
            window closes at the Worker; AcceptPairingWith(msg1, ticket bytes, expiry)
device <--PAIR_M2 (01 02 || msg2)--
device --confirm frame (Noise transport frame, proof it knew the ticket)--> ServerPairing.Complete (parked, NOT allowed)
device shows the 6-digit SAS (from the handshake hash; the relay cannot compute it)
owner types it: POST /aiagent/api/connect/pair/confirm {"sas":"123456"} (admin only)
            -> PairGate.ConfirmPairSAS -> Server.ConfirmBound:
               SAS match -> world mint (audit line, AddDevice) -> persist binding (deviceHash <-> token hash) -> allow
device <-- one Noise frame {"ok":true,"token":..,"deviceId":..} (first and only answer; the token never leaves the session)
device later: IK (no ticket) as before; token bound to its deviceHash (CheckTokenBinding), exactly as A4
```

| Piece | Where |
|---|---|
| `AcceptPairingWith` (caller-owned secret and expiry), `ConfirmBound` (mint only after SAS, persist before allow, unbind on store failure), `DropPending` (forget an unconfirmed device, never touch the allowlist) | `internal/relaycrypto/handshake.go` |
| `world.RelayPairing` hook, `Service.TakePairTicket`, shared `mintPaired` (used by `handlePairRedeem` too), `POST /connect/pair/confirm` | `internal/world/pair.go`, `pair_relay.go`, `http.go` |
| `PairGate` (offer, caps, state machine, confirm), `NoiseHandler.Pairing`, `Client.SetPairWindow` (`{"op":"pair","until":N}`, resent at reconnect while still in the future, clamped to 540 s) | `internal/relayclient/pairing.go`, `noisehandler.go`, `revoke.go`, `client.go` |
| flag wiring: `StartNoise` builds the gate, `wirePairing` joins it to the world (nothing joined with the flag off) | `internal/relayclient/startnoise.go`, `cmd/aiagent/relay_noise.go`, `main.go` |

Wire: PAIR_M1 is exactly 98 bytes (`01 01` + the 96-byte IK message with an empty payload), PAIR_M2 is `01 02` +
message 2. An IK first message is 96 bytes with no header (T1), so the two cannot be mistaken for each other. The
confirm frame and the token frame are raw Noise transport frames, as in the prototype and the vectors (no outer
header, no AD). `vectors.json` is not changed.

## The single ticket take

`PairGate.begin` calls `world.Service.TakePairTicket`, which is `pairState.take` (lookup and delete under one
mutex, expiry checked) followed by the same "page token still valid" check as the HTTP redeem. Whichever of HTTP
and relay takes the ticket first wins; the other finds nothing. The take happens at the first handshake message,
win or lose (plan 4.2 step 3), before the owner has confirmed. Tests: `TestPairOverRelayTicketReusedViaHTTPThenRelay`,
`TestPairOverRelayTicketReusedViaRelayThenHTTP`, `TestPairOverRelayConcurrentHTTPAndRelayHaveOneWinner` (20 rounds,
exactly one winner), `TestTakePairTicketIsTheSameSingleUseAsHTTPRedeem` (world).

## Caps of plan 4.2 (what is done and how)

| Plan | Implementation | Test |
|---|---|---|
| one pairing in flight | a second PAIR_M1 while any pairing connection is not done is refused **before** the ticket is taken (the refused attempt does not burn the open ticket); a new offer or a withdraw drops a pairing parked at the 6 digits (pairlink slice) | `TestPairOverRelayOnePairingInFlight` |
| at most 5 handshake messages per connId | `admitMsg` counts every message of a pairing connection; the 6th is refused. In practice the state machine closes earlier: any message other than the confirm frame, and a second confirm frame, ends the connection at message 3 at the latest. The counter is a backstop. | `TestPairOverRelayHandshakeCaps/message_cap...`, `.../a_pairing_connection_is_closed...` |
| at most 8 unfinished handshakes | `len(pending IK) + pairings that have not proven the ticket` is checked before an IK or a PAIR_M1 starts; the 9th is refused (a refused PAIR_M1 leaves the ticket open) | `.../at_most_8_unfinished_handshakes` (white box: fills `pending`) |
| handshake finishes in 10 s | already R7 (`HandshakeTimeout`). A pairing is "established" (so exempt from the 10 s deadline, subject to the 5 min idle timeout) only once the device proved the ticket with the confirm frame; a squatter that never confirms is closed at 10 s and frees the slot | `TestPairSquatterThatNeverConfirmsIsForgotten`, `TestPairConfirmedConnectionIsEstablishedForTheIdleTimer` |
| replay of IKpsk2 message 1 | PAIR_M1 shares the IK replay memory (hash of the frame; reserved at start, released on failure, kept in the 4096 FIFO once the device proved the ticket). A replay is refused **before** the open ticket is taken | `TestPairOverRelayReplayedIKpsk2MessageIsRefused` |

The A6/A7 notes list the 4.2 caps as "not covered"; with A3 they are covered as in the table above.

## Acceptance tests (backlog row) and what else is pinned

| Test | Package | Pins |
|---|---|---|
| `TestPairOverRelayHappyPath` | relayclient | full flow through the real world app and the confirm route; nothing minted or allowed before the owner confirms; token has the page's scope, is not the root token, is bound to the deviceHash (root token, another phone's token, no token: `AIAGENT_RELAY_DEVICE_MISMATCH`); relay told about the new device; the ticket is spent for HTTP; IK works afterwards |
| `TestPairOverRelayWrongTicket` | relayclient | an honest device with a wrong ticket cannot finish the handshake; one that skips the check is refused at the confirm frame; nothing minted |
| `TestPairOverRelayTicketReusedViaHTTPThenRelay` and the reverse | relayclient | one atomic take shared by both paths |
| `TestPairOverRelaySASMismatchRefuses` | relayclient | mismatch mints nothing, adds no device, one attempt only, connection closed; one generic 404 `AIAGENT_PAIR_INVALID` for every refusal |
| `TestPairOverRelayExpiredOrClosedWindowIsRefused` | relayclient | expired offer, no offer, canceled ticket, owner confirming after the window ended |
| `TestPairOverRealWorker` | relayclient | against `wrangler dev --local`: unknown device refused with no ticket; ticket opens the Worker's pair window; pairing; taking the ticket closes it again (an unknown device is refused); token over Noise; IK reconnect; `GET /me` with the minted token equals HTTP, another phone's token is refused; the recorder sees neither the ticket nor the token |
| `Test*Pair*` (`pair_relay_test.go`) | world | offer hook, single-use take, mint = redeem path (scope, shared-mode refusal, audit line `aiagent-pair@relay`), page token gone by confirm time, confirm route admin only |
| `TestAcceptPairingWith*`, `TestConfirmBound*`, `TestDropPending*` | relaycrypto | caller secret and expiry, mint only after SAS, store failure unbinds and does not allow |
| `TestSetPairWindow*`, `TestPairWindowIs*` | relayclient | the `pair` control message: open, close, clamp, resend at reconnect, not resent when expired |
| `TestWirePairingJoinsWorldAndRelayOnlyWithTheFlag` | cmd/aiagent | flag off leaves the world without relay pairing |

Mutation checks done by hand (each went red, then restored): replay memory off, one-in-flight check off,
offer not cleared after use, unfinished cap off, message cap off (and in relaycrypto: bind before the SAS check
is not written; `TestConfirmBoundSASMismatchMintsNothing` would fail).

## What is NOT covered

- **No UI** *(superseded by the pairlink slice: the web dialog now has the digits step; the app still has none; it does not show that a device is waiting)*. The
  route `POST /connect/pair/confirm` exists and is tested.
- **The QR/link layout is not changed** *(superseded: the server now returns `relayLink`, see `docs/V6_RELAY_PAIRLINK_NOTES.md`; the phone's `aiagent://pair` QR is unchanged)*. The ticket the phone needs is the existing `pair_...` string.
- **Admin only.** The confirm route is not on a phone's or a user's route list. A ticket issued by a user token
  can be offered and paired over the relay, but only an admin (not a paired phone) can confirm it; in shared
  mode the mint is refused for a user, as for the HTTP redeem.
- **A squatter can burn a ticket.** Any device the Worker admits while the pair window is open can send a
  well-formed PAIR_M1 and burn the ticket (plan 4.2: the take is win-or-lose; under psk2 the server cannot tell
  a wrong ticket from message 1). The owner then issues a new code. The relay cannot learn the SAS or the token.
- **The owner has about 5 minutes** after the device's confirm frame (the idle timeout), not the full 10-minute
  ticket life, unless the device sends something (it may not: any message while waiting closes the connection).
- **Newest offer only** *(changed by the pairlink slice: offers are per ticket; the newest live one is used by a PAIR_M1; withdrawing a ticket drops only its offer and a pairing parked on it; a new offer drops a parked pairing, see `docs/V6_RELAY_PAIRLINK_NOTES.md`)*. The original text: the relay kept one open ticket, the newest the world issued. An HTTP redeem or a cancel of the open ticket withdraws the offer and closes the Worker's pair window (review fix M3a).
- **The token frame is the only answer.** The pairing connection carries no mux; after the token the device
  closes it (idle timeout otherwise). If the frame cannot be sent, the device is taken off the allowlist and
  the minted world device stays in the device list for the owner to revoke.
- **A revoke of the new world device between the mint and the store write** is caught by a re-check of the world
  token right after the store write (review fix M2): the device is taken off the allowlist, the relay is told, no
  token frame is sent, and the owner's confirm answers 404. The earlier text here said the binding check would
  refuse such a token; that was wrong: `CheckTokenBinding` compares hashes only and would have passed. A revoke
  after the store write is seen by the revoke hook, since the record exists then.
- Not run: the preview Worker, a phone, the browser or Flutter clients, the Worker's vitest suite (no Worker
  change), a flood of PAIR_M1 against the real Durable Object (R2), cost numbers, the Codex and agy review rounds.

## Decisions the owner should make

1. **IK keeps no outer header; pairing gets `01 01` / `01 02`.** The plan (4.1) puts `ver||type` on every
   handshake message. T1 shipped IK without it. A3 did not retrofit it (it would change T1, the vectors, the
   W-B spike and every IK test); a first message of 98 bytes starting `01 01` is PAIR_M1, anything else is IK.
   Retrofitting `01 03` on IK message 1 is a small, separate slice if you want the plan's uniform framing.
2. **Take at the first message (plan) or at the confirm frame.** Taking at the confirm frame would stop a
   squatter from burning the ticket, but the slot and the server work for an unproven M1 stay, and the plan says
   win-or-lose at AcceptPairing. A3 follows the plan.
3. **Who may confirm.** Admin only today. Allow a user token to confirm its own tickets, or keep admin-only.
4. **Confirm window.** 5 minutes of idle after the device's proof, or hold the connection for the whole ticket life.
   *Update (pairlink slice): unchanged and still open. The owner's page now shows the 6-digit step, but the server still closes an idle pairing after about 5 minutes; the page does not warn about that window.*
5. **Web/app UI for the digits** (W2/M2) and the link layout with the keys.
   *Update (pairlink slice): the web part is done. The owner's pairing dialog has the step, and `POST /connect/pair` returns the link (`docs/V6_RELAY_PAIRLINK_NOTES.md`). The phone app (M2) still has neither.*

## Reading order for a reviewer

`internal/relayclient/pairing.go` (the whole state machine, about 300 lines), `internal/relaycrypto/handshake.go`
(`acceptPairing`, `ConfirmBound`), `internal/world/pair_relay.go`, then the tests above. Review prompt 1 of the
backlog (handshake misuse) and 3 (replay) apply directly; run them before G1.

## Review findings and fixes

AI-assisted review, not an independent cryptographic audit. agy neon (Gemini 4 Neon High) reviewed A3; a verifier
confirmed each finding with a failing test. Severities are the verifier's, after downgrade (0 High, 1 Medium).
Proof tests are in `internal/relayclient/review_a3_test.go` and `internal/world/review_a3_test.go`; each was red
before its fix. No finding exposed a ticket or token or let an unconfirmed device be allowed.

| Finding (severity) | Fix | Test |
|---|---|---|
| H1 (Medium): a close racing `begin` decremented `await` twice; `drop` read `state`/`deviceHash` unlocked | `pairConn.counted`, changed only under `g.mu` (`uncountLocked`): `fail`, `drop` and `serve` release at most once; `drop` reads state, hash and sum under `g.mu`; `begin` and `serve` re-check `g.conns[k]==pc` after `AcceptPairingWith` and `Complete` | `TestReview_H1_AwaitCounterUnderflowsWhenCloseRacesBegin`, `TestReview_H1_AwaitIsReleasedExactlyOnce`, `TestReview_H1_CloseDuringCompleteLeavesNothingBehind` (note: the recheck after `Complete` is not hit by a test; the check before it is) |
| H2.1 (Low): `/connect/pair/confirm` was forwarded to a room with `X-Aiagent-As` | added to `localPath` (`osusers.go`) | `TestReview_H2_1_ConfirmWithAsHeaderIsForwardedToTheRoom` |
| M1 (Low): after a failed token-frame send the revoke was not announced to the relay | `OnAllowChanged` after `RevokeDevice` | `TestReview_M1_SendFailureDoesNotNotifyTheRelayOfTheRevoke` |
| M2 (Low): revoke between mint and store write left an allowed relay entry | re-check of the token after the store write (`PairTokenChecker`, `Service.PairedTokenValid`) | `TestReview_M2_RevokeBetweenMintAndStoreWriteLeavesAnAllowedDevice` |
| M3a (Low): HTTP redeem or cancel left the Worker's window open | `RelayPairing.WithdrawPairTicket`; `pairState.cancel` reports whether it removed the ticket (a foreign cancel withdraws nothing) | `TestReview_M3_HTTPRedeemDoesNotCloseTheRelayWindow`, `TestReview_M3_CancelClosesTheRelayWindow`, `TestReview_M3_RedeemAndCancelWithdrawTheOffer` |
| M3b, M3c (Low): window open/close could be reordered; the HTTP handler could wait on the socket write | `SetPairWindow` stores the value and wakes one writer goroutine per session (like `NotifyDevicesChanged`); the writer always sends the latest value | `TestReview_M3_SetPairWindowNeverBlocksAndTheLatestValueWins`, `TestSetPairWindow*` |
| L3: the confirm route wrote no audit line | `aiagent.pairConfirm` line (who, ok or denied, never the digits) | `TestReview_L3_ConfirmIsAudited` |
| L5: 590 s clamp left 10 s under the Worker's 600 s (`relay/src/proto.ts:177-178` drops a message whose `until` is over `now+600`) | Worker not edited; clamp is 540 s, a 60 s margin for clock skew; the window can end up to 60 s before the ticket | `TestReview_L5_PairWindowKeepsAMarginUnderTheWorkersLimit` (checks the constant only) |
| L6: weak tests (message cap and unfinished cap were green with the code mutated) | 6th message through `PairGate.serve` (not `ServeGen`, whose close resets the count); 7 pending IK + 1 awaiting pairing | `TestReview_L6_SixthMessageIsRefusedByTheCap`, `TestReview_L6_SevenPendingPlusOneAwaitingIsTheCap`; mutating `admitMsg` or `awaiting()` now goes red |

Fixed without a dedicated test, truthfully: **L2** (the 8 cap is now checked and the pairing registered under the same
`g.mu`, so two pairings cannot both pass; the race against an IK handshake, which checks under `h.mu`, remains and
is a small overshoot, untested), **L4** (the offer's secret bytes are cleared when replaced, expired, taken or
failed, and the decoded buffer is cleared; the ticket string and the library's copy of the key are not, untested).
Not changed: M4 (the `wirePairing` startup race, Info), M5, L1 (owner decisions below), H2.2 and H2.3 (documented).

Owner decisions left exactly as they were: take at the first message (M5, a squatter can burn a ticket); admin
only may confirm (H2.2: a room-admin token can confirm or burn the pending pairing; no escalation, the token scope
comes from the ticket); the 5-minute idle after the device's proof; IK without an outer header while pairing uses
`01 01` / `01 02` (L1). A user token can still replace the single relay offer (H2.3).
