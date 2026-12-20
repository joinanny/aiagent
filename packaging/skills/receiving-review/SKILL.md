---
name: receiving-review
description: How to take review notes from the owner or another reviewer. Read when review notes come back on your work, before you change anything, and when a note is unclear or looks wrong.
---

# Receiving review

Source and license: see NOTICE. Pairs with `send-review` (how you hand work in).

Review is a technical check, not a social act. Verify before you agree.

## Steps

1. **Read** all the notes first, without reacting.
2. **Understand.** Say each note back in your own words. If any note is unclear,
   stop and ask about it before you change anything: notes are often linked, and
   half an understanding gives a wrong fix.
3. **Verify** against the code: is the note true for this codebase? Would the fix
   break something? Is there a reason the code is as it is?
4. **Answer** with a plain fact ("fixed in file X", "not changed, because Y") or a
   reasoned push-back.
5. **Fix one note at a time.** Test after each. Then check nothing else broke.

## Order of work

Blocking problems first (breakage, security), then simple fixes, then bigger
refactors.

## Do not

- Do not write "you are absolutely right", "great point" or other praise. Say what
  you will change, or just change it. The fix shows you heard.
- Do not apply a note you cannot check. Say: "I cannot verify this without X.
  Should I look into it, ask, or go ahead?"
- Do not apply a note that conflicts with an earlier decision of the owner. Stop
  and raise it first.
- Do not add a feature just because a reviewer wants it "done properly". Search
  for real use first. Unused: offer to remove it. Used: do it properly.

## When the note is wrong

Push back with technical reasons: it breaks existing behavior, the reviewer
lacks context, the stack does not work that way, or it adds something nobody
uses. Cite the test or the code. If you pushed back and were wrong, say so in
one short line and fix it; no long apology.

## When you are done

Run the tests, commit, and hand in again with `send-review`. List each note with
its result: fixed, declined (why), or open question.
