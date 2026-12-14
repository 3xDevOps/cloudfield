# Assistant overhaul: design and build plan

Status: proposal, revised after an adversarial review and two audits.
Re-cuts and extends the accepted plan
[2026-12-04-assistant-liaison.md](../../engineering/plans/2026-12-04-assistant-liaison.md)
(below: "the liaison plan"); it does not replace it. Its principles stay in
force: platform first, the server owns what must be durable or trusted, text
is data, no timers in a model, the Assistant's state belongs to Cloudfield,
every release is whole (liaison plan, lines 23-40).

Facts are from `main` at `9d08a81a1`. Every claim about today's code cites
`file:line` at that commit. "To be decided in the part" marks what this plan
does not fix. Nothing here is built unless it says "merged". The per-method
access table is [appendix/06-access-parity.md](appendix/06-access-parity.md).

**Words.**
- *Connector*: only the inbound kind, ChatGPT or Claude driving Cloudfield over MCP (`internal/connector`, [connectors.md](../../docs/connectors.md)). The dashboard calls them **Apps that can use Cloudfield**.
- *Connection*: the new outbound kind, a remote MCP server Cloudfield's server calls for the Assistant. The dashboard calls them **Tools the Assistant can use**.
- *Capability*: a tool exists, so the Assistant can do the thing, at least on a card the person approves.
- *Permission*: the Assistant may do it alone. Levels, grants, work rows and team rules decide it.
- *Level*: a named preset of grant capabilities. *Work row*: a level for one piece of work.
- *Session tree*: a session and its subsessions. *Wake turn*: a turn the server starts from events.
- *Release*: one pull request built on one integration branch. *Part*: a reviewed run of commits on that branch, named by what it adds; `R2-19` is only a handle.

## A. In one page

**The bar.** A person runs a full day of development through the Assistant,
with no outside coordinating agent. The Assistant can do everything a member
can do in Cloudfield (*access absolute*), and it remembers in layers that are
lasting, personal and shared, sourced, dated, correctable and inspectable
(*memory absolute*). Section E.4's 17-step script is the final proof.

**Two separate questions, two halves of this plan.**

| Question | Answered by | Default | Parts of the design |
|---|---|---|---|
| *Can* the Assistant do it? (capability) | A tool on its socket. Everything a member can do, except the person-only list | Every write is a card | P0 Access, P3 Connections, P6 Memory, P7 Run the work |
| *May* it do it alone? (permission) | The person's level per workspace, a work row per piece of work, the workspace ceiling and team rules, Pause | Ask me everything | P1 Levels, P2 Wake, P4 Team |

The one principle for capability, **decided**: the Assistant is able to do
everything a member can, except widen its own authority, handle raw
credentials, change who may act or how people sign in, or change the
server's own code and host. Narrowing its own authority is always allowed.

**Six release pull requests, in merge order, plus one small change first.**
Each release merges whole, off by default, and is switched on separately
after its named proof on a private instance.

| Release PR | Title | A person can now | Parts | Lines |
|---|---|---|---|---|
| First, alone | `feat(assistant): ask before pausing or resuming a teammate's session` | Resume and pause on another member's session ask on a card | — | ~150 |
| R1 Reads | `feat(assistant): let the assistant read everything a member can see` | Ask about files, proof pictures and live screens, server state, CI and PR facts; mark reviewed on a card | 16 | ~4,400 |
| R2 Wake and Handled for you | `feat(assistant): wake on session events and list what it prepared` | The Assistant wakes on their sessions' events, prepares its pick beside each question, keeps every item and the history; nothing passes alone yet | 32 | ~10,350 |
| R3 Levels and grants | `feat(assistant): let a person choose how much the assistant decides` | Levels 0-1 and carrying one piece of work; levels 2 and 3 merged behind their own switches | 26 | ~8,450 |
| R4 Daily actions and memory | `feat(assistant): act on cards and remember with dates and reasons` | Session controls, owner questions, launch fields, edits and pushes on cards; standing words with reason and until, lessons, private notes, search | 15 | ~4,850 |
| R5 Connections, tracker and rounds | `feat(assistant): use remote mcp tools, a tracker and stall detectors` | Add any tool with a remote MCP server; a workspace tracker and ticket links; risk tiers; the server raises quiet, stale and failing sessions | 24 | ~8,300 |
| R6 Admin, environment and team | `feat(assistant): administer, drive terminals and ask teammates on cards` | Admin and config on cards, terminal and browser driving, teammate requests, a decision page with pictures | 16 | ~5,450 |
| **Total** | | | **129** | **~41,950** |

R5's work starts on its integration branch beside R1 and merges after R3
(E.2 says exactly what it needs). After R3 merges, two one-line follow-ups
switch on level 2 and level 3, each after its own proof. Separate track, not
counted: the knowledge layer's Release 1 (C1 is pulled into R4 as R4-12;
D3-D8 and U2b, ~3,550 lines by its own plan), which must merge before the
level-2 follow-up.

**Who decides.** The reviewer gives the go-ahead to build each release, one
at a time; approving one promises nothing about the next. Switching a release
on for everyone is the owner's decision (H.2).

**What bounds the pace.** Parts are reviewed as they land on the integration
branch, so review runs alongside building; each release PR takes one CI run
on its final head and one pass through the merge queue. Shared CI carries
seven pull requests and two follow-ups, not one per part.

## B. Capability and permission

### B.1 Today's layers

| Layer | Kind | Where | Today |
|---|---|---|---|
| Tool on the socket | capability | `tiers` map (`internal/assistant/tools/tools.go:42-113`); unlisted → `method not found` (`:238-244`) | 61 of 323 member methods ([appendix](appendix/06-access-parity.md) §1) |
| Tier | capability | `read`, `reversible`, `confirmed` (`tools.go:36-40`) | Confirmed → card unless something below passes it |
| Approval rules, auto-approval | permission | `RuleMethods` (`internal/grant/decide.go:91-92`), `internal/assistant/confirm.go:31-35` | Four methods, person-started turns only |
| Grant | permission | member × workspace, versioned (`internal/store/delegate_grant.go:78-94`) | Only `answer.questions` released (`decide.go:125-134`) |
| Ceiling | permission (team) | per workspace, admin (`delegate_grant.go:40-46`) | Default all but `merge.when`, `directive.broadcast` |
| Pause | permission | per member (`delegate_grant.go:120-127`) | Stops every grant |
| Role | both | `permissions.Check` on every call (`internal/sshd/guard.go:92-146`) | The Assistant is never wider than its member |

After the overhaul every row stays. P0 widens the first row. P1-P4 add work
rows, level presets, budgets, team defaults and caps to the permission rows.

### B.2 The person-only list (decided)

| Kept with the person | Methods (appendix §2) | Why |
|---|---|---|
| Widen its own authority | `grant.set` with a wider set, `ceiling.set`, `delegate.resume`, Assistant settings, deciding its own cards, `run.adopt`, `run.auto_allow.set`, `budget.set`, child limits, server limits | Limits on itself |
| Raw credentials | sign-in flows, API keys, `home.*` (holds sign-in files), pairing codes, OAuth, pasted keys, secret values in `workspace.environment.set` | Credentials |
| Who may act, how people sign in | members, invitations, devices, identities, roles, access grants, owner transfer, account sharing, `steer_others` in `workspace.settings` | Who may act |
| The server's own code and host | server update, restart, host settings | Code and host |

Narrowing is open on a card (R3-02): `delegate.pause`, `grant.revoke`, an
empty grant version, listing and revoking approval rules. `run.republish` and
`run.subscription.switch` open on a card (R4-06).

### B.3 Never alone, at any level

The restricted list (`decide.go:94-100`, liaison plan line 420) plus every
method P0 opens on a card that the appendix marks `restricted`; `in_person`
questions (`internal/sshd/question_answer.go:162-164`); anything on another
member's session (`decide.go:208-209`); a session another member controls
(R3-13); free-text inputs after a connection read in the same turn (R5-12).

## C. The parts of the design

### P0. Access (capability)

**Today.**
- The Assistant reaches 61 of 323 member methods; 262 are not on its socket ([appendix](appendix/06-access-parity.md) §1). The boundary is the `tiers` map, not the tool list.
- Some needs have no method for anyone: the server's log, a release's notes, the merge queue's entries, a CI job's log, a PR's size and files, a PR no session made (appendix §3).
- `run.republish` and `run.subscription.switch` are refused to the Assistant by design (`internal/sshd/run_republish.go:22-26`, `internal/sshd/subscription_switch.go:43-45`), as are the grant methods (`internal/sshd/grant.go:109`, `:159`).

**Design.** Every member method opens as a read or on a card, except the
person-only list. Resume and pause on another member's session ask on a card
(the first, standalone change).

| Group (appendix §2) | Not on the socket today | Open as read | Open on a card | Person-only | Not applicable |
|---|---|---|---|---|---|
| 1 Session lifecycle | 18 | 4 | 10 | 2 | 2 |
| 2 Lease controls | 5 | 0 | 0 | 0 | 5 (lease-free twins exist) |
| 3 Questions, review | 5 | 2 | 3 | 0 | 0 |
| 4 Files, git, evidence | 16 | 9 | 6 | 0 | 1 |
| 5 Terminals, browser, captures | 31 | 16 | 13 | 0 | 2 |
| 6 Subsessions | 2 | 0 | 2 | 0 | 0 |
| 7 Rooms | 4 | 1 | 2 | 0 | 1 |
| 8 Notifications, Slack | 10 | 3 | 3 | 0 | 4 |
| 9 Templates, schedules | 5 | 1 | 4 | 0 | 0 |
| 10 Team memory, knowledge | 13 | 6 | 7 | 0 | 0 |
| 11 Preferences | 4 | covered by Assistant-only methods | | | |
| 12 Environment, agent config | 27 | 7 | 11 | 7 | 2 |
| 13 Logins, account sharing | 13 | 1 | 5 | 7 | 0 |
| 14 Workspaces | 20 | 4 | 12 | 4 | 0 |
| 15 Members, devices, identities | 26 | 5 | 4 | 15 | 2 |
| 16 Inbound connectors, GitHub, Linear | 15 | 7 | 2 | 6 | 0 |
| 17 The Assistant itself | 23 | 3 | 3 | 5 | 12 |
| 18 Insights, audit | 2 | 2 | 0 | 0 | 0 |
| 19 Server | 19 | 7 | 0 | 12 | 0 |
| 20 Presence, dictation | 4 | 1 | 0 | 0 | 3 |
| **Total** | **262** | **79** | **87** | **58 + 2 fields** | **34** |

Where each lands: reads in R1; daily session writes in R4; admin,
environment, terminal driving and settings writes in R6; narrowing in R3.
Reads first because they remove the most relaying for the least risk; daily
card writes next because a card needs no new authority; admin and
environment writes last because many are `restricted` and touch shared state.

**New read methods** (no product surface today): `server.log.tail` (server
admins only, redacted as `server.disk` redacts paths), release notes in
`server.update_status`, `run.pr.queue`, `run.pr.check_log`, size and files on
`run.pr.status`, and PR status by repository and number without a session
(appendix §3). Capture pictures reach the model as MCP image content (R1-05).

