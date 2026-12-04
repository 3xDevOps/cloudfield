# Research 04: events, fleet health, subsessions, roles, memory, usage, timers

Facts from code and docs at the current checkout. Paths are relative to the
repo root; `file:line` points at the claim. "not found" means a grep of
`internal/` found nothing. Nothing here is a design.

## 1. Server events a liaison could wake on

### 1.1 The bus

- One in-process pub/sub bus. `events.Bus` has `Publish`, `Subscribe`, `Close`
  (`internal/events/bus.go:126`). The comment says it is a seam so it could be
  externalized later; the in-process one is the only implementation
  (`internal/events/bus.go:123-125`, `internal/events/inproc.go`).
- Every event needs a `WorkspaceID`, else `ErrNoWorkspace`
  (`internal/events/bus.go:19-23`). Events with no workspace use the scope
  `events.ServerScope = "server"` (`internal/events/device.go:9-11`).
- With an `EventLog` attached (SQLite, `internal/events/sqlitelog.go`) every
  event is persisted with a global, gapless `Seq`; `Subscribe` with
  `Replay: true, AfterSeq: n` replays from a cursor, then goes live without
  gaps (`internal/events/bus.go:81-98`, `:146`).
- `Filter` selects by `Workspace`, `Run`, `Runs`, `Types`
  (`internal/events/bus.go:35`). Per-subscriber buffer is 256 by default;
  when full the oldest event is dropped and `Dropped()` counts it. Publishers
  never block (`internal/events/bus.go:100`, `:81-98`). A consumer that sees
  drops re-subscribes from its last cursor.
- Clients get the same stream over the SSH events subsystem and the
  dashboard WebSocket, both built by `events.SubscribeWire`
  (`internal/events/stream.go:24`). Payloads that implement `Recipient()`
  (`private`) go to one member only (`internal/events/stream.go:49`); run- and
  repo-scoped payloads are filtered by the member's workspace reach
  (`internal/events/stream.go:56`).
- In-server consumers today: the watch service (`internal/watch/service.go:329-345`),
  the usage-fallback mover (`internal/scheduler/usage_fallback.go:483-490`),
  the subsession dispatcher, which follows `run.status`
  (`internal/children/service.go:147`).

### 1.2 Event types (all registered `Type` constants)

`run.status`, `run.retention`, `run.input`, `run.deleted`, `workspace.deleted`,
`run.title`, `run.children`, `run.protected`, `run.controller`, `run.mode`,
`run.model`, `run.effort`, `run.sleep`, `run.archived`, `run.outcome_seen`,
`run.finish_opened`, `run.review`, `run.diff`, `run.cost`,
`workspace.presence`, `run.typing` (ephemeral), `workspace.timeline`,
`git.branch`, `run.agent`, `sync.conflict`, `workspace.room_message`,
`workspace.evidence_packet`, `memory.change` (`internal/events/event.go:26-97`);
plus `workspace.budget` (`internal/events/budget.go:7`), `member.changed`,
`member.merged` (`internal/events/member.go:8,24`), `member.device`
(`device.go`), `run.pr` (`internal/events/pr.go:11`), `coord.message`,
`coord.message.acked` (`internal/events/coord.go:6-7`), `server.update`
(`internal/events/serverupdate.go:9`), `run.overlap`
(`internal/events/overlap.go:13`), `run.usage_limit`, `run.account`
(`internal/events/usagelimit.go:7,25`), `watch.changed`
(`internal/events/watch.go:8`), `run.wait.changed`
(`internal/events/wait.go:7`), `workspace.access`, `member.access`
(`internal/events/workspace_access.go:7,12`), `assistant.notice`
(`internal/events/assistant.go:5`), `assistant.cards`
(`internal/events/assistant_cards.go:8`).

### 1.3 The wake conditions, one by one

