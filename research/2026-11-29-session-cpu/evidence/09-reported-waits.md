# Reported waits and one-CPU statements, 2026-11-25 to 2026-11-29

Collected 2026-11-29, read-only. Authors are not named: "an agent session" is a
session that wrote the text. Quotes are copied from the source; numbers are not
reworded. Nothing here was measured by the collector.

## Method

Everything ran from `/tmp/ev9` (scripts there; none run a build or test).

| Step | Command |
| --- | --- |
| Pull requests in the window | `gh pr list --repo 3xDevOps/cloudfield --state all --limit 1000 --search "updated:>=2026-11-25" --json number,title,body,createdAt,mergedAt,updatedAt,state` gave 244. With `--limit 200` the list is cut off at 2026-11-26T11:08Z, so the limit matters. Kept the 239 that were created or merged on or after 2026-11-25 (230 created in the window, 200 merged in it; 9 were created earlier, for example #687 and #689, and merged in it) |
| Descriptions | `scan.py`: line-by-line regex over each body for the terms in the brief plus `locally`, `not run`, `left to CI`, `too slow`, `queue`. 210 of 239 had a hit, so the regex alone is not a filter; each hit line in the narrower sets was read |
| Comments | `fetch_comments.py`: `gh api --paginate repos/3xDevOps/cloudfield/issues/<n>/comments` and `.../pulls/<n>/reviews` for each of the 239; 110 items. Pull request review comments on code lines were not fetched. `scan_comments.py` then read the lines with the same terms |
| One-CPU and not-run lines | `awk` over the hit lines for `one CPU\|1 CPU\|one-CPU\|1-CPU\|nproc\|vCPU`, then for `not run\|left to CI\|CI runs\|CI decides\|too slow\|could not run\|off limits`, then `shared machine\|under load\|load average`; `extra.py` for phrasings the first pass missed |
| Named reads | `gh pr view 1309`, `gh api repos/3xDevOps/cloudfield/issues/comments/7255867017`, the description of #1253 from the list above, `gh pr view 1130` and `gh api -H "Accept: application/vnd.github.raw" "repos/3xDevOps/cloudfield/contents/research/2026-11-26-agent-orchestration/<file>?ref=pull/1130/head"` for `REPORT.md`, `PROPOSALS.md`, `README.md`, `evidence/2a-subsession-cost-limits.md`, `evidence/2b-comms-waits-durability.md`, `evidence/3b-merge-queue-ci.md`, `evidence/3c-team-memory-sessions.md` |
| Main branch rule check | `gh api -H "Accept: application/vnd.github.raw" "repos/3xDevOps/cloudfield/contents/<file>?ref=main"` for `docs/testing.md`, `CONTRIBUTING.md`, `CLAUDE.md`, then `grep` for `one CPU`, `affected spec`, `whole suite`, `shard`, `nproc` |
| Team memory | `cloudfield-internal memory search <words>` for: `one CPU`, `nproc`, `race`, `e2e`, `playwright`, `frozen`, `freeze`, `memory guard`, `sleep mid-test`, `slow tests`, `merge queue wait`, and extra `1-CPU`, `timeouts pass alone`, `make lint`, `VM sleep`, `paused sandbox`, `load average`, `CPU pressure`, `vitest timeout`; then `cloudfield-internal memory show <id>` for the notes below |

## Statements

"Measures" names the check, the duration and the CPU count when the text gives them.
Dates are the pull request's merge date unless a comment URL is given.

### The rule and the three named reads

| Source | Date | Quote | Measures |
| --- | --- | --- | --- |
| #1309, comment https://github.com/3xDevOps/cloudfield/pull/1309#issuecomment-7255867017 (created 2026-11-29T12:30Z, edited by 21:03Z; it says "closed ... 2026-11-29 21:05Z") | 2026-11-29 | "The whole end-to-end suite cannot finish in a one-CPU session sandbox (3 h for 28 of 188 tests). Ready when: the affected specs pass locally, including every spec under `web/e2e` that asserts on a string, role or control the change alters; CI's `dashboard` job is green; the dark-mode design review is done; the merge queue's two `dashboard-e2e` shards are the whole-suite run." Headed "Rule for dashboard changes (owner, 2026-11-29)" | Playwright suite `web/e2e`, 3 h for 28 of 188 tests, 1 CPU. No run id, command, head or date for the 3 h run is given. 188 is the count #1316 got from `playwright test --list` |
| #1309 description | 2026-11-29 | "`-race` on the touched packages, merged with `main` ... `internal/ops`, `internal/protocol`, `internal/connector`, `internal/sshd` and `internal/assistant/...` pass under `-race`"; "`TestIntegrationConnectorFlows` passes against real Docker" | Touched packages only, no duration, no CPU count. The description says nothing about the CPU |
| #1253 description | 2026-11-28 | "The repository's rule already is not to wait on CI between pushes"; "the cost per run lies between nothing and about 400 s"; "the final head's own run, with the detector, took 569 s" | GitHub runner `-race` unit-test step, not a session sandbox. No statement about one CPU. Related local statement is #1225 below |
| #1225 description | 2026-11-28 | "I had never run `-race` locally; pull-request CI runs Go tests without the race detector and the queue runs them with it" | Not a duration. A check never run locally, which let a race reach the queue; "ninety minutes in which nothing merged" is #1253's text on the same event |
| #1130 (open), `REPORT.md`, `evidence/2a-subsession-cost-limits.md` | 2026-11-26 | "`nproc` = 1. `free -m`: 8633 MiB total ... I could not establish why it has 1 vCPU (a low admin CPU limit or a 1-CPU host). `cpu.pressure` read `some avg10=50.37 avg60=20.59` while 8 parallel collector subagents ran, so the subagents were CPU-starved." | `nproc` 1, one run, one sandbox. Pressure value was sampled once |
| #1130, `README.md` of the experiments | 2026-11-26 | "The two Opus subagents shared the lead's one vCPU with eight collector subagents; `/proc/pressure/cpu` read `some avg10=99.96 avg60=95.75` at 06:58:45." | CPU pressure with 10 subagents on 1 vCPU, one sample |
| #1130, `REPORT.md` | 2026-11-26 | "On this 1-vCPU session a workflow started 2 of 8 agents and held the rest ... I stopped it after two minutes and started the same 8 briefs as subagents, so its finish time was not measured"; "All ten finished, in 2 to 15 min"; "Its cost in time: inferred" | Agent fan-out cap on 1 vCPU. Time cost "not measured" in the report itself |
| #1130, `PROPOSALS.md` | 2026-11-26 | "They share your session's CPUs: check `nproc`. On one CPU, run one build or test job at a time"; "`nproc` = 1 here while the code's default ceiling is `min(8, NumCPU)` ... How much time this costs was not measured" | Draft rule text, not adopted (the PR is open, "not for merge as it stands") |
| #1130, `evidence/2a-subsession-cost-limits.md` | 2026-11-26 | "Why this VM has 1 vCPU. Reading the server's limits or the host CPU count needs server access." (listed under what could not be established) | not established |
| Rule on `main` | read 2026-11-29 | `grep` of `docs/testing.md`, `CONTRIBUTING.md`, `CLAUDE.md` at `main` for `one CPU`, `affected spec`, `whole suite`: no hit. `docs/testing.md` lines 938-950 describe the two e2e shards only | The rule "run only the affected specs; the merge queue's two dashboard-e2e shards are the whole-suite run" is stated in the #1309 comment above, and echoed in #1306 ("CI's dashboard job and the merge queue's dashboard-e2e shards are the whole run"), #1285's status comment ("the queue's dashboard shards are its whole-suite run") and #1329 ("The whole suite was not run, per the readiness rule."). No guide on `main` states it |

### Durations a session reported for a local check

| Source | Date | Quote | Measures |
| --- | --- | --- | --- |
| #1142 | 2026-11-26 | "**Checks run locally** on a one-CPU sandbox, go1.26.10:"; "The repository-wide `make test` and `make lint` were not run here: `make lint` takes about 40 minutes on this machine. CI runs both." | `make lint`, "about 40 minutes", 1 CPU |
| #1134, comment https://github.com/3xDevOps/cloudfield/pull/1134#issuecomment-7186954792 | 2026-11-26 | "go test -timeout 40m ./internal/edge/edgetest: pass (748 s, 1-CPU sandbox)" | one Go package, 748 s, 1 CPU |
| #1134, comment https://github.com/3xDevOps/cloudfield/pull/1134#issuecomment-7189216824 | 2026-11-26 | "go test -race -timeout 90m ./internal/edge/edgetest: pass (840 s, 1-CPU sandbox)" | same package with `-race`, 840 s, 1 CPU |
| #1179 | 2026-11-27 | "The full scheduler suite is left to CI (it exceeds `go test`'s 10-minute default on this one-CPU machine)." | `go test ./internal/scheduler`, more than 10 minutes, 1 CPU |
| #1287 | 2026-11-29 | "5 in a row green under the race detector at e9fae1c39 (58 to 83 s each), once more at the head (217 s beside another test run on the one CPU)" | one test under `-race`, 58 to 83 s alone, 217 s with another run, 1 CPU |
| #1300 | 2026-11-29 | "`./internal/scheduler` under `-race -parallel 16` on the one-CPU session VM: passed once at `bea0f84ba` (469 s). Two later whole-suite runs ... made while other work shared the CPU, each failed one timing test this change does not touch"; "`make lint` was not run locally (it builds the linter from source on one CPU); CI's `lint` passed." | scheduler package, `-race`, 469 s, 1 CPU; two later runs failed under shared CPU |
| #1330 | 2026-11-29 | "In the 49 minute scheduler run on my one-CPU sandbox two tests that do not touch delivery timed out" | scheduler package under `-race`, 49 minutes, 1 CPU, two timeouts |
| #1281 | 2026-11-29 | "Locally on one CPU with a warm cache the target takes 45 s." (the target is the client cross-vet) | `make vet-client`-style target, 45 s, 1 CPU, warm cache |
| #1299 description and comment https://github.com/3xDevOps/cloudfield/pull/1299#issuecomment-7255718107 (open) | 2026-11-29 | "On a one-CPU VM with real Docker ... each test alone under `-race`: 226 s, 181 s and 18 s."; "One timeout per test instead of one for the package: the six tests take about 10 minutes together here; 40 minutes leaves room"; "(they took 226 s, 181 s and 18 s on one CPU ...)" | `make test-agents` tests, 1 CPU |
| #1324 | 2026-11-29 | "Dashboard unit suite at `d57625527`: typecheck clean; 5140 passed, 3 failed, 4 skipped in 1066 s. The 3 (App, memory and shells tests) were 5 s timeouts on 1 CPU and passed 52/52 on a rerun with a 60 s timeout"; "`make test-e2e` hit Playwright's 1800 s `globalTimeout`, so it ran in two parts ... Run 2: 69 passed, 3 failed, 116 not run; the 116 rerun: 112 passed, 3 failed, 1 skipped (40 min)." | vitest suite, 1066 s, 1 CPU. e2e: first run hit the 1800 s limit; the second part, 40 min for 116 specs run again. The 188 tests were run to completion in parts here, which differs from "3 h for 28 of 188" |
| #1307 | 2026-11-29 | "Not run here: the whole vitest suite (15 minutes on one CPU with unrelated timeouts); CI runs it."; "The whole dashboard end-to-end suite, run in a one-CPU sandbox on `d613559bc`: chromium 142 passed, phone layout 36 passed." | vitest 15 minutes, 1 CPU. Whole e2e suite run in a one-CPU sandbox with 178 passing and six specs not runnable for a missing image. No e2e duration given. Also differs from the #1309 comment |
| #1306 (open) | 2026-11-29 | "only the specs the change affects: `update-prompts`, `release-channel`, `window-sizing` (Chromium): 13 passed. The whole suite was not run in the sandbox (one CPU); CI's dashboard job and the merge queue's dashboard-e2e shards are the whole run." | affected e2e specs only, 1 CPU |
| #1257 | 2026-11-28 | "Measured in round 4 on this machine (shared, load average 5 to 20, disk 99% full, so the longest values are noisy)"; "The large test adds roughly a minute to `internal/events` under `-race` on a loaded machine." | load average 5 to 20; CPU count not stated |
| #1298 (this research's own PR, so not independent) | 2026-11-29 | "On the one CPU of a session sandbox: unit tests without `-race` took 1065 s and 869 s with the CPU busy 18% and 19% of the time; with `-race` 2414 s at 45%. ... cold build 151 s, test binaries 182 s, `-race` test binaries 443 s, 68 to 85% busy." | Go unit tests, 1 CPU. Listed because it is a number from the same sandbox |

### Dashboard unit-test timeouts attributed to one CPU or load

All are 5 s vitest timeouts in files the change did not touch; each says the files passed alone or on rerun, and leaves the full suite to CI's `dashboard` job.

| Source | Date | Quote |
| --- | --- | --- |
| #1143 | 2026-11-28 | "The full dashboard test suite times out on unrelated tests on a one-CPU machine; the changed test files pass when run one at a time, and CI runs the suite." |
| #1180 | 2026-11-27 | "The full vitest suite on the author's one-CPU sandbox had 5-second timeouts in files this change does not touch (run frame, memory, terminal, App); CI's `dashboard` job passes." |
| #1228 | 2026-11-28 | "The builder's full `bun run test` runs on this one-CPU machine had timing failures in unrelated files that passed alone; `dashboard` in CI decides." |
| #1231 | 2026-11-28 | "An earlier full `bun run test` on this one-CPU machine had two 5 s timeouts in files this change does not touch" |
| #1250 | 2026-11-29 | "5,080 passed, 4 failed ... The 4 are 5-second timeouts ... all 57 tests of the other two files pass with a 30-second limit, so they are this loaded machine." |
| #1276 | 2026-11-29 | "The full dashboard suite was not run on this host (one CPU, shared)."; "took 5.5 to 6.0 s against the 5 s limit when two workers shared the one CPU. It fails the same way on unchanged `origin/main` and passes when the file runs alone (34 of 34)." |
| #1290 | 2026-11-29 | "`bun run test` on the head merged with main: 5141 passed, 1 failed (`src/routes/memory/memory.test.tsx`, a 5 s timeout on the one-CPU sandbox; it passes alone, 23 of 23)." |
| #1291 | 2026-11-29 | "`bun run test` 5118 passed, 6 failed, all in a run that shared the CPU with other work (five 5 s timeouts, four of them in tests this change does not touch ...)" |
| #1306 | 2026-11-29 | "4 failures in files this branch does not touch (`memory`, `frame`, `shells` tests), passing when rerun alone on the one-CPU sandbox." |
| #1278 (open) | 2026-11-29 | "A full dashboard `bun run test` showed timeouts in two files this change does not touch (`action-cards.test.tsx`, `memory.test.tsx`), with a different failing set on each run under load; not compared against `main`." |
| Team memory note-wy3v4szkmb (created 2026-11-26T18:05Z) | 2026-11-26 | "Draft PR #1143 ... tests pass (2 unrelated 1-CPU timeouts pass alone)" |
| Team memory note-vy029epwbe (created 2026-11-07, outside the window, same file as #1276) | 2026-11-07 | "times out at 5s when run together with other suites ... on a loaded shared host; it fails the same way on main d6d006f54 and passes when the file runs alone. Not a regression signal; rerun it alone." |

### Go tests and `-race` under one CPU or load

| Source | Date | Quote | Measures |
| --- | --- | --- | --- |
| #1292 | 2026-11-29 | "The whole package did not pass under `-race` on the shared one-CPU host. The changed test passed, but six other tests failed waiting on timeouts at a load average of about 6 ... All six passed when rerun alone under `-race` with the same binary. I did not run the same whole-package `-race` run on `main` to compare." | `-race` package run, load average about 6, 1 CPU, six timeouts |
| #1243 | 2026-11-28 | "`make test` (whole repository) and `make test-scripts`: shared machine under load; only the touched packages and those that depend on the scheduler ran." | check skipped because of load |
| #1256 | 2026-11-28 | "The whole of `make test`, `make test-integration` and `make test-e2e` were not run on the shared machine. Only the packages the change touches were." | skipped, shared machine |
| #1258 | 2026-11-28 | "only the affected packages were run, to spare a shared machine" | skipped, shared machine |
| #1339 (open) | 2026-11-29 | "Not run locally: the moved tests themselves, because the machine is shared with another CI run." | skipped, shared machine |
| #1156 | 2026-11-27 | "`go test ./internal/runtime/vm/` fails here in `TestCreateRecordsWhatAContainerWouldReport` and `TestStartBootsTheVMInItsUnit`, which expect 2 vCPUs and this 1-CPU machine caps them at 1; PR CI runs" them. Same two tests in #1163 ("fail on `main` too on a 1-CPU machine") and #1277 | tests that assume two vCPUs fail on one; a correctness effect, not a duration |
| #1265, #1232, #1263, #1295, #1294 | 2026-11-28, 11-29 | #1265: "This machine has no second CPU to open the window by itself (0 of 40 alone, 0 of 120 under load on `main`), so it is forced"; #1232: "The plain run does not reproduce it here: one CPU rarely schedules the reader inside the window." | one CPU hides races; the authors forced the interleaving with a scratch sleep. A different cost of one CPU: slower sessions are not the issue, missing coverage is |
| #1269 | 2026-11-29 | "Window forced by load: 24 CPU hogs on a one-CPU host"; "No CI run on this branch. The fix was checked on a one-CPU host only." | race reproduction under load |

### Checks skipped for time, or too slow to run locally, other

| Source | Date | Quote |
| --- | --- | --- |
| #1316 | 2026-11-29 | "I did not run either shard locally (the whole suite is off limits on this machine, and a server that is not root cannot launch sessions here)." |
| #1300 | 2026-11-29 | "`make lint` was not run locally (it builds the linter from source on one CPU)" |
| #1142 | 2026-11-26 | "`make lint` takes about 40 minutes on this machine." |
| #1329 (draft, open) | 2026-11-29 | "The whole suite was not run, per the readiness rule." |

### Sandbox frozen, saved, slept or lost while working

| Source | Date | Quote | Measures |
| --- | --- | --- | --- |
| #1298 | 2026-11-29 | "Four timings spanned a pause of the VM and are marked invalid (`measurements/validity.md`)."; "the server the research ran on ran out of memory on 2026-11-29, so the measurements were stopped part-way." | the research's own timings; not a developer's report |
| #1289, comment https://github.com/3xDevOps/cloudfield/pull/1289#issuecomment-7259494567 | 2026-11-29 | "the session had shown as "Agent disconnected" since 12:45:01Z and refused every message, so it was closed and reopened at about 17:14Z; closing it ended its sub-sessions too." The comment attributes the disconnect to a mistake made inside the sandbox, not to CPU or a freeze | a wait of about 4.5 hours; cause is not CPU |
| #1155, #1184, #1202, #1213 | 2026-11-26 to 11-28 | "the machine is nearly out of disk" / "The machine was short of disk" as the reason for not running the whole Go, dashboard and e2e suites | disk, not CPU |
| Team memory note-tk9a3av96z (2026-11-29T17:18Z) | 2026-11-29 | "assistant-* specs 10/10 pass on 86c6fac18+main; 23 of 24 session-menu specs pass on 232c95d66+main, session-menu.spec.ts:14 failed once, passed alone; whole suite never completed" | e2e "whole suite never completed"; CPU count and duration not stated |

No pull request text in the window says a developer's sandbox slept or was saved to disk in the middle of a local check. The words "slept" and "saved to disk" occur only in product text about session sleep (#1155, #1159, #1200 and others).

## Team memory

| Search | Result |
| --- | --- |
| `nproc` | "No team memory notes match." |
| `one CPU`, `1-CPU` | Only note-wy3v4szkmb (above) is a 1-CPU timing statement from the window. note-5hnncjpmn3 (created 2026-11-04) is a speech-model benchmark |
| `race` | Mostly review reports. note-5s09hfq242 (2026-11-16, outside the window): "internal/store -race cost cannot be fixed in test code alone: 338s baseline, about 240s of it is migration tails" (machine and CPU count not stated) |
| `e2e`, `playwright` | note-tk9a3av96z (above); older gotchas on running e2e without root or Docker (2026-10 and earlier) |
| `frozen`, `freeze`, `memory guard`, `sleep mid-test` | Review reports and product notes. None report a sandbox frozen while working. "Sandbox sleep" appears only in the personal index in this session's context (not searched, not team memory) |
| `slow tests`, `merge queue wait` | note-8de7zcx06p (2026-11-03, owner rule): "GitHub CI is slow and runners are shared by every session ... run targeted checks yourself in your container before pushing ... `make lint`". note-fffp6sakn5 (2026-11-29): "at 00:40Z 20 jobs ran and 39 waited ... The plan, not job length, is the largest lever on time-to-main" (GitHub runners, not sandboxes). note-keq4sr4kyy (2026-11-29): "Do not raise vitest workers in CI: --maxWorkers=100% (4 on the hosted ubuntu-latest) gave 597 s vs 578 s ... Per-test CPU time doubled" (GitHub runner, not a sandbox; PR #1271) |

## Count (step 4)

239 pull requests were created or merged in the window. Counted by reading the description lines the regexes returned, so a description that words it unusually can be missed. A description counts once, under its main reason.

| Description says a check was not run locally, or was left to CI or the queue | PRs | Count |
| --- | --- | --- |
| Because of time, one CPU, load or a shared machine (the text names one) | 1142, 1143, 1156, 1179, 1228, 1231, 1243, 1256, 1258, 1276, 1300, 1306, 1307, 1316, 1339 | 15 |
| Because of a rule (the readiness rule) that the #1309 comment ties to one CPU, without saying so itself | 1329 | 1 |
| Because the machine was short of disk | 1155, 1184, 1202, 1213 | 4 |
| Other reason stated: no Docker, KVM, root, systemd, Windows, tool not installed | 687, 689, 1026, 1104, 1110, 1120, 1148, 1157, 1166, 1183, 1187, 1197, 1198, 1200, 1203, 1236, 1245, 1252, 1261, 1266, 1283, 1288, 1293, 1304, 1313, 1317, 1319, 1336, 1337 | 29 |
| No reason stated | 1109, 1147, 1158, 1201, 1206, 1209, 1220, 1225, 1250, 1257, 1268, 1278, 1279, 1280, 1294, 1314 | 16 |
| **Any reason** | | **65 of 239** |

Time, one CPU, load or shared machine as the stated reason: **15** (16 with #1329; 20 with the disk cases, which are resource limits but not CPU).

Ran the full local suite and then reported timeouts that the author attributes to one CPU or load, leaving the verdict to CI (some of these are also in the first row): 1143, 1180, 1228, 1231, 1250, 1276, 1278, 1290, 1291, 1292, 1300, 1306, 1307, 1324, 1330. Together with the first row and #1329, 24 distinct PRs carry a one-CPU or load excuse for an incomplete or noisy local run.

Descriptions that mention "one CPU", "1 CPU", "one-CPU" or "1-CPU" anywhere: 51 of 239 (by creation date: 11-26 5, 11-27 7, 11-28 15, 11-29 24). Many state only where a race was reproduced.

## Cannot show

- Self-reports. Every duration above was typed by an agent session, with no log, run id or sandbox record, except where a run id is given. None was re-measured.
- Selection bias. Authors write a number mostly when something went wrong or a check was skipped; a check that finished quickly is rarely mentioned. The counts say how often a skip was explained, not how often one CPU slowed work.
- No baseline. No source runs the same command on one CPU and on more than one CPU in a session sandbox. The nearest statements are #1130's `nproc` = 1 and pressure samples, #1298's own timings (this research) and CI runner timings (#1253, #1316, #1320), which are different hardware.
- The "3 h for 28 of 188 tests" in the #1309 comment has no run id, command or head. #1324 ran the 188 tests in two parts (the first hit the 1800 s `globalTimeout`, the second took 40 min for 116 specs run again) and #1307 reports the whole suite run in a one-CPU sandbox with 178 passing. Whether the three differ in CPU count, load, or what counted as "finish" is not established.
- Whether every author's "one CPU" was the same machine type. #1130 says "I could not establish why it has 1 vCPU"; the setting and host are not established (also #1298: "the server was not queried").
- Whether a slow check was slow because of CPU or because other sessions or other agents in the same sandbox were running. #1292 gives a load average of about 6 and #1300 "other work shared the CPU"; the others do not say.
- Timeouts that pass alone are consistent with load in the sandbox and with a 5 s limit that is tight for a loaded runner too (#1136's comment reports the same vitest timeouts in a CI merge queue run, 5059 ms). So a 5 s timeout is not evidence of one CPU by itself.
- Time lost by waiting on the merge queue, a human or an owner decision, as opposed to a local check, is not separated here; #1253 and #1233's comments measure queue failures, not sandbox waits.
- No statement in the window says a sandbox was frozen, saved to disk or slept during a local check: not established.
- Review comments on code lines and PRs updated but neither created nor merged in the window (5) were not read. Pull request bodies are edited after creation; the text read is the text on 2026-11-29 around 21:30Z.
