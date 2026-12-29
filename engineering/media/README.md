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

1. At `84ea0fb1b` the task was the mock's `PromptDemoAsk` in
   `internal/acphost/acpmock/acpmock.go`. A prompt that starts with it plays
   the demo turn and asks permission to run `npm test` before the test step,
   so it works as the launch task, which reaches the agent wrapped in session
   instructions. PR #1691 merged in `4aeec00f5`.
2. For the shoot only, change `name: 'mock'` to `name: 'agent'` in the
   `agent.register` call in `.agents/skills/verify-cloudfield/cfv.ts`, so the
   permission card reads `agent wants to run a command`. Do it before
   `launch`, which registers the agent. The alias breaks the `doctor`
   check for `mock`. Keep the original name for verification. For the shoot, seed the repository the instance
   pushes: right after `const repo = await seedRepo(...)` in the `stack`
   function, write `src/billing.js` as the mock's `oldText`,
   `export function total(a, b) {\n  return a + b\n}\n`, and `git add -A` and
   `git commit` it in `repo` (`<run>/repos/project`, inside the run directory).
   The session then starts from a tree that has the file, so the Changes bar
   shows `M billing.js +1 -1`, the same counts as the `Edited src/billing.js`
   line; without it the file is new and the bar shows `A billing.js +3 -0`.
   Do not commit the edit.
3. Start a private instance with the
   [verify-cloudfield skill](../../.agents/skills/verify-cloudfield/SKILL.md):
   `make build` (with inherited session variables
   removed), then
   `$H launch`, with `H=.agents/skills/verify-cloudfield/control-cloudfield`.
   A fresh instance keeps the Board empty. Its test member is `alice` and
   its workspace `project`; workspaces have no rename.
4. Set `run` to the run directory printed by `launch`. Record the flow.

   ```sh
   $H drive "$run" "$(dirname "$H")/drives/readme-demo.ts"
   ```

   [`drives/readme-demo.ts`](../../.agents/skills/verify-cloudfield/drives/readme-demo.ts)
   renames the member `Dana` with `member.rename`, sets
   `document.documentElement.style.zoom = '1.3'` so the text stays readable at
   the README's width, hides the toast area (the `Session launched` toast does
   not time out in the recording), asks the page for reduced motion, dismisses
   the Docker banner, waits 2 s after the dialog opens for its agent list to
   load, hides the Board behind the open dialog so its empty-state text does
   not poke out beside it, hovers `Allow` and `Launch` for 0.3 to 0.4 s before clicking, waits 0.6 s on
   the card and 0.8 s after typing (the card hold and the typed task are held in the GIF, not in
   the recording), closes the Details panel if it is open, and at the end expands the `1 file changed` bar and scrolls the chat so the
   task message, the answer and the file all show. The composer shows the
   fixture's model, `Fable 5.1`, unless the session starts on another. The
   dialog's model list offers only `Agent default`, but it takes a model id:
   entering `default` starts the session on the model the composer shows as
   `Default (recommended)`. The permission card replaces the composer while it
   waits, so there is no later point to change the model without cutting the
   test run. The report reminder turn (answered `nothing to report`;
   reminder in `internal/coordhooks/guide.go`
   `ReportReminder`, answer in `internal/acphost/acpmock/acpmock.go`) can
   follow the turn; the notes report none in that take. Cut those frames if it
   shows.
5. The drive prints its evidence directory,
   `/tmp/cloudfield-verify-evidence-<uid>/<cfv-XXXXXX>/readme-demo-desktop/`,
   and writes `video.webm` there. Turn it into frames and a GIF with the
   commands in [testing.md](../testing.md#pictures-for-a-pull-request),
   reading `<that directory>/video.webm` in place of
   `/tmp/pictures/*desktop/video.webm`, and writing the GIF to
   `<that directory>/flow.gif` in place of `/tmp/pictures/flow.gif`. If the
   `ffmpeg-*` glob matches more than one cached version, name one that
   decodes the video: in the proof run `ffmpeg-1011` did and `ffmpeg-1013`
   had no vp8 decoder. Keep the frames of the stretches to show and drop the
   rest; the agent's own output is never sped up. The container start after
   `Launch`, the pauses between turns, the dialog's loading and the model pick
   are cut, and the person's typing is shown at every third frame. The last frame is
   the drive's own `result` screenshot, not a video frame. Drop frames
   where the session header has not caught up with the timeline: after `Allow`
   it can still read `Permission requested` for a frame or two, while the
   card is up it can already read `Running npm test`, and it lags `Running
   npm test` after the command has finished. Pass `delay` as one
   entry per frame, 200 ms each and longer on a frame to hold it.
   Resize to 1100 px wide and pass
   `colours: 256`, `dither: 0.5`, `interFrameMaxError: 6` and
   `interPaletteMaxError: 0` to limit palette reuse. The recording notes credit these settings for
   the held last frame's colours (lower palette limits turned the green online
   dot and the red `-0` grey). Faint rectangles left over from a closed card
   or dialog come from the video, not the encoder: decoding the GIF and
   comparing every pixel with the source frames gave the same few dozen
   differing pixels at `interFrameMaxError` 0 (3.3 MB) and 6 (1.6 MB) on an
   earlier take's frames, so
   pick frames without them.
6. Use `$H cleanup "$run"` for the test instance. Undo only the
   temporary edits in `cfv.ts`.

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
