# Round 3: review of the round-2 fixes (commit e4ba4550d)

Scope: `git diff c727bd0d4 e4ba4550d -- docs/plans/2026-12-03-names-under-the-hood.md research/2026-12-03-names-under-the-hood/merge.py`,
each changed subsection read whole, checked against the code at `HEAD`.
Plan line numbers are those of `e4ba4550d`.

## Findings

### 1. The restore steps start the server with a new host key for a backup made from the documented list

Severity: must fix before building.

Plan lines: 766-787 (restore steps, `.before-restore` paragraph), 680
(`migrate-names` ends by starting `cloudfield-server`), 779 ("starts the
server"), 831-834 (release note: "To restore any backup ... run `sudo
cloudfield-server migrate-names`, which starts the server"), 816 (test
expects "same host key").

Scenario: an operator backs up what `docs/install.md` says to back up
(`docs/install.md:1365-1366`: `aether.db`, `repos/`, `checkouts/*.diffsnap/`,
`transcripts/`, `homes/`, `logins/`, `signing-keys/`, `linear/`, `mirrors/`,
`workspace-secrets/`; no `ssh/`, `edge/` or `push/`). He follows the release
note: stop, `mv /var/lib/cloudfield /var/lib/cloudfield.before-restore`,
`tar x`, `migrate-names`. The restored directory has no `ssh/`, and
`migrate-names` starts the server as its last step (line 680). The server
calls `sshd.LoadOrCreateHostKey(HostKeyPath(cfg.DataDir))`
(`internal/server/server.go:747-752`), which makes a new host key: every
member's client sees a host key change, the edge enrollment (`edge/`) and
push key (`push/`) are gone. The plan's own text says `.before-restore`
keeps these "until the operator copies it back", but the command started the
server before he could. Today a restore with `tar x` over the live directory
leaves `ssh/`, `edge/` and `push/` in place, so this is a regression the new
procedure causes; preventing a new host key is the stated purpose of guards
(a)-(d).

Fix: in the restore steps, before `migrate-names`, copy back what the archive
lacks: `sudo cp -a /var/lib/cloudfield.before-restore/{ssh,edge,push}
<restored dir>/` when the archive has none (pre-move archive: into
`/var/lib/aether`; post-move: into `/var/lib/cloudfield`); or have
`migrate-names` refuse to start the server when the data directory has no
host key and `/var/lib/cloudfield.before-restore/ssh` has one, naming the
copy. Add that case to the PR 4 restore test.

### 2. VM sessions keep the old MCP names in R2 but get no leave-out, so a deny written only under the new name lets the tool run

Severity: must fix before building.

Plan lines: 364-367 and 3035-3049 (leave-out scoped to "a held session"),
3140 (Breaks row: "in a session held by another rule"), 544-549 and
3341-3343 (VM sessions keep the old MCP names in R2).

Scenario: a server with `session-runtime vm`. After R2, a member writes a
deny the way the R2 docs show it, `mcp__cloudfield__pr_merge`, with no old
twin (there is nothing old to twin; he never had a rule). The plan says VM
sessions keep `aether` and `aether_*` in R2 (line 547: "the marker is read
from a Docker container's environment, and carrying it in the VM record is
not in this plan's pull requests"; today `containerCLI` returns the old name
for every VM, `internal/scheduler/coordination.go:324-342`). So the agent
calls `mcp__aether__aether_pr_merge`, the rule matches nothing, and in
`bypassPermissions` (`internal/harness/harness.go:454`) the tool runs. The
round-2 fix sets `CLOUDFIELD_MCP_LEAVE_OUT` only for a session held by an
old-name rule; a VM session is on old names for another reason and is not
covered. Nothing else in the plan covers it (the VM case is absent from the
Breaks table).

Fix: compute the leave-out for every session that serves old names (held
containers and every VM session), not only held ones. `createContainer`
already goes through `s.cfg.Runtime.Create` for both runtimes
(`internal/scheduler/environment.go:459-472`) and the VM record carries
`Env` (`internal/runtime/vm/record.go:68`); add a VM case to the PR 5 test
and a Breaks row.

### 3. The mount-point undo leaves `/var/lib/cloudfield` behind, so guard (d) refuses the start the undo promises

Severity: must fix before building.