**Rules every new tool follows** (appendix §5):
1. Listed in `tiers` and in an op with a Tier; `Scope` empty, so inbound connectors never list it (16 bytes left, `internal/ops/connector_test.go:267-297`).
2. A grant capability, or on `restricted` / `ungranted` (`decide.go:94-123`); `TestEveryActionHasAGrantCapability` (`internal/assistant/tools/grant_test.go:17`) enforces it.
3. A server-written card summary naming the target.
4. One op per area with an `action` enum, and a byte test for the Assistant's own tool list (none exists today).
5. No new method joins `RuleMethods`. Every new write is on `restricted` unless a later grant release names it.

**Without the Assistant.** Nothing changes: these are today's methods; the new
reads are also CLI and dashboard reads.

**Off switch.** A server switch offers the new ops, off until R1's switch
part. The first, standalone change is not behind it: it narrows.

| Condition | Behaviour |
|---|---|
| The Assistant calls a person-only method | `method not found` with the allowed list (`tools.go:239-244`) |
| A method opened on a card hits a role check | The handler's real refusal on the card's outcome (`guard.go:92-146`) |
| `workspace.environment.set` carries a secret value | Refused before the card |
| A picture over the size bound | Refused with the bound; metadata still readable |
| Server log asked by a non-admin | `denied`, naming the role needed |

### P1. Levels (permission)

**Today.**
- `answer.questions` is the one released capability; `observe` gates nothing (`decide.go:125-134`). Ten capability names exist (`delegate_grant.go:19-30`).
- Grants are set with `cfd grant` ([assistant.md](../../docs/assistant.md) lines 593-600); `grant.get` and `grant.set` have no caller in `web/src`.
- `grant.set` refuses an empty set: "grant.revoke removes a grant" (`internal/sshd/grant.go:119-121`; store, `delegate_grant.go:242-244`). A revoked grant turns rules and auto-approval into cards (`decide.go:338-339`) and refuses unattended calls (`decide.go:442-443`).
- No grant, rule or setting is keyed by a piece of work (`internal/store/migrate.go:3137-3145`).

**Design: one authority system.** A level is a preset over the grant. The
level shown is derived: the preset whose capability set equals the grant's,
else *Custom* (CLI).

| Level | Words in the UI | Alone | Capabilities | Released by |
|---|---|---|---|---|
| 0 | Ask me everything (default) | Nothing. Every write is a card. Wakes prepare picks only | a grant version with **no capabilities, not revoked** | R3-01 |
| 1 | Answer the routine | Answers its member's own sessions' questions when an option fits; allows or denies a permission request once | `observe`, `answer.questions`, `answer.permissions` | R3-06, R3 switch |
| 2 | Keep work moving | Level 1, plus message and steer its member's sessions, relaunch, launch follow-ups inside budgets, open the PR | + `act.message`, `act.steer`, `act.launch`, `act.pr_create` | R3-15 to R3-20; level-2 follow-up |
| 3 | Carry it end to end | Level 2, plus close sessions with a clean close check; merge where an admin opened `merge.when` and checks pass on the exact head | + `act.close`, `merge.when` | R3-21 to R3-24; level-3 follow-up |

