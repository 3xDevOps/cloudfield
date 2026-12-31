# The worker link

A worker is a machine that runs VMs for a Cloudfield controller. The worker
dials the controller, never the other way, and keeps that connection: the
link. Package `link/v1` holds the link's messages and names, and package
`worker/v1` the calls a controller makes over it for a bare VM.

## The connection

On first setup the worker creates a key and derives the SSH username and
server ID from the join code. The controller registers the key during SSH
authentication. On later connections the worker signs in as `host` with
that key.
It checks the controller host key against the pinned server ID. The first
two channels below run gRPC over HTTP/2 on the control connection.

| SSH channel type | Opened by | Who answers calls on it |
| --- | --- | --- |
| `cloudfield-host-up@1` | Worker | Controller |
| `cloudfield-host-down@1` | Worker with calls to serve, after `Hello` and once its mode is past `joined` | Worker |
| `cloudfield-host-bulk@1` | Reference worker on a second SSH connection after `Hello` | No calls yet |

The controller must accept the bulk channel on a separate connection
authenticated with the same join key. If it refuses, the worker drops the
link. The worker probes the connection with the SSH global request
`keepalive@cloudfield`. Even a refusal counts as a reply to the probe.

## Calls the controller answers

The gRPC service is `cloudfield.host.v1.Primary`.

| Method | When | Messages |
| --- | --- | --- |
| `Hello` | First, on every control connection | `HelloRequest`, `HelloReply` |
| `Heartbeat` | Every 2 s unless one is outstanding | `HeartbeatRequest`, `HeartbeatReply` |
| `Report` | On connection, then every 5 s unless still reporting | `MachineReport`, `ReportReply` |

