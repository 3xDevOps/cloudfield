# PR #1805 review, round 1 (Opus, fresh context)

Plan: docs/plans/2026-12-04-assistant-liaison.md at 78305b070. Code citations
spot-checked: most line references are accurate (mcpbridge/tools.go:143/173,
card.go TTLs, confirm.go:24, grantGate connector.go:281-300, dispatch
control.go:300, member.turn assistant.go:992-1001, Cancel :1011, memberOnly
sshd/assistant.go:246, push burstWindow 2m, ops/read.go maxText 600,
acphost wakeups/SetModel/UsageLimit, runrepo.go ExpectedHead, watch 14-day
DefaultExpiry, TestConnectorToolList 35 tools / 14,814 bytes (run locally),
PR sizes #714/#716/#719/#718/#722). Findings below are the ones that fail.

## B1 (blocker) A needs-input question has no default, but every question has a 2 h deadline

Section: R1 "The question" (deadline 5 min..24 h, default 2 h; state
`defaulted`), "Sources" (needs-input becomes a `blocking` question with no
default), D6, "Went ahead on their default".

Scenario: `questions` is on (it is the R1 default; off is the off switch).
At 23:00 a lead reports `needs-input` and stops, as the guide still tells it
to when nothing can proceed. The store makes a blocking question with no
default and deadline 01:00. At 01:00 the deadline loop changes state from
`open` (the only transition the plan defines), the server tells the lead
"your default stands" (D6) although there is none, and the row leaves Needs
you, which reads the partial index `WHERE state='open'`. At 07:00 the person
finds it under "Went ahead on their default" with no default taken, while the
lead has been stopped all night. Today the needs-input reason stays in Needs
you until the run reports again. This is "nothing that needs the person
hides" broken, and Cloudfield without the Assistant worse than today.

Fix: a question with no default has no deadline (or its deadline only
escalates the push); it stays `open` until answered or withdrawn; D6 and
"Went ahead" apply only to questions with a default. Say whether the existing
`needs-input` row is replaced by the question row or kept (otherwise two rows).

## B2 (blocker) R3 and "finished" depend on a knowledge-layer plan that does not exist

Section: header (sister plan `docs/plans/2026-12-04-knowledge-layer.md`),
Principle 6, R3 table (3.5 depends on "knowledge layer R1", 3.6 on "knowledge
layer R2"), R3 "Hold and go, standing instructions", 3.4 (replacement with the
failed run's handoff "knowledge layer"), acceptance tests "Stale instruction
repeated" and "Hold and go crossed" (R3), R3 acceptance "hold stops a launch".

Scenario: the file is not on this branch, on main, or in any PR
(`git log --all -- docs/plans/2026-12-04-knowledge-layer.md` is empty). R1, R2
and the 3.1-3.4 PRs merge; R3 cannot pass its own acceptance (hold and go) or
two of the "finished" acceptance tests until releases of an unwritten,
unaccepted plan land. That is a release depending on something later, which
Principle 6 forbids, and "finished" is not reachable from this plan.

Fix: either move hold/go, standing instructions and handoff records into this
plan's R3 scope (with sizes), or take them out of R3's row, R3 acceptance and
"finished", and state them as conditional on the sister plan's releases.

## S1 (should fix) The member cap defaults to 24 counting subsessions; real members run more

Section: D11, R1 "Member-wide cap", PR 1.3, Goal.

Scenario: a member runs 20 leads (the plan's own goal), each using
subsessions; today each lead may have 8 live children (`child_max_live`
DEFAULT 8, `internal/store/migrate.go:2069`) and the member has no cap. PR
#1758's real reproduction had "one member with 40 live sessions". After R1
upgrades the server, the 25th live session is refused and child starts queue
(up to `capacityWaitLimit` 24 h, `internal/children/dispatch.go:240`): leads
stall on subsessions that never start. This happens with the Assistant off,
so Cloudfield is worse than today, and the overnight twenty-session goal
cannot be met at the default. The off switch (0) exists but a person learns
of it only after the refusals.

Fix: default 0 (no cap) on upgrade with the admin opting in, or a default
that fits 20 leads with subsessions; say what the refusal does to a queued
child, and that a handoff (`run.handoff`) can also put a member over.

## S2 (should fix) Row kind `question` already exists with another meaning

Section: R1 "The inbox" ("R1 adds row kind `question` to `attentionRows`").

`protocol.AttentionKindQuestion = "question"` exists
(`internal/protocol/attention.go:27`): an Enhanced agent's own question
request. `answerWith` (`internal/ops/attention.go:150-156`) sends a `question`
row without options to "the session's terminal in the Cloudfield dashboard".
Scenario: a lead asks the owner a text question without options (allowed:
"options ... optional"; people answer with text). A connector reads it as kind
`question` and is told to use the terminal, so an outside assistant cannot
answer it with `cloudfield_answer`, contrary to R1's "answer ... from a
connector". Dashboard and `needs-you.ts` code keyed on the kind mixes the two.

Fix: a new kind (for example `owner-question`) with its own `answer_with`,
and say so in the plan. Note also that `cloudfield_answer` already has
`answer_id` and `option_id` (`internal/ops/write.go:68-76`); reusing
`answer_id` for `q-…` adds no schema bytes against the 186 left.

## S3 (should fix) `audit.list` is refused to every connector; R3 objectives have no connector room

Section: Principle 1 (connector access to every primitive), Surfaces table
("Activity history | `audit.list`", "Authority, Pause | read", "Objectives |
R3 methods"), D12.

`audit.list` is not in `connectorMethodScopes`; `connectorScopeRefusal`
refuses it (`internal/sshd/connector_scope.go:117-121`, test case "unlisted
audit history" in `connector_scope_test.go:90`). Scenario: a person who uses
only ChatGPT/Claude through the connector asks for what the Assistant did
overnight; there is no tool, and D12 forbids a new one in R1-R2. Reading
grants ("Authority ... read") likewise has no existing tool. For R3, the tool
list has 186 bytes left (`TestConnectorToolList`: 14,814 of 15,000, run
locally) and D12 defers raising the budget to R4, so R3's objective methods
cannot reach connectors until R4: a release that works only once a later one
lands.

Fix: correct the Surfaces row; either fold activity and grant reading into
an existing tool's rows (as questions ride `cloudfield_needs_attention`) or make
the budget decision in R3, and list connector work in the R3 PRs.

## S4 (should fix) The R2 off switch is not built by any PR

Section: Releases R2 "Off switch: Settings → Assistant → Use the Assistant
off"; "Finished means" (e2e suites pass "with the Assistant switched off");
R2 acceptance.

No such setting exists today (grep of `web/src` and `docs/` finds none; the
only Assistant toggle is "Use my preferences in the assistant",
`web/src/routes/settings/registry.ts:63`), and none of PRs 2.1-2.6 lists it.
Scenario: R2 merges; a person wants the Assistant gone (container, wakes,
pushes); there is no control, and the "finished" check has nothing to switch.

Fix: name the setting, what it stops (wakes, container, follows, push
holding), and put it in a PR's scope.

## S5 (should fix) "The digest" and "the brief" are used throughout but built nowhere

Section: R1 pushes ("`fyi` goes to the digest"), policy step (digest),
Pushes ("before the next digest"), D4/D8 ("the brief lists/asks"), condition
table ("real error in the brief"), "Finished means" ("wake to a brief").

No digest or brief exists today and no PR in R1-R4 builds one, sets its
schedule, or says where a person reads it. Scenario: R1 ships; an `fyi`
question pushes nothing and goes to a digest that does not exist. In R2 an
Assistant that cannot start puts "the real error in the brief": the person
sees one push and nowhere to read the error. "Wake to a brief" is a
finished criterion no PR delivers.

Fix: define the brief/digest (surface, schedule, contents, which release),
give it a PR, or replace each reference with an existing surface (Needs you,
Handled for you).

## S6 (should fix) "Send a different answer" contradicts the store rule

Section: R1 "The inbox" (Went ahead on their default → **Send a different
answer** while the run is live) vs R1 rules ("Answer ... change state only
from `open`"; a losing answer returns "already defaulted").

Scenario: at 07:00 the person presses Send a different answer on a
defaulted question; `question.answer` is refused by its own `WHERE
state='open'` with "q-… already defaulted". Fix: say it sends a message
quoting the question (as Overrule does) and records it on the question, or
define a `defaulted → answered` transition.

## S7 (should fix) The per-session wake cap breaks the plan's own busy night

Section: D10 ("at most 10 per session"), A7 ("10 wakes per run"), Costs.

Costs uses 20 leads each asking twice an hour with 10-minute batches: about
40 questions an hour over 6 wakes, so a typical wake carries questions from
6-7 leads and each lead rides about 2 wakes an hour. If a wake counts against
every session whose event it carries, each lead reaches 10 after about 5
hours; from then its questions are `over_budget`, routed to the inbox with a
push, and the overnight goal ("wake to a brief with no outside liaison")
fails for every lead. Fix: define the count (wakes a session's event opened,
not rode along in), and recompute the night.

## S8 (should fix) Killing every process at a wake turn's end hits the person's own turn

Section: R2 Enforcement ("at the end of each wake turn the server kills
processes in the Assistant's container other than the adapter"; wakes get
"their own agent session").

Scenario: the person's chat turn is running a tool (a long `gh` or test
command) in the same container when a concurrent wake turn ends; the kill
takes the person's tool process too, and the person's turn fails for no
reason they can see. The plan does not say whether wake turns and the
person's turns serialize (today's prompt queue, #719) or run side by side.
Fix: state serialization, or kill only the wake session's process tree.

## S9 (should fix) Connector turns are not placed in the composition table, and D3 changes them

Section: "What exists" ("rules and auto-approval skip cards in person-started
turns"), D2/D3, Composition table.

Today rules and auto-approval also pass calls in connector turns when the
connector's live scopes cover the method (`internal/assistant/confirm.go:60-73`),
and those cards park 24 h. A connector turn (`cloudfield_ask_assistant`) is
neither "a turn the person started" (card 10 min) nor obviously
"unattended". Scenario: a person whose ChatGPT relies on auto-approved
launches through `cloudfield_ask_assistant`; if R2 classes connector turns as
unattended, D3 silently removes the rule and auto-approval passes they use
today. Fix: add a connector-turn column with today's behavior kept or the
change stated.

## N1 (note) Android "after 2 minutes" is stated as fact in the failure table

Section: "Server unreachable" hedges ("first checks how often Android lets it
run"), while "Failure modes at 3 a.m." says "Desktop and Android notify after
2 minutes". Android periodic background work generally runs no more often
than every 15 minutes (WorkManager's minimum interval; not verified in this
repository). Fix: say "desktop after 2 minutes; Android at its background
interval" in the table.

## N2 (note) R3 and R4 have no docs pull request

Principle 6 requires every release documented; R1 (1.4) and R2 (2.6) have
docs PRs, R3 and R4 do not, and their sizes leave none out. Fix: add docs to
each PR's scope or a docs PR per release.

## N3 (note) Bus replay is not gap-free under load

"`internal/events/bus.go:81-110` replays from a sequence without gaps" holds
for replay, but a slow subscriber's buffer drops the oldest events
(`DefaultBuffer` 256, `Subscription.Dropped`); the consumer must re-replay
from its cursor. The hourly sweep covers it; the sentence should name the
re-replay so the builder does not rely on the channel alone.
