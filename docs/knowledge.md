# Workspace rules and session context

**Developer nightly only.** This guide is for developers iterating quickly
on Cloudfield with Knowledge enabled for a workspace. On v0.10.0,
use [team memory](memory.md) to share decisions.

## The Knowledge view

Open **Memory**, choose the **Knowledge** view and check the workspace at
the start of the toolbar. Knowledge is off by default. There is no dashboard
or CLI switch. If you cannot see the view, use [team memory](memory.md)
instead.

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
  On v0.10.0, use team memory. To preserve the workspace's messaging
  settings, **never send a Knowledge setting to an older server**, even
  `false`. Ask a workspace admin to confirm the server is a developer
  nightly that supports Knowledge. Only then can the admin enable it
  through the [authenticated dashboard API](local-gateway.md#post-apiv1method).
  Send `POST /api/v1/workspace.settings` with `Content-Type: application/json`
  and the body `{"workspace_id":"<id>","knowledge":true}`. Replace
  `<id>` with the workspace ID. Reopen **Knowledge** in that workspace.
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
  `cloudfield knowledge help` on the nightly client.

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
sessions can receive it in the system prompt or first message. If the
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
