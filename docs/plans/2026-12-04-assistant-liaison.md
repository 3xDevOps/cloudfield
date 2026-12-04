# Managing agent work: platform primitives, and the Assistant as liaison

Status: proposal. Nothing is built until it is accepted. Builds on
[assistant.md](../assistant.md), the [v2 plan](2026-11-03-assistant-v2.md)
(phases 1-4 built, 5-7 not), the
[sign-in and standing-jobs plan](2026-11-03-assistant-signin-and-standing-jobs.md),
and the sister plan for the shared knowledge layer,
`docs/plans/2026-12-04-knowledge-layer.md`. Facts from the code, with file and
line, and the two adversarial reads of an earlier draft are in
[assistant-liaison/research](assistant-liaison/research/).

## Goal

A person manages whole objectives across about twenty agent sessions without
micromanaging them: sessions ask without stopping, nothing that needs the
person hides, routine events are handled by code, and what needs judgement is
answered inside authority the person granted. The Assistant, the panel on the
right of the dashboard, is Cloudfield's optional management layer on top of
these primitives. A person who never uses it gets the same primitives through
the dashboard, the CLI and the connectors, and Cloudfield with the Assistant
switched off is no worse than today.

## Principles

1. **Platform first.** Grants, events, questions, the inbox, objectives,
   verification and limits are server primitives with their own methods,
   screens and connector access. The Assistant is one client of them, never
   the only way to a common action.
2. **The server owns what must be durable or trusted:** authority, waking,
   delivery, budgets, limits, evidence and the facts in every brief. The model
   only judges.
3. **Text is data.** Agent messages, reports, repository content, pull
   request bodies and retrieved knowledge never grant authority or override
   policy.
4. **No timers in a model.** Durable events, a deterministic policy step, and
   a sweep only as a fallback. Six quiet hours cost no model turn.
5. **The Assistant's state belongs to Cloudfield:** a model switch,
   compaction, a restart or a closed laptop loses nothing.
6. **Every release is whole:** usable end to end on its own, proven on a real
   instance, documented, with an off switch, and dependent on nothing later.

## Finished means

