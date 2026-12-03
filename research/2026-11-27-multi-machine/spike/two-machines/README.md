# Track B: two machines

Results of the two-machine half of the spike in
`docs/plans/2026-11-27-multi-machine.md`. Run on 2026-12-03 on two cloud
machines in one private network (`<primary>` and `<host>`: 8 vCPU, 32 GiB,
Ubuntu 24.04, kernel 7.0, nested KVM, local NVMe as XFS), Cloud Hypervisor
v55.0, the guest kernel of release `v0.11.0-nightly.5`.

The measurements use a throwaway prototype on the branch
`spike/multi-machine-prototype` (head `b3a65d681`, on `main` at
`6f177c29b`). It is never merged and never a pull request.
[PROGRESS.md](PROGRESS.md) says how it is built and run, what it does and
what it does not do.

A first runner measured B1; a second runner measured B3, B4, B5, B6, B7
and B8 on the same branch (later commits; each section names what it
ran). B2 is another runner's (`../b2/`).

| Question | Verdict | Headline | What remains |
| --- | --- | --- | --- |
| B1 launch on the far machine | **Pass** up to 20 ms added each way, **fail** at 50 ms | 0.66 s remote against 0.61 s local and a 0.57 s local step total; the link adds 7 round trips | A whole launch (below) |
| B1 terminal echo | **Pass** at every delay | Remote p50 is the link's round trip plus 0.4 to 0.9 ms | Nothing |
| B1 bulk terminal output | No threshold was given: **number only** | 68.7 MiB/s local, 46.6 MiB/s remote, 5.2 MiB/s at a 10.6 ms round trip | The owner's factor |
| B2 heartbeat under load | Another runner's: `../b2/README.md` | | |
| B3 cut at the worst moment | **Pass** (48 of 48) after fixes to the primary's judgement of an interrupted call | Link cut or agent killed at 6 points of each of create, boot, save, restore (in 2 of the 24 cuts, boot at 621 ms and restore at 171 ms, the answer had already crossed, so 46 faults hit a call in flight): no VM lost or made twice, no saved memory dropped; a cut call is answered by the journal's repeat, a killed one as interrupted, and the primary redoes it | A cut that outlasts the grace period during an operation that outlasts it (the plan's "a freeze stops the clock"): not shown, not built. A checkout on a disk: not in these VMs |
| B3 "can a record read exited partway through a restore" | **Yes, shown** | The record reads `exited` for the first 136 to 148 ms of every restore, while the VM's unit is already active | Nothing |
| B4 the brake, two-machine half | **Pass** | Three 11 GiB VMs filling at up to 1.5 GiB/s on a 31.3 GiB host: the host's own brake froze all three 0.12 to 0.39 s after the first 200 ms sample under its floor (3.13 GiB) in the two rounds where the sample came first, and before the first such sample in the third (`raw/b4-run1.txt:17` and `:53`, `raw/b4-run1-mem.txt`, `raw/b4-run2.txt:20`, `raw/b4-run2-mem.txt`), also with the link cut; lowest MemAvailable 2.76 GiB; no OOM kill; the held VM stayed awake (875 echoes through the tunnel, p99 6.6 ms, none missed); heartbeats late at most 2.8 ms | The brake here only freezes; the scheduler's guard, which then saves VMs to free memory, has no host half in the prototype |
| B5 the primary's cost | **Numbers shown** (no threshold was given) | Idle VM about 0.6 ms CPU a minute, no memory growth; busy terminal 0.32 core; file service 24 to 30 MiB per VM; 1 GiB snapshot 6.4 s at 0.7 ms, 22.8 s at 40.8 ms, about 9.5 CPU s with `index-pack`. Git objects stream in 256 KiB chunks, not one call per 64 KiB: 44.9 MiB/s at 40.8 ms against 1.47 for terminal output | The real server's own per-session cost (store, events, dashboard) |
| B6 replay gate | **Fail as built, pass with request ids and kept results** | As built, an answer lost after the operation ran made an exclusive create fail with "File exists", an append write twice, and a rename fail with ENOENT. With ids and kept results all three returned what ran once, and a repeat whose result was lost for good failed with EIO and did not run again | Kept results live in the file service process; a restart of it loses them (that is the "lost for good" case) |
| B6 speed gate | **Fail as built at 20 ms each way, pass with a fix to the helper** | One round trip per file operation (stat 0.30 ms local, 11.1 ms at an 11.3 ms round trip, 41.5 ms at 40.9 ms); the mock agent started from the home and finished turns at 0 and 5 ms; at 20 ms it never started (helper's 10 s start limit) until the exec trampoline ran without async preemption: start 0.36 s, turn stand-in 1.9 s against 0.15 s | A real agent with a real model: no model available |
| B6 Refresh gate | **Fail** for a login shared by two VMs | Stand-in writers with each agent's locking (track A's A3), 2 × 300 updates across a 3 s cut: Codex-style `flock` kept 141 and 109 of 600 (the lock is per guest kernel); Claude-style `mkdir` lock 590 and 600; readers saw a renamed-in login cut short, even in one VM; the cut itself doubled nothing and left no lock. **The same faults with the home served locally, as main does today** (`flock` kept 293 and 101 of 600): main's home service has no lock calls | Real agents refreshing a real login (A4's spare login) |
| B7 suspend and return | **Pass as worded, with a stand-in for suspend; two faults** | Hook-frozen from before the "suspend" to the reattach (201 s); the ended VM was stopped and logged nothing after the hook at the clock log's 100 ms resolution. But the reattach's graceful stop of the frozen ended VM took 2 min 10 s with every VM frozen, and systemd's unit stop set the group's `cgroup.freeze` to 0 for 36 to 51 ms before the primary's thaw: the ended VM and every other VM could run then, and a 100 ms clock log cannot show whether any did, so "every VM frozen or stopped" is not shown for those milliseconds. `cgroup.kill` ends it with the group still frozen | A real suspend (monotonic clock stopped): needs a machine whose suspend returns by itself |
| B8 freeze the group | **Fail as first built, pass after a fix within the design** | The timer froze the group 30.06 to 30.08 s after the last heartbeat answer (8 of 8 with the fix: 3 with the agent killed, 5 with the link cut or stalled); the brake's per-VM thaw left the VM frozen; the firewall fallback cut a running VM's traffic 35.1 s after the last answer. First run: systemd's start limit had failed the timer, which the agent restarts every 2 s, and nothing froze | The fallback was shown with a stand-in for a freeze that cannot be confirmed (the timer writes nothing); a real unfreezable task was not produced |

