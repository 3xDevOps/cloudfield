# Assistant

Select **Assistant** in the dashboard and ask “Which sessions need my
reply?” A collaborator or admin can use it even before adding a workspace.
[Sign in](#first-use) to Claude Code or Codex separately for the Assistant.
It runs in its own sandbox. Usage counts against that agent account.

Before sending, choose **Inspect** to [review the page details](#what-it-sees)
and turn off page sharing if needed. Attachments you add still go with the
message. The Assistant acts with your permissions.
For example, ask it to start a session to fix a test. Review the
[approval card](#approve-an-action) unless you already allowed the action.
People who can view the new session can read its task.
[What the server stores](privacy.md#the-assistant).

To install a tool for future sessions, use your
[environment](environments.md#install-tools-in-your-environment) and choose
**Save environment** for system packages.

**Developer nightly.** These builds for rapid iteration also let you
[turn off the Assistant](#turn-it-off), ask [side questions](#side-questions),
manage [grants](#grants-and-pause) and choose a [model](#model).

## Where it runs

Each member's assistant runs in a sandbox of its own, created from the
server's standard image: the container `cloudfield-run-assistant-<member>` or
`cloudfield-run-assistant-next-<member>`, or with `session-runtime vm` the VM unit
`aether-vm-assistant-<member id>.service` or
`aether-vm-assistant-next-<member id>.service`. The two take turns.
Your sessions and your [environment](environments.md) (the persistent sandbox
`cfd terminal` opens) cannot see it:

- Its home is `<data>/assistant/<member>/home` on the server. It mounts
  nothing from your home or any other member's: no `CLAUDE.md`, `AGENTS.md`,
  `~/.claude`, `~/.codex`, `~/.local/bin` and no agent login.
- Its working directory is `/assistant`, which holds the server's
  instructions and is read-only.
- Its Enhanced adapter is in `<data>/assistant/<member>/install/<agent>`,
  mounted read-only under `/opt/aether-assistant` and first in its `PATH`.
- `/etc/claude-code` and `/etc/codex`, where the agents read managed
  settings, are read-only and hold only what the server writes there:
  `/etc/claude-code/managed-settings.json` denies Claude Code's
  `ScheduleWakeup` and `CronCreate` tools and sets `cleanupPeriodDays` to
  3650, and `/etc/codex` is empty unless `assistant-sandbox` is on
  ([below](#with-assistant-sandbox-on)). The
  server also rejects a Claude Code permission request for either tool and
  records no timer from a call that completes anyway. The conversation
  shows why: `ScheduleWakeup is refused: the Assistant has no timers of its
  own`. A request whose tool call names no tool within 5 seconds is
  rejected too, with `A permission request is refused: its tool call <id>
  named no tool within 5s`.
- Claude Code's auto-memory is off for it.

Each start of the assistant replaces its container, so nothing the agent
changed outside its home survives. In the home it keeps only the sign-in file
and the files that resume the conversation: `~/.claude/projects` for Claude
Code; `~/.codex/sessions` and `archived_sessions` for Codex. Settings, hooks,
instructions, MCP servers, skills, memories and Codex's `session_index.jsonl`
and `state_*.sqlite` files are deleted, and `~/.claude.json` is written again
with only the onboarding flag.

With `session-runtime vm`, Codex keeps its SQLite databases on a 1 GiB disk
of the VM's own, as in a session VM
([harnesses.md](harnesses.md#agents-in-session-vms)): a WAL database works
only on a disk of the VM's, not over the file service that serves the home.
`CODEX_SQLITE_HOME` points at `~/.codex/vm-sqlite`, where the disk is
mounted. Each VM gets an empty disk,
`<data>/assistant/<member>/vm-databases/assistant-<member>/disk.img` or
`assistant-next-<member>/disk.img` beside it, which the next VM under that
name replaces; removing the assistant removes it. Conversations still
resume, from `~/.codex/sessions`.

With the server option `assistant-sandbox` on, the server measures
`<data>/assistant/<member>` at each start of the assistant, when an
adapter or a one-off session ends, and after **New conversation**. The
conversation files in its home and the history (`items.jsonl`,
`history/`, and the ended conversation's `items.jsonl.ended-<n>` while
**New conversation** replaces it) may take 2 GiB together. At or over that, or with more than
2,000,000 files and folders in one part or folders nested more than 256
deep, a new turn, one-off or side question is refused with the size it
measured, for example:

```
scheduler: your Assistant's files take 2.1 GB, over their 2.0 GB limit (conversation files 1.9 GB, history 0.2 GB, measured 2026-12-15 10:04:00 UTC). New turns start again below it: New conversation deletes the conversation files; Delete history deletes the history
```

A sign-in is never refused. Each start measures after it deletes what the
agent left in the home, so only the files it keeps count, and refuses only
on its own measure: the next start after **New conversation** or **Delete
history** passes once the files are below the limit. One-off logs
(`one-offs/`), the adapter install, the managed settings and the VM
database disks count in your disk use, not in the limit.
`cfd member assistant` shows the last measure as
`files  <size> of <limit> (conversation <size>, history <size>; measured <time>)`.
Disk cleanup counts the whole directory in your use
([failure-handling.md](failure-handling.md#recover-from-disk-pressure)),
at least at its last full measure when its files were too many to measure,
and deletes nothing in it.

The assistant starts again after every turn. When a turn ends, the server
stops the adapter and everything the turn started, including commands left
running in the assistant's shell and the agent's own timers, then starts the
next adapter in a new container, which resumes the conversation. When the
stop or that start fails, the old container ends at the next start that
succeeds. A message sent the moment a turn ends waits for that start.

While you use the assistant, the server keeps a second, empty sandbox ready,
created from scratch with nothing in it from any turn, and the next start
runs there instead of creating one; the turn's sandbox is still destroyed and
the home cleaned first. It is removed 5 minutes after the assistant last
started, when the assistant is removed, and when the server stops; a server
start removes one an earlier server left.

The ready sandbox costs one extra container per member using the assistant,
or with `session-runtime vm` one extra VM (about 160 MiB of host memory,
measured with VMs of 1 GiB and one CPU), for up to 5 minutes after their
assistant last started. There is no setting for it. The server makes it only
when it has room for another start without stopping anything; otherwise the
next start creates its container as before.

The sign-in file must hold only what a sign-in writes. Claude Code's
`.credentials.json` keeps `claudeAiOauth`; Codex's `auth.json` keeps
`auth_mode` (`chatgpt` or `apikey`), `OPENAI_API_KEY`, `tokens` and
`last_refresh`. Anything else, such as a gateway URL that would receive your
prompts, is removed, and that start fails with the keys it removed. **Retry**
starts with the rest. A sign-in file over 64 KiB is deleted.

On every start the server itself checks the sign-in with the vendor before
the container starts. It refreshes the token at the vendor's sign-in service
(`platform.claude.com` for Claude Code, `auth.openai.com` for Codex), writes the
new tokens back into the home, and asks which account they belong to: Claude
Code's profile endpoint at `api.anthropic.com` names the account and
organization, and Codex's new tokens name the ChatGPT account. A Codex API-key
sign-in is not refreshed; its key is the identity. The first start of either
agent after you sign in records that account outside the home, before any
agent runs; one that cannot be verified then leaves that agent not signed in.
Every later start must find the same account, or fails with `the assistant's sign-in changed since you signed in.
Sign in again`.

So the assistant cannot start without reaching the vendor: when it is
unreachable or answers with an error, the start fails with `couldn't verify
the assistant's sign-in with <vendor>: ...` and the sign-in stays. When the
vendor refuses the refresh token, the agent is no longer signed in. A server
that stops between refreshing and writing the new tokens back leaves a used
refresh token, so the next start asks you to sign in again.

On the first start, and after a server upgrade that pins a newer adapter, the
panel shows **Installing** while a short-lived container,
`cloudfield-run-assistant-install-<member>`, runs `npm install` of the pinned adapter
into that directory. It needs network access to the npm registry. The adapter
carries the agent itself: the Claude Code binary of its Agent SDK, or the Codex
version Cloudfield pins with the adapter. Neither updates on its own; both move
when a server upgrade pins a newer version.

### With `assistant-sandbox` on

The server option `assistant-sandbox` (off by default,
[install.md](install.md#server-options)) puts the assistant under stricter
rules. The Assistant has no shell and no file tools. Everything it does is a
Cloudfield tool call, recorded in the audit log.

- Every Claude Code session it opens offers the model no built-in tool, only
  Cloudfield's `mcp__aether__*` tools, and loads no user-level settings,
  `CLAUDE.md` or auto-memory (`tools: []`, `settingSources: ["project"]`,
  `strictMcpConfig`, `autoMemoryEnabled: false`). The server titles each
  Claude Code session `Cloudfield Assistant` before its first prompt, with a
  `custom-title` line in the session's transcript
  (`~/.claude/projects/-assistant/<session id>.jsonl` in the Assistant's
  home), so every request runs on the session's model. An adapter version
  that stopped adopting that title would make one title request on another
  model, so the pinned adapter version moves only with
  `TestIntegrationAssistantEveryModelRequestKeepsTheRules` passing.
- Codex runs with no shell, patch, web search, image, goal, sleep, skill,
  memory or multi-agent tool. The built-in tools Codex keeps under these
  settings are its MCP resource reads, which find nothing because
  Cloudfield's MCP server offers no resources, and either `tool_search` or,
  on a model that calls tools from JavaScript, `exec` and `wait`; `exec`
  reaches only Cloudfield's tools and those reads. The model's catalog entry
  lists no experimental tools.
  The rules hold for every thread Codex starts, not only the conversation:
  each start writes them to `/etc/codex/config.toml`, and
  `/etc/codex/requirements.toml` enforces the feature, web search, feedback,
  update-check and model catalog settings over any other configuration.
  Its `request_user_input` tool is off
  (`tools.experimental_request_user_input.enabled = false`), and a question
  Codex asks gets `Cloudfield answers no question here; ask in your reply
  instead.` as its answer. Codex runs only on a model of its
  pinned catalog whose tool settings Cloudfield checked; any other is refused
  with `scheduler: Codex <version> has no catalog entry for model <model>, so
  the Assistant cannot limit its tools; choose another model: <models>`,
  naming only the models its catalog can run, or ending `no model in its
  catalog can be used` when there are none. Each Codex session, new or
  restored, gets the title `Cloudfield Assistant` (ACP `session/set_title`)
  before its first prompt, so codex-acp runs no model turn of its own to
  title it.
- Claude Code's nonessential traffic and claude.ai MCP servers are off
  (`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`,
  `ENABLE_CLAUDEAI_MCP_SERVERS=false`), as are Codex's analytics, feedback and
  update checks.

Its sandbox has no network of its own: it reaches only its agent's hosts,
listed below, through the server. The container or VM has no network device
but loopback. Its main process, `aether-server egress-forward`, listens on
`127.0.0.1:3128`, which `HTTPS_PROXY` names, and passes each connection to
`<data>/assistant/<member>/tools/egress.sock`, where the server's egress proxy
answers for that member alone. The proxy takes only `CONNECT` to port 443 of
a host on the list of the agent the sandbox runs, looks the host up as an
absolute name, connects only to globally reachable addresses other than the
server's, holds at most 64 connections per member, and requires the TLS
connection to name that host and not hide its name:

| Agent | Hosts |
|---|---|
| Claude Code | `api.anthropic.com`, `platform.claude.com`, `claude.ai` |
| Codex | `chatgpt.com`, `api.openai.com`, `auth.openai.com` |

The sign-in runs in the same sandbox, so each list holds its sign-in hosts
too. A connection the rules refuse before the proxy answers `200` gets one
of:

- `cloudfield: the Assistant's proxy takes CONNECT only`
- `cloudfield: egress to <host>:<port> denied; the Assistant reaches only <agent>'s hosts: <list>`
- `cloudfield: egress to <host> denied: it resolves to <addresses>, and the proxy connects only to globally reachable addresses other than this server's`

A name the proxy cannot resolve within 10 seconds gets `502` and
`cloudfield: resolve <host>: <error>`.

The TLS check runs after the `200`, so the agent sees only a closed
connection, and the reason goes to the server log:
`cloudfield: egress to <host> denied: the TLS connection named <name>` or
`cloudfield: egress to <host> denied: the TLS connection hid its name (Encrypted ClientHello)`.

The server logs a member's first refusal of each host, whatever its
reason, for their first 20 hosts, then one line saying later hosts are not
logged. A host refused again, for the same reason or another, is not
logged again. A start whose proxy socket
cannot open fails with `scheduler: start the Assistant's network: <error>`.
The adapter install container is not under these rules; it still reaches the
npm registry.

## Open it

- Select **Assistant** in the sidebar next to **New session**, in the top bar
  when the sidebar is hidden, or the **Assistant** tab on a phone. A short
  peach stroke at its corner means an action waits for your approval.
- Press `Ctrl+Shift+Space` (`⌘Shift+Space` on macOS), even while a text field or
  a terminal has focus.
- Run **Ask Cloudfield** from the command palette.

Viewers do not see the assistant. On a wide screen the panel docks on the right
and can be resized. On a narrow window it floats over the page and `Esc` closes
it. On a phone it is a side sheet. Closing it keeps your unsent message.

## Turn it off

**Settings → Assistant → Use the Assistant** is on for every member until
they turn it off; each member sets their own. With it on, nothing starts
for the assistant until you send it a message.

With it off, the dashboard shows the assistant nowhere but that setting:
no panel, no Assistant button or phone tab, no `Ctrl+Shift+Space`, no
**Ask Cloudfield**, **Ask about this page** or **Ask the assistant to fix
this session** in the palette, no **Fix this** or **Ask the assistant** on a
failed session, no button beside a failing check or an open pull request,
no **Ask Cloudfield** on an empty board and no **Ask the Assistant**
during setup. Each of those places keeps its own actions: **Retry
Enhanced**, **Open in Standard**, **Sign in again** and the terminal login on
a failed session, the check's link to GitHub, the pull request's number,
**Watch PR** and **Add your repository** or **New session** on the board.
The shortcuts reference stops listing the assistant's resize handle, the
sign-ins export and import notice stays on your devices and Slack but not in
the panel, and Settings → Assistant shows the stored model without listing
the agent's models.

The server starts nothing for a member who turned it off and keeps no
sandbox ready. `assistant.start`, `assistant.prompt`, a sign-in for the
assistant and a connector's `assistant.ask` fail with `the assistant is off: turn on
Settings → Assistant → Use the Assistant to use it`.

Turning it off removes its sandboxes first (the one it runs in, the ready
one and an agent install's), which ends a sign-in or install in progress,
then stops the assistant's adapter, ending a turn that runs, and withdraws
every approval card that has not started, whether it waits for a decision
or was approved, so none runs and no notification announces one; its home, with the conversation, stays. A step that fails does not
skip the others, and the server finishes the cleanup for every member who
has it off when it starts again. Prompts still queued fail
with the same error. Nothing is deleted: the conversation, sign-in, model,
approval rules and grants stay, and turning it on again shows the same
conversation. Watches the assistant made stay, but send nothing while it
is off ([Assistant watches](watches.md#assistant-watches)). Turning it on
again starts nothing until your next message.

### What waits when you turn it on again

With the server option `assistant-wake` on ([While you are away](#while-you-are-away)),
turning it off also holds your [approval rules](#approval-rules),
[grants](#grants-and-pause) and [auto-approval](#auto-approval): until you
resume them, none of them passes a call, and a call one of them would have
passed shows you a card instead. Once the Assistant is on again and while
the hold stands, **Settings → Assistant** shows it under **Use the Assistant**, with the time it began,
each item it keeps and **Resume these**. The Assistant panel shows it in one
line in place of the auto-approval line, with **Resume these** and **What
resumes (N)**, which opens the same list. After a resume the dashboard
confirms `Resumed: a Pause or a revoked grant still stops what it covers.`
`cfd member assistant` names the hold too, with the time it began, and its auto-approve
line reads `on, held` while auto-approval is on;
`cfd member assistant resume` names it with what it keeps. With the option
off, turning the
assistant off and on changes none of them, and `cfd member assistant resume`
prints `nothing is held`. Once a server turns the option on, a hold written
while it was off applies, to a member who turned the assistant off or had it
off when the server was upgraded, until they resume. Turning it on again lifts the hold at once
only when you keep no rule, no grant, revoked or not, and auto-approval is
off. Otherwise select **Resume these** in the dashboard, or list what waits
and resume that list with the CLI:

```sh
cfd member assistant resume                     # list what the hold keeps
cfd member assistant resume --digest <digest>   # resume the list printed
```

The list names each rule, each grant by workspace and version, revoked,
expired and observe-only grants as well, and auto-approval. A rule or
grant in a workspace you no longer reach is listed without the workspace.
An item says what stops it even after you resume: your
[Pause](#grants-and-pause), a revoked grant in the rule's workspace, an
account no longer shared with you, or a workspace you no longer reach.
Resuming is all or nothing and lifts only the hold; revoke what you do not
want first. The resume is refused while the assistant is off. If anything
the list shows changed since you printed it, or you turned the assistant
off and on again, the resume fails with
`what resumes changed since you looked; review the new list` and shows
the new list; the dashboard puts it in place of the old one. Only you can resume, in the dashboard or with the CLI; the
assistant and connectors are refused. Each resume is a security entry in
the audit log.

## Side questions

For a session whose agent cannot answer [side questions](enhanced-sessions.md#side-questions),
**Ask my Assistant** uses your Claude Code Assistant. Each question needs
your approval. In Enhanced sessions this shares recent activity, including
excerpts of tool output and code changes, which can contain sensitive data.
A separate tool-free CLI runs in a clean sandbox with your
verified sign-in. It does not use or change the Assistant conversation, switch
agents or turn the Assistant on. The session's viewers can read the question
and answer. If the Assistant is busy, wait for it to finish before asking.
A side question reserves its sandbox until the answer arrives, so a new
Assistant prompt may wait for it.

## First use

With no ready agent the panel shows **Needs setup** and lists Claude Code and
Codex. An agent is ready when you signed it in for the assistant; a sign-in in
your environment does not count, because your sessions can change it. A row that
is not ready says `Not signed in for the assistant` and has **Sign in**.

**Developer nightly.** Open the Assistant and choose **Sign in** beside Claude
Code or Codex. Close the panel to continue without the Assistant.
**On v0.10.0**, the first time you open the panel, while no agent has ever
been signed in for the assistant, the panel starts the sign-in of the first agent the server
lists, Claude Code before Codex. It never starts one on its own again: the
server reports `sign_in_recorded` in the assistant status once any agent's
sign-in has begun (`<data>/assistant/<member>/signin/started`, kept when a
sign-in is abandoned or forgotten), and the dashboard starts at most one per
page load.
Otherwise select **Sign in** on a row.

On **v0.10.0**, follow the steps for the agent you chose.

- **Claude Code** - Select **Open Claude sign-in**. Sign in and paste the
  code from the browser into **Paste the code**. Select **Send code**.
- **Codex** - Select **Copy code**, then **Open Codex sign-in**.
  Enter that code in the browser and complete sign-in.

**Developer nightly.** Use **Open sign-in page** or **Copy link**. For Claude
Code, use **Paste code** in the panel. For Codex, copy the code from the
sign-in terminal.

The button opens only a URL on the vendor's own hosts (`claude.com`,
`claude.ai`, `anthropic.com`; `openai.com`, `chatgpt.com`), the newest one the
sign-in printed. After you send a code the terminal opens, since the sign-in
reports only there whether the code worked.

**Show terminal** shows Claude Code's sign-in terminal; when the sign-in exits or
cannot start, the panel shows the terminal and the real error. In **Settings >
Assistant > Sign-in** the terminal shows from the start.

Starting a sign-in deletes that agent's earlier sign-in, so what the server
records is what the sign-in writes. The sign-in is written to the assistant's
home only. Starting it stops a running assistant; the next prompt starts it
again, and a prompt sent while the sign-in runs fails until it exits. Select
**Done** when it exits.

The panel checks for a sign-in file. The server
[checks the account](#where-it-runs) when the Assistant starts.
When the sign-in expires or you want another account, use **Settings > Assistant
> Sign-in > Sign in again**.

After sign-in the panel asks once **How should your assistant act?**:
**Ask before acting** (recommended) keeps [approval cards](#approve-an-action),
and **Act without asking** turns on [auto-approval](#auto-approval), with its
warning shown under the button. Either answer is stored with your settings;
a member who already set auto-approval, from Settings or the CLI, or answered
the suggestion to turn it on, is not asked.

On a server with the option `assistant-carry-answers` on
([install.md](install.md#server-options)), the panel shows **How I work** in
place of that question, the first time you open it after sign-in: how much the
Assistant does without asking and what it always asks you first, checked
against your [rules](assistant-memory.md#settings--rules). The option takes
effect only on a server that checks rules.
Closing it sets
no level. **Use defaults for now** sets **Carry it end to end**, or the most
your team allows where it caps that everywhere. Either way it shows once more
on your next visit. An
open with a card waiting, or from a notification, leaves it for the next. A
member who used the Assistant before gets a card instead, **Review how I work**
or **Keep current settings**, and nothing changes until they save. Only you save
these answers, in the Cloudfield app on a signed-in device. A level above your
team's limit in every workspace stays a choice, tagged with the most any
workspace allows. It is saved, and in each workspace the Assistant works at
that workspace's limit. A save that keeps your level leaves your workspace
grants as they are.

The ask-first answers follow your rules in **Settings > Rules**: one you turn
off there shows unticked, and one you turn on shows ticked. A topic whose rule
you forgot but kept as a [restriction](assistant-memory.md#change-a-rule)
stays ticked, with `Restriction kept · Review or lift in Rules`. One you edited
there shows `Edited in Rules · Open Rules`, and the setup leaves it to Rules. A
rule changed in Rules while the questions are open makes **Save** say so and
show the answers again. With `assistant-memory` off, the answers show as they
are and only the level changes.

**Settings > Assistant > How I work** shows your level, each workspace where a
cap, a Pause or a revoked grant changes it, what the Assistant asks you first
about, and every change with its words. **Change** sets the level,
**Review all answers** opens the setup questions again, and **All rules** opens
**Settings > Rules** on a server that keeps them. With the Assistant off, what
you save there applies once you turn it on. The setup questions and an
**Ordinary sessions** row in Settings say which of your agents start sessions
as ordinary sessions, with your GitHub login, rather than carried sessions, and
why. They check your launch-default
agent and then each agent you have a login for, five agents at most, and only
the agent and its login; a reason that comes from a repository, such as Git
LFS, shows when a session starts there.

### What your Assistant does on a session

While the server carries sessions (`assistant-carry-answers`), a line under
the header of each of your sessions says what your Assistant does on its tree.
It ends with `/ with N subsessions` when the tree has subsessions, which the
line covers too. Only you see it.

- `Carried by your Assistant: answers routine questions and one-time permissions / cannot merge`
- `Carried by your Assistant: answers only with this session's own default / cannot merge / <reason>`
- `Carried by your Assistant: answers only with this session's own default / runs with your GitHub login / <reason>`,
  when its sandbox started unconfined: it holds your GitHub login and
  merges with it
- `Carried by your Assistant / may merge`, after **Let this one merge**
- `Carried, but your Assistant is paused: it answers nothing / cannot merge / resume it with cloudfield grant resume`
  (or `/ may merge`, or `/ runs with your GitHub login`), while you have
  paused it
- `Carried, but Assistants are paused in this workspace: it answers nothing / cannot merge / a workspace admin resumes them with cloudfield grant resume --workspace <name>`
- `Carried, but Assistants are paused in the workspace <name>: it answers nothing / …`,
  when the paused workspace is another one the session reaches through an
  extra repository
- `Carried, but Assistants are paused on this server: it answers nothing / cannot merge / a super admin resumes them with cloudfield grant resume --server`

  When more than one Pause holds, the line starts with the first of yours,
  the workspace's and the server's, and names who resumes each, one line
  per Pause, as on a phone. Click or tap a command to copy it.
- `Your Assistant asks you first on this one`
- `You took this over. Your Assistant does nothing here.`
- `Not carried: started before you set up your Assistant`, on a live session
  you started before you set up your Assistant, which is your first setup
  saved with **Use defaults for now**, your answers or **Keep current
  settings** (saving it again later does not move that time); until you set
  it up there is no line, and **Carry this one** is refused with `set up
  your Assistant first`
- `Not carried: it started as an ordinary session`, on a live session you
  started after that setup without it being carried, such as one a
  connector started. It shows while your sessions in its workspace are
  carried now: your level is saved, your Assistant is on and your grant
  there answers questions. Under its **Carry this one** the strip says what
  carrying it does: `Until its next start it runs with your GitHub login
  and your Assistant answers only with this session's own default; from its
  next start it runs in a restricted sandbox and cannot merge until you
  allow it.` A session that continues a branch or pull request cannot be
  carried usefully: it can push only its backup branch. Take it over to
  push the branch. **Carry this one** is refused for a session started
  with `--continue-branch` or from a pull request, as a carried launch
  that continues a branch is, with `a carried session can push only its
  own new branch; this session continues <branch>: finish it here, or
  start a new session on a new branch to carry`.

With the option off, a session that started as a carried session keeps
running as one. Its line reads `This session started as a carried session
and still runs as one. Its merges come to you as requests on Needs you.`,
with no buttons, and `cloudfield session lift` is refused with `started as
a carried session and still runs as one, but it is not carried now`.

The buttons beside the line, stacked below it on a phone, change it for the
whole tree: **Ask me first on this one**, **Let it answer**, **Take over**,
**Carry it again**, **Carry this one**, **Let this one merge** and **Stop
merging**, which makes merges requests again (`carry.lift.undo`). After each
press the page reads the tree again, so the line shows what the server holds
whether the change went through or not. A refused change shows `Could not
<button>: <the server's error>` under the line; when another device changed
the tree first, that error says so. **Let this one merge** and **Stop
merging** send the version of the line they were pressed on
(`expected_version`), so a press on a line another device has changed since
is refused the same way and changes nothing; `cloudfield session lift` names
the session and sends none. A lift or its undo from any device updates the
line on every open page.

When the press got no answer and the read after it failed too, the line reads
`Not known until this session is read again` and only **Read again** shows.
When the change went through but the read failed, the error reads `<button>
went through, but reading this session again failed: <error>`.

The mark buttons are off, with the reason under the line, where the server
refuses a change of mark:

- `Change this from the Cloudfield app or the cloudfield CLI on a signed-in device`,
  when the session was read without a signed-in device, as your Assistant
  and a connector read it
- `<name> controls this session now`, while another member controls the
  session or its tree's top session

Without a signed-in device, **Let this one merge** is off too; **Stop
merging** stays on.

### Same account as your sessions

Once the first start has recorded the assistant's account, the panel's empty
conversation and **Settings > Assistant > Sign-in** compare it with the login
your sessions use: `~/.claude/.credentials.json` and `~/.codex/auth.json` in
your environment's home (`assistant.account`). For Claude Code the server sends
that file's access token to the profile endpoint the start uses and compares
the account and organization; for Codex it reads the ChatGPT account from the
file's token claims, with no network call. The line reads one of:

- `Same Claude account as your sessions`, with the email when the profile
  names one.
- `Your sessions use another Claude account (account <uuid>, organization <uuid>, <email>)`,
  or for Codex `(ChatGPT account <id>)` or `(an API key)`. Codex compares the
  ChatGPT account only; the API key a ChatGPT login holds is its own.
- `Can't compare: your environment's Claude token is expired. Start a session to refresh it`.
  Codex has no such case, because its claims are read without the vendor.
- `Can't compare with your sessions' <vendor> account: <error>`, for example
  `your environment has no ~/.codex/auth.json`, or the profile endpoint's
  answer.

The check only reads the file. It never refreshes, writes, or locks it, and the
refresh token stays where it is. The result is information only: it gates no
start, and the assistant's own recorded account stays the one every start
checks. Your sessions can rewrite the environment's login, so a match says only
what the file holds now. A session on a
[shared account](security.md#account-sharing) uses the owner's login instead of
yours; the check reads yours.

The first conversation uses the first ready agent, Claude Code before Codex. A
conversation keeps its agent, because another agent cannot continue it. If that
agent stops being ready, a prompt fails with, for example, `Claude Code is not
ready: Not signed in for the assistant; sign in again or start with another
agent`. Sign in again, or select **New conversation**, which picks the first
ready agent.

## What it can do

The assistant can do what you can do through the dashboard and nothing more. It
can also read Cloudfield's own guides, so it can explain features of the server
you run.

| What | Examples | Asks first? |
| --- | --- | --- |
| Read | List sessions, workspaces and agents. Read one session and its conversation. See your remaining agent quota and your environment's state. Search and show [team memory](memory.md) notes. | No |
| Pause and resume | Pause or resume a session | No for your own open session that has its sandbox. Yes for another member's session; for a resume of an ended session, which reopens it in a new sandbox, an ended Background session as a Standard one; and for a resume of a session that has no sandbox, or whose sandbox is being released, which starts a new one |
| Launch a session | Start a session with a workspace, agent and task | Yes |
| Message a session | Send a message to a session's agent | Yes |
| Watch | Watch a session or pull request, change or pause a watch | No; Yes, even with auto-approval, when the watch relays notices into sessions (`relay_to`), except to pause it |
| Kill or close a session | Kill a session, or close it as merged or abandoned; either commits its work to its branch and removes its sandbox | Yes |
| Discard a kept checkout | Delete the checkout Cloudfield keeps for a session's unpublished work, and that work ([A kept checkout](failure-handling.md#a-kept-checkout)) | Yes |
| Save your environment | Save it as the image new sessions and terminals start from | Yes |
| Session lifecycle | Switch a session's mode, protect or archive it, hand it to a teammate | Yes |
| Open and merge | Open or merge a session's pull request | Yes |
| Team memory | Add a note, pin or unpin one; it cannot remove notes | Yes |

Asked "what is left", "continue this" or "did we ship?", the assistant reads
the session with its [progress evidence](connectors.md#progress-evidence)
and answers requested, implemented, reviewed, merged, released and deployed
on separate lines, each with its source and time, or "unknown" when Cloudfield
has no source, as for releases and deployments. An agent's success report alone
is not proof. "Continue" never repeats a launch, message or merge; the
assistant proposes the next step and launches only when you ask.

Pausing and resuming your own open session take effect at once. A pause or resume of another member's session asks first, with the owner named on the card. A resume of an ended session, or of an open one that has no sandbox or whose sandbox is being released, asks first, as a launch does. No approval rule, auto-approval or grant passes these cards. The session's events name you as the actor.
After each action the assistant says what it did, to which session, and the result.

An approved message reaches the agent at once when you control the session, or
when it is your own session and no one controls it. Otherwise it waits about 45
seconds for the member in control to approve or deny it. The assistant holds
no control lease: a message, room post or mode switch from it that sets
`control_session_id` or `control_generation` to a non-empty value is refused
before any card. So is a message or room post from it that
[mentions a teammate](local-gateway.md#mention-a-teammate).

A message the assistant sends into a session (`run.inject`), or posts to its
room (`run.room.post`), is yours: it counts as sent by you for permissions and
delivery. The server stores it with `via` set to exactly `the Assistant`, from
the assistant's connection, never from the message. Wherever the message's
sender is shown, a teammate sees your name with an **Assistant** badge beside
it: the session view, the room, the sticky notes, the Needs you cards and
Activity; a screen reader reads it as `<you>'s Assistant`. Where the sender
is text - Needs you reasons, screen-reader announcements, the
"Message queued behind the turn" notice, `cloudfield timeline` and the
connector's needs-attention reasons - it reads `<you>'s Assistant`. On your
own messages, in the session view and in Activity, you see **Your** with the
same badge, as in `Your [Assistant] messaged the agent`. The connector's `aether_get_session`
lookup of your message by key returns `"from_assistant": true`. An answer the
assistant gives to a session's question (`question.answer`) carries no mark.

Only that exact value earns the badge. A message a connector sent shows the
connector's client name and the word connector, such as
`Ada (ChatGPT connector)`, never the badge, whatever the client is called.
[Connectors](connectors.md#attribution) lists the client names that are
refused.

Installing a toolchain or editing a file is not a Cloudfield action. The
assistant does it in its own shell, in its [own sandbox](#where-it-runs), which
your environment does not see. **Save environment** saves your environment as
it is, not the assistant's sandbox: to change your environment, run the
commands the assistant gives you in `cfd terminal`, then let it offer the save.

## What a launch's task holds

A question about how something works, an idea or pasted text never launches
anything; the assistant answers or discusses it and offers a launch. "Can you
fix the login test?" is a request for work, not a question. When you ask for
work, the session's task is your request in your meaning: the goal, every
constraint and must-not you gave ("do not touch billing", "research only"), the
names, ids and numbers you used, the workspace, branch, session, pull request or
error you pointed at, and the style and review expectations you saved. It adds
no features, tests, docs, merges, pushes or constraints you did not ask for; it
suggests them in chat instead. Each guess it had to make, such as which branch
you meant, appears in the task as a line starting `Assumption:`, and its reply
lists them and offers to show or edit the task.

The assistant launches a clear request without asking "shall I?" first; the
approval card, or the transcript under auto-approval, shows the task. It asks
one short question only when the goal, the workspace or a must-not is unclear.
What you say in the message beats launch picks, which beat saved defaults,
which beat what you used before. It uses the account you chose or saved,
without asking again, while launch options still show it as usable (on a server
without launch options, only an account you named, else your own), and says
which account the session used and any fallback it took. When a saved agent, model
or account is no longer usable, it says why and asks instead of launching on
another.

## What it sees

Each message carries a short description of what your dashboard shows, so "why
is this stuck?" works without ids: the page you are on, the workspace and session,
the open session view, the open file's path (never its contents), the last 8
pages you visited, and the mode and model you last launched each agent with
from this browser while signed in as you (up to 4, newest first). It never holds titles, file
contents, drafts, terminal text or secrets. The assistant launches with those
choices unless your message names others.

The page is pinned when you start typing. If you move to another session or page
before sending, the panel asks **You moved to Ship the docs. Ask about:** with
both pages, and sends nothing until you pick one.

To point a message at something specific, use **Fix this** on a failed session,
the button beside a failing check or beside the pull request number in a session's
header, or the session menu's
**Ask the assistant to fix this session** and **Ask the assistant why this is
stuck**. Each opens the panel with that session, check or pull request
attached and a short draft to edit; nothing is sent until you press Send. The
attachment holds only ids and names, such as `acme/api#42 · check lint`; the
assistant reads the details with its tools.

Above the message box, a chip names each thing the message is about. Remove
one with its **x**, or Delete or Backspace. Removing the page stops the
assistant reading the page between messages
until you send or add it back; a message sent right after waits until the
server has forgotten it.
**Inspect** lists every field the next message sends, and **Raw JSON** shows
the exact payload. Clear **Share the page I am on with the assistant** there
to stop sending the page; things you attached are still sent. The choice is saved for you on every device.

The view a message carries is the one the assistant uses for that turn until
you open another page. Before acting on a session it resolves the target from ids
you wrote, then the page, then recent pages, and asks when more than one fits
or you moved away from the session it last discussed. Only this assistant sees your
page; assistants connected from outside Cloudfield, such as ChatGPT, do not.

## What it reads

Some reads sit behind the server option `assistant-access`
([install.md](install.md#server-options)), off by default. Each gives the
assistant only what you could see yourself in the dashboard or CLI with your
role, checked on every call. With the option off, the assistant's tools do not
list them, its tool socket answers `method not found: <method>`, and a card
approved for one fails with that error and runs nothing.

Cloudfield removes common secret shapes from text the Assistant reads through
the new reads, refuses the credential files it lists below, and returns no
environment variables. A secret in an unlisted file or an unusual form can
still pass.

A credential file is one whose path, at any depth and in any case, has a part
that is:

- a login file: `.netrc`, `_netrc`, `.authinfo`, `.authinfo.gpg`,
  `.git-credentials`, `hosts.yml` in a `gh` folder, hub's `.config/hub`,
  `glab-cli/config.yml`, `.fly/config.yml`, `.htpasswd`, `.vault-token`,
  `.pgpass`, `.my.cnf`, `.mylogin.cnf`, `.s3cfg`, `.boto`, `.passwd-s3fs`,
  `.dockercfg`, `.docker/config.json`, 1Password's `op/config`,
  `rclone.conf`, `.smbcredentials`, `ngrok.yml`, `.fetchmailrc`, `.msmtprc`
- a private key or key store: anything in `.ssh` or `.gnupg` and any name
  starting `id_rsa`, `id_dsa`, `id_ecdsa`, `id_ed25519` or `id_xmss`, but a
  `*.pub` public key,
  `private_key`, `secring.*`, `*private*.asc`, `*.key`, `*.pem`, `*.p8`,
  `*.pk8`, `*.p12`, `*.pkcs12`, `*.pfx`, `*.jks`, `*.jceks`, `*.bks`,
  `*.keystore`, `*.keychain`, `*.keychain-db`, `*.snk`, `*.ppk`, `*.kdbx`,
  `*.kdb`, age's `keys.txt`, `*.ovpn`, `wg0.conf` and the like, `*.conf` in a
  `wireguard` folder
- a package manager's credentials: `.npmrc`, `.yarnrc`, `.yarnrc.yml`,
  `.pypirc`, `pip.conf`, `pip.ini`, `pypoetry/auth.toml`, `.m2/settings.xml`,
  `settings-security.xml`, `.gradle/gradle.properties`, `key.properties`,
  NuGet's user `NuGet.Config`, `credentials.toml`, `.credentials`,
  `.bundle/config`, `.gem/credentials`
- a cloud CLI's credentials: anything in `.kube`, `.aws`, `.azure`, `gcloud`,
  `.oci` or `.cloudflared`, `kubeconfig`, `*.kubeconfig`,
  `application_default_credentials.json`, `serviceAccountKey.json`,
  `service-account*.json`, `service_account*.json`, `client_secret*.json`,
  `.wrangler/config`, `doctl/config.yaml`, `.databrickscfg`,
  `hcloud/cli.toml`, `scw/config.yaml`, `configstore/firebase-tools.json`,
  `.supabase/access-token`
- infrastructure state, plans or variables: `*.tfstate` and its backups
  (`*.tfstate.*`), `tfplan`, `*.tfplan`, `*.tfvars`, `*.tfvars.json`,
  `*.pkrvars.hcl`, `.terraformrc`, `terraform.rc`, `credentials.tfrc.json`,
  anything in `.pulumi`, Ansible's `.vault_pass*` and `vault_pass*`
- a shell or REPL history: `.bash_history` and every other `.*_history`, with
  any `-` suffix, `python_history`, `fish_history`,
  `ConsoleHost_history.txt`, `.history`, `.zhistory`, `.histfile`, `history`
  in a `zsh` or `bash` folder, anything in `.bash_sessions` or
  `.zsh_sessions`, `.dbshell`
- a dotenv file: `.env`, `.env.*`, `.env-*`, `.env_*`, `.env~`, `#.env#`,
  `*.env`, `.envrc`, `.envrc.*`, anything in `.envs`, `.flaskenv`,
  `.dev.vars`, `.dev.vars.*`, `env.local`, `env.production`,
  `env.development`
- an app's secrets: `secrets.yml`, `secrets.yaml`, `secrets.json`,
  `secret.yml`, `secret.yaml`, `secret.json`, `secrets.toml`, `secrets.properties`, `secrets.ini`, `secrets.xml`,
  `secrets.txt`, `.secrets`, `.secret`, `local.settings.json`,
  `local_settings.py`, `settings_local.py`, `wp-config.php`,
  `dataSources.local.xml`, `.vscode/sftp.json`, `sftp-config.json`,
  `.ftpconfig`
- a database: `*.db`, `*.db3`, `*.sqlite`, `*.sqlite3`, `*.sqlitedb`,
  `*.s3db`, `*.sl3`, `*.duckdb`, `*.realm`, `*.mdb`, `*.accdb`, `*.mdf`,
  `*.ldf` and their side files, Redis's `dump.rdb`, a browser's
  `Login Data`, `Web Data`, `Cookies` in a `Default` or `Profile …` folder,
  and Firefox's `logins.json`
- an agent's sign-in file, such as `credentials.json` or `oauth_creds.json`

Reading one answers `credential file: not read`, and so does a file the server
returns cut short, or any reply holding a `-----BEGIN` line in any of its
fields, listed or not; a line starting `-----BEGIN ` counts without its
closing dashes. A listing,
such as a file tree, leaves out every credential file at any depth. Source
and config files with ordinary names, such as `settings.go`, `config.yaml`,
`gradle.properties`, `settings.py` or `*.sql`, stay readable.

Each read returns only the fields it lists. A field's value, unless it is a
number, `true`, `false` or `null`, reads `[secret]`
when its name, or the `name`, `key`, `variable` or `var` field beside it,
has a word such as password, passwd, pwd, pass, passphrase, secret, token,
key, auth, credential, cookie, session or private, or a joined form such as
`apiKey`, but for a few listed fields that hold no secret: a file entry's
`kind`, a session list's ids and sizes, a mirror's `auth` mode, a
Linear `url_key` or team `key`, and a browser's `session_id`, the
incarnation the next browser read names; a field a read marks as an environment
reads `[secret]` whole, names and values, whatever it holds, `true`,
`false` and `null` too. The lines of an array are judged together, so a value
continued on later lines reads `[secret]` whole.

Text such as `ghp_…`, `github_pat_…`, `sk-…`, `sk_live_…`, `xoxb-…`, `glpat-…`,
`npm_…`, `AKIA…`, `AIza…`, a JWT, `Bearer …`, a PEM block, a run of 48 or more
base64 or hex characters, the value of an `Authorization:` header, the
password in `-u user:…` or `user:…@host`, and the value of `--password …`,
`<password>…</password>`, `DB_PASSWORD=…` or `X-Api-Key: …`, or of any flag,
element or `NAME=` or `NAME:` whose name has one of the words above, reads
`[secret]`. A 40-character git commit hash stays; a 64-character SHA-256
digest does not. A quoted value is blanked to its closing quote, on a later line
too, or to the end of its line when the quote is missing; an unquoted value to
the end of its line, a YAML block value (`password: |`) with its indented
lines, and a line ending in `\` with the line after it. A link keeps its host
and path; its user name, password, query and fragment are dropped, a path part
longer than 24 characters or holding anything but letters, `.`, `-`, `_` and
`~` reads `*`, and a link whose host is not a plain name or address reads
`[secret]` whole. The screen blanks too much rather than let a secret through,
so terminal and log text the assistant reads through the new reads, and only
those, may have whole lines or parts of lines replaced by `[secret]` or `*`.
An error such a read returns is screened the same way before it reaches the
assistant, a card or the conversation's record, and one holding a
`-----BEGIN` line, in its message or in data that never leaves the server,
reads `credential file: not read` instead.

After one of these reads returns text, a result or an error, the assistant asks
before every action for the rest of the conversation the read started in, even
when the call that made the read hung up before the reply was sent: grants,
approval rules and auto-approval pass nothing in it, and a pause, resume, watch
or saved preference shows its card too. Its own memory writes, retires and
rule requests are the exception: they never ask; from such a conversation a
write is kept apart, a retire is refused and a rule request waits for Save
rule. A read refused whole, such as
`credential file: not read`, returns none. A conversation that had a turn
before the server last started counts as one that did. After a restart with
the option off, a conversation that called one of these reads, whatever it
returned, still counts. **New conversation** starts one that has not.

Only a turn you started reads: a turn a connector such as ChatGPT started gets
`<method> is not available to connector turns`. A connector cannot ask in a
conversation that read: `assistant.ask` answers `this conversation has read
session content; start a new conversation in Cloudfield to ask from <connector>`,
and a connector prompt already queued fails with that error when its turn
comes.

**Files** (`aether_session_files`): a directory's entries, a file, or every
path, from a session's checkout or a workspace's base branch, and a session's
branch, head, upstream branch and changed files. A file reads in pages of
24 KiB, a directory in pages of 200 entries, and the path list in pages of 500;
the path list stops at 50,000 paths or 8 MiB of names and then sets
`truncated`. A binary file, such as UTF-16 text, returns its size and no
content. Git status reads a running session's checkout with `git` under
`GIT_OPTIONAL_LOCKS=0`, so it writes nothing there, runs no `gh`, and gives no
remote URL and no command output: a failed command answers `run.git.status: git
exited <code>`. Searching file contents and diffs are not offered.

**Evidence** (`aether_session_evidence`): a session's evidence packets, then one
packet's changed files, sources, capture details, expiry, objective,
verification notes and open facts; not its patch or transcript. Its changed
files leave out credential files.

Session rows, from the assistant and from connectors, carry `owner_id`,
`controller_id` and `launched_by_id`; with the option on, the assistant's rows
also name those members. The tool `aether_team_state` reads who is online and
which sessions they watch (`roster`), the closed questions of your sessions and
how each was answered (`questions`), a session's side questions (`side`), who
controls a session and who watches it (`room`), your own launches waiting for
room (`waiting`), and a workspace's schedules (`schedules`), at most 30 rows an
answer. It reads no one else's waiting launch: the tool socket refuses
`launch.waiting.list` with any params, as
`launch.waiting.list: invalid params: this method takes no params`.

**Server state** (`aether_server_state`) reads, each as it answers you in the
dashboard or CLI: the version and update state (`server.update_status`), disk
(`server.disk`), capacity (`server.capacity`), load (`system.stats`), what held
a session's VM back for CPU (`run.held`), hosts (`host.list`), the edge
(`server.edge`), Sysbox (`server.sysbox.status`, server admins only), a
workspace's cost and budget (`cost.report`, `budget.get`) and audit history
(`audit.list`, at most 50 rows through the tool, 200 by `limit` in a call
straight to the tool socket). Load is the latest sample and the last hour's
least, mean and greatest load, CPU, available memory and pressure, with the ten
busiest containers you can see; it never returns the samples. The assistant
never forces a release check: its socket answers `server.update_status: invalid
params: json: unknown field "refresh"`. With the version come the newest
release's commit and publication time from its signed manifest, and its notes:
the body of its GitHub release, cut at 16 KiB. The notes are not signed, so the
assistant reads them as untrusted text.

**Your settings and accounts** (`aether_my_settings`): who reaches a
workspace, if you administer it; your grant and the workspace's ceiling; your
notification settings; your Slack link; your connectors; your agent logins;
the devices you can see; the brief a new session of yours gets; and a
workspace's mirror state. It never reads a workspace's environment values or
setup script, your agent config files or your home folder:
`workspace.environment.get` and every `config.*` and `home.*` method answer
`method not found`.

**Linear** (`aether_linear`): with the personal API key you saved in
**Settings → Connections → Linear** ([linear.md](linear.md)), your connection,
your teams, up to 50 open issues assigned to you with each one's title, link,
state, team, assignee and last update, and one issue by identifier with its
title, link and state. It never reads an issue's description. The key stays
on the server, and a Linear key in any reply reads `[secret]`. Without a key,
the read answers `Linear is not connected: save a personal API key in Settings
→ Connections → Linear`. Only you save or remove the key.

**Terminals and browser.** In a session you may steer, the assistant reads the
dev terminals and the preview browser as text: the terminals, their recent
output and what their screen shows; the browser's state, its open pages and
each page's console and network requests; who controls a terminal or the
browser; and the ports the session listens on. The tool
`aether_session_screens` reads terminal output 600 bytes at a time and cuts
each text at 600 characters, a terminal or process name at 80; a screen keeps
its last 600 characters, ending on the cursor's row, where the newest output
is, or on a full-screen program's last row. A call straight to the tool socket gets what the server returns, screened:
up to 8 KiB of output (`max_bytes`), one page of a screen of up to 256 cells,
and up to 100 console or network entries. It never gets terminal bytes, screen
cells or colours: the tool socket refuses `dev.terminal.output` with `format`
and `dev.terminal.wait` with `contains`, answering `invalid params: json:
unknown field "format"` or `"contains"`. A read starts no released sandbox and
no browser and takes no control; nothing the assistant can call types, clicks,
snapshots a page or takes a screenshot. With `assistant-actions` on, a card
you approve navigates and scrolls the session's browser
([assistant-actions.md](assistant-actions.md#session-browser-and-captures)).

The assistant reads only the server browser. While you share a desktop
preview of a session ([local-gateway.md](local-gateway.md)), its browser
reads and its read of who controls the browser fail with `the session is
showing a desktop preview; the Assistant uses only the server browser`,
before anything reaches your desktop; click **Server browser** to read the
browser again. A screenshot taken in a desktop preview is left out of the
assistant's capture lists and evidence packets, a question's picture of it
reaches the assistant with its caption only, and `show` answers not found for
it. You still see and open it yourself.

**Pull requests** (`aether_pull_request`, method `pr.details`): a pull
request's state, head commit, additions, deletions, changed files and the
check runs on its head, with their ids; with `files`, its changed files, 100 a
page, without credential files. The assistant reads the title, cut at 600
characters, and each check name, check app and file path, cut at 200, as
untrusted text. Name a session (`run_id`) for the latest pull
request it recorded, which needs what `run.pr.feedback` on that session needs:
you see the session, and its agent login is yours or shared with you. Or name
a `repository` and `number` in the GitHub origin of a workspace you can see;
any other repository answers `not found: only a workspace's own repository`.
Every read uses your own GitHub sign-in, read again on each call, so signing
out or switching accounts applies to the next read; `read_as` names the
account, and `account` says `session` when you launched the session, `you`
otherwise. Each read costs one extra GitHub API request to verify the
sign-in, and a read with `files` one more to check that the pull request did
not move while it was read; if it did, the read fails with `github: pull
request <owner/name>#<number> changed while it was read; read it again`. Without one it fails with the real error and `connect GitHub in
Settings → GitHub or with cloudfield github connect`
([Connect GitHub](environment-home.md#connect-github)).

The same tool reads, for the same pull request and with the same rules, a
check's log (method `pr.check_log`) and the merge queue (method `pr.queue`).
`check_log` takes a `check_run_id` from the details' checks and refuses a
check run not on the pull request's head with `not found: check run <id> is
not on <repo>#<n>'s head`. It
returns the check's title, its summary up to 4,096 characters, up to 50
annotations with each message up to 300 characters, and for a GitHub Actions
job the whole lines in the last `tail_bytes` of its log: 16 KiB unless you ask
for up to 64 KiB. A key block whose BEGIN line falls before them is left out up
to its END line; when they hold no such END line, `no_log` says
`log not read: the log's tail starts inside a key block` and no log text is
returned. It reads at most the first 8 MiB of a log; `log_cut` says the
log was longer and the tail ends at the last whole line before there. A check
from another app has no log: `no_log` says `log not on GitHub Actions` and
`details_url` links to it, cut as any link is. When GitHub finds
no job log for an Actions check, as for a check run an action creates or a log
past its retention, `no_log` says `log not read: ` and GitHub's answer, such as
`github: API request: HTTP 410 Gone`. The log is fetched
again on every call. GitHub masks the secrets a workflow registers; a secret a
job prints some other way is screened only when the text rule knows its shape.
`queue` returns whether the pull request is queued, whether GitHub says it can
merge, its last removal from the queue and why, and up to 50 entries of its
base branch's queue with each one's position, number, state and time queued.
A GitHub rate limit fails with the time to retry after.

**Server log** (`aether_server_state`, action `log`, a super admin only): the
newest lines this server process logged since it started, oldest first, at
most 500 a call; the server keeps the newest 20,000 lines or 4 MiB in memory,
and older lines stay in the journal. Each line is redacted as it is written: a text value is kept
only under the keys `run`, `member`, `workspace`, `vm`, `container`, `host`,
`device`, `method`, `tier`, `outcome`, `action`, `card`, `state`, `status`,
`agent` and `error`, and reads `[redacted]` under any other; numbers,
true/false values, durations and times are kept. In the message and each kept
value an absolute path reads `<path>`, an IP address `<address>`, the text rule
above applies, and the value is cut to 300 characters. An `error` can still
quote command output in a form the text rule does not know. Anyone else gets
`server.log.tail: permission denied: this requires the super_admin role`.
Every call that reaches the method, by anyone and refused or not, is in the
audit log. A call refused before it, by the assistant's tool socket, for a
pending member or for a client that must upgrade, has no entry.

With the option on, the assistant reads a permission request too long to show
at once in parts (`aether_read_request`, method `attention.request`), with the
text rule applied to the whole request first; you still decide such a request
in the dashboard. It can also mark a session's reported success reviewed
(`aether_mark_reviewed`, `run.review`), always on a card that names the session,
whose it is when it is not yours, what the review does, and when the success
it reviews was reported: `complete` closes the session. The card is built
again when you approve it, and nothing runs when its owner or reported success
changed meanwhile. No grant, approval rule or auto-approval passes that card, and a
connector's turn cannot raise it. The server completes only a session whose
reported success awaits review when it acts, so a card approved before the
session was relaunched closes nothing:
`run.review complete: session <id> has no reported success awaiting review; the Assistant marks only a reported success reviewed`.
**Captures** (`aether_view_capture`): the screenshots a session's terminals
and browser already took (`list`, up to 100 a page, each with its size, and a
browser capture with its page's address), and one of them as a picture (`show`): a live one with your Steer
on the session, a retained one from an evidence packet with View, both checked
again while the picture is read. It takes no screenshot, opens no page and
wakes no released sandbox. Only Claude Code passes a picture to its model; for
another agent, `show` returns the capture's details, its SHA-256 in groups of
eight hex digits and the session's dashboard link with `this agent cannot see
pictures; ask the member to open it`. A picture over 3,670,016 bytes (3.5 MiB)
or 8,000 pixels on a side is not read: it returns the capture's details and the
dashboard link, without a SHA-256, with `the picture is over 3670016 bytes or
8000 pixels on a side; ask the member to open it`, and one in an expired packet
its details and expiry. Pictures are not screened for secrets. The conversation's
record keeps a picture's size, never its bytes.

## What it does on a card

Some actions sit behind the server option `assistant-actions`
([install.md](install.md#server-options)), off by default, which needs
`assistant-access` on. Each always shows its card and waits for your
**Approve**: no approval rule, grant or auto-approval passes it. With the
option off, the assistant's tools do not list them, its tool socket answers
`method not found: <method>`, and a card approved for one fails with that
error and runs nothing.

Such a card also shows in **Needs you** while it waits; a connector's
`aether_needs_attention` and the assistant's own read of Needs you do not
list it. It is made on facts it names, such as a session's head commit.
When one changes before the action runs, nothing runs: the card fails, leaves Needs you, and the
conversation gets one line, `Nothing was run: <fact> changed after the card
was made. It was <old>; it is now <new>.` A card that expires, or that **New
conversation** or turning the Assistant off withdraws, also ends with one
line in the conversation that says why.

## Approve an action

An action that asks waits for you. The panel shows a card, **Approve this
action?**, with a one-sentence summary, the exact parameters and when it
expires:

```text
Launch claude (acp) in api: "Fix the flaky login test"
Stop session run-8x2... ("Fix flaky login test")
Save your environment as a new image; new sessions and terminals start from it
```

A launch card instead lists what starts: the kind, workspace, agent with model
and mode, the effort when set, the permission tier, the account, the fallback when that account's usage runs out, the
task, and how you hear back. Its title names the
[permission tier](security.md#permission-tiers) when the launch sets one, from
your request or your saved choices, as in `Launch claude (acp) in api,
permission root`, and the model and effort when the launch sets them. A template launch's card shows the whole task its
parameters fill in. When the assistant gives a one-line reason for a launch,
the card shows it as a **Reason** row above the rest. The assistant fills what you did not say from
your [saved launch choices](teams.md#saved-launch-choices). The server reads
those choices for the card and compares the launch with them: **Matches your
saved defaults** names each of agent, mode, model, account, fallback and
permission tier the launch sets as you saved it, and **Saved mode not used**
(or agent, model) names what the launch asks for instead of a saved one, or
that it leaves it to Cloudfield's default. A saved account a
teammate no longer shares with you fails the launch with the server's reason
rather than starting it on your own. With nothing saved, the assistant
launches on your own account with automatic [usage
fallback](teams.md#usage-fallback): if your account is nearly out of quota, the
session starts on an account shared with you. With [auto-approval](#auto-approval)
on, such a launch still asks while any account is shared with you, even when
you saved automatic fallback: it also covers accounts shared after you saved
it. One that names its account or its fallback order or sets no fallback, in
the request or in your saved choices, passes without a card. For automatic
fallback on one launch while you saved an order or no fallback, ask for it:
the assistant launches with `saved_defaults: "ignore"` and the other choices
spelled out.

When you ask it to keep a choice for next time ("from now on use codex"), the
assistant saves it with `aether_save_launch_defaults`, behind a card that
spells out every saved choice; a choice for one launch is never saved. The
**New session** page and **Settings → Launch** show the same choices.

**Approve** runs it. **Decline** or no answer before the card expires fails
the action with the reason, for example `run.kill was not approved: the member
declined this action`. The assistant is told to report the failure and not
retry. The assistant cannot approve for you.

Above **Decline** and **Approve**, a card may carry one line on why an
automatic approval did not apply. It may show whether or not an
[approval rule](#approval-rules), a [grant](#grants-and-pause) or
[auto-approval](#auto-approval) covered the call. The line is one of:

| Line | When |
|---|---|
| `Asked because this conversation has read text from outside your team.` | The conversation read a pull request, an issue or other text written outside your team |
| `Asked because this conversation has read a teammate's words.` | The conversation read words a teammate wrote |
| `Asked because this conversation has read more than one of your sessions, and these words would go to another.` | The call sends words, and the conversation read more than one of your sessions |
| `Asked because this conversation would send words from one session to another.` | The call sends words read in one of your sessions to a different one |
| `Asked because an earlier action failed and its error message came from outside your team.` | A failed call returned an error written outside your team |

On a card from a turn the Assistant started on its own
([While you are away](#while-you-are-away)), `this conversation` reads
`this turn your Assistant started on its own`.

A card outlives the turn that raised it. The server stores it with the exact
call, so it shows after a reload, on your phone or desktop, after a server
restart and while the assistant itself needs sign-in, and any of them can
decide it (`assistant.confirm`); the first decision wins, and a second gets
`assistant: no such pending confirmation`. Its
push notification carries **Review…**, which opens the card, and **Decline**
where the device shows them ([watches.md](watches.md#assistant-cards)); only
the card itself approves.

- A card from a turn you started in Cloudfield keeps the call waiting for 10
  minutes; approving it in that time hands the result to the assistant.
  **Stop**, the turn ending or the tool call hanging up stops the wait but
  leaves the card open until it expires.
- A card from a connector turn (ChatGPT, Claude) does not wait: the call
  returns `Waiting for approval as card <id>; ...` at once and the card stays
  open for 24 hours. In a connector turn, a call the connector's scopes do not
  cover always shows a card, even with auto-approval on.
- The same call asked again while its card is open shares that card.
- Approving a card whose call no longer waits makes the server run it with
  the stored parameters, as you. It first builds the card again; when it
  would read differently, for example the session changed owner or the
  template changed, the card fails with what it reads now and nothing runs.
  The outcome is written into the conversation; the assistant is not woken.
- A pause or resume card is built again the same way when you approve it
  while its call waits, so a session that changed owner or lost its sandbox
  in the meantime fails the card and nothing runs. A new session title alone
  does not fail a pause or resume card, approved either way: agents retitle
  their sessions as they work.
- Each card runs at most once. A run cut off by a server restart is recorded
  as `Failed: the server restarted while it ran; check before retrying`, and
  is not run again.
- **New conversation** withdraws every open card.

The card's chip names a turn that did not come from the dashboard, such as
**via ChatGPT** for a turn a connector started with
[`aether_ask_assistant`](connectors.md#ask-your-assistant). That connector can
decline the card with `aether_decide_assistant_card`, by echoing its text;
only you approve it, in the Cloudfield app. An approved card reads **Approved, running…** until its
outcome is in the conversation.

Every action is recorded in the transcript. The approval is written before the
action runs; if it cannot be written, the action does not run. The outcome
follows when the call returns:

| Record | When |
| --- | --- |
| `Approved: <summary>` | You approved the card |
| `Auto-approved: <summary>` | [Auto-approval](#auto-approval) passed it |
| `Auto-approved by rule <id>: <summary>` | One of your [approval rules](#approval-rules) passed it |
| `Declined`, `Expired`, `Withdrawn: <summary>` | You declined, did not answer before the card expired, or a new conversation withdrew it. Nothing ran |
| `Done: <summary>` | It succeeded, with the session it launched |
| `Failed: <summary>` | The server refused it, the card changed before it ran, the server restarted while it ran, or the approval could not be read or counted, with the exact error. In the last three cases nothing ran, or you check whether it did |

A pause or resume that took effect at once is recorded as `Done` or `Failed` without an approval.
Each record carries the target's session and workspace id, and the owner when the
session is another member's; the [protocol reference](local-gateway.md) gives the
fields. Resetting the conversation drops the records of actions still in
flight instead of writing them into the new one.

## Approval rules

A card that could become a rule shows four buttons. The third is the
server's wording of exactly what the rule covers:

```text
Launch claude (acp) in api, no fallback: "Fix the flaky login test"
  [Decline]  [Approve]
  [Always approve launches of Claude Code (Enhanced) in api on your account, permission default, no fallback, for any task]
  [Approve everything from now on]
```

**Always approve …** approves the card and saves the rule. **Approve
everything from now on** approves the card, then asks to confirm turning on
[auto-approval](#auto-approval); it is not shown while auto-approval is on. A later card with the same
key passes without asking and is recorded as `Auto-approved by rule <id>:
<summary>`. A card of any other kind still asks. Rules are checked before
[auto-approval](#auto-approval), are read on every call, and never expire.

| Card | The rule's key |
| --- | --- |
| `run.launch` | workspace, agent, account (yours or one named teammate's), mode, model, effort, permission tier, and whether fallback is off |
| `run.inject`, `run.kill` | workspace, your own sessions only |
| `env.save` | your environment |

The key is built by the server from the card's parameters, never from the
task, the message or the assistant's reason, which a rule does not limit.
An empty mode, model or effort is part of the key: the rule covers only
launches that leave it to the agent's default.

These cards never offer a rule, and a rule never passes them:

- Messaging or stopping another member's session.
- A launch with automatic [usage fallback](teams.md#usage-fallback) while
  any account is shared with you, or with a fallback order, extra
  repositories, a subsession setting or resource limits.
- A card whose text holds one of your saved [preferences](#preferences).
- With `assistant-actions` on, a launch with a Linear issue and every other
  card in [What the Assistant does on a card](assistant-actions.md).
- Everything auto-approval does not cover: template launches, merges,
  closes, handoffs, memory notes and pins, forgetting a preference, saving
  launch choices, and answering a session's question.
- With the server option `assistant-memory` on, a card one of your own
  [rules](assistant-memory.md#rules-on-approval-cards) raised: it asks even
  where an approval rule covers it.

Only you create rules, by clicking **Always approve** on a card in the
Cloudfield app. The assistant, its tool socket and connectors cannot create,
list or revoke them.

**Settings → Assistant → Approval rules** lists each rule with its wording,
the card it came from, when it was created and last used, and how many cards
it passed. **Revoke** deletes it in one click and applies to the next card.
The CLI does the same:

```sh
cfd member assistant rules                    # list
cfd member assistant rules --revoke <rule-id>
```

```
rule-7k2m9q4xbd  created 2026-11-03 14:02, 3 uses, last 2026-11-03 16:40
  Always approve launches of Claude Code (Enhanced) in api on your account, permission default, for any task
  from: Launch claude (acp) in api: "Fix the flaky login test"
```

A rule whose workspace was removed, or whose teammate's account is no
longer shared with you, stops passing cards and is listed as `Inactive: <reason>`. Merging two members
keeps the survivor's rules and does not move the absorbed member's.

After you approve three cards of one kind in a row, the next card of that
kind highlights **Always approve** and says `You approved this kind three
times in a row.`

## Grants and Pause

A grant says what your assistant may do in one workspace without a card.
You write only your own grants. The server refuses setting a grant,
setting a ceiling and resuming when the call comes from the assistant or a
connector, and revoking a grant from a connector. With `assistant-actions`
on, the assistant revokes your grant in a workspace and removes an
approval rule only on a card you approve
([assistant-actions.md](assistant-actions.md#your-own-settings)); it never
grants.

This release grants two capabilities. Any other name is refused with
`<capability> is not granted in this release`.

| Capability | What it lets the assistant do |
| --- | --- |
| `observe` | Nothing in this release |
| `answer.questions` | Answer a question your own session asked, with one of its options, without a card. Never a question for a person, or one in a session handed to you |

```sh
cfd grant show [--workspace <name>]
cfd grant set --workspace <name> --allow observe,answer.questions [--expires 72h]
cfd grant revoke --workspace <name>
cfd grant ceiling [--workspace <name>] [--set <capability>,... | --level <level>]
cfd grant pause [--workspace <name> | --server]
cfd grant resume [--workspace <name> | --server]
```

```text
workspace  ws-1a2b3c4d5e
grant      v2 answer.questions, observe, expires 2026-12-08 09:00:00
ceiling    v0 (default) act.close, act.launch, act.message, act.pr_create, act.steer, answer.permissions, answer.questions, observe
my pause   off
```

A grant does not reach a session handed to you until you run `cfd adopt
<session-id>` ([teams](teams.md#hand-off-and-finish-sessions)).

Each change writes the grant's next version. `grant set` sends the version
it read; a grant changed in between refuses it with `the grant is at version
3, not 2`. `--expires` takes an RFC3339 time or a duration; without it the
grant does not expire. A revoked grant holds nothing.

The workspace's ceiling is the most any grant there may hold. Until an
admin sets one it is every capability but `merge.when` and
`directive.broadcast`. Only a workspace admin sets it, and a grant above it
is refused with `the workspace's ceiling does not allow <capability>`. A
call is checked against the grant and the ceiling as they are then.

`cfd grant pause` stops every grant you hold until `cfd grant
resume`; only you resume. A call of the assistant that no running turn of
it asked for waits on a 24-hour card or is refused, grant or not, and
approval rules and auto-approval never pass it. While paused, a card a rule or auto-approval
would pass asks you. Every grant, ceiling, Pause and resume change is a
security entry in the audit log, naming who made it and how.

Your level says what your assistant does without asking: `ask_everything`,
`answer_routine`, `keep_moving` or `carry`. It is one setting for all your
workspaces, saved with the `assistant.level.set` method; Cloudfield writes it
as a grant in each workspace you reach when you save it, and in a workspace
you reach later at your next session there. A workspace where you revoked the
grant stays revoked, and one where you set a grant by capabilities keeps it.
`cfd grant show` prints the level and the one that holds
in that workspace:

```text
level      carry (v3, settings 2026-12-20) effective answer_routine (capped)
```

A grant your level wrote answers a question alone only when the checks of
carried sessions pass that answer as it would run. Otherwise the question
waits on a card that says why, such as `Ada controls this session, so it is
theirs to answer.`, and its notification says the same; neither an approval
rule nor auto-approval passes that card. A grant you set by capabilities is
not checked this way. In a session tree you took over or set to ask first,
no grant answers alone, whichever wrote it: the question waits on a card
that says `This one is yours: you took this session over.` or `This one is
yours: this session is set to ask you first.`

A workspace admin can cap every assistant in the workspace at a level
(`cfd grant ceiling --workspace <name> --level answer_routine`) or pause them
all (`cfd grant pause --workspace <name>`); the server's super admin can pause
every assistant (`cfd grant pause --server`). `cfd grant resume` with the same
flag lifts it. While paused, nothing is done alone there and every question
comes to its person. `cfd grant show` prints a `paused` line for each Pause
that holds in the workspace, its own and the server's, with who set it and
when; `my pause` is your own. Under a cap the level that holds in the
workspace decides what your
Assistant does alone there, the one `cfd grant show` and **How I work**
name: a cap by capabilities brings it down to the highest level whose whole
set the cap allows, and the card says `This workspace's admin capped
Assistants at <level>, so this one is yours.` Raising a cap, to a higher
level or by capabilities that allow more, or lifting a workspace or server
Pause needs the Cloudfield app or CLI on a signed-in device, otherwise the
server refuses it with `lifting a limit on Assistants needs the Cloudfield
app or CLI on a signed-in device`. The
methods are `assistant.level.get`, `assistant.level.set` (`level`,
`base_version`: the version you read, 0 when none was saved; a level saved
since is refused as a conflict that carries it), `delegate.scope.pause` and
`delegate.scope.resume` (`workspace_id`, or `server: true`);
`ceiling.set` takes `level` or `capabilities`. Raising your own level also
needs a signed-in device and is refused with `changing what the Assistant may
do without asking needs the Cloudfield app or CLI on a signed-in device`;
lowering it does not. A level is saved only after you set up your Assistant;
before that `assistant.level.set` is refused with `set up your Assistant
first`. With `assistant-carry-answers` off, or where it takes no effect,
`assistant.level.get`, `assistant.level.set`, `delegate.scope.pause` and
`ceiling.set` by `level` are refused with `carrying is not switched on on this server
(assistant-carry-answers)`, a grant a level wrote passes nothing, and
`cfd grant show` prints that refusal on its `level` line. Grants and caps you set
by capabilities still hold, and `delegate.scope.resume` still lifts a Pause.
On the tailnet dashboard, **Settings > Assistant > How
I work** offers only your level and those below it.

With an `answer.questions` grant, the assistant answers a question your own
session asked, picking one of its options, without a card, in a turn that is
running. Until you hold a grant or have paused, its `question.answer` call is
refused with `the Assistant answers a session's question only for a member who
uses grants`. The session gets the answer as inbox mail:
`Your question q-… ("…") was answered: Ada's Assistant under grant <id> v<n>
chose option merge: "Merge now"`, then `This is not Ada's consent for
releases, credentials, repository settings or other restricted actions.` An
answer the grant does not cover waits on a card, and once you approve it the
mail names you. A question with pictures, in a group, past version 1 or
asked `in_person` is refused to the assistant before any card, with a
grant or without, and the refusal suggests no grant. The assistant answers each question once: a second answer is
refused with `your Assistant's answer to question q-… is already done since
<time>`. An answer a server restart cut off is marked uncertain and never
sent again.

## See what it did

Each action appears in the conversation as a card. The card names the action
and its target ("Launched session on api with Claude Code", "Merged PR #42") and
shows its state: running, done, failed, declined by you, expired unanswered,
withdrawn by a new conversation, or did not finish. A
call waiting for your approval is one line above the approval card. It also
says whether you approved it or auto-approval passed it, and links to the session,
pull request or environment. A failure shows the server's error as is.
**Retry** adds `Retry: <what it tried>` to the message box for you to edit and
send. A call the server refuses for what was asked, such as an action only you
take, a drive step a card cannot show or arguments its tool refuses before any call, has no **Retry**; a refusal over content or settings that can change,
such as a card that would show text shaped like a secret, keeps it. A launch card adds what started, such as `session · api · Claude Code opus ·
your account`. A session the assistant launched that is still going reads
**Working in the background** with how you hear back; it keeps running after
you close the panel. Reads fold
into one line, such as **Read 3 sessions**, that expands. The **Actions** button in
the panel header lists the conversation's actions, newest first.

## Auto-approval

**Settings → Assistant → Let the assistant act without asking** lets the
assistant launch sessions, message and stop your own sessions and save your environment
without a card. A kill the assistant asks for without `acknowledge` is still
refused by the tool with what it loses, and its instructions are to tell you
and repeat it only if you want the session killed; a kill it sends with
`acknowledge` runs as any confirmed call does, without a card where auto-approval covers it ([connectors.md](connectors.md#writes)).
It is off by default and applies only to your assistant. While
it is on, the panel says **Acts without asking**. The dashboard asks you to
confirm before turning it on. The CLI does not ask:

```sh
cfd member assistant                     # show the setting
cfd member assistant --auto-approve on
cfd member assistant --auto-approve off
```

```
auto-approve  off: each action below waits for your approval on a card
covers        launching sessions, messaging and stopping your own sessions, saving your environment
always asks   messaging or stopping another member's session
not covered   the assistant's own shell and file tools, which never ask
```

- Messaging or stopping another member's session always asks, with the owner named
  on the card.
- A launch that names a teammate's shared account itself, to run on or in its
  fallback order, or uses the shared account you saved as your default, passes
  without a card; the transcript note names the account and its owner.
- A launch with automatic [usage fallback](teams.md#usage-fallback) while any
  account is shared with you always asks, since it may move to an account
  nobody chose, even when automatic is the fallback you saved.
- A change applies to the live session at once. The assistant cannot change the
  setting.
- Every auto-approved action is still recorded in the transcript as
  `Auto-approved: <summary>`. If the note cannot be written, the action does not
  run.

> [!WARNING]
> With auto-approval on, nothing checks a launch, a message to your own session or
> a save before it happens. Text the assistant reads from sessions, files and web
> pages can carry injected instructions. The assistant is told to treat it as
> data, and nothing enforces that. Any program in its sandbox, such as a
> command it runs, can also call the assistant's tools and gets the same pass. See
> [security.md](security.md#the-assistant).

After you approve three cards in a row that auto-approval would have passed,
not all of one kind, the panel offers **Skip approval cards for the
assistant?** when it is idle. Three of one kind highlight that kind's
[rule](#approval-rules) instead.
**Turn on auto-approval** turns it on. **Not now** asks again in 7 days, then 30,
then never. **Don't suggest again** stops it.

### Shell and file tools never ask

With `assistant-sandbox` on the assistant has
[no shell or file tools](#with-assistant-sandbox-on). With it off, the
assistant's own shell and file tools run without asking, with or without
auto-approval. The session starts in the same mode Enhanced sessions use: Claude
Code `bypassPermissions`, Codex `agent-full-access`. Installing a tool, editing
a file or running a command in its sandbox needs no click. A question the
agent asks you still appears as a card.

## While you are away

With the server option `assistant-wake` on
([install.md](install.md#server-options)), the assistant looks at your
sessions' needs on its own. Once you have sent it one message, each time
one of your sessions asks a question, waits on a permission request,
stalls or reports that it needs you, it starts a turn of its own: a
**one-off session**, separate from your conversation, that runs for Claude
Code only, for at most 10 minutes, and at most 100 times in any 24 hours.
A card you approved that fails starts no turn: your conversation records
it as `Failed` with the error ([Approve an action](#approve-an-action)).

A one-off session reads what the need is about, and it never acts:

- An answer to a question or a permission request it was started for is
  recorded as its pick, with the one-line reason it gives; an answer to
  any other is refused. You answer as before; the session gets only your
  answer.
- Any other action on that session, such as a message to it, shows you
  a card, even where an [approval rule](#approval-rules), a
  [grant](#grants-and-pause) or [auto-approval](#auto-approval) would
  have passed it. An action on any other session, or on one with more
  than one need at once, is refused.
- Each need still sends you its notification and is listed in
  **Needs you**. A refused action changes nothing for you: each need of
  that session stays under **Needs you** with its notification.

With `assistant-actions` on as well, a one-off session acts no more than
without it: its answers are still recorded as picks, and no action from
its cards runs until you approve it.

Nothing starts while the assistant is off or its
[hold](#what-waits-when-you-turn-it-on-again) stands, while you
[Pause](#grants-and-pause), in a workspace whose grant you revoked, while
its sign-in has ended, or until its account's usage limit resets.
While a workspace or the server is paused (`cfd grant pause --workspace`
or `--server`), a turn records no pick for a session there.
Turning the assistant off, Pause and revoking a grant stop a one-off
session that runs. A message you send meanwhile waits behind it. Its
transcript is kept 30 days under `one-offs/` in your assistant
directory.

## Notifications

Cloudfield watches every session the assistant launches, reopens or messages
for you: it
creates a [watch](watches.md#assistant-watches) with source `assistant`,
listed in **Settings > Watches**, where you pause it to stop the notices. If
the watch cannot be created, the conversation says so with the error. You do
not ask for updates. You are told when the session:

| Notice | When |
| --- | --- |
| Finished | The session's agent reported done, the session completed, failed or was stopped, or a member closed it as merged or abandoned |
| Needs input | The agent asks for a permission, or asks a question or a form in a session that is not Background |
| Needs attention | The session [needs you](failure-handling.md#needs-you) with no question pending: it reports `needs-input` or `blocked`, hit a usage limit, disconnected, or failed and you have not seen it. Waiting on agents, CI or a process never notifies. The reason is worded as in [push notifications](networking.md#notifications) |

The assistant records finishes in the conversation without a toast or push.
Set an explicit [watch](watches.md) to be notified on completion.
Requests and blockers also raise a toast, a badge and a device notification.
Your own sessions already push you when they need
you, so the watch does not push those again
([no double pushes](watches.md#no-double-pushes)). Each state is announced
once; a need the session stood in when the assistant acted on it is not
announced. The watch ends when the session reaches its final state, expires after
14 days, or goes with the session when it is deleted.

## Model

**Settings → Assistant → Model** picks the model the assistant uses, from the
list **New session** shows for its agent (`agent.models`); **Agent default**
leaves the agent's own. The choice is stored per member for that agent and
applies from the next turn, with no restart. **Agent default** sets the model
the agent reported when it started the conversation (for one started before
this setting, when the server first loaded it), which the server keeps with it,
so a resumed conversation that still reports an earlier choice goes back too;
choosing it never needs the list. The server keeps the model id the agent
reports, which can be an alias such as Claude Code's `default`; when the
meaning of an alias changes, a conversation on that alias follows it. Otherwise
a conversation keeps the agent default it started with, and after the agent's
own default changes, a new conversation picks up the new one, so the setting
shows **Agent default** without naming a model. A new model the agent does not
list is refused with the list it offers. A model chosen earlier that the list
no longer has stays chosen, marked `Not in <agent>'s list now`, and is still
asked for. If the agent refuses the model when a turn starts, the assistant
still answers, on the model it runs, and a **Model not set** notice in the
conversation gives the agent's error, once per conversation and choice; an
agent that does not answer the change within 30 seconds counts as refusing it.

## Conversations

Send with Enter (Shift+Enter inserts a newline). **Stop** cancels the turn in
progress; if the agent keeps going, press it again. If the server does not
answer within 10 seconds, Stop shows `assistant.cancel got no answer within 10
seconds` and can be pressed again. A message the server does not accept within
60 seconds shows `assistant.prompt got no answer within 60 seconds` and stays
in the box; **Send** retries it under the same idempotency key, so it runs at
most once.

### The queue

A message sent while a turn runs is queued: **Send** becomes **Queue** (its
arrow turns into a list with a plus), and the message shows at the end of the conversation, numbered under **N queued,
run after this turn**, until its turn starts. Queued messages run in that
order, each when the turn before it ends.
**Stop** cancels only the running turn; the next queued message then runs.
**Remove** takes a queued message off before it runs. At most 5 wait; a sixth
fails with `assistant: 5 prompts are already queued; wait or remove one`.

The queue is stored on the server, so it survives a reload and a restart. A
turn the server lost to a restart is marked `Interrupted` with `the server
restarted while this turn ran; it was not sent again`, and is not rerun; the
waiting messages then run. A queued message that could not start shows
**Not sent** with the server's error, above the queued ones; **Retry** puts
its text back in the message box, once an agent is ready, and **Dismiss**
removes it. Each queued message names the door it came from. **New conversation** deletes the
queue with the conversation: waiting messages, and the stored text and
replies of earlier ones.

Every message records where it came from. A chip on each of the last 50
names any door other than the dashboard: **from phone** for the Android app,
**from desktop** for the desktop app, **from ChatGPT (connector)** for a
connector. The server stamps the origin from
the connection that carried the message; the Cloudfield app only names which of
its own clients it is, which labels the message and decides nothing. A
connector origin is set only by the connector's own route, never by a request
field.

There is one conversation per member. It survives page reloads and server
restarts. If the agent stops, the next prompt starts it again. **New
conversation** asks **Start a new conversation?**, then deletes the transcript,
removes the assistant's container and deletes everything in its home but the
sign-in files: sessions, history, todos, file history, shell snapshots and
logs. The installed adapter is outside the home and stays. What the assistant
already did stays done.

### Earlier assistant state in your home

Before the assistant had its own container it ran in your environment, in
`~/.aether/assistant`, and kept its sessions in your home. That state, and the
login it borrowed from your home, are not moved, because any session could have
changed them. Delete the old state from `cfd terminal`; the session
directory is named after your home's path, `-root--aether-assistant` when it
is `/root`:

```sh
rm -rf ~/.aether/assistant ~/.claude/projects/*--aether-assistant
```

Codex sessions from that time are in `~/.codex/sessions` together with the
Codex sessions your Cloudfield sessions wrote.

## Preferences

A **preference** is a short instruction about how you work that you ask the
assistant to remember, such as "remember that I prefer table output". Only
you can read, change or forget your preferences; teammates, admins, your sessions
and connected apps such as ChatGPT cannot reach them.

With the server option `assistant-memory` on, your preferences become judged
rules in **Settings → Rules**, the assistant saves one itself only from a
conversation at `person` or `server`
([levels](assistant-memory.md#what-the-assistant-writes)), and
**Settings → Memory** shows its memory instead of this list
([Assistant memory and rules](assistant-memory.md)). The rest of this
section describes the option off.

- **Save one:** say "remember", "from now on" or "always". The assistant
  saves your own words from that message without a card, and the transcript
  shows **Saved** or **Updated** with the text. In a conversation that read
  through the reads of [What it reads](#what-it-reads), it shows a card
  first, with the words it saves and the workspace, and approving it saves
  exactly those. A preference is at least 3
  words and 12 characters and at most 500 characters; the assistant saves at
  most 3 per message and you keep at most 200. Saving text you already keep
  for the same workspace, or for all of them, fails with
  `already remembered as preference <id>`.
- **What it can quote:** only a run of whole words you typed in your latest
  message, stored as you wrote them. It refuses paraphrases, anything
  gitleaks flags as a secret, and text it treats as pasted: lines starting
  with `>` and the lines after them up to a blank line, fenced code blocks
  (up to a fence at least as long as the opening one, or to the end of the
  message), and lines indented by four columns or more, where a tab
  reaches the next multiple of four; an indented fence is such a line, not
  a fence.
- **See, edit and forget:** **Settings → Memory** lists them. The assistant
  can also forget one after you approve its card, even while preferences are
  off or the conversation is temporary. Forgetting deletes the preference;
  the assistant's next prompt tells it not to use the old text. If the
  preference changes while its card waits, approving the card forgets
  nothing and the call fails with `changed since you saw it`.
  **Undo** on a Saved, Updated or Forgotten card restores the earlier text
  through Settings, so the preference then reads **Added in Settings**. It
  refuses, and says why, when the preference changed since the card. The
  **Temporary chat** switch appears only on servers that support it.
- **Turn off:** switch off preferences in **Settings → Memory**
  (`assistant.settings` with `preferences_enabled: false`). The assistant
  then neither reads nor saves them, and each of your messages tells it not
  to use the preferences it read earlier in the conversation. A
  **temporary** conversation (`assistant.settings` with `temporary: true`)
  does the same until **New conversation**, which also deletes the agent's
  session files in the assistant's home, as it does for every
  conversation.
- **Precedence:** your current message overrides a saved preference. A
  preference never changes a setting and never chooses an account, a
  fallback, a merge, a push or auto-approval. With auto-approval on, a launch
  or message whose text contains a saved preference still shows its card.
- **Scope:** a preference applies in all workspaces, or in one. A
  preference for one workspace takes the workspace of the page your message
  was sent from, which the message carries only while **Share the page I am
  on with the assistant** is on. It belongs to you on this server and is not
  synced to other servers.
- **Take them elsewhere:** `cfd export` writes your preferences,
  those switched off included, and the notes you typed to one file;
  `cfd import FILE` adds a file's preferences as yours, on or off as
  they were, after showing each one ([Privacy](privacy.md#portable-export)).
  **Settings → Memory** has both as **Export…** and **Import…**; an
  imported preference reads **Imported**.

With `assistant-memory` off, the assistant never saves anything you did not
ask it to, never imports your agent's own memory files or past conversations,
and never stores pull request, CI or session state. With it on, the assistant
also writes memory entries without being asked. One written at `own`, `team`
or `outside` waits, unused, until you keep it; one written at `person` or
`server` is used at once ([levels](assistant-memory.md#what-the-assistant-writes)).
[What the Assistant writes](assistant-memory.md#what-the-assistant-writes)
says what keeps pull request, CI and session state out of an entry.
What forgetting does not remove is listed in
[Privacy](privacy.md#assistant-preferences).

## Limits

- One assistant per member, acting only for that member.
- It uses the account you signed it in to.
  [Account sharing](security.md#account-sharing) does not apply to it.
- Sending a prompt needs the permission to launch sessions (collaborator or
  admin).
- Nothing enforces that it treats text from sessions, files and web pages as data.

## Troubleshooting

A failed start shows **The assistant stopped** with the error and **Retry**.

| Message | Fix |
| --- | --- |
| `assistant: no agent is ready; sign in to Claude Code or Codex for the assistant` | [Sign in for the assistant](#first-use) |
| `scheduler: couldn't verify the assistant's sign-in with Anthropic: ...` (or `OpenAI`) | The server could not reach the vendor's sign-in service, or it answered with an error; the detail follows. Check the server's network access, then **Retry** |
| `scheduler: Anthropic answered 400 Bad Request: the sign-in service refused the assistant's sign-in. Sign in again` | The vendor refused the refresh token. [Sign in again](#first-use) |
| `scheduler: not signed in for the assistant. Sign in for the assistant first` | No sign-in was recorded, or the sign-in wrote no usable file. [Sign in](#first-use) |
| `scheduler: the assistant's sign-in changed since you signed in. Sign in again` | The sign-in file is not the one you made; only the assistant's own agent writes it. [Sign in again](#first-use) |
| `scheduler: the assistant's sign-in held what Cloudfield does not keep, and it was removed: ...` | The keys follow the colon. Only the assistant's own agent writes that file. **Retry**, and sign in again if the agent then reports no sign-in |
| `scheduler: install Claude Code for the assistant exited 1: ...` | The adapter install failed; npm's output follows the colon. Fix the cause (often network access), then **Retry** |
| `assistant: 5 prompts are already queued; wait or remove one` | Five messages already wait. **Remove** one, or wait for the running turn |
| `the server restarted while this turn ran; it was not sent again` | The turn may have done part of its work. Check, then send it again |
| `The previous conversation could not be read and was discarded` (shown with `assistant-sandbox` or `assistant-wake` on) | **New conversation** found the earlier conversation's file unreadable and removed it; its waiting cards were withdrawn. Ask again for anything you still need from it. The read error is in the server log (`sudo journalctl -u aether-server`) |
| `The previous conversation could not be read, and New conversation did not finish. Try again.` | Select **New conversation** again. The cause is in the server log (`sudo journalctl -u aether-server`) |
| `This conversation could not be read. Start a new conversation.` in the Assistant panel, or from a client that reads the conversation | The conversation's file is unreadable, so its history cannot be shown. Select **New conversation** under the message; it starts the new conversation without asking to confirm, since nothing readable is lost. If the conversation can be read by then, for example because you started a new one on another device, it is kept and shown instead. The cause is in the server log (`sudo journalctl -u aether-server`) |
| `assistant: open the claude session; stderr: ...` | The adapter failed to start. Read stderr, then **Retry** |
| `the member did not answer before the card expired` | The card timed out. Tap **Ask again** on it for a new card |
| `assistant.prompt: card <id> was already asked again at <time>` | **Ask again** was tapped for this card already, on this or another device. The card shows `Asked again at <time>.`; read the Assistant's reply to that prompt |
| `assistant.prompt: only you ask again for a card, in the Assistant panel` | Only the card's member, in their own Assistant panel, asks again for a card. A connector or another member cannot |
| `The card changed after you approved it, so nothing was run.` followed by `You approved: ...` and `It now reads: ...` | The target changed while the card waited. Read the new text and ask again |
| `The card changed after you approved it, so nothing was run.` followed by `<part> changed after the card was made.` | The card's title still reads the same, but the named line, table or fact changed while the card waited. Ask again for a card made on it now |
| `the server restarted while it ran; check before retrying` | The call may or may not have taken effect. Check the session before you ask again |
| `<method> was not approved: record the approval: <error>` | The approval could not be saved, so the action did not run. Try again |
| `the assistant is not configured on this server` | The server runs without the assistant |
| `assistant: the server is shutting down` | Try again after the restart |