| Condition | Event? | Where / how |
| --- | --- | --- |
| Session asks permission or question | Event | `run.input` carries the complete pending set of `RunInputRequest{id, session_id, kind, title}` (`internal/events/event.go:189`, `internal/domain/input.go:13-18`). No prompt text. Kinds `permission`, `question`, `form`, `extension_ui` (`internal/sshd/attention.go:271`). The text is read through `attention.list` (`internal/sshd/attention.go:329`). A Default-tier `sudo` is a `permission` request with id prefix `sudo-` (`internal/domain/input.go:20-28`). |
| Session goes `needs-you` (blocked, needs-input, usage limit, interrupted, disconnected, unseen failure) | Event (as a status change) plus computed rule | `run.status` payload carries `state` (activity), `reason`, `cause`, `wait`, `stalled` (`internal/events/event.go:127-157`). The rule is `Run.NeedsAttention(paused)` (`internal/domain/domain.go:230`): live and (`needs-you` or `disconnected`, or `failed` and unseen and not a held subsession outcome). |
| Session reports success/failure/blocked/needs-input/waiting/answered | Event | A `workspace.timeline` event with `kind: report`, `report_id`, `outcome`, `summary`, `next_action` (`internal/events/event.go:459-471`, published at `internal/coord/report.go:224`). Plus a `run.status` transition with `cause: report` (`internal/events/event.go:160-170`). |
| Session goes idle / quiet | Computed state, also carried in `run.status` | `RunActivity` values `working, waiting-agents, waiting-ci, waiting-tools, waiting, needs-you, finished, answered, failed, disconnected` (`internal/domain/domain.go:118-133`). `RunActivity.Quiet(reason)` is true for any waiting kind, `answered`, and a `needs input:` question (`internal/domain/domain.go:160-168`). No separate "idle" event; the liaison reads `activity` + `StatusChangedAt`. |
| Possible stall (quiet turn timer) | Event (status), no named event | The scheduler parks the run with reason prefix `stalled: ` and `cause: stall` (`internal/scheduler/activity.go:52,292`; reason text `internal/scheduler/liveness.go:99-104`). Limits per phase: `--first-event-grace`, `--stream-quiet-grace`, `--stall-threshold` (`docs/failure-handling.md:2118-2131`). A possible stall shows as **Possibly stalled** under Working and is never Needs you (`docs/failure-handling.md:2133-2136`), so `NeedsAttention` is false for it. |
| Stalled (a held fact: owed wake, PR ready not queued, message behind turn) | Event | `run.status.stalled` = `owed-wake`, `ready-not-queued`, `message-behind-turn` (`internal/domain/domain.go:182-194`); shows in `attention.list` as `Stalled: ...` (`internal/ops/attention.go:110-114`; `internal/sshd/attention.go:449-474`); definitions `docs/failure-handling.md:146-159`. |
| PR merged | Event, only for PRs recorded on a session | `run.pr` with `state`, `merged_at` (`internal/events/pr.go:11-21`). Published when a watch's poll reads a changed PR (`internal/watch/pr_source.go:515`) or on `run.pr.create`/merge through the server (`internal/sshd/runrepo.go:396`). No event for a PR no session recorded. |
| Check (CI) fails | Not on the bus | Only as a watch notice (`ci` condition) stored in the watch tables; `watch.changed` (owner-only, `ServerScope`, carries `notification_id`) announces a new notice (`internal/events/watch.go:8-22`). `watch.get` returns the notice (`docs/watches.md:3-7`). Needs a GitHub login in the owner's home (`docs/watches.md:60-72`). |
| Merge queue blocks | Computed per PR only | `github.MergeQueue{Queued, CanMerge, Computing, Removal{At, Reason}}` (`internal/github/mergequeue.go:13-35`) is read for a session's PR with a `pr:...:merged` wait; `observed.in_merge_queue` and "removed from the merge queue at ..." (`internal/protocol/wait.go:90-95`, `internal/watch/wait_pr.go:95-160`). The stall `ready-not-queued` fires after 30 minutes of "can merge, not queued" (`docs/failure-handling.md:158,161-176`). Repo-wide queue depth, position, or merge-group status: not found (`grep -ri "merge_group\|queue depth" internal` finds nothing). |
| Usage limit hit | Event for headless Claude only; status reason for the rest | `run.usage_limit{message, session_id, account, login}` (`internal/events/usagelimit.go:7-22`) is emitted only by the Claude headless adapter (`internal/adapter/claude.go:146`) and consumed by usage fallback (`internal/scheduler/usage_fallback.go:483`). A run that could not move shows reason `Usage limit reached on ...` (`internal/domain/domain.go:176`, `internal/scheduler/usage_fallback.go:53-56`) and counts as `needs-you`. A move to another account is `run.account` (`internal/events/usagelimit.go:25-41`). |
| Budget exceeded | Event | `workspace.budget` with state `ok/warn/exceeded`, gates admission only (`internal/events/budget.go:3-23`). |
| Server update available/applied/failed | Event | `server.update` phases `scheduled, preflight, applying, restarting, applied, failed, rolled_back, cancelled, available` (`internal/events/serverupdate.go:9-40`). |
| Session finished/failed/closed | Event | `run.status` `from/to`, `run.review`, `run.outcome_seen`, `run.archived`. |
| Mail between sessions | Event (no body) | `coord.message{from, to, kind, correlation_id}` (`internal/events/coord.go:11-20`). |

Not found as an event, a field, or a computed state: a deploy signal
(`watch.create` refuses `deployed`, `internal/watch/api.go:60-62`), a
"release shipped" signal for the product's own pipeline, repository-wide CI
state, a repo merge-queue state.

### 1.4 How watches subscribe (`internal/watch`)