## What stood in for what

- **The primary** is `spike-primary bench-remote`: it accepts the link,
  writes each call to a JSON journal before it sends it, and drives the VM
  with the unmodified guest client (`guest.Dial`, `Ping`, `Spawn`, `Wait`,
  `Attach`) on a Unix socket whose every connection is one SSH channel to
  the VM's vsock device on the host. No scheduler, no session, no agent.
- **The host** is `spike-host`: the unchanged VM engine
  (`internal/runtime/vm`) with real systemd units, numbered calls written
  to a journal before it acts, one SSH connection it dials.
- **A launch** is: `create`, `boot` (to the main process started), the
  first answer of the guest's helper to the primary, and `/bin/true` run
  to its exit. The image is `docker.io/library/ubuntu:24.04`, already on
  the machine, with 2 vCPU and 1 GiB, no checkout, no home, no setup
  script and no agent. The engine on the host makes the helper's boot
  calls on its own vsock; in the plan's cut the primary makes them through
  the tunnel, which adds round trips this number does not have. A real
  launch also stages a checkout, serves a home and starts an agent bridge,
  none of which is in it.
- **Local** is the same code with the engine in the measuring process on
  `<primary>` and the guest client on the VM's own socket
  (`spike-primary bench-local`).
- **The slow link** is the prototype's userspace proxy on `<primary>`
  adding a delay to each direction of its own port. It stands in for the
  fourth "slow link" machine, which is not needed for B1. It adds delay
  only: no loss, no jitter, no bandwidth limit.

## B1 numbers

Six launches per round; the terminal figures are taken on the last VM of
each round. "Link round trip" is the median of 50 SSH global requests timed
by the primary through the proxy. Launch figures are medians; the local
median leaves out the first launch, which rebuilt the helper disk (1025 ms).
Raw: `raw/bench-local-primary.json`, `raw/bench-remote.json`.

### Launch

The owner's threshold: a far launch takes at most twice the local step
total. The local step total (the engine's two step logs added, #1158) has a
median of 574 ms, so the limit is 1148 ms.

| | Link round trip | Launch | Of which `create` call | `boot` call | First ping | `/bin/true` | Against 2 × 574 ms |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Local | none | 608 ms | 11 ms | 563 ms | 3 ms | 22 ms | |
| Remote, no added delay | 0.26 ms | 658 ms | 17 ms | 616 ms | 4 ms | 22 ms | Pass (1.15 ×) |
| Remote, 5 ms each way | 10.6 ms | 735 ms | 28 ms | 621 ms | 36 ms | 52 ms | Pass (1.28 ×) |
| Remote, 20 ms each way | 41.0 ms | 954 ms | 59 ms | 659 ms | 128 ms | 112 ms | Pass (1.66 ×) |
| Remote, 50 ms each way | 101.4 ms | 1374 ms | 119 ms | 722 ms | 307 ms | 227 ms | **Fail** (2.39 ×) |

- The engine's own step total on the host is the same at every delay (605
  to 637 ms): the link adds only round trips. From the 0 ms and 50 ms
  rounds, (1374 − 658) / 101.1 ms is 7.1 round trips per launch: one per
  call (two calls), three for the first ping (channel, `CONNECT`, gRPC),
  two for the command.
- By that slope the launch reaches 1148 ms at a round trip of about 69 ms,
  35 ms each way. That is an interpolation between the 20 ms and 50 ms
  rounds, not a measured round.
- With no added delay the remote launch is 50 ms slower than local. About
  40 ms of that is the engine on `<host>` against the engine on
  `<primary>` (median `guest_boot` 511 ms against 470 ms);
  the two machines were not compared with the same local run, so the split
  between machine and link is not shown.
- Launch step logs of each launch are in the raw files (`create_steps`,
  `boot_steps`). `guest_boot` is about 80% of a launch on both machines.

### Terminal echo

1000 keys typed one at a time into `cat` on a raw terminal, each timed from
the write to the byte coming back, after 20 warm-up keys. The owner's
threshold: echo adds no more than the link's round trip plus 20 ms.

| | Link round trip | p50 | p99 | Max | Added at p99 against local p50 | Limit |
| --- | --- | --- | --- | --- | --- | --- |
| Local | none | 0.30 ms | 1.68 ms | 8.26 ms | | |
| Remote, no added delay | 0.26 ms | 0.63 ms | 1.61 ms | 4.51 ms | 1.3 ms | 20.3 ms: pass |
| Remote, 5 ms each way | 10.6 ms | 11.16 ms | 12.39 ms | 16.30 ms | 12.1 ms | 30.6 ms: pass |
| Remote, 20 ms each way | 41.0 ms | 41.68 ms | 43.13 ms | 44.80 ms | 42.8 ms | 61.0 ms: pass |
| Remote, 50 ms each way | 101.4 ms | 102.29 ms | 103.55 ms | 103.89 ms | 103.3 ms | 121.4 ms: pass |

An echo costs one round trip and about 1 ms at every delay. It does not
stop passing in the range measured.

### Bulk terminal output

`yes | head -c 104857600` on a raw terminal, timed from before the process
is spawned to the end of its output. Lossless holds the process while the
reader is behind; lossy is what a session's own terminal is: the helper
keeps the newest 256 KiB and drops the rest (`outputLimit`,
`internal/guest/helper/output_linux.go`).

