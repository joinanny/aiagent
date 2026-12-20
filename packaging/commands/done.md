---
description: End this job - write HANDOFF.md, file the review, then let the service clear the session
---

The job is finished. Do these in order and do not start any new work.

1. Write `HANDOFF.md` in the work folder: the goal, what is done, what is next, the files touched, and what failed and why. Keep it short.
2. If there is code to check, file the review as the `send-review` skill says (`aiagent review ...`). Skip this step when nothing changed.
3. Run `aiagent job-done`. It also writes this session's id and the `claude --resume <id>` line into `HANDOFF.md`.
4. End your turn with one line saying the job is done. Do not run another tool after that.

When this session is at rest, the service clears the context and returns the model to the default. Never type `/clear` or `/model` yourself, and never run `aiagent job-done` while a question to the user is still open.
