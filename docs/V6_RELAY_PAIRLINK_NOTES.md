# V6 relay slice "pairlink": the server makes the pairing link, the owner's page takes the 6 digits

Status: branch `feat/relay-pairlink` (from main 8e40cee, v1.32.28). Test path only. **AI-assisted work and AI-assisted
review, not an independent cryptographic audit.** Gates G1 to G3 unchanged: `--relay-noise` stays default off, test
data only, no mutation route over the relay, no production Worker, only `wrangler dev --local`. No iOS or app change:
the phone app does not get relay pairing here; the browser client of W2 is the consumer. No version bump.

## What exists

| Piece | Where |
|---|---|
| Canonical encoder `PairLinkFragment` and origin check `PairLinkRelayOrigin` | `internal/relaycrypto/pairlink.go`, `Server.PublicKeys` in `handshake.go` |
| Shared known answers (5 valid, 20 encoder refusals, 14 parser refusals) | `internal/relaycrypto/testdata/pairlink.json`; read by `internal/relaycrypto/pairlink_test.go` (Go) and `web/relay/test/pairlink-vectors.test.mjs` (the shipped JS parser) |
| `PairGate.PairLink` (keys of the server's own identity) and the optional `world.RelayPairLinker` | `internal/relayclient/pairing.go`, `internal/world/pair_relay.go` |
| `relayLink` and `relayQr` in the `POST /connect/pair` answer | `internal/world/pair.go` (`addRelayLink`) |
| Owner UI (link, QR, "test only", the 6-digit step) | `web/app.js` (`relayOwnerBox`, section "Relay (test)"), `web/styles.css`, strings in `web/i18n*.js` |
| Browser test | `internal/relayclient/browser_pairlink_test.go` (`-tags browser`) |

## The link

```
<page origin>/#v=1&s=<serverId>&k=<base64url(X25519 pub || Ed25519 pub)>&t=<pair_ ticket>&r=<relay origin>
```

Fixed field order, no percent-encoding, no padding. Sizes: `s` 26, `k` 86, `t` 48 characters, `r` is the relay origin
(about 20 to 40), so the fragment is about 190 to 230 characters (198 for a plain `wss://host`); the whole link
with a page origin is about 230 to 260, well under the parser's 2048 and a QR at level M. The server id is
derived from both keys inside the encoder, so a link cannot name another server than its keys. The ticket is the only
secret; the link never carries the root, a user or a device token (a test checks it). Errors never repeat the link.

Encoder rules (the same in `PairLinkRelayOrigin`): `wss://host[:port]`, or `ws://` only to `localhost`, `127.0.0.1`,
`::1`; lowercase DNS name, IPv4 or bracketed IPv6; port 1 to 65535 without leading zero; no path (not even `/`), query,
fragment or credentials; no `;`, `,`, quotes, spaces or `*`. The same origin is the one `--relay-url` puts in the CSP
(`relayTestOrigin`, which validates; an empty result means no link). Known gap: `relayTestOrigin` lets an upper-case
host through to the CSP, the link encoder refuses it, so such a configuration gives a CSP entry and no link.

### Who gets it

Only the response of `POST /connect/pair` to an **admin page** that asked for the ticket (the creator). It is never
returned again (cancel, the device list and every other route are tested to carry none) and a second ticket has its
own link. A user page gets none and offers nothing to the relay (a user cannot confirm the digits, which is admin
only). `POST /tokens/<id>/pair` (an admin issuing a code for a user) returns no link and offers nothing to the
relay (it used to replace the admin's open offer). With the flag off (no `RelayPairing`), no relay origin, a
`RelayPairing` that cannot build links, or an encoder refusal, the answer has exactly the four fields of before
(`TestRelayLinkIsInTheIssueAnswerOnlyWhenTheRelayIsOn`); an encoder refusal never breaks the phone's code.

### The link has its own ticket (review finding H1)

A relay ticket is the pre-shared key of the Noise handshake and the only secret in a link, but a link is made to
travel (chat, clipboard, history), so it must not open a token by itself. The dialog therefore issues **two**
tickets: the phone ticket in the `aiagent://pair` QR (HTTP redeem, exactly as before) and, when a link is made, a
second one flagged `relayOnly`, which is the one in the link and the only one offered to the relay.
`POST /aiagent/pair` treats a relayOnly ticket as unknown (the same 404 `AIAGENT_PAIR_INVALID`, the same failure
count, and the ticket is not consumed, so a guess cannot burn it); only the relay's pairing path
(`TakePairTicket`, then the owner's 6 digits) takes it. Both tickets are single use. They end together: cancel of
the dialog's id, "New code", dialog close, sign-out (before the token is cleared), a phone redeem of the dialog's
ticket, the 10-minute expiry. The relay is told both ids on cancel. `id` in the answer is the phone ticket's.

Lifetime: both tickets live 10 minutes, once.

## Decisions

1. **Link host = the page's own origin, not `www.joinanny.com`.** I fetched the live `https://www.joinanny.com/pair`
   (2026-12-14): its script `parseFragment` accepts only `c` and `u` (the `aiagent://pair` phone link), caps the
   fragment at 300 characters and answers "unknown parameter" for `v`, `s`, `k`, `t`, `r`. So that page does **not**
   handle this link and was not changed (it is another repository's job). The aiagent web reads a fragment
   `v=1...t=pair_...` at load (W2), removes it from the address bar and shows it for a click. The origin is the one
   the page already sends for the phone QR (`location.origin`, https or loopback http), validated by the same code.
   The owner confirmed the fragment format, not the host; if the owner wants `joinanny.com/pair` to host the link,
   that page needs a new parser first (owner decision below).
2. **The receiving browser must be signed in** to that aiagent page and have "Relay (test)" on (the W2 behaviour: the
   switch is per user, the panel waits for a click). A browser with no login cannot use the link.
3. **Admin pages only**, because only an admin can confirm the digits.
4. **One try.** The server answers every refusal (wrong digits, expired ticket, no pairing waiting) with the same
   generic 404 `AIAGENT_PAIR_INVALID`, on purpose (A3: no oracle), and a wrong try ends that pairing. So the page
   cannot say "N tries remain": there is exactly one try per code, and it says so. It knows one reason by itself
   (the ticket's clock ran out) and says "expired" without sending anything.
5. **The page's own server id.** With `--relay-noise`, `GET /me` carries `relayServerId` (absent otherwise). The page
   refuses a link whose `s` differs (and any link at all when it has none), shows both ids in the confirmation, and
   the parser recomputes `s` from `k`. This check is what stops an attacker-made link: the Worker accepts the first
   key set to claim a free serverId (R2 notes, first-key-wins), so a link naming the genuine relay with the
   attacker's own keys is a valid link as far as the relay is concerned.
6. **The digits.** The input has `autocomplete=off`, is read once at submit, emptied in a `finally`, dropped on dialog
   close and on sign-out/switch off (`clearRelayOwner`); never in `st`, storage, URL, DOM text or console (the browser
   test checks all of them after typing).

## Review findings and fixes

AI-assisted review, not an independent cryptographic audit. agy neon (Gemini 4 Neon High) reviewed the first
commit (a96c996); a verifier confirmed findings with failing tests (private notes; proof tests copied in as
`review_pl_test.go` files and `web/relay/test/review-pl*.test.mjs`, each seen red before its fix). Severities as
verified: High 1, Medium 3, Low 4 (plus weak tests and info).

| Finding | Fix | Test |
|---|---|---|
| H1 (High): the ticket in a link redeems over `POST /aiagent/pair` with no SAS and returns an admin-scope token | second, `relayOnly` ticket for the link; HTTP redeem refuses it as unknown; both end together; `/tokens/<id>/pair` and user pages offer nothing | `TestReviewPLLeakedLinkRedeemsOverHTTPWithoutSAS`, `TestReviewPL_H1_LinkTicketIsRelayOnlyPhoneTicketStillWorksOverHTTP`, `..._OnlyTheLinkTicketIsOffered`, `..._CancelEndsBothTicketsAndTellsTheRelay`, `..._PhoneRedeemEndsTheDialogsRelayTicket`, `TestReviewPL_ExpiryEndsBothTickets` (world) |
| M1 (Medium): nothing ties `s`/`k` of a link to the server that served the page | `GET /me` `relayServerId`; the parser/preview/pair refuse another server, recompute `s` from `k`; preview shows the page's own id next to the link's | `TestReviewPL_M1_MeNamesTheServersRelayIDOnlyWhenTheRelayIsOn`; `web/relay/test/review-pl-m1.test.mjs`; browser step 4b (a link for another server is refused with a message) and 4c (tampered key) |
| M2 (Medium): sign-out with the dialog open cleared the token before the cancel (401), the code lived on | `cancelPairCode()` first in `signOut()`; `showLogin` closes the dialog | `TestReviewPLSignOutWithDialogOpenEndsTheLink` (browser: the relay's offer is gone, no HTTP redeem), browser step 11; mutation (cancel removed) turns both red |
| M3 (Medium): a pairing parked at the 6 digits blocked "New code" for about 5 minutes and its digits were still accepted | `OfferPairTicket` and `WithdrawPairTicket` drop unconfirmed parked pairings (`Server.DropPending` and close); a pairing the owner is confirming is left alone | `TestReviewPLNewCodeRecoversFromAParkedPairing`, `TestReviewPLConfirmChecksTheOldParkedPairing`, `TestReviewPLWithdrawEndsTheParkedPairingOfThatTicket`; `TestPairOverRelayOnePairingInFlight` now pins the busy rule with a pairing in the confirming step |
| M4 / L (Low): parser and encoder accepted different spellings (percent encoding, `+`, case, `:443`, trailing dot, IDN, `0x7f.1`, order, extra fields, a `relay..x` host in Go) | hand parser in a fixed order with a canonical origin; Go `PairLinkRelayOrigin` rewritten with the same rules; strict canonical ticket in the encoder; shared vectors (`relayRefuses` 43, `relayAccepts` 6, 29 parser refusals, 21 encoder refusals) | `TestReviewPLRelayOriginRefusals`, `TestPairLinkRelayOriginSharedVectors`, `TestPairLinkFragmentRefusals`; `review-pl.test.mjs` PL-1..PL-7, `pairlink-vectors.test.mjs` |
| A (Low): any token holder replaced the relay's single offer (a user's code killed the admin's link) | offers per ticket (map by ticket id, the newest live one is used, withdrawing one leaves the others, the window follows the live offers); a user page and `/tokens/<id>/pair` never offer | `TestReviewPLUserTicketReplacesAdminsRelayOffer`, `TestReviewPLOffersArePerTicket`, `TestReviewPLWindowStaysOpenWhileAnotherOfferLives`, `TestRelayOfferIsMadeForTheAdminsDialogTicketOnly` |
| L1 (Low): a link pasted into an open tab stayed in the address bar | `hashchange` listener takes the fragment and clears it | browser step 4 (pasted fragment: shown for a click, gone from the address bar). Not run in Safari or Firefox |
| L2 (Low): `isUser()` is false while `/me` is not known (fail open) | the relay step shows only when `st.me.role === 'admin'` | browser step 10b (null, user, admin) |
| L3 (Low): `RelayTestOrigin` kept an upper-case host the link refuses | `relayTestOrigin` lower-cases the host | `TestReviewPLRelayTestOriginIsLowerCaseAndTheLinkAcceptsIt`. Not covered: an explicit `:443` is a valid CSP origin and refused by the link (leave the port out) |
| L4 (weak tests) | step 2 waits for a condition (the pairing parked at the digits) instead of a fixed sleep and checks no device was minted; removing `clearRelayOwner()` from `resetRelayTest` is caught (digits typed, switch off); sign-out step; `/connect/devices`, `/me` and `/tokens/<id>/pair` checked for secrets | `TestPairLinkInBrowser` steps 2, 10b, 11; `TestReviewPL_L4_NoOtherRouteCarriesALinkOrATicket`. Not done: decoding the `relayQr` PNG, a zero-POST check of the local expiry |

Residual, truthfully: with two live relay tickets (two admin tabs) a PAIR_M1 uses the newest, because under psk2 the
server cannot tell which ticket a device used before it takes one; a device with the older ticket fails and the
newest ticket is burned (win or lose, as in A3). L1 (hashchange) and L3 are tested only in Chrome and in Go; the
Worker's first-key-wins was read in the R2 notes, not run against a real Worker in this slice.

## Tests (what ran)

See the report of the run for exact results. Names:

- Go: `TestPairLinkFragmentKnownAnswers`, `TestPairLinkFragmentRefusals` (relaycrypto);
  `TestPairGateLinkNamesTheServersOwnKeys` (relayclient); `TestRelayLinkIsInTheIssueAnswerOnlyWhenTheRelayIsOn`,
  `TestRelayLinkIsBuiltFromTheTicketOriginAndConfiguredRelay`, `TestRelayLinkRefusedBuildAddsNoFieldAndNeverBreaksTheCode`,
  `TestRelayLinkOnlyForAnAdminPage` (world).
- JS: `web/relay/test/pairlink-vectors.test.mjs` (the shipped parser reads every Go fragment and refuses every bad
  one; expected keys, ticket and id come from the file's hex fields, and the file's fragments were also decoded and
  the server id recomputed by an independent Python check when the file was made).
- `go test ./web` (translations in five languages, CSP-safe UI, node suites).
- Browser: `TestPairLinkInBrowser`: two Chrome instances (own profiles), the real page, the real world app, a real
  `wrangler dev --local` Worker. Owner page: switch off shows no relay step; on shows the link; the second browser
  opens it, confirms, shows the digits, the owner types them in the dialog, the second browser gets `/snapshot`.
  Negative: wrong digits, tampered ticket, tampered key (refused before anything is sent), link used twice, a
  replaced code (old link dead), the owner's page seeing the code expire, digits typed while nobody waits, hygiene.
  A mutation check (the clearing of the input removed) turned the test red.

Screenshots at 360, 768 and 1280 px were taken with `RELAY_PAIRLINK_SHOTS=<dir>` (not committed).

## NOT verified

- **Never on a real Worker**, never over the internet, never on a phone, **never in Safari or Firefox** (only
  headless Chrome and Node).
- The real clock expiry of a ticket (10 minutes) was not waited for in the browser; the owner page's local expiry
  was exercised by moving `Date.now` in the page, and the server's expiry is covered by the A3 tests
  (`TestPairOverRelayExpiredOrClosedWindowIsRefused`).
- A non-admin page was not driven in a browser; the server test covers that no link is sent to a user, and the page
  also hides the step for `role=user`.
- `joinanny.com/pair` does not handle this link (above); a link opened there would be refused.
- The QR of the link was not scanned by a camera; its content is the same string as the text field.
- The idle limit (about 5 minutes after the device's confirm frame, A3 decision 4) is not shown to the owner.
- One AI-assisted review round ran on this slice after it was written: agy neon on a96c996, fixed in 24c2f71 (see
  "Review findings and fixes" above). No Codex round ran, no independent review, and no review page was filed. The
  review pack items 4 and 11 of the backlog still apply (key confusion, web client).
- The CSP and the CDP-driven tests assume the relay URL in `--relay-url` is the one the page may reach.

## Decisions for the owner

1. Keep the link on the aiagent's own origin, or give `joinanny.com/pair` a parser for `v=1&s=&k=&t=&r=` (it would
   then hand over to the aiagent page; today it only knows `c` and `u`).
2. A receiving browser must be signed in. Should a link also work for a first, signed-out browser (pair first, sign in
   never)? That changes what the relay client may store.
3. Show the owner the confirm window (5 minutes after the device's proof) in the dialog.