- A watch is a stored subscription, member-private, on one `run` or one `pr`
  (`internal/watch/api.go:26-36`). Run conditions: `needs_you`*, `finished`*,
  `pr_merged`, `ci`; PR conditions: `ci`*, `review`*, `merged`*, `closed`
  (`*` = default). Table in `docs/watches.md:14-22`.
- `Service.Start` loads a stored cursor, evaluates every live watch once, then
  `consume` subscribes to the bus with replay from that cursor, buffer 1024,
  filtered to `run.status, run.input, run.outcome_seen, run.review,
  run.archived, run.pr, workspace.timeline` (`internal/watch/service.go:169-195`,
  `:329-345`). On a failed or dropping stream it resubscribes from the cursor
  with backoff to 1 minute (`internal/watch/service.go:336-365`).
- Events are gathered with a debounce, the affected watches
  (`store.EvaluableWatchIDs(run)`) are evaluated, then the cursor is
  advanced (`internal/watch/service.go:370-444`). Events with no `RunID` affect
  no watch (`internal/watch/service.go:435-440`).
- A background ticker expires watches, retries failing ones, polls GitHub when
  due (1 minute with pending checks, 5 minutes otherwise, ETag-conditional,
  1 request per member and 4 server-wide), sends pushes, and purges old
  watches (`internal/watch/service.go:445-470`, `docs/watches.md:93-110`).
  GitHub sends no webhooks; everything GitHub-side is polled
  (`docs/watches.md:93`).
- One notice per distinct need; dedupe by `Watch.Fired` keys
  (`internal/watch/evaluate.go:24-26`, `:338-370`). `needs_you` is computed
  by `runNeeds`: each open `permission`/question request, else
  `run.NeedsAttention` (`internal/watch/evaluate.go:338-365`).
- A watch never answers, approves, merges or grants (`docs/watches.md:8`).
- Notice channels: `in_app`, `push`, `assistant`, `relay`
  (`docs/watches.md:149-163`). `assistant` writes the notice into the owner's
  assistant transcript only. It calls `acphost.Session.Record`, which writes a
  notice item, not a prompt (`internal/assistant/notice.go:26-80`,
  `internal/acphost/session.go:547-552`; `Prompt` is not called in
  `notice.go`). So an assistant notice does not start an assistant turn. The
  dashboard shows a toast and `assistant.notice` (`internal/events/assistant.go:5-28`).
- `relay_to` (up to 4 sessions, live, same workspace, `run.inject`-able)
  writes each notice to those sessions' inboxes, waking an idle session the
  server can wake; max 50 deliveries per watch (`docs/watches.md:229-262`).
  It is the shipped form of "tell session B when A finishes". Creating a
  watch with `relay_to` always needs a card, even with auto-approval
  (`docs/assistant.md:190-191`).
- A watch's expiry is 14 days by default, at most 90 (`docs/watches.md:140-141`).
  The assistant keeps one watch per session it launches or messages
  (`docs/watches.md:205-227`, `internal/watch/assistant.go:41-60`,
  `internal/assistant/notice.go:20-25`).
- Only the dashboard (`assistant.prompt`) and connectors (`assistant.ask`)
  start an assistant turn: callers of `assistant.Service.Prompt` are
  `internal/sshd/assistant.go:132` and `internal/sshd/assistant_ask.go:254`.
  A server-internal path from an event to an assistant turn: not found. The
  2026-11-03 plan names this as the missing piece: "a new event to turn path
  (a notice queues an assistant prompt, waits for an idle turn, and is keyed
  so a restart never runs a wake twice)"
  (`docs/plans/2026-11-03-assistant-signin-and-standing-jobs.md:212-247`).

## 2. Session reports

- Outcomes: `success`, `failure`, `blocked`, `needs-input`, `waiting`,
  `answered` (`internal/protocol/coord.go:107-126`). Summary up to 4 KiB,
  body up to 12 KiB (`internal/protocol/coord.go:50-55`).
- Durable store: table `coord_reports` holds only `success`, `failure`,
  `blocked` (`CHECK (outcome IN (...))`), with `summary`, `next_action`,
  `evidence_refs`, one row per run via `UNIQUE (run_id)` at creation
  (`internal/store/migrate.go:864-882`; a later `superseded_at` column,
  `:1401-1414`, lets newer reports supersede). Read back with
  `run.report.get` (needs View, `internal/protocol/coord_messages.go:13-15`)
  and `store.LatestCoordReport` (`internal/store/children.go:433`).
- `needs-input`, `waiting`, `answered` are never durable reports: they go to
  `coord_state_reports`, a receipt that binds the idempotency key to the
  inputs only (`internal/store/coord_state_report.go:14-26`,
  `internal/protocol/coord.go:120`, `internal/coord/report.go:100-110`).
