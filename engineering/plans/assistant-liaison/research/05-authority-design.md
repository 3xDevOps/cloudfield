> Design input written before the plan. Where it differs from [the plan](../../2026-12-04-assistant-liaison.md), the plan holds.

# Design A: the Assistant's authority as a liaison

Scope: what the Cloudfield Assistant may decide alone, what it must bring to
the person, and what stays in person only. Server-enforced, per member, per
workspace. Paths are relative to the repo root; `file:line` is the code read
for this design. Numbers marked *(proposed)* are design choices, not facts.

## 0. Where this departs from the lead's sketch

| Sketch | Decision here | Why |
| --- | --- | --- |
| L2 Answer includes "message own sessions" | Answer may message a session only while that session waits on the person (needs-input or blocked, or an open question); free messaging is a separate capability in Run | `run.inject` reaches the agent as a prompt (research 02 §4). A free message to a working session is full steering of that agent, its shell and its git login. Replying to a standing ask is checkable: `Run.NeedsAttention` (`internal/domain/domain.go:230`) |
| L2 includes broadcast directives | `directive.broadcast` is its own capability, in no preset | One steered call reaches every session of a workspace |
| L3 includes "hand over" | `run.handoff` is never grantable | `RunHandoffParams{run_id, to_member_id}` (`internal/protocol/wire.go:841`) moves a session to another member: that is sharing, which stays in person |
| L3 launches "within budget" | Also: own account only, no automatic fallback onto shared accounts, never Root tier, no template launches | Same exclusions the rule key already makes (`internal/assistant/rules.go:123-132`), plus `template.launch` is never auto-approvable today (`internal/assistant/confirm.go:24`) |
| L2 answers "questions/permission asks" | Questions and permission requests are two capabilities; permissions in no preset, never `sudo-` requests, never "always" | A permission allow-once lets the agent run the command it asked for. `sudo-` requests are root in the session (`internal/domain/input.go:20-28`) |
| One kill switch | Pause (person, every door) plus a workspace-admin ceiling | Pause is the person's; the ceiling is the team's |
| Rules and auto-approval keep working | They do, but never in a turn nobody started | Both were granted when cards expired in 10 minutes and nobody acted unattended (`internal/assistant/card.go:25-30`); widening them silently to unattended turns would change what the person agreed to |

## 1. Grant data model

### Tables (new migration in `internal/store/migrate.go`)

```text
assistant_grants
  id              TEXT PRIMARY KEY        -- stable per (member, workspace)
  member_id       TEXT NOT NULL REFERENCES members ON DELETE CASCADE
  workspace_id    TEXT NOT NULL REFERENCES workspaces ON DELETE CASCADE
  version         INTEGER NOT NULL        -- current version; bumps on every change
  UNIQUE (member_id, workspace_id)

assistant_grant_versions                  -- append-only history; audit points here
  grant_id        TEXT NOT NULL REFERENCES assistant_grants ON DELETE CASCADE
  version         INTEGER NOT NULL
  preset          TEXT NOT NULL CHECK (preset IN ('off','watch','answer','run','merge','custom'))
  launches_per_day   INTEGER NOT NULL      -- 0 = none
  live_launched_max  INTEGER NOT NULL      -- live sessions it launched, at once
  messages_per_hour  INTEGER NOT NULL
  merges_per_day     INTEGER NOT NULL
  expires_at      TEXT                    -- NULL = no expiry
  written_via     TEXT NOT NULL CHECK (written_via IN ('dashboard','phone','desktop','cli'))
  written_device  TEXT NOT NULL           -- device id the request came from
  from_card       TEXT                    -- the proposal card it came from, if any
  created_at      TEXT NOT NULL
  PRIMARY KEY (grant_id, version)

assistant_grant_capabilities
  grant_id, version, capability TEXT NOT NULL CHECK (capability IN (...§2 list...))
  PRIMARY KEY (grant_id, version, capability)

workspace_assistant_ceiling              -- written by the workspace's admins
  workspace_id, version, set_by, set_via, set_at,
  capability rows in a child table, same CHECK
```

- One row per workspace, never a wildcard. "Apply to all my workspaces" in
  the dashboard writes one row each, so a workspace created later starts at
  Off. A wildcard would widen silently.
