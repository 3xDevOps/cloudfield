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
selector at the top switches workspace or shows **All workspaces**. It has two
blocks of tiles, each with a daily chart:
**My statistics** counts sessions you own, and
**Team statistics** counts every member's, with each member's color in the
chart. Below them:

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

If a session moved between accounts after a usage limit, its spend counts under
the account that paid. The session's owner decides which person's statistics it
appears in.

A session with no reported cost can still use a paid account. Check the
provider's records before relying on these totals.

## System

The **System** tab shows how busy the server is right now and which sessions use
it. The Activity tab is the 7-day history above; System is live.

- **Time range.** 5m, 15m or 1h scopes the charts. The line beside it reads
  `Live · every 5s`, `Paused while this tab is hidden`, or the error of the
  last failed poll; the last data stays on screen, dimmed.
- **Tiles.** CPU busy (user, system, I/O wait and steal), memory used,
  the data filesystem, network, running sandboxes, and pressure when the
  kernel reports it. Pressure is the share of the last 10 seconds some task
  waited for CPU, memory or I/O.
- **Resources by session.** A donut of CPU or memory use. Each of up to five
  sandboxes using at least 2% of the host gets a slice; the rest are one
  **Other sessions** slice. **Everything else** is host use outside the listed
  sandboxes: the Cloudfield server, Docker, host processes and sandboxes you
  cannot see. Click a slice or its legend entry to filter the ranked list to
  it; click again or **Show all** to clear. The list ranks every sandbox
  by use, with its limit, **near limit** from 80% of that limit, **throttled**
  when CPU is capped, and a 15-minute trend. A session's browser is its own row,
  with its own limits. A row opens its session, or your own Environment.
  With `session-runtime vm`, a sandbox's memory is two figures. The donut,
  the ranking, the trend and the row's first line (`4.8 GB · 30% of host`)
  are what its VM holds of the host's memory, which includes the VM's own
  kernel and file cache. The second line (`2.0 GB of 8.0 GB limit`)
  and the bar are what runs inside the VM, against the limit a process
  there is killed at. A VM session's browser runs inside its VM, so it is
  in both figures.
- **History.** CPU, memory, load average, pressure, network and disk I/O.
- **Resource map.** Off by default: an admin of the server turns it on with
  `sudo cfd-server config set resource-map true` and a restart
  ([install.md](install.md#server-options)). With `session-runtime docker`
  CPU and memory read `This server does not measure it`. Each session VM is a tile sized
  by one resource, chosen with **CPU**, **Memory** or **Disk**: the cores its
  VM used over about the last minute, what its VM holds of the server's
  memory, or its own files and saved memory on disk. Disk leaves out the base
  its checkout disks share and everything outside session VMs, so its total
  is not the filesystem figure under **Storage**. A
  session **asleep in memory** still holds its memory; one **asleep on disk**
  holds none. Where the server limits a resource for all sessions together,
  the whole map is that limit and **Free** is the strip at its right edge, or
  its bottom edge on a narrow screen; with no limit, or over it, the map
  shows use alone and says so. A session that runs subsessions in its own VM
  is split into each subsession, its own **Agent** and **Shared in the VM**,
  which is what the VM uses beyond those. The split is drawn where every part
  has room for its name, and never on a screen narrower than 600 px; the list
  under the map always has it. A tile marked **Held back** reached its CPU
  limit or waited for CPU over the last minute
  ([failure-handling.md](failure-handling.md#a-session-held-back-for-cpu-or-memory)).
  Press a tile for its name and figures in full under the map, where the name
  opens the session. The list under the map has every tile's amount and share.
  A session in a workspace you cannot reach shows its size and, if you can
  see that member, `A session of <name>`; otherwise `A session you cannot
  open`. Its title, state and subsessions are not sent to your browser.
  **Other session VMs** sums spare session VMs and VMs whose session is gone;
  a super admin sees each spare as **Spare session VM**.
  A reading that is missing is never drawn as zero: the list reads `Not
  measured yet` (a VM has fewer than two CPU readings, or the disk check has
  not reached it), `This server does not measure it` (the session runtime
  reports no host figure) or `The last reading failed`, a line says how many
  session VMs are left out of the total, and the total reads `At least` and
  `at most`, as does **Free**, which then has no share. The map reads again every 10 seconds while it is on screen.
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
