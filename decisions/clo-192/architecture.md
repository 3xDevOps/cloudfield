# CLO-192 C - Session VM architecture: a disposable sandbox under a durable session

For the two founders, to decide in one sitting. Read-only work on `main` at c3dc4d59d (2026-12-13). No code changed.

How to read the sources:

- `path:line` is code or docs at that commit. Go paths are relative to `internal/` unless they start with `docs/` or `cmd/`. "plan" is `docs/plans/2026-11-27-multi-machine.md`.
- **[disk]** is the disk report (`cloudfield/clo-192-disk`, c119e6e99). **[idle]** is the lifecycle report (`cloudfield/clo-192-idle-research`, 43df078f9).
- **[server]** is the live server, read twice: 2026-12-13 23:50Z and 2026-12-14 00:14Z. One 32-core machine, 251 GB RAM, 2 TB data disk, about 10 people. The second reading was during a burst of about 30 new sandboxes.
- **guess** is an inference, with its reason. **Not measured** means nobody has the number.

A caution on dates. Both server readings were taken 8 to 10 hours after #2667 and #2671 merged. The 16 GiB scratch disk applies to new sessions only (docs/environments.md:610-611), and the 48-hour clock had released 13 sandboxes. So [server] shows the pool those two changes were written to drain, not their steady state. Their own effect is not measured yet (M0).

Words: a **session** is the row a person sees, with its conversation and branch. A **sandbox** is the VM that runs it. **Release** removes the sandbox and keeps the session open. **Close** ends the session; it stays resumable.

## 1. The proposal on one page

1. A session is durable. Its sandbox is disposable. One rule makes that true: nothing a person cannot rebuild may live only on the sandbox's disks.
2. The co-founder's model is right and his release path is the mechanism. This proposal finishes it; it does not replace it.
3. **Core plan**, small steps, most of the disk: release a finished session's sandbox an hour after it finishes instead of saving its RAM to disk; release a helper's sandbox once its parent has the result; show when a sandbox will be freed and offer Keep, with no notices; fix the faults that block releases and resumes today.
4. Everything in the VM folder (root layer, scratch, cache layer, saved RAM) goes at release. It is 495 GB today [server]. The largest part is private cache layers, 209 GB, then scratch, 185 GB, then saved RAM, 77 GB.
5. Sleep stays as it is: pause in RAM at 5 minutes, save to disk at 1 hour. Those tiers are fast and are for work in progress.
6. The 48-hour release stays as the net. The 32 GiB limit stays as a number but stops taking a sandbox from a working session before one automatic cleanup has been tried.
7. **Track 1, carry the git work.** Before a checkout disk is deleted, side branches, tags and stashes are copied into the session's own store on the server. Then "keep the branch" is true, and a released session no longer leaves a disk behind.
8. **Track 2, warm caches.** Scope each cache pool to one member in one workspace, now. Later, and only where a workspace opts in, a trusted prebuild at the base branch head writes a shared seed.
9. **Track 3, several machines.** Once its state disk is parked on the team's server, a released session holds nothing on the machine that ran it except a kept checkout. Its next sandbox can then be built on any machine, and a machine can be emptied without waiting for sessions to age out. Before teams share a machine, three things must be scoped per team (decision 10).
10. Measure before the tracks. The first number is how long a resume of a released session takes today. Nobody knows, and a resume fails outright when a setup script runs over 5 minutes.

### Score against the four goals

| Goal | Today | Proposal |
| --- | --- | --- |
| Disk | 495 GB private in 147 VM folders, mean 3.4 GB; the two largest, both finished the day before, hold 44 to 46 GB [server]. A finished session keeps every disk for 48 h. 11 of the first 13 releases kept a checkout disk [idle] | Core: a finished session's folder goes after 1 h. How much of the 495 GB that is depends on how many of the 147 are finished: **not measured** (M6). Bound: 88 of the 147 had no running VM [server] |
| UX | Nothing is lost for 48 h; then, with no warning, processes, `/tmp`, ignored files and system packages go (scheduler/release_idle.go:32-45) | A follow-up within the hour is as fast as today. After that, a resume builds a new sandbox. No notice is sent; Details shows when the sandbox goes, with Keep. Resume time: **not measured** (M1) |
| RAM | 59 running VMs hold 66 GB: median 0.76 GB, mean 1.1 GB, largest 4.7 GB [server]. Saved and released hold 0. Several states never sleep (section 5) | Same tiers and same cost per VM. Small gain from letting the never-sleep states sleep |
| Sleep and wake | Paused to awake: 13 to 24 ms on a test host. Saved to awake: 0.2 to 3.4 s on test hosts. Released to awake: **not measured**; a production launch is about 9 s before any setup script | First two unchanged. Released to awake is the tier to make good: measure, then the tracks |

### The choice, as first put

Answered on 2026-12-14: the rule and the core plan are adopted, and the tracks stay gated. Section 8 has the revised list.

| | Core plan | Core + three tracks (my pick) |
| --- | --- | --- |
| Builds | Steps 0 to 11 in section 9, all small | The same, then tracks 1 to 3 (steps 12 to 16) |
| Gets | Most of the VM-folder disk. No new storage concept | The same, plus: no kept checkout disks, warm starts that do not depend on luck, sessions whose next sandbox can be built on another machine |
| Gives up | Stashes and side branches still force a whole kept disk. Whether a new session starts warm stays a matter of which session last published. Every session is tied to one machine for life | Three larger builds. Track 1 moves real work and needs careful tests |

## 2. Storage layout

### What a session VM has today

`<vm>` is `<data>/vm/<run-id>/`. A release stops the VM and deletes this folder whole (runtime/vm/lifecycle.go:574-640). The "Allocated" column is the sum over all 147 folders [server].

