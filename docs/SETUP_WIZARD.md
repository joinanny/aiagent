# Setup wizard: status call and pairing link

The mobile app's setup wizard shows each step live. It needs one admin-only
call, and the installer needs a way to hand the app a pairing link right after
`aiagent enable`.

## GET /aiagent/api/setup/status

Admin token only. A user token gets 403. The route is not in `userRoutes`.
Read only: the call never installs, signs in or edits a workspace, and it
never returns a token, an auth file or an environment value.

Add `?fresh=1` to rebuild the answer now. The answer is kept for 5 seconds,
and a fresh read is allowed once per 5 seconds per identity, so a polling app
cannot make the server run the sign-in commands again and again.

```json
{
  "code": "SUCCESS",
  "details": {
    "server": {
      "version": "1.8.0",
      "os": "darwin",
      "osUsers": false,
      "tmux": true
    },
    "providers": [
      {
        "provider": "claude",
        "label": "Claude Code",
        "installed": true,
        "path": "/usr/local/bin/claude",
        "version": "2.1.318",
        "loggedIn": true,
        "email": "owner@example.com",
        "detail": ""
      },
      { "provider": "codex", "label": "Codex", "installed": false, "path": "", "version": "", "loggedIn": false, "email": "", "detail": "ยังไม่ได้ติดตั้ง CLI นี้บนเครื่อง" },
      { "provider": "agy", "label": "Gemini (Antigravity)", "installed": false, "path": "", "version": "", "loggedIn": false, "email": "", "detail": "ยังไม่ได้ติดตั้ง CLI นี้บนเครื่อง" }
    ],
    "workspaces": 2,
    "canStartSession": true,
    "next": "ready"
  }
}
```

Fields:

- `server.version` is the aiagent release. `server.os` is `runtime.GOOS`.
  `server.osUsers` is true when the service runs with `--os-users`.
- `server.tmux` is true when the tmux binary (`AIAGENT_TMUX`, default `tmux`)
  runs `-V` through the same runner the session spawner uses.
- `providers[].installed` is true only when the CLI's binary was found (the
  same lookup as `/aiagent/api/clis`). It is never read from the `detail` text.
- `providers[].loggedIn`, `email` and `detail` come from the same sign-in
  checks as `/aiagent/api/accounts`. The sign-in command runs only for an
  installed CLI. `detail` is a short Thai sentence, never raw CLI output.
- `workspaces` is the number of workspaces configured in `workspaces.json`.
- `canStartSession` is true when `server.tmux` is true, at least one provider
  is both installed and signed in, and `workspaces` is 1 or more.
- `next` is the first step still missing:
  - `install_cli`: no provider is installed.
  - `install_tmux`: a provider is installed but tmux is missing, so no session can start.
  - `login`: a provider is installed (and tmux works), but none is signed in.
  - `add_workspace`: no workspace is configured.
  - `ready`: nothing is missing.

A client must treat a `next` value it does not know as "not ready" and show `canStartSession`.
The QR printed by `enable --pair` is drawn black on white by the program on a terminal, so a dark
theme does not invert it; into a pipe or file it has no escape codes.

## `aiagent enable --pair <origin>`

```sh
aiagent enable --pair https://<your-public-url>
```

This turns the service on and prints the token once, as before. Then, if the
service answers on `--listen` (default `127.0.0.1:8890`), it asks the service
for a pairing link using the new token. It prints:

- the `aiagent://pair?c=…&u=…` link,
- a QR code drawn with terminal block characters,
- the expiry time.

The link is a one-use secret valid for 10 minutes. It goes to stdout only:
never to the log, never to a file. The token never appears in an error message.

If the service is not running, `enable` still succeeds and exits 0. It prints
why no link was made. Start the service, then run:

```sh
aiagent serve
aiagent pair --origin https://<your-public-url>
```

`aiagent pair` reads the admin token from `$AIAGENT_TOKEN`. Use
`--token-env NAME` to read it from another variable.

The `origin` is the https address that the phone reaches this server at. A
loopback `http` origin is accepted for local tests.

## Tests

- `internal/world/setup_test.go`: the response shape, the four `next` cases,
  `installed` never read from the detail text, the admin-only route, the
  5-second cache and the `?fresh=1` limit.
- `cmd/aiagent/pair_test.go`: the link and QR are printed, the link and token
  are not logged, the service being down is not an error, and a refused pairing
  does not show the token.
