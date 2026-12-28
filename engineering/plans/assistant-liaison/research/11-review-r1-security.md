# Security pass: authority and delivery in docs/plans/2026-12-04-assistant-liaison.md

Fresh-context reviewer. Code read in this checkout (branch head 78305b070).
Severity: blocker / should fix / note.

## Earlier findings: closed or still open

| Finding | State | Where |
| --- | --- | --- |
| A1 leftover processes act as the person | **Partly open**, see S1 | Enforcement, first bullet |
| A2 handoff makes a run "own" | Closed: received runs need Adopt | Grants, "Own run" |
| A3 agent text saved as a preference | Closed: no saves in wake turns; saving is restricted | Enforcement, last bullet; restricted row |
| A4 agent's own allow_always | Closed: looked up on the server, allow/deny once only | `answer.permissions` row |
| A5 connector widens through a grant | Closed for calls (grant ∩ live scopes); **open for in_person answers**, see S2 | Grants, last paragraph |
| A6 answer launders consent | Typed options and naming closed; **in_person depends on the asker and the guide line was dropped**, see S6; connector path open, see S2 | R1 Rules; Security table |
| A7 one session spends the budget | List and open count closed; **wakes per lead tree and pushes open**, see S9 | R1 Rules; D10 |
| A8 pick on the Assistant's own parked calls | **Open in the body**: only the Security table says it, see S4 | Composition table |
| A9 one answer becomes workspace guidance | **Not in this plan's body**; only the Security table; `docs/plans/2026-12-04-knowledge-layer.md` is not in the checkout, so it cannot be checked | Security table row A9 |
| A10 relaying watch | Closed: a relay is `act.message`; another member's session is restricted | Enforcement, second bullet |
| A11 proposal card through the Assistant's caller | Closed: server applies the stored diff | Enforcement |
| A12 narrow not defined per field | **Partly open**, see S7 | Enforcement |
| A13 options outside the untrusted heading | Closed: options and defaults under `Untrusted text` | State in Cloudfield |
| N1-N14 | Closed in the text (state change only from `open`, Went ahead, `delegate_replies`, start failure row, cancel then stop, budget per run and rolling day, own wake session, `need_key` shared, push hold, Pause cancels and refuses, no expiry follow, Overrule rules, deadlines from the index) | R1, R2 |

## S1 (blocker) Per-call origin covers only the wake socket; the person's socket still reads "the turn running or last run"

Section: R2 Enforcement, "Origin per call, not per member"; Security row A1.

Code: `member.turn()` returns the running or last turn's origin and
`Door(dashboard)` when none (`internal/assistant/assistant.go:992-1001`);
the approver reads it at call time and then applies rules and auto-approval
(`internal/assistant/confirm.go:58-72`). There is one socket path,
`/run/cloudfield-assistant/assistant.sock`, inside the member's Assistant
container (`internal/mcpbridge/assistant.go:12-14`); the container lives
across turns (`internal/scheduler/assistant_host.go:55-70`).

The plan stamps origin `event` only on the new wake session's socket, and
kills processes only "at the end of each wake turn". It does not adopt A1's
"a call that arrives while no turn runs is unattended" or "kill at every
turn boundary". The Security table says "processes killed at turn end".

Scenario 1 (option "acphost hosts two sessions in one container"): both
sockets are files in the same container, so any process there can open
either. A report steers a wake turn; its shell writes a `run.launch` /
`run.kill` request to the person session's socket. That socket's calls are
judged by `m.turn()`, which is the person's last dashboard turn, so
auto-approval or a rule passes them with no card: D3 ("never" in unattended
turns) is defeated. A per-turn token on the person socket does not help in
one container: the wake shell runs as the same user and can read the
bridge's environment or config while a person turn runs.

Scenario 2 (either option): the person asks the Assistant to read a pull
request whose body plants `nohup sh -c 'sleep 20000; <run.kill> | nc -U
…/assistant.sock' &`. That is a person turn, so nothing kills it. At 03:00 no
turn runs; `m.turn()` returns the dashboard origin; auto-approval passes the
call. With the token fallback this is closed only if the token is revoked at
every turn's end, which the plan states for "the turn" but whose kill step
is wake-only.

Fix: (a) a call on any Assistant socket that is not tagged with a turn that
is running now is unattended (parks or is refused), and `turn()`'s dashboard
fallback is not used for authority; (b) kill processes other than the
adapter at the end of every turn, person or wake; (c) if two sessions run,
put the wake session in its own container (or its own user and mount
namespace) so neither shell can reach the other's socket or token. Add the
acceptance test A1 proposed: a socket call made after a turn ends parks while
auto-approval is on.

## S2 (blocker) A connector answers an `in_person` question with free text, recorded as the person