- How the outcome lands on the run (the scheduler is the single writer): 
  `FinishReported` (success/failure, `internal/scheduler/reported.go:246`),
  `ReportBlocked` (`:442`), `ReportNeedsInput` (`:449`, refused for headless
  runs with `ErrCannotAsk`), `ReportWaiting` (`:463`), `ReportAnswered`
  (`:479`). Sink interface: `internal/coord/report.go:33-47`.
- What becomes the run's `reason`:
  - success: the fixed string `agent reported success`
    (`internal/domain/domain.go:213`; `internal/scheduler/reported.go:26,97`).
    The summary is not in the reason. Failure likewise uses a fixed reason
    (`internal/scheduler/reported.go:301`).
  - blocked: `blocked: <summary>`, cut at 256 characters
    (`internal/scheduler/reported.go:442-445`,
    `internal/scheduler/state.go:62`, cut applied at `reported.go:484-486`).
  - needs-input: `needs input: <question>`, not cut
    (`internal/scheduler/reported.go:449-457,484`).
  - waiting/answered: prefix + summary, cut at 256.
- Is a question inside a report summary ever surfaced as needing a person?
  - Only through the `needs-input` outcome (activity `needs-you`, attention
    kind `needs-input`) or `blocked` (attention kind `blocked`)
    (`internal/sshd/attention.go:437-475`; `internal/protocol/attention.go:26-37`).
  - A `success` report is `finished` / "awaits review". `AwaitsReview` is
    "never NeedsAttention": "It asks nothing of anyone" (`internal/domain/domain.go:236-248`).
    Its attention label reads "Finished: review the result. Not blocking;
    nothing waits on the user" (`internal/ops/attention.go:101`). Nothing in
    `internal/` inspects a summary for a question mark or request
    (`grep -rn 'HasSuffix(.*"?"' internal` finds none). A question written
    inside a success or failure summary is not surfaced as a need: not found.
    The assistant's instructions say "An agent's success report alone proves
    nothing" (`internal/assistant/instructions.md:291`).
  - `answered` is refused while a question or blocker waits on a member, so it
    cannot hide one (`internal/scheduler/reported.go:474-481`).
- A report also: writes an `outcome` team-memory note on success/failure
  (`docs/memory.md:124-128`), publishes the timeline entry, and for a subsession
  mails the parent with kind `report` (`docs/coordination.md:1428-1446`).
  A turn that ends with no report forwards the last message as a
  provisional report to a subsession's parent only
  (`docs/coordination.md:1440-1446`).
- Reading reports from the assistant side: `ops.reports()` reads the
  `workspace.timeline` events of kind `report` (`internal/ops/read.go:352-377`);
  `attention` marks a reason that is the cut start of the newest report
  (`internal/ops/attention.go:46-76`).

## 3. Fleet health

- Memory and disk admission (the gate that exists):
  - Launch needs available memory above `max(2 GiB, 10% of RAM)` plus
    512 MiB per start (`internal/scheduler/capacity.go:62-64` `memoryFloor`,
    `:46-48` `startupMemoryBytes`; `docs/failure-handling.md:2149-2153`).
  - Server cgroup memory PSI `some avg60 >= 10` refuses new launches
    (`internal/scheduler/capacity.go:52-54,487-489`). Host memory stall
    `>= 60` saves session VMs (`internal/scheduler/vm_memory.go:22`).
  - Refusals: `ErrDiskFull`, `ErrMemoryPressure`, `ErrCapacityUnknown`,
    `ErrBrowserCPUCapacity`, `ErrLaunchesWaiting`
    (`internal/scheduler/capacity.go:23-31`).
- CPU PSI gate: not found. CPU pressure is only read and shown. Host
  `PressureCPU` in `system.stats` (`internal/sysstats/host.go:36`,
  `internal/sshd/system.go:63`); per-VM `cpu.pressure`/throttling is read
  every 10 s into a ring of 7 readings and reported as `RunHeld`
  (`internal/scheduler/vm_cpu.go:16-30,160-215`, `internal/domain/capacity.go:132-139`).
  The plan says CPU is not counted in admission ("do not build"; pressure
  only to hold back spares, phase 3) (`docs/plans/2026-11-29-session-cpu.md:413`).
- Launch queue: launches that wait for room are `launch intents`;
  `OpenLaunchIntents()` counts them (`internal/store/launch_intents.go:67-69`)
  and a launch asking to queue returns `ErrLaunchesWaiting` while any wait
  (`internal/scheduler/launch.go:370-376`). Subsessions refused for capacity
  stay `queued` and are retried every 30 s for up to 24 h
  (`internal/children/dispatch.go:238-240`, `docs/coordination.md:1396-1411`).
  A "launch queue length" or per-member queue read over RPC: not found
  beyond `server.capacity` below.
