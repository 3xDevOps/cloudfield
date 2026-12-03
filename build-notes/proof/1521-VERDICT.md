PASS

Pull request #1521, branch `feat/host-stage` at d112aa719, merged onto
`origin/main` 61b8fc6c8 (schema v128) on the machine as 10693f5fc, no
conflict. One-machine test server for session VMs (`<server>`), mock
agents, 2026-12-03 14:09-14:27 UTC. Details in transcript.md, outputs in
raw/.

Shown, same commands on main and on the branch:
- Steps 1-3: W kept working through the update (tick 538 to 543 in 5 s),
  S stayed asleep and woke, C1 stayed closed and reopened, a new launch
  slept after 310 s, woke and closed. No new kind of WARN/ERROR line.
- No migration ran: no journal line matching `migrat` after the update,
  schema 128 before and after with one row per version, `.schema runs`
  byte-identical.
- No new directory or file kind under /var/lib/aether: the top two levels
  (run ids and hashes folded, 65 kinds) are identical before and after on
  main, before and after on the branch, and between the two builds. Every
  file the branch run wrote is of a kind main's run wrote.
- No server journal line matching `hoststage` on either build.
- `go test -count=1 -race ./internal/hoststage/...` as root, three times:
  4 tests pass each time, 0 fail, 0 skipped, no data race. The package has
  no `//go:build` tag, so no tagged run.

Not shown, and why:
- The transfer protocol itself on the server: nothing calls it on this
  branch, so there is nothing to drive (its tests are above).

Restart timings: systemctl to the first answered client call / to
`scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.29 s | 0.28 s | 87 ms |
| main | restart 2 | 0.29 s | 0.18 s | 37 ms |
| main | restart 3 | 0.31 s | 0.16 s | 27 ms |
| branch | first start | 0.24 s | 0.14 s | 36 ms |
| branch | restart 1 | 0.29 s | 0.18 s | 37 ms |
| branch | restart 2 | 0.30 s | 0.22 s | 48 ms |
| branch | restart 3 | 0.29 s | 0.19 s | 44 ms |
| main | restore start | 0.29 s | 0.19 s | 37 ms |

Restore: server stopped, the database copy from just before the branch
install and main's binaries put back (cmp-equal), source at 61b8fc6c8,
started, active. W and S closed by the after-restore check.