| Disk or mount | Guest path | Holds | Private or shared | Survives release | Size |
| --- | --- | --- | --- | --- | --- |
| `<vm>/cache.img`, a layer over the member's cache pool | `/aether-cache` | Go build and module caches, npm, pnpm, yarn, bun, pip, uv (scheduler/environment.go:641-658) | Private layer. Pool is **per member**, across all their workspaces (runtime/vm/home.go:51-56) | No | 32 GiB virtual (vmimage/cache.go:18-20). **Allocated 209 GB** in 139 files, mean 1.5 GB, 14 GB in each of the two largest |
| `<vm>/data.img` | `/tmp`, `/var/lib/docker`, swap, guest git store, an Isolated home's writes (runtime/vm/share.go:62-64,118-120) | Scratch | Private | No | 16 GiB + swap for new sessions, 32 GiB before #2671 (runtime/vm/engine.go:60-66). **Allocated 185 GB**, mean 1.3 GB, 28 and 30 GB in the two largest |
| `<vm>/snapshot/` | - | Saved RAM | Private | No | **Allocated 77 GB** in 94 folders, mean 0.8 GB |
| `<vm>/root.img`, a layer over a base image | `/` | System packages, setup script result (runtime/vm/engine.go:869-875) | Private layer. A saved environment is per member (scheduler/environment_save.go:80-111) | No | 64 GiB virtual. **Allocated 14 GB**, mean 0.1 GB. The last 10 GB of the 495 is helper disk links |
| `<vm>/browser.img`, `helper.img`, `program-*.img` | Read-only | Browser, guest helper, agent program | Shared by hard link | No | Bases only |
| `<data>/checkouts/<run-id>/disk.qcow2`, a layer over a prepared checkout | `/workspace` | Working tree, the whole `.git`, ignored files, `node_modules` (gitengine/vm.go:37-41) | Private layer. Base shared per workspace + commit + uid:gid (gitengine/vm.go:175-186). Every base holds a full copy of the repository's objects (gitengine/vm.go:270-282) | **Deleted unless kept** (below) | 128 GiB virtual. A full tree of this repository is 261 MiB [disk] |
| State disk `vm-databases/<run-id>/disk.img` | Over the agent's database folders | Codex, omp, OpenCode, Copilot, Cursor, Antigravity databases (harness/harness.go:581,657,687,748,794,820) | Private per session | **Yes**, until the session is deleted (scheduler/vm_sessions.go:142-148) | 1 GiB virtual |
| Member home, a file service over vsock | `$HOME` | Agent logins, Claude Code and Codex conversations, `npm -g`, `cargo install` and `pip --user` installs (guest/home/home.go:1-5; scheduler/environment.go:660-670) | Shared per member | Yes | 113 GB for all homes |

Shared stores beside these [server]: base images 75 GB in 49, cache pools 37 GB in 4 pools (largest 18.7 GB), prepared checkouts 25 GB in 102, programs 9 GB.

Four facts decide the design:

- **Only the checked-out branch leaves the VM.** A release commits `git add -A` as `wip:` and publishes HEAD to the workspace repository on the server (gitengine/vm_guest.go:181; gitengine/vm.go:296-316). A stash, or a branch or worktree head that no workspace branch or tag already contains, goes nowhere, so the whole checkout disk is kept (gitengine/uncarried.go:26-34,189-191,419-428). Why 11 of 13 were kept is not known; this is the likely reason [idle].
- **Nothing carries ignored files.** No code copies `.env`, a local database or `node_modules` into a new sandbox. A kept checkout does it by accident (gitengine/reopen.go:92-98; docs/failure-handling.md:3318-3324).
- **A new sandbox reruns the setup script, inside a 5-minute bound.** The result is kept per VM, never across VMs (runtime/vm/engine.go:866-878). A launch gives the script no time limit (docs/environments.md:876-878), but a resume's whole build must finish in 5 minutes (scheduler/sandbox_start.go:22-26). A workspace with a 6-minute setup can launch and cannot resume.
- **A warm cache is luck.** A session's cache layer is published to the member's pool only when its VM is powered off or deleted after a clean sync, and the publish is skipped when the pool moved on, when three generations are in use, when another publish runs anywhere on the server, or when space is short (runtime/vm/home.go:58-85; vmimage/cache.go:137-171,263-285). A save publishes nothing.

### The proposed layout

```mermaid
flowchart TB
  subgraph TS["Kept with the session, on the team server"]
    REFS["Workspace repository: session branch"]
    HIST["Session store: diff history + carried git work; transcript; database row"]
    HOME["Member home"]
  end
  subgraph SH["Shared and read-only, on the VM machine"]
    IMG["Base image, agent program, helper, browser"]
    PREP["Prepared checkout (per workspace + commit)"]
    POOL["Cache pool (per member + workspace; later an opt-in workspace seed)"]
  end
  subgraph VM["VM folder: private, rebuildable, deleted at release"]
    ROOT["root layer"]
    CACHE["cache layer"]
    SCR["scratch: /tmp, Docker, swap"]
    MEM["saved RAM"]
  end
  CO["checkout layer"]
  STATE["state disk (kept; parked on the team server when sessions run on other machines)"]
  IMG --> ROOT
  POOL --> CACHE
  PREP --> CO
  CO -. "at release: publish, verify, then delete" .-> REFS
  HOME -. "file service" .-> VM
```

| Thing | Where it lives | Shared | Survives release | Budget | Change from today |
| --- | --- | --- | --- | --- | --- |
| `/tmp` and build scratch | Scratch disk | No | No | 16 GiB + swap, by the disk's own size: a full disk is "No space left on device" in the guest | None in size. It stops outliving a finished session by 47 hours |
| Nested Docker images and volumes | Scratch disk | No | No | Inside the 16 GiB | None. Said at release. Pull time after a re-create: not measured |
| Build cache | Cache layer over a pool | Pool: one member in one workspace. Later, opt-in: a seed for the workspace | Pool yes, layer no | Layer: to be set from M5. Today's 32 GiB virtual stays until then | Workspace joins the pool key. Layers die at release. Track 2 |
| Checkout and git objects | Checkout layer over the prepared checkout | Base per workspace | The work yes: the branch, plus what track 1 carries. The disk only when something cannot be carried | About 1 GiB private (guess) | Track 1 |
| Ignored files a person needs | In the checkout while a sandbox exists | No | No by default. `.env` is rebuilt by the setup script from workspace secrets (docs/environments.md:942-956). Opt-in per workspace: named files are kept per session, outside git | 64 MiB per session if on | Decision 13: not now |
| Installed packages | System packages: root layer. `npm -g`, `cargo install`, `pip --user`: the home | Home per member | System packages no. Home installs yes | Root layer mean 0.1 GB today | None. The release note already says system packages go |
| Environment definition | Base image or the member's saved environment, plus the workspace setup script, variables and secrets (scheduler/environment.go:117-171) | - | Yes | - | None |
| Agent databases | State disk | No | Yes | 1 GiB | With several machines it parks on the team server at release (track 3) |
| Conversation state | Home (Claude Code, Codex), state disk (OpenCode and others), transcript | - | Yes for agents that can reopen it | - | None. Sessions that cannot reopen their conversation are exempt from early release (section 3) |
| Member home | Team server, file service | Per member | Yes | Out of scope | None |
| Saved RAM | VM folder | No | No | Process memory, mean 0.8 GB today | Not written for a finished session |

