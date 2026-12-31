# Terminals
If you use Cloudfield, open a shell, control an agent or recover its output.

## Open your environment

Your environment is your persistent shell on the server. On your computer, run

```sh
cloudfield terminal
```

At the prompt, run `pwd`. You should be in your home. In another local
terminal, run `cloudfield terminal status`. Look for `running` and `main`.

| Task | Action and check |
| --- | --- |
| Open another tab | On your computer run `cloudfield terminal --tab t2`. Check for `t2` in the status. You have six tabs including `main`. |
| Use the dashboard | On a phone, open **More → Environment**. With a keyboard, press `g` then `e`. **Starting your environment** gives way to the prompt or a server error. Use **Add terminal tab** for another shell. |
| Leave a shell running | Close its tab to detach. Reopen to restore output and terminal modes. Exiting a shell closes its tab. **Exiting `main` stops the environment.** |
| Stop all tab processes | You keep your home, saved image and unsaved changes. Choose **Stop…** or run `cloudfield terminal stop` locally. Check for `stopped`. Reopening starts the sandbox again. |
| Mouse movement prints text | Run `reset` at the prompt. A new shell keeps scrollback but resets screen modes. The default prompt in new environments also clears mouse reporting. |

### Run one command

On your computer, quote the whole command to defer shell expansion to the
server. This starts a stopped environment. Interrupting the client can leave
the command running.

```sh
cloudfield terminal exec 'echo "$HOME" && uname -sm'
```

Check for your remote home, operating system and architecture. The login
shell joins arguments with spaces. It gets no terminal or input. You get
text output and the command's exit status. Invalid UTF-8 becomes `�`.
Client errors exit 1. Both limits below discard all output.

| Error | Recovery |
| --- | --- |
| `cloudfield: rpc error -32603: terminal exec: the command passed the 10m0s time limit` | The timeout kills the command and targets its process group. Check for surviving work. Use a tab for longer jobs. |
| `cloudfield: rpc error -32603: terminal exec: exec output: output passed the 1048576 byte limit` | Check whether the command still runs. Redirect output to a file to keep stdout and stderr together below 1 MiB. |

## Session control

