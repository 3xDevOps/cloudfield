# Review changes and close as merged

A member reads what a session changed in its Changes view, then closes the session as merged from the dashboard or the CLI. Closing records the outcome, tries to commit the agent's latest work to the session's branch, then removes the sandbox; check for publication failures. The published branch stays, and `cloudfield pull` fetches it into the local clone.

## Sub-features

- `changes-bar` shows `1 file changed` with the line count in Chat. Expand the list and select a file to open its diff.
- `changes-view` shows the diff in a desktop panel or a phone tab.
- `close-dashboard` closes through `More` > `Close session…` > `Close as merged`.
- `close-cli` closes with `cloudfield close <id> --outcome merged`.
- `close-pull` fetches the kept branch with `cloudfield pull <id>`.

## How to get to it (user POV)

- In Chat, find the `/^1 file changed/` button in the `Changes` region above the message box. Use the `Review` button below the box, in `[data-slot=composer-tray]`.
- On desktop, click the `Changes` button in the `Panels` group. In a session tile, `[` and `]` cycle through the main views only.
- On a phone, tap the `Changes` tab in `Session views`. Both layouts support `&run=<id>&view=changes`.
- Close: header button `More` (exact) > menuitem `Close session…` > dialog `Close this session?` > `Close as merged`, `Close as abandoned` or `Cancel`. Another entry point: the same command `Close session…` in the command palette. A finished session can also show region `Finish`: a row button `Finished / <fact>` that opens its detail, then `Close as merged` (only when the session's work is merged), `Mark complete`, `Close anyway`, or `Close anyway…`, which opens alertdialog `Close this session anyway?`.
- Terminal: `cloudfield close <session-id> --outcome completed|merged|abandoned [--force]`, `cloudfield close --all-finished [--force]`, `cloudfield sessions <session-id>`, `cloudfield pull <session-id>`. Test batch or forced closure only in a disposable run after checking every affected session.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), plus a running Enhanced `mock` session showing `pong` (see [message-and-permission](message-and-permission.md) for the setup call).

- **Make a change.** Send `demo edit`. When the turn ends, region `Changes` shows button `/^1 file changed/` containing `+3`.
- **Review.** Press Enter on that button. Check that it expands (`aria-expanded="true"`). Click the row with title `src/billing.js` and look for `Math.round((a + b) * 100) / 100` in the diff. On desktop, the `Changes` region with a `Close Changes` button is the panel. Close the diff to return to Chat. Reopen it from `Review`, then try the desktop panel button or phone tab from Chat. Check the direct link with `open('run=' + id + '&view=changes')`.
- **Close from the dashboard.** In `page.locator('header').filter({ hasText: task })`, click button `More` (exact), then menuitem `Close session…`, then in dialog `Close this session?` button `Close as merged` (exact; it reads `Checking…` until the close check returns). `Cancel` closes the dialog and leaves the session as it was. Until the end finishes, the session reads `Closing` with a line starting `Closing…` (for example `Saving work to <branch>` or `Removing the sandbox`) and the terminal strip `Closing / read-only`; then the header shows `Merged`, complementary `Session details` (desktop) contains `Last reasonClosed`, and region `Changes` is gone from Chat.
- **Close from the CLI.** On another session, run `$H cli <run> -- cloudfield close <run-id> --outcome merged`. It prints `session <run-id> merged` and exits 0, or, when cleanup is still running, `session <run-id> ending: <step>; the server finishes it, and cloudfield sessions <run-id> shows the outcome`.
- **Second view.** Run `$H cli <run> -- cloudfield sessions <run-id>`. Ignore column spacing and check for `status` = `Merged`, `reason` = `closed` and `state` = `merged`. Check that `rpc('run.get', { run_id })` returns `run.status: 'merged'`.
- **Pull.** Read `run.branch`, then use `$H cli <run> -- cloudfield pull <run-id>`. On the baseline clone expect `Branch <branch> is ready. Switch with: git -C <run>/repos/project switch <branch>`. As the clone owner, check `git -C <run>/repos/project log --stat <branch>` for `cloudfield: <task>` adding `src/billing.js`.
- **Proof.** `shot` the diff, the close dialog and the closed header; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- Shoot the Changes region before closing: a merged or abandoned session no longer shows it (`web/src/routes/run/changes-bar.tsx`).
- For a single session, `cloudfield close` prints warnings on stderr. On a terminal without `--force`, any warning prompts `Close anyway? [y/N]` for `merged` or `abandoned`. For `completed`, only the session’s own pull request and unmerged work warnings skip the prompt. A subsession warning still prompts. A failed check also prompts unless the server lacks the check method. By default `$H cli` uses pipes and proceeds without prompting. Check `cli-transcript.txt` for warnings and publication failures.
- A close removes the session's container once its work is committed, and its checkout too unless the checkout holds work the branch lacks; the branch stays on the server. Look for `Checkout kept`, `Branch not published` or a count of unpublished branches. If you can close the session and the failure allows a retry, look for `Publish again` after shutdown. `Discard…` opens `Discard this session’s kept checkout?` (docs/failure-handling.md, "A kept checkout").
- The Changes view can offer `Publish…` before you close. Opening a pull request needs GitHub, including from `cloudfield publish`. Report that step as unreachable on this instance.
- Region `Finish` does not show on this instance: it needs a session whose agent reported success (`completable`, web/src/lib/commands.ts, checked by `FinishBox` in web/src/routes/run/finish-box.tsx), and the `mock` never reports. Close through `More` > `Close session…`, and report the Finish entry point (`Close as merged`, `Mark complete`, `Close anyway`, `Close anyway…`) unreachable for that reason. Its wording is covered by `web/e2e/finish-box.spec.ts` with planted answers.
- Phone: use `--viewport phone`. Tap the separate `Review` button, the file buttons in the Changes region, the `Changes` tab and the link. Test `More` > `Close session…` > `Cancel` before `Close as merged`. Exclude `[` and `]` from touch-only proof.
