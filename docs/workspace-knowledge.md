# Workspace rules and session context

**Developer nightly only.** This guide is for developers iterating quickly
on Cloudfield with Knowledge enabled for a workspace. On the default
v0.10.0 release, use [team memory](memory.md) to share decisions.

## The Knowledge page

Choose **Knowledge** and check the workspace at the top of the page.
If the page is missing, check with your workspace admin. The feature is
off by default.

Open **Rules** to see the instructions that apply to sessions. Check
each rule's text, scope and expiry. A rule can apply to the whole
workspace or just to particular tasks, files or members.

- Choose **Write rule** or **Propose rule**, depending on your access.
  For example, a team might ask agents to run the dashboard tests
  whenever they change a dashboard component.
- A proposal needs approval before it applies. A workspace admin can
  review the version shown and choose **Approve** or **Reject**.
- To see what a particular agent received, open that session's
  [Context section](#the-context-section).

## The context pack

A context pack is the set of instructions and notes Cloudfield prepares
for a session. It replaces the list of pinned memory notes. A rule's
scope controls where it applies. Other members with workspace access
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
