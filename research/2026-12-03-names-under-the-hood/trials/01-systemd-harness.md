# Trial 1: the server host move against v0.10.0

Design of trial (i) on the first page of
`docs/plans/2026-12-03-names-under-the-hood.md` ("Two migrations that need a
trial before their steps are approved"), restricted to what runs today with
released binaries (`v0.10.0`, and `v0.9.0` for one update case), plain
systemd, coreutils, GNU tar, shadow's `usermod`, Docker, `qemu-img` and Cloud
Hypervisor as `v0.10.0` installs it. Nothing here needs `migrate-names` or any
unwritten code; where a case needs the move, it is done by hand, and where a
case stands in for a pull request's code, it says which. Cases that need new
code are listed at the end, not designed.

**Status.** Ran on 2026-12-03 against `v0.10.0` (and `v0.9.0` for U1) on
throwaway cloud machines with systemd 249, 252 and 255, with the corrections
to these commands listed there: results in
[results-01-systemd.md](results-01-systemd.md), scripts in
[scripts-01/](scripts-01/). No case gave an answer that sends decision 2 to
(c); the results contradict the plan's server-host steps, whose corrections
are written with the harness (server-host PR 4). The text below is
the design as written before the run: its **not run** marks and expectations
are left as they were.

Before the run, nothing in this file had run on systemd, Docker or KVM. Every expectation for
those is marked **not run**. Results of scratch runs in `/tmp` on an Ubuntu
24.04 container without systemd (coreutils 9.4, GNU tar 1.35, util-linux
2.39.3, Python 3) are marked **scratch run**, with the script name; the scripts
were not kept in the repository.

Never run any of this on the live server, the hosted edge, or anyone's
machine. Every host below is disposable.

Code references are to tag `v0.10.0` (`git show v0.10.0:<path>`) unless they
say `main`. Plan line numbers are those of the plan at commit `99f70aaab`.

## 1. What the trial answers

Each question, where it comes from, what its answer changes, and the answer
that would make the owner fall back to decision 2's option (c) (fresh installs
only). "None" means a bad answer is fixed inside the plan.

| Q | Question | From | Changes | Answer that sends decision 2 to (c) |
| --- | --- | --- | --- | --- |
| 1 | What systemd 249, 252 and 255 do with `StateDirectory=aether` (and `StateDirectoryMode=0700`) when `/var/lib/aether` is a link: to a live directory, to a missing one, to a directory with mode 0755. | Not known (plan 537-540, 1365-1367); review 01 "Could not check" | Every state where an old unit text runs on a moved host: an old `install` run by hand (plan 1116-1118), the by-hand mount block (the unit is still `aether-server.service` at its `ln` line), the restore steps (link dangling while `/var/lib/cloudfield` is set aside). | systemd replaces the link with an empty directory, or fails the start in a way an old binary's updater cannot recover from, on any of the three. Every old unit text then starts a server on an empty data directory (new database, new host key), and no PR 1 guard runs in an old binary. |
| 2 | With `cloudfield-server.service` the real file and `aether-server.service` its link: do `systemctl restart/status/show/cat aether-server` work, and the literal calls released binaries make (`systemctl show aether-server --property=...`, `serverupdate/host.go:101-102`; `systemctl restart aether-server`, `host.go:129`; `systemctl cat aether-server`, `cmd/aether-server/update.go:75`)? Is `systemctl enable aether-server` refused? | Plan 1088-1131; task | Step 3's unit exchange; "Downgrade and trial rollback" (plan 1113-1118). | Any of the three literal calls fails through the alias. Every released updater makes them and cannot be changed; the fallback is (c) for the unit name, or keeping `aether-server.service` the real file (today's direction). |
| 3 | Are drop-ins in `<alias>.service.d/` applied, in both directions? | Not known (plan 537-541, 1126-1128); answered by S3 and PR 4's `layout-h/dropin-own-name`: on layout H, yes for a file name the real name's directory lacks, and through a directory link (the installed layout: not tested); for one name in both, only the real name's, in both layouts | Step 3: move `aether-server.service.d/` and leave a link (plan's own fallback); not needed, see S3's result, but step 3 refuses a file name both directories hold. | None. |
| 4 | Does `journalctl -u <alias>` show the unit's lines? | Plan 541, 1123-1125; `docs/install.md:46` at `v0.10.0` says it reads the real unit only | Release note, docs PR 5. | None. |
| 5 | What `ps -o comm=`, `top`, `pgrep`, the journal's `_COMM` and `SYSLOG_IDENTIFIER` show for a binary named `cloudfield-server`, run by its own name and through a link. | Decision 5; review 01 #4 | Decision 5 text, release note, monitors advice. | None. |
| 6 | Can a slice be aliased by a link (`ln -s aether.slice cloudfield.slice`)? | Not known (plan 541-543) | Confirms or refutes "a second slice, not an alias" (plan 1150-1151). | None. |
| 7 | With containers in `aether.slice` and new ones in `cloudfield.slice`, each `CPUWeight=50`, what share does `system.slice` get under contention? | Decision 4 (plan 382-386, 1159-1163) | Decision 4's numbers. | None (decision 4 (b) instead). |
| 8 | What `usermod -l` does to a user with a running process, and `groupmod -n` to its group. | Not known (plan 560-562, 1260-1262) | Step 3's user rename and its skip text. | None. |
| 9 | Is `renameat2(RENAME_EXCHANGE)` available on ext4, xfs and btrfs data directories; what it does to a mount point and across a mount boundary; what a link at its own name does in between. | Plan 757-758, 800-803; review 01 #8, review 05 #4 | Step 3's mechanism. | `EINVAL` on xfs or btrfs, which `docs/install.md:95-97` (`v0.10.0`) recommends for VM hosts: the move is then not atomic there. |
| 10 | Does `umount /var/lib/aether` fail while session containers and VMs hold files there? If it succeeds, what happens to those sessions while the disk is remounted at `/var/lib/cloudfield`? | Plan 812-814; review 01 "Could not check" | The by-hand block's order and its first failure line (plan 831-833). | Sessions or VMs lose their files when the disk moves under them, and only stopping every session first prevents it: (c) for mount-point hosts, or a by-hand block that stops all sessions. |
| 11 | The by-hand block with an fstab line, interrupted after each line, the server started at that point or not, then the undo block: does every path end with the disk at `/var/lib/aether`, the same database and the same host key? What does systemd's fstab generator (no `daemon-reload` in the block) and `StateDirectory=`'s implicit mount dependency do at each line? | Plan 807-858, review 04 #5, review 05 #3 | By-hand block, undo block, guards (a) to (d). | A line after which neither the undo block nor finishing returns a server on the disk with the same host key: (c) for mount-point hosts. |
| 12 | The same without an fstab line, and with a `var-lib-aether.mount` unit. | Plan 860-868 | Same. | Same. |
| 13 | A reboot after each line of 11 and 12. | Plan 863-864 | Same. | Same. |
| 14 | Do Docker bind mounts of containers created before the move keep working, under `runc` and `sysbox-runc`: while running, after `docker restart`, after a server restart? What do new containers record? | Plan 778-786; review 01 "Could not check" | "On a live server" (plan 781-792), step 4. | A pre-move container fails to start after the move under either runtime. Docker's recorded sources cannot be rewritten, so every container session on every moved host would fail at its next start. |
| 15 | Do the plan's restore steps work for every archive kind: pre-move and post-move, whole and of only the documented list, on a plain directory and on a mount point? Same host key after? | Plan 870-951; reviews 04 #2, 05 #1, 05 #4 | Restore steps, guard (e), PR 5 docs, release note. | None. |
| 16 | Does a VM saved before a by-hand move wake with its processes when (A) only a link is added, (B) PR 3's rewrite is done by hand, (B+) the three files PR 3 leaves (`snapshot/config.json`, qcow2 backing names, `vsock.sock_<port>` targets) are rewritten too? | Plan 543-555, 1368-1375; review 04 #1, review 05 "Could not check" | Step 3's rewrite list. | B+ fails: saved VMs cannot survive the move; (c) for VM hosts, or a move only after every VM session is closed. |
| 17 | A VM running at the move, saved after it and woken. | Plan 786-792, 962-966 | Same. | Same. |
| 18 | A VM cold-started after the move (new session; relaunch of a pre-move session): does its unit bind only `/var/lib/cloudfield/...`? | Plan 962-966 | Same. | None. |
| 19 | A released updater on a host whose real files, unit and data directory were renamed by hand: does it restart through the alias, which `.prev` names does it leave? | Plan 1185-1238; task | Real files step, trial rollback claims. | The updater leaves the unit running a different binary than it reports, with no fix outside the updater. |
| 20 | The documented manual rollback (`docs/install.md:915-922` at `v0.10.0`) on that host, with `.prev` renamed and not. | Review 01 #5; plan 1216-1221 | Real files By hand; PR 5. | None. |
| 21 | After a restore by the plan's steps, do the directories the set-aside keeps (`invites/`, `assistant/`, `evidence/`, `connector/`) need to match the live state? | Plan 930-938 | Copy-back list. | None. |

Settled, not repeated: SQLite through a linked directory and a linked file,
with the server's own driver (`modernc.org/sqlite` v1.58.0), puts `-wal` and
`-shm` beside the real file (review 03; plan 612-616).

## 2. Test hosts

### What is needed

| Host | Distribution | systemd | Kernel | Runs |
| --- | --- | --- | --- | --- |
| `kvm` | Ubuntu 24.04 | 255 | 6.8 or newer, `/dev/kvm` | V1 to V4 (the VM runtime), and the three guests below |
| `g249` | Ubuntu 22.04, guest on `kvm` | 249 | as shipped | S, P, F, D, M, U |
| `g252` | Debian 12, guest on `kvm` | 252 | as shipped | S, P, F, D, M |
| `g255` | Ubuntu 24.04, guest on `kvm` | 255 | as shipped | S, P, F, D, M, U |

The systemd major versions are those the distributions' package archives list
for these releases (packages.ubuntu.com, packages.debian.org); they were not
checked here (this container has no systemd package). Record
`systemctl --version | head -n 1` and `uname -r` on every host as the first
line of its results; a different major version moves the case to that column.

