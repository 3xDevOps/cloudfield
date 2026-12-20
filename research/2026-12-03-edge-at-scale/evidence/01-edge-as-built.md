# 01. The Cloudfield edge as built

Read on 2026-12-03 at commit `6f177c29b` (branch head of this checkout).
Every claim cites a file and line of this repository, or a pull request read
with `gh pr view` / `gh pr diff` on 2026-12-03. No measurement was run for
this part; `nproc` in this sandbox is 8. "Inference" marks a conclusion drawn
from code that no document states. "Not established" marks what the
repository does not say.

Short names used below: `relay/` is `internal/edge/relay/`, `service/` is
`internal/edge/service/`, `store/` is `internal/edge/store/`, `proto/` is
`internal/edge/proto/`, `agent/` is `internal/edge/agent/`, `client/` is
`internal/edge/client/`, `regional/` is `internal/edge/regional/`, `cmd/` is
`cmd/aether-edge/`.

## 1. What runs where

### One process, one data directory

| Piece | What it is | Evidence |
| --- | --- | --- |
| The edge | One static Linux binary, `aether-edge serve`, amd64 or arm64, with an embedded SQLite database | docs/edge.md:920-921; images/edge/Dockerfile:32 (`CGO_ENABLED=0`), :39 (distroless static), :48 (uid 65532) |
| Sign-in origin and relay origin | Two host names served by the same process and the same HTTP handler, picked by the request's `Host` | service/service.go:431-534; docs/plans/2026-09-28-edge-access-policies.md §1 item 8 ("One process serves both") |
| Address pairs | More pairs of (sign-in origin, relay origin), each with its own GitHub OAuth app, served by the same process; at most 16 relay origins | docs/edge.md:1175-1206; relay/relay.go:272-274; proto/control.go:100 (`MaxRelayOrigins = 16`) |
| `edge.db` | SQLite file in the data directory (default `/var/lib/aether-edge`) | service/service.go:333; docs/edge.md:1987-1991 |
| `edge_key` | Ed25519 signing key, OpenSSH format, mode 0600, made on first start only when the database holds no account or server | service/key.go:22-43; docs/edge.md:1993-1999 |
| Metrics listener | A second HTTP listener, loopback only, default `127.0.0.1:9464`: `/metrics`, `/healthz`, `/readyz` | cmd/metrics.go:29-68; cmd/options.go:493; docs/edge.md:1160 |
| TLS | Either a reverse proxy ends TLS and passes plain HTTP to `--proxy-listen` (packaged unit expects nginx; the Compose file uses Traefik), or the edge listens on `:443` with its own Let's Encrypt certificates (TLS-ALPN-01, cache in `<data>/acme/`) | docs/edge.md:925-928, 962-1011; cmd/main.go:173-199, 297-312; packaging/edge/compose.yaml:1-3, 48-53 |
| Regional relay | `aether-edge relay`, a separate process on a host of its own. No database, no signing key, no device token; holds the edge's public key and its own TLS certificate | docs/edge.md:1505-1511, 1577-1589; regional/regional.go:1-6; cmd/relay.go:144-149 (refuses a data directory holding `edge.db` or `edge_key`) |

The hosted edge follows the `stable` channel "like any host left on the
default" (docs/edge.md:2093-2094). Its host, provider, size and proxy are
**not established** in the repository.

### Can two edge processes serve the same `edge.db`?

No.

- `serve` takes an exclusive `flock` on `<data>/edge.lock` without waiting
  and exits with "one edge per data directory" when another process holds it
  (cmd/main.go:123-126; cmd/lock_unix.go:22-34; cmd/data.go:26-34).
- `flock` does not lock across NFS; the docs say to keep the directory on a
  local file system (cmd/lock_unix.go:20-21; docs/edge.md:1990-1991).
- Operator commands (`servers`, `accounts`) may open `edge.db` beside a
  running edge: they find `edge.lock` held, then open the database without
  migrating (`OpenCurrent`) under a shared `edge.db.lock`
  (cmd/admin.go:130-148; store/edgestore.go:68-86). So a second writer
  process exists by design, but only for short operator commands.

### Can two edge processes serve the same origin?

Nothing in the repository supports it, and the code prevents it from working.
(Inference from the code below; no document discusses it.)

- The registry of control connections is a Go map in one process
  (`Relay.servers`, relay/relay.go:190). A client connect looks the server up
  in that map and answers `server is not connected to the edge` when it is
  absent (relay/connect.go:394-397). A client that reached process B for a
  server enrolled at process A would be refused.
- Each new enrollment replaces the older registration of the same server id
  in that map only (relay/control.go:226-227, 245-246). Two processes would
  each hold one.
- Grants, tickets and passes are signed or checked per process
  (relay/connect.go:268-269, 298-317); the data socket's ticket hash lives in
  `Relay.conns` (relay/connect.go:499-513).
- Rate limiters, the egress meter and the pacer are per process (below).
- The docs require that "no other proxy or load balancer may sit between
  clients and the edge's own proxy" because limits count client addresses
  (docs/edge.md:933-934).

### State that lives only in memory

All in the one `aether-edge serve` process.

| State | Where | What a restart loses |
| --- | --- | --- |
| Registry of control connections (`servers`) | relay/relay.go:190; relay/control.go:36-72 | Every control connection. Each server dials again (section 2) |
| Open connections (`conns`): every SSH splice, claim connection, KindHTTP connection and every record of a connection a regional relay carries | relay/relay.go:191; relay/connect.go:24-47 | Every connection the edge carries ends (2 s grace on a clean stop, relay/relay.go:154-156, 657-683). Records of carried connections are gone, so each server closes its connections at relays when it next enrolls and gets an empty `carried` (relay/relay.go:623-625; agent/relay.go:183-209) |
| Each server's chosen regional relay (`home`) | relay/control.go:68-71, 490-498 | Relearned from the server's next `home` message |
| Pooled KindHTTP connections | relay/relay.go:359-365 | Reopened on demand |
| MCP requests waiting (`httpWaiting`) and bodies they hold | relay/relay.go:192-194; relay/http.go:373-421 | Requests in flight fail |
| Away list (`away`): claimed servers gone within the last 30 s | relay/relay.go:198-201; relay/control.go:347-357 | A request to a server that has not enrolled yet gets 503 at once instead of waiting |
| Claim grants (`claims`), valid 60 s | relay/relay.go:202-204; relay/connect.go:49-60, 285-292 | A claim in flight must be made again |
| Queued directory writes (`directories`) | relay/relay.go:205-207; relay/control.go:668-701 | Resent: a server pushes its directory at each new session (agent/session.go:603-617) |
| Revocation passes running (`revoking`) | relay/relay.go:208-210 | Nothing lasting |
| Connector-use marks (`connectorUsed`) | relay/relay.go:211-218 | The next connector request records again |
| Grace timers for carried connections (`carriedDrops`) | relay/relay.go:232-235 | With the records above |
| Regional relay probe state: up/down, last byte total, hand-off count | relay/regionals.go:53-60 | First probe after start only records the relay's byte total; bytes a relay copied between the last probe before the restart and that one are not counted (relay/regionals.go:102-111; docs/edge.md:1974-1976) |
| Open-connection count per client address block | internal/edge/addrlimit/addrlimit.go:19-23; relay/relay.go:223 | Counts restart at zero |
| Egress bytes not yet saved (`egressMeter.pending`) | relay/splice.go:123-129 | Saved every minute and at a clean stop (relay/relay.go:137, 651; relay/splice.go:177-193). An unclean stop loses up to one minute of counted bytes |
| The pacer's next send time | relay/splice.go:75-92 | Nothing lasting |
| All token-bucket rate limiters (sign-in, device start, poll, code, claim, choose, token) | service/service.go:229-247, 301-311; service/limit.go:24-32 | Buckets are full again. privacy.md says the same: "in memory only; nothing is written" (docs/privacy.md:333-334) |
| Reviewer account lock and the 4 password-check slots | service/service.go:249-253; service/reviewer.go:28-32 | "The lock lives in memory, so a restart lifts it" (docs/edge.md:833-834) |
| Counters: refusals by reason, connector requests, bytes relayed since start, device logins, GitHub errors, hand-offs, retired requests | relay/relay.go:249-253; service/service.go:106, 213 | Counters restart at zero |
| Retired hosts' certificates read from the ACME cache | cmd/main.go:342-362 | Read again |

Not in memory (so they survive a restart): accounts, browser sessions,
pending device sign-ins (`device_authorizations`), device tokens, claimed
servers and owners, directories, owed deletions, blocks, monthly egress
(store/edgestore.go:156-327). A browser sign-in in progress is held in a
cookie, not in the process (service/oauth.go:89-105, 160-175).

On the server side, the connector assertion nonces are in the server's
memory (docs/edge.md:777-779). That is server state, not edge state.

## 2. The wire

### Server enrollment and the control connection

