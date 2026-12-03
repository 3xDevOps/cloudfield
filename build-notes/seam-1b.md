# Seam 1b: join, host identity, link, Machines page, allow lists

Read only at HEAD 2d33a71b3 (branch `docs/multi-machine-t3code`; code as main
6f177c29b). Nothing built. One run: `python3 -I /tmp/mm/seam1a_mig.py`, which
counts the entries of `var migrations` (125). Every `path:line` was read at
this HEAD. "Not read" marks what I did not open.

Plan read: `docs/plans/2026-11-27-multi-machine.md` :325-402 (install, link),
:852-872 (updates), :1026-1153 (security), :1201-1215 (phase 1 table);
`research/2026-11-27-multi-machine/reviews/security.md` §10-12 (:374-474).

---

## A. `cloudfield-server` subcommands

### Registration

- One `switch cmd` in `main()`: `cmd/aether-server/main.go:82-128`. A new
  top-level word (`host`) is one `case` there.
- A command that takes a sub-word before its flags also needs an entry in
  `subcommandHelp` (`main.go:137-230`), or `--help` is read as the sub-word
  (`main.go:135-136`, used at `main.go:78`), and a line in `usage()`
  (`main.go:246-270`).
- Sub-word commands share `loadOptions(name, args, extra)`
  (`cmd/aether-server/edge.go:73-89`): it declares `--config` plus every
  `serve` option, applies the config file, and returns the options, the config
  path and the leftover arguments. `extra` adds the command's own flags
  (`edge.go:104-109` adds `--admin` this way). So every such command finds the
  service's data directory from `/etc/aether/server.conf`
  (`internal/serversetup/config.go:21`).
- The plan's remark that the server binary has no status command
  (plan :1168-1170) is stale: `status` exists (`main.go:122-123`).

### `edge claim-code`, end to end

- Dispatch: `edgeCmd` (`edge.go:91-142`) → `edgeClaimCode` (`edge.go:301-333`).
  It refuses when the edge is off (`edge.go:124-127`), when the server already
  has an owner (`edge.go:303-309`), and, without `--admin`, when the server has
  members (`refuseClaimWithMembers`, `edge.go:363-381`).
- Generation: `edgeproto.NewClaimCode` (`internal/edge/proto/claim.go:26-33`):
  `<26-char server id>-<16 base32 chars>`, 80 bits from `crypto/rand`
  (`claim.go:10-17`). The whole server id is in the code so the claimant can
  pin the host key (`claim.go:11-13`).
- Limits: `ClaimCodeTTL = 30 * time.Minute`, `ClaimCodeAttempts = 5`
  (`claim.go:20-23`). `docs/edge.md:320-321` states them.
- Storage: not the database. `State.IssueClaimCode`
  (`internal/edge/agent/state.go:629-645`) writes
  `<data-dir>/edge/claim.json` (`state.go:25`, `:30`) holding only the hash
  (`edgeproto.HashToken`, hex SHA-256, `internal/edge/proto/id.go:103-108`),
  `expires_at`, `attempts_left` and the optional admin (`state.go:131-136`).
  Issuing replaces any earlier code (`state.go:625-626`; the command says so,
  `edge.go:407-409`).
- File discipline: write is temp file + rename (`state.go:820-830`), dirs 0700
  and files 0600 (`state.go:22-24`, `:873-888`), a root process chowns what it
  creates to the data directory's owner (`state.go:914-930`), and an `flock` on
  `<data-dir>/edge/lock` serialises the command and the serve process
  (`state.go:890-909`).
- How the running server learns of it: it does not get told. "The serve
  process and the aether-server edge commands share it, so every method reads
  the files afresh" (`state.go:48-50`). The server reads `claim.json` at each
  attempt.
- Spending: `State.attemptClaim` (`state.go:655-707`) under the lock: expired →
  hash blanked, `RefusalClaimExpired` (`:674-681`); no attempts →
  `RefusalClaimExhausted` (`:682-683`); constant-time hash compare (`:686`);
  each try decrements (`:687`); a wrong try that reaches 0 blanks the hash
  (`:690-693`); on a match it runs the claim, then writes the owner and removes
  the file (`:699-706`) — single use.
- Where an attempt is spent: only after the client proved its key. The claim
  SSH config checks the user name and key in `PublicKeyCallback`, which also
  runs for unsigned probes, and spends the attempt in
  `VerifiedPublicKeyCallback` (`internal/sshd/edge.go:170-206`, comment
  `:186-187`). The code rides in the SSH user name `claim:<code>:<provider>:<subject>`
  (`claim.go:47-75`), "never log the user name" (`claim.go:78-79`).
- Where it is printed: stdout of the command, as a link plus validity
  (`edge.go:406`), then the client commands (`edge.go:326-327`). `setup` prints
  one too (`cmd/aether-server/setup.go:158-190`).
