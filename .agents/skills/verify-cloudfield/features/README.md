# Cloudfield verification map

The maintained recipes for verifying what a Cloudfield user does. Read this index, then the feature file, then drive. `$H` is `.agents/skills/verify-cloudfield/control-cloudfield` and `<run>` the directory `$H launch` printed.

## Baseline preconditions

- `$H launch` started a private instance and `$H doctor <run>` ends with `worth driving`.
- The instance has member `alice` (role `super_admin`, display name `admin`), workspace `project` from `main`, the clone `<run>/repos/project` with `README.md` and `agent.sh`, and agent `mock` installed with an Enhanced mode.
- Only after `$H launch --second-member`: member `bob`, a `collaborator` of `project` whom alice granted it, with his own gateway, his clone `<run>/repos/project-bob` and agent `mock`. A drive reaches him through `bob` (`bob.open`, `bob.rpc`, `bob.cli`, `bob.page`, `bob.shot`, `bob.member_id`), the terminal through `$H cli <run> --as bob -- cloudfield ...`.
- Never drive an instance this helper did not launch (SKILL.md, "The hard rule").

## Driving conventions

- Browser steps run in a drive script through `$H drive <run> <script> [--viewport phone]`; CLI steps through `$H cli <run> -- cloudfield ...`.
- Prefer ARIA roles and accessible names, route parameters (`&run=<id>`, `&view=changes`, `&page=needs-you`, `&page=memory`) and the mock agent's exact prompts.
- Desktop has two navigations: `navigation "Cloudfield"` (sidebar: `New session`, sessions) and `navigation "Main navigation"` (top: `Home`, `Memory`, `Environment`, ...). On a phone `Main navigation` is the bottom bar with `New session` and `Sessions`.
- On a phone, `tap()`, and send composer text with the `Send` button: Enter adds a new line on a coarse pointer.
- On a phone, tap `More pages` on the bottom bar to open the `More` dialog.
- Treat the phone viewport as touch-only and mark keyboard paths unreached: `n`, `u`, `g` sequences, `[`/`]`, the request keys `1`-`4` (`web/src/lib/keybindings.ts`) and composer chords such as Ctrl/Cmd+Shift+Enter. Report each as a failure with that missing precondition. A phone's start page (`open()` with no query) is Needs you, not the board; `open('page=board')` reaches the board on both.
- Keys like `u` and `n` do nothing while a text field has focus (`keyboardBusy`, `web/src/lib/keys.ts`); click the page body first.
- Chat (`log "Chat"`) virtualizes rows around the viewport, so after a reload or in a long chat older rows may not be in the page. Never assert a count of Chat matches; at the bottom read the newest rendered row, `log.getByRole('article').last()`, or a second view.
- Board columns are regions inside `main`: `page.getByRole('main').getByRole('region', { name: 'Needs you', exact: true })` (also `Working`; `web/src/routes/board/column.tsx`), each card a heading named after the task. The sidebar and side panel also say `Needs you`, so a bare `getByText` proves nothing.
- Second views can lag the dashboard by a moment (a queued message may read `agent_delivery: 'queued'` just after an interrupt, then `delivered`). Read them with `expect.poll(() => rpc(...))`, not one immediate call.
- Give each session a unique task so reruns find only their own sessions. The launch, message, export/import and two-member drives use timestamps.
- Match quoted names exactly. Replace command placeholders with the values from this run.

## Proof and skip reporting

- Shoot the action and the resulting state, not only the end screen.
- Check each mutation from a second view (`rpc`, `cloudfield ...`, `docker`).
- Record the feature id (for example `launch-dashboard`) and the entry point with every artifact; the `--label` of `drive` names the evidence directory.
- An entry point you could not reach is a failure with the command tried and the missing precondition. Never report it verified through another path. In a drive, call `unreached(entry, reason)`: an otherwise successful drive's last line then reads `partial`, not `passed`.

## Feature entry contract

Each feature file starts with an H1 and one paragraph of user-visible behavior, then exactly four H2s in order: `Sub-features` (ids, one line each), `How to get to it (user POV)` (every entry point), `Driving it with control-cloudfield` (starts with `Preconditions:`, then labelled bullets: action, exact command or call, observable result), `Gotchas`.

## The mock agent

Agent `mock` is `acpmock` (`internal/acphost/acpmock/acpmock.go`), a scripted ACP agent. It answers a chat message by exact text or a recognized prefix:

