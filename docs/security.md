# Security model
Before you share a Cloudfield server, check who can direct your agents and which credentials they can use.

A member is someone admitted to your Linux server. A workspace groups a
repository and its sessions. Each session runs one task in a sandbox.
Your environment is the persistent sandbox where you install tools and
sign in. Your home (`$HOME`) holds files that can survive both.

## Report a vulnerability

Email <team@cloudfield.ai> privately. Omit live credentials. Follow the
[security reporting instructions](../CONTRIBUTING.md#security) and keep
details out of public issues.

## At a glance

### Check access before you launch

Someone who can steer a session can type, send instructions, answer
requests and use credentials through the agent. Anyone with access to
the server's data directory or a backup can read stored secrets.

1. On **your computer**, replace `WORKSPACE` with your workspace name or ID in both commands.

   ```sh
   cloudfield workspace settings --workspace "WORKSPACE"
   ```

   Check the workspace name and `message others`. With `everyone`,
   collaborators can control or kill each other's sessions.

2. If you administer the workspace and need to restrict control, warn
   collaborators first. They'll lose control of other people's sessions.
   Use the workspace you checked in step 1.

   ```sh
   cloudfield workspace settings --workspace "WORKSPACE" --message-others admins-only
   ```

   Look for `message others  admins-only`. People with view access can
   still read work. [Restrict workspace access](teams.md#workspace-access)
   before you put confidential material there.

3. In the **dashboard**, review **New session → Guardrails**. Check the
   [tier](#permission-tiers) and, for Enhanced sessions, whether you
   want [Always allow](#always-allow). To review eligible requests
   yourself, select **Ask me** and check **Status** for an active
   [approval timer](enhanced-sessions.md#allow-tools-for-a-limited-time).
   **Turn off now** ends it for all your sessions.

### Pick the boundary to review

| If you plan to… | Check first |
| --- | --- |
| Run untrusted code | [Host isolation](#the-agent-container), [network and kernel limits](#limits) and [sudo exceptions](#sudo-in-a-default-session). Docker inside a session can give it root. |
| Share a project | [Roles and handoffs](#who-can-see-and-act-on-a-session), [workspace secrets](#workspace-secrets), [mirrors](#workspace-source-mirrors), [peer messages](#coordination-between-sessions) and [team memory](#team-memory). |
| Sign in | [Login reuse](#several-logins), [GitHub and signing keys](#github-credentials-and-signing-keys), [configuration and Files](#agent-configuration-and-files). |
| Delegate decisions | [Assistant approvals](#the-assistant) and [carried sessions](#carried-sessions). A fallback can expose your GitHub login. |
| Open a port or browser | [Remote development](#remote-development-and-browser-isolation), [SSH and editors](#ssh-into-a-session) and [dashboard gateways](#the-dashboard-gateways). |
| Connect a device or service | [Sign-in](#sign-in), [edge](#edge-remote-access), [push](#push-notifications), [dictation](#dictation), [remote connectors](#remote-mcp-connectors), [Slack](#slack) and [Linear](#linear). |
| Add machines or verify an installation | [Joined machines](#joined-machines), [machine administrators](#who-may-change-a-joined-machine), [release signing](#release-signing) and [vulnerability scanning](#vulnerability-scanning). |
| Remove access or data | Check [what remains](privacy.md#deleting-your-data) and [revoke devices](edge.md#revoking-access). |

## The agent container

Treat root in a sandbox as able to use everything the sandbox can reach.
For untrusted agents, put the server's `--data-dir` on a filesystem mounted
`nosuid,nodev` first. Docker lacks a per-mount switch. Otherwise root can
leave a setuid binary on the host through a writable mount.

| Resource | Exposure |
| --- | --- |
| Docker | The container shares the host kernel. A kernel or Docker escape reaches the host. Cloudfield never supplies `--privileged` or the host Docker socket. |
| `session-runtime vm` | [Cloud Hypervisor](environments.md#sessions-in-virtual-machines) gives the guest its own hardened kernel. A flaw in the hypervisor, the file service or `virtiofsd` can reach the host. A checkout still on a virtio-fs share cannot pass devices or file capabilities to the host. |
| Ordinary session | Your environment and sessions normally mount your home read-write. Code planted there can affect later sessions. [Isolated](#permission-tiers), [scoped](scoped-sessions.md) and [carried](#carried-sessions) sessions change what is shared. |
| Checkout | The agent can change `/workspace` and its branch. Root access and Default sessions copy Git objects at a cost in disk space. Isolated sessions share objects read-only unless the server runs unprivileged and copies them too. |
| Identity | `cloudfield member git` sets author and committer. `/run/cloudfield/co-authors` lists each other member who typed or messaged as `Co-authored-by: Name <email>`. |
| Other inputs | The session receives [workspace variables](#workspace-secrets) and its own [coordination socket](#coordination-between-sessions). |
| Host authority | The packaged systemd unit runs as root. Docker socket access grants equivalent power. Root can assign homes and checkouts to the agent. An unprivileged Docker server runs containers with its own UID and GID. |
| Docker network | The `cloudfield-agents` bridge blocks direct traffic between containers. They can reach the host and internet. For a custom subnet or MTU, precreate it with `com.docker.network.bridge.enable_icc=false`. Without that option launch fails. |
| Restricted network | [Egress control](environments.md#egress-control) limits outbound destinations. Docker uses the internal `cloudfield-egress` bridge (`--internal`) and its gateway proxy. A restricted VM can reach only the proxy. See [limits](#limits). |

### Check VM isolation

On the **server host**, list Cloud Hypervisor processes running as root.

```sh
ps -eo uid=,unit=,comm= | awk '$1 == 0 && $2 ~ /^cloudfield-vm-/ && $3 == "cloud-hyperviso" {print $2}'
```

Expect no output. A VM started as root by an older release keeps its unit
across server restarts. Before systemd 257, those units lack isolation from
each other. Let each session sleep and wake. The next boot or wake uses
the unit ID. Repeat the check.

If you need to close and resume a session, save any files Git ignores first.
Closing removes the sandbox. On **your computer**, run
`cloudfield close <session-id> --outcome completed`, then
`cloudfield resume <session-id>`.

If an old VM record fails validation against `launch.json`, the error names
the VM and ends in `record refused`. **Deleting the session removes its
checkout, transcript and captures.** A published branch survives. Only
if you can discard the session, remove it and its VM from **your computer**
with `cloudfield delete <session-id>`.

### VM unit reference

| Control | Scope and exceptions |
| --- | --- |
| systemd | `NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectKernelTunables=yes`, `ProtectKernelModules=yes`, `ProtectKernelLogs=yes`, `ProtectControlGroups=yes` and `ProtectClock=yes`. `DevicePolicy=closed` allows `/dev/kvm`, `/dev/net/tun` and standard pseudo devices. `RestrictAddressFamilies=AF_UNIX AF_INET` excludes netlink. |
| Host files | `ProtectHome=yes` hides `/home`, `/root` and `/run/user` unless the data directory or guest kernel lies there. A tmpfs hides the data directory, including the database and other VMs. Only this VM's directory, state disk, checkouts, required home and shares and read-only socket directories come back. Only paths that need writes allow them. |
| Disk links | The unit cannot see the image store. Hard links to base images, the helper disk and `launch.json` are read-only even inside writable directories. Only regular `program-<n>.img` and `<disk>.<base id>.base` files qualify. Each boot or wake waits for the previous unit to exit and checks paths from the record. Failure names the path. |
| Record | The server writes `<data dir>/vm/.records/<key>.json` and the launch file through temporary files outside VM directories. The record covers disks, mounts, user, command and resources. Disks, links and records stay root-owned. The unit uses `CAP_DAC_OVERRIDE` to access them. |
| Privileges | The file service needs `CAP_CHOWN`, `CAP_DAC_OVERRIDE`, `CAP_FOWNER` and `CAP_FSETID`. Networking adds `CAP_NET_ADMIN` for the tap. At startup root also has `CAP_SETUID`, `CAP_SETGID`, `CAP_SETPCAP` and, with virtio-fs, `CAP_SYS_ADMIN`. After `virtiofsd` starts, the monitor drops those startup capabilities and supplementary groups. It uses the unit ID as UID and GID before starting the file service and hypervisor. Cloud Hypervisor inherits remaining capabilities as ambient. `virtiofsd` stays root in separate PID, mount and network namespaces. |
| Unit ID | The first launch records `unit_id`. The server takes the lowest available ID from `1879048192` to `2147352575` (`0x70000000` to `0x7FFDFFFF`), between systemd's container and foreign ranges. It skips other VMs and `getent passwd` or `getent group` entries, including LDAP and SSSD. Each launch rechecks and replaces newly claimed IDs. `launch.json` reserves IDs for rejected records and records missing an ID. |
| Failure | Exhaustion names the range. Duplicate or out-of-range IDs and unreadable records block launch and identify the ID or VM. If the error says `vm monitor: restart the server`, have the admin restart it first. After fixing the cause, start a new `cloudfield session` for a failed launch. For a failed wake use `cloudfield resume <session-id>`. |
| Processes | `ProtectProc=invisible` shows only traceable processes. Non-root processes cannot grow images into ext4 blocks reserved for root. `SystemCallArchitectures=native` restricts the ABI. `open_by_handle_at`, `ptrace`, `process_vm_readv`, `process_vm_writev`, `pidfd_getfd`, `perf_event_open` and `bpf` get `EPERM`. |
| Namespaces | `PrivateIPC=yes` separates System V IPC and POSIX message queues. `/dev/shm` starts empty. `/run`, `/tmp` and `/var/tmp` start empty and read-only except for required paths, the monitor and read-only socket directories. From systemd 257, `PrivatePIDs=yes`. Each launch checks `systemctl show --property=Version --value`. |
| Open files | With virtio-fs, `LimitNOFILE=1000000` lets `virtiofsd` hold a descriptor for each file the guest looks up. |
| Residual access | `CAP_DAC_OVERRIDE` permits host reads outside hidden paths. `CAP_NET_ADMIN` still permits changes to interfaces and routes via `ioctl`. Binding a single writable file such as an Isolated login makes its parent directory writable to the unit. The file service exposes only that file to the guest. |

### VM disk access

| Disk | Protection and retention |
| --- | --- |
| Raw data, state and empty caches | Cloud Hypervisor receives an explicit format with backing files disabled. Guest data cannot select a format. |
| Root, layered cache, checkout and browser | Only the server creates qcow2 disks (`qemu-img create -F raw -u`). The header pins a read-only raw base. The guest can write only data. A fake header in a saved image or cache cannot redirect reads to a host file. |
| Saves and promotion | The server copies data onto a raw copy of its recorded base. It ignores the backing path in the header. Only the member's sessions use their cache pool. |
| [Agent databases](harnesses.md#agents-in-session-vms) | `<data dir>/scheduler/vm-databases/<session id>/disk.img` survives VM replacement and session end. Session deletion or [expiry](failure-handling.md#stored-agent-state-expires) removes it. An hourly sweep removes orphan disks. Directories belong to the server user with mode `0700`. Each unit gets only its own disk. |
| Carried state | `<data dir>/scheduler/vm-databases/<session id>.carried/disk.img` goes with the carried sandbox. Ordinary and carried starts never mount each other's state disk. |
| Copilot and Antigravity | Cold starts copy login files from home. The guest removes them as the session user before power-off and when destroying a running VM. Destruction while paused, sleeping in memory, saved to disk, unresponsive or killed with the host can leave copies until the next boot refreshes or removes them, or you delete the session. |

### Git on the server

Keep `git-view` on (the default). It confines Git when it touches a
checkout, history or scratch copy, including snapshots, counts, live
patches, diffs, evidence, session-end commits and publishing. The VM's
Git service applies the same rules inside the guest.

| Check | What it limits |
| --- | --- |
| Namespaces | Separate mount, PID and IPC namespaces. Git sees no other process or network. The view contains Git, its loader and libraries, `/dev/null`, `/dev/urandom`, the read-only checkout, writable history and scratch directories and required object stores. Checkout creation can write `.git/objects` before launch. |
| Verified objects | Before each read, the server refreshes `checkouts/<run-id>.diffsnap/checked-objects/objects/` from regular files opened without following links. It checks loose object hashes, links byte-identical workspace packs or runs `git index-pack` on the open file in quarantine. It ignores the checkout's `.idx`, `.rev` and `.bitmap`. `git fsck` checks format without requiring referenced objects to exist. |
| Borrowed objects | The checkout reader can refresh timestamps to avoid copies in history. Work tree reads use only that reader and scratch space. A checkout whose history borrows workspace objects fails this check. Evidence, the final commit and history after checkout removal can borrow workspace objects read-only. |
| Symlinks | Opening through a link in a checkout directory fails with `ELOOP`. Git stages the link itself. |
| Privileges | Git ignores system and user Git configuration. It runs with `no_new_privs`, `CAP_DAC_READ_SEARCH` and `CAP_FOWNER`. `open_by_handle_at`, `name_to_handle_at`, `ptrace`, `process_vm_readv`, `process_vm_writev`, `pidfd_open`, `pidfd_getfd`, `pidfd_send_signal`, `keyctl`, `add_key` and `request_key` get `EPERM`. |
| Final commit | Git stages in scratch space and moves the tree as a pack. Outside the view, Git reindexes packs before reading them and writes the commit from the tree and parents so `ssh-keygen` can sign it. Server handles for the pack, branch and index follow no links. |
| Local ref updates | Before publishing, committing or capturing evidence, the server indexes reachable objects (the tree for evidence) by content in scratch space borrowing only workspace objects. It excludes what the session already had at its fork, verified workspace tips and, for publishing, the branch tip. Each remaining object needs verified session bytes or a matching session object. For commits, matching indexed file or link contents also count. Every tree entry must qualify. |
| Failure | `session <id> names object <id>, which it does not hold under that id` leaves refs untouched. Inspect the [kept checkout](failure-handling.md#a-kept-checkout). The final check for work a commit cannot carry stops Git after one minute and keeps the checkout, including in VMs. |

Both mounts require Linux 5.14 or newer. The server tests a view of the
checkouts directory before opening the database. Failure blocks startup. A command that fails with
`git view: bind <path>: <error>` never retries outside confinement.
Check the named path and mount permissions. Each view copies host mounts.
Above 3,000, startup logs `serve: this host has <n> mounts`.

On an unsupported kernel, the startup error ends with
`the view staging git runs in needs Linux 5.14 or newer` followed by the
host release and recovery options. A non-root server or container profile
that forbids mounts cannot create the view. Disabling it lets staging Git
read beyond the checkout's objects. If you accept this risk, run
`sudo cloudfield-server config set git-view false` on the **server host**.
After restart, check `cloudfield-server status` and the startup log for
`staging git is not confined`.

## Permission tiers

A tier limits the sandbox. Agent prompts follow the [launch mode](harnesses.md#modes-and-what-the-session-container-does)
and [agent checks](enhanced-sessions.md#permissions-and-input). Enhanced
sessions can [automatically approve tools](#always-allow) in any tier.

Any member who may launch can pick a tier under **New session → Guardrails**.
The form remembers your choice. The Assistant and connectors use the
requested `permission` or that saved choice. For `cloudfield session` on
**your computer**, set `--permission` to `root`, `default` or `isolated`.
The CLI defaults to `default`. Subsessions inherit their parent's tier. Sessions
from before tiers show Root access. All tiers keep the checkout and branch
as the result.

| Ordinary session | Root access | Default | Isolated |
| --- | --- | --- | --- |
| `sudo` | No prompt | [Approval](#sudo-in-a-default-session) except setup | Refused, including setup |
| Home and caches | Read-write | Read-write | Temporary writes except login files |
| Network | Workspace policy | Workspace policy | Agent hosts only |
| Docker inside | Sysbox or guest daemon | Sysbox or guest daemon | None |
| Peer messages and memory writes | Allowed by policy | Allowed by policy | Refused |

**Docker inside a Default session can give the agent root without
asking.** Sysbox maps container root to an unprivileged host user.
[VM sessions](environments.md#docker-inside-sessions) can run their own
daemon without Sysbox.

| Resource | Details |
| --- | --- |
| User | The agent runs as UID 1000 or the image's non-root user. For root images, including saved environments, Cloudfield uses `1000:1000` and preserves `/root` paths. Docker startup assigns the checkout and home and provides a passwd entry for Git and SSH. SSH finds `~/.ssh` from that entry. |
| Shared home | Root can lock out all sessions sharing it. Startup links `/etc/tmpfiles.d/provision.conf` to `/dev/null` to prevent Ubuntu's `systemd-tmpfiles --create` taking `/root` during package installs. **Home restored** at Enhanced start or restart restores directory ownership and owner `rwx`. Files inside wait for new container startup. |
| Privilege changes | Default and Isolated containers get `no-new-privileges` against setuid escalation. Root access and environment terminals get a sudoers entry before startup. |
| Enhanced mode | A root [keeper](enhanced-sessions.md#restarts-and-failures) and bridge (the VM helper, PID 1, in VMs) resist tracing. A root-only directory under `/run/cloudfield-acp` protects the stream against reads, injection and takeover. The adapter runs as the agent. Its group can check and stop its own agent in the sandbox. Sandbox root can reach the keeper. |

### Isolated exceptions

Overlays on the ordinary home and `/cloudfield-cache` keep changes in scratch
space until sandbox removal. Concurrent changes elsewhere may be invisible.
The session can still read credentials. Single login files stay writable
so Claude Code and Codex refreshes survive. Directory logins such as
`~/.omp/agent` stay in the copy and can lose refreshes. [Scoped](scoped-sessions.md)
and [carried](#carried-sessions) homes expose fewer files.

Direct GitHub access is blocked. An agent with access to a token can
still disclose it to a permitted host. It can ask the [signing agent](#github-credentials-and-signing-keys)
to sign arbitrary data.

| Error | Recovery |
| --- | --- |
| `cloudfield: egress to <host> denied; an isolated session reaches only the agents' own hosts` | Check the [agent host list](environments.md#egress-control). Prepare dependencies before launch. |
| `sudo: an isolated session cannot run commands as root` | Remove sudo from setup or install tools in the saved environment. A failed setup blocks launch. |
| `<method>: an isolated session cannot message other sessions or write team memory` | Send the message or add the note yourself. This covers `cloudfield-internal send`, `ask`, `reply` and `memory add`. |

### Sudo in a Default session

The admin's [setup script](environments.md#setup-script) can run sudo
without approval before the agent starts. Later, review the command and
directory in **Needs you** before you allow it. Root can change mounted
credentials. The agent supplies the command text.

Cloudfield puts a wrapper at `/usr/local/bin/sudo` ahead of the image
version on `PATH`. It sends the command to the server and waits. Look for
`Run as root in <directory>: <command>` in the session panel, the
**Needs you** list, push or Slack notifications, `cloudfield answer` or the
connector's `cloudfield_decide_approval`.

| Request | What to check |
| --- | --- |
| Who decides | Only the session's owner or an admin of its workspace may allow it, because root in the container acts on the owner's home and credentials. Anyone who can steer the session may deny it. Anyone else gets `run.input.respond: permission denied: allowing a command to run as root requires the session's owner or an admin`. |
| Execution | Allowed, the command runs once as root (with `-u <user>`, as that user) in the session's sandbox, with the same arguments, the shim's working directory, the container's environment with sudo's fixed `PATH` (`/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`, never the agent-writable `~/.local/bin`) and up to 1 MiB of piped standard input. A terminal's input is not sent, so a command that prompts reads end of input: pass `-y`. The shim prints the output and exits with the command's status. |
| Denial and timeout | Denied, the shim prints `sudo: <member> denied this command` and exits 1. Unanswered after 10 minutes, it prints `sudo: nobody allowed this command within 10 minutes` and exits 1. Each decision is a timeline note naming who decided and the command. |
| Interruption | When the shim goes away (the agent's tool timed out, Ctrl-C), a waiting request is withdrawn and a running command's process group is killed. Processes a command leaves behind when it ends by itself keep running. |
| Close or stop | Closing or stopping the session hides a waiting request. A decision sent for it from the moment the close or stop begins is refused with `session <id> is closing, so its sudo request cannot be answered` (`closed` or `being stopped` in place of `closing`), and the command does not run. A resume that thaws the same agent within the 10 minutes shows it again. A close that stops the sandbox (a VM, or an Enhanced session's container) ends the processes that asked, so a resume withdraws the request: the shim, if still connected, prints `sudo: the session was relaunched, so this command's request was withdrawn`. Switching logins also replaces the sandbox and withdraws pending requests. |
| Sandbox replacement | A request belongs to the sandbox whose processes asked. When an [idle sleep](failure-handling.md#idle-sleep) stops the sandbox, when a wake that failed stops it again, when low disk space deletes a sleeping VM's saved memory, when a wake starts it again from its disk, or when an account move replaces it, a command from before then neither waits nor runs, even during the workspace setup script: `sudo: the session's sandbox stopped since this command asked, so its request was withdrawn`. A sleep or wake that keeps the sandbox's processes, and a stop that fails, keep their requests. |
| Supported options | The shim accepts `sudo [-u user] [-E] [-H] [-n] [--] command [args...]`. `-E` and `-H` change nothing. `-n` fails instead of asking, with `sudo: a person must allow this command; -n cannot wait for one`. Any other flag fails, for example `sudo: -i is not supported in a Cloudfield Default session`. |

For a timeout or withdrawal, check that the session is running and
ask the agent to resubmit the command. Remove unsupported flags.
Docker's `no-new-privileges` blocks `/usr/bin/sudo`. For
`sudo: The "no new privileges" flag is set, which prevents sudo from running as root.`
use `/usr/local/bin/sudo`.

### Always allow

[Always allow](enhanced-sessions.md#always-allow) answers eligible Agent Client Protocol (ACP) tool
requests in a new [Enhanced session](enhanced-sessions.md) by default. The launcher's setting decides.

**Ask me** leaves tool requests sent to Cloudfield for you to answer
unless an approval timer covers them. Agents keep their native permission
bypass and can act without sending a request.

Custom command definitions receive no implicit Enhanced answer.
If `server.info` lists `remember-permission-prompts`, selecting **Ask me**
or **Always allow** in **New session** and launching saves that choice for
future independent sessions, including custom agents. On v0.14.0 the choice
applies only to that launch. Running sessions keep their settings.

A tool request can come from an agent following instructions in a file or
message.
With Always allow, Cloudfield can approve that request even when an agent’s
own rule asked for confirmation. The [permission tier](#permission-tiers)
still applies.

| Decision | What to check |
| --- | --- |
| Authority | A card or `run.auto_allow.set` needs steering rights and no other controller. Choosing at launch requires launch permission. A member default requires that permission and covers only sessions they launched and still own. |
| Callers | The coordination socket used by session tools, hooks, MCP and `cloudfield-internal` offers none of these calls. `child.start` rejects `permission_prompts`. The Assistant cannot enable it. A connector with `control` can enable it by answering or launching. With consent for timed approvals it can also start or stop a timer for its member. It cannot change the [member setting](local-gateway.md#always-allow) or the saved launch choice. |
| [Always allow for now](enhanced-sessions.md#allow-tools-for-a-limited-time) | A member with launch permission can override **Ask me** for new eligible requests in open and new sessions they launched and still own. Each timer lasts 1, 8 or 24 hours in the dashboard or CLI, or 1 or 8 hours through a connector. A super admin can end and block timers server-wide. Saved settings apply again when the timer ends. |
| Timing | Cloudfield checks each request, including implicit defaults. The chooser must still have steering rights and nobody else may hold control. [Loss of steering rights](enhanced-sessions.md#when-the-chooser-can-no-longer-steer) permanently ends the choice. |
| Eligible requests | Only an unambiguous `allow_once` for a known tool kind qualifies. Sudo, plans, questions and ambiguous requests still need a person. |
| Audit | Each automatic answer requires a timeline note. Cloudfield also notes choices it ends, session choice changes (excluding removed subsession choices) and member changes on affected running sessions. These notes follow saving, so a failed note leaves the change in place. Calls enter [audit history](connectors.md#audit-history) unless the write fails. |

#### Ways another process can act as you

| Exposure | What to check |
| --- | --- |
| Stored credentials | A session that can act as its owner can turn it on for its own requests. When you share a home with sessions, a `cloudfield` CLI login or a connector token an agent finds there is yours, and the server cannot tell its call from one you made. With a CLI login it can also export your sign-ins with a passphrase it picks, your Linear key and added Claude Code logins included, and import a login of its own into your login places ([privacy.md](privacy.md#sign-ins)). Keep CLI logins and connector tokens out of the homes and workspace secrets your sessions mount. |
| Tailnet identity | Any program on a tailnet device the server knows as yours, including another OS user's or a background program on a shared, untagged machine, is you to the server too: it can turn always allow on and export your sign-ins. Tag a machine you share ([networking.md](networking.md#what-an-attacker-can-and-cannot-do)), or do not share the device you sign in from. |
| Edge device | A device admitted as you through an edge is you too, and can export your sign-ins, your Linear key included. After losing a device, revoke it on the server and the edge ([edge.md](edge.md#revoking-access)), then rotate your Linear key and the API keys and GitHub token an export carries. |
| Dashboard checks | The server cannot tell the dashboard `cloudfield gui` serves from the CLI on the same device, so "only from the dashboard" for the member setting is kept by the CLI offering no command for it, not enforced against that device's login. |
| Unattended approval | With Always allow on, nobody reads a request it answers before the tool runs. The session sandbox and the permission tier are what bound it ([The agent container](#the-agent-container)). |
| Database access | A right to steer taken and given back by editing the server's database directly is not seen, so the choice is not ended: a host operator with shell access is outside this rule. |

## Who can see and act on a session

Cloudfield checks [workspace access](teams.md#workspace-access) on the
server, including access to every extra repository. Inaccessible workspaces
stay out of lists, counts, search and events. A direct request returns
`not found`. Check the workspace name and grants with its owner.

| [Role](teams.md#roles) | What you can do |
| --- | --- |
| Viewer | Watch sessions, read history and retained captures, fetch or clone. |
| Collaborator (default) | Launch, push and, by default, steer or kill other members' sessions. |
| Admin | Administer workspaces you own. In a workspace granted to you, you act as a collaborator. |
| Super admin | Administer every workspace and the server. |

### Account sharing

Steering can spend the launcher's money and use the credentials and
signing socket available in the sandbox. `cloudfield handoff` changes ownership
while the mounted home stays in place. Check who controls the session
before you [share logins](#several-logins).

For one session you own or administer, you can stop other collaborators
from steering, messaging or killing it. This keeps viewing open. On
**your computer**, replace `SESSION_ID` with the ID from `cloudfield sessions`.

```sh
cloudfield protect SESSION_ID
```

Expect `protected` and the same ID. To restore the workspace policy,
run `cloudfield unprotect SESSION_ID` and check for
`unprotected` and the ID. For all sessions use the
[workspace setting](#check-access-before-you-launch).

Live development terminals, browsers, captures and SSH require steering
rights and access to the underlying agent account. Cloudfield checks that
you use your own login, even for reads. A browser may already be signed
in. Only the owner can connect a local preview. Open connections recheck
access within seconds. A writable attach that loses steering rights drops
to read-only.

## Several logins

An added login selects the credentials for a task. Anyone steering it
can ask the agent to print those credentials or incur charges. Revoke
copied tokens at the provider even after removing a login.

| Login | Where credentials go |
| --- | --- |
| [Claude Code](agents.md#several-logins) | Each added login lives outside member homes at `<data-dir>/logins/<member-id>/claude/<login-id>/`. Cloudfield rejects symlinks, creates directories with mode `0700` and its own files with `0600`. Claude Code sets its own file modes. Bearer tokens are available during sign-in and to sessions using the login until sandbox removal. |
| Claude Code Console API key | Cloudfield stores the key in `api-key.json` in the added login directory. The file stays outside the sandbox. The session receives the key in `ANTHROPIC_API_KEY`, where the agent, its commands and anyone who can message it can read it. Cloudfield marks the key approved by placing its last 20 characters in the session’s copy of Claude Code’s configuration. Backups in your home can retain those characters. |
| Usage and status | The server reads usage, login kind and sign-out status. `agent.login.list` returns the launch refusal in `problem`. Only your encrypted [sign-ins export](privacy.md#sign-ins) returns contents through the login API. |
| Session VMs | Sign-in runs in a separate VM. The host file service resolves each request beneath the selected directory and enforces read-only mounts. Before launch, move or reopen the guest checks mount targets and coverings. Docker checks subpath mounts. Failure blocks startup. A session can still use a default login it can read while the UI shows the added login. |
| [Codex API key](harnesses.md#codex) | Only you can use `agent.login.api_key` for your account. The server pipes the key to Codex, discards output and checks the saved key before publishing. |
| [Named Codex login](agents.md#named-codex-logins) | The selected external [login directory](privacy.md#agent-logins) covers the default `.codex`. Docker must support rename and shared locks. Mount checks run before release and at reattach. Writable settings persist, so use trusted code. VMs lack this check. Isolated sessions cannot use the directory. Steering rights stay the same. |

### Who can sign in

Only you can sign in or [import sign-ins](privacy.md#import-sign-ins).
On your computer, `cloudfield import --logins <file.age>` previews the
Claude Code subscription logins it can add. It can also save the file's
Linear key if you have none saved on this server. Check the preview before
confirming.
The Assistant has no login tools. `agent.login.add`, `agent.login.result`,
`agent.login.cancel`, `agent.login.check` and the terminal refuse it with
`only you sign an agent in, from the Cloudfield app or the cloudfield CLI; the assistant cannot`.
Use your own device. Connectors have no login methods or terminal.
The session coordination socket serves none of them.

A sign-in transcript can include echoed codes. Sign-in completion removes
the transcript, sandbox and any unadded directory. If removal fails,
they can survive until server restart. `agent.login.cancel` waits and
reports cleanup failures. [Audit history](connectors.md#audit-history)
identifies additions, repeat sign-ins, renames and removals by login ID.

### Login reuse and recovery

| Risk | What to check |
| --- | --- |
| Shared home | One session can plant code for the next, including `claude` in `~/.local/bin`, first on `PATH` during sign-in. It can steal new credentials or forge account details. Every automatic login increases exposure. Isolated overlays reduce writes but login exceptions remain. |
| Hidden defaults | Unmounting a cover needs `CAP_SYS_ADMIN`. Default Docker capabilities omit it. VM root can unmount it. |
| Same-kind replacement | A session that can write the login directory can substitute another account of the same kind. A changed kind gives `scheduler: login lgn-… no longer holds the subscription sign-in it was added with; its owner uses Sign in again on the Agents page, or removes it and adds it again`. |
| [Sign in again](agents.md#sign-a-login-in-again) | Cloudfield checks the kind and recorded email and organization when available. A planted CLI can forge those details. With no recorded account any sign-in of that kind works. Audit records `agent.login.replaced`. |
| Running sessions | Replacement renames new files into place. Mounted old files still receive refreshes. Later starts or resumes mount new files. The previous Anthropic profile at `<data-dir>/logins/<member-id>/claude/<login-id>.replaced/` is removed once unused at server start, another replacement or removal, or a login addition. |
| VM replacement | A whole `<login-id>.gen-<sign-in-id>/` directory becomes current via `<login-id>.current`. Running and sleeping VMs keep their old directory until the same cleanup points. Once the marker exists, later replacements keep this layout even after switching to containers. |
| Member merge | Logins normally move at merge or next start. A renewed VM login can remain with the absorbed member. See the error below. |
| [Switching subscriptions](teams.md#switch-subscriptions-mid-session) | Confirm the receiving organization may see earlier conversation content before switching. |
| Operator and scripts | Server operators and admin setup scripts can read the selected login. [Data directory backups](server-recovery.md#what-lives-in-the-data-directory) include added logins. |
| Concurrent refresh | An Isolated and another session can refresh from different homes. If signed out, [sign in again](harnesses.md#claude-code). |

#### Merge failure

The server logs this refusal at merge and each restart.

```text
memberhome: move login <id>: it was signed in again on a server that runs sessions as VMs, and a member merge does not move such a login yet (#1945); it stays whole with its old owner
```

A launch can fail with `memberhome: open login <id>: rootfs: inspect directory "<id>": statat <id>: no such file or directory`
([#1945](https://github.com/cloudfield-ai/cloudfield/issues/1945)). Removal
deletes files left with the absorbed member. As the surviving member,
use `cloudfield agent logins remove <name>` on **your computer**. Confirm only
the intended name. Expect `removed login` with that name. This leaves
the provider session intact. Add the login again and verify you can
launch on it.

#### Which account pays

Before launch and again when building mounts Cloudfield checks for
[conflicting sign-ins](agents.md#what-does-not-work-with-added-logins).
Remove workspace or server variables that sign Claude Code in, and check
`apiKeyHelper` and `env` in `~/.claude/settings.json`. Unreadable settings
also block launch.

Cloudfield empties unset sign-in variables and `ANTHROPIC_BASE_URL` so
image defaults cannot supply them. Explicit values that don't sign in,
such as `CLAUDE_CODE_USE_VERTEX=0`, remain. `ANTHROPIC_PROFILE` is always
empty. Later edits, repository `.claude/settings.json` or
`.claude/settings.local.json` and image-managed settings can still
supply credentials. **Billed per use** describes the detected sign-in.
Another credential can pay instead.

## GitHub credentials and signing keys

Before [connecting GitHub](environment-home.md#connect-github), check
who can steer your sessions. A process with home access can copy or
replace your token and `~/.gitconfig` or plant `~/.local/bin/gh` for your
next connection. The usual gh scopes (`repo`, `read:org`, `gist`) and
`admin:ssh_signing_key` can allow pushes, pull requests and changes to
your signing keys. An agent can register its own key and produce commits
that GitHub marks Verified.

[Connecting GitHub](environment-home.md#connect-github) creates an Ed25519
key and uses these files in your home. They stay out of the database
and `cloudfield env save`. Your [encrypted sign-ins export](privacy.md#sign-ins)
can include the token.

| File | Holds |
| --- | --- |
| `~/.config/gh/hosts.yml` | The gh token, in plain text. |
| `~/.ssh/cloudfield_signing.pub` | The public half of the signing key, the one registered on GitHub. |
| `~/.gitconfig` | gh's credential helper for `https://github.com` and the commit-signing settings, with `user.signingkey = key::<public key>`. |

The private key is never in your home. The server keeps it in
`signing-keys/<member-id>` in its data directory (mode 0600) and lends it to
your sessions and environment through a read-only SSH agent mounted at
`/run/cloudfield-signing/agent.sock`, which `SSH_AUTH_SOCK` names. git signs
through it with `ssh-keygen`. The agent lists and signs with your key and
refuses to add, remove, lock or unlock keys. Cloudfield signs its end-of-session
commits with the same key, read from the data directory.

The agent can sign arbitrary data. A session cannot extract the private
key from that socket or replace the server's signing key through it.
The server reads the key again for each request.

### Revoke GitHub access

Revocation can interrupt other clients. Removing a signing key stops
future signing with that key on the server once you retire the private
copy. `cloudfield env reset` leaves your home intact.

1. In **your browser**, revoke GitHub CLI in [application settings](https://github.com/settings/applications).
   Confirm the authorization is gone. `gh auth logout` alone leaves copied
   tokens usable.
2. In [GitHub key settings](https://github.com/settings/keys), remove the
   matching signing key and any unauthorized ones. Check the remaining list.
3. In **Environment**, remove the affected account from
   `~/.config/gh/hosts.yml`. Deleting the whole file also removes other
   logins. Remove `~/.ssh/cloudfield_signing.pub`. Check `gh auth status` for the account's
   absence and confirm the public key file is gone.
4. Clearing the following global settings affects all your repositories.
   On the **server host**, have the operator retire
   `signing-keys/<member-id>` from the data directory and confirm its
   absence. Backups may retain it. In **Environment**, clear the matching
   settings to avoid `error: Couldn't find key in agent?`.

   ```sh
   git config --global --unset commit.gpgsign
   git config --global --unset user.signingkey
   git config --global --unset gpg.format
   git config --global --get-regexp '^(commit[.]gpgsign|user[.]signingkey|gpg[.]format)$'
   ```

   Expect no matching lines (exit 1). A new `cloudfield github connect` creates
   a new key after retirement.

### Signing errors

| Symptom | What to check |
| --- | --- |
| `error: Couldn't find key in agent?` | A workspace variable cannot override `SSH_AUTH_SOCK`. Neither `cloudfield ssh` nor Remote-SSH forwards your local agent. Starting `ssh-agent` in your shell replaces the socket. Open a fresh shell and check for `/run/cloudfield-signing/agent.sock`. |
| `error: Couldn't get agent socket?` | Save unsaved environment changes before restarting with `cloudfield terminal stop` then `cloudfield terminal` on **your computer**. Check the socket again. |

## Carried sessions

A carried session lets your Assistant act for you. Its sandbox has a
separate home without your GitHub login. **A new session that cannot
start this way can fall back to an ordinary session with your GitHub
login.** Check the launch reason before continuing. [Scoped sessions](scoped-sessions.md)
still restrict the home.

| Launch | When the session is carried |
| --- | --- |
| App, device-authenticated CLI, server dashboard on your tailnet or a manual template | You set an Assistant level, the Assistant is on and the workspace cap lets it answer questions. These conditions must still hold after queuing. |
| CLI using tailnet identity alone, connector or scheduled template | These launches do not qualify. |
| Later cap or Pause | Existing carried sessions stay carried. Questions wait on cards. |

### Files and credentials

The carried home contains only the following items.

- its agent's login files, written back to your home, so a token refresh
  is kept. The exceptions are files that a later session's agent reads as
  its environment, or that can name a command:
  - Gemini's `~/.gemini/.env` is read-only, so a carried session cannot
    change it.
  - Pi's `~/.pi/agent/auth.json` is a copy made at each start, so a token
    refresh in a carried Pi session does not reach your home, and you may
    need to sign in to Pi again.
  - opencode's `~/.local/share/opencode/auth.json` is a copy made at each
    start, so a token refresh in a carried opencode session does not reach
    your home, and you may need to sign in to opencode again.
- a read-only copy of its agent's install: the agent's directories under
  `~/.local`, its npm package and its ACP adapter's under
  `~/.local/lib/node_modules`, and their launchers in `~/.local/bin`,
  from your home;
- its own copy of its agent's account settings, holding only what the
  agent needs to start signed in: for Claude Code,
  `~/.claude/.claude.json` with its setup marked done, and for Gemini CLI,
  `~/.gemini/settings.json` holding only `security.auth.selectedType`
  from your account's settings;
- `~/.gitconfig`, holding your git name and email and, once
  `cloudfield github connect` made you a signing key, the settings that
  sign commits with it;
- a read-only copy of your instructions to its agent, made at each start:
  for Claude Code and Codex the files `cloudfield export --agent-files` takes
  ([privacy.md](privacy.md#portable-export)), for OpenCode
  `~/.config/opencode/AGENTS.md`, for Gemini CLI `~/.gemini/GEMINI.md`,
  and for Antigravity `~/.gemini/AGENTS.md`, `~/.gemini/GEMINI.md` and
  `~/.gemini/config/rules/*.md`. Only `.md` text files up to 256 KiB
  each and 4 MiB in all are copied, none executable, from at most 4,096
  directory entries. A file is left out when it is a symlink or lies
  under one, has a second name, is not a regular file or cannot be read,
  holds a NUL byte or invalid UTF-8, runs a shell command as it loads
  (`` !`command` `` or a `` ```! `` block), the secret scanner finds
  something in it or its path, or its frontmatter declares `hooks`,
  `mcpServers`, `permissionMode`, `allowed-tools` or `initialPrompt`.
  The session starts without it, and its timeline names up to 20 files
  left out and why. Codex's `developer_instructions` in
  `~/.codex/config.toml` pass the same limits and scanner, or are left
  out the same way. They reach Codex only in its launch's
  `developer_instructions` setting; each start removes the session's own
  `~/.codex/config.toml`, so what Codex saves there lasts until the next
  start. A Standard Codex session also leaves them out when they and its
  instructions do not fit one 128 KiB command-line argument, and its
  timeline says so once per start.

Nothing else of your home is in it. What the session writes in its home
stays in the session, not in your home. A carried session has none of
your shell startup files, agent settings, hooks or MCP servers, a skill's
files other than its `.md` files, tools installed in your home, such as
those under `~/.cargo` or `~/go`, or git settings beyond identity and
signing.
Its agent conversation is kept in the session's home, not in yours. What
another session of yours writes into your login files is visible to a
carried session. The copy of your instructions is made as the session
starts, so an edit reaches it at its next start.

- Its `/tmp` is its own.
- `GH_TOKEN`, `GITHUB_TOKEN`, `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`,
  `GH_HOST`, `GH_CONFIG_DIR`, `XDG_CONFIG_HOME`, `GIT_ASKPASS` and
  `SSH_ASKPASS` are empty, as is any workspace variable or secret whose
  value is a GitHub, GitLab or Bitbucket token. The session's timeline names
  the ones it emptied. `GIT_CONFIG_GLOBAL` names that `~/.gitconfig`, and
  `SSH_AUTH_SOCK` is Cloudfield's commit signing agent, which holds only
  the key `cloudfield github connect` registers on GitHub as a signing key.
- git uses no credential helper, and each checkout's `origin` is
  `http://git.cloudfield.internal/<workspace>.git`.
- Its tool cache is a pool of its own, shared only by your other carried
  sessions in the same workspace.

### Fallback and approval

For a first launch outside a carried tree, check these reasons if the
session starts with ordinary access. For an earlier carried session or
a child of one, only the owner can authorize an ordinary start. Read
[what the reset removes](#checkout-reset) before allowing it.

| Reason | When |
| --- | --- |
| `machine` | Its VM is on another machine. |
| `no_proxy` | The server has no egress proxy. |
| `lfs` | A repository uses Git LFS. |
| `default_branch` | It works on the default branch. |
| `account_dir_login` | Its agent's login is a directory, as omp's is or a Codex login added to an account is. |
| `agent_forge_login` | Its agent's login holds a GitHub, GitLab or Bitbucket token, as the Copilot CLI's does. |
| `agent_not_shipped` | Its agent is not one Cloudfield ships, or names other login files. |
| `login_settings` | Its agent signs in through its settings file, as Claude Code does with an Anthropic Console sign-in or API key. |
| `home_links` | A login file of its agent is a link (below). |
| `install_link` | Its agent's install cannot be linked into its home (below). |
| `checkout_credential` | A checkout holds its own credential (below). |
| `ci_write` | GitHub Actions can write to the repository. |
| `ci_unparsed` | The workflow files cannot be read. |
| `ci_unknown` | GitHub did not say whether Actions can write. |

| Detail | How to investigate |
| --- | --- |
| `home_links` | Check for a symlink in the path, a hard link, an unexpected file type, unreadable data or a login file over 1 MiB. `home_links`, `account_dir_login`, `agent_forge_login` and `login_settings` can name `File: ~/<path>`. Unreadable or invalid settings give `login_settings`. Look for `Detail: <error>`. |
| `install_link` | Check that home and server `scratch` share a filesystem and no symlink leads to or replaces an install directory. Read `Detail: <error>`. |
| `checkout_credential` | Check `.git/config`, `.git/config.worktree`, submodule equivalents under `.git/modules` and all conditional or unconditional includes. Look for credentials, push URLs, URL rewrites or locations for Git's `store` and `cache` helpers. Carried starts strip push URLs and rewrites from kept checkouts each time. |
| Other `checkout_credential` causes | Linked or multiply named configs, outside, missing or unparseable includes, more than 32 files or one above 4 MiB, a symlink or over 1,024 directories under `.git/modules`, or a VM checkout disk last used by an ordinary session. |

A blocked launch, wake or resume leaves the session open without a
sandbox. Under **Needs you**, check the **Start request**, reason and
elapsed time. Fix the cause or start a new session.

| Choice | Effect |
| --- | --- |
| **Keep it stopped** | Works from any dashboard and from push buttons where available. On Safari or Android open **Needs you** from the notification. |
| **Start with my GitHub login** | Allows one ordinary start from the app or a signed-in CLI device. The server dashboard disables this button. A failure asks again and shows `The start you allowed before failed:` with the error. |
| Wait | The request appears immediately. Push goes out at creation and again 30 minutes later. It waits for a minute of inactivity across dashboards and for quiet hours to end. |

### Checkout reset

The first ordinary start after a carried sandbox resets each kept checkout
before the agent runs. Review tracked `.lfsconfig` and `.gitmodules`,
instructions and scripts yourself. Restoring files can re-enable hooks,
commands and credentials the carried session changed.

- `.git/config` and `.git/info/exclude` become the files a new checkout
  of the session gets, each written whole by a rename, so either file is
  the old one or the new one, never part of both.
- It removes the hooks other than git's `*.sample` files,
  `.git/config.worktree`, `.git/info/attributes`, `.git/info/grafts`,
  `.git/worktrees`, `.git/commondir`,
  `.git/objects/info/alternates` and `http-alternates`, `.git/shallow`,
  `.git/branches`, `.git/remotes`, `.git/refs/replace`, the state of an
  unfinished merge, rebase, cherry-pick, revert or bisect, and `rr-cache`.
  A new checkout is never shallow.
- It clears the assume-unchanged and skip-worktree marks in the index.
- A `.git` directory anywhere in the work tree, any other directory git
  takes for a repository, such as a bare one, the directory of a
  submodule the base commit holds, with files in it, and `.git/modules`,
  which holds the submodules' commits, are moved under a new
  `.git/cloudfield-set-aside-<random>/`, with any uncommitted work in
  them. The submodules the index lists count only when the base commit
  cannot be read whole. A file or symlink where the base commit holds a
  submodule counts as changed. The note gives, with each path in
  single quotes, the command that puts each back: `mv -- <to> <path>`, or
  `git submodule update --init -- <path>` for a submodule, with `./`
  before a path that starts with `-`; a path with a
  control character gets no command. What was set aside keeps the git
  settings and hooks the carried session wrote; read them before you use
  it. A `.git` file below the top of the work tree is removed.
- Each agent settings file in the work tree that is new or differs from
  the base commit is moved under the same folder: the files a supported
  agent reads as the project's settings and that can run a command, load
  a tool, MCP server or code, or change what the agent may do without
  asking, and the files in the folders it reads so:
  - Claude Code: `.claude/settings.json`, `.claude/settings.local.json`,
    `.mcp.json`, `.claude/agents/`, `.claude/commands/`,
    `.claude/skills/` and `.claude/workflows/`, and a `.claude/skills/`
    folder at any depth below the top of the work tree.
  - Codex: `.codex/config.toml`, `.codex/hooks.json`, `.codex/agents/`
    and `.codex/rules/`.
  - Gemini: `.gemini/settings.json`, `.gemini/.env`,
    `.gemini/sandbox.Dockerfile`, `.gemini/sandbox-macos-custom.sb`,
    `.gemini/agents/`, `.gemini/commands/` and `.gemini/skills/`; and,
    when the session's agent is Gemini, a `.env` at the top of the work
    tree, which Gemini loads as the session's environment. For any other
    agent that `.env` stays and is named with the other changed files.
  - opencode: `opencode.json`, `opencode.jsonc`,
    `.opencode/opencode.json`, `.opencode/opencode.jsonc`,
    `.opencode/package.json`, and the folders `.opencode/agent/`,
    `agents/`, `command/`, `commands/`, `mode/`, `modes/`, `plugin/`,
    `plugins/`, `skills/` and `tools/`.
  - Copilot: `.github/copilot/settings.json`,
    `.github/copilot/settings.local.json`, `.github/mcp.json`,
    `.github/agents/`, `.github/hooks/` and `.github/skills/`, besides
    Claude Code's settings files and `.mcp.json`.
  - omp: `.omp/`, `mcp.json`, `.claude/mcp.json` and `.claude/.mcp.json`,
    besides the files of other agents above.
  - Pi: `.pi/`.
  - Antigravity: `.agents/hooks.json`, `.agents/mcp_config.json` and
    `.agents/plugins/`.
  - Codex, Gemini, opencode, Copilot and Pi: `.agents/skills/`.
  - Cursor: `.cursor/cli.json`, `.cursor/mcp.json` and
    `.cursor/hooks.json`.

  A file the base commit holds unchanged stays. A symlink is moved as the
  link and never followed; one the base commit holds unchanged is moved
  when the path it names in the work tree is new or changed. A settings
  file reached only through a symlinked folder is not moved and is named
  with the other changed paths. A settings folder with more than 32 new or
  changed files is moved whole. The note gives, for each, the command
  that puts it back, `mv -- <to> <path>`; the agent settings set aside can
  run commands or change what the agent may do, so read them before you
  put them back.
- The reset decides what is new or changed by comparing the work tree
  with the base commit the server recorded. It reads that commit and its
  trees from the checkout only where each hashes to its id, and it does
  not read the checkout's index. A file larger than 1 GiB counts as
  changed without being read. When the base commit cannot be read
  whole, or its commit and trees hold more than 1,048,576 entries or
  256 MiB, every agent settings file in the work tree is moved, no other
  change is named, and the note says so.
- The note then names every other path changed or deleted since the
  base commit and not moved, tracked or not, each in quotes, up to 50
  and then how many more. After that list, or after the settings moved
  when there is no list, it says that instruction files such as
  `AGENTS.md` and `CLAUDE.md` and the repository's scripts are not
  checked: read those changes before the agent acts on them.
- The note gives the restore command of at most 100 entries set aside,
  then how many more there are. Every command is also in
  `restore-lines.txt` in the set-aside folder, readable by the
  checkout's owner alone; run it with `sh` at the top of the work tree
  to put everything back.

| Result | What to check |
| --- | --- |
| Reset succeeds | Git settings and hooks and the agent settings above cannot redirect credentials or run from the old configuration. Timeline notes list removed keys and paths, omit values and give recovery commands for each repository, for example `In /workspace/lib:`. Non-plain subsections such as `url.<base>.insteadOf` display as `url.*.insteadof`. |
| Git LFS | Tracked `.lfsconfig` and `.gitmodules` remain. Check `.lfsconfig in the work tree differs from the base commit.` before Git LFS uses that server. |
| Reset or later startup fails | Read the error. A reset Git call over two minutes fails startup, except a base read counts as incomplete. The next start repeats the reset and reports earlier removals and moves too. |
| Over 1,048,576 files and directories | The session stays stopped. Start a new session from its branch. Unpushed work remains in the stopped checkout. |

### Publishing and visibility

Carried pushes can change `.github/workflows/` only to match the base
branch as last read from GitHub or held by Cloudfield. Lifting approval
lets **every session in the tree** merge its own pull requests with your
GitHub login. Only you can lift it from the app or a signed-in device.
On **your computer**, verify the session tree before delegating those
merges. Replace `SESSION_ID` with the session ID.

```sh
cloudfield session lift SESSION_ID
```

Check the ID and `may merge their pull requests with your GitHub login`.
To restore approval requests on **Needs you**, use
`cloudfield session lift --undo SESSION_ID`. Look for
`ask you before merging again`. Undo does not require a signed-in device.

People with view access can read a carried session's work.
An agent reads it only if it is your Assistant, your
connector or a session of the tree. Any other agent, such as another
member's session, Assistant or connector, reads this line instead: "Only
<your name> and this session's own sessions' agents can read what a
carried session writes." A title the session set reads as "<your
name>'s carried session". The rule covers its reports, status, titles,
subsession tasks, questions, requests, mail and transcripts, and why its
conversation is not open, in its record, on Needs you and in the answer
to a retry. It also covers what the session wrote before its tree was
carried, except team memory and knowledge, which stay as they were
written. It holds after the tree stops being carried. After a handoff,
the new owner reads the text in person, but only the first owner's agents
read it. An agent that uses your teammate's signed-in CLI on their own
machine reads as that teammate. That agent's search skips the words, and
its live streams are refused. A carried session writes no team memory note
or knowledge item.

In the API, these fields have a `<field>_redacted` flag, `true` when the
field holds the line or the replacement title, or, for a branch, when it is
empty:

- a session record's `title`, `reason`, `task` and `branch`;
  `task_redacted` also covers `child_purpose`, and `branch_redacted` every
  `repos[].branch`
- a subsession's `purpose`, `error` and `branch`, and its report's `summary`
- a stored report's `summary`
- a message's `body`, marked by `summary_redacted`, and its `summary` when
  it is a report
- a coordination peer's `task` and `reason`
- a running container's `title`
- a recent session's `title` and `reason` in insights
- a change entry's `summary` and `reason`
- in event payloads, a title event's `title`, a status event's `reason` and
  a report entry's `summary`

Other fields have no flag. For such an agent:

- In side questions, a selection from Chat, the answer and any error each
  read as the line. The words the person typed stay visible.
- `conversation_error` holds the line, or the server's own words as written,
  such as `the agent exited with code 1`.
- A Needs you item's fields hold the line where it applies. Its request's
  `tool_kind` and its options' `kind` are left out when the Agent Client
  Protocol (ACP) does not define them.

## Workspace secrets

Anyone who can launch or message a session can make it print secrets in
the transcript. [Secret settings](environments.md#secrets) hide values in
settings and API responses. Treat the following copies as credentials.

| Location | Exposure and removal |
| --- | --- |
| `<data-dir>/workspace-secrets/<workspace-id>.json` | Plain text, mode `0600`. The operator can read it. Workspace deletion removes the file. Backups keep their copies. |
| Plain variables and setup script | All members with workspace access can read them. Marking a variable secret later leaves old database backups intact. Rotate its value at the issuer. |
| Sandbox | Processes can read injected variables. Host Docker access also exposes them through `docker inspect`. Existing containers retain the original values. [Carried sessions](#files-and-credentials) clear some tokens. |
| Setup failure | Cloudfield masks exact secret values in captured output with `***`. Script text, split or encoded values and later agent output can leak them. Check logs and rotate exposed credentials. |

## The assistant

The [Assistant](assistant.md) runs separately for each member and uses
your permissions and its own sign-in. A transcript can contain
instructions that redirect it. Review card parameters before approving.
Keep your Cloudfield CLI login out of sessions and your environment.
An agent with that login can act as you, including approving cards.

| Boundary | What to check |
| --- | --- |
| Home | Its home is `<data>/assistant/<member>/home` and its instructions are read-only. No session, environment or other member's container mounts either, and only the assistant's container mounts its tool socket. It mounts nothing from any member's home, so a session that changes your `CLAUDE.md`, `~/.claude` settings and hooks, `~/.codex/config.toml`, `.bashrc`, `~/.local/bin` or agent login does not change the assistant. |
| Login | Its sign-in is its own, made in its container and kept in its home. Your sessions cannot read or replace it. A login file carries more than tokens: Claude Code also reads a gateway URL that receives every prompt, MCP tokens and plugin secrets from `.credentials.json`. |
| Startup | The one remaining writer of that home is the assistant's own agent. Each start therefore runs a new container, deletes everything in the home but the sign-in and the session files, rewrites the sign-in file to the keys a sign-in writes, and refuses the start if it removed any. Then the server refreshes the sign-in with the vendor itself and asks the vendor which account it belongs to, and refuses the start unless it is the account you signed in with. The account is recorded at the first start of either agent after you sign in, before any agent runs, so neither agent's session can rewrite the other's sign-in first. A sign-in the agent swapped for another account's, in any field, is caught at the next start. |
| Running conversation | What a steered agent can still do, within the one session it runs in: change what that session reads again (Claude Code rereads `.credentials.json` and `~/.claude/settings.json`) and so point the rest of the session at another endpoint or account, and write text into the session files, which the same conversation reads back when it resumes, until **New conversation**. |
| Restricted sandbox | With the server option `assistant-sandbox` on ([assistant.md](assistant.md#with-assistant-sandbox-on)), a steered agent has less to work with. Its container or VM has no network device but loopback; its only way out is its member's `egress.sock`, where the egress proxy tunnels `CONNECT` to port 443 of its agent's own hosts, at public addresses, when the TLS connection names that host and hides no name. It reaches the server only through the unix sockets in `/run/cloudfield-assistant`. Its agent offers no shell, file, web or multi-agent tool, loads no user-level instructions, settings or memory, and the sign-in file is read and refreshed only by the agent and the server's own check before each start. Every change it makes is a Cloudfield tool call, and each write call the server answers for it has an audit row with `via` `assistant`. |
| Service outage | The assistant does not start when the server cannot reach the vendor's sign-in service. |
| Profile check | The [same-account check](assistant.md#same-account-as-your-sessions) reads your environment's login read-only and sends only its Claude access token to the profile endpoint. It is information only and gates nothing. |

### Approval cards

| Action | Check |
| --- | --- |
| Read, pause or resume | Happens immediately. Available shell and file tools inside its own sandbox also run without asking. |
| Launch, message, stop or save environment | Normally requires a card. It expires in 10 minutes or after 24 hours for connector turns. Rules and automatic approval cannot pass calls outside current connector scopes. Only your Cloudfield devices approve (`assistant.confirm`). Connectors can decline their own cards. The tool socket cannot decide. |
| Approval after the turn | The server runs the action as you at most once, only if it still matches the card. Every write such as launch, pause, message or stop goes into [audit history](connectors.md#audit-history) as `assistant`. |
| Push | The notification has an ID and summary, no token or saved preference text. Private summaries read `Save a preference`, `Forget a saved preference` or `An action that uses a saved preference`. **Review…** opens all parameters. Approve and **Always** require the full card. |
| **Decline** | Where available, acts directly with the device's sign-in (tailnet, edge session or desktop gateway token). A copied notification alone cannot decide. Replays and other members' responses get `assistant: no such pending confirmation`. Open **Needs you** to check pending cards. |
| **Let the assistant act without asking** | Off by default. Skips cards for your own sessions. Messaging or stopping someone else's still asks. The Assistant cannot enable this or approve its own cards. |
| [Approval rule](assistant.md#approval-rules) | Only your click creates a rule from typed parameters. A launch rule fixes agent, mode, model, tier, workspace and account. Other rules cover messages or stops for your sessions in one workspace, or saving your environment. Rules apply on each call, allow arbitrary task or message text within scope and never expire. Revoke unused rules. |
| Rule changes | Connectors cannot use `assistant.rules` or `assistant.rules.revoke`. The Assistant needs `assistant-actions` to read IDs and wording. Removal still needs a card you approve. |

## Remote development and browser isolation

Use test accounts. Cookies, tokens, customer data, console output, URLs
and anything visible can enter a capture. A retained capture is readable
by anyone who can view the session. Review it before you keep it.

| Surface | Access |
| --- | --- |
| Live terminal, shared browser or capture | Live reads require steering rights and use of your own agent login. A terminal runs inside the current sandbox with its credentials. Control selects the input source. Other processes keep running. A person can take over from an agent. Agents cannot take over from people. |
| Desktop preview | When you [preview a forwarded site on the desktop](local-gateway.md#forwarding-a-port), the shared page runs on your computer in an isolated browser, not in the server companion. The agent and anyone allowed to steer the session can inspect, capture and control that page. Do not sign in with personal accounts or paste secrets. Opening a forwarded address in a separate browser keeps that tab outside the agent's control, but the app still sees what you send it. Other programs on your computer can connect to a forwarded port too. Stop unwanted forwards in **Browser > Ports**. The desktop preview blocks requests outside this session's forwarded sites, including third-party APIs. |
| Docker companion | The browser companion runs as UID `1000` with a read-only root filesystem, every capability dropped, `no-new-privileges` and Chromium's sandbox on. It mounts none of the checkout, your home, keys, agent logins or the Docker socket. It shares the session's network, so it reaches the app's loopback ports and everything else the session can. Chromium is driven over a pipe, not a port. |
| VM companion | Chromium runs sandboxed from a read-only browser image in a separate mount and IPC namespace with `no-new-privileges`. It uses UID 65533 (65532 if the session uses 65533), a private profile and a nested cgroup with the same memory and 512-process limits. `/proc` hides other users. A separate seccomp filter denies vsock and io_uring, blocking direct access to coordination and signing sockets. |
| Guest root | Unprivileged processes cannot reach companion files, memory or control sockets. Root, including through nested Docker, can read cookies, watch typing, replace the companion or falsify captures, screenshots and page state. Docker uses a separate container. |
| **Annotate** | Omits form values, redacts credential-like attributes and sends visible text unchanged after **Send to agent**. |
| [Retention](privacy.md#remote-development-data) | Notes up to 4,096 bytes, each capture up to 8 MiB, at most 64 captures and 128 MiB per session. |

## Workspace source mirrors

A mirror is an admin-configured, read-only fetch of an upstream branch into a
workspace's base branch. It is separate from the publish destination, where
session branches and pull requests go. A source URL must not contain credentials.

| Mode | Credential | Where it lives |
| --- | --- | --- |
| `github` | The configuring admin's own gh login, with all its scopes. | The admin's home. |
| `public` | None. | None. |
| `deploy-key` | An ed25519 key Cloudfield generates for the mirror. | `<data-dir>/mirrors/<workspace>/private_key.<generation>`, mode `0600`. |

| Risk | What to check |
| --- | --- |
| Sharing | Mirroring private source shares its code with every member and run in the workspace. It does not lend them the admin's GitHub login. |
| Branch selection | After adoption, members who can launch can select other branches of the configured source. PR starts fetch the head through that source, not a contributor's URL. Review the code before running it: the checkout can contain setup scripts or instructions from a fork. |
| Deploy key | The server administrator can copy the deploy key, and a backup of `mirrors/` is a credential backup. On GitHub, install only the printed public key and leave **Allow write access** off. |
| Rotation | Reconfiguring replaces the local key but cannot remove the old one at GitHub; revoke it there. Disabling a mirror does not log out the admin's gh. |
| Base updates | Pushes to a mirrored base are refused. Only a forward refresh, or an admin adopting a new revision by its full commit SHA, moves it. |
| Refresh failure | A failed refresh blocks the launch instead of starting from stale code. A launch can start from a successful refresh up to 10 seconds old, so a credential revoked or a commit pushed upstream in those seconds does not reach it ([Launch and mirror failures](failure-handling.md#launch-and-mirror-failures)). |

## The dashboard gateways

The dashboard reaches the server through one of two gateways
([local-gateway.md](local-gateway.md)). An edge serves no dashboard.

`cloudfield gui` runs on your own machine. It listens on `127.0.0.1` only, with no
flag to expose it, and every API and WebSocket request must carry a token
minted for that process, which dies with it. It acts with your link's
authority on the server, its device key or tailnet login, and with your own
file and git access locally.

The server's own listener (`web-port`, see
[networking.md](networking.md#the-dashboard)) serves tailnet devices. It binds
the host's tailnet addresses only, over HTTPS with tailscaled's certificate,
and has no cleartext port. It issues no token: each request is identified by
its tailnet address and served as the member who has its tailnet login, which
only members who joined by tailnet login before GitHub sign-in have. A login
no member has, which it never registers, and a tagged node are refused with
`403`, and requests from another site's page are refused.

> [!WARNING]
The dashboard returns `403` for the server’s own tailnet addresses,
including IPv6. Open it on another device signed in to your tailnet.
A subnet router can make several devices appear to have the router’s
identity. Check which address the server sees. SSH on port `2222`
has [separate sign-in rules](networking.md#tailscale).

On both, every API call is checked, and open connections again every few
seconds, so removing or demoting a member reaches sockets already open.

The [Android app](client-install.md#android-app) locks its WebView to one
dashboard origin. Tailscale mode uses HTTPS and your phone's tailnet
identity. Edge mode runs a gateway at `http://127.0.0.1:<port>` and keeps
`edge-device-key` and `edge-tokens.json` in app-private storage. The app
excludes data from cloud backup. It rejects certificate errors and mixed
content. Safe Browsing is off. Other sites open in the phone's browser.

The app requests `RECORD_AUDIO` for dashboard dictation. Only the dashboard
origin can use the microphone when you tap the mic button. Other WebView
permissions and origins are denied. Audio goes to your server for
transcription and the app keeps no recording. See [phone storage](privacy.md#what-the-app-stores-on-the-phone).

The GitHub APK [updates itself](client-install.md#update-the-app) over HTTPS
from this repository's releases, through Android's package installer. The
bundled CLI first verifies the release's signed manifest, as `cfd update`
does, and the app installs only the APK whose SHA-256 it lists. The
installer accepts only this app's package name, signing key and an equal or
higher version code. The app asks to install no other package.

### Push notifications

A push subscription comes from a member's browser and names a URL the server
posts to ([networking.md](networking.md#notifications)). The server keeps only
`https` endpoints, at most 16 per member, and connects only to public
addresses, never its own host, LAN or tailnet. The payload is encrypted to the
browser and signed with the key in `<data-dir>/push/vapid_key.pem`, which
grants nothing on the server. A notice carries the session's title and a reason
from the session, or, when a message mentions you, its author's name and the
start of its text.

Android uses a UnifiedPush distributor. The app displays only messages
it can decrypt. [Notification settings](networking.md#in-the-android-app)
control sensitive text on a locked phone. Notifications are private.

| Feature | What to check |
| --- | --- |
| Assistant cards | In Tailscale mode on Android 12 or later, **Decline** uses `assistant.confirm` with your tailnet identity. A tap requires unlock. An app with notification access can still press it. Card notifications stay off watches. In edge mode, open the card to decide. |
| Exported components | A receiver accepts broadcasts for its registration and passes only decrypted messages. The distributor binds a service to keep the app running during delivery. |
| Other apps | Another app can dismiss a notice or open a dashboard route like a `cloudfield://` link. Opening the route displays it without taking action. |

### Terminal image uploads

A session upload requires steering and writes into the account home used
by the live sandbox. Other sessions sharing that path can read it.
Saved images omit it. Files stay until removed or the member is deleted.
The server receives selected or pasted bytes without reading a local path.

| File | Limit | Home location (mode `0600`) |
| --- | --- | --- |
| PNG, JPEG, GIF, WebP | 8 MiB | `~/.cloudfield/terminal-images/` |
| Other attachment | 64 MiB | `~/.cloudfield/terminal-files/` |

### Session file uploads

Viewers can read ignored files too, including `.env`. Keep secrets out
of the checkout. Uploading, renaming, moving or deleting under **Files**
requires steering. Uploads can enter commits and published changes unless
Git ignores them. See [workspace secrets](#workspace-secrets).

### Dictation

Installing [dictation](dictation.md#install) adds third-party binaries.
On the **server host**, `sudo cloudfield-server dictation install` downloads
the sherpa-onnx engine and ONNX model from GitHub releases. It checks
pinned SHA-256 sums and pulls the engine image by digest.

| Boundary | Limit |
| --- | --- |
| [Engine](dictation.md#the-engine-container) | No authentication. Listens on all interfaces inside a networkless container. Only the server reaches `<data-dir>/dictation/sock/engine.sock` (mode `0600`, directory `0700`). |
| Container | UID 65534, read-only root, engine and model, no capabilities, `no-new-privileges`, one quarter of the CPUs visible to the server (rounded down, minimum 1, maximum 4), 2.5 GiB, 256 processes and nice 10. |
| `dictation.transcribe` | Members only. Connectors and Assistant refused. One clip at a time with up to four queued, one per member. |
| `dictation.stream` | Same callers and decoding slot. One live dictation per member, 16 per server, up to 120 seconds of audio in memory each. |

## Agent configuration and Files

`cloudfield config push` uploads agent configuration from your computer
([environment-home.md](environment-home.md#upload-and-edit-configuration)). It skips
credential files, `*.pem`, `.env` and `.env.*`, symlinks and files over
64 MiB, and leaves out any file the secret scanner flags, with no override.
The server applies the same rules again. Replacing a server file that differs
needs `--overwrite`.

**Files** in the dashboard reaches your whole home. Credential files are
listed but cannot be read, downloaded, edited, renamed or moved: each shipped
agent's login files, `.env` and `.env.*`, anything ending in `.pem`,
everything in `~/.ssh` except `*.pub`, `~/.config/gh/hosts.yml`,
`~/.git-credentials` and `~/.netrc`. Files cannot delete or replace agent
logins used by sessions, even when no session is running. You can delete
or upload over other locked files.
The lock keeps credential bytes out of the browser. Only a
[sign-ins export](privacy.md#sign-ins) you make carries named fields of some
of them off the server, encrypted. It is not a boundary
against you, since your terminal reads the same home, and a credential under
another name is not recognized. Whatever you upload or edit is visible to your
environment and sessions that mount that path.

`cloudfield export --agent-files` and `--agent-memory` copy files out of
your home by an allow list, not this lock: agents' instruction, command,
subagent, skill and memory markdown files, scanned for secrets, never a
settings or login file. A subagent, command or skill whose frontmatter
declares `hooks`, `mcpServers`, `permissionMode`, `allowed-tools` or
`initialPrompt`, or cannot be read, is left out on export and on import,
since those keys run commands, allow tools or send a prompt for you without
asking. `cloudfield import` writes such
files back only with the same flags and only to those paths
([privacy.md](privacy.md#portable-export)). Import cannot leave out
shell commands in a file's text that an agent may run, so read the files
before you import.

## SSH into a session

> [!WARNING]
> An editor attached over SSH (VS Code, Cursor, Zed) trusts the machine it
> attaches to, and the session's agent controls that machine. A compromised remote
> can use the connection to run code on your computer. Attach only to sessions
> whose task and repository you would run on your own machine; use plain `ssh`
> for the rest.

On **your computer**, `ssh <session-id>.cloudfield` ([terminal.md](terminal.md#ssh-and-editors)) gives you
a shell, file transfer and port forwarding inside a session's sandbox.

| Limit | What to check |
| --- | --- |
| Admission | Admission is the session shell's: membership, permission to steer, use of your own agent login and a `running` or `needs-attention` session that is not paused. The server rechecks every three seconds. Loss of access or three consecutive incomplete checks close the connection. Pausing freezes processes and keeps the connection open. |
| Transport | The container has no SSH daemon, port or key; the server speaks SSH itself and picks the container. `-L`, `-D` and `-W` forwards reach only loopback inside the session. Remote, agent and X11 forwarding are refused. |
| Recording | SSH activity is not recorded: teammates see that you connected, not what you did. A session takes 16 connections (8 per member), each with 10 sessions and 64 forwards. |
| Disconnect | Disconnecting normally stops processes you start. For a paused session the stop waits for resume, and a server restart in between forgets it, leaving them running. Ending the session is certain to end them: its end removes the sandbox. |
| Client | Your `ssh` must be OpenSSH 9.6 or a build patched for CVE-2023-51385. Older clients can run a command on your computer when they open a crafted `*.cloudfield` host name, for example from a git submodule URL. |

The desktop app opens only exact editor links to a session, such as
`vscode://vscode-remote/ssh-remote+<run-id>.cloudfield/workspace`.

### SSH port forwarding

`cloudfield forward` and the dashboard's OAuth sign-in forwards reach only a session
(`run:<run-id>`, which needs permission to steer it) or your own environment
(`terminal`). For a session service bound only to loopback, you also need
to own the session's backing account, as for a shell. Otherwise,
`cloudfield forward` can still reach a service exposed on the sandbox's interface.
Other hosts and reverse forwarding are refused. For an OAuth link that
redirects to a loopback address, the local dashboard binds that port on your
machine and forwards it only to the terminal the link appeared in.

## Joined machines

When an admin joins a machine to the cluster and turns it on, it can run every
member's sessions by default. As on the main machine, the machine's
administrator can read the agent logins used there. To keep new sessions off a
joined machine, turn off **Run my sessions on this machine** in
**Settings > Machines**.

| Check | What to check |
| --- | --- |
| Join code | It joins only with a code that a super admin makes (`host.join_code`) or root prints on the main machine (`sudo cloudfield-server host join-code`): single use, 30 minutes, 5 attempts, only its hash stored. An attempt is spent only after the joining machine proved it holds its key, so a scan cannot use the code up without one. |
| Pin | The machine checks the main machine's SSH host key against the server id in the code at the join and at every reconnection, before it authenticates. |
| Identity | It signs in as the reserved SSH user `host`, which no member can use and which never reaches member sign-in or tailnet identity. Its key under any other user name is refused. A machine's key signs in no member or device, and a device's key cannot join as a machine. |
| Authority | On its connections it reports on itself, takes the main machine's orders and serves the sessions the main machine gave it. It cannot open a terminal of another session, push to a workspace or call a dashboard method. |
| Copied key | A second machine with a copy of the key is refused while the first is connected, and the main machine records when. |
| Removal | A removed machine's key stays refused. If it is connected, it is disconnected within a few seconds. |
| Bare VMs | It runs [bare VMs](https://github.com/cloudfield-ai/cloudfield/blob/main/engineering/joined-machines.md#bare-vms-on-a-host) for the main machine only when it joined with `--bare-vms`, which is off by default, and then only for placement grants signed with the key the main machine showed at that join. No server release shows one yet. |

A machine can instead join a [fleet service](https://github.com/cloudfield-ai/cloudfield/blob/main/engineering/joined-machines.md#join-a-fleet-service)
as a worker (`sudo CLOUDFIELD_WORKER_PREVIEW=1 cloudfield-server host join --fleet <file>`;
the command is [off by default](https://github.com/cloudfield-ai/cloudfield/blob/main/engineering/joined-machines.md#commands-that-are-off-by-default)):

| Fleet service | What to check |
| --- | --- |
| Transport | It dials the service over TLS 1.3 and accepts only the public key pinned in the file it was given. It listens on nothing and follows no redirect. |
| Token | The join token is read from a file or stdin, never an argument. The request carries a proof signed with the machine's key over the hash of the token, which ties the token to that one key. |
| Signatures | Every certificate, order and report is signed with Ed25519, and the signature is checked before the content is read. The worker accepts a certificate or an order only when it names this worker, is inside its dates and is signed by a key the operator's key certified. |
| Orders | The service can renew the worker's certificate, change the operator's keys and order a drain. No reply runs a command, starts a session VM or removes the worker. |
| Reports | A report carries a reason code and numbers. The text of a failed check, which can name a path or an address, stays on the machine. |

A new machine gets nothing until a super admin compares its fingerprint and
turns it on. Whoever is root on it holds its key.

## Sign-in

Sign in through an edge, the GitHub sign-in service and SSH relay.
Your account becomes a member only through a claim code printed on the
server's console, an invitation an admin made, or a link to an existing
member. A tailnet login admits nobody new: on a server with tailnet sign-in
on it signs in only a member who joined by it before GitHub sign-in
([networking.md](networking.md#who-is-let-in)).

> With tailnet sign-in enabled, a process on the server host connecting
> to its own tailnet address on SSH port `2222` can sign in as the node’s
> owner, often an admin, without a key. A device behind a subnet router
> can appear as the router’s owner. This requires an untagged node whose
> owner has a linked tailnet login.

The SSH port accepts the following identities.

| SSH identity | What to check |
| --- | --- |
| Member | An edge-authenticated device key. Direct connections need a current [device lease](edge.md#device-lease). Both paths check that the host key matches the server ID. |
| Machine | A [joined machine's key](#joined-machines). |
| Tailnet | With tailnet sign-in enabled, tailscaled can identify a member who joined that way. No key is required. An unknown login stays unregistered. |

Finding port 2222 open grants no role. The server refuses older invite
codes and personal SSH keys, including on a fresh install.

| Earlier sign-in | Recovery or removal |
| --- | --- |
| Personal SSH key | A super admin can link GitHub to the existing member. On the **server host**, the operator can use `sudo cloudfield-server member link`. The member keeps sessions and role. Until linked, sign-in fails. Check the startup log or `sudo cloudfield-server edge status` for members awaiting a link. |
| Tailnet login | Existing members can keep using it. Startup and `edge status` list them until GitHub linking. New device connections over the tailnet authenticate by key without creating a tailnet login. Merging members can move an existing login to a survivor without one. |
| Remove tailnet login | This closes connections using it, including dashboard terminals and streams. You or a super admin can use `cloudfield member unlink <member-id> tailnet:<login>` on **your computer**. Only a super admin can remove your last sign-in. |

## Edge remote access

The [edge](edge.md) signs you in and relays SSH when you have no direct
route. The server decides membership. SSH encrypts the stream end to end.
The edge sees server IDs and hostnames, account identities, device labels,
client addresses, timing and byte counts. See [edge records](privacy.md#what-an-edge-stores).

Protect GitHub with two-factor authentication. Anyone controlling your
account can sign in on another device with your role, including admin
rights. There is no separate device approval. A compromised edge or
signing key can impersonate members or join through an open invitation
with its role. See [what an attacker can do](edge.md#what-an-attacker-can-do).

### Sign-in checks

| Step | What to check |
| --- | --- |
| Select an edge | Only a configured edge is used. `cloudfield-server setup` and `cloudfield-server install` enable and identify the project's edge. |
| Claim | The first super admin needs the code from `cloudfield-server setup` or `sudo cloudfield-server edge claim-code` on the server host. `sudo cloudfield-server edge claim-code --admin <member-id>` recovers access for an existing admin or super admin without raising their role. |
| Verify the server | The first link pins the server's identity. `cloudfield servers` gets IDs from the edge. Compare the server ID and fingerprint shown by the client with `sudo cloudfield-server edge status` on the server host before confirming. |
| Verify the edge | The server pins the edge signing key. If it changes, verify fingerprints before using `sudo cloudfield-server edge trust` on the host. |
| Invite | Check the GitHub login or verified email. Someone else can take a renamed login. The account holder can join by signing in until use, revocation or expiry after seven days. Revoke unused invitations. |
| Invitation link required | The server can require the link if another account's member identity or device still records that login or email. Member removal or edge account deletion clears that record. After member removal, unlinking or edge deletion, that account needs a link to rejoin. Linking to an existing member always requires a link. |

### Revoke or link access

Use the CLI on **your computer** unless a command names the server host.

| Action | Consequences |
| --- | --- |
| Sign out at the edge | Signing out or revoking a device at the edge closes relayed connections. A registered key can still connect directly or over a tailnet for 24 hours after the last edge verification unless revoked on the server. For `the edge has not vouched for device`, use the printed `link` command to renew through the edge. |
| [Revoke on the server](edge.md#revoking-access) | `cloudfield device revoke <id>` blocks one key. The host operator can use `sudo cloudfield-server device review`. The account can sign in again with a new key. |
| Unlink or remove | Unlinking revokes all devices signed in by the account. Use `cloudfield member unlink <member-id> github:<user id>`. [Member removal](teams.md#remove-access) also removes the environment. Resolve dependencies before `cloudfield member remove <id>`. |
| [Recover GitHub](edge.md#recovering-a-github-account) | Device tokens do not expire. Revoke devices the attacker signed in, unlink accounts they added and revoke their connectors, whatever your role. |
| Link a GitHub account | Open only a link you requested. Never send your link as an invitation. The named account binds at first sign-in without another prompt. Make a link from an existing connection or have a super admin or host administrator make one for you. |
| Admin linking | Super admins can link their own GitHub account to any member, including another super admin, then act as them. Audit records the initiator and member. Only `sshd: invitation created` in the server log names the GitHub login. On the host, `sudo cloudfield-server member link` requires no sign-in and leaves no audit or log entry. |
| Merge | A merge takes proof from both sign-ins and human approval. The lower role survives. Never enter a merge code you did not request. |

## Who may change a joined machine

The main machine checks each call.

| Change | Who | Method |
| --- | --- | --- |
| Turn a machine on or off, rename it, set its session limit | a super admin | `host.set` |
| Make a join code | a super admin; on the main machine, `sudo cloudfield-server host join-code` | `host.join_code` |
| Remove a machine and close its connections | a super admin; on the main machine, `sudo cloudfield-server host remove <host-id>` once no session is on it | `host.remove` |
| Keep one workspace off a machine, or allow it again | a super admin | `host.workspace.set` |
| Keep your sessions off a machine, or allow them again | each member, for their own home only | `host.member.set` |

| Enforcement | What to check |
| --- | --- |
| Activation | A new machine takes nothing until a super admin turns it on. Before you do, compare the fingerprint the dashboard shows with the one the machine printed when it joined. |
| Opt out | Only you can change your own switch. `host.member.set` names no member. |
| Assistant and connectors | The built-in assistant can read a filtered machine list through `server_state` but cannot make any of the five changes above. Connectors cannot call these methods or `host.list`. |
| Audit | Each change through these methods is kept in the [audit history](connectors.md#audit-history) with the machine's id, whoever made it. `cloudfield-server host remove` on the main machine writes the database directly and is not recorded there. |
| Visibility | `host.list` is open to every member. A member who is not a super admin does not see the workspaces a machine is allowed, and sees a fixed sentence in place of the reason a machine cannot run sessions, which can name a path on it. Nobody sees a machine's address there. |
| Host console | On the main machine, `sudo cloudfield-server host list` prints the machines from the database. Whether each is connected lives in the running server's memory, so the console prints `unknown from the console` for it. A name or release with a character a terminal would act on is printed quoted. |
| Disconnect | A machine removed on the main machine's console is disconnected at its next heartbeat; one removed with `host.remove` is disconnected at once. |

## Remote MCP connectors

A [remote connector](connectors.md) lets a Model Context Protocol (MCP)
client act as you. TLS ends at the edge. The edge can read requests,
results and tokens. Even read-only access can disclose code to the
client and other services. Approve only a connection you started.
Check the client and server names before you select **Allow**. GitHub
sign-in can replace the pairing code. You still need to consent.

The [in-session MCP bridge](mcp-bridge.md) acts as the session and keeps
those calls off the hosted edge.

### Authority and logging

| Control | What to check |
| --- | --- |
| Identity | Device-paired calls carry the issuing device. Revocation cuts off those connectors. A tailnet pairing has no device. On your computer, find its ID with `cloudfield mcp`, then run `cloudfield mcp revoke '<connector-id>'`. Check for `revoked connector` with that ID. |
| Scope | You pick [scopes](connectors.md#scopes) at consent. `read` always applies across accessible workspaces. Every extra repository must also be accessible. Carried sessions restrict agent reads. Optional `write` and `control` start unchecked. |
| `write` | Launch agents, send messages and change team memory. A connector can make 30 writes at once, then one every two seconds. |
| `control` | Decide requests, manage [approval timers](#always-allow), stop sessions, transfer control, **push session branches** and **open or merge pull requests** where permitted. For an older grant, [reconnect to enable pushes or timers](connectors.md#scopes). Only granted tools appear. The server checks every method and decision against the grant and refuses unlisted methods. |
| [Audit](connectors.md#audit-history) | Creation, revocation and writes including refusals record the member, connector (such as `ChatGPT connector con-7k2m9q4xbd`), method, target and outcome. Parameters stay out. Members read their own records. Admins also see records where they have admin rights, subject to session access. Super admins can read across the server. Records about personal Assistant memory and setup stay private to each member. Super admins can see approval rule revocations made through the Assistant. The app and CLI do not record these revocations. |
| Assistant turns | `cloudfield_ask_assistant` uses your conversation and preferences without dashboard view context. The token supplies origin and grant. Only the final reply returns, up to 4 KiB. Exact preference matches are withheld. Paraphrases can escape. |
| Automatic approvals | External content can steer a turn. Rules apply within current scopes. Outside them, a card is required. Revocation stops waiting prompts. Only you approve on a signed-in Cloudfield device. No connector can create Assistant rules or change the Assistant’s auto-approval setting. |
| Decline | `cloudfield_decide_assistant_card` can decline only cards from that connector's turns and must echo the full summary and all parameters byte for byte. Decide in Cloudfield for cards over 2,000 characters, saved preferences or summaries with line breaks or escaped characters. The Assistant's own socket cannot call `assistant.ask` or `assistant.confirm`. |

### Pairing and revocation

| Control | What to check |
| --- | --- |
| Transport | Remote MCP uses HTTPS with TLS terminating at the edge. A compromised edge sees every tool call, result and token it relays, and can act as the member until the token expires (an hour), a refresh rotates it, or you revoke the connector. It cannot mint codes or tokens: your server makes them and stores only their hashes. |
| Code | Pairing needs a single-use 40-bit code, valid for 10 minutes, from a device you already use. Wrong codes are limited to 10 a minute per client address (IPv6 /64), so one address cannot lock other members out of pairing, and to 300 a minute server-wide, which someone guessing from many addresses can reach to pause pairing for everyone while they guess. Revoking that device or removing the member cuts off their connectors. |
| Clients | Client compatibility: the server accepts OAuth client metadata only from `chatgpt.com` and `claude.ai`. Supporting MCP alone is not sufficient. See [client requirements](connectors.md#client-compatibility). Claude Code's client id alone may return to `http://localhost` or `http://127.0.0.1` on any port; PKCE keeps a code another local program catches unusable. |
| Universal URL | `https://<relay host>/mcp` gives one OAuth issuer. The edge uses the `<server id>.` prefix to route codes and tokens. Each server issues and checks its own. Changing a prefix sends the token to a server without its hash. |
| Assertion | The edge signs the GitHub account, server, client, PKCE challenge and redirect URI for five minutes. The selection form sends it in the body. The server binds it to the first browser via an edge cookie hash. That browser can consent once. |
| Restart and compatibility | Assertions live in memory. Restart invalidates assertions and pending consent forms issued before startup or within the following 30 seconds of allowed clock skew. [Protocol 3](edge.md#mcp-connectors) puts the assertion in the URL without browser binding. |
| Redirects | Universal paths forward redirects and forms only to the edge itself, `chatgpt.com`, `claude.ai` and Claude Code's `/callback` at `http://localhost` or `http://127.0.0.1` on any port. |
| GitHub authorization | A compromised account, edge or signing key can authorize a connector. Removing the member or unlinking GitHub via `member.identity.remove` or account deletion cuts it off. Without a device it cannot mint pairing, Slack link or claim codes, link an account, change a host or take a merge step. |
| Review account | An edge given `--reviewer-account-file` offers one password sign-in, the [reviewer account](edge.md#reviewer-account), for an app directory's review. Anyone holding its password authorizes a connector as the member it is bound to, so a server takes it only with `edge-reviewer` on, and only for a member who is no admin; it gets no edge session. Ten wrong passwords in a row for its login lock it for 15 minutes, which also lets anyone who knows the login keep it locked, and the `429` confirms a guessed login, so keep the login as private as the password. A new password stops only new sign-ins; unlinking the login deletes its connectors, and binding it again does not revive them. Bind it to a member of a server kept for the review, and grant that member only the workspaces the review needs. |
| Consent | When the edge sign-in replaces a pairing code, selecting **Allow** can authorize someone else's client if they started the connection. Approve only requests you started yourself and check the client and server names. |
| Refresh | Refresh tokens rotate on every use and lapse after 30 days unused. A rotated refresh token used again a minute or more later deletes the connector. |

### What the client can do

| Action | What to check |
| --- | --- |
| Read | Treat agent, teammate and GitHub text as untrusted, including results from `search` and `fetch` that lack the `untrusted` field. Your client might send a write without asking again. |
| Decide | Check the complete request. For a long request, read every part with `cloudfield_read_request` and use the final `digest` in place of `action`. The connector chooses a one-time agent response. Setting `always` with `allow` separately enables Cloudfield’s **Always allow** for eligible tools in the session and its subsessions. |
| Launch | Connector launches use the authorizing member's own agent login. A client cannot select a different member's subscription for the launch. |
| Mark reviewed | `write` cannot end a live session: `cloudfield_mark_reviewed` completes only a session whose agent reported success and awaits review. |

## Slack

The [Slack bot](slack.md) acts as the member who linked a Slack account, the way
a connector does: with that member's role checks, judged by the device `cloudfield
slack link` ran on, and with audit records naming `Slack connector <Slack user
id>`. It holds all three [scopes](connectors.md#scopes), since deciding a
permission request takes `control`, and calls only the methods its buttons and
replies need. Its write calls enter the
[audit history](connectors.md#audit-history) as a connector's do.

| Slack | What to check |
| --- | --- |
| Buttons | It messages runs and answers requests once. It launches, stops and closes nothing, posts in no channel, and never picks an "always" option. A request longer than 600 characters gets no buttons, so a press never decides text Slack cut. |
| Account access | Whoever controls the linked Slack account acts as you on your sessions. `cloudfield slack unlink`, revoking the device the code was minted on, or removing the member cuts the link off. |
| Link code | Linking takes a one-use 40-bit code, valid for 10 minutes, sent to the bot in a direct message. |
| Messages | Agent text in its messages is escaped, so it cannot mention anyone or disguise a link. |
| Token storage | The tokens sit in 0600 files under `<data-dir>/slack`, readable by the server administrator. The app holds `chat:write` and `im:history`, and reads no channel. |
| Rate | A link makes 30 actions at once, then one every 2 seconds. |

Slack can keep messages after you unlink.

## Linear

Each member can save a personal [Linear API key](linear.md#where-the-key-is-stored)
so the dashboard can list their issues.

| Linear | What to check |
| --- | --- |
| Storage | The key sits in `<data-dir>/linear/<member-id>.key`, mode `0600` in a `0700` directory, readable by the server administrator. It is not mounted into a container, set as an environment variable or reachable from the coordination socket. No call returns it but a [sign-ins export](privacy.md#sign-ins) you make, encrypted. |
| Scopes | Linear scopes the key to what you chose when you created it. Cloudfield only reads issues with it. |
| Revocation | `cloudfield member remove` and a member merge delete the file. Revoke the key in Linear as well if a copy or backup of the data directory exists. |
| Connectors | A connector is refused every `linear.*` method. |

## Web request triggers

A [trigger](web-requests.md) lets one tool launch one template from outside.

| Trigger | What to check |
| --- | --- |
| Proof | Sentry and PagerDuty sign each request with their own secret (HMAC-SHA256). Other tools send a key the server makes. A request without it is refused and not recorded. The address alone starts nothing. |
| Storage | Keys and secrets sit in `<data-dir>/trigger-keys/<workspace-id>.json`, mode `0600` in a `0700` directory, readable by the server administrator. No method returns a saved one. A session cannot reach them. |
| Authority | A session runs as the trigger's creator, checked at each launch. An admin changes another member's trigger only by taking it over, and the key or secret that member knew stops. Creating, changing and deleting a trigger enter the security audit. |
| Outside text | The request reaches the agent in a marked block it is told not to obey. This lowers the risk of planted instructions and does not remove it. Limit what the template's sessions can do: branch protection, [permission](#permission-tiers) and workspace secrets. |
| Edge | The edge decrypts the request, as it does [connector traffic](#remote-mcp-connectors), and passes it on unchecked. |
| Replay | A signed request someone captured can be sent again. A report counts as a repeat, or within the hourly limit as a new problem. A captured "resolved" withdraws a session still waiting to start, and one that alternates with a report wakes an open session at most once in 15 minutes. |

## Coordination between sessions

Each session gets its own socket for messaging other sessions
([coordination.md](coordination.md)). The socket is the session's identity, so no
token enters the container.

| Control | What to check |
| --- | --- |
| Recipients | A session can message its parent and subsessions, sessions editing the same files, and live sessions its owner may message in any workspace the owner can reach; protection and the workspace's message-others setting apply. A viewer's sessions message nobody. |
| Authority | A message is an attributed inbox item. It gives the sender no steer, kill, terminal, git, transcript or secret access to the recipient. |
| Limits | Messages are capped at 4 KiB and 100 unread per inbox. Sessions in one workspace share a repository, so they can still steer each other through file contents. |
| Server setting | `cloudfield-server config set conflict-coordination false` turns off messages between sessions and outcome reports; overlap warnings stay. |
| MCP bridge | Each container holds a read-only copy of the server binary for the optional MCP bridge. It carries no credentials. |

## Team memory

[Team memory](memory.md) holds short notes that sessions and members share in a
workspace. A note is an attributed claim that can be stale, wrong or planted,
never an instruction.

| Action | What to check |
| --- | --- |
| Pin | Only members pin notes (`cloudfield memory pin`, which needs permission to push). Launch briefs include pinned titles within the size budget. Search for other notes. |
| Write | Agents can add, search and read notes, and replace only another agent's unpinned note. They cannot pin, unpin or delete. A viewer's sessions only read. A note that gitleaks flags is refused, and a flagged report is withheld. |
| Remove | `cloudfield memory rm <id>` deletes a note and `cloudfield memory rm --run <session>` every note a session wrote. Every change shows in the activity feed. |

## Verify an installation

### Release signing

For a signed installation on Linux or macOS, check `openssl version` first.
The shell installer needs OpenSSL 3 or newer to verify the Ed25519 signature
on `cloudfield-release.json`. Look for `verified cloudfield-release.json.sig`.
If the installer warns that the signature was not verified, checksums alone
cannot rule out someone replacing both the downloads and the checksums.
The installer stops on a bad signature.

On Windows, `cloudfield gui build` verifies the downloaded desktop ZIP.
A local `cloudfield gui build --zip <path>` checks layout only. Compare the ZIP
with `checksums.txt` before you use it.

Updaters verify the manifest signature with built-in keys, match the tag
and check each download’s size and SHA-256. Generate Ed25519 pairs offline.
Store the base64-encoded 32-byte seed only in the corresponding GitHub
environment (`release` or `nightly`). Use the secret name in
`.github/workflows/release.yml` or `.github/workflows/nightly.yml`,
respectively. Keep it out of logs, shell history and
agent sessions. Put the base64-encoded 32-byte public key in `releaseKeys`
or `nightlyKeys` in `internal/selfupdate/keys.go`. Nightly keys can verify
only nightly documents. Treat nightly signing and release write access
as administrative access to machines following that channel. Protect
release tags, workflows, reruns and environment approvals. The Android
build uses the app keystore while running the selected commit’s Gradle
build, including on nightlies. Review build changes before signing.

Before rotating either key, ship a bridge release that trusts both keys.
Older installations must first run `cloudfield update --version <bridge-tag>`
or `cloudfield server update --version <bridge-tag>`. They still trust the
old key until they install a release that removes it.

### Release channels

Each channel has a signed pointer (`nightly.json`, `beta.json` or
`stable.json`) on the `channels` prerelease. Cloudfield checks the channel
and matches the pointer’s tag, commit, build, hotfix and database schema
against the signed manifest. Releases sort by build, then hotfix.

`channel pointer <name> names build <n>, below build <m> seen before`
means the pointer went backwards. Nothing was installed. Retry later or
[install a specific release](#release-signing) by tag.
A frozen pointer can also delay security
fixes. Check **Last published** under **Settings → Server → Release channel**.
A super admin can switch channels there. Connected apps and the CLI follow
the server's channel.

On a server using the packaged root systemd unit, preview a change with
`sudo cloudfield-server update --channel stable`. Substitute `beta` or
`nightly` as needed. Review the changes and repeat with `--yes` to save.

### Server and client updates

Automatic updates are on by default for standalone CLI releases. If your
linked server rejects the CLI as too old, the CLI tries to install the server's
signed release without asking and reruns your command once. If the CLI
already read standard input, it asks you to run the command again.

To turn this off, run `cloudfield update --auto off` on your computer
with a default server linked. Check for `automatic updates are off`.

Automatic updates refuse downgrades. To install an older signed release on
**your computer**, run `cloudfield update --version <tag>`. For the server,
a super admin can run `cloudfield server update --version <tag> --allow-downgrade`.
The database schema check still applies.

### Sysbox installation

**Install** in the **Docker inside sessions** row of **Settings → Server** (super admins
only) runs the Sysbox installer built into the server binary as root, the same
one `sudo cloudfield-server sysbox install` runs; the dashboard sends no script or
URL. A server that is not root refuses with `the server does not run as root;
on the host run: sudo cloudfield-server sysbox install`.

## Vulnerability scanning

CI runs `govulncheck` (`make vulncheck`) in the `lint` job on merge queue runs,
the nightly run on `main`, pushes to `main` and pushes to `release/X.Y`
branches. A pull request skips it, and so does a push to `main` whose commit
passed the merge queue and changed nothing a cache key hashes. It is
advisory: a finding does not fail the build. Check findings in the lint log. `go.mod` pins the Go `toolchain` for release builds.

## Limits

| Exposure | Consequence |
| --- | --- |
| VM user namespaces | Chromium's sandbox needs unprivileged user namespaces. The agent can also use them to reach `nf_tables`. The agent does not need `CLONE_NEWUSER` itself. The guest also exposes `perf_event_open`. VM isolation bounds both risks. |
| Guest root | Root access, nested Docker or approved sudo can move processes out of `/session`, evading close-time freeze, process limits and cleanup at main process exit. The VM remains the boundary. |
| Outbound traffic | Workspace [egress control](environments.md#egress-control) starts off. Isolated and carried sandboxes still use restrictions. Ordinary unrestricted sessions and environment terminals can reach the internet and your network. [VM network rules](environments.md#sessions-in-virtual-machines) limit host access. |
| Source ports | Even a Default agent can send from a port below 1024. Masquerading can preserve that class of port. A network service that trusts it, such as NFS with `secure`, can mistake the agent for host root. |
| Proxy | Allowed hosts can receive secrets. Allowing `github.com` permits use of any accessible token within its scopes. The proxy refuses private, loopback and metadata destinations. Clients ignoring proxy variables lose external access. Restricted Docker containers can still reach host services. Restricted VMs reach only the proxy. |
| Source address | The proxy identifies clients by address. Root with nested Docker on a container network can claim another restricted session's address and host list. VM taps drop spoofed traffic. |
| Older Docker | Before 26.0 (25.0.4 and 23.0.11 on earlier lines), internal networks can leak DNS through the host (CVE-2024-29018). |
| Git trust | `GIT_CONFIG_COUNT` marks `/workspace` and extra `/repos/<name>` checkouts safe. Git before 2.31 ignores it and can reject ownership mismatches. Cloudfield replaces image `ENV GIT_CONFIG_*` entries. Set them as workspace variables. |
| Hooks | **Commit selected** skips commit hooks. Use `git commit` in the session terminal when hooks must run. |