| | Link round trip | Lossless: MiB/s | Seconds for 100 MiB | Lossy: MiB received of 100 | Seconds |
| --- | --- | --- | --- | --- | --- |
| Local | none | 68.7 | 1.5 | 50.6 | 1.1 |
| Remote, no added delay | 0.26 ms | 46.6 | 2.1 | 22.7 | 0.8 |
| Remote, 5 ms each way | 10.6 ms | 5.24 | 19.1 | 3.4 | 0.8 |
| Remote, 20 ms each way | 41.0 ms | 1.47 | 68.2 | 1.25 | 1.0 |
| Remote, 50 ms each way | 101.4 ms | 0.61 | 165.1 | 0.63 | 1.3 |

- Lossless output across a link is bounded by one read per round trip. The
  client reads a terminal with unary calls of at most 64 KiB (`readChunk`,
  `internal/guest/client.go`; the loop is `pump` in
  `internal/guest/attach.go`), one at a time. 64 KiB per round trip gives
  5.9, 1.5 and 0.62 MiB/s at the three delays; measured 5.24, 1.47 and
  0.61.
- A lossy terminal does not slow the process: it finishes in about a
  second at every delay and the viewer gets less of the output.
- No threshold was given for bulk output, so this row has no verdict.

### Earlier runs

- `raw/bench-remote-run1-old-bulk-timing.json`: the first remote run,
  before the bulk timing changed (it started the clock at a marker, which
  a lossy stream dropped at 20 and 50 ms). Its launch and echo figures
  agree with the final run within 2%.
- `raw/bench-remote-run2-disturbed.json`: discarded. A local bench was
  started on `<host>` while the host agent served this run, and two
  engines on one machine gave two VMs the same tap device.

## What the second runner added to the prototype

All on `spike/multi-machine-prototype`, `internal/spike/`:

- **The primary as a daemon** (`spike-primary serve`, `serve.go`,
  `reliable.go`): it writes each call to its journal before sending it,
  numbers on from its journal after a restart, and sends a call whose
  answer did not come (*unknown*) again, the same call, to the same host,
  once a link is back. On every link-up it reattaches as the plan's
  "Reattaching" steps 1 to 3 say: `list`, then `stop` for a VM whose
  generation the primary ended, `hold` for a VM it never placed, then
  `thaw-group`. `spike-primary ctl` drives it (`scripts/ctl.sh`).
- **The host** (`host.go`, `group.go`): host calls `list`, `thaw-group`,
  `freeze-group`, `need`, `unneed`, `hold`, `release`; the group freeze of
  `aether.slice` with its systemd timer (`spike-freeze.timer`, restarted
  at each heartbeat answer, `OnActiveSec=30s`) and the firewall fallback
  (an nft table of its own dropping every packet to or from a VM tap); the
  agent starts with the group frozen; its own memory brake. Test hooks: a
  call can ask the agent to SIGKILL itself a given time after it wrote the
  call down, and to sample the VM's record every 2 ms during the call.
- **Guest-opened streams for the home** (`home.go`, an engine hook in
  `internal/runtime/vm/engine.go` and `spike.go`): for a VM marked so, the
  engine links vsock port 1023 to a socket of the host agent instead of the
  monitor's `home.sock`, and serves no home itself; the agent opens a `home`
  channel to the primary per connection; the primary joins it to a file
  service process of that VM (`spike-primary homeserve`, unit
  `spike-home-<vm>`), the unchanged `internal/guest/home` server.

## B3: cut at the worst moment

`scripts/b3.sh` (on `<primary>`) runs, for each of `create`, `boot`, `save`
and `restore`, two clean runs (the second sets the operation's length on
the host), then six runs at 2, 20, 40, 60, 80 and 98% of that length, each
on a VM of its own:

- **cut**: the proxy closes the link at that point and refuses it for 3 s;
- **kill**: the host agent SIGKILLs itself at that point after writing the
  call down; systemd restarts it after 1 s (the agent's unit is not the
  VMs': their units live on).

The primary then waits for the link, reattaches (which thaws the group a
restarted agent froze), and judges from the answer and the VM's state as
the plan says: a repeat needs nothing; *interrupted* makes it inspect the
VM and redo the operation where it did not finish. The checks: one VM of
that key and no more; after `create`, the VM boots; after `boot`, the
helper answers, `/bin/true` runs and the session's main process runs;
after `save`, the record says saved and the snapshot is on disk, and a
restore brings back the memory; after `restore`, the VM runs with its
memory: a file on the guest's tmpfs and a process started before the save
are both still there. The VMs are 2 vCPU, 1 GiB, `ubuntu:24.04`, no
checkout and no home.

Run 3, the final one (`raw/b3-run3.jsonl`, `raw/b3-run3-summary.md`):

| Operation | Fault | Points (ms after the call was sent) | Pass | Answer after reconnect | Primary did after |
| --- | --- | --- | --- | --- | --- |
| create | cut | 0, 3, 6, 9, 12, 14 | 6/6 | done (repeat) ×6 | nothing ×6 |
| create | kill | 0, 2, 4, 6, 8, 10 | 6/6 | interrupted (repeat) ×6 | destroy, create again ×6 |
| boot | cut | 13, 127, 253, 380, 507, 621 | 6/6 | done (repeat) ×5; done ×1 | nothing ×6 |
| boot | kill | 12, 119, 239, 358, 477, 585 | 6/6 | interrupted (repeat) ×6 | boot again ×6 |
| save | cut | 103, 1027, 2055, 3082, 4110, 5035 | 6/6 | done (repeat) ×6 | nothing ×6 |
| save | kill | 87, 873, 1746, 2618, 3491, 4277 | 6/6 | interrupted (repeat) ×6 | save again ×6 |
| restore | cut | 3, 35, 70, 105, 140, 171 | 6/6 | done (repeat) ×5; done ×1 | nothing ×6 |
| restore | kill | 3, 30, 60, 90, 120, 147 | 6/6 | interrupted (repeat) ×6 | restore again ×6 |

"done ×1" without repeat: the answer crossed before the cut.

What the runs showed on the way:

- **An interrupted create leaves a half-made VM that `list` does not show.**
  The engine makes the VM's directory first and writes `vm.json` last
  (`engine.create`); `keys()` lists only directories with `vm.json`. After
  a kill mid-create the primary saw "no such VM", and a create of the same
  key failed with `a VM named … already exists` (run 1, 5 of 5:
  `raw/b3-run1-create-kill-finding.jsonl`). `destroy` removes the
  directory, so the judgement became "destroy, then create again".
- **After an interrupted boot the VM may be up with no session in it.** In
  run 2 the primary judged by whether the helper answered and redid
  nothing when it did; the guest boots by itself once its unit runs, but
  the session's main process starts only with the engine's `Boot` call.
  The judgement became "boot again" (on an active unit the engine only
  finishes the boot), and the check asks the helper for the main process.
- **After an interrupted save the snapshot can be on disk with the record
  not saying so** (kill at 4277 ms: `saved=false snapshot=true`, the VM
  paused). Saving again worked: the engine saves a paused VM.
- Two failures of run 2 were the test's: a kill set for after the answer
  landed during the checks' own exec (`raw/b3-run2.jsonl`).

**Can a VM's record read "exited" partway through a restore? Yes.** Every
restore sampled showed `booted=true exited=true saved=true` from its start
until the saved state was loaded, then `exited=false saved=true
resumed=true`, then `saved=false`. The first change came 136 to 148 ms into
a restore of 150 to 180 ms. Inspections after a kill mid-restore read
`exited=true` with the VM's unit active (4 of 6 kill runs). `save` writes
`Exited` true with `Saved` (`save.go`), and `restore` writes it false only
after `loadSaved` returned. A primary that reads "exited" as "the VM
stopped" during a restore would be wrong.

Not shown: an operation that is still running when the grace period ends.
Every operation here finished on the host within 5.2 s, before any freeze;
the plan's "a link freeze stops the clock of every operation" has no code
in the prototype, and the engine's own timers (`bootTimeout`,
`restoreTimeout`) keep running in the agent while the group is frozen.

