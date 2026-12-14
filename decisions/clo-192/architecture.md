# CLO-192 C - Session VM architecture: a disposable sandbox under a durable session

For Varsh and his co-founder, to decide in one sitting. Read-only work on `main` at c3dc4d59d (2026-12-13). No code changed.

How to read the sources:

- `path:line` is code or docs at that commit. Go paths are relative to `internal/` unless they start with `docs/` or `cmd/`.
- **[disk]** is the disk report (`cloudfield/clo-192-disk`, c119e6e99). **[idle]** is the lifecycle report (`cloudfield/clo-192-idle-research`, 43df078f9). **[server]** is the live server reading of 2026-12-13 about 23:50Z.
- **guess** is an inference of mine, with its reason. **Not measured** means nobody has the number.

Words: a **session** is the row a person sees, with its conversation and branch. A **sandbox** is the VM that runs it. **Release** removes the sandbox and keeps the session open. **Close** ends the session; it stays resumable.

## 1. The proposal on one page

1. A session is durable. Its sandbox is disposable. The rule that makes this true: nothing a person cannot rebuild may live only inside the VM folder.
2. What a person cannot rebuild is small, and it moves out: git work goes to refs on the server, a short keep-list of ignored files (`.env`) goes with it, agent databases stay on the 1 GiB state disk, the home stays where it is.
3. What is left in the VM folder is rebuildable: root layer, scratch (`/tmp`, nested Docker, swap), cache layer, saved RAM. It all goes at release. No exceptions, so no accounting arguments.
4. A new sandbox must be cheap. One **prebuild per workspace**, made at the base branch head by a job no person or agent steers, produces three read-only inputs: the environment with the setup script already run, the checkout with dependencies installed, and a warm build cache. Every sandbox is thin layers over those.
5. Sessions stop publishing their caches. The prebuild is the only writer of anything shared. That ends the 14 GB private cache layers and removes the one path by which one session's output reaches another.
6. Sleep stays as it is: pause in RAM at 5 minutes, save to disk at 1 hour. These tiers are fast and measured. They are for work in progress.
7. Release happens by state, not only by clock: 1 hour after a session reports finished, soon after a subsession reports, at merge. The 48-hour clock stays as the net for everything else, with a warning and a Keep button.
8. The 32 GiB limit stops removing sandboxes from working sessions. Each disk gets a budget, a session is charged only for its own bytes, and at the limit the sandbox is frozen and the person is asked.
9. A released session holds nothing on the machine that ran it. In the hosted fleet that makes release the way to move a session and drain a machine. Every shared store is keyed by a team id the fleet assigns.
10. Before building the large parts, measure five numbers (section 10). The first is how long a resume of a released session takes today. Nobody knows.

### Score against the four goals

