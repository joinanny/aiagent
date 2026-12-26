# AI Agent World context standard

The rules this product follows so that agents spend tokens well. They hold for
Claude Code, Codex and Antigravity alike. Two shipped skills carry the working
detail for agents: `lean-work` (what to read, how to delegate, when to clear)
and `right-model` (which model tier for which work). This page is the standard
behind them, for admins and for anyone changing the product.

Why it matters: everything in a session's context is sent again on every turn,
and a subagent starts with none of it. Cost is what gets read, how often, by
how many agents, on which model.

## 1. The always-loaded rules file

`CLAUDE.md`, `AGENTS.md` and `GEMINI.md` (and a room's base rules) are loaded
into every session and paid for on every turn.

- **Budget: at most 150 lines / about 8 KB** per file, base rules included.
- It holds only **binding rules** (what must or must not be done in every
  task), **where things are**, and the **build and test commands**.
- Everything else is a **pointer**: one line naming a skill or a doc.
- No procedures, no history, no examples longer than a line, no copies of
  text that lives elsewhere.
- One source for all three CLIs: `AGENTS.md` and `GEMINI.md` carry the same
  rules as `CLAUDE.md` (in a room they are generated or linked, not edited
  apart).

## 2. Skills

A skill is a procedure for one kind of task, read **on demand**.

- The skills index (name + description of every skill) is loaded everywhere,
  so a **description is at most 300 characters** and says when to read the
  skill, not what is in it.
- The body is short too (aim for under 100 lines); long reference material
  goes in a file next to `SKILL.md` that the skill points to.
- Generic and CLI-neutral unless it is about one CLI. No invented flags or
  model ids: name the tier and point to the model list in aiagent.
- Shipped skills live in `packaging/skills/`; a host's own in
  `~/.claude/skills`. Rooms get them through the room share.
- Shipped list. Context: `lean-work`, `right-model`, `token-budget`, `send-review`, `pm-base`.
  Software work: `tdd-loop`, `diagnose-bug`, `self-review`, `security-check`,
  `safe-git`, `check-frontend`, `receiving-review`, `finish-branch`,
  `frontend-design`, `ux-ui`. Flow: `choose-flow`, `create-art-assets`. `tdd-loop` and `diagnose-bug` are adapted from
  mattpocock/skills (MIT), `receiving-review` and `finish-branch` from
  obra/superpowers (MIT), `frontend-design` from anthropics/skills
  (Apache-2.0); their folder keeps a `NOTICE` with the license and
  source. The others are written for this product.
- A skill is copied into `packaging/skills` only if its license allows
  redistribution (MIT, Apache-2.0, BSD, CC-BY) and its `NOTICE` stays with it.
  Unclear or source-available licenses (check each skill folder's own LICENSE): write an
  original skill instead. Never ship a bundled script that installs from the
  network. Names must not collide with skills in rooms (`diagram-design`,
  `find-skills`, `oil-ui`, `example-assistant-*`).

## 3. Memory

Memory is for **facts that outlive a task**: a path, a command, a decision, a
preference of the owner.

- One fact per note, **dated**, with the reason when it is a decision.
- Delete a note when it stops being true. Memory is not a log.
- What belongs to one piece of work goes in the state file (below), not here.
- Never a secret, a token or a person's private data.

## 4. `HANDOFF.md`, then clear

A room's main session is long-lived; its context must not be.

- When a task is done and reported, write what must survive to `HANDOFF.md`
  in the work folder: goal, what is done, what is next, files touched, what
  failed and why.
- Then **clear the context** before the next task. Start the next one from
  `HANDOFF.md` and memory, not by scrolling back.
- Never clear mid-task or while a question is waiting for an answer.
- Before a long wait, do the same: an idle prompt cache expires and the next
  turn pays for the whole context at full price.

### Ending a job without the web or the app: `/done`

`/done` is a slash command shipped to every room (`packaging/commands/done.md`,
copied by `room-share.py` to `ROOM/commands`, linked by `agent-loop.sh` into
`~/.claude/commands` and `~/.codex/prompts`). It tells the agent to write
`HANDOFF.md`, file the review if there is code (`send-review`), then run
`aiagent job-done` and end its turn. `job-done` first writes the id of the
session about to be cleared, and the resume command, into a marked block of
`HANDOFF.md`, then leaves a marker in the room's spool
(`~/work/.aiagent/in/<id>.jobdone`). The room's own service reads it and, when
the session is **at rest** (no turn running, no question on screen, nothing in
the outbox) and is a Claude Code session in a pane it types into, types
`/clear`; the model then goes back to the default by the existing return
(section 5: a cleared context is a finished point), audited
(`aiagent.jobDone`, `aiagent.modelRevert`) and shown as the `modelRevert`
notice. A marker is honoured once and not after 10 minutes. It is **not** a
Stop hook: that fires every turn.

- Claude Code (room, pane of ours): `/clear`, then `/model <default>` if the
  model ranks above the default. Terminal or VS Code session: not typed into;
  only the model return is recorded for the next start.
- Codex and Antigravity: aiagent can type no command that clears them, so only
  "next start" is possible: the model returns to the default then, the
  context stays until a new session is started.

**Resuming after `/clear`** (measured on Claude Code 2.1.334, example-aiagent-host):
`/clear` creates a new, empty session id at once and keeps the old one on
disk; the new transcript records `derived-from` the old id (`via: clear`).
`claude --resume <old id>` brings the whole old conversation back (it
remembered a word told before the clear); `claude --continue`, which the room
loop uses, picks the new **empty** session (it answered UNKNOWN). So:

- `HANDOFF.md` carries the old id and `claude --resume <id>` (Codex:
  `codex resume <id>`) in a `Resume` block, for when the full conversation is
  wanted. The web's "resume" of a finished session already resumes by id.
- Normally the new session starts from `HANDOFF.md`, not from the old context:
  a `SessionStart` hook (`handoff-note`, source `startup` or `clear`) adds one
  line to the new session telling it a `HANDOFF.md` (in the work folder or
  `~/work`, under 7 days old) is there and must be read first. A resumed
  session is not told. Codex and Antigravity: `resume --last` / `--continue`
  continue the same conversation (nothing was cleared), and the rules text
  above is what tells them to read `HANDOFF.md`; they have no startup hook
  wired here.

## 5. Model tiers

Three tiers per CLI. The admin sets them in settings ("Model tiers"); `GET
/models` returns them as `tiers` (`top`, `mid`, `small` per provider).

| Tier | For | Seeded |
|---|---|---|
| mid | a session's default: ordinary work | Claude Sonnet 5.5, `gpt-6.1-terra`, `gemini-4-hydrogen-medium` |
| top | architecture, hard debugging, security review | Claude Opus 5.5; Codex and Antigravity: not set until the admin picks |
| small | subagents and mechanical work | Claude Haiku 5.5; Codex and Antigravity: not set until the admin picks |

- A session starts on mid. A person raises it (web or app model picker, or in
  the CLI) for hard work; an agent asks, it does not raise itself.
- **Return to the default.** A session whose model ranks above its default
  goes back at exactly two points: its **context is cleared**, or it **hands
  work in for review** (`aiagent review`). There is **no timer**; a session
  left alone keeps its model. It is only ever lowered, never raised, never
  while working or waiting for an answer, and a model no tier names is left
  alone.
- The return is typed into a Claude Code session the service can type into
  (`/model <default>`). Codex, Antigravity and a session in a terminal cannot
  be changed while running: they are told, and start on the default next time.
- Each return is audited (`aiagent.modelRevert`) and shown on the session:
  "ปรับ model กลับเป็นค่าเริ่มต้น (X → Y)" (`modelRevert` on the session in
  the API: `from`, `to`, `at`, `applied` = `now` | `nextStart`).

### Context cap

A session on a model with a large window grows until it fills it, and every
turn re-reads the whole conversation. The admin can set a **context cap**
(settings, "Model tiers": no limit, 200K, 300K, 400K or 600K tokens; `POST
/policy/tiers`, field `claudeCompactWindow`, 0 = off, 100000 to 1000000).
While it is on, every Claude Code session aiagent starts gets
`CLAUDE_CODE_AUTO_COMPACT_WINDOW=<tokens>` (rooms read it from
`/run/aiagent-room/compact-window` at each start), so Claude Code compacts the
conversation itself at that size. It applies when a session starts or
restarts. Codex and Antigravity have no such setting and are not changed. The
cap is a backstop: the rule is still to write `HANDOFF.md` and clear when a
job ends (section 4).

### Token budget feed

The world service writes `/run/aiagent-room/quota.json` (world-readable, numbers
only) every minute: per CLI, `fiveHour` and `sevenDay` (`usedPercent`,
`resetsAt`), `observedAt`, and `budget` (`paceSevenDay`, `ahead`, `mode`).
`mode` is one rule (`budgetMode` in `internal/world/quotafeed.go`): `stop` at
5h or 7d use >= 95; `tight` at 5h >= 85, 7d >= 88 or 7d use ahead of the clock
by >= 20 points; `careful` at 5h >= 70, 7d >= 75 or ahead >= 10; else
`normal`; `unknown` when the reading is older than 30 minutes. The skill
`token-budget` says what an agent does in each mode.

## 6. Subagents

- Do it yourself under about five tool calls; delegate work whose output is
  large and whose answer is small.
- **Brief:** the files and lines, what is known and ruled out, one goal, what
  "done" looks like, what to return. Name the **model** explicitly (small by
  default) and give only the tools the job needs.
- **Report cap:** say the length in the brief. Default: under 150 words for a
  check or a search, under 300 for a piece of work; paths and line numbers,
  not pasted code.
- Two to four at once is the useful range.

## 7. How an admin measures

- **Rules file size:** `wc -lc` on each room's `CLAUDE.md` (and the base
  rules it includes) against the budget in section 1.
- **A session's context:** `/context` in Claude Code (the equivalent status
  command in Codex or Antigravity) shows what fills it: rules, skills index,
  memory, tools, conversation. Look after a fresh start: that is the fixed
  cost of every turn.
