# Cloudfield documentation

Run a coding agent on your own server or join your team’s server.
Start a session, review its changes and open a pull request.

## Get started

- [Install Cloudfield and start your first session](quickstart.md).
- [Join your team](../user-docs/join.md) with an invitation.
- [Connect another device](../user-docs/install.md).
- Ask your coding agent to [install Cloudfield](onboarding/install.md),
  [finish setup](onboarding/onboard.md) or [copy selected settings](onboarding/agent-settings.md).
- [Install Cloudfield](install.md).
- [Uninstall Cloudfield](uninstall.md).

## Run and review a task

A **session** gives one agent a task, a sandbox and a Git branch.

1. [Set up an agent](harnesses.md). Choose [Enhanced](enhanced-sessions.md)
   to chat in the dashboard or [Standard](terminal.md) to use the terminal.
2. [Start a session](../user-docs/sessions.md). Open it from **Home** to
   check progress. You can [dictate a reply](dictation.md) or
   [get notified](watches.md) when the agent needs you.
3. [Review the changes and open a pull request](../user-docs/review.md).

## Get help

[Find the error](failure-handling.md) or [get support](failure-handling.md#support).
[Report security issues privately](security.md#report-a-vulnerability).

## Work together

- [Invite people and choose roles](teams.md). A workspace groups a
  repository, its base branch and the sessions started from it.
- [Coordinate agents](coordination.md), see [which files overlap](teams.md#conflict-radar) and
  [share decisions in team memory](memory.md).
- [Check which workspace rules reached a session](knowledge.md).
- [Ask the assistant](assistant.md) about your work. It has its own sandbox
  and sign-in, and can [look at your sessions' needs while you are
  away](assistant.md#while-you-are-away). With `-assistant-actions` on, see
  [what the Assistant does on a card](assistant-actions.md).
- [Give the assistant a memory and your own rules](assistant-memory.md).
- [Start an agent from Sentry, Datadog or another tool](web-requests.md) when
  it reports a problem.
- [Link a Linear issue](linear.md), [answer from Slack](slack.md) or
  [connect a supported MCP client](connectors.md#client-compatibility).
- [See what a connector can do and give helper agents access](connector-coverage.md).
- [Check usage](insights.md), [see who bills for agent use](insights.md#pricing-and-limits)
  or [manage a workspace budget](teams.md#budgets).

## Operate or evaluate a server

- [Install a client](client-install.md), [configure the server](server-admin.md)
  or [back up or restore Cloudfield](server-recovery.md).
- [Install tools and save an environment](environments.md).
  Check [what persists in a member's home](environment-home.md).
- [Choose a network route](networking.md), [configure the edge relay](edge.md)
  or [revoke a lost device](edge-retire.md).
- [Give sessions less of a member's home, memory and GitHub login](scoped-sessions.md)
  on a machine people share.
- [Check import previews and limits](import-reference.md).
- [Review isolation and permissions](security.md), [see what is stored and sent](privacy.md)
  and [check open source notices](notices.md).
- Add a machine from the [dashboard](add-machine.md) or the
  [command line](machines.md), or [work with a coding agent](onboarding/add-machine.md).
- [Stop an idle server and start it again on a connection](server-sleep.md).

## Extend Cloudfield

- [Register a custom agent](harnesses.md#custom-and-unlisted-agents) and
  [connect it to the session inbox](harness-integration.md).
- [Check command-line steps for coding agents](agents.md).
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