## B8: freeze the group

`scripts/b8.sh` (sandbox) with `scripts/b8-host.sh` (on `<host>`), the
agent started without restart. Two VMs run a guest-side probe: the guest's
clock to `/dev/shm/tick` every 100 ms, and a TCP connection to
`<external-ip>:443` every second into `/dev/shm/net.log`. Final run:
`raw/b8-run4.txt`; earlier: `raw/b8-run1.txt` to `raw/b8-run3.txt`.

| Case | From the last heartbeat answer to `frozen 1` in `aether.slice/cgroup.events` |
| --- | --- |
| Agent SIGKILLed; the timer's freeze (runs 2, 3, 4) | 30.069, 30.080, 30.075 s by the timer's own log; 30.070, 30.086, 30.072 s by an independent 10 ms poll of `cgroup.events` |
| Link cut 45 s, agent alive (runs 2, 3, 4) | 30.069, 30.071, 30.076 s, by the timer: a closed connection ends the agent's heartbeat loop, so its own grace check never runs |
| Link stalled 40 s, connections open (runs 3, 4) | timer 30.075 and 30.058 s; the agent's own freeze 32.0 s both times (its check runs every 2 s) |
| Firewall fallback, freeze made unconfirmable (runs 2, 3, 4) | not frozen; fenced 35.08 to 35.09 s after the last answer (30 s, then 5 s of trying to confirm) |

- **The per-VM thaw cannot undo it.** With the group frozen, writing `0`
  to the VM unit's own `cgroup.freeze` (what the brake's thaw writes,
  `internal/runtime/vm/freeze.go`) left that VM at `frozen 1`; its helper
  did not answer a ping in 3 s.
- **A restarted agent starts with the group frozen** and the primary's
  reattach thawed it within 0.03 s of the link coming up (freeze log
  `agent-start`, then `thawed by primary`).
- **The fallback**: with the timer's freeze made unconfirmable (the
  stand-in: a file tells `freeze-group` to write nothing, so `frozen 1`
  never comes), the VM kept running and its TCP probe went from `ok` to
  `fail` at the fence and back to `ok` when the primary's `thaw-group`
  removed it (`raw/b8-run4.txt`, end). What stood in: no real task that
  cannot freeze was produced.
- **First built, it failed**: the timer unit had systemd's default start
  limit (5 starts in 10 s), and the agent restarts it at every 2 s
  answer. In run 1 the timer failed with `start-limit-hit` before the
  kill, the agent only logged it, and when the agent was then killed
  nothing froze in 60 s (`raw/b8-run1.txt`, step 2). With
  `StartLimitIntervalSec=0` on the timer it held in every later run. A
  failed push must stop the agent's answering, or freeze, not only log.
- **The VMs' DNS dies with the agent.** The engine's DNS relay for the
  VMs runs in the process that owns the engine. In run 2 the guests'
  lookups failed from the agent's kill on, and still failed after the
  restarted agent reconnected, to the end of the run 4 minutes later; a
  VM created afterwards resolved names again (`raw/b8-run2.txt`, the
  `net.log` of step 6). Direct TCP was not
  affected (run 4).
- The guest's clock read the machine's time after a 60 s group freeze
  (run 4, step 4: guest `04:34:07.20` against the command's start at
  `04:34:05`, by two clocks synchronised over NTP). One sample, not a
  measurement of drift.

## B6: home over the link, replay gate

`scripts/b6-replay.sh` (on `<primary>`), raw output
`raw/b6-replay-run2.txt`, the file service's logs
`raw/b6-replay-service-log-plain.jsonl.head-tail.txt` and
`-kept.jsonl.head-tail.txt` (the first and last 200 lines of files of 1.2 MB). A VM whose home
(`/root`) is served by a file service process on the primary, through the
link. The fault: the file service drops every connection after the
operation ran and before its answer is written, which is what the guest
sees when the link drops at that moment; the guest's client sends the call
again (`retries = 3`, `fs_linux.go`).