### Track 1: carry the git work, so "keep the branch" is true

Each session already has its own object store on the server, beside its checkout, that holds its diff history (gitengine/snapshot.go:22-28). It is private to the session and is deleted with it. That is where carried work goes.

At release, after the `wip:` commit and before the checkout disk is deleted:

1. Record what the checkout holds: each local branch, each local tag, each stash entry, each linked worktree head, which branch HEAD is on, and the staged tree where it differs from the working tree.
2. Copy those objects into the session's own store and write the list there.
3. Verify the list against what the store now holds. Only then delete the disk. Any refusal, timeout or mismatch keeps the disk, as today.
4. On resume, a guest step restores branches, tags and stashes from the list, after the branch is set up and before the diff watch starts. This step is new: today a resume only writes metadata on the server (gitengine/reopen.go:116-127), though the server-to-VM pack path exists (gitengine/spare.go:105-112).

Why not ordinary branches in the workspace repository, which would be less code? A stash made with `git stash -a` holds ignored files such as `.env`, and anything in the workspace repository is copied into every later prepared checkout of that workspace, because a prepared checkout is a local clone (gitengine/vm.go:270-282). One member's secrets would land in another member's sandbox. The same reason rules out keeping ignored files as git objects there.

What still keeps the disk: a merge or rebase in progress, nested repository changes, a dirty linked worktree, a worktree outside the checkout (for example under `/tmp`), and anything over the copy bound. Those sessions are listed with the disk's size, and the disk is never deleted without a person.

Two gaps in today's check that this track must close, both read from code by a reviewer and not run: a local tag on a commit no branch holds is not looked for (gitengine/uncarried.go:95-143,419-428), and a staged version that differs from the working tree is replaced by the `wip:` commit (gitengine/vm_guest.go:164-185).

### Track 2: warm caches

Step one, small (step 12): the pool key becomes member + workspace. Today a build in one workspace feeds the same member's sessions in every other workspace (runtime/vm/home.go:51-56). Sessions keep publishing to their own pool as now. Existing pools go cold once.

Step two, opt-in per workspace and gated on M4 and M5: a **prebuild**. When the base branch head moves (rate limited), a throwaway VM with no member home, no agent and no session credentials runs a build command the workspace declares, at the base branch head. Its cache disk is flattened into a read-only seed for that workspace. Sessions of the workspace layer over the seed and stop publishing. Only code already on the base branch writes anything shared.

Why not more, as the first draft of this document proposed (also capturing the setup result and a checkout with dependencies installed)? The reviews found real breaks, all traced in code:

- The setup script is a per-launch program. It may use secrets and the home, and would bake a secret into a shared image (docs/environments.md:860-878,942-951).
- A checkout that has booted once no longer passes the guest's first-boot branch setup, so a clone of it can open on the builder's branch (guest/helper/git_linux.go:314-354).
- Installed dependencies from an older lockfile sit under a newer branch, and the same commit can need a different image per member (scheduler/environment.go:117-130).
- A cache layer takes the size of its base, and the guest trim deletes Go build entries older than 2 hours once the filesystem is half full, which would eat a seed (vmimage/store.go:278-288; guest/helper/cache_linux.go:18-68). The trim must learn to spare the seed before a seed ships.

Cost of the prebuild: CPU on every base head move, on machines where CPU runs out first (section 5), and one or two seeds per workspace per VM machine. Size both from M4 and M5 before building.

## 3. Lifecycle

```mermaid
stateDiagram-v2
    direction LR
    [*] --> Awake : launch
    Awake --> Paused : idle 5 min
    Paused --> Awake : any use
    Paused --> Saved : 1 h paused
    Saved --> Awake : any use
    Awake --> Released : finished deadline / Free sandbox / disk limit after cleanup
    Paused --> Released : finished deadline
    Saved --> Released : finished deadline / subsession done / 48 h unused / disk low
    Released --> Awake : message, mail or Resume builds a new sandbox
    Released --> Closed : 30 days unused
    Awake --> Closed : Close or Mark complete
    Closed --> Awake : Resume
```

| State | Disk held | RAM held | A person sees |
| --- | --- | --- | --- |
| Awake | VM folder, checkout layer, state disk | What the guest uses, up to 9,392 MiB for the whole unit at the 8 GiB default (runtime/vm/engine.go:74-83,379-386). Mean 1.1 GB across running VMs [server] | A live session |
| Paused in RAM | Same | Same as at the pause; nothing is reclaimed (runtime/vm/lifecycle.go:671-674) | "Asleep". Any use wakes it |
| Saved to disk | Same, plus a memory file | 0 (runtime/vm/save.go:169-174) | "Asleep". Wakes in about a second |
| Released | Branches, state disk, history. A kept checkout disk if something could not be carried | 0 | "No sandbox since 14:02. Your work is on branch X." Resume beside it. With Keep pressed: "Sandbox kept until Friday 14:00" |
| Closed | The same as released | 0 | Gone from the open list. Resume still works (scheduler/resume_session.go:149-273) |

### One ladder, two clocks

The sandbox clock decides what a machine holds. The session clock decides what is in a person's list. They are separate: a release never closes a session, and a close never needs a sandbox.

| Step | Trigger | Default | Why this value |
| --- | --- | --- | --- |
| Awake to Paused | Idle | 5 min (scheduler/sleep.go:28-31) | Frees the vCPUs. A wake is 13 to 24 ms |
| Stalled turn | An agent turn with no progress for 2 h | Interrupt it and tell the person | A stuck turn holds a running VM with no bound today (section 5). It needs a progress time of its own: a stuck turn keeps resetting "last use" (scheduler/last_used.go:51-72,98-106) |
| Paused to Saved | Paused | 1 h (scheduler/sleep.go:30) | Frees the RAM. A saved sandbox survives a host restart; a paused one does not (docs/failure-handling.md:2215-2218) |
| To Released, by state | An interactive session reported finished and has been quiet for the grace | 1 h after the later of the report and the last use | The work is on the branch. If the sandbox is still in RAM at that mark, no RAM image is written and none is read back later |
| To Released, by state | A helper's current success report was acknowledged by its current parent | 15 min after the acknowledgement. Any new use or instruction cancels it | The parent fetches the branch, not the sandbox. A helper is not on the finished trigger above |
| To Released, by clock | Unused, whatever the state | 48 h (`--run-release-after`, scheduler/release_idle.go:18-19). An operator with disk to spare may set it longer | The net for unfinished work. Until it fires a wake keeps dev servers and ignored files; a re-create does not |
| Released to Closed | Released, unused, and the close check is clean (sshd/close_check.go:103-218) | 30 days | It keeps the open list from growing without end. A session with unread mail, a waiter or a live helper is skipped |
| Helper to Closed | Its parent closes | At once | Nobody is asked to end helpers |

