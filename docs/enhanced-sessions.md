# Launch and steer an Enhanced session
If [your agent supports Enhanced](#which-agents), give it a task and review the change in the dashboard.

## Choose Enhanced

A **session** runs one agent on one task. **Enhanced** puts the agent's
conversation, tool calls and approvals in **Chat**. A **turn** starts
with a prompt and ends when the agent finishes responding.

**Trust the repository before launch.** Setup scripts can run and
agents can change files and run commands without asking. **Ask me**
covers [eligible tool requests](#always-allow) only. Check the
[permission tier](security.md#permission-tiers) separately. Keep secrets
out of prompts and tool output. The session log can retain both.

## Launch an Enhanced session

1. On your computer, open **Home → New session**. Check the **Workspace**
   (a repository and its settings). Select the one you want if you have
   several. Choose **New** and check the starting branch.
2. Pick your agent and **Enhanced** under the task box. Check the account,
   model and permission settings. Choose **Ask me** under **Permission
   prompts** if you want to review eligible requests.
3. In **Task**, enter “Add a one-sentence project summary to README.md.
   Change nothing else. Leave the edit uncommitted for review.”
   Choose **Launch**. Look for your task as the first message in **Chat**.
   On refusal, read the error above the task before retrying.
4. Open a tool call to check its result. If the agent starts editing
   another file, use **Steer** to narrow the task. Check the next edit
   in **Changes**. For a question in **Needs you**, check who needs to
   [answer](#permissions-and-input).
5. When the agent stops, check its status. If you see **Mark complete**,
   choose **Review later** to keep the session open. For **Turn ended**,
   skip that step. Open **Changes** and check for just the expected edit. Read the
   whole file in **Files** before [publishing](../user-docs/review.md).

## Launch options and errors

| Situation | What to check |
| --- | --- |
| No Enhanced choice | On **Agents**, use **Set up**. For Claude Code, Codex and pi install the [adapter](harnesses.md#enhanced-adapters), the program that connects the CLI to Chat. |
| Default mode | The dashboard remembers your choice per agent. Check **Agents → Default mode**. Without a choice, the client uses Enhanced when installed, otherwise the agent's own terminal (Standard). [Saved choices](teams.md#saved-launch-choices). |
| No task | Enhanced waits for your first message. **Starting** accepts messages behind the task. If startup fails, check **Not sent** and retry after fixing the cause. |
| **Model not set** | The session can still run and bill a fallback model. Check `model`, `refused_model` and `model_error` in the session details returned by the server. **Model not recorded** means the choice may not survive resume. |
| **Effort not set** | Check [supported levels](harnesses.md#choose-an-effort). Cloudfield sets model before effort. If effort fails the model can still change. Copilot takes effort at startup. |
| **Mode not set** | Check agent policy and the actual mode. Claude Code can disable `bypassPermissions`. Check who answers prompts below. |
| `scheduler: harness "custom" has no command for mode "acp"` | [Register an ACP command](harnesses.md#custom-and-unlisted-agents) or use Standard. |

To change a running Enhanced session on your computer, replace `ID`
with the session ID and use values the agent offers. For Claude Code,
check `cloudfield agent models claude` and `cloudfield agent list --json`
for `effort_levels` first. Resume if paused. Wait for another controller
to release the session.

```sh
cloudfield session set ID --model opus --effort high
cloudfield timeline ID
```

Check `session ID set to model` and the timeline for the actual values.
Either flag works alone. For `the session's agent offers no such option`,
omit the unsupported choice.

## Which agents

Cloudfield communicates through the Agent Client Protocol (ACP).
Native permissions below apply independently of dashboard approvals.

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

Antigravity has no Enhanced mode. Compare [supported agents](harnesses.md#supported-agents).

## The Chat view

| To inspect | Open |
| --- | --- |
| Replies and tools | **Chat**. Expand a call for output. **Copy the output** can include more than the preview. Use **Open in Trace** to inspect the turn. |
| Files | A file chip opens **Files**. **Review** opens the diff. **Save** in Files edits the live checkout. |
| App | In **Browser**, enter the address the app printed. Here `localhost` reaches the session. |
| Side-by-side views | On desktop, choose **Open to the side** in the sidebar. Use **Split right**, **Split down** or **Maximize** on a tile. Closing a tab leaves its session running. |
| Usage | The meters open Details for CPU, memory and disk. Check [cost coverage](insights.md#cost) before relying on totals. |
| Older work | Scroll up, then use **Jump to latest**. On your computer `cloudfield logs ID --follow` follows the conversation. |
| Notices | Errors, recovery steps and the finished session's decision each have a row above the message box. Select a row for its detail. |
| Sleep | While the session sleeps, the line over the message box shows **Asleep** with **Resume**. Select **Asleep** for what the sleep kept. |
| Shell | **Terminal** opens a [session shell](terminal.md#session-shells) when available. Use Chat to direct the agent. |

### The composer

**People watching can see ordinary drafts.** [Check visibility and control](terminal.md#messages-and-notes)
before typing. On desktop, Enter uses the displayed action and Shift+Enter
adds a line. On touch screens Enter adds a line.

| Action | Result to check |
| --- | --- |
| **Send** | Starts a turn when idle. While another member has control, your suggestion can go through after 45 seconds. |
| Pending suggestion | If they release control first, choose **Take control to decide**, then **Approve** or **Deny**. Taking control alone leaves the timer running. |
| **Steer** | Adds input to a supported running turn. A pending request can delay it. |
| **Queue** | Waits for the turn to end. Use Cmd+Shift+Enter on macOS or Ctrl+Shift+Enter elsewhere except for `/btw`. Slash commands can queue subsequent messages. |
| **Deliver now** | Moves a queued message into a steerable turn. You need steering permission and control, or ownership when nobody controls it. Cancelling while waiting for control leaves the message queued. Check the row before retrying. A fresh CLI message can duplicate it. |
| **Interrupt** | Stops the turn and cancels its pending request. Enter never interrupts. Check for commands already run. |
| **Resume** | Reopens a paused session. Check the current conversation before sending. |
| **Quote** | Appends a Chat selection to your draft. Check the text or use **Remove quote**. **Ask in /btw** shares the selection with a side question. |
| `@` | Choose a file or teammate. A matching name can notify someone even without picking it. Escape keeps plain text. A mention goes to **Needs you → Mentions** and can notify before the agent receives the message. Use [notes](terminal.md#notes-for-people) to exclude the agent. |
| **Attach files** | Up to eight. Images up to 8 MiB go directly to supported agents. Other files up to 64 MiB arrive as paths under `$HOME/.cloudfield/terminal-files/` outside the checkout. Check for **Not sent** on unsupported images. |
| Launch attachments | Images follow the task as a separate message. Stay on the session page until sent. Leaving delays delivery and reloading loses pending images. |
| Context percentage | Open the breakdown. **Compact** requires the agent's `/compact` support and can drop earlier instructions. |

| Delivery state | Recovery |
| --- | --- |
| **Queued behind a turn running since** | After ten minutes, inspect the turn and use **Deliver now** if available. A refusal can leave it queued. |
| **Not sent** or `Message not delivered: agent connection closed` | Fix the shown problem and resend. |
| **Delivery uncertain** | The agent may have received it. Check the conversation and checkout first. |
| **Waits for a conversation** | [Restore the conversation](#a-conversation-not-restored) or use **Take back** on your own message. |

For CLI flags see [Messages and notes](terminal.md#messages-and-notes).
For API delivery see [the gateway](local-gateway.md#enhanced-session-methods).

### Pictures, diagrams and math

| Source | Access and recovery |
| --- | --- |
| Relative or `/workspace/` path | Reads the current checkout. Verify the path, then choose **Retry**. |
| `![Preview](sandbox:/tmp/preview.png)` | Requires steering and login access. Use a regular PNG, JPEG, GIF or WebP up to 8 MiB. Resume a sleeping session. Copy needed files before closing removes `/tmp`. |
| Image sent directly | Anyone who can read Chat can see it. Same formats and size. Up to 64 distinct images or 128 MiB total per session. |
| External image | Loads from its website. Keep private pictures in the session. |
| Diagram or equation | Ask for fenced `mermaid` or LaTeX in `$…$` or `$$…$$`. Use **Show source** to inspect the original. |

### After a turn

A success or failure report leaves the session open. **Turn ended**
can mean the agent simply stopped. Check the work before accepting it.
A session with active children can still be waiting for them.

Closing removes the sandbox. Save temporary and ignored files first.
Check [close warnings](failure-handling.md#before-a-close) and verify
the branch afterwards. **Resume** creates a sandbox from saved work.
[Idle release](failure-handling.md#idle-release) can also remove a
sandbox after 48 hours by default and withdraw a pending permission
request. Read the reason before continuing.

## Permissions and input

1. Open **Needs you**. Check who controls the session and the full
   command or question. Use **Review in session** for details.
2. In **Chat**, read the request above the composer. For a single tool
   action, check **How long → Just once** before allowing. Reject it
   to prevent that action. Check the recorded answer and the next request.
3. For a Default session's `sudo` request, **Approve** runs the command
   once as root. The owner or an admin decides in **Details → Needs you**.
   Check the output before allowing another.

| Request | Options |
| --- | --- |
| Numbered answers | Keys 1–4 act on the focused card. Check the labels. Cloudfield's Always allow has no shortcut. |
| Agent's own rule | Can change how the agent answers similar requests later. Check its scope first. |
| Form or link | Inspect the fields or URL before replying or opening it. **Interrupt** cancels a pending turn. |
| Codex asynchronous question | Cloudfield dismisses it and shows a notice. Reply by message. Ordinary questions still wait. |
| Client CLI | On your computer use `cloudfield sessions ID` to find the request and option IDs. `cloudfield answer ID REQUEST OPTION` answers once. |

### Always allow

**New sessions with shipped agents can approve tool use automatically.**
Cloudfield picks a unique `allow_once` when an eligible request arrives.
This can let commands run before you see them. It never picks the agent's
persistent option. Check **Details → Permission prompts** for the source
and member. **Auto-allow** indicates the default and **Always allow on**
an explicit choice.

In **New session → Guardrails → Permission prompts**, pick **Ask me** or
**Always allow** and launch. When the session starts, the server saves
that choice for your next independent sessions across workspaces and
devices, including CLI and [connector launches](connectors.md).
Reopen **New session** to check the selection. Choose **Auto-allow**
(**Default** in some modes) and launch to restore the default where offered.
An untouched picker leaves the saved choice alone. If the displayed
choice changes on another device before the session starts, including
while it waits for room, review the updated choice and launch again.

Each new session keeps its own Ask or Always allow choice. Attached
subsessions follow their parent. To review requests in a running session,
choose **Turn off in this session** and check Details. Changing **Settings →
Launch → Always allow tool requests** replaces your saved launch choice.
Turning it off leaves a session's own Always allow in place. Check
**Details → Permission prompts** to see which choice a session uses.

| Choice | Scope and consequences |
| --- | --- |
| **Ask me** at launch or `--permission-prompts ask` | Leaves eligible ACP requests for people. Standard and direct Background have no such layer. Attached child sessions and a later switch to Enhanced can inherit the choice. Native flags and sandbox permissions stay unchanged. |
| Default | No implicit approval for custom commands or a refused or changed native bypass mode. Explicit approval can still apply. |
| **Always allow in this session** | Covers future eligible requests here and in attached descendants. Can replace their choices except a server-enforced off. A card answer also answers that card only. Other pending requests stay open. |
| **Always allow in all my sessions** | Dashboard only. Covers sessions you launched and own when you also launched and own their ancestors and no closer choice applies. |
| Effect on running sessions | This can cover custom commands and clear ordinary **Ask me** choices you made on running top-level sessions. A card can also enable automatic answers for this session separately. |
| CLI | `cloudfield session "review the change" --agent claude --permission-prompts ask` overrides the saved choice for this launch only. `cloudfield answer ID REQUEST OPTION --always` requires an eligible running Enhanced request. `cloudfield session set ID --permission-prompts allow` affects future requests. Use `ask` to turn off. The owner can use `follow` without another controller to remove a local choice. |
| Connector | Requires `control` scope for `always`, launch `permission_prompts: allow` or [a timer](#allow-tools-for-a-limited-time). Inspect long requests with `cloudfield_read_request`. Connectors cannot clear a session's own choice or change your saved personal setting. |

Automatic answers exclude `sudo`, plans, mode changes, links, forms,
questions, unknown tools, missing tool IDs and ambiguous allow options.
[Assistant approvals](assistant.md#auto-approval) are separate.
A session's own tools and the Assistant cannot enable this. Protect
[client credentials and connector tokens](security.md#always-allow)
because those can.

#### Allow tools for a limited time

Open **Status** and choose **Always allow for now**. Check the session
count, choose **1 hour**, **8 hours** (the default) or **24 hours** and
confirm. Commands can run and files can change before you review them,
even in sessions set to **Ask me**. Review requests already waiting in
**Needs you**. The timer leaves those for you.

The timer covers new eligible tool requests in open and new sessions
you launched and still own, including attached children with the same
ownership up the tree. In Background, only ACP sessions launched with
**Ask me** use the timer. Background sessions launched with **Always
allow** keep that choice independently. The exclusions above still apply. Another
member's control, a handoff or a loss of steering rights can prevent
the timer from covering a session. Native agent flags and sandbox
permissions stay the same.

Look for **Always allow until** on each covered session, or **Allow
until** on a phone. **Details → Permission prompts** shows who started
the timer, when and what happens afterward. The timer keeps running
while you work and across a server restart.

To end it early, choose **Status → Turn off now** or **Turn off for all
my sessions** in **Details**. When the timer ends, each session uses
its own settings again. Those settings may still allow tools.

On your computer, start a one-hour timer, check it or end it early with
these commands.

```sh
cloudfield allow-for-now on --for 1h
cloudfield allow-for-now
cloudfield allow-for-now off
```

A super admin can block timers under **Settings → Server → Admin →
Always allow for now** or with `cloudfield allow-for-now deny`. This
ends all timers on the server. `cloudfield allow-for-now permit` lets
members start new ones. Previous timers stay off. The CLI asks for
confirmation for `on`, `deny` and `permit` unless you pass `--yes`.

#### When the chooser can no longer steer

| Event | Result |
| --- | --- |
| Another member holds control | Automatic answers wait. Enabling on a running session needs steering permission and no other controller. Turning off requires steering permission. |
| Loss of steering rights | A role, grant, protection, ownership or `--message-others admins-only` change can end the choice for this session. |
| Access restored | Changing a parent, choosing `follow` or restoring access cannot revive that choice. Review access and the timeline before using **Turn on**. |
| Handoff | Automatic answers also stop for children left with the old owner. |
| Restart | Settings survive. Earlier answers stand. |
| Close | The session's own allow ends. Ask can survive. Check inherited settings on resume. |

Look for **Allowed automatically** in history and check
`cloudfield timeline ID` on your computer. Without a timeline record the
server cannot answer automatically. A settings change can still succeed
if a note or [audit record](connectors.md#audit-history) fails. Read the
setting again.

## Status

Check `cloudfield sessions ID` on your computer. Use the reason to
decide whether the agent needs a message, a decision or recovery.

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
| `turn ended: <stop reason>` | `needs-you` | Check `max_tokens` or `refusal`. A known exact refusal from Codex with no tool use also counts. The reason survives a server restart while the session stays idle. |
| `The model provider refused <n> turns in a row` | `needs-you` | 3 or more prompt turns in a row ended with `refusal`. Mail starts no turn. Start a new conversation or change the model ([below](#a-conversation-the-provider-keeps-refusing)) |
| `enhanced turn failed: <error>` | `failed` | The agent failed the prompt but stayed connected |
| `enhanced session ended: <cause>` | `disconnected` | The adapter exited. **Retry Enhanced** starts it again and clears it |
| `enhanced session failed: <error>` | `disconnected` | The adapter could not start or open the session, or the agent lost its session twice within 5 minutes. `the agent did not answer initialize within <time>` means its program was still starting at the deadline |

### The status pill

To see what needs an answer, click the counts in the toolbar. Match
**Needs you** against the first count. It includes Assistant cards.
Failures waiting there also count as failed. **All quiet** means the
panel has no waiting or working items.

| Task | Check |
| --- | --- |
| Open from the keyboard | Cmd+J on macOS or Alt+J on Windows and Linux. Inside a terminal, click the counts to avoid sending Alt+J. Escape closes the panel. |
| Follow several sessions | Check **Working** for tasks and open **Finished** to review results. Send a follow-up after **Turn ended** to start another turn. |

### Background work

| Agent | What to check |
| --- | --- |
| Claude Code | Expand a workflow for agent states, recent tools and counts. Large lists can omit rows. Background agents can keep the session working and trigger another turn. A long-lived shell alone needn't hold it. |
| OpenCode 2 | Check `waiting-agents` until a child completes, fails or stops. Version 1 lacks these updates. |
| Other agents | Output outside a turn can appear without a status change. Verify the process before assuming it ended. |

**Stop waiting** ends the wait. Tasks already started keep running.
Check the shell before retrying a command. Autonomous work can settle
after two quiet minutes. A stuck task can keep a session working while
activity continues.

## Mail

Cloudfield prompts an idle agent to read `cloudfield-internal inbox`.
No hooks are needed. Mail during a turn waits until the turn ends.
One prompt can cover several messages. Read the full batch before the
next read acknowledges it. If progress stops with mail waiting, check
[stall thresholds](failure-handling.md#picking-a-stall-threshold).
The default `--stall-threshold` is ten minutes. The first agent update
and a quiet stream can time out earlier. Recheck old
[wait results](coordination.md#calls-across-a-server-restart) before acting.

### A conversation the provider keeps refusing

After `The model provider refused 3 turns in a row`, unread mail stops
starting turns. The count survives restart and close. Check the refusal
and change the model, login or mode if appropriate. A different turn
outcome also resets it. Review [what carries over](#a-conversation-not-restored)
before starting a new conversation.

### Report reminder

A normal turn without a report can get one more prompt to report.
A cancelled, interrupted or refused turn gets none. A missing report
can leave `turn ended without a report`. Check [child reports](coordination.md#subsessions)
and the actual work before assuming success.

## Restarts and failures

First inspect the last message, files and running processes. **Retry
Enhanced** can start a fresh agent. A repeated command can duplicate
work. Read the real error and recent stderr in Chat.

| Notice | Recovery |
| --- | --- |
| Server restart | Normally the running agent and pending requests reconnect. Leave time for recovery. If the sandbox stops answering, try **Retry Enhanced** once it responds. |
| **Turn interrupted** or **Agent restarted** | Check for dropped requests and interrupted background commands. Separate [session shells](terminal.md#reconnect-after-a-server-restart) can survive. Check delivery before resending. A lost agent, incompatible runtime or more than 32 MiB of unread output can force restoration. |
| **Agent connection taken over** | Have the operator check for a second server on the data directory or privileged access in the sandbox. |
| `Session not found` or **Agent conversation lost** | Check for a restored conversation. Resend a failed prompt only after checking the checkout. A second loss within five minutes can disconnect the agent. |
| **Agent killed** or **Agent exited** | Inspect signal, exit code and [evidence](failure-handling.md#why-a-session-stopped). Signal-like exits can restart once while the sandbox lives. Free memory before retrying if the host is below its reserve. |
| `Authentication required` or `Credentials file not found` for a Console profile | Check the named owner's login. An automatic restart can reread it and retry mail. For **Agent signed out**, [sign in again](harnesses.md#when-a-login-is-signed-out). For a repeated refusal, start a fresh session if the sandbox holds stale files. |
| **Home restored** or `the agent cannot read its home` | A root command can lock every session out of the shared home. Verify ownership and permissions in **Terminal** before repairing them. Retry Enhanced afterwards. |
| **Open in Standard** | A supported switch keeps the session. Otherwise confirmation can close it without merging and launch the task again. Save temporary work and check what already ran first. |

If you confirm the home should belong to the session user, this changes
the **shared home directory**. In the affected session's **Terminal**, run

```sh
sudo chown "$(id -u):$(id -g)" "$HOME" && sudo chmod u+rwx "$HOME"
ls -ld "$HOME"
```

Check for your user and owner `rwx`. Default permission requires approval.

### A conversation not restored

1. Check **Conversation not restored** and the error in **Needs you**.
   Resume a paused session first. Choose **Retry** to reopen the saved
   conversation in the same sandbox. Check for `restored its conversation`.
2. **Starting over gives up restoration of the earlier conversation.**
   Review waiting messages first. Use **Take back** to withdraw your own.
   If starting over is acceptable, choose **Start a new conversation**.
   Check for `started a new conversation` and verify the next prompt.

| Case | What carries over |
| --- | --- |
| New conversation | Earlier Chat stays visible. A brief can include the task, last report, ten recent human messages, branch and last published commit. Refused prompts or identical text can be omitted when the log is readable. Don't rely on that filter to hide secrets. The original task doesn't run again automatically. |
| Automatic replacement | An agent without restoration support, missing conversation ID or previously empty conversation can start fresh. After a failed new conversation even **Retry** can start another. |
| Waiting messages | Queued in order across restart or login switch. If **Take back** reports that the session is recovering messages, try again when recovery finishes. Closing, stopping or switching to Standard can mark them **Not sent**. Protection cancels messages from people who lose steering access. |
| Client | A person with steering permission can run `cloudfield session conversation ID retry` or, after the warning above, `cloudfield session conversation ID new`. Check `conversation_error`. Connectors and the Assistant cannot decide. |

### Unwind to an earlier message

**Unwinding interrupts the turn and stops the agent's processes,
commands and background work.** Shell tabs and separate child sessions
continue. Removed messages remain in history and agent files. Unwinding
doesn't erase secrets.

1. Take control and resolve pending requests and queued messages.
   Choose **Unwind to here** under a message that started a turn,
   or pick one with `/unwind`. Verify the count and running tasks.
2. Choose **Unwind, keep files**. Check the folded messages in Chat
   and the original text in the composer. The agent can now see edits
   it no longer remembers making.
3. To reverse it, choose **Undo** before sending another message or
   switching agents. Check the original conversation. Stopped processes
   stay stopped.

| Missing or refused choice | Check |
| --- | --- |
| Unsupported target | Cursor and overridden commands lack unwind. Steers, earlier conversations, turns around a Standard switch and conversations reset by `/clear`, `/reset` or `/new` can be unavailable. |
| Ambiguous text | Picture-only messages, command substitutions and repeated text can prevent matching. Codex may also lose the preceding interrupted exchange. |
| Copy fails | Check the error and verify the original conversation reopened. |

#### Restore files with an unwind

**Unwind and restore files** reverses changes by everyone since the
message, including shell edits. It leaves commits and branches in place.
Review uncommitted differences afterwards. **Undo** can restore the edits
only if restored paths still match.

| Limit | Action |
| --- | --- |
| No file record | Keep files. Multiple repositories, old messages, an early tool call or over 64 MiB outside history can prevent recording. A hook can change files before capture. |
| Ignored files | Files ignored at capture stay. Current `.git/info/exclude` and ignored ignore files affect matching. Git line-ending conversion can change restored bytes. |
| Restore or undo refused | Resolve unfinished Git operations, submodules, filters, conflicting paths, ignored blockers, line endings or concurrent writes. Check the 64 MiB change limit and 4 MiB rule-file limit. Otherwise keep files. |
| Server stops mid-restore | Check for partial changes. Use **Undo**, verify files, then retry. |

### Side questions

**Anyone who can view the session can read the answer.** Side questions
can use paid credentials without appearing in session cost. In **Chat**,
send `/btw Which tests failed?`. Look for the answer in **Side questions**.
The question runs separately without tools. It cannot inspect live files.

| Agent | Context and account |
| --- | --- |
| Claude Code | Saved conversation. In Standard, the launch model or CLI default can differ from the current terminal selection. |
| omp 19.2.0+ or pi 1.1.0+ | Separate process with tools disabled. |
| Other or overridden agents | **Ask my Assistant** sends context to your own [Claude Code Assistant](assistant.md#first-use) using your login. Review the preview each time. Cancel to keep the draft. |
| Shared context | Earlier side questions and answers. Enhanced can include messages, plans, reports, background work and recent tool output and code. Standard includes task, sent messages and report. Snapshots omit thoughts, attachments and terminal captures. |
| `A side question is still being answered.` | Wait for the current answer. Anyone allowed to message can ask without taking control. |

## Switch to a different agent

Switching stops the turn. Switching back starts another conversation.
The new agent can read existing files and workspace context. Only the
owner can switch in a running Enhanced session using their home and default
login. Start separately for child sessions, restricted sandboxes, named
logins or incompatible VM database mounts.

In the controlling tab, choose **More → Switch agent…**. Check the target.
**Carry over context** shares the brief described above, with up to
2,000 characters per text. It excludes unwound prompts, agent replies,
attachments, tool history and system prompts. Leave it off for a fresh start.
Choose **Switch agent**. Check the new default model and effort before
sending work. Chat, branch, files and shell tabs stay. A failure can
restore the previous conversation without restarting the turn.

## Switching a running agent

Switching interrupts the turn, drops pending requests and replaces the
login shell. Save work there first. The checkout, separate shell tabs,
control and recorded conversation stay. Standard turns leave a gap in Chat.

For Claude Code or omp after the first turn, use **More → Switch to
Standard…** or **Switch to Enhanced…** in the controlling tab.
Check the switch notice and destination view. A switch can fail if
the terminal cannot inherit a required variable. Check the previous
mode and resend messages marked `not_sent`.

On your computer, with no conflicting control, use
`cloudfield session switch ID --mode enhanced`. For `the agent's ACP
server is not installed`, install Enhanced first. Background cannot switch.

## Background sessions

Background takes one task. At exit Cloudfield tries to commit and save
the workspace branch and removes the sandbox. Save anything you need
outside temporary storage. On your computer, run `cloudfield agent list`.
Replace `AGENT` with the name of your coding agent and `app` with your workspace.

```sh
cloudfield session "Summarize the tests" --workspace app --agent AGENT --mode background
```

Check `cloudfield sessions ID` for `completed` or `failed` and read the reason.

| Situation | Behavior |
| --- | --- |
| ACP installed | Codex, omp, OpenCode, Copilot, Gemini and Cursor use it. A rejected model or effort can end the task. Others use direct commands including `claude -p`. |
| Approvals | Eligible ACP requests get a single allow by default. Other permission requests can be refused. With Ask, answer once in **Needs you**. No persistent choice from an answer. |
| Recovery | No composer or mail wake. Server restart can prompt continuation. Failed restoration can end the task. **Resume** reopens ended work as Standard. |

## Spare sessions

On VM servers a spare is a prepared sandbox with an agent but no open
conversation. It can consume memory before launch. Check **Spare sessions**
in server settings and **Other sandboxes** under **Insights → System**.
Before the agent gets your task, Cloudfield renames the spare’s branch
and records the session branch in `git config cloudfield.branch`.


| Question | What to check |
| --- | --- |
| Why a fresh launch? | Spares match your own default account, workspace, agent, permission, limits and sandbox configuration. Extra repositories, nondefault starts, linked issues, waiting launches and some model or effort choices exclude them. Child sessions with setup scripts need fresh launches. |
| What could be stale? | A process can read settings before launch. Check model and configuration, especially after edits. The launch checks the base commit. Other remote-tracking refs can be older. Fetch before relying on them. |
| Who can use it? | A spare stays with its member and permission tier. No task or conversation passes between launches. An unclaimed checkout is discarded without saving. |
| How many? | Normally two per kind, three for two hours after launches within ten seconds. Up to twelve per member subject to the server cap. Opening **New session** can replenish earlier choices. |
| When does memory return? | Waiting VMs pause CPUs and retain memory. Compatible paused spares can survive restart. They expire after eight hours without demand or earlier under pressure or access changes. `--vm-unload-after` doesn't unload them. |

## Instructions and the session log

Check `session instructions:` in the timeline to see how the agent got
its [instructions and memory](harnesses.md#agent-instructions-and-the-team-memory-brief).
Cloudfield appends them when it opens or restores a conversation. It
doesn't edit your project or your agent's settings.

| Timeline | Agent | How it works |
| --- | --- | --- |
| `system prompt` | Codex and any ACP adapter advertising `sessionCapabilities.systemPrompt` | ACP `systemPrompt` in `append` mode, alongside your instructions |
| `system prompt` | Claude Code | The Claude adapter's own append option when it doesn't advertise the ACP option |
| `instructions file` | OMP | A session extension adds the file to the system prompt each turn, keeping your `APPEND_SYSTEM.md` |
| `instructions file` | OpenCode, Copilot CLI | An extra instructions file loaded through `OPENCODE_CONFIG_CONTENT` or `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` |
| `first message` | pi, Gemini CLI, Cursor CLI and other adapters without an append route | With the task, or with the first user message or mail if there is no task |

System prompts and instruction files survive compaction. The file route needs a live
session directory; helpers with a copied directory use the first message
instead. Custom commands get no agent-specific flags or files.
Codex and Claude Code can keep the previous instructions on resume
until the next compaction. Start a new conversation to apply changes now.
A queued first message keeps its instructions across a VM save.
The first message can disappear during compaction. Recover with
`cloudfield-internal skill` and `cloudfield-internal memory brief`.
The session log shows your message without the added instructions.

The server retains `<data-dir>/transcripts/<run_id>.items.jsonl`
without an age or size cap until [session deletion](privacy.md#deleting-your-data).

## Limits

Agent and tools share the sandbox. A build can exhaust memory.
Codex subagents appear as `spawnAgent` calls without nested work.
Their permission requests belong to the session. For `Codex dismissed
questions that could not be recorded for you to see`, inspect the
warning and ask for the questions again. Capture it before restart
or another turn clears it.

[Launch from the CLI](agents.md#6-launch-the-first-session) ·
[Standard terminals](terminal.md#session-control) ·
[Dictation](dictation.md)
