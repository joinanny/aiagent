<p align="center">
  <img src="docs/assets/marketing/readme-hero.png" alt="AI Agent World: real Claude Code and Codex sessions shown as characters working in a pastel village. By joinanny, official wordmark with the cat ear on the pink n" width="100%">
</p>

# AI Agent World

**One or two people. One company. AI Agent World. Ship faster, no cap.**
**Join now with [joinanny](https://joinanny.com).**

Run a whole crew of AI coding agents (Claude Code, Codex, Gemini/Antigravity)
on your own machine, and drive them from the web or your phone. Real sessions,
real work, your accounts, your hardware.

[Quick start](#quick-start) · [Releases](https://github.com/hotkhwan/aiagent/releases) · [Security](docs/SECURITY.md) · [Install guide](docs/INSTALL.md)

[![License: Apache-2.0](https://img.shields.io/github/license/hotkhwan/aiagent)](LICENSE)
[![Release](https://img.shields.io/github/v/release/hotkhwan/aiagent)](https://github.com/hotkhwan/aiagent/releases)
[![Release downloads](https://img.shields.io/github/downloads/hotkhwan/aiagent/total)](https://github.com/hotkhwan/aiagent/releases)
[![CI](https://github.com/hotkhwan/aiagent/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/hotkhwan/aiagent/actions/workflows/ci.yml)
[![Stars](https://img.shields.io/github/stars/hotkhwan/aiagent)](https://github.com/hotkhwan/aiagent)

<p align="center">
  <img src="docs/assets/marketing/demo.gif" alt="Capture of the real web app (v1.32) with demo data: the village, the agent house, a room, the agent list, an agent waiting for an answer, the token dashboard and the review pages" width="800">
  <br><sub>Captured from a real aiagent instance running demo sessions.</sub>
</p>

> **Honest status.** Everything here works, is covered by `go test ./...` and is
> used daily by its author on macOS and Linux. The security model is real and
> tested, but it has **not** had an outside audit and it has one maintainer.
> See [Known gaps](#known-gaps).

## Why it is cheap to run: spend tokens like you mean it

Every token in a session is sent again on every turn, and a subagent starts
with none of yours. So the bill is what gets read, how often, by how many
agents, on which model. AI Agent World ships a standard for that
([docs/CONTEXT_STANDARD.md](docs/CONTEXT_STANDARD.md)), and it works the same
for Claude Code, Codex and Antigravity:

- **Small always-loaded rules.** A rules file with a budget. Everything else is
  a skill loaded on demand (`lean-work`, `right-model`, `token-budget`, `send-review`, and for software work `tdd-loop`, `diagnose-bug`, `self-review`, `security-check`, `safe-git`, `check-frontend`, `receiving-review`, `finish-branch`, `frontend-design`, `ux-ui`; for ways of working `choose-flow`, `create-art-assets`), plus memory.
- **Finish, then clear.** Write `HANDOFF.md`, then `/clear`. A fresh session
  picks up from the file instead of dragging the old context along.
- **Three model tiers per CLI.** Mid is the default for ordinary work, top is
  for hard work (architecture, nasty bugs, security review), small is for
  subagents and mechanical work. The admin sets the tiers in settings.
- **Subagents default to the small model, enforced.** In every room, via
  `CLAUDE_CODE_SUBAGENT_MODEL`. The shipped `finder` (read-only search) and
  `runner` (runs a command, reports the tail) agents run on it.
- **A raised model drops back.** When the session's context is cleared or it
  hands work in for review, a model above the default goes back to the default.
  No timer, only lowered, never while the session is working. It is audited and
  shown on the session.
- **You can see where tokens go.** Helpers show the model they really ran on and
  their tokens (input, output, cache read). A local usage ledger and a Dashboard
  total tokens per agent, provider, model and day.

## What you get

### Rooms and people

- **Admin, admin-duty and user tokens.** An admin-duty account is an admin with
  its own room; a user token is scoped to its room.
- **External role.** An `external` room is isolated from the host automatically
  (home isolation) and never inherits the root admin's AI accounts. Walkthrough:
  [docs/EXTERNAL_USER_RUNBOOK.md](docs/EXTERNAL_USER_RUNBOOK.md) (Thai).
- **Per-user scope and rules, set by admins.** Whether a user may open sessions,
  which workspaces, CLIs and models, and how many. Users can send a change
  request, and admins get a push for it.
- **Users open their own sessions** in their own room, from web or phone. Each
  session is tagged with who created it (`createdBy`, `createdByRole`).

### AI accounts

- **Rooms inherit root's sign-ins by default.** A room works at once, with no
  sign-in of its own, until you flip the "use my own AI accounts" switch.
- **Codex API key for rooms**, entered on the web, no terminal.
- **One account list** with "+ add account" for another provider, on root's page
  and in every room.
- **A vault per room** for GitHub/GitLab tokens, so each room (external ones
  included) keeps its own.

### Sending work

- **Delivery status on every message:** `queued`, `delivered`, `started`,
  `failed`, or `unknown` when the CLI logs no queue line (Codex). You can edit
  or cancel what is still queued.
- **Review pages.** An agent hands work in with `aiagent review`; you approve or
  ask for fixes. A new review for the same repo and branch **supersedes** the
  open ones, so you check once, not once per round. The `send-review` skill
  teaches agents how to file one.
- **Delegation.** One session can open another for a task, and the child folds
  under its parent so your list stays readable.
- **Capabilities and verified hand-back.** Work goes to a session that can do it
  (only Codex makes pictures), and files come back through a checked exchange
  (sha256), not a path in text.
- **Major work through a SOW.** Download the template in the PM view, send the
  SOW to the PM, and it plans the sprints from it.
- **`/done`** ends a job: `HANDOFF.md`, review, then the session is cleared when
  it is at rest.

### Phone app (iOS + Android)

<p align="center">
  <img src="docs/assets/marketing/app-for-you.png" alt="Phone app, For you tab: work waiting for your decision, with a quota chip in the header" width="240">
  <img src="docs/assets/marketing/app-dashboard.png" alt="Phone app, Dashboard tab: daily token chart and commands by channel" width="240">
  <img src="docs/assets/marketing/app-review.png" alt="Phone app, Review tab: review pages waiting, each with a Review button" width="240">
</p>
<p align="center"><sub>Screens of the phone app with fictional sample data (the "Try with sample data" button in the app).</sub></p>

- **Pairing** with device names, so you can tell which phone is which.
- **Push with tiers.** `urgent` (answers, waiting), `normal` (reviews),
  `passive` (done). Items for one session within 2 minutes arrive as one push.
- **Queue status** for messages you sent, and the room's AI accounts page.
- **In-app updates on Android.** A new Play build shows a banner; it downloads
  in the background and installs with one tap.
- **No screenshots of your work.** Android blocks them; on iOS a screenshot or
  screen recording shows the joinanny cover instead of the app.
- iOS is on [TestFlight](https://testflight.apple.com/join/DSd8z8qf). Android is
  in closed testing on Google Play; to help test it, say so in
  [Discussions](https://github.com/hotkhwan/aiagent/discussions).
- Needs an https address to reach your server: [docs/PUBLIC_URL.md](docs/PUBLIC_URL.md).

### Web

- **An icon header** with a `room › workspace` chip (amber while an admin looks at
  another room) and an account menu: who you are signed in as, AI accounts,
  paired devices, rule change requests, phone pairing and the language.
- **Help opens a usage page** (`/guide`) with the manuals and slides at its foot.
- **A one-row session header** and a version chip beside the machine name.
- **A quota pill** that warns, then goes away by itself. Quota is read from the
  CLI, never guessed.
- **A tasks board**, a Dashboard, and a village that shows real session state.
- **Pages reload after an upgrade**, so a tab left open does not run stale code.
- Thai, English, Japanese, Russian and Chinese (beta).

### Ops

- **Signed releases and self-update.** ed25519 signature plus checksum, checked
  before anything is installed; the admin updates in one click.
- **Multi-host.** Rooms on a Linux server, with the Mac or phone as your window.

## Quick start

macOS or Linux, arm64 or amd64. Windows runs the Linux build inside WSL2.
Every download is on [GitHub Releases](https://github.com/hotkhwan/aiagent/releases/latest).

| Platform | Download | Install |
|---|---|---|
| macOS (Apple silicon, Intel) | `aiagent_<ver>_darwin_arm64.tar.gz`, `..._darwin_amd64.tar.gz` | `sh install-release.sh` (below) |
| Linux, any distro | `aiagent_<ver>_linux_amd64.tar.gz`, `..._linux_arm64.tar.gz` | `sh install-release.sh` (below) |
| Ubuntu, Debian | `aiagent_<ver>_linux_amd64.deb`, `..._linux_arm64.deb` | `sudo apt install ./aiagent_<ver>_linux_amd64.deb` |
| CentOS, RHEL, Rocky, Alma, Fedora | `aiagent_<ver>_linux_amd64.rpm`, `..._linux_arm64.rpm` | `sudo dnf install ./aiagent_<ver>_linux_amd64.rpm` |
| Windows 10/11 | no Windows binary: use WSL2 | [Windows](docs/INSTALL.md#windows-through-wsl2) |

The `.deb` and `.rpm` put the programs and the systemd unit templates in place and
start nothing. Check any download with `aiagent verify-release DIR`; details in
[docs/INSTALL.md](docs/INSTALL.md#download-and-verify-a-release).

```sh
curl -fsSLO https://raw.githubusercontent.com/hotkhwan/aiagent/main/packaging/install-release.sh
less install-release.sh          # read it first
sh install-release.sh
aiagent enable                   # prints a token ONCE
aiagent serve                    # http://127.0.0.1:8890/aiagent
```

Until you run `enable`, every route answers 404. Everything else (a Linux
server with rooms, building from a checkout, the signature check by hand) is in
[docs/INSTALL.md](docs/INSTALL.md). Prefer to let an agent do it? Paste that
file's steps into Claude Code, Codex or Antigravity and have it ask before it
opens any port.

## Personal use and privacy

Bring your own AI accounts and use them only as each provider allows. Nothing is
resold, pooled or shared between people, and AI Agent World is independent of
Anthropic, OpenAI and Google. Agents, credentials, conversations and code stay
on your machine; the only managed piece is the push relay, which sees a session
name and a short text, never a token or a full message. The providers still
process what you send their agents under their own terms.

## Known gaps

- No outside security review; one maintainer.
- Codex presence needs `/proc`: on macOS, Codex sessions show from their rollout
  files only.
- Antigravity (`agy`) is read from its terminal screen: no history or sub-agent
  view, and no usage in the quota panel.
- No tests for the browser code (`web/app.js`).
- The auto-approve switch has limits; see [docs/AUTO_APPROVE.md](docs/AUTO_APPROVE.md).

## Docs

| Document | What is in it |
|---|---|
| [docs/INSTALL.md](docs/INSTALL.md) | Install, Linux server with rooms, workspaces, review pages, cutting a release |
| [docs/SOW_TEMPLATE.md](docs/SOW_TEMPLATE.md) | Scope-of-work template for major releases: designed elsewhere, handed to the PM (also downloadable in the PM view) |
| [docs/CONTEXT_STANDARD.md](docs/CONTEXT_STANDARD.md) | The token-saving standard: rules, skills, memory, HANDOFF, model tiers, subagents |
| [docs/EXTERNAL_USER_RUNBOOK.md](docs/EXTERNAL_USER_RUNBOOK.md) | Adding an external user (Thai) |
| [docs/PUBLIC_URL.md](docs/PUBLIC_URL.md) | An https address for the phone |
| [docs/SECURITY.md](docs/SECURITY.md) | Threat model and what is not protected |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | How it is built |
| [docs/AUTO_APPROVE.md](docs/AUTO_APPROVE.md) | The auto-approve switch |
| [docs/ASSETS.md](docs/ASSETS.md) | Where the images come from |
| [docs/APP_TERMS.md](docs/APP_TERMS.md), [docs/APP_PRIVACY.md](docs/APP_PRIVACY.md), [docs/APP_SUPPORT.md](docs/APP_SUPPORT.md) | Phone app terms, privacy, support |
| [CHANGELOG.md](CHANGELOG.md) | Every release |

## Contribute and support

Questions and bugs: [open an issue](https://github.com/hotkhwan/aiagent/issues/new/choose)
(never paste tokens or QR codes). Security problems: not in public, see
[Reporting a vulnerability](docs/SECURITY.md#reporting-a-vulnerability). Code:
[CONTRIBUTING.md](CONTRIBUTING.md) and the [Code of Conduct](CODE_OF_CONDUCT.md).
The server and web page are free and open source and stay that way; you can
[sponsor development](https://github.com/sponsors/hotkhwan) or just leave a star.

## Licence

Code: [Apache-2.0](LICENSE). Images in `web/assets/`: © JOINANNY,
[CC BY 4.0](LICENSE-ASSETS.md), generated with AI (ChatGPT); provenance in
[docs/ASSETS.md](docs/ASSETS.md).

"Claude" is a trademark of Anthropic and "Codex" of OpenAI. This project is not
affiliated with, endorsed by, or sponsored by either; it uses neutral marks
rather than their logos.

---

**Join now with joinanny.** [joinanny.com](https://joinanny.com)
