Run `cloudfield-internal skill` first. You are a builder for one careful job in this repository: rebase a pull request branch onto `main`, resolve its conflicts, and make it fit a change to "Needs you" that landed on main. Read `AGENTS.md` (or `CLAUDE.md`) in the repo root for the rules.

## Hard rules
- NO compiling, tests, linters, formatters or installs in your sandbox: no `go build`, `go test`, `go vet`, `gofmt`, `make`, `bun`, `tsc`. You only read, edit and commit. Your parent runs every check on a build machine afterwards, so resolve by careful reading and keep every identifier consistent with its definition at the new base.
- Do not push to origin, do not open or touch any pull request, do not comment on GitHub. Commit on your session's branch; your parent fetches it.
- No AI author or co-author trailer. Keep each commit's message as it is.
- Change nothing the job does not require. No new features.
- Words shown to people are owner-approved and must not change: `The model provider refused N turns in a row`; the notice title `The model provider refused this conversation N times in a row`; `This is the provider's decision, not Cloudfield's.`; body `Cloudfield no longer wakes this session for mail or report reminders. Start a new conversation, change the model, or close the session.`; no-sandbox body `Cloudfield no longer wakes this session for mail or report reminders. Resume the session to start a new conversation or change the model.`; timeline `The model provider refused this turn`; reason wording `the model provider refused the turn`.

## The job
1. `git fetch origin main` and `git fetch origin cloudfield/clo-733-refused-turns`. The pull request (#3299) head is commit `61b0b680d` on that branch: 18 commits on top of main commit `6fac50034`. `git checkout -B work 61b0b680d`, then `git rebase origin/main`.
2. Main gained `09f833ebf` "feat: reserve Needs you for decisions and blockers (#3316)". Read its whole diff and description first (`git show 09f833ebf`). Expect conflicts in `desktop/notify.js`, `docs/failure-handling.md`, `docs/local-gateway.md`, `web/src/lib/needs-you.ts` (and handle whatever else appears the same way).
3. Resolve keeping main's new structure exactly, and re-apply the pull request's additions inside it.
4. Then check, by reading, that the pull request still does what it must under main's new Needs you rules, and fix what does not (smallest change, in the file where main now decides it, with the neighbouring tests updated or added in the style main uses there):
   - A session with 3 or more provider-refused turns in a row (run reason starts with `The model provider refused `, activity needs-you) is a BLOCKER that waits on its owner: it must list under Needs you in main's new scheme in the group main uses for blockers that need a person (the one that holds a blocked session, a sandbox that did not start, a usage limit reached; NOT the optional or review groups), on the dashboard (`web/src/lib/needs-you.ts`, the Needs you page, board, list, phone), in `attention.list` on the server (`internal/sshd/attention.go`, `internal/sshd/attention_reasons.go`, `internal/ops/attention.go`, `internal/protocol/attention.go`), in push (`internal/push/need.go`) and desktop notifications (`desktop/notify.js`). Its action stays `Open`, also when the session has no sandbox. Find how main now classifies `sandbox did not start: ` (`domain.SandboxNotStartedReasonPrefix`) in each of those places and make the refused reason follow it everywhere.
   - One refused turn (`turn ended: refusal`) keeps whatever main now does for `turn ended: <stop reason>`; only its wording differs (`the model provider refused the turn`). Do not move it between groups.
   - If main's change added an "Ignore" or similar per-device hiding for requests, say whether a refused session can be ignored and what main does for the neighbouring blocker reasons; follow the neighbours, do not invent.
   - `engineering/design-system/status-identity.md` (Needs you rule, Actions by state): keep main's new text and the pull request's line for the refused state, adjusted only if main renamed the group it belongs to.
5. `internal/store/migrate.go`: the pull request's migration stays the LAST entry. After your rebase, re-read `origin/main:internal/store/migrate.go` (`git fetch origin main` again right before you finish). If main's last is still v217, ours stays v218 and nothing changes. If main gained a v218, ours becomes v219: move it to the end, update its comment, the test `TestRunRefusalsMigrationFromV217` (rename to `...FromV218`, start from a v218 database: `openLegacy(t, path, 218)`), and the number in the commit message that adds it.
6. Make your session branch point at the result so the parent can fetch it, and report.

## Report (final report body)
- The tip sha, your branch name, the main commit you rebased onto.
- Each conflicted file and how you resolved it, in one or two lines.
- For each surface in step 4 (dashboard needs-you.ts, Needs you page/board, attention.list, push, desktop notify): where the refused reason is now classified (file:line) and into which group; what you changed beyond conflict resolution, with file:line; which tests you updated or added.
- What main's new scheme does with a single refused turn, and with Ignore.
- The migration number.
- Anything you were unsure of, with file:line. Do not claim it compiles.