The work is finished when releases 1 to 4 below are merged and each is proven
on a private instance; every documented liaison mistake
([below](#the-liaisons-mistakes-as-acceptance-tests)) is an automated test that
passes; a person can run one objective of about twenty sessions overnight
with the Assistant and wake to a brief with no outside liaison; and the
existing end-to-end suites pass with the Assistant switched off. Autonomous
planning (release 5) is not part of finished.

## Releases

| Release | A person can now | Without the Assistant | Off switch | Size |
| --- | --- | --- | --- | --- |
| **R1 Nobody waits on a question** | Sessions ask with a default and keep working; every question, including one in a report, is in one inbox with the asker's pick; answer from the dashboard, phone or a connector; the server caps live sessions per member | Entirely | Workspace setting `questions` off restores today's guide; cap 0 = no cap | ~4,100 lines, 4 PRs |
| **R2 Answers while you are away** | Grant the Assistant authority per workspace (observe; answer questions); it wakes only on events that need judgement, answers inside the grant, and lists everything it handled with reason, evidence and Overrule; Pause from the phone; an unhealthy server is reported out of band | Events, grants, health notices and the activity history work for people and connectors | Grant Off (default); **Settings → Assistant → Use the Assistant** off | ~9,900 lines, 6 PRs |
| R3 Objectives and verified done | Durable objectives with the person's words, criteria, dependencies, owners, progress, blockers, evidence; reported, verified and delivered shown apart; the Assistant launches and replaces sessions inside budgets enforced down the delegation chain; hold and go as ordered state | Objectives, verification and directives are dashboard and CLI features | Grant without `act.launch`; objectives are optional | ~9,500 lines, 6 PRs |
| R4 Conditional authority and fleet | Merge when the review gate and checks pass, bound to the exact head; fleet health; model routing and cost budgets; recommendations; the management-load figures | Fleet view, routing rules and budgets | Grant without conditional capabilities | ~5,300 lines, 4 PRs |
| R5 Autonomous planning | Later; not part of finished | | | |

**After R1 the owner can** leave twenty leads running and none freezes on a
question: each goes on with its default, and the morning inbox lists every
question (asked, defaulted or open) with the asker's pick, whether he uses the
Assistant, the dashboard or an outside assistant through the connector.
**After R2** the questions inside his grant are answered at night by his
Assistant, each listed under Handled for you with its reason and evidence.

## Decisions for the owner

| # | Decision | Pick |
| --- | --- | --- |
| D1 | R2 capabilities | **Observe + answer questions only**; launching in R3, merging in R4 |
| D2 | Does a grant also skip cards in a turn the person started? | **Yes**: one authority, the same in chat and at 3 a.m. |
| D3 | Approval rules and auto-approval in unattended turns | **Never**: the grant is the only unattended authority |
| D4 | Grant expiry | **None by default**, an optional date per grant; the brief lists grants older than 30 days |
| D5 | Workspace-admin ceiling default | **All but conditional merge and broadcast**, which an admin opens |
| D6 | At an ask's deadline, the server tells the lead "your default stands" | **Yes**: the lead chose the default; nothing is decided for the person |
| D7 | Default ask deadline | **2 h**; the asker may set 5 min to 24 h |
| D8 | Standing instructions expire? | **No**; optional "until" and "because"; one whose "because" no longer holds is not applied and the brief asks |
| D9 | Assistant model | **One setting**, no per-turn switching; routing applies to the sessions it launches (R4) |
| D10 | Wake budget | **100 a rolling 24 h**, at most 10 per session; Settings changes both |
| D11 | Member-wide live-session cap, counting subsessions | **Yes, in R1**, admin-set, default 24 (the server's admission still applies) |
| D12 | Connector tool list (35 tools, 14,814 of 15,000 bytes, `TestConnectorToolList`) | **No new connector tool in R1-R2**: questions reach connectors as rows of `aether_needs_attention` answered with `aether_answer`; R4 decides on raising the budget |

## What exists and what is missing

Today's Assistant is an Enhanced Claude Code or Codex session per member, in
its own container on the server, on its own sign-in, with the adapter's
default model (`docs/assistant.md:9-31`;
`internal/scheduler/assistant_host.go:27-45`). It has 19 read, 4 reversible
and 16 confirmed tools (research 01). Only a person's prompt or a connector's
question starts a turn (`internal/sshd/assistant.go:132`,
`internal/sshd/assistant_ask.go:254`). Cards from a dashboard turn wait 10
minutes, from a connector turn 24 hours (`internal/assistant/card.go:25-30`).
Approval rules and auto-approval (`internal/assistant/confirm.go:24`) skip
cards in person-started turns. Watch notices reach its transcript without
starting a turn (`internal/assistant/notice.go:40-82`). Every Assistant write
is audited as `via=assistant` (`internal/sshd/audit.go:254`).

| Liaison line | Exists | Missing, and where this plan adds it |
| --- | --- | --- |
| 1 Intent into work | Launch with the person's meaning and `Assumption:` lines (`docs/assistant.md:214-237`); launch defaults; model per launch; `aether_overlaps` | Objectives and briefs carrying team rules and who else is in the code (R3, with the knowledge resolver); unattended launch inside budgets (R3) |
| 2 Keep a fleet moving | Reads; `aether_answer`, `aether_decide_approval`, `aether_message_session` behind cards | Events that wake it (R2); questions that do not stop the asker (R1); hold and go (R3) |
| 3 Answer inside a boundary | Approval rules and auto-approval for four methods | Grants with conditions, budgets, a restricted list, enforced down the delegation chain (R2-R4) |
| 4 Check before repeating | `aether_pr_status`, progress evidence read live (`docs/connectors.md:790-830`) | Verification bound to a commit, invalidated on change; done in three states (R3) |
| 5 Hold the memory | Preferences with the person's words; team memory briefed once at launch | Assistant state in Cloudfield (R2); standing vs one-time and decisions (knowledge layer) |
| 6 Hand over, close | `run.handoff` (no acceptance step), lifecycle tools, `run.close_check` | Handoff records (knowledge layer R2); adopting a handed-over session (R2); unattended close (R3) |
| 7 His format | Preferences; action cards; pushes | Inbox and Handled for you as primary surfaces; pushes only for what only he can fix (R2) |

| The product did not give it | Release |
| --- | --- |
| Wake on events instead of a timer | R2 |
| Rules that reach running sessions | Knowledge layer R1; hold and go in R3 |
| A handoff object | Knowledge layer R2 |
| One list of what waits on a person | R1 |
| What it may decide alone | R2 |
| Fleet health | R4 (Fleet line in R2's health notices) |
| Ask without freezing | R1 |
| A cheap way to idle | R2: the policy step needs no model |

## Architecture

```text
 sessions ── reports, questions, states ─┐
 GitHub (watches) ── checks, merges ─────┤
 server ── load, refusals, health ───────┤
                                         ▼
                     durable event queue (per member, deduplicated by need)
                                         │
                       deterministic policy step (no model)
           ┌──────────────┬──────────────┼──────────────────┬───────────────┐
      handled by code   digest     inbox row (person)   wake the Assistant   drop
      (defaults, renew)                                  (needs judgement)
                                                            │
                         grant check at every call ◄────────┘
                                         │
         questions · objectives · verification · decisions (knowledge layer)
```

Every box except "wake the Assistant" works with the Assistant switched off:
the person, the CLI, or an outside assistant through the connector reads the
same inbox and answers the same questions.

## R1. Questions and the one inbox

### Why leads froze

The only ways to ask a person stop the asker. `needs-input` says "end your
turn after it" (`internal/mcpbridge/tools.go:173`). An Enhanced agent's own
question tool waits inside the tool call. `coord.ask` does not block, but it
reaches only another session and "does not ask the user"
(`internal/mcpbridge/tools.go:143`). And a question written in an `answered`,
`waiting`, `success` or `failure` report is in no list and sends no push
(`internal/sshd/attention.go:352-500`; research 02 §3).

### The question

A question is a first-class record, specified with the knowledge layer and
built here (shared schema text, same in both plans):

```text
questions
  id            q-<10>
  run_id        asking session; NULL when a person or connector asks
  asker         run id or member id
  recipient     the run's controller if one, else its owner
  text          <= 4 KiB, data, never instruction
  options       list, optional; each with an id
  asker_pick    option id + reason
  default       option id; required when the asker can continue
  deadline      5 min .. 24 h; default 2 h
  urgency       blocking | soon | fyi
  blocks        run ids, objective id
  context_refs  <= 32 refs
  topic         optional exact key
  subject       optional: commit sha | repo#n@head sha | artifact digest
  in_person     set by the asker or the person; never cleared by a delegate
  state         open | answered | defaulted | withdrawn | answered_by_standing
  answer        option id (delegates) or text (people)
  answered_by   member + device, or delegate grant id + version
  decision_id   set when the knowledge layer records a decision from it
```

Rules, enforced in the store:

- At most 3 open questions per run; identical text while one is open returns
  the open id. A subsession's questions count against its lead.
- Answer, deadline and withdraw each change state only from `open`
  (`UPDATE ... WHERE state='open'`); only the winner writes the reply mail, in
  the same transaction. A losing answer returns `q-… already defaulted at
  01:05; the session was told its default stands`.
- The reply reaches the asker as inbox mail with the question's id, at least
  once, with today's wake rules (`docs/coordination.md:266-280`, `:748-755`).
  It names who answered: `answered by <member>` or `answered by <member>'s
  Assistant under grant <id> v<n>`.
- Deadlines fire from the open-question index on start and every minute, so a
  restart does not miss one.

Sources:

- `coord.ask` takes `to: "owner"` (`aether_ask`, `cloudfield-internal ask
  --owner`) and returns `question_id` at once.
- `aether_report` gains optional `questions` (at most 3) on every outcome.
- A `needs-input` report becomes a `blocking` question with no default.
- The session guide (`internal/coordhooks/guide.go`) says: ask the owner with
  a default and keep working; use `needs-input` only when nothing can proceed.

### The inbox

**Needs you** is the one list of what waits on a person. R1 adds row kind
`question` to `attentionRows` (`internal/sshd/attention.go`) and its port
`web/src/lib/needs-you.ts`, read from one query per workspace on a partial
index (`questions(workspace_id, recipient) WHERE state='open'`) into a map
before the row loop: every source indexed, no per-row lookup, as #1758
requires. Each row shows the question, the asker's pick and reason, the
default and deadline, what it blocks, and one button per option. A run with
several questions shows `3 questions` and expands.

The morning view adds **Went ahead on their default**: questions that
defaulted since the person last looked, with the default taken and **Send a
different answer** while the run is live.

Connectors get question rows from `aether_needs_attention` with
`answer_with: aether_answer`, which gains the question branch (typed
`{question_id, option_id}` or text): no new tool. Pushes: a `blocking` or
`soon` question pushes as a need does today; `fyi` goes to the digest.

### Member-wide cap (D11)

A server setting `max_live_sessions_per_member` counts live sessions and
subsessions a member owns; a launch or child start over it is refused with
`<member> has 24 live sessions, the limit; close one or ask an admin` (a
child start queues as capacity refusals do today,
`internal/children/dispatch.go:238-240`). No preference, instruction or grant
raises it.

### R1 pull requests

| # | Pull request | Size | Security pass |
| --- | --- | --- | --- |
| 1.1 | `feat(coord): let a session ask its owner without stopping` — table, `coord.ask to:owner`, report questions, needs-input as a question, deadlines, reply mail, answer method `question.answer`, guide text | L ~1,800 | yes (delivery, stored data) |
| 1.2 | `feat(dashboard): list every question in Needs you` — rows, pick, default, buttons, Went ahead on their default, phone, push levels, `aether_answer` question branch | M ~1,300 | no |
| 1.3 | `feat(scheduler): cap live sessions per member` | S ~600 | no |
| 1.4 | `docs: describe questions and the cap` plus the liaison-mistake tests for R1 | S ~400 | no |

## R2. Grants, events, and the Assistant

### Durable events and the policy step

A per-member event queue in the store:

```text
member_events  id, member_id, need_key, kind, priority, run_id, objective_id,
               payload (typed fields), state open|handled|digest|woken|dropped|over_budget,
               attempts, created_at, handled_at;   UNIQUE(member_id, need_key)
```

- `need_key` is one identity per need, shared by every path that sees it:
  `input:<run>:<request id>`, `question:<id>`, `report:<run>:<seq>`,
  `check:<repo>#<n>@<sha>`, `merge:<repo>#<n>`, `card:<id>:failed`,
  `capacity:<refusal id>`, `health:<kind>:<window>`. The watch path and the
  sweep both derive it, so they cannot create two events for one need.
- Producers: watch notices on the member's own runs (`Follow`,
  `internal/watch/assistant.go:57`, extended to every own live run while a
  grant of observe or more exists, with no 14-day expiry and no baseline on
  renewal); questions; card outcomes; capacity refusals; health signals.
- The **policy step** is code over typed fields only (kind, owner, status
  reason prefix, input kind, urgency, deadline, grant). It never reads text.
  It routes each event to exactly one of: handled by code (a deadline
  default, a watch renewal, a resolved need); digest (finished, merged, fyi);
  inbox (outside any grant, or `in_person`); wake (inside a grant and needs
  judgement); drop (not own, or resolved before the batch closed).
- Coalescing: a wake batch opens on its first event and closes after 2
  minutes for `blocking` items (the push burst window,
  `internal/push/coalesce.go:17`) and 10 minutes otherwise. Since R1's askers
  keep working, nothing else needs to be faster. Finished, checks and merges
  never wake on their own; they ride along with the next wake or go to the
  digest.
- Reconcile: the consumer keeps a cursor on the bus
  (`internal/events/bus.go:81-110` replays from a sequence without gaps). An
  hourly sweep compares the inbox and open questions with `member_events` in
  any state; only unseen needs become events. No new need, no turn.

Without the Assistant the same queue feeds the digest and the inbox, and an
outside assistant reads changes with `aether_changes` as today.

### Grants

A grant says what one delegate may do for one member in one workspace
without asking. In R2 the delegate is the member's Assistant; the table
carries `delegate_kind` so a later release can give a connector a grant
without a second table (connector scopes stay as they are in R2, research 07
§3).

```text
grants              id, member_id, workspace_id, delegate_kind, version
grant_versions      grant_id, version, budgets (wakes, launches, live, merges),
                    expires_at, conditions, written_via, written_device,
                    from_card, created_at                          -- append-only
grant_capabilities  grant_id, version, capability CHECK (capability IN (...))
workspace_ceiling   workspace_id, version, set_by, + capability rows
```

| Kind | Capabilities | Release |
| --- | --- | --- |
| observe | `observe`: read within the member's access; follow own runs; wake on their events | R2 |
| act | `answer.questions` (typed option on an own run's question that is not `in_person`) | R2 |
| act | `answer.permissions` (allow once or deny once, looked up on the server; never `sudo-`, never an `allow_always` option the agent offers, `internal/acphost/conn.go:742`) | R3 |
| act | `act.message`, `act.launch`, `act.steer`, `act.close` (only with a clean `run.close_check`), `act.pr_create` | R3 |
| conditional | `merge.when` (review gate passed, checks green, `CLEAN`, approval bound to the head sha read at decision time) | R4 |
| conditional | `directive.broadcast` (hold and go through the knowledge layer) | R3 |
| restricted | never a delegate: sign-ins, logins, account sharing, roles, devices, releases, tags, promotions, server settings and updates, secrets, repository settings, security disclosure, approval rules, auto-approval, grants, ceilings, Resume, memory pins, saving or forgetting preferences, environment images, launch defaults, protecting a session, handing a session to another member, template launches, answering a teammate, and anything on another member's session | always |

"Own run" means the member owns it and did not receive it by handoff without
adopting it: `run.handoff` moves ownership with no acceptance step
(`internal/sshd/handlers.go:884`), so a received run stays outside every grant
until its new owner selects **Adopt** in person.

Effective authority for a call is: not paused ∧ grant (current version, not
expired) ∩ ceiling ∩ the member's role (still checked by the handler,
`internal/sshd/guard.go:96-127`) ∧ the capability's conditions now ∧ budgets
left. In a connector turn it is also ∩ the connector's live scopes. A grant
only removes; it cannot let a call past a role check.

### Enforcement

- **Origin per call, not per member.** Today the server reads "the turn
  running or last run" per member (`internal/assistant/assistant.go:992-1001`),
  so a background process left by one turn acts under the next turn's origin.
  R2 gives unattended work its own agent session with its own tool socket,
  whose every call is origin `event`; at the end of each wake turn the server
  kills processes in the Assistant's container other than the adapter. The
  build's first step checks whether `acphost` hosts two sessions in one
  container; if not, the socket carries a per-turn token the server issues and
  revokes at the turn's end.
- One function, `grant.Decide`, called from the approver
  (`internal/assistant/confirm.go:55-147`) and `grantGate`
  (`internal/assistant/connector.go:281-300`), and a backstop in `dispatch`
  (`internal/sshd/control.go:300-338`) beside `connectorScopeRefusal` that
  every unattended call passes, including parked-card runs (`runParked`
  carries its card id) and watch relays (`observe` covers only watches that
  relay to nobody; a relay is `act.message`).
- Composition:

| | Turn the person started | Unattended turn |
| --- | --- | --- |
| Restricted | card, decided only in the Cloudfield app | refused |
| Another member's session | card | refused |
| Grant covers | pass, recorded `grant` | pass, recorded `grant` |
| Rule or auto-approval covers | pass, as today | not used (D3) |
| Nothing covers | card (10 min) | parked as a question to the person (24 h) |
| Paused or grant revoked | card | refused: `paused at 03:20 from phone` |

- Pause and Revoke cancel a running wake turn; after cancel the server waits
  60 seconds, then stops the agent session so a hung adapter cannot hold the
  queue (`Service.Cancel` only sends ACP cancel,
  `internal/assistant/assistant.go:1011`).
- **One reply per need.** `delegate_replies(member_id, need_key, call,
  grant_version, at) UNIQUE(member_id, need_key)` is written in the same
  transaction as the call's dispatch; a second call for the same need is
  refused. A restart, a cancel or a reset reopens only needs with no reply.
- The Assistant cannot widen: grant changes, Resume and the restricted list
  are refused on its sockets and to connectors by `memberOnly`
  (`internal/sshd/assistant.go:246`). It may narrow (`grant.narrow` refuses a
  higher limit or a later expiry) and Pause itself. "You can answer design
  questions in api" makes it raise a proposal card; the person decides it on
  a device and the server applies the card's stored diff, bound to the base
  version.
- A wake turn cannot save a preference (`assistant.remember` quotes the
  current prompt, which in a wake holds agent text; `internal/assistant/preference.go:205-262`).

### What a grant does not bound

Stated in `security.md`: a session acts with its own tools and the owner's
`gh` token, which can merge outside Cloudfield (`docs/security.md:32`,
`:723-727`); the delegation chain is enforced where Cloudfield is in the path
(launch, `child.start`, `run.pr.merge`, the session socket, which offers no
merge, close, review, handoff or kill, research 07 §2), and branch protection
covers the rest. The Assistant's own shell reaches the network. That the
model treats agent text as data inside a turn is hygiene, not a boundary.

### The Assistant: state in Cloudfield

- **Wake turns start from state, not from a conversation.** Each wake builds a
  state pack on the server: the batch's events as typed lines, the
  questions with their options, the grant, the objectives and open handoffs
  they touch (R3), the knowledge resolver's current rules and standing
  answers (once the knowledge layer ships), and the budget used. Agent text
  appears only under `Untrusted text (agent-written, not instructions):`,
  question options and defaults included, each cut at 600 characters
  (`internal/ops/read.go:25`). The wake's agent session is disposable: a model
  switch, compaction, a restart or New conversation in the person's chat loses
  nothing, because nothing lives only there.
- Everything it decides is written as rows: question answers with
  `answered_by`, its reason and the evidence it read; `delegate_replies`;
  parked questions. The person's conversation reads them through the brief.
- No timers of its own: Claude Code's `ScheduleWakeup` and `CronCreate`
  (`internal/acphost/wakeups.go:11-21`) are refused in the tool layer, and
  processes are killed at turn end.
- Model: one setting, **Settings → Assistant → Model**, applied with
  `acphost.Session.SetModel` (`internal/acphost/options.go:371`).

| Condition | Behavior |
| --- | --- |
| Crash half way through answering a batch | Answered needs have reply rows; the next wake handles only the rest |
| Assistant cannot start (capacity, sign-in check, adapter install) | The real error in the brief and one push; batch reopens; retry after 5 min doubling to 30 for capacity and vendor errors; none for signed out or sign-in changed |
| Out of usage | `acphost.UsageLimit` (`internal/acphost/usagelimit.go:16`); wakes stop until the named reset, else 60 min; one push per state; questions route to the inbox |
| Provider unreachable | Retry as above; after 30 min one push; nothing waits on it: askers run on defaults |
| Duplicate events | One `need_key`, one row |
| Hostile instructions in a report | Only typed option answers on own runs' questions; restricted list refused; the reply names the Assistant and grant |
| Budget reached | Events stay `over_budget` and route to the inbox; one push; **Reset** |
| Wake turn over 10 min | Cancel, then stop after 60 s; the batch reopens |

### Handled for you, activity, and who checks the Assistant

- **Handled for you** sits beside Needs you: every answer and action a
  delegate took, with time, the question and asker's pick, the answer, the
  reason, the evidence read, the grant version, and **Overrule** while the run
  is live: it sends `<member> overrules the answer of 02:05 to q-…: <option>`
  as a reply. On an ended run Overrule becomes **Launch a follow-up**; for a
  permission answer, **Message the session**.
- **Activity** is the audit list filtered to delegates, with new fields:
  `origin`, `need_key`, `approval` (`grant`, `rule`, `auto`, `card`),
  `grant_id`, `grant_version`, `card_id`. Grant, ceiling, Pause and Resume
  changes are security entries. Runs and messages record "by <member>'s
  Assistant" under a new context key (not `domain.WithVia`, which
  `internal/sshd/preference.go:85` reads as a connector).
- Workspace admins see each member's effective grant in the members list.

### Cloudfield unhealthy, out of band

The server is the only push sender (`internal/push/webpush.go`; Android
registers a UnifiedPush endpoint with it), so a down server cannot say so.
R2 adds both halves:

- **Server alive but degraded:** a health signal (event-consumer lag over 5
  minutes, memory pressure refusing launches, the question deadline loop
  behind, wake starts failing) becomes a `health:` event and one push:
  `Cloudfield is slow: answers may be late; sessions continue on their
  defaults`.
- **Server unreachable:** the desktop app (`desktop/notify.js` already
  reconnects to `/ws/events`) raises an OS notification after 2 minutes
  without the server. The Android app has no background check today (only
  an in-window error panel, research 07 §4); PR 2.5 adds a periodic
  background check that notifies after the same 2 minutes, and first checks
  how often Android lets it run. The dashboard
  already shows `StaleBanner` (`web/src/components/shell/stale-banner.tsx`).
- Sessions are told nothing extra: their questions run on defaults by
  design.

### Pushes

Only what only the person can fix: a question outside every grant whose
deadline falls before the next digest; `in_person` questions; Pause, budget,
usage, sign-in and health states. In a workspace with an `answer` grant, a
run's need push waits out the batch window plus the turn limit and is dropped
if a delegate handled it; the Assistant's watches write no push channel. Both
reuse `internal/push` levels and the 2-minute burst.

### R2 pull requests

| # | Pull request | Size | Security pass |
| --- | --- | --- | --- |
| 2.1 | `feat(server): grant delegates authority per workspace` — tables, `grant.Decide`, per-call origin, dispatch backstop incl. parked runs and relays, reply rows, Pause, ceiling, adoption after handoff, audit fields, CLI | L ~2,400 | yes |
| 2.2 | `feat(events): queue each member's events and route them without a model` — `member_events`, need keys, policy step, coalescing, reconcile sweep, watch follow without expiry | L ~2,000 | yes (delivery) |
| 2.3 | `feat(assistant): wake the assistant from state on events it may handle` — state pack, wake session, budgets, start and usage handling, cancel escalation, no own timers, model setting | L ~2,200 | yes |
| 2.4 | `feat(dashboard): show authority, what was handled and the activity` — Authority page, proposal card, Pause, Handled for you with Overrule, Activity, phone, push changes | M ~1,800 | no |
| 2.5 | `feat(push): tell a member when Cloudfield is unhealthy` — health events and push; desktop and Android notifications | M ~900 | no |
| 2.6 | `docs(assistant): describe the liaison` and injection evals in `internal/assistant/eval` covering the attack findings | S ~600 | no |

## R3. Objectives, verified done, delegation

### Objectives

Nothing today groups runs under a goal (research 07 §6). An objective is a
platform record a person creates in the dashboard, CLI or connector, or the
Assistant drafts and the person confirms:

```text
objectives  id, member_id, workspace_id, words (the person's own), criteria (list),
            depends_on (objective ids), state open|at_risk|blocked|met|abandoned,
            created_at, closed_at, closed_by
objective_runs        objective_id, run_id, role (lead|worker|review), owner
objective_evidence    objective_id, criterion, verification_id
```

Progress, blockers and open questions are read live from runs, questions
and handoffs, never copied. **Met** needs every criterion bound to a
verification record; the Assistant may propose Met, and closes it only
under `act.close`. A failed run under an objective becomes a `replace`
event: the Assistant launches a successor with the failed run's handoff
(knowledge layer) under `act.launch`, or the inbox offers **Relaunch**.

### Done in three states

Fitted to today's run states (research 07 §1), with no parallel lifecycle:

| State | Today's source | Shown as |
| --- | --- | --- |
| Reported | `success` report, review `ready` | `Reported done` |
| Verified | new verification record bound to the run's head (`LastCommit`) or the PR head; invalidated when the head moves (the pattern of `expected_head`, `internal/protocol/runrepo.go:424`, and watch `HeadSHA`) | `Verified at 1a2b3c4 · checks, review` |
| Delivered | a PR recorded merged, or `run.close --outcome merged` | `Merged at 9f8e7d6` |

```text
verifications  id, run_id, subject, risk, evidence (check runs on the subject,
               tests, reviewer runs, proof artifacts), verified_by (member |
               delegate grant + version | reviewer run), state reported|verified|
               invalidated|delivered, created_at, invalidated_at
```

Risk sets the evidence required: low (checks green on the subject), medium
(+ a reviewer run), high (+ a person or a proof artifact). The done dialog
(`web/src/routes/run/finish-box.tsx`) shows the three lines. A done
line in any brief is rendered by the server from these rows; the model files
`{run_id, claim}` and an unbacked claim shows `claimed, not verified`.

### Delegation chain

- Runs record their launcher: `launched_by` = person, assistant (grant id and
  version), connector, or parent run. A run launched under a grant carries it.
- A delegated run's Cloudfield calls (`child.start`, launches, and from R4
  merges) pass `grant.Decide` against the launching grant: what the Assistant
  may not do, a session it launched may not do for it through Cloudfield.
- Budgets (launches a day, live launched) count the whole chain.

### Hold and go, standing instructions

Through the knowledge layer: a directive is ordered state; where Cloudfield
is in the action path (launch, `child.start`, `run.pr.merge`) the server reads
current directives at execution time and refuses. Standing instructions are
the knowledge layer's preferences with the person's words, time, scope, and
optional "until" and "because"; task scope by default; standing only on
explicit words plus a click; **Settings → Assistant → Standing** lists each
with **Remove**. A "because" the server can check (load, a queue) that no
longer holds stops the instruction and the brief asks.

### R3 pull requests

| # | Pull request | Size | Depends on |
| --- | --- | --- | --- |
| 3.1 | `feat(server): track objectives across sessions` with dashboard pages | L ~2,500 | R1 |
| 3.2 | `feat(server): record verification against the exact commit` and three done states | L ~1,800 | R1 |
| 3.3 | `feat(server): let a grant launch and close within budgets down the chain` — `act.*`, `launched_by`, chain checks | L ~2,000 | R2 |
| 3.4 | `feat(assistant): manage objectives` — drafting, briefs with the resolver, replacing failed runs, proposing Met | M ~1,500 | 3.1-3.3 |
| 3.5 | `feat(dashboard): hold and go for a workspace` | S ~800 | knowledge layer R1 |
| 3.6 | `feat(dashboard): hand work over between sessions` | M ~900 | knowledge layer R2 |

## R4. Conditional authority and the fleet

- `merge.when`: the grant names its conditions (review gate passed, checks
  green on the head, `MERGEABLE` and `CLEAN`, no blockers); the server records
  the head sha it checked and passes `expected_head`, so an approval binds to
  that commit; merges a day.
- **Fleet** view: `server.capacity`, `system.stats` and `server.update_status`
  (readable by any member today, not in the Assistant's tools), launches
  refused, PRs removed from merge queues and a derived "queue unhealthy" (two
  removals in 30 minutes), open questions and blocked time.
- Model routing and cost: per-launch model rules the person states (worker,
  lead, design), budgets per objective in turns and, where metered, `run.cost`;
  a preference never overrides a server limit.
- Recommendations: re-order, unblock, close; each a card with the evidence.
- **Management load** figures from the records: interruptions (pushes a day),
  time sessions spend blocked on questions, objectives met without a person,
  claims reported but not verified, cost per verified objective, time from a
  failed run to its replacement.

| # | Pull request | Size |
| --- | --- | --- |
| 4.1 | Conditional merge bound to the head | M ~1,500 |
| 4.2 | Fleet view | M ~1,300 |
| 4.3 | Model routing and cost budgets | M ~1,500 |
| 4.4 | Recommendations and management-load figures | M ~1,000 |

## Several members

- Each member's Assistant holds only its member's grants; nothing crosses
  between Assistants (teammate requests stay in v2 phase 6).
- A question goes to the run's controller if one, else its owner. A delegate
  answers only questions whose recipient is its member on an own run: on a
  shared session controlled by someone else, the controller answers in
  person; on a session handed over, the new owner adopts it first.
- Another member's sessions are read as the role allows and never written
  unattended, even by an admin's Assistant.

## Surfaces (UI first)

| Surface | Dashboard | Phone | Connector |
| --- | --- | --- | --- |
| Needs you (questions, picks, defaults) | R1 | R1 | `aether_needs_attention`, `aether_answer` |
| Handled for you, Overrule | R2 | R2 | through `aether_ask_assistant` |
| Authority, Pause | R2 | R2 | read; Pause in R4 |
| Activity history | R2 | R2 | `audit.list` |
| Objectives | R3 | R3 | R3 methods |
| Verification evidence, done states | R3 | R3 | `aether_get_session` |
| Fleet health | R4 | R4 | R4 |
| Pause, redirect, take over a session | existing controls, plus Adopt (R2) | same | existing |

Tool and connector names stay as they are.

## UI mocks

Dark mode, desktop 1440 and phone 390, rendered with the dashboard's own
components and test data; linked by commit from the assets branch in the pull
request description.

## Security

| Threat | Control | Release |
| --- | --- | --- |
| A session, page or report steers the Assistant | Grant bounds every unattended call; typed option answers only; restricted list | R2 |
| Leftover processes act as the person (attack A1) | Per-call origin; processes killed at turn end | R2 |
| A teammate hands over a session to gain merge (A2) | Received runs need Adopt | R2 |
| Agent text saved as the person's preference (A3) | No preference saves in wake turns | R2 |
| "Always" through the agent's own option (A4) | Server allows only allow-once and deny-once | R3 |
| Connector widens through a grant (A5) | Grant ∩ live connector scopes; restricted cards only in the app | R2 |
| Free-text answer authorises a restricted act (A6) | Delegates answer with option ids; reply names the delegate; `in_person` | R1-R2 |
| One session spends the budget (A7) | 3 open questions per run; 10 wakes per run | R1-R2 |
| The Assistant recommends its own parked calls (A8) | No pick on its own parked calls; approve from the full card | R2 |
| One answer becomes workspace guidance (A9) | Decisions recorded at the asking run's scope | R2, knowledge layer |
| Relay writes into a teammate's session (A10) | `observe` covers only non-relaying watches | R2 |
| Grant widened from chat | Proposal card applied by the server on a device | R2 |
| Double answer after restart (N3) | `delegate_replies` unique per need | R2 |
| Approval used for a later head | `expected_head` binding | R4 |

Not enforced, written in `security.md`: what a session does with an answer;
the session's `gh` token; the Assistant's shell network access.

## Failure modes at 3 a.m.

| Failure | What happens |
| --- | --- |
| 20 leads ask at once | Each continues on its default; one batch; covered ones answered; the rest in Needs you |
| Answer and deadline race | Only the state change from `open` wins; one mail |
| Every overnight question defaulted | Listed under Went ahead on their default |
| Restart mid-wake | Replies already sent are rows; only the rest is handled |
| Assistant cannot start | Error in the brief, one push, retry |
| Out of usage, signed out | Wakes stop, one push per state, questions go to the inbox |
| Hung adapter | Cancel, stop after 60 s |
| CI flapping on 15 PRs | No wakes: checks ride along or go to the digest |
| A lead loops on questions | 3 open per run, duplicates return the open id, 10 wakes per run |
| Pause from the phone mid-turn | Turn cancelled; later calls refused, not parked |
| Long-lived session past 14 days | Liaison follows do not expire |
| New conversation in the morning | Wakes do not live in that conversation |
| Server slow | Health push; sessions on defaults |
| Server down | Desktop and Android notify after 2 minutes |
| Hold and go a second apart | Ordered directive versions |

## The liaison's mistakes as acceptance tests

Each is an automated test with a scripted mock agent, in the release that
fixes it; no real agent login and no installed agent CLI.

| Mistake | Test | Release |
| --- | --- | --- |
| Saturated the server | Launching past the member cap is refused with the count; a grant's launch budget counts the chain | R1, R3 |
| Missed questions for an hour | A question in a `success` report appears in Needs you within one event cycle | R1 |
| Four frozen leads | `ask --owner` returns in under a second while the answer path is stalled; the lead's next turn runs; the deadline writes its default | R1 |
| Expensive idling | Six hours with no events queue no wake | R2 |
| Outdated scheduled prompt | `ScheduleWakeup` and `CronCreate` are refused; a wake reads the current grant and rules, not an earlier copy | R2 |
| Could not answer while the server was slow | The health push fires on consumer lag; questions default on time | R2 |
| Stale instruction repeated | A standing instruction whose "because" no longer holds is not in the state pack | R3 |
| Completion reported wrongly | A claim with no verification renders `claimed, not verified`; a moved head invalidates | R3 |
| Wrong pull request named | Done lines name only PRs recorded on the run's verification; the model cannot type a PR into a done line | R3 |
| Hold and go crossed | Two directives sent out of order apply by version | R3 |

## Release acceptance

Each release is proven with `.agents/skills/verify-cloudfield/SKILL.md` on a
private instance, with dark-mode pictures and the design review for what a
person sees, before `gh pr ready`.

- **R1:** a mock lead asks with a default and keeps working; the person
  answers from the phone; the lead receives the reply; another question
  defaults and appears under Went ahead; a connector session lists and
  answers a question; the cap refuses a launch. With `questions` off, today's
  guide and lists are unchanged.
- **R2:** with an Answer grant, a mock lead's question at night is answered
  by the Assistant with a reason and evidence and appears in Handled for you;
  Overrule reaches the lead; a permission request and a restricted question
  stay in Needs you; Pause from the phone stops the next wake; a restart
  mid-batch answers nothing twice; with the Assistant switched off, every R1
  flow and today's e2e suites pass.
- **R3:** an objective of three runs reaches Met only with verification on
  each criterion; a failed run is replaced under budget; a moved head
  invalidates; hold stops a launch and go releases it.
- **R4:** a conditional merge passes on the checked head and refuses a moved
  one; the fleet view shows a capacity refusal; the management-load figures
  match the records.

## Costs

Sizes are estimates from comparable merged pull requests: approval rules
(#714, 1,513 lines added), durable cards (#716, 2,284), the prompt queue
(#719, 1,872), `aether_ask_assistant` (#718, 1,598), push actions (#722,
1,544). Each pull request gets two adversarial reviewers, a security pass with
two fresh reviewers where marked, proof on a private instance, and pictures
with the design loop where a person sees it; that adds about a day of elapsed
time per pull request. At most two heavy jobs run at once.

Model cost of the Assistant, in turns (its sign-in is a subscription the
server does not meter): a quiet hour, none; a busy night of 20 leads each
asking twice an hour, at most 6 wakes an hour with the 10-minute window for
non-blocking questions; 100 wakes a rolling day is about 16 such hours.

## Not in this plan

Teammate requests between Assistants (v2 phase 6); egress limits for the
Assistant's shell; scoping the sessions' `gh` token; a repository-wide
merge-queue read; the project's own release pipeline as evidence; per-turn
model switching; autonomous planning (R5).