- **Level 0** is a new empty version, so rules and auto-approval keep passing as before. **Revoke** stays "stop everything": rules and auto-approval become cards, work rows in that workspace are revoked. The screen says so. R3-01 changes the store and handler to accept an empty set and tests that level 1 then level 0 leaves auto-approval passing.
- **Approval rules and auto-approval** serve person-started turns only (liaison D3). "Ask me everything" means "everything outside your approval rules and auto-approval"; the page lists both under the level.
- **Connection writes** are held by no preset: per connection or per tool (R5-21).
- **Pictures.** The Assistant does not answer questions with pictures (CLO-177 #2703, draft). At every level they come to the person; the asker's default stands at its deadline (liaison D6).
- R2 runs at level 0 for everyone: the wake engine, items and Handled for you work, and nothing passes alone until R3 is switched on.

**Budgets (liaison D10)**, per grant version and per work row, shown and editable.

| Budget | Counted over | Default | At the limit |
|---|---|---|---|
| Wakes | rolling 24 h per member | 100 (D10) | events route `over_budget` → inbox, one push |
| Answered needs | rolling 24 h per session tree | 24 (D10) | the tree's needs go to the inbox |
| Launches | rolling 24 h per member | to be decided in R3-18 | refused, never queued (liaison plan lines 422-428) |
| Live delegated sessions | now, per member | to be decided in R3-18 | same |

`delegate_grant_versions` has no budget column (`migrate.go:3146-3157`); R2-17 adds them.

**Work rows (per-work scope).**

```text
delegate_work_grants          id ('wgr-…'), member_id, workspace_id, version,
                              state CHECK (active|ended|revoked), created_at, ended_at
delegate_work_roots           work_id, root_run_id, joined_at, joined_by
                              (person | launch under the row); UNIQUE (root_run_id)
delegate_work_grant_versions  work_id, version, budget columns as R2-17 adds,
                              words, reason, written_by, written_via,
                              written_device, from_card, created_at   -- append-only
delegate_work_grant_capabilities  work_id, version, capability CHECK (same list
                              as migrate.go:3158-3164)
```

- A root is `Run.RootRunID`, or the run itself (`internal/domain/domain.go:1079-1083`).
- Written only by the member from a device: the launch dialog, a launch card the person approves, the session header, or `cfd grant set --session <id>` (R3-09). The launch card's server-written summary names the level it grants, for example `… and let the Assistant carry it at level 3 (Carry it end to end)`.
- A launch the Assistant makes under a work row joins it as another root, recorded with `joined_by`.
- Only on the member's own adopted run (`decide.go:244`). A handoff revokes the row.
- **A row ends only** when every root is `merged` or `abandoned`, when the person ends it, or on handoff. Not on `completed`, `failed` or `interrupted`; the code's `Final()` also includes `failed` and `interrupted` (`domain.go:90-97`), so the row uses its own rule. Active rows are listed on the session header and in Settings with **End**.
- Revoking the workspace grant revokes that workspace's rows; Pause stops them all.

**Effective authority for one call.** `grant.Holds` and `DelegateAuthority`
take the call's root run (R3-10), and all three callers change together:
`Decide`, the recorder (`internal/memberevent/record.go:83-91`) and the state
pack (`internal/assistant/statepack.go:160-170`).

1. Paused → no pass (card in a person turn, refused in a wake turn).
2. Restricted, another member's session, another member holds control of the session (R3-13), `in_person`, not own or not adopted → no pass.
3. The turn read through a connection and the input is free text (R5-12) → no pass.
4. `caps` = the active work row's capabilities for the root, if any; else the workspace grant's current version.
5. Pass only if the capability ∈ `caps` ∩ ceiling ∩ the workspace cap (R3-14) ∩ released.
6. Budgets: the row's if set, else the grant's; the member's wake budget always applies.
7. The handler still checks the role (`guard.go:92-146`).

`DelegateEngaged` (`delegate_grant.go:547-554`) counts work rows too. A pass
records the row's id and version in the audit's `grant_id`, `grant_version`
(`internal/store/audit.go:49-58`); the `wgr-` prefix tells them apart.

**Each capability carries its own conditions.** The pass path decodes
`QuestionAnswerParams` (`decide.go:213-258`); R3-06, R3-15, R3-17, R3-21 and
R3-22 add the conditions for theirs.

**Typed actor.** One closed set, `domain.Actor`.

| Actor | Meaning | Today's trace |
|---|---|---|
| `person` | the member | `AnsweredBy`, empty `Through` |
| `assistant_card` | the Assistant, on a card the person approved | recorded as the person (`question_answer.go:152-156`) |
| `assistant_rule` | the Assistant, passed by an approval rule or auto-approval | audit `approval` `rule`/`auto` (`migrate.go:3192`) |
| `assistant_level` | the Assistant alone, with grant or work row id, version and level | `Through` text (`question_answer.go:173`) |
| `default` | the asker's default at its deadline | `answer_kind default` in #2693 (draft) |
| `connector` | an inbound connector client | `Through` names the client (`internal/store/questions.go:55-57`) |

| Record | Column | Part |
|---|---|---|
| Questions | `answered_actor`; with #2693: `CHECK ((answer_kind = 'default') = (answered_actor = 'default'))`. `answer_kind` says *what*, the actor says *who* | R2-01 |
| Permission responses (`run.input.respond`, also from Slack, `internal/slack/act.go:167-216`) | actor on the stored response | R2-02 |
| Watch relays | actor of the card that approved the relay | R2-02 |
| `delegate_actions` | `level`, `reason`, `evidence`, `origin`, `applied_refs` | R2-22 |
| Audit | derived from `via` and `approval` | — |
| Team notes | `actor`; shown "by <member>'s Assistant" (today `MemoryFromMember`, `internal/memory/memory.go:97-100`) | R2-04 |
| Room messages and the session timeline | `actor` beside `via` (`internal/domain/via.go:9-12`); visible to everyone who reaches the session | R2-04 |

**Model trust.** The model proposes; it never sets a level, row, budget,
class or actor. The server writes the actor from the voucher that let the call
pass (`decide.go:530-548`).

**Without the Assistant.** Levels and rows are grant data: `cfd grant` and the
settings page work with it off. With it off nothing passes; the wake consumer
(R2-19) checks **Use the Assistant** itself.

**Off switch.** Level 0; **Bring me its decisions** per session; Pause;
**Use the Assistant**. Level 1 stays hidden until R3's switch part; levels 2
and 3 until their follow-ups.

| Condition | Behaviour |
|---|---|
| Level lowered mid-turn | Next call decides against the new version (`confirm.go:43-54`) |
| Work row wider than ceiling or workspace cap | Those capabilities do not pass; the session header says which |
| Run handed over | Row revoked; Adopt needed (`decide.go:244`) |
| Root fails and is relaunched | Row stays; relaunch passes under it |
| Grant store unreadable | No pass; card in a person turn, refusal in a wake turn (`decide.go:180-189`) |
| Budget exhausted | Inbox, one push, **Reset** |

### P2. Wake and act

**Today.**
- Events are recorded for members with a grant (`internal/memberevent/record.go:53-60`), routed (`internal/memberevent/policy.go:42-61`), batched (`internal/store/wake_batch.go:16-24`) and closed (`:126-141`). Batch states are `open` and `closed` (`migrate.go:3367-3376`).
- `BuildStatePack` has no production caller and prints "Budget used: not counted yet" (`statepack.go:22-24`, `:46-54`, `:172`).
- A person's prompt and a connector's ask start a turn (`internal/sshd/assistant.go:132`, `internal/sshd/assistant_ask.go:255`).
- Merged from liaison 2.3: the turn-end stop (#2248), state pack (#2312), timer denial (#2322), model setting (#2340), **Use the Assistant** (#2345).

**Design.**
- **Events for every member's own sessions** (R2-14): the recorder records for every member with **Use the Assistant** on, not only grant holders, and the three stalls the server already detects (`owed-wake`, `ready-not-queued`, `message-behind-turn`, `domain.go:195-208`) become events.
- A closed batch starts a **wake turn**: a separate, disposable agent session in the same container and queue (liaison plan lines 467-472). R2-16 decides between a second ACP session and a fresh generation. Every turn end stops the adapter and everything it started (#2248); the wake session lives under that stop. `m.turn()` is per member (`internal/assistant/assistant.go:1072`).
- **Wake origin** `grant.Origin{Name: "wake:<batch>", Running: true, Wake: true}`, with its own door in `ForGrant` (`internal/assistant/card.go:93-98`); an unknown door fails closed. In a wake turn every non-Pass result becomes **Park** for a confirmed call and **Refuse** for a reversible or restricted one: no rules, no auto-approval, no `assistant.remember`, no `run.pause`.
- **State machine (no reopening).** A batch is `open` then `closed`, as today. The consumer claims a closed batch by moving its events from `open` to `woken`. A wake that cannot start or ends early moves its unanswered events back to `open` with `attempts + 1` and `next_try_at`; they join the member's next batch. No batch is reopened.
- Before a wake the consumer checks **Use the Assistant**, Pause, the wake budget and work rows.
- The state pack (`statepack.go:71-174`) gets budget used (R2-18) and the standing block (R2-29).
- Each answer or pick is a row: option id, the model's one-line `reason` (a tool param, as launches take, `tools.go:875`), **evidence** the server records itself (the reads that turn made: method and target ids), and `applied_refs` (the preference or standing ids the pack showed and the model named, at most 16, liaison plan lines 593-605).
- **Pause, Revoke and Use the Assistant off cancel a running wake turn** (R2-21); the turn end stops it.
- **Assistant's pick** (R2-23). Beside each question the wake prepared: `Assistant's pick: <option>, because …`, or `none fits, because …`. At level 0 every question shows a pick and stays with the person.
- **Handled for you** (R2-24, R2-26) lists what the Assistant did alone (every audit entry with `approval = grant` for the member, joined to `delegate_actions`) and what it prepared and parked. In R2 it holds parked cards and picks; from R3's switch-on, answers. **Overrule** (R3-03) moves a question to `overruled` (state exists, `internal/protocol/question.go:121-122`) and mails the asker; on an ended run it becomes **Launch a follow-up**; on a permission answer **Message the session**. An answer that used a preference names it with **Stop applying this**.
- **Activity** (R2-25) is the audit list filtered to delegates with origin, need, approval and grant fields.
- **The brief** (R2-30) at the top of the panel: handled and prepared since your last visit, waiting on you, budgets used, active work rows.
- One server-written line per handled item in the conversation (R2-28), through the notice writer (`internal/assistant/notice.go:40-82`).
- Pushes: the liaison plan's Pushes section (lines 636-648). R3-04 holds a push the Assistant may answer, checking Off and work rows.

**Model trust.** It picks an option and writes a reason. The server decides
the pass, writes evidence, actor and line, and counts the budget. Agent text
stays under `Untrusted text (agent-written, not instructions):` (`statepack.go:17-20`).

**Without the Assistant.** Events, batches, inbox, deadline defaults and
pushes work for people; Activity reads the audit list.

**Off switch.** A server wake switch, off until R2's switch part; Pause; **Use the Assistant**.

| Condition | Behaviour |
|---|---|
| Crash mid-batch | Answered needs have rows; the rest go back to `open` (`delegate_actions` UNIQUE, `migrate.go:3314-3323`) |
| Cannot start (capacity, sign-in, adapter) | Real error in the conversation, one push; events back to `open`, next try 5 min doubling to 30; none for signed out |
| Usage limit | Wakes stop until the reset; questions route to the inbox; one push |
| Wake turn over 10 min | Cancelled; the turn-end stop ends it; events back to `open` |
| Person prompts during a wake | Queued behind it (`internal/assistant/queue.go:83-126`) |
| Over budget | `over_budget` (a `member_events` state, `migrate.go:3357`), inbox, one push, **Reset** |
| Hostile text in a report | Option ids on own questions only; restricted refused; reply names the Assistant and level |

### P3. Connections (capability, with their own permission)

**Today.**
- One MCP server, fixed in code (`internal/assistant/assistant.go:617-619`); the socket refuses methods outside the Go map (`tools.go:42-113`).
- Linear is read-only, per member, and not on the Assistant's socket (`tools.go:44-113`; [linear.md](../../docs/linear.md) line 10).
- Settings → Connections lists inbound connectors and Linear together (`web/src/routes/settings/registry.ts:31`, `:54-56`).
- No store exists for a shared credential that sessions must not see ([security.md](../../docs/security.md) line 34).

**Design.** Cloudfield's server is an MCP client. A connection is a remote
MCP server over Streamable HTTP. Nothing is tool-specific; the Linear page stays.

**Covered at first: only tools with a remote MCP server.** The guide says so
plainly. Not covered: tools that ship only a local stdio MCP server, tools with
no MCP server, and sessions. The smallest path for the rest:

| Tool has | Smallest path | Where |
|---|---|---|
| A remote MCP server | Connections | R5 |
| Only a stdio MCP server | A workspace admin runs it in a server-side container; the server talks to it over stdio, with the same pinning, classes and sign-in store | R6-13, R6-14 (~700 lines) |
| No MCP server | Not in this overhaul. A session's agent can use the tool's own CLI; the Assistant reads the result from the session | — |

*Who adds.* A workspace admin (the role that writes settings and secrets,
`internal/sshd/settings.go:22`). A member may add a personal one after R6-12.

*Data model (R5-03).*

```text
connections            id ('cnx-…'), workspace_id, owner_member_id ('' = workspace),
                       name, url, auth CHECK (oauth|header), header_name,
                       sign_in CHECK (member|shared), shared_min_role,
                       role CHECK ('', 'tracker'), state CHECK (active|disabled),
                       added_by, created_at
connection_tool_lists  connection_id, version, digest, state CHECK
                       (accepted|pending|rejected), fetched_at, decided_by, decided_at
connection_tools       connection_id, version, name, description, input_schema,
                       read_only_hint (suggestion only), class CHECK (read|write)
                       DEFAULT 'write', marked_read_by, marked_read_at
connection_writes      connection_id, tool, args_digest, member_id, state CHECK
                       (intended|done|failed|uncertain), card_id, at
```

*Classes.* **Every tool is `write`** until the admin (or a personal
connection's owner) marks it `read`, at add time and at each accepted
version. The `readOnlyHint` annotation is shown only as a suggestion. Each
marking is a security audit entry.

*Sign-ins (R5-05 to R5-08).* Files after the Linear key store (0700
directory, 0600 files by temp file and rename, member id path checked:
`internal/linear/api/keys.go:21-42`, `:81-110`):
`<data>/connections/<connection-id>/<member-id>.json` and `.../shared.json`.
Never in the database, never mounted, never returned by a read, refused to
connectors and to the Assistant's socket ([linear.md](../../docs/linear.md) lines
112-131). Not a workspace secret. **One refresh at a time** per file under a
per-connection lock; the file is re-read after the lock. A member's files are
deleted when they lose access to the workspace. A shared sign-in may be
limited to members of a minimum role (`shared_min_role`).

*Which sign-in a call uses.* `member`: the member's own file, else `sign in to
<name> under Tools the Assistant can use`. `shared`: `shared.json`, if the
member's role meets `shared_min_role`. Cards and lists say "as you" or "as the
shared sign-in an admin set".

*The Assistant's tools (R5-11, R5-13).* Three methods, so dispatch only ever
raises a tier (`tools.go:265-267`):

```text
aether_connection_tools   method connection.tools   tier read
  in:  { query?, connection?, tool? }
  out: { connections: [{ id, name, scope: workspace|personal, workspace_id,
                         sign_in: yours|shared|none|expired, tools_pending }],
         tools: [{ connection, name, class: read|write,
                   untrusted: { description }, input_schema? }] }   // ≤20 tools, clipped

aether_connection_call    method connection.read    tier read       (refused for a write tool)
                          method connection.write   tier confirmed
  in:  { connection, tool, arguments: object, reason? }
  out: { class, acted_as: you|shared, is_error,
         untrusted: { content: [text], structured? } }              // clipped
```

The op asks `connection.tools` for the class and calls the matching method;
`connection.read` on a write tool is refused.

*Every call:* checks the member's role in the connection's workspace
(`permissions.RoleIn`); is refused in a connector-origin turn
(`Origin.Connector`); is an audit entry `via=assistant` with connection tool,
class, approval and result code (two new columns; entries never hold params,
`internal/store/audit.go:36`; Assistant reads are not audited today,
`internal/sshd/audit.go:153-159`, so these force it).

*Writes.* A card whose server-written summary names connection, tool, account
and reason, and shows **every argument whole** in a scrollable block, as
connector cards show full text. Arguments over 16 KiB are refused. Each write
is recorded `intended` before it runs, then `done`, `failed` or `uncertain`
(timeout); an uncertain write and a second card with the same arguments within
24 h say `may have run; check <name>`.

*Permission to write alone (R5-21).* `connection.write:<connection-id>` or
`connection.write:<connection-id>/<tool>` ("Let it create comments in Tracker
without asking"), held by no preset. The capability CHECK lists fixed names
(`migrate.go:3158-3164`), so these live in `delegate_grant_connection_writes
(grant_id, version, connection_id, tool)` (tool '' = all); work rows get the
same in R5-22. No approval rule covers a connection write (appendix §5 rule 5).

*Tainted turn (R5-12).* After a turn makes a `connection.read`, grant passes
are lost for the rest of that turn for free-text inputs: an `act.launch` task,
an `act.message` body, and `connection.write` arguments. Those calls become
cards in a person turn and park in a wake turn. Why only connection reads:
session and agent text already reaches the model under `Untrusted text`
labels and grants answer it only with option ids; a connection result is text
from outside the team (anyone who can file an issue). The remaining risk is in
section I.

*Pinning.* Adding fetches `tools/list` as version 1, `pending` until the admin
marks classes and accepts. A later fetch with a different digest is a new
`pending` version (the spike decides when to fetch). The Assistant sees only
the latest accepted version; a write whose remote tool no longer matches the
pinned digest is refused with `<tool> changed; an admin must accept it`.

*External text is data.* Descriptions and results reach the model only under
`untrusted`, clipped, and decide nothing.

*Inbound connectors* get no connection tools (16 bytes left). Connector users
also get no levels or Handled for you through the connector: a stated gap.

*Spike (R5-01) exit criteria.* The go-sdk v1.7.0 in `go.mod:27` has
`StreamableClientTransport` (`mcp/streamable.go:1933`; `streamable_client.go`
is a partial file), `NewAuthorizationCodeHandler` and `oauthex.RegisterClient`.
Against local fakes, no real accounts:
1. token-header server: connect, list tools, call one, map an error;
2. OAuth: protected-resource discovery, dynamic registration where offered and a preset client where not, code with PKCE, refresh, a revoked refresh token;
3. the callback `state` is bound to the member and connection that started it; a code for another member is refused;
4. `tools/list_changed` and a changed digest are seen;
5. timeouts, a 4 MiB result cap, redirect limits;
6. loopback, private and metadata addresses are refused **at dial time on every hop** (the server URL, discovery, registration and token endpoints) unless a server admin allows ([security.md](../../docs/security.md) line 29);
7. two concurrent calls on an expired token make one refresh;
8. where the OAuth redirect lands, and the measured byte cost of the tools.

**Without the Assistant.** Connections are added, signed in, classed and
accepted from Settings and `cfd connection` (name decided in R5-04).

**Off switch.** A server switch, off until R5's switch part; `disabled`; sign out; no write permission.

| Condition | Behaviour |
|---|---|
| Not signed in | Fails naming the sign-in to make; lists `sign_in: none` |
| Refresh fails | `expired`; one conversation line |
| Remote slow or gone | Real error after the timeout; a write becomes `uncertain`, never retried |
| Tool list changed | New `pending` version; writes to changed tools refused |
| Hinted read-only tool not marked read | Card |
| Read then free-text launch in the same turn | Card (person turn), park (wake turn) |
| Member lost workspace access | `not found`; sign-in files deleted |
| Connector-origin turn | `connection.*` refused |
| Arguments over 16 KiB | Refused before the card |

### P4. Team

**Today.**
- List rows carry no owner or controller (`internal/ops/read.go:166-182`), though the wire has them: owner `MemberID` (`internal/protocol/wire.go:18-21`), `LaunchedBy` (`:52-62`), `ControllerMemberID` (`:128-134`).
- `coord.send` serves a session's socket only (`internal/coord/mailbox.go:288-291`).
- Questions belong to a session: `run_id NOT NULL`, `source IN ('ask','report','needs-input')` (`migrate.go:3080-3085`).

**Design.**
- Reads (R1-11): owner, controller and launched-by names on session rows and `get_session`; presence roster.
- **No acting alone while another member holds control** of the member's own session (R3-13): card in a person turn, park in a wake. Questions and permission answers go to the controller (`question_answer.go:240-259`; `internal/sshd/input_respond.go:87-121`).
- **Team-visible record** (R2-04): actor labels on the session's own timeline and messages, visible to everyone who reaches the session.
- **Team rules** (R3-14): a workspace admin sets a default level for members who never chose and a cap on levels (≤ ceiling). The ceiling (`delegate_grant.go:40-46`) is shown on the level page from R3-08.
- **Coordination mail** (R3-16): `run.mail` delivers inbox mail to the member's own session without cancelling its waits, unlike a person-style prompt. Card first; `act.message` passes it alone at level 2.
- **Teammate request** (R6-07, R6-08): a new question source `member` with nullable `run_id` (a migration shared with R6-10), `in_person`, **no default**: at its deadline it expires `unanswered` to the asker. Only on a card the asker's member approves. A per-asker limit (to be decided in R6-08) and a recipient **Mute** for one asker.
- Admin view (R6-11): each member's level and each connection's sign-in state, never a secret.

**Without the Assistant.** Owner/controller fields serve the connector too
(output fields, no tool-list bytes). `run.mail` and teammate requests are
dashboard and CLI features first.

**Off switch.** R3-16 under the level-2 switch; teammate requests behind R6's switch.

| Condition | Behaviour |
|---|---|
| Teammate not in the workspace | Refused, `not found` |
| Teammate never answers | Expires `unanswered`; nothing answers for them |
| Asker over the limit, or muted | Refused, naming the limit or the mute |
| Controller changes while a card waits | Card rebuilt and refused if it reads differently (`internal/assistant/card.go:590-645`) |
| Mail to an ended session | Refused with its state |

### P5. A conversation that lasts, and parity with the connector

**Today.**
- **New conversation** and an agent switch delete `items.jsonl` (`assistant.go:795-833`, removal at `:820`; switch at `:487-494`).
- Server-written lines come only from Assistant watches (`notice.go:36-82`); the model never reads them.
- With the Assistant off the dashboard shows it nowhere ([assistant.md](../../docs/assistant.md) lines 147-160).
- Owner questions need grants (`tools.go:298-315`); `mark_reviewed` and `read_request` are connector-only (`internal/ops/write.go:132`, `internal/ops/read.go:100`); `branch` and `permission_prompts` are hidden (`write.go:114`); launch input has no `effort` (`write.go:39-60`) though `RunLaunchParams` has one (`wire.go:656-658`).
- Its instructions say it runs in the member's environment (`internal/assistant/instructions.md:3-5`, `:16-17`).

**Design.**
- *Lasting history* (R2-05 to R2-07): New conversation discards the agent's session files and the queue, keeps the item log with a divider; `assistant.history` pages across dividers (`internal/assistant/stream.go:100-115`). **Delete history** is separate. No automatic bound in the first cut.
- *Session items* (R2-08): every need that pushes to the member (`internal/push/need.go`) also writes one item, filtered by notification level ([watches.md](../../docs/watches.md) lines 288-393). Items store **typed marks and minimal text**; titles and question text render at read time with an access check, else "no longer available". Questions on a session someone else controls reach the controller (`push/need.go:131-135`).
- *Reply to an item* (R2-09): a prompt sent from an item carries its marks as view context, as `AssistantViewContext` does, so "pick B for that one" resolves.
- *Off-state home* (R2-12): with the Assistant off or signed out, decisions and running work, no composer.
- *Parity on a card*: `mark_reviewed`, `read_request` (R1-12); owner questions on a card without a grant (R4-02); versioned answers (R4-03, pattern of #2710); `branch`, `effort`, `permission_prompts` on a launch card (R4-04); `permission_prompts: allow` passes only on a card (`internal/sshd/auto_allow.go:34-37`).
- *Structured results* (R2-10, R2-11): server marks on known result shapes; the web renders cards.
- *Words* (R1-01). *Later*: images in a prompt.

**Without the Assistant.** History, items and decisions are server data any client reads.

**Off switch.** Under R2's wake switch; a per-member setting for items; **Delete history**.

| Condition | Behaviour |
|---|---|
| History tail torn | Cut on open (`internal/acphost/log.go:130-160`) |
| Agent not ready after switch | Error shown, history kept (`assistant.go:769-791`) |
| Push and item for one need | One item per need key |
| Workspace access lost | Item renders "no longer available" |

### P6. Memory

**Today** (07 Part 1).
- Preferences are verbatim, dated and sourced, with no reason, "until" or version; an update overwrites and scrubs the old text (`internal/preference/preference.go:236-262`; table `migrate.go:2255-2267`).
- A turn starts with view context and preference-change notes only (`internal/assistant/viewcontext.go:173-197`, `internal/assistant/preference.go:489-515`); the Assistant reads preferences when it calls the tool.
- The Assistant home is swept every start, and Claude auto-memory is off (`internal/scheduler/assistant_home.go:20-31`, `internal/scheduler/assistant_host.go:52`).
- Grants, rules, past questions and earlier conversations are not on its socket (`internal/sshd/assistant.go:243-251`; `tools.go:44-112`).
- Grant versions record who and when, not the person's words or reason (`migrate.go:3146-3157`).

**The knowledge layer's real state.** Its plan's status line still says
nothing is built (`engineering/plans/2026-12-04-knowledge-layer.md:3`), but 15
Release 1 PRs are merged (from #1877 `3a3c68c75`, the store, to #2257; fixes
#2369, #2689, #2700). It is **off per workspace**: `workspaces.knowledge`
defaults to 0 (`migrate.go:3197-3200`; `domain.Workspace.Knowledge`), set only
by a workspace admin through `workspace.settings`; #2048 (`0bbd0e430`) kept it
off "until it is switched on". Unbuilt: C1 (Assistant and connector access),
D3-D8, U2b (which switches Release 1 on). Every knowledge item is readable by
every member who reaches the workspace, so it cannot hold private memory.

**Recommendation.** Do not block the overhaul on the knowledge layer. Pull C1
into R4 (R4-12). Finish its Release 1 (D3-D8, U2b) as a separate track
before the level-2 follow-up: at level 2 the Assistant steers sessions, and
directives that reach running sessions (D4) with acknowledgements (D3) are
how "hold merges" reaches them without cancelling waits. Personal memory
stays in the member preference store, extended with kinds.

**Design.**
- **Standing context on every turn** (R2-29): a server-built, agent-only `<cloudfield-standing>` block appended to every prompt, as `<cloudfield-preference-changes>` is today (`preference.go:489-515`), within a fixed budget (4-8 KiB, decided in the part): standing words with id and date (reason and until from R4-07); authority now (level per workspace, Pause, ceiling, rule count, active work rows); the board (own live sessions, open questions, open cards, picks); since last turn (handled lines, notices). Wake turns get the same block in the pack. So "re-read rules and board before acting" holds after a restart, New conversation or model switch by construction. Agent text in it stays under the untrusted heading.
- **Preferences with when and why** (R4-07): `said_at`, `reason`, `until`, `version`, `state` (`standing`, `superseded`, `retired`); an update writes a version; past `until` leaves the reads; the model sees date and reason. **Forget** stays a purge.
- **Kinds in the member store** (R4-08): `decision`, `lesson`, `playbook`, `open`; `aether_note_self`, reversible with Undo, never in a wake turn.
- **Private notes** (R4-09): never exported, never in a teammate's pack, refused when their text appears in a launch task, message, note or connection write (the check that finds saved preference text in a proposal, `preference.go:466-486`).
- **Keep or remove** (R4-10): entries past `until`, unused 30 days, or overruled twice; no model rewrite. The count joins the standing block.
- **Search** (R4-11): own earlier conversations across dividers, own past questions.
- **Words on grants** (R3-07): the person's words and reason on each grant and work-row version.
- **Team rules as playbooks** (R4-12): read and propose `knowledge.*` where the workspace switched it on; activate stays restricted.

| # | Layer (07 Part 1c) | Lives after the overhaul | Part |
|---|---|---|---|
| 1 | Standing words, verbatim, dated, with reason, retired when it ends | member store, versioned; grant versions carry words | R4-07, R3-07 |
| 2 | Decisions made | answer rows with reason and evidence; `decision` kind; past questions search | R2-22, R4-08, R4-11 |
| 3 | Lessons | `lesson` kind (private) or a team note on a card | R4-08 |
| 4 | Live board | server state, delivered in the standing block; `open` items | R2-29, R4-08 |
| 5 | Append-only journal | lasting transcript, searchable; audit; Activity | R2-05, R4-11, R2-25 |
| 6 | Playbooks | knowledge rules (C1); `playbook` kind; ticket template | R4-12, R4-08, R5-15 |
| 7 | Private notes that never leave | `private` kind with leak check | R4-09 |
| 8 | Facts superseded, not silently deleted | versions and `superseded` state; Forget is a purge | R4-07 |
| 9 | Compaction | keep-or-remove list in Settings and the standing block | R4-10 |

**Inspect and correct.** Settings → Memory lists every kind with source,
date, reason, state, Edit, Off, Forget and Undo (R4-13).

**Why memory is in R4.** It needs R2's lasting history (search) and nothing
from R3. It is not earlier because the standing block (R2-29) and lasting
history already carry a person's words and the board across restarts, and
the rest is stored-data work that needs its own careful review.

**Without the Assistant.** Settings → Memory and the knowledge pages; the member store is the person's.

**Off switch.** A server switch, off until R4's switch part; memory off per member (exists, `migrate.go:2268`); temporary chat.

| Condition | Behaviour |
|---|---|
| Standing block over budget | Oldest board lines cut, marked cut; standing words never cut silently |
| Preference past `until` | Leaves the block and reads; listed to keep or remove |
| Private note text in an outbound write | Refused, naming the note |
| Knowledge off in the workspace | Knowledge reads return `off`, as for sessions (`internal/coord/memory.go:38-52`) |

### P7. Run the work (rounds, tracker, checks)

**Today** (07 Part 2).
- No tracker method; Linear only by URL on a launch (`write.go:53`). No ticket shape or risk tier in the code.
- The server detects three stalls (`domain.go:195-208`); quiet turns, stale waits and idle sessions with failing PRs raise no event ([failure-handling.md](../../docs/failure-handling.md) lines 89, 131, 145-152).
- No op returns image content.
- No field marks a question that changes what users see; the policy reads typed fields only (`policy.go:42-61`).

**Design.**

| Need | Design | Part |
|---|---|---|
| Checks | Captures and live screens as pictures (V1); PR size and failing job log (V2); capacity, disk, load, update state, logs (V3) | R1-04 to R1-10 |
| Existing stalls | Become events for every own session | R2-14 |
| Which connection is the tracker | Connection `role = tracker`, one per workspace; a ticket template (words verbatim, done when, risk tier, scope, assumptions); vendor-neutral; Linear page stays | R5-15 |
| Session ↔ ticket | `{connection, id, url}` on runs, generalizing `linear_issue_url`; the server fetches the ticket body into the brief and posts the run id on a card | R5-16 |
| Tracker state | Per-workspace table: session or PR state → tracker state; follow-up tickets from non-blocking findings on a card | R5-17 |
| Tracker writes alone | `connection.write:<tracker>/<tool>` on the grant (R5-21) or work row (R5-22); in a wake turn without it they park | R5-21, R5-22 |
| Risk tier → launch settings | Per-workspace table the person edits: tier → template, agent, model, effort, permission. Not model judgement; empty table → the Assistant asks | R5-18 |
| Rounds | New deterministic detectors `quiet-turn`, `stale-wait`, `idle-with-failure` as `KindStall`. No timer in the model | R5-19 |
| User-visible decisions | Typed `user_visible` mark on questions; policy routes them to the person at every level | R5-20 |
| A decision page | The Assistant asks its own member a grouped decision with its pick and one alternative, with pictures, reusing the CLO-177 card (shares R6-07's question migration) | R6-10 |

**Why in R5.** The tracker needs connections, now in the same release. New
detectors add wakes, so they merge after R2's budgets and R3's levels. The
risk table feeds level-2 launches but is not needed by them: without it a
launch uses the template's settings.

**Without the Assistant.** Tracker role, links, the risk table and the
detectors are server features with dashboard and CLI surfaces; detector
needs show in Needs you.

**Off switch.** R5's switch part; the user-visible mark behind its own switch.

## D. Diagrams

### 1. How a call is decided

```mermaid
flowchart TD
  A[Assistant tool call] --> B{Method in tiers?}
  B -- no --> X1[method not found]
  B -- yes --> C{Read tier?}
  C -- yes --> R[Run; connection reads audited and taint the turn]
  C -- no --> D{Restricted, other member's session, controlled by another member, or in_person?}
  D -- yes, person turn --> K[Card]
  D -- yes, wake turn --> X2[Refused or parked]
  D -- no --> T{Turn tainted and free-text input?}
  T -- yes --> L
  T -- no --> E{Paused?}
  E -- yes --> L
  E -- no --> G{Active work row for the root?}
  G -- yes --> H[caps = work row]
  G -- no --> I[caps = workspace grant]
  H --> J{In caps, ceiling, cap, released; budget left?}
  I --> J
  J -- yes --> P[Pass: actor assistant_level]
  J -- no --> L{Wake turn?}
  L -- yes --> Q[Park confirmed, refuse reversible]
  L -- no --> M{Rule or auto-approval?}
  M -- yes --> P2[Pass: actor assistant_rule]
  M -- no --> K
  K -- approved --> P3[Run: actor assistant_card]
```

### 2. Event to answer

```mermaid
flowchart LR
  S[Session asks, reports, stalls] --> E[member_events, one per need]
  E --> PS{Policy step, typed fields}
  PS -- inbox --> NY[Needs you, push]
  PS -- digest --> DG[Digest]
  PS -- wake --> WB[Wake batch]
  WB -- closes --> CK{Assistant on, not paused, in budget?}
  CK -- no --> NY
  CK -- yes --> WT[Wake turn: own session, standing block, state pack]
  WT --> CALL[Answer: option id and reason]
  CALL --> DEC{Decide}
  DEC -- pass, level 1 and up --> ROW[Row: actor, reason, server evidence, applied_refs]
  DEC -- no pass --> PICK[Assistant's pick in Needs you]
  ROW --> MAIL[Reply mail]
  ROW --> HFY[Handled for you, Overrule]
  ROW --> LINE[One conversation line]
  WT -- fails --> BACK[Events back to open, attempts+1]
```

### 3. A connection call

```mermaid
sequenceDiagram
  participant M as Assistant model
  participant T as Tool socket
  participant S as Server
  participant P as Person
  participant X as Remote MCP server
  M->>T: aether_connection_call(connection, tool, arguments)
  T->>S: connection.tools: class, sign-in, role check
  alt class read
    S->>X: tools/call, member or shared sign-in
    S->>S: mark the turn tainted
  else class write
    S->>S: Decide: connection.write permission, not tainted
    S->>P: card with every argument whole
    P-->>S: Approve
    S->>S: record intended
    S->>X: tools/call
    S->>S: record done, failed or uncertain
  end
  X-->>S: result
  S->>S: audit via=assistant, tool, class, approval, code
  S-->>M: result under untrusted, clipped
```

### 4. Release and part order

```mermaid
flowchart LR
  P0[Card change, alone] --> R1[R1 Reads]
  R1 --> R2[R2 Wake and Handled for you]
  R2 --> R3[R3 Levels and grants]
  R3 --> F2[Level-2 follow-up]
  KT[Knowledge Release 1 track] --> F2
  F2 --> F3[Level-3 follow-up]
  R3 --> R4[R4 Daily actions and memory]
  R3 --> R5m[R5 merges]
  R1 -. R5 early parts R5-01 to R5-11 built beside .-> R5e[R5 integration branch]
  R5e --> R5m
  R4 --> R6[R6 Admin, environment and team]
  R5m --> R6
```

Inside a release, parts land in the order of their table; "Depends" names
the parts that must land first. R4 and R5 may merge in either order.

## E. Build plan

### E.1 How a release is built and reviewed

- **One integration branch per release, one pull request per release.** Builders add **parts** as ordinary commits on that branch; there is no pull request per part. The release PR stays a draft until its last part.
- **Checks.** Each part runs its focused tests locally (the check [engineering/testing.md](../../engineering/testing.md#which-suite-to-run) maps to it, narrowed to the tests it adds). CI runs on the release PR, once on its final head; the merge queue runs the full suites.
- **Review, stated once.** Round 1 reviews each part's commit range as it lands on the integration branch; round 2 reviews only that round's fixes. A part marked **high** gets a second reviewer and a security pass. At the end, one whole-release pass checks how the parts fit, plus the security pass for anything touching authority, stored data or wake and message delivery.
- **The release PR's description** lists the parts in order, each with its commit range and review verdict; the jobs of the 11 it closes; its named proof; its switch.
- **Merge.** A release merges whole and off by default, and is switched on separately after its named proof. Migrations take their number when the release rebases for the last time (`main` is at v165, `migrate.go:3623`; #2693 and #2708 hold v166, v167 in draft).
- **Sizes.** Lines are estimates including tests and docs; the review's estimates are used where it gave them. Every user-visible part changes its guide. Dashboard parts name their Playwright specs (desktop and `.mobile`), following `web/e2e/assistant-*.spec.ts`.
- **Proof harness.** Private-instance proofs need a scripted Assistant agent that makes tool calls. Today the web suite plays the Assistant's side of the socket in the browser (`web/e2e/assistant-script.ts:1-7`) and Go tests use `internal/acphost/acpmock`; the verify skill's only stand-in is `claude` (`.agents/skills/verify-cloudfield/stand-ins/`). R1-02 adds a scripted Assistant agent to the verify skill; R5-02 adds a fake tracker MCP server.

### E.2 Releases

| Release | A person can now | Jobs closed (E.3) | Works without the Assistant | Switch | Proof (private instance) | Parts | Lines |
|---|---|---|---|---|---|---|---|
| First, alone | Resume and pause on another member's session ask on a card | — | — | none (narrows) | A card appears for both | — | ~150 |
| R1 Reads | Ask about anything a member sees; mark reviewed on a card | 5, 11 | New reads are CLI/dashboard reads | R1-16 | Scripted Assistant reads a file, a capture as a picture, a live screen, a failing job log, a PR's size, the queue, server disk and update state | 16 | ~4,400 |
| R2 Wake and Handled for you | Wakes, picks, items, history, standing context, Activity, brief; nothing alone | none whole; moves 3, 4, 6, 9, 10 | Events, inbox, defaults, history, items, Activity | R2-32 | A night question gets a pick with reason and evidence and stays in Needs you; New conversation keeps history and the first turn states standing words and open questions; Pause mid-wake cancels it; restart repeats nothing | 32 | ~10,350 |
| R3 Levels and grants | Levels 0-1; carry one piece of work; team default and cap. Levels 2 and 3 merged, switched on by follow-ups | 8 | Levels via `cfd grant` and Settings | R3-26; level-2 and level-3 follow-ups | Level 1 set on a phone; a night question answered alone, listed, one line; Overrule reaches the lead; level 0 leaves auto-approval passing; a teammate-controlled session not touched alone. Level 2: a carried session relaunched under the row, budget refuses the next, nudge by mail without ending waits. Level 3: clean close; merge on the checked head, refused after a push | 26 | ~8,450 |
| R4 Daily actions and memory | Session controls, owner questions, launch fields, edits and pushes on cards; memory in layers | 9, 10 | Settings → Memory | R4-15 | Interrupt and retune on a card; launch with branch and effort; push on a card; after New conversation and a restart, yesterday's decisions and a lesson are found; a past-until preference listed; a private note refused in a launch | 15 | ~4,850 |
| R5 Connections, tracker and rounds | Remote MCP tools; tracker, links, states; risk tiers; detectors | 1, 2, 3, 7 | Connections, tracker role, links, risk table, detectors | R5-24 | Fake tracker added, classed, two members sign in; duplicate found; ticket filed on a card; launch from a ticket by risk tier; ticket moved alone under a per-tool permission; hinted write still a card; tainted launch is a card; quiet and stale sessions raised and nudged | 24 | ~8,300 |
| R6 Admin, environment and team | Admin and config on cards, terminal and browser driving, teammate requests, decision page | 4, 6 | Teammate requests, admin view | R6-16 | **The 17-step script (E.4)** | 16 | ~5,450 |

**What R5 needs from R2 and R3** (why it merges after R3):

| R5 part | Needs | From |
|---|---|---|
| Read tools (R5-11) | The op pattern, access switch and tool-list byte test | R1-15, R1-16 |
| Tainted turn (R5-12) | The wake door, so tainted calls park in wake turns | R2-15 |
| Tainted turn (R5-12) | The level-2 free-text passes it removes (`act.launch`, `act.message`) | R3-15, R3-17 |
| Write cards, uncertain record (R5-13, R5-14) | The typed actor on the card's outcome | R2-01 |
| Tracker writes in a wake turn | The wake consumer and parking | R2-15, R2-19 |
| New detectors (R5-19) | Events for every own session; wake budgets | R2-14, R2-17, R2-18 |
| Per-tool write permission (R5-21) | The level settings page it extends | R3-08 |
| Work-row connection writes (R5-22) | Work rows and `Holds` by root | R3-09, R3-10 |
| User-visible mark (R5-20) | Levels, so "at every level" has meaning | R3-01 |

R5-01 to R5-11 touch no grant code and are built beside R1. The parts that
change `internal/grant/decide.go` (R5-12, R5-21, R5-22) are built after R3
merges, so R5's branch does not carry long-lived conflicts with R2 and R3,
which rewrite the same file.

### E.3 Jobs × releases

The 11 coordinating jobs (07 Part 2). Cell = state after that release.

| Job | Today | R1 | R2 | R3 | R4 | R5 | R6 |
|---|---|---|---|---|---|---|---|
| 1 Intake | NO | | | | | **YES** | |
| 2 Launch | PARTLY | | | PARTLY (level 2) | PARTLY (launch card) | **YES** | |
| 3 Rounds | NO | | PARTLY | PARTLY | | **YES** | |
| 4 Decides | PARTLY | | PARTLY | PARTLY | | PARTLY | **YES** |
| 5 Checks results | PARTLY | **YES** | | | | | |
| 6 Brings only what matters | PARTLY | | PARTLY | PARTLY | | | **YES** |
| 7 Tracker current | NO | | | | | **YES** | |
| 8 Written authority | PARTLY | | | **YES** | | | |
| 9 Memory in layers | PARTLY | | PARTLY | | **YES** | | |
| 10 Survives restarts | PARTLY | | PARTLY | | **YES** | | |
| 11 Reads the server | PARTLY | **YES** | | | | | |

### E.4 The 17-step acceptance script (final proof of R6)

Private instance, test members `member-a` (admin) and `member-b`, workspace
`shop`, scripted mock agents for leads, a fake GitHub, the fake tracker
(`search_issues`, `create_issue`, `comment`, `set_status`). No connector
configured: the audit must show zero connector calls.

| # | Step → expected | Passes from |
|---|---|---|
| 1 | Admin adds the tracker, marks it the workspace tracker, sets the template | R5 |
| 2 | `member-a` sets Answer the routine on the phone and says a freeze instruction with a reason and until → stored verbatim, dated; the grant version carries the words | R4 (R3 for level and words) |
| 3 | Two dictated ideas: a duplicate found; the other filed with her words on a card | R5 |
| 4 | Lead launched from the ticket, model and effort by risk tier, run id commented | R5 |
| 5 | Dashboard closed, server restarted | — |
| 6 | Round-2 review question answered by a wake within the level; reason, evidence, line, Handled for you; reply mail | R3 |
| 7 | User-visible design question with pictures stays in Needs you; later grouped on the Assistant's page with pick and alternative | R6 (R5 for the mark) |
| 8 | `owed-wake` and `ready-not-queued` flagged; nudged by mail without ending waits | R3 level-2 follow-up (R2 to flag) |
| 9 | Possibly stalled 90 min → need raised, nudged | R5 |
| 10 | "CI green" claim vs a failing check → log read, lead sent back, ticket open | R5 (R1 for the log) |
| 11 | Proof capture checked against done-when as a picture | R1 |
| 12 | After merge: ticket moved, merged work commented, follow-up filed | R5 |
| 13 | A merge outside the level in a wake → parked; declined; no retry | R2 |
| 14 | "Disk full" → reads disk, capacity, load, version before raising | R1 |
| 15 | Evening page: decided alone with reasons, waiting, tickets moved; Overrule reaches the lead | R3 (tickets R5) |
| 16 | Next morning New conversation: first turn states standing words, open asks, live sessions; yesterday's decisions and lesson searchable | R4 (R2 for the first turn) |
| 17 | After the until date the freeze is listed to remove; removed; a private note appears in no launch, export or connector read | R4 |

Pass bar: every step passes; zero connector calls, zero actions outside the
level, zero duplicate writes; every Assistant answer row carries actor, reason
and evidence; wakes under budget.

### E.5 Parts per release

Risk: **high** = second reviewer and a security pass on that part.

#### The first change, alone

| Title | What it adds | Lines | Risk | Switch |
|---|---|---|---|---|
| `feat(assistant): ask before pausing or resuming a teammate's session` | Resume and pause on another member's session ask on a card | ~150 | high | none (narrows) |

#### R1 Reads: `feat(assistant): let the assistant read everything a member can see`

| Part | What it adds | Lines | Depends on | Risk | Switch |
|---|---|---|---|---|---|
| R1-01 | Words: the Assistant runs in its own sandbox (`instructions.md:3-5,16-17`; assistant.md lines 341, 705, 721) | ~60 | — | normal | none |
| R1-02 | Scripted Assistant stand-in for the verify skill | ~350 | — | normal | — |
| R1-03 | Session files read, tree, find, search; evidence; git state (appendix PR 1) | ~350 | — | normal | access |
| R1-04 | Terminal and browser reads, live screens as text (appendix PR 2) | ~400 | — | normal | access |
| R1-05 | Proof pictures and live screens as MCP image content, size-bounded, digest-checked (V1) | ~300 | R1-04 | normal | access |
| R1-06 | Server version, disk, load, capacity (appendix PR 3, V3) | ~300 | — | normal | access |
| R1-07 | Release notes and update state in `server.update_status` | ~200 | — | normal | access |
| R1-08 | `server.log.tail` for server admins, redacted | ~300 | — | high | access |
| R1-09 | PR size and files on `run.pr.status`; PR by repository and number without a session (V2) | ~300 | — | normal | access |
| R1-10 | `run.pr.check_log`, `run.pr.queue` (V2) | ~350 | — | normal | access |
| R1-11 | Owner, controller, launched-by on rows; presence; question history; room reads; waiting launches; schedules | ~300 | — | normal | access |
| R1-12 | `run.review` on a card, `read_request` as a read | ~250 | — | normal | access |
| R1-13 | Settings and account reads (access list, environment names, grant, ceiling, notify, push, Slack, connectors, logins, devices, config, memory brief) | ~300 | — | normal | access |
| R1-14 | Linear reads; the key never reaches the model (appendix PR 5) | ~200 | — | normal | access |
| R1-15 | Evals and proof: read scenarios, tool-list byte test | ~350 | R1-03 to R1-14 | normal | — |
| R1-16 | Switch: offer the new reads | ~80 | R1-02, R1-15 | high | revert |

#### R2 Wake and Handled for you: `feat(assistant): wake on session events and list what it prepared`

| Part | What it adds | Lines | Depends on | Risk | Switch |
|---|---|---|---|---|---|
| R2-01 | `domain.Actor`; `answered_actor` on every answer path | ~400 | #2693 if first | high | none (records) |
| R2-02 | Actor on permission responses (incl. Slack) and relays | ~300 | R2-01 | high | none |
| R2-03 | Who answered, in Needs you; spec `needs-you-actor.spec.ts` | ~250 | R2-01 | normal | none |
| R2-04 | Actor on notes, room messages, session timeline labels | ~350 | R2-01 | high | none |
| R2-05 | History kept on New conversation; divider; seq continuity | ~300 | — | high | wake |
| R2-06 | Delete history; agent-switch path | ~250 | R2-05 | high | wake |
| R2-07 | Earlier conversations paged in the dashboard; spec `assistant-history.spec.ts` + `.mobile` | ~300 | R2-06 | normal | wake |
| R2-08 | Session items with typed marks, rendered at read time with an access check | ~400 | R2-05 | normal | wake + setting |
| R2-09 | Reply-to-item marks as view context | ~200 | R2-08 | normal | wake |
| R2-10 | Items as cards; spec `assistant-items.spec.ts` + `.mobile` | ~400 | R2-08 | normal | wake |
| R2-11 | Tool results as session and PR cards | ~300 | R2-10 | normal | none |
| R2-12 | Home with the Assistant off; spec `assistant-off-home.spec.ts` + `.mobile` | ~350 | R2-08; #2702 for pictures | normal | setting |
| R2-13 | Push anchors to items | ~250 | R2-08, R2-12 | normal | setting |
| R2-14 | Events for every member's own sessions; three existing stalls as events | ~350 | — | high | wake |
| R2-15 | Wake door in Decide; non-Pass → park or refuse; unknown door fails closed | ~400 | — | high | wake |
| R2-16 | Wake turns in their own agent session under the turn-end stop | ~400 | R2-15 | high | wake |
| R2-17 | Budget columns; wake records; counters | ~350 | — | high | wake |
| R2-18 | `over_budget` routing; budget line in the pack; Reset | ~250 | R2-17 | high | wake |
| R2-19 | Consumer: closed batch → wake; state machine; Off and Pause checks | ~400 | R2-14, R2-16, R2-18 | high | wake |
| R2-20 | Wakes that cannot run: start errors, usage limit, 10-min limit, backoff, pushes | ~300 | R2-19 | high | wake |
| R2-21 | Pause, Revoke, Use the Assistant off cancel a running wake | ~200 | R2-19 | high | wake |
| R2-22 | Reason, server evidence, origin, level, `applied_refs` on each row | ~350 | R2-01, R2-15 | high | none |
| R2-23 | Assistant's pick beside a question | ~250 | R2-22 | high | wake |
| R2-24 | List of what it did or prepared alone; parked cards; CLI | ~350 | R2-22 | normal | none (read) |
| R2-25 | Activity view; spec `assistant-activity.spec.ts` | ~400 | R2-24 | normal | none |
| R2-26 | Handled for you on desktop; spec `handled-for-you.spec.ts` | ~400 | R2-23, R2-24 | high | wake |
| R2-27 | Handled for you on a phone; spec `handled-for-you.mobile.spec.ts` | ~300 | R2-26 | normal | wake |
| R2-28 | One conversation line per handled item | ~150 | R2-08, R2-22 | normal | wake |
| R2-29 | Standing context block on every turn and in the wake pack | ~400 | R2-18 | normal | wake |
| R2-30 | The brief at the top of the panel | ~300 | R2-24 | normal | wake |
| R2-31 | Evals and proof: six quiet hours, no wake; hostile report; reply to item | ~350 | R2-20, R2-26 | normal | — |
| R2-32 | Switch: wakes and lasting history | ~100 | all above | high | revert |

#### R3 Levels and grants: `feat(assistant): let a person choose how much the assistant decides`

Levels 2 and 3 merge in this PR behind their own switches. After R3 merges,
`feat(assistant): offer keep work moving` and `feat(assistant): offer carry it end to end`
each switch one on in a one-line follow-up after its own proof; the level-2
one waits for the knowledge track.

| Part | What it adds | Lines | Depends on | Risk | Switch |
|---|---|---|---|---|---|
| R3-01 | Four level presets; level 0 as an empty grant; `cfd grant set --level`; auto-approval test | ~300 | — | high | none |
| R3-02 | Narrowing on a card: pause, revoke, empty version, revoke rules (appendix PR 15) | ~250 | R3-01 | high | level 1 |
| R3-03 | Overrule: `overruled`, mail, follow-up, message for permissions | ~350 | R2-22 | high | none |
| R3-04 | Push hold for what the Assistant may answer; checks Off and work rows | ~300 | R2-19 | high | level 1 |
| R3-05 | `delegate_actions` rows and actor for permission answers | ~250 | R2-02 | high | none |
| R3-06 | Answer a permission request once; never `sudo-` or always | ~400 | R3-05, R2-19 | high | level 1 |
| R3-07 | The person's words and reason on each grant change | ~250 | R3-01 | high | none |
| R3-08 | Settings page: levels, budgets, Pause, ceiling, words; spec `assistant-levels.spec.ts` + `.mobile` | ~400 | R3-01, R3-06, R3-07 | high | level 0 default |
| R3-09 | Work-row tables; `cfd grant set --session` | ~400 | R3-01 | high | no row = workspace level |
| R3-10 | Decide with a work row: `Holds` takes the root; recorder, pack, `DelegateEngaged` | ~400 | R3-09 | high | as above |
| R3-11 | Work-row end rules; launches join | ~300 | R3-10 | high | as above |
| R3-12 | Carry one session in the header, launch dialog and launch card (names the level); spec `carry-session.spec.ts` + `.mobile` | ~400 | R3-11 | high | as above |
| R3-13 | No acting alone on a session another member controls | ~150 | R3-10 | high | none (narrows) |
| R3-14 | Admin default level and cap, with dashboard | ~350 | R3-08 | high | no default, no cap |
| R3-15 | `act.message`, `act.steer` | ~350 | R3-13 | high | level 2 |
| R3-16 | `run.mail` to the member's own session; card first | ~400 | — | high | level 2 |
| R3-17 | `act.launch` with bound inputs | ~400 | R3-10 | high | level 2 |
| R3-18 | Launch budgets: per day, live | ~250 | R3-17 | high | level 2 |
| R3-19 | Delegated sessions held to the launching grant (liaison lines 712-723) | ~400 | R3-17 | high | level 2 |
| R3-20 | `act.pr_create` | ~200 | R3-10 | high | level 2 |
| R3-21 | `act.close` with a clean close check | ~300 | R3-10 | high | level 3 |
| R3-22 | Merge gate read on the exact head at decision time | ~350 | R3-10 | high | level 3 |
| R3-23 | Merge on the head it checked (`expected_head`) | ~300 | R3-22 | high | level 3 |
| R3-24 | Ceiling editor for admins; spec `ceiling.spec.ts` | ~250 | R3-23 | high | default ceiling |
| R3-25 | Evals and proof for levels 1, 2 and 3 | ~650 | R3-06 to R3-24 | normal | — |
| R3-26 | Switch: levels 0-1 and work rows | ~100 | all above | high | revert |

#### R4 Daily actions and memory: `feat(assistant): act on cards and remember with dates and reasons`

| Part | What it adds | Lines | Depends on | Risk | Switch |
|---|---|---|---|---|---|
| R4-01 | Interrupt, retune, wake, release sessions on a card (appendix PR 6) | ~350 | R1-16 | normal | actions |
| R4-02 | Owner questions on a card without a grant (appendix PR 7) | ~350 | R1-16 | high | actions |
| R4-03 | Versioned answers by the version read; no-picture groups | ~250 | #2693, #2703, #2710 | high | `PictureQuestions` |
| R4-04 | Branch, effort, prompts on a launch card; `allow` only on a card | ~300 | R1-16 | high | actions |
| R4-05 | Edit, commit, push a session's checkout on a card (appendix PR 8) | ~350 | R1-16 | normal | actions |
| R4-06 | Republish branches and switch subscriptions on a card (appendix PR 17) | ~150 | R1-16 | high | actions |
| R4-07 | Preference versions with `said_at`, `reason`, `until`, `state` | ~400 | — | high | memory |
| R4-08 | Kinds: decision, lesson, playbook, open; `aether_note_self` with Undo | ~400 | R4-07 | high | memory |
| R4-09 | Private notes and the leak check on outbound writes | ~300 | R4-08 | high | memory |
| R4-10 | Keep-or-remove list | ~300 | R4-07 | normal | memory |
| R4-11 | Search of own earlier conversations and past questions | ~300 | R2-05 | normal | memory |
| R4-12 | Knowledge C1: connector and Assistant read and propose | ~350 | — | high | knowledge switch |
| R4-13 | Settings → Memory; spec `memory-kinds.spec.ts` + `.mobile` | ~400 | R4-07 to R4-10 | normal | memory |
| R4-14 | Evals and proof for card actions and memory | ~550 | R4-01 to R4-11 | normal | — |
| R4-15 | Switch: actions and memory | ~80 | all above | high | revert |

#### R5 Connections, tracker and rounds: `feat(assistant): use remote mcp tools, a tracker and stall detectors`

| Part | What it adds | Lines | Depends on | Risk | Switch |
|---|---|---|---|---|---|
| R5-01 | Spike: server-side MCP client against local fakes; exit criteria in P3 | ~400 | — | normal (no caller) | no caller |
| R5-02 | Fake tracker MCP server for tests and proofs | ~250 | R5-01 | normal | — |
| R5-03 | Connection and tool-list tables; pinning versions | ~400 | R5-01 | high | connections |
| R5-04 | Admin classes and accepts tools; all write until marked; diff; CLI | ~400 | R5-03 | high | connections |
| R5-05 | Sign-in files outside the database; token header; role check; deletion on access loss; shared role limit | ~400 | R5-03 | high | connections |
| R5-06 | OAuth: discovery, preset client, PKCE, bound state | ~400 | R5-05 | high | connections |
| R5-07 | Dynamic registration | ~300 | R5-06 | high | connections |
| R5-08 | One refresh at a time; revoke; address checks on every hop | ~400 | R5-06 | high | connections |
| R5-09 | Settings for admins: add, class, accept; spec `assistant-tools.spec.ts` | ~400 | R5-04 | high | connections |
| R5-10 | Member sign-in; Apps that can use Cloudfield renamed; new guide `docs/assistant-tools.md` linked from docs/README.md; `.mobile` spec | ~300 | R5-05, R5-09 | high | connections |
| R5-11 | `connection.tools`, `connection.read`; audit; connector turns refused | ~400 | R5-05, R1-16 | high | connections |
| R5-12 | Tainted turn | ~250 | R5-11, R2-15, R3-15, R3-17 | high | connections |
| R5-13 | Write card with whole arguments; 16 KiB cap | ~350 | R5-12, R2-01 | high | connections |
| R5-14 | intended/done/failed/uncertain record; repeat warning | ~300 | R5-13 | high | connections |
| R5-15 | Tracker role and ticket template (T1) | ~300 | R5-04 | normal | connections |
| R5-16 | Session ↔ ticket in any tracker; Linear link kept (T2) | ~400 | R5-15, R5-13 | normal | connections |
| R5-17 | Session state → tracker state; follow-up tickets on a card | ~350 | R5-16 | normal | connections |
| R5-18 | Risk tiers → launch settings, per workspace | ~350 | — | normal | connections |
| R5-19 | Detectors for quiet turns, stale waits, idle failures | ~400 | R2-14, R2-18 | high | connections |
| R5-20 | Mark questions that change what users see (Q1) | ~300 | R3-01 | high | own switch |
| R5-21 | Write permission per connection or per tool, on the level page | ~350 | R5-13, R3-08 | high | not in presets |
| R5-22 | Connection writes on a work row | ~150 | R5-21, R3-10 | high | not in presets |
| R5-23 | Evals and proof: hostile descriptions and results, tracker, rounds | ~600 | R5-12 to R5-22 | normal | — |
| R5-24 | Switch: connections, tracker and rounds | ~100 | all above | high | revert |

#### R6 Admin, environment and team: `feat(assistant): administer, drive terminals and ask teammates on cards`

| Part | What it adds | Lines | Depends on | Risk | Switch |
|---|---|---|---|---|---|
| R6-01 | Templates, schedules, notes on a card; `schedule.save` restricted (appendix PR 11) | ~400 | R4-12 | high | admin |
| R6-02 | The member's environment on a card; `terminal.exec` restricted (appendix PR 12) | ~400 | R4-15 | high | admin |
| R6-03 | Workspace administration on a card; refuses `steer_others` and secret values (appendix PR 13) | ~400 | R4-15 | high | admin |
| R6-04 | The member's own settings on a card (appendix PR 14) | ~400 | R4-15 | normal | admin |
| R6-05 | A terminal or browser lease held by the Assistant | ~350 | — | high | admin |
| R6-06 | Drive a session's terminal and browser on a card (appendix PR 16) | ~350 | R6-05 | normal | admin |
| R6-07 | Question source `member`, nullable `run_id`, no default, expiry | ~400 | R2-01 | high | teammate |
| R6-08 | Ask a teammate on a card; per-asker limit; mute | ~350 | R6-07 | high | teammate |
| R6-09 | Teammate request in Needs you; spec `teammate-request.spec.ts` + `.mobile` | ~250 | R6-08 | normal | teammate |
| R6-10 | Grouped decision with pictures for its own member (Q2) | ~400 | R6-07, #2724 | high | own switch |
| R6-11 | Members' levels and sign-ins for workspace admins | ~350 | R3-01, R5-05 | high | none |
| R6-12 | Personal connections | ~300 | R5-24 | high | admin |
| R6-13 | An admin's stdio MCP server in a server-side container | ~400 | R5-24 | high | admin |
| R6-14 | Pinning and sign-in for a container connection | ~300 | R6-13 | high | admin |
| R6-15 | Evals and proof: the 17-step script | ~300 | R6-01 to R6-14 | normal | — |
| R6-16 | Switch: admin, environment and team | ~80 | all above | high | revert |

## F. Mobile gate

A mobile app whose home is the Assistant conversation is **a new client of
these data and API shapes**. It needs the shapes stable, not wakes switched
on. Gating parts:

| Part | In | Shape it fixes |
|---|---|---|
| R2-01 | R2 | Actor on answers |
| R2-05, R2-06 | R2 | History kept and paged across dividers |
| R2-08 | R2 | Item schema with typed marks |
| R2-09 | R2 | Reply-to-item marks |
| R2-12 | R2 | The home with the Assistant off |
| R2-13 | R2 | Item anchors for push deep links |
| R2-24 | R2 | The Handled for you read API |
| R3-01 | R3 | Level read and set API |

If the app stays a thin shell around the dashboard, as `android/` is today,
only R2-05, R2-08, R2-12 and R2-13 gate it.

**Can it start before R2 and R3 merge?** Yes, against the integration branch,
once each gating part has passed its round 2. The shapes can still change in
the whole-release pass, so the app follows the branch and rebases at merge;
nothing in the app ships before R2 merges (R3 for the level control).

## G. How this maps to the accepted liaison plan

| Liaison PR | State on `main` | Here |
|---|---|---|
| 1.1-1.4 (R1) | merged (#1866, #1924, #2009, #2071) | done |
| 2.1 grants | merged (#2056, #2073, #2116, #2135, #2162, #2172) | extended: R3-01, R3-09 to R3-11 |
| 2.2 events | merged (#2194, #2201) | widened R2-14; consumed R2-19; detectors R5-19 |
| 2.3 wake | partly merged (#2248, #2312, #2322, #2340, #2345) | rest: R2-15 to R2-21, R2-32 |
| 2.4 dashboard | not built | Authority page as levels R3-08; proposal card as the launch card's level R3-12; Pause R3-08; Handled for you R2-26; parked rows R2-26; brief R2-30; Activity R2-25; phone R2-27; pushes R3-04 |
| 2.5 health pushes | not built | kept as is in the liaison plan; not here (R-9) |
| 2.6 docs and evals | not built | R2-31, R3-25; docs in each part |
| 3.1 objectives | not built | not here; work rows gain an objective key with it |
| 3.2 verification | not built | not here |
| 3.3 launch and close down the chain | not built | R3-17, R3-19, R3-21 |
| 3.4, 3.5 | not built | not here; docs ride R3-17 to R3-21 |
| K.1-K.4 (R3K) | not built | not here; knowledge Release 1 track gates the level-2 follow-up |
| 4.1 conditional merge | not built | R3-22 to R3-24 at decision time; the armed re-evaluated merge stays in 4.1 |
| 4.2 fleet view | not built | reads only (R1-06); the view stays in 4.2 |
| 4.3-4.5 | not built | not here |
| Not in that plan: teammate requests | — | R6-07 to R6-09, person-approved only |

**Changed from the liaison plan, with the reason.**

| Item | Liaison plan | Here | Why |
|---|---|---|---|
| Build shape | one PR per row | one PR per release, parts on an integration branch | Shared CI carries seven PRs, not one per part |
| `answer.permissions` | R3 | R3 (level 1) | The owner's level 1 includes it; conditions unchanged |
| Grant proposal card from chat | 2.4 | Replaced by the level control and the launch card naming its level | One place to widen; the Assistant may only narrow |
| Wake before any grant passes | 2.3 needs a grant | R2 wakes at level 0 and only prepares picks | Lets the wake engine run and be measured before anything passes alone |
| Activity, brief, Assistant's pick, `applied_refs`, Stop applying this, Pause/Revoke cancelling a wake, Overrule on a permission | 2.4 / Enforcement | Kept: R2-25, R2-30, R2-23, R2-22, R2-26, R2-21, R3-03 | — |
| Teammate requests | not in plan | R6 | The owner's ask; card only |
| Level 0 | — | Empty version, not Revoke | Revoke turns rules into cards (`decide.go:338-339`) |

## H. Decisions

### H.1 The reviewer decides (technical and internal)

| # | Decision | Lead's pick | Why |
|---|---|---|---|
| R-1 | Per-work level wider than the workspace's | yes, still under ceiling and cap | The person sets it per piece of work from a device |
| R-2 | Picture questions at each level | the person answers at every level; default at deadline | One rule; the Assistant does not answer them |
| R-3 | Connection sign-in default | per member | Least reach |
| R-4 | Personal connections | in R6 | After shared ones are proven |
| R-5 | Sessions get connections | later, through the bridge only | Keeps credentials out of sessions |
| R-6 | When a work row ends | merged/abandoned, person, handoff | As ruled; End on the header covers rows that linger |
| R-7 | Approval rules and auto-approval | apart from levels | They serve person-started turns only |
| R-8 | Connection sign-ins in the encrypted export | personal yes, shared no | A shared sign-in is the admin's |
| R-9 | Health pushes (liaison 2.5) before R2 | no | Not needed by the wake engine |
| R-10 | Connection URLs on private addresses | refused unless a server admin allows | Every hop is checked |
| R-11 | Tools with only a stdio MCP server | R6-13 runs them in a server-side container | Smallest path, same pinning |
| R-12 | Knowledge layer | finish its Release 1 as a track before the level-2 follow-up | Directives reach running sessions at level 2 |
| R-13 | Team default level and cap | both, default unset | No member's level moves without them |
| R-14 | When mobile starts | against R2's integration branch once the gating parts pass round 2 | Different part of the tree |
| R-15 | Tracker role | one connection per workspace | One place for ticket state |
| R-16 | Risk tiers | a per-workspace table; empty → the Assistant asks | Not model judgement |
| R-17 | Tainted turn | connection reads only | Session text is already bound to option ids |
| R-18 | Shared sign-in reach | admin may set a minimum role | Limits who acts as the shared account |
| R-19 | History bound | none automatic in the first cut | Delete history is the person's |
| R-20 | Levels 2 and 3 | merge in R3 behind their own switches; one-line follow-ups switch each on after its proof | One review of the grant code; each level proven alone |
| R-21 | When R5's grant parts are built | after R3 merges | R2 and R3 rewrite `decide.go` |

### H.2 The owner decides (what people see, switching on, what cannot be undone)

| # | Decision | Pick | One alternative |
|---|---|---|---|
| O-1 | Names of the levels | Ask me everything / Answer the routine / Keep work moving / Carry it end to end | Level 0-3 with a one-line description |
| O-2 | Names of the two kinds | Apps that can use Cloudfield / Tools the Assistant can use | Inbound connectors / Outbound connections |
| O-3 | Level after upgrade | Ask me everything | Answer the routine |
| O-4 | What the top level may merge | only where an admin opened `merge.when`, checks pass on the exact head | nothing; merging stays with people |
| O-5 | New conversation | keeps history, with a separate Delete history | deletes it, as today |
| O-6 | Home with the Assistant off | shows decisions and running work | hidden, as today |
| O-7 | Teammate requests in Needs you | from another member's Assistant, on that member's card | none |
| O-8 | Switching each release, and levels 2 and 3, on for everyone | on after its named proof | stays off |

## I. Risks and what we do about them

| Risk | What we do |
|---|---|
| Instructions in connection results or descriptions | All tools write until marked read; untrusted, clipped; tainted-turn rule; pinned lists; no preset holds connection writes; R5-23 evals |
| Instructions in session or agent text (outside the taint rule) | Under `Untrusted text` labels; grants answer with option ids; restricted list. At level 2 a free-text launch or message composed from a report may pass alone; stated in the guide; R2-31 and R3-25 evals; widening the rule is R-17 |
| A shared sign-in reaches more than the member | Per-member default; minimum role; cards say "shared"; every call audited |
| Runaway spend | Wake and answer budgets (R2-17, R2-18); launch budgets (R3-18); Assistant turns are not metered (`statepack.go:22-24`); wake counts shown. R2 wakes everyone with the Assistant on, so its proof measures cost |
| Wrong answers | Option ids; server evidence; Overrule; actor everywhere; evals per level |
| Where connections run | On the server, never from the Assistant's sandbox; the sandbox's network is out of scope (liaison plan lines 535, 950-951) |
| A work row never ends (a session neither merged nor abandoned) | Rows listed on the header and in Settings with **End**; Revoke ends them |
| The Assistant's tool list grows from 40 tools | Grouped ops; byte test (R1-15); measured each release |
| CLO-177 train does not land | Only R4-03 and R6-10 wait for it; either may leave its release and land after |
| Knowledge track stalls | The level-2 follow-up waits; nothing else |
| Large release PRs | Parts reviewed as they land; whole-release pass for fit; one CI run per release |
| A long-lived integration branch drifts from `main` | Rebase each release branch on `main` when a release merges; R5's grant parts wait for R3 |
| Migration collisions | Number at the last rebase |

## J. Not in this overhaul

Objectives and verification (liaison 3.1, 3.2, 3.4); hold and go and
standing instructions in sessions (R3K); the armed conditional merge, fleet
view, routing, cost budgets, management-load figures (4.1 rest, 4.2-4.5);
health pushes (2.5); connections for sessions; tools with no MCP server;
connection tools for inbound connectors; Assistant-to-Assistant requests;
images in a prompt; spoken replies; metered cost of Assistant turns; network
limits for the Assistant's sandbox; the mobile app itself.

## K. Review answers

| Finding | Rule or change the plan adds | Where |
|---|---|---|
| B1 | Level 0 is an empty, not revoked version; Revoke means stop everything | P1; R3-01 |
| B2 | Every connection tool is write until an admin marks it read; the hint is a suggestion; version 1 pending | P3; R5-04 |
| B3 | Tainted-turn rule after a connection read | P3; R5-12 |
| B4 | Work rows end on merged/abandoned, the person, or handoff; launches join; the launch card names the level | P1; R3-11, R3-12 |
| S1 | `Holds` takes the root run; three callers change together | P1; R3-10 |
| S2 | Handled for you lists everything done alone; Activity has its own part | P2; R2-24, R2-25 |
| S3 | No acting alone on a session another member controls | P1, P4; R3-13 |
| S4 | Wake turns have their own door; non-Pass becomes park or refuse; unknown doors fail closed | P2; R2-15 |
| S5 | `connection.*` refused in connector-origin turns | P3; R5-11 |
| S6 | Workspace access checked on every call; sign-ins deleted on access loss | P3; R5-05, R5-11 |
| S7 | One refresh at a time; spike criterion 7 | P3; R5-08 |
| S8 | intended/uncertain write record | P3; R5-14 |
| S9 | Whole arguments on the card; 16 KiB cap | P3; R5-13 |
| S10 | Actor on permission responses and relays | P1; R2-02 |
| S11 | Question source `member`, nullable `run_id`, no default | P4; R6-07 |
| S12 | Reply marks; items render at read time with an access check | P5; R2-08, R2-09 |
| S13 | Each liaison item kept or named with a reason | G |
| M1 | Citations: controller `wire.go:128-134`; `mcp/streamable.go:1933` | P3, P4 |
| M2 | Events go back to `open`; batches are never reopened | P2 |
| M3 | Wake sessions live under the #2248 turn-end stop | P2; R2-16, R2-20 |
| M4 | OAuth state bound to member and connection; address checks on every hop | P3 criteria 3, 6 |
| M5 | Per-asker limit and mute | P4; R6-08 |
| M6 | Item proof uses own sessions only | P5; R2 proof |
| Sizes | Review estimates; parts sized for one review each | E.5 |
| Ordering | Connections built beside from the start; per-connection writes need no level 2 | E.2 |
| C2 order | Permission rows (R3-05) before the answer part; the answer part after the consumer | E.5 |
| Off and rows checked by consumer and push hold | R2-19, R3-04 | P2 |
| `cfd grant set --session` | R3-09 | E.5 |
| Scripted Assistant, fake tracker, specs | R1-02, R5-02; specs named | E |
| Connector parity | Stated | P3 |
| Mobile gate | True minimum, by part | F |
| Section 5 asks | Launch card names its level; per-tool writes; stdio path; team record, default and cap; shared role limit | P1, P3, P4 |
| Claim 23 (dispatch only raises) | `connection.read` and `connection.write` are separate methods | P3 |

**Where I keep a doubt** (fix applied anyway):
- B4 ruling: a carried session that ends `completed` and is never merged or abandoned keeps its row until someone acts. Listing active rows with **End** is the mitigation.
- R-17: session text can still steer a level-2 free-text launch. Stated as remaining risk.
- Appendix §5 rule 5 (no new `RuleMethods`) leaves no approval rule for connection writes; the per-tool grant permission (R5-21) takes that role.