- Capabilities in a child table so SQLite can `CHECK` the stored name (a
  `CHECK` cannot run a subquery over a JSON array). Adding a capability is a
  migration, which is the point.
- Revoking writes a new version with preset `off`; history stays, so an audit
  entry's `(grant_id, version)` always resolves.
- Expiry: none by default for Watch and Answer; 30 days by default for Run
  and Merge *(proposed)*, shown with its date; 7 days before, the brief
  carries one "renew" line. Expired = evaluated as `off`.
- Pause: `assistant_settings.liaison_paused_at` and `liaison_paused_via`
  (the table exists, `internal/assistant/confirm.go:220`). Member-wide.

### Effective authority, computed per call

```text
effective(member, ws, call) =
    not paused
  ∧ grant(member, ws) current version, not expired
  ∩ ceiling(ws)
  ∩ role: permissions.Check(cap, actor, target)   -- still runs in the handler
  ∧ capability preconditions (§2) hold now
  ∧ limits not spent
```

The role check is not duplicated: every guarded method already re-resolves
the actor per request (`internal/sshd/guard.go:96-127`). A grant only ever
removes; it cannot let the Assistant past a role check.

### Methods and doors

| Method | Who | Doors |
| --- | --- | --- |
| `assistant.grant.list` | the member; workspace admins see their workspace's rows (capabilities, version, preset, no limits) | every door, including the Assistant's tool socket (read tier) and connectors (`read`), so the Assistant knows what it may do |
| `assistant.grant.set` (widen or narrow, any field) | the member | dashboard, phone, desktop, CLI only: `memberOnly` (`internal/sshd/assistant.go:246-252`) refuses the Assistant's calls and connectors |
| `assistant.grant.revoke` (to `off`) | the member | every door except the Assistant's tool socket |
| `assistant.grant.narrow` (remove capabilities, lower limits, never add) | the member or the Assistant | every door, including the tool socket (reversible tier): a steered Assistant can only reduce its own authority |
| `assistant.pause` | the member | every door, including connectors and a push action; the Assistant may pause itself |
| `assistant.resume` | the member | `memberOnly` |
| `workspace.assistant_ceiling.set` | workspace admin | `registerGuarded(..., permissions.WorkspaceAdmin, workspaceTarget, ...)` as `workspace.settings` (`internal/sshd/settings.go:20`), plus `memberOnly` |
| `grant.Check(member, ws, capability, version)` | Go function, no RPC | called by the knowledge layer (§5) |

Rule: narrowing is allowed from more doors than widening; widening only from
a person's own Cloudfield device. None of these is added to the Assistant's
`tiers` map (`internal/assistant/tools/tools.go:43-110`) except
`assistant.grant.list` (read), `assistant.grant.narrow` and `assistant.pause`
(reversible), so the socket answers every other one with `method not found`
(`tools.go:233-238`). Known exposure, as for approval rules today:
`memberOnly` passes the CLI, and a CLI signed in inside a session acts as the
person (`docs/security.md:878-880`).

## 2. Capabilities, presets, the never list

### Capabilities