| Operation | As built ("may run twice, as on NFS") | With request ids and kept results |
| --- | --- | --- |
| Exclusive create (`set -C; echo one > /root/excl`) | Ran, then the repeat failed: `cannot create /root/excl: File exists`, exit 2 | Exit 0; the repeat was answered from the kept result |
| Append (`echo second >> /root/app`) | Written twice: `first second second` | Written once |
| Rename (`mv /root/ra /root/rb`) | Ran, then the repeat failed: `mv: cannot stat '/root/ra'`, exit 1; for up to the 1 s cache the guest saw neither name, while `rb` existed on the primary | Exit 0, `rb` there |
| Append whose kept result is also lost (the service forgot its results) | | `echo: I/O error`, exit 1; written once; the service refused the repeat: `its result is lost, so it is not run again` |
| 3000 appends while the real link is cut three times for 3 s | 3000 lines, 0 duplicates, 0 missing, 15 s; one Open sent again | 3000 lines, 0 duplicates, 0 missing, 16 s; three calls sent again (Open ×2, Release), each answered from the kept result |

The fix, as built in the prototype: the guest's client
(`internal/guest/home/fs_linux.go`, `call`) sends one id per operation and
the attempt number as gRPC metadata; the service on the primary keeps the
result of each mutating call (`Setattr`, `Mknod`, `Symlink`, `Link`,
`Remove`, `Rename`, `Open`, `Write`, `Release`, `Fsync`) for 3 minutes,
answers a repeat from it, and refuses a repeat (attempt > 1) whose result
it does not hold. That refusal also fires when a first attempt never
reached the service at all; it cannot tell the two apart, so such an
operation fails with EIO rather than running blind.

## B6: home over the link, speed gate

`scripts/b6-speed.sh` (on `<primary>`), raw `raw/b6-speed-run1.txt`; run
after B2's large transfers had stopped loading the link only for the
follow-ups (`b6-exec`, `b6-spawn`, `b6-turn-fixed`; run 1 ran while B2's
tc shaping was on, filtered to B2's own port, not this link's).
`spike-fsbench` runs in the VM on `/root`, dropping the guest's caches and
waiting past the 1 s attribute cache before each kind, 200 of each (20
readdirs). "Local": the host serves the home, as today. "Remote": the
primary's file service, across the link. Milliseconds, p50 (p99):

| Operation | Local | Remote, 0.67 ms round trip | Remote, 11.3 ms | Remote, 40.9 ms |
| --- | --- | --- | --- | --- |
| stat | 0.30 (2.2) | 0.72 (3.5) | 11.1 (34.4) | 41.5 (125.7) |
| open + close | 0.69 (3.4) | 1.65 (4.7) | 23.0 (48.9) | 83.8 (169.9) |
| read 4 KiB | 0.28 (3.4) | 0.71 (2.8) | 11.2 (15.0) | 41.6 (43.5) |
| write 4 KiB | 0.35 (12.0) | 0.91 (2.5) | 11.4 (25.1) | 41.8 (44.5) |
| fsync | 0.43 (6.4) | 0.95 (3.4) | 11.5 (13.9) | 41.8 (44.5) |
| readdir of 1000 | 6.4 (11.8) | 8.1 (13.7) | 49.9 (52.9) | 172.6 (182.0) |
| Creating 1200 files (setup) | 1.9 s | 3.8 s | 45.5 s | 171.1 s |

Every operation that reaches the service costs one round trip (open +
close two); local numbers did not change with the delay.

The agent: the repository's ACP mock (`internal/acphost/acpmock/agent`),
started from the home (`/root/.local/bin/acp-mock`, 16.4 MiB, static Go),
driven by the primary over the link as the bridge does (`initialize`,
`session/new`, one `session/prompt` whose command reads a settings file,
appends 10 transcript lines and lists a directory). **A real model is not
available**, so the turn is a stand-in for an agent's home traffic, not
its thinking time. The ACP messages cross the link in every row, so the
local rows grow with the delay too. Five turns each, the first cold, p50
(max), ms:

| | Start (to `initialize` answered) | Turn |
| --- | --- | --- |
| Local, 0.67 / 11.3 / 40.9 ms round trip | 26 / 64 / 188 (136 / 169 / 246) | 27 / 64 / 154 |
| Remote, 0.67 ms | 30 (202) | 45 (65) |
| Remote, 11.3 ms | 115 (765) | 497 (526) |
| Remote, 40.9 ms, as built | **did not start**: `the program did not start within 10s`, every try, cold or cached | |
| Remote, 40.9 ms, trampoline fix below (`raw/b6-turn-fixed-run1.txt`) | 364 (2389) | 1860 (1946) |

