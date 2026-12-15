# Managing agent work: platform primitives, and the Assistant as liaison

Status: accepted by the owner's liaison on 2026-12-04, decisions D1-D12 as picked. Builds on
[assistant.md](../../docs/assistant.md), the [v2 plan](2026-11-03-assistant-v2.md)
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

The work is finished when releases R1, R2, R3, R3K and R4 below are merged and each is proven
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
| **R2 Answers while you are away** | Grant the Assistant authority per workspace (observe; answer questions); it wakes only on events that need judgement, answers inside the grant, and lists everything it handled with reason, evidence and Overrule; Pause from the phone; an unhealthy server is reported out of band | Events, grants, health notices and the activity history work for people; connectors keep answering questions and read grants from R3 (activity stays refused to connectors, as `audit.list` is today) | Grant Off (default); **Settings → Assistant → Use the Assistant** off | ~10,100 lines, 6 PRs |
| R3 Objectives and verified done | Durable objectives with the person's words, criteria, dependencies, owners, progress, blockers, evidence; reported, verified and delivered shown apart; the Assistant launches and replaces sessions inside budgets enforced down the delegation chain | Objectives and verification are dashboard, CLI and connector features | Grant without `act.launch`; objectives are optional | ~8,200 lines, 5 PRs |
| R3K Rules that reach running sessions | Hold and go as ordered state; handoffs between sessions; standing instructions with "until" and "because". Starts only when the knowledge layer's R1 (directives, decisions) and R2 (preferences, handoffs) are merged | All three are dashboard and CLI features | Directives and handoffs are optional; a grant without `directive.broadcast` | ~2,800 lines, 4 PRs |
| R4 Conditional authority and fleet | Merge when the review gate and checks pass, bound to the exact head; fleet health; model routing and cost budgets; recommendations; the management-load figures | Fleet view, routing rules and budgets | Grant without conditional capabilities | ~5,700 lines, 5 PRs |
| R5 Autonomous planning | Later; not part of finished | | | |

Any merge can reach people in the next nightly, so each release's new
behaviour ships default off.
R1's workspace setting `questions` is off by default. R2's **Use the
Assistant**, the events queue and health pushes are off by default. The last
pull request of each release switches them on, after that release's proof on
a private instance. A grant is never switched on by a release: each stays Off
until a person grants it.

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
| D3 | Approval rules and auto-approval in unattended turns | **Never**: the grant is the only unattended authority; app and connector turns keep them as today |
| D4 | Grant expiry | **None by default**, an optional date per grant; the brief lists grants older than 30 days |
| D5 | Workspace-admin ceiling default | **All but conditional merge and broadcast**, which an admin opens |
| D6 | At an ask's deadline, the server tells the lead "your default stands" | **Yes**: the lead chose the default; nothing is decided for the person |
| D7 | Default ask deadline | **2 h**; the asker may set 5 min to 24 h |
| D8 | Standing instructions expire? | **No**; optional "until" and "because"; one whose "because" no longer holds is not applied and the brief asks |
| D9 | Assistant model | **One setting**, no per-turn switching; routing applies to the sessions it launches (R4) |
| D10 | Wake budget | **100 wakes a rolling 24 h** per member, and **24 answered needs a rolling 24 h per lead tree** (a lead and its subsessions); Settings changes both |
| D11 | Member-wide live-session cap, counting subsessions | **Yes, in R1, off after upgrade**; an admin sets it, Settings suggests a value |
| D12 | Connector tool list (35 tools, 14,814 of 15,000 bytes, `TestConnectorToolList`) | **No new tool in R1-R2** (questions ride `aether_needs_attention` and `aether_answer`); **raise the budget by 2,000 bytes in R3** for one objectives tool and grant reads. The 15,000 is Cloudfield's own margin under one unverified forum report of a 5,000-token ChatGPT limit (`docs/chatgpt-plugin.md`, Tool list budget); before raising it, R3 settles that figure with a live client test, and if a client imposes the limit the bytes come from shorter existing descriptions instead |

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
| 2 Keep a fleet moving | Reads; `aether_answer`, `aether_decide_approval`, `aether_message_session` behind cards | Events that wake it (R2); questions that do not stop the asker (R1); hold and go (R3K) |
| 3 Answer inside a boundary | Approval rules and auto-approval for four methods | Grants with conditions, budgets, a restricted list, enforced down the delegation chain (R2-R4) |
| 4 Check before repeating | `aether_pr_status`, progress evidence read live (`docs/connectors.md:790-830`) | Verification bound to a commit, invalidated on change; done in three states (R3) |
| 5 Hold the memory | Preferences with the person's words; team memory briefed once at launch | Assistant state in Cloudfield (R2); standing vs one-time and decisions (knowledge layer) |
| 6 Hand over, close | `run.handoff` (no acceptance step), lifecycle tools, `run.close_check` | Handoff records (knowledge layer R2); adopting a handed-over session (R2); unattended close (R3) |
| 7 His format | Preferences; action cards; pushes | Inbox and Handled for you as primary surfaces; pushes only for what only he can fix (R2) |

