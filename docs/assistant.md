# Ask the Assistant
As a collaborator or admin, find sessions that need your reply and check what your Assistant does for you.

## First use

A session is your coding agent working on a task. You can ask before you add a
workspace (a repository you work in). Your Assistant acts as you. Your
messages and the material it reads can go to the agent provider and count
against the account you use here. [Check what Cloudfield stores](privacy.md#the-assistant).

1. In the dashboard, select **Assistant**. Look for **Needs setup**.
   Signing in for sessions leaves the Assistant signed out.
2. Starting sign-in stops a running Assistant and deletes that agent's
   previous Assistant login. Choose Claude Code or Codex for the Assistant
   and select **Sign in**.
   Select **Open sign-in page**. For Claude Code, enter the returned code
   in **Paste code** and choose **Send**. For Codex, copy the code from
   the sign-in terminal to the sign-in page.
   Check the result in the terminal. Choose **Done** after it exits.
3. To keep approval checks, choose **Ask before acting** if prompted.
   If you see **How I work**, choose **Ask me everything** and save with
   **Ask me about everything**. Check the saved choice in **Settings →
   Assistant**. When available, the Assistant’s own [shell and file
   tools](#shell-and-file-tools-never-ask) run without asking.
   [Check what else can run without asking](#what-it-can-do).
4. Enter “Which sessions need my reply?” Choose **Inspect → Raw JSON**.
   Check the page and attachments. Remove anything you want to omit.
   Press Enter. Compare the reply with **Needs you**. The first start
   verifies your account.

## Approve an action

An approval card shows a proposed call, its parameters and expiry.
Approving runs it as you, even if you stopped the conversation's turn
(the work on one message).

1. Open the card in **Assistant**. Check the source, owner, account, target
   and exact change. For a launch, check [the whole task](#what-a-launchs-task-holds).
   Anyone who can view that session can read it.
2. Choose **Approve** for this call or **Decline** to stop it. Check
   **Actions** for the outcome. **Approved, running…** means you still
   need to wait for the result.

## Turn it off

Turning it off ends the current turn, sign-in or install, fails queued
prompts, removes running and spare sandboxes and withdraws unstarted
cards, even approved ones. Check work already underway separately.
Your conversation, sign-ins, settings, rules, grants and watches stay.

Clear **Settings → Assistant → Use the Assistant**. Check that the panel
and shortcuts disappear. Watches the Assistant made go quiet. Prompts,
sign-in and connector requests fail with
`the assistant is off: turn on Settings → Assistant → Use the Assistant to use it`.
The server retries incomplete cleanup on restart.

### What waits when you turn it on again

Turn on **Use the Assistant** to see the same conversation. Send a
message to start it. Check **What resumes (N)** before restoring any
automatic permissions. Revoke unwanted items first. **Resume these**
restores the whole list. Check for
`Resumed: a Pause or a revoked grant still stops what it covers.`

| Server setting | What to check |
| --- | --- |
| `assistant-wake` on | Turning off puts approval rules, grants and auto-approval on hold. Calls they would pass need a card. Only you can resume while the Assistant is on. The hold clears on enabling if there are no rules or grants, even revoked ones, and auto-approval is off. |
| `assistant-wake` off | No active hold. A recorded hold can apply when the server enables the option later. |
| Review from your computer | Run `cfd member assistant resume`. Check every rule, grant version (including expired or revoked), auto-approval and remaining limits. Inaccessible workspaces lose their names. To lift only this hold, run `cfd member assistant resume --digest DIGEST` with the printed digest. Check `cfd member assistant`. |
| `what resumes changed since you looked; review the new list` | Read the replacement list before resuming. A new off/on cycle also invalidates the old digest. Resumes enter the security audit. |

## Open it

| Where | Control |
| --- | --- |
| Dashboard | **Assistant** in the sidebar, top bar or phone tab. A peach mark means a card waits. Viewers cannot send prompts. |
| Onboarding | Select **Ask the Assistant** in the header or the **Assistant** tab on a phone. Closing it keeps your step and task draft. |
| Keyboard | Ctrl+Shift+Space (⌘Shift+Space on macOS), even in terminals, or **Ask Cloudfield** in the command palette. Esc closes the floating panel. Closing keeps your draft. |
| Failed session, check or pull request | Use **Fix this** or the Assistant button. Check the attached target and edit the draft before sending. |

## What it sees

| Check before sending | What goes with the message |
| --- | --- |
| **Inspect** | Current page, workspace, session, view, open file path, timestamps and up to eight recent pages. No file contents, drafts or terminal output in the page details. External connectors do not get the live view. Check file paths and names for private information. |
| **Share the page I am on with the assistant** | Clear it across your devices. Explicit attachments still go. Removing the page chip suspends live sharing until you send or restore it. |
| Attachment chips | Remove with **×**, Delete or Backspace. Up to six references by name or ID. The server drops malformed fields and trims to 4 KiB, dropping oldest pages, then the file path, then trailing attachments. |
| **You moved** | The page sticks when you start typing. Choose which page to send. Name the session ID to override the current or recent page. Check the target again if you navigate during a turn. |

## What it can do

Your permissions apply on each call. Treat text from sessions, files and
web pages as untrusted. It can contain instructions that mislead the model.

| Task | What happens |
| --- | --- |
| Read | No approval for guides, visible sessions and conversations, workspaces, agents, quota, environment status and team memory. Check [progress evidence](connectors.md#progress-evidence) before relying on a success report. |
| Pause or resume | Immediate for your open session with its sandbox. Another owner's session or a restart needing a fresh sandbox always asks. Reopening an ended Background session starts it in Standard. |
| Launch, message, kill, save environment | A card unless [a rule](#approval-rules) or [auto-approval](#auto-approval) covers it. Stopping can commit work to the session branch and remove the sandbox. Read the loss warning before acknowledging a kill. |
| Watch | Creating or updating a watch is usually immediate. Forwarding notices into sessions (`relay_to`) asks for approval, even on resume. Pausing alone does not forward notices. Deleting a watch asks for approval. |
| Other changes | Review cards for mode, protection, archive, handoff, close, discard, pull requests, merges, templates, launch defaults and adding or pinning/unpinning team notes. Discard destroys the [kept checkout](failure-handling.md#a-kept-checkout) and unpublished work. Closing removes the sandbox. |
| Message delivery | After approval, delivery is immediate when you control the session or own it with no controller. Otherwise allow about 45 seconds for the controller's decision. The Assistant cannot present a control lease or mention teammates in messages or room posts. |
| Attribution | Messages and room posts count as yours. Look for the **Assistant** badge or your name with `'s Assistant`. A message lookup returns `from_assistant: true`. Question answers have separate attribution. [Connector attribution](connectors.md#attribution). |

## What a launch's task holds

“Can you fix the login test?” requests work. Ask for discussion only if
you want advice. A clear request can launch immediately under automatic
approval. Check **Actions** even if no card appears.

| Check | Compare |
| --- | --- |
| Task | Goal, constraints, names, numbers, references, saved instructions, each `Assumption:` and any **Reason**. Review the expanded text for templates. Ask to edit before approving. |
| Launch | Workspace, agent, model, effort, mode, [permission tier](security.md#permission-tiers), account and notifications. Check **Matches your saved defaults** and any saved choice it skips. |
| Defaults | Your request takes precedence over launch picks and [saved choices](teams.md#saved-launch-choices). Request a permanent change explicitly. Check the card, then **Settings → Launch**. |

## What it does on a card

The [additional actions](assistant-actions.md) need both `assistant-access`
and `assistant-actions`. Both default off. Check the full card in **Needs
you**. Connector and Assistant listings of needs omit these cards.
Changing a fact the card relies on can stop the action. Disabling a required
option removes its tools and can fail an outstanding call with
`method not found: <method>`.

| Card | What stays possible |
| --- | --- |
| Your turn | The call waits up to ten minutes. **Stop**, disconnection or turn end can stop the wait while the card stays open until expiry. Identical pending requests share a card. |
| Connector turn | Check **via**. The call returns immediately. The card stays open 24 hours. Missing client scope requires a card even with auto-approval. A connector can decline by echoing the card text. Only you approve in Cloudfield. |
| Reload, restart or sign-out | Stored calls survive. Decide on any of your devices. Push **Review…** opens the card. Push **Decline** refuses it. First decision wins. |
| Earlier call no longer waiting | Cloudfield rebuilds it before execution. Changed terms fail it. The result goes into the conversation without waking the Assistant. Pause and resume recheck ownership and sandbox even while waiting. A new session title alone is harmless. |
| **Asked because** | Look for outside text, a teammate's words, an external error, or words crossing sessions. Check these sources yourself. Also check [your rules and private reads](assistant-memory.md#rules-on-approval-cards). |

When the Assistant offers an Environment install, check the package, version,
draft and revision on the card. **Approve once** allows that change. If
validation passes, Cloudfield automatically publishes the draft for future
sessions. Existing sessions stay unchanged. Wait for **Published for future
sessions** on the card. If the change fails, review the draft in Environment.
Choose **Decline** to skip the install. The latest result stays on the card
until you send your next prompt or start a new conversation.

## See what it did

**Actions** lists newest first. Expand reads to inspect sources. Open
the linked session, environment or pull request to check the result.

| Record | Meaning |
| --- | --- |
| **Approved**, **Auto-approved**, **Auto-approved by rule** | Permission recorded before execution. If recording fails the action stops. |
| **Done**, **Failed** | Check the target and exact error. Immediate changes can have only an outcome. **Retry** drafts another request for editable failures. Never assume interrupted work rolled back. |
| **Declined**, **Expired**, **Withdrawn** | Nothing ran. Check the target before using [Ask again](assistant-actions.md#retry-an-action). |
| **Working in the background** | Closing the panel leaves the launched session running. Check [notifications](#notifications). |

## Approval rules

**Always approve …** runs this action and authorizes matching calls
indefinitely. It places no limit on future task or message text.
Only you create a rule on a card. Read the complete button before clicking.
Cloudfield checks rules before auto-approval.

| Rule | Match |
| --- | --- |
| `run.launch` | Your account, workspace, agent, mode, model, effort and permission tier. Blank values match defaults. Extra repositories, fallback accounts, subsession settings, resource limits, cached bases and additional action cards exclude rules. |
| `run.inject` or `run.kill` | Same action on your own sessions in that workspace. |
| `env.save` | Your environment. |
| No match | Messages and stops for other owners, saved preference text and [enforced restrictions](assistant-memory.md#rules-on-approval-cards) still need approval. A removed workspace makes its rule inactive. Account merges keep only the surviving member's rules. |
| Review | **Settings → Assistant → Approval rules** shows the source card, creation and usage. **Revoke** deletes immediately. Check the list again. On your computer use `cfd member assistant rules`, then `cfd member assistant rules --revoke ID`. [Assistant revocation](assistant-actions.md#your-own-settings) needs a card. |

## Auto-approval

Any program running in the Assistant sandbox can call its tools with
the same authority. Misleading input can cause launches, messages, kills
and image saves without review. An acknowledged kill can run immediately.
[Check the risks](security.md#the-assistant) before enabling this.

| Control | Effect |
| --- | --- |
| **Settings → Assistant → Let the assistant act without asking** | Off by default. Confirm to allow launches, messaging or stopping your own sessions and saving your environment. Look for **Acts without asking**. Applies immediately to your Assistant. It cannot change this setting. |
| Exceptions | Other owners' messages and stops, saved preference text and, with `assistant-actions`, launches specifying `branch` or `permission_prompts` still ask. Adding [extra repositories or a Linear issue](assistant-actions.md#questions-and-launches) alone does not require a card. |
| **Approve everything from now on** | Approves this call before asking you to enable the setting. After three eligible approvals Cloudfield can suggest a rule for one kind or auto-approval for mixed kinds. **Not now** delays the latter seven days, then 30, then indefinitely. **Don't suggest again** stops it. |
| On your computer | `cfd member assistant --auto-approve on` skips confirmation. Use `cfd member assistant --auto-approve off` to disable. Verify with `cfd member assistant`. |

### Shell and file tools never ask

With `assistant-sandbox` off, Claude Code uses `bypassPermissions` and
Codex uses `agent-full-access`. Local commands and file changes never
need approval. With it on, [neither tool is available](#with-assistant-sandbox-on).
**Save environment** saves your own [environment](environments.md#install-tools-in-your-environment).
Install there through `cfd terminal` on your computer first.

## Grants and Pause

A grant lets your Assistant act without asking in one workspace.
On your computer, substitute your workspace name for `app`. Look for
`none` or a grant version. Check the ceiling (the admin's limit) and
every Pause. Read the expiry and effective level when shown.

```sh
cfd grant show --workspace app
```

To suspend your grants everywhere, run the following on your computer.
Check `my pause`. Calls that would pass by rule or auto-approval ask too.
While any Pause applies, Cloudfield refuses changes that normally need
no card, including pausing or resuming your session, changing watches
and saving memory or preferences. Use the dashboard yourself.

```sh
cfd grant pause
cfd grant show --workspace app
```

The server option `assistant-carry-answers` is off by default. The commands
below with `ceiling --level`, `pause --workspace` or `pause --server`
require it and a server with `assistant-memory` on or previously used.
Your personal Pause and `ceiling --set` work with the option off.

| Command on your computer | Consequence and check |
| --- | --- |
| `cfd grant set --workspace app --allow observe,answer.questions --expires 72h` | Allows eligible answers without approval. `observe` alone authorizes no action. Only you write your grants. Omit expiry for indefinite access or give an RFC3339 time. Verify the next version with `cfd grant show --workspace app` after each change. |
| `cfd grant revoke --workspace app` | Removes all capabilities there. Rules and auto-approval also stop there until you set a new grant. Connectors cannot revoke. Your Assistant needs your approval. |
| `cfd grant resume` | Restores your unpaused authority. Only you can resume. Neither Assistant nor connectors can set grants, raise authority or resume. |
| `cfd grant ceiling --workspace app --level answer_routine` | Workspace admins cap everyone. Use `--set observe,answer.questions` instead for a capability cap. The highest fully covered level applies. Default ceiling excludes `merge.when` and `directive.broadcast`. |
| `cfd grant pause --workspace app` | Workspace admins stop automatic decisions there. Super admins use `--server` instead for everyone. Use `resume` with the matching flag to lift that Pause. Inspect `paused` for actor and time. Changes to grants, ceilings and Pauses enter the security audit. |

| Answer check | Effect |
| --- | --- |
| `answer.questions` | During a running turn your Assistant may choose a listed option on the first version of a question from your session. A handoff needs [adoption](teams.md#hand-off-and-finish-sessions) first. The session receives the answer by inbox mail naming the Assistant, grant and version. It conveys no consent for releases, credentials or repository changes. A card-approved answer names you. |
| Exceptions | Answer grouped, pictured and person-only questions yourself on a signed-in device. [Replacements need a card](assistant-actions.md#answer-a-sessions-question) with `assistant-actions` on. Without it later versions are refused. Answers interrupted by restart can be uncertain. Check delivery before intervening. |
| No running turn | An attempted action is refused or waits on a 24-hour card. No automatic permission passes it. |
| `the grant is at version 3, not 2` | Read it again before replacing. For `the workspace's ceiling does not allow <capability>` reduce the request. Only the two capabilities above are directly grantable. |

### What your Assistant does on a session

With `assistant-carry-answers` on, carrying applies to a session and its
subsessions. Read the line below the session header after each change.
Only you see it. Check **Settings → Assistant → How I work** for exceptions
and history.

| Choice | Check first |
| --- | --- |
| Setup | Requires `assistant-memory` on or a server that previously stored memory or rules. **Use defaults for now** can authorize **Carry it end to end**, subject to caps. Closing sets no level. Both can bring setup back. Pending cards and notifications defer it. Existing members can **Review how I work** or **Keep current settings**. Only you save setup from the app on a signed-in device. |
| **Review all answers** | Check ask-first topics in **Settings → Rules**. Edited or retained restrictions stay there. Reload if another change intervenes. With memory off only the level changes. Check **Ordinary sessions** for agent and login limits. Repository limits can appear at launch. |
| **Change** | Levels are `ask_everything`, `answer_routine`, `keep_moving` and `carry`. The choice spans accessible workspaces, including new ones at your next session there. Explicit capability grants and revocations survive. Saving the same level preserves grants. Workspace limits can lower what runs. |
| Automatic answers | Choosing a level alone still leaves questions for you. An explicit `answer.questions` grant can let the Assistant answer eligible questions. It cannot approve permission requests. **Ask me first on this one** and **Take over** stop automatic answers across the tree. Check **Let it answer** or **Carry it again** before returning control. |
| **Carry this one** | An ordinary running session can keep your GitHub login and merge access until restart. During that time the Assistant can use only the session's own default. Check the line again after restart for restrictions on merges and answers. A continued branch or pull request needs a fresh branch to carry. |
| **Let this one merge** | Permits merges for the tree. **Stop merging** restores requests. Check for **may merge** or **cannot merge**. If carrying is disabled, existing carried sandboxes stay restricted and merge requests go to **Needs you**. |
| Pause | Check your Pause, all affected workspaces (including extra repositories) and the server. Clear each Pause separately. Follow each resume command shown. Answers return to you. |
| `Not known until this session is read again` | Choose **Read again** before retrying. Another device or controller can invalidate the change. Mark changes and allowing merges need a signed-in device. You can still stop merging. |
| `set up your Assistant first` | Complete setup. Raising your level or an admin limit and lifting a scoped Pause need a signed-in device. The tailnet dashboard only offers your level and lower ones. |
| `carrying is not switched on on this server (assistant-carry-answers)` | Ask the admin to check that `assistant-carry-answers` is on and `assistant-memory` is on or was used before. Otherwise use capability grants and ceilings. You can still lift existing scoped Pauses. |

## While you are away

| Server option | Behavior |
| --- | --- |
| `assistant-wake` | Requires `assistant-sandbox`. After your first message, questions, permissions, stalls and requests for help can start separate Claude Code turns. A failed card does not. Limit ten minutes each and 100 per rolling day. Messages can wait. Logs stay in `one-offs/` for 30 days. |
| One-off turn | Its pick and reason are recorded. The pick itself sends no answer. Check **Needs you** and [carried decisions](#what-your-assistant-does-on-a-session). Other actions on that session need approval. Other targets or ambiguous needs can be refused. |
| Stops | Off, a hold, personal Pause, revoked workspace grant, expired sign-in or exhausted usage can prevent starts. Off, personal Pause and revocation also stop active turns. Scoped Pauses prevent picks there. |

## Notifications

| Watch | What to expect |
| --- | --- |
| **Settings → Watches** | Launch, reopen and messaging create an [Assistant watch](watches.md#assistant-watches). Check the conversation for creation errors. Pause it to silence it. It ends at final state, deletion or 14 days. |
| Permission, non-Background question or form, block or failure needing you | Check **Needs you**, badges, toasts and device notices. Existing needs, duplicate pushes and waits for agents, CI or processes stay quiet. |
| Finished, stopped or closed | Check the conversation. Set a separate [watch](watches.md) for a completion alert. |

## Conversations

One conversation follows you across devices and restarts. **New
conversation** withdraws open cards, deletes the current log and queue
(including stored replies) and clears the Assistant home except sign-ins.
It keeps installed adapters and does not undo actions. Check running work
before confirming the reset. Later results from the old conversation
can be absent.

### The queue

| Control | Effect |
| --- | --- |
| Enter, Shift+Enter | Send or insert a newline. Check origin chips on the last 50 messages. The server identifies connector traffic. App device labels confer no authority. |
| **Queue**, **Remove** | Up to five waiting messages run in order, even after restart. Remove unwanted ones before stopping. **Not sent** shows the error. **Retry** restores text when ready. **Dismiss** clears the failure. |
| **Stop** | Cancels the active turn only. The next starts. Retry if `assistant.cancel got no answer within 10 seconds`. |
| `assistant.prompt got no answer within 60 seconds` | Retry with **Send**. Cloudfield reuses the request key to avoid duplicates. |

## Side questions

For agents without native side questions, **Ask my Assistant** shares the question and answer with session viewers.
Enhanced sessions can send recent code and tool output too. Review before
approving each [side question](enhanced-sessions.md#side-questions).
Start a Claude Code Assistant conversation first. The question uses your verified Claude Code login in a clean, tool-free sandbox
without changing your conversation or agent. Wait for a busy Assistant
to finish. Prompts may wait behind the answer.

## Preferences

A preference is a personal instruction you ask the Assistant to keep.
With `assistant-memory` on, see [memory and rules](assistant-memory.md)
for automatic writes and restrictions. Otherwise use this table.

| Task | Check |
| --- | --- |
| Say “remember that I prefer table output” | Look for **Saved** or **Updated**. An [additional read](#what-it-reads) can require approval. Only your exact latest words qualify. Use 3 or more words and 12–500 characters. Maximum three per message, 200 stored. Check existing entries on `already remembered as preference <id>`. |
| Avoid pasted text | Secret detection, quoted paragraphs through the next blank line, fenced blocks and indentation of four columns or more can prevent saving. Tabs advance to multiples of four. |
| Scope | Private to you on this server, across workspaces or for the shared page's workspace. Sessions, teammates and connectors lack direct access. Current requests win. Preferences confer no merge, push or approval permission. No automatic import of agent memories or past conversations. |
| **Settings → Memory** | Edit or forget there. Assistant deletion requires a card even in temporary chats or when disabled. **Undo** restores previous text as a Settings edit. For `changed since you saw it` reread first. Check [what remains](privacy.md#assistant-preferences). |
| Disable or use **Temporary chat** where available | Stops preference reads and saves. The Assistant gets instructions to disregard previous preferences. Temporary mode ends at **New conversation**. |
| **Export…**, **Import…** | [Exports](privacy.md#portable-export) include disabled preferences and your notes. Inspect each before adding it as yours. Check **Imported** and enabled state. On your computer use `cfd export` and `cfd import FILE`. |

## What it reads

The following tools need [`assistant-access`](server-admin.md#server-options).
Connector turns cannot use them. After a read returns text, even an error
or a reply lost on disconnect, expect approval for every action in that
conversation. This includes watches, pauses and saved preferences.
[Memory writes and rule requests](assistant-memory.md#what-the-assistant-writes)
have separate restrictions. A wholly refused read returns no text.

After restart Cloudfield treats a resumed conversation as having read
content with access on. With access off, a recorded call still counts.
Queued connector prompts can fail too. With `assistant-sandbox`, reading
your sessions, teammates' words or outside text can independently block
connector prompts. [Start fresh](#conversations) before asking externally.

| Tool | Access and limits |
| --- | --- |
| `cloudfield_session_files` | Session checkout or workspace base. Files in 24 KiB pages, binary size only. Directories 200 entries, paths 500 per page. Check `truncated` at 50,000 paths or 8 MiB of names. Running session Git status gives branch, head, upstream and changes without remote URLs or command output. No content search or diff here. |
| `cloudfield_session_evidence` | Evidence packets, files, sources, captures, expiry, objective, verification and open facts. No patch or transcript here. |
| `cloudfield_team_state` | Roster, watchers and control, closed questions on your sessions, side questions, only your waiting launches and workspace schedules. Up to 30 rows. Session rows can identify owner, controller and launcher. |
| `cloudfield_server_state` | Capacity, disk, hosts, CPU holds, edge, costs, budget, admin Sysbox status and up to 50 audit rows (200 via tool socket). Latest load, hourly summaries and ten busiest visible containers. No forced update check. Release commit and time come from a signed manifest. Treat GitHub notes (16 KiB) as unsigned. |
| `log` | Super admins only. Up to 500 lines, oldest first, from the current process's last 20,000 lines or 4 MiB. Check the journal for older lines. Calls reaching the method enter audit even on denial. Earlier rejections can lack an entry. |
| `cloudfield_my_settings` | Workspace access for admins, your grant and ceiling, alerts, Slack link, connectors, agent logins, visible devices, launch brief and mirror state. No workspace environment values, setup script, agent configuration or home files. |
| `cloudfield_linear` | [Connect Linear](linear.md#save-your-api-key) to read status, teams, up to 50 assigned open issues and individual issue summaries. No descriptions or key. |
| `cloudfield_session_screens` | Requires permission to steer. Terminal output in 600-byte chunks, text up to 600 characters, terminal/process names 80. Screen ends at cursor row or full-screen program's last row. Server browser pages, console, requests, control and ports. Socket limits 8 KiB output, 256 screen cells per page, 100 console or network entries. Text only. Reads never take control or start a sandbox or browser. |
| Desktop preview | In **Browser actions**, choose **Server browser** for reads. Desktop screenshots stay out of capture lists and evidence. Question pictures from that preview supply only captions. Open them yourself. |
| `cloudfield_view_capture` | **Pictures have no secret screening.** Existing terminal and browser captures, 100 per page. Live images need Steer, retained evidence needs View, rechecked on read. Only Claude Code gets pixels. Other agents get metadata, digest and link. Open expired or oversized captures yourself where available. Above 3,670,016 bytes or 8,000 pixels per side there is no digest. Conversation records size, not image bytes. |
| `cloudfield_read_request` | Reads long permission requests in parts after screening the whole. Decide them in the dashboard. |
| `cloudfield_mark_reviewed` | **complete** closes the session. Always check the card's owner, session and reported success time. Changed ownership or success can prevent completion. No connector turns. |

### Pull requests

`cloudfield_pull_request` uses your [GitHub sign-in](environment-home.md#connect-github)
on each read. Check `read_as`. Use a visible session with your agent login
for its latest recorded pull request, or the exact GitHub repository of
a visible workspace and a number. Each read spends an extra request
to verify identity. Wait until GitHub's retry time on rate limits.

| Read | Check |
| --- | --- |
| `pr.details` | State, head, change counts and head checks. Title limited to 600 characters, names and paths 200. Files come 100 per page and cost another request to detect movement. For `changed while it was read; read it again` refresh before relying on it. |
| `pr.check_log` | Use a current head's `check_run_id`. Summary 4,096 characters and 50 annotations of 300 characters each. Actions logs fetch anew. Tail defaults to 16 KiB, maximum 64 KiB, whole lines only within the first 8 MiB. `log_cut` flags longer logs. Check `no_log` for missing, expired, other providers' or unsafe key-block logs. Use `details_url` where available. Workflow masking and screening can miss secrets. |
| `pr.queue` | Membership, mergeability, last removal and reason, first 50 base queue entries with position, number, state and time. |

### Secret screening

Unusual secrets can pass. Keep sensitive material out of readable files
and logs. The following filters apply to these additional reads.

| Result | Why |
| --- | --- |
| `credential file: not read` | Blocked name or resolved path, cut-short file or key marker (`-----BEGIN `), including in error data. Listings omit credential files. |
| `[secret]` | Sensitive field or adjacent variable name, credentials, authorization headers, cookies, tokens, private keys, passwords, JWTs or long encoded values (48+ characters, including 64-character digests). Ordinary numbers, booleans and nulls can survive. Environment fields are hidden whole. Some IDs, team keys and authentication modes remain. |
| Missing text | Quotes, assignments, YAML blocks, continued lines and array lines can be masked together. URLs lose user info, query and fragment. Path parts over 24 characters or outside letters and `.-_~` become `*`. Invalid hosts can hide the whole URL. Errors get the same screening. |
| Server log | Paths and IPs become `<path>` and `<address>`. Messages and retained text values are screened and cut to 300 characters. Only `run`, `member`, `workspace`, `vm`, `container`, `host`, `device`, `method`, `tier`, `outcome`, `action`, `card`, `state`, `status`, `agent` and `error` keep text fields. Other text values become `[redacted]`. Numeric, boolean, duration and time fields remain. Errors can contain command output. |

Agent sign-in names and the following case-insensitive patterns apply at
any depth. The pattern list exempts files ending in `.pub`.

| Group | Paths |
| --- | --- |
| logins | `.netrc` `_netrc` `.authinfo` `.authinfo.gpg` `.git-credentials` `gh/hosts.yml` `.config/hub` `glab-cli/config.yml` `.fly/config.yml` `.htpasswd` `.vault-token` `.pgpass` `.my.cnf` `.mylogin.cnf` `.s3cfg` `.boto` `.passwd-s3fs` `.dockercfg` `.docker/config.json` `op/config` `rclone.conf` `.smbcredentials` `ngrok.yml` `.fetchmailrc` `.msmtprc` |
| keys | `.ssh/*` `.gnupg/*` `id_rsa*` `id_dsa*` `id_ecdsa*` `id_ed25519*` `id_xmss*` `private_key` `secring.*` `*private*.asc` `*.key` `*.pem` `*.p8` `*.pk8` `*.p12` `*.pkcs12` `*.pfx` `*.jks` `*.jceks` `*.bks` `*.keystore` `*.keychain` `*.keychain-db` `*.snk` `*.ppk` `*.kdbx` `*.kdb` `age/keys.txt` `*.ovpn` `wg[0-9]*.conf` `wireguard/*.conf` |
| package managers | `.npmrc` `.yarnrc` `.yarnrc.yml` `.pypirc` `pip.conf` `pip.ini` `pypoetry/auth.toml` `.m2/settings.xml` `settings-security.xml` `.gradle/gradle.properties` `key.properties` `nuget/nuget.config` `credentials.toml` `.credentials` `.bundle/config` `.gem/credentials` |
| cloud CLIs | `.kube/*` `kubeconfig` `*.kubeconfig` `.aws/*` `.azure/*` `gcloud/*` `application_default_credentials.json` `serviceaccountkey.json` `service-account*.json` `service_account*.json` `client_secret*.json` `.wrangler/config` `doctl/config.yaml` `.oci/*` `.databrickscfg` `hcloud/cli.toml` `scw/config.yaml` `.cloudflared/*` `configstore/firebase-tools.json` `.supabase/access-token` |
| infrastructure | `*.tfstate` `*.tfstate.*` `*.tfvars` `*.tfvars.json` `*.pkrvars.hcl` `tfplan` `*.tfplan` `.terraformrc` `terraform.rc` `credentials.tfrc.json` `.pulumi/*` `.vault_pass*` `vault_pass*` |
| history | `.*_history` `.*_history-*` `python_history` `fish_history` `consolehost_history.txt` `.history` `.zhistory` `.histfile` `zsh/history` `bash/history` `.bash_sessions/*` `.zsh_sessions/*` `.dbshell` |
| dotenv | `.env` `.env.*` `.env-*` `.env_*` `.env~` `#.env#` `*.env` `.envrc` `.envrc.*` `.envs/*` `.flaskenv` `.dev.vars` `.dev.vars.*` `env.local` `env.production` `env.development` |
| app secrets | `secrets.yml` `secrets.yaml` `secrets.json` `secrets.toml` `secrets.properties` `secrets.ini` `secrets.xml` `secrets.txt` `.secrets` `secret.yml` `secret.yaml` `secret.json` `.secret` `local.settings.json` `local_settings.py` `settings_local.py` `wp-config.php` `datasources.local.xml` `.vscode/sftp.json` `sftp-config.json` `.ftpconfig` |
| databases | `*.db` `*.db-*` `*.db3` `*.sqlite` `*.sqlite3` `*.sqlitedb` `*.s3db` `*.sl3` `*.sqlite-*` `*.sqlite3-*` `*.duckdb` `*.realm` `*.mdb` `*.accdb` `*.mdf` `*.ldf` `dump.rdb` `login data` `web data` `default/cookies` `profile */cookies` `logins.json` |

## Model

| Choice | What to verify |
| --- | --- |
| Agent | Check which agent is ready before [resetting](#conversations). Sign in only to the agent you want to use. A conversation keeps its agent. |
| **Settings → Assistant → Model** | Your per-agent choice applies next turn. A previously saved model missing from the list is still requested. Check **Model not set** for refusal or timeout after 30 seconds. The agent can still answer on its current model. |
| **Agent default** | Restores the default recorded for this conversation. Aliases follow changes. Otherwise a new conversation picks up a changed default. |

### Same account as your sessions

After the first verified start, check **Settings → Assistant → Sign-in**.
Starting **Sign in again** replaces the Assistant login. Check the result
in **Show terminal**. Sign-in links use the latest recognized vendor URL
on `claude.com`, `claude.ai`, `anthropic.com`, `openai.com` or `chatgpt.com`.

| Account | How Cloudfield checks |
| --- | --- |
| Assistant | The server refreshes vendor tokens before starts and compares the account with the identity recorded outside the Assistant home. Codex API keys are their own identity. Vendor refusal or an interrupted refresh can require sign-in again. Claude refresh uses `platform.claude.com`, profile verification uses `api.anthropic.com` and Codex refresh uses `auth.openai.com`. A connection failure can leave the sign-in usable. |
| Claude Code sessions | Sends the access token in your environment's `~/.claude/.credentials.json` to Anthropic for account and organization. Start a session to refresh an expired token. |
| Codex sessions | Reads ChatGPT claims or API key from `~/.codex/auth.json` locally. Comparisons use the changeable home login, skip named logins, never refresh or write the file and do not gate starts. |

## Limits

You have one Assistant. Prompts require permission to launch sessions.
The [server options](server-admin.md#server-options) for extra reads, actions,
memory, screens, sandbox restrictions, wake and carrying default off.

## Where it runs

| Resource | Boundary |
| --- | --- |
| Sandbox | Separate container or VM per member. Standard image, no session or environment home mounts. Read-only instructions in `/assistant`, managed settings and pinned agent adapter under `/opt/cloudfield-assistant`. **Installing** needs npm to install the adapter. |
| Turn end | Processes, commands and timers stop. If replacement fails check again at the next successful start. A clean spare can use one more container or VM for five minutes after start when capacity allows. |
| Server storage | `<data>/assistant/<member>/home` retains sign-ins and conversation files (`~/.claude/projects`, `~/.codex/sessions` and `archived_sessions`). Starts clear settings, hooks, skills, MCP servers, agent memory and local indexes. VM Codex databases use a separate expendable 1 GiB disk at `~/.codex/vm-sqlite`. |
| Sign-ins | Claude retains `claudeAiOauth`. Codex retains `auth_mode` (`chatgpt` or `apikey`), `OPENAI_API_KEY`, `tokens` and `last_refresh`. Other keys are removed and that start fails. Files over 64 KiB are deleted. |
| Claude Code | Auto-memory is off. `ScheduleWakeup` and `CronCreate` are refused. Unidentified permission requests fail after five seconds. |

### With `assistant-sandbox` on

This [server option](server-admin.md#server-options) defaults off. With it on,
Cloudfield audits tool calls and restricts network access even during sign-in.

| Check | Limit |
| --- | --- |
| Claude Code | Only Cloudfield tools. No user settings, claude.ai MCP servers or nonessential traffic. Allow `api.anthropic.com`, `platform.claude.com` and `claude.ai`. |
| Codex | Only checked catalog models. Tool search or code execution can reach Cloudfield tools and empty MCP resources. No shell, patch, web, images, goals, sleep, skills, memory, multi-agent, direct question tool, analytics, feedback or update checks. Allow `chatgpt.com`, `api.openai.com` and `auth.openai.com`. |
| Network | Loopback proxy `127.0.0.1:3128` only. Up to 64 connections per member. CONNECT to port 443 of that agent's hosts only. DNS must resolve to globally reachable addresses outside this server. TLS must show the matching name. Adapter installation still needs separate registry access. |
| Disk | On your computer run `cfd member assistant`. At 2 GiB combined retained home and history, above 2,000,000 files and directories per part or depth 256 exceeded, new turns, side questions and one-offs can fail. Sign-in stays available. Installs, managed settings, one-off logs and VM disks count toward total [disk use](failure-handling.md#recover-from-disk-pressure) only. Cleanup leaves this directory alone. |

## Troubleshooting

On the server use `sudo journalctl -u cloudfield-server` for start, network
and unreadable conversation errors. On your computer check `cfd member assistant`.

| Error or symptom | Recovery |
| --- | --- |
| `assistant: no agent is ready; sign in to Claude Code or Codex for the assistant` | [Sign in](#first-use) separately. If the current agent is unavailable, restore that agent's login. |
| `scheduler: couldn't verify the assistant's sign-in with Anthropic:` or `OpenAI` | Check vendor access and the appended error. Choose **Retry**. For `the sign-in service refused the assistant's sign-in` or `the assistant's sign-in changed since you signed in` sign in again. |
| `the assistant's sign-in held what Cloudfield does not keep, and it was removed` | Review removed keys. Retry, then sign in again if needed. |
| `scheduler: install Claude Code for the assistant exited 1` or `assistant: open the claude session; stderr:` | Read npm output or stderr. Fix network or startup problems before **Retry**. For `has no catalog entry for model` choose a listed model. |
| `scheduler: start the Assistant's network:` | Check the proxy socket error. For `cloudfield: resolve` check DNS (ten-second timeout). For `cloudfield: egress to` check host, port and address. A close after HTTP 200 can indicate a hidden or mismatched TLS name. The journal reports the first refusal per host for up to 20 hosts. |
| `scheduler: your Assistant's files take` | Check the measured breakdown. [New conversation](#conversations) deletes conversation files. Check usage again on the next start. Ask the server admin if still blocked. |
| `assistant: 5 prompts are already queued; wait or remove one` | Remove an unwanted message or let the next one run. |
| `the server restarted while this turn ran; it was not sent again` or `the server restarted while it ran; check before retrying` | Check the session and external effects before repeating. Cloudfield does not retry the interrupted work. |
| `This conversation could not be read. Start a new conversation.` | **New conversation** can discard unreadable state without confirmation. Check the journal first. A readable replacement from another device stays. If `New conversation did not finish` retry. For `The previous conversation could not be read and was discarded` check withdrawn cards and repeat only unfinished requests. |
| `assistant: no such pending confirmation` | Check whether another device decided first. For `The card changed after you approved it, so nothing was run.` compare the changed text or facts and request a fresh card. |
| `the assistant is not configured on this server` | Check server configuration with the admin. For `assistant: the server is shutting down` wait for restart. |
