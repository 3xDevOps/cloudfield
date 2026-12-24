# Cloudfield documentation

[Start here](../user-docs/README.md) to set up a server or join your team.

Cloudfield is a multiplayer development environment where fast-moving teams
of engineers and their coding agents work together. You can watch and steer
sessions. Agents can message each other when their tasks overlap.

## Reading order

- **I have an invitation.** [Join your team's server](teams.md#join-the-server)
  and check that you can see the repository you need.
- **I run the server.** Follow the [quickstart](../user-docs/quickstart.md) from installation
  to a reviewed change. See [Install](install.md) for platform requirements,
  upgrades and removal.
- **I want an agent to guide setup.** Use the [setup prompt](agents.md).
  You complete sign-ins and approvals.
- **Something went wrong.** Start with [Troubleshooting](failure-handling.md).
  See [Support](failure-handling.md#support) for questions, bugs and
  private diagnostics. [Report security issues privately](security.md#report-a-vulnerability).

The default version is updated regularly. Check your installed versions
with `cloudfield status` on your computer. When a reference uses
`cfd` or `cfd-server`, type `cloudfield` or `cloudfield-server` on v0.10.0.
Use the [v0.10.0 reference](https://github.com/3xDevOps/cloudfield/tree/v0.10.0/docs)
for commands specific to that release. Nightly builds are for developers
iterating quickly. Some reference sections describe those newer builds.

## Run and review a task

1. [Choose an agent and sign in](harnesses.md). Decide whether to use
   [Enhanced mode](enhanced-sessions.md) for chat and tool calls or
   the agent's own [terminal](terminal.md).
2. [Launch a session](quickstart.md#6-launch-a-session). A session is
   one agent working on one task in its own sandbox and Git checkout.
3. Open the session on the **Board**. **Needs you** shows work waiting
   for your input, and the [status pill](quickstart.md#the-status-pill)
   lets you answer it from any page. Read the agent's question in **Chat** or **Terminal**.
   You can [dictate a reply](dictation.md) or [set a watch](watches.md)
   to hear when the session needs you.
4. Inspect the diff in **Changes**. Open **Files** to read the checkout.
   In **Browser**, open the address your app printed. Here `localhost`
   reaches the session's app on the server. Each opens as a panel beside
   the chat; open several at once, drag a panel by its header to place
   it, or pick an arrangement from **Layout**.
5. [Review and publish](quickstart.md#8-review-and-publish-the-result).
   Confirm what you want to keep before closing the session. The
   [Review](failure-handling.md#the-review-page) tab lists every finished
   session that waits for your decision.

For keyboard shortcuts, open **Keyboard shortcuts** from the sidebar menu.
Press **Ctrl+K** (**Cmd+K** on macOS) to search for a command.

## Work together

- [Invite people and choose roles](teams.md). A workspace groups a
  repository, its base branch and the sessions started from it.
- [Coordinate agents](coordination.md), see [which files overlap](teams.md#conflict-radar) and
  [share decisions in team memory](memory.md).
- **Developer nightly** - [Check which workspace rules reached a session](knowledge.md).
- [Ask the assistant](assistant.md) about your work. It has its own sandbox
  and sign-in, and can [look at your sessions' needs while you are
  away](assistant.md#while-you-are-away). With `-assistant-actions` on, see
  [what the Assistant does on a card](assistant-actions.md).
- **Developer nightly** - [Give the assistant a memory and your own rules](assistant-memory.md).
- [Link a Linear issue](linear.md), [answer from Slack](slack.md) or
  [connect ChatGPT or Claude](connectors.md).
- [Check usage](insights.md), [see who bills for agent use](insights.md#pricing-and-limits)
  or [manage a workspace budget](teams.md#budgets).

## Operate or evaluate a server

- [Install tools and save an environment](environments.md).
  Check [what persists in a member's home](environment-home.md).
- [Choose a network route](networking.md), [configure the edge relay](edge.md)
  or [move off a retiring address](edge-retire.md).
- [Give sessions less of a member's home, memory and GitHub login](scoped-sessions.md)
  on a machine people share.
- [Review isolation and permissions](security.md), [read the privacy policy](privacy.md)
  and [check open source notices](notices.md).
- **Developer nightly builds for rapid iteration** - [Register another machine](machines.md).
  This requires a newer build than v0.10.0.
- **Developer nightly builds for rapid iteration** - [Stop an idle server and start it again on a connection](server-sleep.md).
  This requires a newer build than v0.10.0.

## Extend Cloudfield

- [Register a custom agent](harnesses.md#custom-and-unlisted-agents) and
  [connect it to the session inbox](harness-integration.md).
- [Use the MCP bridge](mcp-bridge.md) to give agents access to coordination
  and memory tools.
- [Dashboard gateways](local-gateway.md) describes port forwarding and the
  API used by dashboard clients.

## Concepts

- **Server** - The Linux machine that runs your agents and stores workspaces.
  The client on your computer or phone connects to it.
- **Member** - A person admitted to a server. A role controls what they can
  do. A grant gives them access to a workspace.
- **Edge** - A relay for GitHub sign-in and remote connections. A tailnet
  is a private network that uses Tailscale.
- **Environment** - Your personal sandbox for installing tools and signing
  in to coding agents. A session starts from an environment image.
- **Home** - Your persistent server directory for configuration and logins.
- **Agent** - The coding CLI doing the work. A harness is how Cloudfield
  launches it. An adapter turns its output into dashboard events.
- **Subsession** - A session an agent starts for a part of its task. Its
  result goes back to the parent session.
- **Base branch** - The starting point for new work. A session has a
  branch of its own. Publishing sends its commits to the configured
  repository so you can review them.
