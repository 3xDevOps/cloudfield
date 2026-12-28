# Review changes and close as merged

A member reads what a session changed in its Changes view, then closes the session as merged from the dashboard or the CLI. Closing records the outcome, commits the agent's latest work to the session's branch, then removes the sandbox; the branch stays, and `cloudfield pull` fetches it into the local clone.

## Sub-features

- `changes-bar` shows `1 file changed` with the line count in Chat; it expands to the file list, and a file opens in the Changes tab.
- `changes-view` shows the diff in the `Changes` tab or at `&view=changes`.
- `close-dashboard` closes through `More` > `Close session…` > `Close as merged`.
- `close-cli` closes with `cloudfield close <id> --outcome merged`.
- `close-pull` fetches the kept branch with `cloudfield pull <id>`.

## How to get to it (user POV)

- Session page: region `Changes` (exact) in Chat with button `/^1 file changed/` and button `Review` (opens the Changes tab); tab `Changes` in tablist `Session views`; link `&run=<id>&view=changes`; `[` and `]` step through the views (from `Changes`, `[` selects `Terminal`).
- Close: header button `More` (exact) > menuitem `Close session…` > dialog `Close this session?` > `Close as merged`, `Close as abandoned` or `Cancel`. Not yet driven: the same command `Close session…` in the command palette. A finished session can also show region `Finish`: a row button `Finished · <fact>` that opens its detail, then `Close as merged` (only when the session's work is merged), `Mark complete`, `Close anyway`, or `Close anyway…`, which opens alertdialog `Close this session anyway?`.
- Terminal: `cloudfield close <session-id> --outcome merged|abandoned [--force]`, `cloudfield sessions <session-id>`, `cloudfield pull <session-id>`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), plus a running Enhanced `mock` session showing `pong` (see [message-and-permission](message-and-permission.md) for the setup call).

- **Make a change.** Send `demo edit`. When the turn ends, region `Changes` shows button `/^1 file changed/` containing `+3`.
- **Review.** Press Enter on that button: it expands (`aria-expanded="true"`) to a list with `billing.js` and `Review`. Click the button named `/billing\.js/` in the region: tab `Changes` is selected and tabpanel `Changes` shows `Math.round((a + b) * 100) / 100`. The region's button `Review`, the tab `Changes` in tablist `Session views` and `open('run=' + id + '&view=changes')` reach the same view.
- **Close from the dashboard.** In `page.locator('header').filter({ hasText: task })`, click button `More` (exact), then menuitem `Close session…`, then in dialog `Close this session?` button `Close as merged` (exact; it reads `Checking…` until the close check returns). `Cancel` closes the dialog and leaves the session as it was. Until the end finishes, the session reads `Closing` with a line `Closing… <step>.` (`Saving work`, then `Removing the sandbox`) and the terminal strip `Closing · read-only`; then the header shows `Merged`, complementary `Session details` (desktop) contains `Last reasonClosed`, and region `Changes` is gone from Chat.
- **Close from the CLI.** On another session, run `$H cli <run> -- cloudfield close <run-id> --outcome merged`. It prints `session <run-id> merged` and exits 0, or, when the end still runs after 20 seconds, `session <run-id> ending: <step>; the server finishes it, and cloudfield sessions <run-id> shows the outcome`.
- **Second view.** `$H cli <run> -- cloudfield sessions <run-id>` prints `status     Merged`, `reason     closed`, `state      merged`; `rpc('run.get', { run_id })` answers `status: 'merged'`.
- **Pull.** `$H cli <run> -- cloudfield pull <run-id>` fetches `cloudfield/run-<slug>-<id>`; it prints `Branch cloudfield/run-<slug>-<id> is ready. Switch with: git -C <run>/repos/project switch ...`. `sudo git -C <run>/repos/project log --stat <branch>` (the clone is root's when the run used root) shows a commit `cloudfield: <task>` adding `src/billing.js`.
- **Proof.** `shot` the diff, the close dialog and the closed header; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- Shoot the Changes region before closing: a merged or abandoned session no longer shows it (`web/src/routes/run/changes-bar.tsx`).
- `cloudfield close` lists warnings (open pull request, unmerged commits) on stderr before it closes, and asks `Close anyway? [y/N]` only when there are warnings or the check failed, on a terminal, without `--force` (cmd/cloudfield/close.go:56-68). Through `$H cli` there is no terminal, so it prints the warnings and closes anyway; read stderr in `cli-transcript.txt`. A session with none (the `demo edit` one here) prints only `session <run-id> merged`.
- A close removes the session's container once its work is committed, and its checkout too unless the checkout holds work the branch lacks; the branch stays on the server. A kept checkout shows a `Branch not published` box with `Resume` and `Discard…`; `Discard…` opens dialog `Discard this session’s kept checkout?` (docs/failure-handling.md, "A kept checkout").
- Publishing a pull request (`Publish…`, `cloudfield publish`) needs GitHub and is not reachable on this instance. Report it unreachable, never verified.
- Region `Finish` does not show on this instance: it needs a session whose agent reported success (`completable`, web/src/lib/commands.ts:674-677, checked in web/src/routes/run/finish-box.tsx:62), and the `mock` never reports. Close through `More` > `Close session…`, and report the Finish entry point (`Close as merged`, `Mark complete`, `Close anyway`, `Close anyway…`) unreachable for that reason. Its wording is covered by `web/e2e/finish-box.spec.ts` with planted answers.
- Phone: every bullet above except `[`/`]` was driven at `--viewport phone` with taps: the Changes region, its `Review` and file buttons, tab `Changes`, the link, the session header's `More` > `Close session…` > `Cancel` and `Close as merged`, and the CLI. `[` and `]` are unreachable there (README, "Driving conventions"). `Session details` was checked on desktop only.
