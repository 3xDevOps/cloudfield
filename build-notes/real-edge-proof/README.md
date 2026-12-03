# Real-process edge proof

The proof the liaison asks for before an edge pull request is marked ready:
the real `aether-edge`, `aether-server` and `aether` binaries, each its own
process on loopback with test data only, and a transcript of the real
commands and their output. A test inside `internal/edge/edgetest` is not this
proof.

## The one command

The script expects to live at `/tmp/edge-build/real-edge-proof/` and a clone
of this repository at `/workspace` (`R` and `REPO` at its top). Copy it there
first:

```sh
mkdir -p /tmp/edge-build/real-edge-proof
cp -r build-notes/real-edge-proof/run-proof.sh build-notes/real-edge-proof/fakegh /tmp/edge-build/real-edge-proof/
bash /tmp/edge-build/real-edge-proof/run-proof.sh origin/<branch> /tmp/edge-build/real-edge-proof/proof-<n>.md [options]
```

It fetches the ref, builds the three binaries from a worktree of it with
`GOTOOLCHAIN=go1.26.11` into `bin/<sha12>/`, builds `fakegh`, runs every
step, tears down every process it started and exits non-zero if a step
failed. The transcript ends with `Every step above passed.` or the list of
failed steps. It needs `git`, `go`, `curl`, `openssl` and unprivileged user
namespaces (`unshare -rm`). 100 to 200 s on 8 CPUs.

Always run: start fake GitHub, the edge and the server (1); a client signs
in through the edge's device flow, claims the server and runs `aether
status` and `git push`/`ls-remote` through the edge (2); the edge restarts
while a relayed connection is open, and a new connection succeeds after (3);
an admin revokes a device and its live relayed connection closes (4).

## Options

| Option | Adds |
| --- | --- |
| `--device-limit` | 5: one device opens more relayed connections than its limit; the next is refused, and admitted again once one closes |
| `--backup-restore` | 6: `aether-edge backup` while the edge runs, restore, then origin/main's edge on the restored data directory (rollback) |
| `--regional-two-keys` | 7: `aether-edge relay` as its own process; the edge key alone, two keys, two wrong keys, malformed key lists, origin/main's relay on a two-key value, and an edge restart while the relay carries a connection |

## What stands in

- GitHub is `fakegh` (this directory) on a `127.77.x.1:443` address with a
  throwaway CA; the edge runs in its own user and mount namespace whose
  `/etc/hosts` maps github.com and api.github.com there. Nothing reaches
  GitHub.
- The person's browser is `curl` with a cookie jar.
- The edge and relay serve plain HTTP on loopback (`--dev-listen`).

## What it does not show

- TLS, a reverse proxy, public DNS, or the hosted edge's host, size or
  configuration.
- Sessions: the server runs without Docker, so none can start; relayed SSH
  carries the control channel and git only.
- Load: one server, one or two devices.
- The updater (`scripts/edge-update.sh`) and its rollback.

## Before committing a transcript

The script replaces the claim secret with `<claim-secret>`. Throwaway public
keys, key fingerprints, device-flow user codes, account ids (`acct_...`) and
member ids (`mem-...`) are printed as they are: replace them with `<key>`,
`<code>`, `<account id>` and `<member id>` before anything leaves the
sandbox, as the three transcripts here were.

## Transcripts here

| File | Pull request | Ref, options |
| --- | --- | --- |
| `proof-1629.md` | #1629 | `origin/perf/edge-store-writer` at `25c2b0ef3`, `--backup-restore` |
| `proof-1635.md` | #1635 | `origin/perf/edge-conn-index` at `4b5590fd1`, `--device-limit` |
| `proof-1657.md` | #1657 | `origin/feat/regional-two-keys` at `c339e1bb7`, `--regional-two-keys` |
