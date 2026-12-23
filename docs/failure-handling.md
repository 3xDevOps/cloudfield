# Troubleshooting and failure handling

If you cannot start or reach a session, run this on the computer where
you installed the client.

```sh
cloudfield status
```

Read the error and the suggested next step. Check the client and server
versions before following instructions for a different release.

## Find your symptom

- **`not linked`** - If a teammate invited you, follow
  [Join the server](teams.md#join-the-server). If you set up the server,
  return to the [quickstart](quickstart.md).
- **`pending approval`** - On v0.10.0, ask a server admin to check your
  membership. Run the status check again after approval.
- **No workspace** - A workspace is a repository and its sessions.
  Ask the person who invited you to [grant access](teams.md#workspace-access)
  to the repository you need. Check that its name appears under `workspace`.
- **`installed, no login found`** - On your computer, run
  `cloudfield agent login <name>` with the agent name from the message.
  If it has no login command, run `cloudfield terminal` and follow
  [the agent's sign-in instructions](harnesses.md#supported-agents).
  Start a session to check the login works.
- **A launch fails** - Keep the exact error. Check
  [launch and mirror failures](#launch-and-mirror-failures) or
  [the workspace budget](teams.md#budgets).
- **The server is short of resources** - Ask the operator to check
  [disk space](#recover-from-disk-pressure) or [memory](#recover-from-memory-pressure)
  before retrying.
- **`Paused by the operator`** - The person who runs the server paused
  this one session: see [A session paused by the operator](#a-session-paused-by-the-operator).

## Getting help

Give the person who runs your server the platform, versions, time of
failure, step you took and exact error. Remove private repository names,
addresses, login details, tokens and invitation links. Share only the
relevant lines.

### Support

- **Questions and private diagnostics** - Email <team@cloudfield.ai>.
  Include only the relevant, redacted lines. Leave out tokens, login
  files, credentials and invitation links.
- **[Security reports](security.md#report-a-vulnerability)** - Do not open a public issue.
  Email <team@cloudfield.ai> instead.
- **Other bugs** - Open a [GitHub issue](https://github.com/3xDevOps/cloudfield/issues).
  Describe how to reproduce the bug, what you expected and what happened.
  Keep private diagnostics out of the issue.

## Reading the recovery tables

The steps above cover v0.10.0. The detailed reference
below also covers developer nightly builds for rapid iteration. On v0.10.0,
use `cloudfield` for `cfd` and `cloudfield-server` for `cfd-server`.

On **v0.10.0** use [Relaunch](#relaunching-a-closed-session) for a closed
session. The **Resume** steps for ended sessions and idle release, and the
per-session disk limit, below apply to developer nightly builds.

A session is one agent working on one task in its own sandbox on the server.
While it is live its status is `running` or `needs-attention`; when it ends it
is `completed`, `failed`, `interrupted`, `merged` or `abandoned`. The reason
shown beside the status says why it is there.

Quoted server errors on v0.10.0 may use the older executable name
([Old names](install.md#old-names)).

## What happens when

| When | What you see | What Cloudfield does | What you do |
| --- | --- | --- | --- |
| The server restarts or is killed, and session sandboxes survive | Sessions keep their status. | Reattaches to every live sandbox. An Enhanced agent keeps running under its keeper, and the new server adopts its conversation, turn and open requests ([Restarts and failures](enhanced-sessions.md#restarts-and-failures)). A kill accepted before the crash is issued again. | Nothing. When the keeper is gone, the conversation is restored in a fresh process and a turn that was cut off parks with `turn interrupted`: send a message to continue. |
| The server restarts while a session ends | The session still reads ending. | Takes the end up once the server is ready and goes on from the step it reached, one end at a time ([How a session ends](#how-a-session-ends)). | Nothing. |
| The server restarts while it keeps [spare sessions](enhanced-sessions.md#spare-sessions) | Nothing. | Leaves a spare that waits with its vCPUs stopped as it is, checks it again and keeps it in its member's pool for launches of its kind ([Spare sessions](enhanced-sessions.md#spare-sessions), Server restart). It starts no agent in a spare and connects to none: the claim attaches to the agent that waits there. Runs the VM of every other spare again to take it up, then removes it, and a waiting one that fails a check or that its pool has no room for, with its VM and checkout, and with the branch of a claim the stop cut short. A removal kills the processes of the spare's VM and asks nothing of its guest, so a guest that does not answer cannot hold it. Nothing of a removed spare is committed or published. The log says which were kept and why the others went ([Where a launch or a wake spends its time](#where-a-launch-or-a-wake-spends-its-time)). | Nothing. |
| The host reboots, or Docker restarts without `live-restore` | Live sessions read `interrupted` with `server restarted: container exited <code>` (or `server restarted` when the container is gone). Each is listed in its owner's **Needs you** as Ended until a member opens it ([Needs you](#needs-you)). | Tries to commit the partial work as `wip: <task>` and publish the session branch. The start-up pass removes the checkout when it passes the checks in [A kept checkout](#a-kept-checkout); otherwise the server keeps it, says why, and the hourly pass tries again. | **Resume** it (`cfd resume <session-id>`), which builds a new sandbox on its branch ([Resuming an ended session](#resuming-an-ended-session)), pull the branch (`cfd pull <session-id>`) or start a new session. |
| A server stop or update leaves the server unreachable for longer than a few seconds | Clients cannot connect. The server log shows `stop: still in a step step=<name> waits_on="..."`. | Logs each step of the stop with its time, and after 75 seconds writes its stacks to the log and exits as if killed. | [A server stop that takes long](#a-server-stop-that-takes-long). |
| A server update is interrupted, or the new version cannot boot | `cfd server update --status` shows `failed` or `rolled_back`. | Replaces nothing until every binary is verified. Rolls back a version that cannot finish booting. | [Recover from a failed server update](#recover-from-a-failed-server-update). |
| The link to the server drops, or the server stalls, within a second after the server last sent the dashboard (through `cfd gui`) anything: an answer, an event, terminal output | The read sent next fails after a minute with `server did not answer <method> within 1m0s`. | Sends that read on a control channel it kept open, which skips the check a new channel makes that the connection still answers ([local-gateway.md](local-gateway.md#design)). It closes that channel; the next call opens a new one, which waits for a stalled server or redials a dead link. | Retry: the view's **Retry**, or reload the page. |
| Free disk falls toward the floor | Launch refused with `scheduler: insufficient disk headroom: ...`. | Frees space on its own first, in a fixed order. | [Recover from disk pressure](#recover-from-disk-pressure). |
| Host memory is low, or the server stalls on memory | Launch refused with `scheduler: insufficient host memory headroom: ...`. | For low available memory, saves idle session VMs to disk and checks once more before it refuses. Below the floor it freezes every session VM at once, so none takes more memory, then saves awake session VMs to disk and thaws the rest; it never kills one. | [Recover from memory pressure](#recover-from-memory-pressure). |
| An Enhanced Claude Code session is idle for `--run-sleep-after` (30 minutes) | The Chat view shows **Asleep since &lt;time&gt;**; `cfd sessions` shows `asleep` in its `SANDBOX` column. | Stops the container with `docker stop`, freeing its memory and CPU, and keeps its disk and checkout. | Nothing. The next message wakes it ([Idle sleep](#idle-sleep)). |
| A Standard or Enhanced session in a VM is idle for `--run-sleep-after` (5 minutes) | As above. | Pauses the whole VM in memory with every process in it, freeing its CPU. After `--vm-unload-after` (1 hour) asleep, or sooner when the host is short of memory, saves it to disk, freeing its memory. | Nothing. The next message wakes it, from memory or from disk ([Sessions in VMs](#sessions-in-vms)). |
| An open Standard or Enhanced session goes unused for `--run-release-after` (48 hours) | **Freeing the sandbox. Saving work.**, then **No sandbox since &lt;time&gt;**. The session keeps its status and its place under **Needs you**. Timeline note `Released this session's sandbox: nobody had used the session since <time>. ...`. | Commits and publishes its work as an end does, then removes the container or VM with the files git ignores and the processes in it. A turn, queued prompts or background work the agent waits for hold it. | Nothing. The next message, mail or **Resume** starts a new sandbox on its branch ([Idle release](#idle-release)). |
| A session's sandbox reaches 80% of `--run-disk` (32 GiB) | Timeline note `This session's sandbox holds <size> of its <limit> disk limit: <largest parts>. ...`; the agent gets the same text as mail. | Once per sandbox. In a VM, deletes the least recently used Go build cache entries until 8 GiB are left. | Delete what the work no longer needs ([Disk limit per session](#disk-limit-per-session)). |
| A session's sandbox in a VM reaches `--run-disk` | Writes in the session fail with `No space left on device`; `df -h` there shows what is left. Timeline note `This session's sandbox is at its <limit> disk limit: <largest parts>. ...`; the agent gets the same text as mail. | Nothing is stopped or committed: the session, its turn and its sandbox keep running. Each checkout keeps 512 MiB more for a commit. Trims the Go build cache to 8 GiB. A session in a container is not held. | Delete files the work no longer needs, or raise `--run-disk` ([Disk limit per session](#disk-limit-per-session)). |
| An agent goes silent | `needs-attention`, reason `stalled: no output or file changes for <duration>`, state **Waiting**. An Enhanced session is **Possibly stalled**: `stalled: possibly — no progress for <duration>, <phase>, transport open`. | Keeps the session supervised. It returns to `running` as soon as the agent writes output, makes progress or changes a file. | Attach (`cfd attach <session-id>`) or send a message. See [Picking a stall threshold](#picking-a-stall-threshold). |
| The VM of a Standard or Enhanced session dies while the session runs | Timeline note `This session's VM stopped while the session ran: <cause>. ...`, then the agent works again. | Starts the VM again from its disks and tells the agent, once an hour at most. | Usually nothing ([A VM that dies](#a-vm-that-dies)). |
| A running session loses its sandbox, and it is not started again | **Sandbox stopped** with what the runtime reported. The agent may also show **Turn interrupted** with the connection error. | Tries to save the checkout before removing the sandbox. | [Check the cause](#why-a-session-stopped), then **Resume** to start a new sandbox. |
| A Standard agent exits | **Agent not running**, with `the agent exited with code <n>`. The terminal is a login shell in `/workspace`, and messages wait. | Opens a shell in place of the agent, lists the session under Needs you and sends its owner a push, `Agent not running: the agent exited with code <n>`. A subsession's parent is told once, a minute later, and stops waiting on it. It does not restart the agent on its own. | **Resume** or **Start a new conversation** on the session's page, or `cfd resume <session-id>` ([When the agent exits](terminal.md#when-the-agent-exits)). |
| A Background agent exits | `completed`, or `failed` with `agent exited <code>: <last line of output>`. | Commits and publishes the branch, then removes the container. | Read the full output in the session's transcript. |
| The agent hits its account's usage limit | `Usage limit reached on <owner>'s account; ...` when it cannot continue. | Moves the session to another account that has usage left. | [Usage limit mid-session](#usage-limit-mid-session). |
| The owner of the session's shared account revokes the share | `account share revoked: <owner> revoked access to their account; ...` when it cannot continue. | Moves the session to another account the launcher may use, or fails it and removes its container. | [Account sharing](security.md#account-sharing). |
| An agent update fails, or the vendor is unreachable | Timeline note `could not update <agent> from <version>: the updater exited <code>: <output>`. | Launches whatever is installed without waiting for the update. Tries again from that home after 15 minutes. | Usually nothing. `sudo cfd-server config set agent-update false` turns updates off. |
| An agent update an older Cloudfield interrupted left the agent's npm package missing | The launch that starts the repair may not find the agent. | Restores the copy in `~/.local/lib/.<agent>-update.*/previous` in the background, before contacting npm. | Launch again. The next launch finds the agent. |
| An SSH connection drops during an attach | The dashboard's terminal reconnects. `cfd attach` and `cfd terminal` exit 1 with the connection's error, for example `cloudfield: cli: the connection ended before the server sent the session's exit status`. | Nothing changes for the session: its terminal lives on the server. Input that never reached the server is dropped whole. | Attach again. The full transcript replays before live output. |
| A `cfd forward` connection drops | The local port stops answering. | Closes both ends of the tunnel. | Run `cfd forward <run-id|terminal> <port>` again. |
| A pause of a session in a VM fails because its guest cannot freeze the session, such as one whose cgroup tree is gone | The pause fails with the guest's error, which ends `: the session runs on`, for example `vm runtime: pause VM <id>: guest: freeze the session: rpc error: code = Internal desc = freeze the session: open /sys/fs/cgroup/session/cgroup.freeze: no such file or directory: the session runs on`. The session reads as running. | Records the session as running, since a guest that answers a freeze with a failure has thawed back whatever it froze. Its agent and terminals go on, and a server restart reconnects to them. A freeze the guest did not answer in time is thawed back by the server; only when that thaw fails too does the VM stay recorded as paused. | Retry the pause. A guest that refuses every pause cannot be paused for as long as the session lives. |
| A session VM's guest kernel freezes, some vCPUs halted for good and the rest spinning while they wait for them | The session reads **Waiting** (**Possibly stalled** for an Enhanced session), `stalled: no output or file changes for <duration>`. The dashboard reports `server did not answer dev.terminal.list within 1m0s`, and `cfd ssh <session-id>` signs in but runs nothing. The server logs `scheduler: read container memory events run=<id> ... guest: stats: rpc error: code = DeadlineExceeded` every 30 seconds. On the host, `systemctl status aether-vm-<run id>.service` lists the VM's `cloud-hypervisor` process, and `top -H -p <its pid>` shows some `vcpu<n>` threads at a whole CPU and the others at none. | Nothing. On developer nightly builds the release's guest kernel has no paravirtual spinlocks, which removes the known cause: a host kernel from Linux 6.15 on can drop the wake-up of a vCPU halted on one. On v0.10.0, or with a `vm-kernel` built with them, any session VM can freeze this way, and a VM booted by an earlier release, a spare session's included, keeps the risk until it next starts from its disks. | As root on the host, send the VM one NMI: `curl -sS --fail -w '%{http_code}\n' --unix-socket <data dir>/vm/<run id>/api.sock -X PUT http://localhost/api/v1/vm.nmi` prints `204`. The halted vCPUs wake, `<data dir>/vm/<run id>/console.log` shows `Uhhuh. NMI received for unknown reason`, and the session carries on with every process. On a developer nightly build, **Free sandbox** (`cfd free <session-id>`) moves the session onto the current kernel: its next message starts a new VM, and the processes it ran end ([Free a sandbox now](#free-a-sandbox-now)). |
| An operation on one session never returns, such as a pause its container runtime does not answer | A pause, resume or mode switch of that session waits for it. A close or kill answers after 20 seconds with the session ending. The dashboard reports `server did not answer <method> within 1m0s`; an agent's `aether-internal subsession cancel` gives up after 30 seconds. | Ends each waiting request when its caller gives up, with `wait for another operation on session <id> to finish: context canceled`, and leaves the session as it was. A wake of the session while it sleeps waits until its own time runs out instead (3 minutes, longer for a saved VM), then shows **Wake failed** with `wake the session: wait for another operation on session <id> to finish: context deadline exceeded`. These waits for a stuck session have no limit: the session's end, which reads ending meanwhile, and every end that waits to be tried again, since those go one at a time ([How a session ends](#how-a-session-ends)); deleting the workspace of a closed one, which holds up every launch; and the stop or close of a subsession whose parent ended, which keeps queued subsessions from starting. | Retry. Only a server restart ends an operation that never returns; sessions whose sandboxes survive keep their status (first row). |
| A launch is still waiting for its turn when its caller gives up | The dashboard reports `server did not answer run.launch within 1m0s`. | Launches are admitted one at a time, and wait as well for a resume of a closed session, an environment terminal's start, a workspace import or a mirror refresh in progress. One not yet admitted is dropped, so no session appears later; one already admitted keeps starting. | Launch again. |
| A launch cannot refresh the workspace mirror | The launch fails with `gitengine: mirror <kind> for branch "<branch>": <diagnostic>`. No session is created. | Never falls back to an older base on its own. | [Launch and mirror failures](#launch-and-mirror-failures). |
| Your environment's main shell exits | The environment terminal closes. | Stops the terminal and keeps the stopped container. | Open the environment again. It starts the container, or rebuilds it from your saved image. |
| An Enhanced session fails | **Disconnected**, with `enhanced session failed: <error>` or `enhanced session ended: ...`. | Keeps the session up on its login shell. | [Enhanced sessions](#enhanced-sessions). |
| A session runs out of memory | Timeline note `Out of memory: the kernel killed a process in this session at its <n> GiB memory limit (peak <n> GiB)`. | In a VM, ranks the agent behind the commands it runs and everything else in the session, a terminal's processes and nested containers included: the kernel kills the largest of those first, unless the agent holds half the session's memory and swap more than it. A command counts as the agent for up to a quarter of a second after it starts. An agent you start by hand in the terminal is not ranked. Restarts an Enhanced agent the kernel killed, with its conversation ([Enhanced sessions](#enhanced-sessions)). Nothing else: the killed process may be a tool or the shell, and in a container also a Standard agent. | Send the interrupted message again after **Agent killed**; otherwise check whether the agent, and what you started in a terminal or a nested container, is still running. Raise `--run-memory` if it keeps happening. With `limit-notices` on, the session's agent gets one notice per limit in its inbox ([Limit notices and the session's size](coordination.md#limit-notices-and-the-sessions-size)). |
| A session reaches its process limit (`--run-pids`) | Commands print `fork: retry: Resource temporarily unavailable`; Go programs die with `runtime: failed to create new OS thread`. | The process that hosts an Enhanced agent, a terminal or another managed command in the session (`aether-internal dev-exec`) adopts the orphans its command leaves, such as a headless browser's helpers or a nested container's `containerd-shim`, and reaps them when they end; other orphans go to the sandbox's pid 1, which reaps them. Older servers' `dev-exec` reaped none on a kernel without `/proc/<pid>/task/<tid>/children`, as a session VM's: each stayed a zombie and counted against the limit, so a long session that runs browsers or containers filled it in hours. A session started before the fix keeps its old host process. In a VM the agent has room above the limit, so it can still start a process; while a command forks without end that can fail for about a second. | In the session, `cat /sys/fs/cgroup/session/procs/pids.current` against `pids.max` in a VM shows how full it is, and `ps -eo stat= \| grep -c '^Z'` counts zombies. Launch a new session. Closing and resuming (`cfd resume <session-id>`) also clears them: the resume builds a new sandbox with the current server's `dev-exec` ([Resuming an ended session](#resuming-an-ended-session)). |
| A session in a virtual machine fills its `/tmp` | The tool that wrote fails with `No space left on device`. A switch between Standard and Enhanced, and **Resume** or **Start a new conversation** for a Standard agent that is not running, are refused with `the session supervisor cannot record the switch in /tmp/aether-supervisor: ... No space left on device`. | Nothing. The session keeps running and takes no more of the server's disk: `/tmp` is on the session's own data disk of 16 GiB, 32 GiB in a VM made before that size. Writes fail sooner when the sandbox reaches its [disk limit](#disk-limit-per-session). | Delete files under `/tmp` in the session. |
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
| `needs-you` | Needs you | A person is needed: a `needs-input` or `blocked` report, an open permission request or question, a usage limit Cloudfield cannot continue from, a session whose reports [only re-set a timer](watches.md#session-waits), an Enhanced turn that waits for a reply, a sandbox that did not start, a [broken wait](#waits-cloudfield-can-check), or a [stalled session](#stalled). |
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
| `system_fault` | A condition resolved, errored or expired, and its wake was not delivered within 5 minutes. | `Needs you`, reason `wait broken: <condition> resolved, but the agent was not woken`. The delivery error is on the condition, `last_delivery_error`. | Yes. The agent will not move on its own. Send it a message. |
| `system_fault` | A pending condition's source went unread for an hour. | `Needs you`, reason `wait broken: cannot read <condition> for over 1h, so the agent will not be woken`. | Yes. |
| `system_fault` | Every read of the session's conditions failed for an hour, counted from the first failure or from the wait's report if later. A read that succeeds starts the hour over, and so does a server restart. Before that the wait is `source_unknown`. | `Needs you`, reason `wait broken: cannot read this session's wait conditions for over 1h, so the agent will not be woken`. The server log has the read error. | Yes. |
| `unverified` | Every condition left pending before the current turn, or its wake was delivered. A session mail wakes cannot report `waiting` with nothing to check; a Background or protected one can, and so could any session before that rule. Once delivered, including a condition that resolved inside the agent's own report, the session waits on its agent, not on the condition. | The state, as described above. It goes stale like a wait with no condition. | No, until the wake has sat unread for 10 minutes: then the session is [stalled](#stalled). |

The dashboard words the same evidence with what it waits on, since when and
the deadline: "Waiting on checks for acme/app#7 since 14:02 / checked 2m ago /
deadline 18:02", the same with "status unknown since 15:10" in place of the
check, or "Wait fault: <condition>". [Session waits](watches.md#session-waits)
lists the line for each kind of wait. A session that reported another state and
still holds a wait shows its state and "Still waiting on ...".
`wait` and the reason reach every workspace member, so `<condition>` says only
what kind it is, such as `a pull request's checks` or `a set time`, never the
repository or session, and `detail` and `error` hold nothing a read found and no
error of a condition: those come from the owner's GitHub login and are in the
session's `wait_conditions`, which only its owner and admins read in full
([session waits](watches.md#session-waits)). Session details lists each
condition under **Waiting until** with since when it waits, what the server
last read, when it last checked and checks next, its deadline, its failures and whether the wake reached the agent, and
**Cancel** ends a pending one.
`cfd sessions <session-id>` prints each condition as an `until` line
with its id, its spec and `pending` or how it ended, since when, when it was
last checked and, while it is pending, its deadline, and `--json` carries them
whole as `wait_conditions`.

A broken wait is the only one that needs you, because only then can nothing
but a person move the session. A wake that was not delivered breaks the wait
though other conditions are pending. A condition whose source went unread does
not while another is still pending or its wake is on its way. While the
session still holds background tasks or, as a
parent, has a live subsession or unread subsession
mail, neither makes it need you, as those can wake it: the session keeps its
waiting state, marked `(wait fault)`, and needs you only once they end. Its reason holds no time or source status, and names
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
| `message-behind-turn` | An Enhanced session only, whose turn the stall check has parked as **Possibly stalled**, and then by what its agent session reports, all of: a turn is in flight with no tool call open, no subagent or background task at work and no compaction under way (a long tool call is work, however quiet); the turn has been silent for 10 minutes in the server's current connection to the agent (its last message, thought, tool call or request, its start, or the connection's opening, whichever is latest); and a prompt in the agent's own queue, or mail to the session that no inbox read has returned (a subsession's report, another session's message, a wait's result), has waited 10 minutes. Mail held by design, as for `owed-wake` below, does not count. | `Stalled: <what> has waited since <time> behind a turn that shows no progress. Interrupt the turn, or wait for it.`, where `<what>` is `a queued message` or `<n> queued messages`, and `<sender>` or `<n> unread mail items (the oldest: <sender>)`, joined by `and`; `<sender>` is `mail from subsession <session-id>`, `mail from another session` or `a Cloudfield notice`, as for `owed-wake`, and `<time>` is when the oldest arrived. | Open the session and interrupt the turn (the composer's **Interrupt**, or `cfd interrupt <session-id>`), which lets the queued prompt through and starts the wake for the mail; a reply would wait behind the same turn. |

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

`message-behind-turn` claims only its facts: a prompt or mail has waited
behind the turn, and the agent session reports a turn with no progress. It
is shown in Needs you, and its push reads the same as its reason. Its Needs you
row has **Interrupt**, which stops the turn as `cfd interrupt` does, and the
row says first that interrupting also stops the subagents the turn started.
Interrupt is not shown to a member who may not steer the session, and is
disabled while another member controls it. The stall ends when
the turn ends, works or makes progress, or nothing waits any more: the queue
is empty and the mail read. A stall that ends and forms again is announced
again, after another 10 minutes of silence. After a server restart
the 10 minutes of silence start again for a turn not yet flagged; a stall
already shown is kept. Its cause stays `stall`, so `cfd wait` exits 3
for it, as for any other need, and names `cloudfield interrupt <session-id>`.

It does not cover:

- a Standard session, which has no agent session to ask: its quiet turn
  stays **Possibly stalled** under Working, whatever waits behind it;
- a message waiting on a session the server holds for memory (its VM frozen
  or saved): the server's own memory notice says why it is paused;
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

- A Background or protected session that reported `waiting` with no `--until`
  condition; any other is refused without one or a live subsession. The server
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
affects, such as **Finished / merged into main** or **Finished / commits not
merged into main**; its arrow opens the list. **Finished / merge not
confirmed** means the check failed or ran out of time, so the commits may be merged.
The row offers the close that fits:

- **Mark complete** closes a live session as `completed`: it commits, publishes
  the backup branch and removes the sandbox like **Close**. An open PR or
  commits not merged into the base do not stop you from finishing.
- **Close as merged** is offered instead when the session's work is merged
  and none of its pull requests is still open; it records the session as
  `merged`. The server reads that from its own copy of the repository, so a
  pull request the agent opened and merged itself with `gh` counts.
- **Close anyway** means the check failed or the close affects something
  else, such as a running subsession. Expand the row to see the details.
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

What [reopens the session](coordination.md#a-reported-success-stands) clears
the review, and the next success report asks again. A turn that fails in a
finished session shows its failure. Once a later turn ends well, the success is
back, as put off if you had chosen **Review later**.

#### Mark all complete

**Mark all complete…** on the Finished: review header closes every one of
your own sessions in that group at once, each the same as **Mark complete**
on its page. It is on the group's header in the board's list and phone views,
beside **To review** inside Finished in the three-column board, and on
**Finished: review** in Needs you,
where it takes every workspace and exactly the sessions that group lists:
not those you put off with **Review later**, nor one showing another row,
such as a teammate's question. Teammates' sessions in the group are
never included; the dialog counts them. The board shows it only while it
is not filtered to another member.

A session with a close warning is left out unless you check it: a kept
checkout or a branch Cloudfield has not published, open subsessions, unread
mail, or sessions waiting for it. An open pull request or unmerged commits
are no warning here, as for **Mark complete**. Each warning says what closing
does, such as `Closing stops them.` for open subsessions. If a check fails or
runs out of time, **Check again** repeats it; your choices clear when the new answer arrives. The
server first reads the open pull requests of the listed sessions' subsessions
again from GitHub, and checks each session
again as it closes it, against what the dialog showed you; one that changed
since, such as one that gained a warning, reported again, was paused, was
reopened or whose agent works again, is not closed, and the dialog lists it with the server's error
under `Marked 44 complete. 2 were not closed:`. Each close returns before
the session's end finishes; the result counts those still ending, as in
`Marked 44 complete. 2 are still closing.`, and each session's page shows
its end's progress and any error.

From a shell, `cfd close --all-finished` lists the sessions it leaves out
and asks `Close 46? [y/N]:` on a terminal; `--force` includes the warned
ones. It exits 1 when any session was left out or not closed; when a call
to the server fails, it lists the sessions whose close is not known and
those not tried. A connector's
`aether_mark_reviewed` takes `all: true`
([connectors.md](connectors.md#writes)).

### The Review page

The **Review** tab, after **Needs you**, lists every finished session that
waits for a decision, in all your workspaces: **To review**, newest first,
then **Kept for later**. Its count is green; **Needs you** stays for work that
blocks an agent. The sidebar's **Finished: review** group and the session's
own row work as before.

Pick a session to read its task, the agent's success report and its
**Changes** beside the list, then decide in the bar under them: **Mark
complete**, **Not yet**, **Review later**, **Open pull request** or
**Close…**, with the same checks as the session page. In a narrow bar
**Open pull request**, **Review later** and **Not yet** show only their icon
when you use a mouse; pointing at one says what it does. On a touch screen
they keep their words. Opening a session in
Review counts as opening its result, so **Mark complete** is offered at once.
**Open session** opens its page. A decided session leaves the list and stays
open with its outcome.

Up and Down move through the list and Enter opens a session. With
**Single-key shortcuts** on in Settings, `J` and `K` open the next and
previous one. On a phone, open **Review** from **More**, whose tile shows the
count: the list comes first, the session on its own screen.

It worked if the session leaves the list and the tab's count falls. If
**Mark complete** is missing, you may not close that session: the bar names
its owner, who is asked to mark it complete.

### Before a close

Closing a session that others still depend on asks first. **Close session…**,
**Mark complete**, **Open in Standard** and `cfd close` read
`run.close_check` ([local-gateway.md](local-gateway.md#independent-execution-and-input-state))
and list what the close affects: protection, an open pull request, commits that
are not merged, mail from other sessions, sessions waiting for this one to
finish, and subsessions that close with it and what closing each of those
affects. Mail the agent read before it reported success does not count,
except a question it never answered. A subsession's unmerged commits have no
warning of their own when the session above it holds them. With any of these closing turns into a danger button
(**Close as abandoned**, or **Close anyway** for Mark complete from the
actions menu) and Cancel holds the focus. The row on the session page names
the same warnings itself and asks only over those other than an open pull
request or unmerged commits. A check that fails shows its error and
still lets you close. Closing as merged skips the unmerged-commits warning:
you are saying the work is merged.

**Mark complete** and `cfd close <session-id> --outcome completed` save the
work without claiming a merge. Neither asks again just because a PR is open
or a commit is unmerged. You can archive the completed session individually
without changing the PR. Bulk cleanup still leaves open PRs visible.

`cfd close` prints the warnings to stderr and asks `Close anyway? [y/N]` on
a terminal; `--force` skips the question. Without a terminal it prints them
and closes, so scripts keep working. A failed check prints its error. On a
terminal it then asks too, unless the server is older than the CLI and has no
check; there the close goes ahead:

```
Before closing run-d6ay38tj8j:
  pull_request: Pull request acme/api#7 was open, not merged, when Cloudfield last checked 2026-11-03T18:20:00Z. Closing leaves it open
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

A message that mentions you also waits in the dashboard's **Needs you**, under
**Mentions**, and counts in its number until you have seen it. It is a list of
its own in `attention.list`: the session keeps its state, and
`cfd sessions --needs-you`, `cfd wait` and connectors do not report it.

A reported success is never a need. While its `review` is `ready` or `later`
the session shows in **Finished: review**, its own group with its own
count below Needs you, and the label `Finished: review` in the dashboard and
`cfd sessions`. `attention.list` still returns it, as kind `ready` with the
reason `Finished: review the result`, after every item that asks something.

A reported success stays until a person's message, another session's question
or a message from its parent session reopens it. What else reaches the
session leaves the success and your review choice as they are
([A reported success stands](coordination.md#a-reported-success-stands)). A
message that leaves the session finished stays unread, so closing the session
can still warn about unread mail.

A reported success with an open attached subsession (queued, starting, or
live in any state, including one that reported) is not Finished: review
yet. The dashboard and `cfd sessions` show `Waiting for 1 subsession`
(`Waiting for 2 subsessions`), `attention.list` leaves it out, and nothing
is announced. Its run page lists each open subsession with its state and
offers **Close session…**, whose confirmation lists those that close with
it. A subsession's report, provisional report or end notice reaches a
parent whose success stands without waking its agent, so when the last one
ends the session is back in Finished: review and is announced once more.
The mail wakes the agent once that success is set aside, as when a person
sends the session a message. A detached subsession never counts. When the
last one stops counting without ending, because it was handed to another
member, cancelled or refused before it started, or deleted, the session
returns to Finished: review without that second announcement. A
[watch](watches.md) that already fired on the session's success does not
fire again on its return; the dashboard and the owner's notification show
it.

Only a top-level session can be Needs you or Finished: review, but for an
ended subsession whose parent has ended too. An attached
[subsession](teams.md#subsessions)'s reported success or failure is for its
parent agent only, which hears of it through its wait on the subsession: it
never counts as Needs you or Finished: review, never notifies and never moves
the family, whether the parent is working, waiting, stopped, paused or
ended. The parent carries the family: what surfaces is the parent's own
state. A subsession's requests of a person (a permission, question,
`needs-input`, `blocked`, a disconnect) still surface, listed with its
parent: below the parent's row in the sidebar and on the board, and on the
Needs you page with `Subsession of <parent>` on its card. A detached
subsession is a session of its own and follows the rules above. A subsession has no **Mark complete** of its own; it finishes by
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
| Ended, unarchived, with a [kept checkout](#a-kept-checkout) | Yes, as Checkout kept, in place of Ended or Finished: review, the owner only. A subsession's makes no row while its parent is open, and is on the parent's one row once the parent ended | Once each time a repository's checkout is first kept: `Checkout kept for branch <branch>: Resume the session to work in it, or Discard it`, or with more than one kept, `Checkouts kept in <n> repositories for branch <branch>: Resume the session to work in them, or Discard them` (`branches <a>, <b>` when they differ). An attached subsession's sends no push, whatever its parent's state. |
| Live, its diff not current because the server refused an object of its checkout, with no unseen reported failure or success awaiting review | Yes, as Diff not current, the owner only, asleep too | Once per refusal, at most once an hour for the session: `Diff not current: <error>`; over 240 characters, `Diff not current: Reported by the session: <the VM's error>` when a session VM reported it and that fits, else `Diff not current: open the session's Changes tab to see what to do.` Not while a check runs, or while a check past its limit waits to run again. |
| Review ready, live or `completed`, no subsession open | No: Finished: review | Once per success, quietly: `Finished: review the result`, at normal urgency, never in the desktop badge. |
| Review marked **Review later**, **Not yet** or complete | No | No. |
| A broken wait (`wait-fault`), including a [stalled](#stalled) session | Yes | Once: `Wait broken, send a message to continue: <condition> ...`; for `ready-not-queued`, `Stalled: a pull request this session waits on can merge and is not queued: merge or queue it`. |
| `working` or any waiting state, including `turn cancelled` | No | No. |
| Any state while the session is paused | No | Checked again on resume. |
| Any state from its agent's exit until its final status, or while it moves to another account | No in `attention.list`, push and watches: nobody can answer its requests | No. A watch keeps a request notification it already sent until the final status or the end of the move, then replaces it with `No longer needs you` if the need is gone; the session's own notification can be replaced sooner. When a move ends, whether the session moved or stayed and even when its row did not change, a need still standing that the session's own notification cleared during the move is announced again; one that stayed displayed is not sent twice. |
| A Standard session closed with a request open, then resumed | No: a resume starts the agent again in a new sandbox | No. |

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
| A recovery block or manifest for a running session VM | The growth line plus 4 GiB |
| A recovery block or manifest for a stopped session VM | The reserve |
| A wake (1 GiB); the helper disk a VM starts with | Nothing |
| A save of a session VM's memory; a VM's own copy of its cache disk | The reserve |
| A launch, an environment terminal, a browser or another new container or VM (1 GiB); the checkout disk a launch builds | The growth line |
| A stopped session VM's caches written back for its member; an agent program's disk; a checkout disk built ahead of the next launch; **Save environment** of a VM; the database copy of an update | The growth line plus 4 GiB |

| Host | Reserve | Save band | Growth line | Plus 4 GiB |
| --- | --- | --- | --- | --- |
| 629 GB filesystem, 29 GiB RAM, `session-runtime vm` | 20 GiB | 29 GiB | 49 GiB | 53 GiB |
| 64 GB filesystem, 8 GiB RAM, `session-runtime vm` | 5 GiB | 6 GiB | 11 GiB | 15 GiB |
| 64 GB filesystem, containers | 5 GiB | none | 5 GiB | 9 GiB |

With `carry-git-work` and `durable-commits` enabled together, a live
recovery copy that lacks room waits for a later attempt. A stopped VM
keeps its disks until the required copy succeeds. This can also delay a
kill or a delete that must first stop the VM. Free space on the data
filesystem and retry. Keep `artifacts/` and `artifact.key` intact.

Cloudfield frees space on its own, on every poll and before refusing a
launch. When a filesystem is 85% full it removes, at most every 5 minutes
and in this order, until it is at most 80% full:

- What nobody loses: unused standard and browser images this server
  recorded in Docker, unused standard and browser images in a VM runtime's
  own image store, caches over their budget or unused for long, and
  leftover scratch directories.
- The prepared checkout disks kept for the next launch, which that launch rebuilds.

Those are the marks and the period of Kubernetes' image garbage collection.
Prepared disks go only for the filesystem that holds them. An ended session's
sandbox goes with its end ([How a session ends](#how-a-session-ends)), and a
checkout it keeps holds work its branch lacks, which no cleanup deletes. When free space drops below the growth line plus 4 GiB, Cloudfield
first removes every [spare session](enhanced-sessions.md#spare-sessions),
then frees the same prepared disks without waiting for the 5 minutes. Next
come the ends that wait to go on, such as those of the sandboxes an earlier
release kept
([Upgrading to sandboxes removed at a session's end](install.md#upgrading-to-sandboxes-removed-at-a-sessions-end)):
each saves its session's work before it removes the sandbox, and while free
space stays below that line each starts the next as it finishes, one at a
time. Once no such end can run, because none is left or each one left backs
off after a refused boot or a failed sandbox removal, Cloudfield removes
every cache nobody uses, whatever its age or size, and the unused images
and leftover scratch directories above. Two still wait: a scratch
directory no session or terminal owns goes once it has not changed for an
hour, and a member's newest session VM cache once no VM has used it for 7
days
([Environments](environments.md#sessions-in-virtual-machines)). Still
short, it frees what open sessions and members would lose, in this order,
until it is back above:

1. The saved memory of sleeping session VMs, of the member using the most
   disk first and each member's longest asleep first
   ([Sessions in VMs](#sessions-in-vms)). A member's use is what the disk
   guard last measured of the sandboxes of the sessions they launched,
   awake or asleep, with saved memory and without the prepared base of
   their checkout disks, and their Assistant's directory,
   `<data>/assistant/<member>`, as last measured with the server option
   `assistant-sandbox` on ([assistant.md](assistant.md#where-it-runs)).
   Disk cleanup deletes nothing in that directory. A session counts toward
   the member who launched it, also after a handoff. A member's use does
   not count their home, their environment terminal, cache pools, or [Docker inside
   sessions](environments.md#docker-inside-sessions) of a container
   session. The order between members does not apply to the
   stopped environments of step 2. A member using less than the average
   over the members with a measured sandbox or Assistant directory keeps
   the saved memory of their measured sandboxes here, and those sandboxes
   below, unless their Assistant's directory held too many files to
   measure in full. A sandbox the
   guard has not measured yet may go, after the measured ones of the
   members at or above the average. With no measure, as when the runtime
   measures no sandbox, any member's may go, the longest asleep first. The
   timeline notes `Deleted this
   sleeping session's saved memory because disk space was low: the
   processes it ran have stopped, and it starts again from its disk when it
   next wakes`. At that wake an Enhanced agent restores its conversation,
   and a Standard session's terminal boots the agent's resume command or a
   shell ([When the agent exits](terminal.md#when-the-agent-exits)).
   Sessions the memory guard saved while their agent worked keep theirs
   ([Recover from memory pressure](#recover-from-memory-pressure)).
2. Other members' stopped environments. Anything they installed and
   did not save with `cfd env save` is lost; their homes are kept.
3. With `session-runtime vm`, the environment containers the server stopped
   in Docker when it started with `vm` ([Sessions in virtual
   machines](environments.md#sessions-in-virtual-machines)), one member's at
   a time; one that is still running is kept. What the member installed in
   it and did not save is lost; it would have come back only with
   `session-runtime` set back to `docker`. The server logs `vm runtime:
   removed a terminal container a VM replaced` for each.

The image a removed environment or container was created from, unless it
is still the member's saved or previous image, goes in an image cleanup
that runs after steps 2 and 3 if either removed one and space is still
short, otherwise in the hourly one.

Still short after all of that, the pass marks one sleeping sandbox due for
release, whatever its clock: one of the member using the most disk, by
the order of step 1. Member totals use the disk guard's measure, of VMs
and, on a Docker host, of containers. Inside one member the pass measures
the sleeping VMs again and takes the largest first; containers, which
that measure leaves out, go the one asleep longest first. A sandbox that
is never released is skipped ([Idle release](#idle-release)). The release
saves the session's work and removes the sandbox on the next poll, ahead
of any idle release, and the session stays open; a sandbox that wakes
meanwhile loses the mark. While a marked sandbox still sleeps, a pass
marks no other, even while a wake under way holds it or another member
now uses more. Once it is gone the next pass marks the next one while
space stays short. This holds with `--run-release-after 0` too. No sandbox is marked
while a session the disk guard paused for filling the disk stays paused:
that pause, not another session's sandbox, answers its writes.

A save of a session VM's memory may take free space below the growth line,
and it starts this cleanup like any other fall below the growth line plus
4 GiB. So after the memory guard or idle sleeps have saved VMs into the save
band, the next pass deletes saved memory in the order of step 1 until
that line is free again, once the spares, the prepared disks,
the sandboxes of ends that can run and the unused caches, images and scratch
are gone. The band comes back that way, and not
as sleeping sessions wake: a woken VM keeps its memory file, which no
cleanup frees, until its session sleeps again, stops or starts from its
disks. While free space is below the growth line, the disk guard described
below also pauses session VMs whose disks grow.

If that is not enough, the launch is refused:

```text
scheduler: insufficient disk headroom: <filesystem> has <n> free bytes and <n> bytes booked by writes under way; a launch needs <n> bytes above the <n> kept free (the <n> reserve, <n> for saving session VM memory): <n> bytes short; disk cleanup found nothing more to free at <time>, and runs again when a session closes, sleeps, wakes or is deleted, or 5m0s after that
```

The end says what disk cleanup is doing: the above after a pass that freed
all it could, `disk cleanup is saving the work of a sleeping session and
removing its sandbox` after one that marked a sandbox for release, `disk
cleanup is running now` during one, and otherwise `disk cleanup runs again
within <poll interval>`. A launch never waits for a release. A launch that every filesystem
would hold but for what writes under way have booked ends `no disk space has
to be freed for it now: writes under way have booked the room, and what they
write may still leave too little free once they end` instead. It says nothing of memory, which is checked after disk. A
filesystem that lacks room is named ahead of one that only bookings hold.
Any other write the ledger
refuses reports the same figures with its own name in place of `a launch`.

A pass that ran that whole order and left the filesystem below found
nothing more to free. Cloudfield does not run it again until what it reads
of the sessions changes or 5 minutes pass: a session or an environment
terminal starts or is removed, a session closes or is resumed, or is saved
to disk or woken from it, or a new measure moves a member above or below
the average use and so changes what step 1 or the release may take.
Launches and wakes refused meanwhile wait for a pass under way and share its
result instead of each running their own. A pass that ran that whole order
and left saved memory or a sandbox alone because its member uses less than
the average logs
`scheduler: disk reclaim: disk cleanup left the sandboxes of members below
the average use alone heaviest_member=<member-id>
heaviest_use_bytes=<n>`.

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
VM, so root in it cannot write either. Below the growth line plus 4 GiB,
each check first runs the cleanup above as far as the ends that can run,
which nobody loses by: spares, unused images, caches and scratch, prepared
disks and those ends. That goes before any session is paused; the check
deletes no saved memory and marks no sandbox for release. Measuring against the point it fell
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
space back to the host. Whatever the free space, each sandbox is also held
to a size of its own ([Disk limit per session](#disk-limit-per-session)).

A session's home lives on the server rather than on a VM disk, so the guard
does not count it. Instead, while the Cloudfield data filesystem is below the
reserve, no VM takes new space in its home, or in any other server file it
reaches through the file service: appending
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
working below the reserve. **Resume** of an ended session needs the
growth line free, as a launch does, since it builds a new sandbox. Waking a
sleeping session creates no session disk, so it needs only 1 GiB free above
what is booked by writes under way, not the reserve. With less it is refused with the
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
needs, and the home serves the program; the helper disk, built once for each server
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
3. Discard checkouts Cloudfield keeps for work their branches lack, once you
   no longer need that work: **Discard…** on the session, or `cfd discard
   <session-id>` ([A kept checkout](#a-kept-checkout)).
4. Retry the launch.

| What grows | What frees it |
| --- | --- |
| `checkouts/` | The session's end, once each branch holds its checkout's work; Discard; deleting the session. |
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

- With `carry-git-work` and `durable-commits` on together, a VM server
  keeps another 1 GiB available for a [rescue VM](#a-kept-checkout).
  This does not raise the threshold for freezing session VMs.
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
before it have yet to take, so it saves only what is still missing. A start
that arrives during a save leaves room for the one that asked for the save.
The server waits at most 30 seconds for any one save. A slower save
continues in the background. The server checks memory again immediately,
so it may refuse the launch or wake until the save finishes. It never
saves a VM whose agent is working. It saves none when all idle VMs together hold too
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

1. the still running VM of a session recorded asleep, such as one a
   restart took up frozen, the longest asleep first;
2. an open session whose agent is idle, the longest idle first;
3. when none is idle, the session holding the most host memory, even while
   its agent works. A VM's host memory is what its unit holds, guest page
   cache included.

Ahead of all of them it saves a VM the brake has kept frozen for 30 seconds
or more while it holds a lock on a home file, the longest frozen first.

While less than twice the floor is free it saves one VM each check; above
that, one more each time a stall lasts 30 seconds again, and never one
whose agent works: such a stall may come from outside the VMs. A VM it
saves while less than twice the floor is free is frozen first and saved as
it stands, without
the sync and the wait for dropped page cache an idle sleep makes, which would let its guest run and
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
session's memory limit and never the helper.

To recover, close or kill sessions: a session's end frees its memory once
it has saved its work ([How a session ends](#how-a-session-ends)). An idle
Enhanced Claude Code session frees its memory on its own after
`--run-sleep-after` ([Idle sleep](#idle-sleep)), and so does any idle session
in a VM. Running work in a container is never stopped to make room.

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

## A session paused by the operator

On an [operator-managed server](install.md#operator-managed-servers) the
operator can pause one session. It shows as paused with
`Paused by the operator: <reason>`, and no message, watch or schedule
wakes it. Mail sent to it is kept. Your other sessions keep running.

A session that shows `Paused by the operator: <reason>. Resume the
session to continue.` is yours to resume with `cfd resume <session>`.
Otherwise `cfd resume <session>` answers one of two lines:

- `Paused by the operator: <reason>. An admin can resume it.` - A member
  with the admin or super admin role runs `cfd resume <session>`.
- `Paused by the operator: <reason>. Only the operator can resume it.` -
  Ask the operator. Nobody on the server can resume it.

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
dump; it stops the server. With `assistant-access` on, a super admin's assistant
reads the newest lines of the running server's log, redacted, without the
journal ([assistant.md](assistant.md#what-it-reads)).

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
| `scheduler: background work` | What the scheduler started on its own: the supervision of each session and terminal, sleeps under way, spare sessions being made or removed, account moves, the start of an Enhanced session's agent, the restart of a killed one, and each session's end under way, which the next start takes up again ([How a session ends](#how-a-session-ends)) | 1 minute for an agent that is starting or restarting |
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
not in it. The dashboard refreshes the mirror of the **New session** page's
workspace, not of its extra repositories, when the page opens and at most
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
same step is **Workspace settings → Repository → Review commit → Use this
commit**. If the commit changed, click **Check status** and review the latest
commit before accepting it. If the fetch failed, choose **Finish setup → Retry
fetch** instead of reconnecting the repository.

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
VMs      3 awake, 0 frozen by the memory brake, 2 asleep in memory, 4 asleep on disk, 0 asleep with nothing kept; 0 of closed sessions still in memory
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
still being saved; the last figure counted the VMs of closed sessions, which
a session's end now removes, so it reads 0. A wake the server tried by itself is marked on the
last refused wake. The refusal is admission's text. Under the counters it
prints the share of the memory in use at memory and stall refusals that
session VMs idle for over an hour held, and the mean and longest wait of the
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
| `refusal` | Admission refused a start for memory or disk | `launch`, `launch-retry` (the server trying a waiting launch or subsession again), `wake`, `wake-auto` (a wake nobody asked for, such as the memory guard waking a VM it saved while it worked), `boot` (a stopped VM booted to commit its work), `start` (any other container or VM: a member's environment terminal, an agent sign-in, the assistant's container, a browser, an agent update, a move to another account) | `memory`, `stall`, `disk`, `unknown` (a measurement failed or timed out behind other admissions) |
| `wait` | A launch or a subsession the server had no room for began to wait, once for each | `launch`, `subsession` | |
| `wait-end` | One that waited stopped waiting | `launch`, `subsession` | `started`, `refused`, `cancelled`, `expired` (a launch only) |
| `pass` | A launch was admitted while launches waited for room | `launch` | |
| `freeze` | The memory brake froze at least one session VM, once each time it engages | | |
| `freeze` | A session VM's brake freeze ended, thawed or saved; `waited_seconds` is how long it was frozen, to the nearest second, and for one that ended in a save until the save was done | `thawed` | |
| `save` | The memory guard, or an admission short of memory, saved a session VM to disk | `idle`, `working`. `working` is the agent's state when the guard listed the VMs it could save: a VM whose agent was idle then but whose guest was busy, or that was frozen, wakes as a working one yet counts `idle` | |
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
- `idle_hour_bytes`: what session VMs idle for over an hour held then. It covers session VMs the memory guard may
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
waits: it stays asleep with the refusal shown, unless the server bounds
its [awake sessions](environments.md#awake-sessions), where a wake from
disk keeps its place. Nor does a launch the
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
- **Order.** Oldest first, unless the server bounds its
  [awake sessions](environments.md#awake-sessions): then a free awake
  session goes to the member with the fewest awake, in one order with
  subsessions and wakes. Every launch needs the same room, so the oldest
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
  hours (`start_wait_seconds` in
  [Awake sessions](environments.md#awake-sessions) changes that) and ends `expired` with the last refusal; or a check refuses it; or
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
- **Limits.** One member may have 8 launches waiting
  (`max_waiting_starts` changes that), and 200 that waited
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
none of the steps from `image_ms` to `helper_boot_ms`, but for
`guest_setup_ms` when it has a setup script, and a wake that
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
| `helper_disk_ms` | VM: the helper disk: hashing a server binary not seen before, and building its disk when it has none. |
| `network_ms` | VM: the host side of the VM network and its firewall. |
| `unit_ms` | VM: `systemd-run` of the VM's unit. |
| `hypervisor_ms` | VM: from the unit's start until Cloud Hypervisor made its API socket. Absent when the socket was there before `systemd-run` returned; `unit_ms` holds it then. |
| `guest_boot_ms` | VM: the guest kernel's boot and the helper's mounts, until the helper answers. |
| `guest_setup_ms` | VM: the session user's account and the checkout's git setup in the guest. In a Docker container with a setup script: creating and starting the container, up to the script. |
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
`helper_boot_ms` and are what the VM's helper timed in the guest as it booted, each on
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

The agent start and wake lines show how much CPU the VM used and how
long it waited for a CPU. When Cloudfield builds a new sandbox for an
existing session, look for the same fields on `scheduler: sandbox build
steps`. The VM counters there start just before the runtime starts the VM.

`host_cpu_some_avg10` is the share of the last 10 seconds in which a task on
the host waited for a CPU (`/proc/pressure/cpu`), and `running_vms` the VMs
running then, frozen ones not counted. `vm_cpu_ms` is the CPU time the
session's VM used,
and `vm_cpu_wait_ms` the time it waited for a CPU, from its unit's `cpu.stat`
and `cpu.pressure`, over that operation. A figure that cannot be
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
| `base_install` | VM | What storing the objects took after the pack ended (`Install`). |
| `base_guest` | VM | The whole `Switch` call. The VM times its parts; a VM whose helper is older than the fields sends none. |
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

## Why a session stopped

Open **Session details** and look for **Last interruption**, or run:

```sh
cfd sessions <session-id>
cfd logs <session-id>
```

The first shows the latest interruption even after the agent reconnects.
The second shows the conversation or terminal output, including the original
error. The timeline records each interruption. `peer disconnected before
response` says the connection broke, not which process stopped.

- **Agent killed** names the signal when the agent's supervisor saw it.
  Signal 9 alone does not mean the session ran out of memory. A VM kernel
  line naming the agent's process is stronger evidence: `Memory cgroup out
  of memory: Killed process ...` names a kill at a group limit; `Out of
  memory: Killed process ...` names a kill in the whole guest. Either can
  leave the sandbox running.
- **Sandbox stopped** reports the guest's panic or reset, or Cloud
  Hypervisor's exit code or signal, when available. A host memory kill
  affects the VM, not just the process inside it. Docker reports an exit
  code and can also report `OOMKilled=true`. Without that evidence,
  exit code 137 alone does not establish a memory kill.
- **Cause unknown** means Cloudfield could not establish why the process
  stopped. Check the server's kernel log for a host memory kill
  ([Recover from memory pressure](#recover-from-memory-pressure)).

The session owner can read the [saved VM console](terminal.md#saved-vm-console)
when available, even after **Resume**. A new sandbox does not bring back
commands that were running. Check the checkout before repeating them.

### A VM that dies

A Standard or Enhanced session in a VM is not ended when that VM dies under
it: the guest kernel panics or restarts, or the host kills the VM. Its disks,
checkout and files are kept. The processes, terminals and background tasks
are gone, and so may be the last seconds of file writes. The session:

1. falls asleep on its disks, and its timeline notes `This session's VM
   stopped while the session ran: <cause>.`;
2. gets one message in its agent's inbox with the cause, which asks the agent
   to check the files before it repeats a command;
3. wakes for that message as for any mail, once the host has room, and
   restores its conversation as after any start from disk
   ([Sessions in VMs](#sessions-in-vms)). Cloudfield repeats no command and
   no prompt. It sends the session's task only when the VM died before an
   Enhanced agent got it.

A session whose agent had already reported success or failure gets no message:
it sleeps until its next use.

A VM that dies again within an hour, or that this start leaves dead, ends the
session as `failed` with **Sandbox stopped** and the cause, and its work is
committed and published as at any end. So does the first death of a Background
session, a paused session, a [protected](teams.md#roles) session, one with
subsessions in its VM, one on a server with
[scoped sessions](scoped-sessions.md), one whose message could not be stored,
as with `--conflict-coordination=false`, and a session whose VM died while no
server ran.

## Enhanced sessions

An [Enhanced session](enhanced-sessions.md) talks to its agent through a separate
process in the session sandbox. When that process fails, the container and its
login shell stay up.

| Failure | What you see | What you do |
| --- | --- | --- |
| The session cannot start, for example because the agent is not signed in | **Disconnected**, `enhanced session failed: <error>`. Messages are refused with `scheduler: the Enhanced agent is not running: <error>`. | Fix the cause, then press **Retry Enhanced** in the Chat view. A session whose first start failed then starts with the task it was launched with. |
| The agent's process exits | The turn in flight shows **Turn interrupted**; **Disconnected**, `enhanced session ended: the agent's ACP server exited with code <n>`, with `; stderr: <tail>` when it printed any. | **Retry Enhanced**. |
| A signal kills the agent while its sandbox runs | **Turn interrupted**, then **Agent killed** with the signal and any [memory evidence](#why-a-session-stopped). Cloudfield restarts the agent and restores the conversation. A second kill within 5 minutes or too little free memory on the host leaves it **Disconnected** with the reason. A restart that cannot restore the conversation shows **Conversation not restored**. | Check what ran before sending the interrupted message again. After a second kill, find what kills the agent, then **Retry Enhanced**. When the host was short of memory, free memory first. If the restore failed, [retry or start a new conversation](enhanced-sessions.md#a-conversation-not-restored). |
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
| `Usage limit reached on <owner>'s account; no fallback has usage left` | Every other account was read as exhausted or was already used by this session: the launcher's own, or a shared one whose login the server confirmed in the session's sandbox. A login set to [spend usage credits](agents.md#spend-usage-credits-at-the-plan-limit) counts as exhausted for 30 minutes after its owner's session ran out there, and one with a [usage limit](agents.md#use-only-part-of-a-plan) from that percent on. Wait for the limit to reset, or ask a teammate to share theirs. |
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
| `Usage limit reached on Ada (work)'s account; <why>; logins tried: Ada, Ada (work); the first is usable again at <time>` | No other login or account the session may use could take it; `<why>` says why, and the others may have been unable to serve rather than spent. `logins tried` lists the logins the session left because they ran out. `<time>` is the earliest of each listed login's latest reset among its windows at 95% or more, or its five-hour and seven-day ones at the login's lower [usage limit](agents.md#use-only-part-of-a-plan), in UTC, or `unknown` when a listed login's read shows no such window or no reset. Wait until then, or add a login. |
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
  session with `cfd kill <session-id>`, which commits its work, stops its
  processes and removes its sandbox; **Resume** starts a new sandbox on its
  branch. For another member's session these
  commands can be refused with
  `cloudfield: rpc error -32001: run.<method>: permission denied: ...`: ask
  that member.
- A session that reads ending holds the lock until its end removes its
  sandbox ([How a session ends](#how-a-session-ends)).
- `unknown holder` is a lock the server cannot name: another member's
  Environment terminal, a session not related to you, a process outside every
  session, a `flock` whose taker has exited, an OFD lock a container session
  holds, or a lock the server could not read within its limits. Only its
  kind, mode and range are shown.
- A session in a virtual machine, and the Environment terminal on a server
  whose sessions run in VMs, hold their locks only inside the VM: the command
  lists none of them, and they do not block your other sessions.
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
from the old content to the new and is never empty. That covers a rewrite that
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
come back short.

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
[Sessions in VMs](#sessions-in-vms). A sleep keeps the sandbox; after
`--run-release-after` (48 hours) without use the sandbox goes too
([Idle release](#idle-release)).

Activity is any of these within the window: a turn, queued prompt, open
permission request or question; agent output or a file change in the
checkout; output or typing in the session's terminal or a shell tab; a
`cfd ssh` process or port forward still open; a Browser view action such as
navigating or clicking (an open Browser view's own polling does not count); a
member typing in the composer while another member watches the session.
An unsent draft sitting in the box does not keep the session awake.
A session that waits for you after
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
&lt;time&gt;, processes stopped**, with **Resume** at its end. Selecting the
row unfolds what the sleep kept and what it stopped. A session VM saved to
disk reads **Asleep since &lt;time&gt;** alone, because its processes are
saved. While the session wakes, the row reads **Waking…**.

The session wakes when you start typing a message in the Chat view's
composer or send one, change its model, mail reaches it, you type in its
terminal, open a shell tab, use its Browser view,
start `cfd ssh` or a port forward to it, run `cfd resume <session-id>`,
or choose **Resume** on that row. Opening the session or its Browser view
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
every 30 seconds, and the memory guard's wake of a VM it saved. A wake you ask for is always tried at
once: a message, **Resume**, `cfd resume`, `cfd ssh`, a terminal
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
running turn, queued input or open request keeps the session awake, and so
does a command in a Cloudfield terminal whose exit the agent
[waits on](watches.md#session-waits).

The Browser view's companion is removed when the session falls asleep; it
shares the session container's network, which the stop ends. Its open pages,
cookies and sign-ins, held only in its memory, are gone. The first Browser
use after the wake starts a new companion.

Do not run `docker container prune` or `docker system prune` on the server:
they delete the stopped containers of sleeping sessions. A sleeping session
whose container was deleted gets a new sandbox on its next use, built as a
resume builds one ([A new sandbox](#a-new-sandbox)): what ran in the old
container and what it held outside the checkout are gone.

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
   With `--scoped-sessions` no VM is saved at this step: it is stopped
   with its disks kept ([Scoped sessions](scoped-sessions.md#what-happens-to-a-sleeping-session)).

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
- With the server option `sleep-waiting-sessions` on
  (`sudo cfd-server config set sleep-waiting-sessions true`, then restart
  the server), two kinds of session that only wait fall asleep after
  `--run-sleep-after` too.
  - An Enhanced session that is **Disconnected**, its agent having
    exited or its conversation not restored, sleeps once the check of its
    CPU use answers; a check that fails keeps it awake. It is saved to
    disk after `--vm-unload-after` like any sleeping VM, at once when that
    is `0`. Waking it starts its agent again, which is what **Resume** and
    **Retry Enhanced** do. **Retry** and **Start a new conversation** wake
    it and open only the conversation you chose; neither needs **Resume**
    first, also after a server restart.
  - An Enhanced session whose agent waits for your answer to a permission
    request or a question is paused in memory with the request, unless
    another tool call of the turn still runs. It is not saved to disk
    after `--vm-unload-after`, and mail does not wake it. Your answer
    wakes it first and reaches the agent once; an answer whose wake fails
    gets the wake's error and leaves the request open. A session asleep
    this way stays so through a server restart, and when the option is
    turned off or `--vm-unload-after` changes, until its answer. When the
    host is short of memory, such a VM is the last one saved, and an
    operator who [pauses compute](install.md#operator-managed-servers)
    saves it too: the request stays on the session's page with its
    choices, and your answer wakes the session from disk.
  - A `sudo` request, a request in a Standard session's terminal and a
    session in a container keep the session awake as before. So does a
    request on a server with `--vm-unload-after 0`, which saves each VM as
    it falls asleep.
- Closing or killing a sleeping session does not wake its agent: the end
  boots the VM without it to commit its work, then removes the VM
  ([How a session ends](#how-a-session-ends)).

A sleeping VM keeps everything: its processes, including dev servers,
nested Docker containers such as a `docker compose` stack and the Browser
tab's browser; its terminals and shell tabs, which reconnect on the wake;
the agent process and its conversation; its disks. Connections to outside
the session, such as a database client's or a port forward's, can end while
it sleeps, and the programs holding them see them fail after the wake, as
after a network outage. The VM's clock is set right on the wake.

A VM whose guest can start no program, where the agent and `cfd ssh`
fail with `no such file or directory`, fails the sleep's check of its CPU
use with exit 127. The check runs on an Enhanced session whose agent could
not start too, which otherwise stays awake. Once the session is idle, the
server logs
`scheduler: keep a session awake whose work could not be read` at each
poll and keeps the VM awake for 10 minutes from the first such failure;
any other answer to that check, the sleep's or the memory guard's, or a
server restart, starts the 10 minutes again. Then it
stops the VM instead of saving it: its disks, checkout and files are kept,
and the processes it ran stop. The session goes to its owner's **Needs
you**, with a push, reading `VM stopped: Cloudfield could not start a
program in it since <time>. Its disks are kept; a message or Resume starts
it again from its disk.` The timeline notes `Stopped this session's VM:
since <time>, Cloudfield could not start a program in it.`, what is kept,
and the last error. A message, mail or **Resume** (`cfd resume
<session-id>`) starts the VM again from its disk, as after a failed
restore, and the stop's reason is cleared. If the agent's last report
before the stop was `needs-input` and no message has answered it since,
the session shows that question again. A subsession's parent is told
once, a minute after the stop, who can start it, and does not wait on it
until it starts again.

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
Chat view, show **Asleep since** with **Resume** while it sleeps.
Selecting the row says whether the session is kept in memory or saved to
disk; the session's details read **Kept in memory while asleep** or **Saved to
disk while asleep**, and `cfd sessions <session-id>` says the same on
its `asleep` line.

A wake maps the saved memory and reads none of it before the VM runs: the
guest reads each page from its memory file when it first uses it. On a hosted test runner, a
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
the session starts again from its disk and processes that were running
end. An Enhanced agent restores the conversation, or it waits for you when
the agent refuses
([A conversation not restored](enhanced-sessions.md#a-conversation-not-restored)),
and the Chat view gives the restore's error. A Standard session's terminal
boots the agent's resume command or a shell
([When the agent exits](terminal.md#when-the-agent-exits)). A sleeping
VM with no saved memory left starts from its disk the same way. A VM a failed save left running is taken up as it is
on the next wake.

The saved state is kept until the woken guest answers. A guest that
restarts or stops before that fails the restore at once, with the last
lines of the VM's console, such as a kernel panic, in the error. For a
guest that restarted, the server log also gets the warning `vm runtime: the
guest restarted instead of answering` with the first 100 lines its console
printed after the wake in `console_start`, which say what died before the
panic. The session then starts from its disk, as for any failed restore
above. Every wake that starts a session from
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
memory and reads none of it.

A saved VM takes about as much disk as the memory its processes use, after
the guest drops its page cache: 137 MiB for an idle test VM of 2 GiB whose
page cache held 1400 MiB. A save waits up to 40 seconds for the host to get
that cache back first,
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

## Idle release

**Developer nightly.** For v0.10.0 see [Relaunch](#relaunching-a-closed-session).

An open Standard or Enhanced session that nobody uses for
`--run-release-after` (default `48h`) gives up its sandbox. Cloudfield saves
its work as an end does and removes the container or VM, and the session
stays open where it was: same status, place under **Needs you**, transcript,
mail and queued messages. The next message, mail or **Resume** starts a new
sandbox on its branch ([A new sandbox](#a-new-sandbox)). `--run-release-after
0` turns the clock off; disk pressure can still release a sleeping sandbox
([Recover from disk pressure](#recover-from-disk-pressure)).

**What counts as use.** Each of these moves the session's last use, which
the server writes to the database at most once a poll and at shutdown, so it
survives a restart:

- a member's message, input in the session's terminal or a shell tab, a
  write through Files, a pull request action that changes something, a
  change of mode or account, **Resume**, a member's action in the
  Browser view, and a browser or captures card of theirs the Assistant
  runs once they approve it, a close, keep or delete included;
- bytes either way on a port forward, a sync or a `cfd ssh` connection,
  `scp` and editors included, counted at most once a minute per connection.
  When [release after an agent finishes](#release-after-an-agent-finishes)
  is enabled, a port forward's bytes count only as work. The 48-hour
  timer can expire while the forward is active.
- the agent's work as the session knows it: a turn, from its start to its
  end, whoever started it, so mail counts through the turn it starts;
  queued prompts, background work the agent waits for, a working subagent,
  compaction and a wakeup the agent set;
- the start of a new sandbox, which gets its full time from its start.

Not use: opening or reading a page, what the Assistant reads to make a
card you have not approved, an attach with no input, a connection
that carries nothing, mail or a notice arriving, a pause, a usage limit, a
question nobody answered, terminal output and file changes, and the
server's own work, such as a sleep, a save or wake by the memory guard, or
a restart taking the session up.

A Standard agent's work is known only through its
[status reporting](harnesses.md#status-reporting). Copilot, Gemini, Cursor
and Antigravity have none, nor has an agent you start by hand in a
terminal, nor any agent on a server started with
`--conflict-coordination=false`. Such an agent that works for 48 hours with
nobody typing is released mid-work: its processes stop and what it wrote is
committed. Type in its terminal to keep it, or keep status reporting on.

**Never released**, whatever the clock says: a turn in flight, unless it
waits only on a person's answer; queued prompts; background work the agent
waits for, a working subagent, compaction or a wakeup it set; a session VM
the memory guard saved while its agent worked; a start, wake, sleep, mode
or account change, or end under way; an operation such as a Files write in
flight; a Background session; a
[spare session](enhanced-sessions.md#spare-sessions). Released like any
other: a session that waits only on a person's answer, a paused one, one
stopped by a usage limit, one held only by an open connection that carries
nothing, a Standard session whose agent is not running, and a subsession
that reported its result.

**What a release does**, as one job under the session's lock:

1. Writes down the release, so a restart goes on from the step it reached.
2. Withdraws the requests that wait on a person: an Enhanced session's
   permission cards and questions, a prompt a Standard agent's hooks
   reported in its terminal, and `sudo` approvals. The first text one of
   them has, or `a request for permission` when none has any, becomes the
   session's reason `needs input: <text>`, so the session stays under
   **Needs you** with what was asked. An Enhanced session's Chat view shows
   `The sandbox was released, so this request was withdrawn: <text>. A
   message or Resume starts a new sandbox.`, and the next sandbox's line
   tells the agent the request was withdrawn unanswered. Questions sent with
   `cloudfield-internal ask` stay open; their answer arrives as mail.
3. Stops the agent and saves the work as an end does
   ([How a session ends](#how-a-session-ends)): it commits what changed as
   `wip: <task>`, publishes each branch, checks for work a commit cannot
   carry, removes the sandbox, and deletes each checkout whose branch holds
   all its work ([A kept checkout](#a-kept-checkout)). Cloudfield can commit
   a verified saved tree without booting a sleeping VM. Otherwise it boots
   the VM without its agent for the commit. Before it deletes a checkout it
   captures an evidence packet of it, which stays the session's evidence if
   the session is closed before it has a sandbox again: that close has no
   checkout left to capture. If the workspace refuses the saved tree,
   the server keeps a [parked checkout](#a-parked-checkout) for each
   repository and skips the evidence packet for that release.
4. Notes on the timeline why, where the work is, and how to go on:
   `Released this session's sandbox: nobody had used the session since
   <time>. The session stays open, and its work is on branch <branch>;
   files git ignores, installed packages and running processes went with
   the sandbox. A message or Resume starts a new sandbox.` After **Free
   sandbox** the first sentence is `Released this session's sandbox on
   request.`, and after disk cleanup `Released this session's sandbox: disk
   space was low.` For a saved tree or parked checkout, the second sentence
   is simply `The session stays open.` A kept checkout reads `The session
   stays open, and keeps its checkout, which holds work branch <branch>
   lacks.` The note adds `Its
   open connections were closed.` and `The request "<text>" was withdrawn,
   and the session waits for a person with its text.` when they apply.

Open connections end with the sandbox. Each `cfd ssh` session prints
`cloudfield: the sandbox of session <session-id> was released, which closed
this connection; cloudfield resume <session-id> starts a new one`; a port
forward or a sync just closes, and the timeline note says so. A port forward
opened on a session with no sandbox is refused with `scheduler: invalid
session state transition: the session has no sandbox; resume it first`, and
a sync of a session VM is refused too: neither starts a sandbox, so a client
that reconnects on its own does not bring it back. Opening the
Terminal view on a session with no sandbox starts none: it replays the
agent terminal's recorded output, and a key typed there starts one, unless
the session is paused. `cfd attach` starts a new sandbox and waits for it.

Kept: the session and its status, its transcript and Changes, mail and
queued messages, the branch, a kept checkout, the agent's conversation
files in the member's home and on the session's state disk, and a pause.
Lost, as at an end: running processes, `/tmp`, files git ignores (`.env`,
`node_modules`, build output), installed packages, the cache disk and saved
memory. The setup script runs again in the new sandbox.

A paused session stays paused: mail never starts it, and only **Resume**
un-pauses it and starts a sandbox. A Standard session whose agent was not
running keeps **Agent not running**
([When the agent exits](terminal.md#when-the-agent-exits)). An Enhanced
session's **Conversation not restored** is cleared, and the new sandbox
restores the conversation again.

While the release runs, the session's sandbox reads `releasing` with the
steps of an end (`Saving work`, `Removing the sandbox`), and the session's
page reads **Freeing the sandbox. Saving work.**, then **No sandbox since
&lt;time&gt;**. `cfd sessions` shows `releasing` in its `SANDBOX` column,
and `cfd sessions <session-id>` prints `sandbox  releasing: <step>`, and
while the release waits after a failed boot or sandbox removal,
`release failed  <error>` and `tries again  from <time>`. When Docker did
not answer, `<error>` is `the server could not reach Docker (the server log
has the full error); the server's operator can check Docker with: sudo
systemctl status docker.` A **Resume** (`run.resume`) or `run.wake` meanwhile is
answered at once with the session, still `releasing`, and `cfd resume`
prints `its sandbox is being released, and a new one starts once that is
done; a message sent now is delivered once it is up`. A message meanwhile
waits as **Waits for the sandbox**. Each starts the new sandbox once the
release is done, and the message reaches the agent there. A call that
cannot wait for a sandbox, such as a Files write or a session option, is
refused with `the session's sandbox is being released, and a new one starts
once that is done; try again when it is up`, and `cfd attach` with
`scheduler: invalid session state transition: the session's sandbox is
being released: Cloudfield is saving its work and removing the sandbox, and
the session stays open; a new sandbox starts once that is done`; both start
the new sandbox too. A close or kill meanwhile ends the session once the
release has saved the work. Pause, a mode switch and an account move are
refused until it is done.

Releases go one at a time, at most one per poll (30 seconds by default),
the session unused longest first, and none at a poll where a scheduled
server update applies ([Automatic updates](install.md#automatic-updates)).
A close or kill a person asks for goes first. An end due for another try
goes before idle releases. While it waits for that time, other sessions
can release their sandboxes.

### Free a sandbox now

**Free sandbox** in a session's **More** menu, or `cfd free <session-id>`,
releases an open session's sandbox at once, without waiting for the clock.
It needs the permission to kill the session, and the dashboard confirms
first, naming what is lost. It is refused for what the clock never
releases, with `a sandbox is not released during <what holds it>`.

```text
$ cfd free run-d6ay38tj8j
session run-d6ay38tj8j freeing its sandbox: Saving work; the server finishes it, and cloudfield sessions run-d6ay38tj8j shows the outcome
```

Once the sandbox is gone it prints the session's status and
`it has no sandbox; a message or cloudfield resume <session-id> starts a new
one`, or for a paused session `it is paused and has no sandbox; cloudfield
resume <session-id> un-pauses it and starts a new one`. On an ended session
it starts or joins the session's end, as `run.release` does
([local-gateway.md](local-gateway.md#post-apiv1method)).

## Release after an agent finishes

Off unless `--finished-release-after` or `--helper-release-after` is set.
With `--finished-release-after 1h`, the server releases a sleeping sandbox
one hour after the latest of the agent's finished report, the session's
last use and the last work in its sandbox. The session stays open as it
does after [Idle release](#idle-release).

With `--helper-release-after 15m`, an attached [subsession](teams.md#subsessions)
in its own sandbox gets 15 minutes from when its parent's agent received
the report, or from later use or work. A failure report counts too. Until
delivery, the server uses `--finished-release-after` from the report.
A new message to the subsession cancels this timer until it reports again.

Bytes on a forwarded port and a busy session VM count as work. The server
counts a VM as busy when it asks for more than half a CPU over the last
minute or the reading is unavailable. With either timer set, bytes on a
forwarded port no longer count as use for `--run-release-after`.

A sandbox is released only when all of these hold at one check:

| # | Condition |
| -- | -- |
| F1 | The session is open, not a Background or spare session, not paused by a person, and its activity is `finished`. For an attached subsession, a failure report also qualifies. |
| F2 | The time has passed. The server stores it in the session's record, so a restart does not move it. |
| F3 | The sandbox sleeps, and no turn, queued prompt, background work, request waiting on a person or operation is in flight. |
| F4 | The agent can reopen its recorded conversation. A Standard session needs a resume command. Isolated sessions keep their sandboxes. |
| F5 | The server proved, after the commit and publish, that the work in the sandbox is saved. |
| F6 | A new sandbox can start: the last wake did not fail, the server did not pause the session while it was low on disk, and a start refused for room waits and is retried. |

If a check fails or cannot run, the server keeps the sandbox. For F5,
enable both `carry-git-work` and `durable-commits` on a local VM server.
The server keeps a sandbox on another machine because it cannot verify the work there.
For F6, set a limit on awake sessions or a CPU floor so a request that
has to wait for capacity stays in the queue across a restart.

If the server cannot verify a checkout after publication, it tries to
save a full image of each checkout disk before release. If any save
fails, it keeps the source disks and retries. If an older server made a
checkout disk without recording its base, the server keeps the sandbox
and checks again an hour later.

On resume, the server restores missing disks and leaves existing disks
in place. If a start fails, the next attempt reuses disks already restored.
If a missing disk needs a saved image, enable both `carry-git-work` and
`durable-commits` before resuming. For a failed restore, check the server
log for `scheduler: restore parked checkouts`.

A later release that verifies and removes the checkout prevents its old
image from being restored. Once the server verifies the new Git work,
it drops the readable images that work replaces.
Keep the [recovery files](install.md#what-lives-in-the-data-directory)
with the server database.

When a release is cancelled, a VM loaded from saved memory stays paused until
`--vm-unload-after` saves it again. An operator hold keeps it in memory.
If the server started the VM from disk for the check, it stops the VM.
The next message starts it from disk.

The server log is the record. `scheduler: timed release due` names the
session, the rule and the time. `scheduler: timed release held` adds the
condition that failed, once each time it changes.
`scheduler: timed release done` marks a release, and
`scheduler: timed release off` a time that no longer applies: the session
is no longer finished, or something else ended or released it.

Find releases and disk limit notices in the server log with `journalctl`.

```sh
sudo journalctl -u aether-server | grep -E 'scheduler: ((timed|sandbox) release done|disk limit action)'
```

A timed release gives its `rule`. Other releases give their `cause` as
`requested`, `idle` or `low_disk` (the host needs space). The disk guard
logs `action=notice` when it warns a session at 80% of its limit and
`action=full` when the session reached it, and `action=pause` when it
paused one far past it.

Each release line gives the session ID in `run` and the time the successful
attempt took in `duration_ms`. `kept=true` means the checkout stayed on
the server, including as parked images, or its removal could not be
confirmed.

Use `scripts/release-proof.sh` to check the timed release record.

```sh
journalctl -u aether-server --since -7d | sh scripts/release-proof.sh
```

For an archived log, pass `--now` with its capture time in Unix seconds.
The script otherwise uses the current time.
It exits 1 and names each sandbox that was released more than 5 minutes
after its time (`--grace` seconds), released before it, or due with no
release and no hold logged.

## Disk limit per session

**Developer nightly.** For low disk space on v0.10.0, see
[Recover from disk pressure](https://github.com/3xDevOps/cloudfield/blob/v0.10.0/docs/failure-handling.md#recover-from-disk-pressure).

Cloudfield holds what a session's sandbox takes of the server's disk, as
counted below, to `--run-disk` (default 32 GiB). In a session's virtual
machine (VM), a write past the limit fails with `No space left on device`
until files are deleted. Nothing is stopped, frozen, committed or removed:
the session, its turn and its sandbox keep running, interactive and
Background sessions alike. The limit is held by the session's own guest,
so root in the VM can ignore it; a sandbox that does and keeps growing far
past it is paused ([who can get past it](#who-can-get-past-the-limit)). A
session in a container is only warned and has no disk bound at all:
nothing stops it filling the server's disk, so do not run untrusted work
in one. A negative `--run-disk` sets no limit; sandboxes are still measured and
their sizes shown. Sizes and limits read in GB of 2^30 bytes with one
decimal, such as `33.1 GB of 32.0 GB`.

**What counts**, by the blocks each holds on the server. In a VM: the root
disk, the data disk (`/tmp`, nested Docker, an Isolated home's writes, the
swap file), the cache disk, the state disk and each checkout disk. Not
counted: a VM's saved memory, kept while it sleeps and while a VM woken
from it runs, shown as a part, which the session cannot delete, so saving
it never stops a VM for the limit; the
image a root disk starts from; the prepared disk a checkout
disk was cut from, shown as `checkout base` while no other session uses it
and it is not kept for the next launch; the member caches a cache disk
starts from; and the home, which lives on the server. In a container: its
writable layer, as Docker sizes it, its `/tmp` (a directory under the
server's data directory) and its checkout directories. Not counted in a
container: what Docker run inside the session stores, its images,
containers, volumes and build cache, so such a session can pass the limit
that way.

**When.** A VM sandbox is measured every 5 seconds, whatever the server's
free space. A container's size comes from Docker's sizes of the
containers and the server's own walk of the sessions' `/tmp` and
checkouts, with the workspace repositories the checkouts share files
with, both taken every 5 minutes; a reading counts only if it began after
the server first saw the sandbox, so a new container is judged within
about 10 minutes. That walk is apart from the one behind **Insights**, so
a slow walk of homes, caches or anything else does not hold it back. It
reads each tree no deeper than 256 folders and up to 2,000,000 files and
folders, a session's `/tmp` and checkouts counted together, so no
session's tree can hold back the others' readings. Past either cap it
reads no more of that session's folders, and **Insights › System ›
Storage**, whose walk holds `/tmp` and checkouts to the same caps, lists
`scratch: partial measurement: ...` for `/tmp` or `checkout: partial
measurement: ...`, ending `folders nested more than 256 deep, too deep to
measure` or `more than 2000000 files and folders, too many to measure`.
Such a container is not judged against the limit and gets no notice.
While Docker cannot size the containers' writable layers, the server logs
`server: measure session disks without their writable layers` with
Docker's error once and judges each container on its `/tmp` and checkouts
alone.

**How a VM is held to it.** At each measure the server tells the session's
guest the limit and the size it measured. Four times a second the guest
adds what its own filesystems grew since then, and holds back free space
on the root, data, cache and checkout disks so that what a writer finds
free is what is left of the limit:

- A write past it fails with `No space left on device`, as on a full disk.
  Deleting, renaming, overwriting a file in place and truncating keep
  working, and a write works again as soon as files are deleted.
- `df -h` in the session shows what is left as `Avail`.
- Each checkout disk keeps 512 MiB past the limit, so a commit and small
  edits in the checkout still fit when `/tmp`, a cache or the root disk
  filled the limit.
- The guest counts each disk's growth four times a second, so writers on
  different disks can each take the same remaining bytes between two
  counts. A session can pass its limit by up to what was left times the
  number of its other disks, less the nearer it is to the limit. The limit
  is a policy number, not a guard for the server: for VMs the server's own
  low-disk guard pauses a session that fills its disk; for containers
  nothing does.
- A checkout disk on XFS, as a server with `mkfs.xfs` makes them, keeps
  no share for root: root and other users stop at the same point. A new
  file fails a little before a write to an existing one does, and a
  [working copy](coordination.md#working-copies) about 1 MiB before.
- Where the session's agent does not run as root, root in the session,
  such as a command run with `sudo` or nested Docker's daemon, can also
  write the share ext4 keeps for root, 5% of each ext4 disk. Where the agent
  runs as root, the other way round: a process of another user, such as a
  database in a container writing a volume, is refused that share's worth
  earlier.
- The state disk, which holds the agent's state, counts but is not held.
- The server's figure trails the guest by writes still in its page cache
  and by deletes not yet passed to the host, so what is left can be off by
  those until the next measure. The guest passes a delete of 16 MiB or
  more to the host within about a second.

Once the agent of a session that ends or is [released](#idle-release) has
stopped, the server lifts the limit, so its own commit is not refused. The
guest drops a limit the server has not renewed for 30 seconds, so a server
that is down or stopped watching the session never leaves its writes
failing. A VM whose guest an older Cloudfield started cannot hold the
limit until the VM next starts from its disks, not from saved memory; the
server logs `scheduler: disk guard: this sandbox's guest predates disk
budgets; its writes do not fail at its limit until it next boots` once,
and such a session is told only what it holds, as a container is.

**At 80% of the limit**, once per sandbox and only while it is awake (a
sleeping one at its next wake), Cloudfield:

- notes on the timeline `This session's sandbox holds <size> of its <limit>
  disk limit: <its three largest parts>. At the limit writes fail with "No
  space left on device" until files are deleted; the session keeps
  running. df -h shows what is left.`, or where writes do not fail, in a
  container or a VM whose guest holds no limit, `This session's sandbox
  holds <size> of its <limit> disk limit: <its three largest parts>.
  Delete what the work no longer needs.`;
- sends the agent the same text as mail from its own session, except with
  `--conflict-coordination=false`;
- in a VM, has the guest delete the least recently used Go build cache
  entries until 8 GiB are left, sparing those used in the last 2 hours.

**At the limit**, in a VM that holds it, Cloudfield notes on the timeline
`This session's sandbox is at its <limit> disk limit: <its three largest
parts>. Writes fail with "No space left on device" until files are
deleted. The session keeps running.`, mails the agent the same text
and trims the Go build cache as at 80%. It does so once, and again only
after the sandbox fell under 80% and came back. A container gets only the
80% notice; none of its writes fail.

**Find what fills it.** In the session, `df -h` shows what is left on each
disk and `du -xh --max-depth=1 /tmp | sort -h` what fills `/tmp`; the
session's **Sandbox size** row in Details lists the parts, largest first.
Delete what the work no longer needs. To give every session more, raise
the limit ([Server options](install.md#server-options)), such as to 64 GiB:

```sh
sudo cfd-server config set run-disk 68719476736
sudo systemctl restart cloudfield-server
```

**A VM sandbox that starts over the limit**, such as one a **Resume** builds
around a large kept checkout, may keep the size of its first measure: the
timeline notes `This session's sandbox started at <size>, over its <limit>
disk limit: <its three largest parts>. It may keep that size; writes fail
once it grows.`, and writes fail once it grows 64 MiB past that size. Only
a new sandbox gets this allowance. After a server restart a sandbox keeps
the one it had, or none, so a `--run-disk` lowered by a restart fails the
writes of a sandbox it puts over at once, with no new note. A sandbox back
under the limit loses its allowance.

**A session an older server parked at its limit** keeps its reason `disk
limit: <size> of <limit>` until a new sandbox starts, and is otherwise a
session whose sandbox was released: a message, mail or **Resume** starts a
new one on its branch ([A new sandbox](#a-new-sandbox)).

**Where the size shows.** The **Disk** bar under the session's message box
in Chat ([Enhanced sessions](enhanced-sessions.md)); the session's
**Sandbox size** row in Details,
with the limit, the parts and when it was measured. Where writes fail at
the limit, it reads `At the limit, writes fail until files are deleted.`
from 80% and `Writes fail with "No space left on device" until files are
deleted. The session keeps running.` once the sandbox reached it; the `SANDBOX`
column of `cfd sessions`, such as `awake 12.5 GB`; the `disk` line of `cfd
sessions <session-id>`; `aether_get_session`; and **Sessions by size** in
**Insights › System › Storage**, which lists kept checkouts too.

Blocks two files share through a reflink count in each. A member cache
replaced while a session runs stays on disk for that session alone,
uncounted.

### Who can get past the limit

The session's guest holds the limit, so any process with root in the VM,
in a session with root access or through nested Docker's daemon, can lift
it altogether, not only use the root share. The server keeps a backstop:
once a VM sandbox measures past its limit, or the size it may keep, by a
quarter of that, at least 4 GiB, and has grown 64 MiB since it was first
measured there, the server pauses the session and stops its VM, notes
`Paused this session: its sandbox holds <size>, past its <limit> disk
limit by more than <margin>, and was still growing. Writes should have
failed at the limit, so something in the sandbox ignores it. Nothing was
removed. Resume the session and delete files to bring it under the
limit.`, and puts it in Needs you with the reason `disk limit: paused at
<size>, ...`. Nothing is removed, and an end still saves its work. A
person's **Resume** lets it run again; it is paused again once it grows
another 64 MiB. So a VM sandbox that ignores its limit grows at most to
its limit, plus that margin, plus 64 MiB or what it writes within one
5-second measure, whichever is more. The server logs `scheduler: disk
limit action` with `action=pause`. A container has no such bound.

## What stays after a session ends

**Before you close**, check the session branch and the files in **Changes**.
Publish what belongs in the pull request. Save any ignored files, scratch
files and tool settings you need outside the sandbox. A closed session's
history can outlast its files. [Your home](environment-home.md#what-persists)
has a separate lifetime.

### Relaunching a closed session

On **v0.10.0**, **Close** tries to commit and publish to the session
branch. Check for the expected commit afterwards. A closed session alone
does not confirm that the commit or push succeeded. A retained session
shows a deadline for **Relaunch**. Select it where the message box was,
or run `cloudfield reopen <session-id>` on your computer. The same session
opens with its checkout. Closing it again sets a new deadline.

| What you closed | Default time to relaunch | What comes back |
| --- | --- | --- |
| A virtual machine or a Docker session that started and ended in Enhanced mode | 30 days | Files and installed packages on the retained disks. Processes stop. The agent tries to restore its conversation. |
| Other interactive Docker sessions | 7 days | The paused container and its memory. |
| A finished Background session or a session ended with **Kill session** | None | Start a new session for the next task. |

The server can close an idle session after 7 days. An administrator can
change the retention period with `--run-container-ttl`. **Free sandbox…**
or low disk space can end it early. Check **Details → Last reason** for
“Its sandbox was removed when it expired”, “Its sandbox was removed early
because disk space was low” or “Its sandbox is no longer available”.
In `cloudfield sessions <session-id>` these appear as `retained container expired`,
`retained container reclaimed for disk space` or `retained container unavailable`.

You can still
retrieve commits in a linked clone. Save local-only commits on another
branch first. Run `cloudfield pull <session-id>` to update the local
session branch, then continue there. A new session starts from the
workspace base. **Delete session** removes the history too.
[Full v0.10.0 retention rules](https://github.com/3xDevOps/cloudfield/blob/v0.10.0/docs/failure-handling.md#what-stays-after-a-session-ends).

### Developer nightly

These builds support rapid development. The following table and the
sections through [Resuming an ended session](#resuming-an-ended-session)
describe how a new sandbox replaces the old one.

| Action | Sandbox | Checkout | Resume |
| --- | --- | --- | --- |
| **Close** (`cfd close <session-id> --outcome completed`, `merged` or `abandoned`) and **Mark complete** | Removed by the session's end once it has committed and published the work, with every disk, the files git ignores and what was installed ([How a session ends](#how-a-session-ends)). | Removed by the end once its branch, or another branch or tag of the workspace, holds all of its work; kept otherwise, with why ([A kept checkout](#a-kept-checkout)). | In a new sandbox on its branch: **Resume** or `cfd resume <session-id>` ([Resuming an ended session](#resuming-an-ended-session)). |
| A Background session finishes | As **Close**. | As **Close**. | As **Close**; it reopens as a Standard session. |
| **Kill run** (`cfd kill <session-id>`) | As **Close**; the commit is a `wip:` one. | As **Close**. | As **Close**. |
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

The end captures evidence of the session's final state once it has written
the final status, before it removes the sandbox. A capture that fails is a
timeline note, `The record of this session's final state could not be saved:
<error>`, and the sandbox goes all the same. A checkout goes only once its capture is made,
or refused for its size as below: one whose capture fails stays, and the
hourly pass ([A kept checkout](#a-kept-checkout)) tries again.

A session that was still open when its container's removal was left
unfinished, as a server restart can leave it, is captured before each retry
of that removal.

If the checkout is already gone, no retry can capture it: cleanup finishes
without an evidence packet and
the reason gains `evidence unavailable: session checkout missing`, unless a
packet captured since the session last started, such as its release's,
stands for it.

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
For a [release from a saved tree](#a-kept-checkout), the private archive
already holds the commit. Cloudfield records the same reason before
removing the checkout.

Removing a checkout first moves the session's diff history out of it into
`checkouts/<run-id>.diffsnap/`, which stays; this reads the session's diff
events from the event log. If any step fails, the checkout stays and the
server logs `scheduler: remove the checkout of an ended session`, or
`scheduler: retry a kept checkout` in the hourly pass, with the session and
the error; the hourly pass tries again. A checkout whose `.git` the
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
checkout: <git's error>` until its file changes or goes. git does not
flush loose objects to disk by default, so a sandbox that stops uncleanly
can leave one cut short; a checkout made since this release sets
`core.fsync=objects,derived-metadata` and `core.fsyncMethod=batch` in its
`.git/config` against that. A cut-short object is refused with `file
.git/objects/<xx>/<rest> is cut short and git will not replace it: delete
it in the session, resumed if it ended`: `git add` of the same content
leaves the file as it is, and `git gc` fails on it. While that file stays
unchanged, the server returns the same refusal without scanning the
checkout's objects again. Changing or removing the file, or restarting
the server, makes the next read check again. Checks run apart
from reads, one at a time per session and at most one per four CPUs on the
server (at least one), each with one thread, in the order asked; a session
asking again waits behind every session already waiting. A pack's check
stops after 45 seconds plus a second per 25 KiB of the pack, at most 15
minutes, which refuses the pack with `the check of the <n>-byte pack passed
its <limit> limit; it is checked again from <time> with a <twice the
limit> limit` until it changes or that time comes: the next read then
checks it with twice the limit, up to 2 hours. Checks again run one at a
time on the server, in the order asked, apart from first checks and their
turns; while one waits, the pack is refused with `The check of the
<n>-byte pack passed its <limit> limit. It is waiting its turn to be checked
again with a <twice the limit> limit: next in line`, or `behind <k> other
checks` in place of `next in line`, and its limit starts when its turn
comes. A check past 2 hours is not
tried again, and refuses the pack with `the <n>-byte pack's check passed
its 2h0m0s maximum: split it in the session with git repack -a -d
--max-pack-size=64m, or close it and Discard its checkout` until it
changes. When a refusal, such as that one or a
cut-short object, stops an open session's diff, the session is in its
owner's **Needs you** as `Diff not current: <error>`, since the refusal
began, also while the session is asleep. `attention.list` returns it as
kind `checkout-refused`. While a failure its agent reported is unseen
by its owner, or a success it reported awaits review, the session is
listed and pushed as that outcome instead. Once the failure is seen or
the success reviewed, the refusal is listed and pushed. A question the
session asks its owner is pushed first and listed beside it. Its owner
gets one push for it, which the device shows at the time the refusal
began, and at most one an hour for the session. A refusal that begins
within an hour of the last push is pushed when the hour ends if it still
stands. A push tells of every refusal of the session standing when it
goes out. A refusal
standing when the server starts that was never pushed is pushed then. A
reason longer than a push carries (240 characters) is pushed as `Diff not
current: open the session's Changes tab to see what to do.`, unless a
session VM reported it (below). In a push that groups several sessions,
and in a digest, a refusal's line is the whole reason when it is at most
100 characters, and that same direction otherwise. A check still
running, and a pack waiting for its next check, neither start an item nor
end one. The item ends with the next current diff, or when the checkout's
discard or the removal of the session's history succeeds. `cfd wait`
exits 3 for it, also for a session whose reported failure its owner has
seen; `cfd sessions --needs-you`, which lists by the session's activity,
leaves it out, as it does a kept checkout. A session in a VM
is listed the same way when its VM reports the refusal; the VM's own error
follows as `Reported by the session: <error>`, from the refusal's own
words, such as `file .git/objects/<xx>/<rest> is cut short ...`. When the
two are over 240 characters, the push carries `Diff not current: Reported
by the session: <error>` alone if that fits. A pause of a session's VM, whose clock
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
unpublished commits, with the refusal or that error as its reason; when
the check for work a commit cannot carry meets it first, the reason is
`Cloudfield could not check this checkout for work a commit cannot carry:`
followed by the refusal. When the session's final commit already failed
on it, the session's page shows that failed commit instead, with the
refusal as its error.
Each copy, and each pack indexed, needs its size plus 128 MiB free on that disk beyond other writes in progress. Otherwise that session's snapshots, diffs and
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
server's user and the next pass finishes.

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
mapping is refused while one of them is live. A session whose end, or whose
container's removal, is still under way counts only while its container
exists: Cloudfield asks Docker before refusing, and the refusal names it as
`session <id> (cleanup pending)` and includes any Docker error.

### How a session ends

**Close**, **Mark complete**, a kill, a parent's stop or close and an
agent's exit or report that ends a session all run the same end on the
server. [Idle release](#idle-release) leaves the session open.
Before stopping the agent, the server records the end in
`<data-dir>/scheduler/<run-id>.json`. It finishes even if the caller
disconnects. After a restart it continues from the step it reached.

1. **Stop.** The agent, the terminals and the shell tabs stop, and the
   sandbox is frozen, so nothing changes its files.
2. **Saving work.** The server commits each checkout, as `cloudfield:
   <task>` for a session that ends `completed` or `merged` and as `wip:
   <task>` otherwise, publishes its branch, and checks it for work a commit
   cannot carry ([A kept checkout](#a-kept-checkout)). A VM that is not
   running is booted for this without its agent and its setup script: a VM
   asleep is restored from its saved memory, which may hold writes its disks
   do not, and starts from its disks only when the restore fails. One such
   boot runs on the server at a time, an end a person asked for first, and
   it gives up after 90 seconds. When the host is short of memory for it,
   the boot first removes spare sessions and then saves session VMs nobody
   is using, as a wake does. A VM whose guest is older than the server
   is stopped and booted again from its disks, so the check runs in the
   current guest.
3. **Removing the sandbox.** The final status is written, with Mark
   complete's acceptance. The server retries a failed write once after
   one second, then waits as described below. Evidence is captured.
   The container or VM is stopped and
   deleted with its root, data and cache disks. Each checkout whose work its
   branch holds is deleted, and the others are kept.
4. The record goes, and the session has no sandbox.

A close, kill or Mark complete waits up to 20 seconds for the end, then
answers with the session ending, and the end goes on. `cfd close` and `cfd
kill` then print `session <id> ending: <step>; the server finishes it, and
cloudfield sessions <id> shows the outcome`. Until its sandbox is gone the
session reads ending, with the step: `Saving work`, then `Removing the
sandbox` once the status is written. An end that waits to go on (below)
reads `Waiting for memory to save work` while its boot waits for host
memory, and `Waiting to save earlier work` while it waits its turn, as a
sandbox an earlier release kept does. The dashboard reads **Closing…** with
the step, `cfd sessions` shows `ending` in its `SANDBOX` column, and `cfd sessions
<session-id>` prints `sandbox  ending: <step>`. While an end waits after a
failed boot or sandbox removal, the dashboard's line and `cfd sessions
<session-id>` also show that failure and when the end tries again, the
latter as `end failed  <error>` and `tries again  from <time>`.
Meanwhile a wake, a pause, a terminal, an exec or a port forward and a
start are refused with `the session is ending: Cloudfield is saving its
work and removing its sandbox`, and so is a close as another outcome, which
adds `it ends <outcome>: close it as <outcome> once it has ended`. A kill,
a parent's stop and a close as the end's own outcome succeed, and the end
goes on as it started. While the end runs, **Resume**
is refused with `session <id> is still ending; try again`. An ended
session whose end waits is not refused: the resume runs that end itself,
saving the sandbox's work before it builds the new one
([Resuming an ended session](#resuming-an-ended-session)). The
dashboard offers **Resume** during the end of an ended session only once
the end waits: on either `Waiting` step, or after a failed step, with its
next try.

If the host lacks memory to boot the sandbox, or the server cannot find
or remove it or write the final status, the server retries after 15 minutes.
The delay doubles up to 6 hours. The server also resumes ends a restart
cut short. These go one at a time, at most one per poll (`--poll-interval`), none
while another end runs and none at a poll where a scheduled server update
applies
([Automatic updates](install.md#automatic-updates)), though below the growth line plus 4 GiB free each
starts the next as it finishes
([Recover from disk pressure](#recover-from-disk-pressure)): an open
session's first, then the end whose last
try failed longest ago or that has not run yet, so a sandbox whose removal
keeps failing does not hold up the others, then the VM that uses the most
disk, then the session that started first. A container's disk use is not
measured, so containers follow their sessions' start order.

A delete of a session whose end waits is answered at once with `the session
is ending: Cloudfield is saving its work and removing its sandbox; it tries
again from <time>: <error>; delete session <id> again once its end is
done`, where the error is the boot's refusal or the runtime's removal error.
While the boot backs off, a delete does not try it again; after a failed
removal, a delete tries the removal again.

For a release, Cloudfield can also try a [rescue VM](#a-kept-checkout)
if the session VM fails to boot. Otherwise, when the VM does not boot
or the host refuses it a sixth time, the end
goes on without the commit. It removes the VM, keeps the checkout disk by
the rules below, and notes on the timeline `Cloudfield could not boot this
session's VM before removing it, so it keeps the session's checkout:
<error>. Resume starts a new sandbox with that checkout, and Discard
deletes it.` A container's checkout is a directory on the server, which the
server commits itself, so a container never ends this way.

### A kept checkout

Before it deletes a checkout, the server checks the session's own
repository and each extra one, and keeps each checkout that holds any of
this, or about which it cannot tell; a check that cannot run, or an evidence
capture that fails, keeps them all:

- **Changes a commit did not take.** The server's commit of them failed,
  such as over the workspace's push bound. Its error is in
  `checkouts/<run-id>.diffsnap/commit-refused` until a commit succeeds, and
  the reason reads `the server's commit of its changes failed, so they are
  in its checkout alone: <error>`. A failed commit of a repository whose
  workspace was deleted keeps nothing.
- **Work a commit cannot carry** that no branch or tag of the workspace
  holds: a stash, a local branch other than the one checked out, a linked worktree
  at another commit or with uncommitted files, a merge, rebase,
  cherry-pick or revert in progress, and what a repository inside the
  checkout at a path its index records as a gitlink holds, such as a
  submodule or a repository cloned or created there: a commit records it as
  a commit id only. It holds commits when its HEAD or a local branch is at a
  commit that is neither the one the session's fork point records at that
  path nor the tip of one of its remote-tracking refs, whoever wrote that
  ref, and the reason reads `nested repository "<path>" holds commits that
  are not on its remote: push them from a resumed session, or Discard the
  checkout`. It holds changes when it has a stash, an operation in progress,
  or an index or files, untracked ones that are not ignored included, that
  differ from its HEAD, and the reason reads `nested repository "<path>"
  holds uncommitted changes: commit and push them from a resumed session, or
  Discard the checkout`. A repository inside one that holds neither is
  checked the same way. A submodule never checked out, or checked out at the
  recorded commit and left as it was, keeps nothing; one the check cannot
  read, such as one whose git folder lies outside the checkout, keeps the
  checkout as a check that could not run. The check writes what it found to
  `checkouts/<run-id>.diffsnap/uncarried`, at most 20 items, and the reason
  reads `it holds work a commit cannot carry:` with each, such as `a stash
  ("stash@{0}") at <commit>, which no branch or tag of the workspace holds`.
  A check that could not run keeps the checkout with `the check for work a
  commit cannot carry did not run: <error>`. Each check gets a minute: one
  that runs out its minute, such as over a FIFO
  the session left where git reads `.gitignore`, keeps the checkout with
  `the check for work a commit cannot carry did not finish in time:
  <error>`, and the hourly pass below tries it again after the others.
  Until a check finishes, the session's own repository is listed as kept
  with `Cloudfield could not check this checkout for work a commit cannot
  carry: <error>`, so **Discard…** can delete the checkout.
- **Commits no ref holds.** The branch is at a commit that does not hold
  the checkout's HEAD (`its branch <branch> is at <commit>, which does not
  hold its HEAD <commit>`), or was deleted and no other ref holds the HEAD
  (`its branch <branch> is gone and no other ref holds its HEAD <commit>`).
  A branch that is only behind the HEAD is published first, and the
  checkout goes; a branch a member moved elsewhere is never written over.
- **A VM disk the server cannot read.** The removal first ends the
  session's diff watch, which sends the checkout's last changes. A running
  VM is asked for its HEAD, which is copied to the server and published
  first; an error asking or copying keeps the disk. The server does not read
  a stopped VM's disk: it keeps the disk while the HEAD the VM last
  reported, or the one the session's final commit installed, recorded in
  `checkouts/<run-id>.diffsnap/reported-head`, never reached the server,
  with `its VM reported HEAD <commit>, which was never copied to the server`.
  A HEAD over the 4 GiB one copy from a VM may bring
  ([Push and publish bounds](teams.md#push-and-publish-bounds)) writes that
  copy's error to `checkouts/<run-id>.diffsnap/copy-refused`, and the disk
  is kept with that error until the VM reports another HEAD. Once the VM is
  gone, its disk is kept when the VM stopped before the session's final
  commit, with `its VM is gone and stopped before the session's final
  commit, so the changes it made after its last publish are on its disk
  alone`. The session's reason then gains `work could not be captured: the
  session VM stopped before its final commit and is gone`.

**Working copies.** Before the final commit, the end commits the files of
each [working copy](coordination.md#working-copies) that no commit holds on
the copy's branch, with the final commit's message, and gives the checkout
every commit the copy holds that neither the checkout nor `origin` has, as
`cloudfield-internal copy remove` does: branches, a detached HEAD, stash
entries and other refs, each as a branch of the checkout or under
`refs/cloudfield/copies/<copy>/`. The check above lists both as local
branches, which are saved as below. A copy whose files or commits the
checkout still lacks, with work in a linked worktree or a submodule as the
checkout's own check finds it there, or that cannot be read, keeps the
checkout's disk,
which holds the copies, with the reason `working copy "<name>" holds files
or commits its checkout does not: from a resumed session, commit its files
and run cloudfield-internal copy remove "<name>", which keeps its commits,
or add --discard to drop the files; or Discard the checkout`. A resumed
session that uses the kept disk finds its copies beside its project, at
`/workspace-copies/<name>` for `/workspace`; files git ignores in a copy,
as in the checkout, go with a deleted disk.

**Recover a local branch.** When a checkout is removed, Cloudfield saves
local branch commits that would otherwise be lost, including screenshots
on a separate branch or original commits after a squash. The session owner
can open **Branch and pull requests → Saved branches**, select **Restore…**,
enter an unused name and choose **Create branch**. This makes that history
visible to the workspace. It does not push upstream. To use it, start a
[new session from that workspace branch](teams.md#working-on-branches).

Saving is subject to the workspace's [push limit](teams.md#push-and-publish-bounds).
If it fails, Cloudfield keeps the checkout. Resume to save the work yourself.
A stash, dirty worktree or unfinished operation can still need the checkout.

**Carried git work.** With the server option `carry-git-work` on
([install.md](install.md#server-options)), a session no longer keeps its
checkout for a stash, a linked worktree at another commit or an unfinished
merge, rebase, cherry-pick or revert. The check copies this to the
session's private archive,
`repos/<workspace-id>.git/saved/<run-id>.git`, the same one that holds
saved branches:

- every ref of the checkout that the workspace repository does not hold
  under the same name at the same object: local branches, tags, notes and
  any other ref, except the remote-tracking refs of `origin` and
  Cloudfield's own `refs/aether/`;
- every stash, in order;
- the head of each linked worktree. A linked worktree inside the checkout
  with uncommitted files gets one unsigned commit of them on its head,
  written by `Cloudfield` and never added to a branch, and that commit is
  carried instead; what the worktree had staged is carried beside it when
  the commit holds something else;
- the commits named by `MERGE_HEAD`, `CHERRY_PICK_HEAD`, `REVERT_HEAD` and
  the `rebase-merge/` and `rebase-apply/` files, in the checkout and in
  each linked worktree;
- the checkout's HEAD;
- what was staged when Cloudfield committed the session's files, when the
  commit holds something else. The next checkout has that tree at
  `refs/carried/<carry>/staged`, and `git read-tree` of it stages it again.

With both `carry-git-work` and `durable-commits` on, Cloudfield can save
a session VM's working files as a Git tree in that archive while the
session is frozen. Saving leaves the index and branch unchanged. If the VM
has stayed asleep and Cloudfield verifies every checkout and the state
disk, it can make the release commit from the saved tree without booting
the VM. If the branch moved or was deleted, the commit stays in the
private archive. After **Resume**, use `git for-each-ref refs/carried/`
to find the saved `HEAD` and staged tree.

If the VM fails to boot for a release or stops answering before the
final commit, the server can read copies of a stopped VM's checkout
disks in a rescue VM. It waits if the session is still running or has
saved memory. The rescue VM uses the standard image shipped with the
server, even if you set `--standard-image`. It has no agent, home
directory, network or setup script. Only one runs at a time, for up to
ten minutes. If the image is missing, the guest cannot set up Git or
the rescue cannot read the work in time, Cloudfield tries to
[park the checkouts](#a-parked-checkout) and skips the evidence packet.
If the server created a checkout disk before it recorded disk bases,
it cannot park that disk. A requested release then keeps the checkouts
[on the server](#a-kept-checkout) for **Resume**. An automatic release
is withdrawn.

A changed sandbox invalidates the rescue. If the server cannot confirm
that the rescue VM stopped, an automatic release is withdrawn. A
requested release waits and retries with
`scheduler: waiting to recover the stopped sandbox's checkouts`.

The server keeps the checkout if the stash log has more than 256 entries,
or if a linked worktree is inside the checkout and `git-view` is off.
Each verified carry replaces the previous one. Deleting the session removes
its carry manifests and Git refs. Git can reclaim unreferenced objects on
its next garbage collection.

A session with a commit of its own always has a carry, even with nothing
else to take: if its branch is later deleted from the workspace, the next
checkout still has the session's last commit, at
`refs/carried/<carry>/HEAD`.

With the option on, Cloudfield does not commit over staging git cannot
write as a tree, such as a merge with unresolved conflicts. The commit is
refused with `the checkout's index cannot be written as a tree`, and the
checkout is kept as it is until the conflicts are resolved.

The list is written to `saved/<run-id>.git/carry/<run-id>/<sha256>.json`.
Before the checkout may go, a new reader that borrows only the archive must
find every listed object, whole down to the session's fork point. No ref of
the workspace repository ever names a carried object. A carry that fails,
such as over the workspace's
[push limit](teams.md#push-and-publish-bounds) or over a ref name git would
not take back, keeps the checkout with `the check for work a commit cannot
carry did not run: <error>`. A linked worktree whose staging git cannot
write as a tree and a nested repository with work of its own still keep the
checkout.

When the session's next sandbox starts, the new checkout gets the carry
back before any process runs in it:

- Each ref returns under its own name. A name the new checkout already uses
  for another object, and a local branch name whose object is not a commit,
  return under `refs/carried/<first 12 characters of the sha256>/`.
- The stashes return in the same order: `git stash list` shows them.
- Under `refs/carried/<12 characters>/`: `HEAD` when the checkout's old HEAD
  is not the new one, `worktrees/<name>` for each linked worktree's head,
  and `operations/<n>/<file>` for each commit of an unfinished operation.
  The worktree folders and the position inside the operation do not return.

A carry that no longer passes its check stops that start with `verify the
carry <sha256> of session <run-id>: <error>`, and nothing is built over it.
A checkout in a session VM is listed by the VM's guest and gets its carry
back at the next VM's boot, after the checkout is set up and before the
session's processes start. A VM whose guest is older than the server cannot
list it: its disk is kept with `this session's VM runs a guest older than
the Cloudfield server`.

Each kept checkout is a row of the session's unpublished branches, with the
outcome `checkout-kept` and the reason cut to 2 KiB, and the timeline notes
`Cloudfield keeps this session's checkout of branch <branch>:` with the
reason. Expand **Checkout kept** on the session page to see the reason
for each repository and copy the error. **Resume** stays in the header,
**Discard…** beside the summary. If a publish failed too, expand the
unpublished branch warning to see both reasons.
The session's outcome, such as **Merged**, is separate
from this decision. `cfd sessions <session-id>` shows the checkout on an
`unpublished` line, followed by the commands for both. An open session with
no sandbox shows it too. An ended session's kept checkout is in its
owner's **Needs you** with the same expandable summary,
since the session ended, with **Resume** and **Discard…** on the row, and
`attention.list` returns it as kind `checkout-kept`. Its owner gets one
push each time a repository's checkout is first kept, naming how many are
kept; the hourly pass and a server restart do not repeat it, and a
checkout kept again at the end of a resumed session is pushed again.
A checkout kept just before the server stopped, and not yet pushed, is
pushed when it starts; checkouts kept before the server had these pushes
are not pushed. The item ends when the checkout is resumed, discarded or
removed, or the session is archived.

**A subsession's kept checkout** is its parent session's to settle while the
parent is open: the person has no **Needs you** item. The parent's agent gets
one message about it, and either deletes the checkout with
`subsession discard` ([Subsessions](coordination.md#subsessions)) or leaves it.
Once the parent has ended, one item under the parent covers its own kept
checkout and those of its subsessions: `attention.list` gives each
subsession's id, title, branch and reason in the item's `kept`. If the parent
was deleted or is archived, the item is under the oldest of the subsessions
that are not archived. An attached subsession's kept checkout never sends a
push, before or after its parent ends. A subsession resumed on its own or
handed to another member is listed and pushed as any other session is.

At start and then hourly, a pass goes over every ended session with an
unpublished branch or whose checkout is still on the server, one session
at a time and off the server's loop; an open session's checkout waits for
that session's own end. For each that has no sandbox, and none starting or
ending, it publishes what it can, commits again a failed commit of a
checkout on the server, and deletes each checkout that now passes; the
timeline notes `Cloudfield removed the checkout it kept for branch
<branch>.` A resume of a session the pass holds is refused with `session
<id> is still ending; try again`.
What only you can settle stays until you do:

- **Resume** starts a new sandbox with the kept checkout as it was left
  ([A new sandbox](#a-new-sandbox)). Commit, push or drop the work there;
  the next end checks again. A VM's uncommitted changes come back this way:
  publishing again does not commit them.
- **Discard…** on the session, or `cfd discard <session-id>`, deletes every
  checkout the server keeps for the session, whatever it holds. Resume
  then uses the session branches even if the server saved checkout images
  earlier. If an image is still selected, enable both `carry-git-work` and
  `durable-commits` before discarding so the server can clear the selection.
  Both the dashboard and the CLI list each branch and why its checkout is
  kept, then ask for confirmation. `--yes` skips the question and is needed
  without a terminal. The branches, the transcript
  and the history stay, and the timeline notes `Discarded the checkout
  Cloudfield kept for this session. What it held that the branches lack is
  gone:` with each branch and its reason. It needs the same permission as
  stopping the session, and is refused while the
  session has a sandbox or one is starting or ending (`it has a sandbox, or
  one is starting or ending`), and with `session <id> has no kept checkout to
  discard`. An open session that has run since its resume is refused with
  `session <id> has run since its resume, so its checkout may hold work no
  end has saved: close the session, whose end commits and publishes that
  work, then discard what it keeps`.
- **Delete run** deletes the checkout with the session.

A checkout disk whose VM is gone holds the only copy of the work that never
reached the server. **Resume** is the way to it: the new sandbox's VM boots
on the kept disk, and the work is in its checkout. When the session cannot
resume, an admin copies the commits out. The disk is
`<data dir>/checkouts/<run-id>/disk.qcow2`, a qcow2 disk over a prepared
disk, with the checkout in `checkout/`. `qemu-img` (from `qemu-utils`,
which the server's VM setup installs) makes a raw copy, and `blkid` names
its filesystem:

```sh
sudo qemu-img convert -O raw /var/lib/aether/checkouts/<run-id>/disk.qcow2 /tmp/<run-id>.img
sudo chown "$USER" /tmp/<run-id>.img
blkid -o value -s TYPE /tmp/<run-id>.img
```

On `ext4`, `debugfs` (from `e2fsprogs`) copies the objects and refs into a
new bare repository as the admin's own user, without mounting the disk,
and git runs on that repository, never on the checkout's:

```sh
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
`packed-refs`; that is harmless.

On `xfs`, no tool reads the files without mounting the disk, and the
server must never mount it: the session wrote that filesystem, which the
server's kernel would then parse, and a copy made with privilege would
follow the links and make the device files the session left in it. Attach
the raw copy read-only as a second disk of a throwaway Linux VM that has
git, on any machine but the server. Its kernel must mount the disk's
XFS: the server makes it with xfsprogs' feature set for Linux 6.6
(`/usr/share/xfsprogs/mkfs/lts_6.6.conf`), or for Linux 6.1 on a server
with xfsprogs older than 6.6 (`lts_6.1.conf`), so a kernel of that version
or newer mounts it. Inside that VM, mount it read-only without replaying
its log (`lsblk` names the disk, often `/dev/vdb`), and let git read the
checkout, and each [working copy](coordination.md#working-copies) in
`copies/`, over its own transport, which copies objects and refs, never
files, links or devices:

```sh
mkdir /mnt/disk
mount -o ro,norecovery,nouuid,nosuid,nodev,noexec /dev/vdb /mnt/disk
git -c safe.directory='*' clone --quiet --mirror --no-local /mnt/disk/checkout /tmp/<run-id>.git
for copy in /mnt/disk/copies/*/; do
  [ -d "$copy/.git" ] || continue
  git -c safe.directory='*' --git-dir=/tmp/<run-id>.git fetch --quiet --no-tags "$copy" "+refs/*:refs/copies/$(basename "$copy")/*"
done
git --git-dir=/tmp/<run-id>.git bundle create /tmp/<run-id>.bundle --all
umount /mnt/disk
```

The bundle holds every ref, each copy's under `refs/copies/<copy>/`, and
the stash's newest entry among them, but not the older entries of a stash.
Copy the bundle out and delete the VM.

`git fetch /tmp/<run-id>.bundle` in any clone then brings the commits in.

### A parked checkout

When a local VM server cannot verify the checkout's Git work before
[releasing a sandbox](#release-after-an-agent-finishes), it can save the
entire checkout disk as a raw image. This is a **parked checkout**.
The server also parks the session's checkouts if publishing a saved
tree exceeds the [publish bound](teams.md#push-and-publish-bounds)
or fails the workspace's Git object checks.
With `carry-git-work` and `durable-commits` enabled, the server lists
`parked-checkouts` in `server.info`.

Sign in directly as the session owner and open the session. Under the
header, **Checkout parked** shows why the server saved the image, its
size, the time it was saved and its SHA-256 digest.

| Action | What it does |
| --- | --- |
| **Resume** | Starts a new sandbox from the parked checkout. For an image the server could not read, it starts from the tip of the session's branch. |
| **Export** | Downloads the raw disk image as `parked-checkout-<checkout>.raw`, uncompressed. Compare its SHA-256 with the one shown. If the download stops early, start it again. |
| **Discard…** | Asks for confirmation, then discards the displayed images and any work saved only there. The next sandbox starts from the tip of the session's branch. |

If the rescue VM cannot mount one checkout, **Resume** uses the branch
for that checkout and restores the other images it could read. An image
that failed to mount stays available for **Export** until you discard it
or delete the session. A later park can show a second image for the same
checkout. **Resume** uses the newer image if it is readable. Saving the
work in a later sandbox removes the images the server could read.

**Checkout not parked yet** means the save did not finish. The server
keeps the sandbox's disks until it verifies the saved images. Wait for
the automatic retry or select **Retry** to try again now.

If the session's branch is gone, the server makes it again at the last
commit the session published, or else at the commit the session started
from.

Discard answers `-32002` and changes nothing while a checkout of the
session is still on the server. A start that restored one disk and then
failed leaves that disk in place. The server reports this error.

```text
session <run-id> still has a checkout on this server. It may contain newer work. Nothing was discarded. Resume the session to continue from that checkout
```

Select **Resume**. The new sandbox keeps that disk as it is and restores
only the missing ones. If Resume fails again, the session shows why its
sandbox did not start. Fix that cause and resume again.

Export and Discard act only on the image shown. If the server holds a
different one by then, they answer `-32003`
(`the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now`)
and change nothing.

### Resuming an ended session

**Developer nightly.** On v0.10.0 use [Relaunch](#relaunching-a-closed-session).

**Resume** reopens an ended session, whatever ended it: a close, a kill, a
failure or a server restart. The dashboard shows it wherever the session
is shown: the session header (plain beside **Review** when the session
awaits review) and, unless merged, the finish box. When the checkout is
kept, **Resume** sits beside **Discard…** instead. You can also use
**Resume and send** in the message box,
**Resume session** in **More**, and its board card, lane, sidebar row (on
hover or touch), **All workspaces** row, Subsessions row and Needs you card. Only a subsession whose parent has
ended asks first (below), and typing in the box starts nothing. On the command line it is `cfd resume <session-id>`,
and `cfd reopen` is the same command.

An ended Background session reopens as a Standard session of the same
agent: its terminal boots the agent's resume command on the conversation
it recorded, or a shell (see [A new sandbox](#a-new-sandbox)), and never
runs its task again.

A resume needs what a launch needs: you may steer the session and launch in
each of its workspaces, the member whose home it mounts is still a member
who reaches them, its login is one you may use, and its owner is under the
[live-session limit](environments.md#live-sessions-per-member). The session
opens as needing attention until its agent's next turn. It keeps its id,
branch, transcript and Changes, which still count from its fork point.

A resume can move the session to another login:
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

Every resume builds a new sandbox on the session's branch
([A new sandbox](#a-new-sandbox)). A session ended under an earlier server
may still have the sandbox that server kept, waiting for its end
([Upgrading to sandboxes removed at a session's end](install.md#upgrading-to-sandboxes-removed-at-a-sessions-end));
the resume then saves that sandbox's work first, shown as `Saving earlier work`,
and removes it. When its VM does not boot, the new sandbox takes up its
checkout disk as it was left. When the host has no memory to boot it, or the
sandbox cannot be removed, the session ends again as it had ended, and that
end waits to go on ([How a session ends](#how-a-session-ends)).

#### A new sandbox

The new sandbox is built on the session's branch. The call answers at once,
and the session shows the step the start is at: `Starting sandbox`, then
`Checking out the branch` and `Running setup` in a VM, then `Reopening the
conversation`. The start has 5 minutes, excluding time spent running a
[setup script](environments.md#setup-script) or waiting for one to finish.

- **The checkout.** A checkout the server still keeps
  ([A kept checkout](#a-kept-checkout)), a directory or a VM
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
  prompt, with the line in front, and reads **Sent** with no **Take back**
  from then on, unless the agent does not start and it waits again. A
  message whose sender may no longer steer the session reads **Not sent**
  with the reason instead of riding or waiting again; the next one rides
  in its place. A server restart before the agent is known to have started
  with it leaves it **Delivery uncertain**: send it again if the agent did
  not get it.

A start that fails removes its container, and the checkouts it made unless
the sandbox had started (its setup passed, so the agent may have written
there) or the container is not confirmed removed; it never removes a
checkout it reused. A kept checkout is reused by the next Resume. The
session stays open with no sandbox and shows **Sandbox did not start** with
the error and **Retry**, and **Close session** when it had ended before
this resume: Close session ends it again as it had ended, a Background
session as a Background one. `cfd sessions
<session-id>` prints `sandbox  none since <time>; cloudfield resume <id>
starts a new one` and `start failed  <error>`, and its reason is
`sandbox did not start: <error>` until a start succeeds. It is under
**Needs you** with `Sandbox did not start: <error>`, and its owner gets one
push reading the same. A server restart during the start, before the agent
started, leaves it the same way, with the error `the server restarted while
the sandbox was starting`. Nothing else starts
the sandbox again, neither mail nor typing; a message sent meanwhile waits for
the next Resume or Retry. A subsession's parent is told once, a minute later,
who can resume it, and stops waiting on it. A kill, close or delete during the
start stops it at its next step.

## Tuning

`cfd-server serve` reads these from `/etc/aether/server.conf`. Set one by
its flag name, then restart. Check each flag before using `0`.
For example, `--run-sleep-after 0` keeps sessions awake.
For v0.10.0 use the [release's tuning table](https://github.com/3xDevOps/cloudfield/blob/v0.10.0/docs/failure-handling.md#tuning).
The table below covers developer nightly builds.

```sh
sudo cfd-server config set stall-threshold 20m
sudo systemctl restart cloudfield-server
```

| Flag | Default | What it changes | When to change it |
| --- | --- | --- | --- |
| `--stall-threshold` | `10m` | How long a live session may go with no agent output, file change or working report before it parks as stalled. Waiting states fall back to `waiting` after three times this. | See below. |
| `--first-event-grace` | `3m` | How long an Enhanced turn may wait for the agent's first update before it parks as stalled. At most `--stall-threshold`. | Raise for agents that think for minutes before they stream anything. |
| `--stream-quiet-grace` | `5m` | How long an Enhanced turn with no tool running may go without agent progress before it parks as stalled. At most `--stall-threshold`. | As above. |
| `--poll-interval` | `30s` | How often stalls and disk are checked, and an end that waits is started. Values above `1m` act as `1m`. | Keep it at a third of the threshold or less. |
| `--run-sleep-after` | `30m`; `5m` for session VMs | How long an idle Enhanced session of an agent that can restore its conversation keeps its container running, and how long any idle session VM runs before it falls asleep ([Idle sleep](#idle-sleep)). `0` keeps every session awake. | Lower on a host short of memory; `0` when processes in idle sessions must keep running. |
| `--vm-unload-after` | `1h` | How long a sleeping session VM stays paused in memory, where it wakes in milliseconds, before it is saved to disk ([Sessions in VMs](#sessions-in-vms)). `0` saves every VM as it falls asleep. | Raise on a host with memory to spare, so more wakes are instant; lower, or `0`, when sleeping sessions must survive a host reboot sooner. |
| `--scoped-sessions` | off | Stops a session VM with its disks kept at `--vm-unload-after` instead of saving its memory to disk, and gives it only its agent's part of the member's home ([Scoped sessions](scoped-sessions.md)). | Turn on where people who do not trust each other share the machine. |
| `--min-free-disk` | automatic | The free-space reserve per filesystem, in bytes. The save band of a host of session VMs comes on top and has no option. Negative turns every disk check off; the memory check stays. | See below. |
| `--run-cpus` | 8, or the host's CPU count if lower | CPU ceiling per session and environment. | Lower to share a small host. |
| `--run-memory` | 8 GiB | Memory ceiling per session and environment, in bytes. Swap adds a quarter of it, in a container from the host's swap and in a VM from a swap file on its data disk. | Raise when sessions hit out-of-memory kills. |
| `--run-pids` | `4096` | Process and thread ceiling per container. | Raise for builds that start many processes. |
| `--run-disk` | 32 GiB | Disk ceiling per session sandbox, in bytes, saved memory left out. At it writes in a VM session fail with `No space left on device` until files are deleted, and the session keeps running ([Disk limit per session](#disk-limit-per-session)). Negative sets no limit and still measures. | Raise for sessions whose builds need more; lower on a small disk. |
| `--agent-update` | `true` | Update a shipped agent in the member's home, in the background, when a session launches. | Turn off on a host without internet access, or to hold a version. |

The CPU, memory and process ceilings apply to containers created after the
change; the disk ceiling applies to every sandbox from the first check after
the restart. A host-wide out-of-memory kill takes container processes first, then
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
- Cloudfield restarts an [Enhanced agent](enhanced-sessions.md#restarts-and-failures)
  at most once in 5 minutes after a signal. A Standard agent leaves a
  login shell. A cgroup v1 host has no memory counter for the timeline
  note; check `docker inspect` and the kernel log there.
