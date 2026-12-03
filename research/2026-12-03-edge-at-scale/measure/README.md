# Edge cost measurements

Research harness for `evidence/02-measurements.md`. It runs a real edge
(`internal/edge/service` + `internal/edge/relay`, built as
`cmd/aether-edge/main.go` `serve` builds them) and a real regional relay
(`internal/edge/regional`) as child processes on loopback, and drives them
with fake servers and clients that speak `internal/edge/proto`.

It contacts nothing outside this machine. Every listener and every dial is a
loopback address. No GitHub sign-in runs: the OAuth URLs point at
`127.0.0.1:1` and are never called.

Every Go file carries `//go:build edgescale`, so `go build ./...`,
`go vet ./...`, lint and tests in the repository do not see them.

## Rerun everything

```sh
sh research/2026-12-03-edge-at-scale/measure/run-all.sh
```

It builds `/tmp/edgescale-bin/edgescale`, then runs, in this order:

1. `batch-disk.sh` (CPUs 6 and 7, `edge.db` on `/tmp`) and `batch-cpu.sh`
   (CPUs 0 to 5, `edge.db` on `/dev/shm`) side by side.
2. `after.sh`: the CPU, set-up, enrollment and store runs again, one at a
   time, plus `signin` (sign-in cost against the number of accounts), `real`
   (the unmodified `aether-edge serve --dev-listen` binary) and the runs the
   kernel socket estimate is read from (`idle-alone`, `splice-alone`).
3. `storms.sh` and `storms2.sh`: restart storms, one at a time, the edge
   child on CPUs 6 and 7.
4. `profile-setup.sh`: a CPU profile of the edge during set-ups on ext4.
5. The verifier's reruns into `out/verify/`: `verify-quick.sh`,
   `verify-spot.sh`, `verify-storms.sh` and `verify-storms2.sh` (the
   storms with the real agent's messages, which the plan's restart
   figures rest on), `verify-logcounts.sh`, and `plan.py` into
   `out/verify/signin-plan.txt`.
6. `summarize.py`, `stormsummary.py`, `steal.py` into `out/summary.txt`,
   `out/storm-summary.txt`, `out/steal.txt`, and `stormsummary.py` again
   into `out/verify/storm-summary.txt`.

It needs 8 CPUs, `taskset`, about 6 GiB of free memory and about three
hours, plus up to 42 minutes for the verifier's 14 storms (3 minutes
each at most). Raw output lands in `out/*.jsonl`, one JSON object per line, each
with the time and the machine's `/proc/stat` CPU line; `out/batch-*.log`,
`out/after.log` and `out/storms.log` list the commands and any failure. The
edge children's logs go to `/tmp/edgescale-logs` (too large to keep);
`logsummary.sh` reduces one to counts, and the storm scripts save that as
`out/<name>.logsummary.txt`.

`check-repo.sh` shows that `go build ./...` and `go vet ./...` pass and do
not see this directory.

A storm that does not recover leaves an edge holding gigabytes; `storm`
gives up after `-limit` (3 minutes) or at `-rss-guard` (3 GiB) and kills its
edge. The first storm attempt, in the batches, had neither and was killed
by hand: `out/storm-ext4-drain.jsonl`, `out/storm-tmpfs-drain.jsonl` and
`out/storm-tmpfs-kill2.jsonl` hold only its environment record, and
`out/*.batch.logsummary.txt` what its edge logs showed.

## Files

| File | What |
| --- | --- |
| `main.go` | commands, JSON-lines output |
| `child.go` | the edge and regional relay child processes, their `/stats` |
| `fake.go` | seeding `edge.db`, fake servers, fake clients |
| `cmds.go` | `idle`, `splice`, `cpu`, `setup`, `enroll`, `relay` |
| `storm.go` | `storm`: restart with the agent's backoff |
| `db.go`, `signin.go` | `db`, `signin`: the store alone |
| `real.go` | `real`: idle-server memory of the unmodified binary |
| `prof.go` | CPU profile of a child, with `EDGESCALE_CPUPROFILE` set |
| `build.sh`, `batch-*.sh`, `after.sh`, `storms.sh`, `storms2.sh`, `profile-setup.sh`, `run-all.sh` | the runs |
| `summarize.py`, `stormsummary.py`, `steal.py`, `logsummary.sh` | reading the output |
| `check-repo.sh` | the repository's build and vet do not see the harness |
| `verify.go` (`writes`), `verify-*.sh`, `fsync.py`, `plan.py` | the verifier's reruns, into `out/verify/`; `storm -agent-msgs` sends the real agent's owner report and directory after ready |

## What the harness does in place of the product

- Accounts, devices and claimed servers are written to `edge.db` with the
  store's own methods (`SignIn`, `RecordClaim`, `CreateDeviceAuth`,
  `DecideDeviceAuth`, `RedeemDeviceAuth`) through a second handle
  (`edgestore.OpenCurrent`), not through the sign-in pages. Each server has
  its own account as owner, so no server is unclaimed and no claim is made
  over the wire: the limit of 3 unclaimed servers per address and the claim
  rate limits never apply.
- A fake server keeps the control channel the way
  `internal/edge/agent/session.go` does (challenge, hello, ready, ping every
  20 s, pong, open → open_result → data socket) and reconnects with the
  backoff of `internal/edge/agent/agent.go` `Run`. It runs no sshd; a data
  socket is a byte sink or source.
- A fake client dials `/v1/connect/<server id>` with a device token. No SSH
  runs inside the stream; the bytes are zeros.
- With `-tls` the child wraps its listener as `serve` does
  (`tls.NewListener(rl.Listener(ln), cfg)`), with a self-signed ECDSA P-256
  certificate in place of ACME. Clients dial from 200 loopback source
  addresses (`127.1.0.x`), because that listener admits 1024 connections
  per address.
- A child reports its own `runtime.MemStats`, `/proc/self/status` and
  `getrusage` on a second loopback listener (`/stats`). That listener and
  its handler are the only code in the child that the product does not have.
