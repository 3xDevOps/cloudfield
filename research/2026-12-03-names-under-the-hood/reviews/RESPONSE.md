# Response to the three reviews

Each finding was checked against the code on `main` at `204dfacdd` before
the plan changed. "Plan" means `docs/plans/2026-12-03-names-under-the-hood.md`;
sections are named by heading.

| Report | # | Title | Severity given | Verdict | Where in the plan |
| --- | --- | --- | --- | --- | --- |
| 01 | 1 | Saved VMs from before the move restore into a sandbox that hides their own files | must fix | fixed | Server host, `/var/lib/aether`: Readers, step 3 (prefix rewrite of `vm.json`), On a live server, Tests; first page Not known (systemd) |
| 01 | 2 | Mount-point data directory can start on an empty directory with a new host key | must fix | fixed | `/var/lib/aether`: step 1 guard (c), step 2, By hand (fstab, no fstab, `.mount` unit), Tests |
| 01 | 3 | Restoring an old backup replaces the link; stored paths point into the copy | must fix | fixed | `/var/lib/aether`: Readers, step 1 guard (d), step 3 rewrite, What breaks (restore rule), Release note; first page row; Stays table row for stored paths |
| 01 | 4 | `ps`, `top`, `pgrep` show `cloudfield-serv` | must fix | fixed | First page row for the binaries, decision 5; Real files: What breaks, Tests, Release note |
| 01 | 5 | Stale `.prev` files survive the move; the old manual rollback succeeds at the wrong thing | must fix | fixed | `/var/lib/aether` step 3; Real files: On a live server, By hand, Tests |
| 01 | 6 | `migrate-names` checks for an open update before it stops the server | must fix | fixed | `/var/lib/aether` step 3, Downgrade, Tests |
| 01 | 7 | The switch-gate test never runs an update trial | must fix | fixed | Sessions, Switch gate: Tests |
| 01 | 8 | Self-referencing link during a half-finished move | minor | fixed | `/var/lib/aether` step 1, step 3, Half-finished, Tests |
| 01 | 9 | Wrong lines for the server swap | minor | fixed differently | The order, "Decision 3 ... checked" |
| 02 | 1 | MCP rename drops members' deny rules; page one mentions only allow rules | blocks approval | fixed differently | Decision 8; first page MCP row (risk high, 5 PRs); R2 release note; Connectors: step 5 (PR 5), By hand, What breaks, Tests, Cost, Release note, Not known |
| 02 | 2 | Docs naming `.cloudfield-profile-ignore` reach CLIs that ignore it | must fix | fixed differently | First page row (alias and stop, 1 PR, R1); R3 list; Laptop, `.aether-profile-ignore` |
| 02 | 3 | Renaming omp's `aether.ts` re-enables it for members who disabled it | must fix | fixed | First page row for hooks; What stays; Sessions, Hooks and plugins; sessions Not known; first page Not known |
| 02 | 4 | Releases section has the old Android app fetch the new-id APK | must fix | fixed | Releases, release files step 1 and PR 2; Android section step 3; decision 9 |
| 03 | 1 | Kernel and omp move with no fallback; update checks off lose VMs and omp | must fix | fixed | First page row; Sessions, `/usr/local/lib/aether`: Steps, Half-finished, What breaks, Tests, Cost |
| 03 | 2 | `<id>.cloudfield` fails on laptops whose ssh block was never rewritten | must fix | fixed | First page row, R3 list, decision 12; Laptop: client upgrade test, ssh files Steps and Tests, Session host Steps |
| 03 | 3 | Decision 6 and Not known carry the uncorrected cost | must fix | fixed | Decision 6; first page Not known (GitHub) |
| 03 | 4 | R3 host-file removal counted inside a container PR | minor | fixed | First page row (2 PRs), R3 list, totals; Sessions, `/run/aether` Cost; `/usr/local/lib/aether` Cost |
| 03 | 5 | Join-button timing contradicts itself | minor | fixed | The order, Outside |
| 03 | 6 | `names.json` and the first page disagree on two rows | minor | fixed | `merge.py` overrides; also two more rows found by the same check (edge settings variables, channel pointer files) |
| 03 | 7 | The plan does not say which 2026-11-15 decisions it overturns | minor | fixed | Status, "What this overturns" |
| 03 | 8 | The documented uninstall leaves a moved server's data in place | minor | fixed | Server host PR table (PR 5); `/var/lib/aether` What breaks |
| 03 | 9 | Class b names our docs tell a person to type or look at | minor | fixed | Two new first page rows (git refs and temp names; dashboard storage keys), What stays; `merge.py` reclassifies three records to class a, leave; Android docs PR names `docs/privacy.md:7`, `docs/notices.md:3` |
| 03 | 10 | Wrong references and one wrong release | minor | fixed differently | Every row of the report's table applied except "8 of them `main` only", which was right; the totals line now says what the eighth is |

