# The certified worker link

A certified worker is a machine that runs session VMs for a controller
without a host record on it. It proves who it is with a machine
certificate, and the controller proves its team with a team certificate.
This page records what crosses that link. [The worker link](../wire/docs/worker-link.md)
describes the link of a joined host, which is unchanged.

The path is off by default. A controller takes a certified worker only
when `sshd.Config.WorkerAdmit` is set. With it unset the worker's user
name is any other name, and a key no member holds signs in nowhere.

The shared constants and types are in `internal/hostlink/linkwire`. The
controller's end is `internal/sshd` and `internal/sshd/workerlink`, and
the worker's end is `internal/hostlink/teamend`.

## Admission

The worker dials the controller, never the other way.

1. The worker opens an SSH connection as user `cloudfield-worker` with the
   Ed25519 key its machine certificate names. It accepts any Ed25519 host
   key at this point and keeps it.
2. The worker opens one channel of type `cloudfield-worker-admit@1`. Its
   payload is a JSON claim of at most 16 KiB: `certificate`, `ref`,
   `epoch`, `seq` and `withdrawn`. A claim with any other field is
   refused.
3. The controller hands the hook the key the handshake verified and the
   claim. It never takes a key from the claim.
4. On a refusal the controller rejects the channel with a fixed text and
   ends the connection. The hook's reason stays in the controller's log.
5. On admission the controller accepts the channel and writes its team
   certificate as one frame.
6. The worker checks that certificate against the host key it kept. If it
   does not hold, the worker ends the connection.

Until step 5 the controller refuses every other channel. Until step 6 the
worker refuses every stream the controller opens.

A frame is JSON of at most 64 KiB behind its length as four bytes,
big-endian.

## Versions and builds

The link carries no version number. Every channel type has its version
in its name. A change that an older end could not follow gets a new
name, such as `cloudfield-worker-admit@2`. A controller that does not
know the name of an admission refuses the channel and ends the
connection, and the worker reports the refusal.

The link carries no build either. The fleet's settings name the binary a
worker must run, and the worker's own self-test holds its running binary
to that. Until the self-test passes, the worker refuses every create,
first boot and stage. It still answers for the VMs a controller already
has on it. A controller is told nothing of a worker's build.

## Channels after admission

| SSH channel type | Opened by | What it carries |
| --- | --- | --- |
| `cloudfield-host-up@1` | Worker, once | `Heartbeat` of `cloudfield.host.v1.Primary`. `Hello` and `Report` are unimplemented |
| `cloudfield-host-down@1` | Worker, once | The worker serves `cloudfield.host.v1.Host` |
| `cloudfield-host-guest@1` | Controller | One stream, told apart by its payload |

The worker sends a heartbeat every 2 s and ends the link after 30 s with
none answered. The controller ends a connection after 30 s with no
heartbeat. The worker freezes a team's VMs through its fence, not through
this page's messages.

A stream that a VM opens itself (`cloudfield-host-stream@1`) goes to
`sshd.Config.WorkerStreams` once the connection is admitted, and is
refused while that is unset. The controller carries it only on the
worker's current admitted link, for a session it routed to that worker at
that generation, and refuses any other as `no such session`.

## Calls on the down channel

No request names a team. The worker takes the team and the controller
from the link the call arrived on.

`Host.Call` carries two kinds of call beside the ordinary ones, marked by
gRPC metadata:

| Metadata key | Value | The call is |
| --- | --- | --- |
| `cloudfield-create-statement` | The signed create statement, once | A create under the team's serve order |
| `cloudfield-first-boot` | `1`, once | The first boot of the VM that create made |

A call with both keys, or with either more than once, is answered
`INVALID_ARGUMENT`. A call with neither is a call on a VM the controller
already has on the worker.

### A sign-in's VM

A sign-in runs in a VM of its own, with the member's sign-in home and no
checkout, state disk or socket. Its statement has the kind `sign-in`, a
name of 32 characters of `0-9` and `a-z`, and an end at most 35 minutes
after it was issued. The worker takes the same create and first boot for
it as for a session, under the same limits.

