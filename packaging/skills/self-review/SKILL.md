---
name: self-review
description: Review your own change before you report it done. Read when code is written and tests pass, before commit, hand-in or an MR, and when asked to review a diff or a branch.
---

# Review before hand-in

Original skill for AI Agent World. Review the diff as a stranger would, before
the person has to.

1. **See the change, small.** `git diff --stat`, then `git diff` one file at a
   time. Do not read generated files, lockfiles or build output.
2. **Does it do what was asked?** Re-read the request. List each asked item and
   the place in the diff that does it. Missing item or extra unasked change:
   fix or say so.
3. **Correctness.** For each changed function: empty, nil, zero and huge input;
   error paths (is the error handled or swallowed?); concurrency and ordering;
   off-by-one; resources closed.
4. **Tests.** Does a test fail without this change? Does it check behavior and
   not internals? Run the tests of what you touched and read the result, not
   only the exit code.
5. **Repo standards.** Follow the repo's own rules file and style: names, layout,
   error handling, docs. Match the code around you.
6. **Leftovers.** Debug prints, commented-out code, TODOs you added, stray
   files, secrets or tokens in the diff, unrelated reformatting.
7. **Code for cases that may never happen.** For each guard, fallback, retry,
   option or wrapper you added, name the real input or event that reaches it.
   None, and it is supporting code: remove it. None, but it is core code (see
   the tiers below), or removing it accepts a risk: keep it and list it in the
   report as "case, lines it costs, what happens without it", so the person
   decides. Never remove a check on input from outside, on who may do
   something, or on data about to be lost, and never one that was there before
   your change.
8. **Tier.** Say which files are core and which are supporting, by what they
   can break, not by their size:
   - **core**: sign-in, tokens and secrets, who may see or do what, stored data
     and migrations, money, the relay and anything reachable from outside,
     running commands, update and release, and what the repo's rules file names;
   - **supporting**: the rest (layout, wording, docs, tests, internal tools).

   Not sure: core. One core line makes its section core.
9. **Report.** Say what changed, where, what you ran and its result, and any risk
   you could not check. Findings you fixed need no list; findings you left do.

A large review can go to a second agent on the small model with the diff path
and the list above; give it the diff, not your conclusion.
