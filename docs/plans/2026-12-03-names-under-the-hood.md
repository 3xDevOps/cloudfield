# Names under the hood: finishing the rename to Cloudfield

**Goal.** Rename every old `aether` name a person still meets while running
or using Cloudfield, keep each old name working, and leave alone the names
only programs read.

**Status.** Approved by the owner on 2026-12-03: B-core first, plus the
Android id now; the MCP names stay (decision 8, settled the same day);
existing servers move by `migrate-names` only if the harness trial passes
(see [Decided](#decided-2026-12-03)); the trial ran on 2026-12-03, no
case forced fresh installs only, and its results contradict
[The server host](#the-server-host) in places, so that section is not final
and the condition is not yet called met; the CLI binary swap (rows CLI-2 and
CLI-3) waits for trial 03 (see [The CLI swap waits for a
trial](#the-cli-swap-waits-for-a-trial)). The build has started; its pull
requests and their states are in
`research/2026-12-03-names-under-the-hood/backlog.json`. Three
adversarial reviews of the whole plan, two more rounds on the fixes, and the
answers to them are in `research/2026-12-03-names-under-the-hood/reviews/`.
The fixes made after the last round are not reviewed.

**What this overturns.** On the owner's statement of 2026-12-03 ("Aether is no
longer used anywhere"), this plan replaces decisions 1 (depth: it takes
most of the "Everything" option that decision 1 did not take, release files,
images, data paths and the Android id, but not the wire names or the desktop
id), 2 (edge command), 3 (real files; in-container paths, whose new names
become the real ones: `aether-internal`, `/opt/aether`, `/aether-cache` and
`/home/aether` stay as mounts or links, `/run/aether` stays until new
containers stop getting it in R3, and the other `/run/aether-*` and
`/tmp/aether-*` session paths are not in new containers from the release
that ships their row, which is not in the first build; sessions set
`CLOUDFIELD_*` beside `AETHER_*`, which stay set and read for good), 5 (the
Android id; the desktop id stays), 6 (release files and images), 9 (VM
names) and the "What stays `aether`" list of
`docs/plans/2026-11-15-cloudfield-rename.md`, except the names this plan marks
*leave*. Its decision 8 (MCP names stay `aether`) stands. Where the two plans
disagree, this one holds.

## The rule

- **a**: a person meets it (types it, or sees it in a terminal, file manager,
  process list, settings page, URL, error, tool list or release page). It is
  renamed with a migration, or left with a concrete reason the owner can
  overrule.
- **b**: only programs read it; **c**: changing it makes a different thing
  (an app id, a signing context). Both stay, each with the one thing a person
  would have to do to ever see it.

## Decided (2026-12-03)

The owner's choice for each of the 18 decisions in
[Decisions that are the owner's](#decisions-that-are-the-owners):

1. Size: B-core first (the rows marked core, 38 pull requests). The other
   rows follow later at the owner's word; nothing in core may make them
   harder.
2. Existing servers: (a) `sudo cloudfield-server migrate-names` after R2, if
   the harness trial passes; else (c), fresh installs only. The trial ran on
   2026-12-03 against `v0.10.0`: no case forced (c). The condition is not
   yet called met: the results contradict the steps in [The server
   host](#the-server-host), whose corrections are written with PR 4's
   harness.
3. Database file name: (a), the plan's pick.
4. Session slice: (a), the plan's pick.
5. Real binary files: (a), the plan's pick.
6. When old-name release files stop: (b), the plan's pick.
7. `aether-release.json`: (a), the plan's pick.
8. MCP names: (e), the server `aether` and the `aether_*` tools stay. A
   rule that stays protected only once a person adds its twin by hand is
   not protected, so the rename cannot keep saved deny and ask rules
   protected; MCP pull requests 1 to 5 are not built (see decision 8).
9. Android id: (a), now, before the first Play upload, although outside
   core.
10. Git remote in existing clones: (a), the plan's pick.
11. Commit identity: the plan's pick.
12. Laptop moves: the plan's pick.
13. Desktop app: the plan's pick.
14. Claim and join links: the plan's pick.
15. Edge host moves: the plan's pick.
16. Session names an operator can choose to keep: the plan's pick.
17. Contributor names: the plan's pick.
18. Things only the owner can check or run: as the plan lists them.

### The CLI swap waits for a trial

Decided on 2026-12-03, after the third merge-gate review of this plan's
pull request. The swap that makes
`cloudfield` the real CLI file and `aether` a link (rows CLI-2 and CLI-3,
done by a first start, the installer and the updater) was found wrong in two
paper rounds at the same place, so the design changes, not the wording. A
person whose `aether` and `cloudfield` both stop working cannot update their
way out. CLI-2 and CLI-3 wait for trial 03, a small script plus a test
harness like the other two trials
([03-cli-swap.md](../../research/2026-12-03-names-under-the-hood/trials/03-cli-swap.md)),
and ship only when it is green. The rest of B-core goes ahead, CLI-1
included.

Before the rows are built, the trial settles:

1. One actor does the swap, under a lock, and re-reads the layout after
   taking the lock. The lean: only the installer and the updater ever swap;
   a first start of the binary never rewrites its own files.
2. Every step is a rename that leaves both names working or changes
   neither, and the layout is classified from what is on disk, so a run
   over a finished or half-finished layout resumes or does nothing.
3. The cases that review found are tests: two overlapping starts, the installer
   over its own finished layout, a retry after a kill at each step with no
   temp file left; on Linux, macOS and Windows as far as the trial can run
   them.

That review's three findings on the swap are the trial's requirements:

- (a) Two overlapping first starts: A finishes the swap; B had classified
  the old layout, hard-links the new `aether` symlink (Go `os.Link` does
  not follow symlinks) and renames it over `cloudfield`, leaving
  `cloudfield -> cloudfield`. Both names fail with ELOOP.
- (b) Step 2's condition leaves out the finished layout (`cloudfield` a
  regular file, `aether -> cloudfield`), so the installer has no rule over
  its own layout.
- (c) A retry from the same-inode state leaves `.cloudfield.swap-*` behind
  (a rename between two names of one file does nothing); it should resume
  at the symlink step.

Trial 03 ran on 2026-12-06 over hand-made layouts: every released and merged
binary runs and updates a swapped layout, but every installer, `install.sh`
on `main` included, wrote `aether` as a new file over it and left
`cloudfield` on the old release. The order is therefore: CLI-3 first and
alone, so that every installer leaves all names on one version over the old
and the swapped layout, with a test per installer for both, and it must be
in a verified nightly before anything swaps; then CLI-2, which adds the
name check that proves `cloudfield` once it is the real file. The swap
itself stays behind a switch that is off by default. The switch cannot be
released until:

- (a) #2319, the installer's handling of half-swapped layouts, has merged
  and is in a verified nightly;
- (b) CLI-2 carries the name check, with a test where another program's
  `cfd` is first on `PATH`;
- (c) a second trial has run the real swapper on Linux, macOS and Windows,
  and its results have been accepted.

The second trial's list: the client's own updater and the macOS
administrator path still leave four half-swapped cases split (two regular
files with different releases, two regular files with the same release,
hard links to one file, and `cloudfield` linked to an older copy), and a
failed rename onto `cloudfield` can leave the names split.

On Windows the swap creates no `cloudfield.exe`: `scripts/install.ps1`
writes `cloudfield.cmd` and `cfd.cmd` shims, and
`internal/selfupdate/links.go` does the same, both running `aether.exe`.

The counts below do not change: CLI-2 and CLI-3 stay in the first build and
wait.

### What is built first, and in what order

The first build is B-core (the rows marked *yes* in the table) and the
Android id row (marked *now*). Every other row waits for the owner's word.

1. The systemd harness trial (server-host PR 4, its cases against
   `v0.10.0` first), before the pull requests that depend on it. Of the MCP
   deny-rule trial only the cases that need no sign-in (A0.1, A0.2) run,
   as evidence for decision 8; they gate nothing. Trial 03, the CLI swap,
   gates CLI-2 and CLI-3 only. Designs and results:
   [trials/](../../research/2026-12-03-names-under-the-hood/trials/README.md).
   The systemd cases against `v0.10.0`, and A0.1 and A0.2, ran on
   2026-12-03.
2. R1's core rows: everything that is an alias, accept-both,
   new-install-only or text. Each row is its own small pull request through
   the full merge gate, behind the switch gate where this plan says so.
   CLI-2 and CLI-3 wait for trial 03.
3. R2 rows wait until R1 is stable, R3 rows until R2 is stable. Releases
   are the owner's.
4. One tracking issue, "Names under the hood: B-core", holds the table of
   rows, pull requests and their states.

Rules for every pull request of the build:

- Each rename removes its exception from the audit's list of kept names
  (`scripts/public-audit.sh`) in the same pull request.
- Every rename keeps the old name working exactly as this plan says, proven
  by an upgrade test from the current release's real data directory and a
  downgrade to the release before. Nothing merged may strand an installed
  client, server or edge.
- Unit files for VM sessions are not touched until the pull request that
  changes the VM unit's sandbox settings (multi-machine work) has merged.

The first build is **42 pull requests**: core 38 (R1 31, R2 5, R3 2, the 2
copy-sweep pull requests included) and the Android id's 4 (R1). By release:
R1 35, R2 5, R3 2. The Android id also needs releases PR 2, so the
tracker schedules 43 (R1 36); see below. Decision 8 took the MCP row's 5
pull requests (R1 2, R2 3) out of core, which held 42 (R1 32, R2 8) before;
the desktop package's maintainer address (A22, handed over by the name
sweep on 2026-12-03) then added 1 (R1, `main`).

Core rows that pull a non-core row with them: none. Each core row whose
*Moves with* names a non-core row is built without it:

- `aether.slice` (moves with VM units): R1 PR 1 points new VMs' `--slice=`
  at `cloudfield.slice` (`internal/runtime/vm/unit.go:39`); the VM unit
  keeps its name `aether-vm-<key>`. That changes the VM units the server
  writes, so under the third rule the VM half waits for the multi-machine
  pull request; the container half does not.
- `aether-omp` user (moves with broker units): brokers run as a numeric uid
  (`internal/ompbroker/broker.go:268`), so the user is renamed while the units keep
  `aether-omp-broker-<id>`.
- The edge command (moves with release files and the systemd layout): E1
  puts both names in the image; the release file `aether-edge-linux-<arch>`
  and systemd hosts keep their names until those rows are built.
- The git remote (moves with the daemon's `--remote` default): the git
  row's own R1 PR 1 makes the daemon's defaults empty and resolved at
  start, so the sync daemon's rename is not needed.
- `AETHER_*` in sessions (moves with `/aether-cache`): `CLOUDFIELD_CACHE_DIR`
  is set to the path as it is.
- The laptop's real file (moves with the Windows rows): Windows keeps
  `aether.exe` either way (decision 5).

The Android id row, outside core, pulls one pull request of a non-core row:
releases PR 2 (`feat(android)`: each app updates only from its own file).
Without it the new app's update check fetches `aether-android.apk`, the old
id's build. The other release files are not needed: the Android row's own
PR 3 publishes `cloudfield-android.apk`. Counted as the owner counted, the
first build is 42; counting releases PR 2 on its own, it is 43 (R1 36).

### The short command `cfd` (decided 2026-12-04)

The command people type becomes `cfd`. Rows CFD-1, CFD-1T, CFD-2 and CFD-3
build it; the steps are in [New command `cfd`](#new-command-cfd-beside-cloudfield-and-aether).

1. `cfd` is the command the docs, CLI output, error messages and dashboard
   copy show. `cloudfield` and `aether` keep working beside it, as `aether`
   works beside `cloudfield` today. On 2026-12-07 the owner added
   `cfd-server`, overruling "The server command stays `cloudfield-server`":
   it is linked to `aether-server` like `cfd` on Linux, and the server's
   help, usage, `version`, error prefix and output about its own host name
   it by the proof rule below, else `cloudfield-server`, never
   `aether-server`. Names only programs read stay: release file names,
   paths, `AETHER_*` variables, `cloudfield-internal`.
2. **Proof rule.** The program shows `cfd` only where it can prove that `cfd`
   runs this binary on that machine: the `cfd` beside the binary is ours and
   is the one PATH finds. Otherwise it shows `cloudfield`, then `aether`.
   This is the order `selfupdate.CommandName`
   (`internal/selfupdate/name.go:18-37`) and `cli.SelfCommand`
   (`internal/cli/link.go:29-38`) use today, with `cfd` in front. Help,
   usage and every "run this" line the caller runs on this machine take the
   name from one cached function; a command handed to another person, such
   as an admin, keeps `cloudfield`. Every such line names the new command
   only, the name the other handed-over lines of that program print today;
   no hint names both. A hint is one command to copy, and only a client
   older than v0.8.7-beta.15 lacks the new name and it updates itself.
   Help says in one line that `aether`,
   and `cloudfield` where its check passes, still work.
3. `cfd` is a link to `aether`, the real file today, so the held swap (CLI-2,
   CLI-3) never repoints it. Trial 03 gains one `cfd` case.
4. Windows gets `cfd.cmd`, never a copy or hard link of `aether.exe`: the
   updater renames `aether.exe` aside and puts the new file at its name
   (`swapOnce`, `internal/selfupdate/selfupdate.go:181-200`), so a copy or
   hard link keeps the old binary. `cfd.cmd` has the limit of
   `cloudfield.cmd`: `cmd.exe` splits an `aether://` link at `&`
   (`docs/install.md:45`).
5. Server-side text that names the client command keeps `cloudfield`: the
   server cannot see the client's machine, and `cloudfield` always works.
6. The branch SH-1 adds to `Link` (a regular file at the second name is
   taken for the real binary, #2006) applies to the `cloudfield` and
   `cloudfield-server` pairs only, never to `cfd`.
7. Docs and dashboard copy (CFD-3) may say `cfd` once CFD-1 is in a nightly
   and a fresh install made with the documented install command ends with a
   working `cfd`. Docs cannot see a reader's machine, so they name the first
   release with CFD-1 and say: where `cfd` is not found or is another
   program, type `cloudfield` (or the name the installer printed). A client
   that follows a server on an older stable updates to a binary without
   `cfd`.
8. On macOS the installer makes `cfd` only with a binary that knows it,
   because an older binary started as `cfd` there saves that path for
   programs; a fresh macOS install on stable gets `cfd` at its first update.

**Where these rows land:** after the R1 client rows; not tied to a stable
release. Every program that reads `cfd` is the binary that made it, on the
same machine, so no release in between protects a reader (see [What "a
release in between" really buys](#what-a-release-in-between-really-buys)).
A person reading the docs is the exception decision 7 covers. These rows
are outside the counts above: 4 rows, 8 pull requests (CFD-2 is four,
CFD-3 two).

## How to read this

- One table row per class a name or family. Rows marked **c** are class c
  names the plan proposes to change anyway; the row marked **b** is a class
  b name put in core (A22). The full data, 197 rows with
  members, rulings and release notes, is in
  [names.md](../../research/2026-12-03-names-under-the-hood/names.md) and
  `names.json`, rebuilt by `python3 -I merge.py`. Each group's steps are in
  `research/2026-12-03-names-under-the-hood/design/<group>.md`.
- **Advice**: *rename* = the new name is written and the old one keeps
  working (link, alias or fallback reader); *alias and stop* = the new name is
  added and the old one stays visible; *leave* = stays, reason in the row;
  *fix copy* = text only.
- **Risk**: *low* = an alias; *medium* = a move with a fallback; *high* = data
  moves, or other people's installed software must follow.
- **Release**: see [The order](#the-order). `R1->R2` = readers ship in R1,
  the switch in R2. `(main)` = touches only source, docs, packaging or the
  install scripts served from `main`; it waits for no release.
- **Core** marks the smaller cut, B-core (see [Size](#size-full-b-or-b-core)):
  *yes* = in B-core; *now* = outside B-core but in the first build
  (decision 9). Rows with *yes* or *now* are the first build; the others
  wait for the owner's word. *decided* = the owner decided the row after the
  counts (the `cfd` row, 2026-12-04); it is built and is outside the counts.

## The table

| Name (old -> new) | Where a person meets it | Advice | Risk | PRs | Release | Moves with | Core |
| --- | --- | --- | --- | --- | --- | --- | --- |
| **Server host** | | | | | | | |
| `/var/lib/aether` -> `/var/lib/cloudfield` | setup question, `server.conf`, `df`, every backup line | rename; old path a link forever; existing hosts move with `sudo cloudfield-server migrate-names`, which also rewrites the stored `/var/lib/aether/` paths, VM `launch.json` files included; the server refuses to start on an unmounted data directory or on an old backup restored over the link, and its refusal names the restore steps (set the data directory aside, extract, copy back the host key, edge enrolment and push key if the backup lacks them, `migrate-names`); exact steps wait for the harness (PR 4), as trial 01's results (see below the order) contradict the current ones. The move (PR 3) is built only if the trial passes (decision 2) | high | 5 | R1->R2 | the next six rows | yes |
| `aether.db` (+`-wal`, `-shm`, `.pre-update`) -> `cloudfield.db` | `ls`, `sqlite3` lines in docs, the update log | rename; `aether.db` a link | high | in row above | R1->R2 | data directory | yes |
| `/etc/aether/server.conf`, `aether-server.env` -> `/etc/cloudfield/`, `cloudfield-server.env` | setup output, `config edit`, API keys | rename; links | medium | in row above | R1->R2 | unit, data directory | yes |
| `aether-server.service`, `journalctl -u aether-server` -> `cloudfield-server.service` | `systemctl status` header, `journalctl -u`, `systemctl enable` | rename; old name an alias | medium | in row above | R1->R2 | binaries, `/etc`, data directory | yes |
| `aether.slice` -> `cloudfield.slice` | `systemctl status`, `systemd-cgls`, `systemctl edit aether.slice` | rename; old slice keeps old sessions until they end | medium | in row above | R1->R2 | unit, VM units | yes |
| real files `/usr/local/bin/aether-server`, `aether` on a server | `ls -l`, `ps`, `top`, the journal identifier | rename; old names links. Once `ExecStart` names `cloudfield-server`, the kernel cuts the process name to 15 bytes, so `top`, `ps -e` and `pgrep` show `cloudfield-serv`; monitors move to `pgrep -f cloudfield-server` | high | in row above | R1->R2 | `ExecStart`, `install.sh`, `deploy.sh` | yes |
| system user `aether-omp` -> `cloudfield-omp` | `ps` USER column on a VM host | rename when no broker runs | low | in row above | R1->R2 | omp broker unit | yes |
| `User=aether`, `--operator=aether`, `90-aether-inotify.conf` (docs and unit comments) | `systemctl cat`, `docs/slack.md`, `docs/failure-handling.md` | fix copy (new unit text only) | low | 0 | R1 | unit text | yes |
| server `AETHER_*` variables (`AETHER_BROWSER_IMAGE`, `AETHER_AGENT_DEFINITIONS`, `AETHER_NO_UPDATE_CHECK`) | `serve --help`, the env file | alias and stop: help names `CLOUDFIELD_*`, both read forever | low | 1 | R1 | - | yes |
| `sysbox-mgr.service.d/aether.conf` -> `cloudfield.conf` | `systemctl status sysbox-mgr` | rename | low | 1 | R1 | - | |
| **Laptop (CLI)** | | | | | | | |
| real file `aether` on Linux and macOS, and the path written into ssh config, `core.sshCommand`, daemon unit | `ls -l`, `which -a`, `ps`, the macOS admin dialog | rename; `aether` a link | medium | 3 | R1 | server binaries | yes; PR 3 (CLI-3) first, PR 2 (CLI-2) after it with its swap behind a default-off switch |
| Windows `aether.exe`, `aether.exe.old`, `OriginalFilename` | Task Manager, the install folder, Properties | alias and stop: `cloudfield.exe` added, `aether.exe` stays the real file | medium | 1 | R1 | Windows folder | |
| `%LOCALAPPDATA%\Programs\Aether` and its PATH entry | Explorer, the Environment Variables dialog | rename; rerunning `install.ps1` moves it and leaves a junction | medium | 2 | R1->R2 | daemon task, desktop app | |
| CLI config directory `~/.config/aether` (macOS, Windows equivalents) | `cloudfield status`, install and uninstall docs | rename; `aether` a link | medium | 1 | R1 | - | |
| client variables `AETHER_CONFIG_DIR`, `AETHER_BIN`, `AETHER_NO_UPDATE_CHECK` | `--help`, "release checks are off: AETHER_NO_UPDATE_CHECK is set" | alias and stop | low | 1 | R1 | installer variables | yes |
| `~/.ssh/aether_config`, its `Include` line, `aether_known_hosts`, `HostKeyAlias aether` | `cloudfield ssh-config` output, the person's `~/.ssh/config` | rename; old file includes the new one | medium | 2 | R1->R2 | host suffix | yes |
| session host `<id>.aether` -> `<id>.cloudfield` | `ssh`, editor host pickers, Open in editor | rename; `.aether` keeps working; from R1 every CLI start adds `*.cloudfield` to the block file `ssh-config` wrote, so a CLI updated by an installer also resolves the new name | medium | 2 | R1->R3 | ssh files, desktop allow-list | yes |
| sync daemon `aether-daemon`, `com.aether.daemon`, Scheduled Task | daemon install output, docs | rename; systemd keeps `aether-daemon` as an alias | medium | 2 | R1->R2 | Windows folder, git remote default | |
| `*.aether-conflict` -> `*.cloudfield-conflict` | files in the person's project | rename | low | 1 | R1 | - | |
| caches `~/.cache/aether` | `du`, uninstall docs | rename | low | 1 | R1 | - | |
| `.aether-profile-ignore` -> `.cloudfield-profile-ignore` | made by hand; `cloudfield config ls` | alias and stop: both read from R1; docs name both with the version rule for good, because a CLI follows its server's version and one before R1 uploads what a new-name file lists | medium | 1 | R1 | server home import | |
| `aether-login-exit` marker | the login tab's scrollback | rename | low | 0 | R1 | CLI text | |
| new command `cfd` beside `cloudfield` and `aether` (CFD-1 to CFD-3) | every command typed, help, errors, docs, dashboard copy | add: `cfd` a link to `aether` (Windows `cfd.cmd`), shown only where it runs this binary on that machine | low | 8 | (main) | after the R1 client rows; real file `aether`, CLI copy | decided |
| **Inside a session** | | | | | | | |
| `aether-internal` in agent text, hook output and `ps` | role card, transcripts, `ps` | rename; old path stays mounted | low | 2 | R1 | switch gate | yes |
| `/opt/aether/aether-server mcp` -> `/opt/cloudfield/cloudfield-server` | `ps`, an agent's MCP list, `docs/mcp-bridge.md` | rename; old mount kept | low | 1 | R1 | `/run/aether` | yes |
| `/run/aether` and its files -> `/run/cloudfield` | `ls /run`, `mount`, the co-author instruction | rename: Docker containers in R1; session VMs in their own PR, where the guest helper binds it and the server keeps naming `/run/aether`; old mount dropped from new containers in R3 | low | 3 | R1->R3 | `/opt/aether` | yes |
| other session paths and labels (`/run/aether-signing`, `/var/log/aether-dockerd.log`, `/tmp/aether-codex/...`, `aether-gate` ...) | `echo $SSH_AUTH_SOCK`, `ps` | rename | low | 2 | R1 | `/run/aether` | |
| `AETHER_*` variables set in sessions (`AETHER_RUN_ID` ...) | `env`, setup scripts per `docs/environments.md` | alias and stop: `CLOUDFIELD_*` set too, `AETHER_*` forever | low | 1 | R1 | `/aether-cache` | yes |
| `/aether-cache` and the tool cache variables | `df -h`, `go env GOCACHE` | rename; `/aether-cache` a link | low | 1 | R1 | - | |
| containers `aether-run-*`, volume `aether-home-*` | `docker ps`, `docker volume ls` | rename new containers; the volume `aether-home-*` and `aether-image-check-*` keep their names | low | 1 | R1 | - | yes |
| Docker labels `aether.*` | `--filter label=aether.managed=true` in `docs/install.md` | leave: saved images carry `aether.creation-key` and pass it on | none | 0 | - | - | |
| networks `aether-agents`, `aether-egress` | `docker network ls`, one error | rename | medium | 2 | R1 | switch gate | |
| local images `aether/member-*` | `docker images` | rename; old tags age out | medium | 1 | R1 | switch gate | |
| VM units `aether-vm-<key>.service` | `systemctl list-units`, `journalctl -u` | rename | high | 2 | R1->R2 | switch gate | |
| omp broker unit `aether-omp-broker-<id>.service`, token `aether-session` | `systemctl list-units`, `env` | rename | medium | 1 | R1 | `aether-omp` user | |
| VM taps `aethervm<n>`, `aethervme<n>`, link `aether-vmproxy` | `ip link` | leave: 15-byte limit; the firewall matches by prefix | none | 0 | - | - | |
| nft table `inet aether_vm` | `nft list table` from `docs/environments.md` | rename | medium | 1 | R1 | switch gate | |
| guest kernel `6.18.63-aether`; VM mounts `aether-home`, `fuse.aether`, `aether-root` ... | `uname -r`, `mount`, `lsblk -f` in a VM | rename | low | 2 | R1 | - | |
| `/usr/local/lib/aether`, `/usr/local/libexec/aether` | `docs/install.md`, `ls` | rename; the old file is used while the new one is missing (update checks off install nothing); R3 removes an old file only where the new one is in place | low | 2 | R1->R3 | omp broker | |
| hooks and plugins `aether-inbox`, `aether-mailbox`, `aether-status` (Gemini, Copilot, OpenCode) | `/hooks list`, plugin load errors | rename; a disabled old name stays disabled. omp's `aether.ts` left: omp keys a member's `disabledExtensions` on the file name, which the server cannot reproduce | medium | 2 | R1 | `aether-internal` | |
| `/home/aether`, user and group `aether`, `/etc/sudoers.d/aether` | `$HOME`, `whoami`, the prompt (non-root images) | rename; `/home/aether` a link | medium | 1 | R1 | `~/.aether` | |
| `~/.aether/` in member homes | `ls -a ~`, pasted image paths | rename; both read | low | 1 | R1 | `/home/aether` | |
| **Releases** | | | | | | | |
| 15 release files `aether-*` -> `cloudfield-*` | release page, download URLs, manual install in docs | rename; old-name copies of 11 files until the floor | high | 6 + 1 at the floor | R1 (floor: outside) | update text, edge command | |
| `aether-release.json`, `.sig` | release page, `install.sh` and update errors | leave: a renamed manifest strands old installs silently | none | 0 | - | release files | |
| `checksums.txt`, `stable/beta/nightly.json` | release page | leave: no aether in the name | none | 0 | - | - | |
| images `ghcr.io/3xdevops/aether-standard`, `aether-browser` | `docker ps`, `docker images`, `--standard-image` | rename; both pushed until the floor | medium | 2 | R1 | manifest keys | yes |
| installer variables `AETHER_VERSION`, `AETHER_BIN_DIR` ... | `install.sh --help`, `Get-Help install.ps1` | alias and stop | low | 1 | R1 (main) | client variables | yes |
| `aether update` in refusals and hints | every client older than its server | rename; from `v0.8.7-beta.15` the refusal names `cloudfield update`, then `aether update` where `cloudfield` is not found; older clients still told `aether update` | low | 2 | R1 | - | yes |
| **Edge** | | | | | | | |
| command `aether-edge` and its `aether-edge:` prefix | `docker exec`, `sudo -u` lines, every edge log line | rename; both names in every image | medium | 1 | R1->R2 | release files | yes |
| image `ghcr.io/3xdevops/aether-edge` | `docker ps`, `compose.yaml` | rename: both paths get every tag, no end date | high | 2 | R1->R2 | Compose layout | |
| Compose layout `/opt/aether-edge`, service, `AETHER_EDGE_DIGEST`, nginx example | `docker ps`, `cd /opt/aether-edge`, `.env` | rename for new installs; documented opt-in move | medium | 1 | R2 | updater | |
| updater `aether-edge-update` (units, env file, state) | `sudo aether-edge-update --check`, `systemctl list-timers` | rename; old name runs through a link | high | 1 | R1->R2 | Compose layout | |
| systemd layout `aether-edge.service`, user, `/etc/aether-edge`, `/var/lib/aether-edge`, key comment | `systemctl status`, `sudoedit` | rename for new installs; documented opt-in move | high | 1 | R1->R2 | command | |
| `AETHER_EDGE_*`, `AETHER_EDGE_UPDATE_*` settings | env files, errors | alias and stop | low | 1 | R1 | - | yes |
| metrics `aether_edge_*` | `curl .../metrics`, alert rules | rename: both written, old dropped later with a blocking step | medium | 2 | R1->outside | - | |
| `Aether-Edge-Version` in a documented `curl` | `docs/edge.md`, a 400 error | fix copy: the endpoint stops requiring it | low | 1 | R1->outside | hosted edge | |
| `edge.onaether.dev`, `auth.onaether.dev` | `cloudfield-server edge status` on old enrolments | already moved; retirement runbook | none | 0 | outside | - | |
| `Aether-Edge-Browser` in one consent error; `/var/lib/aether-edge` inside the container | a rare error; `compose.yaml` bind line | leave: wire name forgeable via old edges; installed updaters hard-code the path | none | 0 | - | - | |
| **Connectors** | | | | | | | |
| MCP server `aether`, tools `aether_*`, `claude mcp add ... aether` in docs | permission prompts, `/mcp`, ChatGPT and Claude tool lists | leave (decision 8, 2026-12-03): a rename would make a saved deny or ask rule on `mcp__aether…` stop matching with nothing to tell the person, and sessions run with prompts skipped, so a denied tool would run; rules in files Cloudfield cannot read, and every rule for the remote connector in a person's own Claude Code, would stay protected only if the person added a twin by hand, which does not count | none | 0 | - | - | |
| listing packages (`aether` in `plugin.json`, `mcp.json`, dist zips) | OpenAI portal, `dist/` | rename before submission; the demo workspace `aether-demo` stays (A52) | low | 1 | R1 (main) | - | |
| **Apps** | | | | | | | |
| `aether://claim`, `aether://join` | setup output, edge join page button | rename; `aether://` read forever | medium | 2 | R1->R2 (button: hosted edge) | onboarding text | |
| desktop app `aether-desktop` (process, launcher, data directory) | `ps`, Task Manager, `~/.config` | rename | medium | 2 | R1->R2 | desktop zip | |
| **c** Android id `io.aether.android` -> `ai.cloudfield.android` | Play address, `adb`; nothing published yet | owner decision: new id before the first Play upload | high | 4 | R1 | APK files | now |
| `aether-mark.png`, Play feature graphic | the Play listing, `CONTRIBUTING.md` | rename | low | 1 | R1 (main) | - | |
| `make android` caches `~/.cache/aether/android-*` | a contributor's cache | rename | low | 1 | R1 (main) | client caches | |
| **b** desktop package maintainer and author address `aether@users.noreply.github.com` (A22) | `dpkg -s` on a deb built by hand, `desktop/package.json` | rename only to an address the project is shown to control; finding that evidence is the first step, and without it the address stays | low | 1 | R1 (main) | - | yes |
| old desktop names (`Aether.app`, `Aether.lnk` ...) | machines from before v0.8.7 | done (`RetireLegacyDesktop`, v0.8.7) | none | 0 | done | - | |
| dashboard storage keys `aether.launch-draft.v1`, `aether.preferences.undone` ... | `docs/privacy.md:54,585` names them | leave: a rename drops each person's saved drafts and preferences unless every key is read under both names, and only the privacy policy shows them | none | 0 | - | - | |
| **Git** | | | | | | | |
| remote `aether`, `ssh://aether@...`, `edge.aether.invalid` | `git remote -v`, `git branch -vv`, dashboard copy buttons | rename on next pull or push; prints the undo line | medium | 3 | R1->R2 | daemon `--remote` default | yes |
| committer `aether@localhost` -> `cloudfield@localhost` | `git log`, GitHub commit pages | rename (new commits) | low | 1 | R1 | - | yes |
| fallback author `<id>@aether.local` -> `<id>@cloudfield.local` | `git log`, `cloudfield member` | rename | low | 2 | R1->R2 | co-author trailers | |
| commit subject `aether: ` -> `cloudfield: ` | `git log --oneline`, squash titles | rename | low | 1 | R1 | - | yes |
| signing key title `aether <id>`, `~/.ssh/aether_signing.pub` | GitHub key settings, `ls ~/.ssh` | rename (new keys) | low | 1 | R1 | - | |
| `aether:` in push and fetch refusals | `remote: aether: rejected ...` | rename; done on `main` by #1577 | low | 1 | done | CLI error prefix | yes |
| checkout keys `aether.base`, `aether.branch`, `aether.workspace` | `git config --list` in `/workspace` | rename | low | 1 | R1 | - | |
| legacy branches `aether/run-*` | branch lists, pull requests | leave: open PR heads and stored rows | none | 0 | - | - | |
| `refs/aether/sessions/<run-id>` and the other `refs/aether/*`; temp names `aether-patch-*` ... | `docs/failure-handling.md:1905` (admin), the uninstall line `rm -rf /tmp/aether-patch-*` | leave: older servers hide only the exact `refs/aether` from fetches (`internal/gitengine/engine.go:341-349`) and evidence refs are long-lived; the uninstall line must remove what released servers made | none | 0 | - | - | |
| **Source and contributors** | | | | | | | |
| `cmd/aether`, `cmd/aether-server`, `cmd/aether-edge` | file listings, stack traces | rename (`git mv`; output names unchanged) | medium | 1 | R1 (main) | - | |
| test variables (`AETHER_UPGRADE_FROM` ...), test tags, label `aether.test`, scratch names, Playwright fixture `aether`, `AETHER_DASHBOARD` | `docs/testing.md`, `docker images` | rename; old variable refused | low | 2 | R1 (main) | - | |
| `--- AETHER ATTACHMENTS ---` | a session that got an image | fix copy | low | 0 | R1 | - | yes |
| `Documentation=` URL naming `3xDevOps/Aether` | `systemctl status` | rename inside the new unit text only | low | 0 | R1->R2 | unit | yes |
| runbook file `retire-onaether-runbook` | link text in `docs/edge-retire.md` | fix copy | low | 0 | R1 (main) | - | |
| website repository `aether-web` | maintainers | rename (owner, in GitHub settings) | low | 1 | outside | - | |
| `scripts/public-audit.sh` end-state check | contributors | add a lowercase check with the kept-names list | low | 1 | outside (after R3) | every rename | |
| **No name** | | | | | | | |
| switch gate | nowhere | build: write new host names only after the update trial commits; schema step in each switching release | medium | 1 | R1 | every host-side rename | yes |

**Totals.** 106 class a records in 83 rows (27 records advised leave, alias
and stop, or fix copy), 14 leftover-text families, 70 class b, 6 class c.
Decision 8 keeps the MCP row's 2 class a records (the server and tool
family, and the `claude mcp add` line in docs), which `names.json` still
advises renaming. Full B: **103 pull requests**: R1 84 (9 of them `main`
only: 8 in the table's `(main)` rows and the class b identifiers PR), R2
12, R3 3, outside 4. The table sums to 99; the other 4 are 2 copy-sweep PRs
(CLI, edge) and 2 class b renames (source identifiers, a header). The rest of the copy sweep
rides inside the rename PRs; the designers counted no extra PRs for it, which
is optimistic. The nine designs summed to 110; 5 PRs were counted twice (edge
release files, edge image, Play graphic, signing key, update text) and the
switch gate (1) had no row; the reviews then added 2 (MCP deny rules R2, the
R3 removal of old host install files) and removed 1 (the R3 profile-ignore
text), which made 107 (R1 85, R2 15); decision 8 then removed the MCP
row's 5 (R1 2, R2 3), and A22 added 1 (R1, `main`), which made 103.
B-core: **38** (the table's core rows 36, plus the 2
copy-sweep PRs): R1 31, R2 5, R3 2. First build: **42**, B-core and the
Android id's 4: R1 35, R2 5, R3 2 (43 if releases PR 2 is counted on its
own; see [Decided](#decided-2026-12-03)). A22 is class b: the record counts
above do not change. The `cfd` row (2026-12-04) adds a name rather than
renaming one and is outside every count here.

## The order

Four release words, used everywhere in this plan:

- **R1**: the first stable release after approval.
- **R2**: the next stable release after R1.
- **R3**: the next stable release after R2.
- **outside**: waits for the owner, the hosted edge, a store, or a time
  condition.

The last three stables were `v0.8.7` (2026-11-17), `v0.9.0` (2026-11-25)
and `v0.10.0` (2026-11-29); at that pace R1 to R3 takes two to three weeks.
The old-name copy floor comes at least 90 days after R1 is stable.

The release sections below describe full B. In the first build each
release carries only its rows marked *yes* or *now*; the release notes
name only what shipped (for example, of the release files only
`cloudfield-android.apk` in R1).

### What "a release in between" really buys

An updater jumps to the newest release of its channel, so no host is sure to
have run R1. A release in between therefore protects only readers that live
in *another program* and follow the server: a laptop CLI is refused by any
newer server and installs the server's tag (`internal/sshd/clientgate.go`,
`cmd/aether/update.go:91`), the dashboard a laptop serves is compiled into
that CLI, the desktop shell is rebuilt per CLI version. For those, "R1
accepts both, R2 writes the new name" works.

It does not protect the server against its own older binaries (the trial
rollback, `--allow-downgrade`, a binary put back by hand). For that, every
group uses the same two rules, adopted here once:

1. **Switch gate.** Names that outlive the server process (VM and broker
   units, networks, image tags, the nft table, the data layout) are written
   only after the update trial commits (`commitWhenServing`,
   `cmd/aether-server/main.go`).
2. **Schema step as the floor.** Each release that starts writing such a name
   carries a database schema step. `preflight` already refuses a release
   whose schema is below the database's, even with `--allow-downgrade`
   (`internal/serverupdate/preflight.go:117-119`), and an older binary
   refuses a newer database (`internal/store/migrate.go:3029`).

**Ruling: no new version floor.** The schema step is the floor (proposed by
the sessions and server-host designs). One narrow addition: on a server whose
real files were moved, `cloudfield update` and `install.sh` refuse a release
older than R1, because updaters before `v0.8.7-beta.15` write the companion
binary by name (`git show v0.8.7-beta.14:internal/selfupdate/update.go`, line
183) and would turn the `aether-server` link back into a stale file.
The releases design's "floor" is a different thing: the day old-name
release-file copies stop. That is owner decision 6.

### Decision 3 of the 2026-11-15 plan, checked

Decision 3 kept the real files named `aether` because an updater "writes
through the links". At `v0.8.7`, `v0.9.0` and `v0.10.0` that is no longer
true: `selfupdate.Beside` is `filepath.EvalSymlinks(filepath.Join(dir, name))`
(`internal/selfupdate/links.go:29-32` at those tags and on `main`),
`updateBinaries` resolves its own
path (`update.go:154` at those tags and on `main`), and the server's swap
uses both (`internal/serverupdate/apply.go:267,287` at those tags, `:364,384`
on `main` at `204dfacdd`). #981 brought this into
`v0.8.7-beta.15`. So on Linux and macOS the real files can carry the new
names. On Windows they cannot: a per-user install has no symlinks and the
Scheduled Task and desktop app run `aether.exe` by path.

### R1: everything that is an alias, accept-both, new-install-only or text

Ships first and alone. Readers for both names everywhere; new installs get
the Cloudfield layout; sessions launched after the update get new names
behind the switch gate; release files, session images and the edge image
are published under both names; the copy sweep; contributor renames.

Release note: *"New servers install as `cloudfield-server` in
`/var/lib/cloudfield`; sessions, release files and images use Cloudfield
names; every `aether` name you already use keeps working."* The MCP server
and tool names do not change (decision 8), so no note asks for new rules.

### R2: switches that need R1 in every program that reads them

`sudo cloudfield-server migrate-names` for existing servers; git remote,
user and edge host; claim and join links; desktop app;
ssh config files; sync daemon; Windows install folder; fallback author; VM
units; edge docs, Compose example and opt-in host moves.

Release note: *"Run `sudo cloudfield-server migrate-names` to move an
existing server to the Cloudfield names; your clone's `aether` remote
becomes `cloudfield` the next time Cloudfield pulls or pushes."*

### R3: emitters whose readers must already be in a stable on every laptop

Session hosts shown as `<id>.cloudfield` (every CLI from R1 adds
`*.cloudfield` to its ssh block file at start, so a laptop whose CLI has run
once since R1 resolves it, however the CLI was installed); `/run/aether` no
longer mounted in new containers; old host install files removed where the
new ones are in place (a pull request of its own).

Release note: *"Sessions are shown as `<id>.cloudfield`; `.aether` still
works."*

### Outside

- Old-name release-file copies and old channel pointers stop (owner
  decision 6), at the earliest 90 days after R1 is stable.
- `aether_edge_*` metrics stop, with a blocking manual step, on the owner's
  date (two stables after R1 at the earliest).
- The hosted edge: the `docs/edge.md` header line changes when the hosted
  edge runs R1's edge, the join page button when it runs R2's;
  `onaether.dev` retires by the existing runbook.
- `aether-web` renamed by the owner; the end-state audit check after R3.

Release note for the floor release: *"Releases from <tag> publish only
`cloudfield-*` files; an install older than R1 updates in two steps, see
`docs/install.md`."*

## Two migrations that need a trial before their steps are approved

Three review rounds each found new real failures in two migrations: (i) the
server host move (`migrate-names` with mount points, backups and restores,
saved micro VMs) and (ii) the MCP rename's handling of deny rules. On paper
they do not converge, because each depends on behaviour nobody has run:
systemd with links, aliases and mount units; Cloud Hypervisor reopening a
saved VM's files through a link; how Claude Code applies deny rules with
prompts bypassed; what connector clients key on. Round 1 reviewed the whole
plan; rounds 2 and 3 reviewed only the fixes, and found nothing outside these
two except the wording of "What this overturns". The fixes after round 3 are
not reviewed.

The owner approved the direction and the names of (i) (the Server host
rows, decision 2); its exact steps, in "The detail", are not settled (the
trial's results below contradict them), and its first pull request is the
harness. (ii) was settled without its trial:
decision 8 keeps the MCP names. Both trials are designed down to commands, cases and expected results in
[research/2026-12-03-names-under-the-hood/trials/](../../research/2026-12-03-names-under-the-hood/trials/README.md):
[01-systemd-harness.md](../../research/2026-12-03-names-under-the-hood/trials/01-systemd-harness.md)
for (i) and
[02-mcp-deny-rules.md](../../research/2026-12-03-names-under-the-hood/trials/02-mcp-deny-rules.md)
for (ii). On 2026-12-03 trial (i) ran against `v0.10.0`, and of (ii) the
cases that need no sign-in ran; the results are beside the designs.

A third trial was added after the third merge-gate review: the CLI binary
swap (rows CLI-2 and CLI-3), whose design failed at the same place in two
paper rounds. See [The CLI swap waits for a
trial](#the-cli-swap-waits-for-a-trial) and
[03-cli-swap.md](../../research/2026-12-03-names-under-the-hood/trials/03-cli-swap.md),
a design stub that has not run.

- **(i) Server-host PR 4, the systemd test harness**, built before PRs 1
  and 3 and extended with the cases the reviews found: `StateDirectory=aether`
  with `/var/lib/aether` a link on systemd 249, 252 and 255; drop-ins under
  an alias, `journalctl -u` by an alias, a slice aliased by a link;
  `usermod -l` with a broker running; a data disk with an fstab line,
  without one, and with a `.mount` unit, a failure at each by-hand line and
  the undo block, files left under the unmounted `/var/lib/aether`; restores
  of pre-move and post-move archives, whole and of only the documented
  list, on a plain directory and on a mount point, with and without the
  copy-back of `ssh/`, `edge/`, `push/`, `slack/` (same host key after);
  a VM saved before the move, one running at the move, one cold, each
  woken after it (Cloud Hypervisor's snapshot, qcow2 backing names and
  vsock links through the link); an update staged just before the command;
  the command killed after each step, rerun and `--undo`. The cases that
  need no new code run against `v0.10.0` first, and PRs 1 and 3 are written
  from what they show. The VM cases reach systemd 255 only: session VMs
  need Linux 6.8 or newer; the trial's Ubuntu 22.04 host (249) ran a 6.8
  cloud kernel, its Debian 12 host (252) 6.1, and neither was given the VM
  runtime.

  Ran on 2026-12-03 against `v0.10.0` (`v0.9.0` for one update case), on
  throwaway cloud machines with systemd 249 (Ubuntu 22.04), 252 (Debian 12)
  and 255 (Ubuntu 24.04), with no new code:
  [results-01-systemd.md](../../research/2026-12-03-names-under-the-hood/trials/results-01-systemd.md),
  scripts in `trials/scripts-01/`. No case gave the answer that sends
  decision 2 to (c): systemd never replaced the link or started on a new
  empty directory through it; the calls released updaters make work through
  the unit alias; ext4, xfs and btrfs each exchange a directory and a file
  with a link; container sessions keep their files when the data disk
  moves; every interrupted by-hand block's undo left the original host key
  on the disk (with no stop before it, which key a server already running
  on a new one then offered was not checked: M3, M5); sessions from before
  the move keep running across a server restart, and stand-in containers
  across a `docker restart`; a VM saved before the move woke after PR 3's
  rewrite of `vm.json` and `launch.json` and nothing more, with its guest
  uptime unbroken and a restore in the wake log (V2); one running at the
  move and one moved by the link only woke too, but whether their guests
  were kept is unverified, as their only evidence is a boot id the agent
  writes again at each launch (V1, V3); a cold one starts (V4).
  On 249 and 252 an old unit text fails to start on a moved host
  (`status=238/STATE_DIRECTORY`); it refuses rather than starting on an
  empty directory, so it is not the (c) answer. The results contradict
  [The server host](#the-server-host) in the places its status paragraph
  lists; that section is not final, its corrections are written with this
  harness, and decision 2's condition is not yet called met. One result
  changes a step outside the server host, written into its row: the laptop
  daemon move removes the old unit file before `enable` (S7).

  Not run, still open: D1 with `sysbox-runc` on 252 (Sysbox refused to
  install on Debian 12); the V cases on 249 and 252; V4's Relaunch of a
  session from before the move (dashboard only); M5 at the lines where the
  mount point does not change, and M5 on 252; the named cases the reviews found (The server host, below its pull
  request table); and every case that needs new code (`migrate-names`, its
  faults and `--undo`, PR 1's guards), which PR 3 runs on PR 4's harness.

  Run since by PR 4's harness (`TestIntegrationSystemdHostMove`, systemd
  249, 252 and 255 in containers, `v0.10.0`): on layout H a drop-in under
  the alias's directory `aether-server.service.d/` whose file name the real
  name's directory lacks is read (`DropInPaths` lists it), and so is one
  reached through a link at the old directory name, on all three (case
  `layout-h/dropin-own-name`); an `Environment=` line from such a drop-in
  reaches the running server (case `layout-h/dropin-setting-takes-effect`);
  with the same file name in both
  directories only the real name's is read (case `dropin-under-alias`, as
  S3). Other settings, a setting through the directory link,
  and a drop-in with a name of its own under `cloudfield-server.service.d/`
  while that is the alias (the installed layout): not tested. F2's
  backups and both restore blocks up to the copy-back line, the
  mount-point block (`--strip-components=3`) on a plain directory and on a
  bind mount, ran on all three (case `restore-archive`). The
  original pinned client reconnecting after an undo with a stop first, on
  the original key, ran with a bind mount standing in for the data disk
  and no fstab line, after each of the block's lines 2 to 5 (case
  `undo-original-client`); with an fstab line or a `.mount` unit: not
  tested.
- **(ii) A scripted check on a test server, in two parts**, with a real
  Enhanced Claude Code session and a ChatGPT and a Claude connector,
  designed for MCP PR 2: Part A on today's names, on `v0.11.0-nightly.5`
  (Always allow is not in `v0.10.0`), Part B on a branch build of MCP PRs 2
  to 5 serving the new names. It was to answer:
  does Claude Code apply a `permissions.deny` on an MCP tool in
  `bypassPermissions` (documented yes, to be checked by case A2), and an ask
  rule; which forms match (`mcp__<server>`,
  `mcp__<server>__*`, one tool, a glob such as `mcp__*__aether_send`) and
  whether a rule on
  `mcp__aether__aether_send` matches `mcp__cloudfield__send` (expected no);
  does the bridge receive `--leave-out` from the ACP config, and does the
  adapter pass it the container's environment; what an `allow_always`
  answer writes, and where; how ChatGPT and Claude key Always allow and a
  per-tool off switch, whether they cache `tools/list`, whether bare tool
  names collide across connectors; how Codex and opencode store a per-tool
  deny.

  Settled on 2026-12-03 without the run (decision 8): a rule that stays
  protected only once a person adds its twin by hand is not protected. The
  remote connector in a person's own Claude Code, a claude.ai connector,
  and Codex and Gemini rules in sessions (trial cases B14, B18, B20) could
  be kept only that way, so the names stay, MCP PRs 1 to 5 are not built,
  and Part B is not run. No docs paragraph or release note asks anyone to
  add new-name rules. The cases that need no sign-in, A0.1 and A0.2, are
  still run on a test server, as evidence.

  Evidence (2026-12-03,
  [results-02-mcp.md](../../research/2026-12-03-names-under-the-hood/trials/results-02-mcp.md)):
  A0.1 and A0.2 ran with no sign-in on a private test instance built from
  `main`, with a stand-in session image (`busybox:1.36`) and a scripted
  agent. A0.1: the agent runs as uid 1000 with `HOME=/root`, which holds
  `.claude/`; `/workspace/.claude` exists only when the repository commits
  it; `/etc/claude-code` is absent in the stand-in image (the published
  image was not checked); the environment carries both `AETHER_*` and
  `CLOUDFIELD_*` names. A0.2: the bridge serves the 12 `aether_*` tools
  the design lists, and answers `tools/list` only while its input stays
  open. A check added to the design, with Claude Code 2.1.335 and no login
  (X1, X2): deny and ask rules on MCP tools of a server that is not loaded
  (`mcp__aether__*`, `mcp__cloudfield__memory_add`, a `mcp__*__` glob)
  load with no warning, while the "matches no known tool" warning fires
  for a misspelt built-in tool, so a rule for a missing server is not
  reported as a typo at start. Not run: the other 23 Part A cases, each of
  which needs a signed-in agent, a claude.ai or ChatGPT account, or a test
  edge; and Part B, which has no branch build to run on. Nothing here
  changes decision 8.

Neither adds a pull request to the build: the harness is server-host PR 4,
and both trials' results are in `trials/`.

## Size: full B or B-core

**Full B** is the table: 103 pull requests over R1, R2, R3 and the outside
steps. After it, the old names a person can still meet are the ones marked
*leave* or *alias and stop*, each with its reason, plus old links and
aliases kept so nothing breaks.

**B-core** (rows marked *yes*, 38 pull requests: R1 31, R2 5, R3 2) is the
names an operator or member meets every day: the server unit, journal, data
and config paths, the binaries in `ps` and `ls`; the CLI file and its help;
the ssh host and config; the in-session command, `/run` and `/opt` paths,
container names; the session images; the update text; the edge command and
settings; the git remote, committer, subject prefix and refusal prefix; the
whole copy sweep; the switch gate; and the desktop package maintainer address (A22, class b). The MCP server and tools, also met
every day, stay `aether` (decision 8).

B-core leaves 52 class a records advised *rename* (72 counting those left or
aliased and the two MCP records decision 8 keeps) that a person can still
meet, less often:
the release page file names, Windows install folder, config and cache
directories, sync daemon, conflict files, desktop app, claim links, Android
id, VM units and taps' neighbours (networks, nft table, kernel string, VM
mounts), hook and plugin names, `/home/aether` and `~/.aether`, the
`/aether-cache` path, broker units, signing key titles, checkout keys, the
edge's host layout, image and metrics, and the contributor names. That does
**not** meet "no old name a person meets"; it meets "no old name a person
meets every day" except the MCP names. Each of those can follow later at
the cost in the table, because B-core's rows do not depend on them.

**Chosen** (decision 1): B-core first, with the Android id added (decision
9): 42 pull requests, R1 35, R2 5, R3 2. The Android id is then no longer
among the names left for later.

## Decisions that are the owner's

1. **Size.** (a) Full B, 107 PRs; (b) B-core, 42 PRs, 52 renames left for
   later (as offered; decision 8 and A22 have since made them 103 and 38). Pick: (a), it is what "Aether is no longer used anywhere" asks.
   **Decided:** (b), B-core first; the other rows follow at the owner's
   word, and nothing in core may make them harder.
2. **How existing servers move.** (a) the operator runs
   `sudo cloudfield-server migrate-names` after R2, and the server logs a
   one-line reminder until then (5 PRs); (b) the server moves itself at the
   first start after a committed update (same PRs, a data move nobody
   chose the time of); (c) fresh installs only (server-host PRs 1, 2 and 4;
   existing servers keep every old path). Pick: (a). Approve the direction
   and the names; the steps of `migrate-names`, the mount-point move and the
   restores drew new failures in each review round and are settled only by
   the harness trial (server-host PR 4, "Two migrations that need a
   trial"). If the trial shows the move cannot be made safe, (c) is the
   fallback.
   **Decided:** (a) if the harness trial passes; if the move cannot be made
   safe, (c).
3. **Database file name.** (a) `cloudfield.db` with an `aether.db` link (0
   extra PRs, one more exchange in the move); (b) keep `aether.db` inside
   `/var/lib/cloudfield`. Pick: (a). **Decided:** (a).
4. **Session slice.** (a) `cloudfield.slice` with the host move: while both
   slices hold sessions, sessions weigh 100 against `system.slice`'s 100
   instead of 50, until the old sessions end; drop-ins are copied; (b) keep
   `aether.slice` (operators keep meeting it in `systemd-cgls` and
   `systemctl edit`). Pick: (a). **Decided:** (a).
5. **Real binary files.** (a) move the real files to `cloudfield-server`
   and `cloudfield` on Linux and macOS, links for the old names; Windows
   keeps `aether.exe` real with `cloudfield.exe` beside it; (b) on servers,
   only point `ExecStart` at the `cloudfield-server` link (`ps` shows the new
   name, `ls -l` still shows `aether-server` as the file). Pick: (a). An
   operator's deploy script that copies onto `aether-server` must change.
   A process started through a link takes the link's name, so the process
   name follows `ExecStart`, not the real file. Under either option, once
   `ExecStart` names `cloudfield-server` (fresh installs from R1, moved
   hosts after `migrate-names`), `top`, `ps -e`, `ps -o comm=` and the
   journal's `_COMM` show `cloudfield-serv`: the kernel keeps 15 bytes of a
   process name, and `pgrep cloudfield-server` matches nothing. A host whose
   unit still runs `aether-server` keeps showing `aether-server`. Monitors
   that match the process name today (`aether-server` fits) move to
   `pgrep -f cloudfield-server` when the host moves.
   **Decided:** (a).
6. **When old-name release files stop.** (a) never: +11 files per release,
   about 400 MB measured on `v0.10.0` (nine updater files 369 MB, the edge
   pair 31 MB), 29 files on the page, `aether-*` there for good; (b) a floor: stop once R1
   or later has been the stable release for 90 days and old-name download
   counts on the newest dual release have not grown for 30 days, old
   pointers frozen there (1 PR); (c) no copies: every installed updater
   stops at R1. Pick: (b); the day counts are the owner's. **Decided:**
   (b). The release files row is not in the first build.
7. **`aether-release.json`.** (a) keep for good: two `aether` names stay on
   every release page, and every install that missed the window fails
   loudly; (b) add `cloudfield-release.json` in R1 and drop the old pair at
   the floor: pre-v0.8.7 installs then report "up to date" silently and
   self-hosted edges on pre-R1 images stop updating. Pick: (a).
   **Decided:** (a).
8. **MCP names.** (a) server `cloudfield`, tools unprefixed (14492 of
   15000 budget bytes); (b) `cloudfield_*` (14998 bytes, stutters); (c)
   `cf_*` (reads as Cloudflare); (d) both lists (fails the 40-tool and
   15000-byte limits); (e) keep server `aether` and the `aether_*` tools, as
   decision 8 of `docs/plans/2026-11-15-cloudfield-rename.md` chose: no saved
   rule breaks and 0 pull requests, but people keep meeting `aether` in
   every permission prompt, `/mcp` list and connector tool list, the
   opposite of what the owner asked for. Under any rename, saved allow rules for
   `mcp__aether__aether_*` ask again, and saved **deny** rules stop
   applying, silently. Enhanced Claude sessions run with
   `bypassPermissions` (`internal/harness/harness.go:456`) and a run with
   Always allow approves any request whatever the tool (`internal/scheduler/auto_allow.go:25-73`), so a
   deny rule is the only thing that stops such a tool, and after the rename
   the tool runs. Claude Code's documentation says deny rules block in every
   mode, `bypassPermissions` included (to be confirmed by trial case A2). An
   ask rule still prompts in `bypassPermissions`, but Always allow answers
   that prompt with allow, so under Always allow an ask rule stops nothing,
   before or after the rename (documented; trial case A9). Proposed protection (connectors PR 5, R2): at container
   creation the server reads the deny and ask lists of the member home's
   `~/.claude/settings.json` and the checkout's `.claude/settings.json` and
   `.claude/settings.local.json`; an entry that matches an old tool name
   (`mcp__aether`, `mcp__aether__*`, one tool, or a glob such as
   `mcp__*__aether_send`) when no entry in the same lists matches that
   tool's new name keeps that session on the old names and puts a
   timeline line naming the file, the rule and its new text. Cloudfield does
   not evaluate Claude's rules, so in such a held session, and in a micro
   VM session (VMs keep the old names in R2), a deny written only under the
   new name would match nothing; the bridge, which is Cloudfield's, leaves
   that tool out of its list instead, told by an argument in its registered
   command, and the timeline line says so. Sessions started before the
   update run an older bridge that cannot, so old rules stay until they
   end. Not covered, so done by hand (R1 docs and both release
   notes): managed settings inside an image; Codex and opencode permission
   files, whose formats Cloudfield does not read; and the **remote
   connector** in a person's own Claude Code. The connector serves one tool
   list, and the server never learns the name a person registered it under
   (`aether` per `docs/connectors.md:335`), so after R2 a rule on
   `mcp__aether__aether_pr_merge` must have the twin `mcp__aether__pr_merge`,
   not `mcp__cloudfield__pr_merge`; a claude.ai connector reaches Claude
   Code as `mcp__claude_ai_<server>__<tool>`, a third form with its own
   twin. Under the strict reading in **Decided** below, none of these
   by-hand rules counts as protected. Keeping old names per connector grant
   was rejected: every connect creates a new grant
   (`internal/connector/token.go:98-103`), so the hold would end silently at
   the next Reconnect or after 30 days unused (`token.go:130`). Pick: (a)
   with that protection, and submit the Claude and ChatGPT listings only
   after R2. Approve the names; the protection is not settled: each review
   round found a new way a deny is lost, and it rests on untried behaviour
   of Claude Code and the connector clients, which the scripted trial
   answers (Part A before PRs 3 to 5 are built, Part B before they merge)
   ("Two migrations that need a
   trial"). Keeping (e) is the better call if the trial shows deny rules
   cannot be protected.
   **Decided:** (a) only if the scripted trial shows that saved deny and ask
   rules stay protected; else (e), the names stay as they are. Then, on
   2026-12-03, what "protected" means: strictly. A rule that keeps working
   only after a person adds its twin by hand is not protected: the day the
   name changes, a saved deny or ask rule stops matching and nothing tells
   the person, which weakens a safety check for other people; decision 8
   rules that out. Rules for the remote connector in a person's own Claude
   Code and for a claude.ai connector (trial cases B14, B18), whose
   registered name the server never learns, and Codex and Gemini rules in
   sessions (B20) can be kept only that way. So decision 8 is (e): the MCP
   server and tools stay `aether`, MCP pull requests 1 to 5 are not built,
   and the rest of B-core goes ahead as planned. Renaming only the
   in-session server while the connector keeps its names is not built
   either: two names for one server is worse than one old name. The trial's
   cases that need no sign-in (A0.1, A0.2) ran on 2026-12-03 as evidence;
   the evidence line is in "Two migrations that need a trial", and it
   changes nothing here.

   A later rename would need clients that match a permission rule on an
   alias the server declares, so that a saved rule on the old name still
   matches the new one; MCP has no alias field today (`Tool`, go-sdk v1.7.0,
   `mcp/protocol.go:1898`). This plan has no code for it.
9. **Android id.** (a) `ai.cloudfield.android` before the first Play upload:
   each sideloaded phone installs the new app and signs in once; the old
   app shows a move banner and stops at the floor (4 PRs); each app updates
   only from its own file (`ai.cloudfield.android` from
   `cloudfield-android.apk`, `io.aether.android` from `aether-android.apk`),
   and the old app reaches the new one only through its banner; (b) keep
   `io.aether.android` for good, the Play address says aether forever. Pick:
   (a). **Decided:** (a), in the first build although outside core.
10. **Git remote in existing clones.** (a) renamed on the next pull, push,
    compare or link, printing what moved and the undo command; (b) only on
    an explicit `cloudfield link`; (c) new links only; (d) keep `aether`.
    Pick: (a). A person's git aliases naming `aether` break loudly.
    **Decided:** (a).
11. **Commit identity.** Committer `cloudfield@localhost` (an address at
    `cloudfield.ai` could be claimed on GitHub by whoever reads its mail);
    fallback author `<id>@cloudfield.local` (history then shows two
    addresses for such members) or keep `@aether.local`; subject prefix
    `cloudfield:` or none. Pick: `cloudfield@localhost`,
    `<id>@cloudfield.local`, `cloudfield:`. **Decided:** the pick.
12. **Laptop moves.** Config directory link kept with no end date; the
    macOS daemon label `ai.cloudfield.daemon` and the daemon moved during
    `cloudfield update` (two units would run two daemons on one clone);
    `~/.ssh/config` edited only by `cloudfield ssh-config`, while every CLI
    start from R1 adds `*.cloudfield` to the block file
    `~/.ssh/aether_config` that `ssh-config` wrote (it carries that
    command's header; a file without it is left alone); Windows installs
    moved by rerunning `install.ps1`. Pick: all as written. **Decided:**
    the pick.
13. **Desktop app.** Data directory renamed by the CLI when no app runs
    (pick) or kept through the existing fallback; bundle id
    `io.aether.desktop` left (pick; a new id re-asks notification and
    microphone permission) or renamed (1 PR). **Decided:** the picks.
14. **Claim and join links.** The join page button switches to
    `cloudfield://join` once the hosted edge runs R2's edge, with the copy
    link beside it for apps before v0.8.7 (pick), or keeps `aether://join`.
    **Decided:** the pick.
15. **Edge host moves.** Existing edges move by documented opt-in steps
    (pick), by an updater mode that rewrites the Compose file, or not at all.
    Image published under both paths with no end date (pick). Metrics: both
    names for two stables then a blocking drop (pick), both forever, or a
    hard switch. On systemd hosts that have not moved, `aether-edge` stays
    the real file (pick). **Decided:** the picks.
16. **Session names an operator can choose to keep.** Docker networks
    renamed (pick); saved images left to age out rather than retagged
    (pick); `/run/aether` dropped from new containers in R3 (pick) or
    mounted forever; `/home/aether` renamed with a link (pick); Docker
    labels, VM taps and the proxy link left (pick, reasons in the table).
    Note for local images: the Docker Hub namespace `cloudfield` is
    registered by an owner not known (0 public repositories on 2026-12-03),
    as `aether` is by an unrelated publisher today; only `LocalOnlyImage`
    and the schema step keep a binary from pulling `cloudfield/member-*`.
    **Decided:** the picks.
17. **Contributor names.** `cmd/` directories renamed in one empty-queue
    window (pick); test variables switched hard with a refusal of the old
    name (pick) or read both forever; the Play graphic regenerated now from
    the Cloudfield logo set (pick) or with the owner's own art;
    `aether-web` renamed (pick); the lowercase end-state audit (pick).
    **Decided:** the picks.
18. **Things only the owner can check or run.** That no plugin named
    Aether exists in the OpenAI portal before the listing package is
    renamed; the old-edge retirement date in
    `docs/plans/2026-11-27-retire-onaether-runbook.md`; running the edge
    image backfill and the first promotion to the new path. **Decided:** as
    listed.

## What stays, and how to see it

- Class b (70 rows) and class c (6 rows): `names.md`, sections "Class b" and
  "Class c". Each row says why it stays and the one thing a person would do
  to see it (browser developer tools, `strings`, a packet capture, `adb`,
  `cat /proc/cmdline` in a VM ...).
- Class a names left on purpose: Docker labels `aether.*`; VM taps
  `aethervm<n>` and `aether-vmproxy`; legacy branches `aether/run-*`;
  `aether-release.json` and its `.sig`; Windows `aether.exe` as the real
  file, `aether.exe.old` and `OriginalFilename`; `Aether-Edge-Browser`;
  `/var/lib/aether-edge` inside the edge container; omp's managed
  `aether.ts`; `refs/aether/*` and the temp names the uninstall line
  removes; the dashboard storage keys; the MCP server `aether` and its
  `aether_*` tools (decision 8); the review workspace `aether-demo` of the
  listing packages (A52). Named beside the new name for good:
  `.aether-profile-ignore`. Reasons in the table.
- Old names kept working on purpose, with no end date unless a decision
  above sets one: every link (`/var/lib/aether`, `/etc/aether`,
  `aether.db`, `aether-server`, `aether`, `/aether-cache`, `/home/aether`),
  every alias (`aether-server.service`, `aether-daemon`, `aether-edge`),
  every `AETHER_*` variable, `aether-internal`, `.aether` hosts and
  `aether://` links.

## What we do not know

Each could change a decision above; each says how it is found out.

- **systemd with the moved layout**: answered by trial 01 on systemd 249,
  252 and 255 (see "Two migrations that need a trial"): `StateDirectory=`
  through a link, drop-ins of one file name under both names and
  `journalctl -u` under an alias, the slice link, `usermod -l` and
  `groupmod -n` on a busy user, a VM saved before the move and woken after
  PR 3's rewrite (255 only), and `systemctl --user enable` of a unit whose
  `Alias=` names an existing file. Since run by PR 4's harness on all three,
  on layout H: a drop-in under the alias's directory with a file name of its own, and
  one through a link at the old directory name, are both read (case
  `layout-h/dropin-own-name`). Still not run: `journalctl --user -u`
  through a user unit's alias, the VM cases on 249 and 252, and whether the
  guest of a VM running at the move or moved by the link only is kept (V1
  and V3 woke; the boot id they compared does not show it). Decisions 2, 4,
  12.
- **Windows junctions**: what `filepath.EvalSymlinks` and `os.Executable`
  return through a junction. Found by a test in the `windows-install`
  workflow. Decision 12.
- **Connector clients and rules outside Claude's settings files**: how
  ChatGPT and Claude key "Always allow" and a per-tool off switch, and how
  Codex and opencode store a per-tool deny. These no longer decide
  anything: decision 8 keeps the MCP names.
- **Disable lists of Gemini and Copilot**: whether the server can read a
  member's `hooksConfig.disabled` reliably enough to carry an
  `aether-inbox` disable to `cloudfield-inbox`, and whether Copilot has a
  disable list keyed on the plugin name. Found in sessions hooks PR 1; a
  name whose carry-over cannot be shown reliable stays, as omp's does.
- **Docker Hub `cloudfield` namespace**: registered, owner not known.
  `hub.docker.com/v2/users/cloudfield/` answered 200 with 0 public
  repositories on 2026-12-03 (review 02). Whoever owns it could publish
  `cloudfield/member-<id>`; Docker Hub does not show who. Decision 16.
- **omp providers and refresh tokens**: whether two brokers for one login
  sign a member out. Read the providers' token rules. Decision 16.
- **GitHub**: whether a signing key can be retitled by API, whether
  server-made commits show as Verified with the new committer address, how
  the release page lists 29 files, and whether a new GHCR package starts
  private. Found on GitHub, and by the first dual nightly. Decisions 6, 11.
- **Installed base**: how many servers, laptops, phones and self-hosted edges
  run each old version. There is no telemetry; old-name download counts are
  the only measure. This is why old names have no end date unless the owner
  sets one. Decisions 6, 9, 15.
- **Edge image**: whether BuildKit keeps the `aether-edge` link in the
  distroless stage. Found by `scripts/edge-image-smoke.sh` in edge PR E1.
- **Desktop app**: the Electron window's `WM_CLASS` on Linux, `app.name` on
  packaged macOS and Linux builds, and whether macOS writes
  `io.aether.desktop` files under `~/Library`. Found by running a
  `gui build` on each. Decision 13.
- **IDEs and git remotes**: whether VS Code and JetBrains follow a remote
  rename. Found by a manual test. Decision 10.
- **The website**: whether its deployment follows a repository rename. The
  owner checks the deployment settings. Decision 17.
- **Old containers**: how many containers made before `v0.8.7-beta.15` still
  run (they lack `cloudfield-internal`). Count with `docker ps` and
  `docker inspect` on a server, as `design/sessions.md` shows.

Documented, and no longer checked, because decision 8 keeps the names and
the trial cases that would check them (A2, A9, A15) need a sign-in:

- **Deny rules in `bypassPermissions`.** Claude Code's permission-modes
  documentation says deny rules block in every mode, `bypassPermissions`
  included.
- **Ask rules under Always allow.** An ask rule still prompts in
  `bypassPermissions`, and Always allow answers that prompt with allow
  (`internal/scheduler/auto_allow.go:25-73`), so an ask rule stops nothing
  there.
- **A third rule form.** Claude Code names a claude.ai connector's tools
  `mcp__claude_ai_<server>__<tool>`.

Settled by the reviews, so no longer open:

- **SQLite through a link.** A scratch program with modernc.org/sqlite
  v1.58.0 opened `aether/aether.db`, where the directory and the file were
  both links; `-wal` and `-shm` were created beside the real
  `cloudfield/cloudfield.db` (review 03). After the move anything that
  removes or watches the WAL names `cloudfield.db-wal`.
- **How a VM session gets its MCP bridge binary.** A `MountServerBinary`
  mount becomes the helper volume at the mount's own target path
  (`internal/runtime/vm/share.go:76-78`), so a new path reaches VMs too.

# The detail

One section per area. Each class a name has its readers, steps, what an
update, a downgrade and a half-finished move do, what breaks, tests, cost
and a release note. The designs these were condensed from, with their full
reasoning, are in `research/2026-12-03-names-under-the-hood/design/`.

## The server host

**Status (2026-12-03).** Trial 01 ran against `v0.10.0` on systemd 249,
252 and 255
([results](../../research/2026-12-03-names-under-the-hood/trials/results-01-systemd.md)).
Its results contradict this section where the results' [What this means
for the
plan](../../research/2026-12-03-names-under-the-hood/trials/results-01-systemd.md#what-this-means-for-the-plan)
lists: `StateDirectory=aether` on a moved host (item 1); `data-dir` naming
the link (item 2); drop-ins under the alias name (item 3); `systemctl
disable` in the unit exchange (item 4); `groupmod` on a busy user (item 5);
the by-hand mount block and its undo (item 6); `var-lib-aether.mount` hosts
(item 7); the restore steps and old-name backups (item 8). This section is
therefore not final. Its corrections are written together with PR 4's
harness on real systemd, and nothing of the host move ships on paper review
alone. Decision 2's condition ("if the harness trial passes") is not yet
called met: the results show no case that forces fresh installs only, and
that is all that is claimed.

Today an operator meets `aether` in the data directory, the database file,
`/etc/aether`, the `systemctl status` header, `journalctl -u aether-server`, the
session slice, `ls -l /usr/local/bin`, `ps` and the setup questions. From R1 a
new server installs with Cloudfield names only; from R2 an existing server moves
with `sudo cloudfield-server migrate-names` (new, PR 3), and each old name stays
as a link or alias.

References are to `main` at `204dfacdd`. Seven pull requests:

| PR | What | Release |
| --- | --- | --- |
| 1 | Readers for both layouts, start guards, one schema step | R1 |
| 2 | Fresh installs get the Cloudfield layout; `install.sh`, `deploy.sh` write through links; refusal of pre-R1 releases on a moved host | R1 |
| 4 | Test harness: the server under a real systemd on the trial's guests and KVM host (a container only for stand-in units); built first, as the trial on the first page, and PRs 1 and 3 follow what it shows | R1 |
| 3 | `migrate-names`, `--undo`, stored-path rewrite, a start-up line naming the command | R2 |
| 5 | Docs for the moved layout, including the manual rollback, backup and restore, and uninstall blocks | R2 |
| 6 | Server `CLOUDFIELD_*` names in help and docs | R1 |
| 7 | Sysbox drop-in `cloudfield.conf` | R1 |

**Harness cases from the reviews of #1676.** Two review rounds found these
against host-move corrections that were then taken out of this plan
(decision of 2026-12-03). Each case must exist, and fail against the
design its finding traced, before the correction that makes it pass is
written.
No `migrate-names` text is final before these cases exist and pass. PR 4,
on `v0.10.0`:

- `undo-original-client`: after an early start made a new host key (M3,
  M5), the undo with a stop first; the original pinned client connects on
  the original key and reads an existing row (round 1, omp 4).
- `dropin-own-name`: a drop-in under `aether-server.service.d/` with a file
  name the real name's directory lacks, and one through a link at the old
  directory name: whether each is loaded (round 1, omp 3; S3 used one file
  name in both). Ran on 249, 252 and 255: both are loaded (`DropInPaths`
  lists `aether-server.service.d/own.conf`, and the linked directory's
  file).
- `vm-guest-restored`: V1 and V3 with the guest's boot id or uptime saved
  outside the guest before it sleeps; a `same-boot` against a file the
  agent rewrites at each launch does not count (round 1, omp 10; round 2,
  omp 7).

PR 3, on PR 4's harness (with PR 1's guards):

- `guard-foreground-serve`: a plain-directory host, `migrate-names` killed
  after its unit step, a systemd start that makes an empty
  `/var/lib/cloudfield`, then `sudo cloudfield-server serve` in the
  foreground (no `STATE_DIRECTORY` variable): no refusal names a step that
  moves the real `/var/lib/aether` aside or mounts a disk that does not
  exist (round 2, omp 1).
- `guard-d-plain-dir`: the same state started by systemd: guard (d) names
  `migrate-names` or `--undo`, not the mount undo block (round 1, Opus 1).
- `fstab-start-after-reload`: an fstab host, the by-hand block stopped after
  `daemon-reload` and before `mkdir`, then a start: refused, no new host key
  (round 1, omp 2).
- `bare-mount-start-before-mkdir`: a bare-mount host with no fstab line, a
  start between `umount` and `mkdir`: refused, no new host key; and a
  failed `umount` followed by the printed restart (round 2, omp 2).
- `umount-held-not-vm`: `umount` held by a shell or backup with files on the
  disk and no VM unit: the printed text names the holder by `fuser`, not
  VM sessions (round 1, omp 11).
- `omp-uid-pgrep`: after `usermod -l`, `pgrep -u aether-omp` names a missing
  user (exit 2, not 1): the second check uses the UID taken first and
  treats only exit 1 as clear (round 1, omp 7).
- `omp-killed-after-usermod`: a kill after `usermod -l` and before
  `groupmod`: the rerun and the by-hand text find the user by UID, check
  `pgrep` again, rename only the group, and do not repeat `usermod`
  (round 2, omp 4).
- `dropin-provenance`: `a.conf` only under the old directory and `b.conf`
  only under the new; a kill mid-move, then `--undo`: each file back in its
  own directory (round 2, omp 5).
- `dropin-same-name-refused`: one file name under both
  `aether-server.service.d/` and `cloudfield-server.service.d/`:
  `migrate-names` refuses before the unit exchange and names both paths
  (PR 4 review round 3, omp 1).
- `rerun-no-database`: `migrate-names` rerun after the by-hand block's
  `umount`, on the empty root-disk directory: refuses, creates no database
  (round 2, Opus, noted outside that round's findings).

No update renames anything. The trial rollback can run the OLD binary
(`closeByHand`, `internal/serverupdate/trial.go:297-311`; `rollBack` on a
`swapping` record, `trial.go:256-260`), which restores by
`os.Rename(snapshot, db)` on the path the swap record names (`trial.go:199-209`);
a rename inside a trial would leave two databases. A host can also jump from
`v0.10.0` straight to R2. So the protection is the frame's two rules: names that
outlive the process are written only after the trial commits, and PR 1's schema
step keeps every binary without the readers off a moved host (`preflight`
refuses a lower schema even with `--allow-downgrade`,
`internal/serverupdate/preflight.go:117-119`; an older binary refuses a newer
database, `internal/store/migrate.go:3029`). Here "R1->R2" means readers and
fresh installs in R1, the move of existing hosts in R2.

### /var/lib/aether -> /var/lib/cloudfield

**Readers.** Every server binary, through `data-dir` (seeded at
`internal/serversetup/unit.go:33`, default `internal/server/server.go:58`) and
`StateDirectory=aether` (`unit.go:82`). Stored absolute paths: `runs.worktree`,
`run_repos.worktree`, `member_merges.archive_path`; every container's bind
sources (`WorktreeHostPath`, `internal/scheduler/scheduler.go:1294`, plus
`runtime/bin`, `coord/`, `sign/`, `homes/`); absolute `objects/info/alternates`
(`internal/gitengine/snapshot.go:625-664`); in each `vm/<key>/`, the record
`vm.json` (`internal/runtime/vm/record.go:55-139`: disk, checkout and mount
paths, and `resumed`, keyed by the disk paths Cloud Hypervisor saved), the
launch `launch.json` (`internal/runtime/vm/monitor.go:15-25`: `Reveal`,
`Shares` and `Home` sources, `Args`), the `vsock.sock_<port>` links
(absolute targets, `share.go:145-160`), each qcow2 disk's backing-file name
(absolute, `internal/vmimage/store.go:205-245`) and Cloud Hypervisor's
`snapshot/config.json` (read at `save.go:463-491`); `swap.json`
(`trial.go:64-65`). All
resolve through a link at the old name, except two `filepath.Rel` checks on
unresolved paths (`internal/gitengine/files.go:311`,
`internal/gitengine/safe_git.go:459`), which would refuse file reads of every
session started before the move. Resolving is not enough in two places: a VM
unit hides the data directory by its path (`TemporaryFileSystem=<data-dir>:ro`,
`internal/runtime/vm/sandbox.go:116`) and binds back the `Reveal` paths of
`launch.json` (`sandbox.go:130-136`). A cold start rebuilds `Reveal` from
`vm.json` (`engine.go:576`), but a restore of a saved VM reuses the
`Reveal` and `Home` of the `launch.json` written at its boot
(`save.go:432-438`), so after the move a VM saved, or running, before it
would get a tmpfs at `/var/lib/cloudfield` and binds named
`/var/lib/aether/...` that run through the link into it; and a restore of an old backup with plain
`tar x` replaces the link with a real directory (GNU tar 1.35, review 01), so
every stored old path then points into the stale copy. Other people's: backup
jobs, fstab, `.mount` units, monitors.

**Steps.**
1. R1, PR 1: both layouts read (config `/etc/cloudfield/server.conf`, else
   `/etc/aether/server.conf`); a link at either name that points at itself
   (the moment between making a link and the exchange) reads as absent; the
   two checks compare resolved paths; a schema step. Start guards: (a) a data
   directory with no database while the other name holds one; (b) two regular
   files `aether.db` and `cloudfield.db`: it refuses, names both with their
   modification times, says a backup restored over the link does this, and
   points to the restore steps in `docs/install.md` (What breaks, below);
   (c) where `/var/lib/aether` is a link, the server never creates a
   database or host key: it refuses and names the missing database and
   `findmnt /var/lib/cloudfield`; (d) where `/var/lib/aether` and
   `/var/lib/cloudfield` are both real directories (a mount point is one),
   it refuses, says which holds a database with its modification time and
   whether `/var/lib/cloudfield` is a mount point, and gives that case's
   fix. Both, `/var/lib/cloudfield` not a mount point: a backup was
   extracted into `/var/lib/aether` (`sudo mv /var/lib/cloudfield
   /var/lib/cloudfield.before-restore`, then the restore steps from the
   copy-back line, What breaks below). Both, `/var/lib/cloudfield` a mount
   point: either a backup was extracted onto the root disk at
   `/var/lib/aether` (`sudo mv /var/lib/aether /var/lib/aether.on-root-disk`,
   `sudo ln -s cloudfield /var/lib/aether`, then the mount-point restore
   steps) or a by-hand move stopped at its `rmdir` over files a start
   without the disk left (the undo block, By hand below); the modification
   times tell which. Only `/var/lib/cloudfield`: a by-hand move stopped
   after its mount (finish with its last three lines, or the undo block).
   Only `/var/lib/aether`, `/var/lib/cloudfield` empty or a mount point: a
   by-hand move stopped before or at its mount (the undo block); only
   `/var/lib/aether`, `/var/lib/cloudfield` a non-empty plain directory:
   made by something else (`sudo mv /var/lib/cloudfield
   /var/lib/cloudfield.unused`). Neither: the data disk is not mounted
   (`findmnt`). (e) It never creates a host key while
   `/var/lib/cloudfield.before-restore/ssh/host_ed25519_key` or
   `/var/lib/cloudfield/.before-restore/ssh/host_ed25519_key` exists: it
   refuses and names the copy-back line of the restore steps. As built
   (#2203, the owner's liaison on 2026-12-05), (a) and (e) print no
   command: each refusal lists what `data-dir`, the other name and each
   set-aside directory hold and points to "Data under the other name or
   set aside" in `docs/install.md`, because a printed line was wrong for
   some layouts. That section explains the refusals and gives only the
   two blocks a harness case runs; recovery walkthroughs for the other
   layouts are split into their own docs pull request (#2208). Each guard
   stops a start that would otherwise make a new database or host key,
   which every member's client sees as a host key change. Existing hosts
   change nothing. The part of PR 1 that makes the missing old names on a
   host that has only the new ones is not merged before SH-1R (aether.db,
   below) has merged: a `v0.10.0` updater's rollback would otherwise rename
   its snapshot over the `aether.db` link, and the server would start on the
   failed migration. `cloudfield.slice` for new containers and the
   `cloudfield-omp` lookup moved out of PR 1 to the row for the host-move
   cases that need a real machine: no container harness case can show them
   (a session container needs the session image and Sysbox, omp's brokers
   `/dev/kvm`).
2. R1, PR 2: fresh installs write `/var/lib/cloudfield` and make no
   `/var/lib/aether`; an install with `--version` older than R1 keeps
   today's layout. Not merged before SH-1R (aether.db, below) has merged:
   a `v0.10.0` updater's rollback would otherwise rename its snapshot over
   the `aether.db` link, and the server would start on the failed migration.
3. R2, PR 3: `migrate-names` refuses unless root. It stops `aether-server`
   first; refuses, before anything moves, when the data directory lacks
   one of `ssh/`, `edge/`, `push/`, `slack/` that a set-aside directory
   (`/var/lib/cloudfield.before-restore`, `/var/lib/cloudfield/.before-restore`)
   holds, naming the copy-back line of the restore steps; then takes `server-update/update.lock` (making the directory if a
   restored backup lacks it) and holds it until it exits, then refuses if
   `swap.json` is open (not absent, `applied` or `rolled_back`,
   `trial.go:38-41`): an update the server began before the stop is left
   staged, and the command says to start the server so its trial commits,
   then run it again. Checking before the stop would race the server's own
   update (`internal/serverupdate/apply.go:145-157`). It then opens the
   database with `store.Open`, which applies any pending schema step as a
   server start does (`internal/store/sqlite.go:50-72`), so a database
   restored from an older release reaches PR 1's schema before anything
   moves; runs `PRAGMA wal_checkpoint(TRUNCATE)` and requires no
   `aether.db-wal`; removes
   a self-referencing link left at a new name; for each pair makes the new
   name a link and swaps the two with `renameat2(RENAME_EXCHANGE)` (as
   `internal/harness/package_exchange_linux.go:12` does); rewrites the prefix
   `/var/lib/aether/` to `/var/lib/cloudfield/` in the stored paths the server
   owns: `runs.worktree`, `run_repos.worktree`, `member_merges.archive_path`
   in one transaction, every `vm/<key>/vm.json` except its `resumed` keys
   (they must equal the paths in Cloud Hypervisor's `snapshot/config.json`,
   `save.go:320-326`, or a wake drops the saved state), every
   `vm/<key>/launch.json` (`Reveal` keys, `Shares` and `Home` sources,
   `Args`; both by atomic replace, as `writeFileAtomic` does) and every
   absolute `objects/info/alternates`. It leaves the `vsock.sock_<port>`
   link targets, qcow2 backing-file names and `snapshot/config.json` naming
   `/var/lib/aether/...`: they are opened through the `/var/lib/aether`
   link, which lies outside the unit's tmpfs, into binds that now carry the
   new names (not run; What we do not know). It renames `aether-server.prev` and
   `aether.prev` to `cloudfield-server.prev` and `cloudfield.prev` when
   present; writes the new unit and slice; rewrites `data-dir` only if it
   reads `/var/lib/aether`; renames `aether-omp`; adds the new enable link
   before removing the old; `systemctl daemon-reload`; starts
   `cloudfield-server`. `--undo` reverses each step, the prefix rewrite
   included. Not merged before SH-1R (aether.db, below) has merged: a
   `v0.10.0` updater's rollback would otherwise rename its snapshot over the
   `aether.db` link, and the server would start on the failed migration.
4. A moved host never writes the old name again; the link is read forever.
   After the rewrite only Docker's recorded bind sources of containers made
   before the move depend on it.

**On a live server.** An update moves nothing. The command stops the server
once, like an update: containers and VMs keep running; attached terminals,
dashboard streams and member `ssh` connections end and reconnect. A session from
before sees nothing change inside; a sleeping container wakes from its recorded
`/var/lib/aether/...` sources through the link (`docker inspect` keeps showing
them). A running VM keeps the mounts its unit made; its monitor read
`launch.json` at start (`monitor_linux.go:39`), so the rewrite reaches it
only at its next wake or boot. A VM saved before the move, or saved by the
new server later, is restored from its rewritten `launch.json`, so its unit
binds only `/var/lib/cloudfield/...`; whether the paths Cloud Hypervisor
saved resolve through the link is not run (What we do not know). How long
the server is down: not measured.

**Downgrade and trial rollback.** A rollback after the move lands on a release
with PR 1. A downgrade to `v0.10.0` or older is refused by `preflight`, and a
binary put back by hand refuses the database. The command holds the update
lock and refuses an open swap record, so neither a rollback nor an update
meets a half-moved host.

**Half-finished.** Each exchange is one syscall; between them both layouts
work, and a power cut between making a link and its exchange leaves a
self-referencing link at the new name, which PR 1 reads as absent and a rerun
removes. The prefix rewrite changes only paths that still start with the old
prefix, so a rerun is safe. Finish: `sudo cloudfield-server migrate-names`
again. Undo: `sudo cloudfield-server migrate-names --undo`.

**By hand.** The command, after R2. If `/var/lib/aether` is a mount point
(`findmnt -n /var/lib/aether`; `docs/install.md:184-188` mounts one with a
bare `mount` and no fstab line), it moves nothing and prints steps built from
what it found, to run one line at a time, stopping at the first error (a
planned outage). It prints them only while `/var/lib/cloudfield` does not
exist; otherwise it names it and stops. `umount` comes right after the
stop. These steps assumed `umount` fails while a session container or VM,
which outlive the stop, holds a file there. A scratch run (`unshare -rm`,
trial case M1) showed the opposite: `umount` in the host's mount namespace
succeeded while a child namespace held a file through a bind mount; the
child kept reading the file and the host saw an empty mount point. So a
session holding files does not stop the steps. Trial cases M1 and M2
decide what follows: if sessions keep their files and see the disk at its
new path, the failure line below changes; if a container or VM loses its
files, the steps stop every session container and VM first, or
mount-point hosts get decision 2 (c). With an fstab line for
`/var/lib/aether`:

```sh
sudo systemctl stop aether-server
sudo umount /var/lib/aether
grep -q '[[:space:]]/var/lib/aether[[:space:]]' /etc/fstab
sudo sed -i.before-cloudfield 's#[[:space:]]/var/lib/aether[[:space:]]# /var/lib/cloudfield #' /etc/fstab
sudo mkdir /var/lib/cloudfield
sudo mount /var/lib/cloudfield
sudo rmdir /var/lib/aether
sudo ln -s cloudfield /var/lib/aether
sudo cloudfield-server migrate-names
```

The printed text then says, for a failure:

- `umount` failed: nothing changed; `sudo systemctl start aether-server`,
  and try again once the session containers and VMs that bind paths from
  the disk are stopped. (Whether live sessions ever make it fail: M1.)
- a line after `umount` failed: do not start the server until the undo
  block has run. Each line checks what is there, so the same block undoes a
  failure at any later line:

```sh
sudo cloudfield-server migrate-names --undo   # only if the migrate-names line ran
if [ -L /var/lib/aether ]; then sudo rm /var/lib/aether; fi
if findmnt -n /var/lib/cloudfield >/dev/null; then sudo umount /var/lib/cloudfield; fi
if [ -d /var/lib/cloudfield ]; then sudo rmdir /var/lib/cloudfield; fi
if [ -f /etc/fstab.before-cloudfield ]; then sudo mv /etc/fstab.before-cloudfield /etc/fstab; fi
sudo mkdir -p /var/lib/aether
sudo mount /var/lib/aether
sudo systemctl start aether-server
```

  `--undo` reverses only what the command did (files inside the data
  directory, unit, slice, user); the lines after it reverse the by-hand
  part. The block ends with `/var/lib/aether` the mount point and no
  `/var/lib/cloudfield`, which every start guard accepts. Files a start
  without the disk left under `/var/lib/aether` (the reason `rmdir` fails)
  are hidden by the mount again, as before the steps. Started too early,
  before the `mkdir` line, the server makes a new database and host key on
  the empty `/var/lib/aether`, as it does today when the mount is lost;
  from the `mkdir` line guard (d) refuses, after the `rmdir` line guard (a),
  and from the `ln` line the server runs on the disk through the link.

With no fstab line, the `grep` and `sed` lines are left out, the mount line
names the device `findmnt -n -o SOURCE /var/lib/aether` printed
(`sudo mount <device> /var/lib/cloudfield`), and the undo block's mount line
is `sudo mount <device> /var/lib/aether`; the printed text says to add an fstab line, as
the mount was already lost at every reboot. When a
`var-lib-aether.mount` unit holds the mount (`systemctl cat
var-lib-aether.mount`), the command prints no steps: the operator writes
`var-lib-cloudfield.mount` with `Where=/var/lib/cloudfield`, as the unit
name must match the path.

**What breaks.** `tar czf b.tgz /var/lib/aether`, `rsync -a /var/lib/aether dest`
and `restic backup /var/lib/aether` store the link, not the data, silently; the
link does not cover them. A backup of the documented list by its old paths
(`tar czf b.tgz /var/lib/aether/aether.db /var/lib/aether/repos ...`) stores
the `aether.db` link, not the database: the archive has no database, and
nothing says so (scratch run with GNU tar 1.35, trial case F2). Restoring a backup taken before the move with
`tar xzf b.tgz -C /` replaces the link with a real directory, so guard (d)
refuses to start; with `--keep-directory-symlink` it writes through the link
but replaces the `aether.db` link with the backup's file, so guard (b)
refuses. The restore steps (PR 5 docs; release note), on a moved host, for
an archive made as `tar czf b.tgz /var/lib/aether` before the move or `tar
czf b.tgz /var/lib/cloudfield` after it, whole or only the paths
`docs/install.md` lists (an archive of only the list goes through the
second block below, also on a plain directory). The documented list (`docs/install.md:1365-1372`)
leaves out `ssh/` (the host key every client pins), `edge/` (the edge
enrolment), `push/` (the push key) and `slack/` (the bot's tokens), which the
same page's table names (`:1350`) or the code keeps there
(`internal/server/server.go:748`, `internal/edge/agent/state.go:25`,
`internal/server/svc_push.go:29`, `internal/slack/tokens.go:22`); the
copy-back line carries each over from the directory set aside when the
archive lacks it, before anything starts. Where `findmnt -n
/var/lib/cloudfield` prints nothing, for a whole-directory archive:

```sh
sudo systemctl stop cloudfield-server
sudo mv /var/lib/cloudfield /var/lib/cloudfield.before-restore
sudo tar xzf b.tgz -C /
sudo sh -c 'for d in ssh edge push slack; do if [ -d /var/lib/cloudfield.before-restore/$d ] && [ ! -e /var/lib/aether/$d ]; then cp -a /var/lib/cloudfield.before-restore/$d /var/lib/aether/; fi; done'
sudo cloudfield-server migrate-names
```

A pre-move archive recreates `/var/lib/aether` as a real directory in place
of the now dangling link; a post-move archive recreates
`/var/lib/cloudfield` with its `aether.db` link, and `/var/lib/aether` still
points at it. Either way `/var/lib/aether/` is the restored tree, so the
copy-back line is the same. `migrate-names` then moves a pre-move tree as on
first run, brings its schema up to date and rewrites the old prefix it
brought back, or finds a post-move tree moved; it starts the server. Both
extractions were run with GNU tar 1.35 on a scratch tree (`/tmp`, not
kept); `migrate-names` itself is not built. These lines fail for an archive
of only the documented list: it has no member for `var/lib/aether` itself,
so `tar` will not create the directory over the dangling link, exits 2 with
`var/lib/aether: Cannot mkdir: File exists` (GNU tar 1.35; GNU tar 1.34, in
Ubuntu 22.04 and Debian 12, prints instead `Cannot open: No such file or
directory` for each file member and `Cannot mkdir: No such file or
directory` for each directory member; PR 4 case `restore-archive/list-by-whole-directory-steps`),
restores nothing, and every
copy-back `cp` fails (scratch run, trial case F2). Such an archive goes
through the next block, which restored it on a plain directory in the same
scratch run; F2 confirms both on a real server.

Where `/var/lib/cloudfield` is a mount point, `mv` cannot move it, and a
pre-move archive extracted at `/` would replace the `/var/lib/aether` link
with a directory on the root disk. The contents go aside on the same disk
and the archive is extracted into the mount, whichever name its members
carry. The same block restores an archive of only the documented list on a
plain directory:

```sh
sudo systemctl stop cloudfield-server
sudo mkdir /var/lib/cloudfield/.before-restore
sudo find /var/lib/cloudfield -mindepth 1 -maxdepth 1 ! -name .before-restore ! -name lost+found -exec mv -t /var/lib/cloudfield/.before-restore {} +
sudo tar xzf b.tgz -C /var/lib/cloudfield --strip-components=3
sudo sh -c 'for d in ssh edge push slack; do if [ -d /var/lib/cloudfield/.before-restore/$d ] && [ ! -e /var/lib/cloudfield/$d ]; then cp -a /var/lib/cloudfield/.before-restore/$d /var/lib/cloudfield/; fi; done'
sudo cloudfield-server migrate-names
```

`--strip-components=3` drops `var/lib/aether/` or `var/lib/cloudfield/`.
The copy-back runs whole under `sudo sh -c`, tests included: the data
directory is root's with mode 0700 (`StateDirectoryMode=0700`,
`packaging/systemd/aether-server.service`), so from an unprivileged shell
every `[ -d ... ]` is false and the loop would skip each copy, silently.
The harness runs both blocks from a sudoer's non-root shell.
After a pre-move archive the mount holds a regular `aether.db` under the
`/var/lib/aether` link; `migrate-names` finds the directory pair done,
exchanges the database pair and rewrites the old prefix. The disk needs room
for the backup beside the set-aside data. The lines up to the copy-back
were run on a scratch tree with a plain directory in place of the mount
(`/tmp/nuh/fix3/restoretest.sh`, not kept).

The set-aside directory keeps the rest of the live data (other
directories the documented list leaves out, such as `invites/`,
`assistant/`, `evidence/` and `connector/`, come back as the archive has
them, or not at all; a restore over the live directory today keeps the live
ones) until the operator deletes it; inside the mount it is also in the
next whole-directory backup until then. Whether any of those must match the
live state rather than the restored database: not known; found by PR 4's
restore cases, which compare a server restored by these steps with one
restored over the live directory on `v0.10.0`. If the steps are skipped and
the server is started on a restored tree with no host key, guard (e)
refuses while a set-aside directory holds one; with none set aside it makes
a new key, as today. When guard (b) has
already refused after a `--keep-directory-symlink` restore, the restored
files are in place but the database is in `aether.db`: `sudo mv
/var/lib/cloudfield/cloudfield.db /var/lib/cloudfield/cloudfield.db.before-restore`
(and its `-wal` and `-shm`, if present), then `sudo cloudfield-server
migrate-names`. Deleting `aether.db` to get the server running discards the
backup. The uninstall block (`docs/install.md:1414-1416`) removes only the links on a
moved host (`rm -rf` of a link removes the link, and the `readlink` test no
longer matches), leaving the database and member homes; PR 5 rewrites it for
both layouts. `sqlite3` and `du` one-liners work. AppArmor or SELinux path
rules: not known.

**Tests.** Existing: `TestIntegrationRestartWork`,
`TestIntegrationRestartAcceptance` (`CLOUDFIELD_RESTART_FULL=1`, today
`AETHER_RESTART_FULL`), `TestIntegrationUpgradeFromReleaseMidTurn`
(`CLOUDFIELD_UPGRADE_FROM`, today `AETHER_UPGRADE_FROM`, `docs/testing.md:422-433`),
`internal/serverupdate` (`trial_test.go`, `preflight_test.go`, `links_test.go`).
None runs a real systemd; only `cmd/aether-server/links_test.go` sets
`INVOCATION_ID`. PR 4 adds, from `v0.10.0`'s real binary and the data directory
it made: the restart acceptance probes across update, `migrate-names`, wake of a
pre-move session and `SIGKILL`; the command killed after each step, rerun,
`--undo`, rerun; rows under both prefixes; a VM saved before the move and
woken after it from its snapshot, one running at the move and saved and
woken after it, and one cold-started (each unit's `systemctl show -p
BindPaths` names no `/var/lib/aether`, the guest's processes and memory
survive the wake, its disks and home are visible); a mount-point data
directory with an fstab line, without one, and with a `.mount` unit, each
with `umount` run while sessions hold files on the disk (what the sessions
see after it, trial case M1), and a failure
injected at each later by-hand line, files left under `/var/lib/aether` by
a start without the disk included, each followed by the undo block (the
server starts on the disk, same host key; started before the undo, it
refuses); a pre-move backup restored
with plain `tar x` and with `--keep-directory-symlink` (the server refuses
with guard (d) and (b), naming the fix), and each, and a post-move backup,
taken through the restore steps, on a plain directory and on a mount point,
from a whole-directory archive and from one of only the documented list
(the server starts on the backup's database, same host key, edge
enrolment and push key, stored paths under the new prefix; started without
the copy-back line, guard (e) refuses); a pre-move archive extracted at `/`
on a mount-point host (guard (d) names the root-disk case); a pre-move
backup from `v0.10.0` (`migrate-names` applies the schema steps); an update staged just before the command (it
refuses after the stop); a self-referencing link at the new name. PR 3
injects a fault between every step.

**Cost and risk.** 5 PRs (1, 2, 4 in R1; 3, 5 in R2). **High**: data moves on
hosts with people on them, and backup jobs, restore habits and mount setups
must follow. Each of three review rounds found new failures in these steps;
they are not settled until PR 4's harness has run them ("Two migrations
that need a trial", first page).

Found on the way, same on `main` at `204dfacdd`, for an issue rather than
this plan: the backup list in `docs/install.md:1365-1372` leaves out `ssh/`,
`edge/` and `push/`, which the table above it (`:1350`) says clients pin,
the edge knows the server by, and every device needs; and `slack/`, which
neither names. A server recovered from that list on a new disk gets a new
host key.

**Moves with.** The next six rows; the CLI's `cloudfield init` default (client).
Owner decision 2: (a) operator runs the command, pick; (b) the server moves
itself after a committed update; (c) fresh installs only.

**Release note.** "New servers keep data in `/var/lib/cloudfield`; `sudo
cloudfield-server migrate-names` moves an existing one and leaves
`/var/lib/aether` as a link. Point backups at `/var/lib/cloudfield/` first.
On a moved server, restore any backup with the steps in `docs/install.md`
(set the data directory aside, extract, copy back `ssh/`, `edge/`, `push/`
and `slack/` if the backup lacks them, run `sudo cloudfield-server
migrate-names`); a data disk mounted at `/var/lib/cloudfield` has its own
steps there. Extracting over `/var/lib/aether` as before makes the server
refuse to start."

### aether.db (+ -wal, -shm, .pre-update) -> cloudfield.db

**Readers.** The store (`StorePath`, `internal/server/server.go:739`);
`internal/disk/disk.go:260` (by name); `restoreDatabase`, which removes
`db+"-wal"`/`-shm` and renames the snapshot onto the path in `swap.json`, never
`snapshotPath` (`trial.go:185-209`); `snapshotPath` `aether.db.pre-update`
(`trial.go:76`); people's `sqlite3` lines (`docs/failure-handling.md:653,661`)
and the manual rollback (`docs/install.md:936-941`).

**Steps.** R1, PR 1: the store opens whichever name is the real file; the swap
record stores the resolved path; the snapshot is `cloudfield.db.pre-update` and
both snapshot names are removed before a swap (today only its own,
`internal/serverupdate/apply.go:372-375`, so an old 9 GB snapshot would stay).
R1, PR 2: fresh installs create `cloudfield.db`. R2, PR 3: exchanged after the
checkpoint; `aether.db` a link, read forever.

**On a live server.** Moves only with the server stopped and the WAL empty.

**Downgrade and trial rollback.** A PR-1 record names the real file, so any
binary's restore renames onto it and removes the right `-wal`. A record from a
`v0.10.0` update names `aether.db` by name, which on a host with the new layout
is a link. SH-1R (R1, with PR 1): the rollback, and the manual rollback in
`docs/install.md`, resolve that link and restore onto the file it reaches,
removing the `-wal` and `-shm` of both names; a link to nothing or to itself
fails with its error. Harness case `tree-rollback-old-record-through-link`.

**Half-finished.** One exchange. Running the old manual rollback after the move
replaces the link with a file; the two-files guard refuses to start. `--undo`.

**By hand.** Nothing. **What breaks.** Tools watching `aether.db-wal` by name
(replicators) see nothing after the move: opened through the link, SQLite
writes `cloudfield.db-wal` beside the real file (run in review 03); each tool
must name the new file. The manual rollback text (PR 5).

**Tests.** PR 1: open through the link, crash before checkpoint, check the other
name sees every row and the WAL is `cloudfield.db-wal`. PR 4: a failing trial after the move restores
`cloudfield.db.pre-update`; `closeByHand` with the old binary put back.

**Cost and risk.** 0 extra (PRs 1, 3, 5). **High**: data.

**Moves with.** Data directory. Owner decision 3: (a) `cloudfield.db`, pick;
(b) keep `aether.db` in `/var/lib/cloudfield`, zero risk, still in every `ls`.

**Release note.** "The database is `cloudfield.db`; `aether.db` stays as a link."

### /etc/aether/server.conf, aether-server.env -> /etc/cloudfield/, cloudfield-server.env

**Readers.** `serve`, `config`, `install` (`DefaultConfigPath`,
`internal/serversetup/config.go:21`); systemd (`EnvironmentFile=-`, `unit.go:80`);
every binary gets the path from `--config` in `ExecStart` (`unit.go:75`); the
`edge-url is empty in ...` error prints it (`cmd/aether-server/edge.go:125`);
configuration management.

**Steps.** R1, PR 1: look for `/etc/cloudfield/server.conf`, else the old path.
R1, PR 2: fresh installs write `/etc/cloudfield/` and the header
`# Options for the cloudfield-server service.` (today `config.go:145`). R2, PR 3:
exchange `/etc/aether` with `/etc/cloudfield`, then the env file when present.
Links read forever. An existing header changes at the next `config set`,
which rewrites the whole file with `Render`'s header, as it does today
(`cmd/aether-server/config.go:113`, `internal/serversetup/install.go:59-66`).

**On a live server.** Read once at the restart. **Downgrade and trial
rollback.** The unit is never rolled back: an old binary gets
`--config /etc/cloudfield/server.conf`; systemd reads the env file for any.

**Half-finished.** Two exchanges; rerun or `--undo`. **By hand.** Nothing; the
command renames the env file and never reads it (it holds API keys).

**What breaks.** Templates writing the old path land in the real file. A tool
that requires `/etc/aether` to be a directory: not known.

**Tests.** PR 4: move with the env file present and absent.

**Cost and risk.** 0 extra. **Medium**: a move with a link.

**Moves with.** Unit text, data directory.

**Release note.** "Options live in `/etc/cloudfield/server.conf`; `/etc/aether`
stays as a link."

### aether-server.service, journalctl -u aether-server -> cloudfield-server.service

**Readers.** Every released server: `systemctl restart aether-server`
(`internal/serverupdate/host.go:129`), `systemctl show aether-server`
(`host.go:101`); `serverunit.Name`/`Alias` (`internal/serverunit/serverunit.go:14,20`)
and `RestartName` (`serverunit.go:33-38`); `UnitOutdated`, byte for byte against
`defaultUnit` (`unit.go:43,116-118`, called at `cmd/aether-server/main.go:629`);
drop-ins in `aether-server.service.d/` (`docs/install.md:1271`); journal
shippers (no `SyslogIdentifier=`, so the identifier is the executable name),
node_exporter, runbooks.

**Steps.** R1, PR 1: `UnitOutdated` and `SliceOutdated` compare against the text
of the host's layout, today's on an unmoved host (else R1 warns on every
existing host, `main.go:625-664`); `LinkUnit` makes whichever name is missing.
R1, PR 2: fresh installs get real `cloudfield-server.service`
(`Description=Cloudfield server`, `Documentation=` at `3xDevOps/cloudfield`,
`ExecStart=/usr/local/bin/cloudfield-server ...`,
`EnvironmentFile=-/etc/cloudfield/cloudfield-server.env`,
`StateDirectory=cloudfield`), `aether-server.service` the alias. R2, PR 3: the
command exchanges the files and the enable links. The old text is never edited;
the alias stays forever.

**On a live server.** One stop and start. What systemd reports between
`daemon-reload` and the restart: not known; the command restarts anyway.

**Downgrade and trial rollback.** systemd answers `aether-server` through the
alias as it answers `cloudfield-server` today (`docs/install.md:46`). An old
`LinkUnit` leaves a regular `cloudfield-server.service` alone (`ErrNameTaken`,
`internal/selfupdate/links.go:100-110`). An old `install` run by hand writes old
text through the link (`internal/serversetup/install.go:35`); PR 4 checks the
unit still starts.

**Half-finished.** One exchange; the new enable link comes before the old one
goes, so a boot finds one. Rerun or `--undo`. **By hand.** Nothing.

**What breaks.** Filters on `_SYSTEMD_UNIT=aether-server.service` or
`SYSLOG_IDENTIFIER=aether-server` stop receiving lines, silently;
`journalctl -u aether-server` shows the time before the move. `systemctl enable
aether-server` is refused as an alias, loudly. Unit monitors see the old unit
gone. Drop-ins under the alias: systemd 249, 252 and 255 read a drop-in
left in `aether-server.service.d/` after the exchange when its file name
differs from every file in `cloudfield-server.service.d/`, and read one
through a link at the old directory name (PR 4 case
`layout-h/dropin-own-name`, layout H); a file of the same name in both
directories is read only from the real name's (trial S3, both layouts; PR 4
case `dropin-under-alias`, the installed layout). So the command need not
move `aether-server.service.d/`, but before the exchange it refuses a file
name both directories hold and names both paths: until the exchange the
old directory's file is the one read, after it the new one's would be,
silently (named case `dropin-same-name-refused`, to be added with SH-3). A file the operator
writes into `cloudfield-server.service.d/` after the move under a name the
old directory also holds hides the old one. That an operator's drop-ins under the old name keep
applying rests on systemd listing their paths (`DropInPaths`), and, for an
`Environment=` line in a file of its own name, on the running server
getting it (PR 4 case `layout-h/dropin-setting-takes-effect`, 249, 252,
255); whether other settings reach the running process: not tested.

**Tests.** PR 4: restart by both names, a drop-in under each, `journalctl -u
cloudfield-server` after the move, an old `install` after it.

**Cost and risk.** 0 extra. **Medium**: log shippers and monitors must follow.

**Moves with.** Real binaries (`ExecStart`), `/etc`, data directory.

**Release note.** "The service is `cloudfield-server.service`;
`aether-server.service` stays as an alias. Use `journalctl -u cloudfield-server`
and change journal filters that name `aether-server`."

### aether.slice -> cloudfield.slice

**Readers.** `SessionSlice` (`internal/runtime/docker_cgroup.go:15`) and the
cgroupfs parent `/aether` (`docker_cgroup.go:40`); Docker, which records the
parent per container; VM units `--slice=` (`internal/runtime/vm/unit.go:39`) and
VM cgroup paths (`freeze.go:40`, `stats.go:145`, `save.go:169`); `SliceOutdated`
(`unit.go:103-111,120-133`); `systemctl edit aether.slice` (`docs/install.md:652`);
cAdvisor, node_exporter.

**Steps.** A slice is its cgroup directory and Docker fixes it at create, so this
is a second slice, not an alias. R1, PR 1: new containers and VMs use
`cloudfield.slice` when its unit file exists, else `aether.slice`; VM paths come
from each unit's `ControlGroup`, which also answers the sessions design's
freeze-path point. R1, PR 2: fresh installs have only `cloudfield.slice`. R2,
PR 3: the command adds `cloudfield.slice` and copies `aether.slice.d/*.conf`,
naming each file. `aether.slice` stays while any container (running or stopped)
or VM unit names it.

**On a live server.** Old sessions stay in `aether.slice`, and a sleeping one
wakes there; new sessions go to `cloudfield.slice`. While both hold sessions,
each at `CPUWeight=50` (`unit.go:109`), sessions together weigh 100 against
`system.slice`'s 100 instead of 50: under contention the server's share drops
from 2/5 to 1/3 until the old sessions end.

**Downgrade and trial rollback.** Any binary reaching a moved host has PR 1. One
without it (hand downgrade, refused by schema) could not freeze, save or measure
VMs in `cloudfield.slice`; what it does then: not traced.

**Half-finished.** The file is written before anything uses it; rerun. **By
hand.** Nothing. **What breaks.** A drop-in written later to `aether.slice.d/`
reaches only old sessions; dashboards by slice split in two.

**Tests.** PR 4: a container and a VM made before the move; freeze and stats of
both after.

**Cost and risk.** 0 extra. **Medium**.

**Moves with.** Unit text; VM units (sessions). Owner decision 4: (a) rename
with the move, pick; (b) keep `aether.slice`, met in `systemd-cgls` and
`systemctl edit`.

**Release note.** "New sessions run in `cloudfield.slice`; older ones stay in
`aether.slice` until recreated."

### Real files /usr/local/bin/aether-server, aether -> cloudfield-server, cloudfield

**Readers.** Stable updaters resolve themselves and the companion: `Beside` is
`filepath.EvalSymlinks` (`internal/selfupdate/links.go:29-32`), `UpdateBinaries`
resolves `self` (`internal/selfupdate/update.go:154`), the server swap uses both
(`internal/serverupdate/apply.go:364,384`), `cloudfield-server update` resolves
`ExecStart` (`cmd/aether-server/update.go:97`). Before `v0.8.7-beta.15` the
companion was joined by name (`git show v0.8.7-beta.14:internal/selfupdate/update.go`,
line 183). Writers by name: `scripts/install.sh:711` (`mv -f`),
`scripts/deploy.sh` (`install(1)` unlinks, `:90-93`), the manual rollback,
operators' deploy tooling. `ExecStart` (`unit.go:75`), `.prev` (`trial.go:77`).

**Steps.** R1, PR 1: `Link` makes whichever name is missing. R1, PR 2: fresh
installs get real `cloudfield-server` and `cloudfield`; `install.sh` and
`deploy.sh` resolve links before writing; where `cloudfield-server` is a regular
file, `cloudfield update` and `install.sh` refuse a release older than R1. R2,
PR 3: the command exchanges each pair. `aether-server` and `aether` stay links
forever.

**On a live server.** Updates replace the real files; `.prev` takes the real
name (`cloudfield-server.prev`). `keepPrevious` leaves `<path>.prev` after
every update and `Commit` never removes it (`trial.go:102-116`, `:396-421`),
so a moved host still holds `aether-server.prev` and `aether.prev` from its
last update before the move; `migrate-names` renames them to the new names.

**Downgrade and trial rollback.** `restorePrevious` renames `<real>.prev` back
(`trial.go:141-149`); the alias restart runs it. Older binaries are kept off by
the schema step and PR 2's refusal.

**Half-finished.** One exchange per pair; between them both layouts work.

**By hand.** Nothing. The new manual rollback line is
`sudo mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/cloudfield-server`.
The old block (`docs/install.md:936-941`) after the move: its stop works
through the alias; its `mv aether-server.prev aether-server` finds no file,
because the command renamed it, and fails there, before it can replace a link
with an old binary.

**What breaks.** A tool copying onto `/usr/local/bin/aether-server` replaces the
link with a file and the unit keeps the previous build; the alias does not cover
it. A process started through a link takes the link's name, so what follows
holds once `ExecStart` names `cloudfield-server` (PR 2, PR 3); a host whose
unit still runs `aether-server` keeps that name. Process monitors matching
`aether-server` stop matching, and so do monitors
that switch to `cloudfield-server` by process name: the kernel keeps 15 bytes
of it, so `top`, `ps -e`, `ps -o comm=`, `/proc/<pid>/comm` and the journal's
`_COMM` show `cloudfield-serv`, and `pgrep cloudfield-server` matches nothing
and warns (run in review 01). Match with `pgrep -f cloudfield-server` or on
the unit. `cloudfield-internal` (19 bytes) inside sessions is cut the same
way.

**Tests.** PR 4: update, trial rollback, `--version` downgrade to a PR-1
release, `scripts/install.sh --version` over a moved host,
`scripts/deploy-test.sh` against it, `ps -o args=` shows
`/usr/local/bin/cloudfield-server` and `ps -o comm=` shows `cloudfield-serv`;
the old manual rollback after the move stops at its `mv` line and leaves the
links in place.

**Cost and risk.** 0 extra. **High**: other people's deploy tooling must follow.

**Moves with.** `ExecStart`, the laptop's real file (client). Owner decision 5:
(a) move the real files, pick; (b) only point `ExecStart` at the link, low risk,
`ls -l` still shows `aether-server` as the file.

**Release note.** "The binaries are `cloudfield-server` and `cloudfield`;
`aether-server` and `aether` stay as links. Deploy scripts must copy onto
`cloudfield-server`. `top` shows the server as `cloudfield-serv`; match it with
`pgrep -f cloudfield-server`."

### aether-omp -> cloudfield-omp

**Readers.** `OMPBrokerUser` (`internal/serversetup/omp.go:31`), `useradd` at
start with the VM runtime (`omp.go:38`, `internal/server/server.go:367`); brokers'
ID-mapped binds use its UID (`server.go:371-375`); `ps` USER column; docs
(`docs/install.md:150`, `docs/harnesses.md:824`, `docs/security.md:413`);
operators' sudoers or audit rules (none documented).

**Steps.** R1, PR 1: look up `cloudfield-omp`, else `aether-omp`. R1, PR 2:
fresh installs create `cloudfield-omp`. R2, PR 3: rename user and group only
when `pgrep -u aether-omp` finds nothing (`usermod -l` refuses a busy user; its
message is in `/usr/sbin/usermod`, not run); otherwise skip and print the
commands. UID and GID are kept; the old name is not.

**On a live server.** Broker units keep running when the server stops, so on a
busy VM host the step usually skips.

**Downgrade and trial rollback.** Refused by schema. By hand, an old binary
would add a second `aether-omp` with a new UID; brokers then: not verified.

**Half-finished.** `usermod` then `groupmod`; rerun does the missing one.

**By hand.** When skipped, once no broker runs:
`sudo usermod -l cloudfield-omp aether-omp`, then
`sudo groupmod -n cloudfield-omp aether-omp`.

**What breaks.** Rules naming `aether-omp`; not covered. **Tests.** PR 4: VM host
with and without a running broker. **Cost and risk.** 0 extra. **Low**.
**Moves with.** Broker units (sessions).

**Release note.** "omp's auth brokers run as `cloudfield-omp`."

### User=aether, --operator=aether, 90-aether-inotify.conf (text)

Fix copy. `User=aether` and `tailscale set --operator=aether` are comments in
`defaultUnit` (`unit.go:66-68`), compared byte for byte, so they change only in
the new `cloudfield-server.service` text (PR 2, R1). `docs/slack.md:62-63` and
`docs/failure-handling.md:1548` change in PR 5. **Readers:** none; nothing
creates the user, and `sysctl --system` reads any `*.conf`, so an existing file
or user keeps working. **On a live server, downgrade, half-finished, by hand,
what breaks, tests:** nothing. **Cost:** 0, **low**. **Release note:** none.

### Server AETHER_* variables -> CLOUDFIELD_*

**Readers.** `AETHER_BROWSER_IMAGE`, `AETHER_AGENT_DEFINITIONS`
(`cmd/aether-server/main.go:317,323`), `AETHER_NO_UPDATE_CHECK`
(`internal/serverupdate/check.go:102`, `cmd/aether-server/vm.go:158`), all
through `envname.Getenv`, which takes `CLOUDFIELD_X` when not empty
(`internal/envname/envname.go:23-34`), as at `v0.8.7`. Help names the old ones
(`main.go:322,324`); `docs/install.md:48` tells operators to keep old names in
the env file.

**Advice: alias and stop.** Both read forever; help and docs name `CLOUDFIELD_*`
(PR 6, R1). Rejected: refusing `AETHER_*`, which breaks every env file for no
gain. **On a live server, downgrade, half-finished, by hand:** nothing; a server
on `v0.8.7-beta.14` or older that rolls back ignores `CLOUDFIELD_` lines.
**What breaks:** nothing. **Tests:** existing `internal/envname` tests
(`readers_test.go`); none added. **Cost and risk:** 1 PR, **low**. **Moves
with:** nothing.

**Release note.** "The server reads `CLOUDFIELD_BROWSER_IMAGE`,
`CLOUDFIELD_AGENT_DEFINITIONS` and `CLOUDFIELD_NO_UPDATE_CHECK`; the `AETHER_`
names keep working."

### sysbox-mgr.service.d/aether.conf -> cloudfield.conf

**Readers.** systemd; `scripts/install-sysbox.sh` writes it (`:31`), compares
content (`:117`), removes it on purge (`:324`). **Steps.** R1, PR 7: the script
writes `cloudfield.conf` and removes `aether.conf` when its content is ours,
inside the `daemon-reload` it already runs (`:122`). **On a live server.** That
reload only. **Downgrade.** An older script writes `aether.conf` again beside it
with the same flags: harmless. **Half-finished.** Rerun
`sudo cloudfield-server sysbox install`. **By hand.** Nothing. **What breaks.** A
hand-edited `aether.conf` no longer matches ours, so it stays beside the new
file. **Tests.** `scripts/install-sysbox-test.sh` (`make test-scripts`): add the
rename and a hand-edited file. **Cost and risk.** 1 PR, **low**. **Moves with.**
Nothing. **Release note.** none.

### Stays: only programs read these

| Name | Why it stays | How a person would see it |
| --- | --- | --- |
| `<data>/runtime/bin/aether-server-<digest>` (`internal/scheduler/coordination.go:31`) | content-addressed copy, new each release, swept by prefix | `ls <data>/runtime/bin`, `docker inspect` a container's `Mounts` |
| `aether-sysbox-install` (`internal/sysbox/sysbox.go:79`) | exists only while `sysbox install` runs | `systemctl list-units` during that minute |
| paths in `runs.worktree`, `run_repos.worktree`, `member_merges.archive_path`, `vm/<key>/vm.json` and `launch.json` | `migrate-names` rewrites their `/var/lib/aether/` prefix while the server is stopped; until a host moves they need no change | `sudo sqlite3 -readonly /var/lib/cloudfield/cloudfield.db 'select worktree from runs limit 5'` |
| `scripts/deploy.sh` names | developer tool; its behaviour follows the move (PR 2) | run `scripts/deploy.sh` |
| `AETHER_FAKE_AGENT` | test harnesses only; `CLOUDFIELD_FAKE_AGENT` also read | `web/e2e/harness/server.ts` |

### Stays: would become a different thing

None in this group.

### Text that still says aether

Copy sweep, no migration. String literals naming `aether-server` in non-test
code (`git grep -n '"[^"]*aether-server[^"]*"'`): `cmd/aether-server` 52 (for
example `edge.go:125`, `main.go:236,502`, the `warnIfUnitOutdated` hints);
`internal/serversetup`, `serverupdate`, `sysbox`, `serverunit` 21;
`scripts/install.sh` 24 (with its `aether install:` prefix). Some are unit names
in `systemctl` calls, which stay; `restart` and `status` hints may say
`cloudfield-server` now (alias since `v0.8.7`), `enable` and `journalctl -u`
only on a moved host. `defaultUnit` and `defaultSlice` are excluded. Docs lines
that change with the move (PR 5, `docs/plans` excluded): `/var/lib/aether` 39,
`/etc/aether/` 25, `aether.db` 22, `systemctl`/`journalctl` on `aether-server`
77, `aether.slice` 16, `aether-omp` 4.

Owned by other sections: VM and broker units, taps, `aether_vm`,
`/usr/local/libexec/aether`, `/usr/local/lib/aether`, session variables, home
names, `/var/log/aether-dockerd.log` (sessions); installer variables (releases);
SSH banner and subsystems (edge); `aether.mirror.*`, `refs/aether/*` (git);
`AETHER_PACKAGED`, `AETHER_KEEP_OLD` (client).

### Not known

- systemd 249, 252, 255 with `StateDirectory=aether` when `/var/lib/aether` is a
  link; drop-ins under an alias; `journalctl -u` through an alias: answered
  by trial 01 and PR 4's harness on Ubuntu 22.04, Debian 12, Ubuntu 24.04
  (on layout H, drop-ins under the alias's directory are read unless the
  real name's directory holds a file of the same name; in the installed
  layout only the same-name case ran).
- Whether a VM saved before the move resumes after it. The move rewrites
  `vm.json` and `launch.json`, so no unit binds a path named through the
  link and systemd's ordering of such binds is not relied on; Cloud
  Hypervisor's `snapshot/config.json`, the qcow2 backing-file names and the
  `vsock.sock_<port>` link targets still name `/var/lib/aether/...` and are
  opened through the link inside the unit. Not run. The PR 4 harness saves a
  VM, moves, and wakes it from its snapshot on systemd 255 only: session VMs
  need Linux 6.8 or newer, which the stock kernels of the hosts with 249 and
  252 are not (not checked; the trial records `uname -r`). If that fails,
  PR 3 rewrites those three too.
- `usermod -l` on a busy user (message read from the binary, not run): PR 4 case
  with a running broker.
- Path checks beyond the two `filepath.Rel` ones: PR 4 rows under both prefixes,
  and a read of every use of `Worktree` and `archive_path`.
- What a binary without PR 1 does with a VM in `cloudfield.slice`: read the error
  paths of `internal/runtime/vm/freeze.go` and `save.go`.
- How long `migrate-names` keeps the server down: time it in PR 4.
- Whether `mount --move` avoids the outage for a mounted data directory: not
  tried; nothing relies on it.

## The laptop (CLI and sync daemon)

Today a member's laptop holds a real file `aether` (Windows: `aether.exe` in
`%LOCALAPPDATA%\Programs\Aether`), settings in `~/.config/aether`, ssh hosts
`<session-id>.aether` from `~/.ssh/aether_config`, and a sync daemon named
`aether-daemon`. After full B each of these says `cloudfield`; every old name
keeps working as a link, an alias or a second name that is read.

A server update restarts nothing on a laptop. Three things cross over: the
dashboard a server serves (it can show a name an older CLI does not know), the
refusal a server sends an old client, and the member-home import, which skips
the profile ignore file by name
(`internal/memberhome/config.go:305,619,1042`). A CLI update swaps whole
binaries (`internal/selfupdate/update.go:136-149`); each migration below runs
at a later start of the new CLI, can be repeated, and leaves every in-between
state working. A laptop is downgraded only by hand (`cloudfield update
--version <tag>`); the server's trial rollback never touches it. **Client
upgrade test** (new, named in each Tests line): download a released CLI the
way `TestIntegrationUpgradeFromReleaseMidTurn` downloads a server for
`CLOUDFIELD_UPGRADE_FROM` (today `AETHER_UPGRADE_FROM`,
`internal/server/upgrade_release_integration_test.go:24`), run it on a copy of
that release's real config directory and ssh files, update to the build under
test through a fake release, assert the layout, then `update --version` back
and forward; a second case replaces the binary the way `install.sh` does
(`mv -f`, no `update` run) and asserts the layout after the first command the
new CLI runs. The restart acceptance suite (`CLOUDFIELD_RESTART_FULL`, today
`AETHER_RESTART_FULL`, `internal/server/restart_integration_test.go`) restarts
the server; no name here lives there, so it gains no case from this group.

### Real file `aether` on Linux and macOS, and the path written into ssh config, `core.sshCommand` and the daemon unit -> `cloudfield`

**Not the design: superseded by the trial.** Steps 2 and 3 below, and the
Half-finished, By hand and swap Tests text that follow from them, are kept
as the record of the design that failed merge-gate rounds 2 and 3. CLI-2 and
CLI-3 wait for trial 03 and are rewritten from its result (see [The CLI swap
waits for a trial](#the-cli-swap-waits-for-a-trial)). Step 1 (CLI-1) stands.

**`cfd`.** CFD-1 makes `cfd` a link to `aether`, so no swap step repoints it:
`cfd -> aether -> cloudfield` runs the real file at every step (trial 03,
case T11).

**Readers.** The person: `ls -l`, `which -a`, `ps`, the macOS dialog
"Cloudfield wants to replace %s with aether %s"
(`internal/selfupdate/update.go:246`). Persisted paths: `ProxyCommand` in
`~/.ssh/aether_config` (`internal/cli/runssh.go:128`), `core.sshCommand` in
edge-linked clones (`internal/cli/edgessh.go:83-88`), the daemon unit from
`os.Executable()` (`internal/localops/daemon.go:27`). `selfPath` prefers the
PATH entry `aether` (`edgessh.go:95-104`); `aetherEdgeSSH` knows only `aether`
and `aether.exe` (`internal/localops/link.go:260-271`); desktop apps look up
`aether` (`desktop/main.js:83,127`). Every released updater resolves its own
path first (`update.go:154`; `:153` at `v0.8.7-beta.14`) and a client-only
host has no companion, so an old updater writes the real file it started from.
`Link` makes the `cloudfield` link from `v0.8.7-beta.15` (`links.go:22`),
when that binary updates itself, and `install.sh` from `v0.9.0-beta.3`; a
client carried past `v0.8.7-beta.15` by an older updater, or installed by
an older `install.sh`, has none until then.
**Steps.** 1 (R1): `selfPath` tries `cloudfield`, then `aether`; the daemon
unit uses it; `aetherEdgeSSH` also accepts `cloudfield`, `cloudfield.exe`. New
values name `cloudfield`; old values keep working and are rewritten when
`ssh-config`, `link --repo` or `daemon install` runs again. 2 (R1): where no
`aether-server` sits beside the CLI, and `cloudfield` is absent, the link
to `aether` that `Link` makes, or a hard link to `aether`'s own file (same
inode: a swap cut short), install and update make `cloudfield` the
real file and `aether` a relative link, by four renames that each leave both
names working: hard-link `aether` to `.cloudfield.swap-<random>`, rename it
over `cloudfield`, symlink `.aether.swap-<random>` -> `cloudfield`, rename it
over `aether`. Anything else at `cloudfield` is someone else's file, which
`v0.10.0` already leaves alone (`ErrNameTaken`, `links.go:92-109` at
`v0.10.0`): the swap does not run, both files stay as they are, and the CLI
says so once. 3 (R1, main): `scripts/install.sh` writes that layout, under
the same condition. The old
name is never dropped (decision 5). Server hosts swap only through
`migrate-names`, and the "refuse a release older than R1" rule is theirs, not
needed here.
**On a live server.** Nothing changes.
**Downgrade and trial rollback.** `update --version <older>` writes the older
bytes into the real `cloudfield`; `aether` still links to it. The older
release's own `update` resolves to `cloudfield`; its `Link` finds a regular
file there, returns `ErrNameTaken` and leaves it (`links.go:59,98-110` at
`v0.10.0`). An older `aetherEdgeSSH` prints "core.sshCommand is already ...;
aether left it unchanged" (`link.go:242`); the value works. No trial rollback.
**Half-finished.** After the second rename both names are hard links to one
file; the next start finishes, and `update` finishes a pending swap first. If
an older `install.sh` ran in that state (it replaces `aether`: `install.sh:711`
at `v0.10.0`) or an older updater did (it replaces the name it was started as,
which `os.Executable` reports for a hard link: `update.go:121,154`,
`selfupdate.go:190-193` at `v0.10.0`), the two names are regular files with
different inodes, which by layout cannot be told from someone else's
`cloudfield`, and either name may hold the newer release: the CLI changes
neither and says once that both exist and which one it runs; which to remove
is the person's call.
**By hand.** Nothing, unless the directory is root-owned; then, where step 2's
condition holds, the CLI prints once, with the absolute paths of the directory
it inspected (`install.sh --bin-dir` can put it anywhere; for
`/usr/local/bin`):
`sudo ln -f /usr/local/bin/aether /usr/local/bin/cloudfield && sudo ln -sfn cloudfield /usr/local/bin/aether`.
**What breaks.** Scripts calling `.../aether`: covered. Not covered: an
`install.sh` from an older tag, or the older docs' `install -m 0755
aether-linux-amd64 ~/.local/bin/aether`, replaces the link with a file (the
start check reports it). Security rules keyed on the path `.../aether`
(AppArmor, SELinux, EDR) stop matching: plausible, not verified.
**Tests.** `make test-scripts` (`scripts/install-test.sh`): new layout and a
rerun over the old; `internal/selfupdate` link tests per swap state,
including a same-inode `cloudfield` (finished) and two regular files with
different inodes (neither changed), and the printed `sudo` line for a
directory other than `/usr/local/bin`;
`internal/cli` `edgessh_test.go`, `runssh_test.go`, `internal/localops`
`daemon_test.go` for both paths; the client upgrade test. No workflow runs on
macOS (`grep -l macos .github/workflows/*.yml` finds none).
**Cost and risk.** 3 PRs, R1: (1) `selfPath`, daemon unit, recogniser; (2)
swap in the CLI updater; (3) `install.sh` layout; after trial 03, (3)
goes first and only makes the installers keep both layouts, and (2)'s swap
stays behind a default-off switch (see [The CLI swap waits for a
trial](#the-cli-swap-waits-for-a-trial)). Medium: moves the running
program, with a link as fallback.
**Moves with.** Server binaries (server-host); the Windows rows. **Release
note.** On Linux and macOS the program file is now `cloudfield`; `aether` is a
link to it and still works.

### Windows `aether.exe`, `aether.exe.old`, `OriginalFilename` -> `cloudfield.exe` beside it (alias and stop)

**Readers.** Task Manager; `docs/install.md:45` tells Windows users to type
`aether` for arguments with `&`, `%` or `^`, because `cloudfield.cmd`
(`internal/selfupdate/links.go:130-135`) passes through `cmd.exe`, and claim
and join links carry `&`. By path: older updaters, the Scheduled Task, the
desktop app (`desktop/main.js:79`), persisted ProxyCommand and
`core.sshCommand`.
**Why alias and stop.** A per-user install cannot make symlinks and older
releases' `Link` writes only `cloudfield.cmd`, so `aether.exe` must stay what
older programs run. Rejected: a real `cloudfield.exe` with `aether.exe` a
copy; an older updater started as `aether` replaces only `aether.exe`, and
`cloudfield.exe` silently stays newer. The cost of this advice: `aether.exe`
stays in Task Manager for good. Owner can overrule under decision 5.
**Steps.** R1: `cloudfield.exe` is an NTFS hard link to `aether.exe`, made by
`install.ps1`, by `Link` on every `cloudfield update`, and at start. Started
as `cloudfield.exe` with a sibling `aether.exe` that is not the same file,
`main` first runs that `aether.exe` with the same arguments and exits with its
status. The updater moves `cloudfield.exe` aside with `aether.exe` and relinks
after the commit; `RemoveOld` removes `cloudfield.exe.old*`. `cloudfield.cmd`
stays (PATHEXT runs `.exe` first). Where hard links fail (FAT, exFAT, some
network drives) only `cloudfield.cmd` exists, as today. Nothing stops being
read.
**On a live server.** Nothing. **Downgrade and trial rollback.** An older
updater swaps only `aether.exe`; `cloudfield.exe` forwards to it; the next new
updater relinks. **Half-finished.** One call: the link exists and is right, or
only the `.cmd` exists. **By hand.** Nothing.
**What breaks.** AppLocker, WDAC or Smart App Control path rules for
`aether.exe` do not cover `cloudfield.exe` (plausible, not verified); type
`aether` or add the rule.
**Tests.** `scripts/install-test.ps1`, `install-smoke.ps1`, `update-smoke.ps1`
(workflow `windows-install`, `docs/testing.md:1525-1569`). Add: same-file
check; an argument holding `&` and `%` arrives unchanged; after update from
`-PublishedCli` and a downgrade back, `cloudfield` forwards.
**Cost and risk.** 1 PR, R1. Medium: touches the Windows swap. **Moves with.**
Windows install folder. **Release note.** Windows: `cloudfield.exe` now sits
beside `aether.exe`, so links with `&` work when you type `cloudfield`.

### `%LOCALAPPDATA%\Programs\Aether` and its PATH entry -> `Programs\Cloudfield`

**Readers.** Explorer, the Environment Variables dialog. Defaults:
`scripts/install.ps1:1193`, the CLI's desktop lookup
(`internal/localops/desktop.go:619`), the desktop shell
(`desktop/main.js:79`). By path: the Scheduled Task, persisted ProxyCommand
and `core.sshCommand`, Start Menu shortcuts, the desktop app's recorded path.
**Steps.** 1 (R1): the CLI and desktop shell look in both directories. 2 (R2;
merges on `main` after R1 is stable, because `install.ps1` installs the newest
stable): `install.ps1` installs to `Programs\Cloudfield`. A rerun that finds
`Programs\Aether\aether.exe` and nothing running from it (it already refuses
otherwise, `install.ps1:743-785`) moves the directory, makes a junction
`Programs\Aether` -> `Programs\Cloudfield` (no administrator) and replaces the
PATH entry in `HKCU\Environment` (`Update-AetherPath`, `install.ps1:1015`).
The junction has no end date. `cloudfield update` never moves the directory; a
custom `-BinDir` is not moved (decision 12).
**On a live server.** Nothing. **Downgrade and trial rollback.** An older CLI
started through either path updates the file it started from; what
`filepath.EvalSymlinks` returns through a junction is not known and must be
tested.
**Half-finished.** Moved, no junction: old persisted paths fail until a rerun,
which makes the junction first. Move refused (file in use): nothing changed;
the script names the process.
**By hand.** If the junction could not be made:
`New-Item -ItemType Junction -Path "$env:LOCALAPPDATA\Programs\Aether" -Target "$env:LOCALAPPDATA\Programs\Cloudfield"`.
**What breaks.** Antivirus or AppLocker rules on `Programs\Aether` (plausible,
not verified); the junction does not cover rules on the resolved path.
**Tests.** `install-test.ps1`, `update-smoke.ps1`: rerun over the old layout
with the daemon task registered; check PATH, junction, task start, `gui
build`; the junction case in the client upgrade test on Windows.
**Cost and risk.** 2 PRs: R1 readers in CLI and desktop shell; R2
`install.ps1` move. Medium: moves the install, junction as fallback. **Moves
with.** `cloudfield.exe`; daemon task; Windows caches; desktop app. **Release
note.** Windows: the CLI now installs to `%LOCALAPPDATA%\Programs\Cloudfield`;
rerunning the installer moves an existing install and leaves the old path
working.

### CLI config directory `~/.config/aether` -> `~/.config/cloudfield`

Also `~/Library/Application Support/aether`, `%AppData%\aether`,
`$CLOUDFIELD_CONFIG_DIR/aether`; files `config.json`, `edge-device-key`,
`edge-tokens.json`, `edge.lock` (`internal/edge/client/store.go:24-33`),
`update.json`.

**Readers.** `cloudfield status` (`cmd/aether/status.go:105-109`),
`docs/install.md:763`, `docs/edge-retire.md:337-346`. `cli.Path` uses
`cloudfield` when a directory of that name exists
(`internal/cli/config.go:222-226`), from `v0.8.7`; older read only `aether`.
Nothing creates `cloudfield` today; an empty one makes the CLI say `not
linked` (`config.go:252`) and `no device key ... sign in with: aether login`
(`store.go:81`), and a sign-in then makes a second device key. So the move
moves files, never only creates the directory.
**Steps.** R1, at each start beside `selfupdate.RemoveOld()`
(`cmd/aether/main.go:22`): `aether` a directory, no `cloudfield`: rename, then
link `aether` -> `cloudfield` (Windows: junction; if that fails, rename back).
`cloudfield` empty: remove it, then as above. `cloudfield` present, `aether`
missing or dangling: make the link. Both non-empty: change nothing; `status`
names both and the command below. Only `cloudfield` is written; the link stays
with no end date (decision 12). `localLinkReset`
(`internal/localgw/link_reset.go:23`) removes both.
**On a live server.** Nothing. On the laptop, gateways and daemons from
`v0.8.7` compute `Path` per call; older ones follow the link; `edge.lock` is
one file under both names. On Windows an open file blocks the rename; retried
next start.
**Downgrade and trial rollback.** `v0.8.7` to `v0.10.0` read `cloudfield`;
older follow the link. Reset link in a `v0.10.0` dashboard leaves a dangling
`aether`, which the new CLI removes.
**Half-finished.** Renamed, no link: `v0.8.7` and later work; older say "not
linked" until the next new CLI run. The rename is atomic.
**By hand.** Only when both are non-empty: inspect, then
`mv ~/.config/aether ~/.config/aether.unused` and run any `cloudfield` command.
**What breaks.** `rsync` or `tar` backups naming `~/.config/aether` save a
link, not the device key; not covered, the release note says so.
**Tests.** `internal/cli` `config_test.go` (each state, empty directory), the
`internal/localgw` link-reset test, the client upgrade test against the moved
directory. The dashboard e2e harness sets `AETHER_CONFIG_DIR`
(`web/e2e/harness/gateway.ts:42`) and keeps working.
**Cost and risk.** 1 PR, R1. Medium: moves the device key, link as fallback.
**Moves with.** The Android app's bundled CLI (`files/.config/aether`,
`android/app/src/main/AndroidManifest.xml:12`) moves with this code. **Release
note.** The CLI's settings moved to `~/.config/cloudfield` (macOS
`~/Library/Application Support/cloudfield`, Windows `%AppData%\cloudfield`);
`aether` is left as a link. Backups that named the old directory must name the
new one.

### Client variables `AETHER_CONFIG_DIR`, `AETHER_BIN`, `AETHER_NO_UPDATE_CHECK` (alias and stop)

**Readers.** Every reader takes `CLOUDFIELD_<NAME>` first
(`internal/envname`); CLIs up to `v0.8.7-beta.14` read only `AETHER_*`. A
person meets the old names in `release checks are off: AETHER_NO_UPDATE_CHECK
is set` (`internal/selfupdate/check.go:24`, printed at
`cmd/aether/update.go:470`) and `AETHER_BIN "..." is not an installed
executable` (`cmd/aether/gui_build.go:153`). Installed older desktop apps read
only `AETHER_BIN`, which `install.ps1` keeps setting
(`scripts/install.ps1:881-922`). Installer variables are the releases
section's row.
**Why alias and stop.** Old names are read forever; only help, messages and
docs change. Rejected: stop reading `AETHER_*`; it breaks every profile and
script that sets them, and old desktop apps.
**Steps.** R1: help, usage, errors and docs name `CLOUDFIELD_<NAME>`; a
message about a set variable names the one set. Nothing stops being read. **On
a live server**, **Downgrade and trial rollback**, **Half-finished**, **By
hand**, **What breaks**: nothing (text only; an older CLI prints the old
text). **Tests.** `cmd/aether` update tests for the opt-out text;
`internal/envname/envname_test.go` covers precedence. **Cost and risk.** 1 PR,
R1. Low. **Moves with.** Installer variables. **Release note.** Help and
messages now name `CLOUDFIELD_*` variables; the `AETHER_*` names still work.

### `~/.ssh/aether_config`, its `Include` line, `aether_known_hosts`, `HostKeyAlias aether` -> `cloudfield_*`

**Readers.** `cloudfield ssh-config` prints "wrote ~/.ssh/aether_config"; the
Include and comment `... (aether ssh-config)` top the person's `~/.ssh/config`
(`internal/cli/runssh.go:201`); names are constants (`runssh.go:46,50-51`);
OpenSSH reads the files. The binary `ProxyCommand` runs writes the host key
(`TrustRunHostKey`, `runssh.go:245-251`, from `cmd/aether/ssh.go:111`) under
its compiled alias and file, while ssh checks what the config names; if they
differ, a new key fails strict checking.
**Steps.** 1 (R1): `TrustRunHostKey` writes two lines from the one verified
key: `aether <key>` into `aether_known_hosts`, exactly as `v0.10.0` writes
and looks for it, so that file stays one `v0.10.0` reads even when it cannot
write it; then, only after that succeeds, `cloudfield <key>` into
`cloudfield_known_hosts`, so the new name never holds a key the old pin
lacks. A key already pinned under one name is not copied to the other. The block file matches
`*.cloudfield *.aether`.
Every start of the CLI (beside `selfupdate.RemoveOld`, `cmd/aether/main.go:22`),
not only `cloudfield update`, rewrites an old-only block file: a
`~/.ssh/aether_config` that begins with the header `ssh-config` writes and
holds `Host *.aether` (`runssh.go:179-180`) gets `Host *.aether *.cloudfield`
and the same options, by rename. Neither installer runs `update` or
`ssh-config` (`scripts/install.sh`, `scripts/install.ps1`), so without this a
laptop updated by an installer keeps an old-only block and cannot resolve
`<id>.cloudfield` in R3. A file without that header is the person's and is
left. 2 (R2): `ssh-config` writes
`~/.ssh/cloudfield_config` (`HostKeyAlias cloudfield`, `UserKnownHostsFile`
naming both), rewrites `aether_config` to a comment plus `Include
"<home>/.ssh/cloudfield_config"`, and in `~/.ssh/config` replaces exactly the
two lines it wrote. An Include the person edited is left and reaches the new
block through `aether_config`. Only `cloudfield ssh-config` edits
`~/.ssh/config` (decision 12); `update` prints that command once. Old files
are never deleted.
**On a live server.** Nothing; sessions keep the server's host key.
**Downgrade and trial rollback.** To R1: writes both aliases; its `ssh-config`
prepends its old Include; both work. To `v0.10.0` after R2: a new host key
fails "Host key verification failed" (that binary writes only alias `aether`);
fix with `aether ssh-config` from the older CLI.
**Half-finished.** Each file is replaced by rename (`replaceFile`,
`runssh.go:216-238`), in the order new block, `aether_config`,
`~/.ssh/config`; any prefix leaves the old Include working.
**By hand.** `cloudfield ssh-config` once after R2 (prompted). **What
breaks.** A tool that regenerates `~/.ssh/config` restores the old Include,
which still works; a symlinked `~/.ssh/config` is written through, as today.
**Tests.** `internal/cli/runssh_test.go`, `cmd/aether/ssh_test.go`. Add a
real-OpenSSH check with no server: `ssh -G <id>.aether` and `ssh -G
<id>.cloudfield` on old-only, new-only, both and shimmed layouts, asserting
ProxyCommand, HostKeyAlias, UserKnownHostsFile (no client test runs OpenSSH
today); the R2 layout in the client upgrade test, and its installer case:
after the first command of the new CLI, `ssh -G <id>.cloudfield` resolves;
a hand-written block without the header is untouched.
**Cost and risk.** 2 PRs: R1 accept (aliases, suffixes, the rewrite at
start); R2 switch. Medium:
edits the person's ssh config, as `ssh-config` does today. **Moves with.**
Session host suffix; binary path. **Release note.** `cloudfield ssh-config`
now writes `~/.ssh/cloudfield_config`; the old file includes it, so existing
setups keep working.

### Session host `<id>.aether` -> `<id>.cloudfield`

**Readers.** People type `ssh <id>.aether` and pick it in VS Code, Cursor and
Zed; the dashboard builds it (`web/src/routes/run/open-in-editor.tsx:23`);
`RunHostSuffix` and `RunHostID` (`internal/cli/runssh.go:26,35`); the desktop
shell lets out only editor links ending `.aether/workspace`
(`desktop/main.js:520`).
**Steps.** 1 (R1): `RunHostID` strips either suffix (in the ssh accept PR);
the desktop allow-list takes both. 2 (R3): `RunHostSuffix` becomes
`.cloudfield`; dashboard, `ssh-config` output (`cmd/aether/ssh.go:131`) and
docs show it. R3 because the emitter is the server's dashboard and the readers
are the laptop's CLI and desktop shell and, through the block file, OpenSSH.
A CLI follows its server's version (refused when older,
`internal/sshd/clientgate.go:65-78`), so by R3 every CLI that reaches the
server is R1 or later, and its first start has added `*.cloudfield` to the
block file, however it was installed. `.aether` accepted for good.
**On a live server.** An updated server's dashboard shows `.cloudfield`; shown
before R1 is everywhere, an older laptop gets "Could not resolve hostname" and
an older desktop shell silently drops the editor link. A rolled-back server
shows `.aether`, still matched.
**Downgrade and trial rollback.** A CLI from before R1 rejects
`<id>.cloudfield` (`runssh.go:35-40`). **Half-finished.** None. **By hand.**
`cloudfield ssh-config` if the host does not resolve; the dialog says so
(`open-in-editor.tsx:86-88`). **What breaks.** Nothing: saved `<id>.aether`
hosts work while the session lives. **Tests.** `runssh_test.go` (both
suffixes), the dashboard unit test of `runHost`, `desktop` `node --test` (in
`make test-scripts`), the `ssh -G` check. **Cost and risk.** 2 PRs: R1 desktop
allow-list; R3 emit. Medium: a laptop that skipped R1 cannot resolve the new
name. **Moves with.** ssh files; desktop allow-list. **Release note.**
Sessions are now `<session-id>.cloudfield` in ssh and editors; `.aether` still
works.

### Sync daemon `aether-daemon`, `com.aether.daemon`, Scheduled Task -> `cloudfield-daemon`, `ai.cloudfield.daemon`

**Readers.** `daemon install` prints `systemctl --user ... enable --now
aether-daemon` (`cmd/aether/daemon.go:146`,
`internal/syncd/service.go:66-68`); names at `service.go:9,87,99-101`; the
desktop hand-off's task (`internal/localops/desktop_handoff.go:35`);
`DaemonStatus`, `InstalledDaemonArgs` (`internal/localops/daemon.go:96`,
`daemon_unit.go:15`); `install.ps1:771-783`; `scripts/update-smoke.ps1:60`;
systemd, launchd, Task Scheduler. Units omit `--user`/`--remote` when they
equal the default `aether` (`daemon.go:46-51`; `cmd/aether/daemon.go:57,59`).
**Steps.** 1 (R1): readers look for the new unit, then the old; the Windows
hand-off ends and starts whichever task exists; `install.ps1` names both. 2
(R2): new units are `cloudfield-daemon.service` with
`Alias=aether-daemon.service`, label `ai.cloudfield.daemon`, task
`cloudfield-daemon`. `cloudfield update` and `daemon install` (never `daemon
run`) migrate an old unit with its arguments re-rendered (new path,
`--user`/`--remote` written out): new file, stop and disable old, remove
old, enable and start new. Linux: `systemctl --user disable --now aether-daemon`,
`rm ~/.config/systemd/user/aether-daemon.service`,
`systemctl --user daemon-reload`,
`systemctl --user enable --now cloudfield-daemon`. The old file goes before
`enable`: with it present, enabling a unit whose `Alias=` names it fails
(`Failed to enable unit: File ... already exists.`, exit 1) and still makes
the `WantedBy=` link, so a failed `enable` is followed by `disable` (trial
S7, systemd 249, 252, 255). macOS:
`launchctl unload -w ~/Library/LaunchAgents/com.aether.daemon.plist`,
`launchctl load -w ~/Library/LaunchAgents/ai.cloudfield.daemon.plist`.
Windows: `schtasks /End /TN aether-daemon`,
`schtasks /Delete /TN aether-daemon /F`,
`schtasks /Create /TN cloudfield-daemon /XML "%USERPROFILE%\cloudfield-daemon.xml"`,
`schtasks /Run /TN cloudfield-daemon`. A never-enabled unit is
renamed and stays off (decision 12).
**On a live server.** Nothing. The daemon stops for seconds and pushes on the
next branch event.
**Downgrade and trial rollback.** To R1: knows both. To `v0.10.0`: Linux finds
the alias link; macOS and Windows report no unit and the dashboard offers
Install, which adds a second daemon (release note warns); the older hand-off
ends only `aether-daemon`.
**Half-finished.** Cut after stopping the old and before starting the new: no
daemon runs until the next `cloudfield update` or `cloudfield daemon install`,
which finishes.
**By hand.** Where `systemctl --user` has no session bus (ssh without
lingering) or `launchctl` refuses, the CLI prints the commands and stops.
**What breaks.** `systemctl --user ... aether-daemon`: covered by the alias.
Not covered: `launchctl kickstart -k gui/$(id -u)/com.aether.daemon`,
`schtasks /Run /TN aether-daemon`, monitoring on the names (launchd and Task
Scheduler have no alias). `journalctl --user -u aether-daemon`: not known.
**Tests.** `internal/syncd`; `internal/localops/daemon_unit_test.go` for both
names; add a test with stub `systemctl`, `launchctl`, `schtasks` recording
call order, as `scripts/install-test.sh` does; `update-smoke.ps1` already
registers a stand-in `aether-daemon` task: assert `cloudfield-daemon` runs
after update and the hand-off works after a downgrade to `-PublishedCli`.
**Cost and risk.** 2 PRs: R1 readers; R2 switch and migration. Medium:
replaces a running service; an alias only on systemd. **Moves with.** Binary
path; Windows folder; git's remote and SSH user defaults (decision 10): units
must spell them out before a default changes. **Release note.** The sync
daemon's service is now `cloudfield-daemon` (macOS `ai.cloudfield.daemon`);
`cloudfield update` moves an installed one. On Linux `aether-daemon` still
names it.

### `*.aether-conflict` -> `*.cloudfield-conflict`

**Readers.** Files in the person's project; the error "local versions
preserved as *.aether-conflict" (`internal/overlay/conflict.go:21,45`); the
sync ignore (`internal/overlay/overlay.go:157`). **Steps.** R1: new twins end
`.cloudfield-conflict`; the sync ignores both for good. **On a live server.**
Nothing. **Downgrade and trial rollback.** An older CLI does not ignore
`.cloudfield-conflict` and syncs a twin into the session as a normal file.
**Half-finished.** None. **By hand.** Nothing. **What breaks.** A `.gitignore`
line `*.aether-conflict` misses new twins. **Tests.** `internal/overlay`
tests, both ignored. **Cost and risk.** 1 PR, R1. Low. **Moves with.**
Nothing. **Release note.** Sync conflict copies are now
`*.cloudfield-conflict`.

### Caches `~/.cache/aether` -> `~/.cache/cloudfield`

**Readers.** `<cache>/aether/update` (`internal/selfupdate/update.go:319`),
`/node` (`internal/localops/node.go:79`), `/desktop-build`
(`internal/localops/desktop.go:136`); `install.ps1`'s blocked `-BinDir` list
(`scripts/install.ps1:1200-1201`); `du`, uninstall docs. **Steps.** R1: new
CLIs use `<cache>/cloudfield/...` and remove the old directory after the first
successful desktop build there; `install.ps1` blocks both. **On a live
server.** Nothing. **Downgrade and trial rollback.** An older CLI refills its
own. **Half-finished.** A cache; rebuilt. **By hand.** Nothing. **What
breaks.** Cleaners and backup excludes naming `~/.cache/aether`; two CLI
versions building at once no longer share `.build-lock`. **Tests.**
`internal/localops` desktop build tests; `install-test.ps1` blocked list.
**Cost and risk.** 1 PR, R1. Low: the first desktop build downloads again.
**Moves with.** Windows folder. **Release note.** Caches moved to
`~/.cache/cloudfield`; the first desktop build after this update downloads
again.

### `.aether-profile-ignore` -> `.cloudfield-profile-ignore`

**Readers.** Made by hand in an agent's config folder; `cloudfield config ls`
names it (`cmd/aether/config.go:202,310`); the CLI applies it
(`internal/cli/profile/ignore.go:11`); the server skips the file
(`internal/memberhome/config.go:305,619,1042`).
**Advice: alias and stop.** A CLI before R1 reads only
`.aether-profile-ignore` (`internal/cli/profile/ignore.go:11`) and uploads
whatever a `.cloudfield-profile-ignore` lists, leaving only the secret
scanner (`docs/environment-home.md:280-281`), which flags what it recognizes
as a secret; a private file it does not recognize is uploaded.
No release date makes docs safe: a laptop CLI installs its server's tag
(`cmd/aether/update.go:86-91`), so a member of a server that stays on
`v0.10.0` runs a `v0.10.0` CLI for as long as the server does, while the docs
on `main` reach everyone. So the docs name both files for good, with the
version rule, and the CLI's own output names the file that CLI reads.
**Steps.** R1, one PR: the CLI reads both and applies the union; the server
skips both; `config ls` (`cmd/aether/config.go:202,310`) names both, which is
true for that CLI; `docs/environment-home.md` says "list paths in
`.cloudfield-profile-ignore` (CLI <R1 version> or later) or
`.aether-profile-ignore` (any version); `cloudfield config ls` shows the names
your CLI reads." The file is never renamed for the person. Both read for good.
**On a live server.** A server before R1 imports `.cloudfield-profile-ignore`
as a normal file (patterns, not secrets). **Downgrade and trial rollback.** An
older CLI ignores the new name and uploads the files it lists; its own
`config ls` names only `.aether-profile-ignore`, and the docs say which
versions read which. **Half-finished.** None. **By hand.** Nothing. **What
breaks.** Nothing. **Tests.** `internal/cli/profile` walk tests;
`internal/memberhome` import tests. **Cost and risk.** 1 PR, R1. Medium: a
privacy file. **Rejected.** Naming only the new file in R3: the reviewers
showed the docs reach CLIs pinned to older servers, which would upload what
it lists. **Moves with.** Member-home import. **Release note.** The profile
ignore file may now be named `.cloudfield-profile-ignore`; CLIs before this
release read only `.aether-profile-ignore`, which keeps working.

### `aether-login-exit` -> `cloudfield-login-exit`

**Readers.** `agent login` types `<command>; echo aether-login-exit $?; exit`
into the session terminal and the same process reads it
(`cmd/aether/agent_login.go:22,176-183`); the person sees it in the sign-in
tab. **Steps.** R1: rename. **On a live server**, **Downgrade and trial
rollback**, **Half-finished**, **By hand**, **What breaks**: nothing; one
process writes and reads it. **Tests.** `cmd/aether` agent login tests. **Cost
and risk.** 0 PRs (rides in the CLI copy sweep). Low. **Moves with.** CLI
text. **Release note.** None needed.

The refusal's update command (`protocol.UpdateCommand = "aether update"`,
`internal/protocol/protocol.go:206`) is the releases section's row; the CLI's
match on both `aether server update` and `cloudfield server update`
(`cmd/aether/register.go:84`) rides in that PR.

### New command `cfd` beside `cloudfield` and `aether`

Decided on 2026-12-04 ([The short command
`cfd`](#the-short-command-cfd-decided-2026-12-04)). Nothing is renamed: `cfd`
is a third name of the same binary. Line numbers are at `a3c40a347`.

| Row | Part | Title | Depends on | Who | Size | `stays` lines touched |
| --- | --- | --- | --- | --- | --- | --- |
| CFD-1 | (a) the binary answers to `cfd`, every install and update path makes it | `feat(cli): answer to cfd beside cloudfield and aether` | - | opus | about 250 lines | none |
| CFD-1T | (a) its client upgrade test | `test(cli): update an installed nightly client to cfd and back` | CFD-1 | opus | about 200 lines; rides in CFD-1 if the two stay under about 400 | none |
| CFD-2 | (b) CLI output and errors through one cached name function, four pull requests: b1 help, usage, the error prefix and the version line (about 150 lines); b2 to b4 error text (about 350 lines each) | `feat(cli): name cfd in help, usage and errors` | CFD-1 | sonnet | about 1,200 lines | none; the hints kept as `aether` (`scripts/public-audit.sh:149-233`) stay `aether` |
| CFD-3 | (c) docs (c1) and dashboard copy (c2) | `docs: show cfd as the command`; `feat(dashboard): show cfd where the gateway runs it` | CFD-1, and the rule in step 3 | sonnet | c1 about 1,300 lines, c2 about 150 | none; as CFD-2 |

**Readers.** The names are made in three places. `newNames`
(`internal/selfupdate/links.go:21-24`) holds the pairs `aether` ->
`cloudfield` and `aether-server` -> `cloudfield-server`; `Link`
(`links.go:41-76`) makes each a relative symlink, on Windows a
`cloudfield.cmd`, and leaves anything else at the name. It runs after
`cloudfield update` in the old process (`cmd/aether/update.go:139`, so with
the old pairs), at every CLI start (`cmd/aether/main.go:28`,
`cmd/aether/secondname.go:27-61`), and on server start and update.
`scripts/install.sh` makes the links itself (`:860-868`), picks the name it
prints (`command_name`, `:872-881`) and warns about a shadowing
`/usr/local/bin/aether` and its `cloudfield` (`:1060-1068`);
`scripts/install.ps1` writes `cloudfield.cmd` (`Add-AetherShim`,
`:853-873`, called at `:1274`). A macOS update that needs the administrator
dialog makes one name as root: `installWithAuthorization`
(`internal/selfupdate/update.go:250-254`) sets the single
`macinstall.Request.Link` to the last matching pair, and the root shell
links only that (`internal/macinstall/macinstall.go:135-139`). The manual
install in `docs/install.md:591-609` links only `cloudfield` on Unix and
copies only `aether.exe` on Windows. `cloudfield help agents` prints the
embedded `docs/agents.md` byte for byte (`cmd/aether/main.go:125-132`).
The name a person is told comes from
`selfupdate.CommandName` in five places: the update hint
(`cmd/aether/update.go:461`), the gateway's `update_command`
(`internal/localgw/update.go:124,152`, typed at
`web/src/lib/types.ts:2231`), the server host's CLI name
(`internal/serverupdate/serverupdate.go:90-103`), the link hint
(`internal/localgw/local.go:586`) and the push refusal
(`internal/localops/push.go:228`). Everything else prints a fixed
`cloudfield`: the error prefix (`cmd/aether/main.go:26,33`), the version line
(`:78`), help (`:219,229`), flag errors (`:109`) and 128 `usage:` and
`example:` literals, whose lines help finds by the prefix
`cloudfield <command>` (`linesFor`, `:153-166`). The client never reads
`os.Args[0]`, so it already runs under any name.
Not readers: `cli.SelfPath` (`internal/cli/edgessh.go:96-107`) writes
`cloudfield` or `aether` into ssh config, `core.sshCommand` and the daemon
unit; `cfd` is not added there, or `aetherEdgeSSH`
(`internal/localops/link.go:267-285`) would have to learn it and saved
values would change again. The desktop app bundles no CLI and puts nothing
on PATH (`desktop/main.js:1-8`). The repository has no packages and no shell
completions, and release files stay `aether-*`, so no workflow changes.
**Name clash** (looked up 2026-12-04). No package or common alias named
`cfd` in Homebrew, Debian, Ubuntu, Fedora, Arch, PyPI, winget, Scoop or
Chocolatey; three rarely installed programs make a `cfd` command (the npm
package `cfd`, the crate `cfd` and a Go tool of that name); Nix, Snap,
Flatpak and MacPorts were not checked.
**Steps.** 1 (CFD-1): `newNames` gains `aether` -> `cfd`; `Link` needs no
other change and yields `cfd.cmd` on Windows. `macinstall.Request.Link`
becomes a list: the root shell makes each missing name and leaves any path
that exists, so the dialog's update makes both `cloudfield` and `cfd`.
`CommandName` tries `cfd`, then `cloudfield`, each with today's two checks
(ours beside the binary, and the one PATH finds), then `aether`; on Windows
the `cfd.cmd` check compares the shim with its fixed `aether.exe` target and
checks that file is the running file, not `filepath.Base(self)`, so a start
through the R1 hard link `cloudfield.exe` still proves `cfd`. Where R1's
`cloudfield.exe` exists, PATH finds it before `cloudfield.cmd` (PATHEXT), so
the Windows `cloudfield` check accepts a `cloudfield.exe` that is the running
file and keeps today's `.cmd` comparison (`internal/selfupdate/name.go:21-34`)
where only the shim exists. `cliUpdateName`
(`internal/serverupdate/serverupdate.go:90-103`) keeps today's choice of
`cloudfield` or `aether`, so `manual_commands` and the SSH refusal
(`internal/sshd/serverupdate.go:171`) keep `cloudfield` (decision 5). The
`update_command` type gains `'cfd update'`. The read-only-directory hint
records `<dir> cfd` in `second-name-hint`, so a directory that got the
`cloudfield` hint still gets the `cfd` hint once. `install.sh` adds
`aether:cfd` to its pair list, except on macOS, where it makes no `cfd`,
runs no binary and prints `cloudfield`, and the binary's start-time link
makes `cfd` (decision 8: on macOS only a binary that knows `cfd` makes it,
because an older binary started as `cfd` there saves that path for
programs; a fresh macOS install on stable gets `cfd` at its first
update). Elsewhere it picks `cfd` first in `command_name`, and
lists a `/usr/local/bin/cfd` that links to the `aether` there in the shadow
warning. `install.ps1` writes `cfd.cmd` with the same text as
`cloudfield.cmd`. `docs/install.md` adds `cfd` to [Old
names](../install.md#old-names), to the manual install (`ln -s aether
~/.local/bin/cfd`; on Windows a `cfd.cmd` beside `aether.exe`, keeping both
old names) and to the removal lines (`:1890`), only where it is the
installer's link. SH-1's branch in `Link` stays off `cfd`.
2 (CFD-2): `cli.SelfCommand` is computed once per process; b1 rewrites the
`cloudfield ` prefix of usage, example and help lines at print time and
takes the error prefix and version line from it, and when it returns `cfd`,
help adds one line saying `aether`, and `cloudfield` where its check passes,
still work; b1 rewrites the same prefix in the commands the reader types in
what `help agents` prints, and leaves text that quotes server output as
`cloudfield` (`docs/agents.md:199-200`: the `cloudfield agent login` that
status names comes from `internal/sshd/launch_defaults.go:271` and
`internal/scheduler/agent_login.go:162`); b2 to b4 move
error text by command group (workspace, member and agent; run, answer and
link; the rest). A command the CLI tells the person to hand to someone else
runs on that person's machine, so it keeps `cloudfield`: `an admin runs:
cloudfield member approve` (`cmd/aether/link.go:229`,
`cmd/aether/status.go:182`) and `ask a super admin to run: cloudfield server
update` (`cmd/aether/update.go:357`); the caller's own commands take the
function's name. Today 680 lines in 92 files name the command and about
1,080 test lines pin them; routing each through the one function is what
keeps each pull request small. Hints whose argument is or can be an
`aether://` link, or replays typed text, keep `aether` (`cfd.cmd` splits
them as `cloudfield.cmd` does). Server-side text keeps `cloudfield` (131
lines in 68 files). 3 (CFD-3): c1 changes about 1,200 lines in 35 files under
`docs/` and 113 lines in 14 other Markdown files, mechanically, except
`docs/agents.md`, which stays out of c1 and keeps `cloudfield` as the command
it names: the binary prints it, and b1 substitutes the name proven on that
machine at print time (`cfd` where it is ours, else `cloudfield`, else
`aether`). A static file cannot apply the proof rule, and its raw readers
are agents that act on exactly what they read. `cloudfield` works on every
install, while `cfd` does not exist on an install that has not updated yet,
so a guide read raw from `main` must name the command that always works.
When no supported install can lack `cfd` any more, a later row may change
the file; that is not part of CFD-3. c2 changes
62 lines in 34 files under `web/src`, taking the name from the gateway's
`update_command` where `cloudfield gui` serves the page, for commands run
on that machine only, and saying `cloudfield` where the server serves it
and in commands a member passes to an admin
(`web/src/components/cli-update-banner.tsx:208`,
`web/src/components/update-banner.tsx:469`). CFD-3 merges only once CFD-1
is in a nightly and a fresh install made with the documented command ends
with a working `cfd`, and says in one sentence that `cfd` comes with the
first release carrying CFD-1, and that where `cfd` is not found or is
another program the reader types `cloudfield` or the name the installer
printed (decision 7), and for macOS: "on macOS, `cfd` appears at the first
update after installing; until then type `cloudfield`" (decision 8).
**On a live server.** Nothing: the server's own text keeps `cloudfield`. A
server host's CLI gets `cfd` as any client does.
**On an installed client.** The documented install commands fetch the
scripts from `main` (`README.md:45,50`, `docs/quickstart.md:31,45`,
`docs/install.md:397,493`) and install the newest stable (`resolve_latest`,
`scripts/install.sh:651-661`; `scripts/install.ps1:1163`). The script makes
the extra names, so every fresh Linux and Windows install gets `cfd` the
moment CFD-1 merges, before any release, with the stable `v0.10.0` binary,
whose `Link` leaves an unknown name alone (`links.go:41-76` at `v0.10.0`).
A fresh macOS install on that stable gets `cfd` at its first update
(decision 8). An existing install
gets `cfd` at the first start of a new binary after its next update: the
older updater makes the names in its own process with its own pairs, and
the start-time link exists from `v0.11.0-nightly.7` (#1420), so every
release with CFD-1 has it. In a root-owned directory started without root
it is not made; the start prints `run: sudo ln -s aether <dir>/cfd` once per
directory (`second-name-hint`, `cmd/aether/secondname.go:44-48`, which
today records the directory only and so gains the `<dir> cfd` line of step
1). Until then the person types `cloudfield`. A client that follows a server
on a stable without CFD-1 updates to a binary that never makes `cfd`.
**Downgrade and trial rollback.** `update --version <older>` replaces the
real `aether`; `cfd` and `cloudfield` link to it, and on Windows `cfd.cmd`
runs `aether.exe`, so every name runs the older binary. The older `Link`
leaves `cfd` as it is and the older CLI never names it. No name ever runs
a stale binary. No trial rollback on a laptop.
**Half-finished.** Each name is made by one link or one file rename. An
install cut before the links gets `cfd` at the next start only from a binary
with CFD-1; the stable `v0.10.0` makes no name at start (the start-time link
came with #1420), so with it the person runs the installer again. A `cfd` that is
someone else's is left, and `CommandName` then never shows `cfd`.
**By hand.** In a root-owned directory: `sudo ln -s aether /usr/local/bin/cfd`
(the directory the hint names).
**What breaks.** The installer change is live for every fresh install the
moment CFD-1 merges, before any release, so it must be right against the
stable binary of that day. A `cfd` earlier on PATH than ours (an older
system install, or one of the three programs above) keeps messages on
`cloudfield`; `install.sh` warns about a `/usr/local/bin/cfd` linked to an
older `aether` there. On Windows, `cfd 'aether://…&…'` is split by
`cmd.exe`, as with `cloudfield`; the hints for those arguments keep
`aether`.
**Tests.** CFD-1: `internal/selfupdate` `links_test.go` (`cfd` made, ours
kept, someone else's left, the `cfd.cmd` text; SH-1's branch never taken for
`cfd`) and `name_test.go` (the three-name order, a foreign `cfd`, a `cfd`
earlier on PATH, and on Windows a foreign `cfd` with R1's
`cloudfield.exe` and `cloudfield.cmd` gives `cloudfield`);
`cmd/aether/secondname_test.go` (a first start makes
`cfd`; the hint in a read-only directory); `scripts/install-test.sh` (`make
test-scripts`: pair list, printed name, shadow warning);
`scripts/install-test.ps1` (`cfd.cmd` written, kept, someone else's left;
workflow `windows-install`); `internal/selfupdate` `authorize_test.go`
(`:129`, the request names both `cloudfield` and `cfd`);
`internal/serverupdate` (a valid `cfd` on the server's PATH, still `sudo
cloudfield update`).
CFD-1T, the client upgrade test for this row: download
`aether-linux-amd64` of a pinned nightly from `v0.11.0-nightly.7` (the first
with the start-time link, #1420) to before CFD-1 (network for the
download only), put it at `aether` on a scratch PATH, run it once so it
makes `cloudfield`, assert there is no `cfd`, replace `aether` with this
build by rename as the updater does, run one command, and assert that
`cfd`, `cloudfield` and `aether` are
one file and print this build's version; a read-only directory gets no
`cfd` and one hint; then `update --version <that nightly>` (network: GitHub
and its signed release) and assert all three print the nightly's version.
It is a `go test -tags integration` test on Linux that skips unless a
variable names the downloaded binary, as `AETHER_UPGRADE_FROM` does for
the server (`docs/testing.md:369`); no workflow sets `AETHER_UPGRADE_FROM`
today. A released binary trusts only the release keys
(`internal/selfupdate/keys.go:13`) and fetches from GitHub
(`cmd/aether/update.go:78`), so the nightly's own `update` to a `cfd` build
runs once by hand after the first nightly carrying CFD-1. On Windows,
`scripts/update-smoke.ps1` builds both its old and new CLI from the
checkout (`.github/workflows/windows-install.yml:275-277`) and uses the
downloaded published release (`:289-299`) only beside the desktop app
(`scripts/update-smoke.ps1:844-856`), so a `cfd.cmd` check there proves
nothing about an old install. It gains one case: a clean directory with the
published `aether.exe` of the same pinned nightly; run it once and assert it
wrote `cloudfield.cmd`, which runs it, and that there is no `cfd.cmd`
(`install.ps1` makes the same shim, `scripts/install.ps1:1274`); replace
`aether.exe` with the candidate and keep `cloudfield.cmd`, run it, then
assert `aether.exe`, `cloudfield.cmd` and `cfd.cmd` each print the
candidate's version. CFD-2: the `cmd/aether` tests that pin text go through the function;
help in each of the three layouts prints the name the function returns;
`help agents` with a foreign `cfd` first on PATH prints `cloudfield`, and
with `cfd` proven still prints `cloudfield agent login` at
`docs/agents.md:199-200`; a pending member with `cfd` proven is told
`an admin runs: cloudfield member approve` by `link` and `status`.
CFD-3: `make public-audit`; the dashboard's unit test of the name source.
**Cost and risk.** 8 pull requests (CFD-1, CFD-1T, CFD-2 b1 to b4, CFD-3 c1
and c2), after the R1 client rows, none tied to a stable release. Low: a
link beside the real file, and text.
**Moves with.** CLI-2 and CLI-3 (`cfd` follows `aether` through the swap);
SH-1's `Link` branch. **Release note.** The CLI now also answers to `cfd`;
`cloudfield` and `aether` keep working.

### Stays: only programs read these

| Name | Why it stays | To ever see it |
| --- | --- | --- |
| `AETHER_SHELL_EXE`, `AETHER_SHELL_QUITS_ON_76` (`desktop/main.js:173`), `AETHER_PACKAGED`, `AETHER_RESOLV_CONF` (Android `Gateway.kt`), `AETHER_KEEP_OLD` (`internal/selfupdate/selfupdate.go:216`), `AETHER_TTY`, `AETHER_UNIT_PATH`, `AETHER_SYSTEM_BIN_DIR`, `AETHER_LATEST_URL`, `AETHER_API_URL`, `AETHER_INSTALL_UNSET` | set by one program for its child or a test, often an installed older app; a rename adds a second name to read | read the child's `/proc/<pid>/environ`, or the scripts |
| `.aether-update-probe-*`, `.aether.update-*`, `.aether-server.update-*`, `.aether-staging-*`, `.aether-old-*`, `.aether-probe-*`, `.aether-retired-*`, `.aether-desktop-*.zip`, `.aether-ssh-config-*`, `.aether-install-*`, `aether-overlay-*`, label `aether-overlay`, fake host `aether-run` (`internal/overlay/overlay.go:69,114,160`) | live for one operation; a rename means cleanup globs for both prefixes forever | list the directory with hidden files after an interrupted update or a killed `cloudfield sync --live` (Windows shows dot names) |

### Stays: would become a different thing

None in this group.

### Text that still says aether

Fixed by the CLI copy sweep (1 PR, R1); no migration.

| Where | Lines |
| --- | --- |
| CLI Go string literals, non-test, comment lines dropped (`git grep -nE` for `aether` inside `"..."` or backticks) | 359: `cmd/aether` 235, `internal/localops` 51, `internal/cli` 23, `internal/selfupdate` 19, `internal/localgw` 18, `internal/syncd` 7, `internal/overlay` 5, `internal/macinstall` 1 (includes the name constants above) |
| `scripts/install.sh` output (`aether install:` at `:57,62`; header `:2`) | 22 |
| `scripts/install.ps1` quoted strings (`aether install: windows/...` at `:1219`) | 46 |
| Docs naming this group's names, outside `docs/plans/` | 84: `docs/install.md` 29, `docs/terminal.md` 14, `CONTRIBUTING.md` 7, `docs/dashboard-frontend.md` 6, `docs/security.md` 5, `docs/testing.md` 5, `docs/edge-retire.md` 4, `docs/local-gateway.md` 4, 8 files with 1-2 |
| `%TEMP%\aether-install.ps1` (`docs/install.md:291-292`) | 2 |

Most seen: the error prefix `aether:` (`cmd/aether/main.go:27`), `aether
<version>` from `cloudfield version` (`:72`), `ErrNotLinked`
(`internal/cli/config.go:252`), `aether daemon: syncing`
(`cmd/aether/daemon.go:109`), the dashboard's `aether ssh-config`
(`open-in-editor.tsx:88`). Program readers: `scripts/install-test.sh:645`
asserts `^aether install:` and changes with it; the Windows start check reads
only the exit status of `version`. The install scripts are fetched from `main`
on each run, so their fix reaches everyone at once; CLI output may say
`cloudfield` because `Link` makes it on every update
(`cmd/aether/update.go:407`).

### Not known

- Whether `journalctl --user -u aether-daemon` follows the alias: run it on
  systemd 249, 252 and 255 after the R2 migration.
- What `filepath.EvalSymlinks` and `os.Executable` return through a Windows
  junction with Go 1.26: a test in the `windows-install` workflow.
- Whether path-keyed AppArmor, SELinux, EDR, AppLocker or WDAC rules miss
  the new file or folder: a manual check on a host with such a rule.
- The swap and installer on macOS: no workflow runs on macOS; a macOS job or
  a manual run finds out.
- Scripts outside this repository that parse CLI output: none here; no
  telemetry can count them.

## Inside and around a session

Today an agent in a session is told to run `aether-internal`, its MCP server shows in `ps` as `/opt/aether/aether-server mcp`, its files sit in `/run/aether`, `env` lists `AETHER_*`, `df -h` shows `/aether-cache`, and the operator meets `aether-run-*` containers, `aether-agents` networks, `aether-vm-*.service` units and the `inet aether_vm` table on the host.
After R1, sessions launched by the new server carry `cloudfield` names (R2 for VM units, R3 for dropping `/run/aether`); sessions launched before keep theirs until they end, and every old path, variable and hook name keeps working inside new sessions.

Shared facts for every subsection, stated once:

- **A session outlives the server process.** `systemctl restart aether-server` during an update stops no container or VM; each keeps the mounts, variables and names the server that launched it gave it. A member home is shared by containers of both generations.
- **Switch gate** (the last subsection): names that live on the host are written only after the update trial commits (`commitWhenServing`, called at `cmd/aether-server/main.go:501`, defined at `:521`), so the trial's automatic rollback (at most `maxTrialBoots = 2` starts or `trialDeadline = 5m`, `internal/serverupdate/trial.go:26,30`) never meets a new name. Each release that starts writing such a name carries a schema step, so `cloudfield server update --version <older> --allow-downgrade` is refused by `preflight` (`internal/serverupdate/preflight.go:117-119`) and an older binary put back by hand refuses the database (`internal/store/migrate.go:3029`).
- **Per container.** The server picks old or new names per container the way `containerCLI` already does for the command (`internal/scheduler/coordination.go:331-342`): Docker by `Inspect().MountTargets`, a VM by its stored `record.Mounts` (`internal/runtime/vm/record.go:81`). Today VM sessions always get old text (`createdCLI`, `coordination.go:324-329`).
- **After the fingerprint.** A kept terminal is recreated when its spec's fingerprint changes (`internal/scheduler/terminal.go:335-343`, `:351-375`), losing unsaved changes. New mounts and variables go in `createContainer` (`internal/scheduler/environment.go:459-473`), which runs after the fingerprint.
- **Base tests**, reused below: `TestIntegrationUpgradeFromReleaseMidTurn` (`internal/server/upgrade_release_integration_test.go:34`, run with `CLOUDFIELD_UPGRADE_FROM` (today `AETHER_UPGRADE_FROM`), `docs/testing.md:359`, `:429`) run from the `v0.10.0` server binary instead of the nightly it uses today, with a second session launched after the update: the first keeps old names, the second has new ones; a downgrade case in the same file that starts the old binary on the new data directory and expects the `migrate.go:3029` refusal; `TestIntegrationRestartAcceptance` and `TestIntegrationRestartScaling` (`internal/server/restart_integration_test.go:391`, `:368`, with `CLOUDFIELD_RESTART_FULL=1`, `docs/testing.md:412`) on the release that switches; `TestIntegrationRestartWork` (`internal/server/restart_work_integration_test.go:55`). `make test-edge-upgrade` and `scripts/update-smoke*` do not touch these names.

### `aether-internal` -> `cloudfield-internal` (agent text, hook output, `ps`)

**Readers.** Agents read the role card and usage text (`internal/scheduler/coauthors.go:30-35`, `internal/coordhooks/guide.go`, `internal/coordcli/cli.go`); hook copies already merged into member homes call `/usr/local/bin/aether-internal` (`internal/coordtransport/paths.go:26-29`); `Bash(aether-internal:*)` approvals in agents' settings; the server's own execs (`internal/scheduler/acp_keeper.go:49`, `internal/runtime/vm/exec.go:194`). Containers made before `v0.8.7-beta.15` have only the old path.
**Steps.** 1. R1, PR 1: all text goes through `coordhooks.Named` with the per-container choice, VM sessions included. 2. R1, PR 2: server execs use `cloudfield-internal` where the container has it; `hook file` prints the new path. 3. The old path stays mounted in every container and is read forever (rule 4 of the frame).
**On a live server.** Nothing restarts. Text sent into an old container (mode switch, wake) keeps that container's name; running keepers keep their `aether-internal` argv until the session ends.
**Downgrade and trial rollback.** The old binary prints old text and execs the old path, which every container has.
**Half-finished.** No state; nothing to finish.
**By hand.** Nothing.
**What breaks.** An agent that types `cloudfield-internal` meets one new approval prompt where only `Bash(aether-internal:*)` was allowed. A hook copied from the new `hook file` output fails in a container made before `v0.8.7-beta.15`. Not rewriting hook copies in homes is deliberate: it would edit members' agent settings and make every Codex user re-trust the hooks (`internal/coordcli/hook_install.go:199`).
**Tests.** `internal/coordhooks/guide_test.go` keeps `old-name.golden`; add a VM case to the `containerCLI` tests; base tests.
**Cost and risk.** 2 PRs: (1) per-container text including VM sessions; (2) execs and `hook file`. Low: the old path never goes away.
**Moves with.** The gate's per-container choice; hooks and plugins below. The MCP names do not move (decision 8).
**Release note.** Agents in new sessions are told `cloudfield-internal`; `aether-internal` keeps working everywhere.

### `/opt/aether/aether-server mcp` -> `/opt/cloudfield/cloudfield-server`

**Readers.** The ACP MCP command (`internal/scheduler/acp_driver.go:635`, `internal/assistant/assistant.go:564`), Codex (`internal/codexapp/launch.go:52`, `:57`), the status reporter's settings; people who registered the path in their own agent configuration as `docs/mcp-bridge.md` tells them.
**Steps.** 1. R1: new containers also mount the staged binary at `/opt/cloudfield/cloudfield-server` (after the fingerprint) and `mounts.go` reserves `/opt/cloudfield` beside `/opt/aether` (`internal/runtime/mounts.go:14-22`, `:101-104`). 2. The server passes the new path wherever the container has it. 3. The old mount stays in every container, forever.
**On a live server.** Running sessions keep their processes; a resumed ACP session in an old container is given the old path again.
**Downgrade and trial rollback.** The old binary passes `/opt/aether/...`, which new containers also have.
**Half-finished.** None.
**By hand.** Nothing.
**What breaks.** Hand registrations keep working. A workspace mount targeting `/opt/cloudfield` becomes refused with `target ... is reserved`; whether any exists is not known.
**Tests.** One unit test of the path choice; base tests (their probes call the bridge).
**Cost and risk.** 1 PR. Low.
**Moves with.** `/run/aether` (same mount list).
**Release note.** The session's MCP server runs from `/opt/cloudfield/cloudfield-server`; `/opt/aether/aether-server` still works.

### `/run/aether` and its files -> `/run/cloudfield`

**Readers.** Agents and people in `ls /run`, `mount`, `ps` (the supervisor names `/run/aether/next-command`, `internal/scheduler/supervisor.go:22`, `:30`); the co-author instruction (`coauthors.go:25`, `:30`); the staged binary inside every container (`coordtransport.MountDir`, `paths.go:8`); omp started by hand with `-e /run/aether`; the error `target "/run/aether" is reserved for aether` (`mounts.go:103`).
**Steps.** 1. R1: Docker containers bind the same host directory at `/run/cloudfield` too, and it is reserved; the server picks the path per container for launch arguments (`coordination.go:160-179`), the supervisor's `next-command` and the co-author text, `/run/cloudfield` only where the container's read-only bind there has the source of its `/run/aether` bind. No switch gate: an old binary passes `/run/aether`, which new containers have, and nothing stored changes. 2. Session VMs get the alias in their own PR: the guest helper binds the directory it mounts at `/run/aether` at the second path too, read-only, with its mount shared so the forwarded `coord3.sock` shows at both; nothing is added to the kernel command line, so a line from an older server gets it too. The server keeps naming `/run/aether` to every VM: a VM saved before the update keeps its older helper, and after a downgrade its next cold boot runs an older helper, so only `/run/aether` is in every VM. Proven by a real KVM boot. Until it merges, nothing may read `/run/cloudfield` without falling back to `/run/aether`; after it, a reader in a VM still falls back while VMs saved before the update are left. 3. R3: new containers no longer get `/run/aether` (owner decision 16 picks this; the alternative is mounting it forever). Containers made from R1 to R3 keep both until they end.
**On a live server.** One host directory serves both paths, so the server writes once; an old container's supervisor keeps reading `/run/aether/next-command`.
**Downgrade and trial rollback.** Before R3: the old binary passes old paths, which R1 containers have. After R3 the schema step blocks the downgrade.
**Half-finished.** None; no data moves.
**By hand.** Nothing.
**What breaks.** Agent settings that allow reads of `/run/aether/*` ask once more. After R3, omp launched by hand with `-e /run/aether` fails in a new container; no alias covers it, the hook docs give the new path.
**Tests.** `internal/scheduler/run_dir_test.go` (the path choice, and a pinned kernel command line length for a session VM); in the VM PR, `internal/guest/helper/sessiondir_linux_test.go` (the helper binds the second path from the mounts on a full line), `TestKVMHelper` (`internal/guest/helper/kvm_linux_test.go`: the socket at both paths, also after a server restart) and `TestKVMSessionDirAtBothPaths` (`internal/runtime/vm/kvm_sessiondir_test.go`: the file service, 17 checkout disks on a line within 16 bytes of the limit, a socket replaced, a save and restore); base tests.
**Cost and risk.** 3 PRs: (1) R1 second mount in Docker containers; (2) the same in session VMs; (3) R3 drop the old mount. Low in R1, medium in R3. The removal of old host install files is its own R3 PR (host install paths below): it touches server setup, not container mounts.
**Moves with.** `/opt/aether`, other session paths.
**Release note.** Session files live in `/run/cloudfield`; from R3 new sessions no longer have `/run/aether`.

### Other session paths and labels (`/run/aether-signing`, `/var/log/aether-dockerd.log`, `/tmp/aether-codex/...`, `aether-gate` ...)

Members: `/run/aether-signing` (`SSH_AUTH_SOCK`, `paths.go:18`, `environment.go:375,379`), `/run/aether-assistant`, `/run/aether-acp`, `/run/aether-acp-command`, `/run/aether-omp`, `/var/log/aether-dockerd.log` (`internal/runtime/docker.go:597-609`), `/tmp/aether-codex/` (`internal/codexapp/launch.go:30`), `/tmp/aether-supervisor` (`supervisor.go:17`), `/tmp/.aether-setup-<hex>`, `$TMPDIR/aether-inbox-<run>-ack`, and the shell `$0` labels `aether-gate`, `aether-run-supervisor`, `aether-state`, `aether-swap`, `aether-dockerd` ... (`supervisor.go:38,215,222`, `docker.go:615`).
**Readers.** Each is read inside its container by that container's staged binary, or by the server through a stored record (`keeperRecord.Socket`, `acp_keeper.go:25-29`). One cross-version read: the server reads the supervisor state file by exec (`supervisor.go:215`, `:222`). People: `docs/environments.md:278` (dockerd log), `docs/harnesses.md:432-433` (Codex socket in an error), `docs/vm-guest.md:584`.
**Steps.** 1. R1: new containers get `/run/cloudfield-*`, `/var/log/cloudfield-dockerd.log` with a link at the old log path, `/tmp/cloudfield-*` and `cloudfield-*` labels. 2. The supervisor state read tries `/tmp/cloudfield-supervisor`, then the old file, in one shell line. Old names stay in old containers; nothing stops reading them.
**On a live server.** Running sessions keep the old names until they end.
**Downgrade and trial rollback.** An old binary reads only `/tmp/aether-supervisor`; in a new container it would not see the agent exit. The gate keeps this out of the automatic rollback; the schema step blocks a later downgrade.
**Half-finished.** None.
**By hand.** Nothing.
**What breaks.** An `IdentityAgent /run/aether-signing/agent.sock` line in a member's `~/.ssh/config` breaks in new containers; anything that follows `SSH_AUTH_SOCK` keeps working.
**Tests.** `TestIntegrationRestartWork` (supervisor across restart and rollback); the base upgrade test for the state file.
**Cost and risk.** 2 PRs: (1) Docker side; (2) VM helper side (`internal/guest/helper/boot_linux.go:21`, keeper paths in a VM). Low; the supervisor fallback is the one new read path.
**Moves with.** `/run/aether`.
**Release note.** New sessions use `/run/cloudfield-*` and `/var/log/cloudfield-dockerd.log`; the old log path still works.

### `AETHER_*` variables set in sessions -> `CLOUDFIELD_*` set too (alias and stop)

Members: `AETHER_RUN_ID`, `AETHER_ENHANCED`, `AETHER_MANAGED_HOOKS`, `AETHER_BACKGROUND`, `AETHER_IDLE_WAKE`, `AETHER_ROLE_CARD`, `AETHER_HARNESS`, `AETHER_SUBSESSION` (`paths.go:38-67`), `AETHER_WORKSPACE_ID`, `AETHER_ACCOUNT_MEMBER_ID` (`internal/scheduler/scheduler.go:1266-1267`), `AETHER_CACHE_DIR` (`environment.go:594`).
**Readers.** Setup scripts and agent tooling written from `docs/environments.md:649-650`; every staged binary since `v0.8.7-beta.15` through `internal/envname` (`CLOUDFIELD_` first, `internal/envname/envname.go:22-27`); the server reading stored container env and VM records (`internal/scheduler/sleep.go:702`, `internal/runtime/vm/record.go:144`).
**Steps.** 1. R1: `createContainer` sets each `CLOUDFIELD_` twin to the server's value instead of empty (`environment.go:469-470`), so a workspace variable still cannot stand in; the three names without a twin join the set. 2. Docs name `CLOUDFIELD_*`. 3. `AETHER_*` is set forever.
**Why stop there.** Dropping `AETHER_*` would give every script written from the docs an empty value with no error; nothing we ship can reach those scripts. Rejected: stop setting them in R3, cost: silent breakage in people's scripts.
**On a live server.** Running containers keep empty twins; readers fall back to `AETHER_*`.
**Downgrade and trial rollback.** An old binary sets empty twins; readers fall back.
**Half-finished.** None.
**By hand.** Nothing.
**What breaks.** A one-off override `AETHER_RUN_ID=x aether-internal ...` stops winning because `CLOUDFIELD_RUN_ID` is set and read first; docs say to override with the `CLOUDFIELD_` name.
**Tests.** `internal/envname/readers_test.go`; base tests (kept terminals are not recreated).
**Cost and risk.** 1 PR. Low.
**Moves with.** `/aether-cache` (`AETHER_CACHE_DIR` value).
**Release note.** Sessions also set `CLOUDFIELD_RUN_ID` and the other `CLOUDFIELD_*` variables; the `AETHER_*` names stay.

### `/aether-cache` and the tool cache variables -> `/cloudfield-cache`

**Readers.** Tools through `npm_config_cache`, `PIP_CACHE_DIR`, `GOCACHE` ... (`environment.go:594-603`); `internal/scheduler/harness_update.go:132,142`; paths people wrote into home files (an `~/.npmrc` `cache=` line); `docs/environment-home.md:51-64`.
**Steps.** 1. R1: new containers mount the same host directory at `/cloudfield-cache` (VMs: the cache disk) and set the variables to it; the root setup script (`UserScript`, `internal/runtime/session.go`) adds the link `/aether-cache -> /cloudfield-cache`, kept forever.
**On a live server.** Running sessions keep the old mount; the host directory is shared, so is the cache.
**Downgrade and trial rollback.** Containers made by the new binary keep both paths; the old binary makes old-only ones.
**Half-finished.** None.
**By hand.** Nothing.
**What breaks.** Tools that keep absolute paths in their indexes rebuild once (Go build cache; not measured). A nested container that bind-mounts `/aether-cache` gets the link target only if its runtime resolves it.
**Tests.** A unit test of the env; `make test-kvm` (`vm.mk:78`) for the VM cache disk.
**Cost and risk.** 1 PR. Low.
**Moves with.** `AETHER_CACHE_DIR`.
**Release note.** The package cache is at `/cloudfield-cache`; `/aether-cache` is a link to it.

### Containers `aether-run-*` -> `cloudfield-run-*` (volume `aether-home-*` keeps its name)

**Readers.** People in `docker ps` and `docker volume ls`; their monitoring and `docker logs aether-run-...` aliases. Code finds containers by label (`docker.go:1013-1047`), not name, except the leftover image-check container (`internal/runtime/docker_image.go:123`) and the volume removal (`RemoveSubpathVolume`, `docker.go:441-448`). The volume is a bind handle (`type=none,o=bind`, `docker.go:413-436`): renaming it copies no data.
**Steps.** 1. R1: prefix `cloudfield-run-` with the inner `aether-` dropped (`cloudfield-run-terminal-<member>`), `cloudfield-dictation-<owner>`; cleanup removes either name. Names are not in the fingerprint (`terminal.go:337`). The home volume handle `aether-home-*` and `aether-image-check-*` keep their old names on purpose and are not to be renamed later. A name only programs read keeps the old name, and v0.10.0 removes both by name, so a downgrade would leak them under a new name.
**On a live server.** Running containers keep their names; `docker ps` shows both prefixes until the old ones end.
**Downgrade and trial rollback.** The old binary finds every container by label. Nothing leaks, because the two names v0.10.0 removes by name are unchanged.
**Half-finished.** None.
**By hand.** Nothing.
**What breaks.** Scripts matching `aether-run-*` by name miss new containers; Docker has no name alias. `--filter label=aether.managed=true` still finds all.
**Tests.** A runtime test that a terminal is created once when an old-named container with the same creation key exists (`FindByCreationKey`, `docker.go:1033`); `TestIntegrationRestartWork`.
**Cost and risk.** 1 PR. Low.
**Moves with.** Nothing.
**Release note.** New containers are named `cloudfield-run-...`; running ones keep their names.

### Docker labels `aether.*` (leave)

Members: `aether.managed`, `.setup-script`, `.setup-sentinel`, `.nested-docker`, `.sudo`, `.secret-env`, `.creation-key`, `.fingerprint` (`docker.go:33-44`), `aether.browser`, `aether.browser.run-container`, `aether.dictation`, `aether.previous-image`. People type `--filter label=aether.managed=true` (`docs/install.md:682`, `:1406`, `:1410`). `aether.test` is the source group's.
**Why leave.** A saved environment image carries the labels of the container it was committed from (`docker_image.go:134-136`), including `aether.creation-key`, and a container made from it inherits them unless the server writes the key. Saved images exist indefinitely, so `aether.*` must be written on every container forever, and containers made before a twin set never get it (Docker cannot add a label to a created container), so documented filters must keep `aether.managed` anyway.
**Rejected.** Add `cloudfield.*` twins and switch the documented filters: 1-2 PRs, two label sets in every `docker inspect`, and uninstall lines that miss older containers. Owner decision 16.
**Everything else.** Readers, steps, live server, downgrade, half-finished, by hand, tests: nothing changes. **Cost and risk.** 0 PRs, none. **Release note.** None.

### Networks `aether-agents`, `aether-egress` -> `cloudfield-agents`, `cloudfield-egress`

**Readers.** The server (`internal/runtime/docker_network.go:16`, `:22`); the egress proxy, which listens on the egress network's gateway (`internal/egress/proxy.go:104-128`); operators' firewall rules (`docs/security.md:128`); the error telling them to run `docker network rm aether-agents` (`docker_network.go:55-60`).
**Steps.** 1. R1, PR 1: the proxy listens on the gateway of each egress network that exists. 2. R1, PR 2, behind the gate: new containers join the new networks; the server removes an old network at start once no container is on it (`docker network rm` refuses while in use).
**On a live server.** A container stays on the network it was created on and keeps its proxy.
**Downgrade and trial rollback.** Beyond the gate, the old proxy listens only on `aether-egress`, so new egress sessions lose outbound access; they fail closed (internal network, no route out, `docker_network.go:18-21`). The schema step keeps this out of reach.
**Half-finished.** Both networks exist; both are valid.
**By hand.** An operator who created `aether-agents` with their own subnet or MTU (`docker_network.go:51-52`) keeps it: when it has non-default IPAM and `cloudfield-agents` is missing, the server stays on `aether-agents` and prints `docker network create --driver bridge -o com.docker.network.bridge.enable_icc=false --subnet <subnet> cloudfield-agents` (a subnet that does not overlap the old one).
**What breaks.** Firewall rules keyed on the network name miss new containers; no alias exists for Docker network names.
**Tests.** `internal/runtime/docker_network_integration_test.go` and `internal/egress/proxy_integration_test.go` with one container on each network; `TestIntegrationRestartWork` with an egress session across the switch.
**Cost and risk.** 2 PRs (proxy, then switch). Medium: egress control is a security boundary. Owner decision 16 (rename picked; leaving costs nothing).
**Moves with.** Switch gate.
**Release note.** New sessions use the `cloudfield-agents` and `cloudfield-egress` Docker networks.

### Local images `aether/member-*` -> `cloudfield/member-*`

**Readers.** `LocalOnlyImage` (`docker_image.go:19-25`), `isMemberImage`, the save sweeps (`internal/scheduler/environment_save.go:22-30`, `:199-237`), the VM image source (`internal/vmimage/source.go:23-27`); image-pruning scripts. Contributor tags `aether/browser:test` ... are the source group's.
**Steps.** 1. R1: every reader takes both prefixes. 2. Same PR, behind the gate: saves commit to `cloudfield/pending-member-<id>` and tag `cloudfield/member-<id>`. A member's stored reference keeps the old tag until their next save; the old image is swept as today. Old read forever.
**On a live server.** Running sessions keep their image.
**Downgrade and trial rollback.** An old binary does not treat `cloudfield/member-*` as local. Docker still starts it while the image is on the host (pull only on not-found, `docker.go:176-182`); the VM runtime would fetch `docker.io/cloudfield/member-<id>` unless the base is cached. The schema step keeps this out of reach.
**Half-finished.** A pending tag under either prefix; the sweep removes both.
**By hand.** Nothing.
**What breaks.** A pruning script that spares `aether/*` would delete `cloudfield/*` saved environments.
**Tests.** Environment-save tests in `internal/scheduler`; `make test-kvm` for the VM base from Docker.
**Cost and risk.** 1 PR. Medium: a wrong rule sends a member's image name to a registry. Owner decision 16 (age out picked over retagging, which is a data move).
**Moves with.** Switch gate.
**Release note.** Saved environments are tagged `cloudfield/member-...`; older saves keep their tag until the next save.

### VM units `aether-vm-<key>.service` -> `cloudfield-vm-<key>.service`

**Readers.** The server derives the name (`internal/runtime/vm/unit.go:30`) for `State`, `Stop`, `Start` and the freezer path; the needrestart rule `qr(^aether-vm-)` (`internal/serversetup/needrestart.go:20`, written at `:34`); people with `systemctl list-units 'aether-vm-*'` and `journalctl -u` (`docs/environments.md:365`, `docs/dictation.md:113`). Released servers `v0.10.0` and earlier know only the old name.
**Steps.** 1. R1, PR 1: the VM record gets a `unit` field (old binaries ignore unknown JSON fields); every call uses it, or the old name when empty; needrestart writes `qr(^(aether|cloudfield)-vm-)`. 2. R2, PR 2, behind the gate: VMs started after commit record and use the new name. Old names read forever from old records. The in-between release only puts the record-reading code in production first; a host jumping from `v0.10.0` to R2 is protected by the gate and the R2 schema step, not by R1.
**On a live server.** Live VMs keep their units through the update (`unit.go:20-22`); the new server reattaches by recorded or derived name.
**Downgrade and trial rollback.** Beyond the gate an old binary would see a VM running under the new name as stopped and cold-boot a second VM on the same disks (`internal/runtime/vm/engine.go:395-408`; nothing locks a VM's disks), and rewrite needrestart so the next package upgrade ends new-named VMs. Only the schema step prevents this.
**Half-finished.** A record that says new while the unit did not start reads as stopped, as today; `--collect` frees the name. See both with `systemctl list-units 'aether-vm-*' 'cloudfield-vm-*'`.
**By hand.** Nothing; a hand-written needrestart line (`docs/install.md:164`) is rewritten by the server at start.
**What breaks.** `journalctl -u 'aether-vm-*'` scripts and unit-name monitoring miss new VMs; no alias.
**Tests.** `make test-kvm` with a takeover case modelled on `TestKVMSavesAVMAnOlderServerLeftPaused` (`internal/runtime/vm/kvm_takeover_test.go:21`): a VM left under the old name is found, frozen, saved and stopped; a unit test that a record without `unit` maps to the old name; a `needrestart_test.go` case for both prefixes.
**Cost and risk.** 2 PRs (R1 accept both, R2 switch). High: a mistake boots a VM twice on one disk set.
**Moves with.** Switch gate; `aether.slice` (server host group).
**Release note.** Session VMs run in `cloudfield-vm-<key>.service`; VMs started before the update keep their unit.

### omp broker unit `aether-omp-broker-<id>.service`, token `aether-session`

**Readers.** The broker manager (`internal/ompbroker/broker.go:104`, stopped by name at `:170` and before each start at `:251`); omp reads `OMP_AUTH_BROKER_TOKEN`, any non-empty value (`internal/scheduler/omp_broker.go:70-73`); people in `systemctl list-units` and `env`.
**Steps.** 1. R1, behind the gate: `Stop` stops both names and each start stops both before starting `cloudfield-omp-broker-<id>.service`; new sessions get `cloudfield-session`. The system user `aether-omp` is renamed by the server host group's `migrate-names`, only when no process runs as it.
**On a live server.** A running broker keeps its unit until the account's next broker start stops it; units run as a numeric uid (`broker.go:268`).
**Downgrade and trial rollback.** Beyond the gate an old binary stops only the old name, so two brokers refresh one login; whether that signs a member out is not known. The schema step blocks it.
**Half-finished.** Two units after a crash between stop and start; the next start stops both.
**By hand.** Nothing.
**What breaks.** Unit-name monitoring.
**Tests.** `internal/ompbroker` unit tests with a fake `Units` holding an old-named unit.
**Cost and risk.** 1 PR. Medium: two brokers for one login.
**Moves with.** Switch gate; `aether-omp` user (server host); `/usr/local/libexec/aether/omp`.
**Release note.** omp's auth broker runs as `cloudfield-omp-broker-<id>.service`.

### VM taps `aethervm<n>`, `aethervme<n>`, link `aether-vmproxy` (leave)

**Why leave.** Interface names are at most 15 bytes; `cloudfieldvme16383` and `cloudfield-vmproxy` are 18. The firewall tells egress-controlled VMs apart by tap prefix (`internal/runtime/vm/network.go:33-37`), so a binary that does not know a new prefix loads a table that ignores those taps: egress-controlled VMs reach the internet and cloud metadata is not dropped.
**Rejected.** A short non-brand prefix such as `cfvm`: decision 2 of the rename plan rejected `cf` as ambiguous, and it has the same rollback hole. Owner decision 16.
**Everything else.** Nothing changes; seen in `ip link`. **Cost and risk.** 0 PRs, none. **Release note.** None.

### nft table `inet aether_vm` -> `inet cloudfield_vm`

**Readers.** The server (`network.go:40`); people running `sudo nft list table inet aether_vm` (`docs/environments.md:514`).
**Steps.** 1. R1, behind the gate: load `cloudfield_vm` with the same rules (tap prefixes unchanged) and delete `aether_vm` in the same `nft -f` transaction. Nothing reads the old table afterwards.
**On a live server.** Live VMs are covered at once: rules match by tap name.
**Downgrade and trial rollback.** Beyond the gate the old binary loads `aether_vm` beside the stale `cloudfield_vm`, whose DNS redirect points at the new binary's relay ports (`network.go:183-184`): DNS in VMs fails until a start that knows both. The schema step blocks it.
**Half-finished.** Not possible inside one transaction: one table or the other.
**By hand.** Nothing.
**What breaks.** Scripts running `nft list table inet aether_vm`; no alias.
**Tests.** `network_test.go` (template); `make test-kvm` network tests (`kvm_network_test.go`).
**Cost and risk.** 1 PR. Medium: it is the VM firewall.
**Moves with.** Switch gate.
**Release note.** The VM firewall table is `inet cloudfield_vm`.

### Guest kernel `6.18.63-aether`; VM mounts `aether-home`, `fuse.aether`, `aether-root` ...

Members: `CONFIG_LOCALVERSION="-aether"` (`images/kernel/config-x86_64:6`), `KBUILD_BUILD_USER/HOST=aether` (`images/kernel/build.sh:29`, shown by `/proc/version`); FUSE `aether-home` type `fuse.aether` (`internal/guest/home/fs_linux.go:68`), tmpfs `aether-share` (`internal/runtime/vm/monitor_linux.go:160`), ext4 labels `aether-root`, `-helper`, `-checkout`, `-program`, `-cache`, `-data`, the helper's `/run/aether-guest` (`internal/guest/config.go:35`).
**Readers.** People with `uname -r`, `mount`, `df`, `lsblk -f` in a VM. No program: the kernel is `allnoconfig` with no modules; no code reads labels by `by-label`, `blkid` or `e2label`; the FUSE name and `/run/aether-guest` are the helper's own.
**Steps.** 1. R1, PR 1: next built kernel carries `-cloudfield`. 2. R1, PR 2: new disks get new labels at `mkfs`; a cold-started VM's helper uses new names. The release file `aether-vmlinux-x86_64` is the releases group's.
**On a live server.** Running and restored VMs keep kernel, helper and names; cache and data disks keep old labels (written at `mkfs` only).
**Downgrade and trial rollback.** The old binary installs its own kernel and writes old labels on disks it makes; mixed labels are harmless.
**Half-finished.** None.
**By hand.** Nothing.
**What breaks.** A `df -x fuse.aether` filter inside a session; tools branching on `uname -r` see the same numeric part.
**Tests.** `make kernel`, `make test-kvm`.
**Cost and risk.** 2 PRs (kernel; VM names). Low.
**Moves with.** Nothing.
**Release note.** Session VMs report kernel `6.18.63-cloudfield` and name their mounts `cloudfield-*`.

### `/usr/local/lib/aether`, `/usr/local/libexec/aether` -> `/usr/local/lib/cloudfield`, `/usr/local/libexec/cloudfield`

**Readers.** `DefaultVMKernel` and its `.release` marker (`internal/server/vmruntime.go:18`), the pinned omp (`internal/serversetup/omp.go:21`), `keepKernel` (`cmd/aether-server/vm.go:112-126`); people via `docs/install.md:142` and the removal line `:1417`; configuration management that places a kernel there.
**Steps.** 1. R1, PR 1: install at the new paths; the default kernel and the pinned omp are read at the new path, else at the old one, so a host whose operator set `CLOUDFIELD_NO_UPDATE_CHECK` (or `AETHER_NO_UPDATE_CHECK`, `docs/install.md:867`) keeps its VMs and omp brokers: `ensureVMFiles` returns before installing anything when that variable is set (`cmd/aether-server/vm.go:157-160`), and `vm-kernel` defaults to the compiled path (`cmd/aether-server/main.go:367`; `ServiceDefaults` does not store it, `internal/serversetup/unit.go:31-36`). `vm-kernel` equal to the old default counts as the default (else `keepKernel` treats it as the operator's own and never updates it). 2. R3, PR 2: an old file (with its `.release` marker) is removed only where the new file and its marker are in place; a host with update checks off that never installed the new files keeps the old ones and keeps using them.
**On a live server.** Running VMs have their kernel loaded; cold starts use the new path when it is installed, else the old one.
**Downgrade and trial rollback.** The old binary finds its old path with another release's marker and installs its own kernel, as on any rollback today.
**Half-finished.** A new path without its marker reads as not installed: with update checks on it is installed again; with them off the old file is used.
**By hand.** Uninstall: `sudo rm -rf /usr/local/lib/aether /usr/local/lib/cloudfield /usr/local/libexec/aether /usr/local/libexec/cloudfield`.
**What breaks.** Configuration management that places a kernel at the old path keeps working only if it also sets `vm-kernel`, or until the new path holds one.
**Tests.** `cmd/aether-server` vm tests: with update checks off and only old files, a VM cold-starts and a broker starts; after R3's removal with only old files, nothing is removed; `make test-kvm`.
**Cost and risk.** 2 PRs (R1 new paths with the fallback; R3 removal). Low.
**Moves with.** omp broker.
**Release note.** The guest kernel and pinned omp install under `/usr/local/lib/cloudfield` and `/usr/local/libexec/cloudfield`.

### Hooks and plugins `aether-inbox`, `aether-mailbox`, `aether-status` -> `cloudfield-*`; omp's `aether.ts` (leave)

**Readers.** Gemini (`internal/coordhooks/gemini.json:7`, `/hooks list`, `docs/harnesses.md:564-565`), Copilot (`internal/harness/native.go:97`), OpenCode (`internal/harness/native_opencode.go:105-106`), omp (`extension-module:aether`, `native.go:77-86`); the installer check and hand-install paths (`internal/coordcli/hook_install.go:183-206`, `:282`, `:329`); members' disable lists (`hooksConfig.disabled`, `disabledExtensions`).
**omp: leave `aether.ts`.** omp honours a member's `disabledExtensions: [extension-module:aether]` only through its directory loader, which builds the module id from the file name; that is why the managed launch passes the directory (`internal/harness/native.go:77-81`). A file named `cloudfield.ts` loads as `extension-module:cloudfield`, which the member's opt-out does not match, so the wake extension would load again in every new session. Carrying the opt-out would need the server to resolve omp's settings as omp does (user settings, `config.yml`, the project's `.omp/` files, the active profile, runtime flags); the server's own reader of those files says it cannot ("disabled by inspected settings; runtime overrides unverified", `internal/coordcli/hook_install.go:204,282,417-418`). So the managed omp file and its hand-install name stay `aether.ts`; a person meets it only in an omp extension load error. Rejected: renaming it with emulated opt-outs, which turns a missed opt-out into an extension the member switched off running again.
**Steps.** 1. R1, PR 1: an old-name disable counts as a disable of the new name for Gemini (`hooksConfig.disabled`) and Copilot, where the server can read the list reliably (Not known below); the installer recognizes both file names. 2. R1, PR 2: managed launches write `cloudfield-inbox`, `cloudfield-mailbox`, `cloudfield-status`, and `cloudfield.ts` for pi, which is passed the file by explicit path (`native.go:77`; whether pi keys an exclusion on the file name is in Not known); docs give the new hand-install names. A name whose disable cannot be carried reliably stays, as omp's does. Old names recognized forever.
**On a live server.** Live sessions keep the plugin they loaded.
**Downgrade and trial rollback.** Old managed names return for new launches; nothing persists.
**Half-finished.** None.
**By hand.** Nothing.
**What breaks.** Without PR 1, a rename turns a disabled hook back on; that is why omp's file stays. Hand copies under old file names keep loading; duplicates are prevented by `AETHER_NATIVE_HOOK_OWNER` (`internal/coordhooks/pi.ts:31`), which stays.
**Tests.** `make test-native-hooks` (`Makefile:346`); `hook_install` tests for both names.
**Cost and risk.** 2 PRs. Medium: a missed disable re-enables a hook.
**Moves with.** `aether-internal`.
**Release note.** Cloudfield's agent hooks are named `cloudfield-inbox` and `cloudfield-mailbox`; a disabled `aether-inbox` stays disabled.

### `/home/aether`, user and group `aether`, `/etc/sudoers.d/aether` -> `/home/cloudfield`, `cloudfield`

**Readers.** `HomeDir` and the path checks (`internal/harness/harness.go:216-217`, `:919-939`); `UserScript` (`internal/runtime/session.go:52-61`), used when a non-root image has no passwd entry; people with `$HOME`, `whoami`, the prompt; workspace variables such as `CODEX_PATH=/home/aether/...` (`docs/harnesses.md:303`); absolute paths agents persisted.
**Steps.** 1. R1: new containers mount the home at `/home/cloudfield`, add user and group `cloudfield`, write `/etc/sudoers.d/cloudfield`, and link `/home/aether -> /home/cloudfield`, kept forever. Path checks accept both prefixes forever.
**On a live server.** Old containers keep `/home/aether`. Paths a tool writes as `/home/cloudfield/...` do not resolve in an old container until it is recreated. The path is in the fingerprinted spec, so a kept non-root terminal is recreated once.
**Downgrade and trial rollback.** Containers the old binary makes lack the link, so paths written as `/home/cloudfield/...` break there.
**Half-finished.** None on the host; the mount is per container.
**By hand.** Nothing.
**What breaks.** A Dockerfile or setup script that runs `chown /home/aether` follows the link and changes the mounted home.
**Tests.** Unit tests for `HomeRelative` and the path check; `internal/runtime/docker_integration_test.go` with a non-root image checking `$HOME`, `whoami` and the link.
**Cost and risk.** 1 PR. Medium: the recreated terminal and cross-generation paths. Owner decision 16 (rename with link picked; `ls /home` still shows `aether`).
**Moves with.** `~/.aether`.
**Release note.** In images whose user is not root, the home is `/home/cloudfield`; `/home/aether` links to it.

### `~/.aether/` in member homes -> `~/.cloudfield/`

**Readers.** `internal/memberhome/image.go:22`, `terminal_file.go:21`, `internal/scheduler/environment.go:744-745`, the reference checks (`internal/scheduler/image.go:125`, `:134`, `:159`, `:202`); agents reading pasted image paths; members' `.gitignore` lines.
**Steps.** 1. R1: new pastes and account mounts use `~/.cloudfield/...`; reference checks accept both; existing files stay; both read forever.
**On a live server.** Live sessions keep their mounts and references.
**Downgrade and trial rollback.** The old binary writes `~/.aether` again and rejects references to `~/.cloudfield/...` a resumed agent repeats.
**Half-finished.** None.
**By hand.** Optional: `rm -rf ~/.aether` once it holds nothing wanted.
**What breaks.** `.gitignore` lines with `.aether/` in members' repositories stop covering new pastes.
**Tests.** Image reference tests in `internal/scheduler`.
**Cost and risk.** 1 PR. Low.
**Moves with.** `/home/aether`.
**Release note.** Pasted images and files go to `~/.cloudfield`.

### Switch gate (no name)

**Readers.** Every host-side rename above: VM units, broker units, networks, image tags, nft table, and the server host group's data layout.
**Steps.** 1. R1: new host names are written only after `trial.Commit` (`main.go:521-539`); before it the binary reads both and writes old. A start that is not a trial writes new names at once. 2. Each release that starts writing such a name carries a schema migration; if none is due, the switching PR adds one recording the switch. 3. The per-container choice and the after-fingerprint rule above.
**On a live server.** Nothing visible; a trial that fails before commit leaves only old names.
**Downgrade and trial rollback.** Covered: rollback happens before commit; `--allow-downgrade` and hand-placed binaries meet the schema refusal. Every stable since `v0.8.7` moved the schema (113, 114, 120), so this blocks nothing already allowed.
**Half-finished.** A crash before commit is a trial boot; the trial's own rules restart or roll back.
**By hand.** Nothing.
**What breaks.** An operator who downgrades below a switching release after its update committed must restore a database backup taken before that update with the binary, as for any schema change: `Commit` removes the trial's `aether.db.pre-update` (`internal/serverupdate/trial.go:409-419`), which only the automatic rollback before commit restores.
**Tests.** `internal/serverupdate/trial_test.go`: the gate stays closed until `Commit`. `TestIntegrationRestartWork` starts builds by hand with no swap record (`internal/server/restart_work_integration_test.go:46-54`), so every start there is not a trial, and the upgrade test skips the staged trial (`upgrade_release_integration_test.go:26-31`); neither can test the gate. A new integration case stages a real update (`serverupdate.Stage`, leaving a `verifying` `swap.json` and a snapshot) so the second build boots as a trial, launches a session before the commit and asserts old host names, kills the build before it commits, lets the rollback run, and asserts the previous binary finds no new name; a second run lets the trial commit and asserts the next session gets new names.
**Cost and risk.** 1 PR. Medium: it touches the update trial.
**Moves with.** Every host-side rename.
**Release note.** None of its own.

### Owned by other groups

`aether.slice` (server host, owner decision 4); system user `aether-omp` (server host, `migrate-names`); signing key file and title (git); label `aether.test` and `--- AETHER ATTACHMENTS ---` (source); MCP server name and tools (connectors; they stay, decision 8); `ghcr.io/3xdevops/aether-standard`, `aether-browser` (releases); SSH subsystems and banner (edge, left).

### Stays: only programs read these

| Name | Why it stays | To ever see it |
| --- | --- | --- |
| `aether.guest.v1` (`internal/guest/guestpb/guest.proto:6`) | Server-helper wire name; renaming bumps `Protocol` (`internal/guest/client.go:27`) and every saved VM with an older helper needs a cold start | Capture a VM's vsock gRPC traffic |
| Kernel arguments `aether.*` (`internal/guest/config.go:212-221`) | A restored helper ignores keys without its prefix; both spellings would spend the 2047-byte command line | `cat /proc/cmdline` in a VM |
| virtio-fs tag `aether` (`config.go:25`, `internal/runtime/vm/engine.go:578`) | Server and helper must agree, including on restore | `ps -eo args` on the host shows `--fs tag=aether,...` |
| ACP names `_aether/keeper/*`, `_aether/delivery`, `_aether_model` ... (`internal/acpkeeper/protocol.go:26-42`, `internal/acphost/items.go:350`) | Keepers outlive server restarts; stored items are parsed by prefix | Read an ACP adapter's debug log |
| Plugin markers `aether-mailbox-pending`, `aetherMailbox`, `Symbol.for('aether.opencode.*')` ... (`internal/coordhooks/omp.ts:18-28`, `pi.ts:24-28`) | Hand and managed copies must agree within one process | Open an omp, pi or opencode session export |
| Helper variables `AETHER_NATIVE_HOOK_OWNER`, `AETHER_STATUS_OWNER`, `AETHER_BROWSER_CREATION_KEY` ... | Hand copies in homes read the first directly (`pi.ts:31`); the rest are set and read by one release (`internal/envname/readers_test.go:21-37`) | `env` in the agent's shell tool |
| Browser companion `/aether-control`, `/opt/aether-browser`, `X-Aether-Metadata` ... | Baked into the browser image, which can be pinned to another release (`cmd/aether-server/main.go:317-322`) | `docker inspect` a browser companion |
| `/opt/aether-assistant` (`internal/scheduler/assistant_container.go:29`) | The assistant's agent installs live there; moving means reinstalling | `docker exec` into the assistant container |
| Scratch names `/tmp/.aether-devexec-*`, `.git/index.aether`, `.aether-file-*`, `aether-server-<digest>` ... | One program writes and reads each; renaming `.aether-file-` makes an old diff watcher show temp files (`internal/gitengine/diffwatch.go:318`) | `ls -a /tmp` in a session; `ls` the data directory |
| Session hostname | Holds no aether name: `run-<id>` in a VM (`engine.go:519`), the container ID in Docker | `hostname` in a session |

### Stays: would become a different thing

None in this group.

### Text that still says aether

Code, 18 lines, fixed by the copy sweep: `internal/scheduler/supervisor.go:138,140,169` (`[aether] harness exited ...`, in every session terminal; part of the container command, so it ships with the other-paths PR); `internal/runtime/mounts.go:103,126,213`; `internal/codexapp/launch.go:73`; `internal/runtime/vm/monitor_linux.go:36`; `internal/runtime/vm/dictation.go:39`; `internal/egress/proxy.go:98` (an agent's HTTP 502 body); `internal/coordhooks/pi.ts:47,52`, `omp.ts:58`, `opencode-v1.js:51`; `internal/agentstatus/opencode-status-v2.js:27`, `status.ts:21`; `internal/ompbroker/broker.go:249`; `internal/dictation/engine_linux.go:22`. Not copy: the slice `Description=`, compared byte for byte (`internal/serversetup/unit.go:103-105`, `:122-133`).

Docs (`git grep` over `docs/*.md` without `docs/plans/`), each line changed in the PR that renames its name: `aether-internal` 59; `/run/aether` 30; other session paths 30; `AETHER_*` session variables 21; `/opt/aether` 18; `.aether/` 15; `aether-vm-` 14; `/aether-cache` 11; kernel and VM mounts 10; `aether.managed` 6 (stay, labels are left); install paths 6; networks 5; taps and table 5; `/home/aether` 3; broker units 2; hook names 2; container and volume names 1; member images 1.

### Not known

- Who owns the Docker Hub namespace `cloudfield` (an old binary's VM runtime would pull `docker.io/cloudfield/member-<id>`): it is registered with 0 public repositories (`hub.docker.com/v2/users/cloudfield/`, 2026-12-03, review 02); Docker Hub does not show the owner.
- Whether the server can read Gemini's `hooksConfig.disabled` and a Copilot disable list (if Copilot has one) reliably, and whether pi keys a resource exclusion on the extension's file name: read each tool's settings resolution in hooks PR 1; a name that cannot be carried stays `aether-*`, as omp's file does.
- Whether omp's providers rotate refresh tokens, which decides what two brokers for one login do: read the providers' token rules.
- Whether omp, pi or opencode persist the mailbox marker in their session files: export a session after a wake and read it.
- Whether a kept terminal that is running is re-fingerprinted on reattach (`startOrCreateTerminal` checks only on start, `terminal.go:351`): read the reattach path.
- Whether any workspace mounts to `/opt/cloudfield` or `/run/cloudfield` today (they become refused): query stored workspace mounts on a server.
- How much the Go build cache rebuilds after the cache path moves: time a build in a session before and after.
- How many containers made before `v0.8.7-beta.15` still run (they lack `cloudfield-internal`): on a server, `docker ps -q --filter label=aether.managed=true | xargs docker inspect --format '{{.Name}} {{range .Mounts}}{{.Destination}} {{end}}' | grep -v cloudfield-internal`.

## Releases and updaters

Today every file on a release page is `aether-*` except `checksums.txt`,
session images are `ghcr.io/3xdevops/aether-*`, the installers' help names
`AETHER_*`, and an outdated client is told to run `aether update`. After R1
the page lists `cloudfield-*` files beside old-name copies, images are
`cloudfield-*`, help and hints say `cloudfield`; after the floor (decision 6)
only `aether-release.json` and its `.sig` keep the old name.

Line numbers are from `main` at `204dfacdd`. **B** is the last release that
publishes old-name copies; **the floor** is the release after it.

### 15 release files `aether-*` -> `cloudfield-*`

`aether-{linux,darwin}-{amd64,arm64}`, `aether-windows-{amd64,arm64}.exe`,
`aether-server-linux-{amd64,arm64}`, `aether-edge-linux-{amd64,arm64}`,
`aether-desktop-windows-{amd64,arm64}.zip`, `aether-android.apk`,
`aether-android.aab`, `aether-vmlinux-x86_64` become `cloudfield-*` with the
same suffixes. A person meets them on the release page, in download URLs and
`checksums.txt`, and types them from `docs/install.md:368-381` and
`docs/edge.md:1021,1024,2041`.

**Readers.**

| Files | Reader (compiled-in name) | Asks which release |
| --- | --- | --- |
| 6 CLI binaries | every installed CLI updater: `"aether"` + `-GOOS-GOARCH[.exe]` (`internal/selfupdate/update.go:129-132,178-193`); `Check.Asset` (`check.go:80,316`) | its server's tag (`cmd/aether/update.go:91`), else its channel pointer, else Latest |
| 2 server binaries + CLI beside them | server updater (`internal/serverupdate/apply.go:384`) | channel pointer, or Latest before `v0.8.7` |
| 6 CLI binaries + `aether-android.apk` | server preflight refuses a release lacking any (`internal/serverupdate/preflight.go:26-31`) | same |
| `aether-android.apk` | every release-signed Android app (`android/app/src/main/kotlin/io/aether/android/UpdateTarget.kt:62`); no Play listing yet (`docs/install.md:463`) | its server's tag |
| 2 desktop zips | the CLI of the same version (`cmd/aether/gui_build.go:176`, `internal/localops/desktop_prebuilt.go:40`) | its own version only |
| kernel | the server of the same version (`internal/serversetup/vmhost.go:22,196-205`) | its own version only |
| `.aab` | the owner, by hand, for Play (`android/listing/README.md:49`) | any |
| 2 edge binaries | people and their scripts following `docs/edge.md:1021-1024,2041` | any |
| all | `scripts/install.sh:338-339` (fallback scan `:660-690`), `scripts/install.ps1:1209`; served from `main`, so only saved copies are old readers | Latest, else newest complete of the newest 100 |
| all | `scripts/publish-release.sh:251-264`, `.github/workflows/release-build.yml:1091-1099` | the release being built |

An updater builds the URL from the name (`internal/selfupdate/manifest.go:186-192`)
and GitHub has no asset alias, so an old name costs a second upload. The
signed manifest can list both sets: installed updaters check `assets` entries
only for SHA-256 and size (`manifest.go:307-314`, same at `v0.8.7-beta.14`)
and let unknown keys pass (`canonicalKeys`, `manifest.go:338`). Desktop zips,
kernel and `.aab` have no older reader and switch at once. Eleven need
old-name copies: six CLI, two server, the APK, and the edge pair (scripts
fetch it by name).

**Steps.**

1. R1, PRs 1, 2, 4, 5: every reader takes the new name when the release's
   manifest lists it, else the old: `updateBinaries` (the file it writes
   keeps its real name), `Check.Asset`, preflight (either name satisfies),
   `DesktopAssetName`, `KernelAsset`, `install.sh`, `install.ps1`. The Android
   apps have no manifest and each fetches its own file: the
   `ai.cloudfield.android` app `cloudfield-android.apk`, the
   `io.aether.android` app `aether-android.apk`, chosen by build flavor in
   `UpdateTarget.kt` (`:62`). The old app links to the new one only from its
   move banner: Android checks the signing key only when a package updates
   over itself, so an Update that fetched the other package would install a
   second, signed-out app without saying why (Android section, decision 9).
   R1 also reads a second set of channel pointers.
2. R1, PR 3: the release run publishes the 15 `cloudfield-*` files and the
   eleven old-name copies, lists both in the manifest and `checksums.txt`,
   and writes both pointer sets. Under decision 9 (a), `aether-android.apk`
   is the `io.aether.android` build, not a copy.
3. When R1 is published, PR 6: docs name the new files.
4. Floor (outside, decision 6), PR 7: copies stop; the old pointer set stays
   at B, so a server from `v0.8.7` on steps to B, which reads the new names
   and pointers; the server's refusal of a client older than R1 names the
   two-step update.
5. Old names are read forever: new updaters still install, downgrade to and
   roll back to older releases, whose manifests list only old names.

**On a live server.** An automatic update from `v0.10.0` to R1 runs
`v0.10.0`'s updater, which fetches the old-name copies from R1: today's
update. No file on disk changes name; sessions run through the restart and
see nothing. Linked clients are refused until they update, also from the
copies.

**Downgrade and trial rollback.** The rollback renames `<path>.prev` back
(`internal/serverupdate/trial.go:157`) and downloads nothing. A downgrade by
R1 or later reads the older manifest and uses old names; the schema still
blocks most server downgrades (`preflight.go:117-119`), and a host whose real
binaries moved refuses a release older than R1 (server-host PR 2). A CLI
forced below R1 updates again only while copies are published; after the
floor its server's refusal names the two-step command.

**Half-finished.** Every download is verified before any binary is replaced
(`update.go:141-150`). A run that uploads part of the copies fails
`publish-release.sh`'s diff against the manifest and stays a draft; no pointer
moves. A run that moved one pointer set and failed before the other: re-run
the failed job (see Not known). A floor run that moved the old set past B
cannot be moved back by `publish-pointer.sh`, which refuses a lower release
(`:3-4`): an admin uploads B's `pointer-<channel>` artifact pair
(`release-build.yml:1196`, kept 90 days) with
`gh release upload channels <pair files> --clobber`.

**By hand.** Nothing while copies are published. After the floor, for an
install that missed the window: server from `v0.8.7` on, nothing; older
server, `sudo aether-server update --version <B> && sudo cloudfield-server update`;
CLI, what its server's refusal prints,
`cloudfield update --version <B> && cloudfield update`, with `aether` in
place of `cloudfield` where `cloudfield` is not found (a client version
does not prove the link exists: see `aether update` in refusals and hints)
and always before `v0.8.7-beta.15`; Android app older than R1 (its Update button opens a 404),
open `https://github.com/3xDevOps/cloudfield/releases/latest` on the phone
and install `cloudfield-android.apk`.

**What breaks.** A script that downloads `aether-linux-amd64` or
`aether-edge-linux-<arch>` works for tags up to B, then 404; the desktop zip,
kernel or `.aab` by old name 404 from R1. A saved old `install.sh` installs
the newest release that has its names (B, while B is among the newest 100).
No alias covers a GitHub asset.

**Tests.** `internal/selfupdate` (`update_test.go`, `check_test.go`,
`pointer_test.go`) against releases with old names only, both, new only:
pick new, fall back, name the missing file. `internal/serverupdate/preflight_test.go`,
`UpdateTargetTest.kt`, `scripts/publish-release-test.sh`,
`scripts/publish-pointer-test.sh`, `scripts/nightly-prune-test.sh` (never
prune what a frozen pointer names), `scripts/install-test.sh`,
`scripts/install-test.ps1`, `scripts/update-smoke.ps1` (`windows-install.yml:304`;
its fake release gets both sets). Added: after the first dual nightly, install
`v0.10.0` with `install.sh --version v0.10.0` in a scratch VM and update to
that nightly, the only test of installed updaters against a real signed
release. `CLOUDFIELD_UPGRADE_FROM` (today `AETHER_UPGRADE_FROM`,
`internal/server/upgrade_release_integration_test.go:24`) skips the
release's own update path (`:31-33`); restart acceptance
(`docs/testing.md:299`) is unaffected: no session name changes.

**Cost and risk.** 7 pull requests. **High**: other people's installed
software must follow, and after the floor an unattended install is fixed by
hand.

1. `feat(selfupdate)`: pick each release file's name from the signed manifest (R1).
2. `feat(android)`: update each app from its own file, the new id from `cloudfield-android.apk` and the old from `aether-android.apk` (R1).
3. `build(release)`: publish `cloudfield-*` files and old-name copies of eleven (R1).
4. `feat(selfupdate)`: follow a second set of channel pointers written beside the first (R1).
5. `feat(install)`: install whichever names a release publishes (R1).
6. `docs`: name the new files in `docs/install.md`, `docs/edge.md`, `README.md`, `CONTRIBUTING.md`, `android/listing/README.md` (R1).
7. `build(release)!`: stop the old names, freeze the old pointers at B, name the two-step update (outside).

**Owner decision 6** sets the floor. Measured with
`gh release view v0.10.0 --json assets`: 18 files, 667 MB; the eleven copies
add 400 MB (nine updater files 369 MB, edge pair 31 MB), 29 files. Pick (b):
90 days of R1 or later on stable, then 30 days of flat old-name download
counts. Rejected (a), never stop: nothing breaks, but `aether-*` stays on
every page and every release carries 400 MB more.

**Moves with.** Decision 7, `checksums.txt` lines, the second pointer set,
the update command text, the edge command name, decision 9.

**Release note.** R1: "Release files are now named `cloudfield-*`; installed
updaters keep fetching the `aether-*` copies, published until the floor."
Floor: "Releases from <tag> publish only `cloudfield-*` files; an install
older than R1 updates in two steps, see `docs/install.md`."

### `aether-release.json`, `aether-release.json.sig` (leave)

**Readers.** Every installed CLI and server updater by compiled-in name
(`internal/selfupdate/manifest.go:26`); every deployed edge image's
`release-check` (`cmd/aether-edge/main.go:52`, run by `scripts/edge-update.sh`);
`install.sh:674-675`; `publish-release.sh:16,260-268`, `nightly-prune.sh:55`;
people following `docs/install.md:1325-1337`. The signature covers the bytes
only, so a copy under a new name would verify with the same `.sig`.

**Why leave.** If renamed and dropped at the floor: installs before `v0.8.7`
take the Latest path, where a missing manifest is `ErrNoRelease`
(`manifest.go:229-239`), shown as "up to date" with no message
(`selfupdate/check.go:318`, `serverupdate/check.go:209`), and no fix reaches
their code; installs from `v0.8.7` on get "release <tag> has no signed
aether-release.json ...: it predates signed releases ..." (`pointer.go:209`,
`manifest.go:49,271`), which is wrong; self-hosted edges on pre-R1 images
fail `release-check` and stop updating. Kept, every stranded install fails
loudly: "release <tag> does not publish aether-linux-amd64" (`manifest.go:207`).
**Owner decision 7**, pick (a) keep. Rejected (b), `cloudfield-release.json`
from R1 and the old pair dropped at the floor: 1 more pull request and the
three failures above.

Steps, live server, downgrade, half-finished, by hand, what breaks, tests:
nothing changes. Cost 0, risk none. Moves with the floor. Release note: none.

### `checksums.txt`, `stable.json`, `beta.json`, `nightly.json` (leave)

No `aether` in the names (`internal/selfupdate/pointer.go:42`). `checksums.txt`
lists both sets during the window, `cloudfield-*` after. The pointers gain a
second set (PR 4 above); the old set freezes at B (PR 7). `nightly-prune.sh`
keeps the releases the pointers name (`:45-46`) and must read both sets.
Cost 0 here; nothing by hand; no release note.

### Images `ghcr.io/3xdevops/aether-standard`, `aether-browser` -> `cloudfield-standard`, `cloudfield-browser`

Met in `docker ps`, `docker images`, the `--standard-image` default in
`cloudfield-server serve -h` (`cmd/aether-server/main.go:315`), the
`browser-image` default in `docs/install.md:605`, `docs/environments.md:40`,
and the Packages list.

**Readers.** Each server pulls `<repo>:<its own version>`
(`internal/server/server.go:62`, `internal/server/browser_config.go:5`), so
every release already changes the reference. Across versions: the sweep of
unused tags, default repositories only (`internal/scheduler/environment_save.go:256`);
`scripts/nightly-prune.sh:30`; the manifest `images` keys (class b below);
outside the product, registry mirrors, allow-lists, `FROM ...:latest`, an
operator's `--standard-image` pin.

**Steps.**

1. R1, PR 1: the release pushes each image to both repositories with the same
   index digest, attests both, and pulls both new images anonymously before
   "Publish the GitHub release", failing if it cannot.
2. R1, PR 2: the server pulls `cloudfield-*:<its version>` and sweeps both
   repositories. PR 1 merges first.
3. Floor (decision 6): the old path stops receiving pushes; old tags are
   never deleted. The fallback that pulls the `aether-*` twin at the
   approved digest when the `cloudfield-*` pull fails is removed here.

**On a live server.** Sessions started before the update keep their
containers on `aether-standard:<old>`; Docker refuses to remove an image in
use, so the sweep keeps that tag (`environment_save.go:254-255`). New
sessions pull `cloudfield-standard:<R1>`.

**Downgrade and trial rollback.** The old binary pulls `aether-standard:<old>`,
still in the registry; it sweeps only the old repository, so
`cloudfield-standard:<R1>` stays on disk until the next update.

**Half-finished.** The trial does not pull images, so a server could commit
an update whose image it cannot pull; PR 1's anonymous pull keeps such a
release unpublished. A new GHCR package may start private (the existing
warning for `aether-edge`, `release-build.yml:552`).

**By hand.** The owner, once, at the first nightly that pushes them: for each
new package, Package settings -> Change visibility to Public, and Manage
Actions access as for the old packages (`CONTRIBUTING.md:847-848`).

**What breaks.** A `--standard-image` pin keeps its tag and works. A mirror or
allow-list keyed on `aether-*` refuses the R1 pull, and new sessions fail to
start until the operator adds the new name. `FROM ...aether-standard:latest`
stops moving at the floor. The dual push covers only pulls of the old name.

**Tests.** `internal/scheduler` sweep tests: both repositories swept, in-use
and pinned tags kept. The pull gate runs at the first nightly.
`make test-integration` and `make test-e2e` use local images; `vm.mk`
(`KVM_IMAGE`) and `Makefile` (`AGENTS_BASE`) switch to the new name. Restart
acceptance adds a session from before the restart that keeps its old image.

**Cost and risk.** 2 pull requests, R1. **Medium**: a move with a fallback;
outside mirrors must follow.

1. `build(release)`: push and attest the standard and browser images under both names; refuse a release whose images are not public.
2. `feat(server)`: pull the release's images as `cloudfield-*` and sweep both names.

**Moves with.** Manifest `images` keys; `nightly-prune.sh:30` prunes old and
new packages. The edge image moves in the Edge section (both paths, no end
date).

**Release note.** "Session images are now `ghcr.io/3xdevops/cloudfield-standard`
and `cloudfield-browser`; allow them in any registry mirror."

### Installer variables `AETHER_VERSION`, `AETHER_BIN_DIR`, `AETHER_COMPONENTS`, `AETHER_ROLE`, `AETHER_REPO`, `AETHER_BASE_URL` (alias and stop)

**Readers.** Both names are read, `CLOUDFIELD_*` first (`scripts/install.sh:31-36`,
`scripts/install.ps1:1119-1127`). The old names are printed by
`sh install.sh --help` (`install.sh:113-114`, header `:11-16`) and
`Get-Help install.ps1` (`install.ps1:22,27,32`), and set by provisioning
scripts and other people's pages.

**Steps.** R1 (main), one PR: help and header name `CLOUDFIELD_*` and say once
that `AETHER_*` is still read. Both read forever (frame rule 4): no fix
reaches provisioning scripts on other machines, and dropping the old name
would silently install the wrong version or into the wrong directory.

**On a live server**: nothing; the scripts run only when a person runs them.
**Downgrade and trial rollback**: unaffected. **Half-finished**: not
possible, help text only. **By hand**: nothing. **What breaks**: nothing;
`curl ... | AETHER_VERSION=... sh` keeps working. **Tests**:
`scripts/install-test.sh`, `scripts/install-test.ps1` already cover both
names; upgrade and restart suites not touched.

**Cost and risk.** 1 pull request, R1 (main). **Low**: an alias.
1. `fix(install)`: name the `CLOUDFIELD_*` variables in the installers' help.

**Moves with.** The help lines naming commands (`install.sh:101-107`), which
follow the client and server-host command names.

**Release note.** "The installers' help names `CLOUDFIELD_VERSION` and its
siblings; the `AETHER_*` names still work."

### `aether update` in refusals and hints -> `cloudfield update`

`protocol.UpdateCommand` (`internal/protocol/protocol.go:206`) goes into the
`-32005` refusal's `data.command` and `message`, with "Android: install the
latest aether-android.apk" (`:238-240`), built by the server
(`internal/sshd/clientgate.go:78`) and the CLI (`internal/cli/link.go:215`).
Binaries print it about themselves at `cmd/aether/update.go:455-464`,
`cmd/aether/status.go:178`, `internal/localgw/update.go:348`,
`internal/serverupdate/serverupdate.go:82` and the dashboard's
`manualCommand()` (`web/src/store/updates.ts:261`). The CLI matches the
server text "aether server update" (`cmd/aether/register.go:84`; client's
row, folded here).

**Readers.** People on a client older than its server; every client prints
the server's message verbatim (`internal/cli/channel.go:301-304`). The
command must exist there, and a client's version does not prove that
`cloudfield` does. `selfupdate.Link` makes the `cloudfield` link
(`internal/selfupdate/links.go:22`; `cloudfield.cmd` on Windows) from
`v0.8.7-beta.15` on, but a client calls it only when that binary updates
itself (`aether update`: `linkBinaries` and `reportBinary` in
`cmd/aether/update.go`; the dashboard's Update: `internal/localgw/update.go`); `scripts/install.sh` makes it from `v0.9.0-beta.3` (the `for
pair in aether:cloudfield ...` loop, absent at `v0.9.0-beta.2`). So a
client at `v0.8.7-beta.15` or later has no `cloudfield` when an older
updater carried it there and it has not updated itself since, or when an
`install.sh` from before `v0.9.0-beta.3` installed it. Rule (decision of
2026-12-03 on #1622): a refusal always names a command that works on the
machine that reads it.

**Steps.** All R1 except the last:

1. The server's refusal to a client whose banner version is
   `v0.8.7-beta.15` or later names `cloudfield update` first and then
   `aether update` for when `cloudfield` is not found; to an older or
   unversioned client (`legacyClientVersion`, `clientgate.go:25,72`) it
   names `aether update` only. `data.command` is `aether update` for every
   client, the one command every client has. The Android clause becomes
   "Android: Update in the app".
2. A binary naming itself says `cloudfield` when the `cloudfield` beside
   it is ours: a link that resolves to the running binary (the check
   `linksTo` makes in `links.go`; `Beside` alone, `links.go:29`, finds any
   file of that name, and `Link` leaves another program there alone), or
   on Windows the `cloudfield.cmd` shim `Link` writes; else `aether`. The
   local gateway passes its choice to the dashboard. This check runs on the
   machine that reads the text, so it needs no fallback.
3. `register.go` matches "aether server update" and "cloudfield server
   update" before server-host changes that wording.
4. Floor (outside): release files PR 7 adds the two-step text, under the
   same rule as step 1.

**On a live server**: only refusals sent after the restart change; sessions
see nothing. **Downgrade and trial rollback**: the old server sends
`aether update` again, which exists on every client. **Half-finished**: not
possible, text only.

**By hand.** A client without the link that tries `cloudfield update`
first gets `cloudfield: command not found`; the refusal's next command,
`aether update`, works and makes the link. One troubleshooting line in
`docs/install.md` says so.

**What breaks.** A script that greps for "aether update" still matches the
refusal of a newer server, but not the text a binary prints about itself
once it finds the link. No alias covers a grep.

**Tests.** `internal/protocol` and `internal/sshd` client-gate tests for a
client below, at and above `v0.8.7-beta.15` and with no version (at and
above: both commands, `cloudfield update` first; `data.command` `aether
update` for all); `cmd/aether` tests with the link, without it, and with
another program at `cloudfield`; a case that must fail first,
`foreign-cloudfield-on-path` (review of #1676, round 2, omp 3): both names
installed together and an unrelated `cloudfield` earlier on `PATH`, where
the hint must not name a command that runs the other program; and
register tests for both strings; the dashboard update-gate test. Samples at
`CONTRIBUTING.md:245` and `docs/install.md:1284` change with it. Upgrade
and restart suites not touched.

**Cost and risk.** 2 pull requests, R1. **Low**: text chosen by the reader's version.

1. `fix(server)`: tell an outdated client the update command it has.
2. `fix(cli)`: print `cloudfield update` where the `cloudfield` command exists.

**Moves with.** The floor's two-step text; the `systemctl ... aether-server`
half of `serverupdate.go:82` (server-host).

**Release note.** "An outdated client is told to run `cloudfield update`,
or `aether update` where `cloudfield` is not found; clients from before
v0.8.7 still see `aether update` only."

### Windows `aether.exe.old`, `OriginalFilename: aether.exe` (leave; Laptop row)

Both follow the real file `aether.exe`, which stays (decision 5).
`aether.exe.old` is `<real file>.old` (`internal/selfupdate/selfupdate.go:159`),
seen in the install folder after an update (`docs/install.md:335-336`) and
removed at the next start. `OriginalFilename` (`packaging/windows/versioninfo.json:16`)
shows in Properties -> Details and must name the file on disk. If decision 5
moves the real file, both follow in client's PR. Cost 0 here.

### Stays: only programs read these

| Name | Why it stays | To ever see it |
| --- | --- | --- |
| manifest `images` keys `aether-browser`, `aether-standard`, `aether-edge`, `edge.image` (`manifest.go:126,129`; `release-build.yml:987`) | not staying: renamed in images PR 1 at no risk; only `release-manifest` (`main.go:145`) and `release-edge` (`main.go:86`) check them | open `aether-release.json` from a release page |
| `InternalName: aether` (`versioninfo.json:15`), `assemblyIdentity io.aether.client` (`packaging/windows/aether.manifest:3`) | not staying: renamed free in source's build-only PR; installed exes keep theirs | `(Get-Item aether.exe).VersionInfo`, or a resource viewer |
| process names `aether`, `aether-desktop` in `install.ps1` (`:745,770`) | must match the running exe names | read the script |
| installer test seams `AETHER_TTY`, `AETHER_UNIT_PATH`, `AETHER_SYSTEM_BIN_DIR`, `AETHER_LATEST_URL`, `AETHER_API_URL`, `AETHER_INSTALL_UNSET` | set only by the install tests; undocumented | read `install.sh:48-50`, `install.ps1:1067,1151,1153` |
| `AETHER_BIN` set by `install.ps1` for `gui build` | `-Version <tag>` may install a CLI from before `internal/envname`, which reads only `AETHER_BIN` | Process Explorer on the installer's child |
| `AETHER_KEEP_OLD` | the Windows updater sets it on its own child and reads it back (`selfupdate.go:224,260`) | Process Explorer during an update |
| temp names `.aether.update-*`, `.aether.install.<pid>`, `.aether-update-probe-*`, `.aether-install-<guid>[.tmp]` | removed by the run that made them | `ls -a` of the binary directory or `%TEMP%` after a killed run |
| `update.json`, `update.json.lock` | no `aether` in the name | `ls` of the CLI config directory |
| signature format and key lists | bare ed25519 over the bytes, no name | the error "is not signed by a trusted release key" |
| CI secrets `AETHER_RELEASE_SIGNING_KEY`, `AETHER_NIGHTLY_SIGNING_KEY` | read only by CI; renaming means re-creating secrets in two environments | repository Settings -> Environments |
| `aether-android.jks`, `dist/aether-android-{unsigned,debug}.apk` | built and read inside CI or a checkout (local test tags move with source) | `make android` |

### Stays: would become a different thing

| Name | Why it stays | To ever see it |
| --- | --- | --- |
| `3xDevOps/Aether` compiled into releases before `v0.8.7`, and the old install one-liner URL | compiled into installed binaries and copied into other people's pages; GitHub's redirect keeps both working; the name must never be created again | `curl -sI https://github.com/3xDevOps/Aether/releases/latest` (301) |

### Text that still says aether

11 lines in 4 files, fixed by the copy sweep: `$env:TEMP\aether-install.ps1`
at `README.md:52-53`, `docs/install.md:291-292`, `docs/quickstart.md:45-46`
(6); scratch files `aether-release.pub`, `aether-release.sig.bin` at
`docs/install.md:1328,1333-1335` (4); `# Aether installer` at
`scripts/install.sh:2` (1). Lines naming release files change in release
files PR 6. `docs/testing.md:425-429` keeps its names: it downloads
`v0.9.0-nightly.21`, whose files never change name.

### Not known

- How GitHub lists 29 assets: the first dual nightly's page.
- Whether a new GHCR package starts private: images PR 1's pull at the first
  nightly reports it.
- How many installs run each old version: no telemetry; old-name download
  counts (`gh release view <tag> --json assets`) once CI fetches only new names.
- Publish time with copies: one sample, 47 s for 18 files on
  `v0.11.0-nightly.5`; read the first dual run's job timing.
- Whether `publish-pointer.sh` without `--first` accepts a pointer already at
  the release (a rerun after one of two sets moved): a case in
  `scripts/publish-pointer-test.sh` in PR 4.
- Whether restart acceptance pulls published or local images: read
  `internal/server/restart_integration_test.go`.
- Whether Explorer's Details tab shows `InternalName`: Properties on Windows.

## The edge

The edge is the sign-in service and relay that lets laptops reach a server
without a public port. An operator who self-hosts one (`docs/edge.md`) types
`aether-edge`, `aether-edge-update`, `/opt/aether-edge` or `/etc/aether-edge`,
sets `AETHER_EDGE_*` and alerts on `aether_edge_*`. After this plan a new
install meets only `cloudfield-edge` names; an existing edge keeps working
untouched and moves by documented opt-in steps (decision 15).

Three facts shape every row:

- **Installed updaters never refresh.** The operator copies
  `scripts/edge-update.sh` "at the release tag you install"
  (`docs/edge.md:2099-2104`). Every copy (same constants at `v0.8.7`,
  `v0.9.0`, `v0.10.0`) hard-codes `image=ghcr.io/3xdevops/aether-edge`,
  `service=aether-edge`, `backups=/var/lib/aether-edge/backups`
  (`scripts/edge-update.sh:18-20`) and runs `docker exec "$service" aether-edge ...`
  (`:330,339,345`) on the running, the new and, on rollback, the previous image.
- **The edge is its own program.** The server's switch gate and schema step
  do not cover it; what covers it is that every new image and updater still
  answers to the old names. `R1->R2` here means: the image or updater ships
  in R1, docs and examples switch in R2.
- **The tests.** `make test-edge-upgrade` (`TestEdgeUpgrade`,
  `internal/edge/edgetest/upgrade_test.go`) is the edge's upgrade and restart
  suite: it builds the previous release and drives real containers through
  update, failure and rollback, but with **this tree's** updater and Compose
  file (`upgrade_test.go:590`, `:348`); rows 1-4 add a pass with the starting
  release's updater. Also `make test-scripts` (`scripts/edge-update-test.sh`,
  `edge-attestation-test.sh`, `edge-nginx-test.sh`) and
  `scripts/edge-image-smoke.sh` (`release-build.yml:377`). The server suites
  `CLOUDFIELD_UPGRADE_FROM`, `CLOUDFIELD_RESTART_FULL` (today `AETHER_...`)
  start no edge.

PRs E1-E12 are the design's (E2 is releases' PR 3). Edge total **11**: R1 9
(E1, E3-E9, E12), R2 1 (E10), outside 1 (E11); B-core 3 (E1, E9, E12). An
edge update restarts the edge (`edge-update.sh:448`): relayed connections end,
clients dial again (`docs/edge.md:613`), sessions keep running. No row adds
a restart beyond that.

### `aether-edge` command -> `cloudfield-edge`

Members: the binary in the image (`images/edge/Dockerfile:34,44,51-52`) and on
systemd hosts (`docs/edge.md:1024`); usage and the `aether-edge:` prefix
(`cmd/aether-edge/main.go:66,78,85,91-95`); hints `sudo -u aether-edge aether-edge servers list`
(`owner_unix.go:24`) and `docker exec <container> aether-edge servers list` (`admin.go:152`).

**Readers.** Every installed updater (above), which also greps
`^aether-edge: the running release: saved ` (`edge-update.sh:285`; `:275` at
`v0.8.7` and `v0.10.0`) for one hint; cron backups `docker exec aether-edge aether-edge backup -`
(`docs/edge.md:2009`); operators' log rules on the prefix.

**Steps.** 1. R1 (E1): every image has `/usr/local/bin/cloudfield-edge` and an
`aether-edge` link; `ENTRYPOINT`, `HEALTHCHECK` name `cloudfield-edge`; the
binary names itself from `argv[0]`. 2. R1: new systemd installs get
`cloudfield-edge` as the real file; unmoved hosts keep `aether-edge` real
(decision 15). 3. R2 (E10): docs write `cloudfield-edge`. 4. Never:
`aether-edge` leaves the image; installed updaters and rollback images need
it, so E4 keeps the updater calling it.

**On a live server.** Compose: an ordinary update; `docker ps` then shows
`cloudfield-edge serve`. Systemd: nothing until the operator installs R1.
**Downgrade and trial rollback.** The previous image has only `aether-edge`,
which the updater calls. On a systemd host whose real file is
`cloudfield-edge`, an old tag's `sudo install ... /usr/local/bin/aether-edge`
replaces the link with a file and the unit keeps running the newer binary
(checked with GNU `install` 9.4); E10's docs give the downgrade as
`sudo install -m 0755 aether-edge-linux-<arch> /usr/local/bin/cloudfield-edge`.
**Half-finished.** An image has both names or none new; a systemd host with no
link is finished by the line below. **By hand.** Unmoved systemd hosts:
`sudo ln -sf aether-edge /usr/local/bin/cloudfield-edge`.

**What breaks.** Exec of `aether-edge`: covered. Log rules matching
`aether-edge:` in `docker logs`: not covered once the entrypoint is new; the
release note says so. An installed updater loses the `:285` hint
(release-check still fails and names the file).
**Tests.** `edge-image-smoke.sh`: both names run `version --json` and
`healthcheck`. `TestEdgeUpgrade`: update and roll back with the **starting
release's** `edge-update.sh`. `edge-update-test.sh`: the hint on both prefixes.
**Cost and risk.** 1 PR: E1, both names in image and build, `argv[0]` naming.
**Medium**: a move whose fallback is kept forever.
**Moves with** release files (releases' PR 3), systemd layout.
**Release note.** "The edge command is `cloudfield-edge`; `aether-edge` stays
in every image. Container logs now say `cloudfield-edge:`."

### Image `ghcr.io/3xdevops/aether-edge` -> `ghcr.io/3xdevops/cloudfield-edge`

Members: the path (`edge-update.sh:18`, `packaging/edge/compose.yaml:10`,
`compose.relay.yaml:10`, `internal/selfupdate/manifest.go:126`,
`promote-edge.yml:47`, `scripts/nightly-prune.sh:30`), label
`org.opencontainers.image.title` (`Dockerfile:40`), `edge.image` printed by
`release-check` (`cmd/aether-edge/releasecheck.go:168`).

**Readers.** Every installed updater pulls `$image:$channel` and
`$image@<digest>` at the constant path; operators' `compose.yaml`
(`pull_policy: never`, `:12`); mirrors and allow-lists (not known which).
`release-check` compares digests only (`releasecheck.go:91,101`).

**Steps.** 1. R1 (E7): each release pushes the same index to both paths,
attests at both; `promote-edge.yml` tags and attests both; `nightly-prune.sh`
prunes both; the manifest's `edge.image` names the new path. 2. R1 (E8): a
script copies every retained digest and its attestations to the new path
once; the owner runs it (decision 18). 3. R1 (E4): the updater reads the path
from the Compose file's `image:` line. 4. R2 (E10): the example names the new
path. 5. Never: the old path stops getting tags (decision 15).

**On a live server.** Untouched hosts pull the old path, same digest.
**Downgrade and trial rollback.** The previous digest must exist at the
Compose file's path; for one older than E8's copies the updater stops at
`docker pull` with nothing changed (`edge-update.sh:296`). Docs: switch
`image:` only while the previous release is one E8 copied.
**Half-finished.** E7 pushes per path in one workflow run that publishes only
when all jobs pass (`release-build.yml:1005`); a promotion that moved one tag
fails its end check; rerun it.
**By hand.** The owner runs E8 and makes the package public and linked (the
workflow warns for the old one, `release-build.yml:552`). Operators: nothing.
**What breaks.** Nothing while the old path is published, which is forever.
**Tests.** `TestEdgeUpgrade` pushes to a local registry (`upgrade_test.go:472`):
add a second repository and a pass naming it. `edge-attestation-test.sh`,
`edge-update-test.sh`: verification at either path.
**Cost and risk.** 2 PRs. E7: dual publish, attest, promote, prune. E8:
backfill. **High**: other people's updaters must keep finding the old path,
and every promotion does double registry work.
**Moves with** updater, Compose layout, manifest key `images.aether-edge`
(releases' keys row, R1).
**Release note.** "The edge image is also published as
`ghcr.io/3xdevops/cloudfield-edge`; the old path keeps receiving every release."

### Compose layout `/opt/aether-edge` -> `/opt/cloudfield-edge`

Members: service and `container_name` `aether-edge` (`compose.yaml:9,11`,
`compose.relay.yaml:9,11`); `/opt/aether-edge`, hence the Compose project
(`edge-update.sh:86`); `.env` `AETHER_EDGE_DIGEST` (`:189`, `compose.yaml:10`);
Traefik router and service (`compose.yaml:50-53`); the `docker run` example's
volume `aether-edge-data` and upstream `http://aether-edge:8443`
(`docs/edge.md:1064-1070`); `packaging/nginx/aether-edge.conf.example` with
`log_format aether_edge`; `packaging/edge/aether-edge*.env.example` and
`packaging/systemd/aether-edge*`, curled by path (`docs/edge.md:1027,1030`).

**Readers.** Installed updaters (`service=`, `compose_dir` default,
`sed -n 's/^AETHER_EDGE_DIGEST=//p'`); Traefik references (`aether-edge@docker`),
proxies, log shippers, uptime checks; `release-edge`'s recorded files
(`internal/edge/cmd/release-edge/main.go:27-31`).

**Steps.** 1. R1 (E4): the updater uses `/opt/cloudfield-edge` if it exists,
else `/opt/aether-edge` (`CLOUDFIELD_EDGE_UPDATE_COMPOSE_DIR` still wins);
service `cloudfield-edge` if present; reads either digest spelling and writes
back the one the file has. 2. R2 (E10): example, nginx (`cloudfield-edge.conf`,
`log_format cloudfield_edge`), packaging names and docs switch; new installs
use volume `cloudfield-edge-data`; migration sections; a non-blocking manual
step in `upgrade.json` points at them. 3. Existing hosts keep the old layout
until their operator moves; the updater reads both forever. Tags keep their files.

**On a live server.** Unchanged by updates; the move is one restart the
operator times. **Downgrade and trial rollback.** Images ignore the names;
after a move an updater older than R1 stops at `docker compose config` with
nothing changed. **Half-finished.** The move stops the container first; a
power loss leaves the old directory (`cd /opt/aether-edge && sudo docker compose up -d --wait aether-edge`)
or the new one before `up` (run the last steps). Data stays in `./data`.

**By hand** (optional, updater from R1):

```sh
sudo systemctl stop aether-edge-update.timer
systemctl is-active aether-edge-update.service   # wait for: inactive
cd /opt/aether-edge && sudo docker compose rm -sf aether-edge
cd / && sudo mv /opt/aether-edge /opt/cloudfield-edge && cd /opt/cloudfield-edge
sudo sed -i 's/^AETHER_EDGE_DIGEST=/CLOUDFIELD_EDGE_DIGEST=/' .env
sudoedit compose.yaml   # service, container_name, ${CLOUDFIELD_EDGE_DIGEST:?...}, traefik names
sudo docker compose up -d --wait cloudfield-edge && sudo cloudfield-edge-update --check
sudo systemctl start aether-edge-update.timer   # cloudfield-edge-update.timer once moved
```

For the new image path also edit `image:` after
`sudo docker pull ghcr.io/3xdevops/cloudfield-edge@<digest in .env>`. A
`docker run` host adds `--network-alias aether-edge`. The volume keeps its
name: Docker cannot rename one, and copying the key for a name is not worth it.

**What breaks.** Unmoved: nothing. On a move the operator edits Traefik,
proxy, log shipper and cron references; only DNS (`--network-alias`) aliases
a container name. **Tests.** `edge-update-test.sh`: each layout and digest
spelling, both in one file. `TestEdgeUpgrade`: once per layout
(`upgrade_test.go:344-356` gains a variant). `edge-nginx-test.sh` and
`testdata/upgrade/nginx.conf` follow the rename.
**Cost and risk.** 1 PR: E10, docs, examples, packaging names, nginx,
migration sections. **Medium**: opt-in move with a fallback.
**Moves with** updater, image, systemd layout (shared E10).
**Release note.** "New edges install to `/opt/cloudfield-edge` with the
service `cloudfield-edge`; existing edges keep working, and `docs/edge.md`
shows how to move."

### Updater `aether-edge-update` -> `cloudfield-edge-update`

Members: `/usr/local/sbin/aether-edge-update`; units
`aether-edge-update.service`, `.timer`, `aether-edge-update-recover.service`;
config `/etc/aether-edge-update.env` (`edge-update.sh:76`); state
`/var/lib/aether-edge-update` (`:84`); helper mount `/run/aether-edge-update/releases` (`:283`).

**Readers.** Installed units; cron or Ansible lines; `OnFailure=` drop-ins
the unit invites (`aether-edge-update.service:6-7`); `is-failed` monitoring;
recovery steps on `/var/lib/aether-edge-update/state` (`docs/edge.md:2209-2212`).

**Steps.** 1. R1 (E4): new config file if present, else old; new state
directory if it holds state, else old. With both present the script takes
both locks first, so old and new timers never run two updates. When only the
old directory has `state`, `current`, `previous` or `failed`, it moves them
(with `releases/`, `from.json`, `to.json`) one `mv` per file, only when the old
state is `idle`, `held` or absent; else it stops with `the old state directory /var/lib/aether-edge-update is in state <s>; finish it first: sudo CLOUDFIELD_EDGE_UPDATE_STATE=/var/lib/aether-edge-update cloudfield-edge-update --recover`.
The helper mount is a flag; renamed freely. 2. R1 (E5): units
`cloudfield-edge-update.service`, `.timer`, `-recover.service`. 3. R2 (E10):
docs install them. 4. Never: the old command stops working (a link).

**On a live server.** No container is touched; a running update keeps its
open file. **Downgrade and trial rollback.** `--rollback` reads `previous`
wherever the state is; an old copy reinstalled after adoption says
`no previous release recorded` and changes nothing. **Half-finished.**
Adoption is per file; the next run finishes it; an interrupted switch is
recovered by whichever recover unit is enabled.

**By hand** (optional; `src=https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>`;
the first three lines alone keep every old unit working; move any
`aether-edge-update.*.d` drop-in directory to the new name):

```sh
curl -fsSL -o edge-update.sh "$src/scripts/edge-update.sh"
sudo install -m 0755 edge-update.sh /usr/local/sbin/cloudfield-edge-update
sudo ln -sf cloudfield-edge-update /usr/local/sbin/aether-edge-update
sudo systemctl disable --now aether-edge-update.timer aether-edge-update-recover.service
sudo rm /etc/systemd/system/aether-edge-update.service /etc/systemd/system/aether-edge-update.timer /etc/systemd/system/aether-edge-update-recover.service
sudo mv /etc/aether-edge-update.env /etc/cloudfield-edge-update.env
for u in cloudfield-edge-update.service cloudfield-edge-update.timer cloudfield-edge-update-recover.service; do sudo curl -fsSL -o /etc/systemd/system/$u "$src/packaging/systemd/$u"; done
sudo systemctl daemon-reload && sudo systemctl enable --now cloudfield-edge-update.timer cloudfield-edge-update-recover.service
sudo cloudfield-edge-update --check   # adopts /var/lib/aether-edge-update
```

**What breaks.** Cron and scripts: covered by the link. `OnFailure=` drop-ins
and monitoring on the old unit: not covered after the unit move; the operator
moves them. **Tests.** `edge-update-test.sh`: two state directories, both
locks, adoption in each allowed state, refusal in `switching`,
`rolling-back`, `broken`, a partial adoption. `TestEdgeUpgrade`: start with
the starting release's updater and state, install this tree's under the new
names, update, roll back.
**Cost and risk.** 1 PR: E4, layouts, digest spellings, path from Compose,
locks, adoption, both prefixes, rollback guard. **High**: it moves the state
a rollback depends on, on other people's hosts.
**Moves with** Compose layout, image.
**Release note.** "The edge updater is `cloudfield-edge-update`; it also runs
under its old name and adopts the old state directory by itself."

### systemd layout `aether-edge.service` -> `cloudfield-edge.service`

Members: the unit (`packaging/systemd/aether-edge.service`); user and group
`aether-edge` (`:23-24`); `/etc/aether-edge/` with `aether-edge.env` and
`github-client-secret` (`:12,20`); `/var/lib/aether-edge` (`StateDirectory=`,
`:32`); `/run/credentials/aether-edge.service/` written into
`AETHER_EDGE_ORIGIN_PAIRS`; drop-ins; docs-only `/var/backups/aether-edge`
(`docs/edge.md:2007`); the comment `aether edge` that
`internal/edge/service/key.go:74` writes into `edge_key` and
`sudo ssh-keygen -lf /var/lib/aether-edge/edge_key` prints (`docs/edge.md:1865-1866`).

**Readers.** The `--data` default: `AETHER_EDGE_DATA`, else `/var/lib/aether-edge`
(`cmd/aether-edge/options.go:459-463`, every release); backup scripts, sudoers
rules, monitoring.

**Steps.** 1. R1 (E5): `cloudfield-edge.service` with
`ExecStart=/usr/local/bin/cloudfield-edge serve`,
`EnvironmentFile=/etc/cloudfield-edge/cloudfield-edge.env`,
`User=`/`Group=cloudfield-edge`, `StateDirectory=cloudfield-edge`,
`AETHER_EDGE_DATA=/var/lib/cloudfield-edge` and
`AETHER_EDGE_GITHUB_CLIENT_SECRET_FILE` under the old names (every release
reads them), `Documentation=` at `3xDevOps/cloudfield`,
`Alias=aether-edge.service`. `serve` refuses a new identity when the other of
the two data directories holds an `edge_key`: without it a half-moved
directory makes a new key (`key.go:30-41`) and every enrolled server refuses
the edge (`edge key changed`, `internal/edge/agent/agent.go:289`). New keys get
the comment `cloudfield edge`. 2. R2 (E10): docs and migration section.
3. Existing hosts keep the old layout until moved.

**On a live server.** Nothing until the operator moves: one stop and start.
**Downgrade and trial rollback.** This route has no automatic rollback. After
a move `systemctl restart aether-edge` reaches the new unit by the alias; an
old binary reads `AETHER_EDGE_DATA`. Binaries before `v0.8.7` read only
`AETHER_EDGE_*`: keep the env file's names while such a downgrade is possible.
**Half-finished.** The steps remove the old unit file before moving data, so
`StateDirectory=` cannot recreate an empty `/var/lib/aether-edge`. A stop in
between leaves the edge stopped; run the rest, or reverse them with the
backup from line one. A binary from R1 refuses an empty directory while the
other holds the key.

**By hand** (optional, binary from R1; move any `aether-edge.service.d` to
`cloudfield-edge.service.d`; the grep finds `/run/credentials/aether-edge.service/`,
since the credentials directory follows the primary unit name):

```sh
sudo -u aether-edge aether-edge backup /var/lib/aether-edge/backups/
sudo systemctl disable --now aether-edge
sudo mv /etc/systemd/system/aether-edge.service /root/aether-edge.service.orig
sudo mv /var/lib/aether-edge /var/lib/cloudfield-edge
sudo mv /etc/aether-edge /etc/cloudfield-edge
sudo mv /etc/cloudfield-edge/aether-edge.env /etc/cloudfield-edge/cloudfield-edge.env
sudo usermod --login cloudfield-edge --home /var/lib/cloudfield-edge aether-edge
sudo groupmod --new-name cloudfield-edge aether-edge
sudo mv /usr/local/bin/aether-edge /usr/local/bin/cloudfield-edge
sudo ln -s cloudfield-edge /usr/local/bin/aether-edge
sudo curl -fsSL -o /etc/systemd/system/cloudfield-edge.service "https://raw.githubusercontent.com/3xDevOps/cloudfield/<release-tag>/packaging/systemd/cloudfield-edge.service"
sudo grep -rn 'aether-edge' /etc/cloudfield-edge /etc/systemd/system/   # edit each path it prints
sudo systemctl daemon-reload && sudo systemctl enable --now cloudfield-edge
```

Existing `edge_key` comments are left: the key is the identity every server
pins, and `ssh-keygen -c` rewrites the file for a cosmetic gain (the owner may
overrule; cost 0 PRs, a documented line). **What breaks** after a move: backup
scripts of `/var/lib/aether-edge` and `/etc/aether-edge`, sudoers rules,
monitoring of the unit outside `systemctl`; the alias covers `systemctl` only.
**Tests.** None exist for this route. E5 adds a Go test of the identity guard,
a `createKey` test for the comment, and `systemd-analyze verify` of the new
units in `make test-scripts` (by hand today, `docs/edge.md:1854`).
**Cost and risk.** 1 PR: E5, new units, guard, key comment. **High**: the
move renames the directory holding the edge's key and every account.
**Moves with** command, settings, updater units.
**Release note.** "New systemd installs of the edge use
`cloudfield-edge.service`, `/etc/cloudfield-edge` and `/var/lib/cloudfield-edge`;
`systemctl ... aether-edge` still works, and `docs/edge.md` shows how to move."

### `AETHER_EDGE_*`, `AETHER_EDGE_UPDATE_*` -> `CLOUDFIELD_EDGE_*`, `CLOUDFIELD_EDGE_UPDATE_*`

Advice: **alias and stop**; both read forever. **Readers.** The edge through
`internal/envname` and the updater (`edge-update.sh:75-91`) read both since
`v0.8.7`, `CLOUDFIELD_` winning when not empty; earlier copies read only `AETHER_`.
**Steps.** 1. R1 (E9): examples, errors, docs write `CLOUDFIELD_EDGE_*`.
2. R1 (E4): `--rollback` refuses when the previous release is below `v0.8.7`
and the Compose service sets a `CLOUDFIELD_EDGE_*`, as `origin_pairs` does
for pairs (`edge-update.sh:677-698`). 3. Never: `AETHER_` stops being read.
**On a live server.** Read at start; no effect. **Downgrade and trial
rollback.** Compose: the guard; the automatic rollback returns to the release
that ran with the same file. Systemd: as above. **Half-finished.** Mixed
spellings work; each resolves alone. **By hand.** Optional, once
`/var/lib/aether-edge-update/previous` names `v0.8.7` or later:
`sudo sed -i 's/^AETHER_EDGE_/CLOUDFIELD_EDGE_/' /etc/aether-edge/aether-edge.env`.
**What breaks.** Nothing. **Tests.** `cmd/aether-edge/options_test.go` covers
both; `edge-update-test.sh` gains the guard. **Cost and risk.** 1 PR: E9.
**Low**. **Moves with** nothing. **Release note.** "Edge settings are
documented as `CLOUDFIELD_EDGE_*`; `AETHER_EDGE_*` keeps working."

### Metrics `aether_edge_*` -> `cloudfield_edge_*`

19 names (`cmd/aether-edge/metrics.go`, `relay.go:200-212`). **Readers.**
Operators' alerts and dashboards; `docs/edge.md:1886-1892` names
`aether_edge_throttled`, `aether_edge_servers{state="claimed"}`,
`aether_edge_refusals_total`. No program of the project reads them.
**Steps.** 1. R1 (E3): each series written twice, same labels, value,
`# HELP`; docs name the new ones. 2. Outside (E11), the owner's date, two
stables after R1 at the earliest (decision 15): stop writing the old names,
with a **blocking** manual step in `packaging/edge/upgrade.json`, so each
auto-updated edge holds (exit 3, `edge-update.sh:614-637`) until its operator
runs `sudo cloudfield-edge-update --manual-steps-done`. A dropped series
silences an alert without firing it; the hold is the one channel to
self-hosters. Systemd hosts read the release notes.
**On a live server.** New series from the first scrape after the restart.
**Downgrade and trial rollback.** Back past E3, alerts on new names go
quiet (docs advise `aether_edge_x or cloudfield_edge_x` in the window); back
past E11, old names return. **Half-finished.** Nothing persists.
**By hand.** Before E11: rename `aether_edge_` to `cloudfield_edge_` in alerts
and dashboards. **What breaks.** Nothing until E11; then the hold.
**Tests.** `cmd/aether-edge/metrics_test.go`: both spellings, equal values;
`internal/edge/cmd/release-edge` tests: E11's blocking step.
**Cost and risk.** 2 PRs: E3 dual write; E11 drop with blocking step.
**Medium**: doubles the edge's own series in the window
(`curl -s 127.0.0.1:9464/metrics | grep -c '^aether_edge_'` gives the number).
**Moves with** nothing. **Release note.** "Edge metrics are also written as
`cloudfield_edge_*`; move your alerts before `aether_edge_*` stops in a later
release, which holds automatic updates until you confirm."

### `Aether-Edge-Version` in a documented `curl`

`curl -sS -H 'Aether-Edge-Version: 1' https://<relay-host>/v1/edge`
(`docs/edge.md:1864`) and the hosted-edge line `:107`; without the header:
`400 missing or invalid Aether-Edge-Version header` (`internal/edge/service/api.go:33-37`).
Advice: **fix copy**, keep the wire name. **Readers.** Every released client
(`internal/edge/client/dial.go:107`), server and updater (`edge-update.sh:315`)
sends it and expects it in answers. **Steps.** 1. R1 (E6): `GET /v1/edge`
answers without it; other routes still require it, forever. 2. R2 (E10): the
own-edge curls drop `-H`. 3. Outside: `:107` drops it when the hosted edge
runs R1's edge. **On a live server, half-finished, by hand, what breaks:**
nothing. **Downgrade and trial rollback.** An older edge answers the 400,
which names the header. **Tests.** `internal/edge/service` with and without
it; `edge-image-smoke.sh:124` without it. **Cost and risk.** 1 PR: E6. **Low**.
**Moves with** hosted edge. **Release note.** "`curl https://<relay-host>/v1/edge`
no longer needs a header."

### `edge.onaether.dev`, `auth.onaether.dev`

Already moved: `edge.cloudfield.ai` is the default
(`internal/edge/client/edgeclient.go:34`), the hosted edge serves both pairs,
`cloudfield-server edge move` exists; `FormerURL` (`:35`) stays so clients
resolve tokens stored at the old address. **Readers:** servers enrolled at
the old address (`cloudfield-server edge status`). **Steps, live server,
downgrade, half-finished, by hand, what breaks, tests:** outside, the owner's
run of `docs/plans/2026-11-27-retire-onaether-runbook.md` (date `2026-12-15`
there). **Cost and risk:** 0 PRs, none. **Moves with** the `onaether` lines in
docs, changed by the runbook. **Release note:** the runbook's.

### Left: `Aether-Edge-Browser`; `/var/lib/aether-edge` inside the container

**`Aether-Edge-Browser`** appears only in `the edge sent no Aether-Edge-Browser to bind it to your browser`
(`internal/connector/authorize.go:232`), when a proxy dropped it. **Leave**:
the error must name the dropped header, and a second wire name is forgeable,
because an edge strips client-supplied copies only of names it knows
(`internal/edge/relay/http.go:50`), so a server reading a new name behind an
older self-hosted edge would accept a client-forged browser binding.
Rejected: send both, read the new one only from edges whose protocol version
guarantees stripping; cost a protocol bump, a per-connection switch and a
security review, for one rare error.

**`/var/lib/aether-edge` in the container** (`VOLUME`, `Dockerfile:49`;
`--data` default, `options.go:463`; bind target, `compose.yaml:44`). **Leave**:
an installed updater runs the **new** image's `schema --json` with data bound
there and no `--data` (`edge-update.sh:201-211`). A new default would see an
empty directory; the updater takes "cannot read the database" as a reason to
restore the pre-update backup over the live database (`:395-400`), losing
everything since; its recorded backup paths carry the prefix (`:668`). No fix
reaches installed copies. Rejected: change the default and require every
operator to replace the updater before running any image of that release.
Both: 0 PRs, risk none.

### Stays: only programs read these

| Name | Why it stays | To see it |
| --- | --- | --- |
| `cmd/aether-edge` | source; renamed by source (`cmd/cloudfield-edge`, R1 main) | read the tree |
| `images.aether-edge` manifest key | not kept: renamed in R1 with releases' keys row; only `release-edge/main.go:86` reads it | read `aether-release.json` |
| `Aether-Edge-Client-Addr`, `-Relay-Origin`, `-Regional-Relay`, `-Regional-Pass`, `-Retiring` | released servers and clients read only these; a second edge-to-server name is forgeable | `curl -i` at the edge, or capture edge-server traffic |
| cookies `__Host-aether_edge_session`, `_signin`, `_browser` | renaming signs everyone out | browser developer tools, Cookies |
| `aether-edge-browser-v1`, `aether-edge-csrf`, `aether-device-approval-v1`, `aether-connector-<purpose>-v1` | hash and HMAC inputs of one program | read the source |
| SSH subsystems `aether-control` ... `aether-run-ssh` (10) | released servers answer only these (`internal/sshd/session.go:103-123`) | `ssh -v` on a failed channel request |
| SSH permission extensions `aether-member-id` and 4 more | never leave the server process | read the source |
| `aether-refusal/1` | only the project's client reaches the relayed path; all since `v0.7.0-alpha.6` parse it | a hand-written SSH client through the relay |
| `aether device key` comment | ignored when read; docs never show the file | `ssh-keygen -lf ~/.config/aether/edge-device-key` |

### Stays: would become a different thing

| Name | Why it stays | To see it |
| --- | --- | --- |
| signing contexts `aether-edge-enroll-v1`, `-grant-v1`, `-connector-assertion-v1`, `-notices-v1`, `-regional-pass-v1` | released servers and relays verify only under these | read the source |
| `SSH-2.0-Aether <version>` | released servers gate any other banner as legacy (`internal/sshd/clientgate.go:20`); sent before the client knows the server's version | packet capture |
| predicate `https://github.com/3xDevOps/aether/edge-promotion/v1` | every promotion carries it; installed updaters verify only it (`edge-update.sh:21`) | the cosign command the updater prints |
| signer `3xDevOps/(aether\|cloudfield)` | accepts both; the old one verifies promotions from before the repository rename (`edge-update.sh:24`) | a refused promotion's cosign error |

### Text that still says aether

128 lines, fixed by E12 (R1, 1 PR, B-core): `docs/edge-retire.md` 47,
`docs/edge.md` 46, `images/edge/Dockerfile:41-42`, and 33 in
`internal/edge/{agent,client,proto,relay,service}` code and templates, many
printing `aether-server` or `aether device approve`
(`internal/edge/agent/claim.go:57`, `proto/refused.go:186`). The design
counted 136 with the 8 `Description=`/`Documentation=` lines of the four
`packaging/systemd/aether-edge*` units; those stay, as the server's unit text
does: the new text lives only in E5's `cloudfield-edge*` units, and editing
`aether-edge.service` changes its recorded hash (`release-edge/main.go:27-31`),
forcing a manual-step decision on every edge. 22 Go comment lines are not
counted. `scripts/public-audit.sh` checks `Aether` only in docs and templates
(`:63-76`); E10 adds `packaging/systemd` and `images/edge`.

### Not known

- Which self-hosted edges exist and which updater copy each runs: there is
  no telemetry; GHCR pull counts are the only measure. Hence no end dates.
- Whether BuildKit keeps the `aether-edge` link in the distroless stage:
  `scripts/edge-image-smoke.sh` in E1; if not, E1 copies the file twice.
- Whether systemd applies drop-ins and `journalctl -u aether-edge` through
  an alias: `systemctl cat cloudfield-edge` on a test host; the steps move
  drop-in directories instead of relying on it.
- Whether GHCR starts the new package private, links it by the source label,
  and stores shared layers once: the package page after E7's first push.
- Which route the hosted edge uses and how it is monitored: the owner, who
  also decides when `docs/edge.md:107` drops the header.

## Connectors and MCP names

Today an agent in a session calls `mcp__aether__aether_report`, Codex titles
the call `mcp.aether.aether_report`, ChatGPT and Claude list `aether_*` tools
under the Cloudfield connector, and `docs/connectors.md:335` tells a person to
`claude mcp add ... aether`. These stay: decision 8 keeps the MCP server
`aether` and its `aether_*` tools, so none of the five pull requests below
is built. The ChatGPT listing package stops saying `aether` before it is
submitted.

Every file:line below was read on `main` at `204dfacdd`.

### MCP server `aether`, tools `aether_*`, `claude mcp add ... aether`: not renamed

Decided (decision 8, 2026-12-03): (e), the names stay. What follows is the
rename as designed, kept as the record of what it would take and why it
was not built; it is not scheduled, and no release ships any of it.

**What the name is.** Two literals make the prefix an agent shows. The ACP
config name `Name: "aether"` (`internal/scheduler/acp_driver.go:635` for
sessions, `internal/assistant/assistant.go:564` for the assistant) is the
namespace: `mcp__aether__...`. `mcpbridge.ServerName = "aether"`
(`internal/mcpbridge/mcpbridge.go:29`) is only `serverInfo.name`, sent by the
bridge (`mcpbridge.go:70`) and by the remote connector
(`internal/connector/connector.go:291`, Title already `Cloudfield`). Tool names
are literals: 43 `aether_*` ops plus bare `search` and `fetch` in
`internal/ops` (registered at `ops.go:436`; 35 served to a connector with every
scope, 39 to the assistant, `ops.go:410-417`) and 12 bridge tools
(`internal/mcpbridge/tools.go:20-25`, `children.go`, `memory.go:16-17`). MCP
has no alias field (go-sdk v1.7.0 `Tool`, `mcp/protocol.go:1898`); an unlisted
name fails with `unknown tool` (`mcp/server.go:960`) unless a receiving
middleware (`AddReceivingMiddleware`, `mcp/server.go:1770`) rewrites it first.

**Readers.**

- Agents in a session (Claude Code, Codex, opencode): read the ACP config name
  the server sends in `session/new`, `session/resume`, `session/load`
  (`internal/acphost/session.go:434-445`) and list tools from the bridge, which
  is the binary the container was created with, `/opt/aether/aether-server mcp`
  (`internal/coordtransport/paths.go:23`; `docs/enhanced-sessions.md:751`).
- The server: matches `coordhooks.ReportReminderLead`
  (`internal/coordhooks/guide.go:128`) at `internal/scheduler/acp_session.go:425,442`;
  writes tool names in the role card (`guide.go:86-128`), the wake reminder
  `CoordReportReminder` (`internal/protocol/coord.go:84`), connector
  instructions (`connector.go:68-71`), `internal/assistant/instructions.md`,
  jsonschema tags (`internal/protocol/coord.go:272,286`, `children.go:98,101`),
  and `CLAUDE_CODE_TERMINAL_MCP_TOOLS=mcp__aether__aether_report`
  (`internal/harness/harness.go:470`).
- The dashboard: `aetherTool`, `codexTool` and `isRead`
  (`web/src/lib/assistant-actions.ts:102-124`), `reportCall`
  (`web/src/store/session-steps.ts:148`), `reportReminderLeads`
  (`web/src/routes/run/stall-recovery.tsx:28-30`). `cloudfield gui` serves the
  dashboard compiled into the person's CLI (`docs/local-gateway.md:3-5`), so it
  can be any older release.
- Released binaries: `v0.8.7`, `v0.9.0`, `v0.10.0` all have `ServerName =
  "aether"` and `Name: "aether"` (`git show <tag>:...`); none reads another.
- Other people's tooling: ChatGPT and Claude connectors already registered;
  `claude mcp add` entries named `aether` in a person's Claude Code config;
  allow and deny rules naming `mcp__aether__aether_*` (written by people, or by
  an agent's `allow_always` answer, `internal/acphost/conn.go:742`); scripts
  calling `tools/call --tool-name aether_needs_attention`
  (`docs/claude-connector.md:163`); a hand-made `/tmp/aether-mcp.json` with key
  `aether` (`docs/mcp-bridge.md:49-53`); CLAUDE.md or AGENTS.md lines saying
  "call aether_report".
- Tests and evals: `internal/server/testdata/coordagent/main.go:32-34`,
  `internal/server/testdata/soakagent/main.go:339,461,468`,
  `internal/assistant/eval/run.go:44,50`, `eval/fake.go:123`,
  `internal/sessioneval/run.go:263,277-278`.

**Steps.**

1. R1 (PR 1, dashboard): read both server segments (`mcp__aether__`,
   `mcp__cloudfield__`; `mcp.aether.`, `mcp.cloudfield.`; Codex `raw.server`
   either), tool names with or without `aether_`, and both report reminder
   leads. Today's legacy table (`currentTool`, `assistant-actions.ts:107-110`)
   stays behind the new strip-`aether_` layer.
2. R1 (PR 2, server): one names table (old `aether_<x>` to new `<x>`, built
   from the ops and bridge lists); both reminder leads matched at
   `acp_session.go:425,442`; a receiving middleware on the connector and the
   assistant bridge that accepts a call by either name. Per-container choice:
   a container is "new" when its configured environment carries
   `CLOUDFIELD_MCP_SERVER=cloudfield`, read through `runtime.ContainerInfo.Env`
   (`internal/runtime/runtime.go:206-216`), beside `containerCLI`
   (`internal/scheduler/coordination.go:331-342`). For a new container the
   server sends ACP name `cloudfield`, `CLAUDE_CODE_TERMINAL_MCP_TOOLS=mcp__cloudfield__report`
   and text naming new tools; for an old container or a VM session, all as
   today. Nothing writes a new name yet; `createContainer` sets
   `CLOUDFIELD_MCP_LEAVE_OUT` empty in every container, so no later launch
   passes a flag this release's bridge does not know. Only once the trial's
   Part A has passed, `docs/connectors.md` and
   `docs/mcp-bridge.md` gain the paragraph on deny and ask rules, so people
   add the twins while they are still harmless: a session rule
   `mcp__aether__aether_<tool>` gets `mcp__cloudfield__<tool>`; a rule for
   the remote connector added as `<name>`, `mcp__<name>__aether_<tool>`,
   gets `mcp__<name>__<tool>`; a rule for a claude.ai connector named
   `<server>`, `mcp__claude_ai_<server>__aether_<tool>`, gets
   `mcp__claude_ai_<server>__<tool>`; a whole-server rule `mcp__aether` in session
   settings gets `mcp__cloudfield`, and for the connector stays as it is
   while its registration keeps its name.
3. R2 (PR 3, connector): ops names, connector and assistant lists,
   `ServerName = "cloudfield"`, `instructions.md`, evals, `tools_triggered` in
   `packaging/chatgpt-plugin/plugin.json:54-78`, the connector docs, and
   `docs/connectors.md:335` as
   `claude mcp add --transport http cloudfield https://edge.cloudfield.ai/mcp`
   with one line: an existing `aether` entry keeps working; to rename it,
   `claude mcp remove aether` first, or Claude Code lists the tools twice.
4. R2 (PR 4, scheduler): new containers get the marker, the bridge lists new
   names, ACP name, environment value and coordhooks text switch. The marker is
   set in `createContainer` after workspace variables, as
   `internal/scheduler/environment.go:459-473` already does for session
   names, so a workspace variable of that name cannot mark an old container.
   Behind the switch gate: containers created before the update trial commits
   (`commitWhenServing`, `cmd/aether-server/main.go:501,521`) get no marker.
   The release carries a schema step.
5. R2 (PR 5, scheduler, merged before PR 4): deny rules keep the old names.
   Enhanced Claude sessions run in `bypassPermissions`
   (`internal/harness/harness.go:456`), and Always allow approves any
   permission request whatever the tool (`internal/scheduler/auto_allow.go:25-73`),
   so a saved deny is what stops a tool; under the new names
   `mcp__aether__aether_send` no longer matches `mcp__cloudfield__send` and
   the tool runs. Claude Code's documentation says deny rules block in every
   mode, `bypassPermissions` included (to be confirmed by trial case A2).
   An ask rule still prompts there, but Always allow answers the prompt with
   allow, so under Always allow an ask rule stops nothing, before or after
   the rename (trial case A9); holding a session for an ask rule keeps its
   prompt only where Always allow is off. Before choosing the marker, `createContainer` reads the
   `permissions.deny` and `permissions.ask` lists of the member home's
   `~/.claude/settings.json` (through `memberhome`, as `ClaudeSettings` reads
   that file, `internal/memberhome/owner_login.go:81-142`) and of the
   checkout's `.claude/settings.json` and `.claude/settings.local.json`. For
   each tool, it matches every deny and every ask entry against the tool's
   old full name `mcp__aether__aether_<x>` and its new one
   `mcp__cloudfield__<x>`, by the forms Claude Code documents: the server
   (`mcp__aether`), `mcp__<server>__*`, one tool, and a glob with `*` in the
   tool-name position that must match the full name. An entry that matches
   an old name, such as `mcp__aether__aether_send`, `mcp__aether` or
   `mcp__*__aether_send`, when no entry of the same kind (deny or ask) in
   those files matches that tool's new name, leaves the container unmarked; an entry with any other glob
   character counts as matching every old name and no new one. `mcp__*` and
   `*` match both names and hold nothing. An unmarked container's session keeps
   `aether` and `aether_*`, and the timeline says, once per session, "kept the
   aether MCP names: <file> denies <rule>; add <new rule> to switch". A file
   that cannot be read or parsed also keeps the old names. The check also
   runs the other way, with the same matching: in a session that serves the
   old names a deny that matches a tool's new name and no entry matching its
   old name would match nothing, and Cloudfield does not decide what
   Claude's rules block, Claude does. Two kinds
   of session created by PR 5's server serve the old names: a held
   container, and every micro VM session, because the marker is read only
   from a Docker container's environment (`containerCLI`,
   `internal/scheduler/coordination.go:334-343`). For both,
   `createContainer`, which both runtimes go through
   (`environment.go:464-473`), records `CLOUDFIELD_MCP_LEAVE_OUT` after
   workspace variables, as it sets the marker, listing the tools such rules
   match (every tool for `mcp__cloudfield` or `mcp__cloudfield__*`). For a VM
   the checkout's files are read from the workspace repository at the
   commit its checkout disk is made from, as no worktree exists on the host;
   an untracked `.claude/settings.local.json` written inside a VM is not
   seen. The bridge gets the list as an argument in its registered command
   (`mcp --leave-out <tools>` in the ACP config, `acp_driver.go:634-636`),
   which the launch reads back from the container's recorded environment
   through `Inspect` (a VM's from its record, `vm/lifecycle.go:585-586`).
   Not through the bridge's environment: the bridge is registered only as an
   ACP stdio server with a command, arguments and an explicit `Env` holding
   `AETHER_ROLE_CARD` (`acp_driver.go:634-636`, `assistant.go:563-564`), the
   agent's adapter starts it, and whether claude-agent-acp, codex-acp or
   opencode add the container's environment is in their source, not in this
   repository (not known); the arguments are what start the bridge today.
   An older bridge exits on an unknown flag (`flag.ExitOnError`,
   `cmd/aether-server/mcp.go:18`), so the flag goes only to a container
   whose recorded value is non-empty, which only PR 5's `createContainer`
   writes; R1's PR 2 already sets the variable empty in every container it
   creates. The bridge, which is Cloudfield's own binary, leaves the listed
   tools out of its list and refuses a call to them by either name, and the
   same timeline line adds "left out <tool>: <file> denies <rule>".
   Containers created before PR 5's server run a bridge that cannot leave a
   tool out: a deny written only under the new name does not reach them, so
   the R2 release note says to keep each old rule beside its twin until the
   sessions started before the update have ended.
   A new-name ask rule with no twin cannot be kept by leaving the tool out
   (it asks, it does not refuse); the line names it with the old-name rule
   to add. With every tool left out, the agent reports through
   `aether-internal report`, as the wake reminder already offers. Not covered:
   managed settings inside an image (`/etc/claude-code/managed-settings.json`),
   a person's settings outside the member home, and Codex and opencode
   permission files, whose formats this plan has not read; and every rule a
   person keeps for the **remote connector** in their own Claude Code. The
   connector serves one tool list to every client, and Claude Code names a
   tool by the server name the person registered (`mcp__aether__…` per
   `docs/connectors.md:335`), which never reaches the server: MCP's
   `initialize` carries `clientInfo`, not that name. So after R2 a deny on
   `mcp__aether__aether_pr_merge` needs the twin `mcp__aether__pr_merge`
   (or `mcp__cloudfield__pr_merge` once the person re-adds the connector as
   `cloudfield`), and nothing in Cloudfield can check it. A per-grant hold
   of the old names was rejected: every connect creates a new connector row
   (`internal/connector/token.go:98-103`), so the hold would end silently at
   the next Reconnect or when a refresh token lapses after 30 days unused
   (`token.go:130`). For all of these, R1's docs and both release notes
   give the manual step, which under decision 8's strict reading does not
   count as protection; this is why the rename is not built. Cloudfield
   never edits these files.
6. Old names stop being written to new containers in R2; containers created
   before keep them for as long as each lives. They are never stopped being
   read: transcripts keep `mcp__aether__aether_*` and the alias table costs
   nothing.

R1->R2 protects the laptop dashboard, a different program. For the server's
own rollback the gate and the schema step are the protection.

**On a live server.** The server restarts; Enhanced agents keep running under
their keepers with their old config (`docs/enhanced-sessions.md:698-713`). A
session from before the update has no marker, so the new server keeps sending
it `aether` and `aether_*` text, across Reopen, Retry Enhanced and Pause and
resume, which reuse the container (`docs/enhanced-sessions.md:754-756`). It
gets new names only with a new container (a new session, or an account switch
at a usage limit). Sessions launched after the trial commits get new names.
The assistant gets a fresh container on next use because an older mounted
binary no longer matches its fingerprint
(`internal/scheduler/assistant_container.go:168-169`); its restored
conversation holds old calls in history. Connector clients see new names on
their next `tools/list`; old-name calls keep working.

**Downgrade and trial rollback.** Trial rollback: the gate means no container
made during the trial is marked, so `v0.10.0` or R1 sees only old containers.
`--version` to an older release: refused by `preflight` on the schema step
(`internal/serverupdate/preflight.go:117-119`) and by the older binary
(`internal/store/migrate.go:3029`). R2 to R1 with a binary put back by hand
and the old database: R1 reads the marker and keeps new names for marked
containers. R2 to a release before R1 by hand: marked containers list
`report` while the old server names `aether_report`; `CoordReportReminder`
already offers `/usr/local/bin/aether-internal report`, reports travel by
socket method, so none is lost; Claude Code gets one empty-response rerun per
turn because the container's `CLAUDE_CODE_TERMINAL_MCP_TOOLS` names
`mcp__cloudfield__report`.

**Half-finished.** No data moves. Marker, environment value and staged bridge
are written together at container creation, so a container is wholly old or
wholly new. A failed update is the trial's rollback. Nothing to finish.

**By hand.** Nothing, as the names stay. Under the rename that is not
built:

- Server operator: nothing.
- Claude Code users of the connector, optional:
  `claude mcp remove aether`, then
  `claude mcp add --transport http cloudfield https://edge.cloudfield.ai/mcp`,
  then `/mcp` to sign in. Their connector rules then need the
  `mcp__cloudfield__<tool>` form.
- Anyone with saved rules, **from R1, before the server updates to R2**:
  find them with
  `grep -rn 'mcp__' ~/.claude/settings.json .claude/settings.json .claude/settings.local.json /etc/claude-code/managed-settings.json`
  and add each rule on a Cloudfield tool again beside the old one, in the
  same `permissions.deny` or `permissions.ask` list. Both entries are
  harmless together.
  - Session settings (the member home's `~/.claude/settings.json`, the
    checkout's `.claude/settings*.json`, an image's managed settings):
    `"mcp__aether__aether_subsession_start"` gets
    `"mcp__cloudfield__subsession_start"`; `"mcp__aether"` gets
    `"mcp__cloudfield"`. Once every rule has its twin, PR 5 stops holding
    the old names.
  - The person's own Claude Code with the remote connector added as
    `aether` (as `docs/connectors.md:335` says): `"mcp__aether__aether_pr_merge"`
    gets `"mcp__aether__pr_merge"`; `"mcp__aether"` covers both and needs
    nothing. Added under another name `<name>` (`claude mcp list` shows it):
    `"mcp__<name>__aether_pr_merge"` gets `"mcp__<name>__pr_merge"`.
  - The person's own Claude Code with Cloudfield added as a claude.ai
    connector named `<server>`: `"mcp__claude_ai_<server>__aether_pr_merge"`
    gets `"mcp__claude_ai_<server>__pr_merge"`. The exact `<server>` text
    for a connector named Cloudfield: trial case A15.
  - Codex and opencode: copy any rule naming the `aether` server or an
    `aether_` tool to the `cloudfield` server and the unprefixed tool, in
    that tool's own format.
- ChatGPT and Claude users: nothing required; a write tool may ask for
  approval again (not known).

**What breaks.** Nothing, as the names stay. Under the rename that is not
built:

| Hard-coded | Result | Alias covers it |
| --- | --- | --- |
| Allow rule on `mcp__aether__aether_*` | asks again, once per tool | no |
| Deny or ask rule in a file PR 5 reads that matches a tool's old name and no rule matches its new one (`mcp__aether…`, or a glob such as `mcp__*__aether_send`) | the session keeps the old names, with a timeline line | held, not aliased |
| Deny on `mcp__cloudfield…` with no old twin, in a session held by another rule or a micro VM session created after the update | the bridge leaves that tool out; an ask rule is only named in the timeline line | deny: yes; ask: no |
| Deny on `mcp__cloudfield…` with no old twin, in a session whose container or VM was created before the update | its older bridge cannot leave the tool out; the deny matches nothing and the tool runs; the R2 release note says to keep the old rule until those sessions end | no |
| Connector rule `mcp__aether__aether_<tool>` in a person's own Claude Code (connector added as `aether`) | the tool is now `mcp__aether__<tool>`; the deny stops matching and a server-wide allow `mcp__aether` lets it run unprompted, unless the person added the twin | no; a hand-added twin fails decision 8's strict reading |
| Deny or ask rule on `mcp__aether…` elsewhere (image managed settings, Codex, opencode) | stops denying, silently; with `bypassPermissions` or Always allow the tool runs; the release note asks for the manual step before R2 | no; a hand-added twin fails decision 8's strict reading |
| "call aether_report" in CLAUDE.md or a prompt | tool not in the list; agent uses `report` or the CLI | no (clients refuse unlisted names) |
| Script calling `tools/call` with an old name | works | yes |
| Registered ChatGPT or Claude connector | works (same URL); a cached list calls old names | yes |
| `/tmp/aether-mcp.json` with key `aether` | works; the person's key stays, tools under it are new | partly |

**Tests.**

- `internal/ops`: every old name dispatches to the same op on connector and
  assistant; the names table maps every op; `TestConnectorToolList`
  (`internal/ops/connector_test.go:272-296`) at 14492 bytes.
- `internal/scheduler`: no marker, marker, and VM give the expected ACP name,
  environment value and text, as the `containerCLI` tests do; a workspace
  variable `CLOUDFIELD_MCP_SERVER` does not mark a container. PR 5: a
  member-home or checkout deny on `mcp__aether__aether_send`,
  `mcp__aether__*`, `mcp__aether` or the glob `mcp__*__aether_send` leaves
  the container unmarked and posts the timeline line; the same with its twin
  present marks it, and so does a deny on `mcp__*` alone; an unreadable
  or invalid settings file leaves it unmarked; an allow rule alone marks it;
  an unmarked container with a deny on `mcp__cloudfield__send` and no old
  twin gets `CLOUDFIELD_MCP_LEAVE_OUT=send`, its bridge lists no
  `aether_send` and refuses a call to `aether_send` and `send`, and the line
  names the rule; `mcp__cloudfield` leaves out every tool; a workspace
  variable `CLOUDFIELD_MCP_LEAVE_OUT` is overwritten; a VM session with the
  same new-name deny in its member home or in the commit its checkout is
  made from gets the same list, and its ACP config registers
  `mcp --leave-out send`; a container whose recorded value is empty gets no
  flag.
  Upgrade test: a session launched after the switch with that deny saved
  calls `aether_send` and is refused by the agent.
- Web (`bun run test`): `assistant-actions.test.ts`, `session-rows.test.ts`,
  `stall-recovery.test.tsx`, `action-cards.test.tsx` for both schemes and both
  leads; old transcripts render unchanged.
- Upgrade test: `TestIntegrationUpgradeFromReleaseMidTurn`
  (`internal/server/upgrade_release_integration_test.go:34`,
  `CLOUDFIELD_UPGRADE_FROM`, today `AETHER_UPGRADE_FROM`) from `v0.10.0`'s
  real data directory: the release's session keeps ACP name `aether` and
  `aether_*` after the update; a session launched after it gets `cloudfield`.
  Add a rollback case: launch on this build, restore the data directory as the
  trial does, start R1, check the marked container keeps `cloudfield`.
- Restart acceptance: `TestIntegrationRestartSmoke` and
  `TestIntegrationRestartAcceptance` (`restart_integration_test.go:336,391`,
  `CLOUDFIELD_RESTART_FULL=1`, today `AETHER_RESTART_FULL`). Make coordagent
  and soakagent take names from `tools/list` so they run against either
  bridge. `internal/acphost/acpmock` has no `mcpServers` reference outside its
  tests (git grep); add recording of the received config name.
- Evals: `internal/sessioneval/run.go:277-278`,
  `internal/assistant/eval/testdata/scenarios.json`.
- By the owner, once, on a test server: a ChatGPT and a Claude connector added
  before R2 and used after it (list refresh, a call by old name, approval
  prompts). This was the connector part of the trial; it is not run, as
  decision 8 settled without it ("Two migrations that need a trial").

**Cost and risk.** 0 PRs: not built. The rename would have cost 5 PRs,
**high** (raised from medium by review 02): nothing
stored moves, but other people's agent settings do not follow. An allow rule
that no longer matches costs a repeated prompt; a deny rule that no longer
matches lets the tool run with no prompt at all. PR 5 holds the old names
where Cloudfield can read the rule, and leaves out a tool denied only under
the new name; a rule elsewhere, including every rule for the remote
connector in a person's own Claude Code, depends on the manual step before
R2.

The five pull requests, none of them built (decision 8):

1. `feat(dashboard)`: read both server names, tool schemes and reminder leads (R1).
2. `feat(server)`: names table, per-container marker choice, both leads, call alias, the deny-rule twin paragraph in `docs/connectors.md` and `docs/mcp-bridge.md`, and the script of the trial on the first page (R1).
3. `feat(connector)`: new tool names in ops, connector, assistant, `ServerName`, evals, connector docs, `claude mcp add ... cloudfield` (R2).
4. `feat(scheduler)`: marker behind the gate, bridge names, ACP name, environment value, coordhooks text, schema step, `docs/mcp-bridge.md`, `docs/harnesses.md`, `docs/coordination.md` (R2).
5. `fix(scheduler)`: keep the aether MCP names for a session whose saved deny or ask rules name them, and leave out a tool that such a session or a micro VM session denies only under the new name (R2, merged before PR 4).

PRs 3 and 4 each pass 400 lines with tests and docs; splitting them leaves a
release where bridge and connector disagree for no reason.

**Moves with.** The dashboard legacy table and the tool budget (class b
below). Not with `/opt/aether/aether-server` (sessions section) or
`aether-internal` (sessions section).

**Rejected.** Budget bytes of 15000, measured by a prefix replace on a
scratch copy (`main` is 14814, as `docs/chatgpt-plugin.md:164-167` says;
unprefixed is 14492). (b) `cloudfield_*`: 14998, so the next description
change fails the test, and it reads twice. (c) `cf_*`: 14630, but refused by
decision 2 of `docs/plans/2026-11-15-cloudfield-rename.md`; reads as
Cloudflare. (d) both lists: about 70 tools in about 29600 bytes, fails the
40-tool and 15000-byte limits. Keeping `aether` (decision 8 (e)): no work
and no re-approval, but people keep meeting `aether`; decided, because the
rename cannot keep saved deny rules protected without a step by hand.

**Listings.** The MCP names do not change, so the Claude and ChatGPT
listings wait for no MCP release; a published listing's tool change would
need re-review (`docs/plans/2026-11-15-cloudfield-rename.md`,
"Resubmitting the listings").

**Release note.** None; the names stay.

### Listing packages `aether` -> `cloudfield` (the demo workspace `aether-demo` stays)

Members: `packaging/chatgpt-plugin/plugin.json:3` (`"name": "aether"`),
`packaging/chatgpt-plugin/mcp.json:4` (server key `aether`),
`dist/aether-chatgpt-plugin.zip` (`Makefile:483`, `scripts/chatgpt-plugin.sh:4`),
`dist/aether-claude-connector` (`Makefile:487`, `scripts/claude-connector.sh:5`),
`scripts/chatgpt-plugin-test.sh:49` (`.mcpServers.aether`), the review
workspace `aether-demo` (`plugin.json:53,55,64,85`;
`docs/chatgpt-plugin.md:244,261,269,279`). The Claude listing's name and slug
are already `Cloudfield` and `cloudfield`
(`packaging/claude-connector/listing.json:5,10`).

**Readers.** The OpenAI portal (the submitter selects MCP `aether`,
`docs/chatgpt-plugin.md:86`); reviewers reading `aether-demo` in test prompts;
`make chatgpt-plugin claude-connector`; `scripts/chatgpt-plugin-test.sh`; the
check lines in `docs/plans/2026-11-15-cloudfield-rename.md:911-912`. No
released binary reads them. Whether ChatGPT users see the `mcp.json` key is
not known.

**Steps.** One PR, R1 (main): rename `name` and the `mcp.json` key to
`cloudfield`, the zip to `dist/cloudfield-chatgpt-plugin.zip`, the directory to
`dist/cloudfield-claude-connector`, and the check lines. The review
workspace `aether-demo` stays, as the name sweep recorded on 2026-12-03
(A52). No overlap: nothing is submitted (`docs/chatgpt-plugin.md:58`).
Old names are not read afterwards.

**On a live server.** Nothing; no server, session or update is involved.
**Downgrade and trial rollback.** Not applicable: a package, not a binary.
**Half-finished.** Not applicable: one commit.

**By hand.** Before the PR, the owner checks the OpenAI portal
(`https://platform.openai.com/plugins`) for a plugin named Cloudfield Coding
Agents or Aether Coding Agents, or an MCP `aether` (decision 18; plan C2,
`docs/plans/2026-11-15-cloudfield-rename.md:917`). If one exists, its name is
class c: change only the zip and directory names.

**What breaks.** The plan's C1 check `jq -r .mcpServers.aether.url` becomes
`.mcpServers.cloudfield.url`; nothing outside the repository.

**Tests.** `make test-scripts` (runs `scripts/chatgpt-plugin-test.sh`) and
`make chatgpt-plugin claude-connector`. No upgrade or restart suite applies.

**Cost and risk.** 1 PR, **low**: `build: name the listing packages cloudfield`.

**Moves with.** Nothing; it must land before either submission.

**Release note.** None (no shipped behaviour); the PR body says it.

### Stays: only programs read these

| Name | Why it stays | To ever see it |
| --- | --- | --- |
| Dashboard legacy tool names (`aether_child_*`, `aether_children`, `*_run(s)`, `aether_list_agents`, `aether_integration`, `aether_relaunch_session`, `aether_close_session`; `assistant-actions.ts:58,86,98,107-110,637,645`) | saved transcripts hold them; a person sees the card verb | open a raw transcript or the file |
| Tool budget `TestConnectorToolList` (`internal/ops/connector_test.go:272-296`) | holds no aether name; it limits name length | `go test ./internal/ops -run 'TestConnectorToolList$' -v` |
| HMAC context `aether-connector-<purpose>-v1` (`internal/connector/connector.go:512`) | signs one-page consent forms; a rename voids open pages for nothing | read the source, or `strings` the server binary |
| `_meta` keys `aether/error_code`, `aether/inbox_call_id` (`internal/ops/ops.go:99`, `internal/mcpbridge/tools.go:30,208`) | a client's code may read `error_code`; no person sees either | capture a raw MCP error, or read `docs/mcp-bridge.md:196` |
| ACP `clientInfo.name` `aether` (`internal/acphost/conn.go:294`) | sent to adapters at initialize; whether one branches on it is not known | an adapter's debug log |
| Assistant prompt markers `aether://view-context`, `<aether-view-context>`, `<aether-preference-changes>` (`internal/assistant/viewcontext.go:21,148-149`, `preference.go:511`) | framing around data in the assistant's prompt | a raw assistant transcript in the assistant's home |

### Stays: would become a different thing

None; the ChatGPT package becomes one if the portal check finds a registration.

### Text that still says aether

Fixed by the copy sweep; no migration. Both command names resolve today
(`docs/connectors.md:100`).

| Where | Lines |
| --- | --- |
| Connector code: `internal/connector/authorize.go:196,350,520,653`, `token.go:28`, `connector.go:4` | 6 |
| Tool and assistant text: `internal/ops/launch.go:192,194`, `internal/mcpbridge/memory.go:96`, `internal/assistant/instructions.md:17` | 4 |
| CLI: `cmd/aether/mcp.go:58,103,153,156,158,165` | 6 |
| Claude listing: `packaging/claude-connector/listing.json:16` | 1 |
| Login and accounts: `internal/scheduler/agent_login.go:159,161`, `internal/children/accounts.go:118,153,162` (may also be in another group's sweep) | 5 |
| Docs: `docs/connectors.md:27,71,109,122,153,155,160,376,1195,1196,1199,1214`, `docs/chatgpt-plugin.md:215` | 13 |
| Dashboard Settings: `web/src/routes/settings/connectors.tsx:45,200,477,578,590`, `remote-access.tsx:89,90`, `server.tsx:112`, `notifications.tsx:43,95`, `this-computer.tsx:40,91,299` | 13 |

48 lines. Several docs lines quote error text the code prints; change them
with the code. Settings disagrees with the CLI's help, which already says
`cloudfield` (`cmd/aether/mcp.go:20-28`). `sudo aether-server` and
`systemctl ... aether-server` lines may switch to `cloudfield-server`: the
link and `cloudfield-server.service` ship in `v0.9.0` and `v0.10.0`.

Found on the way, same on `main`, for an issue rather than this plan:
`internal/assistant/instructions.md:66` tells the assistant to call
`aether_relaunch_session`, which no op registers; `aether_session_lifecycle`
relaunches (`internal/ops/act.go:41`).

### Not known

- What the rename left open (how ChatGPT and Claude key "Always allow" and
  a per-tool off switch, whether they cache `tools/list`, what the adapters
  write for `allow_always`, whether an adapter starts the bridge with the
  container's environment, how Codex and opencode store a per-tool deny)
  no longer decides anything: decision 8 keeps the names.
- Settled by review 03: a VM's guest gets the bridge as the helper volume at
  the mount's own target path (`internal/runtime/vm/share.go:76-78`), so a new
  path reaches VMs.
- Whether ChatGPT users see the `mcp.json` server key, and whether an Aether
  plugin already exists in the OpenAI portal. The owner checks the portal
  (decision 18).

## Desktop, phone and browser

Today a person meets `aether://` claim and join links, an `aether-desktop`
process, launcher and data directory, and the Android id `io.aether.android`.
After: `cloudfield://`, `cloudfield-desktop`, `ai.cloudfield.android`; old
links, apps and data directories keep working. File:line is `main` at `204dfacdd`.

### `aether://claim`, `aether://join` -> `cloudfield://claim`, `cloudfield://join`

`cloudfield-server setup` and `sudo cloudfield-server edge claim-code` print
`claim link: aether://claim?edge=…&server=…#…` (`cmd/aether-server/edge.go:402-406`,
built at `internal/edge/proto/join.go:52`). A person pastes it into the
dashboard's Connect page or `cloudfield link --claim`; the onboarding help
names `aether://claim` (`web/src/routes/onboarding/edge-link.tsx:696`). The
edge's join page button opens `aether://join?edge=…&server=…&invitation=…`
(`internal/edge/service/pages.go:232`, `templates/join.html:2`), shown on
hover and in the browser's open-this-app prompt.

**Readers.**

| Reader | Accepts today | Where |
| --- | --- | --- |
| Desktop app, OS handler | both, from `v0.8.7` | `desktop/deep-link.js:5`, `desktop/electron-builder.yml:43-47`, launcher `MimeType` `internal/localops/desktop.go:726` |
| Android app, OS handler | both, from `v0.8.7` | `android/app/src/main/AndroidManifest.xml:56-78`, `DeepLink.kt:25` |
| Dashboard `parseClaim`, `parseJoin` | `aether:` only | `web/src/lib/claim-link.ts:20,47` |
| `edgeproto.ParseClaimLink`, `ParseJoinLink` | `aether` only (`ParseJoinLink` also reads the https join link) | `internal/edge/proto/join.go:56-62,78-88`; callers `cmd/aether/link.go:104,123`, `internal/localgw/edge.go:436`, `internal/cli/link.go:160`, `internal/cli/edge.go:190` |
| `cloudfield link` misuse check | `aether://claim` prefix | `cmd/aether/link.go:112` |

`git show v0.8.7-beta.14:desktop/deep-link.js` has no `cloudfield`; `v0.8.7`
registers both. Both shells re-spell a link as `aether:` before the dashboard
sees it (`desktop/deep-link.js:57-59`, `DeepLink.kt:89`).

**Steps.**

1. R1 (PR 1): `ParseClaimLink` and `ParseJoinLink` take scheme `aether` or
   `cloudfield`; `parseClaim` and `parseJoin` take `aether:` or `cloudfield:`;
   `link.go:112` checks both prefixes; parse errors show the `cloudfield://`
   form. Emitters still write `aether://`.
2. R2 (PR 2): `ClaimLink` writes `cloudfield://claim`; the join page writes
   `cloudfield://join`; onboarding help and the Play description say
   `cloudfield://`. The shells keep handing `aether:` to the dashboard: a
   shell can run beside an older dashboard, and the fragment is internal.
3. The join button on the hosted edge changes when the hosted edge runs R2's
   edge (outside, owner decision 14); a self-hosted edge changes when its
   updater installs R2's image.
4. `aether://` is read forever (mail, chat, old edges' pages). R1->R2 holds
   because the readers (laptop CLI, its dashboard, the shells) are other
   programs than the emitters (server, edge), and a server refuses clients
   older than itself (`internal/sshd/clientgate.go:65-78`).

**On a live server.** No stored state carries the scheme; nothing restarts.
The next `edge claim-code` prints the new form; an open tab keeps its build
until the update gate reloads it. Sessions see nothing.

**Downgrade and trial rollback.** A rolled-back server prints `aether://`
again, which every reader accepts; an edge after `aether-edge-update
--rollback` (`scripts/edge-update.sh:10`) shows `aether://join` again. A
pre-R1 client refuses `cloudfield://claim` with `a claim link looks like
aether://claim?…` (`join.go:57`); an R2 server refuses that client anyway.

**Half-finished.** Nothing: no file or row changes. An R2 link in a pre-R1
client is fixed by `cloudfield update` or by typing `aether://` instead.

**By hand.** Nothing.

**What breaks.** Nothing: scripts building `aether://run/<id>` and handler
entries made by old apps (`HKCU\Software\Classes\aether`,
`x-scheme-handler/aether`) keep working. An app from before `v0.8.7` (only
prereleases) cannot open a `cloudfield://join` button; the person pastes the
join link shown beside it (`templates/join.html:3-5`).

**Tests.** Existing: `internal/edge/proto/join_test.go`, `claim-link.test.ts`,
`edge-link.test.tsx`, `desktop/deep-link.test.js`, `DeepLinkTest.kt`,
`web/e2e/run-deep-link.spec.ts`, the edge suite (`docs/testing.md`) for the
join page. Add: a link from R2's `ClaimLink` parses with R1's parser. The
upgrade test (`CLOUDFIELD_UPGRADE_FROM`, today `AETHER_UPGRADE_FROM`) and the
restart acceptance suite (`CLOUDFIELD_RESTART_FULL`, today
`AETHER_RESTART_FULL`; `docs/testing.md:299-433`) are unaffected: no session
or stored name changes.

**Cost and risk.** 2 pull requests, **medium**: the join button needs an app
from `v0.8.7` or later.
1. `feat(edge)`: accept cloudfield:// claim and join links everywhere a link is parsed (R1).
2. `feat(edge)`: print and open cloudfield:// claim and join links (R2).

**Moves with.** Onboarding help (`edge-link.tsx:696`), the Play description
(`android/listing/full-description.txt:10`), claim-link lines in
`docs/edge.md` and `docs/install.md`.

**Owner decision 14.** (a) the join button switches to `cloudfield://join`
once the hosted edge runs R2's edge, the copy link beside it for apps before
`v0.8.7` (pick); (b) keep `aether://join` on the button for good, seen on
hover and in the browser prompt. Rejected: switching emitters in the same
release as parsers; laptops update after their server, so a just-updated
server's link would meet older parsers.

**Release note.** "Claim and join links now start with `cloudfield://`;
`aether://` links keep working."

### Desktop app `aether-desktop` -> `cloudfield-desktop`

| Member | Where |
| --- | --- |
| `name: aether-desktop` = `app.name`, naming the data directory `aether-desktop` under `~/.config`, `~/Library/Application Support`, `%APPDATA%` | `desktop/package.json:2`, `main.js:46-48`, `user-data.js:9` |
| executable `aether-desktop[.exe]`, the Windows zip root | `electron-builder.yml:61,67`, `desktop_prebuilt.go:24` |
| launcher `~/.local/share/applications/aether-desktop.desktop`, printed by `gui build`; icon `aether-desktop.png`; `StartupWMClass=Aether` | `electron-builder.yml:15`, `gui_build.go:249`, `desktop.go:126,727` |
| renderer flag `--aether-shell-version=` | `desktop/main.js:490` |

A person sees them in `ps`, Task Manager > Details, `gui build` output,
`ls ~/.config` and `docs/install.md:428,440,1441-1495,1550-1554`. macOS
already runs `Cloudfield.app/Contents/MacOS/Cloudfield` (`desktop.go:100-102`);
there only the data directory is old.

**Readers.** The app is built per CLI version (`gui_build.go:176,283`), so
only code that finds another version's app needs both names: `DesktopAppExe`
(`internal/localops/desktop.go:98-106`), the Windows handoff
(`desktop_handoff.go:97`), `oldApp` (`rebuild.go:345-360`), `chooseUserData`
(`desktop/user-data.js:15-19`), and `scripts/install.ps1:745,1213`, served
from `main` and so live for every install the day it merges. Tooling:
`ci-suite.yml:661-662,702`, `install-test.sh:59,582-674`,
`update-smoke.ps1:337-457,702-905`.

**Steps.**

1. R1 (PR 1): `DesktopAppExe` returns `cloudfield-desktop[.exe]` when that
   file exists in the app directory, else `aether-desktop[.exe]`;
   `DesktopFromZip` and `oldApp` accept either; `install.ps1` looks up both
   process names and exe paths; `chooseUserData` also takes
   `cloudfield-desktop` as the earlier directory, so an R1 app run after an R2
   app keeps its data. The launcher gets `TryExec=<absolute exe path>` so a
   menu hides it once its executable is gone.
2. R2 (PR 2): `package.json` name `cloudfield-desktop`; `executableName`,
   `desktopName`, the icon file and the flag follow in the same commit. After
   the swap `InstallDesktop` removes `aether-desktop.desktop` when its `Exec`
   points into the install directory and runs `update-desktop-database`.
   When no app runs (`DesktopAppRunning`, `rebuild.go:207`; on Windows after
   the handoff waited for the old pids) and only `aether-desktop` exists
   under appData, the CLI renames it to `cloudfield-desktop`; otherwise it
   leaves it and the fallback keeps using it until the next build. The app
   never moves its own directory. `StartupWMClass` is set to the measured
   window class.
3. Old names stop being written in R2 and are read for good by
   `DesktopAppExe`, `oldApp` and `install.ps1`.

**On a live server.** Nothing on the server changes. On a laptop `cloudfield
update` rebuilds the app; Linux and macOS swap it while it runs (the old
process runs until quit), Windows waits for it to exit (`desktop_handoff.go`).
A running app's dashboard keeps working: its gateway is the running CLI.

**Downgrade and trial rollback.** The server trial is not involved.
`cloudfield update --version <older>` builds the older app into the same
folder; from R1 on it finds both names. Below R1: `aether-desktop.desktop`
returns (the new one is hidden by `TryExec`), the old app opens an empty
`aether-desktop`, announces the newest update once more (its only durable
file is `announced-updates.json`, `desktop/notify.js:587-588`), and takes
back the `aether://` handler (`main.js:611`).

**Half-finished.** The install swap is a rename (`desktop.go:398-421`). Lost
before the launcher: the old one is hidden by `TryExec`; lost before the data
rename: the fallback keeps `aether-desktop`. `cloudfield gui build` finishes both.

**By hand.** Pin the app to the dock or taskbar again (pins name
`aether-desktop.desktop` or `aether-desktop.exe`). After a downgrade below R1
and back, remove the empty old directory: `rm -rf ~/.config/aether-desktop`,
`rm -rf ~/Library/Application\ Support/aether-desktop`, or
`Remove-Item -Recurse "$env:APPDATA\aether-desktop"`.

**What breaks.** `pkill aether-desktop`, `Get-Process aether-desktop`,
autostart entries naming `aether-desktop.desktop`, `xdg-mime default
aether-desktop.desktop …`, AppLocker, Defender or firewall rules on the exe
path, and backups of `~/.config/aether-desktop`. No alias exists for a
process name.

**Tests.** The `ci-suite.yml` desktop job (`desktop-file-validate`, `test -x`)
and `scripts/install-test.sh` switch to the new names. Windows:
`install-test.ps1`, `install-smoke.ps1`, `update-smoke.ps1`, run by
`windows-install.yml:92,171-173,304`; `update-smoke.ps1` already updates a
published release's app (`$LegacyNameTag = 'v0.8.7'`, `:24`). Add a case from
the published stable (`-PublishedTag`): start its app, update with the new
CLI, assert the process is `cloudfield-desktop.exe`, the Start Menu shortcut
targets it, `%APPDATA%\cloudfield-desktop` exists and `aether-desktop` does
not; then `gui build` with the published CLI and assert the old app starts.
Unit: `desktop/user-data.test.js`, `internal/localops` tests for both names,
launcher removal and data rename. Upgrade and restart suites: server only,
unaffected.

**Cost and risk.** 2 pull requests, **medium**: a move with a fallback; pins
are lost once.
1. `feat(desktop)`: find the desktop app under either executable name (R1).
2. `feat(desktop)!`: name the desktop app's process, launcher and data directory cloudfield-desktop (R2).

**Moves with.** The zip asset `cloudfield-desktop-windows-<arch>.zip`
(releases), the CLI probe paths `desktop/main.js:79,83,127` (client),
`docs/install.md` lines above, `CONTRIBUTING.md:358-361`.

**Owner decision 13.** Data directory: (a) the CLI renames it when no app runs
(pick); (b) keep `aether-desktop` through the fallback already coded, which
costs nothing and leaves the old name in `~/.config` on every machine
installed before. Rejected: keeping the executable and launcher names fixed,
as the comments ask (`electron-builder.yml:11-13`, `main.js:293-295`); their
reason, a stale old launcher, is handled by removing it and by `TryExec`.
Bundle id: see "Stays".

**Release note.** "The desktop app now runs as `cloudfield-desktop` with its
data in `cloudfield-desktop`; pin it to the dock or taskbar again."

### Android id `io.aether.android` -> `ai.cloudfield.android` (class c)

Members: `applicationId` (`android/app/build.gradle.kts:50`), the shortcut's
`targetPackage` (`res/xml/shortcuts.xml:15`), the Play address
`?id=io.aether.android` (`android/listing/README.md:59`, a placeholder), the
developer verification registration (`android/listing/README.md:134`). Today a person sees
it with `adb shell pm list packages`; once on Play, in its address for good.
The app is not on Play (`docs/install.md:462-463`). Changing it makes a
second app: own storage, new device key, a new sign-in.

**Readers.** Android's package manager (an update installs only over the
same id and key); Play and developer verification, both from the first upload
(`android/listing/README.md:125-141`); the app's update check, which fetches
`<tag>/aether-android.apk` (`UpdateTarget.kt:62`); every released server's
preflight, which moves only to a release that publishes `aether-android.apk`
(`internal/serverupdate/preflight.go:26-31`). Download counts of
`aether-android.apk` (GitHub API, read 2026-12-03): 9 on `v0.10.0`, 6 on
`v0.9.0`, 3 to 11 on other releases.

**Steps.** All R1, before the first Play upload and before package-name
registration; neither can be undone.

1. The build makes two APKs from one source: `ai.cloudfield.android` and
   `io.aether.android` (the old app, still a full app; `shortcuts.xml` gets
   its own copy in a flavor source set). The `.aab` is the new id only.
2. The old app shows "Cloudfield moved to a new app" with **Download the new
   app** (`<tag>/cloudfield-android.apk`) and, once the new package is
   installed, **Remove this app** (opens App info; needs a `<queries>` entry).
3. Each release publishes `cloudfield-android.apk` (new id) and
   `aether-android.apk` (old-id build, not a byte copy) until the releases
   floor (owner decision 6); after it the old app's **Download update** gets
   a 404. The update check (`UpdateTarget.kt:62`, shared by both flavors)
   returns each flavor's own file: the old app never updates from
   `cloudfield-android.apk` (releases PR 2).

**On a live server.** Nothing changes. Each app is its own device; both work
until the old one is removed. Meanwhile Android asks which opens a link, and
both notify if both had it on.

**Downgrade and trial rollback.** A server rollback touches neither app. An
older `aether-android.apk` installs over the old app only; the new app offers
updates only from releases with `cloudfield-android.apk`, never a downgrade.

**Half-finished.** New app not signed in: the old one still works with its
banner. Old app removed first: the new one signs in as usual. No shared state.

**By hand.** On the phone: install the new app, sign in, turn on **Notify
this device**, remove the old app. Then `cloudfield device list` and
`cloudfield device revoke <device-id>` (`cmd/aether/device.go:20-22`); the old
push subscription drops when the distributor answers 404 or 410
(`internal/push/webpush.go:271`).

**What breaks.** MDM allow-lists, `adb shell am start -n io.aether.android/…`,
automation addressed to the package, the push distributor's per-app
registration. No alias exists for a package name. A server that approves
devices approves the phone again (`docs/install.md:478-480`).

**Tests.** `make android` (JUnit, both APKs); `scripts/android-verify-signature.sh`
on both; `scripts/android-verify-signature-test.sh` and
`scripts/android-version-code-test.sh` (`make test-scripts`); add a
`UpdateTargetTest.kt` case per app. No device suite exists
(`docs/testing.md:1383-1391`), so one manual pass: install `v0.10.0`'s
`aether-android.apk`, update to R1, follow the banner, sign in, receive a
notification, remove the old app. Upgrade and restart suites unaffected.

**Cost and risk.** 4 pull requests, all R1, **high**: every person with the
app installs a new one and signs in again.
1. `build(android)`: build the app as ai.cloudfield.android, and the old id from the same source.
2. `feat(android)`: tell people in the old app to install the new one.
3. `build(release)`: publish the new app beside the old one.
4. `docs(android)`: explain the move in the install guide and the Play listing notes, and name both package ids in `docs/privacy.md:7` and `docs/notices.md:3` (the Play listing links the privacy policy).

**Moves with.** APK asset names (releases), `android/listing/`,
`docs/install.md:460-481`, `README.md:66-71`.

**Owner decision 9.** (a) `ai.cloudfield.android` before the first Play
upload, old app with a move banner until the floor (pick: a handful of
sideloaded phones, and the Play address is permanent); (b) keep
`io.aether.android` for good, as decision 5 of the 2026-11-15 plan chose: no
cost now, `io.aether` in the Play address forever. Rejected: publishing the
new id under `aether-android.apk` with no banner; each old app's Update would
install a second app without saying why.

**Release note.** "The Android app is now `ai.cloudfield.android`: install
`cloudfield-android.apk`, sign in, then remove the old app."

### `aether-mark.png`, Play feature graphic -> `cloudfield-mark.png`

`web/public/aether-mark.png` is the old mark, the source of
`scripts/make-icons.py:21`, which also writes `FEATURE_WORDMARK = "aether"`
(`:37`) into `android/listing/feature-graphic.png`. A contributor reads it in
`CONTRIBUTING.md:386-389`; Play would show the graphic.

- **Readers.** Only `make-icons.py` (`git grep aether-mark`); nothing at run time.
- **Steps.** R1 (main): render the Cloudfield mark to
  `web/public/cloudfield-mark.png`, point `SOURCE` and `FEATURE_WORDMARK` at
  it, regenerate the graphic, delete `aether-mark.png`. Before the first Play upload.
- **On a live server, downgrade, half-finished, by hand.** Nothing; a
  bookmarked `/aether-mark.png` gets a 404.
- **What breaks.** Nothing reads it.
- **Tests.** `python3 scripts/make-icons.py`; the design review loop on the graphic.
- **Cost and risk.** 1 pull request, **low**. `build(android)`: draw the Play feature graphic from the Cloudfield mark.
- **Moves with.** `android/listing/README.md:87-88`. **Owner decision 17**:
  regenerate now from the Cloudfield logo set (pick) or use the owner's own art.
- **Release note.** "The Play graphic shows the Cloudfield mark."

### `make android` caches `~/.cache/aether/android-*` -> `~/.cache/cloudfield/android-*`

`ANDROID_GRADLE_HOME ?= $(HOME)/.cache/aether/android-gradle` (`Makefile:125`)
and `ANDROID_CLI_CACHE ?= $(HOME)/.cache/aether/android-cli` (`:177`); a
contributor finds gigabytes there.

- **Readers.** Only the Makefile (none in `.github/`, `docs/`, `CONTRIBUTING.md`).
- **Steps.** R1 (main): change both defaults. A setup that sets either variable is unaffected.
- **On a live server, downgrade, half-finished.** Nothing; an older checkout uses the old path.
- **By hand.** Once: `rm -rf ~/.cache/aether/android-gradle ~/.cache/aether/android-cli`.
- **What breaks.** Nothing; the first build is cold.
- **Tests.** `make android` twice (second run warm).
- **Cost and risk.** 1 pull request, **low**. `build(android)`: keep make android's caches under ~/.cache/cloudfield.
- **Moves with.** Client's cache rename, so `~/.cache/aether` is no longer made.
- **Release note.** None (contributor only); the commit says it.

### Old desktop names `Aether`, `Aether.app`, `Aether Desktop`, `Aether.lnk` (done)

`RetireLegacyDesktop` (`internal/localops/rebuild.go:274`, called from
`cmd/aether/gui.go:134`) removes the old app once the Cloudfield app has
started, leaving its data directory; shipped in `v0.8.7` (#980), tested by
`update-smoke.ps1` from `v0.8.7` (`:24`). `legacyProductName = "Aether"`
(`desktop.go:45`) stays as the retire target. Readers, steps, rollback, by
hand, what breaks: nothing left. Cost 0. Release note: none.

### Desktop package maintainer address `aether@users.noreply.github.com` (A22, class b, core)

Handed over by the name sweep on 2026-12-03 and put in core with the other
names programs read. The desktop package's author address
(`desktop/package.json:10`) and the deb's `maintainer:`
(`desktop/electron-builder.yml:70`, which a deb target needs). A person sees
it with `dpkg -s` on a deb built by hand with electron-builder from
`desktop/` (`cloudfield gui build` builds only the unpacked target,
`internal/localops/desktop.go:194`), or in `desktop/package.json`; nothing publishes the deb (`publish: null`,
`electron-builder.yml:88`). **Readers.** `electron-builder` at build time;
`dpkg` and package managers from the built deb. Nothing in Cloudfield reads
it. **Steps.** 1 (R1, `main`): first find evidence that the project controls
an address: who receives its mail, shown by the project's owner. No
address is proposed here. Then change both lines to it in one pull
request. Without that evidence the address stays, and the row records why.
**On a live server, downgrade, half-finished:** nothing; a deb built
before keeps its address. **What breaks.** Nothing reads it. **Tests.**
`make public-audit`; a deb built by hand shows the new address in
`dpkg -s`. **Cost and risk.** 1 PR, **low**. **Moves
with.** Nothing. **Release note.** None.

### Stays: only programs read these

| Name | Why it stays | To see it |
| --- | --- | --- |
| Old-scheme registrations: `x-scheme-handler/aether` (`desktop.go:726`), `CFBundleURLSchemes`/`HKCU\Software\Classes\aether` (`electron-builder.yml:43-47`, `main.js:611`), Android `aether` filters (`AndroidManifest.xml:60-68`), shells' `aether:` re-spelling | how old links keep opening | `xdg-mime query default x-scheme-handler/aether`; `reg query HKCU\Software\Classes\aether`; the app's `Info.plist` |
| Desktop bundle id `io.aether.desktop` (`electron-builder.yml:8`, `rebuild.go:355`) | macOS keys notification and microphone grants to it; owner decision 13: leave (pick) or rename in 1 PR and re-ask both permissions | `mdls -name kCFBundleIdentifier /Applications/Cloudfield.app` |
| Android internals: namespace and package `io.aether.android` (`build.gradle.kts:43`), prefs file `aether` (`Prefs.kt:5`), `libaether.so`, `AetherPushService`, `io.aether.android.*` actions, `aether-push`, notification and logcat tag `aether`, `aether-gateway`, `Theme.Aether`, `rootProject.name aether-android`, `aetherVersionName`/`Code` | read by Android and the app; the prefs name must stay while the old-id APK is built from the same source. `ic_stat_aether` is renamed by source's identifiers PR | `adb logcat -s aether`; `adb shell dumpsys notification`; unpack the APK |
| Dashboard `localStorage` (`aether.ui` …), `sessionStorage` (`aether.token` …), IndexedDB `aether-terminal-history` | a rolled-back server serves the old dashboard on the same origin; a rename drops drafts and sign-in each time | browser developer tools > Application |
| Service-worker messages `aether:open-run`, `-workspace`, `-url`, event `aether:push-changed`, notification tag `aether` (`web/public/sw.js:55,122-125`) | a cached worker and an open tab can be different builds | developer tools > Service workers |
| `aether-dictation`, `application/x-aether-home-path`, `aether-sudo` (`internal/domain/input.go:24`) | the first two never leave the page; the third is an API value older servers send | developer tools; the run input request body |
| Font families `Aether Symbols`, `Aether Nerd Symbols` (`web/src/index.css:71,78,85`) | renamed anyway by source's identifiers PR (R1 main), cost 0 here | developer tools > Computed > font-family |
| Bridges `window.aetherDesktop` (`preload.js:55`), `window.AetherAndroid` (`PushBridge.kt:19`) | installed shells expose only these names | the app's developer console |
| `resources/aether-cli.json`, `package.json` keys `aetherCliPath`, `aetherCliVersion` (`main.js:29`) | `oldApp` recognises apps of every version by the file (`rebuild.go:358`) | open the app's `resources` folder |
| Wake pattern `^(?:Aether\|Cloudfield) has …` (`web/src/store/session-rows.ts:80`) | already reads both; old transcripts keep the old word | read the file |
| Dashboard cookies | none exist (`grep -rni cookie web/src internal/localgw internal/server`); `__Host-aether_edge_*` are the edge's | - |

Records found in these files and designed elsewhere: `%LOCALAPPDATA%\Programs\Aether`,
`aether.exe`, `AETHER_BIN`, `AETHER_SHELL_EXE`, `AETHER_PACKAGED`, `.aether-staging-*`
and other dot names, Android `files/.config/aether`, `<id>.aether`
(`desktop/main.js:520`), caches `desktop-build` and `node`, the sync daemon
(client); `aether-android.apk`, `.aab`, the desktop zip, `io.aether.client`,
`InternalName` (releases); MCP names in the dashboard (connectors);
`aether-dashboard` in `web/package.json:2` (source).

### Stays: would become a different thing

None in this group. `io.aether.android` is class c, and the plan proposes to
change it (above, decision 9).

### Text that still says aether

Fixed by the copy sweep; 106 lines (the design counted 104 and missed
`android/listing/data-safety.md:49`).

| Where | Lines | Examples |
| --- | --- | --- |
| Dashboard `web/src`, tests excluded | 82 in 35 files | `components/connection-error.tsx`, `shell/connection.tsx`, `cli-update-banner.tsx`, `update-banner.tsx`, `routes/onboarding/*`, `members/sign-ins.tsx`, `settings/connectors.tsx` (also counted by connectors); most are commands with a Copy button naming `aether-server`, `systemctl … aether-server` or the remote `aether`, and follow those renames |
| Desktop dialogs and stderr | 10 | `desktop/main.js:150,151,158,161,162,163,188,206,264,267` (`161,163` name `AETHER_BIN`) |
| Android app | 4 | `res/values/strings.xml:39` (follows the APK name), `Gateway.kt:125,193`, `UpdateNotice.kt:225` |
| Play listing | 10 | `full-description.txt:10` (`aether://run`), `README.md:20,49,59,87,88,134` (59 and 134 change in Android PR 4, 87-88 in the graphic PR), `data-safety.md:20,48,49` |

### Not known

- The Electron window's `WM_CLASS` on Linux; `StartupWMClass=Aether` may
  already be wrong. Run `xprop WM_CLASS` and click the window.
- `app.name` and the data directory on packaged macOS and Linux builds:
  `ls ~/.config` or `~/Library/Application Support` after `cloudfield gui
  build` (Windows is shown by `update-smoke.ps1:913-916`).
- Whether macOS writes `io.aether.desktop` files under `~/Library`: check on a
  Mac after a build. Decision 13.
- Whether `--aether-shell-version` shows in `ps`: `ps -ef | grep
  shell-version` while the app runs.
- How many phones run the app: no telemetry; download counts include
  automated fetches. Decision 9.

## Git names

Today a member's clone has a remote named `aether` at `ssh://aether@...`
(or `<server id>.edge.aether.invalid` through an edge), and commits
Cloudfield makes say `aether:` and `aether@localhost`. After this plan the
remote is `cloudfield`; new commits, keys and refusals say `cloudfield`;
old clones and old commits keep working as they are.

Code read at `204dfacdd`, older releases with `git show <tag>:<path>`, git
behaviour tested with git 2.43.0 in scratch repositories. The server's git
transport never sees the client's remote name: sshd reads only the git
command and the workspace id (`internal/sshd/session.go:147-170`).

### `aether` remote, `ssh://aether@...`, `edge.aether.invalid` -> `cloudfield`, `ssh://cloudfield@...`, `<server id>.edge.cloudfield.invalid`

One family: the remote name, the saved `user` and the URL are compared
together, so they change in the same pull requests.

**Readers.** All client code; every CLI from `v0.8.7-beta.14` to `v0.10.0`
hard-codes `"aether"` the same way.
- Remote name: push and the dashboard's push and compare refuse without it
  (`internal/localops/push.go:197-199`); pull fetches into
  `refs/remotes/aether/<branch>` (`pull.go:248`) and tracks only if
  `remoteExists(repo, "aether")` (`pull.go:84`); `link --repo` runs `git
  remote add aether` (`internal/localops/link.go:179`); `LinkedRepos` finds
  a legacy `repo`-only clone through it (`localops/link.go:90-103`); the
  gateway answers `"remote":"aether"` (`internal/localgw/local.go:497,645`);
  the sync daemon defaults `--remote aether` (`cmd/aether/daemon.go:59`,
  `internal/syncd/syncd.go:142-143`) and installed units omit it
  (`internal/localops/daemon.go:49-51,86`).
- SSH user: `cli.GitURL` default (`internal/cli/channel.go:334-338`), saved
  `User: "aether"` (`internal/cli/link.go:149`), daemon `--user`
  (`cmd/aether/daemon.go:57`). Compared byte for byte by
  `checkRemoteWorkspace` (`localgw/local.go:722`) and by prefix in
  `MovedGitURL` (`internal/cli/config.go:180`). The server ignores the user
  for a known key (`internal/sshd/server.go:418`).
- Edge host: `edgeDomain` (`internal/cli/edge.go:22`), read by
  `ServerIDFromEdgeHost` in `GitSSHEnv` (`internal/cli/edgessh.go:119-132`)
  and `edge-ssh`; `.invalid` never resolves, so no DNS or server reads it.
  `core.sshCommand` is the quoted path of the file found as `aether` on PATH
  (`edgessh.go:95-104`); `aetherEdgeSSH` recognises only `aether` and
  `aether.exe` (`localops/link.go:260-270`).
- Other people's tooling: shell and git aliases (`git push aether`), scripts
  and CI reading `refs/remotes/aether/*`, IDE remote choices, hand-written
  daemon units with `--remote aether`. Docs that tell a person to type it
  (`docs/quickstart.md`, `networking.md`, `edge.md`, `install.md`,
  `teams.md`, `local-gateway.md`) and dashboard copy
  (`review-commands.tsx`, `repo-step.tsx`, `workspace-create.tsx`,
  `workspace-repository.tsx`).

**Steps.**
1. **R1, PR 1: accept both, still write `aether`.** One resolver in
   `internal/localops` replaces every hard-coded `"aether"`: of the remotes
   `cloudfield` and `aether` it picks the one whose URL names this link's
   git host (`cfg.GitHost()`), `cloudfield` if both do; a `cloudfield`
   remote pointing elsewhere (a contributor's upstream) is ignored. Pull and
   compare fetch into `refs/remotes/<resolved>/`; the gateway answers the
   resolved name and the dashboard copy uses it. Daemon `--remote`/`--user`
   defaults become empty and resolve at start; an explicit name that is
   missing falls back to the other, logged once. `checkRemoteWorkspace` and
   `MovedGitURL` compare host, port and path, not the user.
   `ServerIDFromEdgeHost` accepts both domains; `aetherEdgeSSH` also accepts
   `cloudfield` and `cloudfield.exe`.
2. **R2, PR 2: write `cloudfield`, rename on next use** (owner decision 10).
   New links add `cloudfield` with user `cloudfield` and the new edge host.
   `link --repo`, `edge link`, `workspace import`, Add remote, pull, push and
   compare rename an existing clone in this order, each step safe to repeat:
   (1) copy a `repo`-only config into `repos` (`KeepLegacyRepo`) so an older
   CLI still finds it; (2) if an installed sync daemon runs another binary,
   skip and say why; (3) both remotes with one URL: use `cloudfield` and
   print `git -C <repo> remote remove aether`; different URLs: refuse and
   name both; (4) `git -C <repo> remote rename aether cloudfield`; (5) `git
   -C <repo> remote set-url cloudfield <url>` with the new user and host,
   and `user` in `config.json` for every clone of that link; (6) rewrite
   `core.sshCommand` only if a released binary wrote it, preferring a
   `cloudfield` PATH entry that is the same file (on Windows
   `cloudfield.cmd` is not, so `aether.exe` stays); (7) print what moved,
   any `alias.*` naming `aether`, and the undo line, and mark the clone done
   in `config.json` so an undo sticks.
3. Old names stop being written in R2 and are read forever; untouched
   clones keep them.

`git remote rename` (tested) moves the URL, every `pushurl`, the default
fetch refspec, `branch.*.remote`, `branch.*.pushRemote`,
`remote.pushDefault` and every `refs/remotes/aether/*` with reflogs. It
leaves `alias.*`, `core.sshCommand`, global config and everything outside
`.git/config`, and exits 3 ("remote cloudfield already exists") if the name
is taken.

**On a live server.** Nothing changes or restarts on the server. Sessions
from before the update keep publishing; a clone fetches their branches
under whichever remote name it has. Other members are untouched until their
own CLI touches their own clone. A sync daemon restarts itself within 30
seconds of its binary being replaced (`internal/syncd/syncd.go:178-184,230-234`);
a `cloudfield gui` started from a terminal runs old code until restarted.

**Downgrade and trial rollback.** Server rollback or `--allow-downgrade`:
no effect. A CLI older than R1 on a renamed clone (a `--version` downgrade
or a stale gateway): push and compare print "`<repo>` has no aether remote
yet; add it first with the Add remote button or `aether link --repo`"; the
daemon's fetch fails each cycle; pull still works and recreates
`refs/remotes/aether/`; an edge-linked clone gets `ssh: Could not resolve
hostname <server id>.edge.cloudfield.invalid`. A CLI at R1 reads both. Undo:
`git -C <repo> remote rename cloudfield aether`, plus on an edge-linked
clone `git -C <repo> remote set-url aether ssh://aether@<server
id>.edge.aether.invalid/<workspace id>.git`.

**Half-finished.** Stopped after step 4: the URL keeps the old user and
host, which R1 and later read; the next touch runs step 5. Whether a power
cut inside `git remote rename` can move config but not all refs is not
known; stale `refs/remotes/aether/*` sit unused and the next fetch fills the
new namespace. Check with `git -C <repo> for-each-ref refs/remotes`; drop
leftovers with `git -C <repo> for-each-ref --format='delete %(refname)'
refs/remotes/aether/ | git -C <repo> update-ref --stdin`.

**By hand.** Nothing for someone using Cloudfield's own commands. Someone
whose alias or script types `aether` edits it, or renames back with `git -C
<repo> remote rename cloudfield aether`; the resolver finds that remote by
URL and the mark keeps it from being renamed again.

**What breaks.** Aliases naming `aether`, scripts or CI reading
`refs/remotes/aether/*`, a person's own fetch refspec outside
`refs/remotes/aether/`, IDE remote choices (not known), `~/.ssh/config`
blocks matching `*.edge.aether.invalid` (the docs suggest none). Git has no
remote alias and a second remote with the same URL doubles every fetch, so
nothing covers them; each fails loudly in git's words. Upstreams and
`pushurl` follow the rename; a `User aether` ssh block keeps working.

**Tests.** Update `internal/localops/{link,push,pull,compare,daemon_unit,edge}_test.go`,
`internal/syncd/{syncd,integration,edge}_test.go`,
`internal/localgw/{local,repo}_test.go`,
`cmd/aether/{link,links,link_edge}_test.go`, and the dashboard specs
`web/e2e/onboarding-configuration.spec.ts`,
`onboarding-second-member.spec.ts` (printed remote). New cases: a clone
linked by old code, then touched; both remotes with the same and different
URLs; a foreign `cloudfield` remote; a `repo`-only config; a daemon unit
with no `--remote`; both edge domains and file names. No client upgrade
test exists: `CLOUDFIELD_UPGRADE_FROM` (today `AETHER_UPGRADE_FROM`,
`internal/server/upgrade_release_integration_test.go:24`) names a server
binary. PR 3 adds a variable beside it naming a published CLI: link with
it, touch with this build, run it again; assert its exact refusal, that
pull works and that the undo line restores it, for a direct and an
edge-linked clone. The restart acceptance suite
(`TestIntegrationRestartAcceptance`, `CLOUDFIELD_RESTART_FULL=1`) needs
nothing: the server is not involved.

**Cost and risk.** 3 PRs, **medium**: it changes state in a person's
repository and breaks their own aliases, loudly.
1. `feat(localops): accept a checkout remote named cloudfield or aether` (R1)
2. `feat(localops): name the checkout remote cloudfield and rename the old one on next use`, with dashboard copy and docs (R2)
3. `test(localops): run a published CLI against a clone this build renamed` (R2)

**Moves with.** The daemon's `--remote` and `--user` defaults; the client
group's change of the `aether` command in the same lines.

**Release step.** R1->R2: the readers are the laptop CLI, the dashboard it
serves and the desktop shell, so a CLI back at R1 still works.

**Release note.** "The git remote Cloudfield adds is now `cloudfield` at
`ssh://cloudfield@...`; an existing `aether` remote is renamed the next time
Cloudfield pulls or pushes there, and git aliases naming `aether` need the
new name."

### committer `Cloudfield <aether@localhost>` -> `Cloudfield <cloudfield@localhost>`

- **Readers.** None in product code. Writers only:
  `internal/gitengine/checkout.go:379` (session end, stop, recovery),
  `files.go:775,778,780` (dashboard file save; also the author when a run
  has no owner), `vm_commit.go:91,97`, `evidence.go:547,549`. Other people's
  tooling: `.mailmap`, GitHub rulesets or bots matching the address.
- **Steps.** One constant replaces the five sites, written from R1; nothing
  needs to accept both. Old commits keep `aether@localhost` forever:
  rewriting would change every hash a pull request points at.
- **On a live server.** Every server-made commit after the update has the
  new address, including the end-of-session commit of a session started
  before it, so one branch can show both. Agent commits are the member's.
- **Downgrade and trial rollback.** The old binary writes `aether@localhost`
  again; trial commits keep the new one. No state depends on it.
- **Half-finished.** Not possible. **By hand.** Nothing.
- **What breaks.** A `.mailmap` line, ruleset or bot rule matching
  `aether@localhost` must add the new address; git has no alias.
- **Tests.** Update `internal/server/github_integration_test.go:442`,
  `internal/gitengine/integration_test.go:275`; in
  `TestIntegrationUpgradeFromReleaseMidTurn` assert that the session started
  on the release ends with a commit by `cloudfield@localhost`. Restart
  acceptance suite: nothing new.
- **Cost and risk.** 1 PR, **low** (write-only):
  `fix(gitengine): commit as Cloudfield <cloudfield@localhost>` (R1).
- **Moves with.** Nothing. Owner decision 11 (`cloudfield@localhost`; an
  address at `cloudfield.ai` could be claimed on GitHub by whoever reads its
  mail).
- **Release note.** "Commits Cloudfield makes use the committer
  `cloudfield@localhost`; earlier commits keep `aether@localhost`."

### fallback author `<member-id>@aether.local` -> `<member-id>@cloudfield.local`

- **Readers.** `fallbackGitEmailDomain` (`internal/domain/domain.go:766`)
  feeds a container's `GIT_AUTHOR_EMAIL`/`GIT_COMMITTER_EMAIL` at launch
  (`internal/scheduler/scheduler.go:1270-1273`), the run's stored
  `gitAuthorEmail` (`launch.go:551`), the home's `~/.gitconfig`
  (`internal/memberhome/signing.go:153-154`) and `Co-authored-by` trailers,
  which `coAuthorTrailers` dedupes by exact address
  (`internal/scheduler/coauthors.go:149-169`). A person sees it in
  `cloudfield member git`, `docs/quickstart.md` and `docs/teams.md:586`.
- **Steps.** (1) PR 1: `coAuthorTrailers` treats `<id>@aether.local` and
  `<id>@cloudfield.local` as one address; without it the owner of a session
  launched before the switch is credited twice on its commits. (2) PR 2: the
  constant becomes `@cloudfield.local`; `~/.gitconfig` is rewritten only
  where it is written today (`github connect`, the signing migration);
  containers take the address from their environment. Old commits keep
  `@aether.local`; the dedupe reads both forever.
- **On a live server.** Sessions from before the update keep `@aether.local`
  for agent commits until relaunched; server-made commits take the new
  address; the equivalence stops the double credit.
- **Downgrade and trial rollback.** The reader is the server itself, so the
  release in between does not protect the trial rollback: a host can jump
  from `v0.10.0` to R2 and roll back to `v0.10.0`, which lacks the
  equivalence. Worst case: one duplicate `Co-authored-by` trailer on a
  session launched during the trial, if that session survives the restore
  of `aether.db.pre-update` (not known).
- **Half-finished.** Not possible: the address is derived on read.
- **By hand.** Optional: `cloudfield member git --email <address>`.
- **What breaks.** A `.mailmap` or repository rule matching
  `@aether.local`. Members with no email show two addresses in `git
  shortlog -sne`; neither matches a GitHub account, so GitHub attribution
  is unchanged. A repository can add the `.mailmap` line
  `<id>@cloudfield.local <id>@aether.local`.
- **Tests.** `cmd/aether/membergit_test.go:25`, `internal/domain` tests,
  `internal/scheduler` co-author tests with a run whose `gitAuthorEmail` is
  the old address; in `TestIntegrationUpgradeFromReleaseMidTurn` assert no
  duplicate trailer for an owner without an email.
- **Cost and risk.** 2 PRs, **low**:
  `fix(scheduler): count both fallback domains as one co-author` (R1);
  `feat(domain): give members with no git email <id>@cloudfield.local` (R2).
- **Moves with.** Co-author trailers. Owner decision 11 (rename, or keep
  `@aether.local`). Release R1->R2 as the first page has it; by the rule
  above the split helps only hosts that ran R1, and both PRs could ship in
  R1 at the same cost.
- **Release note.** "Members with no git email now commit as
  `<id>@cloudfield.local`; earlier commits keep `<id>@aether.local`."

### commit subject `aether: ` -> `cloudfield: `

- **Readers.** None in product code. Writers:
  `internal/scheduler/supervise.go:188`, `evidence.go:217`, `steer.go:1043`
  (`wip: ` stays for failure), and the hidden evidence subject `aether
  evidence <packet> for session <run>` (`internal/gitengine/evidence.go:552`,
  under `refs/aether/evidence/`, never pushed; changed to keep one
  constant). Documented in `docs/coordination.md:1605`. Other people's
  tooling: commit linters or changelog scripts matching `aether:`.
- **Steps.** All writers use `cloudfield: ` from R1; nothing to accept.
- **On a live server.** A session started before the update and finished
  after it gets `cloudfield: `.
- **Downgrade and trial rollback.** The old binary writes `aether: ` again;
  no state depends on it.
- **Half-finished.** Not possible. **By hand.** Nothing.
- **What breaks.** A linter or script matching `aether:`; no alias.
- **Tests.** Update `internal/scheduler/capture_boot_test.go:289`,
  `internal/server/chaos_reboot_integration_test.go:135,275`; assert the
  finished session's subject in `TestIntegrationUpgradeFromReleaseMidTurn`.
- **Cost and risk.** 1 PR, **low**:
  `fix(scheduler): start Cloudfield's commit subjects with cloudfield:` (R1).
- **Moves with.** Nothing. Owner decision 11 (`cloudfield:` or no prefix;
  the pick keeps the success/`wip:` contrast).
- **Release note.** "Commits Cloudfield makes when a session finishes start
  with `cloudfield:`."

### signing key title `aether <id>`, `~/.ssh/aether_signing.pub` -> `cloudfield <id>`, `~/.ssh/cloudfield_signing.pub`

- **Readers.** The `.pub` is read only by the `gh ssh-key add` the same
  server runs (`internal/scheduler/github.go:208-211`). A `.gitconfig` still
  naming `~/.ssh/aether_signing` signs through the `.pub` beside it; after
  the signing migration `ConfigureGit` writes `key::` literals
  (`internal/memberhome/signing.go:153-156`). Nothing matches the comment
  (`internal/signing/signing.go:300`). Other people's tooling: an
  `allowed_signers` file or audit script matching title or comment.
- **Steps.** From R1, new registrations get title and comment
  `cloudfield <id>`; keys already on GitHub keep their title. The server
  writes and uploads `cloudfield_signing.pub` and deletes
  `aether_signing.pub` only when the home's `user.signingkey` starts with
  `key::`; otherwise it keeps writing both.
- **On a live server.** Running containers see the home change; their
  `~/.gitconfig` holds a `key::` literal, so signing does not read the file.
- **Downgrade and trial rollback.** The old server's `github connect`
  writes `aether_signing.pub` again before uploading; a home may hold both.
- **Half-finished.** New file written, old not yet removed; the next
  `Ensure` removes it.
- **By hand.** Optional: retitle a key on GitHub by deleting and re-adding
  it (effect on old signed commits not known).
- **What breaks.** Scripts matching the title or comment; no alias.
- **Tests.** `internal/signing` and `internal/memberhome` tests (names,
  deletion rule); `internal/scheduler` GitHub connect tests (title).
- **Cost and risk.** 1 PR, **low** (also covers the sessions group's row):
  `fix(signing): title and name commit-signing keys after Cloudfield` (R1).
- **Moves with.** Nothing.
- **Release note.** "Commit-signing keys Cloudfield registers on GitHub are
  titled `cloudfield <member-id>`; keys already registered keep their
  title."

### `aether:` in push and fetch refusals -> `cloudfield:`

- **Readers.** None: `git grep 'aether: rejected'` finds only writers, the
  update hook (`internal/gitengine/engine.go:309,315,323`) and sshd's stderr
  (`internal/sshd/session.go:175,189,205,273`). Documented in
  `docs/teams.md:400,436`. Other people's tooling: a script grepping push
  output.
- **Steps.** The text says `cloudfield:` from R1. The hook is rewritten
  atomically whenever its bytes differ and the workspace is touched
  (`engine.go:353-379`).
- **On a live server.** Each repository gets the new hook at its next fetch
  or push; a push during the update sees the old hook or the new, never
  half.
- **Downgrade and trial rollback.** The old server rewrites the old text on
  the next touch; both texts protect `aether/run-*` and `cloudfield/run-*`
  (`engine.go:318`).
- **Half-finished.** Some repositories with new text, some old; both
  enforce the same rules.
- **By hand.** Nothing. **What breaks.** A script grepping `aether:
  rejected`; no alias.
- **Tests.** `internal/sshd/workspace_streams_test.go:222`;
  `internal/gitengine` hook tests that compare the text.
- **Cost and risk.** 1 PR, **low**:
  `fix(gitengine): start the server's git refusals with cloudfield:` (R1).
- **Moves with.** The CLI error prefix `aether:` (`cmd/aether/main.go:27`,
  client group), so one push shows one prefix.
- **Release note.** "Pushes and fetches the server refuses now say
  `cloudfield:` before the reason."

### checkout keys `aether.base`, `aether.branch`, `aether.workspace` -> `cloudfield.*`

- **Readers.** None: the server never reads them back
  (`internal/gitengine/checkout.go:17-21`) and no Go, web or script reads
  them. Writers: `checkout.go:22-26,198-206` (containers),
  `internal/guest/helper/git_linux.go:316-320` (VM images). A person or
  agent meets them in `git config --list` in `/workspace`; documented in
  `docs/vm-guest.md` and `docs/local-gateway.md`. Other people's tooling: an
  agent skill reading `git config aether.base`.
- **Steps.** From R1 new checkouts get `cloudfield.*` only; existing ones
  keep theirs. Writing both would keep `aether` in every session.
- **On a live server.** Sessions from before the update keep `aether.*`; a
  VM image built before the change writes `aether.*` until rebuilt.
- **Downgrade and trial rollback.** New checkouts get `aether.*` again.
- **Half-finished.** Not possible. **By hand.** Nothing.
- **What breaks.** A script reading `aether.base` gets nothing in new
  sessions; fix: `git config cloudfield.base`. No alias.
- **Tests.** `internal/gitengine` checkout tests, `internal/guest/helper`
  tests; in `TestIntegrationUpgradeFromReleaseMidTurn` assert the old
  session keeps `aether.base` and a new one has `cloudfield.base`.
- **Cost and risk.** 1 PR, **low**:
  `fix(gitengine): record a session's base in cloudfield.* git config keys` (R1).
- **Moves with.** Nothing.
- **Release note.** "New sessions record base, branch and workspace in
  `cloudfield.base`, `cloudfield.branch` and `cloudfield.workspace`."

### legacy branches `aether/run-*`: leave

New sessions already get `cloudfield/run-`, and every reader accepts both
(`internal/gitengine/slug.go:59-66`, `engine.go:318`,
`internal/syncd/git.go:20`). `aether/run-` is still written for a workspace
whose repository has a branch named `cloudfield`, because git cannot hold
`refs/heads/cloudfield` beside `refs/heads/cloudfield/run-*`
(`checkout.go:237-239,264-271`).

**Reason.** Existing branches are stored in `runs.branch` and are heads of
open pull requests on GitHub; renaming them breaks those. The remaining
writer would need a third prefix that no installed daemon fetches
(`syncd/git.go:20`) and that a server rolled back to `v0.10.0` does not
protect from force-pushes (its hook matches two prefixes).

**Rejected alternative.** A third prefix (for example `cloudfield-run/`)
for that case: 2 PRs, accept in R1, write in R2; installed daemons and
pulls miss those branches until they update. Not a numbered decision; the
owner can overrule at that cost.

### Stays: only programs read these

| Name | Why it stays | To ever see it |
| --- | --- | --- |
| `refs/aether/*` in snapshot stores | retention roots; a rolled-back server lists only `refs/aether/` (`internal/gitengine/snapshot_retention.go:189`) and its `git gc` would drop history | `git for-each-ref` in `<data-dir>/checkouts/<run>.diffsnap` on the server |
| `refs/aether/*` in workspace repositories, `transfer.hideRefs = refs/aether` | older servers hide only the exact string `refs/aether` (`engine.go:340-352`); a new namespace would be shown to clients | `git for-each-ref` in `<data-dir>/repos/<ws>.git`, as `docs/failure-handling.md` shows admins |
| `aether.mirror.base`, `.generation`, `.active-generation` | the generation is a high-water mark a rollback must still read (`internal/gitengine/mirror.go:130-132`) | `git config --list` in a mirrored workspace's bare repository |
| `aether-prepared` | built VM images compare the exact HEAD text (`internal/gitengine/vm.go:42`); renamed to the run branch on first boot | inspect a prepared checkout disk before its first boot |
| `aether-evidence-prune` | marker living about 30 seconds; a rolled-back server would miss a pending prune (`evidence.go:300`) | list `<data-dir>/repos/<ws>.git/` right after evidence is removed |
| temp names (`.git/index.aether`, `.aether-file-*`, `aether-patch-*`, `aether-evidence-*`, `aether-signing-*`, `.gitconfig.aether-tmp*`, `/tmp/aether-runrepo-*` ...) | each lives one operation; the diff watch must keep skipping `.aether-` crash leftovers (`diffwatch.go:318`) | `ls` the temp directory mid-operation, or `git status` in a session after a crash mid file save |
| mirror deploy key comment `aether mirror deploy key` | only inside the private key file; the public key shown has no comment (`internal/mirror/keys.go:76-77`) | open `<data-dir>/mirrors/<ws>/private_key.<generation>` on the server |

`/run/aether/co-authors` is in the sessions section; `<data-dir>/repos`,
`checkouts` and `mirrors` move with the data directory (server host).

### Stays: would become a different thing

None. The collectors guessed class c for the SSH user and the edge host;
both live only in clones and only the CLI reads them, so they are renamed
above.

### Text that still says aether

12 lines name the `aether` command around git; the copy sweep fixes them.
Where a line also names the remote (`repo-step.tsx:317`,
`workspace-create.tsx:112`, `push.go:198`), that part changes in remote
PR 2. Lines: `web/src/routes/onboarding/repo-step.tsx:317`;
`web/src/components/workspace-create.tsx:110,112`;
`web/src/components/workspace-repository.tsx:77`;
`internal/domain/domain.go:612`; `internal/localops/push.go:198`;
`cmd/aether/link.go:75,76,77,236`; `internal/localops/link.go:242,243`.

`docs/edge.md:448-450` says `core.sshCommand` is set to `cloudfield
edge-ssh`; the code writes the quoted path of the binary
(`internal/localops/link.go:227-256`). Fixed with the docs in remote PR 2.

### Not known

- Whether a power cut inside `git remote rename` can leave config and refs
  out of step: a test in remote PR 3 that kills git mid-rename.
- How VS Code and JetBrains keep a chosen remote and whether they follow a
  rename: a manual test.
- Whether GitHub's API can retitle an SSH signing key, and what GitHub shows
  for commits signed by a key deleted and re-added: GitHub's "SSH signing
  keys" API docs and a test account.
- Whether GitHub shows server-made commits as Verified, before and after the
  committer change: a signed session branch pushed to a test repository.
- Whether a session launched during an update trial survives the rollback's
  database restore (fallback author case): read
  `internal/serverupdate/trial.go` and the scheduler's recovery.
- How many clones already have a remote named `cloudfield` for another
  reason: no telemetry; the resolver handles it by URL.

## Source and contributors

Today a contributor meets `aether` in `cmd/aether*`, the test variables and
tags `docs/testing.md` has them type, and the e2e fixture; a session sees
`--- AETHER ATTACHMENTS ---`; `systemctl status` links `3xDevOps/Aether`.
After: all of it says `cloudfield`; no installed name changes here. Code read
at `204dfacdd`. 7 PRs: 5 in the table's rows, 2 class b renames.

### `cmd/aether`, `cmd/aether-server`, `cmd/aether-edge` -> `cmd/cloudfield`, `cmd/cloudfield-server`, `cmd/cloudfield-edge`

209 files (151, 34, 24), all `package main`, imported by nothing. Met in file
listings, `CLAUDE.md:245-246`, `AGENTS.md:245-246`, `go build` output names
and stack traces.

**Readers.** No released binary (`v0.8.7` to `v0.10.0`) reads a directory name: release assets are
named by explicit `-o` (`Makefile:536,544,553`), the Android library too
(`Makefile:478`, `libaether.so`). The only runtime trace is the package path
in a panic and in `go version -m` (release builds use `-trimpath`); nothing
calls `ReadBuildInfo`. The paths themselves are read by 79 lines in 42 files
outside `cmd/`, `docs/plans/` and `research/`, among them:

| Reader | What the move changes |
| --- | --- |
| `make build` (`Makefile:211`, `-o $(DIST)/ ./cmd/...`) | output is named after the directory: `dist/aether` would become `dist/cloudfield`, and the e2e harness looks for `dist/aether-server` and `dist/aether` (`web/e2e/harness/paths.ts:29-30`) |
| Windows resource (`Makefile:518-529,569`; `.github/workflows/windows-install.yml:143,267`) | the `.syso` path follows the package |
| CI (`.github/unit-test-packages.env:6`, `ci-suite.yml`, `kvm.yml:117`, `promote-edge.yml:180`) | one edit each |
| Edge image (`images/edge/Dockerfile:22,34`, `Dockerfile.dockerignore:7`) | paths change; the Dockerfile's SHA-256 in `packaging/edge/upgrade.json:9` must be recorded again, or `release-edge` refuses (`internal/edge/cmd/release-edge/main.go:139-151`) |
| Scripts (`scripts/ci-classify-areas.sh:36,91`, `scripts/deploy.sh:85`, `scripts/deploy-test.sh:118`, `vm.mk:84`, `Makefile:384`) | one edit each |
| Go tests that build a binary (`internal/server/restart_integration_test.go`, `internal/edge/edgetest/upgrade_test.go:499` ...) | string edits |
| `.gitignore:33-35` (`/aether`, `/aether-server`, `/aether-edge`) | become the `cloudfield*` root build outputs |

**Steps.** There is no "both": a Go package path has no alias.
1. R1 (main): one squash-merged pull request `git mv`s the three directories
   and changes nothing inside them, so every file is a 100% rename. It edits
   the 79 reference lines, `.gitignore`, the `upgrade.json` hash, and pins
   `make build` to today's output names (`-o $(DIST)/aether-server
   ./cmd/cloudfield-server` and so on) so `dist/` keeps matching the installed
   real files; the binary-rename pull requests of the laptop, server-host and
   edge rows change those `-o` names later. It adds the old paths to
   `legacy_path_pattern` (`scripts/public-audit.sh:56`, which already bans the
   earlier brand's `cmd/` paths), so a stale branch cannot bring a directory
   back.
2. Land it with the merge queue empty, as the module path move did (#1026),
   and before the binary-rename pull requests.

**On a live server.** Nothing: binary names, behaviour and installed files do
not change. **Downgrade and trial rollback.** Unaffected. A hotfix from a commit before the
move still builds: `release-build.yml` checks out `inputs.commit` and runs
that commit's `make` targets. `promote-edge.yml` always checks out `main`
(`:78-80`), so its edit ships in the move.

**Half-finished.** A squash merge is atomic. A contributor's rebase stops on a
file the branch added in an old directory (scratch run, git 2.43:
`CONFLICT (file location): cmd/aether/new.go added ...`); kept there, it fails
`make public-audit`. Undo: `git revert` of the one commit.

**By hand.** Each open branch touching the directories runs `git fetch origin`
then `git -c merge.directoryRenames=true rebase origin/main` (in the scratch
run this moved added files too). On 2026-12-03, 7 of 40 open pull requests
did (#1499, #1495, #1491, #1477, #1472, #1471, #1304); re-list with
`gh pr list --state open --limit 200 --json number,files -q '[.[] | select(any(.files[]; .path|test("^cmd/aether"))) | .number]'`
and post the rebase line on each, as was done after #1026.

**What breaks.** A contributor's script, IDE run configuration or shell history
naming `./cmd/aether` fails with Go's `directory not found`; no alias exists.
`go install github.com/3xDevOps/cloudfield/cmd/aether@latest` (documented
nowhere) stops resolving once `@latest` carries the move; older tags still
work.

**Tests.** The pull request's CI and the queue's full suite build every binary
from the new paths: `build-and-test`, `lint` (`make vet-client`),
`release-build (binaries, desktop, android)` (requires all 15 asset names,
`release-build.yml:1085-1099`), `windows-install` (`scripts/update-smoke.ps1`),
`kvm`, the integration shards and `make test-e2e`. Locally also
`make test-scripts` and `make test-edge-upgrade`. Unchanged, to show nothing
moved: `CLOUDFIELD_UPGRADE_FROM=<v0.10.0 aether-server-linux-amd64> make
test-integration` (today `AETHER_UPGRADE_FROM`;
`TestIntegrationUpgradeFromReleaseMidTurn`) and the restart acceptance suite
`CLOUDFIELD_RESTART_FULL=1 make test-integration` (today
`AETHER_RESTART_FULL`, `docs/testing.md:412`). Added: `go version -m` on a
release binary before and after shows only the `path` line changed.

**Cost and risk.** 1 PR: `refactor: move cmd/aether* to cmd/cloudfield*`.
**Medium**: no fallback is possible and open branches must rebase, though
nothing installed changes. **Moves with.** Nothing in the same pull request
(one commit, one type). If #1419 merges first, its exception path
`cmd/aether/gui_build\.go` moves too. **Release note.** Contributors: "The commands' source moved to `cmd/cloudfield`,
`cmd/cloudfield-server` and `cmd/cloudfield-edge`; `make build` output names
are unchanged." Owner decision 17: rename in one empty-queue window (pick) or
leave, keeping `aether` in every listing and stack trace.

### Test variables, test tags, label `aether.test`, scratch names, fixture `aether`, `AETHER_DASHBOARD` -> `CLOUDFIELD_*`, `cloudfield-*:ci`, `cloudfield.test`, fixture `cloudfield`

| Member | Where | New |
| --- | --- | --- |
| 82 test variables: the 28 `docs/testing.md` has a contributor type (`AETHER_UPGRADE_FROM`, `AETHER_RESTART_FULL`, `AETHER_ACP_IMAGE`, `AETHER_SMOKE_IMAGE_<NAME>[_NOLOGIN]`, `AETHER_TEST_*`, `AETHER_VM_TEST_*`, `AETHER_E2E_*`, `AETHER_ASSISTANT_EVAL_*` ...), the ones CI sets (`Makefile:289`, `vm.mk:86`, `kvm.yml:126`, `web/e2e/harness/server.ts:133-136`) and test-process markers | 55 lines of `docs/testing.md` | `CLOUDFIELD_*` |
| `aether-standard:ci`, `:local`, `aether-smoke:ci`, `:local`, `aether-edge:ci`; `aether/browser:test`, `aether/agents:test`, `aether/edge:test` (`Makefile:51,56`) | `ci-suite.yml:73,190,216,298`, `edge-image.yml:71,76`, `docs/testing.md:449-452,998` | `cloudfield-standard:ci` ..., `cloudfield/browser:test` ... |
| label `aether.test=<test name>` | integration tests (`internal/runtime/docker_integration_test.go:29,629`, `internal/harness/acp_integration_test.go:52` ...); `docs/testing.md:256-257` | `cloudfield.test` |
| scratch names `/tmp/aether-e2e-*` (`web/e2e/harness/paths.ts:48`), `aether-script:<turn>;`, `aether-e2e-ports`, `aether-kvm.XXXXXX` (`vm.mk:83`), `aether-storetest-`, `aether-defender-*` | two shown in `docs/testing.md:510,1221` | `cloudfield-...` |
| fixture `aether` (`web/e2e/fixtures.ts:203`), `{ aether }` in 100 files, `aether.server.restart()` (`docs/testing.md:1175`) | every spec author | `cloudfield` |
| `AETHER_DASHBOARD` fallback and its error (`web/dev-server.mjs:21,24`) | the error names `AETHER_DASHBOARD` even when `CLOUDFIELD_DASHBOARD` was set | `CLOUDFIELD_DASHBOARD` only |

`aether-new.exe` / `aether-old.exe` (`windows-install.yml:271,305`) stand for
the Windows CLI file, which stays `aether.exe` (decision 5); they stay with it.

**Readers.** Tests (by `os.Getenv`, e.g.
`internal/server/restart_integration_test.go:45`), workflows, `Makefile`,
`vm.mk`, the e2e harness, contributors' shells. No released binary: no
non-test Go file names these variables, and `internal/envname`'s check skips
test files (`internal/envname/readers_test.go:47-53`).

**Steps.**
1. R1 (main), PR 1: rename every variable reader, setter and doc line, the
   tags, the label and the scratch names together; a workflow always runs from
   the same commit as the tests it calls. The 28 typed variables are read
   through one helper (Go, plus one in `web/e2e/harness`) that reads
   `CLOUDFIELD_X` and **fails** the test when `AETHER_X` is set:
   `AETHER_UPGRADE_FROM is now CLOUDFIELD_UPGRADE_FROM`. The old name is never
   read as a value. The dev server reads only `CLOUDFIELD_DASHBOARD` and
   refuses `AETHER_DASHBOARD` the same way. `CLOUDFIELD_E2E_PORT_BASE` already
   works like this (`web/playwright.config.ts:18`).
2. R1 (main), PR 2: rename the fixture. No alias fixture.
3. The refusals go when the end-state audit lands (last row).

**On a live server.** Nothing. **Downgrade and trial rollback.** Nothing; a
hotfix branch cut before the change keeps its own names in its own workflows.
**Half-finished.** One squash commit each; none.

**By hand.** Contributors rename the variables in their shell profile, direnv
or scripts (the refusal names each), and drop old local images:
`docker image rm aether-standard:local aether-smoke:local`. Containers left
from before: `docker ps -aq --filter label=aether.test | xargs -r docker rm -f`,
shown once in `docs/testing.md`.

**What breaks.** At least 22 tests skip when their variable is unset
(`internal/harness/acp_integration_test.go:24-26`,
`internal/server/upgrade_release_integration_test.go:35-37` ...): without the
refusal, a shell or workflow still setting the old name stays green and tests
nothing; with it, it fails loudly. An old tag gives `No such image`; rebuild.
A rebased spec using `{ aether }` fails `bun run typecheck` (the tsconfig
includes `e2e`), run by the `dashboard` job on every pull request.

**Tests.** The pull request's CI and the queue's integration, `kvm` and e2e
jobs must run as many tests as before: compare skip counts in the job logs of
the last `main` run and the ready run. Added: a test of the helper (old set:
fails; new set: value). PR 2: `bun run typecheck` and the e2e shards.

**Cost and risk.** 2 PRs: `test: rename contributor test variables, tags and
labels`; `test(dashboard): rename the e2e fixture to cloudfield`. **Low**: no
installed reader. **Moves with.** Other groups' test plans name the new
variables, so PR 1 lands before them. **Release note.** Contributors: "Test variables are `CLOUDFIELD_*`; a test
refuses the old `AETHER_*` name." Owner decision 17: hard switch with a
refusal (pick), or read both through `internal/envname` forever, keeping the
literal `AETHER_` name in source for no installed reader.

### `--- AETHER ATTACHMENTS ---` -> `--- CLOUDFIELD ATTACHMENTS ---`

**Readers.** The agent: the server appends the delimiters and the attachment
paths to every prompt that carries an image
(`internal/domain/prompt.go:34-35`), so a person reading the session sees them.
Every released server writes them (same lines at `v0.8.7`, `v0.9.0`,
`v0.10.0`). Nothing parses them back: `git grep -i 'AETHER ATTACHMENTS'` finds
only that file and two tests.

**Steps.** R1: change both constants. Fix copy, no migration. **On a live
server.** A running session gets the new text on its next prompt with an
attachment; its stored history keeps the old text, which nothing reads.
**Downgrade and trial rollback.** The older binary writes the old text again.
**Half-finished.** None. **By hand.** Nothing. **What breaks.** A person's own
tool that greps transcripts for `AETHER ATTACHMENTS` (none in this repository,
others not known); no alias. **Tests.**
`TestApprovedDeliveryUsesRequestActorAndAttachments`
(`internal/collab/collab_test.go:1542`) and
`TestStandardDriverKeepsImageReferencesAndSubmitSequence`
(`internal/scheduler/acp_test.go:1541`) change their expected text. **Cost and
risk.** 0 PRs (copy sweep), **low**. **Moves with.** Nothing. **Release
note.** "Prompts with images mark them with `--- CLOUDFIELD ATTACHMENTS ---`."

### `Documentation=` naming `3xDevOps/Aether` -> `3xDevOps/cloudfield`

Members: `internal/serversetup/unit.go:45,105`,
`packaging/systemd/aether-server.service:3`, `aether.slice:3`, and line 3 of
`aether-edge.service`, `aether-edge-update.service`, `.timer` and
`aether-edge-update-recover.service`. GitHub redirects the old URL.

**Readers.** systemd, which prints it in `systemctl status`. `UnitOutdated` and
`SliceOutdated` (`internal/serversetup/unit.go:116-133`) in every server since
at least `v0.8.7` compare the installed file byte for byte with
`defaultUnit`/`defaultSlice` and, on a difference, log "the installed systemd
unit differs from this release's" with a restart command
(`cmd/aether-server/main.go:625-639`). The edge unit's hash is recorded in
`packaging/edge/upgrade.json:11` and checked by `release-edge`.

**Steps.** The old texts never change: the URL alone would make every
existing server warn and ask for a restart.
1. R1: the new URL exists only in the new `cloudfield-server.service` and
   `cloudfield.slice` texts that fresh installs write (server-host PR 2), and in
   the new edge unit texts (edge E5). The comparison uses the text of the
   layout the host has.
2. R2: an existing server gets the new text when `sudo cloudfield-server
   migrate-names` moves it (server-host PR 3); edge hosts by the documented
   move (edge E10).

**On a live server, downgrade and trial rollback, half-finished, by hand.** Those
of the unit rename in the server-host and edge rows; this line adds nothing.
**What breaks.** Nothing reads the URL. **Tests.** The server-host unit tests
of `UnitOutdated` against both layouts; the edge's `release-edge` hash check.
**Cost and risk.** 0 PRs here. **Low**. **Moves with.** The unit and slice
texts. **Release note.** Covered by the unit rename's note.

### `docs/plans/2026-11-27-retire-onaether-runbook.md` -> `...-retire-old-edge-addresses-runbook.md`

**Readers.** One link whose text is the path (`docs/edge-retire.md:1137`), and
owner decision 18. **Steps.** R1 (main): rename the file and fix the link in the
copy sweep. **On a live server, downgrade, half-finished.** Not applicable (docs).
**By hand.** Nothing. **What breaks.** A GitHub blob URL to the old path stops
working; GitHub does not redirect renamed files. **Tests.** `make public-audit`.
**Cost and risk.** 0 PRs, **low**. **Moves with.** Nothing. **Release note.** None.

### Website repository `3xDevOps/aether-web` -> `cloudfield-web`

**Readers.** Maintainers who clone it for the logo set:
`CONTRIBUTING.md:372,392,409`, `docs/dashboard-frontend.md:229`,
`scripts/android-icons.py:5`. The repository is private.

**Steps.** Outside: the owner renames it in GitHub settings; GitHub redirects
clones and URLs of a renamed repository. Then one pull request changes the
five lines. **On a live server, downgrade, half-finished.** Not applicable.
**By hand.** The
owner's rename; maintainers may run `git remote set-url origin
git@github.com:3xDevOps/cloudfield-web.git` (the redirect covers them until
someone creates a new `aether-web`).

**What breaks.** Not known: whether the website's deployment follows a
repository rename. **Tests.** None. **Cost and risk.** 1 PR
(`docs: name the renamed website repository`), **low**. **Moves with.** Nothing.
**Release note.** None. Owner decision 17 (pick: rename).

### `scripts/public-audit.sh`: the end-state check

Today the audit fails on the capitalised word `Aether` in docs, dashboard
source, edge templates, connector packages and listings
(`scripts/public-audit.sh:68-90`), with six exceptions (`:71-76`), and bans
some paths (`:56`). Lowercase `aether` is checked nowhere. Draft #1419 widens
the word check to `cmd`, `internal`, `desktop`, `scripts`, `images`,
`packaging/systemd` and more, with 16 exception families at head `d01e7f5d8`
(its head is now `79a14a1b6`).

**Readers.** Contributors reading its failures; the `audit` CI job. **Steps.** Each group's pull request deletes the exceptions its rename makes
untrue. Outside, after R3: one pull request adds a lowercase check over the
same trees with the explicit list of names this plan keeps (every class b and
c row, every *leave* and *alias and stop* row, every kept link and reader),
and drops the test-variable refusals.

**On a live server, downgrade, half-finished.** Not applicable. **By hand.**
Nothing. **What breaks.** A stale branch that adds an old name fails `audit`;
that is the point. **Tests.** `make public-audit` on `main` passes; a planted
`aether` outside the list fails. **Cost and risk.** 1 PR (`ci: check that only kept names still say aether`),
**low**. **Moves with.** Every rename. **Release note.** None. Owner decision 17
(pick: add it).

### Class b renamed anyway: 2 PRs, R1

Nothing outside one build reads these, so the rename costs only a diff.

| Name | Where | One thing a person would do to see it |
| --- | --- | --- |
| `AetherRemoteURL`, `AetherPushURLs` (`internal/localops/push.go:136,155`), `AetherOnly`, `AssistantAskWaitingInAether`, `aetherEdgeSSH`, `aetherBannerPrefix` (value stays), 11 test names; JS `locateAether` (`desktop/main.js`), `aetherTool`, type `AetherDesktop`; PowerShell `Open-AetherDesktop` | source | read the defining file |
| package `aether-dashboard` (`web/package.json:2`, `web/bun.lock:6`; edit both or `bun install --frozen-lockfile` fails) | private, never published | open `web/package.json` |
| fonts `Aether Symbols`, `Aether Nerd Symbols` (`web/src/index.css:71,78,85,383-385`, `docs/styles.md`) | the embedded dashboard | browser developer tools |
| `packaging/windows/aether.manifest`, assembly identity `io.aether.client` (asserted at `scripts/update-smoke.ps1:416`), `InternalName` `aether` (`packaging/windows/versioninfo.json:15`); `ic_stat_aether` | exe and APK resources; an installed copy keeps its own | a resource viewer, or the APK's resource list |
| `.gitignore:33-35` (with the `cmd/` move) and `:71-72` `/aether.db*`, `/aether-data/` (with server-host's database rename) | `.gitignore` | read it |
| header `X-Aether-Truncated-Before` (`internal/webgate/history.go:119`, no reader) and GitHub `User-Agent: Aether` (`internal/github/github.go:274`) | the history download; GitHub's servers | `curl -i` on the history download |

PRs: `refactor: drop the old name from identifiers and build-only names`
(R1, main); `fix(server): stop sending the old name to GitHub and in the
history header` (R1). Risk **none** and **low**.

### Stays: only programs read these

- `aether.guest.v1` proto package (`internal/guest/guestpb/*.proto`, 18 method
  names): the full method name is on the vsock wire; a rename bumps `Protocol`
  (`internal/guest/client.go:27`) and every saved VM with an older helper needs
  a cold start. See it: capture a VM's vsock gRPC traffic.
- Synthetic ACP option ids `_aether_model`, `_aether_mode`
  (`internal/acphost/options.go:156`): `:130` adopts an earlier rendering by
  the `_aether_` prefix, so a rename keeps both prefixes for good. See it: the
  session's option frames in browser developer tools.
- Android source tree `io/aether/android` (35 paths) and Gradle `namespace`
  (`android/app/build.gradle.kts:43`): component class names follow it
  (`AndroidManifest.xml` `.MainActivity` ..., `res/xml/shortcuts.xml:14`), and
  launchers and pinned shortcuts store them; a rename needs `activity-alias`
  entries with the old names for good. See it:
  `adb shell dumpsys package io.aether.android`.
- Test fixtures holding old names (683 files): several prove old names still
  work (`internal/coordhooks/testdata/old-name.golden`,
  `internal/selfupdate/repo_test.go:37-45`); the rest change in the pull
  request of the name they test. See it: read the tests.
- Go module path: already `github.com/3xDevOps/cloudfield` (`go.mod:1`, #1026).

### Stays: would become a different thing

None in this group.

### Text that still says aether

Fixed in the copy sweep, no migration:

| Where | Lines |
| --- | --- |
| CI step names `aether gui build` (`.github/workflows/ci-suite.yml:656,669`), `aether-server vm install` (`kvm.yml:115`) | 3 |
| comment naming `cmd/aether/agent.go` (`cmd/aether-server/config.go:135`), kept out of the pure-rename commit | 1 |
| `web/dev-server.mjs:24`, `internal/domain/prompt.go:34-35`, `docs/edge-retire.md:1137` (rows above) | 4 |

Left as written: 55 lines in `docs/plans/` and 60 in `research/` naming the
`cmd/` paths (dated records), and step names naming kept things (`aether.exe`).

### Not known

- GitHub's mergeability on the "file location" case: seen on the first open
  pull request after the move.
- Whether the website deploys after a repository rename: the owner reads its
  deployment's Git connection first.
- Whether GitHub shows the API `User-Agent` to organisation admins: an audit
  log entry of an API call.
- #1419's exceptions at its current head: `gh pr diff 1419`.
- Who runs `go install .../cmd/aether@latest`: no telemetry; no doc says to.
