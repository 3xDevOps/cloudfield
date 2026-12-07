# Track A progress

Scope was cut by the lead mid-run: track A here covers the server install
and A1 only. A2, A3 and A4 are NOT started; another agent continues them
from this file.

## Helpers (run in the lead's sandbox, from this directory)

The machine's public address is read from `/tmp/mm/spike/a-host` (kept out
of this directory on purpose) or `SPIKE_HOST`.

| Script | Does |
| --- | --- |
| `scripts/h.sh '<cmd>'` | run a command on `<host>` as `cf` |
| `scripts/h.sh -f <script> [args]` | copy a script over and run it with `sudo sh` |
| `scripts/h.sh -u <script> [args]` | the same as `cf` |
| `scripts/h.sh -c <local> <remote>`, `-g <remote> <local>` | copy to, from |
| `scripts/bg.sh <unit> <script> [args]` | run a script as root in a transient systemd unit; log `/var/lib/aether/spike/log/<unit>.log` |
| `scripts/bgcf.sh <unit> <script> [args]` | the same as user `cf` (has the linked client and sudo) |
| `scripts/waitunit.sh <unit> [lines]` | wait for such a unit to end, print the end of its log |

## What is installed where, on `<host>`

- Source: `/var/lib/aether/build/cloudfield`, detached at `origin/main`
  (commit in `raw/01-build.log`). The data directory is `root 0700` since
  the server started, so `cf` reaches the build only with sudo.
- Built there by `scripts/01-build.sh`: `dist/aether-server`, `dist/aether`,
  `dist/acp-mock` (`./internal/acphost/acpmock/agent`), and
  `dist/aether-vmlinux-x86_64` from `make kernel`. No dashboard:
  `web/dist/index.html` is a placeholder so the embed compiles.
- Installed: `/usr/local/bin/aether-server`, `aether`, with the links
  `cloudfield-server` and `cloudfield`; kernel at
  `/usr/local/lib/aether/vmlinux`; Docker from Ubuntu's `docker.io`.
- `scripts/02-install.sh`: `cloudfield-server install --session-runtime vm
  --agent-update=false --agent-definitions <json>`, then
  `systemctl enable --now aether-server`. Config `/etc/aether/server.conf`,
  data `/var/lib/aether`, SSH on `:2222`. The server's unit is in
  `system.slice`; `aether.slice` holds only `aether-vm-<run id>.service`.
- `scripts/03-member.sh` (as `cf`): a key in `~cf/.ssh/id_ed25519` made on
  the machine, `cloudfield link 127.0.0.1:2222` (first link = super admin,
  display name `admin`), workspace `demo` from the repository `~cf/demo`
  (`agent.sh`, `README.md`), pushed to the server.
- `scripts/04-mock-home.sh`: `acp-mock` into the member home at
  `/var/lib/aether/homes/<member id>/.local/bin/`. The home exists only
  after the member's first session, so launch one first. The home must be
  owned by 1000:1000; the script copies the home's owner.
- `scripts/05-codex-background.sh`: the final agent definitions (below) and
  a stub `codex` beside `acp-mock`.
- Not installed: any real agent CLI, any login.

## How a mock-agent session is launched on a real server

The server's `agent-definitions` option (JSON, `/etc/aether/server.conf`)
replaces the commands of three agent names with the repository's mocks:

```json
{"fake":{"TUIArgs":["sh","/workspace/agent.sh","{task}"],"HeadlessArgs":["sh","/workspace/agent.sh","{task}"]},
 "claude":{"ACPArgs":["sh","-c","exec \"$HOME/.local/bin/acp-mock\""]},
 "codex":{"TUIArgs":["codex","{task}"],"HeadlessArgs":["codex","exec","{task}"],"ACPArgs":["acp-mock","codex"]}}
```

| Mode | Command (as `cf` on `<host>`) | What runs in the VM |
| --- | --- | --- |
| Standard | `cloudfield session "ticks 230" --agent fake --mode standard` | `sh /workspace/agent.sh "ticks 230"` in the session's PTY |
| Background | `cloudfield session "ticks 230" --agent fake --mode background` | the same, one-shot, no bridge |
| Enhanced | `cloudfield session 'run sh /workspace/agent.sh "ticks 230"' --agent claude --mode enhanced` | the ACP mock behind the keeper and bridge, as `internal/scheduler/kvm_test.go` sets it up; a prompt starting `run ` makes the mock run that shell command and stream each line as agent text |
| Background over ACP | `cloudfield session 'run sh /workspace/agent.sh "ticks 230"' --agent codex --mode background` | the mock with its codex fixture; the server takes the ACP path because it finds `codex` and `acp-mock` in `~/.local/bin` (`scheduler.backgroundACP`) |

`agent.sh` (`scripts/agent.sh`, committed in the test repository) prints
`tick <i> <guest clock>` once a second and appends it to
`/workspace/ticks.log`, so a turn streams output and the git watch has an
uncommitted change. Other mock prompts: `internal/acphost/acpmock/acpmock.go`
(`Prompt...` constants: `wait`, `run a long tool`, `demo`, ...).