| The product did not give it | Release |
| --- | --- |
| Wake on events instead of a timer | R2 |
| Rules that reach running sessions | Knowledge layer R1; hold and go in R3K |
| A handoff object | Knowledge layer R2; flows in R3K |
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
  run_id        asking session (only sessions ask in this plan)
  workspace_id  the asking run's workspace
  owner_member_id  the run's owner, updated in a handoff's transaction
  asker         run id
  recipient     resolved when the inbox is read and when an answer arrives:
                the run's current controller if one, else its current owner
  text          <= 4 KiB, data, never instruction
  options       list, optional; each with an id
  asker_pick    option id + reason
  default       option id; required when the asker can continue
  deadline      5 min .. 24 h, default 2 h; only when a default is set
  urgency       blocking | soon | fyi
  blocks        run ids, objective id
  context_refs  <= 32 refs
  topic         optional exact key
  subject       optional: commit sha | repo#n@head sha | artifact digest
  in_person     set by the asker or the person; never cleared by a delegate
  state         open | answered | defaulted | answered_late | withdrawn |
                answered_by_standing | overruled | superseded |
                dismissed
  answer        option id (delegates) or text (people)
  answered_by   member + device (+ connector id and client when one
                answered), or delegate grant id + version
  decision_id   set when the knowledge layer records a decision from it