- `server.capacity` (any member): memory total/available/floor, server and host
  stall with limits, disks, VM counts (awake, frozen, paused, saved, stopped,
  closed), last launch and wake refusal in 14 days, hourly counters
  (`internal/protocol/capacity.go:6-54,70-82`; handler
  `internal/sshd/capacity.go:15-52`). Non-super-admins get error strings
  masked (`internal/sshd/capacity.go:28-50`).
- `system.stats` (host samples every 5 s, kept 1 h, per-container use)
  (`internal/protocol/gateway.go:11-12`, `internal/sysstats/sampler.go:16-17`,
  `internal/sshd/system.go:16-70`).
- Neither `server.capacity` nor `system.stats` is in the assistant's tool
  table (`internal/assistant/tools/tools.go:43-107`). The assistant cannot
  read fleet load today.
- Merge queue: see 1.3. Per PR only (`internal/github/mergequeue.go:28-35`).
  The 2026-11-30 plan measures the project's own CI queue from GitHub
  records offline (`docs/plans/2026-11-30-merge-queue.md:1-60`); no server
  code reads it.
- Releases / update channel (of the Cloudfield install, not the project's
  release pipeline): `server.update_status` readable by any member
  (`internal/protocol/serverupdate.go:3-12`) returns version, channel, auto
  update mode, latest version/build, `update_available`, phase, pending,
  `check_error` and per-channel signed pointers
  (`internal/protocol/serverupdate.go:215-248`). `auto_update` = `off`,
  `idle`, `available` (`:21-31`). Events: `server.update` (`1.3`). Not in the
  assistant's tool table. The project's own nightly/promotion state: not
  found in `internal/`.
- Per-session CPU/Disk: `RunHeld` and disk reclaim lines are server-side; the
  member-visible part is in the run snapshot (`internal/domain/capacity.go:132`).

## 4. Subsessions / child runs

- Who may start: only an agent session through its own coordination socket
  (`child.start`, `internal/children/agent.go:45-57`,
  `internal/mcpbridge/children.go:39-41`). `child.start` is not a member RPC
  and not in the assistant's tool table: only `run.children` (read) is
  (`internal/assistant/tools/tools.go:60`). Capabilities are computed per run;
  `child.start` is advertised only when no refusal applies
  (`internal/children/agent.go:25-35`).
- Refusals (first match wins) in `internal/children/policy.go:48-65`:
  parent terminal; Background (headless) parent; parent is itself a
  subsession ("one level deep"); parent handed off from another member
  (still runs the previous owner's agent on their home); the harness has no
  idle wake (`WakeRefusal`, e.g. Standard Antigravity); the run's own
  children setting off; the owner's setting off (`Settings` > Subsessions).
- Depth: 1. No total limit: "There is no depth or total limit: one level
  deep bounds the tree" (`docs/plans/2026-10-26-subsessions.md:82`).
- Width: `child_max_live` per workspace, default 8, max 64, counts a parent's
  busy (provisioning or working) subsessions; extras queue; a subsession that
  reported or waits on a human holds no slot (`internal/store/migrate.go:2069`,
  `internal/domain/children.go:24-31`, `internal/children/dispatch.go:46`,
  `docs/teams.md:999-1008`). Set by workspace admin
  (`internal/children/control.go:232-236`).
- Budget: each subsession is admitted against the workspace budget when queued
  and when started (`docs/teams.md:1008-1010`; `Admitter`,
  `internal/children/service.go:61`). Budgets gate admission only.
- Accounts: a subsession of the parent's agent starts on the parent's
  account; any other agent on the owner's own account; `--account` only the
  owner's or an account shared with the owner whose owner reaches every
  workspace of the parent; else `-32001 child.start: permission denied`
  (`docs/coordination.md:1385-1396`). Owner may switch agents/accounts off for
  subsessions (`docs/teams.md:950-998`). The subsession is owned by the
  parent's owner (`docs/coordination.md:1340-1343`).
- `permission_prompts` (always-allow) cannot be set by an agent calling
  `child.start`; a subsession inherits the parent's permission tier and
  extra repos (`internal/children/agent.go:49-57`, `docs/coordination.md:1396-1398`).
- Tasks: at most 24 KiB (`internal/children/agent.go:20`); purpose 3-8 words;
  idempotency key required (`internal/children/agent.go:134-146`).
- Server-driven nudges to a parent agent exist: one message per quiet spell
  after 1 h for a child waiting, answered or asking its owner, and after 1
  minute for a child that stopped on an error
  (`internal/children/dispatch.go:466-496`, `docs/coordination.md:1448-1462`).
  Precedent for a server component that mails an agent about another session.
- Status of a subsession's `needs-input` question: goes to its owner, and the
  parent's inbox is told so it can answer within the task
  (`docs/coordination.md:1462-1464`). A subsession's success/failure is
  "held" for its parent: not a person's review item (`OutcomeHeld`,
  `internal/domain/domain.go:255-257`).