| Capability | Methods it lets pass without a person | Server-checked preconditions |
| --- | --- | --- |
| `watch` | read-tier methods in `tiers`; `watch.create`/`watch.update` without `relay_to`; `watch.delete` of its own watches; wake on own sessions' events (loop design) | none beyond role; reads of others' sessions follow the role (`internal/permissions/permissions.go:221-248`) |
| `answer.questions` | `run.input.respond` for a request of kind question or form; `run.inject` as a reply | run is the member's own; for `run.input.respond` the pending request's kind is looked up as `connectorAnswerRefusal` does (`internal/sshd/connector_scope.go:140-155`) and must not be `permission` or `sudo-`; `Always` empty; for `run.inject` the run must be `NeedsAttention` with reason from a `needs-input` or `blocked` report (`internal/sshd/attention.go:442-481`), one reply per needs-you spell (keyed on the run's `StatusChangedAt`) |
| `answer.permissions` | `run.input.respond` allow-once/deny-once on a `permission` request | own run; never `sudo-`; never `allow_always`/`reject_always` (already never chosen, `internal/ops/write.go:1059-1061`) |
| `session.message` | `run.inject` to any own live session; `watch.create` with `relay_to` own sessions | own run; `messages_per_hour` |
| `session.launch` | `run.launch`, `run.relaunch` | `account_member_id` empty or the member; no `fallback_account_member_ids`, no `extra_workspace_ids`, permission not `root`, no `limits` override (the fields `rules.go:125` already refuses); `launches_per_day`, `live_launched_max`; scheduler admission still applies (`internal/scheduler/capacity.go:23-31`) |
| `session.steer` | `run.pause`, `run.resume`, `run.mode.switch` | own run |
| `session.close` | `run.close`, `run.review` (complete), `run.archive`, `run.kill` | own run; `run.close_check` returns no warning (`internal/protocol/close_check.go:10-16`: protected, pull request, unmerged work, messages, awaited, subsessions, cleanup pending); else parks |
| `pr.create` | `run.pr.create` | own run |
| `pr.merge` | `run.pr.merge` | PR recorded on an own run in this workspace; `expected_head` set and equal to `head_oid` (`internal/protocol/runrepo.go:420-433`, `:270`); from `run.pr.feedback` at call time: not draft, `mergeable = MERGEABLE`, `merge_state_status = CLEAN`, `RunPRBlockers` zero and not partial (`runrepo.go:368-385`); `merges_per_day` |
| `directive.broadcast` | knowledge-layer write of a hold/go directive (§5) | workspace scope; in no preset |
| `rule.activate` | knowledge-layer activation of a standing rule (§5) | in no preset |

There is no review-gate object in the code (grep for "review gate" over
`internal` finds none). A design or review gate is a session asking:
`needs-input` or a question request. So "decide a review gate" is
`answer.questions`; "mark the result complete" is `run.review` under
`session.close`.

### Presets (each includes the ones above it)

| Preset | Capabilities | Default limits *(proposed)* |
| --- | --- | --- |
| Off | none: conversation only, as today | |
| Watch | `watch` | |
| Answer | + `answer.questions` | |
| Run | + `session.message`, `session.launch`, `session.steer`, `session.close`, `pr.create` | 10 launches/day, 4 live launched, 30 messages/hour |
| Merge | + `pr.merge` | 5 merges/day |

`answer.permissions`, `directive.broadcast` and `rule.activate` are separate
checkboxes under any preset from Answer up. A preset plus extra checkboxes
stores as `custom`. A preset is a label; the capability rows are the truth.

### Never grantable (refused before any grant, rule or auto-approval)

Sign-ins and agent logins; account sharing; roles, membership, devices;
releases, tags, promotions; server settings and updates; secrets; repository
settings; security disclosure; approval rules, auto-approval, grants,
ceilings, Pause's resume; memory pins (`memory.pin`/`unpin`); saved
preferences (`assistant.forget`); environment images (`env.save`); launch
defaults (`launch_defaults.set`); `run.protect`; `run.handoff`;
`template.launch`; answering a teammate (`run.room.post` reply): phase 6
owns it (v2 plan, owner decision 4); and any call on another member's
session (`OtherMember`, `confirm.go:36-38`).

Most of these are not in `tiers` at all and stay out. The ones in `tiers`
(`env.save`, `launch_defaults.set`, `memory.pin`, `run.protect`,
`run.handoff`, `template.launch`, `run.room.post`, `assistant.forget`) keep
today's card in a turn a person started, and park in an unattended turn.
`memory.add` (team memory, briefed to every new session,
`internal/scheduler/coauthors.go:55-70`) is also not grantable in v1.

### Mapping of today's ops

| Op (`internal/ops`) | Tier today | Capability unattended |
| --- | --- | --- |
| list_workspaces, list_sessions, get_session, session_history, needs_attention, activity_summary, session_changes, pr_status, overlaps, memory_search, changes, launch_options, watches, get_workspace, usage, environment_status, docs, view_context, my_preferences | Read | `watch` |
| pause_session, resume_session | Reversible | `session.steer` |
| watch | Reversible (Confirmed with `relay_to`, `tools.go:255-284`) | `watch`; with `relay_to`: `session.message` |
| remember | Reversible | none: it quotes the member's own message (`internal/assistant/preference.go:216-222`); an event turn has none |
| answer (agent question) | Confirmed | `answer.questions` |
| answer (teammate room question) | Confirmed | never (phase 6) |
| decide_approval | Confirmed | `answer.permissions` |
| message_session | Confirmed | `answer.questions` when replying to an ask, else `session.message` |
| launch_session (`run.launch` / `template.launch`) | Confirmed | `session.launch` / never |
| stop_session (`run.kill`, `run.close`) | Confirmed | `session.close` |
| session_lifecycle relaunch / archive / restore | Confirmed | `session.launch` / `session.close` / `session.close` |
| session_lifecycle protect / unprotect | Confirmed | never |
| switch_session_mode | Confirmed | `session.steer` |
| handoff_session | Confirmed | never |
| pr_create / pr_merge | Confirmed | `pr.create` / `pr.merge` |
| memory_add / memory_pin | Confirmed | never in v1 / never |
| unwatch | Confirmed | `watch` (own watch) |
| save_launch_defaults, save_environment, forget | Confirmed | never |

New tools in the liaison: "answer a session's question" is `cloudfield_answer`
and `cloudfield_message_session` as they are; "broadcast a directive" and
"activate a rule" are the knowledge layer's tools, checked by §5.

## 3. Enforcement

### Origin

Add a server-only origin `event` beside the four doors
(`internal/protocol/assistant.go:143-148`), with the triggering event id. Only
the wake loop's constructor makes it; `Door()` maps every client-supplied name
other than phone and desktop to dashboard (`internal/assistant/card.go:63-68`),
so no client can claim it. `parks()` (`card.go:86`) is true for it.

### One decision function, two existing call sites, one backstop

`grant.Decide(ctx, member, origin, call) -> {pass(grantID, version) | park(reason) | refuse(reason)}`
in a new package `internal/assistant/grant`, pure over store reads and
server reads (`run.get`, `run.close_check`, `run.pr.feedback`, pending input
kinds).

1. **Confirmed calls:** `approver` (`internal/assistant/confirm.go:55-147`).
   Today: `origin.Covers` gates rules then auto-approval (`:68-73`). New order:
   never list → `grant.Decide` → (only if the origin is a door a person used:
   dashboard, phone, desktop, connector) rule → auto-approval → card. In an
   event turn a call the grant does not pass raises a card that parks at once
   (as a connector card does, `confirm.go:89-91`) for 24 hours (`parkTTL`,
   `card.go:30`).
2. **Reversible calls:** `grantGate` (`internal/assistant/connector.go:281-300`)
   already checks reversible calls against the connector origin; it calls
   `grant.Decide` for an event origin and refuses (no card for a pause) with
   the grant's reason.
3. **Backstop in the server:** the assistant package marks the context of
   every call an unattended turn makes and that no person approved (the
   `heldActions` path, `confirm.go:405-435`, marks person-approved ones) with
   `{origin, event id, grant id, version}`. `AssistantLocal`
   (`internal/sshd/local.go:36-45`) carries it, and `dispatch`
   (`internal/sshd/control.go:300-338`) runs `assistantGrantRefusal` right
   after `connectorScopeRefusal` (`:321-324`), calling the same
   `grant.Decide`. It re-checks preconditions at the last moment before the
   handler (the run still needs you, close_check still clean); the merge's
   `expected_head` closes the gap after that.

The grant passes calls from every origin, intersected with the connector's
scopes in a connector turn (`Origin.Covers`, `card.go:92-97`). A person who
granted Run does not get cards in chat that the Assistant would not raise
when they are away.

### Composition

| | Turn a person started | Unattended (event) turn |
| --- | --- | --- |
| Never list | card | park |
| Other member's session | card, as today | park |
| Grant covers | pass, recorded as `grant` | pass, recorded as `grant` |
| Rule covers | pass (today) | park |
| Auto-approval covers | pass (today) | park |
| Nothing covers | card (10 min) | park (24 h) |
| Paused | card | no wake (loop design); a call already in flight parks |

### Uncovered call with nobody present

It parks: the card is stored with the call's exact params
(`assistant_cards`, research 01 §4), shows in **Needs you** as "Assistant
asks: <server-written summary>", pushes as cards do today
(`docs/security.md:841-853`), and runs once on the server if approved
(`runParked`, `card.go:570`), only if its summary still reads the same. The
model gets `parkedText` (`card.go:48`) and moves on. Its brief lists it under
Needs you.

## 4. Assume the model is steered

Every capability is designed so that its full use by a steered Assistant is a
loss the person accepted when they ticked it. Bounds below are server checks.

| Level | Worst a steered Assistant does | Server bounds |
| --- | --- | --- |
| Watch | reads every session the member can view, including teammates'; creates watches; spends wakes | role reach (`permissions.go:221-248`); wake budget 100/day (v2 owner decision 5); watches without relay are notices to the person only (`docs/watches.md:8`) |
| Answer | picks a wrong option; replies to an asking session with harmful instructions, which that session then runs inside its own sandbox and git login | own sessions in granted workspaces; only while the session waits on the person; one reply per spell; the session's own permission tier and sandbox; GitHub branch protection |
| Run | launches up to the daily cap of sessions with any task on the member's account; messages own sessions; closes sessions | own account, no fallback, never Root; launches/day and live cap; scheduler admission and workspace budgets (research 04 §3, §4); close only with a clean `close_check`, so no unmerged work is lost |
| Merge | merges a green, clean PR of an own session whose content a steered session wrote | PR on an own run; head pinned; GitHub's `CLEAN`, no failing checks, no changes requested; merges/day; branch protection stays GitHub's |

What the grant does **not** bound, said in the docs:

- A session the Assistant answers or messages acts with its own tools,
  including its git login; a steered session can push or open PRs itself.
  The grant caps the Assistant's own calls, not what an instructed session
  then does.
- The Assistant's own shell has network access (it installs its adapter
  from npm, `docs/assistant.md:70`). What it reads can leave through its
  shell. Grants do not change that; egress limits are separate work. Not
  verified whether egress is restricted today.

