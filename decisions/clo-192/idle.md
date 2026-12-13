# CLO-192 part B: why sessions stay alive but untouched for days

Read-only research on `main` at 120f90252 (2026-12-13). No code was changed.

Every claim is marked:

- READ - read from the code or docs at that commit, with `path:line`.
- SEEN - a fact read on the live server and given to this study. The study had no server access.
- GUESS - an inference. The reason is given.

Part A (why sessions use so much disk) is a separate report. Notes that bear on it are in the last section.

## Summary

1. No interactive session ever ends on its own. A success report parks the session as "Finished: review the result" and keeps it live. A merged pull request changes nothing. PR #2667 deleted the only two automatic closes (7 days idle, 24 hours for finished subsessions). So open sessions only pile up: 114 for about 10 people (SEEN).
2. "Open" does three jobs at once: an inbox item (review), a conversation to follow up on, and a holder of a sandbox and checkout. Only **Mark complete** or **Close** frees the resources, and review itself does not need the sandbox.
3. The 48-hour release frees the sandbox but not the session. It often keeps the checkout (11 of 13, SEEN), and nothing ever removes a kept checkout while the session stays open. Several states are exempt from the release altogether, and one failing end can stop it for the whole server.
4. The author of #2667 is right on direction: the sandbox should be disposable, and his release path is the right mechanism. Three things are missing to make that safe and cheap: git work a commit cannot carry must be stored on the server, a resume must be fast and measured, and sessions must close, not only lose their sandbox.
5. Recommended model: release by state, not only by clock. Drop the sandbox about an hour after finish, at merge, and for finished subsessions. Keep sleep for work in progress. Close sessions after merge or long neglect, with notice. Keep the 48-hour release as a safety net with a warning.

## 1. The lifecycle as the code has it

A session has three layers that move separately (READ):

- Stored status: `queued`, `provisioning`, `running`, `needs-attention`, `completed`, `merged`, `abandoned`, `failed`, `interrupted` (`internal/domain/domain.go:64-72`). Only `running` and `needs-attention` are live (`domain.go:111-113`).
- Activity of a live session: `working`, `waiting-agents`, `waiting-ci`, `waiting-tools`, `waiting`, `needs-you`, `finished`, `answered`, `failed`, `disconnected` (`domain.go:121-133`), plus a `review` value and a stall fact.
- Sandbox state: `awake`, `asleep`, `none`, `starting`, `ending`, `releasing` (`internal/protocol/sandbox.go:28-42`).

What a person sees comes from the Needs you rows (`internal/sshd/attention.go:412-579`).

```mermaid
stateDiagram-v2
    direction LR
    [*] --> working : launch
    working --> answered : answered report or turn end
    working --> waiting : waiting report (agents, CI)
    working --> waiting_process : waiting report (process)
    working --> finished : success report
    working --> needs_you : needs-input, blocked, permission card, usage limit
    working --> stuck_turn : turn hangs, message queued behind it
    working --> disconnected : agent session fails or cannot reopen
    working --> ending : Background report, agent exit

    answered --> working : message or mail
    waiting --> working : wake (bounded at 7 days)
    waiting_process --> working : new turn only
    finished --> working : PERSON sends a message
    needs_you --> working : PERSON answers
    stuck_turn --> working : PERSON interrupts
    disconnected --> working : PERSON reopens or resumes

    finished --> ending : PERSON Mark complete or Close
    answered --> ending : PERSON Close
    needs_you --> ending : PERSON Close
    ending --> ending : save or removal fails, retried
    ending --> closed
    closed --> [*]

    note right of finished
        NO EXIT WITHOUT A PERSON.
        48 h release takes the sandbox.
        The session stays open and Finished.
    end note
    note right of needs_you
        NO EXIT WITHOUT A PERSON.
        Released at 48 h, stays open.
    end note
    note right of stuck_turn
        NO EXIT WITHOUT A PERSON.
        Awake. Never sleeps. Never released.
    end note
    note right of waiting_process
        NO EXIT. Awake. Never sleeps.
        Never released, even when stale.
    end note
    note right of disconnected
        NO EXIT WITHOUT A PERSON.
        Awake until the 48 h release.
    end note
    note left of ending
        NO CAP on a failing final save
        for a VM checkout.
    end note
```

The sandbox moves on its own track under every live state:

