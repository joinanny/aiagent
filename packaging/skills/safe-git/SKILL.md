---
name: safe-git
description: Git workflow that cannot lose work. Read before you create a branch, commit, rebase, push or open a merge request, and before any command that rewrites history or discards changes.
---

# Safe git

Original skill for AI Agent World.

## Flow: branch, review, merge request

1. `git status` first. Never start on top of changes you do not know.
2. Work on a branch off the up-to-date main (`git fetch`, then branch from
   `origin/main`); never commit on main. Several tasks at once: one
   `git worktree add` each.
3. Commit small, with a message that says why. Stage by name
   (`git add path`), not `git add -A`; check `git diff --cached --stat` for stray
   files and secrets.
4. Run the tests, then review your own diff (`self-review` skill).
5. Push the branch and open the merge request only when the person asked or the
   room's rules say so. Hand in with the review tool the room uses; the person
   merges. Ask the forge to drop the branch itself: GitHub "Automatically
   delete head branches" (repo Settings), GitLab "Delete source branch when
   merge request is accepted" (merge request setting or project default); never
   delete a remote branch by hand.

## Never, without being asked in so many words

- `push --force` (use `--force-with-lease` on your own branch if you must),
  push to main, delete a remote branch or tag.
- `reset --hard`, `clean -fd`, `checkout .`, `restore .`, `stash drop`,
  `branch -D`: they discard work that has no other copy.
- Skip hooks (`--no-verify`) or bypass signing.
- Rewrite commits already pushed or that someone else may have pulled.

## When something goes wrong

- Wrong commit: `git revert` (new commit) rather than rewriting.
- Lost commit: `git reflog` still has it; branch from it.
- Conflict: read both sides, keep the intent of both, rerun the tests. Do not
  take "ours" or "theirs" wholesale to make it go away.
- A hook fails: fix the cause and make a new commit.
