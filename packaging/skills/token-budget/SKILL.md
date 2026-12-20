---
name: token-budget
description: How to keep the plan's tokens lasting through both the 5-hour and the 7-day window. Read before you delegate to a subagent, before you accept or start a big task, and when the person asks how much quota is left.
---

# Token budget

The plan has two windows, 5 hours and 7 days. Running out of either stops all
work, so spend so that both last. When the week is running ahead of the clock,
work is scaled down before new work is handed out, not after the cut-off.

## Read the budget

`/run/aiagent-room/quota.json` (the server writes it every minute; numbers
only). One entry per CLI that has data: `claude`, `codex`, `agy`. Use the entry
for the CLI you run as.

```
{"claude": {"fiveHour": {"usedPercent": 40, "resetsAt": "..."},
            "sevenDay": {"usedPercent": 75, "resetsAt": "..."},
            "observedAt": "...",
            "budget": {"paceSevenDay": 50, "ahead": 25, "mode": "tight"}}}
```

`paceSevenDay` is how much of the week has passed; `ahead` is the 7-day use
minus that (negative is good). Read `budget.mode`. If the file or your CLI's
entry is missing, say you cannot see the quota and act as `careful`.

Check before you delegate and before you accept a big task. Never spend quota
to measure quota: no `/usage` runs, no test prompts, no subagent to look it up.

## Cost classes

Use the classes from `lean-work` and `right-model`, not a guess of your own: a
subagent costs tens of thousands of tokens before it has done anything and
more as it works; a top-model turn costs several times a mid one; a full test
run costs its whole output. Prefer the cheapest class that does the job.

## Modes

**normal** - the usual rules (`lean-work`, `right-model`).

**careful** (also `unknown`, stale numbers) -
- No top-model subagents. At most 2 subagents at once.
- The small model for all mechanical work.
- Run only the affected package's tests until the final run.

**tight** -
- No subagents except `finder` and `runner` on the small model.
- No full-suite reruns.
- Finish the current step, write `HANDOFF.md`, then `/clear`.
- Say it plainly to the person: "quota is tight: <5h or 7d %> resets at
  <time>", and suggest what can wait.

**stop** -
- Do not start new work.
- Hand in what is half-done only if that is cheap; otherwise leave it in
  `HANDOFF.md`.
- Tell the person the reset time of the window that is full.

## When a task arrives

In `careful` or worse, estimate the task's cost class first. If it does not fit
the mode, say so and offer a smaller slice or a later start, instead of
starting it and stopping half way. A fresh `normal` still asks for lean work:
a window that is spent early leaves nothing for later in the week.

## Read-only research and review: use the key, not the plan

The admin stores API keys for research and review jobs (Accounts dialog, "API keys
for research and review jobs"; `docs/API_KEY_JOBS.md`). A job is a one-shot,
read-only `claude -p`, billed to the active key (with a daily and a per-job cap)
and not to the plan's 5-hour or 7-day window. So:

- Anything that only reads and answers (look something up, review a diff or a
  branch, compare two designs, audit a document, summarize a long file) goes to
  `aiagent research --dir DIR --prompt-file FILE [--model haiku|sonnet|opus]
  [--budget USD]`, not to a subagent and not to your own turn. It prints the job
  id, the result path and the cost; read the result file, not the whole input.
- Use it when the session is served by the admin service. A room's session is
  refused (the command says so): then use the small-model `finder` or `runner`
  subagent, or ask the admin to run it.
- It cannot write or run code; implementation, tests and edits stay with the
  session. Never paste a key anywhere; the command never needs one.
- The default model for jobs is the admin's setting; ask for `haiku` for lookups
  and `sonnet` for reviews. `opus` only when the person asks.

## Heavy sessions and context

- Before anyone types `/clear` (a person, the PM or a script): read the session's last reply. If it asks the person something (a question, numbered options, an approval), it is not done: leave it, and clear only after the answer. "Done" in the footer only means the turn ended.
- A long conversation is re-read every turn: cache reads dominate the week. When a
  task is handed in or done, write `HANDOFF.md` and `/clear` (`aiagent job-done`
  does both for you); do not carry a finished task's context into the next one.
- A session that has spent a big share of the week and is not on the small model
  goes to the small model for routine work (`/model haiku`), and back up only for
  a task that needs it (`right-model`). The admin may force this when the week
  runs ahead of the clock (`ahead` above about 15).
- The plans are separate pools per vendor (Claude, Codex, Antigravity/Gemini; the
  Antigravity Claude+GPT pool is a fourth). When one pool is `tight`, route read
  and routine work to the vendor with the most room (`agcmd dispatch`) instead of
  stopping, and never use a pool to measure itself.
