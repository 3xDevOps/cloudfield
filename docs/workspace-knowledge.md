# Workspace rules and session context

**Developer nightly only.** This guide is for developers iterating quickly
on Cloudfield with Knowledge enabled for a workspace. On the default
v0.10.0 release, use [team memory](memory.md) to share decisions.

## The Knowledge page

Choose **Knowledge** and check the workspace at the top of the page.
Knowledge is off by default. There is no dashboard or CLI switch.
If you cannot see the page, use [team memory](memory.md) instead.

Open **Rules** to see the instructions that apply to sessions. Check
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

## The context pack

A context pack is the set of instructions and notes Cloudfield prepares
for a session. It replaces the team memory brief. Pinned notes still
appear by title as references. A rule's scope controls where it applies.
Other members with workspace access
can still read it. Keep credentials and personal information out of rules.

### How a session gets it

Cloudfield prepares the pack when a session starts or reopens. The route
depends on the agent. Some agents receive it with the first message.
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
