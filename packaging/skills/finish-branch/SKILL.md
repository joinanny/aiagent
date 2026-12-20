---
name: finish-branch
description: How to finish work on a branch. Read when the implementation is done and you are about to report it, hand it in with aiagent review, or clean up a worktree. Never push or merge yourself.
---

# Finish a branch

Source and license: see NOTICE. Pairs with `send-review`.

The agent finishes by handing in, not by integrating. Merge and push belong to the
owner.

## Steps

1. **Tests first.** Run the project's full test suite (and build or lint if the
   project has them). If anything fails, report the failures and stop: fix them
   before you go on. Never hand in red work.
2. **Check the tree.** `git status` is clean: everything meant for this change is
   committed, nothing stray (logs, scratch files, secrets) is in the diff. Read
   `git diff <base>...HEAD` once.
3. **Know the base.** The base is the branch this work forked from. If it is not
   clear from the task or the upstream, ask; do not guess.
4. **Hand in** with `aiagent review` (see `send-review`): branch, last commit,
   what changed, the real test result, and anything the owner must decide.
5. **Stop.** Do not push, merge, rebase onto the base, force anything, or delete
   the branch. Wait for the owner's answer.

## After the owner decides

- Merged or pushed by the owner: only then remove your worktree, if you made
  one. Check first that nothing in it is uncommitted. The remote branch goes by
  the forge's own setting (GitHub "Automatically delete head branches", GitLab
  "Delete source branch when merge request is accepted"), not by you.
- Asked for changes: follow `receiving-review`.
- Discard asked for: show what would be lost (branch, commits, files), and get a
  clear yes before you delete anything.
- Keep for later: leave branch and worktree as they are.

## Ending the job

When the work is handed in and nothing else is asked, run `/done` (a room's
slash command): it writes `HANDOFF.md`, files the review and runs
`aiagent job-done`, after which the service clears the session when it rests.

## Report

Short: branch and commit, what it does, test result as it really ran, open
questions.
