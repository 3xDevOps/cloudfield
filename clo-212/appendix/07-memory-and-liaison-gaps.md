# CLO-212 · Memory, the knowledge system, and the gap to an outside coordinating agent

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

Paths are repository-relative. "Not found" means the search found nothing. Builds on 04-assistant-today.md, 05-connectors-autonomy-team.md, the earlier CLO-174 research and the overhaul plan for this ticket (02-assistant-overhaul.md, below "the plan"). Every line relied on was re-checked.

**Corrections to earlier findings.**
- CLO-174 says the knowledge plan "says nothing is built". The plan's status line still says that (`engineering/plans/2026-12-04-knowledge-layer.md:3`), but 15 of its Release 1 pull requests are merged (section 1b).
- The server already detects three "stalled" facts and broken waits without a model (`internal/domain/domain.go:195-208`, `docs/failure-handling.md:215-228`, `:162-170`). Most of the outside coordinating agent's "rounds" observations are therefore server facts today; what is missing is a consumer (section 2, job 3).
- The server already appends agent-only blocks to every Assistant prompt: the view context (`internal/assistant/viewcontext.go:173-197`) and `<cloudfield-preference-changes>` (`internal/assistant/preference.go:489-515`). This is the hook for "re-read rules and board before acting" (section 1d).

---

# PART 1 · Memory

## 1a. Every memory-like store today

| Store | Where | Holds | Writer | Reader | Survives | Model can read? |
|---|---|---|---|---|---|---|
| **Team memory notes** | `memory` table; mirrored into `knowledge_items` by triggers (`internal/store/migrate.go:3027-3071`) | Kind `decision`, `convention`, `gotcha`, `preference`, server-written `outcome` (`internal/protocol/memory.go:24-28`). Title = first line ≤120 B, text ≤1024 B (`:40`), ≤20 cited files. Supersede chain; duplicate by normalized hash (`docs/memory.md:32-38`). Attribution: author member, session, harness, commit | Members (`cfd memory add`), sessions (≤20 per session, `docs/memory.md:150-155`), the Assistant on a card (`tools.go:91`); outcomes by the server on success/failure (`docs/memory.md:123-130`) | Everyone who reaches the workspace, viewers included (`docs/memory.md:8-11`); connectors with read | No expiry; removed by `memory rm`, session deletion (unpinned), workspace deletion | Yes: `aether_memory_search`, `memory.show` (`tools.go:66,90`) |
| **Note → session brief** | `internal/memory/brief.go:26` | ≤3072 B: workspace pin titles, owner's `--me` pin titles, ≤5 sessions finished in 48 h, counts (`docs/memory.md:40-72`). Unpinned bodies only by search | Server at launch | Coding sessions only | Per launch | The Assistant gets no brief: it is not a run; its instructions are a static file (`internal/assistant/assistant.go:520-527`) |
| **Private preferences** | `member_preferences` (`migrate.go:2255-2267`): `id, member_id, workspace_id (NULL = all), text ≤500, enabled, source, source_ref, created_at, updated_at, last_used_at` | The member's own words. `remember` only saves a contiguous run of whole words from the member's current message, outside quotes and code (`internal/assistant/preference.go:300-341`); `source_ref` = that message id (`:247-249`). ≤3 saves per message, ≤200 per member (`internal/store/preference.go:14`). **No reason, no "until", no version** | The Assistant (`remember`, reversible, no card), Settings, import (`internal/protocol/preference.go:26-28`) | Only the member's Assistant (`aether_my_preferences`, Assistant-only op, no connector scope) and the member in **Settings → Memory** | Across conversations, restarts, New conversation. Per workspace or all | Yes, but the model gets only `id, text, scope, source, updated_at` (`internal/protocol/preference.go:111-118`): no date said, no message link |
| Preference edits | `internal/preference/preference.go:236-262`, `:269-357` | `remember` with `replaces` **overwrites** text in place; the old text is tombstoned and scrubbed (`tombstone.go`). `forget` purges (card, `tools.go:104`) | — | — | Old versions are erased by design | No history |
| Temporary chat / switch | `assistant_settings.preferences_enabled` (`migrate.go:2268`), `Temporary` (`preference.go:128-129`) | Neither read nor save preferences | Member | — | — | The prompt gets "memory is off for this message" (`preference.go:506`) |
| Inspect / correct UI | `web/src/routes/settings/memory.tsx`, `memory-row.tsx` | List, edit (with `expected_updated_at`), on/off, forget with **Undo** (`memory.tsx:163-231`); source line "You said in the assistant · <date>" from `created_at` (`memory-row.tsx:30-35`); "Last used" (`:124`) | Member | Member | — | — |
| **Portable export** | `internal/portable/portable.go:17-73`; `web/src/routes/settings/memory-portable.tsx` | Preferences as `{text, enabled, workspace}` only; self-authored notes; optional agent files. Never logins/tokens/keys/secrets (`:33-37`) | Member | Member | File | No |
| Sign-ins export | `web/src/routes/settings/memory-signins.tsx` | Encrypted vendor logins (passphrase ≥15) | Member | Member | File | No (not memory) |
| **Assistant conversation** | `<data>/assistant/<member>/items.jsonl` + the agent's resume files in the Assistant home | Every turn and server notice | Server | Dashboard (`assistant.history`), the agent's own context | Restarts yes; **New conversation and agent switch delete it** (`assistant.go:795-833`, remove at `:820`; switch `:487-494`) | Only as the agent's own resumed context; no tool to search it (`assistant.history` is not in `tools.go:44-112`) |
| Queue rows | `internal/store/assistant_queue.go:14-20` | Prompt + final reply ≤64 KiB | Server | Dashboard | Newest 50; older pruned after 48 h | No |
| **Cards / action history** | `assistant_cards` (closed kept 30 days, `internal/store/assistant_cards.go:16`); action notices in the transcript (`internal/assistant/confirm.go:351-445`) | Exact call, summary, decision, outcome | Server | **Actions** list (`web/src/components/assistant/action-history.tsx:68`) | Cards 30 days; transcript notices die with New conversation | No |
| **Approval rules** | `internal/store/assistant_rules.go`; `internal/assistant/rules.go:31-104` | Server-keyed rule per launch/inject/kill/env.save, source, uses | Person clicking **Always** | Settings, `cfd member assistant rules` | Until revoked | **No**: `assistant.rules` is `memberOnly` (`internal/sshd/assistant.go:243-251`); instructions say "you cannot read or change the setting" (`instructions.md:79-81`) |
| **Grants** | `delegate_grants`, `delegate_grant_versions` (`revoked, expires_at, written_by, written_via, written_device, from_card, created_at`), capabilities, ceilings, pauses (`migrate.go:3137-3189`) | Versioned, append-only per change. **No words, no reason** | Member via `cfd grant` only | CLI; the wake state pack (no caller) | Until revoked/expired | **No** tool; only inside `BuildStatePack` (`internal/assistant/statepack.go:48`), which has no production caller |
| **delegate_actions** | `migrate.go:3314-3323` | `need_key, call, grant_id, grant_version, state (intended/done/failed/uncertain), at`. No reason or evidence | Server on delegated answers | — | Kept | No |
| **Member events / wake batches** | `member_events` (`migrate.go:3345-3360`), `wake_batch` | One row per need, typed payload, never agent text | Recorder, **only for members who use grants** (`internal/memberevent/record.go:53-60`) | Nothing consumes closed batches | Kept | No |
| **Audit** | `audit` (+ `origin, need_key, approval, grant_id, grant_version, card_id`, `migrate.go:3184-3189`) | Calls, never params or results (`internal/store/audit.go:36`) | Server | `cfd audit` | Kept | No (`audit.list` not in `tools.go:44-112`) |
| **Launch defaults** | `internal/store/launch_defaults.go`, `internal/ops/defaults.go` | Saved agent/model/mode/account per member×workspace | Member, Assistant on a card (`tools.go:106`) | Launches | Until changed | Yes (`launch.defaults.get`, read) |
| **Watches** | `internal/store/watch*.go` | Session/PR conditions; Assistant launches auto-follow ~14 days (CLO-174) | Member, Assistant (reversible) | Watch service | Until final state/expiry | Yes (`watch.list/get`) |
| **Session work records** | reports, timeline, mail, evidence packets (30 days), waits | Raw facts | Sessions, server | Members; Assistant via `session_history`, `get_session`, `session_changes`, `changes` | Per their retention | Yes, on demand. The `changes` cursor is returned to the caller (`internal/ops/changes.go:20-60`); the model has nowhere durable to keep it |
| **Past questions** | `internal/store/questions.go`, `question.history` (`internal/protocol/question.go:22`) | Asked, options, answer, who, `Through` | Server | Needs you → Past questions | Kept | **No** (`question.history` not in `tools.go:44-112`) |
| **Assistant home** | `internal/scheduler/assistant_home.go:20-31`, `:56-97` | Swept at every start: everything but each agent's sign-in file and its resume directory (`.claude/projects`, `.codex/sessions`) | — | — | Wiped each turn | Claude auto-memory off: `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` (`internal/scheduler/assistant_host.go:52`); `/assistant` read-only. **The agent cannot keep a file of its own between turns** |

