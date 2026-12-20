# The several-machines spike

Measurements for "The spike, before any phase 1 code" in
[engineering/plans/2026-11-27-multi-machine.md](../../../engineering/plans/2026-11-27-multi-machine.md).
Run on 2026-12-03 on Azure test machines: 8 vCPU, 32 GiB, Ubuntu 24.04,
kernel 7.0, Cloud Hypervisor v55.0. Scripts and raw output only; no product
code. Addresses, host names and key material are replaced by `<primary>`,
`<host>` and `<server>`.

## Results

| Question | Verdict | Headline | Section |
| --- | --- | --- | --- |
| Home over the link | Replay: fail as built, pass with request ids and kept results. Speed: pass to about 11 ms round trip as built, at 41 ms only with the exec fix. Refresh: FAIL for a login shared by two VMs (`flock` kept 141 and 109 of 600 updates). The same loss happens on one machine today (293 and 101; #1493), so the far home is not shown to be worse, except one run of the `mkdir` lock that kept 590 of 600 against 600 locally (two runs, unresolved). Run with two VMs on one host, not two machines. Real login: not run | Replay as built: an exclusive create failed with `File exists`, an append ran twice, a rename failed with ENOENT; with ids and kept results all three ran once. Mock agent start at 40.9 ms never started (10 s limit), 0.36 s with the fix; stand-in turn 1.9 s against 0.15 s local. Codex-style `flock` over two VMs kept 141 and 109 of 600 updates over the link, 293 and 101 with the home served locally | [replay](two-machines/README.md#b6-home-over-the-link-replay-gate), [speed](two-machines/README.md#b6-home-over-the-link-speed-gate), [Refresh](two-machines/README.md#b6-home-over-the-link-refresh-gate), [A3](one-machine/README.md#a3-how-agents-write-their-login-and-conversation-files), [A4](one-machine/README.md#a4-the-refresh-gate) |
| Freeze and thaw | Pass for a freeze alone in all modes. With a server restart while frozen: fail on today's code for Enhanced and Background over ACP (recovery gives up after about a minute); the existing reattach passes when called again (R2). A change to recovery, inside the design | 12 of 12 sessions ended as the unfrozen baseline did across 30, 60 and 300 s; 0 lines lost. Restart while frozen 300 s: recovery waited 65 s per keeper, then `enhanced session failed`; reattach by a second restart took 1.76 s and 2.33 s with 480 of 480 ticks | [A1](one-machine/README.md#a1-freeze-and-thaw-plan-question-2), [B8](two-machines/README.md#b8-freeze-the-group) |
| Heartbeat under load | Two connections pass (worst 0.5 s on the slowest profile); one connection fails there (12.0 s) | 5 Mbit/s, 50 ms each way, 1% loss: two connections worst 497 ms, one connection worst 12.0 s with 9 heartbeats over 10 s. On the fast private network both pass (worst 1.4 ms and 71 ms) | [heartbeat](heartbeat/README.md) |
| The brake | Pass on one machine and on the host; the guard skipped VMs with a command in flight (fail, named) | One machine: froze every VM at +57 s at 3141 MiB available, lowest 2951 MiB, no OOM. Host: three 11 GiB fills froze 0.12 to 0.39 s after the first 200 ms sample under the floor (`two-machines/raw/b4-run1.txt:17`, `:53`; in the third round the freeze came before the first such sample), also with the link cut, lowest 2.76 GiB. The guard saved none of three VMs that each had a `cloudfield ssh` command in flight | [A2](one-machine/README.md#a2-the-brake), [B4](two-machines/README.md#b4-the-brake-two-machine-half) |
| Throughput | Launch passes the 2x limit to 20 ms added each way, fails at 50 ms; echo passes at every delay; bulk terminal output falls steeply with delay | Launch 658 ms at 0.26 ms, 954 ms at 41.0 ms, 1374 ms at 101.4 ms against a limit of 1148 ms (2 x 574 ms); the launch here has no home, checkout or agent, and the helper's boot calls are made on the host, so a real far launch pays more round trips. Echo p99 43.13 ms at 41.0 ms against a limit of 61.0 ms. Lossless output 68.7 MiB/s local, 5.24 at 10.6 ms, 0.61 at 101.4 ms | [B1](two-machines/README.md#b1-numbers) |
| The primary's cost | Numbers only | Idle VM about 0.6 ms CPU a minute, no memory growth; busy terminal 0.32 core; file service 24 to 30 MiB per VM; 1 GiB snapshot 6.4 s at 0.7 ms, 22.8 s at 40.8 ms, about 9.5 CPU s with `index-pack` | [B5](two-machines/README.md#b5-the-primarys-cost) |
| Cut at the worst moment | Pass 48 of 48, after the primary's rule for an interrupted call was set per operation; in 2 of the 24 cuts the answer had already crossed, so 46 faults hit a call in flight | Link cut or agent killed at 6 points of each of create, boot, save, restore: no VM lost or made twice, no saved memory dropped. The fix was to the primary's judgement of an interrupted call, per operation | [B3](two-machines/README.md#b3-cut-at-the-worst-moment) |
| Suspend and return | Pass with suspend simulated; two faults named | Group frozen from the hook to the reattach (201 s); the ended VM logged nothing after the hook at a 100 ms resolution. Faults: the graceful stop of the ended VM took 2 min 10 s against a frozen guest, and systemd's unit stop set the group's `cgroup.freeze` to 0 for 36 to 51 ms, during which any VM could run (not shown whether one did) | [B7](two-machines/README.md#b7-suspend-and-return) |
| The link itself | Running since 2026-12-03; first 3.5 hours only, weak evidence | 02:48Z to 06:16Z, one SSH connection inside one Azure region, a line a second: 1 connect, 0 drops, 0 round trips over 1 s, median of the per-minute medians 0.70 ms, worst round trip after the first sample 8.77 ms; the first sample, 314 ms, includes connection setup (208 minute lines, `bench/link/link-first-hours.log`). It says nothing about a link between two sites | [log](bench/link/link-first-hours.log), [monitor](bench/link/linkmon.py) |

Also measured, not a row of the plan's table: B8, the group freeze
(heartbeat timer and firewall fallback), in
[two-machines](two-machines/README.md#b8-freeze-the-group). Failed as first
built, passed after a fix within the design: the timer froze the group 30.06
to 30.08 s after the last heartbeat answer in 8 of 8 runs with the fix.

## What should change the build of phase 1

Each item points at its evidence. T is `two-machines/README.md`, O is
`one-machine/README.md`, H is `heartbeat/README.md`.

1. **Recovery must not give up on an unreachable machine's sessions, and
   must be able to reattach one session while the server runs.** Today a
   restarted server meets a silent Enhanced or Background-over-ACP guest,
   waits 65 s per keeper and parks the session `Disconnected`; nothing
   reattaches at the thaw, and a person's message is refused. Today's
   `connect(openRestore)` adopted both keepers in under 2.5 s when called
   again, so no new attach mechanism is needed. The rule "after a restart
   the agent starts with the group frozen" would do this to every Enhanced
   session on every host. (O, A1 variant R, R2)
2. **Recovery time must not count silent hosts.** Recovery is `ceil(n / 4)`
   x 65 s (measured 1 min 5 s for 4 sessions, 2 min 10 s for 8); 17 to 20
   by the formula is over the 5 minutes after which the plan rolls an
   update back. (O, A1 "Recovery time")
3. **The server cannot see a group freeze in `cgroup.freeze`**: each unit
   reads `0` while `cgroup.events` reads `frozen 1`. Read `cgroup.events`,
   or be told; the freeze check should read both. A per-VM freeze does not
   hold across a server stop (the stopping server thawed the VMs after 9
   s), and the brake's per-VM thaw cannot undo a group freeze. (O A1 and
   A2, T B8, T B7)
4. **A wake on a host whose group is frozen blocks until the thaw** (one
   wake spent 32.4 s in the unit step), so a wake must check the group
   freeze first. (O, A2 part 2)
5. **A VM with a command in flight is neither saved nor run while memory is
   short**: `saveCandidate` skips it as held awake. (O, A2 part 1)
6. **End an ended generation with `cgroup.kill`, never a graceful stop or a
   systemd stop while the group is frozen**: the stop took 2 min 10 s and
   systemd's stop thawed the whole group. Anything that stops a unit while
   the group is frozen must be ruled out. (T, B7)
7. **The sleep hook is part of the design** (inferred, not shown): the
   agent's grace check and the timer count monotonic time, which a real
   suspend stops. (T, B7)
8. **The freeze timer needs `StartLimitIntervalSec=0`, and a failed push is
   a fault.** Restarted every 2 s it hit systemd's start limit, failed, and
   nothing froze in 60 s. (T, B8)
9. **The host agent's restart must bring back the VMs' DNS relay**: it lives
   in the engine's process and lookups failed for 4 minutes after the
   agent's kill. (T, B8)
10. **One engine per machine.** Two processes that each own a VM engine
    collide on tap devices. (T, B1)
11. **Count round trips on the launch path.** The launch pays seven; the
    plan's cut adds the helper's boot calls (four or more), a home and a
    pack. At 41 ms the launch is already 1.66 x local without them. (T, B1)
12. **Terminal and other bulk reads need more than one read in flight, or
    larger reads, across a link.** One 64 KiB unary read per round trip
    gives 5.24 MiB/s at 10.6 ms against 68.7 local. Git objects are a
    stream of 256 KiB chunks and are not affected. (T, B1, B5)
13. **A long link caps every stream at 2 MiB per round trip** (the SSH
    channel window in `x/crypto/ssh`): 44.9 MiB/s at 40.8 ms. A larger
    window or several channels. (T, B5)
14. **Heartbeats get their own SSH connection.** One connection shared with
    bulk data crossed the 10 s limit on a 5 Mbit/s link with loss. (H, slow
    link)
15. **The host must list half-made VMs.** A create cut by the agent's death
    leaves a directory with no `vm.json` that `list` does not show and that
    blocks the same create; or the rule is "interrupted create: destroy,
    then create". (T, B3)
16. **"Interrupted" needs a rule per operation**: boot again (the guest can
    be up with no session), save again (the snapshot can be on disk with
    the record unsaved), restore again, never boot (`start` of a saved VM
    discards its saved state). (T, B3)
17. **"Exited" is not "stopped" during a restore**: the record reads exited
    for the first 136 to 148 ms of every restore with the unit active.
    (T, B3)
18. **The home's file service needs request ids and kept results.** As
    built, a repeat after a lost answer fails or runs twice; with them all
    three replays pass. A repeat whose result is lost for good fails with
    EIO. (T, B6 replay)
19. **The helper's exec trampoline must not be preempted while it execs
    from the home.** At 40.9 ms the preemption signal interrupted every
    `execve` retry and no agent installed in the home started
    (`GODEBUG=asyncpreemptoff=1` for the trampoline: 0.18 to 0.35 s). (T,
    B6 speed)
20. **A login shared by VMs needs locks and coherence from the file
    service.** `flock` and `fcntl` are kept by each guest kernel and hold
    only inside one VM, on main today as over the link; a login replaced by
    rename can be read cut short; OpenCode rewrites its login in place and
    can leave it corrupt for readers. Until then, one VM per login at a
    time. Claude Code and Codex never leave a half-written login under a
    cut. (T, B6 Refresh; O, A3)
21. **The primary's cap is set by CPU first**: about 30 MiB per VM whose
    home is served, so on the order of 1000 by memory; a busy terminal takes
    a third of a core. (T, B5)

## Not shown, and what each needs

- **A real login**: the Refresh gate with real agents refreshing a real
  login, the vendors' answers to a reused refresh token (Codex sends the
  same token twice under contention), and whether `mkdir` and `flock`
  locks hold between two machines. Needs a spare login (never a personal
  one). The script for the real Refresh gate (a spare login, run by a person) is not in this record; it is in a separate pull request, to be linked from #1423.
- **A real agent with a real model**: a model request in flight across a
  freeze, and the home traffic of a real turn. Needs a real agent against
  the mock model (`docs/testing.md`, "Real agents against a mock model") on
  the VM runtime, or a login.
- **A freeze longer than 5 minutes** (stall threshold 10 min, `stream-quiet-grace`
  5 min) and **an idle session frozen** (the idle-sleep save meeting a
  frozen guest). Need `a1-run.sh slice-900 slice 900` and a run that
  freezes after the turn ended.
- **A terminal client reattaching at its offset after an ACP reattach**
  (R2's clients started before the server listened). Needs `a1-r2.sh` with
  the clients started after the server answers.
- **sshd on the host during the brake** (A2): the probe failed before the
  fill too; needs the corrected `bash -c` probe run again.
- **A cut that outlasts the grace period during an operation that outlasts
  it** (the plan's "a freeze stops the clock"): not built. A checkout on a
  disk: not in these VMs.
- **A real suspend**, where the monotonic clock stops. Needs a machine whose
  suspend returns by itself.
- **A real task that cannot be frozen**, for the firewall fallback; shown
  with a stand-in.
- **The real server's per-session cost** (store, events, dashboard) on the
  primary; the prototype's primary is not the server.
- **The link between machines under loss, jitter and a bandwidth limit in B1**:
  the slow link there adds delay only. Heartbeats on a shaped link are in H.
  Many hosts at once, bursty loss, and a heartbeat that is a real RPC rather
  than `cat`: not measured.
- **Repeats**: most A1 runs and the B2 profiles were made once or twice.

## Found on the way

- [#1493](https://github.com/3xDevOps/cloudfield/issues/1493): the home
  served to a session VM has no lock calls, so `flock` and `fcntl` locks
  hold only inside one VM; two sessions of one member sharing a login on
  one machine lose updates today (stand-in writers).
- [#1496](https://github.com/3xDevOps/cloudfield/issues/1496): a
  Background-over-ACP session stays `Working` after its turn ended. The
  server ends the run with `kill -USR1 1` as the session's user; PID 1 of
  the VM is root (`kill: Operation not permitted`).

## Rebuild the bench

`bench/azure/` creates and removes the machines; `bench/prep/` prepares
one; `bench/link/` is the week-long link monitor. Set `MM_RG` to a resource
group you may use, edit the placeholders in `bench/azure/env.sh` (`MM_SUBNET`
holds a documentation range, 192.0.2.0/24, as an example), and use a
machine size with nested virtualization (the default is `Standard_D8ds_v4`).

1. `bench/azure/net.sh <your public address>`: network and firewall rule
   admitting that address on port 22.
2. `bench/azure/vm.sh primary` and `bench/azure/vm.sh host`.
3. `bench/prep/run-prep.sh <public address>` for each machine: the local
   NVMe disk as XFS for the data directory, build tools, Go, a clone of the
   repository.
4. Track A (one machine): `one-machine/scripts/01-build.sh` to
   `05-codex-background.sh` in order, then the `a1`, `a2`, `a3` and `a4`
   scripts named in `one-machine/README.md`.
5. Track B (two machines): follow "How the prototype is built and run" in
   `two-machines/PROGRESS.md` (`setup-machine.sh` on both, `link-keys.sh`,
   `start-proxy.sh`, `start-host.sh`), then the `b*.sh` scripts named in
   `two-machines/README.md`. The prototype is the branch
   `spike/multi-machine-prototype`.
   `two-machines/scripts/b8.sh` needs `PROBE_IP`, an external address that accepts TCP
   connections on port 443.
6. Heartbeat: `heartbeat/scripts/` (`all.sh`, `all_long.sh`, `slow/`).
7. Link monitor: `bench/link/install-linkmon.sh <host> <primary>
   <primary private address>`.
8. `bench/azure/teardown.sh` deletes the resources carrying the run tag and
   prefix, never the group.

`proof/` holds the scripts that checked the update path against the
test server (`proof/HOWTO.md`).

## What stood in for what

- **Agents** are the repository's mock agents (`fake`, and the ACP mock as
  Enhanced's adapter and as Background over ACP); no real agent, login or
  model. A3 and A4 ran the public Claude Code, Codex and OpenCode binaries,
  never signed in, against a local mock model and a local token endpoint
  with a planted fake login.
- **Writers** in B6 Refresh are stand-ins (`cmd/spike-writer` on the
  prototype branch) that write a login the way A3 traced each agent.
- **Suspend** is a freeze hook, then SIGSTOP and SIGCONT for 70 s; the
  machines were not suspended and the monotonic clock kept running.
- **The slow link** in B1 is a userspace proxy adding delay each way; in
  the heartbeat run it is `tc` with `netem` on a second `sshd`.
- **The primary and the host** in track B are a throwaway prototype on
  branch `spike/multi-machine-prototype`, never merged and never a pull
  request: a journal, a tunnel, a file service per VM and a host agent
  around the unchanged VM engine. No scheduler, session or store.
- **An unfreezable task** for the firewall fallback is a file that tells
  `freeze-group` to write nothing.
