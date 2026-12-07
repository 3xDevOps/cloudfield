# Trial 1 results: the server host move against v0.10.0

Run `<run>`, 2026-12-03, on Azure test machines in `<group>`
made for this run and deleted after it. Design:
[01-systemd-harness.md](01-systemd-harness.md). Scripts:
[scripts-01/](scripts-01/). Nothing here used new code; every server is the
released `v0.10.0` (and `v0.9.0` for U1), installed with
`install.sh --version <tag> --role none`, then `cloudfield-server install`.

## Hosts

The design's nested guests were replaced by Azure machines of each release
(at most two at a time; the third version by replacing one). Every host is
`Standard_D2s_v4` (2 vCPU, 7.9 GiB): `Dsv5`/`Dv5` are not offered to this
subscription in `eastus` (`az vm list-skus` lists no `*_v5`), and the first
try with `Standard_D2s_v5` failed with `SkuNotAvailable`. `Dsv4` has
`/dev/kvm` on every host.

| Host | Image | `systemctl --version` | `uname -r` | Ran |
| --- | --- | --- | --- | --- |
| kvm (255) | Ubuntu 24.04.5 LTS | `systemd 255 (255.4-1ubuntu8.19)` | `7.0.0-1020-azure` | D1, V0-V4, M1-M5, S1-S7, P1, F1, F2, U1, U2 |
| g249 | Ubuntu 22.04.5 LTS | `systemd 249 (249.11-0ubuntu3.23)` | `6.8.0-1073-azure` | D1, S1-S7, P1, F1, M1-M5, F2 |
| g252 | Debian 12 | `systemd 252 (252.39-1~deb12u2)` | `6.1.0-57-cloud-amd64` | D1 (runc), S1-S7, P1, F1, M1-M4 |
| u249 | Ubuntu 22.04.5 LTS | `systemd 249 (249.11-0ubuntu3.23)` | as g249 | U1, U2 |

Docker from `get.docker.com` (the convenience script on
docs.docker.com/engine/install). Sysbox: installed by `cloudfield-server
install` on 249 and 255; refused on Debian 12 (below), so 252 ran `runc`
only. Data disk for M: a 32 GB Azure disk, `mkfs.xfs` defaults, named by
`/dev/disk/azure/scsi1/lun0` (Azure swaps `/dev/sda` and `/dev/sdb` across
boots). The install ran on the root disk first; the data directory was then
copied onto the disk (`cp -a`) and mounted, standing in for "on the disk
from before the install".

## Results

Verdict: **as designed** (the design's expectation holds), **differs** (it
does not, and the plan changes), **new** (the design had no expectation).
No case gave the answer that sends decision 2 to (c).