```mermaid
stateDiagram-v2
    direction LR
    awake --> halted : VM idle 5 min (RAM kept)
    halted --> saved : 1 h (memory file on disk)
    awake --> stopped : Enhanced Claude Code container idle 30 min
    saved --> awake : wake, about 1 s
    halted --> awake : wake, about 20 ms
    stopped --> awake : container start
    saved --> released : 48 h unused, disk pressure, disk limit
    awake --> released : 48 h unused, Free sandbox, disk limit
    released --> awake : message, mail or Resume builds a new sandbox
    released --> released : kept checkout stays, no limit
```

### States, what they hold, and what should end them

| State | What is held | How long sessions sit there | Ends today by | What should end it |
| --- | --- | --- | --- | --- |
| Finished: review the result | Full sandbox, asleep after 5 to 30 min. A saved VM keeps all disks and its memory file | Days. SEEN: about 20 for one member, up to 6 days, two of about 45 G | A person: Mark complete, Close, or a new message. The 48 h release takes the sandbox only | Release about 1 h after the report. Close some days after merge or neglect, with notice |
| Finished subsession | Same. Shown in no Needs you list | Until the parent is closed by a person | Parent cancel, parent close by a person. 48 h release takes the sandbox only | Release soon after its report reaches the parent. Close when the parent finishes |
| Answered, or turn ended with no report | Sandbox, asleep | Until someone writes | New turn, or a person closes. 48 h release | 48 h release as today |
| Waiting on agents, CI, or `--until` | Sandbox, asleep | Up to 7 days, the wait bound | The wake. 48 h release | As today |
| Waiting on a process | Awake sandbox with RAM. Never sleeps, never released, even stale | No bound | A new turn or a person | Expire a stale process wait, then normal rules |
| Needs input, blocked | Sandbox, asleep. A pending permission card keeps it awake with RAM | SEEN: a day and more | A person. 48 h release | Drop saved memory at 1 h. Release at about 24 h |
| Owner question with a default | Sandbox, by normal idle rules | At most 24 h, the deadline bound | The default fires and wakes the agent | Works as intended |
| Stalled: message behind a turn | Awake sandbox with RAM. Never released | No bound. SEEN: 23 h | Only a person's interrupt | Interrupt after a fixed time, tell the person |
| Disconnected | Awake sandbox with RAM. Never sleeps | Until 48 h, again after each restart | A person. 48 h release | One automatic rebuild. If it fails, release and say so |
| Ending, final save fails | Whole sandbox on a VM checkout | No bound. SEEN: 39 tries | A person deletes the session | After the retries, remove the VM, keep the checkout disk, tell the person |
| Released (no sandbox) | Nothing, or a kept checkout with no limit | Forever. The session stays open | A person closes | Close by rule. Carry git work as refs so a kept checkout is rare |
| Paused by a person, usage limit | Awake sandbox with RAM | Until 48 h | A person. 48 h release | Sleep like any idle session |
| Standard session in a container | Running container. Never sleeps | Until 48 h | 48 h release | 48 h release, or sooner by state |
| Spare | A halted VM, 1.3 to 1.5 GB RAM | At most 8 h | Claim, age, pressure | Nothing to change |

## 2. Why sessions stay alive: the causes, in order

### Cause 1 - nothing ends an interactive session (sure: READ)

- A success report does not end an interactive session. "FinishReported settles an interactive run at its turn boundary without ending its execution lifetime. Background runs retain automatic completion." (`internal/scheduler/reported.go:212-215`, branch at `:232-233`). The session stays `needs-attention`, activity `finished`, review `ready`. The sandbox is untouched (`reported.go:333-353`).
- The stated reason is from PR #300: reports "ended interactive sessions before developers could follow up". So the sandbox is kept for one purpose only: a possible follow-up message to the same live agent.
- Nothing happens when the pull request merges or closes. `merged` is written only by a person's close (`internal/sshd/handlers.go:839`, `internal/scheduler/steer.go:1170`). A merge only sends mail to a session that registered a `--until pr:...:merged` wait (`internal/watch/wait_pr.go:86-91`). There is no close-on-merge setting.
- PR #2667 deleted `internal/scheduler/idle_close.go`: `idleCloseAfter = 7 * 24h` closed any idle interactive session, and `finishedCloseAfter = 24h` closed a finished attached subsession (`git show 25d3da209^:internal/scheduler/idle_close.go`). No automatic close of an interactive session is left on `main`. `docs/failure-handling.md:3040-3042` still mentions those closes and is now wrong.
- "reconnecting sessions" at restart counts every open row, released ones included (`internal/scheduler/recovery.go:77-91`). So 114 (SEEN) is open sessions, about 11 per person. GUESS: before #2667 nearly all of them held a sandbox, since nothing but a 7-day clock, disk pressure or a person freed one.

