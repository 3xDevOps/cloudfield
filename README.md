<div align="center">

# Cloudfield - Multiplayer Cloud Agent Runtime

**A self-hostable development environment and controller for AI coding agents running in the cloud, for teams of engineers & *multiplayer* control.**

[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-6EE7D6?style=flat-square)](go.mod)
[![License: GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-4A6FA5?style=flat-square)](LICENSE)
[![Latest release](https://img.shields.io/github/v/release/cloudfield-ai/cloudfield?include_prereleases&style=flat-square&color=4A6FA5)](https://github.com/cloudfield-ai/cloudfield/releases)
![Status: beta](https://img.shields.io/badge/status-beta-FF9D6B?style=flat-square)

[Quickstart](docs/quickstart.md) · [Install](docs/install.md) · [Docs](docs/) · [Contributing](CONTRIBUTING.md)

</div>

---

Cloudfield is a self-hostable development environment for long-running AI coding agents. Your team can work together in the same sessions, subject to workspace access and session permissions.
</br>
Agents keep working when you close your laptop.

## Install Cloudfield

- [Install the server and client and start a session](docs/quickstart.md).
- [Join a team with an invitation](user-docs/join.md).
- [Connect another computer or Android phone](user-docs/install.md).

See the [install guide](docs/install.md) for requirements and setup.
To use an [MCP client](docs/connectors.md#client-compatibility), check that it
supports Cloudfield’s sign-in flow.

## Why Cloudfield?

Cloudfield is designed to combat one of the biggest quality-of-life bottlenecks with agentic engineering today. 
Coding agents can run for hours. In a team of engineers, everyone's agents run on their own laptops in a decentralized manner. 
There is no collaborative observability - meaning you, and your agents, have no idea what other people and *their* agents are doing.  

On top of which, portable laptops are poor hosts for agent fleets in general. Agents use a
lot of resources, and they stop when you close the lid.

Cloudfield runs your agents on hardware you own,
such as a home server or a spare PC, and you control them from your laptop,
your phone or the desktop app.


## An all in one shared development environment for agents. 
- Several people can share one server. Workspace access controls who can
  watch a session. Members with permission to steer it can message the agent.
- Agents run on the server, so they keep working after you close your laptop.
- Each **session**, one agent working on one task, has its own virtual
  machine and git branch. Pull the branch and review it, or let the agent
  push it and open a pull request.
- Choose [your coding agent](user-docs/harnesses.md) and sign in. Your settings
  and default logins live in your home directory on the server.
- Each member brings their own provider logins. A session keeps its login
  when the provider reports a usage limit. Steering a session can incur
  charges on the launcher's account.
- Agents and integrations may send prompts, files and results to their providers.
  See [what Cloudfield stores and sends](docs/privacy.md).
- Sessions share a team memory of short notes per repository, and a dashboard
  assistant answers questions and acts for you with your own agent login.
- It works for one person too: whoever claims the server with the code its
  setup prints becomes its administrator.

```mermaid
flowchart LR
    you["Your laptop, phone<br>or desktop app"] -->|"SSH, a tailnet<br>or an edge"| server["Cloudfield server"]
    server -->|"one virtual machine<br>per session"| run["Agent session"]
    run -->|"commits to"| branch["A git branch<br>you review"]
```

## Documentation

[docs/README.md](docs/README.md) lists every guide and defines Cloudfield's
terms.  

Common documentation:
- [Quickstart](docs/quickstart.md): from install to your first session.
- [Install](docs/install.md): server setup and client downloads.
- [Agents](docs/harnesses.md): which agent CLIs work, how to sign in, and their
  limits.
- [Teams](docs/teams.md): inviting people, roles and workspaces.
- [Working across repos](docs/agents.md#work-across-repos): one session over
  several workspaces.
- [Troubleshooting](docs/failure-handling.md): reboots, full disks, stalled
  sessions and dropped connections.

For services operated by Aether Cloud Inc., see the [Terms](https://cloudfield.ai/terms),
[Privacy Policy](https://cloudfield.ai/privacy), [Acceptable Use Policy](https://cloudfield.ai/acceptable-use)
and [connector terms and disclosures](https://cloudfield.ai/connectors-policy).
Contact <team@cloudfield.ai>.

## Contributing
[CONTRIBUTING.md](CONTRIBUTING.md) covers changes, tests and releases, and
[how to build from source](CONTRIBUTING.md#build-from-source).

## License

[GPL-3.0](LICENSE)