Plan lines: 631-643 (guard (d) and its three cases), 719-745 (reordered
steps and the failure text).

Scenario: a host with a data disk mounted by a bare `mount` and no fstab line
(the case the plan says "was already lost at every reboot"; a start on the
unmounted directory has left files in the underlying `/var/lib/aether`).
The printed steps run: stop, `umount /var/lib/aether`, `mkdir
/var/lib/cloudfield`, `mount <device> /var/lib/cloudfield`, then `rmdir
/var/lib/aether` fails with "Directory not empty". The printed undo is:
restore fstab, `mkdir -p /var/lib/aether`, `mount /var/lib/aether`, start.
That leaves the disk mounted at both paths and `/var/lib/cloudfield` a real
directory. Guard (d) ("where `/var/lib/aether` and `/var/lib/cloudfield` are
both real directories, it refuses") fires; both hold a database, so it
prints the "both" fix, `sudo mv /var/lib/cloudfield ...`, which fails on a
mount point (EBUSY). The same holds when `mount /var/lib/cloudfield` itself
fails: the undo leaves an empty real `/var/lib/cloudfield`, guard (d)
refuses, and its case list (both / only `/var/lib/cloudfield` / neither) has
no case for "only `/var/lib/aether`". Line 744 says guard (d) catches a start
"where `/var/lib/cloudfield` exists", which is exactly the state the undo
leaves before telling him to start.

Fix: the undo also runs `sudo rm /var/lib/aether` if the link was made,
`sudo umount /var/lib/cloudfield` if it is mounted, and `sudo rmdir
/var/lib/cloudfield`, before remounting `/var/lib/aether`; guard (d) gains
the "only `/var/lib/aether` holds a database" case with that fix.

### 4. A pre-move backup restored on a mount-point host lands on the root disk and cannot be moved

Severity: must fix before building.

Plan lines: 766-787 (restore steps; "On a mount point, `mv` refuses; the
operator moves the contents aside on the same disk instead").

Scenario: a moved host whose data disk is mounted at `/var/lib/cloudfield`,
with `/var/lib/aether` the link. Restoring a pre-move archive (`tar czf b.tgz
/var/lib/aether`, members `var/lib/aether/...`) with the plan's steps: the
operator moves the contents aside on the disk as told, then `tar xzf b.tgz
-C /` replaces the `/var/lib/aether` link with a real directory on the root
filesystem and writes the whole backup there, not on the data disk. Then
`migrate-names` must swap `/var/lib/aether` with `/var/lib/cloudfield`, a
mount point in its own namespace: `renameat2` returns EBUSY for a local
mount point. If it refuses first as guard (d) does, guard (d)'s "both" fix is
`mv /var/lib/cloudfield`, which also fails. The restore cannot finish, and a
large backup may fill the root disk.

Fix: for a mount-point data directory, the restore steps extract into the
mount: a pre-move archive with `sudo tar xzf b.tgz -C /var/lib/cloudfield
--strip-components=3`, a post-move one as written; then `migrate-names`,
which finds `aether.db` a regular file and makes the pair. Add the case to
the PR 4 mount-point tests.

### 5. "What this overturns" says every old in-container path is kept except `/run/aether`; the plan drops a dozen in new containers from R1

Severity: minor (first-page claim; the table row on the same page is right).

Plan lines: 15-18 (overturn paragraph, decision 3), against 85 and
1766-1775.

Scenario: the owner reads that, overturning decision 3 of
`docs/plans/2026-11-15-cloudfield-rename.md` ("The same holds for in-container
paths and `AETHER_*` variables"), the plan makes new in-container names real
"with the old ones kept as mounts or links, except `/run/aether`, which new
containers stop getting in R3". The plan's own section (line 1770, R1 step 1)
gives new containers `/run/cloudfield-*` and `/tmp/cloudfield-*` with a link
only at the dockerd log; "Old names stay in old containers". So
`/run/aether-signing`, `/run/aether-assistant`, `/run/aether-acp`,
`/run/aether-acp-command`, `/run/aether-omp`, `/tmp/aether-codex/`,
`/tmp/aether-supervisor` and the rest are absent in new containers from R1,
and line 1775 already names a break (`IdentityAgent
/run/aether-signing/agent.sock`). Decision 1's summary on the same lines is
accurate (release files, images, data paths and the Android id taken; wire
names and the desktop id not).

Fix: in line 16-17, "except `/run/aether`, which new containers stop getting
in R3, and the other `/run/aether-*` and `/tmp/aether-*` session paths,
which new containers do not get from R1".

## Checked and sound

- (1) VM files: every absolute data-directory path the VM runtime stores is
  in `vm.json` (`record.go:56-138`: `Base.Path`, disks with `Backing`,
  `Checkouts`, `Mounts`, program and checkout disks, browser disk) or
  `launch.json` (`monitor.go:15-25`); the image store's `image.json` and
  `tags.json` hold no paths (`vmimage/store.go:103-106`, `:540-560`). The
  three left alone (snapshot `config.json`, qcow2 backing names from
  `newOverlay`, `vsock.sock_<port>` targets from `linkSockets`, which only a
  boot reruns, `engine.go:488`) are correctly named. Leaving `resumed` alone
  is right: `diskTimes` stats the snapshot's own paths from the server, which
  is outside the unit, and the move does not touch disk mtimes
  (`save.go:320-326`, `:462-491`). `loadSaved` reuses `Reveal` and `Home` of
  the boot's `launch.json` (`save.go:432-438`), so rewriting it is
  necessary and sufficient for the binds. A VM running across the move: the
  exchange moves the dentry its tmpfs sits on, so `/var/lib/aether/...`
  (now the link) resolves into that tmpfs and its binds. The plan says
  "not run" in all three places, and the PR 4 cases (saved, running then
  saved, cold) with `systemctl show -p BindPaths` and a wake that keeps the
  guest's memory would catch each failure.
- (2) Schema step inside `migrate-names`: `store.Open` migrates exactly as a
  server start on the same binary would (`internal/store/sqlite.go:50-72`);
  the binary does not change, so it is not an update and the switch-gate
  rule (host names written after a trial commits) is not crossed. The
  `swap.json` check precedes it. Pre-move and post-move whole-directory
  archives otherwise reach a started server as described.
- (3) Twin texts: every bridge and connector tool is `aether_<x>` today
  (55 names from `internal/ops`, `internal/mcpbridge`), so every twin the R1
  docs give (`mcp__cloudfield__<x>`, `mcp__<name>__<x>`, `mcp__cloudfield`)
  matches nothing before R2 and nothing writes a `cloudfield` server name in
  R1. After R2 the forms are right for a session (`mcp__cloudfield__<x>`) and
  for a connector registered as `<name>` (`mcp__<name>__<x>`); `mcp__aether`
  covers a connector kept as `aether`. The per-grant hold rejection is
  supported: every token exchange creates a connector row
  (`internal/connector/token.go:98-103`) and refresh lapses after 30 days
  (`:130`).
- (4) The server reads the same three files for the hold and the leave-out,
  so it can compute it in `createContainer`; whole-server and `__*` rules map
  to every tool; leaving a tool out equals the deny asked for; the ask list
  is honestly marked not covered.
- (6) Decision 1 summary matches the "Everything" option's list.
- Totals: 83 rows, one `**c**` row (Android id); the PRs column sums to 96
  plus "6 + 1" = 103; core rows 40; `names.json` has 106 class a (79 rename,
  13 leave, 7 alias and stop, 7 fix copy: 27 not renamed), 70 b, 14
  leftover-text, 6 c, 1 mechanism (197); `prs_by_release` sums to 107 (R1 85,
  R2 15, R3 3, outside 4); non-core class a renames 52, with left and
  aliased 70. All agree with lines 151-163 and 283-297. The `merge.py`
  override texts match the regenerated `names.json` strings.

## Could not check

- Whether Cloud Hypervisor opens the snapshot's `/var/lib/aether/...` paths
  through the link inside the unit (needs KVM; the plan says not run).
- Whether Claude Code and its ACP adapter pass the container's environment
  to the stdio bridge (`acp_driver.go:634` sets only `AETHER_ROLE_CARD` in
  `Env`); if the adapter replaces the environment, `CLOUDFIELD_MCP_LEAVE_OUT`
  would not reach the bridge. Today's bridge reads no other container
  variable, so the code does not show it either way.