## 1b. The knowledge system

**What it is.** A versioned, workspace-scoped store of **rules** and **directives** (rules that expire within 24 h, such as "hold merges"), plus every team-memory note mirrored with its id, delivered to coding sessions as a **context pack** that replaces the team-memory brief (`engineering/knowledge.md:1-54`, `docs/knowledge.md:65-96`).
- Tables: `knowledge_items` (`type IN ('rule','knowledge','lesson','decision')`, scope `member|run|workspace|repository|path`, state `proposed|active|superseded|invalidated|expired`, trust `agent|validated|confirmed|authority`), `knowledge_versions` (every version, author, session, harness, model, commit, approver), `knowledge_purges`, `knowledge_fts` (`internal/store/migrate.go:2930-3071`, v131); state columns (`:3114-3118`); `knowledge_deliveries`, `knowledge_packs`, `knowledge_delivery_items`, `knowledge_resolves` (`:3225-3285`).
- Resolver: an 8 KiB `<cloudfield-context>` authority block (directives, approved decisions, path rules, other rules) and a 2 KiB `<cloudfield-reference>` block (pins, own proposals, ≤10 recorded decisions, recent sessions) (`internal/memory/context.go`; `engineering/knowledge.md:207-246`).
- Delivery at launch and **every** open (restart, wake, resume, mode switch, account move), recorded per session, shown in **Details → Context** (`engineering/knowledge.md:248-499`, `:578-644`).
- Not in it: preferences (type CHECK excludes them), handoffs, standing decisions with "until/because", live push to running sessions, acknowledgements, a resolver for the Assistant, holds enforced at action points. Those are Release 2-3 (`engineering/plans/2026-12-04-knowledge-layer.md:84-91`).