Rate limits: unattended writes share one per-member limiter shaped like the
connector's (burst 30, one per 2 s, `internal/connector/connector.go:55-58`)
on top of the per-capability limits. Over a limit the call parks with the
count and the reset time, and the brief says so.

**Turn taint: not built.** Taint (v2 §5) removes automatic passes from turns
that read untrusted text. Every unattended turn reads session text, so taint
would remove all authority and the liaison would do nothing. The grant
already assumes a steered model; taint adds nothing to it. It comes back only
with teammate requests (phase 6): a turn that read a teammate's request body
loses `directive.broadcast` and any future `answer.teammates`.

## 5. Ceilings, other members, teams, knowledge layer

- **Workspace-admin ceiling.** Effective = grant ∩ ceiling. Default ceiling:
  every grantable capability except `pr.merge` and `directive.broadcast`
  *(proposed)*. Lowering applies on the next call; the member's grant row is
  kept and shown "capped by a workspace admin". An admin cannot raise
  anyone's grant. A viewer's grant is effectively `watch` (role check).
- **Other members' sessions.** Read as the role allows; never written
  unattended, whatever the grant or the member's role (an admin's Assistant
  included). In a person's turn, today's always-card stays
  (`confirm.go:36-38`). Wakes come only from the member's own sessions
  (`attention.list` lists only the caller's runs,
  `internal/sshd/attention.go:316-320`).
