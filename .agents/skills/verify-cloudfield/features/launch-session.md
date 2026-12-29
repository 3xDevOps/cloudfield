# Launch a session and watch it work

A member starts an agent on a workspace with a task, from the dashboard or the CLI, then watches it reply and finish its turn in Chat, the sidebar and the board, and from `cloudfield sessions`.

## Sub-features

- `launch-dashboard` launches from `New session` in the sidebar (desktop).
- `launch-phone` launches from the New session page on a phone.
- `launch-cli` launches with `cloudfield session`.
- `launch-watch` shows the session's first reply and a finished turn in Chat.
- `launch-lists` shows the session in the sidebar, the board and `cloudfield sessions`.

## How to get to it (user POV)

- Desktop: `navigation "Cloudfield"` > group `New session` > button `New session`, or press `n` outside a text field. The page `New session` (region `New session`, `&page=launch`) opens in the main area with focus in textbox `Task`.
- Desktop, once an agent and mode are remembered (`useLastLaunch`, `web/src/components/launch/quick-launch.ts`; without both the button is absent): the same group's second button `Launch again: <agent>, <mode>` (`web/src/components/shell/new-run-button.tsx`). Check that `Launch again: mock, Enhanced` starts a session without a task. Do not wait for `pong` until you send a message. For Background mode or an invalid saved selection it opens the New session form instead (`needsTask`).
- Desktop: Escape on the page goes back to the page it was opened from, keeps what it holds as a draft and shows button `Resume new session draft` under New session in the sidebar; `n` or `New session` reopens it with the text. `Cancel` discards it.
- Outside the launch drive: palette command `New session…` (`web/src/lib/commands.ts`), button `New session` on an empty board (`web/src/routes/board/empty-board.tsx`).
- Phone: `navigation "Main navigation"` > button `New session` opens the page `New session`.
- A link with `&new=1&prompt=<text>` opens the page with the task filled in; it does not launch.
- Terminal: `cloudfield session "<task>" --agent mock [--mode enhanced|standard|background] [--no-wait]`. On a normal start here it prints `session <id> running` and returns without waiting for the agent, with or without `--no-wait`; `--no-wait` only makes a launch fail at once instead of waiting when the server has no memory or disk for it (cmd/cloudfield/run.go).
- Watching: the session page (`&run=<id>`), `cloudfield sessions`, `cloudfield sessions <id>`, `cloudfield wait <id>`, `cloudfield logs <id>`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). Use a fresh run without a stand-in or saved choices. Check that New session selects `mock`.
- Run `doctor`. Cloudfield pulls `busybox:1.36` when creating the container if the image is missing. Offline, the dedicated daemon needs it in advance.

- **Drive it.** `$H drive <run> $(dirname $H)/drives/launch-session.ts`, then the same with `--viewport phone`, covers the main sequence below. On a phone it reports `n` unreached (no keyboard), so its last line reads `partial`.
- **Link.** `open('new=1&prompt=<text>')` opens page `New session` with textbox `Task` holding the text; `run.list` does not grow. Do this before any other New session form: a shared prompt waits while a draft exists (web/src/components/launch/shared-prompt.ts). Escape leaves it on desktop and keeps the linked task as a draft, which the next `n` reopens; on a phone tap its `Close` button.
- **Key (desktop).** With focus outside a text field, `n` opens page `New session`; Escape leaves it.
- **Desktop launch.** Click `New session` in `navigation "Cloudfield"`. On the page, combobox `Agent` shows `mock` and combobox `Mode` shows `Enhanced`; the script fills textbox `Task` with `Summarize the README <stamp>` (a base-36 time, so a re-run finds only its own session) and clicks button `Launch` (exact). The session opens in place of the page and a heading named after the task shows.
- **Phone launch.** Tap `New session` in `navigation "Main navigation"`. The page shows combobox `Agent` with `mock` and combobox `Mode` with `Enhanced`; the script fills `Task` with `Summarize the README from a phone <stamp>` and taps `Launch`.
- **First reply.** `log "Chat"` shows `pong` (120 s timeout).
- **A full turn.** The script fills combobox `Message the agent` with `demo` and sends it. Chat shows `The totals now round to cents before they are returned.` and a line matching `^Finished in \d+s$`. Check the folded steps.
- **Second view.** `rpc('run.list')` finds the task; `rpc('run.get', { run_id })` returns `run` with (poll for these fields) `status: 'needs-attention'`, `mode: 'acp'`, `harness: 'mock'` and the baseline workspace. `cli('sessions', id)` prints the lines `status     Waiting`, `reason     turn ended without a report`, `state      needs-attention`, `agent      mock` and `mode       enhanced` (the drive matches each whole line). Read the branch from session details. The default prefix is `cloudfield/` and the first candidate for this task uses its slug alone.
- **Lists.** Desktop: the sidebar region `Sessions` in `navigation "Cloudfield"` has a button whose name holds the task. Phone: `Back`, then `Sessions` in `navigation "Main navigation"`; `main` shows the task. Both: `open('page=board')` (the navigation label is `Home`). Expand **Finished** on a phone. The `Finished` region in `main` lists the task under **Turn ended**. `cloudfield sessions` has a row starting with the id that holds `mock` and `enhanced`.
- **CLI launch.** `$H cli <run> -- cloudfield session "Summarize the README from the CLI <stamp>" --agent mock --no-wait` prints `session <run-id> running`. `cloudfield wait <run-id> --timeout 3m` exits 4 and prints `session <run-id> Waiting: turn ended without a report` and `session <run-id> is parked and waits for a message` (exit 4 is "parked until a message", `cmd/cloudfield/wait.go`). `cloudfield logs <run-id>` exits 0 and includes `pong`. The session page of that id shows `pong`.
- **Proof.** The drive saves `linked-prompt`, `launch-form`, `first-reply`, `turn-finished`, `board-turn-ended`, `cli-session` (`.png` and `.aria.txt`), `values.json` with the run, the CLI launch, `wait` and `logs` output and, on phone, the `unreached` list, `video.webm`, and every CLI call in `cli-transcript.txt`.

## Gotchas

- The launch task is wrapped in session instructions before it reaches the agent, so ordinary tasks get `pong`. A prefix such as the invoice demo can still trigger a script. Send `demo` and other scripted prompts as messages.
- The mock never reports, so a finished turn reads `Turn ended` in the header, `Waiting` in `cloudfield sessions` and `needs-attention` in `run.get` at `run.status`. That is the expected end state here, not a failure. A real agent that reports `success` lands in `Finished`.
- When a turn ends without a report the server may send a report reminder (match `ReportReminderLead` in `internal/coordhooks/guide.go`) and the mock answers `nothing to report`; Chat shows both. A member controlling the session can suppress the reminder (`newCoordReminderAdmission` in `internal/server/svc_coord_wake.go`). Match the reply by content, since it may no longer be the newest row.
- On a phone Enter in the composer adds a new line. Tap button `Send` (exact).
- Standard mode runs the agent's own terminal. The mock speaks ACP on stdin, so a Standard `mock` session shows a silent terminal; use an installed terminal agent for Standard. The harness sets `CLOUDFIELD_FAKE_AGENT` to `sh /workspace/agent.sh` for the `fake` harness.
- On a launch timeout, inspect `server.log` and check the daemon and test image.
