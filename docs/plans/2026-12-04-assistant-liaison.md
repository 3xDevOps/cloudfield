# The Assistant as a person's liaison to their agents

Status: proposal. Nothing is built until the owner accepts it. Builds on
[assistant.md](../assistant.md), the
[v2 plan](2026-11-03-assistant-v2.md) (phases 1-4 built, 5-7 not), the
[sign-in and standing-jobs plan](2026-11-03-assistant-signin-and-standing-jobs.md)
and the sister plan for the shared knowledge layer,
`docs/plans/2026-12-04-knowledge-layer.md` (in progress in another session).
Facts with file and line are in [assistant-liaison/research](assistant-liaison/research/).

## Goal

One person talks loosely to their Assistant, the panel on the right of the
dashboard. The Assistant turns that into work across about twenty sessions,
keeps them moving while the person sleeps, checks the work itself, and comes
back only with what changed, what needs the person, and a recommendation. It
decides only what the person granted it, and the server enforces that.

## Recommendation

Build it in three releases. The server, not the model, owns everything that
must be durable or trusted: authority, waking, delivery, budgets, evidence and
the brief's facts. The model only judges.

| Release | What the person gets | Pull requests | Size |
| --- | --- | --- | --- |
| **v1: answers while you are away** | Grant per workspace (Off, Watch, Answer), event wakes with no model when quiet, leads that ask the person without stopping, one Needs you list with the Assistant's pick, a brief of what it decided with Override, Pause from the phone | 6 | about 9,000 lines |
| v2: runs the fleet | Run preset (launch, message, close), fleet health, evidence-rendered "done" lines, hold/go directives and decisions through the knowledge layer | 5 | about 7,500 lines |
| v3: merges and hands over | Merge preset, handoffs, corrections, pictures checked, connector brief | 4 | about 5,500 lines |

**After v1 the owner can** leave twenty leads running overnight with their
design and review-gate questions answered within about two minutes, inside
the grant he set, with no outside liaison and no timer. A lead that asks him
something keeps working on its stated default. In the morning one list shows
what waits for him, each with a pick, and one brief shows what was decided for
him, each with Override. Today none of that happens: no event starts an
Assistant turn (`internal/sshd/assistant.go:132` and
`internal/sshd/assistant_ask.go:254` are the only callers of
`Service.Prompt`), and a lead that asks a person stops
(`internal/mcpbridge/tools.go:173`).

## Decisions for the owner