No release removes it. The controller sends an ordinary `Host.Call` with
the operation `destroy`, which the worker takes for a sign-in alone. It
answers `done` once the VM, its streams and its record are gone. For a
name it has no record of, it first writes the name down as spent, so a
create that arrives later makes nothing. Any other answer, such as an
older worker's `refused`, means that the VM may still exist.

`server.WorkerSessions.SignIns` has a controller run its members'
sign-ins this way. It is off by default, and no server option sets it yet.
The controller writes each attempt down under `workers/sign-ins` before it
asks for a worker, and forgets it only on the worker's `done`.

Once a sign-in's end has come, the worker removes it by itself, with or
without a link.

## Guest streams

| Payload | Stream |
| --- | --- |
| `{"stage":1}` | Stages a session's disks |
| `{"release":1}` | Carries one release |
| `{"admission":1,"run":…,"generation":…}` | Asks for the admission of a generation |
| `{"export":1,…}` | Asks for an export of a session's disks |
| `{"run_id":…,"generation":…,"port":…}` | Connects to a port in the controller's own VM |

### Stage

The controller writes a JSON header of at most 4096 bytes behind its
length, then the bytes of each image in the order below. The header
names `op`, `run`, `generation`, `create`, `checkout`,
and for each image its `size` and SHA-256 `digest`.

| `op` | Images |
| --- | --- |
| `stage` | The state disk, and a parked checkout with the pack of its base commit or neither |
| `fresh` | The pack alone |
| `environment` | A raw base image, then a raw program disk |
| `discard` | None |

For `environment`, the header also names the `member` and published
`version`. The controller waits for `ready` before sending either disk.
Only a shared worker configured with a program mount point can accept
the pair, after it holds the checkout for that create. Each raw disk
is at most 64 GiB. The worker checks both lengths and digests before
acknowledging the transfer and commits the pair together. A retry must
match the stored selection. At create the worker checks that the same
read-only files are still in place. The guest must mount the program
read-only before starting.

The raw image carries no process defaults. Before selection the
controller reads the verified environment and working directory for
that publication and applies the session's overrides. The reserved VM
spec includes the resulting settings.

A shared worker can answer `refused` before reading any image bytes if
the header, session or disk reservation check fails. Before answering
`ok`, it checks the state disk and parked checkout, if present, and
holds them in temporary files. It stores packs by commit for the team.
If it already has a pack for that commit, it skips the incoming copy.
It checks the stored pack against the checkout's digest at unpack time.

The controller sends the line `commit` only after `ok`. If the stream
ends before `commit`, the worker removes the temporary files and keeps
the pack. It applies no step. After `commit` the worker answers `ok`
once it has applied the step for that exact session, generation and
create, or `refused` if it rejects the step.

