# Workspace rules and session context

Knowledge keeps a workspace's rules and shows what each session received.
It is off by default. [Turn it on](#turn-it-on) in each workspace that wants
it, or use [team memory](memory.md) to share decisions.

## Turn it on

A workspace admin turns Knowledge on, one workspace at a time. The workspace
settings and the CLI have no switch for it. Use one of these:

- **The Assistant.** With the server option `assistant-actions` on, ask the
  Assistant to turn Knowledge on in the workspace and approve
  [its card](assistant-actions.md#workspaces).
- **The [authenticated dashboard API](local-gateway.md#post-apiv1method).**
  Send `POST /api/v1/workspace.settings` with `Content-Type: application/json`
  and the body `{"workspace_id":"<id>","knowledge":true}`. Replace
  `<id>` with the workspace ID.

Then reopen **Memory**. The same call with `false` turns it off.

**Never send this setting, even `false`, to a v0.10.0 server.** It ignores
`knowledge` and resets who may message the workspace's sessions.

## The Knowledge view

Open **Memory**, choose the **Knowledge** view and check the workspace at
the start of the toolbar. If you cannot see the view, Knowledge is
[off](#turn-it-on) in that workspace.

The view lists the instructions that apply to sessions. Check
each rule's text and scope. A directive is temporary, so check its
expiry too. Under **Applies to**, choose the whole workspace, one
repository, paths, your own sessions or a single session.

- Choose **Write rule** or **Propose rule**, depending on your access.
  For example, a team might ask agents to run the dashboard tests
  whenever they change a dashboard component.
- A proposal needs approval before it applies. Workspace admins can
  decide on any scope. Collaborators can also decide on rules for
  their own sessions. Review the text and version before choosing
  **Approve** or **Reject**. Use **Withdraw** for your own proposal.
- To see what a particular agent received, open that session's
  [Context section](#the-context-section).

## When a command or dashboard request fails

- **`knowledge is not switched on in this workspace` (-32002).**
  Ask a workspace admin to [turn it on](#turn-it-on), or use
  [team memory](memory.md).
- **`changed since you opened it`.** Your edit was based on an older
  version. Read the latest text with
  `cloudfield knowledge show --workspace <workspace> <id>`.
  Reapply your changes to that text and choose **Save** in the dashboard.
  From the CLI, use
  `cloudfield knowledge edit --workspace <workspace> --version <n> <id> "<text>"`.
  Use the version number you just read for `<n>` and the full revised
  rule for `<text>`.
- **`changed since you reviewed it`.** The proposal changed before
  approval. Run `cloudfield knowledge show --workspace <workspace> <id>`.
  Review its new text and scope. If you still want to approve it, use
  `cloudfield knowledge activate --workspace <workspace> --version <n> <id>`
  with the version number you reviewed.
- **`--version names the version` or `an edit names the version it replaces`.**
  Pass `--version <n>` before the ID for `activate` or `edit`. An edit
  through `knowledge.write` takes `expected_version`.
- **`permission denied`.** Ask a workspace admin to review a shared
  rule. If you can propose a change, choose **Propose rule**. Withdrawing
  a rule keeps its [version history](privacy.md#team-memory).
- **`method not found`.** The dashboard's Knowledge view uses
  `knowledge.list`, `knowledge.show`, `knowledge.write`,
  `knowledge.propose`, `knowledge.activate`, `knowledge.supersede` and
  `knowledge.invalidate`. The session's Context section uses
  `knowledge.delivery`. For other operations, check
  `cloudfield knowledge help`.

## The context pack

A context pack is the set of instructions and notes Cloudfield prepares
for a session. It replaces the team memory brief. Pinned notes still
appear by title as references. A rule's scope controls where it applies.
Other members with workspace access
can still read it. Keep credentials and personal information out of rules.

### How a session gets it

Cloudfield prepares the pack when a session starts or reopens. The route
depends on the [agent](harnesses.md#agent-instructions-and-the-team-memory-brief).
It may arrive as instructions, in a file or with the task. Enhanced
sessions use the [route shown in the timeline](enhanced-sessions.md#instructions-and-the-session-log). If the
switch turns off or a purge removes the pack before delivery, check
**Given** for a withdrawal. Previously delivered text can remain in
the agent's conversation.

`cloudfield knowledge context --session <session-id>` previews what
the session would get now. To check what it received, use **Context**.
If you change a rule during a session, check what reached the agent
before relying on the change.

### The Context section

Open the session's **Details** panel and find **Context**.

- **Version** identifies the pack and when it was built.
- **Given** tells you whether Cloudfield delivered it. Delivery alone
  cannot tell you whether the agent followed the rule.
- **Route** shows how Cloudfield sent it. Use **Show the pack text**
  when available to inspect the contents.

## Session outcomes

A success or failure report can leave a summary of what happened and
what to do next. With Knowledge enabled, the outcome is stored as a
Knowledge item. It won't appear as a new note in the team memory list.

### What removing a note reaches

Removing a note prevents it from being included in future packs. It
cannot undo what an agent has already read. Check
[team memory and privacy](privacy.md#team-memory) before sharing a note.
