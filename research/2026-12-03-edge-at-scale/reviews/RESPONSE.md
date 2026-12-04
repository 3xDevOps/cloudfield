# What was done with the reviews

Three readers who did not write the plan attacked the first draft:
`distributed-systems.md`, `security.md`, `cost-and-operations.md`. None
overturned "keep the design". Together they changed the verdict's
wording, added two steps, reordered the rest and corrected numbers. A
fourth reader then checked the revised plan (`recheck.md`).

The lead checked these claims in the code before acting on them: the
updater's settings (`scripts/edge-update.sh:89-90`); that `EnrollServer`
runs its update at every enrollment (`internal/edge/store/servers.go:68-81`);
that install refuses an edge address without an access policy
(`cmd/aether-server/install.go:218`); that a failed certificate renewal is
"reported nowhere" (`docs/edge.md:1010`); that #1418 merged on 2026-12-03
(`gh pr view 1418`).

## Fixed

| Finding | Reviewer | Change to the plan |
| --- | --- | --- |
| The cause of the restart storm was half stated: handshakes queue in the enrollment update and an unbounded pool, also with no committed write | distributed systems 1, 2 | Verdict item 1 and step 3 rewritten: one writer connection first, no write when nothing changed, early refusal, a late directory no longer closes the control connection |
| "Before 1,000 servers" had no margin: the run that recovered was refusing connections, with one-entry member lists and no clients | cost 1 | "Now"; the computed 595 row added to the table; the test's flattering conditions stated |
| Spreading reconnects cannot be done by agents, does nothing after a crash, and past 30 s closes relay sessions | distributed systems 3, cost 3 | Removed from step 3; stated as a caution |
| The updater's wait and alert are configuration | cost 2 | Moved into step 2, no code |
| Outside probes must start now for an uptime figure in 90 days | cost 7 | Step 2; decision 7 |
| "Steady load is far behind" does not survive one input at the end of its range | cost 4, distributed systems 10 | Verdict paragraph rewritten with the 1,500 to 2,500 figure and "never run as one load" |
| "90-fold" divided dollars by euros; the 80 EUR host is past its port; the plan priced was unavailable when read again | cost 5 | Ratio removed; row annotated; "of the costs the model counts" |
| Servers cannot take a new signing key without a person; ranked too late | distributed systems 7, security 4 | New verdict item 4 and step 4; backups without the key; a leak procedure in step 2 |
| A block and a byte count stop at the edge; relays report one total and can end nothing | distributed systems 6, security 5 | Step 5 split in two; caution added; data-path row of the verdict table |
| Step 11 helps only connections at relays (none in the expected case), must carry the signed grant, and lengthens the 90-second revocation bound | distributed systems 4, 5, security 6 | Step 11 and decision 2 rewritten; caution added |
| A lagging standby brings back revoked tokens, lifted blocks and deleted accounts and loses owed deletions; a hand switch needs the first host fenced | security 7, distributed systems 8 | Step 12 depends on steps 4 and 9; caution added; trigger reworded since the host itself is cheap (cost 9) |
| "Default policy" does not exist; the edge can do more than read connectors | security 1, 2 | Section 6.3 rewritten; decision 9 added; a reading of policies in use added to section 7 |
| Maximum sign-in age is per account and the edge's word; it does not expire a device token | security 3 | Step 10 now includes a device-token lifetime and says what the age does not bound |
| Missing denial-of-service routes | security 8 | Section 6.2, with the slow-body case marked as inferred from code and not run |
| Records need a retention period and a bucket of their own | security 9 | Step 9 and decision 8 |
| Incident procedure, controller or processor, penetration test | security 10 | Step 8; decision 10 |
| T3's TLS and Cloudflare's clause stated more firmly than the evidence | security 11 | Reworded: what T3's source shows; "a legal question" beside the clause |
| On-call gaps: certificate expiry, 04:00 UTC, the 24-hour rule, GitHub down; "one person to 1,000 servers" unsupported | cost 6, 8 | Section 6.2 |
| #1418 has merged | cost 11, distributed systems 9 | Section 6.4 |
| Small mismatches: the Tunnel seat price, "1 KB measured", the sign-in row's label, 2,837, nginx without a step, the 11-server trigger | cost 12 | Each corrected |
| The sign-in index is not a restart fix | distributed systems 11 | Moved to step 14 |
| "A regional relay holds no key" | security, note | "no signing key" |