- **Teams.** Each member's Assistant holds only its member's grant. Nothing
  crosses between Assistants until phase 6 requests. Teammates see that a
  member's Assistant may act in their workspace: the workspace members list
  shows the effective preset per member *(proposed)*.
- **Knowledge layer** (sister design) calls
  `grant.Check(member, ws, capability, version)` at write time. The decision
  always uses the current grant; `version` is what the turn believed and is
  recorded, never trusted. Writes it checks: recording a decision when
  answering (`answer.questions`), a hold/go directive (`directive.broadcast`),
  activating a standing rule (`rule.activate`). Rules from the person's own
  words with a confirm chip are activated by the person and need no grant.
  The layer never changes grants.

## 6. Visibility and audit

- **Settings → Assistant → Authority**: one row per workspace with the
  preset, the capability checkboxes, limits, expiry, "capped by admin"
  marks, and **Revoke** (one click, writes `off`). **Pause** sits in the
  Assistant panel header, in Settings, on the phone, and as an action on the
  Assistant's pushes; **Resume** only on a device.
- **Activity**: the audit list filtered to `via = assistant`, each line with
  the grant version it passed under, the turn's origin, the event id that
  woke it, and an **Undo** where one exists (restore an archived session,
  resume a paused one).
- CLI, beside today's `cloudfield member assistant rules`:
  `cloudfield member assistant grant [--workspace <ws>] [--level <preset>]
  [--add <cap>] [--remove <cap>] [--revoke]` and
  `cloudfield member assistant pause|resume`.

