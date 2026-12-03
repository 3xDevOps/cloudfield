# Message a session and answer its permission request

While a session runs, its owner sends the agent messages from the composer or the CLI, queues one behind the current turn, interrupts a turn, and answers the agent's request to run a tool from the dashboard card or the CLI.

## Sub-features

- `message-send` sends a message that starts a turn.
- `message-queue` queues a message behind a running turn and delivers it.
- `message-interrupt` stops a running turn.
- `permission-dashboard` answers a permission request from the docked card, with a click or the `1`/`2` keys.
- `permission-needs-you` shows the waiting request in Needs you: the page, the board column and the `u` key.
- `message-cli` and `permission-cli` do the same from `cloudfield message`, `cloudfield interrupt` and `cloudfield answer`.

## How to get to it (user POV)

| Entry point | Desktop | Phone |
| --- | --- | --- |
| Send: combobox `Message the agent`, then Enter | yes | button `Send` (Enter adds a line) |
| Queue: Ctrl/Cmd+Shift+Enter while a turn runs | yes | unreachable, see Gotchas |
| Interrupt: button `Interrupt the agent` (shown while a turn runs and the composer is empty) | yes | yes |
| Card docked above the composer (`[id="session-request-docked-<run-id>"]`, role `group`): buttons `Allow`, `Reject` | click | tap |
| The card's `Always allow in this session` and `Always allow in all my sessions` (`web/src/routes/run/session-requests.tsx`) | shown; not yet clicked | not yet driven |
| Needs you page answers inline: the session's `group` has `No`, `Yes`, the two Always allow buttons and `Review in session`; `Yes` turns it `Answered` (`web/src/routes/needs-you/index.tsx`) | `Yes` driven | not yet driven |
| `Deliver now` on your own queued message row (`web/src/routes/run/session-rows.tsx`) | shown; not yet clicked | tapped in a spot check, not in the drive: a `cloudfield message` sent during a `wait` turn shows a row `Queued` with `Deliver now`; the tap turns it `Sent` (`agent_delivery: 'delivered'`) while the turn runs on |
| Keys `1` (Allow) / `2` (Reject) once the card has focus | yes | unreachable: needs a keyboard |
| Button `Answer` focuses the card | in toolbar `Session actions` | in the session header (`main`), no toolbar |
| Needs you page: `&page=needs-you` | yes | yes; also the phone's start page |
| Board column: `&page=board`, `main` > region `Needs you` | yes | yes (the board lays out as a list) |
| `u` opens the next session that needs you | yes, with focus outside a text field | unreachable: needs a keyboard |
| `cloudfield message [--steer] <session-id> <message>`, `cloudfield interrupt <session-id>`, `cloudfield sessions --needs-you`, `cloudfield sessions <session-id>` (prints `pending <kind> <request-id>`), `cloudfield answer <session-id> <request-id> <option-id>` | `$H cli` | `$H cli` |

## Driving it with control-cloudfield

Preconditions:

- Baseline from [README.md](README.md). The drive launches its own Enhanced `mock` session with `rpc('run.launch', { workspace_id, harness: 'mock', mode: 'acp', task })` (setup, not the journey; the answer is `{ run: { id, ... } }`), named `Message and permission on <viewport> <stamp>` so a re-run on the same instance finds only its own session. The launch task is wrapped, so the first reply is `pong` whatever the task says. Then `open('run=' + id)`.
- Each request is answered once. Every answer step therefore starts with its own `ask permission`, and the Needs you checks run while a request waits.
- Chat (`log "Chat"`) renders only the rows near the bottom and loads older ones on scroll (`virtua` in `web/src/routes/run/session-view.tsx`). Its rows are `article`s and the newest is `log.getByRole('article').last()`. Every result below is read from the newest row, never by counting matches.

