# Research 07: lifecycle and "done", delegation, outages, control, objectives

Facts only, each with `file:line` read on 2026-12-04. Lines marked *(inference)*
are mine, not code. "not found" means a grep of the named scope returned nothing.

## 1. Run lifecycle and "done"

### States

- `RunStatus`: queued, provisioning, running, needs-attention, completed,
  merged, abandoned, failed, interrupted (`internal/domain/domain.go:55-65`).
  Doc comment path: `queued -> provisioning -> running <-> needs-attention ->
  completed -> (merged | abandoned)` (`:47-50`).
- Terminal = completed, merged, abandoned, failed, interrupted (`:76-82`).
  Final (immutable) = merged, abandoned, failed, interrupted (`:85-91`);
  completed is terminal but not final: "closable until a final disposition is
  chosen" (`:48-49`).
- Live = running or needs-attention; only a live run has an activity (`:106-108`).
- `RunActivity`: working, waiting-agents, waiting-ci, waiting-tools, waiting,
  needs-you, finished, answered, failed, disconnected, idle (legacy = waiting)
  (`:118-134`). Only needs-you asks a human (`:115-117`).
- `RunReview`: `ready`, `later`, `accepted`, empty = nothing awaits (`:196-204`).
  Fields `Run.Review`, `Run.ReviewChangedAt` (`:974-977`).
- Outcome flags on Run: `OutcomeUnseen` (finished by report, owner has not
  opened) and `FinishUnopened` (`:951-960`).
- Agent report outcomes: success, failure, blocked, needs-input, waiting,
  answered (`internal/protocol/coord.go:117-125`).

### How a success becomes "ready for review"

- A success report sets activity `finished` (live run) or status completed;
  SQL in `SetRunStatus` sets `review='ready'` when the report is new, and keeps
  the existing review on a replayed write so a replay cannot re-arm an
  accepted or put-off one (`internal/store/runs.go:615-621`).
- `AwaitsReview`: review is ready or later, not a subsession's, not paused, and
  status completed or live+finished (`domain.go:240-249`). Never a "need":
  `NeedsAttention` excludes it (`:224-236`).
- `NeedKey` includes `ReviewChangedAt` while `ready`, so each fresh success is
  announced once (`:262-272`); push announces it quietly (normal urgency,
  `internal/push/need.go:85-100`).

### What a person does

- `run.review` actions `complete`, `later`, `not-yet` (`internal/protocol/wire.go:860-869`;
  doc at `protocol.go:140-144`). Handler `internal/sshd/handlers.go:806`;
  logic `internal/scheduler/review.go:23-62`.
  - `later`: ready/later -> later, run stays put (`review.go:29-33`).
  - `not-yet`: clears review on a live run; a later success report asks again
    (`:34-38`, `:72-81`).
  - `complete`: on a live run closes it as `completed` then sets review
    `accepted`; on a completed run only records acceptance (`:44-61`). Review
    `accepted` is only ever set on a `completed` run (`:77-79`).
