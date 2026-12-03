PASS

Pull request #1522, branch `feat/host-stage-sources` at 2e0c170a5, merged
onto `origin/main` 85ed6cddd (schema v127) on the machine as 5c1b8bd77; the
merge held only the pull request's five files. One-machine test server for
session VMs (`<server>`), mock agents, 2026-12-03 09:25-09:50 UTC. Details
in transcript.md, outputs in raw/.

Shown:
- Main rebuilt: the server was on a3e8036d5 at schema 126; the database was
  copied with the server stopped (`/var/lib/aether/verify/db-pre-main/`),
  main 85ed6cddd migrated it to 127.
- Steps 1-3 on main and on the branch: W kept working through the update
  (tick 759 to 765 in 5 s), S stayed asleep and woke, C1 stayed closed and
  reopened, a new launch slept after 340 s (main) / 315 s (branch), woke and
  closed. No migration on the branch; schema 127 and `.schema runs`
  identical; `cloudfield-server status` the same but for GiB figures and
  the time. No new WARN/ERROR line: the only one on either build is the
  missing `aether/browser:test` warning.
- The one path the change touches, `fromDocker`: Docker had no `aether/`
  image, so one was made per build with `docker commit` of the standard
  image (`aether/verify-1522:main`, `:branch`, 2.86 GB) and set as
  `standard-image`. On both builds the session launched from it, ran the
  agent (`tick 1`), and `/etc/verify-1522` inside the VM read `main` /
  `branch`, so the base disk came from that image; the launch call took
  31.8 s on main and 33.3 s on the branch (each a full spool and base
  build); the store tagged the reference; the spool directory was empty
  after.
- A reference that does not exist failed the same on both builds, and the
  session and journal show the same text, byte for byte apart from the run
  id: `provisioning: scheduler: resolve environment user: vm runtime: image
  aether/verify-1522:missing: runtime: save image aether/verify-1522:missing:
  Error response from daemon: No such image: aether/verify-1522:missing`.
- `go test ./internal/vmimage/ ./internal/gitengine/` passes on both builds
  on the machine; `-tags integration TestCheckoutFromTheBasePack` passes on
  the branch.

Not shown, and why:
- The `vmimage: read <ref> from Docker:` prefix. A missing reference does
  not reach it on either build: Docker refuses `docker save` before any
  bytes, so the error comes from `SaveImage` (`runtime: save image ...`),
  as above. The prefix belongs to a failure while reading or parsing the
  stream, which a real Docker could not be made to produce here; no test of
  the package checks that text either (grep of `from Docker` in its tests
  finds nothing).
- The new functions (`ImportImage`, `Images`, `BasePack`,
  `FillCheckoutFromPack`) have no caller in the server, so only their tests
  exercise them.

Restart timings: systemctl to the first answered client call /
to `scheduler: recovery: sessions done` / the server's took=.

| Build | Run | client | recovery_done | took |
| --- | --- | --- | --- | --- |
| main | restart 1 | 0.22 s | 0.17 s | 49 ms |
| main | restart 2 | 0.20 s | 0.14 s | 38 ms |
| main | restart 3 | 0.32 s | 0.13 s | 32 ms |
| main | restart (image set) | 0.22 s | 0.15 s | 37 ms |
| branch | first start | 0.17 s | 0.11 s | 31 ms |
| branch | restart 1 | 0.20 s | 0.12 s | 26 ms |
| branch | restart 2 | 0.22 s | 0.16 s | 35 ms |
| branch | restart 3 | 0.22 s | 0.14 s | 40 ms |
| branch | restart (image set) | 0.31 s | 0.16 s | 43 ms |
| main | restore start | 0.22 s | 0.20 s | 85 ms |

Restore: server stopped, the database copy from just before the branch
install and main's binaries put back, source at 85ed6cddd, started,
active, schema 127. W and S closed by the after-restore check. Left on the
machine: the Docker images `aether/verify-1522:main` and `:branch` and
their base disks in the VM image store (tags in
`/var/lib/aether/vm/images/tags.json`); `server.conf` is as before.