**Audit fix.** `audit.list` already tells the Assistant from the person by
`via = assistant` (`internal/sshd/audit.go:247-257`) and records every
assistant write (`:151`). What it cannot say is under which authority, from
which turn, and whether a person approved. Add to `store.AuditEntry`
(`internal/store/audit.go:36-48`) and `protocol.AuditEntry`: `origin`
(`dashboard|phone|desktop|connector|event`), `event_id`, `approval`
(`grant|rule|auto|card`), `grant_id`, `grant_version`, `card_id`. They come
from the context marker of §3. Grant and ceiling changes, pause and resume
are added to `auditedMethods` (`audit.go:53-82`) so they are security
entries.

Events and records outside audit: runs and room messages already record a
connector client through `domain.WithVia` (`internal/domain/domain.go:1051`,
read at `internal/scheduler/launch_run.go:62`, `internal/collab/collab.go:428`).
Record the Assistant the same way, but under its own context key: reusing
`WithVia` would trip `sshd/preference.go:85`, which treats any `Via` as a
connector. The session timeline then shows "by <member>'s Assistant" on its
launch and messages. A message injected by the Assistant reaches the agent
with a first line naming it as the Assistant acting under grant version N, so
the agent and the transcript tell it from the person. The event envelope
(`internal/events/event.go:114-121`) is not changed in v1.

## 7. Widening from chat

Chat words never write a grant. When the person writes "you can merge in
api", the Assistant calls a new tool `cloudfield_propose_grant` (tier
confirmed, method `assistant.grant.set` on the never list), which always
raises a card:

```text
Change what your Assistant may do in api (grant v3 → v4)
  + pr.merge        merges/day 5
  expiry 2027-01-03
  [Approve on this device]  [Decline]
```

- The server writes the diff from the current version and the proposed
  params; the model's text appears only as the quoted reason.
- The card binds to the base version: if the grant changed, approving fails
  with `grant changed since this card (now v5); nothing was changed`.
- It is decided only on a Cloudfield device: like a `forget` card it is
  `CloudfieldOnly` for connectors (`internal/assistant/connector.go:95-97`), and
  its push offers **Review…** and **Decline** only.
- Narrowing from chat ("ask me before merging in api") needs no card: the
  Assistant calls `assistant.grant.narrow`. A per-task "ask me first" is a
  hold in the knowledge layer that `grant.Decide` reads as a removal for that
  run; the Assistant may add one, only the person removes one.

The real liaison's boundary ("carry everything end to end unless I asked for
my confirmation") is the person choosing Merge on the Authority page, or
approving one proposal card; "unless I asked" is a narrowing, never a
widening.

## 8. v1

Ship: tables and `grant.Decide`; presets Off, Watch, Answer; capabilities
`watch`, `answer.questions`; the event origin; the three enforcement points;
parked cards in Needs you; Pause/Resume; Revoke; the Authority page and CLI;
audit fields; the proposal card; the admin ceiling over
the v1 capabilities.

Next: Run (`session.*`, `pr.create`), then Merge, then
`answer.permissions`, `directive.broadcast`, `rule.activate`, as each
precondition check gets an end-to-end test that a steered Assistant (a
scripted mock agent, no real login) cannot pass it.

## Open questions for the person

1. Default ceiling: exclude `pr.merge` until an admin allows it (proposed),
   or allow all?
2. Expiry for Run and Merge: 30 days (proposed) or none, like rules?
3. Should a grant pass calls in a turn the person started (proposed: yes),
   or only in unattended turns?