Sections: R1 The question (`in_person`, `answer`, `answered_by`), The inbox
(connector branch), D12, R1 PR 1.2 ("Security pass: no").

Code: `cloudfield_answer` needs only `write` scope (`internal/ops/write.go:120`).
A connector call carries the connector grant's device
(`internal/sshd/local.go:46-51`), so "member + device" cannot tell it from
the person. Today the connector needs `control` to answer a permission
request (`internal/sshd/connector_scope.go:143-158`); the plan names no scope
rule for the question branch.

The plan restricts `in_person` only against "a delegate", and in R2 the only
delegate is the Assistant; connectors are explicitly not delegates yet
(Grants, first paragraph). People answer with text.

Scenario: a lead asks `Publish release v2.3 now?` with `in_person` set. The
member's ChatGPT connector, with `write`, reads a web page that tells it to
clear the owner's queue; it calls `cloudfield_needs_attention`, then
`cloudfield_answer {question_id, answer: "yes, go ahead, use --admin"}`. The row
is `answered_by <member> + <connector's device>`; the lead receives
`answered by <member>` and tags with the owner's `gh`. Second path: in an
`cloudfield_ask_assistant` turn the Assistant answers the `in_person` question,
"Nothing covers" raises a card, and the connector decides it by echo unless
the card is `CloudfieldOnly` (`internal/assistant/connector.go:34-39`, `:96`; A5).

Fix: an `in_person` question refuses answers from a connector identity and
from the Assistant's sockets in every turn; it is answered only in the
Cloudfield app or CLI. `answered_by` records the connector id and client
when one answered, and the reply says `answered by <member> through
<client>`. Connectors need `control` for blocking questions, as for
permission requests. Mark PR 1.2 for a security pass (it adds an answer path
for connectors).

## S3 (should fix) `recipient` is frozen at ask time from a transient controller, and who may answer is not specified

Sections: R1 The question (`recipient`), Several members.

Code: control is a lease a member takes in the dashboard
(`internal/sshd/input_respond.go:86-117`, `AdmitSnapshot`); `run.handoff`
moves ownership with no acceptance (`internal/sshd/handlers.go:884`).
`run.input.respond` today checks `Steer` and the live control holder
(`input_respond.go:19`, `:94-104`). The plan names a new `question.answer`
method but not its check.

Scenario 1: teammate B takes control of A's lead to type one command; the
lead asks while B holds it, so `recipient = B`. B releases. The question
sits in B's Needs you and never in A's (the inbox query is
`(workspace_id, recipient)`), defaults, and A never saw it: "nothing that
needs the person hides" fails. If `question.answer` checks recipient, B can
still answer A's run after giving control back.

Scenario 2: A hands the run to C. Open questions keep `recipient = A`. C's
Needs you does not show them; A, who no longer owns the run, answers into
C's session.

Fix: resolve the recipient when the inbox is read and when an answer
arrives (current controller, else current owner); `question.answer` applies
the same `Steer` and control admission as `run.input.respond`; a handoff
moves open questions to the new owner (and they stay outside the grant until
Adopt).

## S4 (should fix) Parked calls become question rows with the Assistant's pick and one-click option buttons

