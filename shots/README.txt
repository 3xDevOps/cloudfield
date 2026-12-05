Screenshots for PR #2067 (fix/answer-close-of-sleeping-session): the dashboard's
"Close session…" dialog ("Close this session?") for a session whose run.close_check
answer carries a cleanup_pending warning with a boot_error.

Files
  main-close-desktop.png  origin/main e7a031962f9d4b6c5a98182dcb795479dec7b077, 1440x900
  main-close-390.png      origin/main, 390x844 CSS px (Pixel 7 descriptor, scale 2.625 -> 1024x2216 PNG)
  fix-close-desktop.png   origin/fix/answer-close-of-sleeping-session 1a2e8a06b3bfb3c3ef945b5415f87a9882da1131, 1440x900
  fix-close-390.png       same branch, 390x844 CSS px (1024x2216 PNG)
All dark mode (Playwright colorScheme: 'dark'), headless Chromium 1243.

How
1. Two detached worktrees: /tmp/shots2067/main (origin/main) and
   /tmp/shots2067/branch (origin/fix/answer-close-of-sleeping-session).
2. `make build` in each (bun install + next build of web/, then go build of
   aether-server, aether, aether-edge into dist/), so each binary embeds its
   own dashboard.
3. A scratch Playwright spec, web/e2e/shots2067.spec.ts, plus a config
   web/shots.config.ts (two projects: desktop 1440x900; "390" = Pixel 7 with
   viewport 390x844; both dark), copied into each worktree and run with
   `bunx playwright test -c shots.config.ts shots2067.spec.ts`. Not committed.
   It uses the repo's e2e fixtures: a real aether-server and a real
   `aether gui` gateway from dist/, a test member "alice" (shown as admin) and
   a seeded test repo/workspace "shop". No Docker, no agent CLI.
4. The spec opens the session page, clicks the header's More -> "Close
   session…", waits for "Close as merged" to be enabled (check answered), and
   screenshots the page. It also logged the text of the dialog's
   "What closing affects" list:
   main: "... stopped while restoring. Closing anyway does not capture the work
         in its VM; the VM and its disk stay until a later try captures it or
         the session is deleted."
   fix:  "... stopped while restoring. Closing anyway discards it, then boots
         the VM from its disk to commit the work there."

Stand-ins (stubbed in the browser with page.route, as web/e2e/finish-box.spec.ts does)
- run.close_check: answered with one warning
  {kind: cleanup_pending, detail: B, boot_error: B}, merged_pull_request false,
  where B = "the saved memory of this session cannot be loaded and will be
  discarded; work not committed in it is lost. The load failed: vm runtime: VM
  run-proof01 stopped while restoring". The server did not produce this answer.
- The session itself: run.list / run.get answer a planted session run-proof01
  ("Add retry to the nightly export job", finished, review ready, asleep 25
  minutes, asleep_saved true, branch cloudfield/run-proof01). run.seen answers {}.
  It does not exist on the server, so the page behind the dialog shows the
  server's real "store: not found" errors for calls about it (dev.terminal.list,
  run.room.status, run.room.list, run.held, subsessions). Those are artifacts
  of the stand-in, not of the PR.
- Times ("Asleep since ...") are relative to the run time.

Also visible
- Desktop shots show the session page's Finish box under the dialog. It renders
  the same warning without acknowledging: main appends "Cleanup keeps retrying
  after the close; the sandbox may stay until it succeeds."; the branch shows
  the boot error sentence alone. That is the PR's other branch of the same
  code (close-warnings.tsx), shown here incidentally.

Teardown: the fixtures stopped the server and gateway they started; no
process from /tmp/shots2067 was left running. Nothing was committed or pushed.
