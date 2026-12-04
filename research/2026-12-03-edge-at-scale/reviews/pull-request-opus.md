# Adversarial review of PR #1514 (head cb21c0bec)

Reviewer: Opus, fresh context. Read-only: no edits, no GitHub comments, no
contact with any hosted edge.

## Real findings

### 1. Step g (systemd form) writes the private key into the directory step f ships off the host

`research/2026-12-03-edge-at-scale/handoff-hosted-edge.md:852`

```sh
sudo -u aether-edge aether-edge backup --with-key /var/backups/aether-edge/                # systemd form
```

Scenario: the operator follows the handoff top to bottom. Step f (lines
698-813) sets up hourly backups into `/var/backups/aether-edge` and an
off-host copy of them on the operator's own schedule ("never the key" is
only a requirement on the tool; the obvious tool syncs the directory).
Step g then runs the line above when no matching offline copy exists.
`backupCmd` (`cmd/aether-edge/data.go:125-155`) writes
`edge-v<N>-<stamp>.db.key`, the unencrypted Ed25519 private key, into
that same directory. Step g keeps it there while the operator encrypts
it, moves it offline and checks the fingerprint, which can run past an
hourly boundary. The next off-host copy then carries the signing key off
the host, unencrypted, to the backup store; "whoever holds it can act as
the edge" (`docs/edge.md:1993-1995`). It also makes step f's own check
(`grep -c '\.key$'` prints `0`, line 807) fail in between.

The Compose form of the same step (line 853) writes to
`<data dir>/backups/`, which step f does not ship, so only the systemd
form has the fault.

Fix: in the systemd form write the key copy outside the shipped
directory, as the Compose form does:
`sudo -u aether-edge aether-edge backup --with-key /var/lib/aether-edge/backups/`
(and say "in either form it is under `<data dir>/backups/`" at line 857-858);
or add to step f's off-host requirements "exclude `*.key`".

## Checked, no finding

Handoff, line by line:

- 1.1: `systemctl is-active`, `docker ps --filter`, `docker inspect ...
  Mounts` match the runbook lines cited (165-166, 263). `compose.yaml:44`
  (`./data`), `aether-edge.service:12` (EnvironmentFile), edge.md:1159
  (`--data`), :1160 (`127.0.0.1:9464`) match. Name-only greps (`-o` up to
  `=`/`:`) print no values; commented Compose lines are not matched.
  `systemctl is-enabled ...` matches runbook:193.
- A2: every metric name exists exactly as grepped
  (`cmd/aether-edge/metrics.go`: `aether_edge_servers{state=...}`,
  `aether_edge_splices`, `aether_edge_relayed_bytes_total`,
  `aether_edge_egress_month_bytes`, `aether_edge_throttled`,
  `aether_edge_carried_connections{relay=...}`). `nsenter` form matches
  runbook:570-576. `healthcheck --ready --json` exists
  (metrics.go:162-166) and its report has `.servers`
  (metrics.go:117; used the same way in edge-update.sh:329-332).
- A3: `EGRESS_BUDGET` line in env file / `compose.yaml:23`.
- A4: `backup <dir>/` and `backup -` exist (data.go:98-185); `-` refuses
  `--with-key`. Copies go to `/var/backups/aether-edge`, not the live data
  dir. Table/column names (`servers.access_policy`, `egress(month,bytes)`,
  `directory_entries(kind, server_id)`, `kind = 'member'`) exist in
  `internal/edge/store/edgestore.go:204-234` and servers.go:294. Queries
  run with `-readonly` on the copy only.
- A5, A7: plain reads.
- A6 `fsync` probe: 200 x 4 KiB = 819200 bytes = 800 KiB, as stated.
  The scratch dir is never one of the names checkDataDir guards
  (owner_unix.go:55); each run removes its file and the last `rm -r`
  removes the directory, so a failed `dd` still ends clean.
- A8/A9: every quoted updater message exists (edge-update.sh:366, 369,
  486, 502/506, 521, 587, 635, 661). `updating` is logged after the
  pre-update backup (record_pre_state, line 657-661), so T covers compose
  up (`--wait-timeout 180`, line 446), the fingerprint check and the 5 s
  poll (lines 360-374): the "upper bound at 5 s resolution" reading holds.
- A13: column 2 = STATE, column 5 = DEVICES (admin.go:200, :253); login,
  email and ids print `-` when empty and contain no spaces, so the awk
  column count is right. `--data` after the subcommand is parsed
  (admin.go:95-97).
