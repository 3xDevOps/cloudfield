# Cloudfield documentation

These guides cover installing, using and extending Cloudfield, a self-hosted
server that runs coding agents for you and your team. If you are new, start with
the [quickstart](quickstart.md).

## Concepts

| Term | Meaning | Guide |
| --- | --- | --- |
| Server | `cloudfield-server`, the Linux program that runs agents in Docker containers or virtual machines and stores your workspaces. The guides type it as `cfd-server`; where that is not found, `cloudfield-server` is the same command. Clients reach it over SSH: through an edge, or directly on port `2222` by default, such as over a tailnet. | [install.md](install.md) |
| Client | What you use to reach a server: the `cloudfield` CLI (Linux, macOS, Windows), the desktop app, or the Android app. | [install.md](install.md) |
| Dashboard | The web app for sessions, agents, files and settings. The desktop app, `cfd gui` and the Android app show it, and the server can host it on a tailnet. | [networking.md](networking.md#the-dashboard) |
| Tailnet | A private network made with Tailscale. On a tailnet, members who signed in with GitHub reach the server directly; the dashboard it hosts serves only members who joined by Tailscale login before GitHub sign-in. A Tailscale login admits nobody new. | [networking.md](networking.md) |
| Edge | A relay with GitHub sign-in that servers and clients both dial out to, so neither needs an open port. The project runs one at `https://edge.cloudfield.ai`, and you can run your own. | [edge.md](edge.md) |
| Claim link | The link `cfd-server setup` prints. Whoever uses it first, in the desktop app or with `cfd link --claim`, becomes the server's super admin. | [quickstart.md](quickstart.md#2-start-the-server) |
| Member | A person on a server: a GitHub account, which joins by an invitation or the claim code. A member from a release that let Tailscale logins join may still sign in by one. Each member has a role: viewer, collaborator (the default), admin or super admin. | [teams.md](teams.md#roles) |
| Device | One client install signed in with GitHub (`cfd login`). Its key reaches the server through the edge, or at the server's own address, until the device is revoked. | [teams.md](teams.md#devices) |
| Super admin | A member with the super admin role: admin in every workspace, and the only one who manages members, roles and the server itself. Whoever claims a fresh server with its claim link becomes one. | [teams.md](teams.md#roles) |
| Admin | A member who administers the workspaces they own and uses the ones they are granted. | [teams.md](teams.md#roles) |
| Workspace owner | The admin or super admin who owns a workspace. A workspace has exactly one, the member who created it until a super admin changes it. | [teams.md](teams.md#workspace-access) |
| Grant | Lets one member into one workspace. Without a grant, a collaborator or viewer cannot see the workspace at all. | [teams.md](teams.md#workspace-access) |
| Workspace | One repository and its base branch (the branch new sessions start from), plus the sessions, notes and history that belong to it. Members reach only the workspaces they own or were granted. | [teams.md](teams.md) |
| Source mirror | A workspace imported from GitHub or another Git host follows that repository: the server's mirror fetches it read-only and moves the base branch forward. A workspace without one is local-only, and collaborators push its base branch. | [teams.md](teams.md#source-mirror) |
| Publish destination | The repository sessions push their branches to, shown as **Publish changes to**: the source repository, a fork, or none. | [teams.md](teams.md#workspaces) |
| Sandbox | What a session or environment runs in on the server: a Docker container, or a Cloud Hypervisor virtual machine when the server runs with `session-runtime vm`. | [install.md](install.md#hosts-for-vm-sessions) |
| Session | One agent working on one task in its own sandbox, with its own checkout of the workspace and optionally of other workspaces ([extra repos](quickstart.md#working-across-repos)). A session's end commits its work to its branch and removes its sandbox; **Resume** brings it back in a new sandbox on that branch. | [quickstart.md](quickstart.md) |
| Session branch | Each session commits to its own branch in the workspace's repository on the server, `cloudfield/<name>` under the default [branch prefix](coordination.md#name-the-session-branch), which its agent names after reading its first prompt. The session's **Changes** view shows its diff and has **Publish…**. | [quickstart.md](quickstart.md#8-review-and-publish-the-result) |
| Board | The dashboard page that groups sessions into **Needs you**, **Working** and **Finished**. | [quickstart.md](quickstart.md#7-watch-it) |
| Environment | Your own sandbox on the server, opened from **Environment** in the dashboard or with `cfd terminal`. Your sessions start from its image: agents you install reach them at once, other tools only after **Save environment**. | [environments.md](environments.md) |
| Home | Your persistent directory on the server, mounted as `$HOME` in your environment and in every session you launch. Installed agents (`~/.local/bin`), their logins and their configuration live there. | [environment-home.md](environment-home.md) |
| Standard image | The container image an environment starts from until its member saves their own, `ghcr.io/3xdevops/cloudfield-standard`, or `aether-standard` for releases before it. | [environments.md](environments.md) |
| Agent | A coding CLI a session starts: Claude Code, Codex, OpenCode, pi, oh-my-pi (`omp`), GitHub Copilot CLI, Gemini CLI, Cursor CLI, Antigravity CLI, or one you add. Cloudfield's code calls these harnesses. | [harnesses.md](harnesses.md) |
| Permission tier | What a session's agent may change outside its checkout. Root access runs sudo without asking, Default asks you before each sudo, and Isolated works on a throwaway copy of your home with only the agents' own hosts reachable. In every tier the agent itself runs unprivileged. | [security.md](security.md#permission-tiers) |
| Standard, Enhanced and Background mode | How a session shows its agent. Standard is the agent's own terminal, Enhanced shows its messages, tool calls and approvals as dashboard controls, and Background runs the task once with no interaction. | [enhanced-sessions.md](enhanced-sessions.md) |
| Subsession | A session an agent starts for part of its task, one level deep. It appears under its parent in the dashboard and reports back to it. | [teams.md](teams.md#subsessions) |
| Team memory | Short notes per workspace that any agent's sessions search and add to. Collaborators and admins pin the notes every new session starts with. | [memory.md](memory.md) |
| Watch | A subscription you keep on a session. The server tells you, in the dashboard and on your Web Push devices, when it needs you or finishes, even with the dashboard closed. | [watches.md](watches.md) |
| Assistant | A chat panel in the dashboard that answers questions and acts for you, such as launching a session. It is your own Claude Code or Codex, running in Enhanced mode in your environment. | [assistant.md](assistant.md) |

```mermaid
flowchart LR
    client["Your computer or phone:<br>CLI, desktop or Android app"] -->|"SSH: direct,<br>tailnet or edge"| server
    git["GitHub or another<br>Git host"] -->|"source mirror"| ws
    subgraph server["Cloudfield server"]
        ws["Workspace repository:<br>base and session branches"]
        env["Your environment:<br>image and home"]
        run["Session container:<br>agent and checkout"]
    end
    ws -->|"checkout on a new branch"| run
    run -->|"session branch"| ws
    env -->|"same image and home"| run
    run -->|"push to the publish destination,<br>open a pull request"| git
```

## Reading order

1. [Quickstart](quickstart.md): install, sign in with GitHub, claim your
   server, add a repository and finish your first session.
2. [Coding agents](agents.md): a prompt that lets Claude Code, Codex or
   another coding agent set Cloudfield up and drive it from the CLI.

Daily use:

3. [Agents](harnesses.md): which agent CLIs work, how to sign in to each, and
   what does not work.
4. [Environments](environments.md): install tools, save your image, or reset
   it. [Environment home](environment-home.md) covers what persists in your
   home and how to upload agent configuration.
5. [Terminals](terminal.md): your environment shell, a session's terminal and extra
   shells, and SSH or an editor into a session.
6. [Enhanced sessions](enhanced-sessions.md): when you run agents in Enhanced mode and
   want to know about permissions, restarts and the session log.
7. [Teams](teams.md): when you invite people, change roles, share agent
   accounts, set budgets or launch subsessions.
8. [Networking](networking.md) and [edge](edge.md): how a signed-in device
   reaches the server (through the edge, a tailnet or a direct address), and
   running your own edge.
9. [Assistant](assistant.md): when you want to ask Cloudfield for things in
   plain language.
10. [Team memory](memory.md): when sessions should share what they learn.
11. [Connectors](connectors.md): when you want to run agents from ChatGPT or
    Claude, including their phone apps.
12. [Slack](slack.md): when you want to hear about sessions, and answer them,
    in Slack, including on Android.
13. [Linear](linear.md): when you want to link sessions to Linear issues and
    keep your Linear API key on the server.
14. [Insights](insights.md): when you want statistics on sessions, time, cost and
    pull requests.
15. [Watches](watches.md): when you want to be told that a session needs
    you or finished, after you close the dashboard.
16. [Dictation](dictation.md): when you want to speak tasks and messages
    instead of typing them, transcribed on your server.

Reference:

17. [Install](install.md): every platform, the desktop and Android apps,
    upgrades and removal.
18. [Security](security.md): what the container boundary protects and what it
    does not.
19. [Troubleshooting](failure-handling.md): reboots, full disks, stalled sessions
    and dropped connections, and the server settings that tune them.
20. [Privacy](privacy.md): what the Android app, the dashboard and the
    project's edge store and send.
21. [Notices](notices.md): the licence and what the release artifacts bundle.
22. [Retiring an edge address](edge-retire.md): moving servers, devices and
    connectors off an edge address that is retiring.

## Extend Cloudfield

- [Agent integration](harness-integration.md): connect an agent CLI that
  Cloudfield does not ship to the inbox sessions use to message each other.
- [Adapters](adapters.md): add a built-in agent, or an adapter that turns an
  agent's output into timeline events.

## Contributor reference

- [CONTRIBUTING.md](../CONTRIBUTING.md): build, test and release Cloudfield.
- [Testing](testing.md): which suite to run for a change, and how.
- [Dashboard frontend](dashboard-frontend.md): how the web client in `web/` is
  built.
- [Styles](styles.md): the dashboard's visual language.
- [Dashboard gateways](local-gateway.md): the HTTP and WebSocket surface that
  `cfd gui` and the server's tailnet dashboard serve.
- [Coordination](coordination.md): how overlapping sessions and subsessions warn
  and message each other.
- [ChatGPT plugin listing](chatgpt-plugin.md): build the directory package,
  submit it to OpenAI and set up its review.
- [Claude connector listing](claude-connector.md): Anthropic's directory
  requirements, the listing package, testing and review.
- [legal/](legal/): drafts of the connector privacy policy and terms, not yet
  approved or published.
- [MCP bridge](mcp-bridge.md): the coordination and memory tools inside a session's
  container.
- [Agent execution separation](agent-execution-separation.md): a design record
  on splitting an agent's session from where its tools run.
- [Demo recording](media/README.md): how to record the README's demo GIF.
- [plans/](plans/): dated design records. They describe what was planned at the
  time and are not kept up to date as guides.
