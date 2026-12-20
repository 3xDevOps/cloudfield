# Review 01: stateful upgrades

Reviewer lens: upgrades of a stateful server with live sessions. Scope: "The
server host", "Inside and around a session", "Releases and updaters", "The
edge" and the first page's "The order". Code references are to `main` at
`204dfacdd`; plan references are line numbers in
`docs/plans/2026-12-03-names-under-the-hood.md`.

## Findings

### 1. Saved VMs from before the move restore into a sandbox that hides their own files

- **Severity:** must fix before building.
- **Plan lines:** 485-494 ("All resolve through a link at the old name"),
  514-519, 733-734, 908-923 (Not known), 1541-1553.
- **Scenario:** A VM host has a session VM that went idle and was saved to
  disk before the move (`vm.json` records `/var/lib/aether/...` paths). The
  operator runs `migrate-names`, and the server now runs with
  `data-dir=/var/lib/cloudfield`. Later the member wakes the session. The
  VM's new transient unit gets `TemporaryFileSystem=/var/lib/cloudfield:ro`,
  built from the current data directory, plus `BindPaths="-/var/lib/aether/..."`
  for each path taken from the stored record (checkout disk dirs,
  `State.Path`, every share source from `rec.Checkouts` and `rec.Mounts`).
  Every bind path runs through the `/var/lib/aether` link into the directory
  the tmpfs covers. Two things decide whether the VM can see its disks and
  shares: how systemd orders a tmpfs at `/var/lib/cloudfield` against binds
  named `/var/lib/aether/...` (by the literal string, `aether` sorts first),
  and whether it re-sorts after it follows the link. The `-` prefix turns a
  missing source into a silent skip. The plan's "all resolve through a link"
  ignores that VM units hide the data directory by its path. This is not
  listed under "Not known", and no PR 4 test covers it: "wake of a pre-move
  session" and "a VM made before the move; freeze and stats" do not cold-start
  or restore a VM that was saved before the move.
- **Evidence:** `internal/runtime/vm/sandbox.go:116`
  (`"TemporaryFileSystem=" + dataDir + ":ro"`), `:41-55` (reveal list from
  `rec.State.Path`, `rec.CheckoutDisks`, `p.shares`, `p.home`), `:133`
  (`BindPaths`); `internal/runtime/vm/engine.go:121` (`root:
  filepath.Join(cfg.DataDir, "vm")`), `:667` (`sandbox(filepath.Dir(e.root), ...)`);
  `internal/runtime/vm/share.go:56-58` (share sources are the stored
  `m.HostPath`).
- **Smallest fix:** While the server is stopped, `migrate-names` rewrites the
  `/var/lib/aether` prefix in every `vm/<key>/vm.json`. It does the same for
  the stored paths in the database (see finding 3). Add "a VM saved before
  the move, restored and cold-started after it" to the PR 4 harness and to
  "Not known" on the three systemd versions.

### 2. On a data directory that is a mount point, the by-hand steps can start the server on an empty directory with a new host key

- **Severity:** must fix before building.
- **Plan lines:** 528-530 (start guards), 532-546.
- **Scenario:** The plan cites `docs/install.md:184-186` as the reason mount
  points exist. That recipe mounts instance storage with a bare
  `sudo mount /dev/nvme1n1 /var/lib/aether` and writes no fstab line. An
  operator pastes the block. The `sed` on `/etc/fstab` changes nothing.
  `umount /var/lib/aether` and `rmdir` succeed. `sudo mount
  /var/lib/cloudfield` fails ("can't find in /etc/fstab"). The pasted block
  goes on: `ln -s cloudfield /var/lib/aether` links to an empty directory,
  and `migrate-names` and the server start against it. PR 1's guard ("a data
  directory with no database while the other name holds one") does not fire,
  because neither name holds a database: the data sits on the unmounted
  device. The server creates a new database and host key, and every member's
  client sees the host key change. The same hole opens when a hand-edited
  fstab line fails to mount at boot. Hosts that use a `var-lib-aether.mount`
  unit instead of fstab are not handled at all.
- **Evidence:** `docs/install.md:184-188` (no fstab line); plan 538-545;
  `internal/server/server.go:323-326` (`MkdirAll`, then open or create the
  database); `server.go:752` (`LoadOrCreateHostKey`).
