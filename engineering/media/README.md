# Demo recording

The README at `84ea0fb1b` linked the demo by asset commit
`313d7c52c62cce17f5a4878886fd7449c82a5506`. Commit `966ad7de9`
removed the link. The [original recording notes](https://github.com/cloudfield-ai/cloudfield/blob/c226289e5081dc81d0cc6499310be86eb19a544b/engineering/media/README.md)
report 25 separate frames,
14.4 s, 1100x619, 1.1 MB and a 3.8 s final hold on `assets/readme-demo`.
Attach PR screenshots directly to the description. Never push them to the asset branch. See
[Pictures for a pull request](../testing.md#pictures-for-a-pull-request).

## What it shows

The recording notes describe test data only, dark mode, on a private instance with the `mock` agent. The
agent is scripted, but UI timing varies.

1. **Board**: the empty Board for 1.5 s, then `New session` in the sidebar, the
   task `Round invoice totals to cents and keep the tests passing.` typed into
   the dialog, the model id `default` entered, then `Launch`. The member is
   `Dana`.
2. **Plan, reads and edit**: the session opens, and the mock shows a thought,
   a plan (`Read the billing module`, `Round totals to cents`, `Run the
   tests`), reads of `src/billing.js` and `test/billing.test.js` held for
   1.2 s, then `Editing src/billing.js` for 1.2 s. The edit is written to the session's
   checkout at this step, before the ask.
3. **Question**: the mock asks to run `npm test`; the sidebar shows `Needs
   you`, the card is held for 1.5 s, then `Allow` is hovered for 0.4 s and clicked.
4. **Result**: the mock simulates `npm test` and reports a pass (1.5 s, of which the GIF keeps 0.4 s). A closing thought
   moves the header off `Running npm test`, and the answer streams once no
   tool call is running. The dashboard lists the running row above `Allowed
   once` and starts its timer when the request arrives, so the first frame kept reads
   1 s in the recorded take. Only the write to `src/billing.js` is real; the reads and the test
   output are scripted. The GIF ends on the task message, the answer saying
   `npm test` passes, and the `1 file changed +1 -1` bar expanded to `M billing.js src +1 -1`,
   held for 3.8 s.

The recording notes omit the Changes tab and report that the `busybox:1.36` stand-in image has no `git`,
so the tab printed `git exited 127` above the diff.

## Recording

The [demo drive](../../.agents/skills/verify-cloudfield/drives/readme-demo.ts)
currently stops before it can enter the task. It hides `main`, which
contains the **New session** page and its **Task** field. The resulting
`video.webm` is incomplete. [Issue #3538](https://github.com/cloudfield-ai/cloudfield/issues/3538)
tracks the fix.

The original recording used the mock’s `PromptDemoAsk` turn. The test
repository already contained `src/billing.js`, so the recording shows one
line replaced. If the file is missing, the same edit adds a three-line
file. The original recording notes above cover the setup and frame timing.

## Budget

For a replacement, keep the GIF under 5 MB, ideally under 3, and at
most 100 frames. Cut frames first, then resize below 1100 px.

## Restoration verification captures

These screenshots are browser verification evidence, not the scripted demo
described above:

- `run-map-restored.png` shows the historical Board map with fixture
  runs, swarm workers, a paused run and a failed run. The capture
  reports no gateway.
- `launch-splash.png`: the recorded launch splash at rest, 2000ms after its first
  paint, at 1280x800 in dark mode. Playwright's clock held the timers and the
  canvas; no gateway answered, so the splash stayed up until its 2500ms cap.
- `launch-splash-lifecycle.png`: 27 reported browser checkpoints covering the minimum
  display time, timeout, fade, session reuse, reduced motion and storage
  failures. The desktop bridge and startup failures were injected; this was
  not a native Electron test.
