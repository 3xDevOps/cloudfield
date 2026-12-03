# Review 04: round 2, the fixes in c727bd0d4

Scope: `git diff 5d2a27cdb c727bd0d4` of
`docs/plans/2026-12-03-names-under-the-hood.md` and `merge.py`, the three
round-1 reports and `RESPONSE.md`. Plan line numbers are at `c727bd0d4`;
code references are to `main` at `204dfacdd`.

## Findings

### 1. A VM that was saved, or running, at the move still restores with binds named `/var/lib/aether/...`; rewriting `vm.json` does not reach them

- **Severity:** must fix before building.
- **Plan lines:** 572-576 (Readers), 609-613 (step 3 rewrites only
  `vm/<key>/vm.json`), 629-631 ("a VM saved before the move is restored from
  its rewritten record, so its unit names only `/var/lib/cloudfield`"),
  445-449 and 1075-1078 (the systemd ordering question dropped as "no longer
  relied on").
- **Scenario:** A VM session goes idle and is saved before the operator runs
  `migrate-names`, or is running at the move and is saved by the new server
  later. `migrate-names` rewrites `vm.json`. The member wakes the session.
  `restore` calls `loadSaved`, which does not rebuild the launch from the
  record: it reads the `launch.json` written when the VM booted and reuses
  its `Reveal` and `Home` as they are. The unit therefore gets
  `TemporaryFileSystem=/var/lib/cloudfield:ro` and
  `BindPaths="-/var/lib/aether/vm/<key>"` and the other old paths, while the
  monitor is started on the new path `/var/lib/cloudfield/vm/<key>`, which
  no bind reveals under that name. This is the case review 01 #1 traced.
  Whether the VM can see its own directory, disks and home again depends on
  the systemd ordering that the plan now says it no longer relies on. A
  cold start is fine, because `engine.go:576` rebuilds `Reveal` from the
  record. Restoring a saved VM is not. Idle VMs are saved routinely, so every
  VM host with sessions meets this.
- **Evidence:** `internal/runtime/vm/save.go:432-438`
  (`booted, err := readLaunch(e.dir(key))`;
  `l := launch{Home: booted.Home, Reveal: booted.Reveal, ...}`), `:446`
  (`e.launch(ctx, rec, l)`); `internal/runtime/vm/engine.go:576` (only the
  cold boot computes `revealPaths`), `:667` (`sandbox(...)` uses `l`);
  `internal/runtime/vm/sandbox.go:127-134` (the binds come from `l.Reveal`),
  `:116` (`TemporaryFileSystem` comes from the current data directory);
  `internal/runtime/vm/monitor.go:15-21` (`launch.json` holds `Shares`,
  `Home` and `Reveal`, all host paths).
- **Smallest fix:** In step 3, rewrite the prefix in every
  `vm/<key>/launch.json` as well (the `Reveal` keys and the `Home` and
  `Shares` sources). Alternatively, have PR 1 rebuild `Reveal` from the
  record in `loadSaved`, which changes how saved VMs restore. Change line
  629-631 to match. Put the systemd ordering question back in Not known
  until the PR 4 case passes, and make that case restore a **snapshot**
  saved before the move, not only cold-start one.

### 2. The documented restore rule ends in a server that refuses to start

- **Severity:** must fix before building.
- **Plan lines:** 677-680 (What breaks: "restore into `/var/lib/cloudfield`,
  or keep the link with `tar --keep-directory-symlink`"), 714-717 (release
  note), 587-588 (guard (b)).
- **Scenario:** On a moved host, an operator stops the server and restores a
  backup taken before the move, following the release note:
  `tar xzf b.tgz -C / --keep-directory-symlink`, or the same into
  `/var/lib/cloudfield`. The archive's `aether.db` is a regular file. tar
  replaces the `aether.db -> cloudfield.db` link with it. The data directory
  now holds two regular files: the backup in `aether.db` and the current
  database in `cloudfield.db`. Guard (b) refuses to start. The plan does not
  say what that refusal tells the operator or how to finish the restore. An
  operator who deletes `aether.db` to get the server running loses the
  backup they meant to restore. `aether.db.pre-update` behaves the same way.
- **Evidence:** A scratch run with GNU tar 1.35
  (`/tmp/nuh/review-r2/tartest.sh`) built a moved layout: `/var/lib/aether ->
  cloudfield`, `cloudfield/cloudfield.db` ("current"), and
  `cloudfield/aether.db -> cloudfield.db`. It then extracted an archive of
  `var/lib/aether/aether.db` ("backup") with `--keep-directory-symlink`.
  Result: the directory link was kept, but `aether.db` became a regular
  7-byte file next to `cloudfield.db` ("current").
- **Smallest fix:** Change the restore rule to: stop the server, move
  `/var/lib/cloudfield` aside, restore into an empty `/var/lib/cloudfield`,
  then run `sudo cloudfield-server migrate-names`. Its rerun already turns a
  regular `aether.db` into `cloudfield.db` and rewrites the stored old
  prefix that a pre-move backup brings back (`vm.json`, rows, alternates).
  Also make guard (b)'s message name the newer file and that command.

### 3. Claude Code users of the remote connector: the deny-rule twin the release note gives does not match, and PR 5 cannot hold their names

- **Severity:** must fix before building.
- **Plan lines:** 240-243 (R2 release note), 2954-2968 (By hand),
  3053-3062 (connectors release note), 2877-2883 (PR 3 renames connector
  tools for every client at once), 2982 (the person's key stays and the
  tools under it are new).
- **Scenario:** A person added the connector as `docs/connectors.md:328`
  says, `claude mcp add --transport http aether https://edge.cloudfield.ai/mcp`.
  Their laptop `~/.claude/settings.json` allows `mcp__aether` (the whole
  server) and denies `mcp__aether__aether_pr_merge`. Following the R2 note,
  they add the twin `mcp__cloudfield__pr_merge`. The server updates to R2.
  The connector now lists `pr_merge`, and because the person's registration
  is still named `aether` (renaming it is "optional", line 2954), Claude
  Code calls it `mcp__aether__pr_merge`. The old deny does not match it, the
  twin does not match it, and the server-wide allow does. The merge runs
  without a prompt. PR 5 only chooses names per session container. The
  connector has one tool list for every client, so nothing holds the old
  names here. The connector serves `aether_pr_merge`,
  `aether_decide_approval` and `aether_stop_session` (`internal/ops`).
- **Evidence:** Plan line 2982 says a person's own MCP key stays and the
  tools under it change. `docs/connectors.md:328-329` registers the key
  `aether`. Tool names come from `grep '"aether_[a-z_]*"' internal/ops/*.go`.
- **Smallest fix:** In both release notes and By hand, add: "If you added
  the connector to Claude Code under the name `aether`, the new name of a
  tool is `mcp__aether__<tool>` until you re-add the connector as
  `cloudfield`; add that twin (or re-add the connector first and use
  `mcp__cloudfield__<tool>`)." Add a row to the What breaks table for it,
  and add one sentence under decision 8 saying PR 5 does not cover the
  connector.

### 4. A held session ignores a deny the person wrote under the new name

- **Severity:** must fix before building.
- **Plan lines:** 2898-2908 (PR 5's hold rule), 348-353 (decision 8),
  2991-2995 (PR 5 tests).
- **Scenario:** A member's `~/.claude/settings.json` holds
  `mcp__aether__aether_send` in `permissions.deny` with no twin, so after R2
  PR 5 keeps every one of their new sessions on the old names. Later, they
  follow the R2 docs, which name only new tools, and add
  `mcp__cloudfield__pr_merge` to `permissions.deny`. Their sessions still
  list `mcp__aether__aether_pr_merge`, which the new rule does not match. In
  `bypassPermissions`, or with Always allow, the merge runs. PR 5 checks only
  old-name rules without a new twin. It never checks new-name rules without
  an old twin, so the rule this person just wrote is the one that silently
  does nothing.
- **Evidence:** Plan lines 2903-2908 (the hold is decided only by
  "an entry that starts `mcp__aether` ... and has no twin");
  `internal/harness/harness.go:454` (`ACPMode: "bypassPermissions"`);
  `internal/scheduler/auto_allow.go:25-73`.
- **Smallest fix:** Make PR 5's twin check run both ways. A held session
  with a `mcp__cloudfield…` deny or ask rule that has no `mcp__aether…` twin
  names that rule in the same timeline line, and the bridge, which already
  chooses its list per container, leaves out every tool a read deny names
  under either name. Add that case to PR 5's tests.

### 5. A failed `umount` in the mount-point steps leaves a server that refuses to start, now and after a reboot

- **Severity:** minor.
- **Plan lines:** 650-673 (By hand for a mount-point data directory),
  590-592 (guard (d)).
- **Scenario:** The operator runs the printed lines one at a time. The plan
  expects `umount` to fail while a session holds a file there, and session
  containers and VMs keep running through a server stop (line 625), so it
  often does. By then the `sed` has rewritten fstab to `/var/lib/cloudfield`
  and `mkdir /var/lib/cloudfield` has run. The operator stops and starts
  `aether-server` to restore service. Guard (d) sees two real directories
  and refuses, and its message gives the backup restore rule, which does not
  apply. After a reboot, fstab mounts the device at `/var/lib/cloudfield`
  while `data-dir` is still `/var/lib/aether`, so guard (a) refuses. Line
  672 says "If any step fails, guard (c) keeps the server from starting on
  an empty directory". That holds for a failed `mount`, but nothing tells
  the operator how to undo a failed `umount`.
- **Evidence:** Plan lines 654-662 (order: stop, `grep`, `sed`, `mkdir`,
  `umount`); line 650 (umount fails while a session holds a file); guards
  (a) and (d) at lines 586-592.
- **Smallest fix:** Print `sudo umount /var/lib/aether` right after the
  stop, before the fstab edit and the `mkdir`, so a busy mount fails before
  anything has changed. Add one printed line: "if `umount` fails, start the
  server again; nothing has changed".

### 6. "What this overturns" leaves out decision 1 and half of decision 3

- **Severity:** minor.
- **Plan lines:** 11-16.
- **Scenario:** The owner checks which earlier decisions he is reversing.
  The paragraph lists 2, 3 "(real files)", 5, 6, 8 and 9. Decision 1 of
  `docs/plans/2026-11-15-cloudfield-rename.md` chose not to go "Everything:
  also release files, images, data paths, app ids", saying "None of it is
  visible to a person". This plan does exactly that, so it overturns
  decision 1, which the paragraph does not name. Decision 3 also kept
  in-container paths and `AETHER_*` variables. This plan renames
  `/run/aether`, `/opt/aether` and `/aether-cache`, and drops `/run/aether`
  from new containers in R3, but "(real files)" reads as if the rest of
  decision 3 still holds. The catch-all "Where the two plans disagree, this
  one holds" limits the damage. Decisions 2, 5, 6, 8 and 9 are stated
  correctly.
- **Evidence:** `docs/plans/2026-11-15-cloudfield-rename.md:550-559`
  (decision 1 and its "Not taken" table), `:568-577` (decision 3: "The same
  holds for in-container paths and `AETHER_*` variables").
- **Smallest fix:** Change the list to "decisions 1 (depth), 2 (edge
  command), 3 (real files and in-container paths), 5 ...".

## Checked and sound

- **Arithmetic.** `/tmp/nuh/review-r2/sum.py` summed the plan's table: 83
  rows, 103 PRs, core rows 40. Splitting the mixed-release rows as
  `names.json` does gives R1 81, R2 15, R3 3 and outside 4 in the table.
  Adding 2 copy-sweep and 2 class b PRs makes 107 (R1 85, R2 15, R3 3,
  outside 4) and core 42 (R1 32, R2 8, R3 2). "8 `main` only" is 7 in the
  `(main)` rows plus the identifiers PR. These match the totals line, Size,
  decision 1 (107 / 42 / 52), and 27 leave/alias/fix-copy, 70 non-core class
  a and 197 rows. Rerunning `merge.py` in a copy reproduces `names.json` and
  `names.md` byte for byte.
- **Table against `names.json`.** Every row's advice, risk, PRs and release
  matches its records, including the changed rows: MCP (high, 5, R1 2 +
  R2 3), profile-ignore (alias and stop, 1, R1), host install paths (2,
  R1->R3), dashboard storage keys and `refs/aether` / temp names (leave, 0)
  and channel pointers (leave, none).
- **The fixes that hold.** `migrate-names` taking `update.lock` after the
  stop matches `Lock` and `ensureSettled` (`apply.go:145-157`). The `.prev`
  rename matches `keepPrevious` hard links (`trial.go:102-116`); the old
  manual rollback after the move fails at its `mv` lines and its `rm -f`
  touches only absent files. The kernel and omp fallback matches
  `ensureVMFiles`' early return. The ssh block header has been the same
  since `v0.8.7` (`internal/cli/runssh.go:180`), so the start-time rewrite
  finds files written by every stable. omp's `aether.ts` "leave" matches the
  comment at `internal/harness/native.go:77-81`; pi gets the file by
  explicit path. The profile-ignore version rule matches
  `cmd/aether/update.go:86-91` and `clientgate.go`. Guard (c) and the tar
  guard (d) fire as described for a failed mount and a plain `tar x`. The
  Android per-flavor update, the `RetireLegacyDesktop` release (in `v0.8.7`
  and `-beta.15`), `preflight.go:117-119`, the switch-gate test facts and
  `Stage`, and the decision 6 sizes all check out. On sizes: the v0.10.0
  CLI x6, server x2 and APK total 369 MB, and the edge pair 30.6 MB; 18
  assets + 11 = 29 files.
- **PR 5 reads.** The member home is a host directory that `memberhome`
  reads safely (`owner_login.go:84-142`), and sessions mount it as `$HOME`
  (`scheduler/environment.go:189-200`). `CLAUDE_CONFIG_DIR` still names
  `~/.claude`. The assistant mounts nothing from the member home and has
  empty managed-settings directories (`assistant_container.go:126-164`), so
  member rules never applied to it and it needs no hold. VM sessions keep
  old names, as stated.

## Could not check

- Whether Claude Code applies `permissions.deny` in `bypassPermissions` and
  how it treats `permissions.ask` there. The plan lists this as not known.
- Whether Claude.ai or ChatGPT keep a per-tool disable or "never allow"
  across a tool rename. If they do not, a tool someone switched off comes
  back after R2; that is the same class of problem as finding 3, for those
  clients.
- Whether Cloud Hypervisor reopens the kernel path stored in a snapshot's
  `config.json` on restore. That matters once R3 removes old files under
  `/usr/local/lib/aether`.