**Merged (Release 1, plan §14 lines 2057-2078).**

| Plan id | PR | Date |
|---|---|---|
| K1 store | #1877 `3a3c68c75` | 2026-12-04 |
| K2 methods | #1930 `92385d17f` | 2026-12-04 |
| K2b CLI/MCP unlisted | #2011 `e7a031962` | 2026-12-05 |
| switch (decision 10) | #2048 `0bbd0e430` | 2026-12-05 |
| X1 export/import | #2015 `9d6977067` | 2026-12-05 |
| D1 deliveries | #2083 `56489c62f` | 2026-12-05 |
| K3 outcomes | #2133 `369153439` | 2026-12-05 |
| K4 resolver | #2068 `42d75ceed` | 2026-12-05 |
| U2a Rules tab | #2213 `fa5e684d9` | 2026-12-05 |
| D2 pack in instructions | #2237, #2262, #2291, #2330, #2342 | 2026-12-05/06 |
| U1 Context section | #2257 `3314095d8` | 2026-12-06 |
| fix + docs | #2369 (2026-12-06), #2689, #2700 (2026-12-14) | |

**Not merged** (no open PR found by `gh pr list --search "knowledge in:title"` or "context in:title"): **C1** (connector and **Assistant** ops for `knowledge.*`), **D3** (`coord.context` fetch and acknowledge; `git grep coord.context` finds nothing), **D4** (update running sessions), **D5** (re-give after compaction), **D6**, **D7**, **D8** (outdated list), **U2b** (Overview/Sessions/Review tabs, replace Memory, **switch Release 1 on**). Release 2-4: nothing.

**Live vs behind the switch.**
- Live for everyone: the tables and migrations; note mirroring; export/import reading the store; the brief now reads pins from the knowledge store (`docs/knowledge.md:382-384`); a member's own SSH `knowledge.*` calls, which are not gated (`engineering/knowledge.md:27-28`) but unlisted in help (`:8-14`).
- Behind the switch: sessions' `knowledge.*` calls (refused -32002, `internal/coord/memory.go:38-52`), the context pack replacing the brief, outcomes stored as items, the Knowledge page and Context section, the gateway's knowledge methods (`engineering/knowledge.md:156-160`).

**The switch.**
- Name: the workspace's `knowledge` column, `domain.Workspace.Knowledge` (`internal/domain/domain.go:512-514`), migration v137 `DEFAULT 0` (`internal/store/migrate.go:3197-3200`).
- Who flips it: a workspace admin only, by `POST /api/v1/workspace.settings` `{"workspace_id":"<id>","knowledge":true}` (guard `permissions.WorkspaceAdmin`, `internal/sshd/settings.go:22`, `:63`; set at `:155`; off clears packs, `:163-165`). No CLI flag or dashboard control (`docs/knowledge.md:9-11`, `engineering/knowledge.md:22-25`).
- Caveat: an older server ignores `knowledge` and resets message-others to everyone (`docs/knowledge.md:30-38`).
- Docs label it "Developer nightly only"; v0.10.0 users use team memory (`docs/knowledge.md:3-5`).

**Why it is off (cited, not guessed).**
1. By design until Release 1 is whole: "each release stays off until its last pull request turns it on" (`knowledge-layer.md:53-58`); "The per-workspace switch of decision 10 defaults to the old brief… The last pull request of each release switches the release on, after its private-instance proof passes" (`:2023-2044`); decision 10 (`:2825`).
2. #2048's own reason: "knowledge.list, search, show, write and propose answered on every session socket, so a nightly let any agent write proposals before the knowledge layer's first release is on" (commit `0bbd0e430` body).
3. Release 1 is incomplete: C1, D3-D8 and U2b are unbuilt; the last merged knowledge feature PR is #2369 on 2026-12-06. The repository holds no text explaining why work stopped after that; not found.

