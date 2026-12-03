# Review changes and close as merged

A member reads what a session changed in its Changes view, then closes the session as merged from the dashboard or the CLI. Closing records the outcome, commits the agent's latest work to the session's branch and keeps the branch, which `cloudfield pull` fetches into the local clone.

## Sub-features

- `changes-bar` shows `1 file changed` with the line count in Chat; it expands to the file list, and a file opens in the Changes tab.
- `changes-view` shows the diff in the `Changes` tab or at `&view=changes`.
- `close-dashboard` closes through `More` > `Close session…` > `Close as merged`.
- `close-cli` closes with `cloudfield close <id> --outcome merged`.
- `close-pull` fetches the kept branch with `cloudfield pull <id>`.

## How to get to it (user POV)

- Session page: region `Changes` (exact) in Chat with button `/^1 file changed/` and button `Review` (opens the Changes tab); tab `Changes` in tablist `Session views`; link `&run=<id>&view=changes`; `[` and `]` step through the views (from `Changes`, `[` selects `Terminal`).
- Close: header button `More` (exact) > menuitem `Close session…` > dialog `Close this session?` > `Close as merged`, `Close as abandoned` or `Cancel`. Not yet driven: the same command `Close session…` in the command palette. A finished session can also show region `Finish` with `Close as merged` (only when a merged pull request exists), `Mark complete` or `Close anyway`.
- Terminal: `cloudfield close <session-id> --outcome merged|abandoned [--force]`, `cloudfield sessions <session-id>`, `cloudfield pull <session-id>`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), plus a running Enhanced `mock` session showing `pong` (see [message-and-permission](message-and-permission.md) for the setup call).

- **Make a change.** Send `demo edit`. When the turn ends, region `Changes` shows button `/^1 file changed/` containing `+3`.
- **Review.** Press Enter on that button: it expands (`aria-expanded="true"`) to a list with `billing.js` and `Review`. Click the button named `/billing\.js/` in the region: tab `Changes` is selected and tabpanel `Changes` shows `Math.round((a + b) * 100) / 100`. The region's button `Review`, the tab `Changes` in tablist `Session views` and `open('run=' + id + '&view=changes')` reach the same view.
- **Close from the dashboard.** In `page.locator('header').filter({ hasText: task })`, click button `More` (exact), then menuitem `Close session…`, then in dialog `Close this session?` button `Close as merged` (exact; it reads `Checking…` until the close check returns). `Cancel` closes the dialog and leaves the session as it was. The header shows `Merged`, complementary `Session details` (desktop) contains `Last reasonClosed`, and region `Changes` is gone from Chat.
- **Close from the CLI.** On another session, run `$H cli <run> -- cloudfield close <run-id> --outcome merged`. It prints `session <run-id> merged` and exits 0.
- **Second view.** `$H cli <run> -- cloudfield sessions <run-id>` prints `status     Merged`, `reason     closed; retained container`, `state      merged`; `rpc('run.get', { run_id })` answers `status: 'merged'`.
- **Pull.** `$H cli <run> -- cloudfield pull <run-id>` fetches `cloudfield/run-<slug>-<id>`; it prints `Branch cloudfield/run-<slug>-<id> is ready. Switch with: git -C <run>/repos/project switch ...`. `sudo git -C <run>/repos/project log --stat <branch>` (the clone is root's when the run used root) shows a commit `aether: <task>` adding `src/billing.js`.
- **Proof.** `shot` the diff, the close dialog and the closed header; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- Shoot the Changes region before closing: a merged or abandoned session no longer shows it (`web/src/routes/run/changes-bar.tsx`).
- `cloudfield close` lists warnings (open pull request, unmerged commits) on stderr before it closes, and asks `Close anyway? [y/N]` only when there are warnings or the check failed, on a terminal, without `--force` (cmd/aether/close.go:56-68). Through `$H cli` there is no terminal, so it prints the warnings and closes anyway; read stderr in `cli-transcript.txt`. A session with none (the `demo edit` one here) prints only `session <run-id> merged`.
- A closed session's container is stopped and kept ("asleep"); its branch stays on the server.
- `cloudfield sessions <id>` for a closed session prints a hint naming `aether reopen`; the command people type is `cloudfield reopen` (a product fault reported separately, cmd/aether/runs.go:261).
- Publishing a pull request (`Publish…`, `cloudfield publish`) needs GitHub and is not reachable on this instance. Report it unreachable, never verified.
- Region `Finish` does not show on this instance: it needs a session whose agent reported success (`completable`, web/src/lib/commands.ts:673-675, checked in web/src/routes/run/finish-box.tsx:61), and the `mock` never reports. Close through `More` > `Close session…`, and report the Finish entry point (`Close as merged`, `Mark complete`, `Close anyway`) unreachable for that reason. Its wording is covered by `web/e2e/finish-box.spec.ts` with planted answers.
- Phone: every bullet above except `[`/`]` was driven at `--viewport phone` with taps: the Changes region, its `Review` and file buttons, tab `Changes`, the link, the session header's `More` > `Close session…` > `Cancel` and `Close as merged`, and the CLI. `[` and `]` are unreachable there (README, "Driving conventions"). `Session details` was checked on desktop only.
