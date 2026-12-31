# Workspace rules and session context
As a workspace admin, publish a rule and check which instructions an agent receives.

A **workspace** groups a repository and its tasks. A **session** is an
agent working on a task. Knowledge applies rules to selected sessions.
All workspace members, including viewers, can read every rule, even one
that applies only to your sessions. Keep credentials and personal
information out.

## Turn it on

Knowledge starts off in each workspace. Use a server running v0.11.0
or later. **Do not send this request to v0.10.0, even to turn it off.**
If you already did, check who can message sessions.

Find the ID in the [CLI listing](teams.md#check-your-workspace).
Follow the [local gateway sign-in steps](local-gateway.md#running-it)
for the address and authentication. Keep sign-in details private.

Use the [dashboard API](local-gateway.md#post-apiv1method).
Post JSON to `/api/v1/workspace.settings` with
`Content-Type: application/json` and `{"workspace_id":"<id>","knowledge":true}`.
Use the actual ID. To turn it off, set `knowledge` to `false`.
Always include `knowledge` with the ID to preserve session messaging permissions.

If the server has both `assistant-access` and `assistant-actions` enabled,
you can ask the Assistant instead. Check the target and setting on the
[approval card](assistant-actions.md#workspaces) before approving it.

Reopen **Memory**. Check that **Knowledge** appears when enabled.

## The Knowledge view

1. Select **Knowledge**. Verify the workspace in the toolbar.
2. Choose **Write rule**. Enter the instruction and check **Applies to**.
   Use **Whole workspace** for a project-wide rule. Check the expiry if
   you make it a temporary directive.
3. Submit the rule. Look for `Wrote` and the item ID. Check the active
   text and scope before launching a session.

| Scope or result | Who can decide |
| --- | --- |
| Workspace, repository or paths | Workspace owner or super admin. |
| Member or single session | Workspace admins, plus collaborators for their own member scope or sessions they own. |
| **Propose rule** | Collaborators can propose. `Proposed` means approval is pending. Review the version and scope before **Approve** or **Reject**. Use **Withdraw** for your own proposal. History remains. |

Isolated sessions cannot write or propose rules. The same restriction
applies to [carried sessions](security.md#carried-sessions), including
fallback runs that still count as carried.

## The context pack

A **context pack** collects instructions and references for one session.
It replaces the [team memory brief](memory.md#what-sessions-see-automatically)
and references pinned notes by title.

### How a session gets it

Cloudfield prepares the pack at launch and reopen. Depending on the
[agent](harnesses.md#agent-instructions-and-the-team-memory-brief), it
arrives through instructions, a file or the task. Enhanced sessions use the
[route shown in the timeline](enhanced-sessions.md#instructions-and-the-session-log).

### The Context section

Open the session's **Details → Context**. Check again after rule changes.

| Field | Check |
| --- | --- |
| **Version** | Pack identity and build time. |
| **Given** | Delivery or withdrawal. Delivery alone can't prove the agent followed a rule. |
| **Route** | How it arrived. Choose **Show the pack text** when available. Access restrictions or handoff can hide text. |

On your computer, `cloudfield knowledge context --session <session-id>`
previews today's selection. Use **Given** for actual delivery.
After a server restart, Cloudfield counts a pack as given with an
in-flight prompt only if the agent’s keeper recorded that delivery with
the prompt. A message queued behind it has not delivered its pack.

## Session outcomes

With Knowledge on, success and failure reports can create Knowledge
outcomes instead of new [outcome notes](memory.md#what-is-captured-automatically).

### What removing a note reaches

Removal keeps the note out of future packs. Disabling Knowledge or
purging a pending pack can withdraw delivery. Previously delivered text
can stay in conversations. See [privacy](privacy.md#team-memory).

## When a command or dashboard request fails

| Error | Recovery on your computer |
| --- | --- |
| `knowledge is not switched on in this workspace` | Check the workspace and ask its admin to enable Knowledge. |
| `changed since you opened it` or `changed since you reviewed it` | Run `cloudfield knowledge show --workspace web <id>`. Review the new text and scope. |
| `--version names the version` | Use the reviewed number before the ID in `cloudfield knowledge activate --workspace web --version <n> <id>`. For edits use `cloudfield knowledge edit --workspace web --version <n> <id> "<full text>"`. The API uses `expected_version` for edits. |
| `permission denied` | Ask an admin to edit or withdraw an active rule. With write access, you can propose a new rule for review. |
| `method not found` | Check `cloudfield knowledge help`. The view uses `knowledge.list`, `show`, `write`, `propose`, `activate`, `supersede` and `invalidate` under that prefix. Context uses `knowledge.delivery`. |