| Step | Detail | Evidence |
| --- | --- | --- |
| Transport | The server dials out: WebSocket to `wss://<relay>/v1/server/control`, text frames, JSON messages, compression off, read limit 1 MiB | proto/api.go:34; relay/control.go:132-159; relay/relay.go:410-412; proto/control.go:15; agent/session.go:228-241 |
| Handshake | Edge sends `challenge{version, nonce, origin}`; server answers `hello` signed with its SSH host key over the origin it dialed; edge verifies, derives the server id, answers `ready`. 10 s limit on the edge, 10 s per read on the server | relay/control.go:163-203, 258-263; relay/relay.go:128; agent/session.go:243-334; agent/agent.go:74 |
| Replacement | A newer registration of the same id replaces the older, which is closed with "replaced by a newer connection of this server" | relay/control.go:226-227, 245-246, 22 |
| `ready` carries | server id, claimed/unclaimed, the edge's public key, every relay origin when the edge has more than one (none listed otherwise), signed notices, the list of regional relays | relay/control.go:258-260; relay/relay.go:163-166, 299-302 |
| `carried` | Sent right after `ready` to a server at protocol 7 or later: the connection ids the edge holds for it at regional relays | relay/control.go:264-280 |
| Pings | Each side sends `ping` every 20 s; the other answers `pong` | proto/limits.go:54; relay/control.go:442-456, 460-461; agent/session.go:452-465, 647-652 |
| Silence | The edge closes a control connection silent for 60 s; the server ends a session when the edge is silent for 60 s | proto/limits.go:55; relay/control.go:410-415; agent/session.go:186-194, 635 |
| Write timeout | 10 s on each side; an `open` or `close_conn` the edge cannot write ends that control connection | relay/relay.go:129; relay/connect.go:439-446, 343-348 |
| Reconnect | The server never gives up. Wait = 1 s + random(backoff). Backoff starts at 1 s, doubles after every session end or failed dial, tops at 59 s, and resets only after a session that lasted 60 s or more | agent/agent.go:185-225; proto/limits.go:56-57 |
| Drain hint | On a clean stop the edge sends `drain{retry_after_ms: 3000, jitter_ms: 5000}` to every server. The server waits at least 3 s plus random(5 s), each part clamped to 60 s; the hint only lengthens the backoff wait | relay/relay.go:149-153, 636-646; agent/session.go:28-45; agent/agent.go:209-214 |
| Unclaimed server | Holds a control connection for 30 min at most and gets claim connections only | proto/limits.go:26-28; relay/control.go:399-407; relay/connect.go:399-401 |
| Directory | A claimed server pushes its member and invitation list (at most 1000 entries); the edge stores one server's directory at most once per 5 s | proto/control.go:18; relay/relay.go:131-136; relay/control.go:668-711 |

### Client connection (SSH)

1. The client dials `wss://<relay>/v1/connect/<server id>` with
   `Authorization: Bearer <device token>` and `Aether-Edge-Version`
   (client/dial.go:101-116; proto/api.go:36). It is an HTTP/1.1 WebSocket
   upgrade.
2. The edge checks the token (a database write, section 3), the server id and
   the directory (relay/connect.go:128-157).
3. The edge sends the server `open{conn_id, ticket, kind, grant, client_addr}`
   on the control connection. The grant is signed with `edge_key`, names the
   relay origin the server enrolled at, and lasts 60 s
   (relay/connect.go:257-310; proto/grant.go:31).
4. The server verifies the grant against the pinned edge key, answers
   `open_result`, and dials a second WebSocket,
   `wss://<relay>/v1/server/data/<conn id>`, with the one-time ticket
   (agent/relay.go:32-144; relay/connect.go:493-523). The edge waits 10 s for
   it (proto/limits.go:31; relay/connect.go:447-466).
5. The edge accepts the client's upgrade and copies bytes both ways between
   the two WebSockets, binary frames, one 32 KiB buffer per direction, no
   idle timeout (relay/connect.go:178-184; relay/splice.go:14-71;
   proto/limits.go:8-9).

What is spliced: two outbound WebSockets, one from the client and one from
the server, each its own TCP connection, so "TCP flow control is per stream"
(docs/plans/2026-09-27-edge-remote-access.md:150-151). The client's overall
opening limit is 30 s (client/dial.go:22).

A claim connection (`/v1/connect/<server id>/claim`) is the same with
`kind: "claim"`; it never goes to a regional relay
(relay/connect.go:159; client/dial.go:54-56).

### MCP connector path (KindHTTP)

- TLS ends at the edge. The edge is an HTTP reverse proxy here, not a
  splice: it reads the whole request body first (limit 1 MiB), then forwards
  the request over a pooled KindHTTP connection to the server and streams the
  answer back (relay/http.go:119-154, 308-366; docs/edge.md:858-863).
- A KindHTTP connection is opened like an SSH one (`open` on the control
  connection, the server dials a data WebSocket) but carries no grant,
  account or device; the edge vouches for nothing and the server
  authenticates each request (relay/http.go:119-123, 508-524;
  agent/relay.go:36-40).
- Pool: at most 8 connections per server, idle ones closed after 30 s, one
  request at a time each (relay/relay.go:359-365; proto/limits.go:16, 53).
- Two URLs. `/mcp/<server id>` names the server in the path
  (relay/http.go:123-134). The universal `/mcp` is routed by the
  `<server id>.` prefix of the bearer token, code or refresh token; the edge
  mints and stores no token (service/universal.go:54-108;
  proto/connector.go:61-63; docs/edge.md:753-757).
- `/mcp/authorize` sends the browser to the sign-in origin's
  `/connectors/choose`, which needs an edge browser session and signs a
  5-minute assertion with `edge_key` (service/universal.go:111-152, 277-345;
  proto/connector.go:73).
- A request to a claimed server whose control connection ended within the
  last 30 s waits for it to enroll again; a request already written to a
  server is never sent twice (relay/http.go:193-222, 423-467;
  proto/limits.go:48).
- The edge filters response headers and adds a sandbox CSP
  (relay/http.go:24-35, 566-608), and limits `Location` on the universal
  paths (service/universal.go:199-204, 238-244; docs/edge.md:782-793).
- Connector bytes count toward the egress budget and are paced like splices
  (relay/http.go:526-557).

### Regional relay hand-off

The edge hands a connection off only when all hold: it is a member's SSH
connection; the client sent `Aether-Edge-Regional-Relay: accept`; the
server's control connection is at protocol 7; the relay the server chose is
`up`; the egress budget is not spent (docs/edge.md:1512-1522;
relay/connect.go:159, 281-283).

| Piece | Behaviour | Evidence |
| --- | --- | --- |
| Passes | The edge signs two passes with `edge_key`, one per side, each naming the relay, the connection id and the side, valid 60 s, naming no account or device | relay/connect.go:311-318; proto/regionalpass.go:24-53; docs/edge.md:1579-1583 |
| Client | Gets `200` with the relay origin and its pass in headers instead of an upgrade, then dials `wss://<relay>/v1/relay/conn/<conn id>` with the pass, never the device token. Limits: 3 s per connect stage, 12 s to the server's first byte | relay/connect.go:167-177; client/dial.go:24-34, 164-211 |
| Server | Gets `open` naming the relay and its pass; verifies the pass against the pinned edge key; dials the relay | agent/relay.go:48-57, 94-99 |
| Relay | Verifies each pass with the edge's public key, pairs the two sides by connection id, copies bytes. Each side waits up to 10 s for the other; a second socket for one side gets 429 | regional/regional.go:171-304 |
| Edge record | The edge keeps the connection in `Relay.conns` with `carrier` set until the server reports `conn_closed` | relay/connect.go:41-46, 281-284; relay/control.go:499-510 |
| `close_conn` | When the edge ends a carried connection (a revocation, for example) it sends the server `close_conn`; the server closes its side | relay/connect.go:327-349; agent/session.go:661-666 |
| `carried` | After each `ready`; the server closes connections it holds that the list lacks, and reports `conn_closed` for listed ones it does not hold | relay/control.go:264-280; agent/relay.go:179-209 |
| 30 s grace, server side | When a control connection ends and the server holds connections at relays, it starts a 30 s timer; if no `carried` arrives it closes them all | agent/relay.go:211-240; proto/limits.go:65-69 |
| 30 s grace, edge side | When a control connection ends and the edge holds carried connections for that server, it drops them after 30 s unless the server enrolled again | relay/control.go:325-346 |
| Fallback | A client whose relay fails connects through the edge once more without the header and asks that edge for no relay for 10 minutes | client/dial.go:74-95, 24-29 |
| Choice | After each `ready` that lists relays and every 10 minutes, the server times the edge and each relay (second request on one connection, 5 s limit) and reports the fastest in `home`; the edge wins a tie | agent/home.go:43-87, 21-22; proto/limits.go:61-64; docs/edge.md:1752-1764 |
| Probe | The edge probes each relay's `GET /v1/relay` at start and every 20 s, 5 s limit; one failed probe marks it down | relay/regionals.go:24-26, 62-125; relay/relay.go:350 |
| Bytes | The edge adds each relay's reported byte count to its own egress month at each probe | relay/regionals.go:99-114 |

### What the edge can and cannot see