A guest that is busy on its CPU with no agent turn and no person, such as a long test somebody started, keeps running. The idle rule already sees it (scheduler/sleep.go:987-1008). Saving it would freeze real work until the next use.

One outcome the ladder cannot hide: when a save would cross the disk limit, the VM is stopped, not saved (scheduler/sleep_halt.go:178-201). Its next wake is a cold start from its disks, with processes gone.

### No notices for a timed release

Decided on 2026-12-14: a finished session is released with no notice. That is safe when all of these hold.

1. The commit and the publish are verified before anything is deleted. Any failure keeps the checkout, as today.
2. Git work beyond the branch is carried (track 1). Until that ships, such a checkout is kept, also as today.
3. Only a quiet session is released: no turn in flight, no bytes on any connection inside the grace, no pending card, and no busy guest. The last is missing today: the idle rule checks for a busy CPU or a foreground terminal job and the release rule does not (scheduler/sleep.go:987-1008; scheduler/release_idle.go:122-149), so a silent test started after the report would be stopped at the hour.
4. A session that cannot reopen its conversation is exempt and stays on the 48-hour clock: an Isolated session whose conversation lives in the sandbox, and a Standard session of an agent with no resume command. Only Claude Code, Codex, omp and OpenCode have one (harness/harness.go:498,578,647,683).
5. A resume works. A setup script over 5 minutes no longer fails it (scheduler/sandbox_start.go:22-26). A parent can fetch a released child (children/agent.go:420-438; gitengine/engine.go:575-587). A start refused for capacity is retried, where today one failed start waits for a person's Retry and mail starts nothing meanwhile (docs/failure-handling.md:3345-3356). Any other failed start shows under Needs you.

What is plainly lost: processes and dev servers, `/tmp`, nested Docker data, ignored files, system packages installed by hand. After the hour, pull request comments are not readable until a sandbox exists again (sshd/runrepo.go:478-498).

Where a person sees it, without any push:

- Before: Details shows "Sandbox kept until 15:02" and a **Keep** control. Keep is a per-session hold with an end time and a longest duration the operator sets. It holds off timed releases and the close. It does not hold off the disk limit or a release an operator forces. No such flag exists today (scheduler/release_idle.go:122-164).
- After: the session's row shows "No sandbox" with the time. The timeline has the release note that exists today, which names the branch and what was not kept (scheduler/release_idle.go:32-45). Resume is beside it.
- On return: the first message after a release shows one line, "Building a new sandbox", while it builds.

I propose the same for the 48-hour clock: no warning, the time shown passively (decision 6). Notices that stay: the disk limit's note, an interrupted turn, a release an operator forces.

Other rules:

- "Use" is what #2667 defined: a message, typing, terminal input, a Files write, a pull request action, bytes on a connection.
- A pending permission or question card keeps its sandbox awake, as today. The card is live state in the agent: a release withdraws it and leaves only its text (scheduler/release_idle.go:351-381). Whether such a session could at least pause in RAM without losing the card is worth checking; it would stop a waiting card from holding a running VM for days.
- An end whose removal keeps failing is retried at every poll, which stops every timed release on the server (scheduler/end_job.go:672-675; scheduler/release_idle.go:216-235). This must be fixed before the ladder can be relied on.

## 4. Sleep and wake

| Tier | Latency | Source and conditions | RAM | Disk |
| --- | --- | --- | --- | --- |
| Paused to awake | 13 to 24 ms in 17 of 18 wakes. On production, 0.14 s for a VM the same server paused | Test host: docs/failure-handling.md:2193-2199. Production: commit 97934aff1, one comparison figure, not a distribution | As awake | Whole sandbox |
| Saved to awake | 0.2 to 0.7 s with the file in page cache, 1.1 to 3.4 s without. A first write to 341 MiB after it: 3 to 11 s. Three wakes at once on a slow disk: up to 17 s | Test hosts only. docs/failure-handling.md:2283-2291; docs/install.md:164-182 | 0 while saved; grows as pages are touched | Whole sandbox + memory file, which stays while the woken VM runs (docs/vm-guest.md:1544-1548) |
| Stopped (disks, no RAM image) to awake | 5 s, one figure, after a failed restore | docs/failure-handling.md:2308-2309 | 0 | Sandbox without memory file or cache layer |
| Released to awake | **Not measured.** A launch returns in 0.5 to 0.8 s on a test host with a scripted agent; a production launch takes about 9 s, 7 s of it boot and agent start. Neither includes a setup script or the conversation reopen. The whole build fails at 5 min | docs/enhanced-sessions.md:375-396; scheduler/sandbox_start.go:22-26 | 0 | 0 in the VM folder |
| New launch on a spare | 25 to 70 ms on a test host. On production 2.4 s, of which 1.9 to 2.3 s was a checkout switch since reworked (463 to 114 ms on a test host) | docs/enhanced-sessions.md:375-388; commit 0bdc03005 | A spare holds 1.3 to 1.5 GB (docs/enhanced-sessions.md:369-371) | A spare's own folder |

The pause and save tiers already meet goal 4. I propose no change to them. The 1-hour pause window rests on one measurement: 64% of wakes came within an hour of the sleep and 44% within 30 minutes (docs/failure-handling.md:2212-2213). That figure is for all sleeps, not for sessions that had finished (M2).

### Making "re-create from nothing" fast enough

In order. Step 0 decides how far to go.

