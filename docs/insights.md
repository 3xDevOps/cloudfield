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
| Resources by session | Select a sandbox or **Other sessions** below the CPU or memory bar to filter the list. Up to five sandboxes using at least 2% each get segments. **Other sessions** groups the rest. **Everything else** includes hidden sandboxes and host processes. **Show all** clears the filter. |
| Ranked list | On wide screens, check the 15-minute trend. **Near limit** starts at 80%. **Throttled** flags CPU throttling above 5%. Open a row to inspect a session or your own Environment. |
| VM memory | The ranking and first line include the VM kernel and cache. The second line and limit bar show usage inside the VM against its kill limit. Its browser counts inside the VM. A separate browser sandbox has its own row. |
| Storage | Inspect data categories, Docker layers, disk limits and kept checkouts. Only super admins see all members' sandbox and storage rows and largest owners. Otherwise you see your own. |

## Limits

For `Cloudfield records this from`, compare only the measured period for
work, waits and PRs. For `This server does not report insights.` or
`This server does not report system stats.`, ask a super admin to update
the server.
