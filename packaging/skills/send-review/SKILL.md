---
name: send-review
description: How to hand finished work to the person for checking. Read when work is committed and tested and you are about to report it done, when you are asked for a review page, and before you file a second page for work already in review.
---

# Send work to review

Work is handed in one way only: an HTML page filed with `aiagent review`.
Never as a Claude artifact, a paste into the chat, or another tool's document:
the person checks pages in the Review view, and only a filed page gets the
pass / needs-fix answer sent back to your session.

## When to file

- The work is committed in its checkout, and the tests have been run.
- The version is bumped and the changelog written, when the repo has them.
- Not for a question, a plan or half-done work: ask in the chat instead.

## The command

    aiagent review --title "<short title>" --summary "<one line>" --repo <checkout> page.html

- `--repo` is the checkout the page is about. The review records its branch
  and last commit, and the reviewer sees the whole diff from where the branch
  left `develop` (or the default branch) in a Code changes tab. One page per
  repo: work in two repos is two pages.
- Wait for `filed review r…`. If it says the room's service has not picked the
  page up yet, do not file it again and do not touch `~/work/.aiagent/`.
- Filing a review also returns the session to its default model.

## What the page holds

One `<h2>` (or an element with `data-item="…"`) per thing to judge; aiagent
puts the pass / needs-fix buttons under each and saves the verdicts itself.

- Core sections first. Start each heading with its tier in the person's
  language (Thai: `[แกนหลัก]` core, `[ส่วนเสริม]` supporting), as `self-review`
  step 8 defines them, so the person reads the core ones closely and can skim
  the rest. A core section also says what breaks if it is wrong and which lines
  to read (file:line). Do not call a core change supporting to get it through
  faster.
- What changed and why, in a few lines per section.
- When step 7 of `self-review` left code that guards a case you could not show
  to be real, one section (Thai: "โค้ดกันเหนียว: ตัดหรือเก็บ") listing each: the
  case, how many lines, what happens without it, and what you recommend.
- How it was tested: the command and the end of its output.
- The version you bumped to, and how to undo the change.
- Do not embed fonts: review pages get the Mali font by default (your own `font-family` still wins; keep it for code only).
- Pictures as `data:` URLs. To enlarge one, open an overlay inside the page
  (`position:fixed; inset:0`, closed by ✕ and Esc), not the Fullscreen API.
- A script of yours reads a section's verdict from its bar's `data-verdict`
  or the buttons' `aria-pressed`, not from their style.
- Whenever you set a `background` (zebra rows, a cell, a badge, a code block), set the text `color` in the same rule. Text colour is inherited, so a light background under a dark page's light text is white on white. The frame repairs text under 4.5:1 contrast as a safety net; do not rely on it.

UTF-8 HTML, at most 3 MB, in `~/work` (or the work folder). No save, copy-result
or restore panels of your own, no secrets, no whole files.

## Build it cheaply

Write the page from what three commands print, not by reading the changed
files again:

    git -C <checkout> diff --stat <base>..HEAD
    git -C <checkout> log --oneline <base>..HEAD
    <the test command> 2>&1 | tail -15

The reviewer has the full diff in the Code changes tab; the page says what and
why, it does not repeat the code.

## A second round of the same work

Keep the page file. After a needs-fix answer or more changes, edit that file
(update the sections that changed, say what was fixed for each point asked)
and file it again with the same `--repo`.

A page filed from the same session for the same repo and branch replaces the
earlier ones that are still open or were answered needs-fix: the person
rechecks once, and the new page lists the earlier rounds and what they asked
to fix. So answer every carried point in the page.

- `--replaces <review-id>` (comma separated for several): also replace a page
  the rule above would not match, such as one filed from another session.
- `--new`: this page is separate work on the same branch; replace nothing.

## Then wait

The room's user checks it first; the admin sees the same page and answers
there. The answer is typed into this session. Do not push or merge yourself,
and do not start the next task as if it had passed.