A session runs an agent on one task in a sandbox. In a Standard session,
choose **Terminal** to see the agent. **Chat** shows messages, notes and tool
calls. Use `[` and `]` to switch. [Enhanced sessions](enhanced-sessions.md)
have **No agent terminal**. Their Terminal panel offers [shells](#session-shells).

1. Check the toolbar before typing. Only one client can write. On desktop,
   opening your own Terminal requests control automatically when free.
   Phones and other members start by watching.
2. Choose **Take control**. Wait for **You control**. If someone else holds
   control, **Request control** can interrupt their work. It transfers control
   automatically after ten seconds unless they deny it.
3. Choose **Release** when done. Check that **You control** disappears.

| Situation | What happens |
| --- | --- |
| Someone requests control | For three seconds you see who asks and cannot release. You then have seven seconds to **Accept** or **Deny**. The requester can **Cancel**, press Escape or leave. Denial reads **Your request for control was denied.** |
| **Your other tab controls** | Tabs count as separate clients. Request control or release in that tab. After disconnection only the same tab can reclaim control for 15 seconds. |
| **You can watch this session but not type in it.** | You need [permission to steer](teams.md#roles). Ownership alone does not grant input. |
| Chat | Click the box or start typing to take free control. Tab focus alone does nothing. You can suggest a message while somebody else controls the session. |
| [Subsession](teams.md#subsessions) | Parent mail stays `held` while you control it. Release or leave the page to deliver it. A lost connection holds it until control expires. |
| **Unread agent mail** | On Standard Copilot, Gemini and Cursor, Cloudfield can type a [wake line](harnesses.md#typed-wake). Connected controllers get 45 seconds to **Dismiss** or **Type it now** under **Details → Needs you** or in Chat. Dismissal leaves mail unread. Finish input with Enter and wait for quiet output. Automatic typing also needs ten seconds without input. Subsessions wait instead. |

Turning on **Protection** releases control, even if an admin is typing.
Only admins and the session owner with the collaborator role can steer
the session and take control again.

Cloudfield immediately cancels pending messages from anyone who can no
longer steer, including messages waiting for startup or the next turn.
Check **Cancelled** for the reason. Cloudfield checks permissions again
at delivery. Messages the agent already accepted stay **Sent**.

![The control request dialog with Deny focused](media/terminal-takeover-dialog.webp)

### Attach from your computer

Replace `SESSION_ID` with the session ID.

- To watch, run `cloudfield attach --read-only SESSION_ID`.
- To type, run `cloudfield attach SESSION_ID`. It takes control if free.
  If you lack permission to steer, you can only watch.
- If you see `attach refused: session control is held by another client (use an explicit takeover request)`,
  choose **Release** in the controlling tab or ask its user to release
  control. Retry or use `--read-only`. The command sends no takeover request.

Wait for replay to finish before typing. Earlier keystrokes are discarded.
Ctrl+C goes to the program. Close the local terminal to detach.

### The Terminal toolbar

| You see | What to do |
| --- | --- |
| **(last known)**, **Connecting**, **Reconnecting** or **Offline** | Wait for the current controller's name before typing. |
| **No sandbox** | **Resume** starts a sandbox on the branch or uses a [kept checkout](failure-handling.md#a-kept-checkout). A keystroke can also start one unless paused or the last start failed. Wait for **Sandbox starting** to clear. |
| **Closing / read-only** or **Sandbox removed / read-only** | Read history. Resume an eligible ended session to work again. |
| **Terminal tools** | Find, copy, paste, upload an image or change text size here when controls do not fit. **Captures…** is available in sessions. |

### Messages and notes

**People watching can see your draft**, including text present when they
join. Keep secrets out. Previews exclude attachments, `/btw` side questions,
drafts over 64 KiB and direct terminal input. Previews stay out of agent
input and history.

1. In **Chat**, check the terminal for questions first. A message can answer
   an unreported prompt, including a Claude Code permission prompt.
2. Write your message. Use Shift+Enter for a newline. **Attach files** or
   drop files to add them. Check the names. [Uploads persist](#paste-or-upload-an-image).
3. Press **Send**. Check the row. **Sent** confirms the write or agent
   acceptance. Check the reply to see whether the agent acted.

| State or task | What to do |
| --- | --- |
| Preview | Expand any of three visible drafts. Use the avatars to find more. **Hide** and **Show** change only your view. The latest edit across tabs wins. Sending or clearing removes the preview. |
| **Sent** | The controller's messages go directly, including during reconnects and through connectors. An owner can take free control first. Standard terminals receive text then Enter, or one bracketed paste then Enter 200 ms later. |
| Countdown | Other messages wait 45 seconds. Use **Take control to decide**, then **Approve** or **Deny** in Chat or **Details → Needs you**, even for your own message. Taking control alone leaves the timer running. Silence approves. Approved suggestions can join an [Enhanced turn](enhanced-sessions.md#the-composer). |
| **Not sent** | `agent prompt was not sent: the agent is waiting for an answer in its terminal; answer it there, then send the message again`. An immediate refusal keeps the draft. Copy delayed refusals from the row. If Claude Code lost the answer event, start and finish a main turn in Terminal. Interruptions and background work do not clear it. |
| **Not sent** during terminal input or pause | Finish or clear the terminal draft and press Enter, or resume the paused session. Then resend the message. Up and Ctrl+P can recall a prompt and count as a draft. Home, PageUp, Shift+Tab and Ctrl+O alone leave draft status unchanged. |
| Managed Standard Codex | Allow up to 120 seconds from agent start for startup messages, even across server restarts. Messages, wakes and reminders use the app-server connection to start or steer a turn. |
| Choosing a conversation | Keep one main Codex conversation. A failed turn counts. Side chats and subagents do not. |
| `Cloudfield could not identify one main Codex conversation in this session` | Keep one conversation. An unused `/new` conversation can stay loaded. Archive it under `/agents` or restart Codex. Wait a minute before resending. |
| **Delivery uncertain** | The reply may be lost. Check the conversation before retrying. **Denied** and **Cancelled** mean the message did not go through. |
| Starting, protected, closing or finished | Read the composer for the reason. Wait for startup or ask the owner about access. An outcome alone leaves an interactive session open. **Close** ends it. |
| **Changes → Send to agent** | Your diff comments travel together under the same rules. |
| CLI on your computer | `cloudfield message --attach shot.png SESSION_ID "match this layout"` prints delivery, a queue receipt or a refusal. Text is optional with attachments. Repeat `--attach` up to eight times. Standard agents get file paths. |
| CLI flags | Put `--attach` and `--steer` before the id. Steering joins an Enhanced turn and has no effect in Standard. Later flag words are refused. Quote the entire message or use `cloudfield message SESSION_ID -` for literal flags, especially a lone flag or leading `--attach=` or `-attach=`. |

#### Notes for people

**Details → Notes → Add a note** keeps text out of agent input. Type `@`
and pick someone with Enter or Tab. Check their name has their color.
Press **Add note** and check the note appears. Use **Retry** if **Show older**
fails.

| Task | Check |
| --- | --- |
| Mention someone | Only people with access appear. Match accents. Whole names take precedence over unique first names. Editing the name or pressing Escape can leave plain text without a mention. |
| Read a mention | Open **Needs you → Mentions**. **Open** jumps to the note. Reading, marking read, completion or deletion clears it. Check [notifications](networking.md#notifications). |
| Include the agent | Use the [Enhanced composer](enhanced-sessions.md#the-composer). |

### Send notes on a capture

With [`assistant-actions`](assistant-actions.md), you can send one message
about a retained terminal or browser screenshot. It includes pin positions
in pixels from the top left, your text and capture details. Cloudfield omits
the page address. Only a person with messaging access can send it.

1. Open **More → Captures…**, open the packet and choose **Annotate**.
   Check for **Notes on this capture**.
2. Tap the picture. Write beside the numbered pin. Drag or use arrows to
   move it, Shift for ten pixels. **Delete** removes it.
3. Choose **Send to session**. Check **Sent** or **Queued** with **Open session**.

| Problem | Recovery |
| --- | --- |
| Cannot place a pin | Swipe pans. Use **Add pin**. Keep up to 20 pins inside the image with 1–500 bytes each. You can send a **Note for the session** up to 2,000 bytes alone. |
| `run.capture.feedback: capture <id> is not retained in this session` | Choose a retained capture in an open session. **Not sent** keeps pins for retry. |
| **Delivery uncertain** | Check the session first. Undoing edits can restore the same uncertain receipt. |

## When the agent exits

**Stop typing until you see `[cloudfield] the agent exited`.** A login shell
takes over in `/workspace`. Cloudfield discards input until 750 ms of quiet
or five seconds total. Delayed messages can still reach the shell.

**Starting the agent ends this shell and its background jobs.** Move long
jobs to [session shells](#session-shells) first.

1. Open **Terminal**. Check **Agent not running** for the exit reason. Quit
   any foreground program and get control before replacing the shell.
2. Choose **Resume** to reopen the recorded conversation. Check that the
   agent runs and waiting messages arrive in order.
3. If no resume command or conversation exists, **New conversation** starts
   fresh. Check the timeline for the previous id and the terminal for startup
   errors.

| Situation | Action and check |
| --- | --- |
| CLI on your computer | `cloudfield sessions --needs-you` lists stopped agents. `cloudfield resume SESSION_ID` says whether it woke, unpaused or restarted one. For a fresh conversation use `cloudfield session conversation SESSION_ID new` after unpausing. |
| Paused or sleeping | Resume can just unpause when recovery is unavailable. Automatic unpause leaves the shell alone. **Open the shell** wakes a sleeping session. A disk restart follows the rules below. |
| **Waits for the agent** | Messages survive server restart and wake nothing. **Take back** restores your draft. Agent mail waits too. Closing first yields **Not sent**. |
| **Terminal in use** | A manually started agent in any shell or SSH gets no Cloudfield messages, status tracking or recorded conversation. Quit it before resuming. |
| `vim runs in the agent's terminal, and starting the agent would end it; quit it there first` | Save and quit. Cloudfield also refuses replacement while the agent runs or another member controls the session. |
| `the agent's terminal exited with code <n> as it started; the Terminal tab shows its output` | Read the error there. The shell and recorded id remain available. Use **Start a new conversation** if the conversation is gone. |

### After the sandbox starts again

A VM restarting from disk or a [resumed session](failure-handling.md#resuming-an-ended-session)
needs a recorded conversation and a resume command. Otherwise you get a
shell and the reason. An ended Background session returns as Standard
without rerunning its task.

| Condition | What to check |
| --- | --- |
| New sandbox | Read `This session now runs in a new sandbox.` in Terminal or the timeline for checkout state and losses. Conversations in an isolated home can disappear with the old sandbox. Look for the old id on the timeline. |
| Shared home | Conversation lists can include other sessions in `/workspace`. Select by id. Manual commands below can bypass approvals. Use them only if you trust the checkout and accept that risk. |
| Claude Code, Codex, oh-my-pi | Cloudfield can pass the waiting message and new sandbox notice on resume. Check delivery after startup. Manual forms in the sandbox are `claude --dangerously-skip-permissions --resume ID`, `codex resume ID` and `omp --auto-approve --resume=ID`. |
| OpenCode | Without a recorded id you get a shell. Use the agent's session list and `opencode --session=ID`. |
| Other agents | Check **Agent not running** for a recorded id and consult your installed agent's help for manual recovery. |
| [48 hours idle](failure-handling.md#idle-release) | Release commits work to the branch and stops processes. Manual agents and agents without [status reporting](harnesses.md#status-reporting) can lose running work. Type in Terminal to keep it active. A key, message or **Resume** can start a new sandbox. A stopped agent stays stopped and its messages wait. |

## Session shells

A session shell runs alongside the agent in its sandbox. In a running or
needs-attention session, choose **+ Shell**. Check for **Shell 1** and your
control indicator. Resume a paused session first.

### Who can type in a shell

| Controller | Action |
| --- | --- |
| Nobody | Your first keystroke takes control. Watching alone leaves control free. |
| Agent or teammate | Check the name before confirming **Take control**. The agent cannot take a shell from a person. Its own tabs say **Started by the agent**. |
| Assistant | An [approved card](assistant-actions.md#session-terminals) can use a free shell for up to two minutes. Taking control ends its steps. |
| You | **Release** affects only this shell. Leaving Terminal releases it. Switching tabs or closing the page lets control expire after 15 seconds. |

### Close a shell

**Stop shell** ends the process, even if someone else controls it. Check
the name before confirming. To keep it running, close the tab and choose
**Hide, keep running**. Check for **1 hidden** and reopen with **Show Shell 1**.

| Limit or state | What to do |
| --- | --- |
| `shell limit reached: people have 4 shells running in this session; stop one to start another` | Hidden shells count. Stop an unused one. Agents have four separate slots. |
| **Shell 1 exited** | Read the exit code and save needed output before replacing the tab. |

## SSH and editors

**Use OpenSSH 9.6 or newer, or a build patched for CVE-2023-51385.** A crafted host
name in a link or submodule can run a local command on vulnerable clients.
Check `ssh -V` first. See [SSH security](security.md#ssh-into-a-session).

**SSH commands and their background jobs stop on exit or disconnect.**
If a subsession shares a paused VM, cleanup waits until the VM resumes.
Use a session shell for long jobs. On your linked computer, this rewrites
`~/.ssh/cloudfield_config` and adds an
Include at the top of `~/.ssh/config` if needed.

```sh
cloudfield ssh-config
```

Look for `wrote` and the file path. Replace `SESSION_ID` with your live
session id on the linked server. On the same computer, run

```sh
ssh SESSION_ID.cloudfield pwd
```

Check for `/workspace`.

### Editors

Check your editor's Linux requirements first. Its remote server may need
glibc, outbound access and a writable home. Files installed in the
launcher's home can persist across sessions. Reconnecting can restart the
editor server and lose terminal jobs.

On desktop, choose **More → Open in editor…** in a live session. Pick VS
Code, Cursor or Zed. Check the editor opens the session checkout.

### Who can connect

You need permission to steer and a running or needs-attention sandbox.
The session must use your own agent account. The server normally rechecks every
three seconds. Lost permission or repeated check failures close access.
Check **Activity** for **Connected over SSH**.

| Option or limit | Behavior |
| --- | --- |
| Host | Rerun `cloudfield ssh-config` after moving the client. It records a binary path, including `cloudfield.exe` on Windows. Without config use `cloudfield ssh SESSION_ID`. |
| Command | SSH opens a login shell or uses `bash -c` with `sh -c` fallback. SFTP and modern SCP use checkout-relative paths. `scp -O` and rsync require remote programs. |
| Forwarding | `-L`, `-D` and `-W` reach only session loopback (`localhost`, `127.0.0.1`, `::1`). Remote, agent and X11 forwarding are refused. |
| Limits | Eight connections per member per session, 16 total. Each takes ten session channels and 64 forwarded connections. Close unused ones first. |
| Pause and release | Pause freezes connections and refuses new ones. An idle connection cannot prevent sandbox release. Resume the session and reconnect. |
| `session not found` or `does not name a session` | Check the linked server and id. Use lowercase letters, digits and hyphens. |
| `session is protected: only its owner or an admin may steer` | Ask the owner or an admin. Read the Cloudfield error above SSH's connection failure. |
| `start the port forwarding relay: the helper exited 125` | A session keeps its original helper. Launch a new one for added features. |
| `not linked` or `Could not resolve hostname` | Link your computer first. Check the hostname and rerun `cloudfield ssh-config`. |

## Sign in to agents and set up GitHub

On **Agents**, review the displayed command before running it in your
environment. Check [agent sign-in](environment-home.md#set-up-an-agent)
or [GitHub access](environment-home.md#connect-github). Login state stays
in your home. [Save the environment](environments.md#save-the-environment)
after installing system tools.

For CLI browser callbacks, run `cloudfield forward terminal PORT` on your computer
before opening the printed URL. Substitute the callback port. Device codes
such as `gh auth login --web` need no forwarding.

## Keys and touch screens

| Task | Keys or controls |
| --- | --- |
| Copy | Ctrl+Shift+C or Cmd+C. Ctrl+C copies a selection or interrupts without one. Outside a text field, page selection takes priority, then the last selected terminal within the active tile. Hold Shift while dragging in a mouse-aware app, Option on macOS. |
| Paste or find | Ctrl+V, Ctrl+Shift+V or Cmd+V. Ctrl+Shift+F searches. Enter advances, Shift+Enter goes back and Escape closes. |
| Resize | Ctrl+= and Ctrl+- adjust 8–32 px. Ctrl+0 restores 12 px. The size persists. Drag the environment terminal's top grip during sign-in. |
| Phone | Take control, then tap the terminal or **Show keyboard**. **More keys** includes function keys. Tap Ctrl or Alt once for the next key, twice to lock and again to release. |
| Fit and copy | **Fit to width** shrinks to 7 px. Pinch or use **A+** and **A−** to resize. Swipe to pan. **Copy screen** copies visible text, joins wrapped lines and trims padding. |

## Paste or upload an image

**Uploads stay in your home across stops and resets until you remove them.**
Use only files you intend the session to access.

1. In a connected terminal you control, choose **Terminal tools → Upload
   image…**. Check the preview. A local path pasted as text cannot upload a file.
2. Choose **Upload and insert**. Review the quoted path before pressing Enter.

| Limit or error | Action |
| --- | --- |
| Images | Use PNG, JPEG, GIF or WebP up to 8 MiB. Cloudfield checks the bytes. Message attachments allow eight files, other types up to 64 MiB each. |
| `Pasting image failed: take control of this terminal and wait for it to connect, then paste again` | Wait for input access. While image upload is unavailable, **Paste** can use clipboard text only. |
| Remove files | The recursive command deletes a whole directory. Check the generated name first. In the home that holds the upload, substitute that exact name without wildcards. Use `rm -- "$HOME/.cloudfield/terminal-images/NAME"` or `rm -r -- "$HOME/.cloudfield/terminal-files/DIRECTORY"`. |

## Scrollback and history

Scroll up or press PageUp, Shift+PageUp inside a full-screen app. You see
recorded lines, which may overlap the live screen. Input and paste stop.
Find searches loaded pages. Press End for **Back to live**.

| Task on your computer | Result |
| --- | --- |
| `cloudfield logs SESSION_ID` | Last 200 terminal lines or Enhanced conversation entries, including thoughts, plans, requests, tools and notices. Earlier Enhanced history in Standard precedes `[terminal output]`. `--limit N` caps each part. |
| `cloudfield logs SESSION_ID --follow` | Read-only Enhanced stream until session end. Updated tool, plan and request states print again. Check `cloudfield sessions SESSION_ID` to answer. Use read-only attach for Standard. |
| `[conversation reset]` or `[conversation skipped]` | The conversation restarted or the stream fell behind. Increase `--limit` for missed lines. Expired output cannot be recovered. |
| Retention | Closing, archiving or reclaiming a checkout keeps terminal recordings. Deleting the session or terminal removes its recording. |

### Saved VM console

Treat the console as private. Guest programs can write to it. After an
unexpected VM stop, the owner can run `cloudfield logs SESSION_ID --console` on
their computer. Look for the last 64 KiB. Add `--limit 50` for the last
50 lines. You cannot follow it.

A new sandbox can leave the log available for seven days. Another VM loss
replaces it. Session deletion removes it. For Docker or missing output,
[check the cause](failure-handling.md#why-a-session-stopped).

### Export a session

**Check the file for sensitive output before sharing.** Choose **More →
Export session** outside Android. Look for `SESSION_ID.md`. You can export
a live, finished or failed session.

| Content | What survives |
| --- | --- |
| Session details | Title, id, workspace, branch, agent, status, reason, pull requests and export time. Only the current mode contributes content. |
| Standard or Enhanced | Recorded terminal lines or messages, tools, diffs and notices. Long tool output keeps the last 20,000 characters. Long diffs keep the first 20,000. |
| Omissions | Images and base64 tool data become labels. Enhanced thoughts, plans, questions, permission requests, attachments and tool inputs are omitted. |

## Reconnect after a server restart

Wait for the screen to return. If the dashboard cannot continue replay, it
shows the current screen. Finished sessions stay read-only until resumed.

| Situation | What to check |
| --- | --- |
| Session shell or agent-started terminal | A keeper is a process that holds the terminal open. If one is running, wait for reconnection after recovery or unpause. |
| `truncated` | Only the newest 1 MiB is available for replay. Check the command’s result before retrying. |
| Lost connection | Return to the same browser tab within 15 seconds to reclaim control. An agent can retain control of a running shell. Control ends when the terminal exits or the session closes. |
| Input timed out | Check the output before typing again. Part of your input may have arrived. The keeper drops the rest or the server reconnects if it gets no confirmation within two seconds. |
| `reattach to the terminal's keeper: <error>` | Try the next terminal action to reconnect. |
| `start the terminal keeper` fails | The command may still be running. Check before retrying. |
| `PTY unavailable after recovery; execution was not reattached or restarted` | The shell can still run without input or output. Stop it before starting another. |
| Docker `live-restore` | If the helper still tracks the process, stop it normally. If the container stopped, remove the exited tab without taking control. |
| `execution control unavailable` | Jobs may still run and **Stop** can fail. Closing or completing the session freezes or stops jobs with the sandbox. The lost terminal keeps a slot until the container stops. |

A server restart preserves unsaved environment changes. If a command
exits while the server is offline, the keeper can retain its exit status
for up to 31 seconds, including time to collect output. Background jobs
can keep running during that time. If you lose the terminal, check the
result before starting another command.

## Limits

See [environment commands](#run-one-command), [shell slots](#close-a-shell),
[SSH limits](#who-can-connect) and [upload limits](#paste-or-upload-an-image).