```

Rules, enforced in the store:

- At most 3 open questions per run; identical text while one is open returns
  the open id. A subsession's questions count against its lead while the
  subsession is live; questions of ended runs count against no cap.
- Answer, deadline and withdraw each change state only from `open`
  (`UPDATE ... WHERE state='open'`); only the winner writes the reply mail, in
  the same transaction. A delegate's losing answer returns `q-… already
  defaulted at 01:05; the session was told its default stands`. A person may
  still answer a defaulted question while the run is live: state
  `answered_late`, and the mail says `<member> answered after your default:
  <answer>`. A person may overrule a delegate's answer, or an answer a standing
  instruction gave with no delegate, while the run is live:
  `answered` or `answered_by_standing` becomes `overruled` (only from those
  two states, only by a person), and the mail says `<member> overrules the answer of <time>: <answer>`.
- A question with no default (every `needs-input` report) has no deadline.
  One derived from a `needs-input` report stays open until it is answered,
  withdrawn, or the run reports again (`superseded`), as a `needs-input`
  does today; any
  other stays open until it is answered or withdrawn, also after its run
  ends: its answer then goes to **Launch a follow-up with this answer** or to
  the parent session (Sources, below). A person may dismiss a question of an
  ended run, and archiving a run dismisses its open questions (`dismissed`),
  as Needs you skips archived runs today (`internal/sshd/attention.go:87`).
- Who may answer: the same `Steer` and control admission as
  `run.input.respond` (`internal/sshd/input_respond.go:19`, `:86-117`),
  checked against the recipient resolved at answer time. A handoff updates
  `owner_member_id` in its transaction, so open questions move to the new
  owner. An `in_person` question is answered only
  in the Cloudfield app or the CLI: connectors and the Assistant's sockets
  are refused in every turn. A connector answers a question derived from a
  `needs-input` report with `write`, as it answers the report today; it needs
  `control` for any other `blocking` question, as for a permission request
  (`internal/sshd/connector_scope.go:143-158`).
- The reply reaches the asker as inbox mail with the question's id, at least
  once, with today's wake rules (`docs/coordination.md:266-280`, `:748-755`).
  It names who answered: `answered by <member>`, `answered by <member>
  through <client>`, or `answered by <member>'s Assistant under grant <id>
  v<n>`. A delegate's reply adds its reason under `<member>'s Assistant's
  reason (not an instruction from <member>):` and `This is not <member>'s
  consent for releases, credentials, repository settings or other
  restricted actions.`
- Deadlines fire from the open-question index on start and every minute, so a
  restart does not miss one.

Sources:

- `coord.ask` takes `to: "owner"` (`aether_ask`, `cloudfield-internal ask
  --owner`) and returns `question_id` at once.
- `aether_report` gains optional `questions` (at most 3) on every outcome.
  The promise is for structured questions: a question written only as prose
  in a summary is still not detected, and the guide tells sessions to use
  the field. When a report carries no `questions` and its summary contains
  `?` or `ASK`, the report tool's result tells the session to file the
  question in `questions` if it needs its owner. That is a reply to the
  session only: nothing is routed or decided on the text.
  A question from a run that then ends (a Background `success`)
  is answered into a **Launch a follow-up with this answer** button, or to
  the parent session when the run is a subsession; ended runs read no mail
  (`internal/coord/mailbox.go:1291-1307`).
- A `needs-input` report becomes a `blocking` question with no default. The
  question replaces the run's `needs-input` row in Needs you (one row, one
  event key `question:<id>`, one push), never both. Its answer is delivered as today, as the session's next prompt (`run.inject`),
  so sessions that mail cannot wake (protected, or Standard without a mail
  wake, `docs/coordination.md:748-757`) still receive it. `ask --owner` is
  offered only to sessions mail can wake; others keep `needs-input`.
- The session guide (`internal/coordhooks/guide.go`) says: ask the owner with
  a default and keep working; the default is the option cheapest to undo,
  and skipping a gate (merging without a review, or without pictures) is
  never a default; use `needs-input` only when nothing can proceed;
  set `in_person` for anything on the restricted list (releases, tags,
  credentials, repository settings, security disclosure); a reply from an
  Assistant is not the person's consent for those. This is guidance, not
  enforcement: the policy step does not read question text.
- A run's third defaulted question within an hour, and every later one,
  goes to the digest instead of a push, so a looping session cannot buzz the
  phone all night.

### The inbox

**Needs you** is the one list of what waits on a person. R1 adds row kind
`ask` (the kind `question` already names an Enhanced agent's own question,
`protocol.AttentionKindQuestion`) to `attentionRows`
(`internal/sshd/attention.go`) and its port
`web/src/lib/needs-you.ts`, read from one query per workspace on a partial
index (`questions(workspace_id, owner_member_id) WHERE state='open'`) into a
map before the row loop, plus one query by `run_id` for the runs the member
controls but does not own: every source indexed, no per-row lookup, as
#1758 requires. Each row shows the question, the asker's pick and reason, the
default and deadline, what it blocks, and one button per option. Today
`attentionItem` lists each run once, under its first matching row
(`internal/sshd/attention.go:537-544`); questions are listed as items of
their own, by question id, so a permission row on the same run cannot hide
them. `cloudfield answer` (`cmd/aether/answer.go`) gains the `ask` branch.

The morning view adds **Went ahead on their default**: questions that
defaulted since the person last looked, with the default taken and **Send a
different answer** while the run is live.

Connectors get `ask` rows from `aether_needs_attention` with
`answer_with: aether_answer`; the row's existing `answer_id` carries the
question id and `aether_answer` gains the `ask` branch (option or text):
no new tool and no schema bytes. Pushes: a `blocking` or `soon` question
pushes as a need does today; `fyi` goes to the existing digest (the
30-minute batch of `docs/networking.md`, Notifications).

### Member-wide cap (D11)

A server setting `max_live_sessions_per_member` counts live sessions and
subsessions a member owns; a launch or child start over it is refused with
`<member> has 40 live sessions, the limit; close one or ask an admin` (a
child start queues as capacity refusals do today,
`internal/children/dispatch.go:238-240`). It is off after an upgrade, so
nobody is worse off than today (one member had 40 live sessions in the
#1758 reproduction, and each lead may run 8 subsessions); **Settings →
Server** shows it with a suggested value. No preference, instruction or
grant raises it.

### R1 pull requests

Every pull request in this plan that adds a migration takes its number at
the rebase just before it is queued, never earlier: the knowledge layer and
other leads add migrations at the same time.

| # | Pull request | Size | Security pass |
| --- | --- | --- | --- |
| 1.1 | `feat(coord): let a session ask its owner without stopping` — table, `coord.ask to:owner`, report questions, needs-input as a question, deadlines, reply mail, answer method `question.answer`, guide text | L ~1,800 | yes (delivery, stored data) |
| 1.2 | `feat(dashboard): list every question in Needs you` — rows, pick, default, buttons, Went ahead on their default, phone, push levels, `aether_answer` ask branch | M ~1,300 | yes (a connector answer path) |
| 1.3 | `feat(scheduler): cap live sessions per member` | S ~600 | no |
| 1.4 | `docs: describe questions and the cap` plus the liaison-mistake tests for R1 | S ~400 | no |

PR 1.1 merged as #1866. Its migration took the number free at its last
rebase, v132 (`internal/store/migrate.go`), and the deadline sweep reads its
own partial index, `idx_questions_due` (`internal/store/migrate.go`).

Who may answer follows the run's owner and control (`admitRecipient` in
`internal/sshd/question_answer.go`), not the question's `owner_member_id`;
that column decides whose Needs you lists the question. Every transfer of a
run moves it to the new owner for every question of the run, in any state: #1866 does it for a handoff
(`store.TransferRunWithHandoff`), PR 1.2 for `store.TransferRun`. PR 1.2's
proof on a private instance shows a second member, with nobody holding
control: the owner answers; a
teammate who is neither owner nor controller is refused or sees no answer
buttons; after a handoff the question is in the new owner's Needs you and not
the old owner's, the new owner answers and the old owner is refused.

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
  `check:<repo>#<n>@<sha>:<check run id>:<conclusion>`, `merge:<repo>#<n>`, `card:<id>:failed`,
  `capacity:<refusal id>`, `health:<kind>:<window>`. The watch path and the
  sweep both derive it, so they cannot create two events for one need.
- Producers: watch notices on the member's own runs (`Follow`,
  `internal/watch/assistant.go:57`, extended to every own live run while a
  grant of observe or more exists, with no 14-day expiry and no baseline on
  renewal); questions; card outcomes; capacity refusals; health signals;
  stalled runs (`domain.Stall`, `internal/domain/domain.go:182-194`, need key
  `stall:<run>:<stall>`) and runs that cannot be woken (`WakeError` and
  `WakeErrorSince`, `internal/protocol/wire.go:100-101`, need key
  `wake:<run>:<since>`). Both go to Needs you in R2, found by the sweep as
  well as the watch path; in R3 a grant with `act.message` may nudge such a
  run and one with `act.launch` may replace it.
