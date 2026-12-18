# Machines

**Developer nightly only.** This guide is for developers iterating
quickly on Cloudfield. Cloudfield v0.10.0 runs sessions on
one server. It has no `host` command.

A **host** is a machine you join to a Cloudfield server, the **primary**.
Members still use the primary's dashboard. Joining registers the host
and connects it to the primary. Check [what a host can run](#a-hosts-session-vms)
before relying on it for extra capacity.

## Add a machine

You need root on both machines, and the host must reach the primary's SSH
port (2222 unless you set `addr`).

1. On the primary, print a join code:

   ```sh
   sudo cfd-server host join-code --address server.example:2222
   ```

   Where `cfd-server` is not found, type `cloudfield-server`, the same
   command ([Old names](install.md#old-names)).

   `--address` is the address the host dials; without it the command
   prints this machine's name and the SSH port. The code is
   `<server id>-<secret>`: the server id names the primary's SSH host key,
   and the host pins it. The code works once, for 30 minutes and 5
   attempts, and replaces any earlier code: four wrong tries answer
   `wrong join code`, and the fifth already answers `this join code has no
   attempts left`. Only its hash is stored. The command refuses to run
   while the database is older than the binary (`update the server
   first`), because it must not change the schema under a running server.

2. On the new machine, install the `cloudfield-server` binary without
   setting up a server ([install.md](install.md#the-install-script)):

   ```sh
   curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --server --role none
   ```

   Then join:

   ```sh
   sudo cfd-server host join server.example:2222
   ```

   It asks for the code with input hidden, or reads it from stdin; the code
   is never an argument, so it stays out of the shell history and the
   process list. It shows the primary's address and server id and asks
   before it joins (`--yes` skips that, for scripts). Then it:

   - creates this machine's key at `<data-dir>/ssh/host_ed25519_key`;
   - dials the primary and checks that its SSH host key is the one the
     code names, before it sends anything: a code from another server, or a
     machine pretending to be the primary, is refused;
   - joins, writes `<data-dir>/host/link.json` (the primary's address, its
     server id, this host's id; mode `0600`). The server joins the key as
     soon as it authenticates: if the first hello fails after that, the
     command says so and carries on, and `host serve` says hello again;
   - installs and restarts `aether-host.service`, which runs
     `cloudfield-server host serve --data-dir <data-dir>`, with the units
     that freeze the session VMs when the link is lost
     ([below](#when-a-host-loses-its-primary)). With `--no-service` it does
     neither, and you run `host serve` yourself;
   - prints this machine's key fingerprint.

   The data directory is `/var/lib/aether` unless you pass `--data-dir`. A
   directory that holds `aether.db` or `homes/` is a server's and is refused:
   a machine is a server or a host, not both.

3. Keep the fingerprint it printed, `SHA256:...`. A new host is in mode
   `joined`: the primary sends it nothing until a super admin turns it on,
   after comparing this fingerprint with the one the primary lists for the
   host. The list and turning a host on come in a later release; until
   then a host stays `joined`.

## The link

`host serve` keeps two SSH connections to the primary, both as the reserved
user `host` with this machine's key, and checks the primary's key against
the server id at every dial:

- the **control** connection carries the calls a host makes: a hello with
  its protocol version and release, a heartbeat every 2 seconds, and every 5
  seconds a report of its memory, disk, load and whether it can run session
  VMs (`/dev/kvm`);
- the **bulk** connection is held open for the images and data step 1c
  sends.

The link is up while a heartbeat was answered within 30 seconds, on both
sides, without waiting for TCP to notice a cut: 30 seconds after the last
answer, give or take one heartbeat, the host calls it unreachable; the
primary calls it unreachable then too, and closes the connection within 3
seconds more. When the primary cannot be reached (a refused dial, a timeout, a reset, no answer
for 30 seconds), `host serve` dials again after a wait that grows from 1
to 30 seconds. When the primary refuses this machine, it keeps the
primary's words, tries again every 5 minutes and logs each refusal in the
journal (`journalctl -u aether-host`):

| What the host shows | What happened |
| --- | --- |
| `this machine is not a host of this server` | The key is not a host's, or a super admin removed the host. A removed host's key stays refused: delete `<data-dir>/ssh/host_ed25519_key` so `host join` makes a new one, then join with a new code. |
| `another machine is connected with this host's key` | A second machine holds a copy of this key and is connected. The primary records when. |
| `a host on a tailnet must be a tagged node` | The connection came over a tailnet from a node without a tag ([networking.md](networking.md#hosts-on-a-tailnet)). |
| `this machine speaks host protocol ... update it` | The primary needs a newer host protocol: update this machine's binary. |
| `the machine at ... is not the Cloudfield server the join code named` | The primary's SSH host key changed, or the address now reaches another machine. |

`host status` prints the link as `host serve` last saw it, and exits 0 when
connected and 3 when not:

```sh
sudo cfd-server host status
```

## When a host loses its primary

A host's session VMs run only while its primary can see them. Every VM unit
runs in the systemd slice `aether.slice`, and a host freezes that whole
slice (writes `1` to `/sys/fs/cgroup/aether.slice/cgroup.freeze`) when:

- `host serve` starts: the VMs stay frozen until the primary thaws them
  over the link. This release's primary does not send that thaw yet, so
  `aether.slice` stays frozen on a joined host; the thaw arrives with the
  primary's `Group` call, before the first VM launch on a host;
- no heartbeat was answered for 30 seconds while the slice runs:
  `aether-host.service` has a systemd watchdog (`WatchdogSec=30s`), which
  `host serve` feeds at every answer. When the link is down or stalled, or
  the process hangs or is stopped with `SIGSTOP`, systemd kills it with
  `SIGKILL` 30 seconds after the last feed (the journal says `Watchdog
  timeout`) and starts `aether-host-freeze.service`, which runs
  `cloudfield-server host freeze-group --data-dir <data-dir>`. The freeze
  starts 30 to 34 seconds after the last answer (38 seconds measured with
  every CPU busy), whatever `systemctl daemon-reload` or `daemon-reexec`
  runs meanwhile. systemd counts a feed from when it reads it, so a
  reload that is running when the last answer comes adds its own length;
- `host serve` stops for any other reason (`systemctl stop aether-host`, a
  crash, a restart): the unit's `ExecStopPost=` and `OnFailure=` start
  `aether-host-freeze.service` once the process has ended. systemd does not
  watch a unit it is stopping, so a hung process that ignores `SIGTERM` is
  killed after `TimeoutStopSec=5s`;
- the watchdog cannot be fed: `host serve` freezes the slice and drops the
  link until a feed works;
- the machine is about to sleep: `/usr/lib/systemd/system-sleep/aether-host`
  runs `host freeze-group --reason sleep`, because the watchdog does not
  count time asleep.

After a watchdog kill or a crash, `Restart=always` starts `host serve`
again 5 seconds later, and it dials the primary again; after `systemctl
stop aether-host` it stays stopped, with the slice frozen. While the slice
reads frozen, or does not exist, and no VM is being created, booted, saved
or restored, `host serve` feeds the watchdog itself, so a host whose link
stays down is killed once, not every 30 seconds.

The watchdog works only while systemd's service watchdogs are on, which is
the default. With them off (`systemctl service-watchdogs no`, or
`systemd.service_watchdogs=0` on the kernel command line), `host serve`
refuses to start and says so; `sudo systemctl service-watchdogs yes` turns
them on.

`host join` writes `aether-host.service`, the freeze service and the sleep
hook, and `host serve` writes them again when they differ. A host joined by
an earlier release has `aether-host-freeze.timer`: `host serve` writes the
new units, then stops and deletes the timer, runs `systemctl
daemon-reload`, freezes the slice and exits, and systemd starts it again
with the watchdog. A write that fails leaves the old timer running. Run any
other way than by `aether-host.service` (with `--no-service`, or by hand),
`host serve` runs no VM and freezes nothing.

A freeze counts when the slice's `cgroup.events` reads `frozen 1`, or its
`cgroup.freeze` reads `1` and every VM unit's `cgroup.events` reads
`frozen 1`. When neither shows within 5 seconds, the host drops every
packet to and from the VMs' network devices (the nft table
`inet aether_host_fence`), and the freeze service keeps trying for 10
minutes. Until a freeze is confirmed or the primary thaws the VMs,
`host status` prints `session VMs: freeze not confirmed, since <time>:
<error>` (the error says whether the fence failed too). Once the link is
back, the host sends the same text to the primary in the
`fence_unconfirmed` field of each report; the primary does not show it
yet.

A freeze that comes while the host creates, boots, stops, pauses, resumes,
saves, restores or destroys a VM cuts the VMs' network at once and freezes
when that operation ends, or when the operation's own time limit passes if
it is still running then;
before a sleep it freezes at once. Only the primary's thaw over a live
link lifts the freeze and the fence. Each freeze, fence and thaw is a line
in `<data-dir>/host/freeze.jsonl`.

A server never freezes its slice: the freeze refuses a server's data
directory, a machine with `/etc/systemd/system/aether-server.service` and
one where root runs `cloudfield-server serve` under any of the
binary's names, and `host freeze-group` and
`aether-host.service` stop with that error.

## A host's session VMs

`host serve` runs session VMs only as `aether-host.service` on a machine
with `/dev/kvm`; without it, it logs `this machine runs no session VMs`
and serves the link alone. The VMs live under `<data-dir>/vm` and cannot
reach the primary's addresses, as `host serve` resolved them when it
started; a session with egress control reaches only the hosts on the list
the primary pushed for it. Once the link has been down for 10 seconds, no
VM opens a new connection until the link is back. As on a server with
session VMs, the data filesystem keeps a band the size of the machine's
RAM free for saving the VMs' memory, and the host's reports leave it out
of the free disk. Each numbered call on a VM (admit, create, boot, stop, save,
restore, pause, resume, end, destroy, hold, release) is written to
`<data-dir>/host/journal.jsonl` before the host acts on it; the primary's
group, egress-list and list calls are not.

The primary names each session VM it asks a host for by the session's
generation, which grows each time the session gets a new VM. A host takes
`end` and `destroy` at any generation, so a primary that has moved a
session on still stops its older VM. Any other call (`boot`, `stop`,
`pause`, `resume`, `save`, `restore`, `hold`, `release`) whose generation
is not the VM's is refused, and a `create` for a session that still has a
VM is refused until that VM is destroyed.

## Bare VMs on a host

A bare VM is a VM made from a container image named by its digest, with
no home directory, no login, no checkout, no network, no disk beside its
image, no swap and a time at which it ends. The primary runs programs in
it and reads their output. A host runs none unless it joined with
`--bare-vms`:

```sh
sudo cfd-server host join server.example:2222 --bare-vms
```

A primary that places bare VMs shows its team and the public half of its
placement key in the join's hello. The host writes both to
`<data-dir>/host/link.json` and says so:

```
this machine also runs bare VMs for the server, for team tlocal: each needs a placement grant signed with the key the server showed, which this machine keeps in /var/lib/aether/host/link.json and takes from no later connection
```

Without them it prints `--bare-vms: the server showed no placement key, so
this machine runs no bare VMs for it`. No server release shows a placement
key yet, so today the flag changes nothing on a host of a real server.

From then on the host:

- makes a bare VM only for a placement grant signed with the pinned key,
  for this host, this team and this VM, used once and within 60 seconds of
  its issue. It records the grant's use in `<data-dir>/host/bare.json`
  before it makes anything, so a repeat of the same call gets the first
  answer and a changed one is refused;
- makes one only after the primary has thawed the machine's VMs on the
  link that is up, and only in the memory and disk the machine has left
  beside the session starts it has admitted. A freeze of the machine's VMs
  waits for a bare VM that is booting;
- answers a call about a VM only on a link of the primary it joined, at the
  VM's generation;
- ends each bare VM at its end, at most 24 hours after it booted, with
  or without a link, and after a restart ends one whose creation it had
  written down and not finished;
- keeps a process's output in the VM, so the primary reads on from the
  offset it had after the link was cut.

What was pinned stays. A join to another server, or to this one showing
another placement key or none, is refused and leaves `link.json` as it
was:

```
join server.example:2222: this machine is pinned to the Cloudfield server <server id> and its placement key, in /var/lib/aether/host/link.json; it joins no other
```

A server that shows a placement key also shows its epoch, a number it
raises when it is restored or replaced. A pinned machine writes the
highest one it was shown to `<data-dir>/host/epoch`, and takes no join and
no link at a lower one or at none, whether or not it runs bare VMs. A join
at a higher epoch ends a link of a lower one that is up, without a restart
of `aether-host.service`. `cfd-server host status` then says why:

```
link: unreachable since 2026-01-15 10:04:05 UTC: the primary showed epoch 2 and this machine has seen 3: it takes no link of a lower one
```

No command moves a pinned machine to another server or to another key.
To stop running bare VMs for the server, set `"bare_vms"` to `false` in
that file and restart `aether-host.service`: the host makes no new one and
still ends the ones it has at their ends.

## Commands that are off by default

`host selftest`, `host drain`, `host join --fleet` and
`host join --team-sessions` exist only when the command runs with
`CLOUDFIELD_WORKER_PREVIEW=1` in its environment. Without it they are
unknown commands, `host join` has no `--fleet` and no `--team-sessions`
flag, and the usage text names none of them. `host serve` and
`host status` need no switch: they follow what a join wrote.

The four sections below describe them.

## Keep a team's session VMs in a folder and slice of their own

A host keeps every session VM in `<data-dir>/vm` and in the systemd slice
`aether.slice`. A host that joined with `--team-sessions` keeps the
session VMs of the server's team under that team's key instead. The key
is the team the server showed with its placement key at the join,
`tlocal` in the examples; see [Bare VMs on a host](#bare-vms-on-a-host)
for what a join pins.

No server release shows a placement key yet. Against a real server the
join below therefore pins no team, still records the choice, and prints:

```
--team-sessions: the server showed no team and placement key, so this machine runs no session VMs for it; /var/lib/aether/host/link.json keeps the choice
```

`host serve` then refuses to start, so the machine runs no session VMs at
all, not even the way it did before the join:

```
host serve: this machine's join turned team sessions on, in /var/lib/aether/host/link.json, and pinned no team and placement key: join a server that shows both
```

Join again with `--team-sessions=false`, as shown further down, to go
back.

```sh
sudo CLOUDFIELD_WORKER_PREVIEW=1 cfd-server host join server.example:2222 --team-sessions
```

Against a server that shows both, the join prints:

```
this machine keeps the session VMs of team tlocal apart from any other team's: their files are in /var/lib/aether/teams/tlocal and their units in the slice aether-t-tlocal.slice
```

The join writes `"team_sessions": true` to `<data-dir>/host/link.json`.
From then on `host serve`:

- puts each of the team's VMs in `<data-dir>/teams/<team>/vm/<session>`,
  its record beside it, and the record of the server's calls in
  `<data-dir>/teams/<team>/host/journal.jsonl`;
- runs each VM's unit, `aether-vm-<team>-<session>.service`, in
  `aether-t-<team>.slice`, which is inside `aether.slice`: a freeze of the
  machine's VMs still stops them;
- answers the server's calls for the pinned team only, and takes the team
  from the link a call came on, never from the call;
- acts on a call only for the VM generation the call names, and lists the
  names of a VM's secret variables without their values;
- keeps those values on the VM's own data disk, `data.img` in its folder,
  after the end of the disk's filesystem. The VM's record holds the names
  and a digest of what was written, and a start whose disk no longer
  matches the digest fails with
  `vm runtime: VM <team>-<session>: its data disk no longer holds the values of <names> as they were written when it was made`.
  End the session and start it again to write them anew;
- makes a VM only on the filesystem that holds the data directory. It
  does not start when `<data-dir>/vm` or `<data-dir>/teams` is on another
  one.

Check the result. The link file is readable by root only:

```sh
sudo grep team_sessions /var/lib/aether/host/link.json
systemctl status aether-host.service
```

A later join without the flag keeps the choice. To turn it off, end the
team's sessions from the server, then join again with
`--team-sessions=false`:

```sh
sudo CLOUDFIELD_WORKER_PREVIEW=1 cfd-server host join server.example:2222 --team-sessions=false
```

```
--team-sessions=false: this machine no longer keeps teams apart; what it kept of their calls stays in /var/lib/aether/teams
```

A join that would change the choice while the machine still holds session
VMs kept the other way is refused before it uses the join code, and names
them:

```
--team-sessions=false: this machine still holds session VMs of its teams (tlocal-run-a): end them from the server first
--team-sessions: this machine still holds session VMs of no team (run-b): end them from the server first
```

`host serve` refuses to start in the same two cases, so no VM is left
where no call reaches it.

## Check a machine

`host selftest` reads the settings that decide whether a machine is fit
to run session VMs, and prints each with what it read:

```sh
sudo CLOUDFIELD_WORKER_PREVIEW=1 cfd-server host selftest --profile shared
```

```text
ok    hyperthreading         hyperthreading is off
ok    nested-virtualization  neither kvm_intel nor kvm_amd is loaded
ok    page-merging           this kernel has no page merging
FAIL  swap                   swap is on (/swapfile) and must be off
ok    mitigations            the kernel command line turns no mitigation off
```

It exits 1 when a line says `FAIL`. `--profile` says what the machine is
for, and so which lines can fail:

- `own`, the default: every session on the machine is your own team's.
  The host settings are reported as `warn` and never fail; KVM and the
  clock can.
- `shared`: the machine runs session VMs of teams that must not reach
  each other. Every line can fail.
- `control`: the machine runs the servers that other machines work for.
  It is held to the same lines as `shared`.

| Check | Passes when | Read from |
| --- | --- | --- |
| `hyperthreading` | simultaneous multithreading is off | `/sys/devices/system/cpu/smt/active` |
| `nested-virtualization` | the loaded KVM module does not offer it to guests | `/sys/module/kvm_intel/parameters/nested`, `/sys/module/kvm_amd/parameters/nested` |
| `page-merging` | kernel same-page merging is not running | `/sys/kernel/mm/ksm/run` |
| `swap` | no swap is on | `/proc/swaps` |
| `mitigations` | the kernel command line turns no CPU mitigation off | `/proc/cmdline` |
| `microcode` | every processor's microcode is at or above the minimum for its model | `/proc/cpuinfo` |
| `disk-encryption` | the filesystem that holds the session VMs (`<data-dir>/vm`, or the data directory before that exists) is on an encrypted block device | `/sys/dev/block/<device>/dm/uuid`, then the devices under it |
| `kvm` | `/dev/kvm` opens | `/dev/kvm` |
| `clock` | the kernel says a time service has set the clock | `adjtimex` |

The microcode minimums come from the fleet service a machine joined
([below](#join-a-fleet-service)). A machine that joined none has no list,
so `microcode` fails under `shared` and `control`: a CPU that is not in
the list never passes.

## Drain a machine

Drain a host before you take it down:

```sh
sudo CLOUDFIELD_WORKER_PREVIEW=1 cfd-server host drain
```

It writes `<data-dir>/host/drain.json`. From then on the host refuses the
`admit` call that precedes every new session VM, and the `create` of a
start it admitted earlier, with `this machine has been draining since
<time> and takes no new session VM`. The VMs already on it are untouched:
each leaves when the primary stops and destroys it. A VM that was being
made when the drain began is finished and counts as on the machine from
then on.
`host status` counts them:

```text
drain: draining since 2026-12-18 09:00:00 UTC, 2 session VMs left
```

`host drain --cancel` removes the mark, and the host takes new session VMs
again.

## Join a fleet service

A **fleet service** admits machines to a pool of **workers**, machines
that run session VMs for more than one Cloudfield server. This repository
holds the worker's side only: the commands below and the calls they make.
A worker dials out to the service over HTTPS and listens on nothing. In
this release a worker joins, tests itself, reports and drains; it runs no
session VM yet.

A machine joins one server or one fleet, never both; each join refuses a
data directory the other wrote.

1. Write the service's address and key to a file, such as
   `/etc/cloudfield/fleet.json`:

   ```json
   {
     "url": "https://fleet.example:8443",
     "pin": "sha256:<unpadded base64url SHA-256 of the service's public key>"
   }
   ```

   `pin` is the SHA-256 of the SubjectPublicKeyInfo of the service's own
   TLS certificate. The worker accepts that key and no other: certificate
   authorities, the certificate's names and redirects play no part.

2. Join with a token the service's operator gave you:

   ```sh
   sudo CLOUDFIELD_WORKER_PREVIEW=1 cfd-server host join --fleet /etc/cloudfield/fleet.json --token-file /run/cloudfield/join-token
   ```

   Without `--token-file` the command asks for the token with input
   hidden, or reads it from stdin. The token is never an argument. Where
   the file holds `"identity": "aws"`, the machine presents the identity
   document EC2 signs for the instance instead, read from the instance
   metadata service, and takes no token; a join by cloud-init then needs
   no secret at all.

   The command signs the request with this machine's key at
   `<data-dir>/ssh/host_ed25519_key`, creating it first. The service
   answers with the worker's id, its **cell** (the pool the service put
   it in), the operator's signing keys, a certificate for this machine's
   key and the settings the machine is held to. The command checks every signature, writes them to
   `<data-dir>/host/fleet.json` (mode `0600`), and installs and restarts
   `aether-host.service`; `--no-service` leaves that to you.

   The service decides how long a token works and how often. If the
   service answered and this machine cannot accept the answer, the
   command says the token or identity is spent: ask for a new one. If no
   answer arrives, or the service answers HTTP 503, the command sends
   the join again every 5 seconds for 2 minutes, with the same key and
   the same token or identity. Any other refusal ends it at once.

3. Read the result:

   ```sh
   sudo cfd-server host status
   ```

   ```text
   fleet: https://fleet.example:8443, worker worker-1, cell cell-1
   state: refused (controller_rtt), reported 2026-12-18 09:00:15 UTC
     controller_rtt: the round trip to 192.0.2.10:8443 is 11 ms, over the limit of 3 ms
   ```

   It exits 0 when the service took a report within the last minute, and
   3 when not.

### What a worker reports

`host serve` tests the machine and sends the service a signed report
when it starts, whenever the state changes, and every 15 seconds. A report
holds the state, one reason code, the machine's CPU count, memory and
data disk (the filesystem that holds the session VMs), the measured
round trip, the SHA-256 of the running binary and the number of session
VMs. The text of a failed check stays on the
machine, in `<data-dir>/host/fleet-status.json`, which `host status`
prints.

| State | Meaning |
| --- | --- |
| `testing` | `host serve` has started and has not finished the checks |
| `ready` | every check passed |
| `refused` | a check failed; the reason names the first |
| `draining` | the machine takes no new session VM and still holds some (`sessions_active`), or holds none and cannot show that each one it held was released (`receipt_missing`) |
| `drained` | the machine is draining, holds none, and has never taken a VM call |

The checks are those of [`host selftest`](#check-a-machine) under the
profile the service set, and two more:

- `build`: the SHA-256 of the running binary is the one the service
  expects. It is read from the running process, so after an update that
  has not restarted `host serve` it is still the old build's.
- `controller_rtt`: the round trip to each machine the service names is
  at most 3 ms. The worker makes 60 TCP connections to each and takes the
  median, rounded up to the microsecond; the slowest target counts. The
  service can lower the limit and cannot raise it. A target that does not answer is
  `controller_unreachable`. A passing measurement is repeated every 5
  minutes, a failing one with every report.

On a joined worker `host selftest` takes no `--profile` and runs all of
these.

The service renews the machine's certificate in its replies, and can
send the operator's newer signing keys and the cell's deny list: the
workers, servers and teams the cell no longer trusts. The worker keeps
the newest list in `<data-dir>/host/fleet.json`. Each report names the
last reply the worker applied in full; a reply with a document it cannot
check, or of a kind it does not read, is not applied in full, and `host
status` prints why:

```text
the fleet service took the last report, and this machine did not apply its reply: <error>
```

A report the service denies is retried 5 minutes later; one it could not
take is retried at the next interval.

### A drain the service orders

A reply can carry a drain order, signed by the operator's key for this
worker. The worker marks itself draining as `host drain` does, with the
order's id and deadline, and reports `draining` at once. It reports
`drained` when no session VM directory is left under `<data-dir>/vm` and
`<data-dir>/host/journal.jsonl`, the record of VM calls, does not exist.
A machine that has taken a VM call stays `draining` with `receipt_missing`:
this release cannot check that each VM's work was received elsewhere
before the VM left. It destroys nothing itself and never removes itself
from the pool. An order past its
dates starts no drain; the order a worker already serves can be sent
again at any time and changes nothing.

`host drain` starts the same drain on the machine. `host drain --cancel`
ends only a drain started there that no order has taken over: for an
ordered one it answers `the fleet ordered this drain, and only the fleet
ends it`.

## What a host is not

- It is not a member and signs in as none: a host's key under any other SSH
  user name is refused, and the user names `host` and `host-join:<code>`
  never reach member sign-in.
- It reaches only the calls above. It cannot open a terminal, push to a
  workspace, read sessions or call any dashboard method.
- One key is one host. A key that already signs in a member or a device
  cannot join.
- A removed host keeps its row on the primary, so its key is refused for
  good. A host removed while connected is disconnected within a few
  seconds.

[security.md](security.md#hosts) lists what a joined host can and cannot do.
