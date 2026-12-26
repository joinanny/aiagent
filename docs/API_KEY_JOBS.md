# API keys for research and review jobs (many keys, per provider)

Design note and threat model. Code: `internal/apijob`, `internal/world/apijobs_http.go`,
`cmd/aiagent/research.go`, the "API key for research and review jobs" card in the
Accounts dialog of the web page.

## Many keys, per provider (Unreleased, after v1.32.17)

The admin can store many keys, each tagged with its provider: `anthropic` (Claude),
`openai` (ChatGPT), `google` (Gemini), `deepseek`, `other`. Several per provider are
allowed; one is **active** per provider and is the one jobs use. A provider with no active
key uses its CLI's login subscription, as before. Removing the active key does not promote
another one (that would silently change what is billed): the provider goes back to the login.

- Store (one file per key, mode 0600, dir 0700, atomic writes, flock):
  `<state dir>/api-jobs/keys/<id>` holds the key and nothing else (the file Claude Code's
  `apiKeyHelper` cats); `keys/index.json` (0600) holds only `{id, provider, label, last4,
  addedAt}` and the active id per provider. `id` is 16 random hex characters, stable.
  Up to 50 keys. A key already stored for the same provider is refused (no echo).
- Migration: on first use the v1.32.17 `api-jobs/key` file becomes the first Anthropic entry
  (label `migrated`), active, and the old file is removed only after the index is written.
  The key is not printed. A legacy file that fails today's validation is left untouched.
- Shape checks (errors never include the key): anthropic `sk-ant-`, 60-300; openai `sk-`
  (also `sk-proj-`), 40-300; google `AIza`, 30-100; deepseek `sk-`, 20-200; other 16-300
  printable ASCII, no whitespace. openai and deepseek also refuse `sk-ant-` (a mixed-up
  key). Charset for the prefixed ones: `[A-Za-z0-9_-]`. Google's format is the long-standing
  `AIza...` (39 characters); if Google changes it, only the table in `keys.go` changes.
  Label: free text, at most 60 characters, no control characters.
- API (root admin token only, same guard): `GET /api-jobs` (keys: id, provider, label, last4,
  addedAt, active, spentMonth; providers: activeId, usingLogin, runner, spend), `POST
  /api-jobs/keys {provider,label,key}`, `DELETE /api-jobs/keys/:id`, `PUT
  /api-jobs/keys/:id/active`. `PUT`/`DELETE /api-jobs/key` remain as aliases for the active
  Anthropic key. Audit parameters: the operation, the provider or the key id; never the
  label's text or the value. `POST /api-jobs` takes `provider` and `keyId`.
- Ledger: every charge is added to the total, to the provider and to the key id. **The daily
  cap applies per provider** (job cap per job). A v1.32.17 ledger is read as all-Anthropic.
- CLI: `aiagent research ... [--provider anthropic|openai|google|deepseek] [--key-id ID]`;
  prints job id, result path, provider, cost; never the key.

### Providers: what runs and why

| Provider | Runner | Why |
|---|---|---|
| Claude (anthropic) | yes, `claude -p` as in v1.32.17 | `--tools` allow-list, deny rules, `--max-budget-usd`, key through `apiKeyHelper` (not argv, not env) |
| ChatGPT (openai) | **no**: stored, "no runner yet", job answers 501 | Codex `codex exec` is read-only by default (`--sandbox`) and takes `CODEX_API_KEY` as an env var, but the docs list no spend cap, and a read-only sandbox still reads every file the user can, with no documented per-path deny list, so the credential deny rules cannot be kept. https://learn.chatgpt.com/docs/non-interactive-mode (was developers.openai.com/codex/noninteractive) |
| Gemini (google) | **no** | `gemini -p` / `--output-format json` is documented, `--approval-mode plan` exists but the CLI reference does not say it is read-only or usable headless, `--allowed-tools` is deprecated for the Policy Engine (not verified here), no spend cap, and `GEMINI_API_KEY` is not documented on the pages read. https://github.com/google-gemini/gemini-cli/blob/main/docs/cli/headless.md and cli-reference.md |
| DeepSeek | **no** | DeepSeek documents Claude Code with `ANTHROPIC_BASE_URL=https://api.deepseek.com/anthropic` and `ANTHROPIC_AUTH_TOKEN` as **environment variables**, remaps `claude-*` model names, and says the pro model cannot be combined with web tools. Claude Code's `--max-budget-usd` prices by its own Anthropic table, so the cap would not measure DeepSeek spend, and the documented path puts the key in the child's env. Not shown to be safe, so not added. https://api-docs.deepseek.com/guides/anthropic_api and /quick_start/agent_integrations/claude_code |
| Other | no | no CLI to run |

