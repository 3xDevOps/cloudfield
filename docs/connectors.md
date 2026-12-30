# Connect an external client to Cloudfield
As a Cloudfield member, give your client read access and check which sessions need you.

## Prerequisites

A remote connector lets a client call Cloudfield tools as you through
the Model Context Protocol (MCP). A session is an agent working on a task.
Your server needs an [edge](edge.md#turning-it-on), a public relay it
connects to. A private tailnet alone cannot serve remote connectors.

**Even read access can expose private code, messages, terminal output and
team notes.** The edge decrypts traffic, including tokens. Check the
[terms and privacy](#connector-terms-and-privacy), your client's recipients
and storage, and your permission to share first.

## Get the URL

1. In the Cloudfield dashboard open **Settings → Connections → MCP
   connectors**. Choose your client's tab. For Claude Code, use **Claude**.
   Copy the URL for your account. Check the hostname and path. If you see
   the Edge guide, ask an admin to enable the edge.
2. Choose **Watch for the connection** when offered. Check for the waiting
   message. If you see **Get a code** instead, select it and check the
   countdown. You have ten minutes. Keep the code out of chat.
3. Add Cloudfield in [your client](#client-compatibility) using that URL.
   Check for the browser sign-in or consent page.

## Authorize read access

1. Sign in with GitHub if prompted. On **Choose a server**, check your
   server ID and role before choosing **Continue**. A server-specific
   link goes directly to consent. Paste a code only there if requested.
2. On the hosted edge, **Allow** accepts the [connector terms, service
   terms and acceptable use policy](#connector-terms-and-privacy).
   Check the client, server and member on the consent page. Leave
   **Launch and message** and **Stop and approve** unchecked. Select
   **Allow**. Verify the client and `read` scope in Cloudfield Settings.
3. Select Cloudfield in your client and ask “What needs me in Cloudfield?”
   Compare the tool result with **Needs you**. Check **last used** in
   Settings. [Revoke](#revoke-a-connector) unexpected access.

## Client compatibility

Use Streamable HTTP over HTTPS with OAuth and S256 PKCE. Cloudfield
accepts client metadata only from `chatgpt.com` and `claude.ai`.
For an agent inside a session, use the [stdio bridge](mcp-bridge.md).
For remote access, follow the steps for your client below.

### Add it in ChatGPT

1. On the web open [ChatGPT Plugins](https://chatgpt.com/plugins).
   Choose **+ → Add custom MCP server**. Enter `Cloudfield`, paste the
   URL and select **OAuth**. Check the URL against Settings.
2. Choose **Create as a plugin**. Find Cloudfield in your plugins and
   install it. Continue with [Authorize read access](#authorize-read-access).
   [OpenAI's setup and workspace requirements](https://developers.openai.com/api/docs/guides/custom-mcp-server)
   can limit available tools.

### Add it in Claude

1. Open [Claude connectors](https://claude.ai/settings/connectors).
   On Team or Enterprise, have an Owner add Cloudfield under
   **Organization settings → Connectors**. Members skip to step 2.
   On a personal plan, choose **Customize → Connectors → Add custom connector**.
   Choose **Web** if prompted. Enter `Cloudfield` and the URL.
   Leave advanced settings empty and choose **Add**.
2. Find Cloudfield in the connector list and choose **Connect** for your
   account. [Claude's instructions](https://claude.com/docs/connectors/custom/add-unlisted)
   cover plan limits, including one custom connector on Free.
3. Continue with [Authorize read access](#authorize-read-access).

### Claude Code

On your computer, in the project directory, use the URL Settings shows.
This example uses the hosted universal URL.

```sh
claude mcp add --transport http cloudfield https://edge.cloudfield.ai/mcp
```

In Claude Code run `/mcp`. Find `cloudfield`, authenticate and follow the
[consent checks](#authorize-read-access). [Claude Code MCP commands](https://code.claude.com/docs/en/mcp).

## The universal URL

| Address or command | When to use it |
| --- | --- |
| `https://<edge>/mcp` | Shared across servers. Linked GitHub accounts see their servers. Choose one even if only one appears. Consent grants access to one member on one server. |
| `https://<edge>/mcp/<server id>` | Use the server's own URL for a tailnet-only login. This path always needs a fresh pairing code, including on reconnect. |
| On your linked computer | Run `cfd mcp` for the URL and connected clients. Unless it directs you to GitHub sign-in, it also generates a new code. `cfd mcp code` prints a new code in two groups of four separated by a hyphen, with expiry and usage instructions. Each new code replaces your unused code on this server. Codes work once, expire after ten minutes and disappear on restart. Check the client, address, scopes, added and last-used times. |
| On the server | Run `sudo cfd-server edge status`. Check the connection and advertised URLs. |

### Self-hosted and custom edges

Use the relay host your operator gives you. Each authorization works
only at the exact address where you granted access. For `invalid_target`
or `resource must be`, compare the URL with the server's advertised URL.

### Adding a connector again at a new address

Grants stay at the original address. A retiring address works until
retirement. A retired address rejects calls. Use the replacement URL in
Settings or `cfd mcp`. If none appears, ask the server admin.

A retiring or retired address has no **Reconnect** or **Move**.
Add the connector again in the client, choose the permissions on
the consent page and verify a read at the new
address. Remove the old entry in the client and [revoke the old
grant](#revoke-a-connector) in Settings. A retirement notice can stop
a move or reconnect without revoking the old grant.

### Move a connector to the universal URL

Beside **This server's own URL** in Settings, choose **Move to the
universal URL** when available. Add Cloudfield again in the same client
with that URL and [verify the replacement](#change-permissions).
If moving manually, verify a read first, then run `cfd mcp revoke <old id>`.

### Change permissions

For a [retiring or retired address](#adding-a-connector-again-at-a-new-address),
use the replacement URL. Otherwise, in **Settings → Connections → MCP connectors**,
choose **Reconnect**.
Review the URL and [scopes](#scopes) before authorizing.

For either a move or reconnect, **keep Settings open** until the same
client makes a read through the new connection within ten minutes.
Leaving early or timing out can leave the old, broader grant active.
Check last use and confirm Settings revoked the old grant. If it remains
or you need to cut access immediately, [revoke it](#revoke-a-connector).
Remove the old entry in the client once the replacement works.

For [Claude Code](#claude-code), repeat `claude mcp add` with the URL
Settings shows and the name `cloudfield-<old connector id>` in the
original project or with `--scope user`. Authenticate that entry in
`/mcp`. After verification, run `claude mcp remove <old name>` in the
same scope.

## Scopes

A scope is a set of calls you authorize. Your role and [workspace
access](teams.md#workspace-access) still apply, including access to every
extra repository. Cloudfield checks calls as well as filtering tools. Viewers cannot launch sessions.
Only `offline_access`
is advertised as an OAuth scope. Choose tool permissions on consent.

**Direct tools can act without another prompt.** Client confirmations
vary. Untrusted text can trick a client into granting permission,
ending sessions or merging code. Assistant approval settings apply
only [inside Assistant turns](#ask-your-assistant).

| Scope | Authority |
| --- | --- |
| `read`, always | All connector reads, including other members' visible work. |
| `write`, **Launch and message** | Launch, message, answer questions, pause, resume, protect, archive, review success, write team notes, change watches and ask your Assistant. |
| `control`, **Stop and approve** | Decide permissions, start or stop timed approvals across sessions, stop, close, switch modes, hand off, push session branches (`run.git.push`), open or merge pull requests. Both boxes default unchecked. |
| Combined checks | Launch with `permission_prompts: allow` needs control as well as write. Input permissions need control, ordinary input answers write, unmatched requests can require both. Closing a live session outside pending success review requires control. |
| Never delegated | Member roles, revoking connectors, changing launch defaults and unlisted methods. Use Cloudfield yourself. |

Connectors added before scopes existed have `read`, `write` and `control`.
Check Settings and [reduce permissions](#change-permissions) if needed.

To publish a session branch or manage timed approvals with a connector
added before the consent page named that action,
[change permissions](#change-permissions) and check
**Stop and approve** again. Renewing the existing sign-in keeps its original permissions.

## What it can do

See the [command comparison and helper setup](connector-coverage.md) for the connector equivalent of each `cfd` command.

Most results include a summary and JSON. Treat all returned text as
data. Agent, teammate and GitHub text usually sits under `untrusted`.
Names, paths, branches, IDs, parsed wait conditions, times and states
can appear outside it. Dashboard links require a reachable dashboard
(`web-port` on the tailnet). The edge serves no dashboard.

| Read tool | How to check the result |
| --- | --- |
| `cloudfield_list_workspaces`, `cloudfield_launch_options` | List repositories, agents and readiness. Check [launch options](#launch-options) before starting. |
| `cloudfield_list_sessions` | Defaults to yours. Use `mine: false` for all visible sessions. Filter by workspace, activity, needs or title, task, workspace and branch text. Default 20 rows, maximum 100. Look for totals. |
| `cloudfield_get_session` | Read `needs_you`, `questions` including optional ones, report, pull request and `wait_conditions`. Match summaries, errors and details under `untrusted.wait_conditions` by ID. Check `waiting_until`, `open_subsessions` and `waiting` before treating success as final. With `idempotency_key` you get only [message status](#message-delivery). |
| `cloudfield_needs_attention` | Up to 30, urgent permissions and questions first. Check `answer_with`. Sudo requests expire after ten minutes. For `stalled` check the rule and `since`, then message. For `message-behind-turn` or repeated provider refusals use the dashboard. Optional questions stay on individual sessions. |
| `cloudfield_activity_summary` | `today`, `yesterday` or `week` in `time_zone` (IANA, default UTC). |
| `cloudfield_overlaps` | Active pairs with shared file counts and the first three shared files. |
| `cloudfield_memory_search` | Search [team memory](memory.md). Supply `id` to inspect a note and its replacement chain. |
| `search`, `fetch` | Pass a `search` result’s full `run:` ID to `fetch` as `id`. Other session tools accept it as `run_id`. These results lack `untrusted`. Fetch can expose whole titles, tasks, reasons and warnings. |
| `cloudfield_session_changes` | Primary repository or select an extra from `repos` with `repo`. Check conflicts and page 20 commits by passing `next_commits_offset` as `commits_offset`. Set `include_diff: true` and pass `next_diff_file` as `diff_file` for the next diff page. Ten files per page, 6,000 bytes each, 12,000 total. Check `diff_clipped_files` and `diff_truncated` for missing work. |
| Diff scope | Tracked committed, staged and unstaged changes against the merge base. Untracked files are absent. Check `diff_note` for an empty list and `diff_error` for an unresolved base. |

### History and missing text

Check `cloudfield_session_history` before drawing conclusions from a short
summary. Titles, list reports, reasons, check names and commit subjects
can stop at 200 characters, reviews and comments at 300, other text at
600. A `cut` hint can miss shortened reasons, especially under 120
characters or past 100 timeline events.

| Read | How to continue |
| --- | --- |
| Default | 20 entries, maximum 50. Enhanced conversation segments or Standard terminal plus newest reports on each page. Pass `next_before` unchanged as `before`, even through empty pages and `acp:` cursors for earlier conversations. `truncated_before` means earlier history is gone. |
| `view: "reports"` | Whole summaries and available bodies, newest first. Use for `last_report_cut` or shortened reports. Both views aim for 24,000 characters per page. |
| `view: "messages"` | Session agent's own messages joined from segments, newest page in chronological order. Tools, thoughts and subsession output split messages. Use default view for attachments. Standard needs earlier recorded conversation. |
| `partial` | Scans stop after 2,000 items. Follow older pages for the beginning. `unfinished` can mean writing, cancellation or interruption. `lost` means missing stored text cannot be recovered here. |
| `notice`, `notice_older` | For `notices_after`, pass `notice` as `more` with the same `run_id`. For `notices_older`, pass `notice_older` instead. A switch to terminal can leave later speech unrecorded. |
| `cut` | Stored items can stop at 2,000 characters. Pass `more` with the same `run_id` for up to 24,000 more characters until no cut remains. A cut marked `whole: true` returns the text from the beginning. Exclude the added ellipsis. `of` can be unknown. No continuation for 600-character terminal lines in `cut_lines`. |

### Launch options

A launch starts work on your agent account. Review [the task and
assumptions](assistant.md#what-a-launchs-task-holds), permissions and
repositories first. Use `cloudfield_launch_options` before
`cloudfield_launch_session`. Check `server.version` and `server.ops_contract`
(version 3 restricts launches to your account).

| Input | Check |
| --- | --- |
| `workspace_id` | Select a workspace and inspect `accounts`, readiness, `refused` and modes. Lists can stop at 100. Check `workspaces_total` and `templates_total`. Usage shows provider percentages and reset times. Missing means unknown. |
| `task`, `harness` | Explicit fields override [saved choices](teams.md#saved-launch-choices), then server defaults. Check `saved.invalid`, `unknown` or `saved_error`. For `harness is required: you have no saved agent` name an available agent. `saved_defaults: "ignore"` bypasses saved launch choices. Prompt settings still apply. |
| `mode`, `model` | `tui` Standard, `headless` Background, `acp` Enhanced. Query `models` with an agent name for IDs. Omit model for defaults. Check refused models after startup. |
| `permission`, `children` | Check [root, default or isolated](security.md#permission-tiers) and whether the agent can launch [subsessions](teams.md#subsessions). Use `on` or `off` for children or omit for your setting. |
| `permission_prompts` | Pass `ask` to review eligible tool requests or `allow` with `control` to approve them. [Timed approvals](#questions-and-approvals) can override `ask`. Either choice applies to one launch. Omit the field to use your saved **New session** choice, then your [member setting](local-gateway.md#always-allow). Without `control`, a saved **Always allow** falls back to the member setting. A saved **Ask me** still applies. On v0.14.0, omission uses the member setting. By default, Enhanced allows eligible requests for built-in agents without a server command override. For Claude Code, Codex and Gemini CLI, this stops if the agent refuses or leaves bypass mode. Background over ACP allows eligible requests unless the policy is **Ask me**. Native launch settings stay the same. Standard and non-ACP Background lack this approval layer. |
| `extra_workspace_ids`, `linear_issue_url`, `branch` | Include only needed repositories. Omit the issue to use the first Linear link in the task. An explicit branch gets no prefix. Otherwise the agent names it. |
| `template` | Supply only `workspace_id`, template name, `params`, `template_version` and `idempotency_key` as needed. Inspect required placeholders and `untrusted` tasks/defaults. Pass the listed version to reject changes. The template sets its own choices. A saved prompt choice still applies under the same `control` rules as above. |
| `launch` receipt | Check ID, workspace, agent, mode, model, account, repositories, child setting, tier, origin and link. New receipts report `defaults_applied`, `defaults_skipped` and `defaults_unchecked`. Replays can omit them. For `unknown param` check server compatibility before retrying. |
| `cloudfield_get_session` | Verify actual `model`, `refused_model` and `untrusted.model_error`. Inspect `parent_run_id` and `children` for states, tasks and reports. Check `children_error` for missing results. |

### Progress evidence

Request `cloudfield_get_session` with `evidence: true` to check a progress
claim. Live lookups can update Cloudfield's record and open dashboards.
Check `as_of`, `checked_at` and errors. Cloudfield reports releases
and deployments as unknown.

| Field | What counts |
| --- | --- |
| `pull_requests` | First 20 plus total when longer. Compare `source` (`cloudfield record` or `github`), draft and merge state. Finished sessions can use stored data. Recorded merges stay recorded. `closed_as_merged` is a person's decision. `not_checked_live` flags unconfirmed work. |
| `reviewed` | Match the pull request and head with checks, latest verdict per reviewer and merge state. Recheck if the head moved. `partial` omits approvals when later verdicts could be missing. |
| `report`, `conflicts` | Check outcome and time or `not in the last 100 reports`. Investigate failing or pending checks, change requests despite success and a session marked merged with an unmerged pull request. `Not confirmed:` counts missing checks or failed reads. |

### Changes

Call `cloudfield_changes` without `cursor` for recent events. Follow
`next_cursor` while `more` is true. Filter by `workspace_id`, `run_id`
or `kinds` for status, reports, mail, pull requests and lifecycle events.
Summaries and reasons can stop at 200 characters. Restart without a cursor
if history changed. Use `cloudfield_pr_status` for CI.

### Writes

For timed approvals see [Questions and approvals](#questions-and-approvals).
For stopping or reviewing sessions see [Session and repository changes](#session-and-repository-changes).

To publish a live session's work on GitHub, use the same `run_id` throughout.
For an extra repository, also pass its `repos[].workspace_id` as `repo` on each call.

1. Review the commits with `cloudfield_session_changes`. It returns the
   checked-out `branch` and full commit ID in `head`. The optional diff can
   include uncommitted work. Ask the session to commit any changes you want
   to publish, then review again.
2. Call `cloudfield_publish_session` with that `branch` and `head` as
   `expected_head`. It pushes commits only. Check for `pushed: true`.
3. Call `cloudfield_pr_create` with `title`, `body` and the pushed `head` as
   `expected_head`. Set `draft: true` for a draft. If creation fails, the
   push still stands. Check `cloudfield_pr_status` before trying again.

The push requires permission to steer the session and push to the repository.
It goes to the same branch at the workspace's `origin`, which must have one
push URL. A connector cannot force-push, choose another destination or push
to the session base, workspace base or remote default branch. If the branch
or commit moves, review `cloudfield_session_changes` again.

Use an `idempotency_key` (a unique retry identifier) for each launch,
message or answer. Save it before sending. After a timeout repeat only
the same request with the same key. Check state before retrying any
unkeyed change. A call can finish after the client disconnects.

| Launch result | Recovery |
| --- | --- |
| `starting` | After 30 seconds Cloudfield tries a five-second lookup. Poll `cloudfield_get_session` by ID. If missing, repeat with the key and unchanged arguments. If saved defaults changed, pass the original fields explicitly. |
| `waiting` | No session yet. Inspect `waiting` for the resource limit and expiry. Repeat with the same key to check. Each repeat counts as a write. A cancelled, expired or refused key cannot start a new session. Templates cannot [wait for room](failure-handling.md#a-launch-that-waits-for-room). |
| No key | A restart can duplicate waiting work. In the same process an identical call can retrieve the wait or its first final result. Matching live launches within 60 seconds can reuse a session. Check workspace, agent, task, mode, model, account, tier, children, repositories, branch, issue and prompt settings. Explicit `permission_prompts` or a saved prompt choice prevents reuse of a recent session. An unresolved Enhanced prompt policy can also prevent reuse. Templates reuse only in-flight launches. |
| `publish_refusals` | Check each branch, head, bounds, command, `retry_reason` and `untrusted.publish_errors`. Only you can retry saving those branches to Cloudfield. Use the dashboard or `cloudfield republish <session-id>` on your computer. |
| `untrusted.sandbox_error` | Check the failed start before resuming. For `No space left on device` inspect `disk.bound_bytes` and [disk limits](failure-handling.md#disk-limit-per-session). |
| `untrusted.conversation_error` | Only you can [restore or replace](enhanced-sessions.md#a-conversation-not-restored) an Enhanced conversation. For a stopped Standard agent try `cloudfield_resume_session` on the recorded conversation unless someone else controls it. |

### Message delivery

`cloudfield_message_session` sends immediately when you control the session
or own it with no controller. Otherwise the controller can allow or deny
for about 45 seconds. Check `deliver_after` for automatic delivery.
Use `cloudfield_get_session` with `run_id` and your `idempotency_key`
to check your own message. A different member's key, including a
previously merged account's, does not identify it.

| Result | Next action |
| --- | --- |
| `accepted`, `write: "pending"` | After ten seconds the call can return while delivery continues for up to six minutes. Repeat with the same key to join it. |
| `queued` | Check `deliver_after`. The member in control can approve or deny delivery before then. |
| `sent`, `agent_delivery: "queued"` | Do not resend. For `awaits_conversation`, restore or replace the conversation. For `cause: "sandbox"`, check `cloudfield_get_session`. Wait if the sandbox is starting. Otherwise use `cloudfield_resume_session`. For `agent_not_running`, restart the agent. |
| `sent`, `write: "done"` | Handover at `delivered_at` does not prove the agent read it. Check `agent_delivery` for `queued`, `taken` or `delivered`. For queued work check `behind_turn_since` after ten minutes. Where offered, repeat with the same key and `steer: true` to deliver into this turn once. Check `not_delivered` on failure. |
| `denied` or `cancelled` | Verify the decision before sending again. After protection cancelled it, unprotect deliberately and use a new key. |
| `not_sent` | Check `untrusted.failure`. For `session_protected`, `unsupported_image`, `steer_denied`, `access_revoked`, `control_changed` or `prompt_not_sent` fix the cause then use a new key. Other reasons including `agent_refused`, `agent_disconnected` and `session_unavailable` can leave delivery unknown. |
| `uncertain` or `write: "unknown"` | History records prompts before acceptance. Sending again risks duplication. Do not resend a `delivered` message. Check with the recipient before any new attempt. |
| `none` | A request may still wait at the edge, on approval or in flight. Retry only with the same key. An unstored failure can remain in memory for ten minutes (1,024 deliveries maximum) until restart. |
| `taken` with `kind` | A reply, comment or notice occupies the key. Choose a new one. |
| No key | Save the returned key. Automatic reuse for identical sends lasts through delivery and up to 60 seconds afterward in that process. Refusal, protection cancellation, timeout of that window or restart can make a repeat a new message. Use a new key only to send again intentionally. |

### Questions and approvals

| Tool | Check before deciding |
| --- | --- |
| `cloudfield_answer` | Match `answer_id`. The tool needs write. Agent and teammate questions use that scope. Session `needs-input` needs write, other `blocking` questions need control. Answer pictures, groups and `in_person` yourself on a signed-in device under **Needs you**. Pass the exact `version` after replacement. Omission means version 1. Default session question key is `connector-answer-<question-id>-v<version>`. A keyed teammate retry can retrieve the saved answer. |
| `cloudfield_decide_approval` | Requires control. Read the entire request. Send `allow` or `deny` with the exact `action` up to 600 characters. Cloudfield selects a once-only option. Resolve ambiguous choices or duplicated IDs in the dashboard. |
| `cloudfield_read_request` | For longer requests, read 4,000 characters at a time. Pass the previous `digest` as `after`. Send only the final digest instead of `action`. On digest failure restart from the beginning. |
| `always` | With `allow` this changes [Always allow](local-gateway.md#always-allow) for the session and subsessions, replacing their choices where permitted. Sudo, plans and questions still ask. This never changes your member default or picks the agent's own permanent option. Verify or reverse in session **Details**. |

With `control`, call `cloudfield_allow_for_now` with `{}` to check the
[timer](enhanced-sessions.md#allow-tools-for-a-limited-time), session and
pending request counts, and `revision`. New eligible tools can run even in
sessions set to **Ask me**. Pending requests still need a person.

Show the counts and duration first. Only after explicit confirmation,
send `state: "on"`, `confirm: true`, `hours: 1` or `8` and the current
`revision` as `was`. To stop early, send `state: "off"` with a fresh
`was`. Check `active` and `expires_at`. If `denied` is true, a super
admin has disabled timers on the server.

### Session and repository changes

| Tool | Consequence and check |
| --- | --- |
| `cloudfield_pause_session` | Freezes an awake live session. Standard and Enhanced can still [lose the sandbox](failure-handling.md#idle-release) after 48 idle hours by default. Background keeps memory but can finish after reporting. |
| `cloudfield_resume_session` | Continues work or creates a new sandbox on the branch. Ended Background reopens as Standard. Verify the session state. `cloudfield_session_lifecycle` also accepts `relaunch`, protect/unprotect and archive/restore. |
| `cloudfield_stop_session` | Ends the session and settles subsessions. Cloudfield tries to save work to the branch before removing the sandbox, ignored files and processes. Check `publish_refusals` and [what stays](failure-handling.md#what-stays-after-a-session-ends). `outcome` closes as `merged` or `abandoned`. Omitting it kills, usually as abandoned, and requires `acknowledge: true`. Poll until ended. |
| `cloudfield_mark_reviewed` | `complete` closes a reported success awaiting review. Use `later` or `not-yet` otherwise. Review `untrusted.warnings` before closing or killing. **A first call with `acknowledge: true` can run immediately** without prior warning review. If warnings cannot be read, check the dashboard. |
| `all: true` with `complete` | Closes eligible unwarned sessions of yours. Check `untrusted.warned`. Only after review, pass its exact nonempty identifiers in `run_ids` with `all` and `acknowledge` true. Changed entries return for review. Check closed, `untrusted.not_closed`, `unconfirmed` and `not_attempted` on partial failure. |
| `cloudfield_switch_session_mode` | Discards the live turn. Check the target (`standard` or `enhanced`). A dashboard controller blocks the switch. Repeating the current mode changes nothing. |
| `cloudfield_handoff_session` | Transfers ownership and control. Check the teammate ID or exact unique display name and role. Viewers cannot receive it. |
| `cloudfield_pr_status` | Select an extra repository with `repo`. Verify head, checks, reviews, comments and merge state. After sandbox removal a recorded pull request can lack merge state and comments. Check `comments_unavailable` and `reviews_unavailable`. |
| `cloudfield_pr_create` | Publishes a pull request from the pushed branch and head into the resolved target base. Check both first. An existing open pull request can be returned after a lost reply. |
| `cloudfield_pr_merge` | Changes the base branch. Check failing or pending checks and change requests (counts can be lower bounds). Pass `repository`, `number` and `expected_head_oid` from status (`head_oid`). Defaults to `squash`, alternatives `merge` and `rebase`. Refresh if repository, pull request, base or head changed or head is unavailable. Follow `write: "pending"` with status until merged. |
| `cloudfield_memory_add`, `cloudfield_memory_pin` | Team members can read these notes. Duplicates and repeated `supersedes` can return the existing note. Check ID and `warnings` even on success, including after unpinning. |

### Watches

| Tool | What to verify |
| --- | --- |
| `cloudfield_watch` | Use `run_id` (defaults `needs_you` and `finished`, also `pr_merged` and `ci`) or `pr` as `owner/name#7` or GitHub URL (defaults `ci`, `review` and `merged`, also `closed`). With `pr` include only its opening session's ID. `deployed` is unsupported. |
| Delivery | `relay_to` sends notices into up to four sessions. Check recipients before saving. Use `watch_id` with `[]` for `relay_to` to stop relaying. Expiry defaults to 14 days. Use RFC3339 `expires_at` up to 90 days away. Identical creation can resume a paused watch. Check for `active`. |
| `cloudfield_watches` | Newest 50. By ID check ten recent notices and delivery. `more_notifications_capped` means at least 50. Check **Settings → Watches**. |
| `cloudfield_unwatch` | Deletes the watch and notices. A repeat returns `not_found`. [Watch settings](watches.md#targets-and-conditions). |

### Ask your assistant

`cloudfield_ask_assistant` spends a turn on your Assistant's account in
your existing conversation, as well as client tokens. Your preferences
can affect the answer. Use direct reads for status. Your [approval
settings](assistant.md#approval-rules) can authorize actions within
current scopes. Check the source before approving.

| Input or result | Check |
| --- | --- |
| `prompt` | Save an `idempotency_key` to recover the same turn. Without one, identical prompts from this connector within 60 seconds reuse only queued or running turns. |
| `turn_id` | Poll without a prompt or key until `done` or `failed`. Each wait lasts up to 25 seconds. Polling needs write but consumes no write allowance. Check `queued`, `running`, `waiting_for_approval` and `untrusted.reply`, `pending_cards` or `error`. Other connectors' IDs appear unknown. |
| Data shared | This turn's output only. No transcript or dashboard page details. Cloudfield removes control and format characters, masks exact preference, rule and memory title matches and cuts replies at 4 KiB. Paraphrases can escape masking. |
| `This conversation has read your memory, so the reply is shown only in Cloudfield.` | Read the answer there. Other [content reads](assistant.md#what-it-reads) can block even queued prompts. Check what a new conversation deletes before resetting. |
| Pending card | Review the entire summary, rendered task and parameters including escaped values. Approve only on your signed-in device in Cloudfield. For `Waiting for your approval in Cloudfield` decide there too. Hidden cards include restricted or private reads, rules, preferences, long text (over 2,000 characters), unsafe formatting and missing or unavailable scopes. |
| `cloudfield_decide_assistant_card` | Declines only a displayed card this connector raised. Pass `decision: "decline"`, `card_id` and the exact `card` bytes. For `card text does not match` reread before deciding. |
| Revoked access | Cloudfield rechecks scopes when prompts run and calls execute. Waiting prompts fail. Uncovered actions require cards or fail if no card applies. Connectors cannot save preferences or change approval settings. |

### Only in the dashboard

Use Cloudfield for interactive terminal input, logins, browser and port
controls, file attachments, push subscriptions, interrupting a live turn,
changing its options, deciding queued messages and changing saved
member-wide approval settings. A connector holds no control lease. Share a link or pasted text
only after checking who can read it.

## Attribution

Check **Launched via** in the session header. Messages show the member
and `(<client> connector)`, shortened in text after 79 characters plus
an ellipsis for names over 80. Message lookup returns `connector`.
Only Assistant messages get its badge.

Look-alike letters are possible. Verify the metadata host. Cloudfield
rejects controls, invisible and format characters, direction controls,
Hangul fillers, variation selectors and the reserved names `the Assistant`
and `agent mail` (ignoring case and surrounding spaces). Existing invalid
names fail calls with `connector <id> is refused: client name`.

### Audit history

On your computer run

```sh
cfd audit
```

Check **VIA**, **METHOD**, **TARGET** and **OUTCOME** newest first.
Filter with `cfd audit --connector ID` or continue with
`cfd audit --before SEQ` using the last sequence number.

| Record | Coverage |
| --- | --- |
| Calls | Server logs write method, connector, member, target and result. Durable audit includes connector writes past the rate check, even refused ones, and Assistant writes. `not recorded` can mean interruption after recording intent. Check the target. |
| Security | Connector creation, revocation, refresh token reuse (`connector.reused`) and related account or device removal (`connector.removed`). [Expiry](#sign-in-again) appears in **MCP connectors** for 30 days and leaves no audit entry. Also check member access, identity, roles, removals, merges, devices, Slack links, workspace permissions, joined machines and Always allow changes, including `member.allow_for_now` and `server.allow_for_now`. The server records launches that set `permission_prompts` or use `remember_permission_prompts`, including resets. Direct server operations `cfd-server device review` and `cfd-server host remove` bypass this history. |
| Sensitive data | Audit entries keep member, source, method, workspace, target IDs and outcome or error code. No tokens, messages, join codes, answers or other parameters. Login changes identify the login. Terminal additions and replacements record at completion. Question actions name the question. Sign-in export records after sealing, import before adding logins. |
| Source | `connector` includes client and ID. `assistant` marks Assistant calls. `dashboard` means the hosted dashboard. `cli` includes SSH clients, desktop and `cfd gui`. |
| Visibility | Only you see your personal memory, rule, rule request and setup entries. Otherwise you see yours, super admins see all and workspace admins can see entries for workspaces they own subject to access across all involved repositories. Deleted or inaccessible sessions and notes can hide other members' entries. Absorbed members’ entries keep their IDs. Only super admins see their nonpersonal entries. |
| Retention | Newest 10,000 calls and 10,000 security events separately per member. `audit.list` pages up to 200 and supports `method`, `security` and `mine` filters. |

## Revoke a connector

Revocation blocks the next request and refresh, even in an open client.
It leaves earlier results, audit entries, changes and launched sessions
intact. Removing the client entry alone leaves server access active.

Revoking a connector leaves automatic approvals in place. If it had
`control`, check **Status** and use **Turn off now** to stop an unwanted
timer. Review **Details → Permission prompts** in each affected session.

1. Open **Settings → Connections → MCP connectors**. Match the address
   and client. Select **Revoke** and confirm. Check that the entry
   disappears and the next request needs authentication.
2. Remove the client entry. Check its connector list. To restore access
   add Cloudfield again.

| Authorization | What cuts it off |
| --- | --- |
| All | Revocation, member removal, 30 days without refreshing, switching edges or loss of the authorized address. You may revoke yours. A super admin can revoke any with `cfd mcp revoke ID` on their computer. Other IDs appear unknown. |
| Code from a device | Revoking that device also ends access. |
| Code over a tailnet | No device. Access can outlive the ability to sign in. Find the ID in the audit and revoke explicitly or remove the member. |
| Edge GitHub sign-in | No device. Unlinking or deleting the authorizing identity cuts access. This login cannot mint connector pairing, Slack link or claim codes. |

## Sign in again

Open **Settings → Connections → MCP connectors**. If a connector says
**Signed out**, select **Sign in again**. Follow the steps for the app
shown in Settings. Start sign-in from that app. If the address changed, [add the connector
at the new address](#adding-a-connector-again-at-a-new-address).
If the page asks for a code, get one in Settings or run `cfd mcp`.

Ask the client “What needs me in Cloudfield?” to check the connection.
**Dismiss** removes the notice and leaves new connections alone.
The row disappears after 30 days.

Each successful refresh moves the sign-in deadline 30 days ahead. With
seven days left, Settings shows the deadline. Use the client before then
so it can refresh its sign-in. Check that the warning clears.
Each connection has its own deadline. If you connected the app again,
check **last used** and choose **Revoke** on the old connection.

Cloudfield also sends the warning and a sign-out notice to your enabled
push devices and linked Slack account. It waits for quiet hours to end
and for the dashboard to be idle. A pending sign-out notice does not
keep the [server awake](server-sleep.md). If it sleeps, delivery waits
until it wakes. Notices expire after 30 days.

Sign-out notices cover inactivity,
an administrator revoking your connector and reuse of an old refresh
token after the one-minute grace period. Revoking your own connector
does not send a notice.

## Troubleshooting

| Error or symptom | Recovery |
| --- | --- |
| The app asks you to [sign in again](#sign-in-again) | Start the connection from that app. |
| `connector.code: this server has no edge` or `this server is not connected to its edge` | Have an admin [enable the edge](edge.md#turning-it-on) and check `sudo cfd-server edge status` on the server. |
| `connector.revoke: no connector` | Check the ID, ownership and whether already revoked. |
| `needs the control scope` or `needs the write scope` | Review the named scope before [changing permissions](#change-permissions). For `no connector can` use Cloudfield directly. |
| `That code is wrong, expired or already used.` | Get one new code. After ten wrong codes per address (IPv6 /64) or 300 server-wide in a minute, wait a minute after guesses stop. |
| `This server does not accept MCP client metadata from` | Check HTTPS and [supported hosts](#client-compatibility). |
| `None of your servers can take this connection.` | Read **Not available**. Check connectivity and pending invitations. For a missing server, check the linked account, [link it](teams.md#link-or-merge-sign-ins) or use a server-specific URL with a code. |
| `is not a member of` | Sign in with the linked account, ask an admin for an invitation or use the server’s own URL with a code. |
| `already opened in another browser`, expired or reused sign-in | Restart from the client in one browser. After server restart allow 30 seconds before retrying. |
| `The edge put its sign-in in the URL` | Ask the operator to update the edge. Until then, use [the server's own URL with a fresh code](#the-universal-url). |
| `used its 30 write calls` | Wait until the stated time. Each connector regains one call per two seconds up to 30. |
| `503 this server already has 8 MCP connector requests in progress through the edge` | Wait for `Retry-After`. Up to 16 requests wait 15 seconds. Check [edge monitoring](edge.md#monitoring). |
| `503 server is not connected to the edge` | Check edge status. After disconnect the edge can hold 16 requests for 30 seconds awaiting return. Silent loss can take 60 seconds to detect. Check writes before reconnecting. |
| `ended early: this server runs at most 4 connector calls longer than 5s at once` | Reduce parallel calls. Check launch keys, turn IDs and accepted messages first. Tools normally time out after 40 seconds plus response time. Retry reads. Check writes before repeating. For `was not answered in 8s` retry missing pull request, subsession or evidence results. |

## Connector terms and privacy

Aether Cloud Inc. operates the hosted edge. Review the
[connector terms and disclosures](https://cloudfield.ai/connectors-policy),
[Terms](https://cloudfield.ai/terms), [Privacy Policy](https://cloudfield.ai/privacy)
and [Acceptable Use Policy](https://cloudfield.ai/acceptable-use).
Check [responsibility for sandbox losses](https://cloudfield.ai/terms#infrastructure)
and [connector privacy](https://cloudfield.ai/connectors-policy#privacy).
Hosted service contact is <team@cloudfield.ai>. For other edges check
the operator's policies too. Keep secrets, passwords, payment card data,
government IDs, protected health information and children's data out of
inputs and results. Paste pairing codes only on the consent page.

## Security model

| Boundary | What to check |
| --- | --- |
| HTTPS | Terminates at the edge. It processes calls, results and authorization tokens in memory. A compromised relay could use a live token as you. Check [token permissions](security.md#remote-mcp-connectors). |
| Edge sign-in | Sign-in uses a signed form post bound to the first browser, single-use within five minutes. Keep sign-in and consent in that browser. |
| Client | HTTPS redirects must return to the client host. Only `https://claude.ai/oauth/claude-code-client-metadata` allows HTTP callbacks on localhost or 127.0.0.1 at a selected port. A local listener still needs the PKCE verifier to redeem a code. |
| Tokens | OAuth codes last 60 seconds. Access tokens last an hour. Refresh tokens rotate on use. Within 60 seconds, reuse fails with `invalid_grant`. Use the replacement. Reuse a minute or more later before expiry revokes the connector. [Sign in again](#sign-in-again) to restore access. |
