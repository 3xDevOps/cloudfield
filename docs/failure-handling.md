# Troubleshooting and failure handling

What Cloudfield does when the host reboots, a disk fills, an agent hangs or a
connection drops, and what you do next, for whoever runs the server and for
members who find a session in an unexpected state. Terms such as environment,
Enhanced mode and subsession are defined in [Concepts](README.md#concepts).

A session is one agent working on one task in its own sandbox on the server.
While it is live its status is `running` or `needs-attention`; when it ends it
is `completed`, `failed`, `interrupted`, `merged` or `abandoned`. The reason
shown beside the status says why it is there.

On the server this guide types `cfd-server`; where it is not found, type
`cloudfield-server`, the same command. Where the output quoted here says
`cfd-server`, a host without that link says `cloudfield-server`, and an
older release, such as v0.10.0, `aether-server`
([Old names](install.md#old-names)).

## What happens when

| When | What you see | What Cloudfield does | What you do |
| --- | --- | --- | --- |
| The server restarts or is killed, and session sandboxes survive | Sessions keep their status. | Reattaches to every live sandbox. An Enhanced agent keeps running under its keeper, and the new server adopts its conversation, turn and open requests ([Restarts and failures](enhanced-sessions.md#restarts-and-failures)). A kill accepted before the crash is issued again. | Nothing. When the keeper is gone, the conversation is restored in a fresh process and a turn that was cut off parks with `turn interrupted`: send a message to continue. |
| The server restarts while it keeps [spare sessions](enhanced-sessions.md#spare-sessions) | Nothing. | Leaves a spare that waits with its vCPUs stopped as it is, checks it again and keeps it in its member's pool for launches of its kind ([Spare sessions](enhanced-sessions.md#spare-sessions), Server restart). It starts no agent in a spare and connects to none: the claim attaches to the agent that waits there. Runs the VM of every other spare again to take it up, then removes it, and a waiting one that fails a check or that its pool has no room for, with its VM and checkout, and with the branch of a claim the stop cut short. A removal kills the processes of the spare's VM and asks nothing of its guest, so a guest that does not answer cannot hold it. Nothing of a removed spare is committed or published. The log says which were kept and why the others went ([Where a launch or a wake spends its time](#where-a-launch-or-a-wake-spends-its-time)). | Nothing. |
| The host reboots, or Docker restarts without `live-restore` | Live sessions read `interrupted` with `server restarted: container exited <code>` (or `server restarted` when the container is gone). Each is listed in its owner's **Needs you** as Ended until a member opens it ([Needs you](#needs-you)). | Commits the partial work as `wip: <task>`, publishes the session branch and keeps the checkout. | **Resume** it (`cfd resume <session-id>`), which builds a new sandbox on its branch ([Resuming an ended session](#resuming-an-ended-session)), pull the branch (`cfd pull <session-id>`) or start a new session. |
| A server stop or update leaves the server unreachable for longer than a few seconds | Clients cannot connect. The server log shows `stop: still in a step step=<name> waits_on="..."`. | Logs each step of the stop with its time, and after 75 seconds writes its stacks to the log and exits as if killed. | [A server stop that takes long](#a-server-stop-that-takes-long). |
| A server update is interrupted, or the new version cannot boot | `cfd server update --status` shows `failed` or `rolled_back`. | Replaces nothing until every binary is verified. Rolls back a version that cannot finish booting. | [Recover from a failed server update](#recover-from-a-failed-server-update). |
| The link to the server drops, or the server stalls, within a second after the server last sent the dashboard (through `cfd gui`) anything: an answer, an event, terminal output | The read sent next fails after a minute with `server did not answer <method> within 1m0s`. | Sends that read on a control channel it kept open, which skips the check a new channel makes that the connection still answers ([local-gateway.md](local-gateway.md#design)). It closes that channel; the next call opens a new one, which waits for a stalled server or redials a dead link. | Retry: the view's **Retry**, or reload the page. |
| Free disk falls toward the floor | Launch refused with `scheduler: insufficient disk headroom: ...`. | Frees space on its own first, in a fixed order. | [Recover from disk pressure](#recover-from-disk-pressure). |
| Host memory is low, or the server stalls on memory | Launch refused with `scheduler: insufficient host memory headroom: ...`. | For low available memory, saves idle session VMs to disk and checks once more before it refuses. Below the floor it freezes every session VM at once, so none takes more memory, then saves awake session VMs to disk and thaws the rest; it never kills one. | [Recover from memory pressure](#recover-from-memory-pressure). |
| An Enhanced Claude Code session is idle for `--run-sleep-after` (30 minutes) | The Chat view shows **Asleep since &lt;time&gt;**; `cfd sessions` shows `(asleep)`. | Stops the container with `docker stop`, freeing its memory and CPU, and keeps its disk and checkout. | Nothing. The next message wakes it ([Idle sleep](#idle-sleep)). |
| A Standard or Enhanced session in a VM is idle for `--run-sleep-after` (5 minutes) | As above. | Pauses the whole VM in memory with every process in it, freeing its CPU. After `--vm-unload-after` (1 hour) asleep, or sooner when the host is short of memory, saves it to disk, freeing its memory. | Nothing. The next message wakes it, from memory or from disk ([Sessions in VMs](#sessions-in-vms)). |
| An agent goes silent | `needs-attention`, reason `stalled: no output or file changes for <duration>`, state **Waiting**. An Enhanced session is **Possibly stalled**: `stalled: possibly — no progress for <duration>, <phase>, transport open`. | Keeps the session supervised. It returns to `running` as soon as the agent writes output, makes progress or changes a file. | Attach (`cfd attach <session-id>`) or send a message. See [Picking a stall threshold](#picking-a-stall-threshold). |
| A Standard agent exits | **Agent not running**, with `the agent exited with code <n>`. The terminal is a login shell in `/workspace`, and messages wait. | Opens a shell in place of the agent and lists the session under Needs you. It does not restart the agent on its own. | **Resume** or **Start a new conversation** on the session's page, or `cfd resume <session-id>` ([When the agent exits](terminal.md#when-the-agent-exits)). |
| A Background agent exits | `completed`, or `failed` with `agent exited <code>: <last line of output>`. | Commits and publishes the branch, then removes the container. | Read the full output in the session's transcript. |
| The agent hits its account's usage limit | `Usage limit reached on <owner>'s account; ...` when it cannot continue. | Moves the session to another account that has usage left. | [Usage limit mid-session](#usage-limit-mid-session). |
| The owner of the session's shared account revokes the share | `account share revoked: <owner> revoked access to their account; ...` when it cannot continue. | Moves the session to another account the launcher may use, or fails it and removes its container. | [Account sharing](security.md#account-sharing). |
| An agent update fails, or the vendor is unreachable | Timeline note `could not update <agent> from <version>: the updater exited <code>: <output>`. | Launches whatever is installed without waiting for the update. Tries again from that home after 15 minutes. | Usually nothing. `sudo cfd-server config set agent-update false` turns updates off. |
| An agent update an older Cloudfield interrupted left the agent's npm package missing | The launch that starts the repair may not find the agent. | Restores the copy in `~/.local/lib/.<agent>-update.*/previous` in the background, before contacting npm. | Launch again. The next launch finds the agent. |
| An SSH connection drops during an attach | The dashboard's terminal reconnects. `cfd attach` and `cfd terminal` exit 1 with the connection's error, for example `cloudfield: cli: the connection ended before the server sent the session's exit status`. | Nothing changes for the session: its terminal lives on the server. Input that never reached the server is dropped whole. | Attach again. The full transcript replays before live output. |
| A `cfd forward` connection drops | The local port stops answering. | Closes both ends of the tunnel. | Run `cfd forward <run-id|terminal> <port>` again. |
| A pause of a session in a VM fails because its guest cannot freeze the session, such as one whose cgroup tree is gone | The pause fails with the guest's error, which ends `: the session runs on`, for example `vm runtime: pause VM <id>: guest: freeze the session: rpc error: code = Internal desc = freeze the session: open /sys/fs/cgroup/session/cgroup.freeze: no such file or directory: the session runs on`. The session reads as running. | Records the session as running, since a guest that answers a freeze with a failure has thawed back whatever it froze. Its agent and terminals go on, and a server restart reconnects to them. A freeze the guest did not answer in time is thawed back by the server; only when that thaw fails too does the VM stay recorded as paused. | Retry the pause. A guest that refuses every pause cannot be paused for as long as the session lives. |
| An operation on one session never returns, such as a pause its container runtime does not answer | A pause, resume, close, kill, release or mode switch of that session waits for it, a resume after a close included. The dashboard reports `server did not answer <method> within 1m0s`; an agent's `aether-internal subsession cancel` gives up after 30 seconds. | Ends each waiting request when its caller gives up, with `wait for another operation on session <id> to finish: context canceled`, and leaves the session as it was. A wake of the session while it sleeps, including the one a close or kill of a sleeping VM runs first, waits until its own time runs out instead (3 minutes, longer for a saved VM), then shows **Wake failed** with `wake the session: wait for another operation on session <id> to finish: context deadline exceeded`. A waiting resume of a closed session holds up every launch until its caller gives up. These waits for a stuck session have no limit: deleting the workspace of a closed one, which holds up every launch; the disk reclaim of a closed one's container ([Recover from disk pressure](#recover-from-disk-pressure)), which holds up each launch, wake, resume of a closed session and environment terminal start that needs disk freed, and every launch behind such a resume or terminal start; the stop or close of a subsession whose parent ended, which keeps queued subsessions from starting; and the periodic check (`--poll-interval`) that finds a closed one's retention over, which stops the stall, retention and disk checks of every session. | Retry. Only a server restart ends an operation that never returns; sessions whose sandboxes survive keep their status (first row). |
| A launch is still waiting for its turn when its caller gives up | The dashboard reports `server did not answer run.launch within 1m0s`. | Launches are admitted one at a time, and wait as well for a resume of a closed session, an environment terminal's start, a workspace import or a mirror refresh in progress. One not yet admitted is dropped, so no session appears later; one already admitted keeps starting. | Launch again. |
| A launch cannot refresh the workspace mirror | The launch fails with `gitengine: mirror <kind> for branch "<branch>": <diagnostic>`. No session is created. | Never falls back to an older base on its own. | [Launch and mirror failures](#launch-and-mirror-failures). |
| Your environment's main shell exits | The environment terminal closes. | Stops the terminal and keeps the stopped container. | Open the environment again. It starts the container, or rebuilds it from your saved image. |
| An Enhanced session fails | **Disconnected**, with `enhanced session failed: <error>` or `enhanced session ended: ...`. | Keeps the session up on its login shell. | [Enhanced sessions](#enhanced-sessions). |
| A session runs out of memory | Timeline note `Out of memory: the kernel killed a process in this session at its <n> GiB memory limit (peak <n> GiB)`. | In a VM, ranks an Enhanced Claude Code agent behind the session's processes at the default OOM score, a terminal's and nested containers included: the kernel kills the largest of those first, unless the agent holds half the session's memory and swap more than it ([vm-guest.md](vm-guest.md#limits-stats-and-the-clock)). Restarts an Enhanced agent the kernel killed, with its conversation ([Enhanced sessions](#enhanced-sessions)). Nothing else: the killed process may be a tool, a Standard agent or the shell. | Send the interrupted message again after **Agent killed**; otherwise check whether the agent, and what you started in a terminal or a nested container, is still running. Raise `--run-memory` if it keeps happening. |
| A session reaches its process limit (`--run-pids`) | Commands print `fork: retry: Resource temporarily unavailable`; Go programs die with `runtime: failed to create new OS thread`. | The process that hosts an Enhanced agent, a terminal or another managed command in the session (`aether-internal dev-exec`) adopts the orphans its command leaves, such as a headless browser's helpers or a nested container's `containerd-shim`, and reaps them when they end; other orphans go to the sandbox's pid 1, which reaps them. Older servers' `dev-exec` reaped none on a kernel without `/proc/<pid>/task/<tid>/children`, as a session VM's: each stayed a zombie and counted against the limit, so a long session that runs browsers or containers filled it in hours. A session started before the fix keeps its old host process. | In the session, `cat /sys/fs/cgroup/session/procs/pids.current` against `pids.max` in a VM shows how full it is, and `ps -eo stat= \| grep -c '^Z'` counts zombies. Launch a new session. Closing and resuming (`cfd resume <session-id>`) also clears the zombies when the session's VM, or the container of a session launched and closed as Enhanced, starts again ([Resuming an ended session](#resuming-an-ended-session)), but a kept container keeps the server binary it was created with, so on such a kernel its zombies come back. Any other interactive session's kept container on a Docker host keeps its processes through a resume, and a Background session cannot be resumed. |
| A session in a virtual machine fills its `/tmp` | The tool that wrote fails with `No space left on device`. A switch between Standard and Enhanced, and **Resume** or **Start a new conversation** for a Standard agent that is not running, are refused with `the session supervisor cannot record the switch in /tmp/aether-supervisor: ... No space left on device`. | Nothing automatic. The session keeps running and takes no more of the server's disk: `/tmp` is on the session's own 32 GiB disk ([vm-guest.md](vm-guest.md#kernel-command-line)). | Delete files under `/tmp` in the session. |
| The kernel's file-watch limits are spent | Server log `gitengine: cannot watch checkout for file changes; polling for diff snapshots instead`. | Launches the session anyway and checks its files every 60 seconds. | [Raise file-watch limits](#raise-file-watch-limits). |
| Another process holds the database at startup | `store: begin migration <n>: database is locked (5) (SQLITE_BUSY)` | The server exits. | Find and stop the other writer, then start again. Never delete the database. |
| The first start after an upgrade takes minutes | Clients cannot connect and the server logs nothing yet. `sudo cfd-server update` prints `cfd-server is migrating the database at schema <n> to <m>; waiting for it`. | Migrates the database before it serves. Migration 109 reads every stored event to build three indexes: on a 9 GB event log that took 1-2 minutes in testing, longer on a busy disk. | Wait. A restart starts the migration over, and an update rolls back a release that starts twice without finishing. Before the update, free the database's size again plus a tenth of it: the update copies the database into `server-update/`, as a clone that takes no room until the database changes where the data directory clones files, and otherwise in full without its free pages ([The database file](#the-database-file)), and refuses to start, with nothing replaced or stopped, when that copy would leave less free than the growth line plus 4 GiB ([Recover from disk pressure](#recover-from-disk-pressure)); and the migration adds indexes of about 4% of the event log's size (400 MB on 9 GB in testing), as much again in `aether.db-wal`, and sort files in `/var/tmp`. |
| `sudo cfd-server update` takes minutes while many sessions are open | The update waits after the new server starts. The server log shows `scheduler: recovery: reconnecting sessions sessions=<n> at_once=4`, then `scheduler: recovery: session started run=<id>` and `scheduler: recovery: session done run=<id> took=<duration>` for each session, then `scheduler: recovery: sessions done`. | Reconnects every open session before it counts as started, 4 at a time, so one slow session does not hold up the rest. A sandbox that does not answer is waited for within fixed bounds, and its session is kept. A session whose VM is stopped, as the disk guard leaves it, is paused, so only its terminal's 5 seconds and its browser's 30 apply. One whose sandbox runs and stays silent gets 5 seconds for the agent's terminal, which carries on once the sandbox answers; 1 minute for an Enhanced agent, which then waits for **Retry Enhanced** ([Enhanced sessions](#enhanced-sessions)); 30 seconds for its other terminals and shell tabs, which the next request for them takes up and the log names with `scheduler: recovery: session terminals not taken up in time run=<id> waited=30s`; and 30 seconds each for its browser and for a switch between Standard and Enhanced the restart interrupted. The bounds apply to each session: with 9 or more Enhanced sessions whose sandboxes do not answer, an update can take longer than its 5 minutes. Terminals and browsers are taken up after `sessions done`, 8 sessions at a time, so silent sandboxes hold the update there too. An update still rolls back if a session has not finished 5 minutes after the database migration. | Wait. `sudo journalctl -u aether-server -f` shows each session; a session with `session started` and no `session done` is the one still reconnecting, and a long `took` names a slow one. |
| The server is down when a schedule is due | Nothing. | Skips the missed occurrence and waits for the next one. | Launch the session by hand if it matters. |

A lost connection does not prove that a command failed. Before you retry
something, check its files and processes. After a crash Cloudfield does not
replay an agent's tool calls, but a Background Enhanced session is asked to
continue its turn, so an action can run twice.

## Session activity

A live session carries a state that says what it is doing. The dashboard and
`cfd sessions` show its label.

| State | Label | Meaning |
| --- | --- | --- |
| `working` | Working | A turn or tool is running. |
| `waiting-agents` | Waiting for agents | No turn runs, but the session waits on its own subagents, subsessions (`waiting for <n> subsessions`), or a `waiting --for agents` report. |
| `waiting-ci` | Waiting for CI | The agent reported `waiting --for ci`. |
| `waiting-tools` | Waiting for process | The agent waits on a background task it holds, or reported `waiting --for process`. |
| `answered` | Answered | The agent reported `answered`: it replied or discussed, with nothing pending. Never needs you and sends no notification, unless mail to it then goes unread ([stalled](#stalled)). |
| `waiting` | Turn ended, or Stale wait for a stale wait (`cfd sessions`: Waiting) | The turn ended with no report (`turn ended without a report`), the session stalled, a turn was cancelled, or a wait on agents went stale (`no update for <duration>`). Nothing is asked of you. |
| `needs-you` | Needs you | A person is needed: a `needs-input` or `blocked` report, an open permission request or question, a usage limit Cloudfield cannot continue from, an Enhanced turn that waits for a reply, a [broken wait](#waits-cloudfield-can-check), or a [stalled session](#stalled). |
| `finished` | Finished: review | An interactive session reported `success`. Asks nothing of you. |
| `failed` | Failed | The session reported `failure`, or its turn failed. |
| `disconnected` | Disconnected | The Enhanced session failed or ended while the session is open. |

When several apply, the first in this order wins: disconnected, needs-you,
working, failed, finished, waiting-agents, waiting-ci, waiting-tools,
answered, waiting. An answer never goes stale.
A waiting or answered summary is the agent's own text, so it is the reason
only in `waiting-agents`, `waiting-ci`, `waiting-tools` and `answered`. When
a permission request or another need outranks it, the reason reads
`turn ended without a report` until the need ends and the summary shows
again.
A wait the agent reported with no condition goes stale after three times
`--stall-threshold` (30 minutes by default) with no activity, unless the session
still holds background tasks or, as a parent, has a live subsession
or unread subsession mail. Its reason becomes `no update for <duration>: <summary>`.
A CI or process wait keeps its state; an agents wait shows `waiting`, or
`waiting-agents` while a subsession is live again. A wait goes stale once; the
next turn starts it over. A wait Cloudfield infers from subsessions or
background tasks lasts exactly as long as they do.

### Waits Cloudfield can check

A waiting report can name conditions Cloudfield checks for the agent, such as
a pull request's checks finishing, so it wakes the agent when one resolves.
While the session shows such a wait, `cfd sessions <session-id>` prints a `wait` line, the session record carries
`wait {kind, detail, verified_at, error}`, and the state is judged by the
evidence:

| `wait.kind` | When | What you see | Needs you |
| --- | --- | --- | --- |
| `condition` | Every condition is pending and its source was read within twice its poll interval, or one resolved and its wake is on its way. | The state, and `<condition> (checked 2m ago)`. | No. The wait never goes stale on inactivity. |
| `source_unknown` | A pending condition was not read within twice its poll interval, or its reads fail. | `Waiting for CI (status unknown)` and `<condition>: status unknown (last read 12m ago)`. | No. Cloudfield keeps retrying. |
| `system_fault` | A condition errored or expired, for example the pull request is gone, and the agent is being told. | `Waiting for CI (wait fault)` and the condition. | No. The agent decides what to do next. |
| `system_fault` | A condition resolved, errored or expired, and its wake was not delivered within 5 minutes. | `Needs you`, reason `wait broken: <condition> resolved, but the agent was not woken`, and the delivery error. | Yes. The agent will not move on its own. Send it a message. |
| `system_fault` | A pending condition's source went unread for an hour. | `Needs you`, reason `wait broken: cannot read <condition> for over 1h, so the agent will not be woken`. | Yes. |
| `system_fault` | Every read of the session's conditions failed for an hour, counted from the first failure or from the wait's report if later. A read that succeeds starts the hour over, and so does a server restart. Before that the wait is `source_unknown`. | `Needs you`, reason `wait broken: cannot read this session's wait conditions for over 1h, so the agent will not be woken`, and the read error. | Yes. |
| `unverified` | The agent named no condition, or only ones that left pending before its current turn or whose wake was delivered. Once delivered, including a condition that resolved inside the agent's own report, the session waits on its agent, not on the condition. | The state, as described above. It goes stale like a wait with no condition. | No, until the wake has sat unread for 10 minutes: then the session is [stalled](#stalled). |

The dashboard words the same evidence as "Waiting on <condition> · checked
2m ago", "Waiting on <condition>: status unknown since 01:10" or "Wait
fault: <condition>" ([dashboard-frontend.md](dashboard-frontend.md#session-state)).
`wait` reaches every workspace member, so it never holds what a read found
or its error: those come from the owner's GitHub login and are in the
session's `wait_conditions`, which only its owner and admins read in full
([session waits](watches.md#session-waits)). Session details lists each
condition under **Waiting until** with what the server last read, when it
checks next, its failures and whether the wake reached the agent, and
**Cancel** ends a pending one
([dashboard-frontend.md](dashboard-frontend.md#details)).
`cfd sessions <session-id>` prints each condition as an `until` line
with its id, its spec and `pending` or how it ended, and `--json` carries them
whole as `wait_conditions`.

A broken wait is the only one that needs you, because only then can nothing
but a person move the session. While another of its conditions is still pending
or its wake is on its way, or the session still holds background tasks or, as a
parent, has a live subsession or unread subsession
mail, those can wake it: the session keeps its waiting state, marked `(wait fault)`, and needs you
only once they end. Its reason holds no time or source status, and names
broken conditions in a fixed order, so it is announced once. A paused
session is judged again when it resumes.

Each `run.status` event for a live session carries a `cause` naming what chose
its state: `turn`, `report` (the agent's own report), `turn-end`, `stall`,
`wait-expired`, `wait-fault` (a broken wait), `workers`, `tasks-held`,
`human`, or `disconnect`. While the session shows a reported wait the event
carries `wait` too. A wait whose source was read again at least a minute
later is published as a same-status event with `reread: true`;
`cfd timeline` and the dashboard's activity feed leave it out unless
filtered to `run.status`, `changes.list` leaves it out, and the
dashboard's lanes ask `workspace.timeline` to leave it out (`no_rereads`); its
lanes and trace bars never draw it as a state change. A live
session's record carries its latest `cause` too. `cfd timeline <session-id>`
prints it after the state, for example
`running -> needs-attention (waiting for 2 subsessions) · waiting-agents by
workers`. The dashboard ends each state's tooltip with it, for example
`Waiting for 2 subsessions since 3 minutes ago. Mail from its agents can wake it.
Why: its subsessions are live or have unread mail for it.`

An agent's `blocked` report reads `blocked: <summary>`, and its question reads
`needs input: <question>`.

### Stalled

A session is **stalled** when the server holds a fact that says it was to
move and did not. It is in **Needs you** with that fact as its reason, and
its record, its `run.status` events and its `attention.list` item carry
`stalled`, the name of the rule. A stalled session is never a guess: the
quiet-turn timer keeps its own label, **Possibly stalled**, under Working
([picking a stall threshold](#picking-a-stall-threshold)).

| `stalled` | The fact | Reason | What to do |
| --- | --- | --- | --- |
| `owed-wake` | No turn is running. Mail arrived after the session's last turn started (a wait's result, a subsession's report, another session's message or question), no inbox read has returned it, and 10 minutes have passed since the latest of its arrival, the end of that turn, the end of a hold (below) and the session's return from a state the rule does not replace (disconnected, needs you, finished, failed). A session asleep counts: if waking it for the mail is refused, for want of memory for example, no turn starts and it stalls like any other. | `wait broken: <condition> resolved; the agent was told at <time> and started no turn` (how it ended is in the session's `wait_conditions`, for its owner and admins), or `wait broken: mail from subsession <session-id> arrived at <time> and started no turn`, `wait broken: mail from another session arrived at <time> and started no turn` or `wait broken: a Cloudfield notice arrived at <time> and started no turn`. A sender outside the session's own subsessions is not named: the reason reaches every member of the workspace, who may not reach that session. It names the first item that went unanswered. | Send the session a message: any prompt starts a turn, and the agent reads its inbox in it. |
| `ready-not-queued` | The session waits on `pr:<owner>/<repo>#<n>:merged`, the condition is being read, and for 30 minutes every read has said the same: GitHub reports the pull request open, not a draft, mergeable with no conflict, no review still required or changes requested, every check it counts passed, not set to merge by itself (auto-merge), and not in the merge queue. Nothing else can wake the session (no live subsession, no background task). | `wait broken: a pull request this session waits on can merge and is not queued: merge or queue it` | Merge the pull request, or queue it where the repository has a merge queue; or send the session a message to have it do so. The stall ends at the next read that finds it queued, merged or no longer mergeable. |
| `message-behind-turn` | An Enhanced session only, whose turn the stall check has parked as **Possibly stalled**, and then by what its agent session reports, all of: a turn is in flight with no tool call open, no subagent or background task at work and no compaction under way (a long tool call is work, however quiet); the turn has been silent for 30 minutes in the server's current connection to the agent (its last message, thought, tool call or request, its start, or the connection's opening, whichever is latest); and the agent's own queue holds a prompt that has waited 30 minutes. | `wait broken: a message has waited since <time> behind a turn that shows no progress: interrupt the turn, or wait for it` | Open the session and interrupt the turn (the composer's **Interrupt**, or `cfd interrupt <session-id>`), which lets the queued prompt through; a reply would wait behind the same turn. |

For `ready-not-queued` the 30 minutes run from the first read that found the
pull request so, and start over when a read finds otherwise. The stall
begins at the first read that finds it so 30 minutes or more after that
first one, so a pull request queued in the last minutes is not flagged. Whether the
pull request can merge is GitHub's own answer (`mergeStateStatus: CLEAN`,
`mergeable: MERGEABLE`), read with the GitHub login of the member who
launched the session, which a handoff does not change; an
answer GitHub has not finished computing, and a read of the merge queue
that fails, keep what the last read said, unless the pull request's own
read shows a new head commit, a draft, or a check failing, cancelled or
pending. A
stall begins only on fresh evidence, the pull request read and its queue
giving a definite answer within twice the poll interval; once it stands,
the last answers hold it through reads that fail, for at most an hour
without a definite answer from the queue. A pull request that waits on a review, one a rule requires or one
somebody asked for, is not stalled, nor is one whose base is not the
repository's default branch (it may be stacked on another pull request, and
is never flagged), nor one in a repository where the GitHub login the wait is read with (that of
the member who launched the session) has no write permission, nor is one with an optional check failing or pending
(`UNSTABLE`). A read of the pull request that fails keeps the stall, until
the source has gone unread for an hour and the wait is broken by that rule.
The push for this stall reads `Stalled: <reason>`. When mail to the session
also sits unread, `owed-wake` shows instead: the agent, once it has a turn,
can queue the pull request itself. A repository that queues through a bot
(Mergify, bors, Kodiak) and not GitHub's merge queue reads as not queued,
so a pull request the bot holds is flagged after 30 minutes. A connector
built before this rule labels the item as unread mail; its reason is right. The session's `wait_conditions`
carry `observed.in_merge_queue`, `observed.ready_since` and
`observed.queue_checked_at` for its owner and
admins, who read there which pull request it is; the reason reaches every
member of the workspace and names none.

An answer a person owes is not a stall: the session is already in Needs you
with the request. Its age counts from when the request opened: `since` on
its `attention.list` item and on the connector's `aether_needs_attention`
row, `needs_you_since` on the session's record. The time is when the server
first heard of the request. Its age brings no further notification.

For `owed-wake`, the reason carries the arrival time, not an age, so it does not change while
the session is stalled and the need is announced once. It keeps naming the
item that first went unanswered, for as long as any mail stays overdue.
`since` is when the server found the rule to hold, which is up to one
refresh (30 seconds by default) after it began to, and later after a
restart. Every surface shows
the age from that time: the dashboard beside the reason,
`attention.list` and the connector's `aether_needs_attention` as `since`.
Each member gets one `attention.list` item for a session. For its owner an
open question from a teammate is that item, and for the member in control a
message waiting for their approval is, both without `stalled`; the stall's
item follows once that is answered. The session's record carries `stalled`
throughout. A
stalled session's parent agent is told once, a minute later, through the
notice for a stopped subsession ([teams.md](teams.md#subsessions)), with the
reason in it. For `ready-not-queued` that notice says to merge or queue the pull
request, and that the subsession goes on when it merges.

`message-behind-turn` claims only its facts: a prompt has waited in the
agent's queue, and the agent session reports a turn with no progress. It is
shown in Needs you and sends no push and no desktop or watch notification:
it can end and form again with nothing new to say. It ends when the turn
ends, works or makes progress, or the queue empties. After a server restart
the 30 minutes of silence start again for a turn not yet flagged; a stall
already shown is kept. Its cause stays `stall`, so `cfd wait` exits 3
for it, as for any other need, and names `cloudfield interrupt <session-id>`.

It does not cover:

- a Standard session, which has no agent session to ask: its quiet turn
  stays **Possibly stalled** under Working, whatever waits behind it;
- a message waiting on a session the server holds for memory (its VM frozen
  or saved): the server's own memory notice says why it is paused;
- unread mail behind a turn: it is owed a wake once the turn ends
  (`owed-wake`, 10 minutes from that end);
- a turn with a tool call, a subagent or a compaction open, however long it
  runs.

After a server restart the server no longer knows that a tool call or a
compaction was open in a turn it adopted, so such a turn, still silent 30
minutes later with a prompt queued, is shown.

Never stalled:

- a session in a turn, including a Standard Codex turn that waits for an
  answer in its terminal, except by `message-behind-turn`, which is about a
  turn that shows no progress;
- a session that waits on a pending condition, has no unread mail and whose
  pull request does not stand ready and unqueued (`ready-not-queued`). Unread
  mail is owed a wake whatever else the session waits on, so a message nobody
  read does stall a session that also waits for CI;
- a session that reported success or failure. It keeps **Finished: review**
  or **Failed**, and the review that goes with it;
- a paused session (one asleep is not paused);
- by `ready-not-queued`, a session that reported it waits on a process of
  its own (`--for process`): the process may be what queues the pull
  request. A wakeup an Enhanced agent set for itself is not seen by this
  rule: such a session is flagged until the wakeup starts its turn;
- for `owed-wake`, a session whose mail is held by design, or was until less
  than 10 minutes ago: a paused session, a
  [protected](teams.md) session, an attached subsession while a member
  controls it, and a session whose member holds the notice of the wake
  ([typed wake](harnesses.md#typed-wake)). The 10 minutes start over when the
  hold ends, because the wake is tried again then;
- mail whose wake notice a member dismissed.

One hold the server cannot see: interrupting a turn in a Standard oh-my-pi
or pi session pauses its mail wake until someone types in its terminal. Mail
that arrives meanwhile does stall the session after 10 minutes, and typing
in it is what moves it.

Also never stalled:

- by `owed-wake`: a session of an agent mail does not wake, and any
  session while coordination is off. `ready-not-queued` holds for them
  too: it is about the pull request, and a person can merge it.

A server restart keeps a stall as it is. For a session not yet stalled the
10 minutes run on from when it last changed state, but never end sooner than
2 minutes after the restart has every session back: the new process tries
every wake again first.

Still invisible:

- A session that reported `waiting` with no `--until` condition. The server
  was not asked to watch anything, so it holds no fact about what that
  session waits for. It goes stale as described under
  [session activity](#session-activity) and asks nobody.
- Mail to a session that reported success or failure, or whose turn failed.
  The sender's
  `cloudfield-internal status` shows it as `sent` with its time.
- Mail to a Standard Copilot, Gemini or Cursor session whose turn ended with
  no report: those agents report no turn end, so the session reads
  **Possibly stalled** from the quiet-turn timer and is judged a turn in
  progress.
- Mail to an Enhanced session whose turn ended while background tasks it
  started still run: the session stays `running`.
- Mail that arrived before a turn something else started, a member's prompt
  for example: it counts as that turn's to read, so if the turn ended
  without reading it the session is not stalled.
- Mail that reached a Standard Codex session while its turn waited for an
  answer in the terminal: the turn's resumption counts as a new turn start,
  so that mail is taken as seen by it.

The reason keeps the `wait broken: ` prefix and the cause `wait-fault` so a
dashboard, CLI or push from a release that does not know `stalled` treats it
as a broken wait: reply to continue, `cfd wait` exits 5. Such a
dashboard's tooltip says a condition resolved or broke and the agent was not
woken, which is inexact for unread mail from another session.

### Review

A reported success puts the session up for review. A row above the message
box on the session page says what is true of its work and names what closing
affects, such as **Finished · merged into main** or **Finished · commits not
merged into main**; its arrow opens the list. It offers the close that fits:

- **Mark complete** closes a live session as `completed`: it commits, publishes
  the branch and keeps the container like **Close**. The row offers it when
  the close affects nothing it would have to name.
- **Close as merged** is offered instead when the session's work is merged
  and none of its pull requests is still open; it records the session as
  `merged`. The server reads that from its own copy of the repository, so a
  pull request the agent opened and merged itself with `gh` counts.
- **Close anyway** is whichever of those two closes applies, offered when the
  row names something the close affects. It closes on the click when the row
  names only an open pull request or unmerged commits; anything else asks in
  a dialog that lists it.
- **Not yet** says the work is not finished: the session leaves review and
  reads **Answered**, "Not finished yet". Once the server
  accepts it, the session's Chat view opens with the composer focused so you
  can say what is left.
- **Review later** keeps the session open and in review without a new
  notification; the row reads "Kept for later" with the same fact, and
  **Review now** to open it again.

Anyone who may close the session sees the row: an admin, the owner, or a
collaborator where the workspace lets members steer each other's unprotected
sessions. On a teammate's session it names the owner and says the close is
recorded in your name. After the close the row becomes a strip with
**Archive**, which hides the session from the sidebar and lists until
**Restore**, or with the reason the server would refuse to archive it.

Any new turn clears the review, and a later success report asks again.

### Before a close

Closing a session that others still depend on asks first. **Close session…**,
**Mark complete**, **Open in Standard** and `cfd close` read
`run.close_check` ([local-gateway.md](local-gateway.md#independent-execution-and-input-state))
and list what the close affects: protection, an open pull request, commits that
are not merged, mail from other sessions, sessions waiting for this one to
finish, subsessions that close with it and what closing each of those affects,
and pending cleanup. With any of these closing turns into a danger button
(**Close as abandoned**, or **Close anyway** for Mark complete from the
actions menu) and Cancel holds the focus. The row on the session page names
the same warnings itself and asks only over those other than an open pull
request or unmerged commits. A check that fails shows its error and
still lets you close. Closing as merged skips the unmerged-commits warning:
you are saying the work is merged.

`cfd close` prints the warnings to stderr and asks `Close anyway? [y/N]` on
a terminal; `--force` skips the question. When the warnings include the
session's own `cleanup_pending` with a boot error, a `y` or `--force` also
sends that error back as `acknowledged`, which lets a session whose VM
cannot boot close
([Close a session whose VM cannot boot](#close-a-session-whose-vm-cannot-boot)).
Without a terminal it prints them
and closes, so scripts keep working. A failed check prints its error. On a
terminal it then asks too, unless the server is older than the CLI and has no
check; there the close goes ahead:

```
Before closing run-d6ay38tj8j:
  pull_request: Pull request acme/api#7 was open, not merged, when Cloudfield last checked 2026-11-03T18:20:00Z
    https://github.com/acme/api/pull/7
Close anyway? [y/N]:
```

### Needs you

One rule decides whether a live session needs a person. The **Needs you** list,
`cfd sessions --needs-you`, `cfd wait` (exit 3, except that a finished
success exits 0, a failure exits 1 and a broken wait exits 5), the Insights count of sessions that need
you, `attention.list`
([local-gateway.md](local-gateway.md#methods-for-an-external-assistant)), push
notifications and the assistant's notices all use it. The session status
`needs-attention` alone does not: it means the agent is parked, which includes
waiting on agents, CI or a process and a reported success.

A session that ended without its agent saying so is listed too: one a
server restart interrupted, or that failed with no report from its agent,
that no member has opened, closed or archived, for 7 days after it ended
and to its owner only. Its owner may believe it is still working.
`attention.list` returns it as kind `ended`
([local-gateway.md](local-gateway.md#methods-for-an-external-assistant) has
its reasons), so the dashboard's Needs you page and sidebar, the phone's
count and the connector's `aether_needs_attention` list it.
`cfd sessions --needs-you` and `cfd wait` do not: `wait` exits
1 for an interrupted or failed session, and `cfd sessions <id>`
prints the item with `open the session in the Cloudfield dashboard`. Push,
Slack and the desktop app's badge do not announce it. Nothing relaunches
the session; opening it clears the item, whoever opens it.

A reported success is never a need. While its `review` is `ready` or `later`
the session shows in **Finished: review**, its own group with its own
count below Needs you, and the label `Finished: review` in the dashboard and
`cfd sessions`. `attention.list` still returns it, as kind `ready` with the
reason `Finished: review the result`, after every item that asks something.

Only a top-level session can be Needs you or Finished: review, but for an
ended subsession whose parent has ended too. An attached
[subsession](teams.md#subsessions)'s reported success or failure is for its
parent agent only, which hears of it through its wait on the subsession: it
never counts as Needs you or Finished: review, never notifies and never moves
the family, whether the parent is working, waiting, stopped, paused or
ended. The parent carries the family: what surfaces is the parent's own
state. A subsession's requests of a person (a permission, question,
`needs-input`, `blocked`, a disconnect) still surface, listed with its
parent. A detached subsession is a session of its own and follows the rules
above. A subsession has no **Mark complete** of its own; it finishes by
reporting to its parent. A watch someone asked for on a subsession still
hears of its finish; the assistant's own follow of a session it launched or
messaged does not. The dashboard reads a subsession's success as "Finished:
reported to its parent" in a muted check, and `cfd sessions` as
`Finished: reported to its parent`.

| Session | Needs you | Notifies |
| --- | --- | --- |
| `needs-you` | Yes | Once, when it enters the state. |
| `disconnected` | Yes | Once. |
| `failed`, result not yet seen by the owner | Yes, while the session is live | Once: `Failed, review the result`. |
| `failed`, result seen | No | No. |
| `interrupted`, or `failed` with no report from its agent, not opened since | Yes, as Ended, for 7 days, the owner only | No. |
| Review ready, live or `completed` | No: Finished: review | Once per success, quietly: `Finished: review the result`, at normal urgency, never in the desktop badge. |
| Review marked **Review later**, **Not yet** or complete | No | No. |
| A broken wait (`wait-fault`), including a [stalled](#stalled) session | Yes | Once: `Wait broken, send a message to continue: <condition> ...`; for `ready-not-queued`, `Stalled: a pull request this session waits on can merge and is not queued: merge or queue it`. |
| `working` or any waiting state, including `turn cancelled` | No | No. |
| Any state while the session is paused | No | Checked again on resume. |
| Any state from its agent's exit until its final status, or while it moves to another account | No in `attention.list`, push and watches: nobody can answer its requests | No. A watch keeps a request notification it already sent until the final status or the end of the move, then replaces it with `No longer needs you` if the need is gone; the session's own notification can be replaced sooner. When a move ends, whether the session moved or stayed and even when its row did not change, a need still standing that the session's own notification cleared during the move is announced again; one that stayed displayed is not sent twice. |
| A Standard session closed with a request open, then resumed | Yes again after a **Resume** that thaws the same agent, which still shows the request; no after one that starts the agent again, after a sleep, a server restart or in a new sandbox | Again, by the session's own notification. |

A need is announced once: opening the session or restarting the server does not
repeat it. When it ends, or the session is handed to another member, each
browser that showed it gets a silent `No longer needs you` (`No longer
awaiting review` for a finished session) in place of the notification, and the desktop app closes its own. A server restart forgets
which browsers showed a need, so one announced before it is not replaced.

## Recover from disk pressure

Every launch checks that the Cloudfield data filesystem and Docker's storage
keep a reserve free: by default the larger of 5 GiB and 5% of the filesystem,
capped at 20 GiB. With `session-runtime vm` the data filesystem also keeps a
save band above the reserve, room that launches leave for saving a session
VM's memory to disk: the host's RAM, at most a tenth of the filesystem and
at least 4 GiB. The reserve plus the save band is the growth line. A host of
containers saves no memory, so its growth line is its reserve, and so is
that of Docker's storage on every host. The band does not promise that a
save fits: a VM's own copy of its cache disk writes into it too, and a save
must fit above what is booked by writes under way, as every write must.

The server books what it is about to write to the data filesystem in one
ledger and gives the booking back when the write ends, so writes that start
together never count the same free space. A booking counts at its full size
from the moment it is made until its write ends, however much of it has
been written: the ledger reads nothing from how free space moves. A write
part-way has lowered free space and still holds its whole booking, so it is
counted twice until it ends. The cost: each write under way raises every
line by its full size until it ends, so a launch, a save or a wake can be
refused with up to that much really free above its line. On the first host
in the table below, a launch needs 50 GiB free; while a 35 GB cache disk is
written back it needs 82.6 GiB, and a memory save needs 32.6 GiB above the
reserve plus its own size. Six idle sleeps of 4 GiB each at once raise the
lines by 24 GiB the same way. A refused write is not queued: it is
admitted when it is asked again after those writes end, if what they wrote
still leaves its room. The server asks an idle sleep again a minute later.
A checkout disk books the clone of its repository and the copy
of that clone into the disk before it clones. Each kind of write must leave
a line free, above what is booked by writes under way:

| Write | Leaves free |
| --- | --- |
| A wake, or the start of a closed session's stopped container (1 GiB); the helper disk a VM starts with | Nothing |
| A save of a session VM's memory; a VM's own copy of its cache disk | The reserve |
| A launch, an environment terminal, a browser or another new container or VM (1 GiB); the checkout disk a launch builds | The growth line |
| A stopped session VM's caches written back for its member; an agent program's disk; a checkout disk built ahead of the next launch; **Save environment** of a VM; the database copy of an update | The growth line plus 4 GiB |

| Host | Reserve | Save band | Growth line | Plus 4 GiB |
| --- | --- | --- | --- | --- |
| 629 GB filesystem, 29 GiB RAM, `session-runtime vm` | 20 GiB | 29 GiB | 49 GiB | 53 GiB |
| 64 GB filesystem, 8 GiB RAM, `session-runtime vm` | 5 GiB | 6 GiB | 11 GiB | 15 GiB |
| 64 GB filesystem, containers | 5 GiB | none | 5 GiB | 9 GiB |

Cloudfield frees space on its own, on every poll and before refusing a
launch. When a filesystem is 85% full it removes, at most every 5 minutes
and in this order, until it is at most 80% full:

- What nobody loses: unused standard and browser images this server
  recorded in Docker, unused standard and browser images in a VM runtime's
  own image store, caches over their budget or unused for long, and
  leftover scratch directories.
- The prepared checkout disks kept for the next launch
  ([Checkouts](vm-guest.md#checkouts)), which that launch rebuilds.
- Containers and VM disks of closed sessions, the soonest to expire first. A
  closed session's work is already on its branch, so how full the disk is
  decides how long it keeps its sandbox to resume in, and
  `--run-container-ttl` is only the longest. The timeline notes `Removed this closed session's container
  early because the server's disk was over 85% full; Resume starts a new
  sandbox, and its branch and history are kept`. A closed session
  whose evidence capture is not made yet is left out: that capture can boot
  its VM, which only its own tries do ([What stays after a session
  ends](#what-stays-after-a-session-ends)).

Those are the marks and the period of Kubernetes' image garbage collection.
Releasing a closed session's sandbox only deletes it: no memory is saved,
no VM boots and no evidence is captured, so it needs no free space to make
some. Prepared disks and sandboxes go only for a filesystem that holds
them: a VM's disks are not on Docker's storage, nor a container's on the
session VMs' disks, so neither is removed for the other, and the data
filesystem counts for both. When free space drops below the growth line plus 4 GiB, Cloudfield
first removes every [spare session](enhanced-sessions.md#spare-sessions),
then frees the same prepared disks and closed sessions' sandboxes without
waiting for the 5 minutes, noting `... because disk space was low; ...`. It then frees
what open sessions and members would lose, in this order, until it is back
above, and after them every cache, image and scratch directory nobody uses:

1. The saved memory of sleeping Enhanced session VMs whose agent restores
   its conversation, the longest asleep first
   ([Sessions in VMs](#sessions-in-vms)). The timeline notes `Deleted this
   sleeping session's saved memory because disk space was low; it starts
   again from its disk when it next wakes, and restores its conversation`.
   Open sessions whose conversation would not come back in a new process,
   Standard ones among them, keep theirs, and so do sessions the memory
   guard saved while their agent worked ([Recover from memory
   pressure](#recover-from-memory-pressure)).
2. Checkouts of every finished session, whatever their age. Skipped when
   `--checkout-ttl` is negative.
3. Other members' stopped environments. Anything they installed and
   did not save with `cfd env save` is lost; their homes are kept.
4. With `session-runtime vm`, the environment containers the server stopped
   in Docker when it started with `vm` ([Sessions in virtual
   machines](environments.md#sessions-in-virtual-machines)), one member's at
   a time; one that is still running is kept. What the member installed in
   it and did not save is lost; it would have come back only with
   `session-runtime` set back to `docker`. The server logs `vm runtime:
   removed a terminal container a VM replaced` for each. The image a
   container was created from, unless it is still the member's saved or
   previous image, goes in the next image cleanup: the one that ends this
   pass if space is still short, otherwise the hourly one.

A save of a session VM's memory may take free space below the growth line,
and it starts this cleanup like any other fall below the growth line plus
4 GiB. So after the memory guard or idle sleeps have saved VMs into the save
band, the next pass deletes the saved memory of the sessions asleep longest
(step 1) until that line is free again, once the spares, prepared disks and
closed sessions' sandboxes are gone. The band comes back that way, and not
as sleeping sessions wake: a woken VM keeps its memory file, which no
cleanup frees, until its session sleeps again, stops or starts from its
disks. While free space is below the growth line, the disk guard described
below also pauses session VMs whose disks grow.

If that is not enough, the launch is refused:

```text
scheduler: insufficient disk headroom: <filesystem> has <n> free bytes and <n> bytes booked by writes under way; a launch needs <n> bytes above the <n> kept free (the <n> reserve, <n> for saving session VM memory): <n> bytes short; disk cleanup found nothing more to free at <time>, and runs again when a session closes, sleeps, wakes or is deleted, or 5m0s after that
```

The end says what disk cleanup is doing: the above after a pass that freed
all it could, `disk cleanup is running now` during one, and otherwise `disk
cleanup runs again within <poll interval>`. A launch that every filesystem
would hold but for what writes under way have booked ends `no disk space has
to be freed for it now: writes under way have booked the room, and what they
write may still leave too little free once they end` instead. It says nothing of memory, which is checked after disk. A
filesystem that lacks room is named ahead of one that only bookings hold.
Any other write the ledger
refuses reports the same figures with its own name in place of `a launch`.

A pass that ran that whole order and left the filesystem below found
nothing more to free. Cloudfield does not run it again until what it reads
of the sessions changes or 5 minutes pass: a session or an environment
terminal starts or is removed, a session closes or is resumed, is saved
to disk or woken from it, or a closed session's evidence capture is made.
Launches and wakes refused meanwhile wait for a pass under way and share its
result instead of each running their own.

Image cleanup, at server start, hourly and in these passes, untags from Docker
only the standard and browser image tags listed in
`<data-dir>/scheduler/default-images`, one per line, once nothing of this
server uses them, and drops them from the list. With `session-runtime vm`, it
also untags from the server's own image store under `<data-dir>/vm/images`,
which no other server uses, every default standard tag nothing of this server
uses, and every such default browser tag when the browser image is the release
default; the list does not govern that store. A server lists its build's
default `ghcr.io/3xdevops/cloudfield-standard:<tag>` (`aether-standard` for a release whose manifest lacks it) while it runs on it, and keeps the same tag under the other name. A server
started with another `--standard-image` lists no tag of that default, so a
test server started with `--standard-image busybox:1.36` leaves a real
server's standard images alone. A server lists its build's default
`ghcr.io/3xdevops/cloudfield-browser:<tag>` (or `aether-browser`) once Docker has created a session's
browser companion from it, and only when the browser image is the release
default. A companion in a session VM runs from the browser disk the VM booted
with and lists nothing, and resuming a paused companion lists nothing either,
since it keeps the image it was created from. A test server built at a
release tag that opens a browser lists the browser tag too, unless it is
started with another `--browser-image`.

The list holds the tags this server used, not tags no other server uses.
Docker keeps one set of tags per daemon: when two servers on one daemon both
used a tag, the first to stop using it untags it, and the other's next session
waits for a pull. Give each Cloudfield server a Docker daemon of its own.

The first start after an upgrade to a version with this list lists the default
tags this server's members and environment terminals use. An older tag in
Docker none of them uses stays until you run `docker rmi <tag>`, as does a
browser tag Docker created a companion from before the upgrade to a version
that lists browser tags. When the file
cannot be read or a line is not a tagged image reference, no image is removed
from Docker and the server logs `scheduler: the image record cannot be used;
no Docker image is swept` with the error, which names the file, and the line
when a line is wrong; delete the file and the next cleanup starts a new list.

With `session-runtime vm`, a session's disks are sparse files that grow as
it writes, so a running session can take the room kept for memory saves.
When the Cloudfield data filesystem first falls below the growth line, the server
notes each VM's disk use, and every 5 seconds after that pauses every session
whose disks have grown by 64 MiB or more since that point and stops its whole
VM, so root in it cannot write either. Measuring against the point it fell
below, not the previous check, catches a session filling the disk slowly as
well as one filling it fast. Its timeline notes `Paused: the server is low on
disk, and this session's disks were filling it. It resumes on its own once
there is space again.` A session that grew less is never paused. A VM that is
not a session, such as an environment terminal, is only logged (`a VM that is
not a session is filling the data filesystem`). Once free space is back above
the growth line plus 4 GiB, the sessions it paused resume and note `Resumed: the
server has disk space again.`; one you paused, resumed, closed or woke
yourself is yours, and the guard leaves it. A Standard session whose agent
was not running resumes with its shell, and the agent stays stopped until
you choose **Resume** or **Start a new conversation**
([When the agent exits](terminal.md#when-the-agent-exits)). When a resume
fails, the timeline notes `Could not resume this session now that the server has disk
space again. ... Error: <error>` and the guard tries again 5 seconds later,
doubling the wait after each failure. After the eighth failed try, about 10
minutes in, it notes `Stopped trying to resume this session, ... Resume it
yourself. Error: <error>` and leaves the session paused for you to resume. A
session that fills the disk again within 10 minutes of the guard resuming it
stays paused until you resume it
(`Paused again: ...`). While a session is held, its Files view and closing it
wait for the resume. A server restart leaves a held session paused with its
VM stopped, and it resumes the same way. Files a session deletes give their
space back to the host.

A session's home lives on the server rather than on a VM disk, so the guard
does not count it. Instead, while the Cloudfield data filesystem is below the
reserve, no VM takes new space in its home, or in any other server file it
reaches through the [file service](vm-guest.md#the-file-service): appending
to a file, writing past its end or into a hole, writing to a new file and
lengthening one with `truncate` fail with `No space left on device`. `df` in
a VM session never counts the reserve as available, so it shows none
available in the home while they fail. They fail for an agent's own files in
the home too, such as its conversation log and shell history: what the agent
could not append is missing when it later resumes the conversation from that
log. Overwriting what a file already holds, shortening or emptying it,
deleting, renaming, and creating directories, links and empty files keep
working. A file a VM shortened or emptied while the filesystem is below the
reserve can be written again up to the disk space it held before, so an agent
that empties its login file and writes the refreshed login saves it, unless
the new login needs more disk blocks than the old one. A tool that writes a
new file to rename over the old one fails, and the old file stays. An agent
install or update running meanwhile fails with the installer's own
out-of-space error. Writes that take space work again within a second of the
reserve being free. A negative `--min-free-disk` turns this off. The home of
a Docker session is a bind mount and is not held to the reserve.

Attaching, messaging, pulling, closing, killing and deleting sessions keep
working below the reserve, and so does reopening a closed session whose container
is still there. Waking a sleeping session, or starting a closed one's stopped
container, creates no session disk, so it needs only 1 GiB free above what
is booked by writes under way, not the reserve. With less it is refused with the
error above, which then names nothing kept free. Waking a saved VM writes
nothing to the data filesystem: the VM's memory is mapped from its saved
memory file, which stays on disk for as long as the woken session runs and
which disk reclaim cannot free. Its next idle sleep, or the save after a
wake that failed, writes a clone of that file plus the memory that changed,
and only while the reserve stays free: the server books all the memory
the VM holds, which the changed memory is part of, a save without room is
not started, the VM runs on, and the server logs
`scheduler: no room on disk to save the VM's memory: ...` with the ledger's
figures ([Sessions in VMs](#sessions-in-vms)). A start
from a VM's disks, as after disk reclaim deleted its saved memory, books
what it writes: the disk of an agent program that changed in the member's
home since its last disk was built, with the copy it is built from (the
program is at most 2 GiB), is skipped without the room an optional write
needs, and the home serves the program; a copy of a closed session VM's
package cache, when you reopen it while the server still copies that cache
for the member's next session, is refused below the reserve, and the reopen
fails with the ledger's error; the helper disk, built once for each server
binary, needs only its own bytes. Two writes are not booked, as their size is
not known before they are made: the browser's disk, after a server
update brought another browser image, and any image pulled for the first
time. The 1 GiB of a wake is booked while the session wakes, not
held afterwards: a woken session VM whose disks then grow is paused as
described above, and a woken Docker session, like a running one, is not. To
free space yourself:

1. Open **Insights → System** to see what uses the space.
2. Delete sessions you no longer need with **Delete run** or `cfd delete
   <session-id>`. That removes the checkout, transcript and records; the
   published branch, the timeline and the cost totals stay.
3. Free retained sandboxes with **Free retained sandboxes…** (admins).
4. Retry the launch.

| What grows | What frees it |
| --- | --- |
| `checkouts/` | The checkout cleanup after `--checkout-ttl`, or deleting the session. |
| `transcripts/` | Deleting the session. |
| `aether.db` | Deleting runs or the workspace frees pages inside the file for new rows. The file shrinks only when you rebuild it ([The database file](#the-database-file)). |
| `repos/` | Nothing. Every push and session branch is kept. |

Archiving a session (**Archive finished sessions…** or `cfd archive <session-id>`) only
hides it and frees nothing. **Archive finished sessions…** also offers live
sessions idle and done for over a day; it closes each one you leave checked
before archiving it.

`scheduler: host capacity unavailable: ...` means Cloudfield could not measure a
filesystem or host memory, for example a Docker daemon whose storage it cannot
see or a probe that timed out. Fix what the error names; free space in `df`
on a different machine does not count. When Docker does not answer, the error
ends with `the server's operator can check Docker with: sudo systemctl status
docker`. If a filesystem cannot be read at all, the disk check lets the launch
through.

### The database file

`aether.db` does not shrink when rows are deleted or rewritten. SQLite
overwrites what they held with zeros (`secure_delete`), keeps their pages in
the file as free pages and fills them before it grows the file. A copy of
the file keeps them, and so does the clone an update takes of the database
([A server stop that takes long](#a-server-stop-that-takes-long)); the full
copy it writes where it cannot clone leaves them out.

A `run.overlap` event records the files a session shares with other open
sessions, each time they change
([Conflict radar](teams.md#conflict-radar)). Older servers stored every
shared path in each event, hundreds of kilobytes when many sessions shared
many files. The server now stores the first three paths and a count for
each of those sessions, and rewrites the events stored the old way as that
summary, which is what every read of them already answers. It does so by
itself after each start, once the open sessions are reconnected: oldest
first, 250 ms apart, 8 events in a transaction or fewer, because the event
that brings a transaction to 2.5 MiB ends it. A restart resumes where it
stopped, and a start with nothing left to rewrite reads only the events
stored since the one before. A transaction that fails, as when another
writer holds the database for more than 5 seconds or the disk is full, is
tried again: after 500 ms, then twice as long after each failure in a row,
an hour at most.

The server logs `events: rewriting stored overlap events as summaries` once
a pass has rewritten its first events, and `events: rewrote stored overlap
events as summaries events=<n> freed_in_file_bytes=<bytes>` when it ends. A
failed transaction is logged as `events: rewrite stored overlap events as
summaries; trying again in=<wait> error=<error>`. An event whose stored
payload cannot be decoded is passed over and logged, each time the pass reads it, as `events: leave a
stored overlap event as it is seq=<n> error=<error>`. In testing, 2,000
events of 310 KB took 90 to 102 seconds, and a transaction of 8 of them
held the database's write lock for about 25 ms at the median and 750 ms at
the longest, most of it overwriting the old lists. A transaction of one
3 MB event held it about as long. An event published meanwhile waits for
the transaction to end, so a live update reaches the dashboard that much
later.

The rewrite frees pages and so stops the file growing; it does not shrink
it. To see how many bytes of the database are free pages, with the server
running (`sqlite3` is SQLite's command-line shell, from the package of that
name; where `/var/lib/aether/cloudfield.db` exists, name that file in both
commands):

```sh
sudo sqlite3 -readonly /var/lib/aether/aether.db \
  'SELECT freelist_count * page_size FROM pragma_freelist_count(), pragma_page_size();'
```

To return them to the filesystem, rebuild the file with the server stopped:

```sh
sudo systemctl stop cloudfield-server
sudo sqlite3 /var/lib/aether/aether.db 'VACUUM;'
sudo systemctl start cloudfield-server
```

The server never runs `VACUUM` itself, because of what it costs:

- The server is down until it ends. Sessions keep running and are
  reconnected at the start ([What happens when](#what-happens-when)).
- It needs free disk for the data that remains, twice: a copy in `/var/tmp`
  (`sudo SQLITE_TMPDIR=<directory> sqlite3 ...` puts it elsewhere) and as
  much again in `aether.db-wal` beside the database. The data that remains
  is the file's size less the free bytes above. In testing, a 559 MB file
  with 240 MB of free pages needed 316 MB in `/var/tmp` and a 320 MB
  `aether.db-wal`, took 11 seconds and left a 318 MB file.

## Recover from memory pressure

Every launch and wake checks two things. Available memory (`MemAvailable`)
must cover the floor, the larger of 2 GiB and a tenth of the host's memory,
plus what the start takes and what starts already admitted have yet to take;
otherwise the error ends `<n> available bytes; reserve <n> bytes plus ...`.
Memory ceilings (`--run-memory`) are never counted, only what sessions hold
now.

- A launch takes 512 MiB while it runs, an Enhanced one until its agent has
  started. On a hosted test runner a 2 GiB session VM held 159 MiB of the
  host once booted; what it grows to later is memory the next check sees as
  used.
- The wake of a saved session VM takes the size of its saved memory on
  disk, the most the woken guest reads back in: a wake maps the saved
  memory and loads a page when the guest first uses it. After the wake it keeps
  counting what the VM has not loaded yet, until the VM holds all of it,
  stops, or has held no more for a minute, which the server measures every
  5 seconds. While that measurement fails, nothing changes but the minute.
  A saved size that cannot be read counts as the VM's cap, its memory plus
  512 MiB.

The server's own cgroup must also not be stalling on memory: its `memory.pressure`
`some avg60` must stay below 10%, which means tasks in the server's cgroup were
blocked on memory for under 6 s of the last minute. Otherwise:

```text
scheduler: insufficient host memory headroom: the server stalled on memory for <n>% of the last 60s (its cgroup's memory.pressure, some avg60); launches are refused at 10%
```

Only the server's cgroup counts. A session that thrashes inside its own memory
limit reclaims within its own cgroup and does not refuse launches, although it
raises the host-wide pressure that **Insights → System** charts (`some avg10` of
`/proc/pressure/memory`). To read the number the gate uses, for the service:

```sh
cat /sys/fs/cgroup"$(systemctl show -p ControlGroup --value aether-server)"/memory.pressure
```

For a foreground server, take its PID from the `aether-server serve` process
(sessions run `aether-server mcp` processes that the host also sees):

```sh
cat /sys/fs/cgroup"$(cut -d: -f3 /proc/"$(pgrep -of 'aether-server serve')"/cgroup)"/memory.pressure
```

A foreground server shares its cgroup with the shell that started it, so
memory-heavy jobs in that shell count toward the server's stall. Without
cgroup v2, with the server in the root cgroup, or without `memory.pressure` for
its cgroup, the stall check is skipped and the server logs that once. A file it cannot read or
parse refuses launches with `scheduler: host capacity unavailable`, like the
other probes.

A launch or wake that memory refuses first saves idle session VMs to disk,
those asleep in memory before any that is awake, the longest asleep or
idle first, until twice the floor plus what the start and the
starts in flight take is free, then checks once more. The launches and
wakes of a burst take this step one at a time, each measuring again first:
it counts the room the saves before it freed and what the starts admitted
before it have yet to take, so it saves only what is still missing. It waits at most 30
seconds for any one save: a save still running then goes on alone, and the
check runs at once, so the launch or wake is likely refused until that save
lands. It never saves a VM
whose agent is working. It saves none when all idle VMs together hold too
little to admit the start, or when only the server's own memory pressure
refused it.

With `--session-runtime vm`, the server stops VMs from taking the host's
last memory in two steps: a brake that freezes them at once, and a memory
guard that then frees memory by saving them to disk.

[Spare sessions](enhanced-sessions.md#spare-sessions) go before either
touches a member's session. A launch or wake that is short of memory
removes every spare and measures again before it saves an idle VM. The
guard removes them whenever less than twice the floor is free, a memory
stall has lasted, or a session it saved waits for memory to wake, and saves
nothing on that check. As after a save, only a stall that then lasts 30
seconds again has it save a session. A spare counts as still there from
the creation of its VM until the destroy of that VM has returned, so
nothing is saved while a spare's VM holds memory; the rest of its removal
is not waited for. A destroy that fails counts as returned: the VM may
still be there, the log has `scheduler: destroy container` with the error,
and the server retries the destroy. The
brake cannot wait for a removal: on a check that finds memory below the
floor it freezes as described below, which takes nothing from a session,
and starts the spares' removal. A spare's VM is never frozen
or saved: while it waits its vCPUs are stopped, and it keeps its memory. A spare is made only while twice the floor plus 1 GiB, and what
admitted starts have yet to take, is available, and never while the guard
is saving VMs, the host stalls on memory, a saved
session waits for memory or a
[launch waits for room](#a-launch-that-waits-for-room). On disk it is made
only while the growth line plus 5 GiB is free, 1 GiB above the line disk
reclaim removes spares at. The log has `scheduler: removed a spare session
member=<member id>` for each one removed for room.

The brake reads `MemAvailable` from `/proc/meminfo` every 500 ms. Below the
floor it freezes every session's VM by writing `1` to the
`cgroup.freeze` of its unit under `/sys/fs/cgroup/aether.slice`. That takes
one write per VM, no new process and no answer from systemd, Cloud
Hypervisor or the guest, so it works on a host with no memory left. A
frozen VM runs no vCPU: its guest allocates nothing, keeps all its memory,
and answers nothing, so its terminals, messages and file views wait. A VM
asleep in memory ([Sessions in VMs](#sessions-in-vms)) is not frozen: its
CPUs are stopped already, so it takes no more memory, and its Changes and
Files views go on showing the last recorded state. A frozen VM's
timeline says `Paused: the server was running out of memory. It carries on
by itself once memory is free again. If it has to be saved to disk for
that, it wakes with every process where it was.`, at most once in 5
minutes. A session the server is working on needs its guest to answer, so
the brake leaves it running until that is done: one it is launching, an
Enhanced one until its agent has started and taken the messages held for it,
waking once admission lets the wake go ahead, closing, killing, finishing,
saving because it is idle, or taking up after a restart, an Enhanced
session whose agent it restarts, and a Background session whose turn it
ends. Once
`MemAvailable` is back at the floor it thaws one VM each check, the longest
frozen first; if that takes the host below the floor again, every VM
freezes again. A woken VM still loading its saved memory keeps that memory
set aside for as long as it stays frozen. Every frozen VM so ends either
thawed or saved to disk and woken later.

A server that stops with less than twice the floor free leaves the VMs
frozen: thawed at once, they would run with nothing watching them. The stop
waits for a frozen guest only within fixed bounds. It lets go of what runs
in the VMs in steps, one after another, each step for every session at
once: kept terminals, 5 seconds to close their input; `cfd ssh`
commands, up to 22 seconds to stop them; Enhanced agents, 9 seconds, as
measured in a real frozen VM: 3 for the keeper to confirm a detach, 1 for
the ack of the last output the server recorded, and 5 to close the input;
Codex app-servers, 5 seconds to close their input. Frozen guests so add at
most about 41 seconds to a stop, within the `TimeoutStopSec=90` of
`aether-server.service`. Before those steps the stop waits for the agent of
an Enhanced session launched just before it to start, which takes seconds
and gives up after 1 minute; a start that hangs that long while guests are
frozen takes the stop past its 75 seconds, and the server exits as if killed
([A server stop that takes long](#a-server-stop-that-takes-long)). The next server adopts each agent as after a kill
([enhanced-sessions.md](enhanced-sessions.md#restarts-and-failures)). The
server that starts, after a stop or a crash, never lets a frozen VM run to
take its session up. It takes the session up asleep, marked to wake, and
thaws nothing until it has taken every session up. Then the memory guard
saves those VMs to disk as they stand while the host is short, the brake
thaws them one a check once it is not, and the guard wakes each on its own
once its memory fits above twice the floor, as a session it saved; one
that was never saved needs no room, since it holds its memory already. A
VM whose
save the stop interrupted is saved, or woken, the same way. To thaw
them yourself on a host whose server stays down:

```sh
echo 0 | sudo tee /sys/fs/cgroup/aether.slice/aether-vm-*.service/cgroup.freeze
```

The floor is sized for the fastest growth measured. On a 29 GiB host, three
session VMs filling 5.5 GiB each at once took 1.4 GiB/s, 1.5 GiB/s at the
peak, and ran the host out in about 10 seconds, before the first save had
finished. That host's floor is 2.9 GiB, which such a burst takes 1.9
seconds to use, so the freeze lands with at least 2.1 GiB left. If nothing
can be saved, because no saved memory fits on the disk or every save
fails, and nothing else frees memory, the VMs stay frozen. So does a VM
the guard never saves while everything it can save is not enough: a
Background session's, a session waiting for an answer or changing mode or
account, and one with a delivery, an exec such as a port forward, or a
browser operation in flight, which a frozen guest never finishes. Kill or
close sessions, which thaws theirs, or free memory or disk.

The memory guard reads `/proc/meminfo` and
`/proc/pressure/memory` every 5 seconds. It starts when available memory
falls below the floor, or when the host stalls on memory: `full avg10` at
60% or more for 30 seconds, which means every task was blocked on memory
for most of the time. Those are systemd-oomd's defaults, where it starts
killing. The guard never kills a session. It saves running session VMs to
disk, with every process in them, as an idle sleep does
([Sessions in VMs](#sessions-in-vms)), in this order:

1. a closed session's VM that its close could not stop, and the still
   running VM of a session recorded asleep, such as one a restart took up
   frozen; a closed session's is stopped rather than saved;
2. an open session whose agent is idle, the longest idle first;
3. when none is idle, the session holding the most host memory, even while
   its agent works. A VM's host memory is what its unit holds, guest page
   cache included ([vm-guest.md](vm-guest.md)).

Ahead of all of them it saves a VM the brake has kept frozen for 30 seconds
or more while it holds a lock on a home file, the longest frozen first
([vm-guest.md](vm-guest.md#the-file-service)).

While less than twice the floor is free it saves one VM each check; above
that, one more each time a stall lasts 30 seconds again, and never one
whose agent works: such a stall may come from outside the VMs. A VM it
saves while less than twice the floor is free is frozen first and saved as
it stands, without
the sync and the wait for dropped page cache an idle sleep makes
([vm-guest.md](vm-guest.md#limits-stats-and-the-clock)), which would let its guest run and
take memory. A guest the brake froze cannot say whether it is busy, so a
session saved after the brake froze it always wakes on its own, also when a
launch or wake saved it to make room. It skips a
VM whose memory is unknown or would not leave the data filesystem its
reserve above what is booked by writes under way
([Recover from disk pressure](#recover-from-disk-pressure)), and for 5
minutes one whose save failed. A save that leaves the data filesystem less
than the growth line plus 4 GiB free starts disk cleanup, which can delete
the saved memory of the sessions asleep longest. A save waits for Cloud Hypervisor to finish
writing the snapshot, for as long as writing the VM's memory at 20 MiB/s
takes plus 2 minutes, but the guard waits for it at most 30 seconds. A
save still running then goes on alone and ends that check. The next check
measures memory again without counting what that save will free, so it may
save another VM meanwhile: a save that hangs holds the guard up no longer.
A save that fails leaves the VM running; a VM that
died instead ends its session as any VM that
died, also when the server is shutting down: `failed`, with its work
committed from its disks. So does, at its next wake, a session recorded
asleep whose VM stopped before it was saved, unless it can start again
from its disk ([Sessions in VMs](#sessions-in-vms)). It stops once
twice the floor is free and `full avg10` is below 60%. Then a session it
saved while its agent worked, or while its guest still used the CPU, wakes
on its own, one at a time, the first saved first among those whose memory
fits above twice the floor. That wake passes the same check as any wake, so
the guard never wakes one into memory another is still loading. A message
queued behind the turn of an Enhanced session saved while it worked is kept:
it starts its turn when the woken turn ends, also after a server restart
while the VM was saved. If the session ends before an agent takes it, the
message reads **Not sent**. The guard
does not wait for it: a wake that hangs leaves the guard saving the other
VMs every check, and holds up only the next wake. A wake that
admission refuses is tried again at the next check; one that fails otherwise is not, and its timeline says
`Could not wake on its own once memory was free again: <error>`. Its turn
carries on where it was, as across a server restart; a model call the save
cut off fails as on a network outage, and the agent retries it. Every other
saved session wakes on its next use. The timeline of each saved session
says
`Saved to disk while it worked: the server was running out of memory.`,
`Saved to disk: the server was running out of memory.` for an idle session
the brake had frozen, or
`Saved to disk early: the server was running out of memory.` The server log
has `scheduler: memory guard:` lines. `--run-sleep-after 0` does not turn
the guard or the brake off.

Memory the host runs out of all the same, taken by something outside the
session VMs, such as an environment terminal's VM, which the brake does not
freeze, or faster than the brake's check, goes to the kernel's OOM killer,
which ends the process with the highest score first:

| `oom_score_adj` | Processes | Set by |
| --- | --- | --- |
| 500 | Every process in a Docker session container or browser companion | The server, when it creates the container |
| 0 | A session VM's unit: Cloud Hypervisor, which holds the guest's memory, and its file services. Also every other service on the host | systemd's default; the unit sets none |
| -500 | The server | `OOMScoreAdjust=-500` in its unit, which the server also sets on itself when it starts |

So container processes go first, one at a time, then the session VM
holding the most memory, whose whole session ends, and the server last.
`journalctl -k | grep -i 'out of memory'` names a killed VM
`cloud-hyperviso`, the kernel's 15-character cut of `cloud-hypervisor`.
Inside a VM, the guest's own OOM killer ends session processes at the
session's memory limit and never the helper
([vm-guest.md](vm-guest.md)).

To recover, close or kill sessions. A closed Standard or mode-switched
session's paused container still holds its memory; **Free sandbox…** releases it. An idle
Enhanced Claude Code session frees its memory on its own after
`--run-sleep-after` ([Idle sleep](#idle-sleep)), and so does any idle session
in a VM. A closed session VM or Enhanced session frees it as soon as it is
closed. Running work in a container is never stopped to make room.

## A session held back for CPU or memory

The server reads each session VM's unit cgroup on the host
(`/sys/fs/cgroup/aether.slice/aether-vm-<run id>.service/`: `cpu.stat`,
`cpu.pressure`, `cpu.max`) every 10 seconds and keeps about a minute.
`run.held` ([local-gateway.md](local-gateway.md)) answers with up to two
CPU lines. They say "this session's VM" because the unit also runs Cloud
Hypervisor's and the file server's threads, and they never name another
session.

| Line | Shown when | What helps |
| --- | --- | --- |
| `This session's VM reached its limit of 2 CPUs in 120 of its last 600 periods. An admin sets the limit in Settings → Server → Session limits.` | The limit stopped the unit in at least 10 periods, and in at least 10% of them | A higher limit, which an admin sets |
| `This session's VM waited for CPU in 38% of the last minute: the machine is busy.` | A thread of the unit waited for a CPU in at least 10% of the window | Nothing for this session while other work holds the server's CPUs: more vCPUs make it worse for the others |

Time the limit stops the unit counts as waiting too, so with both lines the
second ends at "the last minute.". A window other than a minute is given in
seconds. There are no CPU lines for a VM waiting on the model or on disk, for a
frozen, paused, sleeping or stopped VM, in its first 30 seconds of readings, or for a
session in a Docker container. The waiting line cannot tell other work from
the VM's own threads queueing for fewer free CPUs than they number: two busy
threads in one cgroup on a one-CPU host read as 100% waited. A session's VM
that is starting or waking is ahead of the others for CPU until its agent
has opened or its terminal has printed
([environments.md](environments.md#sessions-in-virtual-machines)), so
the others wait for it.

`run.held` also says when the [memory brake](#recover-from-memory-pressure)
froze the VM or the memory guard saved it to disk, also while the VM is
asleep. A line about a freeze or a save that ended stays for an hour.

| Line | Shown when |
| --- | --- |
| `This session's VM has been frozen for 12 min: the server was running out of memory. It carries on by itself once memory is free again.` | The brake keeps the VM frozen. For a VM a server before this one froze, `for 12 min` reads `since before the server restarted` |
| `This session's VM was frozen for 45 s, until 3 min ago: the server was running out of memory.` | The brake's last freeze ended, thawed or saved, in the last hour |
| `This session's VM was saved to disk 4 min ago: the server was running out of memory. It wakes on its own once memory is free again.` | The VM sleeps, saved for memory. The last sentence is `It wakes on its next use.` when the guard does not wake it itself: the session was idle, or the guard's wake failed |
| `This session's VM was saved to disk for memory for 10 min, until 2 min ago.` | The VM woke from a save for memory in the last hour |

The guard freezes a VM for the length of its save too; that freeze has no
line of its own. The server keeps these facts in memory only: after a
restart it tells of a VM it finds frozen, and of no earlier freeze or save.

The session's own agent reads the same lines as `vm_held_back` in `aether-internal
status` and `aether_status` ([coordination.md](coordination.md)), as
evidence, not proof, that a timeout was the machine's and not its work's.

## Capture an unresponsive host

If the server stops answering while CPU and memory look free, capture evidence
before you restart anything, reboot, prune Docker or kill processes. Run this
in a root shell (`sudo -s`) on the server host. It writes to a private file
and gives each Docker command five seconds:

```sh
umask 077
capture=$(mktemp /tmp/cloudfield-capture.XXXXXX)
{
  date -Is
  systemctl show aether-server docker -p Id -p MainPID -p TasksCurrent -p TasksMax \
    -p LimitNOFILE -p LimitNPROC
  systemctl status aether-server --no-pager -n 80
  journalctl -u aether-server -u docker -b --no-pager -n 200
  journalctl -k -b --no-pager -n 200
  journalctl -u aether-server -u docker -b -1 --no-pager -n 200
  journalctl -k -b -1 --no-pager -n 200
} >"$capture" 2>&1

pid=$(systemctl show aether-server -p MainPID --value)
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
  timeout 5s docker ps --filter label=aether.managed=true \
    --format 'table {{.ID}}\t{{.State}}\t{{.Names}}' | sed -n '1,50p'
  timeout 5s docker stats --no-stream \
    --format 'table {{.Name}}\t{{.PIDs}}\t{{.CPUPerc}}\t{{.MemUsage}}'
} >>"$capture" 2>&1
printf '%s\n' "$capture"
```

The previous boot's logs need a persistent journal. Keep the capture out of
the repository and redact it before you share it: log lines, command lines,
paths and socket names can be sensitive. Do not send `SIGQUIT` to get a stack
dump; it stops the server.

## Recover from a failed server update

`cfd server update` downloads and verifies both binaries before it replaces
either, so a bad tag or a failed download changes nothing. A scheduled update
that fails on the network or the release host is retried at the next idle
moment, up to three times, then recorded as `failed`.

After the swap, the new version must open and migrate the database, then bind
its SSH listener and recover the sessions within 5 minutes of migrating. If it
fails to finish booting twice, or misses those 5 minutes, Cloudfield rolls back:
the previous binaries go back into place, and if the schema already changed,
the database copy taken before the update is restored. Every change made after
that copy is lost.

1. Read the result:

   ```sh
   cfd server update --status
   ```

   ```text
   update            rolled_back v0.8.0 -> v0.9.0
   error             v0.9.0 started 2 times without finishing its boot: store: apply migration 91: ...; database restored to the copy taken at 2026-10-16T09:12:03Z; everything the server stored in the 14s since is lost, including what sessions reported
   ```

2. Fix the cause the error names.
3. Update again.

An error ending in `rollback incomplete: <error>` means a file could not be
put back, and the server exits without starting either binary. A binary that
cannot start at all cannot roll itself back either. Restore the previous
binaries by hand as described in [install.md](install.md#upgrading).

## A server stop that takes long

Nobody reaches the server from the moment it begins to stop until the next
one serves. A stop takes a few seconds. The server logs each step of it
with its time, in the order the steps run:

```text
INFO stop: step done step=terminals took=0s
INFO stop: step done step=ssh took=0s
INFO stop: step done step="scheduler: enhanced agents" took=0s
INFO stop: step done step="event log" took=0s
INFO stop: step done step=store took=27ms
```

A step still running after 3 seconds is logged then, with what it waits
on, and again when it ends:

```text
WARN stop: still in a step step="scheduler: enhanced agents" waits_on="each agent's keeper to confirm the detach, and each session's connection to close" after=3s
WARN stop: slow step done step="scheduler: enhanced agents" took=9.005s waits_on="each agent's keeper to confirm the detach, and each session's connection to close"
```

Read them with `journalctl -u aether-server -g 'stop:'`.

| Step | Waits on | Bound |
| --- | --- | --- |
| `serve loops` | The SSH listener, the scheduler's loop and its VM watchers, the edge link and the dashboard listener to return | The stop's 75 seconds |
| `terminals` | Every kept terminal's attachment to close, and its transcript to be written | 5 seconds for a guest that does not answer |
| `dashboard listener` | Open dashboard requests | 5 seconds |
| `ssh` | The handler of every client connection to return | 22 seconds for a `cfd ssh` command in a guest that does not answer |
| `assistant` | Each member's assistant to stop | 10 seconds |
| `scheduler: github sign-ins` | GitHub sign-ins under way to end | The stop's 75 seconds |
| `scheduler: background work` | What the scheduler started on its own: the supervision of each session and terminal, sleeps under way, spare sessions being made or removed, account moves, the start of an Enhanced session's agent, and the restart of a killed one | 1 minute for an agent that is starting or restarting |
| `scheduler: enhanced agents` | Each agent's keeper to confirm the detach, and each connection to close | 9 seconds |
| `scheduler: codex app-servers` | Each app-server's connection to close | 5 seconds |
| `scheduler: session titles` | The store to take titles not yet written | The stop's 75 seconds |
| `scheduler: session terminals` | Each session terminal's attachment to close | The stop's 75 seconds |
| `scheduler` | The six steps above | Theirs |
| `signing`, `adapters`, `service <name>`, `egress proxy`, `event bus`, `container runtime client` | Their own connections and background work to return | The stop's 75 seconds |
| `git engine` | Diff watchers, evidence prunes and checkout preparations to finish | The stop's 75 seconds |
| `event log`, `store` | SQLite to write the write-ahead log into `aether.db` and close | The stop's 75 seconds |
| `database snapshot` | Only in an update whose release migrates the database: the copy a rollback restores | None: it runs after the 75 seconds, and a full copy takes what the database's size takes |
| `new binary check` | Only in an update under systemd: the new `aether-server` to print its version | 30 seconds |

A bound in the table is the step's own, for a guest that does not answer.
The whole stop has 75 seconds from the signal, or from the moment an update
begins it, to the end of `store`. A stop still running then logs `stop: not
finished in time`, writes the stack of every goroutine to the journal, which
names what it waited on, and waits no longer: a stop for an update goes on
to the snapshot and the restart, and any other stop exits with status 1.
Either way the process ends as if killed. The bound is below the unit's `TimeoutStopSec=90`, so the
stacks are written before systemd kills the process. The next server takes
up sessions, agents, terminals and spare sessions as after a kill
([What happens when](#what-happens-when)): terminal output and session titles
the stop had not yet written are lost, as a kill loses them.

The database snapshot is the one step whose time grows with the host. Where
the data directory clones files (XFS with reflink, which session VMs need
anyway), the snapshot is a clone of `aether.db` that shares its blocks, made
while the server holds the database to itself with the write-ahead log
written into it: 14 ms for 64 MB and 22 ms for 4 GB in testing. Anywhere
else, or while another process has the database open, SQLite writes every
page again, and the server says so: `store: copying the whole database for
the snapshot, because it could not be cloned`. That copy took 16 seconds for
4 GB on a local NVMe disk in testing; older servers always made it, and on a
host with a 13.7 GB database every update that migrated kept the server down
for 1.5 to 3 minutes.

## Launch and mirror failures

A workspace with a mirror refreshes it from the upstream before a launch, unless
a refresh succeeded in the 10 seconds before: that launch starts from the
commit the refresh accepted, so a commit pushed upstream in those seconds is
not in it. The dashboard refreshes the mirror of the launch panel's
workspace, not of its extra repositories, when the panel opens and at most
every 5 seconds while you edit the task, so a launch right after typing does
not wait for the upstream. Its upstream fetch gives up after 10 seconds. The
session records the time of the refresh it started from as
`base_checked_at`. If the refresh fails, the launch is refused and no session
is created; Cloudfield never starts from an older accepted commit on its own.
When an accepted commit exists, the CLI prints a one-off retry from it:

```text
retry from cached <commit> with:
  cfd session --agent <agent> --mode <mode> --workspace <workspace> --account <member-id> --cached-base <commit> -- <task>
```

On Windows the line starts with `aether`: `cfd.cmd` would pass your task
through `cmd.exe`, which expands `%` and splits at `&`.

`--cached-base` applies to that launch only, and is refused when the base has
moved since. To repair the mirror itself (admins):

1. Read the diagnostic:

   ```sh
   cfd workspace mirror status --workspace <workspace>
   ```

2. Fix the cause from the server, not from your laptop. Check DNS and outbound
   access from the server host. For TLS errors, fix the server's git
   certificate trust; never turn verification off. For a deploy key, check
   that the key is still installed upstream.
3. Refresh with `cfd workspace mirror refresh --workspace <workspace>`.

A new or reconfigured mirror stays `pending` until an admin adopts a revision
of its current generation, and every launch is refused until then. The
refusal ends with the adopt command, and `cfd workspace mirror status` and
`cfd workspace mirror refresh` print it with the workspace's values filled
in:

```text
sessions cannot launch until an admin adopts revision <sha>
check that it is the upstream commit you expect on <branch>, then run:
  cloudfield workspace mirror adopt --workspace <workspace-id> --generation <n> --commit <sha> --yes
```

Compare `<sha>` with the upstream branch, for example with
`git ls-remote <source> <branch>`, before you adopt it. In the dashboard the
same step is **Repository → Advanced → Review source mirror → Adopt
candidate**.

An upstream that was rewritten or diverged stays held (`rewritten` or
`diverged`) until an admin reviews it and adopts the new revision with
`cfd workspace mirror adopt --workspace <workspace> --generation <n>
--commit <reviewed-sha> --yes`. Published session branches stay fetchable while a
mirror is failing.

## What the server did for want of memory or disk

`cfd-server status`, run on the server, prints the machine as the
server measures it before it starts or wakes a session, and what it did when
it was short:

```sh
sudo cfd-server status
```

```
memory   7.3 GiB available of 30.0 GiB; the server keeps 3.0 GiB, and a launch needs at least 0.5 GiB above that
         (more while other starts have yet to take theirs; the wake of a VM saved to disk needs what it saved)
stall    the running aether-server unit's cgroup over 60s, which refuses launches: 0.0%, limit 10%
stall    the host over 10s, which saves session VMs once it lasts 30s: 0.1%, limit 60%
disk     Cloudfield data filesystem: 122.6 GiB free of 500.0 GiB; the server keeps 50.0 GiB, 30.0 GiB of it for saving session VM memory, and a launch needs at least 1.0 GiB above that
         (more by what the running server's writes under way, such as a save of VM memory, have booked; this command sees neither that nor the filesystems of the server's container or VM runtime, which the server also checks)
VMs      3 awake, 0 frozen by the memory brake, 2 asleep in memory, 4 asleep on disk, 0 asleep with nothing kept; 1 of closed sessions still in memory
         (counted by the server 12s ago, at 2026-11-27T23:00:00Z; a running server that can write counts at least every minute)
last refused launch: 2026-11-27T22:10:03Z, session <run id>
  scheduler: insufficient host memory headroom: ...
last refused wake: none in 14 days

counted, in whole hours (UTC)        24 hours    14 days
refusal launch memory                       2          5
...
```

What it measures itself, and so prints while the server cannot answer a
request: memory, the two stalls and the data filesystem, with the options
in the config file. A server started before those options changed still
runs with its own, and the last line of the output says so. The server's
own stall is read from the cgroup of the running `aether-server` unit and
is left out when that unit is not running.

What it reads from the database, which it opens for reading only and never
creates, migrates or changes (SQLite may leave `aether.db-wal` and
`aether.db-shm` beside it): the session VM counts, the last refusals and the
counters. What it cannot read it says, `VMs      not read: ...` and
`history  not read, ...` with the error, after its own measurements. The VM
counts are the running server's, written when they change and at least
every minute: an older count means no server has written one since, because
it is stopped or cannot write. `awake` includes a session a member paused;
`asleep in memory` is a VM paused in memory for up to `--vm-unload-after`,
or one recorded asleep that the server found still running when it started
and could not save
([Sessions in VMs](#sessions-in-vms));
`asleep with nothing kept` is a VM stopped with no saved memory, or one
still being saved; the last figure is the VMs of closed sessions that can
still hold memory, until the guard stops them. A wake the server tried by itself is marked on the
last refused wake. The refusal is admission's text. Under the counters it
prints the share of the memory in use at memory and stall refusals that
session VMs idle for over an hour, or closed, held, and the mean and longest wait of the
waits that ended in a start. The two windows cover whole hours, so "24
hours" is the current hour and the 24 before it.

`server.capacity` ([local gateway](local-gateway.md)) returns the running
server's own view to any member: its memory and stalls, every filesystem it
checks, and its live VM counts. With `--min-free-disk` negative it lists no
disk and sets `disk_unchecked`; `disk_error` still says when the runtime
cannot be asked, which refuses every launch and wake. The session a refusal names, and the text of
a measurement that failed, which can name a path of the host, go to a super
admin only.

The server counts each time it was short of memory or disk and what it did
about it, and logs each one:

```sh
sudo journalctl -u aether-server | grep -E '(scheduler|subsessions|launch): capacity:'
```

```
INFO scheduler: capacity: refusal op=wake cause=memory run=<run id> available=... floor=... used=... idle_hour=... vm=0 text="scheduler: insufficient host memory headroom: ..."
INFO scheduler: capacity: save op=idle cause="" run=<run id> available=... floor=... used=0 idle_hour=0 vm=... text=""
INFO scheduler: capacity: freeze op="" cause="" run="" available=... floor=... used=0 idle_hour=0 vm=0 text="froze 3 session VMs"
INFO subsessions: capacity: wait-end op=subsession cause=started run=<run id> waited=2m10s text=""
```

The counts are kept in the database, in table `capacity_counts`, one row
per hour (UTC) and counter, so they outlast a restart; table `capacity_vms`
holds the latest VM counts. A server start deletes counter rows older than
90 days. A counter is a `kind`, an `op` and a `cause`:

| `kind` | Counted when | `op` | `cause` |
| --- | --- | --- | --- |
| `refusal` | Admission refused a start for memory or disk | `launch`, `launch-retry` (the server trying a waiting launch or subsession again), `wake`, `wake-auto` (a wake nobody asked for: the memory guard waking a VM it saved while it worked, or the sweep waking a session idle for seven days to close it), `boot` (a stopped VM booted to commit its work), `start` (any other container or VM: a member's environment terminal, an agent sign-in, the assistant's container, a browser, an agent update, a move to another account) | `memory`, `stall`, `disk`, `unknown` (a measurement failed or timed out behind other admissions) |
| `wait` | A launch or a subsession the server had no room for began to wait, once for each | `launch`, `subsession` | |
| `wait-end` | One that waited stopped waiting | `launch`, `subsession` | `started`, `refused`, `cancelled`, `expired` (a launch only) |
| `pass` | A launch was admitted while launches waited for room | `launch` | |
| `freeze` | The memory brake froze at least one session VM, once each time it engages | | |
| `freeze` | A session VM's brake freeze ended, thawed or saved; `waited_seconds` is how long it was frozen, to the nearest second, and for one that ended in a save until the save was done | `thawed` | |
| `save` | The memory guard, or an admission short of memory, saved a session VM to disk | `idle`, `working`, `closed` (a closed session's VM, stopped and not saved). `working` is the agent's state when the guard listed the VMs it could save: a VM whose agent was idle then but whose guest was busy, or that was frozen, wakes as a working one yet counts `idle` | |
| `save` | A session VM was saved to disk while its agent had a live background task it does not wait for, which only an Enhanced Claude Code session reports: by the idle sleep, or by the memory guard or an admission short of memory, which also count it above | `background` | `idle-sleep`, `memory` |
| `vm-time` | Written about once a minute while session VMs are awake | `awake`: `waited_seconds` is the time session VMs were awake or frozen, summed over the VMs, counted every 5 seconds as the fewer of that count and the one before | |

`vm-time awake` is not logged, and `server.capacity` and
`cfd-server status` do not list it with the counters:
`server.capacity` gives it as `awake_vm_seconds_day` and
`awake_vm_seconds_fortnight`. Divide another counter by that / 3600, when it is there, for a
rate per hour of awake VM: the seconds frozen (`freeze thawed`) or the saves
of working VMs (`save working`), or the saves with a live background task
(`save background`). A released dashboard lists `freeze thawed`
under "All N counters".

Each row holds the `count` and the sum of each event's figures, in bytes:

- `available_bytes` and `floor_bytes`: available memory and the floor
  admission keeps, for a memory refusal, a freeze and a save (measured
  before the save).
- `used_bytes`: the memory in use at a memory or stall refusal. It is read
  when the event is counted, after any pass that saved idle VMs for that
  admission, so it is not the same instant as `available_bytes`.
- `idle_hour_bytes`: what session VMs idle for over an hour, and the VMs
  of closed sessions, held then. It covers session VMs the memory guard may
  save: not a container session, a Background session, one held awake, one
  with a question pending, one being saved, or one whose save failed in the
  last five minutes. The still running VM of a session recorded asleep
  counts from when it fell asleep. On a
  server whose sessions are containers it is 0.
- `vm_bytes`: what a saved VM held.
- `waited_seconds` and `max_waited_seconds`: the total and the longest
  wait: for a launch from when it was asked for, for a subsession from its
  first refusal for room, when its parent was told it waits; for
  `freeze thawed` and `vm-time awake`, the time in the table above. A subsession held behind a waiting sibling
  that then starts at its first attempt is not counted.
- `last_at`, `last_run` and `last_text`: the counter's latest event, with
  the refusal as its caller got it.

What the counts are not:

- `wake` counts attempts, so one session a person keeps trying to wake
  counts each time. It includes wakes the server makes for someone: to
  deliver mail to a sleeping session, and before a close or a kill. Callers
  that ask while a wake runs share it and its counter.
- A waiting subsession's refusals are counted as `refusal` too (`launch`,
  then `launch-retry`), beside its `wait`.
- `save background` reads the agent's tasks as the save begins and counts
  only a save that succeeded. Only an Enhanced Claude Code session reports
  its tasks; a Standard session, or a dev server run in a terminal, is never
  counted. A task the agent waits for, such as a subagent or a workflow,
  is not counted unless its wait was dismissed: it keeps the VM awake
  through the idle check. The tasks counted are ones the agent does not wait
  for: a background shell, which may be a finished-soon check or an idle dev
  server alike. A guard save of a working VM with such a shell counts as
  `working` and as `background`.
- A disk refusal's figures are in its text. A refusal for browser CPU is
  not counted.
- An event whose end falls in a server restart, such as a waiting
  subsession that started as the server stopped, can go uncounted.

Counting never holds up admission, the brake or the guard: their events go
to the database from a queue of 256. One that finds the queue full is
logged (`not counted, ...`) and not counted, and a server that stops can
leave its last events uncounted. A subsession's `wait` and `wait-end` are written by the subsession
service itself, after its state changed and outside the launch lock.

## A launch that waits for room

A launch the server has no memory or disk for is refused with the reason,
such as `scheduler: insufficient host memory headroom: ...`. A client that
sends `wait` with `run.launch` has it kept instead: the launch waits and the
server starts it when there is room. A wake of a sleeping session never
waits: it stays asleep with the refusal shown. Nor does a launch the
built-in assistant makes: what asked for it, a connector or a device behind
the assistant's turn, could not be checked again when it started.

- **What is kept.** The request as its member sent it, the workspace's base commit captured
  when it began to wait, and a session ID reserved for it. Extra
  repositories are captured when it starts.
  It is not a session: nothing can message, wake or report to that ID, and
  it holds no slot, until it has started.
- **When it is tried.** The oldest waiting launch is tried every 30 seconds,
  and within 5 seconds of a session ending, falling asleep or being
  deleted,
  so room that appears is offered to waiting launches first. When one's session exists,
  the next is tried in the same pass, without waiting for the first to
  finish provisioning. A try refused for disk may free some as a launch
  somebody asks for does, once in ten minutes
  ([Recover from disk pressure](#recover-from-disk-pressure)); the others
  leave what closed and sleeping sessions keep alone.
- **What a try checks.** Everything a fresh launch checks, at that moment
  and as its member: membership and role, access to the workspace, the
  account and whether it is still shared, the agent's login, the budget.
  What admitted the request must still admit it: a launch asked for from an
  edge device is tried only while that device is admitted, and one asked
  for through a connector as that connector, with the grant and scopes it
  has then; that is checked again once the try holds the admission lock,
  so a revocation that finished while it waited for the lock stops it. A
  launch that fails a check ends `refused` with that error. A launch whose
  member is merged into another while it is tried goes back to waiting and
  is tried as that member. A
  try that fails on something that may pass, such as a database read or a
  repository that cannot be reached, leaves it waiting; the fifth such try
  in a row ends it `refused` with that error.
- **Order.** Oldest first. Every launch needs the same room, so the oldest
  never holds up one that would fit. A launch that asks to wait while others
  wait goes behind them without a try of its own, and is tried within 5
  seconds, unless it claims its member's
  [spare session](enhanced-sessions.md#spare-sessions), which takes no
  room. A launch that does not ask
  to wait, a subsession and a wake are admitted as before and can take room
  a waiting launch was about to get; each such launch or subsession, not a
  wake, is counted against every waiting one (`passed`).
- **How it ends.** It becomes its session, in one database transaction with
  the session's row; or its member cancels it; or it finds no room for 24
  hours and ends `expired` with the last refusal; or a check refuses it; or
  a super admin cancels it. An ending its member did not choose is pushed
  to their devices and stays in `launch.waiting.list` for a day. A launch
  that ended keeps its agent and the first 200 bytes of its task, not its
  request, and answers its idempotency key for 7 days. A member merge gives
  the survivor the launch with its key: the survivor's retry of the same
  request gets the answer the absorbed member's would, and another request
  under that key is `-32003`. A key the survivor had used for a launch of
  its own stays that launch's: the absorbed member's launch under it moves
  without a key, and one still waiting starts as any other. A started
  launch merged in by an earlier server, which left the key's record of
  its request behind, answers every request under the key with `-32003`.
- **Limits.** One member may have 8 launches waiting, and 200 that waited
  in the last 24 hours. Every launch the dashboard's gateway or a
  connector's edge accepts, a request of up to 1 MiB, can wait. The server
  stores a waiting request in at most 3 MiB, which covers any such body,
  and does not keep one that would take more: `cfd session` can
  send a request of more than 1 MiB over the control channel, and such a
  launch starts when there is room and is refused when it would have to
  wait. A launch past a limit is still a
  launch, tried at once as one that did not ask to wait is, ahead of the
  waiting ones: it starts when there is room, and with none it is refused
  as it was before launches could wait, with `-32004` and the server's refusal,
  followed by which limit it met and the figure: for example `this launch
  was not kept to wait: you already have 8 launches waiting for room, the
  most one member may have`.
- **What removes it.** Deleting its workspace or its member deletes their
  waiting launches with them.
- **A restart.** A waiting launch is in the database and waits on. One the
  server was trying when it stopped goes back to waiting, unless its session
  exists.

They are counted with the capacity counters below: `wait` and `wait-end`
with `op` `launch` (causes `started`, `cancelled`, `expired`, `refused`, and
how long it waited since it was asked for), and `pass` for each launch
admitted while others waited.

## Where a launch or a wake spends its time

The server logs one line for every session it launched, every sleeping
session it woke and every VM asleep in memory it took up after a restart,
with how long each step took in milliseconds:

```sh
sudo journalctl -u aether-server | grep -E 'scheduler: (launch|wake|take-up) steps'
```

```
INFO scheduler: launch steps run=<run id> total_ms=... admission_ms=... base_ms=... checkout_ms=... cache_lock_ms=... plan_ms=... image_ms=... disks_ms=... checkout_disk_ms=... prepare_ms=... helper_disk_ms=... network_ms=... unit_ms=... hypervisor_ms=... guest_boot_ms=... guest_setup_ms=... setup_user_ms=... setup_git_ms=... helper_boot_ms=... boot_kernel_ms=... boot_root_ms=... boot_system_ms=... boot_volumes_ms=... boot_programs_ms=... boot_checkouts_ms=... boot_network_ms=... boot_cgroups_ms=... boot_sockets_ms=... boot_swap_ms=... boot_damon_ms=... agent_ms=...
INFO scheduler: wake steps run=<run id> attempt=1 host_cpu_some_avg10=... running_vms=... vm_cpu_ms=... vm_cpu_wait_ms=... total_ms=... wait_for_save_ms=... admission_ms=... network_ms=... unit_ms=... hypervisor_ms=... restore_ms=... resume_ms=... helper_ms=... saved_state_ms=... reattach_ms=... vm_resume_ms=... attach_ms=... agent_prep_ms=... keeper_recover_ms=... bridge_ms=... adopt_ms=... diff_watch_ms=... terminals_ms=... terminals=...
INFO scheduler: wake steps run=<run id> attempt=1 host_cpu_some_avg10=... running_vms=... vm_cpu_ms=... vm_cpu_wait_ms=... total_ms=... wait_for_save_ms=... resume_ms=... terminal_ms=... diff_watch_ms=...
INFO scheduler: take-up steps run=<run id> host_cpu_some_avg10=... running_vms=... vm_cpu_ms=... vm_cpu_wait_ms=... total_ms=... resume_ms=... reattach_ms=... halt_ms=... agent_prep_ms=... keeper_recover_ms=... bridge_ms=... adopt_ms=...
```

The second wake line is that of a VM asleep in memory
([Sessions in VMs](#sessions-in-vms)): `resume_ms` runs its CPUs again and
sets its clock, and `terminal_ms` starts the diff watch if it is not
running (`diff_watch_ms`) and takes up the agent's terminal. The take-up
line is that of a VM asleep in memory the server reattached to after a
restart: `halt_ms` pauses it again, and `vm_cpu_ms` is what the take-up
cost.

Steps are in the order they ended, and each covers everything since the step
before it. `total_ms` is the whole launch or wake; what it holds beyond the
steps came after the last one. A launch or wake that fails logs no such
line. A step that did not run is absent: a session in a Docker container has
none of the steps from `image_ms` to `helper_boot_ms`, and a wake that
started the session from its disks has a launch's steps from `prepare_ms` to
`helper_boot_ms` as well. A step that ran twice, as in such a wake or in a
launch retried on an older image, is on the line twice.

| Step | What it covers |
| --- | --- |
| `admission_ms` | Launch: from the `run.launch` request to reserved capacity, with the wait for another launch's admission; a subsession's launch is timed from after that wait. Wake: reserving the memory the session loads back. |
| `base_ms` | Fetching the repository mirror, and those of the session's extra repositories, and picking the base commit. |
| `checkout_ms` | Creating the session's checkout and branch. |
| `cache_lock_ms` | Recording the checkout, then waiting for another launch that uses the same member's home or login: it holds them until its own container or VM has started. |
| `plan_ms` | Resolving the environment image, mounts, variables and the agent's files. |
| `image_ms` | VM: finding the image's base disk, or pulling and converting it on first use. |
| `disks_ms` | VM: creating the root, data and cache disks. |
| `checkout_disk_ms` | VM: the checkout's disk, built from the base commit when no session has used it. |
| `prepare_ms` | VM: the state disk, the VM's record and attaching the agent program disks, and on a start after a stop a new cache disk. |
| `helper_disk_ms` | VM: the helper disk ([vm-guest.md](vm-guest.md)): hashing a server binary not seen before, and building its disk when it has none. |
| `network_ms` | VM: the host side of the VM network and its firewall. |
| `unit_ms` | VM: `systemd-run` of the VM's unit. |
| `hypervisor_ms` | VM: from the unit's start until Cloud Hypervisor made its API socket. Absent when the socket was there before `systemd-run` returned; `unit_ms` holds it then. |
| `guest_boot_ms` | VM: the guest kernel's boot and the helper's mounts, until the helper answers. |
| `guest_setup_ms` | VM: the session user's account and the checkout's git setup in the guest. |
| `helper_boot_ms` | VM: the helper's `Boot`: the rest of the wait for the guest's swap file, the setup script, then the main process. |
| `agent_ms` | Attaching to the agent. In a Docker container, also creating and starting the container. An Enhanced session's agent starts beside this step and goes on after the launch returned, on a line of its own. |
| `wait_for_save_ms` | Wake: waiting for a save still in progress when the wake was asked for. |
| `restore_ms` | Wake: Cloud Hypervisor mapping the saved memory. |
| `resume_ms` | Wake: resuming the guest. |
| `helper_ms` | Wake: until the guest's helper answers. |
| `saved_state_ms` | Wake: setting the guest's clock and recording the wake. The saved state stays: the guest's memory is mapped from it. |
| `reattach_ms` | Wake: taking up the agent, its terminal, the diff watch and the terminals again. In a Docker container, also starting the container. Take-up: reattaching to the agent. |
| `halt_ms` | Take-up: pausing the VM again. |

The fields that begin with `setup_` and `boot_` are not steps. `setup_user_ms`
and `setup_git_ms`, after `guest_setup_ms`, are the two calls that make up
most of it: the session user's account, and the checkout's git setup. Each
is 0 for a VM that has none.

The `boot_` fields come after
`helper_boot_ms` and are what the VM's helper
([vm-guest.md](vm-guest.md#boot)) timed in the guest as it booted, each on
its own. Those up to `boot_sockets_ms` add up to the part of
`guest_boot_ms` the guest can time; the rest of that step passes before the
kernel's clock starts and in the server's first call. `boot_swap_ms` and
`boot_damon_ms` run after the helper answered, beside `guest_setup_ms`. A
guest whose helper is from before these fields, as one booted by an older
server, has none.

| Field | What the helper timed |
| --- | --- |
| `boot_kernel_ms` | From the guest kernel starting its clock until the helper runs: the kernel's boot, mounting the helper's disk and loading the helper. |
| `boot_root_ms` | Mounting the root disk and switching to it. |
| `boot_system_ms` | The system mounts, the boot sysctls and reading the configuration. |
| `boot_volumes_ms` | Mounting the volumes, the member's home through the file service among them, and binding what the session sees of them. |
| `boot_programs_ms` | Binding the agent program disks. |
| `boot_checkouts_ms` | Mounting the checkout disks. |
| `boot_network_ms` | The network device, the host name and the resolver files. |
| `boot_cgroups_ms` | The session's and the git service's cgroups. |
| `boot_sockets_ms` | Listening on the forwarded sockets and on the API port. |
| `boot_swap_ms` | Making the swap file and turning it on. |
| `boot_damon_ms` | Turning on DAMON_RECLAIM. |

A wake that fails logs what its line would hold, and `error=`, on its
failure line instead: at INFO for the first failure, and at DEBUG for each
after it until a wake succeeds, as an owed wake is tried again
([A wake that keeps failing](#a-wake-that-keeps-failing)). `attempt` counts the wakes this server process tried since the
session fell asleep, failed ones included.

```
INFO scheduler: a wake of a sleeping session failed; later failures log at debug until one succeeds run=<run id> attempt=1 ... error=... total_ms=... wait_for_save_ms=... admission_ms=...
DEBUG scheduler: wake a sleeping session run=<run id> attempt=2 ... error=... total_ms=... wait_for_save_ms=... admission_ms=...
```

An Enhanced session's launch returns before its agent has started. The start
logs its own line when it ends, also when it failed, in which case
`scheduler: enhanced session failed` with the error comes before it.
The line repeats the launch's steps and adds `agent_start_ms`, how long the
start took: from the launch attaching to the agent until the agent's
conversation is open with its mode, model and effort set and the task sent.
`total_ms` on this line runs from the launch request to that point:

```sh
sudo journalctl -u aether-server | grep 'scheduler: agent start'
```

```
INFO scheduler: agent start run=<run id> host_cpu_some_avg10=... running_vms=... vm_cpu_ms=... vm_cpu_wait_ms=... total_ms=... admission_ms=... ... agent_ms=... agent_start_ms=... agent_prep_ms=... keeper_wait_ms=... keeper_exec_ms=... keeper_ready_ms=... bridge_ms=... initialize_ms=... session_new_ms=... mode_ms=... prompt_ms=... prompt_accepted=agent
```

The agent start and wake lines split `agent_start_ms` and `reattach_ms` into
parts, after the steps. A part covers everything since the later of the step
before it and the part before it, also when it failed; the step keeps its
whole time. A part that did not run is absent, and one that ran twice, as
when a wake cannot reattach to the keeper and starts the agent again, is on
the line twice.

A launch starts the agent's keeper as soon as the session's container or VM
has started, beside `agent_ms` and `agent_prep_ms`, so the agent's programs
load while the launch attaches. On that line `keeper_exec_ms`,
`keeper_ready_ms` and `bridge_ms` are timed from the keeper's own start,
each since the one before it, and overlap those two; `keeper_wait_ms`,
before them, is what the start still waited for the keeper after
`agent_prep_ms`. A [spare session](enhanced-sessions.md#spare-sessions)
starts its keeper the same way, and its `agent start` line ends at
`initialize_ms`: a spare's agent opens no conversation. The launch that
takes the spare over starts no keeper, and its `agent start` line has
`agent_prep_ms` and then goes on at `session_new_ms`, with no keeper part
and no `initialize_ms`.

| Part | What it covers |
| --- | --- |
| `vm_resume_ms` | Wake: resuming the restored VM and giving its unit back its memory limit. |
| `attach_ms` | Wake: attaching to the session's main process. In a Docker container, also starting the container. |
| `agent_prep_ms` | Loading the session and the agent's profile and writing the agent's instructions. On a wake, also waiting for another operation on the session. |
| `keeper_wait_ms` | Launch: waiting for the keeper the launch started, once the instructions are written. |
| `keeper_exec_ms` | Starting the agent's keeper ([enhanced-sessions.md](enhanced-sessions.md#restarts-and-failures)), a root exec in the session. |
| `keeper_ready_ms` | Recording the keeper, then the keeper starting the agent's ACP server and saying it listens. |
| `keeper_recover_ms` | Wake: finding the keeper the sleep left running. |
| `bridge_ms` | Starting the exec that connects the server to the keeper, and its greeting. |
| `initialize_ms` | The agent's ACP `initialize`: the agent's programs starting, then its answer. |
| `session_new_ms`, `session_resume_ms`, `session_load_ms` | Opening or restoring the conversation. A restore that fails over to the next way has one part for each. |
| `adopt_ms` | Wake: taking over the conversation the keeper kept. |
| `mode_ms` | Setting the session's permission mode, when the agent opened in another. |
| `model_effort_ms` | Setting the model and effort the session names. |
| `prompt_ms` | Sending the task, until the agent takes it or 1.5 seconds pass. `prompt_accepted` says which: `agent`, `grace`, or `no` when the prompt failed. |
| `diff_watch_ms` | Wake: starting the watch that keeps the session's diff current. |
| `terminals_ms` | Wake: taking up the session's terminals; `terminals` is how many run again. |

Both lines say whether the time went on work or on waiting for a CPU.
`host_cpu_some_avg10` is the share of the last 10 seconds in which a task on
the host waited for a CPU (`/proc/pressure/cpu`), and `running_vms` the VMs
running then, frozen ones not counted. `vm_cpu_ms` is the CPU time the
session's VM used,
and `vm_cpu_wait_ms` the time it waited for a CPU, from its unit's `cpu.stat`
and `cpu.pressure`, over the agent start or the wake. A figure that cannot be
read is absent, as both VM figures are when the VM was frozen for memory
([Recover from memory pressure](#recover-from-memory-pressure)) as the wake
began. A session in a Docker container has neither VM figure.

Claude Code's adapter times its own phases of opening a conversation on its
stderr. The keeper passes those lines on and the server logs them, at most
64 for each time it connects to the keeper, each cut to 4 KiB:

```sh
sudo journalctl -u aether-server | grep 'scheduler: agent timing'
```

```
INFO scheduler: agent timing run=<run id> line="[session/create] sessionId=<id> phase=settings durationMs=... totalMs=..."
```

A new conversation's phases are `validate-cwd`, `settings`,
`prepare-query`, `sdk-initialize` (waiting for the Claude Code program the
adapter started to answer), `models`, `modes`, `agents` and `register`; a
restored one's include `resume-transcript`, `session-ready` and `replay`.

A launch that takes over a [spare session](enhanced-sessions.md#spare-sessions)
logs one of these, a claim or a miss with what differed. After a miss the
launch's own `launch steps` line follows. After a claim an `agent start`
line follows, for the conversation the spare's agent opens then.
A claim's `took` runs from finding the spare to the launch returning. Of it,
`compare` is checking that the spare is the session the launch would
start, `resume` the start of the spare's vCPUs, `base` switching its
checkout to the launch's base, 0 when the spare started there, and `session`
making the session the launcher's: its branch, its row and the name of the
branch in its checkout. `waited` is how long the spare was ready before the
launch:

```sh
sudo journalctl -u aether-server | grep -E 'scheduler: launch (claimed|missed) the spare session'
```

```
INFO scheduler: launch claimed the spare session member=<member id> run=<run id> took=<duration> compare=<duration> resume=<duration> base=<duration> session=<duration> waited=<duration> base_check=<duration> base_stop_watch=<duration> ...
INFO scheduler: launch missed the spare session member=<member id> run=<run id> reason="<what differs>"
```

A claim that switched the checkout adds one `base_<step>` field for each
step of the switch, in the order the steps ended. Together they are `base`,
and the `base_guest_*` fields are the parts of `base_guest`:

| Field | Where | What it times |
|---|---|---|
| `base_check` | Server | Reading the spare's record, checking that the workspace's repository has the launch's commit and reaching the VM's git service. |
| `base_stop_watch` | Server | Stopping the spare's diff watch. |
| `base_pack` | Server | `git pack-objects` of what the launch's commit has and the spare's base lacks. The VM stores the objects as they arrive. |
| `base_install` | VM | What storing the objects took after the pack ended ([`Install`](vm-guest.md#the-git-service)). |
| `base_guest` | VM | The whole [`Switch`](vm-guest.md#the-git-service) call. The VM times its parts; a VM whose helper is older than the fields sends none. |
| `base_guest_head` | VM | Checking that the checkout is on its branch at the spare's commit and holds the launch's commit. |
| `base_guest_status` | VM | `git status --porcelain --ignored --untracked-files=all`, the check that nothing wrote to the checkout. It reads a file's content only when the index lacks the file's stat data, which a spare's first boot records. |
| `base_guest_diff` | VM | Listing the files that differ between the two commits. |
| `base_guest_forget` | VM | Stopping the VM's diff watch and deleting its snapshot store. |
| `base_guest_checkout` | VM | `git checkout -B` at the launch's commit, which writes the files that differ. |
| `base_guest_attributes` | VM | Checking every file out again. Only when a `.gitattributes` differs between the two commits. |
| `base_guest_identity` | VM | Setting `origin/<base branch>` and `cloudfield.base` and recording the checkout's new identity. |
| `base_guest_watch` | VM | Starting the VM's diff watch. |
| `base_history` | Server | Deleting the pins and the snapshot store of the old base. |
| `base_ref` | Server | Moving the spare's hidden ref and rewriting its metadata. |
| `base_watch` | Server | Starting the diff watch again. |

`reason` is one of `its session ended`, `its session is busy`, `another
kind of launch`, `another member or account`, `another workspace`, `another
agent or mode`, `the member's profile changed`, `the
member's caches are busy`, `the session's environment changed`, `its
workspace's setup ran at another commit than the launch's base`, `resume
its VM: ...`, `attach to its sandbox: ...`, `reattach to its agent: ...`,
`switch its checkout to the launch's base: ...`, `name its branch:
...` or `claim its session: ...` with the error of that step, or the error
of a read that failed. A miss removes the spare. `scheduler: launch left
the spare sessions member=<member id> reason="the member's caches are
busy"` marks a launch that looked for no spare because another start of the
member held their cache lock: the spare stays, and a subsession is
launched again when the lock is free. `scheduler: removed a spare session
whose subsession did not start` marks the spare of a subsession that was
cancelled or refused first. To count how many launches a spare served, compare
the `launch claimed` lines with the `launch steps` lines of sessions that
are not spares. `scheduler: spare session
ready member=<member id> run=<run id> took=<duration> paused=true` marks a
spare whose agent has started, with how long making it took and whether its
vCPUs were stopped, and `scheduler: no spare session member=<member id>
error=...` one that could not be made, which is not tried again before the
member's next launch of that kind. `scheduler: removed a spare session for
a newer kind of launch` marks one that went at the member's limit. Making a spare logs its own `launch steps` and `agent start` lines
under the run ID that `spare session ready` names, so leave those IDs out
when you measure what members waited for. A spare whose removal fails logs `scheduler: remove a spare session;
trying again run=<run id> error=...` and is removed again on every poll
(`--poll-interval`) until it is gone.

A server that starts logs one line for each spare the last server left
whose VM it finds ([Spare sessions](enhanced-sessions.md#spare-sessions)),
with how long ago it was made or why it is removed:

```
INFO scheduler: recovery: kept a spare session the last server left member=<member id> run=<run id> age=<duration>
INFO scheduler: recovery: removed a spare session the last server left member=<member id> run=<run id> reason="<the check that failed>"
```

The claim of a kept spare runs its VM again and attaches to its agent, and
logs `scheduler: took up a spare session the last server
left run=<run id> took=<duration> resume=<duration>` before the claim's
own line. That time is inside the claim's `took`, whose `resume` is then 0.
A claim that cannot attach logs `launch missed the spare
session` with `reason="reattach to its agent: ..."` or `reason="attach to
its sandbox: ..."`, and the launch starts cold.

## Enhanced sessions

An [Enhanced session](enhanced-sessions.md) talks to its agent through a separate
process in the session sandbox. When that process fails, the container and its
login shell stay up.

| Failure | What you see | What you do |
| --- | --- | --- |
| The session cannot start, for example because the agent is not signed in | **Disconnected**, `enhanced session failed: <error>`. Messages are refused with `scheduler: the Enhanced agent is not running: <error>`. | Fix the cause, then press **Retry Enhanced** in the Chat view. A session whose first start failed then starts with the task it was launched with. |
| The agent's process exits | The turn in flight shows **Turn interrupted**; **Disconnected**, `enhanced session ended: the agent's ACP server exited with code <n>`, with `; stderr: <tail>` when it printed any. | **Retry Enhanced**. |
| A signal kills the agent's process while the session runs: the kernel at the session's memory limit, or a command such as `pkill node` | The turn in flight shows **Turn interrupted**, then **Agent killed** with the signal and, when the session ran out of memory at its own limit, that limit, while Cloudfield starts the agent again and restores the conversation. A server stop waits for that restart; an agent killed once the stop began is restored by the next server start. Killed within 5 minutes of that restart: **Disconnected**, `enhanced session ended: the agent's ACP server exited with code <n>; ...; it was killed within 5 minutes of its last restart, so Cloudfield did not restart it again`. Host memory under the launch floor: **Disconnected**, `...; the host has <n> GiB of memory available, under the <n> GiB every launch keeps free, so Cloudfield did not restart it`. The restarted agent cannot restore the conversation: **Conversation not restored**, `enhanced session failed: open the agent conversation: restore conversation <id>: ...`. | Send the interrupted message again; its commands and background tasks are gone. After a second kill, find what kills the agent, then **Retry Enhanced**. When the host was short of memory, free memory first, then **Retry Enhanced**, which restores the conversation the session still records. When the restore failed, **Retry** or **Start a new conversation** ([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)). |
| The agent drops its conversation but keeps running, as Claude's adapter does when Claude Code dies | **Prompt failed** with `Session not found`, then **Agent conversation lost** while Cloudfield restores the conversation. Lost again within 5 minutes: **Disconnected**, `enhanced session failed: the agent lost its conversation again within 5 minutes: ...`. | Send the failed message again. After a second loss, **Retry Enhanced**. |
| The agent refuses a turn with `Authentication required` | **Sign-in refused**, or **Agent signed out** when the login file cannot sign the agent in, while Cloudfield restarts the agent in its container, then `enhanced turn failed: ... Authentication required ...; <owner>'s <agent> login is signed out. Sign in, then send the message again: dashboard Agents page, or cloudfield agent login <agent>`, or `...; Cloudfield restarted the agent to reread <owner>'s login: send it again. Refused again? Sign in: ...` when the login file looks sound. The account owner's dashboard shows **\<agent\> is signed out** or **\<agent\>'s sign-in was refused** until the login works again. | Send the message again when the reason says so. Otherwise the account's owner signs in on the **Agents** page or with `cfd agent login <agent>`, then you send it again ([harnesses.md](harnesses.md#when-a-login-is-signed-out)). |
| `run.launch` answers `<owner>'s <agent> login is signed out: <problem>. Sign in, then launch again: dashboard Agents page, or cloudfield agent login <agent>` | The login file on the account cannot sign the agent in. Nothing was created. | The account's owner signs in, then launch again. A workspace variable that signs the agent in, such as `ANTHROPIC_API_KEY`, lets the launch through ([harnesses.md](harnesses.md#use-an-api-key)). |
| Root in one of your sessions took your shared home, for example a package install that ran `systemd-tmpfiles` | **Home restored** with the owner and mode Cloudfield found, before the agent starts again. If restoring fails: **Disconnected**, `enhanced session failed: the agent cannot read its home: ...`. | Send the refused message again. Run `sudo chown "$(id -u):$(id -g)" "$HOME" && sudo chmod u+rwx "$HOME"` in the session's **Terminal** tab, which runs as the session's user, when restoring failed, or when the agent stays connected while its tools fail with `permission denied` or exit status 127, which no restore covers. After a failed restore, press **Retry Enhanced**. |
| The server restarts mid-turn | The turn keeps running in the adopted conversation; a message queued behind it is sent again unless the agent already had it. In a session VM, a name lookup made while the server is down fails: the server answers the VM's DNS. | Nothing. Run again a command that failed to resolve a name. |
| The server restarts and cannot reattach to the agent's keeper, or the session's sandbox predates keepers | **Agent restarted** with the reason, then **Needs you**, `turn interrupted`. Background tasks the agent was running are gone; commands in its `cloudfield-internal terminal` terminals keep running. | Send a message to continue. |
| The server restarts and the session's sandbox does not answer within 1 minute | **Disconnected**, `enhanced session failed: reattach to the agent's keeper: <error>`. The agent keeps running in the sandbox. | **Retry Enhanced** once the sandbox answers. It reattaches to the same agent. |
| You cancel a turn or press Stop | **Waiting**, `turn cancelled`. | Send a message when you want it to go on. |
| A Claude background task never ends | `running`, `working in background: <n> tasks`. | Press Stop. |
| The agent refuses to restore the session's conversation | **Conversation not restored** with the agent's error. The sandbox stays up and no new conversation starts. An agent whose ACP server declared neither `session/resume` nor `session/load` starts a new one with a brief, and a conversation that never had a message is replaced by a new one; the timeline says why. | **Retry** or **Start a new conversation** ([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)). |

A Background Enhanced session has no one to retry it: any of these failures ends
it as `failed` with `agent exited 1: <cause>`, for example `agent exited 1:
the agent's turn ended: cancelled`. A server restart mid-turn leaves its turn
running; when the server cannot reattach, it restores the session and asks the
agent to continue, and when the agent refuses to restore it, the session ends
as `failed` with the agent's error. A reattach to the agent's keeper that runs out of its 1
minute, after a server restart or a resume, ends nothing: the session keeps
running, its Chat view shows **Enhanced agent failed** with the error, and
pausing and resuming it, which **Retry Enhanced** does, reattaches. Nothing
retries it for you, and its sandbox stays up until you do or you kill it.

## Usage limit mid-session

When an agent reports that its account's usage limit stopped it, Cloudfield
moves the session to another account that has usage left
([usage fallback](teams.md#usage-fallback)): the same session, checkout and branch
continue on the new account's login, and a room note says so. When it cannot
move, interactive sessions park as **Needs you**, a Background session fails, and the reason says why:

| Reason | Meaning |
| --- | --- |
| `Usage limit reached on <owner>'s account; no other account is shared to fall back on` | No other account is shared with the launcher, or with the member whose home the session mounts, or listed in its `--fallback` order. Ask a teammate to share theirs, or wait for the limit to reset. |
| `Usage limit reached on <owner>'s account; no fallback has usage left` | Every other account was read as exhausted or was already used by this session: the launcher's own, or a shared one whose login the server confirmed in the session's sandbox. Wait for the limit to reset, or ask a teammate to share theirs. |
| `Usage limit reached on <owner>'s account; no account that may have usage left can run <agent> here` | Accounts with usage left, or whose usage could not be read, cannot launch the agent: their owner is not signed in to it, the agent is not installed for them, or the share no longer covers the session's home. |
| `Usage limit reached on <owner>'s account; Cloudfield cannot read <agent>'s usage, so its sessions do not move to another account` | Only `claude` and `codex` sessions move ([harnesses.md](harnesses.md#usage-limit-signals)). Wait for the limit to reset, or relaunch on another account. |
| `Usage limit reached on <owner>'s account; fallback is off for this session` | The session was launched with `--no-fallback`. |
| `Usage limit reached on <owner>'s account; cannot continue on another account: <reason>` | The session cannot move: for example the agent reported no session to resume, it is a member's own agent definition, or the owner may no longer launch. Nothing was changed. |
| `Usage limit reached on <A>'s account; continuing on <B>'s account failed: <error>` | The move started and failed. The session fails. `start container: runtime: <path> in the container is inode <n>, not <login> in <B's home> ...` means the container would have signed in with another login than B's; the rest of the error says whether Docker or the container runtime left B's login out. |
| `Usage limit reached on <A>'s account; the session is on <B>'s account and its conversation could not be restored: <error>` | The session moved, but its agent did not come back on B's login. When the agent refused to restore the conversation, the session shows **Conversation not restored** with **Retry** and **Start a new conversation** ([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)); otherwise fix the cause, then **Retry Enhanced**. |

A paused session, or one being closed or killed, is not moved. A move survives a
server restart: the next start finishes it.

### Several logins

On an account with added Claude Code logins
([agents.md](agents.md#when-a-login-runs-out)) the reasons name a login as
`Ada (work)`, and a session that has run on more than one login ends a
usage-limit reason with the logins it left spent:

| Reason | Meaning and what to do |
| --- | --- |
| `Usage limit reached on Ada (work)'s account; <why>; logins tried: Ada, Ada (work); the first is usable again at <time>` | No other login or account the session may use could take it; `<why>` says why, and the others may have been unable to serve rather than spent. `logins tried` lists the logins the session left because they ran out. `<time>` is the earliest of each listed login's latest reset among its windows at 95% or more, in UTC, or `unknown` when a listed login's read shows no such window or no reset. Wait until then, or add a login. |
| `Usage limit reached on Ada (work)'s account; the agent reported a usage limit that Ada (work)'s usage does not show` | A session on another member's login reported a limit that a fresh read of the login's usage does not show, so it did not move ([security.md](security.md#several-logins)). Ask the login's owner, or start a new session on another account. |
| `login share revoked: Ada turned use for shares off for login work; <why>` | The login's owner turned **Use for shares** off and the session could not move to another login or account. `<why>` is one of the `account share revoked:` endings in [security.md](security.md#account-sharing), such as `no other account can run claude`. Start a new session on a login you may use. |
| `scheduler: the session has no live environment: the login this session is on is no longer shared with it, so the session stops` | Waking a sleeping session whose login its launcher or owner may no longer use fails with this, and the session moves off the login or stops as in the row above. |
| `the session moved to Ada (work); the continuation prompt may not have been delivered` | The server restarted while a Background session's continuation prompt was being sent, and the session's log does not show it. Check what the session finished before you rely on it. |
| `permission denied: login <id> of this account is not available to you: its owner turned it off for shares; resume the session on another login: <member-id>, <member-id>/<login-id> (work)` | Resuming a session on another member's login that is now off for shares, or automatic off (`its owner turned it automatic off, so only they start sessions on it`), or removed (`login <id> of this account was removed`). The list names a member's default login by the member id and an added login as `<member-id>/<login-id> (<name>)`. Name one of your own by its name or id: `cfd resume <session-id> --login work` or `--login default`. For a teammate's, pass `--account <member-id>`, which takes the first login in their order that you may use: only a login's owner names one. With none to list the refusal ends `no other login is open to this session, so add one, or ask the login's owner to turn it on again`. |

The continuation prompt is sent at most once. An Enhanced session whose server
restarted while sending it shows **The continuation prompt may not have been
delivered** and sends nothing again: send the session a message if it waits.
One whose conversation went on before the prompt was sent shows **Continuation
prompt not sent**.

## A lock in your home does not come free

An agent that waits on a `flock` or `fcntl` lock on a file in your home, such
as a SQLite database, waits for whoever holds it. Run
`cfd home locks <path>` with the path relative to your home
([environment-home.md](environment-home.md#who-holds-a-lock-on-a-home-file)):

- A session holds the lock until the process that took it lets go or exits.
  Ask its agent to end that process with
  `cfd message <session-id> "stop the process that locks <path>"`;
  in an Enhanced session the message waits for a running turn to end, or
  joins it with `--steer`. A `paused` session's processes do not run: resume
  it with `cfd resume <session-id>` so they can let go. Or end the
  session with `cfd kill <session-id>`, which stops its processes and
  removes its sandbox; its checkout is kept for `--checkout-ttl` (72 hours
  by default), and **Resume** starts a new sandbox on its branch. For another member's session these
  commands can be refused with
  `cloudfield: rpc error -32001: run.<method>: permission denied: ...`: ask
  that member.
- A session shown with a closed status (`completed`, `merged`, `abandoned`,
  `failed`, `interrupted`) still holds the lock while its sandbox is kept
  paused: closing a Standard session on a Docker host keeps its container
  paused with its memory, 7 days by default
  ([What stays after a session ends](#what-stays-after-a-session-ends)).
  **Free sandbox…** in the dashboard, or `cfd kill <session-id>`,
  removes that sandbox; the session's history stays.
- `unknown holder` is a lock the server cannot name: another member's
  Environment terminal, a session not related to you, a process outside every
  session, a `flock` whose taker has exited, an OFD lock a container session
  holds, or a lock the server could not read within its limits. Only its
  kind, mode and range are shown.
- A session in a virtual machine, and the Environment terminal on a server
  whose sessions run in VMs, hold their locks only inside the VM: the command
  lists none of them, and they do not block your other sessions
  ([vm-guest.md](vm-guest.md#the-file-service)).
- `cloudfield: rpc error -32001: home.locks needs a host kernel of Linux 5.14
  or newer; this host runs Linux <release>` means the server's host cannot
  name lock holders until its kernel is upgraded
  ([install.md](install.md#server-prerequisites)).
- `cloudfield: rpc error -32603: could not read the host's locks; the server
  log has the cause` needs an admin, who reads the cause in the server log.

## A login reads as signed out for a moment

Cloudfield mounts some login files over their own path in a session, so
an agent's rename over one fails with `EBUSY` and the agent rewrites the file
in place: Claude Code's `~/.claude/.credentials.json`, an added Claude Code
login's file mounted there, and, outside Isolated sessions,
`~/.claude/.claude.json` and an existing `~/.claude/.config.json`; Gemini
CLI's `~/.gemini/oauth_creds.json`. Claude Code's rewrite empties the file,
then writes it.

On a server whose sessions run in VMs, the VM's file helper holds the
truncate and sends it with the first write, so the file on the server goes
from the old content to the new and is never empty
([vm-guest.md](vm-guest.md#the-file-service)). That covers a rewrite that
arrives as a truncate then one write, including a writer stopped between
the two, which leaves the old file. It does not cover:

- a rewrite sent in several writes: others can read a prefix of the new
  content, never an empty file;
- a reader inside the writing VM, which reads the file empty until the write;
- a VM created before the update, until its next cold start. Close the
  session and resume it (`cfd close <session-id>`, then
  `cfd resume <session-id>`), or launch a new session. For the Environment
  terminal, `cfd terminal stop`, then `cfd terminal`. A session asleep since
  before the update wakes without the mark;
- Docker servers.

Where it is not covered, the file is empty for about a millisecond to
everything that reads it: your other sessions and Environment terminal,
sessions on your shared account, and the server.

When the new content is shorter, a reader outside the VM can read the new
bytes followed by the end of the old content for a moment. A read can also
come back short; [vm-guest.md](vm-guest.md#the-file-service) has the measured
rates.

- An agent that reads it then can act as signed out until it reads the file
  again, while other sessions on the same login keep working.
- A launch on an added login that reads it then is refused with
  `scheduler: login is signed out: login <name>: it holds no sign-in right now; a session on it may be refreshing it, so launch again; ...`.
  Launch again.
- A writer stopped between the two steps, its process or VM killed, leaves the
  file empty for every session until something writes it, and a paused one
  until it resumes. Sign in again with `cloudfield agent login <agent>`, or
  **Sign in again** on an added login ([agents.md](agents.md#sign-a-login-in-again)).

## Raise file-watch limits

Cloudfield watches each session's checkout for changes with inotify. The kernel
caps watches and instances per user, and a server running as root shares that
budget with every root process in its session containers. When the kernel refuses,
the session still launches and its file changes arrive up to 60 seconds late,
which also delays stall detection.

`no space left on device` in the log means the watch limit is spent; `too many
open files` means the instance limit, or the server's own file descriptors.

1. Compare the server's open descriptors with its limit:

   ```sh
   pid=$(systemctl show aether-server -p MainPID --value)
   sudo sh -c "ls /proc/$pid/fd | wc -l; grep 'open files' /proc/$pid/limits"
   ```

   If the count is at the limit, raise `LimitNOFILE` in the systemd unit
   instead.
2. Otherwise raise the inotify limits:

   ```sh
   printf 'fs.inotify.max_user_instances = 1024\nfs.inotify.max_user_watches = 1048576\n' |
     sudo tee /etc/sysctl.d/90-cloudfield-inotify.conf
   sudo sysctl --system
   ```

Sessions launched afterwards watch again. A session that is already polling keeps
polling until it is reopened.

## Idle sleep

An Enhanced session of an agent whose conversation survives a container
restart falls asleep after `--run-sleep-after` (default `30m`) without
activity: Cloudfield runs `docker stop` on its container, never `docker rm`.
Memory and CPU are freed. Only Claude Code sleeps
([harnesses.md](harnesses.md#supported-agents), **Idle sleep**). Standard
sessions never sleep, because starting their container again reruns the
launch command with the original task; Background sessions are one-shot;
Enhanced sessions of other agents stay awake until a test proves their
conversation survives a restart. Sessions in VMs sleep differently: see
[Sessions in VMs](#sessions-in-vms).

Activity is any of these within the window: a turn, queued prompt, open
permission request or question; agent output or a file change in the
checkout; output or typing in the session's terminal or a shell tab; a
`cfd ssh` process or port forward still open; a Browser view action such as
navigating or clicking (an open Browser view's own polling does not count); a
member typing in the composer while another member watches the session, the
only time the dashboard reports typing. A session that waits for you after
its turn ended, or waits for CI or another session, is idle.

These keep a session awake however long it is quiet: a background task the
agent started, such as a dev server, a subagent or a monitor; a command in
the foreground of a terminal or shell tab, such as a dev server, an editor or
a REPL (a shell at its prompt does not count); a session that waits for a
process; a session you paused; a session that hit its usage limit; a session
switching modes or accounts; a session whose conversation was not restored,
until you choose **Retry** or **Start a new conversation**; and a session
started in Standard and switched to Enhanced, whose container would rerun its
launch command.

While it sleeps, the Chat view shows a one-row notice, **Asleep since
&lt;time&gt; · processes stopped**, with **Wake** at its end. Selecting the
row unfolds what the sleep kept and what it stopped. A session VM saved to
disk reads **Asleep since &lt;time&gt;** alone, because its processes are
saved. While the session wakes, the row reads **Waking…**.

The session wakes when you start typing a message in the Chat view's
composer or send one, change its model, mail reaches it, you type in its
terminal, open a shell tab, use its Browser view,
start `cfd ssh` or a port forward to it, run `cfd resume <session-id>`,
or choose **Wake** in the Chat view. Opening the session or its Browser view
without acting does not wake it. Neither does a message or mail to a Standard
session whose agent is not running: it waits until **Resume** or **Start a
new conversation** starts the agent
([When the agent exits](terminal.md#when-the-agent-exits)). A port forward wakes the session, but a server
that ran detached, such as one started with `nohup`, stopped with the sleep:
the connection is refused until you start it again. The request that woke it waits while the
container starts and the agent restores its conversation, then goes through.
Two wakes at once start the container once. Waking counts against the same
memory checks as a launch, and a saved VM must fit its saved memory
([Recover from memory pressure](#recover-from-memory-pressure)). On disk it
needs 1 GiB free but not what a launch keeps free
([Recover from disk pressure](#recover-from-disk-pressure)). A refused or
failed wake returns its
error to the request that caused it, keeps the session asleep and shows a
one-row **Wake failed** notice on the session's page with the start of the
error; select the row for the whole error. An Enhanced session's wake
restores the conversation the session records: when the agent refuses to,
the wake does not fail and no new conversation starts, unless the recorded
one never had a message. The session is awake
with **Conversation not restored** and the agent's error, and waits for
**Retry** or **Start a new conversation**
([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)).

### A wake that keeps failing

A wake that fails after the container or VM started puts the session back
to sleep: a VM restored with its processes is saved again with them. The
wakes Cloudfield makes on its own then wait: 30 seconds after the first
failure, twice as long after each further one, up to 10 minutes. Those are
the wake for unread mail or a met wait condition, which the server asks for
every 30 seconds, the memory guard's wake of a VM it saved and the wake
that closes a session idle for days. A wake you ask for is always tried at
once: a message, **Wake**, `cfd resume`, `cfd ssh`, a terminal
or a model change. The whole error under **Wake failed**, and `wake failed` in
`cfd sessions <session-id>`, ends with `Failed wakes in a row: <n>. Cloudfield does
not wake the session on its own again before <time>; a message, or a wake
you ask for, tries at once.` Mail and wait notices stay unread in the
session's inbox until a wake succeeds, and are delivered then, once. A wake
refused for memory or disk does not count: nothing was started. The count
starts again when the server restarts.

A wake of a saved VM takes up the agent that was running in it. The guest of
a VM that was just restored loads its memory as it is touched, and on a busy
host waits for CPU, so its answer about the agent's keeper can take long:
the server gives it 2 minutes, apart from the 1 minute a restarted agent has
to open its conversation. When that runs out the wake fails with `reattach
to the agent's keeper: <error>` and the agent keeps running in the VM, which
is saved again. Only a keeper that answers that it or its agent is gone has
the server start the agent again (**Agent restarted**).

A VM asleep in memory ([Sessions in VMs](#sessions-in-vms)) only runs again:
its agent never left the server, so its wake reattaches to nothing and
cannot fail this way. If the VM does not run again, the server wakes it as
a saved one, under the same limits, and a failure then counts once and
saves the VM to disk.

A wake takes as long as starting the container and restoring the agent's
conversation: in the real-agent test, a message to a sleeping Claude Code
session was accepted about 1.6 seconds after it was sent on an idle host,
and up to 23 seconds on a loaded one.

What a sleeping session keeps: the checkout and home on disk, including
files the agent wrote but did not commit; the container's own disk layer;
the conversation, the transcript and the branch.

What it loses: every process that was still running, which only a process
Cloudfield cannot see can be, such as one started with `nohup` or `&`, or nested
Docker containers such as those of `docker compose up -d`; open network
connections; anything held only in memory; and the Claude Code session's
scheduled wakeups (`/loop`, `ScheduleWakeup`, `CronCreate`), which live in
the agent process. Shell tabs from before the sleep show as ended, and the
terminal and the Chat view say processes were stopped. No turn is lost: a
running turn, queued input or open request keeps the session awake.

The Browser view's companion is removed when the session falls asleep; it
shares the session container's network, which the stop ends. Its open pages,
cookies and sign-ins, held only in its memory, are gone. The first Browser
use after the wake starts a new companion.

Do not run `docker container prune` or `docker system prune` on the server:
they delete the stopped containers of sleeping sessions. A sleeping session
whose container was deleted gets a new sandbox on its next use, built as a
resume builds one ([A new sandbox](#a-new-sandbox)): what ran in the old
container and what it held outside the checkout are gone.

A closed Enhanced session's container, whatever its agent, is stopped the
same way when the close finishes, unless the session switched modes ([Resuming an ended
session](#resuming-an-ended-session)). `--run-container-ttl` and
`--checkout-ttl` work as before for sleeping sessions.

To keep every session awake, run
`sudo cfd-server config set run-sleep-after 0`, then
`sudo systemctl restart cloudfield-server`. Any other duration, such as `2h`,
changes the idle time the same way, for containers and VMs alike. There is
no dashboard setting.

### Sessions in VMs

With `--session-runtime vm`, a sleep keeps the session's whole VM, with
every process in it, and a wake carries on where it was. Nothing is lost, so
more sessions sleep, sooner. A sleep has two steps:

1. **Asleep in memory.** The VM's CPUs are stopped through Cloud
   Hypervisor's pause. It keeps its memory and uses no CPU. The server
   stays connected to the agent, so a wake only runs the CPUs again: on a
   bare-metal test host 17 of 18 wakes took 13 to 24 ms and one 109 ms,
   after 1 second to 2 minutes asleep, and a command had run in the guest
   25 to 40 ms after the wake began, 121 ms in the slow one
   (`TestKVMIdleSessionHaltsInMemoryAndWakesAtOnce`). No memory check
   applies to this wake, because the VM never gave its memory back.
2. **Asleep on disk.** After `--vm-unload-after` (default `1h`) asleep, the
   server runs the VM again for the length of a save, saves its memory to
   disk and ends its processes on the host, which frees the memory. A wake
   restores it. The server also takes this step early, the VM asleep
   longest first and without running it again, when the host is short of
   memory or a launch or wake needs the memory
   ([Recover from memory pressure](#recover-from-memory-pressure)).
   `--vm-unload-after 0` skips the first step: every sleep saves to disk.

On the host this default was measured on, 64% of the wakes of a sleeping
session VM came within an hour of its sleep and 44% within 30 minutes.

A VM asleep in memory is lost with the host, as a running one is: after a
host reboot or a crash of its Cloud Hypervisor process, the next wake starts
the session from its disk, as below for a VM with no saved memory left. A VM
asleep on disk survives both.

What applies to both steps:

- Every agent sleeps, and Standard sessions too. Background sessions never
  do.
- `--run-sleep-after` defaults to `5m` for session VMs. A value you set
  applies to VMs and containers alike.
- A save keeps every process, so a dev server does not keep a VM awake:
  neither a command in a terminal's foreground nor a background shell the
  agent started and does not wait for. It sleeps with the VM and answers
  again after the wake. A VM using more than half a CPU core, such as a
  build or a test run, stays awake. The other conditions above keep a VM
  awake as they keep a container, the agent's subagents and monitors among
  them, except a switch from Standard, which a restore never reruns. So
  does a wakeup the agent set that has yet to fire. Nothing from outside
  wakes a VM: a tunnel such as `cloudflared` or `ngrok`, a webhook receiver,
  or a quiet download or remote `ssh` job freezes with it and may lose its
  connection, so keep such a session in use, or set `--run-sleep-after` to
  `0`. A save that fails leaves the session running; Cloudfield tries again
  after another `--run-sleep-after`. A save refused before it starts, for
  room on disk or because the VM's memory could not be read, is asked again
  a minute later, and does not keep the memory guard from saving the VM;
  a VM asleep in memory stays there meanwhile.
  A message, or any other use, that
  arrives while a VM is being saved ends that sleep if the guest has not
  stopped yet, and the session stays awake. A save the server makes
  because the host is short of memory is not ended.
- A closed session's VM is stopped as soon as the close finishes, whatever
  `--run-sleep-after` is, and keeps its disks, except the cache disk, without its memory
  ([Resuming an ended session](#resuming-an-ended-session)). Closing
  or killing a sleeping session wakes it first, so its work is committed as
  for a running one
  ([Close a sleeping session whose VM cannot wake](#close-a-sleeping-session-whose-vm-cannot-wake)).

A sleeping VM keeps everything: its processes, including dev servers,
nested Docker containers such as a `docker compose` stack and the Browser
tab's browser; its terminals and shell tabs, which reconnect on the wake;
the agent process and its conversation; its disks. Connections to outside
the session, such as a database client's or a port forward's, can end while
it sleeps, and the programs holding them see them fail after the wake, as
after a network outage. The VM's clock is set right on the wake.

The terminals and shell tabs of a VM asleep in memory are let go of as for
one on disk, so typing in one reconnects it, which wakes the session. The
wake from memory posts no notice in the Chat view or the terminal.

A VM asleep in memory does not stop its clocks: on a test host, a guest
paused for 2 minutes read 2 minutes more uptime after the wake. Whether a
timer that came due meanwhile fires at the wake was not measured.
Timers in a saved VM stop with it and count only time awake: on a test
host, a 150-second `sleep` and a Node `setTimeout` started before a save
fired 44 seconds after the wake, the time they still had left. So an
Enhanced Claude Code session stays awake while a wakeup it set with
`ScheduleWakeup` (as `/loop` does) or a one-shot `CronCreate` has yet to
fire, and while a recurring `CronCreate` job runs, until `CronDelete`.
Timers that Cloudfield cannot see, such as a Standard session's or a `sleep`
in a script, wait for the next wake. Cloudfield's own wakes still wake a
sleeping session, Standard or Enhanced: mail, `cloudfield-internal report
--until` conditions and watches reach it as any message does.

A Standard session's Chat and Terminal views, and an Enhanced session's
Chat view, show **Asleep since** with a **Wake** button while it sleeps.
Selecting the row says whether the session is kept in memory or saved to
disk; the session's details read **Kept in memory while asleep** or **Saved to
disk while asleep**, and `cfd sessions <session-id>` says the same on
its `asleep` line.

A wake maps the saved memory and reads none of it before the VM runs: the
guest reads each page from its memory file when it first uses it
([vm-guest.md](vm-guest.md#save-and-restore)). On a hosted test runner, a
5 GiB VM whose memory file held 1.9 GiB woke in 1.1 seconds with the file
out of the host's page cache and in 0.2 to 0.7 seconds with it cached
(`TestKVMSleepWakeChain`). The cost moves to the first use of the memory:
on that runner, which is itself a VM, the first write to 341 MiB the guest
had not written since the wake took 5.5 to 10.8 seconds, and writing the
same memory again 0.2 to 0.35 seconds.

A woken session differs from one that never slept in three more ways:

- Its memory file stays on disk for as long as it runs, about the size of
  the memory the guest holds, and disk reclaim cannot free it
  ([Recover from disk pressure](#recover-from-disk-pressure)).
- It depends on the data filesystem while it runs: an I/O error there, or
  XFS shutting down, kills the VM's monitor, and its processes with it.
- The memory it has read and not written is page cache of that file, which
  the host counts as available and drops under pressure. A host short of
  memory so shows woken guests stalling on disk reads before available
  memory reaches the floor, and the memory guard's stall trigger is what
  acts on it ([Recover from memory pressure](#recover-from-memory-pressure)).

On a test host, a
message to a sleeping Claude Code or Codex session running a dev server and
a `docker compose` stack was accepted 0.7 to 1.5 seconds after it was sent,
and a start from disk after a failed restore took 5 seconds. The Chat view
and the session's terminal say
`Cloudfield had saved this session to disk and restored it`.

When the saved state cannot be restored, because the server now runs
another Cloud Hypervisor or guest kernel, or the file is gone or damaged,
an Enhanced session of an agent that restores its conversation starts again
from its disk: processes that were running end, the conversation is
restored, or waits for you when the agent refuses
([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)),
and the Chat view gives the restore's error. Any other open
session, a Standard one among them, stays asleep: the wake fails with the
restore's error, and the VM keeps its disk and saved state. Wake it again,
or close it and **Resume** it, which starts it from its disk. A sleeping
VM with no saved memory left starts from its disk whatever its agent, as a
resumed one does. A VM a failed save left running is taken up as it is
on the next wake.

The saved state is kept until the woken guest answers. A guest that
restarts or stops before that fails the restore at once, with the last
lines of the VM's console, such as a kernel panic, in the error. For a
guest that restarted, the server log also gets the warning `vm runtime: the
guest restarted instead of answering` with the first 100 lines its console
printed after the wake in `console_start`, which say what died before the
panic. While that guest wrote none of its disks its saved state still
matches them, and the session is handled as for any failed restore above:
one that stays asleep restores it again on the next wake. Once the guest
wrote a disk, the saved state no longer matches the disks: it is dropped,
and the session starts from its disk. Every wake that starts a session from
its disk because the restore failed leaves a note on the session's
timeline as it starts it: that its processes and terminals were stopped,
what is kept, and the first line of the restore's error. A wake that then
cannot reattach to the session says in its error that the session started
from its disk without its processes, with that first line. A guest
that keeps running but does not answer within 90 seconds holds the session
from then on: the record no longer says saved, its saved state stays on
disk as the file the guest's memory is mapped from, and the wake takes the
guest up as it is, or saves it again when the agent cannot be reached. A wake also
ends as soon as the VM stops under it, with
`the session's container exited with status <n> while the session woke`,
rather than after its time runs out: 3 minutes, plus 1 second per 20 MiB
of saved memory, which is more than a wake needs now that it maps that
memory and reads none of it
([vm-guest.md](vm-guest.md#save-and-restore)).

A saved VM takes about as much disk as the memory its processes use, after
the guest drops its page cache: 137 MiB for an idle test VM of 2 GiB whose
page cache held 1400 MiB. A save waits up to 40 seconds for the host to get
that cache back first ([vm-guest.md](vm-guest.md#limits-stats-and-the-clock)),
and a wake, close or kill that arrives during that wait ends the save and
leaves the session awake, unless the server makes the save because the host
is short of memory; once the guest is paused it waits for the save. When
disk runs low, Cloudfield deletes the saved memory of the longest-sleeping
sessions first
([Recover from disk pressure](#recover-from-disk-pressure)). A server
restart or update leaves sleeping VMs asleep; the next use wakes them. A VM
asleep in memory stays paused in memory across it, and its
`--vm-unload-after` runs on from its sleep. The stop does not wait for it:
a paused guest answers nothing, so the server closes its connection to the
agent without asking the guest, as a kill of the server does. On a
bare-metal test host a stop over 1, 5 and 20 such VMs took 10, 24 and 47 ms
(`TestKVMServerStopDoesNotWaitOnHaltedVMs`); asking each guest first took
9 seconds whatever their number. The new server holds no
connection into it. Once its running sessions are back, it takes up each
such VM, two at a time and the session asleep latest first: it runs the VM
again for as long as reattaching to the agent takes and pauses it again.
Every process in the VM runs for that time. The session stays asleep
meanwhile, since when it was, and nothing is noted in it, unless its agent
started a turn in that time: then the server wakes the session. Its wake then only runs the CPUs again, as before the restart, and
starts the diff watch, which a take-up leaves to it: on
the bare-metal test host a take-up took 71 to 90 ms and 5 to 7 ms of the VM's
CPU, and the wake after it 13 to 14 ms (`TestKVMARestartTakesUpHaltedSessions`).
A wake that arrives during a take-up waits for it, at most 30 seconds. A
take-up that fails starts no agent and leaves the VM paused, and the server
logs `scheduler: take up a halted session VM; its wake reattaches to it`
with the error. The wake of a VM not taken up, that one or one woken
before its turn, runs it again and reattaches to its
agent and terminals as the wake of a saved VM does, without reading memory
from disk, and says `Cloudfield had left this sleeping session's VM in
memory, not saved to disk, and took it up again`: 74 to 88 ms on that host. A
VM recorded asleep that still runs when the server starts, as a stop during
its save leaves one, or one paused in memory that the server finds frozen,
as a crash during the memory guard's save of it leaves one, is saved then
only if its memory fits on the data disk
by the memory guard's rule
([Recover from memory pressure](#recover-from-memory-pressure)).
One that does not fit stays as it is and logs `scheduler: save a sleeping
session's VM; it stays running run=<id>`: a wake resumes it, and the memory
guard saves it once the host is short of memory and the disk has room.
Until then the dashboard and `cfd sessions <session-id>` word it as
kept in memory with every process, and
`cfd-server status` counts it under `asleep in memory`. A
stop cuts short a wake still running and leaves its session asleep: with
its saved state, or, once the restore has resumed the guest, with its VM
running, which the next server saves again, or wakes if the memory guard
had saved it.
The agent keeps running in the VM, and the next wake reattaches to it,
unless the wake had already started the VM again from its disk: then the
next wake starts the agent and restores its conversation.

## What stays after a session ends

| Action | Container | Checkout | Resume |
| --- | --- | --- | --- |
| **Close** (`cfd close <session-id> --outcome merged` or `abandoned`) | Paused for the close's commit, then stopped with only its disks kept, a VM's cache disk excepted ([environments.md](environments.md#sessions-in-virtual-machines)), until the server's disk is 85% full ([Recover from disk pressure](#recover-from-disk-pressure)) and at most for `--run-container-ttl` (30 days). A Standard or mode-switched session's container on a Docker host stays paused with its memory instead, kept 7 days by default ([Resuming an ended session](#resuming-an-ended-session)). | Kept while the container is kept. Removed after that, but no sooner than `--checkout-ttl` (72 hours) after the session ended: at 30 days with the defaults, or sooner when the container goes early. | In the kept container until the deadline or the container goes, then in a new sandbox: **Resume** or `cfd resume <session-id>` ([Resuming an ended session](#resuming-an-ended-session)). The deadline is cleared while the session is open; the next close sets a new one. |
| No activity for 7 days in a live session, `needs-attention` included | As **Close**, with the outcome `completed`. Its timeline notes `Closed after 7 days without activity`. Only activity counts: a question waiting for an answer, a pause or a turn that made no progress does not keep it open, while an open exec or port forward, a change of mode or account, and a session the memory guard saved while it worked do. A sleeping session's 7 days run from its sleep; an awake one's restart with the server. A sleeping session VM is woken first to commit; while admission refuses the wake, it stays open until the next hourly check. | As **Close**. | As **Close**. |
| No activity for 24 hours in a subsession that shows its reported success (`agent reported success`), still attached to its parent | As **Close**, with the outcome `completed`. Its timeline notes `Closed 24 hours after it reported success, with no activity since`. Its result already reached its parent, and its sandbox holds disk until it closes. Anything a close would cut short keeps it open: a request waiting for an answer, a turn, a queued message, an open tool call, a background task, a wakeup the agent set, an open exec or port forward, a change of mode or account, and a session the memory guard saved while it worked. A later turn, question or `waiting` report replaces the success it shows, so the 7 days above apply instead. A sleeping session's 24 hours run from its sleep: a session VM saved to disk runs nothing, so a background shell it was saved with, such as a dev server, does not keep it open. It is woken first to commit, as above. | As **Close**. | As **Close**. Its parent's mail to it is refused with `-32004` ([coordination.md](coordination.md#subsessions)). |
| A Background session finishes | Removed at once. | Kept for `--checkout-ttl` (72 hours) after the session ends. | No. |
| **Kill run** (`cfd kill <session-id>`) | Stopped and removed. | Kept for `--checkout-ttl` after the session ends. | In a new sandbox. |
| **Free sandbox…** | Removed. History stays. | Kept until `--checkout-ttl` after the session ended. | In a new sandbox. |
| **Delete run** (`cfd delete <session-id>`) | Removed. | Removed with the transcript and records. | No. |

Every row removes the session's browser companion, the Chromium container
behind its Browser view. A resumed session creates a new companion when its
Browser view is next used. A companion left behind by a crash or a failed
cleanup step is removed at server start and then hourly: when its session has
ended or is unknown to the server, or when the session container it shares a
network with is gone. A companion an open session can still reach is never
removed. The sweep reads only this server's journals under
`<data-dir>/scheduler/browser/`; a companion with no journal there, such as one
another server on the same Docker daemon started, is left alone.

The session branch is published before a checkout is removed, so cleanup never
loses committed work. Once the disk is 85% full Cloudfield removes the
container sooner, and below the reserve the checkout too
([Recover from disk pressure](#recover-from-disk-pressure)). Resume uses
the same container or VM disks and checkout while they are kept, and builds
a new sandbox once they are gone
([Resuming an ended session](#resuming-an-ended-session)). When
retention ends, a closed session's reason reads `retained container expired` or
`retained container unavailable`; when a filling disk removes the container
early it reads `retained container reclaimed for disk space`.

Cloudfield captures evidence before it removes a container or checkout. A
closed session's container or VM waits for that capture, since it may hold
the only copy of the session's final state. A capture made at the close
whose packet has since expired, as it has when the default 30 days of both
end, counts as made. A capture that fails is tried
again 15 minutes later, then after 30 minutes, 1, 2 and 4 hours. The count
and the wait survive a server restart; a try the server makes as it starts,
inside that wait, is not counted. A try that only waits is not counted
either: while the host is too short of memory to
boot a stopped VM for the capture, Cloudfield tries every 15 minutes, and
while that boot backs off it waits for the boot's next try. After the sixth
failure the periodic tries stop:

- A checkout that is a directory on the server outlives the container and is
  captured again before checkout cleanup removes it, so the container is
  removed without an evidence packet when its retention ends or the disk
  fills. The timeline notes `Stopped capturing this session's final
  state after 6 tries. ... Last error: <error>`.
- A checkout on a disk of the session's VM has no other copy, so the VM
  stays, also past its retention and when the disk fills. The timeline notes
  `Kept this session's sandbox: its final state could not be captured
  in 6 tries, ... Last error: <error>`, and the session shows `Evidence
  preservation failed; cleanup stopped retrying and keeps the sandbox until
  the session is deleted`. Such a session cannot be relaunched. **Free
  sandbox…** tries the capture once more and returns its error. A close
  tries it too, except inside the last failed boot's backoff, which a
  server restart forgets: then it boots nothing and fails with `... a
  close after <time> boots the VM to commit it again`; nothing boots it
  before a person closes or deletes again. **Delete
  run** (`cfd delete <session-id>`) makes that try too, and removes
  the VM and what it holds whether the try works or fails. A try the host
  is too short of memory to boot the VM for is not made: the delete fails
  with `... delete the session again once the host has the memory to boot
  its VM`.

Deleting a closed session before the capture is given up makes the capture
first: for a stopped VM it commits the work to the branch, which a delete
keeps. While the capture fails or waits, so does the delete, with the
capture's error and `<n> of 6 scheduled tries at this capture have failed,
the next no sooner than <time>; after all 6 have failed, a delete goes ahead
once it has made one more try, whether that try works or fails`. The delete's
own try, made inside the wait, is not one of the six. The time is left out
after `Cloudfield boots the VM to commit it again at <time>`, which names
it.

A session that was still open when its container's removal was left
unfinished, as a server restart can leave it, is captured before each retry
of that removal, with the same six tries and the same outcome.

If the checkout is already gone, no retry can capture it: cleanup finishes
without an evidence packet and
the reason gains `evidence unavailable: session checkout missing`.

A session VM's checkout is on the VM's disk, which only the VM reads. When
the VM stopped before the session's final commit - it died, its saved state
was gone when a close or kill woke it, its close commit failed, or
the session ended after the VM's 10-minute linger - or stopped with a HEAD
that never reached the server, as after a final commit whose publish failed,
Cloudfield boots the VM
without the agent's command and setup script, commits the checkout as the
session's final commit, publishes the session branch, captures evidence and
stops the VM. A saved VM is restored instead, since its saved memory may
hold writes its disks do not, and a VM the disk guard holds only has its
vCPUs started. The boot runs on the server, not in the call that needs it,
one on the server at a time, and holds its session from its start until
it has recorded its outcome and stopped the VM: no other close, kill,
release, delete, acknowledged close, periodic retry or checkout cleanup
acts on the session meanwhile. A call that needs the session waits until
20 seconds after the boot started, or after the call started when that
is earlier; past that, the call fails with `Cloudfield is booting the VM
to commit its work, and gives up by <time>` (or that it is about to boot
it, is committing the work, or waits for another session's boot, each
with when that gives up) and the boot goes on. A call after the boot ended
sees its outcome: a failure the caller did not wait for is the next
capture's error. The checkout cleanup leaves a session whose boot runs for
its next pass. Until the boot's VM is stopped, the VM serves its checkout
only to the boot's own commit, so a `files.write` or file sync to it fails
as for a stopped VM, and the memory guard does not freeze it. The boot
gives up 90 seconds after it started, the VM runtime's wait for a booting
or restored guest: that covers its wait for another session's boot, the
memory check, the wait for the VM's lock and the guest's helper. A boot
that timed out waiting for its guest is a failed boot like any other; one
that timed out before it booted, waiting for another session's boot or
for memory, waits for the next try. The commit and publication after the
boot get 60 seconds, as a finishing session's do, and the stop after them
30 seconds, its wait for the VM's lock and power-off included. A boot that
committed the work leaves no boot error: the session shows `Evidence
preservation failed; cleanup will retry` until a capture succeeds. A
server shutdown that ends it records nothing. The boot passes the
memory check of a wake, and counts against later ones while it runs, but
saves no idle VM and skips the disk check: disk reclaim runs these boots
to free checkouts. While it does not fit, it waits for the next try. A
boot that fails otherwise is retried 15
minutes later, doubling up to 6 hours, and the checkout stays; for a closed
session's kept VM these tries end after the sixth failure, as above. Only once the VM is gone,
so that no boot can make the commit, the reason gains `work could not be
captured: the session VM stopped before its final commit and is gone`.
Cleanup then keeps the disk, with `its VM is gone and stopped before the
session's final commit, so the changes it made after its last publish are
on its disk alone`, as below, of a session whose diff watch started, which
`checkouts/<run-id>.diffsnap/watched` records. It keeps it too for every
session whose checkout an older server made, which recorded no watch: its
`checkouts/<run-id>.json` lacks `records_watch`. The checkout of any other
session whose diff watch never started, such as a launch that failed
before it, is removed.

In a container session, an evidence capture may add at most 64 MiB of file
content the workspace repository does not already hold; a diff snapshot, a
live patch and a Files diff may stage at most 128 MiB of it. Content the
workspace repository holds counts nothing, whoever put it there: the base
branch, a branch a session published, anything pushed to the workspace. A
file that is only touched counts nothing either. A report over the limit is
refused with:

```
coord.report: capture evidence: ... gitengine: evidence storage limit exceeded: the checkout holds at least <n> bytes, counting only files changed since the last snapshot, the workspace repository does not have, over the limit of 67108864 bytes. Largest new files: "<path>" (<n> bytes), ... The work is not lost: the checkout and its branch are unchanged. Move these files out of the checkout or delete them, then try again; .gitignore keeps out only files Git does not track yet. If they came from upstream, the workspace repository does not have them yet: push <base> into it from a linked clone (`git push aether <base>`), or have a workspace admin set up a mirror, which refreshes it from upstream before each launch (`cloudfield workspace mirror configure --workspace <workspace> --source <upstream-url> --branch <base> --auth github`)
```

The count stops once it passes the limit, so `<n>` can be lower than the
total; a refusal that counted the whole staged tree says `holds <n> bytes`
instead.

A diff snapshot, a live patch and a Files diff do not refuse for a file
that alone is over 128 MiB and that the checkout's own index does not track:
they leave it out, never read it, and stage everything else. Such a file is
left out even when the workspace repository already holds its content, and
it counts toward neither the limit nor the free disk. The snapshot's tree
drops it even if an earlier snapshot held it. Each `run.diff` whose
snapshot left files out names the largest three in `left_out`
([`GET /api/v1/run/<run_id>/patch`](local-gateway.md#get-apiv1runrun_idpatch)).
The first snapshot after the file is deleted, moved out of the checkout or
ignored (`.gitignore` or `.git/info/exclude`) publishes without `left_out`.
A tracked file over the limit, smaller files that pass it together, and an
evidence capture are still refused with the text above, and so is such a
file in a session VM whose guest predates `left_out`.

When a session VM's guest and the server differ in version, as described
below, a count the guest makes covers every file of the checkout, held or
not: 64 MiB for evidence and 128 MiB for a snapshot, refused with
`retained Git input exceeds 67108864 bytes` (`134217728` for a snapshot).

A newer base branch merged into the checkout counts only what the workspace
repository has not seen. A workspace with a mirror sees upstream at each
launch; one without sees only what is pushed to it, so merging an upstream
that moved by more than the limit since the last push is refused until the
branch is pushed with `git push aether <base>`. A capture that runs past the
two-minute report budget is refused with `capture evidence: ran out of time
(the limit is 2m0s); the work is not lost, report again`.

In a session VM only the guest can read the checkout, so the guest counts:
it sends the server the ids of the blobs it would add, the server answers
which ones the workspace repository lacks, and the guest refuses with the
text above before it sends any object. It then sends only the blobs the
repository lacks. The server counts again what arrives, in a quarantine
directory it deletes on a refusal, so a refused capture or snapshot leaves
nothing on the server's disk. A capture or snapshot may hold at most one
object per 64 bytes of its limit; the server reads the count from the
pack's index and refuses more with `the session's VM sent <n> objects, over
the <n> that the limit of <n> bytes allows at 64 bytes for each object`. For
evidence it also adds up everything that arrived, 64 bytes for each object
and the size of every object but the blobs the workspace repository holds,
and refuses a total over the limit with `evidence storage limit exceeded:
the session's VM sent <n> objects counting <n> bytes, 64 for each object and
the rest content the workspace repository does not have, over the limit of
67108864 bytes`. A capture or snapshot that holds an object its tree, or a
snapshot's HEAD, does not reach, and the session's store does not hold, is
refused with `the session's VM sent <n> objects that <id> does not reach`.
So is a copy of a VM's commits into the session's store, for a publish of
its HEAD or for a commit of its changes, that holds an object the HEAD, or
the commit's staged tree and HEAD, do not reach.
A session VM that booted before the server was
updated, as one that slept through the update, runs an older guest that cannot
ask. For a report, the server has it stage the checkout as for a commit,
which the guest does not count, and send every object the server's last
snapshot and the fork point do not reach; the server then counts, in the
quarantine, only what the workspace repository lacks, so a report is
refused only past the limit of new content, with the text above, or when
those objects make a pack over 128 MiB, as over the evidence limit. A live
patch or Files diff works as before the update: the guest counts every file
of the checkout, and one past a limit is refused with the old text followed
by `this session's VM runs a guest older than the
Cloudfield server, which counts every file of the checkout, not only the
content the workspace repository lacks. The work is not lost: close the
session and relaunch it, so its VM boots the current guest`. Such a guest
cannot rename or delete in the Files view either: `files.rename` and
`files.remove` answer `-32004` `<method>: this session's VM runs a guest
older than the Cloudfield server, which cannot rename or delete files in the
checkout. The work is not lost: close the session and relaunch it, so its VM
boots the current guest`. A guest newer
than the server, as after the server was rolled back, also counts every
file, and its refusals past a limit end with `the Cloudfield server is older
than this session's guest and cannot say which content the workspace
repository already holds, so every file counts. The work is not lost: update
the Cloudfield server, then try again`.

A checkout over the evidence storage limit cannot be captured, so the session
gets no evidence packet. Cloudfield commits the checkout's files as a `wip:`
commit, publishes the session branch, adds `evidence unavailable: evidence
storage limit exceeded` to the session's reason (shown by `cfd sessions
<session-id>` and the dashboard), and only then removes the checkout. If the
commit, the publish or that reason write fails, the checkout stays.

Removing a checkout first moves the session's diff history out of it into
`checkouts/<run-id>.diffsnap/`, which stays; this reads the session's diff
events from the event log. If any step fails, the checkout stays and the
server logs `scheduler: checkout gc: capture before cleanup` with the session,
the attempt, the next retry time and the error. Retries wait 15 minutes,
doubling to at most 6 hours, and continue until cleanup succeeds. The wait
restarts from 15 minutes when the server restarts. A checkout whose `.git` the
server will not read, such as one where `.git` is a file or `.git/objects` is a
symlink, is removed together with its recorded history: that history is read
through the checkout.

While the checkout is there, git reads its objects from
`checkouts/<run-id>.diffsnap/checked-objects/objects/`, which the server
brings up to date before each read. No object reaches git before the server
checks it. A loose object is copied once it hashes to its name, and the new
ones are packed together and indexed. A pack with the same bytes as a pack
of the workspace repository is linked from the repository with that pack's
own index; any other is indexed again with `git index-pack`, never reading
the checkout's `.idx`, `.rev` or `.bitmap`. The check is `git fsck
--strict` of the new objects alone. With git 2.43 it refuses `nulInHeader`,
`unterminatedHeader`, `badObjectSha1`, `badParentSha1`, `badTree`,
`badTreeSha1`, `badType`, `duplicateEntries`, `missingAuthor`,
`missingCommitter`, `missingObject`, `missingTag`, `missingTagEntry`,
`missingTree`, `missingType`, `missingTypeEntry`, `multipleAuthors`,
`treeNotSorted`, `unknownType`, `emptyName`, `fullPathname`, `hasDot`,
`hasDotdot`, `hasDotgit`, `nullSha1` and `largePathname`, and an object git
cannot read. It ignores the rest: the lookups of objects another names
(`gitmodulesMissing`, `gitattributesMissing`), so packs from a shallow
fetch, a partial clone or `git fetch --filter` are taken, and the checks of
dates, time zones, names, emails, file modes, `.gitmodules` and
`.gitattributes`, unless the workspace sets them ([teams.md](teams.md)); a
git that lacks some, as 2.34 lacks the `.gitattributes` ones, skips them. A
read that needs an object no store holds fails with git's error. A refused
object fails that session's reads with `the server refused an object of the
checkout: <git's error>` until its file changes or goes. Checks run apart
from reads, one at a time per session and at most one per four CPUs on the
server (at least one), each with one thread, in the order asked; a session
asking again waits behind every session already waiting. A pack's check
stops after 45 seconds plus a second per 25 KiB of the pack, at most 15
minutes, which refuses the pack with `the check of the <n>-byte pack passed
its <limit> limit` until it changes. A pause of a session's VM, whose clock
goes on, takes at most a 64th of the limit. A pack's check is not bound by a
read's deadline and runs once; for 5 seconds from its start reads wait for
it, then they fail with `the session's objects are being checked; try again
when the check ends` until it ends. A session's diff watch retries its
snapshot through that error for a minute before it marks the diff not
current, so the check a session's VM runs on every start marks nothing
when it ends within that minute; its last snapshot, taken as the watch
stops, waits for none. Evidence capture and checkout removal,
which hold every session's operations, check nothing themselves and fail at
once with that error on an object not yet checked. Cleanup that meets a
refused object, or one not yet checked, keeps the checkout as for
unpublished commits, with `keep the checkout of session <run-id>: <the
error>` as its reason. Each copy, and each pack indexed, needs its size
plus 128 MiB free on that disk beyond other writes in progress. Otherwise that session's snapshots, diffs and
publishes fail with `snapshot input exceeds storage limit: the disk of
<folder> has <n> bytes free`; free space on that disk and the next one
succeeds. Files the checkout no longer holds leave after what it holds now
is in place. A pack the update saw is kept even if the checkout dropped it
since, and a loose object the checkout no longer holds is dropped only
while the checkout's packs are still the ones the update took, so a git
reading the reader meanwhile finds every object the checkout's history
needs; what is kept leaves on a later update. When the disk refuses a copy
they leave at once and the operation fails, and a git reading the reader
then may not find every object. One update, with its wait for another
update of the same session, stops after 30 seconds, failing that
operation, and the next goes on from there. The reader of an earlier
version, `checkout-reader/`, is removed on the session's next read.
Removing a session's checkout or history waits for its reads and its
reader update in progress only until the removal's own deadline, then fails
with `wait for the reads of the index copies of session <run-id>: context
deadline exceeded` or `wait for the checkout reader of session <run-id>:
context deadline exceeded` and leaves what it had not yet removed; the next
removal finishes it. An `objects/pack` of more than 65,536 files fails the
operation with that error. A loose object file the server cannot open
without waiting fails it with `gitengine: the session holds a file lease on
<path in .git/objects>; it was left out of the server's copy for this
pass`. At start the server points each
`.diffsnap/` whose `objects/info/alternates` names its checkout's
`.git/objects`, as an earlier version wrote it, at `checked-objects/`. An
alternates file it cannot read is logged as `gitengine: cannot read the
alternates of a diff history` and left as it is. When it cannot rewrite one
that names the checkout it logs `gitengine: cannot point a diff history at
its checkout reader; removing its alternates` with `run=<run-id>` and the
error, and removes the file: until the session's next snapshot or diff
rewrites it, git reading that history fails with its own missing-object
error. A file it cannot remove either is logged as `gitengine: cannot remove
the alternates of a diff history`, and the start goes on.

That store holds only what the session's snapshots added. It reads the fork
point from the repository of the session's workspace in `repos/` (for an
extra repository, the repository of that one's workspace), where the ref
`refs/aether/sessions/<run-id>` keeps it from `git gc` until the session is
deleted. The server writes and checks the store's new pack in a scratch folder
beside it, `checkouts/<run-id>.diffsnap.share-*/`, and then switches the
store to it. A removal that fails before the switch leaves what the history
reads as it was; the new pack may already sit beside the old ones, and the
next removal replaces it. The next start deletes a scratch folder left by a
server that stopped during a removal. Once switched, the history is shared:
if dropping what it no longer needs (its older packs, loose objects the new
pack holds, an old pin in the workspace repository) then fails, the server
logs `gitengine: a session's history is shared but keeps files it no longer
needs` with the session and the error, and those files stay until the
session is deleted.
While it moves the history, git reads the checkout's objects through the
checkout reader, as above. Any error before the switch, such as a full disk,
a copy the free disk refuses or an object git cannot read, fails the
removal, keeps the checkout and is retried as above; the server logs
`gitengine: a session's history could not be shared and stays as it was`
with the session and the error each time. The removal waits for another
operation on the session's history only until its own deadline, then fails
with `wait for the history of session <run-id>: context deadline exceeded`.
Before it moves the history, the removal checks that the session's commits
are published, which brings the checkout reader up to date too; an error
there fails it with `gitengine: keep the checkout of session <run-id>, which
holds work its branch lacks:` and the error, in the scheduler line above,
with no history line. When the error is `Permission denied` for an object
under `checkouts/<run-id>/.git/objects/` or
`checkouts/<run-id>.diffsnap/objects/`, make that file readable to the
server's user and the next retry finishes.
A container session whose final commit failed, in its own repository or an
extra one, holds those changes in the checkout alone, so cleanup keeps all
the session's checkouts while that failure is recorded, before it captures
evidence, failing with `scheduler: checkout gc: the final commit of <key>
failed, so its changes are not committed:` and git's error, or with
`scheduler: checkout gc: read whether a final commit failed:` and the error
when the server cannot read that record. The session's page keeps showing
the failed commit. Once the hourly retry, or **Publish again**, commits and
publishes the changes, the next cleanup goes ahead. A failed commit of a
repository whose workspace was deleted keeps nothing.
For a session VM, the removal first ends the session's diff watch, which
sends the checkout's last changes, then decides. A running VM is asked for
its HEAD, which is copied to the server and published first; an error
asking or copying keeps the disk. The server does not read a stopped VM's
disk: it keeps the disk while the HEAD the VM last reported, or the one
the session's final commit installed, recorded in
`checkouts/<run-id>.diffsnap/reported-head`, never reached the server, as
when the final commit's publish failed or ran out of time. The error then
ends `its VM reported HEAD <commit>, which was never copied to the server`.
A commit of a running VM's changes that fails, such as the session's final
commit, writes its error to `checkouts/<run-id>.diffsnap/commit-refused`,
and the disk is kept until a later commit succeeds, with the error `the
server's commit of its VM's changes failed, so they are on the VM's disk
alone: <error>`. A HEAD over the 4 GiB one copy from a VM may bring
([Push and publish bounds](teams.md#push-and-publish-bounds)) writes that
copy's error to `checkouts/<run-id>.diffsnap/copy-refused`, and the disk is
kept with that error until the VM reports another HEAD. The first time after a server start that a removal keeps the
checkout this way, whatever failed before it, the session's timeline notes `Cloudfield keeps this session's checkout and tries again
later:` with the error. The server also keeps that error, cut to 2 KiB,
with the session, one per repository whose checkout it keeps, until a
removal succeeds, noted `Cloudfield removed the checkout it kept for
branch <branch>.`, or the session is deleted. The session's page shows it in
a **Branch not published** box, and `cloudfield sessions <session-id>` on an
`unpublished` line, without **Publish again**: only cleanup tries it
again. Deleting the session frees such a disk.

A kept disk whose VM is gone, so that no boot can publish it, holds the
only copy of the work that never reached the server. Cleanup tries it again
and keeps it until the session is deleted. The disk is
`<data dir>/checkouts/<run-id>/disk.qcow2`, a qcow2 disk over an ext4
prepared disk, with the checkout in `checkout/`
([vm-guest.md](vm-guest.md#checkouts)). An admin copies its commits out
without mounting it: `qemu-img` (from `qemu-utils`, which the server's VM
setup installs) makes a raw copy, `debugfs` (from `e2fsprogs`) copies only
the checkout's objects and refs into a new bare repository, and git runs as
the admin's own user on that repository, never on the checkout's:

```sh
sudo qemu-img convert -O raw /var/lib/aether/checkouts/<run-id>/disk.qcow2 /tmp/<run-id>.img
sudo chown "$USER" /tmp/<run-id>.img
mkdir /tmp/<run-id>.git
debugfs -R 'rdump /checkout/.git/objects /checkout/.git/refs /tmp/<run-id>.git' /tmp/<run-id>.img
debugfs -R 'dump /checkout/.git/packed-refs /tmp/<run-id>.git/packed-refs' /tmp/<run-id>.img
find /tmp/<run-id>.git -type l -delete
rm -f /tmp/<run-id>.git/objects/info/alternates
git init --quiet --bare /tmp/<run-id>.git
git --git-dir=/tmp/<run-id>.git --no-pager log --oneline --all -5
git --git-dir=/tmp/<run-id>.git bundle create /tmp/<run-id>.bundle --all
```

The second `debugfs` command reports an error when the checkout has no
`packed-refs`; that is harmless. `git fetch /tmp/<run-id>.bundle` in any
clone then brings the commits in.
`cloudfield delete <session-id>` discards the disk with the session.
To give up the history instead, delete the session with **Delete run** or
`cloudfield delete <session-id>`, which removes the checkout with its
recorded history.
Deleting a workspace first copies the fork point into each store that
still reads it, such as another workspace's session that used it as an extra
repository. Stores that older servers wrote with their own copy of the fork
point shrink the same way, one at a time, after the server starts. A copy
writes the store's whole history, fork point included; a shrink writes only
what the session added. Both refuse a store while the disk has 256 MiB or
less free, or less than what they may write plus 128 MiB, with
`the server has too little free disk`. A refused workspace deletion fails with
that error; a refused store waits for the next start, and the server logs
`server: share diff history with workspace repositories`.

A push, a session's publish, a mirror refresh, a file save or an evidence
capture can leave loose objects in the workspace repository, and the server
turns off the `git gc` that git would start after a fetch or push. Instead the
server compacts the workspace repositories when it starts, before it starts
its services, the scheduler, SSH or the dashboard, so nothing writes into a
repository while it is compacted, and at most once a day: before it packs
anything it writes the time to `repos/.compacted` in the data directory, and a
start within 24 hours of it skips compaction (a missing, unreadable or future
time means it runs). It spends at most 10 seconds in all, so it never adds
more than about 15 seconds to a start (10 seconds, then `SIGKILL` 5 seconds
after `SIGTERM` if git has not stopped). Each repository with 6,700 or more
loose objects gets one pack, the repository with the most loose objects first,
of up to 10,000 of them or 32 MiB of their content, reachable or not, made
with `git pack-objects --window=0` in a scratch directory under `repos/` and
moved in once complete and written to disk; the server then deletes the loose
files of the objects the new pack's index lists. An object larger than 32 MiB
stays loose, and so does an object whose loose file has more than one link: it
is neither counted nor packed until its other links are gone. A pack that a
stopped start moved in without its index is removed at the next start,
whatever the time in `repos/.compacted`. It deletes no object, packs no refs
and expires no reflogs. Only the evidence prune ([privacy.md](privacy.md))
deletes objects, and its `git gc` folds the packs together; it too keeps
the loose files of objects it keeps that have more than one link. The remaining
loose objects, and repositories the 10 seconds did not reach, wait for the
next day's start; the server logs
`gitengine: the start's compaction time is spent; a later day's start compacts the rest`
or
`gitengine: compaction of a workspace repository stopped; a later day's start retries it`
when that happens. On an 8-CPU host at load 3 to 5, a server whose workspace
repository held 100,000 loose objects began answering on its SSH address 7.0
to 7.2 seconds after it started, against 0.9 to 1.2 seconds before this
compaction existed, and 0.1 seconds on a second start the same day.

A member's containers share one uid:gid mapping, so a launch under another
mapping is refused while one of them is live. A closed session whose cleanup
is still retrying counts only while its container exists: Cloudfield asks Docker
before refusing, and the refusal names it as `session <id> (cleanup pending)`
and includes any Docker error.

### Close a session whose VM cannot boot

Closing a session whose VM stopped before its final commit boots the VM to
commit it ([What stays after a session ends](#what-stays-after-a-session-ends)).
When that boot fails, the close fails with its error, such as
`scheduler: capture evidence: scheduler: boot the stopped VM to commit its
work: vm runtime: helper of VM <id> did not answer: ...`, and so does every
close after it while the boot fails. A guest whose helper never answers
fails the boot after 90 seconds with `... did not answer: ... context
deadline exceeded`; a close that waited 20 seconds for it fails first with
`Cloudfield is booting the VM to commit its work, and gives up by <time>`,
and the boot's error is stored when it fails, on the session's sidecar
when no sandbox owner holds it. The session, and the `cleanup_pending`
warning of the next close, show `work in the VM was not captured: <the
first line of the boot's error>`; the server log keeps the whole error,
with the VM's monitor and console log tails.

To close it without that work, close it again over that warning: answer `y`
to `Close anyway? [y/N]`, pass `cfd close <session-id> --outcome
abandoned --force`, or pick **Close as abandoned** or **Close as merged** in
**Close session…** while it shows the error. A connector or the dashboard
assistant cannot do this for you: `aether_stop_session` refuses such a close,
also with `acknowledge: true`, and names **Close session…** and
`cloudfield close <session-id> --outcome <outcome> --force`
([connectors.md](connectors.md)); it still relabels a closed session as
another outcome, which gives nothing up. A connector close whose own boot
fails has already closed the session: once the boot error is stored it
says so, with the error and the same two ways; before that, while
Cloudfield stops the VM, or for a session with no sandbox owner, whose
error is no `boot_error`, it answers with the server's error as it is.
The close sends the boot error
it showed; when that is still the session's stored error, Cloudfield gives
the capture up without booting the VM, as the sixth failed try does above,
and the close succeeds: `cfd close` prints `work in the VM was not
captured: <error>`, and the timeline notes `Kept this session's sandbox: its
VM did not boot to commit its work, and the session was closed without it.
... Boot error: <error>`. The VM and its disk stay as a kept VM does: no
periodic try boots it, and disk reclaim leaves it. **Free sandbox…**, or a
server restart after the session's retention ended, tries the capture once
more and removes the VM only when that try works; **Delete run** makes that
try too and removes the VM whether it works or fails. Either outcome gives
the capture up; the outcome only labels the session. Only a stored boot failure closes this way: a commit or
publish that failed in the booted VM stores no boot error, the warning
carries none, and the close fails as before.

A session whose sandbox removal is already pending, such as one whose
retention ran out while the server was down, does not close this way. Its
warning carries no `boot_error`, and an `acknowledged` close is a plain
one: as its own outcome it retries the removal, which tries the capture
first; as the other outcome it is refused with
`session cleanup is pending`.

### Close a sleeping session whose VM cannot wake

A close or kill of a session asleep in a VM (Delete kills a live session)
first wakes it. The wake runs on the server, and every close, kill or
message that arrives meanwhile shares it. The call waits for it until 20
seconds after the call started; past that it fails with `scheduler:
session <id> is asleep: Cloudfield has been waking the VM since <time> to
end it, and gives up by <time>`, and the wake goes on. The wake gives up 3
minutes after it sets its deadline, plus a second for each 20 MiB of saved
memory it loads. While it still waits for the save of a session falling
asleep, or the memory guard's save of a running VM, the answer names no
time to give up by; the deadline is set after that save. Other waits, such
as a save that frees memory for the wake or the guard's save of a VM
already asleep in memory, can fall before or after the deadline is set. Meanwhile `run.get` carries `waking: true` and `waking_since`, and
the connector's `aether_get_session` says `Cloudfield has been waking it
since <time>`. A wake that works lets the next close or kill go on, and
the work is committed in the restored VM.

When the wake fails, what happens next depends on what the VM runtime
still holds, read from its own record rather than from the error, so a
server restart changes nothing:

- **The saved memory, or the VM in memory, is still there.** The session
  stays asleep with it, and the failure becomes the session's boot error,
  on its sidecar too. When the restore could not load the saved memory,
  for an agent that cannot start again from its disk without losing its
  conversation, it reads `the saved memory of this session cannot be
  loaded and will be discarded; work not committed in it is lost. The load
  failed: <the first line of the restore's error>`. Any other failure,
  such as admission refusing the wake for want of host memory or disk, the
  host network failing before the load, or an agent that could not be
  reattached after the restore, which saves the VM again, reads `the saved
  memory of this session could not be woken and will be discarded; work
  not committed in it is lost. The wake failed: <the first line of the
  wake's error>`. A close or kill without it wakes the session again and,
  when that fails too, fails with `scheduler: session <id>: <the boot
  error>; close it acknowledging this to end it without its saved memory`.
  After a wake that started the VM and failed, a close or kill inside the
  wake's backoff (30 seconds, doubling up to 10 minutes) does not wake it
  again. The next close's `cleanup_pending` warning shows the boot error
  as `detail` and `boot_error`, so `cfd close` (a `y` answer or
  `--force`) and **Close session…** send it back as the acknowledgement.
  Such a close discards the saved state and boots the VM from its disks to
  commit its work, as below. Each wake replaces the boot error with its
  own, so a close acknowledging an older one ends nothing; a wake that
  works, or a new save, clears it. A kill, and so a Delete of a live
  session, has no acknowledgement: close it first.
- **The VM runtime dropped the saved memory**, as it does once the guest
  wrote its disks after the save. The wake starts the session again from
  its disk, its agent included, and the close or kill goes on in that VM.
- **Nothing is left otherwise**, as when the saved state's files are gone
  or the start from the disk failed. The close or kill goes on: the VM is
  booted from its disks to commit its work
  ([Close a session whose VM cannot boot](#close-a-session-whose-vm-cannot-boot)),
  and only that boot's failure is a boot error to acknowledge.

A close that arrives while the server saves the session, for its sleep or
for the memory guard, wakes it once the save is done; the 20-second answer
counts that wait as part of the wake. A close acknowledging the boot error
does not wake the session; when a save or another operation still holds it
20 seconds after the call started, it fails with the waking answer above if
a wake that a message started is under way, and otherwise with `scheduler: session <id>
is asleep: wait for another operation on session <id> to finish: context
deadline exceeded`, and a later close goes on. A wake that ran past the time it
gives up while it puts the VM back to sleep is answered with `it gave up
at <time> and is putting the VM back to sleep`.

### Resuming an ended session

**Resume** reopens an ended Standard or Enhanced session, whatever ended
it: a close, a kill, a failure or a server restart. It is the session
header's button (plain beside **Review** when the session awaits review),
the button in the ended session's message box and **Resume session** in
**More**; on the command line it is `cfd resume <session-id>`, and
`cfd reopen` is the same command. A Background session is refused: launch a
new session on its branch.

A resume needs what a launch needs: you may steer the session and launch in
each of its workspaces, the member whose home it mounts is still a member
who reaches them, its login is one you may use, and its owner is under the
[live-session limit](environments.md#live-sessions-per-member). The session
opens as needing attention until its agent's next turn. It keeps its id,
branch, transcript and Changes, which still count from its fork point.

A resume on another login builds a new sandbox even when the session kept
one, because the kept one mounts the old login:
`cfd resume <session-id> --login <name>`, or `--account <member-id>` for a
teammate's shared account. When the login the session records can no
longer be used, the refusal ends with the logins you may name in its place:
`...; resume the session on another login: <member-id>, <member-id>/<login-id> (work)`.

A subsession whose parent has ended would be stopped again with it, so its
resume is refused: `session <id> is a subsession of <parent>, which has
ended, so it would be stopped again at once. Resume it on its own
(cloudfield resume <id> --on-its-own), after which it reports to no parent,
or resume <parent> first`. The dashboard
asks which, with **Resume with its parent** and **Resume on its own**; the
command line takes `--on-its-own`. A subsession resumed on its own reports
to no parent from then on.

A closed session keeps its sandbox until its deadline, 30 days after the
close by default (`--run-container-ttl`), and resumes in it. The closed
session shows the deadline under its header. After it, or sooner once the
server's disk is 85% full
([Recover from disk pressure](#recover-from-disk-pressure)), the session's
container or VM disks are deleted, and Resume builds a new sandbox
([A new sandbox](#a-new-sandbox)).

A session VM, or the container of a session launched and closed as Enhanced,
is stopped when its session closes. It keeps its disks, except a VM's cache disk, and no memory; a VM
with a checkout stays up with only its helper for the 10-minute linger
first, which the memory guard leaves to end. Resume starts it from those
disks:

- Files, installed packages and the checkout are as the close left them. The
  environment's setup script does not run again.
- Processes that ran at the close are gone, as are the terminals and the
  Browser view's pages.
- The agent reopens its conversation: an Enhanced session through its ACP
  server, a Standard one with the agent's resume command, such as `claude
  --resume <id>` or `codex resume <id>`.
- An Enhanced agent whose ACP server refuses to restore its conversation
  leaves the session with **Conversation not restored**
  ([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)).
  A Standard agent that has no resume command or reported no conversation
  is not started: the terminal is a login shell under a line that says why.
  One whose resume command fails, as it does when the conversation was
  deleted, leaves its error and a shell. Both read **Agent not running**
  ([When the agent exits](terminal.md#when-the-agent-exits)), and the
  earlier transcript stays in the session.

A kept sandbox that does not start leaves the session open and asleep, with
**Wake failed** and `the session is open and its sandbox did not start; wake
it to try again, or close it: <error>`. **Wake** tries again; **Close
session** ends the session again as it had ended and keeps the sandbox until its old
deadline. A kept sandbox found removed is replaced by a new one. An Enhanced
agent that fails to start once its sandbox runs shows its error in the Chat
view instead, as after a server restart.

On a hosted test runner, a closed VM of the `ubuntu:24.04` image with no
checkout kept 9 MiB of disk, and 300 MiB after installing `gcc`,
`libc6-dev` and `make` and building a program: its disks hold only what the
session wrote over its image. Its command ran 1.0 to 1.3 seconds after the
resume began; the agent's own start comes on top.

A session VM closed by an older server, which saved its memory, is restored
from that memory instead, with its processes.

Any other closed session's container, a Standard or mode-switched
session's on a Docker host, stays frozen with its processes in memory until Resume
thaws it, which restarts nothing: Docker starts a container only with the
command it was created with, which for a Standard session runs the task
again. Nothing frees that memory for new sessions, so with the default
`--run-container-ttl` such a container is kept 7 days. A value you set
applies to it as well. **Free sandbox…** frees one sooner.

#### A new sandbox

Every ended session that keeps no sandbox resumes in a new one, built on its
branch. The call answers at once, and the session shows the step the start
is at: `Starting sandbox`, then `Checking out the branch` and `Running
setup` in a VM, then `Reopening the conversation`. A start that has not
finished after 5 minutes fails.

- **The checkout.** A checkout the server still keeps
  ([What stays](#what-stays-after-a-session-ends)), a directory or a VM
  disk, is used as it was left. Otherwise each repository gets a new
  checkout of the session's branch at its tip. A branch that was deleted is made again at the last
  commit the session published, or at its fork point once that commit is
  gone too.
- **The environment** is set up as for a launch, setup script included.
  Running processes, `/tmp`, installed packages and, in a new checkout,
  files git ignores are gone.
- **A line** says the session runs in a new sandbox, where each checkout
  stands (as it was left, at the tip, moved since the session last
  published, or made again) and what did not carry over. An Enhanced agent
  gets it in front of your next message. A Standard session prints it in
  the terminal and on the timeline.
- **The conversation.** An Enhanced agent restores it through its ACP
  server ([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)).
  A Standard session's terminal boots the agent's resume command when the
  session recorded a conversation and Cloudfield has a resume command for
  the agent, which is so for Claude Code, Codex and oh-my-pi; otherwise it boots
  a login shell under a line that says why
  ([When the agent exits](terminal.md#when-the-agent-exits)). An Isolated
  Standard session whose agent keeps its conversations in its own copy of
  the home lost them with its sandbox: the old id goes on the timeline.
- **Messages** sent while the sandbox starts wait, labelled **Waits for the
  sandbox**, and reach the agent once it is up. For Claude Code, Codex and
  oh-my-pi in a Standard session the first rides on the resume command as its
  prompt, with the line in front, and reads **Queued** with no **Take back**
  from then on, unless the agent does not start and it waits again.

A start that fails removes its container, and the checkouts it made unless
the sandbox had started (its setup passed, so the agent may have written
there) or the container is not confirmed removed; it never removes a
checkout it reused. A kept checkout is reused by the next Resume. The
session stays open with no sandbox and shows **Sandbox did not start** with
the error and **Retry**, and **Close session** when it had ended before
this resume: Close session ends it again as it had ended. Nothing else starts the
sandbox again, neither mail nor typing; a message sent meanwhile waits for
the next Resume or Retry. A kill, close or delete during the start stops it
at its next step.

## Tuning

`cfd-server serve` reads these from `/etc/aether/server.conf`. Set one by
its flag name, then restart. For durations and ceilings, `0` means the default.

```sh
sudo cfd-server config set stall-threshold 20m
sudo systemctl restart cloudfield-server
```

| Flag | Default | What it changes | When to change it |
| --- | --- | --- | --- |
| `--stall-threshold` | `10m` | How long a live session may go with no agent output, file change or working report before it parks as stalled. Waiting states fall back to `waiting` after three times this. | See below. |
| `--first-event-grace` | `3m` | How long an Enhanced turn may wait for the agent's first update before it parks as stalled. At most `--stall-threshold`. | Raise for agents that think for minutes before they stream anything. |
| `--stream-quiet-grace` | `5m` | How long an Enhanced turn with no tool running may go without agent progress before it parks as stalled. At most `--stall-threshold`. | As above. |
| `--poll-interval` | `30s` | How often stalls, retention and disk are checked. Values above `1m` act as `1m`. | Keep it at a third of the threshold or less. |
| `--checkout-ttl` | `72h` | How long a finished session's checkout is kept after the session ends. It also stays while the session's container is kept. Negative keeps every checkout, and disk cleanup leaves them alone. | Lower on a small disk. |
| `--run-container-ttl` | `720h`; `168h` for a container that stays frozen in memory | The longest a closed session's container or VM disks are kept for resuming in them ([Resuming an ended session](#resuming-an-ended-session)). A value you set applies to every closed session. Negative removes them at once. | Lower when paused containers hold too much memory, or closed sessions too much disk. |
| `--run-sleep-after` | `30m`; `5m` for session VMs | How long an idle Enhanced session of an agent that can restore its conversation keeps its container running, and how long any idle session VM runs before it falls asleep ([Idle sleep](#idle-sleep)). `0` keeps every session awake. | Lower on a host short of memory; `0` when processes in idle sessions must keep running. |
| `--vm-unload-after` | `1h` | How long a sleeping session VM stays paused in memory, where it wakes in milliseconds, before it is saved to disk ([Sessions in VMs](#sessions-in-vms)). `0` saves every VM as it falls asleep. | Raise on a host with memory to spare, so more wakes are instant; lower, or `0`, when sleeping sessions must survive a host reboot sooner. |
| `--min-free-disk` | automatic | The free-space reserve per filesystem, in bytes. The save band of a host of session VMs comes on top and has no option. Negative turns every disk check off; the memory check stays. | See below. |
| `--run-cpus` | 8, or the host's CPU count if lower | CPU ceiling per session and environment. | Lower to share a small host. |
| `--run-memory` | 8 GiB | Memory ceiling per session and environment, in bytes. Swap adds a quarter of it, in a container from the host's swap and in a VM from a swap file on its data disk. | Raise when sessions hit out-of-memory kills. |
| `--run-pids` | `4096` | Process and thread ceiling per container. | Raise for builds that start many processes. |
| `--agent-update` | `true` | Update a shipped agent in the member's home, in the background, when a session launches. | Turn off on a host without internet access, or to hold a version. |

The CPU, memory and process ceilings apply to containers created after the
change. A host-wide out-of-memory kill takes container processes first, then
session VMs, and the server last
([Recover from memory pressure](#recover-from-memory-pressure)). Under
CPU and disk contention the server gets a hundred shares to each container's
one
([install.md](install.md#keep-the-server-reachable-under-load)).

### Picking a stall threshold

For agents that report their turns (`claude`, `codex`, `opencode`, `pi` and
`omp`), a finished turn parks the session at once, and the threshold only catches
an agent that hangs mid-turn. For other agents, silence is the only signal,
and a long build or slow tool call looks the same as a hang.

- Too low, and long tool calls park healthy sessions as stalled.
- Too high, and a wedged agent wastes hours before anyone notices.

10 minutes suits interactive sessions. Raise it for Background sessions with long
builds. Lower it to a minute or two for many short scripted sessions.

An Enhanced session is judged on its agent's progress: messages, thoughts, tool
calls, plans, subagents, compaction, background task progress and permission
requests. Cloudfield's own calls to the agent, the history a restored session
replays, and mode, command and usage updates are not progress. How long it may
stay quiet depends on where the turn is, its phase:

| Phase | Limit |
| --- | --- |
| `awaiting-first-event`: the prompt was sent, nothing came back | `--first-event-grace` |
| `streaming`: the agent replied, no tool is running | `--stream-quiet-grace` |
| `tool-running`: a tool call or a compaction is open | `--stall-threshold` |
| `tool-running` between turns: background tasks hold the session | three times `--stall-threshold` |
| `awaiting-input`, `between-turns`, or the turn that asks for a missing report | `--stall-threshold` |

A stall that names a phase is a possible stall: the dashboard shows
**Possibly stalled**, never **Needs you** or **Disconnected**. **Disconnected**
needs the agent process or its connection to end. An agent that thinks for
minutes without streaming a thought parks at the short limit and returns to
`running` with its next update. A resume or a server restart starts the quiet
time over.

Cloudfield restarts nothing on its own. The session's Chat view shows
**Possibly stalled** and the reason on one row above the message box, with
the agent's last progress, the phase and the connection behind the row's
arrow. The row offers:

- **Stop turn** cancels the turn. It costs nothing.
- **Open trace** opens the turn's model calls and tool calls.
- **Resend last prompt…** sends your last prompt again after you confirm. It
  costs tokens, and the agent may repeat tool actions it already took. A turn
  that is still running finishes first, so stop it to send now.

Messaging a stalled session usually gets it going. The echo of your message does
not count as agent output, so a hung agent still reads as stalled afterwards.

### Picking a disk floor

The automatic reserve suits most hosts; raise `--min-free-disk` for large
checkouts or a filesystem shared with other services. Host memory is checked
separately: a launch needs the larger of 2 GiB and 10% of RAM available, plus
512 MiB for it and each launch already starting. Memory ceilings are not
reservations, so idle sessions can share a host. Refusals and the cleanup order
are in [Recover from disk pressure](#recover-from-disk-pressure).

## Limits

- `aether.db` does not sync every write to disk. A killed server loses no
  committed write, but a power loss or kernel crash can drop the last few;
  the database stays consistent.
- A Standard agent survives a server restart only if its own process
  survived. Extra terminals in a session lose their old output streams.
- Cloudfield restarts only an Enhanced agent a signal killed, once per 5
  minutes. A Standard agent killed for memory leaves its terminal on a login
  shell: the server is not told that it exited. An exit code alone
  does not prove memory was the cause. A cgroup v1 host posts no
  out-of-memory note; check `docker inspect` and the kernel log there.
