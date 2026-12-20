---
name: diagnose-bug
description: Find the cause of a bug, failing test or slowdown. Read when something is broken, throwing, flaky or slow, before you guess at a fix or start editing code.
---

# Diagnose a bug

Source and license: see NOTICE.

Skip a step only with a reason you can state. Redact secrets (tokens, auth
headers, keys) from every command and output you show: write `<REDACTED>`.

## 1. Build a feedback loop first

One command that goes red on this bug and green once fixed. Without it, reading
code only produces theories. Ways to get one, roughly in order: a failing test at
the seam that reaches the bug; a curl or script against a running dev server; a
CLI run on a fixture diffed against known-good output; a headless browser script;
a replay of a saved request or log; a minimal harness around one function;
a fuzz loop for "sometimes wrong"; `git bisect run` when it worked before; the
same input through old and new version.

Make it tight: fast (seconds), deterministic (pin time, seed random, isolate
files), and sharp (assert the exact symptom, not "did not crash"). A flaky bug:
raise the reproduction rate (loop it 100 times, add load) until it is debuggable.

Run it once and show the command and its output. No loop yet: stop and say what
you tried, then ask for access, a redacted log or capture, or permission to add
temporary instrumentation. Do not start guessing.

## 2. Reproduce and minimise

Check it is the failure the person described, not a neighbour. Then cut inputs,
callers, config and steps one at a time, re-running after each, until every
remaining piece is needed to keep it red.

## 3. Hypothesise

Write 3 to 5 ranked hypotheses before testing any, each falsifiable: "if X is
the cause, changing Y makes it disappear". Show the list to the person; do not
wait if they are away.

## 4. Instrument

One variable at a time, each probe tied to a hypothesis. Prefer a debugger or
REPL to logs; targeted logs at the boundaries, never "log everything and grep".
Tag every debug line with a unique prefix (`[DEBUG-a4f2]`) so cleanup is one
grep. For slowness, measure a baseline first (timer, profiler, query plan).

## 5. Fix with a regression test

Turn the minimised repro into a failing test at a seam that really exercises the
bug (a shallow test that cannot reproduce the chain gives false confidence; if
no such seam exists, say so). See it fail, fix, see it pass, then re-run the
original loop on the original scenario.

## 6. Clean up

Original repro gone; regression test passes; every `[DEBUG-...]` line removed
(grep the prefix); throwaway scripts deleted. Put the confirmed cause in the
commit message.