- B.a: config path and precedence match edge-update.sh:75-78 and 89-91;
  the file is sourced after the environment, so its values win (env.example
  lines 1-3). Validation (lines 93-97) runs before mode dispatch, so
  `--check` reports a bad value; `--check` never finishes an interrupted
  switch (lines 773-774) and exits before switching (642-645), so it
  restarts nothing. The verification snippet is the runbook's (195-201)
  with the three names swapped; quoting expands correctly. Ceiling
  arithmetic: 2(180+300+W)+pb < 3600 gives W < 1320 - pb/2, correct (and
  conservative: revert passes 0 as the server count, line 492/440, so a
  rollback never waits SERVER_WAIT). Tolerance rounding matches 524-532.
  Measurement table matches evidence/03-growth-model.md:1067-1072.
- B.b: `OnFailure=` drop-in matches the unit comment (lines 6-7) and the
  docs' drop-in form; `daemon-reload` restarts nothing.
- B.c: quotes edge.md:1845-1848 exactly.
- B.d: `checkend 1814400` = 21 days, as stated; healthz `ok` per
  edge.md:1861-1862; retired hosts answer `/healthz` per
  edge-retire.md:1022-1023.
- B.e restore drill: `restore` creates and checks only `--data`
  (checkDataDir creates the scratch `data`, owner_unix.go:36-41), takes
  locks in the scratch dir, never touches the live data dir. Compose form
  runs the pinned digest with `--network none`, image USER 65532
  (images/edge/Dockerfile:48), the anonymous VOLUME is removed by
  `--rm`, the live key is mounted read-only, the backup copy is chowned to
  65532 so StageRestore can read it. Success messages match
  data.go:279-287. The scratch dir (holding a key copy) is removed with
  `rm -r`.
- B.f: the scheduled job never passes `--with-key`; systemd form uses
  the docs' command; Compose script writes to `.tmp` then renames; timer
  syntax valid; rotation glob matches both naming schemes
  (`edge-v<N>-<stamp>.db`, `edge-<UTC>.db`). Only finding 1 above puts a
  key into the shipped directory.
- B.g: `ssh-keygen -y -f <key> | ssh-keygen -lf -` prints only the
  fingerprint; matches edge-retire.md:1073-1082 and runbook:356-374.
- B.h: says it restarts the edge; matches edge.md:391-398, 72-81,
  2012-2016; updater-off commands are edge-retire.md:1084-1095.
- Restarts: no step but h (written, not run) restarts the edge; c reloads
  nginx and says so.

Plan decisions (opening + section 3): each "Decided" equals its "Pick";
"1 to 3 and 5 to 10 decided, 4 waits for readings" matches; steps 3, 4,
5 approved maps to decisions 2(b), 5(b) and section 2's step 4; decision
3(b) and 7(b) map to step 2 (the owner's, via the handoff). Consistent
with sections 1, 2 and 7.

Hygiene:
- `sh scripts/public-audit.sh`: PASS.
- `go build ./...`, `go vet ./...`: clean.
- `python3 research/2026-12-03-edge-at-scale/model/model.py --check`:
  `check: ok (40 hand-computed values)`.
- Go under `research/`: every `measure/*.go` has `//go:build edgescale`;
  `reviews/experiments/*` have their own `go.mod`; `go list ./...` lists
  no research package.
- No binary files (`git diff --numstat` has no `-` rows; 183 files, all
  text).
- Grep for person names, the git login, session/branch ids, home paths,
  non-loopback/non-private IPs: none. The hosted edge's host names appear
  only in `evidence/COLLECTOR-RULES.md:3,48-49` as hosts *not* to probe;
  they are the project's public service names and already on `main` in
  `docs/edge.md` and other docs.
- "Aether" in prose: none; `aether` only inside code spans (commands,
  units, metric names).

## Not findings (noted, no change required)

- Handoff line 575 says the host names are in settings "found in 1.1",
  but 1.1 prints names only and does not list `SIGNIN_ORIGIN`,
  `RELAY_ORIGIN` or `ORIGIN_PAIRS`; the operator reads the file for the
  values anyway. Wording.
- Lines 23-24 say "two readings take a backup copy"; only A4 does in part
  A (B.e takes the other). Wording.
- If `AETHER_EDGE_DATA` is set in the systemd form, commands without
  `--data` fail loudly on the default directory; the hosted edge's form is
  unknown and the unit's `StateDirectory` makes the default the norm.
- Decision 9(b) (setup lists `approved-devices` first) is a code change
  not in "steps 3, 4 and 5 approved to build"; the decision itself is
  unambiguous.