## Answered without a change

- **Pull request counts say little** (cost 10). Kept, because the task
  asks for cost in pull requests; the plan now says so at the top and
  sizes step 11 against the regional-relay feature instead of a count.
- **Run the four hardware limits as one load** (distributed systems 10).
  Not run. The plan states it was never done and lists it under "Not
  established"; step 3's storm test is the place to do it.
- **Rank SOC 2 as a step** (security 10). Made a decision for the owner
  instead: this research found no evidence of demand either way.
- **Reproduce the slow-body hold on `/mcp/<server id>`** (security 8).
  Not run; reported as an inference from the code.
- **A sensitivity table in the plan** (cost 4). The plan gives the one
  figure that changes the verdict's wording; the full table is in
  `cost-and-operations.md` and anyone can rerun the model with `--set`.
- **Re-price the included-transfer host** (cost 5). The reviewer's
  re-read is reported beside the model's number; the model's preset is
  unchanged, since the page listed the plan on the first read.

## The re-check

`recheck.md` found eight problems in the revision, all fixed: setup and
the docs already recommend `approved-devices` and the flag defaults to
it, so decision 9 was restated; the store experiment's figures were
mixed, and step 3 now asks for one writer and a read pool; step 14 and
section 6.2 give the 2,800 figure for 20 members a server; the verdict
says the priced host is past its port; step 3 says the enrollment time
changes at every reconnect while origins are recorded; "stored late"
became "could not be stored within 10 s"; "already take" became "can
take"; and four rows above cited the wrong cost finding. These were
wording and number fixes to sentences the first three reviews had
already examined, so no further round was run.

## Experiments a reviewer ran

`experiments/store-contention/` and `experiments/registry-scan/` are the
distributed-systems reviewer's two scratch programs, copied here so the
numbers the plan quotes from them can be rerun. Each is its own Go module
and no part of the repository's build.

## Review of the pull request

Two reviewers with a fresh context read the pull request at cb21c0bec:
`pull-request-opus.md` (Opus) and `pull-request-omp.md`
(openai-codex/gpt-6.2-astra). A finding counts as real when it has a
failing scenario in the changed text, is inside the goal (a runbook an
operator's agent follows on the hosted edge's host; a plan people build
from) and someone following the text would hit it.

### Opus

| Finding | Real | What changed, or why not |
| --- | --- | --- |
| Step g, systemd form, writes `edge_key` into `/var/backups/aether-edge`, which step f ships off the host | Yes | The key copy goes to `<data dir>/backups/` in both forms; the text says step f does not ship it |
| Line 575: host names "found in 1.1", but 1.1 printed no origin names | Noted as wording; fixed | Step d now names the five settings and how to read their values |
| Lines 23-24: "two readings take a backup copy" | Noted as wording; fixed | Section 1 lists the three exceptions to "only reads": A4, A6, A13 |
| A non-default `AETHER_EDGE_DATA` under systemd fails loudly | Noted as not a finding; fixed | It does not fail when a stale database sits at the default path (second reviewer, item 4); 1.1 now fixes `<data dir>` from the running process and every command passes `--data` |
| Decision 9(b) is a code change outside "steps 3, 4 and 5" | No | The owner's decision is unambiguous; the plan lists what is approved to build, and 9(b) is recorded as decided |

### openai-codex/gpt-6.2-astra