- **Spend:** the usage ledger (dashboard, by session, room and model) shows
  tokens per model. Top-model tokens outside hard tasks, or a session whose
  input grows turn after turn, are the two things to look for.
- **Returns:** `aiagent.modelRevert` records in the audit log, and the notice
  on each session.

Review these when a rules file is edited, a skill is added, or the ledger
shows a room spending more for the same work.

## 8. Hooks: controls that do not depend on the model remembering

A rule in a rules file is followed when the model remembers it. A hook is a
script the CLI itself runs before a tool call, so it holds either way. The
shared scripts (`packaging/hooks/`, stdlib Python 3, no logging of values):

- `trim-output`: a shell command's output goes to a file under the room's work
  dir (`~/ai-work/.tool-output/`, kept two days); the model gets the last 120
  lines (`AIAGENT_TRIM_LINES`), the lines matching `FAIL|ERROR|panic`, and
  `[trimmed N lines — full output in <file>]`. The command's exit status is
  kept; a command with `exit`/`exec` or run in the background is left alone.
- `guard-secrets`: blocks reading, printing or writing `.env`, `~/.ssh`,
  `~/.config/aiagent/env`, `*.pem` and other key/sign-in files, `*token*`
  files (not source files, except for external rooms), environment dumps, and
  secret values going into git (`git add -A` with one in the tree, a staged
  one, a Write or shell write of one into a tracked file). Writes are judged
  too: Write, Edit, MultiEdit and shell redirects/`tee`/`sed -i`/`cp` may not
  create or change those credential files (also `.npmrc`, `.pypirc`), and a
  secret-looking value (a known key format, or `key=value` with a long mixed
  value) may not go into a file git tracks or could track; when git cannot
  say, it is blocked. External rooms also refuse it in an ignored file or
  outside git, with shorter values. It fails closed and says only the
  category. For an `external` room (listed in `hooks/external.list`) it is
  stricter: any token file, `.env.example`, `/etc/aiagent`.
