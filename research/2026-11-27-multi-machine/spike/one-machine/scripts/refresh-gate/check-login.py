#!/usr/bin/env python3
# A4. Runs where the home is (python3 -I check-login.py <claude|codex> <home> [<before-digest>]).
# Checks the login file an agent left after a refresh, without printing any
# token: whether it exists and parses, whether the fields a login needs are
# there and non-empty, its sha256 prefix (compare with the one before the
# run: "changed" means a refresh was written), and what a cut can leave
# beside it (temp files, lock directories or files). Exit 0 only when the
# file parses and has its fields.
import hashlib
import json
import os
import sys

agent, home = sys.argv[1], sys.argv[2]
before = sys.argv[3] if len(sys.argv) > 3 else ""
rel, need, leftovers = {
    "claude": (".claude/.credentials.json", [("claudeAiOauth", "accessToken"), ("claudeAiOauth", "refreshToken"), ("claudeAiOauth", "expiresAt")],
               [(".claude", ".credentials.json.tmp."), (".claude", ".oauth_refresh.lock"), (".claude", ".storage-write.lock"), ("", ".claude.lock")]),
    "codex": (".codex/auth.json", [("tokens", "access_token"), ("tokens", "refresh_token"), ("last_refresh",)],
              [(".codex", ".auth-")]),
}[agent]
path = os.path.join(home, rel)
ok = True
try:
    raw = open(path, "rb").read()
except OSError as e:
    print("login: missing (%s)" % e.strerror)
    sys.exit(1)
digest = hashlib.sha256(raw).hexdigest()[:12]
print("login: %d bytes, sha256 %s%s" % (len(raw), digest, "" if not before else (", changed" if digest != before else ", unchanged")))
try:
    data = json.loads(raw)
except ValueError as e:
    print("login: does not parse: %s" % e)
    sys.exit(1)
for keys in need:
    v = data
    for k in keys:
        v = v.get(k) if isinstance(v, dict) else None
    present = v not in (None, "")
    ok = ok and present
    print("field %s: %s" % (".".join(keys), "present" if present else "MISSING"))
for d, prefix in leftovers:
    for name in sorted(os.listdir(os.path.join(home, d))):
        if name.startswith(prefix):
            print("left beside it: %s" % os.path.join(d, name))
sys.exit(0 if ok else 1)
