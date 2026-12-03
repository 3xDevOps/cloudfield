# Launch a session and watch it work

A member starts an agent on a workspace with a task, from the dashboard or the CLI, then watches it reply and finish its turn in Chat, the sidebar and the board, and from `cloudfield sessions`.

## Sub-features

- `launch-dashboard` launches from `New session` in the sidebar (desktop).
- `launch-phone` launches from the bottom sheet on a phone.
- `launch-cli` launches with `cloudfield session`.
- `launch-watch` shows the session's first reply and a finished turn in Chat.
- `launch-lists` shows the session in the sidebar, the board and `cloudfield sessions`.

## How to get to it (user POV)

- Desktop: `navigation "Cloudfield"` > button `New session`, or press `n` outside a text field. The dialog `New session` opens.
- Phone: `navigation "Main navigation"` > button `New session` opens the sheet `New session`.
- A link with `&new=1&prompt=<text>` opens the dialog with the task filled in; it does not launch.
- Terminal: `cloudfield session "<task>" --agent mock [--mode enhanced|standard|background] [--no-wait]`.
- Watching: the session page (`&run=<id>`), `cloudfield sessions`, `cloudfield sessions <id>`, `cloudfield wait <id>`, `cloudfield logs <id>`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). Agent `mock` is the only installed agent, so the dialog selects it.
- Docker answers (`doctor`); the first session pulls `busybox:1.36` if missing.

- **Desktop launch.** Run `$H drive <run> .agents/skills/verify-cloudfield/drives/launch-session.ts`. In the dialog, radio `mock` in radiogroup `Agent` and radio `Enhanced` in radiogroup `Mode` are checked; the script fills textbox `Task` with `Summarize the README <stamp>` (a base-36 time, so a re-run finds only its own session) and clicks button `Launch` (exact). The dialog closes and a heading named after the task shows.
- **Phone launch.** Run the same script with `--viewport phone`. The sheet shows combobox `Agent` with `mock` and button `More options · Enhanced`; the script fills `Task` with `Summarize the README from a phone <stamp>` and taps `Launch`.
- **First reply.** `log "Chat"` shows `pong` (up to 120 s on a cold daemon; about 1 s once warm).
- **A full turn.** The script fills combobox `Message the agent` with `demo` and sends it. Chat shows `The totals now round to cents before they are returned.` and a line matching `^Finished in \d+s$`; the steps fold into a button starting `Read 2 files, ran 1 command and edited 1 file`.
- **Second view.** In the script, `rpc('run.list')` finds the task, and `rpc('run.get', { run_id })` answers `mode: 'acp'`, `harness: 'mock'`, the baseline workspace and `status: 'needs-attention'`. `cli('sessions', id)` prints `status     Waiting`, `reason     turn ended without a report`, `state      needs-attention`, `agent      mock`, `mode       enhanced`, and the branch `cloudfield/run-<task slug>-<id>`.
- **CLI launch.** Run `$H cli <run> -- cloudfield session "Summarize the README from the CLI" --agent mock --no-wait`. It prints `session <run-id> <status>`. Then `$H cli <run> -- cloudfield sessions` lists it with `AGENT mock`, `MODE enhanced`.
- **Lists.** The sidebar region `Sessions` in `navigation "Cloudfield"` lists the task under `Working`. After `navigation "Main navigation"` > `Board` (or `open('page=board')`; a phone's bottom bar has no `Board` button), `page.getByRole('main').getByRole('region', { name: 'Working', exact: true })` holds a heading named after the task: a mock session whose turn ended (`Turn ended`) stays in `Working`. The drive does not cover this bullet; add it to your script.
- **Proof.** The drive saves `01-launch-form`, `02-first-reply`, `03-turn-finished` (`.png` and `.aria.txt`), `values.json` with the run id and status, `video.webm`, and the `cloudfield sessions <id>` call in `cli-transcript.txt`.

## Gotchas

- The launch task is wrapped in session instructions before it reaches the agent, so the mock answers `pong` to it whatever it says. Send `demo` and other scripted prompts as messages.
- The mock never reports, so a finished turn reads `Turn ended` in the header, `Waiting` in `cloudfield sessions` and `needs-attention` in `run.get`. That is the expected end state here, not a failure. A real agent reports `success` and lands in `Finished`.
- After the first reply the dashboard sends a report reminder (`Report your state with aether_report ...`) and the mock answers `nothing to report`; Chat shows both.
- On a phone Enter in the composer adds a new line. Tap button `Send` (exact).
- Standard mode runs the agent's own terminal. The mock speaks ACP on stdin, so a Standard `mock` session shows a silent terminal; launch Standard sessions with a real agent or the `custom` agent (`AETHER_FAKE_AGENT`, which runs `/workspace/agent.sh` and exits).
- The first launch on a cold daemon pulls the image and starts a container; allow minutes, not seconds, before calling it stuck.