### Cause 2 - "open" does three jobs, and only a person's click frees the resources (sure: READ)

- **Mark complete** clears the inbox item and also runs the full close: commit, publish, remove the sandbox, remove or keep the checkout (`internal/scheduler/review.go:81-102`, `end_job.go:217-351`). "Review later" and "Not yet" change the review field only and free nothing (`review.go:60-70`). So yes: mark reviewed does two jobs.
- The dashboard offers Mark complete only after the result has been opened (`web/src` `commands.ts:394-412`). Free sandbox is in the More menu.
- Review does not need the sandbox. The Changes diff falls back to recorded snapshots (`internal/gitengine` `patch.go:57`). The Terminal view replays recorded output (`docs/terminal.md:150-157`). Pull request state comes from the record and GitHub. Only browsing whole files needs the checkout, and editing needs a sandbox.
- No rule moves a finished session to closed. A message or mail can start a new turn, which is not an end.
- So a finished session holds a full sandbox while it waits for a click that most people never make. SEEN: about 20 such sessions for one member, and the two largest sandboxes on the server.

### Cause 3 - a release is not an end, and it leaves a checkout that nothing removes (sure: READ; the reason for 11 of 13 is a GUESS)

- A release keeps the session open with its status (`release_idle.go:21-23`). The session stays "Finished" with no end date.
- A checkout is kept when it holds work a commit cannot carry: a local branch other than HEAD's, a stash, a linked worktree, a merge or rebase in progress, nested repository commits, a failed final commit, or a check that could not run (`internal/gitengine/uncarried.go:26-34, 60-192`, `internal/scheduler/kept_checkout.go:112-170`).
- For an open session the kept checkout is never removed. The hourly pass returns early: "An open session's checkout holds work no end has committed yet" (`kept_checkout.go:285-289`). Disk cleanup never deletes it (`docs/failure-handling.md:517-518`). There is no age or size limit.
- SEEN: 11 of the first 13 releases kept the checkout. GUESS at the reason: the workspace repository mirrors only the base branch (`internal/gitengine/mirror.go:601`), so any other local branch an agent made or fetched counts as work only the checkout holds. Agents also make linked worktrees. Confirming needs the `uncarried` files on the server.
- So "remove the sandbox, keep the branch" is not what happens in most cases today. The VM goes. A per-session checkout disk stays, with no end.

### Cause 4 - subsessions have no end of their own (sure: READ)

- An interactive child's success, failure or blocked report does not end it (`reported.go:232`, `335-353`).
- A child ends only by: the parent agent's cancel, a person closing the parent, the parent being killed or failing, or a person ending the child (`internal/children/dispatch.go:345-406`, `internal/scheduler/review.go:34-42`).
- A parent's own success report closes nothing. It is not a terminal status, so its children are not selected (`internal/store/children.go:193-205`). A merge of the child's work closes nothing.
- A finished attached child appears in no Needs you list (`internal/sshd/attention.go:553-555, 568-569`). Nobody is asked to end it.
- `child_max_live` counts only children working right now (`internal/store/children.go:93-98`). Finished children never push a lead to clean up.
- Four ways a child is orphaned:
  1. The parent finished and nobody reviewed it. Its children stay open and hidden.
  2. The parent ended `completed` by agent exit with no success report. It is in nobody's list. Only a person's Close ends its children. (Moderate confidence on one step, `internal/store/runs.go:798`.)
  3. The parent waits on a quiet child and both are released at 48 hours. Idle notices are stored and start no sandbox. Both stay open forever.
  4. A blocked child, or one at its disk limit. The parent hears once. Nothing ends it.
- Before #2667 a finished child closed after 24 hours. Now it holds its sandbox for 48 hours and then stays open for good.

### Cause 5 - some states are exempt from every automatic rule (sure: READ)

`agentAtWork` (`internal/scheduler/last_used.go:51-72`) reads as true for a turn in flight, a queued prompt, activity `waiting-tools`, a background task, a working subagent and a pending wakeup. `flushLastUsed` then sets last use to now on every pass (`last_used.go:98-106`). Such a session never reaches 48 hours, never sleeps on idle (`sleep.go:790-801, 833-846`), and **Free sandbox** is refused. Only the disk limit or host memory pressure can still act on it.

