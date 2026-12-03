# Server host: migration design

Group `server-host`. Inventory: `inventory/server-data.json` (22 records),
`inventory/server-data.gaps.json` (5 missed records, 3 wrong claims), and what
`installed-system.json`, `release-history.json` and `coverage.json` say about
the same names. Code read at `204dfacdd`; older code with `git show <tag>:`.
Nothing here was run against a server or Docker.

## The finding that shapes everything

The brief's release fact "the updater writes companion binaries at
`filepath.Join(dir, name)` and does not resolve symlinks for them" is true only
of releases before #981 (2026-11-16, before `v0.8.7-beta.15`). Every stable
release resolves both its own path and its companion's:
`selfupdate.Beside` is `filepath.EvalSymlinks(filepath.Join(filepath.Dir(self),
name))` at `v0.8.7`, `v0.9.0` and `v0.10.0` (`internal/selfupdate/links.go:29-32`
at each tag), and `cloudfield-server update` resolves the unit's `ExecStart`
before comparing it (`cmd/aether-server/update.go:97`; line 96 at `v0.8.7`).
Every stable also restarts by `systemctl restart aether-server`
(`internal/serverupdate/host.go:129`), which systemd answers through an alias
symlink exactly as it answers `cloudfield-server` today (`docs/install.md:46`).
And every stable's `LinkUnit` and `Link` leave alone a name that already holds a
regular file (`internal/selfupdate/links.go:100-110`, same at `v0.8.7`).

So the real files can carry the new names and the old names can become the
links, on a host whose every reachable binary is `v0.8.7` or later. What keeps
older binaries away is the database schema: `preflight` refuses a release whose
schema is below the database's (`internal/serverupdate/preflight.go:113-116`),
and a binary refuses to open a newer schema
(`internal/store/migrate.go:2928`).

What still forbids an in-update rename:

- The update trial's rollback can run in the OLD binary (`closeByHand`,
  `internal/serverupdate/trial.go:297-311`, and `rollBack` on a `swapping`
  record, `trial.go:257-260`). It restores the database with
  `os.Remove(db+"-wal")` and `os.Rename(snapshot, db)` on the path the swap
  record names (`trial.go:199-209`). A rename done during a trial, or a record
  naming a symlink, would have the old binary replace a link with a regular file
  and leave the other name holding stale data: two databases, silently.
- A host jumps to the newest release of its channel. A host on `v0.10.0` can go
  straight to any later release, and its trial rollback lands on `v0.10.0`.
  "Accept both in release 1, switch in release 2" does not make hosts pass
  through release 1.

Hence the design: nothing is renamed by an update. Fresh installs get the
Cloudfield layout from the first release that has it. Existing hosts move with
one operator command, run after the release that ships it has committed, which
refuses while an update record is open. The old names stay as links forever.

## The host move: one command, shared by the families below

Proposed command (does not exist): `sudo cloudfield-server migrate-names`.

Preconditions it checks, refusing with the exact reason:

1. Run as root, under a host whose unit is installed at
   `/etc/systemd/system/aether-server.service`.
2. No update in flight: `server-update/update.lock` is free and `swap.json` is
   absent or `applied`/`rolled_back` (`internal/serverupdate/trial.go:38-41`).
3. The database schema is at least the schema of the release that ships the
   tolerant readers (PR 1 below adds a schema step for this purpose), so no
   binary without those readers can open the database afterwards.
4. `/var/lib/aether` is not a mount point (`findmnt -n /var/lib/aether`). The
   docs tell people to mount a disk there (`docs/install.md:185-186`), and a
   mount point cannot be renamed (`EBUSY`). For that case it prints the manual
   steps (below) and moves nothing.

Steps, each atomic and each safe to repeat:

1. `systemctl stop aether-server`. Session containers and micro VM units keep
   running; this is the same stop an update does (the restart suite
   `TestIntegrationRestartWork` proves sessions survive it).
2. Open the database once, `PRAGMA wal_checkpoint(TRUNCATE)`, close it, and
   require that no `aether.db-wal` remains, so the WAL cannot be left behind
   under the old name.
