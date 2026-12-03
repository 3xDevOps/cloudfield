PASS

Pull request #1541, branch `feat/host-vm` at 26f3b20b8, merged onto
`origin/main` 7da87341d (schema v128) on the machine as 3c79d0db6.
One-machine test server for session VMs (`<server>`), mock agents,
2026-12-03 13:50-14:06 UTC. Details in transcript.md, outputs in raw/.

Shown, same commands on main and on the branch:
- Steps 1-3: W kept working through the update (tick 526 to 531 in 5 s),
  S stayed asleep and woke, C1 stayed closed and reopened, a new launch
  slept after 340 s, woke and closed. No new kind of WARN/ERROR line.
- No migration ran: no journal line matching `migrat` after the update,
  schema 128 before and after with one row per version, `.schema runs`
  identical.
- No `generations.json`, `.generations.*`, `.journal-*` or `*journal*` file
  under /var/lib/aether or /etc/aether (outside checkouts/ and build/), on
  main or on the branch. Every path written during the branch run is of a
  kind main's run wrote, or the new binary's own copies.
- No server journal line naming hostvm or hostcall on either build.

Not shown, and why:
- The host VM service itself: nothing starts it on this branch, so there is
  no call to drive (its own tests are in the pull request).
- The search for a journal file is by name; the service's journal path is
  whatever its caller passes, and no caller exists yet.

Restart timings: systemctl to the first answered client call / to
`scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.33 s | 0.21 s | 39 ms |
| main | restart 2 | 0.28 s | 0.14 s | 24 ms |
| main | restart 3 | 0.30 s | 0.16 s | 36 ms |
| branch | first start | 0.25 s | 0.16 s | 43 ms |
| branch | restart 1 | 0.30 s | 0.16 s | 22 ms |
| branch | restart 2 | 0.27 s | 0.15 s | 36 ms |
| branch | restart 3 | 0.29 s | 0.18 s | 32 ms |
| main | restore start | 0.23 s | 0.16 s | 49 ms |

Restore: server stopped, the database copy from just before the branch
install and main's binaries put back, source at 7da87341d, started, active.
W and S closed by the after-restore check.
