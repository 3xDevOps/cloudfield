# Insights

Open **Insights** in the dashboard sidebar to see the last seven days
of work. A session is one agent working on a task. A workspace groups
the sessions for one repository.

## Understand usage

- **Insights** counts sessions that finished in the last seven days.
  [Cost](#cost) explains which agents report usage.
- **Settings → Usage** shows subscription quota. Check your provider's
  account for actual charges.
- A [workspace budget](teams.md#budgets) checks recorded spend when
  starting new sessions. It does not stop work already running.

On your computer, replace `web` with your workspace name to see reported
usage by member and session.

```sh
cloudfield cost --workspace web --runs
```

## Pricing and limits

Hosted pricing is not published yet. You use your own agent logins
and pay those providers directly.

## What the page shows

The page opens on your active workspace. With two or more workspaces, a
selector in the toolbar switches workspace or shows **All workspaces**. It has
two blocks of tiles, each with a daily chart of how sessions ended:
**My statistics** counts sessions you own, and
**Team statistics** counts every member's; **By member** stacks its chart by
member instead. Below them:

| Section | What it shows |
| --- | --- |
| Sessions completed | How many ended, plus how many failed or were abandoned |
| Success rate | Share of finished sessions that merged a pull request or were marked complete |
| Total tokens used | Tokens across all sessions, and the agent that used the most |
| Finished work | Your sessions that ended in the last 7 days, newest first, up to 50 |
| Last 26 weeks | A heatmap of how many sessions were active each day |
| By workspace, By agent | Sessions launched, finished and failed per workspace, and per agent and model |
| Time | Median and slowest session times, working time, waiting time and your response time |
| Usage | Metered cost and tokens |

Days are counted in your browser's time zone, or UTC if the browser reports
none. The sections below the tiles cover only your sessions.

## Which sessions count

Every session counts on its own, [subsessions](teams.md#subsessions) included. The
count of sessions that need you follows the
[Needs you](failure-handling.md#needs-you) rule.

A session counts on the day it finished, even if it started before the 7 days. A
resumed session is one session: while it is live again it counts in no finished
total, and after it closes again it counts once, on the day of its latest
finish, with that outcome.

How a session ended:

| Counted as | Session |
| --- | --- |
| Completed | `completed` or `merged` |
| Failed | `failed` |
| Abandoned | `abandoned` or `interrupted` |

A session you stop yourself is abandoned.

## Success rate

A session succeeds when its status is `merged`, a pull request it opened is merged, or its owner chose **Mark complete**.

A pull request counts once Cloudfield records it: one opened through
Cloudfield, or one an agent opened with `gh` whose description ends with
`Opened from Cloudfield session <session id>`
([how](coordination.md#native-git-and-pull-requests)). A merge is counted only after
Cloudfield has seen it. Starting a session from an existing PR does not
credit the session with opening or merging it.

On load, the page checks up to 10 open pull requests
from your finished sessions against GitHub, so a pull request merged after its
session finished appears within a moment. An older one can stay `open` until its
session's pull request status is read again. If GitHub cannot be read, the row
shows `Could not refresh this pull request: <error>`.

## Time

Time covers sessions that finished in the period.

- Session time: from the latest start (the resume, for a resumed session) to finish. **Slowest 10% take over** is the 90th
  percentile.
- Agent working: time the agent spent working, including waiting for other
  agents, CI or tools.
- Waiting on you: time a session waited for an answer or an approval.
- Your response time: how long sessions waited for you before working again.

A parent session waiting for its subsessions counts as working, not as waiting
on you.

## Cost

Cost adds up the usage of sessions that finished in the period. These sessions report
cost and tokens:

- Claude Code in Background and Enhanced sessions.
- OpenCode and omp in Enhanced sessions, and in Background sessions over ACP.

Every other session, Standard sessions included, is listed as not reporting tokens, and
its cost is unknown, not zero, so cost and token figures are a floor. When some
sessions are unmetered the page says `at least $X`.

An Enhanced agent reports the running cost of its session. Cloudfield records
what each report adds, with the tokens of that turn. A restored session, a new
session or Claude Code's `/clear` neither counts spend twice nor drops it, and
spend the server had not recorded when it stopped counts with the agent's next
report.

If you [switch agents](enhanced-sessions.md#switch-to-a-different-agent),
**By agent** counts the session and all its reported usage under the last
agent, not separately for each agent.

Spend is attributed to the account that paid. The session's owner decides
which person's statistics it appears in.

A session with no reported cost can still use a paid account. Check the
provider's records before relying on these totals.

## System

The **System** tab shows how busy the server is right now and which sessions use
it. The Activity tab is the 7-day history above; System is live.

- **Time range.** 5m, 15m or 1h in the toolbar scopes the tiles' trends and
  the charts. Beside **Server**, the status reads `Live / every 5 s`,
  `Paused while this tab is hidden`, or the error of the last failed poll; the
  last data stays on screen, dimmed.
- **Tiles.** CPU busy (user, system, I/O wait and steal), memory used,
  the data filesystem, network, running sandboxes, and pressure when the
  kernel reports it. Pressure is the share of the last 10 seconds some task
  waited for CPU, memory or I/O.
- **Resources by session.** One bar splits CPU or memory use. Each of up to
  five sandboxes using at least 2% of the host gets a part; the rest are one
  **Other sessions** part. **Everything else** is host use outside the listed
  sandboxes: the Cloudfield server, Docker, host processes and sandboxes you
  cannot see. Click a sandbox or **Other sessions** in the key under the bar to
  filter the ranked list to it; click again or **Show all** to clear. The list
  ranks every sandbox by use, with its limit, **Near limit** from 80% of that
  limit, **Throttled** when CPU is capped, and a 15-minute trend. A session's
  browser is its own row, with its own limits. A row opens its session, or your
  own Environment.
  With `session-runtime vm`, a sandbox's memory is two figures. The bar,
  the ranking, the trend and the row's first line (`4.8 GB / 30% of host`)
  are what its VM holds of the host's memory, which includes the VM's own
  kernel and file cache. The second line (`2.0 GB of 8.0 GB limit`)
  and the bar are what runs inside the VM, against the limit a process
  there is killed at. A VM session's browser runs inside its VM, so it is
  in both figures.
- **History.** CPU, memory, load average, pressure, network and disk I/O.
- **[Resource map](#resource-map).** Compare CPU, memory and disk use across
  session VMs. A server administrator must turn this on.
- **Storage.** The data filesystem, Cloudfield data by category, Docker storage,
  container writable layers, sessions by size (each sandbox against its
  [disk limit](failure-handling.md#disk-limit-per-session), and the
  checkout kept for a session with no sandbox; admins see every session,
  members their own) and, for admins, the largest storage owners.

The server reads host figures from `/proc` and `/sys` every 5 seconds and
keeps one hour. Sandbox figures come from Docker's per-container stats, and
with `session-runtime vm` from inside each VM and, for the memory it holds
of the host, from its unit's cgroup. They are sampled only while
someone has the System tab open. Admins see every sandbox; members see their
own, and the rest counts toward **Everything else**. The tab reads `This server
does not report system stats. Update the server to see them.` when the server
is too old.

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

With an aggregate team limit and all readings available, **Free** shows the unused
share along the right or bottom edge. Without a limit, above it, or with
missing readings, tile sizes and percentages show shares of measured use.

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

- The page covers the last 7 days. Older sessions appear only in the 26-week
  heatmap.
- Time worked, time waiting and pull requests are recorded only from the day
  your server was upgraded to a version that records them. Earlier sessions are
  left out of those numbers, and the page says
  `Cloudfield records this from <date> on` when only some sessions are measured.
- Deleting a session removes it from these statistics.
- The tiles read `This server does not report insights. Update the server to
  see them.` when the server is too old.
