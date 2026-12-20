# SOW: <title>

Scope of Work for MAJOR work (a new product area or a redesign: the first digit
of x.y.z). Design it in another session or with the owner, fill this in, then
hand it to the PM (web: PM view, "Send a SOW to the PM"; or drop it as `SOW.md`
in the PM state folder, or give its path in the PM brief). The PM keeps it as
the single source and derives `PLAN.md` sprints from it. Keep it short: under
about 120 lines. Delete this paragraph.

## Goal

One or two sentences: what changes for the owner or the user, and why now.

## Scope

- In: what is built.
- Out: what is not, so nobody builds it by accident.

## Definition of done

Checks the owner can run or see, one per line (a command, a screen, a number).

## Sprints and jobs

Each sprint ends in something the owner can see (a demo). Jobs are in
dependency order; `needs` names the jobs that must be done first.

| Sprint | Job | Needs | Suggested worker | Done when |
|---|---|---|---|---|
| 1 | J1 data model and API | | Codex (API, tests) | tests pass |
| 1 | J2 screen | J1 | Claude (UI, review) | demo works |
| 2 | J3 ... | J2 | any | ... |

Worker types: Claude Code, Codex, Antigravity, or a subagent of the one that
owns the job. The PM may change the suggestion by capability and quota.

## Risks

- What could go wrong, and what we do about it.

## Decisions needed

- Questions only the owner can answer, with the options and a recommendation.
