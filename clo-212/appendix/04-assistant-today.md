# CLO-212 · What the Cloudfield Assistant can do today, for an Assistant-first phone home

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

14 December 2026 · main at `9d08a81a1` · read-only research. Paths are repository-relative. Every claim cites code or a guide. "Not found" means I searched and the code has nothing.

## 0. Where CLO-174 (2026-12-12, main `7bdc48a5`) is stale

43 commits landed since CLO-174's pin. Checked against HEAD:

- **Tool count.** CLO-174 says 39 Assistant tools. There are now **40**. `aether_discard_checkout` was added by #2606 (`e328c8490`, `internal/ops/act.go:56`). It is Assistant-only (no connector scope) and confirmed. The split is now 19 read, 4 reversible, 17 confirmed.
- **Paths.** CLO-174 links `docs/plans/...`. Plans moved to `engineering/plans/` (#2690, #2698). Current files: `engineering/plans/2026-11-03-assistant-v2.md`, `engineering/plans/2026-12-04-assistant-liaison.md`, `engineering/plans/assistant-liaison/research/01..15`.
- **Sessions can lose their sandbox while open.** #2667 (48 h idle release) and #2671/#2677 (disk limits) changed `aether_get_session`: it now reports `sandbox` state and `disk` (`internal/ops/read.go:486-530`). `aether_pause_session` now says a paused session's sandbox goes after 48 h (`internal/ops/write.go:126`).
- **CLO-177 train is new.** None of the decision-with-pictures work (#2684, #2693 to #2724) existed for CLO-174. It is all open drafts (section 6).
- **Still true at HEAD:** `BuildStatePack` has no production caller (`git grep 'BuildStatePack('` returns only `internal/assistant/statepack.go:48`). 17 eval scenarios. `instructions.md:3-17` and `docs/assistant.md:340-342` still say the Assistant runs "in your environment". `scenarios.json` still has no `launch.defaults.get` fixture (grep finds only tool names at lines 304, 318, 358, 372). I did not re-run the eval.

## 1. What the Assistant is

**Agent and model.**
- It is an Enhanced (ACP) session of a vendor coding agent, one per member (`internal/assistant/assistant.go:1-3`).
- Agent order is Claude Code, then Codex: first ready wins (`internal/assistant/agents.go:12`, `choose` at :43). A conversation keeps its agent. A not-ready stored agent is an error, never a silent switch (`assistant.go:769-791`).
- Model: **Settings → Assistant → Model**, per member per agent, applied from the next turn (`internal/assistant/model.go:81`, `docs/assistant.md:748-768`). No fixed Cloudfield model.

**Whose login.**
- A separate sign-in made for the Assistant, stored in `<data>/assistant/<member>/home` (`docs/assistant.md:34-36`, `:191-243`).
- It is checked with the vendor on every start; a changed account fails the start (`docs/assistant.md:101-118`).
- Account sharing does not apply (`docs/assistant.md:896-898`). Usage counts against that account (`docs/assistant.md:5-6`).

**Where it runs.**
- In its own container or VM, alternating `cloudfield-run-assistant-<member>` / `-next-` (`docs/assistant.md:26-30`). Working dir `/assistant`, read-only (`:37-38`).
- Tools reach Cloudfield through `cloudfield mcp --assistant` over a member-scoped tool socket (`assistant.go:617-619`, `internal/mcpbridge/assistant.go:14-20`).
- Claude's `ScheduleWakeup` and `CronCreate` are denied (`assistant.go:626-628`, `docs/assistant.md:41-51`).
- It is not in the member's environment. `instructions.md:3-5,16-17` and `docs/assistant.md:340-342` wrongly say it is.

**How a turn starts.**
- Only two production callers queue a prompt:
  - the dashboard's `assistant.prompt` (`internal/sshd/assistant.go:132`);
  - a connector's `assistant.ask` (`internal/sshd/assistant_ask.go:255`).
- `Prompt` writes a queue row (`internal/assistant/queue.go:83-126`, max 5 queued, `:22`). `advance` sends the oldest (`:161-231`). `send` starts the adapter if needed (`assistant.go:903-1008`).
- Each prompt carries text plus an optional view-context block (`internal/assistant/viewcontext.go:176-197`).

**How a turn ends.**
- The agent goes idle. `turnIdle` records the final reply on the queue row (64 KiB cap, `queue.go:24`, `:314-347`).
- Then `endTurn` **stops the adapter and every process it started, and starts the next adapter in a fresh container** (`queue.go:349-368`, `docs/assistant.md:73-79`). The next turn resumes from the agent's session files (`assistant.go:584-587`, `SessionID: resume` at :620).
- A spare empty container is kept for 5 minutes to cut start time (`docs/assistant.md:80-92`).
- A server restart marks the running turn `interrupted` and never resends it (`queue.go:511-546`).

**Streaming.**
- `Subscribe` replays the per-member item log `items.jsonl` and follows the live ACP session (`internal/assistant/stream.go:41-98`).
- The dashboard connects with `connectSessionStream` (`web/src/store/assistant-stream.ts:22-50`). Status frames update cards and the queue.

**Cost.**
- Paid by the vendor account the Assistant signed in with (`docs/privacy.md:582-584`). Plus one spare container/VM per active member for 5 minutes (`docs/assistant.md:87-92`).
- No metering or Insights entry for Assistant turns: grep for cost/usage in `internal/assistant/*.go` finds nothing.

**Off.**
- **Settings → Assistant → Use the Assistant**, on by default, per member (`docs/assistant.md:143-145`).
- Off refuses `assistant.start`, `assistant.prompt`, sign-in and connector `assistant.ask` with `ErrOff` (`internal/assistant/off.go:18`, `:25-34`, `queue.go:84`).
- Turning it off destroys its containers, stops a running turn and withdraws pending cards. It keeps the conversation, sign-in, rules and grants (`off.go:36-84`, `docs/assistant.md:162-178`).
- The dashboard then shows the Assistant **nowhere**: no panel, phone tab or shortcuts (`docs/assistant.md:147-160`).
- Assistant watches still evaluate but write no notice (`docs/watches.md:230-243`).
- Who may use it: collaborators and admins only. Viewers do not see it (`docs/assistant.md:137`, `:899-900`).

## 2. Conversation model

**One conversation per member, across all workspaces.**
- State is keyed by member id (`assistant.go:143-242`). The guide says "There is one conversation per member" (`docs/assistant.md:809`).
- No threads, no per-workspace conversations, no sharing between members (`docs/assistant.md:896`).

**Stored on the server, synced across devices.**
- Transcript: `<data>/assistant/<member>/items.jsonl` (`assistant.go:292-294`, `docs/privacy.md:557-561`).
- Queue rows with replies: SQLite. The newest 50 ended rows are kept; older ones are pruned after 48 h (`internal/store/assistant_queue.go:14-20`).
- Cards: SQLite, closed cards kept 30 days (`internal/store/assistant_cards.go:16`).
- Every dashboard (desktop, browser, Android WebView) streams the same log.
- Each prompt shows the door it came from (`dashboard`, `phone`, `desktop`, `connector`). The client stamps phone/desktop for display only; the server stamps connector (`internal/protocol/assistant.go:140-160`, `web/src/components/assistant/composer.tsx:31-35`, `docs/assistant.md:800-807`).

**How long it lasts.**
- It survives reloads, restarts and turning the Assistant off (`docs/assistant.md:809-815`, `:174-178`).
- No server-side compaction, summarisation or retention limit on `items.jsonl`: no production code writes the log checkpoint that would truncate it (`internal/acphost/log.go:148-153` reads one; nothing outside tests writes one).
- The agent's own context window is managed by the agent. `acphost` exposes a `Compacting` state (`internal/assistant/side_question.go:141`).
- Claude transcripts are kept: `cleanupPeriodDays` 3650 (`docs/assistant.md:44-45`).

**Reset.**
- **New conversation** (`Reset`, `resetLocked`, `assistant.go:795-833`) drops the queue and stops the adapter. It withdraws every open card, discards the home's session files and **deletes `items.jsonl`**.
- There is no archive and no "earlier conversations" list (`docs/assistant.md:809-815`, `docs/privacy.md:586-587`).
- Switching agent also resets (`assistant.go:487-494`).

**Temporary chat.**
- A flag on the current conversation: it neither reads nor saves private preferences. New conversation clears it (`internal/protocol/assistant.go:262-264`, `internal/assistant/preference.go:128-129`, `web/src/components/assistant/temporary.tsx`).
- It does **not** make the transcript ephemeral.

**View context and chips.**
- Each prompt may carry route, workspace/session/view ids, the open file's path, the last 8 pages, and up to 4 recent launch choices. It carries ids only, never titles or contents (`internal/protocol/assistant.go:349-395`, `docs/assistant.md:371-377`).
- One held view per member is shared by all their dashboards; the last update wins after 10 s (`internal/protocol/assistant.go:396-407`).
- The model reads it again with `aether_view_context` (`internal/ops/assistant.go:49-50`).
- Chips (`web/src/components/assistant/context-chips.tsx`) name the page and attachments of kind `workspace|run|pr|check|failure`. Buttons such as **Fix this** set them (`docs/assistant.md:383-399`).
- **Inspect** shows the payload. Page sharing can be turned off.

**Verdict: can today's conversation be "one lasting conversation as home"?**

Partly.

It already is:
- one per member;
- cross-device and server-stored;
- resumable after restarts;
- in workspace-agnostic scope.

Four things break it as a home:
- **New conversation**, and any agent switch, erases the whole visible history.
- Nothing bounds or compacts `items.jsonl`.
- The model speaks only after a person's prompt (section 5).
- Turning the Assistant off, or not signing it in, removes the surface entirely.

## 3. Tools, and how the in-app Assistant relates to the connector

**One registry, two surfaces.**
- `internal/ops` is "the operation registry the remote MCP connector and the built-in assistant both serve" (`internal/ops/ops.go:1-7`). Each `Op` has a connector `Scope` and an Assistant `Tier`, set independently (`ops.go:184-202`).
- The Assistant gets every op whose Tier is not `TierNone` (`ops.go:415-417`). Its calls go to its tool socket, where `internal/assistant/tools/tools.go:44-112` maps RPC methods to tiers and raises cards.
- The connector gets every op whose Scope it was granted (`ops.go:410-412`). It runs in-process as the member, with no Cloudfield card (`internal/connector/connector.go:1-5`, `:296`). The connector host (ChatGPT/Claude) asks its own user before non-read tools (`ops.go:61-63`).
- Tool descriptions differ: the Assistant's start with its tier (`ops.go:390-403`).

Legend: **R** read, **Rev** reversible (no card), **C** confirmed (card unless a grant, rule or auto-approval passes it). Connector column: scope, or "—" for none. All names carry the `aether_` prefix except `search`/`fetch`.

| Group | Tool | Does | Assistant | Connector |
|---|---|---|---|---|
| Find | `list_workspaces` | workspaces and agents | R | read |
| Find | `get_workspace` | one workspace | R | — |
| Find | `launch_options` | accounts, agents, modes, models, saved defaults, templates | R | read |
| Find | `usage`, `environment_status` | quota; environment container state | R | — |
| Find | `docs`, `view_context` | embedded guides; the dashboard's held view | R | — |
| Sessions | `list_sessions` | list/filter; Assistant default `mine=false`, connector `mine=true` (`read.go:87-88`) | R | read |
| Sessions | `get_session` | state, launch receipt, waits, sandbox, disk, evidence (PR/CI/reviews) | R | read |
| Sessions | `session_history` | conversation/terminal/reports, paged | R | read |
| Sessions | `session_changes` | git log, predicted conflicts, latest evidence, optional diff | R | read |
| Sessions | `pr_status`, `overlaps` | PR checks/reviews; file overlaps | R | read |
| Sessions | `needs_attention`, `changes`, `activity_summary` | attention items with answer route; cursor feed; personal activity | R | read |
| Sessions | `search`, `fetch` | deep-research search | — | read |
| Sessions | `read_request` | read a long permission request in parts | — | read |
| Memory | `memory_search` | team notes | R | read |
| Memory | `memory_add`, `memory_pin` | add note; pin/unpin | C | write |
| Prefs | `my_preferences` / `remember` / `forget` | private preferences | R / Rev / C | — |
| Watch | `watches` / `watch` / `unwatch` | list; create/update/pause; delete | R / Rev (C with `relay_to`) / C | read / write / write |
| Steer | `launch_session` | task or template; Assistant cannot set `permission_prompts` or `branch`; connector cannot set `reason` (`write.go:114`) | C | write |
| Steer | `message_session` | inject a message | C | write |
| Steer | `pause_session`, `resume_session` | resume of an ended session becomes C (`tools.go:278-296`) | Rev | write |
| Steer | `answer` | room question, agent question/form, owner question | C, owner questions only with grants (`tools.go:298-316`) | write (control for blocking, `sshd/question_answer.go:365-370`) |
| Steer | `decide_approval` | allow/deny a permission; Assistant cannot pass `always`/`digest` (`write.go:141`) | C | control |
| Lifecycle | `stop_session`, `switch_session_mode`, `handoff_session` | kill/close; Standard↔Enhanced; transfer | C | control |
| Lifecycle | `session_lifecycle` | relaunch, protect, archive | C | write |
| Lifecycle | `discard_checkout` | delete kept unpublished checkout | C | — |
| Lifecycle | `mark_reviewed` | accept / later / not-yet on a success | — | write |
| PR | `pr_create`, `pr_merge` (expected head) | open / merge | C | control |
| Env | `save_environment`, `save_launch_defaults` | snapshot env; persist launch choices | C | — |
| Assistant | `ask_assistant`, `decide_assistant_card` | queue a prompt in the member's Assistant conversation; decide its cards by echo | — | write |

Counts at HEAD (derived from `opOf` and `.offer` in `internal/ops/*.go`):
- Assistant: 40 tools.
- Connector: 35, matching the 15,000-byte budget (`engineering/chatgpt-plugin.md:159-167`).
- Shared: 29.
- Assistant-only: 11 (`get_workspace`, `usage`, `environment_status`, `docs`, `view_context`, `save_launch_defaults`, `save_environment`, `my_preferences`, `remember`, `forget`, `discard_checkout`).
- Connector-only: 6 (`search`, `fetch`, `read_request`, `mark_reviewed`, `ask_assistant`, `decide_assistant_card`).
- Subsession tools (`aether_subsession_*`) are on neither surface. They exist only on the session bridge (`internal/mcpbridge/children.go:14-40`).

**Checking the assumption.** The assumption is: "the in-app Assistant is the same one the connector serves, with the same tools, so anything the connector can do the app can do." **It is wrong in three ways.**

1. **The connector is not the Assistant.** With a connector, ChatGPT's or Claude's own model calls the ops directly as the member. No Cloudfield Assistant model is involved. Only `aether_ask_assistant` reaches the in-app Assistant: it queues a prompt into the same per-member conversation, origin `connector` (`internal/ops/ask.go:23-31`, `internal/sshd/assistant_ask.go:41`, `:255`). It waits 25 s (`assistant_ask.go:26`) and returns at most a 4 KiB reply (`internal/assistant/connector.go:29-30`).
2. **The tool lists differ** by 11 and 6 tools (above), and shared tools differ in inputs and defaults.
3. **The authority differs.**
   - Connector writes have no Cloudfield card. Assistant writes do, unless a grant, rule or auto-approval passes them (`internal/assistant/confirm.go:43-158`).
   - The connector can answer an owner question with write/control scope. The Assistant can only if the member uses grants (`tools.go:298-316`).
   - The connector can mark a result reviewed and set `always` on a permission. The Assistant cannot.
   - After CLO-177, a connector answers a picture question by version (#2710). The Assistant is refused any question with pictures, a group or a version above 1 (#2703).
   - A connector-turn card parks for 24 h instead of waiting 10 min (`internal/assistant/card.go:27-32`). In a connector turn, scopes cap what rules and auto-approval may pass (`confirm.go:59-66`).

The **dashboard app** (not the Assistant model) can do what the connector does and more, through its own RPCs: Needs you, **Review**, session pages.

## 4. Cards and confirmation

**What the Assistant panel renders** (`web/src/components/assistant/`):

| Card / element | File | Source |
|---|---|---|
| Approval card ("Approve this action?"): summary, exact params, expiry, Decline / Approve / "Always approve …" / "Approve everything from now on" | `cards.tsx:133` (`ConfirmationCard`) | server `AssistantConfirmation` (`internal/protocol/assistant.go:90-126`) |
| Launch summary rows: kind, workspace, agent+model+mode, effort, tier, account, fallback, task, reason, matches saved defaults | `launch-summary.tsx` | `Defaults`, `Reason`, `Task` on the card |
| Action record: approved / auto-approved / rule, done, failed, declined, expired, withdrawn, did not finish; links to target; **Retry** drafts text | `action-card.tsx:135`, `lib/assistant-actions.ts` | transcript notices + tool calls (`confirm.go:351-445`) |
| Reads folded into one line ("Read 3 sessions") | `action-card.tsx:244` (`ReadsLine`) | tool calls |
| **Actions** history list | `action-history.tsx:68` | same |
| The agent's own ACP question/permission | `cards.tsx:48` (`AssistantRequestCard`) | ACP request; answered by `assistant.answer` (`assistant.go:1103-1109`) |
| Queued / not-sent prompt with Remove / Retry / Dismiss | `cards.tsx:86` | queue rows |
| First-run "How should your assistant act?" | `approval-choice.tsx:18` | settings |
| Auto-approve suggestion | `suggestion.tsx:48` | `SuggestAutoApprove` (`confirm.go:37-41`) |
| Preference Saved/Updated/Forgotten with Undo | `preference-notice.tsx` | preference actions |
| Watch notice (finished / needs input / needs attention) | transcript notice row | `internal/assistant/notice.go:40-82` |
| Setup, failed, empty states with starter prompts | `states.tsx` | status |

The model writes Markdown text only. It has no tool that emits a structured card (session, PR, picture). Every card above is built from server records or tool calls: not found otherwise.

**How a write is confirmed** (`confirm.go:54-158`).
- First a grant is checked, then approval rules, then auto-approval; otherwise a card is raised.
- A dashboard turn waits up to 10 min. A connector turn parks for 24 h (`card.go:27-32`).
- Cards are durable. Any device can decide one; the first decision wins (`docs/assistant.md:456-482`).
- A late approval rebuilds the card and refuses it if it reads differently. It runs once, writes the outcome into the conversation, and **does not wake the model** (`card.go:590-645`, `docs/assistant.md:474-481`).

**Authority guards.**
- Rules: only launch, inject, kill and env.save, keyed by server-built parameters. Created only by a person clicking **Always** (`internal/grant/decide.go:91-92`, `internal/assistant/rules.go:31-104`, `docs/assistant.md:509-576`).
- Auto-approval covers the same four methods. Never another member's session (`confirm.go:31-35`).
- Grants: only `observe` and `answer.questions` are grantable (`internal/grant/decide.go:127-134`). There is a restricted list no grant passes (`decide.go:94-99`).
- Calls with no running turn are "unattended": they park on a 24 h card or are refused, and no rule or auto-approval passes them (`assistant.go:1069-1079`, `internal/assistant/unattended_test.go:40-207`).
- `in_person` questions are refused to both the Assistant and connectors (`internal/sshd/question_answer.go:162`, `:381`).

Everything acts with the member's authority. Messages are stored `via the Assistant` and shown with a badge (`docs/assistant.md:319-338`).

## 5. Proactivity

**Can the Assistant speak first? No.**
- Only the person's prompt and the connector ask start turns (section 1).
- The server writes three kinds of model-free lines into the conversation:
  - **watch notices** for sessions the Assistant launched, reopened or messaged (`internal/assistant/notice.go:36-82`, called from `internal/watch/assistant.go:298`);
  - outcomes of late-approved cards (`docs/assistant.md:478`);
  - warnings such as "Session … is not watched" (`assistant.go:566-575`).
- These raise a toast and a badge (`docs/watches.md:226-228`). No model reads them.

**Standing jobs and watches.**
- Session watches support `needs_you`, `finished`, `pr_merged` and `ci`. PR watches support `ci`, `review`, `merged` and `closed`. `relay_to` copies a notice into up to 4 sessions' inboxes (`docs/watches.md:22-45`, `:250-286`).
- The Assistant cannot schedule itself: no timers, cron denied (`docs/assistant.md:41-51`).

**"Wake the Assistant to decide on its own": still missing (CLO-174 confirmed at HEAD).**
- Events are recorded (`internal/memberevent/record.go:53`) and batched (`internal/store/wake_batch.go`). Batches are closed by the hourly grant-follow sweep (`internal/watch/grant_follow.go:22`).
- Nothing consumes a closed batch. `BuildStatePack` has no caller.
- No queue entry with an `event:` origin exists (grep `"event:` in `internal` finds none).
- Planned in `engineering/plans/2026-12-04-assistant-liaison.md:538-579` (PR 2.3) and v2 Phase 5 (`engineering/plans/2026-11-03-assistant-v2.md:368-388`).
- The assistant-liaison plan puts wakes in a **separate, disposable** agent session that reports through rows, not in the person's conversation (`2026-12-04-assistant-liaison.md:540-552`).

**What reaches a phone today when a session needs a person.**
- A session need pushes straight from `internal/push`, with no Assistant involved. A question's push opens Needs you at the question: `/?page=needs-you&id=<q>` (`internal/push/need.go:85-133`, `:178-179`).
- Watch notices open the session or PR link (`internal/watch/evaluate.go:281`, `:309`, `pr_evaluate.go:83`).
- Assistant cards push "Assistant asks for approval" and open `/?assistant=1&card=<id>` (`internal/push/cards.go:19-28`, `:60`). Review/Decline actions are available where the device supports them; the card itself must approve (`docs/watches.md:357-380`).
- Levels: `blockers`, `batched` (default) or `all`, plus quiet hours, a 2-minute coalesce and a server-written digest (`docs/watches.md:288-393`).
- No push is written by the model.

## 6. Needs you, questions and decisions

**Today.**
- A session asks with `cloudfield-internal ask --owner`, a report's `--questions-file`, or a `needs-input` report (CLO-174 §"The person's decision today"; `internal/coord/questions.go`).
- Questions, permissions, forms, room questions, blocked/failed/ended runs and queued messages appear in `attention.list` (`internal/ops/attention.go:96-111`).
- A person answers in Needs you or with `cfd answer`. Slack buttons answer agent requests (`internal/slack/act.go:167-216`).

**The Assistant's part.**
- It reads attention with `aether_needs_attention`.
- It answers agent requests and room questions through a card.
- It answers owner questions only under an `answer.questions` grant, own sessions only, never `in_person` (`tools.go:298-316`, `docs/assistant.md:630-643`).

**CLO-177 train** (all OPEN drafts; nothing is on main; `web/src/components/focus/` does not exist at HEAD):

| PR | Adds |
|---|---|
| #2684 (2a, base of the web stack) | Focus in Needs you: a session's decisions as a group, blocker first; option pictures at desktop/phone size; Compare; Confirm sends the version on screen. `web/src/components/focus/{decision,decisions,group,picture}.tsx` |
| #2693 (1a) | Versioned questions. `group {id,name}`, up to 4 `pictures` per option (`packet_id`, `artifact_id`, `viewport` desktop/phone, `caption` ≤256 B, `alt` ≤1 KiB); `replaces` makes version n+1. `question.answer` takes `version` + `idempotency_key`. `version_changed` / `already_answered` refusals. Answer kinds option/words/default. Migration v166. All behind `coord.Config.PictureQuestions` (off) |
| #2697 (1b) | Pictures must be the asking session's own retained captures. The server sets `digest`, `width`, `height`, `expired`. Bytes are served only on a digest match. An option whose pictures all expired is refused (`pictures_expired`) |
| #2703 (1c, not in brief) | CLI/MCP flags for sessions to ask with pictures; `cfd answer --option --version`. **The Assistant's tool socket and the server refuse the Assistant any question with pictures, a group or version >1** |
| #2706 (2d server, not in brief) | `question.pictures.request` (one per version; connector and Assistant refused `not_allowed`). `attention.list` shows `pictures_requested {at, by_name}` |
| #2708 (1b-ii; brief's "ask for new pictures" title is actually #2714) | Records `git_head`/`dirty` around each capture (`verified`). Answers record the checkout seen ≤60 s earlier and mark `pictures_out_of_date` (warn, do not refuse). Migration v167 |
| #2701 (2b) | Zoom (`focus/zoom.tsx`), answer receipts, earlier versions in Past questions, out-of-date and expired states |
| #2702 (2c) | **Decisions in the Assistant panel**: `web/src/components/focus/assistant-decisions.tsx` (`AssistantDecisions`), mounted in `assistant/panel.tsx` in both setup and conversation states. Same `Decision` component and `question.answer` path as Needs you. "No new server operation and no model call … never written into the conversation or sent to the model" |
| #2710 (1d) | Connector `aether_answer` takes `version`; attention items show `version` and a picture count. Still 35 tools |
| #2714 (2d web) | **Ask for new pictures** button in Focus (Needs you and the Assistant) calling `question.pictures.request` |
| #2722 (2g) | Keeps a decision's actions and phone picture reachable without scrolling in both homes; Zoom opens at Fit |
| #2724 (switch-on) | One line `PictureQuestions: true` in `internal/server/svc_coord.go`. Merges last, after the whole train (#2693, #2697, #2703, #2706, #2710, #2715, #2708, #2720, #2713, #2684, #2701, #2702, #2714, #2718, #2721, #2722) |

**The decision-card model, if the train lands:**
- Question text.
- Options (id, label), each with up to 4 pictures: viewport, caption, alt, digest, size, revision, `verified`, `expired`.
- The asker's pick and reason; a default with deadline; urgency (blocking/soon/fyi); `in_person`.
- Group (id, name), with an independent answer per question.
- `version`, plus `earlier` versions with their pictures (history).
- `pictures_requested`.
- The checkout now vs. the pictures' revision (out of date, uncommitted).
- Receipts: answer kind, version, and the out-of-date mark.

Rendered by `focus/group.tsx` (`DecisionGroupCard`, `OpenDecision`, `useBatchReceipts`), `focus/decision.tsx` (`Decision`, `useAttempts`, `useBusy`), `focus/picture.tsx`, `focus/zoom.tsx`, `routes/needs-you/ask-card.tsx`, and, in the Assistant, `focus/assistant-decisions.tsx`.

**What a phone design can depend on:**
- A dashboard-rendered decision region inside the Assistant panel, answered by the person, not the model.
- It works while the Assistant needs setup (#2702).
- Pushes for questions still open Needs you, not the Assistant (`push/need.go:179`); no PR in the train changes that.

## 7. What it can show about work

Reads the model can make (section 3):
- `get_session`: state, waits, sandbox, disk, launch receipt (agent, model, account, fallback). With `evidence: true` it adds PR/CI/reviews, and release/deploy marked "unknown" (`internal/ops/progress.go:12-17`, `read.go:444-540`).
- `session_history`: reports and conversation.
- `session_changes`: commits, conflicts, optional diff, latest evidence packet notes (`read.go:780-840`).
- `pr_status`; `changes` (cursor feed, `internal/ops/changes.go`); `activity_summary`.

Gaps in what it can show:
- **Pictures:** no Assistant tool opens capture bytes. Grep for artifact/capture in `internal/ops` finds only evidence notes (`read.go:824`).
- **Ownership:** list rows carry no owner or current controller field (`read.go:168-181`). The launch receipt names the account.
- **Rendering:** results reach the person only as the model's Markdown prose; no structured session/PR card renders from them.

Could a phone home be built from existing data?
- **"Work in flight" glance:** yes, web-only. The dashboard already has run lists, attention and events. #2702 is the precedent: render beside the conversation with no model call.
- **"Summary first" session sheet:** the facts exist as RPCs (`run.get`, `run.report.get`, `run.pr.status`, `run.pr.feedback`, `run.evidence.list`, `run.git.log`/`diff`). The last report summary is the only ready-made summary. A model-written summary needs an Assistant turn per request (cost, latency, no cache); a cached one needs new server work.

## 8. Inputs

- **Text:** yes. `AssistantPromptParams` is text + idempotency key + view context + door (`internal/protocol/assistant.go:300-309`).
- **Images/attachments:** no.
  - Paste shows "The Assistant takes text only. Paste images into a session's message box." (`web/src/components/assistant/composer.tsx:159`).
  - "Attachments" are id-only context chips (`protocol/assistant.go:366-375`).
- **Voice in:** server dictation, English only (Parakeet), off until an admin installs it. The mic sits beside Send and returns editable text; sending is explicit (`composer.tsx:168`, `docs/dictation.md:1-25`).
- **Voice out:** not found. The dictation runtime is the `no-tts` build (`internal/dictation/install.go:56`).
- **Slash commands and mentions:** not found in the composer or chips.

## 9. Gaps for an Assistant-first phone home (ranked)

Size: S ≈ days, M ≈ 1-3 weeks, L ≈ 4-8 weeks (judgment). "Blocking" means it must land before a phone home conversation can ship.

| # | Gap | Where | Size | Blocking? |
|---|---|---|---|---|
| 1 | **A home that does not depend on the model being on and signed in.** Off removes the surface entirely (`docs/assistant.md:147-160`). Setup state needs a vendor sign-in. The home needs a composer-less fallback showing glance and decisions, as #2702 does in setup | web (plus server for decisions: CLO-177) | M | Blocking |
| 2 | **Lasting history separate from model context.** New conversation and agent switch delete `items.jsonl` (`assistant.go:795-833`). There is no retention bound and no archive. Keep a home timeline the person cannot wipe by resetting the model, and bound or page it | both | M | Blocking |
| 3 | **Proactive items in the conversation** ("decision arrived", "work finished", "PR merged") for all of the member's sessions, not only Assistant-launched ones (`notice.go` is fed only by `source: assistant` watches). Either server-written items, or a dashboard timeline merging attention and events with the transcript (#2702 pattern) | both (web-only possible) | M | Blocking |
| 4 | **Decisions in the home.** Depends on the CLO-177 train plus switch-on #2724, all drafts. The model cannot answer picture questions (#2703); the person answers through `Decision` | server (land train), web | M (landing) | Blocking for decisions with pictures; plain questions work today in Needs you |
| 5 | **Push opens the home at the item.** Cards already open `/?assistant=1&card=` (`push/cards.go:27,60`). Questions open Needs you (`push/need.go:179`). Watch notices open the session or PR. Add a home deep link with an item anchor for each | both | S | Blocking |
| 6 | **Work-in-flight glance** (running, waiting, needs you, whose, steering) | web; server only to add owner/controller to ops rows (`read.go:168-181`) if the model must say it | S-M | Blocking (web part) |
| 7 | **Session "summary first" sheet** without opening a session: last report, PR/CI, evidence, changed files, questions | web from existing RPCs; server for a cached summary | M | Blocking (web part); cached summary can follow |
| 8 | **Inline rich cards in the transcript** (session, PR, pictures) when the model mentions them. The model emits Markdown only; cards come only from tool calls/records. Render cards from tool results, or add a display tool | both | M-L | Can follow |
| 9 | **Model speaks first / judges events** (assistant-liaison plan R2: state pack, wake budget, event-origin turns). `BuildStatePack` has no caller | server | L | Can follow (home can ship with server-written items) |
| 10 | **Launch with full settings by words.** The Assistant cannot set `branch` or `permission_prompts` (`write.go:114`). No `effort` or resource limits in launch input (`write.go:39-60`). Templates can be launched, not created or scheduled | server | S | Can follow |
| 11 | **Voice.** Push-to-talk exists if installed (English only, admin install). No spoken replies, no hands-free | web (S for home placement); TTS L | S / L | Can follow |
| 12 | **Images in prompts** | both | M | Can follow |
| 13 | **Multiplayer.** One private conversation per member. The model sees all visible sessions but not owner/controller in rows. Messaging another member's session always needs a card. No Assistant-to-Assistant requests (v2 Phase 6 unbuilt). Session handoff exists | server M (fields), L (requests) | M-L | Can follow; home must label "yours / teammate's" from run data (web) |
| 14 | **Offline and slow network.** No offline cache (`web/public/sw.js` handles push only). Send times out at 60 s and retries with the same key (`composer.tsx:24-25`). Every turn restarts a container and re-checks the vendor sign-in (`docs/assistant.md:73-79`, `:101-118`). A queued draft is lost if the app is killed mid-send. Show cached glance/decisions offline; measure time to first token | web (M), server (latency, S-M) | M | Can follow; first-token latency should be measured before ship |
| 15 | **Evals.** 17 scenarios, none for home summaries, proactive items, decisions, or multi-member. Fixture gaps (`launch.defaults.get`) persist | server | S-M | Blocking only if the home shows model-written summaries |
| 16 | **Docs truth.** `instructions.md:3-17` and `docs/assistant.md:340-342` say it runs in the member's environment. Fix before a phone home promises installs | server (instructions), docs | S | Can follow |

## 10. Linear and Slack, as they touch the Assistant

- **Linear:** `internal/linear` is an issue-URL parser plus a member API client (`internal/linear/issueurl.go`, `internal/linear/api/`).
- The Assistant can only pass `linear_issue_url` on a launch. Otherwise the first linear.app URL in the task is used (`internal/ops/write.go:53`, `:341-345`).
- No `linear.*` method is in the Assistant's tier map (`tools.go:44-112`). It cannot list, read, create or update issues. Neither can the connector.
- **Slack:** the bot is a second push sink. It DMs a run's owner what Web Push announces (`internal/slack/slack.go:1-5`).
- A thread reply becomes `run.inject` as the linked member (`internal/slack/act.go:124-157`). A button answers an agent request with `run.input.respond` (`act.go:167-216`).
- Slack never calls the Assistant and does not relay Assistant cards: grep for "assistant" in `internal/slack/*.go` finds nothing. The guide mentions only the sign-ins export notice in Slack (`docs/assistant.md:157-158`).
