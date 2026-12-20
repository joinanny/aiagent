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
7. **Report.** Say what changed, where, what you ran and its result, and any risk
   you could not check. Findings you fixed need no list; findings you left do.

A large review can go to a second agent on the small model with the diff path
and the list above; give it the diff, not your conclusion.
