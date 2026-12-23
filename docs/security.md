# Security model

What Cloudfield isolates, what it leaves exposed, and who can see or act on
what. Read it before you run Cloudfield for other people or let someone join
your server.

The Cloudfield server runs on your Linux host and starts every agent in a
sandbox: a Docker container, or with `session-runtime vm` a virtual machine. A
member is a person admitted to the server. Each member has a home directory on
the server and an environment, a long-lived sandbox where they install and sign
in to agent CLIs. A session is one agent task in its own sandbox, with the
launching member's home mounted into it. A workspace is a
repository and its sessions. [Concepts](README.md#concepts) has the full glossary.

## Report a vulnerability

Do not open a public issue for a security problem. Follow
[Security](../CONTRIBUTING.md#security) in CONTRIBUTING.md, and leave live
credentials out of the report.
Email <team@cloudfield.ai> instead.

## At a glance

| Surface | What it protects | What it does not protect |
| --- | --- | --- |
| [Session sandbox](#the-agent-container) | Keeps agents off the host, out of the host Docker daemon and out of other members' homes. Sessions and environments cannot connect to each other. Agents run unprivileged. | A container shares the host's kernel. A session can read and change everything mounted into it: your home, the checkout and the workspace secrets. |
| [Permission tiers](#permission-tiers) | A Default session's `sudo` waits for its owner or an admin of its workspace. Isolated keeps every change outside the checkout inside the session. | Root access runs sudo without asking. Docker inside a Default session gives root in the container without asking. |
| [Always allow](#always-allow) | New Enhanced sessions on your own or a shared account use it by default. A member may change it; a session's own credentials cannot. It ends where its chooser can no longer steer, and every automatic answer is recorded. | With it on, nobody reads an eligible request before the tool runs. A session holding its owner's CLI login or connector token can change the choice as them. |
| [Egress control](environments.md#egress-control) | Off by default. When on, a workspace's sessions reach only its listed hosts, through the server's proxy, and never a private, loopback or metadata address. | An allowed host receives whatever the agent sends: with `github.com` allowed, the launcher's gh token can push anywhere it can write. Sessions still reach the server host. |
| [Member home and environment](#the-agent-container) | Your home is mounted only into your own environment and your own sessions. | Every session you launch can read and replace your agent logins and gh token, and sign with your commit signing key. |
| [Who can act on a session](#who-can-see-and-act-on-a-session) | Viewers can only watch. Every action is attributed on the workspace timeline. | By default every collaborator can type into, message and kill your sessions, which hold your home. |
| [Account sharing](#account-sharing) | A recipient's session gets your agent login, not your home. | The recipient's session can copy, overwrite or log out your login. A copied refresh token outlives a revoke. An `omp` share is as broad as sharing your home. |
| [GitHub credentials](#github-credentials-and-signing-keys) | The gh token stays in your home and the private signing key on the server, out of the database and out of saved images. Sessions sign through an agent and cannot copy the key. No call returns the token but a [sign-ins export](privacy.md#sign-ins) you make, encrypted. | Any of your sessions can act as you on GitHub within the token's scopes, including registering a signing key of its own. |
| [Workspace secrets](#workspace-secrets) | Hidden in settings, never returned by the API, masked in setup script output. | Every process in every session of the workspace reads them, and anyone who can launch or message a session can make it print one. |
| [Assistant](#the-assistant) | Its own sandbox, home and sign-in, which your sessions and account share recipients cannot see or change. Launching, messaging and stopping sessions and saving the environment wait for your click. | A prompt that steers it can redirect the rest of its running session. Starting it needs the vendor's sign-in service. Auto-approve removes the click, and an approval rule removes it for one kind of action. |
| [Remote development and browser companion](#remote-development-and-browser-isolation) | Terminals, the app browser and captures need permission to steer the session. Chromium mounts none of your files. | Pages and captures can contain secrets. Anyone who can view the session can read a retained capture. |
| [Workspace mirrors](#workspace-source-mirrors) | Nobody can push to a mirrored base. A failed refresh blocks the launch instead of using stale code. | The configuring admin's gh token or the deploy key sits on the server, readable by the server administrator. |
| [Dashboard gateways](#the-dashboard-gateways) | `cfd gui` listens on loopback with a per-process token. The server's dashboard is tailnet-only HTTPS with per-request identity. | Any process on the server host that connects to the host's own tailnet address is served as the node's owner. |
| [Dictation](#dictation) | The speech-to-text engine runs in a sandbox with no network and a memory cap, as an unprivileged user, reachable only through a Unix socket in a `0700` directory. Only members call it, never connectors, one clip at a time. Audio stays in memory. | The engine and model are third-party binaries, checked only against pinned SHA-256 sums. |
| [Push notifications](#push-notifications) | The server posts only to public HTTPS endpoints, and the payload is encrypted to your browser. | A notice shows run text (title and reason) on your device. |
| [Agent configuration and Files](#agent-configuration-and-files) | `cfd config push` skips credential files and leaves out files with secrets. Files will not show a known credential file. | Files acts on your whole home. A credential under an unrecognized name is not locked. |
| [SSH into a session and port forwarding](#ssh-into-a-session) | Same admission as a session shell. Forwards reach only the session's own loopback. | Sessions are not recorded. Attaching an editor lets the session's agent reach your computer through the editor. |
| [Hosts](#hosts) | A machine joins only with a single-use code printed by root on the server, after proving its key. It pins the server's key, signs in as a reserved user no member can use, and reaches only its heartbeat and report calls. | Whoever is root on a host holds its key. Compare its fingerprint before turning it on. |
| [Edge](#edge-remote-access) | SSH stays end to end. The server decides membership: only an invited GitHub account becomes a member. | A taken-over GitHub account or edge reaches the server as that member. The edge sees connection metadata. |
| [Connectors](#chatgpt-and-claude-connectors) | A connector acts as one member through the tools of the scopes they granted, with that member's permissions. | TLS ends at the edge, so a compromised edge sees connector traffic and tokens. A GitHub sign-in at the edge authorizes one without a code. |
| [Linear](#linear) | Each member's personal Linear API key stays in a `0600` file on the server, outside the database, and never reaches a container or an agent. Each member's methods use only their own key. No call returns it but a [sign-ins export](privacy.md#sign-ins) you make, encrypted. | The key has the access you gave it in Linear, usually your whole Linear workspace, and the server administrator can read it. Removing a member deletes the file but does not revoke the key in Linear. |
| [Slack](#slack) | The bot connects out to Slack and acts as one linked member: it messages runs and answers requests once, with that member's permissions. | Whoever controls the linked Slack account acts as you on your sessions. Slack keeps the messages it was sent. |
| [Coordination](#coordination-between-sessions) | Sessions message only allowed peers in their workspace. A message grants no control. | Sessions in one workspace share a repository and can influence each other through files. |
| [Team memory](#team-memory) | Only members pin notes into briefs. Notes with secrets are refused. Agents cannot delete. | A note can be wrong or planted. It is data, never an instruction. |
| [Sysbox](#the-agent-container) | Docker inside a session without the host socket. Container root maps to an unprivileged host user. | Installing it from the dashboard runs a root script on the host. |
| [Release signing](#release-signing) | Updaters install only binaries listed in a signed manifest for that exact tag. | `cfd gui build --zip` checks only the app layout of a local zip. |
| [Self-update](#server-and-client-updates) | Only signed `v*` releases of `3xDevOps/cloudfield`. A failed download replaces nothing. | A super admin chooses which release the server runs. |
| [Vulnerability scanning](#vulnerability-scanning) | `govulncheck` scans each change in the merge queue, and `main` nightly; pull requests skip it. | It is advisory: a finding does not fail the build. |

## The agent container

The container is the only isolation boundary. It is not a VM: every session
shares the host's kernel, and Cloudfield builds no second boundary inside it.

With `session-runtime vm`, the boundary is a Cloud Hypervisor virtual machine
with its own kernel instead
([Sessions in virtual machines](environments.md#sessions-in-virtual-machines)
has its network rules). Cloud Hypervisor and the host services a VM uses,
such as its file service and `virtiofsd`, run
on the host with capabilities that read and write any file they can see,
so a flaw in any of them reaches the host. The guest
kernel is hardened to keep an unprivileged
agent from reaching root inside the VM without the sudo gate, and the one
remaining `virtiofsd` share (a checkout not yet on a VM disk) cannot carry a
device node or a file-capability binary to the host. Their systemd unit
limits what a flaw in them reaches:

- `NoNewPrivileges=yes`, `ProtectSystem=strict`, `ProtectKernelTunables=yes`,
  `ProtectKernelModules=yes`, `ProtectKernelLogs=yes`,
  `ProtectControlGroups=yes` and `ProtectClock=yes`. It opens no device but
  `/dev/kvm`, `/dev/net/tun` and the standard pseudo devices
  (`DevicePolicy=closed`), and has no netlink
  (`RestrictAddressFamilies=AF_UNIX AF_INET`). It also gets `ProtectHome=yes`,
  which hides `/home`, `/root` and `/run/user`, unless the data directory or
  the guest kernel lives under one of those (a server run from a home
  directory), since that setting hides a path past every bind.
- A tmpfs hides the whole data directory, so the database and every other
  VM's disks and files are gone from the unit, except, on systemd before
  257, between two units that a server older than this release started
  (see the unit id below). Only the paths this VM needs
  are bound back, writable only where it writes: its own directory, its state
  disk, each checkout's directory, the home and shares the session mounts,
  and the directories of the sockets forwarded into it, those read-only. Its
  disks reach their base images through hard links inside those directories,
  so the image store itself is never exposed; those links, the helper disk
  and the launch file (`launch.json`) are bound read-only inside the
  writable directories, so the unit cannot rewrite them to reach another
  VM's disks or the database on its next boot. The record the server reads
  for each VM, its disks, mounts, user, command and resources, is
  `<data dir>/vm/.records/<key>.json`, outside every VM's directory. The
  `vm.json` in the VM's directory is a copy for an earlier release after a
  downgrade, which this release writes and never reads. The server writes
  the record and launch files through a temporary file outside every VM's
  directory. Only regular files with the names the server gives them,
  `program-<n>.img` and `<disk>.<base id>.base`, are bound as such links. The
  server builds the list of bound paths from the VM's record, at a wake as at
  a boot, waits for the VM's last unit to be gone, and checks each path before
  the unit starts; a launch that fails the check names the path.
- Its capability bounding set is `CAP_CHOWN`, `CAP_DAC_OVERRIDE`,
  `CAP_FOWNER` and `CAP_FSETID` for the file service, plus `CAP_NET_ADMIN`,
  with which Cloud Hypervisor makes the VM's tap, when it has a network.
  The unit starts as root with `CAP_SETUID`, `CAP_SETGID` and `CAP_SETPCAP`
  too, and a VM with a virtio-fs share with `CAP_SYS_ADMIN` for the mount
  and `virtiofsd`. Once `virtiofsd` runs, and before Cloud Hypervisor and
  the file service start, the monitor drops those four and takes the VM's
  unit id as its uid and gid, with no supplementary groups; Cloud
  Hypervisor gets the capabilities it keeps as ambient ones. `virtiofsd`
  stays root, in PID, mount and network namespaces of its own.
- Each VM has its own unit id, kept as `unit_id` in its record from its
  first launch, in the range `1879048192`-`2147352575`
  (`0x70000000`-`0x7FFDFFFF`): above systemd's container range and below
  its foreign range, which systemd gives to no user or service. The server
  gives the lowest id no other VM holds and that `getent passwd` and
  `getent group` do not name, so a user or group from LDAP or SSSD is
  skipped too; when every id is taken the launch fails naming the range.
  Each launch asks `getent` again, and a VM whose id a user or group has
  taken since gets a new one. A VM whose record an earlier release rewrote
  without its id, or whose record was refused (below), keeps the id its
  `launch.json` names from other VMs. A
  launch fails when the record's id is outside the range or another VM's
  record holds it too, naming the id, or when another VM's record cannot
  be read, naming that VM. A VM launched or woken by a server still
  running after its binary was replaced fails until that server restarts.
  A session whose launch failed then stays failed; launch a new one with
  `cfd session` after the restart. A sleeping session whose wake
  failed then stays asleep; `cfd resume <session-id>` wakes it after
  the restart. A VM's `/proc` lists only the processes it may trace
  (`ProtectProc=invisible`). Not being root, it cannot grow a disk image
  into the blocks ext4 reserves for root.
- After an update to this release, a VM session runs as its unit id from
  its next boot or wake; a session already running keeps the unit it was
  started with, as root, until then; on systemd before 257 such units are
  not kept apart from each other as units with ids are. A session moves
  over when it sleeps and wakes, which an idle session does after
  `--run-sleep-after` ([Sessions in
  VMs](failure-handling.md#sessions-in-vms)), or when you close and resume
  it: `cfd close <session-id> --outcome <merged|abandoned>`, then
  `cfd resume <session-id>`. A server restart does not move it. On
  the host, this lists the units still running as root:

  ```sh
  ps -eo uid=,unit=,comm= | awk '$1 == 0 && $2 ~ /^aether-vm-/ && $3 == "cloud-hyperviso" {print $2}'
  ```

  The disks, links and records in a VM's directory stay owned by root, in
  every VM, not only earlier ones: the unit reads and writes them through
  `CAP_DAC_OVERRIDE`, and no other VM's unit can reach that directory, so
  their owner changes nothing and nothing is migrated.
- After an update to this release, the server copies each VM's `vm.json`
  to `.records/<key>.json` the first time it reads it. For a VM that
  launched, it first checks the record against `launch.json`, which a unit
  cannot change. A record that names a key, unit id, host path, disk, base
  image, processor count, memory size or network that the VM's last launch
  did not have is not copied, nor is a link, a pipe, a file over 16 MiB or
  one that does not decode in its place. The VM is then listed as partial,
  and its start and wake fail with the reason:

  ```
  vm runtime: VM <key>: the vm.json an earlier release kept in its directory is refused: it names <what>, which its last launch (launch.json) did not; delete its session (cloudfield delete <session-id>) to remove the VM: record refused
  ```

  A VM last launched by v0.8.7-beta.14 or earlier has no bound paths in its
  `launch.json` and is refused the same way. The fields a launch does not
  show are copied as they are: what runs in the guest and as whom, the
  processor quota, process limit and lifetime, the cache pool and the
  VM's own state.
- It runs native system calls only (`SystemCallArchitectures=native`) and
  is refused, with `EPERM`, the calls none of its processes make:
  `open_by_handle_at`, `ptrace`, `process_vm_readv`, `process_vm_writev`,
  `pidfd_getfd`, `perf_event_open` and `bpf`.
- It has its own System V IPC and POSIX message queues (`PrivateIPC=yes`),
  an empty `/dev/shm`, and an empty read-only `/run` into which the
  directory of a socket forwarded into the VM is bound back read-only. Its
  `/tmp` and `/var/tmp` are empty and read-only too; a path the VM needs
  under them, and the monitor binary, are bound back. On
  systemd 257 and later it also has its own PID namespace
  (`PrivatePIDs=yes`); the server reads the running manager's version with
  `systemctl show --property=Version --value` at each launch.
- A VM with a virtio-fs share may hold 1,000,000 open files
  (`LimitNOFILE=1000000`): `virtiofsd` holds one for each file the guest
  has looked up in the share.
- What it does not stop: with `CAP_DAC_OVERRIDE` it reads the host outside
  the data directory, outside `/home`, `/root`, `/run`, `/tmp` and
  `/var/tmp`.
  `CAP_NET_ADMIN` still lets
  a compromised Cloud Hypervisor change host interfaces and routes through
  `ioctl`. A mount of one file inside a directory, as an Isolated session's
  own login, makes that whole directory writable to the unit; the file
  service still serves the session only that file.

The bullets below on Docker, Sysbox and networks
describe Docker mode; what a session is given, after them, applies to both.

Every disk a VM gets names its format to Cloud Hypervisor, so nothing guesses
a format from bytes a guest wrote. Raw disks - data, state, an empty cache -
are attached with backing files off. The qcow2 disks - a root disk, a cache
disk over the member's newest cache, a checkout's disk and the browser's
disk - are made only by the server, with `qemu-img create -F raw -u` over a
read-only base. Their header pins the base's format to raw, and Cloud
Hypervisor reads a backing file in the format the header names, so a base a
session wrote, such as a saved environment or a member's newest cache, reads
as plain bytes even when it starts like a qcow2 header that names a host
file. A guest writes only the data of its qcow2 disk, never its header. A
member's cache pool serves only that member's sessions, and Save
environment and cache promotion write a qcow2 disk's data into a raw copy
of the base the server recorded, never into the backing file its header
names.

A session VM keeps its agent's databases on the session's state disk,
`<data dir>/scheduler/vm-databases/<session id>/disk.img`
([harnesses.md](harnesses.md#agents-in-session-vms)). The disk outlives the
session's VMs: it stays when the session ends and goes when the session is
deleted (`cloudfield delete <session-id>`), or at the hourly sweep once the
session no longer exists. A carried session's starts have a state disk of
their own, `<data dir>/scheduler/vm-databases/<session id>.carried/disk.img`,
which goes when the carried session's sandbox does; an ordinary start never
mounts it, and a carried start never mounts the ordinary one. Each disk's directory is mode `0700` and belongs to the
server's user; a VM's unit is given only its own session's disk. For
Copilot and Antigravity the disk also holds copies of the home's login
files that harnesses.md lists, copied in at every cold start. The guest
removes those copies, as the session's user, before every power-off and
when a running VM is destroyed. A VM destroyed while it is paused, asleep
in memory or saved to disk, or not answering, or killed with its host,
leaves them on the disk until the session's next boot, which copies them
again or removes them, or until the session is deleted.

- Agents run as uid `1000`, or as an image's own non-root user. What they may
  do as root depends on the session's [permission tier](#permission-tiers).
  Treat root in a session as able to do anything its sandbox can reach.
- A session is never `--privileged` and never gets the host Docker socket. With
  [Sysbox](environments.md#docker-inside-sessions) installed, runs and
  environments get their own Docker daemon, and root in the container maps to
  an unprivileged host user. Without Sysbox a session has no Docker.
- A Root access or Default session's checkout is created with its own copy of
  the repository's git objects; an Isolated session shares them read-only,
  except on a server that is not root, where it gets its own copy too.
  The copy costs disk per such session.
- Sessions and environments start on `aether-agents`, a Docker bridge network the
  server creates with inter-container traffic off
  (`com.docker.network.bridge.enable_icc=false`). They reach the host and the
  internet but not each other. To set its subnet or MTU, create it yourself
  with that option before the first launch; a launch fails on a network of
  that name without it.
- A session of a workspace with [egress control](environments.md#egress-control)
  on starts on `aether-egress` instead: the same, but `--internal`, so its one
  way out is the server's egress proxy on the network's gateway.
- The packaged systemd unit runs the server as root. Docker socket access
  is root-equivalent anyway, and root lets the server hand homes and
  checkouts to the agent's user. An unprivileged server runs every container
  as its own uid and gid, the only owner it can hand files to.

What a session sandbox is given decides what it can do:

```mermaid
flowchart LR
  home["Launcher's home on the server"] -- "read-write as $HOME" --> run["Session sandbox (agent is uid 1000)"]
  checkout["Session checkout"] -- "mounted at /workspace" --> run
  secrets["Workspace variables and secrets"] -- "environment variables" --> run
  coord["Session's coordination socket"] -- "mounted" --> run
  run -- "outbound network" --> net["Internet and your network"]
```

Your home is mounted only into your environment and the sessions you launch; an
[account share](#account-sharing) is the one exception. Your git name and
email (set with `cfd member git`) are the author and committer in those
sessions, and `/run/aether/co-authors` holds a `Co-authored-by: Name <email>` line
for each other member who messaged or typed into the session.

> [!WARNING]
> If you run agents you do not trust, put the server's `--data-dir` on a
> filesystem mounted `nosuid,nodev`. Docker has no per-mount switch for this,
> so otherwise root in a session or environment can plant a setuid binary through
> a writable mount and have it survive on the host.

The server runs every git whose repository, git folder or work tree is a
session checkout, its history store or a scratch folder made from them (the
snapshot watch, change counts, live patch, file diff, evidence capture, the
session-end commit and the publish of its branch) in a confined view of
that one checkout: its own mount, PID and IPC namespaces with no network,
where git is the only process it sees and the mount namespace's root holds
only the checkout read-only but for its `.git/objects` (read-write to the
git that creates the checkout, before the session starts), the checkout's
history store and the command's scratch folders read-write, the object
folders they borrow read-only (the checkout reader, and the workspace
repository's for evidence, for the session-end commit and for a history
whose checkout is removed), git with its loader and libraries, `/dev/null`
and `/dev/urandom`. Git reads the checkout's objects only through the
checkout reader, `checkouts/<run-id>.diffsnap/checked-objects/objects/`:
before each read the server brings it up to date with the checkout's loose
objects and complete packs, each opened without following a link and only
when it is a regular file. No object from the checkout is visible to git
until it is named by its content: a loose object is copied once its
content hashes to its name, and a pack is linked from the workspace
repository when that holds a pack of the same bytes, or else indexed again
with `git index-pack` from the open file into a quarantine; the checkout's
own `.idx`, `.rev` and `.bitmap` are never read. `git fsck` then checks
each object's format, not that the objects it names exist
([failure-handling.md](failure-handling.md)).
A git that reads the checkout's work tree borrows only
the checkout reader and the command's scratch folders: the
session-end commit stages there and moves the tree it wrote, as a pack, to
the repository that borrows the workspace repository's objects and makes the
commit. A read of a checkout whose history borrows the workspace
repository's objects is refused. Each folder of the checkout is mounted so
that opening a path through a link in it fails with `ELOOP`, while git
still reads the link itself, so a link in the checkout is staged as a link.
The checkout reader is read-write where the view borrows it, so git
refreshes the time of an object the checkout holds rather than write a copy
into the history store. Both mounts need Linux 5.14, so the view
staging git runs in (`git-view`, on by default) needs Linux 5.14 or newer.
On an older kernel the server does not start, and its error ends: "the view
staging git runs in needs Linux 5.14 or newer; this host runs Linux
<release>. Update the kernel to Linux 5.14 or newer, or turn the view off
with `sudo cloudfield-server config set git-view false`; the server then
runs staging git without a view." In a view, git runs with
`no_new_privs` and no capability but `CAP_DAC_READ_SEARCH` and
`CAP_FOWNER`, gets `EPERM` from `open_by_handle_at`, `name_to_handle_at`,
`ptrace`, `process_vm_readv`, `process_vm_writev`, `pidfd_open`,
`pidfd_getfd`, `pidfd_send_signal`, `keyctl`, `add_key` and `request_key`,
and reads no system or user git configuration. A git outside any view
reads objects a view's git wrote only as a pack it indexes itself. The session-end commit object is
written outside a view, from the tree and parents git wrote in one, because
`ssh-keygen` signs it; the pack, branch and index it adds to the checkout's
`.git` are written by the server through handles that follow no link.
For a checkout on the server, before the session-end commit, a publish
of the session's branch or an evidence capture moves a ref, the server
indexes the objects the new commit reaches (for a capture, its tree) by
their content into a scratch repository that borrows only the workspace
repository's objects. There it lists every object the commit reaches that
what the session was given does not: the fork point, the tips of the
workspace repository's refs the session holds with content that hashes to
their ids and, for a publish, the branch's tip. Each listed object must
have come from the session as bytes the server indexed, be in the
session's own objects with content that hashes to its id, or, for the
commit, be what the file or link the index names it for hashes to. A
folder's tree counts when every entry it lists does. Otherwise the server refuses with `session <id> names
object <id>, which it does not hold under that id`, and no ref moves. A
view that cannot be set up refuses the command with the step that failed,
for example `git view: bind <path>: <error>`; it is never run again without
one. The server starts git in a view of its checkouts folder at startup, before it
opens or migrates the database, and does not start when that fails, so an update that cannot set it up rolls
back. Each view copies the host's mounts as it starts, so on a host with
more than 3,000 mounts every start logs `serve: this host has <n> mounts`. A
server that does not run as root, or runs in a container whose profile
forbids mounts, cannot set up a view and needs
`cfd-server config set git-view false` (`cloudfield-server` where
`cfd-server` is not found). With it off, staging git
is no longer limited to the checkout's own objects, every start logs
`staging git is not confined` and `cfd-server status` says so.
A session VM's git service runs its git the same way inside the VM.
The check at a session's end for work a commit cannot carry runs git over
files the session controls, so it gets a minute: its git is then killed,
inside a VM too, and the checkout is kept
([A kept checkout](failure-handling.md#a-kept-checkout)).

## Permission tiers

Every session has a permission tier. Pick it under **Guardrails** in **New
session** (**Isolated**, **Default** or **Root access**), which remembers your
last choice, or with
`cfd session --permission root|default|isolated`. The assistant and
connectors launch at the tier they pass as `permission`, or else at your saved
tier, as the launch form preselects it. Everything else launches at Default:
the CLI without the flag and Slack. A subsession gets its parent's tier. Any
member who may launch a session may pick any tier.

| | Root access | Default | Isolated |
| --- | --- | --- | --- |
| `sudo` | Sessions without asking | [Asks you first](#sudo-in-a-default-session) | Refused |
| Your home and tool caches | Read-write | Read-write | A throwaway copy |
| Network | As the workspace allows | As the workspace allows | The agents' own hosts |
| Docker inside the session | With Sysbox | With Sysbox | None |
| Messages to other sessions, team memory notes | Yes | Yes | Refused |

- A tier governs `sudo`, the container and the network, never the agent's own
  permission prompts. Those follow the agent's launch flags or Enhanced mode
  ([Modes](harnesses.md#modes-and-what-the-session-container-does)), which no
  tier sets, and an agent can still ask for checks it never skips
  ([Permissions and input](enhanced-sessions.md#permissions-and-input)).
  [Always allow](#always-allow) answers eligible tool requests in Enhanced
  sessions, at any tier. It defaults on for new sessions on your own or a
  shared account unless you chose Ask, including after account fallback.
  Existing sessions retain their behavior.
- In every tier the agent runs as uid `1000`, or as the image's own user when
  that is not root. An image whose user is root, such as an environment you
  saved, still runs as `1000:1000`, with your home at `/root` so paths saved
  in it keep working. The server hands your home and the checkout to that uid
  before each container starts, and gives the uid a passwd entry whose home
  is `/root`: git, `ssh` and `ssh-keygen` refuse to run without one, and
  `ssh` reads `~/.ssh` from it rather than `$HOME`.
- Every container of yours mounts the same home, so root in one session can
  take it from all of them. The start step links
  `/etc/tmpfiles.d/provision.conf` to `/dev/null`, replacing any the image
  ships: without that, installing a package that pulls in systemd
  (Playwright's `--with-deps` browser libraries do) runs
  `systemd-tmpfiles --create`, whose Ubuntu `provision.conf` hands `/root` to
  root. A container started before your server had this change gets the link
  at its next start. If root changes the home's owner or removes its owner
  permissions anyway, every agent on it loses its login and its executables
  until the server gives the home back. It restores the home directory's
  owner and the owner's `rwx`, not files inside it, when an Enhanced agent
  next starts or restarts, with the notice **Home restored**; each new
  container's start hands the whole home back.
- Default and Isolated sessions get Docker's `no-new-privileges`, so no setuid
  binary raises the agent.
- A Root access run and your environment terminal get a sudoers entry for
  their uid before anything else starts in them.
- Docker inside a Default session puts the agent in the daemon's group, so it can
  reach root inside the container through Docker without asking. With Sysbox
  that root maps to an unprivileged host user.
- An Enhanced session's adapter runs under a
  [keeper](enhanced-sessions.md#restarts-and-failures) that outlives server
  restarts. The keeper and the server's bridge to it, which in a session VM
  is the VM's helper (PID 1), run as root and cannot
  be traced, and their socket sits in a root-only directory under
  `/run/aether-acp`, so the agent's user cannot read the conversation's
  stream, inject into it or take it over. The adapter itself runs as the
  agent's user. The agent's group can read the status of the keeper's exec
  and stop it, which ends only its own agent, so that a server build without
  keepers can still stop a keeper after a rollback. Root in the container can
  reach the keeper: in a Root access session, or a Default session with
  Docker, that boundary is the tier's.
- In every tier the session's checkout and session branch are its result. Sessions
  launched before tiers existed show as Root access.

An Isolated session mounts your home and `/aether-cache` as overlays: the agent
reads them as they are, and its writes land in the session's scratch directory,
which is deleted with the container. Changes made to your home elsewhere while
it runs may not show inside it. Its network reaches only the agent hosts in the
[egress list](environments.md#egress-control), through the egress proxy, and
everything else is refused with
`cloudfield: egress to <host> denied; an isolated session reaches only the agents' own hosts`.
`sudo` fails with `sudo: an isolated session cannot run commands as root`, in the
workspace setup script too, which then fails the launch. `cloudfield-internal
send`, `ask`, `reply` and `memory add` fail with
`<method>: an isolated session cannot message other sessions or write team memory`.

Two things in an Isolated session still reach outside it:

- Your agent's login file stays mounted read-write from your home. Claude
  Code and Codex replace the refresh token whenever they refresh, so a
  refresh kept only in the copy would leave your real login revoked. A login
  that is a whole directory, such as oh-my-pi's `~/.omp/agent`, stays in the
  copy, so its refreshes are lost with the session. On another member's shared
  account such a login cannot stay in a copy, so the launch fails with
  `scheduler: an isolated session cannot use another member's omp login: ~/.omp/agent is a whole directory the session could change for their later sessions; launch it at Default, or on your own account`.
- The session can read your gh token and sign with your commit signing key. With
  GitHub unreachable it cannot use the token, and a signature only covers
  commits in its own checkout.

### Sudo in a Default session

A Default session's `sudo` is Cloudfield's shim at `/usr/local/bin/sudo`, ahead
of the image's on `PATH`. Docker's `no-new-privileges` stops the image's own:
`/usr/bin/sudo` fails with `sudo: The "no new privileges" flag is set, which
prevents sudo from running as root.`

The shim sends the command to the server and waits. The session shows **Needs
you** with `Run as root in <directory>: <command>` wherever permission requests show: the
session's **Needs you** panel, the Needs you list, push and Slack notifications,
`cfd answer` and the connectors' `aether_decide_approval`. The command text
is the agent's: read it before you allow it.

- Only the session's owner or an admin of its workspace may allow it, because root in the
  container acts on the owner's home and credentials. Anyone who can steer the
  session may deny it. Anyone else gets `run.input.respond: permission denied:
  allowing a command to run as root requires the session's owner or an admin`.
- Allowed, the command runs once as root (with `-u <user>`, as that user) in
  the session's sandbox, with the same arguments, the shim's working directory,
  the container's environment with sudo's fixed `PATH`
  (`/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin`, never the
  agent-writable `~/.local/bin`) and up to 1 MiB of piped standard input. A
  terminal's input is not sent, so a command that prompts reads end of input:
  pass `-y`. The shim prints the output and exits with the command's status.
- Denied, the shim prints `sudo: <member> denied this command` and exits 1.
  Unanswered after 10 minutes, it prints `sudo: nobody allowed this command
  within 10 minutes` and exits 1. Each decision is a timeline note naming who
  decided and the command.
- When the shim goes away (the agent's tool timed out, Ctrl-C), a waiting
  request is withdrawn and a running command's process group is killed.
  Processes a command leaves behind when it ends by itself keep running.
- Closing or stopping the session hides a waiting request. A decision sent
  for it from the moment the close or stop begins is refused with `session
  <id> is closing, so its sudo request cannot be answered` (`closed` or
  `being stopped` in place of `closing`), and the command does not run. A
  resume that thaws the same agent within the 10 minutes shows it again.
  A close that stops the sandbox (a VM, or an Enhanced session's container)
  ends the processes that asked, so a resume withdraws the request: the
  shim, if still connected, prints `sudo: the session was relaunched, so
  this command's request was withdrawn`. An account move that replaces the
  sandbox withdraws it with `sudo: the session moved to another account's
  sandbox, so this command's request was withdrawn`.
- A request belongs to the sandbox whose processes asked. When an
  [idle sleep](failure-handling.md#idle-sleep) stops the sandbox, when a
  wake that failed stops it again, when low disk space deletes a sleeping
  VM's saved memory, when a wake starts it again from its disk, or when an
  account move replaces it, a command from before then neither waits nor
  runs, even during the workspace setup script: `sudo: the session's
  sandbox stopped since this command asked, so its request was withdrawn`.
  A sleep or wake that keeps the sandbox's processes, and a stop that
  fails, keep their requests.
- The shim accepts `sudo [-u user] [-E] [-H] [-n] [--] command [args...]`.
  `-E` and `-H` change nothing. `-n` fails instead of asking, with `sudo: a
  person must allow this command; -n cannot wait for one`. Any other flag
  fails, for example `sudo: -i is not supported in a Cloudfield Default session`.
- While the workspace [setup script](environments.md#setup-script) runs,
  before the agent starts, `sudo` runs without asking: an admin wrote the
  script.

### Always allow

[Always allow](enhanced-sessions.md#always-allow) answers eligible ACP tool
requests in a new Enhanced session on your own or a shared account by default,
including after account fallback. The launcher's setting decides. If you
share an account, your **Ask me** choice does not apply to sessions your
teammates launch on it.

**Ask me** leaves tool requests sent to Cloudfield for you to answer. Agents
keep their native permission bypass and can act without sending a request.
Existing sessions keep their recorded behavior.

Custom command definitions receive no implicit Enhanced answer. A tool
request can come from an agent following instructions in a file or message.
With Always allow, Cloudfield can approve that request even when an agent’s
own rule asked for confirmation. The [permission tier](#permission-tiers)
still applies. Use **Ask me** when you need to review such requests.

- **Who.** Turning a session on, by a card answer or `run.auto_allow.set`,
  needs the right to steer it with nobody else holding its control; a launch
  that chooses it, permission to launch. A member's setting needs permission
  to launch and covers only sessions they launched and still own.
- **Not an agent.** A session's own tools, MCP tools, hooks and
  `cloudfield-internal` reach the server through the session's coordination
  socket, which serves none of these calls. `child.start` refuses
  `permission_prompts`, and the assistant is refused. A connector turns it
  on only with an answer or a launch, each needing its `control` scope, and
  cannot change the member setting
  ([Always allow](local-gateway.md#always-allow)).
- **When it answers.** Each request is decided as it arrives, an implicit
  default as much as an explicit choice: only while the member whose choice
  decides may still steer that session and nobody else holds its control.
  Cloudfield uses only an unambiguous `allow_once` for a known ACP tool kind;
  sudo, plans, questions and uncertain requests still need a person. If
  the chooser loses the right to steer, the choice ends permanently
  ([When the chooser can no longer steer](enhanced-sessions.md#when-the-chooser-can-no-longer-steer)).
- **The record.** Each automatic answer is a timeline note; no note, no
  answer. Each choice the server ends, each change of a session's own choice
  (not of the subsession choices it removes) and of a member's setting, on
  each running session the setting covers, is a note written after the
  change is saved, so a failed note does not undo it. The calls are also in
  the [audit history](connectors.md#audit-history) unless its write fails.

What it does not protect:

- A session that can act as its owner can turn it on for its own requests.
  Your sessions hold your home: a `cloudfield` CLI login or a connector token
  an agent finds there is yours, and the server cannot tell its call from one
  you made. With a CLI login it can also export your sign-ins with a
  passphrase it picks, your Linear key and added Claude Code logins included,
  and import a login of its own into your login places
  ([privacy.md](privacy.md#sign-ins)). Keep CLI logins and connector tokens
  out of the homes and workspace secrets your sessions mount.
- Any program on a tailnet device the server knows as yours, including
  another OS user's or a background program on a shared, untagged machine,
  is you to the server too: it can turn always allow on and export your
  sign-ins. Tag a machine you share
  ([networking.md](networking.md#what-an-attacker-can-and-cannot-do)), or do
  not share the device you sign in from.
- A device admitted as you through an edge is you too, and can export your
  sign-ins, your Linear key included. After
  losing a device, revoke it on the server and the edge
  ([edge.md](edge.md#revoking-access)), then rotate your Linear key and the
  API keys and GitHub token an export carries.
- The server cannot tell the dashboard `cfd gui` serves from the CLI
  on the same device, so "only from the dashboard" for the member setting is
  kept by the CLI offering no command for it, not enforced against that
  device's login.
- With it on, nobody reads a request it answers before the tool runs. The session sandbox
  and the permission tier are what bound it
  ([The agent container](#the-agent-container)).
- A right to steer taken and given back by editing the server's database
  directly is not seen, so the choice is not ended: a host operator with
  shell access is outside this rule.

## Who can see and act on a session

A member acts only in workspaces they own or were granted
([workspace access](teams.md#workspace-access)). A workspace a member cannot
reach does not exist for them: it is absent from lists, counts, events and
search, and a request naming it gets the same `not found` as one that never
existed. Enforcement is on the server; the dashboard only mirrors it.

In a workspace they reach, the default role, collaborator, can view, steer (type
into the terminal, message, approve, pause) and kill every other member's
session. A viewer can only watch ([roles](teams.md#roles)). A session's sandbox mounts its launcher's home,
so steering someone's session acts with their home, gh login and signing key. A
handoff (`cfd handoff`) changes the owner but not the home.

To narrow it, `cfd workspace settings --message-others admins-only` limits
messaging, steering and killing others' sessions to owners and admins. `cfd
protect <session>` does the same for one session; `cfd unprotect <session>` lifts it.

Development terminals, the app browser, captures and SSH into a session need
permission to steer it even to read, because the app browser can already be
signed in. Role changes reach open connections within seconds: a write attach
that loses that permission drops to read-only.

## Account sharing

Sharing your agent account lets another member session tasks on your agent
subscription. Turn on their switch under **Uses my logins** in **Members**
(**Can use my agent logins** in a narrow window), or run `cfd account share
<member-id>`; turn it off again, or run `cfd
account revoke <member-id>`, to revoke. The other member picks your account in
**New session** under **Account**, the avatar after the agent logos, or with
`cfd session --account <your-member-id>`. They stay the session's owner; usage and cost count against your
account. Their agents can use it too: a subsession running the same agent as a
session they launched on your account starts on it, up to the workspace's
subsession limit (8 busy at once by default), and their agents may pick it for
any subsession with `--account` ([teams.md](teams.md#subsessions)).

Their session uses their own image and home plus your agent login file, mounted
read-write because a token refresh rewrites it. The server checks the mounted
file is yours before their agent starts. Their own
`~/.claude/.credentials.json` and `~/.gemini/oauth_creds.json` are mounted in
place in their other containers, so a refresh in another of their sessions
does not replace the file yours is mounted over. For `claude` that is
`~/.claude/.credentials.json`. A new session on your shared default Claude
login needs a subscription sign-in in that file. It gets the whole file,
including any MCP sign-ins there, not just the subscription token.
[harnesses.md](harnesses.md#per-agent-setup) gives each agent's path.

A login you share is readable and usable by every session that runs on it, as
long as the share lasts. Share it only with someone you would give that
sign-in to. Revoking moves their sessions off it but does not end tokens a session already
read: those may keep working until they expire or the agent's vendor ends that
sign-in, which Cloudfield cannot do for you.

A Claude
Code sign-in through the Anthropic Console lives elsewhere in your home
(`primaryApiKey` in `~/.claude.json`, or `~/.config/anthropic`) and is never
mounted into their session; an added Console login, outside your home, can be
while its **Use for shares** is on ([Several logins](#several-logins)). The server reads the one in your home to
decide whether the account is signed in and keeps a digest of it, never the
key or token. A member the account is shared with can learn that the sign-in exists, which of
`~/.claude.json`, `~/.claude/.config.json` and `~/.config/anthropic` holds it,
and roughly when it changes: the
refusal of their launch and the account's usage row name it. Their own
`~/.config/anthropic` stays in their home, which their session on your
account mounts: Claude Code there uses a profile that `ANTHROPIC_PROFILE`
names in place of your login, and their active profile once your login stops
working, and the API then bills them. When
they have no installation of the agent in their own `~/.local/bin`, they also
get yours, read-only, with your whole `~/.local/bin` on their `PATH` after
their own entries.

In session VMs, three agents work differently. A `copilot` or `antigravity`
session gets a copy of your login, made at each cold start of its VM; a copy
of either login is not invalidated when another is used, and after a revoke
the session moves off your account or stops, so the copy is replaced. An
`omp` session gets no file: oh-my-pi asks an auth broker the server runs for
your account, which holds your logins in your `~/.omp/agent/agent.db`. The
server checks every request against the session's account, ends open ones
within 10 seconds of a revoke, and refuses the next. A recipient's session
may only read your omp logins, refresh one and report usage, not store,
disable or block them. The broker runs as a transient systemd unit as the
system user `aether-omp`, without capabilities, with the host read-only and
the server's data directory hidden except your `~/.omp/agent` and the
broker's own directory, so it cannot read your other agents' logins
([harnesses.md](harnesses.md#oh-my-pi-in-session-vms)). A recipient's omp
receives your access tokens and API keys, never the refresh tokens.

Claude Code caches the account it is signed in to as `oauthAccount` in
`~/.claude.json`, and `claude auth status` reports that cache, not the owner of
the login. A `claude` session on your account therefore gets its own copy of
their `~/.claude.json` without `oauthAccount`, their `primaryApiKey`, the API
keys they approved, or the account caches Claude Code clears when it signs in
to another account. The copy is written to
`<data-dir>/scheduler/account-config/<session-id>/.claude.json`, which no
container can replace, and mounted at `~/.claude/.claude.json` with
`CLAUDE_CONFIG_DIR=~/.claude`, so Claude Code reads it instead. Claude Code
then fetches your profile with your login. When they still have a legacy
`~/.claude/.config.json`, which Claude Code reads before either file, the copy
is made from it instead, and the session sees an empty read-only file there,
which Claude Code ignores.

Their own `~/.claude.json` is never mounted there, so their other sessions
rewriting it cannot replace the copy. Every member's containers other than
Isolated sessions mount their own `~/.claude/.claude.json`, and an existing
`~/.claude/.config.json`, in place like their login, so a CLI there that saves
to those paths cannot detach the session's files either. Every member's home
therefore has an empty `~/.claude/.claude.json`, visible under **Files**. A
`~/.claude.json` or `~/.claude/.config.json` of theirs that is a symlink, has
another hard link, is not a JSON object, or is over 64 MiB refuses the launch
with the read error.

What the session changes in its copy lasts until its container is recreated: a
move to another account and a resume of an ended session recreate it.
Claude Code writes backups of the copy, which name your account once it
has fetched your profile, to their `~/.claude/backups/`, and the `cp -f`
restore command it prints for a damaged config can point at one of them.

A session on your account still takes from their home and environment
everything but these files and the login file. A `claude` API key that
reaches it overrides your login: `apiKeyHelper`, or `ANTHROPIC_API_KEY` or
`ANTHROPIC_AUTH_TOKEN` under `env`, in their `~/.claude/settings.json`; the
same variables set as workspace variables; and `ANTHROPIC_API_KEY` that the
server passes through to every `claude` session. With `ANTHROPIC_API_KEY`
set, `claude auth status` reports `"authMethod": "api_key"`, and because the
copy leaves out the keys they approved, the interactive session first asks
`Detected a custom API key in your environment`; answering yes uses the key
instead of your login.

- Root in their session can copy your login file. The refresh token in it
  outlives a revoke and keeps working until you log out and in again.
- Their session can end or replace your login. Measured with Claude Code
  2.1.317 and Codex 0.166.0: `/logout` or `claude auth logout`, and `codex
  logout`, in their session POST your refresh token to the vendor's revoke
  endpoint, which ends your login everywhere. `/login` writes their login into
  your file. For every agent except `omp`, that costs the login and nothing
  else in your home.
- Revoking blocks later launches and reopens, removes their control of sessions
  on your account, and takes your login out of their running sessions. Each of
  their live sessions on your account moves to another account they may use,
  picked by the [usage fallback](teams.md#usage-fallback) rules whether or not
  your usage ran out, and continues there with a room note; an Enhanced session
  gets a prompt to continue. A session that cannot move fails, its container
  removed, with one of:
  - `account share revoked: <owner> revoked access to their account; no other account can run <agent>`
  - `account share revoked: <owner> revoked access to their account; fallback is off for this session`
    (launched with `--no-fallback`)
  - `account share revoked: <owner> revoked access to their account; cannot continue on another account: <reason>`,
    for example `the session is paused`
  - `account share revoked: <owner> revoked access to their account; continuing on <account>'s account failed: <error>`

  `cfd account revoke` returns once the moves start. The server checks
  again every 30 seconds (`cloudfield-server --poll-interval`) and after a
  restart. A session still preparing when you revoke fails with `check the
  account share: ...` before its agent starts; one whose container had
  started, or that was moving onto your account, checks the share once it
  runs and then moves or stops, its agent having started with your login.
  Their resume of an ended session on your account is refused, naming the
  logins they may use instead. Only the
  launcher's share counts: a session handed to another member (`cfd
  handoff`) stays on the launcher's account.
- [Usage fallback](teams.md#usage-fallback) can move their session onto your
  account when theirs runs out, without them picking it: your share is the
  consent. It never picks an account not shared with the launcher.
- A launch checks every account it names, fallback included, when it is
  created, so a member cannot queue a session on an account nobody shared with them:
  `permission denied: member <member-id> has not shared their account with you`.
  An id that names no member gets the same answer.
- Sharing and revoking are recorded in the
  [audit history](connectors.md#audit-history), readable by the sharing member
  and admins.

> [!WARNING]
> An `omp` share mounts your whole `~/.omp/agent` read-write, because omp
> keeps its login in a database there. The recipient's session can plant an
> extension or MCP server command that runs in your next omp session with
> your whole home, gh token and signing key. Share `omp` only with someone
> you would give your home to.

A member's own agent definition (`cfd agent add`) is refused on a shared
account:

```
scheduler: harness "<name>" is your own agent definition, which runs only on your own account; on a shared account, only a server-wide definition (cloudfield-server serve --agent-definitions) can declare the login it shares
```

Sharing needs Docker Engine 26.0 or newer. An older engine refuses every
launch that mounts a path inside a member home:

```
runtime: docker engine API "1.44" cannot mount a path beneath a member home; that needs API 1.45 (Docker Engine 26.0) or newer
```

After you first share a `claude` or `gemini` account, restart your environment
(**Stop environment** in **Profile**, then **Open** on **Environment**, or
`cfd terminal stop` and `cfd terminal`) so recipients get your refreshes.

### Several logins

A member's added Claude Code logins ([agents.md](agents.md#several-logins))
live in `<data-dir>/logins/<member-id>/claude/<login-id>/`, outside every member
home. Cloudfield creates each directory mode `0700` and its own files `0600`,
and reads them through paths that refuse a symlink
([privacy.md](privacy.md#agent-logins)); it does not set the modes of files
Claude Code writes there. A login's tokens are bearer secrets. They exist
there, in the sign-in's container while it runs, and in the container of every
session on the login, until a session's end removes it. The server
reads a login to learn its usage, its kind and whether it is signed out; no RPC
returns its content but a [sign-ins export](privacy.md#sign-ins) you make,
encrypted. `agent.login.list` gives an added login's signed-out
reason as `problem`, the words a launch on it is refused with.

On a server that runs sessions as VMs (`session-runtime vm`), the sign-in
runs in a VM of its own, and a session's login files reach its guest
through the VM's file service: the server
decides which login's directory each share serves, resolves the file
beneath that directory on every request and enforces read-only there.
Before the session or the sign-in runs, the guest checks that each of the
login's shares is mounted at its target and that nothing covers it, as Docker checks a
container's subpath mounts; a launch, move or reopen whose check fails does
not start. After the check, a session can still run the agent on its own
home's login, which it already held: Cloudfield then still shows the
session on the added login, and the session reaches no other member's
login.

Only the member in person can call `agent.login.api_key` to save a
[Codex API key](harnesses.md#codex) in their own account. The server passes
the key to Codex over a pipe, discards command output and checks the saved
key before publishing the login. It refuses to save a default key while
that account is shared. Sharing it later can expose the default key to
teammates.

A [named Codex login](agents.md#named-codex-logins) stays outside the
member home in its own [login directory](privacy.md#agent-logins).
Only the selected `.codex` directory is mounted over the owner's default
one. Docker must support rename and shared file locks there. Cloudfield
checks the mount before releasing the agent and when reattaching.
The writable directory also persists settings that a later session can
load. Use it only with trusted code. Isolated sessions cannot use it,
and the VM runtime lacks this mount check. The login does not change
who can steer the session.

Only the member signs a login in, or imports one from a sign-ins file
they made (`cfd import --logins`,
[privacy.md](privacy.md#import-sign-ins)), which only ever adds a login, off
for shares, and refuses anything but a subscription sign-in. `agent.login.add`, `agent.login.result`,
`agent.login.cancel`, `agent.login.check` and the sign-in's terminal refuse the assistant with
`only you sign an agent in, from the Cloudfield app or the cloudfield CLI; the
assistant cannot`, and its tools offer no `agent.login` method. No connector
can call an `agent.login` method or open a terminal, and a session's
coordination socket serves none. The sign-in's terminal transcript holds what
the agent printed, which can include a pasted code the agent echoed; it is
removed when the sign-in ends, with the sign-in's container and, unless the
login was added, its directory. A container that cannot be removed keeps both
until the server's next start. `agent.login.cancel` ends a running sign-in
that way, waits for the end, and fails naming what it could not remove. The
[audit history](connectors.md#audit-history) records a login added, signed
in again, renamed or removed by its id.

What the two switches stop is in [agents.md](agents.md#manage-logins). With
**Use for shares** off, Cloudfield also hands a session on the login to no one
but its owner. A teammate cannot name a login, read its email, organisation
or files through Cloudfield, or make the server choose a particular one.

What they do not stop:

- A session holds the tokens of the login it runs on, as a session on a
  shared default login does, and a share reaches every login left on for
  shares and automatic. Revoking a share or turning a login off for shares
  moves teammates' sessions off it, and removing it deletes its files; none
  of these recalls a token a session already copied, which stays usable until
  it expires or is revoked at Anthropic.
- With that token a teammate's session can ask Anthropic whose login it runs
  on.
- A member's own sessions are not walled from each other. They share the home,
  so code one session plants there runs in the next container. Whether root in
  a session can unmount what covers the default login depends on the container
  runtime's capabilities, not on sudo alone: unmounting needs `CAP_SYS_ADMIN`,
  which Docker's default capability set leaves out. Root in a session VM has
  every capability in its guest and can unmount it. A compromised session
  can reach, in time, every login Cloudfield puts that member's sessions on,
  and each login left automatic adds to that. Isolated sessions do not write
  to the home and narrow this.
- The sign-in of an added login runs the `claude` binary found in the member's
  home, whose `~/.local/bin` comes first on `PATH`. Code a compromised session
  planted there can capture the new login and change what the server reads
  back about it.
- Whoever may steer a session can tell its agent to print its login file,
  whichever login it is on ([who can act](#who-can-see-and-act-on-a-session)).
- A session that can write its login's directory can replace the sign-in in
  it with another account's of the same kind. Cloudfield compares the kind of
  sign-in, not which account it is, and refuses a change of kind with
  `scheduler: login lgn-… no longer holds the subscription sign-in it was
  added with; its owner uses Sign in again on the Agents page, or removes it
  and adds it again`.
- **Sign in again** ([agents.md](agents.md#sign-a-login-in-again)) refuses a
  sign-in of another kind, or of another account than the email and
  organisation the login recorded. That check guards against a mistake, not
  an attacker: the recorded account comes from files the sign-in's container
  wrote, which a `claude` planted in the home can forge (above). A login that
  recorded no account takes any sign-in of its kind and is turned off for
  shares. The new files are renamed into the login's directory, never written
  into the old ones, so a session running on the login keeps the files it
  mounted, and its refreshes go there, not to the new sign-in. The old
  Anthropic profile directory is moved to
  `<data-dir>/logins/<member-id>/claude/<login-id>.replaced/` and removed
  once no session is on the login: at the server's next
  start, when the login is signed in again or removed, or when another
  sign-in adds a login. A session started or resumed afterwards mounts the
  new files.
  A session VM's file service resolves the login's files by path, so on a
  server that runs sessions as VMs the sign-in is moved whole to
  `<login-id>.gen-<sign-in-id>/` beside the login, and
  `<login-id>.current` names it; running and sleeping VMs keep
  serving the directory they booted with, which is removed at the same
  points once no session is on the login. Once a login has
  `<login-id>.current`, every later sign-in again moves the new one in the
  same way, whatever runtime the server runs then, so a VM that outlived a
  switch to containers keeps its files. The
  [audit history](connectors.md#audit-history) records
  `agent.login.replaced` with the login's id.
- A member merge moves the absorbed member's logins to the surviving member,
  at the merge or at the next start, except a login signed in again on a
  server that runs sessions as VMs: that one stays whole with the absorbed
  member, the server logs the refused move (`memberhome: move login <id>: it
  was signed in again on a server that runs sessions as VMs, and a member
  merge does not move such a login yet (#1945); it stays whole with its old
  owner`) at the merge and at every start, and the survivor's launches on it
  fail with `memberhome: open login <id>: rootfs: inspect directory "<id>":
  statat <id>: no such file or directory` until a move that keeps it whole at
  every step lands ([#1945](https://github.com/3xDevOps/cloudfield/issues/1945)).
  The survivor removes that login with `cfd agent logins remove
  <name>`, which deletes the files left with the absorbed member, and adds it
  again.
- A move resumes the conversation on the next login, so the agent can send
  earlier conversation content to that login's provider. Do not let a
  session with content one organisation must not see move onto another's
  login.
- The server's operator, and setup scripts a workspace admin makes every
  session run, can read any login a session is on. Backups of the data
  directory hold the added logins ([install.md](install.md#what-lives-in-the-data-directory)).
- A teammate's session and an Isolated session use another home than yours,
  as for a shared default login, so two sessions can refresh one login's
  token from different homes. Nothing here tests what Claude Code does then;
  a login that ends up signed out is signed in again
  ([harnesses.md](harnesses.md#claude-code)).

A usage-limit report comes from inside the container and can be forged. When
a session's owner, or the member whose home it mounts, is not the owner of
the login it runs on, and that owner keeps added logins, Cloudfield reads the
login's usage afresh before it moves the session, counting a report the vendor
sent in the last 10 seconds as fresh. It moves the session only when a current
window, of any kind, reads 95% or more, whatever [usage
limit](agents.md#use-only-part-of-a-plan) the owner set; otherwise the session stops with `the
agent reported a usage limit that Ada (work)'s usage does not show`. A
teammate therefore cannot walk a session through the owner's logins, or off
one billed per use, on its own word. The owner's own sessions move on the
report alone, and only their report counts a login set to [spend usage
credits](agents.md#spend-usage-credits-at-the-plan-limit) as spent for 30
minutes.

Cloudfield checks what would pay before a session runs on an added login, at
launch and again when its mounts are built: a workspace or server variable
that signs Claude Code in, and an `apiKeyHelper` or such a variable under
`env` in the home's `~/.claude/settings.json`, refuse it, and so does a
settings file the server cannot read
([agents.md](agents.md#what-does-not-work-with-added-logins)). In the session,
each variable that signs Claude Code in, and `ANTHROPIC_BASE_URL`, that no
workspace or server variable sets is set empty, so an image's `ENV` cannot
supply it; a value set that does not sign Claude Code in, such as
`CLAUDE_CODE_USE_VERTEX=0`, stays. `ANTHROPIC_PROFILE` is always set empty.
What it does not check: a setting written into the home after those checks, a
repository's own `.claude/settings.json` or `.claude/settings.local.json`, and
managed settings in an image can still sign Claude Code in, as they can on a
default login. The **billed per use** labels in the CLI and the dashboard
classify the sign-in Cloudfield reads, not who pays: any of these can pay in
its place.

## GitHub credentials and signing keys

Connecting GitHub, from the dashboard or with `gh auth login` and `cfd
github connect` in your environment
([environment-home.md](environment-home.md#connect-github)), creates an
ed25519 signing key and leaves three files in your home on the server. None is
in the database, and `cfd env save` never captures the home.

| File | Holds |
| --- | --- |
| `~/.config/gh/hosts.yml` | The gh token, in plain text. |
| `~/.ssh/cloudfield_signing.pub` | The public half of the signing key, the one registered on GitHub. A home connected under an earlier release has it as `~/.ssh/aether_signing.pub` until its next GitHub connect. |
| `~/.gitconfig` | gh's credential helper for `https://github.com` and the commit-signing settings, with `user.signingkey = key::<public key>`. |

The private key is never in your home. The server keeps it in
`signing-keys/<member-id>` in its data directory (mode 0600) and lends it to
your sessions and environment through a read-only SSH agent mounted at
`/run/aether-signing/agent.sock`, which `SSH_AUTH_SOCK` names. git signs
through it with `ssh-keygen`. The agent lists and signs with your key and
refuses to add, remove, lock or unlock keys. Cloudfield signs its end-of-session
commits with the same key, read from the data directory.

Root in any of your sessions can read and replace the token and `~/.gitconfig`, and
can sign anything with your key while the session lives. It cannot copy the key or
make Cloudfield sign with another one. The token carries gh's default scopes
(`repo`, `read:org`, `gist`) plus the `admin:ssh_signing_key` scope Cloudfield
needs to register the key, so an agent can push to the workspace's origin,
open pull requests, and add or remove signing keys on your account: a key it
registers signs commits that GitHub shows as Verified. It can also plant
`~/.local/bin/gh`, which then runs on your next `cfd github connect`.

`SSH_AUTH_SOCK` names the signing agent in every session and environment. A
workspace variable of that name has no effect, and neither `cfd ssh` nor an
editor's Remote-SSH connection forwards your local agent. A shell that starts its
own `ssh-agent` replaces it, and `git commit` there fails with `error: Couldn't
find key in agent?`.

Releases before the server-held key kept it at `~/.ssh/aether_signing`. On its
first start after the upgrade the server moves each such key into
`signing-keys/`, deletes it from the home and rewrites `user.signingkey`, so
the key already registered on GitHub keeps signing. Sessions and the environment
started before the upgrade have no agent, so `git commit` in them fails with
`error: Couldn't get agent socket?`. Restart the environment (`cfd terminal
stop`, then `cfd terminal`); such a session's end-of-session commit is still
signed.

To revoke the connection:

1. Revoke the GitHub CLI authorization in
   [GitHub's application settings](https://github.com/settings/applications).
   `gh auth logout` alone does not revoke a copied token.
2. Remove the signing key at
   [github.com/settings/keys](https://github.com/settings/keys), and any
   signing key there you did not add yourself.
3. Delete `~/.config/gh/hosts.yml` and `~/.ssh/cloudfield_signing.pub` (or
   `~/.ssh/aether_signing.pub`) from your home. To retire the private key, a
   server admin deletes `signing-keys/<member-id>` from the data directory;
   the next `cfd github connect` creates a new one.
4. Clear the signing settings in your environment terminal. Without the
   private key, every `git commit` in a session fails with `error: Couldn't find
   key in agent?` until you do:

   ```sh
   git config --global --unset commit.gpgsign
   git config --global --unset user.signingkey
   git config --global --unset gpg.format
   ```

`cfd env reset` does none of this; it leaves the home alone.

## Carried sessions

A carried session is one your Assistant may act on for you. A session you
launch yourself, from the Cloudfield app, the `cloudfield` CLI on a
signed-in device or the server's dashboard on your tailnet, is carried when
you have set an Assistant level, your Assistant is on and it may answer
questions in that workspace under the workspace's cap, also when it waited for room and those still
hold when it starts, as is one you start by hand from a template. A
session started by the `cloudfield` CLI signed in by
your tailnet login alone, by a connector or by a template's schedule is
not. A session already carried stays carried when a workspace admin caps
Assistants there, as under a Pause, and each of its questions waits on a
card. A carried session holds no GitHub login. Its home holds only:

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
  from your home, or on a shared account whose owner has the agent
  installed and you do not, from theirs;
- its own copy of its agent's account settings, holding only what the
  agent needs to start signed in: for Claude Code,
  `~/.claude/.claude.json` with its setup marked done, and for Gemini CLI,
  `~/.gemini/settings.json` holding only `security.auth.selectedType`
  from the account's settings, the owner's on a shared account;
- `~/.gitconfig`, holding your git name and email and, once
  `cloudfield github connect` made you a signing key, the settings that
  sign commits with it;
- a read-only copy of your instructions to its agent, made at each start:
  for Claude Code and Codex the files `cfd export --agent-files` takes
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

When a session cannot run as a carried session, it starts as an ordinary
session, with your GitHub login, and gives the reason:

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

It gives `home_links` when one of its agent's login files in your home is
a symlink, lies under a symlink, has a second name, or is neither a
regular file nor a directory. A refusal for `home_links`,
`account_dir_login`, `agent_forge_login` or `login_settings` names the
file on a line of its own, `File: ~/<path>`, when there is one. A login
file that cannot be read, or is larger than 1 MiB, gives `home_links`.
A settings file that cannot be read or parsed gives `login_settings`.
The refusal shows the error on its own line: `Detail: <error>`.

It gives `install_link` when your home and the server's `scratch`
directory are on different filesystems, or a symlink stands at or on the
way to one of its agent's install directories. A refusal shows the error
on a line of its own, `Detail: <error>`.

It gives `checkout_credential` when a checkout it keeps holds a
credential in its own git configuration, sets a push URL or a URL rewrite
there, tells git's own `store` or `cache` helper where to keep
credentials, has a configuration file that is a symlink or has a second
name, includes a file outside the checkout, one that is missing or whose
path git cannot parse, more than 32 in all, or one larger than 4 MiB, has
a symlink or more than 1,024 directories under `.git/modules`, or is on a
session VM disk that last ran as an ordinary session. Its git
configuration is `.git/config`, `.git/config.worktree`, the `config` and
`config.worktree` of each submodule under `.git/modules`, and each file
they include, with or without a condition. Each start of a carried
session removes the push URLs and URL rewrites from all of them in each
checkout it keeps, so those a carried session wrote do not count at its
next start.

A session starts as an ordinary session after a carried sandbox only
after its owner allows it. That first ordinary start resets each
checkout the session keeps before the agent runs:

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

No git setting or hook, and none of the agent settings files above, that
a carried session wrote there runs, or decides where git sends your
credentials, in the ordinary session. Timeline notes name the keys and
paths removed, never their values, and give every sentence above with
its restore command; a session with more than one repository gets notes
for each checkout, starting with its path, such as `In /workspace/lib:`.
A key whose subsection is not a plain name, such as
`url.<base>.insteadOf`, shows as `url.*.insteadof`. A failed reset, or a
later step of the start that fails, fails the start with its error; so
does a git call of the reset that runs longer than two minutes, except
one reading the base commit, which then counts as not read whole; the
next start runs the reset again, and its note also names what the
earlier attempt removed and set aside. A work tree of more than 1,048,576 files and
directories fails the reset and the start with an error saying so, and
the session stays stopped: start a new session from its branch. Work
that was not pushed stays in the stopped session's checkout. Settings git reads from tracked files, `.lfsconfig` and
`.gitmodules`, stay in the work tree; the note says `.lfsconfig in the
work tree differs from the base commit.` when that file is new or
changed, since git-lfs takes its server from it.

A session that ran as a carried session before, or whose parent session
runs as one, starts as an ordinary session only when its owner allows it.
When it cannot run as a carried session, its launch, wake or resume leaves
it open with no sandbox and shows it on its owner's Needs you as a `Start
request` with how long it has waited, where the owner may start it once
as an ordinary session with their GitHub login (Start with my GitHub
login) or keep it stopped (Keep it stopped). An
allowed start counts once: when it fails, such as on the checkout reset,
the next start asks again, and that request ends with `The start you
allowed before failed:` and the error. The request is pushed when it is
raised and once more 30 minutes later. Where the browser shows a
notification's buttons, Keep it stopped on the push answers it there; in
Safari and the Android app, tap the push to open the request on Needs you. Starting it needs
the Cloudfield app or the `cloudfield` CLI on a signed-in device, so the
server's dashboard shows Start with my GitHub login disabled; Keep it
stopped works anywhere. Needs you shows the request at once; while you use
a dashboard, the push waits until you have left every dashboard alone for
a minute, and in your quiet hours until they end. A move
to another account leaves it on the account it is on. A move decides again
once the old sandbox is gone; refused then, the session stays on the new
account with no sandbox and shows on Needs you. The refusal says the
reason in the words of the table; for `home_links` or `home_token`, a
second line names the file, such as `File: ~/.bashrc`. Fix that cause, or
start a new session.

A carried session cannot push a change to a file under `.github/workflows/`.
One exception: the file may be brought in line with the same file on the
base branch, so a branch can take the base branch's workflow changes. The
base branch is compared as the server last read it from GitHub, or from
Cloudfield's own copy for a branch kept in Cloudfield.

`cloudfield session lift <session-id>` lets every session of that session's
tree merge its own pull requests with your GitHub login; only you can run
it, from the Cloudfield app or the cloudfield CLI on a signed-in device.
`cloudfield session lift --undo <session-id>` makes their merges requests to
you again, and needs no signed-in device. A carried session's requests show
on Needs you, where its two buttons answer them.

Every person on the team reads what a carried session writes, as with
any session. An agent reads it only if it is your Assistant, your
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

- `conversation_error` holds the line, or the server's own words as written,
  such as `the agent exited with code 1`.
- A Needs you item's fields hold the line where it applies. Its request's
  `tool_kind` and its options' `kind` are left out when the Agent Client
  Protocol (ACP) does not define them.

## Workspace secrets

A workspace variable marked secret ([environments.md](environments.md#secrets))
is hidden in the settings and is an ordinary environment variable inside a
session. That protects the value from someone reading the settings, not from
someone who can run code in the workspace.

- Values are stored in `<data-dir>/workspace-secrets/<workspace-id>.json`,
  plain text, mode `0600`. The server administrator can read the file, and a
  backup of it is a credential backup. Deleting the workspace deletes it.
- Plain variables and the setup script are readable by every member who
  reaches the workspace, so keep credentials out of them. A variable marked
  secret later stays in old database backups: change its value too.
- Every new session sandbox gets the secrets as
  environment variables, readable by every process in it and by anyone with
  Docker access on the host (`docker inspect`). Anyone who can launch or
  message a session in the workspace can make it print a secret into the
  transcript.
- A container keeps the values it was created with, so rotate a leaked
  credential at its issuer.
- Setup script output has every exact occurrence of a secret replaced with
  `***`. An encoded or split value is not recognized, and nothing masks what
  the agent prints later.

## The assistant

The [assistant](assistant.md) is an agent that runs in a sandbox of its own
per member, driven from the dashboard. Its Cloudfield tools act as you, with
your permissions, and it uses the account you signed it in to.

- Its home is `<data>/assistant/<member>/home` and its instructions are
  read-only. No session, environment or other member's container mounts either,
  and only the assistant's container mounts its tool socket. It mounts nothing
  from any member's home, so a session that changes your `CLAUDE.md`, `~/.claude`
  settings and hooks, `~/.codex/config.toml`, `.bashrc`, `~/.local/bin` or
  agent login does not change the assistant.
- Its sign-in is its own, made in its container and kept in its home. Your
  sessions, and the sessions of members you share your account with, cannot read or
  replace it. A login file carries more than tokens: Claude Code also reads a
  gateway URL that receives every prompt, MCP tokens and plugin secrets from
  `.credentials.json`.
- The one remaining writer of that home is the assistant's own agent. Each
  start therefore runs a new container, deletes everything in the home but the
  sign-in and the session files, rewrites the sign-in file to the keys a
  sign-in writes, and refuses the start if it removed any. Then the server
  refreshes the sign-in with the vendor itself and asks the vendor which
  account it belongs to, and refuses the start unless it is the account you
  signed in with. The account is recorded at the first start of either
  agent after you sign in, before any agent runs, so neither agent's
  session can rewrite the other's sign-in first. A sign-in the agent swapped
  for another account's, in any field, is caught at the next start.
- What a steered agent can still do, within the one session it runs in:
  change what that session reads again (Claude Code rereads
  `.credentials.json` and `~/.claude/settings.json`) and so point the rest of
  the session at another endpoint or account, and write text into the session
  files, which the same conversation reads back when it resumes, until
  **New conversation**.
- With the server option `assistant-sandbox` on
  ([assistant.md](assistant.md#with-assistant-sandbox-on)), a steered agent
  has less to work with. Its container or VM has no network device but
  loopback; its only way out is its member's `egress.sock`, where the egress
  proxy tunnels `CONNECT` to port 443 of its agent's own hosts, at public
  addresses, when the TLS connection names that host and hides no name. It
  reaches the server only through the unix sockets in
  `/run/aether-assistant`. Its agent offers no shell, file, web or
  multi-agent tool, loads no user-level instructions, settings or memory,
  and the sign-in file is read and refreshed only by the agent and the
  server's own check before each start. Every change it makes is a
  Cloudfield tool call, and each write call the server answers for it has an
  audit row with `via` `assistant`.
- The assistant does not start when the server cannot reach the vendor's
  sign-in service.
- The [same-account check](assistant.md#same-account-as-your-sessions) reads
  your environment's login read-only and sends only its Claude access token
  to the profile endpoint. It is information only and gates nothing.
- Reading runs and pausing or resuming them happen at once. Launching,
  messaging or stopping a session and saving your environment wait for you to
  approve a card. An unanswered card expires after 10 minutes, or 24 hours
  when a connector turn raised it. In a connector turn, auto-approval never
  passes a call the connector's scopes do not cover. Only your own Cloudfield
  devices approve a card (`assistant.confirm`). A connector can decline its
  own turns' cards (see [ChatGPT and Claude connectors](#chatgpt-and-claude-connectors));
  the assistant's tool socket decides none. A card approved
  after its turn ended runs on the server as you, at most once, and only if it
  still reads as the card you approved.
- A card's push holds only its id and what it does, never a token, and never
  the text of a saved preference: a card that saves, forgets or sends one
  reads only `Save a preference`, `Forget a saved preference` or `An action
  that uses a saved preference`. No notification approves a card, because a
  notification shows only a summary and its actions run even on a locked
  phone or Mac: **Review…** opens the full card, which shows every parameter
  the call sends, and you approve there. **Decline** decides at once through
  `assistant.confirm` from that device with its own sign-in (its tailnet
  identity or edge session, or the desktop app's gateway token). Someone who
  sees or copies a push cannot decide the card without that device's
  sign-in. A card is decided once; a replayed or foreign decision gets
  `assistant: no such pending confirmation`. **Always** options appear only
  on the full card.
- **Let the assistant act without asking** (auto-approve, off by default)
  skips the card for your own sessions. Messaging or stopping another member's session
  always asks. The assistant cannot turn auto-approve on or approve a card
  itself.
- An [approval rule](assistant.md#approval-rules) skips the card for one
  kind of action: launches of one agent, mode, model and permission tier in
  one workspace on one account, messages or stops of your own sessions in one
  workspace, or saving your environment. The server builds the rule from the
  card's typed parameters, never from text the assistant or a session wrote,
  and checks it on every call. Only your click on a card creates one;
  `assistant.rules` and `assistant.rules.revoke` refuse connectors, and
  refuse the assistant's own calls unless the server's `assistant-actions`
  option is on; then the assistant reads each rule's id and wording, and
  removes a rule only on a card you approve. A rule does
  not limit the task or message: a steered assistant can launch any task
  with the agent a rule covers, or send any message to your own sessions in
  its workspace. Rules never expire; revoke one you no longer use.
- Its shell and file tools never ask, inside its own sandbox.
- Transcripts it reads can carry injected instructions. With auto-approve off
  and no rules, a steered assistant still needs your click. With it on, a
  steered assistant can launch, message and stop your sessions; with a rule,
  it can do what the rule covers.

Every write call the assistant makes, such as a launch, message, pause or stop,
is recorded in the [audit history](connectors.md#audit-history) as `assistant`.

Never sign the `cloudfield` CLI in inside a session or your environment terminal. Its
client key would sit in your home, where every session can read it and act as you,
including approving the assistant's cards.

## Remote development and browser isolation

A session can have development terminals, a shared app browser (a headless Chromium
companion container) and captures of both. All need permission to steer the session,
reads included. A terminal runs in the live session sandbox with the session owner's
home and credentials. Taking control of a terminal or the browser only decides
whose input goes in; other processes keep running. A human can take control from
an agent, never the reverse.

When you [preview a forwarded site on the desktop](local-gateway.md#forwarding-a-port),
the shared page runs on your computer in an isolated browser, not in the
server companion. The agent and anyone allowed to steer the session can
inspect, capture and control that page. Do not sign in with personal accounts
or paste secrets. Opening a forwarded address in a separate browser keeps
that tab outside the agent's control, but the app still sees what you send
it. Other programs on your computer can connect to a forwarded port too.
Stop unwanted forwards in **Browser > Ports**. The desktop preview blocks
requests outside this session's forwarded sites, including third-party APIs.

The browser companion runs as UID `1000` with a read-only root filesystem,
every capability dropped, `no-new-privileges` and Chromium's sandbox on. It
mounts none of the checkout, your home, keys, agent logins or the Docker
socket. It shares the session's network, so it reaches the app's loopback ports
and everything else the session can. Chromium is driven over a pipe, not a port.

With `session-runtime vm` the companion runs inside the session's VM instead: from the
browser image's read-only disk, as the root of its own mount namespace, as UID
`65533` (`65532` for a session that runs as `65533`), never the session's own,
with `no-new-privileges`, its own IPC namespace and a cgroup inside the
session's (the same memory and 512-process caps), a `/proc` that hides other
users' processes, a seccomp filter that refuses vsock sockets and io_uring,
which can make them too, so it cannot reach the coordination or signing
sockets forwarded into the VM, and Chromium's sandbox on. It does not get the
container's seccomp profile. This keeps its files, its memory and its control
socket out of reach of the session's unprivileged processes. It is no boundary
against root in the VM: a session with **Root access**, and every VM session
with Docker inside, since Docker gives root in its containers and so in the
VM, can read the browser's profile and cookies, watch what is typed into it,
and talk to or replace the companion, whose screenshots, captures and page
state the server then takes from a process the session controls. In Docker
mode the companion was a separate container that root in the session could not
reach.

Page content is not protected: cookies, tokens, customer data, console output,
URLs and anything on screen can end up in a capture. Use test accounts, never
production credentials, and review a capture before you keep it. **Annotate**
leaves out form values and redacts attributes that look like credentials, but
sends visible text as it is, and only after you press **Send to agent**.

Retaining a capture makes it workspace evidence that anyone who can view the session
can read, without permission to steer it. Notes are at most 4096 bytes; a session
keeps at most 64 captures and 128 MiB, and a capture is at most 8 MiB. Retention
periods are in [privacy.md](privacy.md#remote-development-data).

## Workspace source mirrors

A mirror is an admin-configured, read-only fetch of an upstream branch into a
workspace's base branch. It is separate from the publish destination, where
session branches and pull requests go. A source URL must not contain credentials.

| Mode | Credential | Where it lives |
| --- | --- | --- |
| `github` | The configuring admin's own gh login, with all its scopes. | The admin's home. |
| `public` | None. | None. |
| `deploy-key` | An ed25519 key Cloudfield generates for the mirror. | `<data-dir>/mirrors/<workspace>/private_key.<generation>`, mode `0600`. |

- Mirroring private source shares its code with every member and run in the
  workspace. It does not lend them the admin's GitHub login.
- After adoption, members who can launch can select other branches of the
  configured source. PR starts fetch the head through that source, not a
  contributor's URL. Review the code before running it: the checkout can
  contain setup scripts or instructions from a fork.
- The server administrator can copy the deploy key, and a backup of `mirrors/`
  is a credential backup. On GitHub, install only the printed public key and
  leave **Allow write access** off.
- Reconfiguring replaces the local key but cannot remove the old one at
  GitHub; revoke it there. Disabling a mirror does not log out the admin's gh.
- Pushes to a mirrored base are refused. Only a forward refresh, or an admin
  adopting a new revision by its full commit SHA, moves it.
- A failed refresh blocks the launch instead of starting from stale code. A
  launch can start from a successful refresh up to 10 seconds old, so a
  credential revoked or a commit pushed upstream in those seconds does not
  reach it
  ([Launch and mirror failures](failure-handling.md#launch-and-mirror-failures)).

## The dashboard gateways

The dashboard reaches the server through one of two gateways
([local-gateway.md](local-gateway.md)). An edge serves no dashboard.

`cfd gui` runs on your own machine. It listens on `127.0.0.1` only, with no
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
> Any process on the server host that connects to the host's own tailnet
> address is served as the node's owner, usually the admin, with no
> credential. A device behind a Tailscale subnet router is served as the
> router's owner. SSH on port `2222` has the same boundary.

On both, every API call is checked, and open connections again every few
seconds, so removing or demoting a member reaches sockets already open.

The [Android app](install.md#android-app) is a WebView locked to one HTTPS
origin. It refuses `http://` addresses and certificate errors, opens other
sites in the phone's browser, stays out of cloud backup and holds no
credential. Safe Browsing is off because it only loads your server and the
phone's browser checks every other link ([privacy.md](privacy.md)). It holds
the `RECORD_AUDIO` permission and grants the microphone only to the
dashboard's origin, when you press the dashboard's mic button; every other
origin and every other WebView permission request is denied. The audio goes to
your Cloudfield server for transcription and the app does not store it.

### Push notifications

A push subscription comes from a member's browser and names a URL the server
posts to ([networking.md](networking.md#notifications)). The server keeps only
`https` endpoints, at most 16 per member, and connects only to public
addresses, never its own host, LAN or tailnet. The payload is encrypted to the
browser and signed with the key in `<data-dir>/push/vapid_key.pem`, which
grants nothing on the server. A notice carries the session's title and a reason
from the session.

The Android app subscribes the same way through a UnifiedPush distributor and
shows only messages encrypted to its own keys. Its **Decline** button declines
an assistant card through `assistant.confirm` with the phone's tailnet
identity, so the app offers it only on Android 12 and later, which require the
phone to be unlocked before a tap runs it. An app with notification access
can still press it; the card's notification is kept off watches. The
notifications are marked private; whether a locked phone shows their text is
Android's sensitive-notifications setting ([networking.md](networking.md#in-the-android-app)). The connector
library adds two exported components, as every UnifiedPush app has: a
receiver for the distributor's broadcasts, which acts only on a registration
it made and hands the app only what decrypts with its keys, and a service the
distributor binds to keep the app running while it delivers. Any app can
also open Cloudfield at a dashboard route, as a `cloudfield://` link can, or take
down one of its notifications; a route is only shown, never acted on.

### Terminal image uploads

You upload only bytes you pick or paste; the server never reads a path on your
computer. Images (PNG, JPEG, GIF or WebP, at most 8 MiB) go to
`~/.aether/terminal-images/` and other attachments (at most 64 MiB) to
`~/.aether/terminal-files/`, mode `0600`, in the home the target container
mounts. Uploading to a session needs permission to steer it and writes into its
launcher's home. The files stay until removed or the member is deleted, every
container that mounts the home can read them, and saved images leave them out.

### Session file uploads

Uploading, renaming, moving and deleting in a session's **Files** need
permission to steer the session and change its checkout. An uploaded file is
part of the session's changes, and so of what it commits and publishes,
unless the repository ignores it. Files lists ignored files too, and anyone
who can view the session can read any file in its checkout, a `.env`
included. Keep a value viewers must not see as a
workspace secret and out of files.

### Dictation

`sudo cfd-server dictation install` downloads sherpa-onnx's prebuilt engine
and an ONNX model from the sherpa-onnx GitHub releases and accepts only files
matching the SHA-256 sums pinned in `cloudfield-server`, and pulls the engine's
image by digest ([dictation.md](dictation.md#install)). The engine has no
authentication and listens on every interface, so its container has no
network: nothing reaches it, sessions included, but the server through
`<data-dir>/dictation/sock/engine.sock`, mode `0600` in a `0700` directory. The
container runs as uid 65534 with a read-only root, every capability dropped,
`no-new-privileges`, the engine and model mounted read-only, at most 4 CPUs,
2.5 GiB of memory and 256 processes, and the engine at nice 10
([dictation.md](dictation.md#the-engine-container)). `dictation.transcribe`
takes any member's clip; connectors and the assistant are refused, and the
server queues at most four clips behind the one it transcribes, one per
member, so dictation takes no more than one engine's CPU from sessions.
`dictation.stream` takes the same callers and decodes in the same
one-at-a-time slot; a member has one live dictation, the server holds at
most 16, and each keeps at most 120 s of audio in memory.

## Agent configuration and Files

`cfd config push` uploads agent configuration from your computer
([environment-home.md](environment-home.md#upload-and-edit-configuration)). It skips
credential files, `*.pem`, `.env` and `.env.*`, symlinks and files over
64 MiB, and leaves out any file the secret scanner flags, with no override.
The server applies the same rules again. Replacing a server file that differs
needs `--overwrite`.

**Files** in the dashboard reaches your whole home. Credential files are
listed but cannot be read, downloaded, edited, renamed or moved: each shipped
agent's login files, `.env` and `.env.*`, anything ending in `.pem`,
everything in `~/.ssh` except `*.pub`, `~/.config/gh/hosts.yml`,
`~/.git-credentials` and `~/.netrc`. You can still delete one or upload over
it. The lock keeps credential bytes out of the browser; only a
[sign-ins export](privacy.md#sign-ins) you make carries named fields of some
of them off the server, encrypted. It is not a boundary
against you, since your terminal reads the same home, and a credential under
another name is not recognized. Whatever you upload or edit is visible to your
environment and every session you launch.

`cfd export --agent-files` and `--agent-memory` copy files out of
your home by an allow list, not this lock: agents' instruction, command,
subagent, skill and memory markdown files, scanned for secrets, never a
settings or login file. A subagent, command or skill whose frontmatter
declares `hooks`, `mcpServers`, `permissionMode`, `allowed-tools` or
`initialPrompt`, or cannot be read, is left out on export and on import,
since those keys run commands, allow tools or send a prompt for you without
asking. `cfd import` writes such
files back only with the same flags and only to those paths
([privacy.md](privacy.md#portable-export)). Import cannot leave out
shell commands in a file's text that an agent may run, so read the files
before you import.

## SSH into a session

`ssh <session-id>.aether` ([terminal.md](terminal.md#ssh-and-editors)) gives you
a shell, file transfer and port forwarding inside a session's sandbox.

- Admission is the session shell's: membership, permission to steer the session, and a
  `running` or `needs-attention` session that is not paused. It is checked again
  every three seconds, and the connection closes when you fail it.
- The container has no SSH daemon, port or key; the server speaks SSH itself
  and picks the container. `-L`, `-D` and `-W` forwards reach only loopback
  inside the session. Remote, agent and X11 forwarding are refused.
- Sessions are not recorded: teammates see that you connected, not what you
  did. A session takes 16 connections (8 per member), each with 10 sessions and
  64 forwards.
- Processes you start stop when the session ends. For a paused session the stop
  waits for resume, and a server restart in between forgets it, leaving them
  running. Ending the session is certain to end them: its end removes the
  sandbox.
- Your `ssh` must be OpenSSH 9.6 or a build patched for CVE-2023-51385. Older
  clients can run a command on your computer when they open a crafted
  `*.aether` or `*.cloudfield` host name, for example from a git submodule URL.

> [!WARNING]
> An editor attached over SSH (VS Code, Cursor, Zed) trusts the machine it
> attaches to, and the session's agent controls that machine. A compromised remote
> can use the connection to run code on your computer. Attach only to sessions
> whose task and repository you would run on your own machine; use plain `ssh`
> for the rest.

The desktop app opens only exact editor links to a session, such as
`vscode://vscode-remote/ssh-remote+<run-id>.aether/workspace`. It accepts the
host suffix `.cloudfield` in place of `.aether` and nothing else.

### SSH port forwarding

`cfd forward` and the dashboard's OAuth sign-in forwards reach only a session
(`run:<run-id>`, which needs permission to steer it) or your own environment
(`terminal`). For a session service bound only to loopback, you also need
access to the session's backing account, as for a shell. Without that share,
`cfd forward` can still reach a service exposed on the sandbox's interface.
Other hosts and reverse forwarding are refused. For an OAuth link that
redirects to a loopback address, the local dashboard binds that port on your
machine and forwards it only to the terminal the link appeared in.

## Hosts

A [host](machines.md) is a machine that joined this server to run session VMs
for it. The root user of a host can read the logins of the sessions it runs,
so join only machines you control.

- It joins only with a code that a super admin makes (`host.join_code`) or
  root prints on the server (`sudo cfd-server host join-code`): single use,
  30 minutes, 5 attempts, only its hash stored. An attempt is
  spent only after the joining machine proved it holds its key, so a scan
  cannot use the code up without one.
- The host checks the server's SSH host key against the server id in the
  code at the join and at every reconnection, before it authenticates.
- It signs in as the reserved SSH user `host`, which no member can use and
  which never reaches member sign-in or tailnet identity. A host's key under
  any other user name is refused. A host's key signs in no member or device,
  and a device's key cannot join as a host.
- On its connections it may say hello, send heartbeats and report its
  memory, disk and load, and hold one more connection open. Every other
  channel, call and request is refused: it cannot open a terminal, reach a
  workspace or a session, or call a dashboard method.
- A second machine with a copy of the key is refused while the first is
  connected, and the server records when.
- Removing a host marks its row removed and its key stays refused; a
  connected host is disconnected within a few seconds.
- A host runs [bare VMs](https://github.com/3xDevOps/cloudfield/blob/main/engineering/joined-machines.md#bare-vms-on-a-host) for the server
  only when it joined with `--bare-vms`, which is off by default, and then
  only for placement grants signed with the key the server showed at that
  join. No server release shows one yet.

A machine can instead join a [fleet service](https://github.com/3xDevOps/cloudfield/blob/main/engineering/joined-machines.md#join-a-fleet-service)
as a worker (`sudo CLOUDFIELD_WORKER_PREVIEW=1 cfd-server host join --fleet <file>`;
the command is [off by default](https://github.com/3xDevOps/cloudfield/blob/main/engineering/joined-machines.md#commands-that-are-off-by-default)):

- It dials the service over TLS 1.3 and accepts only the public key pinned
  in the file it was given. It listens on nothing and follows no redirect.
- The join token is read from a file or stdin, never an argument. The
  request carries a proof signed with the machine's key over the hash of
  the token, which ties the token to that one key.
- Every certificate, order and report is signed with Ed25519, and the
  signature is checked before the content is read. The worker accepts a
  certificate or an order only when it names this worker, is inside its
  dates and is signed by a key the operator's key certified.
- The service can renew the worker's certificate, change the operator's
  keys and order a drain. No reply runs a command, starts a session VM or
  removes the worker.
- A report carries a reason code and numbers. The text of a failed check,
  which can name a path or an address, stays on the machine.

A new host gets nothing until a super admin compares its fingerprint and
turns it on. Whoever is root on a host holds its key.

## Sign-in

A person is a GitHub account. They sign in with GitHub through an edge, and
the account becomes a member only through a claim code printed on the
server's console, an invitation an admin made, or a link to an existing
member. A tailnet login admits nobody new: on a server with tailnet sign-in
on it signs in only a member who joined by it before GitHub sign-in
([networking.md](networking.md#who-is-let-in)).

The server's SSH port takes these and nothing else:

- The device key of an account that signed in through the edge. It reaches
  the server at its address as well as through the edge, the shorter path on
  a LAN and the way in while the edge is down, until the device is revoked on
  the server. The host key must derive the server id on both paths.
- A host's key, for the machines that run session VMs ([Hosts](#hosts)).
- With tailnet sign-in on, no key at all: the tailnet login tailscaled
  reports for the connection, when a member has it. A login no member has is
  refused with the way in, and registers nothing.

Anything else is refused with the way in, an SSH key or invite code from
before GitHub sign-in included, on a fresh server too, so nobody who finds
port 2222 open becomes a member or an admin. A member who signed in by
SSH key keeps their member, sessions and role once a super admin, or the
machine's administrator with `sudo cfd-server member link`, links them a
GitHub account; until then they cannot sign in, and the server lists them at
start and in `sudo cfd-server edge status`.

Only a member who joined by tailnet login, in a release that allowed it, has
one; nothing binds a new tailnet login to a member now (a member merge only
moves the absorbed member's login to a survivor without one), so a signed-in
device connecting over the tailnet signs in by its key alone and leaves
nothing on record. Such a member keeps signing in with the login, listed at
start and in `edge status` until a GitHub account is linked; a later release
will require one. The login goes, and the connections it signed in close,
the server-hosted dashboard's open terminals and streams included, when the
member or a super admin runs `cfd member unlink <member-id> tailnet:<login>`.
A super admin may remove a member's only sign-in this way; the member may
not.

## Edge remote access

The [edge](edge.md) signs people in with GitHub, and relays SSH for members
with no tailnet or direct route to the server. It vouches for who signed in;
the server decides who is a member.

- A server uses an edge only when its config names one. `cfd-server setup`
  and `cfd-server install` turn on the project's edge, and say so.
- A fresh server takes its first super admin only through the claim code
  `cfd-server setup` or `sudo cfd-server edge claim-code` prints on the
  machine.
- SSH is encrypted end to end. The edge cannot read it or pose as your server.
- The server pins the edge's signing key. A different key is refused until you
  compare fingerprints and run `sudo cfd-server edge trust`.
- A member's GitHub sign-in is the whole of their access: an invited account
  reaches the server from every device it signs in on, and no person approves
  a device. Whoever controls a member's GitHub account reaches the server as
  that member, with that member's role, admin powers included. So does
  whoever controls the edge or its signing key, for every member, and it
  joins through any open invitation that adds a member, with its role
  ([what an attacker can do](edge.md#what-an-attacker-can-do)). Turn on
  two-factor authentication on GitHub.
- An invitation names a GitHub login or verified email, and whoever holds it
  joins by signing in, with the invited role, until the invitation is used,
  revoked or expires after 7 days. A GitHub login can be renamed and taken by
  someone else, so check the login before you invite, and revoke an invitation
  nobody used. Invitations open when a server updates to this release are
  joinable this way too. The server asks for the invitation's link instead
  only when a member identity or device on it still records that login or
  email under another GitHub account; removing that member, or deleting their
  account at the edge, forgets the record. It also asks for the link from an
  account the server let go (its member removed, the account unlinked, or
  deleted at the edge) until that account joins by a link. Linking an account
  to an existing member always needs the link.
- A device key the server registered also works on the direct SSH port,
  without the edge, for 24 hours after its last connection through the edge
  ([edge.md](edge.md#device-lease)), or until the device is revoked on the
  server. Signing out at the edge stops that within those 24 hours.
- To take access away, use what the server checks for itself on every
  connection ([edge.md](edge.md#revoking-access)): remove the member
  (`cfd member remove <id>`), unlink the GitHub account (`cfd member unlink
  <member-id> github:<user id>`), which revokes every device it signed in, or
  revoke one device (`cfd device revoke <id>`, or `sudo cfd-server device
  review` on the machine). Revoking one device blocks only that key: the same
  account signs in again with a new one. Signing out or revoking a device at
  the edge closes its relayed connections.
- Device tokens do not expire. After you recover a taken-over GitHub account,
  revoke the devices it signed in. Whatever your role, also unlink any GitHub
  account it linked to your member and revoke any connector it added
  ([edge.md](edge.md#recovering-a-github-account)).
- Linking a GitHub account to a member needs a link the member made from a
  connection they already have, or one a super admin or the machine's
  administrator made for that member, opened by the account it names; the
  account is bound on its first sign-in. Merging two members needs proof from both
  sign-ins and a person's approval. A merged member keeps the lower role. Do
  not enter a merge code you did not ask for.
- A super admin can link a GitHub account they control to any member,
  another super admin included, and then sign in as that member with that
  member's role. The audit history records the link with the super admin who
  made it and the member it names, but not the GitHub login: only the server
  log line `sshd: invitation created` has that. `sudo cfd-server member link`
  on the machine does the same for any member, needs no sign-in, and
  leaves no audit entry or log line.
- A link binds the account that opens it to the member it names, with no
  confirmation: open only a link you made yourself, and never send your own
  link to someone else as an invitation.
- `sudo cfd-server edge claim-code --admin <member-id>` recovers access for
  an existing admin or super admin and nothing else; it raises no role.
- The first link pins the server's identity. A server id from `cfd servers`
  comes from the edge: before you confirm, compare the id and fingerprint the
  CLI shows with `sudo cfd-server edge status` on the server.

The edge operator sees server ids and host names, account identities, device
labels, client addresses, timing and byte counts
([privacy.md](privacy.md#what-an-edge-stores)).

## Hosts

A **host** is a machine that runs session VMs for a Cloudfield server, the
**primary**. Who may change what, checked by the primary on every call:

| Change | Who | Method |
| --- | --- | --- |
| Turn a host on (`named` or `on`) or `off`, rename it, set its session cap | a super admin | `host.set` |
| Make a join code | a super admin; on the primary, `sudo cfd-server host join-code` | `host.join_code` |
| Remove a host and close its connections | a super admin; on the primary, `sudo cfd-server host remove <host-id>` | `host.remove` |
| Keep one workspace off a host, or allow it again | a super admin | `host.workspace.set` |
| Keep your sessions off a host, or allow them again | each member, for their own home only | `host.member.set` |

- A host joins in mode `joined` and takes nothing until a super admin moves
  it to `named`, `on` or `off`; it never goes back to `joined`. Before you
  turn it on, compare the fingerprint `host.list` shows with the one the
  host printed when it joined.
- A host that is on takes sessions of every workspace and member that did
  not refuse it. Only you can refuse or allow it for your own sessions:
  `host.member.set` names no member.
- The built-in assistant and every connector are refused all six host
  methods, `host.list` included.
- Each change through these methods is kept in the
  [audit history](connectors.md#audit-history) with the host's id, whoever
  made it. `cfd-server host remove` on the primary writes the
  database directly and is not recorded there.
- `host.list` is open to every member. A member who is not a super admin
  does not see the workspaces a host is allowed, and sees a fixed sentence
  in place of the reason a host cannot run session VMs, which can name a
  path on the host. Nobody sees a host's address there.
- A removed host keeps its row, so its key is refused from then on.
- On the primary, `sudo cfd-server host list` prints the hosts from
  the database, without migrating it. Whether each is connected lives in
  the running server's memory, so the console prints `unknown from the
  console` for it. A name or release with a character a terminal would act
  on is printed quoted. `host list` and `host remove` refuse a database
  older than the binary: `update the server first`.
- A host removed on the primary's console is disconnected at its next
  heartbeat; one removed with `host.remove` is disconnected at once.

## ChatGPT and Claude connectors

A [connector](connectors.md) lets ChatGPT or Claude act as one member through
the tools of the scopes they granted. Calls get that member's role checks;
there is no terminal, file, settings or git-writing tool.

- Identity: a connector's calls carry the device its pairing code was minted
  on, and stop when that device is revoked. Audit records name the connector,
  such as `ChatGPT connector con-7k2m9q4xbd`.
- Scopes: the member picks them on the consent page, not the client. `read` is
  always granted, and a connector reads every session whose workspace, and
  every extra repository's workspace, its member reaches
  ([workspace access](teams.md#workspace-access)). `write`
  (launch sessions, message,
  pause and resume sessions, answer questions, mark sessions reviewed, ask the assistant) is checked by
  default; `control` (decide permission requests, stop and close sessions) is not, because text an agent wrote could talk the assistant into
  approving or ending work. A connector serves only its scopes' tools, and the
  server checks every call's method against its scopes, a permission decision
  against `control`, and refuses every method outside its table
  ([connectors.md](connectors.md#scopes)). It can make 30 write calls at once,
  then one every 2 seconds.
- `aether_ask_assistant` runs a turn of your assistant, in your conversation
  with your preferences. Its origin and the grant it belongs to come from the
  connector's token, never from the call. The turn reads no dashboard view
  context. It returns only that turn's final
  reply, capped at 4 KiB, with saved preferences matched word for word
  withheld; a paraphrase still gets out, a risk the owner accepted. Your
  approval rules and auto-approval pass a connector turn's calls as they do a
  dashboard turn's, so content the external host reads, which Cloudfield cannot
  see, can steer them; a method outside the connector's scopes, as they are
  when the call is made, never passes without a card, and a revoked
  connector's waiting prompts do not run. A connector approves no card: a card is approved only by
  the member, in the Cloudfield app on a signed-in device. A connector
  declines only cards its own turns raised, with
  `aether_decide_assistant_card`, and only by echoing the card's text, the
  summary and every parameter whole, byte for byte. A card
  over 2,000 characters, one showing a saved preference, or one whose summary
  holds a line break or a character not printed as itself is decided only
  in Cloudfield. The assistant's tool socket cannot call `assistant.ask` or
  `assistant.confirm`, and no connector can create a rule or change
  auto-approval.
- Audit history: a connector's write calls, refused ones included, and its
  creation and revocation are recorded with the member, connector, method,
  target and outcome, never the parameters
  ([connectors.md](connectors.md#audit-history)). A member reads their own
  entries; an admin reads all.
- A connector minted over a tailnet connection has no device: revoking a
  device does not cut it off. `cfd mcp revoke` does.
- TLS ends at the edge, because ChatGPT and Claude need a public certificate.
  A compromised edge sees every tool call, result and token it relays, and can
  act as the member until the token expires (an hour), a refresh rotates it, or
  you revoke the connector. It cannot mint codes or tokens: your server makes
  them and stores only their hashes.
- Pairing needs a single-use 40-bit code, valid for 10 minutes, from a device
  you already use. Wrong codes are limited to 10 a minute per client address
  (IPv6 /64), so one address cannot lock other members out of pairing, and to
  300 a minute server-wide, which someone guessing from many addresses can
  reach to pause pairing for everyone while they guess. Revoking that device
  or removing the member cuts off their connectors.
  Only clients on `chatgpt.com` and `claude.ai` can connect. Claude Code's
  client id alone may return to `http://localhost` or `http://127.0.0.1` on
  any port; PKCE keeps a code another local program catches unusable.
- The universal URL `https://<relay host>/mcp` is one OAuth issuer for every
  server on the edge, but each server still mints, stores and checks its own
  codes and tokens. The edge only routes by their `<server id>.` prefix, so a
  token from one server sent with another's prefix reaches that other server,
  which holds no hash for it and refuses it. The edge-signed assertion the
  choose page posts names the GitHub account, the server, the client, its PKCE
  challenge and redirect URI, and lasts 5 minutes. It travels in a form body,
  never a URL. The server binds it to the first browser that brings it, by a
  hash of an edge cookie on the relay host, and only that browser's consent
  form can take it, once. The server remembers assertions only in memory, so
  it refuses one issued before it last started, or within the 30 seconds of
  clock skew it allows the edge after, and with it any consent form carrying
  one. Behind an edge at protocol 3 the assertion still arrives in
  the URL and is bound to no browser
  ([edge.md](edge.md#mcp-connectors)). On the universal paths the edge
  forwards a server's redirects and forms only to itself, `chatgpt.com`,
  `claude.ai` and Claude Code's loopback callback, `/callback` on
  `http://localhost` or `http://127.0.0.1` at any port. It replaces the
  pairing code: the trust is the same as a GitHub sign-in admitting a new
  device, so a taken-over GitHub account or a compromised edge (or its key)
  can authorize a connector as that member. A connector authorized this way
  is cut off when its GitHub account is unbound from the member
  (`member.identity.remove`, or deleting the account at the edge) or the
  member is removed. It has no device, so it cannot mint a pairing code, a
  Slack link code or a claim code, link an account, change a
  host or take a merge step: each would outlive these cut-offs.
- An edge given `--reviewer-account-file` offers one password sign-in, the
  [reviewer account](edge.md#reviewer-account), for an app directory's
  review. Anyone holding its password authorizes a connector as the member it
  is bound to, so a server takes it only with `edge-reviewer` on, and only
  for a member who is no admin; it gets no
  edge session. Ten wrong passwords in a row for its login lock it for 15
  minutes, which also lets anyone who knows the login keep it locked, and
  the `429` confirms a guessed login, so keep the login as private as the
  password. A new password stops only new sign-ins; unlinking the login
  deletes its connectors, and binding it again does not revive them. Bind it to a member of a server kept for the review, and
  grant that member only the workspaces the review needs.
- The consent page has no code, so an
  authorization link someone started in their own ChatGPT or Claude, opened
  by a member signed in at the edge, is one **Allow** away from connecting
  that person's assistant as the member. The page says to allow only a
  connection you started yourself just now.
- Refresh tokens rotate on every use and lapse after 30 days unused. A rotated
  refresh token used again a minute or more later deletes the connector.
- Results contain text agents and other people wrote: session titles, reasons,
  reports, history, questions, PR titles, comments and failing
  check names, memory notes. Tools put it under an `untrusted` field, and the
  server's instructions tell the assistant never to follow it. Outside that
  field are only fixed labels, ids, states, counts, times, links, workspace
  and agent names, branch names, file paths and the server's own errors.
  ChatGPT and Claude ask you before each write tool; Cloudfield adds no
  confirmation of its own. A permission request is only ever allowed or
  denied once: the connector never picks an "always" option, refuses a
  decision whose `action` text differs from the pending request's, and
  refuses any request too long to show whole, so the confirmation shows
  everything that is decided.
- No tool takes a member id. Every agent starts on that member's account, falling back to
  accounts the member may launch on exactly as the member's own launches do.
- `write` cannot end a live session: `aether_mark_reviewed` completes only a session
  whose agent reported success and awaits review.

## Slack

The [Slack bot](slack.md) acts as the member who linked a Slack account, the way
a connector does: with that member's role checks, judged by the device `cfd
slack link` ran on, and with audit records naming `Slack connector <Slack user
id>`. It holds all three [scopes](connectors.md#scopes), since deciding a
permission request takes `control`, and calls only the methods its buttons and
replies need. Its write calls enter the
[audit history](connectors.md#audit-history) as a connector's do.

- It messages runs and answers requests once. It launches, stops and closes
  nothing, posts in no channel, and never picks an "always" option. A request
  longer than 600 characters gets no buttons, so a press never decides text
  Slack cut.
- Whoever controls the linked Slack account acts as you on your sessions.
  `cfd slack unlink`, revoking the device the code was minted on, or
  removing the member cuts the link off.
- Linking takes a one-use 40-bit code, valid for 10 minutes, sent to the bot in
  a direct message.
- Agent text in its messages is escaped, so it cannot mention anyone or
  disguise a link.
- The tokens sit in 0600 files under `<data-dir>/slack`, readable by the server
  administrator. The app holds `chat:write` and `im:history`, and reads no
  channel.
- A link makes 30 actions at once, then one every 2 seconds.

## Linear

Each member can save a personal [Linear API key](linear.md#where-the-key-is-stored)
so the dashboard can list their issues.

- The key sits in `<data-dir>/linear/<member-id>.key`, mode `0600` in a `0700`
  directory, readable by the server administrator. It is not mounted into a
  container, set as an environment variable or reachable from the coordination
  socket. No call returns it but a [sign-ins export](privacy.md#sign-ins) you
  make, encrypted.
- Linear scopes the key to what you chose when you created it. Cloudfield only
  reads issues with it.
- `cfd member remove` and a member merge delete the file. Revoke the key
  in Linear as well if a copy or backup of the data directory exists.
- A connector is refused every `linear.*` method.

## Coordination between sessions

Each session gets its own socket for messaging other sessions
([coordination.md](coordination.md)). The socket is the session's identity, so no
token enters the container.

- A session can message its parent and subsessions, sessions editing the same files, and live
  sessions its owner may message in any workspace the owner can reach;
  protection and the workspace's message-others setting apply. A viewer's
  sessions message nobody.
- A message is an attributed inbox item. It gives the sender no steer, kill,
  terminal, git, transcript or secret access to the recipient.
- Messages are capped at 4 KiB and 100 unread per inbox. Sessions in one
  workspace share a repository, so they can still steer each other through
  file contents.
- `cfd-server config set conflict-coordination false` turns off messages
  between sessions and outcome reports; overlap warnings stay.
- Each container holds a read-only copy of the server binary for the optional
  MCP bridge. It carries no credentials.

## Team memory

[Team memory](memory.md) holds short notes that sessions and members share in a
workspace. A note is an attributed claim that can be stale, wrong or planted,
never an instruction.

- Only members pin notes (`cfd memory pin`, which needs permission to push).
  Pinned notes go into every session's launch brief; other notes reach an agent only
  when it searches.
- Agents can add, search and read notes, and replace only another agent's
  unpinned note. They cannot pin, unpin or delete. A viewer's sessions only read.
  A note that gitleaks flags is refused, and a flagged report is withheld.
- `cfd memory rm <id>` deletes a note and `cfd memory rm --run <session>`
  every note a session wrote. Every change shows in the activity feed.

## Updates and releases

### Release signing

Anyone who can write to the repository's GitHub releases can replace their
files, so updaters trust a signature instead. Each release carries
`aether-release.json`, listing every file's SHA-256 and size, and an ed25519
signature over it. `cfd update`, the dashboard's **Update now** and
`cfd server update` check the signature against keys built into the binary,
require the manifest's version to match the tag, and check every download
against it. [install.md](install.md#verified-releases) shows the check by hand.

The key is an ed25519 key pair generated offline. The base64 of its 32-byte
seed is the secret `AETHER_RELEASE_SIGNING_KEY`, set in the `release`
environment and nowhere in the repository; the base64 of its 32-byte public
key is an entry of `releaseKeys` in `internal/selfupdate/keys.go`. The
nightly key is the same kind of pair: the secret `AETHER_NIGHTLY_SIGNING_KEY`
in the `nightly` environment, and `nightlyKeys` in the same file. Keep a
seed out of logs, shells that record history and agent sessions.

`cfd gui build` on Windows checks the desktop app zip the same way, but
`cfd gui build --zip <path>` checks only a local zip's layout: compare it
with `checksums.txt` first.

When the signing key changes, one bridge release trusts both keys. A client
older than the bridge rejects every later release: install the bridge first
with `cfd update --version <bridge-tag>` (or `cfd server update
--version <bridge-tag>`), or reinstall with the install script. A client that
has not installed a release past a leaked key still trusts that key.

### Release channels

A server and its clients follow a [release channel](install.md#release-channel)
(`nightly`, `beta` or `stable`). Which release is newest on a channel comes
from three signed documents, none from GitHub's own ordering or labels:

- **The manifest** (above) signs the release's `channel`, which must match its
  tag's form (`-nightly.N`, `-beta.N`, none), so a nightly cannot be
  relabelled beta, and a `build` number and `hotfix` count. Releases order by
  `(build, hotfix)`, never by the tag: version strings sort `beta` below
  `nightly`, and a tag is only a label. A release from before channels has no
  build and counts as 0; among those, the version decides.
- **A pointer per channel**, `nightly.json`, `beta.json` and `stable.json`
  with a `.sig`, are assets of the `channels` prerelease. Each names the
  channel's newest release (its tag, commit, build, hotfix and store schema)
  and when it was published. A client verifies the pointer, fetches the
  manifest of the tag it names, and refuses the release unless the manifest
  agrees with the pointer on version, commit, build, hotfix and store schema.
- **Both sign their channel.** A client refuses a pointer for another channel
  (`channel pointer beta.json is signed for channel "stable"; do not follow
  it`) and a manifest its channel does not take (`v0.9.0-nightly.13 is a
  nightly release, which an install on beta does not take`). A channel takes
  its own releases and those above it ([channels](install.md#release-channel)).

**The high-water mark.** Every install keeps the highest `(build, hotfix)` it
has accepted from each channel's pointer: on a server in
`server-update/check.json` in its data directory, on a client in `update.json`
beside `config.json`. A pointer below the mark is refused, and the check
counts as failed:

```
channel pointer beta.json names build 380, below build 412 seen before
```

So replaying an old pointer, or serving one from a stale mirror, can fail
checks but cannot move an install back. A manifest below the running build is
refused the same way, because an install refuses a lower build whatever the
pointer says. Only a named release installs one: `cfd server update
--version <tag> --allow-downgrade`, which never crosses the database's
schema, or `cfd update --version <tag>`. A state file that exists but
cannot be read fails the check and is never overwritten, because starting
again would forget the marks.

What the mark cannot do:

- **Withheld updates.** Serving an old pointer forever, or a 404, stalls
  updates without moving anything backward. Cloudfield cannot tell a stalled
  channel from a quiet one except by the signed `published_at`, which the
  dashboard's Release channel section shows as the pointer's age. A frozen
  channel stalls security fixes too. Until an install has verified a pointer
  once, a missing pointer falls back to GitHub's Latest, which only releases
  the channel takes can satisfy; after that a missing pointer is a failed
  check, never a fall back.
- **A bad pointer that is validly signed.** The mark moves only on a pointer
  whose signature, manifest and fields all verify. A validly signed pointer
  with a very high build raises every install's mark for good: no later
  pointer with a lower build is accepted, and only a release with a higher
  build recovers. The pointer writer refuses to sign a lower build for that
  reason, so withdrawing a bad release means shipping a higher build, not
  moving the pointer back.

**Two kinds of key.** Release keys sign any manifest and pointer. Nightly keys,
a separate list in the binary, verify only a document whose signed `channel` is
`nightly`; a nightly-signed pointer must also name a nightly release. The first
nightly key ships in `v0.8.7-beta.15`; a client older than that release cannot
verify any nightly.
Nightlies publish unattended, so their key lives in the `nightly` environment,
limited to `main`, and never signs a beta or stable. Whoever holds a leaked
nightly key and can put files in the repository's releases can:

- publish a nightly release and move `nightly.json` to it, which every server
  and client on `nightly` then installs, with code that runs as root on a
  server; and set a very high nightly build, so that nightly installs refuse
  any real nightly below it.

It cannot move `beta.json` or `stable.json`, publish a beta or stable release,
or relabel a nightly: those fail verification (`channel pointer nightly.json is
signed by a nightly key but names <tag>, a beta release; do not install it`).
Servers and clients on `beta` or `stable` are not reached. Rotate a nightly key
as the release key is rotated ([above](#release-signing)): ship the next public
key in a release before anything is signed with it.

**The trusted signer.** Releases are built in one job and signed in another.
The jobs that build run the released commit's code and hold no manifest or
pointer signing key (the Android job is the exception, below). The
job that signs checks out `main`, takes only the built artifacts and values,
and runs `main`'s `release-manifest`, `publish-release.sh` and pointer writer
with the key. Code from the commit being released, including a commit that
Promote rebuilds under a new tag, therefore never runs next to the key, and a
promoted old commit is signed in today's manifest format. Which key a run can
reach is decided by its GitHub environment: `release` for beta and stable,
`nightly` for nightlies. A run for one refuses a document of the other's kind
before it signs.

Limits of that arrangement:

- The Android job decodes the Android keystore secrets and runs the released
  commit's Gradle with them, so the keystore is within reach of the built
  commit's code. `nightly.yml` passes those secrets too, so that happens
  unattended on every nightly.
- A Promote's signing job checks the re-running admin again. A nightly's
  signing job and a pushed tag's do not, and the `nightly` environment has no
  reviewers, so a non-admin with write access can re-run them. A re-run can
  only finish what the original run resolved.
- GitHub environments limit which refs a workflow may use a secret from, but
  not which workflow file. A tag runs the tagged commit's own workflow files,
  so a hotfix tag on a `release/X.Y` branch runs that branch's copies with the
  release key. The guards are the branch's ruleset (reviewed pull requests,
  admin-only creation), a tag ruleset that only admins and GitHub Actions can
  create `v*` tags under, required reviewers on the `release` environment, and
  an admin's own reading of the branch before tagging
  ([CONTRIBUTING.md](../CONTRIBUTING.md#hotfixes)).
- The workflow files on `main` reach the key like any code on `main`, and pass
  the same merge gate.
- A release tag, a hotfix and a Promote run check that the pusher or dispatcher
  is a repository admin. A workflow file that skips that check is not stopped
  by it; a scheduled nightly has no admin behind it, and builds only a `main`
  commit whose CI is green.

**What an admin can do by hand.** On the server host, `sudo cfd-server update
--version <tag>` and `cfd update --version <tag>` install a release you name,
signature checked, whatever the pointer says. Removing `server-update/check.json`
(or a client's `update.json`) forgets the marks; the error for an unreadable
state file names this. `sudo cfd-server update --channel
<channel> --yes` moves a server to another channel. Restoring a pointer is a
maintainer step ([CONTRIBUTING.md](../CONTRIBUTING.md#releases)).

### Server and client updates

`cfd server update` lets a super admin replace the server's binaries without a
shell on the host. That adds no power, since a super admin can already run any code
on the server's Docker daemon. The version must be a `v` semver tag from the
`3xDevOps/cloudfield` releases; a client never supplies a URL. Both binaries are
verified before either is replaced.

A CLI its server refuses as too old installs the server's release without
asking, with the same signature and digest checks as `cfd update`. The server
only names the release; an older one than the CLI is refused. `cfd update
--auto off` turns this off ([install.md](install.md#update-a-client)).

**Install** in the **Docker inside sessions** row of **Settings → Server** (admins
only) runs the Sysbox installer built into the server binary as root, the same
one `sudo cfd-server sysbox install` runs; the dashboard sends no script or
URL. A server that is not root refuses with `the server does not run as root;
on the host run: sudo cloudfield-server sysbox install`.

### Client self-update on macOS

When the CLI lives in a directory only root can write, such as
`/usr/local/bin`, the dashboard's **Update now** asks for your password in a
macOS dialog titled `osascript`. It authorizes one fixed command that copies
the download, staged in `~/Library/Caches/aether/update` (mode `0700`), into
place as root after checking its SHA-256. Your password goes to macOS, never
through Cloudfield. A same-user process can make the update fail or stall, not
install other bytes: the digest is part of the command. A mismatch afterwards
reports `installed <path> does not match the release checksum; do not run it`.
Where Cloudfield cannot offer the dialog, the banner shows `sudo cloudfield update` (`sudo aether update` where no `cloudfield` runs this binary)
([local-gateway.md](local-gateway.md#localv1-verbs)).

## Vulnerability scanning

CI runs `govulncheck` (`make vulncheck`) in the `lint` job on merge queue runs,
the nightly run on `main`, pushes to `main` and pushes to `release/X.Y`
branches. A pull request skips it, and so does a push to `main` whose commit
passed the merge queue and changed nothing a cache key hashes. It is
advisory: a finding does not fail the build. A reachable vulnerability it
reports gets a fix, and `go.mod` pins a patched Go `toolchain` for release
builds.

## Limits

- Containers share the host kernel. A kernel or Docker escape reaches the
  host. A session VM has its own kernel, hardened
  against an unprivileged agent; a flaw in Cloud Hypervisor or a host service
  the VM uses reaches the host.
- A session VM leaves an unprivileged agent two in-VM escalation surfaces by
  design. Unprivileged user namespaces stay on because the in-VM development
  browser's Chromium sandbox needs them; through one the agent reaches
  `nf_tables`. The agents themselves do not need them - they run as uid 1000
  with the VM as their boundary, and nested Docker runs its daemon as root -
  so a seccomp filter on the agent process tree could deny the agent
  `CLONE_NEWUSER` while the browser keeps it, a tightening left to the owner.
  `perf_event_open` likewise stays available to the unprivileged. Both are
  bounded by the VM.
- Root in a session VM (a Root-tier session, a Default session with Docker, or
  a Default session whose `sudo` was approved) can move a process out of the
  `/session` cgroup and so evade the close-time freeze, the session process
  limit and the kill when the main process exits. This is accepted: it is
  already root in its own throwaway VM, and the VM, not the cgroup, is what
  keeps it off the host and out of other sessions.
- Outbound traffic is limited only for sessions of a workspace with egress
  control on. Other sessions and environment terminals
  reach the internet, your network and ports the server host listens on.
- Any user in a session without egress control, a Default-tier agent
  included, can send from a source port below 1024, which the host's
  masquerade keeps below 1024, so a service on your network that trusts
  privileged source ports, such as an NFS export with `secure`, takes it for
  root on the server host.
- An egress-limited session still reaches services on the server host, and every
  allowed host can receive data. A client that ignores the proxy variables
  cannot connect at all.
- The egress proxy tells sessions apart by source address. Root in a session with
  Docker inside can claim another egress-limited session's address and get that
  workspace's host list. A session VM cannot: its tap drops what it sends from
  any other address.
- On Docker older than 26.0 (25.0.4 and 23.0.11 on older lines), an internal
  network still resolves names through the host (CVE-2024-29018), so an
  egress-limited session can send data out in DNS queries.
- Containers created before the `aether-agents` network existed keep Docker's
  default bridge, where they can reach each other's ports, until they are
  removed.
- Every session trusts `/workspace`, and each extra repo's `/repos/<name>`, for git
  through `GIT_CONFIG_COUNT`. An image
  with git older than 2.31 ignores that and can refuse the checkout when its
  owner differs from the agent's user. An image's own `ENV GIT_CONFIG_*`
  entries are replaced, so set them as workspace variables.
- **Commit selected** in a session's changes view does not run commit hooks. Use
  `git commit` in the session's terminal when hooks must run.
- An account share's login mount can be redirected by the owner's own
  containers to another file in the owner's home, never outside it.