| Case | systemd | Observed | Verdict | Plan change |
| --- | --- | --- | --- | --- |
| D1 | 249, 252 (runc), 255 | Two stand-in containers bound under `/var/lib/aether/` keep writing through the move and a `docker restart` (runc, sysbox-runc); a pre-move session keeps running through the move and a server restart, and a `docker restart` of its container ends it (`agent exited 143`); `docker inspect` keeps `/var/lib/aether/...`. With `data-dir` still `/var/lib/aether` (a link) every new session fails: `rootfs: "aether" is not a directory`. With `data-dir /var/lib/cloudfield` new sessions run, all sources `/var/lib/cloudfield/...`. | as designed (binds); differs (new sessions) | Step 3 sets `data-dir` in the same stop, which it does; but "All resolve through a link at the old name" is false for released binaries: any state where `data-dir` names the link (by-hand block's finished state, restore steps, layout H) cannot launch sessions on `v0.10.0`. |
| V2 B | 255 | Saved VM, data directory exchanged and linked, `vm.json`, `launch.json`, three columns rewritten, `data-dir` new: `resume` exit 0, `agent-alive`, same guest boot id, uptime continuous. `snapshot/config.json`, backing names, `vsock.sock_*` targets still name `/var/lib/aether/...` and resolve through the link. | as designed | Step 3 stands. B+ not needed. |
| M1 | 249, 252, 255 (containers); 255 (VM) | Containers: `umount /var/lib/aether` exits 0 under a live session (runc and sysbox-runc); the session keeps writing; the disk mounts again at `/var/lib/cloudfield` with its newest tick; session survives. VM: `umount: /var/lib/aether: target is busy.` (exit 32). | differs | The block's first failure line is wrong for containers: `umount` does not notice them. With VM sessions (even closed ones, see M1) it fails. The block must stop or check sessions itself. |
| M2 | 249, 252, 255 | Every undo (k=1..8, early start no/yes) returns the disk at `/var/lib/aether`, no `/var/lib/cloudfield`, same host key, same rows. Early start after k=2..7: systemd mounts the disk again at `/var/lib/aether` (stale `var-lib-aether.mount`, `RequiresMountsFor=`), a double mount at k=6, 7; no new key. Early start after k=8: `var-lib-aether.mount: Mount path /var/lib/aether is not canonical (contains a symlink)`, server not started. Finished + `daemon-reload` + start: 255 runs on the disk through the link; 249, 252 fail `status=238/STATE_DIRECTORY`. Undo's `mount` exits 32 after an early start. | differs | "Started too early" text: re-mount, not a new database. Add `daemon-reload` after the `sed`. Undo: stop the server first, `findmnt` before `mount`. The final start needs `StateDirectory=cloudfield` on 249/252 (S1). |
| M3 | 249, 252, 255 | Early start after k=2..5 makes a new key and an empty database on the root disk; undo mounts over them (original key back on the disk, strays hidden; the undo has no stop, so its start finds the server running on the new key, and which key it then serves was not checked). k=6 early: 255 runs through the link; 249/252 fail 238. 255, k=6 early: the undo's `umount /var/lib/cloudfield` fails (server still running), both mounts left. | as designed (k=2..5); differs (undo) | Undo: stop first; list and move aside what sits under the mount point before mounting. |
| M4 | 249, 252, 255 | Old `var-lib-aether.mount` left disabled: the server start pulls it in, `not canonical (contains a symlink)`, `A dependency job for aether-server.service failed.` Removed: 255 starts; 249/252 fail 238 (old unit text). With `StateDirectory=cloudfield` (249): starts. | new | The `.mount` advice: remove `var-lib-aether.mount`, and only after the unit names `/var/lib/cloudfield`. |
| M5 | 249, 255 | M2 k=4, k=6: boot mounts the disk at `/var/lib/cloudfield`; the server starts on the empty root-disk `/var/lib/aether` with a new key, 0 rows. M2 k=8: 255 runs on the disk through the link, 249 fails 238. M3 k=2: new key. M3 k=6 (no fstab, so nothing mounted after the boot): 255 follows the link into the empty, unmounted `/var/lib/cloudfield` directory and makes a new key and database there; 249 fails 238. Every undo brought the original key back on the disk (`m5-post.sh` has no stop: where the server ran on a new key, which key it served after the undo was not checked). | as designed | Lines 4-7 are a window where a reboot starts a new server identity (PR 1 guards (a), (c) refuse it). Undo after a boot: stop first, move strays aside. |
| S1 | 249, 252 | Link to a live dir, mode 0755, dangling: `Failed at step STATE_DIRECTORY spawning /usr/local/bin/aether-server: Not a directory` (dangling: `No such file or directory`), `status=238/STATE_DIRECTORY`, restart loop. Link kept, nothing created, mode not changed. | differs | No replacement, no empty directory (not the (c) answer), but every old unit text (`StateDirectory=aether`) fails to start on a moved host: an old `install`, the by-hand block before PR 2's unit, a pre-R1 binary. PR 4 adds the error to the by-hand, restore and downgrade texts. |
| S1 | 255 | Live and 0755: server starts through the link (target mode stays 755, not set to 700). Dangling: `Failed to set up special execution directory in /var/lib: No such file or directory`, 238; nothing created. | as designed (live); differs (mode) | None beyond 249's. |
| S2 | 249, 252, 255 | On layout H: `Id=cloudfield-server.service`; `restart`, `show --property=...`, `cat` exit 0 by the old name; `enable aether-server`: `Refusing to operate on alias name or linked unit file: aether-server.service`, exit 1; exe `/usr/local/bin/cloudfield-server`. | as designed | Q2 closes. |
| S3 | 249, 252, 255 | One drop-in under each name, both called `trial.conf`: only the real name's is loaded, in both layouts (`DropInPaths` lists only that one). Run later by PR 4's harness (case `layout-h/dropin-own-name`, 249, 252, 255, layout H): a drop-in under the alias's directory with a file name of its own is loaded, and so is one through a link at the old directory name. | as designed (a different file name is read); the same file name: the real name's wins | Step 3 need not move `aether-server.service.d/*`: those files keep applying under the alias unless `cloudfield-server.service.d/` holds a file of the same name, which hides the old one; it refuses a file name both hold, naming both paths. |
| S4 | 249, 252, 255 | `_COMM=cloudfield-serv`, `SYSLOG_IDENTIFIER=cloudfield-server` (not cut); through a link both are the link's name. `journalctl -u <alias>` prints `-- No entries --`; on H `-u aether-server` shows only lines from before the swap. `pgrep -x cloudfield-serv` matches. | as designed | Release note and decision 5 name these. |
| S5 | 249, 252, 255 | `cloudfield.slice -> aether.slice` loads as its own slice ("Slice /cloudfield", `CPUWeight` not set); units land in `/cloudfield.slice/`. | as designed (second slice) | None. |
| S6 | 249, 252, 255 | Weights 50/50/100/100. Both session slices busy: system .29-.31, user .35-.36, each session slice .17-.18. One: system .34-.37, user .42-.44, aether .21-.22. | as designed | Decision 4's numbers stand. |
| S7 | 249, 252, 255 | `enable` of a unit whose `Alias=` names an existing file: `Failed to enable unit: File ... already exists.`, exit 1, but its `WantedBy=` link was already made. | new | Laptop daemon move: remove the old unit file before `enable`; a failed `enable` needs a `disable`. |
| P1 | 249, 252, 255 | `usermod: user trialomp is currently used by process <pid>`, exit 8. `groupmod -n` exit 0: the busy group is renamed, user and group names split. | differs (groupmod) | Check `pgrep -u` before both, or rename the group only after `usermod` succeeded. |
| F1 | 249, 252, 255 | `RENAME_EXCHANGE` `ok` on ext4, xfs, btrfs (dir/link and file/link); open fd follows; self link: `Too many levels of symbolic links`; mount point: `EBUSY`; across filesystems: `EXDEV`. | as designed | No `EINVAL`: Q9 closes. |
| F2 | 249, 255 | Pre-move list archive by the plan's steps: `tar: var/lib/aether: Cannot mkdir: File exists` (GNU tar 1.35 on 255; in PR 4's harness GNU tar 1.34, Ubuntu 22.04 and Debian 12, prints `Cannot open: No such file or directory` per file member and `Cannot mkdir: No such file or directory` per directory member instead, case `restore-archive/list-by-whole-directory-steps`), exit 2, then a new key, 0 rows, client `knownhosts: key mismatch`. Post-move list by old names: tar exit 0, archive holds `aether.db -> cloudfield.db`, no database. Pre-move whole, plain: lands in a real `/var/lib/aether` the server (`data-dir /var/lib/cloudfield`) does not read. Pre-move whole, steps: start on a missing `/var/lib/cloudfield` makes a new key. | differs (confirms the scratch run) | Restore steps: `mkdir /var/lib/aether` after removing the dangling link; never start before `migrate-names`; R2 note: back up by the new names. |
| V0 | 255 | Saved VM, no move: wake, `agent-alive`, uptime continuous. | as designed | Baseline. |
| V1 | 255 | Link only, `data-dir` old: wake works, `agent-alive`, `vcheck.sh` printed `same-boot`; `TemporaryFileSystem=/var/lib/aether:ro`, binds `/var/lib/aether/...`. Server warns `reconcile member logins error="memberhome: open logins root: rootfs: \"aether\" is not a directory"` and new sessions would fail (D1). Guest preservation unverified: the agent rewrites the boot id file `same-boot` compares against at each launch, and no uptime or `restore_ms` was recorded. | new (sessions); unverified (guest) | Warn operators: a link-only move breaks new sessions. Whether it keeps a saved VM's guest needs a boot id or uptime saved outside the guest before it sleeps. |
| V3 | 255 | VM running at the move (B's rewrite): still running, `agent-alive`; saved after the move in about 100 s; woken: `agent-alive`, `vcheck.sh` printed `same-boot`; its `BindPaths` name no `/var/lib/aether/`. Guest preservation unverified, as in V1. | as designed (binds); unverified (guest) | Rerun with a boot id or uptime saved outside the guest before it sleeps. |
| V4 | 255 | Cold start after the move: `BindPaths` and `TemporaryFileSystem` name only `/var/lib/cloudfield/...`; `launch.json`, `vm.json` hold no `/var/lib/aether/`. Relaunch of a pre-move session: not run. | as designed | None. |
| U1 | 249, 255 | `v0.9.0` on layout H, `cloudfield-server update --version v0.10.0`: exit 0, restarted through the alias, real files `cloudfield-server`, `cloudfield` replaced, links kept, `.prev` take the real names; the unit runs the new file; status `applied v0.9.0 -> v0.10.0`. | as designed | Q19 closes. |
| U2 | 249, 255 | (a) `mv: cannot stat '/usr/local/bin/aether-server.prev'`, nothing replaced. (b) `.prev` renamed back: the `mv` lines replace the `aether-server` and `aether` links with the `v0.9.0` files; the unit still runs `cloudfield-server` (`v0.10.0`); `aether-server version` prints `v0.9.0`. | as designed | The `.prev` rename and the new rollback line stand. |

## Per case: commands and deciding output

Host names, addresses, ids and key material are replaced: `<host>`, `<id>`,
`<key A>` (the original host key), `<key B>` (a new one). Full logs stayed
on the test machines and the run's scratch directory, not in the repository.

### D1 (decisive)

`d1.sh` (255), `d1-statedir-dropin.sh` and `d1-datadir-new.sh` (249, 252:
the old unit cannot start there, S1), `d1-live-session-datadir.sh` (255).

255, `d1.sh`:
```
session container runtime: sysbox-runc
== before move: now T, session tick T
== after move: now T+10 runc T+9 sysbox T+10
mount sources unchanged
restart runc exit 0 / restart sysbox exit 0
== after restart: now T+36 runc T+35 sysbox T+35
... /var/lib/cloudfield/trial-bind /w rw,relatime - ext4 ...
... /var/lib/cloudfield/trial-bind /w rw,relatime,idmapped - ext4 ...
session tick now T+36: T+36
== new session after the move
aether: rpc error -32603: session <id> failed: provisioning: scheduler: resolve member home: memberhome: open root: rootfs: "aether" is not a directory
```
The design's `d1.sh` has no `data-dir` change: that last line is a `v0.10.0`
with `data-dir /var/lib/aether` reading through the link.
`internal/rootfs/rootfs.go:36-38` at `v0.10.0` refuses any path component
that is a symlink. The script's extra `docker restart` of the session
container ended that session (`agent exited 143`): the server treats a stop
of its container as the agent ending, which is not the move.

255, `d1-live-session-datadir.sh` (a session started before the move):
```
pre-move session: state=running tick=T
== move, data-dir still /var/lib/aether: active; pre-move session running, tick advancing
== data-dir set to /var/lib/cloudfield, server restarted: active; pre-move session running, tick advancing
== new session with data-dir new: running, tick advancing
new session's sources: /var/lib/cloudfield/{home-caches,homes,scratch,checkouts,coord,sign,runtime/bin}/...
pre-move session's sources: /var/lib/aether/... (unchanged)
```
249 and 252 (with `StateDirectory=cloudfield` as a drop-in): the same; on
252 only `runc` (no Sysbox: `unknown or invalid runtime name: sysbox-runc`).
249 also: `WARN server: reconcile member logins error="memberhome: open logins
root: rootfs: \"aether\" is not a directory"`.

### V2 (decisive), with V0, V1, V3, V4

A Standard session's VM never saved with the design's quiet agent
(`exec sleep`): the session stays `Working` because nothing ends its turn.
The agent used instead (`setup-quiet-vm-session.sh`) reports the turn idle
the way the pi status plugin does, then stays alive:

```sh
echo $$ > /tmp/agent.pid
cat /proc/sys/kernel/random/boot_id > /tmp/boot_id.at-start
ln -sf /usr/local/bin/aether-internal /tmp/aether-server
/tmp/aether-server report pi --json '{"state":"waiting","reason":"agent idle"}'
exec sleep 1000000
```

It sleeps after about 75 s with `run-sleep-after 1m`. `vcheck.sh` adds the
guest's boot id to the design's `agent-alive` check.

V0, `v0.sh` then `vcheck.sh`: 24 lines of `vm.json`, 30 of `launch.json`,
6 snapshot disks, 4 `vsock.sock_*` links and 6 backing names named
`/var/lib/aether/`; `vm.json` had no `resumed` key at either save. Wake:
`resume exit 0`, `agent-alive`, uptime 111 s since launch.

V2 B, `v2.sh`:
```
left naming /var/lib/aether/: vm.json:0 launch.json:0 snapshot/config.json:1 (one line, all disks)
resume exit 0
agent-alive
same-boot
224.76 ...   (guest uptime, continuous since launch)
wake steps run=<id> total_ms=953.6 ... restore_ms=506.7 ...
BindPaths=-/var/lib/cloudfield/checkouts/<id>:... -/var/lib/cloudfield/homes/<member>:... -/var/lib/cloudfield/vm/<id>:...
TemporaryFileSystem=/var/lib/cloudfield:ro
namespace: /var/lib/aether -> cloudfield
vsock.sock_1023 -> /var/lib/aether/vm/<id>/home.sock   (and 1025, 1026, 1027: unchanged, resolved)
```
B+ was not run: B passed.

V1, `v1.sh`: `resume exit 0`, `agent-alive`, `same-boot`;
`TemporaryFileSystem=/var/lib/aether:ro`, `BindPaths=-/var/lib/aether/...`.

V3, `v3.sh`: `unit after the move: active`, `agent-alive`, `saved after the
move: about 100s`, then `resume exit 0`, `agent-alive`, `same-boot`, `0`
`BindPaths` entries naming `/var/lib/aether/`.

In V1 and V3, `agent-alive` and `same-boot` do not show the guest was
restored: a cold boot starts the agent again, which writes both
`/tmp/agent.pid` and `/tmp/boot_id.at-start` anew
(`setup-quiet-vm-session.sh`), so both checks pass then too. Neither run
recorded the uptime or `restore_ms` V2 has. Guest preservation in V1 and V3
is unverified.

V4, `v4.sh`: `0` entries naming `/var/lib/aether/` in the cold unit's
`TemporaryFileSystem`, `BindPaths`, `BindReadOnlyPaths`; `launch.json:0`,
`vm.json:0`. `cloudfield help` lists `reopen` ("reopen a finished session
that still keeps its sandbox"), no relaunch; Relaunch is dashboard-only and
was not run.

### M1 (decisive)

Containers, `m1.sh <session id>` (all three hosts; 255 shown):
```
session container: sysbox-runc
tick before T now T
umount exit 0
findmnt exit 1 (1 = nothing mounted at /var/lib/aether)
tick while unmounted T+3 now T+4
second mount exit 0
/var/lib/cloudfield/checkouts/<id>/tick.log: T+3
remount exit 0; server active; tick after T+13 now T+14; session Working
```
VM, `m1-vm.sh` (255):
```
unit namespace: /var/lib/aether tmpfs (shared); binds from /dev/sda[/checkouts/<id>], [/vm/<id>], ... (shared,slave)
umount: /var/lib/aether: target is busy.
umount exit 32
```
`fuser -vm /var/lib/aether` then named the server and the
`aether-vm-<id>.service` units (`aether-server vm-monitor`,
`cloud-hypervisor`). Three of those units belonged to sessions closed with
`cloudfield close --outcome abandoned` minutes earlier and were still
running, and three closed container sessions' containers were still `Up
(Paused)`. Until those were stopped by hand, `umount` failed in every M2 run
(first batch discarded).

### M2 (decisive)

`m2.sh <k> <early> <undo>` driven by `m2-all.sh`, `m-reset.sh` between runs,
fstab line `UUID=<uuid> /var/lib/aether xfs defaults 0 2`. 255, one line per
state (A = `/var/lib/aether`, C = `/var/lib/cloudfield`):

```
k=2..5 no : after line k  A=- C=-            server inactive
            after undo    A=disk C=-         active <key A> runs=12
k=6 yes   : started       A=disk C=disk      active <key A> runs=12   (double mount)
            undo mount exit 32               after undo A=disk C=- active <key A>
k=7 yes   : started       A=disk C=disk      active <key A> runs=12   (A recreated and mounted)
k=8 yes   : started       A=link C=disk      inactive
            var-lib-aether.mount: Mount path /var/lib/aether is not canonical (contains a symlink).
            Dependency failed for aether-server.service ... result 'dependency'
finish    : daemon-reload + start: A=link, active <key A> runs=12
```
249 and 252 identical except the finish: `Failed at step STATE_DIRECTORY
spawning /usr/local/bin/aether-server: Not a directory`, `status=238`.
Every "after undo" on all three: disk at A, no C, `<key A>`, same rows.

### M3, M4, M5

M3 (`m3.sh`, `m3-m4-all.sh`), 255:
```
k=2..5 yes: started A=- C=- (or C=disk) active <key B> runs=0; root disk under A: aether.db aether.db-shm aether.db-wal checkouts evidence mirrors
            after undo: A=disk <key A> runs=12; the <key B> files hidden under the mount
k=6 yes   : started A=link active <key A>; undo: rmdir /var/lib/cloudfield exit 1; after undo A=disk C=disk
```
M4 (`m4.sh keep|remove`), 255:
```
keep:   A dependency job for aether-server.service failed. See 'journalctl -xe' for details.
        var-lib-aether.mount: Mount path /var/lib/aether is not canonical (contains a symlink).
        var-lib-aether.mount loaded failed failed; server inactive; RequiresMountsFor=/var/lib/aether
remove: var-lib-cloudfield.mount active; A=link; server active <key A> runs=12
```
M5 (`m5-pre.sh`, `m5-post.sh`, `m5-run.sh`), 255:
```
M2 k=4 after boot: A=- C=disk  active <key B> runs=0   -> undo: <key A>, strays left on root disk
M2 k=6 after boot: A=- C=disk  active <key B> runs=0   -> undo: <key A>
M2 k=8 after boot: A=link C=disk active <key A> runs=12 -> undo: rmdir exit 1, A and C both mounted
M3 k=2 after boot: A=- C=-     active <key B> runs=0   -> undo: <key A>
M3 k=6 after boot: A=link C=unmounted empty dir on the root disk: active <key B> runs=0, database made in /var/lib/cloudfield
```
249: k=4, k=6 and M3 k=2 as 255; every link state (M2 k=8, M3 k=6,
M4 with the old `.mount`) fails 238 or on the dependency and keeps
`<key A>`.

### S1 to S7, P1, F1

`s1.sh` (design plus the stand-in `trial-state.service`), `s-batch1.sh`
(S3, S4 installed, S5, S6, S7, P1, F1), `s-batch2.sh` (layout H, S2, S3, S4
on H, undo).

S1, 249 and 252:
```
'/var/lib/aether' -> 'cloudfield' symbolic link / '/var/lib/cloudfield' directory mode=700
aether-server.service: Failed at step STATE_DIRECTORY spawning /usr/local/bin/aether-server: Not a directory
aether-server.service: Main process exited, code=exited, status=238/STATE_DIRECTORY
```
`systemctl is-active` after `sleep 5` printed `active` or `activating`
between restarts; `NRestarts` and `ExecMainStatus` decide. The stand-in unit
fails the same way in all three states.

S1, 255:
```
== link to a live directory: active, NRestarts=0, /var/lib/cloudfield mode=700
== target mode 0755:         active, NRestarts=0, /var/lib/cloudfield mode=755
== dangling link: (r-server)[<pid>]: aether-server.service: Failed to set up special execution directory in /var/lib: No such file or directory
                  status=238/STATE_DIRECTORY; /var/lib/cloudfield not created
stand-in: live exit 0, mode0755 exit 0, dangling exit 1 (238)
```

S2 (layout H), 255:
```
Id=cloudfield-server.service  Names=cloudfield-server.service aether-server.service
restart exit 0
Restart=on-failure  RestartForceExitStatus=75  SuccessExitStatus=75
cat exit 0
Failed to enable unit: Refusing to operate on alias name or linked unit file: aether-server.service
enable exit 1
/usr/local/bin/cloudfield-server
```

S3, 255: installed `DropInPaths=/etc/systemd/system/aether-server.service.d/trial.conf`,
`TRIAL_DROPIN_OLD=1` only; on H `DropInPaths=.../cloudfield-server.service.d/execstart.conf
.../cloudfield-server.service.d/trial.conf`, `TRIAL_DROPIN_NEW=1` only.

S4, 255: `trial-direct _COMM=cloudfield-serv SYSLOG_IDENTIFIER=cloudfield-server`,
`trial-link _COMM=aether-link SYSLOG_IDENTIFIER=aether-link`; installed:
`journalctl -u cloudfield-server` `-- No entries --`; on H:
`cloudfield-serv cloudfield-server cloudfield-server.service`, `pgrep -x
cloudfield-serv: <pid>`, `pgrep -x aether-server:` nothing.

S5, 255: `Id=cloudfield.slice`, `CPUWeight=[not set]`,
`0::/cloudfield.slice/trial-in-alias.service`, `cloudfield.slice - Slice /cloudfield`.

S6, 255: `aether 50 cloudfield 50 system 100 user 100`; both busy `system
0.286 user 0.356 aether 0.179 cloudfield 0.179`; one busy `system 0.344 user
0.436 aether 0.219`. 249: `.306 .345 .174 .174` and `.370 .418 .212`; 252:
`.300 .349 .176 .175` and `.364 .423 .213`.

S7, 255 (and 249, 252):
```
enable old exit 0
Failed to enable unit: File /home/trial/.config/systemd/user/trial-old.service already exists.
enable new exit 1
default.target.wants: trial-new.service -> ..., trial-old.service -> ...
```

P1, 255 (and 249, 252):
```
usermod: user trialomp is currently used by process <pid>
usermod exit 8
groupmod exit 0
trialomp:x:997:986::/home/trialomp:/usr/sbin/nologin    trialomp2:x:986:
usermod after stop exit 0
```

F1, 255 (and 249, 252): each of ext4, xfs, btrfs: `exchange dir aether with
link cloudfield: ok`, `fd path now: .../cloudfield/aether.db`, `exchange file
aether.db with link cloudfield.db: ok`; `EBUSY` (mount point), `EXDEV`
(across filesystems), `mv`/`rmdir`: `Device or resource busy`.

### F2

`f2.sh` (design plus a `StateDirectory=cloudfield` drop-in and `data-dir
/var/lib/cloudfield`: without them the moved `v0.10.0` cannot start on 249 or
launch the `after-move` session), `f2-restore.sh <archive> <plain|keep|steps>`,
`f2-clean.sh`. 255 (archive rows 1, live rows 2):
```
pre-whole 173 members, var/lib/aether/ dir; pre-list 90, no var/lib/aether/ member
post-whole-old 1 member: var/lib/aether -> cloudfield
post-list-old 95 members: var/lib/aether/aether.db -> cloudfield.db   (tar exit 0, no database)
pre-whole plain : tar 0; /var/lib/aether a directory (backup, rows 1); data-dir reads rows 2: no effect
pre-whole keep  : link kept; cloudfield/aether.db regular beside cloudfield.db; rows 1, <key A>, client ok
pre-whole steps : tar 0; /var/lib/cloudfield missing; start: <key B>, rows 0, client: knownhosts: key mismatch
pre-list plain/keep : link kept; aether.db regular beside cloudfield.db; rows 1, <key A>, client ok
pre-list steps  : tar: var/lib/aether: Cannot mkdir: File exists ... tar exit 2; copied back ssh exit 1;
                  <key B>, rows 0, client: key mismatch
post-whole-new plain/keep/steps: tar 0; <key A>, rows 2, client ok
post-list-old plain/keep: tar 0; rows 2 = the live database (the backup had none)
post-list-old steps: tar exit 2; <key B>, rows 0, client: key mismatch
```
Q21: in the `steps` runs, the set-aside held only `cloudfield.db*` and, for
the failed list restores, `coord home-caches homes runtime scratch` beyond
the restored directory; `journalctl -p warning` named none of `invites/`,
`assistant/`, `evidence/`, `connector/`. 249 gave the same outcomes (rows 4
and 5).

### U1, U2

`setup-server.sh v0.9.0`, `layout-h-u.sh` (layout H with `data-dir
/var/lib/cloudfield`), `u1.sh`, `u2.sh a`, `u2.sh b`. 255 (249 identical):
```
aether-server v0.9.0 -> v0.10.0
copying the 1.2 MB database to /var/lib/cloudfield/server-update/aether.db.pre-update so a failed start can roll back ... done
aether-server is migrating the database at schema 114 to 120; waiting for it
aether-server  v0.9.0 -> v0.10.0  restarted in 1s
update exit 0
aether -> cloudfield, aether-server -> cloudfield-server, cloudfield, cloudfield-server, cloudfield-server.prev, cloudfield.prev
Id=cloudfield-server.service ActiveState=active; exe /usr/local/bin/cloudfield-server
cloudfield-server = aether-server = v0.10.0 file; cloudfield-server.prev = the v0.9.0 file
update            applied v0.9.0 -> v0.10.0
U2 (a): mv: cannot stat '/usr/local/bin/aether-server.prev': No such file or directory (exit 1), same for aether.prev; running v0.10.0
U2 (b): both mv exit 0; aether, aether-server now regular files (v0.9.0); running /usr/local/bin/cloudfield-server (v0.10.0)
        /usr/local/bin/aether-server version: v0.9.0   /usr/local/bin/cloudfield-server version: v0.10.0
no aether.db.pre-update: database lines skipped, as the doc says
```

## What this means for the plan

No question got its (c) answer: systemd never replaced the link or started
on a new empty directory through it (Q1); the released updater's calls work
through the alias (Q2, Q19); every filesystem exchanges (Q9); sessions keep
their files when the disk moves (Q10); every interrupted by-hand block's
undo left the original host key on the disk (Q11-Q13; where the server
already ran on a new key, the undo had no stop and which key it then served
was not checked); pre-move sessions keep running across a server restart
and stand-in containers across a `docker restart` (Q14); a saved VM wakes after PR 3's rewrite (Q16). The results
contradict the plan's server-host steps in the places below. These are
what the cases showed, not reviewed designs: the corrections are written
with the harness (server-host PR 4), and that the host move can be made
safe is not yet shown.

1. PR 2's `StateDirectory=cloudfield` must be in the unit before
   `/var/lib/aether` becomes a link: on 249 and 252 any unit with
   `StateDirectory=aether` fails with `status=238/STATE_DIRECTORY` on a moved
   host. Downgrade, by-hand and restore texts name that error.
2. `data-dir` must never name the link on a released binary: `v0.10.0`
   refuses every new session and the logins reconcile through it
   (`rootfs.OpenRoot` refuses symlink components). The plan's "All resolve
   through a link at the old name" gets this exception; PR 1's readers
   resolve `data-dir`; the by-hand blocks and restore steps set it.
3. Drop-ins: with the same file name under each name, only the real
   name's is loaded on every version; a file name the real name's directory
   lacks is loaded from the alias's directory, and so is a directory link
   at the old name (PR 4 harness, case `layout-h/dropin-own-name`, 249, 252,
   255, layout H). An operator's `aether-server.service.d/*` keeps applying
   after the exchange without a move, unless a file of the same name is
   under `cloudfield-server.service.d/`: the move refuses a file name both
   directories hold before the exchange, naming both paths, since after it
   the new directory's file would silently replace the old one. An
   `Environment=` line from the
   alias's directory reaches the running server (case
   `layout-h/dropin-setting-takes-effect`); other settings: not tested.
4. Unit exchange: `systemctl disable` of either name removes the other name's
   link in `/etc/systemd/system` (249, 252, 255).
5. User rename: check `pgrep -u <uid>` before `groupmod` as well (by UID:
   after `usermod -l` the name `aether-omp` is gone).
6. By-hand mount block: `umount` is no session check for containers, and is
   blocked by any VM unit, including closed sessions' ones; add
   `daemon-reload` after the `sed`; the undo stops the server first, mounts
   only if `findmnt` finds nothing, and moves aside files a start left under
   the mount point; the "started too early" text says systemd re-mounts the
   disk at `/var/lib/aether` (fstab) or a new identity is made (no fstab, or a
   reboot after line 4).
7. `.mount` hosts: remove `var-lib-aether.mount`, after the unit names
   `/var/lib/cloudfield`.
8. Restore steps: `mkdir /var/lib/aether` after removing the dangling link
   for a list archive; no start before `migrate-names`; the R2 note says to
   back up `/var/lib/cloudfield/cloudfield.db`, since an old-name list stores
   only the link.
9. Laptop daemon (decision 12): remove the old unit file before `enable`.

## Corrections to the design's commands

| Where | Design | Ran | Why |
| --- | --- | --- | --- |
| 2. Test hosts | nested guests on `kvm` | Azure VMs per release, `Standard_D2s_v4` | the owner's limits; `Dsv5` not offered |
| 3.2 | `/dev/vdb` | `/dev/disk/azure/scsi1/lun0`, fstab by `UUID=` | `/dev/sdX` swaps across boots |
| 3.3 `setup-client.sh` | CLI calls as written | `< /dev/null` on each CLI call | added before the first run, as the script runs over `ssh` with no terminal; not tested without it |
| 3.4 | `vm install` sets the runtime | `cloudfield-server config set session-runtime vm` after `vm install` | `vm install` left `session-runtime docker (default)` |
| 3.4 quiet agent | `exec sleep 1000000` | report idle (`aether-server report pi --json '{"state":"waiting",...}'` through a link named `aether-server`), then `exec sleep` | the session stays `Working`; a VM never saved in 8 minutes. `aether-internal report answered` and the Claude Stop hook did not end the turn either |
| 3.4 `v0.sh` | `until [ -d snapshot ]` | wait for `snapshot/config.json` and the unit inactive, 8 minute limit | the design's loop has no limit, and it never ended with its quiet agent |
| V check | `kill -0` only | plus guest boot id and `/proc/uptime` | to tell a restore from a cold boot; the boot id is compared with `/tmp/boot_id.at-start`, which the agent writes again at each launch, so `same-boot` alone does not; V2's continuous uptime and wake log's `restore_ms` do |
| 3.5 `layout-h.sh` | `rm /etc/systemd/system/cloudfield-server.service` | `rm -f` | `systemctl disable aether-server` already removed it (all three) |
| 3.5 `layout-h.sh` | drop-in sets `ExecStart` | adds `StateDirectory=` and `StateDirectory=cloudfield` | the old text fails 238 on 249, 252 |
| 3.5 `layout-h-undo.sh` | `rm .../aether-server.service` | `rm -f` | `disable cloudfield-server` removes it |
| U1 layout H | `data-dir` stays old | `data-dir /var/lib/cloudfield` (`layout-h-u.sh`) | D1: sessions cannot launch through the link |
| S1 observe | `systemctl is-active` | `NRestarts`, `ExecMainStatus` | `is-active` shows `active`/`activating` between restart attempts |
| D1 | moved, `data-dir` old | also `data-dir /var/lib/cloudfield`; on 249/252 a `StateDirectory=cloudfield` drop-in | see D1 |
| D1, M1 | `docker ps -q --filter label=aether.managed=true \| head -n 1` | the container named `aether-run-<id>` | closed sessions' containers stay `Paused` and come first |
| M1 | `tail checkouts/*/tick.log` | `checkouts/<id>/tick.log` | the glob shows another session's log |
| M1, M2 on kvm | — | stop leftover `aether-vm-*` units and paused containers first | closed sessions' VM units keep `umount` busy |
| M2 `state` | `findmnt -n /var/lib/aether` | plus `stat` | `findmnt` on a link reports the target's mount |
| M2 undo | no stop | 249/252 runs added `systemctl stop aether-server`; 255 ran the design's undo | an early start leaves the server running (255 shows the effect) |
| M5 | `systemctl reboot` | `nohup sh -c 'sleep 2; systemctl reboot'` (255), `systemd-run --on-active=5` (249) | let the `ssh` call return |
| F2 `f2.sh` | moved without unit or `data-dir` change | `StateDirectory=cloudfield` drop-in, `data-dir /var/lib/cloudfield` | the server cannot start (249) or launch the session (all) otherwise |
| F2 on kvm | whole-directory `tar` | ran on a fresh container host | the VM host's sparse images (1.4 TB apparent) make `tar` read for hours |
| Listings | `az resource list -g <group> --tag run=...` | `az resource list --query "[?tags.run=='<run>']"` | `ERROR: you cannot use '--tag' with '--resource-group'`; this CLI has a default group set, so `--tag` fails even without `-g` |

## Not run and why

- V2 B+: B passed.
- D1 with `sysbox-runc` on 252: Sysbox refused on Debian 12 (`install-sysbox:
  cannot start the bind-mount probe container (exit 125): ... OCI runtime
  create failed`, then `apt-get purge -y sysbox-ce`).
- V cases on 249 and 252: their kernels (6.8 Azure on 22.04 would qualify,
  6.1 on Debian 12 does not) were not given the VM runtime; the design runs V
  on 255 only.
- V4's Relaunch of a pre-move session: dashboard only; `cloudfield reopen`
  is a different action.
- M5 at the other lines (M2 k=1-3, 5, 7; M3 k=1, 3-5; M4 after each line),
  and M5 on 252: time. The lines run are those where the mount point
  changes.
- F2's mount-point variant (plan's `--strip-components=3` block), and F2 on
  252: time.
- U on 252: not in the design.
- M1 container case and VM case on one host at once: 255 ran them one after
  the other.
- The design's section 5 (needs new code).

## Resource group listings

`az resource list -g <group>`, names and types.

Before the run: empty (no resources).

After the run, nothing named `<run>-*` and nothing tagged
`run=<run>`. The group then held another run's resources, created
during this run and not touched:

| Name | Type |
| --- | --- |
| `<other run>-vnet` | Microsoft.Network/virtualNetworks |
| `<other run>-nsg` | Microsoft.Network/networkSecurityGroups |
| `<other run>-a-pip` | Microsoft.Network/publicIPAddresses |
| `<other run>-a-nic` | Microsoft.Network/networkInterfaces |
| `<other run>-b-pip` | Microsoft.Network/publicIPAddresses |
| `<other run>-b-nic` | Microsoft.Network/networkInterfaces |
| `<other run>-a-data` | Microsoft.Compute/disks |
| `<other run>-a` | Microsoft.Compute/virtualMachines |
| `<other run>-a-osdisk` | Microsoft.Compute/disks |
| `<other run>-b` | Microsoft.Compute/virtualMachines |
| `<other run>-b-osdisk` | Microsoft.Compute/disks |