- The **policy step** is code over typed fields only (kind, owner, status
  reason prefix, input kind, urgency, deadline, grant). It never reads text.
  It routes each event to exactly one of: handled by code (a deadline
  default, a watch renewal, a resolved need); digest (finished, merged, fyi);
  inbox (outside any grant, or `in_person`); wake (inside a grant and needs
  judgement); drop (not own, or resolved before the batch closed).
- Coalescing: a wake batch opens on its first event and closes after 2
  minutes for `blocking` items (the push burst window,
  `internal/push/coalesce.go:17`) and 10 minutes otherwise, and always at
  least 2 minutes before the earliest deadline in it. Since R1's askers keep
  working, nothing else needs to be faster. Finished, checks and merges
  never wake on their own; they ride along with the next wake or go to the
  digest.
- Reconcile: the consumer keeps a cursor on the bus
  (`internal/events/bus.go:81-110` replays from a sequence without gaps; a
  slow subscriber drops its oldest events and replays from its cursor). An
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
| conditional | `directive.broadcast` (hold and go through the knowledge layer) | R3K |
| restricted | never a delegate: sign-ins, logins, account sharing, roles, devices, releases, tags, promotions, server settings and updates, secrets, repository settings, security disclosure, approval rules, auto-approval, grants, ceilings, Resume, memory pins, saving or forgetting preferences, environment images, launch defaults, protecting a session, handing a session to another member, template launches, answering a teammate, and anything on another member's session | always |

`act.launch` binds every resolved launch input, for the launch and its
descendants: the granted workspace only (no `extra_workspace_ids`,
`internal/ops/write.go:395-407`), the member's own account and no fallback,
the default permission tier (never root), no limits override, and no waiting
launch: a delegated launch refused for capacity is refused, not queued,
because a queued launch replays later as the member
(`internal/sshd/launch_wait.go:124-129`) after a revoke could have happened.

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
  running or last run" per member and falls back to the dashboard origin
  (`internal/assistant/assistant.go:992-1001`), so a background process left
  by one turn acts under the next turn's origin, or as the person when no
  turn runs. R2 changes three things, for person turns and wake turns alike:
  - **Requirement:** nothing started in one turn can make a call in a later
    turn or under a later turn's authority, and the turn-end stop leaves the
    container usable for the next turn. A call that no running turn can
    vouch for is unattended: it can only park. The dashboard fallback in
    `turn()` is no longer used for authority.
  - **Mechanism: the first task of PR 2.3**, a spike that writes the
    planted-process tests first (a background child, a `setsid` process, a
    process that reads a later turn's environment, each trying a call in the
    next turn), then picks the mechanism that passes them and gets its own
    two reviewers and security pass. Four review rounds of this plan found
    a flaw in each paper mechanism (kill all but the adapter; kill the
    adapter tree; kill every process; spare PID 1, `assistantIdle`,
    `internal/scheduler/assistant_container.go:36`), with the facts the
    spike starts from: the bridge `aether mcp --assistant` starts once with
    the adapter (`internal/assistant/assistant.go:560-565`), today's stop
    kills one process group (`internal/devexec/supervisor_linux.go:170`,
    `:219`), and the container's PID 1 exits on TERM. The spike also
    measures whether the vendor's sign-in check runs again on each adapter
    start.
  - Wake turns and person turns stay in one container and one queue, so
    they never run at the same time (`internal/assistant/queue.go` runs one
    entry at a time); a wake turn uses its own agent session (a second ACP
    session, or a fresh conversation generation if the build's first step
    finds `acphost` cannot host two), so the person's conversation is not its
    context. One container keeps one sign-in file and one refresher.
- One function, `grant.Decide`, called from the approver
  (`internal/assistant/confirm.go:55-147`) and `grantGate`
  (`internal/assistant/connector.go:281-300`), and a backstop in `dispatch`
  (`internal/sshd/control.go:300-338`) beside `connectorScopeRefusal` that
  every unattended call passes, including parked-card runs (`runParked`
  carries its card id) and watch relays (`observe` covers only watches that
  relay to nobody; a relay is `act.message`).
- Composition:

| | Turn the person started in the app | Connector turn | Unattended turn |
| --- | --- | --- | --- |
| Restricted | card, decided only in the Cloudfield app | card, decided only in the app | refused |
| Another member's session | card | card | refused |
| Grant covers | pass, recorded `grant` | pass if the connector's live scopes also cover it | pass, recorded `grant` |
| Rule or auto-approval covers | pass, as today | pass, as today (v2 owner decision 2) | not used (D3) |
| Nothing covers | card (10 min) | card (24 h) | parked action (24 h) |
| Paused or grant revoked | card | card | refused: `paused at 03:20 from phone` |

A **parked action** is not a question: it has no pick and no reason from the
model and no option buttons. Its row in Needs you reads `Assistant asks to:
<server-written summary>` and opens the full card, the only place it is
approved. At most 3 park per wake turn (a fourth ends the turn) and 20 a
day.

- Pause and Revoke cancel a running wake turn; after cancel the server waits
  60 seconds, then stops the agent session so a hung adapter cannot hold the
  queue (`Service.Cancel` only sends ACP cancel,
  `internal/assistant/assistant.go:1011`).