- SSH runs end to end; the edge copies ciphertext
  (relay/splice.go:46-71; docs/edge.md:28-31).
- The server id is derived from the SSH host key
  (`lower(base32(sha256(host key)))[:26]`, 130 bits), and a client checks the
  host key against the id on every connection
  (docs/plans/2026-09-27-edge-remote-access.md:102-104; docs/edge.md:42).
- The edge sees: server ids and host names, account identities, device
  labels, client addresses, timing and byte counts
  (docs/security.md:1066-1068; docs/privacy.md:333-335).
- A compromised edge can deny service, learn who connects where, forge a
  grant (which admits under `edge-access account` only), read and alter all
  MCP connector traffic, and have servers send unauthenticated
  `GET /v1/relay` to up to 16 hosts of its choice
  (docs/edge.md:582-603, 858-863).
- A regional relay's host sees the addresses, connection ids and byte counts
  of what it carries, and can drop, delay or hold connections and report a
  false byte count (docs/edge.md:1546-1560).

Protocol versions: `Version = 7`, `MinVersion = 1`; 2 added KindHTTP, 3 the
universal `/mcp`, 4 browser binding, 5 the reviewer account, 6 the relay
origin header, 7 regional relays (proto/edgeproto.go:28-36).

## 3. The database

### Engine

| Fact | Evidence |
| --- | --- |
| SQLite through `modernc.org/sqlite` v1.58.0, a pure-Go driver, opened with `database/sql` | store/edgestore.go:18, 101; go.mod:47 |
| DSN pragmas: `busy_timeout(5000)`, `foreign_keys(1)`, `journal_mode(WAL)`, `temp_store(memory)`, and `_txlock=immediate` | store/edgestore.go:99-100 |
| No `SetMaxOpenConns`: the pool is unbounded, so readers run in parallel under WAL and writers queue on SQLite's single write lock for up to 5 s each | `grep -rn SetMaxOpenConns internal/edge cmd/aether-edge` finds nothing; the only pool setting is `SetMaxIdleConns(0)` in a test (store/edgestore_test.go:12); the rest is inference from the DSN |
| `_txlock=immediate`: every `BeginTx` takes the write lock at `BEGIN`, including transactions that start with a read | store/edgestore.go:100 |
| The code names the contention: a directory store "holds the edge database's write lock, which sign-ins and connections of every account also take" | relay/relay.go:131-136; store/servers.go:235-236 |
| Schema version 3, compat floor 1 | store/edgestore.go:156-327; packaging/edge/upgrade.json:2-3 |

### Tables

`accounts`, `web_sessions`, `device_authorizations`, `devices`, `servers`,
`directory_entries`, `egress`, `blocked_servers`, `blocked_accounts`,
`pending_account_deletions`, `account_reach` (migration 1,
store/edgestore.go:156-262); `connector_use`, `origin_pairs`,
`origin_recording` and origin columns (migration 2, :262-291);
`origin_pair_history` with two triggers (migration 3, :291-327);
`schema_migrations` (:351-355). Secrets are stored only as SHA-256 hashes
(store/edgestore.go:4-5).

### Writes per event

"Statement" is one autocommit write; "transaction" is one `BEGIN IMMEDIATE`
... `COMMIT`. Reads are listed only where they matter.

| Event | Writes | Evidence |
| --- | --- | --- |
| Ping, pong, idle control connection | 0 | relay/control.go:442-463 |
| Bytes relayed | 0 per byte; 1 upsert on `egress` per minute for the whole edge when any byte was counted, 1 at a clean stop, 1 more at a month change | relay/relay.go:137; relay/splice.go:177-246; store/egress.go:24-30 |
| Regional relay probe | 0 (bytes go into the same meter) | relay/regionals.go:114 |
| Server enrollment, unclaimed | 1 statement (`UPDATE servers`, matches no row) plus 2 reads (`blocked_servers` before it, owed deletions after `ready`) | service/access.go:141-157; store/servers.go:68-83; relay/control.go:417, 625-628; store/deletions.go:38-40 |
| Server enrollment, claimed | 1 read (`blocked_servers`), then 1 statement (`UPDATE servers`); then 1 read of owed deletions; then, because the server reports its owner again at every session, 1 transaction (`TransferOwner`: 1 read + 1 update); then, because the server pushes its directory at every session, 1 transaction (`ReplaceDirectory`: 1 delete + one insert per directory entry, at most 1000), at most once per 5 s per server. Total: 1 statement + 2 transactions per reconnect of a claimed server with an owner | relay/control.go:203, 417, 475-486, 565-576; agent/session.go:373, 411-427, 603-617; store/servers.go:159-181, 218-256; relay/control.go:682-701 |
| After a directory store or an owner change | 0 writes; 1 read (`ServerAccess`) per open SSH connection of that server | relay/control.go:709, 725-754 |
| SSH connection opened (also one handed to a regional relay) | 3 statements: `UPDATE devices` (token check), `INSERT account_reach ... ON CONFLICT DO NOTHING`, and a second `UPDATE devices` (the re-check before attach). Plus 2 reads of access and 2 reads of the device | relay/connect.go:139-152, 357-365; service/relay.go:36-48; store/devices.go:242-264; store/deletions.go:72-78 |
| SSH connection closed | 0 | relay/splice.go:24-44 |
| Claim connection opened | 3 statements (as above) + 1 read (`ServerOwned`); on success 1 transaction (`RecordClaim`) | service/relay.go:63-68; service/access.go:121-135; store/servers.go:113-154 |
| `cloudfield login` started | 2 statements: delete expired `device_authorizations`, insert one | service/api.go:83-141; store/devices.go:44-56 |
| Each poll of a pending sign-in (the client is told to poll every 5 s; a code lasts 10 min) | 1 transaction (read + `UPDATE last_poll_at`) | service/api.go:15-17, 144-168; store/devices.go:120-142 |
| Code confirmed in the browser | 1 statement (`DecideDeviceAuth`) plus 1 `UPDATE web_sessions` per signed-in page viewed | service/pages.go:119-151; service/web.go:140-146 |
| Token collected | 1 transaction: delete the authorization, insert the device. It follows that poll's own read and transaction, so the collecting request makes 2 transactions | store/devices.go:175-217; service/api.go:158, 168, 192 |
| Browser GitHub sign-in completed | 1 transaction (`SignIn`: release the login from other accounts, upsert the account) + 2 statements (`CreateSession`: delete expired sessions, insert one); 1 more delete when the browser already had a session | service/oauth.go:179-199; store/accounts.go:21-56, 96-105 |
| Every signed-in edge page (Devices, Servers, Account, `/connectors/choose`) | 1 statement (`UPDATE web_sessions` moves the expiry) | service/web.go:140-146; store/accounts.go:111-133 |
| Every API call with a device token (`cloudfield servers`, logout) | 1 statement (`UPDATE devices`) | service/access.go:40-44; store/devices.go:261-264 |
| MCP connector request on `/mcp/<id>` or universal `/mcp`, `/mcp/token` | 0 normally. While the edge records origins (a retiring or retired pair is set): at most 1 upsert on `connector_use` per hour per (server, relay origin) | relay/http.go:235-302; service/relay.go:87-92; store/origins.go:89-102 |
| Account deletion by its person | 1 transaction; 1 statement per owed deletion a server later confirms | store/admin.go:218-268; store/deletions.go:61-67 |
| Edge start while a pair is retiring or retired | 1 transaction (`RecordPairs`); with a retired pair it also deletes sign-ins | service/service.go:352-379; store/origins.go:46-80 |
| Edge clean stop while recording | 1 statement | service/service.go:383-389; store/origins.go:82-84 |

Retiring-pair recording adds no extra statement to enrollments, sign-ins or
token use: it fills extra columns in the same statements
(store/servers.go:55-63, 81-83; store/devices.go:222-223). The one added
write is `connector_use`.

Consequence for load models (inference): a mass reconnect of N claimed
servers causes about N statements and 2N transactions, the directory ones
each holding the write lock for a delete plus up to 1000 inserts; every
relayed SSH connection opened costs 3 write statements; steady-state traffic
costs one write per minute.

### Backup, restore, loss

- `aether-edge backup` copies a consistent snapshot while the edge runs, by
  `VACUUM INTO` a temporary file, sync and `integrity_check`
  (store/backup.go:262-306; docs/edge.md:2001-2009). `--with-key` copies
  `edge_key` too (cmd/data.go:98-158).
- The docs say to back `edge.db` up daily and copy `edge_key` once, offline;
  `backup` never removes old copies (docs/edge.md:1993-2012). No scheduled
  backup ships in `packaging/` other than the updater's pre-update backup
  (scripts/edge-update.sh:568).
- Migration: on start, after a verified copy into
  `backups/edge-v<from>-v<to>-<time>.db`; no copy, no migration
  (store/backup.go:42-76; docs/edge.md:2051-2054).
- `aether-edge restore` needs the edge stopped (exclusive `edge.lock` and
  `edge.db.lock`), saves the current files, puts the copy in place
  (cmd/data.go:187-294).