- **Drive it.** [`drives/message-permission.ts`](../drives/message-permission.ts) drives every entry point below, in this order: `$H drive <run> $(dirname $H)/drives/message-permission.ts`, then the same with `--viewport phone`. Each viewport passed in about 35 s on an unloaded machine. Before each composer send it waits, with the composer empty, until `Interrupt the agent` is hidden, so the message starts a turn instead of steering the one still running (see Gotchas). It reports what it cannot reach with `unreached()` (`cloudfield message --steer` on both viewports; queue, keys and `u` on a phone), so its last line reads `partial`, never `passed`. Write your own script only for a journey it does not cover, and copy its locators.
- **Send.** Fill `Message the agent` with `demo` and press Enter. The newest row contains `The totals now round to cents before they are returned.`
- **Ask.** Send `ask permission`. The card contains `rm -rf build`, the page says `Answer the request above to continue.`, and the newest row reads `Running rm -rf build` / `Waiting for approval` or, once the live row follows it, `Waiting for your approval: rm -rf build` (`liveActivity`, `web/src/store/session-rows.ts`). Second view: poll `rpc('attention.list')` until `items` holds one item with `run_id` of the session and `kind: 'permission'`.
- **Needs you page.** `open('page=needs-you')`: heading `Needs you` (level 1), and `list "Needs you"` holds a `group` named after the task.
- **Board column.** `open('page=board')`: `page.getByRole('main').getByRole('region', { name: 'Needs you', exact: true })` holds a heading named after the task, and region `Working` does not. (The sidebar and the session's side panel also say `Needs you`; text alone proves nothing.)
- **`u` (desktop).** Click the page body so no text field has focus, press `u`: the address gets `run=<id>` and the card shows. `u` steps through the sidebar's Needs you group in turn, so with other sessions waiting press it again until it reaches this one.
- **Answer by key (desktop).** Click `Answer` once; the card has focus (`toBeFocused()`; it is `tabIndex=-1`). Press `2`: the newest row contains `permission: reject` and the card is gone. Send `ask permission` again, click `Answer`, press `1`: the newest row contains `permission: allow`. On a phone: tap `Answer` once, then tap `Allow`.
- **Answer by click.** Send `ask permission` again and click (phone: tap) `card.getByRole('button', { name: 'Reject', exact: true })`. The newest row contains `permission: reject`; `attention.list` has no item for the session (poll).
- **Queue (desktop).** Send `wait`; `Interrupt the agent` shows. Fill `after the wait`: the pill reads `Steer`, because the mock can steer, and switches to `Queue` only while Ctrl/Cmd+Shift is held (`pillFor`, web/src/routes/run/composer-state.ts:90-93). Press `ControlOrMeta+Shift+Enter`: `[data-slot="message-row"]` with that text shows `Queued`.
- **Interrupt.** With the composer empty, click `Interrupt the agent`. A row starting `Cancelled in` shows. On desktop the queued message then goes to the agent: poll `rpc('run.room.list', { workspace_id, run_id })` until the message with body `after the wait` has `state: 'sent'` and `agent_delivery: 'delivered'` (it reads `queued` for a moment after the interrupt), and the newest row becomes `pong`.
- **CLI message.** `$H cli <run> -- cloudfield message <run-id> "hello from the terminal"` prints `message room-<id> delivered to session <run-id>`. Sent while a turn runs, it prints `message room-<id> sent to session <run-id>, queued behind the agent's current turn` instead (cmd/aether/message.go), so the drive first waits until `Interrupt the agent` is hidden: on desktop the message queued before the interrupt starts a turn of its own. In the open page, without reloading, a row `hello from the terminal` shows and the newest row becomes `pong` (under a second in the proof).
- **CLI answer.** `$H cli <run> -- cloudfield message <run-id> "ask permission"`; the card shows in the open page. `cloudfield sessions --needs-you` lists the session a moment after the card shows (poll it), then what it needs with the answer commands; `cloudfield sessions <run-id>` prints `status      Needs you`, `pending     permission <request-id>` and three answer commands: `... allow`, `... allow --always` and `... reject` (cmd/aether/answer.go, `answerOptions` keeps only the once options). `cloudfield answer <run-id> <request-id> allow-always` exits 1 with `option allow-always is not allow once or reject once, and aether answer never answers for always: pick one of allow, reject, or decide it in the Cloudfield dashboard`. `$H cli <run> -- cloudfield answer <run-id> <request-id> allow` prints `session <run-id> permission <request-id>: answered allow (Allow)`; the newest row contains `permission: allow` and the card is gone.
- **CLI interrupt.** Send `wait`, then `$H cli <run> -- cloudfield interrupt <run-id>`. It prints `sent an interrupt to session <run-id>`; the newest row starts `Cancelled in`.
- **Proof.** The drive shoots `message-send`, `permission-card`, `needs-you-page`, `board-needs-you`, `answered-key-2` and `answered-key-1` (desktop) or `answered-allow` (phone), `answered-reject`, `queued` (desktop) or `queue-unreached` (phone), `interrupted`, `cli-message`, `cli-permission-card`, `cli-answered`, `cli-interrupted`; `values.json` holds the run id, the waiting `attention.list` item, the queued message's delivery, the request id, the refused `allow-always` answer and the `unreached` list; the CLI calls are in `cli-transcript.txt`.

## Gotchas

- **Reported failure: `message-queue` is unreachable on a phone.** Precondition missing: a keyboard. The pill picks `Queue` only while Ctrl/Cmd+Shift is held or the agent cannot steer (`pillFor`, `web/src/routes/run/composer-state.ts`), and the composer's key bindings are off on a coarse pointer (`composer.tsx`). The mock advertises steering, so with text typed during a turn the phone pill reads `Steer` and `Interrupt the agent` is hidden. The phone drive asserts there is no `Queue` button and reports `message-queue` unreached. Only the composer's queue is missing: a `cloudfield message` sent during a turn still queues behind it on a phone (see `Deliver now` above).
- **Reported failure on a phone: the `1`/`2` keys and `u`.** Precondition missing: a keyboard. The phone drive answers with taps instead and reports both unreached; never report those keys verified from a phone.
- After a reload or in a long Chat, older rows are not in the page, so `toHaveCount(n)` on Chat text fails although the app is right. Read the newest row, or a second view.
- The mock advertises steering but does not implement it: it answers a steer that arrives during its turn `injected` and never uses the text (`_session/steering`, `internal/acphost/acpmock/acpmock.go`). In a spot check, `cloudfield message --steer <run-id> ...` during a `wait` turn printed `message room-<id> delivered to session <run-id>`; 5 s later the turn still ran (`Interrupt the agent` shown, newest row `Working`), and it ended `Cancelled` at the interrupt with no reply to the steer. The composer's `Steer` is source only, not yet driven. Steering is not provable with the mock.
- Buttons that move while Chat re-measures miss clicks; open disclosures with `press('Enter')` as `web/e2e/run-session.spec.ts` does.
- The mock's option labels are `Allow` and `Reject`; the radiogroup on the card reads `Just once` and `Agent's own rule`. A real agent supplies its own labels.
- Answering ends the turn as `Turn ended` (the mock does not report), not `Finished`.
- The answer commands `cloudfield sessions <run-id>` prints start with `aether answer`; type `cloudfield answer` (a product fault reported separately, cmd/aether/answer.go:125).
- The option ids are `allow`, `reject` and `allow-always` (`attention.list` shows them with labels `Allow`, `Reject`, `Always Allow`). `cloudfield answer` takes only `allow` and `reject`, with `--always` for always allow.
- A composer message sent while a turn still runs steers that turn, and the mock drops a steer. The `demo` answer shows before its turn ends (`Finished in`), so a send right after it is lost and the next check times out. Wait for the response, then, with the composer empty, until `Interrupt the agent` is hidden; text typed during a turn hides that button too (`pillFor`, `web/src/routes/run/composer-state.ts`).
- `cloudfield answer ... --always` also turns on Always allow for the session and every subsession; only use it when that is the journey.
