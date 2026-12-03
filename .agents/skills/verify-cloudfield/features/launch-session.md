# Launch a session and watch it work

A member starts an agent on a workspace with a task, from the dashboard or the CLI, then watches it reply and finish its turn in Chat, the sidebar and the board, and from `cloudfield sessions`.

## Sub-features

- `launch-dashboard` launches from `New session` in the sidebar (desktop).
- `launch-phone` launches from the bottom sheet on a phone.
- `launch-cli` launches with `cloudfield session`.
- `launch-watch` shows the session's first reply and a finished turn in Chat.
- `launch-lists` shows the session in the sidebar, the board and `cloudfield sessions`.

## How to get to it (user POV)

- Desktop: `navigation "Cloudfield"` > group `New session` > button `New session`, or press `n` outside a text field. The dialog `New session` opens.
- Desktop, once an agent and mode are remembered (`useLastLaunch`, `web/src/components/launch/quick-launch.ts`; without both the button is absent; the drive's ARIA snapshots lack it before the first launch on a fresh instance and hold it after): the same group's second button `Launch again: <agent>, <mode>` (`web/src/components/shell/new-run-button.tsx`). Driven for `Launch again: mock, Enhanced`: it launches at once with no task, opens an `Untitled session` and toasts `Session launched`. With no task the mock has nothing to answer, so no `pong` shows. Source only, not yet driven: for a remembered Background mode it opens the New session form instead (`needsTask`).
- Desktop: Escape on the dialog keeps what it holds as a draft and shows button `Resume new session draft` beside the sidebar; `n` or `New session` reopens it with the text. `Cancel` discards it.
- Not yet driven: palette command `New session…` (`web/src/lib/commands.ts`), button `New session` on an empty board (`web/src/routes/board/empty-board.tsx`).
- Phone: `navigation "Main navigation"` > button `New session` opens the sheet `New session`.
- A link with `&new=1&prompt=<text>` opens the dialog with the task filled in; it does not launch.
- Terminal: `cloudfield session "<task>" --agent mock [--mode enhanced|standard|background] [--no-wait]`. It prints `session <id> running` and returns without waiting for the agent, with or without `--no-wait`; `--no-wait` only makes a launch fail at once instead of waiting when the server has no memory or disk for it (cmd/aether/run.go).
- Watching: the session page (`&run=<id>`), `cloudfield sessions`, `cloudfield sessions <id>`, `cloudfield wait <id>`, `cloudfield logs <id>`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). Agent `mock` is the only installed agent, so the dialog selects it.
- Docker answers (`doctor`); the first session pulls `busybox:1.36` if missing.