- Losing `edge.db`: every account, device token and owner is forgotten. Each
  client runs `cloudfield login` again; each server drops its owner and must
  be claimed again. Members, roles and devices live on the servers and
  survive (docs/edge.md:2012-2016).
- Losing `edge_key` while `edge.db` holds identities: the edge does not
  start. With no copy, a new data directory, and every server refuses the new
  key until `cloudfield-server edge trust` (docs/edge.md:1993-1999;
  service/key.go:31-41).
- Restoring an older backup brings back device tokens revoked since
  (docs/edge.md:2016-2018).
- Whether the hosted edge takes backups, how often and where they go: **not
  established**.

## 4. Updates and promotion

| Stage | As built | Evidence |
| --- | --- | --- |
| Build | The release workflow builds `images/edge/Dockerfile` for linux/amd64 and linux/arm64, smoke-tests each, joins them under immutable tags, and attests them | .github/workflows/release-build.yml:318-389, 390-552 (attest steps at :500-514) |
| Qualification | `make test-edge-upgrade` runs an upgrade from the releases the channel pointers name through `scripts/edge-update.sh`; `promote-edge.yml` refuses a release whose run did not qualify | .github/workflows/release-build.yml:555-580; .github/workflows/promote-edge.yml:220-223 (step "Require the run that built the release to have qualified the edge") |
| Full CI | `ci-suite.yml` calls `edge-image.yml`: build, smoke on both architectures, upgrade qualification on amd64 | .github/workflows/ci-suite.yml:351-355; .github/workflows/edge-image.yml:1-88 |
| Channel tags | `nightly`, `beta`, `stable` move only through `promote-edge.yml` on `main`, which copies the exact signed index, never builds, never moves a tag to a lower build, and publishes an `edge-promotion/v1` attestation | docs/edge.md:2248-2262; .github/workflows/promote-edge.yml:1-8, 230, 269, 302 |
| `stable` | An admin dispatches the workflow by hand once the release has been published 24 hours, or sooner with `soak_override_reason` | docs/edge.md:2264-2275; .github/workflows/promote-edge.yml:92, 188-197 |
| 24-hour rule and compat floors | "Edges on the previous stable keep working meanwhile, because their compat floors let an older edge serve updated servers. A stable that raises a compat floor cannot wait" | docs/edge.md:2264-2268 |
| Tripwire file | `packaging/edge/upgrade.json` records store schema 3, compat floor 1, protocol 7 / min 1, hashes of the Dockerfile, env example and unit, `min_upgrade_from`, and `manual_steps` (empty) | packaging/edge/upgrade.json:1-15 |
| Updater | `aether-edge-update` (`scripts/edge-update.sh`), a systemd timer daily at 04:00 UTC plus up to 1 h random delay, for an edge in Docker Compose | docs/edge.md:2063-2071; packaging/systemd/aether-edge-update.timer |
| Before the switch | Pull the channel tag; skip a digest that failed before; verify the promotion attestation with cosign (not on `latest`); run `release-check` from the running image (signed manifest, build order, `min_upgrade_from`, manual steps); back the database up | scripts/edge-update.sh:576-609 (pull, failed list, promotion), :611-641 (release-check, hold exits 3), :546-573 (backup) |
| The switch | `docker compose up -d --wait --wait-timeout 180` on the new digest | scripts/edge-update.sh:448 |
| After the switch | Checks: the version, `healthcheck --ready`, the same key fingerprint at `<relay>/v1/edge` (waits up to 300 s), and claimed servers back within 10% inside 120 s | scripts/edge-update.sh:338-376, 89-91 |
| Rollback | Automatic when a check fails: back to the previous digest, restoring the pre-update backup only when the old release cannot run the migrated database; the failed digest is skipped from then on, except when the only failed check was the count of claimed servers, which the next run retries (scripts/edge-update.sh:369-370, 488-503). `--rollback` by hand; it refuses when a restore would be needed unless `--restore-backup` | docs/edge.md:2076-2080, 2236-2246; scripts/edge-update.sh:379-400, 484-507, 690-726 |
| Regional relays (#1408) | The same updater, detected by the Compose service's command starting with `relay`: pull, promotion check, `release-check`, switch, then version and `healthcheck --ready`; no backup, fingerprint or server check. Docs say to run each relay's timer at 02:00 UTC so connections do not end twice in the edge's window | scripts/edge-update.sh:169-177, 344-351, 546-548; docs/edge.md:2135-2175 |

What an update takes down: the edge restarts once. "Relayed connections drop
for a few seconds and sessions are unaffected" (docs/edge.md:2047). Every
control connection, splice, pooled connector connection and carried-connection
record goes (section 1). Adding or removing a regional relay also "restarts
the edge, which ends every connection once" (docs/edge.md:1695-1696).

What a bad release takes down (inference from the above): everything the
edge serves, for as long as the updater's checks and rollback take: up to
180 s for the container to become healthy, up to 300 s for the fingerprint,
up to 120 s for servers, then a second restart to roll back. A release that
passes those four checks but is wrong in another way is not caught by the
updater. The relay's post-update check "proves readiness, not that it carries
connections" (PR #1408 description, "Open items").

Drain and readiness:

- On SIGTERM the edge sets `closing`, refuses new control connections and
  connections with 503, sends `drain` to every server, gives its own splices
  2 s, closes everything and saves the egress count, all inside 20 s
  (relay/relay.go:626-652; relay/control.go:138-144; cmd/main.go:36,
  230-251). Docker's default 10 s stop is too short; the Compose file and the
  unit give 30 s (packaging/edge/compose.yaml:14-15;
  packaging/systemd/aether-edge.service:65).
- `/readyz` is 200 only when the database answers a read within 1 s, the
  public listener serves and the edge is not draining; GitHub and ACME are
  not checked (cmd/metrics.go:97-156).
- `/healthz` is liveness only (cmd/metrics.go:46-49).
- Reconnect hint: 3 s plus up to 5 s jitter (relay/relay.go:149-153). After
  a restart with the hint, a server redials 3 to 8 s later or its own
  backoff wait, whichever is longer (agent/agent.go:208-214).
- A regional relay on SIGTERM answers new sockets 503, closes waiting server
  sides, gives copies 2 s (regional/regional.go:353-377;
  docs/edge.md:1662-1665).

## 5. Outage behaviour

The docs' statement (docs/edge.md:632-643):

- Servers keep running and reconnect on their own. Running work is
  untouched.
- Relayed connections drop: those the edge carries at once; those a regional
  relay carries when their server next reaches the edge, which then holds
  none of them, "or about 90 seconds into an outage at the latest. A regional
  relay keeps no connection up without the edge."
- Links with `--addr`, tailnet members, member SSH keys, invite codes,
  `cloudfield gui` and the tailnet dashboard work as before.
- Every revocation and approval made on a server works.
- `cloudfield login`, `cloudfield servers`, `cloudfield logout` and account
  deletion fail with the edge's error.

The code behind it:

| Behaviour | Code |
| --- | --- |
| The server's agent never stops the server and retries for ever | agent/agent.go:181-225 |
| Backoff 1 s to 60 s with jitter | proto/limits.go:56-57; agent/agent.go:192, 208, 223 |
| "About 90 seconds": up to 60 s for the server to notice a silent control connection, then the 30 s grace without a `carried` | proto/limits.go:55, 65-69; agent/session.go:635; agent/relay.go:211-240; docs/edge.md:617-621 |
| After a restarted edge, the first `carried` is empty, so the server closes its connections at relays at once | relay/relay.go:623-625; agent/relay.go:197-201 |
| A client whose link has a direct address tries it first (3 s), then the edge | docs/edge.md:444-446 |
| A client with the edge only gets the dial error; opening limit 30 s, 10 s per connect stage | client/dial.go:22, 111-122; client/edgeclient.go:61 |
| MCP connector requests fail; connector clients "give up on a server that fails several requests in a row" | proto/limits.go:43-47 |

There is no second edge to fail over to (section 8).

### What #1418 changes and why

PR #1418 (open draft, +78/-27, read 2026-12-03; another session's work, not
touched). Title: "fix(edge): dial the edge again within the grace of relayed
sessions".

- Problem as its description states it: the reconnect wait is
  `1s + random(backoff)`, the backoff doubles after every control session and
  every failed dial and resets only after a session of 60 s or more. From the
  sixth end in a row the wait can pass the 30 s grace, and from the seventh
  it does about half the time. The server then closes every relayed session
  itself while the edge is reachable and still lists them. A flapping path,
  repeated `edge move` probes, or one drop after a short outage gets there.
- Change: in `Agent.Run`, while the grace timer runs (`a.grace != nil`), the
  wait is capped at `carriedGrace/2` = 15 s (diff of
  internal/edge/agent/agent.go at line 206). The backoff still grows; a
  server with no relayed session waits as before; the drain hint still
  lengthens the wait.