| Finding | Real | What changed, or why not |
| --- | --- | --- |
| 1. Scratch directories may exist and are removed with `rm -r` | Yes | A6 and step e make a new directory with `mktemp -d`, outside `<data dir>` and `/opt/aether-edge` for the drill; A6 removes only its file and `rmdir`s; the drill lists the copy's size before cleanup and says what to do when `backup` or `restore` fails |
| 2. Leak procedure loses blocks and owed deletions; relays keep the leaked key | Yes | Step h re-blocks accounts and servers from the set-aside database at once, hands owed deletions to the owner for each server's administrator, rekeys every regional relay and checks `relays list`, and asks administrators to review devices |
| 3. A leaked key can sign its own successor | Yes | Step h says succession is for planned rotation, not a leak; plan step 4 says the same |
| 4. `sudo` and the new timer do not see the unit's environment file | Yes | 1.1 resolves `<data dir>` and `<metrics>` from the running process, checks the process has that `edge.db` open, stops on flags; every systemd command and the hourly unit pass `--data` or `--metrics-listen`; key paths use `<data dir>` |
| 5. Files can differ from what runs; origin names not printed | Yes | 1.1 reads names from the running process's environment, its arguments and the Traefik label; A3 reads the budget the same way |
| 6. `backup -` stages a full copy in `<data dir>/backups` | Yes | A4, the drill and the hourly script check that free space exceeds twice the database first, and stop otherwise |
| 7. `accounts list` opens the live database for writing; awk turns a failure into zeros | Yes | A13 says the commands open the live database for writing and hold its lock; the counting programs check the header and print `unexpected output` and exit 1 on a wrong header or no output |
| 8. Separate-machine drill names a `<backup>` that does not exist | Yes | Step e says which line to skip, where the fetched copy goes, which key to use and what to compare against |
| 9. Key copy lands in the shipped directory | Yes | Same as the Opus finding |
| 10. The 2,000-server runs were kill restarts; the updater's 120 s starts after its checks | Yes | Plan item 1 and the table row, and handoff step a, say the runs were kill restarts (2 tmpfs, 1 disk), no update was run, the rollback is inferred, and whether a longer wait helps on disk is not known |
| 11. A rollback also logs `checks passed`; threshold is `S - ceil(...)`; `S = 0` | Yes | A9 takes only an `updating` / `checks passed` / `now running` triple for one release, states the real threshold, and writes "none" when `S` is 0 or no triple exists; step a then leaves the wait unchanged |
| 12. `RestartCount` resets when the container is recreated | Yes | A8 reports it as restarts since the container's creation date |
| 13. An `AETHER_` edit loses to a `CLOUDFIELD_` one; `--check` writes | Yes | Step a edits the name the check shows in effect and stops if the value shown is not the one set; `--check` is described as switching nothing but pulling an image and keeping manifests |
| 14. Plan step 3: access policy and recorded fields; a stored directory must be retried | Yes | Step 3 compares access policy, and relay origin and agent version while origins are recorded, and keeps the latest directory and retries, since the agent sends it only on change |
| 15. Plan step 4: owner is kept per pin | Yes | Step 4 says what a server keeps per pinned key, such as the owner, must carry over |
| 16. Plan line 126: the drain hint can reach just under 120 s | Yes | Corrected: wait and jitter are clamped to 60 s each |
| 17. Decision 5: step 1 gives aggregate use only | Yes | Use per account now comes from step 5 |
| 18. Connections already at a relay stay unpaced | Yes | The plan's section 6.1 and handoff section 4 say so |
| 19. `run-all.sh` skips the verifier's storms, whose scripts need an unbuilt binary | Yes, in part | The verifier's scripts use the binary `build.sh` builds, and `run-all.sh` runs them and their summaries; the README lists them. Failures stay recorded in the logs as every storm script records them: a storm that does not recover is a result, not an error that should stop the rest |
| 20. A quick restart need not lengthen the 90-second bound | Yes | Plan step 11's caution and decision 2 say a restart shorter than the bound keeps it if the edge checks reported sessions before the deadline |
