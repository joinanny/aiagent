---
name: security-check
description: Check a change for security problems. Read when the change touches login or tokens, secrets, user input, HTTP handlers, file upload, shell or exec, SQL, or payments, before you report it done.
---

# Security check

Original skill for AI Agent World. Go through the diff once per item; note only
what applies.

- **Secrets.** None in code, tests, logs, errors or the diff. Read from env or a
  secret store. Never print a token or auth header; redact when quoting output.
- **Input.** Everything from a user, file, URL or another service is untrusted:
  validate type, length and range at the entry; reject, do not repair.
- **Injection.** SQL with parameters, never string joins. No user text in a shell
  command line: pass arguments as a list, no `sh -c`. Escape output for its
  context (HTML, JSON, shell).
- **Paths and uploads.** Resolve and check a path stays under the allowed
  directory (no `..`, no symlink escape). Limit upload size and type; never
  execute or serve an upload from a trusted origin.
- **Auth.** Every endpoint checks who the caller is and that they may touch this
  object (not only that they are logged in). Fail closed. Compare secrets in
  constant time. Tokens expire and can be revoked.
- **Network.** Fetching a user-given URL: block internal addresses and
  redirects to them. TLS verification stays on.
- **Errors and logs.** Return a short message to the caller; keep detail in the
  log, without personal data or credentials.
- **Dependencies.** A new package: is it needed, maintained, from the right
  source? No install scripts you did not read.
- **Money and state.** Server computes amounts; operations that must not repeat
  carry an idempotency key.

Report each finding with file and line and the fix. If you found nothing, say
which items you checked.
