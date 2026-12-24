# Enhanced sessions

A session normally shows the agent's own terminal UI. This is **Standard** mode. In
**Enhanced** mode, Cloudfield drives the agent over the Agent Client Protocol
(ACP), a JSON protocol on the agent's stdin and stdout. The dashboard then shows
the agent's messages, tool calls, diffs and permission prompts as native
controls in a **Chat** view, instead of a terminal. Read [Agents](harnesses.md)
first to install and sign in to an agent. Other terms are in the
[glossary](README.md#concepts).

## Which agents

| Agent | How it serves ACP | How it runs without asking |
| --- | --- | --- |
| `claude` | adapter `claude-agent-acp` | session mode `bypassPermissions` |
| `codex` | adapter `codex-acp` | session mode `agent-full-access` |
| `pi` | adapter `pi-acp` | no native per-tool prompt gate; extensions can ask |
| `omp` | `omp acp --auto-approve` | the `--auto-approve` flag |
| `opencode` | `opencode acp` | `{"permission":"allow"}` in `OPENCODE_CONFIG_CONTENT` |
| `copilot` | `copilot --acp --allow-all` | the `--allow-all` flag, which the session cannot take back |
| `gemini` | `gemini --acp` | session mode `yolo` |
| `cursor` | `agent --force acp` | the `--force` flag |
| custom | the definition's `--acp` command | the definition's `--acp-mode` |

`antigravity` has no Enhanced mode ([Agents](harnesses.md#antigravity-cli)).

Like Standard, a new Enhanced session starts with the agent's native bypass
where available. Cloudfield also answers eligible ACP tool requests by default
on your own or a shared account, including after account fallback. **Ask me**
leaves those requests for you without changing the agent's native bypass. An
agent's policy and safety checks can still ask.

`claude`, `codex` and `pi` need their adapter installed: `cfd agent add
<name> --enhanced` installs the agent and its adapter
([Enhanced adapters](harnesses.md#enhanced-adapters)).

## Choose Enhanced

**Set up** on the **Agents** page, or onboarding's **Agent** step, shows both
modes before anything installs. Enhanced shows messages, tool activity, file
changes and approvals as controls. It runs through an adapter, so some
agent-specific commands and screens are missing, and it starts a few seconds
slower. Enhanced sessions of Claude Code, OpenCode and omp report their cost to
[Insights](insights.md#cost) and budgets; Standard sessions report none. Both modes
act without asking by default.

Enhanced is needed for full functionality. In a Standard session:

- **Chat** leaves out the agent's messages, tool calls and diffs. Follow its
  work in the terminal.
- Cloudfield cannot show or answer the agent's permission prompts. Answer them
  in the terminal.
- A running session has no model, effort or session mode controls. Change them
  in the terminal.

For an agent **Set up** suggests Enhanced for, it lists Enhanced first with the
tag **Recommended**, and shows these limits while Standard is selected. **Use
Enhanced** there selects Enhanced.

The dashboard remembers the mode you last chose for each agent, in **Set up**,
in **New session** or in the **Default mode** select on the **Agents** page, and
**New session** starts on it. A launch from **New session** saves the
agent, mode and model on the server, so every device starts from them
([Saved launch choices](teams.md#saved-launch-choices)). For an agent with no remembered mode, **New session** starts on Enhanced when the agent's Enhanced mode is installed, and on Standard
otherwise; `cfd session` and the connector do so
whenever no mode is named. **New session** lists Enhanced first. Before an
agent's Enhanced mode is installed, **Set up**
suggests Enhanced for Claude Code, Codex, oh-my-pi, OpenCode, Copilot, Gemini
and Cursor, and Standard for the rest and for an agent whose command an
administrator [overrode](harnesses.md#custom-and-unlisted-agents). Once it is installed, Set up starts on
Enhanced. A mode the dashboard remembers for the agent comes first.

## Launch an Enhanced session

```sh
cfd session "fix the flaky login test" --agent codex --mode enhanced
cfd session "fix the flaky login test" --agent claude --mode enhanced --model opus --effort high
```

`--mode` takes `standard`, `enhanced` or `background` on `cfd session` and
`cfd template save`. The task is the session's
first prompt. An agent with no ACP command is refused:

```text
scheduler: harness "custom" has no command for mode "acp"
```

The launch returns once the session's sandbox runs, without waiting for the
agent to start. If you pause before the first conversation opens, **Resume**
reuses the agent if the server connected to its keeper during startup.

The server holds messages sent while the agent starts. `run.inject`
answers `outcome: "queued"`, the message reads **Queued**, and the agent gets
the task first, then each held message in the order sent. If the agent does
not start, each held message reads `not_sent` with the error that stopped it
([Restarts and failures](#restarts-and-failures)). A stop or an option
change in that window runs once the start has ended, a switch to Standard
is refused until the agent has reported its session, and a turn cancel or an
answer is refused with `scheduler: the Enhanced agent is not running: the
agent is still starting`. A server that shuts
down in that window waits for the start to end. One killed in that window
turns held messages `not_sent` with `agent connection closed`; the next
server process starts the agent again, sets its mode, model and effort, and
sends it the task. Background
sessions still wait for the agent, so their launch reports a start that
failed.

`--model` is set after the session opens, so the launch itself still
succeeds. If the agent rejects it, the session runs on the agent's default
model, or the one it already had, and says so: the session's `model` becomes
that one, `refused_model` names the refused one, `model_error` holds the
reason, and the Session view shows a **Model not set** error notice, such
as `The agent refused "claude-fable-5-2", so the session runs on the agent's
default model: ... Invalid value for config option model: claude-fable-5-2`
from a Claude Code that predates the model. A Background session driven over
ACP ends instead, with `model not set: <the agent's error>`. Standard
sessions, and Claude Code's Background sessions, pass the model to the CLI,
which fails the turn with its own error, for example `Claude Code 2.1.287
does not support this model; version 2.1.290 or newer is required. Run
'claude update'`. A model you
pick later from the composer menu becomes the session's recorded model and survives a
**Resume**, a server restart and a switch to Standard. A model id Cloudfield cannot
store (whitespace, a leading `-`, or over 128 bytes) shows a **Model not
recorded** notice.

`--effort` is set after the model, through the agent's `thought_level` session
option, so the first turn already runs at it. Copilot reads
`--reasoning-effort` on `copilot --acp` itself, so its Enhanced sessions get the
flag instead. If the agent rejects the effort or advertises no effort option,
the Chat view shows an **Effort not set** error notice, and a Background session
driven over ACP fails rather than run at the default. An effort you pick later
from the composer menu becomes the session's recorded effort and survives a **Resume**
and a switch to Standard, like the model.

To change either on a running Enhanced session from a shell:

```sh
cfd session set <session-id> --model opus --effort high
```

Give one flag or both. Each value is one the agent offers, as in the composer
menu, and is recorded like a pick there. `cfd agent models <agent>`
lists models and `cfd agent list --json` each agent's `effort_levels`.
The command prints what the agent reports afterwards, such as
`session <session-id> set to model opus, effort high`, which can differ from
what you typed: Claude Code's adapter takes `Sonnet` as `sonnet`.
`cfd timeline <session-id>` then shows the note
`set model opus, effort high` with the member who ran it. A value the agent
refuses fails with its reason:

```text
cloudfield: rpc error -32603: set the session's model: acphost: session/set_config_option: {"code":-32603,"message":"Internal error","data":{"details":"Invalid value for config option model: xyz"}}
```

The model is set first and stays changed if the effort then fails: the error
then ends with `; the session is now set to model <model>`, and the timeline
note names the model alone. The effort levels can depend on the model, and an
agent with no option for one is refused:

```text
cloudfield: rpc error -32602: scheduler: the session's agent offers no such option: effort
```

A paused session is refused, and the error names
`cloudfield resume <session-id>`. A Standard session is refused too, because
its model and effort change only inside the agent's own terminal:

```text
cloudfield: rpc error -32002: run.option.set: session run-d6ay38tj8j is a Standard session, where the model and effort change only inside the agent's own terminal: run cloudfield attach run-d6ay38tj8j and change them there, or run cloudfield session switch run-d6ay38tj8j --mode enhanced first
```

The error names `cloudfield session switch` only when the session's agent can
switch a running session ([Switching a running agent](#switching-a-running-agent)).

The session's sandbox is the same as a Standard session's, with the same image, home,
Pause and Close. The agent's ACP server runs beside a login shell,
and the **Terminal** tab is that shell: use it to log the agent in or inspect
the checkout ([terminal.md](terminal.md)).

## Spare sessions

A launch waits for a session VM to boot and for the agent to start. With
`session-runtime vm`, the server skips that wait by keeping **spare
sessions**: a session VM with its checkout and an agent that is started
and has opened no conversation. A launch that a spare matches becomes that
spare. No member can see a
spare. It is in no session list, count, notification or event, and
`cfd kill <session-id>` of one answers that the session is not found.
On **Insights → System** it is in nobody's list of sandboxes or container
layers. A super admin sees it only in the count of **Other sandboxes** and,
by its member, among the largest storage owners.

- **Kinds of launch.** A spare is made for one kind of launch of one
  member: a workspace, an agent, the account whose default login it runs
  on, a permission tier, limits, and whether a lead session starts it as a
  subsession. The subsessions of all your lead sessions are one kind: a
  spare serves whichever lead starts one next. You keep a **pool** of 2
  spares for each kind you launched in the last 8 hours, and 3 for 2 hours
  after two launches of the kind came within 10 seconds, at most 12 in
  all. After the 2 hours the server removes the spare made first of a kind
  that still has 3. The server keeps at most 16 for all members. 12 are four kinds
  at 3 or six at 2; on the production host no member launched more than
  four kinds of subsession in 8 hours. At 12, a kind that
  has no spare takes the place of one of the kind you launched longest ago.
  On the production host the 2 would have served 91 to 94 of 100
  subsessions, where a spare for each lead served 31 to 66.
- **Which launches.** An Enhanced session in one repository, on your
  default login or on the default login of an account shared with you, from
  the dashboard, the CLI or a connector, and a subsession a lead session
  starts. A launch on an added or per-use login, one moved to another
  account by usage fallback, one with extra repositories or a Linear issue,
  one that waited for room, one of an agent that takes its effort only
  when it starts (GitHub Copilot CLI), one that names a model for an agent
  that takes it in its environment (OpenCode with `--model`), and a
  subsession in a workspace with a
  [setup script](environments.md#setup-script) leaves no spare and claims
  none. The rule behind the list: a spare's sandbox started with what is in
  its kind and nothing else of a launch, so a launch that would start in
  another sandbox is one no spare stands in for.
  A launch a template's schedule fired does not count as you being at work,
  but claims your spare when it matches.
- **When one is made.** Once the agent of a launch has opened its
  conversation, the server makes a spare you lack, for the kind that has
  the fewest and then the one you launched last, one at a time. Every
  spare starts at the head of the workspace's base branch. None starts
  while a launch of yours runs or its agent still opens: making one takes
  about 10 seconds of a VM's CPU, which the session that just began would
  wait for. Opening **New session** in a workspace counts as a launch for
  the kinds you launched there yourself: their 8 hours start again and
  missing spares are made. It is no launch for the 10 seconds above: the
  launch that follows it does not make the pool 3. A launch of
  yours while a spare still starts
  cancels that start, which begins again after the launch. A kind whose
  spare could not be made, as when memory is short, gets no more until your
  next launch of it.
- **What it costs while it waits.** Once its agent has started, the server
  stops the spare's vCPUs with Cloud Hypervisor's pause, as it does for a
  session [asleep in memory](failure-handling.md#sessions-in-vms). A
  waiting spare uses no CPU and keeps the memory it held. The claim runs it
  again and sets its clock. A spare is not a sleeping session: it is never
  saved to disk, `--vm-unload-after` does not apply to it, and it is
  removed when its 8 hours end or the host needs its memory.
- **Claim.** Your launch becomes the spare of its kind when the spare is
  the session that launch would start now but for its commit: the same
  member, account, workspace, agent, permission tier, limits, profile
  snapshot and sandbox (image, user, mounts, environment, secrets, installed agent
  programs and agent command). The launch makes the spare's branch, named
  after the task, and returns the spare's session. As after a launch with
  no spare, the rest follows the launch: the waiting agent opens its
  conversation (ACP `session/new`), in the checkout as it is then and with
  the instructions, memory brief and MCP server a launch without a spare
  sends; the server sets the mode, `--model` and `--effort` and sends the
  task as the agent's first prompt. A message you send meanwhile reaches
  the agent after the task. The agent's process is not started again,
  unless it refuses the conversation: then the server starts it again in
  the same VM, as a launch without a spare starts it.
- **The launch's commit.** A spare starts at the head of the workspace's
  base branch. A launch from another commit or base branch, as every
  subsession is, which starts from its lead's commit on its lead's branch,
  has the claim switch the spare's checkout there before the agent opens
  its conversation. The commit may be ahead of the spare's, behind it or
  on a history that diverged. The server sends the VM the commit's objects
  from the workspace's repository, with no fetch from a remote. The
  checkout then is the one a session started from that commit has: its
  files, index, `HEAD`, `origin/<base branch>` and `cloudfield.base`. The
  session's base branch, its fork point, its diff history and its diff
  watch are your launch's, so its changes and every diff in **Files** count
  from there, also after its VM is stopped and started. Two things make
  such a launch a miss, since the spare cannot
  become that session: a file in the spare's checkout that its base does
  not have, tracked, untracked or ignored (a spare's first boot records
  every file's stat data in its index, so the claim checks this without
  reading the files); and a workspace
  [setup script](environments.md#setup-script), which ran in the spare at
  the spare's base. Every subsession in a workspace with a setup script
  would miss, so no spare is kept for subsessions there and none is
  reserved.
- **Subsessions.** When a lead session starts a subsession and one of your
  spares for subsessions waits, the subsession gets that spare's session
  ID, and its launch claims that spare alone. The spare's sandbox started
  with `CLOUDFIELD_SUBSESSION=1`, as every subsession's does, and names no
  lead: the lead is recorded with the reservation, and the agent's
  instructions name it when the conversation opens. The server chooses the
  subsession's account and login when the lead asks for it, as it does
  again when the subsession starts, and reserves a spare for that launch.
  A subsession no spare can stand in for (extra repositories, a Linear
  issue in its task or on its lead, an added login, also one the server
  chose because it comes first among the account's logins, a move to
  another account by usage fallback, a workspace with a setup script, a
  model its agent takes in its environment) reserves
  none. Nor does one that is queued behind its lead's limit of busy
  subsessions ([`--child-max-live`](teams.md#limits-and-usage)): the spare
  stays for your other leads. A spare whose subsession is cancelled or
  refused before it starts is removed.
- **Miss.** When anything else differs, the spare is removed and the
  launch runs as it does without one. A subsession starts once its spare is
  gone, since it starts under the same session ID. No other launch waits
  for that removal.
- **Busy caches.** The claim compares the spare under your cache lock,
  which another start of yours holds until its VM has booted. The server's
  own upkeep holds it for milliseconds: the cache cleanup at every server
  start and every hour, and each session of yours that ends. A launch of
  your own with a spare of its kind waiting waits up to 250 ms for the
  lock, and the server admits no other launch meanwhile. It does not wait
  while another launch of yours is under way, from its start until its
  agent has opened: that one may hold the lock through its VM's boot. One
  that finds the lock still held leaves the spare and runs as it does
  without one. A subsession does not wait there: it starts once the lock
  is free, and then claims its spare.
- **Removal.** A spare is removed 8 hours after your last launch of its
  kind, when memory or disk runs short
  ([failure-handling.md](failure-handling.md#recover-from-memory-pressure)),
  when its workspace is deleted, when the share of
  the account it runs on is revoked or its login turned off for shares, and
  when you or the owner of the account it runs on are removed, merged into
  another member, change role or lose a workspace grant. Nothing of a spare
  is kept, so its removal kills the processes of its VM and asks nothing of
  the guest, whose vCPUs are stopped.
- **Server restart.** A spare that waits with its vCPUs stopped stays as it
  is while the server restarts or updates. The next server keeps it in the
  pool of the same kind of launch, a spare for subsessions under no lead as
  before, after it has checked again what the start of a new spare checks: you, the account's owner and the workspace exist, the agent
  still starts an Enhanced session that takes an effort while it runs, the
  account's default login is shared with you, signed in and not billed per
  use, and you and the account's owner reach the workspace. It removes a
  spare that fails a check, so a share revoked while no server ran leaves
  none. It also removes one made more than 8 hours ago, one that was
  still starting, being claimed or reserved for a subsession when the server
  stopped, one past the limits above or past 2 of its kind, one a server
  from before the pools made for the subsessions of one lead, and one whose
  VM a server with another
  guest protocol started. Kept spares count toward the
  pool's 2, so none is made beside them; a kind that had 3 keeps the 2
  made last, since the next server does not know of the burst.
  A kept spare is at the commit the base branch had when it was made, and
  the claim switches its checkout to your launch's commit as it does for
  any spare. The next server does not run a kept
  spare's VM and starts no agent in it. The claim runs the VM and attaches
  to the agent the last server started, through that agent's
  [keeper](#restarts-and-failures), which kept what the agent answered when
  it was initialized (ACP `initialize`). The agent is neither started nor
  initialized again: it opens its first conversation for your launch, as
  the agent of a spare this server made does. So a kept spare saves your
  launch what any spare saves: the VM's boot, the checkout and the agent's
  start. When the server cannot attach to the agent as it waited, the
  spare is a miss: it is removed and your launch runs as it does without
  one. The VM keeps the helper of the server that started it, as a session
  that ran through the update does. A kind of launch outlives a restart
  only with its spare, whose 8 hours then count from when it was made.

A spare never serves another member, account, workspace or permission
tier: a subsession is reserved only under a spare of its own member,
workspace, agent, account and tier, the claim compares member, account and
workspace with the launch and its sandbox with the one the launch would
start, checks your access to the workspace again, and your launch has
passed the checks of the account's share before it looks for a spare. A
spare carries nothing from one lead to another: it has had no prompt, its
agent has opened no conversation, so it has read no instruction file,
started no MCP server and written no transcript, and its checkout is
switched only while it holds nothing but its base. A spare nobody claims
leaves no transcript in your home.

What follows from an agent whose process started before the launch:

- What the agent's process reads when it starts, before any conversation,
  is from the spare's start, up to 8 hours before your launch. Claude
  Code's adapter (0.86.0) reads nothing of your home or the checkout then:
  Claude Code itself starts with the conversation, so `~/.claude/settings.json`
  (hooks), `~/.claude.json` (MCP servers), `~/.claude/CLAUDE.md` and the
  repository's instruction files are read at the claim, and your
  `SessionStart` hooks run then. oh-my-pi (17.3.8) reads its settings in
  your home and the checkout's project settings when its process starts,
  and reads the project settings again for each conversation. Codex's
  adapter (2.13.0) starts `codex app-server` when it is initialized; what
  that program reads then was not checked. pi, OpenCode, Gemini CLI and
  Cursor were not checked. The claim does not compare these files.
- A spare nobody claimed is removed as it is: the server commits nothing in
  its checkout and publishes nothing of it.
- After a claim that switched the checkout, its remote-tracking branches
  other than `origin/<base branch>` are as old as the spare, and its reflog
  also lists the commit the spare started at.
- A spare has no branch in the workspace's repository, so no `git fetch`
  and no `cfd sync` sees one. Until the claim the server keeps its
  checkout under `refs/aether/spare/<session-id>`, a ref it offers to no
  fetch. The claim creates `cloudfield/<task>` there, the name every
  session branch starts with, which the agent may then
  [rename](coordination.md#name-the-session-branch). The checkout's local
  branch is `cloudfield/<short id>` until the claim renames it, before the
  agent opens its conversation.
- The server makes a spare only while 1 GiB is available for it above its
  other memory reserves
  ([install.md](install.md#server-prerequisites)). On the production host
  a waiting spare's VM held 1.3 to 1.5 GB with oh-my-pi started, so a pool
  of 2 holds about 3 GB for each kind. The tool caches a spare
  writes are kept out of your cache pool until a launch claims it.

On a bare-metal test host with a scripted agent, a launch that claimed a
spare returned in 25 to 70 ms, of which running the VM again took 2 to
8 ms, after the spare had waited 0 s, 30 s and 3 minutes, and the same
launch with no spare in 511 to 704 ms. A claim with a task and a model
returned in 25 to 50 ms, whether the agent answered the task at once or
sent nothing for 3 s. A claim of a spare kept over a server restart
returned in 60 ms, 33 ms of it attaching to the agent, and the same launch
after a restart with no spare in 618 ms. A claim that switches the
checkout waits for the switch. On a quiet host that was about 0.1 s for a
checkout of 50 files (79 to 134 ms: one commit ahead, 7 files behind, a
diverged branch, also after a restart, or one with a changed
`.gitattributes`, where every file is checked out again) and 0.5 to 0.6 s (487
to 615 ms) for one of 20,000 files to a commit in which 10,005 differ; while
other builds ran on the host, up to 275 ms and 748 ms.

What the launch does not wait for is the agent's own: opening the
conversation. The scripted agent opens one at once. Made to take 1.8 s, as
oh-my-pi took on a production host, the claimed session's agent had its
task 1.86 to 1.88 s after the launch began, and the agent of a launch with
no spare 2.5 to 2.7 s after: on that test host a VM boots and the scripted
agent starts in 0.6 to 0.8 s. On the production host those take about 7 of
a launch's 9 seconds.

The server log has one line for each claim and each miss
([failure-handling.md](failure-handling.md#where-a-launch-or-a-wake-spends-its-time)).

## The Chat view

An Enhanced session opens on **Chat**: one timeline, newest at the bottom.
`cfd logs <session-id> --follow` prints the same conversation in a
terminal as plain lines: messages, thoughts, plans, tool calls, requests and
notices ([terminal.md](terminal.md#scrollback-and-history)).

- Your messages are bubbles on the right, with **Copy the message** beside
  the time on hover (always shown on a touch screen). Everything the agent
  writes to you renders Markdown under them; its last message is the answer,
  closed by the turn's outcome ("Finished in 12s") with **Copy** and **Open in
  Trace**. An earlier message in the turn has **Copy the reply** on hover.
- The work between two of its messages, its thoughts, tool calls, to-dos,
  subagents and answered requests, folds into one header ("Read 2 files, ran
  1 command and edited 1 file"). Click it for one step per call, and click a
  call for its command, output, diff, or input and result. A command's
  output shows its last 40 lines; **Copy the output** copies all of it.
  Files the agent read are chips that open in **Files**.
- Claude's API can replace what Claude Code writes between tool calls with a
  short summary of it. The summary shows as the agent's message, not as a
  thought. Claude Code's thoughts appear once each one is complete.
- While the agent works, the newest header stays open and says what it is
  doing, with the seconds since it began. The session's toolbar and
  **Status** in Details say **Working** without the step. While it waits on
  you it reads "Waiting for your approval: <command>" or "Waiting for your
  answer". Once
  the agent writes again, or the turn ends, the steps fold away, unless you
  opened or closed them yourself or a subagent still runs. When a turn ends
  with no request, the session says **Waiting for your reply**, and the header's
  **Reply** focuses the composer.
- Session notices sit above the message field. Expand a notice to read the
  error or recovery steps. When several apply, choose **Show other notices**
  to see the rest. At narrow widths, look for actions under the three dots.
  The last message and focused controls scroll clear of the box.
- Over the message box, a shelf holds the to-dos, the subagents and the
  changed files, and **Interrupt** while a turn runs. Each item opens its list
  upward, above the shelf's items; opening one closes the others. Under the
  box, a strip holds the session's branch with **Copy**, the sandbox's meters,
  and **Review** once files have changed. In a narrow box the shelf's words
  give way to counts. The subagents item appears with the first subagent or
  workflow the agent launches and counts them ("3 subagents and 1 workflow /
  2 running, 1 failed"). Its list has one row each, running ones first; click
  a row to open that subagent or workflow beside the chat. Once the session
  finishes and every subagent and workflow succeeded, open the work header in
  Chat to see them again.
- With omp, one `task` call can start several subagents. Each appears when
  it starts, not while it waits for a slot. Open its row for the assignment,
  tool previews and any nested agents omp reported. A background agent’s
  report shows its submitted result or the last lines of its reply, not a
  full transcript.
- The meters show the sandbox's **Memory**, **CPU** and **Disk** use as bars
  against the session's limits, yellow from 80% and red from 95%. Hover them
  for the figures, such as `Memory 1.2 GB of 8.0 GB`, or click to open
  Details, which lists **Memory** and **CPU** above **Sandbox size**.
  Memory and CPU show while the sandbox is awake, for the session's owner and
  super admins; Disk shows its last measure while the sandbox is awake or
  asleep. A resource with no limit has no bar. In a narrow box the bars fold
  into one mark, then leave. When a reading fails, a red mark leads the
  dimmed last bars, and Details shows the error under the rows.
- While the agent keeps a to-do list, the shelf shows how many are done and
  the one in progress ("To-dos 2 of 5 Run the tests"). Click it for the
  whole list, scrolled to the one in progress. It leaves once every to-do is
  done or the session ends.
- A workflow is a script Claude Code runs that launches its own agents. Its
  card and row count them ("3 of 8 agents"). Opened, it lists each agent
  under its phase with its state and what it is doing; click an agent for
  its prompt, result or error, model, and tool call and token counts.
  Those agents report status and previews, not a transcript
  ([Background work](#background-work)). **Log** and **Script** sit folded
  under the list.
- Notices, a turn that was cancelled or stopped, and messages between agents
  show inline. **Hide from Session**, under **Agent messages** in Details,
  turns agent messages off.
- Scrolling near the top loads older items. A failed load shows the server's
  error with **Retry**. Once you scroll up, **Jump to latest**, over the end
  of the conversation, takes you back to the end.
- `Esc` in an empty composer moves focus to the timeline. `Esc` again leaves the
  session.

### Pictures, diagrams and math

Ask any Enhanced agent to include a screenshot in its reply, for example
`![Desktop preview](sandbox:/tmp/desktop.png)`. Click or tap a picture to
open it full size. Click again or pinch to zoom. If it fails, copy the
reply to check the path, then choose **Retry**.

- Relative paths and `/workspace/…` read the session's current checkout.
  For `/tmp/…`, you need permission to steer the session and use its login.
  Temporary images must be regular PNG, JPEG, GIF or WebP files up to 8 MiB,
  not links. If the session is asleep, choose **Resume** to load the ones
  this page has not shown yet.
  Sessions started before the image reader was installed need a
  new sandbox. Ask the agent to copy the file into the checkout and link it
  there before closing: closing removes `/tmp`.
- Pictures the agent sends directly as ACP image blocks stay with the
  conversation. Anyone who can read the chat can see them. The same formats
  and size limit apply, up to 64 distinct images or 128 MiB per session.
- Web images load from their site. For a private picture, use a session
  path instead of publishing it.

Ask for a `mermaid` code block to see a diagram, or for LaTeX between
`$…$` for inline math and `$$…$$` for a separate equation. Chat renders both
locally. Choose **Expand** to zoom a diagram. **Show source** reveals the
original diagram or block equation.
Unfinished or unsupported diagrams stay as code. Tables, task lists and
fenced code also work.

### After a turn

A success or failure report from the agent does not close the session: the
timeline shows **Done** or **Failed**, and you can keep sending messages.
**Close** ends the session: its work is committed to its branch and its
sandbox removed. **Resume** reopens it in a new sandbox on that branch,
where the agent restores its conversation and
your next message carries one line in front: where each checkout stands and
what did not carry over
([Resuming an ended session](failure-handling.md#resuming-an-ended-session)).

After 48 hours without use the session gives up its sandbox and stays open
([Idle release](failure-handling.md#idle-release)): its work is committed
to its branch, and a permission card waiting on you is withdrawn, its text
kept as the session's reason under **Needs you**. The next message or
**Resume** starts a new sandbox, where the agent restores its conversation
and hears that the request was withdrawn. A release clears **Conversation
not restored**, so the new sandbox tries the restore again.

When someone else watches or controls the session, the header row starts with
who controls it and one button: **Take control**, **Request control**,
**Cancel** or **Release**. The watchers follow as a pile that opens Details. A
phone shows the same in the **Multiplayer** strip under its tabs. Control works
as in a Standard session ([Session control](terminal.md#session-control)).

### The composer

`Enter` sends and `Shift+Enter` adds a line. On a touch screen, Enter adds a line
and the button sends. The button changes with the turn:

| Button | When | What the message does |
| --- | --- | --- |
| **Send** | no turn is running | starts a turn |
| **Steer** | a turn runs, the box holds text and the agent supports steering | joins the running turn |
| **Queue** | a turn runs and the box holds text: beside **Steer**, or alone when the agent cannot steer | runs after this turn |
| **Resume** | the session is paused | resumes it |
| **Ask** | the message starts with `/btw` | asks a [side question](#side-questions); the turn goes on |

While a turn runs, **Interrupt** sits at the right end of the shelf over the
box, whatever the box holds: it stops the turn and cancels its requests. While
the agent only waits on background work, **Stop waiting** takes its place: it
stops the wait, and tasks already started keep running.

The controls under the text stay on one line. In a narrow box their words give
way to their icons, the mode's name first and the send button's last; hover or
focus a control for its name.

`Enter` never interrupts. `Mod+Shift+Enter` always queues, except a `/btw`
message. `/` lists the agent's commands, led by `/btw` where the agent answers
side questions and `/unwind` where it can
[unwind](#unwind-to-an-earlier-message). `@` lists people and the files in the session's checkout. Pick a
suggestion to insert it at the cursor and keep typing after it. The menus under the box
set the agent's mode, and its model and effort together (**Fable 5.2 High**). The footer shows context window use, such
as **43%**, and turns the needs-you colour from 90%; click it for the breakdown, and for
**Compact** when the agent has a `/compact` command.

To ask a teammate something in a message, type `@` and pick them. The list
starts with up to three people, then the files; type letters of a name to find
anyone else who can open the session. A path (`/` or `.`) lists files alone.
Or type the name and go on, or send: `@bob can you check` mentions Bob Tran
when no other teammate is called Bob and no file or folder is
called that. Among those who can open the session, a whole name goes first.
Close the list with **Escape** to leave the name as text. The message goes to
both: the agent gets it as text with the name in it, and the teammate finds it
in their **Needs you**, under **Mentions**. Their phone, browser and desktop app
[notify them](networking.md#notifications) as soon as you send it, also while
the message reads **Queued for the agent**, waits for the member in control or
waits for the sandbox. If the session cannot wake, the message
reads **Not sent** and stays in your box; sending it again does not tell them
twice. **Open** in **Needs you** brings them to the message in Chat. **Take
back** removes the mention with the message. To write to teammates without the
agent, [add a note](terminal.md#notes-for-people). A `/btw` side question
mentions nobody.

People watching this session can [preview your draft](terminal.md#messages-and-notes)
while it's in the message box. Click a teammate's preview to expand it.

An unsent message stays with its session across pages, mode switches and reconnects.
Reloading the page discards it. While the agent reconnects, the composer keeps
its shape and Send stays disabled until it is back; an empty box and Send's
tooltip say why.

While a launched session's agent starts, the session's state reads
**Starting** and the empty box reads **Message the agent while it starts**. If
the start fails, the box and an unsent message stay, and the panel above the
box shows the error and offers **Retry Enhanced**
([Restarts and failures](#restarts-and-failures)). A message sent before the
retry is refused with the server's error.

Steering, answering, interrupting and changing options need control of the session.
The owner's desktop tab takes it when it first shows Chat and nobody holds
it. Clicking the box or starting to type takes control if it's free. If
another person controls the session, **Send** makes a suggestion without
requesting control. If they release control while your suggestion waits,
click **Take control to decide** under your message, then **Approve** to
skip the rest of the 45-second wait. Approved, or left undecided until the wait
ends, a message joins the running turn as **Steer** does. One that starts with
`/`, or that reaches a paused session, is **Queued** instead, and so is what
its sender wrote after a queued `/` command. From a shell,
`cfd interrupt <session-id>` stops the turn and
`cfd session set <session-id>` changes the model or effort
([Launch an Enhanced session](#launch-an-enhanced-session)): they work while
nobody holds control or you hold it in a tab, and while another member holds
it they fail with that member's name.

**Attach files** adds files to the composer, at most eight: images up to 8 MiB,
other files up to 64 MiB. Drop files over the conversation or composer to
attach them. Images go to the agent as image content. For other files, the
agent gets the full path under `$HOME/.aether/terminal-files/`, outside the
checkout. If the agent does not advertise image support, remove the
image before sending.
An image sent while the agent starts shows **Not sent** if the agent turns out
not to take images. Images attached in **New session** go to the agent as the
first message after the task, sent from the session page once the agent has
taken it. Leaving that page first holds them until you return, and a reload
drops them.

From the CLI, `cfd message` queues a message sent during a turn, and
`cfd message --steer <session-id> "<text>"` is **Steer**. `--steer`
changes nothing when no turn runs, when the agent cannot steer, and when the
message waits for the controller. `--attach <path>` is **Attach files**; a
message with an image is `not sent` to an agent without image support. Both
flags go before the session id ([Messages and
notes](terminal.md#messages-and-notes)).

### Unwind to an earlier message

`/unwind` takes the conversation back to before a message you pick, so the
agent no longer knows that message or anything after it. **Unwind to here**
under a message does the same for that one. It works in Enhanced sessions of
every built-in agent but Cursor, except where a definition overrides the
agent's command.

A confirmation says how many messages go and names the background tasks the
agent runs. It also asks what to do with the files, when Cloudfield has a
record of them: **Unwind, keep files** or
[**Unwind and restore files**](#restore-files-with-an-unwind). Either one then:

1. Interrupts a turn in progress.
2. Copies the agent's conversation up to that point. The original is kept.
3. Stops the agent's process, with its commands, subagents, workflows and
   any server it started. Your shell tabs and [subsessions](teams.md#subsessions)
   keep running.
4. Starts the agent on the copy and puts the message's text back in the
   message box.

Files that you keep stay as they are: the agent can find changes in the
checkout that it no longer remembers making.

The chat folds what was removed behind **Unwound 2 messages**. **Show** opens
it. **Undo** returns the agent to the original conversation until you send
another message or switch agents. It does not restart stopped processes. `cloudfield logs`
and an exported conversation keep the removed messages and mark the unwind,
but after an unwind to the first message `logs` starts at the new conversation.
An unwind deletes no text: what was removed stays in the session's log and in
the agent's own files until [the session is deleted](privacy.md#deleting-your-data).

You can unwind to any message that started a turn since the agent's
conversation began. One [steered](#the-composer) into a running turn, one
before a new conversation, and one before a switch from Standard or the first
after it cannot be picked. Nor can any once `/clear`, `/reset` or `/new` was
sent, because the agent cannot copy its conversation after that. If Codex was
interrupted in the reply just before the message, that
reply and its message go too, because Codex does not keep an unfinished reply.

Copilot, Gemini, oh-my-pi, OpenCode and pi give their messages no id that
Cloudfield can use, so it finds the message by its text in the agent's own
list. It refuses, and changes nothing, when it cannot tell which one it is: a
message with only pictures, a command the agent replaced with other text, or a
text sent more often than the agent recorded.

Unwinding needs permission to steer the session, and the session's control
while someone holds it. It is refused while a permission request, a question
or a queued message waits, with the reason. If the agent does not
open the copy, the error shows and the session returns to the conversation it
had.

#### Restore files with an unwind

**Unwind and restore files** also puts the files in the checkout back as they
were when the message was sent. It takes back every change since then, whoever
made it: the agent, you, a shell tab or another program. **Undo** brings the
changes back with the conversation.

It never moves a branch or a commit. Commits the agent made since stay, and the
restored files show as uncommitted changes against them.

Cloudfield records the files while it sends a message to the agent. It has no
record, and the confirmation offers only **Unwind**, when:

- The agent used its first tool before the record was complete, as can happen
  in a very large checkout.
- The message was sent before the server was updated to a release with this.
- The session has more than one repository.
- More than 64 MiB of the files are not in the workspace's history yet.

A hook that changes files as you send a message can run before the record is
complete. A restore can then keep its changes.

If the server stops during a restore, some files can be left as they were.
Choose **Undo**, then unwind again.

Files that git ignored when the message was sent are not recorded and stay as
they are, also when the agent has added them to git since. Rules in
`.git/info/exclude`, and in a `.gitignore` that git ignores itself, count as
they are now. Git keeps files with its own
[line-ending rules](https://git-scm.com/docs/gitattributes#_end_of_line_conversion),
so with `text=auto` a deleted CRLF file can come back with LF.

The restore is refused, with the reason and the file, and changes nothing when:

- A merge, rebase, cherry-pick, revert or bisect is unfinished.
- A file to restore is in a submodule, or goes through a filter such as Git LFS.
- A file changes while it is restored, or an ignored one is in its place.
- A folder took the place of a file, or a file that of a folder.
- A file has line endings that git does not keep.
- The files to change hold more than 64 MiB together, or all `.gitignore` and
  `.gitattributes` files more than 4 MiB.

You can still unwind and keep the files then. While a turn runs, stop it first.
**Undo** is refused in the same cases, and when a restored file changed since:
put that file back as the restore left it, then undo again.

### Side questions

`/btw <question>` asks about the session while the agent works. `Enter`,
`Mod+Shift+Enter` or **Ask** sends it beside the conversation, never into it.
For example, `/btw What changed and which tests failed?` can use recorded
results without waiting for the agent to write a progress update. The answer
cannot run tools or inspect the checkout.

A **Side questions** panel opens on the right with the question and
**Answering…**, then the answer and **Copy the answer**, or the error that stopped
it. It lists the session's last 100 side questions, oldest first, naming who asked
each one that is not yours. `/btw` alone opens it, as does the **Side questions**
button beside **Details** in the header (under **More** on a phone); `Esc` closes it.
An answer that lands while the panel is closed puts a short stroke on that button.

Anyone who may message the agent can ask, without control of the session, and
anyone who can see the session can read the panel. A session answers one side
question at a time; another asked meanwhile is refused with "A side question is
still being answered." Side questions are not counted in the session's
[Insights](insights.md#cost) cost.

Use the dashboard composer in Standard or Enhanced sessions with any
agent, including a custom CLI. Typing in the terminal itself still goes to the CLI.
Standard sessions use the agent's launch model or CLI default for native
answers. Changing models inside the terminal does not update that choice.

- Claude Code answers from its saved conversation. Enhanced sessions can
  use the adapter's copy even when there is no standalone `claude` on `PATH`.
- oh-my-pi (19.2.0 or newer) and pi (1.1.0 or newer) answer in a separate
  process with tools disabled. Older versions cannot make the same guarantees.
- With any other agent, including a server override, review what will be
  shared and choose **Ask my Assistant** each time. This uses your
  own [Claude Code Assistant](assistant.md#first-use) and its sign-in, not
  the session's account. Start it with Claude Code first. Cancel keeps the
  draft and sends nothing. The answer is visible to everyone who can view
  the session, not just the person whose Assistant answered.

Except for Claude Code's saved conversation, answers use earlier side questions
and answers plus the following information:

- **Enhanced:** recent Chat messages and the activity the agent reported:
  plans, background and subagent work, the latest report and up to 20 recent
  tool calls with paths, exit codes and excerpts of output and code changes.
  Output and code can contain sensitive information. Only approve sharing
  with your Assistant if it can receive that information.
- **Standard:** the task, recent sent messages and latest report. Cloudfield
  does not read the terminal to reconstruct work.

Neither snapshot includes thoughts, attachments or terminal captures. Missing
or incomplete results mean the answer may not cover everything the agent did.

## Permissions and input

A new session starts in the agent's no-prompt setting, so a request arrives
after you switch to a mode that asks, from an agent whose own configuration
still asks, or for a check the agent never skips. Claude Code in
`bypassPermissions` still asks for an explicit `ask` rule in its settings, a
tool that needs a person, and its own safety checks, at every
[permission tier](security.md#permission-tiers), Root access included: a tier
never sets the agent's own prompts, and Cloudfield cannot turn those checks
off. In Cloudfield's integration suite, Claude Code in an Enhanced session
asks before an `rm -rf *` that follows a `cd` in the same command, and
Always allow answers it. Answer here, with `cfd answer` or a connector's `aether_decide_approval`,
or let [Always allow](#always-allow) answer for you. A request left for you
marks the session **Needs you** and docks above the composer, one at a time
(`1 of N`). The composer stays shut until you answer.
**Interrupt** stops the turn and cancels the request instead.

If the agent refuses its no-prompt mode, the Chat view shows a **Mode not
set** error notice, such as `The agent refused mode "bypassPermissions", so
the session runs in "default": ... Mode bypassPermissions is not available in
this session`, and the agent asks as that mode does. Claude Code's adapter
refuses `bypassPermissions` when its settings or managed policy set
`permissions.disableBypassPermissionsMode` to `"disable"`.

- The card names what the agent wants ("Claude Code wants to run a command")
  and shows the command, or the files it changes with their diffs.
- When a tool call's options have distinct kinds, among them allow once and
  allow always, **How long** chooses between **Just once** (the default),
  **Agent's own rule**, the agent's rule for requests like this one, and, on a
  request Always allow can answer, **This session** and, on a session you
  launched and own, **All my sessions** ([Always allow](#always-allow)). Where
  the four do not fit on one line, as in a narrow Details panel, they show as
  a **How long** list. A line under it says what the chosen one does. The allow button takes the choice's
  name: the agent's own words for its two, **Always allow in this session** or
  **Always allow in all my sessions** for Cloudfield's. Reject once sits
  beside it if offered.
- Other option sets keep the agent's own buttons, allow once filled, and a
  request Always allow can answer offers **Always allow in this session** and,
  on a session you launched and own, **Always allow in all my sessions** under
  them.
- Keys `1` to `4` pick an answer shown on the card while it has focus, the
  number on each button, and `1` never picks an allow-always option. The
  Always allow answers have no key.
- A form question shows its fields. A link request shows the URL with **Copy
  link** and **Open**.
- An answered request stays in the timeline as one line, such as "Allowed once
  · run `go test`".
- A subagent's request is the session's request, answered the same way.
- From the CLI, `cfd sessions <session-id>` lists pending requests and `cfd
  answer <session-id> <request-id> <option-id>` answers one: allow once or reject once,
  never the agent's own always. In a running Enhanced session, `--always`
  with a single unambiguous allow once option turns on [Always allow](#always-allow), whose choice `cfd sessions
  <session-id>` shows under `permission prompts`.
- Answering needs permission to steer the session, and nobody else holding its
  control. The first answer wins. Cancelling the turn answers every pending
  request `cancelled`.
- A Default session's `sudo` command is a request too, in Standard sessions as well. It
  shows under **Needs you** in the session's details, not in the dock: **Approve**
  runs it once as root, **Deny** refuses it. Only the session's owner or an admin
  may approve, and neither needs control
  ([Sudo in a Default session](security.md#sudo-in-a-default-session)).

A message sent during a turn waits for it to end (**Queued**), or joins it with
**Steer**. If the agent refuses it, the message reads `not_sent` with the agent's
error. If the connection closes first, the transcript shows `Message not
delivered: agent connection closed` and the message is not resent.

While the agent waits for an answer to its permission request or question, a
steered message reads **Queued**. It joins the turn once the request is
answered and the agent works on. If the turn is interrupted instead, it starts
the next one.

Whoever controls the session can deliver a queued message, their own or a
teammate's, into the running turn instead with **Deliver now** beside it in the
dashboard. For a teammate's message it calls `run.room.decide` with the
message's id and `decision: "deliver"`. For your own, it repeats `run.inject`
with the message's `idempotency_key` and `steer: true`, as the same
`aether_message_session` call on a connector does.
Nothing is sent unless the agent's session still holds the message queued, so
the agent gets it once, in the turn or at its end. A room row the agent can
take this way carries `behind_turn_steerable`. Either call needs what a new
steer needs now: **Steer** on the session, which on a protected session only an
admin or its owner with the collaborator role has, and control of it, or no
controller and being its owner. Like every `run.inject`, the repeat first
wakes a sleeping or saved session; a message kept while the VM was saved is
then delivered into the turn of the agent that picks it up. A member without
**Steer** is refused like any message to the session. Otherwise, when the
member does not control the session, the session is paused
or has not come back from the wake yet, the agent waits for an answer to its
request, or the agent does not support steering, the call sends nothing: it
returns the message as stored, still queued, with the reason in `not_delivered`. A message that protecting the
session cancelled comes back as stored, cancelled, with no `not_delivered`.
If the steer itself fails,
the agent may have the message: it reads `uncertain` with the error and is not
queued again. `cfd message` sends each call under a new key, so it
cannot deliver a queued message now.

A message still queued behind a running turn after ten minutes gets one notice
in the session's history: `A message from <sender> has been queued behind a
turn running since <YYYY-MM-DD HH:MM> UTC.`, followed by `Deliver now sends it
into the turn.` when the agent supports steering and `It is delivered when the
turn ends.` when it does not. Its row in `run.room.list` then carries
`behind_turn_since`, the turn's start, and the dashboard reads **Queued behind
a turn running since <time>** in your local time. A sender that is itself a
session gets no mail about it.

### Always allow

Always allow makes Cloudfield answer the agent's own permission requests to
use a tool in a running Enhanced session. New sessions on your own or a shared
account start with it on unless you explicitly chose Ask. Account fallback
keeps the launcher's choice. Custom command definitions get no implicit ACP
answer. Existing sessions keep their behavior. Cloudfield picks the
request's allow once option as the request arrives, never the agent's own
always option. Turning it on answers no request already waiting; an answer
with an Always allow choice answers its own request only, and one another
answer beat turns nothing on. When an adapter refuses the requested bypass
mode, or you switch away from it, the implicit default leaves requests for you.
An explicit Always allow choice still applies.

**Upgrading with Always allow turned off.** Older servers deleted the
member setting when you turned it off. After upgrade, new sessions on your
own or a shared account answer eligible tool requests automatically until
you choose **Ask me** again. To save Ask for future launches, turn off **Settings →
Launch → Always allow tool requests**. Cloudfield now stores that choice.
The upgrade leaves existing sessions, their recorded agent modes and
requests already waiting alone.

| Choice | Where | What it covers |
| --- | --- | --- |
| **Always allow in this session** | A permission card; `cfd answer <session-id> <request-id> <option-id> --always`; `cfd session set <session-id> --permission-prompts allow`; `always` on a connector's `aether_decide_approval` | Every later request it can answer, of the session and of every [subsession](teams.md#subsessions) under it, replacing their own choices except one the server ended ([below](#when-the-chooser-can-no-longer-steer)) |
| **Always allow in all my sessions** | A permission card of a session you launched and own, or **Always allow tool requests** in **Settings → Launch**; only the dashboard | Your setting, defaulting to allow for new sessions on your own or a shared account, is the fallback for an Enhanced session when you launched and own it and every session above it, and no nearer choice decides. It follows the launcher after account fallback. An explicit Ask is stored. A card answer can also turn that session itself on, which outlives your setting |
| **Permission prompts**: **Ask me** or **Always allow** | **New session** in every mode; `cfd session "<task>" --agent <name> --mode enhanced --permission-prompts ask\|allow`; `permission_prompts` on a connector's `aether_launch_session` | A launch choice is recorded for the new session. Ask leaves eligible ACP tool requests for a person in Enhanced and ACP Background sessions, including subsessions. Native bypass stays in place. Untouched, the session follows your setting; an explicit pick is its own choice |

On the **Needs you** page, a permission request with one allow once and one
reject once option, each with an id no other option has, is answered on the
card: one to run a command whose title the card shows with the agent's own
two answers (such as **Allow** and **Reject**), **Review in session** and, on
a running Enhanced session, the Always allow choices; any other with
**Review** and **Deny**. Any other permission request, or one while another
member holds control, is answered in the session. A `sudo` request offers
**Approve** and **Deny**. The answers are numbered rows: on the request the
keys act on, a digit picks one.

A connector needs its `control` scope for `always` and for
`permission_prompts: allow`, reads a request too long for its list with
`aether_read_request`, and cannot turn Always allow off or change your
setting ([Writes](connectors.md#writes)).

It never answers:

- a Default session's `sudo` request
  ([Sudo in a Default session](security.md#sudo-in-a-default-session));
- approving a plan, or any other change of the agent's mode;
- a question, with or without a form, or a request to open a link;
- a request missing a tool id or a known tool kind, a Pi extension question,
  or a request without exactly one allow once option with a unique, nonblank id;
- Cloudfield's own approvals, such as the [assistant](assistant.md)'s cards:
  Always allow is not the assistant's
  [Auto-approval](assistant.md#auto-approval).

Any prompts a Standard agent raises appear in its terminal, where Cloudfield
cannot answer. [Background](#background-sessions) can ask through ACP;
non-ACP Background has no Cloudfield tool approval layer. Ask cannot make
either mode raise native prompts. Attached subsessions can inherit a Standard
session's choice. If the agent supports switching to Enhanced, the choice
also applies after the switch. `cfd session set <session-id> --permission-prompts ask|allow|follow`
changes future ACP answers in a running Enhanced session only, not its native
launch flags.

Who may turn it on, and its limits:

- A session's choice: a card answer or a turn-on needs permission to steer
  it ([Who can see and act on a session](security.md#who-can-see-and-act-on-a-session))
  and nobody else holding its control, a launch only permission to launch;
  turning it off needs only permission to steer. Your setting needs
  permission to launch, changes only from the dashboard, and covers only
  sessions you launched and still own, not one handed to you.
- Whichever choice decides answers a request only while its member may still
  steer the session and nobody else holds its control; otherwise the request
  waits for a person.
- An agent cannot turn it on with the session's own credentials: its tools,
  MCP tools, hooks and `cloudfield-internal` reach none of these calls, a
  subsession it starts cannot be given a choice of its own, and the
  assistant is refused. An agent that finds your CLI login or connector
  token can ([Always allow](security.md#always-allow)).
- A subsession follows the nearest choice above it, and nothing its agent
  does gives it more. A person who may steer a subsession can still choose
  for it alone.

#### When the chooser can no longer steer

A member who can no longer steer a session, through a lower role, a revoked
workspace grant, a new workspace owner,
`cfd workspace settings --message-others admins-only`,
`cfd protect <session-id>`, their removal or a merge of members,
loses the choice of theirs that decides for it there for good, in any mode
and on a closed session too
([Always allow](local-gateway.md#always-allow) lists when the server
checks). A choice the session's own choice hides is judged only once it
decides, so a right lost and given back meanwhile does not end it.

- The server sets the session's own choice to off and notes "Always allow
  was turned off: *member* may no longer steer this session" on its
  timeline. Only a running Enhanced session's **Details → Permission
  prompts** says so too, with **Turn on** for someone who may steer it while
  nobody else holds its control.
- Getting the right back does not turn it on again. Only turning the running
  Enhanced session on does, by someone who may answer its requests: **Turn
  on**, `cfd session set <session-id> --permission-prompts allow`, or
  an answer with Always allow.
- `--permission-prompts ask` changes nothing there and `follow` is refused,
  and neither your setting nor a choice turned on for a session above it
  covers it.

A session's own on lasts until someone turns it off, the server ends it, or
the session is closed, after which a session brought back with **Resume** follows a parent's
choice or your setting if one covers it; an ask survives closing, but not a
turn-on of your setting while the session runs (above). Your setting lasts until you
turn it off. Both are kept on the server, so they survive a server restart;
a request you were shown before the restart waits for you. A handoff turns
it off for the session and for the subsessions that stay with the old owner.
Turning it off stops the next request; one already answered stays answered.

It is recorded:

- The session's history shows each request it answered as "Allowed
  automatically".
- Each automatic answer is a note on the session's timeline saying it was
  on by default or naming who turned it on, with the request's title as the agent sent it ("Permission
  requested" when it sent none); one whose note cannot be written is not
  given. Each change of the session's own choice, with who made it and,
  after launch, from which client (dashboard, CLI or connector), and each
  choice the server ends are notes too, written after the change is saved:
  a change that reports a failed note took effect, so read the session or
  your setting again. A change stands for the subsession choices it
  removes, and a handoff's own entry for its off. Turning your setting on
  notes each running session it then covers; turning it off, each it
  covered. Read them on the dashboard's **Activity** page or with
  `cfd timeline <session-id>`.
- Every call to change a session's choice or your setting, every launch that
  sets `permission_prompts`, `ask` included, and every answer that turned it
  on are in the [audit history](connectors.md#audit-history) (`cfd
  audit`), unless writing the entry fails: the server logs that and the
  call still succeeds.

To see it and turn it off:

- The right end of the line with the **Chat** and **Trace** tabs shows
  **Auto-allow** for the default and **Always allow on** for an explicit
  choice; on a phone, the end of the tab row. **Details → Permission prompts** says whether
  it is set on this session, inherited from its parent session, taken
  from a member’s setting or on by default. For explicit choices it names who turned it on and when.
- **Turn off in this session** there, or
  `cfd session set <session-id> --permission-prompts ask`, makes the
  session and the subsessions under it ask. Turning your member setting on
  again also clears ordinary Ask choices you made on your running top-level
  sessions. Native flags stay as launched.
  `--permission-prompts follow`, from its owner while nobody else
  holds its control, removes the session's own choice, on or off; the
  dashboard offers it as **Follow my setting** or **Follow its parent
  session** only where it can tell that would stop the session asking.
- The **Always allow tool requests** switch in **Settings → Launch**
  saves Ask when you turn it off. Turning it back on has the same effect
  as choosing **Allow in all my sessions** while it says **On by default**.
  Both extend automatic answers to existing Enhanced sessions and custom
  commands and clear ordinary Ask choices you made on your running
  top-level sessions. Pending requests stay open. A session with an
  explicit **Always allow** choice stays on until you turn it off there
  or the session ends or closes. This includes a choice set by a permission
  card as described in the table above.

## Status

A turn start marks the session **working**. A turn end parks it as waiting, like a
Standard session whose agent reports its turns. The reason tells you how it ended:

| Reason | State | Cause |
| --- | --- | --- |
| `turn ended without a report` | `waiting` | The turn ended normally with no outcome report |
| `agent reported success` | `finished` | The session shows **Finished: review** ([failure-handling.md](failure-handling.md#review)) |
| `needs input: <question>` | `needs-you` | The agent ran `cloudfield-internal report --outcome needs-input` and ended its turn |
| `blocked: <summary>` | `needs-you` | The agent reported an external blocker |
| the summary of a `waiting` report | `waiting-agents`, `waiting-ci` or `waiting-tools` | The agent waits on its own agents, CI or a process |
| the summary of an `answered` report | `answered` | The agent replied with nothing pending. It never needs you |
| `turn cancelled` | `waiting` | You or the agent cancelled the turn |
| `turn interrupted` | `waiting` | The connection that ran the turn ended first, as after a server restart. Send a message to continue |
| `turn ended: <stop reason>` | `needs-you` | Any other ACP stop reason, such as `max_tokens`, or `refusal` when the model provider refused the turn. A Codex turn that ran no tool also ends with `refusal` when its whole reply is exactly one of the provider's refusal messages Cloudfield knows; any other wording counts as an ordinary reply until it is added. Send a message to continue |
| `The model provider refused <n> turns in a row` | `needs-you` | 3 or more prompt turns in a row ended with `refusal`. Mail starts no turn. Start a new conversation or change the model ([below](#a-conversation-the-provider-keeps-refusing)) |
| `enhanced turn failed: <error>` | `failed` | The agent failed the prompt but stayed connected |
| `enhanced session ended: <cause>` | `disconnected` | The adapter exited. **Retry Enhanced** starts it again and clears it |
| `enhanced session failed: <error>` | `disconnected` | The adapter could not start or open the session, or the agent lost its session twice within 5 minutes. `the agent did not answer initialize within <time>` means its program was still starting at the deadline |

### Background work

Claude Code can end a turn while a background subagent, a workflow or a command
started with `run_in_background` keeps running. The Enhanced session stays working
until they finish, and when one finishes and Claude Code starts a follow-up turn
on its own, the Chat view shows it as an autonomous turn. The session reason reads
`working in background: <n> tasks`, or `waiting-agents` or `waiting-tools`
between turns.

- Claude Code runs the main agent's `Agent` calls in the background: the call
  returns at once and its subagent's card follows the task until it reports. A
  reload reads up to 5,000 earlier items to keep the card of a subagent that
  still runs; past that, scroll up to load its launch.
- A workflow reports its progress on the tool call that launched it
  (`tool_call.task.workflow` in
  [`internal/acphost/items.go`](../internal/acphost/items.go)): its name, its
  phases, and one row per agent with its state (`queued`, `running`, `done`,
  `failed` or `skipped`), last tool, token and tool call counts, and previews of
  its prompt, result and error. Every viewer gets it live and after a reload.
  Limits:
  - Only Claude Code reports it. An agent inside a workflow reports its row, not
    its messages or tool calls.
  - A running workflow's call is written at most once a second when an agent
    changes state, and once in 15 seconds when only its tool or token count did.
  - Previews are cut to 240 bytes. Past 100 agents the done and skipped rows are
    left out first, then the failed ones, counted in `omitted`.
  - A call too large for a viewer's frame carries each agent's label and state
    without previews or logs, and the name alone when even that does not fit.
- A shell such as a dev server does not hold the session, because it may never end.
- An autonomous turn Claude Code reports no result for ends once the main
  agent has sent nothing for two minutes, or 15 minutes with a tool call it
  waits on still open. Output of a subagent it waits on counts as the main
  agent's; a background subagent's does not, so a message queued behind the
  turn is delivered while that subagent still runs.
  The delivery cancels nothing, and a session whose subagent sent output
  in the last two minutes is not put to sleep or saved as idle.
- Stop cancels an autonomous turn and parks the session with `turn cancelled`. The
  tasks keep running in Claude Code.
- A task that never ends keeps the session working until you press Stop, as long as
  the agent sends something within three times `--stall-threshold`.
- OpenCode 2 runs every subagent in the background. Cloudfield asks
  `opencode acp` for its child sessions' statuses
  (`_meta["opencode/child-session-updates"]` in `initialize`), so the session
  stays `waiting-agents` until the subagent completes, fails or is interrupted,
  and the turn OpenCode starts on its result shows as an autonomous turn. OpenCode
  reports no result for that turn, so it ends as Claude Code's does (two minutes
  of quiet, or 15 with a tool call still open), or at once when you send a
  message: the message is sent as a new prompt instead of
  queued, and a subagent still running keeps holding the session. A
  subagent's tool calls show in the timeline while the prompt that started it
  runs, as `<subagent title>: <tool>` calls of the main agent; after that they
  are not shown. OpenCode 1 sends no statuses.
- Other agents report no background tasks. Output they send with no prompt open
  is logged under their last turn and changes no state.

## Mail

Messages from other sessions and people ([coordination.md](coordination.md)) reach an
Enhanced session without hooks. When mail arrives and the session has no turn running,
the server sends the agent one prompt telling it to run
`cloudfield-internal inbox` and acknowledge the batch, then one line for each of
the session's own unacknowledged wait wakes, the newest 4, saying when the
server read the target and, once the wake is more than 5 minutes old, to read
it again ([coordination.md](coordination.md#calls-across-a-server-restart)), ending with
`Report when this turn's work is done, then reply as text: aether_report, or /usr/local/bin/aether-internal report where you have no aether_report tool.`
Mail that arrives during a turn waits until the turn ends; the agent is not
told mid-turn. A turn that shows no progress for 10 minutes while mail waits
puts the session under Needs you
([`message-behind-turn`](failure-handling.md#stalled)). Messages that arrive together
share one prompt, and each set of new unread messages starts at most one turn,
even a turn the agent refuses. A session that opens afterwards gets the prompt
again.

### A conversation the provider keeps refusing

A provider that refused a conversation tends to refuse every later turn in
it. After 3 prompt turns in a row that ended with `refusal`, whatever started
them, mail starts no turn in the session and its reason is
`The model provider refused 3 turns in a row`. The count goes up with each
further refused turn, and outlasts a server restart and a close: a session
resumed on the same conversation is still stopped. Mail stays unread, and
each session whose mail is unread at the third refusal gets one message:
`Session <id> could not read your message: the model provider refused its last 3 turns.`
What you type is still sent, as you typed it.

The count starts again, and unread mail wakes the session again, when:

- a turn ends any other way, a failed, cancelled or interrupted one included;
- you start a new conversation, with **Start a new conversation** or
  `cfd session conversation <session-id> new`. Between turns this ends the
  open conversation and starts one in the same sandbox, which gets what
  anyone types meanwhile, with a brief as in
  [A conversation not restored](#a-conversation-not-restored). A sleeping
  session is woken first; one with no sandbox answers with why it has none,
  and needs **Resume** first;
- you change its model, its login or its mode.

### Report reminder

A turn that ends normally (`end_turn`) without an outcome report gets one more
prompt from the server:
`Report your state with aether_report or aether-internal report (answered, waiting, needs-input, blocked, success or failure) before ending the turn.`,
naming only the outcomes the session's role may use. It appears in the Session
view as a message. The turn it starts is never
reminded, so an agent that still does not report parks with
`turn ended without a report`. A subsession's parent then gets the
last message of the reminded turn, not the reminder's.

No reminder follows a turn that was cancelled, interrupted, failed or stopped
on another stop reason, such as `refusal`, or one that background tasks or a
request waiting on you hold. A message you sent during the turn starts the next turn instead. A
session a member controls gets none: the next prompt is theirs. The reminder also
waits on the same admission as a mail prompt: a protected session, a subsession
a member controls, and a paused or switching session get none. Background
sessions get none either: their turn end finishes the session.

The reminder is a prompt, not a hook, so it works the same for every agent.
Claude Code's ACP adapter does forward `_meta.claudeCode.options.settings`,
where a Stop hook could live, but that setting replaces the adapter's own
settings and reaches only Claude Code.

The prompt waits while a session is protected, a member controls a subsession, or the
session is paused or switching modes. Lifting protection, releasing control or
**Resume** offers the mail that arrived meanwhile at once; otherwise the server
retries a waiting prompt at least every 30 seconds.

## Restarts and failures

The agent's ACP server runs under a keeper: a process in the session sandbox,
started from the staged server binary as `acp-keeper` under the name the
sandbox provably has ([coordination.md](coordination.md)), that owns the
adapter's stdin and stdout and serves them on a socket in
`/run/aether-acp/`. The server attaches to the keeper with a token only the
server holds. In a session VM it reaches the keeper's socket through the
VM's helper, so
attaching after a launch, a server restart or a wake starts no process in
the session; in a container, and in a VM booted by a server from before
that, it runs a short-lived `acp-keeper attach` exec, under the name it
picks for the sandbox at that attach; a keeper that survived a server update
keeps the name it started with.
The keeper and that exec run as root, out of the agent's reach; the adapter
runs as the session's user with the session's environment, `PATH` included, as
before ([security](security.md#permission-tiers)).

A server restart or update (`systemctl restart cloudfield-server`,
`cfd server update`, a boot trial or a rollback) leaves the keeper and the
agent running. Terminals started with `cloudfield-internal terminal` run under a
keeper of their own and keep their output, input and exit status through it
([terminal.md](terminal.md#reconnects-and-server-updates)). The next server
process reattaches and adopts the conversation: the turn in flight keeps
streaming, an open permission request or question stays open under the same
id, background tasks and commands the agent's shell tool started keep
running, and nothing is sent to the agent twice. A turn that ended while no
server was attached still ends before what the agent sent after it, such as a
background task's follow-up turn. A message queued behind the
turn is sent again once the server is back, unless it already reached the
agent; one queued for a paused session waits until the session resumes. An
answer, cancel or message sent while the new server is still recovering
sessions waits for recovery, up to 30 seconds, instead of failing with `the
Enhanced agent is not running`. The log records no notice for an adoption.
A stopped server detaches cleanly unless the agent's VM stops answering, as
one the memory brake froze does: the server waits 3 seconds for the keeper
to confirm the detach and 1 second for it to take the ack of the last output
recorded, then lets go as a killed server would
([failure-handling.md](failure-handling.md#recover-from-memory-pressure)).
A VM asleep in memory is not asked: the server lets go of its agent at once,
as a killed server would
([failure-handling.md](failure-handling.md#sessions-in-vms)).
A killed one can, rarely, record twice the agent output it logged in the
instant before it died. A server killed
after it recorded a new turn but before the turn's prompt reached the keeper
ends that turn with **Turn interrupted**: `Cloudfield's server restarted before
this turn's prompt reached the agent. Send it again.`

The server cannot reattach when the keeper or the agent exited, when the agent
wrote more than 32 MiB while no server read it, when the keeper speaks another
protocol version, or when the server stopped before the agent's conversation
opened. An agent counts as exited 5 seconds after its process ends, even if
a command it started still holds its output open. The server then logs **Agent restarted** with the reason, stops the keeper and
the agent, and restores the conversation in a fresh one, as **Resume** after
Close, a failed Close and **Retry Enhanced** always do. A turn cut off that way
ends with a **Turn interrupted** notice, its pending permission requests are
dropped, and the session parks with `turn interrupted`. Queued messages the
agent never got read **Not sent**: send them again. One whose turn had started
when the agent went away, before the agent accepted it, reads **Delivery
uncertain**: the agent may have it, so check the conversation before sending
it again. Background tasks end with the old adapter,
including commands the agent's own shell tool left running, and the log notes
**Background work interrupted**. Commands in a terminal started with
`cloudfield-internal terminal` keep running, and the terminal stays usable
([terminal.md](terminal.md#reconnects-and-server-updates)). A conversation that
cannot be restored waits for you
([below](#a-conversation-not-restored)). When another process attaches to the keeper, which only a
second server on the same data directory or root in the container can do, the
server logs **Agent connection taken over** and restores the conversation the
same way. A sandbox that does not answer the reattach within 1 minute is not
such a case: the keeper and the agent keep running, the session reads
**Enhanced agent failed** with the error, and **Retry Enhanced** reattaches
once the sandbox answers.

A session sandbox keeps the server binary it was created with. A session
whose container a server without keepers created runs its adapter without
one, and every restart restores its conversation as above until the container
is recreated. **Retry Enhanced**, Pause and resume reuse the container; a
new session, a resume of an ended session, or an account switch at a usage
limit, gets a new container with a keeper. When a new keeper fails to start and Cloudfield cannot
stop it, the session fails with **Enhanced agent failed** and `the keeper that
failed to start could not be stopped`, instead of running the adapter without
a keeper beside one the keeper may have started. A keeper whose start ran out
of its 1 minute, as in a sandbox short of CPU, is not a container without
keepers either: the session fails with **Enhanced agent failed** and the
start's error, and **Retry Enhanced** starts the agent under a keeper. Rolling the server back to a build without keepers
stops each keeper with its agent and restores the conversation as above.

Restoration depends on the agent's own saved conversation and login. Check the
checkout before you retry interrupted work.

Claude's adapter keeps running when its Claude Code process dies, but drops the
conversation and answers every later prompt with `Session not found`. Cloudfield shows
that prompt's **Prompt failed** notice, then **Agent conversation lost**, and
restores the conversation in a fresh adapter as above. Send the failed message
again. If the agent loses the conversation again within 5 minutes, Cloudfield stops the
adapter and the session parks with
`enhanced session failed: the agent lost its conversation again within 5 minutes: ...`.

When a signal kills the agent but its sandbox stays up, Cloudfield starts
it again and restores the conversation. **Agent killed** names the signal.
**Agent exited** gives the exit code when no signal was reported. A code
from 129 to 191 can stand for a signal, so it also triggers the restart.
Cloudfield shows [what it could establish](failure-handling.md#why-a-session-stopped)
separately from the connection error. The interrupted turn's commands and
background tasks are gone. Check what ran before sending the message again.
A second such exit within 5 minutes of a restart or a lost conversation
leaves the session **Disconnected**. A Background session is not restarted.

Two cases park the session instead, and it still records its conversation:

- The host's available memory is under the floor every launch keeps free
  ([failure-handling.md](failure-handling.md#recover-from-memory-pressure)):
  `...; the host has <n> GiB of memory available, under the <n> GiB every
  launch keeps free, so Cloudfield did not restart it`. **Retry Enhanced**
  restores the conversation once memory is free.
- The restarted agent cannot restore the conversation:
  [A conversation not restored](#a-conversation-not-restored).

### A conversation not restored

Every time Cloudfield starts a session's agent again, it reopens the
conversation the session records and starts another in its place only in
the cases at the end of this section:
after a restart above, a server restart, a wake, a resume of a paused
session, a resume of an ended session, a
move to another account and a switch to Enhanced.
A switch to Enhanced that the agent refuses fails with the agent's error and
the session stays Standard
([Switching a running agent](#switching-a-running-agent)). In every other
case, when the agent refuses to restore it, the sandbox stays up with no
conversation open, nothing is sent to the agent, and the session parks with
the agent's own error:

```text
enhanced session failed: open the agent conversation: restore conversation <id>: <the agent's error>
```

The Chat view shows **Conversation not restored** with that error and two
buttons, Needs you lists the session, and `run.get` carries the error as
`conversation_error`:

- **Retry** asks the agent to restore the same conversation again. Only the
  conversation opens; the sandbox stays as it is. A refusal shows the
  agent's new error. After a new conversation that failed to open, the
  session records none, so **Retry** starts a new one too.
- **Start a new conversation** asks first, since the earlier conversation
  cannot be restored after it. Cloudfield forgets the earlier conversation,
  writes its id to the session's timeline (`started a new conversation; the
  earlier one was <id>`) and starts a new one in the same sandbox. Its first
  prompt carries a brief, not shown in the Chat view: the task as work
  already given, the last report, the newest 10 messages people sent the
  agent, the branch and its last published commit. After a switch without
  context it includes only work since the switch. The brief asks for
  nothing and says what it cut. It leaves out the task and each message
  whose turn ended with `refusal`, and says so, as the Chat view does where
  the new conversation starts:
  `1 earlier message is not carried into this conversation because the model provider refused it.`
  or `2 earlier messages are not carried into this conversation because the model provider refused them.`
  The task, and prompts in a log from before Cloudfield recorded which message
  each was, are known by their text: every message with the text of a refused
  one is left out and counted. The line is then
  `1 earlier message is not carried into this conversation. The model provider refused a message with the same words.`
  or `2 earlier messages are not carried into this conversation. The model provider refused a message with the same words.`
  If the session's log cannot be read, nothing is left out.
  The earlier conversation stays above it in the Chat view. The task is never sent again, also when the
  agent ran it in Standard before a switch to Enhanced.

From a terminal, `cfd resume <session-id>` and `cfd sessions <session-id>`
print the error. Both commands follow it in `cfd resume` for a member who may
steer the session and in `cfd sessions` for its owner, under Needs you.
`cfd message` prints them under `held until a conversation opens`:

```sh
cfd session conversation <session-id> retry
cfd session conversation <session-id> new
```

On a paused session, a refused `cfd session conversation` names
`cfd resume <session-id>` in their place: both are refused until the session
is un-paused.

Both call `run.conversation`
([local-gateway.md](local-gateway.md#enhanced-session-methods)), which needs the
permission to steer the session. Each prints which conversation opened:
`restored its conversation` or `started a new conversation`. No connector
may call it, and the assistant cannot, so the choice is always a person's.

`conversation_error` also carries why a Standard session's agent is not
running, with `conversation_resumable` true when **Resume** can bring its
conversation back ([When the agent exits](terminal.md#when-the-agent-exits)).

A message sent while no conversation is open is answered as `sent` with
`agent_delivery: "queued"` and `awaits_conversation`: no turn runs, and it
reaches the agent, in the order sent, once one opens. A move to another
account keeps it for the conversation the move restores, and a server
restart keeps it waiting. If the session closes, stops or switches to
Standard first, the message reads **Not sent**: send it again. Protecting the
session cancels it at once, unless you may steer the protected session: an
admin, or its owner with the collaborator role. The chat marks it **Waits for
a conversation**,
and **Take back** on your own waiting message withdraws it and puts its text
back in the message box. The session does not fall asleep while it waits.

A new conversation starts with nobody's choice only when restoring is
impossible by design or the earlier one held nothing, and the session's
timeline says which:

- The agent's ACP server declared neither `session/resume` nor
  `session/load` when it started: `started a new conversation: the agent
  restores none, ...`. The log also shows **Started a new agent
  conversation**.
- The session had a turn but recorded no conversation:
  `started a new conversation: the session recorded none to restore`.
- The conversation never had a message, and the agent refused to restore
  it after a wake, a restart of the agent or the server, or **Retry**:
  `started a new conversation: <id> never had a message, and the agent did
  not restore it`. Claude Code stores a conversation only with its first
  prompt, so it refuses every one that never had a message. Cloudfield
  counts a conversation as never having had a message only when its
  Enhanced host started it, the agent's terminal never held it (a switch to
  Standard ends that) and the session's log records no turn since it
  started; the log records a turn before the prompt is sent.

The first two get the brief, and so does the third when the session had a
turn before it. A Background session has nobody to
choose, so a failed restore ends it as failed with the agent's error.

Claude Code can keep using an old Anthropic Console profile after the
sign-in changes, even across sleep. If a turn fails with `Credentials file
not found` for that profile or Claude asks you to re-authenticate it,
Cloudfield handles it like `Authentication required`. The original error
stays in Chat. A missing profile alone does not mark the account signed out.

On `Authentication required`, Cloudfield shows
**Sign-in refused**, or **Agent signed out** when the login file cannot sign
the agent in, restarts the adapter in the same container so it reads the
account's login again, and restores the conversation. Agent mail is offered
again by itself. A session whose agent reported an outcome that is still
waiting for its turn to end is not restarted. The session parks with the
agent's error followed by what to do, one of:

```text
enhanced turn failed: ... Authentication required ...; Ada's Claude Code login is signed out. Sign in, then send the message again: dashboard Agents page, or cloudfield agent login claude
enhanced turn failed: ... Authentication required ...; Cloudfield restarted the agent to reread Ada's login: send it again. Refused again? Sign in: dashboard Agents page, or cloudfield agent login claude
enhanced turn failed: ... Authentication required ...; a restart did not help. Start a new session, or if Ada's Claude Code login is signed out, sign in: dashboard Agents page, or cloudfield agent login claude
```

The first is a login file that cannot sign the agent in; the notice quotes
what it lacks. The second is a refusal the file does not explain, which a
restart fixes when only the agent's copy of the login was stale. The third is
a second refusal within 5 minutes: either this sandbox's copy of the login
is stale, which a new session's sandbox does not share, or the login is
signed out. The owner named is the owner of the account the session runs on.
A refusal after the login file changed restarts the agent once more inside
those 5 minutes, so a message sent after signing in reaches an agent that has
read the new login. A session Cloudfield does not restart the agent of (a
Background one, or one whose agent reported an outcome) ends its reason with
`<owner>'s <agent> login may be signed out. Sign in: ...`, and so does a
session whose agent refuses to open its conversation. See
[harnesses.md](harnesses.md#when-a-login-is-signed-out) for where else a
signed-out login shows.

Each time it starts or restarts an adapter, Cloudfield checks that your home
still belongs to the session's user with owner `rwx`. A root command in any of
your sessions can change that and lock every agent on the home out of its login
and its `~/.local/bin`. Cloudfield gives the home back and shows **Home
restored** with the owner and mode it found
([security.md](security.md#permission-tiers)). An agent that stays
connected and is never refused gets no restore, so its tools keep failing:
run `sudo chown "$(id -u):$(id -g)" "$HOME" && sudo chmod u+rwx "$HOME"` in
that session's **Terminal** tab, which runs as the session's user; a Default
session's `sudo` waits for your approval. If restoring fails, the session parks
with
`enhanced session failed: the agent cannot read its home: ...`, naming the
home, its owner and mode, and the error.

If the adapter fails to start or exits, the container and login shell stay
available. The log shows the real error and the end of the adapter's stderr, and
the session parks:

```text
enhanced session failed: open the agent conversation: acphost: session/new: {"code":-32000,"message":"Authentication required"}; Ada's Claude Code login may be signed out. Sign in: dashboard Agents page, or cloudfield agent login claude
enhanced session ended: the agent's ACP server exited with code 1; stderr: ...
```

Fix the cause (for a login, run the agent's login command in the Terminal panel).
Then choose **Retry Enhanced** in the Chat view, or pause and resume the session,
to start a fresh ACP server. **Open in Standard** switches the session when the agent
can switch and has reported a conversation, which it does on its first turn.
Otherwise, as after a failed start, it starts a new Standard session with the
same task and closes this one without merging, after asking.

A turn that fails on the account's usage limit does not park with
`enhanced turn failed:`. The session moves to another account
([usage fallback](teams.md#usage-fallback)): its container is replaced by one on
the new account, the log gets a **Continued on `<B>`'s account** notice, and the
session is prompted to continue. The session must be restorable there, or the session
parks with `enhanced session failed: <error>`. With no account to move to, the session
parks with a `Usage limit reached on <A>'s account; ...` reason that says why
([Usage limit mid-session](failure-handling.md#usage-limit-mid-session)).

## Switch to a different agent

In your running Enhanced session, choose **More → Switch agent…**. Select
another agent set up for Enhanced mode. If someone holds control, switch
from that tab or take control first.

Leave **Carry over context** off for a fresh conversation. Turn it on to
send the new agent a brief with its first prompt: the original task, last
report, up to 10 recent messages people sent, branch and last published
commit. Each text is limited to 2,000 characters. The brief marks these as
background, not requests. It leaves out [unwound messages](#unwind-to-an-earlier-message),
system prompts, tool history, attachments and the old agent's replies. The new agent gets
its own instructions and the usual workspace context either way.

Choose **Switch agent**. This stops the current turn. The session keeps
its sandbox, branch, uncommitted edits, shell tabs and Chat history. The
new agent starts with its default model and effort. Send it your next
request. Switching back starts another conversation, not the old one.
If the new agent fails to open, Cloudfield shows the error and tries to
reopen the previous conversation. An interrupted turn does not restart.

Only the owner can switch, in a session using their own home and default
login. A switch cannot change mounts. For a named or shared login, an
Isolated, scoped or confined sandbox, or a subsession, start a new session.
In a [session VM](harnesses.md#agents-in-session-vms), agents that need a
private database mount also require a new session. If the new agent needs a
server variable the sandbox started without, stay in Enhanced mode: the
terminal cannot inherit it. [Insights](insights.md#cost) groups the session's
usage under the last agent.
In Standard mode you can [run another CLI in the terminal](terminal.md#when-the-agent-exits).

## Switching a running agent

A running Standard or Enhanced session can move to the other mode in the same
container, keeping the agent's conversation:

```sh
cfd session switch <session-id> --mode enhanced
cfd session switch <session-id> --mode standard
```

In the dashboard, **More → Switch to Enhanced…** (or **Switch to Standard…**)
does the same after a confirmation. It needs permission to steer the session. While
someone controls the session only that session can switch, so the CLI switches only
a session nobody controls.

Only Claude Code and oh-my-pi can switch. Any other agent, and any agent whose
command a definition overrides, is refused:

```text
scheduler: this agent cannot move a running session between Standard and Enhanced: codex
```

A Background session cannot switch:

```text
scheduler: invalid session state transition: a background session cannot switch modes
```

A Standard session must have reported its session, which happens on its first turn,
or the switch is refused with `the agent has not reported its session yet; it does
on its first turn`. Switching to Enhanced needs the adapter installed, or it is
refused with `the agent's ACP server is not installed; install it with Enhanced
selected on the Agents page`. The dashboard menu says why it cannot switch:
**Enhanced adapter not installed · Set up**, or **Available after the agent's first
turn**.

The container, checkout, shell tabs, control lease and conversation carry over. A
turn in progress is interrupted, pending permission requests are dropped, the
login shell is replaced, and turns taken in Standard mode are not in the Session
timeline. A `Switched to Standard` or `Switched from Standard` notice marks the
gap. Anything the agent started that outlives it, such as a dev server, keeps
running.

A failed switch puts the previous mode back and shows the real error, for example:

```text
switch to Standard: the agent's terminal exited with code 1 as it started; the Terminal tab shows its output
```

While the switch runs, messages are refused and read `not_sent`. Pause, Close and
Kill wait for it, for about two minutes at most.

## Background sessions

A Background session of `codex`, `omp`, `opencode`, `copilot`, `gemini` or `cursor`
uses the agent's ACP server when it is installed. Every other agent, and these
six without the server, use the agent's headless command line. Claude Code keeps
`claude -p`.

The Chat view of such a session has no composer while it is open
("Background sessions take no input."). The task is the only prompt. By default, Cloudfield gives an
eligible ACP tool request a single `allow_once` on both your own and shared
accounts. It refuses other permission requests and never chooses a persistent
allow option. With **Ask me**, ACP tool requests wait in **Needs you**.
Answer once there or with `cfd answer <session-id> <request-id> <option-id>`.
Background cannot turn on Always allow from an answer. A non-ACP Background
session has no Cloudfield tool approval layer, so Ask changes nothing there.
Questions and link requests keep their own controls.

When the turn ends, the session finishes like any Background session: commit, publish and
`completed` or `failed`, with the reason `agent exited; results committed` or
`agent exited 1: <cause>`. Mail does not wake a Background session. A server
restart mid-turn resumes the session and prompts the agent to continue.
**Resume** reopens an ended one as a Standard session
([Resuming an ended session](failure-handling.md#resuming-an-ended-session)).
A Background session is never released for going unused
([Idle release](failure-handling.md#idle-release)).

## Instructions and the session log

Every session gets the [agent instructions](coordination.md#agent-instructions) and the
[team memory brief](harnesses.md#agent-instructions-and-the-team-memory-brief).
Claude Code takes them as a system prompt. Other agents get them with the task, or
after the first message when there is no task, so compaction can drop them; the
[report reminder](#report-reminder) repeats the reporting rule when it matters.
The session's timeline records `session instructions: system prompt` or
`session instructions: first message` when the session opens.

The conversation is stored at `<data-dir>/transcripts/<run_id>.items.jsonl` with
no size or age limit, and is deleted with the session. Anything an agent or tool
prints, a secret included, can be in it
([privacy.md](privacy.md#remote-development-data)).

## Limits

- Enhanced mode does not isolate the agent from its tools. They share one
  sandbox. In a VM the kernel ends the session's other processes before the
  agent when memory runs out; in a container a build that runs out of memory
  can end the agent
  ([What happens when](failure-handling.md#what-happens-when)).
- Codex subagents do not nest in the timeline yet: a spawn shows as a
  `spawnAgent` tool call holding its prompt, the subagent's own work is not
  shown, and its permission requests are the session's (#1900).
- Codex's async questions, which it asks without pausing its turn, are
  dismissed: the session shows a notice that says so and quotes them, and
  you can answer one by sending your answer as a message (#1928). Its
  ordinary questions still wait for you. When the session cannot append to
  its item log (a full disk or a closed log), the server logs an error naming
  the questions, and the session gets the warning `Codex dismissed questions
  that could not be recorded for you to see: <error>`, without the log's
  path. The warning is recorded separately from the session's reason: the
  `warning` field of the session's `run.status` events and of every session
  the server returns. It shows from
  the turn's end or the next change in its background work, not the moment
  it happens, and stays beside whatever reason the session shows, a
  question or outcome the agent reported included, until a message you sent
  after it was shown starts a turn or an autonomous turn starts. A message
  you sent before it was shown, such as a follow-up queued behind the turn
  that raised it, keeps it and shows it through its own turn, as does a turn
  the server starts, such as the [report reminder](#report-reminder) or a
  wake for mail.
  The dashboard shows it on a line of its own, with a warning icon in the
  warning colour, under the session's header, under the state in the
  sidebar row's hover box and under **Last reason** in Details;
  `attention.list` shows it after the reason, past a dash;
  `cfd sessions <session-id>` prints it on a `warning` line, `cfd wait`
  under the status line, and both as `warning` with `--json`;
  `cfd timeline` and `cfd changes` add it to the status change as
  `warning: <text>`, and `aether_changes` as the change's
  `status.warning`. It shows only in the server log for a dismissal while the
  session is idle, with no turn or background work to report, and in a
  [Background session](#background-sessions) once its turn ends, since that
  ends the session. The server keeps it in memory only: a server restart
  drops it.
- Only Claude Code and OpenCode 2 report background work, and OpenCode 2
  only its subagents ([Background work](#background-work)).
- Antigravity has no Enhanced mode.
- An interrupted turn is not resumed on its own. Send a message to continue.
  After [the session's VM died](failure-handling.md#a-vm-that-dies),
  Cloudfield sends the agent one that says so.
- A mode switch discards the turn in progress.

Next: [Teams](teams.md).
