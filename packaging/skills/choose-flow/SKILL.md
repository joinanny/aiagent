---
name: choose-flow
description: Pick the way of working from what must be delivered, so a small task never gets a plan or a sprint. Read before you start a task, when an order arrives, and when a task grows beyond what you first thought.
---

# Choose the flow

Look at the size of the release first, then at what must be delivered, and take
the lightest flow that can finish it. This holds for Claude Code, Codex and
Antigravity alike.

## By size of the release (x.y.z)

| Size | How the work flows |
|---|---|
| MAJOR (first digit: a new product area, a redesign) | Designed elsewhere (another session or the owner) into a SOW (scope of work, `docs/SOW_TEMPLATE.md`). Hand the SOW to the PM; the PM splits it into jobs for separate Claude, Codex and Antigravity sessions and subagents (`pm-base`). |
| MINOR (second digit: a feature) and fixes (third) | Straight to the session that owns it. No PM, no plan. |

If a minor or a fix grows past what one session can hold, say so and ask for a
SOW; do not start a plan on your own.

## By what must be delivered

| What must be delivered | Flow |
|---|---|
| One self-contained task (fix a button, find why tokens are high, make one icon) | Do it directly. It ends when the symptom is gone or the answer is verified. |
| Something that needs the owner's choice (a design, 3 options) | Make the options, ask the owner, then build only the chosen one. |
| Many items of one kind (30 icons) | Write a brief and make ONE sample. The owner approves it. Then send the batch to workers. Then check the combined result. |
| Several dependent deliverables (a feature from data to the iOS screen) | Ask the PM: master plan, then sprints, then jobs by dependency, then a demo per sprint. |

## Rules

- Choose the lightest flow that can finish the work.
- Say which flow and why, in one line, before you start. Example: "Flow: direct,
  one button, one file."
- Go to the PM only when there are several jobs that need an order, or a scope
  decision. Not for size alone.
- Never write a plan for a one-step task.
- A sample comes before a batch. A batch made from an unapproved sample is rework.
- Re-choose when the task grows: a direct fix that turns out to touch three
  layers becomes a PM job. Say so in one line and hand it over.
- When the flow ends, check the result against the ask, not against your own
  steps.

## Related

- `pm-base`: how the PM takes a SOW, plans and hands out jobs.
- `docs/SOW_TEMPLATE.md`: the SOW template (web PM view: "Download the SOW template").
- `create-art-assets`: the batch flow for pictures.
- `lean-work`: keep reads and reports short in every flow.
