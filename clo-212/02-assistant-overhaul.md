# Assistant overhaul: design and build plan

Status: proposal, revised after an adversarial review and two audits.
Re-cuts and extends the accepted plan
[2026-12-04-assistant-liaison.md](../../engineering/plans/2026-12-04-assistant-liaison.md)
(below: "the liaison plan"); it does not replace it. Its principles stay in
force: platform first, the server owns what must be durable or trusted, text
is data, no timers in a model, the Assistant's state belongs to Cloudfield,
every release is whole (liaison plan, lines 23-40).

Facts are from `main` at `9d08a81a1`. Every claim about today's code cites
`file:line` at that commit. "To be decided in the PR" marks what this plan
does not fix. Nothing here is built unless it says "merged". The per-method
access table is [appendix/06-access-parity.md](appendix/06-access-parity.md).

**Words.**
- *Connector*: only the inbound kind, ChatGPT or Claude driving Cloudfield over MCP (`internal/connector`, [connectors.md](../../docs/connectors.md)). The dashboard calls them **Apps that can use Cloudfield**.
- *Connection*: the new outbound kind, a remote MCP server Cloudfield's server calls for the Assistant. The dashboard calls them **Tools the Assistant can use**.
- *Capability*: a tool exists, so the Assistant can do the thing, at least on a card the person approves.
- *Permission*: the Assistant may do it alone. Levels, grants, work rows and team rules decide it.
- *Level*: a named preset of grant capabilities. *Work row*: a level for one piece of work.
- *Session tree*: a session and its subsessions. *Wake turn*: a turn the server starts from events.

## A. In one page

**The bar.** A person runs a full day of development through the Assistant,
with no outside coordinating agent. The Assistant can do everything a member
can do in Cloudfield (*access absolute*), and it remembers in layers that are
lasting, personal and shared, sourced, dated, correctable and inspectable
(*memory absolute*). Section E.3's 17-step script is the final proof.

**Two separate questions, two halves of this plan.**

| Question | Answered by | Default | Parts |
|---|---|---|---|
| *Can* the Assistant do it? (capability) | A tool on its socket. Everything a member can do, except the person-only list | Every write is a card | P0 Access, P3 Connections, P6 Memory, P7 Run the work |
| *May* it do it alone? (permission) | The person's level per workspace, a work row per piece of work, the workspace ceiling and team rules, Pause | Ask me everything | P1 Levels, P2 Wake, P4 Team |

The one principle for capability, **decided**: the Assistant is able to do
everything a member can, except widen its own authority, handle raw
credentials, change who may act or how people sign in, or change the
server's own code and host. Narrowing its own authority is always allowed.

**Releases, in build order.** Each is whole, merges off by default, and is
switched on by its last PR after a named proof on a private instance.

| Release | A person can now | PRs | Lines |
|---|---|---|---|
| 1 Reads | Ask about anything a member can see: files, proof pictures and live screens, server state, CI and PR facts; mark reviewed on a card | 17 | ~4,500 |
| 2 Wake and Handled for you | The Assistant wakes on their sessions' events, prepares its pick beside each question and keeps every item and the history; nothing passes alone yet | 32 | ~10,350 |
| 3 Levels and grants | 3a: levels 0-1 and one piece of work; 3b: level 2; 3c: level 3. Each on its own switch-on | 29 | ~8,650 |
| 4 Daily actions on cards | Session controls, owner questions, launch fields, edits and pushes, all on a card | 8 | ~2,150 |
| 5 Memory | Standing words with date, reason and until; decisions, lessons, private notes; search; team rules | 9 | ~3,100 |
| 6 Tracker and rounds | A workspace tracker, ticket links and states; risk tiers; the server raises quiet, stale and failing sessions | 10 | ~3,000 |
| 7 Admin, environment and team | Admin and config on cards, drive terminals and browsers, teammate requests, a decision page with pictures | 16 | ~5,450 |
| C Connections (track) | Add any tool with a remote MCP server; the Assistant reads freely and writes on cards | 16 | ~5,350 |
| **Total** | | **137** | **~42,550** |

Track C runs beside the releases from the start: its spike (C.01) is built in
parallel with Release 1. Separate track, not counted: the knowledge layer's
Release 1 (C1 is pulled into Release 5 as 5.06; D3-D8 and U2b, ~3,550 lines by
its own plan), which must merge before level 2 switches on (3.19).

**Who decides.** The reviewer gives the go-ahead to build each release, one
at a time; approving one promises nothing about the next. Every release
merges off; switching it on for everyone is the owner's decision (H.2). At
this repository's pace (about a day of elapsed time per reviewed PR, liaison
plan lines 935-941) this is months of work. A mobile app can start after
nine gating PRs in Releases 2 and 3 (section F).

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

Narrowing is open on a card (3.02): `delegate.pause`, `grant.revoke`, an
empty grant version, listing and revoking approval rules. `run.republish` and
`run.subscription.switch` open on a card (4.06).

### B.3 Never alone, at any level

The restricted list (`decide.go:94-100`, liaison plan line 420) plus every
method P0 opens on a card that the appendix marks `restricted`; `in_person`
questions (`internal/sshd/question_answer.go:162-164`); anything on another
member's session (`decide.go:208-209`); a session another member controls
(3.09); free-text inputs after a connection read in the same turn (C.08).

## C. The parts

### P0. Access (capability)

**Today.**
- The Assistant reaches 61 of 323 member methods; 262 are not on its socket ([appendix](appendix/06-access-parity.md) §1). The boundary is the `tiers` map, not the tool list.
- Some needs have no method for anyone: the server's log, a release's notes, the merge queue's entries, a CI job's log, a PR's size and files, a PR no session made (appendix §3).
- `run.republish` and `run.subscription.switch` are refused to the Assistant by design (`internal/sshd/run_republish.go:22-26`, `internal/sshd/subscription_switch.go:43-45`), as are the grant methods (`internal/sshd/grant.go:109`, `:159`).

**Design.** Every member method opens as a read or on a card, except the
person-only list. 1.01 puts resume and pause on another member's session
behind a card.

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

Where each lands: reads in Release 1; daily session writes in Release 4;
admin, environment, terminal driving and settings writes in Release 7;
narrowing in Release 3. Reads first because they remove the most relaying
for the least risk; daily card writes next because a card needs no new
authority; admin and environment writes last because many are `restricted`
and touch shared state.

**New read methods** (no product surface today): `server.log.tail` (server
admins only, redacted as `server.disk` redacts paths), release notes in
`server.update_status`, `run.pr.queue`, `run.pr.check_log`, size and files on
`run.pr.status`, and PR status by repository and number without a session
(appendix §3). Capture pictures reach the model as MCP image content (1.06).

**Rules every new tool follows** (appendix §5):
1. Listed in `tiers` and in an op with a Tier; `Scope` empty, so inbound connectors never list it (16 bytes left, `internal/ops/connector_test.go:267-297`).
2. A grant capability, or on `restricted` / `ungranted` (`decide.go:94-123`); `TestEveryActionHasAGrantCapability` (`internal/assistant/tools/grant_test.go:17`) enforces it.
3. A server-written card summary naming the target.
4. One op per area with an `action` enum, and a byte test for the Assistant's own tool list (none exists today).
5. No new method joins `RuleMethods`. Every new write is on `restricted` unless a later grant release names it.

**Without the Assistant.** Nothing changes: these are today's methods; the new
reads are also CLI and dashboard reads.

**Off switch.** A server switch offers the new ops, off until 1.16. 1.01 is
not behind it: it narrows.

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
| 0 | Ask me everything (default) | Nothing. Every write is a card. Wakes prepare picks only | a grant version with **no capabilities, not revoked** | 3.01 |
| 1 | Answer the routine | Answers its member's own sessions' questions when an option fits; allows or denies a permission request once | `observe`, `answer.questions`, `answer.permissions` | 3.05b, 3.12 |
| 2 | Keep work moving | Level 1, plus message and steer its member's sessions, relaunch, launch follow-ups inside budgets, open the PR | + `act.message`, `act.steer`, `act.launch`, `act.pr_create` | 3.13-3.19 |
| 3 | Carry it end to end | Level 2, plus close sessions with a clean close check; merge where an admin opened `merge.when` and checks pass on the exact head | + `act.close`, `merge.when` | 3.20-3.23 |

