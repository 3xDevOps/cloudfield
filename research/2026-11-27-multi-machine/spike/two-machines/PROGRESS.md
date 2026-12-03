# Track B progress

Kept for the agent who continues. The first runner built the prototype and
measured B1 (scope cut by the lead). A second runner continues from
2026-12-03 04:00 UTC with B3, B8, B6, B4, B5, B7 in that order. B2 belongs
to another agent (out/b2/), who loads the network with large transfers:
check out/b2/PROGRESS.md says it finished before taking timings.

## Second runner: log (newest last)

- Built: host ops (list, thaw-group, freeze-group, need, unneed, hold,
  release), the group freeze with its systemd timer (spike-freeze.timer,
  pushed back at each heartbeat answer) and firewall fallback, the host's
  memory brake, start-frozen after an agent restart, record sampling
  during a call (Watch), the agent's self-kill mid-call (KillAfterMS), a
  primary daemon (spike-primary serve, unit spike-serve) that resends an
  unknown call after reconnect and reattaches on link-up, ctl commands,
  the B3 scenario (internal/spike/b3.go). Scripts: start-serve.sh, ctl.sh,
  redeploy.sh, b3.sh; start-host.sh takes norestart.
- B3 first run: a create killed mid-call leaves the VM directory without
  vm.json: list does not show it and create again fails "already exists"
  (raw/b3-run1-create-kill-finding.jsonl). The primary's judgement now
  destroys then creates again. Systemd's start limit stopped the agent's
  restarts after 5 kills in 10 s: start-host.sh sets StartLimitIntervalSec=0.
  The timer then froze the group by itself (first B8 evidence, by accident).
- B3 DONE (run 3, 48/48 pass; README section). B8 DONE (run 4; README
  section; the timer start-limit finding fixed in group.go). B6 replay DONE
  (run 2; README section). remote.sh now quotes its arguments (before, a
  script argument with shell syntax ran partly on the machine itself: run
  1 of B8 left two loops on <primary>, killed by pid).
- B6 speed (scripts/b6-speed.sh) and B4/B5 timings wait for B2: at 04:41
  out/b2/PROGRESS.md said its slow-link run (tc on eth0 of both machines)
  was in progress.
- spike-host on <host> runs WITH restart again (start-host.sh without
  norestart); spike-serve on <primary>; no VM left.
- B4 DONE (runs 1, 2; README section). B2's tc shaping was filtered to
  its own port 2222, so the prototype's port 7422 was not shaped by it.
- B6 speed run 1 (raw/b6-speed-run1.txt): every file operation and the
  mock agent at 0 and 5 ms; at 20 ms the agent from the remote home did
  not start: "the program did not start within 10s". B2 finished
  (out/b2/PROGRESS.md "finished") before the follow-ups below.
- Cause found (raw/b6-exec-run1.txt, b6-spawn-run1/2.txt): from a shell
  the binary starts in 2.2 s at 20 ms each way; the helper's direct spawn
  never does. The helper's exec trampoline retries an execve interrupted
  by the Go runtime's preemption signal (EINTR), which at 41 ms per file
  service call interrupts every attempt. With GODEBUG=asyncpreemptoff=1
  for the trampoline (switch /run/spike-asyncpreemptoff, helper/spike_linux.go)
  it starts in 0.18 to 0.35 s. B6 speed re-run with the switch:
  raw/b6-turn-fixed-run1.txt.
- Track A's A3 now exists (out/a/README.md, A3): B6 Refresh next, then B5
  (code pushed: b5-launch-git, b5-git, b5-term), then B7.
- B6 speed DONE, B6 Refresh DONE (runs 1, 2; cmd/spike-writer; README
  sections). B5 DONE (raw/b5-*; README section). Next: B7 with a
  suspend stand-in (freeze-group as a sleep hook would, SIGSTOP of the
  agent and the VM processes for 70 s, no clock change: the machines are
  shared with linkmon) and the forked return (ctl end during it).
  The automatic reattach now logs to spike-primary/reattach.log.
- B7 DONE (runs 1, 2, kill test; README section). `systemctl suspend` not
  used (s2idle only, no sign it returns by itself). Faults: graceful stop
  of the ended frozen VM took 2 min 10 s; systemd's unit stop thawed the
  whole group for 36 to 51 ms. cgroup.kill ends it with the group frozen.
- Cleanup: no VM on either machine; aether.slice not frozen; proxy delay 0,
  not cut; homes and packs on <primary> removed (scripts/clean-primary.sh);
  spike-serve on <primary> and spike-host (with restart) on <host> left
  running, as the first runner left the link units. linkmon not touched.
