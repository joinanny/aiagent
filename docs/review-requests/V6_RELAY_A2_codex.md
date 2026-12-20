# Review request: V6 relay slice A2 (mux layer) and V1 (vectors v2), for Codex

Label your report: **AI-assisted review, not an independent cryptographic audit.**

This is a defensive robustness review of our own open-source code (`aiagent`, Go). Please check that the
properties below hold, and report where they do not. Use tests to show it. Do not write exploit code or
tools aimed at any system other than the test harness in this repository.

Rules (docs/V6_RELAY_PHASE1_BACKLOG.md section 4): read-only on the repo except the test file named below;
a finding counts only with a failing test, a command output or a file:line that the PM can re-run; if the
sandbox blocks something (localhost, fuzz cache), say so, do not guess; no deploys, no real credentials, no
network resources of the owner. Nothing here needs the network.

Repo / branch: worktree /path/to/worktrees/aiagent-wt-v6a2, branch `feat/relay-mux-a2` (from main 3ccc39c).
Diff scope: `git diff main...HEAD -- internal/relaymux internal/relaycrypto`
(relaycrypto: `Session.SealAD/OpenAD` and vectors v2 only; no handshake or key-schedule change).
Read first: docs/V6_RELAY_A2_NOTES.md (design, limits, error codes, [proposal] items), docs/V6_VECTORS.md,
docs/V6_RELAY_PHASE1.md sections 4.1 and 4.3 to 4.5.

Run:
```
go test -race -count=1 ./internal/relaymux ./internal/relaycrypto
go test -race -count=5 ./internal/relaymux                       # flake check
go test -fuzz=FuzzDecodeFrame -fuzztime=60s -run '^$' ./internal/relaymux
go test ./internal/relaycrypto -run TestVectors                  # generator reproduces vectors.json
```

## Prompt for Codex (agcmd eng "<prompt>" wD1)

"Read docs/V6_RELAY_A2_NOTES.md, then internal/relaymux/{frame,limits,conn,stream}.go and their tests, and
internal/relaycrypto/session.go. For each item below, try to find an input sequence that breaks the stated
property. Where you find one, write a Go test in internal/relaymux/review_a2_test.go (package relaymux, you may
use the helpers in harness_test.go), run it with -race, and report it. Where you find none, say what you tried.

1. Window accounting. Can a sender make Conn.sendWin, Stream.sendWin, Conn.recvAvail or Stream.recvAvail go
   negative, wrap, or exceed 2^31-1? Try WINDOW_UPDATE sequences, END_STREAM with a pending credit, credits for
   a stream that just closed, DATA that arrives while a credit is being queued, a lowered MaxFrameBody or window.
   Does any path credit a window twice, or never (a window leak that stalls the session over time)?
2. Stream ids. Can a closed, finished, reset or evicted-tombstone id be used again (HEADERS, DATA, CANCEL,
   ERROR, WINDOW_UPDATE) without closing the session, or can a legitimate crossing frame wrongly close it?
   Check maxID on both roles, the client id wrap at 4294967295, and a refused (E_LIMIT) id.
3. Interleaving. With frames of many streams interleaved, can a frame be attributed to the wrong stream, can
   DATA be reordered inside one stream, can END_STREAM be lost or duplicated, can two Writes on one stream
   interleave? Does the queue order of Reset/Cancel versus DATA ever put DATA after CANCEL on the wire?
4. Cancel races. CANCEL versus DATA, versus the handler returning, versus a timeout firing, versus the
   response headers arriving, versus Conn.Close. Any double-close, send on a closed stream, handler that keeps
   running, timer that fires on a retired stream, or a goroutine that stays after Conn.Done()?
5. Memory growth. What is the worst-case memory one peer can make a server hold (streams, chunks, queued
   frames, tombstones, tombQ)? Is any allocation proportional to a length the peer chose before it is validated?
   Is tombQ bounded when tombstones are removed by dropTombLocked rather than evicted?
6. Error mapping. Compare the table in the notes with the code: for every protocol violation, is the right code
   sent, is the session closed when it should be, and is it left open when it should be? Is a received ERROR or
   CANCEL ever echoed? Can a handler panic or a limit hit close the whole session?
7. Downgrade and framing. The outer header 01 10 is the AEAD associated data. Try other (ver, type) values, a
   frame sealed with empty AD (the old v1 form), a type that would pass AEAD but is not DATA, a replayed, a
   duplicated and a reordered wire message, and a ciphertext one byte over the cap. Does anything accept
   application data it should not, and does every failure close the Noise session as well?
8. Nonce use. Writes go through one writer goroutine. Can two frames ever be sealed with one (key, nonce)?
   Can SealAD run after a failed OpenAD closed the session, or concurrently with it?
9. Fuzz. Run FuzzDecodeFrame for longer or with a second seed set; add a stateful fuzz target for Conn if you
   can (random frame sequences from a raw peer), and report any panic, hang or leak.
10. Test quality (lesson of the T1 review). Pick five tests of your choice and mutate the code they claim to
   protect; say which survive. Say if any test passes without the behaviour it is named after.

Report format below."

Expected output format: a Markdown list of findings, each with: severity (Critical/High/Medium/Low/Info),
title, what you tried, the failing test name or the command and its output, file:line, suggested fix. Say clearly
which checks you ran that did NOT produce a finding. End with the sentence
"AI-assisted review, not an independent cryptographic audit". New tests only in
`internal/relaymux/review_a2_test.go`.