- It replaces the docs sentence at docs/edge.md:1540-1542 ("After an edge
  outage that ended less than a minute before, it can wait up to 60 seconds,
  and its connections at relays close").
- It adds `TestRelayedSessionOutlivesAFlappingControlChannel`. Its
  description reports 4 of 4 failures before and 10 of 10 passes after; that
  is the author's run, not repeated here.
- State on 2026-12-03: draft, "not reviewed yet".

On `main` today the limit #1418 describes is real: agent/agent.go:208 has no
cap.

## 6. Every limit

Scope words: "server" = per server id; "device" = per device id; "address" =
per client address block (the address for IPv4; for IPv6 the /64, and where
noted also the /56 at 4x and the /48 at 16x, proto/limits.go:83-125);
"account" = per edge account; "edge" = one count for the whole process.

| Limit | Value | Where | Protects | Scope |
| --- | --- | --- | --- | --- |
| `MaxSSHConnsPerServer` | 48 SSH and claim connections | proto/limits.go:12; relay/connect.go:408-422; also the server's own slots, agent/agent.go:172 | sshd's relayed handshake budget | server |
| `MaxHTTPConnsPerServer` | 8 KindHTTP connections | proto/limits.go:16; relay/http.go:103-117; relay/relay.go:361-362 | A server's connector capacity | server |
| `MaxHTTPWaitersPerServer` | 16 requests waiting (2 x 8) | proto/limits.go:20; relay/http.go:384-397, 445-449 | Memory held in request bodies | server |
| `MaxHTTPLongCallsPerServer` | 4 tool calls past 5 s; enforced by the server | proto/limits.go:24 | Leaves connections for short calls | server |
| `MaxConnsPerDevice` | 16 connections; a carried one counts only at its own server | proto/limits.go:25; relay/connect.go:413-420 | One device taking a server's 48 | device |
| `MaxUnclaimedPerAddress` | 3 unclaimed servers (12 per IPv6 /56, 48 per /48) | proto/limits.go:26; relay/control.go:290-309 | Free control sockets | address |
| `maxUnclaimed` | 10000 unclaimed servers | relay/relay.go:145-148; relay/control.go:310-312 | Control sockets held by a sender with many address blocks | edge |
| `UnclaimedTTL` | 30 min | proto/limits.go:28; relay/control.go:399-407 | The same | server |
| `AttachDeadline` | 10 s for the data socket | proto/limits.go:31; relay/connect.go:447 | A client waiting on a dead server | connection |
| `HTTPConnWait` | 15 s wait for a KindHTTP connection, then 503 | proto/limits.go:36; relay/http.go:396 | Waiting requests | request |
| `HTTPShortCall` | 5 s; also the `Retry-After` of that 503 | proto/limits.go:42; relay/http.go:490 | See long calls | request |
| `HTTPReturnWait` | 30 s hold for a server to enroll again | proto/limits.go:48; relay/http.go:429-467 | Connector clients across a server restart | server |
| `HTTPIdleTimeout` | 30 s idle KindHTTP connection | proto/limits.go:53; relay/relay.go:363 | Idle sockets | connection |
| `PingInterval` | 20 s (also the regional probe interval) | proto/limits.go:54; relay/relay.go:350 | Liveness | connection |
| `ControlIdleTimeout` | 60 s | proto/limits.go:55 | Dead control connections | connection |
| `ReconnectMinBackoff` / `ReconnectMaxBackoff` | 1 s / 60 s | proto/limits.go:56-57 | The edge from a redial storm | server |
| `MaxRegionalRelays` | 16 | proto/limits.go:60; relay/relay.go:278-280 | Size of `ready`; probe fan-out | edge |
| `RegionalMeasureInterval` | 10 min | proto/limits.go:64 | Measurement traffic | server |
| `CarriedGrace` | 30 s | proto/limits.go:69 | Connections at relays without the edge's word | server |
| `InvitationTTL` | 7 days | proto/limits.go:74 | Stale invitations | invitation |
| `SessionIdle` | 30 days after last use | proto/limits.go:75 | Browser sessions | session |
| `IdentityMaxAge` | 24 h | proto/limits.go:80 | A login or email that moved to another person | account |
| `GrantTTL` / `ClockSkew` | 60 s / 30 s; passes and the claim report window use `GrantTTL` | proto/grant.go:31-32; relay/connect.go:60 | Replay | grant |
| `MaxGrantSize` | 8 KiB | proto/grant.go:36 | Message size | grant |
| `ConnectorAssertionTTL` | 5 min | proto/connector.go:73 | Replay | assertion |
| `ClaimCodeTTL` / attempts | 30 min / 5 | proto/claim.go:19-23; docs/edge.md:320 | Guessing a claim code | server |
| `MaxControlMessageSize` | 1 MiB | proto/control.go:15; relay/control.go:150 | Memory | message |
| `MaxDirectoryEntries` | 1000 members and open invitations | proto/control.go:18; service/access.go:231 | Directory store time and size | server |
| `MaxRelayOrigins` | 16 relay origins; also 16 notices | proto/control.go:100; relay/relay.go:272-277 | Size of `ready` | edge |
| `MaxRequestBodySize` | 64 KiB for API and form bodies | proto/api.go:113; service/api.go:32; service/web.go:189 | Memory | request |
| `MaxHTTPBodySize` | 1 MiB connector request body, read whole before a connection is taken | proto/api.go:117; relay/http.go:140-154 | Memory; slow clients | request |
| `addrlimit.MaxOpen` | 1024 open connections; behind a reverse proxy, requests in progress per forwarded address | internal/edge/addrlimit/addrlimit.go:16; relay/listener.go:8-10; relay/forwarded.go:70-76 | Sockets from one address | address (/64 only for IPv6) |
| Directory store interval | 5 s between two stores of one server's directory | relay/relay.go:131-136 | The database write lock | server |
| Egress flush | every 1 min | relay/relay.go:137 | Write load | edge |
| `throttledRate` | 256 KiB/s for all relayed connections together once the budget is spent; reads of 4 KiB; one read in turn per server | relay/relay.go:138-144; relay/splice.go:94-107 | The operator's bandwidth bill | edge |
| `--egress-budget` | default 0 = none; bytes per UTC month, edge and its regional relays together | cmd/options.go:99; docs/edge.md:1163, 1962-1983 | The same | edge |
| Handshake, write and directory timeouts | 10 s each | relay/relay.go:128-130 | Stalled peers and stalled database calls | call |
| Drain hint | 3 s + up to 5 s | relay/relay.go:149-153 | Reconnect storm after a restart | edge |
| Splice grace at stop | 2 s; whole stop 20 s | relay/relay.go:154-156; cmd/main.go:36 | Clean stop | edge |
| Splice buffer | 32 KiB per direction | relay/splice.go:14-18 | Memory per connection | connection |
| Regional probe | 5 s limit; reason text 512 bytes | relay/regionals.go:24-32 | A stalled relay | relay |
| HTTP server | header read 10 s, idle 2 min, headers 64 KiB; no read or write timeout | cmd/main.go:275-287 | Slow headers | connection |
| Sign-in page and callback, reviewer sign-in | 20 at once, then 1 per 6 s | service/service.go:301; service/oauth.go:89, 108; service/reviewer.go:148 | GitHub calls; guessing | address (+/56, /48) |
| Device sign-in start | 10 at once, then 1 per 30 s | service/service.go:302; service/api.go:84 | Pending rows | address (+/56, /48) |
| Device token poll | 30 at once, then 4 per second | service/service.go:303-304; service/api.go:145 | Poll load | address (+/56, /48) |
| User-code entry | 10 at once, then 1 per 6 s per address; 10, then 1 per minute per account | service/service.go:305-306; service/pages.go:119 | Guessing user codes | address and account |
| Claim connections | 5 at once, then 1 per minute, per address and per account; 10, then 1 per 30 s per server | service/service.go:307-309; service/access.go:121-126 | Guessing claim codes | address, account, server |
| Universal connector: choose and consent | 20 at once, then 1 per 3 s | service/service.go:310; service/universal.go:134, 278 | Server-rendered pages | address (+/56, /48) |
| Universal connector: token requests | 60 at once, then 1 per second | service/service.go:311, 318; service/universal.go:97-104 | Token endpoint | address and server |
| Limiter memory | 65536 keys per limiter; when full, the fullest of 64 sampled keys is forgotten | service/limit.go:12-20, 108-122 | Limiter memory | edge |
| Device code | 10 min; poll interval 5 s | service/api.go:15-17 | Pending sign-ins | sign-in |
| Browser sign-in in progress | 10 min | service/oauth.go:28 | Stale state | browser |
| GitHub calls | 15 s; answer at most 1 MiB | service/oauth.go:26-27 | A stalled provider | call |
| Account deletion re-auth | sign-in within 5 min | service/account.go:19 | A stolen session | account |
| Reviewer account | 10 wrong passwords in a row lock it 15 min; 4 password checks at once | service/reviewer.go:28-32 | Password guessing; bcrypt CPU | edge |
| Owed account deletions | 1000 per server, oldest dropped | store/deletions.go:17 | Table growth | server |
| Database | busy timeout 5 s; `/readyz` database check 1 s | store/edgestore.go:100; cmd/metrics.go:98 | Stalled writers | call |
| Retired pairs | 16 entries | docs/edge.md:1172, 1399 | Notices in `ready` | edge |
| Regional relay: each side waits | 10 s; one socket per side; stop grace 2 s | regional/regional.go:125, 213-216, 47 | Half-open pairs | connection |
| Client: relay fallback memory | 10 min; 3 s per relay connect stage; 12 s to first byte | client/dial.go:24-34 | A failing relay | client machine |
| Server: grant replay cache | 4096 ids | agent/agent.go:76-78, 257 | Server memory | server |
| Updater | 180 s container wait, 300 s public wait, 120 s server wait, 10% tolerance | scripts/edge-update.sh:448, 89-91 | A bad release | host |
| Process | `LimitNOFILE=1048576` in the systemd unit | packaging/systemd/aether-edge.service:61 | File descriptors | process |
| nginx | Debian ships `worker_connections` 768; the docs say to raise it "when the edge will serve more than a few hundred connections"; 7-day read and send timeouts | docs/edge.md:1845-1848; packaging/nginx/aether-edge.conf.example:65-66 | Proxy sockets | host |

docs/edge.md "Limits" (docs/edge.md:886-916) lists: 48 SSH and 8 connector
requests per server; 16 connections per device; 15 s wait and 16 waiting; 4
long tool calls; universal URL limits; 3 unclaimed servers per address for
30 minutes; claim connections 5 then 1 a minute per address and account; 1000
members and open invitations; the 24-hour identity rule. Every one is in the
table above with its code line.

### Resources with NO global limit

Stated from the code read; "none found" means no constant, counter or check
in `internal/edge` or `cmd/aether-edge`.

| Resource | Finding |
| --- | --- |
| Total claimed servers | No limit. Only unclaimed servers have an edge-wide count (10000, relay/relay.go:148) |
| Total control connections | No limit of its own. Bounded only per address block (1024 open connections, 3 unclaimed) and by file descriptors |
| Total spliced connections | No limit. 48 per server and 16 per device only |
| Total connections handed to regional relays | No limit; a regional relay has no count limit either, only 1024 open per address block (regional/regional.go:124) |
| Total accounts | No limit. Any GitHub account can sign in (section 7) |
| Devices per account | None found (store/devices.go; service/api.go) |
| Claimed servers per account | None found (store/servers.go:113-154) |
| Sign-ins, polls or API calls per account | Only user-code entry and claim connections count per account; the rest count per address |
| Connector requests | No rate limit on `/mcp` or `/mcp/<id>` requests themselves; only 8 in progress and 16 waiting per server, and the token and choose limits |
| Relayed bytes per server, device or account | No limit. The only byte control is the one monthly budget for the whole edge, off by default |
| Lifetime or idle time of a splice | No limit ("an idle terminal is legitimate", proto/limits.go:8-9) |
| Memory | No limit in the code, the unit or the Compose file (no `mem_limit` in packaging/edge/compose.yaml; no `MemoryMax` in packaging/systemd/aether-edge.service) |
| Goroutines, database connections | No limit (`database/sql` pool unbounded, section 3) |
| Rows in `account_reach`, `devices`, `accounts`, `servers` | No cap or pruning found |

Scaling notes from the code (inference; not measured here):

- One mutex, `Relay.mu`, guards the registry and every connection map
  (relay/relay.go:188-235).
- Several paths scan every connection of the whole edge under that mutex:
  admitting a connection (relay/connect.go:408-419), admitting a KindHTTP
  connection (relay/http.go:107-112), each enrollment
  (relay/control.go:238-243), each unregistration (relay/control.go:325-328),
  each unclaimed enrollment scans every server (relay/control.go:294-304),
  closing connections for a revocation (relay/relay.go:606-615), and each
  `/metrics` or `/readyz` read (relay/relay.go:493-522).
- Each splice holds two goroutines and two 32 KiB buffers plus two
  WebSockets (relay/splice.go:24-48).
- A waiting connector request holds up to 1 MiB of body; with 8 in progress
  and 16 waiting that is up to 24 MiB per server (relay/http.go:136-141;
  proto/limits.go:16-20).

## 7. Abuse surface as built

- **Who can sign up.** Any GitHub account. The edge accepts every account
  whose GitHub user id is positive and whose login is well-formed; it checks
  no organization, allow list or account age
  (service/oauth.go:205-243). The docs say it outright: "Anyone who signs in
  can claim a server and relay SSH to it. When a server or an account misuses
  the relay, block it" and "a blocked person can sign in with another GitHub
  account" (docs/edge.md:2334-2337).
- **Who can enroll a server.** Anyone, with no account: enrollment is signed
  by a host key "anyone can generate" (docs/edge.md:2334;
  relay/control.go:187-203).
- **What an unclaimed server can do.** Hold one control connection for 30
  minutes and receive claim connections; nothing else is relayed
  (relay/connect.go:399-401; docs/edge.md:317-318). Limits: 3 per address
  block, 10000 per edge. It can re-enroll after the 30 minutes (no rule
  against it found).
- **Claiming.** Any signed-in account with the claim code from the server's
  own console; the edge records the owner only from the server's report on a
  claim connection it opened for that account within 60 s
  (relay/control.go:525-548).
- **Free bandwidth.** A person who owns both ends (their own server, their
  own client) can relay any bytes through the edge. What stands in the way:
  48 connections per server and 16 per device; the per-address
  open-connection limit; and the monthly egress budget. The budget is one
  number for the whole edge. Once it is spent, **all** relayed connections of
  **everyone** are paced together to 256 KiB/s until the UTC month ends
  (docs/edge.md:1964-1967; relay/splice.go:169-171, 94-107). Fairness inside
  the pacing is per server, one 4 KiB read in turn
  (relay/splice.go:94-107). With the default budget of 0 nothing limits
  bytes. So: one heavy user can spend the budget and slow every user; no
  per-account or per-server byte limit exists. Connections already at a
  regional relay stay unpaced (docs/edge.md:1977-1979), and a relay's host
  can report a false byte count that spends the budget
  (docs/edge.md:1554-1556).
- **Blocks.** `aether-edge servers block|unblock|remove`,
  `accounts block|unblock|delete`, run on the edge host against `edge.db`
  (docs/edge.md:2296-2337; store/admin.go:26-45, 105-127, 218-268). A block
  ends no connection already open; those stay until they end or the edge
  restarts (docs/edge.md:613, 2332-2333). `servers remove` does not tell the
  running relay; the relay learns at the server's next enrollment
  (relay/control.go:248-252).
- **No per-user abuse signal.** The metrics have no per-server or
  per-account series (section 8), and the store keeps bytes per month only,
  "not per person" (docs/privacy.md:320). Finding who uses the bytes is not
  possible from what the edge exports (inference).
- **Reviewer account.** Off unless `--reviewer-account-file` is set. One
  login, a bcrypt hash and one server id. It gets no edge session, cannot
  sign in a device or claim a server; its assertion names the provider
  `reviewer:`. The server takes it only under `edge-access account` with
  `edge-reviewer` on and the login bound to a member who is no admin
  (docs/edge.md:808-856; service/service.go:460-463;
  service/reviewer.go:28-32).
- **Connector surface.** `/mcp` and `/mcp/<id>` are public HTTPS endpoints
  with no edge authentication; the server authenticates. The edge spends a
  KindHTTP slot and up to 1 MiB of memory per request before the server sees
  it (relay/http.go:119-134). Anyone who knows a server id can occupy that
  server's 8 slots and 16 waiting places; no per-address limit applies to
  these requests beyond 1024 open connections (inference from
  relay/http.go:123-134, 384-397).
- **Rate-limit keys** are client addresses, which is why no CDN or load
  balancer may sit in front (docs/edge.md:933-934, 958-960).

## 8. Operations as built

### Metrics exported (`/metrics`, loopback)

Edge (cmd/metrics.go:287-400): `aether_edge_servers{state}`,
`aether_edge_splices`, `aether_edge_mcp_waiting`,
`aether_edge_relayed_bytes_total`, `aether_edge_egress_month_bytes`,
`aether_edge_throttled`, `aether_edge_draining`,
`aether_edge_github_errors_total`,
`aether_edge_servers_by_protocol{version}`,
`aether_edge_refusals_total{reason}`,
`aether_edge_servers_by_origin{origin}`,
`aether_edge_device_logins_total{origin}`,
`aether_edge_connector_requests_total{origin,protocol}`; with regional relays
listed: `aether_edge_regional_relay_up{relay}`,
`aether_edge_servers_by_regional_relay{relay}`,
`aether_edge_carried_connections{relay}`,
`aether_edge_handoffs_total{relay}`; with retired pairs:
`aether_edge_retired_requests_total{origin,kind}`.

Regional relay (cmd/relay.go:195-214): `aether_edge_splices`,
`aether_edge_regional_waiting`, `aether_edge_relayed_bytes_total`,
`aether_edge_draining`, `aether_edge_refusals_total{reason}`.

Not exported: process memory, goroutines, file descriptors, CPU, database
size or write latency, request latency, accounts or devices, anything per
server or per account. The handler writes only the series above and uses no
Prometheus client library (cmd/metrics.go:287-400).

### Health, logs, commands

| Tool | What it gives | Evidence |
| --- | --- | --- |
| `/healthz`, `aether-edge healthcheck` | Liveness; also the image's `HEALTHCHECK` | cmd/metrics.go:46-49; images/edge/Dockerfile:50-51 |
| `/readyz`, `healthcheck --ready [--json]` | Database read within 1 s, listener, draining; claimed and unclaimed counts; relay states | cmd/metrics.go:101-156 |
| Outside probes | The docs tell the operator to probe `/healthz` and certificate expiry on every host name; a failed ACME renewal "is reported nowhere" | docs/edge.md:1010-1011, 1945-1949 |
| Alerts | The docs suggest three: `aether_edge_throttled` = 1, claimed servers near zero, a sustained rise in one refusal reason. No alert rules ship in the repository | docs/edge.md:1884-1894 |
| Logs | The journal (`journalctl -u aether-edge`); nginx keeps its own access log. For a container the docs name `docker logs aether-edge` only for a regional relay | docs/edge.md:1951-1960, 1634-1635 |
| Operator commands | `servers list/remove/block/unblock`, `accounts list/block/unblock/delete`, `retiring`, `reviewer`, `relays list`, `backup`, `restore`, `schema`, `release-check`, `version` | cmd/main.go:39-57; docs/edge.md:2296-2337 |
| Updater | `aether-edge-update --check/--rollback/--recover`, state in `/var/lib/aether-edge-update`, logs in `journalctl -u aether-edge-update`; failures are told to nobody unless the operator adds `OnFailure=` | docs/edge.md:2082, 2129-2133, 2192-2246 |

What an on-call person has today: the loopback metrics (over SSH or a
scraper on the host), the journal, the commands above, and the runbooks in
docs/edge.md and docs/edge-retire.md. No dashboard, alert rule, status page,
paging hook or per-tenant view is in the repository. Whether the hosted edge
has external monitoring: **not established**.

### A second edge host or failover

**Nothing.** docs/edge.md, docs/edge-retire.md, docs/networking.md,
docs/security.md and docs/privacy.md describe one edge process and say
nothing about a standby, a second edge host, replication or failover. The
only mentions of more than one location are:

- "Later: a second region, graceful splice hand-over on deploy"
  (docs/plans/2026-09-27-edge-remote-access.md:319).
- "Relay regions" under "Can wait"
  (docs/plans/2026-09-28-edge-access-policies.md §8).
- Regional relays, which carry bytes but depend on the one edge for every
  sign-in, admission and revocation: "A regional relay keeps no connection up
  without the edge" (docs/edge.md:638-639).

Recovery of the one host is restore-from-backup: `edge.db`, `edge_key`,
`/etc/aether-edge/`, and the proxy's configuration and certificates
(docs/edge.md:2020-2033).

## 9. Self-hosting

What someone running their own edge needs (docs/edge.md:918-1173):

| Need | Detail | Evidence |
| --- | --- | --- |
| Host | Linux with systemd 248 or newer, or a container runtime; a public IPv4 address | docs/edge.md:932-934 |
| No proxy in front but its own | No CDN, no load balancer, no wildcard DNS: limits count client addresses, and a CDN would see cookies, tokens and OAuth codes and cut long-lived WebSockets | docs/edge.md:933-934, 956-960 |
| DNS | Two names per address pair (sign-in host, relay host), A and AAAA, and a CAA record for Let's Encrypt | docs/edge.md:937, 954-960 |
| GitHub OAuth app | One per address pair, scope `user:email`, callback `https://<signin-host>/signin/github/callback`, device flow off | docs/edge.md:940-952 |
| Outbound | HTTPS to `github.com`, `api.github.com`, Let's Encrypt, and each regional relay | docs/edge.md:935-936 |
| Inbound | TCP 443; TCP 80 only for certbot behind nginx; SSH | docs/edge.md:1784-1790 |
| TLS | nginx plus certbot, or Traefik, or the edge's own certificates | docs/edge.md:962-1011, 1800-1848 |
| Install | A release binary with a systemd unit and an env file, or the image `ghcr.io/3xdevops/aether-edge`, uid 65532, read-only root, one data volume | docs/edge.md:1013-1105 |
| State to keep | The data directory: `edge.db`, `edge_key`, `backups/`, lock files, `acme/`; local file system | docs/edge.md:1987-1991 |
| Egress | Bandwidth; an optional monthly budget | docs/edge.md:937, 1962-1983 |
| Updates | By hand, or the updater: Docker with Compose, `curl`, `flock`, `jq` 1.6+, cosign 3 | docs/edge.md:2035-2059, 2082-2091 |
| Regional relay (optional) | A host of its own with a DNS name, inbound 443, nothing in front, Docker Engine 27+ with IPv6 for client addresses, the edge's public key | docs/edge.md:1609-1638 |
| Servers | Each server sets `edge-url` and pins this edge's key on first connection | docs/edge.md:62-83 |

What a self-hoster does not need today: any other service. No external
database, queue, cache, object store, cloud account or control plane. The
whole edge is one binary, one directory and one OAuth app per address pair
(docs/edge.md:920-921, 935-938: the requirements list names only GitHub,
Let's Encrypt, DNS names and regional relays; SQLite is a Go module compiled
in, docs/plans/2026-09-27-edge-remote-access.md:53-57). That no other
service is needed is an inference from that list, not a sentence in the docs.
Any alternative that adds a managed dependency changes that.

## 10. Where this bears on in-flight work and the regional-relay design

Gaps the docs or pull request descriptions name themselves:

| Gap | Source |
| --- | --- |
| A server's reconnect backoff can outlast the 30 s grace and close its own relayed sessions while the edge is up | docs/edge.md:1540-1542; PR #1418 (open draft, fixes it; unreviewed on 2026-12-03) |
| Whether relayed sessions should survive a control reconnect at all "is a design decision to confirm before merge" | PR #1403 description, "Open items" (merged with that item listed) |
| #1403 merged with three review rounds ending `VERDICT: CHANGES` and round-3 fixes not freshly reviewed, as its description records | PR #1403 description, "Open items" |
| The relay's post-update check proves readiness, not that it carries connections | PR #1408 description, "Open items" |
| The manual update and rollback of a relay in the two-region check "is a step after merge" | PR #1408 description, "Open items" |
| Relay and edge transport errors shown to the client are not length-bounded | PR #1398 description, "Open items" |
| A restart of the edge ends every connection, including those at relays (their records are in memory) | docs/edge.md:1695-1696; relay/relay.go:623-625 |
| Updating the edge and updating a relay each end the connections the relay carries | docs/edge.md:2153-2158 |
| Relay bytes between the edge's last probe before a restart and the first after are not counted | docs/edge.md:1974-1976 |
| A relay's host can hold server sides open and exhaust a server's 48 connections, and can spend the egress budget with a false count; "There is no key to rotate" | docs/edge.md:1546-1560 |
| The relay list in `ready` and the relay a client is sent to are unsigned | docs/edge.md:597-601, 1573-1575 |
| A revocation made while a server cannot reach the edge takes up to about 90 s to close that server's connections at a relay | docs/edge.md:1566-1568 |
| A server that failed to attach at a relay measures it no more until its next control connection | docs/edge.md:1766-1769, 2171-2175 |
| Claim connections and MCP connector requests always go through the edge, never a relay | docs/edge.md:1515-1516 |
| "A second region, graceful splice hand-over on deploy" was listed as later work in the first plan; regional relays deliver a second region for bytes, not hand-over on deploy and not a second edge | docs/plans/2026-09-27-edge-remote-access.md:319 |

The design document the regional-relay pull requests cite ("the design",
"section 11", "section 14", "PR 1 to 5") is not in this repository at this
commit. Checked on 2026-12-03: `grep -rli "regional relay" docs/plans` finds
nothing; under `docs/` only the guides mention regional relays (edge.md,
networking.md, privacy.md, install.md, testing.md), none of them a design;
`git log --all --diff-filter=A --name-only -- 'docs/plans/*' 'docs/*.md'`
shows no such file added on any fetched branch; the descriptions of #1397,
#1398, #1399, #1403 and #1408 (`gh pr view`) give no path or link for it;
and no pull request among the latest 400 (`gh pr list --state all`) has a
title that plans regional relays. Where it lives is **not established**.

What the regional-relay design does and does not change about scale
(inference from sections 1 to 3):

- It moves relayed SSH bytes off the edge host for servers that chose a
  relay. It does not move control connections, sign-ins, admissions,
  revocations, connector traffic, the database, or the in-memory registry.
- Each hand-off still costs the edge the same 3 database write statements
  and one record in `Relay.conns` (relay/connect.go:139-152, 281-284,
  357-365).
- The edge stays the single point whose restart ends every connection.

## Readings only the owner can take

Nothing below is in the repository. Each line names a read-only command or
series that would settle it. Run on the hosted edge's host by its operator;
this research did not and may not.

| Not established | Read-only reading |
| --- | --- |
| Claimed and unclaimed servers connected now | `/metrics`: `aether_edge_servers{state="claimed"}`, `aether_edge_servers{state="unclaimed"}`; or `aether-edge healthcheck --ready --json` (`.servers`) |
| Servers by protocol and by address pair | `aether_edge_servers_by_protocol`, `aether_edge_servers_by_origin` |
| Concurrent relayed connections | `aether_edge_splices`; `aether_edge_carried_connections{relay}` |
| Bytes per month and whether a budget is set or spent | `aether_edge_egress_month_bytes`, `aether_edge_throttled`; the `AETHER_EDGE_EGRESS_BUDGET` line of the Compose or env file; `sqlite3 -readonly edge.db 'SELECT month, bytes FROM egress ORDER BY month'` on a backup copy |
| Total accounts, devices, claimed servers, directory size | `aether-edge accounts list` and `aether-edge servers list` (line counts); or on a backup copy: `SELECT count(*) FROM accounts`, `devices`, `servers`, `directory_entries`, `account_reach` |
| Sign-in and connector volume | `aether_edge_device_logins_total`, `aether_edge_connector_requests_total`, `aether_edge_mcp_waiting` |
| Refusals and which limits are being hit | `aether_edge_refusals_total{reason}` |
| GitHub failures | `aether_edge_github_errors_total` |
| Regional relays in service, their state and load | `aether-edge relays list --json`; `aether_edge_regional_relay_up`, `aether_edge_servers_by_regional_relay`, `aether_edge_handoffs_total` |
| Host size, provider, region, bandwidth allowance | The provider's console; `nproc`, `free -m`, `df -h /var/lib/aether-edge` |
| Process memory, CPU, file descriptors, goroutines (the edge exports none) | `docker stats --no-stream aether-edge`; `ls /proc/<pid>/fd \| wc -l`; `grep VmRSS /proc/<pid>/status` |
| Database size and WAL size | `ls -l /var/lib/aether-edge/edge.db*` |
| Proxy in front (nginx or Traefik) and its connection limit | `docker ps`; `nginx -T \| grep worker_connections` |
| Release and channel the hosted edge runs | `aether-edge version --json`; `AETHER_EDGE_DIGEST` in `/opt/aether-edge/.env`; `AETHER_EDGE_UPDATE_CHANNEL` in `/etc/aether-edge-update.env` |
| Update history, holds, rollbacks | `journalctl -u aether-edge-update`; `/var/lib/aether-edge-update/state` and `failed` |
| Restart count and outage history | `journalctl -u aether-edge` or `docker logs aether-edge` for "aether-edge: serving" lines; `docker inspect -f '{{.RestartCount}}' aether-edge` |
| Backups: whether, how often, where, last restore test | `ls -l /var/lib/aether-edge/backups`; the host's cron or timers (`systemctl list-timers`) |
| External monitoring and alerting, if any | The operator's own records |
| Whether `edge_key` has an offline copy | `ssh-keygen -y -f <copy> \| ssh-keygen -lf -` against `.fingerprint` of `GET /v1/edge` (docs/edge-retire.md, "Rollback") |
| Blocks in force | On a backup copy: `SELECT count(*) FROM blocked_servers`, `blocked_accounts` |
| Where the regional-relay design document lives | Ask its author |

## Citation check

Done on 2026-12-03 at commit `6f177c29b` by a second reader who did not
write the sections above. Every cited line was opened in the working tree
and read against its sentence. `nproc` is 8. Nothing was run but `grep`,
`git log`, and `gh pr view` / `gh pr diff` / `gh pr list` (read only).

| What | Count |
| --- | --- |
| File:line citations checked | 569 line ranges in 473 `file:lines` groups (before the fixes below) |
| Pull request descriptions checked | 4 (#1418 with its diff, #1403, #1408, #1398); all quoted items found as quoted |
| Line numbers fixed | 15 |
| Claims changed | 9 |
| Citations that had never been opened and were wrong | 0: service/pages.go, proto/regionalpass.go and go.mod:47 all say what is claimed |

Line numbers fixed (the claim held, the lines were off):

| Citation | Old | New |
| --- | --- | --- |
| images/edge/Dockerfile, `CGO_ENABLED=0` / distroless / uid 65532 / `HEALTHCHECK` | :19, :24, :31, :33-34 | :32, :39, :48, :50-51 |
| docs/privacy.md, "in memory only; nothing is written" (twice) | :330-331, :330-333 | :333-334, :333-335 |
| docs/privacy.md, "not per person" | :319 | :320 |
| service/oauth.go, sign-in cookie read | :162-177 | :160-175 |
| packaging/systemd/aether-edge.service, `LimitNOFILE` / `TimeoutStopSec` | :49, :52 | :61, :65 |
| agent/agent.go, the server's own 48 slots | :170 | :172 |
| proto/claim.go, claim code TTL and attempts | :19-21 | :19-23 |
| .github/workflows/promote-edge.yml, 24-hour soak step | :188-194 | :188-197 |
| cmd/metrics.go, metric series (twice; `aether_edge_refusals_total` is written at :393-400) | :287-391 | :287-400 |

The files the author doubted (cmd/aether-edge/data.go, promote-edge.yml,
release-build.yml, scripts/edge-update.sh) were right except the one
promote-edge.yml range above.

Claims changed (old → new):

1. `ready` carries "every relay origin" → only when the edge has more than one; with one it lists none (relay/relay.go:299-302).
2. `Location` limiting cited to relay/http.go → it is in service/universal.go:199-204, 238-244; relay/http.go forwards `Location` unchanged.
3. "No `SetMaxOpenConns` ... outside a test (edgestore_test.go:12)" → no such call anywhere; that test line is `SetMaxIdleConns(0)`.
4. Unclaimed enrollment "1 statement plus 1 read" → 1 statement plus 2 reads (owed deletions are read for every registration, relay/control.go:417). Claimed enrollment gains the `blocked_servers` read; its write count (1 statement + 2 transactions) is unchanged.
5. "Token collected: 1 transaction" → the collecting request also runs that poll's transaction, so 2 (service/api.go:168, 192).
6. Updater rollback "the failed digest is skipped from then on" → not when only the claimed-server count failed; the next run retries that digest (scripts/edge-update.sh:369-370, 488-503).
7. Logs "the journal or `docker logs`" at docs/edge.md:1951-1960 → those lines name the journal and nginx only; `docker logs aether-edge` appears for a regional relay (docs/edge.md:1634-1635).
8. "No external database, queue, cache ... (docs/plans/2026-09-27-edge-remote-access.md:53-57)" → those lines only show SQLite is a compiled-in Go module; the claim is now marked an inference from the requirements list (docs/edge.md:935-938).
9. Design-document note → kept as **not established**, with the wider search recorded: not in `docs/plans/`, not in `docs/`, not added on any fetched branch, and no path in the five pull request descriptions.

Load-bearing claims re-read in the code, all confirmed:

| Claim | Confirmed at |
| --- | --- |
| `serve` takes an exclusive, non-blocking `flock` on `edge.lock`; one edge per data directory | cmd/main.go:123-126; cmd/lock_unix.go:22-35 |
| Control connections, splices and carried-connection records are Go maps only; no store call writes them; a restarted edge sends an empty `carried`, so the server closes its connections at relays | relay/relay.go:190-191, 336-337, 623-625; relay/control.go:238-243, 267-275; agent/relay.go:183-201 |
| Pragmas and `_txlock=immediate` | store/edgestore.go:99-100 |
| 3 write statements per SSH connect (2 `UPDATE devices`, 1 `INSERT account_reach`) | relay/connect.go:140, 151, 359; service/relay.go:43-48; store/devices.go:242-264; store/deletions.go:72-78 |
| 1 statement + 2 transactions per reconnect of a claimed server with an owner | relay/control.go:203, 568, 706; agent/session.go:426, 613-614; store/servers.go:68-83, 159-181, 218-256 |
| 1 `egress` upsert per minute, only when bytes were counted | relay/relay.go:137; relay/splice.go:179-209; store/egress.go:24-30 |
| Edge-wide caps: 10000 unclaimed servers, 16 relay origins, 16 regional relays; no count limit on claimed servers, control connections, splices, hand-offs, accounts, devices or bytes | relay/relay.go:148, 272-280; relay/control.go:310-312; relay/connect.go:394-424 (the only admission checks) |
| One mutex guards relay state; the listed paths scan `conns` or `servers` under it | relay/relay.go:188; relay/connect.go:409-419; relay/http.go:108-112; relay/control.go:239-243, 294-304, 326-328; relay/relay.go:495-510, 606-615 |
| Egress budget off by default; one pacer for every connection | cmd/options.go:99; relay/splice.go:169-171; relay/relay.go:241; relay/splice.go:99-107 |
| Backoff: wait = 1 s + random(backoff), backoff 1, 2, 4, 8, 16, 32, 59 s, reset only after 60 s connected; so the sixth end in a row can wait up to 33 s and the seventh up to 60 s, against a 30 s grace. No cap on `main` | agent/agent.go:192-223; proto/limits.go:56-57, 69 |

Not checked: anything on the hosted edge, and the truth of what pull request
descriptions report about their own test runs.
