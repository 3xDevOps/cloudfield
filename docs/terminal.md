# Terminals

Cloudfield shows three kinds of terminal in the dashboard. A session is one
agent working on one task in its own sandbox; other terms are in the
[glossary](README.md#concepts).

| Terminal | What it is |
| --- | --- |
| **Environment** | Your own persistent shell on the server, with your home mounted at `$HOME` ([environments.md](environments.md)) |
| A session's **Terminal** view | The agent's own terminal in a Standard session |
| Session shells | Extra shells in a session's sandbox |

You can also reach a session over SSH from your own editor.

## Open your environment

On your computer, open the main tab.

```sh
cloudfield terminal
```

To open another tab, run `cloudfield terminal --tab t2` in a second
terminal on your computer. Check the environment with
`cloudfield terminal status`.

In the dashboard, select **Environment** in the header (under **More
navigation** on a narrow screen), or press `g` then `e`. The first open reads
**Starting your environment** until the shell attaches, and shows the
server's error if the start fails. **Add terminal tab** (`+`) opens another tab,
up to six. Closing a tab only detaches it. A shell that exits closes its tab.
When the `main` shell exits, the environment stops, and opening it starts the
same sandbox again. Each open replays the tab's scrollback and the terminal
modes its program turned on, such as mouse reporting, so a full-screen program
keeps working. A new shell keeps the scrollback but starts with those modes off
and on the normal screen. In new environments the default shell turns off
mouse reporting when the prompt returns, even if a program was killed.
If moving the mouse still prints text in an older environment or with a
custom prompt, run `reset`.

To stop the environment and every tab process, select **Stop…** in the page's
toolbar or run `cloudfield terminal stop` on your computer.

Your home,
saved image and unsaved changes remain. Saving, resetting and installing tools
are in [environments.md](environments.md).

### Run one command

`cfd terminal exec` runs one command in your environment without opening a
tab. Use it from a script or a coding agent on your machine:

```sh
cfd terminal exec claude --version
cfd terminal exec 'echo "$HOME"; uname -sm'
```

The arguments are joined with spaces and run by a login shell in your home, so
`$HOME` and `PATH` match a tab. Quote the command so your local shell does not
expand it. A stopped environment is started. The command has no terminal and no
input. When it ends, its output is written to yours and `cfd` exits with its
exit code. If `cfd` itself fails it exits 1 and prints `cloudfield: <error>`.

Two limits apply. Passing either fails the call and returns none of the
output:

| Limit | Error |
| --- | --- |
| 10 minutes. The command and its subsessions are killed. | `cloudfield: rpc error -32603: terminal exec: the command passed the 10m0s time limit` |
| 1 MiB of stdout and stderr together. The command may keep running. Redirect long output to a file. | `cloudfield: rpc error -32603: terminal exec: exec output: output passed the 1048576 byte limit` |

Output is returned as text. Bytes that are not valid UTF-8 arrive as U+FFFD.
Interrupting `cfd` does not stop the command.

## Session control

Open a session from the sidebar, the board or the palette and pick **Terminal** in
the Main view tab at the top of the chat card (`[` and `]` cycle Terminal and Chat). A Standard session
opens on it. The **Chat** view lists messages, notes and tool calls, and while
the agent works it shows what the agent is doing with **Open terminal**.

An [Enhanced session](enhanced-sessions.md) has no agent terminal. Its Terminal
switch, at the right of the header, opens a panel beside Chat that says
**No agent terminal** and offers run shells. In your own terminal,
`cfd logs <session-id> --follow` prints its conversation as it is
written ([Scrollback and history](#scrollback-and-history)).

```mermaid
flowchart LR
    watch["Watching (mirror)"] -->|"Take control"| ctl["You control"]
    ctl -->|"Release"| watch
    other["Someone else controls"] -->|"Request control"| ask["They accept, deny, or 10 s pass"]
    ask --> ctl
```

Only one client controls a session's agent terminal at a time. You need permission
to steer the session ([roles](teams.md#roles)) to take it. Viewing a session, or owning
it, does not give you input.

- On a desktop, the owner's terminal takes control automatically when the
  Terminal view first opens. Opening on Session or Changes keeps it a mirror.
  If another client holds control then, the terminal watches and asks
  again once nobody controls the session.
- Phones and other members start as read-only mirrors. Tap or click **Take control**
  to type, and **Release** to go back to watching.
- In **Chat**, clicking or tapping the message box or starting to type takes
  control if nobody has it. Tabbing to the box doesn't ask for control.
  If another person controls the session, you can still send a suggestion
  without asking them to give up control.
- A second tab of your own is a different client, not a second writer. The
  toolbar reads **Your other tab controls**; its tooltip says since when.
- `cfd attach <session>` asks for control. `cfd attach --read-only <session>`
  only watches.

When someone else controls the session, including your other tab, the button
reads **Request control**. Click or tap it: the button becomes **Cancel** and
your line reads **Asking Alice for control**. For three seconds Alice's line
reads **<your name> asks for control** over a red fill, and her **Release** is
disabled; then she gets a dialog naming you. **Deny** keeps control and
**Accept** hands it over. With no answer, control transfers after seven more
seconds, while your line counts down (**Alice has 6s to answer**).
**Cancel** or Escape withdraws the request in either phase, and so does
leaving the session. A denial reads **Your
request for control was denied.**

![The holder's takeover dialog, which focuses Deny](media/terminal-takeover-dialog.webp)

If a controller disconnects, its lease is held for 15 seconds. Only the same
tab can reclaim it in that time. After that, anyone with permission can take it.

The session owner or an admin can turn on protection. It immediately removes the
current controller and cancels every message of another member that the agent
has not taken yet, wherever it waits: for the member in control, behind the
running turn, or for the session's sandbox, agent or conversation. Each reads
**Cancelled**, with why, as soon as protection is on; a message the agent
already took reads **Sent**. Messages already waiting from someone who may
steer the protected session, an admin or its owner with the collaborator role,
stay waiting. They reach the agent unless their sender can no longer steer it
when the agent takes them. While protected, only an admin or the owner with
the collaborator role can send the session a new message.

While you control a [subsession](teams.md#subsessions), mail from its parent waits
and shows as `held`; it is delivered when you **Release** or leave the session
page, or when the lease lapses 15 seconds after the tab is killed. See
[coordination.md](coordination.md#subsessions).

Mail wakes an idle Standard Copilot, Gemini or Cursor session with one line
the server types into its terminal. While you are connected in control, the
line is held for 45 seconds and shown to you first, once the agent has
stopped printing: **Unread agent mail** under **Details → Needs you**, an
**Agent mail** row in Chat and **Agent mail** in the header. **Type it
now** types it at once. It is refused, with the reason, while the agent
keeps printing or you have typed in the terminal and not pressed Enter
since, so your unsent text is not sent with it. **Dismiss** ends the
notice; the agent still finds the mail the next time it reads its inbox.
Otherwise the line is typed when the 45 seconds end, you have not typed in the
terminal for 10 seconds, and you pressed Enter after the last thing you
typed there. A subsession's mail gets no notice and waits as above
([harnesses.md](harnesses.md#typed-wake)).

### The Terminal toolbar

The toolbar shows who controls the agent terminal (**You control**, **Alice
controls**, **Nobody controls**), with the controller's avatar ringed twice,
and **Take control**, **Request control** or **Release**. In a session's side
panel the toolbar is the panel's header. A name
marked **(last known)** is stale. The connection word (**Connecting**,
**Reconnecting**, **Offline**) shows while the attach is down. A session whose
end is under way reads **Closing / read-only**, and a finished one **Sandbox
removed / read-only**. An open session with no sandbox reads **No
sandbox**, or **Sandbox starting** while one is built, alone: no
controller and no control button. Above the terminal, a session with no
sandbox shows the row **No sandbox since <time>** with **Resume**, which
starts a new one on its branch; a key typed in the terminal starts one too,
unless the session is paused or its last start failed. If the
server [kept the checkout](failure-handling.md#a-kept-checkout), choose
**Resume** in the session header. It starts a new sandbox with that checkout
instead of a fresh copy of the branch. Without permission to steer, the
line under the toolbar reads **You can watch this session but not type in it.**

**Find**, **Copy selection**, **Paste**, **Upload image** and the text size
sit on the toolbar; a narrow toolbar moves them into **Terminal tools**,
**Find** last. That menu has all of them: **Find**, **Smaller
text**, **Larger text**, **Reset text size** (on a phone, **Fit to width** in
its place), **Copy selection**, **Copy screen**, **Paste** and **Upload
image…**. Sessions add **Captures…**. Find floats over the top of the output
and never resizes the terminal. While you read older output, **Back to live**
(`End`) returns to the live screen. **Copy screen** copies the visible rows, which
is how to copy on a touch screen. It, and any copy while reading older output,
gives one line per terminal line: wrapped rows are joined and trailing padding
is trimmed.

During agent sign-in, resize the Environment terminal by dragging its visible
top grip or using its expand/shrink button. It stops at the height available
to it.

### Messages and notes

Talk to the agent in the **Chat** view's composer. Press **Enter** or
**Send**, and **Shift+Enter** for a newline. **Attach files** (**+**) adds up to
eight files per message. Drop files over the conversation or composer to
attach them.

**People watching can see your draft** before you send it, including text
already in the message box when they join. Only people watching this session
can preview it. Don't put secrets in the box. Previews exclude attachments,
`/btw` side questions, drafts over 64 KiB and text typed directly into the
terminal. They don't enter the conversation history or go to the agent.

Up to three drafts appear above the box beside their authors' avatars. Each
shows up to three lines around the latest edit. A light sweeps across the
text while the author types. Click a preview to read the whole draft, then
click again to collapse it. Open the group of avatars to read more drafts.
**Hide** moves a preview into that group just for you. Use **Show** in the
group to pin any draft above the box. If three are pinned, the last moves
into the group. If someone writes in two tabs, their latest edit takes
precedence. Sending or clearing a draft removes its preview.

- A message from the current controller reaches the agent's terminal at once
  (**Sends to the agent's terminal.**), also while the controller's dashboard
  reconnects, as it does when the message wakes a sleeping session. The owner
  of an uncontrolled session takes the lease first, then sends. A message you
  send without the lease, from the assistant, `cfd message` or a connector,
  also arrives at once while you are the controller, reconnecting or not.
- A message from anyone else waits 45 seconds. In Chat, a border in the
  sender's color counts down on other people's messages. If nobody controls
  the session, or you control it on another device, click **Take control to
  decide** under the message. An active tab on another device gets a request
  to hand over control. Once you have control, you can **Approve** or
  **Deny** it right away, even if you sent it yourself. The same choices
  appear in **Details → Needs you**. Taking control alone doesn't send the
  message. Without a decision, it goes to the agent when the countdown ends.
  Either way it joins an Enhanced agent's running turn
  ([The composer](enhanced-sessions.md#the-composer)).
- The row ends as **Sent**, **Not sent**, **Delivery uncertain**, **Denied** or
  **Cancelled**. **Sent** means the terminal accepted the write, not that the
  agent read it.
- An **Agent mail** row is not a person's message and is drawn as an event,
  not a bubble: it is the notice of a [typed wake](harnesses.md#typed-wake)
  held for the member in control, who gets **Dismiss** and **Type it now**
  under it. It says what the server will type only while it waits. A
  dismissed one ends as **Dismissed**.
- If the agent has turned on bracketed paste, the message arrives as one paste
  and Enter follows 200 ms later, so a multi-line message is sent whole and
  once. Otherwise it is typed as written, then Enter.
- While the agent reports an open question or permission request in its
  terminal (**Question: answer in the terminal** or **Permission: answer in
  the terminal** under **Needs you**), a message is **Not sent**: typed
  there, it would become the answer. The row, the composer,
  `cfd message` and the Slack bot give the reason, `agent prompt was
  not sent: the agent is waiting for an answer in its terminal; answer it
  there, then send the message again`. The server checks this again right
  before it types the message. A message refused as you send it stays
  in the composer as your draft. One that waited for the controller or for
  the agent to run is refused when it would be typed, and its text stays only
  in its row. If
  Claude Code's report of an answer is lost, its terminal shows no question
  and messages stay refused until its main agent finishes a turn: type the
  message into the terminal to start one. A turn you interrupt, or one that
  ends as `working in background`, does not end the request.
  A prompt the agent does not report still gets the message typed into it:
  Claude Code's permission prompts, and every prompt of an agent without
  [status reporting](harnesses.md#status-reporting).
- Standard Codex that Cloudfield starts on its app-server, a managed Codex
  session, takes the message through that connection instead, as a new turn
  when idle or a steer added to the running turn
  ([Codex](harnesses.md#codex)). **Sent** then means Codex accepted it.
  After the start command, a chat message reaches a managed Codex session
  only through Codex's own connection, to the one main conversation
  Cloudfield can identify there; when it cannot identify exactly one, the
  message is refused. Chat is never typed into the terminal. A subagent's
  thread or a side chat is not a main conversation, and one whose last turn
  failed still is. With two conversations loaded, the message is refused,
  never guessed. The row and
  `cfd message` give the reason, `agent prompt was not sent: Cloudfield
  could not identify one main Codex conversation in this session, because
  Codex has none or more than one loaded; keep one conversation open in the
  terminal, wait a minute after leaving another, then send the message
  again`. A
  message that waited for the agent or the sandbox, or that arrives while
  the connected Codex is still loading its conversation, keeps waiting for up to
  120 seconds from the agent's start, kept across a server restart, then
  is sent through the connection
  or reads **Not sent** with that reason. A send whose reply is lost reads
  **Delivery uncertain**, not **Not sent**. Cloudfield's own wakes and
  report reminders to the session follow the same rule. Codex keeps a
  conversation you started with `/new` and left without sending anything
  loaded for as long as it runs. While it is loaded beside another,
  Cloudfield refuses messages to the session. To clear it, open `/agents`
  in Codex and archive the untitled conversation, or exit Codex and start
  it again in the terminal, then wait a minute.
- **Send to agent** in the **Changes** view sends your diff comments as one such
  message.
- **Annotate** on a retained capture sends your notes on it as one such
  message ([Send notes on a capture](#send-notes-on-a-capture)), on a
  server with the option `assistant-actions` on.
- `cfd message <session-id> "<text>"` (or `-` for stdin) prints the receipt:
  `delivered`, `queued for the member in control` with when it is delivered,
  or the reason it was denied or not sent. `--attach <path>` uploads a file from your computer and
  sends it with the message. Repeat it for up to eight files, images up to
  8 MiB and other files up to 64 MiB; the text is then optional. A Standard
  agent gets each file as a path in the container, listed under the text.
  `--steer` joins an Enhanced agent's running turn ([The
  composer](enhanced-sessions.md#the-composer)) and changes nothing in a
  Standard session. Both flags go before the session id, because every word
  after it is the message:
  `cfd message --attach shot.png <session-id> "match this layout"`.
  A `--steer` or `--attach` word after the session id is refused, not sent
  as text. To send one as written, quote the whole message; a message that
  is one word or starts with `--attach=` or `-attach=` goes on stdin with `-`.
- If you cannot message the agent, the composer says why: **This session has
  finished.**, **The session is closing and takes no messages.**, **The agent is
  still starting.**, **This session is protected: only its owner or an admin can
  message the agent.** or **You can watch this session but not message the
  agent.**

A reported outcome leaves an interactive session open, so send a follow-up or type
into its terminal. **Close** ends the session.

#### Notes for people

Notes are for people only: the agent never sees them. To mention a teammate in
a message that the agent gets too, use the message box of an
[Enhanced session](enhanced-sessions.md#the-composer). Write a note under
**Details → Notes → Add a note**. **Enter** or **Add note** adds it,
**Shift+Enter** starts a new line. If **Show older** fails, **Retry** asks for
the same page of notes.

To bring a teammate to a note, type `@` in it and pick them with **Enter**,
**Tab** or a click. Or type the name and go on, or add the note: `@bob can you
check` mentions Bob Tran when no other teammate is called Bob. Among
those who can open the session, a whole name goes first. Type accents as the
name has them. The list holds everyone else who can open the
session. A picked name takes its owner's color. Edit the name, or close the
list with **Escape**, and it is plain text that tells nobody.

The teammate finds the note in their **Needs you**, under **Mentions**, at once,
and their phone, browser and desktop app
[notify them](networking.md#notifications).
**Open** brings them to it in the session's **Details**, however old it is. The
mention leaves **Needs you** when they open it, press **Mark as read** or read
the note in the session, and when the note is completed or deleted.

Attachments (images up to 8 MiB, other files up to 64 MiB, eight per message)
are stored under `$HOME/.aether/terminal-images/` and
`$HOME/.aether/terminal-files/`, and the agent receives their path.

### Send notes on a capture

This is part of the server option `assistant-actions`
([What the Assistant does on a card](assistant-actions.md)); with it off,
**Annotate** does not show. A capture is a screenshot of a terminal or the app browser; once retained,
it is listed under **More** > **Captures…**. Open the packet and press
**Annotate** in the capture's header row, beside its source and time. In **Notes on this capture**, click (on a
phone, tap) the picture to place a numbered pin and write what is wrong
there; a press that moves places none, so on a phone a swipe pans a
zoomed picture. **Add pin** places one at the centre of the part of the
picture in view, or beside a pin already there. A new pin's note takes
the focus; on a phone it scrolls into view first. Drag a pin, or focus it and use the arrow keys (Shift moves 10
pixels), to move it, and press **Delete** or **Remove** to take it off. Add a
**Note for the session** if you like, then press **Send to session**. The
session gets one message from you:

```text
1. At x=<x>, y=<y>: <note>
<note for the session>
On capture <id> (evidence packet <id>, <width>x<height>, captured <time>, terminal <id>).
```

The terminal is named only for a capture of one. The message carries
what the server wrote and what you typed, never the captured page's
address. Coordinates are pixels of the capture, from its top left. The
dialog then says what reached the session, with **Open session**: **Sent to
<session>**, or **Queued for <session>** while the agent's turn runs, at
the foot of the dialog with **Close**, the notes read-only; or
**Delivery uncertain** with the reason, when the session may have it, so
check before sending again. Uncertain notes keep that result, and post
once, even after edits you undo. **Not sent** with the reason keeps your
pins, and **Send to session** tries again as a new message. While notes
send, the dialog stays open and nothing in it changes. The server refuses, and the
dialog shows the refusal with your pins kept: more than 20 pins, an empty
pin note or one over 500 bytes, a note for the session over 2,000 bytes,
neither a pin nor a note, a pin outside the picture, a capture not retained
in this session (`run.capture.feedback: capture <id> is not retained in
this session`), an ended session, and anyone who may not message the
session. Only a person sends notes this way; the Assistant and connectors
cannot.

## When the agent exits

A Standard session's terminal lasts as long as its sandbox. It runs the agent
Cloudfield started, or, once that agent exits with any code, a login shell in
`/workspace`:

```text
[cloudfield] the agent exited with code 0. This terminal is now a shell in /workspace. To start the agent again: Resume or Start a new conversation on the session page, or cloudfield resume <session-id> on your own machine. An agent you start here by hand gets no messages or status from Cloudfield.
```

The shell is yours to use. The session reads **Agent not running** with the
reason, `the agent exited with code 0`, or `the terminal runs a shell` where
no exit was recorded, and Needs you lists it. Where **Resume** is not offered,
the reason ends with why, such as `the agent exited with code 0; Cloudfield
has no resume command for pi`. Cloudfield does not restart the agent on its
own: a session the server un-paused by itself, as after the
[disk guard](failure-handling.md#recover-from-disk-pressure), keeps its
shell. The session's page starts the agent in place of the shell, in a
container or a VM:

- **Resume** starts it on the conversation the session records, and first
  wakes a sleeping session or un-pauses a paused one. It is offered only when
  Cloudfield can bring that conversation back: the agent reported a
  conversation id, and Cloudfield has a resume command for that agent
  ([After the sandbox starts again](#after-the-sandbox-starts-again)). A
  paused session offers it in any case, and then only un-pauses one whose
  conversation Cloudfield cannot bring back, leaving its shell and jobs
  running. On a sleeping session, **Open the shell** next to these buttons
  wakes it to its shell. A wake that has to start the session's VM from its
  disk, as after a host reboot, runs the agent's resume command when Cloudfield can
  bring the conversation back; otherwise the agent stays stopped.
- **Start a new conversation** starts the agent with no conversation and
  writes the earlier id, when the session recorded one, to the session's
  timeline: `started a new conversation; the earlier one was <id>`. The session records the new
  conversation once the agent reports it. Where **Resume** is not offered,
  the session header offers it as **New conversation**.

From your own terminal:

```sh
cfd resume <session-id>
cfd session conversation <session-id> new
```

`cfd resume` prints what it did: woke the session, un-paused it, or started
its agent on the conversation it records. `cfd resume`, `cfd sessions
<session-id>` and `cfd sessions --needs-you` print the reason the agent is
not running and the commands that apply. On a paused session, `cfd message`
and a refused `cfd session conversation` name `cfd resume` alone, since the
server refuses `cfd session conversation` until the session is un-paused.

Both are refused, changing nothing, while the agent already runs, while
another member controls the session, since the shell may be theirs (ask
them, or take control first), and while a program other than a shell holds
the terminal, since the start would end it:

```text
cloudfield: rpc error -32002: scheduler: invalid session state transition: vim runs in the agent's terminal, and starting the agent would end it; quit it there first
```

The start ends the shell, and with it the jobs you started there in the
background with `&`: run those in a [session shell](#session-shells). An
agent that exits as it starts, for example because its conversation was
deleted, leaves its own error on the terminal and the shell under it, and the
session keeps the conversation it recorded. **Resume** or **Start a new
conversation** then answers `the agent's terminal exited with code <n> as it
started; the Terminal tab shows its output`.

Cloudfield types a message only after reading that the agent runs. When the
agent exits, the terminal reads and discards its input, with echo off, until
none has arrived for 0.75 seconds, or for at most 5 seconds. Only then does
it print the `[cloudfield] the agent exited` line and start the shell, which
reads what you type from then on. What was typed for the agent as it quit,
by Cloudfield or by you in the Terminal tab before that line appeared, does
not reach the shell. What remains: a message Cloudfield accepted for the
agent while the agent ran reaches the shell when its bytes arrive after the
drain ended, because they took longer than the quiet time to travel into the
terminal, or because they came after 5 seconds, as the last of many messages
queued behind each other can.

While the agent is not running, nothing is typed: a message is answered as
queued, wakes nothing, and reaches the agent, in the order
sent, once it runs, unless the agent then waits for an answer in its
terminal ([Messages and notes](#messages-and-notes)); `cfd message` prints `queued until its agent runs` with
the reason and the commands, and the chat marks it **Waits for the agent**.
A server restart keeps it waiting. If the session closes first, the message
reads **Not sent**: send it again. **Take back** on your own waiting message
withdraws it and puts its text back in the message box. Mail from other
sessions waits in the inbox and starts no turn until the agent runs.

You can switch agents by hand in the same checkout. For example, after
exiting Claude Code, type `agent` in that shell to run Cursor if it is
installed. The **Agent not running** notice above the terminal hides when
Cloudfield sees a program in the foreground and returns at the shell prompt.
While connected, the dashboard shows **Terminal in use** instead of asking
you to restart the original agent.

Cloudfield does not track an agent you start by hand, in that shell, in a
session shell or over `ssh`: it gets no status reports and no messages, and
its conversation is not recorded. Chat still explains why messages wait.
Quit the program before you choose **Resume** to bring the original agent back.

### After the sandbox starts again

When a session's VM starts again from its disk, or a session gets a new
sandbox ([Resuming an ended session](failure-handling.md#resuming-an-ended-session)),
its terminal runs the agent's resume command when Cloudfield can bring the
conversation back. Otherwise it runs a login shell under one line, and the
session reads **Agent not running** with that line's `<reason>`:

```text
[cloudfield] no agent was started: <reason>. The recorded conversation is <id>. <agent>'s own resume command opens earlier conversations.
```

An agent that reported no conversation, such as one that never got a
prompt, comes back as a shell too. An ended Background session resumes as a
Standard session by the same rule, and never runs its task again.

In a new sandbox the terminal prints `This session now runs in a new
sandbox.`, where each checkout stands and what did not carry over: on a
`[cloudfield]` line of its own before the agent starts, or at the end of the
shell's line. The timeline gets the same text. A message you sent while the sandbox started rides on the resume
command of Claude Code, Codex or oh-my-pi as its first prompt, with that
line in front, and counts as delivered once the agent still runs after the
settle time; otherwise it stays held. An Isolated session whose agent kept its
conversations in its own copy of the home lost them with its old sandbox:
it comes back as a shell, and the old id goes on the timeline.

| Agent | Comes back | To open a conversation by id in the shell |
| --- | --- | --- |
| Claude Code | In its conversation | `claude --dangerously-skip-permissions --resume <id>` |
| Codex | In its conversation | `codex resume <id>` |
| oh-my-pi | In its conversation | `omp --auto-approve --resume=<id>` |
| OpenCode | As a shell: Cloudfield records no conversation id for it | `opencode --session=<id>`, with the id from its own session list |
| pi | As a shell whose line names the recorded id: Cloudfield has no resume command for pi | `pi --session <id>`, pi's own command, not tested by Cloudfield |
| GitHub Copilot CLI | As a shell | `copilot --resume` lists its conversations; its own command, not tested by Cloudfield |
| Gemini CLI | As a shell | `gemini --resume <id>`, its own command, not tested by Cloudfield |
| Antigravity CLI | As a shell | `agy --conversation <id>`, its own command, not tested by Cloudfield |
| Cursor CLI | As a shell | Not verified |
| A custom agent | As a shell | Its own CLI's command |

After 48 hours without use a Standard session's sandbox is released like
any session's ([Idle release](failure-handling.md#idle-release)): its work
is committed to its branch, its terminals and processes stop, and the next
message, key or **Resume** starts a new sandbox as above. A session whose
agent was not running keeps **Agent not running** through the release, and
its messages keep waiting for the agent. The release knows the agent works
only from its [status reporting](harnesses.md#status-reporting): an agent
without it, or one you started by hand, that works for 48 hours with nobody
typing in its terminal is released mid-work. Type in its terminal to keep
it.

Every session you launch mounts your home ([environment-home.md](environment-home.md))
and works in `/workspace`, so an agent's "continue the latest" and its
conversation picker can list your other sessions' conversations too. Open a
conversation by its id.

## Session shells

A session shell is an extra shell in the session's sandbox, started by a person or by
the agent. **+ Shell** in the Terminal toolbar opens one as a tab after
**Agent** and gives you control. Shells are named **Shell 1**, **Shell 2** and
keep their number until they end. A shell the agent started carries the agent's
glyph, and its tab says **Started by the agent**.

At most four shells started by people and four started by the agent run at
once. At the limit, **+ Shell** is dimmed and says why: in its tooltip, or on
a touch screen in words beside it. The server refuses with:

```
shell limit reached: people have 4 shells running in this session; stop one to start another
```

Shells open only in a running or needs-attention session that is not paused.
Otherwise you see **You can view this session but not open a shell in it**.

### Who can type in a shell

Each shell has its own controller. Watching takes nothing, so the agent can
keep driving a shell you only read.

- A shell you open is yours. In a shell nobody controls, your first keystroke
  takes control.
- When the agent or a teammate controls it, the toolbar names them beside
  **Take control**. **Take control of this shell?** asks first. The agent can
  take a free shell but never one from a person.
- Your Assistant takes a free shell only while it runs a card you approved,
  for at most 2 minutes, and the toolbar reads **The Assistant controls this
  shell.** **Take control** ends the card's steps
  ([assistant-actions.md](assistant-actions.md#session-terminals)).
- **Release** releases only that shell. Leaving the Terminal view releases it
  for you. Switching tabs or closing the page lets it lapse after 15 seconds.

### Close a shell

Use the tab's close button, or Delete or Backspace on a focused tab. A running
shell asks:

- **Hide, keep running** detaches the tab. The process keeps running and counts
  toward the limit. The toolbar shows **1 hidden** with **Show Shell 1**.
- **Stop shell** ends the process and removes the tab. If someone else controls
  it, **Stop Shell 1?** names them and asks first.

A shell that ends while open stays as **Shell 1 exited**, with its exit code
under the toolbar.

## SSH and editors

A live session is also an SSH host. Run this once on your computer:

```sh
cfd ssh-config
```

```
wrote /home/you/.ssh/aether_config
added an Include line for it at the top of /home/you/.ssh/config
ssh <session-id>.aether now opens a shell in that session. scp, sftp, rsync and editors take the same host name.
```

`~/.ssh/aether_config` holds one block that the command rewrites each time. It
names the binary by path: the `cloudfield` on your `PATH` when that file is
this binary or a link to it, else the `aether` on your `PATH` when it is, else
the path the binary started from. On Windows, where `cloudfield` is a
`cloudfield.cmd` wrapper, that is `aether.exe`. Run it again after moving the
binary. The
only change to `~/.ssh/config` is an `Include` line at the top. The host name
is the session id plus `.aether`, for example `run-gejd5cbk74.aether`, on the
server your CLI is linked to; `run-gejd5cbk74.cloudfield` reaches the same
session. Every CLI start adds `*.cloudfield` to a block an older `ssh-config`
wrote with `*.aether` alone; a file whose first comment line you removed is left
alone. Without the config, `cfd ssh [ssh options] <session-id> [command]`
takes the same options.

> [!WARNING]
> Use OpenSSH 9.6 or later, or a build patched for CVE-2023-51385 (`ssh -V`
> prints the version). Older builds run a crafted `*.aether` or `*.cloudfield`
> host name from a link or submodule URL as a command on your computer. See
> [security.md](security.md#ssh-into-a-session).

| You run | In the session's sandbox |
| --- | --- |
| `ssh <host>` | A login shell in `/workspace` |
| `ssh <host> <command>` | The command through `bash -c` (or `sh -c`), output and exit status unchanged |
| `scp`, `sftp` | Cloudfield's own SFTP server. Relative paths are in the checkout. |
| `ssh -L`, `-D`, `-W` | A port on the session's own loopback (`localhost`, `127.0.0.1`, `::1`) only |

`scp -O` and `rsync` run those programs inside the container. The standard
image has `scp` and no `rsync`. Agent, X11 and remote (`-R`) forwarding are
refused.

A session's processes end with it. When the command exits or the connection
drops, everything it started is stopped, including background processes. Start
long-lived work from a session shell or through the agent. Pausing the session freezes
its SSH connections, and new sessions are refused until it resumes. A
connection that carries nothing does not keep the sandbox from its
[release](failure-handling.md#idle-release) after 48 hours; the release
ends it, and each ssh session prints `cloudfield: the sandbox of session
<session-id> was released, which closed this connection; cloudfield resume
<session-id> starts a new one`.

One session takes 16 SSH connections, at most 8 from one member. One connection
takes 10 sessions and 64 forwarded connections.

### Editors

**Open in editor…** in a live session's **More** menu has a button per editor. It is
not offered on a phone or for a finished session.

| Editor | Connect from the editor |
| --- | --- |
| VS Code (Remote - SSH) | **Remote-SSH: Connect to Host…**, then `<run-id>.aether` |
| Cursor | **Remote-SSH: Connect to Host…**, then `<run-id>.aether` |
| Zed | **Connect New Server**, then `ssh <session-id>.aether` |

The editor installs its own server in the container on first connection, so the
session needs a glibc Linux image (the standard image is one; Alpine is not),
outbound network, and a writable home. The server (`~/.vscode-server`,
`~/.cursor-server`, `~/.zed_server`) lands in the launcher's home and is reused
by later sessions. A teammate who attaches installs theirs in your home. If the
connection drops, the editor restarts its server on reconnect, and processes in
its own terminals are gone.

### Who can connect

You can connect if you may open a writable shell in the session: you may steer it,
you own or were given the session's agent account
([security.md](security.md#account-sharing)), and the session is running or needs
attention and is not paused. The server rechecks every three seconds and closes
the connection when that stops being true. **Activity** shows **Connected over
SSH** beside your avatar.

A refusal comes from `cfd ssh --stdio` before ssh's own `Connection closed
by UNKNOWN port 65535`:

| Message | What to do |
| --- | --- |
| `cloudfield: ssh into <session-id>: session not found` | Check the id and the server you are linked to. |
| `... permission denied: session is protected: only its owner or an admin may steer` | Ask the owner or an admin. |
| `... permission denied: member <member-id> has not shared their account with you` | The session uses that member's agent account. |
| `... scheduler: the session has no live environment: the session is paused` | Resume the session. A finished session says its sandbox is gone. |
| `... you already have 8 SSH connections open to session <session-id>, the most one member takes` | Close one of yours. |
| `... session <session-id> already has 16 SSH connections open, the most one session takes` | Close one, or ask a teammate to. |
| `cloudfield: "<host>" does not name a session: a session id holds only lowercase letters, digits and hyphens` | Use `<run-id>.aether`. |
| `start the port forwarding relay: the helper exited 125: dev-exec: expected ...` | The session was created before this server version. Launch a new session. |
| `cfd: not linked; run cfd login, then cfd servers, or cfd link --claim <code> for a server you set up` | Link this computer first. |
| `ssh: Could not resolve hostname <session-id>.aether` | Run `cfd ssh-config`. |

## Sign in to agents and set up GitHub

The Agents page and onboarding show the login or install command above the
terminal. Copy the command, paste at a shell prompt, review it, then press Enter.
Login state lives in your home, so you do not save the environment. See
[environment-home.md](environment-home.md#set-up-an-agent) and
[GitHub](environment-home.md#connect-github).

For a login that opens a browser, click the OAuth URL printed in the terminal.
In the CLI, first run `cfd forward terminal <callback-port>` in a second
terminal on your computer: the environment has no `cfd` command. Device-code
logins, `gh auth login --web` among them, need no forward.

Install tools in the environment, then **Save environment** (or `cfd env
save`) so new sessions get them. See
[environments.md](environments.md#save-the-environment).

## Keys and touch screens

These work in every terminal Cloudfield draws, when it has focus:

| Key | What it does |
| --- | --- |
| `Ctrl+Shift+C` (`Cmd+C` on macOS) | Copy the selection. Plain `Ctrl+C` copies when text is selected and interrupts otherwise. |
| `Ctrl+Shift+V`, `Ctrl+V` (`Cmd+V` on macOS) | Paste |
| `Ctrl+Shift+F` | Find. `Enter` next, `Shift+Enter` previous, `Esc` closes. |
| `Ctrl+=` / `Ctrl+-` | Larger or smaller font, 8 to 32 px, kept across terminals and reloads |
| `Ctrl+0` | Default 12 px font |

After the focus leaves a terminal, `Cmd+C` (macOS) or `Ctrl+C` still copies
its highlighted selection, unless the focus is in a text field or text is
selected elsewhere on the page. With several terminals on screen it copies
the one used last that holds a selection, and with the focus in a
[tile](quickstart.md#7-watch-it) only that tile's terminal. When a terminal
program captures the mouse, hold `Shift` while dragging to select text
(`Option` on macOS). In a live terminal, **Copy selection** with nothing
selected says so.

On a touch screen, a key row below the terminal has **Ctrl**, **Alt**,
**Esc**, **Tab**, the arrows, **Enter** and **More keys**. **More keys**
opens the rest, and stays open until you tap it again or outside: `|`, `~`, `/`, `\`, `-`, `_`, `` ` ``, `^`, **^C**,
**Home**, **End**, **PgUp**, **PgDn**, **Del**, **F1–F12** (which shows the
function keys), **Show keyboard**, and the text size: **A−**, the current
size with **Fit**, and **A+**. **Ctrl** and **Alt** are sticky: tap once and
they apply to the next key, so **Ctrl** then `d` sends `Ctrl+D`; tap twice
quickly to lock one on (it shows a lock) until you tap it again. They also
modify the arrows, **Home**/**End**, paging and function keys.

On a phone:

- **The keyboard opens only when you tap the terminal** or **Show
  keyboard**. Opening a session, switching tabs or tapping a key row key
  never raises it.
- **Text fits the screen's width.** A phone shows the session at the size
  the other viewers gave it, so instead of panning across 80 or more
  columns it draws the text smaller until the whole width fits, down to
  7 px. **A+**, **Tools → Larger text** or a two-finger pinch choose a
  larger size, kept on that device; **A−** steps back down, and from the
  smallest size, **Fit**, **Tools → Fit to width** or pinching back in fit
  again. Swipe to reach the parts of a grid wider than the screen at the
  size you chose.
- **An Enhanced session's Terminal view** shows a shell that is already
  running in the session's sandbox. If none is, it says "No agent
  terminal" and offers **Open shell**; viewing it starts nothing.
  With four shells running, it says so under the button.
- To copy, choose **Tools → Copy screen**.
- A phone opens every session as a read-only mirror, so tap **Take control**
  before the keyboard can send input.

## Paste or upload an image

Paste an image straight into a terminal that accepts input, or choose **Tools →
Upload image…**. The **Upload image to terminal** dialog previews it. Select
**Upload and insert**. Cloudfield stores the file in your home and types its
path, quoted, without pressing Enter. Review the path, then press Enter
yourself.

Only real image bytes work: PNG, JPEG, GIF or WebP up to 8 MiB. The server
checks the decoded bytes, not the filename. Some clipboard managers copy only a
path such as `C:\Screenshots\shot.png`. That is text, and a remote container
cannot read your local disk, so choose the file in the chooser instead.
Failures read **Upload failed:** or **Pasting image failed:** with the detail.

**Upload image…** is disabled while the terminal is a read-only mirror,
connecting, reconnecting or offline, or the session is starting. Take control first.
While it is disabled, **Tools → Paste** pastes only the clipboard's text (an
Office copy's text, not its picture), and only once you can type in the
terminal. An image alone reads **Pasting image failed: take control of this
terminal and wait for it to connect, then paste again**.

To delete an uploaded file, use the exact generated name and no wildcard:

```sh
rm -- "$HOME/.aether/terminal-images/image-<random>.<ext>"
rm -r -- "$HOME/.aether/terminal-files/<random>"
```

Stopping or resetting the environment keeps these files. Nothing cleans them up
automatically.

## Scrollback and history

Scroll up in a session terminal to read older output in the same pane (`PageUp`,
`Home`, or `Shift+PageUp` inside a full-screen app). Arrows, `PageUp`, `PageDown`
and `Home` navigate while reading. Scroll to the bottom or press `End` to
return to live output. While reading, typing and paste are off and Find searches
the pages loaded so far. Older pages are recorded text, not the original screen
layout, so some lines can appear on both sides of the boundary.

The server keeps a session's terminal recording until you delete the session or
terminal. Closing the container, reclaiming the checkout and archiving do not
remove it. If earlier output has expired, history is marked truncated and
cannot be recovered.

`cfd logs <session-id> [--limit N]` prints the recorded terminal lines as
plain text, and an Enhanced session's messages, thoughts, plans, tool calls,
requests and notices, one line each. A tool call, plan or request is one line
with its newest state:

```text
user: fix the flaky login test
thought: The test waits on a fixed sleep.
assistant: I will wait for the server instead of sleeping.
plan: read the test (completed); replace the sleep (in_progress)
request answered: Allow go test?
tool completed: go test ./login/... (exit 0)
notice error: Turn interrupted: The agent connection ended before the turn finished.
```

A Standard session that ran as an Enhanced or ACP Background session before
prints the conversation it logged then, a `[terminal output]` line, and then
its terminal lines. `--limit N` caps each part.

`cfd logs <session-id> --follow` prints the same lines, then keeps
printing an Enhanced session's conversation as it is written: a message fills
its line as it arrives, and a tool call, plan or request prints again each
time its state changes. It only reads. It prints `[conversation reset]` when
the agent's conversation starts over, and `[conversation skipped]` where it
fell too far behind to print every line;
`cfd logs <session-id> --limit N` with a large enough `N` prints the
lines it left out. It exits when the session ends.
`cfd sessions <session-id>` shows how to answer a pending request. A
Standard session has no conversation to follow, so `--follow` is refused
there; `cfd attach <session-id> --read-only` watches its terminal.

### Saved VM console

After a VM stops unexpectedly, its session owner can read the last 64 KiB
of the serial console for up to 7 days, even after starting a new sandbox:

```sh
cfd logs <session-id> --console
cfd logs <session-id> --console --limit 50
```

`--limit` selects the last lines. This is a saved log, not a live stream:
`--follow` does not apply. The next lost VM replaces it. Deleting the
session removes it. A Docker sandbox has no VM console. If no console is
available, [check the recorded cause](failure-handling.md#why-a-session-stopped)
with `cfd sessions <session-id>`. Treat console output as private: programs
in the guest can write to it.

### Export a session

**Export session** in a session's **More** menu downloads
`<session-id>.md` for a live, finished or failed session: a header (title,
session id, workspace, branch, agent, status and reason, pull requests, export
time), then a Standard session's recorded terminal lines or an Enhanced
session's messages, tool calls with their output and diffs, and notices. Give
the file to a new session to continue work whose sandbox is gone. A tool
output over 20,000 characters keeps its end after `[... N earlier
characters]`; a diff that long keeps its start before `[... N more
characters]`. An image a tool read is written as `[image, <type>]`, and
base64 data left in a tool's raw output as `[base64 data, N characters]`.
Not exported: thoughts, plans, permission requests and questions,
attachments, and tool inputs such as a subagent's prompt. A session switched between Enhanced and Standard exports only
its current mode. The Android app does not offer it.
`cfd attach` is a raw stream that replays retained
output and discards keystrokes typed before the replay finishes.

## Reconnects and server updates

The terminal reconnects and restores its output when the page or network comes
back. If it cannot continue where the screen left off, you get the current
screen instead. A finished session opens from its final screen and stays read-only
unless you resume the session.

The environment survives a server restart or update, and unsaved
changes stay. A session keeps the Cloudfield helper it was created with, so SSH
features added by a later server need a new session.

Session shells, and terminals the agent starts with `cloudfield-internal terminal
start`, survive a server restart or update too. Each runs under a keeper: an
`acp-keeper term` process in the session sandbox, started as root from the
staged server binary under the name the sandbox provably has
([coordination.md](coordination.md)), that owns the shell's PTY, starts the
shell as the session's user and keeps the newest 1 MiB of its output. The server
attaches to it with a token only the server holds, as it attaches to an
agent's keeper ([enhanced-sessions.md](enhanced-sessions.md#restarts-and-failures)):
through the VM's helper, or in a container through a short-lived
`acp-keeper attach` exec, under the name it picks at that attach; a keeper
that survived a server update keeps the name it started with. When the next
server process recovers the
session, or, for a session paused during the restart, when it resumes, it
reattaches and replays the kept output: the same process keeps
running, typing, resize and Ctrl-C work, `terminal output` continues from a
cursor taken before the restart, and `terminal wait` reports the real exit.
Output older than the kept 1 MiB is lost, and reading from a cursor before it
reports `truncated`. Input to a kept terminal returns once the shell's PTY
took it. Input the shell does not read before the call times out fails, and
the keeper drops what is left of it, so it never reaches the shell after
another holder took control; if the keeper does not confirm the drop within
2 seconds, the server ends its attachment and reattaches. A failed reattach
reads `reattach to the terminal's keeper: <error>`, and the next terminal
call on that terminal tries again; once one succeeds, the lease recorded
before the restart is restored as below. Control of a kept terminal survives too: the server
records each lease's holder, `control_session_id` and `control_generation`
in the session's terminal registry under the server's state directory when
it is acquired, released or revoked, and the next server restores it. A lease the agent took
with `cloudfield-internal control acquire` comes back as it was, so its next
`terminal input` with the same generation is accepted however long after the
restart it arrives. A person's lease comes back disconnected for 15 seconds,
in which the same browser tab reconnects and keeps control; after that it
lapses. Anyone else is fenced exactly as before, and a person can still take
control. A lease on a terminal that exited, or in a session that closed,
during the restart is dropped. When the shell exits while no server is attached, the
keeper holds its exit status for the next server for up to 31 seconds, and
background jobs the shell left behind run until the keeper exits.

A shell started by a server without terminal keepers, or in a container whose
staged binary predates them, keeps running through a restart, but its screen,
output and input are gone. It reads `PTY unavailable after recovery;
execution was not reattached or restarted`; stop it and start another.
Cloudfield starts a terminal without a keeper only when the staged binary
answers `unknown command: acp-keeper`. Any other keeper failure fails `terminal
start` with `start the terminal keeper: <error>`, because the keeper may already
have started the command.

Docker restarted with `live-restore` forgets every exec but not its
processes: Cloudfield then reads a terminal's state from its exec helper in the
container, so a running terminal is never reported exited and `terminal
stop` still stops it. A terminal whose process is provably gone, because its
container stopped, reads **exited** with the reason; stopping it removes it
without taking control first, and closing the session is not blocked by it.
If the exec helper died without recording an exit, jobs the command forked can
still run, so the terminal stays unavailable with `execution control
unavailable` and `terminal stop` fails with that error. Closing or completing
the session is not blocked: the terminal is recorded as lost with no exit
status, and its leftover jobs are frozen or stopped with the session's
container. A lost terminal counts
against the shell limit until its container stops.

## Limits

- Six environment tabs, and four people's plus four agent shells per session.
- `cfd terminal exec`: 10 minutes and 1 MiB of output.
- SSH: 16 connections per session, 8 per member.
- Images up to 8 MiB, other message files up to 64 MiB, eight per message.