From a server to a machine joined to it the header also has `blocks`, and
the state disk and the parked checkout come in blocks of that size, as
[an export's](#export) do. The controller names no block the machine has,
so byte 1 does not occur. The digest of each whole disk is checked as
before. A shared worker refuses a header with `blocks`, and its controller
sends none.

A discard removes only what was staged. The worker refuses it for
anything bound to a VM, made into one, or in a state it cannot read.

### Export

The payload names `run`, `generation`, `create`, `epoch`, `kind` and
optionally `finish`, in at most 512 bytes. The worker answers a JSON
header of at most 4096 bytes behind its length, or ends the stream, which
is its refusal. The controller checks every size in the header before it
asks for a byte. It then writes JSON lines: `{"body":true}` asks for the
state disk and then the checkout, and `{"ok":true}` or `{"error":…}` ends
the export. The worker answers an `ok` with the one byte `0x06`.

Between a server and a machine joined to it the header also has `blocks`,
the size of the blocks the worker can send the disks in. The controller
asks with `{"blocks":true,"have":N}` in place of `body`, then N digests of
32 bytes: the blocks it keeps of the state disk, in order, all zero for one
it lacks. The worker answers the state disk and then the checkout, with one
byte before each block:

| Byte | The block |
| --- | --- |
| 1 | Is the one the controller named at that place |
| 2 | Is all zero |
| 3 | Follows |
| 4 | Follows as one zstd frame, behind its length as four bytes, big-endian |

The controller refuses a 1 where it named none, and a frame that is not
shorter than its block or does not unpack to exactly it. It checks the
digest of each whole disk as for a body. A shared worker offers no blocks,
and its controller asks for none.

A state disk is at most 1 GiB and a checkout at most 128 GiB.

### Release

The controller writes the operation as one frame. The worker answers one
frame: `{"confirmation":…}` or `{"refused":true}`. A refusal means the
worker still accounts for the VM. Any other end leaves the release
unknown, and the controller sends the same operation again.

### Admission of a generation

The worker answers the admission as one frame, or refuses the stream for
a session the link does not hold at that generation.

### A port in a VM

A stream to the git port is answered through a relay that knows the
session by its own ID and gives the guest the worker's own key for its
checkout. That key never crosses the link. The relay carries the Git
service of a session with one checkout. `Cut`, `Park` and `Switch` are
unimplemented.

A stream to any other port connects to that port in the VM, for a session
the worker records as the link's controller's at that generation.

### Commands and recovery

The server starts the agent, terminals and one-off commands through the
VM helper. Each stream belongs to one session, worker and VM generation.
A client of a replaced VM cannot open a stream to its replacement.

The worker lists a secret by name. The server keeps its value in memory.
After a restart or move, a new managed command that needs a missing value fails
and names the variable. The server can still recover or stop a running
command.

A lost link leaves the agent running. The server retries the connection
before deciding whether to start another agent. After a restart, it
checks the worker's record of the VM and the state of its agent. Retries
start one second apart and back off to 30 seconds. A sleeping session
stays asleep. If its VM is running, the server pauses it again.

Recovery skips sessions in the middle of launch, handover or shutdown,
and sessions whose VM ended while the server was down.

## Changing a controller key or epoch

This is an operator action. The worker never rotates a controller key
on its own. Before a planned change, stop new placements for the team,
drain its workers and use the existing controller to stop and release
each session. Check the release receipts and the worker inventory before
withdrawing the old assignment. Keep the old controller available until
those checks agree.

A controller that keeps its key can recover its own sessions after an
epoch change. A different key cannot take them over. The worker keeps the
team frozen while it holds a displaced VM. Leave the capacity charged
even if a link ends, a report goes missing or the VM has never booted.

### Retire one held VM

This procedure needs an operator service that accepts held snapshots and
issues signed machine orders. There is no local command that grants that
authority. Without that service, leave the team held.

1. Count the records in the worker's fresh held snapshot. List the worker,
   team, session, generation, create ID and `held_since` when known.
   `held_since` records when the team's epoch first exceeded this
   generation's admission epoch. It can predate the current hold.
   A null value means the time is unknown. Treat a missing snapshot as
   unknown. Keep controller keys out of the operator view.
2. Match one record to the intended session. Confirm the worker has
   acknowledged the exact withdrawal at the current epoch. Check that
   the team is frozen and disconnected, the VM is stopped and its
   capacity is counted. Stop if any evidence is missing or the current
   controller can still manage the VM.
3. Request one `retire-held-vm` order for that worker, team, session,
   generation and create ID. Check the authenticated actor and order ID
   against the worker's `host/retired-held.jsonl` under its data directory.
   The worker moves the VM and disks into quarantine. It deletes neither.
4. Check for a `retired` outcome, the ended generation in inventory and
   the change in the worker's accounts. A report acknowledgement alone
   proves none of these. For `retired, still counted`, keep the capacity
   charged until the accounts agree.

If the result is unclear, check the audit and the worker first. While
the order is still valid, an operator can repeat the same selection with
fresh evidence for the identical order. Repeating a completed order does
not move another VM. Never issue a replacement to extend a deadline.

On restart the worker checks a bound operation once before links open.
It can finish after expiry only if the signed order still verifies and
the worker proves that the same VM already moved to its quarantine.
A claim alone is insufficient. A missing or conflicting record leaves
the team held. Never remove a binding or edit the journal to unblock it.
