# Member environments
If you run agents, install a tool in your Cloudfield environment and verify it in a new session.

Your environment is your personal sandbox on the server. A session runs
one agent task in a separate sandbox. New sessions start from the standard
image (a copy of the system) until you save your own.

| Where you install | When a session sees it |
| --- | --- |
| [Shared home](environment-home.md), including `~/.local/bin` | At once in sessions that mount it. [Scoped](scoped-sessions.md) and [carried](security.md#carried-sessions) sessions see less. |
| System directories in **Environment** | After you save and start a new session. |
| `/tmp` | Saving skips it. |
| Inside one session | System changes stay with that sandbox. |

## Install tools in your environment

On **your computer**, run `cloudfield terminal`. Wait for a shell prompt in
the **environment terminal**. Install the PostgreSQL client there. The standard Ubuntu
image needs fresh package lists. Stop if either package command fails.

```sh
sudo apt-get update
sudo apt-get install -y postgresql-client
psql --version
```

Keep the version for comparison. Leave the terminal running.

## Save the environment

A save replaces your starting image. The server keeps a fallback image
and copies the new image to enabled [joined machines](machines.md) that
can run your sessions. Their administrators can read data there.
Keep credentials out of the image. Cloudfield never pushes it to a registry.

In **another shell on your computer**, run the following.

```sh
cloudfield env save
```

Expect `saved <tag>` followed by
`new sessions and terminals start from this environment`. Start a new
session and run `psql --version` in its terminal. Check for the same version.
New workspace shells and newly created environments use the image too.
Existing sandboxes keep their original image.

For a single project, use the [workspace environment](#workspace-environment).
For launch failures, check [resource limits](#resource-limits-and-launch-admission).
For host setup, see [Docker](#docker-inside-sessions) or [VMs](#sessions-in-virtual-machines).

### Saved image checks

If a check fails, Cloudfield keeps your unsaved changes and tries to
remove the rejected image. The error tells you which image new sessions
still use, either your last saved image or the standard image.
Sessions can launch during the check.

| Result | What to do |
| --- | --- |
| `terminal: environment terminal is not running; open it first` | Reopen with `cloudfield terminal` on your computer, check your changes and save again. |
| `could not be checked` | Read the accompanying error. The check can take up to ten minutes. |
| `would not start` in Docker | Docker pauses the terminal to commit. Cloudfield checks every image entry. A UID or GID above 65535 cannot map under Sysbox. Retry once. If it repeats, ask an admin to inspect host ownership. |
| `would not start` in a VM | Check the boot error. Cloudfield tests a shell as the terminal user in an offline VM. The root filesystem freezes for copying (five-minute failsafe). Home and `/tmp` remain writable. Image assembly continues after thaw. |
| `has no copy of your saved environment yet` | Wait for background copying or launch on the main machine. Automatic placement skips machines without a copy. Low disk stops new copies. Excluding your sessions prevents copying and removes the copy after its last VM stops using it. |

If the save reports unmappable owners, check the IDs and example paths
in the error. VM saves go into Cloudfield's image store. Cloudfield
checks them by booting a VM.

To check an **existing image saved with Docker**, give an admin the full
`saved image` tag from `cloudfield terminal status`. On the **server host**, the admin
can replace `IMAGE` with that tag and run this in Bash. Check for
`Export checked`. No output from `awk` means it found no unmappable owners.

```sh
set -o pipefail
if c=$(docker create "IMAGE" true); then
  docker export "$c" | tar tvf - --numeric-owner |
    awk '{split($2,a,"/"); if (a[1]>65535||a[2]>65535) print}' &&
    echo 'Export checked'
  docker rm "$c"
fi
```

### When a saved image cannot start

| Symptom | Recovery |
| --- | --- |
| `value too large for defined data type` or `mkdirall` with `permission denied` on an image directory | Cloudfield tries your previous saved image, then the standard one. Check the initial session status before the agent replaces it. For an environment terminal, check the server log. Repair and save from the working image. |
| Standard image also fails | Check the runtime error. Cloudfield forgets the failed images. It remembers a failed image only after a successful fallback, until server restart. |
| Permission denied on a mounted directory | Check the mount or [home](environment-home.md). This does not trigger image fallback. |

### When a saved image is missing

```text
scheduler: saved environment image "<tag>" is missing from the runtime; run cloudfield env reset to return to the standard image
```

A missing tag blocks both sessions and terminals. Check with the server
admin before [resetting](#reset-to-standard).

### Storage and configuration changes

| Event | What survives |
| --- | --- |
| Stop, shell exit or server restart | Unsaved changes normally remain. Use `cloudfield terminal stop` on your computer to stop without resetting. |
| Changed image, variables, mounts, user or resource limits | Cloudfield can recreate the terminal on reopening, losing unsaved changes. Save before a configuration change. This includes changes to the Assistant socket, managed Claude settings, VM `/tmp` and changes to the user ID. A running root terminal can be replaced when a session holds the home as UID 1000. |
| Save | Docker stores the image locally. VMs use `<data dir>/vm/images` and can copy a Docker save on first use. The fallback is the saved image this environment started from, or the previously selected image if this environment used the standard one. Older and untagged saves are cleaned up. Hourly cleanup retries images still in use. |
| Dashboard alternative | Open **Environment**. `Installs here reach agents after you save.` indicates no saved image. Select **Save environment** and wait for `Saved - new sessions use this environment`. **Stop…** preserves the sandbox. |

## Reset to standard

**Reset destroys your environment sandbox, unsaved system changes and
both saved images.** Your home stays. Keep a reviewed [recipe](#recipe)
first if you need to rebuild.

On **your computer**, run `cloudfield env reset`. Confirm with `y` or `yes`.
Expect `environment reset to the standard image`. Reopen with `cloudfield terminal`.
New sessions use the standard image too.

| Situation | Result |
| --- | --- |
| Decline the prompt | `cloudfield: cloudfield env reset: nothing was reset`, exit 1. |
| No terminal | `--yes is required because cloudfield env reset destroys your Environment's sandbox, unsaved changes and saved image: cloudfield env reset --yes`. Only use `cloudfield env reset --yes` if you accept that loss. |
| Dashboard with a saved image | **Environment actions → Reset to standard…** has the same effect. |

## Recipe

A recipe is an executable setup script at `~/.cloudfield/environment.sh`.
You run it yourself to rebuild on another image or server. Anyone who
can write your home, including your sessions, can change it. It runs
with passwordless sudo beside your logins, outside workspace egress
control. **Read it before running it.**

To move it to another server, include the recipe in a
[portable export](privacy.md#portable-export). Import writes the file
without running it.

1. On **your computer**, run `cloudfield env draft`. Check for
   `wrote ~/.cloudfield/environment.sh`. The command prints the draft to
   stdout and instructions to stderr. It starts a stopped environment and
   inspects it read-only with `/bin/sh` and a fixed PATH. An existing
   recipe stays unchanged unless you pass `--overwrite`.
2. In **Files → My files**, review the header, resolve each `TODO` and
   add missing install commands. Verify the intended base image. The
   header flags a fallback and can lack a base.
3. To rebuild here, [reset to standard](#reset-to-standard) only after
   preserving everything outside the home you need. On **your computer**
   run `cloudfield terminal`. In **Environment**, inspect and run the script.

   ```sh
   cat -v ~/.cloudfield/environment.sh
   ```

   Stop if you see unexpected marks such as `^[` or `^M`.
   If you trust every line, run `bash ~/.cloudfield/environment.sh`. Check
   each tool, for example with `psql --version`. Leave the main shell
   open and [save](#save-the-environment) from another shell.

| Draft entry | What you must supply |
| --- | --- |
| Manual apt packages beyond the baseline | Check `apt-mark showmanual`, `/etc/apt/sources.list` and `.list` or `.sources` files under `/etc/apt/sources.list.d`. Add required versions, sources and keys before installation. Source URLs can contain tokens, so the draft never copies them. |
| Global npm packages from your prefix or the image | Review draft lines with `npm install -g` for your prefix and `sudo npm install -g` for the image. Packages from `npm link` get a TODO. npm, corepack and Cloudfield-managed agents and adapters are excluded. |
| Unowned paths under `/usr/local` and `/opt` | The draft comments on paths up to two levels deep with sizes. Add installers, other copied files, system configuration and external pip or cargo installs yourself. |
| Missing baseline | Expect no apt package or path comparison and a TODO for every apt source. In **Environment** check `grep Commandline: /var/log/apt/history.log`. |
| `# not listed, unexpected name` or `# Could not read` | Check omitted entries manually. Invalid package names, control or format characters and invalid UTF-8 can hide commands. |

The baseline in `/usr/share/cloudfield/baseline` records manual apt packages,
apt source hashes and paths. Saves carry `cloudfield.standard-image` and
`cloudfield.standard-image-id` when known.

## The standard image

[Ubuntu 24.04](../images/standard/Dockerfile) includes Bash, build-essential,
curl, Docker, Git, `gh`, `ssh-keygen`, jq, Python 3 with pip and venv, ripgrep,
sudo, Go, Node and npm via fnm, uv and Rust via rustup. Install rsync separately.
The standard user is UID 1000 with home `/root`. Environment sudo is
passwordless. Session sudo follows the [permission tier](security.md#permission-tiers).

A server with session VMs downloads this image and builds a disk from it in
the background when it starts after an install or update, if the data
filesystem has room to spare. Otherwise the first environment or session that
needs the disk builds it. One that needs it sooner waits.

### Git in session environments

Use `git commit` in the session terminal if you need hooks. Cloudfield’s
own commits skip pre-commit checks, including **Commit selected** and
commits on close or idle release. Keep Git with prepared reference
transactions (`git update-ref --stdin` with `prepare`). If Git rejects
that command, install a compatible Git and save again or reset. Ubuntu 24.04 Git
works. Keep `gh` 2.81.0 or newer, `ssh-keygen`, `/bin/sh`, glibc, Bash,
curl and tar in custom images for GitHub and [editors](terminal.md#editors).

### Select the standard image

The default standard image follows the [server release](security.md#server-and-client-updates).
For a newer one, ask a super admin to update the server.
Your saved image takes precedence. To keep it, update the tool in your
environment and save again. To use the standard image, save needed
work outside the environment, [reset](#reset-to-standard), reopen and
check the tool version in a new session.

| Server setting or log | How image selection works |
| --- | --- |
| Release image | The default is `ghcr.io/cloudfield-ai/cloudfield-standard:<tag>` with the installed release tag. |
| `--standard-image` | Updating the server leaves this setting unchanged. On the server host use `sudo cloudfield-server config set standard-image IMAGE` with a new tag or digest, then `sudo systemctl restart cloudfield-server`. Check `sudo cloudfield-server config show`. Reused Docker tags require `docker pull IMAGE`. VMs require a new reference. |

## Docker inside sessions

Docker gives the agent root inside its sandbox without a sudo prompt.
Review the [security boundary](security.md#the-agent-container) first.
Isolated sessions get no daemon. VMs start their own without Sysbox.

For Docker-based sessions an admin installs Sysbox, a container runtime,
on the **server host**. Use Ubuntu or Debian on amd64 or arm64 with
Docker and Linux 5.19 or newer or the shiftfs module. Installation runs
as root.

```sh
sudo cloudfield-server sysbox install
sudo cloudfield-server sysbox status
```

Check for `on`. Allow a minute for detection. In a **new session** run
`docker version` and check for a server section. Existing containers
keep their runtime. Reopen your environment terminal.

| Setting or symptom | Result or recovery |
| --- | --- |
| `--container-runtime` | `auto` detects `sysbox-runc` each minute. Other names select registered runtimes. On the host use `sudo cloudfield-server config set container-runtime runc` and restart `cloudfield-server` to disable Sysbox. |
| `Docker inside sessions is unavailable on this host:` | Fix the reported prerequisite before retrying. A super admin can also use **Settings → Server → Install**. Host setup offers `cloudfield-server setup`. |
| Missing Docker CLI | In **Environment** run `sudo apt-get update && sudo apt-get install -y docker.io docker-compose-v2 docker-buildx`, then save. |
| `Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?` | Check Sysbox on Docker hosts. In VMs Docker commands wait for startup. Inspect `/var/log/cloudfield-dockerd.log` in the sandbox. A VM can launch despite failure unless setup needs Docker. |
| `runtime: dockerd did not become ready (exit 1): <last lines of the log>` | Docker launch fails. Check the log tail in the error. VM setup failures can include `dockerd exited <code>:`. |
| Images, containers and volumes | Each sandbox gets its own daemon without the host socket or privileged mode. Nested data disappears with the sandbox. Saving omits it. |
| Ports and DNS | Use `127.0.0.1` in the session for published ports. Nested Docker in containers uses `8.8.8.8` because `127.0.0.11` is local to the outer container. If blocked use `docker run --dns <your resolver>` or pass [proxy variables](#egress-control) on restricted networks. |

## Resource limits and launch admission

Check **Details** for a session’s CPU, memory and disk use against its
limits, including `--run-disk`. You can also check Chat or **Insights →
System**. Limits cap consumption. They do not reserve resources.

| Server flag | Default at zero |
| --- | --- |
| `--run-cpus` | Up to eight host CPUs |
| `--run-memory` | 8 GiB (8589934592 bytes) |
| `--run-pids` | 4096 processes and threads |

A super admin can change **Settings → Server → Session limits**
(`server.run_limits`). Check the effective values there. New sandboxes
inherit them. Existing sessions keep their limits.

| Override | Effect |
| --- | --- |
| Server host | For example, `sudo cloudfield-server config set run-memory 12884901888` sets 12 GiB after service restart. Saved dashboard fields override flags individually. Clear a field to use the flag again. |
| **New session → Session limits** (`run.launch` → `limits`) | Lower CPU, memory (GiB) or process limits. Only super admins may exceed server limits. Otherwise Cloudfield caps the value and tells you. Queued launches keep explicit choices. Blank fields use the limits at start. |
| [Operator file](server-admin.md#operator-managed-servers) | `settings.boot_vcpus` and `settings.boot_memory_bytes` in `--operator-file` replace VM flag defaults and cap new VMs, even for super admins. The smaller operator limit wins. Queued starts are checked again. Omit both for server defaults. |

Before starting sessions, environments, browsers or agent updaters,
Cloudfield checks free disk, memory and server memory pressure
(`memory.pressure`, `some avg60` below 10% when available). Docker must
support CPU quotas, memory, swap and PID limits.

| Refusal | Recovery |
| --- | --- |
| `scheduler: insufficient disk headroom` | Follow [disk recovery](failure-handling.md#recover-from-disk-pressure). A stopped sandbox wake needs 1 GiB free. Rebuilding after an end counts as a new launch. |
| `scheduler: insufficient host memory headroom` | Cloudfield can save idle VMs and retry. The [memory guard](failure-handling.md#recover-from-memory-pressure) can save a working VM with processes and wake it when memory returns. |
| `scheduler: host capacity unavailable` | Check the reported host measurement failure before retrying. |

### Live sessions per member

A live session holds or is starting a sandbox. The super admin sets
`max_live_sessions_per_member` in **Settings → Server → Live sessions per
member** (`server.live_session_limit`). Zero disables it. The suggested
number is the highest current member count. At that count another launch
needs a free place.

| Case | What counts |
| --- | --- |
| Queued, provisioning, running or needing attention | Includes paused and sleeping sandboxes and subsessions across workspaces, even for super admins. No individual exceptions. |
| Ended, spare, released or failed without a sandbox | Excluded until a sandbox starts again. |
| Lower limit or handoff | Stops nothing. The recipient can exceed the limit. New starts check and claim a place together. |
| Launch or resume of an ended session | Even a launch requesting a wait gets `-32002`, for example `Ada has 8 live sessions, the limit; close one or ask a super admin`. Above the limit the count to close leaves one free. |
| Open session without a sandbox | The start can fail after acknowledgment. Check its sandbox error. A subsession waits for room instead. |

Before freeing a sandbox, [check what goes away](failure-handling.md#free-a-sandbox-now).
Use **Free sandbox** or the printed `cloudfield free <session-id>` on your computer.
The session stays open. Retry the launch. The list shows eligible holders
least recently used first (`data.holding` gives `run_id` and `title`).
When resuming someone else’s session, you see only sessions you can kill.

### Awake sessions

Awake sessions hold running sandboxes from admission until sleep, pause or
removal. Paused, sleeping and spare sessions are excluded. A VM still
running after a failed halt or partial wake keeps its place. Retrying
uses that place. An in-memory sleep can thaw without fresh admission.

On the **server host**, enable the settings (off by default).

```sh
sudo cloudfield-server config set awake-settings true
sudo systemctl restart cloudfield-server
systemctl is-active cloudfield-server
```

Expect `active`. As super admin, open **Settings → Server → Awake sessions**
(`server.awake_settings`) and check the effective values. Lowering the
awake limit leaves running sessions alone.

| Setting | At zero or off | When enabled |
| --- | --- | --- |
| `max_awake_sessions` | Unlimited | Counts all members and subsessions across machines. |
| `cpu_floor` | No minimum | On the main machine, (awake + 1) × floor must fit available cores after reserves. Calculated in thousandths. Counts affinity-allowed physical cores or CPU threads when topology is unavailable. A lower launch CPU limit fails immediately. Existing sessions can wake. |
| `host_cpu_reserve` | None | Subtracts cores before the floor check. VM hosts with `carry-git-work` and `durable-commits` also reserve one [rescue core](failure-handling.md#a-kept-checkout). |
| `session_slice_weight` | Restore original | Requires the VM slice. Sets systemd `CPUWeight` from 1 to 10000 at runtime until host restart or replacement. Zero restores the weight before the first change. Intervening admin changes may need a reboot. |
| `max_waiting_starts` | 8 | Waiting launches per member, always at least `max_awake_sessions`. |
| `start_wait_seconds` | 24 hours | Whole seconds up to 9223372036. |
| `max_spares` | 16 | Lowering removes excess ready spares. |
| `start_brakes` | Unlimited | Limits new launches. Wakes, resumes and attempts failing before session creation do not count. |

**Start rates.** For A awake slots and M approved members able to launch
in a workspace, limits are `max(6, 3 × A)` per minute, `max(30, 20 × M)`
per hour and `max(120, 60 × M)` per day. Unattended starts wait at the
limit. People wait at twice the limit and get a refusal with the next
time at four times. With `max(20, 10 × A)` starts waiting, another
unattended start stays outside the queue until retried. Restart clears
counts.

**Operator settings.** `awake_sessions` caps the awake limit.
`cpu_floor_millicores`, `host_reserve_millicores`, `session_slice_weight`,
`waiting_per_member`, `wait_seconds` and `spares` override matching fields.
The server rereads every ten seconds and retries failed changes. Removing
a field restores its saved setting. With `operator-owns`, writes fail
with `set by your operator`.

**Waiting for room.** For `Waiting for a free session. 2 of 2 awake.`
or `Waiting for room on the server.`, check the waiting launch page
(`server.awake`). You see readable sessions and counts by owner for others.
**Sleep now** interrupts active work. Confirm only if you can pause that
session. Its place frees once frozen. **Resume** needs another place.

| Request | What happens next |
| --- | --- |
| [Waiting launch](failure-handling.md#a-launch-that-waits-for-room) | Cloudfield tries the longest-idle sessions first, including sessions kept up by connections. Turns, requests, operations and foreground work can prevent sleep. A launch that fits a joined machine can pass one waiting for local room. |
| `A start asked for earlier goes first.` | People first, then fewest awake sessions per member, then oldest request. After four personal starts, an unattended start goes first. Blocked starts take no turn. |
| Subsession | Waits for parent, live limits and older siblings without blocking others. After timeout, expect `no room within 24 hours; the last refusal:` at defaults. |
| Scheduled launch | Retries every 30 seconds until admitted, another error, next due time, timeout from scheduled time or restart. |
| Disk wake | Keeps its place through memory and disk refusals until timeout or restart. Cloudfield retries the wake. Resend any refused prompt yourself. |
| Open session rebuilding after [release](failure-handling.md#idle-release) | With a floor or awake cap, CPU, memory or awake refusals preserve the message, error and queue position across restarts without timeout. Retries on capacity changes and regular sweeps, spaced by 30 seconds per session. Pause suspends waiting. For other failures use **Resume**. |
| Paused or ended session | `Paused, waiting for a free session` means automatic retry. The original login, choices, device or connector and permissions are checked again. Pause, another resume, session end or reopening, timeout or restart ends the wait. **Stop waiting** cancels without pausing a session already resumed. Assistant retries are manual. |
| **A waiting resume did not start** | Read the reason, fix access or capacity and resume again. Send refused messages again. Only the resume retries. |

## Sessions in virtual machines

New servers use `session-runtime vm`. An older server whose
`/etc/cloudfield/server.conf` doesn't set it stays on `docker` until you
switch. With `vm`, Cloud Hypervisor runs a virtual machine per new session, member environment,
Assistant sandbox, agent updater and [dictation engine](dictation.md#the-engine-container).
The development browser runs inside the session VM.

**Save environments before switching.** Cloudfield stops old Docker
environment terminals. Their unsaved changes stay in Docker, subject to
disk cleanup. Running Docker sessions keep their runtime through sleep
and resume until they need a new sandbox.

On the **server host**, check [VM prerequisites](server-admin.md#hosts-for-vm-sessions).
You need root, systemd, Docker, KVM and XFS with reflink. Installation
checks KVM and storage and installs the hypervisor, disk and firewall
tools and guest kernel at `/usr/local/lib/cloudfield/vmlinux`.

```sh
sudo cloudfield-server vm install &&
sudo cloudfield-server config set session-runtime vm &&
sudo systemctl restart cloudfield-server
systemctl is-active cloudfield-server
sudo cloudfield-server config show
```

Check for `active` and `session-runtime` set to `vm`. Start a new session
and check `systemctl list-units 'cloudfield-vm-*.service'` on the host for its
ID. **Never restart a VM unit directly.** This replaces the running VM
and loses the session. Before returning to Docker, close or kill all VM
sessions. Docker mode leaves their units running unmanaged.

### VM resources and storage

| Resource | What to check |
| --- | --- |
| Session | `cloudfield-vm-<run id>.service` in `cloudfield.slice` survives server restarts. [Unit restrictions](security.md#the-agent-container) hide unrelated data. |
| Logs | Under `<data dir>/vm/<run id>/`, `monitor.log` covers the latest start or restore, `monitor.log.1` the previous one. `console.log` and `console.log.1` hold up to 1 MiB each. Boot and restore errors include log tails. |
| CPU | Whole vCPUs rounded up, exact `CPUQuota`. Starts and disk wakes get `CPUWeight=1000` within the slice until agent open, first terminal output, successful wake or one minute. Other VMs and in-memory wakes normally have 100. Check `cpu.weight` under `/sys/fs/cgroup/cloudfield.slice/cloudfield-vm-<run id>.service/`. The server retries leftover raised weights on restart. |
| Memory | Guest gets the limit plus 1/32 plus 432 MiB. Unit `MemoryMax` adds 512 MiB. `MemorySwapMax=0` prevents host swap. Guest swap adds a quarter of the limit to the data disk. |
| Processes | Guest enforces the process ceiling. Open-file limits start at 1024 soft and 524288 hard. Any user can ping and listen below port 1024. |
| Data disk | Sparse 16 GiB for sessions, 32 GiB for environments, plus swap. Nested Docker, `/tmp` and Isolated home changes share space. Reserved space reduces usable capacity. Check all disks against the [session disk limit](failure-handling.md#disk-limit-per-session) for `No space left on device`. |
| Checkout | Each repository gets its own disk. Git runs inside the VM. XFS supports `cp --reflink=always` and [working copies](coordination.md#working-copies) at `/workspace-copies/<name>`. Existing disks keep their filesystem. |
| Home | The file service presents files as owned by the session user and enforces read-only mounts. Reopen to see other sessions’ writes. Listings and stat can lag a second. |
| Agents | A read-only program disk per installed version stays until superseded and unused, or seven unused days for the newest. [Agent databases](harnesses.md#agents-in-session-vms) are per session. omp uses a login broker. Copilot and Antigravity copy logins on cold starts. |
| Environment | `cloudfield-vm-terminal-<member id>.service` retains its root disk after stop or host startup failure. An unmountable root is replaced. Switching back can recover the old Docker terminal until reset, member removal or [disk reclaim](failure-handling.md#recover-from-disk-pressure). |
| Assistant and updater | Fresh roots replace their old Docker containers. A second Assistant sandbox can stay ready for five minutes. See [where it runs](assistant.md#where-it-runs). |
| Browser | A read-only disk supplies the browser on cold start. It shares VM memory under its own cap. Pages survive memory save and restore. If the disk was still building or the browser changed, cold-start again. |

For a small mirror update, a VM can start from the previous checkout
disk while the new one builds. The missing Git objects and changed files
count toward the session’s disk limit. Setup runs at the new commit.
Other remote-tracking branches can be older. Fetch before relying on them.
Large updates and changes to `.gitattributes` wait for the new disk.

### VM caches and startup errors

Sleeping VMs keep their cache layers. A stopped VM holding its checkout
can linger ten minutes. Resume during that interval reuses the layer.
On final power-off or removal of stopped or saved state, Cloudfield can
copy changes into the [shared cache](environment-home.md#tool-caches).
Only the layer being copied stays under `<data dir>/vm/images/tmp`.
If the copy exceeds 20 GiB, Cloudfield drops the shared cache. The next
session starts with an empty cache.

| If the cache stays old | Reason |
| --- | --- |
| No new copy | Isolated session, unchanged free blocks and inodes, forced shutdown, newer shared copy, restart or reuse before copying finished. |
| Disk pressure | A copy would leave less than the growth threshold plus 4 GiB after pending writes. |
| `vmimage: promote cache: skipped: another cache is being copied, and the store copies one at a time` | Concurrent stops do not queue copies. |
| `disks still read through 3 caches of the pool, which holds at most 3` | Wait for VMs using older copies to stop. Existing extra copies remain while in use. |

| Host symptom | Action |
| --- | --- |
| `vmimage: prepared checkout disks are ext4, which cannot clone files, until the server restarts` | Check XFS kernel support, loop devices, `mkfs.xfs` and its `lts_6.6.conf` or `lts_6.1.conf` under `/usr/share/xfsprogs/mkfs/`. Restart after fixing. |
| `vmimage: this prepared checkout disk is ext4, which cannot clone files` | Fix the reported build or mount failure. The next disk retries XFS. |
| `vm runtime: return a started VM to the CPU weight of the others; it keeps the CPUs ahead of them` | Check `cpu.weight` on the server host. The server retries on restart. To restore the normal share immediately after startup use `sudo systemctl set-property --runtime <unit> CPUWeight=100`. Check for `100`. |
| [Guest freeze](failure-handling.md#what-happens-when) | Use the supplied kernel. A running VM keeps its kernel until disk boot. Keep `CONFIG_PARAVIRT_SPINLOCKS` off, especially on Linux 6.15 and newer. |

For a custom `--vm-kernel`, start with the release’s
[kernel configuration](../images/kernel/config-x86_64). Use Linux 5.14
or newer with `CONFIG_NAMESPACES`, `CONFIG_NET_NS`, `CONFIG_SECCOMP`,
`CONFIG_SECCOMP_FILTER`, `CONFIG_TMPFS`, `CONFIG_PROC_PAGE_MONITOR` for
`/proc/kpageflags` and `CONFIG_INIT_ON_ALLOC_DEFAULT_ON`. Keep zeroed
allocation enabled at boot.

### VM networking

On the **server host**, run `sudo nft list table inet cloudfield_vm`. Check
the forward chain’s `oifname` set before trusting network isolation.
Cloudfield rebuilds the table from `<data dir>/vm/firewall.nft` on server
start and VM boot. Keep it in place. Without it, a FORWARD drop policy
blocks routing but VM traffic to the host loses this filtering.

| Path | Access |
| --- | --- |
| Ordinary main-machine VM | `10.200.0.0/16`, tap `cfdvm<n>`. Can reach the host, internet, routed LAN, VPNs, tailnet peers and accepted subnet routes. No forwarding into other session VMs, new inbound forwarded connections, IPv6 or spoofed source addresses. |
| Blocked addresses | `169.254.0.0/16`, `100.100.100.200`, `168.63.129.16` and `100.100.100.100`. Port 53 to configured upstream resolvers goes to the relay. |
| LAN | Physical NICs, VLANs over LAN and bonds, teams or bridges with LAN ports. Bridged LAN guests are reachable. |
| VPN | WireGuard, layer-3 tun, `ovpn`, `ovpn-dco`, `xfrm`, `vti`, `vti6` and PPP. WireGuard can expose other nodes’ Kubernetes pods. |
| Route exceptions | On the host, check `ip route get 1.1.1.1` and `ip route get 128.0.0.1`. The selected interfaces count regardless of type. Other veth, tap, dummy, VXLAN, Open vSwitch and internal-only bridge routes fail with `No route to host`. Boot, wake or restart refreshes links. TCP MSS follows outgoing MTU. |
| DNS | `10.200.0.1` relays to the first three host `/etc/resolv.conf` servers including local stubs. Guest search domains follow the host. Lookups can fail during restart. Older VMs may directly query obsolete upstreams until cold boot. Upstreams come from `/run/systemd/resolve/resolv.conf`, then `/etc/resolv.conf`, then `8.8.8.8` and `8.8.4.4`. |
| Restricted VM | `cfdvme<n>` reaches only the [egress proxy](#egress-control) at `10.200.0.1:3128` on `cfd-vmproxy`, without DNS. The proxy identifies the VM by address. Marked traffic (`0x1000000`) passes host INPUT and FORWARD drop policies. Existing Docker sessions keep `cloudfield-egress`. |

## After a session closes

| Action | What happens to your work |
| --- | --- |
| Report success or failure | Interactive sessions stay open. Idle Enhanced Claude Code and VM sessions can [sleep](failure-handling.md#idle-sleep). Ordinary VM sleep pauses memory before saving it to disk. [Scoped sleep](scoped-sessions.md#what-happens-to-a-sleeping-session) differs. |
| Leave a session unused | After 48 hours by default, even a waiting session can [release](failure-handling.md#idle-release) its sandbox. Cloudfield commits work and leaves the session open. Message it or choose **Resume** for a new sandbox. |
| **Close** | Cloudfield commits to the branch and removes the sandbox and browser. Save ignored files and system changes separately first. A sleeping VM can boot without its agent to commit. **Resume** rebuilds on the branch. Opening Browser recreates its companion. [History and other records remain](privacy.md#remote-development-data). |

Check [Close, Kill and Delete](failure-handling.md#what-stays-after-a-session-ends)
before discarding a session.

## Workspace environment

A workspace groups a repository and its sessions. Its owner or a super
admin can configure **Workspace settings → Environment**. Everyone with
access can read the script, variable names and plain values. They apply
to new session sandboxes for all members. Existing sandboxes keep their
values through pauses and mode switches. The environment terminal does
not run the script or receive workspace variables.

Run the following commands on **your computer**. Substitute your workspace
for `web`.

### Setup script

The script runs before the agent with access to the launcher’s home,
caches and workspace secrets. In Default sessions, sudo runs here
without approval. Keep credentials out of the script and output. Review
the existing script before replacing it.

```sh
cloudfield workspace env script --workspace web
```

Expect the current script or `no setup script`. Prepare a local `setup.sh`
(for example, `npm ci` for a Node project with a lockfile). Then run the
following and check for `setup script set` and the exact script.

```sh
cloudfield workspace env script --workspace web --file setup.sh
cloudfield workspace env script --workspace web
```

Launch a new session and check the installed dependencies before relying
on the script. Setup has no time limit and can hold other launches by
the same member. Keep builds and tests out of it.

| Context or error | Behavior and recovery |
| --- | --- |
| Shell | `/bin/sh -ec` as the session user in `/workspace`, with merged output. Extra repositories from `cloudfield session --repo` live under `/repos/<workspace name>`. The primary script gets `CLOUDFIELD_RUN_ID` and `CLOUDFIELD_WORKSPACE_ID`. |
| `E: Unable to locate package` | Refresh the standard image’s package lists first, for example `sudo apt-get update && sudo apt-get install -y libpq-dev`. Root access uses the image’s sudo. |
| `sudo: an isolated session cannot run commands as root` | Remove sudo steps for Isolated sessions or install the dependency in the saved image. |
| `runtime: setup script exited 1` | Launch fails and Cloudfield removes the sandbox. Check `setup script output:` in the CLI or **New session**. Fix the first error, upload and retry. The launcher gets the last 16 KiB after exact secret masking. On Docker hosts, the server logs the script as written and masks the output on failure. |
| Remove setup | `cloudfield workspace env script --workspace web --clear` prints `setup script removed`. |

### Variables

Use plain values only for data everyone in the workspace may read.
Check the list before changing `NODE_ENV`. After setting it, look for
`NODE_ENV=test` in the response.

```sh
cloudfield workspace env list --workspace web
cloudfield workspace env set --workspace web NODE_ENV=test
```

| Constraint | What to do |
| --- | --- |
| `a variable name must not be empty or contain "=" or NUL` | Pick a nonempty name without those characters. Values cannot contain NUL either. |
| `CLOUDFIELD_ENHANCED: Cloudfield sets this name itself; it is not passed into sessions` | Avoid reserved variables. Entries from `workspace.add` or `workspace.import` can stay listed with a note but never reach sessions. |
| Value has no effect | Cloudfield sets `HOME`, `TERM`, the signing agent’s `SSH_AUTH_SOCK` and `GIT_AUTHOR_*` and `GIT_COMMITTER_*` identity fields. It prefixes `PATH` with `~/.local/bin`. [Scoped sessions](scoped-sessions.md#install-tools-for-one-sandbox) append a private `bin` directory for default npm or Cargo installs. |
| Remove a value | `cloudfield workspace env unset --workspace web NODE_ENV` returns the updated list without that name. |

### Secrets

**A secret hides the value in settings.** Session processes can read it.
Anyone who can launch or message a session can get it printed. Existing
sandboxes retain old values. [Check storage and access](security.md#workspace-secrets)
and rotate exposed credentials at the issuer.

On **your computer**, set or replace a secret through the hidden prompt.
Check for `NPM_TOKEN (secret)` without the value.

```sh
cloudfield workspace env set --workspace web --secret NPM_TOKEN
cloudfield workspace env list --workspace web
```

| Alternative | Consequence |
| --- | --- |
| Scripted input | Redirect stdin from a protected file. Keep secret values off the command line. |
| Import | Review the file or preview **Import .env…**. `cloudfield workspace env import --workspace web .env` imports secrets. `--plain` exposes values to workspace members. |
| Write a file | Even ignored files are readable to session viewers. Add `.env` to `.gitignore` before writing. For one session use **Files**. A setup script can write `printf 'DATABASE_URL=%s\nSTRIPE_KEY=%s\n' "$DATABASE_URL" "$STRIPE_KEY" > .env` for single-line values. |

### Egress control

Egress control limits outgoing connections. Allowed hosts can receive
anything the agent sends. Allowing `github.com` lets a session push
anywhere its token can write. Check [network limits](security.md#limits)
before enabling it. Environment terminals and agent installs still
connect directly.

On **your computer**, review the default host list first. Expect
`egress control off` on an unconfigured workspace.

```sh
cloudfield workspace env egress list --workspace web
```

When the list is ready, enable it. Check for `egress control on` and test
the next launch. Switching on or off only affects new sessions. Host
edits affect restricted sessions immediately and close connections to
removed hosts within ten seconds.

```sh
cloudfield workspace env egress on --workspace web
```

| Change | Command on your computer |
| --- | --- |
| Add a host | `cloudfield workspace env egress allow --workspace web pypi.example.com` |
| Remove that host | `cloudfield workspace env egress deny --workspace web pypi.example.com` |
| Disable the list | `cloudfield workspace env egress off --workspace web` |

Check the returned list after each edit. **Environment** in workspace
settings has the same controls. Exact names match one host.
`*.example.com` matches subdomains only. Isolated sessions always use
the proxy and only the first six agent rows, regardless of your settings.
For pi, oh-my-pi, OpenCode or a model gateway, check the provider’s host.
Telemetry, updates and error reporting may need other hosts.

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

### Network failures

| Symptom | Explanation and recovery |
| --- | --- |
| HTTP 403, `cloudfield: egress to example.org denied; allow it with cloudfield workspace env egress allow --workspace <workspace-id> example.org` | Review the destination before authorizing it. The timeline records one refusal per host for up to 20 hosts. CONNECT returns the reason in its status line too. |
| Allowed host still refused | The proxy resolves names and refuses loopback, private, link-local, tailnet (`100.64.0.0/10`), cloud metadata and server addresses. Private model gateways remain unreachable. |
| Tool cannot connect | Use the injected `HTTP_PROXY`, `HTTPS_PROXY`, lowercase equivalents and `NO_PROXY`/`no_proxy` (`localhost,127.0.0.1,::1`). Setup receives these and `NODE_USE_ENV_PROXY=1` over workspace settings. HTTPS uses CONNECT. HTTP is forwarded. The browser has no proxy and can reach local session services. |
| `prepare the egress proxy: egress: listen on <gateway>:3128: bind: address already in use` or `502` with `cloudfield: look up session <session-id>: ...` | Only one server can bind the internal Docker network `cloudfield-egress` gateway on port 3128 per daemon. It binds on first restricted launch or on restart with existing restricted containers. Use separate daemons. |
| `Temporary failure resolving 'archive.ubuntu.com'` | Nested Docker pulls use the daemon’s proxy. Pass variables to containers and builds too. |

In a **restricted session terminal** with Docker, check for successful
package index downloads. Run the build from a directory with a Dockerfile.

```sh
docker run -e http_proxy -e https_proxy -e no_proxy ubuntu apt-get update
docker build --build-arg http_proxy --build-arg https_proxy --build-arg no_proxy .
```