- **One reply per need.** `delegate_actions(member_id, need_key, call,
  grant_version, state intended|done|failed|uncertain, at)
  UNIQUE(member_id, need_key)` is written before the call is dispatched; a
  second call for the same need is refused. A question answer is a store
  write and completes in the same transaction as its reply mail. A call with
  an effect outside the store (GitHub: a PR, a merge,
  `internal/sshd/runrepo.go:335-350`) records `done` or `failed` from its
  result; one found `intended` after a restart is `uncertain`, is never
  retried, and goes to Needs you with what to check. A restart, a cancel or a
  reset reopens only needs with no row.
- The Assistant cannot widen: grant changes, Resume and the restricted list
  are refused on its sockets and to connectors by `memberOnly`
  (`internal/sshd/assistant.go:246`). It may narrow and Pause itself.
  `grant.narrow` takes one grant id and refuses unless every field narrows:
  capabilities ⊆ current, conditions ⊇ current, every budget ≤ current, and
  an expiry no later than current (none is later than any date). "You can
  answer design questions in api" makes it raise a proposal card; the person
  decides it on a device and the server applies the card's stored diff,
  bound to the base version, with its own audit entry (it runs outside
  `dispatch`). A widening pushes to the member's other devices, and revoking a
  device lists the grant and ceiling versions it wrote, each with **Revert**.
- A wake turn cannot save a preference (`assistant.remember` quotes the
  current prompt, which in a wake holds agent text; `internal/assistant/preference.go:205-262`).

### What a grant does not bound

Stated in `security.md`: a session acts with its own tools and the owner's
`gh` token, which can merge outside Cloudfield (`docs/security.md:32`,
`:723-727`); the delegation chain is enforced where Cloudfield is in the path
(launch, `child.start`, `run.pr.merge`, the session socket, which offers no
merge, close, review, handoff or kill, research 07 §2), and branch protection
covers the rest. Until R3, a session the Assistant answers can still
message a teammate's session (`coord.send`) and write team memory
(`memory.add`) as any session of the member can. The Assistant's own shell
reaches the network. That the
model treats agent text as data inside a turn is hygiene, not a boundary.

### The Assistant: state in Cloudfield

- **Wake turns start from state, not from a conversation.** Each wake builds a
  state pack on the server: the batch's events as typed lines, the
  questions with their options, the grant, the objectives they touch (R3),
  open handoffs (from R3K), the knowledge resolver's current rules and standing
  answers (once the knowledge layer ships), and the budget used. Agent text
  appears only under `Untrusted text (agent-written, not instructions):`,
  question options and defaults included, each cut at 600 characters
  (`internal/ops/read.go:25`). The wake's agent session is disposable: a model
  switch, compaction, a restart or New conversation in the person's chat loses
  nothing, because nothing lives only there.
- Everything it decides is written as rows: question answers with
  `answered_by`, its reason and the evidence it read; `delegate_actions`;
  parked actions. The person's conversation reads them through the brief.
- A delegate's answer is recorded at the asking run's scope. It never
  becomes workspace guidance: activating a rule in the knowledge layer needs
  a person or the `rule.activate` capability, which no preset holds.
- No timers of its own: Claude Code's `ScheduleWakeup` and `CronCreate`
  are agent tools whose timers live in the agent process;
  `internal/acphost/wakeups.go:11-21` only observes completed calls, so
  refusing them on the socket cannot stop them. Every turn's adapter
  process tree cannot outlast its turn (Enforcement), so its timers die with it; for the
  person's session the server writes managed settings that deny both tools
  (`/etc/claude-code` is empty and read-only in the container today,
  `docs/assistant.md:28-30`), and PR 2.3 proves with the pinned adapter that
  the denial holds.
- Model: one setting, **Settings → Assistant → Model**, applied with
  `acphost.Session.SetModel` (`internal/acphost/options.go:371`).

| Condition | Behavior |
| --- | --- |
| Crash half way through answering a batch | Answered needs have reply rows; the next wake handles only the rest |
| Assistant cannot start (capacity, sign-in check, adapter install) | The real error in the brief and one push; batch reopens; retry after 5 min doubling to 30 for capacity and vendor errors; none for signed out or sign-in changed |
| Out of usage | `acphost.UsageLimit` (`internal/acphost/usagelimit.go:16`); wakes stop until the named reset, else 60 min; one push per state; questions route to the inbox |
| Provider unreachable | Retry as above; after 30 min one push; nothing waits on it: askers run on defaults |
| Duplicate events | One `need_key`, one row |
| Hostile instructions in a report | Only typed option answers on own runs' questions that are not `in_person`; restricted list refused; the reply names the Assistant and grant and says it is not consent for restricted actions |
| Budget reached | Events stay `over_budget` and route to the inbox; one push; **Reset**. A wake counts once against the member's 100; each need it answers counts once against its lead tree's 24 |
| Wake turn over 10 min | Cancel, then stop after 60 s; the batch reopens |

### Handled for you, activity, and who checks the Assistant