- **Smallest fix:** Add a guard that does not depend on the other name: a
  host where `/var/lib/aether` is a link, or whose config names
  `/var/lib/cloudfield`, never initializes a new database or host key. It
  refuses and names the missing mount. In the by-hand block, first check
  that the fstab line exists (`grep -q`), stop otherwise, and say to run it
  line by line.

### 3. A routine restore of an old backup replaces the permanent link, and stored paths then point into the restored copy

- **Severity:** must fix before building.
- **Plan lines:** 485-494, 512, 548-551, 572-574, 880.
- **Scenario:** After the move, an operator restores a backup taken before it
  (`tar xzf backup.tgz -C /` of `var/lib/aether`). GNU tar removes the
  `/var/lib/aether -> cloudfield` link and creates a real directory holding
  the old data. The server keeps serving `/var/lib/cloudfield`. Paths stored
  before the move (`runs.worktree`, `run_repos.worktree`,
  `member_merges.archive_path`, `vm.json`, and the bind sources Docker
  recorded for pre-move containers) now resolve into the stale restored tree.
  A woken pre-move container mounts the old checkout, and server-side git
  reads and merges act on it. Nothing reports this. PR 1's two-files guard
  does not cover it: it compares two database files in one directory, and
  here there are two directories.
- **Evidence:** experiment `/tmp/nuh/review-01/tar_restore.sh` (GNU tar 1.35).
  Before the restore: `aether -> cloudfield`. After a plain `tar x`: two real
  directories, `aether` holding `aether.db` and `cloudfield` holding
  `cloudfield.db`. The plan's "rows ... resolve through the permanent link"
  (line 880) makes the link load-bearing for data.
- **Smallest fix:** `migrate-names` rewrites the stored prefixes in the
  database and in `vm.json` while the server is stopped, so the link serves
  people and the bind sources of existing containers only. The server
  refuses to start when `/var/lib/aether` and `/var/lib/cloudfield` are both
  real directories. The release note gives the restore rule: restore into
  `/var/lib/cloudfield`, or use `tar --keep-directory-symlink`.

### 4. `ps`, `top` and `pgrep` will show `cloudfield-serv`, not `cloudfield-server`

- **Severity:** must fix before building (a planned test assertion is false,
  and the monitoring guidance is wrong).
