Run `cloudfield-internal skill` first. You are a builder for one mechanical but careful job in this repository: rebase a pull request branch onto `main` and resolve its conflicts. Read `AGENTS.md` (or `CLAUDE.md`) in the repo root for the rules.

## Hard rules
- NO compiling, tests, linters, formatters or installs in your sandbox: no `go build`, `go test`, `go vet`, `gofmt`, `make`, `bun`. You only read, edit and commit. Your parent runs every check on a build machine afterwards. So resolve by careful reading; keep every identifier you use consistent with its definition at the new base.
- Do not push to origin, do not open or touch any pull request, do not comment on GitHub. Commit on your session's branch; your parent fetches it.
- No AI author or co-author trailer. Keep each commit's message as it is, except where this brief says to change a number.
- Change nothing that the rebase does not require. No new features, no "while here" edits.

## The job
1. `git fetch origin main` and `git fetch origin cloudfield/clo-733-refused-turns`. The pull request (#3299) head is commit `b8d51b1a6` on that branch: 16 commits on top of main commit `dc983e1a6`. Check out a working branch at it: `git checkout -B work b8d51b1a6`.
2. `git rebase origin/main`. Expect conflicts in: `docs/enhanced-sessions.md`, `internal/scheduler/acp_conversation_test.go`, `internal/scheduler/acp_driver.go`, `internal/scheduler/conversation_brief.go`, `internal/scheduler/conversation_brief_test.go`, and `internal/store/migrate.go` (and possibly more as main has moved: handle whatever appears the same way).
3. When done, make your session branch point at the result (`git checkout -B <your session branch> work`, or commit there) so the parent can fetch it, and report.

## What the pull request does (so you can resolve correctly)
After 3 turns in a row that the model provider refused (ACP stop reason `refusal`), a session stops being woken for mail and report reminders, shows the reason `The model provider refused N turns in a row`, tells senders and a parent, and a person can start a new conversation. The count lives in the scheduler (`internal/scheduler/refused_turns.go`) and on the run's row (a migration adds `refused_turns`, `refused_since`, `refused_conversation` to `runs`). A new conversation's brief (`internal/scheduler/conversation_brief.go`) leaves out prompts whose own turn was refused and adds one line saying how many: `N earlier messages are not carried into this conversation because the model provider refused them.` (or, when a message was left out by its text because the log does not name it: `N earlier messages are not carried into this conversation. The model provider refused a message with the same words.`), and the session shows the same line in a notice row.

## Rules for each conflict
- General: keep BOTH sides' behaviour. Main's new code stays exactly as main has it; the pull request's additions are re-applied on top. Never drop a condition from either side.
- `internal/scheduler/conversation_brief.go` and its test: main has an unwind rule already merged in the PR's base (messages an unwind removed are left out, via `unwoundFrom` / `removed.Prompt(...)`); newer main commits (`git log dc983e1a6..origin/main -- internal/scheduler/conversation_brief.go`) changed this file again (read each commit's diff and message first: for example mentions of teammates in a message to the agent, #3319, and server-held waits, #3311). Keep main's version of everything it changed, then re-apply the PR's logic: the refused-prompt omission (by stored prompt id; for prompts the log does not name, by exact text; the task by text), the count N, the two line wordings, and the rule already in the branch that a message an unwind removed is left out by the unwind and NOT counted in N. If main changed how a room message's body or text is read (for example a body that now carries mention markup), make the refused-text comparison use the same text the brief itself carries, and say in your report exactly what you chose.
- `internal/scheduler/acp_driver.go`: keep main's new conditions around when a brief is sent and how a conversation opens, plus the PR's notice row for the left-out line and its count reset on a new conversation.
- `internal/scheduler/acp_conversation_test.go`, `conversation_brief_test.go`: keep both sides' tests; adjust only what the merged signatures require.
- `docs/enhanced-sessions.md`: keep main's new text and the PR's sentences; do not reword either.
- `internal/store/migrate.go`: main now ends at v217 (v216 `room_mentions`, v217 from #3335). The PR's migration moves to the END of the `migrations` slice and becomes v218. Update its comment (`// v217:` becomes `// v218:`), and every place in the PR that means this migration by number: the test `TestRunRefusalsMigrationFromV216` in `internal/store` must start from a v217 database and be renamed `TestRunRefusalsMigrationFromV217` (follow how the newest migration test on main builds its previous-version database), any fixture or expected schema version, and the commit message of the commit that adds it. Main's own v216 and v217 stay untouched. Before finishing, re-read `origin/main:internal/store/migrate.go` once more (`git fetch origin main`) and say what the last migration on main is.

## Report (final report body)
- The resulting tip sha and your branch name; the main commit you rebased onto.
- Each conflicted file and, in one or two lines, how you resolved it; anything on main that touched the same logic without a textual conflict and that the parent should test.
- The migration number and the renamed test.
- Anything you were unsure of, with file:line. Do not claim it compiles: you did not compile it.
