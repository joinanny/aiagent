---
name: right-model
description: Which model tier to use for which work on this machine (top, mid, small). Read before you delegate to a subagent or ask a read-only question (those go to the API key), when a task turns out harder than the session's model handles well, and when you are about to hand work in.
---

# Right model

Three tiers, the same for Claude Code, Codex and Antigravity. The ids behind
each tier are set by the admin and are in the model list in aiagent (settings,
"Model tiers"; `GET /models`, field `tiers`). Use those ids; do not guess one.
A tier the admin has not set for your CLI is empty: use the mid model there.

| Tier | Use it for |
|---|---|
| **mid** (the session default) | Ordinary work in the main session: features, fixes, tests, refactors, reviews of small changes, talking with the person. |
| **top** | Architecture and design across modules, debugging that has resisted two real attempts, security review, a plan that many later steps depend on. |
| **small** | Subagents and mechanical work: search, list, run a command and collect its output, rename, format, summarise a log, fill in a template. |

## When the work needs the top model

Decide by the work, not by how important it feels. Signs: the answer depends
on holding several modules in mind at once; two attempts on the mid model went
in circles; a mistake would be a security hole or would be expensive to undo.

Then, in this order:

1. **Delegate only the hard part to a top-model subagent.** Give it a narrow
   brief (the files, what is known, what is ruled out, what to return) and
   name the top model explicitly in the delegation. The main session stays on
   the mid model and keeps the conclusion, not the reading.
2. **If the whole conversation needs it, tell the person** and say why in one
   line: "this needs the top model: <reason>". They raise the session's model
   from the web or app model picker, or in the CLI. Do not raise your own
   session's model yourself.

## One-shot questions go to the API key, every time

The plan's quota (5 hours, 7 days) is what interactive sessions and subagents
spend. The admin also holds a separate monthly API credit that pays only for
one-shot `claude -p` jobs, and it is lost if it is not used. So before you
pick a tier for a piece of work, ask whether it is a question that one prompt
can answer without writing or running anything: look something up, read and
summarise, review a diff or a branch, compare two designs, audit a document,
check a plan. If it is, do not spend a turn or a subagent on it:

    aiagent research --dir DIR --prompt-file FILE [--model haiku|sonnet|opus] [--budget USD]

- Write the whole question in the prompt file so one run finishes it: the
  goal, the files or folders to read, what is already known or ruled out, and
  the exact form of the answer. There is no follow-up turn; a vague prompt
  wastes the run.
- Pick the model by the same table: `haiku` to look up, `sonnet` to review,
  `opus` for design, security or a hard diagnosis. A top-model answer paid by
  the credit is better than raising the session.
- It reads only (no edit, no shell). Read the result file it prints, not the
  whole input. Add `--no-web` for private code.
- `DIR` needs no setup: the job reads the workspace that holds it, or else the
  git repository it is in. Name the project folder, not the home folder.
- A room's session is refused (the command says so): use `finder` or `runner`,
  or ask the admin session to run the job. Caps and details: the
  `token-budget` skill and `docs/API_KEY_JOBS.md`.

## Subagents

- Every Claude Code session aiagent starts (rooms, shared mode, admin and
  resumed sessions) gets `CLAUDE_CODE_SUBAGENT_MODEL` set to the small model,
  so a subagent runs on it unless the call says otherwise. This is enforced by
  the launcher, not left to you.
- The admin may also set a **sub-agent cap** (for example `sonnet`). While it
  is on, the same variable holds the cap and `CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1`
  is set: every subagent runs exactly the cap model, and a `model:` on the call
  does not change that (a call that asks for haiku also gets the cap). The cap
  is a ceiling and a floor. It applies when the session starts or restarts.
- Two agents are shared with every room, both on the small model: `finder`
  (search and read only) and `runner` (run a test, build or command and report
  the tail). Use them by name (`subagent_type`) for that work.
- A raised model is your explicit choice: pass `model:` on the Agent call, and
  only for a stated reason (it must design, judge or debug, not just collect).
- If the small model fails a task, retry once on the mid model. Do not go
  straight to the top.
- One top-model subagent at a time is nearly always enough.
- In aiagent each helper shows the model it really ran on and its tokens.

## Drop back after done

The top model is for the hard part only.

- A raised session goes back to its default when its task is really finished:
  when the context is cleared, or when the work is handed in for review
  (`aiagent review`). AI Agent World does this itself and notes it on the
  session ("model returned to the default (X → Y)"). No timer lowers a model.
- Where a running model cannot be changed from outside (Codex, Antigravity, a
  session in a terminal), the default applies from the next start. If you are
  such a session and the hard part is over, say so, so the person can switch.
- So: finish, hand in, write the state file, clear (see the `lean-work`
  skill). Do not keep a session on the top model "in case".
- A top-model subagent ends with its task; nothing to undo.

## Do not

- Spend a session turn or a subagent on a read-only question that one
  `aiagent research` run can answer.
- Use the top model to read, search or run tests.
- Ask for the top model before trying, unless the task is plainly one of the
  three in the table.
- Invent a model id or a flag. If the tier you need is not set, say so.