- **Not console-only today.** `server.edge.claimcode` issues a code over RPC to
  a super admin (`internal/sshd/server_edge.go:98-125`): `requireSuperAdmin`
  (`:102`) plus `requireApprovedCaller(ctx, method, true)` (`:105`;
  `internal/sshd/owner.go:166-196`). The plan's "printed on the machine itself"
  (plan :333-335, :1030) describes the command, not every path a claim code has.

### `member` beside a running server

- `memberCmd` (`cmd/aether-server/member.go:19-37`) opens the live database
  read-write with `store.Open(server.StorePath(dataDir))` (`member.go:31`);
  `StorePath` is `<data-dir>/aether.db` (`internal/server/server.go:739`).
- `store.Open` uses WAL, `busy_timeout(5000)` and `_txlock=immediate`
  (`internal/store/sqlite.go:58-59`), which is what lets a second process
  write. It also **applies pending migrations** (`sqlite.go:67`), so a command
  from a newer binary than the running server migrates under it; a database
  newer than the binary is refused (`internal/store/migrate.go:2959`).
- The server sees the change because it re-reads per call: "The server reads
  roles on every call, so it applies at once" (`member.go:39-41`).
- `edge claim-code --admin` opens the same way to read a member
  (`edge.go:337-359`).

### `status`

- `statusCmd` (`cmd/aether-server/status.go:22-41`): `loadOptions`, then
  `scheduler.MeasureMachine(pid, dataDir, minFreeDisk)` (`status.go:34`;
  `internal/scheduler/machine.go:78`) measured by the command itself, then
  history through `store.OpenReadOnly` (`status.go:44-55`), which "creates
  nothing and applies no migration" (`sqlite.go:74-87`).
- It prints through the same wire shape as the dashboard:
  `sshd.CapacityResult(machine, vms, hours, now)` (`status.go:37`;
  `internal/sshd/capacity.go:54`).

### `install`, and how a mode is persisted

- `install` (`cmd/aether-server/install.go:34-57`) declares its own flags
  (`--config`, `--unit`, `--force`, `--sysbox`) plus `serveFlags`, collects
  only the options the operator named (`installValues`, `install.go:229-239`),
  needs root (`:48`), and calls `writeInstall` (`install.go:104-141`).
- It writes three files through `serversetup.Install`
  (`internal/serversetup/install.go:30`; printed at `install.go:247-253`): the
  unit `/etc/systemd/system/aether-server.service`
  (`internal/serversetup/unit.go:16`), the slice (`unit.go:18`), and the config
  file. An existing config file is kept unless `--force` (`install.go:249-250`),
  and a rerun that names other values is refused (`install.go:61-82`).
- The unit carries no options: `ExecStart=/usr/local/bin/aether-server serve
  --config /etc/aether/server.conf` (`unit.go:75`). Options "live in the config
  file" (`unit.go:71-74`). The unit has `Requires=docker.service`
  (`unit.go:48`).
- `session-runtime vm` is persisted as a config-file key and nothing else:
  the flag is declared in `serveFlags` (`main.go:364-366`), `serveFlags` is
  "the single definition of the option list" for `serve`, `install` and
  `config` (`main.go:304-309`), `config set` validates the key against it
  (`cmd/aether-server/config.go:93-100`) and writes the file
  (`config.go:112`), and a config key that is not a flag fails startup
  (`serversetup.Apply`, `internal/serversetup/config.go:98-112`).
- Read back: `serve` parses flags then applies the file
  (`main.go:377-387`), passes `SessionRuntime` to `server.New`
  (`main.go:461`), which switches on it (`internal/server/server.go:348-380`);
  `install` reads it from the file to decide whether to prepare the VM host
  (`installsVMs`, `install.go:146-156`).
- So a role is one more `serveFlags` entry (for example `primary`, the address
  a host dials), stored in the same file. What that does **not** give: a host
  process. `server.New` always opens the database (`server.go:326`), the event
  log (`:333`) and Docker (`:344`), and the VM runtime needs root
  (`internal/server/vmruntime.go:25-27`). The plan forbids a database on a
  host (plan :330-331, :1147), so the host needs its own entry
  (`host serve` or a branch in `serve` before `server.New`, `main.go:423`).

---

## B. SSH server (`internal/sshd`)

### Authentication

- One `ssh.ServerConfig` for direct connections:
  `PublicKeyCallback: s.authenticate` (`server.go:350`); when a WhoIs resolver
  is configured, also `NoClientAuth` with `authenticateTailnet`
  (`server.go:351-354`). One host key (`server.go:355`).
- `authenticate` (`server.go:360-419`), in order:
  1. member by key, `GetMemberByPublicKey` (`:364`) → `memberIDExtension`
     (`:418`);
  2. direct device key, `directDevice` (`:369`; `edge.go:367-383`), ed25519
     only (`edge.go:369`);
  3. fresh server (no members): the key is accepted for bootstrap, with
     loopback/tailnet conditions, and nothing is written yet (`:372-404`);
  4. `invite:<code>[:<display>]` in the user name (`:405-411`;
     `internal/sshd/invite.go:34-47`);
  5. else banner `no Cloudfield member for this key` (`:413-416`).
