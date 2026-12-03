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