- **Plan lines:** 48 ("`ls -l`, `ps`, `top`"), 779 ("Process monitors
  matching `aether-server` stop matching"), 783-784 ("`ps -o comm=` shows
  `cloudfield-server` (inferred from `execve`, not run)"), decision 5 (297-300).
- **Scenario:** `cloudfield-server` is 17 bytes, and the kernel's `comm` is 15
  plus a terminator. `top`, `ps -e`, `ps -o comm=`, `/proc/<pid>/comm` and the
  journal's `_COMM` show `cloudfield-serv`. `pgrep cloudfield-server` matches
  nothing and warns. Today `aether-server` (13 bytes) fits, so a monitor that
  matches the process name works now and can only be moved to `pgrep -f` or
  a cmdline match. `/opt/cloudfield/cloudfield-server mcp` inside sessions,
  and `cloudfield-internal` (19 bytes), truncate the same way.
- **Evidence:** experiment `/tmp/nuh/review-01/comm.sh`: `comm:
  cloudfield-serv`, `ps -o comm=: cloudfield-serv`, `pgrep: pattern that
  searches for process name longer than 15 characters will result in zero
  matches`.
- **Smallest fix:** Change the PR 4 assertion to `ps -o args=`, or to `comm`
  equal to `cloudfield-serv`. Under "What breaks" and in the release note,
  say process monitors must match with `pgrep -f cloudfield-server`. Tell
  the owner under decision 5 that `top` shows `cloudfield-serv`.

### 5. Stale `aether-server.prev` and `aether.prev` survive the move, and the old manual rollback then succeeds at the wrong thing

- **Severity:** must fix before building.
- **Plan lines:** 767-769, 773-775 ("the old one fails at its first line
  after the move").
- **Scenario:** A host updates (for example `v0.10.0` -> R2) and the update
  commits. `keepPrevious` leaves `/usr/local/bin/aether-server.prev` and
  `aether.prev`, the old binaries, and nothing ever removes them. The
  operator then runs `migrate-names`. Later an update leaves the server
  unable to start, and the operator follows the manual rollback they know
  (`docs/install.md:930-941`). Line 1, `systemctl stop aether-server`,
  works through the alias (the plan says so itself at line 673-674). Line 2,
  `mv aether-server.prev aether-server`, also succeeds: it replaces the link
  with a stale old binary. Line 3 does the same to `aether`. The unit's
  `ExecStart` is `cloudfield-server`, so the broken build keeps running. The
  operator believes they rolled back, and `aether` on the host is now a stale
  old CLI. The claim at line 775 is false.
- **Evidence:** `internal/serverupdate/trial.go:104-116` (links `<path>.prev`),
  `:396-421` (`Commit` removes only the snapshot); `docs/install.md:936-941`.
- **Smallest fix:** `migrate-names` renames `aether-server.prev` and
  `aether.prev` to `cloudfield-server.prev` and `cloudfield.prev`, or removes
  them, and the plan's sentence is corrected. PR 4 adds "old manual rollback
  after the move".

### 6. `migrate-names` checks for an open update before it stops the server, so it races the server's own update

- **Severity:** must fix before building (a narrow window, but the result is
  a server that will not start).
- **Plan lines:** 502-511, 524.
- **Scenario:** The plan's order is: check `update.lock` and `swap.json`, then
  stop `aether-server`. The running server can begin an automatic idle
  update, or one a member applies, between the two. That update takes the
  lock (`apply.go:145`), swaps the binaries, writes `verifying` and drains,
  and the stop then leaves it staged. `migrate-names` goes on: it exchanges
  the data directory, `aether.db` and the binaries, then starts
  `cloudfield-server`, which is the new release, under trial. If that release
  fails its trial, `rollBack` works on the pre-move record:
  `restoreDatabase` removes `/var/lib/aether/aether.db-wal` (not the real
  `cloudfield.db-wal`) and renames the snapshot over the `aether.db` link,
  which leaves two regular database files. `restorePrevious` turns the
  `aether-server` link into a file. The unit restarts the failed release
  untrialed, or PR 1's two-files guard refuses to start it.
- **Evidence:** `internal/serverupdate/stage.go:15-29` (flock, dropped at
  exec); `apply.go:145-157`, `:352-395`; `trial.go:199-209`, `:141-149`.
- **Smallest fix:** Stop first, then take `update.lock` and hold it for the
  whole command, then check `swap.json`. Say so in step 3.

### 7. The test named for the switch gate never runs an update trial

- **Severity:** must fix before building.
- **Plan lines:** 1403, 1669 ("`TestIntegrationRestartWork` gets a variant
  whose second build is killed before it commits"), 553-563.
- **Scenario:** The gate's rule is "a start that is not a trial writes new
  names at once" (1663). `TestIntegrationRestartWork` starts and stops builds
  by hand with no swap record, so every start in it is "not a trial", and
  "killed before it commits" has no commit to wait for. The base upgrade test
  says it skips "the staged trial and commit"
  (`upgrade_release_integration_test.go:29-31`). The only planned check that
  real binaries write no new host name before `Commit` is a unit test in
  `trial_test.go`. A gate that opens at the wrong moment would ship
  undetected, and the gate is what the VM-unit, network and nft-table
  rollbacks rely on.
- **Evidence:** `internal/server/restart_work_integration_test.go:46-54`;
  `internal/server/upgrade_release_integration_test.go:26-31`.
- **Smallest fix:** The gate's integration test stages a real update
  (`serverupdate.Stage`, or a `verifying` `swap.json` with a snapshot) so the
  second build boots as a trial. It launches a session before the commit and
  asserts old names, then kills the build before the commit, lets the rollback
  run, and asserts that the previous binary finds no new name.

### 8. During a half-finished move there is a moment when the new name is a self-referencing link

- **Severity:** minor.
- **Plan lines:** 506-508, 526 ("between them both layouts work"), 633.
- **Scenario:** For the exchange to leave `/var/lib/aether -> cloudfield`, the
  link must be created at the new name first with the target `cloudfield`,
  which points at itself until the exchange. A power cut in that moment
  leaves `/var/lib/cloudfield` and `/etc/cloudfield` returning `ELOOP`. PR 1's
  readers ("`/etc/cloudfield/server.conf`, else the old path") then fail
  instead of falling back, unless they treat `ELOOP` as absent, and a rerun
  must recognize the loop.
- **Evidence:** experiment `/tmp/nuh/review-01/exchange.py`: "between link
  and exchange, new name: Too many levels of symbolic links". The exchange
  itself works, and open file descriptors and cwds follow the directory.
- **Smallest fix:** State that the readers and `migrate-names` treat a
  self-referencing link at the new name as absent and remove it. Add that
  state to PR 3's fault injection.

### 9. The first page cites the wrong lines for the server swap

- **Severity:** minor.
- **Plan lines:** 198 (`internal/serverupdate/apply.go:267,287`).
- **Evidence:** those lines are `restartCtx` and a comment. The resolving
  calls are `apply.go:364` (`Beside`) and `:384` (`UpdateBinaries`), as the
  detail at line 750 says.
- **Smallest fix:** Cite `apply.go:364,384`.

## Checked and sound

- **Schema step as the floor.** `preflight` refuses a lower schema even with
  `--allow-downgrade` (`preflight.go:117-119`). An older binary refuses a
  newer database (`store/migrate.go`, `newerSchemaError`). The schemas at
  `v0.8.7`, `v0.9.0` and `v0.10.0` are 113, 114 and 120, read from the tags.
  The store opens in `server.New` (`server.go:326`) before the VM runtime
  (`:362`) and before the needrestart write (`main.go:488`).
- **VM double boot.** The trial rolls back only while the record says
  `verifying`, and `Commit` writes `applied` first (`trial.go:396-421`). So
  the schema step is a real mitigation against the double boot for the
  server binary: by trial rollback, `--allow-downgrade`, a hand-placed binary
  or `install.sh --version <old>` (which then fails at the store), an old
  binary never reaches VM start.
- **Decision 3 no longer holds, for in-product updaters.** `Beside` and
  `updateBinaries` resolve links on `main`. `v0.8.7-beta.14`'s updater joined
  the companion by name (`git show`, lines 182-186). `selfupdate.Link` on a
  moved host leaves a regular `cloudfield` file alone (`ErrNameTaken`), so
  `linkSecondNames` in old releases is harmless. An old `install` writes the
  unit with `os.WriteFile`, which follows the link (`serversetup/install.go:35`).
- **Docker sessions across the move.** `ValidateMounts` resolves owned roots
  and every source before Docker sees them (`runtime/mounts.go:75-78,114`).
  Checkouts are `clone --local`, using hard links, with no in-container
  absolute alternates (`gitengine/checkout.go:174`). History alternates are
  written relative (`snapshot_retention.go:240-266`). Containers survive the
  stop (`scheduler/serverupdate.go:43-46`).
- **omp brokers.** Brokers run as a numeric UID with `TemporaryFileSystem`
  and `BindPaths` built from one prefix (`ompbroker/broker.go:264-280`). A
  running broker keeps its namespace through the exchange.
- **Backups.** The claim that a backup of the link stores the link is
  correct.
- **Slice weights.** The 2/5 to 1/3 arithmetic is correct.
- **Named tests.** Every test and test file the sections name exists. The
  only test that sets `INVOCATION_ID` is `cmd/aether-server/links_test.go`, as
  the plan says.
- **The edge.** I read the edge section against its scripts' described
  behaviour and found no traced failure. I did not trace `edge-update.sh`
  line by line.

## Could not check

- systemd behaviour (no systemd here): `StateDirectory=aether` on a link;
  whether a tmpfs and binds named through a link are re-sorted after the link
  is followed (decides how severe finding 1 is); drop-ins under an alias.
- `usermod -l` on a busy user; `umount` of a mounted data directory while
  containers hold bind mounts of it (I make no claim either way).
- Whether modernc.org/sqlite puts `-wal` beside the real file when the
  database is opened through a link.
- Whether Docker and sysbox-runc resolve a bind source through a link when a
  pre-move container restarts; I did not start Docker.
- Unix socket path lengths under the 4-byte-longer data directory: limits
  exist (`coord/socket.go:47`, `signing/agent.go:25`), and I measured no real
  path.
