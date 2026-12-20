# CLI errors that only the terminal shows

Claude Code writes "Not logged in" into its transcript, so the conversation
already shows it. Antigravity (agy) and Codex print their failures on the
terminal only (agy 1.5.27, 2026-12-10: `Individual quota reached. Please
upgrade your subscription ... Resets in 64h30m50s.  Error ID: ...`). Before
v1.32.9 the web showed "agent started it" and then "Idle, awaiting orders".

## How the service finds it

`internal/world/clierror_track.go`, on the existing sent tick (`sent.go`), no
new loop. For a message whose status is `started` it waits until the session
is idle. If the transcript holds an assistant turn after the message was typed,
nothing is read. Otherwise the pane (`capture-pane -p -J -S -120`) is captured,
cut to what is below the user's message, and `classifyCLIError` reads its last
25 non-empty lines. At most 4 captures per message; none while the agent works
or asks something. The same failure is kept once (by Error ID, else by kind and
text).

## API (all additive)

`GET /sessions/:id/messages` may carry an entry:

    {"role":"assistant","type":"cli_error","at":"...","text":"Antigravity could not answer: quota reached",
     "kind":"quota","cli":"agy","resetsAt":"2026-12-13T00:30:50Z","errorId":"f5beadc1-...-1"}

`role` is `assistant` so a client that does not know `type` shows `text` as an
agent line. `kind` is `quota | login | rate | network | model | error`; `cli` is
`claude | codex | agy`; `resetsAt` (UTC) and `errorId` are present only when the
CLI printed them.

`GET /snapshot` and `GET /sessions/:id`: `session.lastError` =
`{kind, cli, message, detail?, resetsAt?, errorId?, at}` while the latest
failure has not been followed by an assistant turn and its reset has not
passed. `message` is short English; `detail` is the CLI's own sentence with
secrets redacted and link queries removed.

`GET /sessions/:id/sent`: the refused message has `status: "failed"` and
`cliError: {kind, ...}` (and `error`, English). `GET /snapshot` `sent[]` carries
`errorKind` for it. Do not show "agent started it" for it.

## What the mobile app needs

- Render a conversation entry with `type == "cli_error"` as a red banner. Compose
  the words from `cli`, `kind` and `resetsAt` (and translate them); `text` is the
  fallback. Do not show `detail`/`text` as a trusted sentence.
- Show a red chip on the session row and header when `session.lastError` is set
  and the session is idle: `<CLI> · <kind> · resets in <h>` with the reset clock
  time in the device's zone.
- A message with `status: failed` and `cliError` reads "agent could not answer:
  <kind>", not "failed to send".
- Treat unknown `kind` values as `error`.

## Privacy

Only the CLI's own error sentence (max 200 characters) is kept, in
`clierrors.json` of the service's state folder (0600, 72 hours, 200 entries).
Secret shapes go through `Redact`, URLs lose their query and fragment, the raw
pane is never stored or served.

## Quota popover "Unknown"

Read from the code, not verified live: `packaging/ai-quota.py` runs each CLI's
own `/usage` as the user that runs the script (`HOME` of that user) and writes
the numbers into that home (`~/.claude/aiagent-usage/<account>.json` and the
shared `quota.json` feed). It therefore only has readings for the account
signed in under that user. A room user's own Claude, Codex or Antigravity
sign-in sits in that room user's home, where nothing runs the script, so the
room shows Unknown for it. Proposed fix, with no credentials read by the main
service: run the feeder as each room user (a per-room timer, the way the
room's own instance already runs as that user) and let the room's service serve
its own quota. The popover now explains Unknown ("No quota reading for this
account yet") instead of leaving it bare.
