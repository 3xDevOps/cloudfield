# Message a session and answer its permission request

While a session runs, its owner sends the agent messages from the composer or the CLI, queues one behind the current turn, interrupts a turn, and answers the agent's request to run a tool from the dashboard card or the CLI.

## Sub-features

- `message-send` sends a message that starts a turn.
- `message-queue` queues a message behind a running turn and delivers it.
- `message-interrupt` stops a running turn.
- `permission-dashboard` answers a permission request from the docked card, with a click or the `1`/`2` keys.
- `permission-needs-you` shows the waiting request in Needs you.
- `message-cli` and `permission-cli` do the same from `cloudfield message`, `cloudfield interrupt` and `cloudfield answer`.

## How to get to it (user POV)

- Session page (`&run=<id>`), Chat view: combobox `Message the agent`, Enter to send, Ctrl/Cmd+Shift+Enter to queue; the pill button reads `Send`, `Steer`, `Queue` or `Interrupt` (accessible name `Interrupt the agent`).
- Permission card docked above the composer (`[id^="session-request-docked"]`), buttons `Allow` (key `1`) and `Reject` (key `2`); toolbar `Session actions` > button `Answer` focuses it.
- Needs you: `&page=needs-you`, the board column `Needs you`, or `u` for the next session that needs you.
- Terminal: `cloudfield message [--steer] <session-id> <message>`, `cloudfield interrupt <session-id>`, `cloudfield sessions --needs-you`, `cloudfield sessions <session-id>` (prints `pending <kind> <request-id>`), `cloudfield answer <session-id> <request-id> <option-id>`.

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md), plus a running Enhanced `mock` session whose Chat shows `pong`: launch one with `rpc('run.launch', { workspace_id: state.workspace_id, harness: 'mock', mode: 'acp', task: 'demo' })` (setup, not the journey) or with feature [launch-session](launch-session.md), then `open('run=' + id)`.

- **Ask.** Fill `Message the agent` with `ask permission` and press Enter. The card shows `rm -rf build`, the page says `Answer the request above to continue.`, and Chat shows `Waiting for your approval: rm -rf build`.
- **Answer by key.** Click `Answer` in toolbar `Session actions`; the card takes focus. Press `1`. Chat shows `permission: allow`.
- **Answer by click.** Send `ask permission` again and click `card.getByRole('button', { name: 'Allow', exact: true })`. `permission: allow` now appears twice.
- **Needs you.** While a request waits, `open('page=needs-you')` shows heading `Needs you` and the session in `list "Needs you"`. Second view: `rpc('attention.list')` holds an item of kind `permission` for the run; after answering it has none.
- **Queue and interrupt.** Send `wait`; button `Interrupt the agent` shows. Fill `after the wait` and press `ControlOrMeta+Shift+Enter`: the `[data-slot="message-row"]` with that text shows `Queued`. Click `Interrupt the agent`: Chat shows a line starting `Cancelled`. Second view: `rpc('run.room.list', { workspace_id, run_id })` has the message `after the wait` with `state: 'sent'` and `agent_delivery: 'delivered'`.
- **CLI message.** Run `$H cli <run> -- cloudfield message <run-id> demo`. It prints `message room-<id> delivered to session <run-id>`; Chat shows the `demo` turn.
- **CLI answer.** Send `ask permission` (dashboard or `cloudfield message`). `$H cli <run> -- cloudfield sessions <run-id>` prints `status      Needs you`, `pending     permission <request-id>` and one answer command per option. Run `$H cli <run> -- cloudfield answer <run-id> <request-id> allow`: it prints `session <run-id> permission <request-id>: answered allow (Allow)`, and Chat shows `permission: allow`.
- **CLI interrupt.** Send `wait`, then `$H cli <run> -- cloudfield interrupt <run-id>`. It prints `sent an interrupt to session <run-id>`; Chat shows `Cancelled`.
- **Proof.** `shot` the card before answering and Chat after; keep the `attention.list` and `run.room.list` answers with `note`; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- The mock advertises steering but does not implement it: a `Steer` or `cloudfield message --steer` during a turn is accepted and does not change the turn. Steering is not provable with the mock.
- Buttons that move while Chat re-measures miss clicks; open disclosures with `press('Enter')` as `web/e2e/run-session.spec.ts` does.
- The mock's option labels are `Allow` and `Reject`; the radiogroup on the card reads `Just once` and `Agent's own rule`. A real agent supplies its own labels.
- Answering ends the turn as `Turn ended` (the mock does not report), not `Finished`.
- The answer commands `cloudfield sessions <run-id>` prints start with `aether answer`; type `cloudfield answer` (a product fault reported separately, cmd/aether/answer.go:125).
- The option ids are `allow`, `reject` and `allow-always` (`attention.list` shows them with labels `Allow`, `Reject`, `Always Allow`).
- `cloudfield answer ... --always` also turns on Always allow for the session and every subsession; only use it when that is the journey.
- On a phone send with button `Send`; the `1`/`2` keys need a keyboard.
