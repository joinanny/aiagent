---
name: lean-work
description: How to spend few tokens on this machine. Read before you spawn a subagent or hand work to another session, before you read a large file, log or test output, and when a session has grown long.
---

# Lean work

Every token in your context is sent again on each turn, and a subagent starts
with none of yours: it reads again whatever it needs. So the cost of a task is
mostly what gets read, how often, and by how many agents. These rules hold for
Claude Code, Codex and Antigravity alike.

## Before you delegate

Do it yourself when it is a lookup, one file, or under about five tool calls.
A subagent costs tens of thousands of tokens before it has done anything
useful, and you still have to read its report.

Delegate when the work is self-contained and its output is large but its
answer is small: running a test suite, reading logs, sweeping many files for
one fact, a build. Two to four agents at once is the useful range; more than
that and you spend the saving on reading their reports.

## The brief you give

A subagent knows only what you write. A vague brief makes it explore, and
exploring is the expensive part.

- Name the files, functions and line numbers. Paste a snippet when it is under
  about 50 lines instead of making the agent find it.
- Say what is already known and already ruled out.
- State one goal and what "done" looks like.
- Say what to return and how long: "the failing test names and the first error
  line of each, under 150 words", "paths and line numbers only".
- Give it the smallest model that can do the job. Mechanical work (search,
  list, run, collect) does not need the model you use for design.
- Give it only the tools the job needs.

## Reading

- Search first (`grep -n`, `rg`, a symbol lookup), then read the lines around
  the hit. Read a whole file only when you will change most of it.
- Never read the same file twice in one session. Note what you need the first
  time.
- Do not print a command's full output into your context. Send it to a file
  and look at the end or the failing part:
  `go test ./... > /tmp/t.log 2>&1; grep -E "^(--- FAIL|FAIL|ok)" /tmp/t.log | tail -20`
- For JSON, logs and diffs, ask for the field, the count or the `--stat`, not
  the body.
- Generated files, lockfiles, `node_modules`, build output and binaries are
  never worth reading.

## Writing

- Change with an edit, not by rewriting the file.
- Answer the person in a few lines: what changed, where, what you ran and its
  result. Do not paste code back that is already in the file.
- Do not restate the task, your plan or earlier results on every turn.

## Keeping a session small

The main session of a room is long-lived: it is not closed between tasks.
Subagents are the short-lived ones, opened for one task and gone after it.

- When a task is done and reported (its status is done), clear the main
  session's context (`/clear` in Claude Code; the command your CLI has for a
  fresh conversation in Codex or Antigravity) before the next task. The finished task's context is dead
  weight on every later turn.
- Before you clear, write what must survive into the state file in the work
  folder (`HANDOFF.md`: goal, what is done, what is next, files touched, what
  failed and why) and lasting facts (a path, a command, a decision) into the
  room's memory. Start the next task by reading those, not by scrolling back.
- Do not clear in the middle of a task or while waiting for an answer to a
  question you asked.
- A long pause empties the provider's prompt cache; the next turn then pays for
  the whole context at full price. Finish a step, write the state file and
  clear before a long wait.

## Memory and rules files

- The rules file loaded into every session (CLAUDE.md, AGENTS.md, GEMINI.md)
  holds only what every task needs: binding rules, where things are, the build
  and test commands. Keep it short; each line is paid for on every turn of
  every session.
- A procedure for one kind of task belongs in a skill, which is read only when
  that task comes up. A fact about one piece of work belongs in the state file.
- Memory is for what stays true across tasks. One fact per note, dated; delete
  a note when it stops being true.

## What does not save anything

- Asking a subagent to "summarise the codebase" for you: you pay for its
  reading and for the summary, and still read the files you change.
- Spawning an agent to check what one command would show.
- Re-running the full test suite after each small edit when one package's
  tests answer the question; run the full suite once before you hand in.