0. **Measure it** (M1). A resume build logs `scheduler: sandbox build steps` (scheduler/sandbox_start.go:331). That line does not say whether a setup script ran or when the agent first answered, so a small addition is needed for those two.
1. **Fix the 5-minute bound.** A resume must be able to finish wherever a launch can.
2. **Prepared checkout.** Already there for a new launch: a layer over a prepared base takes 17 ms against 1.7 s to build one (docs/vm-guest.md:1596-1599). A resume hits it when the base commit's prepared disk still exists.
3. **Warm cache (track 2).** On this repository a build with an empty Go build cache wrote 1.3 GiB and left 620 MiB; a warm repeat wrote 91 MiB [disk].
4. **A spare for a resume.** Not possible today: a claim turns the spare's own row into the session, while a resume must keep its id (scheduler/spare_claim.go:166); the state disk and a kept checkout disk attach only at boot, and the hypervisor client has no hot-plug call (runtime/vm/engine.go:335-349; runtime/vm/chapi.go:38-92); a spare's checkout switch refuses any ignored file (guest/helper/git_switch_linux.go:97-104); and a claim opens a new conversation, not a stored one (scheduler/spare_claim.go:226-228). This is a large change. Build it only if M1 says the three items above are not enough.

## 5. RAM

### Per VM

| State | Host RAM | Basis |
| --- | --- | --- |
| Running (working, idle or paused, mixed) | Median 0.76 GB, mean 1.1 GB, min 0.38 GB, max 4.7 GB across 59 hypervisor processes during a busy burst | [server], process RSS |
| Per-VM monitor process | About 55 MiB (3.3 GB across 60 server processes) | [server] |
| Fresh idle VM | 0.16 to 0.41 GiB | Test hosts, docs/vm-guest.md:244-260 |
| Spare with an agent started | 1.3 to 1.5 GB | Production, docs/enhanced-sessions.md:369-371 |
| Unit ceiling at the 8 GiB default | 9,392 MiB: guest RAM plus 512 MiB of headroom, one limit for the whole unit | runtime/vm/engine.go:74-83,379-386 |
| Saved, released, closed | 0 | runtime/vm/save.go:169-174 |

Not measured: the split between working, idle and paused (M3).

The memory design is already careful: free page reporting, a 10-second guest page-cache trim, reclaim of cold pages to guest swap, lazy copy-on-write restore (runtime/vm/engine.go:88-92,623; guest/helper/trim_linux.go:15-66; docs/vm-guest.md:287-327,1374-1380). Admission counts memory in use, not limits (scheduler/capacity.go:42-52,109-111). Under pressure the guard saves paused VMs first, then idle ones, then working ones (scheduler/vm_memory.go:274-334), so paused RAM is soft. I propose no change to any of it.

### What holds RAM today without need

From [idle], each line re-read at c3dc4d59d. None of these is free to change: each proposed rule is a decision (section 8).

| State | Holds | Until | Source | Proposed |
| --- | --- | --- | --- | --- |
| Waiting on a process, even a stale one | Awake VM | No bound; never released | scheduler/sleep.go:794-795; scheduler/last_used.go:55 | Count them first. Staleness is inferred from quiet, and a silent download is alive, so no rule until the count says it matters |
| Stalled turn (23 h seen [idle]) | Awake VM | No bound | scheduler/sleep.go:840-841; scheduler/last_used.go:71 | Interrupt after 2 h without progress and tell the person |
| Disconnected Enhanced session | Awake VM | 48 h | scheduler/sleep.go:835-836 | Let it sleep like any idle session |
| Person's pause, usage limit | Paused or awake VM | 48 h | scheduler/sleep.go:814,816 | Let it be saved like any idle session |
| Permission or question card | Awake VM | 48 h | scheduler/sleep.go:818-819,840 | No change (see section 3) |
| Sessions in containers, other than Enhanced Claude Code | Running container | 48 h | scheduler/sleep.go:896,924-930 | Out of scope here |
| VM whose checkout is a virtio-fs share | Cycles paused 1 h, awake 5 min; never saved | 48 h | runtime/vm/save.go:75-81; scheduler/sleep_vm.go:257-279 | None seen on the server: no virtiofsd processes of note [server] |
| Spares, up to 16 | 1.3 to 1.5 GB each | 8 h, or pressure | scheduler/spare.go:27-45 | By design |

### Density on larger machines

An estimate from one busy reading of one server. It is not a forecast.

What the reading gives: 139 session folders; 59 running VMs holding 66 GB plus 3 GB of monitors; 32 cores at load 19 to 40; 495 GB private disk in 147 folders [server].

Per 100 sandbox folders, scaled from that over all 147: about 40 running VMs and 47 GB of RAM; about 22 busy cores; about 340 GB of private disk, before shared images and checkouts.

| Machine | By RAM (a tenth kept free, scheduler/capacity.go:109-111) | By CPU | By disk today (85% usable, private only) | First limit |
| --- | --- | --- | --- | --- |
| 256 GB, 2 x 1 TB, 48 threads | About 490 | About 220 | About 500 | CPU |
| 1 TB, 2 x 4 TB, 256 threads | About 1,900 | About 1,200 | About 2,000 | CPU |

Reading:

- CPU runs out first on both machines, under either design. RAM is not the problem: the live server reports 61 GB used of 251 GB [server]. That is less than the 69 GB summed over processes because process figures count shared pages more than once.
- Disk is the pressing problem **on today's server**, because of how fast it grows: 1,007 GB of 2,048 GB used, growing 36 GB in 44 minutes during the burst, about 1.2 GB per new sandbox in its first half hour [server].
- What the proposal changes with several machines is not density. It is that a sandbox-holding session is tied to its machine, and today every open session is one. After the core plan only sessions in use or in progress are. With track 3 a released one can be placed anywhere.
- How many of 100 open sessions would still hold a sandbox under the proposal is **not measured** (M6). If 30, private disk per 100 falls from 340 GB to about 100 GB; if 60, to about 200 GB.

## 6. Fit with several machines

| Lives on | What |
| --- | --- |
| Team server | Database, workspace repositories, each session's own store with its diff history and carried git work, transcripts, member homes, setup scripts and secrets. In track 3: the state disk of a released session, and any kept files |
| VM machine, per sandbox | VM folder, checkout layer, attached state disk, saved RAM. The plan keeps all of these on the VM's machine and never copies them (plan:852-861) |
| VM machine, shared read-only | Standard image, helper, browser: per machine. Cache pools and seeds, prepared checkouts, saved environments, agent program disks, staged checkout packs: per team. Hard links tie them to the VM's filesystem (docs/install.md:199-201) |

What crosses the tunnel between a VM machine and a team server:

