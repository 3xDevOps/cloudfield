# Member environments

Every member has an environment: their own sandbox on the server where agent
CLIs and system tools are installed, and from which every session they launch
starts. Read this to install tools for your agents, save them, and understand
the limits on what a session can use. Terms such as member, session and workspace are
in the [glossary](README.md#concepts).

```mermaid
flowchart LR
    std["Standard image"] -->|"used until you save"| env["Your environment"]
    env -->|"Save environment"| saved["Your saved image"]
    saved -->|"new sessions start from it"| run["Each session's sandbox"]
    std -.->|"if nothing is saved"| run
    home[("Your home directory")] --- env
    home --- run
```

Your **home directory** is a folder on the server, mounted as `$HOME` in your
environment and in every session you launch ([environment-home.md](environment-home.md)).
Before you save, only the home is shared. After **Save environment**, new sessions
also get the software you installed outside it.

## The standard image

When you have saved nothing, your environment and your sessions start from the
server's standard image. It is Ubuntu 24.04 and its contents are defined in
[`images/standard/Dockerfile`](../images/standard/Dockerfile). It includes bash,
build-essential, curl, Docker, Git, the GitHub CLI (`gh`), `ssh-keygen`, jq,
Python 3, ripgrep, sudo, Go, Node and npm (via fnm), uv and Rust (via rustup).
It does not include `rsync`.

Your environment and your sessions run as uid `1000`, with your home at `/root`.
In your environment `sudo` needs no password; in a session it depends on the session's
[permission tier](security.md#permission-tiers).

The server uses the image tagged for its own release, from
`ghcr.io/3xdevops/cloudfield-standard:<tag>` when the release's signed manifest
(`cloudfield-release.json`) lists that image, and from
`ghcr.io/3xdevops/cloudfield-standard:<tag>` when it does not, as every release
before the `cloudfield-*` images does. The server reads the manifest once at
start; when it cannot (`serve` logs `session images keep their cloudfield-*
names`, or `CLOUDFIELD_NO_UPDATE_CHECK` is set) it uses the `cloudfield-standard`
name. The manifest lists both names at one digest, and only those two
release images get a second local tag: Docker tags the `cloudfield-*` image it
pulls or finds at that digest as its `cloudfield-*` name, and takes a missing
`cloudfield-*` name from a local `cloudfield-*` image at that digest instead of
pulling it; the session VM image store tags the `cloudfield-*` name when it pulls
the `cloudfield-*` one at that digest. So a start that cannot read the
manifest finds the image on the host without a pull. When the
`cloudfield-*` pull fails (a refusal, a missing package, the network), Docker
and the VM image store pull `cloudfield-standard@<digest>` (or `cloudfield-browser`) at
the manifest's digest, never by tag, use it under the `cloudfield-*` name and
log the failed pull's error with `the old name at the same digest is used
instead`; when that fails too, the session's reason ends with the
`cloudfield-*` name, why its pull failed and the `cloudfield-*` repository, and
the server log has both errors in full. A pinned image gets no such fallback. The
tag is local and never pushed. A change of name between starts keeps your environment and its
unsaved changes. A container keeps the name it started from; the hourly
cleanup keeps both names while either is used and removes them together. An
admin can point the server elsewhere with `--standard-image`; a pinned image
is used and fingerprinted by its own name only, and gets no second tag. A team image should keep `gh` 2.81.0 or newer, `ssh-keygen`,
`/bin/sh`, and glibc with bash, curl and tar (editors need them, see
[terminal.md](terminal.md#editors)).

### Git in session environments

Cloudfield commits for a session with the Git in the session's sandbox. Stock
Ubuntu
24.04 Git is enough. These commits do not run commit hooks, so if your
repository needs hooks, run `git commit` in the session's terminal. A custom image
whose Git lacks prepared reference transactions (`git update-ref --stdin`
with `prepare`) fails the commit with Git's own error and no fallback. Install
a newer Git in your environment and save it, or
[reset to the standard image](#reset-to-standard).

### Updating the standard image

`cfd server update` brings the matching standard image
([install.md](install.md#upgrading)). It reaches you only after two steps:

1. A saved environment wins over the standard image. Run `cfd env reset`
   (this discards what you installed outside the home), or update the tool
   yourself in your environment and save again.
2. Stop and reopen your environment and start a new session. A container keeps the
   image it started from.

An admin who set `--standard-image` has to move it to a newer tag or digest. A
reused tag such as `:latest` also needs `docker pull` on the host, except with
`session-runtime vm`: the VM image store fetches a reference once and keeps
it, so only a new tag or digest reaches VMs.

```sh
sudo cfd-server config set standard-image <a newer image> && sudo systemctl restart cloudfield-server
```

Where `cfd-server` is not found, type `cloudfield-server`, the same command
([Old names](install.md#old-names)).

## Install tools in your environment

Run `cloudfield terminal` on your computer or select **Environment** in
the dashboard. In the environment, update the package lists before you
install a tool. For example, install the PostgreSQL client.

```sh
sudo apt-get update && sudo apt-get install -y postgresql-client
```

Tools under `$HOME` (for example `~/.local/bin`) are available to sessions at once.
Anything installed elsewhere in the container reaches sessions only after you save
the environment. The header reads **Installs here reach agents after you
save.** until you do. `/tmp` is scratch space that saving never captures
([environment-home.md](environment-home.md#what-persists)).

The workspace's setup script and variables apply to sessions, not to this terminal
([Workspace environment](#workspace-environment)). See
[terminal.md](terminal.md) for the terminal itself.

## Save the environment

Leave the environment running. Select **Save environment** on the
**Environment** page or run this in a second shell on your computer.

```sh
cloudfield env save
```

Saving pauses the terminal for a few seconds while Docker commits it. The
command prints `saved <tag>`, then `new sessions and terminals start from this
environment`. The image is stored on the server's Docker daemon and is never
pushed to a registry.

- New sessions, workspace shells and the next environment open use the saved image.
  Running containers keep theirs.
- Each save replaces the previous one as your saved image. The new image
  records a previous image: the saved image your environment was created
  from, or, when it runs the standard image, the image new sessions started
  from until then. Cloudfield keeps that one on the server and removes older
  ones, and any saved image left in Docker without a tag. One a container
  still uses is removed by the hourly cleanup after that container is gone.
  To fix a bad save, repair it and save again, or reset.
- The server copies your saved image in the background to each
  [joined machine](security.md#joined-machines) that is
  turned on and takes your sessions. Until a machine has the copy, sessions
  that start from the image run on the main machine, and one launched on that
  machine by name is refused with `has no copy of your saved environment yet`.
  A machine you keep your sessions off gets no copy, and one that has it
  deletes it once no session VM uses it. A machine with too little free disk
  takes no further copies.
- The new image also records the standard image your environment started
  from, and the id the runtime reports for it, as the labels
  `cloudfield.standard-image` and `cloudfield.standard-image-id`; later saves keep
  them. An image saved before Cloudfield recorded them has neither, and a
  [recipe](#recipe) drafted from it names no standard image. The
  standard image lists its own manual apt packages, the SHA-256 of each of
  its apt source files, and the paths under `/usr/local` and `/opt` in
  `/usr/share/cloudfield/baseline`, and every image saved from it keeps that
  list.
- Every save is checked before it becomes your saved image
  ([Saved image checks](#saved-image-checks)).
- Saving needs a running terminal. If it is stopped, `cfd env save` fails
  with `environment terminal is not running`. Open it with `cfd terminal`,
  check your changes are there, then save.
- The environment survives a stop, a shell exit and a server
  restart, so unsaved changes stay until you reset. Cloudfield recreates the
  container, and the unsaved changes are lost, when the next open finds
  different settings than the container was created with (the standard image,
  environment variables, mounts, user or resource limits). Save before an
  admin changes them.
- Upgrading to the release that moved the assistant into its own container
  changes the environment's mounts (it no longer mounts the assistant's tool
  socket), so each environment is recreated once at its next open after it
  stops. Save first to keep unsaved changes.
- Upgrading to the release with [permission tiers](security.md#permission-tiers)
  changes the environment's user from root to uid `1000`, so each environment
  is recreated once at its next open. An environment still running as root
  through the upgrade is stopped and recreated at the first open after a
  session of yours holds your home as uid `1000`, since both cannot write it
  under different users. Save first to keep unsaved changes.
- Upgrading to the release that moved a VM environment's `/tmp` onto its
  data disk changes the environment's mounts under `session-runtime vm`, so
  each such environment is recreated once at its next open after it stops.
  Save first to keep unsaved changes.
- Upgrading to the release that adds Claude Code's managed settings file
  ([harnesses.md](harnesses.md#claude-code)) changes the
  environment's mounts, so each environment is recreated once at its next
  open after it stops. Save first to keep unsaved changes.

### Saved image checks

After the commit, Cloudfield reads every file of the new image. An owner uid or
gid above 65535 has no owner inside a container, and under Sysbox no
container starts from such an image. If any file has one, the save fails,
for example:

```
scheduler: save environment: nothing was saved, because the committed image would not start: 3 paths are owned by a uid or gid above 65535, which no container can map (3 owned by 231072:231072; for example /etc, /etc/passwd, /usr). Your environment and its unsaved changes are kept, and new sessions still start from your saved image <tag>. Run cloudfield env save again; if it fails the same way, see "Saved image checks" in docs/environments.md
```

The rejected image is removed. Your saved image does not change, and your
environment keeps running with its unsaved changes. Such owners are host
uids, not ones a container sets: in this example `231072` is the host uid
Sysbox maps container root to. If saving again fails the same way, report it to
an admin. On the server host they can list such paths in any image, such as
a saved image from before these checks:

```sh
c=$(docker create <tag> true)
docker export "$c" | tar tvf - --numeric-owner | awk '{split($2,a,"/"); if (a[1]>65535||a[2]>65535) print}'
docker rm "$c"
```

The check reads the whole image, so a large environment takes longer to
save, up to 10 minutes before the check gives up. Your environment keeps
running meanwhile, and sessions can launch. If the check itself fails, the
save fails with `could not be checked` and the check's error, and nothing
changes.

On a host where every commit captures such owners, every save fails this
way: the check stops a broken image from replacing your working one, but it
does not fix the host.

### When a saved image cannot start

An image saved before these checks may still hold such owners. A container
from it then fails to start with `value too large for defined data type`, or
with a `mkdirall` `permission denied` on one of the image's own directories.
Cloudfield then starts that session, or your environment terminal, from your
previous image, or from the standard image when there is none or it fails
the same way. A session's status names the images that failed; the
terminal shows nothing, and only the server log records its fallback:

```
Saved image <name> cannot start (value too large for defined data type); this session uses your previous saved image <name>. Save your environment again to replace it.
```

Open your environment, which now runs the same fallback image, and save it
again. Cloudfield skips a failed image only after another image started, and
remembers it until the server restarts. When the standard image fails the
same way, the image was not the cause: the launch fails with the runtime's
own error and Cloudfield forgets the failed images. A `permission denied` under
a directory mounted into the container, such as your home, is never blamed
on the image.

The status shows from the session's start until the agent reports its own
state.

## Reset to standard

Open **Environment actions** (`⋯`), then **Reset to standard…** (offered once you
have saved an image), or run `cfd env reset`. Reset destroys the container,
forgets your saved image and removes it and your previous image from the server. Files outside your
home are lost. The next open and all new sessions use the standard image.

On a terminal the command asks
`This destroys your Environment's sandbox, unsaved changes and saved image. Your home stays. Reset? [y/N]: `.
Anything but `y` or `yes` prints `cloudfield: cloudfield env reset: nothing was reset`
and exits 1. Without a terminal it needs `--yes`, or it fails with
`cloudfield: --yes is required because cloudfield env reset destroys your Environment's sandbox, unsaved changes and saved image: cloudfield env reset --yes`.

**Stop…** in the Environment toolbar (`cfd terminal stop`) only stops the container. Your
home, saved image and unsaved changes stay.

### When a saved image is missing

Saved images live only in the server's Docker. If an operator removes yours,
your sessions and terminal fail with an error that names the missing tag:

```
scheduler: saved environment image "<tag>" is missing from the runtime; run cloudfield env reset to return to the standard image
```

Cloudfield does not fall back to the standard image silently. Run `cfd env reset`.

## Recipe

A recipe is a setup script you keep in your home at `~/.cloudfield/environment.sh`
and run yourself. It is how your environment moves to a newer standard image
or to another Cloudfield server, where a saved image cannot follow (a server
moved to hardware of the same CPU architecture can carry it:
[install.md](install.md#what-lives-in-the-data-directory)). Cloudfield never
runs it.

Draft one from what your environment holds:

```sh
cfd env draft
```

The command starts your environment if it is stopped, as `cfd terminal
exec` does, and runs read-only commands in it with `/bin/sh` and a fixed
`PATH`, not your login shell, so your shell start-up files do not run. It
prints the draft on standard output and the next step on standard error. It
writes the draft to `~/.cloudfield/environment.sh`, executable, only when that
file does not exist; otherwise nothing changes, and `cfd env draft
--overwrite` replaces it.

The draft starts with `#!/bin/sh` and `set -e`, and its header names the
standard image your environment started from, and says so when your saved
image could not start and the environment runs an older one. It holds:

- apt packages marked manual (`apt-mark showmanual`) that the standard image
  does not mark manual, as `sudo apt-get install -y`. Names only, no versions.
- A `TODO` line for each apt source file the standard image does not have, or
  has with other content (`/etc/apt/sources.list` and the `.list` and
  `.sources` files in `/etc/apt/sources.list.d`). Add those sources by hand
  before the install line: the draft never copies a source, whose address
  can hold a token, nor its key.
- Global npm packages: from your npm prefix as `npm install -g`, from the
  image's Node as `sudo npm install -g`. npm, corepack and the agents and
  adapters Cloudfield installs are left out; a package `npm link` put there
  gets a `TODO` line instead.
- Paths under `/usr/local` and `/opt`, two levels deep, that no apt package
  owns and the standard image does not have, as comments with their size.
  Nothing says how they were installed: add that command yourself.

A name that is not a valid package or source name, and a path with a control
character, a Unicode format character or invalid UTF-8, is left out with a
`# not listed, unexpected name` line that shows it quoted. When a command fails, the draft says
`# Could not read the <what>; none are listed.` instead of listing nothing.
Anything else is missing: a file copied to `/usr/bin`, an edit in `/etc`, a pip
or cargo install outside your home.

The standard image lists its own packages, the SHA-256 of its apt source
files, and its paths in `/usr/share/cloudfield/baseline`. An environment from an
image without that list, a standard image built before it or a saved image
made from one, gets no packages and no paths in its draft, because compared
with the wrong base most of them would be wrong, and a `TODO` line for every
apt source file. `grep Commandline: /var/log/apt/history.log` in your
environment shows the apt commands run there.

Edit the recipe in **Files** or the terminal, then rebuild a fresh
environment from it. On your computer:

```sh
cfd env reset
cfd terminal
```

In the environment's shell that opens:

```sh
bash ~/.cloudfield/environment.sh
```

Leave that shell running: when the `main` shell exits, the environment stops,
and a save needs it running. In another shell on your computer, or with
**Save environment** in the dashboard:

```sh
cfd env save
```

On another server, put the file in your home there and do the same.
`cfd export` carries the recipe, and `cfd import` writes it
into your home there and never runs it
([privacy.md](privacy.md#portable-export)).

A recipe runs as you, with passwordless `sudo`, beside your agent and GitHub
logins, outside [egress control](#egress-control). Anyone who can write your
home can change it, your own sessions included. Read it before you run it.

## Docker inside sessions

The standard image has the `docker` CLI, `dockerd`, `docker compose` and
`docker buildx`. When the server host has the
[Sysbox](https://github.com/nestybox/sysbox) container runtime, each session except
an Isolated one, and each environment terminal, starts its own `dockerd`. It
needs no `--privileged` and no host Docker socket, so `docker run`,
`docker build` and `docker compose up` work as on a laptop.

An admin turns it on with the **Install** button under **Settings → Server**
(admins only), by accepting the Docker-inside-sessions question in `cfd-server
setup`, or on the server host:

```sh
sudo cfd-server sysbox install
cfd-server sysbox status     # prints on or off
```

The host must be Ubuntu or Debian on amd64 or arm64, run Docker, and have Linux
5.19 or newer or the `shiftfs` module. Otherwise the install stops and changes
nothing with `Docker inside sessions is unavailable on this host: <reason>`.
[install.md](install.md) covers the server side.

`--container-runtime` (config key `container-runtime`) defaults to `auto`: use
`sysbox-runc` when Docker has it, checked once a minute. `runc` never uses
Sysbox. Any other value names a runtime registered in Docker. To opt out:

```sh
sudo cfd-server config set container-runtime runc
sudo systemctl restart cloudfield-server
```

What to expect:

- Existing containers keep their runtime. After Sysbox is installed, new sessions
  and terminals get Docker within a minute. Reopen an open environment
  terminal.
- Images, containers and volumes inside a session are deleted with its container,
  and `cfd env save` does not keep them.
- A port published by an inner container is on the session's own network. Reach it
  at `127.0.0.1`.
- Inner containers resolve names through `8.8.8.8`: the session's own resolver,
  `127.0.0.11`, answers only inside the session. Where `8.8.8.8` is blocked, pass
  `docker run --dns <your resolver>`. With [egress control](#egress-control)
  on, inner containers need the proxy variables instead.
- If `dockerd` cannot start, the launch fails with `runtime: dockerd did not
  become ready (exit 1): <last lines of the log>`. The full log is
  `/var/log/cloudfield-dockerd.log` in the container.
- Without Sysbox the CLI has no daemon: `Cannot connect to the Docker daemon at
  unix:///var/run/docker.sock. Is the docker daemon running?`
- A saved image from before Docker joined the standard image has no CLI.
  Install it with `sudo apt-get update && sudo apt-get install -y docker.io
  docker-compose-v2 docker-buildx` and `cfd env save`, or `cfd env reset`.

How the boundary differs from the host is in
[security.md](security.md#the-agent-container).

## Resource limits and launch admission

Each new session and environment gets a ceiling on CPU, memory and
processes. An admin changes the defaults with `cfd-server serve` flags:

| Flag | Default (`0`) | What it limits |
| --- | --- | --- |
| `--run-cpus` | Up to 8 cores, capped at the host's CPU count | CPU |
| `--run-memory` | 8 GiB (`8589934592` bytes) | Memory. A ceiling, not a reservation. |
| `--run-pids` | 4096 | Processes and threads |

```sh
sudo cfd-server config set run-memory 12884901888   # 12 GiB
```

A session's memory and CPU use against these limits, and its disk use
against `--run-disk`, show as bars under its message box in Chat
([Enhanced sessions](enhanced-sessions.md)), as rows in the session's
Details, and in **Insights › System**.

An admin can also set the limits from **Settings → Server → Session limits**,
which calls `server.run_limits`. Limits saved there replace the flags for
containers created afterwards, one field at a time; clear a field to fall
back to the flag or the default. A single session lowers them under
**Session limits** in **New session** (`limits` on
`run.launch`; CPUs, memory in GiB, processes). An empty field follows the
server limit. A number above the server limit gets the server limit, and
the launch says so; only a super admin's launch may go above it. Lowering
the server's limits does not change sessions that exist. A launch that is
waiting for room keeps the limits it set itself; its empty fields follow
the server's limits when it starts.

For session VMs, an [operator](install.md#operator-managed-servers) can
set `settings.boot_vcpus` and `settings.boot_memory_bytes` in the file
selected by `--operator-file`. Each replaces the corresponding flag as
the default and caps every new VM, including a super admin's launch.
The smaller of that setting and the corresponding operator limit applies.
For example, `"boot_memory_bytes": 17179869184` sets a 16 GiB ceiling.
A queued launch is checked again when it starts. Check **Settings →
Server → Session limits** for the effective values. Omit both settings
to use the server defaults.

A new limit applies to containers created afterwards. Docker must report
support for CPU quotas, memory and swap limits, and PID limits, or new
containers are refused.

Before it creates a session, environment, browser or agent-updater container,
Cloudfield checks that the host has free disk and memory, and that the server is
not stalling on memory (its cgroup's `memory.pressure`, `some avg60` below
10%). Otherwise the launch fails with `scheduler: insufficient disk headroom`,
`scheduler: insufficient host memory headroom` or `scheduler: host capacity
unavailable`. Cloudfield never stops a running agent to make room. Waking a
session whose container a sleep stopped is checked as a wake, on memory and
for 1 GiB of free disk; the new sandbox a resume of an ended session builds
is checked as a launch. A refusal for low available memory first
saves idle session VMs to disk and checks once more. When the host runs out of
memory, a session VM can be saved to disk while it works, with every process
kept, and woken again once memory is back. [Recover from disk
pressure](failure-handling.md#recover-from-disk-pressure) and [Recover from
memory pressure](failure-handling.md#recover-from-memory-pressure) have the
thresholds and what to do.

### Live sessions per member

`max_live_sessions_per_member` is checked when a member starts or resumes a
session: it refuses one that would give them more live sessions than the
limit. Live means queued, provisioning, running or needing attention with a
sandbox or one starting, subsessions included, in every workspace, paused or
asleep or not; an open session with no sandbox, as after a
[release](failure-handling.md#idle-release) or a start that failed, does
not count until it starts one again. A
handoff is not checked: it moves a session and adds no load, so it can take
the member who receives it over the limit. A finished session, even
one whose end is still removing its sandbox, and a
[spare session](enhanced-sessions.md#spare-sessions) do not count. It is
`0`, no limit, on a new server and after an upgrade. Lowering it stops
nothing that runs: a member over it is refused with
`<member> has 9 live sessions, more than the limit of 8; close 2 or ask a
super admin`: the number to close leaves them one under the limit.

A super admin sets it in **Settings → Server → Live sessions per member**,
which calls `server.live_session_limit`. The row suggests the most live
sessions any member owns now; at that value a member who has that many can
start no more until one closes. No
role, launch option, preference or grant raises it for one member; a super
admin's own sessions count too.

At the limit, a launch and a resume of an ended session are refused with
`-32002`:

```text
Ada has 8 live sessions, the limit; close one or ask a super admin
```

The refusal lists the member's sessions that hold a sandbox, least recently
used first: the dashboard shows them under it with **Free sandbox** beside
each, the CLI prints a `cfd free <session-id>` line for each under the
error, and the error's `data` carries them as
`{"holding":[{"run_id":"...","title":"..."}]}`. Freeing one makes room and
keeps that session open
([Free a sandbox now](failure-handling.md#free-a-sandbox-now)). A member
who resumes another member's session sees only the listed sessions they may
kill, which are the ones they may free.

The start of a sandbox for an open session that has none is answered at
once and then fails as a start, with that message as the session's sandbox
error ([Resuming an ended session](failure-handling.md#resuming-an-ended-session)).

A launch that asked to wait for room is refused all the same. A subsession
waits instead, as it does for room
([coordination.md](coordination.md#subsessions)): it starts once the member
is under the limit. The count and the new session are written in one
transaction, so two launches at one below the limit never both start.

### Awake sessions

A session is awake while its sandbox runs: from the moment a start, a
resume or a wake from disk is admitted until the sandbox sleeps, is paused
or is removed. A [spare session](enhanced-sessions.md#spare-sessions), a
paused sandbox and a sleeping one are not awake. A sandbox that sleeps
with its memory kept wakes without being counted first.

With joined machines, `max_awake_sessions` counts sessions across all
machines. Only sessions running on the main machine count against its
cores for `cpu_floor`.

The settings need the server's `awake-settings` option, off by default:

```sh
sudo cloudfield-server config set awake-settings true
sudo systemctl restart cloudfield-server
```

With it on, a super admin sets what bounds the awake sessions in
**Settings → Server → Awake sessions**, which calls
`server.awake_settings`. Every setting is
`0` on a new server and after an upgrade, which keeps what the server did
before:

| Setting | What it does | `0` |
|---|---|---|
| `max_awake_sessions` | The most sessions awake at once, subsessions included, across all members. | No limit |
| `cpu_floor` | Physical cores counted for each awake session when a start is admitted. A start waits when one more awake session would leave each less: `(awake + 1) × cpu_floor` may not pass the server's cores less `host_cpu_reserve`, compared in thousandths of a core. It changes no session's own CPU limit. A new session whose CPU limit is under the floor is refused before it starts, with `this session's CPU limit of 0.25 cores is under the 0.5 cores this server keeps for each awake session (cpu_floor), so it cannot start; …`, and does not wait; a session that is open already keeps running and waking. The cores are those the server's CPU affinity allows, two threads of one core counted once; where Linux does not show them, the logical CPUs are counted and the refusal and the settings row say `CPU threads`. | Not checked |
| `host_cpu_reserve` | Cores taken off the server's count before `cpu_floor` divides it. With `carry-git-work` and `durable-commits` on together, a VM server also keeps one core for a [rescue VM](failure-handling.md#a-kept-checkout) in this check. | None |
| `session_slice_weight` | The systemd `CPUWeight`, 1 to 10000, of the slice all sessions in virtual machines run in, set with `systemctl set-property --runtime`. Before the server first sets one it saves the weight the slice has, and `0` puts that weight back; a weight the host's administrator gave the slice in the meantime shows only after the host restarts. A weight set stays until the host restarts or another is set. A server whose sessions run in no such slice refuses it. | Left as it is |
| `max_waiting_starts` | How many launches one member may have waiting. Never under `max_awake_sessions`. | 8 |
| `start_wait_seconds` | How long a launch, a subsession or a wake from disk waits before it gives up, in whole seconds, at most 9223372036. | 24 hours |
| `max_spares` | The most spare sessions the server keeps. Lowering it removes the ready spares past it. | 16 |
| `start_brakes` | `true` limits new sessions to `max(6, 3 × max_awake_sessions)` a minute, `max(30, 20 × members)` an hour and `max(120, 60 × members)` a day, where `members` are the approved members who may start a session: viewers and members with access to no workspace are not counted. An unattended start waits at a limit. A person's start goes ahead until twice the limit began in the window, waits until four times, and beyond that is refused with the time the next may begin. With it on, at most `max(20, 10 × max_awake_sessions)` new sessions wait in the order when an unattended one asks: one past that is refused with `Waiting for the start limit. 20 starts wait already, …`, keeps no place in the order and joins when its queue tries it again after one has started. A start a limit holds takes no turn from one that may go. A wake and a resume are never counted or held, nor is a launch that fails before its session exists. The counts are in the server's memory: a restart forgets them. | No limit |

On an [operator-managed server](install.md#operator-managed-servers) the
operator file's `awake_sessions` caps `max_awake_sessions`, and its
`cpu_floor_millicores`, `host_reserve_millicores`, `session_slice_weight`,
`waiting_per_member`, `wait_seconds` and `spares` each take the place of
the setting here while set. The server reads the file every 10 seconds
and puts a new one into force at once, trying again at the next read if
it could not; a setting the file no longer sets goes back to the one
saved here. With `operator-owns` true the settings page shows
what is in force and saving is refused with `set by your operator`.

At the limit a start is refused with `Waiting for a free session. 2 of 2
awake.`, and for want of CPU with `Waiting for room on the server. 4 awake
sessions at 2 cores each leave no core for another: the server has 10
cores, 2 kept for the host.` Either is a refusal for room: a launch that asked to
wait and a subsession wait for it as they do for memory
([failure-handling.md](failure-handling.md#a-launch-that-waits-for-room)).
Before it waits, the start puts to sleep the sessions that are awake only
because their idle time has not run out or a connection to them is open,
such as a forwarded port, the one quiet longest first. A session with a
turn, a request or an operation under way is never put to sleep for
another, and one that stays awake after all, as with a command in a
terminal's foreground, leaves the next to sleep. A session that is being
paused or put to sleep holds its awake session until its sandbox has
stopped. If a VM fails to halt or wakes only partway, it still counts
while its virtual CPUs run. Retrying the wake uses the same place.

The awake session limit covers the main machine and all joined machines.
Only sessions on the main machine count against its available cores.
A session waiting for room on the main machine keeps its place while a
session that fits on a joined machine can start there.

A free awake session goes to the starts that wait in one order, whichever
way they were asked for: a person's start before an unattended one (a
subsession, a scheduled session, a wake nobody asked for), then the start
of the member with the fewest awake sessions, then the oldest. After four
starts for people in a row, the first unattended one goes. A start that is
not first is refused with `A start asked for earlier goes first.`
A subsession takes a place only while the server can try it: one that
waits on its parent's limit of subsessions, on its owner's limit of live
sessions or behind an older subsession of the same parent holds up no
other start. One still waiting when `start_wait_seconds` have passed is
refused with `no room within 24 hours; the last refusal: …`, also when
room comes later. A launch that waits takes its place when it is kept.

A scheduled session that is refused an awake session, or held by a start
limit, is tried again every 30 seconds until it starts, another error ends
it, its schedule is next due or `start_wait_seconds` have passed since it
was due. It keeps its place in the order above while it waits. The wait
is in the server's memory: a restart forgets it.

A wake from disk that is refused an awake session, or memory or disk
once it has one, keeps its place in that order, in the server's memory,
until `start_wait_seconds` pass or the server restarts. A virtual
machine a server restart left in memory is one that sleeps with its
memory kept.
The server wakes the session itself when its turn comes; a prompt that was
refused with the wake is not sent again.

A new sandbox for an open session that has none, as after a
[release](failure-handling.md#idle-release), waits the same way when it is
refused for memory, for CPU or for an awake session, on a server where
`max_awake_sessions` or `cpu_floor` is set. The session keeps the refusal
as its sandbox error and shows no failed start, and a message sent to it
stays held for its sandbox. The wait is saved with the session, with the
time the sandbox was first asked for, so it keeps its place in the order
across a restart. It does not end with `start_wait_seconds`: the server
tries again when a session stops being awake and on its regular sweep, at
most every 30 seconds for one session, until the sandbox is built, the
session ends or a build fails for another reason. That failure shows as
any failed start does, and **Resume** tries again. A session a person
pauses while its sandbox waits takes no place in the order until its
**Resume**.

`server.awake` lists the awake sessions to a member whose launch waits.
The launch's page shows those the member may read, each with **Sleep
now** where they may pause it, and the rest as a count by owner. **Sleep
now** pauses the session with `run.pause`: it frees its
awake session once its sandbox is frozen, and its **Resume** takes one
again. With none free `run.resume` is refused with `Waiting for a free
session. 2 of 2 awake. The session resumes by itself when one is free;
pausing it stops the wait.` and the resume waits in the order above, from
the time it was first asked for, until `start_wait_seconds` pass or the
server restarts. The resume of a session that has ended waits the same
way, with the login and the choices it named. Each try is the call of
the member who asked, by the device or connector that asked, so it is
refused if they may no longer resume the session or use that login. A
resume the Assistant asks for does not wait: it gets the refusal without
the second sentence. A
pause of the session with `run.pause`, or its resume by anyone, ends the
wait, and so does a session that ended, or was reopened, since. The
dashboard shows the refusal as the notice `Waiting for a free session. 2
of 2 awake. This session will resume automatically.`, reads `Paused,
waiting for a free session` on a paused session, and offers **Stop
waiting** where it offered **Resume**, for a paused and for an ended
session. **Stop waiting** ends the wait and pauses nothing, so pressed
after the session resumed it leaves the session at work. When the
wait runs out or a try is refused for anything but room, the member who
asked gets the notification **A waiting resume did not start** with the
reason, such as `no awake session came free within 24 hours, so session
<id> was not resumed; resume it again to wait again`. Only the resume is
tried again, not a message that was refused while the session was paused.
A session at work stops in the middle of its work, so the page asks
first.

Lowering the limit stops nothing that is awake.

## Sessions in virtual machines

`--session-runtime` (config key `session-runtime`) defaults to `docker`. With
`vm`, each new session runs in its own [Cloud
Hypervisor](https://github.com/cloud-hypervisor/cloud-hypervisor) virtual
machine instead of a container, and so do each member's environment
terminal, assistant and agent updater, and the
[dictation](dictation.md#the-engine-container) engine. The development
browser runs inside the session's VM.

```sh
sudo cfd-server vm install &&
sudo cfd-server config set session-runtime vm &&
sudo systemctl restart cloudfield-server
```

The server runs as root to start each VM in a systemd unit, set up its
network and clean up session files. The host needs `/dev/kvm`, systemd
and Docker. [Hosts for VM sessions](install.md#hosts-for-vm-sessions)
lists supported hosts. `cfd-server vm install` checks
for KVM and for a data directory on XFS with reflink, and installs Cloud
Hypervisor, disk and firewall tools and the
release's guest kernel at `/usr/local/lib/cloudfield/vmlinux`.

Use the supplied kernel unless you build your own. The `--vm-kernel`
flag (config key `vm-kernel`) selects another path. Start from
[`images/kernel/config-x86_64`](../images/kernel/config-x86_64) at your
release's tag. Leave `CONFIG_PARAVIRT_SPINLOCKS`
off, as that file does: with it, a VM on a host from
Linux 6.15 on can freeze until it gets an NMI
([What happens when](failure-handling.md#what-happens-when)). The guest
kernel of v0.10.0 has it on, so its VMs can freeze there. The kernel of
v0.11.0 has it off. After an update, a VM that was running keeps the old
kernel until it next starts from its disks.

A custom guest kernel must be Linux 5.14 or newer so Git can write checkout
objects. Enable
`CONFIG_NAMESPACES`, `CONFIG_NET_NS`, `CONFIG_SECCOMP`,
`CONFIG_SECCOMP_FILTER` and `CONFIG_TMPFS`. The guest also needs
`/proc/kpageflags` (`CONFIG_PROC_PAGE_MONITOR`) and zeroed allocations.
Enable `CONFIG_INIT_ON_ALLOC_DEFAULT_ON` and keep it enabled at boot.

What changes:

- Each VM runs in the systemd unit `cloudfield-vm-<run id>.service` in
  `cloudfield.slice`, so it keeps running through a server restart or update.
  Restarting the unit yourself boots a new VM and loses the session; the
  server keeps needrestart from doing so after a package upgrade
  ([install.md](install.md#hosts-for-vm-sessions)).
  The unit is sandboxed ([security.md](security.md#the-agent-container)): a
  tmpfs hides the data directory and only the VM's own paths are bound back.
  Its disks and logs are in `<data dir>/vm/<run id>/`: `monitor.log` holds the
  VM monitor's output since the VM last started or was restored, with the
  launch before it in `monitor.log.1`, and `console.log` the guest's serial
  console, at most 1 MiB, with the 1 MiB before it in `console.log.1`. A boot
  or restore that fails shows the end of both.
- [Docker inside sessions](#docker-inside-sessions) needs no Sysbox: the VM of a
  session that is not Isolated starts the image's `dockerd` itself, and the
  launch does not wait for it. A `docker` command run before `dockerd`
  serves waits for its answer. If `dockerd` cannot start, `docker` commands
  fail with `Cannot connect to the Docker daemon`; the reason is in
  `/var/log/cloudfield-dockerd.log` in the session, which the session's user can
  read. The launch still succeeds unless the setup script fails, and then
  its output ends with `dockerd exited <code>:` and the end of that log.
- The VM gets the CPU limit rounded up to whole vCPUs, held to the exact
  limit by the unit's `CPUQuota`. The session gets the whole memory limit
  and swap of a quarter of it on its data disk, as a container does; the
  guest boots with the limit plus a 32nd of it plus 432 MiB for its kernel,
  the helper and what the helper keeps out of the session. The
  unit's `MemoryMax` allows 512 MiB more for the VM monitor and the file
  service, and its `MemorySwapMax=0` keeps the host from swapping the VM's
  memory: the guest swaps on its own disk instead. The process limit
  applies inside the guest. Processes start at an open-file limit of 1024
  soft and 524288 hard, and any user may listen on ports below 1024 and use
  `ping`.
- A session's VM starts, and wakes from disk, ahead of the other VMs for
  the server's CPUs: its unit starts with `CPUWeight=1000`, where every
  other VM unit has the default 100. A VM paused in memory wakes at 100:
  its unit never stopped. While other sessions want more CPU than the server
  has, a starting VM gets ten times the share of a running one, up to its
  own CPU limit, which is all that the start of a session asks for. The
  server puts the unit back
  (`systemctl set-property --runtime <unit> CPUWeight=100`) once an
  Enhanced session's agent has opened, once the terminal of any other
  session has printed for the first time, or once a wake or a resume has
  taken the session up again; a start that has not got there after a
  minute is put back then, and a server that starts puts back every VM an
  earlier server left raised. If that fails,
  the journal has `vm runtime: return a started VM to the CPU weight of the
  others; it keeps the CPUs ahead of them` with the error.
  `cat /sys/fs/cgroup/cloudfield.slice/cloudfield-vm-<run id>.service/cpu.weight`
  prints the weight in force. The weight orders the units in `cloudfield.slice`
  among themselves only: the slice keeps its own weight against the rest of
  the server
  ([install.md](install.md#keep-the-server-reachable-under-load)). The VMs
  of terminals, the assistant and the agent updater stay at 100, and so
  does the VM of a [spare session](enhanced-sessions.md#spare-sessions)
  until a launch claims it: it starts right after a launch, and nobody
  waits for it.
- `/tmp`, nested Docker's images and containers, and what an Isolated
  session writes to its home share the session's data disk, 16 GiB plus the
  swap file, as the environment terminal's `/tmp` and nested Docker share
  its VM's, 32 GiB plus the swap file. It takes server disk only as the
  session writes, and never more than its size. A write that finds it full
  fails with `No space left on device` until the session deletes files; for
  the session's user in `/tmp` that is at about 15 GiB, 29 GiB in the
  environment terminal. A
  session's VM made before its disk was 16 GiB keeps its 32 GiB disk, and a
  VM made before the disk had a size keeps its 128 GiB disk. All the disks of a
  session's VM count toward its
  [disk limit](failure-handling.md#disk-limit-per-session), at which
  writes fail the same way.
- The checkout and each extra repository live on disks of their own, made
  in constant time from a prepared disk per workspace and base commit, and
  git work on them runs inside the VM. A prepared disk the server builds is
  XFS, on which a session clones files (`cp --reflink=always`) in constant
  time and makes [working copies](coordination.md#working-copies) of its
  checkout beside it, at `/workspace-copies/<name>` for `/workspace`. A
  server without `mkfs.xfs`, without its feature set for Linux 6.6 or 6.1
  (`/usr/share/xfsprogs/mkfs/lts_6.6.conf`, from xfsprogs 6.6, or
  `lts_6.1.conf`), without loop devices or with a kernel that has no XFS
  builds ext4 instead, whose files cannot be cloned, and logs
  `vmimage: prepared checkout disks are ext4, which cannot clone files, until the server restarts`
  with the reason. Any other failure to make or mount XFS, such as a full
  disk, makes only that prepared disk ext4 and logs
  `vmimage: this prepared checkout disk is ext4, which cannot clone files`;
  the next build tries XFS again. A checkout disk made before keeps the
  filesystem it had.
  The home, the login files and the other host files a session mounts go
  through the VM's file service: a file another session
  wrote reads as written from the next open, shows in listings and `stat`
  within a second, and read-only mounts stay read-only.
- `/cloudfield-cache` is a copy-on-write
  layer over the member's newest caches, made when the session is created
  and at each start after a stop, so sessions share those caches' blocks and
  each holds only what it wrote. The layer holds at most 32 GiB, and the VM
  deletes the least recently used Go build cache files while it is more
  than half full ([environment-home.md](environment-home.md#tool-caches)). A
  session's caches become the member's newest when its VM stops for good:
  it is stopped, or deleted while stopped
  or saved. A VM that holds its session's checkout stays up for up to 10
  minutes after a stop, so its caches go back when it powers off, and a
  resume before then keeps them on the session. The server writes the
  member's new caches in the background, one copy at a time on the whole
  server: until that copy is written, the stopped session's layer stays in
  `<data dir>/vm/images/tmp`. A stopped VM keeps no cache disk,
  so a session that starts again finds the member's newest caches, not
  always its own: they did not go back if the session added nothing to them
  (the VM counts as many free blocks and inodes on them as when it first
  started on them), if another session's went back after this one started,
  if the stop had to kill the VM, or if the start or a server restart came
  before the write finished. Nor did they if writing them could leave
  the data filesystem, after every write the server has under way, with less
  free than its growth line plus 4 GiB
  ([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)),
  the level below which the server starts deleting stopped
  sessions' state: the member's newest caches stay as they were, and the
  server log gives the sizes. Nor did they while the server was writing
  another session's, of any member: nothing waits for that write, so
  sessions that stop together never copy at once and only the one being
  copied keeps its layer. The server log says
  `vmimage: promote cache: skipped: another cache is being copied, and the store copies one at a time`.
  The server also keeps at most three copies of a member's caches, each at
  most 20 GiB: the newest, and two older that VMs started before the newest
  still read, so sessions left open cannot each hold a copy. Nor did a
  session's caches go back while other VMs read through all three, which the
  server log reports as
  `vmimage: promote cache: skipped: disks still read through 3 caches of the pool, which holds at most 3`.
  The session's tools then download and build
  again. A copy that is no longer the newest gets no new sessions, so it is
  free once the VMs that started from it have stopped. A session that stays
  open for days and launches subsessions that overlap holds one older copy,
  and the newest still moves each time the subsessions on the copy before
  it have stopped. The newest copy stays as it is while VMs hold both older
  copies and another VM is on the newest, or starts from it before the
  stopping session's copy is written: two sessions that started from
  different copies and both stay open, or one such session and a subsession
  that sleeps on the copy before the newest. Each new session then builds
  again what the newest copy lacks, until one of the older copies is free.
  A member with more than three copies from an older server keeps them
  until the VMs that read them stop.
  A sleeping session's VM keeps its cache disk and promotes nothing
  until it is stopped: when the session is closed, or when its saved memory
  is deleted because disk space was low
  ([failure-handling.md](failure-handling.md#recover-from-disk-pressure)).
  Caches over 20 GiB are dropped, and so are a member's newest caches once
  no VM has used them for 7 days; the next session then starts empty. An
  Isolated session's caches never go back.
- The agent's program loads from a read-only disk the server builds for
  each version the home holds.
  omp (296 MB), Claude Code (377 MB) and its ACP adapter (299 MB) take
  about 1 GB per member who has them installed. A version's disk is deleted once a newer one
  exists and no VM uses it, and the newest once no VM has used it for 7
  days.
- No ownership pass runs over the home: every file in it shows as the
  session user's.
- Agents' SQLite databases cannot be shared between VMs, so each session gets
  its own. oh-my-pi's logins come from an auth broker the server runs per
  account; Copilot's and Antigravity's are copied in at each cold start
  ([harnesses.md](harnesses.md#agents-in-session-vms)).
- Each VM has its own address in `10.200.0.0/16` and a tap device
  `cfdvm<n>`. It reaches the server host and whatever the host routes
  to over its LAN and VPN links (listed below), however it routes: the
  internet, your network, a VPN's split routes, tailnet peers. It reaches
  no other session VM, nothing the host keeps behind a veth, a tap or a
  bridge of those (Docker, libvirt and LXD containers and VMs, this host's
  Kubernetes pods), nothing in the link-local range `169.254.0.0/16`
  (which holds the cloud metadata, credential and resolver endpoints), not
  the `100.100.100.200` or `168.63.129.16` metadata addresses or
  Tailscale's `100.100.100.100`, and nothing over IPv6, and cannot send
  from another address.
  Nothing outside starts a connection into it.
- A VM resolves names through `10.200.0.1`, where the server passes each
  query to the first three servers in the host's `/etc/resolv.conf`, as
  Docker's embedded DNS server does for containers, and searches the
  host's search domains. A VM so resolves what the host resolves, short
  names included, through a loopback stub such as systemd-resolved's
  `127.0.0.53`, Tailscale's MagicDNS or a VPN's resolver. Lookups fail
  while the server restarts. A VM's port 53 traffic to one of the host's
  upstream DNS servers (the IPv4, non-loopback ones in
  `/run/systemd/resolve/resolv.conf`, else `/etc/resolv.conf`, else
  `8.8.8.8` and `8.8.4.4`) is answered by the relay too, so
  `dig @<that server>` in a VM gets the host resolver's answer. A VM
  started before v0.9.0-beta.2 still names those servers until it next
  starts cold; if the host's list has changed since it booted, it still
  queries its old servers directly.
- A session with [egress control](#egress-control) gets the tap
  `cfdvme<n>`, no DNS servers, and reaches only the egress proxy at
  `10.200.0.1:3128`. That address is on the dummy link `cfd-vmproxy`; the
  proxy knows the session by its VM's address. Sessions with egress control
  started on Docker before the switch keep their proxy on `cloudfield-egress`.
- The server keeps these rules in the nftables table `inet cloudfield_vm`,
  loaded from `<data dir>/vm/firewall.nft` and rebuilt whole at every start
  and VM boot; `sudo nft list table inet cloudfield_vm` shows them live. An
  `iptables` rule at the top of `FORWARD` and of `INPUT` lets what the table
  allows, marked `0x1000000`, past a `DROP` policy such as Docker's on
  `FORWARD` or ufw's on `INPUT`, so egress-controlled VMs reach the proxy
  behind ufw. While the table is gone, the `FORWARD` policy drops all
  traffic VMs send through the host, and what they send to the host itself
  is unfiltered. A VM's traffic leaves only by the links in the `oifname`
  set of the `forward` chain:
  - LAN links: a NIC (a link with `/sys/class/net/<name>/device`), a VLAN
    on a LAN link, and a bond, team or bridge with a LAN link as a port,
    such as `br-ens3` over `ens3`. Whatever such a bridge carries, such as
    VMs bridged onto your LAN, a VM reaches as part of your network.
  - VPN links: WireGuard, a layer-3 tun such as `tailscale0` or OpenVPN's
    `tun0`, OpenVPN's data channel offload (`ovpn`, `ovpn-dco`), an IPsec
    `xfrm` or `vti` link, and PPP. A Kubernetes network on WireGuard, such
    as `flannel-wg` or `wireguard.cali`, so carries VMs to other nodes'
    pods.
  - The link `ip route get 1.1.1.1` or `ip route get 128.0.0.1` names,
    whatever its kind, such as the veth of a server in an LXD container.

  Veths, taps, dummies, overlays such as VXLAN, Open vSwitch ports,
  bridges of only those and every other kind are left out, so a VPN on a
  tap, such as ZeroTier, carries VM traffic only when it holds the
  internet route. Anything else a VM sends through the host gets
  `No route to host`. A link counts, or stops counting, from the next
  server start, VM boot or wake. On a Tailscale host VMs reach tailnet
  peers and any subnet routes the host accepts. The MSS of a VM's
  outgoing TCP connections is clamped to the MTU of the interface they
  leave by: 1240 bytes through `tailscale0`'s 1280.
- The environment terminal runs in `cloudfield-vm-terminal-<member id>.service`
  and keeps its root disk across a stop and start, as its container did.
  When the server starts with `vm`, it stops a member's terminal container
  still running in Docker and leaves it there, so its unsaved changes come
  back if you set `session-runtime` back to `docker`; the next open creates
  the VM from the saved image. Save first to keep unsaved changes in the VM.
  The container stays until its member resets their environment or is
  removed, or until disk space runs low: it is the last thing
  [disk reclaim](failure-handling.md#recover-from-disk-pressure) removes that
  anyone loses. The image it was created from can go only after it.
  A terminal VM the host cannot start, as when its VM monitor fails, keeps
  its disk for the next open; one whose root disk no longer mounts is
  replaced, as a container that fails to start is.
- The assistant runs in `cloudfield-vm-assistant-<member id>.service` or
  `cloudfield-vm-assistant-next-<member id>.service`, which take turns, its
  install step in `cloudfield-vm-assistant-install-<member id>.service` and the
  agent updater in `cloudfield-vm-harness-update-<member id>-<agent>.service`,
  each from a fresh root disk. The server removes their containers left in
  Docker when it starts with `vm`: unlike the terminal's they hold nothing.
  With either runtime, the next assistant container is created while the
  turn's still runs and kept ready for up to 5 minutes, one extra container
  or VM per member using the assistant
  ([Where it runs](assistant.md#where-it-runs)). With `docker`, each install
  and updater container is removed before the next is created.
- **Save environment** freezes the terminal's root filesystem while it
  copies the root disk, which holds only the changes since the image (well
  under a second on the XFS with reflink session VMs need), then builds a new base disk from the copy over the image while
  the terminal goes on. A session started from a saved image gets a
  copy-on-write layer over it, as over any image. Writes to `/` wait
  meanwhile; the home and `/tmp` stay writable. A copy that takes longer
  than 5 minutes fails the save, and the terminal thaws by itself then even
  if the server died. The check boots the new image in a VM with no network, which systemd stops
  after 10 minutes at most, and runs a shell in it as your terminal's user;
  an image it cannot boot fails the save with `would not start` and the boot
  error. Saved images live in `<data dir>/vm/images`, not in Docker; one
  saved in Docker before still works and is copied over at its first use. A
  session whose saved image no longer boots starts from the previous one, as
  in [When a saved image cannot start](#when-a-saved-image-cannot-start).
- The development browser runs inside the session's VM, from a read-only disk
  built from the browser image that every session VM gets when it boots. Its memory comes
  out of the session VM's, under the companion's own cap, and a stopped
  browser gives it back. Its pages survive a save and restore of the VM, so a
  session that sleeps keeps them. A session VM that started while the server
  was still building that disk, as just after an install, has no browser
  until it next starts from its disk; every such cold start also takes the
  current browser image, so a VM running across an upgrade keeps its older
  browser until then.
- An idle session's VM is paused in memory, then saved to disk, with every
  process
  ([Sessions in VMs](failure-handling.md#sessions-in-vms)). A session's
  end commits its work and removes its VM with every disk; a VM asleep is
  booted for that commit without its agent, from its saved memory when it
  loads ([How a session ends](failure-handling.md#how-a-session-ends)).
- Switching to `vm` moves no running session: a session already in a
  container keeps it, through the restart and its sleeps and resumes, and
  gets a VM only when it needs a new sandbox.
- Close or kill every session that runs in a VM before you set
  `session-runtime` back to `docker`: a Docker server does not manage VMs,
  so their units would keep running unattended.

## After a session closes

Reporting success or failure leaves an interactive session open for follow-up.
An idle Enhanced Claude Code session sleeps, and so does any idle session in a
VM ([Idle sleep](failure-handling.md#idle-sleep)). A session nobody uses
for 48 hours, waiting for you or not, stays open and gives up its sandbox:
its work is committed to its branch, and its next message or **Resume**
starts a new sandbox ([Idle release](failure-handling.md#idle-release)).
**Close** commits the session's work to its branch, then removes its
container or VM with what was installed and the files git ignores, and its browser
companion, the Chromium container behind its Browser view. **Resume**
builds a new sandbox on the session's branch, with a new companion when its
Browser view is next used.
[What stays after a session ends](failure-handling.md#what-stays-after-a-session-ends)
covers Close, Kill and Delete.

## Workspace environment

A workspace is a repository you run agents against. Its environment applies
to every new session in it, whoever launches it: a **setup script** that runs
before the agent, **variables** set in the session's sandbox, and optional
**egress control**, which limits the hosts sessions can reach. A variable can be
marked **secret**.

The workspace's owner or a super admin
([roles](teams.md#roles)) edits both under **Environment** on the workspace's settings page
(workspace switcher → **Workspace settings**, or the workspace's **Settings**
in **Manage workspaces**), or with `cfd workspace env`. Every
member who reaches the workspace can read the script, the variable names and
the non-secret values.

A change applies to sessions launched afterwards. An existing container keeps its
variables and never reruns the script, so pausing, reopening or switching the
mode of a session changes nothing. The egress host list is the exception: it
applies at once. Your own environment terminal
does not.

### Setup script

The examples below use a workspace named `web`. Substitute your workspace
name. Check its current script before replacing it.

```sh
cloudfield workspace env script --workspace web
```

To replace it with a local file, run

```sh
cloudfield workspace env script --workspace web --file setup.sh
```

To remove it, run `cloudfield workspace env script --workspace web --clear`.

The script (for a Node project, one line: `npm ci`) runs in each new
session's sandbox, after it starts and before the agent. It runs as `/bin/sh -ec`
(POSIX `sh`, stops at the first failing command, stderr merged into stdout) in
`/workspace` as the session's user, which is never root. A session with
extra repos (`cfd session --repo`) runs it in the primary one; the others are at
`/repos/<workspace name>`. It sees the
workspace variables, your `$HOME` and tool caches, `CLOUDFIELD_RUN_ID` and
`CLOUDFIELD_WORKSPACE_ID`. Each is also set under its old `CLOUDFIELD_` name with
the same value.

Install system packages with `sudo`, for example `sudo apt-get update && sudo
apt-get install -y libpq-dev`. The standard image ships without package lists,
so an install without the update fails with `E: Unable to locate package`. In
a Default session that `sudo` runs without asking anyone, since no agent has
started yet; a Root session's is the image's own. An Isolated session's
fails with `sudo: an isolated session cannot run commands as root`, and so does
its launch.

There is no time limit. The launch waits for it, and so does another launch by
the same member; other members’ launches do not. Install
dependencies here and leave builds and tests to the agent.
If the script exits non-zero, the container is removed and the launch fails:

```
cloudfield: rpc error -32603: provisioning: start container: runtime: setup script exited 1
setup script output:
npm error code E401
```

The last 16 KiB of output goes only to whoever launched (`cfd session` prints it,
**New session** shows it) and is not stored with the session. Secrets in it are
replaced with `***`.

### Variables

Check the current variables with `cloudfield workspace env list --workspace web`.
To set a value for new sessions, run

```sh
cloudfield workspace env set --workspace web NODE_ENV=test
```

To remove it, run `cloudfield workspace env unset --workspace web NODE_ENV`.

A name cannot be empty or contain `=`, and cannot be either name of a variable
Cloudfield sets inside sessions, such as `CLOUDFIELD_RUN_ID` or
`CLOUDFIELD_ENHANCED` and their `CLOUDFIELD_` twins. Setting one, as a variable or
a secret, is refused:

```
cloudfield: rpc error -32602: CLOUDFIELD_ENHANCED: Cloudfield sets this name itself; it is not passed into sessions
```

A variable or secret of such a name saved before this check, or sent in the
`environment` of `workspace.add` or `workspace.import`, is kept but not passed
into sessions. `cfd workspace env list` and the dashboard show that
note under it; unset it to remove it.

The server also sets some variables after the workspace's, including `HOME`,
`TERM`, `SSH_AUTH_SOCK` (the commit signing agent,
[security.md](security.md#github-credentials-and-signing-keys)) and the
`GIT_AUTHOR_*` and `GIT_COMMITTER_*` identity, so a workspace variable with one
of those names has no effect. A `PATH` variable is kept, with `~/.local/bin`
put in front.

### Secrets

A secret is a variable whose value the server stores and never returns. Its
value is read from stdin, so it stays out of your shell history:

```sh
cloudfield workspace env set --workspace web --secret NPM_TOKEN
```

Enter the value at the hidden prompt. For a script, redirect input from
a protected file. The dashboard and `cloudfield workspace env list --workspace web`
show only the name. Set the secret again to replace it.

To import a local file as secrets, check its contents first. The dashboard's
**Import .env…** previews each line. From your computer, run

```sh
cloudfield workspace env import --workspace web .env
```

Use `--plain` only for a file containing no secrets. It makes the imported
values readable as ordinary variables.

A project that needs the `.env` file, not just the variables, can import them
as secrets and have the [setup script](#setup-script) write the file:

```sh
printf 'DATABASE_URL=%s\nSTRIPE_KEY=%s\n' "$DATABASE_URL" "$STRIPE_KEY" > .env
```

Keep `.env` in the repository's `.gitignore` so the session never commits it. The
file is readable by anyone who can view the session, in its **Files**. For a
one-off file in one session, upload it in that session's **Files**.

> [!WARNING]
> A secret is hidden from the settings, not from a session. Inside the container it
> is an ordinary environment variable, so the agent can read it, and so can
> anyone who can launch a session in the workspace or message one.
> [security.md](security.md#workspace-secrets) lists where the value is kept.

### Egress control

Off by default. When the workspace's owner or a super admin turns it on, the workspace's new sessions reach only
the hosts on its list, which starts as the hosts agents need (below):

```sh
cloudfield workspace env egress list --workspace web
```

Choose the change you need.

| Action | Command |
| --- | --- |
| Enable the list | `cloudfield workspace env egress on --workspace web` |
| Add a host | `cloudfield workspace env egress allow --workspace web pypi.example.com` |
| Remove that host | `cloudfield workspace env egress deny --workspace web pypi.example.com` |
| Disable the list | `cloudfield workspace env egress off --workspace web` |

The dashboard has the same switch and list under **Environment**. A host is an
exact name, or `*.` and a domain, which matches every subdomain but not the
domain itself. On and off apply to sessions launched afterwards; the host list
applies at once to sessions started with egress control on, and their open
connections to a removed host close within 10 seconds. Sessions are the only
containers it limits: environment terminals and agent
installs connect directly.

An [Isolated session](security.md#permission-tiers) goes through the proxy whether
egress control is on or off, and reaches only the agent rows of the table
below (Claude Code through OpenCode), whatever the workspace's list says.

Such a session starts on `cloudfield-egress`, a Docker network with no route out. Its
one way out is a proxy inside `cloudfield-server` on that network's gateway, port
3128, which the session finds in `HTTP_PROXY`, `HTTPS_PROXY`, `http_proxy`,
`https_proxy`, `NO_PROXY` and `no_proxy` (`localhost,127.0.0.1,::1`), plus
`NODE_USE_ENV_PROXY=1` for Node's `fetch`. These replace workspace variables of
the same names, and the setup script gets them too. HTTPS passes through
`CONNECT` untouched; plain HTTP, such as apt, is forwarded. A tool that ignores
the proxy variables cannot connect, and the session's browser companion, which
shares its network without a proxy, reaches only the session's own servers.

Every server on one Docker daemon shares `cloudfield-egress`, so only one proxy can
hold its gateway's port 3128. A server binds it when it launches a session
with egress control, and at startup only when a container on `cloudfield-egress`
is one of its own sessions; a server with none, such as a test server, leaves
the port to the server whose sessions need it. Two servers that both have
sessions with egress control cannot share one daemon: the second one's
launch fails with `prepare the egress proxy: egress: listen on <gateway>:3128:
bind: address already in use`, and while one server holds the port, the
other's sessions get `502` `cloudfield: look up session <session-id>: ...`.

The proxy resolves each name itself and never connects to a loopback, private,
link-local, tailnet (`100.64.0.0/10`) or cloud metadata address, or to the
server's own, so an allowed name cannot lead to the host or your LAN. A refused
request gets a 403 that reads, in its body and, for `CONNECT`, its status line:

```
cloudfield: egress to example.org denied; allow it with cloudfield workspace env egress allow --workspace <workspace-id> example.org
```

The session's timeline gets the same line once per host, for up to 20 hosts.

Until the owner or a super admin edits it, the list is the hosts below. Agent telemetry, update
checks and error reports are left out. pi, oh-my-pi and OpenCode need the host
of whichever provider they sign in to. A
[model gateway](harnesses.md#per-agent-setup) needs its host allowed, and one
on a private or tailnet address is out of reach.

| For | Hosts |
| --- | --- |
| Claude Code | `api.anthropic.com`, `claude.ai`, `claude.com`, `platform.claude.com` |
| Codex | `api.openai.com`, `auth.openai.com`, `chatgpt.com` |
| GitHub Copilot CLI | `api.githubcopilot.com`, `*.individual.githubcopilot.com`, `*.business.githubcopilot.com`, `*.enterprise.githubcopilot.com`, `copilot-proxy.githubusercontent.com` |
| Gemini CLI, Antigravity CLI | `generativelanguage.googleapis.com`, `cloudcode-pa.googleapis.com`, `accounts.google.com`, `oauth2.googleapis.com`, `www.googleapis.com` |
| Cursor CLI | `*.cursor.sh`, `cursor.com` |
| OpenCode | `opencode.ai`, `models.dev` |
| GitHub | `github.com`, `api.github.com`, `codeload.github.com`, `objects.githubusercontent.com`, `release-assets.githubusercontent.com`, `raw.githubusercontent.com` |
| npm | `registry.npmjs.org` |
| PyPI | `pypi.org`, `files.pythonhosted.org` |
| Go modules and toolchains | `proxy.golang.org`, `sum.golang.org`, `storage.googleapis.com` |
| crates.io | `crates.io`, `index.crates.io`, `static.crates.io` |
| Docker Hub | `registry-1.docker.io`, `auth.docker.io`, `production.cloudflare.docker.com`, `production.cloudfront.docker.com`, `docker-images-prod.6aa30f8b08e16409b46e0173d6de2f56.r2.cloudflarestorage.com` |
| Ubuntu packages | `archive.ubuntu.com`, `security.ubuntu.com`, `ports.ubuntu.com` |

With [Docker inside sessions](#docker-inside-sessions), the session's `dockerd` has the
proxy variables, so image pulls work. Containers and builds you start need
them passed in:

```sh
docker run -e http_proxy -e https_proxy -e no_proxy ubuntu apt-get update
docker build --build-arg http_proxy --build-arg https_proxy --build-arg no_proxy .
```

Without them they have no way out, and apt fails with `Temporary failure
resolving 'archive.ubuntu.com'`.

> [!WARNING]
> An allowed host receives whatever the agent sends it. With `github.com`
> allowed, the agent can push anything to any repository your gh token can
> write. [security.md](security.md#limits) lists what else egress control does
> not stop.