- **The stalled turn.** A stall is shown after 30 minutes (`internal/scheduler/owed_wake.go:29, 189-223`). The server does nothing else. There is no turn timeout and no automatic interrupt. The only caller of interrupt is a person's request. SEEN: 23 hours.
- **A stale process wait.** A `waiting --for process` report sets `waiting-tools`. When it goes stale it keeps that activity (`internal/scheduler/activity.go:39, 458-460`). Nothing reads the process. GUESS: this holds even after the process died.
- **The final save that fails forever.** `captureRetained` (`internal/scheduler/evidence.go:678-737`) waits 15 minutes doubling to 6 hours. After 6 counted failures a server-side checkout is waived and the sandbox goes. A VM checkout keeps the whole sandbox "until the session is deleted" (`state.go:131`, `evidence.go:724-727`). Kill does not skip the save. The release and Free sandbox refuse it as "an end under way" (`release_idle.go:152-163`). GUESS: 39 tries is about 9 days at the 6-hour ceiling.
- **One failing end can stop every release.** `releaseIdle` starts no idle release while any end waits or runs (`release_idle.go:204-234`). A removal that fails is retried at every poll (`end_job.go:674`). GUESS: on the live server the 39-times failing save may be slowing or stopping the 48-hour rule. This needs a server check (see open questions).

### Cause 6 - states that hold RAM until the 48-hour mark (sure: READ)

These never sleep, so they hold a running sandbox for up to 48 hours:

- A disconnected Enhanced session: "the agent session is not open" counts as busy (`sleep.go:834-836`). The failure is recorded once (`acp_driver.go:1872`). There is no retry and no rebuild. Each restart repeats it (SEEN).
- A pending permission card or question card (`sleep.go:818-819, 840`).
- A person's pause and a usage limit (`sleep.go:814, 816`).
- A Standard session in a container (`sleep.go:896`, `sleep.go:676-678`).

### Cause 7 - there is no tier between "asleep with everything" and "released" (sure: READ)

- A VM halts in memory after 5 minutes and is saved to disk after 1 hour (`sleep.go:27-31`). From hour 1 to hour 48 it keeps every disk and its memory file. Nothing moves it further except disk pressure (`reclaim.go:206-222`).
- A release removes everything, or everything but the checkout. No tier keeps the work and drops the rebuildable parts.
- Rebuildable: root disk layer, cache disk, browser disk, swap, saved memory. Not rebuildable: checkout disk, state disk (agent conversation data, 1 GiB, already outlives the VM), an Isolated home's layer on the data disk.

### Not a cause - spares and owner questions (sure: READ)

- Spares are capped at 12 per member and 16 per server, and removed after 8 hours by a sweep that runs at most once a minute (`internal/scheduler/spare.go:27-38, 766-787`). They are the first thing freed under pressure (`reclaim.go:96-100`). Each holds 1.3 to 1.5 GB of memory (`spare.go:40-45`).
- An owner question has a deadline of 5 to 1440 minutes, default 120. At the deadline the default is applied and the agent is woken (`internal/coord/questions.go:450-498`). This works. A needs-input or blocked report has no deadline.
- A `waiting --until` wait expires after 7 days and wakes the agent (`internal/watch/wait.go:21-24`).

## 3. What other systems do

Sources are official pages, fetched 2026-12-13. Numbers not found on an official page are left out.

| System | On idle | What survives | Deleted for good |
| --- | --- | --- | --- |
| GitHub Codespaces | Stop at 30 min (5 to 240) | Disk | 30 days stopped, email 1 day before, "Expiring in N days" in the list |
| Gitpod / Ona | Stop at 30 min | `/workspace` only | 14 days, 28 with unpushed changes. Pin exempts |
| Daytona | Stop at 15 min, archive after 7 days | Filesystem | Off by default |
| OpenAI Codex cloud | New container per task | Cached up to 12 h | With the cache |
| Claude Code on the web | VM reclaimed after inactivity | Conversation. Fresh VM on reopen | By the user |
| Copilot coding agent | Runner per task, 59 min cap | The pull request | With the task |
| E2B | Kill at timeout by default, or pause | Pause keeps disk and memory | Optional retention |
| Modal | 5 min default timeout | Snapshots | At timeout |

