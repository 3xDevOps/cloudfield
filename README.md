# Proof of #1482 on a running Cloudfield

Two private servers in one session sandbox, each started with the
verify-cloudfield helper (branch `skills/verify-cloudfield`): one built from
`main` at 96d9efdb1, one from the pull request's head at 79d27ae72
(`scripts/build.sh`). Each ran sessions of the mock agent in `busybox:1.36`
containers on the sandbox's own Docker. The agent ran the real
`cloudfield-internal report` inside its session through the mock agent's
`run:` prompt.

## What was planted, and where

- **A fake GitHub** (`scripts/fakegh.go`) answering over TLS on
  127.0.0.1:443. It copies the answers of the fake in
  `internal/watch/pr_test.go` for a made-up repository `acme/app`:
  - #7: `mergeable: false`, `mergeable_state: "dirty"`, head `1111111…`,
    no check runs, no check suites, no commit statuses.
  - #8 (control): `mergeable: true`, `mergeable_state: "blocked"`, head
    `2222222…`, one check run `CI gate` `in_progress`.
  - Base branch `main` requires the check `CI gate`.
- **A made-up gh credential** (`made-up-proof-credential-not-a-github-token`,
  login `octocat`) written to `.config/gh/hosts.yml` in the test member's
  home on each private server (`scripts/plant-cred.sh`). No real token was
  copied anywhere.
- **The boundary: the server's HTTP requests to api.github.com.** The server
  binaries are the unmodified `make build` output. Only how the server process
  starts changed: `scripts/harness-ghns.diff` makes the helper's harness start
  the server through `scripts/ghns`. `ghns` runs the server in a private mount
  namespace where `/etc/hosts` maps api.github.com to 127.0.0.1
  (`scripts/hosts`), with `SSL_CERT_FILE` set to a test CA that only that
  process trusts. It `exec`s in place, so the pid is the server's. No other
  process on the machine saw either change: the sandbox's own requests still
  reached the real api.github.com. Every request the servers sent is in
  `logs/fake-github-requests.log`; its first line (08:17:14) is a curl probe
  made before any server read it.

Everything else was real: the server, the dashboard gateway, the sessions in
containers, the CLI inside the session, the dashboard in Chromium.

## The fake copies real values

`real-github-values.txt`: read-only `gh api` calls at 2026-12-03T08:12Z on
kubernetes/kubernetes#141079, an open pull request that conflicts with its
base: `"mergeable":false,"mergeable_state":"dirty"`, 0 check runs, 0 check
suites. Its head has one commit status (`tide`, Prow's merge-pool status),
which the fake does not copy.

## What it shows

| Server | Wait | At once | Later |
| --- | --- | --- | --- |
| `main` 96d9efdb1 | `pr:acme/app#7:checks@1111111…`, reported 08:18:32Z | pending, summary `checks 0 passed on head commit 1111111 (required checks); required checks not reported: CI gate` | the same at 7m36s (`main-pending-7m-*.png`) and still pending at 18m23s (`transcripts/main-cli-18m.txt`); no wake |
| head 79d27ae72 | the same, reported 08:27:49Z | pending, summary adds `acme/app#7 read as conflicting with its base branch since 2026-12-03T08:27:50Z, and GitHub starts no pull_request workflow while it conflicts` (`head-pending-0m-*.png`) | resolved `conflicting` and woke the session at 08:32:57Z, 5m07s after the first conflicting read (`head-resolved-*.png`, `transcripts/head-wake-inbox.txt`) |
| head 79d27ae72, control | `pr:acme/app#8:checks@2222222…`, reported 08:28:02Z | pending, `checks 0 passed, 1 pending on head commit 2222222 (required checks)` | the same at 8m25s (`control-pending-8m-*.png`, `transcripts/control-cli-8m.txt`) |

## What it did not prove

The server's own read of real GitHub: every answer came from the fake. Only
the field values were compared with a real conflicting pull request, by the
read-only call above. Whether GitHub's ETag for a pull request changes when
only its mergeability changes was not exercised.
