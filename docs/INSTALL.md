# Install and configure

The [README](../README.md#quick-start) covers the quickest path: a prebuilt release
on one machine. This page has everything else, moved here unchanged from the
README so that the front page stays short.

## The whole thing, on a Linux server

One command, as root, on a fresh machine (Ubuntu or Fedora family, with
systemd). It installs what is missing, builds aiagent, sets up rooms, starts
the services and prints the admin token **once**:

```sh
git clone https://github.com/hotkhwan/aiagent.git
cd aiagent
sudo ./packaging/setup.sh                 # run it in your own terminal
```

| Option | What it does |
| --- | --- |
| `--site NAME` | name of the tmux session that holds the agents (default: the host name) |
| `--code DIR` | a folder of checkouts the Codex and Antigravity windows may read |
| `--listen ADDR:PORT` | where the web listens (default `127.0.0.1:8890`) |
| `--agy-sandbox` | Ubuntu: add the AppArmor profile Antigravity needs for its command sandbox |

What you have afterwards:

| Thing | Where |
| --- | --- |
| The web | `http://127.0.0.1:8890/aiagent` (put a TLS reverse proxy or a private network in front) |
| Agent CLIs | Claude Code, Codex and Antigravity (`agy`), in root's `~/.local/bin` |
| One tmux session | named after the site: a menu window, a `codex` window, an `agy` window |
| Work folders | `ai-work/codex` and `ai-work/agy`, each agent in its own |
| Services | `aiagent@root`, `aiagent-tmux@root`, `aiagent-agents@root`, and timers for quota, session list and shared rules |

Then:

1. Open the web, paste the admin token.
2. Sign root in to Claude (as root: `claude auth login`). Every room inherits
   this sign-in until its "use my own AI accounts" switch is on (see below).
3. **Accounts**: sign in to Codex and Google Antigravity; create a room for
   each line of work.

Codex and Antigravity run as unprivileged ids that see the system, the `--code`
folder read-only, their own work folder and their own sign-in, and nothing else
of root's. Google's Antigravity terms restrict third-party tools; read them
before letting other agents send it work.

After a restart of the machine everything comes back by itself: the tmux
session and its windows (each agent on its last conversation), the Claude
background sessions that were running, and the rooms.

## Download and verify a release

Everything below is on <https://github.com/hotkhwan/aiagent/releases/latest>
(`<ver>` is the release number without the `v`). Each release holds:

| File | What it is |
|---|---|
| `aiagent_<ver>_darwin_arm64.tar.gz`, `aiagent_<ver>_darwin_amd64.tar.gz` | macOS: `aiagent` and `agcmd` |
| `aiagent_<ver>_linux_amd64.tar.gz`, `aiagent_<ver>_linux_arm64.tar.gz` | Linux, any distro: `aiagent` and `agcmd` |
| `aiagent_<ver>_linux_amd64.deb`, `aiagent_<ver>_linux_arm64.deb` | Ubuntu and Debian |
| `aiagent_<ver>_linux_amd64.rpm`, `aiagent_<ver>_linux_arm64.rpm` | CentOS, RHEL, Rocky, Alma, Fedora (`x86_64`, `aarch64`) |
| `SHA256SUMS`, `SHA256SUMS.sig` | sha256 of the four archives, and the ed25519 signature over that file |
| `SHA256SUMS.packages`, `SHA256SUMS.packages.sig` | the same for the four packages |

The packages are listed in their own signed file, not in `SHA256SUMS`: an aiagent
installed before packages existed rejects any other line in `SHA256SUMS` and would
stop updating itself. An installed aiagent updates itself from the archives only;
it never reads or installs a `.deb` or `.rpm`.

**Install a package.** Download the file for your machine (`uname -m`: `x86_64`
is amd64, `aarch64` is arm64), then:

```sh
sudo apt install ./aiagent_<ver>_linux_amd64.deb     # Ubuntu, Debian
sudo dnf install ./aiagent_<ver>_linux_amd64.rpm     # CentOS, RHEL, Rocky, Alma, Fedora
```

The package installs `/usr/bin/aiagent` and `/usr/bin/agcmd`, the systemd unit
templates in `/usr/lib/systemd/system`, helper scripts in `/usr/lib/aiagent`, shell
completions and the docs. It depends on `tmux` and `python3`. It starts nothing,
creates no user and writes nothing under `/etc` or any home; the install ends with
a note on what to run next: `aiagent enable`, then `sudo systemctl enable --now
aiagent@$USER` (or just `aiagent serve`). A copy installed by hand in
`/usr/local/bin` comes first on `PATH` and hides the package's; remove it. Update
by installing the newer package, or from the page's update button, which replaces
the binaries next to the running one (in `/usr/bin` that needs root, so use the
package manager there). Rooms with their own OS users (`--os-users`) are still set
up with `sudo packaging/setup.sh` from a checkout: the packages do not include
them. Remove with `sudo apt remove aiagent` or `sudo dnf remove aiagent`; your
state in `~/.local/state/aiagent` stays.

**Verify a download.** Put the files you downloaded and `SHA256SUMS`,
`SHA256SUMS.sig` (and `SHA256SUMS.packages`, `SHA256SUMS.packages.sig` for a
package) in one folder, then:

```sh
aiagent verify-release DIR      # needs an aiagent already installed
```

It checks the signatures against the release key compiled into aiagent, then the
hash of this machine's archive and of every package in the folder. Without an
aiagent, `sh install-release.sh` checks the signature with OpenSSL 3 first. The
public key is `packaging/release-pubkey.pem`.

## Windows through WSL2

There is no Windows build, on purpose. aiagent watches agents that run in `tmux`,
runs as a systemd service, takes file locks and process groups from Unix, and its
rooms use Unix users and sockets. `GOOS=windows go build ./cmd/...` fails today
(`syscall.Flock`, `syscall.Kill` and `Setpgid` do not exist on Windows), and even
with those replaced, the product needs `tmux`. A Windows binary that cannot run
the product would only mislead, so Windows runs the Linux build in WSL2:

```powershell
wsl --install -d Ubuntu          # once, in PowerShell as administrator; reboot if asked
```

Then, in the Ubuntu window, download the `.deb` (or use the tarball and
`install-release.sh` as on any Linux), and:

```sh
sudo apt install ./aiagent_<ver>_linux_amd64.deb
aiagent enable
aiagent serve                    # open http://127.0.0.1:8890/aiagent in the Windows browser
```

WSL2 forwards `localhost` to Windows. For the systemd units, enable systemd in
WSL (`/etc/wsl.conf`: `[boot]` then `systemd=true`, then `wsl --shutdown`). The
agent CLIs (Claude Code, Codex, Antigravity) must be installed in WSL too. A
limited Windows client that only talks to a server elsewhere could compile
(the web page already does that in a browser), but it is not built.

## Just the viewer, for one user

No root, no rooms: a view of the agents you already run, on macOS or Linux.

```sh
./packaging/install.sh            # add --with-service for a systemd unit or LaunchAgent
aiagent enable                    # prints a token ONCE; only its SHA-256 is stored
aiagent serve                     # http://127.0.0.1:8890/aiagent
```

`install.sh` installs Go, tmux and the agent CLIs when they are missing; one
already on the machine is left alone, sign-in included. `--update-clis` updates
them, `--no-clis` skips them, `--skills DIR` copies a folder of skills into
`~/.claude/skills`. It installs two binaries: **`aiagent`**, the service and its
switch, and **`agcmd`**, the small tool that talks to the agents through tmux.
Until you run `enable`, **every route answers 404**.

**Claude sign-in on a Mac.** Claude Code reads its login from the login
Keychain item `Claude Code-credentials` before `~/.claude/.credentials.json`.
A sign-in from the web Accounts page runs under the LaunchAgent; when the
Keychain refuses to update the old item there (it would need a prompt nobody
can answer, for example while the Mac is locked), Claude Code writes the new
login to the file and keeps using the old item. The service then switches it
for you, with no terminal: at the end of the web sign-in it keeps the old item
as `Claude Code-credentials.aiagent-backup`, deletes it and creates a new item
holding the web login (deleting and creating need no prompt on an unlocked
login Keychain), then removes the plaintext file. If the Keychain takes no new
item, Claude Code finds none and reads the file, so the web login is used
either way. Should the Accounts page still say "Claude มี login 2 ชุด", press
"ใช้ login จากหน้าเว็บ" there (unlock the Mac first if it says the Keychain
refused). To go back to the old account, sign in to it again from the web; the
backup item is only a copy, kept until the next switch replaces it.

## Remove it

```sh
sudo ./packaging/uninstall.sh            # services, programs, rooms (homes are archived first)
sudo ./packaging/uninstall.sh --purge    # also sign-ins, conversations, archives, work folders, the CLIs
```

Without `--purge`, installing again continues where you were. Packages your
package manager installed (Go, tmux, git) are left alone.

## Rooms

A *room* is an OS user with its own aiagent instance, tmux server and Claude
session. Rooms keep one person's lines of work apart, each with its own rights.
`setup.sh` turns them on; make one on the web: **Accounts → user tokens →
Create token**. A session named after it is open at once, in auto mode, so
nobody has to answer permission prompts at a terminal. Revoking the token stops
the room, archives its home to `/var/backups/aiagent-users` and removes the OS
user.

A room inherits the root admin's AI accounts by default: it runs on root's
own Claude sign-in at once, with no sign-in of its own. Each room has a switch
on its Accounts card, **Use my own AI accounts**: on, the room uses the
accounts it signed in itself (the Login buttons below it); off, root's again.
Either way the room's main session restarts on the account now in use. A room
user flips their own room's switch (web or phone); an admin may flip any
room's.

What is handed down, per provider:

| | Inherited from root |
| --- | --- |
| Claude | yes: root's access token, renewed by root every few hours; never root's refresh token |
| Codex | yes, through an OpenAI API key the admin enters on the web (Accounts → Codex → "API key for rooms"); root's own ChatGPT login is never handed down (single-use refresh token) and stays root's |
| Antigravity | no: its sign-in file holds the Google refresh token; sign in per room |

The hand-down is `aiagent room-env-sync`, run by `aiagent-room-env.timer`
every minute and right after a switch, so that timer must be enabled. It
reads root's `~/.claude/.credentials.json` and writes each inheriting room's
`~/.claude/.credentials.json` as that room's user; the room's own sign-in is
kept aside in `~/.claude/.credentials.own.json` and comes back when the switch
is turned on. A room's agents can read the token they run with. Details:
[SECURITY.md](SECURITY.md) and [ADR 0001](adr/0001-admin-duty-accounts.md).

The Codex key is posted once (a password field), kept 0600 in root's state
folder (`/root/.local/state/aiagent/codex-api-key`) and never shown again;
each inheriting room gets it in `~/.codex/auth.json` (0600, written as the
room's user) within a minute. Rooms are billed per API use on that key's
OpenAI organisation, and their agents can read it: to take it back, remove it
on the web and revoke it in the OpenAI dashboard.

**Antigravity (`agy`) on Linux.** `install.sh` installs it when missing
(`packaging/install-clis.sh`), and on a running server the web's **Update all
CLIs** installs a missing `agy` too (`aiagent install-agy`, as root's tmux).
By hand, Google's own installer:

```sh
curl -fsSL https://antigravity.google/cli/install.sh -o /tmp/agy-install.sh
less /tmp/agy-install.sh   # read it first
bash /tmp/agy-install.sh   # ~/.local/bin/agy, SHA-512 checked against Google's manifest
~/.local/bin/agy --version
```

Run it as the user the main service runs as (root on a `--os-users` host).
Before signing in to Antigravity as root, make sure
`/usr/local/lib/aiagent/agent-box.sh` is installed (`install.sh
--with-service` puts it there): without it the sign-in runs `agy` unboxed.

"Claude for every room" (`claude setup-token`, `aiagent-claude-token`,
`/etc/aiagent/claude.env`) is gone since v1.25.0. A `claude.env` left on a
machine is ignored by the rooms; remove it, and `/usr/local/sbin/aiagent-claude-token`.

| | Admin token | User token (a room) |
| --- | --- | --- |
| Own session | read, send | read, send, rename |
| Other rooms | read, send, stop, remove | read only |
| Admin sessions | read, send | state only |
| PM, tasks, accounts, tokens, CLI updates | yes | no |
| Choose the model | yes | no, the admin's rule |

Rooms run the latest Opus. **Accounts → Model of user rooms** sets the weekly
usage above which they move to Haiku 5.5. Plan usage of Claude and Antigravity
is read every five minutes with the CLI's own `/usage`.

**What every agent knows.** A room is a fresh home: it has none of your skills,
memory or `CLAUDE.md`. A timer shares them within a minute, to the rooms and,
as `AGENTS.md`, to Codex and Antigravity:

| Shared | Source (`/etc/aiagent/share.conf`) |
| --- | --- |
| Rules for agents | `BASE=/etc/aiagent/room-base.md` (starts with "never reveal secrets, never copy code out") |
| A project's rules | `RULES=/path/to/CLAUDE.md` |
| Skills | `SKILLS=~/.claude/skills`, all of them |
| Memory | `MEMORY=/path/to/memory`, only files whose frontmatter says `share: rooms` |

What goes in the rules file, a skill or memory, the size budgets, the model
tiers and how to measure all of it: [CONTEXT_STANDARD.md](CONTEXT_STANDARD.md).

A file that looks like it holds a secret is skipped. `room/settings.json` keeps
a room's agent from reading secret files and from `git push`, `curl`, `scp` and
`ssh`.

Rooms get uids from 700000 up, away from the ids containers use. Outbound
network limits are the host's job.

## A page for each room (optional)

`https://<preview host>/dev/<room>/` shows what that room's agent is building,
with hot reload, to that room's user and the admin, nobody else. The
**Preview** button in the web opens it. It is off until
`/etc/aiagent/preview.conf` names a host:

| Key | Meaning |
| --- | --- |
| `HOST` | the preview host: a different name from the one the web answers on |
| `LISTEN` | loopback address of the preview listener (default `127.0.0.1:8891`) |
| `RESERVED` | other paths under `/dev/` on that host; no room may take such a name |
| `CHROMIUM` | a `chrome-headless-shell` for screenshots, under `/opt` or `/usr`; optional |
| `GATEWAY`, `GATEWAY_NAMESPACE`, `SECTION`, `NAMESPACE`, `SERVICE`, `PORT` | Kubernetes routes (below); optional |

Restart `aiagent@root` after changing it. `ci cd api kapi events gateway dev
admin assets static ws login health` are always reserved.

**What a room shows** is decided by the room, in `~/work/preview.json`:

| File | Shows |
| --- | --- |
| `{"folder": "my-app/dist"}` | a folder inside `~/work`; reloads when a file changes |
| `{"port": 5173}` | a dev server the room started on this machine, ports 3000-5999, WebSocket included |
| no file | the newest `work/*/site`, `dist` or `public` that has an `index.html` |

A folder is read by the room's own instance as the room's user; dotfiles and
links that leave the work folder are never served. A port is proxied only while
its listening socket belongs to that room's uid.

**A page is not trusted.** It runs in a frame sandboxed without
`allow-same-origin` and every response says so again, so it has no cookies, no
storage and no authority on the preview host, whatever else that host serves.
For a page this means: no `localStorage` and no cookies, hash routes instead of
history routes, and relative addresses in CSS (`url(img.png)`, not
`url(/img.png)`). Root-absolute addresses in tags, module imports, `fetch` and
WebSockets are moved below the room's page for it.

**Capture** takes the page at 390 and 1440 px on this machine and files it as a
review page of that room. The browser runs boxed as an unprivileged id with no
home and no network but that one page (`packaging/capture-box.sh`). Without
`CHROMIUM` the page says capture is not available. Install fonts for your
language system-wide (for Thai, a package such as `fonts-noto-core`), and
`chrome-headless-shell` with the shared libraries it needs.

A room's agent can capture its own page too, to check it before asking for a
review: `aiagent capture` prints two JPEG paths in `~/work/.aiagent/captures/`.
The agent's shell cannot reach the admin service, so the request is a file in
its work folder; the admin service asks each room's instance, over that room's
root-owned socket, whether a capture is wanted, so the room is always the one
whose socket it dialled. It captures only that room's own page, one at a time
per room and on the machine, at most 20 an hour per room, audited, and sends
the pictures back over the same socket; the room's instance writes them as the
room's user. Nothing a room names reaches root but a random request id.

Any reverse proxy can stand in front; send only `/dev/<room>` and what is below
it, and pass the host name on:

```nginx
# server { server_name preview.example.com; ... }
location ~ ^/dev/(anna|bob)(/|$) {
    proxy_pass http://127.0.0.1:8891;
    proxy_set_header Host $host;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_buffering off;
    proxy_read_timeout 1h;
}
```

Keep the `~…` part of these addresses out of shared logs: it opens the content
while the page is open.

With Kubernetes Gateway API, fill the six keys and run
`systemctl enable --now aiagent-preview-routes.timer`: `preview-routes.py` keeps
one rule per room (`/dev/<room>`, `Host` header equal to `HOST`) pointing at
`SERVICE:PORT`, which must lead to the preview listener. `--print` shows what it
would apply, `--remove` takes the routes away.

## One person, several rooms

Rooms that inherit root's Claude sign-in are for **one person**: the subscriber,
keeping their own work apart on their own machine. Anthropic's
[Consumer Terms](https://www.anthropic.com/legal/consumer-terms) do not allow
sharing a Free, Pro or Max account, or making it available to anyone else, and
[Claude Code's terms](https://code.claude.com/docs/en/legal-and-compliance)
expect each end user to authenticate with their own credentials.

- Do not give a room's token to another person while it uses your sign-in.
- If someone else needs a room, turn that room's **Use my own AI accounts**
  switch on (rooms inherit root's account by default) and have them sign in
  with their own account.
- Usage limits are the account's, shared by every room.

This is a summary, not legal advice; the linked terms decide.

## Reaching it from another device

The listener refuses any non-loopback address unless you give it a TLS
certificate. That is deliberate. Put a private network in front of it:

```sh
tailscale serve --bg 8890         # or an SSH tunnel, or a reverse proxy
```

There is no self-signed-certificate fallback: a certificate you must click
past teaches you to click past certificate warnings, and this service can type
into your agents.

## On an iPad or a phone

Open it in Safari or Chrome and use **Add to Home Screen**. It installs as an
icon and opens without an address bar, full screen. The token is kept in that
install's own storage, so you log in once.

Regenerate the icons after an art change:

```sh
go run ./tools/appicon -in web/assets/house-kcmd.png -out web/assets
```

## Status line (recommended)

Claude Code only reports plan usage to its status line, so this is the only way
to get real quota numbers. In `~/.claude/settings.json`:

```json
{ "statusLine": { "type": "command", "command": "aiagent statusline" } }
```

It prints a short line for you and saves just the usage windows to
`~/.claude/aiagent-usage/<account>.json`, one file per Claude sign-in (the
name is a short hash of the token, never the token). The web shows the reading
of the sign-in the service's Claude Code uses, the one on the Accounts page.

## Workspaces (optional — only needed to send work)

A workspace is a checkout an agent can be dispatched into. With none
configured the village is **view-only** and every dispatch is refused. Create
`<state-dir>/workspaces.json`:

```json
{
  "workspaces": [
    { "name": "web", "tmuxSession": "web", "dir": "/home/alice/src/web" }
  ]
}
```

`name` is what the UI shows, `tmuxSession` must be a session whose `agent`
window is running a real agent CLI, and `dir` must be absolute. Bad entries
fail at startup, not at dispatch time.

Check what is actually reachable:

```sh
agcmd ws list        # NAME, TMUX SESSION, what that pane is running, DIR
```

`agcmd` is also how you drive an agent from a terminal, and the quickest way
to tell whether a problem is in the service or in tmux:

```sh
agcmd dispatch web "run the tests"       # send a message
agcmd eng "fix the login tests" web      # send it as a tracked run
agcmd eng status                         # the run board
agcmd restart web                        # interrupt what it is doing
```

It refuses the same things the service refuses: an unconfigured workspace
name, and a pane that is running a shell rather than an agent — typing into a
shell would execute your text as a command.

## Trusted roots (optional)

Claude Code asks whether to trust a folder the first time it runs there, and
a session resumed from the web stalls on that question. Name the folders you
trust and aiagent answers Yes for any folder at or below them, in the
service user's `~/.claude.json`, before it starts or resumes a session there:

```
aiagent trust-roots add ~/Projects       # macOS, as yourself
sudo -u alice -H aiagent trust-roots add /srv/projects   # Linux, as the service user
aiagent trust-roots list | remove DIR
```

Nothing is trusted until a root is added. `AIAGENT_TRUSTED_ROOTS` (`:`
separated) overrides the stored list. Every automatic trust is audited as
`aiagent.autoTrust`.

## Tab completion

`install.sh` sets it up for zsh and bash. Workspace names and run ids are
completed from the live configuration, so tab shows what this machine can
actually reach rather than a list baked in at install time:

```
agcmd dispatch <TAB>       → your configured workspaces
agcmd eng approve <TAB>    → the run ids that exist
```

State lives in `$AIAGENT_STATE_DIR`, else `$XDG_STATE_HOME/aiagent`, else
`~/.local/state/aiagent`.

## Review pages

Instead of pasting a wall of text, an agent can hand you a page to look at:

```sh
aiagent review --title "What I changed" --repo ~/work/myrepo summary.html
```

`--repo` (default: the working directory, when it is a git checkout) records
the checkout, its branch, HEAD and the merge base with `origin/develop`,
`develop`, `origin/HEAD` or `main`, in that order. The review dialog then has a
**โค้ดที่แก้** (code changes) tab with the files and the diff, read from that
checkout by the room's own instance, and a button that opens the room's
preview page. A recorded checkout outside the filer's home is dropped.

It appears in the testing room. You open it in a sandboxed iframe behind a
single-use ticket that expires in two minutes, then press **ตกลง ปิดงาน** or
**ขอแก้ไข**, and your answer can be sent straight back to that session.

Pages are stored in `~/.claude/aiagent-reviews`. Claude Code started with
`CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1`, as rooms are, runs every command in a
bubblewrap sandbox where `~/.claude` is read-only and unix sockets are
blocked. There `aiagent review` leaves the page in `~/work/.aiagent/in/`
instead and waits for the user's own `aiagent serve` (a room's instance) to
file it: as that user, never through a link, a hard link or a file of another
owner, and only UTF-8 HTML up to 3 MB. Reviews filed either way are listed,
answered and pruned the same. Your answer is kept in the service's own state
directory (`<state>/review-decisions/<id>.json`), not in the page's file: the
systemd unit keeps `~/.claude` read-only to the service.

## Cutting a release

**Cutting a release (owner):** set `Version` in `internal/world/version.go`,
merge to main, then on the release Mac:

```sh
./packaging/release.sh 0.36.0
```

It refuses unless the tree is clean, on `main` and at that version; builds the
four platforms and the `.deb` and `.rpm` of linux (`--no-packages` skips those),
writes and signs `SHA256SUMS` (the archives) and `SHA256SUMS.packages` with
`~/.aiagent-keys/aiagent-release-ed25519.pem`, checks every archive the way an
installed aiagent will, tags `v0.36.0`, pushes the tag and publishes the release
with `gh`. Set `AIAGENT_RELEASE_KEY` to override the default key path.
`./packaging/release.sh --build-only --out DIR 0.36.0` builds everything into DIR
and signs, tags and publishes nothing (`packaging/test-release-build.sh` uses it;
`packaging/test-packages.sh DIR` inspects the packages on a Linux host). The
packages are made by nfpm, pinned in `packaging/nfpm/go.mod` and `go.sum` and
built from them; if it cannot be built the release stops. It needs Go 1.27.4 or
newer for that step. Each package adds about the size of one archive, so a
release roughly doubles the assets of the five kept.

For macOS worker sandboxes, `~/.aiagent-keys` is denied by default. Set
`AIAGENT_SANDBOX_HIDE` to a colon-separated list of additional absolute or
`~/` paths to deny (for example, `~/private-keys:/opt/private`). Empty and
relative entries are ignored.
