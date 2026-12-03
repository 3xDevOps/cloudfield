#!/usr/bin/env python3
# A4. Runs where the home is (python3 -I force-window.py <claude|codex> <home>).
# Makes the login in <home> due for a refresh at the agent's next start, so
# two agents started together refresh it at once, and changes nothing else:
#   claude  ~/.claude/.credentials.json  claudeAiOauth.expiresAt = now - 1 s
#   codex   ~/.codex/auth.json           the exp claim of tokens.access_token set
#           to now - 60 s (header and signature kept: Codex reads the
#           claim without checking the signature, as the mock run shows),
#           and last_refresh = 2020-01-01T00:00:00Z. last_refresh alone did
#           not make Codex 0.173.0 refresh (raw/a4-run1/codex-*). The
#           vendor then gets the untouched refresh token; whether it
#           accepts a refresh for an access token that is not expired on its
#           side is not shown without a real login.
# Written as the agents write it (temp file, fsync, rename), with the old
# file's mode and owner. Prints no token, only what it changed.
import base64
import json
import os
import sys
import time

agent, home = sys.argv[1], sys.argv[2]
path = os.path.join(home, {"claude": ".claude/.credentials.json", "codex": ".codex/auth.json"}[agent])
with open(path) as f:
    data = json.load(f)
if agent == "claude":
    data["claudeAiOauth"]["expiresAt"] = int(time.time() * 1000) - 1000
    what = "claudeAiOauth.expiresAt"
else:
    head, payload, sig = data["tokens"]["access_token"].split(".")
    claims = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))
    claims["exp"] = int(time.time()) - 60
    payload = base64.urlsafe_b64encode(json.dumps(claims).encode()).decode().rstrip("=")
    data["tokens"]["access_token"] = ".".join((head, payload, sig))
    data["last_refresh"] = "2020-01-01T00:00:00Z"
    what = "tokens.access_token exp and last_refresh"
st = os.stat(path)
tmp = path + ".force-window.tmp"
fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, st.st_mode & 0o777)
with os.fdopen(fd, "w") as f:
    json.dump(data, f)
    f.flush()
    os.fsync(f.fileno())
os.chown(tmp, st.st_uid, st.st_gid)
os.rename(tmp, path)
print("forced a refresh window: %s set in %s" % (what, path))