`Hello` carries the link version the worker speaks and the oldest it
accepts. A controller that cannot speak to it answers `FAILED_PRECONDITION`
with the text to show. The reply gives the worker the id the controller
knows it by, the controller's own id and the worker's mode. A controller
that signs grants also supplies `team`, `placement_key` (the public
key for placement signatures) and `epoch` ([Pinning](#pinning)).
The SSH controller in `internal/sshd` omits all three. It does not
place bare VMs.

| Mode | Meaning |
| --- | --- |
| `joined` | Joined but not enabled for calls |
| `named` | Callable. Takes a new session only when explicitly selected |
| `on` | The controller places work on it |
| `off` | The controller places no new work on it |

The reference worker uses a local 30 s heartbeat timeout, matching
`grace_seconds`. Loss of either the control or bulk SSH connection also
ends the link. Link loss clears thaw permission.

## Pinning

A join code pins the controller's server ID for host key checks. For a
grant-signing controller, pin `team` and `placement_key` from the join's
`Hello`. Ignore these fields on ordinary reconnects. After pinning, refuse
any later join that changes or omits either value. Keep both pins.

`epoch` is a number the controller raises when it is restored or replaced.
A worker that pinned a key keeps the highest it has seen, from its join on
and across restarts. It ends a link, before it uses it for anything else,
whose `Hello` showed a lower one or none, and refuses a join that does. A
link that is up ends once the worker has seen a higher epoch than its
`Hello` showed: the worker then answers each call on it with
`FAILED_PRECONDITION` and sends no more heartbeats.

A controller that signs no placement grants sends no team, key or epoch.
A first join without these fields sets no placement pin and enables no `worker/v1` calls.

## Calls the worker answers

Only a worker with calls to serve opens `cloudfield-host-down@1`. On it
the worker serves `cloudfield.host.v1.Host`, of
which this module describes one method, and the two services of `worker/v1`
when bare VMs are enabled and the join recorded a host ID and placement pin.

`Group` (`GroupRequest`, `GroupReply`) freezes, thaws or reads the group of
every VM on the worker, by `action`: `freeze`, `thaw` or `state`. A worker
starts by freezing the group. If it cannot confirm the freeze, it may
connect with the network fenced. Send `thaw` on the new down channel
before creating VMs.

## VMs

Service `cloudfield.wire.worker.v1.VMs` makes, lists and ends VMs that are
no session. The only kind is `KIND_BARE`: an image and the processes its
caller starts. The worker provides no session home, agent, login,
session sockets, network or extra data disk.

No request names a team. The worker takes the team, and the controller, from
the link a call arrived on, and answers for another team's VM as for one
that does not exist.

| Method | What it does |
| --- | --- |
| `Describe` | The versions the worker speaks, the pinned team, the kinds it serves and the longest lifetime it gives |
| `Create` | Makes the VM and boots it |
| `End` | Removes the matching VM but keeps replay protection. A missing VM succeeds |
| `List` | The link's team's VMs |

### Create

A create carries:

- `vm_id`, chosen by the caller: 1 to 32 of `0-9 a-z`.
- `spec`: the kind, the image as `name@sha256:<64 lowercase hex digits>`, CPU in
  thousandths, memory in bytes and a lifetime in seconds, from 1 to 86400.
  An image named by tag alone is refused.
- `grant`: a [placement grant](signed-documents.md#the-placement-grant) for
  this worker, the pinned team, the link's controller at the epoch its
  `Hello` showed, `session` equal to `vm_id`, `kind` `bare`, a shape that
  covers the spec and an `end_by` no earlier than the lifetime's end,
  counted from the call. A new create needs a `generation` above every
  previous generation for this `vm_id`. The reference bare worker
  requires both `cell` and `class` to be empty.

The answer's VM carries the grant's `generation`. Every later call on a
process in the VM names it.

The lifetime runs from the VM's boot. The worker ends the VM when it has
passed, or at the grant's `end_by` if that is sooner, whether or not the
link is up. The answer's `ends_at_unix` is that time, and a restart of the
worker never moves it.

| Answer | When |
| --- | --- |
| The VM, `repeat` unset | Made and booted |
| The VM, `repeat` set | Identical request with the original created entry still in the journal |
| `INVALID_ARGUMENT` | A malformed id or spec, or a field the worker does not know |
| `PERMISSION_DENIED` | Missing or invalid grant, reuse for a different request, or a spent grant after a failed create or ended VM |
| `FAILED_PRECONDITION` | Missing or stale link epoch, or the worker cannot admit creates before thaw |
| `UNAVAILABLE` | VM creation failed after the grant was spent |
| `ALREADY_EXISTS` | The ID is occupied and a different grant passed validation, including the generation check |
| `RESOURCE_EXHAUSTED` | The worker has no room |

### End

An end carries the `vm_id` and the `generation` of the VM to end, which the
create's answer gave and the grant named.

| Answer | When |
| --- | --- |
| `existed` set | The VM of that generation was there and is gone |
| `existed` unset | No VM has the id, or the VM that has it is of another generation, which stays as it is |
| `INVALID_ARGUMENT` | A malformed id, a generation below 1, or a field the worker does not know |
| `FAILED_PRECONDITION` | Missing or stale link epoch |
| `UNAVAILABLE` | VM removal failed |

No generation stands for every one. A controller that ended a VM, made a
new one under the same id and then repeats the end it got no answer to
ends nothing: the repeat names the generation that is gone.

## Across a cut link

Link loss alone does not delete a running VM or its output. If the link
stays down while VMs run, the reference worker's 30 s watchdog expires.
Systemd stops the agent and starts the service that freezes the VMs.
The VM deadline still applies.

After reconnect and thaw, reconcile an unanswered `Create` with `List`.
An exact retry can return `repeat` while the VM's created entry survives.
The reference worker records the grant as spent before trying to boot.
If creation failed after that point, the same request can return
`PERMISSION_DENIED`. For a new create, obtain a new grant and a higher
generation.

Retry `End` with the same generation and `Start` with the same process
ID. Resume `Read` at the saved offset ([guest-calls.md](guest-calls.md)).
Replaying `Write` or `Signal` can deliver it twice.