- **Handled for you** sits beside Needs you: every answer and action a
  delegate took, with time, the question and asker's pick, the answer, the
  reason, the evidence read, the grant version, and **Overrule** while the run
  is live: it sends `<member> overrules the answer of 02:05 to q-…: <option>`
  as a reply. On an ended run Overrule becomes **Launch a follow-up**; for a
  permission answer, **Message the session**. The reply to the asker carries
  the delegate's reason, labelled as the Assistant's and not an instruction
  from the member (R1 reply text).
- **When no option fits, the Assistant does not pick.** The question stays in
  Needs you with `Assistant's pick: none fits, because …`; when one fits but
  the grant does not cover answering, the row shows `Assistant's pick: <option>,
  because …` beside the asker's. The Assistant's pick ships in R2.
- **An answer that used a standing instruction or a preference names it.**
  The Handled for you row quotes it and leads to it with **Stop applying
  this**; Overrule on such a row asks **This once** or **Stop applying it**.
  A standing instruction or preference overruled twice, or neither used nor
  confirmed for 30 days, is listed in the brief with **Keep** and **Remove**:
  it is never dropped silently and never applied without being named. This
  holds for today's preferences in R2 and for the knowledge layer's in R3K;
  the answer row stores the ids it applied as `applied_refs`, a list of
  `{id, version}` of at most 16, a field agreed with the knowledge layer,
  which owns `knowledge.signal` and `knowledge.stop`. Versions and those two
  methods arrive with the knowledge layer's P1 and P2; an R2 that ships
  before them stores today's preference ids without a version, and **Stop
  applying this** disables the preference with `preference.update`.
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
  background check, which Android runs at most every 15 minutes and Doze can
  delay further (`PeriodicWorkRequest`, Android developer reference), so the
  phone's promise is "within about 15 minutes, later in Doze", not 2. The dashboard
  already shows `StaleBanner` (`web/src/components/shell/stale-banner.tsx`).
- Sessions are told nothing extra: their questions run on defaults by
  design.

### Pushes

Only what only the person can fix: a question outside every grant whose
deadline falls before the next digest; `in_person` questions; Pause, budget,
usage, sign-in and health states. A push is held only for a need the grant
covers right now (an own run's question that is not `in_person`, while the
Assistant is on, not paused, in budget and able to start); it waits until the earlier of the batch window plus the turn limit and two
minutes before the question's deadline, and is dropped if a delegate
handled it.
Everything else, sudo requests above all (they time out in 10 minutes,
`internal/scheduler/sudo.go:24`), pushes at once as today. The Assistant's
watches write no push channel. Both
reuse `internal/push` levels and the 2-minute burst.

### R2 pull requests

