# Seam 1c: numbered calls, tunnel, engine on a host, staging, network, freeze, reattach, home, named launch, declare lost and fork

Read only, 2026-12-03. Code on `origin/main` at `a3e8036d5` (worktree
`/tmp/mm/seam1c-wt`); 1a/1b on the branches `mm-1a-scheduler` (#1459),
`feat/host-store` (#1437), `feat/host-join` (#1477), `feat/host-link` (1b.3),
`feat/host-control` (#1471); the prototype `spike/multi-machine-prototype`
(`b3a65d681`). Every `path:line` below was opened at that commit. "Not read"
marks what I did not open. Round-trip (RTT) counts for new paths are derived
from the code's structure, not measured; the only measured figures are the
spike's (B1: 7 RTT per prototype launch, 1.66x local at 41 ms RTT).

Spike findings are cited as S1-S21 (the numbered list in
`spike/README.md` "What should change the build of phase 1") and T1-T15
(`two-machines/README.md`, same heading).

## What 1a and 1b give 1c

- `runs.machine` ('' = this server) and `runs.vm_generation` (0), migration
  v126 (`91554f4dd`), written only by `CreateRun`
  (`internal/store/runs.go:123`, `:130`), left out of the whole-row update.
  **Nothing can bump `vm_generation` yet**: 1c needs a store write of its own.
- 1a.2 (`mm-1a-scheduler`): `elsewhere(r)` = `r.Machine != ""`
  (`internal/scheduler/vm_sessions.go`, new lines 30-34 on that branch);
  `recoverRuns` drops such runs from `active` entirely
  (`recovery.go:716` on the branch), the sweeps skip them, `RetainsContainer`
  answers true, and `killUnsupervised` refuses with `stop session %s: it is
  on machine %q, and this server cannot stop a session on another machine`
  (`steer.go`, branch). So after 1a.2 **no code supervises a remote run at
  all**: 1c.7 must add that path, and 1c.10 must replace that refusal for a
  lost machine.
- 1b: migration v127 (`hosts` with `lost_at`, `host_join_codes`,
  `host_workspaces`, `host_members`; `feat/host-store`
  `internal/store/migrate.go:2851-2871`); store API `GetHost`, `ListHosts`,
  `UpdateHost`, `RemoveHost`, `SetHostWorkspace`, `SetHostMember`,
  `HostWorkspaces`, `MemberHosts` (`feat/host-store:internal/store/hosts.go:236-441`);
  `domain.HostMode` `joined|named|on|off`, `Host.LostAt`
  (`internal/domain/host.go:12-21`, `:60`). There is no store call that sets
  `lost_at`, and none that reads one host's workspaces or one member's
  switch for one host: `HostWorkspaces` returns the whole map
  (`hosts.go:417`), `MemberHosts` one member's list (`hosts.go:441`).
- 1b link: `hostproto.ChannelControl = "cloudfield-host-up@1"`,
  `ChannelBulk = "cloudfield-host-bulk@1"` (`feat/host-store:internal/hostproto/hostproto.go:44-47`);
  the primary rejects every other channel type with `UnknownChannelType`
  (`feat/host-join:internal/sshd/host_link.go:54-57`) and only drains bulk
  (`:76-81`); the host side uses `ssh.NewClient(c, chans, reqs)`
  (`feat/host-link:internal/hostlink/dial.go:79`), which rejects any
  channel the primary opens unless a `HandleChannelOpen` is registered; the
  control loop is `linker.session` (`feat/host-link:internal/hostlink/link.go:136-242`).
  The primary keeps each host's live `*ssh.ServerConn` in
  `hostRegistry.hosts[id].control` (`feat/host-join:internal/sshd/host_registry.go:24-58`),
  which is where a primary-side caller gets a connection.
- contract-1b reserves `cloudfield-host-down@1` (Host gRPC service, primary
  is client) and `cloudfield-host-stream@1`, "both opened by the host at the
  primary's request". The prototype did the opposite: the primary opened
  `call` and `stream` channels on the host's connection, the host opened only
  `home` (`spike:internal/spike/link.go:30-37`, `primary.go:194-216`,
  `host.go:378-419`). See the contract draft for the choice.

## The prototype's seams that worked (and what it skipped)

- **One engine, exported.** `vm.Spike` wraps the unchanged engine
  (`spike:internal/runtime/vm/spike.go:21-75`): `Create`, `Start`, `Save`,
  `Restore`, `Stop`, `Destroy`, `State` (record + unit), `Keys`, `VsockPath`,
  `Freeze`/`Thaw`, `SnapshotPresent`. One host call = one engine call
  (`spike:internal/spike/link.go:206-229`, `engineOp`).
- **The journal.** JSON lines `{at, phase: begin|end, call, result}`, fsync
  per line, written before acting (`spike:host.go:34-41`, `:184-194`,
  `:199-254`); a repeat waits for a running op and returns its result with
  `repeat=true`; an older generation or a non-increasing seq is refused
  (`:208-211`); at start a `begin` with no `end` is answered `interrupted`
  (`:148-176`).
- **The dial seam.** A Unix socket per VM on the primary whose every
  connection is one SSH channel to the VM's vsock device; the unchanged
  `guest.Dial` writes the `CONNECT` line itself (`spike:primary.go:218-260`,
  `host.go:440-462`).
- **Home over the link.** The engine links `vsock.sock_1023` to an agent
  socket instead of the monitor's (`spike` diff of `engine.go:485-491`,
  `:578-583`); the agent opens a `home` channel per guest connection; the
  primary joins it to a per-VM file-service process
  (`spike:reliable.go:144-174`). Request ids and attempt numbers ride as gRPC
  metadata (`spike` diff of `internal/guest/home/fs_linux.go`).
- **Reattach.** `list`; `hold` an unknown VM; `stop` an ended generation;
  `thaw-group` (`spike:serve.go:90-115`). B7 showed `stop` is wrong there
  (T14).
- **Per-op judgement after an interrupted call** (`spike:b3.go:209-237`):
  create → destroy then create; boot → boot again; save → save again unless
  record saved and snapshot present; restore → restore again only if the
  record still says saved.
- Skipped by the prototype: the scheduler, sessions, the store, the
  primary's guard for a host, egress, checkouts on a disk, operation clocks
  that stop during a freeze, the helper's boot calls through the link (the
  host's engine made them locally: `two-machines/README.md:48-53`).

---

## 1c.1 Numbered host calls and the host's record of each (inert)

**Today.**
- `create` of an existing VM fails: `vm runtime: a VM named %s already
  exists` (`internal/runtime/vm/engine.go:250-252`). Create makes the
  directory first (`:265-272`, removed on error only while the process
  lives) and writes `vm.json` last (`e.store(rec)`, `:313`); `keys()` lists
  only directories with `vm.json` (`record.go:211-229`). So a create killed
  midway leaves a half-made VM that `list` does not show and that blocks the
  same create (T5, S15).
- `startLocked` on a VM with no running monitor drops any saved state
  (`engine.go:410-414`, `dropSnapshots(key, true)` at `:413`), so "boot" is
  never a safe answer to an interrupted restore (T6, S16).
- The scheduler's handling of a failed restore inspects the VM and may take
  it up or start over (`internal/scheduler/sleep_vm.go:261-300`). A record
  reads `exited` for ~140 ms of every restore (T7, S17), so "exited" there
  must not be read as "stopped" for a remote VM.
- Engine timers: `bootTimeout = 90s` (`engine.go:63`, used at `:722`,
  `:805`), `restoreTimeout = 60s` (`save.go:26-28`, used at `save.go:547`).
  They run in the process that owns the engine, so on a host they keep
  running while the group is frozen (two-machines B3 "Not shown").

**Must add.**
- Host side (`internal/hostcall`, new): the journal and runner as the
  prototype's, with the generation/seq rule, kept results, and "still
  running" for a repeat of a running op; at start every open `begin` is
  `interrupted`. Calls about the host (list, thaw/freeze group, holds) carry
  no seq, as `hostOps` (`spike:host.go:30-32`).
- Primary side: a durable record of every call before it is sent (plan:
  "writes the placement, the VM's generation and the operation in the
  database before it calls the host"), the per-op rule for `unknown` and
  `interrupted` (T6), and "never retry on another machine".
- A store write that bumps `runs.vm_generation` (1a.1 gave none).
- Half-made VMs: either `list` reports a directory without `vm.json` as
  `partial`, or the rule for an interrupted create is "destroy, then
  create". The prototype used the second (`b3.go:220-228`).
- An operation cut by a freeze: the plan says its clock stops; nothing in
  the engine supports that (timers above). DECISION in the contract.

**Crosses the link / RTT.** Each call is 1 RTT on an open gRPC channel; the
record write on the primary is local. Repeat after reconnect: 1 RTT per
unknown call, plus the link's redial (owned by `hostlink`).

**Spike findings here:** S15/T5 half-made; S16/T6 rule per interrupted
op; S17/T7 exited during restore; B3's 48/48 pass is the acceptance test;
"freeze stops the clock" not shown.

## 1c.2 The tunnel: a stream to a VM and port, sockets chosen by the primary (inert)

**Today.**
- The primary talks to a VM only through Unix sockets on its own disk:
  `guest.Dial(vsockPath)` (`internal/guest/client.go:148-154`), whose
  dialer writes `CONNECT <port>\n` and waits for `OK`
  (`client.go:184-200`); gRPC reconnects by itself
  (`client.go:167-182`, `WaitForReady(true)`).
- The engine dials the helper once per VM lifetime through the `dial` field
  (`engine.go:92`, `:156-171`); the git client is dialed **directly** with
  `guest.DialGit(e.path(key, vsockSocket))` (`engine.go:174-186`, call at
  `:180`), so it needs the same seam (plan E7 note).
- Guest-initiated sockets: `planMounts` maps `vsock.sock_<port>` → a host
  socket for every socket mount in a root-owned directory, from port 1025
  (`internal/runtime/vm/share.go:24-25`, `:49-55`, `:79-95`), and the home to
  `vsock.sock_1023` (`share.go:112-114`). Cloud Hypervisor connects those by
  path as root (`share.go:46-47`). The socket mounts a session gets are built
  in `environment.go` (home `:200`, logins `:206-264`, state `:276`, omp
  broker `:284`, signing agent dir `:375`) and `launch.go:695` (coordination
  mounts).
- Terminal reads: one unary `Read` of at most `readChunk = 64 KiB`
  (`client.go:34-35`) at a time per stream (`attach.go:48-80`, call at
  `:54`). The helper keeps 256 KiB of a lossy stream (`helper/output_linux.go:15`).

**Must add.**
- Primary → VM streams (helper API port, git port, browser port): a dial
  seam that returns a `net.Conn` riding one SSH channel to the host, which
  joins it to the VM's vsock device. Used by `engine.dial` and a new seam
  for `DialGit` in the primary's remote engine (1c.3).
- VM → primary streams (coordination, signing, omp broker, home): on the
  host, a listener per VM per port linked as `vsock.sock_<port>`; each
  accept opens one channel naming run, generation and port; the primary
  looks the port up in **its own** map for that run and dials its own socket
  (security review finding 5), and admits it only while the run is live, not
  ended, not lost, and placed on that host at that generation (finding 4).
  It closes all of a run's streams when the run ends or the host is
  removed.
- On a link drop each stream ends with an error the clients treat as
  unavailable; nothing holds a stream across a freeze (plan "What a freeze
  costs").
- Per-host caps on concurrent streams (finding 14).

**RTT.** Opening a channel = 1 RTT. Through a prototype-style pass-through
the guest client then pays `CONNECT/OK` (1) and the gRPC handshake (1) before
its first call (1): the "three for the first ping" of B1. If the host does
the `CONNECT` itself from the channel's payload, a stream costs 1 RTT less.
Helper and git connections are opened once per VM lifetime
(`engine.go:156-186`), so that is paid once per boot, and the two can be
opened in parallel. Coordination clients dial per call
(`plan`, `internal/coordtransport/client.go:118-124`, not re-read): 1 RTT
channel open + the call's own RTT, each call.
Terminal output: 64 KiB per RTT (B1: 5.24 MiB/s at 10.6 ms). Every channel:
2 MiB window per RTT (`x/crypto/ssh` `channelWindowSize`, T13).

**Spike findings here:** S12/T2 more reads in flight or larger reads for
terminals; S13/T13 2 MiB per RTT; S11/T1 count RTTs; echo passes at every
delay (T3).

## 1c.3 The VM engine on a host, driven by host calls (inert)

**Today.**
- `vm.Runtime` routes by ID prefix `vm-` (`internal/runtime/vm/vm.go:22`,
  `vmKey` `:133-135`); sessions and kinds go to VMs, the rest to Docker
  (`vmFor`, `:126-131`). Every method dispatches to the one local engine
  (`vm.go:137-146`, `:283-325`). `Runtime.Git` loads the local record
  (`checkout.go:84-96`).
- The engine is host-side and guest-side at once: `create` resolves images,
  disks, network and the checkout disk locally (`engine.go:237-319`);
  `bootLaunch` stats host paths and links sockets (`:484-489`;
  `planMounts` stats each `HostPath`, `share.go:81`); `stateDisk` makes
  `scheduler/vm-databases/<run>/` on this disk (`engine.go:587-609`);
  `attachPrograms` reads the member's home (`programs.go:28-50`); and `boot`
  makes guest calls: `waitHelper` (ping loop, `:804-811`), prepare user
  (`runAsRoot`, `:708`), checkout `Setup` (`:719-728`), owned dirs
  (`:730-734`), `cacheUse` (`:742-747`), `h.Boot` (`:759`).
- Guest-side methods need record fields: `spawn` reads `User`, `Sudo`, `Env`,
  `WorkingDir` from the local record (`exec.go:63-94`); `attach` reads the
  `fresh` flag (`exec.go:48-61`); `wait` polls the local record and the
  unit, then `waitMain` through the helper (`lifecycle.go:288-327`).
- `kill` thaws, then stops the unit through systemd (`lifecycle.go:280-284`).
- The scheduler holds one `Runtime` (`scheduler.go:78`); 191 uses of it in
  50 non-test files (grep count).

**Must add.**
- Host side (`internal/hostvm`, new, with an exported engine API in
  `internal/runtime/vm` as the prototype's `Spike`): one engine per machine
  (T4, S10: two engines collide on tap devices), driven only by journaled
  calls. The engine's boot-time guest calls run **on the host** (the
  prototype's choice), so a launch pays none of them across the link.
- A spec for the host: the primary's `runtime.Spec` names primary paths. The
  host must get kinds, not paths: home → remote home (1c.8); socket mounts
  → ports (1c.2); state disk → a host-local file; cache → the host's own
  pool; checkout → a staged disk (1c.4); programs → staged disks or the home.
- Primary side: a remote engine behind `vm.Runtime` for runs whose machine
  is a host: lifecycle methods are host calls; exec, attach, managed execs,
  `RecoverExec` and the git client go through the tunnel with a guest
  client; the record fields they need come from the host's answers, cached
  per generation. `wait` must **not** return while the link is down (an
  error there reads as the agent's exit: `acp_end.go:188-190`, `221-226`
  per the plan, not re-read).
- `list` that reports `partial` VMs, generation, seq, unit state, saved,
  snapshot present, per-VM frozen and group frozen read from
  `cgroup.events` (S3).

**RTT (launch, from code structure).** Prototype: create 1 + boot 1 + first
ping 3 + `/bin/true` 2 = 7 (B1). With the boot calls on the host they add 0.
Added by a real launch: host admission (1, can ride in `create`), staging
(0 when cached, else bulk transfer + 1), helper stream (3, or 2 with the
host doing `CONNECT`; can overlap the git stream), git stream (same, in
parallel), `Attach` (1), `driver.Start`: spawn (1) plus the agent bridge's
own handshake (ACP `initialize`, `session/new`: 2), git watch start (1).
Batchable: create+boot as one call (−1), admission into create (−1),
`CONNECT` on the host (−1 per stream), helper+git in parallel (−3).

**Spike findings here:** S10/T4 one engine; S15/T5 partial; S11/T1 RTT;
T6/T7 rules (enforced in 1c.1's judgement, data from here).

## 1c.4 Image and checkout staging over the bulk connection (inert)

**Today.**
- Base disks: `BaseDisk(ref)` builds on first use (`vmimage/store.go:141-161`);
  `resolve` pulls a registry image itself, or reads a local-only image from
  Docker (`source.go:24-38`, `fromDocker` `:40-66`). So a host can pull a
  public image by itself; a local-only image (saved environment, built
  image) exists only on the primary.
- Program disks are found by a sum over the member's home
  (`programs.go:38-69`) and built from it (`:71+`). On a host the home is
  remote.
- The checkout disk is a prepared disk filled by `git clone --no-checkout`
  of the **whole** workspace repository, then `checkout -b <prepared> <base>`
  (`gitengine/vm.go:222-230`), built per workspace/base/owner and kept
  (`vm.go:133-149`, `NewCheckoutDisk`/`KeepCheckoutDisk`); sparse 128 GiB
  (`vm.go:38`). Fetches into a VM send a pack with `haves` the base
  (`vm_commit.go:144-179`).
- The bulk channel is accepted and drained (`feat/host-join:host_link.go:76-81`).

**Must add.**
- A bulk protocol: framed transfers named by digest, one at a time or a
  few channels; resumable is not needed for phase 1 (LAN).
- Local-only images: the primary streams the image (`docker save`-style
  tar or the base disk itself) with its digest; the host builds and tags it.
- Program disks: sent by sum, or not attached on a host (the home serves
  the program, slower: B6 speed).
- The checkout: the primary sends a pack of the base commit's history only
  (security review finding 9: never the whole repository); the host fills
  a checkout disk from it. The plan says the pack crosses "the tunnel"
  (`plan:776`) and also that packs go on bulk (`plan:395-398`): DECISION.
- A launch shows *Preparing machine* while staging (plan:512).

**RTT.** One request + transfer at ≤2 MiB per RTT per channel (T13): 1 GiB at
40.8 ms took 22.8 s (B5). On a LAN (0.7 ms) 161 MiB/s. Staging can be
batched with `create` by sending what the host lacks before the call
(host's report lists images it holds; the 1d placement score wants the same
list).

**Spike findings here:** S13/T13 window; S14 bulk on its own connection
(done in 1b).

## 1c.5 Network, egress list with a version, and DNS per host (inert)

**Today.**
- The egress proxy runs in the server process on `proxyAddr` of the VM
  network (`vm.go:344-350`), identifies the VM by its guest IP from the
  local records (`network.go:130-143`, via `EgressCreationKey`
  `vm.go:353-355`), then reads the run and the workspace from the store on
  each connection (`internal/egress/proxy.go:228-252`) and re-reads the
  workspace every `recheckInterval = 10s`, closing tunnels no longer allowed
  (`proxy.go:47`, `:323-340`). Allowed hosts: `runHosts(run, ws)`
  (`egress/hosts.go:70-75`).
- A launch with egress control calls `s.cfg.Egress.Prepare` and fails with
  `workspace egress control needs the Docker runtime` when it is nil
  (`launch.go:710-719`, text at `:713`).
- Firewall: one nft table replaced whole by `ensureNetwork`
  (`network.go:218-262`); forward chain and masquerade
  (`network.go:196-210`, masquerade `:209`). Nothing drops VM traffic to a
  particular address.
- DNS relay for egress VMs lives in the engine's process, created lazily in
  `ensureNetwork` (`network.go:241-242`), which runs only on create, boot or
  restore (T9, S9: lookups failed 4 minutes after the agent's kill).

**Must add.**
- On a host, the proxy with a pushed source instead of the store: for each
  VM, its allowed hosts and a version; the host refuses new connections
  for a VM whose current version it cannot confirm, and applies the list
  before thawing; denials go to the primary for the run's timeline (the
  proxy publishes them on the bus today).
- The host's firewall drops VM traffic to the primary's address(es) (plan
  "The link", third rule).
- The host agent calls the engine's network setup at start when any VM
  exists, so the DNS relay comes back (S9).

**RTT.** List push: rides on `create` (0) and one call per change. No RTT per
VM connection.

**Spike findings here:** S9/T9 DNS relay.

## 1c.6 The group freeze, its systemd timer, and the holds per VM (inert)

**Today.**
- VM units: `aether-vm-<key>.service` in `aether.slice`
  (`unit.go:30`, `:38-39`; `runtime.SessionSlice`,
  `internal/runtime/docker_cgroup.go:15`).
- Per-VM freeze writes the unit's `cgroup.freeze` (`freeze.go:39-41`,
  `:53-70`), and `frozen` reads only `cgroup.freeze` (`freeze.go:44-47`),
  which reads `0` under a group freeze (S3).
- The brake: every 500 ms (`vm_freeze.go:18-23`), freezes its targets under
  the floor and thaws one VM a check (`:119-148`, `settleFrozen` `:150+`);
  the plan says it also thaws on a restart and a clean stop (plan:889-891,
  citing `vm_freeze.go:36-45`, `129-146` at its own commit; not re-read).
- The guard skips a VM with a delivery, exec or browser op in flight
  (`vm_memory.go:427`, `heldAwakeLocked` `sleep.go:567-581`): S5.
- A wake reserves and starts with no look at a group freeze
  (`sleep.go:330-371`); A2 saw one wait 32.4 s in the unit step (S4).
- `engine.kill` = thaw + `systemctl stop` (`lifecycle.go:280-284`); B7:
  a unit stop sets the group's `cgroup.freeze` to 0 for 36-51 ms (T14, S6).

**Must add (host role only).**
- Group freeze of `aether.slice` with confirmation by `cgroup.events`
  `frozen 1` and `cgroup.freeze` both (T14 oddity: after a `cgroup.kill`,
  `cgroup.events` read `frozen 0` with `cgroup.freeze` 1).
- A systemd timer the agent pushes back at each heartbeat answer,
  `OnActiveSec=30s`, `StartLimitIntervalSec=0`; a failed push is a fault
  that freezes (S8/T8); the firewall fence if the freeze cannot be confirmed
  within 5 s (B8: fenced 35.08-35.09 s after the last answer).
- A `system-sleep` hook that freezes before suspend (S7/T15).
- The agent starts with the group frozen; only the primary's thaw clears it.
- Holds per VM on disk (memory, admin, ended, unknown); a VM runs only with
  none; the host's brake sets and clears only its memory holds.
- Ending a VM while the group is frozen: `cgroup.kill` on its unit, never a
  graceful stop or a systemd stop (S6/T14).
- On the primary: a wake of a remote VM asks the host's group state first
  and answers "machine unreachable/frozen" instead of blocking (S4);
  primary's brake leaves remote runs out of its targets (it measures the
  primary's memory).
- Not in the 1c rows: the primary's guard acting on a host's report (plan:
  "the primary's guard calls `save` on the host"). Without it a host's
  brake freezes VMs that nothing saves (A2 part 1). DECISION.

**RTT.** Freeze/thaw-group: 1 call each. Heartbeats unchanged (1b).

**Spike findings here:** S3, S4, S5, S6/T14, S7/T15, S8/T8, B8 fallback.

## 1c.7 Reattaching one session's terminal, agent bridge and git watch (inert)

**Today.**
- `recoverRuns` lists active runs and recovers 4 at a time
  (`recovery.go:32`, `:702-750`); per run `recoverSupervised`
  (`:1470`) ends in `Attach` + `StartDiffWatch` + `resumeRecoveredAgent`
  (`:1924-1935`); `recoverUnstarted` for queued/provisioning (`:1369`).
- A wake's `reattach` is the same three steps (`sleep_vm.go:237-258`):
  `Runtime.Attach`, the driver's `Resume`, `Git.StartDiffWatch`, development
  terminals.
- ACP: `Resume` → `connect(openRestore)` (`acp_driver.go:146-183`) under a
  1-minute context (`:32`, `:463`); on `errKeeperUnreached`
  (`:455`) an Enhanced session is failed (`:481`) and a one-shot is
  `disconnected` (`:477-479`); nothing calls `connect` again until the next
  `Resume`; input reads the stored error (`liveNow`, `:380-394`). This is
  A1 variant R: 65 s per keeper, then `Disconnected` (S1); recovery time
  `ceil(n/4) × 65 s` (S2).
- Terminal clients attach to `ptyhost`, not the runtime
  (`internal/sshd/attach.go:164`), so they survive a reattach on the server
  side as long as `ptyhost` keeps the session.
- Git watch retries an interrupted VM watch (`gitengine/vm_watch.go:75`,
  `:164`).
- After 1a.2 a remote run is never recovered (above).

**Must add.**
- `HostUp(host)`: one `list`; compare with the runs whose `machine` is the
  host; end (cgroup.kill) generations the primary ended, hold VMs it does not
  know, push the current egress lists and revocations, thaw the group, then
  for each live run the same steps as `recoverSupervised` (Attach, diff
  watch, driver `Resume`), with the gap marked in the timeline.
- `HostDown(host)`: the runs on it become *unreachable*: no `fail`, no
  `disconnected`, no interrupt; streams close as unavailable; input answers
  "machine unreachable since …".
- ACP `connect` for a remote run must not call `fail` on a silent keeper
  while its host is down or frozen; it waits for `HostUp` (S1). Recovery
  after a primary restart never waits on a host (S2) — 1a.2 already skips
  them; `HostUp` takes them.
- The status flicker R2 showed (`needs-attention` → `running` in 3 ms) should
  not reach the dashboard for a reattach.

**RTT.** `list` 1; end/hold per VM 1 each (batchable into one call); thaw 1;
per run: Attach 1 (helper stream reused if alive, else 2-3), diff watch 1
(+2-3 for the git stream), ACP `RecoverExec` + adapter reattach (A1 R2:
1.76-2.33 s locally, RTT count not measured).

**Spike findings here:** S1, S2, S4, R2 flicker; "a terminal client
reattaching at its offset after an ACP reattach" not shown.

## 1c.8 The home path the spike chose (inert)

**Today.**
- The home is served by `home.Serve` inside the VM's own unit, by the
  monitor (`monitor_linux.go:65-73`), sandboxed by the unit's properties
  (`engine.go:653-668`, `sandbox(...)` at `:668`).
- Limits per VM: 16,384 handles, 1 MiB I/O, 128 streams, 16 MiB replies
  (`guest/home/server_linux.go:24-39`).
- The guest client repeats a call after `Unavailable` up to `retries`:
  "may run twice, as on NFS" (`guest/home/fs_linux.go:102-121`).
- The helper's exec trampoline retries `execve` on `EINTR`
  (`helper/main_linux.go:82`, `:97`, `:103`); start limit 10 s
  (`helper/process_linux.go:32`).
- No lock calls in the home service (spike B6, #1493).

**Must add.**
- On the primary, one sandboxed unit per remote VM serving that VM's home
  shares, built as the monitor's unit (security review finding 6), its
  socket reached through the tunnel's port 1023 mapping (1c.2).
- Request ids and kept results: the guest sends an operation id and the
  attempt; the service keeps each mutating result (the prototype: 3 minutes)
  and refuses a repeat it does not hold with EIO (S18).
- The trampoline without async preemption (S19).
- The rule for a login shared by two VMs (S20): today's behaviour, a lock
  service, or one VM per login. DECISION.

**RTT.** Every file operation 1 RTT (open+close 2) (B6 speed). Mock agent turn
1.9 s at 41 ms against 0.15 s local; start 0.36 s with the trampoline fix.

**Spike findings here:** S18, S19, S20, S21 (primary cap is CPU first: 30 MiB
per served home, a busy terminal 0.32 core).

## 1c.9 A launch that names a machine, with every allow list checked

**Today.**
- `run.launch` (`protocol.go:57`) params `RunLaunchParams`
  (`protocol/wire.go:550-610`), handled by `runLaunch`
  (`sshd/handlers.go:185-345`): validation, idempotency, then `launchRun`
  (`:405+`) which authorizes, measures, takes `authorizationMu` with the
  caller's context (`:457`) and authorizes again under it. The fingerprint
  clears the key (`:269`) and `wait` (`:276`).
- The scheduler's launch: admission (`launch.go:274-292`), reservation
  (`:380-388`), `createRun` (`:400`), provision (`:449`), container
  create (`:739`, `createContainer` `environment.go:464-473`), start (`:754`),
  attach (`:773`).
- `domain.LaunchOptions` has no machine (`domain.go:350-403`).
- CLI `cloudfield run` flags (`cmd/aether/run.go:45-80`).

**Must add.**
- `machine` on `RunLaunchParams` (omitted when empty, so old fingerprints
  match), `--machine` on `cloudfield run`, `LaunchOptions.Machine`, the run
  row written with `machine` set by `CreateRun`.
- Checks, each with its real error (contract): host exists, not removed,
  not lost; mode `named` or `on`; link connected and report fresh; protocol
  accepted and release not older; under its session cap; the session's
  workspace and every extra workspace allowed; the member whose home the
  session mounts allowed; the account's owner allowed (fallback skips an
  account whose owner did not); container-only launches refused
  (environment terminals, Docker runtime); all checked again under
  `authorizationMu`.
- The host call(s) outside `authorizationMu` where they can be (plan
  "Not under the launch lock"); in 1c a named launch has no queue: a host
  refusal before anything was created fails the launch with the host's
  reason.

**RTT.** As 1c.3's launch, plus 0 for the checks (local).

**Spike findings here:** S11/T1 (launch RTT), B1's 2x at ≤20 ms each way.

## 1c.10 Declare lost, and fork

**Today.**
- No `fork` exists as a person's act. The mechanism exists:
  `LaunchOptions.FromCommit`/`FromBranch` start the checkout at a commit of
  the workspace repository (`domain.go:383-386`, `launch_run.go:30-36`),
  used by sub-session dispatch (`children/dispatch.go:203-205`). Extra
  repositories always start from their captured bases
  (`launch_run.go:22-28`, `captureExtras`).
- Ending a run without its container: `interrupt` (`recovery.go:1442-1468`)
  transitions to `interrupted` with `server restarted`
  (`:1450`), fences development sessions and removes the sidecar; it does
  nothing for a run in `s.runs`.
- `killUnsupervised` (`steer.go:176-230`) refuses a remote run after 1a.2.
- No store write sets `hosts.lost_at`.

**Must add.**
- `host.lost` (super admin; host must be unreachable): sets `lost_at`, stops
  placing there, ends each of its active runs `interrupted` with a reason
  naming the machine, records an "end" for each generation so a returning
  host has it killed (1c.6 `cgroup.kill`), releases sub-session slots and
  reserved reports (the terminal transition does; per plan), and shows what
  to rotate (plan "Removing a host").
- `run.fork`: a new session from a terminal (or lost) run's last recorded
  commit on its branch, same workspace, agent, account and mode unless
  given, optional `machine`; the old run must be terminal; the new one is a
  new id and branch. Shows the last recorded commit and when it was read.
- The primary refuses every stream and call result for an ended generation.

**Spike findings here:** T14/S6 end with `cgroup.kill`; B7 "a host that
returns after one of its sessions was forked" passes with the hook.

## D. "Continue on another machine" (liaison's point 5)

Fork plus one entry point gives the core of it within 1c, for a session
whose agent can be closed cleanly: close the session (its close path
commits and publishes the checkout's work: `gitengine/vm.go:245-252`
`publishVM`; the plan's `evidence.go:150-177`, not re-read), then
`run.fork --machine <host>` from that commit. Entry point: the new control
method **`run.fork`** with `machine` (CLI `cloudfield fork <run> --machine
<name>`, dashboard in 1c.11). What is missing:

1. **Extra repositories.** `LaunchOptions` carries one `FromCommit`; extras
   start from their workspace bases (`launch_run.go:22-28`), so a fork of a
   session with `--repo` loses the extras' work. Needs a per-extra commit.
2. **The conversation.** Whether the new agent can resume the old one's is
   "not established" (plan:1313). With the home served from the primary the
   agents' conversation files under the home (A3: Claude Code
   `~/.claude/projects/...`, Codex `~/.codex/sessions/...`) are on the
   primary, but which of them a Cloudfield session keeps in the home versus
   its state disk (`scheduler/vm-databases/<run>`, `engine.go:587-609`) I
   did not trace.
3. **What git does not record**: ignored files, processes, development
   terminals, nested Docker state (as a cold start).
4. **Atomicity**: close then fork are two calls; a failure between them
   leaves the old session closed with no new one. One method
   (`run.fork` with `close: true`) can order them.
5. For a session whose machine is merely silent this stays "declare lost,
   then fork", never a continuation presented as safe (plan "What not to
   build").
