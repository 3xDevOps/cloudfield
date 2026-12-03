PASS

Pull request #1524, branch `feat/home-kept-results` at f01d90a0d (one
commit newer than the brief's d2a40c6f8; it is the head `gh pr view 1524`
shows), merged onto `origin/main` 85ed6cddd (schema v127) on the machine as
2b837d232. One-machine test server for session VMs (`<server>`), mock
agents, 2026-12-03 09:48-12:00 UTC. Details in transcript.md, outputs in
raw/.

Shown, same commands on main and on the branch:
- Steps 1-3: W kept working through the update (tick 4524 to 4529 in 5 s),
  S stayed asleep and woke, C1 stayed closed and reopened, a new launch
  slept after 340 s, woke and closed. No migration; schema 127 and
  `.schema runs` identical; no new kind of WARN/ERROR line.
- The home is the FUSE mount `aether-home /root fuse.aether`. File
  workload, 3 runs each, medians in seconds (main / branch / change):
  create 2,000 files 30.17 / 29.85 / -1%; append 10,000 lines 115.49 /
  115.89 / +0.3%; rename 1,000 18.23 / 18.25 / +0.1%; git init + commit
  114.80 / 109.34 / -5%; read back with checksums 15.16 / 14.46 / -5%. No
  step was more than 25% slower in any run (the largest single-run gap:
  rename 19.41 s on the branch against main's slowest 18.40 s, +5.5%).
  Every run on both builds read back the same checksum (a8a302ff8449f801),
  2,001 files, 10,000 lines, a clean commit.
- Memory of the VM's unit, before / after the workload: main 756.2 / 643.6
  MB, branch 748.1 / 632.7 MB; the monitor process (`aether-server
  vm-monitor`) RSS main 55,376 / 49,636 KiB, branch 54,500 / 48,180 KiB.
- A script in the home run through `cloudfield ssh`: 20 of 20 on both.
  The mock agent from `$HOME/.local/bin/acp-mock`: 20 of 20 launches
  answered `pong` on both (launch to turn end, median 4.46 s main, 4.07 s
  branch).
- Write loop across a sleep: at one line every 200 ms the VM fell asleep
  with the loop running on both builds, the file did not grow while asleep
  (main 1578 lines, branch 1533, 30 s apart), and after the wake and stop
  it held every number once, in order (main 1..1727, branch 1..1679, 0
  duplicates, checked in the VM and from the host).
- `TestKVMStartExecsAProgramFromASlowHome` (tag kvm, as root): passed 3 of
  3 on the branch build (0.72 s each).

Not shown, and why:
- The brief's loop at one line every 10 ms never let the VM sleep, on
  either build: it kept the VM's unit at 1.65 (main) and 1.70 (branch)
  host cores, and a VM over half a core in the guest stays awake
  (`internal/scheduler/sleep.go`). The 15-minute file was intact on both
  (41,399 and 47,099 lines in order, no duplicate). That is why the 200 ms
  loop above was added.
- Whether a home call was in flight at the moment of either save: the
  file shows no lost or repeated line, but nothing records a cut call.
- The loop was started with `setsid nohup ... &` on main and with
  `setsid -f` on the branch. The first form did not survive the ssh exec's
  end on the branch, nor on a VM launched on main and running main's
  helper (`scripts/probe-detach.sh`), so it is a race in how the ssh exec
  ends its descendants, the same on both builds, not a change of #1524.
  The loop itself is the same script.
- The KVM test was not run on main: the test file is new in this branch.

Restart timings: systemctl to the first answered client call /
to `scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.29 s | 0.24 s | 60 ms |
| main | restart 2 | 0.21 s | 0.14 s | 32 ms |
| main | restart 3 | 0.21 s | 0.14 s | 37 ms |
| branch | first start | 0.24 s | 0.15 s | 44 ms |
| branch | restart 1 | 0.24 s | 0.18 s | 55 ms |
| branch | restart 2 | 0.26 s | 0.15 s | 40 ms |
| branch | restart 3 | 0.27 s | 0.20 s | 61 ms |
| main | restore start | 0.37 s | 0.20 s | 0 s |

Restore: server stopped, the database copy from just before the branch
install and main's binaries put back, source at 85ed6cddd, started,
active. W and S closed by the after-restore check; nothing of the
branch-only sessions is left.
