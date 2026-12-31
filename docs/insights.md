# Insights
As a team member, check what finished this week and how much usage agents reported.

A **session** is one agent working on a task. A **workspace** groups
sessions for a repository.

## Understand usage

1. In **Insights**, open **Activity** (bar chart on phones). If you have
   more than one workspace, select one or choose **All workspaces**.
2. Compare **My statistics** with **Team statistics** for the last
   seven days. Choose **By member** to see who owns each share.
3. Expand **Usage**. Check how many sessions reported cost. If you see
   `at least`, some usage is missing. Check the provider for actual charges.

## Pricing and limits

You pay your agent providers directly. Check **Settings → Usage** for
subscription quota. A [workspace budget](teams.md#budgets) checks recorded
spend when you launch a session or reopen an ended one.
It leaves running sessions alone.

On your computer, replace `web` with your workspace name.

```sh
cloudfield cost --workspace web --runs
```

Read `UNMETERED` by member and `METERED` by session. This report covers
more than the chart's seven days. Deleted sessions leave the list but
their spend stays in totals.

## What the page shows

Days use your browser's time zone or UTC if unavailable. Sections below
the team tiles cover your sessions only.

| Section | What to check |
| --- | --- |
| Sessions completed | Completed sessions and separate failed or abandoned counts. |
| Total tokens used | Reported tokens and the agent that used the most. |
| Finished work | Up to 50 recent finishes, newest first. Sessions with inaccessible extra repositories can contribute to totals without appearing here. |
| Last 26 weeks | Sessions active each day. |
| By workspace, By agent | Launches and outcomes by project or agent and model. |

## Which sessions count

Each [subsession](teams.md#subsessions) counts separately. A resumed session
leaves finished totals until it ends again. Its latest finish determines
the day and outcome. Deleting it removes its statistics.
[Needs you](failure-handling.md#needs-you) counts requests and blockers.

| Outcome | Session status |
| --- | --- |
| Completed | `completed` or `merged` |
| Failed | `failed` |
| Abandoned | `abandoned` or `interrupted` |

## Success rate

The denominator is finished sessions. A session succeeds if marked
complete, closed as merged or credited with a merged pull request.
Starting from an existing PR earns no credit. Cloudfield must record the
PR and see the merge. For agent-created PRs check the [description
trailer and login](coordination.md#native-git-and-pull-requests).

The page checks up to ten open PRs from recent finished work on load.
For older results or `Could not refresh this pull request:`, check GitHub
access and confirm the merge on GitHub. If you launched the session or
own its account, open the ended session. Cloudfield rechecks open PRs
last checked at least ten minutes ago.

## Time

| Measure | Meaning for finished sessions |
| --- | --- |
| Session time | Latest start to finish. Compare the median with the 90th percentile under **Slowest 10% take over**. |
| Agent working | Includes waiting on agents, subsessions, CI or tools. |
| Waiting on you | Time awaiting an answer or approval. |
| Your response time | How long sessions waited for you before work resumed. |

## Cost

Unmetered means unknown. Standard sessions can incur charges without
reporting them. Claude Code can report cost in Background and Enhanced
sessions. Enhanced agents and Background agents using ACP, including
OpenCode and omp, can report usage when they send a running USD total.

Cloudfield records increments with turn tokens. Restoring the conversation
keeps its baseline. A new conversation or Claude Code's `/clear` resets
the baseline. Recorded spend stays in the totals.
After an [agent switch](enhanced-sessions.md#switch-to-a-different-agent),
**By agent** groups the whole session under its last agent. Ownership
determines whose statistics include it. Spend follows the paying account.

## System

Open **Insights → System** for live load. Check `Live / every 5 s` before
using the numbers. A hidden tab pauses updates. On failure, the previous
figures dim beside the actual error.

| View | How to read it |
| --- | --- |
| Time range | Choose 5m, 15m or 1h. Host samples cover one hour. Sandbox sampling stops one minute after the last request for system stats. |
| Tiles and history | Check CPU, memory, load, data disk, disk I/O and network. Pressure measures time tasks waited for CPU, memory or I/O in the last ten seconds. |
| Resources by session, CPU | Select a sandbox or **Other sessions** below the bar to filter the list. Up to five sandboxes using at least 2% each get segments. **Other sessions** groups the rest. **Everything else** includes hidden sandboxes and host processes. **Show all** clears the filter. |
| Resources by session, Memory | Each dot is a sandbox, placed by the memory it uses. The scale ends at the largest one, not at the server's total. A square dot uses at least 80% of its own limit. Hover for details. Select a dot to open its session or your own Environment. Select a range to filter the list; on a phone or tablet, tapping the dots does this too. |
| Ranked list | On wide screens, check the 15-minute trend. **Near limit** starts at 80%. **Throttled** flags CPU throttling above 5%. Open a row to inspect a session or your own Environment. |
| VM memory | The dot, ranking and limit bar show usage inside the VM against its kill limit. The line below adds what the VM holds on the server, with its kernel and cache. Its browser counts inside the VM. A separate browser sandbox has its own row. |
| [Resource map](#resource-map) | Compare CPU, memory and disk use across session VMs. A server administrator must turn this on. |
| Sessions by size | Each block is a session, sized by the disk it holds. Hover for details or select it to open the session. The gray block groups sessions too small to select and is not to scale. Select it to list them below the map. |
| Storage | Inspect data categories, Docker layers, disk limits and kept checkouts. Only super admins see all members' sandbox and storage rows and largest owners. Otherwise you see your own. |

If Docker reports a missing object and the retry times out, **Storage**
shows the Docker error alongside the timeout.

### Resource map

The map is off by default. A server administrator can enable it with
`sudo cfd-server config set resource-map true`, then
`sudo systemctl restart cloudfield-server`
([Server options](server-admin.md#server-options)).

Open **Insights → System → Resource map**. Each tile represents one session
virtual machine (VM). Choose the resource that sets the tile's size.

- **CPU** shows cores used over about the last minute.
- **Memory** shows server memory the VM holds. A session asleep in memory
  still holds it. A session asleep on disk holds none.
- **Disk** counts the VM's own files and saved memory. It excludes the base
  shared by checkout disks and data outside session VMs. **Storage** shows
  the whole filesystem.

Select a tile to see its figures below the map. Select the session name to
open it. **Held back** means the VM
[reached its CPU limit or waited for CPU](failure-handling.md#a-session-held-back-for-cpu-or-memory).
When subsessions share a VM, the list shows each subsession's use once every
part has a reading. **Shared in the VM** is the remainder, including the
parent agent unless **Agent** appears separately. The tile shows the split
when it has room for all the labels.

Tile sizes and percentages show each VM's share of measured use.
The map shows usage alone when the team's total capacity is unknown.
A per-session limit cannot tell you how much the team has left.
The map refreshes every 10 seconds while the tab is visible. It leaves
missing readings out of the total and marks partial totals **At least**.
The list shows `Not measured yet`, `The last reading failed` or
`This server does not measure it` (including CPU and memory with
`session-runtime docker` and readings unavailable from joined machines).

For sessions you cannot open, the server sends only the amounts and, if
you can see the member, the owner. **Other session VMs** groups spare VMs
and VMs whose session is gone. Super admins see each spare separately.

## Limits

For `Cloudfield records this from`, compare only the measured period for
work, waits and PRs. For `This server does not report insights.` or
`This server does not report system stats.`, ask a super admin to update
the server.