3. For each pair below, make the new name a symlink whose target is the new name
   itself, then swap the two names with `renameat2(RENAME_EXCHANGE)`. The old
   name ends as a relative link to the new real file, with no instant where
   either name is missing. The repository already does this
   (`internal/harness/package_exchange_linux.go:12`):
   - `/var/lib/aether` <-> `/var/lib/cloudfield`
   - `<data>/aether.db` <-> `<data>/cloudfield.db`
   - `/etc/aether` <-> `/etc/cloudfield`, then inside it
     `aether-server.env` <-> `cloudfield-server.env` when the file exists
   - `/usr/local/bin/aether-server` <-> `cloudfield-server`,
     `/usr/local/bin/aether` <-> `cloudfield` (replacing today's reverse links)
   - `/etc/systemd/system/aether-server.service` <-> `cloudfield-server.service`
4. Write the new unit text into `cloudfield-server.service` and
   `cloudfield.slice` beside the kept `aether.slice`; copy
   `/etc/systemd/system/aether.slice.d/*.conf` to `cloudfield.slice.d/`, naming
   each file it copied.
5. Rewrite `data-dir` in `/etc/cloudfield/server.conf` to `/var/lib/cloudfield`
   when it reads `/var/lib/aether`, printing the line it changed. Any other value
   is the operator's and stays.
6. `usermod -l cloudfield-omp aether-omp && groupmod -n cloudfield-omp aether-omp`
   when the user exists (UID and GID are kept, so running brokers and file owners
   do not change).
7. Re-enable under the new name: add `multi-user.target.wants/cloudfield-server.service`
   before removing `multi-user.target.wants/aether-server.service`, so a boot at
   any point finds one of them.
8. `systemctl daemon-reload`, then `systemctl start cloudfield-server`. An operator
   command may reload; only the serving process must not
   (`cmd/aether-server/main.go:583-585`).

New unit text (replaces `internal/serversetup/unit.go:43-96`):
`Description=Cloudfield server`, `Documentation=` pointing at
`3xDevOps/cloudfield`, `ExecStart=/usr/local/bin/cloudfield-server serve --config
/etc/cloudfield/server.conf`, `EnvironmentFile=-/etc/cloudfield/cloudfield-server.env`,
`StateDirectory=cloudfield`, comment lines naming `cloudfield-server`,
`User=cloudfield` and `--operator=cloudfield`. Slice text:
`Description=Cloudfield session containers`.

Manual steps for a data directory that is a mount point (printed by the command;
this is a planned outage, every session stops at the reboot):

```sh
sudo systemctl stop aether-server
sudo sed -i 's#[[:space:]]/var/lib/aether[[:space:]]# /var/lib/cloudfield #' /etc/fstab
sudo mkdir /var/lib/cloudfield
sudo umount /var/lib/aether && sudo rmdir /var/lib/aether
sudo mount /var/lib/cloudfield
sudo ln -s cloudfield /var/lib/aether
sudo cloudfield-server migrate-names     # finds the moved directory and does the rest
```

`umount` fails while any session container or VM holds a file on the disk; the
operator stops sessions first or does the fstab edit and reboots.

Half-finished: every step is either done or not. Rerunning the command finishes
it; it recognises each pair already exchanged. `--undo` (proposed) exchanges
each pair back and restores the old unit text; it is safe because the readers in
PR 1 resolve symlinks on both sides, so rows written under either prefix work.
Two server start guards close the remaining 3 a.m. holes (PR 1):

- The data directory has no database but the other name beside it does: refuse
  to start, printing the command that finishes the move. Without it, a start
  between hand-run steps would create an empty database and a new host key, and
  every member would see a different server.
- Both `aether.db` and `cloudfield.db` are regular files: refuse to start, naming
  both with their sizes and modification times. This is what the old manual
  rollback in `docs/install.md:940` produces if run verbatim after the move
  (`mv .../aether.db.pre-update /var/lib/aether/aether.db` replaces the link with
  a file).

Pull requests for the host move, shared by the families below (counted once,
under the data directory family in the JSON):

1. Readers accept both layouts, no behaviour change on existing hosts: config
   path lookup (`/etc/cloudfield/server.conf`, else `/etc/aether/server.conf`) in
   `serve`, `config`, `install`; the store opens the real file
   (`EvalSymlinks` of whichever of `cloudfield.db`/`aether.db` exists) and the
   swap record stores the resolved path; `restoreDatabase` resolves its path
   first; checkout path checks compare resolved paths
   (`internal/gitengine/files.go:311`, `internal/gitengine/safe_git.go:459`);
   VM cgroup paths come from the unit's `ControlGroup` instead of
   `SessionSlice` (`internal/runtime/vm/freeze.go:40`, `stats.go:145`,
   `save.go:169`); new containers and VMs use `cloudfield.slice` when its unit
   file exists, else `aether.slice`; `LinkUnit` and `Link` make whichever second
   name is missing; `EnsureSystemUser` takes `cloudfield-omp`, else `aether-omp`;
   the snapshot is written as `cloudfield.db.pre-update` and both names are
   removed before a swap; the two start guards; one schema step.
2. Fresh installs get the Cloudfield layout: unit and slice text, `install`,
   `scripts/install.sh` (it must write through links: today `mv -f` onto
   `${BIN_DIR}/aether-server` at `scripts/install.sh:711` would replace a link
   with a file), `scripts/deploy.sh` (its `install` unlinks the destination,
   `scripts/deploy.sh:91-93`, and would replace the `aether-server` link on a
   moved host while `ExecStart` runs the stale `cloudfield-server`).
3. The `migrate-names` command, `--undo`, and its unit tests with fault injection
   between every step.
4. A test harness that runs the server under a real systemd in a container. None
   exists: no integration test sets `INVOCATION_ID` except
   `cmd/aether-server/links_test.go`, and `scripts/install-test.sh` checks
   printed lines only.
5. Docs: `docs/install.md` (old names table, data directory, backups, manual
   rollback at 933-940, uninstall at 1414), `docs/failure-handling.md`,
   `docs/quickstart.md:75,80`, `docs/harnesses.md`, `docs/security.md`,
   `docs/environments.md`, `docs/slack.md`, `docs/edge.md`, `docs/dictation.md`.

Release placement: PRs 1, 2 (and 4) in one release: step 1, can ship alone,
because fresh installs at that release can never run an older binary (their
database starts at the new schema) and existing hosts change nothing. PRs 3 and 5
after a stable release has carried PRs 1 and 2: step 3. The readers then run on
every host for a full stable cycle and fresh installs have exercised the layout
before any host with people on it moves its data.

What an update does to all of this: nothing. Updates replace the real files,
whichever names they have, and restart the unit by either name. A trial rollback
never meets a half-moved host, because the command refuses while a swap record
is open and a rollback after the move lands on a binary that has PR 1.

What a downgrade does: to a release with PR 1, everything works through the
links. To a release without PR 1 (`v0.10.0` and older): refused by `preflight`
because of PR 1's schema step, and refused by the store if the binary is put
back by hand. That is the only floor, and it is enough.

Tests to add, in the systemd harness (PR 4), each starting from `v0.10.0`'s real
binary and a data directory it created (same download as the
`AETHER_UPGRADE_FROM` recipe in `docs/testing.md:422-433`):

- Live Enhanced, Standard and Background sessions (the probes of
  `TestIntegrationRestartWork` and `TestIntegrationRestartAcceptance`,
  `AETHER_RESTART_FULL=1`) across: update `v0.10.0` -> build, `migrate-names`,
  a sleep and wake of a session created before the move (Docker restarts it from
  its recorded `/var/lib/aether/...` bind sources), a server `SIGKILL`.
- `migrate-names` killed after each step, then rerun, then `--undo`, then rerun.
- After the move: update to a second build that fails its trial, so the
  rollback restores `cloudfield.db.pre-update`; and the old binary put back by
  hand with `closeByHand` restoring the snapshot.
- After the move, an operator running an older `install` (its `os.WriteFile`
  writes the old unit text through the `aether-server.service` link into
  `cloudfield-server.service`, `internal/serversetup/install.go:35`): the unit
  must still start. This depends on how systemd treats `StateDirectory=aether`
  when `/var/lib/aether` is a symlink, which is **not known**: test on systemd
  249 (Ubuntu 22.04), 252 (Debian 12) and 255 (Ubuntu 24.04).
- `ps -o comm=` and `journalctl -o verbose` of the unit show `cloudfield-server`
  (inferred from the kernel naming a process after the path given to `execve`;
  not run).
- Whether SQLite (modernc.org/sqlite v1.58.0) puts `-wal` and `-shm` beside the
  real file when opened through the `aether.db` link is **not known**; the
  test opens it through the link with a crash before checkpoint and checks the
  other name sees every row.

## /var/lib/aether: the data directory

Members: `/var/lib/aether`, `StateDirectory=aether` and `StateDirectoryMode=0700`
in the unit (`internal/serversetup/unit.go:82-83`), the seeded
`data-dir = /var/lib/aether` (`unit.go:33`), the compiled default
(`internal/server/server.go:58`, `cmd/aether-server/main.go:311`), the startup
line `... serving SSH on ... (data dir ...)` (`cmd/aether-server/main.go:502`),
and every absolute path persisted under it.

Class a. An operator types it in setup (`docs/quickstart.md:75`), mounts a disk
there (`docs/install.md:185-186`), backs it up, sees it in `df`, `findmnt`, the
config file and the startup line.

Can it move at all? Yes, with a link left at the old name, because every
persisted absolute path still resolves through it:

- `runs.worktree` and `run_repos.worktree` (`internal/store/migrate.go:452,1941`)
  are absolute checkout paths, and Docker bind-mounts them
  (`WorktreeHostPath: run.Worktree`, `internal/scheduler/scheduler.go:1294`). A
  running container holds its mounts by inode, so the exchange does not touch
  it. A stopped (sleeping) container is started again from its recorded source
  path, which resolves through the link. `docker inspect` keeps showing the old
  source until the container is recreated.
- Every container also binds `runtime/bin/aether-server-<digest>`, `coord/`,
  `sign/`, `homes/`, `home-caches/`, `scratch/` from the data directory
  (`evidence/installed/docker-mounts.txt`).
- Diff-snapshot stores write an absolute `objects/info/alternates`
  (`borrowObjects` from `scratchObjects`, `internal/gitengine/snapshot.go:625-664`;
  evidence stores at `internal/gitengine/evidence.go:537-538`); only
  `switchAlternates` writes relative paths "so a moved data directory keeps it"
  (`internal/gitengine/snapshot_retention.go:240-243`). Absolute ones resolve
  through the link.
- A checkout cloned with no workspace origin keeps the bare repository's
  absolute path as `origin` (`internal/gitengine/checkout.go:174`, set-url only
  when `origin != ""` at 208). Resolves through the link.
- Micro VM records `vm/<key>/vm.json` hold disk and mount paths
  (`internal/runtime/vm/record.go:55-90`); running monitors hold their files
  open. Resolve through the link; a saved VM's snapshot is restored from paths
  the link serves.
- `member_merges.archive_path` (`migrate.go:1686`) and `swap.json`'s
  `Database`/`Snapshot` (`trial.go:61-66`).
- What breaks without PR 1: the two checks that a checkout lies under
  `CheckoutsDir` use `filepath.Rel` on unresolved paths
  (`internal/gitengine/files.go:311`, `safe_git.go:459`). With `data-dir` set to
  `/var/lib/cloudfield` and a row naming `/var/lib/aether/checkouts/<id>`, file
  reads of every session started before the move return `ErrInvalidPath`. These
  two were found by grep; others are **not known** and are what the
  harness test with rows under both prefixes finds.

Symlink at the old name with the real directory at the new one, versus the
reverse:

- Real `/var/lib/aether`, link `/var/lib/cloudfield`: no data moves, nothing can
  break, every backup keeps working. A person still meets `/var/lib/aether` in
  `ls -l /var/lib`, `findmnt`, `df`, the config and the startup line, so it does
  not meet the owner's rule. Rejected as the end state; it is the state of every
  existing host until it runs the command.
- Real `/var/lib/cloudfield`, link `/var/lib/aether` (chosen): programs follow the
  link. People's tools may not: `tar czf b.tgz /var/lib/aether` and
  `rsync -a /var/lib/aether dest` (no trailing slash) copy the link, not the data,
  and say nothing. `restic backup /var/lib/aether` stores a symlink. A disk
  monitor on the old path watches the link's filesystem, which is the same one.
  This is the real cost and the release note must say it.
- Bind mount at the old name instead of a link: backup tools see a directory,
  but a whole-`/var/lib` backup takes the data twice, and a mount unit must be
  ordered before the server. Rejected for the doubled backups.

Migration:

1. Both accepted: PR 1's readers; the link at the old name is read forever.
   Written: `/var/lib/cloudfield` by fresh installs from step 1 and by every moved
   host. The old name is never written again on a moved host; it is never removed.
2. Update with live sessions: nothing moves during an update. During
   `migrate-names` the server is stopped for the time of the steps; containers and
   VMs keep running; a session started before sees no change inside (its mounts
   are inodes, its in-container paths are unchanged).
3. Downgrade and trial rollback: see "The host move". The rolled-back binary reads
   `data-dir` from the config, which the operator-owned file keeps.
4. Half-finished: an exchange is atomic; rerun or `--undo`; start guard for an
   empty data directory beside a full one.
5. By hand: `sudo cloudfield-server migrate-names`; the fstab steps above for a
   mount point.
6. Hard-coded setups: fstab lines (the mount point case), backup jobs on the
   old path without a trailing slash (silently back up a link), `du`/`sqlite3`
   one-liners (work through the link), AppArmor or SELinux path rules (**not
   known**, follow the real path).
7. Tests: as listed under "The host move".
8. Cost: PRs 1-5 above (5). Risk **high**: data directory moves on hosts with
   people on them, and people's backup jobs must follow.
9. Moves with: `aether.db`, `/etc/aether` (the config carries `data-dir`), the
   unit (`StateDirectory=`), the CLI's `cloudfield init` default
   (`cmd/aether/init.go:30`, group `client-user`).
10. Release step: fresh installs step 1; existing hosts step 3.
11. Release note: "New servers keep their data in /var/lib/cloudfield. On an
    existing server, `sudo cloudfield-server migrate-names` moves /var/lib/aether
    there and leaves a link; point backup jobs at /var/lib/cloudfield/ first."

**Owner decision A** - how existing hosts move: (a) the operator runs
`migrate-names` when it suits them, and the server logs one line at start naming
the command until they do; (b) the server moves itself at the first start after a
committed update, with no operator; (c) existing hosts never move, only fresh
installs are clean. Pick (a): the move stops the server and changes what backup
jobs see, which an operator should choose the hour for; (b) would do it at 3 a.m.
on a host where a mount point or a backup job makes it fail; (c) leaves every
current operator meeting the old names.

## aether.db, its -wal and -shm, and aether.db.pre-update

Members: `<data>/aether.db` (`internal/server/server.go:739`), `-wal`, `-shm`
(classified by name in `internal/disk/disk.go:260`, the gap file's correction),
`server-update/aether.db.pre-update` (`internal/serverupdate/trial.go:76`).

Class a: `ls` of the data directory, the `sqlite3` commands in
`docs/failure-handling.md:653,661`, the backup table at `docs/install.md:1343`,
the update line `copying ... to /var/lib/aether/server-update/aether.db.pre-update`
(`docs/install.md:842`).

1. Both accepted: PR 1 opens whichever name is the real file; `cloudfield.db`
   written on fresh installs and after `migrate-names`; `aether.db` stays as a
   link forever. The snapshot name changes in step 1 alone: the restoring code
   reads the path from `swap.json` (`trial.go:185-189`), never from
   `snapshotPath`, so either binary restores a snapshot of either name. PR 1 must
   remove both snapshot names before a swap, or a 9 GB `aether.db.pre-update`
   left by an older update lingers (`apply.go:372-375` removes only its own name).
2. Update with live sessions: no change; the name moves only in `migrate-names`
   with the server stopped and the WAL checkpointed.
3. Rollback: the swap record written by a PR-1 binary names the resolved file,
   so an old binary's `restoreDatabase` renames onto the real file and removes the
   right `-wal`. A record written by an older binary (an update from `v0.10.0`)
   names `aether.db` while it is still a real file, because the command cannot
   run during a trial.
4. Half-finished: the exchange is one syscall; start guard for two regular files.
5. By hand: none beyond the command.
6. Hard-coded: `sqlite3 /var/lib/aether/aether.db` works through the link;
   Litestream-style replicas configured on `aether.db` follow the link for the main
   file but watch `aether.db-wal`, which no longer exists (**not known** how each
   tool behaves); the documented manual rollback (`docs/install.md:936-940`) must
   be rewritten, and run verbatim after the move it trips the start guard.
7. Tests: the snapshot and WAL cases under "The host move".
8. Cost: inside PRs 1, 3, 5 (0 extra). Risk **high** (data).
9. Moves with the data directory.
10. Step: the snapshot name 1; the database name with the data directory, 3.
11. Release note: "The database is cloudfield.db; aether.db remains as a link to
    it."

Rejected alternative: keep `aether.db` inside `/var/lib/cloudfield`. Zero risk,
and a person still reads `aether.db` in every `ls` and backup listing. The owner
can choose it (**owner decision B**: rename the database file with the data
directory, pick yes; or keep `aether.db`).

## /etc/aether: server.conf and aether-server.env

Members: `/etc/aether/server.conf` (`internal/serversetup/config.go:21`), its
header `# Options for the aether-server service.` (`config.go:145`),
`/etc/aether/aether-server.env` (`EnvironmentFile=-` at `unit.go:80`), the error
`edge-url is empty in /etc/aether/server.conf` (`cmd/aether-server/edge.go:125`).

Class a: setup writes and prints it (`docs/quickstart.md:80`); `config edit`
opens it; operators put API keys in the env file (`docs/install.md:608`).

The config path reaches the server through `--config` in `ExecStart`, so a
rolled-back binary reads whatever the unit names; the unit is never rolled back.

1. Both accepted: PR 1 makes `serve`, `config` and `install` look for
   `/etc/cloudfield/server.conf`, else `/etc/aether/server.conf`. After the move,
   `/etc/aether` is a link to `/etc/cloudfield` and `aether-server.env` a link to
   `cloudfield-server.env` inside it, so configuration management writing either
   path lands in the real file. Kept forever. The header line is rewritten only in
   files `install` writes; existing files are operator-owned and keep theirs.
2. Update with live sessions: none.
3. Rollback: the old binary gets `--config /etc/cloudfield/server.conf` from the
   unit and reads it; systemd reads the env file for any binary.
4. Half-finished: one exchange for the directory, one for the env file; rerun.
5. By hand: none.
6. Hard-coded: Ansible or Chef templates writing `/etc/aether/server.conf` work
   through the link; one that insists `/etc/aether` is a directory may fail
   (**not known** per tool). The env file is the operator's and holds secrets: the
   command only renames it, never reads it.
7. Tests: harness case with an env file present and absent.
8. Cost: inside PRs 1-3, 5 (0 extra). Risk **medium** (a move with a link).
9. Moves with the unit text (ExecStart, EnvironmentFile).
10. Step 3 (fresh installs 1).
11. Release note: "Options live in /etc/cloudfield/server.conf; /etc/aether is a
    link to it."

## aether-server.service, its cloudfield-server.service link, and the journal

Members: the unit file (`internal/serverunit/serverunit.go:14`,
`internal/serversetup/unit.go:16`), the alias (`serverunit.go:20`),
`journalctl -u aether-server`, drop-ins in `aether-server.service.d/`
(`docs/install.md:1271`), `Description=Aether agent development server` and the
`Documentation=` URL (`unit.go:44-45`), the journal identifier (no
`SyslogIdentifier=`; systemd takes the executable name) and the `aether-server:`
error prefix (`cmd/aether-server/main.go:236`).

Class a: `systemctl status cloudfield-server` still prints
`aether-server.service - Aether agent development server`; `journalctl -u` and
`systemctl enable` take only the real name (`docs/install.md:46`).

Can the unit be renamed while an old binary after a trial rollback runs
`systemctl restart aether-server`? Yes. With `aether-server.service` a symlink to
`cloudfield-server.service`, systemd resolves the old name as an alias, the same
mechanism that serves `cloudfield-server` today. `systemctl show aether-server`
(`host.go:101`) answers through it too. An old binary's `LinkUnit` finds
`cloudfield-server.service` is a regular file and leaves it (`ErrNameTaken`,
`links.go:100-110`; identical at `v0.8.7`).

1. Both accepted: either name restarts, stops and shows the unit. Written:
   `cloudfield-server.service` as the real file on fresh installs and moved hosts.
   `aether-server.service` stays a link forever. Printed commands switch to
   `cloudfield-server`, including `journalctl -u cloudfield-server`, on moved
   hosts; `serverunit.RestartName` already picks by what resolves
   (`serverunit.go:31-37`).
2. Update with live sessions: none. `migrate-names` stops and starts the server
   once; sessions survive it. What systemd reports for the running process between
   `daemon-reload` and the restart is **not known**; the command restarts
   anyway.
3. Rollback: old binaries restart by the alias. An old `install` run by hand
   writes old text through the link (see the harness case).
4. Half-finished: the file swap is one exchange; the enable links are added before
   removed; rerun.
5. By hand: none.
6. Hard-coded: drop-ins in `/etc/systemd/system/aether-server.service.d/`. Whether
   systemd applies drop-ins of an alias name is **not known** here; the harness
   test must check a drop-in under the old name still applies, and if it does not,
   `migrate-names` must move `aether-server.service.d/` to
   `cloudfield-server.service.d/` and leave a link. Journal shippers
   filtering `_SYSTEMD_UNIT=aether-server.service` or
   `SYSLOG_IDENTIFIER=aether-server` stop receiving lines without an error;
   `journalctl -u aether-server` shows only the time before the move. Monitoring by
   unit name (node_exporter's systemd collector) shows the old unit gone. A
   runbook's `systemctl enable aether-server` is refused as an alias, loudly.
7. Tests: harness cases for restart by both names, a drop-in under each name,
   `journalctl -u cloudfield-server` after the move.
8. Cost: inside PRs 1-5 (0 extra). Risk **medium**: log shippers and monitors must
   follow.
9. Moves with the real binaries (ExecStart), `/etc/aether`, the data directory
   (`StateDirectory=`).
10. Step 3 (fresh installs 1).
11. Release note: "The service is cloudfield-server.service; aether-server.service
    is a link to it. Logs from now on: journalctl -u cloudfield-server; change
    journal filters that name aether-server."

## aether.slice (and /aether under the cgroupfs driver)

Members: `/etc/systemd/system/aether.slice` (`unit.go:18,103-111`),
`SessionSlice` (`internal/runtime/docker_cgroup.go:15`), the cgroupfs parent
`/aether` (`docker_cgroup.go:40`), `--slice=` of VM units
(`internal/runtime/vm/unit.go:39`), cgroup paths built from it
(`freeze.go:40`, `stats.go:145`, `save.go:169`).

Class a: `systemctl status`, `systemd-cgls`, `systemctl edit aether.slice`
(`docs/install.md:652`), `/proc/<pid>/cgroup` (`docs/install.md:698`).

Can a slice be renamed while containers and VMs run in it? No. A slice's name is
its cgroup directory, and systemd.slice(5) says slice units cannot be given
extra names by symlink (recalled from the man page, not checked here); Docker records the cgroup parent when it
creates a container; a running unit cannot change slice. So the rename is a
second slice, used for what is created after the move.

1. Both: PR 1 puts new containers and VMs in `cloudfield.slice` when its unit file
   exists, and reads VM cgroups from the unit's `ControlGroup`. `aether.slice`
   keeps holding every container and VM made before, and every sleeping container
   that wakes (Docker reuses its recorded parent), until recreated or cold-booted.
   The server may delete `aether.slice` once no container, running or stopped, and
   no VM unit names it; until then the file stays.
2. Update with live sessions: none. After `migrate-names`, old sessions stay in
   `aether.slice`, new ones go to `cloudfield.slice`.
3. Rollback after the move: an old binary puts new containers back in
   `aether.slice` (still installed) and cannot freeze, save or measure VMs started
   in `cloudfield.slice`, because it builds those paths from `aether.slice`. What
   that does to an idle VM (left running, or an error) was **not traced**.
   Reachable only by a hand downgrade to a release with PR 1's schema, which has
   the `ControlGroup` reader, so in practice not reachable.
4. Half-finished: the slice file is written before anything uses it.
5. By hand: none; the command copies `aether.slice.d/*.conf` and names each file.
6. Hard-coded: a drop-in the operator writes later to `aether.slice.d/` affects
   only old sessions; cAdvisor or node_exporter dashboards by slice split in two.
   While both slices hold sessions, each at `CPUWeight=50`, sessions together weigh
   100 against `system.slice`'s 100 instead of 50, so under contention the server's
   share drops from 2/5 to 1/3 (weights from `unit.go:108-110` and
   `docs/install.md:652`).
7. Tests: harness case with a container and a VM made before the move, freeze and
   stats of both after it.
8. Cost: inside PRs 1-5 (0 extra). Risk **medium**.
9. Moves with the unit text and the VM unit names (group `sessions-containers`).
10. Step 3 (fresh installs 1).
11. Release note: "New sessions run in cloudfield.slice; sessions started before
    stay in aether.slice until they are recreated."

**Owner decision C** - (a) rename the slice with the host move (pick: the doubled
weight lasts only while old sessions live, and drop-ins are copied); (b) keep
`aether.slice` as decision 9 of the rename plan did, so operators keep meeting it in
`systemd-cgls` and `systemctl edit`.

## The real binaries aether-server and aether, and what ps shows

Members: `/usr/local/bin/aether-server`, `/usr/local/bin/aether`, the
`cloudfield-server` and `cloudfield` links (`internal/selfupdate/links.go:21-24`),
`<path>.prev` (`trial.go:77`), `ExecStart=/usr/local/bin/aether-server`
(`unit.go:75`), the process name in `ps` and `top`
(`evidence/installed/host-ps-private-server.txt`), the manual rollback lines
(`docs/install.md:936-938`), `installed /usr/local/bin/aether-server <tag>`
(`scripts/install.sh:715`).

Class a: `ls -l /usr/local/bin`, `ps`, `top`, the journal identifier.

The plan kept the real files under the old names because a pre-#981 updater writes
through links. Every stable since `v0.8.7` resolves (see the first section), and
the schema step of PR 1 keeps anything older off a moved host. What still writes
through a link by name: `scripts/install.sh:711` (`mv -f`), `scripts/deploy.sh`
(`install(1)` unlinks the destination), the documented manual rollback, and any
operator script that copies a binary onto `/usr/local/bin/aether-server`.

1. Both: either name runs the same file. Fresh installs and moved hosts have real
   `cloudfield-server` and `cloudfield`; `aether-server` and `aether` are links,
   kept forever (hook files in member homes call `aether-internal` inside sessions,
   which is a different file, group `sessions-containers`). PR 2 makes install.sh
   and deploy.sh resolve links; PR 1 makes `Link` create whichever name is missing
   (both stables' `Link` leave a regular file alone).
2. Update with live sessions: the updater resolves `self` and the companion and
   replaces the real files. `.prev` files take the real names
   (`cloudfield-server.prev`).
3. Rollback: `restorePrevious` renames `<real>.prev` back over the real file
   (`trial.go:141-149`); the restart by alias runs it through `ExecStart`.
4. Half-finished: each pair is one exchange; between the two pairs both layouts
   work.
5. By hand: none. The new manual rollback reads
   `sudo mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/cloudfield-server`;
   the old one, run verbatim after the move, fails at its first line because
   `aether-server.prev` no longer exists.
6. Hard-coded: a configuration-management task that copies a binary to
   `/usr/local/bin/aether-server` replaces the link with a file, and the unit
   (`ExecStart` names `cloudfield-server`) keeps running the previous build. The
   alias does not cover this. Process monitors matching `aether-server` stop
   matching.
7. Tests: harness cases for update, trial rollback, `--version` downgrade to a PR-1
   release, `scripts/install.sh --version` over a moved host,
   `scripts/deploy-test.sh` against a moved layout.
8. Cost: inside PRs 1-5 (0 extra). Risk **high**: other people's deploy tooling
   must follow.
9. Moves with the unit (`ExecStart`), the journal identifier.
10. Step 3 (fresh installs 1).
11. Release note: "The binaries are cloudfield-server and cloudfield; aether-server
    and aether are links. A deploy script that copies onto aether-server must copy
    onto cloudfield-server."

Rejected cheaper option: keep the real files and only point `ExecStart` at the
`cloudfield-server` link. `ps`, `top` and the journal would show
`cloudfield-server` (kernel names the process after the path given to `execve`;
inferred, not run) with no file moved, but `ls -l /usr/local/bin` still shows
`cloudfield-server -> aether-server`. **Owner decision D**: (a) move the real files
(pick, the rule asks for it and every stable updater already follows links);
(b) `ExecStart` through the link only, risk **low**.

## aether-omp: the system user of omp's auth brokers

Members: `OMPBrokerUser = "aether-omp"` (`internal/serversetup/omp.go:31`),
created by `useradd` at start with the VM runtime (`omp.go:38`,
`internal/server/server.go:367`).

Class a (the inventory says b and that no doc names it; wrong): docs name it
(`docs/install.md:150`, `docs/harnesses.md:824`, `docs/security.md:413`) and
`ps aux` shows it in the USER column of every broker on a VM host.

1. Both: PR 1 looks up `cloudfield-omp`, else `aether-omp`. Fresh installs create
   `cloudfield-omp`. `migrate-names` renames the passwd and group entries; UID and
   GID stay, so running brokers and file owners are unaffected and `ps` shows the
   new name at once. The old name is not kept (a second passwd entry with the same
   UID would be legal but confusing).
2. Update: none.
3. Rollback after the move to a binary without PR 1 is refused by schema. If it
   happened by hand, `EnsureSystemUser` would add a second user `aether-omp` with a
   new UID; brokers see member files through an ID-mapped bind with `ShownUID` set
   to that UID (`server.go:371-375`), so they would likely keep working (**not
   verified**).
4. Half-finished: `usermod` then `groupmod`; rerun does the missing one.
5. By hand: none.
6. Hard-coded: sudoers or audit rules naming `aether-omp` (none documented).
7. Tests: harness case on a VM host with a running broker.
8. Cost: inside PRs 1-3 (0 extra). Risk **low**.
9. Moves with the broker unit names (group `sessions-containers`).
10. Step 3 (fresh installs 1).
11. Release note: "omp's auth brokers run as the system user cloudfield-omp."

## User=aether and tailscale set --operator=aether

Members: the unit comment (`internal/serversetup/unit.go:66-68`,
`packaging/systemd/aether-server.service`) and `docs/slack.md:62-63`
(`sudo -u aether cloudfield-server slack setup`). Nothing in the code creates or
reads this user.

Class a: an operator who runs the server unprivileged types it. Advice: fix copy.
The new unit text and the doc say `User=cloudfield` and `--operator=cloudfield`.
An operator who already created a user `aether` keeps it; it is their account.
Risk **low**, cost 0 extra (in PR 2 and PR 5), step 1. Release note: none needed.

## /etc/sysctl.d/90-aether-inotify.conf

Only `docs/failure-handling.md:1548` names it; the operator creates it;
`sysctl --system` reads every `*.conf`. Class a. Advice: fix copy to
`90-cloudfield-inotify.conf`; an existing file keeps working under any name. Risk
**low**, 1 line, step 1, no release note.

## Server-side AETHER_* variables and the env-file convention

Members read by the server: `AETHER_BROWSER_IMAGE`, `AETHER_AGENT_DEFINITIONS`
(`cmd/aether-server/main.go:317,323`), `AETHER_NO_UPDATE_CHECK`
(`internal/serverupdate/check.go:102`, `cmd/aether-server/vm.go:158`), and the
test-only `AETHER_FAKE_AGENT`. All through `envname.Getenv`, which takes
`CLOUDFIELD_X` when not empty (`internal/envname/envname.go:23-34`), and all did
at `v0.8.7` (`git show v0.8.7:cmd/aether-server/main.go`, lines 292-299). The gap
file is right that `AETHER_PACKAGED` and `AETHER_KEEP_OLD` are client reads (group
`client-user`).

Class a: the help text prints the old names (`main.go:322,324`), and
`docs/install.md:48` tells operators the env file keeps old names.

Advice: alias and stop. Both names are read with no end date; help text and docs
switch to `CLOUDFIELD_` now. The convention in `docs/install.md:48` was there for
rollback; every stable reads both, so it can go. The one host it costs: a server on
`v0.8.7-beta.14` or older that updates, then rolls back, ignores `CLOUDFIELD_` lines
in its env file (`AETHER_NO_UPDATE_CHECK` set only under the new name would stop
applying). Risk **low**, 1 PR, step 1. Release note: "The server reads
CLOUDFIELD_BROWSER_IMAGE, CLOUDFIELD_AGENT_DEFINITIONS and CLOUDFIELD_NO_UPDATE_CHECK;
the AETHER_ names keep working." `AETHER_FAKE_AGENT` is class b (only test
harnesses set it, `web/e2e/harness/server.ts`).

## Sysbox drop-in sysbox-mgr.service.d/aether.conf

`scripts/install-sysbox.sh:31` writes it, `:117` compares content, `:324` removes
it. Class a: `systemctl status sysbox-mgr` lists `Drop-In: ... aether.conf`.
Advice: rename to `cloudfield.conf`; the script removes `aether.conf` when its
content is ours, within the `daemon-reload` it already does (`:122`). An older
script run later writes `aether.conf` again beside it with the same flags, which is
harmless. Risk **low**, 1 PR, step 1. No release note.

## Class b names

- `<data>/runtime/bin/aether-server-<digest>` (`internal/scheduler/coordination.go:31,402`).
  Stays: content-addressed, new each release, swept by prefix with a legacy prefix
  already handled (`coordination.go:32,569`). To see it: `ls <data>/runtime/bin` or
  `docker inspect` a session's `Mounts`. A rename would cost one constant and a third
  sweep prefix.
- `aether-sysbox-install` transient unit (`internal/sysbox/sysbox.go:79`). Stays: it
  exists only while `cloudfield-server sysbox install` runs. To see it:
  `systemctl list-units` during that minute.
- Absolute paths in the database (`runs.worktree`, `run_repos.worktree`,
  `member_merges.archive_path`). Stay as written: they resolve through the old-name
  link and decide that the link is permanent. To see them:
  `sudo sqlite3 -readonly <data>/cloudfield.db 'select worktree from runs limit 5'`.
  `members.image` (`aether/member-<id>`) is the local image prefix: group
  `sessions-containers`.
- Other data-directory children (`ssh/`, `repos/`, `checkouts/`, ...): no `aether`
  in their names; they move with the parent.
- `scripts/deploy.sh` names: a developer tool. Its names can stay, but its behaviour
  must follow the binary move (PR 2), or a deploy to a moved host replaces the
  `aether-server` link and leaves the unit on the old build.
- `AETHER_FAKE_AGENT`: test harnesses only.

## Leftover text

Printed commands and prose that say `aether-server` where the `cloudfield-server`
link already works on every host: 55 string-literal lines in `cmd/aether-server`
(for example `cmd/aether-server/edge.go:32,125`, `cmd/aether-server/update.go:324`,
`cmd/aether-server/sysbox.go:22`, `cmd/aether-server/main.go:236,502,636,661`), 30
in `internal/serversetup`, `internal/serverupdate`, `internal/sysbox` and
`internal/serverunit`, 24 in `scripts/install.sh` (including its `aether install:`
prefix and the activation line at `:1000`). Counted with `git grep` for string
literals containing `aether-server`; some are the unit name in `systemctl` calls,
which stay. Fixed by the ordinary copy sweep. Printed `systemctl` lines may say
`cloudfield-server` on every host now (the alias exists since `v0.8.7`), except
`enable` and `journalctl -u`, which must name the real unit until a host has moved.

Docs lines that name the host names and change with the moves (not leftovers,
counted for the PR 5 estimate, `docs/plans` excluded): `/var/lib/aether` 39,
`/etc/aether/` 25, `aether.db` 22, `systemctl`/`journalctl` on `aether-server` 76,
`aether.slice` 16, `aether-server.env` 6, `aether-omp` 3.

## Records that belong to other groups

- `aether-vm-<key>.service`, `aether-omp-broker-<id>.service`, taps, `aether-vmproxy`,
  `aether_vm`, the needrestart regex: group `sessions-containers`.
- `/usr/local/libexec/aether/omp`, `/run/aether-omp`, `<data>/omp-broker`:
  `sessions-containers` (only the user `aether-omp` is designed here).
- `/usr/local/lib/aether/vmlinux` and `aether-vmlinux-x86_64`: `sessions-containers`.
- `AETHER_*` installer variables and test seams: `releases-updater`.
- `AETHER_*` set inside sessions, member-home names, `/tmp/aether-codex`,
  `http://aether-browser`, `/var/log/aether-dockerd.log`: `sessions-containers`.
- SSH banner, subsystems, permission extensions: `edge`.
- `aether.mirror.*`, `refs/aether/*`, `transfer.hideRefs`, `aether-evidence-prune`:
  `git`.
- `AETHER_PACKAGED`, `AETHER_KEEP_OLD`, CLI prose: `client-user`.

## Not known, and how to find out

- How systemd 249, 252 and 255 treat `StateDirectory=aether` when `/var/lib/aether`
  is a symlink: the systemd harness (PR 4).
- Whether drop-ins under an alias name apply: same harness.
- Whether modernc.org/sqlite v1.58.0 resolves a symlinked database name for its
  `-wal`/`-shm`: a crash test in PR 1.
- Path comparisons beyond the two `filepath.Rel` checks: the harness with rows under
  both prefixes, and a grep of every read of `Worktree` and `archive_path`.
- What an old binary does with a VM in `cloudfield.slice` it cannot freeze: read
  `internal/runtime/vm/save.go` and `freeze.go` error paths.
- Whether `mount --move` would let a mounted data directory move without stopping
  sessions: not tried; the design does not rely on it.
