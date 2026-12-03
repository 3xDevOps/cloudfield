# Step 1b contract (lead's decisions; builders implement against this)

Written 2026-12-03 by the lead, run-nkzzwddagp. If the code gives a reason to
change something here, tell the lead before you diverge: four sessions build
against it at once. `seam-1b.md` beside this file maps today's code.

Words: **primary** = the Cloudfield server as today plus the host list.
**host** = a machine that runs session VMs for a primary; no database, no
members, no dashboard. **link** = the SSH connections a host dials to the
primary. Introduce each where it first appears in docs and copy.

Rule for every pull request: a server with no host row behaves exactly as
today. Prove it with a test.

## Packages

| Package | Holds | Pull request |
| --- | --- | --- |
| `internal/hostproto` | protocol version and minimum, reserved SSH names, channel types, `host.proto` + generated code, join code format | B1 |
| `internal/store/hosts.go`, `internal/domain` host types, migration | the tables below | B1 |
| `internal/protocol/hosts.go` | control-method names and wire structs below | B1 |
| `internal/sshd/host*.go` | primary side: auth, join spend, link handler, tailnet rules | B2 |
| `cmd/aether-server/host.go` | `host join-code` (B2), `host join`, `host serve`, `host status` (B3) | B2, B3 |
| `internal/hostlink` | host side: pinned dial, redial owner, heartbeat, reports | B3 |
| `internal/sshd/hosts.go` | control methods | B4 |
| `web/` Machines page | B5 |

## Database (one additive migration, in B1)

```sql
CREATE TABLE hosts (
  id TEXT PRIMARY KEY,                       -- "host-" + 10 chars, as other ids
  name TEXT NOT NULL,                        -- the host's hostname at join; a super admin may rename
  public_key TEXT NOT NULL UNIQUE,           -- canonical line, as normalizePublicKey
  mode TEXT NOT NULL DEFAULT 'joined' CHECK (mode IN ('joined','named','on','off')),
  session_cap INTEGER NOT NULL DEFAULT 0,    -- most sessions it may hold; 0 = none
  joined_at INTEGER NOT NULL,
  joined_addr TEXT NOT NULL DEFAULT '',
  enabled_by TEXT NOT NULL DEFAULT '',       -- member who first left 'joined'
  enabled_at INTEGER,
  release TEXT NOT NULL DEFAULT '',          -- last hello
  protocol INTEGER NOT NULL DEFAULT 0,       -- last hello
  last_seen_at INTEGER,                      -- last heartbeat the primary answered
  last_addr TEXT NOT NULL DEFAULT '',
  removed_at INTEGER,                        -- removed hosts stay as rows; their key is refused
  lost_at INTEGER                            -- 1c: declared lost
);
CREATE TABLE host_join_codes (               -- at most one current code
  id INTEGER PRIMARY KEY CHECK (id = 1),
  hash TEXT NOT NULL, expires_at INTEGER NOT NULL, attempts_left INTEGER NOT NULL);
CREATE TABLE host_workspaces (
  host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  allowed_by TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY (host_id, workspace_id));
CREATE TABLE host_members (                  -- a member lets this host serve their home
  host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (host_id, member_id));
```

- Modes: `joined` (new; the primary sends it nothing), `named` (takes a
  session only when the launch names it), `on` (placement may choose it, from
  step 1d; until then it behaves as `named`), `off` (keeps its VMs, takes no
  new session). Leaving `joined` is the act that follows the fingerprint
  check and is super-admin only.
- A host's key is kept apart from people's keys, four directions: a
  member's key or a device's credential is never a host's key, and a host's
  key (removed hosts included) is never a member's or a device's. Member
  versus device stays as today (decided in #1437's review: adding it would
  refuse sign-ins on a server with no host). Enforced in the store writes,
  inside each write's transaction.
- The host's last report (memory, disk, VMs) is not stored: the primary keeps
  it in memory per connected host. `last_seen_at` is written at most once a
  minute and on disconnect.
- Member merge and delete (`merge_rows.go`, member remove) and workspace
  delete must handle the two list tables; `ON DELETE CASCADE` covers delete,
  merge needs a step.

## The join code

- Format and rules are the edge claim code's (`internal/edge/proto/claim.go`):
  `<server id>-<secret>`, single use, 30 minutes, 5 attempts, only its hash
  stored. `hostproto` owns `NewJoinCode`, `ParseJoinCode`, `HashJoinCode`.
- `sudo cloudfield-server host join-code [--address <host:port>]` prints the
  code and the primary's address on the machine itself, as root, writing the
  row with `store.Open` beside a running server (as `member role` does). No
  RPC issues a join code. The command refuses to run when the database's
  schema is older than the binary's (it must not migrate a running server):
  check `schema_migrations` read-only first and say "update the server first".
- The code is never a command argument on the host: `host join` reads it from
  the terminal (no echo) or stdin.

