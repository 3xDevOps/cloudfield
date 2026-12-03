# Demo recording

The README's demo GIF is 77 frames (83 at 200 ms before sharp merged
identical neighbours), with a 2.4 s last frame (18.8 s), 1100x619, 2.0 MB. It is not in the repository: it lives on the orphan branch
`assets/readme-demo` and the README links it by commit, as
[Pictures for a pull request](../testing.md#pictures-for-a-pull-request)
describes. A new recording is a new commit on that branch plus the new link in the
README; the old picture stays reachable.

## What it shows

Test data only, dark mode, on a private instance with the `mock` agent. The
agent is scripted, so every take is the same:

1. **Board**: the empty Board, then `New session` in the sidebar and a task
   typed into the dialog (`Round invoice totals to cents`), then `Launch`.
   The member is `Dana`.
2. **Question**: the chat message `ask permission` raises a permission card
   for `rm -rf build` and the sidebar shows `Needs you`; the card is held for
   3 s, then `Allow` is clicked.
3. **Result**: the chat message `demo edit` makes the mock show reading two
   files and running `npm test`, then write `src/billing.js` in the session's
   checkout. Only that write is real; the reads and the test output are
   scripted. The GIF ends on its summary with the
   code block and the `1 file changed +3` bar expanded to `billing.js`, held
   for 2.4 s.

The Changes tab is not shown: the `busybox:1.36` stand-in image has no `git`,
so the tab prints `git exited 127` above the diff.

## Recording

1. For the shoot only, change `name: 'mock'` to `name: 'agent'` in the
   `agent.register` call in `.agents/skills/verify-cloudfield/cfv.ts`, so the
   permission card reads `agent wants to run a command`. Do it before
   `launch`: `launch` registers the agent. `doctor` then fails its `mock`
   check, so skip it. Do not commit the edit.
2. Start a private instance with the
   [verify-cloudfield skill](../../.agents/skills/verify-cloudfield/SKILL.md):
   `make build` (with the session's `AETHER_*` variables removed), then
   `$H launch`, with `H=.agents/skills/verify-cloudfield/control-cloudfield`.
   A fresh instance keeps the Board empty. Its test member is `alice` and
   its workspace `project`; workspaces have no rename.
3. Record the flow:

   ```sh
   $H drive <run> $(dirname $H)/drives/readme-demo.ts
   ```

   [`drives/readme-demo.ts`](../../.agents/skills/verify-cloudfield/drives/readme-demo.ts)
   renames the member `Dana` with `member.rename`, sets
   `document.documentElement.style.zoom = '1.3'` so the text stays readable at
   the README's width, dismisses the Docker banner, closes the Details panel
   if it is open, and follows the steps above. It waits for each turn to end
   (`Interrupt the agent` hidden) before the next message. The launch reply
   `pong` can be followed by the report reminder turn (`Report your state with
   aether_report ...`, answered `nothing to report`; text in
   `internal/coordhooks/guide.go` `ReportReminder`, answer in
   `internal/acphost/acpmock/acpmock.go`). Cut those frames if it shows: the
   permission card fills the chat, so the reminder rows are out of frame while
   it is up, and the GIF cuts the stretches before and after it.
4. The drive prints its evidence directory,
   `/tmp/cloudfield-verify-evidence-<uid>/<cfv-XXXXXX>/readme-demo-desktop/`,
   and writes `video.webm` there. Turn it into frames and a GIF with the
   commands in [testing.md](../testing.md#pictures-for-a-pull-request),
   reading `<that directory>/video.webm` in place of
   `/tmp/pictures/*desktop/video.webm`, and writing the GIF to
   `<that directory>/flow.gif` in place of `/tmp/pictures/flow.gif`. If the
   `ffmpeg-*` glob matches more than one cached version, name one that
   decodes the video: in the proof run `ffmpeg-1011` did and `ffmpeg-1013`
   had no vp8 decoder. Keep the frames of the stretches to show and drop the
   rest; the agent's own output is never sped up. The container start after `Launch` and the pauses between turns are
   cut. Pass `delay` as one entry per frame, 200 ms each and longer on a frame
   to hold it: a single number sets only the first frame. Resize to 1100 px
   wide and pass `colours: 256`, `dither: 0.5`, `interFrameMaxError: 6` and
   `interPaletteMaxError: 0`: each frame then gets its own palette, which keeps
   the held last frame's colours (lower palette limits turned the green online
   dot and the red `-0` grey).
5. `$H cleanup <run>`, then revert the `cfv.ts` edit (`git checkout --
   .agents/skills/verify-cloudfield/cfv.ts`).

## Budget

Keep the GIF under 5 MB, ideally under 3, and at most 100 frames. It loads on
every visit to the repo front page. Levers, in the order to reach for them:
cut frames, resize below 1100 px.

## Restoration verification captures

These screenshots are browser verification evidence, not the live-agent demo
described above:

- `run-map-restored.png`: the actual Board, session cards and store with
  deterministic fixture sessions, including subsessions, a paused session
  and a failed session. No live gateway was connected.
- `launch-splash.png`: the launch splash at rest, 2000ms after its first
  paint, at 1280x800 in dark mode. Playwright's clock held the timers and the
  canvas; no gateway answered, so the splash stayed up until its 2500ms cap.
- `launch-splash-lifecycle.png`: 27 browser checkpoints covering the minimum
  display time, timeout, fade, session reuse, reduced motion and storage
  failures. The desktop bridge and startup failures were injected; this was
  not a native Electron test.