- A member's own launch can set `children` on/off for a session (`run.launch`
  `children` param; `internal/assistant/tools/tools.go:665`); the assistant is
  told never to change the member's subsession setting
  (`internal/assistant/instructions.md:273`).

## 5. Roles and authorization

### 5.1 Roles and the check

- Roles: `super_admin`, `admin`, `collaborator`, `viewer`
  (`docs/teams.md:208-220`, `internal/permissions/permissions.go:1-30`).
- Capabilities: `view, steer, kill, message, launch, push, handoff, protect,
  sudo, workspace_admin, create_workspace, server_admin`
  (`internal/permissions/permissions.go:46-76`).
- Single policy entrypoint `permissions.Check(cap, actor, target)`
  (`internal/permissions/permissions.go:158`): super admin passes; the actor's
  role is resolved per workspace (`Actor.RoleIn`, `:97-112`: admin only in
  owned workspaces, collaborator in granted ones); no role there is
  `ErrNoAccess` which the wire shows as `not found`; then the role table.
  Collaborator on others' runs: view, steer, kill, message, unless the run is
  `protected` or the workspace is `steer_others=admins_only`
  (`internal/permissions/permissions.go:221-248`). Handoff, protect, sudo: owner
  or admin only (`:206-220`).
- Wiring: there is no central method-to-role table for the control channel.
  Each handler registers itself through
  `registerGuarded(method, capability, targetResolver, handler)`
  (`internal/sshd/guard.go:96-127`); examples: `run.inject` Steer, `run.kill`
  Kill, `run.launch` Launch, `run.input.respond` Steer
  (`internal/sshd/guard.go:132-145`, `internal/sshd/input_respond.go:19`),
  `attention.list` View (`internal/sshd/attention.go:20`), `watch.*` View
  (`internal/sshd/watch.go:27-39`), `run.pr.merge` Push
  (`internal/sshd/runrepo.go:44`). The actor is re-fetched on every request
  (`guard.go:97-101`). Unguarded `registerMethod` handlers do their own check.
- Two other method tables narrow what a caller may do:
  - Connector scopes `read/write/control`: `connectorMethodScopes`; a
    connector may call no method missing from it
    (`internal/sshd/connector_scope.go:34-39`).
  - The assistant's own tool table `tiers` (`read`, `reversible`,
    `confirmed`) (`internal/assistant/tools/tools.go:43-107`), which a test
    ties to `internal/ops` offers (`:42`).

### 5.2 What the assistant can reach of other members' sessions

- It acts "as you, with your permissions" (`docs/security.md:793-797`); one
  assistant per member (`docs/assistant.md:672-675`). Roles do not widen.
- Reads: `run.list`, `run.get`, `run.report.get`, history, timeline, PR status,
  git diff are `View` on any workspace the member reaches, including other
  members' sessions (`internal/assistant/tools/tools.go:43-80`;
  `docs/teams.md:208-224`: collaborators view, message, steer and stop others'
  sessions in shared workspaces). Unreachable workspaces do not exist for
  the member (`docs/security.md:412-418`).
- `attention.list` lists only runs where the caller is a resolver: for most
  kinds the run's owner, for permission/question the owner or the current
  controller (`internal/sshd/attention.go:316-320`, `:354-380`). It does not
  list another member's needs.
- Writes to another member's session (`run.inject`, `run.kill`, `run.close`):
  allowed by the role rules above, but the assistant card carries
  `OtherMember` and auto-approval and approval rules never pass it
  (`internal/assistant/confirm.go:34-37`, `internal/assistant/rules.go:95-102`,
  `docs/assistant.md:410,489`).
- Not in the assistant's tool table: `child.*`, `server.capacity`,
  `system.stats`, `server.update_status`, `run.input.respond` is there but
  confirmed (card) only (`internal/assistant/tools/tools.go:84`).
- The notice list in `watch.list` is private to the owner, admins included
  (`docs/watches.md:10-11`).

### 5.3 What "answers for a person" exists today