| # | Decision | Options | Pick |
| --- | --- | --- | --- |
| D1 | Scope of v1 | Watch + Answer only / also Run / also Merge | **Watch + Answer**; Run in v2 after its preconditions have tests |
| D2 | Does a grant also skip cards in a turn the person started? | Yes / only unattended turns | **Yes**: one authority, the same in chat and at 3 a.m. |
| D3 | Do approval rules and auto-approval pass calls in unattended turns? | Yes / no | **No**: they were granted for turns a person watched; the grant is the unattended authority |
| D4 | Expiry of Run and Merge grants | 30 days / none, listed with last use | **None**, like approval rules (owner decision 3 of v2); the brief shows each grant's age weekly |
| D5 | Default workspace-admin ceiling | All grantable / all but Merge and Broadcast | **All but Merge and Broadcast**, an admin opens them |
| D6 | At an ask's deadline, may the server tell the lead "your default stands"? | Yes / no, the lead waits | **Yes**: the lead chose the default; nothing is decided for the person |
| D7 | Default ask deadline | 30 min / 2 h / 8 h | **2 h**, the lead may set 5 min to 24 h |
| D8 | Standing instructions expire? | 7 days / never, with a staleness check | **Never by default**; the person may add "until"; one whose stated reason no longer holds is not applied and the brief asks |
| D9 | Assistant model | Adapter default (today) / one setting / per-turn switching | **One setting**, chosen by the person; no per-turn switching |
| D10 | Wake budget | 100/day (v2 owner decision 5) / other | **Keep 100**, Settings changes it |
| D11 | Member-wide cap on live sessions, counting subsessions their agents start (the sister plan raised it; the "go ham" saturation came from leads' subsessions) | Yes / no | **Yes**, a small server pull request beside knowledge-layer R1; owned by neither plan's store |
| D12 | Connector tool list (35 tools, 14,814 of 15,000 bytes, `TestConnectorToolList`) | Raise the budget / add nothing in v1 | **Add nothing in v1**: connector people use `aether_ask_assistant` and see ask rows in `aether_needs_attention`; v3 decides on a brief tool |

## What exists and what is missing

Today's Assistant: an Enhanced Claude Code or Codex session per member, in its
own container on the server, on its own sign-in (`docs/assistant.md:9-12`,
`:16-31`); no model is chosen, so the adapter default applies
(`internal/scheduler/assistant_host.go:27-45`). 19 read, 4 reversible and 16
confirmed tools (research 01). Confirmed calls raise a card; cards from a
dashboard turn wait 10 minutes, from a connector turn 24 hours
(`internal/assistant/card.go:25-30`). Approval rules
(`internal/assistant/rules.go`) and auto-approval
(`internal/assistant/confirm.go:24`: `run.launch`, `run.inject`, `run.kill`,
`env.save`, own sessions only) skip cards. Preferences keep the member's own
words, time and source message (`internal/assistant/preference.go`). Watches
the Assistant creates write notices into its transcript without starting a
turn (`internal/assistant/notice.go:40-82`). Every Assistant write is in the
audit log as `via=assistant` (`internal/sshd/audit.go:254`).

| Liaison line | Exists | Missing |
| --- | --- | --- |
| 1. Intent into work: briefs, model per job, launch, split | Launch with the person's meaning and `Assumption:` lines (`docs/assistant.md:214-237`); saved launch defaults; model per launch (`domain.LaunchOptions.Model`); overlaps read (`aether_overlaps`) | Team rules and "who else is in this code" in every brief (knowledge-layer resolver); launching unattended; a model-by-job rule the person states once (a standing instruction) |
| 2. Keep a fleet moving | Reads of every own session; `aether_answer`, `aether_decide_approval`, `aether_message_session`, each behind a card (`internal/ops/write.go:116-141`) | Waking on events; acting with no person present (cards die in 10 minutes); broadcast to all leads; re-ordering |
| 3. Answer inside a boundary | Approval rules and auto-approval for launch, message, stop, environment save | A boundary for questions, review gates, merges and follow-ups; an in-person-only list the server enforces; widening only by the person |
| 4. Check before repeating | `aether_pr_status`, `aether_session_changes`, progress evidence lines (`docs/assistant.md:195-201`) | Evidence rendered by the server for "done"; "checked / not checked" lines; corrections; pictures; release signatures (only the server's own update pointers exist, `internal/protocol/serverupdate.go:215-248`) |
| 5. Hold the memory | Preferences (member's words, private); team memory notes, briefed once at launch (`internal/scheduler/coauthors.go:55-70`) | Standing vs one-time; decisions; owed items; "while you were away" (knowledge layer stores, this plan shows) |
| 6. Hand over, close, archive | `aether_handoff_session`, `aether_stop_session`, lifecycle, behind cards; `run.close_check` | A handoff object (knowledge layer R2); closing unattended when `close_check` is clean |
| 7. Speak in his format | Preferences apply; action cards; pushes for cards | A brief built from server rows; decision tables with a pick; push only for what only the person can fix |

| The product did not give it | This plan |
| --- | --- |
| Wake on events instead of a timer | §2 |
| Rules that reach every running session | Knowledge layer (live propagation); §11 |
| A handoff object | Knowledge layer R2; §11 |
| One list of everything that waits on a person | §4 |
| A statement of what it may decide alone | §1 |
| Fleet health | §8 |
| Ask without freezing | §3 |
| A cheap way to idle | §2: the server triages; a quiet hour costs no model turn |

## 1. Authority

### The grant

A grant says what one member's Assistant may do without asking, in one
workspace. It is authorization, not a preference: only the person writes it,
on their own Cloudfield device, and the server checks it on every call.

New tables (one migration; re-check the version against `main` before
merging):

```text
assistant_grants             id, member_id, workspace_id, version; UNIQUE (member_id, workspace_id)
assistant_grant_versions     grant_id, version, preset, launches_per_day, live_launched_max,
                             messages_per_hour, merges_per_day, expires_at, written_via,
                             written_device, from_card, created_at       -- append-only
assistant_grant_capabilities grant_id, version, capability CHECK (capability IN (...))
workspace_assistant_ceiling  workspace_id, version, set_by, set_at, + capability rows
```

- One row per workspace, never a wildcard: a workspace created later starts
  at **Off**. "Apply to all my workspaces" writes one row each.
- Revoking writes a new version at `off`; history stays, so every audit entry's
  `(grant_id, version)` resolves.
- **Pause** is member-wide: `assistant_settings.liaison_paused_at`. No wake
  runs; a call already in flight parks.

### Capabilities and presets

| Capability | Lets pass without the person | Server-checked preconditions |
| --- | --- | --- |
| `watch` | Read tools; `watch.create`/`update` without `relay_to`; waking on own sessions' events | Role reach (`internal/permissions/permissions.go:221-248`) |
| `answer.questions` | `run.input.respond` on a question or form; `run.inject` as the reply to an ask | Own run; request kind not `permission` or `sudo-` (looked up as `connectorAnswerRefusal` does, `internal/sshd/connector_scope.go:140-155`); for `run.inject` the run needs the person (`Run.NeedsAttention`, `internal/domain/domain.go:230`) from a `needs-input` or `blocked` report or an open ask; one reply per need |
| `answer.permissions` | Allow once or deny once on a `permission` request | Own run; never `sudo-`; never "always" (`internal/ops/write.go:1056-1061` already never chooses it) |
| `session.message` | `run.inject` to any own live session | Own run; messages per hour |
| `session.launch` | `run.launch`, `run.relaunch` | Own account, no fallback, no extra workspaces, never Root, no limits override (the fields `rules.go:123-132` already refuses for rules); launches per day; live launched; scheduler admission (`internal/scheduler/capacity.go:23-31`) |
| `session.steer` | Pause, resume, mode switch | Own run |
| `session.close` | `run.close`, `run.review` complete, `run.archive`, `run.kill` | Own run; `run.close_check` returns no warning (`internal/protocol/close_check.go`), else parks |
| `pr.create` | `run.pr.create` | Own run |
| `pr.merge` | `run.pr.merge` | PR recorded on an own run; `expected_head` equals the head read at decision time; not draft, `MERGEABLE`, `CLEAN`, no blockers (`internal/protocol/runrepo.go:368-433`); merges per day |
| `directive.broadcast` | A hold/go directive through the knowledge layer | Own runs, or the workspace with the role; expiry at most 24 h |
| `rule.activate` | Activating a standing rule through the knowledge layer | In no preset |

| Preset | Capabilities | Default limits |
| --- | --- | --- |
| Off | none: conversation only, as today | |
| Watch | `watch` | |
| Answer | + `answer.questions` | |
| Run | + `session.message`, `session.launch`, `session.steer`, `session.close`, `pr.create` | 10 launches a day, 4 live, 30 messages an hour |
| Merge | + `pr.merge` | 5 merges a day |

`answer.permissions`, `directive.broadcast` and `rule.activate` are separate
boxes from Answer up. The capability rows are the truth; a preset is a label.
There is no review-gate object in the code: a review or design gate is a
session asking, so deciding one is `answer.questions`.

### In person only, whatever the grant

Refused before any grant, rule or auto-approval in an unattended turn; a card
in a turn the person started: sign-ins and agent logins; account sharing;
roles, membership and devices; releases, tags and promotions; server
settings and updates; secrets; repository settings; security disclosure;
approval rules, auto-approval, grants, ceilings and Resume; memory pins;
forgetting a preference; saving the environment; launch defaults;
protecting a session; handing a session to another member (`run.handoff`
moves it to them: that is sharing); template launches; answering a teammate's
room question (v2 phase 6); and anything on another member's session.

### Where it is enforced

- A new server-only origin `event` beside the four doors
  (`internal/protocol/assistant.go:141-147`). Only the wake loop creates it;
  `Door()` maps any client-supplied name except phone and desktop to
  dashboard (`internal/assistant/card.go:63-68`), so no client can claim it.
- One function, `grant.Decide(ctx, member, origin, call)` returning pass,
  park or refuse, in a new package `internal/assistant/grant`. It is called
  from the two places that decide today: the approver for confirmed calls
  (`internal/assistant/confirm.go:55-147`) and `grantGate` for reversible ones
  (`internal/assistant/connector.go:281-300`).
- A backstop in `dispatch` (`internal/sshd/control.go:300-338`) right after
  `connectorScopeRefusal` (`:322`) runs the same check on every call an
  unattended turn makes, at the last moment before the handler; a merge's
  `expected_head` closes the gap after it.
- Composition:

| | Turn the person started | Unattended turn |
| --- | --- | --- |
| In person only | card | park |
| Other member's session | card, as today | park |
| Grant covers | pass, recorded `grant` | pass, recorded `grant` |
| Rule or auto-approval covers | pass, as today | park (D3) |
| Nothing covers | card (10 min) | park (24 h) |

A parked call is a card stored with its exact parameters
(`assistant_cards`), shown in Needs you as "Assistant asks: <server-written
summary>", pushed like cards today, and run once on the server if approved
and if its summary still reads the same (`runParked`, `card.go`). The model is
told it parked and moves on.

### Assume the model is steered

Every unattended turn reads text agents wrote. So each capability must be a
loss the person accepted when they ticked it, bounded by the server:

| Preset | Worst a steered Assistant does | Bounds |
| --- | --- | --- |
| Watch | reads what the member can read; spends wakes | role reach; 100 wakes a day; watches without relay only notify the person |
| Answer | picks a wrong option; replies with harmful instructions to an own session that asked | own sessions in granted workspaces; only while the session waits; one reply per need; the session's own permission tier and sandbox; branch protection |
| Run | launches up to the cap with any task; messages and closes own sessions | own account, no fallback, never Root; daily and live caps; memory admission; close only with a clean `close_check`, so no unmerged work is lost |
| Merge | merges a green, clean PR an own session wrote | head pinned; GitHub's `CLEAN`; no failing checks or changes requested; merges a day; branch protection |

What a grant does **not** bound, stated in `security.md`: a session the
Assistant answers acts with its own tools and git login; the Assistant's own
shell reaches the network (it installs its adapter from npm,
`docs/assistant.md:67-73`) and egress is not limited. Unattended writes share
one per-member rate limit shaped like the connector's (burst 30,
`internal/connector/connector.go:55-58`).

Turn taint (v2 §5) is not built: every unattended turn reads session text,
so taint would remove all authority. The grant already assumes a steered
model. Taint returns with teammate requests.

A lead cannot talk the Assistant into more authority, because nothing the
Assistant can call widens a grant: `assistant.grant.set` and
`assistant.resume` are refused on its tool socket and to connectors by
`memberOnly` (`internal/sshd/assistant.go:246`), as approval rules are today.
The Assistant may only narrow: `assistant.grant.narrow` and
`assistant.pause` are on its socket. Known exposure, as for rules today: the
CLI signed in inside a session acts as the person (`docs/security.md`).

### Widening from chat

Chat words never write a grant. "You can merge in api" makes the Assistant
call `aether_propose_grant`, which always raises a card with the
server-written diff, bound to the grant's current version, decided only on a
Cloudfield device (as `forget` cards are for connectors,
`internal/assistant/connector.go:95-97`). "Ask me before merging" narrows at
once with no card. The real liaison's boundary, "carry everything end to end
unless I asked for my confirmation", is the person choosing Merge once; "unless
I asked" is a narrowing.

### Visibility and audit

- **Settings → Assistant → Authority**: a row per workspace with preset,
  boxes, limits, "capped by a workspace admin", and **Revoke**. **Pause** is a
  button in the panel header, on the phone, in Settings and on the
  Assistant's pushes; **Resume** only on a device.
- `audit.list` already marks `via=assistant`. It gains `origin`, `event_id`,
  `approval` (`grant`, `rule`, `auto`, `card`), `grant_id`,
  `grant_version`, `card_id`. Grant, ceiling, Pause and Resume changes become
  security entries.
- Runs and room messages record "by <member>'s Assistant" under a new
  context key (reusing `domain.WithVia` would trip
  `internal/sshd/preference.go:85`, which treats any `Via` as a connector). A
  message the Assistant sends starts with a line naming it and the grant
  version, so the agent and the transcript tell it from the person.
- CLI: `cloudfield member assistant grant [--workspace <ws>] [--level <preset>] [--add <cap>] [--remove <cap>] [--revoke]`
  and `cloudfield member assistant pause|resume`.

## 2. The liaison loop

### Event sources

| Source | Today | Class | Cost |
| --- | --- | --- | --- |
| Own sessions' needs: question, permission, needs-input, blocked, usage limit, disconnected | Watch notices, deduplicated per need, for sessions the Assistant launched or messaged (`Follow`, `internal/watch/assistant.go:57`) | A: wakes at once | S: with a grant of Watch or more, follow every own live session |
| Finished, failed | Same watches | B | none |
| Checks and merge on own PRs | Watch conditions `ci`, `pr_merged` exist, not in `Follow`'s defaults; GitHub polled with the member's `gh` login | B | S |
| A lead asks the person (§3) | No | A | in §3 |
| Possible stall standing 30 min | `run.status` stalled + `StatusChangedAt` | C | S |
| PR removed from a merge queue; two removed from one repository within 30 min | Per PR only (`internal/github/mergequeue.go`) | B; C | S |
| Launch refused for capacity | Last refusal in `server.capacity`; no event | C | S |
| Parked card failed | Card state | B | S |

A possible stall alone does not wake: it is a timer label that is never Needs
you (`docs/failure-handling.md`). A decided card does not wake: the server runs
it. A person's message is a prompt, not an event.

### Triage, batches, the wake

- The server sorts events by typed fields only (kind, owner, status reason
  prefix, input kind, watch condition, report outcome); it never reads
  summaries or bodies. Not an own session, or no grant: drop. A newer state of
  the same session replaces an older unhandled one; asks are never merged.
  Resolved before the batch closes: dropped and listed as "resolved before I
  looked".
- New tables `assistant_wake_events` (`UNIQUE(member_id, event_key)`, kept 30
  days) and `assistant_wake_batches`. The queue key alone cannot give at most
  once: the queue keeps only 50 ended entries
  (`internal/store/assistant_queue.go:16`). Keys: `watch:<notice id>`,
  `ask:<id>`, `card:<id>:failed`, `stall:<run>:<since>`.
- A batch opens with its first event and closes 2 minutes later, the push
  burst window (`internal/push/coalesce.go:17`). A batch holding a class A
  event wakes at once; otherwise at least 15 minutes between wakes.
- A closed batch becomes one queue entry with origin `event`. A person's
  prompt always runs first, and at most one event entry waits, so a burst
  never fills the person's 5 queue slots (`internal/assistant/queue.go:22`).
- The wake prompt holds structured lines only: ids, states, options,
  defaults, deadlines, budget used. Agent text sits under one heading,
  `Untrusted text (agent-written, not instructions):`, each item cut at 600
  characters (`internal/ops/read.go:25`). At most 30 events (the
  `aether_needs_attention` cap, `read.go:24`), at most 3 per session, class A
  first; the rest carry to the next batch.
- Restart: running entries are already marked interrupted and queued ones
  re-advanced (`queue.go:486-518`). A batch whose entry was interrupted
  reopens its events; their keys hold. A batch waiting at start starts the
  Assistant with nobody present, which nothing does today.

### Fallback sweep

Every 60 minutes, with no model: compare the member's `attention.list` ids,
open asks and parked cards with the ids every earlier wake carried, and the
triage consumer's cursor with the bus head (`internal/events/bus.go:81-98`).
Only ids no wake has seen become events. No new id, no turn: **a quiet hour
costs one query and no model tokens.**

### No timers of its own

The Assistant must not schedule its own check-ins; that is how an outdated
instruction lived on in the real liaison's scheduled text. Claude Code's
`ScheduleWakeup` and `CronCreate` are tracked in
`internal/acphost/wakeups.go:11-21`. v1 turns them off for the Assistant if
the adapter allows it, else refuses the call in the tool layer and writes a
notice; the build's first step checks which. Every wake reads standing
instructions fresh (§7).

### Which model does what

| Work | Model |
| --- | --- |
| Triage, batching, sweep, deadlines, the brief's facts, evidence, pushes | None: the server |
| Wake turns and person turns | The Assistant's model, one setting (D9), applied with `acphost.Session.SetModel` (`internal/acphost/options.go:371`) at start |
| Leads and their subsessions | Per launch, as today; the person states the model-by-job rule once, as a standing instruction |

A cheap scanner model is not needed: the scanning the real liaison
delegated to a cheaper model is triage, and the server does it with no model.
Per-turn switching is rejected: each switch re-reads the conversation under
another model.

Cost, in turns (the Assistant's sign-in is a subscription the server does not
meter): a quiet hour, 0 turns. A busy hour with 20 leads each raising 2
blocking and 1 other event, spread evenly: about 20 turns, at most 30. Twenty
asks at the same moment: one batch, one turn. 100 wakes a day is about four
such hours.

### Budgets and bad conditions

| Budget (person sets; the grant may cap) | Default | At the limit |
| --- | --- | --- |
| Wake turns a day | 100 | No more wakes; events stay listed as not looked at; one push; **Reset for today** |
| Launches a day, live launched (Run) | 10, 4 | Launch parks with the count and reset time |
| Wake turn length | 10 min | The server cancels the turn (`Service.Cancel`); its events reopen |

| Condition | Behavior |
| --- | --- |
| Laptop closed | Nothing runs on it: the loop, the Assistant's container and its sign-in are on the server |
| Out of usage | `acphost.UsageLimit` (`internal/acphost/usagelimit.go:16`) on the failed turn; wakes stop until the reset the message names, else 60 min; one push `Assistant out of usage: 6 events not looked at`; no shared accounts (as today) |
| Signed out, sign-in refused | Wakes stop; one push naming **Settings → Assistant → Sign in**. Asks, deadlines, parked cards and the brief keep working: none needs a model |
| Vendor unreachable | Batch retried after 5 min, doubling to 30; push after 30 min failing |
| Server under memory pressure | Class B and C wakes wait while a launch would be refused (`internal/scheduler/capacity.go:52-54`); class A still wakes |
| Server slow | Nothing waits on a model to deliver: answers, defaults and directives are store rows read by the existing inbox, delivered at least once |

## 3. Asking the person without freezing

Why four leads froze: the only ways to ask a person stop the lead.
`needs-input` says "end your turn after it" (`internal/mcpbridge/tools.go:173`);
an Enhanced agent's own question tool waits inside the tool call
(`internal/acphost/conn.go`, the question request path). The answer then had to
travel through the slow server as `run.inject` from an outside connector.

Fix: `coord.ask` takes `to: "owner"` (`aether_ask` and
`cloudfield-internal ask --owner`) with `question` (1 KiB), 2-4 `options`, a
required `default`, and a `deadline` (5 min to 24 h, default 2 h, D7). It
returns `question_id` at once, as `coord.ask` already does
(`internal/coord/mailbox.go:304-331`), and the lead continues on its default.

- Stored in `person_asks` (run, workspace, member, question, options,
  default, deadline, state `open|answered|defaulted|withdrawn`, answer,
  answered_by, grant id and version or device, times).
- An answer, from any device or from the Assistant inside its grant, is one
  transaction: the row and a `reply` mail into the lead's inbox. Delivery is
  the inbox, at least once, with its wake rules.
- At the deadline the server writes `no answer by 14:40; your default "wait"
  stands` (D6).
- The session guide (`internal/coordhooks/guide.go`) says: ask the owner with a
  default and keep working; use `needs-input` only when nothing can proceed.
- An agent's own question tool is unchanged. The brief lists any request open
  over 10 minutes as `waiting inside a question since 02:14`.

## 4. One list of what waits on a person

Today's list (`internal/sshd/attention.go:352-500`) holds permission
requests, questions, queued messages, teammates' questions, disconnected,
blocked, needs-input, ready and failed. Not in it: a question in an
`answered`, `waiting`, `success` or `failure` report; a message to the person
(no such channel exists).

- New row kind `ask`, from one query per workspace on a partial index
  (`person_asks(workspace_id, member_id) WHERE state = 'open'`), read into a map
  before the row loop, as #1758 requires: every source indexed, no per-row
  lookup. Mirrored in `web/src/lib/needs-you.ts`.
- `aether_report` gains optional `asks` (at most 3) on every outcome; each
  becomes a `person_asks` row. So a question can no longer hide in a report.
- Parked Assistant cards join the list ("Assistant asks: ..."). Today they
  show only in the panel.
- Each row shows the Assistant's pick and one-line reason when it filed one.
  `aether_needs_attention` returns ask rows with `answer_with: aether_answer`,
  so connector users get them with no new tool.

## 5. Verification

- New read tool `aether_evidence {run_id | pr}` returning server facts with
  source and read time: PR state, head and merge sha, checks at a sha, report
  outcome, queue removal reason, and for the Cloudfield server's own update
  the signed pointers. The project's own release pipeline has no record in
  the server: the tool says `not checked: no Cloudfield record`.
- A "done" line is rendered, not written: the Assistant files
  `{run_id, claim: merged|reviewed|fixed}` and the server renders the status
  from evidence: `merged at 1a2b3c4, 06:58 (GitHub, read 07:01)`, or
  `claimed, not verified`.
- Each wake reply ends with two server-filled lines: `Checked:` (the evidence
  reads this turn made) and `Not checked:` (claims filed without one).
- Corrections (v3): when later evidence contradicts a rendered line (closed
  unmerged, removed from the queue, reverted), the server adds a Correction
  linked to it, first in the next brief.
- Pictures (v3): the evidence tool returns a PR's images so the Assistant
  opens them; until then the brief says `Not checked: pictures`.

## 6. Reporting

The brief sits at the top of the panel above the conversation, built by the
server from rows, in this order:

1. **Needs you**: asks, permission requests, parked cards; each with the
   Assistant's pick, its reason, and one button per option.
2. **Decided for you**: every answer or action taken under the grant, with its
   grant version, **Override** while the ask's deadline holds, **Undo** where
   the action is reversible.
3. **Changed**: rendered done lines; finished and failed sessions.
4. **While you were away**: since the person's presence ended (presence TTL 45
   s, `internal/approvals/inbox.go:23`), as counts past 10 lines, and the wake
   budget used.

A decision table is filed as options plus a pick; the server renders
`Option | Effect | Pick` with the pick marked, and the person answers with one
button. Format preferences (short, tables, what changed first) are the
person's standing instructions and apply to the conversation.

Push only what only the person can fix: an item outside the grant whose
deadline falls before the next digest; Pause, budget, out of usage, signed
out; later, a Correction to something already pushed. Routing and the 2-minute
burst reuse `internal/push`. Decisions the Assistant made are not pushed.

## 7. One-time words and standing instructions

The knowledge layer stores them; this plan sets the Assistant's behavior:

- Words in a message apply to that task (scope `run` in the knowledge layer,
  expiring when the run closes).
- Standing only on explicit words ("from now on", "always") plus a confirm
  chip that shows the words, the scope and an optional "until" or "because".
  Repetition only makes the Assistant suggest one.
- **Settings → Assistant → Standing** lists each with the person's words,
  when they said them, scope, last applied, and **Remove** (one click).
- A standing instruction whose "until" passed, or whose "because" names a
  condition the server can check (load, the merge queue) that no longer
  holds, is not applied; the brief asks `Still want "<words>"?` with **Keep**
  and **Remove**. That is the "go ham launching" failure: its reason was the
  server having room.
- Server caps hold whatever an instruction says (§2 budgets, D11).
- v1 uses today's preferences (words, time, source, forget) as the standing
  list; task scope and "until/because" arrive with knowledge-layer R2.

## 8. Fleet health

The Assistant cannot read load or update state today: `server.capacity`,
`system.stats` and `server.update_status` are readable by any member but are
not in its tool table (`internal/assistant/tools/tools.go:43-107`). v2 adds
them as read tools and a **Fleet** line in the brief: launches refused for
capacity, memory pressure, live sessions, open asks, PRs removed from a merge
queue, the server's update state. A repository-wide merge-queue read is not in
the server (only per PR); v2 derives "queue unhealthy" from two removals in
30 minutes and leaves a full read to later.

## 9. Many people and teams

- Each member's Assistant holds only its member's grant; effective authority
  is grant ∩ workspace ceiling ∩ the member's role. A grant only removes; the
  handler's role check (`internal/sshd/guard.go:96-127`) still runs.
- Another member's sessions: read as the role allows; never written
  unattended, even by an admin's Assistant; in a person's turn the card stays
  (`confirm.go:36-38`). Wakes come only from the member's own sessions, as
  `attention.list` lists only the caller's (`attention.go:316-320`).
- Workspace admins set a ceiling (D5); lowering it applies on the next call,
  and the member's row shows "capped by a workspace admin". The workspace's
  members list shows each member's effective preset.
- Nothing passes between Assistants until v2 plan phase 6 (team requests).

## 10. Surfaces

| | Sidebar | Phone | Connectors (Claude, ChatGPT) |
| --- | --- | --- | --- |
| Brief | top of the panel | top of the Assistant sheet | through `aether_ask_assistant` ("what changed?") |
| Answer an ask | buttons in Needs you and the brief | Needs you row; push action **Review…** | `aether_answer` on ask rows of `aether_needs_attention` |
| Grant | Settings → Assistant → Authority | same page, one column | read only; widening only on a device |
| Pause | panel header | Assistant sheet header and push action | not in v1 (D12) |
| Standing list | Settings → Assistant → Standing | same | read through the Assistant |

Tool and connector names stay as they are.

## 11. Boundary with the knowledge layer

Agreed by message with the sister session:

- It owns what is stored, resolved and delivered: rules, preferences,
  knowledge, lessons, decisions, handoffs, directives, run-scoped
  instructions, live propagation with acknowledgements, provenance on every
  record (author, the person's words, when, source).
- This plan owns the loop, authority and experience. Grants live in this
  plan's tables, never in the knowledge store; the knowledge layer calls
  `grant.Check(member, workspace, capability, version)` when it records a
  delegated decision, activates a rule, or activates a directive, and stores
  the grant id and version.
- A hold/go directive is a rule with `directive=true`, scope own runs or the
  workspace, expiry at most 24 h; a later "go" supersedes the "hold" by id, so
  crossed messages resolve by version, not arrival.
- Today's Assistant preferences migrate into the knowledge store as private
  member preferences.
- The Assistant reads through the resolver with a liaison profile and its own
  budget.
- Order: v1 needs nothing from it; v2 needs R1 (directives, decisions, live
  propagation); v3 needs R2 (handoffs).

## UI mocks

Dark mode, desktop 1440 and phone 390, rendered with the dashboard's own
components and test data. Linked by commit from the assets branch; see the
pull request description for the pictures.

1. The panel's brief: Needs you with picks, Decided for you with Override,
   Changed with Checked and Not checked.
2. Settings → Assistant → Authority.
3. The grant proposal card.
4. Settings → Assistant → Standing.
5. The phone's Needs you with an ask row, and an out-of-usage push.

## Security

| Threat | Control | Enforced by |
| --- | --- | --- |
| A lead or web page steers the Assistant into an action | The grant bounds every unattended call; the server re-checks preconditions at dispatch | Server (`grant.Decide`, dispatch backstop) |
| Text widens the Assistant's authority | Nothing on its socket or a connector widens a grant; widening is a card decided on a device | Server (`memberOnly`) |
| The Assistant approves its own card | Its socket cannot decide cards (today) | Server |
| A forged event origin | `event` is stamped only by the wake loop | Server |
| A steered merge | Own PR, pinned head, `CLEAN`, no blockers, daily cap, branch protection | Server and GitHub |
| A steered flood of launches | Daily and live caps, memory admission, D11 | Server |
| Acting on another member's sessions | Never unattended | Server |
| A stale approval runs against a changed world | Parked cards re-render and fail on change (today) | Server |
| A one-time remark becomes standing | Standing only from explicit words plus a click; listed; one-click Remove | Server stores; the model proposes |
| Wake loops (an answer triggers an event that wakes it) | Triage drops events the Assistant's own call caused for the same need; one reply per need | Server |
| Leaking private data in an answer | Answers reach only the member's own sessions; teammate requests stay out | Server |

Not enforced, written in `security.md`: what a session does with an answer;
the Assistant's shell network access; that the Assistant treats agent text as
data inside a turn (the wake prompt's untrusted heading is hygiene, not a
boundary).

## Failure modes: 3 a.m., nobody watching

| Failure | What happens |
| --- | --- |
| 20 leads ask at once | One batch, one turn; covered asks answered; the rest listed with picks; leads continue on defaults |
| Out of usage | Wakes stop; one push; deadlines still fire; the brief keeps counting |
| Signed out | Same; the push names the sign-in place |
| Restart mid-wake | Entry interrupted; events reopen by key; no action twice (card claim) |
| Server slow | Leads never wait; answers are rows; B and C wakes wait under memory pressure |
| Event consumer drops events | Resubscribe from the cursor; the hourly sweep catches the rest |
| Budget reached | Events kept as not looked at; one push; Reset for today |
| A wake hangs | Cancelled at 10 minutes; events reopen |
| A steered wake launches 50 sessions | Caps and admission refuse; each refusal audited; Pause from the phone |
| Hold and go sent a second apart | Versions decide |
| A stale standing instruction | Not applied; the brief asks |
| The model claims "fixed" | `claimed, not verified` until evidence exists |
| A grant revoked mid-turn | The next call is checked against the current version and parks |

## From the person's side, and from the fleet's

Person: "go through the issues and fix the good ones" → with Run granted the
Assistant writes standalone briefs (the knowledge resolver adds the team's
rules and who else is in the code), launches within the cap, and its pushes
stay silent until something only the person can do appears. With Answer only
(v1), it proposes the launches as one card listing each brief, and runs the
fleet's questions after the person approves. Nothing surprising: every action
names its grant, and Decided for you lists each one with Override.

Fleet: twenty leads asking at once get one batch and one turn, at most three
items per lead in a prompt so one lead cannot crowd out others, oldest
blocking first, leftovers first next time. Every lead keeps working on its
default; none depends on the Assistant answering quickly.

## Acceptance criteria

Each runs as an integration or end-to-end test with a scripted mock agent; no
real agent login and no installed agent CLI.

1. A grant of Answer passes `run.input.respond` on an own session's question
   in an unattended turn and records `approval=grant` with the version; the
   same call on a permission request, on another member's session, or with
   Watch only parks.
2. No method reachable from the Assistant's tool socket or a connector widens
   a grant or resumes a paused Assistant (table test over every method).
3. A needs-you notice on an own session yields exactly one wake; a restart
   between delivery and wake yields no second.
4. Twenty asks within 60 seconds give one turn whose prompt lists 20 items;
   40 give one of 30 and carry 10.
5. A quiet hour queues no entry.
6. A person's prompt queued behind an open batch runs first.
7. Wake 101 is not queued; the brief shows the count; Reset queues it.
8. A mocked usage-limit error stops wakes until the reset and pushes once.
9. `ask --owner` returns in under a second while the server's answer path is
   stalled; the answer arrives as inbox mail; the deadline writes the default
   line.
10. `EXPLAIN QUERY PLAN` of the ask query uses its partial index; no per-row
    query is added to `attention.list`.
11. Pause from the phone stops the next wake and parks an in-flight call.
12. A claim with no merge record renders `claimed, not verified`.
13. Pushes go only for items outside the grant and for limit states.

## Pull requests, costed

Sizes are estimates from comparable merged pull requests: approval rules
(#714, 1,513 lines added), durable cards (#716, 2,284), the prompt queue
(#719, 1,872), `aether_ask_assistant` (#718, 1,598), push actions (#722,
1,544). Each gets two adversarial reviewers, a security pass with two fresh
reviewers where authority, delivery or stored data is touched, proof on a
private instance, and pictures plus the design loop where a person sees it.
Review rounds and proof add roughly a day of elapsed time per pull request.

### v1: answers while you are away

| # | Pull request | Touches | Size | Security pass |
| --- | --- | --- | --- | --- |
| 1 | `feat(assistant): grant the assistant authority per workspace` — tables, `grant.Decide`, event origin, approver and `grantGate` calls, dispatch backstop, Pause, audit fields, CLI | `internal/assistant/grant`, `confirm.go`, `connector.go`, `sshd/control.go`, `store`, `cmd/aether` | L, ~2,200 | yes |
| 2 | `feat(coord): let a session ask its owner without stopping` — `person_asks`, `coord.ask to:owner`, report `asks`, deadline default, attention row, guide text | `internal/coord`, `mcpbridge`, `sshd/attention.go`, `web/src/lib/needs-you.ts` | M, ~1,500 | yes (delivery) |
| 3 | `feat(assistant): wake the assistant on its member's session events` — wake tables, triage, batches, event entries, sweep, budget, usage-limit and sign-in stops, no own timers, model setting | `internal/assistant`, `internal/watch` | L, ~2,000 | yes |
| 4 | `feat(dashboard): set what the assistant may do per workspace` — Authority page, proposal card, Pause in header and phone, parked cards in Needs you | `web/src/routes/settings`, `components/assistant` | M, ~1,300 | no |
| 5 | `feat(assistant): show what it decided and what needs you first` — brief rows, decision tables with a pick, Override, push policy | `internal/assistant`, `internal/push`, `components/assistant` | M, ~1,500 | yes (pushes) |
| 6 | `docs(assistant): describe the liaison` and the instructions' liaison playbook, with injection evals in `internal/assistant/eval` | `docs/assistant.md`, `security.md`, `coordination.md`, `instructions.md` | S, ~500 | no |

Order: 1, then 2 and 3 in parallel, then 4 and 5, then 6. At most two heavy
jobs at once.

### v2: runs the fleet

| # | Pull request | Size |
| --- | --- | --- |
| 7 | Run preset: launch, message, steer, close with `close_check`, caps | L, ~2,000 |
| 8 | Fleet health reads and the Fleet line; derived merge-queue signal | M, ~1,200 |
| 9 | `aether_evidence`, rendered done lines, Checked and Not checked | M, ~1,500 |
| 10 | Directives and decisions through the knowledge layer (needs its R1) | M, ~1,500 |
| 11 | Standing list with task scope, until and because, staleness (needs R2 preferences) | M, ~1,300 |

### v3: merges and hands over

| # | Pull request | Size |
| --- | --- | --- |
| 12 | Merge preset with server-checked preconditions | M, ~1,500 |
| 13 | Handoffs through the knowledge layer (needs R2); close and archive flows | M, ~1,500 |
| 14 | Corrections and pictures in evidence | M, ~1,300 |
| 15 | Connector: a brief or pause tool, within the budget decision of D12 | S, ~800 |

## Not in this plan

Teammate requests between Assistants (v2 plan phase 6); egress limits for
the Assistant's shell; a repository-wide merge-queue read; the project's own
release pipeline as evidence; per-turn model switching.
