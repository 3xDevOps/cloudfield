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