## SSH identity

- Reserved user names, in `hostproto`: `host` (a link) and
  `host-join:<code>` (the join). A connection with either name is a host
  connection and nothing else: it never reaches member lookup, the fresh
  server bootstrap, invites, the tailnet `none` path, `resolve`,
  `checkConnIdentity`, approvals, `handleSession` or `handleDirectTCPIP`.
  A connection with any other user name that presents a host's key is
  refused. The edge path already refuses these names (account mismatch); add
  a test that says so.
- `host-join:<code>`: public key auth with the host's new key. The code's
  attempt is spent only after the signature verified
  (`VerifiedPublicKeyCallback`, as `edge.go` does). On success the primary
  inserts the `hosts` row (mode `joined`) in the same transaction that
  deletes the code, and the connection continues as that host.
- `host`: public key auth; the key must be a row with `removed_at IS NULL`.
  A removed or unknown key gets the banner `this machine is not a host of
  this server` and is closed.
- Tailnet: when WhoIs resolves the connection's address, the node must be
  tagged, at the join and at every connection, or the banner is `a host on a
  tailnet must be a tagged node`. `authenticateTailnet` refuses both reserved
  names, and gives no identity to an address that is the `last_addr` of a
  host that is not removed. With no resolver configured none of this runs.
- The host pins the primary: the join code carries the server id, and every
  dial (join and each redial) checks the primary's host key against it with
  `edgeproto.HostKeyMatches` in the host key callback, before the host
  authenticates. A mismatch is a refusal, not a retry.

## The link (protocol version 1, minimum 1)

Two SSH connections per host, both as user `host`:

- **control**: the host opens one channel of type `cloudfield-host-up@1`.
  On it the host is a gRPC *client* and the primary a gRPC *server* of
  service `hostproto.Primary` (below). Wrap the `ssh.Channel` as a `net.Conn`
  (deadlines are no-ops; closing the conn closes the channel).
- **bulk**: the host opens one channel of type `cloudfield-host-bulk@1`.
  Nothing is sent on it in 1b; the primary accepts it and holds it. Step 1c
  sends images and packs there.
- Step 1c adds `cloudfield-host-down@1` (the primary is the gRPC client of
  service `Host` served by the host, for numbered calls) and
  `cloudfield-host-stream@1` (a tunnel stream to a VM port), both opened by
  the host at the primary's request. Do not build them in 1b; do not accept
  unknown channel types (`UnknownChannelType`). Global requests are answered
  false, as today.
- One control and one bulk connection per host key. A second control
  connection for a key that already has a live one (a heartbeat answered
  within the grace period) is not served: it is closed with the banner
  `another machine is connected with this host's key`, and the host row
  shows `second_connection_at` in memory for the Machines page. If the first
  one is past the grace period, the new one replaces it.
- Connection budget: host connections use the same handshake budget as
  members; a host's two connections count against a per-host cap of 2, not
  against members' 64.

```proto
syntax = "proto3";
package cloudfield.host.v1;
option go_package = "github.com/3xDevOps/cloudfield/internal/hostproto/hostpb"; // match the module path in go.mod

service Primary {
  // First call on every control connection. The primary refuses a protocol
  // below its minimum with FAILED_PRECONDITION and the text to show.
  rpc Hello(HelloRequest) returns (HelloReply);
  // Sent every 2 s. The link is up, on the host's clock, while an answer
  // arrived within the grace period.
  rpc Heartbeat(HeartbeatRequest) returns (HeartbeatReply);
  // Sent every 5 s and on change.
  rpc Report(MachineReport) returns (ReportReply);
}
message HelloRequest {
  int32 protocol = 1; int32 min_protocol = 2;
  string release = 3;      // version.String()
  string hostname = 4;
  string boot_id = 5;      // /proc/sys/kernel/random/boot_id
}
message HelloReply {
  string host_id = 1; string server_id = 2;
  int32 protocol = 3; int32 min_protocol = 4; string release = 5;
  string mode = 6;         // joined | named | on | off
  int32 grace_seconds = 7; // 30
}
message HeartbeatRequest { uint64 seq = 1; int64 last_rtt_micros = 2; }
message HeartbeatReply  { uint64 seq = 1; string mode = 2; }
message MachineReport {
  uint64 mem_total_bytes = 1; uint64 mem_available_bytes = 2; uint64 mem_floor_bytes = 3;
  double stall_avg60 = 4; bool stall_measured = 5;
  uint64 disk_total_bytes = 6; uint64 disk_free_bytes = 7; uint64 disk_floor_bytes = 8;
  int32 cpu_count = 9; double load1 = 10;
  int32 vms_awake = 11; int32 vms_paused = 12; int32 vms_frozen = 13; int32 vms_saved = 14;
  bool kvm = 15; string vm_host_error = 16; // why this machine cannot run session VMs, if it cannot
}
message ReportReply {}
```