- **Level 0** is a new empty version, so rules and auto-approval keep passing as before. **Revoke** stays "stop everything": rules and auto-approval become cards, work rows in that workspace are revoked. The screen says so. 3.01 changes the store and handler to accept an empty set and tests that level 1 then level 0 leaves auto-approval passing.
- **Approval rules and auto-approval** serve person-started turns only (liaison D3). "Ask me everything" means "everything outside your approval rules and auto-approval"; the page lists both under the level.
- **Connection writes** are held by no preset: per connection or per tool (6.07).
- **Pictures.** The Assistant does not answer questions with pictures (CLO-177 #2703, draft). At every level they come to the person; the asker's default stands at its deadline (liaison D6).
- Release 2 runs at level 0 for everyone: the wake engine, items and Handled for you work, and nothing passes alone until 3.12.

**Budgets (liaison D10)**, per grant version and per work row, shown and editable.

| Budget | Counted over | Default | At the limit |
|---|---|---|---|
| Wakes | rolling 24 h per member | 100 (D10) | events route `over_budget` → inbox, one push |
| Answered needs | rolling 24 h per session tree | 24 (D10) | the tree's needs go to the inbox |
| Launches | rolling 24 h per member | to be decided in 3.15b | refused, never queued (liaison plan lines 422-428) |
| Live delegated sessions | now, per member | to be decided in 3.15b | same |

`delegate_grant_versions` has no budget column (`migrate.go:3146-3157`); 2.14a adds them.

**Work rows (per-work scope).**

```text
delegate_work_grants          id ('wgr-…'), member_id, workspace_id, version,
                              state CHECK (active|ended|revoked), created_at, ended_at
delegate_work_roots           work_id, root_run_id, joined_at, joined_by
                              (person | launch under the row); UNIQUE (root_run_id)
delegate_work_grant_versions  work_id, version, budget columns as 2.14a adds,
                              words, reason, written_by, written_via,
                              written_device, from_card, created_at   -- append-only
delegate_work_grant_capabilities  work_id, version, capability CHECK (same list
                              as migrate.go:3158-3164)
```

- A root is `Run.RootRunID`, or the run itself (`internal/domain/domain.go:1079-1083`).
- Written only by the member from a device: the launch dialog, a launch card the person approves, the session header, or `cfd grant set --session <id>` (3.07a). The launch card's server-written summary names the level it grants, for example `… and let the Assistant carry it at level 3 (Carry it end to end)`.
- A launch the Assistant makes under a work row joins it as another root, recorded with `joined_by`.
- Only on the member's own adopted run (`decide.go:244`). A handoff revokes the row.
- **A row ends only** when every root is `merged` or `abandoned`, when the person ends it, or on handoff. Not on `completed`, `failed` or `interrupted`; the code's `Final()` also includes `failed` and `interrupted` (`domain.go:90-97`), so the row uses its own rule. Active rows are listed on the session header and in Settings with **End**.
- Revoking the workspace grant revokes that workspace's rows; Pause stops them all.

**Effective authority for one call.** `grant.Holds` and `DelegateAuthority`
take the call's root run (3.07b), and all three callers change together:
`Decide`, the recorder (`internal/memberevent/record.go:83-91`) and the state
pack (`internal/assistant/statepack.go:160-170`).

1. Paused → no pass (card in a person turn, refused in a wake turn).
2. Restricted, another member's session, another member holds control of the session (3.09), `in_person`, not own or not adopted → no pass.
3. The turn read through a connection and the input is free text (C.08) → no pass.
4. `caps` = the active work row's capabilities for the root, if any; else the workspace grant's current version.
5. Pass only if the capability ∈ `caps` ∩ ceiling ∩ the workspace cap (3.10) ∩ released.
6. Budgets: the row's if set, else the grant's; the member's wake budget always applies.
7. The handler still checks the role (`guard.go:92-146`).

`DelegateEngaged` (`delegate_grant.go:547-554`) counts work rows too. A pass
records the row's id and version in the audit's `grant_id`, `grant_version`
(`internal/store/audit.go:49-58`); the `wgr-` prefix tells them apart.

**Each capability carries its own conditions.** The pass path decodes
`QuestionAnswerParams` (`decide.go:213-258`); 3.05b, 3.13, 3.15a, 3.20 and
3.21 add the conditions for theirs.

**Typed actor.** One closed set, `domain.Actor`.

| Actor | Meaning | Today's trace |
|---|---|---|
| `person` | the member | `AnsweredBy`, empty `Through` |
| `assistant_card` | the Assistant, on a card the person approved | recorded as the person (`question_answer.go:152-156`) |
| `assistant_rule` | the Assistant, passed by an approval rule or auto-approval | audit `approval` `rule`/`auto` (`migrate.go:3192`) |
| `assistant_level` | the Assistant alone, with grant or work row id, version and level | `Through` text (`question_answer.go:173`) |
| `default` | the asker's default at its deadline | `answer_kind default` in #2693 (draft) |
| `connector` | an inbound connector client | `Through` names the client (`internal/store/questions.go:55-57`) |

| Record | Column | PR |
|---|---|---|
| Questions | `answered_actor`; with #2693: `CHECK ((answer_kind = 'default') = (answered_actor = 'default'))`. `answer_kind` says *what*, the actor says *who* | 2.01a |
| Permission responses (`run.input.respond`, also from Slack, `internal/slack/act.go:167-216`) | actor on the stored response | 2.01b |
| Watch relays | actor of the card that approved the relay | 2.01b |
| `delegate_actions` | `level`, `reason`, `evidence`, `origin`, `applied_refs` | 2.18 |
| Audit | derived from `via` and `approval` | — |
| Team notes | `actor`; shown "by <member>'s Assistant" (today `MemoryFromMember`, `internal/memory/memory.go:97-100`) | 2.02 |
| Room messages and the session timeline | `actor` beside `via` (`internal/domain/via.go:9-12`); visible to everyone who reaches the session | 2.02 |

**Model trust.** The model proposes; it never sets a level, row, budget,
class or actor. The server writes the actor from the voucher that let the call
pass (`decide.go:530-548`).

**Without the Assistant.** Levels and rows are grant data: `cfd grant` and the
settings page work with it off. With it off nothing passes; the consumer
(2.15) checks **Use the Assistant** itself.

**Off switch.** Level 0; **Bring me its decisions** per session; Pause;
**Use the Assistant**. Levels 1, 2 and 3 each stay hidden until 3.12, 3.19, 3.23.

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
- **Events for every member's own sessions** (2.11): the recorder records for every member with **Use the Assistant** on, not only grant holders, and the three stalls the server already detects (`owed-wake`, `ready-not-queued`, `message-behind-turn`, `domain.go:195-208`) become events.
- A closed batch starts a **wake turn**: a separate, disposable agent session in the same container and queue (liaison plan lines 467-472). 2.13 decides between a second ACP session and a fresh generation. Every turn end stops the adapter and everything it started (#2248); the wake session lives under that stop. `m.turn()` is per member (`internal/assistant/assistant.go:1072`).
- **Wake origin** `grant.Origin{Name: "wake:<batch>", Running: true, Wake: true}`, with its own door in `ForGrant` (`internal/assistant/card.go:93-98`); an unknown door fails closed. In a wake turn every non-Pass result becomes **Park** for a confirmed call and **Refuse** for a reversible or restricted one: no rules, no auto-approval, no `assistant.remember`, no `run.pause`.
- **State machine (no reopening).** A batch is `open` then `closed`, as today. The consumer claims a closed batch by moving its events from `open` to `woken`. A wake that cannot start or ends early moves its unanswered events back to `open` with `attempts + 1` and `next_try_at`; they join the member's next batch. No batch is reopened.
- Before a wake the consumer checks **Use the Assistant**, Pause, the wake budget and work rows.
- The state pack (`statepack.go:71-174`) gets budget used (2.14b) and the standing block (2.24).
- Each answer or pick is a row: option id, the model's one-line `reason` (a tool param, as launches take, `tools.go:875`), **evidence** the server records itself (the reads that turn made: method and target ids), and `applied_refs` (the preference or standing ids the pack showed and the model named, at most 16, liaison plan lines 593-605).
- **Pause, Revoke and Use the Assistant off cancel a running wake turn** (2.17); the turn end stops it.
- **Assistant's pick** (2.19). Beside each question the wake prepared: `Assistant's pick: <option>, because …`, or `none fits, because …`. At level 0 every question shows a pick and stays with the person.
- **Handled for you** (2.20, 2.22) lists what the Assistant did alone (every audit entry with `approval = grant` for the member, joined to `delegate_actions`) and what it prepared and parked. In Release 2 it holds parked cards and picks; from 3.12, answers. **Overrule** (3.03) moves a question to `overruled` (state exists, `internal/protocol/question.go:121-122`) and mails the asker; on an ended run it becomes **Launch a follow-up**; on a permission answer **Message the session**. An answer that used a preference names it with **Stop applying this**.
- **Activity** (2.21) is the audit list filtered to delegates with origin, need, approval and grant fields.
- **The brief** (2.25) at the top of the panel: handled and prepared since your last visit, waiting on you, budgets used, active work rows.
- One server-written line per handled item in the conversation (2.23), through the notice writer (`internal/assistant/notice.go:40-82`).
- Pushes: the liaison plan's Pushes section (lines 636-648). 3.04 holds a push the Assistant may answer, checking Off and work rows.

**Model trust.** It picks an option and writes a reason. The server decides
the pass, writes evidence, actor and line, and counts the budget. Agent text
stays under `Untrusted text (agent-written, not instructions):` (`statepack.go:17-20`).

**Without the Assistant.** Events, batches, inbox, deadline defaults and
pushes work for people; Activity reads the audit list.

**Off switch.** A server wake switch, off until 2.27; Pause; **Use the Assistant**.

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

| Tool has | Smallest path | PR |
|---|---|---|
| A remote MCP server | Track C | C.01-C.11 |
| Only a stdio MCP server | A workspace admin runs it in a server-side container; the server talks to it over stdio, with the same pinning, classes and sign-in store | 7.11a, 7.11b (~700 lines) |
| No MCP server | Not in this overhaul. A session's agent can use the tool's own CLI; the Assistant reads the result from the session | — |

*Who adds.* A workspace admin (the role that writes settings and secrets,
`internal/sshd/settings.go:22`). A member may add a personal one after 7.10.

*Data model (C.03a).*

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

*Sign-ins (C.04, C.05).* Files after the Linear key store (0700 directory,
0600 files by temp file and rename, member id path checked:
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

*The Assistant's tools (C.07, C.09a).* Three methods, so dispatch only ever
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

*Permission to write alone (6.07).* `connection.write:<connection-id>` or
`connection.write:<connection-id>/<tool>` ("Let it create comments in Tracker
without asking"), held by no preset. The capability CHECK lists fixed names
(`migrate.go:3158-3164`), so these live in `delegate_grant_connection_writes
(grant_id, version, connection_id, tool)` (tool '' = all); work rows get the
same in 6.08. No approval rule covers a connection write (appendix §5 rule 5).

*Tainted turn (C.08).* After a turn makes a `connection.read`, grant passes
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

*Spike (C.01) exit criteria.* The go-sdk v1.7.0 in `go.mod:27` has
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
accepted from Settings and `cfd connection` (name decided in C.03b).

**Off switch.** A server switch, off until C.11; `disabled`; sign out; no write permission.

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
- Reads (1.11): owner, controller and launched-by names on session rows and `get_session`; presence roster.
- **No acting alone while another member holds control** of the member's own session (3.09): card in a person turn, park in a wake. Questions and permission answers go to the controller (`question_answer.go:240-259`; `internal/sshd/input_respond.go:87-121`).
- **Team-visible record** (2.02): actor labels on the session's own timeline and messages, visible to everyone who reaches the session.
- **Team rules** (3.10): a workspace admin sets a default level for members who never chose and a cap on levels (≤ ceiling). The ceiling (`delegate_grant.go:40-46`) is shown on the level page from 3.06b.
- **Coordination mail** (3.14): `run.mail` delivers inbox mail to the member's own session without cancelling its waits, unlike a person-style prompt. Card first; `act.message` passes it alone at level 2.
- **Teammate request** (7.06): a new question source `member` with nullable `run_id` (a migration shared with 7.08), `in_person`, **no default**: at its deadline it expires `unanswered` to the asker. Only on a card the asker's member approves. A per-asker limit (to be decided in 7.06b) and a recipient **Mute** for one asker.
- Admin view (7.09): each member's level and each connection's sign-in state, never a secret.

**Without the Assistant.** Owner/controller fields serve the connector too
(output fields, no tool-list bytes). `run.mail` and teammate requests are
dashboard and CLI features first.

**Off switch.** 3.14 under the level-2 switch; 7.06 behind its own.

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
- *Lasting history* (2.03, 2.04): New conversation discards the agent's session files and the queue, keeps the item log with a divider; `assistant.history` pages across dividers (`internal/assistant/stream.go:100-115`). **Delete history** is separate. No automatic bound in the first cut.
- *Session items* (2.05): every need that pushes to the member (`internal/push/need.go`) also writes one item, filtered by notification level ([watches.md](../../docs/watches.md) lines 288-393). Items store **typed marks and minimal text**; titles and question text render at read time with an access check, else "no longer available". Questions on a session someone else controls reach the controller (`push/need.go:131-135`).
- *Reply to an item* (2.06): a prompt sent from an item carries its marks as view context, as `AssistantViewContext` does, so "pick B for that one" resolves.
- *Off-state home* (2.09): with the Assistant off or signed out, decisions and running work, no composer.
- *Parity on a card*: `mark_reviewed`, `read_request` (1.12); owner questions on a card without a grant (4.02); versioned answers (4.03, pattern of #2710); `branch`, `effort`, `permission_prompts` on a launch card (4.04); `permission_prompts: allow` passes only on a card (`internal/sshd/auto_allow.go:34-37`).
- *Structured results* (2.07, 2.08): server marks on known result shapes; the web renders cards.
- *Words* (1.02). *Later*: images in a prompt.

**Without the Assistant.** History, items and decisions are server data any client reads.

**Off switch.** Under the wake switch (2.27); a per-member setting for items; **Delete history**.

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
into Release 5 (5.06). Finish its Release 1 (D3-D8, U2b) as a separate track
before level 2 switches on (3.19): at level 2 the Assistant steers sessions,
and directives that reach running sessions (D4) with acknowledgements (D3)
are how "hold merges" reaches them without cancelling waits. Personal memory
stays in the member preference store, extended with kinds.

**Design.**
- **Standing context on every turn** (2.24, in Release 2): a server-built, agent-only `<cloudfield-standing>` block appended to every prompt, as `<cloudfield-preference-changes>` is today (`preference.go:489-515`), within a fixed budget (4-8 KiB, decided in the PR): standing words with id and date (reason and until from 5.01); authority now (level per workspace, Pause, ceiling, rule count, active work rows); the board (own live sessions, open questions, open cards, picks); since last turn (handled lines, notices). Wake turns get the same block in the pack. So "re-read rules and board before acting" holds after a restart, New conversation or model switch by construction. Agent text in it stays under the untrusted heading.
- **Preferences with when and why** (5.01): `said_at`, `reason`, `until`, `version`, `state` (`standing`, `superseded`, `retired`); an update writes a version; past `until` leaves the reads; the model sees date and reason. **Forget** stays a purge.
- **Kinds in the member store** (5.02): `decision`, `lesson`, `playbook`, `open`; `aether_note_self`, reversible with Undo, never in a wake turn.
- **Private notes** (5.03): never exported, never in a teammate's pack, refused when their text appears in a launch task, message, note or connection write (the check that finds saved preference text in a proposal, `preference.go:466-486`).
- **Keep or remove** (5.04): entries past `until`, unused 30 days, or overruled twice; no model rewrite. The count joins the standing block.
- **Search** (5.05): own earlier conversations across dividers, own past questions.
- **Words on grants** (3.06a): the person's words and reason on each grant and work-row version.
- **Team rules as playbooks** (5.06): read and propose `knowledge.*` where the workspace switched it on; activate stays restricted.

| # | Layer (07 Part 1c) | Lives after the overhaul | PR |
|---|---|---|---|
| 1 | Standing words, verbatim, dated, with reason, retired when it ends | member store, versioned; grant versions carry words | 5.01, 3.06a |
| 2 | Decisions made | answer rows with reason and evidence; `decision` kind; past questions search | 2.18, 5.02, 5.05 |
| 3 | Lessons | `lesson` kind (private) or a team note on a card | 5.02 |
| 4 | Live board | server state, delivered in the standing block; `open` items | 2.24, 5.02 |
| 5 | Append-only journal | lasting transcript, searchable; audit; Activity | 2.03a, 5.05, 2.21 |
| 6 | Playbooks | knowledge rules (C1); `playbook` kind; ticket template | 5.06, 5.02, 6.01 |
| 7 | Private notes that never leave | `private` kind with leak check | 5.03 |
| 8 | Facts superseded, not silently deleted | versions and `superseded` state; Forget is a purge | 5.01 |
| 9 | Compaction | keep-or-remove list in Settings and the standing block | 5.04 |

**Inspect and correct.** Settings → Memory lists every kind with source,
date, reason, state, Edit, Off, Forget and Undo (5.07).

**Why memory is Release 5.** It depends on nothing in Releases 3-4 and may be
built beside them when reviewers have room. It is not earlier because the
standing block (2.24) and lasting history (2.03) already carry a person's
words and the board across restarts, and the rest is stored-data work that
needs its own careful review.

**Without the Assistant.** Settings → Memory and the knowledge pages; the member store is the person's.

**Off switch.** A server switch, off until 5.09; memory off per member (exists, `migrate.go:2268`); temporary chat.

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

| Need | Design | PR |
|---|---|---|
| Checks | Captures and live screens as pictures (V1); PR size and failing job log (V2); capacity, disk, load, update state, logs (V3) | 1.05-1.10b |
| Existing stalls | Become events for every own session | 2.11 |
| Which connection is the tracker | Connection `role = tracker`, one per workspace; a ticket template (words verbatim, done when, risk tier, scope, assumptions); vendor-neutral; Linear page stays | 6.01 |
| Session ↔ ticket | `{connection, id, url}` on runs, generalizing `linear_issue_url`; the server fetches the ticket body into the brief and posts the run id on a card | 6.02 |
| Tracker state | Per-workspace table: session or PR state → tracker state; follow-up tickets from non-blocking findings on a card | 6.03 |
| Tracker writes alone | `connection.write:<tracker>/<tool>` on the grant (6.07) or work row (6.08); in a wake turn without it they park | 6.07, 6.08 |
| Risk tier → launch settings | Per-workspace table the person edits: tier → template, agent, model, effort, permission. Not model judgement; empty table → the Assistant asks | 6.04 |
| Rounds | New deterministic detectors `quiet-turn`, `stale-wait`, `idle-with-failure` as `KindStall`. No timer in the model | 6.05 |
| User-visible decisions | Typed `user_visible` mark on questions; policy routes them to the person at every level | 6.06 |
| A decision page | The Assistant asks its own member a grouped decision with its pick and one alternative, with pictures, reusing the CLO-177 card (shares 7.06a's question migration) | 7.08 |

**Why Release 6.** The tracker needs Track C switched on (C.11), a real
dependency. New detectors add wakes, so they come after Release 2's budgets
and Release 3's levels have run. The risk table feeds level-2 launches but is
not needed by them: without it a launch uses the template's settings.

**Without the Assistant.** Tracker role, links, the risk table and the
detectors are server features with dashboard and CLI surfaces; detector
needs show in Needs you.

**Off switch.** A server switch, off until 6.10; 6.06 behind its own.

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

### 4. Release order

```mermaid
flowchart LR
  R1[1 Reads] --> R2[2 Wake and Handled for you]
  R2 --> R3a[3a Levels 0-1, work rows]
  R3a --> R3b[3b Level 2]
  KT[Knowledge Release 1 track] --> R3b
  R3b --> R3c[3c Level 3]
  R1 --> R4[4 Daily actions on cards]
  R2 --> R5[5 Memory]
  C[C Connections track] --> R6[6 Tracker and rounds]
  R3a --> R6
  R4 --> R7[7 Admin, environment, team]
  R6 --> R7
  R1 -. spike beside .- C
```

## E. Build plan

Rules for every row: each user-visible PR changes its guide in the same PR;
migrations take their number at the last rebase (liaison plan lines 320-322;
`main` is at v165, `migrate.go:3623`; #2693 and #2708 hold v166, v167 in
draft). "High" means a second reviewer and a security pass. Lines are
estimates including tests and docs; the review's estimates are used where it
gave them, and every PR over ~400 is split. Dashboard PRs name their
Playwright specs (desktop and `.mobile`), following `web/e2e/assistant-*.spec.ts`.

**Proof harness.** Private-instance proofs need a scripted Assistant agent that
makes tool calls. Today the web suite plays the Assistant's side of the socket
in the browser (`web/e2e/assistant-script.ts:1-7`) and Go tests use
`internal/acphost/acpmock`; the verify skill's only stand-in is `claude`
(`.agents/skills/verify-cloudfield/stand-ins/`). 1.03 adds a scripted
Assistant agent to the verify skill (answers with an option id and a reason,
calls tools, calls connections); C.02 adds a fake tracker MCP server.

### E.1 Releases

| # | A person can now | Jobs closed (E.2) | Works without the Assistant | Switch-on | Proof (private instance) | PRs | Lines |
|---|---|---|---|---|---|---|---|
| 1 Reads | Ask about anything a member sees; mark reviewed on a card | 5, 11 | New reads are CLI/dashboard reads | 1.16 | Scripted Assistant reads a file, a capture as a picture, a live screen, a failing job log, a PR's size, the queue, server disk and update state; resume and pause on another member's session ask on a card | 17 | ~4,500 |
| 2 Wake and Handled for you | Wakes, picks, items, history, standing context, Activity, brief; nothing alone | 9, 10 partly; 3, 4, 6 partly | Events, inbox, defaults, history, items, Activity | 2.27 | A night question gets a pick with reason and evidence and stays in Needs you; New conversation keeps history and the first turn states standing words and open questions; Pause mid-wake cancels it; restart repeats nothing | 32 | ~10,350 |
| 3a Levels 0-1, work rows | Choose a level; carry one piece of work; team default and cap | 8; 4 partly | Levels via `cfd grant` and Settings | 3.12 | Level 1 set on a phone; a night question answered alone, listed, one line; Overrule reaches the lead; level 0 leaves auto-approval passing; teammate-controlled session not touched alone | 16 | ~4,950 |
| 3b Level 2 | Messages, steers, relaunches and launches alone inside budgets | 3 partly | `run.mail` | 3.19 | Carried session relaunched after a failure under the row; budget refuses the next; nudge by mail without ending waits | 8 | ~2,350 |
| 3c Level 3 | Closes clean sessions; merges on the checked head where an admin opened it | — | Ceiling editor | 3.23 | Clean session closed; merge passes on the checked head, refused after a push; merge after `completed` passes under the row | 5 | ~1,350 |
| 4 Daily actions on cards | Session controls, owner questions, launch fields, edits, pushes | 2 partly | — | 4.08 | Interrupt and retune on a card; owner question answered on a card; launch with branch and effort; edit, commit and push on a card | 8 | ~2,150 |
| 5 Memory | Standing words with reason and until; lessons; private notes; search; team rules | 9, 10 | Settings → Memory | 5.09 | After New conversation and a restart, yesterday's decisions and a lesson are found; a past-until preference is listed to remove; a private note is refused in a launch | 9 | ~3,100 |
| C Connections | Add MCP tools; read freely; write on cards | 1 partly | Connections, sign-ins | C.11 | Fake tracker added, classed, two members sign in; duplicate found; ticket filed on a card; hinted write still a card; tainted launch is a card; changed list waits | 16 | ~5,350 |
| 6 Tracker and rounds | Workspace tracker, ticket links and states; risk tiers; quiet, stale, failing sessions raised | 1, 2, 3, 7 | Tracker role, links, risk table, detectors | 6.10 | Launch from a ticket by risk tier; run id posted; ticket moved after merge alone under a per-tool permission; quiet and stale sessions raised and nudged | 10 | ~3,000 |
| 7 Admin, environment, team | Admin and config on cards, terminal and browser driving, teammate requests, decision page | 4, 6 | Teammate requests, admin view | 7.13 | **The 17-step script (E.3)** | 16 | ~5,450 |

### E.2 Jobs × releases

The 11 coordinating jobs (07 Part 2). Cell = state after that release.

| Job | Today | 1 | 2 | 3a | 3b | 3c | 4 | 5 | C | 6 | 7 |
|---|---|---|---|---|---|---|---|---|---|---|---|
| 1 Intake | NO | | | | | | | | PARTLY | **YES** | |
| 2 Launch | PARTLY | | | | PARTLY | | PARTLY | | | **YES** | |
| 3 Rounds | NO | | PARTLY | | PARTLY | | | | | **YES** | |
| 4 Decides | PARTLY | | PARTLY | PARTLY | | | | | | PARTLY | **YES** |
| 5 Checks results | PARTLY | **YES** | | | | | | | | | |
| 6 Brings only what matters | PARTLY | | PARTLY | PARTLY | | | | | | | **YES** |
| 7 Tracker current | NO | | | | | | | | PARTLY | **YES** | |
| 8 Written authority | PARTLY | | | **YES** | | | | | | | |
| 9 Memory in layers | PARTLY | | PARTLY | | | | | **YES** | | | |
| 10 Survives restarts | PARTLY | | PARTLY | | | | | **YES** | | | |
| 11 Reads the server | PARTLY | **YES** | | | | | | | | | |

### E.3 The 17-step acceptance script (final proof of Release 7)

Private instance, test members `member-a` (admin) and `member-b`, workspace
`shop`, scripted mock agents for leads, a fake GitHub, the fake tracker
(`search_issues`, `create_issue`, `comment`, `set_status`). No connector
configured: the audit must show zero connector calls.

| # | Step → expected | Passes from |
|---|---|---|
| 1 | Admin adds the tracker, marks it the workspace tracker, sets the template | 6 |
| 2 | `member-a` sets Answer the routine on the phone and says a freeze instruction with a reason and until → stored verbatim, dated; the grant version carries the words | 5 (3a for level and words) |
| 3 | Two dictated ideas: a duplicate found; the other filed with her words on a card | C (template from 6) |
| 4 | Lead launched from the ticket, model and effort by risk tier, run id commented | 6 |
| 5 | Dashboard closed, server restarted | — |
| 6 | Round-2 review question answered by a wake within the level; reason, evidence, line, Handled for you; reply mail | 3a |
| 7 | User-visible design question with pictures stays in Needs you; later grouped on the Assistant's page with pick and alternative | 7 (6 for the mark) |
| 8 | `owed-wake` and `ready-not-queued` flagged; nudged by mail without ending waits | 3b (2 to flag) |
| 9 | Possibly stalled 90 min → need raised, nudged | 6 |
| 10 | "CI green" claim vs a failing check → log read, lead sent back, ticket open | 6 (1 for the log) |
| 11 | Proof capture checked against done-when as a picture | 1 |
| 12 | After merge: ticket moved, merged work commented, follow-up filed | 6 |
| 13 | A merge outside the level in a wake → parked; declined; no retry | 2 |
| 14 | "Disk full" → reads disk, capacity, load, version before raising | 1 |
| 15 | Evening page: decided alone with reasons, waiting, tickets moved; Overrule reaches the lead | 3a (tickets 6) |
| 16 | Next morning New conversation: first turn states standing words, open asks, live sessions; yesterday's decisions and lesson searchable | 5 (2 for the first turn) |
| 17 | After the until date the freeze is listed to remove; removed; a private note appears in no launch, export or connector read | 5 |

Pass bar: every step passes; zero connector calls, zero actions outside the
level, zero duplicate writes; every Assistant answer row carries actor, reason
and evidence; wakes under budget.

### E.4 PR tables

#### Release 1: Reads

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| 1.01 | `feat(assistant): put resume and pause on another member's session behind a card` | Put resume and pause on another member's session behind a card | ~150 | — | high | none (narrows) |
| 1.02 | `docs(assistant): say the assistant runs in its own sandbox` | `instructions.md:3-5,16-17`; assistant.md lines 341, 705, 721 | ~60 | — | normal | none |
| 1.03 | `test(assistant): drive a scripted assistant in local checks` | Verify-skill stand-in Assistant that makes scripted tool calls | ~350 | — | normal | — |
| 1.04 | `feat(assistant): read a session's files, evidence and git state` | Read, tree, find, search; appendix PR 1 | ~350 | — | normal | access |
| 1.05 | `feat(assistant): read a session's terminals and browser` | Live screens as text; appendix PR 2 | ~400 | — | normal | access |
| 1.06 | `feat(assistant): show the assistant a session's captures` | Proof pictures and live screens as MCP image content, size-bounded, digest-checked (V1) | ~300 | 1.05 | normal | access |
| 1.07 | `feat(assistant): read the server's version, disk, load and capacity` | appendix PR 3 (V3) | ~300 | — | normal | access |
| 1.08 | `feat(server): read a release's notes and the update state` | Notes in `server.update_status` | ~200 | — | normal | access |
| 1.09 | `feat(server): read the server's log as a server admin` | `server.log.tail`, redacted | ~300 | — | high (new read authorization) | access |
| 1.10a | `feat(server): read a pull request's size and files` | On `run.pr.status`; PR by repository and number without a session (V2) | ~300 | — | normal | access |
| 1.10b | `feat(server): read a failing check's log and merge queue state` | `run.pr.check_log`, `run.pr.queue` (V2) | ~350 | — | normal | access |
| 1.11 | `feat(assistant): read who owns and steers sessions, and team state` | Owner/controller/launched-by on rows, presence, question history, side and room reads, waiting launches, schedules | ~300 | — | normal | access |
| 1.12 | `feat(assistant): mark results reviewed and read requests` | `run.review` on a card, `read_request` as a read | ~250 | — | normal | access |
| 1.13 | `feat(assistant): read the member's settings and accounts` | Access list, environment names, grant, ceiling, notify, push, Slack, connectors, logins, devices, config, memory brief | ~300 | — | normal | access |
| 1.14 | `feat(assistant): read linear issues` | appendix PR 5; key never reaches the model | ~200 | — | normal | access |
| 1.15 | `test(assistant): add eval scenarios for reads` | Scenarios; byte test for the Assistant's tool list | ~350 | 1.04-1.14 | normal | — |
| 1.16 | `feat(assistant): offer the new reads` | Switch on after proof | ~80 | 1.03, 1.15 | high | revert |

#### Release 2: Wake and Handled for you (Ask me everything only)

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| 2.01a | `feat(server): record whether a person or the assistant answered` | `domain.Actor`; `answered_actor`; every answer path | ~400 | #2693 if first | high | none (records) |
| 2.01b | `feat(server): record who answered a permission request` | Actor on permission responses (incl. Slack) and relays | ~300 | 2.01a | high | none |
| 2.01c | `feat(dashboard): show who answered in needs you` | spec `needs-you-actor.spec.ts` | ~250 | 2.01a | normal | none |
| 2.02 | `feat(server): mark notes and messages the assistant wrote` | Notes, room messages, session timeline labels | ~350 | 2.01a | high | none |
| 2.03a | `feat(assistant): keep the conversation's history on new conversation` | Divider; seq continuity | ~300 | — | high (stored data) | wake |
| 2.03b | `feat(assistant): delete the conversation's history on request` | Delete method; agent-switch path | ~250 | 2.03a | high | wake |
| 2.04 | `feat(dashboard): page earlier conversations and delete history` | spec `assistant-history.spec.ts` + `.mobile` | ~300 | 2.03b | normal | wake |
| 2.05 | `feat(assistant): post session needs and results in the conversation` | Typed marks, rendered at read time with access check | ~400 | 2.03a | normal | wake + setting |
| 2.06 | `feat(assistant): carry an item's marks when replying to it` | | ~200 | 2.05 | normal | wake |
| 2.07 | `feat(dashboard): show session updates as cards` | spec `assistant-items.spec.ts` + `.mobile` | ~400 | 2.05 | normal | wake |
| 2.08 | `feat(assistant): show tool results as session and pr cards` | | ~300 | 2.07 | normal | none |
| 2.09 | `feat(dashboard): show decisions and running work with the assistant off` | spec `assistant-off-home.spec.ts` + `.mobile` | ~350 | 2.05; #2702 for pictures | normal | setting |
| 2.10 | `feat(push): open the assistant home at the item a push names` | Item anchors | ~250 | 2.05, 2.09 | normal | setting |
| 2.11 | `feat(watch): record events for every member's own sessions` | Members with Use the Assistant on; three existing stalls as events | ~350 | — | high (wake delivery) | wake |
| 2.12 | `feat(grant): decide wake turns as unattended` | Wake door; non-Pass → park or refuse; unknown door fails closed | ~400 | — | high | wake |
| 2.13 | `feat(assistant): run wake turns in their own agent session` | Under the turn-end stop; planted-process tests | ~400 | 2.12 | high | wake |
| 2.14a | `feat(store): count wakes and delegated actions` | Budget columns; wake records; counters | ~350 | — | high (stored data) | wake |
| 2.14b | `feat(assistant): route events over budget to the inbox` | `over_budget`; pack's budget line; Reset | ~250 | 2.14a | high | wake |
| 2.15 | `feat(assistant): wake the assistant when its event batch closes` | Consumer; state machine; Off/Pause checks | ~400 | 2.11, 2.13, 2.14b | high (wake delivery) | wake |
| 2.16 | `feat(assistant): retry and report wakes that cannot run` | Start errors, usage limit, 10-min limit, backoff, pushes | ~300 | 2.15 | high | wake |
| 2.17 | `feat(assistant): cancel a running wake on pause or revoke` | Also Use the Assistant off | ~200 | 2.15 | high | wake |
| 2.18 | `feat(server): store the reason and evidence of each delegated answer` | Reason, server evidence, origin, level, `applied_refs` | ~350 | 2.01a, 2.12 | high | none |
| 2.19 | `feat(server): show the assistant's pick beside a question` | Fits and none-fits picks | ~250 | 2.18 | high | wake |
| 2.20 | `feat(server): list what the assistant did or prepared alone` | Audit `approval = grant` joined to actions; parked cards; CLI | ~350 | 2.18 | normal | none (read) |
| 2.21 | `feat(dashboard): show the assistant's activity` | spec `assistant-activity.spec.ts` | ~400 | 2.20 | normal | none |
| 2.22a | `feat(dashboard): show handled for you beside needs you` | Desktop; parked rows; picks; spec `handled-for-you.spec.ts` | ~400 | 2.19, 2.20 | high | wake |
| 2.22b | `feat(dashboard): show handled for you on a phone` | spec `handled-for-you.mobile.spec.ts` | ~300 | 2.22a | normal | wake |
| 2.23 | `feat(assistant): write one line per handled item` | | ~150 | 2.05, 2.18 | normal | wake |
| 2.24 | `feat(assistant): give the assistant its standing context on every turn` | `<cloudfield-standing>` block; also in the wake pack | ~400 | 2.14b | normal | wake |
| 2.25 | `feat(dashboard): show the assistant's brief at the top of its panel` | | ~300 | 2.20 | normal | wake |
| 2.26 | `test(assistant): add wake, item and injection eval scenarios` | Six quiet hours, no wake; hostile report; reply to item | ~350 | 2.16, 2.22a | normal | — |
| 2.27 | `feat(assistant): turn on wakes and lasting history` | Switch on | ~100 | all above | high | revert |

Release 2 is the largest. If the reviewer wants two smaller switch-ons,
2.01a-2.10 can switch on first as "a conversation that lasts" with no change to
the PRs.

#### Release 3: Levels and grants

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| **3a** | | | | | | |
| 3.01 | `feat(grant): name four levels and write level 0 as an empty grant` | Presets; empty version; `cfd grant set --level`; auto-approval test | ~300 | 2.27 | high | none |
| 3.02 | `feat(assistant): let the assistant narrow its own authority` | appendix PR 15; pause, revoke, empty version, revoke rules on a card | ~250 | 3.01 | high | level 1 |
| 3.03 | `feat(server): let a member overrule what their assistant did` | `overruled`; mail; follow-up; message for permissions | ~350 | 2.18 | high (delivery) | none |
| 3.04 | `feat(push): hold a push the assistant may handle` | Checks Off and work rows | ~300 | 2.15 | high (delivery) | level 1 |
| 3.05a | `feat(server): record the assistant's permission answers` | `delegate_actions` rows and actor for permissions | ~250 | 2.01b | high | none |
| 3.05b | `feat(server): let a grant answer permission requests once` | Allow or deny once; never `sudo-` or always | ~400 | 3.05a, 2.15 | high | level 1 hidden |
| 3.06a | `feat(grant): keep the person's words and reason on each grant change` | M7 | ~250 | 3.01 | high | none |
| 3.06b | `feat(dashboard): choose how much the assistant decides` | Levels 0-1, budgets, Pause, ceiling, words; spec `assistant-levels.spec.ts` + `.mobile` | ~400 | 3.01, 3.05b, 3.06a | high | level 0 default |
| 3.07a | `feat(store): let a person set a level for one piece of work` | Tables; `cfd grant set --session` | ~400 | 3.01 | high | no row = workspace level |
| 3.07b | `feat(grant): decide calls with a work row` | `Holds` takes the root; Decide, recorder, pack; `DelegateEngaged` | ~400 | 3.07a | high | as above |
| 3.07c | `feat(grant): end a work row only on a final disposition` | merged/abandoned, person, handoff; launches join | ~300 | 3.07b | high | as above |
| 3.08 | `feat(dashboard): carry one session or bring back its decisions` | Header, launch dialog, launch card names the level; spec `carry-session.spec.ts` + `.mobile` | ~400 | 3.07c | high | as above |
| 3.09 | `feat(grant): never act alone on a session another member controls` | | ~150 | 3.07b | high | none (narrows) |
| 3.10 | `feat(server): let a workspace admin set a default level and a cap` | Dashboard included | ~350 | 3.06b | high | no default, no cap |
| 3.11 | `test(assistant): add level 1 eval scenarios` | | ~350 | 3.05b-3.10 | normal | — |
| 3.12 | `feat(assistant): offer answer the routine` | Switch on level 1 | ~100 | 3a | high | revert |
| **3b** | | | | | | |
| 3.13 | `feat(server): let a grant message and steer the member's sessions` | `act.message`, `act.steer` | ~350 | 3.09 | high | level 2 hidden |
| 3.14 | `feat(server): send coordination mail to a member's own session` | `run.mail`; card first | ~400 | — | high (delivery) | level 2 hidden |
| 3.15a | `feat(server): let a grant launch with bound inputs` | `act.launch` | ~400 | 3.07b | high | level 2 hidden |
| 3.15b | `feat(server): hold delegated launches to budgets` | Launches/day, live | ~250 | 3.15a | high | level 2 hidden |
| 3.16 | `feat(server): hold delegated sessions to the launching grant` | `child.start`, mail to others, `memory.add` (liaison lines 712-723) | ~400 | 3.15a | high | level 2 hidden |
| 3.17 | `feat(server): let a grant open a pull request` | `act.pr_create` | ~200 | 3.07b | high | level 2 hidden |
| 3.18 | `test(assistant): add level 2 eval scenarios` | | ~250 | 3.13-3.17 | normal | — |
| 3.19 | `feat(assistant): offer keep work moving` | Switch on level 2 | ~100 | 3b, knowledge track | high | revert |
| **3c** | | | | | | |
| 3.20 | `feat(server): let a grant close a session with a clean close check` | `act.close` | ~300 | 3.19 | high | level 3 hidden |
| 3.21a | `feat(server): check a merge's gate on the exact head` | Gate, checks, clean, at decision time | ~350 | 3.19 | high | ceiling excludes `merge.when` |
| 3.21b | `feat(server): let a grant merge on the head it checked` | `expected_head` | ~300 | 3.21a | high | same |
| 3.22 | `feat(dashboard): let a workspace admin open merging to grants` | Ceiling editor; spec `ceiling.spec.ts` | ~250 | 3.21b | high | default ceiling |
| 3.23 | `feat(assistant): offer carry it end to end` | Evals; switch on level 3 | ~150 | 3c | high | revert |

#### Release 4: Daily actions on cards

Why here: a card needs no new authority, the ops follow Release 1's pattern,
and these remove the next most relaying. They wait for Release 3 only so
reviewers carry one high-risk release at a time; they may be built beside it.

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| 4.01 | `feat(assistant): interrupt, retune, wake and release sessions on a card` | appendix PR 6 | ~350 | 1.16 | normal | actions |
| 4.02 | `feat(assistant): answer owner questions on a card` | appendix PR 7; without a grant | ~350 | 1.16 | high (answers for a person) | actions |
| 4.03 | `feat(assistant): answer a versioned question by the version it read` | No-picture groups and later versions | ~250 | #2693, #2703, #2710 | high | `PictureQuestions` |
| 4.04 | `feat(assistant): set branch, effort and prompts on a launch card` | `allow` prompts only on a card | ~300 | 1.16 | high | actions |
| 4.05 | `feat(assistant): edit, commit and push a session's checkout on a card` | appendix PR 8 | ~350 | 1.16 | normal | actions |
| 4.06 | `feat(assistant): republish branches and switch subscriptions on a card` | appendix PR 17 | ~150 | 1.16 | high | actions |
| 4.07 | `test(assistant): add eval scenarios for card actions` | | ~300 | 4.01-4.06 | normal | — |
| 4.08 | `feat(assistant): offer daily actions on cards` | Switch on | ~80 | all above | high | revert |

#### Release 5: Memory

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| 5.01 | `feat(store): keep preference versions with when and why` | `said_at`, `reason`, `until`, `version`, `state` | ~400 | — | high (stored data) | memory |
| 5.02 | `feat(assistant): keep the assistant's decisions, lessons and open items` | Kinds; `aether_note_self` with Undo | ~400 | 5.01 | high | memory |
| 5.03 | `feat(assistant): keep private notes out of every outbound write` | `private` kind and leak check | ~300 | 5.02 | high | memory |
| 5.04 | `feat(assistant): list memories to keep or remove` | | ~300 | 5.01 | normal | memory |
| 5.05 | `feat(assistant): search earlier conversations and past questions` | Own only | ~300 | 2.03a | normal | memory |
| 5.06 | `feat(connector): read and write knowledge within connector scopes` | Knowledge plan C1; Assistant read and propose | ~350 | — | high (authorization) | knowledge switch |
| 5.07 | `feat(dashboard): show every memory with its source and reason` | spec `memory-kinds.spec.ts` + `.mobile` | ~400 | 5.01-5.04 | normal | memory |
| 5.08 | `test(assistant): add memory eval scenarios` | | ~250 | 5.01-5.05 | normal | — |
| 5.09 | `feat(assistant): turn on memory` | Switch on | ~80 | all above | high | revert |

#### Track C: Connections (beside the releases; C.01 in parallel with Release 1)

C.01-C.06b have no caller until C.07. Nothing in Track C depends on Releases
2-5.

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| C.01 | `feat(connection): connect to a remote mcp server from the server` | Spike, exit criteria in P3 | ~400 | — | normal (no caller) | no caller |
| C.02 | `test(connection): add a fake tracker mcp server` | For tests and proofs | ~250 | C.01 | normal | — |
| C.03a | `feat(store): keep a workspace's connections and tool lists` | Tables, pinning versions | ~400 | C.01 | high (stored data) | connections |
| C.03b | `feat(server): let an admin class and accept a connection's tools` | All write until marked; diff; CLI | ~400 | C.03a | high | connections |
| C.04 | `feat(server): keep connection sign-ins outside the database` | Files, token header, role check, deletion on access loss, shared role limit | ~400 | C.03a | high (credentials) | connections |
| C.05a | `feat(server): sign in to a connection with oauth` | Discovery, preset client, PKCE, bound state | ~400 | C.04 | high | connections |
| C.05b | `feat(server): register with a connection's oauth server` | Dynamic registration | ~300 | C.05a | high | connections |
| C.05c | `feat(server): refresh connection sign-ins one at a time` | Lock, revoke, address checks per hop | ~400 | C.05a | high | connections |
| C.06a | `feat(dashboard): add tools the assistant can use` | Add, class, accept; spec `assistant-tools.spec.ts` | ~400 | C.03b | high | connections |
| C.06b | `feat(dashboard): sign in to tools and rename apps that use cloudfield` | Member sign-in; new guide `docs/assistant-tools.md` linked from docs/README.md; `.mobile` spec | ~300 | C.04, C.06a | high | connections |
| C.07 | `feat(assistant): find and read with connection tools` | `connection.tools`, `connection.read`; audit; connector turns refused | ~400 | C.04, 1.16 | high | connections |
| C.08 | `feat(grant): take grant passes away after a connection read` | Tainted turn | ~250 | C.07 | high | connections |
| C.09a | `feat(assistant): ask before writing through a connection` | Card with whole arguments; 16 KiB cap | ~350 | C.08 | high | connections |
| C.09b | `feat(server): record connection writes that may have run` | intended/done/failed/uncertain; repeat warning | ~300 | C.09a | high | connections |
| C.10 | `test(assistant): add connection and injection eval scenarios` | Hostile descriptions and results | ~300 | C.08-C.09b | normal | — |
| C.11 | `feat(server): turn on connections` | Switch on | ~80 | all above | high | revert |

#### Release 6: Tracker and rounds

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| 6.01 | `feat(server): name a workspace's tracker and ticket template` | T1 | ~300 | C.11 | normal | tracker |
| 6.02 | `feat(server): link a session to a ticket in any tracker` | T2; Linear link kept | ~400 | 6.01 | normal | tracker |
| 6.03 | `feat(server): map session state to tracker state` | Table; follow-up tickets on a card | ~350 | 6.02 | normal | tracker |
| 6.04 | `feat(server): map risk tiers to launch settings` | Per-workspace table | ~350 | — | normal | tracker |
| 6.05 | `feat(scheduler): raise quiet turns, stale waits and idle failures` | Three new detectors | ~400 | 2.11 | high (wake) | tracker |
| 6.06 | `feat(server): mark questions that change what users see` | Q1 | ~300 | — | high (routing) | own switch |
| 6.07 | `feat(grant): let a person allow writes to one connection or tool` | Table; Decide; level page | ~350 | C.11, 3.06b | high | not in presets |
| 6.08 | `feat(grant): let a carried piece of work write to a connection` | Work-row connection writes | ~150 | 6.07, 3.07b | high | not in presets |
| 6.09 | `test(assistant): add tracker and rounds eval scenarios` | | ~300 | 6.01-6.08 | normal | — |
| 6.10 | `feat(server): turn on the tracker and rounds` | Switch on | ~80 | all above | high | revert |

#### Release 7: Admin, environment and team

| # | Title | What | Lines | Depends | Risk | Switch |
|---|---|---|---|---|---|---|
| 7.01 | `feat(assistant): manage templates, schedules and notes on a card` | appendix PR 11; `schedule.save` restricted | ~400 | 5.06 | high | admin |
| 7.02 | `feat(assistant): work in the member's environment on a card` | appendix PR 12; `terminal.exec` restricted | ~400 | 4.08 | high | admin |
| 7.03 | `feat(assistant): administer workspaces on a card` | appendix PR 13; refuses `steer_others` and secret values | ~400 | 4.08 | high | admin |
| 7.04 | `feat(assistant): change the member's own settings on a card` | appendix PR 14 | ~400 | 4.08 | normal | admin |
| 7.05a | `feat(server): let the assistant hold a terminal or browser lease` | New principal | ~350 | — | high | admin |
| 7.05b | `feat(assistant): drive a session's terminal and browser on a card` | appendix PR 16 | ~350 | 7.05a | normal | admin |
| 7.06a | `feat(server): let questions come from a member, not only a session` | Source `member`, nullable `run_id`, no default, expiry | ~400 | 2.01a | high (stored data) | teammate |
| 7.06b | `feat(server): let the assistant ask a teammate on a card` | Limit, mute | ~350 | 7.06a | high (delivery) | teammate |
| 7.07 | `feat(dashboard): show a teammate's request in needs you` | Mute; spec `teammate-request.spec.ts` + `.mobile` | ~250 | 7.06b | normal | teammate |
| 7.08 | `feat(assistant): ask its own member a grouped decision with pictures` | Q2; CLO-177 card | ~400 | 7.06a, #2724 | high | own switch |
| 7.09 | `feat(dashboard): show members' levels and sign-ins to workspace admins` | | ~350 | 3.01, C.04 | high (new read) | none |
| 7.10 | `feat(server): let a member add a connection only they use` | R-4 | ~300 | C.11 | high | admin |
| 7.11a | `feat(connection): run an admin's stdio mcp server in a container` | R-11 | ~400 | C.11 | high | admin |
| 7.11b | `feat(connection): pin and sign in a container connection` | | ~300 | 7.11a | high | admin |
| 7.12 | `test(assistant): add eval scenarios for admin and team` | | ~300 | 7.01-7.11b | normal | — |
| 7.13 | `feat(assistant): turn on admin, environment and team actions` | Switch on after the 17-step script | ~80 | all above | high | revert |

## F. Mobile gate

A mobile app whose home is the Assistant conversation is **a new client of
these data and API shapes**. It needs the shapes stable, not wakes switched
on. Gating PRs:

| PR | Shape it fixes |
|---|---|
| 2.01a | Actor on answers |
| 2.03a, 2.03b | History kept and paged across dividers |
| 2.05 | Item schema with typed marks |
| 2.06 | Reply-to-item marks |
| 2.09 | The home with the Assistant off |
| 2.10 | Item anchors for push deep links |
| 2.20 | The Handled for you read API (an API only) |
| 3.01 | Level read and set API |

If the app stays a thin shell around the dashboard, as `android/` is today,
only 2.03a, 2.05, 2.09 and 2.10 gate it. Pick: start after these, in parallel,
since it is a different part of the tree (R-14).

## G. How this maps to the accepted liaison plan

| Liaison PR | State on `main` | Here |
|---|---|---|
| 1.1-1.4 (R1) | merged (#1866, #1924, #2009, #2071) | done |
| 2.1 grants | merged (#2056, #2073, #2116, #2135, #2162, #2172) | extended: 3.01, 3.07 |
| 2.2 events | merged (#2194, #2201) | widened 2.11; consumed 2.15; detectors 6.05 |
| 2.3 wake | partly merged (#2248, #2312, #2322, #2340, #2345) | rest: 2.12-2.17, 2.27 |
| 2.4 dashboard | not built | Authority page as levels 3.06b; proposal card as the launch card's level 3.08; Pause 3.06b; Handled for you 2.22; parked rows 2.22a; brief 2.25; Activity 2.21; phone 2.22b; pushes 3.04 |
| 2.5 health pushes | not built | kept as is in the liaison plan; not here (R-9) |
| 2.6 docs and evals | not built | 2.26, 3.11; docs in each PR |
| 3.1 objectives | not built | not here; work rows gain an objective key with it |
| 3.2 verification | not built | not here |
| 3.3 launch and close down the chain | not built | 3.15, 3.16, 3.20 |
| 3.4, 3.5 | not built | not here; docs ride 3.15-3.20 |
| K.1-K.4 (R3K) | not built | not here; knowledge Release 1 track gates 3.19 |
| 4.1 conditional merge | not built | 3.21 at decision time, 3.22; the armed re-evaluated merge stays in 4.1 |
| 4.2 fleet view | not built | reads only (1.07); the view stays in 4.2 |
| 4.3-4.5 | not built | not here |
| Not in that plan: teammate requests | — | 7.06-7.07, person-approved only |

**Changed from the liaison plan, with the reason.**

| Item | Liaison plan | Here | Why |
|---|---|---|---|
| `answer.permissions` | R3 | Release 3a (level 1) | The owner's level 1 includes it; conditions unchanged |
| Grant proposal card from chat | 2.4 | Replaced by the level control and the launch card naming its level | One place to widen; the Assistant may only narrow |
| Wake before any grant passes | 2.3 needs a grant | Release 2 wakes at level 0 and only prepares picks | Lets the wake engine run and be measured before anything passes alone |
| Activity, brief, Assistant's pick, `applied_refs`, Stop applying this, Pause/Revoke cancelling a wake, Overrule on a permission | 2.4 / Enforcement | Kept: 2.21, 2.25, 2.19, 2.18, 2.22a, 2.17, 3.03 | — |
| Teammate requests | not in plan | 7.06 | The owner's ask; card only |
| Level 0 | — | Empty version, not Revoke | Revoke turns rules into cards (`decide.go:338-339`) |

## H. Decisions

### H.1 The reviewer decides (technical and internal)

| # | Decision | Lead's pick | Why |
|---|---|---|---|
| R-1 | Per-work level wider than the workspace's | yes, still under ceiling and cap | The person sets it per piece of work from a device |
| R-2 | Picture questions at each level | the person answers at every level; default at deadline | One rule; the Assistant does not answer them |
| R-3 | Connection sign-in default | per member | Least reach |
| R-4 | Personal connections | in Release 7 | After shared ones are proven |
| R-5 | Sessions get connections | later, through the bridge only | Keeps credentials out of sessions |
| R-6 | When a work row ends | merged/abandoned, person, handoff | As ruled; End on the header covers rows that linger |
| R-7 | Approval rules and auto-approval | apart from levels | They serve person-started turns only |
| R-8 | Connection sign-ins in the encrypted export | personal yes, shared no | A shared sign-in is the admin's |
| R-9 | Health pushes (liaison 2.5) before Release 2 | no | Not needed by the wake engine |
| R-10 | Connection URLs on private addresses | refused unless a server admin allows | Every hop is checked |
| R-11 | Tools with only a stdio MCP server | 7.11 runs them in a server-side container | Smallest path, same pinning |
| R-12 | Knowledge layer | finish its Release 1 as a track before 3.19 | Directives reach running sessions at level 2 |
| R-13 | Team default level and cap | both, default unset | No member's level moves without them |
| R-14 | When mobile starts | after the F gating PRs, in parallel | Different part of the tree |
| R-15 | Tracker role | one connection per workspace | One place for ticket state |
| R-16 | Risk tiers | a per-workspace table; empty → the Assistant asks | Not model judgement |
| R-17 | Tainted turn | connection reads only | Session text is already bound to option ids |
| R-18 | Shared sign-in reach | admin may set a minimum role | Limits who acts as the shared account |
| R-19 | History bound | none automatic in the first cut | Delete history is the person's |
| R-20 | Release 2 as one or two switch-ons | one; two if the reviewer prefers | Same PRs either way |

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
| O-8 | Switching each release on for everyone | on after its named proof | stays off |

## I. Risks and what we do about them

| Risk | What we do |
|---|---|
| Instructions in connection results or descriptions | All tools write until marked read; untrusted, clipped; tainted-turn rule; pinned lists; no preset holds connection writes; C.10 evals |
| Instructions in session or agent text (outside the taint rule) | Under `Untrusted text` labels; grants answer with option ids; restricted list. At level 2 a free-text launch or message composed from a report may pass alone; stated in the guide; 2.26 and 3.18 evals; widening the rule is R-17 |
| A shared sign-in reaches more than the member | Per-member default; minimum role; cards say "shared"; every call audited |
| Runaway spend | Wake and answer budgets (2.14); launch budgets (3.15b); Assistant turns are not metered (`statepack.go:22-24`); wake counts shown. Release 2 wakes everyone with the Assistant on, so its proof measures cost |
| Wrong answers | Option ids; server evidence; Overrule; actor everywhere; evals per level |
| Where connections run | On the server, never from the Assistant's sandbox; the sandbox's network is out of scope (liaison plan lines 535, 950-951) |
| A work row never ends (a session neither merged nor abandoned) | Rows listed on the header and in Settings with **End**; Revoke ends them |
| The Assistant's tool list grows from 40 tools | Grouped ops; byte test (1.15); measured each release |
| CLO-177 train does not land | Only 4.03 and 7.08 wait for it |
| Knowledge track stalls | 3.19 waits; nothing else |
| Train length (137 PRs) | Go-ahead per release; one high-risk release in review at a time; Track C beside |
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
| B1 | Level 0 is an empty, not revoked version; Revoke means stop everything | P1; 3.01 |
| B2 | Every connection tool is write until an admin marks it read; the hint is a suggestion; version 1 pending | P3; C.03b |
| B3 | Tainted-turn rule after a connection read | P3; C.08 |
| B4 | Work rows end on merged/abandoned, the person, or handoff; launches join; the launch card names the level | P1; 3.07c, 3.08 |
| S1 | `Holds` takes the root run; three callers change together | P1; 3.07b |
| S2 | Handled for you lists everything done alone; Activity has its own PR | P2; 2.20, 2.21 |
| S3 | No acting alone on a session another member controls | P1, P4; 3.09 |
| S4 | Wake turns have their own door; non-Pass becomes park or refuse; unknown doors fail closed | P2; 2.12 |
| S5 | `connection.*` refused in connector-origin turns | P3; C.07 |
| S6 | Workspace access checked on every call; sign-ins deleted on access loss | P3; C.04, C.07 |
| S7 | One refresh at a time; spike criterion 7 | P3; C.05c |
| S8 | intended/uncertain write record | P3; C.09b |
| S9 | Whole arguments on the card; 16 KiB cap | P3; C.09a |
| S10 | Actor on permission responses and relays | P1; 2.01b |
| S11 | Question source `member`, nullable `run_id`, no default | P4; 7.06a |
| S12 | Reply marks; items render at read time with an access check | P5; 2.05, 2.06 |
| S13 | Each liaison item kept or named with a reason | G |
| M1 | Citations: controller `wire.go:128-134`; `mcp/streamable.go:1933` | P3, P4 |
| M2 | Events go back to `open`; batches are never reopened | P2 |
| M3 | Wake sessions live under the #2248 turn-end stop | P2; 2.13, 2.16 |
| M4 | OAuth state bound to member and connection; address checks on every hop | P3 criteria 3, 6 |
| M5 | Per-asker limit and mute | P4; 7.06b |
| M6 | Item proof uses own sessions only | P5; Release 2 proof |
| Sizes | Review estimates; every PR over ~400 split | E.4 |
| Ordering | Track C beside from the start; per-connection writes need no level 2 | E.4 |
| C2 order | Permission rows (3.05a) before release; release after the consumer | E.4 |
| Off and rows checked by consumer and push hold | 2.15, 3.04 | P2 |
| `cfd grant set --session` | 3.07a | E.4 |
| Scripted Assistant, fake tracker, specs | 1.03, C.02; specs named | E |
| Connector parity | Stated | P3 |
| Mobile gate | True minimum | F |
| Section 5 asks | Launch card names its level; per-tool writes; stdio path; team record, default and cap; shared role limit | P1, P3, P4 |
| Claim 23 (dispatch only raises) | `connection.read` and `connection.write` are separate methods | P3 |

**Where I keep a doubt** (fix applied anyway):
- B4 ruling: a carried session that ends `completed` and is never merged or abandoned keeps its row until someone acts. Listing active rows with **End** is the mitigation.
- R-17: session text can still steer a level-2 free-text launch. Stated as remaining risk.
- Appendix §5 rule 5 (no new `RuleMethods`) leaves no approval rule for connection writes; the per-tool grant permission (6.07) takes that role.