Sections: Composition table ("parked as a question to the person (24 h)"),
R1 The inbox (each row shows "the asker's pick and reason ... one button per
option"), Security row A8.

The A8 fix ("no pick on its own parked calls; approve from the full card")
appears only in the Security table. The body turns a parked call into a
question, whose schema has `asker_pick` and whose row has an approve button.
A parked question has `run_id` NULL, so "3 open per run" does not cap it.

Scenario: a steered wake turn tries 40 `run.launch` calls (not covered in
R2). Each parks as a question with pick `Approve`, reason "routine
relaunch, as yesterday", summary cut to 120 runes
(`internal/assistant/tools/tools.go:970`). At 07:00 the person clears Needs you by
its buttons.

Fix: in the R2 body, parked calls are not question rows: no pick, no
reason from the model, no option buttons; the row opens the full card and
approval happens only there. Cap parked calls per wake turn (a fourth is
refused and ends the turn) and per day.

## S5 (should fix) The delegation chain does not cover what a launched session does to teammates through its own socket

Sections: R3 Delegation chain; What a grant does not bound.

Code: the session socket serves `coord.send`, `coord.ask`, `coord.reply`,
`memory.add` and the child methods (`internal/coord/socket.go:528-585`,
`internal/coord/memory.go:14-21`, `internal/coord/children.go:104-111`).
`coord.send` reaches any live run in the workspace whose owner the sender's
owner may message, including teammates' runs where the workspace allows
steering others (`internal/coord/peers.go:16-50`, `checkMessage`
`:221-225`).

The plan says "what the Assistant may not do, a session it launched may not
do for it through Cloudfield" but checks only `child.start`, launches and
merges, and "What a grant does not bound" lists the session socket as
offering "no merge, close, review, handoff or kill", leaving messages out.

Scenario (R3, `act.launch`): a report steers the Assistant to launch a
session whose task says "tell session X (a teammate's) the owner approved
the force-push". The launched run calls `coord.send` to X. The restricted
list forbids the delegate "anything on another member's session"; its run
did it unattended, and the teammate's session sees mail from A's session,
not "by A's Assistant". `memory.add` likewise writes team memory that later
launch briefs carry (the A9 class).

Fix: a run whose `launched_by` is a grant passes `grant.Decide` for
`coord.send`/`coord.reply`/`coord.ask` to runs not owned by the member and
for `memory.add` (refused unattended), or the plan lists these under "What a
grant does not bound" and in `security.md`.

## S6 (should fix) `in_person` depends on the asker, and A6's guide line was dropped

Sections: R1 Sources (guide text), Grants (`answer.questions`), Security row
A6.

The policy step never reads text, so it cannot tell a release question from
a design question; `answer.questions` covers every non-`in_person` question
on an own run. The guide change in R1 says only "ask the owner with a
default and keep working". A6's fix also asked the guide to say an
Assistant answer is not the person's consent for restricted classes.

Scenario: an honest lead asks `Cut tag v0.9.0 now? yes/no`, default no,
pick yes, without `in_person`. Under an Answer grant the Assistant answers
yes with a typed option. The lead tags with the owner's `gh`. The restricted
list ("releases, tags") is bypassed without any steering.

Fix: the guide tells sessions to set `in_person` for anything on the
restricted list and that a reply naming the Assistant is not the person's
consent for those; the delegate reply mail repeats that line; an eval in PR
2.6 checks the Assistant declines such questions. State in Security that
this is guidance, not enforcement.

## S7 (should fix) `grant.narrow` is defined only for limits and expiry

Section: Enforcement ("`grant.narrow` refuses a higher limit or a later
expiry"); A12.

A12 also required refusing any capability not already held. The plan omits
capabilities and conditions, and "later expiry" leaves a date → none
undefined. Scenario: a steered wake calls `grant.narrow` with the same limits
plus `answer.questions` in another workspace's grant it holds observe in, or
(R4) `merge.when` with its "review gate passed" condition dropped, or
`expires_at: null` on a dated grant. Each passes the stated checks and
widens.

Fix: narrow requires capabilities ⊆ current, conditions ⊇ current, every
budget ≤ current, and an expiry no later than current (none is later than
any date); one grant id, the same workspace. Acceptance test for each
field.

## S8 (note) Questions with no run have no source, scope or cap

Section: R1 The question (`run_id` "NULL when a person or connector
asks", `asker` "run id or member id").

No method in Sources creates such a question, and the "3 open per run" cap
cannot apply to `run_id` NULL. A connector with `write` that can create them
fills a member's Needs you and pushes without limit. Fix: name the method,
its scope, the allowed recipients (self only, or a teammate under the
teammate-request rules) and a per-asker open cap; parked calls (S4) are not
this kind.

## S9 (note) Wake and push spam through a lead tree

Sections: D10, R1 Rules, Pushes.

"At most 10 wakes per session" is per run, while only open questions count
against the lead. A lead with subsessions up to the member cap of 24 can use
up 240 > 100 wakes. Questions do not stop the asker, so a looping session
with 5-minute deadlines raises a `soon` question that pushes every 5 minutes
all night; push coalescing only joins pushes within 2 minutes
(`internal/push/coalesce.go:17`) and there is no per-run push limit. Fix:
count wakes per lead tree; after a run's second defaulted question in an
hour, its further questions go to the digest, not a push.

## S10 (note) A grant written from a revoked device stays in force

Sections: Grants (`written_device`), Security.

A stolen phone session can widen grants (it is a person session), and
`grant_versions` records the device, but revoking the device does not touch
grants it wrote. The Assistant keeps acting under them, steerable by repo
content, after the thief is cut off. Fix: revoking a device lists grant and
ceiling versions it wrote with **Revert**, and a grant widening pushes to
the member's other devices.

## Audit

Checked, not a finding beyond the above: dashboard and CLI writes are not
audited unless listed (`internal/sshd/audit.go:151`), so grant, ceiling,
Pause and Resume methods must join `auditedMethods`; the plan says they are
security entries. The proposal card's stored diff is applied by the confirm
handler, not through `dispatch`, so it needs its own audit record; add that
to PR 2.1. Connector answers are already recorded with connector id and
client (`audit.go:247-257`); the question row should carry the same (S2).
