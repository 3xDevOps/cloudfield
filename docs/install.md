# Install, upgrade and remove Cloudfield

For your first session follow the [quickstart](quickstart.md). For a new
installation, check the [server prerequisites](#server-prerequisites), then
use the [Linux or macOS installer](#the-install-script) or
[Windows installer](#windows-install-script). Already installed Cloudfield?
Jump to [upgrading](#upgrading) or [uninstalling](#uninstalling).

Check `cloudfield version` on your computer and `cloudfield-server version`
on the server. The default version is updated regularly.
[Nightly builds](#release-channel) are for developers iterating quickly
on Cloudfield. Setup can differ on those builds.

## What gets installed where

Cloudfield has two parts. The server, `cloudfield-server`, runs on one Linux
machine: it keeps your repositories and runs each agent in its own
[virtual machine](#hosts-for-vm-sessions). A
client is any machine you work from: the `cloudfield` CLI, the desktop app and the
Android app all connect to that server.

| Component | Runs on | What it is | Install it with |
| --- | --- | --- | --- |
| `cloudfield-server` | Linux, x64; arm64 only without [VM sessions](#server-prerequisites) | The server. Needs KVM and Docker. | [Step 1 of the Quickstart](../user-docs/quickstart.md#1-start-cloudfield-on-the-server) |
| `cloudfield` | Linux, macOS and Windows, x64 and arm64 | The CLI. `cloudfield gui` also serves the dashboard on your machine. | [The install script](#the-install-script) or the [Windows install script](#windows-install-script) |
| Desktop app | Linux, macOS, Windows | A window around the dashboard. Needs the CLI. | [`cloudfield gui build`](#desktop-app) |
| Android app | Android | The dashboard on a phone. | [Download the APK for your release](#android-app) |

Some guides use `cfd`. Where `cfd` is not found or is another
program, type `cloudfield` or the name the installer printed
([Old names](#old-names)). On the server, where `cfd-server`
is not found or is another program, type `cloudfield-server`, the same
command.

Clients reach the server over SSH, port 2222 by default. People sign in with
GitHub through the edge, a relay at `https://edge.cloudfield.ai` that both
sides dial out to ([edge.md](edge.md)); a signed-in client goes through it
unless it reaches the server directly, such as over Tailscale.

```mermaid
flowchart LR
  laptop["Your machine<br/>CLI, desktop app"] -- "SSH, direct or over Tailscale" --> server["Linux server<br/>cloudfield-server"]
  phone["Phone<br/>Android app"] -- "HTTPS over Tailscale" --> server
  laptop & phone -- "GitHub sign-in" --> edge["Edge relay"]
  edge -- "relays SSH" --> server
  server -- "one virtual machine per session" --> vms["Session VMs"]
```

## Old names

| Old name | New name | Note |
| --- | --- | --- |
| `aether` | `cloudfield` | The CLI. `cloudfield` is a symlink to `aether` in the same directory; the file keeps the old name. |
| `aether` | `cfd` | The CLI's short name, linked like `cloudfield`. On macOS only a release that knows `cfd` makes it, when it starts: an install of an older release gets `cfd` at its first update, and until then you type `cloudfield`. A `cfd` that is not Cloudfield's, such as another program of that name, is left as it is, and the Linux installer says so. Help, usage, `version`, the error prefix, and the CLI's errors and next steps say `cfd` only where the `cfd` that PATH finds is this link; otherwise they say `cloudfield` by the same check, else `aether`. A command they hand to someone else, such as an admin, the human at another terminal or your other sign-in, says `cloudfield`; on Windows a next step whose argument can be an `aether://` link, or that repeats a launch with your task in it, says `aether`, but help examples such as `cfd link --claim <claim-link>` do not, so there type `aether` for a link as the `cfd.cmd` row says; text the server sends stays as the server wrote it. |
| `aether-server` | `cloudfield-server` | The server, linked the same way. |
| `aether-server` | `cfd-server` | The server's short name, linked like `cfd` on Linux. A `cfd-server` that is not Cloudfield's is left as it is, and the installer says so. Help, usage, `version`, the error prefix and the server's own output say `cfd-server` only where the `cfd-server` that PATH finds is this link, else `cloudfield-server`; under `cfd-server`, help adds that `cloudfield-server` and `aether-server` still work. A release that does not know `cfd-server`, such as v0.10.0, says `cloudfield-server` in its usage and `aether-server` in its `version` line, error prefix, `update` progress and some hints. |
| `aether.exe` | `cloudfield.cmd` | Windows. `cloudfield.cmd` runs `aether.exe` with the same arguments. PowerShell passes an argument without spaces to a `.cmd` unquoted, so `cmd.exe` splits `'aether://…&…'` at the `&` and expands `%NAME%`: type `aether` for links and arguments with `&`, `%` or `^`. |
| `aether.exe` | `cfd.cmd` | Windows, the same text as `cloudfield.cmd`, with the same limit. |
| `aether-server.service` | `cloudfield-server.service` | A symlink to the unit in `/etc/systemd/system`. `systemctl restart` and `status` take either name once systemd has reloaded. `systemctl enable` refuses an alias and `journalctl -u` reads the real unit, so those take `aether-server`. |
| `aether-internal` | `cloudfield-internal` | Inside a session. Containers and micro VMs created before the rename have only `/usr/local/bin/aether-internal`, and are told the old name. |
| `AETHER_<NAME>` | `CLOUDFIELD_<NAME>` | A variable you set in a shell or a client. A program reads `CLOUDFIELD_<NAME>` when it is not empty, else `AETHER_<NAME>`. The server reads `CLOUDFIELD_BROWSER_IMAGE`, `CLOUDFIELD_AGENT_DEFINITIONS` and `CLOUDFIELD_NO_UPDATE_CHECK` from `/etc/aether/aether-server.env` the same way. Other variables in that file and the edge's env files keep the old names. Inside a session Cloudfield sets both names with the same value, such as `CLOUDFIELD_RUN_ID` and `AETHER_RUN_ID`; `CLOUDFIELD_ROLE_CARD` is empty in the container's own environment. An older server leaves the `CLOUDFIELD_` name empty, so a script that must also work in a session an older server started reads the `AETHER_` name. |

The old names keep working, with no end date.

The CLI makes its `cloudfield` and `cfd` links each time it starts, when a
link is missing: an install that an older release updated has only `aether`.
It never replaces a file that is already at either name. Where it may not
write the directory it prints the command once, when its error output is a
terminal:

```
warning: symlink aether /usr/local/bin/cloudfield: permission denied
symlink aether /usr/local/bin/cfd: permission denied
run: sudo ln -s aether /usr/local/bin/cloudfield && sudo ln -s aether /usr/local/bin/cfd
```

## Server prerequisites

Each session runs in its own virtual machine
([Hosts for VM sessions](#hosts-for-vm-sessions)). The server needs:

- An x86-64 Linux machine with systemd running and root access for setup.
  A headless server is fine. Windows and macOS run only clients.
- `/dev/kvm`: bare metal, or a cloud VM with nested virtualization.
- Linux 6.8 or newer. `uname -r` prints the version; Ubuntu 24.04 ships 6.8.
- The data directory, `/var/lib/aether`, on XFS. On Ubuntu 24.04,
  [the installer prepares storage](#make-the-data-disk) and installs
  the following packages if missing.
- Docker Engine, running
  ([install Docker Engine](https://docs.docker.com/engine/install/)). The
  `aether-server` unit requires `docker.service`, so the snap package does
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
  reserve plus 1 GiB stays available. A waiting spare uses no CPU. On one
  server, 9 waiting spares whose agent omp had started held 1.4 to 1.6 GiB
  each (`memory.current` of the VM's cgroup). A started session VM with no agent held 139 to 140 MiB in the VM
  tests.
- `/proc` mounted, as systemd mounts it. The server opens directories in
  checkouts and homes through `/proc/self/fd`; without it those opens fail
  with `rootfs: retain directory "<name>": ...`.
- Optional: Tailscale. Without it the server needs only outbound HTTPS to the
  edge ([networking.md](networking.md)).
- Optional: dictation, which transcribes speech on the server,
  needs 690 MB of disk plus a 100 MB image, and 2 GiB of available
  memory while it runs; install it with `sudo cfd-server dictation install`
  ([dictation.md](dictation.md)).

A server whose `session-runtime` is still `docker`, the option's default,
runs every session and member environment in a Docker container. It may be
amd64 or arm64, and needs 6 GiB of free disk but neither `/dev/kvm` nor XFS.
For such a server:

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
`uname -r` prints the version. Ubuntu 24.04 ships 6.8; the 6.1 Debian 12
ships is too old.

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

On a cloud VM, a session that has just woken from sleep runs slower until
it has used its memory again: the guest reads each page from its saved
memory file on first use
([failure-handling.md](failure-handling.md#sessions-in-vms)). Measured on
an Azure VM with an AMD EPYC 9V45, where KVM is nested under Microsoft's
hypervisor, with a session VM of the default 8 vCPUs and 8 GiB
(`TestKVMSleepWakeChain`):

| | Time |
| --- | --- |
| First write to 341 MiB after a wake | 3.3 to 5.9 s, with the memory file in the host's page cache or out of it |
| The same write again | 0.09 to 0.14 s |
| Wake, memory file in the host's page cache | 0.4 s |
| Wake, memory file out of the page cache | 2.5 to 3.4 s |
| Wake, three such VMs sleeping and waking at once | 1.5 to 17.4 s, half under 4.0 s and nine in ten under 9.3 s |

The data directory was XFS on a loop device over a disk that read 200 MB/s
in sequence and 5500 single 4 KiB blocks a second. On a GitHub-hosted
runner the first write took 5.5 to 10.8 seconds.

The VM installer uses XFS made with `reflink=1`,
the `mkfs.xfs` default. Session VMs run on no other filesystem. A VM that
wakes from sleep maps its memory from the file its last save wrote, and the
next save starts from a clone of that file and writes only the pages that
changed; a filesystem that
cannot clone would have every sleep write all of the VM's memory. The
server also copies VM disks with `cp --reflink=auto --sparse=always`, so
Save environment, a stopped session's caches becoming the member's newest,
and a VM copying its own cache disk
([environments.md](environments.md#sessions-in-virtual-machines)) share
blocks with the disk they are made from and take new space only for what
the session wrote. The server still books each of those copies at the full
size of what it copies before it starts, and skips or refuses a copy it has
no room for
([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)),
so it can refuse one that would have fit. VM disks, checkouts and the image
store must share one filesystem, because they hard-link each other. To
check a data directory:

```sh
findmnt -no FSTYPE,TARGET -T /var/lib/aether      # must print xfs
xfs_info <mount point> | grep -o 'reflink=[01]'   # must print reflink=1
```

### Make the data disk

On a new Ubuntu Server 24.04 host with KVM, run this in a terminal.
The downloaded server release must support `--vm-server` storage setup.
If the script reports an incompatible release, wait for a release with
the storage installer. The script leaves the installed binary in place.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --vm-server
```

The installer checks KVM and asks about storage before installing
anything. Wait for each question before typing your answer. Press
Enter or type `no` at either storage question to stop.
The installer leaves your disk, files and installed programs alone.

- **Already on XFS with reflink** — no storage question.
- **Empty spare disk** — check the name and size in
  `Format /dev/sdb (128 GiB) for Cloudfield? [y/N]` (example).
  Type `yes` only for a persistent disk set aside for this server.
  The installer reads the entire disk before asking and checks it
  again before formatting. This can take minutes. It skips disks with
  partitions, signatures or any nonzero data. To leave the disk alone,
  stop and rerun the command with `--data-storage file`.
- **One disk** — check the size in
  `Reserve 100 GiB in /var/lib/aether.xfs for Cloudfield? [y/N]`
  (example). Type `yes` to reserve the space. A separate disk is better
  for a real server. A file is fine for trying Cloudfield out. The file
  takes up to 100 GiB of free space on `/var/lib`, allowing 30 GiB for
  Docker and the system. It needs at least 16 GiB. To choose a size,
  append `--data-storage file --data-file-size-gib 64` for 64 GiB.

Confirm any missing packages, including Docker Engine (`docker.io`),
Git and `openssh-client`. The installer starts Docker, prepares
`/var/lib/aether` before the server writes its host key, installs the VM
tools and starts `aether-server`.

Look for `Done: the server is running.` Check the filesystem with
`findmnt -no FSTYPE,TARGET -T /var/lib/aether`. It should show `xfs`.
For a new disk or file, `aether-data.service` mounts the same filesystem
by UUID before the server starts. The file uses a loop device with
direct I/O and discard disabled to keep its space reserved.

Without a terminal, use root or passwordless sudo and append one of these
options to `--vm-server`. This authorizes the chosen operation and any
missing packages without prompting. With a terminal, the installer still
asks before formatting a disk or creating a file, even with these flags.

| Option | On a new server |
| --- | --- |
| `--data-storage existing` | Require XFS with reflink. |
| `--data-storage file --data-file-size-gib 64` | Reserve a 64 GiB file. The size is required without a terminal. |
| `--data-storage /dev/DISK` | **Authorize formatting that disk.** Replace `/dev/DISK` with the whole device name from `lsblk`. It checks every block once before formatting. |

A rerun reuses working storage. It never resizes a file or formats an
existing install. If the server is running, it keeps running the previous
binary. Run `sudo systemctl restart aether-server` when ready to switch.

If mounting fails, run `sudo journalctl -u aether-data`
and check the disk is attached or the file still exists. Restore the
original storage and rerun the command. If the directory already holds
data on another filesystem, [move it](#moving-the-data-directory-to-xfs).
Do not mount a new disk over an existing host key or database.

If the first format was interrupted, the mount entry can name a filesystem
that was never created. Check the disk with `lsblk -f` and compare its UUID
with the first line of `/etc/systemd/system/aether-data.service`. Reconnect
any missing disk first. **Only for a new disk that never finished formatting**,
run `sudo /usr/local/bin/aether-server remove-data-mount` to clear the entry.
This leaves the disk untouched. Rerun the installer with a blank disk or
choose a file. It will refuse a disk containing even a partial filesystem.

### Check and prepare the host

The server checks the filesystem itself: it clones a file in
`<data dir>/vm`, or in the nearest directory above it that exists, and
reads the filesystem's type. ext4 fails the clone with the kernel's error,
and Btrfs, which can clone, is refused by name:

```
session VMs need the data directory on XFS with reflink: clone a file in /var/lib/aether/vm: operation not supported; move the data directory to XFS made with reflink=1 (docs/install.md#moving-the-data-directory-to-xfs)
session VMs need the data directory on XFS with reflink: /var/lib/aether/vm is on btrfs, which is not supported; move the data directory to XFS made with reflink=1 (docs/install.md#moving-the-data-directory-to-xfs)
```

Without storage flags, `install --session-runtime vm` and `vm install`
check the filesystem and
stop with the error before writing anything. The server checks again
at every start under systemd and before each new VM. An update whose first start
fails it rolls back to the release it replaced, and the update fails with
that error ([Update the server](#update-the-server)). On any other start
the server logs the error and keeps serving: the VMs it has keep running,
sleeping and waking, and every new VM fails with the error while the check
does: a session, an environment terminal, the assistant and an agent
update alike. Any error of the check refuses the VM, a full data disk
included (`no space left on device`), and the next VM starts once the
check passes again.

A server set to apply releases by itself, which is off by default
([Automatic updates](#automatic-updates)), declines the build that rolled
back and tries the next one: on a nightly channel each newer build its
check finds restarts the server, fails its first start and rolls back
again. Turn that off with
`cfd server update --auto off` until the data directory has moved.
[Moving the data directory to XFS](#moving-the-data-directory-to-xfs)
describes the move for a server installed on another filesystem.

With storage already prepared, install the server without starting it.

```sh
sudo cfd-server install --session-runtime vm   # a new server
```

On a server already installed or set up:

```sh
sudo cfd-server vm install &&
sudo cfd-server config set session-runtime vm &&
sudo systemctl restart cloudfield-server
```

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
after checking its SHA-256, the oh-my-pi release whose auth broker holds
session VMs' omp logins at `/usr/local/libexec/aether/omp` after checking
its SHA-256
([harnesses.md](harnesses.md#oh-my-pi-in-session-vms)), and the
release's guest kernel `aether-vmlinux-x86_64` at
`/usr/local/lib/aether/vmlinux` after checking it against the signed release
manifest, noting the release in `vmlinux.release` beside it. Nothing is
replaced until every download has checked out. A `vm-kernel` set to another
path, or a development build, keeps the kernel already there. With
`session-runtime vm` the server manages `/usr/local/bin/cloud-hypervisor` and
`/usr/local/libexec/aether/omp`: replace either, and the next start puts the
pinned one back, the omp in the background after the server is up. The server
also adds the system user `aether-omp` that omp's auth brokers run as.
`install` leaves
Sysbox out: sessions and environment terminals run their own Docker daemon in
their VM.

For source and licenses, use **Source code** on the same release as the
installed version. On releases with `cloudfield-notices.txt` and
`aether-vmlinux-x86_64-source.tar`, both files are covered by the signed
manifest. The latter includes the Linux guest kernel source, GPL v2 and
syscall exception, effective configuration and rebuild instructions. Check
its SHA-256 against the verified manifest before extracting it. For a
modified kernel, use a separate `--vm-kernel` path.

On a host with needrestart (`/etc/needrestart` exists),
both commands, and every server start under its systemd unit, write
`/etc/needrestart/conf.d/cloudfield.conf`. Without it, the first package
upgrade after a server update, unattended ones included, restarts every
`aether-vm-*` unit, because the update replaced the binary each VM's monitor
runs, and a restarted VM loses its session. A server from before this file
existed gets it on its next update; until then, write it by hand:

```sh
echo '$nrconf{override_rc}{qr(^aether-vm-)} = 0;' | sudo tee /etc/needrestart/conf.d/cloudfield.conf
```

On AWS:

- Use an Intel instance from the M7i, C7i, R7i, M8i, C8i or R8i families,
  which support nested virtualization, or any `.metal` instance
  ([EC2 nested virtualization](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/amazon-ec2-nested-virtualization.html)).
  The M8id, C8id and R8id variants add local NVMe, where a sleeping session's
  saved memory wakes fastest.
- Turn nested virtualization on at launch with
  `--cpu-options NestedVirtualization=enabled`, or on a stopped instance with
  `aws ec2 modify-instance-cpu-options --nested-virtualization enabled`.
- Keep the instance metadata hop limit at 1
  (`--metadata-options HttpTokens=required,HttpPutResponseHopLimit=1`), so the
  instance's credentials never answer a VM, whose traffic takes one more hop.
- Format the local NVMe as XFS and mount the data directory on it before
  installing (`lsblk` names the device, `Amazon EC2 NVMe Instance Storage`):

  ```sh
  sudo mkfs.xfs /dev/nvme1n1
  sudo mkdir -p /var/lib/aether
  sudo mount /dev/nvme1n1 /var/lib/aether
  ```

  Give it no `/etc/fstab` line, unlike [the data disk](#make-the-data-disk)
  above: a stopped instance comes back with an empty disk, and the boot
  would wait for one that is gone. After a reboot, which keeps the data,
  mount it again and restart the server.
  Instance storage is lost when the instance stops or fails, so keep the
  [backups](#what-lives-in-the-data-directory) current, or keep the data
  directory on EBS and accept slower wakes.

[Nitro Sandboxes](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/amazon-ec2-nitro-sandboxes.html)
do not fit: they cannot snapshot, pause or resume, which saving an idle
session needs, and a sandbox's memory is fixed for its lifetime, so every
session would hold the memory of its busiest moment.

### Moving the data directory to XFS

A server with `session-runtime vm` whose data directory is on ext4, Btrfs
or XFS without reflink must move it before it updates from v0.10.0 or older:
newer releases need XFS with reflink, and on
such a host the update rolls back. The move stops the server. A session VM
that is asleep comes through it; one that still runs is stopped as on a
host reboot: its session ends as `interrupted` with its work committed and
its branch published, and **Resume** reopens it in a new sandbox on that
branch ([failure-handling.md](failure-handling.md#what-happens-when)).

1. Wait until the sessions are idle and asleep. No command saves every VM
   at once; `systemctl list-units 'aether-vm-*'` lists the VMs that still
   run.
2. Stop the server and what still runs:

   ```sh
   sudo systemctl stop cloudfield-server
   sudo systemctl stop 'aether-vm-*'
   ```

3. Mount the new filesystem beside the old one. Install the tools with
   `sudo apt-get install -y xfsprogs rsync`. Choose **one** of these paths.

   **Separate disk.** Check `lsblk -f` first. Replace `/dev/<device>` with
   the blank disk you set aside. **Formatting erases the disk.**

   ```sh
   sudo mkdir -m 700 /mnt/cloudfield-xfs &&
   sudo mkfs.xfs -m reflink=1 /dev/<device> &&
   sudo mount /dev/<device> /mnt/cloudfield-xfs
   ```

   **One disk.** Check `df -h /var/lib` and `sudo du -sh /var/lib/aether`.
   Replace `100G` with enough space for the copy and future sessions,
   leaving at least 30 GiB free. Save the private file path printed below.

   ```sh
   sudo mkdir -m 700 /mnt/cloudfield-xfs &&
   image=$(sudo mktemp /var/lib/aether.xfs.XXXXXXXX) &&
   echo "$image" &&
   sudo fallocate -l 100G "$image" &&
   sudo mkfs.xfs -K -s size=4096 -m reflink=1 "$image" &&
   sudo mount -o loop "$image" /mnt/cloudfield-xfs
   ```

   Stop if any command fails. Confirm `findmnt -M /mnt/cloudfield-xfs`
   shows the new XFS filesystem before copying.

4. Copy the whole data directory in one pass. `-H` keeps the hard links
   between VM disks, checkouts and the image store, `-S` the holes in disks
   and saved memory, `-A` and `-X` ACLs and extended attributes, SELinux
   labels among them, and `-a` owners, modes and modification times: a
   wake that was under way when the server stopped restores its saved
   memory again only while the VM's disks have the modification times its
   record holds.

   ```sh
   sudo rsync -aHAXS /var/lib/aether/ /mnt/cloudfield-xfs/
   ```

5. Mount the new filesystem at the same absolute path, with the old copy
   out of the way. The path must not change: every saved VM's
   `config.json` names its disks, its kernel and its sockets by absolute
   path. `findmnt -no SOURCE /var/lib/aether` prints a device when the
   data directory is a mount of its own, and nothing when it is a
   directory of a larger filesystem.

   For a file, replace the last command in either block below with
   `sudo mount -o loop "$image" /var/lib/aether` in the same shell.

   A directory of a larger filesystem:

   ```sh
   sudo umount /mnt/cloudfield-xfs
   sudo mv /var/lib/aether /var/lib/aether.old
   sudo mkdir /var/lib/aether
   sudo mount /dev/<device> /var/lib/aether
   ```

   A mount of its own, which `mv` refuses with `Device or resource busy`:
   unmount the old filesystem and leave it on its device as the old copy.

   ```sh
   sudo umount /mnt/cloudfield-xfs
   sudo umount /var/lib/aether
   sudo mount /dev/<device> /var/lib/aether
   ```

   Put **one** of these lines in `/etc/fstab`, replacing any old entry for
   this directory. Substitute the UUID from `lsblk -f` or the exact file
   path printed in step 3. Run `sudo systemctl daemon-reload`.

   ```fstab
   UUID=<uuid> /var/lib/aether xfs defaults 0 0
   <file-path> /var/lib/aether xfs loop 0 0
   ```
6. Check it, and start the server:

   ```sh
   findmnt -no FSTYPE,TARGET -T /var/lib/aether        # xfs /var/lib/aether
   xfs_info /var/lib/aether | grep -o 'reflink=[01]'   # reflink=1
   sudo cfd-server vm install
   sudo systemctl start cloudfield-server
   ```

7. Wake a session that slept through the move. Once it answers, remove
   `/var/lib/aether.old`, or reuse the old filesystem's device.
8. Take the release. A server that applied it by itself and rolled back on
   the old filesystem has declined that build and waits for a newer one
   ([Automatic updates](#automatic-updates)):

   ```sh
   sudo cfd-server update
   ```

   Set automatic updates back if you turned them off for the move, for
   example `cfd server update --auto idle`.

## More machines

A server can run sessions on [more machines](machines.md). Each installs the
same `cloudfield-server` binary and joins with a code. It runs
`aether-host.service`, not `aether-server.service`, and needs neither Docker
nor a database.

## The install script

For a new Linux VM server, use [`--vm-server`](#make-the-data-disk).
For the interactive role menu on Linux or macOS, check that you have `curl` and either `sha256sum` or
`shasum`. Run the installer in a terminal.

```sh
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh
```

The script asks `What is this machine?` before it downloads the binaries for
your role, OS and CPU. It checks each download before replacing anything.

| Answer | Installs | Into | Then runs |
| --- | --- | --- | --- |
| `server` | `cloudfield-server` and `cloudfield` | `/usr/local/bin`, using `sudo`; `~/.local/bin` on a machine without `sudo` | `sudo cloudfield-server setup` ([First boot](#first-boot)) |
| `client` | `cloudfield` | `~/.local/bin` | `cloudfield gui build` ([Desktop app](#desktop-app)) |
| `none` | The same as `server` | `/usr/local/bin` | Nothing |

macOS gets only `cloudfield`. Enter takes `server` on Linux without a desktop
session (no `DISPLAY` or `WAYLAND_DISPLAY`), and `client` on a Linux desktop
and on macOS; with no terminal, as in CI, the script acts like `--role none`. A
client goes in `~/.local/bin` so the dashboard's **Update now** can replace it.
If the directory is not on your `PATH`, the script prints the line to add (it
never edits a profile), and it prints the `sudo rm -f` for an older `aether`
in `/usr/local/bin` that would run first.

It ends on one `Done:` line, at most three numbered steps and the quickstart
link. On a client:

```
Done: Cloudfield <tag> is installed.
Open Cloudfield from your applications to connect your server, or connect here:
  1. cfd login                          # sign in with GitHub
  2. cfd link --claim <code>            # your server, with the code its setup printed
     cfd servers                        # or join a server you were invited to
Guide: https://github.com/3xDevOps/cloudfield/blob/main/user-docs/quickstart.md
```

In a terminal the commands are orange and `Done:` is green; `NO_COLOR=1` or
`TERM=dumb` turns color off. When setup ran and wrote the server's files,
setup's own steps end the run, followed only by the quickstart link.

Beside `aether` and `aether-server` the script adds `cloudfield` and
`cloudfield-server`, relative symlinks to them; the files keep the `aether`
names. On Linux it adds `cfd` and `cfd-server` the same way. On macOS it makes no `cfd` and
prints `cloudfield`: a release that knows `cfd` makes the link when it
starts, and an older release, which started as `cfd` would save that path
into a launchd unit and git's `core.sshCommand`, makes none. A name that
already holds anything is left as it is. Where `aether` is a symlink to a
`cloudfield` file in the same directory, the script replaces `cloudfield`
and keeps `aether` the link, so a reinstall, upgrade or downgrade moves
`aether`, `cloudfield` and `cfd` to the release it installs; an older
script, or `install -m 0755 ... aether` by hand, writes a file at `aether`
and leaves `cloudfield` on the release before. If the filesystem refuses the
link, the script prints the `ln` error and the install still succeeds.
The closing steps name a command on this machine by its new name only where
that name, link or file, runs the CLI just installed and `PATH` finds it there.

- `--role server` with no terminal installs the binaries, then exits 1 and
  prints the command to run next: `sudo cloudfield-server install
  --session-runtime vm`, or `sudo cloudfield-server update --version <tag>`
  where the server's unit already exists.
- When `sudo` fails, for example because it needs a password and there is no
  terminal, the script exits 1. If it was installing `cloudfield` alone, as on
  macOS or with `--client`, it names the install that needs no `sudo`:

  ```sh
  curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --client --role none --bin-dir "$HOME/.local/bin"
  ```

  Otherwise it says that installing the server needs root, passwordless
  `sudo`, or a terminal where `sudo` can ask for the password, and to rerun
  as root or over `ssh -t`, such as `ssh -t <user>@<host> '<install command>'`.

- When setup does not run on a host whose server unit already exists,
  step 1 is `sudo cfd-server update --version <tag>`, which restarts the
  running server onto the new binary.
- When the desktop build fails, the script still exits 0 and its last line says
  the CLI is installed and the app is not, with the exit status of
  `cfd gui build`.
- When the desktop build succeeds, the script opens Cloudfield through the
  launcher the build installed: `gio launch`, or `gtk-launch` without `gio`, on
  the `.desktop` entry on Linux, and `open` on the `.app` on macOS. The steps
  then start with `Cloudfield is open`. It does this only when you run it from
  a terminal, as yourself rather than as root or through `sudo`, `doas` or
  `pkexec`, in a desktop session (`DISPLAY` or `WAYLAND_DISPLAY` set on Linux,
  which over SSH means X forwarding; a login window session on macOS, never
  SSH), with `CI` empty or unset.
  Otherwise they say to open Cloudfield from your applications. If the
  launcher fails, or the temp directory cannot hold the FIFO the build's output
  is read through, the last line shows that error and the script still exits 0.

| Flag | Variable | Effect |
| --- | --- | --- |
| `--version <tag>` | `CLOUDFIELD_VERSION` | Install exactly this release, or stop. |
| `--bin-dir <dir>` | `CLOUDFIELD_BIN_DIR` | Install into this directory, whatever the role. |
| `--client` or `--server` | `CLOUDFIELD_COMPONENTS=client` or `server` | Install only `cloudfield`, or only `cloudfield-server`, and answer to match. |
| `--vm-server` | | Install and start a Linux VM server in `/usr/local/bin`. Use it alone or with [storage options](#make-the-data-disk) and `--version`. |
| `--role <role>` | `CLOUDFIELD_ROLE` | Answer the question in advance: `server`, `client` or `none`. |
| | `CLOUDFIELD_REPO`, `CLOUDFIELD_BASE_URL` | Download from a fork, or release assets from an HTTPS mirror. |

Flags passed through a pipe need `sh -s --`, as in
`curl -fsSL <install.sh URL> | sh -s -- --client --bin-dir ~/bin`.

Without `--version`, the script installs the newest release that has
published `checksums.txt`, the signed manifest (`aether-release.json` and
`aether-release.json.sig`) and every binary you need. While the latest one is
still uploading or has failed, it takes the one before and says why.
`--version <tag>` installs exactly that tag, prereleases included, or stops.
With OpenSSL 3 on `PATH` the script verifies the signature; without it (macOS
ships LibreSSL) it warns and checks SHA-256 and size only. Beta and stable
releases are signed with the release key, nightlies with the nightly key
([Verify a release by hand](#verify-a-release-by-hand) shows both). The script
trusts the nightly key only for the `-nightly.N` tag you name with
`--version` or `CLOUDFIELD_VERSION`, and only when the signed manifest's
`channel` is `nightly`. With OpenSSL 3, then, a nightly can be a first install
only by naming its tag; without it, no signature is checked and the script
installs whichever release it resolved. The server it installs then follows the channel any new server chooses;
to keep taking nightlies, switch it to `nightly` ([Release
channel](#release-channel)). Any failure stops
the install before an installed binary is replaced, so rerunning is safe.

## Windows install script

In PowerShell, run the installer:

```powershell
powershell -ExecutionPolicy ByPass -c "irm https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.ps1 | iex"
```

`irm` downloads the script and `iex` runs it, in a PowerShell process of its
own. To read the script first or pass it parameters, save it and run the file:

```powershell
Invoke-WebRequest -UseBasicParsing -Uri https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.ps1 -OutFile "$env:TEMP\cloudfield-install.ps1"
powershell -NoProfile -ExecutionPolicy Bypass -File "$env:TEMP\cloudfield-install.ps1"
```

Windows runs only the client, so the script asks nothing. It downloads the
x64 or ARM64 CLI from the newest complete release, checks its SHA-256 and size
against `checksums.txt` and `aether-release.json`, installs it as
`%LOCALAPPDATA%\Programs\Aether\aether.exe`, and adds that directory to your
user `PATH`. Then it runs `aether gui build`, which installs the
[desktop app](#desktop-app) and adds **Cloudfield** to the Start Menu, then
opens Cloudfield through that Start Menu entry. It opens it only from a
PowerShell window that is not elevated, with `CI` empty or unset, and whose
input and output are not redirected; otherwise the closing steps say to open
Cloudfield from the Start menu. If the shortcut fails to start, the last line
shows the error. It does not ask for administrator rights or change the
execution policy or Defender settings: `-ExecutionPolicy Bypass` applies to
that one process only. Open a new terminal afterwards: open ones keep their
old `PATH`.

Beside `aether.exe` it writes `cloudfield.cmd` and `cfd.cmd`, which run
`aether.exe` with the same arguments, unless something already holds that
name; it prints one line when it leaves a `cfd.cmd` that is not its own. Its
closing steps, like the client's above, take the claim code rather than the
claim link: PowerShell passes an argument without spaces to a `.cmd`
unquoted, so `cmd.exe` would split an `aether://` link at its `&`.

Run as a file, it takes `-Version <tag>`, `-BinDir <dir>` and `-Role client|none`
(`none` installs only the CLI). Either way it reads `CLOUDFIELD_VERSION`,
`CLOUDFIELD_BIN_DIR`, `CLOUDFIELD_ROLE`, `CLOUDFIELD_REPO` and an `https`
`CLOUDFIELD_BASE_URL`, so `$env:CLOUDFIELD_ROLE = 'none'` before the one-line
command installs only the CLI. The desktop app needs
`v0.5.1-alpha.4` or newer, so an older `-Version` needs `-Role none`.
PowerShell cannot check the manifest's signature, so the script checks SHA-256
and size only.

To reinstall or upgrade, close Cloudfield and rerun the script with the same
`-BinDir` or `CLOUDFIELD_BIN_DIR`. If Cloudfield still runs, the script prints the `Stop-Process -Id
<pids>` (and `schtasks /End /TN aether-daemon`) to run, and changes nothing.
If only the desktop step fails, it prints the `gui build` command to rerun.

### The Windows client

Windows runs only the client. It keeps its config and device key in
`%APPDATA%\aether\`. Differences from Linux and macOS:

- `scripts/install.sh` does not run on Windows. Use `install.ps1`.
- `cfd update` works, but Windows cannot overwrite a running `aether.exe`:
  the update renames it to `aether.exe.old`, and the next `cfd` command
  deletes that copy. If Smart App Control, AppLocker or an antivirus blocks
  the new build, the update restores the old one and fails with
  `replace <path>: the new build does not start, so the previous build was
  restored: <Windows error>`.

### Windows Defender and SmartScreen

Cloudfield's Windows binaries and locally built desktop apps are not
code-signed, so SmartScreen, Smart App Control or an antivirus may warn about or
block them.

| What you see | What it is | What to do |
| --- | --- | --- |
| The browser blocks the download, or "Windows protected your PC" when it starts | Download or SmartScreen reputation | Check the file's SHA-256 against `checksums.txt` ([Manual install](#manual-install)), then follow your organization's policy. |
| The file disappears, or "virus detected" | Antivirus detection | Read the detection name in **Windows Security → Virus & threat protection → Protection history**, then report it. |
| "Smart App Control blocked an app that may be unsafe", or `An Application Control policy has blocked this file` | Smart App Control, which runs only signed or already trusted apps | See **Windows Security → App & browser control → Smart App Control**. The installer does not bypass it. |

Do not turn protection off, add an exclusion or restore a quarantined file:
a matching checksum proves the download is intact, not that it is safe. To
report a detection on a file whose checksum matches, submit it at
[microsoft.com/wdsi/filesubmission](https://www.microsoft.com/en-us/wdsi/filesubmission)
as a software developer, and open an issue with the detection name.

## Manual install

Every [release](https://github.com/3xDevOps/cloudfield/releases) publishes
`checksums.txt` and these assets, where `<arch>` is `amd64` or `arm64`: the
CLI as `aether-linux-<arch>`, `aether-darwin-<arch>` and
`aether-windows-<arch>.exe`; `aether-server-linux-<arch>`;
`aether-edge-linux-<arch>`; `aether-desktop-windows-<arch>.zip`; and
`aether-android.apk`, `cloudfield-android.apk` (not in `v0.10.0` and older)
and `aether-android.aab`. `aether-edge` also ships as the image
`ghcr.io/3xdevops/aether-edge:<tag>` ([edge.md](edge.md#in-a-container)).

For a new Linux or macOS client, run `uname -m`. Download the file for
your platform and `checksums.txt` from the same release into an empty
directory. Open a shell there.

| OS | `x86_64` | `aarch64` or `arm64` |
| --- | --- | --- |
| Linux | `aether-linux-amd64` | `aether-linux-arm64` |
| macOS | `aether-darwin-amd64` | `aether-darwin-arm64` |

This checks the file for the current machine and installs it only if
the checksum matches. Use [upgrading](#upgrading) for an existing client.

```sh
(
  set -e
  case "$(uname -m)" in
    x86_64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) exit 1 ;;
  esac
  case "$(uname -s)" in
    Linux) file=aether-linux-$arch
      grep " $file$" checksums.txt | sha256sum -c - ;;
    Darwin) file=aether-darwin-$arch
      grep " $file$" checksums.txt | shasum -a 256 -c - ;;
    *) exit 1 ;;
  esac
  mkdir -p ~/.local/bin
  for name in aether cloudfield; do
    target="$HOME/.local/bin/$name"
    if [ -e "$target" ] || [ -L "$target" ]; then echo "$target already exists"; exit 1; fi
  done
  install -m 0755 "$file" ~/.local/bin/aether
  ln -s aether ~/.local/bin/cloudfield
)
```

Add `~/.local/bin` to your PATH and check `cloudfield version`. For a Linux
server, verify `aether-server-linux-<arch>` against its own checksum before
installing it as `/usr/local/bin/aether-server`. Link `cloudfield-server`
to it in the same directory and continue to [first boot](#first-boot).

On Windows, use PowerShell in the download directory. On Arm, replace
`aether-windows-amd64.exe` with `aether-windows-arm64.exe` in both steps.

```powershell
Get-FileHash -Algorithm SHA256 .\aether-windows-amd64.exe
```

Compare the hash with the line for your file in `checksums.txt`. Continue
only if they match.

```powershell
$dir = "$env:LOCALAPPDATA\Programs\Aether"
New-Item -ItemType Directory -Force -Path $dir
Copy-Item -Force .\aether-windows-amd64.exe "$dir\aether.exe"
# Add that directory to your user PATH once, then open a new terminal.
[Environment]::SetEnvironmentVariable(
  "Path", "$([Environment]::GetEnvironmentVariable('Path','User'));$dir", "User")
```

`& "$dir\aether.exe" gui build`
then adds the desktop app; from a zip you downloaded, verify the zip the same
way and add `--zip <zip>`, because `--zip` checks only its layout. To check the
release signature too, see [Verify a release by hand](#verify-a-release-by-hand).
To build from source, see [CONTRIBUTING.md](../CONTRIBUTING.md#build-from-source).

## Desktop app

The desktop app is a window around the dashboard. It starts `cfd gui`, the
dashboard server built into the CLI, with the same access the CLI has. While
open, it notifies you when a session needs attention or a message mentions
you, and opens
`cloudfield://run/<id>` and edge join and claim links
([edge.md](edge.md#the-dashboard)); links spelled `aether://` open the same
way. Both install scripts can install it; to install or rebuild it yourself:

```sh
cfd gui build
```

On Windows this downloads the release's prebuilt
`aether-desktop-windows-<arch>.zip` (about 100 MB), checks it against the
signed `aether-release.json`, and unpacks it. On Linux and macOS it builds the
app with Electron, using `node` 22 or newer from `PATH` or a pinned Node.js 22
it downloads into its cache. The first build also downloads Electron (about
100 MB). `--source` builds on Windows too, `--zip <path>` installs a Windows
app zip you already have, `--build-dir <dir>` replaces the cache directory,
and `--json` prints one JSON line per build phase.

| OS | App | Launcher |
| --- | --- | --- |
| Linux | `~/.local/share/cloudfield/desktop/` | `~/.local/share/applications/aether-desktop.desktop` |
| macOS | `/Applications/Cloudfield.app`, or `~/Applications/Cloudfield.app` without administrator rights | Applications folder and Spotlight |
| Windows | `%LOCALAPPDATA%\Programs\Cloudfield Desktop\` | Start Menu → **Cloudfield** |

The app does not contain the CLI: `gui build` records the path of the CLI
that ran it, and the app starts that one (`CLOUDFIELD_BIN` overrides it). If that
CLI is moved or deleted, the app's error names the path; restore it, set
`CLOUDFIELD_BIN`, or rerun `gui build`. The dashboard ships inside the CLI, and
`cfd update` rebuilds the app ([Upgrading](#upgrading)). On Windows, close
Cloudfield before rebuilding by hand.

On Windows the app runs its dashboard server without opening a console window.
To diagnose startup failures, run `cfd gui` in a terminal.

### Desktop app installed before the rename

Before the rename the app was named Aether: `~/.local/share/aether/desktop/`,
`Aether.app`, `%LOCALAPPDATA%\Programs\Aether Desktop\` and the Start Menu
entry `Aether.lnk`. An update installs Cloudfield beside it. The first start of
Cloudfield removes the old app and, on Windows, `Aether.lnk`; if the old app is
running then, a later start does. Windows keeps the folder of an app that has
just quit in use for a moment, so there the removal retries for up to 10
seconds. An old app installed before v0.7.0-alpha.13 on Linux or Windows stays;
delete it by hand. Both apps use the same saved settings and sign-ins
(`aether-desktop`, see [Uninstalling](#uninstalling)). On macOS and Windows,
Dock, taskbar and Start pins of the old app stop working; pin Cloudfield again.
On Linux the launcher keeps its file name and opens Cloudfield, so its pins
keep working.

Going back to a release from before the rename, such as v0.8.7, installs
Aether beside Cloudfield, because that release knows only the old name; it
leaves Cloudfield and the shared settings in place. Updating forward again
replaces Cloudfield, and its next start removes Aether.

## Android app

The Android app shows the dashboard full screen on a phone. It is not on
Google Play yet. Releases from `v0.11.0` on carry
`cloudfield-android.apk`, the app with package `ai.cloudfield.android`, and
`aether-android.apk`, the older app with package `io.aether.android`
([Move from the old app](#move-from-the-old-app)); `v0.10.0` and older carry
only `aether-android.apk`. What it stores and sends is in
[privacy.md](privacy.md), its licences in [notices.md](notices.md).

1. On the phone, open the
   [latest release](https://github.com/3xDevOps/cloudfield/releases/latest)
   and download `cloudfield-android.apk`.
2. When Android asks, allow your browser to install apps, then open the file.
3. Choose how the app reaches your server: **Cloudfield Edge** or **Tailscale**.

| Mode | You need | How it works |
| --- | --- | --- |
| **Cloudfield Edge** | A GitHub account the server lets in | The app runs its own copy of the `cloudfield` CLI. Tap **Sign in with GitHub** and confirm the code in the browser, then **Open** your server, or **Join** one you are invited to, check its ID and tap **Trust and open** or **Trust and join**. An invited GitHub account joins from the phone as from a computer ([teams.md](teams.md#join-the-server)). |
| **Tailscale** | The phone on the server's tailnet, and the server's dashboard on (`web-port`, see [networking.md](networking.md#the-dashboard)) | Type the server's MagicDNS name, such as `my-server.tailnet-name.ts.net`. The app opens the server's HTTPS dashboard, and your tailnet login identifies you. Only a member who joined by tailnet login before GitHub sign-in has one ([networking.md](networking.md#who-is-let-in)); everyone else uses **Cloudfield Edge** mode. |

If you opened an invitation before choosing Cloudfield Edge, open the invitation again now.

In **Cloudfield Edge** mode SSH runs end to end; the edge relays encrypted
bytes.
The app keeps a device key and edge tokens in private storage, excluded from
backups. Uninstalling the app or clearing its storage deletes the key, so the
phone signs in as a new device. To switch mode or
check for updates, long-press the app icon and choose **Connection**.

**Share** text or a link to Cloudfield's **New session** from any app and the
dashboard opens the **New session** page with it as the task, cut to 8000 characters;
nothing starts until you send it. Back walks the dashboard's history, returns
to its home from a page a share or notification opened, and leaves the app
only from home.

### Move from the old app

The app is moving from package `io.aether.android` to `ai.cloudfield.android`.
Android treats them as two apps, so the old one cannot update into the new one.
Both can be installed at once; each keeps its own storage and device key. The
old app, built from the same source, shows a **Cloudfield moved to a new
app** banner at the bottom, hidden while the keyboard is open, with
**Download the new app**, which opens
`cloudfield-android.apk` from the release the old app is running. Install it
and set it up again: in **Cloudfield Edge** mode it signs in as a new device;
in **Tailscale** mode type the server's MagicDNS name
again. Once it is installed the banner
offers **Remove this app**, which opens the old app's App info. The old app
keeps checking for updates against its own `aether-android.apk`; the new app
checks against `cloudfield-android.apk`. An old app without the banner, such
as one from `v0.10.0`, moves the same way by hand: download
`cloudfield-android.apk` from a release that lists it.

Turn on **Notify this device** in the new app, then remove the old one. In
**Cloudfield Edge** mode the old app stays a device on the server. Before you
sign in with the new app, run `cfd device list` and note the old
phone's ID: both phones can carry the same label. Once the new app works,
revoke only that ID. Revoking takes effect at once, with no confirmation, and
the entry stays in the list as `revoked`:

```sh
cfd device list
cfd device revoke <device-id>
```

### Notifications, updates and signing

To get notifications on the phone, install a UnifiedPush distributor such as
ntfy, then turn on **Notify this device when a session needs me** in the
dashboard's Settings ([networking.md](networking.md#in-the-android-app)).

About once an hour, when you bring it to the front, the app checks for a
release and shows a banner. In **Cloudfield Edge** mode it offers the release
the server runs, from the gateway's `update.check`, and nothing newer until the
server updates. In **Tailscale** mode it runs the bundled CLI's check, which
follows the `config.json` that CLI has, and `stable` (`beta` until the first
stable exists) when it has none. **Download update** fetches the new APK; open
it and Android installs it over the app, keeping your data. A Google Play
install gets **Open Google Play** once a stable release is 7 days old; Play
carries no beta or nightly. In **Cloudfield Edge** mode the server refuses an
older app: a screen such as `This app (v0.7.0) is too old for the server (v0.8.0
needs v0.8.0 or newer).` stays until you install the update it links.

Android installs an APK over the app only when both carry the same signing
key; uninstall an APK you built from a checkout first. The release key's
certificate SHA-256, as `apksigner verify --print-certs` prints it, is
`2d7e0777aa8a24ac0090dcdd4c620910c9ef13c7775b1576ed69230f1dd37c3a`.

## First boot

For a new server, [`--vm-server`](#make-the-data-disk) runs
`sudo cloudfield-server install --session-runtime vm --start --data-storage auto`.
The service starts once the installer has prepared storage. Check
`sudo cloudfield-server edge status` for `connected since`, then run
`sudo cloudfield-server edge claim-code`. Keep the claim link private.

`cloudfield-server setup` sets the server up as a systemd service. The install
script runs it when you answer `server`; to run it yourself:

```sh
sudo cloudfield-server setup
```

Setup asks these questions in order and shows
`/etc/aether/server.conf` for you
to confirm before the last one. Enter takes the default, or on a rerun the
current value. Input that ends at a prompt, such as Ctrl-D, stops setup with
nothing written.

| Question | Default | What it decides |
| --- | --- | --- |
| `Continue without Docker` | no | Asked only when Docker does not answer. No stops with `nothing written; install or start Docker, then run setup again`. |
| `SSH listen address for Cloudfield, not the system sshd` | `:2222` | The address and port clients connect to. |
| `Data directory` | `/var/lib/aether` | Where the server keeps everything ([data directory](#what-lives-in-the-data-directory)). |
| `Keep signing in members by their Tailscale login` | yes, or the config's `tailnet-sign-in` | Asked only when Tailscale runs on the host and some member joined by tailnet login before GitHub sign-in. A server where no member did, such as every new one, gets `tailnet-sign-in = false` with no question. Yes writes `tailnet-sign-in = true`: those members keep signing in by their login. No writes `false`: tailnet logins sign nobody in. Members signed in with GitHub on the tailnet connect directly either way ([networking.md](networking.md#tailscale)). |
| `Dashboard HTTPS port (0 = off)` | 443 | Asked after a yes to the Tailscale login question ([networking.md](networking.md#the-dashboard)). |
| `Write it` | yes | Write the config and service unit. |
| `Let agents use Docker inside their sessions? This installs the Sysbox runtime (Ubuntu/Debian)` | yes | Skipped when Docker already has Sysbox or does not answer. |

Setup turns the edge on without asking, since people sign in with GitHub
through it, and prints what it sees. On a server whose config has the edge
off, set up with Tailscale alone by an earlier release, it says what turning
it on changes and that the tailnet logins and devices signing in today keep
working; the summary shows the new `edge-url`, which only `--force` writes
over the existing file, and declining it writes nothing.

Setup starts nothing. It ends on a `Done:` line with the server id and three
steps under `Next:`: start the service; on your computer install Cloudfield and run
`cfd login`; then claim the server with `cfd link --claim <code>`. With no
owner yet, the last step holds a claim code valid for 30 minutes, its claim
link to paste into the app after **Sign in with GitHub**, and `sudo
cfd-server edge claim-code`, which prints a new one. A kept config with the
edge off gets a first step that turns it on with `cfd-server config set
edge-url https://edge.cloudfield.ai` and restarts the server, which is usually
running, with `systemctl restart`, and a last that prints the code with
`cfd-server edge claim-code`. On a server that already has members but no
owner, such as one a tailnet team set up, setup issues no code: the last step
names its admins and claims it for one with `sudo cfd-server edge claim-code
--admin <member-id>`. A database from a release before 2026-10-14 has no
member list setup can read until the server migrates it: setup and install
say so in one line, keep `tailnet-sign-in` as configured, and end on `sudo
cfd-server edge claim-code --admin <member-id>` instead of a code, to run
once the server has restarted, with the ids from `cfd member list`. On a
server that already has an owner, the last step is `cfd link <server id>`.
When the edge is not the project's at `https://edge.cloudfield.ai`, the
client commands carry `--edge <url>`, because a claim code names no edge; as
of 2026-11-26 the edge's former address, `https://edge.onaether.dev`, counts
as the project's too.

Setup does not ask where sessions run, and `session-runtime` starts as
`docker`. To run each session in its own virtual machine, answer no to
Sysbox, because each virtual machine brings its own Docker, and run this
before you start the service
([Hosts for VM sessions](#hosts-for-vm-sessions)):

```sh
sudo cfd-server vm install &&
sudo cfd-server config set session-runtime vm
```

Then start it:

```sh
sudo systemctl daemon-reload && sudo systemctl enable --now aether-server
sudo journalctl -u aether-server -f
```

On first start the server creates its database and repositories, and its SSH
host key where setup or install has not made it. Do not delete the key:
clients pin it, and the edge knows the server by
it. The first member is the GitHub account that uses the claim code, and
it becomes the super admin, so keep the code private. Everyone else joins by an invitation
([teams.md](teams.md#join-the-server)).

The server logs at start what keeps people out. With the edge off it says
`server: edge-url is empty, so nobody new can join, and only tailnet logins and
devices that signed in before reach this server, at its address: people join
with a GitHub invitation, which goes through the edge`, or, with tailnet sign-in off or no tailscaled at start too,
`server: nobody can sign in: edge-url is empty, and tailnet sign-in is off or
tailscaled was not running at start`; both with the fix `sudo cfd-server
config set edge-url https://edge.cloudfield.ai && sudo systemctl restart
cloudfield-server`. It keeps running either way. With the edge off and no
members yet, it adds `server: this server has no members yet, and with
edge-url empty nobody can join it`, with the same fix, then `sudo cfd-server
edge claim-code` and `cloudfield login && cloudfield link --claim <code>`.
It also logs, once per
member, each member without a GitHub account, with `sudo cfd-server member
link <member-id> --github <login>` ([teams.md](teams.md#link-or-merge-sign-ins)):
`server: this member can no longer sign in` for one who signed in by SSH key
before, `server: this member signs in by a tailnet login alone, which a later
release stops accepting` for one who joined by a tailnet login, and `server:
this member was never admitted, and was kept because it owns sessions,
schedules, workspaces or grants` for one a tailnet login left pending.

For automation, `cfd-server install` writes the same files from flags. It
installs Sysbox unless you pass `--sysbox=false` or `--session-runtime vm`,
and issues no claim code. A config it writes gets the edge as setup's does:
without `--edge-url` it writes `edge-url = https://edge.cloudfield.ai` and
prints what the edge sees, and `--edge-url <url>` names another edge. It
never writes a server nobody can join, so `--edge-url ""` writes nothing and
exits 1:

```
cfd-server: install never writes a server nobody can join: --edge-url is empty, and people sign in with GitHub through the edge; nothing was written. Leave --edge-url out for Cloudfield's edge at https://edge.cloudfield.ai, or name your own; to turn it off later, run cloudfield-server config set edge-url ""
```

A config file install keeps is left as it is. One with the edge off passes
while tailnet logins still sign in (Tailscale runs here and `tailnet-sign-in`
is on), and its first step turns the edge on; with neither, install exits 1
with `nobody could sign in to this server` and the `config set edge-url`
command. It prints one `warning:` line naming what the host lacks (git,
ssh-keygen, a running systemd, or the memory and disk above), without
failing, and ends on the same `Done:` line and steps as setup: until the
server has an owner, the last step prints a claim code with `sudo cfd-server
edge claim-code`. `sudo cfd-server edge status` shows the edge, server id and
pinned edge key.

A rerun that names an option the kept config file sets differently exits 1,
writes nothing, and prints `cfd-server config set <key> <value>` for each
such option (with `--config <file>` when not the default):

```
cfd-server: /etc/aether/server.conf exists and sets other values than you named; install keeps an existing config file, so nothing was written. Apply them with:
  sudo cfd-server config set web-port 443
or rewrite the file from these flags alone by adding --force
```

### Server options

Options live in `/etc/aether/server.conf`; where
`/etc/cloudfield/server.conf` exists, every command that takes `--config`,
except `install` and `setup`, reads that one instead when given none. The unit's
`ExecStart` names `--config /etc/aether/server.conf`; where both files
exist, pass that `--config` to a command to act on the options the unit's
server uses. Updates never rewrite it, and a
rerun of `setup` keeps it unless you pass `--force`, and a rerun of `install`
that names a different value fails as shown above.
`cfd-server config show` prints each option's value and source, and
`cfd-server serve -h` describes them. Change one with
`sudo cfd-server config set <key> <value>` (or `config edit`), then
`sudo systemctl restart cloudfield-server`. `--config <file>` may go before or
after the key and value of `config set`.

| Option | Default | What it does |
| --- | --- | --- |
| `web-port` | `0` (off) | Serve the dashboard over HTTPS on the tailnet at this port ([networking.md](networking.md#the-dashboard)). |
| `edge-url` | off; setup and install set `https://edge.cloudfield.ai` | The edge the server enrolls with, through which people sign in and join with GitHub. Empty, nobody new joins, and only tailnet logins and devices that signed in before reach the server, at its address. An invited GitHub account reaches the server through it from every device it signs in on ([edge.md](edge.md#access-policy)). The retired `edge-access` key is ignored. |
| `edge-reviewer` | off | A connector authorized by the edge's [reviewer account](edge.md#reviewer-account) acts as the member an admin binds it to with `cfd member link --reviewer <login> <member-id>`. |
| `provisioning-file` | off | The provisioning file of a server a program made. The server takes its first owner from the signed owner statement in it and has no claim codes ([edge.md](edge.md#a-server-a-program-made)). |
| `assistant-sandbox` | off | Run each member's Assistant with no shell or file tools and no network but its agent's own hosts ([assistant.md](assistant.md#with-assistant-sandbox-on)). |
| `assistant-wake` | off | Let each member's Assistant look at their sessions' needs while they are away and prepare picks. Needs `assistant-sandbox`: the server refuses to start with `assistant-wake` on and `assistant-sandbox` off. |
| `assistant-access` | off | Let each member's assistant use the reads [What it reads](assistant.md#what-it-reads) lists. Off, its tools do not list them and the server refuses them. |
| `assistant-carry-answers` | off | Let each member's Assistant answer their own sessions' routine questions and allow or deny a tool's permission once, after the member's setup. Off, every question comes to the person with the Assistant's pick, the setup questions are not shown, reading or setting a level or a workspace or server Pause is refused, and a grant a level wrote passes nothing. It takes effect only on a server that checks Ask me first rules, where `assistant-memory` is on or was used before: a rule or memory was saved. With `assistant-memory` off and nothing ever saved, it works as off, and the server log at start and `server.info` (`carry_answers_note`) say so. |
| `assistant-actions` | off | Let each member's assistant offer, each on a card you approve, the actions [What it does on a card](assistant.md#what-it-does-on-a-card) lists. Needs `assistant-access`: with this on and that off, the server refuses to start with `-assistant-actions needs -assistant-access: turn both on, or neither`. With `assistant-memory` also on, members can [edit their memory as files](assistant-memory.md#edit-your-memory-as-files). |
| `tailnet-sign-in` | on; setup writes `false` on a server where no member has a tailnet login | When tailscaled runs on the host, a member who joined by tailnet login before GitHub sign-in signs in by it, over SSH and on the dashboard ([networking.md](networking.md#who-is-let-in)). A tailnet login admits nobody new. `false` leaves signed-in devices as the only way in, over the tailnet too, and cannot be combined with `web-port`. The retired `tailnet-require-key = true` reads as `false`; `tailnet-require-key = false` and `tailnet-auto-join` are ignored. |
| `operator-file` | off | Path to the root-owned JSON file for [operator-managed servers](#operator-managed-servers). |
| `operator-first-owner` | off | [Record the first owner](#confirm-the-first-owner) and answer local confirmation requests. Requires `operator-file` and `provisioning-file`. |
| `operator-membership` | off | Answer [membership lookups](#look-up-a-members-role) on `operator.sock`. Needs `operator-file`: without it the server refuses to start. |
| `run-cpus`, `run-memory`, `run-pids` | 8 CPUs (at most the host's), 8 GiB, 4096 | Ceilings per session and member environment, not reservations. |
| `min-free-disk` | `0` (5% of the filesystem, 5 to 20 GiB) | Free-space reserve the server's own writes leave free and below which a VM session's home takes no new space. With `session-runtime vm`, new sessions are refused that far plus the save band above it, and the writes the server can skip need 4 GiB more ([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)). Negative turns every one of these checks off. |
| `run-sleep-after` | `30m`; `5m` for session VMs | How long an idle Enhanced Claude Code session keeps its container running before Cloudfield stops it until its next use, and how long an idle session VM runs before it falls asleep ([Idle sleep](failure-handling.md#idle-sleep)). A value you set applies to both. `0` keeps every session awake. |
| `vm-unload-after` | `1h` | How long a sleeping session VM stays paused in memory, where it wakes in milliseconds, before Cloudfield saves it to disk; sooner when the host is short of memory ([Sessions in VMs](failure-handling.md#sessions-in-vms)). `0` saves it as it falls asleep. |
| `scoped-sessions` | `false` | Gives each session VM a home of its own with only its agent's login, conversations, settings and program from the member's home, stops it with its disks kept after `vm-unload-after` instead of saving its memory to disk, and keeps the member's own GitHub login out of it ([Scoped sessions](scoped-sessions.md)). Needs `session-runtime vm` and `vm-unload-after` above `0`. |
| `repository-token-broker` | unset | `https://host[:port]` of a token broker that gives each scoped session a GitHub token for its workspace's repository ([GitHub access](scoped-sessions.md#github-access)). Needs `scoped-sessions` and the five options below. |
| `repository-token-ca` | unset | PEM file of the only certificate authorities trusted to sign the token broker's certificate. |
| `repository-token-cert` | unset | PEM file of the certificate the server presents to the token broker. |
| `repository-token-key` | unset | PEM file of the private key of `repository-token-cert`. |
| `repository-token-team-certificate` | unset | File of the signed team certificate the server sends to the token broker with each request. |
| `repository-token-key-certificate` | unset | File of the signed key certificate the server sends to the token broker with each request. |
| `sleep-waiting-sessions` | off | Let a session VM that only waits fall asleep after `run-sleep-after`: an Enhanced session that is **Disconnected**, and an Enhanced session whose agent waits for your answer to a request, which stays paused in memory with the request until your answer wakes it ([Sessions in VMs](failure-handling.md#sessions-in-vms)). |
| `run-release-after` | `48h` | How long an open session goes unused before Cloudfield commits its work to its branch and removes its sandbox, with the files git ignores and its processes. The session stays open, and its next message, mail or **Resume** starts a new sandbox ([Idle release](failure-handling.md#idle-release)). `0` releases nothing on the clock; low disk still releases sleeping sandboxes. |
| `finished-release-after` | `0` (off) | How long after its agent reported finished, its last use and its last work a sleeping session's sandbox is released, as `run-release-after` releases one ([Release after an agent finishes](failure-handling.md#release-after-an-agent-finishes)). The server keeps the sandbox until it verifies the saved work and can retry a start that has to wait for capacity. |
| `helper-release-after` | `0` (off) | The same for a subsession, counted from when its parent's agent read its report. One whose report was not read waits `finished-release-after`. |
| `usage-metrics` | off | Record awake sessions and disk use and serve [team usage totals](#read-team-usage) on a local socket. [Individual records](privacy.md#optional-team-usage-records) persist after session deletion. |
| `run-disk` | `0` (32 GiB) | The disk one session's sandbox is held to, in bytes; saved memory is left out, and so is Docker run inside a container session. At it writes in a VM session fail with `No space left on device` until files are deleted, and the session keeps running; root in the VM can ignore it, and a VM session far past it and still growing is paused. A container session is only warned and has no disk bound ([Disk limit per session](failure-handling.md#disk-limit-per-session)). Negative sets no limit; sizes are still measured and shown. |
| `browser-image` | `ghcr.io/3xdevops/cloudfield-browser:<release>` when the release's `aether-release.json` lists it, else `ghcr.io/3xdevops/aether-browser:<release>` ([the standard image](environments.md#the-standard-image) says how the server decides) | The image a session's **Browser** tab starts from. Set it and updates stop moving it. `CLOUDFIELD_BROWSER_IMAGE` in the env file sets it when neither `server.conf` nor the command line does; `AETHER_BROWSER_IMAGE` still works. |
| `conflict-coordination` | on | Let overlapping sessions message each other ([coordination.md](coordination.md)). |
| `awake-settings` | off | Let a super admin bound how many sessions are awake at once and the CPU kept for each ([Awake sessions](environments.md#awake-sessions)). While off, `server.awake_settings` and `server.awake` are refused and the dashboard shows neither the settings nor a waiting launch's list of awake sessions. Settings saved while it was on stay in force: clear them before turning it off. |
| `assistant-memory` | off | Let the Assistant keep memory and rules ([assistant-memory.md](assistant-memory.md)). While off, the Assistant's preferences work as before and nothing is written to the memory tables. When on, each start brings every member's preferences into their memory as rules; switching off again shows each member the preferences they last saw. |
| `assistant-screens` | off | With `assistant-memory` on, let the Assistant also recommend an option on a question, put questions in an order and offer a button that opens a place in the app ([assistant-memory.md](assistant-memory.md#recommendations-orders-and-buttons)). Off, it shows rule chips only. |
| `durable-commits` | off | Sync database and event writes, terminal output and conversation records to disk before reporting success or sending them to clients. Each write can take longer. If storage fails, terminal output stops or the agent refuses new prompts. Correct the storage error and restart the session. An item that cannot fit in conversation history leaves a warning. Enable with `sudo cfd-server config set durable-commits true` and restart the server. |
| `carry-git-work` | off | When a sandbox is removed, copy the checkout's stashes, local tags, notes, other refs, linked worktree heads and the commits of an unfinished merge or rebase to the session's private archive, and put them back in its next sandbox, instead of keeping the checkout for them ([Carried git work](failure-handling.md#a-kept-checkout)). |
| `lifecycle-socket` | off | Unix socket a supervisor on the same machine asks whether the server is ready and whether anything uses it, and through which the server stops itself once nothing has for `controller-sleep-after` ([server-sleep.md](server-sleep.md)). Empty opens no socket, and the server never stops by itself. |
| `controller-sleep-after` | `30m` | How long nothing must have used the server before `lifecycle-socket` lets it stop. Unused without `lifecycle-socket`. |
| `git-view` | on | Run every git over a session checkout, its history or their scratch folders in a view of that checkout alone ([security.md](security.md#the-agent-container)). The server does not start when git cannot start in a view; the error names the step or file. A server that does not run as root, or runs in a container whose profile forbids mounts, needs it off; then staging git is no longer limited to the checkout's own objects, every start logs `staging git is not confined` and `cfd-server status` says so. The server writes the key only when you run `config set git-view` or name it to `install`. A build older than this option refuses to start while the file holds it (`serversetup: unknown option "git-view"`); before installing one by hand, remove the line: `sudo sed -i '/^git-view = /d' "$(cfd-server config path)"`. |
| `limit-notices` | off | Tell a session's agent, in its inbox, when the kernel kills a process at the session's memory limit, once per limit, and answer `cloudfield-internal size` ([coordination.md](coordination.md#limit-notices-and-the-sessions-size)). |

API keys for key-based agents go in `/etc/aether/aether-server.env`, which the
unit loads. A member's agent logins live in their home
([harnesses.md](harnesses.md)), except the Claude Code and Codex logins they add, which
live under `logins/` in the [data directory](#what-lives-in-the-data-directory).
The unit runs the server as root, since Docker access is root-equivalent
anyway. Its header comment explains how to run
unprivileged; then every image needs a root user and self-update is off.

### Read team usage

Enable recording only after the team’s admin has agreed to collect these
totals. On the server, with the default data directory, run

```sh
sudo cloudfield-server config set usage-metrics true
sudo systemctl restart cloudfield-server
sudo curl --unix-socket /var/lib/aether/usage.sock http://localhost/v1/usage
```

The server opens `usage.sock` for its own user after session recovery.
The socket returns only team totals. The response has `version` 1 and
`rows` in date order. Each row covers one UTC `day` or `week` from `start`
(YYYY-MM-DD). Today’s totals can change.

- `builders` counts approved members who can launch in at least one
  workspace, at the lowest count recorded in the period. If fewer than
  three can launch now, only completed weeks appear, starting Monday.
  A week that recorded fewer than three stays weekly even after more join.
  Until the week ends, `rows` can be empty.
- `peak_awake` is the most sessions awake together. `awake_session_hours`
  adds up the time each held a place, including subsessions. Two sessions
  awake for half an hour each contribute one hour. The server saves open
  intervals every minute. After a restart, surviving sessions continue
  across the gap. Missing sessions stop at the last saved observation.
  Disabling recording ends all open usage intervals at that observation.
- Add `controller_gb_days` and `session_gb_days` for total disk use.
  Each daily reading contributes one GB-day per billion bytes. The server
  measures files under `data-dir` once, assigning session disks, checkouts
  and scratch files to sessions. It includes their Docker writable layers.
  Shared bases count once on the server. Sparse VM disks count written blocks.
  `disk_readings` counts complete days. If a session tree exceeds the
  depth or entry limit, `partial_disk_readings` counts those days separately.
  The totals include the bytes measured before the limit and are then
  lower bounds. Other failures retry after five minutes, doubling up to
  one hour. A day the server missed has no reading.

To stop recording, set `usage-metrics` to `false` and restart the service.
The server [keeps existing records indefinitely](privacy.md#deleting-your-data),
including session IDs, member IDs and timestamps.

### Operator-managed servers

Use an operator file when the person running the machine sets limits for
the team. Leave `operator-file` unset to keep the usual server settings.

Save this example as `operator.json`. Choose a permanent team ID starting
with `t` followed by 12 lowercase letters or digits 2 through 7.

```json
{
  "seq": 1,
  "team_id": "tabcdefghijkl",
  "operator-owns": true,
  "compute": "active",
  "limits": {"vcpus": 2, "memory_bytes": 8589934592}
}
```

```sh
sudo install -o root -m 600 operator.json /etc/aether/operator.json
sudo cfd-server config set operator-file /etc/aether/operator.json
sudo systemctl restart cloudfield-server
sudo curl --unix-socket /var/lib/aether/operator.sock http://localhost/v1/operator
sha256sum operator.json
```

Use your server's `data-dir` in place of `/var/lib/aether` if it differs.
Check that `seq` matches and `digest` equals the SHA-256 of the exact file
bytes. A zero sequence means no file has been accepted.

Each limit is optional and takes a positive integer. The server caps
each new session at `vcpus` and `memory_bytes`, even for a super admin.
A smaller local limit still applies. The file cannot request more virtual
CPUs than the machine has. These checks do not limit the combined CPU
or memory of running sessions. A start past `awake_sessions` waits as
one past `max_awake_sessions` does
([awake sessions](environments.md#awake-sessions)), on any server, with
or without the `awake-settings` option. The server accepts and reports
`disk_bytes` but does not yet enforce it.

With `operator-owns` true, members including super admins cannot change
session limits, the awake settings, machine assignments, or the server
release or channel.
A refused change says `set by your operator`.

Optional `settings` entries include `boot_vcpus` and `boot_memory_bytes`
(at least 256 MiB). They can further reduce a new session's CPU and memory
limits. Set `vm_unload_seconds` to override `vm-unload-after`
for sleeping VMs. Zero saves a VM as soon as it falls asleep.
The server accepts and reports the queue, CPU reserve, slice weight and
spare settings but does not yet apply them.

For Claude Code and Codex, set `added_logins` to `"keys_only"` to exclude
subscription logins from added logins. Use `"subscription_logins": {"codex": "off"}` to exclude
them for one agent. Set `usage_reads` to `"off"` to stop quota reads.

For each change increase `seq` and replace the whole file. The server
checks it every 10 seconds. An unknown or duplicate key, a different team
ID or an invalid value rejects the replacement. A missing or rejected file
leaves the last accepted copy in force across restarts. Check
`sudo journalctl -u aether-server` for the reason.

```sh
sudo install -o root -m 600 operator.json /etc/aether/operator.next
sudo mv /etc/aether/operator.next /etc/aether/operator.json
```

To pause compute, set `"compute": "paused"` and include a short
`"reason_code": "maintenance"` at the top level. The server blocks starts
and wakes, saves running session VMs and freezes session containers.
A failed save is retried.
Reading history and signing in remain available. To resume, send a higher
sequence with `"compute": "active"`. Session VMs wake on use.
Use Resume for frozen containers.
With `--scoped-sessions` no session VM is saved: an idle one is stopped
with its disks kept, and one that is working or holds a request is paused
in memory ([What happens to a sleeping session](scoped-sessions.md#what-happens-to-a-sleeping-session)).

Before a planned reboot, ask the server to save session VMs and block
starts until restart.

```sh
sudo curl --fail-with-body --unix-socket /var/lib/aether/operator.sock \
  -X POST http://localhost/v1/prepare-reboot
```

Reboot only after a successful response. A failed request reopens
admission. Fix the reported error and retry. A runtime that cannot save
a session VM prevents preparation. With `--scoped-sessions` the request
stops idle session VMs with their disks kept, saves none, and fails while
a session is working or holds a request a person has yet to answer: the
error names the session.

#### Hold one session

A hold pauses one session and leaves every other session running. Only
this socket sets or releases one. Holds are stored: unsetting
`operator-file` removes the socket and leaves every existing hold in
force, so release them first.

Set `run_id` to the session's id, such as `run_id=run-1a2b3c4d5e`.

```sh
sudo curl --fail-with-body --unix-socket /var/lib/aether/operator.sock \
  -X POST -d '{"source":"provider","reason":"Held for review, ticket 1234"}' \
  "http://localhost/v1/sessions/${run_id:?}/hold"
```

`source` is `provider` or `detector`. `reason` is one line of 1 to 200
bytes that the session's members read. The session's sandbox is frozen in
memory as [`cfd pause`](teams.md) freezes it. A session that is asleep,
has no sandbox or has ended is held as it is. While the hold lasts no
message, watch, schedule or member wakes, resumes or reopens the session,
across server restarts too. Mail sent to it is kept. The session shows as
paused with `Paused by the operator: <reason>`, also after it has ended.
A held session's sandbox is not released while it is unused, and a
`cfd free` of it is refused. Ending a held session whose VM does not
run keeps its checkout as it is: the VM is not started to save it.

`503` means the hold is recorded and already refuses every wake, but the
sandbox is not proved frozen yet: the session was launching, starting,
waking or busy with another operation, or the runtime has not answered
the freeze. Send the same request again. The server also tries again
about once a minute, and freezes the sandbox once the session runs and
the runtime answers. After a restart a request waits until the server
has recovered its sessions. `404` is an unknown session. `409` is a
refused value, with the reason in the body.

| Source | Who ends the hold |
| -- | -- |
| `provider` | You, with a release. A member's resume answers `Paused by the operator: <reason>. Only the operator can resume it.` |
| `detector` | You, or a member with the admin or super admin role who resumes the session: the hold ends when that resume works, and stays when it is refused. Other members read `Paused by the operator: <reason>. An admin can resume it.` |

A second hold on a held session replaces its source and reason, except
that `detector` never replaces `provider`.

```sh
sudo curl --unix-socket /var/lib/aether/operator.sock \
  http://localhost/v1/sessions/holds
sudo curl --fail-with-body --unix-socket /var/lib/aether/operator.sock \
  -X POST -d '{"reason":"Review closed, ticket 1234"}' \
  "http://localhost/v1/sessions/${run_id:?}/release"
```

A release needs a reason. It resumes a sandbox the hold froze. A session
its member had paused before the hold stays paused, and a sleeping one
wakes on its next use. Each hold, release and admin resume is written to
the audit log as `operator.hold` or `operator.release` with the session,
source and reason.

To pause a session that any member who steers it may resume, post a
reason to `pause-unattended` instead:

```sh
sudo curl --fail-with-body --unix-socket /var/lib/aether/operator.sock \
  -X POST -d '{"reason":"no one has used it for 12 hours"}' \
  "http://localhost/v1/sessions/${run_id:?}/pause-unattended"
```

The session shows as paused with `Paused by the operator: <reason>.
Resume the session to continue.` until `cfd resume <session>`. The
request is refused with `409` for a session that is held, already
paused, asleep, starting or without a sandbox. It is written to the
audit log as `operator.pause`.

#### Look up a member's role

A program on the server can ask which role a sign-in account holds. The
lookup is off until you turn it on:

```sh
sudo cfd-server config set operator-membership true
sudo systemctl restart cloudfield-server
sudo curl --fail-with-body --unix-socket /var/lib/aether/operator.sock \
  -d '{"team":"tabcdefghijkl","provider":"github","subject":"1234567"}' \
  http://localhost/v1/membership
```

The request holds exactly `team`, `provider` and `subject`, as strings,
in at most 4096 bytes. `team` is the operator file's `team_id`. For
`github`, `subject` is the account's numeric user id, written in decimal
with no sign or leading zero.

```json
{"team":"tabcdefghijkl","provider":"github","subject":"1234567","member":{"role":"admin","revision":"0123456789abcdef0123456789abcdef"}}
```

`role` is `viewer`, `collaborator`, `admin` or `super_admin`. `member` is
`null` when no member has that account. `revision` is 1 to 128 visible
ASCII characters with no meaning of their own: compare it for equality
only. It stays the same across reads, restarts and changes to other
members, and is replaced in the same database transaction as a change to
this member's role or approval, a merge, or the account being removed and
added again, also with the same role. A role that changed and changed
back between two reads therefore shows a different revision.

| Status | Meaning |
| -- | -- |
| `400` | The request is not the three strings above. |
| `404` | `operator-membership` is off. |
| `409` | `team` is not this server's team. |
| `503` | No operator file has been accepted, or the membership is not certain: the member waits for approval, or the stored role or revision cannot be read. Treat it as no answer, never as absence. |

The server does not log or keep the account it was asked about. The
revision describes this server's database only. It does not tell you
that the database was restored from a backup or replaced: a caller that
must know which copy answers checks that separately.

#### Confirm the first owner

A program that [installed the server](edge.md#a-server-a-program-made)
can later confirm whether the server accepted its first owner and when.

Set `operator-file` and `provisioning-file`, then enable recording before
the server first connects to the edge.

```sh
sudo cfd-server config set operator-first-owner true
```

The server records the claim with the first member at or after `issued_at`
and before `not_after`, without the usual 30-second clock tolerance.
If the claim falls outside this interval, [check the clocks and retry](edge.md#a-server-a-program-made).
After acceptance, keep the original provisioning file unchanged.
Turning recording on later cannot reconstruct an earlier claim.

Send `POST /v1/first-owner/acceptance` over `operator.sock` with one JSON
object of at most 4096 bytes. Include exactly these seven strings.

- Use the [membership lookup](#look-up-a-members-role) values for
  `team`, `provider` and `subject`.
- Copy `server_id` and `statement_id` from the owner statement.
- Set `provisioning_sha256` to the SHA-256 digest of the original file
  bytes and `nonce` to 32 fresh random bytes, both in lowercase hex.

Only a `200` response confirms the claim. Check all seven echoed values
and the freshness of `observed_at` before using `claimed_at`, the time
the server accepted the first member. Both are UTC timestamps to the
second. A read after expiry can confirm an earlier claim. It cannot
create or renew one. Check installation and restore continuity separately.

A `400` means the request is malformed. A `404` means the lookup is off.
For a `409`, check the original file and team, completed enrollment and
current owner. A change to the original super admin’s role, approval,
merge state or account binding invalidates confirmation, even if undone.
Transferring ownership to another account also ends confirmation. An
explicit refusal from the edge preserves it. If the transfer outcome is
unknown, the server withholds confirmation.

### Keep the server reachable under load

The server creates every container it starts, for sessions, terminals, the
assistant, harness updates, browser companions, the dictation engine and
cleanup helpers, under one cgroup parent: `aether.slice` with Docker's systemd
cgroup driver, the default on current Ubuntu and Debian, and `/aether` with the
`cgroupfs` driver. `docker info --format '{{.CgroupDriver}}'` prints the
driver. This parent overrides `cgroup-parent` in `/etc/docker/daemon.json`.
The server reads the driver once, so after changing Docker's cgroup driver,
restart it: `sudo systemctl restart cloudfield-server`. All sessions together
then compete as one group with `system.slice`, which holds `cloudfield-server`,
`docker`, `containerd`, `ssh` and `tailscaled`, and with `user.slice`, which
holds login shells.

`cfd-server install` and `setup` also link
`/etc/systemd/system/cloudfield-server.service` to `aether-server.service`
when nothing holds that name. `systemctl` takes either name for `start`,
`stop`, `restart` and `status`; `enable` refuses the link, so enable
`aether-server`. Restart lines the server, the dashboard and `cfd update`
print use `cloudfield-server` only where systemd resolves it.

`cfd-server install` and `setup` write `/etc/systemd/system/aether.slice`
beside the unit, with `CPUWeight=50` and `IOWeight=50`. `system.slice` and
`user.slice` keep the default 100, so while all three want more than the host
has, sessions get a fifth of CPU and disk and `system.slice` two fifths;
against `system.slice` alone, sessions get a third. Weights only divide CPU
and disk while they are contended; they cap nothing, so sessions use every
core of an otherwise idle host. Image builds, pulls and other services on the
host, such as a CI runner, stay in `system.slice` at twice the session group's
weight. The slice sets no memory limit and never throttles, stops or kills a
session. A `MemoryHigh` on it would stop the memory guard: the host cannot
swap VM memory, so a session VM held above the limit cannot be saved to
disk. On a hosted test runner, with a VM 64 MiB over a 1.3 GiB limit, its
save did not finish within the server's 2-minute timeout on Cloud
Hypervisor's API and left it paused. Its name has no dash because systemd nests `a-b.slice` inside
`a.slice`, whose default weight would decide instead. `install` rewrites the
file, so change the weights in a drop-in: `sudo systemctl edit aether.slice`,
under `[Slice]`.

A container created before the slice existed stays a `docker-<id>.scope` in
`system.slice` at weight 100 until the session's container is recreated. With
N of those busy, a service at the default weight gets about 1/(N + 1) of
contended CPU. The unit's `CPUWeight=10000` and `IOWeight=10000`, the systemd
maximum, put the server ahead of them and of the other services in
`system.slice`: 10000/(10000 + 100N) of contended CPU. The server is idle most
of the time, and a weight only counts while the unit has work, so the maximum
costs others only the CPU and disk the server actually uses. The git commands
the server runs on the host, such as diff snapshots and evidence, run in its
unit and get the same weight.

To add the slice to an existing install, without restarting the server or any
session:

```sh
sudo cfd-server install --sysbox=false
sudo systemctl daemon-reload
```

`install` rewrites the unit and the slice and keeps `/etc/aether/server.conf`.
Running containers stay where they are; containers the server creates from now
on land in the slice. Check it:

```sh
systemctl status aether.slice
systemd-cgls --unit aether.slice
cat /sys/fs/cgroup/aether.slice/cpu.weight
sudo docker ps --filter label=aether.managed=true --format '{{.Names}}'
sudo docker inspect --format '{{.HostConfig.CgroupParent}} {{.HostConfig.Runtime}}' <container>
cat /proc/"$(sudo docker inspect --format '{{.State.Pid}}' <container>)"/cgroup
```

Session containers are named `cloudfield-run-<name>`; ones an earlier release
started keep `aether-run-<name>`. Filter by the label, as above, to list both.

`systemctl status` shows the slice inactive until its first container starts.
`cpu.weight` prints `50`; `daemon-reload` applies the file to a slice that is
already running. While the slice is inactive the file does not exist, and `100`
without a drop-in of your own means the file is not loaded. With the systemd
driver, a container created after the update prints `aether.slice` and its
runtime: with the default `container-runtime auto`, `sysbox-runc` for terminals
and sessions that are not isolated when Sysbox is installed and usable,
otherwise Docker's default runtime, usually `runc`. A container created before
the slice prints an empty parent and sits under Docker's default parent:
`system.slice`, unless `cgroup-parent` in `/etc/docker/daemon.json` names
another. On cgroup v2, a new container's `/proc/<pid>/cgroup` reads
`0::/aether.slice/docker-<id>.scope`, with the full container ID and, under
`sysbox-runc`, `/init.scope` appended. Read it on the host: inside a Sysbox
container the cgroup namespace shows only `0::/init.scope`. With the `cgroupfs`
driver the parent is `/aether` and the path `0::/aether/<id>`. On cgroup v1 the
file has one line per controller, each ending in the same path.

If new sessions fail to start with `cgroup-parent for systemd cgroup should be
a valid slice named as "xxx.slice"`, Docker's cgroup driver changed after the
server started: `sudo systemctl restart cloudfield-server`. To give the session
group the default weight again, remove any `systemctl edit` drop-in and run
`sudo systemctl set-property aether.slice CPUWeight=100 IOWeight=100`.

The server also lowers its own OOM score to the unit's
`OOMScoreAdjust=-500` when it starts, so an install whose unit file
predates that line, which updates leave in place, is protected too. It
never raises a score you set lower: `cat /proc/"$(pgrep -of
'aether-server serve')"/oom_score_adj` prints `-500` or yours. A server
that does not run as root cannot lower it; its journal then has `could not
set the server's OOM score`.

`MemoryLow=1G` makes the kernel reclaim the server's first gigabyte only after
unprotected memory. Memory protection passes down the cgroup tree, so it
protects the server only once `system.slice` holds at least as much; the
commands below set that, and the unit cannot.

An existing install keeps its old unit until you run the command the journal's
unit warning prints ([What an update does not change](#what-an-update-does-not-change)).
To apply the settings now, without a restart, to the server and to the
services it and you depend on:

```sh
sudo systemctl set-property system.slice MemoryLow=1G
sudo systemctl set-property aether-server CPUWeight=10000 IOWeight=10000 MemoryLow=1G
for unit in docker containerd sysbox-fs sysbox-mgr ssh tailscaled; do
  sudo systemctl set-property "$unit" CPUWeight=10000 IOWeight=10000
done
```

`set-property` changes the running unit and keeps the change in
`/etc/systemd/system.control/<unit>.d/`. `sysbox-fs` serves `/proc` inside
every Sysbox container, so the server's commands in sessions wait on it; skip
both `sysbox-*` units without Sysbox. Work docker, containerd and sysbox-fs
do for a container, such as the `/proc` reads sysbox-fs serves, runs at their
raised weight, not the container's. The SSH unit is `sshd` on Fedora and
Arch; skip `tailscaled` without Tailscale. To keep the setting with your other
overrides instead, put the same lines in a drop-in, such as
`sudo systemctl edit docker`, which reloads systemd when you save: under
`[Service]` for a service, under `[Slice]` for `system.slice`.

With `cgroupfs`, systemd does not manage `/aether`, so the slice file does not
apply and the group keeps weight 100 beside `system.slice`; the service weights
order only the services inside `system.slice`. `IOWeight` takes effect only on
a disk whose IO scheduler honors weights, such as `bfq`; NVMe disks often use
`none` (`cat /sys/block/<disk>/queue/scheduler`). `MemoryLow` needs cgroup v2.
systemd 232 and newer know all three directives; an older one logs
`Unknown key name` and ignores them.

## Client files and variables

The `cloudfield` CLI keeps these files on your computer and reads these
variables. `<config dir>` is the directory that holds `config.json`.
`cfd status` prints its path.

| File or variable | What it is |
| --- | --- |
| `config.json` | The server link `cfd link` writes: `$CLOUDFIELD_CONFIG_DIR/aether/config.json` when that variable is set, else `~/.config/aether/config.json` on Linux (honours `$XDG_CONFIG_HOME`), `~/Library/Application Support/aether/config.json` on macOS, `%AppData%\aether\config.json` on Windows. It also lists the linked clones, one per workspace (`repos`). |
| `<config dir>/edge-device-key` | This computer's private key for edge links, created by the first `cfd login`. |
| `<config dir>/edge-tokens.json` | The device token for each edge you signed in to with `cfd login`, and when a [regional relay](edge.md#regional-relays) that edge named last failed. Do not share or commit it. `cfd logout` revokes the token at the edge and deletes it here. |
| `~/.ssh/known_hosts` | Where a link by address, which only links again a server linked that way before, pins the server's host key. A link by server id pins it to the id instead. |
| `~/.ssh/aether_config`, `~/.ssh/aether_known_hosts`, `~/.ssh/cloudfield_known_hosts` | Written by `cfd ssh-config` and `cfd ssh` ([terminal.md](terminal.md)): the `<session>.aether` and `<session>.cloudfield` host block, and the host key, under the name `aether` in `aether_known_hosts` and under `cloudfield` in `cloudfield_known_hosts`. |
| `CLOUDFIELD_CONFIG_DIR` | Replaces the platform config directory above. |
| `CLOUDFIELD_NO_UPDATE_CHECK` | Any non-empty value turns off release checks and the CLI's automatic update, the dashboard's included. |
| `CLOUDFIELD_NO_AUTO_UPDATE` | Any non-empty value stops a CLI its server refuses as too old from [updating itself](#update-a-client), from the dashboard too. |
| `.aether.update.lock` beside the CLI | Held while the CLI is replaced, by hand or by itself, so two updates never do it at once. |
| `CLOUDFIELD_BIN` | Path of the `aether` binary the desktop app starts and `cfd gui build` requires. |

## The client-side sync daemon

The sync daemon keeps a local clone current without `git fetch`: it fetches
session branches as agents commit to them, and in a workspace without a source
mirror it pushes your local base branch to the server. It is optional and runs
once per clone. At each catch-up and branch event it fetches every branch on
the server, whatever its name, into `refs/remotes/<remote>/` with `--prune`:
the remote-tracking ref of a branch the server no longer has, such as a
session branch's name before a rename, is removed.

```sh
cfd daemon install --repo ~/code/myproject
systemctl --user daemon-reload && systemctl --user enable --now aether-daemon
```

`daemon install` writes a user service (a systemd unit, a launchd agent
`com.aether.daemon`, or the Scheduled Task `aether-daemon`) that runs the
binary by path, and prints the command that starts it; the second line is for
Linux. The path is the `cloudfield` on your `PATH` when that file is this
binary or a link to it, else the `aether` on your `PATH` when it is, else the
path the binary started from; on Windows, where `cloudfield` is a
`cloudfield.cmd` wrapper, `aether.exe`. `--server` and
`--server-id` default to the linked server, with its key. Pass
`--server-id <id> --edge-url <edge>` (through the edge) or `--server` only for a
different server. `cfd daemon run` runs in the foreground.
Without `--remote`, the daemon picks the clone's remote when it starts and
prints it: `aether` when the clone has it, wherever it points; else a
`cloudfield` remote whose URL is on the server's address or edge host; else
`aether`. A `cloudfield` remote that points elsewhere, such as your own
upstream, is never used. A `--remote aether` or `--remote cloudfield` the clone lacks falls back
to the remote it picks, with a line saying so.

A workspace's base branch is whatever members push, unless an admin gives it
a source mirror: a read-only repository the server fetches from, with a deploy
key under `mirrors/`. The daemon's base push is then refused
([teams.md](teams.md#source-mirror)).

## Upgrading

Update the server first, then its clients. A server refuses clients older
than itself, and a client newer than its server gains nothing.

### Update the server

A super admin can update from any client or from the dashboard's
**Updates** dialog,
and root can update on the server host:

```sh
cfd server update [--version <tag>]        # from any client, as a super admin
sudo cfd-server update [--version <tag>]   # on the server host
```

Both check the signature, replace `aether-server` and the `aether` beside
it, and restart the service. The old binaries stay as `aether-server.prev` and
`aether.prev`, and the database is copied first when its schema changes. If
the new server does not finish starting, it restores both and records why.
Sessions keep going. An attached terminal's stream ends: the dashboard's
terminals reconnect and `cfd attach` exits. `cfd sync --live`
stops with `cloudfield: event stream lost; stopping sync`.

An update from a client or the dashboard admits no launch, wake or reopen
from the moment it commits until the new server is up
([Automatic updates](#automatic-updates) has the refusal), and waits up to
2 minutes for the ones already starting before it restarts; one still
starting then is cut. `sudo cfd-server update` restarts the service
without that: a launch in flight ends `failed`.

A release's notes, which the assistant reads with `server.update_status`
`notes`, come from GitHub's API without a sign-in, once per release and again
at most hourly after a failed fetch; a dev build or `CLOUDFIELD_NO_UPDATE_CHECK`
fetches none.

When a rollback puts the database copy back, the error it records says so:
`database restored to the copy taken at <time>; everything the server
stored in the <duration> since is lost, including what sessions reported`.

That copy takes the database's size again, until the new server has
started. Both updates check it before they replace or stop anything, and
refuse when it would leave the data filesystem less free than the server's
optional writes must
([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)):

```
v0.8.7-beta.13 migrates the database, and its copy for a rollback (/var/lib/aether/server-update/cloudfield.db.pre-update) does not fit: Cloudfield data filesystem has <n> free bytes and <n> bytes booked by writes under way; the database copy an update rolls back to needs <n> bytes above the <n> kept free (the <n> reserve, <n> for saving session VM memory, 4294967296 that keeps disk cleanup from starting): <n> bytes short. Nothing was replaced or stopped. Free at least <n> bytes there, by deleting sessions you no longer need (cloudfield delete <session-id>), then update again
```

The disk cleanup that runs when space is low stops at that same line, so it
never makes the room for the copy: on a host at that line, free the
database's size yourself.
The server's own update must also fit the copy above what is booked by the
server's writes under way, each at its full size until it ends, so a large
write can refuse the copy until it ends. When the copy would fit with
nothing booked, the refusal ends `Nothing has to be freed for it now:
writes under way have booked the room, and what they write may still leave
too little free once they end; update again then` instead
of naming bytes to free. A scheduled update refused that way stays
scheduled, and its refusal ends `the server tries again by itself`: the
next try is no sooner than 5 minutes later, doubling up to an hour with each
attempt at that pending update taken back since the server started, as after a
session that was starting. Each such try shows the update as scheduled
again, with the refusal as the reason, and logs it at `INFO`. When bytes
must be freed, the number named is the least that makes room: with writes
under way, what they have booked must be free too until they end. A
scheduled update whose copy needs space freed is tried again at the next 2
polls that would apply it (`--poll-interval`, 30 seconds by default): under
the `idle` rule those that find the server idle, under `available` those
that find no session starting. Refused a third time, it records the refusal
as the reason it failed, and the server tries the release again only when
you ask it to.

`sudo cfd-server update` runs outside the server and sees none of
its bookings: its first check reads `0 bytes booked by writes under way`
whatever the server is writing. So it checks the room again once the server
has stopped, against the free space those writes left. A save of a session
VM's memory that was under way can still be writing then, since each VM
runs in its own systemd unit, and the second check does not count what it
has yet to write. A copy that no longer fits is not made, and the previous
server is started again:

```
v0.8.7-beta.13 migrates the database, and its copy for a rollback (/var/lib/aether/server-update/cloudfield.db.pre-update) does not fit: Cloudfield data filesystem has <n> free bytes and 0 bytes booked by writes under way; the database copy an update rolls back to needs <n> bytes above the <n> kept free (the <n> reserve, <n> for saving session VM memory, 4294967296 that keeps disk cleanup from starting): <n> bytes short. The room was taken after the first check, and no copy was made. Free at least <n> bytes there, by deleting sessions you no longer need (cloudfield delete <session-id>), then update again
```

`sudo cfd-server update` prints each step as it runs, with how long it
took. The database copy appears only when the release changes the schema, and
the wait at the end lasts until the new server has reconnected every open
session:

```
cfd-server v0.8.7-beta.12 -> v0.8.7-beta.13
https://github.com/3xDevOps/cloudfield/releases/tag/v0.8.7-beta.13
checking and downloading the release ... done in 4.12s
stopping cfd-server; sessions keep running ... done in 2.31s
copying the 9.1 GB database to /var/lib/aether/server-update/cloudfield.db.pre-update so a failed start can roll back ... done in 21.43s
starting cfd-server ... done in 120ms
waiting for cfd-server v0.8.7-beta.13 to reconnect its sessions and finish starting; sudo journalctl -u aether-server -f shows each session
cfd-server         v0.8.7-beta.12 -> v0.8.7-beta.13  restarted in 1m12s (pid 1234 -> 5678)
aether             /usr/local/bin/aether  v0.8.7-beta.13
```

With `session-runtime vm`, `sudo cfd-server update` has the new binary run
`cfd-server vm install` before the restart, and prints its steps, so new VMs
boot the release's Cloud Hypervisor and guest kernel; Ctrl-C during that step
undoes the update. Running VMs keep theirs,
and their helper disk, until they stop. A VM saved to disk wakes on the Cloud
Hypervisor in place at its wake, and an older one may not load what a newer
one saved: v54.1 exits on a VM saved by v55.0 with
`Error deserialising: trailing characters`. After a rollback across such a
change, each VM that the newer Cloud Hypervisor ran since the update fails
its next restore from disk, and its session
starts again from its disk without its processes
([failure-handling.md](failure-handling.md#sessions-in-vms)). Before it starts any VM, a server started by its systemd unit also
runs the `/dev/kvm` check and then puts
its release's Cloud Hypervisor and kernel in place, downloading the kernel only
when the one there came from another release. That covers an update from a
client or the dashboard, and a rollback. If it cannot during an update's first
start, the update rolls back with the old Cloud Hypervisor still in place; on
any other start the server logs the error and keeps serving. `CLOUDFIELD_NO_UPDATE_CHECK=1` turns that check off.
The same start checks that the data directory is on XFS with reflink
([Hosts for VM sessions](#hosts-for-vm-sessions)), which
`CLOUDFIELD_NO_UPDATE_CHECK` does not turn off: an update on any other
filesystem rolls back with the check's error, so
[move the data directory](#moving-the-data-directory-to-xfs) first.

A release that wakes VMs by mapping their saved memory keeps one saved
state per VM, in the same `snapshot` directory older releases read, so a
rollback from it still finds every sleeping VM's newest state. The older
release wakes such a VM by loading all of its saved memory, and each later
sleep of that VM writes all of the guest's memory, not only what it holds,
until the session next starts from its disks.

The nightly releases `v0.10.0-nightly.6` to `v0.10.0-nightly.9` paused an
idle session VM in memory in an older way, which this release does not keep
([Sessions in VMs](failure-handling.md#sessions-in-vms)). The first start
after an update from one of them saves each VM still paused that way whose
memory fits on the data disk, while it reconnects sessions, 4 at a time. A
VM with a checkout disk first writes its dirty data and waits up to 40
seconds for the host to get its page cache back, so that update's wait at
the end is longer. A wake then restores the VM from disk, mapping its
saved memory, where a paused
VM only resumed.

Those saves are part of the first start, which has 5 minutes from
migrating the database to finish. An update that cannot finish them in
that time rolls back, and `cfd server update --status` gives
`<version> did not finish its boot within 5m0s of migrating the database`.

Once this release has saved such a VM, a downgrade to `v0.10.0-nightly.5`
or earlier wakes it with its processes still frozen.

A VM fits when its memory leaves the data disk its reserve above what is
booked by writes under way, the rule the memory guard saves by
([Recover from memory pressure](failure-handling.md#recover-from-memory-pressure)).
One that does not fit stays paused and holds its memory, as does one whose
memory the server cannot read or whose data disk it cannot measure. The
server log names one that does not fit twice:

```
scheduler: memory guard: skip a session VM run=<id> memory=<bytes> error="scheduler: no room on disk to save the VM's memory: Cloudfield data filesystem has <n> free bytes and <n> bytes booked by writes under way; a memory save needs <n> bytes above the <n> kept free (the <n> reserve): <n> bytes short"
scheduler: save a sleeping session's VM; it stays running run=<id> error="its memory is unknown or does not fit on the data disk; the memory guard saves it once it fits and the host is short of memory, and a wake resumes it"
```

A VM whose memory is unknown gets the second line only. When the data disk
cannot be measured, the first line's error ends `disk: measure Cloudfield
data filesystem: <error>`.

`sudo cfd-server status` counts it under `asleep in memory`
([failure-handling.md](failure-handling.md#what-the-server-did-for-want-of-memory-or-disk)).
The dashboard and `cfd sessions <session-id>` word it as saved to
disk with every process, as they do a saved VM, until the memory guard
saves it. A wake resumes it without a restore. The memory guard saves it
once the host is short of memory and the disk has room
([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)).

The
[capacity counters](failure-handling.md#what-the-server-did-for-want-of-memory-or-disk)
no longer write rows with the `op` `paused`; stored ones stay for their 90
days. Timeline rows of past sleeps that only paused a VM now read
`Asleep: saved to disk with every process`.

`cfd server update --when idle` waits until no session is working, no terminal
is attached and no SSH connection into a session is open; `--cancel` clears that
pending update. `--allow-downgrade` allows an older release, `--yes` skips the
confirmation, and `--status`, which any member can run, shows the versions,
any pending update and the last update's outcome and error.

The server refuses a release missing any client binary or the Android app,
and names the asset. `sudo cfd-server update` needs an `aether-server`
systemd unit that runs as root, and `cfd server update` refuses when the
server cannot replace its own binary. On such hosts, run `sudo aether update`
and restart the server yourself.

After a rollback, `sudo journalctl -u aether-server -u cloudfield-server -n 50`
shows why: the journal files it under the real unit's name. If the new binary
cannot start far enough to roll back, restore the old one by hand. Stop the
server and read the swap record:

```sh
sudo systemctl stop aether-server
sudo cat /var/lib/aether/server-update/swap.json
```

The record is `server-update/swap.json` in the data directory: replace
`/var/lib/aether` if you set another `data-dir`. Its `binaries` are the real files the update replaced; each previous one is
beside it as `<path>.prev`. Where they are `/usr/local/bin/aether-server`
and `/usr/local/bin/aether`, as a release installs them:

```sh
sudo mv /usr/local/bin/aether-server.prev /usr/local/bin/aether-server
sudo mv /usr/local/bin/aether.prev /usr/local/bin/aether
```

Where they are `/usr/local/bin/cloudfield-server` and
`/usr/local/bin/cloudfield`, on a host whose real files carry the
Cloudfield names:

```sh
sudo mv /usr/local/bin/cloudfield-server.prev /usr/local/bin/cloudfield-server
sudo mv /usr/local/bin/cloudfield.prev /usr/local/bin/cloudfield
```

Put the database back too only if the swap record shows a `snapshot` and
that file exists. `<database>` and `<snapshot>` are the `database` and
`snapshot` paths it shows. `<database>` may be a link, such as `aether.db`
pointing at `cloudfield.db`; the snapshot goes onto the file it reaches,
and the link stays. First resolve it:

```sh
sudo ls -l <database>
db=$(sudo readlink -e <database>) && echo "$db"
```

If `ls` finds no such file, set `db=<database>`. If it shows a link and
`readlink` prints nothing, stop: the link reaches nothing or itself.
Otherwise check that the snapshot and the database's directory are on the
same filesystem, so that `mv` renames instead of copying:

```sh
sudo stat -c %d <snapshot> "$(dirname "$db")"
```

If the numbers differ, copy the snapshot to a new file in the database's
directory, so the later `mv` is one rename, and go on only if the copy and
the compare succeed. `mktemp` makes a file that does not exist yet, and
`--preserve=mode,ownership` gives the copy the snapshot's mode and owner:

```sh
tmp=$(sudo mktemp -p "$(dirname "$db")" restore.XXXXXX) && sudo cp --preserve=mode,ownership <snapshot> "$tmp" && sudo cmp <snapshot> "$tmp"
```

If any of these fails, run `sudo rm -f "$tmp"` and stop: the database and
the snapshot are untouched. Then remove the write-ahead files and rename the
copy onto the database:

```sh
sudo rm -f <database>-wal <database>-shm "$db-wal" "$db-shm"
sudo mv "$tmp" "$db" && sudo chmod 600 "$db"
```

If that `mv` fails, the snapshot is still intact at `<snapshot>`: run
`sudo rm -f "$tmp"`, fix what the error names, and run these steps again
from `mktemp`.

If the numbers match, rename the snapshot itself:

```sh
sudo rm -f <database>-wal <database>-shm "$db-wal" "$db-shm"
sudo mv <snapshot> "$db" && sudo chmod 600 "$db"
```

If `mv` fails, the snapshot is still at `<snapshot>`: leave the server
stopped, fix what the error names, and run these two lines again.
`chmod 600` gives the database the mode the server creates it with; a
snapshot an earlier release took can be `0644`.

Then start the old binary:

```sh
sudo systemctl start aether-server
```

### Release channel

Cloudfield ships three release channels. A channel takes its own releases and
those of every channel above it in stability:

| Channel | Takes | Where its releases come from |
| --- | --- | --- |
| `stable` | stable releases | an admin promotes a beta |
| `beta` | beta and stable | an admin promotes a nightly |
| `nightly` | all three | the newest `main` commit whose CI is green |

The tag shows the channel (`v0.9.0-nightly.12`, `v0.9.0-beta.2`, `v0.9.0`),
and the signed manifest carries it too ([Verified
releases](#verified-releases)). Nightly builds come straight from `main`:
breaking changes arrive when they merge, and a nightly can contain a
security issue that a later build fixes. Run `nightly` only to develop
Cloudfield. A promotion rebuilds the same commit under the new tag and keeps its
build number, so a nightly and the beta promoted from it are the same code.

A server follows one channel, the `release_channel` setting. Its release
check, `cfd server update` and `sudo cfd-server update` with no
`--version` take the newest release on that channel, read from the
channel's signed pointer ([Verified releases](#verified-releases)). A server
that existed before channels follows `beta`. A new server chooses at its
release checks: `stable` when `stable.json` is published and verifies, `beta`
once `stable.json` itself (not its signature) has answered 404 at two checks
in a row, so one 404 while the asset is replaced does not decide it. Until
then, and on any other answer, such as on a first boot without network, the
server follows `beta` and `server.update_status` reports `channel_pending`.

Any member sees the channel: `server.update_status` carries it. Only a super
admin changes it, in the dashboard's **Settings → Server → Release channel**
(Stable, Beta and Nightly, with the confirmations below) or as root on the
host:

```sh
sudo cfd-server update --channel beta          # prints what changes
sudo cfd-server update --channel beta --yes    # saves it
```

Without `--yes` it prints the confirmation and changes nothing. A plain
`sudo cfd-server update` only reads the channel, following `beta` while
the server has not chosen. Saving installs nothing: the server checks the
new channel at its next release check, and `sudo cfd-server update`
installs what it finds.

A server never installs a lower build because its channel changed. Moving
to nightly asks first (`cfd-server update --channel nightly` prints the
same text):

```
Switch to nightly builds?

Not recommended unless you are developing Cloudfield.

- Nightly builds come from Cloudfield's main branch. Breaking changes
  arrive as soon as they merge.
- A nightly build may contain security issues that a later build fixes.
- You cannot go back right away. This server stays on its nightly build
  until the channel you return to catches up with it.
```

Leaving `nightly` for a channel below its build, the server stays on its
build until that channel reaches it, then updates as usual:

```
Switch to beta?

This server runs v0.9.0-nightly.12 (build 412). Beta is at v0.9.0-beta.1 (build 380). The server stays on its current build until beta reaches build 412, then updates as usual. It never installs an older build.
```

Meanwhile `server.update_status` reports `channel_wait`, and `sudo
cfd-server update` prints
`cfd-server v0.9.0-nightly.12 (build 412) stays on its build until beta reaches it: beta is at v0.9.0-beta.1 (build 380)`.
The same build under the lower channel's tag installs. Each channel keeps
its own pointer mark in `server-update/check.json`, so switching away and
back never lets an older pointer in.

A pending update waiting for an idle moment applies only a release the
server's channel takes. `--when idle` refuses any other with the message
below; the dashboard's switch retires a pending one, recording it as failed
with the reason, and one left pending after a switch on the host fails at
the idle moment. When the switch cannot fetch a pending update's manifest to
check it, the update stays pending (`kept`, with `kept_error` giving the
fetch error) and is refused at its idle moment if the new channel does not
take it. `--when now` installs any release.

```
release preflight failed: the server no longer takes this update: v0.9.0-nightly.13 is a nightly release, which an install on beta does not take; update with --when now to install it anyway
```

Clients follow their server. `cfd update` and the desktop app take the
release of the channel their default linked server follows, and by default
never one above that server; a member who cannot update the server, or
`--force`, can ([Update a client](#update-a-client)). The Android app in
Cloudfield Edge mode offers the server's release; in Tailscale mode its bundled
CLI follows its own `config.json`, and `stable` when it has none
([Android app](#android-app)).

### Automatic updates

A super admin chooses when the server applies a release by itself:

| Setting | `--auto` | What the server does with a release its channel offers: a build above the running one, or the same build promoted to its channel |
| --- | --- | --- |
| Off (default) | `off` | Never applies it. It prompts its super admins, once per release. |
| When the server is idle | `idle` | Schedules it as `cfd server update --when idle` would, and applies it once no session is working, no terminal is attached and no SSH connection into a session is open. |
| As soon as a release is out | `available` | Schedules it and applies it whatever is running, waiting only for sessions that are still starting. |

```sh
cfd server update --auto idle
```

The dashboard has the same choice in **Settings › Server › Release
channel › Automatic updates**. `server.update_status`
carries it as `auto_update`, and `cfd server update --status` prints
`automatic updates  off`.

With automatic updates Off the server checks for a release every 6
hours. With `idle` or `available` it also reads its channel's signed
pointer (`<channel>.json` and its `.sig` on the `channels` release) every
5 minutes, plus or minus 10%, starting right after the server starts, and runs the full check as soon as the pointer
names a build above the one the last check accepted. A release is then
found within about 5½ minutes of its pointer being published. Each look is
two small downloads from the release host, about 576 a day per server.
A failed check is retried after 5 minutes, doubling up to 6 hours, on
every setting; looks pause until a check succeeds again.

**Off.** The check's result is a prompt: *Server update to <tag> is
available (automatic updates are off)* in every workspace's timeline,
*Server update available* at the foot of a super admin's dashboard
sidebar, whose **Update** opens **Update now** and **Update when idle**,
`prompt` in `server.update_status`, and in `--status`:

```
v0.11.1 is out and automatic updates are off. a super admin applies it with:
  cloudfield server update --version v0.11.1
  cloudfield server update --version v0.11.1 --when idle
```

A server that cannot replace its own binaries, such as the unprivileged
install, records no prompt: `--status` and the dashboard still show the
release, with the commands to run on the host.

A release prompts once. The prompt stays until that release is applied,
a newer one replaces it, an update to it fails, or it is declined (below):
by a rollback, or by cancelling an update scheduled for it. A prompt has
no cancel of its own. Members who are not super admins get no sidebar prompt and no notification.

**As soon as a release is out.** An update stops the server process and
starts the new one; the previous version does not stay up meanwhile. Under
the shipped unit that is the stop, systemd's 5-second `RestartSec`, and the
time the new server takes to reconnect its sessions. During it:

- Enhanced and Background agents keep working in their sandboxes; an
  Enhanced turn keeps streaming once the server is back. The exception is
  an agent the new server cannot reattach to, such as one in a sandbox
  from before agent keepers. An Enhanced one has its turn interrupted and
  its open permission requests dropped, and the session shows **Agent
  restarted**
  ([enhanced-sessions.md](enhanced-sessions.md#restarts-and-failures)); a
  Background one can get its task sent again to a new session. A message
  sent in the instant of the stop can end **Turn interrupted**: send it
  again.
- An attached terminal's stream ends. The dashboard's terminals reconnect;
  `cfd attach` exits. The agent in it keeps running.
- An SSH connection into a session is cut with `client_loop: send
  disconnect: Broken pipe`, and what ran in it is gone. `cfd sync`
  stops with `cloudfield: event stream lost; stopping sync`.
- The server waits for launches it has admitted, since a restart fails
  them, as it does for a wake or a reopen under way, and looks again once
  the release has downloaded. When one is starting then, the update is put
  back and tried again 5 minutes later, doubling up to an hour with each
  attempt at that pending update put back since the server started; the
  server logs `serverupdate: binaries put back` at `INFO` with the time it
  tries again. A member's new request for the same release starts with no
  pause. The boot of a stopped VM to save an ending session's work is a
  start too. At a poll where a scheduled update applies, the server starts
  no further end of a kept sandbox and no
  [release of an idle session's sandbox](failure-handling.md#idle-release);
  those go on after the restart.
  From that look until the new server is up, nothing is admitted: a
  launch, wake or reopen that arrives is refused with `scheduler: the
  server is restarting for an update, so nothing starts until it is back;
  try again in a minute`. A launch that may
  [wait for room](failure-handling.md#a-launch-that-waits-for-room) is
  kept instead and starts on the updated server. It is kept once its base
  is captured: a caller whose connection the restart closes first sends
  it again.
- Every app and CLI older than the new server is refused until it updates
  ([Update a client](#update-a-client)).
- A release that does not start is rolled back, which is up to three
  stops, and is not tried again. When that release changed the database,
  the rollback puts back the copy taken as the update began: everything
  the server stored since, including what sessions reported while the
  release tried to start, is lost. The release has 5 minutes from its first
  migration to finish starting; the rollback's error gives the copy's time and how long ago
  that was.

On the nightly channel a scheduled release is published at most about
every hour, and the server finds each within about 5 minutes, so this
setting restarts it up to about once an hour, and more when a nightly is
built by hand or a release is rolled back.

`server.update_status` marks a pending update the server scheduled
`by_server` with the `rule` it applies under, `idle` or `available`; `last`
carries the `rule` of the previous one, and the timeline names `server` as
the actor and the same `rule`. A member's own `--when idle` update always
waits for an idle server.

**Upgrading from a release where every server updated itself when idle.**
The setting starts at Off. Until a super admin chooses, `--status` prints
`automatic updates are now a choice and are off: a server that updated
itself when idle no longer does.` with the command that chooses, and the
dashboard shows a super admin *Auto-updates are now off* with the three
choices. An update the server had scheduled itself is
cancelled by the upgrade, the note says so, and the next check prompts for
that release when it is still above the running build. The change itself leaves a member's scheduled update alone.

The server schedules nothing, and prompts for nothing, when:

- It has not chosen its channel yet, it runs a build from source (a version
  past a tag, or dirty), or it runs a release from before channels, which has
  no signed build. `server.update_status` still offers the release; a server
  on `v0.8.7-beta.N` shows the update and stays until a super admin runs
  `cfd server update` or `sudo cfd-server update`. Self-applying starts
  once it runs `v0.8.7`, build 1.
- The release is from before channels, has no signed build, or fails the
  update preflight. `schedule_error` in `server.update_status` says why the
  server last failed to schedule the newest release; it retries on a backoff
  from 5 minutes, and declines the release after 3 failures in a row.
- A member's update is already pending. The server never replaces it.
- The release's build is not above a declined one (below).

See it with any member's `cfd server update --status`. It prints the
server's version, the latest release on its channel, `update available`,
when the check ran and why it failed, and the phase of the current update.
A server-scheduled update shows as `pending update: <tag>, requested by
server at <time> (automatic updates: idle)`, and `waiting: 1 session is
still working`, or `waiting: 1 session is still starting` under
`available`, says what holds it; after the server took an attempt back, for
a starting session or for room that writes under way have booked, it adds
`the server took the last attempt back and tries again no earlier than
<time>`, for a
member's update too. `last attempt:` gives the outcome and error of the previous update. The
channel, `channel_wait`, `declined`, `decline_note` and `schedule_error` are
in `server.update_status` ([local-gateway.md](local-gateway.md)), which the
dashboard's Settings reads; `--status` does not print them.

Turn it off with `CLOUDFIELD_NO_UPDATE_CHECK=1` (any non-empty value) in
`/etc/aether/aether-server.env`, then restart the server. That stops the
release check on every setting: the server finds no release, so it prompts
for none and schedules none, and one it scheduled earlier does not apply.
A member's scheduled update still applies.

A server never schedules again a build a super admin turned down. Each of
these records that build as declined in the database: `--cancel`, an update
with `--allow-downgrade`, an update that failed (after 3 tries for a network
error or a database copy with no room), and a server-scheduled update whose new binary failed its start and
rolled back. The server then schedules only a build above the declined one,
so a rollback holds until a newer build ships. A super admin's own
`cfd server update` ignores the mark, and so does `--version`. Recording
comes first: a cancel or rollback whose mark cannot be saved is refused with
the error. A cancel whose release's build cannot be read from its signed
manifest still cancels, and says in `not_declined` (`decline_note` in
`server.update_status`) that the server may schedule it again.

A cancel is refused once an update is past the point of no return, from the
start of `--when now` and once a scheduled update has downloaded, and a new
update is refused meanwhile:

```
a server update is already being applied: v0.9.0-nightly.13 is applying now and can no longer be cancelled
```

An update whose download could not be undone refuses the next one until
`cloudfield-server` restarts and puts the previous binaries back. `--when idle`
cannot go with `--allow-downgrade`; the CLI refuses with `cloudfield server
update: --allow-downgrade applies now only; drop --when idle`. A release that is not above the running build is refused
without `--allow-downgrade`:

```
refusing to downgrade: v0.9.0-nightly.12 (build 412) is older than the running v0.9.0-nightly.13 (build 413); pass --allow-downgrade (allow_downgrade) to install it anyway
```

The same build on the same channel reads `is the same build as the running`
instead. `--allow-downgrade` never crosses a database schema: a release whose
schema is below the database's fails with `this database is at schema <n> and
<tag> only knows schema <m>; it could not open it`.

A release from before the VM records moved out of each VM's directory
([security](security.md#the-agent-container)) reads `vm.json`
there, which this release keeps current. After updating forward again, a VM
that existed before the downgrade keeps the record this release last wrote,
so what the earlier release changed is lost: a VM it put to sleep starts
from its disks, and a VM it booted is seen as it was before the downgrade.

A downgrade to a release from before GitHub sign-in is in [Upgrading to
GitHub sign-in](#upgrading-to-github-sign-in).

### Update a client

```sh
cfd update
```

It installs the newest release on the channel its default linked server
follows (the top-level fields of `config.json`; `gui_server` does not decide)
when that is newer, after checking its signature, then rebuilds the desktop app if one is installed (`--no-app` skips
that). `--version <tag>` picks a release, and `--check`, with `--json` for a
script, only reports whether a newer one exists. When this CLI is behind its
server, it installs the server's release instead. When the server is behind
and you are a super admin, it refuses unless you pass `--force`:

```
cloudfield: update the server first: cloudfield server update (the server runs v0.8.0 and this installs v0.9.0; --force skips this check)
```

It never asks for privileges. A CLI in a directory you cannot write, such as
`/usr/local/bin`, fails before anything downloads with
``/usr/local/bin is not writable by this user; re-run as `sudo cfd update` ``.
`sudo` resets `HOME`, so `sudo cfd update` cannot see your link; pass the
server's version (from `cfd server update --status`) with `--version`. On a
server host it also replaces `aether-server` and prints the restart to run;
with a root unit, `sudo cfd update` runs `sudo cfd-server update`.

A command the server refuses because the CLI is older than it updates the CLI
by itself: it installs the server's release with the same checks, starts the
downloaded file once to prove it runs, replaces the CLI and runs your command
again. It leaves the desktop app as it is. You see one more line on stderr:

```
cfd: updated v0.11.0-nightly.226 to v0.11.0-nightly.227
```

It does so only for a CLI file you own, in a directory you own, when only you
and root can write that directory and every one above it; on Windows, for one under `%LOCALAPPDATA%`.
Where new directories are group-writable (umask 002), run `chmod go-w ~/.local/bin`,
and the same for `~/.local` if the reason names it. On Linux, an access list
(`getfacl ~/.local` shows it) that gives others read or traverse only, as many
desktops set on home folders, does not stop the update while the list's mask
does not allow write; the folder's owner clears a mask that does with
`chmod g-w <folder>`. A list that gives anyone but you and root write stops it,
as does a default list that would on new files, or a list the CLI cannot read. On a Mac, the access list
home folders carry by default (`group:everyone deny delete`) does not stop the update, nor does another list of plain
`deny` entries; an `allow` or `inherited` entry does (`ls -lde ~` shows them). A folder
with extended attributes (the `@` mark in `ls -l`), for example one with a Finder tag, keeps the prompt for now. The server's release must also be
one the CLI's own channel takes: a `stable` CLI linked to a `nightly` server
keeps the prompt. When the update fails or is not allowed,
or the new CLI cannot start, you keep the CLI you had, and the reason comes before the refusal:

```
cfd: automatic update failed: <reason>
```

A command that had already read its standard input, such as
`cfd session --agent claude - < task.txt`, is not run again. It exits 1 with:

```
cfd: updated to v0.11.0-nightly.227; run the command again
```

The CLI prints only the refusal, as before, when the server had already
answered part of the command, after a link by claim code, join link or
`--from-edge`, on a computer with `aether-server` beside the CLI, for a build
whose version is not a release tag, and when automatic updates are off. `cfd update --auto off` saves
that in `config.json`, `cfd update --auto on` turns them on again, and
`cfd update --check` says which it is. `CLOUDFIELD_NO_AUTO_UPDATE=1` turns them
off for one shell or script. `cfd forward` never updates the CLI.

When the server refuses the desktop app or `cfd gui` as too old, and the CLI
may update itself as above, the dashboard updates without a click. The desktop
app then restarts by itself once nothing you typed or attached is unsent;
**Restart now** does not wait. For `cfd gui` in a browser, start it again
yourself. A release that failed this way waits for **Update now**. Turn it off
with **Settings > This computer > Update automatically** or
`cfd update --auto off`.

The dashboard's **Update now** runs the same update and relaunches the app.
For a CLI in a directory you cannot write, macOS asks once for an administrator
password (a dialog titled `osascript`); Linux shows `sudo cloudfield update`, or `sudo aether update` where no `cloudfield` runs this binary.

A running sync daemon restarts onto the new binary within about a minute.
One from `v0.7.0-alpha.12` or older needs one restart by hand:
`systemctl --user restart aether-daemon` (macOS:
`launchctl kickstart -k gui/$(id -u)/com.aether.daemon`; Windows:
`schtasks /End /TN aether-daemon`, then `schtasks /Run /TN aether-daemon`).
With no linked server, or one that does not answer and was never read, the
CLI and the desktop app follow `stable`, and `beta` until the first `stable.json`
exists. A running desktop gateway keeps the last channel it read while the server is down; a one-shot `cfd update` does not, and checks stable then. Each channel's
pointer mark is in `update.json` beside `config.json`.
`CLOUDFIELD_NO_UPDATE_CHECK=1` turns off release checks in the CLI and dashboard, and the CLI's automatic update.

### What an update does not change

- `/etc/aether/`, and a browser image pinned with `browser-image`. Without a
  pin, a server removes the `aether-browser` and `cloudfield-browser` tags of earlier releases that it
  no longer uses: from Docker those it created a browser companion from
  since its upgrade to a version that lists browser tags, and
  with `session-runtime vm` also those in its own image store
  ([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)).
- The systemd unit. When the release ships a different one, the journal warns
  with the command that applies it:
  `sudo cloudfield-server install --sysbox=false && sudo systemctl daemon-reload && sudo systemctl restart cloudfield-server`.
  When only `aether.slice` is missing or differs, and a local Docker uses the
  systemd cgroup driver, the warning leaves out the restart ([Keep the server reachable under load](#keep-the-server-reachable-under-load)).
  Keep your own changes in a drop-in (`sudo systemctl edit aether-server`).
- Sysbox's settings: rerun `sudo cfd-server sysbox install`. With
  containers running, it prints `sudo systemctl restart sysbox` for later.
- An open member environment, which keeps its image until it is stopped and
  reopened ([environments.md](environments.md#the-standard-image)).
- A session's open **Browser** tab, which keeps its image until you stop and reopen
  the session. A browser action it lacks fails with an error that says so.

### When the server refuses an older client

A server refuses any client older than itself. The CLI prints this and exits 1:

```
aether: rpc error -32005: this client is v0.7.0-alpha.11 and the server runs <version>; update this client first: run `aether update` (desktop or Android: Update in the app; an Android app without it: install the latest aether-android.apk), then retry
```

For a client from v0.8.7-beta.15 on, the refusal names `cloudfield update`,
then `aether update` if `cloudfield` is not found: an older updater, or
`install.sh` before v0.9.0-beta.3, leaves such a client with only `aether`.
An older client, which has no `cloudfield` command, is told `aether update`
alone. A server from before this wording, such as v0.10.0, says
`this aether is` in place of `this client is`. `cfd link` and `cfd status`
find the refusal themselves and name
the update command by the CLI's own name, as the table above says. Run the command, or **Update now** on the dashboard's update screen,
then retry; both install the server's release. Updating and git fetch and push keep
working meanwhile. Rerun a refused `cfd link --repo` afterwards to set the
git remote. Development builds (`dev` or a bare commit) are never refused.

### Upgrading from v0.10.0

A v0.10.0 server applies new releases by itself, on every channel, but not
v0.11.0: nobody there was asked, and the update cannot be undone. Unless a
person started the update, v0.11.0 puts v0.10.0 back at its first start,
before it opens the database, and `cloudfield server update --status` reads
`rolled_back`, with an error that says it `waits for a person to start the
update`. The server is away for the length of a restart. It tries again
when a newer release comes out, so on the nightly channel up to a few times a
day. Before you start the update:

1. Check that `uname -r` shows Linux 5.14 or newer, or 6.8 or newer with
   `session-runtime vm`.
2. Everyone needs a GitHub account. Members who sign in with an SSH key are
   locked out until you [link theirs](#upgrading-to-github-sign-in).
3. While v0.10.0 still runs, copy out the files git ignores, such as `.env`,
   that you still need. Open a
   [closed session](#upgrading-to-sandboxes-removed-at-a-sessions-end) with
   **Relaunch** or `cloudfield reopen <session-id>`, and wake
   [sessions asleep for more than two days](#upgrading-to-sandboxes-released-after-48-hours-without-use).
   Their work is saved to their branches; those files are not.
4. With `session-runtime vm`, [move the data directory to XFS](#moving-the-data-directory-to-xfs),
   but stop before that section's last step, which updates the server: back up
   first. On another filesystem the update stops with the reason and v0.10.0
   goes on.
5. Stop the server with `sudo systemctl stop aether-server` and back up
   [the data directory](#what-lives-in-the-data-directory) and `/etc/aether`.
   v0.10.0 cannot open the database afterwards. Start the server again.

Then update, on the server:

```sh
sudo cloudfield-server update
```

Do not upgrade by rerunning the install script. It replaces the program first,
so the server restarts on v0.11.0 without the copy of the database that lets a
failed first start go back to v0.10.0.

### Upgrading to GitHub sign-in

Releases before GitHub sign-in let people in by SSH key, invite code or
Tailscale login. From this release every member signs in with GitHub through
the [edge](edge.md). After updating the server:

- **Joining.** An admin invites a GitHub account (`cfd invite --github
  <login>`, or **Invite member** on **Members**). The person signs in with
  GitHub and joins, then reaches the server from every device they sign in
  on, with no device approval; each new computer links the server once. The
  invite link works too, and some joins need it, such as an account whose
  member was removed ([Join the server](teams.md#join-the-server)).
- **Members with only an SSH key** can no longer sign in. **Members who
  joined by a Tailscale login** keep signing in by it while `tailnet-sign-in`
  is on; a later release will require a GitHub account. The server logs both
  at every start (`sudo journalctl -u aether-server` shows them), and once
  the edge is on `sudo cfd-server edge status` lists them under `cannot sign
  in` and `sign in by a tailnet login alone`. Attach a GitHub account to each,
  which keeps their member, sessions and workspaces:

  ```sh
  sudo cfd-server member link <member-id> --github <login>   # on the server, no sign-in needed
  cfd member link --github <login> --member <member-id>      # a super admin, from any sign-in
  cfd member link --github <login>                           # a member with a tailnet login, for themselves
  ```

  Each prints a join link valid for 7 days, which the member opens while
  signed in to GitHub as `<login>` ([Link or merge
  sign-ins](teams.md#link-or-merge-sign-ins)). This needs the edge on and the
  server claimed. On a server with `edge-url` empty, such as one a team ran
  on Tailscale alone, turn the edge on and claim the server for an existing
  admin, who runs the `cfd link --claim <code>` the last line prints:

  ```sh
  sudo cfd-server config set edge-url https://edge.cloudfield.ai
  sudo systemctl restart cloudfield-server
  sudo cfd-server edge claim-code --admin <member-id>
  ```

- **Pending members**, whom a Tailscale login left waiting for approval, are
  deleted when they own nothing. One that owns a session, a schedule, a
  workspace or a grant is kept, logged at start and, once the edge is on,
  listed by `edge status` under `never admitted`; a GitHub account linked to
  it admits it.
- **Invite codes are gone.** Nothing reads `<data-dir>/invites/`; delete it. A
  client that still offers an SSH key or an invite code is refused with:

  ```
  this server signs people in with GitHub, not SSH keys or invite codes: run `cloudfield login`, then `cloudfield link '<invite link>'` with the link an admin sends you
  ```

  Update that client, then sign in with `cfd login`.
- **Device approval is gone**, with `cfd member approve` and `cfd device
  approve`. The upgrade admits every device a member's account left waiting,
  including one an admin held back on purpose: revoke those with `sudo
  cfd-server device review`.
- **Retired options.** `edge-access`, `tailnet-require-key` and
  `tailnet-auto-join` are gone. A config file or a systemd unit's `ExecStart`
  that sets one still starts the server, which names it as ignored in its
  log. `tailnet-require-key`, when on, reads as `tailnet-sign-in = false`,
  and the next `cfd-server config set`, or Enter through `cfd-server setup
  --force`, writes that to the config file. On `ExecStart`, replace
  `--tailnet-require-key` with `--tailnet-sign-in=false`: deleting it alone
  turns tailnet sign-in on, its default.

A downgrade to a release from before GitHub sign-in signs people in by SSH
key and invite code again: every member key the database still holds, and
every unexpired code in `<data-dir>/invites/`. Delete that directory before
such a downgrade. That release also does not start where `tailnet-sign-in` is
set; [networking.md](networking.md#what-an-attacker-can-and-cannot-do) says
what to edit in the config file and the unit first.

### Upgrading to sandboxes removed at a session's end

Releases before this one kept a closed session's container or VM for up to
30 days, and its checkout for 72 hours, so **Resume** could reopen it in
place. From this release a session's end saves its work to its branch and
removes the sandbox; a checkout goes with it once its branch holds all of
its work, and is kept otherwise
([What stays after a session ends](failure-handling.md#what-stays-after-a-session-ends)).
**Resume** builds a new sandbox on the branch.

- **The first start.** The migration drops what an ended session's reason
  said about a kept sandbox: `closed; retained container` and `retained
  container expired`, for example, both read `closed`. Nothing on disk
  changes. The server then logs, once, how many sandboxes and checkouts
  ended sessions left:
  `scheduler: recovery: ended sessions left sandboxes and checkouts; ...`
  with `sandboxes=`, `vms=`, `containers=` and `checkouts=`. It removes no
  sandbox of an ended session before it is ready, so an update whose server
  does not finish starting, and is rolled back, has removed none.
- **Kept sandboxes.** Once ready, the server takes up each kept sandbox as an end
  that waits: it commits and publishes what changed since the close, checks
  for work a commit cannot carry, captures evidence, removes the sandbox and
  deletes the checkout where its branch holds everything. A kept VM is booted
  for this, without its agent. Sandboxes go one at a time, at most one
  per poll, VMs largest on disk first, containers by when their sessions
  started, and a close or kill a person asks for goes ahead of them, so a
  server that kept many takes hours. None starts at a poll
  where a [scheduled update](#automatic-updates) applies; the updated
  server goes on with them. Below the growth line plus 4 GiB free,
  each starts the next as it finishes, and they go before the saved memory
  of sleeping sessions
  ([Recover from disk pressure](failure-handling.md#recover-from-disk-pressure)).
  Each session's timeline notes `Cloudfield removed the sandbox this ended
  session kept: it no longer keeps the sandbox of a session that has ended.`
  and where its work is. **Resume** works meanwhile: it saves that sandbox's
  work first.
- **Checkouts with no sandbox.** The first start, and then an hourly pass,
  checks the checkout of every ended session still on the server, however
  old, so also those a negative or long `checkout-ttl` kept
  ([A kept checkout](failure-handling.md#a-kept-checkout)). It deletes each
  one whose branch holds all its work. A directory checkout is checked like
  any other. A VM checkout disk whose VM was already gone cannot be booted,
  so it is judged by what the server recorded of it; what that can miss is
  work a commit cannot carry, such as a stash, which earlier releases did
  not record.
- **Files git ignores**, such as `.env` or build output, go with a kept
  sandbox, as do installed packages and processes, and with a checkout the
  pass above deletes. An Isolated session's changes to your home, its
  agent's conversation among them, live in its sandbox and go too. Before
  updating, **Resume** (**Relaunch** on v0.10.0) each closed session whose
  ignored files you still need and copy them out, and each closed Isolated session whose
  conversation you still need: an open session keeps its sandbox and its
  checkout.
- **Retired options.** `checkout-ttl` and `run-container-ttl` are gone.
  The server ignores either one, in the config file or as a flag on its
  command line, such as the unit's `ExecStart`, starts normally and logs
  `config: option no longer exists and is ignored` for the file or `serve:
  option no longer exists and is ignored` for the flag. Remove it at your
  convenience: `sudo cloudfield-server config edit` for the file, `sudo
  systemctl edit --full cloudfield-server` for the unit.
- **No way back.** An older release does not open the migrated database
  (`--allow-downgrade` never crosses a schema), and a sandbox this release
  removed is gone.

### Upgrading to sandboxes released after 48 hours without use

From this release an open session that nobody uses for `run-release-after`
(48 hours) gives up its sandbox and stays open: its work is committed to
its branch, the sandbox is removed, and its next message, mail or **Resume**
starts a new one ([Idle release](failure-handling.md#idle-release)).

- **The first start.** The migration adds when each session was last used,
  empty on every row; nothing on disk changes. Recovery then fills it once
  for each open session: a sleeping one from when it fell asleep, one with
  no sandbox from when it lost it, and every other one, awake, paused or
  waiting on a person, from this start. That includes Standard sessions in
  containers, which never sleep. No release runs before the server is
  ready.
- **The first day.** Once ready, the server releases at most one session per
  poll, the one unused longest first. So only sessions asleep for more than
  48 hours go on the first day, one at a time, each sleeping VM booted once
  without its agent to commit its work; an awake session gets its 48 hours
  from the first start. A session released while a question waits on a
  person keeps the question's text as its reason `needs input: <text>`.
- **Files git ignores**, such as `.env`, `node_modules` or build output, go
  with each release, as do installed packages, `/tmp` and running
  processes. Before updating, wake each session asleep for more than two
  days whose ignored files you still need and copy them out.
- **No more idle close.** Earlier releases closed a session after 7 days
  without activity, and a subsession 24 hours after it reported success.
  Neither is closed now: both stay open, and their sandboxes are released.
- **Saved memory when disk is low.** Disk cleanup now also deletes the
  saved memory of sleeping Standard sessions and of Enhanced agents that do
  not restore a conversation, which it used to keep; their next wake
  starts from disk ([Recover from disk
  pressure](failure-handling.md#recover-from-disk-pressure)).
- **Member merges.** A merge is no longer refused for an open session with
  no sandbox ([Link or merge sign-ins](teams.md#link-or-merge-sign-ins)).
- **Coming back costs a start.** Each return to a session unused for 48
  hours builds a new sandbox, setup script included.
- **No way back.** An older release does not open the migrated database
  (`--allow-downgrade` never crosses a schema), and a sandbox this release
  removed is gone.

### Upgrading to a disk limit per session

From this release each session's sandbox is held to `run-disk` (32 GiB)
of the server's disk; saved memory is not counted, nor is Docker run
inside a container session. At the limit a write in a VM session fails
with `No space left on device` until files are deleted; nothing is
removed. Root in the VM can ignore the limit, and a VM session far past it
and still growing is paused. A container session is only warned and has
no disk bound
([Disk limit per session](failure-handling.md#disk-limit-per-session)).

- **The first start.** Nothing is migrated or deleted. Every open
  session's sandbox is measured from the first check, 5 seconds after the
  server starts on VMs and once the server's disk readings land, within
  about 10 minutes, on containers.
- **Over 80%.** One timeline note and one mail to the agent per sandbox,
  and in a VM a trim of its Go build cache to 8 GiB.
- **Older VMs.** A VM booted by an earlier release does not fail writes at
  its limit until it next starts from its disks; until then it is only
  warned.
- **Over the limit.** A sandbox already over the limit gets no allowance:
  once its VM holds the limit, its writes fail until its session deletes
  files. Before then, `cfd sessions` and **Insights › System › Storage**
  show which sandboxes are over; delete what they no longer need, or raise
  the limit, such as to 64 GiB with `sudo cfd-server config set run-disk
  68719476736` and `sudo systemctl restart cloudfield-server`.
- **Smaller data disks.** New session VMs get a 16 GiB data disk plus
  the swap file, so `/tmp` fills at about 15 GiB. A VM made before keeps
  its 32 GiB disk until its session gets a new sandbox. Environment
  terminal, assistant and agent updater VMs keep 32 GiB.

### Upgrading to the Assistant's memory

Set `assistant-memory` to `true` only once every member's dashboard runs
the server's release ([Update a client](#update-a-client)).

### Verified releases

Each release publishes `aether-release.json`, listing every asset's SHA-256
and size, and `aether-release.json.sig`, an ed25519 signature over it. The
updaters install a release only when the signature verifies against a key
built into the running binary, the manifest names the tag, and each binary
matches; otherwise they print the error and change nothing. Releases from
before signing have no manifest, so install those with the install script.

The manifest also signs the release's `channel` (`nightly`, `beta` or
`stable`), which must match the tag's form (`-nightly.N`, `-beta.N`, none),
and its `build` and `hotfix` numbers. Releases from before channels carry
none of the three and count as build 0. Release checks, `cfd server
update` and `sudo cfd-server update` order a release by its `(build,
hotfix)`, whatever the tags say: `v0.9.0-beta.2` at build 412 is newer than
`v0.9.0-nightly.10` at build 400. Between two build-0 releases, the version
decides. The server refuses a lower build, or the same build on the same
channel, without `--allow-downgrade`; the same build under another
channel's tag installs. `cfd update` and the dashboard's **Update now**
never pick a lower build on their own; `cfd update --version <tag>`
installs the release you name. `server.info` reports the server's `build`
and `min_client_build`, and a client sends its build in its SSH banner as
`v0.9.0-beta.2+b.412` (`+b.412.h.1` for a hotfix). When both carry a
build, the server refuses a client below its build and the client matches
its server by build; when either is build 0, the version decides, as
before. A server from before builds ignores the build in the banner. A
match to a lower build is refused, and `cfd update --version <tag>`
installs it anyway.
The manifest also signs image digests ([edge.md](edge.md#verifying-an-image)).

#### Verify a release by hand

You need OpenSSL 3 and `jq`. In a directory holding the downloaded asset and
the same release's `aether-release.json` and `aether-release.json.sig`, for a
beta or stable release:

```sh
cat > cloudfield-release.pub <<'EOF'
-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAJ+AIq6GUVbRtEQ1ORqKJe3uh9JhvZkEQJQtYpxKbxD8=
-----END PUBLIC KEY-----
EOF
base64 -d aether-release.json.sig > cloudfield-release.sig.bin
openssl pkeyutl -verify -pubin -inkey cloudfield-release.pub -rawin \
  -in aether-release.json -sigfile cloudfield-release.sig.bin
jq -r '.assets["aether-linux-amd64"].sha256' aether-release.json
sha256sum aether-linux-amd64
```

For a nightly, write the nightly key, `Yh3xrJmdB5diD+Xx5TkFWbd3Uwk5fWBCZXSYBrlewYc=`,
into `cloudfield-release.pub` instead, and check that the signed manifest is the
nightly you chose (`jq -e` exits non-zero if it is not):

```sh
cat > cloudfield-release.pub <<'EOF'
-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAYh3xrJmdB5diD+Xx5TkFWbd3Uwk5fWBCZXSYBrlewYc=
-----END PUBLIC KEY-----
EOF
base64 -d aether-release.json.sig > cloudfield-release.sig.bin
openssl pkeyutl -verify -pubin -inkey cloudfield-release.pub -rawin \
  -in aether-release.json -sigfile cloudfield-release.sig.bin
jq -e --arg tag v0.11.0-nightly.5 \
  '.channel == "nightly" and .version == $tag' aether-release.json
jq -r '.assets["aether-linux-amd64"].sha256' aether-release.json
sha256sum aether-linux-amd64
```

`openssl` must print `Signature Verified Successfully`, and the two digests
must match. On macOS use `shasum -a 256` in place of `sha256sum`. Both keys
are the ones built into `internal/selfupdate/keys.go`.

## What lives in the data directory

The server keeps all its state in `/var/lib/aether`, or the `data-dir` you set.

| Path | Contents |
| --- | --- |
| `aether.db` | The SQLite database: members, workspaces, sessions and their history. |
| `ssh/` | The server's SSH host key, `host_ed25519_key`. Clients pin it, and the edge knows the server by it. |
| `edge/` | Edge enrollment: the pinned edge key, the owner and the claim state ([edge.md](edge.md)). |
| `push/` | The Web Push key, `vapid_key.pem`. Each device's subscription is tied to it. |
| `slack/` | The Slack bot's `app-token` and `bot-token` ([slack.md](slack.md)). |
| `sleep-clock` | When the quiet period began for a server that stopped through its `lifecycle-socket`; the next start reads and removes it ([server-sleep.md](server-sleep.md)). |
| `preference-tombstones` | A file of deleted preferences, kept beside the database so that restoring an older database does not bring them back. |
| `artifacts/`, `artifact.key` | Encrypted session recovery points and their key. The key must stay with the controller. Back up both with the database. |
| `repos/` | One bare git repository per workspace. Inside each, `saved/<run-id>.git` is a session's private archive: its saved branches and, with `carry-git-work`, its carried git work. Back it up with its repository. |
| `checkouts/` | One git worktree per session, and each session's recorded diff history in `<run-id>.diffsnap/`. With `session-runtime vm`, `<run-id>/` holds the session's checkout disk instead of a worktree. |
| `transcripts/` | Terminal recordings and Enhanced conversation logs, kept until you delete the session. The recording of an Environment terminal tab named `login-…`, where a default login's sign-in runs, is deleted when the tab ends ([privacy.md](privacy.md#agent-logins)). |
| `homes/<member>/` | Each member's persistent home: installed agents, agent logins other than added ones, uploaded configuration, and their GitHub token. |
| `logins/<member-id>/<agent>/<login-id>/` | Each added Claude Code login and each named Codex login, including its [private files](privacy.md#agent-logins). For Claude Code with `session-runtime vm`, a login signed in again reads from `<login-id>.gen-<sign-in-id>/`, which `<login-id>.current` names. |
| `signing-keys/` | Each member's private commit signing key, which no container mounts. Without a backup, each member runs `cfd github connect` again for a new key. |
| `linear/` | Each member's personal Linear API key, `<member-id>.key`, readable only by the server's user and never mounted into a container ([linear.md](linear.md#where-the-key-is-stored)). Without a backup, each member saves a new key. |
| `workspace-secrets/` | Secret workspace variables in plain text, readable only by the server's user. |
| `merged/` | The home and signing key of each member a member merge absorbed ([teams.md](teams.md)). |
| `evidence/` | The terminal transcripts and captures kept with evidence packets, for 30 days. |
| `assistant/` | Each member's assistant: its conversation (`<member>/items.jsonl`), and its home, which holds its own agent sign-in and the files that resume the conversation ([assistant.md](assistant.md)). |
| `connector/` | `hmac.key`, which signs the consent form of an MCP connector. |
| `invites/` | Invite codes from before GitHub sign-in. Nothing reads them; delete the directory. |
| `scheduler/`, `coord/`, `sign/`, `runtime/`, `omp-broker/` | Per-session supervision records, coordination and signing sockets, the CLI copy containers mount, and (with `session-runtime vm`) each omp login broker's home. |
| `mirrors/` | Each source mirror's deploy key and `known_hosts`, per workspace. The mirror's settings are in `aether.db`. |
| `server-update/` | Update state, and the database copy taken before an update that changes its schema. |
| `home-caches/`, `scratch/` | Package caches and each container's `/tmp`. Rebuildable; no backup needed. |
| `vm/` | With `session-runtime vm`: each VM's disks, logs and saved memory in `<key>/`, and in `images/` the disks VMs boot from, package caches, and the environments members saved (`images/tags.json` and `images/bases/local-*/`). |
| `dictation/` | The speech-to-text engine and model `cfd-server dictation install` downloaded. Reinstallable; no backup needed. |

To [back up a running server](#back-up-a-running-server), use a storage
snapshot. For a stopped server, back up the database file (`aether.db`, or
`cloudfield.db` where that name holds the file, with any link from the
other name), `preference-tombstones`, `ssh/`,
`edge/`, `push/`, `slack/`, `repos/`, `checkouts/*.diffsnap/`, `transcripts/`,
`homes/`, `logins/`, `signing-keys/`, `linear/`, `mirrors/`,
`workspace-secrets/`, `merged/`, `evidence/` and `assistant/`. Stop the server
first (`sudo systemctl stop cloudfield-server`): the database runs in WAL mode, so
a copy of the database taken while it runs can miss committed transactions.
Each `<run-id>.diffsnap/` of an ended session reads its fork point from
`repos/`, so back up and restore the two together. While a session's
checkout still exists, its `.diffsnap/` reads objects from
`checked-objects/`, which the server keeps level with the object files of
`checkouts/<run-id>/.git`, so back up that checkout with it. With `session-runtime vm`, also back
up `vm/images/tags.json` and `vm/images/bases/local-*/`, the environments
members saved; they are sparse disks, so copy them with `tar --sparse` or
`cp --sparse=always`. Like containers, each VM's own disks and saved memory
are left out: a recovered server keeps those sessions' branches and history,
and resumes them only in new sandboxes.

With `carry-git-work` and `durable-commits` enabled together on a VM server,
back up `artifacts/` and `artifact.key` with the server database. Restore
all three together to recover both session databases and parked checkout
images. Anyone with the key and files can read the disks.

Deleting a session drops its recovery records. The server removes an
encrypted block only after it is over 30 days old and two scans at least
24 hours apart find it unused. Blocks shared by other sessions stay.
Existing backup archives keep their own copies.

For a local session with no state directory, the server tries the newest
recovery point for its agent databases, then the preceding one. If neither
can be verified, the session stays stopped. If the server reports a
missing `disk.img` in an existing directory, stop the server and move that
directory aside intact. Restart and retry the session. A carried sandbox's
separate scratch disk is discarded when the sandbox is removed.

Outside the data directory, also back up `/etc/aether/server.conf`, the
server's options (and `/etc/cloudfield/server.conf` where it exists, or the
file a `--config` in the unit names), and `/etc/aether/aether-server.env`, the API keys of
key-based agents.

With the Docker runtime, a saved environment is an image in the Docker daemon
(`aether/member-<member-id>:<name>`), not in the data directory. With
`session-runtime vm`, a member whose saved image is still a Docker image has
the same tag in the daemon, and the VM host builds its base disk from it on
first use. After a move
to a new Docker daemon, every session and terminal of a member who saved one
fails with an error that ends:

```
scheduler: saved environment image "aether/member-<member-id>:<name>" is missing from the runtime; run cloudfield env reset to return to the standard image
```

Either carry the images, or each such member runs `cfd env reset`,
which discards the saved image and returns them to the standard image; their
home stays ([environments.md](environments.md#reset-to-standard)). To carry
them:

```sh
# on the old server
sudo docker save -o member-images.tar $(sudo docker images --filter 'reference=aether/member-*' --format '{{.Repository}}:{{.Tag}}')
# on the new server
sudo docker load -i member-images.tar
```

An image runs only on the CPU architecture it was saved on (`uname -m`);
between architectures, each member runs `cfd env reset`.

What you leave out is recreated on start, with these effects:

- `ssh/`: the server makes a new host key. `cfd link` to an
  address linked before fails with `knownhosts: key mismatch` until each person
  runs the `ssh-keygen -R ... -f ...` command the error prints, then links
  again ([Troubleshooting](#troubleshooting)). The server id comes from this key,
  so the edge sees a new server, which must be claimed and linked again
  ([edge.md](edge.md#server-id-and-claiming)).
- `edge/`: the server pins the key its edge presents on the next connection
  and has no owner until a super admin uses **Connect my GitHub account**, or
  you run `sudo cfd-server edge claim-code --admin <member id>` and
  that member opens the claim link it prints
  ([edge.md](edge.md#checking-the-connection)).
- `push/`: the server makes a new push key. Each device turns notifications
  off and on again to subscribe with it.
- `slack/`: the Slack bot stays off until `sudo cfd-server slack setup`
  runs again and the server restarts.
- `connector/`: a connector consent form open during the move answers `This
  form was not issued by this server. Start the connection again from your
  MCP client.`
- `scheduler/`, `coord/`, `sign/`, `runtime/` and `omp-broker/` describe
  sessions and sockets of the old host. `home-caches/` and `scratch/` are
  rebuilt; reinstall dictation with `sudo cfd-server dictation install`,
  adding `--gpu` if you installed it that way.

Where `/var/lib/aether` is a link, as on a host whose data directory is on
a data disk, and `data-dir` is `/var/lib/aether` or `/var/lib/cloudfield`,
a server refuses to start while neither `data-dir` nor the directory the
link leads to holds `cloudfield.db`, `aether.db` or
`ssh/host_ed25519_key`: a start there would make a new database and host
key, which every member's client sees as a host key change. The refusal
names the link, the directory it resolves to, the missing database and
`findmnt` on that directory. Where that directory is not
`/var/lib/cloudfield`, it also names the way to start a new server there
on purpose: `sudo cfd-server config set data-dir <directory>
--config <file>`, with the config file the command read; a `data-dir`
other than the two paths above is not checked. A lookup that fails for
another reason than a missing file is printed instead. `serve` runs the
check before it writes anything, including the second names of the
binaries and the unit. `setup` and `install` run it before they write
the unit, the config file or a host key, and `status`, `update`,
`member`, `edge`, `device`, `host join-code`, `host list`,
`host remove`, `slack`, `dictation` and `vm install` run it before they
open the database or the host key.

For the same two `data-dir` values, the same check also refuses a start
while the database or host key is under the other name or set aside by a
restore ([Data under the other name or set
aside](#data-under-the-other-name-or-set-aside)).

> [!WARNING]
> These backups hold every member's agent logins, GitHub tokens, Linear keys
> and signing keys, the mirror deploy keys, the workspace secrets, the Slack
> tokens and the agent API keys in `aether-server.env`. Encrypt them,
> restrict who can read them, and never attach them to an issue
> ([security.md](security.md#github-credentials-and-signing-keys)). To move one
> member's Claude Code logins instead, they run `cfd export --logins`,
> then `cfd import --logins` on the new server, and sign Codex and
> GitHub in again there ([privacy.md](privacy.md#sign-ins)).

Recordings and diff history stay until you delete the session, so watch the disk.
Keep the path short: one too deep for Unix sockets under `coord/` (over 107
bytes) fails the launch with `coord: socket path <path> is <n> bytes, over
the 107-byte limit: use a shorter state directory`. For agents you do
not trust, mount the data directory `nosuid,nodev` ([security.md](security.md)).

### Back up a running server

On Linux with GNU tar, set `CLOUDFIELD_BACKUP=1` for each command to enable
`backup` and `restore`. Both are off by default.

Take an atomic storage snapshot of the entire data directory while the
server runs. Mount that snapshot read-only. A read-only view of the live
volume still changes as the server writes. If your storage cannot take a
snapshot, use the stopped-server procedure above.

With the snapshot's data directory at `/mnt/snapshot` and a private,
encrypted backup volume at `/mnt/backup`, run

```sh
sudo env CLOUDFIELD_BACKUP=1 cfd-server backup \
  --snapshot /mnt/snapshot --output /mnt/backup/server.tar
```

Keep the printed SHA-256 digest in a trusted place. The tar file contains
credentials in plain text. Encrypt it before copying it elsewhere. Use a
new filename each time. Keep the server configuration, environment file
and any saved Docker images separately as described above.

The archive includes the database and its write-ahead log from the same
snapshot as the repositories, homes, conversations, VM session state
disks, artifacts, the local recovery key and saved VM environments. It
omits running sandboxes, live checkouts and work that has yet to reach the
server. It skips sockets
and omits named pipes and device nodes in homes, Assistant data,
transcripts and login directories. If a kept
checkout blocks the backup, [resume the session and save its work](failure-handling.md)
before taking another snapshot.

### Restore into a new directory

Use only an archive you created and kept private. Stop the old server and
prevent it from restarting before taking over its identity. For a drill,
isolate the new machine from the network and use `--drill` instead of
`--source-off`. These flags confirm steps you took. Neither stops a
server or isolates a machine.

Set `digest` to the saved SHA-256. Set `epoch` to the highest controller
epoch recorded since the backup, or `0` for the first restore. Each restore
prints a number one higher than both that value and the archived epoch.
Keep the number for the next restore, including when using an older backup.

```sh
sudo env CLOUDFIELD_BACKUP=1 cfd-server restore \
  --input /mnt/backup/server.tar --sha256 "${digest:?}" \
  --data-dir /var/lib/recovered --epoch-floor "${epoch:?}" --source-off
```

The target must not exist. Leave room beside it for the archive and the
expanded data. Restore checks the digest, host key and database
before publishing the directory. It stops if a host still needs to report
or a session has a remote placement. Keep the archive and the original
data directory intact if a check fails.

Saved branches and carried Git work use the restored workspace's Git
objects. The original data directory can stay offline.

Restore starts no services. Before starting the recovered server, restore
its configuration and the latest `preference-tombstones` file if available.
Point `data-dir` at the recovered directory. Reapply member removals and
credential changes made after the snapshot before allowing access.
Check that a conversation opens and the server ID is unchanged. An open
session resumes in a new sandbox. A session you paused stays paused.
If a checkout had no branch yet, the launch stays interrupted. Start a new
session for that task. A Background session without a resumable conversation
also returns as interrupted. Check recent work before continuing a turn
that may already have run.

### Data under the other name or set aside

Where `data-dir` is `/var/lib/aether` or `/var/lib/cloudfield`, linked or
not, the server refuses to start, and writes nothing, while a start would
make a new database or host key and the data is somewhere else:

- `data-dir` holds neither `cloudfield.db` nor `aether.db`, and the other
  of the two directories, a directory of its own rather than a link to the
  same one, holds one;
- `data-dir` has no `ssh/host_ed25519_key`, and
  `/var/lib/cloudfield.before-restore` or
  `/var/lib/cloudfield/.before-restore`, where a restore set the live data
  aside, holds one;
- `data-dir` holds a database and no `ssh/host_ed25519_key`, and the other
  directory holds one.

The refusal says what a start would make, then lists what each directory
it looked in holds: its database with the modification time, and whether
`ssh/host_ed25519_key` is there. It looks in the set-aside directories only
while `data-dir` has no host key. A new host key means every member's
client reports a host key change and the edge sees a new server. It also
says when a start on the database under the other name would make a new
host key. A lookup that fails for another reason than a missing file
refuses with its error only where its answer could make one of these
refusals. Where the user may not search `data-dir` at all, such as a
non-root `status` on the mode 0700 directory, nothing can be made there,
so these refusals pass and the check for an unmounted data disk above
still runs.

Do not start the server, and do not point `data-dir` at whichever
directory holds a database, until the refusal's cause is undone. systemd
starts a refused server again every 5 seconds, so stop it first. Nothing
moves the data for you.

Put back the whole known-good tree: the data directory the server last
ran on, with the database and the host key that were in it. Find that
directory from the unit and its config as they were when the server last
ran, not from which directory looks right: `data-dir` is `--data-dir` on
the unit's `ExecStart` line (`systemctl cat cloudfield-server`), else
`data-dir` in the file its `--config` names, `/etc/aether/server.conf` in
the shipped unit (with no `--config`, `/etc/cloudfield/server.conf` where
it existed, else `/etc/aether/server.conf`), else `/var/lib/aether`. The
database stores each session's checkout under that path, so the same
database served from the other path points every earlier session at a
missing checkout. Restore that tree from your last backup of it, taken
with the server stopped as described above, or undo what moved it.

Two layouts have a block. Each block first finds the name systemd loaded
the unit under:
`systemctl show -p Id --value cloudfield-server` prints
`aether-server.service` where `cloudfield-server.service` is an alias of
it, and `cloudfield-server.service` where the unit has that name. Where
systemd has no `cloudfield-server.service`, `stop` fails with `Unit
cloudfield-server.service not loaded.` and nothing moves; set
`unit=aether-server` and paste the rest. A failed step stops the block
before the next one.

#### Undo a by-hand move of a plain directory

The refusal says `data-dir /var/lib/aether holds neither a database nor
ssh/host_ed25519_key` and `/var/lib/cloudfield` holds the database and
`ssh/host_ed25519_key`; the server last ran on `/var/lib/aether`, the data
was moved with `mv /var/lib/aether /var/lib/cloudfield`, and systemd made
the empty `/var/lib/aether` for the unit's `StateDirectory=aether`.
`findmnt /var/lib/aether` and `findmnt /var/lib/cloudfield` print nothing.

```sh
unit=$(systemctl show -p Id --value cloudfield-server)
sudo systemctl stop "$unit" &&
  sudo rmdir /var/lib/aether &&
  sudo mv -T /var/lib/cloudfield /var/lib/aether &&
  sudo systemctl start "$unit"
```

`rmdir` stops the block where `/var/lib/aether` is not empty: something
wrote there, so look at it before you remove anything.

#### Copy a set-aside host key back

The refusal says `data-dir` holds the restored database and no
`ssh/host_ed25519_key`, and one set-aside directory holds the key: the
archive you restored had no host key. Use it only where the restore is
otherwise complete: an archive made from an older backup list, such as
v0.9.0's, also lacks `edge/` and `push/`, and a start without them makes
a new push key and leaves the edge with no owner (see what a left-out
directory does, above); compare `sudo ls -A` of
both directories, and where anything besides `ssh/` is only in the
set-aside directory, restore the whole tree instead. The first path is
that set-aside directory, the second `data-dir`:

```sh
unit=$(systemctl show -p Id --value cloudfield-server)
sudo systemctl stop "$unit" &&
  sudo sh -ec 'test ! -e "$2/ssh/host_ed25519_key"; mkdir -p -m 700 "$2/ssh"; cp -a "$1/ssh/host_ed25519_key" "$2/ssh/"' sh /var/lib/cloudfield.before-restore /var/lib/aether &&
  sudo systemctl start "$unit"
```

It copies only the key, and stops where `data-dir` already has one. It
runs whole as root: the data directories are mode 0700.

#### Where the blocks do not apply

Walkthroughs for these layouts are tracked in
[#2208](https://github.com/3xDevOps/cloudfield/issues/2208); until then,
restore the known-good tree from a backup.

- A data directory on a mount point or a bind mount: `mv` cannot move a
  mount point, and `findmnt -o SOURCE` does not always print a device
  `mount` accepts.
- A host that always ran on `/var/lib/cloudfield` and lost the config that
  said so: the refusal reads like a by-hand move, but undoing a move that
  never happened strands every checkout.
- A unit whose `ExecStart` passes `--data-dir`, or a `--config` other
  than `/etc/aether/server.conf`: the blocks' paths may not be the
  `data-dir` the server reads.
- Both set-aside directories present: one is left from an earlier restore,
  and a database's modification time does not say which.
- An interrupted restore, where `data-dir` holds neither the database nor
  the key: copying only the key lets a start make a new, empty database.

## Uninstalling

Back up the data directory first. Deleting it loses agent logins and git
history. Follow the steps in order.

### Server

```sh
# 0. With the edge on: unenroll, so the edge stops listing the server.
sudo cfd-server edge leave
# 1. Stop the service.
sudo systemctl disable --now aether-server
# The cloudfield-* names, only where they are the installer's links.
u=/etc/systemd/system/cloudfield-server.service
if [ "$(readlink $u)" = aether-server.service ]; then sudo rm $u; fi
sudo systemctl daemon-reload
# 2. Containers and VMs. Stopping the server does NOT remove them.
sudo docker rm -f $(sudo docker ps -aq --filter label=aether.managed=true)
sudo systemctl stop 'aether-vm-*'   # with session-runtime vm
# Volumes (aether-home-…) for added logins.
# Removing one does not delete a home or a login.
sudo docker volume rm $(sudo docker volume ls -q --filter label=aether.managed=true)
# Remove the standard image and saved member images according to your Docker
# image retention policy.
# 3. Remove installer storage only, after stopping all sessions.
if sudo test -f /etc/systemd/system/aether-data.service; then
  sudo cloudfield-server remove-data-mount
fi
```

Stop if the removal fails or you decline. For a file, type `yes` only to
delete `/var/lib/aether.xfs` and everything inside. For a separate disk,
the command unmounts it and leaves all its data intact. Both remove
`aether-data.service`. Storage you mounted yourself stays in place.
If the mount is busy, close any shells and stop any processes using
`/var/lib/aether`, then retry `sudo cloudfield-server remove-data-mount`.

If `/var/lib/aether` is an ordinary directory, these steps leave it and
its contents in place, including the database, host key and agent logins.
To erase that copy too, verify your backup and run
`findmnt --list --output TARGET`. Stop if it fails or lists a mount at
or below `/var/lib/aether`. Only for an ordinary directory, run
`sudo rm -rI --one-file-system -- /var/lib/aether` and confirm the
prompt to delete it.

```sh
# 4. Remove the server unit, config and binaries.
sudo rm -f /etc/systemd/system/aether-server.service /etc/systemd/system/aether.slice
sudo systemctl daemon-reload
sudo rm -rf /etc/aether
sudo rm -f /usr/local/bin/aether-server
if [ "$(readlink /usr/local/bin/cloudfield-server)" = aether-server ]; then sudo rm /usr/local/bin/cloudfield-server; fi
if [ "$(readlink /usr/local/bin/cfd-server)" = aether-server ]; then sudo rm /usr/local/bin/cfd-server; fi
sudo rm -rf /usr/local/bin/cloud-hypervisor /usr/local/lib/aether   # with session-runtime vm
# The VM firewall rules and IP forwarding stay until the next reboot.
sudo rm -rf /tmp/cloudfield-patch-* /tmp/aether-patch-*
```

Step 2 is the one people miss: containers outlive the service so a restarted
server can reattach to them. Every container and volume the server creates
carries `aether.managed=true`. The server writes no log files.

### Client

Sign out of every edge first: deleting the config does not revoke this
device's tokens. `cfd logout` signs out of one edge; with several, run
`cfd logout --edge <url>` for each origin under `edges` in
`edge-tokens.json`. If an edge is unreachable, logout keeps the token and says
so. Retry, or revoke it later on that edge's Devices page.

```sh
# The sync daemon, if you installed it. On macOS instead:
# launchctl unload -w ~/Library/LaunchAgents/com.aether.daemon.plist, then delete it.
systemctl --user disable --now aether-daemon
rm -f ~/.config/systemd/user/aether-daemon.service
systemctl --user daemon-reload
# The client.
rm -rf ~/.config/aether ~/.config/aether-desktop
ssh-keygen -R '[<server-host>]:2222'
rm -f ~/.local/bin/aether       # the client default
if [ "$(readlink ~/.local/bin/cloudfield)" = aether ]; then rm ~/.local/bin/cloudfield; fi
if [ "$(readlink ~/.local/bin/cfd)" = aether ]; then rm ~/.local/bin/cfd; fi
# Installed in /usr/local/bin instead: the same three lines there, with sudo.
# only if you ran `cfd gui build`:
rm -rf ~/.local/share/cloudfield/desktop ~/.local/share/aether/desktop ~/.local/share/applications/aether-desktop.desktop
rm -rf ~/.cache/aether ~/.cache/electron ~/.cache/electron-builder
```

On macOS the client's files are in `~/Library/Application Support/aether`
and `~/Library/Application Support/aether-desktop` instead. Remove those, the
app (`Cloudfield.app`, or `Aether.app` from before the rename, in
`/Applications` or `~/Applications`) and
`~/Library/Caches/{aether,electron,electron-builder}`. Run `ssh-keygen -R` for
every address you linked through: a reinstalled server has a new host key, and
a stale entry makes `cfd link` fail with a host key mismatch. Cloudfield
does not use `~/.ssh/id_ed25519`. An older `cfd link` created one if you had
none; keep it, or delete it if nothing else uses it.

### Windows client

Sign out of every edge as under [Client](#client) (`edge-tokens.json` is in
`%APPDATA%\aether`), close Cloudfield, and run this in PowerShell. A line for
something you never installed prints an error; the rest still run:

```powershell
schtasks /End /TN aether-daemon
schtasks /Delete /TN aether-daemon /F
Remove-Item "$env:USERPROFILE\aether-daemon.xml"
Remove-Item -Recurse -Force "$env:LOCALAPPDATA\Programs\Cloudfield Desktop", "$env:LOCALAPPDATA\Programs\Aether Desktop", "$env:LOCALAPPDATA\Programs\.aether-*"
Remove-Item (Join-Path ([Environment]::GetFolderPath('Programs')) 'Cloudfield.lnk'), (Join-Path ([Environment]::GetFolderPath('Programs')) 'Aether.lnk')
Remove-Item -Recurse HKCU:\Software\Classes\cloudfield, HKCU:\Software\Classes\aether
Remove-Item -Recurse -Force "$env:LOCALAPPDATA\Programs\Aether"
Remove-Item -Recurse -Force "$env:APPDATA\aether", "$env:APPDATA\aether-desktop"
Remove-Item -Recurse -Force "$env:LOCALAPPDATA\aether"
# only if you ran `aether gui build --source`:
Remove-Item -Recurse -Force "$env:LOCALAPPDATA\electron", "$env:LOCALAPPDATA\electron-builder"
ssh-keygen -R '[<server-host>]:2222'
rundll32 'sysdm.cpl,EditEnvironmentVariables'
```

- The Scheduled Task goes first because it runs `aether.exe`.
- `Aether Desktop` and `Aether.lnk` are the app and its Start Menu entry from
  before the rename, if Cloudfield has not removed them yet.
- `.aether-*` are app copies an update or that removal set aside.
- `Cloudfield.lnk` is the Start Menu entry. Folder redirection can move the
  Programs folder, so `GetFolderPath('Programs')` finds it.
- `HKCU:\Software\Classes\cloudfield` and `HKCU:\Software\Classes\aether` are
  the `cloudfield://` and `aether://` link handlers.
- `%LOCALAPPDATA%\Programs\Aether` is the default CLI directory, with the
  `aether.exe.old*` copies updates leave. With a custom `-BinDir`, delete
  `aether.exe` and `aether.exe.old*` there, and `cloudfield.cmd` and
  `cfd.cmd` where they hold `@"%~dp0aether.exe" %*`; `Get-Command aether -All` lists
  every copy on `PATH`.
- `%APPDATA%\aether` holds `config.json`, the device key and the edge tokens;
  `%APPDATA%\aether-desktop` the app's saved settings; `%LOCALAPPDATA%\aether`
  its build directory.
- `ssh-keygen -R` edits `%USERPROFILE%\.ssh\known_hosts`, and Cloudfield
  does not use `%USERPROFILE%\.ssh\id_ed25519` ([Client](#client) says why
  for both).
- In the Environment Variables dialog `rundll32` opens, edit `Path` under
  **User variables** and delete the CLI directory. Open terminals keep the old
  `PATH`.

### Linked repositories

Each clone that `cfd link --repo` or `cfd workspace import` linked
(`cfd status` lists them) has an `aether` remote and a branch per session you
pulled. Repoint the base branch, which `cfd link` set to the `aether`
remote, before removing it, or `git push` on it fails. This runs in PowerShell
too:

```sh
cd ~/code/myproject
git branch --set-upstream-to=origin/main main
git branch -d $(git branch --format='%(refname:short)' --list 'cloudfield/*' 'aether/run-*')
git remote remove aether
```

`-d` deletes a session branch you pulled, which its `aether` upstream holds,
and refuses a branch of your own under `cloudfield/` with commits nothing
else holds; git names each one it kept. For a workspace with another
[branch prefix](coordination.md#name-the-session-branch) or none, before
`git remote remove aether`, `git branch -vv` lists each branch with its
upstream: delete the session branches, whose upstream is on `aether`, by
name with `git branch -d`.

An interrupted `cfd sync --live` can leave `*.aether-conflict` files next
to your originals, holding local edits from when it paused.

## Limits

- The server runs only on Linux, and setup installs Sysbox only on Ubuntu and
  Debian.
- Release binaries and locally built desktop apps are not code-signed
  ([Windows Defender and SmartScreen](#windows-defender-and-smartscreen)).
- The Windows install script, and the install script without OpenSSL 3, do
  not check the release signature.
- The Android app is not on Google Play, needs a UnifiedPush distributor for
  notifications ([networking.md](networking.md#in-the-android-app)) and has
  no port forwarding. Join and claim links open only in **Cloudfield Edge**
  mode.
- On Linux the desktop app runs Electron with `--no-sandbox`; the dashboard
  page still has no Node.js access.

## Troubleshooting

| Error or symptom | Fix |
| --- | --- |
| `runtime: docker engine API "1.44" cannot mount a path beneath a member home; that needs API 1.45 (Docker Engine 26.0) or newer` | Upgrade Docker Engine to 26.0 or newer. If `DOCKER_API_VERSION` is set below 1.45 in the server's environment, unset or raise it. |
| `cfd link` fails with `knownhosts: key mismatch` after the server was reinstalled | The server has a new host key. Run `ssh-keygen -R '[<server-host>]:2222'` for every address you linked through, then link again. |
| The sync daemon fails with exit status 2 after an upgrade | Its service passes a flag that no longer exists, such as `--sync-origin`. Rerun both commands in [The client-side sync daemon](#the-client-side-sync-daemon). |

### Cloudfield is missing from the Windows Start Menu

`-Role none` and a manual install add no shortcut. Check what Windows has:

```powershell
$link = Join-Path ([Environment]::GetFolderPath('Programs')) 'Cloudfield.lnk'
Test-Path "$env:LOCALAPPDATA\Programs\Cloudfield Desktop\aether-desktop.exe"
if (Test-Path $link) { (New-Object -ComObject WScript.Shell).CreateShortcut($link).TargetPath }
```

It must point at `aether-desktop.exe`, not the CLI. If not, close Cloudfield and
run `& "$env:LOCALAPPDATA\Programs\Aether\aether.exe" gui build`, which prints
`launcher <path>` for the shortcut it writes. A missing entry alone is not a
Defender quarantine (check **Protection history**). If it still fails, open an
issue with the CLI version and path, the `gui build` output, the shortcut's
target and your Windows version.