- ALL of B3, B4, B5, B6 (replay, speed, Refresh), B7, B8 done.
- Coordinator's follow-up: the Refresh gate's local control. <primary> now
  belongs to a pull request verifier: nothing run there. Built
  `spike-primary refresh-local` (engine in-process on <host>, home served
  by each VM's monitor as main does), scripts/b6-refresh-local.sh, run
  twice (raw/b6-refresh-local-run1/2.txt). It stops spike-host and its
  freeze timer and LEAVES THEM STOPPED (one engine per machine). Result:
  the flock loss and cut-short reads are on main today; README Refresh
  table has the "Local, as today" column and a paragraph.


## State

| Item | State |
| --- | --- |
| Prototype branch `spike/multi-machine-prototype` | Pushed (head `b3a65d681`, 19 commits on `origin/main` at `6f177c29b`; worktree `/tmp/mm/spike/wt-b`). Never merged, never a pull request |
| Both machines prepared for VMs | Done: `scripts/setup-machine.sh` ran on `<primary>` and `<host>` |
| Link keys | Done: `scripts/link-keys.sh`. Private keys stay on their machine |
| B1 throughput | Done: `README.md`, `raw/bench-*.json` |
| B3, B4, B5, B6 (replay, speed, Refresh), B7, B8 | Done, README sections |

(First runner's state, kept:) Nothing was left running for B1 except two units:
`spike-proxy` on `<primary>` and `spike-host` on `<host>`. The link is up only while a `spike-primary bench-remote` runs: it is the listener behind the proxy, and the host agent redials every second until then. `linkmon` on
`<host>` is the lead's and was not touched. No VM is left behind (check
with `systemctl list-units 'aether-vm-*'` on each machine).

## How the prototype is built and run

Addresses are not written in this directory. In the lead's sandbox,
`/tmp/mm/spike/env.sh` (not published) exports `SPIKE_PRIMARY`,
`SPIKE_HOST`, `SPIKE_PRIMARY_PRIVATE`, `SPIKE_KEY` and `SPIKE_KNOWN`;
source it, then from `scripts/`:

```sh
sh remote.sh primary setup-machine.sh      # fetch the branch, build, install VM prerequisites
sh remote.sh host setup-machine.sh
sh link-keys.sh                            # once: each machine makes a key, public keys are exchanged
sh remote.sh primary start-proxy.sh        # unit spike-proxy: the fault point
sh remote.sh host start-host.sh "$SPIKE_PRIMARY_PRIVATE"   # unit spike-host, Restart=always
sh remote.sh primary bench-local.sh 6      # B1 local half; prints its JSON
sh remote.sh primary bench-remote.sh start 0,5,20,50 6     # B1 remote half, unit spike-bench
sh remote.sh primary bench-remote.sh status
sh remote.sh primary bench-remote.sh result
```

After a code change: commit and push the branch from
`/tmp/mm/spike/wt-b`, run `setup-machine.sh` on both machines again, then
`start-host.sh` again (the agent keeps running the old binary until then).

On each machine:

| Path | What |
| --- | --- |
| `/var/lib/aether/build/cloudfield` | The repository, detached at the branch's head |
| `/var/lib/aether/spike-bin/` | `aether-server` (monitor and helper), `spike-host`, `spike-primary`, `vmlinux` (the guest kernel of release `v0.11.0-nightly.5`, checked against its `checksums.txt`) |
| `/var/lib/aether/spike-host/` | Host only: the engine's data directory (`vm/`), `journal.jsonl`, `heartbeat.jsonl`, `host_key`, `primary_key.pub` |
| `/var/lib/aether/spike-primary/` | Primary only: `journal.jsonl`, `tunnel/<vm>.sock`, `primary_key`, `host_key.pub` |
| `/var/lib/aether/spike-local/` | Data directory of `bench-local` (an engine in the measuring process) |
| `/var/lib/aether/spike-out/` | Result files |

`aether-server vm install` also installed Cloud Hypervisor v55.0,
`qemu-utils`, `virtiofsd` and oh-my-pi on both machines, and wrote
`/etc/needrestart/conf.d/cloudfield.conf`.

Never run two engines on one machine at once (for example `bench-local.sh`
on `<host>` while `spike-host` serves a bench): each keeps its own count of
VM network numbers. It happened once here; that run was discarded
(`raw/bench-remote-run2-disturbed.json`).

## What the prototype is

Code: `internal/spike/` (`link.go`, `host.go`, `primary.go`, `proxy.go`,
`bench.go`), `cmd/spike-host`, `cmd/spike-primary`, and
`internal/runtime/vm/spike.go`, which exports the unchanged VM engine as
the KVM tests build it (`newEngine` with real systemd units).

- **Link.** `spike-host` dials `<primary>:7422` with `golang.org/x/crypto/ssh`
  as user `cf-host`, with its own ed25519 key; it pins the primary's host
  key, and the primary admits only the key in `host_key.pub`. It redials
  one second after a link ends.
- **Calls.** The primary opens a channel `call` whose payload is the call
  (operation id, VM, generation, sequence number, operation, spec). The
  host writes the call to `journal.jsonl` and syncs before it acts, then
  writes the result. A repeat of an operation id waits for the call if it
  still runs and gets the recorded result (`repeat: true`). A call whose
  generation or sequence number is not after the VM's last is refused. A
  call found in the journal with no result after a restart is answered
  `interrupted`. Operations: `create`, `boot`, `save`, `restore`, `stop`,
  `destroy`, `state`. Each returns the engine's step log (#1158:
  `runtime.WithSteps`, `internal/runtime/steps.go`) and the record's state.
