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
