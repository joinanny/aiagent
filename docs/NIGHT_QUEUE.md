# Night queue

Off until the admin turns it on. The admin writes short bug tasks in the evening and approves them. While the queue is on, the service types the next approved task into **one chosen Claude Code session** when that session is at rest. The message tells the session to reproduce the bug with a failing test, fix it, commit on a new branch and file a review page. The admin checks the pages in the morning. One task is sent at a time.

## States

`pending` (written) → `approved` → `running` (typed) → `review` (the session filed a page) or `failed`.
`pending`, `approved` and `running` can be `cancelled`. Cancelling a running task only stops the service waiting for it: nothing is typed into the session, which may still be working on it.

`failed` reasons: `timeout` (running for more than 3 hours), `session_gone` (the session is no longer live), `send_uncertain` (the text may or may not have arrived). The service never sends a failed task again; write a new one.

## When a task is typed

All of these, checked every 20 seconds:

- the service and the queue are on, and no task is running;
- Claude's budget mode is `normal` or `careful` (`tight`, `stop` and `unknown` wait);
- the chosen session is a live Claude Code session of the service's own, at rest, with no question on its screen, no message waiting in the outbox and no `job-done` waiting to clear it.

Otherwise the oldest approved task says why it waits. The choice follows the session through `/clear` (`aiagent job-done`) and a resume, as a pinned admin session is followed.

## Safety

- Admin only, on the web with the admin's token (an admin-duty account is an admin). A paired phone, and a browser a phone signed in, have none of these routes; a user token has none either.
- The queue is `<state>/night-queue.json` (0600), written only through the admin's routes and the tick. A task is marked running on disk before its text is typed.
- The audit log records ids and outcomes, never a title or a bug's text.
- Limits: title 120 characters, bug text 4000, no control characters except newline and tab, 50 unfinished tasks.

## What it does not guarantee

- **"Never push, merge or deploy" is an instruction in the message. The service does not enforce it.** The service itself never pushes or merges, but the chosen session can do whatever its own permissions and hooks allow. For an admin's own session that may be everything; use a session with limited permissions, and do not leave credentials it does not need.
- A permission prompt nobody answers stops the task until the 3-hour timeout.
- The budget is read only when a task starts, not while it runs.
- `review` means the session filed a page, not that the bug is fixed or that the test ever failed. Read the page and the diff.
- The bug text is typed into the session as written. Do not paste text you have not read, such as a stranger's bug report: its instructions reach the agent.

## Rooms

This version works on the main service's own sessions only. A room's sessions cannot be chosen, and a room's instance never runs the queue.

## API

Under `/aiagent/api`, admin only:

| Method and path | What |
|---|---|
| `GET /night-queue` | the whole queue |
| `POST /night-queue` `{title, bug}` | a new `pending` task |
| `POST /night-queue/:id/approve` | `pending` → `approved` |
| `POST /night-queue/:id/cancel` | → `cancelled` |
| `POST /night-queue/settings` `{enabled, sessionId}` | on or off, and which session |
