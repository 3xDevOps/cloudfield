PASS

Pull request #1524, branch `feat/home-kept-results` at 4662545f2 (the head
the lead named mid-run, one commit on top of the brief's 680b21580; the
update step fetched it after that push), merged onto `origin/main`
7da87341d (schema v128) on the machine as 2ac93ece0. Every branch result
below is from 4662545f2; nothing ran on 680b21580. Main results are from
7da87341d. One-machine test server for session VMs (`<server>`), mock
agents, 2026-12-03 12:08-13:45 UTC. Details in transcript.md, outputs in
raw/.

Shown, same commands on main and on the branch:
- Steps 1-3: main rebuilt migrated 127 to 128 once (copy from before in
  /var/lib/aether/verify/db-pre-v128/). W kept working through the update
  (tick 2146 to 2151 in 5 s), S stayed asleep and woke, C1 stayed closed
  and reopened, a new launch slept after 340 s, woke and closed. No
  migration on the branch; schema 128 and `.schema runs` identical; no new
  kind of WARN/ERROR line.
- File workload in the FUSE home, 3 runs each, medians in seconds (main /
  branch / change): create 2,000 28.63 / 30.08 / +5%; append 10,000 112.04
  / 118.68 / +6%; rename 1,000 17.80 / 18.83 / +6%; git init + commit
  110.43 / 117.10 / +6%; read back 14.64 / 15.53 / +6%. No step more than
  25% slower in any run (largest single-run gap: git 119.02 s against main's
  median 110.43 s, +7.8%). Same checksum a8a302ff8449f801, 2,001 files,
  10,000 lines, clean commit in every run.
- 20 of 20 script starts from the home and 20 of 20 mock-agent launches
  (pong) on both builds.
- Append loop at 200 ms across sleep and wake: branch, five cycles in a
  row in one session (asleep 1611/3113/4639/6171/7708 lines, no growth over
  30 s asleep, growing again after each wake): 7,809 lines, every number
  once, in order, from the VM and from the host. Loop stderr 0 lines.
  Main, one cycle: 1,671 lines, intact, stderr 0 lines.
- Server restart with a session appending: main 264 lines, branch 267,
  intact, the loop kept writing through the restart, stderr 0 lines.
- `grep -c 'Input/output error'` over each whole drive: main 30 VMs touched,
  branch 40; every VM's console.log, monitor logs and unit journal 0; the
  server journal 0 on both. Also 0 for each loop session's own logs
  (pattern also matching `EIO`).
- As root, three times each on the branch build: both
  `TestKVMRepeatedCallsRunAtMostOnce` (internal/guest/home) and
  `TestKVMStartExecsAProgramFromASlowHome` (internal/guest/helper) passed
  3 of 3. The first test logged the same in every run: the guest got
  `Input/output error` for an exclusive create, an append (`I/O error`) and
  a rename cut by a service restart, and the append lost before the service
  read it ran with no error. The second: started and ended in 511-513 ms.

Not shown, and why:
- Inside the VM, the guest kernel log could not be read as the session user
  (dmesg returned nothing, `sudo -n` not allowed) and the VM has no
  journalctl. The guest console (console.log on the host) and the VM unit's
  journal were checked instead: 0 lines.
- Whether a home call was in flight at the moment of a save or the restart:
  nothing records a cut call; the files show no lost or repeated line.
- The KVM tests were not run on main: their files are new in the branch.

Restart timings: systemctl to the first answered client call / to
`scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.29 s | 0.21 s | 47 ms |
| main | restart 2 | 0.27 s | 0.18 s | 45 ms |
| main | restart 3 | 0.28 s | 0.16 s | 37 ms |
| main | restart, loop session running | 0.45 s | 1.77 s | 1.514 s |
| branch | first start | 0.25 s | 0.14 s | 38 ms |
| branch | restart 1 | 0.29 s | 0.19 s | 54 ms |
| branch | restart 2 | 0.30 s | 0.19 s | 45 ms |
| branch | restart 3 | 0.28 s | 0.15 s | 33 ms |
| branch | restart, loop session running | 0.34 s | 0.77 s | 573 ms |
| main | restore start | 0.27 s | 0.24 s | 112 ms |

(The two loop-session restarts had many lingering VMs from the launches; one
each, not a comparison.)

Restore: server stopped, the database copy from just before the branch
install (schema 128) and main's binaries put back, source at 7da87341d,
started, active. W and S closed by the after-restore check.
