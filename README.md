<div align="center">

# Cloudfield - Multiplayer Cloud Agent Runtime

**A self-hostable development environment and controller for AI coding agents running in the cloud, for teams of engineers & *multiplayer* control.**

[![Go 1.26+](https://img.shields.io/badge/Go-1.26%2B-6EE7D6?style=flat-square)](go.mod)
[![License: GPL-3.0](https://img.shields.io/badge/license-GPL--3.0-4A6FA5?style=flat-square)](LICENSE)
[![Latest release](https://img.shields.io/github/v/release/3xDevOps/cloudfield?include_prereleases&style=flat-square&color=4A6FA5)](https://github.com/3xDevOps/cloudfield/releases)
![Status: beta](https://img.shields.io/badge/status-beta-FF9D6B?style=flat-square)

[Quickstart](user-docs/quickstart.md) · [Install](docs/install.md) · [Docs](docs/) · [Contributing](CONTRIBUTING.md)

</div>

---

Cloudfield is a self-hostable development environment for long-running AI coding agents. Your team can work together in the same sessions, subject to workspace access and session permissions.
</br>
Agents keep working when you close your laptop.

# Installation 
Cloudfield installs in two places: 
- A **desktop control surface client** & CLI for your laptop/PC
  - Builds exist for MacOS, Windows & Linux
- A **server framework** for where you intend to run your agents - a server, PC, or an old laptop repurposed to be on all day long.
> [!IMPORTANT]
> Each session runs in its own virtual machine, so your server needs:
> - An x64 machine, or a cloud server with nested virtualization, where `/dev/kvm` exists
> - **Linux** 6.8 or newer, such as Ubuntu Server 24.04
> - An **XFS disk** for its data, 100 GB or more, mounted at `/var/lib/cloudfield` before you install ([how](user-docs/quickstart.md#prepare-the-data-disk)). ext4 and Btrfs do not work
> - [Docker Engine](https://docs.docker.com/engine/install/ubuntu/) running (not the snap), `git` and `openssh-client`
> - 8 GB of memory
>
> Everyone who uses Cloudfield needs a **GitHub account**: it is how you sign in.
>
> The server is not tested on **WSL2**.

**On your server**, follow the [Quickstart](user-docs/quickstart.md). It prepares the disk, checks the machine and installs the server.

**On your computer** (macOS or Linux), run the installer and answer `client`:
```sh
# MacOS & Linux
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh
```

To install the client app on **Windows**, run the Windows installer instead. 
```powershell
powershell -ExecutionPolicy ByPass -c "irm https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.ps1 | iex"
```
> See the [Windows install guide](docs/install.md#windows-install-script) for supported releases and script-policy requirements.


**Next, go on with the [Quickstart](user-docs/quickstart.md#2-connect-from-your-computer) to link your computer, codebase and CLI agents.**   
For manual installation or uninstallation, see [install.md](docs/install.md#manual-install).
>[!TIP]
> Use a [supported MCP client](docs/connectors.md#client-compatibility) to check sessions or launch work after onboarding.
> The remote connector requires Cloudfield's OAuth flow, not just MCP support. Agents inside a session use a separate [MCP bridge](docs/mcp-bridge.md).


>[!TIP]
>We also ship an Android APK. On **Android**, each release carries `cloudfield-android.apk`, the
>dashboard on a phone; install it from the release page as described in
>the [Android app guide](docs/install.md#android-app). It is not on Google Play
>yet; the Play link replaces this sentence the day the listing goes live. What
>it stores and sends is in [docs/privacy.md](docs/privacy.md).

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
- You bring your own agent CLIs and logins: Claude Code, Codex, OpenCode and
  [others](docs/harnesses.md). Their configuration and default logins live in a persistent home on the server.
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
- [Quickstart](user-docs/quickstart.md): from install to your first reviewed session.
- [Install](docs/install.md): every platform, upgrades and removal.
- [Agents](docs/harnesses.md): which agent CLIs work, how to sign in, and their
  limits.
- [Teams](docs/teams.md): inviting people, roles and workspaces.
- [Working across repos](docs/quickstart.md#working-across-repos): one session over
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