- Fill `MachineReport` from `scheduler.MeasureMachine` where it applies; the
  VM counts are 0 in 1b.
- The primary derives a host's **link state** in memory: `connected`
  (heartbeat answered within the grace period) or `unreachable` with
  `since`. A report older than the grace period, timed by when the primary
  received it, is not shown as current.
- The host owns redials (`internal/hostlink`): one loop per link. A quiet
  link is probed with a heartbeat before it is replaced. Not reachable
  (dial, timeout, reset): retry with jittered backoff from 1 s to 30 s.
  Refused (key unknown or removed, protocol below the minimum, a second copy
  of the key, primary key mismatch): stop retrying fast, keep the reason,
  try again every 5 minutes, and show the real text in `host status` and the
  journal.

## The host process

- `sudo cloudfield-server host join [--data-dir <dir>]` on a machine that is
  not a Cloudfield server: refuses a data directory that holds `aether.db`
  or `homes/`; reads the code; shows the primary's address and server id and
  asks before joining (`--yes` for scripts); creates the host key at
  `<data-dir>/ssh/host_ed25519_key` (`LoadOrCreateHostKey`); joins; writes
  `<data-dir>/host/link.json` (primary address, server id, host id; mode
  0600); installs and starts the unit `aether-host.service`
  (`ExecStart=/usr/local/bin/aether-server host serve --data-dir <dir>`, no
  `Requires=docker.service`); prints the host key's SHA256 fingerprint and
  "compare it in Settings → Machines before you turn this machine on".
- `cloudfield-server host serve`: runs `hostlink`. Never calls `server.New`.
- `cloudfield-server host status`: reads a status file `hostlink` writes
  (`<data-dir>/host/status.json`): link state, round trip, last refusal
  text, mode, the primary's release.
- VM host prerequisites (`vm install`) are checked and reported in
  `MachineReport.kvm`/`vm_host_error` in 1b; installing them on a host is
  step 1c.

## Control methods (B4), wire structs in `internal/protocol/hosts.go` (B1)

| Method | Who | Does |
| --- | --- | --- |
| `host.list` | any member | every host not removed: id, name, fingerprint (SHA256), mode, session cap, release, protocol, link state and since, round trip (ms), last report and its age, joined at, whether this member allows it, and for a super admin the allowed workspace ids. A non-admin sees what `server.capacity` shows a non-admin, no addresses |
| `host.set` | super admin | name, mode (`named`, `on`, `off`; never back to `joined`), session cap |
| `host.remove` | super admin | sets `removed_at`, closes its connections |
| `host.workspace.set` | super admin | allow or withdraw one workspace |
| `host.member.set` | the member, for themselves | allow or withdraw one host for their home |

All four mutations: `requireApprovedCaller`, refused `fromAssistant`, not in
`connector_scope.go`, listed in `auditedMethods` with the host as target.
`host.list` is not exposed to the connector in 1b.

```go
type Host struct {
	ID string `json:"id"`; Name string `json:"name"`; Fingerprint string `json:"fingerprint"`
	Mode string `json:"mode"`; SessionCap int `json:"session_cap"`
	Release string `json:"release,omitempty"`; Protocol int `json:"protocol,omitempty"`
	Link string `json:"link"` // connected | unreachable | never
	LinkSince *time.Time `json:"link_since,omitempty"`
	RoundTripMillis float64 `json:"round_trip_ms,omitempty"`
	NeedsUpdate bool `json:"needs_update,omitempty"` // protocol accepted, release older than the primary's
	SecondConnectionAt *time.Time `json:"second_connection_at,omitempty"`
	Report *HostReport `json:"report,omitempty"`     // nil when older than the grace period
	ReportAt *time.Time `json:"report_at,omitempty"`
	JoinedAt time.Time `json:"joined_at"`
	HomeAllowed bool `json:"home_allowed"`           // the caller's own switch
	Workspaces []string `json:"workspaces,omitempty"` // super admin only
}
```

`HostReport` mirrors `MachineReport` in JSON with the same field names.

## Dashboard (B5)

**Settings → Machines** keeps the primary's card as it is (labelled "This
server (primary)" once a host exists) and lists hosts under it: name,
fingerprint, link state with the real refusal or "unreachable since", round
trip, memory and disk from the report, release with *needs update*, mode as
a visible three-way control (Off, Only when named, On) for a super admin,
the session cap, the workspace allow list, Remove; and for every member
their own switch "Let this machine serve my home" with one line on what
that means (a machine that serves your home can read and write your agent
logins). A `joined` host shows "Joined, not taking sessions" and the
fingerprint to compare before any control is enabled. With no host the page
is exactly today's. docs/styles.md; design review loop; dark mode; real
errors.

## Out of 1b (do not build)

Numbered calls, tunnel streams, anything that starts a VM on a host,
placement, the group freeze, images, the `machine` shown on a session.