- The callback runs for unsigned probes, so it writes nothing
  (`server.go:372-377`); writes happen in `directIdentity` after the handshake
  (`server.go:738-761`).
- Tailnet, `authenticateTailnet` (`whois.go:127-158`): the `none` method,
  "the first auth attempt every client sends" (`whois.go:123-124`). It maps the
  remote address to a login and that login to a member, registering an unknown
  login (`whois.go:180-189`, `:221-254`). It runs **before** any key and never
  looks at the user name except to log it (`whois.go:156`).
- Edge: a relayed connection gets its own `ssh.ServerConfig` and handshake
  budget, public key only: "no "none" method, no tailnet WhoIs, no first-key
  bootstrap, no invite-code or claim user names" (`edge.go:67-71`). The key
  must be the grant's device key (`edge.go:114-122`), the user name must be the
  grant's account (`edge.go:134-149`), and the store work is in
  `VerifiedPublicKeyCallback` (`edge.go:150-158`). A host user name on the edge
  path is therefore already refused as an account mismatch (`edge.go:143-147`).

### The SSH user name

- On a direct connection it selects nothing. It is parsed only for `invite:`
  (`server.go:406`, `:745`) and logged (`server.go:474` via `:754`,
  `whois.go:156`). Clients send `aether` or a configured name
  (`internal/cli/link.go:149`, `internal/cli/dial.go:98`).
- Prefixes taken: `invite:` (`invite.go:36-37`), `join:`
  (`internal/edge/proto/join.go:116`), `claim:` (`claim.go:52`), and
  `<provider>:<subject>` on the edge path (`edge.go:135`). No `host:` or `host`
  use exists in `internal/sshd` or `internal/edge/proto` (grep, non-test).
- So "a reserved SSH user that no member can have" (plan :374-375) is not a
  property of members today: no member has a user name. The reservation has to
  be enforced in three places: `authenticate`, `authenticateTailnet`, and the
  resolve step.

### Where keys live, and uniqueness

- Member key: `members.public_key`, unique when not empty —
  `CREATE UNIQUE INDEX idx_members_public_key ON members(public_key) WHERE
  public_key <> ''` (`migrate.go:91`, v2; again after a rebuild `:1314`). One
  key per member. Stored canonical, no comment, no newline
  (`normalizePublicKey`, `internal/store/sqlite.go:167-173`; lookup
  `sqlite.go:693-699`).
- Device key: `member_devices.credential TEXT NOT NULL UNIQUE`
  (`migrate.go:1342-1361`, the v45 entry: v46 starts at `:1368`). Stored as
  `edgeproto.DeviceKeyLine`, the trimmed authorized_keys form
  (`internal/edge/proto/identity.go:199-203`).
- Both are the same text form, but uniqueness is per table. Nothing stops one
  key being a member's key and a device credential; `authenticate` just tries
  members first (`server.go:364-371`). "A key is unique across members,
  devices and hosts" (plan :375-376; review §12 :464-466) needs new code:
  three checks or triggers. The schema has 3 triggers, all for memory search
  (`migrate.go:1879-1886`).
- Tailnet login: `idx_members_tailnet_login` (`migrate.go:92`).

### Dispatch

`serveConn` (`server.go:641-732`) is the one path for direct and relayed
connections:

1. track the connection, handshake under a budget and deadline
   (`:643-663`; 64 concurrent, `server.go:59`);
2. `resolve` → `connIdentity` (`:685`); the struct is member-shaped: member,
   device, client release, connector fields (`edge.go:33-47`);
3. `bindConn`, `checkConnIdentity` (which calls `memberFor`, `edge.go:923-926`),
   `Approvals.ConnectionOpened(member)` (`:692-706`);
4. global requests: all refused (`:708-716`);
5. channels (`:718-731`): `session` → `handleSession`; `direct-tcpip` →
   `handleDirectTCPIP` (after the client version gate, `:723-727`); anything
   else `UnknownChannelType` (`:729`).

`handleSession` (`session.go:43-139`) requests: `pty-req` (`:56`),
`window-change` (`:68`), `exec` (`:82`), `subsystem` (`:96`); others refused
(`:135-136`). One `exec` or one `subsystem` per channel (`started`, `:84`,
`:98`).

**Everything the server accepts today**

| Kind | Accepted |
| --- | --- |
| Global requests | none; every one is answered false (`server.go:708-716`). Clients use that answer as a keepalive round trip (`internal/cli/dial.go:170-181`, `internal/syncd/syncd.go:384-396`) |
| Channel types | `session`, `direct-tcpip` (`server.go:720-727`) |
| `exec` | only `git-upload-pack`/`git-receive-pack <workspace>` and the two-word spelling (`parseGitCommand`, `session.go:149-169`) |
| Subsystems | `aether-control`, `aether-events`, `aether-attach`, `aether-acp`, `aether-assistant`, `aether-terminal`, `aether-dev-browser`, `aether-dev-artifact`, `aether-sync`, `aether-run-ssh` (`session.go:103-124`; names at `internal/protocol/protocol.go:19-28`, `acp.go:7`, `assistant.go:447`, `development_stream.go:12-13`, `run_ssh.go:9`) |

