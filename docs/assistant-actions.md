# What the Assistant does on a card

No card on this page shows text shaped like a secret, whether in what it
does, the facts it was made on or the Assistant's reason: such a card is
refused with "METHOD: the card would show text shaped like a secret, so
the Assistant cannot make this change. Make it yourself." A URL counts
when a segment of its path holds a run of 24 or more letters, digits, `_`
or `-` with a digit and an upper- and a lower-case letter, as a bot token
does; an issue or pull request link passes. Its notification
names only what the card acts on, such as "An action on a session. Open to
review.", never the card's text.

A card cuts a long id so it can show it: a commit id of a repository that
names objects by SHA-256 shows as its first 40 hex digits, and a
container id as its first 32. The change still compares the whole commit
id.

A waiting card shows what the action changes first and, under **Now**, the
values it was made on; a value a change already shows as where it starts
is not repeated. Digests, versions and instance ids show dimmed: compare
them, there is nothing to read.

A card that expired, or that can no longer run because what it was made
on changed, shows those values under **When it was made** and offers
**Ask again**. One tap sends `Ask again: <title>` to
the Assistant, which makes a new card from the current state. While a turn
runs, the prompt waits in the queue, as a typed one does. What you typed in
the message box stays there, unsent. The server marks the card asked
again as it takes the prompt, once: the button turns off on every device
signed in as you, and the card says `Asked again at 6:46 PM.` A second
**Ask again**, from any device, sends nothing:
`assistant.prompt: card <id> was already asked again at <time>`, and the
card shows that time with the button off. If the
prompt never reaches the Assistant (it could not be sent, failed before the
Assistant took it, or you removed it from the queue), the mark goes and the
button turns on again on every device. A prompt that may have reached it,
such as one a server restart interrupted, keeps the mark. A card from
before **New conversation** is not asked again:
`assistant.prompt: card <id> is not asked again: it is from an earlier conversation; ask the Assistant in your own words`. The server keeps an ended card for 30 days; asking again for an older one
turns the button off and answers
`assistant: card <id> is no longer kept; ask the Assistant in your own words`.
With the server's `assistant-actions` option off, **Ask again** sends its
prompt each time and marks no card.

