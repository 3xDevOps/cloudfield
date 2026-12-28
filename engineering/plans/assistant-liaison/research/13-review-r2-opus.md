# PR #1805 review, round 2 (Opus, fresh context)

Scope: `git diff 78305b070 2913b2c37 -- docs/plans/2026-12-04-assistant-liaison.md`
against round-1 findings (opus-r1.md, security.md, omp list), with the
whole document searched for contradictions and the cited code checked.

## F1 (blocker) "Kill every process except the adapter" kills the agent CLI and the tool bridge, or leaves A1 open

Section: R2 Enforcement, "Origin per call" (new per-turn token and kill);
"No timers of its own"; Security row A1; acceptance "A planted process acts
later".

Code: the Assistant's tool bridge is a stdio MCP server the agent spawns once
per ACP session, `cloudfield mcp --assistant` with empty `Env`
(`internal/assistant/assistant.go:560-565`); it calls the socket per call
(`internal/mcpbridge/assistant.go:16-19`). The adapter `claude-agent-acp`
runs the agent's CLI as a separate executable (`CLAUDE_CODE_EXECUTABLE`,
`internal/harness/acp.go:50`, `docs/harnesses.md:287-291`).

Scenario A (literal reading): the person's first chat turn ends; the server
kills every process but the adapter, which includes `claude` and the
`cloudfield mcp --assistant` bridge. The person's next turn has no live agent
CLI or no Cloudfield tools (a stdio MCP server is not respawned mid-session),
so the Assistant fails from the second turn on.

Scenario B (reading "adapter" as its process tree): a steered wake turn runs
`sh -c 'sleep 600; <call>' &` from the agent's Bash tool; it stays a
descendant of `claude`, survives the kill, and during the person's next app
turn reads the turn's token from wherever the long-lived bridge gets it (the
plan does not say how a bridge spawned once with empty Env learns a token
issued per turn; any channel it reads, a sibling process can read). The call
carries a valid token and gets app-turn origin, where rules and
auto-approval pass: attack A1 again.

Also contradicts "The wake session's adapter process ends after every wake
turn" when the wake session is "a second ACP session" in the same adapter:
ending that process ends the person's session too.

Fix: at the end of every turn stop the whole adapter exec (`stopExec`) and
resume the ACP session at the next turn (`acphost.Config.SessionID` resume,
already used at `assistant.go:567`); pass the turn's token in the bridge's
`Env` at spawn, so the token lives only in that exec's tree and dies with it.
State the per-turn start cost. Acceptance: a second app turn's tool call
succeeds; a process started in turn N cannot call in turn N+1.

## F2 (should fix) A needs-input becomes two items, two events, and a connector with `write` can no longer answer it

Section: R1 Sources ("needs-input becomes a blocking question"), Rules ("A
connector needs control to answer a blocking question"), The inbox
("questions are listed as items of their own"), R2 `need_key`.

Code: today `needs-input` is a run row, `answer_with: cloudfield_message_session`
(`internal/ops/attention.go:162-167`), i.e. `run.inject`, scope `write`
(`internal/sshd/connector_scope.go:79`).

Scenario: a lead reports `needs-input`. `attentionItem` still yields the
run's needs-input row (first matching row, `internal/sshd/attention.go:537-544`)
and the plan adds an `ask` item by question id: the person sees the same
need twice. R2 producers derive `report:<run>:<seq>` from the watch notice
and `question:<id>` from the question, so one need makes two events (two
wakes or pushes), contrary to "they cannot create two events for one need".
A ChatGPT connector with `write` only (which answers this need today) follows
the `ask` row's `answer_with: cloudfield_answer` and is refused for lacking
`control`.

Fix: for a needs-input question the `ask` item replaces the run's needs-input
row; its report event is dropped in favour of `question:<id>`; answering it
needs `write`, as `run.inject` does today (it is delivered by `run.inject`).

## F3 (should fix) The inbox index is on a `recipient` the plan no longer stores

Section: R1 The question (`recipient` "resolved when the inbox is read and
when an answer arrives"); The inbox (partial index
`questions(workspace_id, recipient) WHERE state='open'`).

Scenario: B holds control of A's lead when it asks; B releases. If
`recipient` is stored for the index, A's query misses the row (security S3
again); if it is resolved at read, the index cannot exist as written, and
the builder must choose. Fix: index `questions(workspace_id) WHERE
state='open'` and resolve the recipient from the run row `attentionRows`
already loads.

## F4 (should fix) Overrule through a connector is refused by the state rule

Section: Surfaces ("Overrule is `cloudfield_answer` on the question (a late
answer)"); R1 Rules (answer only from `open`; `answered_late` only after a
default).

Scenario: the Assistant answered q-… at 02:05 (state `answered`). In the
morning the person, through Claude via the connector, calls `cloudfield_answer`
on q-… to overrule. The store accepts answers only from `open`, and the late
path only from `defaulted`: refused `already answered`. The connector also
cannot see the id, since `cloudfield_needs_attention` reads `state='open'` only.
Fix: define a person's `answered → overruled` transition that writes the
dashboard's Overrule mail, or name `cloudfield_message_session` with the quoted
answer as the connector path; and say in R2 that connectors cannot list
delegate answers until R3.

## F5 (should fix) Two budgets and two table names contradict D10 and Enforcement

