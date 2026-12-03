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
3. **Result**: the chat message `demo edit` makes the mock read two files, run
   `npm test` and edit `src/billing.js`. The GIF ends on its summary with the
   code block and the `1 file changed +3` bar expanded to `billing.js`, held
   for 2.4 s.

The Changes tab is not shown: the `busybox:1.36` stand-in image has no `git`,
so the tab prints `git exited 127` above the diff.

## Recording

1. Start a private instance with the
   [verify-cloudfield skill](../../.agents/skills/verify-cloudfield/SKILL.md):
   `make build` (with the session's `AETHER_*` variables removed), then
   `control-cloudfield launch`. A fresh instance keeps the Board empty. The
   test member is `alice`; the script renames it with `rpc('member.rename',
   { display_name: 'Dana' })`. Workspaces have no rename, so the workspace
   stays `project`. For the shoot only, change `name: 'mock'` to
   `name: 'agent'` in the `agent.register` call in
   `.agents/skills/verify-cloudfield/cfv.ts` so the permission card reads
   `agent wants to run a command`; `doctor` then fails its `mock` check, so
   skip it. Revert the edit afterwards and do not commit it.
2. Run one Playwright script with `control-cloudfield drive <run> <script>`.
   It records `video.webm` in dark mode at 1280x720, sets
   `document.documentElement.style.zoom = '1.3'` so the text stays readable at
   the README's width, dismisses the Docker banner, closes the Details panel
   if it is open, and follows the steps above with the roles and prompts from
   the skill's `features/launch-session.md` and `features/message-and-permission.md`.
   Wait for the previous turn to end (`Interrupt the agent` hidden) before
   each message. The launch reply `pong` can be followed by the report
   reminder turn (`Report your state with aether_report ...`, answered
   `nothing to report`; text in `internal/coordhooks/guide.go`
   `ReportReminder`, answer in `internal/acphost/acpmock/acpmock.go`). Cut
   those frames if it shows: the permission card fills the chat, so the
   reminder rows are out of frame while it is up, and the GIF cuts the
   stretches before and after it.
3. Turn the video into frames and a GIF with the commands in
   [testing.md](../testing.md#pictures-for-a-pull-request): `ffmpeg -r 5`
   from Playwright's cache, then `sharp`. Keep the frames of the stretches
   to show and drop the rest; the agent's own output is never sped up. The
   container start after `Launch` and the pauses between turns are cut.
   Pass `delay` as one entry per frame, 200 ms each and longer on a frame to
   hold it: a single number sets only the first frame. Resize to 1100 px wide and pass `colours: 256`,
   `dither: 0.5`, `interFrameMaxError: 6` and `interPaletteMaxError: 0`:
   each frame then gets its own palette, which keeps the held last frame's
   colours (lower palette limits turned the green online dot and the red
   `-0` grey).
4. `control-cloudfield cleanup <run>`.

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