The VM cases run on `kvm` only. `cloudfield-server install --session-runtime
vm` stops without `KVM_CAP_USER_MEMORY2` ("session VMs need Linux 6.8 or
newer", `docs/install.md:124-127` at `v0.10.0`), and Ubuntu 22.04's and Debian
12's stock kernels are older than 6.8 (not checked here; run `uname -r`). The
plan's "on all three versions" for the VM wake (plan 1373-1374) is therefore
not reachable with stock kernels; the trial reports it for 255 only, and
records the `vm install` error on `g249` and `g252`.

A container with systemd as PID 1 (for example `docker run --privileged
--cgroupns=private` of an image with `systemd` installed, started on
`/sbin/init`) is enough for the stand-in-unit parts of S1 to S7, P1 and F1:
they need systemd, journald and cgroup v2, not Docker sessions. The exact
flags each systemd version needs to run as PID 1 in Docker: not known; if the
container does not boot, use the guests. A container is not enough for D, M
(fstab generator, mount units, reboots), U, or anything that installs the
server: the server unit has `Requires=docker.service`
(`internal/serversetup/unit.go:48`), and its sessions need Docker or KVM.

Data disk for M: a loop device (`truncate`, `mkfs.xfs`, `losetup --find
--show`) is enough for M1 to M4, with the fstab line naming the filesystem by
`UUID=`. It is not enough for M5 (reboots): a loop device is gone after a
boot. Give each guest a second virtual disk (`-drive
file=data.qcow2,if=virtio`, seen as `/dev/vdb`) and use it for all M cases.

Never the live server, the hosted edge, or a person's machine.

### How the repository gets such hosts today

- `make test-kvm` (`vm.mk:78-89`) needs root and `/dev/kvm`. CI runs it in
  `.github/workflows/kvm.yml` on hosted `ubuntu-latest` runners, "which expose
  /dev/kvm through nested virtualization", as root, after `aether-server vm
  install`; "The runner is thrown away, so a test may reload its systemd"
  (`AETHER_VM_TEST_DAEMON_RELOAD=1`). That is the only existing job with a
  real systemd as PID 1, KVM and root. `ubuntu-latest` is Ubuntu 24.04
  (systemd 255); GitHub also offers `ubuntu-22.04` runners (systemd 249, not
  checked here). No hosted runner is Debian.
- `make test-edge-upgrade` (`Makefile:305-306`, `internal/edge/edgetest`,
  build tag `edgeupgrade`) needs root, Docker, Compose and tags; it updates
  real edge containers. It is the pattern for a root-only harness with its
  own build tag and Make target.
- The restart acceptance suite (`TestIntegrationRestartAcceptance`,
  `AETHER_RESTART_FULL=1`) and `TestIntegrationUpgradeFromReleaseMidTurn`
  (`AETHER_UPGRADE_FROM`) start the server as a child process with `--config`
  naming an empty file and `AETHER_NO_UPDATE_CHECK=1` (`docs/testing.md:364-366`).
  They never run systemd, so this trial does not extend them; their probes
  across `migrate-names` need new code (closing list).

So `kvm` is a run of a workflow shaped like `kvm.yml` (hosted Ubuntu 24.04
runner, root, `/dev/kvm`), or any disposable machine with nested
virtualization (`docs/install.md:160-180` at `v0.10.0` lists EC2 families
that have it). Starting such a run is for whoever runs the trial; this file
starts nothing. M5's reboots cannot run on a hosted runner (a reboot ends the
job); they run in the guests.

Where the files would live (a proposal; PR 4 decides): the case scripts below,
saved one file per case under
`research/2026-12-03-names-under-the-hood/trials/01-systemd-harness/` when
the trial is run, and the results in the table of section 6 of this file. PR 4's
harness, built after it, as a Go test with its own build tag in the package it
tests, after the pattern of `internal/edge/edgetest`, run by a workflow like
`kvm.yml`.

## 3. Setup

All commands run as root on the test host unless they say `as trial`. Every
case sources `/root/trial/env.sh`.

### 3.1 Guests (on `kvm`)

Download the amd64 generic cloud image of each release from
`cloud-images.ubuntu.com/releases/` (22.04, 24.04) and
`cloud.debian.org/images/cloud/` (Debian 12); file names were not checked
here. Boot each with a NoCloud seed (`cloud-localds`, package
`cloud-image-utils`) that adds a test user and key:

```sh
apt-get update
apt-get install -y qemu-system-x86 qemu-utils cloud-image-utils
qemu-img create -f qcow2 -F qcow2 -b <cloud image> g249.qcow2 20G
qemu-img create -f qcow2 g249-data.qcow2 8G
qemu-system-x86_64 -enable-kvm -m 6144 -smp 2 -nographic \
  -drive file=g249.qcow2,if=virtio -drive file=g249-data.qcow2,if=virtio \
  -drive file=g249-seed.img,if=virtio,format=raw \
  -nic user,hostfwd=tcp:127.0.0.1:2201-:22
```

Memory and disk follow the server's own floor: 2.5 GiB available and 6 GiB
free plus images (`docs/install.md:65-72` at `v0.10.0`).

### 3.2 Server, container runtime (each guest)

`/root/trial/setup-server.sh`:

```sh
#!/bin/sh
set -eu
mkdir -p /root/trial
systemctl --version | head -n 1
uname -r
apt-get update
apt-get install -y git openssh-client jq sqlite3 curl python3 xfsprogs btrfs-progs qemu-utils
# Docker Engine as https://docs.docker.com/engine/install/ says for this
# distribution (docs/install.md:55-61 at v0.10.0), then:
docker version --format '{{.Server.Version}}'
curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/v0.10.0/scripts/install.sh | sh -s -- --version v0.10.0 --role none
# Installs Sysbox (D1 needs it). If it refuses on this distribution, record
# the error and rerun with --sysbox=false.
cloudfield-server install
printf '%s\n' 'CLOUDFIELD_FAKE_AGENT="sh /workspace/agent.sh"' 'AETHER_NO_UPDATE_CHECK=1' > /etc/aether/aether-server.env
chmod 600 /etc/aether/aether-server.env
systemctl daemon-reload
systemctl enable --now aether-server
ls -l /usr/local/bin/aether-server /usr/local/bin/cloudfield-server /usr/local/bin/aether /usr/local/bin/cloudfield
ls -l /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service /etc/systemd/system/aether.slice
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key
useradd --create-home --shell /bin/bash trial
```

Sources of each line: the install script and its pinned form
(`docs/install.md:193-197`, `:258-276` at `v0.10.0`: `--version <tag>`
"Install exactly this release, or stop", `--role none` installs the server and
CLI and runs nothing); `install` writes the same files as `setup` from flags,
turns the edge on only with `--edge-url`, and starts nothing
(`docs/install.md:530-553`); the start line is `docs/install.md:541-542`. The
fake agent reads its command from `CLOUDFIELD_FAKE_AGENT` at launch
(`docs/harnesses.md:1000-1007`; read through `envname.Getenv` at
`internal/scheduler/launch.go:894`, so `AETHER_FAKE_AGENT` works too); the
unit loads `/etc/aether/aether-server.env` (`unit.go:80`).
`AETHER_NO_UPDATE_CHECK=1` keeps the server from installing a newer release
by itself, as every test suite does (`docs/testing.md:364-366`). The host key
is `<data-dir>/ssh/host_ed25519_key` (`internal/server/server.go:729-730`); the
server writes only the private key in OpenSSH format, no `.pub`
(`internal/sshd/hostkey.go:34-41`), and `ssh-keygen -lf` prints the
fingerprint of such a file (**scratch run**: a private-only ed25519 key gave
`256 SHA256:... (ED25519)`). The client's view is `ssh-keyscan -p 2222 -t
ed25519 localhost | ssh-keygen -lf -`.

### 3.3 Workspace and sessions (as trial)

`/home/trial/setup-client.sh`, from the quickstart's "Prove the plumbing
without an agent subscription" (`docs/quickstart.md:531-557` at `v0.10.0`) and
the first-admin rule (`docs/networking.md:155-185`: with no edge and no
tailnet, the first key to link becomes super admin; the CLI creates
`~/.ssh/id_ed25519` when there is none):

```sh
#!/bin/sh
set -eu
cloudfield link localhost:2222
mkdir -p ~/demo
cd ~/demo
git init -b main
printf '%s\n' 'echo $$ > /tmp/agent.pid' 'while :; do date +%s >> /workspace/tick.log; sleep 1; done' > agent.sh
git add -A
git -c user.name=trial -c user.email=trial@example.invalid commit -m seed
cloudfield workspace add demo --base main
cloudfield link localhost:2222 --workspace demo --repo "$PWD"
git push aether main
cloudfield session "tick" --workspace demo --agent fake
```

Copy the session id `cloudfield session` prints into `/root/trial/env.sh`:

```sh
TRIAL=/root/trial
SID=            # the container session, from cloudfield session
VSID=           # the VM session (kvm only)
KEY=            # the VM's directory name under /var/lib/aether/vm, not images (kvm only)
DEV=            # the data disk for M cases, e.g. /dev/vdb
```

Its container: `docker ps --filter label=aether.managed=true --format
'{{.ID}} {{.Names}}'` (every container the server makes carries
`aether.managed=true`, `docs/install.md:1299-1301`).

### 3.4 Server, VM runtime, and a saved VM (`kvm`)

As 3.2, with these changes: install with `cloudfield-server install
--sysbox=false --session-runtime vm` (`docs/install.md:117-122`, `:551-553`:
`--session-runtime vm` leaves Sysbox out), then make idle VMs save after one
minute (`run-sleep-after`, 5 minutes by default for VMs,
`docs/failure-handling.md:1253-1256`):

```sh
cloudfield-server config set run-sleep-after 1m
systemctl restart aether-server
```

As trial, the same client script with a quiet agent, so the session is idle
and its VM is saved (a Standard session in a VM sleeps; agent output and
checkout changes count as activity, `docs/failure-handling.md:1164-1171`,
`:1253-1263`):

```sh
printf '%s\n' 'echo $$ > /tmp/agent.pid' 'exec sleep 1000000' > agent.sh
```

Wait for the save, then record what the saved VM names (`/root/trial/v0.sh`):

```sh
#!/bin/sh
set -eu
. /root/trial/env.sh
d=/var/lib/aether/vm/$KEY
until [ -d "$d/snapshot" ]; do sleep 5; done
su - trial -c "cloudfield sessions $VSID"
mkdir -p "$TRIAL/v0"
ls -la "$d" > "$TRIAL/v0/dir.txt"
cp "$d/vm.json" "$d/launch.json" "$TRIAL/v0/"
jq -r '.disks[].path' "$d/snapshot/config.json" > "$TRIAL/v0/snapshot-disks.txt"
ls -l "$d"/vsock.sock_* > "$TRIAL/v0/vsock.txt"
while read -r f; do qemu-img info -U --output=json "$f" | jq -r '.filename + " backing " + (.["backing-filename"] // "none")'; done < "$TRIAL/v0/snapshot-disks.txt" > "$TRIAL/v0/backing.txt"
grep -c /var/lib/aether/ "$TRIAL/v0/vm.json" "$TRIAL/v0/launch.json" "$TRIAL/v0/snapshot-disks.txt" "$TRIAL/v0/vsock.txt" "$TRIAL/v0/backing.txt"
```

What the server runs, from the code: a save pauses the guest and calls Cloud
Hypervisor's snapshot over `<vm dir>/api.sock` into `<vm dir>/snapshot`
(`internal/runtime/vm/save.go:48-143`); a wake starts a new monitor unit with
`--restore source_url=file://<vm dir>/snapshot` and the `Reveal` and `Home` of
the `launch.json` written at boot (`save.go:428-438`), inside a transient unit
`aether-vm-<key>.service` started by `systemd-run --slice=aether.slice`
(`internal/runtime/vm/unit.go:30-45`) with `ProtectSystem=strict`,
`TemporaryFileSystem=<data-dir>:ro` and one `BindPaths`/`BindReadOnlyPaths`
per `Reveal` path (`sandbox.go:110-136`). `diskTimes` reads the snapshot's
`config.json` `disks[].path` and stats each from the server
(`save.go:463-491`). qcow2 disks are made with `qemu-img create -f qcow2 -F
raw -b <backing> -u` (`internal/vmimage/store.go:240-245`). A person triggers
a save only by idleness (`run-sleep-after`) or memory pressure, and a wake by
`cloudfield resume <session-id>`, a message, `cloudfield ssh`, or **Wake**
in the dashboard (`docs/failure-handling.md:1187-1191`). `cloudfield ssh
<session-id> <command>` (`cmd/aether/ssh.go:16`) wakes the session, so use it
only after a wake.

Baseline (V0): wake without any move and check that the agent process
survived. Every V case uses this check:

```sh
su - trial -c "cloudfield resume $VSID"
su - trial -c "cloudfield ssh $VSID 'kill -0 \$(cat /tmp/agent.pid) && echo agent-alive'"
```

### 3.5 Hand-moved layout H

Several cases need the layout the plan ends in, built by hand on a `v0.10.0`
host. `/root/trial/layout-h.sh`:

```sh
#!/bin/sh
set -eu
systemctl stop aether-server
systemctl disable aether-server
rm /etc/systemd/system/cloudfield-server.service
mv /etc/systemd/system/aether-server.service /etc/systemd/system/cloudfield-server.service
ln -s cloudfield-server.service /etc/systemd/system/aether-server.service
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'ExecStart=' 'ExecStart=/usr/local/bin/cloudfield-server serve --config /etc/aether/server.conf' > /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rm /usr/local/bin/cloudfield-server
mv /usr/local/bin/aether-server /usr/local/bin/cloudfield-server
ln -s cloudfield-server /usr/local/bin/aether-server
rm /usr/local/bin/cloudfield
mv /usr/local/bin/aether /usr/local/bin/cloudfield
ln -s cloudfield /usr/local/bin/aether
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
systemctl daemon-reload
systemctl enable cloudfield-server
systemctl start aether-server
```

At `v0.10.0`, `cloudfield-server.service` and `cloudfield-server` are links
the install made (`docs/install.md:43-46`), hence the `rm` lines. The drop-in
stands in for PR 2's `ExecStart=/usr/local/bin/cloudfield-server`; the unit
file text stays byte for byte, so `UnitOutdated` (`unit.go:116-118`) does not
warn. `data-dir` stays `/var/lib/aether`, read through the link; the database
pair is exchanged by `mv` and `ln` while the server is stopped, not by
`renameat2`. `/etc/aether` and the slice are not moved in H.

Restore H to the installed layout: `/root/trial/layout-h-undo.sh`:

```sh
#!/bin/sh
set -eu
systemctl stop aether-server
systemctl disable cloudfield-server
rm /var/lib/cloudfield/aether.db
mv /var/lib/cloudfield/cloudfield.db /var/lib/cloudfield/aether.db
rm /var/lib/aether
mv /var/lib/cloudfield /var/lib/aether
rm /usr/local/bin/aether
mv /usr/local/bin/cloudfield /usr/local/bin/aether
ln -s aether /usr/local/bin/cloudfield
rm /usr/local/bin/aether-server
mv /usr/local/bin/cloudfield-server /usr/local/bin/aether-server
ln -s aether-server /usr/local/bin/cloudfield-server
rm /etc/systemd/system/cloudfield-server.service.d/execstart.conf
rmdir /etc/systemd/system/cloudfield-server.service.d
rm /etc/systemd/system/aether-server.service
mv /etc/systemd/system/cloudfield-server.service /etc/systemd/system/aether-server.service
ln -s aether-server.service /etc/systemd/system/cloudfield-server.service
systemctl daemon-reload
systemctl enable aether-server
systemctl start aether-server
```

## 4. The cases

Each case: what it answers, what it needs, the script, the command whose
output decides it, the result expected if the plan's design holds, and where
each result sends the plan. Each has its cleanup script after it.

### S1. `StateDirectory=aether` with `/var/lib/aether` a link (Q1)

Needs: every guest. The server unit has `StateDirectory=aether` and
`StateDirectoryMode=0700` (`unit.go:82-83`). It has no `ProtectSystem=`,
`ReadWritePaths=` or `WorkingDirectory=`; those, with `TemporaryFileSystem=`
and `BindPaths=`, are in the VM units (`sandbox.go:110-136`) and the omp
broker units (`internal/ompbroker/broker.go:271-278`), which S1 does not
cover (V cases do). systemd.exec(5), "Implicit Dependencies", lists
`StateDirectory=` among the settings that add `RequiresMountsFor=` for their
paths; confirm on each host's page, M2 depends on it.

`/root/trial/s1.sh`:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
show() {
	stat -c '%N %F mode=%a' /var/lib/aether /var/lib/cloudfield 2>&1
	systemctl is-active aether-server
	systemctl show -p RequiresMountsFor,StateDirectory aether-server
	journalctl -u aether-server --since "-1min" --no-pager | grep -iv 'session\|scheduler' | tail -n 20
	ssh-keygen -lf /var/lib/cloudfield/ssh/host_ed25519_key
}
echo "== link to a live directory"
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 5
show
echo "== target mode 0755"
systemctl stop aether-server
chmod 0755 /var/lib/cloudfield
systemctl start aether-server
sleep 5
show
echo "== dangling link"
systemctl stop aether-server
mv /var/lib/cloudfield /var/lib/cloudfield.aside
systemctl start aether-server
sleep 5
show
ls -la /var/lib/cloudfield /var/lib/aether/ 2>&1
systemctl stop aether-server
```

Observe: `stat` on both paths after each start (still a link? target mode
now 0700?); `systemctl is-active`; systemd's own lines in the journal about
the state directory.

Expected if the design holds (**not run**): systemd follows the link, the
server starts, `/var/lib/aether` stays a link, the target becomes mode 0700.
With the link dangling: not known; the plan needs systemd not to replace the
link and the server not to start on a new empty directory.

Then: as expected, Q1 closes. If systemd replaces the link with a directory,
or creates `/var/lib/cloudfield` empty and the server starts there with a new
host key, on any version: the plan must guarantee no old unit text ever runs
on a moved host, which old binaries' `install` cannot (plan 1116-1118); that
is the (c) answer in Q1. If systemd refuses to start (error in the journal)
but changes nothing: PR 4 adds the error to the by-hand and restore texts.

A stand-in for the containers: the same three states with a oneshot unit
`trial-state.service` (`printf` its `[Service]` lines: `Type=oneshot`,
`RemainAfterExit=yes`, `StateDirectory=trialaether`,
`StateDirectoryMode=0700`, `ExecStart=/bin/ls -la /var/lib/trialaether/`) and
`/var/lib/trialaether` a link to `trialcloudfield`.

Cleanup, `/root/trial/s1-clean.sh`:

```sh
#!/bin/sh
set -u
systemctl stop aether-server
if [ -d /var/lib/cloudfield.aside ]; then rm -rf /var/lib/cloudfield; fi
if [ -d /var/lib/cloudfield.aside ]; then mv /var/lib/cloudfield.aside /var/lib/cloudfield; fi
rm /var/lib/aether
mv /var/lib/cloudfield /var/lib/aether
chmod 0700 /var/lib/aether
systemctl start aether-server
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key
```

(The `rm -rf` removes only a directory the dangling-link start may have
created while the real one was aside.)

### S2. The server unit by its old name when that name is the alias (Q2)

Needs: every guest; layout H (3.5) built by `layout-h.sh`, whose own lines
are part of the case (they disable, swap and enable).

`/root/trial/s2.sh`:

```sh
#!/bin/sh
set -u
systemctl show -p Id,Names,FragmentPath,ActiveState,MainPID aether-server
systemctl restart aether-server
echo "restart exit $?"
systemctl show aether-server --property=Restart,RestartForceExitStatus,RestartPreventExitStatus,SuccessExitStatus
systemctl cat aether-server > /dev/null
echo "cat exit $?"
systemctl status aether-server --no-pager | head -n 3
systemctl enable aether-server
echo "enable exit $?"
ls -l /etc/systemd/system/multi-user.target.wants/ | grep -i 'server'
readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe
journalctl -u cloudfield-server --since "-2min" --no-pager | grep -i 'unit\|outdated\|link' | tail -n 10
```

Observe: `Id=cloudfield-server.service` for the old name; exit 0 for
`restart` and `cat`; the `show` property line; `enable` exit status and
message; the running executable.

Expected if the design holds (**not run**): `restart`, `show`, `cat` and
`status` work by the old name; `enable aether-server` is refused (systemd
refuses an alias; `internal/serverunit/serverunit.go:15-19` and
`docs/install.md:46` at `v0.10.0` say so for today's direction); the unit
runs `/usr/local/bin/cloudfield-server`. U1 runs the same calls from a real
updater.

Then: as expected, Q2 closes and step 3's exchange stands. Any of `restart`,
`show --property`, `cat` failing by the old name is the (c) answer in Q2.

Cleanup: `/root/trial/layout-h-undo.sh`.

### S3. Drop-ins under the alias name (Q3)

Needs: every guest; run once on the installed layout (real
`aether-server.service`, alias `cloudfield-server.service`) and once on
layout H.

`/root/trial/s3.sh`:

```sh
#!/bin/sh
set -u
mkdir -p /etc/systemd/system/aether-server.service.d
mkdir -p /etc/systemd/system/cloudfield-server.service.d
printf '%s\n' '[Service]' 'Environment=TRIAL_DROPIN_OLD=1' > /etc/systemd/system/aether-server.service.d/trial.conf
printf '%s\n' '[Service]' 'Environment=TRIAL_DROPIN_NEW=1' > /etc/systemd/system/cloudfield-server.service.d/trial.conf
systemctl daemon-reload
systemctl show -p DropInPaths aether-server
systemctl restart aether-server
sleep 3
tr '\0' '\n' < /proc/$(systemctl show -p MainPID --value aether-server)/environ | grep TRIAL_
```

Observe: `DropInPaths` and the two variables in the process environment.

Expected if the design holds (**not run**): both drop-ins apply in both
layouts. Not known which systemd versions read drop-ins under an alias name;
systemd.unit(5) on each host describes it.

Then: if a drop-in under the alias is ignored, step 3 moves
`aether-server.service.d/` and leaves a link (the plan's own fallback, plan
1127-1128); PR 4 checks it then applies.

Result (trial 01 and PR 4's harness, 249, 252, 255): this case's two
drop-ins share the file name `trial.conf`, so only the real name's applies
in each layout and the design's expectation does not hold as written; a
drop-in under the alias's directory with a file name the real name's
directory lacks is read, and so is one through a link at the old
directory name, on layout H (case `layout-h/dropin-own-name`,
`DropInPaths`; the installed layout: not tested). The
running server gets an `Environment=` line from the alias's directory
(case `layout-h/dropin-setting-takes-effect`); through the directory link:
not tested.

Cleanup, `/root/trial/s3-clean.sh`:

```sh
#!/bin/sh
set -u
rm /etc/systemd/system/aether-server.service.d/trial.conf
rm /etc/systemd/system/cloudfield-server.service.d/trial.conf
rmdir /etc/systemd/system/aether-server.service.d
systemctl daemon-reload
systemctl restart aether-server
```

(On layout H, `cloudfield-server.service.d` still holds `execstart.conf`;
`layout-h-undo.sh` removes it. On the installed layout, also `rmdir
/etc/systemd/system/cloudfield-server.service.d`.)

### S4. The journal by alias, and the names a process gets (Q4, Q5)

Needs: every guest; installed layout, then layout H.

`/root/trial/s4.sh`:

```sh
#!/bin/sh
set -u
mkdir -p /root/trial/bin
cp /bin/echo /root/trial/bin/cloudfield-server
ln -sf cloudfield-server /root/trial/bin/aether-link
systemd-run --unit=trial-comm --wait /root/trial/bin/cloudfield-server trial-direct
systemd-run --unit=trial-comm-link --wait /root/trial/bin/aether-link trial-link
journalctl -u trial-comm -u trial-comm-link -o json --no-pager | jq -r 'select(.MESSAGE|tostring|startswith("trial-")) | .MESSAGE + " _COMM=" + ._COMM + " SYSLOG_IDENTIFIER=" + .SYSLOG_IDENTIFIER + " _SYSTEMD_UNIT=" + ._SYSTEMD_UNIT'
echo "== by the real name"
journalctl -u aether-server -n 2 --no-pager
echo "== by the alias"
journalctl -u cloudfield-server -n 2 --no-pager
journalctl -u aether-server -o json -n 1 --no-pager | jq -r '._COMM + " " + .SYSLOG_IDENTIFIER + " " + ._SYSTEMD_UNIT'
pid=$(systemctl show -p MainPID --value aether-server)
ps -o comm=,args= -p "$pid"
top -b -n1 -w 512 -p "$pid" | tail -n 1
pgrep -x cloudfield-serv
pgrep -f /usr/local/bin/cloudfield-server
```

Observe: `_COMM` and `SYSLOG_IDENTIFIER` for the direct and the linked
start; which `journalctl -u` name prints lines in each layout.

Already shown (**scratch run**, `/tmp/nuh/trial1/comm.sh`, a copy of
`/bin/sleep`): `/proc/<pid>/comm` and `ps -o comm=` give `cloudfield-serv`;
`ps -o args=` the full path; `pgrep cloudfield-server` prints "pattern that
searches for process name longer than 15 characters will result in zero
matches" and exits 1; `pgrep -x cloudfield-serv` and `pgrep -f` match; `top
-b -n1` at its default width cuts the command column further
(`cloudfiel+`). Started through a link named `aether-link`, `comm` is
`aether-link` and `/proc/<pid>/exe` the real file: the name a process shows
is the name `ExecStart` gives, not the file's. So decision 5's "under either,
`ps` shows `cloudfield-serv`" holds only once `ExecStart` names
`cloudfield-server`, which PR 2 and PR 3 do.

Expected (**not run**): `_COMM=cloudfield-serv`; `SYSLOG_IDENTIFIER`: not
known (systemd.exec(5) `SyslogIdentifier=` says it defaults to the process
name; whether that is cut to 15 bytes is what the case shows);
`journalctl -u cloudfield-server` prints nothing on the installed layout
(`docs/install.md:46` at `v0.10.0`), and on layout H `journalctl -u
aether-server` prints only lines from before the swap.

Then: the release note and decision 5 name exactly what the journal shows.
No (c).

Cleanup, `/root/trial/s4-clean.sh`:

```sh
#!/bin/sh
set -u
rm /root/trial/bin/cloudfield-server
rm /root/trial/bin/aether-link
```

### S5. A slice aliased by a link (Q6)

Needs: every guest (or a systemd container).

`/root/trial/s5.sh`:

```sh
#!/bin/sh
set -u
ln -s aether.slice /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
systemctl show -p Id,Names,CPUWeight,ControlGroup cloudfield.slice
systemd-run --unit=trial-in-alias --slice=cloudfield.slice sleep 600
echo "systemd-run exit $?"
cat /proc/$(systemctl show -p MainPID --value trial-in-alias)/cgroup
systemctl status cloudfield.slice --no-pager | head -n 5
```

Observe: whether `cloudfield.slice` loads, as what `Id`, and which cgroup the
unit lands in (`/aether.slice/...` or `/cloudfield.slice/...`).

Expected (**not run**): not known. systemd.unit(5), `[Install]` `Alias=`,
names unit types that do not support aliasing; check whether slices are
among them on each host. The plan already makes `cloudfield.slice` a second
slice (plan 1150-1151), so either answer only closes the "What we do not
know" bullet.

Cleanup, `/root/trial/s5-clean.sh`:

```sh
#!/bin/sh
set -u
systemctl stop trial-in-alias
rm /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
```

### S6. Two session slices: placement and weights (Q7)

Needs: every guest. The server at `v0.10.0` puts every container it makes in
`aether.slice` (`internal/runtime/docker_cgroup.go:15`; `docs/install.md:609-617`);
new containers in `cloudfield.slice` need PR 1, so `docker run
--cgroup-parent` stands in for them.

`/root/trial/s6.sh`:

```sh
#!/bin/sh
set -u
sed 's/Aether session containers/Cloudfield session containers/' /etc/systemd/system/aether.slice > /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
docker info --format '{{.CgroupDriver}}'
docker run -d --name trial-old --cgroup-parent=aether.slice busybox:1.36 sleep 100000
docker run -d --name trial-new --cgroup-parent=cloudfield.slice busybox:1.36 sleep 100000
docker inspect -f '{{.Name}} {{.HostConfig.CgroupParent}}' trial-old trial-new
cat /proc/$(docker inspect -f '{{.State.Pid}}' trial-new)/cgroup
systemctl show -p CPUWeight,IOWeight aether.slice cloudfield.slice system.slice user.slice
for s in aether cloudfield system user; do echo "$s $(cat /sys/fs/cgroup/$s.slice/cpu.weight)"; done
for s in system user aether cloudfield; do systemd-run --unit=burn-$s --slice=$s.slice taskset -c 0 sh -c 'while :; do :; done'; done
sleep 10
for s in system user aether cloudfield; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t0
sleep 60
for s in system user aether cloudfield; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t1
systemctl stop burn-cloudfield
sleep 10
for s in system user aether; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t2
sleep 60
for s in system user aether; do echo "$s $(systemctl show -p CPUUsageNSec --value burn-$s)"; done > /root/trial/s6-t3
```

Observe: the differences t1-t0 (both session slices busy) and t3-t2 (only
`aether.slice`), as fractions of their sum; `CgroupParent` and
`/proc/<pid>/cgroup` of each container.

Expected if the design holds (**not run**): weights 50, 50, 100, 100; shares
about 1/3, 1/3, 1/6, 1/6 with both slices busy and 2/5, 2/5, 1/5 with one,
the plan's 2/5 to 1/3 for `system.slice` (plan 1161-1163). The old container
stays under `/aether.slice`. If `CPUUsageNSec` is empty, CPU accounting is
off on that version: read `usage_usec` in `/sys/fs/cgroup/<slice>/cpu.stat`
instead.

Then: other shares change decision 4's numbers; no (c).

Cleanup, `/root/trial/s6-clean.sh`:

```sh
#!/bin/sh
set -u
systemctl stop burn-system
systemctl stop burn-user
systemctl stop burn-aether
docker rm -f trial-old
docker rm -f trial-new
rm /etc/systemd/system/cloudfield.slice
systemctl daemon-reload
```

### S7. Enabling a user unit whose `Alias=` names a real old unit file (part of Q1's bullet in "What we do not know")

Needs: every guest. Stands in for `systemctl --user enable cloudfield-daemon`
with `Alias=aether-daemon.service` while the real old unit file is still
there (plan 556-559, decision 12); the daemon's own unit text is not used.

`/root/trial/s7.sh`:

```sh
#!/bin/sh
set -u
loginctl enable-linger trial
d=/home/trial/.config/systemd/user
mkdir -p "$d"
printf '%s\n' '[Service]' 'ExecStart=/bin/sleep 100000' '[Install]' 'WantedBy=default.target' > "$d/trial-old.service"
printf '%s\n' '[Service]' 'ExecStart=/bin/sleep 100000' '[Install]' 'WantedBy=default.target' 'Alias=trial-old.service' > "$d/trial-new.service"
chown -R trial:trial /home/trial/.config
systemctl --user -M trial@ daemon-reload
systemctl --user -M trial@ enable --now trial-old.service
systemctl --user -M trial@ enable trial-new.service
echo "enable new exit $?"
ls -l "$d" "$d/default.target.wants"
```

Observe: the exit status and message of the second `enable`.

Expected (**not run**): not known (the plan lists it as not known).

Then: a refusal means the daemon move removes the old file before enabling
the new one; that is in the laptop section, not decision 2.

Cleanup, `/root/trial/s7-clean.sh`:

```sh
#!/bin/sh
set -u
systemctl --user -M trial@ disable --now trial-old.service
systemctl --user -M trial@ disable trial-new.service
rm /home/trial/.config/systemd/user/trial-old.service
rm /home/trial/.config/systemd/user/trial-new.service
systemctl --user -M trial@ daemon-reload
loginctl disable-linger trial
```

### P1. `usermod -l` on a user with a running process (Q8)

Needs: every guest. A stand-in user; the real `aether-omp` broker needs a
member's omp login, which this trial does not handle.

`/root/trial/p1.sh`:

```sh
#!/bin/sh
set -u
useradd --system --no-create-home --shell /usr/sbin/nologin trialomp
systemd-run --unit=trial-broker --uid=trialomp sleep 600
pgrep -u trialomp
usermod -l trialomp2 trialomp
echo "usermod exit $?"
groupmod -n trialomp2 trialomp
echo "groupmod exit $?"
getent passwd trialomp trialomp2
getent group trialomp trialomp2
ps -o user=,group=,pid= -p $(systemctl show -p MainPID --value trial-broker)
systemctl stop trial-broker
usermod -l trialomp2 trialomp
echo "usermod after stop exit $?"
getent passwd trialomp trialomp2
```

Observe: the first `usermod`'s message and exit status; whether `groupmod`
renames a group whose member runs a process.

Expected (**not run**): `usermod: user trialomp is currently used by process
<pid>` (the format string `%s: user %s is currently used by process %d` is in
`/usr/sbin/usermod` of shadow 4.13 on Ubuntu 24.04, read with `strings`), exit
8 ("user currently logged in", usermod(8) EXIT VALUES). `groupmod`: not
known. After the stop, `usermod` succeeds.

Then: as expected, step 3's "rename only when `pgrep -u aether-omp` finds
nothing" stands. If `groupmod` renames the busy group, the command must check
before both, not only before `usermod`, or the user and group names split
(plan 1271). No (c).

Cleanup, `/root/trial/p1-clean.sh`:

```sh
#!/bin/sh
set -u
systemctl stop trial-broker
userdel trialomp
userdel trialomp2
groupdel trialomp
groupdel trialomp2
```

(Two of the four lines fail, depending on what was renamed; that is fine.)

### F1. `renameat2(RENAME_EXCHANGE)` by filesystem and across mounts (Q9)

Needs: every guest. No coreutils or util-linux command exchanges two names on
these releases: `mv --help` of coreutils 9.4 (Ubuntu 24.04) has no
`--exchange`, and util-linux 2.39.3 ships no `exch` (**scratch run**). Which
releases added them: not known here; the coreutils `NEWS` and util-linux
release notes say. Python's `ctypes` calls the syscall directly.

`/root/trial/exch.py` is `/tmp/nuh/trial1/exch.py` from the scratch run:

```python
import ctypes, os, sys, errno

libc = ctypes.CDLL(None, use_errno=True)


def exchange(a, b):
    r = libc.renameat2(-100, a.encode(), -100, b.encode(), 2)  # AT_FDCWD, RENAME_EXCHANGE
    if r != 0:
        e = ctypes.get_errno()
        return "errno %d %s" % (e, errno.errorcode.get(e, "?"))
    return "ok"


os.chdir(sys.argv[1])
os.mkdir("aether")
open("aether/aether.db", "w").write("data")
fd = os.open("aether/aether.db", os.O_RDONLY)
os.symlink("cloudfield", "cloudfield")
try:
    os.stat("cloudfield/x")
except OSError as e:
    print("self-referencing link:", e.strerror)
print("exchange dir with link:", exchange("aether", "cloudfield"))
print("aether ->", os.readlink("aether"))
print("read through old name:", open("aether/aether.db").read())
print("open fd now at:", os.readlink("/proc/self/fd/%d" % fd))
os.symlink("cloudfield.db", "cloudfield/cloudfield.db")
print("exchange file with link:", exchange("cloudfield/aether.db", "cloudfield/cloudfield.db"))
```

`/root/trial/f1.sh`:

```sh
#!/bin/sh
set -u
for fs in ext4 xfs btrfs; do
	truncate -s 1G /root/trial/f1-$fs.img
	if [ "$fs" = ext4 ]; then mkfs.ext4 -q -F /root/trial/f1-$fs.img; else mkfs.$fs -q /root/trial/f1-$fs.img; fi
	dev=$(losetup --find --show /root/trial/f1-$fs.img)
	mkdir -p /mnt/f1-$fs
	mount "$dev" /mnt/f1-$fs
	mkdir /mnt/f1-$fs/t
	echo "== $fs"
	python3 -I /root/trial/exch.py /mnt/f1-$fs/t
done
echo "== a mount point exchanged with a link beside it"
mkdir -p /mnt/f1-parent
mount -t tmpfs trial /mnt/f1-parent
mkdir /mnt/f1-parent/aether
mount -t tmpfs trial2 /mnt/f1-parent/aether
ln -s cloudfield /mnt/f1-parent/cloudfield
python3 -I -c 'import ctypes,errno; l=ctypes.CDLL(None,use_errno=True); r=l.renameat2(-100,b"/mnt/f1-parent/aether",-100,b"/mnt/f1-parent/cloudfield",2); print("ok" if r==0 else errno.errorcode[ctypes.get_errno()])'
mv /mnt/f1-parent/aether /mnt/f1-parent/cloudfield2
rmdir /mnt/f1-parent/aether
```

Observe: each line's `ok` or errno.

Already shown (**scratch run**, `/tmp/nuh/trial1/exch.py` on ext4 and
`/tmp/nuh/trial1/exch-mount.sh` with tmpfs in a private namespace,
`unshare -rm`): on ext4 the directory/link and file/link exchanges are `ok`;
an open descriptor follows the directory to its new name; the link made at
its own name before the exchange gives `Too many levels of symbolic links`
(review 01 #8's state); exchanging a mount point with a link beside it gives
`EBUSY`; exchanging names on two filesystems gives `EXDEV`; `mv` and `rmdir`
of a mount point give `Device or resource busy`; an exchange of two names
inside the mounted filesystem is `ok`.

Expected (**not run** on xfs and btrfs): `ok` on all three. rename(2)
documents `EINVAL` for a filesystem without `RENAME_EXCHANGE`, `EXDEV`
across mounts.

Then: `EINVAL` on xfs or btrfs is the (c) answer in Q9 unless PR 3 gets a
non-atomic path; the mount-point results confirm why the plan prints steps
instead of moving a mount point.

Cleanup, `/root/trial/f1-clean.sh`:

```sh
#!/bin/sh
set -u
umount /mnt/f1-parent/aether
umount /mnt/f1-parent
rmdir /mnt/f1-parent
for fs in ext4 xfs btrfs; do umount /mnt/f1-$fs; done
for fs in ext4 xfs btrfs; do losetup -d "$(losetup -j /root/trial/f1-$fs.img | cut -d: -f1)"; done
for fs in ext4 xfs btrfs; do rmdir /mnt/f1-$fs; done
for fs in ext4 xfs btrfs; do rm /root/trial/f1-$fs.img; done
```

### D1. Docker bind mounts after the data directory moves (Q14)

Needs: `g249`, `g252`, `g255` with Sysbox (from 3.2), a running session
(`$SID`). The server resolves every owned root and mount source before Docker
sees it (`internal/runtime/mounts.go`, review 01 "Checked and sound"), so a
pre-move container records real `/var/lib/aether/...` paths.

`/root/trial/d1.sh`:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
docker pull busybox:1.36
mkdir -p /var/lib/aether/trial-bind
docker run -d --name trial-runc -v /var/lib/aether/trial-bind:/w busybox:1.36 sh -c 'while :; do date +%s >> /w/runc; sleep 1; done'
docker run -d --runtime=sysbox-runc --name trial-sysbox -v /var/lib/aether/trial-bind:/w busybox:1.36 sh -c 'while :; do date +%s >> /w/sysbox; sleep 1; done'
ctr=$(docker ps -q --filter label=aether.managed=true | head -n 1)
docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$ctr" > /root/trial/d1-mounts-before.txt
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 10
date +%s
tail -n 1 /var/lib/cloudfield/trial-bind/runc
tail -n 1 /var/lib/cloudfield/trial-bind/sysbox
docker inspect -f '{{range .Mounts}}{{.Source}} {{.Destination}}{{println}}{{end}}' "$ctr" > /root/trial/d1-mounts-after.txt
diff /root/trial/d1-mounts-before.txt /root/trial/d1-mounts-after.txt
docker restart trial-runc
echo "restart runc exit $?"
docker restart trial-sysbox
echo "restart sysbox exit $?"
sleep 5
tail -n 1 /var/lib/cloudfield/trial-bind/runc
tail -n 1 /var/lib/cloudfield/trial-bind/sysbox
docker exec trial-runc grep ' /w ' /proc/self/mountinfo
su - trial -c "cloudfield sessions $SID"
docker exec "$ctr" tail -n 1 /workspace/tick.log
su - trial -c "cloudfield session tick2 --workspace demo --agent fake"
```

Then, with the new session's container id in `$new`: `docker inspect -f
'{{range .Mounts}}{{.Source}}{{println}}{{end}}' $new` shows what new
containers record.

Observe: the tick files advancing (last line within two seconds of `date
+%s`) before and after each restart; `docker restart` exit status; the
`Source` strings (unchanged `/var/lib/aether/...` for the old containers,
expected `/var/lib/cloudfield/...` for new ones since sources are resolved);
the session still `running` with its container's ticks advancing.

Expected if the design holds (**not run**): every line passes under both
runtimes; `docker inspect` keeps the old strings (plan 785-786).

Then: as expected, step 4's "only Docker's recorded bind sources of
containers made before the move depend on [the link]" holds. A restart that
fails under `runc` or `sysbox-runc` is the (c) answer in Q14.

Cleanup, `/root/trial/d1-clean.sh`:

```sh
#!/bin/sh
set -u
docker rm -f trial-runc
docker rm -f trial-sysbox
systemctl stop aether-server
rm -r /var/lib/cloudfield/trial-bind
rm /var/lib/aether
mv /var/lib/cloudfield /var/lib/aether
systemctl start aether-server
```

The sessions launched in D1 stay; close them with `cloudfield close
<session-id> --outcome abandoned` (`cmd/aether/close.go` usage) as trial.

### F2. Backups and restores over the link (Q15, Q21)

Needs: every guest; a server with a session and a pushed workspace. Archives
of the documented list use the list in `docs/install.md:1243-1250` at
`v0.10.0` (`aether.db`, `repos/`, `checkouts/*.diffsnap/`, `transcripts/`,
`homes/`, `logins/`, `signing-keys/`, `linear/`, `profiles/`, `mirrors/`,
`workspace-secrets/`; `main` drops `profiles/`, plan 879).

Already shown (**scratch run**, `/tmp/nuh/trial1/tar.sh`, GNU tar 1.35, a
scratch tree standing in for `/`, a "live" host key different from the
archive's):

| Archive | Restore | Result |
| --- | --- | --- |
| pre-move, whole | `tar xzf b.tgz -C /` | `/var/lib/aether` a real directory with the backup; archive's key (guard (d) state) |
| pre-move, whole | `--keep-directory-symlink` | link kept; `aether.db` a regular file beside `cloudfield.db` (guard (b) state) |
| pre-move, documented list | `tar xzf b.tgz -C /` | link kept; `aether.db` regular beside `cloudfield.db`; live key kept |
| post-move, `tar czf b.tgz /var/lib/aether` | archive | holds one member: the link `var/lib/aether -> cloudfield` (plan 870-871) |
| post-move, documented list by old names (`/var/lib/aether/aether.db ...`) | archive | holds `var/lib/aether/aether.db -> cloudfield.db`, a link: **the backup has no database**, silently |
| pre-move, whole | plan's restore steps (plain directory) | works: real directory, archive's database and key |
| pre-move, documented list | plan's restore steps (plain directory) | **fails**: tar exits 2, `var/lib/aether: Cannot mkdir: File exists` (the dangling link; GNU tar 1.35; 1.34 prints `Cannot open: No such file or directory` per file member and `Cannot mkdir: No such file or directory` per directory member, PR 4 case `restore-archive/list-by-whole-directory-steps`), nothing restored, every copy-back `cp` fails |
| post-move, whole (`/var/lib/cloudfield`) | plan's restore steps | works |
| post-move, documented list by old names | plan's restore steps | fails as above, and the archive has no database |
| pre-move, whole and list; post-move, whole | plan's mount-point steps (plain directory for the mount) | works: `aether.db` regular inside the mount, key restored or copied back |
| post-move, documented list by old names | plan's mount-point steps | no database restored |

Two of these contradict the plan: its restore steps "whole or only the paths
`docs/install.md` lists" (plan 876-879) fail for a list archive on a plain
directory, because the archive has no member for `var/lib/aether` itself and
tar will not create a directory over the dangling link; and a post-move
backup of the documented list by its old paths stores the `aether.db` link,
which "What breaks" (plan 870-872) names only for whole-directory archives.
The run on the guests below decides whether a real server confirms both.

`/root/trial/f2.sh` builds the archives on a real `v0.10.0` server, then
restores each on the hand-moved data directory (stand-ins for the plan's
steps; their last line, `migrate-names`, needs new code and is replaced by a
start):

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
list="aether.db repos transcripts homes logins signing-keys linear profiles mirrors workspace-secrets"
systemctl stop aether-server
cd /
tar czf "$TRIAL/pre-whole.tgz" var/lib/aether
args=""
for p in $list; do if [ -e "var/lib/aether/$p" ]; then args="$args var/lib/aether/$p"; fi; done
for p in var/lib/aether/checkouts/*.diffsnap; do if [ -e "$p" ]; then args="$args $p"; fi; done
tar czf "$TRIAL/pre-list.tgz" $args
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key > "$TRIAL/key-archive.txt"
sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs' > "$TRIAL/rows-archive.txt"
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
mv /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db
ln -s cloudfield.db /var/lib/cloudfield/aether.db
systemctl start aether-server
su - trial -c "cloudfield session after-move --workspace demo --agent fake"
systemctl stop aether-server
tar czf "$TRIAL/post-whole-new.tgz" var/lib/cloudfield
tar czf "$TRIAL/post-whole-old.tgz" var/lib/aether
tar czf "$TRIAL/post-list-old.tgz" $args
for a in pre-whole pre-list post-whole-new post-whole-old post-list-old; do echo "== $a: $(tar tzf "$TRIAL/$a.tgz" | wc -l) members"; tar tvzf "$TRIAL/$a.tgz" | grep -E 'aether\.db|cloudfield\.db|var/lib/aether$|var/lib/aether ->'; done
cp -a /var/lib/cloudfield "$TRIAL/live-copy"
```

Each restore (`/root/trial/f2-restore.sh <archive> <plain|keep|steps>`)
starts from the live copy:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
a=$1
how=$2
systemctl stop aether-server
rm -rf /var/lib/cloudfield.before-restore
rm -rf /var/lib/cloudfield
if [ -d /var/lib/aether ] && [ ! -L /var/lib/aether ]; then rm -rf /var/lib/aether; fi
if [ ! -L /var/lib/aether ]; then ln -s cloudfield /var/lib/aether; fi
cp -a "$TRIAL/live-copy" /var/lib/cloudfield
cd /
case $how in
plain) tar xzf "$TRIAL/$a.tgz" -C / ; echo "tar exit $?" ;;
keep) tar xzf "$TRIAL/$a.tgz" -C / --keep-directory-symlink ; echo "tar exit $?" ;;
steps)
	mv /var/lib/cloudfield /var/lib/cloudfield.before-restore
	tar xzf "$TRIAL/$a.tgz" -C /
	echo "tar exit $?"
	for d in ssh edge push slack; do if [ -d /var/lib/cloudfield.before-restore/$d ] && [ ! -e /var/lib/aether/$d ]; then cp -a /var/lib/cloudfield.before-restore/$d /var/lib/aether/; fi; done
	;;
esac
stat -c '%N %F' /var/lib/aether /var/lib/cloudfield /var/lib/cloudfield/aether.db /var/lib/cloudfield/cloudfield.db /var/lib/aether/aether.db 2>&1
systemctl start aether-server
sleep 5
systemctl is-active aether-server
journalctl -u aether-server --since "-1min" --no-pager -p warning | tail -n 20
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key
sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs'
su - trial -c "cloudfield sessions" > /dev/null
echo "client exit $?"
```

Run it for each of `pre-whole`, `pre-list`, `post-whole-new`,
`post-list-old` with each of `plain`, `keep`, `steps`, and once more on a
mount-point host (M's data disk) with the plan's mount-point block in place of
`steps` (`mkdir .before-restore`, the `find ... -exec mv`, `tar ...
--strip-components=3`, the copy-back; plan 913-920).

Observe: tar's exit status; what the two paths are; whether the server
starts; the host key fingerprint against `key-archive.txt` and the live
key; the row count; whether the trial user's client still connects (it pins
the host key; a new key fails with `knownhosts: key mismatch`,
`docs/quickstart.md` "Starting over").

Q21, the set-aside directories: after each `steps` restore that starts,
compare `ls /var/lib/aether` with `ls /var/lib/cloudfield.before-restore`,
and the journal's warnings with those of a `plain` restore of the same
archive over the live directory (today's behaviour). A warning or error that
names `invites/`, `assistant/`, `evidence/` or `connector/` only in the
`steps` run answers Q21. Not known whether any appears.

Expected if the design holds (**not run** on a server): what the scratch
table shows; a server restored by the steps starts on the backup's database
with the archive's key or the copied-back one, and the client connects.

Then: confirmed list-archive failures change the restore steps (a
`mkdir /var/lib/aether` after removing the dangling link, before `tar x`, for
an archive without a directory member) and "What breaks" (old-name lists
store the link; the R2 release note must say to back up by the new names).
No (c).

Cleanup, `/root/trial/f2-clean.sh`:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
systemctl stop aether-server
rm -rf /var/lib/cloudfield.before-restore
rm -rf /var/lib/cloudfield
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
if [ -d /var/lib/aether ]; then rm -rf /var/lib/aether; fi
cp -a "$TRIAL/live-copy" /var/lib/aether
rm /var/lib/aether/aether.db
mv /var/lib/aether/cloudfield.db /var/lib/aether/aether.db
systemctl start aether-server
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key
```

(`live-copy` holds the post-move layout; the last two `mv`/`rm` lines put
the database back under its old name.)

### M1. `umount` with live sessions (Q10)

Needs: each guest with the data directory on `/dev/vdb` from before the
install (the AWS recipe, `docs/install.md:173-180` at `v0.10.0`: `mkfs.xfs`,
`mkdir -p /var/lib/aether`, `mount <device> /var/lib/aether`, no fstab line),
a running container session; and `kvm` with a running VM session on its own
data disk (a loop device is enough there, no reboot).

Already shown (**scratch run**, `/tmp/nuh/trial1/umount-held.sh` under
`unshare -rm`): a child in its own mount namespace with private propagation,
as a container is, bind-mounts a directory of a tmpfs and holds a file open
through it; `umount` of the tmpfs in the parent namespace **succeeds**, the
child still reads the file, and the parent sees an empty mount point. The plan
assumes the opposite: "`umount` fails while a session container or VM ...
holds a file there" (plan 812-814).

`/root/trial/m1.sh`:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
ctr=$(docker ps -q --filter label=aether.managed=true | head -n 1)
systemctl stop aether-server
umount /var/lib/aether
echo "umount exit $?"
findmnt -n /var/lib/aether
grep -c "$(lsblk -no MAJ:MIN "$DEV" | tr -d ' ')" /proc/*/mountinfo 2>/dev/null | grep -v ':0$' | head
docker exec "$ctr" tail -n 1 /workspace/tick.log
sleep 3
docker exec "$ctr" tail -n 1 /workspace/tick.log
mkdir -p /var/lib/cloudfield
mount "$DEV" /var/lib/cloudfield
echo "second mount exit $?"
tail -n 1 /var/lib/cloudfield/checkouts/*/tick.log 2>/dev/null | tail -n 2
umount /var/lib/cloudfield
rmdir /var/lib/cloudfield
mount "$DEV" /var/lib/aether
systemctl start aether-server
```

On `kvm`, add for the VM: `nsenter -t $(systemctl show -p MainPID --value
aether-vm-$KEY.service) -m findmnt -R /var/lib/aether` before and after the
`umount`, and the `agent-alive` check (3.4) after the server is back.

Observe: `umount`'s exit status; whether the container's ticks advance while
the host has no mount; whether the device mounts again at
`/var/lib/cloudfield` while still held in the container's namespace, and the
container's latest tick is visible there (same filesystem); the VM's view.

Expected by the plan (**not run**): `umount` fails with `target is busy`
and nothing changes. The scratch run suggests it succeeds for containers.

Then: if `umount` succeeds and sessions keep writing to the same filesystem
seen at the new path, the plan's failure line and order change (sessions are
not stopped by it, and "nothing has changed" is no longer the safety net); if
a container or VM loses its files, the by-hand block must stop every session
first, or mount-point hosts fall to (c) (Q10).

Cleanup: the script ends in the start state; if it stopped early, run
`m-reset.sh` (M2).

### M2. The by-hand block with an fstab line, interrupted at each line (Q11)

Needs: each guest, data directory on `/dev/vdb` with an fstab line
`UUID=<uuid> /var/lib/aether xfs defaults 0 2` and `systemctl
daemon-reload` before the server is installed.

The plan's block (plan 817-827) has nine lines; the ninth,
`migrate-names`, needs new code. The trial runs lines 1 to `k`, treats line
`k+1` as the one that failed, optionally starts the server ("started too
early", plan 855-858), then runs the undo block (plan 839-847) without its
`migrate-names --undo` line. `k=8` with no undo, followed by `systemctl
daemon-reload` and a start, is the finished state a `v0.10.0` server can
reach (data directory read through the link onto the disk at its new path).

`/root/trial/m2.sh <k> <early: yes|no> <undo: yes|no>`:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
k=$1
early=$2
undo=$3
state() {
	echo "-- $1"
	findmnt -n /var/lib/aether
	findmnt -n /var/lib/cloudfield
	stat -c '%N %F' /var/lib/aether /var/lib/cloudfield 2>&1
	ls -A /var/lib/aether/ 2>&1 | head -n 5
	systemctl is-active aether-server
	systemctl list-units --all --no-pager 'var-lib-*.mount'
	ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key 2>&1
	sqlite3 -readonly /var/lib/aether/aether.db 'select count(*) from runs' 2>&1
}
step() {
	n=$1
	shift
	if [ "$n" -le "$k" ]; then echo "line $n: $*"; "$@"; echo "  exit $?"; fi
}
state before
step 1 systemctl stop aether-server
step 2 umount /var/lib/aether
step 3 grep -q '[[:space:]]/var/lib/aether[[:space:]]' /etc/fstab
step 4 sed -i.before-cloudfield 's#[[:space:]]/var/lib/aether[[:space:]]# /var/lib/cloudfield #' /etc/fstab
step 5 mkdir /var/lib/cloudfield
step 6 mount /var/lib/cloudfield
step 7 rmdir /var/lib/aether
step 8 ln -s cloudfield /var/lib/aether
state "after line $k"
if [ "$early" = yes ]; then
	systemctl start aether-server
	sleep 5
	state "server started after line $k"
	journalctl -u aether-server --since "-1min" --no-pager | tail -n 20
	journalctl -b --since "-1min" --no-pager | grep -i 'mount\|var-lib' | tail -n 20
fi
if [ "$undo" = yes ]; then
	if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
	if findmnt -n /var/lib/cloudfield >/dev/null; then umount /var/lib/cloudfield; fi
	if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; fi
	if [ -f /etc/fstab.before-cloudfield ]; then mv /etc/fstab.before-cloudfield /etc/fstab; fi
	mkdir -p /var/lib/aether
	mount /var/lib/aether
	systemctl start aether-server
	sleep 5
	state "after undo"
fi
```

Run, recording each output in full:

```sh
for k in 1 2 3 4 5 6 7 8; do sh /root/trial/m2.sh $k no yes > /root/trial/m2-$k-no.log 2>&1; done
for k in 1 2 3 4 5 6 7 8; do sh /root/trial/m2.sh $k yes yes > /root/trial/m2-$k-yes.log 2>&1; done
sh /root/trial/m2.sh 8 no no > /root/trial/m2-finish.log 2>&1
```

After `m2-finish`, run `systemctl daemon-reload`, `systemctl start
aether-server`, the state function's lines by hand, then the undo block.
Repeat the whole set with files left under the mount point (a start without
the disk, plan 852-854): before the run, `umount /var/lib/aether`, `mkdir -p
/var/lib/aether/ssh`, `echo left > /var/lib/aether/left-behind`, `mount
/var/lib/aether`; line 7 (`rmdir`) then fails.

Observe, for each run: whether the "after undo" state has the disk at
`/var/lib/aether`, no `/var/lib/cloudfield`, the same fingerprint and row
count as "before", and the server active. For the early starts: whether
systemd mounts the disk again at `/var/lib/aether` on its own (the generator's
`var-lib-aether.mount` is still loaded, since the block runs no
`daemon-reload`, and `StateDirectory=aether` requires mounts for its path);
what it does once `/var/lib/aether` is a link (line 8); whether `mount
/var/lib/cloudfield` prints util-linux's hint that systemd still uses the old
fstab.

Expected by the plan (**not run**): every undo ends in the start state with
the same key; an early start before line 5 makes a new database and key on
the empty `/var/lib/aether` (`v0.10.0` has no guards; with PR 1 guard (d) or
(a) refuses from line 5). Not known: the implicit mount dependency may
instead mount the disk again at `/var/lib/aether` when the server starts,
which would turn the "new database" outcome into a double mount; and at
line 8, systemd's handling of a mount unit whose `Where=` is now a link.

Then: each run that does not end in the start state with the same key names a
line whose failure text or undo must change; one that cannot be brought back
by any undo is the (c) answer in Q11 for mount-point hosts.

Reset after a run that did not end in the start state, `/root/trial/m-reset.sh`:

```sh
#!/bin/sh
set -u
systemctl stop aether-server
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
if findmnt -n /var/lib/cloudfield >/dev/null; then umount /var/lib/cloudfield; fi
if findmnt -n /var/lib/aether >/dev/null; then umount /var/lib/aether; fi
if [ -d /var/lib/cloudfield ]; then rmdir /var/lib/cloudfield; fi
if [ -f /etc/fstab.before-cloudfield ]; then mv /etc/fstab.before-cloudfield /etc/fstab; fi
systemctl daemon-reload
mkdir -p /var/lib/aether
mount /var/lib/aether
systemctl start aether-server
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key
```

If `rmdir /var/lib/cloudfield` fails because an early start wrote there, or
files a start without the disk left sit under `/var/lib/aether`, move them to
`/root/trial/left-<k>` with `mv` and record them; do not delete them before
they are listed in the results.

### M3. No fstab line (Q12)

Needs: as M2 without the fstab line (the mount from `docs/install.md:177-179`
at `v0.10.0`).

`/root/trial/m3.sh <k> <early> <undo>` is `m2.sh` with these lines
(plan 860-864: the `grep` and `sed` lines are left out, the mount names the
device):

```sh
step 1 systemctl stop aether-server
step 2 umount /var/lib/aether
step 3 mkdir /var/lib/cloudfield
step 4 mount "$DEV" /var/lib/cloudfield
step 5 rmdir /var/lib/aether
step 6 ln -s cloudfield /var/lib/aether
```

and the undo's mount line `mount "$DEV" /var/lib/aether`. Run `k` from 1 to
6, early `no` and `yes`. Observe and expected as M2; with no fstab line there
is no generated mount unit, so an early start is expected to see an empty
`/var/lib/aether` (**not run**).

Cleanup: `m-reset.sh` with its mount line as `mount "$DEV" /var/lib/aether`.

### M4. A `var-lib-aether.mount` unit (Q12)

Needs: as M2 without the fstab line, with
`/etc/systemd/system/var-lib-aether.mount`:

```sh
printf '%s\n' '[Mount]' "What=/dev/disk/by-uuid/$(blkid -s UUID -o value "$DEV")" 'Where=/var/lib/aether' 'Type=xfs' '[Install]' 'WantedBy=local-fs.target' > /etc/systemd/system/var-lib-aether.mount
systemctl daemon-reload
systemctl enable --now var-lib-aether.mount
```

The plan prints no steps here; the operator writes
`var-lib-cloudfield.mount` (plan 865-868). The trial's operator steps,
`/root/trial/m4.sh`:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
systemctl stop aether-server
systemctl stop var-lib-aether.mount
echo "stop mount exit $?"
systemctl disable var-lib-aether.mount
sed 's#Where=/var/lib/aether#Where=/var/lib/cloudfield#' /etc/systemd/system/var-lib-aether.mount > /etc/systemd/system/var-lib-cloudfield.mount
systemctl daemon-reload
systemctl enable --now var-lib-cloudfield.mount
echo "new mount exit $?"
rmdir /var/lib/aether
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 5
systemctl list-units --all --no-pager 'var-lib-*.mount'
findmnt -n /var/lib/aether
findmnt -n /var/lib/cloudfield
systemctl is-active aether-server
ssh-keygen -lf /var/lib/aether/ssh/host_ed25519_key
journalctl -b --since "-2min" --no-pager | grep -i 'var-lib' | tail -n 20
```

Run it twice: with `var-lib-aether.mount` left on disk (disabled), and with it
removed before the `daemon-reload`.

Observe: whether starting the server pulls in the disabled
`var-lib-aether.mount` (through `StateDirectory=aether`'s mount dependency)
and what systemd does with `Where=/var/lib/aether` when that path is a link.

Expected (**not run**): not known; the plan does not address the old unit
file.

Then: if the old unit is started, the plan's `.mount` advice must say to
remove it; if that leaves the disk mounted twice or the start fails, the
advice gains that step. No (c) unless no order of steps works.

Cleanup, `/root/trial/m4-clean.sh`:

```sh
#!/bin/sh
set -u
systemctl stop aether-server
systemctl disable --now var-lib-cloudfield.mount
rm /etc/systemd/system/var-lib-cloudfield.mount
if [ -L /var/lib/aether ]; then rm /var/lib/aether; fi
mkdir -p /var/lib/aether
systemctl daemon-reload
systemctl enable --now var-lib-aether.mount
systemctl start aether-server
```

(If the second run removed `var-lib-aether.mount`, write it again with the
`printf` above first.)

### M5. A reboot at each line (Q13)

Needs: the guests (a reboot ends a hosted runner's job).

For each of M2 (`k` 1 to 8), M3 (`k` 1 to 6) and M4 (after each of its
lines): run to `k`, then `systemctl reboot`; after the boot, run M2's
`state` lines by hand and `journalctl -b -u aether-server --no-pager | head
-n 30`, then the undo block (or `m4-clean.sh`), then `state` again.

Observe: after the boot, where the disk is mounted, whether the server
started on its own (it is enabled), on which directory, with which host key.

Expected by the plan (**not run**): after line 4 of M2 the boot mounts the
disk at `/var/lib/cloudfield` while `data-dir` is `/var/lib/aether`;
`v0.10.0` starts on whatever `/var/lib/aether` holds (empty: new database and
key, as when a mount is lost today; PR 1's guard (a) would refuse). The
undo block then brings back the old state; the new key it made stays in the
files on the root disk under `/var/lib/aether` and is hidden by the mount.

Then: a boot state the undo cannot bring back with the original key is the
(c) answer in Q13 for mount-point hosts.

Cleanup: `m-reset.sh`.

### V1. A saved VM, link only (Q16 A)

Needs: `kvm`, a saved VM (3.4, `v0.sh` done).

`/root/trial/v1.sh`:

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
systemctl start aether-server
sleep 10
su - trial -c "cloudfield resume $VSID"
echo "resume exit $?"
u=aether-vm-$KEY.service
systemctl show -p ActiveState,TemporaryFileSystem,BindPaths,BindReadOnlyPaths "$u"
nsenter -t "$(systemctl show -p MainPID --value "$u")" -m ls -la /var/lib/aether /var/lib/cloudfield "/var/lib/cloudfield/vm/$KEY"
su - trial -c "cloudfield ssh $VSID 'kill -0 \$(cat /tmp/agent.pid) && echo agent-alive'"
journalctl -u aether-server --since "-5min" --no-pager | grep -i 'restore\|vm runtime\|from its disk' | tail -n 20
```

Here `data-dir` stays `/var/lib/aether`, so the unit gets
`TemporaryFileSystem=/var/lib/aether:ro` with that path a link: what systemd
mounts the tmpfs on is part of what the case shows.

Observe: `resume`'s exit; the unit's properties; what the unit's namespace
sees at both paths; `agent-alive`; the server's restore lines.

Expected (**not run**): not known. This is the move a person can make today
without new code; a failure here warns operators against it, it does not
decide the plan.

Cleanup, `/root/trial/v-clean.sh` (all V cases):

```sh
#!/bin/sh
set -u
. /root/trial/env.sh
su - trial -c "cloudfield close $VSID --outcome abandoned"
systemctl stop aether-server
cloudfield-server config set data-dir /var/lib/aether
rm /var/lib/aether
mv /var/lib/cloudfield /var/lib/aether
systemctl start aether-server
```

Each V case after V1 starts from a new saved VM: rerun the client script's
`cloudfield session` line as trial, put the new ids in `env.sh`, run `v0.sh`.

### V2. A saved VM, PR 3's rewrite done by hand (Q16 B, B+): decisive

Needs: `kvm`, a fresh saved VM, `sqlite3`, `jq`, `qemu-img`.

Part B is what the plan's PR 3 does (plan 759-770), by hand: data directory
exchanged and linked, `data-dir` set to the new path, every string in
`vm.json` rewritten except the `resumed` keys (map keys are not strings to
`jq`'s `..`, so they stay), `launch.json` rewritten including its `reveal`
keys, the three stored-path columns and absolute alternates rewritten.
`/root/trial/v2.sh`:

```sh
#!/bin/sh
set -eu
. /root/trial/env.sh
systemctl stop aether-server
mv /var/lib/aether /var/lib/cloudfield
ln -s cloudfield /var/lib/aether
n=/var/lib/cloudfield/vm/$KEY
jq '(.. | strings) |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")' "$n/vm.json" > "$TRIAL/vm.json.new"
cat "$TRIAL/vm.json.new" > "$n/vm.json"
jq '(.. | strings) |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/") | if .reveal then .reveal |= with_entries(.key |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")) else . end' "$n/launch.json" > "$TRIAL/launch.json.new"
cat "$TRIAL/launch.json.new" > "$n/launch.json"
sqlite3 /var/lib/cloudfield/aether.db "UPDATE runs SET worktree = replace(worktree, '/var/lib/aether/', '/var/lib/cloudfield/'); UPDATE run_repos SET worktree = replace(worktree, '/var/lib/aether/', '/var/lib/cloudfield/'); UPDATE member_merges SET archive_path = replace(archive_path, '/var/lib/aether/', '/var/lib/cloudfield/');"
grep -rl --include=alternates /var/lib/aether/ /var/lib/cloudfield/repos > "$TRIAL/alternates.txt" || true
while read -r f; do sed -i 's#/var/lib/aether/#/var/lib/cloudfield/#g' "$f"; done < "$TRIAL/alternates.txt"
cloudfield-server config set data-dir /var/lib/cloudfield
grep -c /var/lib/aether/ "$n/vm.json" "$n/launch.json" || true
systemctl start aether-server
sleep 10
su - trial -c "cloudfield resume $VSID" || echo "resume failed"
u=aether-vm-$KEY.service
systemctl show -p ActiveState,TemporaryFileSystem,BindPaths,BindReadOnlyPaths "$u"
nsenter -t "$(systemctl show -p MainPID --value "$u")" -m ls -la /var/lib/aether "/var/lib/cloudfield/vm/$KEY"
su - trial -c "cloudfield ssh $VSID 'kill -0 \$(cat /tmp/agent.pid) && echo agent-alive'" || echo "agent gone"
journalctl -u aether-server --since "-5min" --no-pager | grep -i 'restore\|vm runtime\|from its disk' | tail -n 20
```

(The table and column names are those of `internal/store/migrate.go` at
`v0.10.0`: `runs.worktree`, `run_repos.worktree`,
`member_merges.archive_path`.)

Observe: `BindPaths` names no `/var/lib/aether`; the namespace's
`/var/lib/aether` is a link that reaches the bound VM directory; the agent's
process survived (`agent-alive`, and no timeline note that the session
"started from its disk", `docs/failure-handling.md:1338-1341`); no `restore
VM` error in the journal. On failure, the restore error names which path
Cloud Hypervisor could not open: one of `snapshot/config.json`'s disks, a
qcow2 backing file (`v0/backing.txt`), or a `vsock.sock_<port>` target
(`v0/vsock.txt`).

Expected if the design holds (**not run**): the wake succeeds with the
agent alive; the three files left naming `/var/lib/aether/...` resolve
through the link, which lies outside the unit's tmpfs at
`/var/lib/cloudfield` (plan 766-770).

Part B+ (only if B fails): repeat on a new saved VM with three more rewrites
before the start, then the same checks:

```sh
s=/var/lib/cloudfield/vm/$KEY/snapshot
jq '(.. | strings) |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")' "$s/config.json" > "$TRIAL/config.json.new"
cat "$TRIAL/config.json.new" > "$s/config.json"
jq '.resumed |= (if . then with_entries(.key |= gsub("/var/lib/aether/"; "/var/lib/cloudfield/")) else . end)' "/var/lib/cloudfield/vm/$KEY/vm.json" > "$TRIAL/vm.json.new"
cat "$TRIAL/vm.json.new" > "/var/lib/cloudfield/vm/$KEY/vm.json"
```

and, for each disk in `v0/backing.txt` whose backing names
`/var/lib/aether/`, `qemu-img rebase -u -F raw -b <new backing path> <disk>`
(qemu-img(1), `rebase -u` changes only the name), and for each
`vsock.sock_<port>` link, `ln -sfn <new target> <link>`. The `resumed` keys
must equal the snapshot's disk paths or a wake drops the saved state
(`save.go:320-328`), hence the second `jq`.

Then: B passes: step 3 stands as written. B fails and B+ passes: PR 3
rewrites the three too (the plan's stated fallback, plan 553-555). B+ fails:
the (c) answer in Q16 for VM hosts.

Cleanup: `v-clean.sh`.

### V3. A VM running at the move, saved and woken after it (Q17)

Needs: `kvm`, a VM session awake (`cloudfield resume $VSID` after its save,
or a new session within its first minute).

Run `v2.sh` part B's lines up to `systemctl start aether-server` while the VM
runs (the server stop leaves it running, `docs/failure-handling.md:1363`).
Then:

```sh
su - trial -c "cloudfield ssh $VSID 'kill -0 \$(cat /tmp/agent.pid) && echo agent-alive'"
until [ -d "/var/lib/cloudfield/vm/$KEY/snapshot" ]; do sleep 5; done
su - trial -c "cloudfield resume $VSID"
systemctl show -p BindPaths "aether-vm-$KEY.service"
su - trial -c "cloudfield ssh $VSID 'kill -0 \$(cat /tmp/agent.pid) && echo agent-alive'"
```

The first `cloudfield ssh` counts as activity; the save comes a minute after
it ends.

Observe and expected: as V2. The running VM's unit kept the namespace it
was started with; its monitor read `launch.json` at start (plan 786-789).

Cleanup: `v-clean.sh`.

### V4. Cold starts after the move (Q18)

Needs: `kvm` after V2 part B (moved, `data-dir` new).

Launch a new session as trial (`cloudfield session cold --workspace demo
--agent fake`) and read its unit's `BindPaths`. For a session from before the
move, `cloudfield close <session-id> --outcome abandoned`, then **Relaunch**
it from the dashboard (a relaunched VM starts from its disk,
`docs/failure-handling.md:1273-1277`, `:1323-1325`; a CLI command for
Relaunch: not known at `v0.10.0`, check `cloudfield help`). Read its unit's
`BindPaths`.

Expected if the design holds (**not run**): no `/var/lib/aether` in either
unit's `BindPaths`; a cold boot rebuilds `Reveal` from `vm.json`
(`internal/runtime/vm/engine.go`, plan 689-690).

Cleanup: `v-clean.sh`, then close the new session.

### U1. A released updater on the hand-moved layout (Q19)

Needs: `g249` and `g255`, a server installed from `v0.9.0` (3.2 with
`v0.9.0` in both places of the install line), a session, then layout H
(3.5). `v0.9.0` and `v0.10.0` make the same `systemctl` calls
(`internal/serverupdate/host.go:101,129` on both tags).

`/root/trial/u1.sh`:

```sh
#!/bin/sh
set -u
ls -l /usr/local/bin/ | grep -E 'aether|cloudfield'
cloudfield-server update --version v0.10.0
echo "update exit $?"
ls -l /usr/local/bin/ | grep -E 'aether|cloudfield'
systemctl show -p Id,ActiveState,MainPID aether-server
readlink /proc/$(systemctl show -p MainPID --value aether-server)/exe
sha256sum /usr/local/bin/cloudfield-server /usr/local/bin/*.prev
su - trial -c "cloudfield server update --status"
```

Observe: the update's own step lines (`docs/install.md:812-827` at
`v0.10.0`); which names are files, links and `.prev` after it; the running
executable; the update status.

Expected if the design holds (**not run**): the update replaces the real
files through the links (`.prev` takes the real names,
`cloudfield-server.prev` and `cloudfield.prev`, plan 1204-1205), restarts
through the alias, and the unit runs the new `cloudfield-server`.

Then: a link replaced by a file, or the unit running a binary other than
the one the status names, is the (c) answer in Q19.

Cleanup: `layout-h-undo.sh`, then remove any `.prev` the case created (one
`rm` per file, after listing them in the results).

### U2. The documented manual rollback on the hand-moved layout (Q20)

Needs: U1 done (so `.prev` files exist). The block, as `docs/install.md:915-922`
at `v0.10.0` gives it:

```sh
sudo systemctl stop aether-server
sudo mv /usr/local/bin/aether-server.prev /usr/local/bin/aether-server
sudo mv /usr/local/bin/aether.prev /usr/local/bin/aether
sudo rm -f /var/lib/aether/aether.db-wal /var/lib/aether/aether.db-shm
sudo mv /var/lib/aether/server-update/aether.db.pre-update /var/lib/aether/aether.db
sudo systemctl start aether-server
```

Run it line by line twice: (a) as U1 left the host; (b) after `mv
/usr/local/bin/cloudfield-server.prev /usr/local/bin/aether-server.prev` and
the same for `cloudfield.prev`, the state a host has when an update before
the move left `aether-server.prev` and nothing renamed it (review 01 #5). Run
the two database lines only if `aether.db.pre-update` exists, as the doc
says; after a committed update it does not (`Commit` removes the snapshot,
`trial.go:392`), so those lines are not exercised here (closing list).

Observe after each line: its exit status; `ls -l /usr/local/bin | grep -E
'aether|cloudfield'`; after the start, `readlink /proc/<MainPID>/exe` and
`sha256sum` of it against the `v0.9.0` and `v0.10.0` files.

Expected if the design holds (**not run**): (a) the first `mv` fails with
`cannot stat '/usr/local/bin/aether-server.prev'` and nothing is replaced
(plan 1218-1221). (b) the first `mv` replaces the `aether-server` link with
the old binary, while the unit's `ExecStart` names `cloudfield-server`, so
the new build keeps running (the reason PR 3 renames `.prev`).

Then: as expected, the plan's `.prev` rename and its new rollback line stand.
No (c).

Cleanup: `layout-h-undo.sh`, after putting each moved file back by hand from
the listing.

## 5. Needs new code

Not designed here; each needs a pull request's code first.

- `migrate-names` itself: each step, the command killed after each step, rerun, `--undo`, rerun (PR 3).
- Guards (a) to (e) refusing a start, and their messages (PR 1).
- The schema step that keeps pre-R1 binaries off a moved host (PR 1).
- The store opening whichever name is the real file; `cloudfield.db.pre-update`; both snapshot names removed before a swap (PR 1).
- A trial rollback after the move restoring `cloudfield.db.pre-update`; `closeByHand` with the old binary put back (needs a release built to fail its trial).
- The manual rollback's two database lines (need a failed, uncommitted update).
- An update staged just before `migrate-names` (`swap.json` open) and the refusal after the stop (PR 3).
- The restart acceptance probes across `migrate-names`, on `TestIntegrationRestartAcceptance`'s matrix.
- `LinkUnit`, `UnitOutdated` and `SliceOutdated` per layout; an old `install` writing the old unit text through the link on a moved host (PR 1, PR 2).
- New containers and VMs choosing `cloudfield.slice`; freeze and stats of a VM in either slice (PR 1).
- `install.sh` and `deploy.sh` resolving links, and refusing pre-R1 releases on a moved host (PR 2).
- A self-referencing link read as absent by PR 1's readers.
- How long `migrate-names` keeps the server down.
- Rows under both prefixes through every reader of `Worktree` and `archive_path` (PR 1).
- The R2 release-note wording of the restore steps, against F2's results (PR 5).

## 6. Results

One row per case and host. Fill in when run.

| Case | Host | systemd (`systemctl --version`) | Observed (command and its output, or the log file) | Verdict (as designed / differs / blocks) | Plan change |
| --- | --- | --- | --- | --- | --- |
| S1 | g249 | | | | |
| S1 | g252 | | | | |
| S1 | g255 | | | | |
| S2 | | | | | |
| S3 | | | | | |
| S4 | | | | | |
| S5 | | | | | |
| S6 | | | | | |
| S7 | | | | | |
| P1 | | | | | |
| F1 | | | | | |
| D1 | | | | | |
| F2 | | | | | |
| M1 | | | | | |
| M2 k=1..8, early no/yes | | | | | |
| M3 k=1..6 | | | | | |
| M4 | | | | | |
| M5 | | | | | |
| V1 | kvm | | | | |
| V2 B | kvm | | | | |
| V2 B+ | kvm | | | | |
| V3 | kvm | | | | |
| V4 | kvm | | | | |
| U1 | | | | | |
| U2 | | | | | |

## 7. Time and order

Three cases can each sink the host move on their own:

1. **D1** (Docker binds after the move): every container session on every
   moved host depends on it, and Docker's recorded sources cannot be
   rewritten. One guest, about 1 hour after setup.
2. **V2** (a saved VM woken after PR 3's rewrite, by hand): every VM host
   saves idle sessions every 5 minutes by default, so every one has saved
   VMs at the move. `kvm`, about 2 hours including V0's baseline.
3. **M1 with M2** (`umount` under live sessions, then the by-hand block
   interrupted at each line): the scratch run already contradicts the
   block's first safety assumption. One guest, about 3 hours for M1 and
   M2's 17 runs.

Order for the earliest decisive answers:

| Order | Work | Time |
| --- | --- | --- |
| 1 | `kvm` and the three guests; 3.2 on each guest, 3.4 on `kvm` | 2 h |
| 2 | S1 and S2 on all three guests (cheap; S1 could also force (c)) | 1 h |
| 3 | D1 on `g255`, then `g249`, `g252` | 1.5 h |
| 4 | V0, V2 B (and B+ if B fails) on `kvm` | 2 h |
| 5 | M1, M2 on `g255` | 3 h |
| 6 | S3 to S7, P1, F1 on all three | 2 h |
| 7 | F2 on `g255`, then the mount-point restores | 2 h |
| 8 | V1, V3, V4 | 2 h |
| 9 | M2 on `g249`, `g252`; M3, M4 | 4 h |
| 10 | M5 reboots | 2 h |
| 11 | U1, U2 (`v0.9.0` install on `g249`, `g255`) | 2 h |

About 23 hours, three working days for one person; the three decisive cases
are answered on the first day. These are estimates, not measurements.
