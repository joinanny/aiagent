#!/usr/bin/env python3
"""Mutate a COPY of web/relay/src so that the client does not honour a revoke (used by
AIAGENT_INTEROP_MUTATE=node-revoke in scripts/relay-interop.sh to show the matrix turning red).
Usage: relay-interop-mutate.py <copy of src>. Exits 1 when a mutation no longer applies."""
import sys, pathlib

src = pathlib.Path(sys.argv[1])
p = src / "client.mjs"
s = p.read_text()
edits = [
    # a 401/403 inside the session is no longer "revoked"
    ("if (res.status === 401 || res.status === 403) {", "if (false) {"),
    # the stream's E_REVOKED no longer marks the client revoked
    ("onRevoked: () => { dropConnection(); set('revoked', { class: 'events' }); },", "onRevoked: () => {},"),
]
for old, new in edits:
    if s.count(old) != 1:
        print("mutation no longer applies:", old, file=sys.stderr)
        sys.exit(1)
    s = s.replace(old, new)
p.write_text(s)