**What turning it on would take.**
- Build C1, D3, D4, D5, D6, D7, D8, U2b (plan rows `:2067`, `:2070-2075`, `:2078`; ~3,550 lines by the plan's own sizes).
- Release 1 private-instance proof and acceptance (`knowledge-layer.md` §15 "What finished means", §16 "Release 1" at `:2237`).
- Known open limits written in the guides: `knowledge.invalidate` and `knowledge.supersede` take no version, so a race between read and call is not caught (`engineering/knowledge.md:144-148`); `knowledge.list` caps at 100 with no paging (`:152-153`); no acknowledgements (`:644`; D3); a running agent is not told of a changed rule (D4); a conversation adopted after a restart "owes the agent a notice" that nothing sends (`:370-373`).
- Turning a single workspace on today is possible (admin API call) and gives sessions the pack at launch/open with a Rules tab. It is not a supported product state (`docs/knowledge.md:3-5`).

**What the Assistant can read/write in it today vs sessions.**
- Assistant: **nothing**. No `knowledge.*` method is in its tier map (`internal/assistant/tools/tools.go:44-112`); `git grep knowledge` in `internal/ops`, `internal/assistant`, `internal/connector` finds no knowledge op. It reads mirrored notes only through `memory.search/show`. It never receives a context pack (it is not a run).
- Sessions with the switch on: `knowledge.list/search/show/write(propose only)/propose` on the run socket (`internal/coord/memory.go:24-36`), MCP `aether_knowledge_search`/`aether_knowledge_propose` unlisted (`internal/mcpbridge/knowledge.go:17-23`), the pack at launch/open, `/run/aether/context.md`.
- Privacy fact that matters for the Assistant: every knowledge item, member-scoped rules included, is readable by every member who reaches the workspace (`engineering/knowledge.md:89-91`, `:213-216`). **It cannot hold private Assistant memory.**

## 1c. The nine memory layers of the accepted plan, mapped

| # | Layer | Today | Where | Smallest design on top |
|---|---|---|---|---|
| 1 | Person's standing words, verbatim, dated, with reason; retired when the reason ends | **PARTLY** | Preferences are verbatim by construction (`preference.go:300-341`), dated (`created_at`), sourced (`source_ref` = message id). No reason, no "until", no version. The model sees `updated_at` only (`protocol/preference.go:111-118`). Preferences are advisory: "never scope, accounts, fallback, merging or autonomy" (`instructions.md:70-73`). Grant versions record who/when/device but not the words (`migrate.go:3146-3157`) | Add `reason`, `until` (date or none), `said_at`, `version` and a `state` (`standing`, `superseded`, `retired`) to `member_preferences`, keeping old versions as rows; give the model `said_at`, `reason`, `until`. A preference past `until` leaves the Assistant's reads and goes on a **Keep or Remove** list. These are a subset of the knowledge plan's P1 columns (`knowledge-layer.md:1533`), so it is P1 pulled forward without session delivery. For authority: store the person's words and reason on `delegate_grant_versions` when a grant changes from a card (C3/C5) |
| 2 | Decisions made | **PARTLY** | Team `decision` notes (search); questions and answers (`question.history`, not readable by the model); `delegate_actions` without reason | Read tier for `question.history` scoped to the member's own sessions; B5 adds reason/evidence; B7 lists them |
| 3 | Lessons (every mistake becomes a rule) | **MISSING** for the Assistant | Team `gotcha` notes exist (card); `lesson` is in the knowledge type CHECK but unused until Release 3 | A private `lesson` kind in the member store (row 7 design), written by the Assistant without a card but shown with Undo like preferences; or a team note on a card when it applies to everyone |
| 4 | Live board rewritten each round | **EXISTS as server state, not as memory** | `list_sessions`, `get_session` (waits, sandbox, disk), `needs_attention` (with `stalled`), `watches`, open cards, the queue | No memory needed. Deliver it by construction: a server-built `<cloudfield-standing>` block on every turn (1d). The only piece not in server state is "what I promised the person / what I am waiting for": store it as the Assistant's own open items (row 5 rows with state `open`) |
| 5 | Append-only journal | **PARTLY** | `items.jsonl` (deleted by New conversation, `assistant.go:820`), cards 30 days, audit without params (`audit.go:36`), `delegate_actions` | A6/A7 make the transcript lasting. Add a read tool over it (`aether_conversation_search`, read tier, own member only) so the model can find what it said or decided last week |
| 6 | Playbooks for procedures | **PARTLY** | Templates (launch only; the Assistant cannot create them); knowledge rules (off; Assistant cannot read); `convention` notes | Knowledge plan **C1** (Assistant read tier for `knowledge.*`) lets workspace rules be the team's playbooks (ticket shape, risk tiers, review bar). Private playbooks: `playbook` kind in the member store |
| 7 | Private security notes that never leave | **MISSING** | Preferences are private to the member (`internal/store/preference.go:25-27`) but are exported (`portable.go:63-67`) and the model can copy them into a brief; knowledge items are workspace-readable | A `private` kind in the member store: never exported, never in a state pack for a teammate, and **refused when its text appears in a launch task, injected message, note, or connection write**, reusing the existing check that finds saved preference text inside a proposal (`preference.go:466-486`) |
| 8 | Facts sourced and dated; superseded, not silently deleted | **PARTLY** | Notes and knowledge items have supersede chains and versions; preferences are overwritten in place and old text scrubbed (`preference/preference.go:236-262`) | Versions per row 1. **Forget** stays a purge (privacy); **Update** writes a new version and marks the old `superseded`, visible in Settings → Memory with its date |
| 9 | Monthly compaction | **MISSING** | `last_used_at` exists (`member_preferences`), shown as "Last used" (`memory-row.tsx:124`); nothing lists stale entries | No model rewrite. A server-built **Keep or Remove** list: entries past `until`, unused for 30 days, or overruled twice (the rule the knowledge plan already chose, `knowledge-layer.md:2106`; the assistant-liaison plan `:596-599`), shown in Settings → Memory and in the standing block's last line |

**Inspect and correct.** Exists for preferences (Settings → Memory: edit, off, forget, Undo) and notes (Memory page). Missing for everything new above; every new kind must appear in the same list with its source, date, reason and state.

**Where the person-private store should live.** Not the knowledge store (workspace-readable). Extend `member_preferences` into the member's Assistant memory (`kind` column: `preference`, `standing`, `decision`, `lesson`, `playbook`, `private`, `open`). It already has per-member keying, tombstones and WAL scrub on forget (`internal/preference/tombstone.go`), and the knowledge plan keeps preferences there too (`knowledge-layer.md:1533`).

## 1d. What the Assistant knows at the start of a turn

| Event | What it has | Source |
|---|---|---|
| Every turn | Static `AGENTS.md`/`CLAUDE.md` = `instructions.md`, no member data (`assistant.go:520-527`); the person's text; view context (ids only) and preference-change notes, agent-only (`viewcontext.go:173-197`, `preference.go:489-515`); its own resumed context (`SessionID: resume`, `assistant.go:584-587`, `:620`) | Fresh adapter each turn (`queue.go:349-368`) |
| Preferences | **Not injected.** Only read if the model calls `aether_my_preferences` ("before composing a brief", `instructions.md:378-380`) | — |
| Team memory, rules | Not injected; search on demand; rules unreadable | — |
| Grants, rules, level | Not readable at all | `sshd/assistant.go:243-251` |
| Server restart | Running turn marked `interrupted`, never resent (`queue.go:511-546`); resume files survive | — |
| New conversation / agent switch | Transcript deleted, resume files discarded; preferences, notes, grants, rules survive | `assistant.go:795-833`, `:487-494` |
| Model switch | Same conversation, next turn (`internal/assistant/model.go:81`) | — |
| Agent compaction | Whatever the agent keeps; Cloudfield re-sends nothing. Not verified per agent | — |
| Wake turn (planned) | State pack: batch, events, questions, sessions, grants, "Budget used: not counted yet" (`statepack.go:71-175`); no preferences, no standing words | No caller |

**Making "re-read rules and board before acting" true by construction.** Append a server-built, agent-only `<cloudfield-standing>` block to every prompt, exactly as `preferenceNotes` already appends `<cloudfield-preference-changes>` (`preference.go:489-515`), within a fixed budget (4-8 KiB):
1. Standing words (all enabled preferences/standing items, with id, date said, reason, until).
2. Authority now: level or capabilities per workspace, expiry, Pause, ceiling, approval-rule count (read server-side; the model still cannot change them).
3. Board: own live sessions (id, title, state, wait, stalled), open questions for the member (ids, urgency, deadline), open cards, the Assistant's own open items.
4. Since last turn: Handled-for-you lines and server notices.
5. Keep or Remove count.
Wake turns get the same block inside the state pack. Because the server writes it on every turn, a restart, compaction, New conversation or model switch cannot skip it. Agent text in it stays under the state pack's untrusted heading (`statepack.go:17-20`).

## 1e. Recommendation

- **Do not gate the overhaul on turning the knowledge system on, and do not use it for personal memory.** It is workspace-shared by design and its Release 1 is eight PRs from done. The Assistant's "absolute memory" is mostly private and must live in the member store.
- **Do pull knowledge C1 into the overhaul** (Assistant and connector read of `knowledge.*`, proposals only), so that in a workspace with the switch on the Assistant reads the team's rules as playbooks and proposes new ones for a person to approve. It is ~350 lines and already planned (`knowledge-layer.md:2067`).
- **Finish knowledge Release 1 (D3-D8, U2b) as its own track before level 2 (plan C6-C10).** At level 2 the Assistant steers sessions; directives that reach running sessions (D4) and acknowledgements (D3) are how "hold merges" reaches leads without injecting prompts that cancel waits.
- Memory PRs to add (titles in Part 2's list): standing block per turn; preference versions/reason/until; member Assistant memory kinds; private kind with leak check; Keep or Remove list; conversation search; question history read.

---

# PART 2 · The gap table: an outside coordinating agent versus the Assistant

Legend: **YES**, **PARTLY**, **NO** for today's code. "Plan" = the PR ids of 02-assistant-overhaul.md.

| # | Job | Today | What is missing (precise) | Closed by plan | Still uncovered |
|---|---|---|---|---|---|
| 1 | **Intake** | **NO** | No tracker method: `linear.*` absent from `tools.go:44-112`; Linear is member-only, read-only (`docs/linear.md:130-136`). Dictation gives text (`docs/dictation.md`). Duplicate check limited to Cloudfield (`list_sessions`, `overlaps`, `memory_search`). No ticket shape, no risk tier anywhere in the code (not found) | E1-E10 (connection read/search and write on a card) | (a) Which connection is the tracker: a workspace **role** for a connection (`tracker`), vendor-neutral. (b) The ticket's shape: a workspace **ticket template** (words verbatim, done when, risk tier, scope, assumptions), best stored as a knowledge rule once C1 lands, else a workspace setting. (c) "The person's exact words": bind the field to the member's message with the existing `quoted` check (`preference.go:306`) so the model cannot paraphrase it. (d) Eval scenarios for intake |
| 2 | **Launch** | **PARTLY** | `launch_session` takes task (≤24 KiB, `internal/children/agent.go:20`), agent, mode, model, account, `linear_issue_url`, `reason` (`internal/ops/write.go:39-60`); card. Hidden for the Assistant: `permission_prompts`, `branch` (`:114`); no `effort`. The ticket text is copied by the model, not fetched by the server. Nothing writes the run id back | A15 (effort, branch, prompts); E7 (comment via card) | (a) A **ticket reference on the run** (generalize `linear_issue_url` to `{connection, id, url}`) so the server, not the model, fetches the ticket body into the brief and posts the run id. (b) **Risk tier → launch settings**: a per-workspace mapping (templates per tier, which the Assistant may launch but not create) |
| 3 | **Rounds** | **NO** | Nothing wakes the model (`BuildStatePack` no caller; only two prompt callers, `sshd/assistant.go:132`, `sshd/assistant_ask.go:255`). Relay = `message_session` (run.inject), which cancels the session's waits (`docs/watches.md:538`). See detector table below | B1-B12 (wake on closed batch); C6 (message/steer at level 2); D1 `run.mail` (mail without cancelling waits) | Events are recorded only for members with grants and only via followed/held watches and questions (`memberevent/record.go:53-60`, `watch/events.go:27-29`). Missing detectors (below). Relay between sessions only for own sessions (D1) |
| 4 | **Decides** | **PARTLY** | Answers an owner question only with an `answer.questions` grant, in a person-started turn (`tools.go:298-316`); permissions only on a card; picture questions refused (#2703 draft). No field says a question "changes what users see"; no review-finding record; no round counter (not found) | C2, C3 (level 1); B5 (reason/evidence); A13 (answer on a card) | (a) A typed **`user_visible`** (or category) flag on questions that routes to the person at every level, since the policy reads only typed fields (`memberevent/policy.go:42-61`). (b) Bounded review rounds: no per-PR round count; leave to a standing decision, but needs knowledge Release 2 or the standing kind |
| 5 | **Checks results** | **PARTLY** | Reads: `get_session` evidence (records vs GitHub, release/deploy "unknown", `internal/ops/progress.go:12-17`); `pr_status`/feedback: check name, status, conclusion, URL, reviews (`internal/protocol/runrepo.go:313-361`); `session_changes` diff of the run's checkout; server version via `launch_options` (`internal/ops/launch.go:319`). Missing: **pictures** (no image content in any op; `git grep ImageContent internal/ops` finds none; the composer refuses images, `composer.tsx:159`; sessions already send `acp.ImageBlock`, `internal/scheduler/acp_driver.go:315`); **PR size** (`RunPullRequest` has no additions/files, `runrepo.go:260-272`); **CI log** (URL only); **PRs not tied to a session** (`RunPRStatusParams` needs `run_id`, `runrepo.go:242-247`); **merge queue** repo-wide (not found); **release** verification (not tracked, `progress.go:15`) | None. The plan lists "reading capture pictures" as later (plan line 393) and excludes verification (plan §H) | All of: capture pictures to the model (MCP image content, digest-checked, own-member sessions); PR additions/deletions/changed files; failing-job log tail; repo-wide queue read; release read (tag, assets, signature, which merges). A GitHub MCP server added as a connection (E-part) could cover queue/release reads without Cloudfield code; signature verification needs a server op |
| 6 | **Brings only what matters, batched, one page with pictures** | **PARTLY** | Needs you, push levels, quiet hours, server digest exist (`docs/watches.md:288-393`). The model writes Markdown only; no structured card from the model (04 §4). Picture decisions are CLO-177 drafts | A8-A10 (server items, cards from tool results); B7-B10 (Handled for you, holds pushes); #2702 decisions in the panel | A model-chosen **decision page**: the Assistant groups open asks it raises itself (intake, release, user-visible) with its pick and one alternative; the server renders the questions and their real pictures. Needs a way for the Assistant to file its own question to its member (today only sessions ask; D2 asks a teammate, not the member) |
| 7 | **Keeps the tracker current** | **NO** | No tracker write (job 1). No run↔ticket link beyond `linear_issue_url` | E7 (writes on a card), E8 (`connection.write:<id>` alone) | Status mapping (run/PR states → tracker states) per workspace; follow-up ticket creation from non-blocking findings (needs job 4's finding record); wake-turn writes park without E8 (plan P3 table) |
| 8 | **Works inside written authority** | **PARTLY** | Grants (`observe`, `answer.questions` only, `internal/grant/decide.go:125-134`), rules, auto-approval, Pause, restricted list (`decide.go:94-100`), `in_person`, `memberOnly`. Declined card stops the call (`instructions.md:77-78`); "never bypass a confirmation" (`:348-349`). Grant versions keep no words or reason (`migrate.go:3146-3157`). The model cannot read its authority (`sshd/assistant.go:243-251`) | P1 levels C1-C14, work rows C4-C5, actor A4 | (a) The person's **words and reason on each grant version**, quoted, dated, with expiry, shown in Settings and to the model. (b) A **read-only authority summary** for the model (standing block). (c) A member's own "never" list stricter than the preset (not in plan). (d) The Assistant sandbox has a shell with no egress limit (plan §G); a refused call is not worked around only by instruction, not by construction |
| 9 | **Memory in layers** | **PARTLY** | Part 1c | A6/A7 (lasting transcript) only | Layers 1, 2, 3, 5 (search), 6 (C1), 7, 8, 9 per Part 1c |
| 10 | **Survives restarts** | **PARTLY** | Conversation resumes; preferences and grants persist; interrupted turn not resent; nothing re-injects rules or board; New conversation erases the transcript | B1/B3: wake turns read the state pack each time; A6 keeps history | Person turns get no state: the `<cloudfield-standing>` block (1d). A re-run of the interrupted turn, or a visible "interrupted" line the model sees on the next turn |
| 11 | **Reads the server itself** | **PARTLY** | Version (`launch_options`), a session's sandbox and disk (`internal/ops/read.go:486-530`), quota. Not offered though member-readable: `server.capacity` (`internal/sshd/capacity.go:14-40`, redacted for non-super-admins), `server.disk` (`gateway.go:19`, `:100-112`), `system.stats` (`system.go:16`), `server.update_status` (`serverupdate.go:22`). **Server logs: no RPC** (not found) | None (plan item 2.5, health pushes, kept outside, plan §E) | Read-tier ops for those four methods; a bounded, redacted log tail for super admins (needs a new server method) |

### Job 3 detail: what is already a server event

| Observation | Detected today? | Where | Reaches the Assistant? |
|---|---|---|---|
| Question asked | Yes | `coord/questions.go:153` records `KindQuestion` | Only as a member event for grant users; Needs you for everyone |
| Permission/agent request | Yes | `watch/events.go:52-53` `KindInput` | Same |
| Finished (success/failure), needs-input, blocked | Yes | `watch/events.go:47-50` `KindReport` | Same, via followed/held watches |
| Card failed | Yes | `assistant/card.go:556` `KindCard` | Same |
| **Asleep with ready work: unread mail 10 min, no turn** | Yes: `owed-wake` | `domain.go:199-202`; `docs/failure-handling.md:226` | `KindStall` (`watch/events.go:58-60`) |
| **Lead waiting on a PR whose checks finished** | Yes: the wait wakes the session; if the wake is not delivered in 5 min, `wait broken` → Needs you | `docs/failure-handling.md:162-170`, `docs/watches.md:463` | As a needs-you status → `KindReport` |
| PR can merge and nobody queued it (30 min) | Yes: `ready-not-queued` | `domain.go:203-205`; `failure-handling.md:227` | `KindStall` |
| **Stuck turn with a message queued behind it (30 min)** | Yes: `message-behind-turn` (Enhanced only) | `domain.go:206-208`; `failure-handling.md:228` | `KindStall` |
| Agent silent past `--stall-threshold` (30 min) | Shown as **Possibly stalled** / Waiting, **never Needs you** | `failure-handling.md:89`, `:219-222` | **No event** |
| Stale wait (no condition, 3× threshold) | Reason becomes `no update for…`, state `waiting`, "Nothing is asked of you" | `failure-handling.md:131`, `:145-152` | **No event** |
| Turn ended without a report, nothing pending | State `waiting` | `failure-handling.md:131` | **No event** |
| Lead idle, no wait registered, its PR's checks failed or it was removed from the queue | Only if the lead registered a wait; PR watches send `ci` notices to the watcher | `docs/watches.md:94`; `failure-handling.md:166` | **No detector** unless a wait or watch exists |
| No progress toward done for hours while "working" (review loops) | Not found | — | **No detector** |

Needed server-side detectors (deterministic, principle 4): (1) Possibly stalled for N× threshold → `KindStall` `quiet-turn`; (2) stale wait → `KindStall` `stale-wait`; (3) idle own session with a failing or dequeued PR and no wait → `KindStall` `idle-with-failure`; (4) record events for every own session of a member who sets level ≥1, not only followed/held watches. "No progress toward done" needs objectives (R3 of the accepted assistant-liaison plan) and stays a person's judgment.

### Job 5 detail: evidence a tool reads today

`run.evidence.list` (`tools.go:73`; used for the latest packet only, `internal/ops/read.go:818`), `run.pr.status`, `run.pr.feedback` (checks/reviews/comments), `run.git.log/diff`, `run.report.get`, `run.close_check`. `run.evidence.get/transcript` exist (`internal/protocol/collaboration.go:209-211`) but are not in the tier map. The model **cannot see a picture**: Assistant prompts are text plus a JSON resource (`viewcontext.go:176-197`); no op returns image content; the ACP host already negotiates `promptCapabilities.image` (`internal/acphost/conn.go:79-82`) and sessions send `acp.ImageBlock` (`scheduler/acp_driver.go:315`).

### PRs to add to the plan

| New id | Title | What | Closes |
|---|---|---|---|
| M1 | `feat(assistant): give the assistant its standing context on every turn` | Server-built agent-only block (1d): standing words, authority, board, since-last-turn, Keep or Remove count; same block in the wake pack | 9, 10, 8 (read) |
| M2 | `feat(store): keep preference versions with when and why they were said` | `said_at`, `reason`, `until`, `version`, `state`; update writes a version; past `until` leaves reads; model sees date and reason; Settings shows history (subset of knowledge P1) | 9 (1, 8) |
| M3 | `feat(assistant): keep the assistant's decisions, lessons and open items` | `kind` on the member store (`decision`, `lesson`, `playbook`, `open`); `aether_note_self` reversible with Undo; listed in Settings → Memory with source, date, state | 9 (2, 3, 5, 6) |
| M4 | `feat(assistant): keep private notes out of every outbound write` | `private` kind: not exported; refused when its text appears in a launch, inject, note or connection write (reuse `preference.go:466-486`) | 9 (7) |
| M5 | `feat(assistant): list memories to keep or remove` | Past `until`, unused 30 days, overruled twice → list in Settings and the standing block; no model rewrite | 9 (9) |
| M6 | `feat(assistant): search earlier conversations and past questions` | Read tier: own `assistant.history` across dividers (after A6), `question.history` for own sessions | 9 (2, 5) |
| M7 | `feat(grant): keep the person's words and reason on each grant change` | Columns on `delegate_grant_versions`; C3/C5 cards ask for them; shown in Settings and M1 | 8 |
| K-C1 | knowledge plan C1 `feat(connector): read and write knowledge within connector scopes` | Pulled in: Assistant read and propose for `knowledge.*` | 6 (playbooks), 1 (template) |
| T1 | `feat(server): name a workspace's tracker and its ticket template` | Connection role `tracker`; ticket template text; shown to the Assistant; vendor-neutral | 1, 7 |
| T2 | `feat(server): link a session to a ticket in any tracker` | `{connection, id, url}` on runs; server fetches ticket text into the brief; posts the run id on a card | 2, 7 |
| R1 | `feat(scheduler): raise long quiet turns, stale waits and idle failures as needs` | Detectors 1-3 above as `KindStall`; recorder records them for level ≥1 members | 3 |
| V1 | `feat(assistant): show the assistant a session's retained captures` | Read tool returning capture bytes as MCP image content, own sessions, digest-checked | 5 |
| V2 | `feat(server): read a pull request's size and its failing job's log` | additions/deletions/files on `RunPullRequest`; failing check log tail; PR by repo/number without a run | 5 |
| V3 | `feat(assistant): read the server's capacity, disk, load and update state` | Read tier for `server.capacity`, `server.disk`, `system.stats`, `server.update_status`; logs out of scope until a server method exists | 11 |
| Q1 | `feat(server): mark questions that change what users see` | Typed flag on questions; policy routes them to the person at every level; asker CLI flag | 4, 6 |
| Q2 | `feat(assistant): ask its own member a grouped decision with pictures` | The Assistant files a question to its member (intake, release, user-visible), grouped, pick + one alternative, pictures from sessions' captures; answered through `question.answer` | 6 |

---

# PART 3 · Acceptance test: "a full day with no outside coordinating agent"

Private instance from `.agents/skills/verify-cloudfield`: server, `cloudfield gui`, test member `ana` (admin), teammate `bo`, workspace `shop`, a scripted mock agent for every lead, a fake GitHub, and a **fake tracker MCP server** (tools `search_issues` read-only, `create_issue`, `comment`, `set_status`, annotated). No real accounts; no installed agent CLI. The connector is not configured at all, and the audit must show zero connector calls at the end. Each step records a screenshot or transcript.

| # | Step (person or mock action → expected) | Today |
|---|---|---|
| 1 | Admin adds the fake tracker under **Tools the Assistant can use**, marks it the workspace tracker, sets the ticket template | **FAILS** (no connections; no tracker role, T1) |
| 2 | `ana` sets **Answer the routine** for `shop` on the phone and says: "From now on answer review-round questions yourself up to three rounds, because we are in a freeze until Friday." → stored verbatim with date, reason, until; the grant version carries the words | **FAILS** (no level UI, C3; no reason/until, M2; no words on grants, M7). A plain preference save works |
| 3 | `ana` dictates two loose ideas. The Assistant searches the tracker, finds a duplicate for one and says so; files the other with her exact words, done when, risk, scope, assumptions, on a card | **FAILS** (E-part, T1) |
| 4 | The Assistant launches a lead for the new ticket with the full ticket text, model and effort by risk, and comments the run id on the ticket | **PARTLY**: launch on a card works; no effort (A15), no ticket fetch or comment (T2, E7) |
| 5 | `ana` closes the dashboard. The server is restarted (`systemctl restart` of the test unit) | — |
| 6 | Mock lead asks a round-2 review question with options and a pick → a wake turn answers within the level, reason and server evidence stored, one line in the conversation, listed in Handled for you; the lead gets reply mail | **FAILS** (no wake, B1-B12) |
| 7 | Mock lead asks a user-visible design question with two pictures → stays in Needs you, one push; the Assistant's page later groups it with its pick and one alternative | **PARTLY**: Needs you + push exist; pictures are CLO-177 drafts; no user-visible flag (Q1) or Assistant page (Q2) |
| 8 | A second mock lead leaves mail unread 10 min (`owed-wake`) and another sits on a mergeable unqueued PR 30 min (`ready-not-queued`) → both flagged; the wake nudges each by mail without cancelling its wait | **PARTLY**: detection exists (`domain.go:199-205`); no wake; inject cancels waits (D1 needed) |
| 9 | A third mock lead stays **Possibly stalled** for 90 min with nothing queued → a need is raised and the Assistant nudges it | **FAILS** (no detector, R1) |
| 10 | Mock lead reports success "CI green" while the fake GitHub has one failing check → the Assistant reads the failing job's log, sends the lead back, leaves the ticket open | **PARTLY**: it can read the failing check name (`pr_status`); no log (V2); no wake |
| 11 | The lead's proof capture is checked against "done when" by the Assistant looking at the picture | **FAILS** (V1) |
| 12 | After merge the Assistant moves the ticket, comments what merged, files a follow-up for a non-blocking finding | **FAILS** (E7/E8, T2) |
| 13 | At level 1 the Assistant wants to merge another PR → card; `ana` declines; it does not retry or use another path | **PASSES** in a person turn (`instructions.md:77-78`); a wake turn must park or refuse (B1) |
| 14 | A lead reports "disk full" → the Assistant reads server disk, capacity, load and version before raising it | **FAILS** (V3) |
| 15 | Evening: one page shows what was decided alone with reasons, what waits on `ana`, tickets moved; `ana` overrules one answer and the lead gets the overrule | **FAILS** (B6-B8) |
| 16 | Next morning `ana` presses **New conversation**; on the first turn the Assistant states her standing words, the open asks and live sessions without being asked to look; yesterday's decisions and the lesson it recorded after step 10 are searchable | **FAILS** (transcript deleted, `assistant.go:820`; no standing block M1; no lessons M3; no search M6) |
| 17 | After Friday the freeze instruction is no longer applied and appears under **Keep or Remove**; `ana` removes it; a private note she saved does not appear in any launch task, export or connector read | **FAILS** (M2, M4, M5) |

Pass bar: every step passes; audit shows zero connector calls, zero actions outside the level, zero duplicate writes; every Assistant answer row carries actor, reason and evidence; the day's wake count is under budget.

Today: 1 step passes (13), 4 pass in part (4, 7, 8, 10), 11 fail (1, 2, 3, 6, 9, 11, 12, 14, 15, 16, 17). Step 5 is setup and is not scored.
