# The worker link

A worker is a machine that runs VMs for a Cloudfield controller. The worker
dials the controller, never the other way, and keeps that connection: the
link. Package `link/v1` holds the link's messages and names, and package
`worker/v1` the calls a controller makes over it for a bare VM.

## The connection

The worker opens an SSH connection to the controller as user `host`, with
the key it joined with, and checks the controller's host key against the one
it pinned at the join. Every channel below is on that connection and carries
gRPC over HTTP/2 with no further security: the SSH connection is the
security.

| SSH channel type | Opened by | Who answers calls on it |
| --- | --- | --- |
| `cloudfield-host-up@1` | Worker | Controller |
| `cloudfield-host-down@1` | Worker, after `Hello`, once its mode is past `joined` | Worker |

## Calls the controller answers

The gRPC service is `cloudfield.host.v1.Primary`.

| Method | When | Messages |
| --- | --- | --- |
| `Hello` | First, on every connection | `HelloRequest`, `HelloReply` |
| `Heartbeat` | Every 2 s | `HeartbeatRequest`, `HeartbeatReply` |
| `Report` | Every 5 s and on change | `MachineReport`, `ReportReply` |

`Hello` carries the link version the worker speaks and the oldest it
accepts. A controller that cannot speak to it answers `FAILED_PRECONDITION`
with the text to show. The reply gives the worker the id the controller
knows it by, the controller's own id, and the worker's mode. It also carries
the controller's `team`, the public half of its `placement_key` and its
`epoch` ([Pinning](#pinning)).

| Mode | Meaning |
| --- | --- |
| `joined` | Known, not yet named by an admin. The controller calls nothing |
| `named` | Named. The controller may call it |
| `on` | The controller places work on it |
| `off` | The controller places no new work on it |

The link is up, on the worker's clock, while a heartbeat was answered within
the reply's `grace_seconds`, 30. A worker whose link is down freezes its VMs.

## Pinning

A worker joins a controller once, with a join code, and pins what the
controller showed it then: its host key, and from the `Hello` of the join
its `team` and `placement_key`. It takes neither from any later `Hello`. A
later join that shows another team or key is refused and the pinned record
stays as it was.

`epoch` is a number the controller raises when it is restored or replaced.
A worker that pinned a key keeps the highest it has seen, from its join on
and across restarts. It ends a link, before it uses it for anything else,
whose `Hello` showed a lower one or none, and refuses a join that does. A
link that is up ends once the worker has seen a higher epoch than its
`Hello` showed: the worker then answers each call on it with
`FAILED_PRECONDITION` and sends no more heartbeats.

A controller that signs no placement grants sends no team, key or epoch.
A worker pins nothing from it and serves it no call of `worker/v1`.

## Calls the worker answers

On `cloudfield-host-down@1` the worker serves `cloudfield.host.v1.Host`, of
which this module describes one method, and the two services of `worker/v1`
when bare VMs are enabled on it.

`Group` (`GroupRequest`, `GroupReply`) freezes, thaws or reads the group of
every VM on the worker, by `action`: `freeze`, `thaw` or `state`. A worker
starts with the group frozen. No VM boots until the controller thaws it, so
a controller sends `thaw` after each `Hello` before it creates anything.

## VMs

Service `cloudfield.wire.worker.v1.VMs` makes, lists and ends VMs that are
no session. The only kind is `KIND_BARE`: an image and the processes its
caller starts. A bare VM has no home, agent, login, socket, network or disk
beyond its own root.

No request names a team. The worker takes the team, and the controller, from
the link a call arrived on, and answers for another team's VM as for one
that does not exist.

| Method | What it does |
| --- | --- |
| `Describe` | The versions the worker speaks, the pinned team, the kinds it serves and the longest lifetime it gives |
| `Create` | Makes the VM and boots it |
| `End` | Stops the VM of one generation and removes everything the worker kept for it. Ending a VM that does not exist succeeds |
| `List` | The link's team's VMs |

### Create

A create carries:

- `vm_id`, chosen by the caller: 1 to 32 of `0-9 a-z`.
- `spec`: the kind, the image as `name@sha256:<64 hex digits>`, CPU in
  thousandths, memory in bytes and a lifetime in seconds, from 1 to 86400.
  An image named by tag alone is refused.
- `grant`: a [placement grant](signed-documents.md#the-placement-grant) for
  this worker, the pinned team, the link's controller at the epoch its
  `Hello` showed, `session` equal to `vm_id`, `kind` `bare`, a shape that
  covers the spec and an `end_by` not before the lifetime's end, counted
  from the call.

The answer's VM carries the grant's `generation`. Every later call on a
process in the VM names it.

The lifetime runs from the VM's boot. The worker ends the VM when it has
passed, or at the grant's `end_by` if that is sooner, whether or not the
link is up. The answer's `ends_at_unix` is that time, and a restart of the
worker never moves it.

| Answer | When |
| --- | --- |
| The VM, `repeat` unset | Made and booted |
| The VM, `repeat` set | The same `vm_id`, spec and grant as an earlier create whose VM exists |
| `INVALID_ARGUMENT` | A malformed id or spec, or a field the worker does not know |
| `PERMISSION_DENIED` | No grant, a grant that does not cover the create, or a used grant with any other request |
| `ALREADY_EXISTS` | The `vm_id` exists and the grant is not the one that made it |
| `RESOURCE_EXHAUSTED` | The worker has no room |

### End

An end carries the `vm_id` and the `generation` of the VM to end, which the
create's answer gave and the grant named.

| Answer | When |
| --- | --- |
| `existed` set | The VM of that generation was there and is gone |
| `existed` unset | No VM has the id, or the VM that has it is of another generation, which stays as it is |
| `INVALID_ARGUMENT` | A malformed id, a generation below 1, or a field the worker does not know |

No generation stands for every one. A controller that ended a VM, made a
new one under the same id and then repeats the end it got no answer to
ends nothing: the repeat names the generation that is gone.

## Across a cut link

Nothing a caller started is lost when the link drops. The VM keeps running
until its lifetime ends, its processes keep running, and their output stays
in the VM. After the worker dials again, the controller repeats any call it
got no answer to: `Create`, `End` and `Start` answer a repeat from what was
done, and `Read` continues from the offset the caller last had
([guest-calls.md](guest-calls.md)).