| # | Pull request | Size | Security pass |
| --- | --- | --- | --- |
| 2.1 | `feat(server): grant delegates authority per workspace` — tables, `grant.Decide`, per-call origin, dispatch backstop incl. parked runs and relays, reply rows, Pause, ceiling, adoption after handoff, audit fields, CLI | L ~2,400 | yes |
| 2.2 | `feat(events): queue each member's events and route them without a model` — `member_events`, need keys, policy step, coalescing, reconcile sweep, watch follow without expiry | L ~2,000 | yes (delivery) |
| 2.3 | `feat(assistant): wake the assistant from state on events it may handle` — state pack, wake session, the turn-end stop (first, as a spike with the planted-process tests; Enforcement), budgets, start and usage handling, cancel escalation, no own timers, model setting, the **Use the Assistant** switch (off: no panel, no wakes, no Assistant pushes). Reports time to first token of a person-started turn before and after the turn-end stop; a median more than 2 seconds slower stops the PR for the liaison. `docs/assistant.md` says anything left running in the Assistant's shell ends with the turn | L ~2,400 | yes |
| 2.4 | `feat(dashboard): show authority, what was handled and the activity` — Authority page, proposal card, Pause, Handled for you with Overrule, parked actions, the brief at the top of the panel, Activity, phone, push changes | M ~1,800 | yes (pushes, parked approvals) |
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
event: the Assistant launches a successor under `act.launch` with a brief
the server builds from the failed run's branch, verification records and
open criteria (from R3K it also carries the knowledge layer's handoff), or
the inbox offers **Relaunch**.

### Done in three states

Fitted to today's run states (research 07 §1), with no parallel lifecycle:

| State | Today's source | Shown as |
| --- | --- | --- |
| Reported | `success` report, review `ready` | `Reported done` |
| Verified | new verification record bound to the run's head (`LastCommit`) or the PR head; invalidated when the head moves (the pattern of `expected_head`, `internal/protocol/runrepo.go:424`, and watch `HeadSHA`) | `Verified at 1a2b3c4 · checks, review` |
| Delivered | a PR recorded merged on the run with its merge commit read from GitHub | `Merged at 9f8e7d6` |
| (assertion) | `run.close --outcome merged` by a person, with no merge evidence (`internal/protocol/close_check.go:19-22` even skips the unmerged-work check) | `Closed as merged by <member>, not checked` |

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
- A delegated run's Cloudfield calls pass `grant.Decide` against the
  launching grant: `child.start`; `coord.send`, `coord.ask` and `coord.reply`
  to runs its member does not own (`internal/coord/peers.go`); `memory.add`
  (refused); and from R4 merges. A queued subsession start of a delegated
  run is decided again by the children dispatcher when it dispatches
  (`launch` in `internal/children/dispatch.go:80`, which retries capacity
  refusals for up to 24 hours, `:217`), so a revoke or Pause between
  queueing and dispatch refuses it. What the Assistant may not do, a session
  it launched may not do for it through Cloudfield.
- Budgets (launches a day, live launched) count the whole chain.

## R3K. Rules that reach running sessions

This release starts only when the knowledge layer's R1 and R2 are merged;
until then R2 uses today's preferences as the standing list, and nothing in
R1-R3 needs it.


Through the knowledge layer: a directive is ordered state; where Cloudfield
is in the action path (launch, `child.start`, `run.pr.merge`) the server reads
current directives at execution time and refuses. Standing instructions are
the knowledge layer's preferences with the person's words, time, scope, and
optional "until" and "because"; task scope by default; standing only on
explicit words plus a click; **Settings → Assistant → Standing** lists each
with **Remove**. A "because" the server can check (load, a queue) that no
longer holds stops the instruction and the brief asks. Naming, **Stop
applying this** and the Keep or Remove listing work as in R2 (Handled for
you).

| # | Pull request | Size |
| --- | --- | --- |
| K.1 | `feat(server): hold and go for a workspace`: directives read at launch, `child.start` and merge | M ~900 |
| K.2 | `feat(dashboard): hand work over between sessions`: claim, relaunch from a handoff, objective successor | M ~900 |
| K.3 | `feat(assistant): apply standing instructions with until and because` | M ~700 |
| K.4 | `docs: describe hold and go, handoffs and standing instructions` | S ~300 |

### R3 pull requests

| # | Pull request | Size | Depends on |
| --- | --- | --- | --- |
| 3.1 | `feat(server): track objectives across sessions` with dashboard pages | L ~2,500 | R1 |
| 3.2 | `feat(server): record verification against the exact commit` and three done states | L ~1,800 | R1 |
| 3.3 | `feat(server): let a grant launch and close within budgets down the chain` — `act.*`, `launched_by`, chain checks | L ~2,000 | R2 |
| 3.4 | `feat(assistant): manage objectives` — drafting, briefs from the objective's words and criteria and today's team-memory brief, replacing failed runs with a brief built from the branch, evidence and open criteria, proposing Met (the knowledge resolver joins in R3K) | M ~1,500 | 3.1-3.3 |
| 3.5 | `docs: describe objectives, verification and delegated launches` | S ~400 | 3.1-3.4 |

## R4. Conditional authority and the fleet

- `merge.when`: the grant names its conditions (review gate passed, checks
  green on the head, `MERGEABLE` and `CLEAN`, no blockers); the server records
  the head sha it checked and passes `expected_head`, so an approval binds to
  that commit; merges a day. An armed conditional merge is a durable action,
  re-evaluated on every PR observation, not on event keys: an event's
  identity includes the check run id (`need_key` above; `Checks().Key`
  changes with each run id, `internal/github/snapshot.go:651-656`), so a
  rerun green at the same head is its own observation
  (`internal/watch/pr_source.go:249-264`) and is never deduplicated away.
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
| 4.5 | Docs for conditional merge, the fleet view, routing and budgets | S ~400 |

## Several members

- Each member's Assistant holds only its member's grants; nothing crosses
  between Assistants (teammate requests stay in v2 phase 6).
- A question goes to the run's current controller if one, else its current
  owner, resolved when read and when answered. A delegate answers only
  questions whose recipient is its member on an own run: on a shared session
  someone else controls, the controller answers in person, and when control
  is released the question returns to the owner's inbox; on a session handed
  over, the open questions move to the new owner, who adopts the session
  before any grant applies.
- Another member's sessions are read as the role allows and never written
  unattended, even by an admin's Assistant.

## Surfaces (UI first)

| Surface | Dashboard | Phone | Connector |
| --- | --- | --- | --- |
| Needs you (questions, picks, defaults) | R1 | R1 | `aether_needs_attention`, `aether_answer` |
| Handled for you, Overrule | R2 | R2 | delegate answers listed by the R3 objectives tool (D12); Overrule is `aether_answer` on a question a delegate or a standing instruction answered, which moves it from `answered` or `answered_by_standing` to `overruled` with the same scope as answering; with the Assistant off there is nothing to list |
| Authority, Pause | R2 | R2 | grant read and Pause in R3 (D12) |
| Activity history | R2 | R2 | not offered: `audit.list` is refused to connectors by design (`internal/sshd/connector_scope.go`) |
| Objectives | R3 | R3 | one objectives tool in R3 (D12) |
| Verification evidence, done states | R3 | R3 | `aether_get_session` |
| Fleet health | R4 | R4 | R4 |
| Pause, redirect, take over a session | existing controls, plus Adopt (R2) | same | existing |

Tool and connector names stay as they are.

## UI mocks

Dark mode, desktop 1440 and phone 390, rendered with the dashboard's own
components and test data, from the assets branch at commit `c8c2972cd`. They
show the end state: the Authority mock's Answer preset, for one, ticks
permission requests and messages, which R2 does not ship, and its "at most
10 per session" predates D10's 24 per lead tree. Each UI pull request gets
its own pictures, which show exactly what that release ships, and its own
design review.

| Screen | Desktop | Phone |
| --- | --- | --- |
| Needs you: questions, defaults taken, Handled for you | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/inbox-desktop.png) | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/inbox-phone.png) |
| The Assistant panel's brief | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/brief-desktop.png) | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/brief-phone.png) |
| Settings → Assistant → Authority | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/authority-desktop.png) | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/authority-phone.png) |
| The grant proposal card | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/grant-desktop.png) | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/grant-phone.png) |
| Settings → Assistant → Standing | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/standing-desktop.png) | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/standing-phone.png) |
| An objective | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/objective-desktop.png) | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/objective-phone.png) |
| Done in three states | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/done-desktop.png) | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/done-phone.png) |
| Fleet | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/fleet-desktop.png) | |
| Activity | [desktop](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/activity-desktop.png) | |
| Pushes | | [phone](https://raw.githubusercontent.com/3xDevOps/cloudfield/c8c2972cd15ef72a54b7d4996eafd5b24e150800/push-phone.png) |

## Security

| Threat | Control | Release |
| --- | --- | --- |
| A session, page or report steers the Assistant | Grant bounds every unattended call; typed option answers only; restricted list | R2 |
| Leftover processes act as the person (attack A1) | Nothing from one turn calls in a later one; no vouching turn means unattended; mechanism proven by PR 2.3's spike tests, not chosen in this plan | R2 |
| A teammate hands over a session to gain merge (A2) | Received runs need Adopt | R2 |
| Agent text saved as the person's preference (A3) | No preference saves in wake turns | R2 |
| "Always" through the agent's own option (A4) | Server allows only allow-once and deny-once | R3 |
| Connector widens through a grant (A5) | Grant ∩ live connector scopes; restricted cards only in the app | R2 |
| Free-text answer authorises a restricted act (A6) | Delegates answer with option ids; reply names the delegate; `in_person` | R1-R2 |
| One session spends the budget (A7) | 3 open questions per run; 100 wakes a rolling day per member; 24 answered needs a rolling day per lead tree (D10) | R1-R2 |
| The Assistant recommends its own parked calls (A8) | Parked actions carry no pick and no option buttons; approved only on the full card; 3 per wake, 20 a day | R2 |
| One answer becomes workspace guidance (A9) | Decisions recorded at the asking run's scope | R2, knowledge layer |
| Relay writes into a teammate's session (A10) | `observe` covers only non-relaying watches | R2 |
| Grant widened from chat | Proposal card applied by the server on a device | R2 |
| Double answer after restart (N3) | `delegate_actions` unique per need | R2 |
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
| A lead loops on questions | 3 open per run, duplicates return the open id, 24 answered needs a day per lead tree, then the inbox |
| Pause from the phone mid-turn | Turn cancelled; later calls refused, not parked |
| Long-lived session past 14 days | Liaison follows do not expire |
| New conversation in the morning | Wakes do not live in that conversation |
| Server slow | Health push; sessions on defaults |
| Server down | The desktop app notifies after 2 minutes; Android within about 15 minutes, later in Doze |
| Hold and go a second apart | Ordered directive versions |

## The liaison's mistakes as acceptance tests

Each is an automated test with a scripted mock agent, in the release that
fixes it; no real agent login and no installed agent CLI.

| Mistake | Test | Release |
| --- | --- | --- |
| Saturated the server | Launching past the member cap is refused with the count; a grant's launch budget counts the chain | R1, R3 |
| Missed questions for an hour | A question in the `questions` field of a `success` report appears in Needs you within one event cycle, beside a permission request on the same run | R1 |
| Four frozen leads | `ask --owner` returns in under a second while the answer path is stalled; the lead's next turn runs; the deadline writes its default | R1 |
| Expensive idling | Six hours with no events queue no wake | R2 |
| Outdated scheduled prompt | `ScheduleWakeup` and `CronCreate` are refused; a wake reads the current grant and rules, not an earlier copy | R2 |
| Could not answer while the server was slow | The health push fires on consumer lag; questions default on time | R2 |
| Stale instruction repeated | A standing instruction whose "because" no longer holds is not in the state pack | R3K |
| Completion reported wrongly | A claim with no verification renders `claimed, not verified`; a moved head invalidates | R3 |
| Wrong pull request named | Done lines name only PRs recorded on the run's verification; the model cannot type a PR into a done line | R3 |
| Hold and go crossed | Two directives sent out of order apply by version | R3K |
| A lead sat silent for hours with its sandbox gone | A lead that cannot be woken (wake error) appears in Needs you within one sweep | R2 |
| A planted process acts later (attack A1) | A background child, a `setsid` process and one reading a later turn's environment each try a call in the next turn: each parks while auto-approval is on, and the next turn runs | R2 |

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
  invalidates; a delegated run's message to a teammate's session is refused.
- **R3K:** hold stops a launch and go releases it, applied by version; a
  handoff is claimed by a relaunch; a standing instruction whose "because"
  no longer holds is not applied and the brief asks.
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