- `run.close` with outcome `merged` or `abandoned` (`wire.go:835-839`). A close
  as `merged` is a person's claim, not a GitHub merge: the connector docs say
  so (`docs/connectors.md:816`, "closed_as_merged ... a person closed it,
  which is not a GitHub merge").
- `run.close_check` warns before closing: kinds protected, pull_request,
  unmerged_work, messages, awaited, subsessions, cleanup_pending
  (`internal/protocol/close_check.go:10-16`).
- `run.archive` refuses a completed run still awaiting review ("mark it complete
  first") or holding a PR/subsessions/awaited work (`internal/sshd/close_check.go:238-262`).
- Merge is its own act: `run.pr.merge` (`protocol/runrepo.go:19`), guarded by
  permission `Push` (`sshd/runrepo.go:44`). It does not change run status by
  itself. *(inference: close as merged is a separate step; not found: any code
  that moves a run to `merged` from a GitHub merge.)*
- Dashboard: `web/src/routes/run/finish-box.tsx`: "Mark complete" / "Close as
  merged" / "Close anyway" (`:184`); "The session has already ended; Mark
  complete records that its result is accepted." (`:217`). Other-owner session:
  "The agent reports this task is finished. <owner> owns this session and is
  asked to mark it complete." (`:70`). Subsession: "reported to its parent and
  closes with it" (`:50-58`).

### Mapping today

| Phrase | Today |
| --- | --- |
| "reported done" | agent `success` report: activity `finished` (live) or status `completed`, review `ready` |
| "reviewed / complete" | owner `run.review complete`: status `completed`, review `accepted` (a person's act; no evidence check) |
| "merged" | status `merged` = a person's `run.close --outcome merged`; separately a PR recorded as merged (`RunPullRequest.State`) |
| "abandoned" | person's `run.close --outcome abandoned`, or a kill |

### Is evidence bound to a commit?

- Run keeps `LastCommit`, `LastCommitAt`, `BaseCommit`, `BaseBranch`
  (`domain.go:945-946`, `:1027-1029`). Review fields hold no commit: not found
  (`Review`, `ReviewChangedAt` only; `RunReviewPayload` carries the same,
  `internal/events/event.go:332-336`).
- Evidence packets: `EvidencePacket` has `BaseRevision`, `RetainedRevision`,
  `EventBoundary`, `ChangedFiles`, `VerificationNotes`, `UnresolvedFacts`,
  `Trigger`, `CapturedAt`, `ExpiresAt` (`internal/protocol/collaboration.go:141-168`).
  `RetainedRevision` = `revision.Commit` at capture (`internal/evidence/evidence.go:517`).
  Triggers: finish, handoff, report (`internal/store/collaboration.go:140-142`).
- A success report captures a packet and appends its id to
  `report.EvidenceRefs` (`internal/coord/mailbox.go:717-732`); the agent may add
  up to 31 own refs (`protocol/coord.go:56-58`, `mailbox.go:615-627`). Refs are
  opaque strings, not shas. needs-input/waiting/answered take no refs
  (`coord.go:358`). Packets expire after 30 days (`docs/teams.md:531`); the doc
  says a packet "does not prove a command succeeded or that anyone reviewed the
  result".
- Recorded PRs carry no commit: `RunPullRequest{State, MergedAt, ObservedAt}`
  (`internal/store/insights.go:35-46`); `workWarnings` admits it ("Recorded pull
  requests carry no commit, so whether one holds the branch tip is judged by
  time": `internal/sshd/close_check.go:153-155`, `:167` compares
  `MergedAt` with `run.LastCommitAt`).
- Live progress evidence (`cloudfield_get_session evidence:true`) is read from
  GitHub with `as_of`/`checked_at` per part, `reviewed` checks "belong to the
  `pr` and head shown", errors instead of guesses (`docs/connectors.md:790-830`).
  `released`/`deployed` are `unknown` (`docs/connectors.md:799`).
- Head-bound patterns that already exist:
  - `cloudfield_pr_merge` requires `expected_head`; refused when the head moved
    (`internal/ops/pr.go:119-124`, `protocol/runrepo.go:424`).
  - Wait conditions `pr:<repo>#<n>:checks@<sha>` (`protocol/wait.go:39-66`);
    `HeadSHA` on wait records (`:124-127`, `internal/store/watch_run.go:18-35`).
  - Watch observation holds `HeadSHA`, `HeadSince` moves when head changes
    (`internal/watch/pr_source.go:250-263`; `protocol/watch.go:111`).
- *(inference)* "Verified at commit X, invalidated when head changes" fits
  without a parallel lifecycle as one added value on what exists: either a
  commit on the review record (beside `ReviewChangedAt`, set from
  `Run.LastCommit` when `complete` or the assistant's verify happens, compared
  with `LastCommit`/PR head at read), or a commit on the evidence packet's
  existing `RetainedRevision` with a new `Trigger`. The head-moved check is
  already written for merge and watch; the lifecycle states stay as they are.

## 2. Delegation chain

### What the agent in a session can call (coordination socket)

Allowlist in `handleParsed`; "Human control methods and caller-selected run
identities are never reachable here" (`internal/coord/socket.go:513-515`).
Run is the socket's, not the caller's (`socket.go` dispatch above). Methods:
`coord.status`, `coord.hook.status`, `coord.send`, `coord.ask`, `coord.reply`,
`coord.report`, `coord.inbox`, `run.report` (`:528-578`); memory
`memory.add/search/show/brief` (`internal/coord/memory.go:16`); development
terminal/browser/control/artifact methods (`socket.go:653-666`); child methods
`child.options/start/list/cancel/fetch` (`internal/coord/children.go:104-111`).
- Not on the socket: `run.pr.merge`, `run.close`, `run.review`, `run.handoff`,
  `run.kill`. *(inference from the allowlist; not found in `handleParsed`.)*
- `send`, `ask`, `reply`, `memory.add` are refused in an Isolated session
  (`socket.go:673-690`).
- `child.start` refuses `permission_prompts`: "a person's choice at launch"
  (`internal/children/agent.go:50-56`).

### Subsession (child) ceilings, inherited

- Parent may start a child only if: not terminal, not Background, not itself a
  child ("one level deep"), not handed off, children setting on
  (`internal/children/policy.go:48-67`). Limit `MaxLive`, admin max 64
  (`internal/domain/children.go:24-31`).
- Child is launched as the parent's owner (`c.OwnerID`), with
  `Permission: parent.Permission` (tier) and `LinearIssueURL` of parent
  (`internal/children/dispatch.go:203-206`); account checked again at start
  (`:137`, `:194`). Refused if the owner changed since queued (`:120-122`).
  `docs/security.md:241`: "A subsession gets its parent's tier."
- Lineage on Run: `ParentRunID`, `RootRunID`, `ChildPurpose`, `Detached`
  (`domain.go:1002`); `OutcomeHeld` = attached child's outcome is for the
  parent, not a person (`:251-253`).
- Nothing else inherited that I found: no budget, deadline or capability
  field on a child record besides `Limits RunLimits` on Run (`:1015`, per-run
  override of server limits).

### Inside the session: CLI and git/GitHub

- The session reaches the server only through the socket
  (`cloudfield-internal`/`cloudfield-internal` per `docs/security.md:375`). Signing
  the `cloudfield` CLI in inside a session is forbidden: "its client key would
  sit in your home, where every session can read it and act as you, including
  approving the assistant's cards" (`docs/security.md:878-880`).
- Git author/committer = the launcher; `/run/cloudfield/co-authors` lists other
  members who typed into the session (`security.md:223-226`).
- GitHub: the owner's gh token is in the mounted home; "Any of your sessions
  can act as you on GitHub within the token's scopes" (`security.md:32`); scopes
  `repo`, `read:org`, `gist`, `admin:ssh_signing_key`; an agent can push, open
  PRs, register signing keys (`:723-727`). Root in a session can sign with the
  key while it lives (`:721-722`). So an agent can merge a PR through `gh`
  entirely outside Cloudfield's `run.pr.merge`, `Push` capability or audit.
  *(inference from the token scopes; Cloudfield does not intercept `gh`.)*
- Egress control, off by default, would restrict hosts (`security.md:28`).

### Who or what launched a run, recorded?

- `Run.MemberID` owner (transferable by handoff), `AccountMemberID` (login
  spent), `HomeMemberID` = launcher (`domain.go:914`).
- `Run.Via` = connector client name only (`domain.go:1019-1022`); set through
  `WithVia` (`:1049-1053`). Not found: any run column for "launched by the
  Assistant", a person at a dashboard, or CLI.
- `LaunchIntent` stores `Via`, `Connector`, `Device` (`internal/domain/launch_intent.go:54-62`),
  intents are transient (Params dropped when final, `:35-45`).
- Audit entry `Via`: dashboard, cli, connector or assistant, with `ConnectorID`,
  `Client`, `Method`, `Target` (`internal/protocol/audit.go:22-36`;
  `internal/sshd/audit.go:27-30`, `:245-256`, `fromAssistant` at
  `internal/sshd/local.go:40-45`). Dashboard/CLI writes are not audited unless in
  `auditedMethods` (`audit.go:151`). So "launched by the Assistant" is answerable
  only from audit history, by `Target` = run id, not from the run.
- Launch defaults record `LaunchSourceMember|LaunchSourceAssistant`
  (`internal/protocol/launch_defaults.go:27-28`), for defaults, not runs.
- `LaunchOptions.Scheduled` marks a schedule-fired launch (`domain.go:400-402`);
  not found on the stored Run (`grep -i scheduled internal/store/runs.go`).
- The Assistant acts "as you, with your permissions" (`docs/security.md:796-797`);
  its tool socket is its own and serves no connector or rule calls (`:801`,
  `:838`, `:865`). Cards and approval rules are covered in research 01 and 05.

## 3. Connectors as delegates

- Table `connectors` (`internal/store/migrate.go:1813-1827`): id, member_id
  (cascade delete), device_id (cascade), client_id/name, redirect_host,
  resource, created_at, last_used_at, access/refresh hash and expiry; later
  `scopes TEXT DEFAULT 'read write control'` (`:1913`), `provider`, `subject`
  (`:1979-1980`). Go type `store.Connector` (`internal/store/connector.go:48-63`).
  Tokens stored only as SHA-256 hashes (`:65-72`).
- Scopes: `read` always, `write`, `control`; consent page checkboxes "Launch and
  message", "Stop and approve" (`internal/sshd/connector_scope.go:14-28`;
  `docs/connectors.md:347-364`). Per-method table `connectorMethodScopes`; a
  connector may call no method missing from it (`connector_scope.go:34-60`).
  `run.pr.merge` is `scopeControl` (`:99`).
- Expiry: access token 1 h, refresh token 30 days, auth code 60 s
  (`internal/connector/connector.go:48-50`); a connector whose refresh goes
  unused 30 days stops working and disappears (`docs/connectors.md:1195-1197`).
  No fixed grant end date. *(not found: per-connector expires_at.)*
- Revoke: Settings or `cloudfield mcp revoke <id>`; next call fails, also the
  refresh token; owner or super admin; also ends on device revoke, member
  removal, edge move (`docs/connectors.md:1178-1206`). Scopes cannot be edited:
  "revoke the connector and connect again" or Reconnect (`:388-391`).
- Scope read at each call, not at queue time (`docs/connectors.md:1064-1067`).
- Audit: `AuditEntry` with connector id and client (`protocol/audit.go`).
- Grant table feasibility *(inference)*: the connector grant is a per-member
  row of `{scopes, device, created, expiry via token TTL, revocation by delete}`
  keyed to a client, and the Assistant's authority (plan: `assistant_grants`,
  see research 05 §1) is per member per workspace with versions and expiry.
  Shared shape: member, capability set, expiry, revocation, audit actor. They
  differ in granularity (connector scopes are three coarse tiers and
  workspace-wide; Assistant grants are per workspace), in revocation history
  (connector = hard delete, no version history), and in who can edit (connector
  scopes immutable after grant). A single table would need a `delegate_kind`
  and migrating `connectors.scopes`; reusing only the capability vocabulary
  and audit `Via` is the smaller step.
- Existing Assistant approval rules never expire: "Rules never expire; revoke
  one you no longer use" (`docs/security.md:864-865`).

## 4. Out-of-band when the server is unhealthy

- Dashboard: `staleSince`, `hydrationError`, `unreachable` in the store
  (`web/src/store/server.ts:36-52`, `:173-180`). `StaleBanner` shows "Saved
  state from <time ago>" and "reconnecting"/"refreshing" with a Retry button
  (`web/src/components/shell/stale-banner.tsx:9-37`). `ConnectionError` names the
  failed hop: network, gateway, tailnet, server, edge, edge-server, signed-out,
  etc. (`web/src/components/connection-error.tsx`; kinds `server.ts:36-52`). These
  show only to a person looking at an open dashboard.
- Desktop (`desktop/notify.js`): reads the gateway's `/ws/events`; on socket
  close it clears the standing set and the badge and reconnects with backoff up
  to 30 s (`:154-181`). Notifications it raises: need, finished, watch notice,
  assistant card, update (`:205`, `:233`, `:310`, `:352`, `:467`). Not found:
  any notification for "server unreachable" or "server slow". Sidecar exit is
  respawned (`desktop/sidecar-exit.js:10-21`), no user notice found.
- Android: a gateway error panel in the WebView (`MainActivity.kt:73`, `:196`,
  `:289-306`, `:381`), only in the app window. Not found: an OS notification on
  unreachable. UpdateCheck stays quiet offline (`UpdateCheck.kt:145`).
- Push path: the Cloudfield server is itself the Web Push application server
  (RFC 8030/8291/8292, VAPID); the browser vendor's push service relays
  (`internal/push/webpush.go:1-60`, `internal/push/service.go:1-9`). Android
  registers a UnifiedPush distributor endpoint and gives it to the server via
  `push.subscribe` (`android/.../PushRegistration.kt:13-14`, `:63-125`, `:161-170`).
  So the relay is third-party or user-chosen, but the sender is always the
  server: with the server down or wedged, nothing is sent. Not found: any
  sender outside the server process.
- Server-initiated pushes that are not run needs: admin budget warnings
  (`service.go:11-12`) and "A waiting launch did not start"
  (`internal/sshd/launch_wait.go:269`). Not found: a push on the server's own
  degradation (grep `watchdog|degraded|health` over `internal/`, `cmd/`).
- Watchdogs that exist are not notifiers: the VM host unit has systemd
  `WatchdogSec=30s`, SIGKILL, then a freeze service (`internal/serversetup/hostunit.go:15-60`);
  the local gateway has a 60 s call watchdog (`internal/localgw/backend.go:302-374`);
  the edge serves `/healthz` and `/readyz` (`cmd/cloudfield-edge/options.go:88`,
  `internal/edge/service/service.go:492`); `cloudfield-edge healthcheck` exits 0/1
  (`cmd/cloudfield-edge/main.go:43`). The edge knows when a server is not
  connected ("server is not connected to the edge", `internal/edge/proto/api.go:143`).
  Not found: anything that tells a member.
- Host pressure: memory/disk guards refuse launches and freeze VMs
  (`docs/failure-handling.md:22-23`); PSI sampled (`internal/sysstats/host.go:17-38`);
  the refusal text is shown, not pushed.

## 5. Session control and takeover

- Ownership: `Run.MemberID` (`domain.go:914`, `Run.MemberID` field above it). `run.handoff {run_id,
  to_member_id}` changes owner and notifications at once, with no acceptance
  step; the account, cost attribution and home stay the launcher's
  (`docs/teams.md:521-526`; `wire.go:841-844`). Permission `Handoff`: owner or
  admin only (`internal/permissions/permissions.go:206-210`). After handoff
  `HomeMember() != MemberID`, which blocks subsessions (`children/policy.go:58`).
  A connector needs `control` for it (`docs/connectors.md:373`).
- Controller: an in-memory lease, "ephemeral authority to steer one run":
  occupied takeover needs `force` and a timed hold and review; a disconnected
  controller keeps its lease 15 s (`internal/control/lease.go:1-35`). Surface
  holder and generation are persisted so a restart can restore
  (`internal/control/lease.go`, `PersistSurface` config). Dev terminals/browser: `dev.control.acquire/release`
  (`internal/protocol/development.go:38-40`); "A human can take control from
  an agent, never the reverse" (`docs/security.md:888`). A grep for a
  `run.control.*` method in `internal/protocol` found only `dev.control.*`.
- Sharing: workspace roles and `SteerOthers` ("" permissive or `admins_only`);
  collaborators may "view, message, steer and stop others' sessions" (`docs/teams.md:219-222`;
  `protocol/wire.go:876-880`). `Protected` limits messaging/steering/killing to
  owner and admins (`domain.go:953`).
- Who receives a question: attention rows in `internal/sshd/attention.go`
  (`attentionRows`, from `:340`):
  - sudo permission: owner (`resolvers: owner`), admins also see it (`admins: true`)
  - tool permission request: owner or controller (`ownerOrController`, `:318-320`)
  - agent question: owner or controller
  - queued message awaiting approval: the controller only
  - room question from a teammate: owner
  - remaining rows (blocked, failed, finished review, etc.): owner
  The controller is read from `Control.Status` at list time
  (`attention.go:182-197`).
- Subsession reports go to the parent, not a person (`OutcomeHeld`,
  `domain.go:251-253`); requests a subsession makes of a person are not held
  (`:228-230`).
- Review: only the owner is "asked"; a non-owner who may close sees "<owner>
  owns this session and is asked to mark it complete" (`finish-box.tsx:70`).

## 6. Objective-like records

Grep `objective|workstream|epic|goal|mission|project` (Go, `internal/`): none
groups runs under a goal. What exists:
- `Run.Task` (the launch prompt) and `Run.Title` (`domain.go:916-919`). Evidence
  `Objective` = the run's `Task` (`internal/coord/mailbox.go:717`,
  `evidence.Request.Objective` `evidence.go:203`).