Links: [Codespaces timeout](https://docs.github.com/en/codespaces/setting-your-user-preferences/setting-your-timeout-period-for-github-codespaces), [Codespaces deletion](https://docs.github.com/en/codespaces/setting-your-user-preferences/configuring-automatic-deletion-of-your-codespaces), [Ona workspace lifecycle](https://ona.com/docs/configure/workspaces/workspace-lifecycle), [Daytona persistence](https://www.daytona.io/docs/en/persistence.md), [Codex cloud environments](https://developers.openai.com/codex/cloud/environments), [Claude Code on the web](https://code.claude.com/docs/en/claude-code-on-the-web), [Copilot coding agent](https://docs.github.com/en/copilot/concepts/agents/coding-agent/about-coding-agent), [E2B persistence](https://docs.e2b.dev/sandbox/persistence), [Modal sandboxes](https://modal.com/docs/guide/sandbox).

Patterns:

- Two families. Remote development environments stop on idle within minutes and keep the disk, then delete after 14 to 30 days with a warning. Agent products rebuild a disposable sandbox per task from a setup script or snapshot plus the git branch, with at most a short cache.
- None of them ties deletion to a merge.
- The claim "the industry deletes the sandbox and keeps the work, for example after 48 hours" is right for agent products, and they delete sooner than 48 hours. It is not right for development environments: those keep the disk for weeks. No system read uses 48 hours.
- Cloudfield is both. A session is an agent task, but a person can also sit in its terminal with a dev server running. The model below treats the two cases differently.

## 4. Should sandboxes be ephemeral by design?

Three models.

### (a) Today: long-lived sandbox with sleep, plus the 48-hour release and the 32 GiB limit

- A person loses nothing for 48 hours. A wake takes 20 ms from memory and about 1 s from a saved VM (`docs/failure-handling.md:2193-2199, 2283-2291`).
- The server holds, per session: every disk and a memory file for 48 hours, then often a kept checkout with no end, and an open row forever.
- Disk scales with the number of sessions opened in two days, whether or not anyone will touch them again. Finished work costs the same as work in progress.
- Nothing changes in the product. The causes above stay.

### (b) Fully ephemeral: drop the sandbox at finish or on short idle, re-create on demand

- The server holds, per idle session: the branch, the diff history, the transcript, a 1 GiB state disk. Close to nothing.
- A person waits for a cold start on every return. The docs give about 9 s for a production launch (`docs/enhanced-sessions.md:390-396`), plus the workspace setup script, which has no time limit (`docs/environments.md:876-878`). A resume never takes a spare: `claimFor` has one caller, the launch (`internal/scheduler/launch.go:379`). Nobody has measured a resume on production (PR #2667 says so).
- A person loses, at every drop: running processes, dev servers and port forwards, `/tmp`, nested Docker data, files git ignores (`.env`, `node_modules`, build output), packages installed by hand, the session's cache layer (`docs/failure-handling.md:2507-2509`).
- Three things break if this is done on short idle for work in progress:
  - Dev servers and `docker compose` stacks, which survive a VM sleep today (`docs/failure-handling.md:2226-2229`).
  - Every mail or `--until` wake becomes a full rebuild instead of a 1 s wake.
  - Standard sessions of agents with no resume command get a shell, not their conversation (`docs/failure-handling.md:3332-3338`). Agents that report no status would be dropped mid-work.
- An Enhanced conversation is restored through the agent. If the agent refuses, the session waits for a person (`internal/scheduler/acp_conversation.go:32-60`). More drops mean more chances of that.

### (c) Middle: ephemeral by state

- Keep sleep, as today, while work is in progress or a person was recently there. Processes and dev servers matter then.
- Drop the sandbox by rule at the moments when nothing in it is needed: after finish, at merge, for a finished subsession, and after a long wait on a person.
- Add one tier: after 1 hour asleep, a session that waits on a person drops its saved memory and keeps its disks.
- The server holds, per session: a full sandbox only while work is live. About an hour after finish it holds what (b) holds.

### Recommendation: (c), built from the parts of (b) that already exist

Where the author of #2667 is right:

- The sandbox should be disposable. Background sessions already work this way (`docs/enhanced-sessions.md:1310-1317`).
- His release path is the right mechanism. It commits, publishes, removes the sandbox, keeps the conversation, and a message or Resume builds a new one (`end_job.go:232-351`, `sleep.go:347-351`). It should be reused, not replaced.
- A long-lived sandbox as the default is the reason disk fills.

Where the current design falls short of his own model:

- "We nuke the sandbox but keep the branch" is not true in most cases. 11 of 13 releases kept a checkout disk (SEEN), and that disk has no end.
- "They can just spin up a new sandbox" is unmeasured, never uses a spare, and reruns the setup script.
- The trigger is one clock. 48 hours is far too long for a finished session, which needs no sandbox one hour later. It is a fair default for work a person left mid-way.
- Deleting the sandbox does not end the session. The count of open sessions still only grows.
- Some sessions are exempt, so the rule does not reach the worst cases.

Why not pure (b): it makes people pay a cold start and lose dev servers during live work, to save disk that live work is entitled to. The waste is in finished and abandoned sessions. Model (c) removes that waste and keeps the fast wake where it is used.

## 5. A concrete proposal to build from

### What must live outside the sandbox

| Item | Today | Change |
| --- | --- | --- |
| Committed work | Published branch | None |
| Local branches, stashes, linked worktree heads, nested repository commits | Force a kept checkout | Publish them at release into a per-session ref namespace on the server, beside the existing `refs/aether/sessions/<run-id>` (`internal/gitengine/history_share.go:21`). Restore them in the new checkout. A linked worktree's uncommitted files get a `wip:` commit, as the main checkout does |
| A merge or rebase in progress, a failed commit, an unreadable disk | Kept checkout | Still a kept checkout. Shown under Needs you with its size. Given an age limit with a warning (owner decision) |
| Conversation | Agent files in the home, state disk, transcript | None |
| Packages and ignored files | Setup script, Save environment, `~/.local` | Tell the agent at start that the sandbox is disposable and the setup script is where installs belong |
| Caches | Member cache pool, promoted in some cases only | Promote at a release where it is safe |
| Processes, `/tmp`, nested Docker | Lost | Lost, and said so before the release |

### When the sandbox goes

| Moment | Rule | Default | Why |
| --- | --- | --- | --- |
| Interactive success report | Release after a grace with no use | 1 hour | Covers the follow-up that PR #300 protected. It is the point where a VM would be saved to disk anyway, so no memory file is written for a finished session |
| Subsession success report | Release once the parent has read the report | 15 minutes | The parent fetches the branch, not the sandbox |
| Pull request merged, and the session's head is inside the merged commit in every repository | Release at once | 0 | The work is in the base branch. A closed, unmerged pull request triggers nothing |
| Needs input, blocked, permission card | Drop saved memory at 1 hour. Release at 24 hours | 1 h and 24 h | A day-old question does not need a warm VM |
| Paused, usage limit, disconnected | Let them sleep like any idle session | 5 to 30 min | No reason to hold RAM |
| Everything else idle | The existing release | 48 hours | Work in progress, dev servers |

A use during the grace (a message, typing, a port forward with traffic) restarts it, by the existing last-use clock (`last_used.go`). A "Keep sandbox" hold lets a person opt a session out for a set time.

### When the session itself closes

| Moment | Rule | Default |
| --- | --- | --- |
| Pull request merged, head inside the merge, the existing close check clean (no unread mail, no waiter, no other open pull request) | Close the session and its subsessions, with a notice first. A message before the close cancels it | 24 hours after merge |
| Parent reports success | Close its finished subsessions | At once |
| Parent ends in any way | Close its remaining subsessions | At once |
| Finished and not reviewed | Close with a notice. "Review later" extends | 14 days |
| Open with no sandbox and no use | Close with a notice | 30 days |

A closed session stays resumable, as today (`resume_session.go:128-138`). Closing costs a person nothing but a row in a list.

"Mark complete" then does one job: it clears the inbox item. Resources are already free by then.

### Limits for the exempt states

| State | Rule | Default |
| --- | --- | --- |
| One end keeps failing | Do not block other sessions' releases on it. Do this first: every timer below inherits the same queue | - |
| Turn in flight with no progress | Interrupt, tell the agent and the person it was interrupted, then deliver the queued message. Without a queued message: stop counting the turn as use, so the idle rule applies | 2 hours without progress |
| Stale process wait | Stop counting it as use once stale. It is not proof the process ended, so only the idle clock starts | The existing stale threshold |
| Final save keeps failing | Make the sweep honor the retry pause. Then, once the checkout disk is known to hold the work, use the existing no-boot exit: remove the VM, keep the checkout disk, tell the person (`end_job.go:578-585`) | After the 6 counted tries |
| Disconnected after a restart | Rebuild the sandbox once on its own. If that fails, release it and say why | One try |

### How a resume gets fast

1. Measure it on production first. This number decides how short the graces can be.
2. Let a resume claim a spare where the launch would (same workspace, agent, account) and switch it to the session's branch.
3. Keep the result of the setup script, as Save environment does, so a rebuild does not rerun it.

### What people are told

- At finish: "This sandbox is freed in 1 hour. Your work is on branch X." With a Keep button.
- Before any timed release or close: a line in the session and under Needs you, 24 hours ahead for the long timers.
- At release: the existing timeline note, which already names what was not kept (`release_idle.go:32-45`).
- In the session list: a small mark for "no sandbox", so a released session does not look broken.

### Order of work, by benefit and risk

| # | Fix | Benefit | Risk | Size |
| --- | --- | --- | --- | --- |
| 1 | Limits for the exempt states: stalled turn, stale process wait, failing save fallback, failing end no longer blocks releases | High. These are unbounded holds, and one of them may be stopping the 48-hour rule today | Low. Each is a bounded rule with a notice. The interrupt is the one to test with care | Small, 1 or 2 pull requests |
| 2 | Make `subsession fetch` work on a released child. Then close subsessions when the parent finishes or ends, and release a finished subsession after 15 minutes | High. Leads start many, and nobody is asked to end them | Low to medium. Restores a rule that existed until 2026-12-13, at a better moment. The fetch fix must land first | Small |
| 3 | Release 1 hour after an interactive success report | Highest single effect on disk: the largest idle group, and the two largest sandboxes | Medium. A late follow-up pays a cold start. A quiet dev server or shell process dies. Pull request comments are not readable without a sandbox. Do after the measure in 7, with the Keep hold | Small. One more trigger on the existing release |
| 4 | Carry branches, stashes and worktree heads as server refs. Age limit and notice for what is still kept | High. Turns 11 of 13 kept checkouts into none. Without it, 3 frees VMs but not checkouts | Medium to high. It moves real work. Needs careful restore tests | Medium to large |
| 5 | Release at merge, close 24 hours after merge, close after 14 days unreviewed and 30 days unused | High for the count of open sessions | Medium. A wrong close surprises people. Notices and resume soften it | Medium |
| 6 | Let pause, usage limit, permission card and disconnected sessions sleep. Drop saved memory at 1 hour for sessions waiting on a person | Medium. Frees RAM and memory files | Low | Small |
| 7 | Measure resume time. Let a resume claim a spare. Keep the setup script's result | Makes 3 and 5 cheap for people | Low to medium | Medium |
| 8 | Split "Mark complete" into an inbox action only. Show Free sandbox and Close beside the review row | Clarity | Low | Small, dashboard |

Fix 1 comes first because it is safe and removes holds no clock reaches. Fixes 3 and 4 give the most disk back and should ship close together.

## 6. What the 48-hour release should become

- **Keep it, as the safety net.** Once the state rules exist, it catches what they miss: sessions that report nothing, Standard agents with no status reporting, work a person left mid-way.
- **Default: stay at 48 hours.** Do not shorten it to fix finished sessions. That punishes work in progress for a problem that finish, merge and subsession rules solve directly. Review the number once the state rules are live and the resume time is known.
- **Warning: add one.** Today a release comes with no notice ahead. Show "sandbox freed in 24 hours" in the session and under Needs you, with a Keep button that holds for a set time.
- **Switch: keep `--run-release-after`** (0 for never). Add the per-session Keep hold. The state graces should be separate settings, not the same clock.
- **What it removes: the same as today, but less is lost.** With fix 4 a release keeps a checkout only for a merge or rebase in progress or a failed commit.
- **Fix its blind spots.** It must reach a stalled turn and a stale process wait, and must not stop when another session's end fails (fix 1).

## 7. Open questions

For the server (facts this study could not read):

1. Did the 48-hour release go on after the first 13, or is it held up by the session whose save has failed 39 times? Look for releases logged after 2026-12-13 14:17Z and for an end that stays due.
2. For the 11 kept checkouts: which reasons are in their `uncarried` files (local branch, linked worktree, stash, other)? This decides how much fix 4 gives.
3. How long does a Resume of a released session take on the live server, with and without the setup script?
4. Of the 114 open sessions: how many per state (finished, answered, waiting, needs-you, released), how many are subsessions, and how many have a merged pull request?
5. Does the server run VMs with checkout disks, or virtio-fs shares? A VM with a share cannot be saved (`internal/runtime/vm/save.go:75-81`) and would hold RAM until 48 hours.

For the owner:

1. Is a 1-hour grace after finish acceptable, given a late follow-up then costs a cold start?
2. May a session close on its own after merge or neglect, given it stays resumable?
3. May a kept checkout that holds uncarried work ever be deleted by age, after a warning? If not, it needs a visible list and a size limit instead.
4. Which Standard agents must keep a long-lived sandbox because they cannot resume a conversation?

## 8. Notes for part A (disk)

- "Worktrees" in the dashboard is all of `<data dir>/checkouts/`: live checkout disks, kept checkouts, and every session's diff history, which stays until the session is deleted (`internal/disk/disk.go:203-207, 333-338`).
- "VMs" also counts base images, shared checkout bases and member cache pools (`internal/disk/disk.go:220-224, 353-387`). A member's pool can reach 3 copies of 20 GiB (`docs/environments.md:652-654`). GUESS: up to about 600 GiB for 10 members, outside the per-session limit.
- A sandbox already over 32 GiB when first measured keeps an allowance and is removed only if it grows, or at its next sleep (`internal/scheduler/disk_limit.go:182-190`). GUESS: a 45 G finished session that is already asleep is not removed by the limit. The 48-hour release would take it.
- A VM that woke from a save keeps its memory file on disk while it runs, and cleanup cannot free it (`docs/failure-handling.md:2293-2297`).
- A saved VM keeps its memory file and every disk from hour 1 to hour 48.
- Releases run one at a time, and none while any end runs or waits (`release_idle.go:204-234`).

## 9. How this was checked, and what the challenge changed

- Eight researchers read the code by area. The lead re-read the central lines directly: `reported.go:212-233`, `last_used.go:45-110`, `release_idle.go:150-260`, `kept_checkout.go:270-300`, `evidence.go:670-740`, the sleep rules in `sleep.go`, and the fetch path in `internal/children/agent.go:410-440`.
- A reviewer from another model family (Codex, gpt-6.3-astra) was asked to refute the three top conclusions from the code. Nothing was run. Its verdicts:

| Conclusion | Verdict | What changed in this report |
| --- | --- | --- |
| A success report does not end an interactive session | Confirmed | - |
| No merge or close hook ends or releases a session | Confirmed, none found | - |
| No age-based close is left since #2667 | Confirmed. A sandbox that exits or vanishes can still end a session (`supervise.go:153-203`) | Wording: "no rule closes it", not "nothing can end it" |
| Only a person moves a finished session | Partly wrong. Mail can start a turn (`acp_session.go:575-639`), and a parent agent can cancel a child | Section 1 and cause 1 say "no exit to closed without a person". A new turn is not an end |
| A kept checkout of an open session is never removed | Partly. No sweep removes it. A resume reuses it, and a later release removes it if the uncarried work is gone by then. Discard is not offered for a released open session (`kept_checkout.go:314-336`) | Cause 3 holds. The person has no button for it either |
| Working states are never released | Partly. The idle rule and Free sandbox never reach them. The disk limit can still release a working session, and memory pressure can save a working VM (`disk_limit.go:150-170`, `vm_memory.go:317-350`) | "Never released by the idle rule" |
| A failing final save keeps a VM sandbox | Confirmed in substance. The sweep retries at every poll without checking the pause, and a later success frees it (`supervise.go:206-232`) | Fix 1: repair the retry gate first |
| One failing end starves every timed release | Confirmed (`end_job.go:672-675`, `drain.go:64-78`, `release_idle.go:201-237`) | Moved to the top of fix 1 |
| Review needs no sandbox | Partly. Pull request comments are not available without one (`internal/sshd/runrepo.go:480-511`) | Added to the risks of fix 3 |
| Release 1 hour after finish | Challenged. A quiet dev server, shell processes, development terminals and captures die at the release (`end_job.go:404-413`, `development_lifecycle.go:88-101`) | The grace restarts on use, there is a Keep hold, and the notice at finish names the time |
| Carry git work as refs | Partly. Every stash entry and branch tip can be carried. Dirty linked worktrees, nested changes and operations in progress cannot. A warning plus age cannot prove a discard is safe | Fix 4 keeps a checkout for those, and deletion by age stays an owner decision |
| Close after merge | Challenged. "Closed" can mean unmerged. A merge can predate newer commits, or cover one repository of several | The merge rule below requires the session's head to be in the merged commit, in every repository, and reuses the close check (`internal/sshd/close_check.go:103-218`) |
| Interrupt a stalled turn | Partly. An interrupt lets queued prompts run on partial work (`internal/acphost/session.go:644-653`). A stale process wait is not proof the process ended | The stall rule tells the agent it was interrupted. A stale wait only stops counting as use |

The challenge also found one fault that exists today and gets worse with any shorter release:

- **A parent cannot fetch a released child.** A released child is still live. `subsession fetch` then calls `PublishRunBranch`, which needs the checkout and fails before the saved branch is read (`internal/children/agent.go:427-431`, `internal/gitengine/engine.go:575-587`). Only an ended child takes the path that tolerates a missing checkout. Read from code by the challenger and the lead; not run. Since #2667 this can already happen to any child idle for 48 hours. It must be fixed before fix 2.
- A Standard `pi` session has no resume command, so after a release it cannot wake for mail and Resume lands in a shell (`internal/harness/harness.go:600-632`, `terminal_agent.go:33-45`).