### Where a host principal attaches

- **Auth, key path:** at the top of `authenticate` (`server.go:360`), before
  `GetMemberByPublicKey` (`:364`): if `cm.User()` is the host name, look only
  in the hosts table and return a host extension; never fall through to the
  fresh-server (`:378-404`) or invite (`:405-411`) branches (review §12
  :464-466). Conversely a non-host user presenting a host's key must be
  refused there, or it reaches step 5's banner by luck only.
- **Auth, `none` path:** `authenticateTailnet` (`whois.go:127`) must refuse the
  host user name before `tailnetMember` (`:150`), or a host on an untagged
  node signs in as its owner with no key.
- **Join code spend:** not in `authenticate` (unsigned probes reach it). The
  direct config has no `VerifiedPublicKeyCallback` (`server.go:350`); the edge
  configs show its use (`edge.go:153`, `:188`). Either add it to the direct
  config for host users, or spend in the resolve step as bootstrap does
  (`server.go:753-759`).
- **Handler:** branch in `serveConn` after the handshake and before `resolve`
  (`server.go:664-685`): a connection whose permissions carry the host
  extension goes to a host handler that owns `chans` and `reqs` itself. It
  then never reaches `checkConnIdentity`, `Approvals`, `handleSession` or
  `handleDirectTCPIP`. Passing a `resolve` function is not enough: steps 3-5
  above are member code.
- **Reusable there:** `trackConn`/`untrackConn` so `Close` ends host links
  (`server.go:617-632`, `:591-593`), the handshake budget (`:652-659`), the
  `abortConn` pattern (`:673-676`), `spawn` (`:561-567`). `closeConns`
  matches on `connIdentity` (`edge.go:901-917`), so removing a host needs a
  host id in that struct or a map of its own. `watchDevice` shows periodic
  re-validation of a live connection (`edge.go:949-961`), the model for
  "checks the tag at every connection" and for a revoked host.
- **Version:** the client gate reads the SSH banner (`parseClientBanner`,
  `internal/sshd/clientgate.go:41-47`) and refuses a client older than the
  server's release core (`clientgate.go:52-79`).

### Host key and server id

- `LoadOrCreateHostKey(path)` (`internal/sshd/hostkey.go:16-49`): ed25519,
  OpenSSH format, 0600 in a 0700 directory, created on first use.
- Path: `<data-dir>/ssh/host_ed25519_key`
  (`internal/server/server.go:747-749`). Loaded in `sshd.New`
  (`server.go:330`) and again for the edge agent (`server/server.go:752`).
- Server id: `lower(base32-nopad(sha256(key wire bytes)))[:26]`, 130 bits
  (`internal/edge/proto/id.go:15-25`). `HostKeyMatches` is the constant-time
  check clients run in their host key callback (`id.go:43-47`). The command
  line derives it the same way (`cmd/aether-server/edge.go:144-150`).

---

## C. Long-lived outbound connections from the server binary

### What exists