A one-off session, the turn the Assistant starts on its own with the
server option `assistant-wake` on
([assistant.md](assistant.md#while-you-are-away)), is offered no daily
actions: none of the tools on this page that need `assistant-actions`,
and none of the fields that option adds to its other tools.

## Checkouts

With `-assistant-actions` on, the Assistant changes a session's checkout
through the tool `aether_checkout_change`. A session's checkout is the git
working tree the session's agent works in. Every call is a card you approve;
nothing runs before you tap the card's action button, such as **Commit**.
The card names the session by its title, or the first line of its task
while it has no title, and says whose it is.

| Action | Takes | The card shows | Button |
|---|---|---|---|
| `write` | `path`, and `edits` (each `old` text found exactly once) for an existing file or `content` for a new one | The whole unified diff the server made; `An empty file.` for a new empty file | **Save edit** or **Create file** |
| `rename` | `path`, `to` | Both paths | **Rename** |
| `remove` | `paths`, at most 200 files | Each file's path and size | **Remove file** or **Remove N files** |
| `commit` | `paths` (at most 50), `message` (at most 1000 characters); a staged rename needs both its paths | The message whole, each file and its change, the branch and head | **Commit** |
| `push` | `remote`, `repository`, `head_branch` | The head and every commit the push adds, at most 50 | **Push** |

The card pins what it shows: the SHA-256 of every file it lists, the branch
head of a commit or push, and the commits a push adds. If any of them
changes before the card runs, nothing runs and the card says which changed,
for example `Not run: a.txt changed after this card was made.` A card
shows a SHA-256 by its first 32 hex digits, and after a `write` the
Assistant reads back the file's new SHA-256 the same way. The server checks each file
again as it renames or removes it, and a commit's staged content against
the pins as it commits: a rename or removal takes only a regular file, never
a folder or a symlink. A removal of several files that stops at one, for
any reason, says how many files it removed before it and which, for example
`Stopped at c.txt: it changed after this card was made. Files removed
before it (2): a.txt, b.txt.`

The Assistant does not:

- change a workspace base; `run_id` is required.
- change a session's extra repository; a call naming `repo` is refused.
- rename or remove a file in a VM session's checkout. Do it in the Files
  tab.
- upload or edit a binary file. Upload it in the Files tab.
- make an edit whose diff is over 32 KiB or 600 lines, or that leaves the
  file over 1 MiB. Make it in the Files tab.
- write a file with Windows line endings (CR LF). Edit it in the Files tab.
- show a card holding text shaped like a secret, such as a token beside the
  line it edits.
- change a credential file, such as `.env`, `*.key` or anything under `.ssh`.
- write, remove, rename from or to, or commit a file that sets how a
  supported agent runs or signs in, in any folder of the checkout:
  `.claude/settings.json`, `.claude/settings.local.json`,
  `.codex/config.toml`, `.gemini/settings.json`, `.gemini/.env`,
  `.pi/settings.json`, `.cursor/cli.json`, `.github/copilot/settings.json`,
  `.github/copilot/settings.local.json`, `opencode.json`, `opencode.jsonc`,
  and each agent's login files. The answer is `daily.checkout.change: The
  Assistant does not change an agent's settings or sign-in files. Change
  them yourself.`
- push to the workspace's base branch or to the destination repository's
  default branch, read from the destination when the card is made and again
  when it runs. Open a pull request instead.

An edit the Assistant cannot show on a card or make gets one answer,
whatever the reason, so the answer tells nothing of what the file holds:
`daily.checkout.change: the Assistant cannot show or make this change. Each edit's old text must be found exactly once in a text file with LF line endings, and the change must alter the file, keep it within 1 MiB, fit a card of 32 KiB or 600 lines, change no sign-in setting and show no control character and nothing shaped like a secret. Make this change yourself.`

## Templates and schedules

The tool `aether_workspace_admin` takes an `action` and `params`, the fields
of the method the action calls:

| Action | Method | Who may ask | Button |
|---|---|---|---|
| `template_save` | `template.save` | A workspace admin | **Save template** |
| `template_delete` | `template.delete` | A workspace admin | **Delete template** |
| `schedule_save` | `schedule.save` | A member who may launch; replacing another member's schedule needs a workspace admin | **Save schedule** |
| `schedule_delete` | `schedule.delete` | The schedule's creator or a workspace admin | **Stop schedule** |
| `note_remove` | `memory.rm` with `id` | A member who may push; another member's own note needs a workspace admin | **Remove note** |

A field the method does not take, and a call the method would refuse, such
as an invalid mode or cron rule, are refused before any card.
`note_remove` removes one note by `id`; to remove every note a session
wrote, run `cloudfield memory rm --run <session>`.

A schedule card shows when the schedule runs and its next run in UTC, the
task as each run sends it with the template's parameter defaults filled in,
its agent, the workspace, and who may change the template. An `@every`
schedule's first run is one interval after it is saved. A template with a
parameter that has no default cannot be scheduled. A schedule starts a
session on its own at each time, with no further card, as you, and each run
uses the template as it is saved at that run. Your role is read again at
every run.

The template save card shows each stored field it changes, before and
after: the agent, the parameter defaults, the budget hint and the task's
diff. The save and delete cards list the template's schedule and the
member it runs as. Deleting a template deletes its schedule with it.

A card reads its facts again when you approve it: the template's version
and budget hint, its schedule, your role in the workspace and a removed
note's text. A template save or delete checks them again in the same step
that writes. If one changed, nothing runs and the card names it.

## Workspaces

`aether_workspace_admin` also adds, changes and deletes workspaces. Each
action is a card; who may ask is who may make the call by hand.

| Action | Method | The card shows | Button |
|---|---|---|---|
| `workspace_add` | `workspace.add` | The name, base branch and every variable | **Add** |
| `workspace_import` | `workspace.import` with `auth: public` | The name, source, branch, origin and every variable | **Add** |
| `workspace_delete` | `workspace.delete` | What is deleted, and every session with its unmerged work | **Delete *name*** |
| `settings` | `workspace.settings` with `questions`, `knowledge` or `branch_prefix` | Each switch it sets, before and after | **Turn *switch* on** or **off**, or **Change the branch prefix**, for one change; **Save** for more |
| `origin` | `workspace.origin` | The origin before and after | **Set origin** |
| `environment` | `workspace.environment.set` without `setup_script` | Each plain variable and egress host it sets or removes, before and after, and the egress switch | **Save** |
| `mirror_warm`, `mirror_refresh`, `mirror_disable` | `workspace.mirror.warm`, `.refresh`, `.disable` | The mirror as it is | **Warm**, **Refresh**, **Turn off** |
| `mirror_adopt` | `workspace.mirror.adopt` | The candidate commit and generation, and the base it replaces | **Use this commit** |
| `mirror_configure` | `workspace.mirror.configure` with `auth: public` | The mirror as it is, and the new source and branch | **Save** |
| `access_revoke` | `workspace.access.revoke` with `member_id` | The member and their role | **Remove *name*** |
| `subsessions` | `child.settings` turning subsessions or a choice off | Your subsession default before and after | **Save** |

The Assistant does not change these; it refuses each before any card:

- `steer_others`, in any letter case and with any value: "steer_others is
  changed only by you, in the workspace's settings."
- The setup script, also in a workspace it adds: "The setup script is
  changed only by you, in the workspace's environment settings."
- A secret, and a variable that holds a secret now: "Only you set a secret,
  in the workspace's environment settings." and "NAME holds a secret; only
  you change or remove it." No card shows a secret's value. The Assistant's
  socket refuses `secret`, `setup_script` and `steer_others` as unknown
  fields before it asks the server for a card.
- One variable named twice in a call: "NAME is named more than once; a
  change names each variable once."
- A source or origin that may carry a credential, a user other than `git`,
  a password, a query or a fragment: "The source may hold a credential,
  which no card shows; only you change it, by hand."
- A card whose text is shaped like a secret: "METHOD: the card would show
  text shaped like a secret, so the Assistant cannot make this change. Make
  it yourself." A variable whose name holds a word such as `password`,
  `token`, `key`, `secret` or `session` counts as a secret on every card:
  the Assistant does not set it or add a workspace with it, and a card that
  removes it shows "set, not shown" in place of its value. The card carries
  nothing derived from its value: "The variables it changes (SHA-256)"
  pins only that it is set. You approve removing it without its value, so
  the card removes it whatever its value is now; once it is no longer set,
  or holds a secret, the card runs nothing.
- A variable that chooses or makes the sign-in a session uses and bills,
  set, changed or removed, also in a workspace it adds or imports: the
  Bedrock, Vertex and other `CLAUDE_CODE_USE_` switches, each agent's API
  key and auth token, any name ending in `_BASE_URL`, `_API_KEY` or
  `_PROXY` (in any case, so `HTTPS_PROXY` and `no_proxy` too), any name
  holding `BEDROCK`, `VERTEX` or `FOUNDRY`, any name starting with `AWS_`,
  `GOOGLE_`, `GCLOUD_`, `GCP_`, `CLOUDSDK_` or `CLOUD_ML_` (such as
  `AWS_PROFILE` and `GOOGLE_APPLICATION_CREDENTIALS`), and the variables that move where an agent finds
  its config, login or profile, such as `HOME`, the `XDG_` directories,
  `CLAUDE_CONFIG_DIR`, `ANTHROPIC_CONFIG_DIR`, `ANTHROPIC_PROFILE`,
  `CODEX_HOME`, `COPILOT_HOME`, `GEMINI_CLI_HOME`, `OPENCODE_CONFIG_DIR` and
  `OMP_PROFILE`. "The Assistant does not set variables that choose a
  provider, an endpoint or a key. Set NAME yourself in the workspace's
  environment settings." When a call names several, NAME is the first in
  name order; a NAME shaped like a secret is not shown, and the refusal is
  the card's sentence for text shaped like a secret.
- A GitHub or deploy-key source for an import or a mirror: "auth deploy-key:
  a GitHub or deploy-key source is set up only by you, by hand; the
  Assistant sets up public sources."
- Turning subsessions, or one choice of them, on, since subsessions may cost
  money: "child.settings: only you turn subsessions on, in Settings →
  Subsessions; the Assistant turns them off"

The delete card puts unmerged work first: "N sessions have work on no
branch the server knows is merged." A session with commits on no merged
branch, or with a pull request that was open when Cloudfield last checked,
counts, and its row names them. The card is refused while a session is not
ended: "Session ID is STATUS; close or stop unfinished sessions before
deleting the workspace." The button names the workspace; there is no name to
type. A delete card lists every session it deletes. A workspace whose list
does not fit a card, over 199 sessions or past the card's 32 KiB size limit,
which long titles and unmerged work reach sooner, is refused: "A delete card
lists every session it deletes, and the N sessions of NAME do not fit on
one. Delete NAME from its page in the dashboard." So is a workspace with a
session in another workspace you cannot see: "1 session of NAME is in a
workspace you cannot see, and a delete card lists every session it
deletes." The card runs the delete's own checks first, so a workspace that
a schedule still uses is refused with the server's error, and it counts the
team notes and knowledge items it deletes. Making the card fetches nothing.

`access_revoke` is refused before the card while the member has a session
or a schedule in the workspace, naming each. For a super admin, who reaches
every workspace, the card says "NAME keeps access to WORKSPACE as a super
admin; this removes only their grant."

A workspace card names the workspace and each member by name and id. It
pins the members who reach the workspace, by ownership, a grant or their
server role, as a count and a digest of each one's id and role there, so a
card made before someone gained or lost access, or changed role, does not
run; a rename does not change it. A card reads again when you approve it
the values it shows: the switches, origin, variables and egress hosts, the
mirror, the member's access and when it was granted, the members who reach
the workspace, your subsession settings, the workspace's sessions, notes
and your role. A settings change, an environment change, an access removal and
a delete check them again in the same step that writes. If one changed,
nothing runs and the card names it.

When an approved action's reply says part of it failed, such as an import
whose workspace was made but whose mirror could not fetch, an agent install
that exited non-zero, or a commit or push the server refused, the call fails
with `ACTION did not finish: ERROR. Its reply: REPLY`, and the card is
recorded failed with that error, whether the call waited for your approval
or the card ran after it stopped waiting. The audit history records the call
as `error -32603`.

## Your own settings

`aether_workspace_admin` also changes your own settings and has the
Assistant do less on its own. Each action but `rules` is a card. `rules`
runs at once, with `assistant-actions` on, and lists each of your approval
rules as its `id` and `wording`, so that `rule_revoke` can name one.

| Action | Method | The card shows | Button |
|---|---|---|---|
| `notifications` | `notify.prefs.set` | Each setting it changes, before and after | **Change** |
| `rename`, `color`, `git_identity` | `member.rename`, `member.color`, `member.git` | Your name, color or git name and email, before and after | **Change** |
| `login_rename` | `agent.login.rename` with `agent: claude` | The login's name before and after | **Change** |
| `linear_disconnect`, `slack_unlink` | `linear.disconnect`, `slack.unlink` | What is disconnected | **Disconnect** |
| `connector_revoke` | `connector.revoke` | The connector, its client and scopes | **Revoke** |
| `invitation_revoke` | `member.invitation.revoke` | Who was invited, as what, and who made the invitation | **Revoke** |
| `grant_revoke` | `grant.revoke` | The grant's capabilities now and after | **Revoke** |
| `rules` | `assistant.rules` | No card; runs at once | |
| `rule_revoke` | `assistant.rules.revoke` | The rule's whole wording, what it covers and its method | **Remove rule** |

A notification card that turns pushes off says `Cards waiting for you still
push.`

A `slack_unlink` card removes only the Slack link it showed, and that link
gets the last message. If you link Slack again before it runs, the new link
stays: `slack.unlink: nothing was unlinked: your Slack link changed after
the card was made.`

The Assistant acts only on you. It refuses, before any card and again when
the call runs:

- another member's name, color or git identity: "Only you change another
  member's profile, from Members."
- another member's connector, also for a super admin: "Only the connector's
  owner revokes it from the Assistant."
- a Codex login: "only you change your codex logins; the Assistant changes
  Claude logins".

What decides which login a session uses and bills stays with you, even on a
card: the order and automatic use of your logins, removing a login, and
stopping an account share, which moves a teammate's sessions to another
login. The Assistant is not offered these, and the server refuses them from
it: "agent.login.order: only you change which login your sessions use and
bill, on the Agents page; the Assistant does not" and "account.revoke: only
you stop sharing your account, with cloudfield account revoke; the Assistant
does not".

It never widens what it may do alone. `grant.set`, `ceiling.set`,
`delegate.resume`, `assistant.settings` and `assistant.confirm` are not
served to it with every option on, and their handlers refuse it: "only you
can change what the Assistant may do without asking, from the Cloudfield app
or the cloudfield CLI". `grant.revoke` and `assistant.rules.revoke` run from
the Assistant only on the card you approved for that call, with
`assistant-actions` on; from a connector they stay refused.

A notification card shows quiet hours whenever the change clears them. A
card reads its facts again when you approve it: your settings as shown,
your logins, the grant's version, your saved Linear key and the rule. A
grant revoke and a Linear disconnect compare them again in the step that
writes, so a grant or key replaced while the card waited is kept. If one
changed, nothing runs and the card
names it, for example `Nothing was run: Your grant changed after the card
was made. It was version 1; it is now version 2.` A fact shown as a
digest, such as a SHA-256, is named without its old or new value. A Linear key saved again
as the disconnect runs is kept, and the call fails with
`linear_disconnect did not finish: Nothing was removed: your saved Linear
key changed while it was being removed.`

## Sessions

With the server option `assistant-actions` on
([assistant.md](assistant.md#what-it-does-on-a-card)), the Assistant's tool
`aether_session_control` acts on one session. Every action shows its card
first and runs only when you tap **Approve**; no approval rule, grant or
auto-approval passes it. On another member's session the card's
**Owned by** line names its owner, and when someone else holds the
session's control its **Controlled by** line names them.

| Action | Card title | What it calls | What runs |
|---|---|---|---|
| `interrupt` | Stop the current turn | `run.interrupt` | Its agent stops the turn the card shows and waits for your next message. |
| `set_model` | Change model and effort | `run.option.set` | An Enhanced session's model or effort changes. The card shows each value before and after, whole. |
| `wake` | Resume session | `run.wake` | A sleeping session wakes, or a session with no sandbox starts a new one on the account the card names. |
| `release` | Free the sandbox | `run.release` | The sandbox, its running processes and terminals are freed; the session, its checkout, branch and conversation are kept. Resume starts a new sandbox. |
| `cancel_wait` | Cancel a wait | `run.wait.cancel` | The wait the card shows returns cancelled to the session. |
| `cancel_launch` | Cancel a waiting launch | `launch.waiting.cancel` | One of your launches that waits for room is cancelled. The card shows its task whole. |
| `conversation` | Retry the conversation, or Start a new conversation | `run.conversation` | A session whose conversation is not open restores it, or starts a new one from a brief of the old one. |
| `subsessions` | Turn subsessions off, or Follow your subsession setting | `run.children.allow` | The session's subsessions turn off, or your own session follows your subsession setting while that is off. The card shows the setting before and after. Turning subsessions on, which spends the owner's accounts, is yours to do by hand. |
| `republish` | Publish branches again | `run.republish` | An ended session's unpublished branches are tried again now, for at most 5 minutes, as the server's hourly try does ([teams.md](teams.md#push-and-publish-bounds)). The card lists each branch and whether this try covers it. It commits nothing: only the heads it lists are published. |

Each card pins what it was made on: the session's owner, the member in
control, and what the action changes, such as the turn, the model, the
sandbox, the wait, the conversation error or the unpublished branches. When one of them changed
before you approved, nothing runs and the card names what changed.
A card that pins the sandbox shows its state in one Sandbox row, with
the time the session fell asleep if it did.

The server refuses, before any card:

- `interrupt`, `set_model`, `release`, and `conversation` on a Standard
  session, while another member holds the session's control:
  `<method>: <name> controls session <id>, so <what is theirs>; ask them, or take control in the dashboard`.
- `interrupt` on a session in no turn. A turn that ended is none, even
  while the session waits on its tools.
- `set_model` on a Standard session, or one whose agent does not run over
  ACP.
- `cancel_launch` of a launch that is not one of your own waiting
  launches.
- `cancel_launch` of a launch whose task is over a card's body (32 KiB or
  1000 lines), naming the limit.
- `set_model` with a model or effort over 120 characters:
  `run.option.set: model is <n> characters; the limit is 120`.
- `subsessions` other than `off` on another member's session, `on` on
  your own, and following your subsession setting while it is on, each
  with its reason, such as
  `run.children.allow: only you turn a session's subsessions on, from its More menu (Allow subsessions); the Assistant turns them off`.
  The server refuses each again when the call runs.
- `republish` of a session whose final commit failed: that try commits
  first, so use **Publish again** in the dashboard or
  `cloudfield republish <session-id>`.

When the call runs, the server also refuses:

- `run.interrupt` from the Assistant without the turn the card showed, or
  while another turn, or none, is current. `run.get` shows the current
  turn's start as `turn_started_at`.
- `launch.waiting.cancel` of another member's launch:
  `launch.waiting.cancel: the Assistant cancels only your own waiting launches`.
- `run.release` while another member holds the session's control.
- `run.release` from the Assistant once the session has another sandbox
  than the card showed, compared under the release's own lock:
  `run.release: session <id> has another sandbox than the card showed; nothing was freed`.
  `run.get` names each sandbox in `sandbox.instance`, which the card
  shows as **Sandbox instance**.
- `run.republish` from the Assistant unless it is the call of a card you
  approved for that session:
  `run.republish: the Assistant runs this only from a card you approve in the Cloudfield app`.
  Nothing is tried either when the session's unpublished branches, read
  under the try's own lock, differ from the card's.

## Questions and launches

These need the server options `assistant-access` and `assistant-actions`
([assistant.md](assistant.md#what-it-does-on-a-card)).

### Launch on a branch, with an effort or a tool-request choice

With `assistant-actions` on, the Assistant's `aether_launch_session` also
takes:

| Field | Takes |
|---|---|
| `effort` | One of the agent's `effort_levels`, as `aether_launch_options` lists them |
| `branch` | The session's branch name, used as typed, at most 200 bytes |
| `permission_prompts` | `ask` or `allow`, for the tool requests of an Enhanced session |

A launch that names `branch` or `permission_prompts` runs only from its
card, after you tap **Approve**: no approval rule, grant or auto-approval
passes it, and its card offers no **Always approve**. With
`assistant-actions` off, the server refuses both from the Assistant:
`run.launch: branch needs the server option assistant-actions, which is off`. The card shows the
branch, the effort, the choice and the whole task. For `allow` its
**Always allow** line reads "Cloudfield answers every tool request from
this session and its subsessions with allow once, and does not ask you."
and warns "This session will run tools without asking you." Its button is **Launch with Always
allow**. A launch that names `effort` alone
passes a rule whose key names the same effort, as before.

The card of a launch with extra repositories (`extra_workspace_ids`) or a
`linear_issue_url` lists every repository and the issue link whole, on
their own lines. Either card also shows the model whole, under **Model**,
and every account the session may fall back to, each with its member id:
in order under **Falls back to** for `fallback_account_member_ids`, or
the accounts shared with you under **May fall back to**. A list too long
for one card line (1000 characters) is refused before any card, naming
its line. The card pins those accounts: if the accounts it may fall back to
differ when you approve, nothing launches and the card says
`Nothing was run: Accounts it may fall back to changed after the card was
made.`, with the account ids before and after.
This card offers no **Always approve**, and no approval rule passes it.

The server refuses `login`, `limits` and `cached_base` from the Assistant:

```text
run.launch: login, limits and cached_base are not accepted from the Assistant; launch from the dashboard or `cfd session` to set them
```

An effort the agent does not list, and a branch over 200 bytes, are
refused before any card:

```text
run.launch: effort max is not one of Claude Code's levels: low, medium, high
run.launch: branch is 201 bytes; a branch name takes at most 200 bytes
run.launch: agent codex is not one aether_launch_options lists for this account
```

A `branch` of only spaces is refused as `branch is blank`, not read as no
branch. A launch with an `effort` is never answered with a recent session
of another effort, and a launch from a `template` refuses `effort`, as it
refuses `model`.

Every other rule for a branch name is the server's when the launch runs;
its refusal, such as a branch that already exists, is the card's outcome.

### Answer a session's question

With `assistant-actions` on, the Assistant answers a question that is open
in Needs you on a card, whether or not you use grants. The card shows the
question, the answer (an option as `id · label`, or the words whole), where
the answer goes (the session's next prompt, its inbox, or the session it
reports to), with the id of the session that reads it, and that it is sent
as your answer. A question that already took its default says the answer
arrives late. **Send answer** runs it. Like the other actions here, an
answer runs only in a turn you started, and the Assistant reads back only
the question's state and version, and on a repeated answer whether it
still waits to reach the session (`delivery`). A
[one-off session](assistant.md#while-you-are-away)'s answer gets no card:
it is recorded as its pick.

The Assistant does not answer, even on a card:

- a question for a person:
  `question.answer: question <id> is for a person, so the Assistant cannot answer it, even on a card; open it in Needs you: <link>`.
- a question on a session another member controls:
  `question.answer: session <id> is <name>'s to answer now; ask them, or take control in the dashboard`.
- words over 4096 bytes.

If the question was answered or took its default, or where the answer goes
changed, between the card and **Send answer**, nothing runs and the card
says which:
`Nothing was run: Question changed after the card was made. It was open; it is now answered.`
A teammate who takes control of the session before then gets the question,
and the card is refused.
If the session that reads the answer changes while the answer is being
written, for example because a subsession ended and its parent would read it
instead, nothing is written:
`Nothing was run: the session that reads an answer to question <id> changed after the card was made; ask again for a new card`.

A question the session replaced is past version 1. The Assistant answers it
by the version it read, which `aether_needs_attention` lists and
`aether_answer` takes as `version`. The card shows
`Version: 2 (the session replaced its question once)` and pins that
version, with the session's pick and its reason for that version
(`Session's pick` and `Session's reason`) when it gave them. An answer to any
other version, or to none, gets no card:
`question.answer: question <id> is at version 3 now; read it again and answer that version`.
Neither does one to a version `aether_needs_attention` has not listed in
this conversation, such as one only that refusal named:
`question.answer: you have not read version 3 of question <id>; read it with aether_needs_attention, then answer the version it shows`.
No grant passes an answer to a replaced question; only its card does. If
the session replaces the question again while the card waits, nothing runs
and the card offers **Ask again**:
`Nothing was run: the session replaced this question; it is at version 3 now.`
Should the session replace it as the answer is written, the server refuses
it with
`question.answer: question <id> changed: it is at version 3 now; review it again and answer that version`,
and the card ends the same way, with **Ask again**.

The card's call carries an `idempotency_key` made from the question, the
version and the answer. When the Assistant sends the same answer again, for
example after a lost reply, it first asks the server for the result that
key already had (`question.answer` with `replay_only`, which answers
nothing and writes no audit entry) and returns it without a second card.

### Follow up on a session

The tool `aether_session_follow_up` takes an `action`; every action is a
card you approve, and no approval rule, grant or auto-approval passes it.

| Action | Takes | Calls | Button |
|---|---|---|---|
| `dismiss_question` | `question_id` of a question open in Needs you, not one for a person | `question.dismiss` | **Dismiss question** |
| `side_ask` | `run_id`, `question` | `run.side.ask`, answered by the session's own agent | **Ask** |
| `resolve_message` | `message_id`, `outcome` `done` or `deleted` | `run.room.resolve` | **Mark resolved** |
| `take_back_message` | `message_id` of a message you posted | `run.room.take_back` | **Take back** |

The `side_ask` card pins the session's owner; if the session was handed to
another member before **Approve**, nothing runs, for example
`Nothing was run: Session owner changed after the card was made. It was <member id>; it is now <member id>.`
`run.side.ask` from the Assistant refuses `use_assistant`. The
`resolve_message` and `take_back_message` cards show the message whole, who
wrote it and its session; if the message changed before **Approve**, nothing
runs.

## Team knowledge

Your Assistant can read your workspace's rules and propose a new one on a
card. A workspace admin still approves it in **Knowledge**
([knowledge.md](knowledge.md)). The tool `aether_team_knowledge` works only in
a workspace with Knowledge switched on; elsewhere it answers
`daily.knowledge.read: knowledge is not switched on in <workspace>`, or
`daily.knowledge.propose: ...` for a proposal.

| Action | Takes | Calls | Card |
|---|---|---|---|
| `list` | `workspace_id`, optional `type` (`rule`, `knowledge`, `lesson` or `decision`); with `type` `rule`, optional `directive` `true` or `false` | `daily.knowledge.read` | None: it runs at once |
| `search` | `workspace_id`, `words`, optional `type` | `daily.knowledge.read` | None |
| `show` | `workspace_id`, `id` | `daily.knowledge.read` | None |
| `propose` | `workspace_id`, `text`, optional `scope` (`workspace`, `repository`, `path`, `member` or `run`) and `scope_ref`; for a directive, `directive` `true` and `expires_at` within 24 hours | `daily.knowledge.propose` | **Propose rule** |

`list` returns the newest 50 active items, and with `directive` the newest 50
active rules with that mark; `directive` with another action or type is
refused. `search` returns the best 10; `show` returns one item in any state
with its versions. The text is a teammate's or
an agent's, so it reaches the Assistant marked untrusted and counts as a read
that returned text ([assistant.md](assistant.md#what-it-reads)): the
Assistant asks before every action for the rest of that conversation.

The **Propose a team rule** card names the workspace and shows the rule
text whole, what it applies to, whether it is a rule or a directive, a
directive's expiry in UTC to the nanosecond, and who approves it: a
workspace admin; the member a `member` scope names or the owner of a `run`
scope's session, by name and member id; and you, for a rule on your own
sessions or one of them. A member hidden from you, as one outside your
workspaces is, is refused as one that does not exist: `daily.knowledge.propose: no member
<id>`.

Before any card the server runs the checks `knowledge.propose` runs, in its
order: your push access, the type, the text (at most 2048 bytes, no secret),
the expiry and the scope, then refuses a rule equal to an active or proposed
one in the same scope. A refusal names the check, as `knowledge.propose`'s
does, for example `daily.knowledge.propose: text is 2049 bytes; a rule holds
at most 2048`. A proposal that names an existing rule is refused:
`daily.knowledge.propose: propose a new rule; change rule <id> in
Knowledge`.

After **Approve** the proposal is saved as yours and waits in **Knowledge**
like any member's proposal. The card pins Knowledge being on in the
workspace, your role there, a session scope's owner, and the active and
proposed rules in the proposal's scope, by id, version and state. If any of
them changed, nothing is saved, for example `Nothing was run: Knowledge in
the workspace changed after the card was made. It was on; it is now off.`
The Assistant never writes, approves, supersedes, withdraws or restores a
rule.

## Session terminals

With `assistant-actions` on, the Assistant starts, resizes and stops a
session's shell ([terminal.md](terminal.md#session-shells)) through the tool
`aether_session_drive`. Every call is a card you approve; no approval rule,
grant or auto-approval passes it.

| Action | Takes | The card shows | Button |
|---|---|---|---|
| `terminal_start` | `run_id`, and `cols` and `rows` (80 × 24 when left out) | The command `/bin/bash -l`, which runs in the session's checkout with the Cloudfield home and git identity of the person who started the session (a handoff keeps them), in a line that reads `Runs with: your Cloudfield home and git identity` or `Runs with: Ada's Cloudfield home and git identity`, and, with `assistant-carry-answers` on, for a carried session whose newest sandbox started restricted, `Runs in: this session's restricted sandbox, without the owner's GitHub login`; the agent sign-in the session spends, and `This session's agent sign-in is in this sandbox.` A session without bash fails the start; no other shell runs | **Start terminal** |
| `terminal_steps` | `run_id`, `terminal_id`, and `steps`: 1 to 20 resizes, each `{"kind":"resize","cols":120,"rows":40}`, 1 to 500 columns and rows | Every step, numbered | **Resize** |
| `terminal_stop` | `run_id`, `terminal_id` | The shell, who started it and its size, and that stopping ends its process | **Stop terminal** |

Only you type into a shell or start one with a command. The Assistant
refuses both before any card:

```text
daily.drive: only you type into a terminal, in the session's Terminal tab; the Assistant starts, resizes and stops a terminal
daily.drive: only you start a terminal with a command, in the session's Terminal tab; the Assistant starts the account shell
```

A session keeps four shells you started, ended ones included. When a new
shell needs the place of an ended one, whose output its tab still shows,
the Assistant's start refuses rather than close it:

```text
scheduler: shell limit reached: starting a shell would close the ended tab Shell 2 and its output; start one yourself with New shell in the session's Terminal tab, which takes that tab's place
```

Making a terminal or browser card reads the session as it is: on a session asleep or
falling asleep the Assistant makes no card, gets
`daily.drive: the session is not awake; wake or resume it, then ask again`,
and wakes nothing. Approving the card reads the session again, so a card
approved after its session fell asleep runs nothing, wakes nothing and
ends in the same words. A session that falls asleep after that read,
before the steps start, is woken by them but never built a sandbox. A
session with none, released or with its sandbox removed while it slept,
refuses the card's call; resume the session first:

```text
scheduler: the session has no live environment: the session has no sandbox; resume it first
```

A start card pins, by member id, whose session it is, whose home the shell
runs in and whose agent sign-in it spends; another member taking the
session, one of the same name included, runs nothing:
`Not run: terminal start changed after this card was made.` A card names
a shell as its tab reads, such as `Shell 1` for the shell whose
`terminal_id` is `tab-1`. A resize or
stop card pins the shell's incarnation, shown as its first 32 hex digits. A shell started again under the same name runs nothing:
`Not run: terminal Shell 1 changed after this card was made.`
A shell whose process has ended gets no resize or stop card, and a card
approved after it ended runs nothing:
`daily.drive: Shell 1 has ended; start a new shell`. A shell that ends
while the steps run stops them in the same words:
`Stopped at step 2: Shell 1 has ended; start a new shell`.

The card's steps run only while nobody drives the shell:
`Someone is driving Shell 1. The Assistant waits until it is free.` The
Assistant then holds the shell, and its toolbar reads **The Assistant
controls this shell.**, until the steps end, for at most 2 minutes. While
they run, the card shows **Stop steps**, which stays at the card's foot on a
phone. The approved card in the list of cards shows Stop steps while the card in
the conversation is out of sight, so it stays in reach with another card
waiting or after the Assistant's turn ended, and the panel never shows two.
Stop steps pressed from the moment you approve, before the first step, runs none
of them, a server restart in between included, and the card says
`Stopped: you pressed Stop steps.`; a start card has no Stop steps. Once the last
step has returned, Stop steps says `Nothing to stop: the steps already ended.` The steps end before the next
one, and the card says why:

- `Stopped at step 2: you pressed Stop steps.`
- `Stopped at step 2: Pat took over.`, after **Take control** in the Terminal
  tab.
- `Stopped at step 2: the Assistant was turned off.` or
  `Stopped at step 2: the Assistant was paused.`
- `Stopped at step 2: 2 minutes passed.`

A stop card succeeds only when the shell's process is seen to end. Otherwise
the card, the Assistant's tool result and its record of the card fail with
`Stop not confirmed: terminal Shell 1's process was not seen to end; it may still be running.`
The audit log records that call with code `-32006`, which no other failure
uses.

A server restart ends them too. Your steer on the session, your membership
and the session's login are read again before each step. A card that ran
marks each step it sent with ✓, a step that took effect before Off, Pause
or a failed check ended the steps included:
`Stopped at step 3: the Assistant was paused.` marks steps 1 and 2. The Assistant reads back the shell's name,
size and process state, never its screen.

## Session browser and captures

The same tool, `aether_session_drive`, opens, steps and closes a session's
browser, the one its Browser tab shows, and keeps or deletes the session's
captures: PNG screenshots of its browser or a terminal, each with the id of
32 hex digits the server gave it
([coordination.md](coordination.md#development-terminals-browser-and-captures)).
Every call is a card you approve; no approval rule, grant or auto-approval
passes it. A browser card opens a page, navigates, scrolls, sets the
viewport, waits for text, an address or the page to load, resets the
browser, or closes the page.

| Action | Takes | The card shows | Button |
|---|---|---|---|
| `browser_open` | `run_id`, `url`, an http or https address | The URL, its Host line, and whether the browser is running (`Running; opens a new page`) or not (`Not started; opening starts it`) | **Open browser** |
| `browser_steps` | `run_id`, `steps`: 1 to 20 | The selected page's address and title, a Host line for each host its steps navigate to, and every step, numbered. Titled `Reset the browser` for a reset alone, and `Use and reset the browser` for steps that end in one | **Use the browser**, or **Reset browser** when the last step is a reset |
| `browser_close` | `run_id` | The selected page's address and title, and `the page closes, with anything typed in it and not saved.` | **Close browser** |
| `captures_keep` | `run_id`, `capture_ids`: 1 to 20, and `notes`, at most 2 KiB | Each capture in a row: what it is of, `Browser: <address>` or `Terminal Shell 1`, when it was taken in your clock, then its id; the notes whole, in Notes lines; `Kept for: Your team, as the session's evidence`; `Kept with them: The session's checkout revision and its transcript` | **Keep** |
| `captures_delete` | `run_id`, `capture_ids`: 1 to 20 | The same captures, and `the captures are deleted and cannot be brought back. Copies already kept as the session's evidence stay.` | **Delete** |

A card shows an address it opens or navigates to whole, path and query
included, or there is no card; the selected page's own address is cut to a
card line, as below. It shows, pins and runs the address as the browser
writes it: the
host in lower case and international names in punycode, so `bücher.example`
reads `xn--bcher-kva.example`; `127.1` as `127.0.0.1`; an IPv6 address in
its short form; no default port, so `http://LOCALHOST:80/` reads
`http://localhost/`. Each part of an address is screened on its own: a host
such as `auth.localhost:3000` shows, a token in the path or query refuses
the card. It also refuses an address with sign-in details in it, a step it
cannot show where it goes, and a card with more hosts than it has lines:

```text
daily.drive: step 1 navigates to an address with a user name or password in it; a card never sends sign-in details in a URL
daily.drive: step 1 goes back, whose address the card cannot show; navigate to a URL instead
daily.drive: the steps go to 15 hosts; this card shows at most 13
```

| Step | Takes | The card shows |
|---|---|---|
| `navigate` | `url`, or `direction`: `reload` | `navigate: http://localhost:3000/settings` |
| `scroll` | `delta_x`, `delta_y`; it turns the mouse wheel at the middle of the view, so it scrolls what is under that point: a scrollable panel there, else the page | `scroll by 0, 400 at the middle of the view` |
| `viewport` | `width`, `height` | `viewport to 390 × 844` |
| `wait` | `condition`: `text` or `url` with `match`, or `load` | `wait for text: "Saved"` |
| `reset` | nothing; only as the last step. The card's Lost line reads `every page in the session's browser closes, with anything typed in it and not saved.` | `reset: every page in the session's browser closes, and a new browser starts` |

Clicking, choosing and typing in a page stay with you, in the session's
Browser tab. When a task needs one of them, the Assistant tells you at once
and makes no card for it. The tool and the server refuse such a step,
whatever the case of its kind or the element it names, steps on an action
that takes none, a step its action does not take, and a step that is not a
JSON object, names a field twice or in another case, or whose kind is not
text, before they read the session:

```text
daily.drive: only you click, choose or type in a page; do it in the session's Browser tab
daily.drive: browser_open takes no steps; only terminal_steps and browser_steps take steps
daily.drive: step 1 is not a step; a step is a JSON object that names each field once, in lower case
daily.drive: step 1 is "hover"; a browser step is navigate, scroll, viewport, wait or reset
daily.drive: step 1 is "click"; a terminal step is a resize
```

A card pins the browser's incarnation, shown as its first 32 hex digits,
the selected page, its address and its revision. If one changed before you
approve, nothing runs:
`Not run: the browser changed after this card was made.` The revision
moves when the page loads another document or its address changes in any
part, also past where the card cuts it; not when a frame inside it loads
or the page rewrites its history at the same address. The browser checks
it again before each step and once more right before a step acts, so a
page whose address changed after you approved runs nothing, and a wait
whose address moved before it answered is refused. A page the browser
has just opened counts as loading until the browser follows its
address. A step on a page it cannot follow does not run, and an action
on that page in the Browser tab reads
`The browser cannot follow this page's address; reset the browser`. The page's title
is shown, not pinned, and the session's title is shown as the card's
target only: a new title of either changes nothing.

A card is made only on a page that has loaded and has its title: the
Assistant waits up to 5 seconds for it. A browser or capture call that
goes a second with no card reads
`Waiting for the page in the session's browser` in the panel until its card
shows or it ends. A page still loading after the wait gets no card:
`daily.drive: the page is still loading; ask again when it stops`. A
title holding a character a card cannot show, such as a direction mark,
shows as the session's id. A page address or title longer than a card line,
or holding such a character, is cut there and marked, such as
`cut at 6 characters: Orders`; the card is still made.

Any step that leaves the page on another host than the card shows, a
scroll or a reload included, stops the steps after it ran. A reset runs
only on the page, revision and host the steps before it left; the browser
checks them again just before it closes its pages. A browser that cannot be
reached is not restarted for it, and a browser started before this check
existed refuses it and closes nothing:

- `Stopped at step 3: the page went to sso.example.com, not localhost:3000.`,
  or `Stopped after step 3: …` when it was the last step. The Assistant
  reads `Stopped at step 3: the page left the host the card showed.`, and
  no host at all.
- `Stopped at step 4: the page changed; the browser was not reset.`
- `Stopped at step 4: the session's browser is older than this server and cannot check a reset. Restart the session's browser, or reset it yourself in the Browser tab.`
- `Stopped at step 2: the wait timed out after 10 seconds.`

The Assistant uses only the server browser, never a [desktop
preview](local-gateway.md#forwarding-a-port) you share from the Browser tab's **Desktop**
button. While you share one, it makes no browser card, an approved card
runs nothing, and steps under way stop before the next:
`daily.drive: this session is showing a desktop preview; the Assistant uses only the server browser. Switch the Browser tab to Server browser, then ask again`,
or after a step, `Stopped at step 2: this session is showing a desktop preview; ...`
in the same words. Retry works once you switch back to **Server browser**.

The steps take the browser only while nobody drives it:
`Someone is driving the browser. The Assistant waits until it is free.`
Opening or using the Assistant hands back the browser if you are driving
it, so a browser card you approve runs; nobody else's hold is ever taken.
A shell you drive is not handed back this way: press **Release** first.
While they run, the Browser tab's toolbar reads **The Assistant is
driving** with **Take over** beside it, also while a step's page is
still loading, and the card shows **Stop steps**. A spinner on the
reload button marks a page still loading. **Take over** pressed during a
step's page load takes effect when that load ends or reaches its time
limit; until then the button reads **Taking over when the page finishes
loading** and takes no second press. If the steps end first, as after
Stop steps, the waiting takeover takes the page when nobody holds it, and
otherwise the toolbar names who drives, with **Take over** again. To end
the steps at once, press **Stop steps**: on the card, or beside **Take over** in the Browser tab
while your own Assistant drives, where it says what the card's Stop
steps says until the card ends. Stop steps, Off, Pause, a takeover, the
2 minutes and a server restart end them as they end a terminal's steps; a
takeover during a wait ends them at that wait, naming who took over even
when the page changed under the wait. A page still loading from a step
they sent stops loading when they end or the step's time limit passes,
so it stays on the page it was on.
The same holds for anyone's load from the Browser tab when their hold on
the browser ends. When the browser is reset
or restarted while they run, the card says
`Stopped at step 2: the Assistant no longer holds the browser.` A failure
the browser or its connection reports reads
`Stopped at step 2: the browser did not complete the step.`, or
`Stopped: the browser did not complete the step.` before the first step,
and a first open that fails reads
`Stopped at step 1: the browser is unavailable; the session's Browser tab says why.`
The Assistant never gets the page's, the browser's or the connection's
own words for a failure, a timeout included, only fixed sentences: a card it
cannot make reads `daily.drive: the browser is unavailable; the session's Browser tab says why`
or `daily.drive: the browser could not read the page; ask again in a moment`.
The Assistant
reads back how many steps ran, never the page's address, title or anything
it shows. A kept capture is kept once per card, in the evidence packet
whose id the Assistant reads back. As for a terminal, a step whose own call
took effect before it failed is marked ✓, a capture deleted or kept
included; a page read before a step never marks it.

A capture keeps the first 2048 characters of its page's address. The
keep or delete card marks a longer one as cut:
`Browser, address cut at 2048 characters: http://…`. Captures whose table
is over 32 KiB get no card:
`daily.drive: these captures make a table of 42836 bytes; a card shows at most 32768 bytes. Name fewer captures.`

## Your environment

Your environment is your own sandbox on the server, where agent CLIs and
tools are installed ([environments.md](environments.md)). With
`assistant-actions` on, the Assistant stops, resets or drafts a recipe of
it, and installs or removes agents, through the tool `aether_environment`.
Every call is a card you approve, and no approval rule, grant or
auto-approval passes it.

| Action | Takes | The card shows | Button |
|---|---|---|---|
| `stop` | nothing | The terminal tabs it closes | **Stop environment** |
| `reset` | nothing | Your saved image, and `deletes the sandbox, unsaved changes and your saved image.` | **Reset environment** |
| `draft_recipe` | nothing | The drafted `~/.aether/environment.sh` whole, as a diff against the recipe it replaces | **Save recipe** |
| `agent_install` | `agent`, `enhanced` | The install command whole, and where it runs | **Install** |
| `agent_remove` | `agent`, a shipped one | The `~/.local/bin` links it removes | **Remove** |

`draft_recipe` drafts only in an environment that is already running, and
never starts one:
`daily.environment: your environment is not running. Start it first, then ask again: drafting a recipe runs commands in it.`
The recipe's `# Drafted by Cloudfield on` line holds the minute the server
first made the card; the Assistant cannot set it.

The card pins what it shows: your member id, shown as `you`, the environment's container
and version, the SHA-256 of the drafted recipe and of the recipe it
replaces, and whether the agent is installed. If one changed before you
approve, nothing runs, for example
`Not run: the drafted recipe changed after this card was made.`
The environment version changes whenever the environment is opened,
stopped, saved or reset, or a terminal tab is opened or reopened in it, so
a `stop` or `reset` card acts only on the
environment as it showed it; a save still running when you approve a
reset finishes first, and the reset then does not run. With your
environment stopped and no saved image, the Assistant makes no `reset`
card; reset a stopped sandbox yourself with `cloudfield env reset`. The Assistant reads back only what the change did,
such as the first 32 hex digits of the recipe's new SHA-256, never an install's output: an install
that does not finish answers
`daily.environment: the install did not finish. Run it in the environment terminal to see its output.`

Only you change an agent's config files, config snapshots and definitions,
in the dashboard or with `cloudfield profile` and `cloudfield agent`.
Asked to, including to remove an agent you define, the Assistant answers
`daily.environment: only you change an agent's config files, config snapshots and definitions, even on a card. Change them in the dashboard or with cloudfield profile and cloudfield agent.`

The Assistant does not:

- run a command of its own in your environment, or change any other file
  of your home.
- read or change a recipe, a `~/.local/bin` link, an agent's install
  folder or the npm package under `~/.local/lib/node_modules` that the
  agent or its Enhanced adapter installs into, when it is or holds a place
  where a sign-in is kept:
  a place in your home (`.ssh/`, `.netrc`, `.git-credentials`,
  `.config/gh/hosts.yml`, `.config/anthropic/`), every shipped agent's
  login and account config, the logins of agents your administrator
  defines, or the `credential_paths` of an agent you define. The path is
  refused before anything is read or an install runs:
  `<path> is where a sign-in is kept. The Assistant cannot change it; edit it in the Environment terminal.`
- show a card holding text shaped like a secret, such as a token in a
  drafted recipe.

A recipe the Assistant cannot show on a card or save gets one answer,
whatever the reason, so the answer tells nothing of what the file holds:
`daily.environment: the Assistant cannot show or make this change. Each edit's old text must be found exactly once in a text file with LF line endings, and the change must alter the file, keep it within 1 MiB, fit a card of 32 KiB or 600 lines, change no sign-in setting and show no control character and nothing shaped like a secret. Make this change yourself.`
