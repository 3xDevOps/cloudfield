# Cloudfield verification map

The maintained recipes for verifying what a Cloudfield user does. Read this index, then the feature file, then drive. `$H` is `.agents/skills/verify-cloudfield/control-cloudfield` and `<run>` the directory `$H launch` printed.

## Baseline preconditions

- `$H launch` started a private instance and `$H doctor <run>` ends with `worth driving`.
- The instance has member `alice` (`super_admin`, shown as `admin` in the dashboard), workspace `project` from `main`, the clone `<run>/repos/project` with `README.md` and `agent.sh`, and agent `mock` installed with an Enhanced mode.
- Never drive an instance this helper did not launch (SKILL.md, "The hard rule").

## Driving conventions

- Browser steps run in a drive script through `$H drive <run> <script> [--viewport phone]`; CLI steps through `$H cli <run> -- cloudfield ...`.
- Prefer ARIA roles and accessible names, route parameters (`&run=<id>`, `&view=changes`, `&page=needs-you`, `&page=memory`) and the mock agent's exact prompts.
- Desktop has two navigations: `navigation "Cloudfield"` (sidebar: `New session`, sessions) and `navigation "Main navigation"` (top: `Board`, `Memory`, `Environment`, ...). On a phone `Main navigation` is the bottom bar with `New session` and `Sessions`.
- On a phone, `tap()`, and send composer text with the `Send` button: Enter adds a new line on a coarse pointer.
- Treat every quoted name and command as literal.

## Proof and skip reporting

- Shoot the action and the resulting state, not only the end screen.
- Check each mutation from a second view (`rpc`, `cloudfield ...`, `docker`).
- Record the feature id (for example `launch-dashboard`) and the entry point with every artifact; the `--label` of `drive` names the evidence directory.
- An entry point you could not reach is a failure with the command tried and the missing precondition. Never report it verified through another path.

## Feature entry contract

Each feature file starts with an H1 and one paragraph of user-visible behavior, then exactly four H2s in order: `Sub-features` (ids, one line each), `How to get to it (user POV)` (every entry point), `Driving it with control-cloudfield` (starts with `Preconditions:`, then labelled bullets: action, exact command or call, observable result), `Gotchas`.

## The mock agent

Agent `mock` is `acpmock` (`internal/acphost/acpmock/acpmock.go`), a scripted ACP agent. It answers a chat message by its exact whole text:

| Prompt | Effect |
| --- | --- |
| any unscripted text, including the launch task | replies `pong` |
| `demo` | a paced turn: a thought, a plan, two reads, `npm test` with output, an edit shown as a diff, and the answer `The totals now round to cents before they are returned.` |
| `demo edit` | `demo`, and it writes `src/billing.js` in the session's checkout, so Changes shows `1 file changed` `+3` |
| `ask permission` | asks to run `rm -rf build` with options `Allow`, `Reject` and an always-allow option; replies `permission: allow`, `permission: reject`, `permission: allow-always` or `permission: cancelled` |
| `ask form` | asks `Which database?`; replies `form: <action> <content JSON>` |
| `wait` | a turn that runs until interrupted, then `Cancelled` |
| `run: <command>` | runs the command with `sh -c` in the sandbox and replies with its output |
| `refuse`, `hit the usage limit`, `lose the session` | fail the turn the way an agent's auth error, usage limit or lost session does |

The launch task reaches the agent wrapped in session instructions, so it is never a scripted prompt: send scripted prompts as chat messages after the first `pong`. The mock never reports an outcome, so each turn ends as `Turn ended` / `needs-attention` with reason `turn ended without a report`.

## Features

- [Launch a session and watch it work](launch-session.md): New session from the sidebar, the phone sheet or `cloudfield session`; Chat, board and `cloudfield sessions` show it working and finished.
- [Message a session and answer its permission request](message-and-permission.md): composer send, queue and interrupt, the permission card, `cloudfield message`, `cloudfield answer`.
- [Review changes and close as merged](review-and-close.md): the Changes view, Close session, `cloudfield close`, `cloudfield pull`.
- [Environment terminal and save](environment.md): Environment, Open, typing in the terminal, Save environment, `cloudfield terminal exec`, `cloudfield env save`.
- [Team memory](memory.md): add, search and pin notes in Memory and with `cloudfield memory`.