- **Drive it.** `$H drive <run> $(dirname $H)/drives/launch-session.ts`, then the same with `--viewport phone`, drives every bullet below in order. On a phone it reports `n` unreached (no keyboard), so its last line reads `partial`.
- **Link.** `open('new=1&prompt=<text>')` opens dialog `New session` with textbox `Task` holding the text; `run.list` does not grow. Do this before any other New session form: a shared prompt waits while a draft exists (web/src/components/launch/shared-prompt.ts). Escape closes it on desktop and keeps the linked task as a draft, which the next `n` reopens; on a phone tap the sheet's `Close` button.
- **Key (desktop).** With focus outside a text field, `n` opens dialog `New session`; Escape closes it.
- **Desktop launch.** Click `New session` in `navigation "Cloudfield"`. In the dialog, radio `mock` in radiogroup `Agent` and radio `Enhanced` in radiogroup `Mode` are checked; the script fills textbox `Task` with `Summarize the README <stamp>` (a base-36 time, so a re-run finds only its own session) and clicks button `Launch` (exact). The dialog closes and a heading named after the task shows.
- **Phone launch.** Tap `New session` in `navigation "Main navigation"`. The sheet shows combobox `Agent` with `mock` and button `More options · Enhanced`; the script fills `Task` with `Summarize the README from a phone <stamp>` and taps `Launch`.
- **First reply.** `log "Chat"` shows `pong` (up to 120 s on a cold daemon; about 1 s once warm).
- **A full turn.** The script fills combobox `Message the agent` with `demo` and sends it. Chat shows `The totals now round to cents before they are returned.` and a line matching `^Finished in \d+s$`; the steps fold into a button starting `Read 2 files, ran 1 command and edited 1 file`.
- **Second view.** `rpc('run.list')` finds the task; `rpc('run.get', { run_id })` answers (poll) `status: 'needs-attention'`, `mode: 'acp'`, `harness: 'mock'` and the baseline workspace. `cli('sessions', id)` prints the lines `status     Waiting`, `reason     turn ended without a report`, `state      needs-attention`, `agent      mock` and `mode       enhanced` (the drive matches each whole line), and the branch `cloudfield/run-<task slug>-<id>`.
- **Lists.** Desktop: the sidebar region `Sessions` in `navigation "Cloudfield"` has a button whose name holds the task. Phone: `Back`, then `Sessions` in `navigation "Main navigation"`; `main` shows the task. Both: `open('page=board')` (a phone's bottom bar has no `Board` button), and `page.getByRole('main').getByRole('region', { name: 'Working', exact: true })` holds a heading named after the task: a mock session whose turn ended (`Turn ended`) stays in `Working`. `cloudfield sessions` has a row starting with the id that holds `mock` and `enhanced`.
- **CLI launch.** `$H cli <run> -- cloudfield session "Summarize the README from the CLI <stamp>" --agent mock --no-wait` prints `session <run-id> running`. `cloudfield wait <run-id> --timeout 3m` exits 4 and prints `session <run-id> Waiting: turn ended without a report` and `session <run-id> is parked and waits for a message` (exit 4 is "parked until a message", `cmd/aether/wait.go`). `cloudfield logs <run-id>` exits 0 and prints the conversation: `user: <task>` wrapped in session instructions, then `pong`. The session page of that id shows `pong`.
- **Proof.** The drive saves `linked-prompt`, `launch-form`, `first-reply`, `turn-finished`, `board-working`, `cli-session` (`.png` and `.aria.txt`), `values.json` with the run, the CLI launch, `wait` and `logs` output and the `unreached` list, `video.webm`, and every CLI call in `cli-transcript.txt`.

## Gotchas

- The launch task is wrapped in session instructions before it reaches the agent, so the mock answers `pong` to it whatever it says. Send `demo` and other scripted prompts as messages.
- The mock never reports, so a finished turn reads `Turn ended` in the header, `Waiting` in `cloudfield sessions` and `needs-attention` in `run.get`. That is the expected end state here, not a failure. A real agent reports `success` and lands in `Finished`.
- `cloudfield wait` prints a hint naming `aether message`; people type `cloudfield message` (the same product fault as the other `aether` hints, cmd/aether/wait.go:303).
- When a turn ends without a report the server may send a report reminder (`Report your state with aether_report ...`; `internal/scheduler/acp_turn.go`) and the mock answers `nothing to report`; Chat shows both. It came after the reply to the launch task of every session launched with one, from the dashboard with its page open or from the CLI, and after a permission answered from the Needs you page. Once a drive had sent from the session's composer, `server.log` read `the report reminder was not sent ... a member controls the session` instead. A session launched without a task (`Launch again`) gets its first reply to a composer message, so by the source (`internal/server/svc_coord_wake.go`) no reminder follows it; not driven. So read the reply to a launch task, and any result of a turn that ended before someone sent from the composer, from a row that contains it, not from the newest row.
- On a phone Enter in the composer adds a new line. Tap button `Send` (exact).
- Standard mode runs the agent's own terminal. The mock speaks ACP on stdin, so a Standard `mock` session shows a silent terminal; launch Standard sessions with a real agent or the `custom` agent (`AETHER_FAKE_AGENT`, which runs `/workspace/agent.sh` and exits).
- The first launch on a cold daemon pulls the image and starts a container; allow minutes, not seconds, before calling it stuck.
