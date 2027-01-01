# The VM helper

A session that runs in a Cloud Hypervisor VM, rather than a Docker container,
has one Cloudfield
process inside it from the first instruction on: `cloudfield-internal guest`, the
helper. It is PID 1 of the VM, does what Docker and its init do for a container,
and serves the API the server uses in place of `docker exec` and `docker
attach`. The code is in `internal/guest/helper`; the server's client of the API
is `internal/guest`.

The helper is the `cloudfield-server` binary itself. The kernel boots the
read-only helper disk, which holds that binary as `/init`, and passes it the
argument `guest`.

## Boot

In order, as PID 1:

1. Mounts `/proc`, `/dev` (devtmpfs) and `/sys`, finds the disk whose virtio
   serial is `root`, mounts it on `/mnt`, moves the three mounts into it and
   switches root to it. The helper stays PID 1; nothing is executed.
2. Mounts `/dev/pts`, `/dev/shm`, the cgroup v2 hierarchy on `/sys/fs/cgroup`
   and a tmpfs on `/run`.
3. Writes the boot sysctls that harden the kernel against an unprivileged
   agent ([Kernel hardening](#kernel-hardening)), and the two that Docker
   sets in every container: `net.ipv4.ip_unprivileged_port_start=0`, so any
   user may listen on a port below 1024, and
   `net.ipv4.ping_group_range=0 2147483647`, so any user may ping. Then sets
   its own open-file limit (`RLIMIT_NOFILE`) to 524288, soft and hard;
   every process it starts begins at 1024 soft under that hard limit, as
   in a Docker container.
4. Reads its configuration from `/proc/cmdline` (below), mounts the volumes
   it names and binds what it names from them, binds each agent program's
   disk over the program in the home ([Agent programs](#agent-programs)),
   then mounts each checkout disk ([Checkouts](#checkouts)) and, when there
   is one, starts git once in a view of them, as
   [the git service](#the-git-service) does before it serves. The session
   directory is mounted read-only at `/run/cloudfield`
   ([Forwarded sockets](#forwarded-sockets)).
5. Brings up `lo` and the VM's network device, sets the hostname, and writes
   `/etc/hostname`, `/etc/hosts` and, when DNS servers are given,
   `/etc/resolv.conf`.
6. Creates the session cgroup `/sys/fs/cgroup/session` (below).
7. Listens on every forwarded socket.
8. Serves the API on vsock port 1024. It accepts connections from the host
   only (vsock CID 2): a process in the VM that reached it through vsock
   loopback could start processes as root.
9. While it already serves: makes the swap file
   `/run/cloudfield-guest/data/swap` on the data disk, at the size
   `cloudfield.memory` gives, writes its swap header and turns it on with
   discard, so freed swap goes back to the host. Any failure, such as a
   kernel built without swap or a full data disk, is logged on the console,
   not reported, and the VM runs without swap.
10. Then turns on DAMON_RECLAIM
    ([Memory the guest returns](#memory-the-guest-returns)).

Steps 9 and 10 run beside what the server does in the guest before the
session starts (the session user's account, the checkout's git setup), none
of which needs swap. `Boot` waits for them, so no process of the session
starts without its swap
([Sessions and processes](#sessions-and-processes)). The helper times each
step and `Boot` returns the list, which the server logs
([failure-handling.md](../docs/failure-handling.md#where-a-launch-or-a-wake-spends-its-time)).

While it waits for a booting or restored VM, the server retries a failed
connection to that port every 10 ms. At other times its client reconnects with
a backoff that grows from 50 ms to 1 s.

A step that fails is logged on the serial console and reported by the API's
`Info` as `boot_error`; the helper still serves, so the server can show the
error. A failure of step 10 fails `Boot` with `FailedPrecondition` instead.
When the helper cannot serve at all, it powers the VM off.

Descriptors 1 and 2 of PID 1 stay the console for the life of the VM. A
Go write to descriptor 1 or 2 that finds a broken pipe raises `SIGPIPE` to
end the program. The kernel does not deliver that signal to PID 1, so the
runtime exits with status 2 and no message. Were one of them closed, the
helper's next open would reuse its number, and a write there that finds a
broken pipe, such as on a vsock connection whose peer hung up across a save
and restore, would end the guest with `Attempted to kill init!
exitcode=0x00000200`.

## Kernel hardening

A Default-tier session runs the agent as an unprivileged user (uid 1000),
and root in the VM waits for the sudo gate ([security.md](../docs/security.md#sudo-in-a-default-session)).
The guest kernel shrinks the surface that user has to reach root in the VM
without the gate, in two places.

The kernel config (`images/kernel/config-x86_64`) turns unprivileged BPF off
(`CONFIG_BPF_UNPRIV_DEFAULT_OFF` starts `unprivileged_bpf_disabled` at 2),
restricts `dmesg` to root, builds in YAMA, and zeroes freshly allocated
memory and hardens the copy-to/from-user and SLUB-freelist paths. KASLR is
not built in: Cloud Hypervisor boots the uncompressed `vmlinux` through PVH,
which does not run the decompressor that would relocate the kernel, so
`RANDOMIZE_BASE` has no effect; it belongs with a future bzImage boot.

The helper writes the rest at boot, since they have no compile-time default,
each a cold-boot step - a VM saved before an upgrade keeps its old settings
on wake until its next cold start:
`kernel.unprivileged_bpf_disabled=1` (latches unprivileged BPF off, so not
even root in the VM can set it back to 0, unlike the config's 2),
`kernel.kptr_restrict=2` (every kernel pointer in `/proc`, such as
`/proc/kallsyms`, reads as zero for all users, hiding module and heap
addresses from any in-VM reader), `kernel.yama.ptrace_scope=1` (a process may
ptrace only its own descendants), and `kernel.io_uring_disabled=2` (io_uring
is off for everyone; `io_uring_setup` returns `EPERM`, which the harnesses
fall back from). A missing one, where the kernel lacks the feature, is
skipped; any other failure is reported as a `boot_error`.

Two surfaces stay open by design. Unprivileged user namespaces remain on,
because the in-VM browser's Chromium sandbox needs them; through one a process
gains `CAP_NET_ADMIN` over a fresh network namespace and can reach `nf_tables`,
the largest remaining uid-1000-to-root path. And `perf_event_open` stays
available to the unprivileged (the upstream `perf_event_paranoid` has no level
that denies it outright); closing either would need a seccomp filter on the
agent's process tree, a design decision left to the owner.

Root in the VM, which a Root-tier session, a nested-Docker session, or a
Default session whose `sudo` was approved has, is still root in its own VM: it
can relax these at runtime where the kernel allows it (not unprivileged BPF,
which is latched), and escape the session cgroup ([Checkouts](#checkouts)).
The VM, not these settings, is what isolates it from the host and from other
sessions.

## Paravirtual spinlocks

The guest kernel is built without `CONFIG_PARAVIRT_SPINLOCKS`. Cloud
Hypervisor passes the host's `KVM_FEATURE_PV_UNHALT` to the guest, and a
kernel built with the option then makes a vCPU that waits long for a
contended spinlock halt until the lock's holder wakes it with the
`KVM_HC_KICK_CPU` hypercall. On a host from Linux 6.15 on, KVM drops a kick
that lands just before the waiter halts if an async page fault completes on
that vCPU in between (`kvm_arch_async_page_present` clears `pv_unhalted`). A
waiter with interrupts off then halts for good, and the other vCPUs spin in
`smp_call_function_many_cond` waiting for it to answer their interrupts.
Async page faults are common here: a woken guest's memory is read from its
memory file as it touches it ([Save and restore](#save-and-restore)). An NMI
wakes the halted vCPU, and the guest carries on with nothing lost
([failure-handling.md](../docs/failure-handling.md#what-happens-when)).

Without the option, a waiter spins on the test-and-set lock the kernel uses
in a VM without paravirtual spinlocks, and never halts. That lock is unfair,
and `vcpu_is_preempted` always reads false: a vCPU waiting on another's
function call no longer yields to it when the host has descheduled it, mutex
and rwsem spinners keep spinning on a descheduled owner, and the scheduler no
longer passes over descheduled idle vCPUs. Steal time and paravirtual TLB
flushes and IPIs stay. On GitHub runners with Linux 7.0 on an AMD EPYC 9V45,
an 8-vCPU guest on 4 host CPUs ran fork and page allocation loops as fast as
with paravirtual spinlocks, and answered commands as quickly; larger guests,
other CPUs and build workloads were not measured. The `nopvspin` boot option
also avoids the halt, but it switches to the fair queued lock, under which
the same guest ran a sixth of the forks and answered commands four times
slower. A VM booted before this change keeps paravirtual spinlocks through
every sleep until it next starts from its disks.

## Kernel command line

The server builds these arguments with `guest.Config.KernelArgs`, which puts
them after the kernel's own and ends the line with `-- guest`, the argument
that starts the helper. Every process in the VM can read `/proc/cmdline`, so
nothing secret goes there; environments and setup scripts arrive over the API.
x86 kernels cap the whole line at 2047 bytes, and `KernelArgs` fails past it.
A small read-only file the server gives every session, such as Claude
Code's managed settings ([harnesses.md](../docs/harnesses.md#claude-code)), is
therefore no mount: at every cold boot, before the session's command starts,
the server runs a root process in the guest that writes it.

| Argument | Meaning |
| --- | --- |
| `cloudfield.hostname=<name>` | Host name of the VM. |
| `cloudfield.net=<address>/<prefix>,<gateway>` | IPv4 address of the VM's one network device and its default route. |
| `cloudfield.dns=<server>[,<server>...]` | Name servers for `/etc/resolv.conf`. Without it the image's file stays. |
| `cloudfield.search=<domain>[,<domain>...]` | Search domains for that `/etc/resolv.conf`. |
| `cloudfield.mount=<volume>,<source>,<target>[,ro\|,overlay\|,pinned]` | Bind `<source>` of a volume at `<target>`, in command-line order. `pinned` marks a `home` mount of one login file ([the file service](#the-file-service)). |
| `cloudfield.checkout=<serial>,<key>,<target>` | Mount the checkout disk with virtio serial `<serial>` for the git service under `<key>` and bind its checkout at `<target>`. |
| `cloudfield.sock=<port>,<path>` | Listen on `<path>` and relay each connection to vsock port `<port>` on the host. |
| `cloudfield.serve=<port>,<path>` | Listen on vsock port `<port>` for the host and relay each connection to `<path>` (below). |
| `cloudfield.loopback=<port>,<path>` | Listen on `127.0.0.1:<port>` and relay each connection to the socket at `<path>` in the VM, for a program that reaches a server only by an HTTP address, such as omp's auth broker. |
| `cloudfield.memory=<limit>,<swap>` | The session cgroup's memory limit and the swap file's size, in bytes. |
| `cloudfield.memory_ceiling=<bytes>` | Upper bound for live memory increases on a test boot. Ordinary boots omit it. |
| `cloudfield.helpers=1` | Run the session's helpers beside it ([Helpers](#helpers)). |
| `cloudfield.seed=<target>,<file>` | Follows the state mount at `<target>`: at every boot, before binding it, copy `<target>/<file>` as the home shows it into the mount's directory, or remove the copy when the home has none. |

Paths are escaped per segment as in a URL, so a space or a comma in a path
does not split an argument.

The volumes:

| Volume | What it is | Source |
| --- | --- | --- |
| `share` | The virtio-fs share tagged `cloudfield`, on `/run/cloudfield-guest/share`. Binds are `nosuid,nodev`, and `virtiofsd` drops `CAP_MKNOD` and `CAP_SETFCAP`, so the guest cannot land a device node or a file-capability binary on the host. Only checkouts left on the server's disk use it. | A path in the share |
| `home` | The [file service](#the-file-service), on `/run/cloudfield-guest/home`. Binds are `nosuid,nodev`. | The index of a shared host file |
| `data` | The disk with serial `data`, on `/run/cloudfield-guest/data`. A missing source directory is created with the mode and owner its target has in the image, so `/tmp` keeps its sticky bit. | A path on the disk |
| `cache` | The disk with serial `cache`, on `/run/cloudfield-guest/cache`: the session's copy-on-write layer over the member's newest tool caches, or an empty disk. Its root is mode `1777` and has no `lost+found`. Every 10 minutes the helper adds up the files and directories the session added, for every tool: those born (`statx` birth time) since the cache under the layer was taken, a time the kernel command line carries (`cloudfield.cache_since`) and the server reads from that cache's file name. A command line with no room for it leaves it out, and every file then counts as the session's. Above 8 GiB it deletes the session's own `go-build` entries, least recently used first, whose use time is more than 2 hours old. It never deletes another tool's files: uv documents that changing its cache directly is never safe. If the disk is then more than half full it deletes the oldest `go-build` entries, inherited or not, because a cache that takes over 20 GiB on the host never becomes the member's newest and the next session would start with none. The 4 GiB between hold ext4's metadata and what a session adds after its last trim. The disk is mounted `noatime`: an access time written to an inherited inode copies its 64 KiB cluster into the layer. Go moves an entry's use time at most once an hour, so an entry used in the last hour stays. The server can ask for the same trim to another size ([`TrimCache`](#limits-stats-and-the-clock)). Deleting an entry that came with the member's caches frees nothing on the server. A deleted entry frees the 64 KiB clusters of the layer it filled whole; Cloud Hypervisor zeroes the rest in place. A wake sets the VM's clock forward, so a go command that runs across a save of more than an hour can lose entries it still reads. When the VM stops for good, the disk becomes the member's newest caches, except the disk of a [spare session](../docs/enhanced-sessions.md#spare-sessions) no launch claimed, which is deleted: `cache_unpublished` in the VM's record keeps it out, and a claim clears it. | `.` |
| `state` | The disk with serial `state`, on `/run/cloudfield-guest/state`: the session's own copies of agent directories, which outlive the VM ([Session state](#session-state)). A missing source directory is created as on `data`. | A path on the disk |
| `helper` | The helper's own executable, the server binary the VM booted with, bound read-only. | `.` |

A source is opened beneath its volume and never through a symlink that
leaves it, and a target is created as a directory or an empty file to match
the source. `overlay`, on a `home` mount, mounts the source read-only below
a writable layer at `overlay/<source>` on the data disk, whose root takes the
source's owner and mode: the guest's writes stay in the VM.

The data disk is a sparse file made with the VM: 16 GiB for a session's VM
and 32 GiB for any other, such as an environment terminal's, plus the swap
file's size, so a larger memory limit leaves the session about the same
room.
It holds `/tmp`, nested Docker's `/var/lib/docker`, an Isolated home's
writable layer, the swap file and the store of
[the git service](#the-git-service).
A write that finds it full fails with `No space left on device`. ext4 keeps
5% of it for root, so the session's user fills `/tmp` at about 15 GiB (29 GiB
on a 32 GiB disk) and the git service, which runs as root, still snapshots
and commits the checkout.
Root's writes take the 5% too: root in the session, nested Docker's daemon,
and writes to an Isolated home, which the kernel makes as the helper that
mounted the overlay. With the whole disk full, Changes shows
`Snapshot history unavailable; current change statistics remain live.`, and
the commit a close makes fails with the guest's error in the server log and
leaves the uncommitted files in the checkout, until the session deletes
files. A session's VM made before its disk was 16 GiB keeps its 32 GiB disk,
and a VM made before the disk had a size keeps its 128 GiB disk, which keeps
nothing for root. Every disk of a session's VM counts toward its
[disk limit](../docs/failure-handling.md#disk-limit-per-session).

### Session state

The state disk holds one numbered directory, `0`, `1`, `2`, per agent
directory the session keeps for itself. The server keeps which number holds
which directory beside the disk
([harnesses.md](../docs/harnesses.md#agents-in-session-vms)); the guest sees only
the number.

The `cloudfield.seed` copies are logins. The server removes them with `rm` run
as the session's user, before the guest powers off and before it deletes a
VM that runs; the next boot copies them again. Run as root, `rm` would
follow a symlink the session put in a login's path and remove a file of that
name elsewhere. A VM that ends any other way, such as deleted while paused,
saved or not answering, or killed with its host, leaves the copies on the
disk until a later VM of the session boots, or the disk is deleted.

A guest whose vCPUs stop cannot write to the disk when its VM is deleted
later, so a session Pause of a VM without checkout disks and an idle halt
call `Sync` first. Unlike a save's, that `Sync` asks the guest to keep its
page cache, so the wake carries on warm.

## Memory the guest returns

Guest memory is shared memory the host fills as the guest touches it
(`--memory shared=on`). A page the guest frees goes back through free page
reporting (`--balloon free_page_reporting=on`; `page_reporting_order=0`
makes single pages count), which hands over what is free within about 30
seconds. A guest frees its page cache only under memory pressure, and then
only down to a few percent free, so the helper trims it. Every 10 seconds it
asks the kernel to free a quarter of the file pages on its inactive list
beyond 64 MiB, the ones read or written once and not since, by writing the
amount with `swappiness=0` to the root cgroup's `memory.reclaim`. As that
list empties the kernel moves pages nothing has read lately onto it, so they
follow, and it shrinks its caches of file names and inodes in proportion. A
page that was in regular use, dropped and then read again comes back from
disk and counts as a stall on memory, and the trim holds off while the
guest's tasks stalled on memory for 1% or more of the last minute
(`memory.pressure`, `some avg60`). A file read once, dropped and read again
comes back from disk without one. After 1280 MiB written and read once in a
4 GiB guest, three quarters of it was back on the host in 76 seconds, and
16% after 3 minutes without the trim (`TestKVMBuildCacheReturnsToTheHost`).

The host fills a booted guest's memory in 2 MiB pages: Cloud Hypervisor
asks for them (`MADV_HUGEPAGE`, its `thp=on` default), and the server lets
shared memory that asks have them
([install.md](../docs/install.md#hosts-for-vm-sessions)). The guest then takes one
fault for each 2 MiB it first touches instead of one for each 4 KiB. Measured
on a bare-metal Ryzen 5 7600X with a VM of the default 8 vCPUs and 8 GiB,
four boots each (`shmem_enabled` at `never` against `advise`):

| | 4 KiB pages | 2 MiB pages |
| --- | --- | --- |
| `guest_boot_ms` of the launch | 455 to 484 | 184 to 195 |
| `total_ms` of the launch | 720 to 726, in the three boots that pulled no image | 415 to 455 |
| CPU the VM's unit used by the end of the boot | 652 to 674 ms | 358 to 415 ms |
| First write of 600 MiB to `/dev/shm`, then the same write again | 589 to 625 ms, 74 to 79 ms | 86 to 88 ms, 63 to 77 ms |
| Guest memory on the host after the boot | 359 to 360 MiB | 380 to 386 MiB |

The write is `dd if=/dev/zero of=/dev/shm/fill bs=1M count=600 conv=notrunc`,
timed from the host and run twice without removing the file.
`TestKVMGuestMemoryUsesHugePages` boots a 1-vCPU VM of 8 GiB three times on
each setting and logs the medians of the last three rows: there the unit
used 525 ms of CPU against 233 ms, the write took 581 ms then 72 ms against
83 ms then 62 ms, and the host held 353 MiB against 362 MiB.

A page the guest frees still goes back alone: the host splits the huge page
it is in and frees the page, and memory the guest touches again in a split
range comes back in 4 KiB pages. The host holds what the guest holds, plus
the untouched rest of the huge pages still whole, under 50 MiB in every
guest measured. Side by side on that host, with DAMON_RECLAIM off, two
guests on each page size wrote 20000 files six times, filled and freed
600 MiB of `/dev/shm` and 1.2 GiB of program memory each time, and kept
300 MiB of each: after 6 idle minutes the host held 1380 and 1386 MiB on
4 KiB pages and 1384 and 1392 MiB on 2 MiB pages, 558 and 574 MiB of that
still in huge pages, and their saves wrote 1247 and 1254 MiB against 1241
and 1252 MiB. An idle guest held 380 MiB against 411 MiB. With
DAMON_RECLAIM on, what such a guest keeps varies from one guest to the
next: after 8 to 9 idle minutes five guests on 4 KiB pages held 771 to
1263 MiB of the host, 986 MiB on average, and five on 2 MiB pages 961 to
1267 MiB, 1106 MiB on average. In four of the five pairs run side by side
the guest on 2 MiB pages kept more; why is not known.

The server also sets the host's `khugepaged/max_ptes_none` to 0, so the
kernel's khugepaged merges 4 KiB pages back into a huge page only where all
512 are in use. At the kernel's 511 it merges any 2 MiB range that holds one
page and fills the rest with zero pages: a guest that had filled 1 GiB and
freed all but one page in each 2 MiB went from 417 MiB on the host back to
1318 MiB, and stayed at 417 MiB with 0
(`TestKVMReturnedGuestMemoryStaysWithTheHost`).

The trim frees no program memory, so the helper also turns on the kernel's
DAMON_RECLAIM at boot: it pages out memory left untouched for `min_age`, 60
seconds, while pages in use stay. It samples memory by region, so a cold
page that shares a region with pages in use leaves only once DAMON splits
them apart. Alone, it returned a third of a file read once that filled the
guest in about 4 minutes, and the rest more slowly; with the trim a third is
back in 25 seconds (`TestKVMColdMemoryReturnsToTheHost`). Clean file pages
are dropped. A dirty one leaves on a later pass, once the kernel's flusher
has written it.
With swap, cold anonymous, tmpfs and shared memory pages, such as
`/dev/shm`, are tried too and go to the swap file (step 9 of
[Boot](#boot)). DAMON rarely reaches idle program memory in a guest that is
mostly free, though: a program's 64 MiB, left idle in an otherwise idle
2 GiB VM, stayed in memory for 5 minutes in 5 of 5 VMs, with under 300 KiB
of it swapped. In 2 more VMs, where the inputs were committed again
(`commit_inputs=Y`) after the session started, all of it went to swap
within 2.5 minutes; committing them at boot did not help, and the cause is
not known. In a VM without swap, such as the dictation engine's, anonymous
pages are skipped, and tmpfs and shared memory pages are tried and stay.

The helper writes these to `/sys/module/damon_reclaim/parameters`, `enabled`
last:

| Parameter | Why |
| --- | --- |
| `min_age=60000000` | 60 seconds untouched is cold. |
| `wmarks_high=1000`, `wmarks_mid=1000`, `wmarks_low=0` | Run at any level of free memory. The defaults stop it above 50% free, and below 20%, where a guest full of cold page cache would keep it. |
| `sample_interval=50000`, `aggr_interval=1000000` | Check accesses every 50 ms instead of 5, so its thread wakes 20 times a second instead of 200. |
| `monitor_region_end=<bytes>` | The end of the last `System RAM` range in `/proc/iomem`. Cloud Hypervisor puts guest RAM past 3 GiB at 4 GiB, and DAMON_RECLAIM watches one range, by default only the larger piece; this spans both. The gap between them holds no RAM, but DAMON counts it toward the quota. |
| `skip_anon=N`, or `Y` without swap | Cold program memory goes to swap; without swap an anonymous page has nowhere to go. |
| `enabled=Y` | Starts it. |

The default quotas cap it at 128 MiB of memory tried and 10 ms of CPU a
second. The kernel config must leave `CONFIG_LRU_GEN` off: with MGLRU on,
reading a file no longer clears the idle flag DAMON checks, and files in use
would be paged out. The helper skips the step on a kernel, such as one set
with `vm-kernel`, that lacks any of these parameters or runs MGLRU
(`/sys/kernel/mm/lru_gen/enabled` is not `0x0000`); any other failure is
reported as a `boot_error`. A server gets the kernel with its release
([Update the server](../docs/install.md#update-the-server)); a running or saved VM
boots it on its next cold start.

## The file service

The member home, its login files, the coordination directory and every other
host file a session mounts, except the checkouts, reach the VM through the
file service, not virtio-fs, so a VM can be saved and restored with them
mounted. It is package `internal/guest/home`, API
`internal/guest/guestpb/home.proto`.

- The host serves it from the VM's monitor (`cloudfield-server vm-monitor`), in
  the VM's systemd unit, on `<vm dir>/home.sock`, which Cloud Hypervisor
  reaches as vsock port 1023. It keeps running through a server restart, and
  the VM ends if it stops. `launch.json` lists what it shares.
- The helper mounts it with FUSE and forwards each operation by path. It
  keeps every inode, so a restored VM keeps its open files and working
  directories. The service keeps nothing a restore needs: a handle it does
  not know, as after a restore, is opened again by path, and is stale
  (`ESTALE`) when the file is gone or another replaced it; for a handle
  that carries its `node`, also when the path now holds a symlink, a
  directory or a special file, or a component is no longer a directory
  (`ELOOP`, `EISDIR`, `ENXIO`, `ENOTDIR`), when a pinned file's path now
  leads out of its share (`EXDEV`), and when a write handle's path holds a
  program running on the host (`ETXTBSY`), which may be the same file but
  cannot be opened again. A handle carries
  the `node` of the file it was opened on and the index of the `share` it
  was opened through; the helper sends the `node` and not yet the
  `share`. A call naming a handle whose id the service holds
  for another file, or for one host file through another share, as after
  another `Open` gave that id a new file, is stale too: `Read`, `Write`,
  `Fsync`, `Getattr` (with or without a path), `Setattr` and `Release`
  answer `ESTALE` and change nothing, and a repeat of the `Open` that
  bound the id gets `EIO` in place of its kept answer: Linux runs an open
  that got `ESTALE` once more, and its `O_TRUNC` would cut what was
  written since the first run. A `node` of 0
  and an unset `share` are compared with nothing.
- Every file shows as owned by the session user, and every file the guest
  creates on the host gets that owner, its mode without set-user-ID and
  set-group-ID bits, and no device nodes; `chown` changes nothing. A session
  needs no ownership pass over the home. Another user cannot open for
  writing, or set the times of, a file it creates there with mode `0600`,
  so `/tmp`, where `apt`'s `_apt` user writes, is never served by it: a
  session's and an environment terminal's `/tmp` are on the data disk.
- The service trusts nothing from the VM, which any process in it can
  reach: paths are resolved beneath their share without following a
  symlink, only regular files and directories are opened, and a read-only
  or overlaid share is never written.
- The guest trusts what it learned of a name, including that it does not
  exist, and of a file's attributes for one second, so a new file or a
  change from another session shows in a listing or `stat` within it.
  Opening a file gets the host's current version, except as the next
  point says. The guest keeps its cached pages and attributes only of a
  file the host has not changed since the guest last opened it, as NFS's
  close-to-open consistency does. An `O_APPEND` write appends at the
  host's end of the file.
- A file another session or the host replaces by rename can read wrong in
  the VM. While the guest still trusts the old name, an open through it
  reaches the old file's inode and usually gets the new file. One inode
  has one size and one set of cached pages. `fstat` sends the guest no
  file handle, so it can answer with the size of any older version still
  on that inode: open in any process in the VM, the reader included, or
  closed and not yet released by Linux. Linux keeps that size for up to a
  second after the answer, and a read stops at it, so Node's
  `readFileSync` and Go's `os.ReadFile` can get the new file cut short.
  Shared pages can also give a reader the old file's bytes and a holder of
  the old file the new file's bytes, even when both are the same size. A
  pinned login (`~/.claude/.credentials.json` or
  `~/.gemini/oauth_creds.json`, one file bound over its own path in the
  VM) answers a rename over it with `EBUSY`, so the agent rewrites it in
  place: a truncate to zero, then a write. The next point says how a VM
  keeps that from emptying the file on the host; elsewhere, another
  session can read it empty for a moment
  ([failure-handling.md](../docs/failure-handling.md#a-login-reads-as-signed-out-for-a-moment)).
  A rename over it on the host still causes the cut-short read above, and
  not only while the guest trusts the name, because the bind keeps one
  inode. The directory that holds a
  pinned login, and every directory above it up to the home, is held in
  place: a session's `mv` or `rm -r` of one answers `EBUSY`. In an Isolated VM's overlaid
  home, a file looked up before another session or the host replaced it
  keeps answering `ESTALE` once the guest no longer trusts the old name
  ([#1732](https://github.com/cloudfield-ai/cloudfield/issues/1732)).
  [#1594](https://github.com/cloudfield-ai/cloudfield/issues/1594) has the
  cause, the measured rates and the designs tried.
- On a server whose sessions run in VMs, the scheduler marks each pinned
  login `pinned` (`cloudfield.mount=home,<index>,<target>,pinned`), and the
  helper applies a truncate to zero of it together with the first write:
  - A truncate to zero sent through a write handle that is not
    `O_APPEND`, or by path while exactly one write handle of the helper
    has the file open (the kernel sends an `open` with `O_TRUNC` that
    way), is held on that handle and not sent. Until it is sent, the
    helper answers the file's size as 0 and a read as the end of the file.
    A handle that has written, or whose held truncate was sent, holds
    none again.
  - That handle's first write at offset 0 goes as `WriteCut`: the service
    writes the data at 0, then cuts the file to the end of what it wrote.
    The host file goes from the old content to the new and keeps its
    inode. When the new content is shorter, a reader outside the VM can
    see the new bytes before the old tail between the two steps.
  - A first write at another offset, a size other than 0, a sync with no
    write, and a write, a size change or a write open through another
    handle of the file send the held truncate first, then the request.
    The held truncate goes through its handle after a `Getattr` through
    it, so a service that no longer knows the handle, as after a restore,
    answers `ESTALE` when the host file was replaced, and the replacement
    is left as it is.
  - A handle closed with nothing written drops the truncate, so a writer
    killed between its truncate and its write leaves the old file. So
    does `: > file`: the file keeps its old content, so a following
    `echo x >> file` lands after the old content, and a following write
    at offset 0 without a truncate leaves the old tail after it. A program
    that empties the file by a truncate and a close, with no write and no
    sync, does not empty it. So does a `truncate(path, 0)` that was held
    on another program's write handle that then closes without writing.
  - A service without `WriteCut` answers `Unimplemented`; the helper sends
    the truncate and the write, and holds nothing more until it hears from
    another run of the service, as after a restore.
  - The state is the helper's, in the VM's memory, so a save and restore
    between the truncate and the write keeps it. The service keeps none.

  A rewrite sent in several writes lets a reader outside the VM see a
  prefix of the new content, never an empty file. Not covered: readers
  inside the writing VM, which see the file empty while the truncate is
  held, and Docker servers. Sessions on another machine mount no home
  files.

  A reader outside the writing VM can still get the new bytes followed by
  the old tail, or a short read, while the rewrite is in progress.
  Measured on a KVM test machine with one VM rewriting a pinned file
  about 40 times a second, alternating 182,160 and 120,000 bytes, and two
  readers reading in a loop: no empty read in 3,385,404; on the host
  2,439 mixed and 4,742 short reads in 3,042,678; in another VM 31 mixed
  and 42 short in 342,726. Without the held truncate the same run found
  the file empty in 2,435,397 of 2,997,929 host reads and 8,466 of 80,517
  reads in another VM.
- A VM created before its server marked pinned logins gets the mark at its
  next cold start, when no handle of the file is alive in it: the start
  marks, in the VM's stored record, each mount a plan made now would mark
  (a file of a member's home, or an added login's credentials), and adds
  or drops none. A wake, a restore and a reattach after a server restart
  leave the VM as it booted; a VM saved before the update and restored
  after it stays unmarked. A kept terminal's fingerprint ignores the mark,
  so the terminal is not replaced for it.
- When a process in the VM replaces a file by rename while another opens
  it, an open that found the old file gets `ESTALE` from the guest, and
  Linux walks the path once more and opens the new file. Linux retries only
  once, so a second replacement within that same open still reaches the
  program as `ESTALE`.
- The helper raises the mount's read-ahead
  (`/sys/class/bdi/<device>/read_ahead_kb`) from the kernel's 128 KiB to
  512 KiB, so a program started from the home, such as an agent's binary,
  loads in a quarter of the round trips. From 1 MiB on, a session that
  fills its memory can thrash for minutes, refaulting its own program,
  instead of being killed.
- The helper repeats an operation whose connection dropped under it, with
  the operation's id and attempt number. The service keeps the result of
  every call that changes something (`Open`, `Write`, `Release`, `Fsync`,
  `Setattr`, `Mknod`, `Symlink`, `Link`, `Remove`, `Rename`, `Lock`,
  `LockRelease`) until the
  helper reports the operation finished, and answers a repeat from it, so
  an exclusive create, an append or a rename runs once. A repeat it holds
  no result for is decided by one rule:
  - Each run of the service has an id it sends with every reply, and the
    helper sends with each attempt the id it last heard before the first.
  - A repeat naming this run of the service, and not yet reported
    finished, runs: its first attempt has run nowhere, as when a dropped
    link loses a call just sent. A first attempt that arrives late is
    answered from the repeat's run, or refused as the repeat was.
  - Each attempt also carries done-below (`cloudfield-op-done-below`):
    the lowest operation number the helper still has in flight. While an
    operation is in flight, every done-below the helper sends is at most
    its number, so an attempt numbered below a done-below its boot sent
    earlier is one the helper gave up on, as after the 2-minute limit.
    The service refuses such an attempt with gRPC `DataLoss`, which nobody
    reads, and it changes nothing, a lock and the lease included. It
    compares with the highest done-below of the lock boot, and of any
    other boot since a call of another boot last came in between. A
    `Release` is the exception and still runs: the kernel sends it once
    nothing uses the file and handle ids are never reused within a
    boot, so it closes a handle the helper let go or finds it closed,
    where a refusal would leave it open. Nor does the service run a call read from a connection
    older than the newest one the guest has called on, since the guest
    dials again only after its connection failed.
  - Any other repeat may have run on an earlier run of the service, since
    a restore starts a new monitor, so it runs only if a second run leaves
    what one run leaves:

  | Runs again | Fails with `EIO` |
  | --- | --- |
  | `Lookup`, `Getattr`, `Readlink`, `Readdir`, `Read`, `Statfs`, `Getlk`, `LockRenew` (always) | |
  | `Write` | `Write` on a handle opened with `O_APPEND` |
  | `Open` | `Open` with `O_EXCL` or `O_APPEND` |
  | `Setattr` of the size or the times | `Setattr` of the mode |
  | `Fsync`, `Release` | `Mknod`, `Symlink`, `Link`, `Remove`, `Rename`, `Lock`, `LockRelease` |

  A repeat that differs from the call kept under its id fails
  with `EIO` too, as does a repeat numbered among the calls the service ran
  past the 65,536 results it keeps for a boot. For each such failure the
  helper logs `its result is lost, so it is not run again` on the console. A program
  sees `EIO` from its `write`, `open`, `rename` or other call. The lock
  boot's calls that change its locks, `Lock` (waiting or not),
  `LockRelease` and `Release`, never run past that bound: one the service
  has no room to keep changes nothing, renews nothing and answers with
  `lock_seq` 0: `ENOLCK` for `Lock` and `LockRelease`, `EBUSY` for
  `Release`, which then closes nothing. Its repeat is decided by the rule
  above and is not refused for calls of its boot that ran unkept after the
  boot claimed the locks, so once done-below makes room it runs as a first
  attempt. One numbered among the calls that ran unkept before the claim
  fails with `EIO`, like any repeat numbered there, since a `Release`
  there may have run. Since such a call
  never runs unkept, it no longer widens the span of calls that did: an
  ordinary call that never reached the service, numbered between one that
  ran unkept and a refused one, runs on its repeat, where it would have
  failed with `EIO` had the refused call run unkept. `Getlk` and `LockRenew` are not kept and always run.
  Other boots' `Release` runs unkept as before.
- A signal does not cut an operation short, since the service may already
  have run it: `mount` would fail with `EINTR` and a repeated `rename` with
  `ENOENT`. An operation still ends after 2 minutes with `EIO`, so a
  process killed while the service stalls exits only then.
- The service has lock calls (`Lock`, `Getlk`, `LockRelease`,
  `LockRenew`) that hold
  `flock` and `fcntl` locks as host locks, which conflict across VMs and
  with containers, but no guest calls them yet, so the point on `flock`
  and `fcntl` below holds.
- One run of the service serves lock calls to one boot of the guest: the
  boot id, as stamped by the caller in the operation id, of the first
  lock call that carries one. That call claims the service even if it
  then fails; while no boot has sent a lock call, the claim stays free for
  the next one. The service answers `ENOLCK` to a lock call stamped with
  another boot id or not stamped, before the call changes anything; other
  calls run for every boot. A lock call of the lock boot on a handle the
  service does not hold, as after the service restarted, or holds for
  another file than the handle names, answers `EBADFD` with `lock_seq` 0
  and takes or drops no lock. The guest then reopens the handle with
  `Getattr` naming its path and the handle, never with `Open`, which
  replaces whatever the id names and ends those locks without a number.
  `Getattr` opens the path again only for an id the service does not
  hold, never replaces one, and answers `ESTALE` when the id is held for
  another file or the path now names another; the guest then fences the
  file instead of setting its locks again.
- An owner's byte-range locks on a file are kept apart for each share it
  reaches the file through, as the guest's inodes are. Through two
  writable shares of one host file they conflict with each other, as two
  VMs' locks do, and a `LockRelease` or a closed handle through one share
  leaves those taken through the other. Through two read-only shares,
  whose locks live on the file's one in-memory stand-in, only read ranges
  can be taken, and they never conflict; a write-lock `Getlk` through one
  reports the other's read lock.
- An owner's `LockRelease`, which the guest sends for a close, ends its
  ranges on the file at once. A handle's `Release` ends only those it was
  the last link of (below): an OFD lock's owner is the guest's open
  file's address, which a new open can reuse before the old one's release
  reaches the service, and the new open's lock must outlive that release.
  So after a lost flush a classic `fcntl` owner's ranges outlive the
  first close of the file until the last descriptor they were taken
  through closes.
- From its first lock call on, the results of the lock boot's mutating
  calls are kept in a table of their own, which no other boot's call
  resets, so another boot cannot make such a lost call, a lock call or an
  append, run twice. The results of other boots, and of the lock boot
  before it claimed, are kept as before: in a second table that any call
  of a different boot resets. Calls that only read, `Getlk` among them,
  are not kept and run again on a repeat. The service keeps at most 65,536
  results in each table.
- A guest that boots again gets `ENOLCK` for its lock calls if the boot
  before it claimed the service, and claims it if that boot sent no lock
  call. The old boot's locks last until the VM ends or their lease
  lapses, unless a call ends them first: an `Open` that gives a handle id
  another file, or a `Release` of it, ends at once, from any boot, the
  locks that handle was the last link of, and another VM can then take
  them. A lapse does not free the
  claim: the new boot gets `ENOLCK` until the VM ends.
- The server ends a VM whose guest restarted on its own, which ends the
  service and frees every lock it holds. It reads Cloud Hypervisor's event
  log each second while it waits on the VM's main process; and during a
  cold start, every 250 ms and when the helper answers while it waits for
  the helper, then each second while it boots. A restart during the boot
  of a VM that was already running, as after the server restarted, fails
  that boot, and the VM is ended only by the next wait on its main
  process. A VM whose session ended and that lingers for its checkouts is
  not checked: its record says it exited, so no wait reads the log, and
  the server powers it off within 10 minutes of the end, also across a
  server restart. While the server is stopped nothing reads the log.
- The locks are leased. The service counts, once a second of its own
  running, the time since the lock boot's last lock call: a `Lock`,
  `Getlk`, `LockRelease` or `LockRenew` that reaches its handler,
  whatever the answer. A repeat answered from a kept result or with
  `EINPROGRESS`, a call refused before its handler, as another boot's
  lock call is, and every other call renew nothing. A guest that holds or
  waits for a lock sends a lock call at least every 10 seconds
  (`home.LockRenewInterval`), `LockRenew` when it has none other. The
  lease, `home.LockLease`, is 30 ticks the service handles, one a second:
  normally 29 to 30 seconds after the last renewal, as the first tick
  can come at any point in the first second. A tick handled late by less
  than the 3-second stall threshold below moves the lapse later by that
  delay. When it runs out while the VM holds a lock or one of its calls
  waits, the lease lapses: the service ends every lock of the VM, ranges,
  flocks and those on a read-only share's stand-in, and each wait answers `EAGAIN`
  at its next try, having taken nothing. Handles stay open, and a later
  lock call on one runs as usual. The monitor log gets one line,
  `home: released the locks of a guest not heard from`. A lapse with
  nothing held and nothing waiting changes nothing.
- A lapse takes one `lock_seq` and starts the next generation of the
  VM's locks. Every answer that carries `lock_seq`, and every `Getlk`
  answer that looked at the locks, carries `lock_gen`, the generation it
  was decided under, from 1 in each run of the service. Answers numbered
  below a lapse carry the old generation and answers above it the new,
  so answers with one `lock_seq` never differ in `lock_gen`. A lock the
  guest learned of under an older generation than the newest it heard is
  gone, even through a replayed answer of 0. `LockRenew` changes no lock
  and is never kept, so it pins no operation number; it is a lock call
  for the boot rule above.
- A guest that holds locks is to stamp its calls with
  `cloudfield-locks: <service>.<lock_gen>` (`home.LocksKey`): the run of
  the service and the generation it took its locks under; no guest stamps
  yet. A stamped call that changes a file, every kept call but the lock
  calls (`Open`, `Write`, `Setattr`, `Fsync`, `Release`, `Mknod`,
  `Symlink`, `Link`, `Remove`, `Rename`), runs only when its stamp is the
  current value exactly. Any other stamp, an older generation, another run
  of the service as after a restart or a restore, or a value not in that
  form, gets gRPC `FailedPrecondition` with the current value in the
  `cloudfield-locks` reply header and the run in `cloudfield-service`. The
  call does not run, keeps no result and moves no done-below, so its
  repeat under the current stamp is decided as that of a call that never
  reached the service. Unstamped
  calls, the reads (`Lookup`, `Getattr`, `Readlink`, `Readdir`, `Read`,
  `Statfs`) and the lock calls never meet this check, whatever they carry.
  `lock_seq` orders only the lock calls whose answer the guest reads, so
  an attempt the guest gave up on must not run: the rules on repeats
  above refuse it. The service
  checks only stamped calls, so the check keeps a guest's own stale calls
  from changing a file; a caller that sends no stamp is not checked.
- A stamped call that passed the check holds off a lapse until it returns,
  and a lapse that is due holds off every stamped call that changes a file
  until it is done; those then meet the new generation. So a `Write`
  checked before a lapse ends before another VM can take the lock, and one
  sent before a lapse and read after it is refused. Only the calls already
  running delay a lapse, each by its own host file calls, however many
  stamped calls follow; the VM's other calls, its lock calls among them,
  run meanwhile, and a lock call then renews the lease and the lapse does
  not come. A stamped call whose caller gave up while it waited, its
  deadline passed or its connection gone, does not run: it answers the
  gRPC status of its ended context.
- A repeated lock call answered from its kept result after a lapse still
  carries its first `lock_seq` and `lock_gen`, so a take repeated after a
  lapse answers 0 though the lock is gone. A guest that believes it holds
  that lock writes nothing under it: its next stamped change is refused,
  and the answer to its next renewal carries the new `lock_gen`.
  `LockRenewInterval` is how often the guest sends a renewal, not a bound
  on when the answer arrives: a renewal waits for a free stream like any
  call.
- `LockLease` is `hostproto.Grace`, the time within which a host and its
  primary must hear each other for their link to count as up;
  `TestLockLeaseIsTheHostGrace` fails when they differ.
- The service counts ticks, not the clock: a ticker drops the ticks a
  stopped process could not take, so a stall of the service counts as at
  most one tick. The service does not count its own stall as its guest's
  silence either. It reads the monotonic clock at each tick once it
  holds its lock, and again when a lapse has waited for the calls in
  flight. When more than 3 seconds pass between two readings, it was
  stopped or held up, and its guest's calls could not reach it, so no
  lapse comes until `LockRenewInterval` after the later reading, at
  least, whatever the count says. A call in flight that holds a due
  lapse up for more than 3 seconds counts as such a stall too, and moves
  the lapse later. That covers a monitor stopped by
  `SIGSTOP` or frozen in its cgroup, as the memory brake does, and one
  held up that long by load or a slow call: the monotonic clock runs on
  through all of them. On a host that suspends, the monotonic clock
  stops with every process, so the service, its ticks and its guest all
  stop and count on from where they were, as if no time had passed.
- The lease thus counts the service's running time without a word from
  the guest, and every stall of the service over 3 seconds starts a new
  `LockRenewInterval`. A VM frozen again and again, as the memory brake
  can do while memory stays short, keeps its locks as long as that goes
  on.
- A session Pause stops the guest in one of two ways (`engine.pause`).
  A VM without checkout disks is paused by Cloud Hypervisor: the guest
  sends nothing, the monitor runs, and the locks lapse after the lease.
  In a VM with checkout disks, the helper freezes only the session's
  processes and the guest keeps running, so the locks lapse only if the
  guest stops its renewals while the session is frozen.
- Idle sleep can halt an idle session's VM in memory instead of saving it
  (`haltLive`, `internal/scheduler/sleep_halt.go`, then `engine.halt`):
  Cloud Hypervisor pauses the guest and the monitor runs on, so the locks
  lapse after the lease. The guest runs on at the wake and learns of the
  lapse from `lock_gen` or from its first stamped change, which is refused.
- The memory brake freezes the VM's whole systemd unit through its
  `cgroup.freeze` (`engine.freeze`, `internal/runtime/vm/freeze.go`), so
  the monitor, and with it the service, is frozen with the guest and
  nothing lapses. A frozen VM keeps its locks until it is thawed, saved
  or closed; a saved VM holds none. `brakeVMMemory`
  (`internal/scheduler/vm_freeze.go`) freezes the VMs while available
  memory is below the floor, checked every 500 ms, and `settleFrozen`
  thaws one VM a check, the longest frozen first, once the floor is free.
  The guard (`checkVMMemory` and `saveForMemory`,
  `internal/scheduler/vm_memory.go`) saves one VM per 5-second check, and
  a save holds up the next for at most 30 seconds (`memorySaveHold`).
- A VM the brake has kept frozen for `LockLease` (`frozenLockLimit`)
  while it holds a home file lock is the first the guard saves, ahead of
  every other candidate, the longest frozen first (`lockHoldersFirst`);
  when the guard saves only idle VMs, an idle one. A frozen guest cannot
  be asked, so the service keeps a marker on the host:
  `<data dir>/vm/<key>/home-locks`, `1` while the VM holds a lock
  through it and `0` while it holds none. It writes `1` at the lock
  call that takes the VM's first lock, and `0` when the last one goes, by
  an unlock, a release of its handle or a lapse of the lease, but no
  sooner than a second (`markerGap`) after its last write. A write that
  fails is logged once and tried again every second until one succeeds.
  Each write replaces the file by a rename, so a reader sees the old
  value or the new one, also of a service frozen mid-write. The service
  writes `0` as
  it starts and removes the file when it ends; the runtime removes it
  before it starts a VM's unit, and with the VM's directory when it
  removes the VM. The monitor writes it as the unit's own user; its unit
  hides the data directory, other VMs' directories among them, and binds
  back the VM's own.
- For each candidate frozen that long, the check asks the runtime
  (`HoldsHomeLock`, `internal/runtime/vm/freeze.go`), which reads the
  marker and then the unit's `cgroup.freeze`: a VM that is not frozen,
  whose unit may have ended and left the marker as it stood, holds none.
  The read opens the VM's directory and the marker without following a
  symlink and refuses a directory that is not the server user's or that
  its group or others can write, and a marker that is not a regular file
  of the unit's user or that its group or others can read or write. A VM
  with no marker and no `home.sock` serves no home and holds none. When
  no marker says `1` the order is the one below. A read that
  fails, a missing marker beside `home.sock` (a monitor of an earlier
  release) or a refused one, counts as no lock, and the server log gets
  `scheduler: memory guard: read whether a frozen VM holds a home file
  lock; saving it in the usual order` with the VM and the error, once
  for each VM until a read of it succeeds or the VM is gone.
- Limits of that order. The service takes a lock and then writes `1`, so
  a VM frozen between the two reads `0` for that freeze and is saved in
  the usual order. The `0` after the last lock goes waits up to a second
  (`markerGap`), so a VM frozen in that second reads `1` for that freeze
  and is saved first although it holds none. A lock on a read-only
  share, which the service takes on a stand-in private to the VM, counts
  although no other VM can wait for it. VMs the server finds already
  frozen when it starts count as frozen the longest, whatever the time
  (`watchVMBrake`).
- Meanwhile another VM's blocking `flock` or `F_SETLKW` on that lock waits
  in the 10-second polls below, a non-blocking one gets `EAGAIN`, and
  `cfd home locks` shows the holder's state as `frozen`. The waiter gets
  the lock once the holder's save has ended its monitor: at the first
  guard check that saves a VM after `LockLease` has passed, plus the
  save. Checks come every 5 seconds; a save still under way holds one up
  for at most 30 seconds, and one that removes spare sessions saves
  nothing. A completed save has ended the monitor (`engine.save`), which frees the
  locks at once, and a waiter in another VM takes them. The save of a
  frozen VM thaws it, pauses its guest and writes the snapshot with the
  service running, so a snapshot that takes longer than what is left of
  the lease lapses the locks before the monitor ends. After that thaw the
  lapse is at least `LockRenewInterval` away for a guest that renewed on
  time. A save that fails
  before it commits the snapshot resumes the guest (`resumeAfter`)
  without the lapsed locks, and the guest learns so from `lock_gen`; a
  guest Cloud Hypervisor had paused before the freeze stays paused and
  learns it only when it next runs. `engine.save` records the VM as
  saved and exited before it shuts the monitor down. A server restart
  between the two, or a shutdown whose fallback unit stop fails too,
  leaves the monitor serving with
  its guest paused: its locks stay held until the lease lapses or the
  monitor ends, as the restore of that saved VM ends it. At each check `memoryCandidates` leaves out,
  among others, a run held awake (a Background one among them), a VM
  being saved, one whose save failed within the last 5 minutes
  (`memorySaveRetry`), a launch that is neither a TUI nor an Enhanced
  one, and an Enhanced session with pending items, and `saveFits` one
  whose memory does not fit on the data disk, a lock holder among them,
  and the guard goes on to the next VM. A VM left out now can be chosen
  at a later check. So such a frozen VM keeps its locks with no time
  limit for as long as it stays frozen and no check chooses it for a
  save, or until its session is closed. A save that fails is logged as
  `scheduler: memory guard: save a session VM` with its error, the VM
  thaws, and the same check goes on to the next VM; the brake freezes it
  again while memory is short, and the guard tries it again after
  `memorySaveRetry` at the earliest.
- A program in the VM that sends the first lock call with a made-up boot
  id denies locks to its VM's helper for that run of the service, as it
  can already by using up the VM's 1,024 lock descriptors; the home stays
  mounted. That denial is the VM's own, but the claiming call is a lock
  call like any other: on a writable share it can take a host lock that
  containers and other VMs meet.
- A `Lock` with `wait` set, for `F_SETLKW` and a blocking `flock`, polls
  for at most 10 seconds for the conflicting lock to go, then answers
  `EAGAIN` with nothing taken, and the guest asks again. The 10 seconds
  bound the polling, not the answer or the call's use of a stream: a try
  can queue on the service's mutex behind a slow call. A cancelled call
  starts no new try, but one already started answers once it gets the
  mutex. The service tries the lock without blocking, after 1 ms, then
  twice as long each time up to every 50 ms. Between tries it holds no
  thread, mutex, lock descriptor, range or link. A range try first asks
  the kernel for a conflict and, if it finds one, opens no descriptor; a
  flock try on a read-only share opens and closes a descriptor of the
  share's in-memory stand-in, never the host file. A flock it takes there
  keeps that descriptor and the file's stand-in open until unlock or
  release: two of the 1,024 lock descriptors, so 512 such files fill
  them. `wait` with an unlock
  answers `EINVAL` and changes no lock. Like every lock call of a
  stamped operation, such a call can be the one that claims the lock
  boot, and another boot or an unstamped caller gets `ENOLCK` first.
- The service keeps the outcome of every waiting `Lock`, as of every
  `Lock`, `LockRelease` and `Release` of the lock boot: past its 65,536
  kept results it refuses one without running it (see the helper's
  repeats above). A guest that was interrupted or
  lost the reply repeats the same operation until the answer is not
  `EINPROGRESS`, which a repeat gets at once while the first attempt
  still runs. After `EAGAIN`
  or `EBUSY` it sends a new operation, after a pause for `EBUSY`:
  repeating the same one would get the kept answer again for ever. A repeat that reaches the
  service before its first attempt runs as the first attempt and can wait
  a whole slice. The answer is the first run's: 0 means that call took
  the lock, as when Linux grants `F_SETLKW` before a signal, not that it
  is still held after a later unlock or close; `EAGAIN` means nothing was
  taken. An attempt running on an older connection never takes after an
  unlock or `LockRelease` of the same owner that the service admitted
  from a newer connection of the guest. A wait that never reached the
  service and is sent again on the new connection runs there as a first
  attempt, ordered by `lock_seq` like any call.
- Operation numbers are not the order in which the service changed the
  locks: a wait can take after a later `LockRelease` answered. So every
  answer of `Lock`, `LockRelease`, `LockRenew` and `Release` carries
  `lock_seq`, which
  counts up in the order the service decided the answers, and the guest
  applies lock answers to its own table in `lock_seq` order, never in
  operation order. The numbers skip, since a `Getlk` and each try of a
  wait use one: a missing number is no lost answer, so the guest neither
  waits for gaps to fill nor drops an answer because a higher one
  arrived; where two outstanding operations of one owner overlap, the
  higher number's effect wins on the overlap. An answer given before the
  service looked at the locks carries 0 and changed nothing; a new run of
  the service counts from 1 again. An `Open` that replaces a handle id's
  file ends the locks it was the last link of without a number, which is why the guest's
  reopen after `EBADFD` is a `Getattr`, never an `Open`.
- A waiting `flock` never converts a flock its open file holds. While the
  open file holds a flock of the other type, before the first try or
  taken meanwhile, the wait ends at once with `EEXIST` and changes
  nothing; one of the type held answers 0 without a call to the kernel.
  A program's blocking conversion is two calls: a `Lock` without `wait`,
  which the kernel converts in one step; then, only after `EAGAIN`, a
  waiting `Lock`. Any answer but 0 to a flock without `wait` of another
  type than the one held that carries a `lock_seq` means the open file
  holds no flock; one with `lock_seq` 0 changed nothing. `EEXIST` is not
  "call again": the guest starts the conversion again with the first
  call. That differs from Linux: when another user of the same open file
  takes a flock during the wait, the restarted conversion can drop it
  while the conflicting holder is still there, where Linux's sleeper
  would wait for that holder to let go. Only programs that mix lock types
  through one shared open file see it.
- At most 32 calls of a service wait at once, across its connections;
  one more that would wait answers `EBUSY`, and a call whose context has
  already ended answers `EAGAIN` without taking a place. `EAGAIN`,
  `EBUSY` and `EINPROGRESS` only tell the guest to call again, and a
  waiting flock's `EEXIST` to start its conversion again. `EBADFD` on a
  handle the service does not hold, as after it restarted, tells the
  guest to reopen the handle with `Getattr` and set its locks again, or
  fence the file on `ESTALE`. A wait whose handle a try finds released, or naming
  another file, by the same run of the service also ends with `EBADFD`
  (a release or rebind after the last try answers `EAGAIN`, and the
  guest's next operation, naming the handle's `node` and `share`, gets `EBADFD` for a
  rebind to another file). A release by the guest means the program has
  closed that descriptor, so the answer does not matter to it; a rebind
  can only be another caller's, and the guest treats it as any `EBADFD`:
  it reopens with `Getattr` and fences the file on `ESTALE`. Every other
  errno reaches the program.
  For a range, the per-VM limits apply once a try gets past the conflict
  check: a new range blocked by another lock waits even when all 1,024
  lock descriptors are in use. A new flock at that limit answers `ENOLCK`
  at once, on either kind of share.
- A host process or container that blocks in the kernel for the same lock
  got it first in 28 of 30 handovers measured, and one that takes it again
  at once after letting go kept a waiting VM out for seconds, past a
  slice. No deadlock is detected, within one VM or across VMs: processes
  waiting for each other's locks wait until one lets go or its VM ends,
  where Linux would answer `EDEADLK` to a classic `fcntl` lock.
- `flock` and `fcntl` locks hold only within one VM, and memory maps are not
  shared across VMs. A SQLite database or a lock file in the home is not
  protected against the member's other sessions, as it is under Docker;
  [harnesses.md](../docs/harnesses.md#agents-in-session-vms) says how each agent's
  databases are kept apart.
- One connection of a VM can hold at most 128 requests in flight, each no
  larger than one 1 MiB write, and the unit's `MemoryMax` bounds the
  rest. A waiting `Lock` holds one of its connection's while it polls,
  and until its last try answers.
- While the data filesystem is below the server's disk reserve, the service
  lets no file take new space: a write that appends, or reaches past a
  file's end or into a hole, and a truncate to a larger size fail with
  `ENOSPC`
  ([failure-handling.md](../docs/failure-handling.md#recover-from-disk-pressure)).
  The exception is a file the VM truncated to a smaller size since the
  filesystem fell below: it can reach as many bytes as it held on disk
  before the first such truncate. That bound is each file's own and is set
  once, so truncating and rewriting never holds more than the files did.
  A `WriteCut` counts as a truncate to zero followed by its write.
  A write is checked against the file's size before it, so a client that
  sends several appends to one such file at once, which the guest kernel
  does not, can pass the bound once.
  `statfs` of a share on the data filesystem reports as available only the
  blocks above the reserve. A share on another filesystem reports its own
  available blocks, and its writes are refused all the same. The monitor
  reads the free space through its VM directory at most once a second. While a reading fails, those writes fail
  with its error, which the VM's `monitor.log` shows. The monitor gets
  `--min-free-disk` as `min_free_disk` in `launch.json` each time it starts,
  so a VM running since before a server update or a change of the option
  keeps what its monitor started with until it next boots or wakes from a
  save. The guest has no `fallocate` on these mounts.

## Agent programs

A session VM reads its agent's program from a read-only disk of its own,
once the server has built one, instead of through the file service. The
program is the agent's CLI, `~/.local/bin/<cli>` followed through its
links (for Claude Code, `~/.local/share/claude/versions/<version>`), and,
when the server drives the agent over ACP, its ACP server; when that file
is in an npm package in `~/.local/lib/node_modules`, the program is the
whole package.

- A disk holds one version of one program of one member's home: an ext4
  image in `<data dir>/vm/images/programs/`, named by a digest of the name,
  inode, size, mode and times of every file in it. Its files belong to
  root, are readable by every user and keep no set-ID bits.
- Each cold boot attaches the disk that matches what the home holds then,
  and a VM lets go of its disks once it powers off. A program without one
  loads through the file service, and the server builds its disk in the
  background from a copy of the program, one build at a time at the lowest
  CPU priority and in the idle I/O class; it also builds one when the agent
  updater installs a new version. A program over 2 GiB, 100,000 files or
  128 directories deep, or one that changes while it is copied, gets no
  disk.
- The helper mounts each disk read-only and binds the program over its path
  in the home, after the home and its overlay, so no agent path changes. It
  opens that path without following a symlink. A path the home no longer
  holds, or holds as another type, is left to the file service, and a disk
  the helper cannot mount is logged on the console, not reported as
  `boot_error`. Program mounts that do not fit the kernel command line are
  dropped with a warning.
- A process keeps reading the program from the disk it started from, even
  after a sleep, so an update that replaces the program in the home never
  changes it under a running agent. Once the home's copy changes, the guest
  drops the program's mount: a process started after that reads the new
  version through the file service until the next cold boot attaches its
  disk.
- While the mount is in place, the program's path is read-only: a write
  fails with `EROFS` and a rename over it with `EBUSY`, so an agent's own
  updater, such as `omp update`, cannot replace it in the session; the
  server's updater does, from outside. Claude Code's disk covers only
  `versions/<version>`, so `claude update` can still add a version beside it.
- An Isolated session's disk is built from the member's home, not from its
  overlay, so it hides a version the session installed in its overlay.

## Forwarded sockets

The server's Unix sockets cannot cross virtio-fs or the file service, so the
helper listens on the path the session expects, such as
`/run/cloudfield/coord3.sock` or `/run/cloudfield-signing/agent.sock`, and relays each
connection to vsock CID 2. Cloud Hypervisor delivers a connection to port `N`
to the host socket `<vsock socket>_<N>`, which the server points at the real
socket.

While the host socket does not answer, as during a server restart, the
helper stops listening on the path, so a connection there is refused exactly
as one to a stopped server's socket is, and the coordination client retries
it for 60 seconds. The helper listens again as soon as the host answers. The
one connection it accepted before it noticed waits up to 60 seconds for the
host; if its client hangs up first, for example because the call timed out,
its request never reaches the server.

When the path is an entry in a read-only share, as the coordination socket in
the run's shared directory is, the helper binds its own socket over the
entry. Linux drops a bind once its path names another inode, and the server
re-creates that socket on every restart, so the file service's mount gives a
socket in a read-only share an inode number made from its path, which stays
the same. The bind is still dropped when the guest looks the path up between
the server's unlink and its listen, or when the share is virtio-fs. The helper
watches the mount table and binds again, and a connection before that is
refused, which the coordination client retries.

## Served sockets

The other way round, `cloudfield.serve=<port>,<path>` makes the helper listen on
vsock port `<port>` for the host, which reaches it through Cloud
Hypervisor's vsock socket with `CONNECT <port>`, and relay each connection
to the Unix socket `<path>` in the VM. Once that socket accepts, the helper
sends one zero byte and then relays; a socket that is not there yet gets
the connection closed. `guest.DialServed` does the host's side and waits for
the byte, so a server can tell a socket that is up from one that is not.
The dictation engine's VM serves its engine's socket this way.

## The development browser

A session VM boots with the browser image's disk, serial `browser`, read-only,
and serves the companion's control socket
`/run/cloudfield-guest/browser/control/browser.sock` to the host on vsock port
2001. `Browser` drives the companion. `START` mounts the disk once per boot
under an overlay whose only write is the `/cloudfield-control` mountpoint, makes
that read-only, and mounts `/proc` (other users' processes hidden), a
read-only `/sys` and a `/dev` with only `null`, `zero`, `full`, `random`,
`urandom` and `tty`. Every start gets a fresh `/tmp` (512 MiB), `/dev/shm` and
control directory, and runs the program in the cgroup `session/browser`, with
the request's memory cap, no swap, 512 processes and its CPU cap. Being inside
the session cgroup, its memory and processes also count toward the session's
`memory.max` and `pids.max`, so the two together never take the helper's
reserve. It runs in new mount and IPC namespaces: the helper binary, still
root, makes the root its own with `pivot_root` and detaches the VM's, then
becomes the process's user without new privileges, installs a seccomp filter
that fails `socket` and `socketpair` of `AF_VSOCK` and `io_uring_setup`, whose
rings can make sockets too (vsock is not namespaced, and the VM's forwarded
host sockets are on it), and executes the program. A `chroot` would keep
Chromium from making the user namespaces its sandbox needs. One companion runs
at a time; a `START` of the one that runs, under the same process ID,
succeeds. `PAUSE` and `RESUME` freeze and thaw the cgroup; `STOP` kills
everything in it and unmounts its `/tmp`, `/dev/shm` and control directory, so
their memory goes back. `Stats` leaves the browser cgroup's out-of-memory
kills out of the session's.

## Sessions and processes

`Boot` first waits for the swap file and DAMON_RECLAIM ([Boot](#boot),
steps 9 and 10). It then starts the session the way Docker starts a
container, each step only after the one before succeeded:

1. Checks every `home` mount except an `overlay`: its target must be a mount
   point in `/proc/self/mountinfo`, at the path its symlinks lead to, and
   show its share's own file by device and inode, as Docker checks a
   subpath mount ([security.md](../docs/security.md#several-logins)). A mount that
   was never made, or that a later mount covers on its target or on a
   directory above it, would show the session what lies beneath: for an
   added login, the home's own sign-in under the added login's name. `Boot`
   then fails with `FailedPrecondition`, naming the target, and nothing of
   the session runs. A `home` mount at or beneath a later `state` mount is
   not checked: the state mount covers a login on purpose, once it seeded its
   copy. Which file each share holds is the host's to decide; the check
   proves only that the guest shows it when the session starts.
   It runs once per boot: a woken VM keeps its mounts, and root in the
   session can unmount them afterwards.
2. With `nested_docker`, and when the image has `dockerd` and `docker` on
   Docker's default `PATH`, `dockerd -H fd:// --cgroup-parent /session` as
   root, logging to `/var/log/cloudfield-dockerd.log`, which the main process's
   group can read. It gets the main process's environment with that `PATH`,
   never the session's, which starts in the member's home. `Boot` does not
   wait for it, which would add about a second to every launch: the helper
   listens on `/var/run/docker.sock` itself, mode `0660` with the main
   process's group, and passes the socket to dockerd as systemd's socket
   activation does (`LISTEN_FDS`, set by the `/bin/sh` that becomes dockerd).
   A `docker` command run before dockerd serves waits for its answer. When dockerd exits before the main process does, the helper
   logs its exit code and the end of its log on the serial console, and
   `docker` commands fail with `Cannot connect to the Docker daemon`.
3. The setup script, as `/bin/sh -ec "exec 2>&1; <script>"` with the main
   process's user, environment and directory, and no input. A nonzero exit returns its code
   and the last 16 KiB of its output, followed by dockerd's exit code and the
   end of its log when dockerd has exited, and the main process never starts.
4. The main process, under the ID `main`.

`Boot` returns the helper's own steps as PID 1 with how long each took
(`boot_steps`). A later `Boot` call, also from a restarted server, returns
the first call's result. The server sends the setup script until a boot that ran it started
the main process; later cold starts boot the root disk it set up, as a
container keeps its writable layer. A root disk the script never finished
on starts over from the image.

`Spawn` starts any other process. Its ID is the caller's and cannot be used
again while the helper keeps the process's record, so a spawn whose reply was
lost is found again rather than started twice; `main`, `setup` and `dockerd`
are reserved. The user is `uid:gid`,
`uid` or empty for root, with supplementary groups and the home taken from
the uid's passwd entry. `HOME`, Docker's default `PATH` and, on a terminal,
`TERM=xterm` are added when the environment lacks them. A relative program
is found from the working directory, which must exist; `Boot` creates the main
process's, as Docker does. Every process starts as the helper binary in `/`
with only `GODEBUG=asyncpreemptoff=1` in its environment, so its Go runtime
ignores the program's `GOMEMLIMIT` or `GODEBUG`; it receives the program's
environment on a memfd, enters the working directory and executes the
program. Go's runtime would otherwise interrupt an `execve` that waits on
the file service for over 10 ms and every retry of it, so a program in a
home served 40 ms away never started. Go's fork
holds the helper until the child's exec, so a child that reached the
[file service](#the-file-service) the helper serves would hang the VM. For
the same reason the helper must hold no regular file of the file service
open while it can start a child: since Linux 6.18.53 and 7.3, the guest's
kernel among them, the child's exec closes its close-on-exec files before
it releases the helper, and that close is a request only the helper can
answer. Its only such opens, the `cloudfield.seed` copies, the creation of a
missing bind target and go-fuse's check of a new mount, run at boot before
any child can start. A
start that does not report back within 10 seconds is killed and fails with
gRPC status `DEADLINE_EXCEEDED` and exit code 126: nothing of the program
runs. The helper waits for a start without holding its process table, so a
slow one holds up no other spawn. A guest still loading its memory after a
restore, or short of CPU, can take that long, so the server starts a process
of a managed execution (a keeper, a terminal, or, in a VM whose helper
predates `Connect`, the control command that asks about one) again until its
own deadline, and never reads such a failure as the execution being gone. A call with no deadline, as a close or a kill
makes, starts it once and goes on to end the session. A helper from before
this status reports the same failure as `FAILED_PRECONDITION` with the words
`the program did not start within`, which the server reads the same way. With
`no_new_privileges`, as Docker's `no-new-privileges` security option,
neither the process nor its descendants can gain privileges through a
set-user-ID program or file capabilities; Go cannot set this between fork and
exec, so the helper binary sets it before the exec. `Boot` gives the setup
script and dockerd the main process's setting. A process runs in its own session, either as the leader of a new terminal or with three pipes. A
program that cannot be executed fails the spawn with exit code 127 when it
was not found and 126 otherwise. A process a signal killed exits with 128
plus the signal number. The helper keeps the records of the 32 most recently
exited processes. An older one stays while its exit was not reported or its
output not read to its end, but only until 128 more processes have exited,
and once its output was read only its exit code is kept. The main process's
record it keeps for good. It reaps every orphan.

`Connect` reaches a process that already runs in the VM without starting
another one: the helper itself connects to the Unix socket the call names
and keeps the connection under the caller's ID as it keeps a process with
pipes. `Read` returns what the socket sends as stdout, kept under offsets
and lossless, so a restarted server or a client reconnected after a save
reads on from where it was; `Write` sends to the socket; `CloseStdin`
closes the connection's write side; `Status` reports exit code 0 once the
socket's peer closed the connection. A socket nobody listens on fails with
`NOT_FOUND`. The server reaches an agent's or a terminal's keeper
([enhanced-sessions.md](../docs/enhanced-sessions.md#restarts-and-failures)) this
way, and asks the supervisor of a command it started (`cloudfield-internal
dev-exec run`) to start, report on or stop that command, on the
supervisor's control socket. A report or a stop the guest does not answer
within 15 seconds is asked for again until the server's own deadline, and
is never read as the command being gone; a call with no deadline, as a
close or a kill makes, asks once. Before `Connect`, each of those ran a
process of the 65 MB server binary through `Spawn`, twice for a keeper
attachment, and a wake that waited over 10 seconds for one in a guest
short of CPU restarted the agent. A VM keeps the helper it booted with:
one from before `Connect` answers `UNIMPLEMENTED`, and the server runs
those processes as before. A supervisor that ended left its exit record
in a file, which a control process still reads.

`ConnectHelper` is `Connect` in a [helper](#helpers), and `Connect`
refuses a request that names one with `INVALID_ARGUMENT`. The request
names the helper by the same `HelperRef` as `Spawn` and is refused with
`FAILED_PRECONDITION` for a run the guest does not hold, for another
generation or incarnation, and for a helper that is removed or being
removed. A process ID that starts with `helper-holder-` is refused as it
is for `Spawn`. The call dials the path as that helper sees it. The path
must lie inside one of the helper's root directories, where its agent
keeper listens as root, or inside its `/tmp`, where a managed command's
supervisor listens as the helper's user, as it does as the session's
user in the VM. Anything else, such as a private directory, a tree or
`/dev/shm`, is refused with `INVALID_ARGUMENT`. PID 1 enters none of the
helper's namespaces: each process of a helper mounts its view in a mount
namespace of its own. It opens the helper's own directory on the data
disk and resolves the rest of the path beneath it with `openat2`,
following no link, and refuses a path with one. It dials the file it
resolved through its descriptor, so the socket's name is not limited to
the 108 bytes `Connect` takes; a rest of the path longer than the
kernel's 4,096 bytes fails with `INTERNAL`. A frozen or quiesced helper
is not refused, since the call starts no process. The connection is a
process of the table like any other: `Read`, `Write`, `Signal` and
`Status` find it by the caller's ID and take no ref. `RemoveHelper` kills
the helper's processes, which listen in those directories, and also
hangs up every connection `ConnectHelper` made to that life of the
helper, so a connection whose reader went away ends too; what its output
held stays readable until the record goes, and the removal does not wait
for a reader.

What a caller of `guest.Client.ConnectHelper` gets:

- `guest.ErrNoSocket` (`NOT_FOUND`) while nothing listens at the path yet,
  or the helper's directory is not placed again after a boot: the caller
  tries again.
- `FAILED_PRECONDITION` for a guest booted without helpers, which also
  reports no `helper-keepers`, and for a helper the guest does not hold:
  unknown, of another generation or incarnation, removed, or being
  removed. That life of the helper is over.
- `INVALID_ARGUMENT` for a path outside the two kinds of directory, one
  with a link, and a reserved process ID.
- `errors.ErrUnsupported` from a guest whose helper has no `ConnectHelper`
  call, which answers `UNIMPLEMENTED`.
- The call waits while `StartHelper`, `FreezeHelper`, `QuiesceHelper` or
  `RemoveHelper` of the same helper runs, which can outlast the caller's
  deadline by the length of a removal. The call checks its context for
  the last time right before it records the connection with the helper.
  A call whose context ended by then returns the context's error, also
  where the path or the dial failed, and leaves no connection.
- A call past that check succeeds even if its caller no longer waits.
  A call that made the connection but whose answer the caller never
  received leaves a connection under that ID until the connection ends
  or the caller removes the helper; a caller that tries again uses a new
  ID.

PID 1 passes `SIGHUP`, `SIGINT`, `SIGQUIT`, `SIGTERM`, `SIGUSR1`, `SIGUSR2`,
`SIGALRM` and `SIGWINCH` on to the main process, as `docker-init` does. When
the main process exits the helper keeps running, kills every process left in
the session cgroup, as a container's end does, and drops the clean page cache
(`/proc/sys/vm/drop_caches`) so the host gets the memory back. The server
reads the exit code and powers the VM off, unless its checkouts live on its own disks ([Checkouts](#checkouts)):
then the VM stays up for the git work that ends a session on its checkout,
the last snapshot, the final commit, branch publication and evidence, until
the session is removed, started again, or 10 minutes pass. A stop whose end
of the main process the helper never confirmed powers the VM off at once.
Meanwhile the VM reads as exited: exec and attach are refused, as for a
stopped container.

## Output and input

The helper keeps each output stream under offsets that count its bytes from
the process start. `Read` names an offset and waits for bytes there; a negative
offset returns the current end at once, so a reader that starts from now has
a known place to ask from again. Reading at an offset also acknowledges the
bytes before it. A lossy stream keeps its newest 256 KiB, and a reply whose
offset is past the requested one says what was dropped. A `lossless` process
blocks once 256 KiB of its output are unacknowledged. A stream ends once its
process and every descendant closed it, or one second after the process
exited with what the pipe then still holds, which a lossless stream keeps
for its reader however late it comes.

Because the output stays in the VM, a restarted server attaches by ID and
reads on from what the helper still holds, and so does a client whose
connection a save and restore cut.

`Write` takes the caller's deadline as the deadline of the write itself and
reports how many bytes the process took; it never closes the input.
`CloseStdin` closes a pipe process's input. On the server, closing an
attachment's input ends its `Write` in flight at once, without the helper's
answer, which a frozen guest never gives.

## Limits, stats and the clock

The session's process limit from `Boot` is the `pids.max` of
`/sys/fs/cgroup/session/procs`; the session cgroup's own is 1280 above it,
room for the agent's cgroup (see below). A guest that runs
[helpers](#helpers) gives `session/helpers` the same limit again, for all
helpers together with their agents, and the session cgroup the sum of both
plus the 1280: with `procs` and the helpers both full, the session's agent
still starts. Unlimited stays unlimited for all three.
Its `memory.max` is the session's memory limit from `cloudfield.memory`, as a
container's: the server boots the guest with that limit plus a 32nd of it
plus 432 MiB, so what the kernel and the helper hold, the free memory the
kernel keeps back, 48 MiB for the helper to grow and, in a VM with
checkouts, up to 96 MiB (a sixteenth of the VM's memory at most) for the
[git service](#the-git-service)'s anonymous memory, which its 256 MiB cap
does not keep from the helper, all stay outside the session. If the guest's
`MemAvailable` when the helper starts, less those reserves, is below the
limit, the session gets that instead. The swap file, a quarter of the
limit, is the guest's own: the host swaps none of a VM's memory. A guest
woken from sleep holds the memory it has not written since as page cache of
its memory file ([Save and restore](#save-and-restore)), which the host can
drop under pressure and reads back from that file.
A session that filled the VM would leave the helper no memory to
serve the file service, and pages the session faults back in from it would
never arrive, so the kernel would thrash instead of killing a process. The
helper, as PID 1, is never the kernel's OOM victim. The file service holds
at most 8 MiB of requests at once and the kernel queues the rest; what it
keeps per file the kernel caches, about 1 KiB, is not bounded, and the
kernel frees it under memory pressure.

On a boot with a memory ceiling, PID 1 must be able to give the session
its full initial limit. It reserves the difference between that limit
and the guest's initial `MemTotal`. The host calls `SessionMemory` with
both limits zero to read the current limit and online RAM. To raise the
limit it supplies the current and target sizes in bytes. The target must
fit below the ceiling or equal it, with the boot reserve still available.
PID 1 checks `memory.max` after the write before reporting the new limit.
The swap file keeps its original size.
Every process the helper starts begins in its leaf `/sys/fs/cgroup/session/procs`,
and dockerd puts nested containers beside it, so they count too. The helper
itself stays outside.

The helper also creates `/sys/fs/cgroup/session/agent`, a leaf beside
`procs` for the agent's own processes, whichever agent it is and in both
modes. Its `memory.min` is what the agent holds, at most 512 MiB: reclaim at
the session's memory limit leaves that alone, so a command that fills the
session pushes the session's other processes to swap, not the agent. The
helper sets it every 250 ms to the cgroup's anonymous, mapped file and kernel
memory. The rest is file cache, which stays charged to this cgroup after the
command that read it left or ended, and which the session can reclaim.

At the session's memory limit the kernel kills the process with the highest
OOM score in the session, which is the largest one unless scores are
adjusted, and that would often be the agent. So the helper keeps the agent's
processes at an `oom_score_adj` of `-500`: the kernel kills any process in
the session at the default score before the agent, unless the agent holds
half the session's memory and swap more than that process. It picks the
largest of them, so a database started from a terminal can die before a
smaller command of the agent, and nothing restarts it.

An agent enters its cgroup as it starts: the keeper of an Enhanced agent
moves itself and the exec that started it, and a Standard session's
supervisor starts the agent, not the login shell, through `terminal-child`,
which moves itself. Every child inherits the cgroup and the score, so every
250 ms the helper reads the cgroup's processes from `/proc`
(`internal/guest/helper/agent_linux.go`), sets the agent's own to `-500`, and
sets every other one to `0`, unless its score is higher, and moves it to
`procs`. A process is the agent's own when it is

- `dev-exec`, `acp-keeper` or `codex-app-server`, the programs of Cloudfield
  that host an agent;
- a child of the supervisor, `acp-keeper` or `codex-app-server`;
- a child of one of the agent's processes that runs the same program file or,
  where the parent is `node`, is neither a shell nor the leader of a session.
  Node agents start their commands as session leaders, which a command still
  is once its shell replaced itself with it;
- Codex's `codex-code-mode-host`, through which it runs its commands, or omp's
  `__omp_worker_daemon`, which leaves the process that started it.

Anything else is a command, and so is what a command that ended left
running, which `dev-exec` adopts. What a `node` agent starts directly without
a session of its own, such as a stdio MCP server, stays with the agent. An
agent a person starts in a login shell is not protected.

A command that is not moved yet counts against the agent's cgroup, which
holds at most 1024 processes and threads. The session's limit allows those
and 256 more above the limit of `procs`. While a command forks without end,
the agent can be refused a process or thread for about a second, until the
helper has moved the command's processes to `procs`; from then on `procs`
refuses the command. The kernel lets the helper move them into a full `procs`,
where they would hold the agent's room for as long as they live, so once no
command is left in the agent's cgroup the helper raises the session cgroup's
limit by what `procs` holds above its own. Nested containers and the browser
sit beside `procs` and count against the session cgroup only, so a fork bomb
inside a nested container can still use that room.

Any session process may enter the agent's cgroup, whose `cgroup.procs` and
the session cgroup's are writable, and stays until the next pass, so this
orders accidents, not a hostile command. A Docker session's container runs at
`500`, under runc and Sysbox alike, which is what has a host out of memory
kill its processes first
([failure-handling.md](../docs/failure-handling.md#recover-from-memory-pressure)),
and has no agent cgroup, so the agent stays as it is there. A VM keeps the
helper it booted with, so one booted before this has no such pass until its
next cold start.

`Stats` reports CPU time outside idle and I/O wait from `/proc/stat`, and
from the session cgroup its OOM kills less the development browser's, its
task count, its memory in use and its `memory.max`, the limit a process of
the session is killed at. Memory in use is `memory.current` less the `inactive_file` of
`memory.stat`, as `docker stats` counts a container's, so the kernel, the
helper and the git service, which are outside the session, are left out.
Without the session cgroup, OOM kills and memory are the whole guest's: the
kernel's OOM kill counter, and `MemTotal - MemAvailable` of `MemTotal`.
Insights shows these, and beside them what the VM holds of the host's
memory, the figure `MemoryUse` reads.

`MemoryUse` reports what each running VM holds of the host's memory, read
from its unit's cgroup (`/sys/fs/cgroup/cloudfield.slice/cloudfield-vm-<key>.service`)
with no call into systemd or the guest: `memory.current` less the
`inactive_file` of `memory.stat`, the working set as the kubelet and
`docker stats` count it. That leaves out disk cache the host
can drop and counts what the guest's figure misses: guest page cache,
which the guest counts as available but lives in the VM's RAM, and the
memory of Cloud Hypervisor and the VM's file services. A VM whose cgroup
cannot be read counts as its unit's cap, its guest's RAM plus 512 MiB.
`SavedMemory` reports the disk a saved VM's state takes, the most a woken
guest reads back in, after waiting for a save or restore of that VM under way. A
saved state that cannot be read counts as the unit's cap, one that is gone
as nothing. A wake is admitted only when that fits
([failure-handling.md](../docs/failure-handling.md#recover-from-memory-pressure)).

A restored VM's clock stopped while it was saved. The server calls
`SetClock`, through `guest.Client.SyncClock`, after every restore. Before a
save it calls `Sync`, which writes every filesystem's dirty data to its
disk, so the cache disk of a saved VM that is deleted without a restore
holds what the session wrote. A save's `Sync` then drops the guest's page
cache.
`CacheUse` returns how many blocks and inodes the cache volume has free
(`statfs`). The server asks before `Boot` on a new cache disk, after the
`Sync` of a save and before `PowerOff`, and promotes the cache only when a
count moved ([environments.md](../docs/environments.md#sessions-in-virtual-machines)); a helper
that does not answer counts as one whose cache grew.
`TrimCache` deletes the least recently used `go-build` entries the session
added to the cache volume, not used in the last 2 hours, until all it added
holds at most `keep_bytes`. The
server calls it once, with 8 GiB, when a session's sandbox reaches 80% of
its disk limit, and waits at most a minute. It refuses a VM whose vCPUs
are stopped, and takes a helper that does not know the call as done.
Free page reporting hands the freed memory to the host in passes 2 seconds
apart, each about a sixteenth of the guest's free memory, so the server
waits until a 4-second check sees under 16 MiB more come back, at most 40
seconds, then calls `Sync` again for what the session wrote meanwhile, and
saves. That second `Sync` also asks a woken guest for its free page frames
([Save and restore](#save-and-restore)). The saved state then holds about what the session uses: a 2 GiB VM
whose page cache held 1400 MiB wrote 137 MiB of memory in a 21-second
save, against 1228 to 1315 MiB in 7 seconds before the wait
(`TestKVMSaveWritesOnlyWhatTheSessionUses`). The host has the memory back
as each pass reports it, before the save ends. A VM frozen because the host
was running out of memory
([failure-handling.md](../docs/failure-handling.md#recover-from-memory-pressure))
is saved with neither `Sync` nor the wait, which would let its guest run:
its saved state holds its page cache too.

## The disk limit

The server holds a session to its
[disk limit](../docs/failure-handling.md#disk-limit-per-session) through
the helper. On every 5-second disk check it calls `DiskBudget` with the
limit and what the session's disks take on the host. The helper notes each
filesystem's free blocks (`statfs`) at the call. At once, then every
250 ms, it counts what is left: the limit, less the server's figure, less
what each filesystem grew since the call. It then sets each ext4 filesystem's
`/sys/fs/ext4/<device>/reserved_clusters`, the blocks ext4 gives no writer,
root included, and an XFS checkout disk's reserved block pool
(`XFS_IOC_SET_RESBLKS`), which XFS gives no writer either, so that the free
space a writer finds is:

| Filesystem | Free space |
| --- | --- |
| A checkout disk | What is left plus 512 MiB, so a session that filled `/tmp`, its caches or its root disk can still edit and commit in its checkouts |
| The root, data and cache disks | What is left |
| The state disk | Not held |

Each filesystem's growth is counted at each pass, so writers on different
disks can each take the same remaining bytes between two passes: a
session can pass its limit by up to what was left times the number of its
other disks, less the nearer it is to the limit. That is accepted: the
limit is a policy number. Root in the guest can also rewrite the reserve
files and lift the limit altogether; the server's backstop pauses a
session measured far past its bound and still growing
([failure-handling.md](../docs/failure-handling.md#who-can-get-past-the-limit)),
and its low-disk guard pauses one that fills the host's disk.

For a session whose main process (`Boot`'s user) is not root, the reserve
also covers the blocks ext4 keeps for root, which the git service, running
as root, can still use. For one whose main process is root it does not,
so a process of another user, such as a database in a container writing a
volume, is refused that share's worth earlier. A reserve is never set below the
one the filesystem had when the helper first read it. A limit of 0, which
the server sends once a session's agent stopped and before the commit at
its end, puts that value back, and so does the helper on its own for a
budget the server has not renewed for 30 seconds, so a server that stopped
watching never leaves the session's writes failing. A call whose reserve
could not be written or put back fails. A write past what is left fails with `No space left on device`;
deleting, renaming, overwriting in place and truncating still work, and
`df` shows what is left as available. The server's figure trails the
guest by the writes still in its page cache and by the deletes discard has
not yet reached the host, so what is left can be off by those until a later
call: a call gives a writer back what its page cache held, up to
`vm.dirty_ratio` of the VM's memory. On XFS a call also gives back the
blocks speculative preallocation reserved past a growing file's end,
which the guest counts as used and the host only once written, so one
large write can pass the limit by more than on ext4: a 1 GiB VM's XFS
checkout took 665 MiB against its 512 MiB commit room. ext4 discards freed blocks at its next journal commit, 5 to 10
seconds after a delete, and XFS at its next log push, 10 to 35 seconds
after, measured on loop disks; so a pass that sees a filesystem free
16 MiB or more since the last syncs it, off the pass and one sync at a
time, and both discard within a second.

A mount sets the reserve back to its default, so the helper reads each
reserve on every pass and writes only one that differs. A cold start
begins again with no budget until the first call. A VM restored from a save
keeps the helper's budget, and the first call after the wake starts a new
count. XFS has no reserve file and no blocks kept for root: its pool,
which `statfs` counts as used, is set to the free blocks and the pool less
what is left, never above those, as a larger request takes blocks freed
later; the helper counts the blocks the pool holds as nobody's writes, and
a lift or the 30-second expiry gives back the pool the filesystem had at
its mount. Measured with 1 MiB writes, XFS stops a writer, root included,
within a write of what is left, and a new file fails about 200 KiB before
that, a working copy about 1 MiB before. Any other filesystem without the
file is left alone, though its growth still counts. A helper older than the call answers
`Unimplemented`: its session has no limit in the guest until its next cold
start. `TestKVMDiskBudgetFailsWritesAndGivesThemBack` checks it on a real VM.

## Save and restore

An idle session's VM is first only paused, with Cloud Hypervisor's
`vm.pause`, and resumed with `vm.resume`
([failure-handling.md](../docs/failure-handling.md#sessions-in-vms)). The monitor
process keeps running, so the guest's memory, the helper's connection and
every stream through it stay as they are, and nothing below applies until
the VM is saved. `vm.pause` is used instead of the unit's cgroup freezer,
which the memory brake uses, because it tells the guest kernel that it was
stopped: on a test host the guest logged RCU stall warnings after 3 of 5
cgroup freezes of 2 minutes or more and after none of 4 pauses. The guest's
clock source keeps counting while it is paused, so its clocks are right
after the resume; the server sets the wall clock once more all the same. A
paused VM that the server saves because the host is short of memory is
saved as it stands, without the `Sync` steps below, so its saved state
holds its page cache too.

A save is Cloud Hypervisor's `vm.snapshot` of the paused VM: its
configuration, its device state and `memory-ranges`, a file of the guest's
memory. A restore starts Cloud Hypervisor with `--restore
source_url=file://<vm dir>/snapshot,memory_restore_mode=copyonwrite`, which
maps that file as the guest's memory instead of loading it: the guest reads
a page from the file when it first uses it, and a page it writes becomes a
private copy in memory. The file is never written through that mapping.

A VM directory holds one saved state, in `snapshot`:

| The record says | `snapshot` is |
| --- | --- |
| saved | The state the next wake restores. Nothing writes it. |
| running, after a wake | The state that wake restored. The guest's memory is mapped from its `memory-ranges` until the monitor ends. |
| running, never slept | Absent. The guest's memory is shared anonymous memory. |

A save goes in these steps:

1. `Sync`, the wait for free page reporting, and `Sync` again, as above.
   The second asks a woken guest for its free page frames: the helper
   reads `/proc/kpageflags` and returns one bit per frame, from frame 0 to
   the end of the last range of RAM in `/proc/iomem`, set where the page
   allocator holds the frame free. A list it cannot make comes back as an
   error in its own field of the reply and fails no `Sync`. The list is 1
   MiB per 32 GiB of guest addresses, more than any other reply of the
   helper, so the server allows that `Sync` a reply as large as the list
   of the memory ranges in `snapshot/state.json`, plus the 1 MiB every
   reply may take. A VM that never slept has no memory file to punch and
   is asked for no list.
2. The punch. On a woken guest the server punches every listed frame out of
   `snapshot/memory-ranges`, the file the guest is mapped from, so the next
   state, a clone of that file, takes no disk for memory the guest has
   freed. It punches only when all of this holds, and otherwise logs
   `nothing punched out of the memory file before a save, which is larger
   for it` with the reason and saves as it is:
   - the record does not say saved;
   - the Cloud Hypervisor process, the monitor's child in the unit's cgroup,
     maps all of the file privately, by the device and inode in
     `/proc/<pid>/maps` against the file the server holds open; the punch
     goes through that handle;
   - the ranges of guest memory, read from the memory manager's
     `memory_ranges` in `snapshot/state.json`, add up to the file's size;
   - the list is exactly as long as the frames up to the end of the last
     range need. Frames outside the ranges are ignored.

   A VM that never slept maps no file and is not punched.
3. The pause, and the unit's memory limit lifted (below).
4. `vm.snapshot` into `snapshot.next`. For a woken guest Cloud Hypervisor
   clones the file it restored from, through the handle it kept, and
   writes the pages the guest changed; for a VM that never slept it writes
   a sparse file of the memory the host holds. The files and the directory
   are synced.
5. `snapshot.next` and `snapshot` change places in one
   `renameat2(RENAME_EXCHANGE)`, a plain rename when there is no `snapshot`
   yet, and the VM directory is synced.
6. The record is written as saved. If that fails, the two change back.
7. The monitor is shut down, and `snapshot.next`, now the state the guest
   was mapped from, is removed.

A save that fails before step 5 removes `snapshot.next` and resumes the
guest, which was mapped from `snapshot` throughout. Until step 6 the record
says running, so no order of crashes restores a state that is not whole:
a server that dies between steps 5 and 6 leaves the guest paused on a file
that is now in `snapshot.next`; the next server resumes it or saves it
again, and that save, finding another file in `snapshot` than the one
mapped, skips the punch once.

`snapshot.next`, and the `snapshot.used` a wake of an older release left,
are leftovers at any other time: every save, wake, start and stop removes
them. A start, and a stop once the monitor has ended, remove `snapshot`
too, whatever the record says: the saved state a stop discards, or the
memory file of a woken guest whose monitor died.

The punch changes a file Cloud Hypervisor's documentation says must not
change while the VM lives. It is safe because a page the guest wrote is a
private copy no punch reaches, and nothing reads what a free frame held:
the guest kernel zeroes every page as it hands it out. The helper checks
that at boot, in the kernel's own boot line,

```
mem auto-init: stack:all(zero), heap alloc:on, heap free:off
```

and that it can read `/proc/kpageflags`. A kernel that fails either, such
as one set with `vm-kernel` and built without
`CONFIG_INIT_ON_ALLOC_DEFAULT_ON=y` (or booted with `init_on_alloc=0`) or
without `CONFIG_PROC_PAGE_MONITOR`, gets a `boot_error` and its session
does not start. A guest booted by a release before the list, which keeps
its helper through every sleep, sends none: nothing is punched and its
memory file only grows until the session next starts from its disks.

If Cloud Hypervisor logs `restore source not cloned` during a save, or
`snapshots will write all guest memory` during a wake, the server logs a
warning with the VM: that save wrote, or the next will write, all of the
guest's memory.

`TestKVMSleepWakeChain` covers this on a 5 GiB VM saved and woken twelve
times: on three saves it reads all of the paused guest's memory, punches,
saves and reads the new file from disk, and a page may differ only if the
guest listed its frame as free and it now reads as zero. A punch from a
shifted range table must fail that check.

The page cache the snapshot writes is charged to the VM's unit. Held to
the unit's `MemoryMax`, the save of a VM whose session filled it reached
the limit, and the kernel could then kill Cloud Hypervisor (`Memory cgroup
out of memory: Killed process ... (cloud-hyperviso)`), which lost the
session's memory. So the save lifts the unit's limit once the guest is
paused and can take no more memory, with `systemctl set-property --runtime
<unit> MemoryMax=infinity`
(`TestKVMSaveOfAFullVMNeverReachesTheUnitsMemoryLimit`). It does not write
the unit's `memory.max` itself: systemd writes `MemoryMax` back from its
own record whenever it applies the unit's settings again. `systemctl
daemon-reload` does that, and so does a `systemctl set-property` of any
other setting of the unit, as the one that ends a starting session's CPU
weight ([environments.md](../docs/environments.md#sessions-in-virtual-machines)).
With the limit lifted in systemd's record, both leave it lifted
(`TestKVMASaveKeepsItsLiftedMemoryLimitWhenSystemdAppliesTheUnitAgain`).

A saved VM's unit ends, and the lifted limit ends with it: systemd keeps
the setting in `/run/systemd/transient/<unit>.d/` and removes it with the
unit, so the next unit of that VM, after a wake or a start, has the
`MemoryMax` it starts with (the same test). A guest that stays paused in
its unit, after a save that failed or one a stopping server cut short,
keeps no limit until it is resumed. The resume sets the limit from the
VM's record the same way, once Cloud Hypervisor has answered, which it
does only when it is done writing a snapshot, and after a failed save has
removed the files it wrote: resumed with the limit under their page cache,
the monitor was killed the same way
(`TestKVMAResumeAfterASnapshotGivesTheUnitItsMemoryLimitBack`).

Cloud Hypervisor can also load the memory on demand
(`memory_restore_mode=ondemand`): it resumes at once and copies each page in
through `userfaultfd` on its first use. That mode is not used. Through v55.0
it takes a page that is already in the guest's memory as loaded
(`UFFDIO_COPY` answers `EEXIST`), so a page anything read before the
`userfaultfd` was registered keeps the zeros of that read instead of its
saved bytes. Measured with v54.1: on a hosted runner a host process reads each new process's
memory through `/proc/<pid>/mem`: of 31 restores of one saved 5 GiB VM
whose memory file was read from disk, 12 came back with 11 to 419 saved
pages zeroed at the start of the RAM past 4 GiB, and all 7 such VMs that
were resumed died by their third wake. A mapped file has no such window:
`TestKVMSleepWakeChain` reads the new monitor's guest memory through
`/proc/<pid>/mem` during every wake, every other time with the memory file
out of the page cache.

A restore first rewrites `memory.shared` to `false` in the saved
`config.json`, which mapping the file needs and a state saved before its
first wake, or by an older release, does not say; no other field changes,
and a file that already says so is not written. With the guest still
paused it then checks, as the punch does, that Cloud Hypervisor maps all of
`snapshot/memory-ranges` privately. Cloud Hypervisor copies the memory
instead when it cannot map it; such a wake is stopped and fails with the
tail of `monitor.log`, and the saved state stays for the next one.

A woken guest's memory is not shared memory, so the host's huge page
setting for shared memory does not reach it, and the server changes nothing
for it. Cloud Hypervisor asks for huge pages on the mapped file as well; the
kernel then reads the file in 2 MiB pieces where it is not in the page
cache, and a page the guest writes is always a private 4 KiB copy. Cloud
Hypervisor v55.0 maps a saved file only as plain private memory: with
`hugepages=on` or `shared=on` it copies the file instead, which a wake
refuses. Copying a saved guest into huge pages was tried with an earlier
release and dropped: every saved range then takes whole 2 MiB pages, and a
guest that had filled and freed memory for 7 minutes held 1580 MiB of the
host instead of the 1012 MiB it had saved, and its next save wrote 1500 MiB
instead of 990 MiB.

The load gets 60 seconds, whatever the VM's size. The resume and the
answer of the guest's helper then get 90 seconds.

A woken VM keeps `snapshot` for as long as it runs: its memory file takes
about the disk of the memory the guest holds, disk reclaim cannot free it,
and an I/O error on the data filesystem, or XFS shutting down, kills the
monitor of every woken VM
([failure-handling.md](../docs/failure-handling.md#sessions-in-vms)).

A saved state matches the VM's disks only until the guest writes one:
saved memory restored over newer disks would corrupt them. So before it
resumes the guest, a restore records in the VM's record (`resumed`) the
modification time of every disk the saved `config.json` lets the guest
write, and the saved state is restored a second time only while none of
those times has moved. From the resume on, the record reads running:

- A resume that Cloud Hypervisor refuses leaves the guest paused, as saved.
  The restore resumes it up to 3 times, then stops it as in the next case.
- A guest that restarts, which Cloud Hypervisor's event log reports, or
  whose unit stops before the helper answers is not the saved one. The
  restore pauses it, stops the VM and fails with the tail of `monitor.log`
  and `console.log`. For a guest that restarted the server log gets the
  first 100 lines of `console.log` as well: each monitor starts that file
  again, so they are what the woken guest printed as it died. With the disks
  unwritten the saved state is kept for the next restore; otherwise it is
  dropped, and the error says why, such as `its guest wrote its disks`, and
  `it has no saved state`.
- A server that stops between the resume and the answer leaves a running VM.
  The next server saves it again, which replaces the saved state, or its
  next wake takes the guest up, which only has to answer; a stop discards
  the saved state. A save refuses a guest whose event log reports a
  restart, which leaves the restart for the next wake to find, as above.
  With no monitor left, the next restore restores the saved state again if
  the disks are unwritten and drops it if not.
- A guest that still runs but does not answer, or whose clock cannot be set,
  keeps running without its saved state, for the caller to take up.

### A VM that died awake

A session whose VM is lost while awake falls asleep and wakes from its disks
(`internal/scheduler/vm_revive.go`), as one whose VM died asleep always did.
There is no restart path of its own, so admission, the awake limit, the
retries and a server restart treat it as any sleeping session. The wake is
the agent's mail: the inbox stores the notice and retries it, so no timer or
queue does.

`revived_at` in the session's record refuses another revive for an hour, also
after a restart: a VM that dies at every boot must not boot forever, and a
parent that waits on a subsession must be told.

## Freezing the root disk

`Freeze` flushes the root filesystem and holds every write to it, as
`fsfreeze` does, so the server can copy the root disk whole for **Save
environment**. Reads go on, and so do writes to the data disk and the share.
`Thaw` ends it and reports whether the filesystem was still frozen; thawing
one that is not frozen is not an error. The helper thaws by itself at the
deadline the request names, at most 10 minutes, so a server that dies
mid-save never leaves the VM unwritable, and a copy that outlasted the
deadline can tell. A second `Freeze` moves the deadline. `PowerOff` thaws
first, since its sync would wait on a frozen filesystem.

For a paused worker export or an editor draft, `PowerOffWithState`
syncs the disks, checks each state mount against the state device and
freezes that filesystem until shutdown. The worker waits for the reply
and for the VM to stop before reporting a clean disk. An older guest
cannot confirm this operation.

## Checkouts

A session's checkout and each of its extra repositories live on a disk of
their own, not in a directory on the server. The server keeps one prepared
disk per workspace, base commit and owner, under
`<data dir>/vm/images/prepared/`: a filesystem, XFS or ext4
([The checkout disk's filesystem](#the-checkout-disks-filesystem)), whose
`checkout/` holds a self-contained clone at the base commit on the branch
`cloudfield-prepared`, owned by the session's user. The first session on a base
builds it (1.7 seconds for 40,000 files on local NVMe, as ext4); every later
one gets a qcow2 disk over it in
`<data dir>/checkouts/<run-id>/disk.qcow2` in constant time (17 ms). That disk
goes with the checkout, not the VM: a session's end keeps it only while it
holds work the branch lacks
([A kept checkout](../docs/failure-handling.md#a-kept-checkout)). A session that
resumes uses a kept disk as it is; otherwise the new disk is cut over the prepared disk of the base branch's current
commit, and its first boot puts the session's branch at its tip
([Resuming an ended session](../docs/failure-handling.md#resuming-an-ended-session)).

A prepared disk is deleted once no session disk is over it, except the one of
the base branch's current commit: the server keeps that per workspace and
owner, linked under `<data dir>/vm/images/kept/<workspace>/<uid>-<gid>`, until
the workspace is deleted or the data filesystem is 85% full
([Recover from disk pressure](../docs/failure-handling.md#recover-from-disk-pressure)).
When a source mirror moves the base branch, the
server builds the new commit's prepared disk in the background for every owner
kept there, for one commit at a time per workspace: a commit the base has left
before its turn is skipped. During a fast-forward a fresh launch at the new
base takes the new disk if ready, otherwise the previous disk for the same
workspace and owner if ready. Only small updates use the previous disk:
up to 16 MiB of new objects and changed files combined, with bounded Git
listings, no change to `.gitattributes` and no session limit below 1 GiB.
These writes come out of the launch's 1 GiB booking, not a separate disk
build's, and stay on the session's overlay. As on a reopen, `Install` brings
the missing objects before `Setup` checks out the requested commit. This launch also
advances the base branch's remote-tracking ref and its local branch if
present. With neither disk ready the launch waits for the new one. An
adoption can replace history, so never offers the old disk. A refresh from
the launch panel
([Launch and mirror failures](../docs/failure-handling.md#launch-and-mirror-failures))
moves the base too, so each upstream commit that arrives while someone edits
a task costs one build per owner, and the disk of the commit before it stays
until the server next deletes unused disks, every hour and when a VM is
removed.

The helper mounts each checkout disk on `/run/cloudfield-guest/checkouts/<key>`,
binds its `checkout/` at `/run/cloudfield-guest/data/git/<key>` for the git
service and at the target for the session.

### The checkout disk's filesystem

A new prepared disk is XFS made with `reflink=1`, so a session can clone
files on its checkout disk in constant time, the base of cheap extra working
copies. ext4 cannot clone. xfsprogs 6.6's `mkfs.xfs` cannot fill a filesystem
from a directory (`-p <dir>` fails) and its protofile loses mtimes and
rejects a symlink target with a space, so the server, root for session VMs,
mounts the new filesystem and runs the same fill into it: `vmimage.fillXFS`
attaches the image to a free loop device with `LOOP_CONFIGURE` and
`LO_FLAGS_AUTOCLEAR` and mounts it with `mount(2)`, no `losetup` or `mount`
program. The device detaches itself when the last holder lets go: at the
unmount, or when a server that dies before the mount closes its descriptors.
A kernel built without `CONFIG_BLK_DEV_WRITE_MOUNTED`, the guest kernel
among them, refuses to mount a device someone holds open for writing, and a
loop device is writable only when attached through a writable open; a
second, read-only open keeps the device attached while the writable one
closes before the mount. A fill that fails, or whose processes keep the filesystem busy,
fails the build: the filesystem is unmounted, or detached lazily, before
the work directory goes. Opening the image store detaches whatever is still
mounted at `<data dir>/vm/images/tmp/*/mnt`, which a server stopped
mid-build leaves. Filling this repository's checkout took 4.9 seconds,
`mkfs.xfs` to unmount; the XFS log takes 64 MiB of the host's blocks per
prepared disk, where ext4's journal takes none.

An XFS prepared disk is stored under its key with `.xfs` appended, a name
no caller's key can have, and its ID is `prepared:<key>.xfs`. A key without
the mark holds ext4, so a prepared disk an older server built keeps serving
the disks made over it and its kept slot, and the next build of the key is
XFS beside it; the sweep deletes the ext4 one once nothing links it.
`NewCheckoutDisk` returns the ID it used, which the git engine records for
flattening. Where `mkfs.xfs` is missing, has no feature set for the guest
kernel, or the host has no loop device or no XFS (`ENODEV`), the store
builds ext4 for the rest of the run and logs the reason once; any other
failure to make or mount XFS makes only that prepared disk ext4, and the
next build tries XFS again.

`mkfs.xfs` takes its features from its own LTS feature set,
`/usr/share/xfsprogs/mkfs/lts_6.6.conf`, or `lts_6.1.conf` where xfsprogs
is older than 6.6 (`-c options=`): both have reflink, and the guest kernel,
Linux 6.18, mounts all they turn on. Its defaults are not used: a newer
xfsprogs turns on features newer kernels added, which the host's kernel
may mount, as the build does, and the guest's may not.

The guest reads the first four bytes of a checkout disk: `XFSB` mounts it as
XFS with `discard,nouuid`, because every disk made from one prepared disk
has its UUID and XFS refuses a second mount of a UUID without `nouuid`.
Anything else mounts as ext4 as before, whose mount error names a damaged
disk in the words a rescue matches. The guest kernel has `CONFIG_XFS_FS`;
reflink needs no other option.

### The git service

The git service runs the server's own git engine over the checkouts, with
the same hardening the server uses for a checkout on its disk: a root-owned
scratch repository on the data disk, the checkout's config, hooks and
attributes never consulted. So Changes, the live patch and staging behave as
for a Docker session. It is `cloudfield-internal guest git-service`, a process of
its own that PID 1 starts again whenever it ends, waiting up to 30 seconds
after a start that did not last: PID 1 reaps every child it has, which would
collect a git's exit before the engine's own wait. It logs on the serial
console: its output is the helper's own standard error, which the helper
keeps open ([Boot](#boot)). Its engine runs git in a view of the
checkouts. A guest kernel set with `vm-kernel` needs Linux 5.6 or newer
(5.14 for git to write the checkout's own objects), `CONFIG_NAMESPACES`,
`CONFIG_NET_NS`, `CONFIG_SECCOMP`, `CONFIG_SECCOMP_FILTER` and
`CONFIG_TMPFS`, as `images/kernel/config-x86_64` sets them. One that cannot
make the view fails the boot: the session ends `failed` with a reason
that names the view's own error, such as `start git: git view: start
/usr/bin/git --version in a view: exit status 125: git view: filter system
calls: invalid argument`, and runs nothing. The git service's cgroup,
`/sys/fs/cgroup/git`, sits beside the session, whose cap and pause leave it
alone, and has a `memory.max` of 256 MiB; an OOM there kills one git, and
when the service itself ends, the helper kills whatever is left in it and
clears the lock files a killed git leaves before starting the next one, and the next one records what changed meanwhile once the
server reconnects. The service's Go heap aims at 64 MiB (`GOMEMLIMIT`), a
file travels to and from it in chunks, and git runs with
`core.bigFileThreshold=16m`, `pack.windowMemory=64m` and `pack.threads=1`.
So a file over 16 MiB shows as binary in a VM session's diffs, where a
Docker session shows its text up to the patch limit: without the threshold
git reads such a file whole and a 100 MiB one passed the cap. With the
session holding all its cap leaves on a 1 GiB VM, a snapshot and commit of
40,000 changed files and a 100 MiB file, then a 64 MiB upload and read,
keep the git cgroup's anonymous memory near 60 MiB; the rest is page cache
the kernel reclaims. It serves `internal/guest/guestpb/git.proto` on vsock
port
1100, to the host only, as the API is:

| Call | What it does |
| --- | --- |
| `Setup` | Called before `Boot` on every boot and server restart, with each checkout's base, base branch and branch as the server records them then, which the helper records as the checkout's identity: a spare session's move at its claim (`Switch`). When the checkout's top directory belongs to someone other than the session user, as when a session starts again from an image with another user, it hands every file of the checkout to that user. On a checkout's first boot it sets `cloudfield.base`, `cloudfield.branch`, `cloudfield.workspace` and the origin remote, and renames `cloudfield-prepared` to the run branch, running git as the checkout's owner so the session can keep writing everything git wrote. Given a `head`, as for a session resumed on a new disk, it checks the run branch out at that commit instead and deletes `cloudfield-prepared`; the base it records stays the fork point. For the checkout of a [spare session](../docs/enhanced-sessions.md#spare-sessions) it also runs `git update-index --refresh` then: the disk's index holds the stat data of the server that made the disk, so git reads every file once to tell that none changed, and a spare does that before it waits and not in the `Switch` of its claim. Then it starts the checkout's diff watch. |
| `Watch` | Streams the checkout's diff watch, starting it if it does not run: each snapshot's `run.diff` payload, each moved HEAD, at most one file change report a second, and the held queries of its snapshots. A snapshot or HEAD counts as delivered only once the server acknowledges it; a refusal, or no `Watch` open at all, is a history gap the watch retries, as a failed publication on the server is. A refusal for size drops the refused tree, so the next change stages a new one. A snapshot that left out an untracked file over 128 MiB ([What stays after a session ends](../docs/failure-handling.md#what-stays-after-a-session-ends)) names it in `left_out`, which the server publishes as the session's claim, bounded as [`run.diff`](../docs/local-gateway.md#get-apiv1runrun_idpatch) says; the tree the server counts lacks the file. A snapshot the guest could not take goes without a tree and with its error as `not_current.error`, except that for a minute nothing goes for one that only met a check of the checkout's objects still running; the server then marks the diff not current and shows only that text, as the session's ([`GET /api/v1/run/<run_id>/patch`](../docs/local-gateway.md#get-apiv1runrun_idpatch)). The server's first acknowledgement says it answers held queries; the guest sends none to a server that does not. |
| `Flush` | Waits for a `Watch`, which the server opens again at once if it was waiting to retry one and then retries every second, then takes the last snapshot, returns once `Watch` delivered it, and stops the diff watch until the next `Watch`. When the first `Watch` to start after the call fails, or none opens within the server's 60-second bound on the call, the snapshot is a history gap the next `Watch` retries. A last snapshot, or its wait for the snapshot lock, still running when that bound ends is stopped, and the server may or may not have recorded it by then; one it had not marks the diff not current; the session's final commit still holds all its work. |
| `SnapshotNow` | Takes a snapshot of the changes the diff watch has seen and returns once `Watch` delivered it; the server acknowledges a snapshot only after it published its `run.diff`. The server calls it before it hands a message to the agent and before a branch publish it starts itself, and waits at most 2 seconds. It takes none while the watch's last snapshot is under half its minimum interval old (5 seconds), so the server, which records at most two of a VM's snapshots per 10 seconds, never refuses one. The server never wakes a VM for it, and neither waits longer for nor logs a failure, such as the `Unimplemented` a helper from before it answers. |
| `Objects` | Streams a pack of what `wants` reach and no `haves` do: the objects of a published HEAD, of the final commit, and of the evidence tree a helper older than `Counted` stages. |
| `Counted` | Runs a call that counts new content: a stage for evidence, a snapshot's objects, the live patch or a Files diff. Whatever the call counts, the guest asks about on the stream, at most 4,096 blob ids at a time, and the server answers which ones the workspace repository lacks; then the reply follows. A snapshot's pack holds of the blobs only those. |
| `Patch` | Renders the live diff, counting every blob; between a helper and a server that both have `Counted`, the live patch goes through it. |
| `Head` | Returns the commit HEAD names. |
| `RefreshObjects` | Brings the git service's checked copy of the checkout's objects, which `Objects` packs from, up to date with the object files the checkout holds now, whatever HEAD names. It is the step a read of HEAD and a snapshot make first, with the same check of every file. The server calls it before it publishes a subsession's parked commit ([Placing a subsession as a helper](#placing-a-subsession-as-a-helper)). A helper from before it answers `Unimplemented`, and the server reads `Head` instead. |
| `Observe` | Returns the commit HEAD names and whether the checkout's files and a copy of its index match it, ignored files aside, read from a synthetic index of HEAD so the checkout's own index is never written; an error if HEAD moved during the read or a repository sits at a gitlink path. The server takes the commit only when it holds it. The server calls it around each screenshot and for an answer to a question with pictures ([coordination.md](coordination.md#development-terminals-browser-and-captures)). A helper from before it answers `Unimplemented`, which leaves the checkout's state unknown. |
| `Stage` | Writes a tree of the whole checkout over a copy of the checkout's own index, as the server stages a checkout on its disk, with no size bound: for the final commit, and for evidence from a helper older than `Counted`, whose tree the server then receives with `Objects` and counts itself. A helper with `Counted` asked by a server older than it stages evidence within the evidence bound instead, counting every blob. |
| `Install` | Stores the objects of a pack the server sends in the checkout, applies ref updates in one transaction, and for a commit makes the staged index the checkout's. It runs git as the checkout's owner. Before `Setup` it takes objects alone: the objects of the `head` the first boot checks out. It keeps the pack as a pack with `index-pack --strict`, which syncs it to disk before a ref names its objects: the commit at a session's end and a subsession's branch are stored this way. For the [spare session](../docs/enhanced-sessions.md#spare-sessions) a launch claims, the server asks for no sync, and a pack of fewer than 100 objects is unpacked into loose objects with `unpack-objects --strict`, as `git fetch` unpacks one (`transfer.unpackLimit`). git does not sync a loose object, and the sync is most of what storing a small pack costs. The files, index and refs the `Switch` that follows writes are not synced by git either, and the launch's session is a person's from the claim on: until all of it is on the disk, a VM that stops without a clean shutdown (a host power loss, a killed monitor) comes up with refs that name missing or empty objects, so `HEAD` does not resolve. The kernel alone writes it within about 30 seconds; `Switch` bounds that with a sync of its own. |
| `Switch` | Moves the checkout of a [spare session](../docs/enhanced-sessions.md#spare-sessions) a launch claims from the commit the spare started at to the launch's base, whose objects `Install` brought. It refuses a checkout that is not on its branch at the commit the server names, or in which `git status --porcelain --ignored --untracked-files=all` lists anything. Then, as the checkout's owner, it checks the branch out at the new base, sets `origin/<base branch>` and `cloudfield.base` to it, and checks every file out again when a `.gitattributes` differs between the two commits. It stops the checkout's diff watch without a snapshot, deletes its snapshot store, records the new base and base branch as the checkout's identity and starts the watch again, as `Setup` does on a first boot. Once that is done, and without holding the reply, the helper syncs the checkout's filesystem (`syncfs`), so the objects, files, index and refs of the switch are on the disk shortly after the claim: about 20 ms after the reply on a bare-metal host for a switch that wrote 319 files. It logs `guest: synced the switched checkout to disk checkout=<run id> took=<duration>` on the VM's console, or a warning with the error or after 30 seconds without an end. Its reply says how long each part took, which the server logs with the claim ([Where a launch or a wake spends its time](../docs/failure-handling.md#where-a-launch-or-a-wake-spends-its-time)). |
| `RestoreTree` | Puts files back for an unwind: brings the paths that differ between two trees `Stage` retained for evidence from the first tree's state to the second's. With `plan` it only checks that it could, and answers the two trees to do it and to undo it with. It refuses, with a reason for the person and nothing written, when a path is in any other state. HEAD, the refs and the index stay as they are. A helper from before `RestoreTree` answers `Unimplemented`, which the server reports as a refusal. |
| `Tree`, `ReadFile`, `WriteFile`, `RenamePath`, `RemovePath`, `FileDiff` | The Files view on the checkout, including uploads, renames and deletes; between a helper and a server that both have `Counted`, the Files diff goes through it. A helper from before `RenamePath` and `RemovePath` answers them `Unimplemented`, which the server reports as a guest older than itself. |
| `Find`, `Search` | List every file of the checkout and search their contents, for `files.find` and `files.search`, with the server's own code and limits. `Search` reads one file at a time through a line buffer of at most 1 MiB, so it stays within the git service's memory cap. The server checks every path and line it gets and refuses a reply of over 50,000 paths, 8 MiB of paths or 1,000 lines, a path over 4,096 bytes, or a match that lies outside its line's text. A helper from before them answers `Unimplemented`, which the server reports as a guest older than itself. |
| `Sync` | Serves a live overlay's endpoint (`cfd sync --live`) at the checkout. |
| `Uncarried` | Lists what the checkout holds that a commit of it cannot carry, with the server's own code: each stash, each local branch and linked worktree at a commit its HEAD does not hold, each linked worktree with uncommitted files, a merge, rebase, cherry-pick or revert in progress, and each repository at a gitlink path of the checkout's index that holds commits its remote does not, or changes. A session's end asks it before the checkout can go; a guest that predates it answers unimplemented, and the end boots the VM again from its disks so the current helper answers ([How a session ends](../docs/failure-handling.md#how-a-session-ends)). |

The server treats every reply as data from the session. It copies a
snapshot's tree and HEAD into the session's `<run-id>.diffsnap/` store with
`git index-pack --strict`, which checks each object and that every object one
names is in the pack or the store, and refuses a pack over 128 MiB. That
limit bounds the compressed bytes, not what they expand to. So every git
command that indexes a VM's objects - this receive, a published HEAD's, and
evidence - runs single-threaded under a fixed 512 MiB allocation limit, git's
large-file threshold. A few pack bytes that claim a larger object fail that
one command instead of exhausting host memory, while a legitimate large file,
which git streams rather than allocates, still indexes. The server then
records the snapshot only when the tree is a tree within the snapshot's
128 MiB bound, HEAD is a commit, and the base lies between the fork point and
HEAD. The bounds of a snapshot, evidence, the live patch and a Files diff count
only blobs the workspace repository lacks
([What stays after a session ends](../docs/failure-handling.md#what-stays-after-a-session-ends)).
The guest counts first, asking the server through `Watch` or `Counted`, and
refuses before it sends anything; the server answers from the workspace
repository alone, with replace refs ignored. It indexes a snapshot's or
evidence's pack into a quarantine directory inside the store's `objects`
directory, counts the tree again and checks it there, and moves the pack into the store only once
both pass: a guest that skips its own refusal is refused, and nothing it
sent stays. The store then relies on the workspace repository for what was
held, and that repository's `git gc` cannot see the store, so the server
adds those blobs to the session's pin `refs/cloudfield/held/<run-id>` there
before it tells the guest they are held, and a snapshot tree the repository
already had before it relies on it. The guest also leaves out everything the
fork point reaches, its ancestors' files too, so before each receive, of a
snapshot, evidence, a commit or a published HEAD, the server makes the
fork-point commit a further parent of a commit on that pin;
a tree entry naming a commit would keep nothing through `git gc`. The fork
point is the same for the whole session, so it is added once, and the pin
gains no parent on later receives. A checkout whose HEAD reaches a shallow
fetch (`git fetch --depth`) or a filtered one (`git fetch --filter`) lacks
history or files behind it, so the guest packs with the entries of the
checkout's `.git/shallow` whose parents it lacks and with
`--missing=allow-any`, and the pack names what it leaves out. `index-pack --strict` takes it only when the workspace
repository holds the rest, as when the fetch came from it or from the
upstream it mirrors, and the server then adds each commit the pack carries
or names as a parent that the repository holds and the store does not to
the pin, so `git gc` keeps what lies behind it. Otherwise the snapshot,
commit and publish fail with git's error, such as `fatal: did not receive
expected object <id>`, and the work stays on the VM's disk; a session in a
container fails the same way to publish history the workspace repository
lacks. A blob held only under
a ref that goes, such as an expired evidence packet, is then not pruned from
under the store. It looks the blobs up and pins them under the lock an
evidence prune holds, and adds only what the pin does not keep yet. The pin
goes with the session's diff history, or when the store stops borrowing the
repository's objects or its checkout is removed. When a subsession
publishes from its session's checkout, the server pins what the subsession's
store borrows under `refs/cloudfield/held/<subsession-id>`. Removing the
subsession's diff history releases that pin. A server before held pins
recorded trees the repository already had without pinning them, and one
before fork-point pins left out what the fork point reaches, so on each start
the server adds every tree a borrowing store's refs name, and the fork-point
commit of a session in a VM, to that session's pin, in the background, one
repository at a time under the same lock; a tree already pinned is not
written again. An evidence prune that reaches a repository before that pass
pins the repository's stores itself first, and does not prune if it cannot.
A store whose checkout was removed holds its own copy beyond the fork-point
tree, which `refs/cloudfield/sessions/<run-id>` keeps, so it has no held pin.
The guest marks the first question of each count it asks over its diff watch; a count may ask about 4,194,304 ids, and the
watch as a whole about that many per snapshot it may record, so a guest that
marks every question as a new count gains nothing. The bound check stops as soon as the listing passes the bound, so a tree
whose recursive expansion is enormous cannot burn a CPU core. The store
borrows the workspace repository's objects, which hold the fork point. A moved HEAD is published by copying its new objects from that store into
the workspace repository, as for a checkout on the server's disk. While the
VM is not running, the session's patch is its last recorded snapshot, also on
a server switched back to `session-runtime docker`. The server never calls
into a VM while holding a lock another session needs: a slow or stalled reply
holds up only its own run's snapshot, commit and evidence, never every
workspace's.

The final commit is built on the server, so the member's signing key never
enters the VM. The VM stages the checkout; the server copies the tree,
checks it, and writes the commit with `git commit-tree`, authored by the
member, committed by Cloudfield, the message cleaned as `git commit -m` cleans
it, and signed. `Install` then moves the staged objects into the checkout,
adds the commit object, the only one the server sends, and makes it HEAD,
moving HEAD only from the commit it was staged on. As on the server's disk,
the commit has no bound on the checkout's size; its new objects, like a
moved HEAD's, are one pack of at most the workspace's publish bound, 512 MiB
unless the workspace repository sets another
([Push and publish bounds](../docs/teams.md#push-and-publish-bounds)), and the server
keeps 128 MiB of disk free. Each receive of a VM's objects reserves the disk it may write against
a server-wide counter, so several at once - and the second copy a published
branch makes into the workspace repository - hold to that floor together
rather than each spending the same free space.
The server records the committed tree; while the VM does not run,
evidence retains that tree. Without one, since only the VM can read the
checkout's disk, the server boots the VM with an idle main process and no
setup script to make the commit
([How a session ends](../docs/failure-handling.md#how-a-session-ends)). Pausing a VM whose
checkouts live on its own disks freezes the session cgroup with the
helper's `FreezeSession`, as Docker's pause freezes a container's, and
leaves the VM running: the git service is outside the session, so Close
pauses the session first and then commits it, as for a container, and the
Files view of a paused session reads the live checkout. Exec into a paused
session is refused. A freeze the helper answers with a failure leaves the
session running and recorded as running
([failure-handling.md](../docs/failure-handling.md#what-happens-when)). Root in the VM, which a sudo-tier session and nested
Docker have, can move a process out of the session cgroup, and with it out
of a pause, the session's process limit and the kill when the main process
exits. A subsession's branch reaches a parent in a
VM the same way: the server packs what the parent lacks and `Install` sets
`refs/remotes/children/<id>`.

A live overlay is pinned by the server as for a checkout on its disk, then
relayed to the VM, whose endpoint pins the root to the checkout again, gives
what it creates to the checkout's owner, and keeps its staging under
`/run/cloudfield-guest/data/git/mutagen`. Live sync to a sleeping session wakes
it and holds it awake while the overlay runs.

While the VM does not run, because the session sleeps or ended, its Files
view and diffs come from the last snapshot the server recorded: nothing can
have changed the checkout since. A Files write or upload to a sleeping
session wakes it first; one to an ended session, whose VM was removed,
fails. Removing the checkout
deletes its disk and first repacks the session's diff history to what its
snapshots added beyond the fork point, which it keeps borrowing from the
workspace repository under the ref `refs/cloudfield/sessions/<run-id>`. It
borrows the commits its snapshots name too, under
`refs/cloudfield/session-heads/<run-id>/`. `git gc` there prunes neither
([What stays after a session ends](../docs/failure-handling.md#what-stays-after-a-session-ends)).

### Working copies

A working copy is `copies/<name>` on the primary checkout's disk, beside
`checkout/`: a clone of the whole checkout directory, ignored files,
dependencies and `.git` included, that shares the checkout's blocks until
one side writes them ([Working copies](../docs/coordination.md#working-copies)).
The folder is the only record. The git service's `CopyAdd`, `CopyList`,
`CopyRemove` and `CopyCollect` calls work on it one at a time; a call
whose context ends while it waits for another gives up, and every walk
stops once its call ends, so a huge tree cannot take the time of the calls
behind it. The session sees `copies/` through a bind at the checkout's
target with `-copies` added (`/workspace-copies`). The service makes the
bind at the first copy; the helper makes it again at boot for a disk that
has `copies/`. A helper, whose mount namespace is private, sees the bind
read-only when it was made before the helper started, and not at all
otherwise.

`CopyAdd` refuses a disk that is not XFS (`statfs`) before it writes
anything. It walks the checkout in Go beneath an `os.Root`, so a symlink
the session plants never leads the walk off the checkout, into
`copying/<name>`, which the session cannot see: directories, symlinks and
hard links are made again, each regular file is cloned with `FICLONE`, and
owners, modes and times follow. A socket, device or pipe is left out. An
`EOPNOTSUPP` or `EXDEV` from `FICLONE`, an XFS without reflink, refuses the
call too, with the copy removed, as does a call that ended before the
copy moves into `copies/`. There `git switch -c` runs in it as the
checkout's owner, as every git the
service runs in a checkout does: hooks and fsmonitor off, no system or
global config. `cp -a --reflink=always`, which makes the same clones, took
1.8 to 3.1 seconds and 32 MiB of metadata for a 60,000-file tree, and 1.7
seconds and 25 MiB for a checkout with an 822 MB `node_modules` on the
guest kernel.

A copy's own bytes are the extents `FS_IOC_FIEMAP` does not flag shared,
once per file however many names it has, after writing each file back
(`FIEMAP_FLAG_SYNC`): until then a write over a shared block still maps
the shared block. The disk limit needs no part
for copies: the checkout disk's blocks already count only what they
changed.

`CopyRemove` first renames the copy to `copies/.removing/<random>-<name>`:
the folder is root's with mode 0711, so the session can neither list it
nor guess the name, and git, which runs as the copy's owner, still reaches
it. A file written by the copy's old path after that fails, rather than
being deleted with the copy. A refused removal renames the copy back, and
every call first renames back what a removal a restart cut short left
there, and deletes what `copying/` holds. A removal deletes the copy only
after moving it into `copying/`.

`CopyRemove` and `CopyCollect` give the checkout every commit of a copy
that neither the checkout's branches and `refs/cloudfield/copies/` reach
nor the copy's own remote-tracking refs of `origin`, a fetch in a copy
bringing every tag of origin: each local branch, a detached HEAD (found
with `symbolic-ref`, so an unborn branch is no commit and no error), each
stash entry and every other ref at a commit, a tag at the commit it
names, leaving out what the checkout holds under the same name and
object. One `rev-list` in each repository finds them, and the cap of 1024
applies to what is left. One fetch, never forced, puts each where it goes
first: a local branch onto the checkout's branch of that name, which git
creates or fast-forwards and refuses where it would move a diverged or
checked-out branch, and every other commit at
`refs/cloudfield/copies/<copy>/<what>` (`HEAD`, `stash/<n>`, or the ref's
name below `refs/`). Each it did not place is fetched alone, to that name
with `-2`, `-3` and so on added where git rejects the update as no
fast-forward: a commit kept there is never written over. The checkout's
filesystem is then synced (`syncfs`). Only a keep that took everything
lets `CopyRemove` delete the copy; `discard` lets it skip the keep only
for a copy with no `.git` folder. The server calls `CopyCollect` before a
session's final commit, on its own one-minute budget: it commits each
copy's files no commit holds with the final commit's message and author,
then keeps and syncs.

A keep carries the copy's own repository only. So each removal without
`discard`, each collect and each `Uncarried` also runs, on the copy, the
checks the git engine's `ListUncarried` runs on the checkout for linked
worktrees and nested repositories (`nestedWork`): a linked worktree at a
commit no branch, tag or remote-tracking ref of the copy holds, one
inside the copy with uncommitted files, read through its own git folder
as the copy may have moved to `.removing/`, and a repository at a
gitlink path of the copy's index with changes, a stash, or commits
neither its remote-tracking refs nor the checkout's recorded commit
hold. Such work refuses the removal and fails the collect for that copy.
`Uncarried` names, with the kind `working copy`, every copy that has such
work, files or commits, or cannot be read, so the end keeps the
checkout disk, and the git engine lists the refs under
`refs/cloudfield/copies/` as local branches, which the end saves as it
saves any other.

## Helpers

A helper is a session that works for the VM's session and runs beside it in
the same VM. The VM stays the wall around both: what follows keeps two
helpers of one session, and the session itself, from tripping over each
other. It does not keep a hostile process of one out of another's, so only
helpers of the VM's own session run this way.

The switch is `vm.Config.Helpers`, which is off unless a caller sets it. A
session's VM booted with it gets `cloudfield.helpers=1`; a VM of another
kind, such as a bare VM, has no session for a helper to run beside and
never gets it. A VM that got it reports the capability
`helpers` in `Info` (`guest.Info.Helpers`), and with it `helper-keepers`
(`guest.Info.HelperKeepers`) when it gives a helper root directories and
answers [`ConnectHelper`](#sessions-and-processes): a caller places an
agent keeper in a helper only on such a guest. It reports `helper-shown`
(`guest.Info.HelperShown`) when it reads the `shown` list of `StartHelper`;
a guest without it starts the helper and shows it nothing, so a caller
sends that list only to a guest that reports it. Any other guest refuses every
call below with `FAILED_PRECONDITION` and its git service refuses `Cut`
and `Park`; `vm.Runtime.HelperClient` returns `vm.ErrNoHelpers` for it, and
for a VM on another machine. A VM booted before the switch was set keeps
refusing until its next cold boot.

`Info` also lists, in `helper_lacks` (`guest.Info.HelperLacks`), what a
helper does not get from this guest. A helper that needs one of them gets
a VM of its own:

| `helper_lacks` | What is missing |
| --- | --- |
| `docker` | The nested Docker socket is hidden from a helper. With nested Docker in the VM, Docker's own forwarding rules may also drop a helper's traffic. |
| `live-diff` | The git engine does not watch a helper's tree. The server gets a helper's work as its parked branch; before that it reads the tree by running git as a process of the helper. |

### One helper

`StartHelper` names the helper by run, the VM's generation and an
incarnation, and lists its trees, sockets and files. PID 1 writes a record
of it to `helpers/<run>.json` on the data disk, which the session cannot
read, then makes:

| Part | What the helper gets |
| --- | --- |
| Tree | Per tree, a directory on the disk of the checkout it is cut from, beside that checkout: `tree`, the worktree; `git`, the repository the worktree is linked to; `objects`, a copy of the checkout's objects. PID 1 binds it at `/run/cloudfield-helpers/<key>`. |
| Cgroup | `/sys/fs/cgroup/session/helpers/<n>` with the `procs` and `agent` leaves a session has, inside the session's cgroup: the session's memory limit and pause cover it, and all helpers together hold as many processes as the session's own limit allows its work ([limits](#limits-stats-and-the-clock)). A helper's agent has no reserve of its own within that. |
| Namespaces | A holder process, the helper binary as `helper-holder`, in new PID, network and IPC namespaces. Killing it ends every process of the helper, also one that left its session or its cgroup. |
| Network | A veth pair, `helper<n>` in the VM and `eth0` in the helper, on `198.18.<n>.0/30`. The VM forwards for it and, in the nftables table `cloudfield_helpers`, drops what one helper sends another and sends the rest out under [the helper's address](#a-helpers-address), or under the VM's own for a helper without one. |
| `/tmp`, `/dev/shm` | A directory on the data disk and a tmpfs. Every process of the helper shares them; no other helper does. |
| Private directories | Per directory `StartHelper` lists in `private`, which must exist in the VM and may not be, hold or lie in `/tmp`, `/dev/shm` or a root directory of the helper, an empty one on the data disk, the helper's user's. PID 1 compares where each directory leads once the VM's links are followed, so `/var/run/cloudfield-acp` is `/run/cloudfield-acp`, and checks a layered directory the same way. It checks at the first start, before it records the helper, and again at every placement, also a repeated start and one after a boot, before it changes anything. A caller lists there what an agent or a build must write outside the tree, such as its state and cache directories. |
| Root directories | Each of up to 4 directories in `root_private` lies directly beneath `/run`, apart from every private, layered and socket directory of the helper and from `/run/cloudfield`. The helper gets its own directory on the data disk at `helpers/<run>.root/<n>`. Each placement gives it to root with mode `0700`. An agent keeper runs as root and listens there. The helper's user can neither enter the directory nor replace the mount point. Each placement refuses a link or anything else the VM has there that is no directory. A boot keeps the helper's own directory and `RemoveHelper` removes it. |
| Seeds | Per file `StartHelper` lists in `seed`, which must lie in a private directory, a copy of the VM's file at that path in the helper's own directory, with the file's owner and mode. PID 1 copies a file the helper's directory lacks and never replaces one, so a repeat and a boot keep the helper's. It writes the whole file beside the helper's directory first, syncs it and links it to its name, so a guest that stops leaves no part of a file under the name. A source that is missing or no regular file is passed over. |
| Layered directories | Per directory `StartHelper` lists in `overlay`, at most 4 and none inside another, a private directory, the guest's own, `/tmp` or `/dev/shm`, an overlay of it with an upper layer at `helpers/<run>.overlay/<n>` on the data disk, mounted at `/run/cloudfield-guest/helpers/<run>/overlay/<n>` with `metacopy=off,redirect_dir=off`, so the upper layer holds all of every file it holds anything of, under the name the helper sees. A caller lists the home there: the helper reads the session's files and its writes stay in its layer. |
| Files written through | Per file `StartHelper` lists in `through`, at most 32, each beneath a layered directory and outside every private one: the VM's own file at that path, which the helper writes as the session does. A caller lists an agent's login files there, by name, and nothing else; the list is in the helper's record. PID 1 opens each file from its layered directory without following a link in any component, refuses a start that names a directory, a link, a path that leaves the directory or a file the VM lacks, before it records the helper, and binds the file it opened at `/run/cloudfield-guest/helpers/<run>/through/<n>`, so the helper gets the file that was checked. A file the VM has mounted in place is that mount. The helper cannot rename another file over one: the rename fails with `EBUSY`, as it does in the session for a login mounted in place, and a rewrite of the file reaches every reader. A new file beside it, and everything else the helper writes in the home, such as its agent's conversations, stays in its layer. |
| Conversation directories | Per directory `StartHelper` lists in `conversations`, at most 16, each beneath a layered directory, none inside another, in or over a private one, or holding a file written through. Nothing is mounted for one: the helper writes it in its layer, and [`CopyHelperHome`](#a-helpers-conversations) copies its files into the VM's own directory. |
| Shown directories | Per entry of `shown`, at most 8, a directory of the helper's layer, `dir`, that the helper also finds at `at`: what it writes at `at` is in its layer at `dir`. `dir` lies beneath a layered directory, outside every private one and inside no other shown directory; `at` lies directly beneath a private directory, so the helper has no directory above it to put a link in, and neither holds nor lies in another entry's `at`. A caller lists there the directories of the home that an agent looks for inside its own state directory, as oh-my-pi does for its plugins, session files and blobs (`ompShared`); those among them that are conversation directories the copy takes. Before it records the helper PID 1 refuses a `dir` the VM has as anything but a directory reached by no link. At every placement it opens `dir` in the layer and `at` in the helper's private directory one name at a time, following no link, makes a part that is missing there, in the layer or the private directory and never in the VM's own, with that directory's owner and mode `0700`, and refuses the placement for a link or anything else that is no directory. It binds the `dir` it opened at `/run/cloudfield-guest/helpers/<run>/shown/<n>`. A boot places it again the same way. A repeated start of a helper that is placed changes nothing and checks nothing again; one that goes on with a placement that stopped checks `at` again and keeps a `dir` that is bound already. `RemoveHelper` unmounts it. |
| Loopback ports | Per entry of `loopbacks`, at most 8, a listener on `127.0.0.1:<port>` in the helper's network namespace. PID 1 relays each connection to the socket of this helper the entry names, which must be one of `sockets`, and so to that socket's vsock port. The listeners close with the helper and are made again for a new holder. |
| Sockets and files | Per directory that holds a forwarded socket of the VM, a session directory or a socket or file of the helper, a directory of the helper's own. PID 1 listens there on each of the helper's sockets and relays it to the socket's own vsock port, from `guest.HelperPortBase` up, as it does a [forwarded socket](#forwarded-sockets). It writes the helper's files there at each placement, and [`SetHelperFiles`](#a-helpers-session-directory) replaces those of the session directory later. |

`Spawn` with `Process.helper` set starts a process of the helper. PID 1
forks the helper binary as `helper-enter` into the helper's cgroup and a
new mount namespace. It joins the holder's network, IPC and PID
namespaces and forks `helper-exec`, which only a child can be in the PID
namespace, passes signals on and exits as that child does. `helper-exec`
mounts the helper's view, denies vsock, becomes the process's user and
executes the program, which it looks up in the view. On a terminal the
program gets a foreground process group of its own.

`Spawn` with `Process.own_group` as well, which the server sets for a
command it runs in a helper and waits for (`Runtime.Exec` with a helper's
ID) and the guest refuses without `Process.helper`, starts the process in
a cgroup of its own, `helpers/<n>/exec-<seq>`, beside `procs` and `agent`.
Everything that acts on the helper's cgroup covers it: the freeze, the
session's limits and pause, the counters and the kill at removal. The
directory and its files are root's, so the helper's user moves nothing
into it. A command that ended leaves its cgroup while a process is still
in it, such as a git that detached, and PID 1 removes it once it is
empty, at a later command's end or with the helper.

`StopHelperProcess` names the helper by its `HelperRef` and a process by
the ID its `Spawn` gave. The server calls it when the caller of such a
command stopped waiting, before that call returns:

- PID 1 first asks: it sends `SIGTERM` to each process the command's
  cgroup lists, and waits up to 2 seconds for the cgroup to report
  `populated 0`. A git among them removes the lock files it holds, such as
  the index's, so the next commit in the tree is not refused. PID 1 reads
  the list through the directory it opened when it made the cgroup, opens
  each PID as a pidfd, reads the list again and signals through the pidfd
  only a PID that the second read lists: a process that took the PID of
  one that ended is in another cgroup and gets nothing. A process that
  moves itself to `procs` after that read still gets the signal.
- A command that ended on the question, with its cgroup at `populated 0`
  and its first process's exit collected, is not killed.
- Otherwise PID 1 writes `cgroup.kill` of that cgroup and waits up to 5
  seconds more for the same two. Both steps reach the shell, what the
  shell started and what left the shell's session. The server gives the
  whole call 10 seconds.
- A frozen command is asked and not killed. Its cgroup reports `frozen
  1` when its helper is frozen or quiesced or its session is paused. A
  process there that does not handle `SIGTERM` ends at once. One that
  handles it, as git and the `helper-enter` of the command do, acts on it
  only once thawed, and a killed git would leave its lock. So when the 2
  seconds pass with `frozen 1`, PID 1 kills nothing, thaws nothing and
  answers `DEADLINE_EXCEEDED`: the stop of a frozen command is never
  confirmed. Once thawed, git removes its lock and ends. A process that
  ignores `SIGTERM` runs on after the thaw until its helper is removed.
- Processes that did not end 5 seconds after the kill are
  `DEADLINE_EXCEEDED` too. For either the server adds `the command's
  processes were not confirmed stopped` and the guest's words to the
  error its caller gets. A repeat asks, kills and waits again.
- An ID the guest holds no record of gets an exited one, so a `Spawn`
  with it that arrives later is refused as a used ID and starts nothing.
  The record is kept as any exited one. A `Spawn` with `own_group` whose
  caller is gone once the helper admitted it is refused as well.
- A record without a cgroup of its own, as the session's processes, the
  helper's main process, its keepers, its holder and its connections
  have, or one of another helper, is refused with `FAILED_PRECONDITION`,
  and so is a ref of another generation or incarnation. A run the guest
  does not hold is `NOT_FOUND`. Nothing is signalled.
- The wait holds the helper as a `Spawn` does: a freeze, quiesce, thaw
  or removal of that helper waits for it, and no other helper does.

A command that is cut short did not finish: the server's commit of a
helper's tree that needs longer than its limit starts from the beginning
at the next try.

One process is out of the stop's reach: one that moved itself to `agent`,
whose `cgroup.procs` every process of the helper may write so that an agent
can enter it, and with it every process it starts from there. They end when the helper is removed. A guest from before the call
answers `UNIMPLEMENTED`; the server then sends `SIGKILL` to the process
it started, which ends the command's shell, and on such a guest a process
under that shell finishes the step it is in.

At placement PID 1 makes missing mount points on the VM's `/run` tmpfs.
It makes the directories for sockets and files and their missing parents
as root with mode `0755`. A keeper root such as `/run/cloudfield-acp` gets
mode `0700`, as the session's keeper requires. Existing directories keep
their owner and mode. PID 1 also creates and tracks `/run/cloudfield-helpers`
and `/run/cloudfield-guest/helpers` when missing and removes them after the
last helper if empty. PID 1 follows no links and crosses no mounts to
create a directory. A missing mount point elsewhere in the VM fails the
placement with its path.

A process makes targets inside the helper's mounts only after it makes
the VM read-only in its view. If the session removed a mount point in
the meantime, the process fails to start. For example, `Spawn` of
`/bin/true` reports `start /bin/true: read-only file system` (exit 126).
To recreate the mount point, remove the helper and start it anew or boot
the VM again, since a repeated `StartHelper` skips placement for a helper
already in place.

The view is the VM's filesystem, all of it read-only to the helper, with
these over it, writable unless noted, each mounted after the one it lies
in:

- each layered directory, and over it every mount the VM has beneath it
  that nothing below covers: an overlay shows its directory's own files,
  not what is mounted in it. A directory mounted there is bound read-only.
  A file mounted there, which the session's agent rewrites in place, is
  the helper's own copy, to write: PID 1 copies the VM's file once, with
  its owner and mode, to `helpers/<run>.files/` on the data disk, as it
  copies a seed. A boot keeps the copy and `RemoveHelper` removes it. The
  session's file and another helper's copy do not change with it. A file
  mounted inside a conversation directory is bound read-only instead: the
  copy at a quiesce reads the helper's layer and would pass over a copy of
  the helper's own;
- each file it writes through, from where PID 1 bound it, in place of such
  a copy;
- each tree over the target of the checkout it is cut from, and every
  checkout the helper has no tree of read-only;
- its own `/tmp` and `/dev/shm`, its private directories and its root
  directories;
- each shown directory, from where PID 1 bound it, over its place in the
  private directory, after that directory;
- its own directory, read-only, over `/run/cloudfield` and
  every directory of a forwarded socket, so it reaches its own sockets
  under the session's paths and none of the session's;
- its cgroup over `/sys/fs/cgroup/session`, so an agent keeper, which names
  the session's cgroup by path, moves within the helper's;
- its own `/proc`;
- empty directories over the guest's own `/run/cloudfield-guest` and over
  `/run/cloudfield-helpers`, where only its trees' `git` and `objects`
  show, the second read-only; the Docker socket hidden.

A process is refused until the git service cut every tree of the helper,
and while the helper is frozen or quiesced.

### A helper's address

The egress proxy finds the run of a request by its source address
([environments.md](../docs/environments.md#sessions-in-virtual-machines)).
So that it tells a helper's requests from its session's, a helper beside a
session with egress control sends under an address of its own:

- The server takes the address from `10.201.0.0/16` (`vm.Runtime.HelperAddress`),
  a second range fixed in the code beside the VMs' `10.200.0.0/16`: the
  next one after the address given last that no VM's record holds, so
  while the server runs an address a helper left is given again only once
  the range came round. A server that starts goes on after the highest
  address still recorded, or from the first of the range when none is. The VM's
  record keeps it under `helper_addr`. While the record of any VM on the
  server cannot be read, no helper gets an address and its start fails
  with `read the helper addresses of VM <key>`: that record's addresses
  would count as free. With `-shared-helpers` on, keep
  that range free on the server as you keep the first.
- The host holds no address of the range. Per helper it routes the one
  address to the VM's tap (`ip route replace <address>/32 via <the VM's
  address> dev cfdvme<n>`), at the helper's start and again after each
  boot and wake of the VM, whose tap is then a new one. A server that
  places no helper has no such route.
- `StartHelper` names the address (`address`). PID 1 keeps it in the
  helper's record and writes the table `cloudfield_helpers` whole, in one
  transaction, before it makes the helper's link: one rule per helper, by
  the device `helper<n>` its packets enter the VM by, rewrites their
  source to the helper's address, whatever source they came with. A
  helper without an address gets a masquerade rule instead. If the table
  cannot be written the link is not made and the start fails, and a
  packet from a device no rule names leaves under no address of the VM,
  so the host drops it. A repeated `StartHelper` that names another
  address, or none, for a helper that has one is refused with
  `INVALID_ARGUMENT`, as is an address another helper of the VM holds or
  one that is not IPv4.
- The proxy's lookup (`EgressCreationKey`) answers the helper's run for
  its address and the session's for the VM's own. The refusal note, the
  20 hosts a run's timeline takes notes for, the host list, and the
  check of open connections every 10 seconds are then the subsession's.
  The proxy's code is the same for both.
- `ForgetHelper`, which follows the guest's removal of the helper and
  comes before the write that closes its slot, takes the address out of
  the record and removes the route. An end that stops at that write is
  made again and finds nothing left to forget. A forget that fails, as when
  the record cannot be written, holds the slot open: the end reports
  `forget the helper` and is made again. A connection is
  counted as the run it began as until it ends, and the removal ended the
  helper's processes before.

What the host checks, and what the guest decides:

- The host's firewall drops a packet from a tap whose source address the
  host does not route to that tap (`fib saddr . iif oif missing drop`),
  and accepts from a tap with egress control only the proxy's address and
  port. So a helper's address reaches the proxy from its own VM alone,
  and no VM sends under the address of another VM's helper.
- Which run inside the VM sent a packet is decided by PID 1's rules in
  the guest. The agent's user, in a helper or in the session, cannot send
  under an address its network namespace does not hold. A process that is
  root in the VM can change the rules: the VM is the wall, as for the
  rest of a helper, and a helper is placed only beside a session whose
  processes cannot become root.

An older guest ignores `address` and masquerades, so its helpers' requests
count as the session's, and the host routes an address nothing sends
under. That covers a VM booted before the server's update, also once it
wakes from a save, until its next cold boot. A helper started before the
update keeps the VM's address for its life, across a cold boot too. A
server rolled back to a release older than the field names no address,
so a guest that holds one for a helper refuses a repeated `StartHelper`
for it, and such a server routes no address after the VM's next boot or
wake: end the helpers before a rollback.

### Trees

A tree is a linked worktree. Its repository is the helper's own, so the
helper writes no git state of the checkout. `Cut`, in the git service:

1. gives the checkout the tree's branch at the tree's commit, and refuses
   when the checkout has that branch at another commit. The branch keeps
   the commit from a prune and the name from another use;
2. hard-links every object file of the checkout into the tree's `objects`,
   loose objects first and packs last, again while a pack vanished
   meanwhile. The directory is root's, and read-only in the helper. Object
   files never change once named, so a repack or prune in the checkout
   leaves the copy whole;
3. makes the bare repository `git`, whose `objects/info/alternates` names
   that copy, copies the checkout's `origin` URL, and adds the worktree on
   the branch at the commit.

`Cut` leaves the marker `helpers/<run>.cut.<key>`; a repeat finds it and
does nothing, and one without it starts the tree from nothing.

Until a tree is parked the server reaches it by `Spawn` with
`Process.helper`: git run there reads and writes the tree as the helper
does. A caller that needs the branch in the checkout while the helper goes
on quiesces it, parks, and thaws it; the branch stays where the park put
it.

`Park` works on a quiesced helper. It refuses a tree with uncommitted
files or with commits its branch does not hold, unless `discard` is set.
Then, as the checkout's owner, it reads where the checkout has the branch
and fetches the branch's objects from the tree's repository. It reads a
checkout's ref by its exact full name (`git for-each-ref`), so a branch
whose name ends with that name is not taken for it:

- Where the git service left it at the cut or the last park, `Park` moves
  it with `git update-ref <ref> <new> <old>`, which git refuses once the
  checkout put the branch elsewhere meanwhile. `ParkReply.head` is the
  commit.
- Anywhere else, or gone, the copy is the session's: `Park` leaves it as
  it is and puts the tree's commit under
  `refs/cloudfield/helpers/<run>/<incarnation>/<branch>`, a ref of this
  helper's life: nothing else writes it, a later life of the run gets
  another, and a carry of the checkout takes it with the other refs.
  `ParkReply.kept` names that ref. The write is
  `git update-ref --no-deref`: a symbolic ref of that name is replaced
  and what it pointed at stays. After the fetch, a kept ref that already
  is a plain ref at the commit is left as it is, with no write.

Either way it leaves the marker `helpers/<run>.parked.<key>` with the
helper's incarnation, the quiesce it parked in, the commit, the kept
ref and whether the caller set `discard`. Older markers without that
field count as parks without `discard`.

A park whose checkout does not take the objects or the ref, as on a
full disk or with the branch locked, fails and changes nothing of the
tree. With `discard`, the commit goes under the
kept ref too when the branch could not be moved, and when git cannot read
where the checkout has the branch; only when the checkout takes neither
the objects nor that ref does the park end with no commit in the marker
and `ParkReply.dropped` set, so `RemoveHelper` can free the tree.

A park writes no new marker and stays repeatable when its call ended before it
did, whatever git said by then and also for a tree that was never cut, when the tree's own repository or a record
of the guest cannot be read, and, without `discard`, when the checkout
took nothing. Git whose call ended gets `SIGTERM`, on which it removes the
lock files it holds, and is killed five seconds later. A guest that stops
inside a ref write, or git killed there, can leave git's lock
(`<ref>.lock`) in the checkout, and nothing of the guest removes it. Until
the session does, a write of that ref is refused: with the lock on the
checkout's branch a park fails, or with `discard` keeps the commit under
the kept ref; with it on the kept ref a park fails, or with `discard` ends
as dropped, unless that ref already is at the commit.

Before it moves the checkout's branch the git service writes the commit it
moves the branch to in `helpers/<run>.landing.<key>`. A park after one
that stopped between the move and its records finds the branch at that
commit and goes on from there, also when the helper worked on in between.

### Fencing and removal

The guest holds one incarnation of a run. A repeated `StartHelper` for it
goes on from what stands. One for another incarnation of a run it holds,
or for an incarnation it removed, is refused, and so is every call whose
generation or incarnation is not the recorded one: a late call for a
helper that was replaced cannot touch its replacement. `Spawn`,
`StopHelperProcess`, `Cut` and `Park` name the helper by the same
`HelperRef` and are refused the same way; a call that waited for a removal to end is refused once it ended.

`FreezeHelper` freezes or thaws the helper's cgroup alone; a freeze of a
frozen helper does nothing. `QuiesceHelper` freezes the helper first,
while no new process of it can start, and only then records that it takes
no more processes and counts the quiesce: `Park`, which reads the record,
is refused until the trees hold still. A repeat for a helper that is
quiesced and frozen does nothing.

A helper is recorded quiesced only while it is frozen by a freeze that
was confirmed, or has no process: not placed, or placed by a boot. PID 1
holds it frozen only after a confirmed freeze, and no longer from the
moment a thaw is tried, whatever the thaw returns. Memory and record
change together, the record first:

- A freeze that fails leaves the record and the count as they were.
- A quiesce whose record cannot be written returns the error and leaves
  the helper frozen and active: it takes no process, nothing parks or
  removes it, and a repeat writes the record without a second freeze.
- A thaw of a quiesced helper removes its park markers and records it
  active before the cgroup thaws. If either fails the thaw returns the
  error and the helper stays frozen and quiesced. A thaw that fails
  after the record leaves the helper active, and its next quiesce
  freezes it again as a new one.
- After a boot a quiesced helper has no process: PID 1 places it and
  freezes it. If that freeze fails the helper stays quiesced and takes
  no process, and the next `QuiesceHelper` freezes it.

### A helper's session directory

A helper reads its own session directory at `/run/cloudfield`. This
read-only directory in the VM holds a copy of the run's session
directory on the host and the helper's
socket. `StartHelper` gives the copy its first files. `SetHelperFiles`
carries the whole set again, each file by its path under `/run/cloudfield`:

- PID 1 writes the helper's record first, so a boot places the helper
  with the new set, then writes each file beside its name and renames it
  over it, and removes each regular file of the directory that the set
  lacks. A process that has the directory open reads a file whole, old or
  new. Sockets stay, and so do the helper's files in other directories.
- A set that names a path that is not directly in the directory, or one
  of the helper's sockets, is refused, and so is one that takes the
  helper's files over the size a start allows. Nothing is written then.
- A frozen or quiesced helper takes a set. One that is being removed
  refuses it, and the call is fenced by generation and incarnation as
  every helper call is.
- The call changes nothing but that directory: a repeat with the same set
  leaves it as it is, so a caller whose call failed part way sends the
  set again.

The record counts the helper's quiesces, and a park marker names the one
its park read from the record. PID 1 and the git service are two
processes, so a park may end after its caller gave up and the helper ran
on: its marker then names an earlier quiesce, `RemoveHelper` does not
take it, and the next `Park` parks again. A marker is one life's: `Park`
and `RemoveHelper` take none of another incarnation, and `StartHelper` for
a new life removes the files the git service left of the run's trees
(`.parked.`, `.cut.`, `.branch.`, `.landing.`) and those of an earlier
life's copies (`.copied`, `.copying`).

`RemoveHelper` needs a quiesced helper and, for every tree, a park marker
of its incarnation and the quiesce it is in. For a helper with conversation
directories it also needs a copy made in that quiesce
([a helper's conversations](#a-helpers-conversations)).
It records `removing`, kills the helper's cgroup and holder, waits for the
cgroup to empty, closes the sockets and loopback listeners, removes the
link, mounts, trees, layers and directories, and lists the incarnation in
`helpers/retired.json`. A failure keeps the record; a repeat, or the next boot, ends the same
removal. Nothing removes a helper without that call, and no call removes
more than one.

PID 1 keeps in memory the path, device and inode of each directory it
made for mounts on `/run` and which helpers use it. A pause or a restore
from memory keeps this list. A cold boot starts with a new tmpfs and
builds the list again as it places helpers. After the processes and
mounts are gone, `RemoveHelper` releases these directories, children first.
It removes a directory only for the last helper using it, only if it is
still the same directory and only if it is empty. A file the session
added keeps its directory in place.

On the host the VM's monitor finds a vsock port's socket in the VM's own
directory, and its unit sees little else. `vm.Runtime.LinkHelperSockets`
has the server listen there for each of a helper's ports and pass every
connection on to the host socket the caller names, until
`UnlinkHelperSockets`, the VM's next boot or its removal.

After a boot PID 1 places every recorded helper again, with new
namespaces and no processes. The caller links the sockets again and
repeats `StartHelper`.

The session's end still ends its helpers: its main process's exit kills
the session cgroup, which holds theirs.

`HelperStats` returns, per placed helper, its cgroup's CPU time, memory
without inactive file pages and process count, and the disk its trees
take, measured once a minute.

The order of calls for one helper:

```
LinkHelperSockets, StartHelper, Cut per tree, Spawn ...
QuiesceHelper, Park per tree, CopyHelperHome, RemoveHelper, UnlinkHelperSockets
```

### A helper's conversations

A helper's processes write no directory of the home. Its agent's
conversations are files in the helper's layer until `CopyHelperHome`, which
PID 1 runs for a quiesced helper, copies them into the VM's own directories.
An agent that writes them inside its own state directory, as oh-my-pi
does, writes them in the layer too, through a shown directory. No oh-my-pi
subsession runs beside its session yet: `placeHelper` gives an agent that
signs in through the auth broker a VM of its own.

- It reads only the directories the helper's record lists as
  `conversations`, in the upper directory of the helper's layer,
  `helpers/<run>.overlay/<n>/upper` on the data disk, and writes only the
  same paths beneath the layered directory in the VM.
- It opens every directory and file on both sides one name at a time,
  beneath the one before, and follows no link. A link, or anything else
  that is no regular file or directory, is refused and listed with its
  reason; a file the layer removed is passed over.
- It takes a file or a directory of the layer only when the owner of the
  layered directory owns it, and refuses any other as not the helper's:
  a link a helper made in its layer to a file of another owner is not
  copied into the home.
- It makes a directory the VM lacks, opens it without following a link
  and gives it, through that descriptor, the owner of the layered
  directory and the mode it had in the layer. Each copied file gets that
  owner and the mode it had in the layer.
- A file goes where the VM has none: PID 1 writes it beside its place
  under `.<name>.helper-<run>-<random>`, made with `O_EXCL`, and links it
  there, which fails if the VM got an entry there meanwhile: PID 1 then
  looks at the place again without following a link, keeps a regular
  file, refuses anything else, and fails, for a repeat, when the place is
  free again. Where the
  helper's marker, `helpers/<run>.copied`, lists the path from an earlier
  copy of this helper and the place still holds that copy, the new file
  replaces it by rename. A regular file the VM holds from anyone else,
  such as an index the session also writes, stays as the VM has it and is
  listed as kept. A place that holds a directory, a link or anything else
  that is no regular file is refused.
- The marker keeps, per file the helper put in the VM, the size, the
  modification and change times of the layer's file it was copied from,
  and the size and SHA-256 of what it held. A repeat with the layer's file
  unchanged writes nothing, and a copy after the helper ran on brings its
  own files up to date. The place still holds the helper's copy when it is
  a regular file with that content: the home's file service numbers its
  files anew after a boot and a file can be given another's times, so
  neither tells the two apart. A place that holds something else is kept,
  and the marker forgets it. PID 1 compares again once its own file is
  written beside the place, right before the rename; between that
  comparison and the rename the session can still put a file there, which
  the rename then replaces.
- Before anything of a file reaches the VM's directory, PID 1 appends the
  file's path, the name beside it and the size and SHA-256 of what it is
  about to be to `helpers/<run>.copying`, on a line of its own, and syncs
  that. It appends and syncs a second line for the file, published, once
  the link to the place succeeded and before the name beside it is
  removed, or right before a rename over the helper's earlier copy. The
  place is the helper's from the link on, in the marker too, whatever the
  removal of the name beside it returns.
- Every copy first settles each file an earlier one left in that record.
  It removes the name beside the place, and takes the place as the
  helper's in two cases only: the name beside it was still there and was
  the same file as the place, by device and inode read together; or the
  file has its published line and the place holds exactly the recorded
  content. A file with neither never reached its place as far as the
  record says, and what the place holds is kept: content alone does not
  tell, since the session can write the same bytes, such as an empty
  file. Equal content at a place after a published line may be a file the
  session put there since, and a later copy that replaces it loses no
  bytes of it. A line the guest stopped in is passed over: nothing of its
  step was done yet.
- A copy that ended writes the marker and removes the record; a copy
  that failed keeps the record for the next one. So after a guest that
  stopped, a repeat leaves every file either the helper's and listed, or
  untouched, and nothing beside a place. The copy removes and replaces
  no file but these: the name beside a place has a part no process of
  the VM knows before the file exists.
- It reads at most 4,096 entries of the layer, a batch at a time, and
  paths of at most 900 KiB together, so that its reply fits the client's
  limit of 1 MiB; past either the copy fails before it stands for the
  quiesce. A name that is not UTF-8 is refused and listed quoted. A copy of
  a file stops when the call ends, and leaves nothing of that file.

A copy is refused for a helper that is not quiesced, and for one a boot
placed again and could not freeze, until `QuiesceHelper` froze it.

The reply lists what the VM holds from the helper, what was kept and what
was refused. A copy that refused something, or failed, does not stand for
the helper's quiesce, and `RemoveHelper` refuses, unless the call set
`discard`: then what was refused or failed is left behind, the reply says
`dropped`, and the helper can be removed. A thaw of a quiesced helper makes
its next quiesce need a copy again.

### Placing a subsession as a helper

The server places a subsession as a helper only when it is started with
`-shared-helpers`, which is off by default and sets `vm.Config.Helpers`.
`-helpers-per-vm` (default 4, from 1 to 64) is how many helpers one VM
holds. Both are read once, at start.

The switch gates new places only. A VM that booted with helpers boots with
them from then on (`helpers` in its record), and a server started without
the switch still reaches the guest to end a helper placed before.

`placeHelper` (`internal/scheduler/helper_place.go`) decides. It returns the
reason a subsession takes a VM of its own, or nothing when it runs beside
its parent. A subsession takes a VM of its own when:

- the switch is off, or the parent's VM is on another machine;
- the parent was handed off and still runs on the previous owner's home;
- its owner or chosen login is not the parent's;
- its agent is not the parent's, or either of the two is not Enhanced;
- its permission is not the parent's;
- the parent runs as a carried session;
- the parent's VM is a team's and its record cannot keep the
  subsession's secret variables (`HelperValues`): one of the workspace's
  secrets has another value than the VM runs with, or the VM keeps no
  value under its name. The reason names the variable and never a value;
- the parent has extra repositories: a helper gets one tree;
- the agent signs in through the auth broker, or `helperStateOf` finds its
  state does not fit a shared VM;
- the guest does not answer, lacks `helpers` or `helper-keepers`, lacks
  `helper-shown` where `helperStateOf` lists shown directories, or lists
  in `helper_lacks` something the subsession needs (`docker` under a
  parent with nested Docker);
- the parent's processes can become root in its VM, which is every
  permission but Isolated. The mounts and namespaces between a helper and
  its session do not hold against root;
- the VM holds as many helpers as `-helpers-per-vm`, or as the parent may
  have live;
- the parent is switching login or mode, or is ending, or its last place
  is held by another launch (`holdHelperPlace`). The launch logs the
  reason;
- a spare VM was reserved for it when it was accepted, because the VM was
  full or its guest did not answer then. The launch takes the spare and
  logs the reason.

`internal/children` asks twice: when the subsession is accepted, so one
that needs no VM takes no spare, and again once its launch knows which
of the member's logins to use, under the lock a handoff takes. The second
answer holds: the launch carries `LaunchOptions.HelperHost`.

From that answer until the helper's row is written the launch holds a
place on the parent (`holdHelperPlace`). A held place counts toward the
VM's room, and the parent refuses what would move or rebuild its VM as it
does for a helper. `startHelper` runs under the run's lifecycle lock, which
the parent's end takes for each helper, and reads the parent again before
it writes the row: a parent that changed owner, account, login, agent,
mode or permission since fails the start.

A subsession beside its session is one session wherever sessions are
counted: its owner's live sessions, the awake limit and the CPU floor, the
start brakes, the awake time usage is read from, and its parent's busy
subsessions. Its launch is admitted as any launch is, before it holds its
place. At the awake limit it waits, and a parent that only lingers sleeps
for it as for any start that waits; the subsession then takes a VM of its
own.

A helper, and a session with a helper or a held place, stays awake
(`heldLocked`, `releaseHoldLocked`): the idle sleep, the memory guard, a
start that waits at the awake limit, a person's release and the idle and
timed releases leave both. When a helper's place closes, its last use, as
the last pass over the sessions sampled it, becomes its session's
(`forgetHelperLocked`), so the session's release clock does not start from
before the helper worked in its VM.

A launch with a host reserves no room and creates no sandbox. It makes the
run's checkout record, which reserves the branch and gets no disk, and then
`startHelper` (`internal/scheduler/helper_start.go`):

1. writes the row `helper_slots` (state `starting`) with the lowest free
   place of the VM and a new incarnation. Place `n` has the vsock ports
   `guest.HelperPortBase + 16n` to `+ 16n + 15`;
2. links the helper's sockets, those a VM made with the run's mounts would
   get forwarded, to those ports;
3. calls `StartHelper` with the run's session directory as files, the lists
   of `helperStateOf`, the agent keeper's socket root in `root_private`,
   one tree cut from the parent's checkout at the run's base commit, and
   the user the parent's session runs as;
4. calls `Cut`, starts the helper's main process, and moves the row to
   `placed`.

The run's runtime ID is then the helper's, `vmhelper-<host>/<run>/<generation>/<incarnation>`.
Under it `vm.Runtime` runs commands in the helper, with the environment of
the helper's main process over the VM's, and dials a socket with
`ConnectHelper`; every other call finds no sandbox by that ID. The agent's
keeper and its bridge run as user 0 in the helper, the agent as the
session's user. No terminal is opened in a helper.

The scheduler writes a run's session directory through `coordination`
(`writeFiles`, `removeFile`, `writeCoAuthors`), which tells
`helperFilesChanged` the run. For a placed helper `sendHelperFiles`
(`internal/scheduler/helper_files.go`) then reads the whole directory and
calls `SetHelperFiles`, one call at a time per helper, so the helper ends
with the last write. A write during a call is sent after it. A call that
fails is made again after 1 second, doubling to 30, each try under a
10-second deadline; a directory that cannot be read sends nothing. The
tries end when the helper's row is `removed`, the guest refuses
the set or lacks the call, the session's VM is gone or the server stops.
A server that takes a placed helper up after a restart sends its directory
once. `captures/` beneath the session directory is not given to a helper,
and neither is the temporary file of a write (`coord.TempFile`).

The end of the run commits what its tree holds, as a process of the
helper, and then makes the guest's calls in their order, each under a
deadline and repeated when the deadline cut it short: `QuiesceHelper`,
`Park`, `CopyHelperHome`, `RemoveHelper`. Finding the guest has 30 seconds
and the commit one minute. A helper's command the guest gave up starting
comes back as an error and not as the command's exit, so the end repeats
the commit without counting a refusal. The runtime sends a kill to a helper's command
whose caller stopped waiting, which ends the process the guest started for
it and that process's shell. A git under the shell can finish the step it
is in: a commit that runs beside it fails on git's lock of the index and
is tried again. A quiesce that fails is followed by a
thaw and never by a park. A file of the conversations the home refuses is
left behind and named in a note on the run, with where the work is: on the
run's branch in the parent's checkout, or under the ref `Park` kept it at.
The row ends `removed` and frees its place.

A start that fails after step 1 ends the same way, without a commit. Where
the guest does not answer then, the row is moved to `ending` and the run
is kept as one whose sandbox could not be removed (`destroyPending`): the
retry of that, and a server that starts, end the place as a helper's and
never destroy a sandbox by the helper's ID.

The run's branch in the workspace's repository moves only by a publish
from the parent's checkout: the run has no checkout of its own
(`gitengine.Engine.PublishHelperBranch` copies the parked commit from the
parent's VM and moves the branch as a session's publish does). It calls the
guest's `RefreshObjects` first: the guest packs from its checked copy of
the checkout's objects, which that call brings up to date, and a park moves
a ref that is not HEAD, so no snapshot did. The call does not read HEAD, so
the publish is the same where the session's HEAD names no commit, as after
`git switch --orphan`. A call that fails, as for an object file the check
refuses, fails the publish. A guest from before the call answers
`Unimplemented`, and only then the server asks for the checkout's `Head`
instead and ignores the answer: that read brings the copy up to date too,
and fails where HEAD names no commit, so on such a guest nothing of the
subsession is published until the session's HEAD has a commit. These calls
and the lookup of the git service share one limit, the engine's step for a
record of a VM's HEAD (30 s): an end's context has none, and the receive's
own starts later.
Three things publish it:

- A report of success or failure by a subsession that stays open
  (`FinishReported`). `publishHelper` commits what the tree holds, makes
  `QuiesceHelper` and `Park` without discard, thaws the helper whatever
  the park answered, records the parked commit on the row and publishes
  it. The row stays `placed` and the subsession runs on. A commit, park
  or publish that fails is noted on the subsession with its error and
  changes nothing of the report. A thaw frees the guest's park markers,
  so the next report or the end parks again. The commit is the reporting
  turn's: a publish that gets the helper's lock only after the subsession
  has a later report or a new turn commits nothing and publishes what the
  branch holds, as a fetch does. It reads that again once it has found
  the guest, right before the commit. A server that starts makes the publish
  again for a subsession that holds a report and no turn since, in case
  the last server stopped before it did.
- The parent's `child.fetch`, before it fetches the branch. It makes no
  commit: the agent may be at work in the tree. When `Park` without
  discard refuses, because the tree holds files no commit holds, it asks
  for the park with discard, which lands the branch's commit in the
  checkout and changes nothing of the tree. The helper is thawed with
  those files as they were, and the row records nothing left behind. Any
  other failure of the park, and a park the checkout did not take
  (`Dropped`, or no head), fails the fetch.
- Every end that parked a commit, after `RemoveHelper`. A publish that
  fails there holds no end: the note on the run says the commit is in the
  parent's checkout and gives the error.

A publish takes the session's lifecycle lock and then the helper's, the
order of the session's end, and reads the row and the run again under
them: a helper that an end took meanwhile is left to that end. A pause of
the session, which would freeze the helper under the publish, waits until
the helper is thawed, and a publish beside a paused session fails and
holds nothing still. The session's lock is let go after the thaw: the
copy of the commit into the workspace's repository runs under the
helper's lock alone. A second publish of the same subsession holds the
session's lock while it waits for the helper's, so it waits 30 seconds
at most: then it fails, saying that another operation on the subsession,
as an earlier publish still being received, has not finished.
Finding the guest has the limit an end gives it. What takes the session's
lifecycle lock waits until the thaw: a pause, a resume, an operator's
hold, a switch of mode or login, a new conversation and the session's
end. A prompt to a session that runs takes neither lock and does not
wait. So that those wait no longer than they must, a publish asks for the
quiesce and the park once where an end asks three times; the thaw keeps
its three tries, as a helper it leaves held still is ended. The park, the
thaw and the write of the row go on when their caller has gone, so a
fetch whose client went away still thaws the helper; the write has a
limit of its own. The quiesce and the receive end with their caller.
A server that stops waits for a report's publish, so the park ends with
the server too. A stop that cut the park waits for the thaw alone: 90
seconds when the guest answers none of the three tries. A stop that comes
once the park has answered waits for the thaw and then for the write of
the row, which has 30 seconds of its own. The server that starts thaws a
helper it finds held still and makes the publish again.

A helper that does not thaw after a publish's park answers no prompt, so
the subsession is ended as interrupted. That end asks the guest for
nothing (`endIntent.KeepPlace`): the row stays `placed` and the tree as it
is, with a note on the run, until the session's end commits and parks it
or a person deletes the subsession. The git engine's record of the run,
which a publish needs, stays until the session's end has published. That
end holds the subsession as `holdKept` does, from before the row is
`removed` until it has discarded the record, so a resume in between is
answered as still ending and builds no checkout the discard would take.
A publish's park with discard (a fetch, or a report that is not the
subsession's own turn) whose helper then does not thaw is written on the
row as an end's is (`left_behind`), for the session's end.
The two ends take the subsession's lifecycle lock one after the other,
and the one that runs last discards the record: the subsession's own end
when it finds the row `removed`, the session's end when it finds the
subsession's end done.

A subsession that has reported and stays open does not keep its place
for good. The supervisor's poll (`cleanHelpers`) removes its tree 15
minutes after its parent's inbox returned the message that carries its
latest report, or an hour after a report no inbox returned
(`store.ReportDelivery`); both count again from a person's use of the
subsession. A subsession that was sent a message since that report, or
whose agent works, has a new instruction and is left alone, and so is
one beside a session that is paused, asleep, ending or held, or a
helper whose environment the VM's record does not hold: no commit can be
started in it, so a cleanup could leave its files behind. The poll
waits for nothing: where another operation holds the session's lifecycle
lock or the subsession's, as the publish of a report does until the
workspace's repository has its commit, the subsession is looked at again
at the next poll. Each look that leaves the tree of a subsession that has
reported writes one debug line with the reason:
`scheduler: a subsession's tree is kept at this look`. The cleanup has
two steps:

1. It publishes as a report does, with the helper thawed after the park.
   A commit, park or publish that fails leaves the subsession running as
   it was, and the next cleanup of it waits an hour from that look. The
   publish takes time, so the subsession is judged again after it, with
   the report's delivery read again: one whose report was read meanwhile,
   that was sent a message, was used or whose agent works keeps its
   tree, and no release is recorded.
2. It records a release of the subsession's sandbox (`endKindReleasing`),
   which a restart goes on with. The release stops the agent and ends
   the helper without discard, and asks for the publish of the parked
   commit before `CopyHelperHome` and `RemoveHelper`
   (`helperEnder.parked`): a publish that fails holds it with the helper
   held still, to be tried again as an end is. It counts no tries and
   never parks with discard. Where the session ends while the release
   waits for that next try, the session's end ends the helper by its
   ordinary rules, below. It parks the commit on the subsession's branch
   in the session's checkout, or, where the session moved or removed its
   copy of that branch, under
   `refs/cloudfield/helpers/<run>/<incarnation>/<branch>`, and the note
   on the subsession says where the commit is and whether it was
   published. That checkout lasts as long as the session's end keeps it.
   The release's next try finds the row `removed`.

The release also clears the conversation the run records and notes why:
the agent kept it in the helper's home, which `CopyHelperHome` copied
into the session's, and the subsession's next sandbox is its own. The
row is then `removed`, the place free, and the run open with no sandbox
(`sandbox_released_at`) and
no helper on its record. It is still its parent's subsession: no outcome
is written and the parent waits on. A message sent once the release is
done is held for the agent the next sandbox starts.

From there the subsession is a session like any other whose sandbox was
released. Its next start goes through the ordinary admission and gives it
a VM of its own on its published branch, with a new conversation; it is
not placed beside its session again. It outlives its session's end only
while it stays open: the children service stops or closes an attached
subsession with its parent (`internal/children/dispatch.go`).

The end of a session ends each helper in its VM first, the same way and
before the VM is frozen or saved. An end that saves the session's work
commits and parks each helper's. An end that does not save parks with
discard, which leaves behind what the checkout cannot take. A subsession
takes no place beside a session whose end has begun.

The guest keeps its record of each helper on the VM's data disk and the
helper's tree on the session's checkout disk, so a VM that boots again
from its disks places its helpers again. The end of a session whose VM
stopped therefore boots the VM first where the session has a row that is
not `removed` (`saveForEnd`), ends each helper in it as above, and then
saves the session's own work. Where the boot is refused, the end keeps
the session's checkout, closes each row without a call to the guest, and
notes on the subsession that its files stay with that checkout: nothing
committed or parked them. An end that tries again asks the runtime first
whether the VM of a session with helpers still runs: a stop the runtime
confirms is recorded, and the end takes this path.

A saving end leaves nothing of a helper behind while it has tries left
(`endHelperWhere`):

- A saving end that finds the row `ending`, left by an end that did not
  finish, thaws the helper, moves the row back to `placed` and commits
  what the tree holds now, then runs the order again. After a thaw that
  fails it starts no commit.
- A commit the guest refuses with `FAILED_PRECONDITION` is tried once
  more after a thaw. Refused again, the helper takes no process, and the
  end parks the tree as it is: the guest parks a tree that was never cut
  as empty, and refuses one that holds uncommitted files.
- A commit git ends with an error, a commit the VM starts no process
  for (`runtime.ErrValuesChanged`), and a park the guest refuses, end the
  try with nothing left behind. The end tries again with the backoff of
  every end and counts these tries on their own, for each helper
  (`unsaved` and `unsaved_of` in the end's record). Any other call that
  did not reach the guest, or that its limit cut short, repeats without
  being counted and is never followed by a park with discard. After six
  counted tries the end goes on: it parks with discard. A tree that
  holds nothing beyond its branch is parked whole and nothing is lost.
  For any other the row records the loss (`left_behind`), and the note
  on the subsession names the commit its branch is at and says which
  kinds of work were not kept, without file names: files the tree held
  uncommitted, and commits its branch did not hold. A later try that
  finds the helper gone writes the same note from the row. So does one
  that parks again with the helper never thawed. The guest reuses the
  answer for that quiesce unless a park without `discard` follows one
  with it. In that case the guest parks again and may move the checkout's
  branch for the first time if the earlier park could not, leaving any
  kept ref in place. Every thaw an end makes that
  succeeds, also the one after a quiesce that failed, clears
  `left_behind` on the row: the tree still holds those files, and the
  commit that follows takes them. Where that write of the row fails
  before a commit, the try ends there and the next one thaws and clears
  again.
- A row still `starting` is ended without a commit and with discard: no
  subsession worked in its tree.

An end does not wait on a state it can leave:

- A helper the guest answers `NOT_FOUND` for at the quiesce has no record
  in the VM: the row is closed. The note on the subsession names the
  commit an earlier park recorded in the row, or says nothing of it was
  committed or parked.
- A helper the guest answers `FAILED_PRECONDITION` for at the quiesce is
  one it is removing: a `RemoveHelper` did not finish. The end makes the
  removal again and closes the row, and the note names the commit the
  earlier park recorded. The guest refuses that removal for any other
  helper it gives the code for.
- A server that reaches no VM closes the row without a call, and the note
  says the files stay on the session's checkout disk.

A pause of the session holds its helpers still with it, and a commit is a
process in the helper (`endHelpersBeside`):

- The end of a session a person paused resumes the VM for the helpers'
  ends and pauses it again for its own. A VM that cannot be paused again
  is recorded as running, and the end tries again.
- A session that the disk guard, an operator or its provider holds is not
  resumed. Its end waits for the hold to lift, looks again every 30
  seconds and spends no try.
- The end of a subsession beside a paused session waits, and is due as
  soon as the session is resumed or its own end has removed the helper.

A commit is started only in a helper whose environment the VM's record
holds (`helper_env`): the VM runtime starts no process in any other. The
end of a helper without it parks with discard at once, with the same note.

A pause of one subsession beside its session freezes that helper's group
alone (`FreezeHelper`, through the runtime's `Pause` for a helper's ID),
and its resume thaws it. The session and the other helpers run on, and
the session stays held awake for it. A pause and the thaw of a resume
take the session's lifecycle lock and then the subsession's, as a
publish, a cleanup and the session's end do. The helper's start, its own
end, recovery, the proof of a pause and what a resume does after the
thaw take the subsession's lock alone.

- The fact is the subsession's own record (`paused` in its run record),
  as for a session with a VM of its own, so messages, prompts, exec and
  the awake count treat it as they treat any paused session. The guest
  keeps a freeze only in memory: a server that starts freezes a helper
  its record reads as paused where it thaws any other.
- The wait for the subsession's lock, with the session's held, ends
  after 30 seconds. The steps a pause or a resume then makes, to the
  guest's freeze or thaw, share one context of 60 seconds. That is no
  cap on how long the locks are held: after the thaw a resume recovers
  the session's terminals and, when the server holds no connection to
  the agent, opens one, which has its own limit. What tells of a pause
  or a resume that is done is published on the caller's context.
- A freeze that fails leaves the record reading running, as for a
  session with a VM of its own. If the guest froze the group and its
  answer did not arrive, a second pause and then a resume set it
  right. A resume whose thaw fails leaves the record paused, and the
  next resume thaws.
- A pause or a resume is refused while the session is paused, with that
  pause, or the operator's hold behind it, as the reason: the whole VM
  stands still then. The subsession's own record reads as it did, so a
  client shows no pause of its own for it. Exec and a side question in
  it are refused as for a paused session, and its queue offers no
  prompt for delivery now. The session's resume leaves a helper paused
  on its own frozen, and so does an operator's release of the session.
- A publish and a cleanup end with a thaw, so neither runs for a paused
  subsession: a report's publish and a fetch say it is paused, for its
  parent to ask for a resume. A member's resume counts as a use, so the
  cleanup's clock starts again there. The release of an operator's hold
  thaws without one, and the clock runs on from the last use.
- Its end and its session's end find that no commit starts in a frozen
  helper, thaw it, commit and go on in the order above, whoever paused
  it. A delete ends what is left of an ended run's place with no
  commit: the helper is quiesced and its tree parked as it stands. It
  thaws only where the order above does, after a quiesce that failed.
- A VM that stops under a paused subsession ends the session, as under
  any helper, and that end boots the VM only to end the helpers: no
  process of a helper outlives the boot, so none runs while its record
  reads paused.

While a row is not `removed`, neither its host nor its helper changes owner
(`run.handoff` refuses), and neither is put to sleep or released while
idle.

A handoff of the helper's run moves it out of the VM first
(`MoveHelperOut`, `internal/scheduler/helper_move.go`), on a server started
with `-shared-helpers`:

- The handler makes its checks under the lock a handoff takes
  (`authorizationMu`), lets go of that lock, asks for the move, takes it
  again and makes every check again before it changes the owner. A handoff
  its first checks refuse moves nothing. The move takes the session's
  lifecycle lock and then the subsession's, which a login switch
  holds while it waits for `authorizationMu`. The read lock on the
  workspace that every guarded call holds stays held during the move.
- The move is a cleanup without its clock. It publishes as a report does,
  with a commit of what the tree holds. A publish that fails refuses the
  handoff and leaves the subsession beside its session: running, unless
  the thaw after the park failed, which ends the subsession as
  interrupted with its place kept, as for any publish. The move then
  records the same release, whose note says the handoff was asked for.
  The run is open with no sandbox, and its next start is a sandbox of its
  own, on the home and login it was launched with. Its conversation goes
  with it where the agent keeps one as files (below); otherwise it is a
  new one.
- A subsession that is paused, or that an operator holds, and one beside a
  session that is held, is not moved, and the handoff is refused with that
  reason. The holds, and that the session still runs, are read again
  after the publish, which lets go of the session's lock at its thaw: one
  that landed meanwhile refuses the handoff and no release is recorded.
  A hold, a pause or a stop of the session's VM that lands after that
  read finds a release like a cleanup's: its try fails or waits, the
  handoff is answered as below, and a resume of the session or its end
  makes the next try due.
- The move has five minutes in all, counted from before it takes the two
  locks; the publish and the release share them. They do not cut a park
  or a thaw short, which go on without the caller. A release that has not
  ended by then is answered with "still being moved out". One whose try
  failed waits for its next try, normally 15 minutes later at first; a
  resume of the session or the session's end makes it due at once. It is
  answered with that try's error and the time of the next:
  "is not out of the sandbox of session ... yet: ...; Cloudfield tries
  again from ...; hand it off again once it is out", or "its next try is
  due now" in place of the time. Both have the code `unavailable`.
- A handoff asked for while a release is recorded and not done gets the
  same answer and asks the guest for nothing. The run's record is asked
  for that, not the row: the release closes the row before it has cleared
  the conversation, and the row goes when its session is deleted. A
  server that starts answers once it has taken up the sessions the last
  one left. The release goes on, also after a restart, and the handoff
  made once it is done finds a session with no place.
- The release records why it was made, in its stored reason and in the
  note on the subsession. No change of owner that was asked for is kept:
  a server that stops between the release and the change of owner leaves
  the run with its owner, and the next server hands nothing over on its
  own.

The conversation of a moved helper. A helper writes its conversation in
its own layer, and `CopyHelperHome` copies it into the session's home in
the session's VM, where the helper's next sandbox, a VM of its own, never
reads. For an agent that names a conversation's files
(`harness.Profile.ConversationFiles`) the move's release therefore keeps
them (`internal/scheduler/helper_conversation.go`). Of those agents only
Claude Code runs beside a session today (`placeHelper`):

- Before `RemoveHelper`, on every try, `ReadHelperConversation` streams
  the regular files of the quiesced helper's layer that match the agent's
  patterns for the recorded conversation id. It follows no link, takes
  only files of the home's owner, and fails over the copy's 4096 entries,
  over 64 MiB or after a minute. It changes nothing in the VM. A cleanup's release makes
  no such call, and neither does a server started without
  `-shared-helpers`; only the release's recorded reason tells the two
  releases apart after a restart.
- The scheduler writes what it gets beneath
  `<state>/kept-conversations/<run>/files`, mode 0700, in place of what
  an earlier try kept. The directory's name is the run's id. Every path
  the guest sent is checked as a clean relative one, each file is made
  anew with mode 0600 through an `os.Root`, and the bytes are counted on
  the host. `kept.json` beside the files records the conversation id and
  the run's home member, account member and login.
- A read that fails, a guest from before the call (`Unimplemented`), a
  limit passed or no matching file keeps nothing: the release goes on,
  clears the conversation as a cleanup does, and a note on the run has
  the error. With the files kept the release leaves the recorded
  conversation as it is. A try that finds the tree removed keeps what the
  try before it kept.
- At the run's next start, once its VM is up and before its agent is
  started (`startRunContainer`, before the keeper), `returnConversation`
  compares `kept.json` with the run as it starts. On the same home
  member, account member, login and conversation id it sends the files
  with `WriteHomeFiles`, which writes them beneath the home as the home's
  owner, files 0600 and new directories 0700, follows no link and
  replaces nothing. The guest serves the call to the host only, as it
  does every guest call, and does not know whether an agent already runs
  in the VM: the scheduler makes it at that one point only, before the
  agent.
- The start keeps the recorded conversation only when every kept file
  was written by that call. On any difference in `kept.json`, a file the
  home held already, an error or a guest from before the call, the kept
  directory is removed, a note has the reason, and the start clears the
  conversation as the rebuild of any Isolated session does
  (`startRebuilt`).
- The write has a minute. One that fails while the start goes on is a
  failure as above. One that the start's own end cut short, its limit or
  a stop, leaves the kept directory for the next start and writes no
  note.
- The directory is removed once the start that wrote the files is
  recorded as done, after its open was tried: a restore the agent
  refuses leaves the sandbox up for a person's choice, with the files in
  its home. A start that fails before the record leaves the directory
  for the next start. A server that starts and takes up the session's
  own running sandbox removes it, whether the record says the start's
  agent had started or names no start; one that undoes a start whose
  agent had not started leaves it, as it does for a session with no
  sandbox. It is also removed when the run's record goes (its end or its
  deletion), and by the scratch sweep once it is an hour old and its run
  has ended or is not in the store.

The session's own handoff stays refused while a row beside it is not
`removed`. The host and the helper also refuse what would move or rebuild
the VM (`sharedVMRefusalLocked`): a mode switch, a login switch and
the start of a new sandbox. A server that starts reads the live rows
before it takes up any session (`readLeftHelpers`), so these hold after a
restart too. A person's pause of the host freezes its helpers with it.
What a helper sends leaves by the VM's network device, so the host's
egress rules hold for it as for the session, and under
[the helper's own address](#a-helpers-address), so the proxy checks and
notes it as the subsession's.

Two things outlive the server for a helper besides its row. The VM's
record (`vm.json`) holds, under `helper_env`, the environment of each
helper's main process, beside the session's own. The run's record in the
scheduler's state directory holds the host (`helper_host`) and the host
socket each of the helper's ports reaches (`helper_links`).

The record of a team's VM holds no value of a variable its spec names in
`SecretEnv` (`namedValues`), and none of a helper's secret variable
either (`helperEnv`). A helper's secret variables are the workspace's
secrets as they are at its start, less the names the server sets
(`ServerSets`). Each pair of the helper's environment is kept in one of
three ways:

- A pair that is the VM's own, under a name the VM's spec named, is kept
  by name alone. Each process of the helper gets the value with the VM's
  environment (`engine.env`), also after a restart.
- A secret variable of the helper with another value than the VM's, or
  one the VM keeps no value of, is refused with an error that names the
  variable.
- A pair with another value under a name the VM's spec named, which the
  helper does not call secret, is kept as given, as the record of any
  other VM keeps it. By the workspace's list at that start it is a plain
  variable of the workspace or of the agent's profile, or a value the
  server sets. It replaces the VM's value in the helper's processes.

A variable the VM's spec named that the helper's environment does not
hold reaches the helper with the VM's value, as it reaches the session's
own processes. The record of a VM of no team keeps a helper's environment
whole.

The comparison is made twice. The placement asks first (`HelperValues`,
which writes nothing) with the variables the start builds from the
workspace and the agent's profile (`explicitEnvironment`), so a
subsession the record would refuse takes a VM of its own.
`StartHelperMain` compares the whole environment, and its comparison and
write are one step under the record's lock. The start's environment holds
settings the placement does not see: the cache defaults such as `GOCACHE`
where the workspace sets none (`applyCacheEnvironment`), the install
prefixes, the proxy of an Isolated session, the signing socket
(`SSH_AUTH_SOCK`), the session's own variables, the agent's launch
settings, `HOME`, `TERM`, `PATH` and the model's launch variables.

The start refuses only when the final pair under a name the helper calls
secret differs from the VM's, so the two comparisons can disagree for a
secret under a name the start then sets, in both directions:

- `HTTPS_PROXY` as a secret of an Isolated session is compared at the
  placement by its stored value against the proxy the VM runs with. The
  subsession takes a VM of its own although the start would agree.
- `PATH` as a secret equal to the value the VM runs with passes the
  placement. The start puts the home's `.local/bin` before it again, so
  the final pair differs and the start is refused.
- `TERM` as a secret is replaced by the start's own value, so a change
  of it between the two reads refuses nothing.

A secret under any other name that changes between the placement and the
start refuses that start.

A team's VM whose data disk no longer holds its values as written, or
has no such file, starts no process (`runtime.ErrValuesChanged`), so no
commit runs in a helper beside its session. A saving end counts that try
as it counts one git refused, by the rule under the end's order above. A
cleanup counts no tries: one whose VM's values change between its
publish and its commit repeats until the subsession or its session ends.

A server that starts takes up the sessions first and reads, from the rows
that are not `removed`, which runs are helpers beside each. It then takes
up each helper whose row is `placed` and whose host runs
(`recoverHelper`): it links the sockets again from the run's record,
attaches to the main process and reaches the agent's keeper. The guest
is asked to thaw the helper, which a publish the last server did not
finish may have left held still, or to freeze one its record reads as
paused; finding the guest and that call have the limits an end gives
them. A helper taken up is then sent
[its session directory](#a-helpers-session-directory) once; a failed send
does not undo the attach, and the server tries again after a failure a
later try may not meet. A helper it cannot
take up, because the host is paused, asleep or ending, the links fail or
the keeper or the guest does not answer, ends as interrupted by the end
above, which parks its work and frees the place, and waits while the
guest does not answer. An end the last server left waiting is taken over
as it was recorded; the session's end knows it as the end of the helper
in its VM by the helper's ID, ends the helper under that run's lock and
makes the waiting end due.

The VM runtime starts no process of a helper whose environment the VM's
record does not hold (`ErrNoHelperEnv`), so none ever gets the VM's own
environment, which names the session. A helper placed by a server from
before these were stored has no `helper_env` and no `helper_links`: the
starting server writes `helper_host` into the run's record from the row,
moves the row to `ending` and ends the run as interrupted. That end
starts nothing in the helper, so it commits nothing and parks what the
helper had committed; files it had not committed are not kept, so that
they do not hold the end, and a note on the subsession says so.

A launch the last server did not finish left a row and no record of a
sandbox. The starting server ends that helper once its session is taken
up, as a failed start is ended: no subsession worked in its tree, so
nothing is committed and a tree the checkout cannot take is left behind.
It also ends each place it read as live whose row is still `starting`,
whatever became of its run (`endLeftStarts`), so a server that stopped
before it ended such a place ends it at its next start. Until every
session is taken up, an end beside a session that is not there yet waits.
A run whose record cannot be read and whose row is `placed` or `ending`
is not such a start: the run ends as interrupted, its helper is held
still where the guest answers, and the row and the tree stay for the
session's end, which commits and parks the tree. Where the server took up
neither that run nor its session and the session has ended, no end is
left to close the place: `closeLostPlace` closes that life of it once
every session is taken up, where the runtime knows no VM of the session
any more, and a note on the subsession says its work went with the
sandbox. A row it cannot read the session of stays. So does one whose
session's VM the runtime still knows, as the helper may be in it: the
same start takes up that session's end, which ends the helper and then
removes the VM.

A server that starts over a VM that stopped gives its session, where it
has a row that is not `removed`, the end that boots the VM, with the
outcome and reason of a lost sandbox, and does not remove the VM
unbooted (`finishRecoveredExit`). An end of the helper's own that waited
on the stopped VM is due as soon as the session's end has removed the
helper.

A run whose row is not `removed` is not opened again in a sandbox of its
own: `run.resume` refuses and names the two ways to end the place, the end
of the session it ran beside or the deletion of the subsession. Deleting
such a run ends its helper in the guest first, without a commit, and is
refused with the guest's error while that cannot be done: no row goes
while the guest holds the helper.

## Versions

`Info` reports the helper's protocol number. A helper in a VM restored from a
save can be older than the server; when its protocol differs from the
client's `guest.Protocol`, `Ping` fails with `guest.ErrIncompatible` and the
session needs a cold start. Fields added to the API do not change the
number; a change an older peer would misread does.

`Counted` and the held queries came without a new number. A helper older
than them answers `Counted` with `Unimplemented`, and the server then makes
the calls that helper answers. For evidence it calls `Stage` for a commit
and `Objects`, and counts only the blobs the workspace repository lacks, as
with a current helper; a pack over 128 MiB is refused as over the evidence
limit. For a snapshot, the live patch and a Files diff (`Objects`, `Patch`,
`FileDiff`) it checks every blob of what it receives, as before: such a
session keeps working, and only a refusal for size gains
`guest.ErrGuestOutdated`, which asks for a close and relaunch, the cold start
that boots the current helper. A helper newer than the server never gets a
`Counted` call or a first acknowledgement that says the server answers held
queries, so it counts every blob, and a refusal for size names a server
update.

The API is `internal/guest/guestpb/guest.proto`. After changing it, run
`make proto`, which regenerates the Go code with pinned tools and needs only
Go.