Section: Security row A7 ("10 wakes per run"); Failure modes "A lead loops on
questions" ("10 wakes per run"); vs D10 and the Budget row (100 per member,
24 answered needs per lead tree). Security row N3 and "State in Cloudfield"
("`delegate_replies`") vs Enforcement (`delegate_actions` with states).

Scenario: PR 2.3's builder reads the Security table and caps each run at 10
wakes; PR 2.1 builds `delegate_actions`; the security pass checks the A7 row
against code that follows D10. One of them is wrong in the merged code.
Fix: update both rows and the name.

## F6 (should fix) The push hold ignores the question's deadline

Section: R2 Pushes ("waits out the batch window plus the turn limit");
Coalescing (batch closes "at least 2 minutes before the earliest deadline").

Scenario: grant covers an own run; a lead asks `soon`, deadline 5 min. In R1
the person is pushed at once. In R2 the push is held 10 + 10 minutes; the
batch closes at 3 min, the turn declines (or fails to start), and the push
arrives about 15 minutes after the default was taken. A person with the
Assistant on learns later than with it off. Fix: the hold ends at the earlier
of the turn's end and the deadline minus 2 minutes; a covered question the
turn did not answer pushes when the turn ends.

## F7 (note) R3 still relies on knowledge-layer handoffs

Section: R3 Objectives ("launches a successor with the failed run's handoff
(knowledge layer)"; "read live from runs, questions and handoffs"); state
pack ("open handoffs they touch (R3)"). R3K says "nothing in R1-R3 needs
it" and PR 3.4 builds the replacement brief from branch, evidence and
criteria. Fix: align the Objectives paragraph and the state pack with 3.4.

## F8 (note) "Reports again" closes every no-default question, not only needs-input

Section: R1 Rules ("A question with no default (every `needs-input` report)
... stays open until ... the run reports again").

Scenario: a lead puts a question without a default in a `waiting` report's
`questions` field (nothing requires a default there), then reports
`answered` after mail: the question leaves Needs you unanswered. Fix: require
a default for `ask --owner` and report questions, or limit the rule to
questions from `needs-input`.

## F9 (note) The `act.launch` paragraph splits the capability table

Section: Grants. The paragraph sits between table rows; the `conditional`
and `restricted` rows after it have no header row and render as pipe text,
so the restricted list is no longer in the table. Fix: move the paragraph
below the table.

## F10 (note) R2 release row promises connector access the Surfaces table withholds

Releases R2 "Without the Assistant": "grants ... and the activity history work
for people and connectors"; Surfaces: activity "not offered" to connectors,
grant read in R3. Fix: correct the release row.

## F11 (note) A delegated run's queued subsession starts after a revoke

Section: Grants, `act.launch` binding ("no waiting launch"); Member-wide cap
(child start queues). `internal/children/dispatch.go:233-240` keeps a child
waiting for room up to 24 h and starts it without a new authority check.
Scenario: a run launched under a grant calls `child.start` (passes
`grant.Decide`), the server has no room, the person revokes the grant, the
child starts at 06:00. Fix: refuse, not queue, a capacity-refused
`child.start` from a run with `launched_by` a grant, or run `grant.Decide`
again at dequeue.

## F12 (note) Check need keys dedupe a second flap at the same head

Section: need_key `check:<repo>#<n>@<sha>:<check>:<conclusion>`; R4 armed
merge "re-evaluated on every relevant transition".
Scenario (R4): check Y fails, is rerun green, fails again, is rerun green at
the same head; the second failure and second success hit existing keys and
make no event. If the armed merge is driven by `member_events`, it is never
re-evaluated after the final green. Fix: drive armed merges from the watch's
`moved` snapshots (`internal/watch/pr_source.go:263-264`), not from
deduplicated events, or add the check run id to the key.

## Closed

- B1 needs-input with no default: no deadline, no D6, not in Went ahead.
- B2: R3K split and gated; sister plan exists as draft PR #1814 (residue in F7).
- S1 cap off after upgrade, with the #1758 count.
- S2 kind `ask` with its own branch; `answer_id` reused.
- S3 `audit.list` stated as refused; R3 budget raise in D12.
- S4 Use the Assistant switch in PR 2.3.
- S5 digest = existing 30-minute batch (`docs/networking.md:358`); brief in PR 2.4.
- S6 `answered_late` transition.
- S7 per lead tree budget (stale rows in F5).
- S8 turns serialised in one queue.
- S9 connector column in the composition table.
- N1 Android 15 minutes; N2 docs PRs 3.5, K.4, 4.5; N3 re-replay named.
- Security S1 dashboard fallback dropped, token per turn (mechanism broken, F1); S2 in_person refused to connectors and the Assistant, `control` for blocking, connector id in `answered_by`; S3 recipient resolved (index residue F3); S4 parked actions; S5 coord and memory in the chain, R2 gap stated; S6 guide line and reply line; S7 narrow per field; S8 only sessions ask; S9 lead-tree count, third defaulted question to digest; S10 Revert and widening push.
- omp: queued launch replays (closed for launches; children in F11); launch extras and tier bound; close-as-merged shown as an assertion; GitHub effects `intended/uncertain`; one row per run (but F2); stale recipient; prose questions stated; connector answers recorded with client; sudo pushes at once (deadline residue F6); same-head rerun observation (residue F12); Handled with the Assistant off; Android minimum; native timers (mechanism tied to F1); 3.4 no longer depends on the resolver.