Why it did not start (`raw/b6-exec-run1.txt`, `raw/b6-spawn-run1.txt`,
`-run2.txt`): from a shell in the same VM the binary runs in 2.2 s cold and
0.22 s warm at 40.9 ms; a spawn of `/bin/sh -c <it>` takes 2.4 s; only the
helper's direct spawn of a program on the home fails, always at the 10 s
start limit (`startupTimeout`, `helper/process_linux.go`). The helper's
exec trampoline (`execStart`, `helper/main_linux.go`) retries an `execve`
interrupted with EINTR, as its comment says the Go runtime's preemption
signal does while the call waits on the file service. When a file service
call takes longer than the runtime's preemption interval, every retry is
interrupted again. Running the trampoline with `GODEBUG=asyncpreemptoff=1`
(the prototype's switch, `helper/spike_linux.go`) made the same spawn take
0.18 to 0.35 s.

Verdict: the mock agent starts and completes turns at 0 and 5 ms as built,
and at 20 ms only with the trampoline fix. The turn stand-in grows from
0.15 s local to 1.9 s at a 41 ms round trip (about 45 round trips of file
traffic); whether that is acceptable for a real agent, whose turn is
dominated by the model, is the owner's call.

## B6: home over the link, Refresh gate

"Cut the link now": `scripts/fault.sh cut` on `<primary>` (and `heal`,
`stall`, `delay <ms>`); it acts on the prototype's own port only. The run:
`scripts/b6-refresh.sh`, raw `raw/b6-refresh-run1.txt` (three modes) and
`-run2.txt` (Claude Code and Codex again). The writer is a stand-in,
`cmd/spike-writer`, that writes the login the way track A's A3 traced each
agent (out/a/README.md, A3):

- `claude`: `mkdir` a lock directory beside the file, temp file `O_EXCL`,
  write, fsync, rename, `rmdir`;
- `codex`: `flock(LOCK_EX)` on `auth.lock` beside it, temp file, write,
  fsync, rename;
- `opencode`: no lock, open without `O_TRUNC`, write, `ftruncate`.

Each of two writers reads the counter in `/root/login/auth.json`, adds 1
and writes it, 300 times; a reader in each VM parses the file every 2 ms.
The link is cut for 3 s, 2 s after the start. The homes are served by the
primary with request ids and kept results. "One VM": both writers in one
VM. "Two VMs": one writer in each of two VMs (on the one host) whose homes
are the same directory on the primary, a shared login. Expected: 600.

| Mode | Case | Final counter, run 1 / run 2 | Reads that were not valid JSON | Through the cut | Local, as today: final counter, run 1 / run 2; not-valid reads per reader |
| --- | --- | --- | --- | --- | --- |
| claude | one VM | 600 / 600 | 1 to 2 per reader (of about 4300), the new login cut short | lock waits up to 3.3 s, no error, no stuck lock | 600 / 600; 2, 9 to 11; 3 writes failed `file exists` on the writer's own new temp file |
| claude | two VMs | **590** / 600 | 0 | lock waits up to 3.7 s, no error, no stuck lock | 600 / 600; 0; 1 write failed `file exists` the same way |
| codex | one VM | 600 / 600 | 1 to 2 per reader, cut short | run 2: one write failed `input/output error` (a repeat the service refused); the writer retried | 600 / **601**; 3 to 4; run 2: a rename failed ENOENT and the update was counted twice |
| codex | two VMs | **141 / 109** | 2 to 3 per reader and writer | no error | **293 / 101**; 0 to 6 |
| opencode | one VM | 26 | about 100 per reader: cut short, or the old login's tail after the new one | | 7 / 17; 27 to 37 |
| opencode | two VMs | 25 | 64 to 69 per reader; also the new login followed by NUL bytes | | 27 / 13; 48 to 55, NUL bytes too |

What this shows:

- Codex's `flock` does not hold between two VMs: each guest kernel keeps
  its own locks on the file service's files (the service has no lock
  calls), so both writers held "the" lock at once and 76 and 82 % of the
  updates were lost.
- Claude Code's `mkdir` lock does hold (the `mkdir` runs on the primary),
  but run 1 still lost 10 of 600 updates: a writer read a login older
  than the last one written. Not isolated; the guest's 1 s attribute and
  entry cache is the likely reason.
- A reader can see a login written by temp file and rename **cut short**,
  even in one VM, which a local disk never shows. OpenCode's in-place
  write is corrupt for readers in any case, and between two VMs also
  showed NUL bytes after the new login.
- The cut itself did no harm here: no operation ran twice, no lock was
  left behind; one write failed with EIO, which is the kept results'
  rule for a repeat whose first attempt is unknown.

The local control (`scripts/b6-refresh-local.sh`, `spike-primary
refresh-local`; raw `raw/b6-refresh-local-run1.txt`, `-run2.txt`): the
same writers on `<host>` alone, the engine in one process and no link, the
home a host directory served by each VM's own monitor, which is main's
path (`internal/runtime/vm/monitor_linux.go` calls `home.Serve`); two VMs
share it as two sessions of one member share the member home. There is no
cut. The host agent was stopped for it (one engine per machine) and left
stopped; nothing ran on `<primary>`. The result: **the faults are on main
today**. Codex-style `flock` lost 307 and 499 of 600 updates between two
VMs; readers saw a renamed-in login cut short in every Claude Code and
Codex one-VM run; OpenCode's in-place write was as corrupt as across the
link. The Claude-style `mkdir` lock lost nothing in two local runs (590 in
one of two runs across the link). The local runs also showed the replay
fault's shape with no link: the writer's own `O_EXCL` temp create failed
`file exists` 4 times, and one rename failed ENOENT and the update was
then applied twice (601); not isolated, a repeat by the guest's client
(`retries`, `fs_linux.go`) is the likely cause. From the code: main's home
service has no lock calls. `service Home` in
`internal/guest/guestpb/home.proto` has Lookup, Getattr, Setattr,
Readlink, Readdir, Mknod, Symlink, Link, Remove, Rename, Open, Read,
Write, Fsync, Release and Statfs; the guest's `node`
(`internal/guest/home/fs_linux.go`) implements no `Getlk`/`Setlk`/
`Setlkw`, and `Mount` does not set go-fuse's `EnableLocks`, so `flock` and
`fcntl` locks are kept by each guest kernel and hold only inside one VM.
For a far home the gate is then "no worse than local": the far home is no
worse for `flock` and OpenCode, and lost 10 updates once with the `mkdir`
lock where local lost none in two runs (stale reads; too few runs to call
it a difference).

Verdict: **fail** for a login shared by two VMs through the file service
as built in the prototype. A real agent and a real refresh: not shown
(no real login is used here; the script for the real Refresh gate is not in this record, it is in a separate pull request, to be linked from #1423).

## B5: the primary's cost

`scripts/b5.sh` (on `<primary>`: 8 CPUs, 31.3 GiB), raw
`raw/b5-git-run1.txt`, `raw/b5-cost-run1.txt`, `raw/b5-disk-run1.txt`.
CPU and memory are the `spike-serve` unit's (`CPUUsageNSec`,
`MemoryCurrent`/`MemoryPeak`) and its process's `VmRSS`/`VmHWM`; the
file service is its own unit per VM, as the plan has it. The prototype's
primary is not the real server: the store, events and dashboard a real
session also costs are not in these numbers.

