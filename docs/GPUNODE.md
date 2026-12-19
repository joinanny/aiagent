# gpunode: share one GPU box with a team over MCP

`gpunode` is a small MCP server, separate from `aiagent serve`, for a GPU
machine that a few teammates use for their own training and test deploys.
They reach it only through MCP (Streamable HTTP, JSON responses) with a
personal token; there is no REST API for them.

Status: **P1** (tokens, roles, `node_status`, `my_usage`). Licences and caps
(GPU-minutes, images, tokens, VRAM), training, and deploys come in P2 to P4.

## Roles

| Token | Prefix | Can |
|---|---|---|
| admin (the owner) | `gpa_` | everything, including `user_create`, `user_list`, `user_revoke` |
| user | `gpu_` | `node_status`, `my_usage` (and, later, train and deploy their own work) |

A user never sees admin tools in `tools/list`, and calling one by name is a
JSON-RPC error. Tokens are shown once; only their SHA-256 is stored, in
`~/.local/state/gpunode/tokens.json` (0600). The running server and the CLI
share that file, and each call reads it again, so a user added or revoked from
the CLI takes effect at once.

## Install on the GPU box (WSL Ubuntu)

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o gpunode ./cmd/gpunode
install -D -m 755 gpunode ~/.local/bin/gpunode
umask 077; gpunode init > ~/gpunode-admin-token.txt   # read it, store it, delete the file
```

`gpunode serve` listens on loopback only (default `127.0.0.1:8790`) and
refuses any other address. Run it as a systemd user unit with
`ExecStart=%h/.local/bin/gpunode serve`. Expose it with a cloudflared tunnel
whose ingress sends `gpu.joinanny.com` to `http://127.0.0.1:8790`.

## Add a teammate

```sh
gpunode user add lew        # prints the gpu_ token once; hand it over privately
gpunode user list
gpunode user revoke u-…     # ends the token at once
```

The admin can do the same over MCP with `user_create` and `user_revoke`.

## Connect (teammate)

```sh
claude mcp add --transport http gpu https://gpu.joinanny.com/mcp \
  --header "Authorization: Bearer gpu_…"
```

## Security notes

- Every request needs a valid token. After 10 wrong tokens from one address
  in 5 minutes, that address gets 429. A valid token is checked first and is
  never locked out: behind the tunnel the address comes from
  `Cf-Connecting-Ip`, which anything on the box could forge. When the failure
  table is full (4096 addresses), the address with the fewest failures is
  dropped, so a flood cannot clear a guesser's record.
- A request carrying an `Origin` header gets 403. MCP clients are not
  browsers, so this blocks DNS rebinding.
- The request body is capped at 1 MB. The server has read, write and idle
  timeouts.
- `nvidia-smi` runs with fixed arguments and no shell.
- Known gap: if the CLI and the server write `tokens.json` at the same instant,
  one write can overwrite the other, because there is no file lock yet.
