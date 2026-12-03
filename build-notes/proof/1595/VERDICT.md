PASS

Pull request #1595, branch `feat/home-unit` at 25c8b3d6a, merged onto
`origin/main` 57aa7111e on the machine as 11d8c8738 (diff: the `vm-home`
dispatch in cmd/aether-server/main.go, internal/hosthome, one docs line; a
conflict in docs/testing.md alone, resolved as the union of both sides).
Main build: 57aa7111e, rebuilt from source at the start (schema 128, no
migration on either build). One-machine test server for session VMs
(`<server>`), mock agents, 2026-12-03 20:09-20:29 UTC. Details in
transcript.md, outputs in raw/out/. (root-test.md in this directory is the
earlier root test on the other machine, not this run.)

No unit runs on this build, as the description says ("Inert: Nothing calls
`Manager` yet"). With W working, S asleep or awake and a new session H
running: `systemctl list-units --all 'aether-home-*'` listed 0 units on main
and on the branch, no `aether-server vm-home` process, no
`/var/lib/aether/hosts` directory; the VMs' homes were the `fuse.aether`
mount served by the five `vm-monitor` processes, as on main, and a file
written in H's home read back on both builds.

Shown, same commands on main and on the branch:
- Steps 1-3: W kept working through the update (tick 595 to 600 in 5 s,
  1084 after the restore), S stayed asleep and woke, C1 stayed closed and
  reopened, a new launch slept after 335 s (main 335 s), woke and closed.
  Schema 128 and `.schema runs` identical in all four snapshots;
  `cloudfield-server status` after the drive differs only in free disk and
  count time.
- Root test on this machine, as root, server running:
  `TestKVMHomeUnitServesItsShare` passed 3 of 3 (0.32 s, 0.31 s, 0.31 s).
  Each run's two units: User aether-home-run-hosthometest1/2,
  DynamicUser=yes, uids 65498 and 63480 (not root, different), CapEff and
  CapAmb 0x1f (the five capabilities), NoNewPrivs 1, Seccomp 2,
  SystemCallFilter=~connect io_uring_enter io_uring_register io_uring_setup
  open_by_handle_at, SystemCallArchitectures=native, MemoryMax=268435456,
  MemorySwapMax=0, Restart=on-failure, ProtectSystem=strict, ProtectHome=yes,
  PrivateDevices=yes, RestrictAddressFamilies=AF_UNIX. After: no
  aether-home unit, /opt as before. systemd 255.4, libseccomp 2.5.5.
- Journal, whole system, both periods: the only aether-home lines are the 30
  start/stop lines of the root test's units; 0 lines on system calls,
  seccomp or capabilities; EPERM 2 on main (both `fwupd`), 0 on the branch;
  "refused" 0 and "Input/output error" 0 on both. Server WARN/ERROR: only
  the known missing `aether/browser:test` image warning (11 on main, 7 on
  the branch). No new kind of line.

Not shown, and why:
- Everything under "If a unit runs" in the brief (a unit's settings for a
  real VM, the file workload through a unit, a writable `/home` share,
  the unit gone after a close, two sessions of one member): no session
  starts a unit on this build. The root test's units cover settings and
  identity only, with shares under /opt.
- A share under `/home` staying writable under `ProtectHome`: not tried here
  either.

Restart timings: systemctl to the first answered client call / to
`scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.42 s | 0.26 s | 51 ms |
| main | restart 2 | 0.35 s | 0.20 s | 33 ms |
| main | restart 3 | 0.33 s | 0.21 s | 34 ms |
| branch | first start | 0.28 s | 0.17 s | 43 ms |
| branch | restart 1 | 0.35 s | 0.20 s | 42 ms |
| branch | restart 2 | 0.30 s | 0.19 s | 34 ms |
| branch | restart 3 | 0.32 s | 0.18 s | 26 ms |
| main | restore start | 0.30 s | 0.18 s | 41 ms |

Restore: server stopped, the database copy from just before the branch
install and main's binaries put back (`cmp` equal), source at 57aa7111e,
started, active. W and S closed by the after-restore check.
