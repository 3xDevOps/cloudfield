# Step 1c contract

Decided by the lead on 2026-12-03. The text below this section is the
draft the decisions were taken from; **where a "DECISION FOR THE LEAD"
appears below, the answer is here and this section wins.** A builder who
finds that the code contradicts a decision stops and tells the lead; nobody
picks another option alone.

## The lead's decisions

1. **Who opens which channel.** The host opens one `cloudfield-host-down@1`
   channel on its control connection after `Hello` (mode not `joined`) and
   serves `service Host` on it. The primary opens `cloudfield-host-guest@1`
   streams to a VM; the host opens `cloudfield-host-stream@1` streams that
   come from a VM. This replaces contract-1b's sentence that the host opens
   every stream at the primary's request (one round trip per stream saved;
   both ends are authenticated and each side checks run, generation and
   port).
2. **Boot-time guest calls run on the host, inside `boot`.** The plan's
   wording (the primary makes them through the tunnel) is changed: at least
   four round trips per launch for no gain in trust, since the host owns
   the VM. The spike measured the launch this way.
3. **Routing key:** the runtime id stays `vm-<run>`; the remote engine is
   chosen by a lookup of `runs.machine` through an interface the scheduler
   passes in.
4. **A freeze during an engine operation:** the host fences the VMs'
   network at once and freezes the group when the operation ends (bounded
   by the operation's own timer). No engine timer change.
5. **The guard for a host is in 1c**, as its own pull request G1 after R1:
   the primary's memory guard reads the host's report and saves VMs there
   by `save` calls; a wake checks the group's state first. A member
   withdrawing their home switch saves their sessions there through the
   same path; until G1, L1 refuses the launch and the wake.
6. **The checkout's first contents go on the bulk connection**; later
   fetches use the guest git service through the tunnel, as today.
7. **A login shared by two VMs: no worse than one machine today.** No limit
   per login across machines is built. Lock calls in the home file service
   (#1493) are a pull request of the home stream (H3) if they fit about 400
   lines, else an issue for after phase 1; either way local and far homes
   get the same service.
8. **The exec trampoline fix applies to every VM** (one code path), with a
   test on a local home.
9. **Egress:** the host blocks new connections of every VM once the link
   has been down longer than the proxy's recheck interval (10 s); the
   primary pushes every list again on `HostUp` before the thaw.
10. **Fork carries a commit per extra repository** (`FromCommits`).
11. Terminal reads on a tunnel ask for up to 1 MiB (remote only);
    `run.launch` with `wait` and a named machine is refused in 1c with the
    proposed text; `host_ops` rows are pruned by age (30 days for answered
    rows, open rows kept).

12. **Home request ids (changed 2026-12-03 on the home stream's finding).**
    The service refuses only a repeat that this service instance could
    have run: it records, per guest boot, the lowest operation number seen
    as a first attempt; a repeat below it (or before any first attempt)
    runs as today; at or above it with no kept result it fails EIO; a
    repeat whose request differs from the kept one fails EIO. Results are
    not kept by time: the guest sends `cloudfield-op-done-below` and the
    service drops results below it and a previous boot's results; hard cap
    65,536 kept results per service. Reason: a local VM's home service is
    new after every sleep and wake, so the draft's rule failed calls main
    re-runs, and a 3-minute timer bounds neither memory nor a long sleep.

13. **A saved environment cannot be launched on a host in 1c** (the net
    and staging stream's finding: a saved environment is a base disk, not
    a Docker image, so the staging of images does not carry it). L1
    refuses with `run.launch: machine %s cannot run saved environment %s
    yet`; sending base disks is an issue for after phase 1. Staged keys:
    `image:<config digest>`, `program:sha256:<disk bytes>`,
    `pack:<base commit id>`.

14. **Changed 2026-12-03 (home stream, after review):** decision 12's
    refusal is narrowed: a repeat with no kept result runs (it never
    reached this service, or reached an earlier one). EIO only for a
    repeat whose request differs from the kept call and for a repeat among
    calls run past the 65,536 bound.
15. **C2, a call left unknown across a primary restart:** the primary
    sends a status-only repeat (the op id alone); the host answers from
    its journal or `refused: the host never received op <id>` and writes
    nothing; the primary records that and the rule per operation continues
    with a new sequence number. While the primary lives it resends the
    whole request. Pruning `host_ops` keeps the newest row per run and
    generation.
16. **R1:** a hold or release about a run the primary has no `host_ops`
    rows for takes its position from `List`'s `VMState.seq` first.
17. **Replies carry no secrets:** `CallReply.state` never carries env,
    user, working_dir or sudo (the primary reads them from `List`), and
    the journal strips state anyway.
18. **Engine split:** E2a (`internal/hostvm`), E2b (`host serve` wiring),
    E2c (admit and reservations). Home: H3a (a renamed-away node answers
    ESTALE) is built; H3b (locks) is a written plan in #1493.

19. **`end` cuts a stuck VM at once (E2d, with the holds):** the engine's
    End kills by `cgroup.kill` first, without the VM lock, then takes the
    lock to record; the runner lets `end`, and only `end`, start while a
    call of the same run is running, after its context was cancelled.
    Every other engine call is bounded at 30 minutes.

20. **An interrupted create after a host-agent restart:** destroy, admit,
    create with a new sequence number (reservations live in the agent's
    memory and do not survive it). H2 is based on main after H1 and needs
    only the port-map path rule from T1; a home unit's memory limit is
    256 MiB.

21. **Home repeats, replacing the "runs" half of 12/14 (the owner's
    liaison, 2026-12-03):** a repeat whose operation id has no kept result
    runs only for an operation that gives the same result run twice (read,
    stat/getattr/lookup/readdir, write at an offset, truncate to a length,
    fsync). It fails with EIO for an exclusive create, an append, a rename,
    an unlink, rmdir, mkdir, link/symlink and anything not on the first
    list. The spike's three replay cases run across a restart of the file
    service against the built code; the result goes into the plan. H1 does
    not merge without it.

22. **The freeze (decision 4), confirmed with two conditions:** the wait
    for a running engine operation is bounded by that operation's own
    timer, a number in the plan and in a test for each of create, boot,
    save and restore; a fence not confirmed within its 5 s is reported by
    the host when the link is back (never a silent state).

23. **The home with no per-login limit (decision 7), confirmed with one
    condition:** before L1 (the first remote launch) merges, the `mkdir`
    lock gate runs on two real machines at the link delays the plan
    allows, enough times to say whether the far home loses updates the
    local one does not; a difference goes to the liaison with numbers
    before 1c merges. #1493 itself is not fixed in this train.

Rule for every pull request, unchanged: a server with no host row behaves
exactly as today, and its recovery does not wait for anything; a test
proves it. Nothing reaches a host until L1. Migration numbers are
re-checked against `main` right before merging.

## Streams and file ownership

| Stream | Pull requests, in order | Owns |
| --- | --- | --- |
| calls | C1, C2, T1 | `hostpb/host.proto`, `hostproto.go`, `store/host_ops.go`, `store/migrate.go`, `internal/hostcall`, `internal/hosttunnel`; after 1b.3 merges also `sshd/host_link.go`, `hostlink/link.go` |
| engine | E1, E2, E3 | `runtime/vm/host.go`, `record.go`, `lifecycle.go`, `engine.go`, `remote.go`, `vm.go`, `exec.go`, `checkout.go`, `internal/hostvm`, `cmd/aether-server/host.go` (after 1b.3 merges) |
| home | H1, H2, H3 | `internal/guest/home`, `guest/helper/process_linux.go`, `internal/hosthome`, the `vm-home` case in `cmd/aether-server/main.go` |
| net and staging | N1, S1 | `egress/pushed.go`, `runtime/vm/network.go`, `internal/hoststage`, `gitengine/vm_stage.go`, `vmimage/import.go` |
| freeze | F1 | `internal/hostfreeze`, `serversetup/hostunit.go`, `cmd/aether-server/host_freeze.go` |
| scheduler | R1, G1, L1, X1 | `scheduler/remote.go`, `acp_driver.go`, `vm_freeze.go`, `sleep.go`, `launch.go`, `lost.go`, `sshd/launch_machine.go`, `hosts_lost.go`, `fork.go`, the wire types, the client commands, `docs/machines.md` |

A stream that needs a line in another stream's file asks that stream's
session by run id and tells the lead only when they disagree.

---

# Step 1c contract — DRAFT (for the lead to decide; nobody builds against this yet)

Drafted 2026-12-03 from `/tmp/mm/seam-1c.md` (code at `origin/main`
`a3e8036d5`, 1b branches, the spike and its prototype). Shape follows
`build-notes/contract-1b.md`. Every "rejected:" line is the alternative and
why. **DECISION FOR THE LEAD** marks a choice I cannot make from the code,
or where the plan, contract-1b and the code disagree. Error texts in
backticks are proposed wording (they do not exist yet); every name of
existing code is real.

Words as 1b: **primary**, **host**, **link**. New: **host call** — one
numbered operation the primary asks a host to do; **generation** — the
number in `runs.vm_generation`, grown each time the primary creates a
session's VM anew; **tunnel stream** — one SSH channel carrying one
connection between a VM port and a socket on the primary.

Rule for every pull request: a server with no host row behaves exactly as
today, and its recovery does not wait for anything. Prove it with a test.
Nothing reaches a host until 1c.9.

## Packages

| Package / file | Holds | PR |
| --- | --- | --- |
| `internal/hostproto/hostpb/host.proto` | `service Host` and every 1c message (all at once, so later PRs never edit it) | C1 |
| `internal/hostproto/hostproto.go` | new channel type names, version stays 1 (nothing older exists) | C1 |
| `internal/store/host_ops.go`, migration v128 | the primary's record of host calls; `BumpVMGeneration`; `DeclareHostLost` | C1 |
| `internal/hostcall` | host: journal + runner (generation/seq rule, kept results); primary: caller (record, send, unknown, per-op rule) | C1, C2 |
| `internal/sshd/host_link.go`, `internal/hostlink/link.go` | accept/open the new channel types and hand them to registered handlers (one owner for both link files) | C2 |
| `internal/hosttunnel` | both ends of tunnel streams; the primary's port map and admission | T1 |
| `internal/runtime/vm/host.go` (new) | the engine's exported host API (the prototype's `Spike`, minus test hooks), `partial` VMs, kill by `cgroup.kill` | E1 |
| `internal/hostvm` | the host's `Host` service over the engine: lifecycle, list, egress lists, holds, group freeze | E2 |
| `internal/runtime/vm/remote.go` (new) | primary: the remote engine behind `vm.Runtime` for runs on a host | E3 |
| `internal/hoststage` | bulk transfers: images, program disks, checkout packs | S1 |
| `internal/egress/pushed.go` (new) | the proxy's run/workspace source from pushed lists | N1 |
| `internal/hostfreeze` | group freeze, timer and hook units, fence, holds file | F1 |
| `internal/hosthome` (new) + `internal/guest/home` | primary's per-VM home unit; request ids and kept results | H1, H2 |
| `internal/scheduler/remote.go` (new) | `HostUp`/`HostDown`, reattach, unreachable state | R1 |
| `internal/sshd/launch_machine.go` (new) | the named-machine checks | L1 |
| `internal/sshd/hosts_lost.go`, `internal/sshd/fork.go` (new) | `host.lost`, `run.fork` | X1 |

## Database (additive)

One migration, v128 (re-check the number against `main` right before
merging; v126 is #1436, v127 is #1437):

```sql
CREATE TABLE host_ops (
  id TEXT PRIMARY KEY,                 -- "op-" + 10 chars, as other ids
  host_id TEXT NOT NULL REFERENCES hosts(id),
  run_id TEXT NOT NULL DEFAULT '',     -- '' for a call about the host
  generation INTEGER NOT NULL DEFAULT 0,
  seq INTEGER NOT NULL DEFAULT 0,      -- per (run_id, generation); 0 for host calls
  op TEXT NOT NULL CHECK (op IN ('admit','create','boot','stop','save','restore','pause','resume','destroy','end','hold','release','egress','thaw','freeze','list','state')),
  state TEXT NOT NULL CHECK (state IN ('sent','done','failed','refused','interrupted','unknown')),
  error TEXT NOT NULL DEFAULT '',
  sent_at INTEGER NOT NULL, answered_at INTEGER);
CREATE INDEX host_ops_run ON host_ops(run_id, generation, seq);
CREATE INDEX host_ops_open ON host_ops(host_id) WHERE state IN ('sent','unknown');
```

- Written `sent` in its own transaction **before** the call leaves; updated
  on the answer. `unknown` = no answer; the caller sends the same `id` to the
  same host after reconnect, never elsewhere.
- `end` rows are how a declared-lost or forked generation is remembered:
  `HostUp` stops (kills) every listed VM whose run has an `end` at its
  generation. No column on `runs`. Rejected: a `runs.vm_ended_generation`
  column — one more field the whole-row update must skip, for a fact
  `host_ops` already holds.
- `BumpVMGeneration(ctx, run, expect) (int64, error)`: `UPDATE runs SET
  vm_generation = vm_generation + 1 WHERE id = ? AND vm_generation = ?`;
  0 rows is a conflict. Called before every `create` of a session's VM on a
  host, including the first (generation 1).
- `DeclareHostLost(ctx, id, by, now)` sets `hosts.lost_at` (column from
  v127) and is refused for a connected host by the caller, not the store.
- Kept: 30 days of `done`/`failed`/`refused` rows, all open rows. Rejected:
  a journal file on the primary as the prototype — the plan says the
  database (plan:416-418), and a restored primary must know its calls.
- **DECISION FOR THE LEAD:** `host_ops` grows with every call (a busy
  host: a few per session-hour). Prune by age (above) or keep only the
  newest per run. I propose age.

## Host calls (`cloudfield-host-down@1`)

**Who opens.** The host opens one channel of type `cloudfield-host-down@1`
on its **control** connection right after `Hello` when its mode is not
`joined`, and serves gRPC `service Host` on it; the primary is the gRPC
client. Rejected: the primary opening it with `ServerConn.OpenChannel` —
works (the prototype did), but contract-1b already says the host opens,
and opening it once per connection costs nothing per call.

```proto
service Host {
  rpc Call(CallRequest) returns (CallReply);           // every numbered op
  rpc List(ListRequest) returns (ListReply);           // VMs as the host sees them
  rpc Egress(EgressRequest) returns (EgressReply);     // set one VM's list
  rpc Group(GroupRequest) returns (GroupReply);        // freeze | thaw | state
}
message CallRequest {
  string op_id = 1; string run_id = 2; int64 generation = 3; int64 seq = 4;
  string op = 5;                 // admit|create|boot|stop|save|restore|pause|resume|destroy|end|hold|release
  HostSpec spec = 6;             // create only
  bytes reservation = 7;         // create: the token admit returned
  string hold_reason = 8;        // hold/release: admin|ended|unknown (memory is the host's own)
}
message CallReply {
  string op_id = 1;
  string status = 2;             // done|failed|refused|interrupted|running
  string error = 3;              // the engine's real error text
  bool repeat = 4;               // answered from the journal
  VMState state = 5;             // after the op, for any op on a VM
  bytes reservation = 6; int64 reservation_expires_unix = 7;   // admit
}
message VMState {
  string run_id = 1; int64 generation = 2; int64 seq = 3;
  bool partial = 4;              // a directory without vm.json
  bool booted = 5; bool exited = 6; bool saved = 7; bool snapshot = 8;
  bool unit_active = 9; bool frozen = 10;   // per-VM cgroup.freeze
  repeated string holds = 11;
  // what the primary's guest client needs, from the record:
  string user = 12; repeated string env = 13; string working_dir = 14; bool sudo = 15; int32 boots = 16;
}
message ListReply { repeated VMState vms = 1; bool group_frozen = 2; bool fenced = 3; }
```

(`HostSpec`, `EgressRequest`, `GroupRequest` below.)

- **Numbering.** `seq` grows by 1 per op on one `(run, generation)`; the
  primary takes it from `host_ops` under the run's lifecycle lock. Host
  calls (`List`, `Group`, `Egress`) carry no seq.
- **What a repeat returns.** Same `op_id`: the recorded `CallReply` with
  `repeat=true`; still running: waits for it (bounded by the RPC deadline,
  then `running`). A call whose `(generation, seq)` is not after the last
  the host recorded for that run: `refused`, error
  `generation %d sequence %d is not after %d/%d` (the prototype's text,
  `spike:host.go:210`).
- **The journal**: `<data-dir>/host/journal.jsonl`, mode 0600, one JSON line
  per event, `fsync` per line, written `begin` before acting and `end` after:
  `{"at":"<RFC3339Nano>","phase":"begin|end","call":{...CallRequest without
  spec secrets...},"reply":{...}}`. At start every `begin` with no `end` is
  answered `interrupted`, error `the host agent stopped during this call`.
  Compaction at start: keep the newest line pair per run and every pair
  younger than 24 h. The spec's `SecretEnv` is never written to the
  journal (it is in the VM record already, plan:780).
- **The primary's rule per op after `interrupted` or `unknown`-then-repeat**
  (B3, 48/48): `create` → `destroy`, then `create` with a new seq;
  `boot` → `boot` again; `save` → `save` again unless state says saved and
  snapshot present; `restore` → `restore` again only while state says saved,
  **never** `boot`; `stop`/`destroy`/`end` → again. "exited" in `VMState`
  during a restore means nothing (T7).
- `admit` is the host's own admission (`scheduler.MeasureMachine` floors) and
  returns a reservation token with an expiry; `create` spends it. A refusal
  is `refused` with the reason; in 1c a named launch fails with it.

**DECISION FOR THE LEAD — operations cut by a freeze.** The engine's
`bootTimeout` (90 s) and `restoreTimeout` (60 s) run in the host agent and
keep counting while the group is frozen; a restore that outlives its timer
kills the VM and the wake drops saved memory (plan:426-432). Options:
(a) the host agent does not freeze the group while an engine op holds a VM
lock; it fences the network at once and freezes when the op ends (bounded
by the op's own timer); (b) pass the engine a context whose deadline the
agent extends by the frozen time; (c) accept it and rely on the per-op
rule. I propose (a): no engine change, and B8's fence already exists.
Not shown by the spike.

## The tunnel

Two channel types, both on the **control** connection (bulk is for
transfers):

| Type | Opened by | Payload (`ExtraData`, JSON) | Host does | Primary does |
| --- | --- | --- | --- | --- |
| `cloudfield-host-guest@1` | primary | `{"run_id","generation","port"}` | refuses unless the VM of that run is at that generation and `port` is the helper API, git or browser port; dials the VM's `vsock.sock` and does `CONNECT <port>` itself; then copies bytes | its dial seam returns the channel as a `net.Conn`; no `CONNECT` |
| `cloudfield-host-stream@1` | host | `{"run_id","generation","port"}` | on each accept of its listener linked as `vsock.sock_<port>` for that VM | admits only if the run is live, placed on this host, at this generation, and `port` is in the map the primary made for it; dials its own socket from that map; else rejects with `ssh.Prohibited` |

- Framing: none beyond SSH; the channel carries the connection's bytes.
  Closing either side closes the channel. Rejected: a multiplexer on one
  channel (the plan's review rejected it: SSH multiplexes).
- **Primary opens guest streams.** Rejected: the host opening them "at the
  primary's request" (contract-1b): it costs one more RTT per stream for no
  gain in trust, since both ends are authenticated and the host checks the
  port. **DECISION FOR THE LEAD**, since it changes contract-1b's sentence.
- The host doing `CONNECT` saves one RTT per stream (seam 1c.2). Rejected:
  pass-through as the prototype (3 RTT before the first call).
- Port map: `planMounts` (`share.go`) on the primary for the run's spec
  yields `port → primary socket`; the host gets only ports and guest paths
  (`guest.Socket{Port, Path}`). Port 1023 maps to the run's home unit socket
  (H1).
- Liveness: the primary closes every stream of a run within 5 s of the run
  ending, sleeping saved, its host's removal, `lost_at`, or a link drop.
  On a link drop clients see a closed connection (gRPC `Unavailable`),
  never a hang.
- Caps per host: 256 open streams, 16 open per run per port (today's
  per-socket cap, plan:403-406). Over cap: `ssh.ResourceShortage`, text
  `this machine has %d tunnel streams open, the most a host may`.
- Terminals: a guest client on a tunnel reads with `MaxBytes` up to
  `maxReply` (1 MiB, `client.go:33`) instead of 64 KiB. **DECISION FOR THE
  LEAD:** larger reads (16x, needs the helper to honour 1 MiB: its cap not
  read) or two reads in flight (needs offsets known ahead: not possible with
  today's `Read` reply). I propose larger reads, remote only.
- 2 MiB window per RTT is accepted for phase 1 (LAN or direct tailnet); a
  transfer that needs more opens up to 4 bulk channels.

## The engine on a host (`HostSpec`)

```proto
message HostSpec {
  string image = 1; string image_digest = 2;          // digest for a staged local-only image
  string user = 3; repeated string env = 4; string working_dir = 5;
  repeated string command = 6; bool tty = 7; string setup_script = 8;
  repeated string secret_env = 9; bool nested_docker = 10; bool sudo = 11;
  double cpu_limit = 12; int64 memory_limit_bytes = 13; int64 pids_limit = 14;
  bool egress = 15; repeated string egress_hosts = 16; int64 egress_version = 17;
  repeated GuestSocket sockets = 18;   // port + guest path; no host path ever
  repeated HomeShare home = 19;        // guest target + read-only; served by the primary
  CheckoutStage checkout = 20;         // staged pack digest + target + uid/gid
  bool cache = 21; bool state_disk = 22;
  repeated ProgramStage programs = 23;
}
```

- The host engine resolves kinds to its own paths: state disk
  `<data-dir>/vm/<run>/state.raw`-style under the VM's directory (not
  `scheduler/vm-databases/`, which is the primary's), cache from the host's
  own pool, checkout from the staged disk, sockets and home linked to the
  agent's listeners. Rejected: sending the primary's `runtime.Spec` and
  rewriting paths on the host — a host path in a call is what security
  finding 5 forbids.
- Boot-time guest calls (ping, prepare user, checkout setup, owned dirs,
  cache use, `Boot`) run on the host inside `boot`. Rejected: making them
  from the primary through the tunnel (plan:35-36 reads that way) — at
  least 4 more RTTs per launch for no gain in trust (the host owns the VM).
  **DECISION FOR THE LEAD** (the plan's wording).
- One engine per machine: `host serve` refuses to start an engine when
  `<data-dir>/vm/` belongs to a server's data directory (1b already refuses
  a data dir with `aether.db`).
- `end`: write `1` to the unit's `cgroup.kill`, wait for the unit to be
  inactive, never `systemctl stop` (T14). `stop` (graceful) is refused
  while the group is frozen: `the machine's VMs are frozen; a stop now would
  run the VM`.
- Primary side (`remote.go`): `vm.Runtime` routes a run on a host to the
  remote engine. **DECISION FOR THE LEAD — routing key:** (a) the runtime ID
  carries the host, `vm-<run>@<host id>`, so `vmKey` routes with no store
  read and sidecars record it; (b) `vm-<run>` as today plus a lookup of
  `runs.machine` through an interface the scheduler passes in. I propose
  (b): IDs stay comparable with 1a.2's `elsewhere` and with the stored
  sidecars; (a) changes an ID format other code may parse.
- The remote engine caches each run's `VMState` from the last answer (in
  memory, never under `vm/`, whose directories `keys()` would list as
  local VMs). `Wait` blocks while the host is unreachable; it never returns
  an error for a link drop.

## Staging (`cloudfield-host-bulk@1`)

- The bulk channel carries length-prefixed frames: `{"kind":"image|program|pack","digest":"sha256:…","size":N}` then N bytes, then the host's one-line JSON answer `{"ok":true}` or `{"error":"…"}`. One transfer at a time per bulk channel; up to 4 bulk channels.
- The host lists what it holds in `MachineReport` (new field
  `repeated string staged = 17`) so the primary sends only what is missing.
- Public registry images: the host pulls them itself (`vmimage` `resolve`).
  Local-only images: the primary sends the image as `docker save` output;
  the host builds and tags it and checks the config digest.
- Checkout: the primary sends `git pack-objects` of everything reachable
  from the base commit; the host makes a repository from it, checks out
  the prepared branch at the base, chowns, and keeps the disk as
  `KeepCheckoutDisk` does. Rejected: the whole repository as
  `fillPreparedCheckout` clones today (security finding 9).
- **DECISION FOR THE LEAD:** the plan says the checkout's pack goes "through
  the tunnel" (plan:776) and packs go on the bulk connection (plan:395-398).
  I propose bulk at launch (it can be large; heartbeats must not wait),
  and the tunnel's guest git service for later fetches as today.
- Program disks: sent by their sum when the primary has built them; else
  the VM runs the program from the home (slow, works).
- The launch shows `Preparing machine <name>` while a transfer runs.

## Network, egress and DNS per host

- Egress: the host runs `egress.Proxy` with a pushed source
  (`egress.Store` today needs `GetRun`, `GetWorkspace`, `proxy.go:28-31`;
  the pushed source answers from `{run → hosts, version}`).
  `EgressRequest{run_id, generation, hosts, version}` sets one VM's list;
  `create` carries the first. The primary pushes on every change of the
  workspace's egress policy or the run's permission, and on `HostUp`
  before `thaw`. The host refuses a new connection for a VM whose version
  is older than the primary's last `EgressRequest` it acknowledged…
  **DECISION FOR THE LEAD:** "cannot confirm the current version" needs a
  rule. I propose: the host blocks new connections of every VM while the
  link is down longer than the proxy's `recheckInterval` (10 s), and the
  primary re-pushes every list on `HostUp`.
- Denials: the host reports each to the primary on the control channel
  (new `Primary.Denied` RPC) for the run's timeline, capped as today.
- Firewall: the VM table gets `ip daddr { <primary addresses> } reject`
  for every tap, from the addresses in `link.json` and their resolution at
  agent start.
- DNS: `host serve` runs the engine's network setup at start when any VM
  exists (S9).

## The group freeze

| Thing | Name / path |
| --- | --- |
| Timer | `aether-host-freeze.timer`: `OnActiveSec=30s`, `AccuracySec=50ms`, `[Unit] StartLimitIntervalSec=0` |
| Its service | `aether-host-freeze.service`: `Type=oneshot`, `ExecStart=/usr/local/bin/aether-server host freeze-group --data-dir <dir>` |
| Sleep hook | `/usr/lib/systemd/system-sleep/aether-host`: on `pre`, `aether-server host freeze-group --data-dir <dir> --reason sleep` |
| Fence | nft table `inet aether_host_fence` dropping every packet to or from a VM tap |
| Holds | `<data-dir>/host/holds.json`: `{"<run id>":{"generation":N,"reasons":["memory","admin","ended","unknown"]}}`, 0600, temp + rename |
| Log | `<data-dir>/host/freeze.jsonl` |

- Timer and service are written by `host join` beside `aether-host.service`
  and loaded at `host serve` start. Rejected: `/run/systemd/system` per
  start as the prototype — a host that boots before the agent starts would
  run with no timer.
- `host serve` starts with the group frozen; `Group{thaw}` from the primary
  on the current link is the only thaw. The agent restarts the timer at
  every answered heartbeat; a failed restart is a fault: it freezes the
  group and stops answering reports until it succeeds (S8).
- `freeze-group` writes `aether.slice/cgroup.freeze` 1 and confirms by
  `cgroup.events` `frozen 1` **or** `cgroup.freeze` 1 with every VM unit's
  `cgroup.events` `frozen 1` (T14 oddity); unconfirmed after 5 s → fence.
- Holds: a VM runs only with no hold; the host's brake (the scheduler's rule:
  floor, 500 ms) adds and clears only `memory`. `hold`/`release` calls set
  the others.
- The host role only. On the primary nothing freezes `aether.slice` (it
  holds environment terminals and the assistant).
- **DECISION FOR THE LEAD — the guard for a host.** The 1c rows have no
  "the primary saves VMs on a host short of memory". Without it, a host's
  brake freezes VMs that nothing saves (A2). Options: add it to 1c.6
  (the primary's guard reads the host's report and calls `save`), or leave
  it to 1d with a host's `on` mode, accepting that a `named` host under
  memory pressure keeps VMs frozen until a person acts. Also S5: the guard
  skips a VM with a command in flight; same on one machine today.

## Reattach

- `HostDown(host)` (link not live by 1b's registry): runs on it get an
  in-memory *unreachable since*; their ACP driver does not `fail` or
  `disconnected` on `errKeeperUnreached` while their host is unreachable;
  input to such a run answers `session %s is on machine %s, which has been
  unreachable since %s` (real text, no gentler wording).
- `HostUp(host)`, once per link-up, outside recovery: `List`; for each VM:
  run unknown → `hold unknown`; run with an `end` at its generation, or a
  terminal run → `end`; generation older than the run's → `hold`, listed
  for an admin; then `Egress` for every live run; then `Group{thaw}`; then
  per live run the same steps as `recoverSupervised` (Attach, diff watch,
  driver `Resume` with `openRestore`), 4 at a time, with a timeline entry
  `machine %s back after %s`.
- A primary restart: recovery skips remote runs (1a.2) and never waits;
  each host's next link-up runs `HostUp`.
- Status: a reattach does not publish the `needs-attention` → `running`
  flicker R2 showed; the run stays as it was until the driver answers.

## The home path

- One unit per remote VM on the primary: `aether-home-<run id>.service` in
  `aether.slice`, `ExecStart=/usr/local/bin/aether-server vm-home <dir>`
  with `<dir>` = `<data-dir>/hosts/homes/<run id>/`, the same `sandbox(...)`
  properties as the VM's monitor unit and its own `MemoryMax`; it serves
  `home.Serve` on `<dir>/home.sock`. Rejected: serving homes in the server
  process (security finding 6).
- Request ids: the guest's `call` sends `cloudfield-op-id` and
  `cloudfield-attempt` as gRPC metadata; the service keeps the reply of
  each mutating call (`Setattr`, `Mknod`, `Symlink`, `Link`, `Remove`,
  `Rename`, `Open`, `Write`, `Release`, `Fsync`) for 3 minutes and answers a
  repeat from it; a repeat (attempt > 1) it holds nothing for fails EIO with
  the log line `its result is lost, so it is not run again`. A local VM's
  monitor runs the same service; with no metadata it behaves as today.
- Trampoline: the helper runs its exec trampoline with
  `GODEBUG=asyncpreemptoff=1`. **DECISION FOR THE LEAD:** always (one code
  path; changes local VMs' trampoline too, measured only remote) or only
  when the home is remote (a flag in the guest config).
- **DECISION FOR THE LEAD — a login shared by two VMs (S20, #1493).** The
  far home is no worse than local for `flock`/OpenCode and lost 10 of 600
  updates once with Claude Code's `mkdir` lock (2 runs). Options: ship as
  "no worse than today" and fix #1493 for both; block 1c.8 on lock calls in
  the file service; or allow one VM per login across machines. The plan's
  gate was "the login survives" with real agents, which was not run.
- A member's switch (`host_members`) is checked at launch and at every
  wake; withdrawing it saves their sessions there (plan:1124-1127) — in 1c
  or 1c.11? I propose 1c.9 refuses, and the save on withdrawal waits for
  the guard decision above.

## A launch that names a machine

- `RunLaunchParams.Machine string json:"machine,omitempty"`: a host id or
  name; `""` is the primary as today. In the idempotency fingerprint (it is
  part of what is launched). `cloudfield run --machine <name or id>`.
  `domain.LaunchOptions.Machine domain.HostID`; the run's row is created
  with `machine` set, generation 0, bumped to 1 before `create`.
- Checks, in this order, each refusing `run.launch` with `-32001`
  (`CodeDenied`, `protocol.go:166`) unless noted (`-32004` is
  `CodeUnavailable`, `:169`), run before `authorizationMu` and again under
  it:

| Check | Error text |
| --- | --- |
| no host with that id or name, or removed | `run.launch: no machine %q; cloudfield hosts lists them` |
| `lost_at` set | `run.launch: machine %s was declared lost` |
| mode `joined` | `run.launch: machine %s has joined but is not taking sessions; a super admin compares its fingerprint and turns it on in Settings → Machines` |
| mode `off` | `run.launch: machine %s is off` |
| link not connected, or report older than 30 s (`-32004` unavailable) | `run.launch: machine %s is unreachable since %s` |
| host protocol below minimum or release older than the primary's | `run.launch: machine %s runs %s and needs update to %s` |
| at its session cap (`-32004`) | `run.launch: machine %s holds %d sessions, its cap` |
| launch not a session VM (environment terminal, Docker runtime) | `run.launch: machine %s runs session VMs only` |
| workspace or any extra workspace not allowed | `run.launch: workspace %s is not allowed on machine %s; a super admin allows it in Settings → Machines` |
| the member whose home it mounts has not allowed it | `run.launch: %s has not let machine %s serve their home; they turn it on in Settings → Machines` |
| the account's owner (shared, fallback, named login) has not allowed it | `run.launch: the account of %s cannot be used on machine %s: they have not let it serve their home` |
| host's `admit` refuses (`-32004`) | `run.launch: machine %s refused: %s` (the host's text) |

- Fallback skips an account whose owner has not allowed the machine, and
  says so in `skipped_accounts` with the reason above.
- `run.launch` with `wait` and a named machine waits only for room on that
  machine; in 1c the queue does not cross machines (1d.2). **DECISION FOR
  THE LEAD:** refuse `wait` with `machine` in 1c, or let it wait. I propose
  refuse: `run.launch: wait with a named machine comes with placement`.
- Sub-sessions in 1c inherit nothing: a child starts on the primary unless
  1d places it. The connector does not get `machine`.

## Declare lost and fork

- `host.lost` (super admin; `requireApprovedCaller`; not `fromAssistant`;
  audited with the host as target): refused while the host's link is live:
  `host.lost: machine %s is connected; remove it or turn it off instead`.
  Effect, one transaction per run after `DeclareHostLost`: each active run
  on it → `interrupted`, reason `machine %s was declared lost`; an `end`
  row at its generation; sub-session slots and reserved reports released by
  the terminal transition; the answer lists workspaces, members and
  accounts that ran there and what to rotate (plan:1136-1145).
- `run.fork {run_id, machine?, task?}` (the run's owner or a workspace
  admin; `permissions.Launch` on the workspace): the run must be terminal:
  `run.fork: session %s is still %s; close it first, or declare its machine
  lost`. Launches with `FromCommit` = the tip of the run's branch in the
  workspace repository, `FromBranch` = that branch, the same workspace,
  extras, agent, mode, account and limits; `machine` goes through every
  check above. The answer carries the commit and when the primary read it.
  `cloudfield fork <run> [--machine <name>]`.
- Extras: `LaunchOptions` has one `FromCommit`. **DECISION FOR THE LEAD:**
  add `FromCommits` per extra (fork keeps every repo's work) or fork
  refuses a run with extras (`run.fork: session %s has extra repositories;
  fork does not carry them yet`). I propose per-extra commits.
- "Continue on another machine" (liaison's point 5): `run.fork` with
  `close: true` on a live run closes it (its close commits and publishes)
  and forks from the published commit in one call. Conversation resume is
  not established; nothing presents this as a continuation of a silent
  machine's session.

## Pull requests

About 400 lines each without generated code; each merges inert (no host
row: no code path changes; prove with a test). File ownership is exclusive
per PR; the shared files and their one owner are named.

| PR | Step | Owns | Base | Before 1b merges? |
| --- | --- | --- | --- | --- |
| C1 | 1c.1 | `hostpb/host.proto` + generated, `hostproto.go` (channel names), `store/host_ops.go`, `store/migrate.go` (v128), `internal/hostcall` host side (journal, runner) | `feat/host-store` (#1437) | yes, stacked on #1437 |
| C2 | 1c.1 | `internal/hostcall` primary side (record, send, unknown, per-op rule); `sshd/host_link.go` and `hostlink/link.go` (accept/open `down`, `guest`, `stream` with handler interfaces) | C1 + `feat/host-link` | stacked on 1b.3's branch |
| T1 | 1c.2 | `internal/hosttunnel` (both ends, port map, admission, caps) | C2 | stacked |
| E1 | 1c.3 | `runtime/vm/host.go`, `record.go` (`partial`), `lifecycle.go` (`end` via `cgroup.kill`), `engine.go` (git dial seam) | `main` | yes, independent |
| E2 | 1c.3 | `internal/hostvm` (Host service over E1), `cmd/aether-server/host.go` (engine start in `host serve`) | E1 + C2 | stacked |
| E3 | 1c.3 | `runtime/vm/remote.go`, `vm.go` (routing), `exec.go` (spec-from-state refactor), `checkout.go` (`Git` routing) | E1 + T1 | stacked |
| S1 | 1c.4 | `internal/hoststage`, `gitengine/vm_stage.go` (base pack), `vmimage/import.go` | `main` for the two library files; bulk wiring needs C2 | library half yes |
| N1 | 1c.5 | `egress/pushed.go`, `runtime/vm/network.go` (primary-address reject; DNS at start) | `main` | yes |
| F1 | 1c.6 | `internal/hostfreeze`, `serversetup/hostunit.go` (timer, service, hook) | `feat/host-link` | stacked on 1b.3 |
| H1 | 1c.8 | `guest/home/fs_linux.go`, `guest/home/server_linux.go`, `guest/home/home.go` (ids, kept results), `guest/helper/process_linux.go` (trampoline) | `main` | yes, independent and useful alone (#1493 area) |
| H2 | 1c.8 | `internal/hosthome` (per-VM unit), `cmd/aether-server/main.go` (`vm-home`) | H1 + T1 | stacked |
| R1 | 1c.6 + 1c.7 | `scheduler/remote.go`, `scheduler/acp_driver.go` (no fail while unreachable), `scheduler/vm_freeze.go` (brake leaves remote runs out), `scheduler/sleep.go` (wake asks group state) | E3 + F1 + #1459 | after 1a.2 |
| L1 | 1c.9 | `protocol/wire.go`, `sshd/launch_machine.go`, `sshd/handlers.go`, `domain/domain.go`, `scheduler/launch.go`, `cmd/aether/run.go`, `docs/machines.md` | everything above | no; the first PR that reaches a host |
| X1 | 1c.10 | `sshd/hosts_lost.go`, `sshd/fork.go`, `protocol/hosts.go` (+ `run.fork` wire), `scheduler/lost.go`, `cmd/aether/fork.go`, `docs/failure-handling.md` | L1 | no |

- Shared files and owners: `cmd/aether-server/host.go` — E2 (F1 adds
  `host freeze-group` to its own file `cmd/aether-server/host_freeze.go`
  and one `case` line in `main.go`, which H2 also touches: H2 owns
  `main.go`, F1 asks H2 or lands first); `store/migrate.go` — C1 only;
  `hostpb/host.proto` — C1 only (every 1c message is defined there, so
  later PRs only use them); `docs/machines.md` — L1, then X1.
- Order: E1, N1, H1, S1-library start now on `main`; C1 on #1437; F1 and C2
  on 1b.3; then T1, E2; then E3, H2, S1-wiring; then R1 (needs #1459 for
  `elsewhere`); then L1; then X1. 1c.11 (dashboard) after L1/X1.
- Over 400 lines and why it cannot be split: C1 with the full proto
  (generated code excluded, the hand-written part is the journal and the
  migration) and E3 (the remote engine is one interface). Both say so in
  their descriptions.
- Tests the merge queue runs: a primary and a host as two processes on one
  runner, the link through `hostlink/linktest` proxy (1b.3) that delays,
  drops and cuts. VM steps need KVM (`.github/workflows/kvm.yml` exists; not
  read). B3's 48-point cut test, B8's freeze timing and B7's suspend-and-
  fork become integration tests in R1/F1 where KVM is available.