What a runner for one of these would need before it is added: a documented read-only mode
with per-path deny, a hard spend cap, and a key path that is not argv (env only as a last
resort, with every other provider's variables cleared, as `childEnv` already does).
`childEnv` clears OPENAI/CODEX/GEMINI/GOOGLE/DEEPSEEK variables from the Claude child
always, and the Anthropic base URL and tokens when a key is active (so a key never goes to
a different base URL). Output of a job is also redacted of every stored key, not only the
active one.

## Why

An Anthropic promotional API credit is billed only to headless `claude -p`;
interactive and background Claude Code sessions are refused with "Credit balance
is too low". So the key is used for exactly one kind of work: one-shot,
read-only research and review jobs run as `claude -p`. Every other session keeps
the login subscription. With no key set, the same jobs run `claude -p` on the
login subscription (no `apiKeyHelper` in the settings).

## What it does

- Key store (v1.32.17 description; now `api-jobs/keys/`, see above):
  `PUT /aiagent/api/api-jobs/key {"key"}` sets it (must start `sk-ant-`, 60 to
  300 characters, only `[A-Za-z0-9_-]`, no whitespace); `DELETE` removes it;
  `GET /aiagent/api/api-jobs` answers `{keySet, last4}` and never the key.
  Root admin token only (see below). Every write is audited (who, when, `set` or
  `remove`; the value is never in the audit parameters).
- Runner: builds an argv for `claude -p` (no shell), exec with separate args,
  prompt on stdin. The key reaches Claude Code only through `apiKeyHelper`
  (`cat '<key file>'` in a 0600 temp settings file that is removed afterwards).
  It is never in the argv, the environment (`ANTHROPIC_API_KEY` and
  `ANTHROPIC_AUTH_TOKEN` are removed from the child's environment while a key
  is set) or the settings file.
- Tools: `Read,Grep,Glob,WebFetch,WebSearch` only (`--no-web` drops the last
  two). No Bash, Edit or Write: there is no edit mode. Read is allowed only
  under the workspace root; deny rules cover `~/.ssh`, `~/.aws`,
  `~/.config/gcloud`, `~/.claude/.credentials*`, the service state dir and any
  `**/joinanny-keys/**`.
- Limits: per-job budget (`--max-budget-usd`, default 5, admin-set, hard max 25),
  a daily cap (default 20, hard max 100) summed from `total_cost_usd` in a
  persisted ledger (`api-jobs/ledger.json`, flock), at most N concurrent jobs
  (default 2, max 4), a timeout (default 20 minutes, max 60). Only jobs billed
  to the key count against the caps; if a key-billed job's cost cannot be read
  the job's whole budget is charged.
- Result: `<workspace>/.aiagent/jobs/<id>/result.json` (0600) with the key
  redacted (the exact key and any `sk-ant-...` shape).
- Working directory: must resolve (symlinks followed) to inside the job's
  root. HTTP names a configured workspace plus an optional sub folder. The CLI
  takes the configured workspace that contains `--dir`; when none does (a new
  install has none), the root is the git repository `--dir` is in, or `--dir`
  itself, so a job runs anywhere without a workspace being added first. Such a
  root is refused when it is too wide or holds credentials: `/`, the home
  folder or anything above it, a folder that holds or is inside the service's
  state dir, `~/.claude`, `~/.config/aiagent`, `~/.config/gcloud`, and any path
  with `.ssh`, `.aws`, `.gnupg` or `joinanny-keys` in it. Add a workspace only
  when a job must read across several repositories at once.
- Entry points: HTTP (`POST /api-jobs`, `GET /api-jobs/:id`) and
  `aiagent research --dir DIR --prompt-file FILE [--model opus] [--budget N] [--no-web]`.
  The CLI runs the job in its own process on the same state dir (the pattern of
  `aiagent records`: who can write the state dir is who may use it) and waits.

## Threat model

Assets: the API key and the credit ($100, expires 2026-12-25).

| Threat | Defence | Residual |
|---|---|---|
| A room user (token user, external user) reads the key | The key lives in the admin service's state dir (0700, owned by the admin service's user; root on a `--os-users` host). Rooms run their own instance as their own OS user and cannot open it. Room instances do not mount the routes and do not create the store; the HTTP routes are not in `userRoutes` (403) and phones are refused. | A room can **not** run these jobs in v1. Sharing the key with a room's OS user cannot be made safe, so v1 limits jobs to sessions served by the service that holds the key (the admin service's own sessions). |
| A room session asks the admin service for a job | Not offered: there is no room-to-admin job request. | Documented limit. |
| Admin-duty account (a user token with admin duty) sets or reads the key | The key routes require the root admin token (`Role admin`, no user id, no device). | None known. |
| Key in logs, snapshot, SSE, errors, API response | Key is never a parameter of the audit, never in an error string, GET returns last4 only; result and stderr are redacted; tests grep these outputs. | A crash dump of the service process contains it in memory. |
| Job output contains the key | The key is only readable through `apiKeyHelper`, outside the model's tools; redaction on the result as a second line. | Redaction cannot catch an encoded (base64) key. |
| Session on the same OS user as the service reads the key file | none by design: the admin's own sessions run as the same user and already have Bash. | Anything that runs as the admin's user can read the key; same as `~/joinanny-keys`. |
| Prompt injection: a repo file tells the job to leak data | Read-only tools, Read limited to the workspace, credential deny rules, budget and timeout. The key is not reachable by the tools. | **Residual:** the job can still read every file in the workspace and, with `WebFetch`/`WebSearch`, send what it read to an arbitrary URL. Use `--no-web` for private code. Deny-rule syntax (`//abs/path/**`) follows Claude Code's documented form but was not run against a real `claude` here. |
| A stored key of another provider is stolen by a job, or a job is billed to the wrong provider | The Claude child gets no OPENAI/CODEX/GEMINI/GOOGLE/DEEPSEEK variables; the deny rules cover the whole `api-jobs` directory (all key files); other providers have no runner; output is redacted of every stored key. | Redaction cannot catch an encoded key. |
| Mixed-up key (OpenAI key filed under Claude, etc.) | Shape check per provider, `sk-ant-` refused for openai/deepseek. | openai and deepseek keys look alike; the admin picks the provider. |
| Runaway cost | Per-job `--max-budget-usd`, daily cap, concurrency cap, timeout. | The budget cap is checked by Claude Code between turns and can be exceeded by one turn. |
| Path escape (`..`, symlink) | Both root and dir are resolved with `EvalSymlinks`; the dir must lie inside the root. | A symlink swapped after the check (time-of-check) is possible by a user who can already write the workspace. |

## Per host

- Mac (single user): works as is; state dir `~/.local/state/aiagent`.
- Linux with `--os-users` (example-aiagent-host-2, example-aiagent-host): the admin service runs as root,
  the key sits under root's state dir; jobs run as root with root's `claude`
  login. A room's `aiagent research` finds no store in its own state dir and
  refuses.
