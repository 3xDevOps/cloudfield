# Troubleshooting and failure handling
If you use or run Cloudfield, find the failed step and recover your work.

A session is one agent working on a task in its own environment on the
server (its sandbox). A workspace groups a repository and its sessions.

**Before you retry**, check the files and processes in the session. A lost
connection can hide a successful command. After a crash a Background agent
can repeat an action when Cloudfield asks it to continue.

## Find your symptom

1. On **your computer**, check the connection.

   ```sh
   cloudfield status
   ```

   Check `client` and `server` for versions, `member` for your role,
   `workspace` for your repository and `agent` for your login. If a line
   is missing, follow `next` or [look up the setup error](#quickstart-troubleshooting).

2. On **your computer**, find the session.

   ```sh
   cloudfield sessions --all
   ```

   Match the task and copy its ID. If the launch failed before it got
   an ID, check [the mirror](#launch-and-mirror-failures),
   [capacity](#what-the-server-did-for-want-of-memory-or-disk) or
   [your budget](teams.md#budgets).

3. Replace `SESSION_ID` with the ID you copied. Keep this shell open for later commands.

   ```sh
   session='SESSION_ID'
   cloudfield sessions "$session"
   cloudfield logs "$session"
   ```

   Check the state and reason, then match the last error to the transcript.
   For a stopped session, check **Session details → Last interruption**.

| Symptom | Start here |
| --- | --- |
| `remote cloudfield already exists` | [Keep the existing Git remote](#keep-the-existing-git-remote) |
| Waiting for a reply or stuck | [Needs you](#needs-you), [stalls](#stalled), [wait exit codes](#wait-exit-codes) |
| Agent disappeared | [Interruption](#why-a-session-stopped), [Enhanced chat](#enhanced-sessions), [login](#a-login-reads-as-signed-out-for-a-moment) |
| Out of space | [Session disk](#disk-limit-per-session) or [server disk](#recover-from-disk-pressure) |
| Slow or unresponsive | [Memory](#recover-from-memory-pressure), [CPU](#a-session-held-back-for-cpu-or-memory), [host diagnostics](#capture-an-unresponsive-host) |
| Restart | [Recovery](#what-happens-when), [startup logs](#check-recovery-after-a-restart), [shutdown](#a-server-stop-that-takes-long) |
| Server update failed, rolled back or slow to start | [Failed server update](#recover-from-a-failed-server-update) |
| Sandbox asleep or gone | [Wake](#idle-sleep), [release](#idle-release), [resume](#resuming-an-ended-session) |
| Work missing from a branch | [Kept checkout](#a-kept-checkout), [parked image](#a-parked-checkout) |

## Getting help

Give your server operator the platform, versions, time, failed step and exact
error. Share only relevant lines. Remove private repository names, addresses,
login files, credentials, tokens, invitation links and claim codes.

### Support

- Send questions and redacted private diagnostics to <team@cloudfield.ai>.
- Report [security issues](security.md#report-a-vulnerability) privately to
  <team@cloudfield.ai>. Never open a public issue for these.
- For other bugs, open a [GitHub issue](https://github.com/cloudfield-ai/cloudfield/issues)
  with reproduction steps, expected and actual results. Omit private diagnostics.

## Quickstart troubleshooting

Use the table for the first error you see. Replace angle brackets and their contents with your values. Run client
commands on **your computer**. Run `sudo` commands on **the server**. Repeat the failed check
after the fix.

### Install and connect

**Formatting erases the disk.** Keep existing data and backups off any
disk you format. **Keep claim links private.** The first account to claim
a new server owns it.

| Error | Recovery and check |
| --- | --- |
| `writing the unit and the config file needs root; re-run with sudo` | Check that your account can use `sudo`. On a new server, [retry setup](quickstart.md#1-install-the-server). |
| `session VMs need KVM: ...`, `session VMs need Linux 6.8 or newer: ...`, `session VMs need an x86-64 host` | On the server run `ls /dev/kvm && uname -rm`. Check for the device, Linux 6.8 or later and `x86_64`. Enable virtualization or use a [compatible host](server-admin.md#hosts-for-vm-sessions). Retry installation to test KVM support. |
| `session VMs need the data directory on XFS with reflink: ...` | If the error ends in `no space left on device`, [free space](#recover-from-disk-pressure). Otherwise check the named path. Keep any data intact. On a new server, [retry setup](quickstart.md#1-install-the-server). Retry the check. |
| `Docker does not answer: ...` | On a new server, [retry setup](quickstart.md#1-install-the-server) and approve Docker startup. On an existing server, run `sudo systemctl start docker`. Check `sudo docker info`. |
| `cli: dial <host>:2222: dial tcp <ip>:2222: connect: connection refused` | Run `sudo systemctl enable --now cloudfield-server` and check `sudo systemctl status cloudfield-server` for `active (running)`. Check your route to TCP 2222 for a direct connection. [Join through the relay](teams.md#join-the-server) if needed. |
| `not linked` | [Join your team](teams.md#join-the-server) or [claim your own server](quickstart.md). Check `server` in `cloudfield status`. |
| `not signed in to edge.cloudfield.ai; run: cloudfield login --edge https://edge.cloudfield.ai` | Run the printed command, then `cloudfield servers`. Check your account before linking. |
| `edgeproto: claim code must look like <26-character server id>-xxxxxxxxxxxxxxxx` | Copy the full `<server id>-<secret>`. Quote the full link in `cloudfield link --claim '<claim link>'`. Check `cloudfield status`. |
| `claim code is wrong`, `claim code expired`, `claim code has no attempts left` | For a new unclaimed server run `sudo cloudfield-server edge claim-code`. Use the new link within 30 minutes. Check the owner with `sudo cloudfield-server edge status`. |
| `... refused: server is not connected to the edge (HTTP 503)` | Run `sudo cloudfield-server edge status`. For `disconnected since` read the reason and check `sudo journalctl -u cloudfield-server -n 50 --no-pager`. Wait for `connection` to begin with `connected since`. A stale report does not count. |
| `ssh: unable to authenticate, attempted methods [none], no supported methods remain` followed by `a link by address signs in with your tailnet login alone; ...` | Check that you’re on the server’s tailnet and it accepts that sign-in. To use GitHub, run `cloudfield login` then `cloudfield servers`. |
| `this server signs people in with GitHub, not SSH keys or invite codes: ...` | Run `cloudfield login` then `cloudfield servers`. If you used an SSH key, ask a super admin to [link your membership](teams.md#link-or-merge-sign-ins). |

### Launch and publish

Standard sessions run the agent in a terminal. Enhanced sessions give you
a chat with the agent. A Background session runs a task unattended.

| Error | Recovery and check on your computer |
| --- | --- |
| `workspace "myproject" not found`, `--workspace is required when more than one workspace exists` | Pass a name from `cloudfield workspace list`. Ask an admin for [workspace access](teams.md#workspace-access) if it’s missing. |
| `gitengine: workspace branch "main" has no commit` | Check that `git remote -v` points `cloudfield` to the intended local-only workspace. From its linked clone publish your reviewed base with `git push cloudfield main`. Check `cloudfield status` again. |
| `gitengine: mirror no-candidate for branch "<branch>": revision <sha> is waiting for an admin to adopt it; ...` or **Review required** | [Verify the upstream commit](#launch-and-mirror-failures) before accepting it. |
| `installed, no login found` or **The agent is not signed in** | Run `cloudfield agent login <name>` for the named agent. Check for `installed, login found`, then retry. For an agent without a login command use `cloudfield terminal` and [its sign-in steps](harnesses.md#supported-agents). |
| `[cloudfield] the agent exited with code 127. This terminal is now a shell in /workspace. ...` | Check the agent command in that shell. [Install the agent](agents.md) if missing, then **Resume**. Check that the agent answers. |
| `scheduler: insufficient host memory headroom: ...` | Ask the operator to [check available memory and stalls](#recover-from-memory-pressure). |
| `runrepo: gh exited <n>: ...` in **Publish…** | Read the rest of the error. For a login failure reconnect GitHub for the session’s account, then click **Refresh status**. |
| `session <id> not found; cloudfield sessions lists sessions` | Use an ID from `cloudfield sessions --all` to include older finished sessions. Check `cloudfield sessions --archived` for archived ones. |
| `no clone of workspace <id> is linked; in your clone of it run: cloudfield link <server> --repo . --workspace <id>` | Pull writes to the linked clone. Run the printed command in the intended clone, then check `repo` in `cloudfield status` before retrying. |

### Keep the existing Git remote

Cloudfield reserves the Git remote name `cloudfield` in a linked clone.
Before linking to another server, run `git remote -v` in that clone.
Check both fetch and push URLs privately. An explicit link can repoint
an existing Cloudfield Edge remote.

If `cloudfield link` reports `remote cloudfield already exists` and the
remote belongs to another server, keep it under an unused name. If
`cloudfield-previous` is taken, choose another name. Leave `origin` alone.

```sh
git remote rename cloudfield cloudfield-previous
```

Retry the same link command. Run `git remote -v` again. Before pushing,
verify that `cloudfield` points to the intended workspace and the renamed
remote still has its original URLs. Run `git branch -vv` to check which
remote branch your current branch tracks.

## Launch and mirror failures

A mirror is Cloudfield’s copy of an upstream repository.
`gitengine: mirror <kind> for branch "<branch>": <diagnostic>` stops
the launch. Published session branches remain available.

1. As a workspace admin on **your computer**, run
   `cloudfield workspace mirror status --workspace <workspace>` with
   the name from `cloudfield workspace list`. Check the branch and error.
2. On **the server**, check DNS, outbound connectivity, Git certificate
   trust and the deploy key upstream. Never disable TLS verification.
3. On **your computer**, run `cloudfield workspace mirror refresh --workspace <workspace>`.
   Check the fetched commit. For `pending`, `rewritten` or `diverged`,
   compare it with `git ls-remote <source> <branch>`.
4. Adoption changes the base for launches. Only if the hashes match and you
   trust the revision, run the command printed for this generation.
   Check mirror status again for the accepted commit.

```text
sessions cannot launch until an admin adopts revision <sha>
check that it is the upstream commit you expect on <branch>, then run:
  cloudfield workspace mirror adopt --workspace <workspace-id> --generation <n> --commit <sha> --yes
```

| Alternative | Consequence |
| --- | --- |
| **Workspace settings → Repository → Review commit → Use this commit** | If the revision changes, click **Check status** and review again. For a failed fetch use **Finish setup → Retry fetch**. |
| `retry from cached <commit> with:` | The printed `--cached-base` command uses the older accepted commit once. It fails if that base changed. Keep the printed quoting on Windows. |
| A recent push is missing | A launch can reuse a refresh from the last 10 seconds. Check `base_checked_at`. Refresh again before launching. |

## A launch that waits for room

If `cloudfield session` waits, keep the command open. A waiting launch
reserves an ID and pins the main repository’s base commit. Extra repositories
use their base at start. You can message the session once it starts.
Ctrl-C requests cancellation. Check `cloudfield sessions` before resubmitting.

| Condition | What to check |
| --- | --- |
| Disk or memory shortage | A request with `wait` retries every 30 seconds and within 5 seconds of an end, sleep or deletion. A restart preserves it. Disk cleanup on retries is limited to once in 10 minutes. `--no-wait` returns the refusal. |
| Another launch starts first | Oldest normally goes first. A matching spare, immediate launch or wake can pass it. With [awake session limits](environments.md#awake-sessions), members with fewer awake sessions get priority across launches, subsessions and wakes from disk. |
| `refused` | Check membership, workspace access, login, budget and the original device or connector grant. Cloudfield rechecks these when starting. A member merge transfers waiting launches. Deleting the member or workspace removes them. |
| `expired` | Check the last refusal. The default is 24 hours (`start_wait_seconds`). Check `launch.waiting.list` within a day. A super admin can cancel a launch. |
| `-32004`, `this launch was not kept to wait: you already have 8 launches waiting for room, the most one member may have` | Default queue limit 8 per member (`max_waiting_starts`), at least the awake limit. Other limits are 200 in 24 hours and 3 MiB per stored request. An immediate start can still succeed. |
| `-32003` on retry | Repeat the original request to check its outcome. A different request can conflict for seven days. Once a waiting launch ends without starting, use a new key to launch again. |

## Reading the recovery tables

A live session has status `running` or `needs-attention`. Its activity
tells you what to do. An ended session has status `completed`, `failed`,
`interrupted`, `merged` or `abandoned`. Read the reason before resuming.

## Session activity

On **your computer**, run `cloudfield sessions "$session"`.
A turn is the work an agent does in response to one message.

| Activity | Meaning and next step |
| --- | --- |
| `working` | A turn or tool is running. Check its progress before sending another message. |
| `waiting-agents`, `waiting-ci`, `waiting-tools` | The agent waits for agents, checks or a process. A subsession is a separate session an agent starts. Check [what can wake it](#waits-cloudfield-can-check). |
| `answered` | The agent replied with nothing pending. Send a message to continue. |
| `waiting` | `turn ended without a report`, `turn cancelled` or `no update for <duration>: <summary>`. Check the last output before continuing. |
| `needs-you` | Check for `needs input: <question>`, `blocked: <summary>`, a permission request, a limit, a failed start or a broken wait. |
| `finished` | Check [Review](#review). |
| `failed` | Read the transcript and [last interruption](#why-a-session-stopped). |
| `disconnected` | Check the [Enhanced session error](#enhanced-sessions). |

### Wait exit codes

On **your computer**, [set the session ID](#find-your-symptom) first.
The last line shows the exit code.

```sh
code=0
cloudfield wait "$session" --timeout 30m || code=$?
printf 'Exit %s\n' "$code"
```

| Exit | Meaning | What to do |
| --- | --- | --- |
| `0` | Finished, or ended as completed, merged or abandoned | Check the outcome and review the changes before publishing. |
| `1` | Session failed or ended as interrupted, or the CLI failed | Read stderr. For an unknown ID, stdout is empty. Check `cloudfield sessions --all`. |
| `3` | A member must act on a request, disconnect, checkout error or `message-behind-turn` | Read the request. Follow the printed command if it’s yours. |
| `4` | Parked, idle, answered or `turn interrupted` with no request | To continue, send `cloudfield message "$session" "<reply>"` with your reply. |
| `5` | Broken wait, including `owed-wake` or `ready-not-queued` | [Resolve the stall](#stalled). Check the next turn starts. |
| `124` | Timeout | Check the state before waiting again. The timeout leaves the session alone. |

`cloudfield wait` keeps waiting during a pause or a wait for agents, CI
or a process. Without `--timeout` there’s no deadline. A normal result
prints `session <session-id> <state>` with `: <reason>` when present.
`--json` prints the same session object as `cloudfield sessions "$session" --json`.

For several IDs, the first result in argument order ends the wait. Later
IDs can go unchecked. Omit that ID next time. A timeout normally prints all
states, or nothing on stdout with `--json` and multiple IDs. If the server
stops answering, the CLI allows 15 seconds for final calls before cutting
the connection.

### Waits Cloudfield can check

Open **Session details → Waiting until** for the condition, last check,
next check and delivery result. **Cancel** ends a pending condition.
On your computer check `until` lines or `wait_conditions` in JSON. Only
the owner and admins see the full details. The shared reason omits private
repository and session names. Inspect `wait` for `kind`, `detail`,
`verified_at` and `error`. A status event can repeat just to refresh the
check time. Look for `reread: true` before counting it as a state change.

| `wait.kind` or message | Recovery |
| --- | --- |
| `condition`, `<condition> (checked 2m ago)` | Wait for the condition or the message that wakes the agent. |
| `source_unknown`, `Waiting for CI (status unknown)` | No recent successful read within two polling intervals. Check the source. Cloudfield retries. The CLI warns on stderr, e.g. `session <session-id> still waits, but <condition>: status unknown (last read 12m ago): <error>`. |
| `system_fault`, `Waiting for CI (wait fault)` | A condition expired or failed. Check whether the agent got the result. Another condition, task or subsession may still wake it. |
| `wait broken: <condition> resolved, but the agent was not woken` | Delivery failed for over five minutes. Read `last_delivery_error`. Send the result yourself. |
| `wait broken: cannot read <condition> for over 1h, so the agent will not be woken` | Restore access to the source. Send the session a message if it needs you. |
| `wait broken: cannot read this session's wait conditions for over 1h, so the agent will not be woken` | Check the server log. A successful read or server restart resets this timer. |
| `unverified` | Check the transcript. No condition backs this wait now. |

An undelivered result can break a wait even if another condition is
pending. An unreadable source alone won’t while another condition can
wake the agent. Active background work, live children or their unread mail
can postpone **Needs you**. Check again on resume. Look for
`Wait broken, send a message to continue: <condition> ...`.

Without a condition, a reported wait goes stale after three times
`--stall-threshold` without activity unless background work, live
subsessions or their unread mail hold it. CI and process waits keep their
labels. An agents wait can become `waiting`. An answer never goes stale.

### Stalled

**Possibly stalled** means silence. Check [the active phase](#picking-a-stall-threshold).
**Stalled** means Cloudfield found a problem that needs a member.

| Cause and message | What to do |
| --- | --- |
| `owed-wake` — `wait broken: <condition> resolved; the agent was told at <time> and started no turn` | Check mail delivery and capacity. After 10 minutes of eligible unread mail without a turn, send a message to start one. |
| `ready-not-queued` — `wait broken: a pull request this session waits on can merge and is not queued: merge or queue it` | Check the PR and its reviews. If approved to merge, queue or merge it. The stall clears on the next check that sees a change. |
| `message-behind-turn` — `Stalled: <what> has waited since <time> behind a turn that shows no progress. Interrupt the turn, or wait for it.` | A message and a quiet Enhanced turn have both waited 10 minutes with no active tool, background work or compaction. Another reply also queues. **Interrupt** stops the turn and its subagents. Check what ran first. On your computer use `cloudfield interrupt "$session"`. |

An unread item can also say `wait broken: mail from subsession <session-id> arrived at <time> and started no turn`,
`wait broken: mail from another session arrived at <time> and started no turn`
or `wait broken: a Cloudfield notice arrived at <time> and started no turn`.
A pause, deliberate mail hold or dismissal can prevent an alert. Sleeping
alone does not. Check delivery yourself for agents that mail cannot wake
and after a finished report.

For a merge wait, check `observed.ready_since`, `observed.in_merge_queue`
and `observed.queue_checked_at`. The PR must stay ready for 30 minutes
without auto-merge or a queue entry. Unknown queue status, a draft, review
requirements or pending required checks can explain a missing alert.
Check the launching member’s write access even after a handoff. The PR
must target the default branch and be `CLEAN` and `MERGEABLE`. Pending or
failed optional checks also matter. GitHub can’t show an external bot’s
queue here. Verify it separately before acting on `Stalled: a pull request this session waits on can merge and is not queued: merge or queue it`.

### Needs you

On **your computer**, run `cloudfield sessions --needs-you`. Look for
the decision and command on stderr. `cloudfield sessions "$session"`
includes optional questions on stdout. Check who may answer.
`cloudfield answer` normally answers one request. In a running Enhanced
session, adding `--always` to a one-time approval also allows later eligible tool
requests in the session and its subsessions. To ask again, use
`cloudfield session set "$session" --permission-prompts ask`. If
[Always allow for now](enhanced-sessions.md#allow-tools-for-a-limited-time)
covers the session, **Status → Turn off now** ends the timer for all
your sessions.

| Dashboard | What changes |
| --- | --- |
| **Waiting** | Answer the question, approve or deny the request, or clear the blocker. Check it leaves the list. A live failure can remain until the owner opens it. Pauses and login switches suspend decisions. |
| **Ignore**, **Later** | Ignore hides it on this device. The agent still waits. Ignore leaves other devices and the CLI unchanged. Use **Ignored → Restore**. Later moves it to the end of this list. |
| **Mentions**, **Optional** | Read a mention to clear its count. Optional questions can have [automatic defaults](coordination.md#where-a-person-sees-a-question). Neither requires `wait` to exit. |
| `Subsession of <parent>` | Answer human requests here. A child reports success or failure to its parent. A blocked start that requires a carried session can stay visible for up to seven days. |
| `No longer needs you` | Check the current owner and state. A handoff or resolution can replace the notification. |

On a **Size change** card, check both sizes and what would stop.
**Restart** approves this change once. Cloudfield checks that the owner
and everyone still attached have agreed before stopping the VM.
Running commands stop. Files on disk and the conversation stay.
Choose **Not now** to defer the change.

### Review

A success stays open for review. `Waiting for 1 subsession` means a
child is still open, even if it reported. Wait for attached children to
end. Detached children are independent. New mail can remain unread without
[reopening a success](coordination.md#a-reported-success-stands).

Check the arrow beside the result for open PRs and unmerged commits.
**Finished / merge not confirmed** means the check failed or timed out.
Check the upstream before claiming a merge. The owner, admins and eligible
collaborators can close sessions. Closing a teammate’s session records
your name. **Archive** hides it until **Restore**.

### The Review page

Open **Review → To review**, select the session and compare the report
with **Changes**. **Review later** moves it to **Kept for later**.
**Not yet** returns it to **Answered**. After [checking for work at
risk](#before-a-close), choose **Mark complete**. Check that the session
leaves Review and verify its branch.

### Before a close

**Closing stops processes and attached subsessions.** Save ignored files,
scratch work and installed tools you need outside the sandbox. Review
every repository, unpublished branch, open PR, unmerged commit, protection,
unanswered question, unread message and dependent session. A failed check
can still let you close. Resolve the error first.

| Action | Consequence |
| --- | --- |
| **Mark complete**, `cloudfield close "$session" --outcome completed` | Saves work without claiming a merge. Open PRs stay open. An open PR or unmerged commits alone won’t prompt again. |
| **Close as merged** | Asserts a merge and skips the unmerged commit warning. Verify the merge first. |
| **Close as abandoned**, **Close anyway** | Proceeds despite warnings. In a terminal, `cloudfield close` prints warnings on stderr and asks `Close anyway? [y/N]`. With no warning that needs an answer it closes at once. `--force` bypasses confirmation. Without a terminal, as in a script or agent, it closes despite warnings. |

#### Mark all complete

Bulk closure stops the children of every included session. Under **Finished:
review**, use **Mark all complete…** for your own sessions. Review every
warning before checking an excluded row. For `Marked 44 complete. 2 are still closing.`
check the two sessions individually. For `Marked 44 complete. 2 were not closed:`
read each reason. **Check again** resets selections.
Check the result for sessions still closing or skipped after a change.

**Bulk close includes sessions you put under Kept for later.** Before
using **Mark all complete…** or `cloudfield close --all-finished`, run
`cloudfield sessions --all` and check **Finished: review** across all
your repositories. By default, the command skips sessions with close
warnings and removes the sandboxes of the sessions it closes.
**A session's own open PRs and unmerged commits don't trigger a bulk
close warning.** Review them before closing.

| On your computer | What it does |
| --- | --- |
| `cloudfield sessions`, `cloudfield sessions "$session"` | Only shows sessions. Closes nothing. |
| `cloudfield close --all-finished` in a terminal | Names only the warned sessions it leaves out. If any remain to close, it asks `Close <n>? [y/N]` with just their count. |
| `cloudfield close --all-finished` without a terminal, as in a script or agent | **Closes them at once, without asking.** |
| `cloudfield close --all-finished --force` | **Also closes the warned sessions, without asking,** even in a terminal. |

Exit 1 can follow successful closes. It also means that sessions were left
out or failed, or that you declined. Read the output and check unknown
outcomes before retrying.

For a connector, check the scope before using `cloudfield_mark_reviewed`
with `all: true`. It can close multiple sessions.

## What happens when

| Symptom or event | What to do |
| --- | --- |
| Server restart, sandbox survives | Check the timeline. Cloudfield reconnects, retries accepted kills and continues unfinished [ends](#how-a-session-ends). An Enhanced agent can keep running. For `turn interrupted`, check what finished before sending another message. |
| Host reboot or Docker restart without `live-restore` | For `interrupted` with `server restarted: container exited <code>` or `server restarted`, check history for the partial `wip: <task>` commit and any [kept checkout](#a-kept-checkout). [Resume](#resuming-an-ended-session) on the session branch. |
| `server did not answer <method> within 1m0s` | Check whether the operation finished. For a read use **Retry**. For `server did not answer run.launch within 1m0s`, check for a waiting or starting session first. An admitted launch can still start. |
| `wait for another operation on session <id> to finish: context canceled` or `wake the session: wait for another operation on session <id> to finish: context deadline exceeded` | Check for a stuck pause, wake or mode switch. One stuck end can delay others. [Capture evidence](#capture-an-unresponsive-host) before restarting the server. |
| `cloudfield: cli: the connection ended before the server sent the session's exit status` | Attach and terminal can exit 1. On your computer rerun `cloudfield attach "$session"`. Check the transcript for input that never arrived. For a dropped tunnel rerun `cloudfield forward <run-id\|terminal> <port>`. |
| `vm runtime: pause VM <id>: guest: freeze the session: rpc error: code = Internal desc = freeze the session: open /sys/fs/cgroup/session/cgroup.freeze: no such file or directory: the session runs on` | The session can still run. Retry the pause and verify it shows paused. After a timeout and a failed thaw it can stay paused. |
| `could not update <agent> from <version>: the updater exited <code>: <output>` | Check the installed agent. Launch can use the existing version. After an interrupted npm update, leave `~/.local/lib/.<agent>-update.*/previous` for recovery. Retry after repair. |
| A schedule was due during downtime | Check for a launch before starting it manually. The next occurrence is separate. |
| The environment shell exited | Reopen the environment and check your tools. A rebuild uses the saved image. |

## Why a session stopped

On **your computer** compare `cloudfield sessions "$session"` with
`cloudfield logs "$session"`. Check **Last interruption** even if the
agent recovered. As owner, check the [saved VM console](terminal.md#saved-vm-console).

| Evidence | Next check |
| --- | --- |
| `peer disconnected before response`, `cause unknown`, signal 9 or exit 137 alone | The cause is uncertain. Check the [host kernel log](#recover-from-memory-pressure). |
| **Agent killed**, `Memory cgroup out of memory: Killed process ...` or `Out of memory: Killed process ...` | Identify the victim. The first names a group limit, the second a guest-wide shortage. The sandbox can survive both. |
| `Out of memory: the kernel killed a process in this session at its <n> GiB memory limit (peak <n> GiB)` | Check the agent, tools, terminals and nested containers. Reduce the job or review `--run-memory`. With `limit-notices` enabled, check the agent’s inbox. |
| **Sandbox stopped** | Look for a guest panic, reset, hypervisor exit or Docker `OOMKilled=true`. A host kill can stop the whole VM. |
| **Agent not running**, `Agent not running: the agent exited with code <n>` | Standard leaves a login shell in `/workspace`. Messages wait. Choose **Resume** and check for a reply. A Background exit shows `completed` or `failed` with `agent exited <code>: <last line of output>`. Read the transcript. |
| `fork: retry: Resource temporarily unavailable` or `runtime: failed to create new OS thread` | In the VM compare `cat /sys/fs/cgroup/session/procs/pids.current` with `cat /sys/fs/cgroup/session/procs/pids.max`. Count zombies with `ps -eo stat= \| grep -c '^Z'`. Stop unnecessary processes. Save work before replacing the sandbox. |

### A VM that dies

**Processes, terminals, background jobs and recent writes can be lost.**
For `This session's VM stopped while the session ran: <cause>.` check
files before repeating commands. An eligible interactive session sleeps on
its disks. A message about the failure wakes it when there’s room.
A finished report leaves it asleep until use.

Check for `failed` after a second death within an hour or a failed restart.
Background, paused, protected or scoped sessions, a VM shared with
subsessions, unavailable mail and death during server downtime can prevent
even the first recovery. Check the branch and [kept checkout](#a-kept-checkout).

### A VM stops responding

If `server did not answer dev.terminal.list within 1m0s` coincides with
`scheduler: read container memory events run=<id> ... guest: stats: rpc error: code = DeadlineExceeded`
and `cloudfield ssh "$session"` hangs, check the VM on **the server**.
Run `systemctl status cloudfield-vm-<run id>.service` for the `cloud-hypervisor`
PID. Use `top -H -p <pid>` to check whether some `vcpu<n>` threads spin
while others stay idle.

On Linux 6.15 or later, a guest kernel with paravirtual spinlocks can
cause this freeze. Consider the interrupt below only if the running
[guest kernel](environments.md#sessions-in-virtual-machines) was built
with `CONFIG_PARAVIRT_SPINLOCKS`. Check the kernel the VM booted,
especially if it resumed from saved memory.

For any other VM, skip it and [capture evidence](#capture-an-unresponsive-host).

For an affected VM, an operator can try one non-maskable interrupt. **A guest configured to [panic on an unknown interrupt](https://github.com/torvalds/linux/blob/master/arch/x86/kernel/nmi.c) can crash and lose writes.** Verify the VM ID, kernel and panic
settings first. Skip this if you cannot verify them. In a **root shell on the server** with the default data
directory, replace `SESSION_ID` with the affected ID.

```sh
session='SESSION_ID'
curl -sS --fail -w '%{http_code}\n' --unix-socket "/var/lib/cloudfield/vm/$session/api.sock" \
  -X PUT http://localhost/api/v1/vm.nmi
```

Check for [HTTP 204](https://github.com/cloud-hypervisor/cloud-hypervisor/blob/v55.0/vmm/src/api/openapi/cloud-hypervisor.yaml#L522-L527) and a responsive terminal. You may see
`Uhhuh. NMI received for unknown reason` in
`<data dir>/vm/<run id>/console.log`. An existing
VM can keep its old kernel across updates. [Freeing the sandbox](#free-a-sandbox-now)
stops its processes. Save work before replacing it.

## Enhanced sessions

Check the last command’s effects before resending a prompt. A new
conversation can lose context. See [conversation recovery](enhanced-sessions.md#a-conversation-not-restored).

| Error or state | Recovery in Chat |
| --- | --- |
| **Disconnected**, `enhanced session failed: <error>`, `scheduler: the Enhanced agent is not running: <error>` | Fix the reported cause, then choose **Retry Enhanced**. Check for a reply to the original task. |
| **Turn interrupted**, `enhanced session ended: the agent's ACP server exited with code <n>` with `; stderr: <tail>` | Read the tail before choosing **Retry Enhanced**. |
| **Agent killed** | Allow one automatic restart in five minutes. For a second kill or low memory, fix the cause before **Retry Enhanced**. |
| **Prompt failed**, `Session not found`, **Agent conversation lost** | Check for restoration before resending. For `enhanced session failed: the agent lost its conversation again within 5 minutes: ...` choose **Retry Enhanced**. |
| `Authentication required`, **Sign-in refused**, **Agent signed out** | For `...; Cloudfield restarted the agent to reread <owner>'s login: send it again. Refused again? Sign in: ...` retry once. Otherwise have the account owner sign in under **Agents**. |
| `<owner>'s <agent> login is signed out: <problem>. Sign in, then launch again: dashboard Agents page, or cloudfield agent login <agent>` | Check the owner’s login before relaunching. For `enhanced turn failed: ... Authentication required ...; <owner>'s <agent> login is signed out. Sign in, then send the message again: dashboard Agents page, or cloudfield agent login <agent>` resend after sign-in. [API keys](harnesses.md#use-an-api-key) can supply a separate login. |
| **Home restored** or `enhanced session failed: the agent cannot read its home: ...` | Check ownership and permissions in the session’s **Terminal**. If root took your shared home, restoring it affects all sessions sharing it. As the session user run `sudo chown "$(id -u):$(id -g)" "$HOME" && sudo chmod u+rwx "$HOME"`. Check access before **Retry Enhanced**. |
| `enhanced session failed: reattach to the agent's keeper: <error>` | The agent can still be running. Choose **Retry Enhanced** once the sandbox answers. If the agent restarted, check surviving terminal commands. VM name lookups can fail during server downtime. |
| `working in background: <n> tasks` | Check the tasks before using **Stop**. For `turn cancelled` send a message to continue. |
| **Conversation not restored** | Try **Retry**. Check the timeline for an automatic replacement if there was no conversation to load or the agent lacks restore support. |
| `agent exited 1: <cause>`, e.g. `agent exited 1: the agent's turn ended: cancelled` | Check the Background session’s transcript and branch. A failed Background session ends. |
| **Enhanced agent failed** after a reattach timeout | The Background session can still run. Use **Retry Enhanced**. Check the connection before sending another task. |

## Usage limit mid-session

On **your computer** run `cloudfield account usage` and check the affected
window. Missing readings don’t guarantee capacity. Check where the agent
stopped. When the window resets, resend the message and check for a reply.

### Several logins

[Switching subscriptions](teams.md#switch-subscriptions-mid-session)
replaces the sandbox. Save local files first. For **The continuation
prompt may not have been delivered** check whether work resumed. Send
one message if needed. **Continuation prompt not sent** can mean the
conversation already moved on.

## A lock in your home does not come free

On **your computer**, run `cloudfield home locks <path>` with a path
relative to your home. Ask the named session to stop the locking process.
Repeat the check until the lock disappears. VM locks are local to the VM
and won’t appear here.

| Result | Next step |
| --- | --- |
| `paused` or `ending` | Resume a paused holder so it can release the lock. For an ending session wait for sandbox removal. |
| `cloudfield: rpc error -32001: run.<method>: permission denied: ...` | Ask the session owner. |
| `unknown holder` | Check the lock type, mode and range. The holder can be outside your sessions or hidden by access limits. |
| `cloudfield: rpc error -32001: home.locks needs a host kernel of Linux 5.14 or newer; this host runs Linux <release>` | Use a server host with a supported kernel. |
| `cloudfield: rpc error -32603: could not read the host's locks; the server log has the cause` | Ask the operator to check the journal. |

## A login reads as signed out for a moment

A refresh can briefly leave a shared file empty or incomplete. Wait for
the writer to finish, then retry `cloudfield status` on **your computer**.
For `scheduler: login is signed out: login <name>: it holds no sign-in right now; a session on it may be refreshing it, so launch again; ...` retry the launch.

Never share login files. Check for an interrupted writer if the problem
persists. A mounted file can reject replacement with `EBUSY`. Affected paths
include `~/.claude/.credentials.json`, `~/.claude/.claude.json`,
`~/.claude/.config.json` and `~/.gemini/oauth_creds.json`. Use **Sign in
again** and check for `installed, login found`.

## What the server did for want of memory or disk

On **the server**, run the first command even if clients can’t connect.
Check `memory`, both `stall` lines, `disk`, `VMs` and the last refused
launch or wake. Match the timestamp and session ID in the journal.

```sh
sudo cloudfield-server status
sudo journalctl -u cloudfield-server | grep -E '(scheduler|subsessions|launch): capacity:'
```

| Result | Interpretation |
| --- | --- |
| `VMs ... not read`, `history ... not read` | The live host readings still help. Check the database and permissions on `cloudfield.db-wal` and `cloudfield.db-shm`. Missing history doesn’t mean zero failures. |
| `refusal` | Check `op`, `cause` and `text`. Repeat wake attempts count separately. `unknown` means a measurement failed. |
| `wait`, `wait-end`, `pass` | Check whether the launch started, expired, was cancelled or refused, or another launch passed it. |
| `freeze`, `save` | Compare `available`, `floor` and `vm` with the timeline. A background save can count in multiple categories. |
| `not counted, ...` | Use the journal. Counts can miss events during restarts or write failures. Compare whole UTC hours over 24 hours and 14 days. |

Status measures the data filesystem independently. It can’t see bookings
by the running server or every runtime filesystem. Use the refusal’s
figures when they differ.
Members can check `server.capacity` for live filesystem readings.
Only super admins see refusal session IDs and measurement errors that
can expose host paths. `disk_unchecked` means disk checks are off.
A runtime failure in `disk_error` can still block starts.

## Recover from disk pressure

1. On **the server**, run `sudo cloudfield-server status` and `df -hT`.
   Match the named filesystem to **Insights → System → Storage**.
   For a full session alone use [Disk limit per session](#disk-limit-per-session).
2. Check the `bytes short` and `bytes booked` in the refusal. Wait for
   writes and cleanup to finish. A write keeps its whole booking until it
   ends, even after some space is used. Check again.
3. If space is still short, **save work before removing anything**.
   Check every branch and kept checkout. Copy out needed transcripts and
   ignored files. Keep `artifacts/` and `artifact.key` with the database.
   Use the table below to free space on the affected disk.
4. Repeat the status check. When the shortage clears, retry the launch
   and check for its ID. Disk checks precede memory checks.

| Path or action | Consequence |
| --- | --- |
| `checkouts/` | [Close](#before-a-close) saves work. **Discard…** permanently destroys work unique to a [kept checkout](#a-kept-checkout). |
| `transcripts/` | **Delete session** removes the checkout, transcript and session history, including its timeline. You can’t resume it. Published branches and cost totals remain. |
| `cloudfield.db` | Deleting sessions frees internal pages. [Rebuild](#the-database-file) only with space for both temporary copies. |
| `repos/` | Session cleanup keeps published branches. Don’t delete repository storage by hand. |
| **Archive finished sessions…** | Archiving hides sessions and frees no storage. Bulk archiving can first close selected idle sessions. Check the selection. |

### Disk refusals

```text
scheduler: insufficient disk headroom: <filesystem> has <n> free bytes and <n> bytes booked by writes under way; a launch needs <n> bytes above the <n> kept free (the <n> reserve, <n> for saving session VM memory): <n> bytes short; disk cleanup found nothing more to free at <time>, and runs again when a session closes, sleeps, wakes or is deleted, or 5m0s after that
```

| Last part of error | Next step |
| --- | --- |
| `no disk space has to be freed for it now: writes under way have booked the room, and what they write may still leave too little free once they end` | Wait for writes, then measure again. |
| `disk cleanup is running now`, `disk cleanup runs again within <poll interval>` or `disk cleanup is saving the work of a sleeping session and removing its sandbox` | Check again after the pass. A launch doesn’t wait for a sandbox release. |
| `disk cleanup found nothing more to free` | Free space yourself. A session change or five minutes can trigger another pass. |
| `scheduler: no room on disk to save the VM's memory: ...` | Keep enough free above the reserve for the VM’s memory and current bookings. A refused save leaves memory in use. |
| `scheduler: host capacity unavailable: ...` | Fix the named probe. If Docker doesn’t answer, run `sudo systemctl status docker` on the server. |

| Threshold | What Cloudfield does |
| --- | --- |
| Reserve | Keeps 5% per filesystem, at least 5 GiB and at most 20 GiB by default. On the VM data filesystem, add host RAM capped at 10% of disk with a minimum of 4 GiB. The sum is the growth line. |
| Launch or resume after an end | Needs at least 1 GiB above the growth line and outstanding bookings. A wake with existing disks needs 1 GiB above bookings. First pulls and new browser disks can still use space. |
| Save environment in a VM | Needs room for its copies of the environment's system disk above the growth line and outstanding bookings. |
| 85% full | At most every five minutes, removes unused images, old or excess caches, scratch and prepared checkout disks toward 80%. Check `<data-dir>/scheduler/default-images` and `<data-dir>/vm/images` before changing shared image tags. |
| Below growth line plus 4 GiB | Removes spares and prepared disks, continues eligible ends and clears unused caches, images and scratch. A new recovery copy can block removal until it fits. |
| Still short | **Sleeping processes can be lost.** Cleanup can delete saved VM memory, then stopped environments including old Docker environments. Save installations with `cloudfield env save` before relying on them. Homes remain. |
| Still short after cleanup | One sleeping sandbox at a time can be [released](#idle-release) even with `--run-release-after 0`. The heaviest users go first. A session saved while working is protected. Check `scheduler: disk reclaim: disk cleanup left the sandboxes of members below the average use alone heaviest_member=<member-id> heaviest_use_bytes=<n>`. |
| Below growth line | Every five seconds Cloudfield checks VM disks for 64 MiB of growth since the shortage began. `Paused: the server is low on disk, and this session's disks were filling it. It resumes on its own once there is space again.` Files and close can wait too. |
| Below reserve | Growing VM home files can fail with `No space left on device`. Missing conversation or history writes won’t return. Refreshing a login can fail if it needs more blocks. Docker bind mounts lack this safeguard. |
| Back above growth line plus 4 GiB | Look for `Resumed: the server has disk space again.` Manual pauses remain. For `Could not resume this session now that the server has disk space again. ... Error: <error>` check the retry. After eight failures or `Paused again: ...` within ten minutes, free space and resume manually. |

Live recovery copies need the growth line plus
4 GiB free after the write. Stopped VM recovery copies and memory saves
must leave the reserve. A stopped VM can retain its disks until a copy
succeeds, delaying even a kill or delete.

Cleanup ranks members by measured sandbox usage, including saved memory,
plus `<data>/assistant/<member>` when measured. Handoffs still count
against the launching member. Cleanup leaves the Assistant directory
alone. Below-average usage can protect measured sandboxes. Within a
member, the oldest saved memory goes first. Large sleeping VMs can then
lose their sandbox. A wake cancels a pending low-disk release.

| Cleanup message | What to check |
| --- | --- |
| `Deleted this sleeping session's saved memory because disk space was low: the processes it ran have stopped, and it starts again from its disk when it next wakes` | Check the files before restarting jobs. Waking a saved VM alone won’t free its memory file. |
| `vm runtime: removed a terminal container a VM replaced` | Reinstall unsaved environment tools. The member’s home stays. |
| `Stopped trying to resume this session, ... Resume it yourself. Error: <error>` | Check free space first. A Standard agent that wasn’t running may still need **Resume**. |
| `scheduler: the image record cannot be used; no Docker image is swept` | Check the named line of `<data-dir>/scheduler/default-images`. Preserve a copy before moving the unusable list aside. The next cleanup starts a new list. Check untracked tags manually. |

Use a separate Docker daemon per server. Removing a shared standard or
browser tag can force another server to pull it again. Verify no server
needs an old tag before `docker rmi <tag>`. Check overrides
`--standard-image` and `--browser-image` as well as the defaults
`ghcr.io/cloudfield-ai/cloudfield-standard:<tag>` and
`ghcr.io/cloudfield-ai/cloudfield-browser:<tag>`.

### The database file

**Never delete the database or its journal.** For
`database is locked (5) (SQLITE_BUSY)`, find
and stop the other writer before restarting the service.

On **the server**, you need the SQLite CLI. On Ubuntu, install it with
`sudo apt-get install sqlite3` if needed. Substitute your data directory
if it differs from the default. Check that the resolved path is the live database.

```sh
dir=/var/lib/cloudfield
db="$dir/cloudfield.db"
db=$(sudo readlink -e "$db") && sudo ls -l "$db"
sudo sqlite3 -readonly "$db" \
  'SELECT freelist_count * page_size FROM pragma_freelist_count(), pragma_page_size();'
```

The result is bytes available for reuse. Zero means there’s nothing
to reclaim this way. Overlap summaries can free pages automatically.
Check `events: rewriting stored overlap events as summaries`,
`events: rewrote stored overlap events as summaries events=<n> freed_in_file_bytes=<bytes>` or
`events: rewrite stored overlap events as summaries; trying again in=<wait> error=<error>`.
For `events: leave a stored overlap event as it is seq=<n> error=<error>`,
keep the sequence number and error for the operator.

**A rebuild takes the server offline.** Back up first. Subtract reusable
bytes from the file size. Allow that much space in `/var/tmp` and again
beside the database for its `-wal` file. To use a different temporary
directory, replace `sudo sqlite3` below with
`sudo SQLITE_TMPDIR=/path/to/directory sqlite3` using that directory. In the same shell, stop the service and
verify it is inactive before rebuilding.

```sh
sudo systemctl stop cloudfield-server
systemctl is-active cloudfield-server
```

Only after `inactive`, use the verified database path. If SQLite reports
an error, preserve the files and resolve it before retrying. The command
stops on error. When it is safe to restart, run
`sudo systemctl start cloudfield-server` if the service is still stopped.

```sh
sudo test -f "$db" && sudo sqlite3 "$db" 'VACUUM;' &&
sudo systemctl start cloudfield-server &&
systemctl is-active cloudfield-server
```

Check for `active` and rerun `df -hT`.

## Recover from memory pressure

On **the server**, run these checks. Compare `MemAvailable` to the
reserve in the error. Compare `some avg60` to 10% in the service’s
own control group.

```sh
sudo cloudfield-server status
grep -E 'MemTotal|MemAvailable' /proc/meminfo
cat /sys/fs/cgroup"$(systemctl show -p ControlGroup --value cloudfield-server)"/memory.pressure
cat /proc/pressure/memory
sudo journalctl -k | grep -i 'out of memory'
```

Stop unnecessary jobs. [Check work before closing](#before-a-close)
idle sessions. Wait until available memory covers the reserve and starts
in progress, and service pressure drops below 10%. Retry one launch.
Check for a session ID.

| Reading | What to do |
| --- | --- |
| `scheduler: insufficient host memory headroom: ... <n> available bytes; reserve <n> bytes plus ...` | Allow the larger of 2 GiB and 10% of RAM plus 512 MiB per launch. A VM server with `carry-git-work` and `durable-commits` also reserves 1 GiB for rescue. `--run-memory` is a ceiling. |
| Saved VM wake | Allow its saved memory. Cloudfield counts unloaded pages until usage stops growing for a minute, the VM loads them or it stops. An unreadable size can count the memory cap plus 512 MiB. |
| `scheduler: insufficient host memory headroom: the server stalled on memory for <n>% of the last 60s (its cgroup's memory.pressure, some avg60); launches are refused at 10%` | Reduce competing work in the service’s group. **Insights → System** shows host `some avg10`. Unavailable cgroup v2 pressure can skip this check. A probe error can produce `scheduler: host capacity unavailable`. |
| Below the memory floor | Cloudfield drops spares and can freeze session VMs at 500 ms checks. Terminals, files and messages can wait. Environment VMs and Docker jobs can still consume memory. |
| Host `full avg10` at least 60% for 30 seconds or memory below the floor | Check `scheduler: memory guard:` every five seconds. Cloudfield saves VMs to disk. Long-frozen home lock holders take priority, then sleepers, idle sessions and, under pressure, the largest active VM. Low disk or a failed save can delay this. |
| `Saved to disk while it worked: the server was running out of memory.` | After pressure clears and twice the floor is free, eligible VMs wake one at a time when their memory fits. Check queued messages for **Not sent**. |
| `Saved to disk: the server was running out of memory.` or `Saved to disk early: the server was running out of memory.` | Frozen sessions can wake automatically. Other idle sessions wake on use. For `Could not wake on its own once memory was free again: <error>` fix the error and choose **Resume**. |
| `cloud-hyperviso` in a kernel kill report | Check the affected VM. Docker processes have `oom_score_adj` 500, the server unit −500. VM units normally use 0. Check the actual victim. |

For a foreground server use its `cloudfield-server serve` process, excluding
`cloudfield-server mcp` processes. Jobs in the same shell can share its group.

```sh
cat /sys/fs/cgroup"$(cut -d: -f3 /proc/"$(pgrep -of 'cloudfield-server serve')"/cgroup)"/memory.pressure
```

A shutdown under pressure can leave VMs frozen. Normally let the server
recover them. **Manual thaw runs every matched VM without the memory
guard.** Only if the server stays down and memory is sufficient, on
**the server** run the following. Check each `cgroup.freeze` reads `0`.

```sh
echo 0 | sudo tee /sys/fs/cgroup/cloudfield.slice/cloudfield-vm-*.service/cgroup.freeze
cat /sys/fs/cgroup/cloudfield.slice/cloudfield-vm-*.service/cgroup.freeze
```

## A session held back for CPU or memory

On **the server**, check `cpu.stat`, `cpu.pressure` and `cpu.max` under
`/sys/fs/cgroup/cloudfield.slice/cloudfield-vm-<run id>.service/`. Compare
`run.held` or the agent’s `vm_held_back` with the last minute.

| Message | Action |
| --- | --- |
| `This session's VM reached its limit of 2 CPUs in 120 of its last 600 periods.` | At least 10 throttled periods and 10% of periods. Review **Settings → Server → Session limits**. |
| `This session's VM waited for CPU in 38% of the last minute: the machine is busy.` | Reduce competing work. Throttling also counts as waiting. |
| `This session's VM has been frozen ...` or `This session's VM was saved to disk ...` | Check [memory](#recover-from-memory-pressure) before changing CPU limits. |

## A session paused by the operator

Mail waits. Messages, watches and schedules can’t resume the session.
Check the full reason, then verify the pause clears.

| Message | Who acts |
| --- | --- |
| `Paused by the operator: <reason>. Resume the session to continue.` | On your computer run `cloudfield resume "$session"`. |
| `Paused by the operator: <reason>. An admin can resume it.` | Ask an admin or super admin to resume it. |
| `Paused by the operator: <reason>. Only the operator can resume it.` | Ask the operator. |

## A VM loses a forwarded socket

Check the host log for `hosttunnel: cannot open stream to primary` and the
primary log for `hosttunnel: refused stream from host`. Match `run`,
`generation` and `port` across both logs. The `error` field gives the reason.
Each tunnel endpoint logs at most one refusal per run every five seconds.

## Capture an unresponsive host

Before a restart, reboot, Docker cleanup or process kill, capture the
current state. **Don’t send `SIGQUIT` for a stack dump. It stops the
server.** Keep the capture outside your repository. Logs, command lines,
paths and socket names can expose secrets. [Redact before sharing](#getting-help).

On **the server**, run `sudo -s`. In that root shell run the block below.
It prints a private filename. Previous boot logs require a persistent journal.

```sh
umask 077
capture=$(mktemp /tmp/cloudfield-capture.XXXXXX)
{
  date -Is
  systemctl show cloudfield-server docker -p Id -p MainPID -p TasksCurrent -p TasksMax \
    -p LimitNOFILE -p LimitNPROC
  systemctl status cloudfield-server --no-pager -n 80
  journalctl -u cloudfield-server -u docker -b --no-pager -n 200
  journalctl -k -b --no-pager -n 200
  journalctl -u cloudfield-server -u docker -b -1 --no-pager -n 200
  journalctl -k -b -1 --no-pager -n 200
} >"$capture" 2>&1

pid=$(systemctl show cloudfield-server -p MainPID --value)
if [ "${pid:-0}" -gt 0 ]; then
  {
    printf '\n--- service process ---\n'
    ps -L -p "$pid" -o pid,tid,stat,nlwp,comm
    cat "/proc/$pid/limits"
    cat "/proc/$pid/status"
    printf 'fd_count='
    find "/proc/$pid/fd" -maxdepth 1 -type l | wc -l
    ls -l "/proc/$pid/fd" | sed -n '1,100p'
  } >>"$capture" 2>&1
fi

{
  printf '\n--- host pressure and capacity ---\n'
  cat /proc/pressure/cpu /proc/pressure/memory /proc/pressure/io
  cat /proc/loadavg /proc/sys/kernel/pid_max /proc/sys/kernel/threads-max
  cat /proc/sys/fs/file-nr /proc/sys/fs/inotify/max_user_watches
  cat /proc/sys/fs/inotify/max_user_instances
  ps -e -o stat= | sort | uniq -c
  printf 'host_threads='
  ps -eLf --no-headers | wc -l
  df -hT
  df -ih
  printf '\n--- bounded Docker probes ---\n'
  timeout 5s docker info
  timeout 5s docker ps --filter label=cloudfield.managed=true \
    --format 'table {{.ID}}\t{{.State}}\t{{.Names}}' | sed -n '1,50p'
  timeout 5s docker stats --no-stream \
    --format 'table {{.Name}}\t{{.PIDs}}\t{{.CPUPerc}}\t{{.MemUsage}}'
} >>"$capture" 2>&1
printf '%s\n' "$capture"
```

Run `test -s "$capture" && ls -l "$capture"`. Check that only the owner
can read it. Review errors inside the file before exiting the root shell.

## Check recovery after a restart

On the **server host**, run `sudo journalctl -u cloudfield-server --since '15 minutes ago' -f`.
For an earlier restart, choose a time before it with `--since`.
If this restart logged `scheduler: recovery: reconnecting sessions`, look
for `scheduler: recovery: sessions done`. On your linked computer, run
`cloudfield status` and check the `server` line.

| Output | Recovery |
| --- | --- |
| `scheduler: recovery: reconnecting sessions sessions=<n> at_once=4` | Match `scheduler: recovery: session started run=<id>` with `scheduler: recovery: session done run=<id> took=<duration>`. Check unmatched IDs. Terminals and browsers can still be reconnecting after `sessions done`. |
| `scheduler: recovery: session terminals not taken up in time run=<id> waited=30s` | Reopen the terminal once the sandbox responds. For an agent disconnect use **Retry Enhanced**. |

## Recover from a failed server update

**A rollback can lose data.** If the new version had already changed the
database schema, Cloudfield restores the copy it took just before the
update. Everything the server stored after that copy is lost, including
what sessions reported.

**If the first start is slow, wait.** Clients can't connect while the
server migrates its database, which can take minutes on a large one.
`sudo cloudfield-server update` prints
`cloudfield-server is migrating the database at schema <n> to <m>; waiting for it`.
Don't restart the server. That interrupts the migration. Only starts
that reach the update check count toward rollback. After two unfinished
attempts, the next start that reaches the check rolls back. The new version
also rolls back if it isn't ready within five minutes of finishing the migration.

1. Any linked member can read the result on **their computer**. If a host
   update failed, also read its command output. If the server doesn't
   answer, run `sudo journalctl -u cloudfield-server -n 50` on **the server**.

   ```sh
   cloudfield server update --status
   ```

2. Match the `update` and `error` lines.

   | Result | What to do |
   | --- | --- |
   | `failed` | The update stopped before the new version took over. Fix the cause in `error`. |
   | `rolled_back` | The previous version is back. Fix the cause in `error` before updating again. |
   | `did not finish its first start` or repeated restarts | A configuration error can stop every start before the update check. Read the journal. Correct the reported setting and start the service. If the cause is unclear, stop at step 3 and get help. |
   | `database restored to the copy taken at <time>; everything the server stored in the <duration> since is lost, including what sessions reported` | Compare recent sessions, reports and branches with that time. Repeat what is missing. |
   | `rollback incomplete: <error>` | **Don't update again.** Another update can replace the files you need. Follow the step below. |

3. For `rollback incomplete` or unexplained restarts, the binaries and
   database may not match. On **the server**, run
   `sudo systemctl stop cloudfield-server`. Keep the database, its `-wal`
   and `-shm` files if present, the entire `<data-dir>/server-update/`
   directory (including `swap.json` and any `cloudfield.db.pre-update`)
   and any `.prev` files beside the binaries. The manual steps named in
   some errors are missing from `docs/install.md`. [Get help](#support)
   before moving files, starting the service or trying another update.
4. Only after fixing a `failed` or `rolled_back` update, have a super
   admin retry with `cloudfield server update` or an operator run
   `sudo cloudfield-server update` on the server. Check that
   `cloudfield server update --status` shows the new `server version`.

## A server stop that takes long

On **the server**, run `sudo journalctl -u cloudfield-server -g 'stop:'`.
Match `stop: still in a step step=<name> waits_on="..."` after three
seconds to `stop: slow step done` or `stop: step done` with `took`.
At 75 seconds the server logs stacks and exits. Check for recovery at
the next start. The service sets `TimeoutStopSec=90`.

| Step | What to check |
| --- | --- |
| `serve loops`, `dashboard listener`, `terminals`, `ssh`, `assistant` | Open requests, frozen guests and terminal connections. |
| `scheduler: github sign-ins`, `scheduler: background work`, `scheduler: enhanced agents`, `scheduler: codex app-servers` | Sign-ins, starts, saves, ends and agent connections. An agent start can take a minute. |
| `scheduler: session titles`, `scheduler: session terminals`, `git engine`, `event log`, `store` | Outstanding writes, Git operations and SQLite checkpoint. |
| `database snapshot` | Runs after the stop deadline. `store: copying the whole database for the snapshot, because it could not be cloned` means allow time and disk for a full copy. |
| `new binary check` | Allow 30 seconds for the version check. |

## Where a launch or a wake spends its time

On **the server**, match `run` to your session. Check `total_ms`, then
the slowest step. Don’t add nested `boot_` and `setup_` fields to the total.

```sh
sudo journalctl -u cloudfield-server | grep -E 'scheduler: (launch|wake|take-up) steps'
sudo journalctl -u cloudfield-server | grep -E 'scheduler: agent (start|timing)'
sudo journalctl -u cloudfield-server | grep -E 'scheduler: launch (claimed|missed) the spare session'
```

| Log field | Check |
| --- | --- |
| `admission_ms`, `base_ms`, `checkout_ms`, `cache_lock_ms` | Capacity, mirror, checkout or shared cache. |
| `image_ms`, `disks_ms`, `helper_disk_ms`, `prepare_ms` | Image preparation and disk space. |
| `checkout_disk_ms`, `setup_git_ms` | A VM can use the previous checkout disk during a small mirror update. Check `setup_git_ms` for the time to bring it up to date. Without a usable disk, the launch builds one. |
| `network_ms`, `unit_ms`, `hypervisor_ms`, `guest_boot_ms`, `guest_setup_ms`, `helper_boot_ms` | Host networking, VM unit, boot and setup. |
| `wait_for_save_ms`, `restore_ms`, `resume_ms`, `reattach_ms`, `terminal_ms`, `diff_watch_ms` | Wake from disk or memory. For a failure check `attempt` and `error=`. |
| `agent_start_ms`, `initialize_ms`, `session_new_ms`, `session_resume_ms`, `session_load_ms`, `prompt_accepted` | Enhanced starts can finish after launch returns. Check `scheduler: enhanced session failed` and the agent timing lines. |
| `host_cpu_some_avg10`, `vm_cpu_wait_ms`, `running_vms` | Compare `/proc/pressure/cpu` with the VM’s [CPU readings](#a-session-held-back-for-cpu-or-memory). |
| Spare session `reason` or `base_guest_*` | Check workspace, account, setup revision and checkout switch. Look for `scheduler: recovery: kept a spare session the last server left` or `scheduler: recovery: removed a spare session the last server left`. Removed spares publish nothing. |

For [spare sessions](enhanced-sessions.md#spare-sessions), check these
server log entries before retrying a slow launch.

| Message | Meaning |
| --- | --- |
| `scheduler: launch left the spare sessions member=<member id> reason="the member's caches are busy"` | Another start holds the caches. The spare remains. |
| `scheduler: spare session ready member=<member id> run=<run id> took=<duration> paused=true` | A spare is ready. Compare with `scheduler: took up a spare session the last server left run=<run id> took=<duration> resume=<duration>` after restart. |
| `scheduler: no spare session member=<member id> error=...` or `scheduler: remove a spare session; trying again run=<run id> error=...` | Check the error and whether the next attempt succeeds. |
| `scheduler: removed a spare session whose subsession did not start`, `scheduler: removed a spare session for a newer kind of launch` or `scheduler: removed a spare session member=<member id>` | Check cancellation, a different launch or pressure before expecting a spare. |

## Raise file-watch limits

For `gitengine: cannot watch checkout for file changes; polling for diff snapshots instead`,
check the cause on **the server**. Polling can delay snapshots and stall
detection. `no space left on device` here can mean exhausted watches.
`too many open files` can mean instances or file descriptors.

```sh
pid=$(systemctl show cloudfield-server -p MainPID --value)
sudo sh -c "ls /proc/$pid/fd | wc -l; grep 'open files' /proc/$pid/limits"
sysctl fs.inotify.max_user_instances fs.inotify.max_user_watches
```

If the count reaches the soft limit, raise `LimitNOFILE` in the service
unit. Otherwise raise only exhausted inotify limits. This example changes
host-wide limits and overwrites the named file. Preserve existing settings
and don’t lower higher limits.

```sh
printf 'fs.inotify.max_user_instances = 1024\nfs.inotify.max_user_watches = 1048576\n' |
  sudo tee /etc/sysctl.d/90-cloudfield-inotify.conf
sudo sysctl -p /etc/sysctl.d/90-cloudfield-inotify.conf
```

Check both printed values. Start a new session and verify that a file
change appears without the warning. Existing sessions keep polling until
reopened.

## Idle sleep

Above the Chat message box, expand **Asleep since** to see what stopped.
When space is tight, look for **Asleep** or the moon icon. Choose
**Resume** if you can steer the session. Wait for **Waking…** to clear,
then verify your processes and connections. A sleeping sandbox still
exists. **No sandbox since** means [release](#idle-release).

**Never run `docker container prune` or `docker system prune` on the
server.** These can delete sleeping containers. A replacement loses
everything outside the checkout and persistent home.

| Sandbox | What survives |
| --- | --- |
| Eligible Enhanced Claude Code container | After 30 idle minutes by default, Docker stops the container. Files, checkout, branch, conversation and transcript remain. Processes, unsupervised jobs, nested containers, connections, scheduled agent wakeups, shell tabs and browser state can disappear. |
| Standard container or Background session | No idle sleep. |
| Standard or Enhanced VM | [VM sleep](#sessions-in-vms) normally preserves processes. External connections can time out. |

Turns, pending prompts, agent work, terminal activity, file changes,
browser actions and active connections can delay sleep. Merely viewing a
page or leaving an unsent draft won’t. A paused session, account or mode
switch or unresolved conversation restore can also block sleep.

Typing in Chat, sending a message, changing the model, using a terminal,
opening a port forward or acting in Browser can wake a session. A Standard
agent that exited needs **Resume** or **Start a new conversation**. A
stopped browser companion loses cookies and sign-ins.

### Sessions in VMs

| State | What to check |
| --- | --- |
| **Kept in memory while asleep** | By default after five idle minutes the VM pauses. A server restart can reconnect. A host reboot loses memory. A quiet server or tunnel inside the VM can freeze. Incoming webhooks won’t wake it. Timers can expire while paused. |
| Asleep on disk | After an hour asleep by default, or sooner under pressure, Cloudfield saves memory. `--vm-unload-after 0` saves immediately. A [scoped session](scoped-sessions.md) stops and keeps disks only. |
| Waiting for an answer | With `sleep-waiting-sessions` an Enhanced VM can sleep with a request open. Answering wakes it. A failed wake leaves the request open. Memory pressure or an operator hold can move it to disk. |
| Running after restore | Keep the saved memory file. The VM can still read it. Storage failure can stop the VM. Check dev servers, shell tabs, nested containers and network connections. |
| Save refused | Make room for saved memory. A refusal can retry after a minute. A failed idle save can wait another sleep interval. |
| `scheduler: keep a session awake whose work could not be read` | If commands return `no such file or directory` and program starts fail with 127 for ten minutes, Cloudfield can stop the VM. For `VM stopped: Cloudfield could not start a program in it since <time>. Its disks are kept; a message or Resume starts it again from its disk.` check the timeline and **Resume**. |
| `vm runtime: the guest restarted instead of answering` | Check `console_start` and the saved console for a panic. Missing, damaged or incompatible memory can force a disk start. Processes and unsaved memory are lost. Check files and conversation before repeating work. |
| `the session's container exited with status <n> while the session woke` | Check [the interruption](#why-a-session-stopped). A wake normally has three minutes plus one second per 20 MiB saved. |

A restart can briefly run a paused VM to reconnect its agent. For
`scheduler: take up a halted session VM`, read its `error` and check that
the next wake reconnects the agent. For `scheduler: save a sleeping session's VM; it stays running run=<id>`,
check disk capacity. A stopped server can leave a VM in memory.

### A provider that keeps refusing

`The model provider refused 3 turns in a row` stops automatic wakes
for unread mail. [Check the refusal](enhanced-sessions.md#a-conversation-the-provider-keeps-refusing)
before sending another message.

### A wake that keeps failing

Expand **Wake failed** or check `wake failed` in
`cloudfield sessions "$session"` on **your computer**. Fix the first
error before **Resume**. Check the agent receives the waiting mail. For
`reattach to the agent's keeper: <error>` the agent may still be running.
Check the timeline for **Agent restarted** before repeating commands.

`Failed wakes in a row: <n>. Cloudfield does not wake the session on its own again before <time>; a message, or a wake you ask for, tries at once.`
Automatic retries start at 30 seconds and double up to ten minutes.
Resource refusals before start don’t count. Restarting resets the count.

## Idle release

**Release removes running processes, open connections, installed packages,
saved memory, caches, `/tmp` and ignored files such as `.env`.** Save
anything you need outside the sandbox. A session can stay open for review
or a reply after losing its sandbox.

| What you see | What to do |
| --- | --- |
| `Released this session's sandbox: nobody had used the session since <time>.` | Default 48 hours. Messages, terminal input, work and connection traffic can reset the clock. Viewing a page won’t. Check the branch and any kept checkout. |
| `Released this session's sandbox: disk space was low.` | Check [host disk](#recover-from-disk-pressure). Turning off idle release won’t prevent this. |
| `The sandbox was released, so this request was withdrawn: <text>. A message or Resume starts a new sandbox.` | Ask the agent to repeat the request. Terminal, permission and `sudo` requests can be withdrawn unanswered. Questions sent as mail remain open. |
| `sandbox  releasing: <step>` or **Waits for the sandbox** | Wait for **Saving work**, then **Removing the sandbox**. Resume or a queued message can start the replacement. Don’t resend the message. A close or kill ends the session after saving. |
| `release failed  <error>`, `tries again  from <time>` | Fix the reported error. For `the server could not reach Docker (the server log has the full error); the server's operator can check Docker with: sudo systemctl status docker.` check the service on the server. |
| `the session's sandbox is being released, and a new one starts once that is done; try again when it is up` | Retry file writes and option changes after startup. Check prior writes first. |
| **No sandbox since** | The transcript, Changes, mail and branch remain. Use **Resume** to rebuild. A pause persists and mail alone can’t clear it. |

Work Cloudfield can detect, queued prompts, pending operations, protected saves, Background
sessions and spares block release. A request waiting only on a person,
a pause, usage limit or idle connection alone might not. Terminal output
and file changes alone don’t reset the release timer. Explicit file writes
through Files, a mode or account change and browser actions do.

A Standard agent without [status reporting](harnesses.md#status-reporting)
or an agent started by hand can lose its sandbox while it works. Typing
in the terminal resets the timer.

| Connection message | Recovery |
| --- | --- |
| `cloudfield: the sandbox of session <session-id> was released, which closed this connection; cloudfield resume <session-id> starts a new one` | Resume before reconnecting SSH, sync or forwards. |
| `scheduler: invalid session state transition: the session has no sandbox; resume it first` | A forward or VM sync won’t start one. Terminal can replay output without a sandbox. Typing can start one. |
| `scheduler: invalid session state transition: the session's sandbox is being released: Cloudfield is saving its work and removing the sandbox, and the session stays open; a new sandbox starts once that is done` | Wait for startup, then attach again. |

### Free a sandbox now

After saving files, open **More → Free sandbox**. This requires permission
to kill the session. Confirm the loss above. Check **No sandbox since**.
For `a sandbox is not released during <what holds it>` wait for that work
to finish.

On **your computer**, `cloudfield free "$session"` has the same effect
without asking for confirmation.
For an ended session it starts or joins its end. Check
`cloudfield sessions "$session"` for `sandbox  none`.

## Release after an agent finishes

They can remove a sleeping sandbox before idle release. Preserve files as for [idle release](#idle-release).

| Setting or check | What delays release |
| --- | --- |
| `--finished-release-after` | Default 6 hours. Counts from the latest finished report, use or sandbox work. |
| `--helper-release-after` | Default 15 minutes. For an attached subsession in its own sandbox, counts from the parent reading the result, including failure, or later use or work. Before delivery the finished timer applies. A new message resets eligibility. |
| Work | Forwarded traffic counts as use. More than half a CPU or a missing reading can count as busy. |
| Session | Must sleep with no pending work, operation or human request. Paused, isolated, spare and Background sessions don’t qualify. The agent must have a recorded conversation and be able to reopen it in a new sandbox: check **Reopens after release** under [Supported agents](harnesses.md#supported-agents) for Enhanced. An Enhanced subsession whose result its parent read needs only a recorded one. A session whose only copy of the conversation goes with its sandbox stays, subsessions included: an Isolated or [carried](security.md#carried-sessions) session, and with `scoped-sessions` an agent whose conversation is in neither a folder the session shares with the home nor its own database. |
| Recovery | A local VM server needs `carry-git-work` and `durable-commits`, and proof of saved work or verified [parked images](#a-parked-checkout). A failed wake or disk pause can hold release. These timers skip sandboxes on joined machines. |

On **the server**, compare `run`, `rule` or `cause` and `duration_ms`.

```sh
sudo journalctl -u cloudfield-server | grep -E 'scheduler: ((timed|sandbox) release|disk limit action)'
```

Look for `scheduler: timed release due` then `scheduler: timed release done`.
`scheduler: timed release held` gives the reason. `scheduler: timed release off`
means the timer no longer applies. `kept=true` means the checkout stayed,
was parked or removal couldn’t be confirmed. Other causes are `requested`,
`idle` and `low_disk`.

From a source checkout on **the server**, check the release record with
`sudo journalctl -u cloudfield-server --since -7d | sh scripts/release-proof.sh`.
Exit 1 flags early, late or missing releases, malformed lines or an empty record. For archived logs
use `--now` with the capture time in Unix seconds. `--grace` sets the late
allowance in seconds, default 300.

## Disk limit per session

For `No space left on device` check **Details → Sandbox size** first. It
lists what counts toward the limit, largest first. Skip entries marked
`not counted`. In a VM the limit covers the
root, data, cache, state and checkout disks, so build output in the
checkout can fill the limit while `/tmp` is small.

Run these in **the session terminal**. `df -h` shows the space left on each
disk. `du` measures only the folder you name. In a VM, `/tmp` is on the data disk.
If the checkout is the largest part, use `/workspace` instead. Delete only
files you can replace. Rerun `df -h` and verify the failed write now succeeds.

```sh
df -h
du -xh --max-depth=1 /tmp | sort -h
```

| Symptom | What to check |
| --- | --- |
| `the session supervisor cannot record the switch in /tmp/cloudfield-supervisor: ... No space left on device` | Free space in `/tmp` before switching modes or restarting the agent. Check both the data disk and total sandbox limit. |
| `This session's sandbox holds <size> of its <limit> disk limit: <largest parts>. ...` | At 80% check the timeline and agent mail. VM cleanup trims the Go build entries the session added until its [tool caches](environment-home.md) hold 8 GiB, sparing entries used in the last two hours. The default limit is 32 GiB. |
| `This session's sandbox is at its <limit> disk limit: <largest parts>. ...` | In a VM writes can fail while the session keeps running. Each checkout reserves 512 MiB for commits. Deleting files gives space back. Containers get notices without VM enforcement. |
| `This session's sandbox started at <size>, over its <limit> disk limit: <its three largest parts>. It may keep that size; writes fail once it grows.` | A new sandbox can keep its first size until it drops under the limit. Growth of 64 MiB exhausts that allowance. A server restart grants no new allowance. |
| Size differs from `df` | VM totals include root, data, cache, state and checkout writes. Base images, prepared checkout bases, shared home and saved memory are separate. Shared blocks can count twice. Check **Insights → System → Storage**. |
| `scratch: partial measurement: ...` or `checkout: partial measurement: ...` | A container tree past 256 levels or 2,000,000 entries can miss notices. For `server: measure session disks without their writable layers` check Docker. |

For `scheduler: disk guard: this sandbox's guest predates disk budgets; its writes do not fail at its limit until it next boots`, a wake from saved
memory keeps the old guest. The limit also lapses after 30 seconds without
renewal. Concurrent writes can exceed it between measurements. The state
disk counts but isn’t restricted. On ext4, root can use reserved blocks.
The server lifts the restriction for the final commit.

### Who can get past the limit

VM root, including through nested Docker, can bypass guest limits.
Cloudfield checks every five seconds. Beyond the greater of 4 GiB or
25% over the allowance, another 64 MiB of growth can pause the VM.
Check `scheduler: disk limit action` for `action=notice`, `action=full`
or `action=pause`. For `disk limit: paused at <size>, ...` choose **Resume**
and remove unnecessary files before the next growth. Containers only
receive notices. A container can fill the server's disk and interrupt
other sessions. Keep untrusted work out of containers.

```text
Paused this session: its sandbox holds <size>, past its <limit> disk limit by more than <margin>, and was still growing. Writes should have failed at the limit, so something in the sandbox ignores it. Nothing was removed. Resume the session and delete files to bring it under the limit.
```

## What stays after a session ends

**Before ending a session**, review **Changes** and verify the branch in
every repository. Publish what belongs in the PR. Copy needed ignored files,
tool settings and scratch files outside the sandbox. Check your [home’s
lifetime](environment-home.md#what-persists). History can outlive files.

| Action | Consequence |
| --- | --- |
| **Close**, **Mark complete**, Background completion | Stops processes, tries to commit and publish each checkout, removes the sandbox and keeps checkouts that still hold work. You can resume. |
| **Kill session**, `cloudfield kill "$session"` | Also ends the session. The CLI does not ask for confirmation. Check for a partial `wip:` commit. |
| **Delete session**, `cloudfield delete "$session"` | Permanently removes the checkout, private recovery data, transcript and timeline. The CLI does not ask for confirmation. You can’t resume. Save any history or unpublished work you need first. |

All three remove the browser companion. Its journal lives under
`<data-dir>/scheduler/browser/`. A new browser starts on next use after
resume. Preserve [recovery files](server-recovery.md#what-lives-in-the-data-directory)
alongside the database.

### How a session ends

On **your computer**, run `cloudfield sessions "$session"`.
A close or kill can return after 20 seconds while work continues.
Disconnecting does not cancel it. The server resumes the end from
`<data-dir>/scheduler/<run-id>.json` after restart.

| Status or error | What to check |
| --- | --- |
| `session <id> ending: <step>; the server finishes it, and cloudfield sessions <id> shows the outcome` | Wait for `sandbox  ending: <step>` to clear. The agent and terminals stop first. |
| **Saving work** | A sleeping VM can boot without the agent to save writes. Look for `cloudfield: <task>` on completed or merged work, `wip: <task>` otherwise. Verify the published branch separately. |
| **Removing the sandbox** | The final status can appear before removal finishes. Review evidence, publish errors and kept checkouts. |
| **Waiting for memory to save work**, **Waiting to save earlier work** | Free host memory or wait for the previous end. For `end failed  <error>` check `tries again  from <time>`. Backoff can grow from 15 minutes to six hours. |
| `the session is ending: Cloudfield is saving its work and removing its sandbox` | Wait before changing the outcome. For `it ends <outcome>: close it as <outcome> once it has ended` check the final result first. |
| `session <id> is still ending; try again` | Wait for the active end. **Resume** can finish a waiting end before rebuilding. For `delete session <id> again once its end is done` check for unsaved work before deleting. |
| `Cloudfield could not boot this session's VM before removing it, so it keeps the session's checkout: <error>. Resume starts a new sandbox with that checkout, and Discard deletes it.` | A failed boot or six capacity refusals can leave no final commit. Resume to recover files. |
| `session <id> (cleanup pending)` | Check the Docker error. Pending removal can block another launch under the same account. |

### Missing evidence or stale changes

A final record can fail even if the sandbox goes away. **Keep your own
copy of important work.** Check the actual files and commits before relying
on **Changes**. In the session move large new files outside the checkout
to persistent storage. Ignore generated files only if Git doesn’t track them.
Retry the report and check that a fresh diff includes the files you expect.

```text
coord.report: capture evidence: ... gitengine: evidence storage limit exceeded: the checkout holds at least <n> bytes, counting only files changed since the last snapshot, the workspace repository does not have, over the limit of 67108864 bytes. Largest new files: "<path>" (<n> bytes), ... The work is not lost: the checkout and its branch are unchanged. Move these files out of the checkout or delete them, then try again; .gitignore keeps out only files Git does not track yet. If they came from upstream, the workspace repository does not have them yet: push <base> into it from a linked clone (`git push cloudfield <base>`), or have a workspace admin set up a mirror, which refreshes it from upstream before each launch (`cloudfield workspace mirror configure --workspace <workspace> --source <upstream-url> --branch <base> --auth github`)
```

| Diagnostic | Action |
| --- | --- |
| `The record of this session's final state could not be saved: <error>` | Check the timeline. A failed capture can keep a checkout for retry. `evidence unavailable: session checkout missing` means the original checkout is gone. |
| `evidence unavailable: evidence storage limit exceeded` | Check the published commit or saved tree. The end can remove the checkout without an evidence packet once the work and reason are saved. |
| `capture evidence: ran out of time (the limit is 2m0s); the work is not lost, report again` | Verify the files, then repeat the report. |
| `evidence storage limit exceeded: the session's VM sent <n> objects counting <n> bytes, 64 for each object and the rest content the workspace repository does not have, over the limit of 67108864 bytes` | Remove unnecessary new content. Verify the workspace has your upstream base. |
| `retained Git input exceeds 67108864 bytes` | If the error says the guest is older, close and relaunch the session. If the server is older, update it. In both cases every file counts. Otherwise evidence allows 64 MiB of new content. Snapshots, live patches and Files diffs allow 128 MiB. Untracked single files above 128 MiB can disappear from diffs. Check `run.diff` and `left_out` in [the patch response](local-gateway.md#get-apiv1runrun_idpatch). |
| `the session's VM sent <n> objects, over the <n> that the limit of <n> bytes allows at 64 bytes for each object` | Reduce the number of new files. VM evidence counts 64 bytes per object plus content the repository lacks. |
| `the session's VM sent <n> objects that <id> does not reach` | Preserve the checkout and check Git history before retrying. |
| `Diff not current: <error>`, `Diff not current: Reported by the session: <error>` or `Diff not current: open the session's Changes tab to see what to do.` | Open **Changes** for the full refusal. `checkout-refused` can trigger `wait` exit 3. Verify the next diff clears the warning. |
| `the server refused an object of the checkout: <git's error>`, `file .git/objects/<xx>/<rest> is cut short and git will not replace it: delete it in the session, resumed if it ended` | Back up the checkout and locate a good copy before replacing corrupted data. `git add` alone won’t repair an existing truncated object. Never delete server objects to force cleanup. |
| `the session's objects are being checked; try again when the check ends` or `the check of the <n>-byte pack passed its <limit> limit; it is checked again from <time> with a <twice the limit> limit` | VM setup and the agent can start during the check. The first diff can appear later and includes edits made during the check. A queue can show `next in line` or `behind <k> other checks`. |
| `the <n>-byte pack's check passed its 2h0m0s maximum: split it in the session with git repack -a -d --max-pack-size=64m, or close it and Discard its checkout` | Back up first. Split the pack in the session. Discard destroys unpublished work. |
| `snapshot input exceeds storage limit: the disk of <folder> has <n> bytes free` | Free the copy or pack size plus 128 MiB beyond current bookings. For `the server has too little free disk` allow over 256 MiB and the write plus 128 MiB. |
| `gitengine: the session holds a file lease on <path in .git/objects>; it was left out of the server's copy for this pass` | Release the lease, then check the next snapshot. |
| `wait for the reads of the index copies of session <run-id>: context deadline exceeded`, `wait for the checkout reader of session <run-id>: context deadline exceeded` or `wait for the history of session <run-id>: context deadline exceeded` | Let active reads finish and check the next cleanup pass. |

On **the server**, check `scheduler: remove the checkout of an ended session`
or `scheduler: retry a kept checkout`. For
`gitengine: keep the checkout of session <run-id>, which holds work its branch lacks:`
read the following error. For `Permission denied` check
the server user’s access to the named object under
`checkouts/<run-id>/.git/objects/` or `checkouts/<run-id>.diffsnap/objects/`.

| Server log | Diagnostic path or check |
| --- | --- |
| `gitengine: cannot read the alternates of a diff history`, `gitengine: cannot point a diff history at its checkout reader; removing its alternates`, `gitengine: cannot remove the alternates of a diff history` | Check `checkouts/<run-id>.diffsnap/objects/info/alternates` and `checked-objects/objects/` under that history. Check the next snapshot before trusting old diffs. |
| `gitengine: a session's history could not be shared and stays as it was`, `server: share diff history with workspace repositories` | Check space for `checkouts/<run-id>.diffsnap.share-*/` and access to `repos/`. Keep `refs/cloudfield/sessions/<run-id>` and `refs/cloudfield/session-heads/<run-id>/` intact. Workspace deletion can require another copy of the fork point. |
| `gitengine: a session's history is shared but keeps files it no longer needs` | Check disk use. Don’t delete the session to reclaim space until you have saved its work. |
| `gitengine: the start's compaction time is spent; a later day's start compacts the rest` or `gitengine: compaction of a workspace repository stopped; a later day's start retries it` | Check the reported error and `repos/.compacted` at a later start. |

### A kept checkout

A checkout is the working copy of a repository. **Checkout kept** means
a branch may lack some of its work, even when the session says **Merged**.
Discard or deletion can destroy the only copy.

1. Open the session from history or **Subsessions**. Expand **Checkout
   kept** and the unpublished branch warning. Check each repository’s
   reason. On your computer look for `unpublished` in `cloudfield sessions "$session"`.
2. Choose **Resume**. In **the session** run `git status`, `git branch -avv`,
   `git stash list` and `git worktree list`. Check nested repositories
   and any extra copies under `/workspace-copies/<name>`.
3. Resolve conflicts. Commit files and push missing commits from each
   affected repository. Publishing alone misses uncommitted VM files.
   Verify commits on the intended branch before closing again.
4. Check the timeline for `Cloudfield removed the checkout it kept for branch <branch>.`
   Cleanup retries at server start and hourly for ended sessions.
   Recheck any remaining `checkout-kept` reason.

| Reason | What to inspect |
| --- | --- |
| `the server's commit of its changes failed, so they are in its checkout alone: <error>` | `checkouts/<run-id>.diffsnap/commit-refused` and the [push bounds](teams.md#push-and-publish-bounds). A deleted workspace can’t protect its checkout. |
| `it holds work a commit cannot carry:` | `checkouts/<run-id>.diffsnap/uncarried` lists up to 20 items. Check stashes, other branches, worktrees, submodules and unfinished merges, rebases, cherry-picks or reverts. |
| `nested repository "<path>" holds commits that are not on its remote: push them from a resumed session, or Discard the checkout` | Verify the actual nested remote. The parent records only a commit ID. |
| `nested repository "<path>" holds uncommitted changes: commit and push them from a resumed session, or Discard the checkout` | Check untracked files, index and nested operations before pushing. |
| `the check for work a commit cannot carry did not run: <error>`, `the check for work a commit cannot carry did not finish in time: <error>` or `Cloudfield could not check this checkout for work a commit cannot carry: <error>` | Check unreadable Git files, nested Git directories outside the checkout and stalled reads. Keep the checkout until verification succeeds. |
| `its branch <branch> is at <commit>, which does not hold its HEAD <commit>` or `its branch <branch> is gone and no other ref holds its HEAD <commit>` | Save HEAD on a separate branch. Cloudfield won’t overwrite a diverged branch. |
| `its VM reported HEAD <commit>, which was never copied to the server` | Check `checkouts/<run-id>.diffsnap/reported-head` and `checkouts/<run-id>.diffsnap/copy-refused`. A VM copy can exceed the 4 GiB bound. Resume before changing HEAD. |
| `work could not be captured: the session VM stopped before its final commit and is gone` | The disk can hold the only copy. [Recover it](#recover-commits-from-a-stopped-vm) if Resume fails. |
| `working copy "<name>" holds files or commits its checkout does not` | Commit the copy’s changes first. Removing it loses ignored files. `cloudfield-internal copy remove "<name>"` keeps commits in the checkout or `refs/cloudfield/copies/<copy>/`. `--discard` drops files. |

#### Restore saved branches and staging

Restoring a saved branch exposes the history to the workspace. As the
session owner, open **Branch and pull requests → Saved branches → Restore…**.
Choose an unused name and **Create branch**. Verify the workspace branch.
This does not push upstream.

With `carry-git-work`, Cloudfield can keep additional Git work in
`repos/<workspace-id>.git/saved/<run-id>.git`. Keep its
`carry/<run-id>/<sha256>.json`. A new verified copy replaces the previous
one. Deleting the session removes saved refs and manifests.

| After Resume, in the session | What to check |
| --- | --- |
| `git for-each-ref refs/carried/` | Look under `refs/carried/<12 characters>/` for conflicting names, `HEAD`, `staged`, `worktrees/<name>` and `operations/<n>/<file>`. Worktree folders and operation progress may be gone. `git read-tree` replaces your index. Preserve current staging before restoring a tree. |
| `git stash list` | Check stash order. Over 256 entries, nested worktrees without `git-view` or nested repository changes can keep the checkout. |
| `the checkout's index cannot be written as a tree` | Resolve conflicts before committing. |
| `verify the carry <sha256> of session <run-id>: <error>` | Preserve the private archive. Resolve the verification error before starting. |

With `durable-commits` too, a release can use a verified saved tree.
If the branch moved or disappeared, look in the private archive. For
`scheduler: waiting to recover the stopped sandbox's checkouts` allow
the rescue VM to finish. It works on copies without a network, agent,
home or setup script. Failure can leave [parked images](#a-parked-checkout)
without an evidence packet.

#### Discard a kept checkout

**Discard permanently deletes all kept checkouts of this session, including
work absent from the branches.** Verify every branch and backup first.
The transcript, branches and history stay. Resume then uses the branches.
With a selected recovery image enable both recovery options before discarding.

Only if you can stop the session and accept the loss, open **Discard…**.
Read every reason and confirm. Check for `Discarded the checkout Cloudfield kept for this session. What it held that the branches lack is gone:`.

On your computer `cloudfield discard "$session"` prompts in a terminal.
`--yes` skips confirmation and is required without a terminal.
For `it has a sandbox, or one is starting or ending` wait for the end.
For `session <id> has run since its resume, so its checkout may hold work no end has saved: close the session, whose end commits and publishes that work, then discard what it keeps`
verify the new work first. For `session <id> has no kept checkout to discard`
check the ID.

#### Recover commits from a stopped VM

If **Resume** fails, preserve the original disk and its backing files.
**Never mount a session filesystem on the server.** Guest-controlled
filesystems, links and device files are untrusted. A bundle saves reachable
commits, not uncommitted work or older stash entries. Keep the disk until
you recover those separately.

On **the server**, as an admin with `qemu-img` from `qemu-utils`, verify
the stopped checkout under `<data dir>/checkouts/<run-id>/disk.qcow2`.
Use a private directory with space for the raw copy. For the default path
replace `SESSION_ID` with that ID and check for `ext4` or `xfs`.

```sh
umask 077
session='SESSION_ID'
work=$(mktemp -d) &&
sudo qemu-img convert -f qcow2 -O raw "/var/lib/cloudfield/checkouts/$session/disk.qcow2" "$work/disk.img" &&
sudo chown "$USER" "$work/disk.img" &&
blkid -o value -s TYPE "$work/disk.img"
```

**Both methods can miss work.** Neither one recovers:

- commits reachable only from a linked worktree's detached `HEAD`
- nested repositories and submodules
- uncommitted, staged, untracked and ignored files, and stash entries
  older than the newest
- writes still in the disk's journal when the VM stopped

Check for these signs before and after recovery:

- The [kept checkout reason](#a-kept-checkout) names a `HEAD` its branch
  doesn't hold, a working copy, a nested repository or work a commit
  cannot carry.
- `checkouts/<run-id>.diffsnap/reported-head` names a commit missing
  from the recovered history.
- The transcript shows a detached `HEAD`, a worktree or an extra copy,
  or a commit or file that you can't find in the recovered refs.

**If anything is missing, or you can't tell, keep the source disk**:
`disk.qcow2` and its backing files. Don't discard the checkout or delete
the session. Either one can destroy the only copy.

For either filesystem, transfer only the raw image to a disposable Linux VM
on another machine. Use no credentials, network or shared host directories
during recovery. Run the extraction commands only inside that VM.

**For ext4**, only commits reachable from refs in the main checkout
are recovered. A detached `HEAD` alone is insufficient. Cloudfield creates
working copies only on XFS. If a session created its own directory for
copies outside the checkout, keep the other VM disks too.

In the disposable VM, place the raw copy at `~/disk.img` and run as an
unprivileged user. Extract only objects and refs with `debugfs` from `e2fsprogs`. A missing `packed-refs`
is fine if refs are loose. Stop on other errors. Check the log for the
expected commits before creating the bundle. Remove `-5` to see more.

```sh
work=$(mktemp -d) &&
mkdir "$work/repo.git"
debugfs -R "rdump /checkout/.git/objects /checkout/.git/refs $work/repo.git" "$HOME/disk.img"
debugfs -R "dump /checkout/.git/packed-refs $work/repo.git/packed-refs" "$HOME/disk.img"
find "$work/repo.git" -type l -delete
rm -f "$work/repo.git/objects/info/alternates"
git init --quiet --bare "$work/repo.git"
git --git-dir="$work/repo.git" --no-pager log --oneline --all -5
```

```sh
git --git-dir="$work/repo.git" bundle create "$work/recovered.bundle" --all &&
git bundle list-heads "$work/recovered.bundle"
```

**For XFS**, attach the raw copy read-only to the disposable VM. Use a kernel supporting the disk’s XFS features
(`/usr/share/xfsprogs/mkfs/lts_6.6.conf` or `lts_6.1.conf`).
In **that VM only**, run `lsblk` and verify the second disk is `/dev/vdb`.
Substitute the actual device below. Use a new root shell. Mount without replaying the
journal. Copy Git objects and refs over Git’s transport. Never copy device
files or follow guest links as an administrator on the host.

```sh
set -e
mkdir /mnt/disk
mount -o ro,norecovery,nouuid,nosuid,nodev,noexec /dev/vdb /mnt/disk
export GIT_CONFIG_GLOBAL=/tmp/recovery.gitconfig
git config --global --add safe.directory /mnt/disk/checkout/.git
git clone --quiet --mirror --no-local /mnt/disk/checkout /tmp/recovered.git
for copy in /mnt/disk/copies/*/; do
  [ -d "$copy/.git" ] || continue
  git config --global --add safe.directory "$copy.git"
  git --git-dir=/tmp/recovered.git fetch --quiet --no-tags "$copy" "+refs/*:refs/copies/$(basename "$copy")/*"
done
git --git-dir=/tmp/recovered.git bundle create /tmp/recovered.bundle --all
umount /mnt/disk
git bundle list-heads /tmp/recovered.bundle
```

Check the listed refs. An XFS bundle lists extra working copies under
`refs/copies/<copy>/`. An ext4 bundle never does, so their absence there
proves nothing. Neither bundle holds commits that only a copy's detached
`HEAD` reaches. Transfer only the bundle privately and destroy the disposable VM. In **your local clone**, run `git bundle verify /path/to/recovered.bundle`
with the actual path. Fetch a reviewed ref with
`git fetch /path/to/recovered.bundle <ref>` and verify `git log -1 FETCH_HEAD`.
Keep the source disk until every commit and file you need is somewhere else.

### A parked checkout

A parked checkout is a saved disk image. A local VM server can park
checkouts when it can’t verify or publish the saved work. Check for
`parked-checkouts` in `server.info`. Keep `carry-git-work` and
`durable-commits` enabled for recovery.

Sign in directly as the session owner. Open **Checkout parked** and check
the reason, time, size and SHA-256 digest. **Discard…** and deletion can
permanently lose work stored only in the images. Export before discarding.

| Action or error | Check |
| --- | --- |
| **Export** | Compare the SHA-256 of `parked-checkout-<checkout>.raw` with the displayed digest. Restart an incomplete download. Treat the image as untrusted. |
| **Resume** | Existing disks take priority. Check each missing disk restored from the newest readable image. An unreadable one can fall back to the branch. Export it while available. A later verified save can remove readable images. |
| **Checkout not parked yet** | The source disks stay until verification. Wait or choose **Retry**. Check `scheduler: restore parked checkouts` on the server if restoration fails. |
| **Discard…** | Confirm only after verifying each export. The next start uses the branch for discarded images. |
| `-32002`, `session <run-id> still has a checkout on this server. It may contain newer work. Nothing was discarded. Resume the session to continue from that checkout` | Resume and check that disk for newer files. |
| `-32003`, `the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now` | Compare the new image details before acting. |

### Resuming an ended session

**Resume builds a new sandbox.** Processes, installed packages, `/tmp`
and ignored files in a fresh checkout are gone. Setup runs again. Check
the setup script before continuing.

1. Open the session from history. Check the branch and any **Checkout kept**
   or **Checkout parked** warning. You need steering and launch access,
   a usable login and room under the [live-session limit](environments.md#live-sessions-per-member).
   The member whose home you use must still have access.
2. Choose **Resume**. Check for **Starting sandbox**, then **Reopening
   the conversation**. In a VM check **Checking out the branch** and
   **Running setup**. **Saving earlier work** means an older sandbox
   needs to finish saving first.
3. Read the startup notice. In **the session terminal**, run `git status`
   and `git log -1`. Verify the expected branch, commit and files before
   sending another message.

On **your computer** use `cloudfield resume "$session"` (`cloudfield reopen`
is equivalent). For another Claude Code login use `--login <name>`.
A named Codex login stays selected.

| Subsession error | Choice |
| --- | --- |
| `session <id> is a subsession of <parent>, which has ended, so it would be stopped again at once. Resume it on its own (cloudfield resume <id> --on-its-own), after which it reports to no parent, or resume <parent> first` | **Resume with its parent** keeps reporting. **Resume on its own** permanently detaches it. |

#### A new sandbox

| What you see | What to check |
| --- | --- |
| Same ID and history | A kept checkout returns as left. Otherwise check the branch tip. A missing branch can be recreated at the last published commit or the original fork point. Check every extra repository. |
| A login shell | A Standard session needs a recorded conversation and resume command. An ended Background session opens as Standard without repeating its task. Isolated conversation files can be lost. Check the timeline for the previous ID. |
| `Removed this session's stored agent state` on the timeline | The session went [unused for 90 days](#stored-agent-state-expires). Check whether the agent starts a new conversation. |
| **Waits for the sandbox**, **Sent**, **Not sent** or **Delivery uncertain** | Check whether the agent received the prompt before sending it again. A prompt passed to the resume command can’t be taken back. Check steering access for **Not sent**. |
| **Waiting for room** | The server is short of memory, disk or CPU, or at its limit of awake sessions. The sandbox starts by itself once there is room, and a message waits for it. |
| **Sandbox did not start**, `sandbox did not start: <error>`, `start failed  <error>` or `the server restarted while the sandbox was starting` | Check `sandbox  none since <time>; cloudfield resume <id> starts a new one`. Fix the cause and choose **Retry**. Startup has five minutes outside setup and its wait. Messages wait for an explicit retry. **Close session** can return a reopened session to its previous outcome. |

#### Stored agent state expires

On VM servers, 90 days after an ended session was last used or ended,
whichever is later, Cloudfield removes its agent's databases. These are the
session's state disk and its recovery points. Cloudfield checks hourly and
at startup. The session, its chat, changes and branch stay, and **Resume**
still works.

| Agent | After a resume |
| --- | --- |
| OpenCode, GitHub Copilot CLI, Cursor CLI, Antigravity CLI | Cloudfield forgets the recorded conversation. An Enhanced agent starts a new one with a brief of the earlier chat. A Standard session opens a login shell with `no agent was started: no conversation was recorded.` Choose **Start a new conversation**. |
| Codex, oh-my-pi | They keep conversations in your home, which expiry leaves alone, so they reopen the recorded one. |
| Claude Code, pi, Gemini CLI | They keep no databases on the state disk. Nothing changes. |

These sessions keep their state:

- Open sessions, including **Needs you**, and sessions on a joined machine
  or worker.
- Protected sessions, and sessions held for their owner or by the operator.
- Sessions with an unpublished branch, a kept or parked checkout or an
  open subsession.

Before starting a restored backup, see
[old backups](server-recovery.md#keep-finished-sessions-from-an-old-backup).
Set [`finished-state-expire-after`](server-admin.md#session-resources-and-data) to change the
period. `0` turns expiry off.

## Tuning

On **the server**, inspect `ExecStart` in `systemctl cat cloudfield-server`.
If it specifies `--config`, put `--config <file>` immediately after
`config set` and `config show` below. Otherwise the default is
`/etc/cloudfield/server.conf`. **Restarting disconnects
clients.** For example, to allow 20 minutes before reporting a stalled
tool, run the following. Verify `stall-threshold` in the configuration and
`active` after restart.

```sh
sudo cloudfield-server config set stall-threshold 20m &&
sudo cloudfield-server config show &&
sudo systemctl restart cloudfield-server &&
systemctl is-active cloudfield-server
```

| Option | Default | Effect |
| --- | --- | --- |
| `--stall-threshold` | `10m` | Silence before a stall. |
| `--first-event-grace`, `--stream-quiet-grace` | `3m`, `5m` | Enhanced first update and streaming limits, capped by the threshold. |
| `--poll-interval` | `30s` | Routine checks. Values above a minute act as a minute. |
| `--run-sleep-after` | `30m` for containers, `5m` for VMs | Zero disables idle sleep. Memory protection stays on. |
| `--vm-unload-after` | `1h` | Zero saves immediately. `--scoped-sessions` requires a positive value. |
| `--scoped-sessions` | Off | [Restrict the mounted home](scoped-sessions.md) and stop VMs with disks only at unload. |
| `--run-release-after` | `48h` | Zero disables idle release. Finished and helper timers are separate. |
| `--min-free-disk` | Automatic | Bytes per filesystem. Negative disables host disk checks and reserve protection. |
| `--run-cpus` | Up to 8 host CPUs | CPU ceiling. Check saved session limits too. |
| `--run-memory` | 8 GiB | Memory ceiling in bytes. Swap adds a quarter. |
| `--run-pids` | 4096 | Process and thread limit. |
| `--run-disk` | 32 GiB | Bytes per sandbox. Negative still measures without a limit. Lowering can immediately block writes in existing VMs. |
| `--agent-update` | `true` | Set false to hold installed agent versions or avoid background updates. |

### Picking a stall threshold

For `stalled: no output or file changes for <duration>` check the terminal
and working tree. For `stalled: possibly — no progress for <duration>, <phase>, transport open`
open **Possibly stalled → Open trace**. Check the agent’s last progress.
History replay and your message echo don’t count.

| Phase | Limit |
| --- | --- |
| `awaiting-first-event` | `--first-event-grace` |
| `streaming` | `--stream-quiet-grace` |
| `tool-running`, including compaction | `--stall-threshold`, tripled for held tasks between turns |
| `awaiting-input`, `between-turns` or a missing report prompt | `--stall-threshold` |

Raise the relevant limit if healthy calls repeatedly exceed it. Progress
clears a possible stall. **Stop turn** cancels work. **Resend last prompt…**
costs tokens and can repeat tool actions. Check the trace first.

### Picking a disk floor

Allow for other services and large checkouts. The VM save allowance is
additional. Check [disk thresholds](#disk-refusals) and [memory](#recover-from-memory-pressure)
separately. CPU, memory and process changes apply to new containers.

## Limits

- A power loss or kernel crash can lose recent database writes. Reconcile
  recent reports, files and commits after recovery.
- A Standard agent needs its process to survive a server restart. Extra
  terminals can lose their old output streams.
- On cgroup v1 the timeline can lack memory evidence. Check `docker inspect`
  and the kernel log on the server.