- Parent/child tree: `ParentRunID`, `RootRunID`, `ChildPurpose`, `Detached`
  (`domain.go:1002`; table `run_children` with `root_run_id`, `tree_key`,
  `internal/store/children.go:77`, `migrate.go:2027`). One level deep, owned by
  one member; the only built-in "group of runs".
- Linear: `Run.LinearIssueURL`, fixed at launch, inherited by a child
  (`domain.go:1011-1013`, `children/dispatch.go:206`); read-only to Linear, key
  per member (`docs/linear.md:1-6`). One issue per run; no issue-level record
  or status in Cloudfield.
- Templates: `store.Template{Name, Task, Harness, Mode, Model, Effort, Params,
  BudgetUSD (advisory, "nothing enforces it")}`, `store.Schedule{TemplateID, Cron,
  MemberID, LastFiredAt}` (`internal/store/templates.go:17-53`). Run does not
  record its template: not found (`grep -i template internal/domain/domain.go`
  matches only `Scheduled` and a comment).
- Watches: `protocol.Watch{MemberID, Target (run or PR), Conditions, State, Label,
  Source dashboard|assistant|mcp, ExpiresAt, RelayTo}`; default expiry 14 days, at
  most 90 (`internal/protocol/watch.go:43-45`, `:116-136`; `docs/connectors.md:957-958`).
  A per-member, expiring, source-tagged record, closest in shape to a
  delegated instruction, but it watches one target.
- Mailbox/room: `RoomMessage` questions, `CorrelationID` (`protocol/collaboration.go:220-230`).
- Not found: a record naming a goal across several runs, PRs or members, with
  its own state or done-criteria. Any "objective" for the liaison design is new.

## Gaps to carry into the design

1. No run field for launcher kind (person/assistant/connector/parent); only
   audit history and `Via` (connector name).
2. Review and `merged` closes carry no commit; PR records carry none; the
   head-moved pattern exists only in merge, waits and watches.
3. An agent's `gh` token acts outside every Cloudfield capability and audit.
4. No sender can notify when the server itself is unhealthy; the only
   desktop/Android signal is an in-window banner or panel.
5. Connector grants are immutable, unversioned, expire by refresh TTL only.