- In the plan already: control calls, guest streams (helper, git service, home file service, forwarded sockets), and bulk transfer of checkout packs, program disks and local images (hostproto/hostproto.go:41-53; plan:857-858). The bulk path is not in use yet, and a remote machine today refuses any VM with a home, checkout, cache, state disk or program disk (hostvm/hostvm.go:415-429).
- New with this proposal: carried git work (objects through the guest git service), and in track 3 the state disk at release and at re-create. Its allocated size is not measured (M6). A full 1 GiB at 1 Gbit/s is about 9 s.
- Never: caches, scratch, saved RAM. They are rebuilt where they are needed.

What changes when a session and its team server are apart:

- **The home** is served over the tunnel. The plan's speed gate passed at about 11 ms round trip and needed a fix at 41 ms (plan:949-951). So a team's VM machines sit in the team server's region. Each remote VM costs the team server about 30 MiB (plan:1402).
- **Cache pools and prepared checkouts** are per VM machine, built there from a pack the team server sends. The plan proposes that placement prefer a machine that has the image (plan:574-590); it should also prefer one that has the team's cache. A miss is a slow first start, not a failure.
- **Saved RAM** ties a session to its machine. Restore on another CPU model is not established, and the plan never moves a sleeping session (plan:646-659,1532-1533).
- **Release, then re-create on another machine**, is how a session would move. This is a change to the plan: placement is written once today (plan:1153-1154), and the state disk is never copied (plan:856). It needs a protocol, not a file copy: the state disk travels with its directory map (scheduler/vm_sessions.go:68-72,157-187) and may hold login files, so it is credential-bearing; the steps (park, receipt, source retired, placement changed) must be journaled like the plan's other host calls (plan:438-499); placement stays pinned while any step's outcome is unknown, because the plan forbids a second copy on silence (plan:1043-1057). A released session then has no machine, which needs a state of its own: "not placed", distinct from a machine that is lost. A session with a kept checkout stays pinned until a person discards it. Until the park exists, the state disk of a released session sits on one machine with no second copy. This belongs with drain in the plan's phase 2 (plan:1427-1431).

Tenant separation for everything shared:

| Shared thing | Scope |
| --- | --- |
| Standard image, helper disk, browser disk | The machine. Public content it pulls or builds itself, resolved by digest |
| Cache pool | Team + member + workspace. Written only by that member's sessions in that workspace |
| Opt-in workspace seed | Team + workspace. Written only by the prebuild, never by a session |
| Prepared checkout, staged packs | Team + workspace + commit |
| Saved environment, agent program disk | Team + member |
| VM folder, unit name, records | A key the machine assigns |

Four rules follow.

1. No build cache is shared across teams, even for public modules. It is a write path between tenants and shows one tenant what another downloads.
2. While sessions publish their caches, the pool stays per member. Widening the key to the whole workspace before publication stops would let one member's build output reach another's sessions.
3. Keys are not enough. The several-machines plan is written for one person or team on machines of their own (plan:3-5), and a host trusts its one primary. Before two teams share a VM machine, the host's own interface must be scoped by the authenticated connection: which VMs a team server may list, call, stream to and hold, and which staged files it may see. The team identity is assigned by whoever operates the machine, never supplied by a team server, since each team server picks its own workspace and session ids. The freeze a host applies when it loses its team server must be per team too: the one call for it today acts on every VM on the host (hostproto/hostpb/host.proto:105-106). The alternative is dedicated VM machines per team until that exists.
4. Disk pressure and CPU must know about teams. Today's reclaim order looks at age and size only, and drops saved RAM of every session, oldest first, before it releases any sandbox (scheduler/reclaim.go:146-160,203-222). CPU is weighted per VM with no team level, and admission has no CPU term (runtime/vm/priority.go:18-22; scheduler/capacity.go:42-52). On a shared machine one team's writes or builds would cost another team its saved RAM, its sandbox or its speed. What must hold: the machine keeps each team's own bytes in an inventory that does not depend on live VMs (a kept checkout and a cache pool outlive theirs); each team has a disk share that does not shrink when another team arrives; only a team over its share can lose anything to pressure; a team that cannot be reclaimed has its writers frozen and is refused new sandboxes, and pressure does not move on to a neighbor; a RAM image the machine's memory guard wrote is not charged to the session; and CPU weights get a team level.

## 7. Where I agree and disagree with the co-founder

His position, in his words: "sandboxes need to be ephemeral", "we nuke the sandbox but keep the branch", "if users want to resume work they can just spin up a new sandbox", "sandboxes are supposed to be disposable".

**Agree.** The sandbox should be disposable, and the release path he built is the right mechanism: it commits, publishes, removes the VM folder and keeps the session open (scheduler/end_job.go:232-351). Background sessions already work this way. The core plan is his model with better triggers. With several machines it is also what lets a session leave one.

**Where today's code falls short of that model.** These are gaps in a change that is one day old, not faults in the direction.

- "Keep the branch" keeps one branch. In 11 of the first 13 releases something else in the checkout forced the whole disk to stay, and nothing removes it while the session is open [idle].
- "Just spin up a new sandbox" has never been timed, reruns the setup script, and fails when that script takes over 5 minutes.
- #2667 removed the two automatic closes (7 days idle, 24 hours for a finished subsession). Since then no interactive session closes on its own, so the open list can only grow.

**Where I disagree.**

- One clock is the wrong trigger for a finished session. It needs no sandbox after an hour. Whether release by state frees more than a 24-hour clock would is a **guess** until M6 gives the split of sandboxes by state; the two largest folders on the server, both finished, are the evidence so far.
- "Ephemeral" should not reach work in progress on a short timer. A paused or saved sandbox costs no RAM after an hour and wakes in a second. That is an advantage over tools that rebuild on every return, and the 48-hour clock already protects it.

**What becomes of the 48-hour release.** It stays at 48 hours as the net under the state rules. It sends no warning; Details shows the time, with Keep. An operator with disk to spare may set it longer, because until it fires a wake keeps everything.

**What becomes of the 32 GiB limit.** He questioned it himself. A limit is needed: 64 sessions at the cap would fill 2 TB [disk]. The number can stay. Two things change.

- What it counts. A shared checkout base is charged to whichever session holds the last link (runtime/vm/disks.go:69-72,86-107). CLO-193 is fixing that for the limit (`origin/cloudfield/charge-session-own-disk-use`, f93c6945a).
- What it does. Today the limit already freezes the sandbox, then commits and publishes the work, then removes it (scheduler/end_job.go:269-277; scheduler/release_idle.go:295-316). The new part is the cleanup between the freeze and the removal. But the cache trim at 80% runs once, only while awake, and a jump past both lines skips it (scheduler/disk_limit.go:229-243). Proposed, as [disk] recommends: at the limit, freeze the session's processes, run one bounded cache trim, sync and measure again. Under the limit: continue. Still over: release as today. With private cache layers at 209 GB against 185 GB of scratch [server], the trim has something to free.