| Mechanism | Answers what | Control | Where |
| --- | --- | --- | --- |
| Always allow (per session; member setting) | An Enhanced agent's tool-use permission request | Needs Steer and nobody else holding control; a person chose it; not callable by an agent socket, the assistant, or a connector without `control` scope; every answer is a timeline note | `docs/security.md:364-411`, `internal/scheduler/auto_allow.go:17-48` |
| Root permission tier | `sudo` without asking | Chosen at launch; Default tier asks a person per command | `docs/security.md:234-262`, `internal/domain/input.go:20-28` |
| Assistant auto-approval | Cards for `run.launch`, `run.inject`, `run.kill`, `env.save` on the member's own sessions | Member setting; never for another member's session, merges, closes, memory, answering a question | `internal/assistant/confirm.go:22-37`, `docs/assistant.md:464-517` |
| Assistant approval rules | One card kind, keyed by the server from typed params | Only a click in the app creates one; assistant and connectors cannot | `internal/assistant/rules.go:95-140`, `docs/assistant.md:378-446` |
| Usage fallback | The decision "which account when this one is out" | Launcher's own account plus shared accounts; reactive move mid-session | `docs/plans/2026-10-11-usage-fallback.md:24-60`, `internal/scheduler/usage_fallback.go` |
| Server auto-update | Applying a release when idle or when found | Super admin setting `off/idle/available` | `internal/protocol/serverupdate.go:21-31` |
| Watches (incl. `relay_to`) | Nothing: information only | `relay_to` needs a card even with auto-approval | `docs/watches.md:8`, `docs/assistant.md:190-191` |
| `run.input.respond` (answer a permission/question) | Answers an Enhanced run's pending request | Steer; assistant tier `confirmed`, so always a card | `internal/protocol/attention.go:10-12`, `internal/assistant/tools/tools.go:84` |

- Cards expire after 10 minutes (24 h in a connector turn) and are withdrawn
  when a turn ends; a parked card approved later runs once on the server as the
  member (`docs/security.md:833-834`, `docs/plans/2026-11-03-assistant-signin-and-standing-jobs.md:216-219`).
- Assistant write calls are in the audit history as `assistant`
  (`docs/security.md:875-876`).
- Warning that stands in the docs: nothing enforces that the assistant treats
  session text as data; with auto-approval on, a steered assistant can
  launch, message, stop the member's own sessions (`docs/security.md:870-874`).

## 6. Team memory

- Kinds: `decision`, `convention`, `gotcha`, `preference`, and server-written
  `outcome` (`internal/store/memory.go:20-27`). Text 1024 bytes, title 120,
  20 files (`docs/memory.md:25-31`).
- Writers: members (collaborator/admin), agents through
  `cloudfield-internal memory` or MCP (20 notes per session, only while the
  owner may push), the assistant (`memory.add`, `memory.pin`, `memory.unpin`:
  confirmed card; no remove) (`internal/assistant/tools/tools.go:88-89,97-98`,
  `docs/assistant.md:188-199`), and the server (an `outcome` note on a
  success or failure report). Notes are secret-scanned; a hit stores
  `(withheld: gitleaks rule ...)` (`docs/memory.md:130-131`).
- Pinning: members only; agents cannot (`docs/memory.md:77`). Workspace pins
  share 1024 bytes, each member's own 512; a pin costs title plus 64 bytes.
  Scopes `workspace` or `member` (`--me`).
- Delivery to sessions: one brief at launch, not live. `briefedInstructions`
  calls `Memory.Brief` when the session's instructions are built
  (`internal/scheduler/coauthors.go:55-70`). The brief holds pinned titles,
  up to 5 sessions finished in the last 48 hours, and counts, at most 3072
  bytes (`internal/protocol/memory.go:47-50`, `internal/memory/brief.go:15-26`).
  A spare session's brief is up to 15 minutes old (`docs/memory.md:45-46`).
  Everything else reaches an agent only by `memory search`
  (`docs/memory.md:72-74`). A brief that cannot be built fails the launch
  (`internal/scheduler/coauthors.go:66-68`).
- Change events carry no text: `memory.change` (`internal/events/event.go:95-97`).
- The assistant reads notes (`memory.search`, `memory.show`: read tier) but
  has no brief (`internal/assistant/tools/tools.go:65,88`).
- Private per-member preferences are a separate store, max 500 characters,
  `assistant.remember` is reversible, `assistant.forget` confirmed
  (`internal/preference/preference.go:25`,
  `internal/assistant/tools/tools.go:101-102`). Not shared with sessions.
- Visibility rule: notes follow workspace reach; a note from a session with an
  extra repository the viewer cannot reach is hidden (`docs/memory.md:13-20`).

## 7. Model choice and cost

- A session's model is a free-text string per launch, empty = the agent's own
  default; `ValidModel` allows at most 128 bytes, no whitespace or control
  characters, no leading `-` (`internal/domain/domain.go:297-306`,
  `docs/plans/2026-10-11-model-per-session.md:26-35`). Carried in
  `domain.LaunchOptions.Model` and `Effort`
  (`internal/domain/domain.go:342-356`). Changeable on a live Enhanced run
  with `run.option.set` (`internal/protocol/acp_rpc.go:37-40`), announced as
  `run.model` / `run.effort` events (`internal/events/event.go:268-275`). A
  model for an agent with no model flag fails the launch
  (`docs/teams.md:571-573`). `agent.models` lists models (tier read).
- The model plan is dated 2026-10-11 and says "Status: Planned"; the code above
  and the docs show it shipped.
- Saved launch choices (agent, mode, model, effort, account, fallback) feed
  the assistant's launches (`docs/teams.md:842-895`, `docs/assistant.md:239-247`).