- **The server binary makes no outbound SSH connection to another machine.**
  `ssh.NewClientConn`/`ssh.ClientConfig` appear in non-test code only in
  `internal/cli/dial.go:97-125`, `internal/cli/edge.go:251`, `:280`,
  `internal/syncd/syncd.go:359-373` (all client side) and
  `internal/sshd/run_ssh.go:627` (SSH over a session's own stream).
- **The edge connector is a WebSocket, not SSH.** `dial` returns a
  `*websocket.Conn` (`internal/edge/agent/session.go:141`), the hello is a
  text frame (`session.go:277`). The plan's "as the edge protocol does"
  (plan :856-857) holds for the version rule, not for the transport.

### Edge agent pieces

- Wiring: `newEdgeAgent` (`internal/server/server.go:751-771`), started in
  `Run` (`server/server.go:823-829`).
- Loop: `Agent.Run` (`internal/edge/agent/agent.go:185-225`) never gives up;
  wait is `minBackoff + rand.N(backoff)`, doubling to the cap
  (`agent.go:208`, `:223`), reset after a connection that lasted `maxBackoff`
  (`agent.go:199-201`). Values: 1 s and 60 s
  (`internal/edge/proto/limits.go:56-57`).
- Heartbeat: a ping every `PingInterval` = 20 s (`session.go:452-465`;
  `limits.go:54`), `ControlIdleTimeout` = 60 s (`limits.go:55`). The time of
  each answer goes to a status file off the read loop (`session.go:478-490`),
  and a reader calls it stale after `2 * PingInterval`
  (`internal/edge/agent/state.go:90-116`). That status file is how `edge
  status` reports a live connection from another process (`state.go:73-88`).
- Version: `Version = 7`, `MinVersion = 1` and named feature versions
  (`internal/edge/proto/edgeproto.go:28-37`); `CheckVersion` refuses below the
  minimum with `upgrade required: <MinVersion>` and accepts a newer peer
  (`edgeproto.go:39-47`). The hello carries the version and the agent's
  release (`internal/edge/proto/control.go:58-62`; built at `agent.go:152-153`).
- Caps: slots per relayed connection kind (`agent.go:101-104`, `:172-173`), a
  bounded replay cache (`agent.go:76-78`).

### Client-side SSH pieces

- Pin by server id: `pinnedHostKey(serverID, what)`
  (`internal/cli/edge.go:352-360`) and `pinnedHandshake`
  (`edge.go:275-300`), which also parses a structured refusal from the auth
  banner. Read the host key only, then stop: `edge.go:251-266`.
- Reconnect: `syncd.Daemon.Run` (`internal/syncd/syncd.go:185-225`),
  `backoffDelay` (1 s to 1 min, jitter over [d/2, d), `syncd.go:36-37`,
  `:276-284`), and a longer wait when the server answers upgrade-required
  (`syncd.go:214-216`).
- Keepalive: `keepalive@openssh.com` global request every 30 s
  (`syncd.go:33`, `:384-396`); `Conn.Ping` with a deadline
  (`internal/cli/dial.go:170-181`); `LastRead` from a read clock
  (`dial.go:159-165`).

### Reusable for a host dialling a primary

| Need | Reuse |
| --- | --- |
| Pin the primary by the id in the join code | `edgeproto.HostKeyMatches` (`id.go:43-47`); the callback shape of `pinnedHostKey` (`cli/edge.go:352-360`, unexported, in `internal/cli`) |
| Host's own key | `sshd.LoadOrCreateHostKey` (`hostkey.go:16`), fingerprint by `ssh.FingerprintSHA256` as `fingerprintOf` (`server.go:480-486`) |
| Reconnect and backoff | The loop of `agent.go:185-225` or `syncd.go:185-225`; neither is a shared helper, both are inline |
| Protocol version and minimum | The `Version`/`MinVersion`/`CheckVersion` pattern (`edgeproto.go:28-47`); a link needs its own constants |
| Code shape, TTL, attempts, hashing | `NewClaimCode`/`ParseClaimCode` (`claim.go:26-45`), `HashToken` (`id.go:103-108`), the attempt logic of `state.go:655-707` (edge-specific: it also checks the edge owner) |
| "Is the link up" from another process | The status-file pattern (`state.go:73-116`, `session.go:490`) |
| What a report carries | `scheduler.MeasureMachine` (`machine.go:78`) and `MachineStatus` (`machine.go:19`), which need no running server (`status.go:34`) |

Not reusable as is: a round-trip heartbeat. The server refuses every global
request (`server.go:708-716`); the reply is still a round trip, which is what
clients rely on, but review §12 wants a host to have no global requests
(:471), so the heartbeat belongs on the host's control channel.

---

## D. Settings → Machines today

### What feeds it

- One method, `server.capacity` (`internal/protocol/capacity.go:6`), result
  `ServerCapacityResult` (`capacity.go:10-53`): one machine, no list, no id.
- Handler `serverCapacity` (`internal/sshd/capacity.go:17-44`), registered
  with plain `registerMethod` (`capacity.go:13-15`). It reads
  `s.cfg.Runs.Machine(ctx)` and `s.cfg.Runs.VMs()` (`capacity.go:23`; seam at
  `internal/sshd/seams.go:77-78`; `internal/scheduler/machine.go:120-138`,
  `:141`) and 14 days of `capacity_counts` (`capacity.go:19`, `:49`).
- Dashboard: `api.serverCapacity` (`web/src/lib/api.ts:871`), types
  (`web/src/lib/types.ts:2366-2417`), page
  `web/src/routes/settings/machines.tsx` (480 lines): `useCapacity` polls
  while the page is visible and backs off on failure (`machines.tsx:28-91`),
  `MachinesSection` (`:93-107`), one `Machine` (`:109`). Registered at
  `web/src/routes/settings/index.tsx:48` and
  `web/src/routes/settings/registry.ts:40`, `:83`.
- Documented at `docs/dashboard-frontend.md:8078`, `:8270`.

### Who may call

- **Any approved member.** `dispatch` refuses only pending members
  (`internal/sshd/control.go:316-321`); the handler has no role check. A super
  admin gets everything (`capacity.go:24-26`); others get measurement errors
  replaced and refusals stripped of the run id (`capacity.go:27-43`).
- The page is shown to anyone whose server lists the method
  (`registry.ts:83`: `visible: (g) => g.cap.hasMethod('server.capacity')`), not
  gated on role. Super-admin-only rows use `g.superAdmin &&`
  (`registry.ts:78-79`).
- **Connectors cannot call it.** `connectorMethodScopes` is an allow list and
  "a connector may call no method missing here, whatever its member's role"
  (`internal/sshd/connector_scope.go:34-39`); `server.capacity` is not in it
  (`:40-101`); the refusal is at `:111-123`, applied in `dispatch`
  (`control.go:322-325`). Any new `host.*` method is refused to connectors by
  being left out.

### A super-admin-only mutation, closest example

`server.release_channel.set` (`internal/sshd/serverupdate.go:115-135`):
`requireSuperAdmin(ctx, member, method)` first (`:116`), decode params, call
the service, map a bad value to `invalidParams`.

- `requireSuperAdmin` → `requireIn(..., permissions.ServerAdmin, "", method)`
  (`internal/sshd/admin.go:40-42`), re-read per call. Other callers:
  `member.role` (`role.go:34`), `member.remove` (`admin.go:188`),
  `server.update` (`serverupdate.go:75`), `server.auto_update.set` (`:140`),
  `server.run_limits` when it sets (`run_limits.go:67-70`),
  `workspace.owner.set` (`workspace_access.go:273`), `server.edge.claimcode`
  (`server_edge.go:102`).
- A method that mints a credential also calls
  `requireApprovedCaller(ctx, method, true)` (`server_edge.go:105`): a caller on
  an edge device must be on an approved one, and a connector that only signed
  in at the edge is refused (`owner.go:166-196`).
- The built-in assistant is told apart by `fromAssistant(ctx)`
  (`internal/sshd/local.go:35-45`); `autoAllowClient` refuses it outright
  (`internal/sshd/auto_allow.go:34-37`). That is the pattern for review §10's
  "refuse the method to … the assistant's tool socket" (:387-389). Slack and
  approval rules: not read.

### Audit

- `dispatch` calls `auditCall` after every handler (`control.go:326-338`).
- What is kept (`internal/sshd/audit.go:105-139`): every write by a connector
  or the assistant, and every call of `auditedMethods` whoever makes it
  (`audit.go:47-66`). A dashboard or CLI call of a method **not** in that map
  is not recorded (`audit.go:137-139`). `server.release_channel.set`,
  `server.run_limits` and `server.capacity` are not in the map.
- So host mutations are audited only if each method is added to
  `auditedMethods`, and marked as a security entry by `noteChange(ctx)`
  (`audit.go:88-95`; used at `workspace_access.go:134`, `:245`, `:299`).
- An entry holds ids, never params (`audit.go:107-108`). The target is picked
  from named param fields (`audit.go:140-181`): `run_id`, `id`,
  `connector_id`, `member_id`, `device_id`, `proposal_id`, `state`. A host id
  needs a field there and a `case`. Table: `audit` (`migrate.go:2233`).

---

## E. Roles, per-member and per-workspace settings, migrations

### Super admin

- `RoleSuperAdmin Role = "super_admin"` (`internal/domain/domain.go:432`);
  `Role.Admin()` is admin or super admin (`domain.go:440`).
- Capability `permissions.ServerAdmin`: "server-wide administration … super
  admins only" (`internal/permissions/permissions.go:77-79`); a super admin
  passes every check (`permissions.go:159-161`), anyone else gets `this
  requires the super_admin role` (`:175-176`).
- Checks: `requireSuperAdmin` (`admin.go:40`), `superAdmin` for shaping a
  result (`internal/sshd/workspace_scope.go:48-51`), `registerGuarded` for a
  capability with a target (`internal/sshd/guard.go:96-121`).
- Created: first key or tailnet login on a fresh server (`server.go:464-469`,
  `whois.go:235-238`); `cloudfield-server member role` (`member.go:42-72`);
  migration v111 promoted the earliest admin (`migrate.go:2596-2620`).

### Per-member settings

- `internal/preference` is **not** a settings store. It is the assistant's
  free-text preferences: `member_preferences(id, member_id, workspace_id, text
  CHECK length 1..500, enabled, …)` (`migrate.go:2254-2265`, v95), service at
  `internal/preference/preference.go:34`, store at
  `internal/store/preference.go:26-39`. Not a model for an allow list.
- Closest per-member rows: `child_settings` keyed by `member_id` with a JSON
  array column `off` of `{harness, account_member_id}` (`migrate.go:2055-2065`;
  `off` added v112, `:2649-2653`; read/write
  `internal/store/children.go:359-393`), and `launch_defaults`, one row per
  member (`migrate.go:2192-2202`, v91).
- A JSON list of ids is rewritten by string replace when two members merge
  (`internal/store/merge_rows.go:65-66`). A join table is cleaner.

### Per-workspace allow list, closest example

- `workspace_grants(workspace_id, member_id, granted_by, created_at, PRIMARY
  KEY (workspace_id, member_id))`, both columns `REFERENCES … ON DELETE
  CASCADE`, index on `member_id` (`migrate.go:2613-2620`, v111).
- Store: `internal/store/workspace_access.go` (`ListWorkspaceGrants` :84,
  `GrantWorkspace` :148, `RevokeWorkspaceGrant` :174), behind an interface of
  its own (`WorkspaceAccessStore`, `:15`).
- Handlers: `internal/sshd/workspace_access.go:21-26` (list, grant, revoke,
  owner set), each with a capability check (`:37`, `:95`, `:160`, `:273`),
  `noteChange` and an event (`publishAccess`, `:312-318`). All three mutations
  are in `auditedMethods` (`audit.go:61-63`).
- Server-wide numbers a super admin sets: `server_run_limits`
  (`migrate.go:2207`, v92), handler `run_limits.go:58-70`.

### What a new member-keyed or workspace-keyed table must also touch

- Member merge: every table naming a member has a step in
  `internal/store/merge_rows.go:42-75` (`UPDATE OR IGNORE … SET member_id`,
  then `DELETE`). A `host_members` table needs one.
- Member removal: `DeleteMember` (`internal/store/sqlite.go:823`, not read
  past its signature); `ON DELETE CASCADE` on the foreign key covers rows.
- Workspace deletion: cascade likewise.

### Migration conventions

- `migrations` is an append-only `[]string`; "Entry i applies schema version
  i+1. Never edit an entry that has shipped" (`migrate.go:15-18`). Each entry
  has a `// vN:` comment saying why (for example `:2840-2841`).
- **Current highest version: 125** (`migrate.go:2840-2844`; script count 125).
  `SchemaVersion()` is `len(migrations)` and goes into the release manifest
  (`migrate.go:2869-2871`). Next free is 126; step 1a is expected to take
  numbers first, so re-check right before merge.
- Extra rules: `existingDatabaseMigrations` runs only on a database that
  predates the migrator (`migrate.go:2847-2854`); versions that drop a
  referenced table are listed in `foreignKeysOffMigrations`
  (`migrate.go:2865-2867`); a CHECK changes only by rebuilding the table
  (`migrate.go:2805-2808`), so every stored enum should be complete on day one.
- Times are integers (`created_at INTEGER NOT NULL`, nanoseconds in v111's
  backfill, `migrate.go:2627`); enums are `TEXT … CHECK (x IN (…))`
  (`migrate.go:2760`, `:2783`).
- Tests: open a database at version n-1 with `openLegacy(t, path,
  len(migrations)-1)` (`internal/store/workspace_migration_test.go:28-38`;
  used at `internal/store/account_test.go:163`), seed, `Open`, assert; and
  assert `max(version) == len(migrations)`
  (`internal/store/cost_test.go:530-534`).

---

## F. Tailscale

- Resolver interface: `WhoIs(ctx, remoteAddr) (WhoIsIdentity, error)`
  (`whois.go:38-40`). Real one: `LocalWhoIs`, one GET to tailscaled's LocalAPI
  over its unix socket, `/localapi/v0/whois?proto=tcp&addr=…`
  (`whois.go:45-52`, `:73-75`); socket `/var/run/tailscale/tailscaled.sock`
  (`whois.go:43`).
- It is configured only if that socket exists **when the server starts**
  (`internal/server/server.go:539-543`); otherwise `WhoIs` is nil and there is
  no tailnet auth at all (`sshd/server.go:100-104`, `:351`).
- What is decoded: `Node.StableID`, `Node.Tags`, `UserProfile.LoginName`
  (`whois.go:89-97`). What is kept: `Login`, `NodeID`, `Tagged bool`
  (`whois.go:24-33`). **The tag names are dropped** (`whois.go:101-106`):
  tagged when `len(Tags) > 0` or the login is `tagged-devices` (`:102`).
- "Refuses to identify a tagged node" in code: `tailnetIdentity` returns
  `ErrTaggedNode` when `id.Tagged || id.Login == ""` (`whois.go:160-176`).
  `authenticateTailnet` turns that into the banner `tagged tailnet node; key
  authentication required` and the client falls back to its key
  (`whois.go:131-136`). `docs/networking.md:101-102` says the same.
- One choke point for both identity paths: SSH `none`
  (`whois.go:130`) and the tailnet dashboard, `TailnetMember`
  (`whois.go:197-203`, called from `internal/servergw/servergw.go:73`), both go
  through `tailnetIdentity`. "The primary gives no tailnet identity to an
  address registered as a host" (plan :388-389) is one check there, given a
  set of host addresses to compare with.
- What the plan's three rules need that is not there:
  - "The primary checks the tag itself, at the join and at every connection"
    (plan :386-388): `WhoIsIdentity` must carry the tags or a named-tag match;
    today only a boolean survives.
  - A primary with no tailscaled socket at start has no resolver, so it cannot
    tell a tailnet address from any other. The check has to fail closed or be
    scoped to "when a resolver exists"; the plan does not say which.
  - The fresh-server bootstrap calls `WhoIs` directly and accepts any answer,
    tagged included (`server.go:395-401`). Not a host path, since a primary
    with a host has members.
- `tailnet-require-key` already makes every tailnet connection present a key
  (`whois.go:144-149`); it does not stop the dashboard path, which is refused
  as a whole instead (`whois.go:212-214`).

---

## G. Proposal

Tables, one additive migration (v126 today; take the next free number):

```sql
CREATE TABLE hosts (
  id TEXT PRIMARY KEY, name TEXT NOT NULL,
  public_key TEXT NOT NULL UNIQUE,          -- canonical line, as normalizePublicKey
  state TEXT NOT NULL CHECK (state IN ('joined','on','off','suspected','removed')),
  session_cap INTEGER NOT NULL DEFAULT 0,   -- 0 = takes none
  joined_at INTEGER NOT NULL, joined_addr TEXT NOT NULL DEFAULT '',
  tailnet_node TEXT NOT NULL DEFAULT '',
  enabled_by TEXT NOT NULL DEFAULT '', enabled_at INTEGER,
  release TEXT NOT NULL DEFAULT '', protocol INTEGER NOT NULL DEFAULT 0,
  last_report TEXT NOT NULL DEFAULT '', last_seen_at INTEGER, removed_at INTEGER);
CREATE TABLE host_join_codes (              -- one current code, like claim.json
  id INTEGER PRIMARY KEY CHECK (id = 1), hash TEXT NOT NULL,
  expires_at INTEGER NOT NULL, attempts_left INTEGER NOT NULL);
CREATE TABLE host_workspaces (host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  allowed_by TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY (host_id, workspace_id));
CREATE TABLE host_members (host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL, PRIMARY KEY (host_id, member_id));
```

Key uniqueness across `members.public_key`, `member_devices.credential` and
`hosts.public_key`: three `BEFORE INSERT/UPDATE` triggers that `RAISE(ABORT)`,
in the same migration. The join code lives in the database, not a file: the
command writes it with `store.Open` as `member role` does, and the server
reads it per attempt.

Reserved SSH user names: `host` for a link and `host-join:<code>` for the
join (code shape `<server id>-<secret>`, from `claim.go`). No colon clash with
`invite:`, `join:`, `claim:` or `<provider>:<subject>`.

Pull requests, each inert on a server with no host row:

1. **Store.** `internal/store/migrate.go`, new `internal/store/hosts.go`
   (+ test, legacy-open migration test), `internal/domain` host types,
   one step in `internal/store/merge_rows.go`.
2. **Join on the primary.** New `cmd/aether-server/host.go` (`host join-code`),
   `main.go` (case, help, usage); new `internal/sshd/host.go` (user parse,
   key lookup, code spend after the signature, host handler with a heartbeat
   channel only); edits at `sshd/server.go:360` and `:664`, `whois.go:127` and
   `:167` (tags kept, host user and host address refused); new
   `internal/hostproto` (version, minimum, messages).
3. **The host side.** `host join` and `host serve` in `cmd/aether-server/host.go`,
   new `internal/hostlink` (pinned dial, backoff, two connections, heartbeat
   timed on the host, `MeasureMachine` reports, status file), a `primary`
   option in `serveFlags`, refusal of a data directory with `aether.db`.
4. **Control methods.** `internal/protocol/hosts.go`, `internal/sshd/hosts.go`:
   `host.list` (any member, redacted as `server.capacity` is), `host.set`
   (on/off, cap), `host.remove`, `host.workspace.allow|withdraw` (super admin),
   `host.member.allow|withdraw` (self); `audit.go` map and target; refuse
   `fromAssistant`; `requireApprovedCaller`; none in `connector_scope.go`.
5. **Dashboard and guides.** `web/src/lib/api.ts`, `types.ts`,
   `routes/settings/machines.tsx`, `registry.ts`, the e2e spec,
   `docs/dashboard-frontend.md`, `docs/install.md`, `docs/security.md`,
   `docs/networking.md`.

Placement reading the lists is 1c/1d; 1b stores and shows them.

---

## Where the code is harder than the plan's 1b assumes

1. `serveConn` is member code from `resolve` on (`server.go:685-731`). A host
   handler is a branch before it, not a new `resolve`.
2. Tailnet sign-in is the first auth attempt and ignores the user name
   (`whois.go:123-124`, `:127-158`). The reserved name must be refused there
   too, and tags are not kept (`whois.go:101-106`).
3. No cross-table key uniqueness exists (`migrate.go:91`, `:1351`).
4. No outbound SSH dialer or shared reconnect helper exists in the server
   binary; the edge connector is a WebSocket (`session.go:141`).
5. A host cannot run through `server.New` (`server/server.go:326`, `:344`),
   and the unit requires Docker (`unit.go:48`).
6. "The updater that exists" (plan :861-862) keeps its channel, auto-update
   rule and pending update in the database (`server_update_state`,
   `migrate.go:589`; `internal/serverupdate/autoupdate.go:163-214`;
   `internal/store/serverupdate.go:439-451`), and a start commits its trial
   through the store (`main.go:536`). A host has no database.
7. Dashboard and CLI calls are not audited unless the method is listed
   (`audit.go:47-66`, `:137-139`).
8. A claim code can also be issued over RPC (`server_edge.go:98-125`), so
   "like `edge claim-code`" does not by itself mean console-only.
9. `store.Open` migrates (`sqlite.go:67`): `host join-code` from a newer
   binary migrates a running server's database, as `member role` does.
10. `server.capacity` is one machine with no id
    (`internal/protocol/capacity.go:10-53`), and the
    page renders one `Machine` (`machines.tsx:109`). A list is a new method
    and a page restructure, not a field.