| Goal | Today | Proposal |
| --- | --- | --- |
| Disk | 440 GB in 112 VM folders, 3.9 GB mean, two at 44 to 46 GB, both finished the day before [server][disk]. A finished session holds every disk for 48 h. After release 11 of 13 kept a checkout disk with no end [idle]. Shared images 141 GB, of which cache pools 37 GB [server] | A VM folder exists only while a session is awake, paused, or saved and inside its grace. Target 1 to 3 GiB private per live sandbox with warm inputs ([disk], a budget, not a measurement). After release: 0 in the VM folder, a state disk of at most 1 GiB, and refs. **Guess**: the 440 GB pool falls to roughly 60 to 120 GB at the same load (20 to 30 sessions in use within the hour, at today's 4 GB mean). Not measured |
| UX | Nothing is lost for 48 h. Then, with no warning, processes, `/tmp`, ignored files and hand-installed packages go (release_idle.go:32-45). A resume reruns the setup script and has never been timed [idle] | A follow-up within an hour of finishing is instant, as today. After that a resume builds a new sandbox from the prebuild. `.env` and other keep-list files come back. A warning comes before every timed release, with Keep. Dev servers and nested Docker data are still lost at release, and the person is told. Resume time: **not measured**, target under 15 s |
| RAM | Awake idle and paused: about 1.3 to 1.5 GB per VM (production, one spare, docs/enhanced-sessions.md:369-371). Saved and released: 0. Six states never sleep and hold RAM for up to 48 h or without bound (section 5). Working RAM per session: not measured | The same tiers and the same per-VM cost. The gain is from making the six states sleep, and from release ending the 48 h tail. Paused RAM is already soft: the memory guard saves paused VMs first (scheduler/vm_memory.go:274-282) |
| Sleep and wake | Pause to awake: 13 to 24 ms on a test host, 0.14 s on production. Saved to awake: 0.2 to 3.4 s. Released to awake: not measured; a production launch is about 9 s before any setup script (section 4) | Pause and saved tiers unchanged. Released to awake is the tier this proposal has to make good: prebuild first, a spare for a resume later if the measurement says it is needed |

## 2. Storage layout

### What a session VM has today

Every row is from code. `<vm>` is `<data>/vm/<run-id>/`, which a release deletes whole (runtime/vm/lifecycle.go:574-640).

| Disk or mount | Guest path | Holds | Private or shared | Survives release | Size today |
| --- | --- | --- | --- | --- | --- |
| `<vm>/root.img`, qcow2 over a base image | `/` | System packages, setup script result (runtime/vm/engine.go:869-875) | Private layer. Base shared per image; a saved environment is per member (scheduler/environment_save.go:80-111) | No | 64 GiB virtual (vmimage/store.go:32-35). Under 1 GB used in the two largest [server] |
| `<vm>/data.img`, raw | `/tmp`, `/var/lib/docker`, swap, guest git store, an Isolated home's writes (runtime/vm/share.go:62-64,118-120; guest/helper/swap_linux.go:17-18) | Scratch | Private | No | 16 GiB + swap for new sessions, 32 GiB before #2671 (runtime/vm/engine.go:60-66). 28 to 30 GB allocated in the two largest [server] |
| `<vm>/cache.img`, qcow2 over the member's pool | `/aether-cache` | Go build and module caches, npm, pnpm, yarn, bun, pip, uv (scheduler/environment.go:641-658) | Private layer over a **per-member** pool; no workspace in the key (runtime/vm/home.go:51-56) | No. Published to the pool only at a clean power-off, if five conditions hold (runtime/vm/home.go:58-85; vmimage/cache.go:137-171,274-283) | 32 GiB virtual (vmimage/cache.go:18-20). 14 GB private in the two largest [server] |
| `<vm>/snapshot/` | - | Saved RAM | Private | No | 1.0 to 1.2 GB in the two largest [server] |
| `<vm>/browser.img`, `helper.img`, `program-*.img` | Read-only | Browser, guest helper, agent program | Shared by hard link | No (links) | Bases only |
| `<data>/checkouts/<run-id>/disk.qcow2` over a prepared checkout | `/workspace` | Working tree, the whole `.git`, ignored files, `node_modules` (gitengine/vm.go:37-41; guest/helper/git_linux.go:159-195) | Private layer. Base shared per workspace + commit + uid:gid (gitengine/vm.go:175-186) | **Deleted unless kept.** Kept whole when it holds a stash, another local branch, a linked worktree, a merge or rebase in progress, or nested repository changes (gitengine/uncarried.go:26-34) | 128 GiB virtual. A full tree here is 261 MiB [disk] |
| State disk `vm-databases/<run-id>/disk.img` | Over the agent's database folders in the home | Codex, omp, OpenCode, Copilot, Cursor, Antigravity databases (harness/harness.go:581,657,687,748,794,820) | Private per session | **Yes**, until the session is deleted (scheduler/vm_sessions.go:142-148) | 1 GiB (runtime/vm/engine.go:66) |
| Member home, a file service over vsock port 1023 | `$HOME` | Agent logins, Claude Code and Codex conversations, `~/.local` installs (guest/home/home.go:1-5,40-42; harness/harness.go:558-559,589-590) | Shared per member across all sessions | Yes | 113 GB for all homes [server] |

Three facts decide the design:

- **Nothing carries ignored files.** No code copies `.env`, a local database or `node_modules` into a new sandbox. A kept checkout does it by accident, because the whole disk is reused (gitengine/reopen.go:89-98; docs/failure-handling.md:3318-3324).
- **Only one branch leaves the VM.** A release commits `git add -A` as `wip:` and publishes the session branch to the workspace repository on the server (gitengine/vm_guest.go:181; gitengine/vm.go:296-316). Stashes, other branches and worktree heads go nowhere, so they force a kept checkout. That is the likely reason for 11 of 13 [idle].
- **The setup script result is never reused.** It runs once per new VM, with no time limit, and again on every resume (runtime/vm/engine.go:866-875; docs/environments.md:876-878).

### The proposed layout

```mermaid
flowchart TB
  subgraph TS["Kept with the session (team server)"]
    REFS["Workspace repo: session branch + carry refs<br/>(other branches, stashes, worktree heads, keep-list files)"]
    HIST["Diff history, transcript, database row"]
    HOME["Member home (logins, conversations)"]
    PARK["State disk of a released session, parked"]
  end
  subgraph SH["Shared, read-only, per team + workspace (VM machine)"]
    ENV["Environment image<br/>base + setup script result"]
    PREP["Prepared checkout<br/>base commit + installed dependencies"]
    SEED["Cache seed<br/>module and build caches"]
    PROG["Agent program, helper, browser"]
  end
  subgraph VM["VM folder: private, rebuildable, deleted at release"]
    ROOT["root layer"]
    CO["checkout layer"]
    CACHE["cache layer"]
    SCR["scratch: /tmp, Docker, swap"]
    MEM["saved RAM"]
    STATE["state disk (attached while a sandbox exists)"]
  end
  ENV --> ROOT
  PREP --> CO
  SEED --> CACHE
  CO -. "at release" .-> REFS
  STATE -. "at release" .-> PARK
  HOME -. "file service" .-> VM
```

| Thing a person asked about | Where it lives | Shared | Survives release | Budget | Change from today |
| --- | --- | --- | --- | --- | --- |
| `/tmp` and build scratch | Scratch disk in the VM folder | No | No | 16 GiB + swap, enforced by the disk's own size: a full disk is "No space left on device" inside the guest, never a removal from outside | None in size (#2671 already cut it). It can no longer outlive a finished session by 47 hours |
| Nested Docker images and volumes | Scratch disk | No | No | Inside the 16 GiB | None. Said plainly at release. Pull time after a re-create: not measured |
| Build cache | Cache layer over the workspace's **seed** | Seed: every session of the workspace. Layer: private | Seed yes, layer no | Seed at most 8 GiB. Layer target 4 GiB, 12 GiB virtual, trimmed for every tool and not only Go | Pool key moves from member to team + workspace. Sessions no longer publish. See below |
| Checkout and git objects | Checkout layer over the prepared checkout | Base: per workspace | The **work** yes, as refs. The disk no | 2 GiB typical private (guess) | Carry refs (below). A kept disk becomes the exception |
| Ignored files a person needs (`.env`, a small local database) | In the checkout while a sandbox exists. At release, files matching the workspace's **keep-list** are stored with the carry refs | No | Yes, up to 64 MiB per session | 64 MiB | New. Today nothing does this |
| Installed packages | In the environment image, by way of the setup script or Save environment. A hand install lands in the root layer | Image: per workspace prebuild | Image yes. A hand install no | Root layer 4 GiB typical (guess) | Setup result is cached in the prebuild. The agent is told at start that hand installs do not last (as [idle] proposes) |
| Environment definition | Base image + workspace setup script + variables and secrets (scheduler/environment.go:117-171) | Per workspace | Yes | - | None |
| Agent databases | State disk | No | Yes | 1 GiB | In the fleet it parks on the team server at release (section 6) |
| Conversation state | Home (Claude Code, Codex), state disk (OpenCode and others), transcript | Home: per member | Yes | - | None. An Isolated session still loses its conversation at release (scheduler/steer.go:581-583), so Isolated sessions are exempt from release by state |
| Member home | Team server, file service | Per member | Yes | Out of scope | None |
| Saved RAM | VM folder | No | No | About the session's process memory: 0.13 to 1.2 GB in tests (docs/vm-guest.md:1347-1350) | Not written for a finished session (section 3) |

### The carry refs: how "keep the branch" becomes true

At release, before the checkout disk is deleted, the guest git service publishes into a server-owned namespace of the workspace repository, for example `refs/aether/carry/<run-id>/`:

- every local branch other than the session's, every stash entry, every linked worktree head (a dirty worktree gets its own `wip:` commit);
- one commit holding the ignored files that match the workspace keep-list, refused over 64 MiB.

A resume restores them into the new checkout. The namespace is deleted with the session. It is never pushed to GitHub, and `refs/aether/*` is already hidden from fetches and closed to client pushes (gitengine/engine.go:427-430,466-472).

What it needs, from [idle] and the code: today only HEAD moves from the VM to the server (gitengine/vm_watch.go:614); the uncarried check must count the new namespace (gitengine/uncarried.go:419-425); the restore goes in `reopenCheckout` (gitengine/reopen.go:87-150). A merge or rebase in progress and nested repository changes still keep the disk. Those get a row under Needs you with a size, and an age limit only if the founders choose one (decision 4).

The keep-list is a workspace setting with a default of `.env` and `.env.*`. A local SQLite file can be added. A Postgres data directory inside nested Docker cannot: it is scratch, and a seed script in the setup step is the answer.

### The prebuild: how the cache stays warm and a new sandbox stays cheap

One job per workspace, run when the base branch head moves (rate limited, guess: at most hourly) and by no person or agent:

1. Boot a throwaway VM on the workspace's base image with the prepared checkout at the base branch head. No member home, no agent.
2. Run the workspace setup script. Optionally a second "warm" command the workspace defines (for this repository: build the server and the dashboard).
3. Power off. Keep three disks as read-only bases, keyed by team, workspace and base commit: the root (environment image), the checkout with its installed dependencies (prepared checkout), the cache (seed). Keep the newest two generations.

A new or re-created sandbox is three thin layers over those. The setup script still runs in it, against warm disks, so a drifted lockfile is handled by the script itself and no cache key has to be trusted for correctness.

Why this and not today's harvest of session caches:

- Today a session's cache is published only at a clean power-off and is skipped when another publish runs anywhere, when three generations are in use, or when the pool moved on (vmimage/cache.go:137-171,274-283). A pool can hold 3 copies of 20 GiB per member (vmimage/cache.go:21-27). A save never publishes. Whether a new session starts warm is luck.
- The private layer is a block layer. Rewrites, deletes and timestamp traffic allocate new blocks even when the files inside did not grow [disk]. Capping the layer at 12 GiB virtual and never publishing it makes that waste bounded and short-lived.
- Only code merged to the base branch runs in a prebuild. That is the same trust as CI. A session can no longer plant a build output that another session trusts. Today that path exists within one member across all their workspaces (runtime/vm/home.go:51-56).
- Every piece exists: a throwaway VM create and boot, the root commit and flatten (runtime/vm/commit.go:26-60; vmimage/store.go:350-396), the cache snapshot (vmimage/cache.go:175-198), and the keyed prepared disk with a background rebuild when the base moves (vmimage/prepared.go:86-132; gitengine/vm.go:213-268).

What it costs: one VM's CPU per base head move per workspace (making a spare costs about 10 s of VM CPU, docs/enhanced-sessions.md:210-211; a prebuild adds the setup script). Sessions on a long-lived branch get a seed built from `main`, so they rebuild what their branch changed. A member with their own saved environment gets a miss and falls back to the standard image's prebuild or to today's cold path. How good the hit rate is must be measured (section 10, M5) before the member pools are removed.

## 3. Lifecycle

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Awake : launch
    Awake --> Paused : idle 5 min
    Paused --> Awake : any use
    Paused --> Saved : 1 h paused, work in progress
    Paused --> Released : 1 h paused, session finished
    Saved --> Awake : any use
    Saved --> Released : subsession reported / merged / 48 h unused / disk low
    Awake --> Released : Free sandbox
    Released --> Awake : message, mail or Resume builds a new sandbox
    Released --> Closed : merged + 24 h / 14 d unreviewed / 30 d unused
    Awake --> Closed : Close or Mark complete
    Closed --> Awake : Resume
```

| State | Disk held | RAM held | A person sees |
| --- | --- | --- | --- |
| Awake | VM folder + checkout layer + state disk | What the guest uses. Ceiling 9,392 MiB per VM at the 8 GiB default (runtime/vm/engine.go:74-83,375-386). Typical: not measured | A live session |
| Paused in RAM | Same | Same as when it paused. Nothing is reclaimed at a pause (runtime/vm/lifecycle.go:671-674). About 1.3 to 1.5 GB for an idle agent (production, one spare) | "Asleep". First key press wakes it |
| Saved to disk | Same + a memory file | 0 (runtime/vm/save.go:169-174) | "Asleep". Wakes in about a second |
| Released | Carry refs, parked state disk, history. No VM folder | 0 | "No sandbox since 14:02. Your work is on branch X." Resume beside it |
| Closed | The same as released | 0 | Gone from the open list. Resume still works (scheduler/resume_session.go:128-138) |

### Triggers

By state. These are new; the hooks they need exist ([idle] section 5, `FinishReported` at scheduler/reported.go:216, child reports at coord/mailbox.go:895-930).

| Trigger | Action | Default | Warning |
| --- | --- | --- | --- |
| Interactive session reports finished | Release when its pause reaches 1 h, in place of the save | 1 h unused | At finish: "This sandbox is freed in 1 hour. Your work is on branch X." Keep button |
| Subsession's report was read by its parent | Release | 15 min | None to a person; the parent fetches the branch |
| Pull request merged and the session's head is inside the merge, in every repository | Release now. Close after 24 h unless someone writes | 0, then 24 h | "Merged. Closing tomorrow." |
| Needs input, blocked, permission card | Sleep like any idle session. Release at 24 h | 24 h | The question stays under Needs you as text |
| Parent finishes or ends | Close its finished subsessions | At once | - |

By clock. These catch what no state rule sees.

| Trigger | Action | Default | Warning |
| --- | --- | --- | --- |
| Idle | Pause | 5 min (scheduler/sleep.go:28-31) | None |
| Paused | Save, unless finished | 1 h (scheduler/sleep.go:30) | None |
| Unused, any open state | Release | 48 h (`--run-release-after`, scheduler/release_idle.go:18-19) | New: 24 h ahead, in the session and under Needs you, with Keep |
| Finished and not reviewed | Close | 14 d | 24 h ahead. "Review later" extends |
| Released and unused | Close | 30 d | 24 h ahead |

Rules that go with them:

- Any use restarts a grace. "Use" is the definition #2667 introduced (a message, typing, terminal input, a Files write, a pull request action, bytes on a connection).
- **Keep** is a per-session hold with an end time. No such flag exists today (release_idle.go:122-164 has only state holds).
- Exempt from release by state: Isolated sessions, and Standard sessions of agents with no resume command, which come back as a shell (harness/harness.go:600-631). They keep the 48-hour clock.
- A merge trigger needs the server to learn of merges. Today a merge is seen only by a session that registered a wait or when someone opens the pull request view (watch/wait_pr.go:86-91; watch/pr_source.go:495-515). That poller is part of the work.
- Before any shorter release ships, two faults that exist today must be fixed. A parent cannot fetch a released child: `subsession fetch` fails on the missing checkout before it reads the published branch (children/agent.go:427-431; gitengine/engine.go:575-587). And one end that keeps failing stops every timed release on the server (release_idle.go:204-234; end_job.go:674) [idle].

## 4. Sleep and wake

| Tier | Latency | Source and conditions | RAM per session | Disk per session |
| --- | --- | --- | --- | --- |
| Paused to awake | 13 to 24 ms in 17 of 18 wakes; **0.14 s on production** | Measured. docs/failure-handling.md:2193-2199 (bare-metal test host); commit 97934aff1 (production) | Unchanged from awake | Whole sandbox |
| Saved to awake | 0.2 to 0.7 s with the file in page cache, 1.1 to 3.4 s without. First heavy memory use after it: 3 to 11 s. Three at once on a slow disk: half under 4 s, 90% under 9.3 s | Measured on test hosts, none on production. docs/failure-handling.md:2285-2291; docs/install.md:164-182 | 0 while saved. Grows from 0 as pages are touched | Whole sandbox + memory file. The file stays on disk while the woken VM runs (docs/vm-guest.md:1544-1548) |
| Stopped (disks, no RAM image) to awake | 5 s, one figure, after a failed restore | Measured once. docs/failure-handling.md:2308-2309 | 0 | Sandbox without memory file or cache layer |
| Released to awake | **Not measured.** Floor today: a launch. 0.5 to 0.8 s on a test host with a scripted agent; about 9 s on production, 7 s of it boot and agent start. Add the setup script (no time limit) and the conversation reopen | docs/enhanced-sessions.md:375-396. The build is bounded at 5 min (scheduler/sandbox_start.go:22-26) | 0 | 0 in the VM folder |
| New launch on a spare | 25 to 70 ms on a test host; 2.4 s on production before a fix that cut the checkout switch from 463 to 114 ms | docs/enhanced-sessions.md:375-388; commit 0bdc03005 | A spare holds 1.3 to 1.5 GB | A spare's own VM folder |

The pause and save tiers already meet goal 4. They need no redesign. One cost to know: the 1-hour pause window was chosen because 64% of wakes came within an hour of the sleep and 44% within 30 minutes (scheduler/sleep.go:23-26).

### Making "re-create from nothing" fast enough

In order of what each buys. Step 0 decides how far down the list to go.

0. **Measure it.** A resume build already logs `scheduler: sandbox build steps` (scheduler/sandbox_start.go:331). Read it on the live server for the releases that have happened since 2026-12-13. This is a log read, not a build.
1. **Prepared checkout.** Already there: a new checkout layer over a prepared base takes 17 ms against 1.7 s to build one (docs/vm-guest.md:1596-1599). A resume cuts its disk over the base branch's current tip (gitengine/reopen.go:116-127).
2. **Prebuild (section 2).** Removes the cold setup script and the cold first build. On this repository a cold Go build cache cost about 620 MiB of writes and a cold module cache 1.45 GB of downloads [disk].
3. **Carry refs (section 2).** Makes the new checkout complete, so the agent does not start by repairing its tree.
4. **A spare for a resume.** Not possible today for four reasons read from code: a claim turns the spare's own row into the session, while a resume must keep its id (scheduler/spare_claim.go:166); the state disk and checkout disk attach only at boot, with no hot-plug in the client (runtime/vm/engine.go:335-349; runtime/vm/chapi.go:38-92); a spare's checkout can switch only to a commit on the base branch and refuses any ignored file (gitengine/spare.go:65-73; guest/helper/git_switch_linux.go:97-102); and the claim opens a new conversation, not a stored one (scheduler/spare_claim.go:226-228). This is a large change. Build it only if steps 1 to 3 leave the resume over the target.

What is measured, documented, and owed:

- Measured on production: pause wake 0.14 s; a launch about 9 s; a spare's RAM.
- Measured on test hosts only: every saved-wake number, launch without a spare, prepared checkout.
- Owed before deciding the graces: released-to-awake by step, with and without a setup script (M1); setup script time per workspace, cold and warm (M4); how often a finished session gets a message after 1 h, 6 h and 24 h (M2).

## 5. RAM

### Per session

| State | Host RAM | Basis |
| --- | --- | --- |
| Awake, working | Ceiling 9,392 MiB. Typical: **not measured** | runtime/vm/engine.go:80-83,383-386 |
| Awake idle, fresh boot | 0.16 to 0.41 GiB | Test hosts, docs/vm-guest.md:244-260; docs/failure-handling.md:828-830 |
| Awake idle, after work | 0.8 to 1.4 GiB | Test hosts, synthetic load, docs/vm-guest.md:266-277 |
| Awake idle, real agent started | 1.3 to 1.5 GB | Production, one halted oh-my-pi spare, docs/enhanced-sessions.md:369-371 |
| Paused | The same as at the pause | No reclaim at a pause, runtime/vm/lifecycle.go:671-674 |
| Saved, released, closed | 0 | runtime/vm/save.go:169-174 |
| Per-VM processes beside the guest | Cap 512 MiB. Actual: not measured | runtime/vm/engine.go:80-83 |

The memory design is already careful: free page reporting, a 10-second guest page-cache trim, DAMON reclaim to guest swap, lazy copy-on-write restore (runtime/vm/engine.go:88-92,623; guest/helper/trim_linux.go:15-66; docs/vm-guest.md:287-327,1374-1380). There is no page sharing between VMs. Admission counts memory in use, not limits (scheduler/capacity.go:42-52,109-111). I propose no change to any of it.

### What holds RAM today without need

From [idle], each line re-read at c3dc4d59d.

| State | Holds | Until | Source | Proposed |
| --- | --- | --- | --- | --- |
| Waiting on a process, even a stale one | Awake VM | No bound; never released | scheduler/sleep.go:794-795; scheduler/last_used.go:55 | Stop counting a stale wait as use |
| Stalled turn (23 h seen [idle]) | Awake VM | No bound | scheduler/sleep.go:840-841; scheduler/last_used.go:71 | Interrupt after 2 h without progress, tell the person |
| Disconnected Enhanced session | Awake VM | 48 h | scheduler/sleep.go:835-836 | One automatic rebuild, then release |
| Permission or question card | Awake VM | 48 h | scheduler/sleep.go:818-819,840 | Let it sleep; the card stays |
| Person's pause, usage limit | Paused or awake VM | 48 h | scheduler/sleep.go:814,816 | Let it sleep |
| Standard session in a container; Enhanced non-Claude agent in a container | Running container | 48 h | scheduler/sleep.go:896,924-930 | Out of scope here (container runtime) |
| VM whose checkout is a virtio-fs share | Cycles paused 1 h, awake 5 min; never saved | 48 h | runtime/vm/save.go:75-81; scheduler/sleep_vm.go:257-279 | Count them (M3). If any exist, release at 1 h, since they cannot be saved |
| Spares, up to 16 | 1.3 to 1.5 GB each, so up to about 24 GB | 8 h, or pressure | scheduler/spare.go:27-45 | By design. In the fleet the cap becomes per machine |

### Density on the CLO-10 machines

This is an estimate with stated guesses. It is not a measurement. The live server uses about 38 GB of 251 GB with 114 open sessions [server], so RAM is far from the limit today, and CLO-10 expects CPU to run out first.

Guesses: a working session holds 3 GB (not measured; between the 1.4 GB idle figure and the 9.4 GB ceiling). A paused one holds 1.4 GB. Of 100 open sessions, 10 are working and 10 are paused within their hour (the live server had 7 leads working among 114 [server]). The machine keeps the floor of a tenth of its RAM free (scheduler/capacity.go:109-111) plus 8 GB for itself.

| Per 100 open sessions | Today | Proposal |
| --- | --- | --- |
| RAM | 10 x 3 + 10 x 1.4 = 44 GB, plus whatever the never-sleep states hold: each one is a 1.4 to 9.4 GB VM for 48 h | 44 GB. The never-sleep states sleep |
| VM-folder disk | About 390 GB (3.9 GB mean x 100 [server]) | About 20 live sandboxes x 3 GiB = 60 GB (target from [disk]), + 100 state disks of at most 1 GiB |
| Pinned to the machine | All 100 | About 20; the other 80 hold nothing there |

| Machine | Open sessions by RAM (both designs, 44 GB per 100) | By disk today | By disk, proposal | What runs out first |
| --- | --- | --- | --- | --- |
| 256 GB, 2 x 1 TB, 48 threads | About 500 | About 400 (1.6 TB usable at 85%, 390 GB per 100) | Over 2,000 | CPU: 48 threads serve perhaps 25 to 50 working sessions (guess, 1 to 2 threads each), so 250 to 500 open sessions |
| 1 TB, 2 x 4 TB, 256 threads | About 2,000 | About 1,700 | Over 8,000 | RAM or CPU, near 2,000 |

Reading: today's design makes disk the first limit on the small machine and ties every open session to one machine. The proposal moves the limit back to CPU and RAM, where CLO-10 wants it. Every figure rests on M3 (RAM per state) and M6 (disk by part).

## 6. Fit with CLO-10

| Lives on | What | Why |
| --- | --- | --- |
| Team server | Database, workspace repositories with carry refs, diff history, transcripts, member homes, parked state disks, setup scripts and secrets | One copy, the team's own machine. Already where the several-machines plan puts them (docs/plans/2026-11-27-multi-machine.md:852-857) |
| VM machine, per sandbox | VM folder (root layer, scratch, cache layer, saved RAM), checkout layer, attached state disk | Block devices under a running VM. Never copied (plan:856) |
| VM machine, shared read-only | Standard image, helper, browser: per machine. Prebuild outputs (environment image, prepared checkout, cache seed), saved environments, agent program disks: **per team** | Hard links tie them to the VM's filesystem (docs/install.md:199-201) |
| Fleet manager | Team ids, placement, which machine holds which team's prebuild | Closed source, outside this repository |

What crosses the tunnel between a VM machine and a team server:

- Already designed: control calls, guest streams (helper, git service, home file service, forwarded sockets), and bulk transfer of checkout packs, program disks and local images (hostproto/hostproto.go:41-53; plan:857-858).
- New with this proposal: the carry refs (git objects through the guest git service, small), and the state disk at release and at re-create (1 GiB sparse; allocated bytes not measured, M6).
- Never: caches, scratch, saved RAM, prebuild outputs. They are rebuilt where they are needed. Model and package traffic leaves from the VM machine itself.

What changes when the session and its team server are apart:

- **The home** is served over the tunnel. The plan's speed gate passed at about 11 ms round trip and needed a fix at 41 ms (plan:949-951; docs/vm-guest.md:1105-1116). So a team's VM machines sit in the team server's region. Each remote VM costs the team server about 30 MiB for its home service (plan:1402).
- **Cache seeds and prepared checkouts** are built per VM machine by the prebuild, from a pack of the base commit the team server sends. Placement already prefers a machine that "has the image" (plan:568-598); it should prefer one that has the team's prebuild. A miss is a slow first start, not a failure.
- **Saved RAM** ties a session to its machine. A snapshot names its disks by absolute path, and restore on another CPU model is not established (runtime/vm/save.go:400-440; plan:653,1532-1533). The plan never moves a sleeping session (plan:646-659).
- **Release and re-create on another machine** is the way a session moves. A released session holds nothing on the VM machine once its state disk is parked, so the fleet manager can place the resume anywhere and can drain a machine by releasing its idle sessions. This needs the placement to be rewritable at a release; today it is written once (plan:1153-1154). Without the carry refs it does not work: a kept checkout is a disk on the old machine and the only copy of that work.
- Two things in the plan that this proposal depends on are not built yet: a remote VM machine refuses any VM with a home, checkout, cache or state disk (hostvm/hostvm.go:416-429), and saved environments cannot be sent to one (plan:858).

Tenant separation for everything shared between sessions:

| Shared thing | Scope under this proposal |
| --- | --- |
| Standard image, helper disk, browser disk | Global on the machine. Public content, pulled or built by the machine itself, resolved by digest |
| Cache seed, prepared checkout, environment image from a prebuild | Team + workspace. Written only by that workspace's prebuild. Never by a session, never across teams |
| Private cache layer | One sandbox. Never published |
| Saved environment, agent program disk | Team + member |
| Staged checkout packs | Team + workspace + commit |
| VM folder, unit name, records | A key the machine assigns |

Two rules follow. First, the team id in every key is assigned by the fleet, never supplied by a team server, because a team server chooses its own workspace and session ids. Second, there is no build cache shared across teams, even for public modules: a shared module cache lets one tenant learn what another downloads and is a write path between them. The disk cost is one seed per workspace, at most 8 GiB each.

## 7. Where I agree and disagree with the co-founder

His position, in his words: "sandboxes need to be ephemeral", "we nuke the sandbox but keep the branch", "if users want to resume work they can just spin up a new sandbox", "sandboxes are supposed to be disposable".

**Agree, without reservation.** The sandbox should be disposable, and the release path he built is the right mechanism: it commits, publishes, removes the VM folder and keeps the session open (scheduler/end_job.go:232-351). This proposal is that model, finished. Background sessions already work this way. In the fleet it is not only cheaper, it is what lets a session leave a machine.

**Where today's code falls short of his own model.**

- "Keep the branch" is not yet enough. 11 of the first 13 releases kept a whole checkout disk, which has no end while the session is open [idle]. And a branch never held `.env`. Until the carry refs exist, disposable means "disposable, plus a disk we cannot delete".
- "Just spin up a new sandbox" has never been timed, reruns the setup script and cannot use a spare. It may be fine. It may be a minute. The graces should not be shortened on faith.
- One clock is the wrong trigger. 48 hours is far too long for a finished session and is fair for a person's half-done work with a dev server up. Ephemeral by state gets more disk back than a shorter clock, and hurts nobody in the middle of work.
- Release without close means the open list only grows (114 for about 10 people [server]), since #2667 also removed the two automatic closes.

**Where I disagree.** "Ephemeral" should not mean dropping a sandbox that holds live work on a short timer. Pause and save cost no RAM after an hour and wake in a second; they are the product's advantage over tools that rebuild on every return. I would keep them for work in progress and be aggressive only once a session is finished, merged or abandoned.

**What becomes of the 48-hour release.** It stays, at 48 hours, as the net under the state rules. It gains a 24-hour warning and a Keep button. It must reach the states it misses today, and one failing end must not stop it. Review the number after the state rules have run for two weeks.

**What becomes of the 32 GiB limit.** He called it into question himself. A limit is needed: without one a single writer spends the host's headroom, and 64 sessions at the cap would still fill 2 TB [disk]. What is wrong is what it counts and what it does.

- It counts a shared checkout base against whichever session happens to hold the last link (runtime/vm/disks.go:69-72,86-107). CLO-193 is fixing that (`origin/cloudfield/charge-session-own-disk-use`, f93c6945a).
- It removes the sandbox of a session that is working (scheduler/release_idle.go:295-316), and a jump past both thresholds skips the warning (scheduler/disk_limit.go:233). That is the worst moment to take a sandbox away.
- Proposed: scratch and cache are bounded by their own disk sizes, so a runaway build gets "No space left on device", which every developer understands. The 32 GiB figure stays as a backstop over the sum, counting own bytes only. At the limit an interactive session's sandbox is **frozen, not removed**, and the person chooses: free cache and scratch and continue, raise the limit for this session, or release. Removal stays for a host that is truly out of space, which the 85% sweep already handles (scheduler/reclaim.go:19-26).

## 8. Decisions

Ordered by what each unblocks. "Sees" marks a change to what users see.

| # | Question | My pick | Alternative | What the pick costs | Sees |
| --- | --- | --- | --- | --- | --- |
| 1 | Is "nothing a person cannot rebuild lives only in the VM folder" the design rule? | Yes | Keep the long-lived sandbox as the unit and tune the clocks | Commits to decisions 2, 3 and 5. Everything below assumes it | No |
| 2 | Do we build the carry refs (other branches, stashes, worktree heads, keep-list files) before shortening any release? | Yes, first | Shorten releases now and accept kept checkouts | Medium to large, and it moves real work, so it needs careful restore tests. Without it the VM folders go but the checkout disks stay, and the fleet cannot move a session | A little: `.env` survives |
| 3 | Release by state: finished + 1 h, subsession + 15 min, merged at once? | Yes, after M1 and M2 | Only shorten the 48 h clock to 24 h | A late follow-up pays a re-create. A quiet dev server dies an hour after finish unless Keep is pressed. Needs a merge poller | Yes |
| 4 | May a kept checkout that still holds uncarried work be deleted by age, after a warning? | No. List it under Needs you with its size; a person discards it | Delete after 14 days with a 24 h warning | Some disks stay until a person acts. The alternative is the only irreversible item on this list | Yes |
| 5 | One prebuild per workspace as the only writer of shared caches, replacing the per-member pools? | Yes, in two steps: add team + workspace to today's pool key and cap the private layer now; switch to the prebuild after M5 | Keep harvesting session caches, with the new key and cap only | Prebuild CPU on each base head move. A branch far from `main` starts less warm. Members with their own saved environment miss until environments are per workspace | No |
| 6 | At the disk limit: freeze and ask, not remove? Count own bytes only? | Yes to both | Keep removal at 32 GiB (today), or drop the limit | A frozen sandbox still holds its disk until the person answers, so a 24 h release applies to it | Yes |
| 7 | Keep the 48 h release at 48 h, with a 24 h warning and a Keep hold? | Yes | 24 h | Disk held a day longer by half-done work. Cheap once finished sessions leave after an hour | Yes |
| 8 | May a session close on its own: 24 h after merge, 14 d unreviewed, 30 d released and unused? | Yes, each with a notice | Never close without a person (today) | A wrong close surprises someone. It stays resumable | Yes |
| 9 | Pause window before the save: stay at 1 h? | Yes, until M3 | 30 min | About 1.4 GB per idle session for the extra half hour, reclaimed by the guard under pressure anyway | No |
| 10 | Build a spare for a resume now? | No. Decide after M1 | Build it now | If a re-create is slow even with a prebuild, releases hurt until it exists | Later |
| 11 | In the fleet: state disk parks on the team server at release, a saved session is pinned to its machine, a released one can be placed anywhere, and every shared key carries a fleet-assigned team id? | Yes to all four | Keep the state disk on the VM machine and pin every session for life | State disk copy at each release and resume. Changes the plan's "placement is written once" | No |
| 12 | Exempt Isolated sessions and agents with no resume command from release by state? | Yes | Release them too | They hold a sandbox up to 48 h | No |

## 9. Build order

Size: S is one small pull request, M is a few, L is a multi-week track. "Before" marks steps that are safe to start before the founders decide, because they are measurements, faults that exist today, or already in progress.

| # | Step | Size | Risk | Before | Needs decision |
| --- | --- | --- | --- | --- | --- |
| 0 | Measurements M1 to M6 (section 10). Document the `sandbox build steps` log line | S | None | Yes | - |
| 1 | Charge a session only for its own disk use; fair reclaim. **In progress under CLO-193** (f93c6945a) | S | Low | In progress | - |
| 2 | One failing end no longer stops every release. Honor the retry pause in the sweep | S | Low | Yes | - |
| 3 | `subsession fetch` works on a released child | S | Low | Yes | - |
| 4 | Stale process wait, permission card, pause, usage limit and disconnected sessions sleep like any idle session. Stalled turn: decide with 3 below, since an interrupt is visible | S | Low | Yes, except the interrupt | - |
| 5 | Warning 24 h before a timed release, and a Keep hold with an end time | S to M | Low | Yes | 7 |
| 6 | Cache pool key gains workspace (and team id when there is one). Private cache layer capped; guest trim covers every tool's cache | S to M | Low. Existing pools go cold once | No | 5 |
| 7 | Carry refs: publish, count in the uncarried check, restore on resume, delete with the session. Then the keep-list commit | M to L | Medium to high: it moves real work | No | 2 |
| 8 | Release by state: finished + 1 h in place of the save, subsession + 15 min. Notice at finish | S | Medium | No | 3, after 7 and M1 |
| 9 | Disk limit: freeze and ask; per-disk budgets | M | Medium | No | 6 |
| 10 | Merge poller; release at merge; closes at merge + 24 h, 14 d, 30 d; close subsessions with the parent | M | Medium | No | 3, 8 |
| 11 | Prebuild, step 1: cached setup result as an environment image per workspace | M | Medium | No | 5 |
| 12 | Prebuild, step 2: prepared checkout with dependencies, cache seed; sessions stop publishing; member pools removed after M5 | L | Medium | No | 5 |
| 13 | Fleet: state disk park and unpark; placement rewritable at release; team id in every host-side key. Rides on phase 1c and 1d of the several-machines plan | L | High | No | 11 |
| 14 | A spare for a resume | L | High | No | 10 |

Steps 0 and 2 to 5 give disk and RAM back with no design risk and can start tomorrow. Steps 7 and 8 are the pair that delivers most of the disk. Steps 11 to 13 are the fleet track.

## 10. What to measure before any choice that is hard to undo

Aggregates only. No home, login file or session content is read.

| # | Measurement, exactly | Decides | Blocks |
| --- | --- | --- | --- |
| M1 | For every resume of a released session since 2026-12-13: the `scheduler: sandbox build steps` log line (scheduler/sandbox_start.go:331). Report p50 and p95 per step and in total, split by workspaces with and without a setup script. Then time from Resume to the agent's first output, not to the API reply | The graces in decision 3; whether decision 10 is needed | 3, 10 |
| M2 | From the database: for sessions that reported finished in the last 30 days, the share that got a person's message within 1 h, 6 h, 24 h and 48 h of the report | The 1 h grace | 3 |
| M3 | For every `aether-vm-*` unit: `memory.current` and `memory.stat` joined to the session's state (working, awake idle, paused, spare). Median and p90 per state. Count VMs whose `launch.json` lists shares | The density table; the pause window | 9, section 5 |
| M4 | Setup script wall time per workspace, on a cold sandbox and again on one whose cache and checkout are warm | What a prebuild saves | 5 |
| M5 | Two sandboxes of this repository at a branch 50 commits from `main`: first `go build ./cmd/aether-server` and first `bun install`, once over a cache built only from `main` and once over the member's pool. Wall time, and host blocks allocated in the cache layer before and after | Whether the prebuild seed can replace the member pools | Removing the pools (step 12) |
| M6 | Allocated bytes summed across all VM folders by file name (`data.img`, `cache.img`, `root.img`, `snapshot/`), across checkout disks and across state disks, with link counts; and the same per session state. Then the free-space change on the filesystem around ten ordinary releases | The disk row of the score table; the state disk park cost; whether scratch or cache is the larger waste | 5, 6, 11 |
| M7 | For the kept checkouts so far: the kinds in their `uncarried` records, as counts | How much the carry refs remove | 2, 4 |

Choices on this list that are hard to undo, and what each waits for: deleting kept checkouts by age (decision 4; my pick is not to); removing the per-member cache pools (rebuildable, but a bad week if M5 is wrong); the key scheme for shared stores on a fleet machine (decision 11; changing keys later means rebuilding every store); automatic close (reversible per session, since a closed session resumes).

## How this was checked

- Four readers (Claude Opus) re-read the code by area at c3dc4d59d and re-verified every line cited here: storage, sleep and RAM, the release and re-create path, and the several-machines plan.
- The two research reports were read in full. Where this document repeats their findings it says so.
- A reviewer from another model family (Codex, gpt-6.3-astra) and a fresh Opus reviewer attacked the draft. What they changed is listed below.