| Prompt | Effect |
| --- | --- |
| unmatched text, including ordinary launch tasks | replies `pong` |
| `demo` | a paced turn: a thought, a plan, two reads, `npm test` with output, an edit shown as a diff, and the answer `The totals now round to cents before they are returned.` |
| `demo edit` | `demo`, and it writes `src/billing.js` in the session's checkout, so Changes shows `1 file changed` `+3` |
| `ask permission` | asks to run `rm -rf build` with options `Allow`, `Reject` and an always-allow option; replies `permission: allow`, `permission: reject`, `permission: allow-always` or `permission: cancelled` |
| `Round invoice totals to cents and keep the tests passing.` | `demo edit` with the plan read, round totals, run the tests, and `test/billing.test.js` in place of `src/logging.js`. It writes `src/billing.js` at the edit step, then asks to run `npm test`, simulates passing output after an allow option, and answers that `npm test` passes. A rejected ask marks `npm test` failed and ends the turn with `The edit is in, but the tests were not run.`; an interrupted ask ends it cancelled. A prompt that starts with it matches, so it also works as the launch task |
| `ask form` | asks `Which database?`; replies `form: <action> <content JSON>` |
| `ask an async question` | asks two long questions using the mock's codex-acp 2.13.0 fixture for Codex's async questions (a form marked `_meta.codex.delivery: "async"`); Cloudfield dismisses them with a `Codex questions dismissed` notice, and it replies `async: cancel` |
| `wait` | a turn that runs until interrupted, then `Cancelled` |
| `run: <command>` | runs the command with `sh -c` in the sandbox and replies with its output |
| `refuse`, `hit the usage limit`, `lose the session` | fail the turn the way an agent's auth error, usage limit or lost session does |
| `provider refuses the turn` | replies with an explanation and ends the turn with the stop reason `refusal` |
| `provider refuses as a message` | replies with Codex's flagged-content message and ends the turn normally. For this fixture use `acp_args: ['acp-mock', 'codex']` to exercise Codex refusal recognition, which makes it answer as codex-acp |

Ordinary wrapped tasks such as `demo` get `pong`. Prefix prompts such as the invoice example can match at launch. Send scripted prompts as chat messages after it, each once the previous turn has ended: wait for the previous prompt's response, then until `Interrupt the agent` is hidden, and only then fill the composer and send. That button shows above the composer while a turn runs, whatever the composer holds. A composer message sent during a turn steers it, and the mock drops a steer. A report reminder can start another turn (see [launch-session.md](launch-session.md)). If issued, wait for `nothing to report` and the end of that turn. The launch and message drives do not explicitly wait for this reply. The mock does not report. An ordinary completed turn settles at `Turn ended` / `needs-attention` with reason `turn ended without a report`.

## Features

- [Launch a session and watch it work](launch-session.md): New session from the sidebar, the phone page or `cloudfield session`; Chat, board and `cloudfield sessions` show it working and finished.
- [Message a session and answer its permission request](message-and-permission.md): composer send, queue and interrupt, the permission card, `cloudfield message`, `cloudfield answer`.
- [Review changes and close as merged](review-and-close.md): the Changes view, Close session, `cloudfield close`, `cloudfield pull`.
- [Environment terminal and save](environment.md): Environment, Open, typing in the terminal, Save environment, `cloudfield terminal exec`, `cloudfield env save`.
- [Team memory](memory.md): add, search and pin notes in Memory and with `cloudfield memory`.
- [Agent sign-in](agent-sign-in.md): add a Claude Code login with `cloudfield agent login claude --as <name>` against a stand-in `claude`; the four endings and cancel.
- [Export and import](export-and-import.md): Settings → Memory's Export… and Import… dialogs, `cloudfield export`, `cloudfield import`, onto the same and a second run.
- [Assistant grants and Pause](assistant-grants.md): `cloudfield grant show`, `set`, `revoke`, `ceiling`, `pause` and `resume`.
- [Assistant reads through a scripted Assistant](assistant-reads.md): `launch --scripted-assistant`; the prompt lines `call <tool> <json>` and `raw <method> <json>`.
- [Member colors](member-colors.md): `cloudfield member list` shows each member's color per theme; `cloudfield member color <#rrggbb>` and `cloudfield member color auto`.
- [Session usage](session-usage.md): Insights › System draws a dot per sandbox by memory and a block per session by disk; ranges filter, dots and blocks open sessions.
- [Automations](automations.md): templates with `cloudfield template` and the page, and the tools that launch them with `cloudfield trigger`.
