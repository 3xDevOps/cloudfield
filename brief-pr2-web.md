# CLO-733 PR 2, dashboard part: show a session whose provider keeps refusing

You build the dashboard half of one pull request in the Cloudfield repo. Read `/workspace/CLAUDE.md` first. Design sources are binding: read `/tmp/clo733/ui-dsn/DESIGN_SYSTEM.md` and `/tmp/clo733/ui-dsn/AGENTS.md`, then `engineering/design-system/README.md` first, the pages your change touches (`status-identity.md`, `wording.md`, `surfaces.md#banners-and-callouts`, `screens.md`, `chat.md`), and `checklist.md` last. If the two sources disagree on something you need, report it and do not pick silently.

Work in your own git worktree on branch `cloudfield/clo-733-refused-web`, created from branch `cloudfield/clo-733-recognise-refusal`. Commit there. Do NOT push to origin, do NOT open a PR. Another builder does the Go server (`internal/`, `cmd/`, `docs/`) in another worktree: you own `web/`, `desktop/` and `engineering/design-system/` only. One exception: none. If you need a server field that does not exist, report it instead of adding it.

## Hard rules
- No `bun install`, `bun run typecheck`, `bun run test`, playwright, `go` or `make` in this sandbox. Heavy jobs run on build machine `b2` only:
  `export GIT_SSH_COMMAND='ssh -F /root/.ssh/clo733/config'`; `git remote add b2repo b2:/home/build/clo733/repo`; `git push b2repo HEAD:refs/heads/work-web -f`; then
  `ssh -F /root/.ssh/clo733/config b2 'cd /home/build/clo733/repo && git checkout -q -f work-web && git reset -q --hard work-web && cd web && bun install --frozen-lockfile && bun run typecheck && bun run test <files>'`.
  Narrow `bun run test` to the test files you touched plus `src/design-system.test.ts`. No end-to-end suite.
- Never invent a path, prop, token or string: read the source. Tokens only, shared components only (`web/src/components/ui/`).
- No AI author/co-author trailer in commits.

## The server contract (being built in parallel; rely on exactly this)
- After 3 refused turns in a row the run record's `reason` is exactly `The model provider refused N turns in a row` (N digits, 3 or more), activity needs-you. Prefix constant: `The model provider refused `. N is parsed from the reason.
- Below 3, a refused turn is as today: reason `turn ended: refusal`.
- In that state Cloudfield does not wake the session for mail or report reminders. A person's own message is still sent as typed.
- The provider's own refusal text is the last agent message of the last refused turn in the session's item log, which the session page already renders; a refused turn's end item has `stop_reason: "refusal"`.
- Way out: `run.conversation` with `action: "new"` (the existing "Start a new conversation" action, see `web/src/routes/run/agent-callout.tsx` and `sleep-callout.tsx` ~:399) will work in this state; the model picker (existing model option) also resets it; Close session… is the existing close action. There is NO operation to move a session to another agent: do not offer one.

## What exists
- Reasons wording: `web/src/lib/reasons.ts` (:19 "the agent refused", :37 prefix handling, `plainReasons`), `web/src/lib/needs-you.ts` (~:375-392, the `needs-input` condition and each item's action), `web/src/lib/status.ts`, `web/src/store/session-rows.ts:187` (`Stopped: the agent refused`), `desktop/notify.js:565-587`. The Go side has matching copies another builder keeps in step.
- A complete example of a server-set needs-you reason reaching every dashboard surface: commit `d0e05793b` (#2766, `sandbox did not start: `). Run `git show --stat d0e05793b -- web desktop` and follow it: `reasons.ts`, `needs-you.ts`, board card (`web/src/routes/board/run-card.tsx`, `card-action.tsx`), session page callout `StartFailed` in `web/src/routes/run/sleep-callout.tsx:194,:251` mounted from `session-view.tsx:690`, header action `header.tsx` `usePrimaryAction`.

## What to build (words approved by the owner; use them exactly)
1. Needs you line and board/list/phone reason for the state: `The model provider refused N turns in a row` (as stored; no "· reply to continue" suffix, since a reply is not the way out). Its action in Needs you / on the card: pick from `status-identity.md#actions-by-state` (Open is the fallback for "any other Needs you item"; do not add a new action kind unless the guide requires it).
2. Session page notice (a callout as `StartFailed` is built, by `surfaces.md#banners-and-callouts`):
   - Title: `The model provider refused this conversation N times in a row`
   - Line under it: `This is the provider's decision, not Cloudfield's.`
   - Body: `Cloudfield no longer wakes this session for mail or report reminders. Start a new conversation, change the model, or close the session.`
   - The provider's own line, word for word, in a code well below (the real error rule in `wording.md#errors`; a long one shows its first line with the whole text in a fold).
   - Buttons: `Start a new conversation` (calls `run.conversation` action new; show the real error on failure as the existing callouts do), `Close session…` (existing close flow). The model change is the existing model picker; add no new control for it. Mind `wording.md` "a paragraph never sits inside a callout": if title + two lines + well breaks a rule of `surfaces.md`, follow the guide's form and tell me what moved where; the words themselves stay.
3. One refused turn in the timeline: `The model provider refused this turn` replaces `Stopped: the agent refused` (`session-rows.ts:187`); and the reason wording for `turn ended: refusal` (`reasons.ts:19` "the agent refused") becomes `the model provider refused the turn` so the needs-you line reads `Stopped: the model provider refused the turn · reply to continue` in the existing pattern. Keep `desktop/notify.js` in step for both the old reason and the new prefix.
4. If `status-identity.md` (Needs you rule, Actions by state) or `screens.md` must name the new reason for the guide to stay true, edit that page in the same commit, minimally.
5. Tests: extend the existing unit tests beside the files you touch (reasons, needs-you, session-rows, the callout if neighbours have one). Each test fails without its code. `design-system.test.ts` must pass.
6. Every state: long provider text, phone width (360px), keyboard focus on the buttons, busy state of the button (keeps its label, spinner).

## Report back (concise)
Branch, commit sha, worktree path; files changed with line counts; where each approved string lives (file:line); typecheck and test output tails from b2; what a later real-app proof should look at (routes, ARIA names of the notice and buttons) so screenshots can be driven; any design-source disagreement; anything not verified.
