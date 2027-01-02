# Configure a Cloudfield server

Use this reference to check a Linux host and configure access, capacity and operator permissions.
[Install the server](install.md) first. Check each change with `sudo cloudfield-server status`.

## Server prerequisites

The [installer](install.md) sets up [virtual machines](#hosts-for-vm-sessions) for sessions. Check these requirements before you start.

- An x86-64 Linux machine with systemd running and root access for setup.
  A headless server is fine. Windows and macOS run only clients.
- `/dev/kvm`: bare metal, or a cloud VM with nested virtualization.
- Linux 6.8 or newer. `uname -r` prints the version; Ubuntu 24.04 ships 6.8.
- The data directory, `/var/lib/cloudfield`, on XFS. Ubuntu and Debian install on
  ext4 by default. The [installer](quickstart.md#1-install-the-server) asks before it prepares XFS.
- Docker Engine, running. On a new server, let the installer set it up. The
  `cloudfield-server` unit requires `docker.service`, so the snap package does
  not work, and the server reads images that exist only in Docker through it.
  [Added logins](agents.md#several-logins) need Docker Engine
  26.0 or newer; `docker version --format '{{.Server.Version}}'` prints yours.
- git, and `ssh-keygen` (package `openssh-client` on Debian and Ubuntu), which
  git uses to sign the commits Cloudfield makes for members who connected
  GitHub.
- At least 2.5 GiB of available memory and 10 GiB of free disk, plus disk for
  the images the server pulls on first use. A session starts only while 2 GiB of
  memory (a tenth of RAM above 20 GiB) plus 512 MiB per session starting stays
  available, and while the data and Docker filesystems keep their reserve (5%
  of the filesystem, at least 5 GiB, at most 20 GiB; `min-free-disk` overrides
  it) plus 1 GiB per starting session free
  ([environments.md](environments.md#resource-limits-and-launch-admission)).
  The data filesystem also keeps free the room to save the sessions' memory, the
  host's RAM, at most a tenth of the filesystem and at least 4 GiB
  ([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)).
  `cfd-server install` warns below this.
  The server keeps each member who launches
  Enhanced sessions
  [spare sessions](enhanced-sessions.md#spare-sessions) for 8 hours after
  a launch, at most 16 at once, and makes one only while twice that memory
  reserve plus 1 GiB stays available.
- `/proc` mounted, as systemd mounts it. The server opens directories in
  checkouts and homes through `/proc/self/fd`; without it those opens fail
  with `rootfs: retain directory "<name>": ...`.
- Optional: Tailscale. Without it the server needs only outbound HTTPS to the
  edge ([networking.md](networking.md)).
- Optional: dictation, which transcribes speech on the server,
  needs 690 MB of disk plus a 100 MB image, and 2 GiB of available
  memory while it runs; install it with `sudo cfd-server dictation install`
  ([dictation.md](dictation.md)).

A server whose `session-runtime` is `docker` runs every session and member
environment in a Docker container. It may be amd64 or arm64, and needs 6 GiB
of free disk but neither `/dev/kvm` nor XFS. To set up a new one, install the
program with `--server --role none` as in
[Start and claim a new server](#start-and-claim-a-new-server), then run
`sudo cloudfield-server install --session-runtime docker`. For such a server:

- Check `uname -r` for Linux 5.14 or newer.
  Naming which session holds a lock on a home file (`home.locks`,
  [local-gateway.md](local-gateway.md)) needs Linux 5.14 or newer, whose
  descriptor information (`/proc/<pid>/fdinfo`) carries the file's inode. On
  an older kernel the lookup answers `home.locks needs a host kernel of Linux
  5.14 or newer; this host runs Linux <release>`, the release read from
  `/proc/sys/kernel/osrelease`.
  The view staging git runs in (`git-view`, on by default,
  [security.md](security.md#the-agent-container)) needs Linux 5.14 or
  newer. On an older kernel the server does not start, and its error ends:
  "the view staging git runs in needs Linux 5.14 or newer; this host runs
  Linux <release>. Update the kernel to Linux 5.14 or newer, or turn the
  view off with `sudo cfd-server config set git-view false`; the
  server then runs staging git without a view." The release comes from
  `/proc/sys/kernel/osrelease`. Without a view, staging git is no longer
  limited to the checkout's own objects.
- Optional: Sysbox, so agents can run Docker inside their sessions. Setup offers
  it on Ubuntu and Debian
  ([environments.md](environments.md#docker-inside-sessions)).

## Hosts for VM sessions

With `session-runtime vm`, each session runs in its own Cloud Hypervisor
virtual machine ([environments.md](environments.md#sessions-in-virtual-machines)).
The host must be x86-64 and expose `/dev/kvm`: bare metal, or a cloud VM with
nested virtualization. It needs Linux 6.8 or newer: Cloud Hypervisor v55.0
exits on a kernel whose KVM lacks `KVM_CAP_USER_MEMORY2`, which 6.8 added.
Check the kernel with `uname -r`.

Every start of a server with `session-runtime vm` writes two of the host's
huge page settings and logs each one it changes, so the host backs a booting
guest's memory with 2 MiB pages:

```sh
cat /sys/kernel/mm/transparent_hugepage/shmem_enabled               # never becomes advise
cat /sys/kernel/mm/transparent_hugepage/khugepaged/max_ptes_none    # becomes 0
```

Under `advise` only shared memory that asks for huge pages gets them, as
Cloud Hypervisor asks for a guest's. With `max_ptes_none` at 0 the kernel
merges 4 KiB pages into a huge page only where all 512 are in use, for
every process on the host, so it does not refill memory a guest returned.
Any other value of `shmem_enabled` is left as it is. To keep guest memory on
4 KiB pages write `deny` there before the server starts, after each boot of
the host: the server then writes neither file. `deny` is the kernel's
emergency setting and also turns huge pages off on every tmpfs mount of the
host. Both settings last until the host reboots.

Cloudfield requires XFS with reflink. Keep VM disks, checkouts and the
image store on one filesystem. Leave space for the full size of a copy
even when the files share blocks. [Recover from disk pressure](failure-handling.md#recover-from-disk-pressure).

For an existing installation, check the filesystem and mount point.
On the standard path, the first command should show `xfs` and the second
should print `reflink=1`.

```sh
findmnt -no FSTYPE,TARGET -T /var/lib/cloudfield
sudo xfs_info "$(sudo findmnt -no TARGET -T /var/lib/cloudfield)" | grep -o 'reflink=[01]'
```

### Make the data disk

**Stop if the data directory contains files.** Do not format the disk or
mount another filesystem over it. [Back up the data](server-recovery.md#back-up-a-stopped-server)
and verify the backup before doing anything else.

[Run the installer](quickstart.md#1-install-the-server) in a terminal.
It reuses XFS with reflink without a storage prompt. Otherwise it looks
for a writable, nonremovable spare disk of at least 16 GiB. It skips
partitions, mounted disks and disks with data. Scanning every block can
take minutes.

- **Spare disk.** Check the name and capacity. **Formatting erases the
  whole disk.** Approve only an empty, persistent disk set aside for
  Cloudfield. The installer checks it again before formatting.
- **No eligible disk.** The installer offers one XFS file. It reserves
  up to 100 GiB by default and leaves at least 30 GiB for the system and
  Docker. The smallest file is 16 GiB, so you need 46 GiB free.

Wait for each question. Type `yes` to agree. Pressing Enter or typing
`no` stops installation. To leave the spare alone, decline and rerun
the installer with `--data-storage file` after `--server`.

Check that `findmnt -no FSTYPE,TARGET -T /var/lib/cloudfield` shows
`xfs`. For a new disk or file, `cloudfield-data.service` mounts the
filesystem by UUID before the server starts. Rerunning the installer
reuses working storage without resizing the file.

#### Without a terminal

Use root or passwordless sudo. **These choices authorize storage and
missing packages without a prompt.** Append one to `--server`.

| Option | Action |
| --- | --- |
| `--data-storage existing` | Require existing XFS with reflink. |
| `--data-storage file --data-file-size-gib 64` | Reserve a 64 GiB file. Choose at least 16 GiB and leave 30 GiB free. |
| `--data-storage /dev/DISK` | Authorize formatting a specific empty disk. Replace `/dev/DISK` with the verified whole device from `lsblk`. |

The default `auto` requires a terminal. In a terminal the installer
still asks before formatting or creating a file.

#### If the mount fails

Check `sudo journalctl -u cloudfield-data` and `lsblk -f`. Compare the
UUID with the first line of `/etc/systemd/system/cloudfield-data.service`.
Reconnect a missing disk or restore the original file before retrying.
Never mount new storage over existing data.

Only if a new disk never finished formatting, clear its mount entry
with `sudo /usr/local/bin/cloudfield-server remove-data-mount`. This
leaves the disk intact. Rerun the installer with a blank disk or a file.
A partial filesystem rules out the disk.

### Check and prepare the host

`install` and `vm install` first open `/dev/kvm` and ask it for
`KVM_CAP_USER_MEMORY2`, then check the data directory's filesystem, and stop with the error when one of these
fails, such as
`session VMs need KVM: open /dev/kvm: no such file or directory` or
`session VMs need Linux 6.8 or newer: /dev/kvm has no KVM_CAP_USER_MEMORY2, which Cloud Hypervisor v55.0 requires`;
`install` then writes nothing. They install `qemu-img`, `mkfs.ext4`,
`mkfs.xfs`, `/usr/libexec/virtiofsd`, `iptables`, `nft` and `ip` with
`apt-get` when missing (Ubuntu 24.04 and newer ship `virtiofsd` at that
path). Only `mkfs.xfs` may stay missing, which they report as
`mkfs.xfs is not on PATH, so new checkout disks are ext4, whose files a session cannot clone`
([environments.md](environments.md#sessions-in-virtual-machines)). They
also install Cloud Hypervisor v55.0 at `/usr/local/bin/cloud-hypervisor`
after checking its SHA-256, and the
release's guest kernel `cloudfield-vmlinux-x86_64` at
`/usr/local/lib/cloudfield/vmlinux` after checking it against the signed release
manifest, noting the release in `vmlinux.release` beside it. Nothing is
replaced until every download has checked out. A `vm-kernel` set to another
path, or a development build, keeps the kernel already there. With
`session-runtime vm` the server manages `/usr/local/bin/cloud-hypervisor`:
replace it, and the next start puts the pinned one back. The server
also adds the system user `cloudfield-omp` that omp's auth brokers run as.

The server downloads the oh-my-pi release whose auth broker holds session VMs'
omp logins when someone first installs or uses omp, to
`/usr/local/libexec/cloudfield/omp` after checking its SHA-256
([harnesses.md](harnesses.md#oh-my-pi-in-session-vms)). On a server whose
members have used omp, a start after an upgrade replaces it in the background
when the release pins another; each account's broker moves to it when that
broker next starts.

`install` leaves
Sysbox out: sessions and environment terminals run their own Docker daemon in
their VM.

For source and licenses, use **Source code** on the same release as the
installed version. On releases with `cloudfield-notices.txt` and
`cloudfield-vmlinux-x86_64-source.tar`, both files are covered by the signed
manifest. The latter includes the Linux guest kernel source, GPL v2 and
syscall exception, effective configuration and rebuild instructions. Check
its SHA-256 against the verified manifest before extracting it. For a
modified kernel, use a separate `--vm-kernel` path.

On hosts with `needrestart`, check `/etc/needrestart/conf.d/cloudfield.conf`.
The server writes this file to prevent automatic restarts of `cloudfield-vm-*`
units during package maintenance. Restarting a VM loses the running session.

On AWS, use an instance with nested virtualization or a bare metal host.
Keep the metadata hop limit at 1 and require IMDSv2. Use persistent storage
for the data disk. Stopping an instance can erase its local instance storage.

## More machines

A server can run sessions on [more machines](machines.md). Each installs the
same `cloudfield-server` binary and joins with a code. It runs
`cloudfield-host.service`, not `cloudfield-server.service`, and needs neither Docker
nor a database.

## First boot

On a new Linux server, follow the [quickstart](quickstart.md) to install
Cloudfield and start a session. For manual setup on a prepared VM host,
use the steps below.

- Already have members? [Restore access](#restore-access-to-an-existing-server).
- Assigning the owner by program? [Provision before first start](edge.md#a-server-a-program-made).
- Managing team limits? [Set operator policy](#operator-managed-servers).

### Start and claim a new server

For manual setup, check the [prerequisites](#server-prerequisites) and mounted
[VM data disk](#hosts-for-vm-sessions). The installer replaces the binary.
VM installation checks KVM and XFS with reflink, installs missing tools
and prepares the guest kernel. The service requires Docker even with VMs.

**The edge operator can sign in as any member.** Choose a trusted
relay for GitHub sign-in. Both sides connect out. SSH stays encrypted
end to end. The edge sees the server's hostname, public host
key and IP address, who signs in, device names, client IP addresses,
traffic times and volume.

The default is `https://edge.cloudfield.ai`. For your own edge, add
`--edge-url <url>` to `install` and `--edge <url>` to both `cfd login` and
`cfd link`. A bare claim code contains no edge address.

1. On the server, run the [installer](client-install.md#the-install-script) with `--server`.
   This installs only the server. `--role none` skips interactive setup.
   The second command configures the service without starting it.

   ```sh
   curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --server --role none &&
   sudo cloudfield-server install --session-runtime vm
   ```

   Look for `Done: the server is set up.` and the server ID. Resolve any
   `warning:` about git, ssh-keygen, systemd, memory or disk before use.
   For a KVM or filesystem error, [check the host](#check-and-prepare-the-host)
   and rerun the second command.

2. Start the service. It creates the database and repository directories.
   Keep the SSH host key created during installation. Clients pin it
   and the edge identifies the server by it.

   ```sh
   sudo systemctl daemon-reload && sudo systemctl enable --now cloudfield-server
   sudo cfd-server edge status
   ```

   Check the edge URL, server ID, pinned edge key and `connected since`.
   On `never connected`, repeat the status command. For a persistent
   failure, read `sudo journalctl -u cloudfield-server` and
   [check the connection](edge.md#checking-the-connection).

3. **Keep the code and link private.** The first GitHub account to claim
   an empty server owns it and becomes its first member and super admin.
   `install` issues no code. Generate one on the server. This invalidates
   any earlier code.

   ```sh
   sudo cfd-server edge claim-code
   ```

   The single-use code lasts 30 minutes or five attempts. Repeat this
   step for a replacement.

4. On your computer, [install the client](client-install.md#the-install-script)
   ([Windows](client-install.md#windows-install-script)). Run `cfd login`, confirm the
   browser code and check the account and edge on the `Signed in` line.
   Replace `<code>` with the server's claim code in `cfd link --claim <code>`.
   Check that `Connected` shows your member and `super_admin`.
   [Invite everyone else](teams.md#join-the-server).

For the app, [sign in with GitHub and paste the claim link](quickstart.md#3-connect-to-the-server).

### Restore access to an existing server

As machine administrator, verify the data disk before restoring access.
Even `edge status` creates a missing host key. If the database or key is
missing, [recover it first](server-recovery.md#if-files-are-missing).

1. Compare `sudo systemctl cat cloudfield-server` with
   `sudo cfd-server config show`. Use the [unit's file](#server-options)
   throughout. Check `data-dir`, `edge-url` and sign-in settings.
   Check for `cloudfield.db` and `ssh/host_ed25519_key` in that data directory.
2. Run `sudo cfd-server edge status` with the unit’s `--config` and
   `--data-dir` overrides, if any. If the edge is off,
   [restore sign-in](#sign-in-errors). Check the server ID and owner.
3. Follow the matching row. Recheck the owner after linking.

| Server | Action |
| --- | --- |
| Claimed | As the listed owner, run `cfd login` then `cfd link <server-id>` on your computer. |
| Provisioned | Check the [owner statement and edge record](edge.md#a-server-a-program-made). Claim codes are disabled. |
| Unclaimed and empty | [Generate a code and claim](#start-and-claim-a-new-server). |
| Members but no owner | Follow the admin recovery steps below. |

#### Recover an existing admin

A recovery code binds the claiming GitHub account to an existing admin
or super admin and approves the device. It creates no member and changes
no role. Accounts bound to other members are refused.

1. Identify the approved admin in setup's list or `cfd member list` on a
   linked client.
2. Run `sudo cfd-server edge claim-code --admin <member-id>` on the server.
   Give the code only to that admin.
3. Have the admin run `cfd login` and `cfd link --claim <code>` on their
   computer. Check that `Connected` shows the original member and role.

#### Sign-in errors

Read `sudo journalctl -u cloudfield-server`. These messages leave the
service running.

- `server: edge-url is empty, so nobody new can join` means only existing
  tailnet logins and previously signed-in devices can connect directly.
  Device access expires within 24 hours of the last connection through
  the edge. `server: nobody can sign in` means tailnet sign-in is also
  off or tailscaled was unavailable at startup.
- `server: this server has no members yet, and with edge-url empty nobody can join it`
  means you must enable the edge before claiming.

To restore GitHub sign-in, review [what the edge sees](#start-and-claim-a-new-server)
and use your trusted edge URL. Check the owner again.

```sh
sudo cfd-server config set edge-url https://edge.cloudfield.ai &&
sudo systemctl restart cloudfield-server
sudo cfd-server edge status
```

For members without GitHub, startup logs each affected member ID.

| Log text | Who needs attention |
| --- | --- |
| `this member can no longer sign in` | A member without a working sign-in, including a member with no linked account. |
| `this member signs in by a tailnet login alone` | Verify the member’s identity before linking their GitHub account. |
| `this member was never admitted` | A pending member kept for its sessions, schedules, workspaces or grants. Linking admits the person. |

Verify the person and GitHub login first. A new link replaces that member's
open invitation. Run `sudo cfd-server member link <member-id> --github <login>`
and send the join link privately. Once the server publishes it to the edge,
the recipient opens it while signed in with that account. This binds its
numeric GitHub ID to the existing member. [Check or merge sign-ins](teams.md#link-or-merge-sign-ins).

### Configure the service interactively

As server administrator, use `setup` to choose settings in a terminal.
The installer's interactive `server` role runs it for you.
For automation, `install` takes [server options](#server-options) as flags.

**Save any custom unit or slice edits.** Both commands rewrite
`/etc/systemd/system/cloudfield-server.service` and
`/etc/systemd/system/cloudfield.slice`. Both keep an existing
`/etc/cloudfield/server.conf` unless you pass `--force`, which replaces it
with service defaults plus your answers or flags. Omitted settings
can be lost, so pass `--session-runtime` with `install --force`. Neither command starts Cloudfield
by default. `sudo cloudfield-server install --session-runtime vm --start`
installs missing prerequisites and starts Docker and Cloudfield. Add
`--data-storage auto` to offer storage setup in a terminal. Storage and
startup flags require the standard unit and configuration paths.
A custom data directory must already support XFS with reflink.

1. Run `sudo cloudfield-server setup`. Enter accepts the displayed default,
   usually the saved value. Setup proposes the configured edge or
   [Cloudfield's edge](#start-and-claim-a-new-server) automatically.
   It never asks for a runtime. After v0.16.0 a new server uses VMs.
2. Review the preview. Answer no to `Write it` to cancel. Ctrl-D before
   confirmation stops setup. At the final Sysbox question it can still
   write files. Decline Sysbox for VMs. Accepting can change Docker
   network defaults in `/etc/docker/daemon.json`.
3. Check `wrote` or `kept`, then `Done:` and `Next:`. With Docker responding,
   the edge enabled and no members, owner or provisioning file, setup
   prints a private claim code and link. After v0.16.0 setup also checks KVM,
   asks about storage and installs the VM files before it writes the server.
   On v0.16.0 and older, run these commands before first start to use VMs.

   ```sh
   sudo cloudfield-server vm install &&
   sudo cloudfield-server config set session-runtime vm
   ```

4. [Start the service](#start-and-claim-a-new-server) at step 2. Skip
   code generation if setup's code is valid. For a running service,
   apply changes with `sudo systemctl daemon-reload && sudo systemctl restart cloudfield-server`.

#### Setup questions in order

| Question | Default and effect |
| --- | --- |
| `Continue without Docker` | Asked only when Docker fails to answer. The default, no, stops with `nothing written; install or start Docker, then run setup again`. Yes skips Sysbox and code issuance. |
| `SSH listen address for Cloudfield, not the system sshd` | `:2222` for clients. |
| `Data directory` | `/var/lib/cloudfield` for [server data](server-recovery.md#what-lives-in-the-data-directory). |
| `Keep signing in members by their Tailscale login` | Saved `tailnet-sign-in`, otherwise yes. Asked with a local tailscaled socket and existing tailnet logins. No disables those logins. With no such logins setup proposes `false` silently. GitHub devices still connect directly over [Tailscale](networking.md#tailscale). |
| `Dashboard HTTPS port (0 = off)` | Only after yes. Saved port, otherwise 443 if available or 0 with the reason. The [dashboard](networking.md#the-dashboard) needs MagicDNS and HTTPS certificates. |
| `Write it` | Yes. Without `--force` the existing file wins. |
| `Let agents use Docker inside their sessions? This installs the Sysbox runtime (Ubuntu/Debian)` | Yes. Skipped for VMs, which have their own Docker, and if Docker already has Sysbox or does not answer. |

For containers, `install` tries Sysbox under the same conditions unless
you pass `--sysbox=false`. Failure is nonfatal. Check
`sudo cfd-server sysbox status` and retry with `sudo cfd-server sysbox install`.
With Docker unavailable, `install` can still write files. Wait for Docker
before starting the service.

#### Install errors

These `install` errors exit 1 before writing files.

- `install never writes a server nobody can join: --edge-url is empty`
  means a new config cannot use `--edge-url ""`. Omit the flag or name
  your edge. To disable it later, review the [access loss](#sign-in-errors),
  run `sudo cfd-server config set edge-url ""` and restart.
- `nobody could sign in to this server` means the kept file has no edge.
  `install` accepts that only with a local tailscaled socket and
  `tailnet-sign-in` on. [Enable the edge](#sign-in-errors) and retry.
- `exists and sets other values than you named` means a flag conflicts
  with the kept configuration. Apply the printed `config set` commands,
  including any `--config <file>`, then retry.

### Server options

Server administrators can change `/etc/cloudfield/server.conf` without
reinstalling. Each line sets `key = value`.
Explicit `serve` flags take precedence.

1. Compare `sudo cfd-server config path` with `ExecStart` in
   `sudo systemctl cat cloudfield-server`. Except for setup and install,
   commands prefer `/etc/cloudfield/server.conf` if present. For a different
   config path in the unit, specify `--config <file>`. With `config set`, put it before
   the key or after the value. Setup and install accept `--config` and
   `--unit` for output paths but keep the packaged `ExecStart`.
2. Read `sudo cfd-server config show` for values and sources and
   `cfd-server serve -h` for descriptions. Save the previous value.
   Run `sudo cfd-server config set <key> <value>` or
   `sudo cfd-server config edit` for several changes.
3. Recheck `config show`, then run `sudo systemctl restart cloudfield-server`
   and `sudo systemctl status cloudfield-server`. On failure, read
   `sudo journalctl -u cloudfield-server`, restore settings and restart.

#### Access and identity

| Option | Default | Effect |
| --- | --- | --- |
| `addr`, `data-dir` | `:2222`, `/var/lib/cloudfield` | SSH listener and server state. Changing the path does not move the data. |
| `edge-url` | Off. New installs use `https://edge.cloudfield.ai`. | GitHub sign-in and invitations. An invited account can use any device it signs in on. See [access policy](edge.md#access-policy) and [disabling the edge](#sign-in-errors). The server ignores `edge-access`. |
| `tailnet-sign-in` | On. Setup writes `false` without existing tailnet logins. | With tailscaled, [existing tailnet logins](networking.md#who-is-let-in) work over SSH and on the dashboard. Nobody new joins this way. Off, direct access requires a signed-in device. Unless overridden, `tailnet-require-key = true` means off. Cloudfield ignores `tailnet-require-key = false` and `tailnet-auto-join`. |
| `web-port` | `0` (off) | HTTPS dashboard on tailnet addresses. Requires `tailnet-sign-in` and tailscaled at startup. |
| `edge-reviewer` | Off | A connector authorized by the [reviewer account](edge.md#reviewer-account) acts as a viewer or collaborator. Only a super admin can bind it with `cfd member link --reviewer <login> <member-id>`. |
| `provisioning-file` | Unset | Signed first-owner statement for a [programmatically installed server](edge.md#a-server-a-program-made). Disables claim codes. |
| `operator-file` | Unset | Root-owned JSON for [operator controls](#operator-managed-servers). |
| `operator-membership` | Off | Allow [role lookups](#look-up-a-members-role) on `operator.sock`. Startup requires `operator-file` when enabled. |
| `operator-first-owner` | Off | [Record and confirm the first owner](#confirm-the-first-owner). Requires `operator-file` and `provisioning-file`. |
| `usage-metrics` | Off | Store individual awake transitions and disk readings. Return [team totals](#read-team-usage) locally. |

The unit runs as root. Docker socket access gives equivalent control.
For an unprivileged service, follow the unit comments, use only images
that run as root, allow access to the tailscaled socket for tailnet
sign-in and review `git-view` below.

For shared agent API keys, use the optional
`/etc/cloudfield/cloudfield-server.env`. Matching agents can receive
them in sessions. Keep [member logins](harnesses.md) in each member's
server home. Cloudfield stores added Claude Code and Codex logins under
`logins/` in the data directory.

#### Session resources and data

A session's sandbox holds its running processes and working files.
**Save work in git or outside the sandbox.** After 48 idle hours by
default, Cloudfield commits work to the session branch and releases the
sandbox. This removes ignored files, installed packages and processes.
The session stays open. A message, mail or **Resume** starts a new sandbox.

| Option | Default | Effect |
| --- | --- | --- |
| `session-runtime` | `vm` | [Session VMs](#hosts-for-vm-sessions), or `docker` for containers. A `server.conf` without this line is from an older server and means `docker`, as does an older server with no `server.conf`. |
| `container-runtime` | `auto` | Use `sysbox-runc` if registered with Docker, otherwise Docker's default. Set `runc` to opt out. |
| `vm-kernel` | `/usr/local/lib/cloudfield/vmlinux` | Guest kernel for session VMs. Supply the kernel yourself for a custom path. |
| `run-cpus`, `run-memory`, `run-pids` | `0` each | Each session or member environment gets ceilings of up to 8 host CPUs, 8 GiB and 4096 processes. Specify memory in bytes. No capacity is reserved. |
| `awake-settings` | Off | Super admins can limit [awake sessions](environments.md#awake-sessions) and reserve CPU per session. Clear saved settings before disabling. They still apply when the dashboard hides the controls and waiting list and the server refuses `server.awake_settings` and `server.awake`. |
| `resource-map` | Off | Show the CPU, memory and disk each session VM uses in [Insights → System](insights.md#system). When off, the dashboard hides the map and the server refuses `system.resource_map`. |
| `min-free-disk` | `0` (5%, bounded to 5–20 GiB) | Reserve in bytes. Server writes leave it free. VM homes stop growing and new sessions are refused at the reserve plus space to save memory. Optional writes need 4 GiB more. Negative disables these [disk checks](failure-handling.md#recover-from-disk-pressure). |
| `run-disk` | `0` (32 GiB) | [Sandbox limit](failure-handling.md#disk-limit-per-session) in bytes, excluding saved memory and Docker inside containers. At the limit VM writes fail with `No space left on device` until you delete files. The session continues. Guest root can bypass the limit. A large, growing overrun pauses the VM. Containers only get warnings. Negative disables enforcement but keeps measurements. |
| `run-sleep-after` | `30m` for containers, `5m` for VMs | [Idle sleep](failure-handling.md#idle-sleep) stops Enhanced containers with resumable conversations until next use and puts VMs to sleep. An explicit value sets both. `0` disables idle sleep. |
| `vm-unload-after` | `1h` | Pause sleeping VMs in RAM before saving to disk. Memory pressure can force an earlier save. `0` saves immediately. |
| `sleep-waiting-sessions` | Off | Let disconnected Enhanced VMs and those waiting for an answer [sleep](failure-handling.md#sessions-in-vms) after the idle interval. A request stays paused in memory until the answer wakes it. |
| `run-release-after` | `48h` | [Release unused sandboxes](failure-handling.md#idle-release). `0` disables this timer. Low disk can still release sleeping sandboxes. |
| `finished-release-after` | `6h` | [Release a sleeping sandbox](failure-handling.md#release-after-an-agent-finishes) after the latest of the agent's finished report, last use and last work. Cloudfield first verifies the saved work, which needs `session-runtime = vm`, `carry-git-work` and `durable-commits`. Without them `run-release-after` applies. `0` disables this timer. |
| `helper-release-after` | `15m` | Same for a subsession once its parent reads its report. Unread reports use `finished-release-after`. `0` disables this timer. |
| `finished-state-expire-after` | `2160h` (90 days) | [Remove an ended session's stored agent state](failure-handling.md#stored-agent-state-expires) this long after its last use. The session, its chat and its branch stay. `0` keeps the state until the session is deleted. |
| `carry-git-work` | Off | On removal, archive stashes, local tags, notes, other refs, linked worktree heads and unfinished merge or rebase commits privately. Restore them in the next sandbox instead of [keeping the checkout](failure-handling.md#a-kept-checkout). |
| `durable-commits` | Off | Sync database and event writes, terminal output and conversation records to disk before acknowledging or sending them. Writes can take longer. On storage failure, terminal output stops or the agent refuses prompts. Fix storage and restart the session. Oversized history items leave a warning. |
| `lifecycle-socket` | Unset | Local socket for readiness, activity and [server sleep](server-sleep.md) requests. Without a socket the server never stops itself for inactivity. |
| `controller-sleep-after` | `30m` | Idle time before the lifecycle socket allows shutdown. |

#### Session isolation and tools

| Option | Default | Effect |
| --- | --- | --- |
| `git-view` | On | Confine git operations on a checkout, its history and scratch directories to that checkout's [view](security.md#the-agent-container). Startup fails if git cannot run there. |
| `scoped-sessions` | Off | Each [scoped VM](scoped-sessions.md) gets a private home with only its agent's login, conversations, settings and program from the member home. It excludes the member's own GitHub login. On unload, stop the VM and keep disks without saving RAM. Requires `session-runtime = vm` and positive `vm-unload-after`. |
| `repository-token-broker` | Unset | `https://host[:port]` issuing a [GitHub token](scoped-sessions.md#github-access) for the workspace repository. Requires scoped sessions and all five files below. |
| `repository-token-ca` | Unset | PEM file of the only authorities trusted for the broker certificate. |
| `repository-token-cert`, `repository-token-key` | Unset | Server's client certificate and matching private key in PEM files. |
| `repository-token-team-certificate`, `repository-token-key-certificate` | Unset | Signed team and key certificates sent with every request. |
| `shared-helpers`, `helpers-per-vm` | Off, `4` | Let eligible subsessions share the parent VM, 1–64 per VM. A restart interrupts shared subsessions. |
| `standard-image`, `browser-image` | [Release images](environments.md#the-standard-image) | The standard environment and **Browser** tab use `ghcr.io/cloudfield-ai/cloudfield-standard:<release>` and `ghcr.io/cloudfield-ai/cloudfield-browser:<release>` as listed in the signed release manifest. Pinning a version or digest stops updates to that image. `CLOUDFIELD_BROWSER_IMAGE` applies unless the file or command line overrides it. |
| `agent-definitions`, `agent-update` | Unset, on | Admin-defined JSON agent specifications (`CLOUDFIELD_AGENT_DEFINITIONS`). Update shipped agents installed in the member home before launch. |
| `conflict-coordination` | On | Let overlapping sessions [exchange messages](coordination.md). |
| `session-sizes` | Off | Offer additional VM memory sizes as comma-separated names, for example `mem-16,mem-32` for 16 and 32 GiB. A change requires [restart consent](failure-handling.md#needs-you). A VM with a live subsession cannot restart at another size. |
| `limit-notices` | Off | Record memory kills and sustained CPU throttling. With coordination on, notify the agent once per limit in its inbox. Enable [`cloudfield-internal size`](coordination.md#limit-notices-and-the-sessions-size). |
| `stall-threshold`, `poll-interval` | `0` each (10m, 30s) | Check for no output or file changes and flag a possible stall. |
| `first-event-grace`, `stream-quiet-grace` | `0` each (3m, 5m) | Enhanced turns can wait this long for first output or for progress with no tool running, capped by the stall threshold. |

If the service cannot mount a git view, disabling confinement lets staging
git use objects outside the checkout. To accept that risk, run
`sudo cfd-server config set git-view false` and restart. Startup logs
`staging git is not confined` and `cfd-server status` reports it.
Only an explicit `install` flag or `config set` adds this key automatically.

#### Assistant permissions

All these options default to off.

| Option | What enabling it allows |
| --- | --- |
| `assistant-sandbox` | Run each member's [Assistant](assistant.md#with-assistant-sandbox-on) without shell or file tools. Network access is limited to its agent's own hosts. |
| `assistant-wake` | Review the member's sessions while they are away and prepare suggestions. Without sandboxing, startup fails with `assistant-wake needs assistant-sandbox`. |
| `assistant-access` | Enable [these reads](assistant.md#what-it-reads). Otherwise the tools omit them and the server refuses them. |
| `assistant-actions` | Offer [actions for approval](assistant.md#what-it-does-on-a-card), one per card. Without access, startup fails with `-assistant-actions needs -assistant-access: turn both on, or neither`. With memory, members can [edit memory files](assistant-memory.md#edit-your-memory-as-files). |
| `assistant-memory` | Keep [memory and rules](assistant-memory.md). Each start imports preferences as rules. Turning it off stops memory writes and restores the last preferences. Saved rules still apply. |
| `assistant-screens` | With memory on, [recommend answers, order questions and offer navigation buttons](assistant-memory.md#recommendations-orders-and-buttons). Otherwise only rule chips appear. |
| `assistant-carry-answers` | After member setup, answer routine questions for that member's sessions and allow or deny a tool request once. Requires Ask me first rule checks. |

Carried answers work only with memory on or evidence of prior use
(a saved rule, memory entry or conversation mark). Otherwise the startup
log and `server.info` field `carry_answers_note` explain why. While off,
each question goes to the person with the Assistant's suggestion.
Cloudfield hides setup questions, refuses reads and changes to levels
and workspace or server Pause, and ignores grants made by a level.

### Read team usage

As server administrator, get the team admin's agreement before collecting
usage. The socket returns only totals. Database and backup readers see
[individual records](privacy.md#optional-team-usage-records) with session and member
IDs, UTC timestamps, state changes and reasons. The server keeps them
[indefinitely](privacy.md#deleting-your-data), even after session or
member deletion. You cannot delete individual records.

1. Enable recording on the server.

   ```sh
   sudo cfd-server config set usage-metrics true &&
   sudo systemctl restart cloudfield-server
   ```

2. After session recovery the service opens `usage.sock` for its own user.
   Use your `data-dir` for all socket paths below.

   ```sh
   sudo curl --fail-with-body --unix-socket /var/lib/cloudfield/usage.sock http://localhost/v1/usage
   ```

   Check for `version` 1 and chronological `rows`. Each `period` is a UTC
   `day` or `week` from `start` (YYYY-MM-DD). Today's totals can change.

3. To stop recording, run `sudo cfd-server config set usage-metrics false`
   then `sudo systemctl restart cloudfield-server`. Open intervals end at
   the last saved observation. Records remain.

| Field | How to read it |
| --- | --- |
| `builders` | Lowest count of approved members who can launch in at least one workspace (a project on the server). Fewer than three now means only completed weeks starting Monday appear. A week that ever recorded fewer than three stays weekly. Until it ends, `rows` can be empty. |
| `peak_awake`, `awake_session_hours` | Peak simultaneous sessions and total time holding a place, including subsessions. The server saves open intervals every minute. Surviving sessions span a restart. Missing ones end at the last observation. |
| `controller_gb_days`, `session_gb_days` | Add for total disk use. Each daily billion bytes contributes one GB-day. The server counts files under `data-dir` once, assigns disks, checkouts, scratch files and Docker writable layers to sessions, counts shared bases once on the server and counts written blocks for sparse VM disks. |
| `disk_readings`, `partial_disk_readings` | Complete days and days cut short by depth or entry limits. Partial bytes count, so totals are lower bounds. Other failures retry after five minutes, doubling up to an hour. Missed days have no reading. |

### Operator-managed servers

If you run the machine for a team, use an operator file to enforce limits.
Leave `operator-file` unset for ordinary administration. It does not
assign ownership. To [confirm the first owner](#confirm-the-first-owner),
enable recording before the first edge connection.

**With `operator-owns` true**, even super admins cannot change session
limits, awake settings, machine assignments, server updates or release
channel, or install Sysbox through Cloudfield. Refusals say
`set by your operator`. The following example caps each new session at
two virtual CPUs and 8 GiB. It sets no combined CPU or memory cap.

1. For a new policy, save this as `operator.json`. Choose a permanent
   `team_id` of `t` followed by 12 lowercase letters or digits 2–7.
   Use the provisioned team ID if applicable.

   ```json
   {
     "seq": 1,
     "team_id": "tabcdefghijkl",
     "operator-owns": true,
     "compute": "active",
     "limits": {"vcpus": 2, "memory_bytes": 8589934592}
   }
   ```

2. Install the file on the server. Use a regular root-owned file up to
   64 KiB, writable only by root. The server rejects symlinks.
   These steps restart an existing server.

   ```sh
   sudo install -o root -m 600 operator.json /etc/cloudfield/operator.json &&
   sudo cfd-server config set operator-file /etc/cloudfield/operator.json &&
   sudo systemctl restart cloudfield-server
   ```

3. Check the service user's private socket. Replace `/var/lib/cloudfield`
   throughout if your `data-dir` differs.

   ```sh
   sudo curl --fail-with-body --unix-socket /var/lib/cloudfield/operator.sock http://localhost/v1/operator
   sha256sum operator.json
   ```

   Match `seq` and compare `digest` with the SHA-256 of the exact bytes.
   A zero `seq` means no local file was accepted. Check `signed_seq` if
   [signed team limits](edge.md#signed-team-limits) override `limits`.

#### Change limits or pause compute

To change team policy, edit the complete file and increase `seq`.
Omitted settings lose their overrides. Replace the file atomically.

```sh
sudo install -o root -m 600 operator.json /etc/cloudfield/operator.next &&
sudo mv /etc/cloudfield/operator.next /etc/cloudfield/operator.json
```

Repeat step 3 after 10 seconds. Unknown or duplicate keys, invalid values
and a changed team ID cause rejection. A missing or rejected file leaves
the last accepted copy (`operator.last.json` under `data-dir`) in force
across restarts. For `operator file refused` or `operator settings not in force`,
read `sudo journalctl -u cloudfield-server`, correct the error and recheck.

| Field | Effect |
| --- | --- |
| `limits` | Optional positive integers inside this required object. `vcpus` and `memory_bytes` cap each start. Smaller local requests still apply. CPUs cannot exceed the machine's or worker's count. `awake_sessions` caps simultaneous sessions even with `awake-settings` off. Excess starts [wait](environments.md#awake-sessions). `disk_bytes` is reported only. |
| `settings` for new sessions | `boot_vcpus` and `boot_memory_bytes` (at least 256 MiB) set VM defaults and cap requests. `vm_unload_seconds` overrides `vm-unload-after`. Zero saves immediately. Keep it positive for scoped sessions and controller-only servers. |
| `settings` for capacity | `waiting_per_member`, `wait_seconds`, `cpu_floor_millicores`, `host_reserve_millicores`, `session_slice_weight` (1–10000) and `spares` override their local awake settings. |
| `settings` for logins | For Claude Code and Codex, `"added_logins": "keys_only"` excludes added subscription logins. `"subscription_logins": {"codex": "off"}` excludes subscriptions for one agent (`claude` or `codex`). `"usage_reads": "off"` stops quota reads. |

To pause compute, set `"compute": "paused"` and a top-level
`"reason_code": "maintenance"`. This blocks starts and wakes, saves running
session VMs, retries failed saves and freezes containers. People can still
sign in and read history. To resume, publish `"compute": "active"` with a
higher sequence. VMs wake on use. Choose **Resume** for frozen containers.

With [scoped sessions](scoped-sessions.md#what-happens-to-a-sleeping-session),
Cloudfield saves no VM memory. It stops idle VMs with disks intact, pauses
working VMs and those awaiting answers in memory, and leaves held VMs alone.

#### Prepare for a reboot

As operator, block starts until restart and save session VMs before rebooting.
Scoped VMs follow the stop rules above. Preparation fails if a scoped VM
would lose work or a pending request, or a held scoped VM is still running.

```sh
sudo curl --fail-with-body -i --unix-socket /var/lib/cloudfield/operator.sock \
  -X POST http://localhost/v1/prepare-reboot
```

Reboot only after `204`. A failed save reopens admission. On `409`, fix the
reported problem and retry. Let named turns finish and answer pending
requests. A runtime that cannot save a required VM prevents preparation.

#### Hold one session

As operator, freeze one session without stopping the others. Holds survive
restarts. **Release holds before unsetting `operator-file`** or you lose
the socket while the holds remain. Restore the setting and restart to
regain access.

1. Set `run_id` to the session ID, for example `run_id=run-1a2b3c4d5e`.
   Members see the reason. Use one line of 1–200 bytes without secrets.
   Another hold replaces the source and reason, except that `detector`
   cannot replace `provider`.

   | Source | Who can end the hold |
   | --- | --- |
   | `provider` | Only the operator. Members see `Paused by the operator: <reason>. Only the operator can resume it.` |
   | `detector` | The operator, or an admin or super admin whose resume succeeds. A refused resume leaves the hold. Others see `Paused by the operator: <reason>. An admin can resume it.` |

2. Post the hold, then check the list for the ID, source and reason.

   ```sh
   sudo curl --fail-with-body -i --unix-socket /var/lib/cloudfield/operator.sock \
     -d '{"source":"provider","reason":"Held for review, ticket 1234"}' \
     "http://localhost/v1/sessions/${run_id:?}/hold"
   sudo curl --fail-with-body --unix-socket /var/lib/cloudfield/operator.sock \
     http://localhost/v1/sessions/holds
   ```

   `204` confirms the hold. A running sandbox freezes in memory as with
   [`cfd pause`](teams.md). Sessions that are asleep, ended or have no sandbox
   stay as they are. Even ended sessions show `Paused by the operator: <reason>`.
   Mail stays queued. Messages, watches, schedules and members cannot
   wake or reopen the session while held. Idle release and `cfd free`
   are blocked. Ending a held session with a stopped VM keeps the checkout
   without starting the VM to save it.

3. Release with a reason of 1–200 bytes. This resumes a sandbox frozen by
   the hold. A member's earlier pause remains. Sleeping sessions wake
   on use. Check for `204` and repeat the list request to verify removal.

   ```sh
   sudo curl --fail-with-body -i --unix-socket /var/lib/cloudfield/operator.sock \
     -d '{"reason":"Review closed, ticket 1234"}' \
     "http://localhost/v1/sessions/${run_id:?}/release"
   ```

The audit log records holds as `operator.hold` and releases, including
admin resumes, as `operator.release`, with session, source and reason.

- `503` on hold means wakes are blocked but freezing is unconfirmed.
  The session may be launching, waking or busy, or the runtime may not
  have answered. Repeat the same request. The server also retries during
  regular checks (every 30 seconds by default). After restart, requests
  wait for session recovery.
- `404` means unknown session. For `400` check the JSON. For `409` read
  the refusal in the body. If release succeeded but thaw failed, resume
  the session.

#### Pause without a hold

To let any member who can steer the session resume it, send only a
reason using the same `run_id`. This freezes the running sandbox and logs `operator.pause`.

```sh
sudo curl --fail-with-body -i --unix-socket /var/lib/cloudfield/operator.sock \
  -d '{"reason":"no one has used it for 12 hours"}' \
  "http://localhost/v1/sessions/${run_id:?}/pause-unattended"
```

Expect `204` and `Paused by the operator: <reason>. Resume the session to continue.`
Use `cfd resume <session>` to continue. A held, paused, sleeping
or starting session returns `409`, as does one without a sandbox.

#### Look up a member's role

Once the server accepts the operator file, a local program can check an
account's role. The server never logs or saves the account it was asked about.

1. Enable the lookup and restart.

   ```sh
   sudo cfd-server config set operator-membership true &&
   sudo systemctl restart cloudfield-server
   ```

2. Send exactly three strings in at most 4096 bytes. Use the operator's
   `team_id` for `team`. For `github`, use the positive decimal user ID
   without a sign or leading zero. Replace the example IDs.

   ```sh
   sudo curl --fail-with-body --unix-socket /var/lib/cloudfield/operator.sock \
     -d '{"team":"tabcdefghijkl","provider":"github","subject":"1234567"}' \
     http://localhost/v1/membership
   ```

3. Check the echoed strings. Only `200` with `"member":null` means no
   member has that account. Otherwise expect `viewer`, `collaborator`,
   `admin` or `super_admin` and a revision.

   ```json
   {"team":"tabcdefghijkl","provider":"github","subject":"1234567","member":{"role":"admin","revision":"0123456789abcdef0123456789abcdef"}}
   ```

Compare `revision` (1–128 visible ASCII characters) only for equality.
Reads, restarts and other members' changes preserve it. Role, approval,
merge and account binding changes replace it in the same transaction,
even if later reversed or the account is re-added with the same role.
Check database replacement or restore separately.

| Status | Meaning |
| --- | --- |
| `400` | Invalid request. Check fields, strings and size. |
| `404` | Lookup disabled. |
| `409` | Wrong team. |
| `503` | No accepted file, pending or merged member, unavailable store or uncertain role or revision. Treat this as no answer. |

#### Confirm the first owner

A [provisioning program](edge.md#a-server-a-program-made) can verify when
the server accepted its first owner. Enabling recording later cannot
recover an earlier claim.

With `operator-first-owner` and `operator-membership` enabled together,
[prepare the SSH host key](edge.md#a-server-a-program-made) before startup.
If the key is missing later, restore the original before retrying.

1. Set `operator-file` and `provisioning-file`. Before starting the server
   for its first edge connection, run
   `sudo cfd-server config set operator-first-owner true`.
   Complete provisioning and check `sudo cfd-server edge status`.
   The server records acceptance with the first member at or after
   `issued_at` and strictly before `not_after`, without the usual 30-second
   tolerance. Outside that window, [check clocks and retry](edge.md#a-server-a-program-made).
   Preserve the original provisioning file byte for byte.
2. Prepare one JSON object in `request.json` (4096 bytes maximum) with
   exactly seven strings. Use the [membership](#look-up-a-members-role)
   values for `team`, `provider` and `subject`. Copy `server_id` and
   `statement_id` from the owner statement. Encode the original file's
   SHA-256 digest as `provisioning_sha256` and 32 fresh random bytes as
   `nonce`, both in lowercase hex.

   ```sh
   sudo curl --fail-with-body -i --unix-socket /var/lib/cloudfield/operator.sock \
     --data-binary @request.json http://localhost/v1/first-owner/acceptance
   ```

3. Require `200`, all seven matching values and a fresh `observed_at`
   before trusting `claimed_at`. Both timestamps use UTC to the second.
   Reads after expiry can confirm an earlier claim. They cannot create
   or renew one. Verify installation and restore continuity separately.

For `400`, check the request. For `404`, check recording is enabled.
For `409`, verify the original file, team, completed enrollment and
owner. Changing the original super admin's role, approval, merge state
or account binding invalidates confirmation, even if reversed. So does
transferring ownership to another account. An explicit edge refusal
preserves confirmation. An unknown transfer outcome withholds it.

If your provisioning program also starts membership history, do this once
on the verified new database while the confirmed first owner is the only
member. Keep membership changes paused. On `operator.sock`, send
`POST /v1/membership/history/start` with only the same `team` field in a
JSON object. Keep the exact response. Send the same body to
`POST /v1/membership/position` and require an identical reply with
`Sequence` equal to 1. If the start reply is lost, read the position from
the same verified server process and require `Sequence` 1. Never repeat
the start or infer a new database from a failed read. Stop if you cannot
confirm the original database or position.

### Keep the server reachable under load

If you run a busy Linux server, give Cloudfield and SSH priority over
sessions. A systemd slice groups processes under one weight. Weights divide
contended resources. Sessions can still use every idle core.

**Keep memory limits off the session slice.** The host cannot swap VM
memory. `MemoryHigh` can stall a save and leave a VM paused when Cloudfield
tries to [free memory](failure-handling.md#recover-from-memory-pressure).

1. Check Docker's cgroup driver on the host with
   `sudo docker info --format '{{.CgroupDriver}}'`.

   With `systemd`, new containers share `cloudfield.slice` with session VMs.
   With `cgroupfs`, containers use `/cloudfield` outside systemd (default
   weight 100 on cgroup v2). Both override `cgroup-parent` in
   `/etc/docker/daemon.json`. After changing drivers, run
   `sudo systemctl restart cloudfield-server` to detect the change.

2. Check the service and slice in the journal.

   ```sh
   sudo journalctl -u "$(systemctl show cloudfield-server -p Id --value)"
   ```

   For the slice alone, refresh both files without restarting the server
   or sessions.
   Move local edits to drop-ins first. This keeps `/etc/cloudfield/server.conf`,
   skips Sysbox installation and can install missing VM prerequisites.

   ```sh
   sudo cfd-server install --sysbox=false && sudo systemctl daemon-reload
   ```

3. Give these services maximum CPU and disk weight, including work for
   containers. Changes apply immediately and persist in
   `/etc/systemd/system.control/<unit>.d/`.

   - Set `MemoryLow=1G` on both server and parent so Linux reclaims
     unprotected memory before the server's first 1 GiB. Keep higher
     settings. On cgroup v1 omit `MemoryLow` and the first command.
   - Use `sshd` for `ssh` on Fedora and Arch. Omit both `sysbox-*` units
     without Sysbox and `tailscaled` without Tailscale.

   ```sh
   sudo systemctl set-property system.slice MemoryLow=1G
   sudo systemctl set-property cloudfield-server CPUWeight=10000 IOWeight=10000 MemoryLow=1G
   for unit in docker containerd sysbox-fs sysbox-mgr ssh tailscaled; do
     sudo systemctl set-property "$unit" CPUWeight=10000 IOWeight=10000
   done
   ```

4. Check the server and the slice. The last command needs an active
   slice on cgroup v2.

   ```sh
   systemctl show system.slice -p MemoryLow
   systemctl show cloudfield-server -p CPUWeight -p IOWeight -p MemoryLow
   cat /proc/"$(systemctl show cloudfield-server -p MainPID --value)"/oom_score_adj
   systemctl status cloudfield.slice
   systemd-cgls --unit cloudfield.slice
   cat /sys/fs/cgroup/cloudfield.slice/cpu.weight
   ```

   - Expect both weights at `10000`. On cgroup v2 check both `MemoryLow`
     values for at least `1073741824` bytes.
   - Under systemd the server sets its out-of-memory score to `-500`
     (`OOMScoreAdjust=-500`). A lower score stays.
     If the journal says `could not set the server's OOM score`, check that
     the server runs as root. Linux may kill it under memory pressure.
   - An unused slice can be inactive with no `cpu.weight`. Expect `50`
     unless a drop-in or [Awake sessions](environments.md#awake-sessions)
     overrides it. For `100` without an override, check the slice file and
     rerun `sudo systemctl daemon-reload`.

5. List managed containers on the host with
   `sudo docker ps --filter label=cloudfield.managed=true --format '{{.Names}}'`.
   Replace `CONTAINER` with the name of a running session container.

   ```sh
   container='CONTAINER'
   sudo docker inspect --format '{{.HostConfig.CgroupParent}} {{.HostConfig.Runtime}}' "$container"
   cat /proc/"$(sudo docker inspect --format '{{.State.Pid}}' "$container")"/cgroup
   ```

   Check for the parent from step 1. With `container-runtime auto`,
   terminals and non-isolated sessions use `sysbox-runc` when usable.
   Otherwise expect Docker's default, usually `runc`.

   | Driver | Host path on cgroup v2 with the full container ID |
   | --- | --- |
   | `systemd` | `0::/cloudfield.slice/docker-<id>.scope` |
   | `cgroupfs` | `0::/cloudfield/<id>` |

   Sysbox can append `/init.scope`. Inside the container you may see only
   `0::/init.scope`. On cgroup v1 look for the path on each controller line.
   Containers created before the slice show an empty parent and keep Docker's
   configured parent (normally `system.slice` with systemd) until recreated.

**If new sessions fail** with `cgroup-parent for systemd cgroup should be a valid slice named as "xxx.slice"`,
check the driver again and run `sudo systemctl restart cloudfield-server`.

**Adjust priority** with `sudo systemctl edit cloudfield.slice` or, for
Docker, `sudo systemctl edit docker`. Put weights under `[Slice]` for slices
and `[Service]` for services. Saving reloads systemd.

**Restore systemd's defaults** by removing your slice weight overrides and
resetting `session_slice_weight` to `0` in Awake sessions if set. Then run
`sudo systemctl set-property cloudfield.slice CPUWeight=100 IOWeight=100`.

**Service names and weights**

- For `enable` and `journalctl -u`, use the unit name from
  `systemctl show cloudfield-server -p Id --value`.
- `CPUWeight=50` and `IOWeight=50` cover sessions, terminals, the Assistant,
  agent updates, browsers, dictation and cleanup containers. At weight 100
  each, `system.slice` (services, image builds and pulls) and `user.slice`
  (login shells) each get two fifths under contention. Sessions get one
  fifth, or one third against `system.slice` alone.
- systemd 232 and later recognize `CPUWeight`, `IOWeight` and `MemoryLow`.
  `Unknown key name` means systemd ignored a setting. `IOWeight` needs a
  scheduler that supports weights, such as `bfq`. Check
  `cat /sys/block/<disk>/queue/scheduler`. NVMe may show `none`.