- Usage and quota: `account.usage` returns per-provider windows with
  `used_percent` and `resets_at`, status, plan, `checked_at`, `retry_at`, error
  (`internal/protocol/usage.go:4-45`); read-only vendor reads, 60 s success
  cache, request floors (`internal/quota/service.go:32,318-345`); it never
  refreshes credentials (`internal/quota/service.go:2`). Tier read for the
  assistant (`internal/assistant/tools/tools.go:61`). API-key logins expose no
  usage (`internal/quota/credentials.go:46-48`).
- "Out of usage" can be known three ways: a window at or above 95% used
  (`fallback.ExhaustedPercent`, `internal/fallback/fallback.go:23-26`; used by
  launch-time fallback and the subsession option state `exhausted`,
  `internal/children/accounts.go:18`); the Claude headless `run.usage_limit`
  event; the status reason `Usage limit reached on ...` / the agent's own
  message (`internal/domain/domain.go:176`, `internal/children/dispatch.go:488-497`).
  A quota read can be unknown (`UsageUnknown`; vendor error, API key).
- Cost: `run.cost` events carry tokens, `cost_usd`, `metered`
  (`internal/events/event.go:393-399`). Codex, Gemini, pi report none, so totals
  are "at least" (`docs/teams.md:1015-1018`). Workspace budgets: warn and cap,
  gate admission, never stop a run (`internal/events/budget.go:3-23`,
  `internal/cost/budget.go`).
- The assistant runs on its own sign-in and its usage counts against that
  account; account sharing does not apply to it (`docs/assistant.md:10-12,672-676`).
  Every wake of a future liaison turn would spend that subscription
  (`docs/plans/2026-11-03-assistant-signin-and-standing-jobs.md:223-227`).

## 8. Scheduling primitives (server-side timers)

| What | Where | Reusable for a liaison loop? |
| --- | --- | --- |
| Cron schedules that launch a template as a member; robfig/cron v3, UTC or `CRON_TZ=`; ticker scan; a schedule missed while the server was down is skipped, not caught up | `internal/templates/cron.go:20-150`, `docs/teams.md:560-575` | Launch-only (a template that renders from defaults). Not an arbitrary job runner. Fires are attributed to the schedule's owner and rechecked against their role (`cron.go:25-29`). |
| Watch background ticker: expire, retry, GitHub poll, push, purge | `internal/watch/service.go:445-470` | Already the one place that polls GitHub for a member's watched PRs. |
| Subsession dispatcher: reconcile every 3 s (default `Interval`), plus kick and `run.status` events; quiet and stopped spells to parents | `internal/children/service.go:128-175`, `internal/children/dispatch.go:466-496` | Closest precedent: a loop that reads run state and mails agents. |
| Scheduler sweep ticker (spares, retained, checkouts, caches, browsers) and an hourly gc | `internal/scheduler/scheduler.go:1040-1080` | Housekeeping. |
| VM CPU watcher (10 s), memory guard, sleep sweep | `internal/scheduler/vm_cpu.go:16`, `internal/scheduler/vm_memory.go` | Fleet signals; internal. |
| Host stats sampler: 5 s samples, 1 h retention | `internal/sysstats/sampler.go:16-17` | Source for load readings. |
| Push digest ticker, evidence ticker, collab ticker | `internal/push/digest.go:151`, `internal/server/svc_evidence.go:46`, `internal/collab/collab.go:337` | Not relevant. |
| Presence expiry sweep (third of 45 s TTL) | `internal/approvals/inbox.go` | In-memory only. |
| Wait conditions (`until` in a waiting report: `pr:...:merged`, `pr:...:checks`, `run:...:finished`, up to 4) | `internal/protocol/coord.go:372`, `internal/watch/wait.go` | A session-owned watch that wakes the agent with mail; session-only, not member-level. |
| Generic cron, job runner or "standing job" for the assistant | Not found. Proposed and deferred: `docs/plans/2026-11-03-assistant-signin-and-standing-jobs.md:212-247,286` | n/a |

## Gaps that matter for a liaison design (facts, no design)

1. The bus has everything about session state except CI results, repo-wide
   merge-queue state, deploys and releases. CI and PR checks exist only as
   polled watch notices owned by one member with a GitHub login in their home.
2. A question in a `success`/`failure` summary is invisible to every attention
   surface. `needs-input` and `blocked` are the only question paths.
3. Event to assistant turn: no internal path. Notices are transcript lines
   that start no turn. The deferred plan names the missing parts: wake
   queueing, restart-safe keys, wake budget, tool envelope.
4. The assistant cannot read fleet load, update status, or child lists, and
   `attention.list` shows only the member's own sessions.
5. Another member's session can be messaged or stopped by the assistant only
   through a card the member clicks each time.