Useful while a session runs: `cloudfield sessions [<id>]`, `cloudfield logs
[--follow] <id>`, `cloudfield ssh <id> <cmd>`, `cloudfield attach
--read-only <id>` (needs a terminal: wrap in `script -qfc`), `cloudfield
timeline --run <id> --jsonl`, `cloudfield kill <id>`. The server's copy of a
session's snapshots: `sudo git
--git-dir=/var/lib/aether/checkouts/<id>.diffsnap rev-parse
refs/aether/latest`. A VM's freeze flag:
`/sys/fs/cgroup/aether.slice/aether-vm-<id>.service/cgroup.freeze`
(`cgroup.events` has the effective `frozen`); the slice's:
`/sys/fs/cgroup/aether.slice/cgroup.freeze`.

## A1

- `scripts/a1-run.sh <label> <unit|slice|none> <seconds> [restart]` is one
  run; `scripts/a1-all.sh` is the series. Results on the machine in
  `~cf/spike/a1/<label>/`, copied to `raw/a1/<label>/`.
- `scripts/fetch-a1.sh` copies and scrubs the results; `scripts/a1-summary.sh`
  writes the digest (`raw/a1/summary.txt`). `scripts/a1-followup.sh` holds
  the follow-up runs that were not made.

## Decisions

- No dashboard build on the machine (no Bun/Node there).
- Enhanced uses the name `claude` with the mock as its adapter, as the
  repository's own KVM test does, so the session is set up as a Claude Code
  session is (keeper, bridge). `--agent-update=false` so the server does not
  try to install a real CLI.
- Server defaults kept otherwise (idle sleep 5 min for VMs, stall 10 min).
- Clients for "terminal attach": a `cloudfield ssh` exec stream on every
  session, a read-only PTY attach on the Standard one, `logs --follow` on
  the ACP ones.
- Raw files are scrubbed of the machine's host name, addresses and key
  fingerprints before they land in `raw/` (`scripts/scrub.sh`).

## Continuation agent (2026-12-03, from 04:20 UTC)

Order the lead set: A3, then A1 follow-ups (a to e) under the lock, then
A2, then A4. Log, newest last:

- A3 done without the lock (plain processes in `~cf/a3/` on `<host>`,
  nothing of the server touched): `scripts/a3-install.sh` (once), then
  `scripts/a3-run.sh <claude|codex|opencode>` from the sandbox. Raw in
  `raw/a3/<agent>/`. Decision: a local HTTPS proxy
  (`scripts/a3-oauthproxy.py`, its own test CA, in `~cf/a3/ca` on the
  machine only) answers the vendors' token endpoints with test tokens, so
  the refresh write itself was observed with planted fake logins; no real
  login, nothing left the machine.
- 04:55 took `/tmp/mm/host2.lock` (the verifier's `cfverify-baseline` had
  ended). Started `a1-followup` (`scripts/a1-followup.sh all`, ~25 min).
  Done: `a1-followup` (F1, R-slice-30, -60, -300-long), `a1-r2` (first
  attempt aborted with `scripts/a1-abort.sh`: its status probe asked
  frozen guests and stretched the freeze; fixed and run again),
  `a1-rtime-4`, `a1-rtime-8`, `a1-2e`. Issue #1496 opened for 2e.
- A2 done (`scripts/a2-brake.sh 11500`, run-memory raised to 12 GiB by
  `scripts/a2-config.sh raise`, put back by `restore`; the server's
  `/etc/aether/server.conf` is as before). The first A2 start was aborted
  while launching; one of its sessions (`run-gw74evssyw`) launched anyway,
  sat in A2's runs as a fourth VM and was killed after.
- 06:08 lock released. Nothing of this track runs on the machine; slice
  thawed; no session VM; config as the first agent left it.
- A4 done as far as it goes without a spare login:
  `scripts/refresh-gate/mock-fetch.sh` ran the six mock scenarios as plain
  processes in `~cf/a4/` (no lock, nothing of the server touched); raw in
  `raw/a4/` (first Codex attempt in `raw/a4-run1/`). Decision: the mock
  Codex cut uses a `TRIGGER_CMD` on the proxy's log, since Codex's temp
  file appears only after the request. The script for the real Refresh gate
  was not run and is not in this record; it is in a separate pull request,
  to be linked from #1423.
- Final state: track A complete except what README.md lists as not shown.
  Nothing of this track runs on `<host>`; lock not held; server config as
  the first agent left it. Scratch homes with fake logins and the test CA
  remain in `~cf/a3/` and `~cf/a4/` on the machine.

## State (left by the first agent)

- Install (01 to 05): done.
- A1: done. The series `a1-all` ran once, complete: baseline, unit-30,
  unit-60, unit-300, slice-30, slice-60, slice-300, R-slice-300,
  R-unit-300, C-restart. Results in `raw/a1/`, table in `README.md`.
- A1 follow-ups NOT run: `sh scripts/bgcf.sh a1-followup
  scripts/a1-followup.sh all` (or `f1`, `r30`, `r60`, `r300`). It freezes
  `aether.slice` and restarts the server, so run it only when nobody else
  uses the machine. It was started once and stopped before its first
  freeze; its one session was killed and its directory removed.
- Nothing of this track runs on the machine now: no unit, no client, no
  open session of its own; `aether.slice` is not frozen; the server is up.
- Another job was on the machine when this track stopped:
  `cfverify-baseline.service` (`/tmp/cfverify-remote.sh`: sessions, timed
  restarts, a server update and a database copy). It is not this
  track's. After it, check `/etc/aether/server.conf`, the installed
  binaries and the member home before relying on the sections above.
- A2, A3, A4: done later by the continuation agent (log above).