## 8. Decisions

Revised on 2026-12-14 after the first reading. Three were answered then and are marked; every other row is open. The list was re-derived for machines that several teams share, and merged where two decisions always go together.

| # | Question | Pick | Alternative | What the pick costs | Users see it | One team's own machine, or machines shared by teams |
| --- | --- | --- | --- | --- | --- | --- |
| 1 | Adopt the rule (nothing a person cannot rebuild lives only on the sandbox's disks) and the core plan? | **Decided: yes** | - | The tracks below | No | Same |
| 2 | Release a finished session's sandbox 1 h after its report or last use, with no notice? | **Decided: yes, no notice.** The five conditions in section 3 come with it | A longer grace. It is a setting | A follow-up after the hour pays a re-create; its time and CPU are not measured (M1) | Yes: "No sandbox" on the row | Same |
| 3 | Release a helper once its parent has the result? | **Decided: yes.** Proposed detail: 15 min after the parent acknowledges the current success report | Another delay | A parent that still needs the child must hold it | Agents | Same |
| 4 | How long does unfinished work keep its sandbox? | 48 h on one team's machine, as today. Longer where disk is not short, as a setting | 48 h everywhere | Disk held longer; a wake in place of a re-create for anyone who returns inside the window | Yes | Differs: the operator of shared machines sets it, and may set it per customer |
| 5 | Does a session close on its own 30 days after a release, if unused and its close check is clean, and do finished helpers close with their parent? | Yes | Never without a person (today) | A wrong close surprises someone; it stays resumable | Yes | Same |
| 6 | Send no warning before a timed release; show the time in Details and offer Keep, bounded by the operator? | Yes | A 24 h warning under Needs you before the clock release | Someone who never opens Details loses a dev server or an ignored file without being told first | Yes | Same |
| 7 | Interrupt an agent turn that has made no progress for 2 h and tell the person; let a person's pause, a usage limit and a disconnected agent sleep like any idle session? | Yes, early. A stale process wait: only after counting how many there are | Show the stall and wait for a person (today) | An interrupt lets queued prompts run on partial work | Yes | Matters most on shared machines, which are sized for running sessions |
| 8 | Track 1: carry git work into the session's own store before a checkout disk is deleted, and never delete a kept checkout without a person? | Yes | Publish it as ordinary branches (less code, but exposes stashed ignored files); or delete kept checkouts after 14 days | A careful build, since it moves real work. Kept disks stay until a person acts | A little | On one machine, size it with M7 first. On shared machines do it regardless: a kept checkout is the only copy of that work |
| 9 | At the per-session disk limit: count own bytes only, freeze the session's processes, trim caches once, measure again, release only if still over? | Yes | Today's behavior | One more step before a release. The freeze must be of processes inside the guest, not of the VM: the trim runs in the guest and refuses a halted VM (runtime/vm/cache_trim.go:17-45). The trim covers only the Go build cache today (guest/helper/cache_linux.go:48-68) | A little | The number (32 GiB default) is the operator's setting |
| 10 | Before two teams share a VM machine, must all three hold: the host's interface and its link-loss fence are scoped per team; each team has a CPU share; and only a team over its disk share can lose anything to disk pressure? | Yes, all three, before the first shared machine | Give each team its own machines at first | Work in the host packages, per-team sums that do not depend on live VMs, a team level in CPU weights | No | Shared machines only |
| 11 | Scope each cache pool to one member in one workspace, with a size cap set from M5 and a trim across all tools? | Yes | Leave pools per member with a Go-only trim | Existing pools go cold once | No | Same |
| 12 | May a released session be re-created on another machine, with its state disk parked on the team's server and an explicit "not placed" state? | Yes | A session stays on one machine for life | A journaled park step. Kept checkouts still pin their session. A colder first start | A little | Any setup with more than one VM machine |
| 13 | Not now: keeping named ignored files across a release; a pre-booted spare for a resume; closing a session when its pull request merges; a workspace prebuild? | Not now. Revisit the spare after M1 and the prebuild after M4 and M5 | Build any of them now | `.env` comes from workspace secrets in the setup script. A re-create is as slow as M1 says | No | Same |

No change proposed: pause at 5 minutes, save at 1 hour, the memory design, the home, the scratch disk size.

## 9. Build order

Size: S is one small pull request, M is a few, L is a multi-week track. "Now" marks steps that need no decision: measurements, faults that exist today, or work in progress.

| # | Step | Size | Risk | Now | Needs |
| --- | --- | --- | --- | --- | --- |
| 0 | Measurements M0 to M7, with the small logging additions M1 needs | S | None | Yes | - |
| 1 | Charge a session only for its own disk use at the limit. **In progress under CLO-193** (f93c6945a). A fair-reclaim change is reported under the same ticket; no branch for it was found | S | Low | In progress | - |
| 2 | An end whose removal keeps failing no longer stops every timed release | S | Low | Yes | - |
| 3 | `subsession fetch` works on a released child | S | Low | Yes | - |
| 4 | A resume is not failed by a setup script a launch would allow; a start refused for capacity is retried | S | Low | Yes | - |
| 5 | Fix the docs that still describe the removed closes (docs/failure-handling.md:3040-3042) | S | None | Yes | - |
| 6 | A progress time separate from last use; stalled-turn interrupt; pause, usage limit and disconnected sessions sleep | S each | Low to medium | No | Decision 7 |
| 7 | Finished deadline: release 1 h after the report or last use, with the busy-guest check. "No sandbox" on the row | S to M | Medium | No | Decision 2 (decided), steps 2, 3, 4 |
| 8 | "Kept until" in Details and the Keep hold | S | Low | No | Decision 6 |
| 9 | Helper release after the parent's acknowledgement; close with the parent | S | Medium | No | Decisions 3 (decided) and 5, steps 2, 3, 4 |
| 10 | Disk limit: freeze, trim across all caches, measure, then release | M | Medium | No | Decision 9, step 1 |
| 11 | Close a session 30 days after a release if unused and clean | S | Low | No | Decision 5 |
| 12 | Cache pool key gains the workspace; pool cap | S to M | Low | No | Decision 11, the M5 baseline |
| 13 | Track 1: carry into the session's store with a verified list; guest restore step; local tags and the staged tree | M to L | Medium to high | No | Decision 8 |
| 14 | Shared machines: host interface and fence scoped per team; keys the machine assigns | L | High | No | Decision 10 |
| 15 | Shared machines: per-team inventory, disk share, over-share-only reclaim, CPU share per team | M to L | Medium | No | Decision 10, steps 1, 14 |
| 16 | State disk park with its directory map, journaled; a "not placed" state; a released session placed like a new launch | L | High | No | Decision 12, step 13 |

Steps 0 to 5 can start now. Steps 6 to 11 are the core plan. Step 12 is track 2, step 13 is track 1, steps 14 to 16 are track 3 and ride on the several-machines plan's phases 1c, 1d and 2.

## 10. What to measure before any choice that is hard to undo

Aggregates only. No home, login file or session content is read.

| # | Measurement, exactly | Decides |
| --- | --- | --- |
| M0 | Since #2667 merged (2026-12-13 13:40Z): releases logged per day, how many kept a checkout, and the filesystem free-space change around ten of them. Whether any end is stuck retrying | What the 48 h release does as built; whether step 2 is urgent |
| M1 | For every resume of a released session: the `scheduler: sandbox build steps` line, plus whether a setup script ran and the time to the agent's first output. p50 and p95 per step, failures and timeouts counted | Checks the 1 h grace (decision 2); the spare (decision 13). Record CPU time per step too, not only wall time: a re-create is paid in CPU when people return |
| M2 | From the database: of sessions that reported finished in the last 30 days, the share that got a person's message within 1 h, 6 h, 24 h and 48 h of the report | Checks the 1 h grace |
| M3 | For every VM unit: `memory.current` and `memory.stat` joined to the session's state (working, awake idle, paused, spare). Median and p90 per state | The density table; whether the pause window should move |
| M4 | Setup script wall time per workspace on a new sandbox | How many workspaces step 4 affects; what a prebuild could save |
| M5 | Two sandboxes of this repository on a branch 50 commits from `main`: first server build and first dashboard install, once over the member's pool as it is today and once over a cache built only from `main` in a prototype. Wall time, and host blocks allocated in the cache layer. Take the member-pool baseline before step 12 changes the key | Decision 11's cap; the prebuild (decision 13) |
| M6 | Open sessions by state (working, finished, answered, waiting, needs-you, released) and how many are subsessions; private allocated bytes per state by file kind; allocated bytes of state disks | The disk row of the score table; decision 2's effect; track 3's park cost |
| M7 | For the kept checkouts so far: the kinds in their `uncarried` records, as counts, with failed commits, refused copies and unknown counted separately | Decision 8 |

Choices that are hard to undo, and what each waits for: deleting kept checkouts by age (decision 8; my pick is not to); the scope keys and host interface for shared machines (decision 10; changing them later means rebuilding every store); removing per-member cache pools in favor of a seed (rebuildable, but a bad week if M5 is wrong). Automatic release and close are reversible per session.

## How this was checked

- Four readers (Claude Opus) re-read the code by area at c3dc4d59d and verified the lines cited: storage, sleep and RAM, the release and re-create path, the several-machines plan.
- Both research reports were read in full.

| Round | Reviewer and model | Findings fixed | Findings answered without a change |
| --- | --- | --- | --- |
| 1 | Fresh Claude Opus, as the co-founder, an infrastructure engineer and a founder | 29 of 30 | 1 |
| 1 | Codex gpt-6.3-astra subsession (review at a91f5da3c) | 44 of 49 | 5 |
| 2 | Fresh Claude Opus, the fixes only | 16 of 16 | 0 |
| 3 | Fresh Claude Opus, the revision of 2026-12-14 (review at 3d99ad0ee) | 25 of 25 | 0 |
| 3 | Codex gpt-6.3-astra subsession, the same revision | 25 of 25 | 0 |

Round 3 also read an operator's note on shared machines that is not in this repository; some of its findings were fixed there.

What the reviews changed:

- **Secrets.** The draft stored `.env` as a git commit under a hidden ref. Both reviewers showed that prepared checkouts are local clones, so the object would reach every member's sandbox in the workspace. Kept files are now outside git, opt-in, and not in the plan by default.
- **A minimal plan.** The draft offered only the full design. It now leads with a core plan in the co-founder's shape and makes the larger pieces gated tracks.
- **The prebuild shrank** from three captured disks to an opt-in cache seed, after four traced breaks (section 2).
- **Fair dating.** The server readings predate the effect of #2667 and #2671; the draft blamed 114 open sessions on a change 10 hours old.
- **The disk limit.** "Freeze and ask" became "freeze, trim, measure, then release", which holds no disk while a person decides.
- **The numbers.** The density table was rebuilt on the second server reading; the draft's "over 2,000 by disk" did not follow from its own inputs.
- **Triggers.** The finished timer is now a stored deadline; the subsession trigger waits for the parent's acknowledgement; the merge trigger is squash-aware and no longer releases at once; a permission card no longer sleeps.
- **The several-machines section** no longer claims the plan parks state disks or that image-aware placement is built; it says what it changes in the plan.
- About 20 citations were corrected.
- **Round 3.** Carried git work moved from ordinary branches to the session's own store, because a stash can hold ignored secrets. The finished release gained a busy-guest condition and excludes helpers. The 2-hour rule was split, so a long test a person started is not frozen. The shared-machine conditions came back as a decision and two build steps. The automatic close needs a clean close check. "No notice" was scoped to timed releases.

Answered without a change:

- *Defer automatic release until measured* (Codex). Kept as proposed, with the resume fix as a precondition, and steps 0 to 5 only make a fetch and a resume that fail today succeed.
- *Keep per-member pools untouched* (Codex). Adding the workspace to the member's key narrows sharing and widens nothing; the workspace-wide seed stays gated on the prebuild.
- *Dedicated hosts first* (Codex). Not taken: sharing machines between teams is the stated aim, so section 6 says what must be scoped first.
- *Fold decision 1 into a plan choice* (Opus). Done as a table in section 1, and decision 1 kept as the single yes or no on it.
- *Rank the disk limit against the host reserve, Keep and a projected save* (Codex). Not decided here: the host's own sweep and reserve are unchanged, and Keep does not override the disk limit.
- *Restore every stash's reflog order and worktree index* (Codex). Out of the first version: such checkouts keep their disk.