Verdicts: 19 fixed, 4 fixed differently, 0 rejected.

## Fixed differently

**01-9.** `apply.go:267,287` is right for the three tags the sentence names
(review 03 confirmed it). The sentence now gives the tags' lines and `main`'s
(`:364,384`), and says the `links.go` and `update.go` lines hold on both.

**02-1.** The reviewer's optional fix wrote `mcp__cloudfield__<x>` deny
entries into the member's home settings. Cloudfield then edits a person's
agent settings, which the plan avoids elsewhere (hook copies in homes are not
rewritten for the same reason). Connectors PR 5 instead reads the deny and
ask lists in the files Cloudfield can read (member home
`~/.claude/settings.json`, the checkout's `.claude/settings*.json`) and keeps
the old MCP names for that session until the rule has its twin, with a
timeline line naming the rule. Rules it cannot read (managed settings in an
image, Codex, opencode) get a manual step before R2 in the release note.
Risk raised to high; +1 R2 pull request.

**02-2.** The row becomes alias and stop as proposed, and the R3 text PR is
dropped. The docs name the new file first with the version rule and point
at `cloudfield config ls`, which names the files that CLI reads, rather
than keeping the old name as the documented one; the old name stays named
beside it for good.

**03-10.** "8 of them `main` only" was right: the eighth is the class b
identifiers PR (`source/Identifiers inside one program`), marked
`vehicle: main` in `names.json`. The totals line now says so. Every other row
of the report's wrong-reference table was confirmed and applied: the
`RetireLegacyDesktop` release (`v0.8.7`, also in `v0.8.7-beta.15`),
`preflight.go:117-119`, `migrate.go:2959` (five places), the
`android/listing/README.md` paths, the `config set` header claim, the
join-button timing, decision 6's numbers, the R3 removal count and the
`names.json` advice.

## Also changed, from the coordinator's list

- Settled unknowns moved out of "What we do not know": SQLite's `-wal` and
  `-shm` beside the real file through a link (review 03 ran it), and how a VM
  gets its bridge binary (read in `share.go:76-78`). The Docker Hub
  `cloudfield` namespace is stated as registered, owner not known.
- `merge.py` also aligns two rows the reviewers did not name, found by the
  row-by-row check: edge settings variables (alias and stop) and channel
  pointer files (risk none, nothing ships).
- Totals after the fixes, checked by summing the table: the table 103, plus
  2 copy-sweep and 2 class b PRs, is 107 (R1 85, R2 15, R3 3, outside 4);
  B-core 42 (R1 32, R2 8, R3 2).

## Round 2

Review 04 checked the fixes above. Each finding was checked against `main`
at `204dfacdd`.

| Report | # | Title | Severity given | Verdict | Where in the plan |
| --- | --- | --- | --- | --- | --- |
| 04 | 1 | A VM saved or running at the move restores from the old `launch.json` | must fix | fixed | `/var/lib/aether`: Readers (every stored VM path), step 3 (`launch.json` rewritten, `resumed` keys not), On a live server, Tests (snapshot wake); first page row and Not known; server-host Not known; Stays row |
| 04 | 2 | The documented restore rule ends in a server that refuses to start | must fix | fixed | `/var/lib/aether`: step 1 guards (b) and (d) messages, step 3 (`store.Open` first), What breaks (restore steps), Tests, Release note; first page row |
| 04 | 3 | Remote connector rules in a person's own Claude Code get the wrong twin | must fix | fixed | Connectors: step 2 (R1 docs), step 5 Not covered, By hand, What breaks, Cost, PR list, Release note, Not known; first page row, R1 and R2 notes, decision 8, Not known |
| 04 | 4 | A held session ignores a deny written under the new name | must fix | fixed differently | Connectors: step 5, What breaks, Tests, PR 5 title; decision 8; first page row |
| 04 | 5 | A failed `umount` leaves a server that refuses to start | minor | fixed | `/var/lib/aether`: By hand (order, failure lines), guard (d) message |
| 04 | 6 | "What this overturns" leaves out decision 1 and half of decision 3 | minor | fixed | Status, What this overturns |

Verdicts: 5 fixed, 1 fixed differently, 0 rejected. No pull-request count,
risk or release changed: the totals stay 107 (R1 85, R2 15, R3 3, outside
4) and B-core 42; `merge.py` changed only two rulings, and a sum of the
table (83 rows, 103 PRs, core 40) and of `names.json` agree.

### Reasons

**04-1.** Every stored VM path was listed from the code, not only the two
named: `vm.json`, `launch.json`, the `vsock.sock_<port>` link targets
(`share.go:145-160`), qcow2 backing-file names (absolute,
`vmimage/store.go:205-245`) and Cloud Hypervisor's `snapshot/config.json`.
The move rewrites the first two, so no unit binds a path named through the
link and systemd's ordering is no longer relied on. `resumed` in `vm.json`
is left alone, because `restore` compares it with the paths in
`snapshot/config.json` (`save.go:320-326`) and a mismatch drops the saved
state. The other three keep `/var/lib/aether/...` and resolve through the
link, which lies outside the unit's tmpfs; that is not run, so it went back
under What we do not know, with the PR 4 case that saves, moves and wakes a
VM, and a fallback (rewrite those three in PR 3). Rebuilding `Reveal` in
`loadSaved` was not chosen: it changes how every saved VM restores to fix a
one-time move.

**04-2.** The steps were run with GNU tar 1.35 on a scratch tree
(`/tmp/nuh/fix2/tartest.sh`, `tartest2.sh`, not kept): with
`/var/lib/cloudfield` moved aside, a pre-move archive's plain `tar x` replaces the dangling link with a
real directory, and a post-move archive restores `/var/lib/cloudfield` with
its `aether.db` link while `/var/lib/aether` still points at it. One step
was added the review did not name: `migrate-names` opens the database with
`store.Open` first (`store/sqlite.go:50-72`), so a backup from an older
release reaches PR 1's schema; the old "refuses unless the schema is at
least PR 1's" would have refused it.

**04-3.** The connector cannot hold old names for these clients. Claude Code
names a tool by the server name the person registered, which MCP never
sends. A hold per connector grant was considered and rejected: every connect
creates a new connector row (`connector/token.go:98-103`), so the hold
would end silently at the next Reconnect or after 30 days unused
(`token.go:130`), long after anyone read a release note. The sequence is
instead: R1's docs (MCP PR 2) and R1's release note give the twin forms
while they are harmless; R2's release note and By hand repeat them per case.
This stays a manual step for each person.

**04-4.** Cloudfield does not evaluate Claude's rules, so it cannot make a
new-name rule match an old name. It can control its own bridge: in a held
session, a `mcp__cloudfield…` deny with no old twin puts the tool in
`CLOUDFIELD_MCP_LEAVE_OUT`, set after workspace variables like the marker;
the bridge leaves it out and refuses calls to it by either name, and the
timeline line names it. A new-name ask rule cannot be reproduced by leaving
a tool out, so the line only names it with the old rule to add. "Hold only
when no new-name rule exists" was not chosen: with both kinds of rule it
would switch names and drop the old rules.

**04-5.** Applied as proposed, plus `sed -i.before-cloudfield` so a failure
after `umount` has an exact undo, and guard (d) now says which directory
holds a database and gives the fix for each case.

**04-6.** Decision 1 is stated as partly overturned (release files, images,
data paths, Android id; not wire names or the desktop id). For decision 3,
the in-container paths are overturned, but `AETHER_*` stays set and read
for good; what changes is that sessions also set `CLOUDFIELD_*`, which the
2026-11-15 plan ruled out ("under the old name only", its line 194).

## Round 3

Review 05 checked the round-2 fixes. Each finding was checked against the
code at `HEAD` (main `204dfacdd` plus the plan commits).

| Report | # | Title | Severity given | Verdict | Where in the plan |
| --- | --- | --- | --- | --- | --- |
| 05 | 1 | The restore steps start the server with a new host key for a backup made from the documented list | must fix | fixed (both ways) | `/var/lib/aether`: step 1 guard (e), step 3 refusal, What breaks (copy-back line, both restore blocks), Tests, Cost (found on the way), Release note; first page row |
| 05 | 2 | VM sessions keep the old MCP names in R2 but get no leave-out | must fix | fixed, mechanism changed | Connectors: steps 2 and 5, What breaks (two rows), Tests, PR 2 and PR 5 titles, Release note, Not known; first page row, decision 8, settled list |
| 05 | 3 | The mount-point undo leaves `/var/lib/cloudfield` behind, so guard (d) refuses | must fix | fixed | `/var/lib/aether`: step 1 guard (d) cases, By hand (precondition, undo block), Tests |
| 05 | 4 | A pre-move backup restored on a mount-point host lands on the root disk | must fix | fixed | `/var/lib/aether`: What breaks (mount-point restore block), guard (d) root-disk case, Tests |
| 05 | 5 | "What this overturns" misstates decision 3's in-container paths | minor | fixed | Status, What this overturns |

Verdicts: 5 fixed, 0 rejected. No pull-request count, risk or release
changed: the table sums to 103 in 83 rows (one `**c**` row), core 40;
totals 107 (R1 85, R2 15, R3 3, outside 4), B-core 42; `python3 -I merge.py`
gives the same, and `names.json` changed only in the MCP ruling text.

### Reasons

**05-1.** Both of the review's fixes were taken. The restore steps gain a
copy-back line for `ssh/`, `edge/`, `push/` and `slack/` (the last one is in
neither the documented list nor the data-directory table, and holds the
Slack bot's tokens, `internal/slack/tokens.go:22`), run only where the
archive lacks the directory. `/var/lib/aether/` is the restored tree after
either archive, so one line serves both. `migrate-names` refuses when the
data directory lacks one of them and a set-aside directory holds it, and a
new start guard (e) refuses to create a host key while a set-aside one
exists, which also covers `systemctl start` without `migrate-names`. Other
directories the list leaves out (`invites/`, `assistant/`, `evidence/`,
`connector/` and more) are not copied back: whether they must match the
live state is not known, and PR 4 compares the result with today's restore
over the live directory. The documented list is the same on `main`
(`docs/install.md:1365-1372`) and is recorded under found on the way.

**05-2.** VM sessions get the leave-out. The variable is not relied on to
reach the bridge: the bridge is registered only as an ACP stdio server with
a command, arguments and an explicit `Env` (`acp_driver.go:634-636`,
`assistant.go:563-564`), and whether the adapters add the container's
environment is in their source, not here. The list is recorded in the
container's or VM record's environment (both returned by `Inspect`,
`vm/lifecycle.go:585-586`) and passed as `mcp --leave-out <tools>`. An
older bridge exits on an unknown flag (`cmd/aether-server/mcp.go:18`), so
only a non-empty recorded value, which only PR 5 writes, adds the flag, and
R1's PR 2 empties the variable in every container. Found while fixing it:
sessions created before PR 5's server run a bridge that cannot leave a tool
out either; the plan now says so in What breaks and in the R2 release note
(keep old rules until those sessions end).

**05-3.** One undo block whose lines each test what is there, so it undoes
a failure at any line after `umount`, ending in a state every guard accepts.
The command prints the steps only while `/var/lib/cloudfield` is absent.
Guard (d) gains the "only `/var/lib/aether`" cases and a mount-point split
of the "both" case.

**05-4.** Applied as proposed (extract into the mount with
`--strip-components=3`, which serves both archive kinds), with the contents
set aside inside the mount; the lines up to the copy-back were run on a
scratch tree with a plain directory in place of the mount
(`/tmp/nuh/fix3/restoretest.sh`, not kept).

**05-5.** Applied, naming which old paths stay as mounts or links, which
stays until R3, and which new containers do not get from R1.

Also changed, as asked by the coordinator: a first-page section, "Two
migrations that need a trial before their steps are approved", which says
that the server-host move and the MCP deny-rule handling drew new findings
in every round, what the owner can approve now and what he should not take
as settled, and makes the first pull request of each a trial (server-host
PR 4, extended with the cases the reviews found; a script shipped in MCP
PR 2 and run on a test server before MCP PRs 3 to 5). Decisions 2 and 8 say
the same; decision 8 gains option (e), keeping the names.

No round 4 was run. Everything changed after round 3, listed above, is
unreviewed.
