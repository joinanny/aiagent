# Review request: V6 relay slice A2 (mux layer) and V1 (vectors v2), for agy

Label your report: **AI-assisted review, not an independent cryptographic audit.**

This is a defensive robustness review of our own open-source code (`aiagent`, Go). Please check the design
and the code against the properties below and report anything that does not hold. Do not write exploit code
or tools aimed at any system.

Lesson from the T1 round: agy ran in headless mode, could not run commands and sometimes could not read files.
So this prompt is meant to be sent with the material inline (the PM pastes it), and every claim you make must
say whether you ran it ("ran") or only read it ("read"). Proposed tests you did not compile are fine, marked
"not compiled".

Repo / branch: worktree /path/to/worktrees/aiagent-wt-v6a2, branch `feat/relay-mux-a2` (from main 3ccc39c).
Diff scope: `git diff main...HEAD -- internal/relaymux internal/relaycrypto` (inline it if you cannot read files).
Read first: docs/V6_RELAY_A2_NOTES.md, docs/V6_VECTORS.md, docs/V6_RELAY_PHASE1.md sections 4.1, 4.3, 4.5.

If you can run commands:
```
go test -race -count=1 ./internal/relaymux ./internal/relaycrypto
go test -fuzz=FuzzDecodeFrame -fuzztime=60s -run '^$' ./internal/relaymux
```

## Prompt for agy (agcmd eng "<prompt>" agy)

"You are reviewing the mux layer of our relay: internal/relaymux (frame.go, limits.go, conn.go, stream.go)
and Session.SealAD/OpenAD in internal/relaycrypto/session.go. The design is in docs/V6_RELAY_A2_NOTES.md.
Go through the state machine by reading (and running tests if you can) and answer each question with
'holds', 'does not hold' or 'unclear', plus file:line and a short reason:

1. Window accounting: trace a DATA frame, a WINDOW_UPDATE and a Read through onDataLocked, onWindowUpdateLocked,
   Stream.Read and Stream.Write. Can any of the four windows underflow, overflow or be credited twice?
2. Stream ids: list every code path that creates, removes or tolerates a stream id (streams, tomb, maxID,
   nextID). Can a closed id come back to life? Can a legitimate in-flight frame wrongly close the session?
3. Interleaving and ordering: is every enqueue done under c.mu, so queue order equals the order of the calls?
   Can DATA for a stream be queued after its CANCEL or ERROR?
4. Cancel and close races: walk Cancel, Reset, endLocked, finishLocked, serve (handler return), timeout,
   closeLocked, failLocked, Close, Revoke against each other. Look for double work, lost wake-ups (bcast),
   a lock held while blocking, and goroutines that could outlive Done().
5. Memory: for each peer-controlled length or count (frame body, chunks, outq, tomb, tombQ, streams), what
   bounds it and where is it checked relative to the allocation?
6. Error mapping: compare the code table in the notes with the code paths; list any mismatch.
7. Downgrade: the outer header 01 10 is the AEAD associated data. Is there any way the receiver accepts a
   frame whose header or AD differs, or falls back to empty AD? Does every failure also close the Noise session?
8. Compare vectors v2 (testdata/vectors.json, docs/V6_VECTORS.md) with the decoder rules: any rule documented
   but not covered by a vector, or covered by a vector the decoder does not reject for the stated class?
9. The [proposal] items in the notes (6-byte header, connection window credited on receipt, credit batching,
   constant windows): argue for or against each.

Anything you only read and did not run must be marked 'read'."

Expected output format: a Markdown list of findings, each with: severity (Critical/High/Medium/Low/Info),
title, ran-or-read, the test or command if any, file:line, suggested fix; then the answers to questions 1 to 9.
End with the sentence "AI-assisted review, not an independent cryptographic audit".