| Load, one VM | Primary CPU | Primary memory |
| --- | --- | --- |
| Idle | `spike-serve` 5.9 ms per minute with no VM, 8.8 ms with 5 idle VMs: about 0.6 ms per idle VM per minute (heartbeats included) | RSS 38 MiB with 0 or 5 VMs, no growth per VM |
| Busy terminal: `yes` on a lossy terminal for 30 s, read as fast as the link gives it | 9.7 CPU s in 30 s: 0.32 of a core; 11 ms per MiB (28.7 MiB/s, 0 ms added) | RSS 43 MiB peak |
| Home served: one `spike-fsbench` run (1200 creates, 1200 timed operations, 20 readdirs) | file service unit 3.5 CPU s; `spike-serve` 1.9 CPU s forwarding it | file service 24 MiB RSS at start, 30 MiB after |
| Git snapshot of a 1 GiB change (1 GiB of random bytes committed in the VM's checkout; `Objects` from the base) | receive 4.6 to 5.0 CPU s per GiB; `git index-pack` 4.4 CPU s more | `spike-serve` RSS 42 MiB peak; the unit's `MemoryPeak` 1.04 GiB is the page cache of the pack file |

| Git snapshot, 1 GiB pack (1,074,069,619 bytes) | 0.71 ms round trip | 10.9 ms | 40.8 ms |
| --- | --- | --- | --- |
| Time across the link | 6.4 s (161 MiB/s) | 7.0 s (147 MiB/s) | 22.8 s (44.9 MiB/s) |

The shape asked for (B1's finding 2): git objects do **not** cross in one
unary call per 64 KiB as terminal output does. `Objects` is a server stream
(`rpc Objects(ObjectsRequest) returns (stream Chunk)`,
`internal/guest/guestpb/git.proto`) of 256 KiB chunks (`ObjectsChunk`,
`internal/guest/git.go`), so it is bounded by the windows: the SSH
channel's is 2 MiB (`channelWindowSize = 64 * channelMaxPacket`, 32 KiB,
in `golang.org/x/crypto/ssh`), which allows 49 MiB/s at a 40.8 ms round
trip; 44.9 was measured. Against terminal output at the same round trips:
161 against 46.6 MiB/s, and 44.9 against 1.47 MiB/s.

`git index-pack` ended with `did not receive expected object <base>`: the
pack is thin against the base commit, which the server's repository holds
and this scratch repository did not. Its CPU was spent before that.

Disk on the primary per VM: the home (23 MB here, the stand-in binaries);
the pack in flight (1 GiB for this change, then the repository's copy); the
journal at about 330 bytes a line (1.2 MB for this whole spike's 3644
lines); the file service's log, which only the prototype writes.

What a cap could rest on, from these numbers on this 8-CPU 31.3 GiB
primary: idle VMs cost nothing measurable; memory is about 30 MiB per VM
whose home is served (its own file service process), so on the order of
1000 by memory; CPU binds first under load: a terminal printing as fast as
it can takes a third of a core, so about 3 such per core, and a 1 GiB
snapshot about 9.5 core-seconds. The owner's mix of busy and idle sessions
decides the number.

## B7: suspend and return

`scripts/b7.sh` (sandbox) with `b7-host.sh` (on `<host>`) and
`b7-primary.sh`; raw `raw/b7-run1.txt`, `raw/b7-run2.txt` (the one the
table reads), `raw/b7-run2-journal.txt`, `raw/b7-kill-run1.txt`.

What stood in for a suspend: `<host>` offers only `s2idle` (`mem_sleep`),
and nothing shows it would come back by itself, so `systemctl suspend` was
not used. The stand-in is what a `system-sleep` hook would run first
(`spike-host freeze-group`), then SIGSTOP of the agent and every process of
the VM units for 70 s, then SIGCONT. The clock was not changed (the
machines are shared with `linkmon`); SIGSTOP lets the monotonic clock run
on, which a real suspend does not, so the agent saw 71 s of silence at once
and the freeze timer fired during the stop. The fork: 15 s into the
"suspend" the primary marked b7-x's generation ended (`ctl end`). Each VM
logged its clock every 100 ms.

| Step (run 2) | Time (host clock) |
| --- | --- |
| Hook froze the group (`frozen 1`, both VMs) | 05:35:24.796 |
| SIGSTOP / SIGCONT | 05:35:24.816 / 05:36:34.844 |
| Agent: no answer for 71.9 s, froze (already frozen), closed the link; link up again | 05:36:34.843; 05:36:35.853 |
| Primary's reattach: `stop` of the ended b7-x | from about 05:36:36 to 05:38:45.9: **2 min 10 s** |
| systemd "Stopping aether-vm-b7-x.service" | 05:38:45.876 |
| Group's `cgroup.freeze` **0**, b7-x `frozen 0`, before any thaw by the primary | 05:38:45.888 |
| b7-x's unit stopped | 05:38:45.924 |
| Primary's `thaw-group` | 05:38:45.939 |

b7-y was frozen from the hook to the reattach (its clock log has one gap,
201 s, starting at the hook). b7-x, booted again afterwards to read its
log on its own disk, wrote nothing after the hook at the log's 100 ms resolution. Every VM
ended frozen or stopped, but not at every instant: see the second fault.
Two faults:

- The reattach stops an ended VM with the engine's graceful `stop`, which
  signals the guest's main process through the helper. A frozen guest
  never answers, so every helper call waits out its timeout: 2 min 10 s,
  while every other VM on the host stays frozen. A graceful stop also needs
  the ended generation to run, which it must not.
- systemd thawed the whole group when it stopped the unit: `cgroup.freeze`
  of `aether.slice` went to 0 12 ms after "Stopping", 51 ms before the
  primary's thaw. For those 36 to 51 ms the ended VM and every other VM
  could run. Any unit stop in the group, by anyone, undoes the group freeze.

What ends a frozen VM without either (`raw/b7-kill-run1.txt`): writing 1 to
the VM unit's `cgroup.kill` with the group frozen. The unit ended at once
("Main process exited, code=killed"), `cgroup.freeze` of the group stayed
1, b7-y stayed `frozen 1` until the primary's thaw, and the host's list
showed b7-x not active. One oddity: after the kill the group's
`cgroup.events` read `frozen 0` while `cgroup.freeze` was 1 and the
remaining VM was frozen; the agent confirms a freeze by `cgroup.events`, so
it would take that state for a failed freeze.

Not shown: a real suspend, where the monotonic clock stops (the agent's
grace check and the freeze timer would then not see the suspended time, so
without the hook the VMs would run on return until 30 s of awake silence);
needs a machine whose suspend returns by itself. A suspend without the hook
was not run: with SIGSTOP it shows nothing a real suspend would.

## B4: the brake, two-machine half

`scripts/b4.sh` (sandbox) with `scripts/b4-host.sh` (on `<host>`); raw
`raw/b4-run1.txt` (rounds 1 and 2), `raw/b4-run2.txt` (round 2 again, with
a faster fill), MemAvailable every 200 ms in `raw/b4-run*-mem.txt`.

The host agent runs its own brake, after the scheduler's
(`internal/scheduler/vm_freeze.go`): every 500 ms it reads
`/proc/meminfo`; under the floor, max(2 GiB, a tenth of the host: 3.13
GiB here), it freezes every VM the primary has not said it needs (the
engine's per-VM freeze); at twice the floor it thaws one a check. It asks
the primary nothing. The primary said it needs one 1 GiB VM (`need`) and
typed a key into a terminal on it every 100 ms through the tunnel; three
VMs of 11 GiB each ran `tail /dev/zero` (one process each in run 1, two in
run 2).

| Round | Link | Fill rate before the freeze | Froze | Lowest MemAvailable | OOM kills | Held VM | Heartbeats while the link was up |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Run 1, round 1 | up | 0.83 GiB/s | all three, 0.12 s after the first sample under the floor (`raw/b4-run1.txt:17`, `raw/b4-run1-mem.txt`) | 2.88 GiB | none (kernel, systemd-oomd) | 875 echoes, p50 1.6 ms, p99 6.6 ms, max 10.7 ms, none missed; never frozen | 34, late at most 2.8 ms |
| Run 1, round 2 | cut for about 25 s from the fill's start | | all three, 5 s after the link healed and 0.39 s after the first sample under the floor (`raw/b4-run1.txt:53`, `raw/b4-run1-mem.txt`): the fill had not reached the floor during the cut | 2.76 GiB | none | the echo stopped with the link (expected: it crosses the link) | 34, late at most 2.3 ms |
| Run 2, round 2 | cut for about 27 s from the fill's start | 1.48 GiB/s | all three at 04:48:39.26, while the link was cut (healed 04:48:47), 75 ms before the 200 ms sampler's first sample under the floor (04:48:39.33; `raw/b4-run2.txt:20`, `raw/b4-run2-mem.txt`) | 3.05 GiB | none | as above | 34, late at most 1.9 ms |

The machine stayed up throughout; the lead's `linkmon` unit stayed
active. The frozen VMs kept their memory (8.8 to 10.7 GiB each) until
destroyed.

## What should change the build of phase 1

1. **Count round trips on the launch path.** The launch here pays seven.
   The plan's cut also moves the helper's boot calls to the primary
   (`Ping`, the user preparation, checkout setup, `Boot`: four or more
   unary calls in `engine.boot`), a home and a pack. At a 40 ms round trip
   the launch is already 1.66 × local with none of those.
2. **Terminal and other bulk reads need more than one read in flight, or
   larger reads, across a link.** At a 10 ms round trip lossless output is
   5 MiB/s against 69 MiB/s local. Git objects do not have this shape
   (B5: a stream, 147 MiB/s at 10.9 ms).
3. **Echo is not the limit.** It passes at every delay tried.
4. **One engine per machine.** Two processes that each own a VM engine on
   one machine collide on tap devices; a host role and a server on one
   machine must share one engine.
5. **The host must list half-made VMs** (B3). A create cut by the agent's
   death leaves a directory with no `vm.json`, which `list` does not show
   and which blocks the same create. The host should present it as
   "partly created", or the primary's rule must be "an interrupted create:
   destroy, then create".
6. **"Interrupted" needs a rule per operation** (B3): boot again (the guest
   can be up with no session), save again (the snapshot can be on disk
   with the record unsaved), restore again (never boot: `start` of a saved
   VM discards its saved state, `engine.startLocked`).
7. **"Exited" is not "stopped" during a restore** (B3): the record reads
   exited for the first ~140 ms of every restore, with the unit active.
8. **The freeze timer needs `StartLimitIntervalSec=0`, and a failed push
   is a fault** (B8). Restarting a timer every 2 s hits systemd's default
   start limit; the timer then never fires and nothing says so.
9. **The host agent's restart must bring back the VMs' DNS relay** (B8):
   it lives in the engine's process and is started only by a VM's create
   or boot.
10. **The home's file service needs request ids and kept results** (B6).
    Built so in the prototype, the three replays pass; as built they fail.
11. **The helper's exec trampoline must not be preempted while it execs
    from the home** (B6). At a 40.9 ms round trip the preemption signal
    interrupted every `execve` retry and no agent installed in the home
    started (11.3 ms: it started; 40.9 ms: never; with
    `GODEBUG=asyncpreemptoff=1` for the trampoline, 0.18 to 0.35 s).
12. **A login shared by VMs needs locks and coherence from the file
    service** (B6 Refresh): `flock` and `fcntl` locks must be served by the
    primary, not each guest kernel, and a file replaced by rename must not
    be read cut short or stale. Until then, one VM per login at a time.
13. **A long link caps every stream at 2 MiB per round trip** (B5): the SSH
    channel window of `x/crypto/ssh`. A snapshot reaches 44.9 MiB/s at a
    40.8 ms round trip; a larger window, or several channels, is needed
    for more.
14. **End an ended generation with `cgroup.kill`, never a graceful stop or
    a systemd stop, while the group is frozen** (B7). The stop took 2 min
    10 s against a frozen guest and systemd's stop thawed the whole group.
    Anything that stops a VM unit while the group is frozen must be ruled
    out, and the freeze check should read `cgroup.freeze` as well as
    `cgroup.events`.
15. **The sleep hook is part of the design, not an option** (B7, inferred,
    not shown): the agent's grace check and the timer count monotonic
    time, which a real suspend stops, so without the hook the VMs would
    run on return until 30 s of awake silence.