- **Streams.** `primary.Tunnel(vm)` listens on `tunnel/<vm>.sock`. Each
  connection to it becomes one channel `stream` on the link, which the host
  joins to the VM's real `vsock.sock`. The guest client writes its own
  `CONNECT <port>` line, so `guest.Dial` and `guest.DialGit` work on the
  tunnel socket unmodified and the bytes are untouched.
- **Heartbeat.** The host sends a global request `hb` every 2 s, times the
  answer on its own clock and appends `seq`, `rtt_ms` and `late_ms` (answer
  time minus the time the beat was due) to `heartbeat.jsonl`. After 30 s
  with no answer it closes the link and redials. It does not freeze.
- **Primary journal.** `journal.jsonl`: `sent` before the call, then
  `result`, or `unknown` when no answer came. `primary.Send` sends a
  journalled call again; nothing calls it yet.
- **Fault point.** `spike-primary proxy` (unit `spike-proxy`) between the
  host and `spike-primary`: `scripts/fault.sh delay <ms>|stall|cut|heal|status`
  on `<primary>`. `delay` is each way; `stall` keeps the connections and
  passes nothing; `cut` closes every connection and refuses new ones;
  `heal` ends a stall or a cut. It acts only on port 7422. This is the
  "cut the link now" command for track A.

## What does not exist yet

Tested: `create`, `boot`, `destroy`, streams, heartbeat logging, `delay`.
Written and never run: `save`, `restore`, `stop`, `state`, the repeat and
refusal paths of the journal, `interrupted` after a restart, `stall`, `cut`
and `heal`, `primary.Send`.

Not built:

- The second (bulk) connection and any file transfer (B2).
- The group freeze, its systemd timer, the firewall fallback, thaw on the
  primary's word, holds per VM (B8, B7).
- The host's memory brake (B4). The scheduler's is
  `internal/scheduler/vm_freeze.go`; the engine's per-VM freeze is
  `internal/runtime/vm/freeze.go`.
- Streams the guest opens: forwarded sockets and the home. The engine links
  `vsock.sock_<port>` to a host path (`internal/runtime/vm/share.go`), and
  the monitor serves the home on `home.sock` in the VM's unit
  (`monitor_linux.go`). For a home on the primary the host would listen on
  a socket of its own in the VM's directory (not `home.sock`: the monitor
  removes that name at each start), the engine would link port 1023 to it
  and leave `launch.Home` empty, and the host would open a channel to the
  primary for each connection (the primary rejects host-opened channels
  today). Request ids for B6: the home client is gRPC
  (`internal/guest/home/fs_linux.go`, `call`), so a client interceptor can
  carry an id and the attempt number in metadata and a server interceptor
  can keep results.
- A checkout on a disk and the git service. A VM with a virtio-fs checkout
  cannot be saved (`save.go`), so B3 and B5 need `CheckoutDisks`
  (`kvm_checkout_test.go` shows the setup with a `gitengine`).
- A mock agent in the VM.
- One-link-per-key: the newest link replaces the one before it.
- Reconnect logic on the primary: the bench calls once and fails on a
  lost answer.

## Notes for the questions not started

- B3, "can a record read exited partway through a restore": by reading
  `internal/runtime/vm/save.go`, yes. `save` stores `Saved` and `Exited`
  both true, and `restore` stores `Exited` false only after `loadSaved`
  returned (the steps `network`, `unit`, `restore`); `keep` and `drop` set
  it true again on a failed wake. Not observed on a machine.
- B3 with a cut longer than the grace period: the engine's own timers
  (`bootTimeout` 90 s, the restore timeout) run in the host agent, which a
  group freeze does not stop, while Cloud Hypervisor is frozen. The plan's
  "a link freeze stops the clock of every operation" needs engine work;
  nothing in the prototype does it.
- B2: with one connection, calls, streams and heartbeats already share it,
  so a bulk channel type on the same connection gives the one-connection
  figure; `heartbeat.jsonl` has the lateness.
- B1 found that terminal output is read in unary calls of at most 64 KiB
  (`readChunk`, `internal/guest/client.go`), so bulk output is bounded by
  64 KiB per round trip. The same shape is worth checking for git objects
  (`ObjectsChunk`) before B5.

## Decisions taken

- One host op per engine call (`create`, then `boot`), not one `launch`
  call, so each has its own journal entry.
- The primary opens the stream channel itself (one round trip) instead of
  asking the host to open one.
- The engine on the host makes the helper's boot calls itself, on the
  host's own vsock. Only what follows the boot crosses the link.
- Bulk output is timed from before the process is spawned, with no marker:
  a lossy stream dropped the marker at a slow link.
