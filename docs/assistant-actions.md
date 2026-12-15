# What the Assistant does on a card

## Sessions

With the server option `assistant-actions` on
([assistant.md](assistant.md#what-it-does-on-a-card)), the Assistant's tool
`aether_session_control` acts on one session. Every action shows its card
first and runs only when you tap **Approve**; no approval rule, grant or
auto-approval passes it. On another member's session the card says
"Owned by <name>.", and when someone else holds the session's control it
says "Controlled by <name>.".

| Action | Card title | What it calls | What runs |
|---|---|---|---|
| `interrupt` | Stop the current turn | `run.interrupt` | Its agent stops the turn the card shows and waits for your next message. |
| `set_model` | Change model and effort | `run.option.set` | An Enhanced session's model or effort changes. The card shows each value before and after, whole. |
| `wake` | Wake session | `run.wake` | A sleeping session wakes, or a session with no sandbox starts a new one on the account the card names. |
| `release` | Free the sandbox | `run.release` | The sandbox, its running processes and terminals are freed; the session, its checkout, branch and conversation are kept. Resume starts a new sandbox. |
| `cancel_wait` | Cancel a wait | `run.wait.cancel` | The wait the card shows returns cancelled to the session. |
| `cancel_launch` | Cancel a waiting launch | `launch.waiting.cancel` | One of your launches that waits for room is cancelled. The card shows its task whole. |
| `conversation` | Retry the conversation, or Start a new conversation | `run.conversation` | A session whose conversation is not open restores it, or starts a new one from a brief of the old one. |
| `subsessions` | Turn subsessions on, off, or Follow your subsession setting | `run.children.allow` | The session's own subsession setting changes. Subsessions spend the owner's accounts. |
| `republish` | Publish branches again | `run.republish` | An ended session's unpublished branches are tried again now, for at most 5 minutes, as the server's hourly try does ([teams.md](teams.md#push-and-publish-bounds)). The card lists each branch and whether this try covers it. |

Each card pins what it was made on: the session's owner, the member in
control, and what the action changes, such as the turn, the model, the
sandbox, the wait, the conversation error or the unpublished branches. When one of them changed
before you approved, nothing runs and the card names what changed.

The server refuses, before any card:

- `interrupt`, `set_model`, `release`, and `conversation` on a Standard
  session, while another member holds the session's control:
  `<method>: <name> controls session <id>, so <what is theirs>; ask them, or take control in the dashboard`.
- `interrupt` on a session in no turn.
- `set_model` with a model or effort over 120 characters:
  `run.option.set: model is <n> characters; the limit is 120`.
- `subsessions` `on` on another member's session: only its owner turns
  them on.

When the call runs, the server also refuses:

- `run.interrupt` from the Assistant without the turn the card showed, or
  while another turn, or none, is current. `run.get` shows the current
  turn's start as `turn_started_at`.
- `launch.waiting.cancel` of another member's launch:
  `launch.waiting.cancel: the Assistant cancels only your own waiting launches`.
- `run.release` while another member holds the session's control.
- `run.republish` from the Assistant unless it is the call of a card you
  approved for that session:
  `run.republish: the Assistant runs this only from a card you approve in the Cloudfield app`.