- `guard-danger`: blocks a shell command that takes the machine down or wipes
  it: power (`reboot`, `shutdown`, `halt`, `poweroff`, `init 0/6`,
  `systemctl reboot/poweroff/halt`), a recursive `rm`, `chmod` or `chown` of
  `/`, the home folder or a top-level system folder, `mkfs`, `wipefs`, `dd` or
  a redirect onto a disk device, a forced `git push` (`--force-with-lease` is
  allowed) and a fork bomb; also inside `sudo`, `env`, `timeout`, `xargs`,
  `sh -c`, `eval`, `$(...)` and `ssh`. It judges the commands that would run,
  not words in a string or a commit message. It fails closed. It is a guard
  against a mistake, not a sandbox: a command hidden in a script file or
  built from variables is not seen.

- `format-after-edit` (PostToolUse of Edit/Write/MultiEdit; Codex
  `apply_patch`; agy file tools): runs the edited file's own formatter only if
  it is already installed (gofmt, ruff or black, shfmt, and prettier from the
  project's own `node_modules/.bin`), on that one file, 5 s cap, silent, never
  installs anything, never fails a turn.
- `handoff-note` (SessionStart `startup|clear`, Claude Code): see section 4.

`room-share.py` copies them root-owned, `0755`, to `ROOM/hooks/` (source
`/usr/local/lib/aiagent/hooks`, installed by `install.sh`); a room runs them and
cannot change them. A hook only adds a block or trims: the admin's rules and
the room's permission settings still apply on top.

| control | Claude Code | Codex 0.175 | Antigravity (agy 1.5) |
|---|---|---|---|
| block secret reads/writes | `hooks.PreToolUse` in `--settings` (exit 2) | `-c hooks.PreToolUse=[...]` + `--dangerously-bypass-hook-trust` (exit 2) | `~/.gemini/config/hooks.json` `PreToolUse` (`{"decision":"deny"}`) |
| block power, wipe and forced-push commands | the same `PreToolUse`, matcher `Bash` (exit 2) | the same `-c hooks.PreToolUse` (exit 2; not run live) | `PreToolUse` on `run_command` (`{"decision":"deny"}`; not run live) |
| trim long shell output | PreToolUse `updatedInput` (verified live) | not available: PreToolUse can block, not rewrite (verified: the rewrite fails) | `PreToolUse` `overwrite` of `CommandLine` (per its docs; not run live) |
| format after an edit | `hooks.PostToolUse` `Edit\|Write\|MultiEdit` | `-c hooks.PostToolUse=[...]` matcher `apply_patch\|Edit\|Write` (wired; the patch-path shape was not run live) | `hooks.json` `PostToolUse` on `write_to_file`, `replace_file_content`, `multi_replace_file_content` (per its docs; not run live) |
| note the HANDOFF.md at start | `hooks.SessionStart` `startup\|clear` | not wired (rules text only) | not wired (rules text only) |
| end a job (`/done`) | `/done` in `~/.claude/commands`, then the service types `/clear` | `/done` as a prompt in `~/.codex/prompts` (`/prompts:done`); no clear: next start only | no verified command folder: rules text only; next start only |
| deny rules, no push/curl | `permissions.deny` in `settings.json` | sandbox + `approval_policy` | `--sandbox` |
| rules text (same wording) | `CLAUDE.md` + `--append-system-prompt-file` | `developer_instructions` | `GEMINI.md` |

Where a control is "not available", only the rules text in `room-base.md`
holds ("send long output to a file and read the tail"). Notes: Claude Code
keeps only the last `--settings`, so aiagent merges the hooks into the one it
passes; Codex runs a `-c` hook only with `--dangerously-bypass-hook-trust`
(there is nobody to review a hook in a room), and that flag also lets a hook in
a project folder the room opens run; agy has no flag for hooks, so the file sits
in the room user's own home, where the agent could edit it.

### Merged branches

The forge deletes the source branch itself: GitHub repository setting
"Automatically delete head branches"; GitLab "Delete source branch when merge
request is accepted" (merge request setting, or project default). That is the
first line, and the only one for a branch nobody here has seen.

The service adds a safe local part, **off by default**, behind the admin's
`deleteMergedBranches` in `policy.json` (or `POST /policy/delete-merged-branches
{"enabled":true}`; there is no screen for it; a room's instance follows the
host's switch). When a review's branch (`code.repo` + `code.branch`) is proven
merged, it removes the room's local worktree and branch and, only if the forge
API allows it with a vault token that fits the repo (the room's own vault in a
room, the admin's otherwise), deletes the remote source branch. Proof: the
forge says the MR/PR is merged and the remote tip is exactly the merged sha, or
the tip is already contained in the default branch. Never `main`, `master`,
`develop`, `release/*`, the default branch; never a branch with commits pushed
after the merge; never forced (a dirty worktree, or one a live session works
in, stays; the remote is deleted through the forge API, never `git push
--delete`); no token means no remote call; every step and every refusal is
audited (`aiagent.branchCleanup`).

## 9. What each CLI gets

Audited for v1.31.0 against `internal/world/sessions_spawn.go`,
`internal/world/userrules.go`, `packaging/room-share.py` and
`packaging/agent-loop.sh`. "Room" is a user token's own room; "root" is the
admin's own session.

| | Claude Code | Codex | Antigravity |
|---|---|---|---|
| Always-loaded rules, room | room rules file via `--append-system-prompt-file`, plus `~/.claude/CLAUDE.md` linked to the shared base (rules, skills index, memory index) | room rules, then the shared `AGENTS.md`, as `developer_instructions` (cut at 12 KB, tail first) | `~/.gemini/GEMINI.md` written by `agent-loop.sh` from the room rules and the shared text, rewritten when skills change |
| Always-loaded rules, root | the host's own `~/.claude/CLAUDE.md` | the host's own `~/.codex/AGENTS.md` | the host's own `~/.gemini/GEMINI.md` |
| Skills index | native, from `~/.claude/skills` (shipped skills are copied in by `install-skills.sh`, shared to rooms by `room-share.py`) | a list of path and description inside the shared text; the agent reads the file | the same list, inside GEMINI.md |
| Skills index, root | native | none from aiagent | none from aiagent |
| Agents (subagent definitions `finder`, `runner`) | `~/.claude/agents`, shared to rooms | none: Codex has no shipped definitions | none |
| Model tiers | mid is the default; top and small seeded | mid seeded; top and small set by the admin | mid seeded; top and small set by the admin |
| Subagent default model | small tier through `CLAUDE_CODE_SUBAGENT_MODEL`, set at each start of every Claude session aiagent starts (rooms, shared mode, admin, resume), not forced; with the admin's sub-agent cap on, the cap with `CLAUDE_CODE_SUBAGENT_MODEL_FORCE=1` (every subagent runs exactly the cap: a ceiling and a floor), applied when a session (re)starts | not set: the brief names it (section 6) | not set: the brief names it |
| Memory | shared notes marked `share: rooms` are indexed in the shared text; the CLI's own memory stays its own | the same index, inside the shared text | the same index, inside GEMINI.md |
| Hooks | added in v1.31.0 by the hooks work (`packaging/hooks`); see its docs | see the hooks docs | see the hooks docs |

Gaps left open, and why:

- **Agent definitions for Codex and Antigravity.** Their CLIs have no shared
  folder of subagent definitions that aiagent can fill; the brief of a
  subagent carries the same content instead (section 6).
- **Subagent default model for Codex and Antigravity.** Neither CLI has a
  setting like `CLAUDE_CODE_SUBAGENT_MODEL` we can rely on; model tiers apply
  to the session only.
- **Skills index at root for Codex and Antigravity.** Root runs on the host's
  own files; writing into them would change a person's own setup. The skills
  are in `~/.claude/skills`, and `AGENTS.md` can point to them (admin's choice).
- **Top and small tiers for Codex and Antigravity** stay unset until the admin
  picks a model; aiagent does not guess a model id.
- **Antigravity first-run wizard (v1.32.7).** A new account's first `agy` start
  shows a colour-scheme step and then Google's data-collection page; nobody
  answers it in a room, and aiagent refuses to type into a question. The
  launcher (`packaging/agent-box.sh`, `agy_seed`) writes `"colorScheme": "dark"`
  into `~/.gemini/antigravity-cli/settings.json` only when that key is absent,
  keeping every other key. The data-collection choice is the Google account's
  own (stored by Google, not in a local file), so aiagent never turns it on and
  cannot answer it ahead of time: the privacy-safe answer is opt-out
  (uncheck the box, then Done). The user can change it later in `/config`.
  Admins: no aiagent setting opts anyone into data collection.
- **Codex cut at 12 KB.** The rules go in argv, so the shared text is cut at its
  end; the cut text names the full file.
