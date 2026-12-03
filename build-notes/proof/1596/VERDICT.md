PASS

Pull request #1596, branch `feat/home-estale-renamed` at 903079d9f, merged
onto `origin/main` c692ad498 on the machine as 445d9f898 (diff: fs_linux.go,
the new KVM test, two docs). Main build: c692ad498, rebuilt from source at
the start (schema 128, no migration on either build). One-machine test
server for session VMs (`<server>`), mock agents, 2026-12-03 17:28-19:03
UTC. Details in transcript.md, outputs in raw/out/. (root-test.md in this
directory is the earlier root test on the other machine, not this run.)

Shown, same commands on main and on the branch:
- Steps 1-3: W kept working through the update (tick 2795 to 2800 in 5 s),
  S stayed asleep and woke, C1 stayed closed and reopened, a new launch
  slept after 320 s (main 335 s), woke and closed. Schema 128 and
  `.schema runs` identical; `cloudfield-server status` differs only in free
  memory, disk and count time.
- Rename writer and `cat` reader in one session, two shells, 2,000
  replacements by `printf ... > f.tmp; mv f.tmp f`: main 104 / 133 / 107
  failed reads of about 4,930, every one `cat: f: No such file or
  directory`; branch 0 / 0 / 0 failed of about 4,925. No read on either
  build was anything but a whole `version N` line; the writer never failed.
- Two sessions of the same member share the home on this server (a file
  written in RA read back in RB). Writer in RA, reader in RB: 0 failed reads
  on main (6,501 / 6,298 / 6,357 reads) and 0 on the branch (5,896 / 5,801 /
  5,789). So this case (#1493's comment) does not show the fault on main
  here, and the branch changes nothing in it that this check can see.
- 50 editor-style saves (temp file, rename) with `git status` and
  `git commit -a` each: 0 failures, 51 commits, clean tree, `git fsck`
  silent, on both builds.
- File workload from the #1524 proof, three runs, medians in seconds (main /
  branch / change): create 2,000 30.38 / 30.87 / +1.6%; append 10,000
  119.03 / 117.73 / -1.1%; rename 1,000 18.87 / 19.12 / +1.3%; git init +
  commit 115.53 / 117.64 / +1.8%; read back 15.33 / 15.52 / +1.3%. No step
  over 25% slower in any run (largest single-run gap: git 119.02 s against
  main's median 115.53 s, +3.0%). Same checksum a8a302ff8449f801 and clean
  commit in all six runs.
- 20 of 20 script starts from the home and 20 of 20 mock-agent launches
  (pong) on both builds.
- `grep -c` of "Stale file handle" and "Input/output error": main 28 VMs
  touched, branch 29; every VM's console.log, monitor logs and unit journal
  0 for both; server journal 0 for both, on both builds.
- Journal WARN/ERROR lines: only the missing `aether/browser:test` image
  warning, 33 times on main, 29 on the branch. No new kind of line.

Not shown, and why:
- An ESTALE reaching a program: none of the reader's errors on the branch
  say "Stale file handle", and nothing counts the ESTALE answers the
  service gives, so whether `Open` took the new branch is shown only by the
  missing ENOENTs (344 on main, 0 on the branch).
- The two-session case failing on main: it did not fail, so the run
  cannot show the branch fixing it.
- The guest kernel log, as in the #1524 proof (not readable as the session
  user); the VM console and unit journal were checked instead.

Restart timings: systemctl to the first answered client call / to
`scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.41 s | 0.28 s | 49 ms |
| main | restart 2 | 0.32 s | 0.19 s | 48 ms |
| main | restart 3 | 0.35 s | 0.20 s | 30 ms |
| branch | first start | 0.29 s | 0.14 s | 29 ms |
| branch | restart 1 | 0.31 s | 0.23 s | 58 ms |
| branch | restart 2 | 0.31 s | 0.17 s | 32 ms |
| branch | restart 3 | 0.33 s | 0.19 s | 33 ms |
| main | restore start | 0.22 s | 0.20 s | 60 ms |

Restore: server stopped, the database copy from just before the branch
install and main's binaries put back (`cmp` equal), source at c692ad498,
started, active. W and S closed by the after-restore check.
