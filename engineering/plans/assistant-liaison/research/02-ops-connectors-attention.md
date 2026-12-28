# Research 02: ops layer, connector scopes, Needs you, coord ask/reply, watches, push, audit

Read-only fact collection. Paths are relative to the repo root. "not found" means searched and absent.

## 1. internal/ops: the shared operation registry

- Package doc: one registry both the connector and the built-in assistant serve (`internal/ops/ops.go:1-7`). `Ops = slices.Concat(readOps, launchOps, changesOps, writeOps, controlOps, actOps, prOps, memoryOps, watchOps, askOps, assistantOps, preferenceOps)` (`ops.go:405`).
- Scopes: `read` (always), `write`, `control` (`ops.go:36-44`). Assistant tiers: `TierNone`, `TierRead` and `TierReversible` (at once), `TierConfirmed` (member approves first) (`ops.go:46-54`).
- An op is served to a connector iff `Scope != ""` and the scope was granted (`ops.go:410-412`); to the assistant iff `Tier != TierNone` (`ops.go:415-417`).
- Every op declares the RPC methods it may call (`.calling(...)`); a call to an undeclared method fails (`ops.go:419-432`).
- Callers (the only two registrations in non-test code):
  - Connector (MCP, serves ChatGPT plugin and Claude connector alike): `internal/connector/connector.go:296`.
  - Assistant tool socket (MCP bridge inside the member's environment container, socket `/run/cloudfield-assistant/assistant.sock`): `internal/mcpbridge/assistant.go:11-19`, selected by `cfg.Assistant` at `internal/mcpbridge/mcpbridge.go:71-72`.
  - There is no separate ChatGPT-plugin registration: `docs/chatgpt-plugin.md` and `docs/claude-connector.md` describe listings for the same connector server.
- Surface differences: connector write calls get a 40 s budget (`ops.go:101-103`) and a per-connector write rate limit, burst 30, one more per 2 s (`internal/connector/connector.go:55-58`); assistant calls have no budget; its Confirmed calls block until the member decides (`ops.go:58-69`).
- Result shape: one-line summary plus JSON; agent/teammate text under `untrusted`; write results carry `write: done|pending` (`ops.go:279-296`).

### Op table

Columns: C = served to connector (scope), A = assistant tier. "none" = not offered. RPC methods are those in `.calling` (abbreviated, `Method` prefix dropped).

| Op | R/W | C | A | Main RPC methods | Source |
| --- | --- | --- | --- | --- | --- |
| cloudfield_list_workspaces | R | read | Read | WorkspaceList, AgentList | `read.go:81` |
| cloudfield_list_sessions | R | read | Read | RunList, AttentionList, WorkspaceTimeline | `read.go:84` |
| cloudfield_get_session | R | read | Read | RunGet, RunPRStatus, RunChildren, RunPRFeedback, RunRoomList, AttentionList | `read.go:89` |
| cloudfield_session_history | R | read | Read | RunACPHistory, TerminalHistory, RunReportGet | `read.go:93` |
| cloudfield_needs_attention | R | read | Read | AttentionList, WorkspaceTimeline | `read.go:97` |
| cloudfield_read_request | R | read | none | AttentionList | `read.go:100` |
| cloudfield_activity_summary | R | read | Read | InsightsGet | `read.go:103` |
| cloudfield_session_changes | R | read | Read | RunGitLog, RunEvidenceList, RunGitDiff | `read.go:107` |
| cloudfield_pr_status | R | read | Read | RunPRFeedback | `read.go:110` |
| cloudfield_overlaps | R | read | Read | RunOverlaps | `read.go:113` |
| cloudfield_memory_search | R | read | Read | MemorySearch, MemoryShow | `read.go:116` |
| search, fetch (ChatGPT deep research) | R | read | none | RunList / RunGet | `read.go:120,123` |
| cloudfield_launch_options | R | read | Read | WorkspaceList, AccountList, AccountUsage, TemplateList, LaunchDefaultsGet | `launch.go:164` |
| cloudfield_changes (cursor feed: status, reports, messages, pr, lifecycle) | R | read | Read | ChangesList | `changes.go:21` |
| cloudfield_watches | R | read | Read | WatchList, WatchGet | `watch.go:42` |
| cloudfield_launch_session | W | write | Confirmed | RunLaunch, TemplateLaunch | `write.go:108` |
| cloudfield_message_session | W | write | Confirmed | RunInject | `write.go:116` |
| cloudfield_answer | W | write | Confirmed | RunRoomPost (teammate question), RunInputRespond (agent question) | `write.go:120`, `write.go:741-774` |
| cloudfield_pause_session / cloudfield_resume_session | W | write | Reversible | RunPause / RunResume | `write.go:124,127` |
| cloudfield_mark_reviewed (complete/later/not-yet) | W | write | none set (Tier zero = TierNone) | RunCloseCheck, RunReview | `write.go:130-133` |
| cloudfield_session_lifecycle (relaunch, protect, unprotect, archive, restore) | W | write | Confirmed | RunRelaunch, RunProtect, RunArchive | `act.go:41` |
| cloudfield_memory_add / cloudfield_memory_pin | W | write | Confirmed | MemoryAdd, MemoryPin/Unpin | `memory.go:27,31` |
| cloudfield_watch | W | write | Reversible | WatchCreate, WatchUpdate | `watch.go:45` |
| cloudfield_unwatch | W | write | Confirmed | WatchDelete | `watch.go:48` |
| cloudfield_ask_assistant | W | write | none | AssistantAsk | `ask.go:25` |
| cloudfield_decide_assistant_card | W | write | none | AssistantAsk | `ask.go:29` |
| cloudfield_decide_approval (allow/deny, `always`) | W | control | Confirmed | AttentionList, RunInputRespond | `write.go:137` |
| cloudfield_stop_session (kill, or close with outcome merged/abandoned) | W | control | Confirmed | RunKill, RunCloseCheck, RunClose | `write.go:141` |
| cloudfield_switch_session_mode | W | control | Confirmed | RunModeSwitch | `act.go:47` |
| cloudfield_handoff_session | W | control | Confirmed | RunHandoff | `act.go:52` |
| cloudfield_pr_create / cloudfield_pr_merge | W | control | Confirmed | RunPRCreate, RunPRMerge | `pr.go:31,35` |
| cloudfield_get_workspace, cloudfield_usage, cloudfield_environment_status, cloudfield_docs, cloudfield_view_context | R | none | Read | WorkspaceGet, AccountUsage, TerminalStatus, AssistantDocs, AssistantViewContext | `assistant.go:36-51` |
| cloudfield_save_launch_defaults, cloudfield_save_environment | W | none | Confirmed | LaunchDefaultsSet, EnvSave | `assistant.go:52,56` |
| cloudfield_my_preferences | R | none | Read | AssistantPreferences | `preference.go:27` |
| cloudfield_remember | W | none | Reversible | AssistantRemember | `preference.go:32` |
| cloudfield_forget | W | none | Confirmed | AssistantForget | `preference.go:38` |

Note: `cloudfield_mark_reviewed` has no `.offer(...)` call in the op definition I read (`write.go:130-133`), so by `register` (`ops.go:415-417`) the assistant does not serve it; `docs/assistant.md:180-191` also lists no mark-reviewed row. Verify before relying on it.

### Not in ops (session-facing MCP tools)

The in-session MCP bridge (`internal/mcpbridge/tools.go`, `children.go`), used by agents inside a session, is a different set: `cloudfield_status`, `cloudfield_send`, `cloudfield_inbox`, `cloudfield_ask`, `cloudfield_reply`, `cloudfield_report` (`tools.go:20-25`), `cloudfield_subsession_options/start/subsessions/cancel` (`children.go:23-57`), `cloudfield_memory_*` (`memory.go`). They talk to the coordination socket as a session. Neither connector nor assistant calls them. Subsessions are therefore not an ops operation: the connector and assistant have no `subsession start`; they see children through `cloudfield_get_session` (RunChildren). No subsession-start op exists in `internal/ops`.

## 2. Connector scopes and enforcement

Scope table, from `docs/connectors.md:354-358` and the op definitions above:

| Scope | Consent page label (`internal/sshd/connector_scope.go:25-28`) | Tools |
| --- | --- | --- |
| read (always) | none | list_workspaces, launch_options, list_sessions, get_session, session_history, needs_attention, read_request, activity_summary, session_changes, pr_status, overlaps, memory_search, changes, search, fetch, watches |
| write | "Launch and message" (default checked) | launch_session, message_session, answer, pause_session, resume_session, mark_reviewed, session_lifecycle (relaunch/protect/archive/restore), memory_add, memory_pin, watch, unwatch, ask_assistant, decide_assistant_card |
| control | "Stop and approve" (default unchecked) | decide_approval, stop_session, switch_session_mode, handoff_session, pr_create, pr_merge |

Requested capability map (all `cloudfield_`-prefixed except search/fetch):

| Capability | Tool | Scope |
| --- | --- | --- |
| Status of all sessions | list_sessions (mine default true on connector, false on assistant: `read.go:84-88`), get_session, changes, activity_summary | read |
| Inbox / attention | needs_attention, read_request | read |
| Send message to a session | message_session | write |
| Answer a session's question | answer (teammate question and agent question with options); decide_approval for permissions | write / control |
| Answer a blocked or needs-input report | message_session (`attention.go:157-160`) | write |
| Launch | launch_session | write |
| Subsessions | none in ops; see section 1 | n/a |
| Close / archive | stop_session with outcome (close), session_lifecycle archive | control / write |
| Merge | pr_merge (after pr_status) | control |
| Memory | memory_search / memory_add / memory_pin | read / write / write |

Enforcement:
- Tools: `tools/list` shows only tools of granted scopes (`ops.go:407-412`).
- Methods: `connectorMethodScopes` maps every RPC method to the scopes it needs; a method missing from the map is refused to every connector (`internal/sshd/connector_scope.go:46-100`). `run.input.respond` needs write or control (`:81`), more precisely the scope of the request it answers; `run.review` needs the scope of the run it would close (`:43-45`). Consent page: scopes other than `offline_access` requested by the client are ignored (`docs/connectors.md:349-352`; `internal/connector/authorize.go:399-408`).
- Docs note `docs/chatgpt-plugin.md:65` and `docs/claude-connector.md:255` still say per-method enforcement is "#591 open"; the code above enforces it. Docs are stale there.
- Connector tool-list budget: at most 40 tools and at most 15000 bytes of names, descriptions and compact input schemas, at most 3500 bytes per tool (`internal/ops/connector_test.go:266-295`; rationale `docs/chatgpt-plugin.md:151-166`); the edge has a second 15000 check (`internal/edge/edgetest/connector_security_test.go:87`). `docs/plans/2026-10-22-mcp-assistant-tools.md:169` measured about 12.9 KB at the time. The op count is 40-ish with all scopes; the exact current size is not measured here (run the test).
- Assistant is not limited by this budget. The assistant tools are the same op definitions with `hide`/`defaultOn` per surface (`ops.go:333-356`).

## 3. "Needs you" / attention

Source of truth for the list: `attentionRows` in `internal/sshd/attention.go:352-500`, a server port of the dashboard's rows (`web/src/lib/needs-you.ts`, per `attention.go:47-49`). Each run is listed once, under the first row that holds for the viewer (`attention.go:537-544`). `ops/attention.go` only re-labels and ranks it for tools (`ops/attention.go:17-231`).

What goes in (row, in order; kind constants `internal/protocol/attention.go:26-37`):

| Kind | Holds when | Who it is for | Line |
| --- | --- | --- | --- |
| permission (sudo) | open sudo request | owner, and admins | `sshd/attention.go:353-364` |
| permission | open `permission` input request | owner or controller | `:365-378` |
| question | open question/form/extension_ui request (not for Background runs) | owner or controller | `:379-390` |
| queued-message | a message from a teammate awaits the controller's approval (also server agent-mail "The agent has unread mail...") | controller | `:391-407` |
| room-question | a teammate asked the owner a question in the session room (`UnansweredQuestions > 0`) | owner | `:408-428` |
| disconnected | `Activity == disconnected` | owner | `:429-441` |
| blocked | `Activity == needs-you` and reason starts with the blocked prefix (a `blocked` report) | owner | `:442-452` |
| needs-input | any other `needs-you`: a `needs-input` report, usage limit, turn cut short, broken wait, stalled | owner | `:453-481` |
| ready | success reported, review pending, "Not blocking; nothing waits on the user" (`ops/attention.go:109`) | owner | `:482-495` |
| failed | live failure nobody has seen | owner | `:496-508` |
| ended | server ended session before it finished; unopened (separate, `endedItem`) | owner | `:131-166` |

`failure-handling.md:67` gives the same set for the `needs-you` activity: a `needs-input` or `blocked` report, an open permission request or question, an unrecoverable usage limit, an Enhanced turn waiting for a reply, a broken wait, a stalled session. `:72` gives precedence: disconnected, needs-you, working, failed, finished, waiting-agents, waiting-ci, waiting-tools, answered, waiting.

What is NOT in it:
- A question written in the summary of an `answered`, `waiting`, `success` or `failure` report. Only `needs-input` and `blocked` put a reason on the Needs you list (`internal/mcpbridge/tools.go` cloudfield_report description: "needs-input is only for a question a human must answer: the summary is that question, shown as the Needs you reason at turn end"). `answered` "never needs a member and sends no notification" (`failure-handling.md:64`, `coordination.md:740-742`). The card tells agents "Never ask the human in prose and stop; use needs-input" (`coordination.md:733`). So a prose question under another outcome is invisible to Needs you and to push. No code check that detects such a question was found.
- Waiting on agents, CI or tools; working; turn ended without a report; answered (`failure-handling.md:62-64`). A turn that ended without a report is `waiting` with reason `turn ended without a report`, not needs-you.
- A paused session, a completed or non-live session (except ready/ended) (`sshd/attention.go:508-515`), Background (headless) runs for rows lacking `background: true` (question, queued-message, room-question).
- A message sent to the person by an agent: no such channel exists. An agent can only `cloudfield_send`/`cloudfield_ask` another session (`tools.go:95-150`), and `cloudfield_ask` explicitly "does not ask the user" (`tools.go:143`). To reach a person it must `cloudfield_report needs-input`.
- Stalled sessions appear via the needs-input row with `stalled` set (`sshd/attention.go:459-470`); labels in `ops/attention.go:97-101`. `message-behind-turn` shows in the list and sends no push (`failure-handling.md:219-221`).

Ops-layer behaviour (`ops/attention.go`): `answer_with` names the tool per kind (`:143-176`): permission with options -> cloudfield_decide_approval; question with options -> cloudfield_answer; room-question -> cloudfield_answer; needs-input/blocked -> cloudfield_message_session (dashboard when message-behind-turn); ready -> pr_status then mark_reviewed or stop_session with outcome; failed -> get_session then message_session or stop_session. Sort: requests first (rank 0), others 1, ready last (2) (`:178-186`); at most 30 items (`read.go:24`); texts cut at 600 (`read.go:25`). A `cut` mark flags a report reason the server shortened (`:55-114`).

## 4. Ask / reply / coordination

- `coord.ask` (`internal/coord/mailbox.go:304-331`): sender is the connected session socket, not a param; target is another live run id; writes a durable `question` message whose id is its correlation id; returns `question_id` and `recipient_status`. It returns a receipt immediately: it does not block or freeze the asker. The reply arrives later in the asker's inbox (`tools.go:139-146`; `coordination.md:1310-1322`). Idempotency key required on `send/ask/reply/report` (`coordination.md:289-296`).
- `coord.reply` (`mailbox.go:333-393`): only the session the question was addressed to can reply (`question.ToRun != from` -> denied, `:380-385`); it routes only to the original asker, and bypasses the radar overlap grace ("the question itself is the authorization relationship", `:329-332`). The caller is a session (`from domain.RunID`). Nothing in this path lets a person or their assistant reply on a session's behalf; a person's route is `run.inject` (`cloudfield_message_session`), which "reaches the agent as a prompt, not as mail, and is not listed" in `cloudfield messages` (`coordination.md:~508-510`).
- Person-addressed questions are a different mechanism: a teammate's question in the session room (`run.room.post` kind question) shows as `room-question` for the owner; the assistant/connector answers it with `cloudfield_answer` -> `RunRoomPost` kind reply with `CorrelationID` (`ops/write.go:752-761`). An agent's own question (input request) is answered with `RunInputRespond` and option_id (`write.go:762-771`). So the assistant can answer on the person's behalf on both, after approval (Confirmed tier). It cannot do `coord.reply`.
- Held mail: a message to a subsession that a person controls is `held` until they release it (`coordhooks/guide.go:89`); `cloudfield_message_session` waits up to 45 s for the controlling member's approval (`write.go:117`, `docs/assistant.md:204-206`).
- Delivery when the server is slow or restarting: client retries with backoff 100 ms to 2 s for up to 60 s; a request that was sent and lost is retried only for reads and keyed requests; unkeyed non-read mutations are not repeated and fail `-32004` (`coordination.md:303-330`). Delivery is at least once: inbox batches (~16 KiB) with `ack_token`, replay safe (`coordination.md:266-280`, `tools.go:107-112`). A receipt means "queued, not read". Per-session request rate limit: burst 30, 1 per second (`coord/mailbox.go:43-44`).
- Mail wakes an idle session only where Cloudfield can resume it (Enhanced, native integrations, typed-line wake); a protected session is never woken (`coordination.md:748-755`).
- Inbox: peer messages, replies to cloudfield_ask, subsession reports (kind report with outcome) arrive in `cloudfield_inbox` (`tools.go:107-112`).

## 5. Watches

Docs `docs/watches.md`; ops `ops/watch.go`.

- Definition: a subscription on one target the server evaluates, surviving restarts; a notice is information only, never answers, approves, merges (`watches.md:3-11`).
- Targets and conditions (`watches.md:18-29`): `run`: `needs_you` (default), `finished` (default), `pr_merged`, `ci`; `pr` (repo + number, optional run_id): `ci`, `review`, `merged` (defaults), `closed`. `deployed` is refused: "Cloudfield has no deploy signal".
- Session states followed: needs-you, finished (success report, failed, stopped, completed). Merge queue is NOT a watch condition. It exists only in session waits (agent `--until`): `pr:<owner>/<repo>#<n>:merged` resolves as `removed-from-queue` when a merge queue removed it (`watches.md:429`); watch rows do not name it. Wait conditions: `pr:...:merged`, `pr:...:checks[@sha]`, `run:<id>:finished` (`watches.md:405-430`). Those waits belong to the session (source `agent`), appear in `wait_conditions`, never in `watch.list` (`watches.md:14-16`).
- PR source: GitHub polled with the watch owner's `gh` login, every ~1 min while pending, 5 min once quiet, immediately on a `run.pr` event; no webhooks (`watches.md:41-130`).
- States: active, paused, error (retries 30 s doubling to 15 min), done, expired; default expiry 14 days, max 90; cleaned up 30 days after end (`watches.md:130-143`).
- On an event (`watches.md:145-181`): a notice is recorded with one delivery row per channel: `in_app` always; `push` (pending, delivered, no_destination, disabled, held_quiet_hours, batched, failed, cleared, withdrawn, skipped); `assistant` only for `source: assistant` (notice written into the assistant conversation plus toast and badge); `relay` one row per `relay_to` session.
- `relay_to`: up to 4 live sessions in the target's workspace that the owner may message; notice written once as server-authored inbox message (an idle wakeable session gets a turn), untrusted-labelled, max 50 deliveries per watch, permission re-checked before each write (`watches.md:229-265`).
- Assistant watches: the assistant auto-creates a watch (source `assistant`, conditions needs_you + finished) when it launches, relaunches or messages a session (`watches.md:205-227`, `assistant.md:526-548`). Announce once per state; a need that stood when it acted is taken as seen.
- Methods: `watch.create/list/get/update/delete`, `notify.prefs.get/set`; assistant/connector reach only the watch methods (`watches.md:374-402`).
- Watches are per member ("Only you see and change your watches", `watches.md:13`).

## 6. Push notifications

- Decided by `internal/push`: `needOf(run, inputs, paused)` (`push/need.go:54-90`) is "the owner's rows of the dashboard's Needs you table" from run state alone. Statuses reachable: permission (sudo, then permission), question (not Background), then `statusBody`, which announces only when `run.NeedsAttention(false)` holds or a failed run with an unseen result (`need.go:110-140`). A finished success is `finishedOf`, quiet, announced once (`need.go:93-104`).
- Rules (`docs/networking.md:329-368`): owner notified when a session starts needing them; one notification per session (newer replaces older); resolving replaces it silently with "No longer needs you"; pushes wait until the member has left every dashboard for 1 minute; default level pushes needs at once and finished/failed wait for a 30-minute digest; pushes within 2 minutes coalesce; quiet hours hold; working, waiting, stalled sessions never notify; Background sessions do not notify for questions; attached subsession failures/success do not notify. Workspace admins also get budget warnings. Slack sink uses the same need (`sshd/attention.go:275-279`).
- Triggers by row: permission, question, blocked, needs-input report, other need (usage limit, "Waiting for your reply"), Enhanced start failure or disconnect, failed turn/reported failure, reported success ("Finished: review the result", quiet), failed with unseen result.
- No double pushes (`watches.md:183-203`): a watch on a session you own records push `skipped` for `needs_you` notices, "Agent reported done" while the result awaits review, and "Failed: ..." while unseen; these are pushed by the session's own notification. Watch on a subsession, on someone else's session, and all other notices (closed, stopped, completed, PR merged, checks) are pushed. The assistant's finish watch relies on this (`assistant.md:536-548`).
- Assistant cards: pushed with Review and Decline, same rules (`networking.md:366-368`; watches.md "Assistant cards" at `:336`).

## 7. Audit

- Yes. Server audit history, durable, per member: `internal/store/audit.go`, `internal/protocol/audit.go` (`audit.list`, `cloudfield audit`), described in `docs/connectors.md:1115-1180`.
- Entry fields: seq, time, member_id, via (`dashboard|cli|connector|assistant`), connector_id and client, method, workspace_id, target (run/connector/member/...), outcome ok or error with code (`protocol/audit.go:27-38`). It never holds tokens, messages or other params (`store/audit.go:36-37`, `connectors.md:1150`). `ViaAssistant = "assistant"` at `internal/sshd/audit.go:30`, derived at `:254`.
- What is recorded: connector write calls (past the rate limit, and refused ones), every assistant write call, connector create/revoke, account shares, member/device/host/login changes, always-allow changes (`connectors.md:1117-1142`).
- Retention: each member's newest 10,000 call entries, and separately 10,000 security entries (`store/audit.go:13-17`; `connectors.md:1170-1175`).
- Visibility: own entries; super admin sees all; admin sees entries in workspaces they own (`connectors.md:1165-1168`).
- Gap relevant to a liaison: audit entries name the member and the channel (`assistant`), not a distinct assistant instance or on-behalf-of chain; they hold no bodies, so a message's text is not in audit.
- Event records: the event envelope has `ActorID` (a member id), empty for run/server origins (`internal/events/event.go:114-121,447`). Docs say the session's events name the member as actor for assistant pause/resume (`docs/assistant.md:197`). Room messages carry `ActorID`, `ActorDisplayName` and `Via` (`ViaAgentMail` marks one no person sent: `domain.go:1061-1064`, `events/event.go:567-568`). An event does not record that the assistant (not the person) did it: not found in the files read.
- Coordination mail has its own audit-like store `internal/store/coord_audit.go`, not read here.

## Open points / not verified

- Whether `cloudfield_mark_reviewed` is intended to be assistant-offered (no `.offer` in `write.go:130-133`).
- Connector tool list current byte size (test limit is 15000; run `TestConnectorToolList`).
- Whether any code detects a question written inside a non-needs-input report (none found).
- Content of `store/coord_audit.go` and `internal/slack/notify.go` not read.
