# Step 3: make an edge restart recover — design

Code references are to `origin/main` at `c692ad498` (fetched 2026-12-03).
No schema change, no wire change, no new flag in any pull request below, so
`packaging/edge/upgrade.json` (`store_schema` 3, `store_compat_floor` 1)
stays as it is and every release from `min_upgrade_from` upgrades to these
builds and rolls back from them unchanged.

## The sequence

| # | Title | Depends on | Relief |
| --- | --- | --- | --- |
| 1 | `perf(edge): give the edge database one writer connection and a read pool` | - | Largest: ends the pile of SQLite connections (E1: 3,000 unchanged enrollments 8.19 s to 0.28 s) |
| 2 | `perf(edge): skip the database write when a reconnecting server changed nothing` | 1 | Takes every write off an unchanged reconnect without origin recording (2 commits to 0) |
| 3 | `perf(edge): record a server's enrollment time in batches, at most hourly` | 2 | The same with origin recording (3 commits to 0) |
| 4 | `fix(edge): refuse an enrollment at once when its write cannot start in time` | 1 | Turns a 5 to 10 s wait and redial into a refusal in milliseconds and the agent's own backoff |
| 5 | `fix(edge): keep a server's control connection when its directory cannot be stored` | - | Stops the store-failure, close, redial loop (775 to 1,051 closes per measured run) |
| 6 | `perf(edge): index relayed connections by server and device` | - | Removes the O(connections) scans under `Relay.mu` per connect and enrollment |
| 7 | `docs(research): measure restart storms at 2,000 to 10,000 servers before and after` | 1-6 merged | The measurement; harness changes only, under `research/` |

5 and 6 touch only `internal/edge/relay` and can be built and merged in
parallel with 1 to 4. 4 needs 1's single writer; it does not need 2 or 3.
Each pull request adds the test case that fails before it. The merge-queue
storm test (section "The storm test") lands in 2 and gains one case each in
3, 4 and 5.

---

## PR 1. One writer connection and a read pool

**Goal.** Every write goes through one SQLite connection and every read
through a bounded pool of read-only connections, so waiting handshakes queue
in Go instead of each holding a SQLite connection that polls the write lock.

**Change.**

- `internal/edge/store/edgestore.go:43-45` `Store`: keep `db` as the writer
  (the in-package tests write through `s.db`: `admin_test.go:321-462`,
  `backup_test.go:53`), add `rdb *sql.DB` for reads.
- `open` (`:56-66`) and `OpenCurrent` (`:71-86`): after `prepare` or the
  schema check on the writer, `db.SetMaxOpenConns(1)`, `db.SetMaxIdleConns(1)`;
  then open `rdb` with `openRO` (`backup.go:337`: `mode=ro`,
  `busy_timeout(5000)`, `temp_store(memory)`), `SetMaxOpenConns(n)` and
  `SetMaxIdleConns(n)` with `n = runtime.GOMAXPROCS(0)`: modernc runs SQLite
  as Go on the caller's goroutine, so more readers than Ps add contention, not
  throughput. Idle connections equal to the limit, because database/sql keeps
  2 idle by default and reopening a connection rereads the schema.
- `Close` (`:128-133`): close `rdb` first, then `db`, so the writer's close is
  the last and runs SQLite's final checkpoint (a `mode=ro` connection cannot).
- Every read method switches from `s.db` to `s.rdb` (list below). Nothing
  else changes.

**Settled.**

- `_txlock=immediate` (`:100`) stays on the writer DSN. With one writer
  connection, `BEGIN IMMEDIATE` contends only with other processes
  (`aether-edge` operator commands through `OpenCurrent`), which is what the
  5 s `busy_timeout` is for; it stays on both DSNs (a WAL reader can still
  meet `SQLITE_BUSY` while another connection recovers the WAL index).
- Read-only by `mode=ro`, not `query_only`: a write sent to the read pool by
  mistake fails at once with `SQLITE_READONLY`. `openRO` already serves
  `ReadRetiring` (`origins.go:319`) and `Backup` (`backup.go:156`) against a
  running edge, so a `mode=ro` connection beside the edge's writer is proven.
- Migrations: `prepare` (`:336-392`) runs on the writer before `rdb` opens.
  `backup`, `ReadSchema`, `ReadRetiring`, `StageRestore`, `FinishRestore`'s
  `checkpoint` (`backup.go:242`) keep their own handles and are untouched;
  `checkpoint` runs only with the edge stopped. `aether-edge retiring` is a
  separate process on `openRO` and is untouched.
- Tests that open the store keep `Open`/`OpenCurrent`; no signature changes.

**Methods.** `*` = reads then writes in one transaction; it must stay on
the writer.

- Read pool: `HasIdentities`, `Ping`, `Server`, `ServerOwned`,
  `ServerBlocked`, `ServerAccess`, `AccountAccess` (`access`),
  `PendingDeletions`, `PendingDeviceAuth`, `DeviceAuth`, `Devices`, `Egress`,
  `SignInOrigins`, `Pairings`, `Recorded`, `SignInsWithoutOrigin`,
  `ListServers`, `ListAccounts`; and the `SELECT` halves of `UseDevice`
  (`devices.go:250`) and `UseSession` (`accounts.go:124`).
- Writer: `SignIn`*, `CreateSession`, `UseSession` (`UPDATE ... RETURNING`),
  `DeleteSession`, `BlockServer`*, `UnblockServer`, `BlockAccount`*,
  `UnblockAccount`, `DeleteAccount`*, `DeletionApplied`, `RecordReach`,
  `CreateDeviceAuth`, `DecideDeviceAuth`, `PollDeviceAuth`*,
  `DeleteDeviceAuth`, `RedeemDeviceAuth`*, `UseDevice` (`UPDATE`),
  `DeleteDevice`, `AddEgress`, `RecordPairs`*, `StopRecording`,
  `UseConnector`, `EnrollServer`, `RecordClaim`*, `TransferOwner`*,
  `DropOwner`, `DeleteServer`, `ReplaceDirectory`*.

**Read your writes.** A WAL reader sees every commit that completed before
its read began. The places that read right after a write: `UseDevice` and
`UseSession` (update, then select the row: the update committed); a claim
(`RecordClaim`) followed by the queued directory store and by a client's
`Admit`; `EnrollServer` before `Ready` is written, then the client's
`ServerAccess`; `SignIn` then `CreateSession` then the account page. All are
sequential on one goroutine or ordered by a message sent after the commit, so
all are safe. `Server` (`servers.go:25-45`) reads twice without a
transaction, as today, on two connections then as now.

**Invariants.** At most 1 open writer connection and `n` readers
(`db.Stats().OpenConnections`). No store method holds a writer transaction
while calling another `s.db` method (deadlock with one connection); every
`*` method uses its `tx` throughout (`ownerAccount`, `oweDeletion`,
`deleteSignIns`, `serverIDs` take `tx`).

**Tests (fail on main).** `internal/edge/store`:
`TestWritesShareOneConnection`: a second handle holds `BEGIN IMMEDIATE`;
200 goroutines call `EnrollServer` with a 2 s context; while they wait,
`s.db.Stats().OpenConnections` is at most 1 and `ServerAccess` answers.
On main the count reaches about 200. Then release and check all 200 return.

**docs/edge.md.** No sentence changes: nothing a reader sees changes.

**Reviewers will press on.** A hidden nested `s.db` call inside a
transaction (deadlock): the reviewer should grep every `BeginTx` body.
Tests that hold `s.db.Begin()` and then call a write method
(`TestPendingDeletions`, `admin_test.go:393`, commits first; check the rest).
Whether a writer of 1 slows `UseDevice` bursts: no, SQLite commits one at a
time already (`02-measurements.md` section 5: eight callers no faster than
one).

---

## PR 2. No write when a reconnect changed nothing

**Goal.** A reconnecting server whose name, policy, owner and directory are
what the edge stores causes no write transaction, decided by reads on the
read pool.

**Change.**

- `servers.go:68-83` `EnrollServer`: read `name, access_policy,
  relay_origin, agent_version, enrolled_at FROM servers WHERE id = ?` on
  `rdb`. No row: return `false` (as today's update of no row). Unchanged when
  `name` and `access_policy` equal the hello's and either `e` is zero or
  `relay_origin`, `agent_version` and `enrolled_at` equal `e.columns()`
  (with recording on, `enrolled_at` always differs until PR 3). Unchanged:
  return `true`. Otherwise run today's `enrollQuery` on the writer; 0 rows
  means the server was removed between the read and the write: `false`.
- `servers.go:159-181` `TransferOwner`: on `rdb`, run the same checks as
  `ownerAccount` (`:87-105`: validate, account exists, not blocked) and read
  `owner_account_id`; no row is `ErrNotFound`. Equal to the account's id:
  return nil. Otherwise today's transaction. Same error for the same
  database state either way.
- `servers.go:218-256` `ReplaceDirectory`: on `rdb`, check the server exists
  (`ErrNotFound`) and read `kind, provider, subject, login, email, role,
  expires_at FROM directory_entries WHERE server_id = ? ORDER BY rowid`
  (index `directory_server`). Equal, in order and field by field with
  `expires_at` as the stored integer (`unix(e.ExpiresAt)`, 0 for zero):
  return nil. Otherwise today's transaction. A reorder writes, which is
  harmless.
- `relay/control.go:703-711` `storeDirectory` keeps calling `r.revoke` after
  a skipped store: it only reads, and after a restart the server has no
  connections.

**Why compare rows and not a digest column.** A digest needs a migration. An
additive column would keep the compat floor at 1, but the previous release,
after a rollback, rewrites `directory_entries` without updating the digest;
upgraded again, this code would compare a push against a stale digest and
could skip a push equal to that stale digest, leaving the rows the old binary
wrote. A trigger could clear it, at the cost of a migration and an
`upgrade.json` bump, to save reading at most 1,000 indexed rows (5 in the
expected case) per push. Not worth it.

**Why a skip cannot leave stale rows after a real change.** A skip happens
only when the committed rows equal the push. The only writers of one server's
directory rows are: `ReplaceDirectory`, run for one server by one
`storeDirectories` goroutine at a time (`control.go:668-701`, keyed by id in
`r.directories`), so no two run for the same server; and deletions
(`DeleteServer`, `BlockServer` cascades, `DeleteAccount`'s member delete,
`admin.go:242`). A skip racing a deletion leaves the deletion's result,
which is the state had the deletion come just after a write. So the stored
directory after a skip is always either the push or what a later deletion
made of it. The read sees our own previous store, which committed before the
goroutine's next iteration.

**What the directory is for at the edge.** `ServerAccess`/`AccountAccess`
(`servers.go:258-348`): admission of SSH connections (`relayDirectory.Admit`,
`service/relay.go`), the server list a signed-in account sees, invitation
matching, and `revoke` passes after a store. It is a pre-filter: the server
checks every grant and its own members (docs/edge.md "Access policies",
"Revoking access"). An edge that admits too much is stopped by the server;
one that admits too little refuses a new member or invitation until the
store lands.

**`name`/`policy` race.** Two enrollments of one server with different
hellos can store either; today's two updates race the same way against
`r.servers[id] = reg` (`control.go:226-227`). Writes set absolute values, so
no write loses another; no SQL guard is needed beyond today's `WHERE id = ?`.

**Tests (fail on main).**

- `internal/edge/store` `TestUnchangedReconnectCommitsNothing`: seed 100
  claimed servers with an owner and 5 entries; read `PRAGMA data_version`
  on a separate connection; call `EnrollServer` (zero `Enrollment`),
  `TransferOwner` (same owner) and `ReplaceDirectory` (same entries) for all;
  `data_version` is unchanged. On main `TransferOwner` and
  `ReplaceDirectory` commit (1 and 3 to 4 WAL frames, Verification).
- Same file, `TestRealChangeIsStored`, table: name, policy, owner, an entry
  added, removed, its role, its `expires_at` by 1 ns, order; each commits
  and reads back. And: same owner but now blocked returns
  `ErrAccountBlocked`; unknown server returns `ErrNotFound` from both.
- Same file: with another handle holding `BEGIN IMMEDIATE`, the three
  unchanged calls return within 100 ms (main: 5 s, then `database is
  locked`).
- `internal/edge/edgetest` storm test, case "unchanged" (below).

**docs/edge.md.** None: what is stored is the same.

**Reviewers will press on.** Time equality of `expires_at` (compare the
stored integer, never `time.Time`); `TransferOwner`'s error set unchanged
(blocked, deleted, unclaimed); the read-then-skip window against operator
commands in another process.

---

## PR 3. Enrollment time in batches, at most hourly

**Goal.** With origin recording on, a reconnect that changed neither origin
nor build writes nothing during its handshake; its enrollment time is
recorded in one batched transaction, and only when the stored time is more
than an hour old.

**Why batches, not only a threshold.** After an edge has run an hour, every
server's stored time is older than any threshold up to that hour, so a
threshold alone writes once per server in the restart that follows: the
measured failing case (3,000 servers with recording, 336 back after 3
minutes). A threshold helps only restarts within it of the previous one,
such as the updater's rollback.

**Change.**

- `servers.go:68-83` `EnrollServer`: origin or build differs from the row
  (or the row has none): write all three synchronously, as today (a move or
  an upgrade, each of which restarts the agent anyway). Equal: no write;
  return whether `enrolled_at` is older than `e.At` minus 1 hour, so the
  caller knows to queue it.
- New `Store.RefreshEnrolled(ctx, []Seen)`: one writer transaction of
  `UPDATE servers SET enrolled_at = ? WHERE id = ? AND relay_origin = ?
  AND (enrolled_at IS NULL OR enrolled_at < ?)`. The conditions make a late
  batch harmless after a move or a newer refresh.
- `service/access.go:141-157` `ServerConnected` queues `(id, origin, at)`;
  a goroutine in the service flushes every 10 s, and `Close`
  (`service.go:383`) flushes before `StopRecording`.

**The interval.** `aether-edge retiring` lists each server with its time
and counts sign-ins by 1, 7 and 30 days (docs/edge.md "Monitoring"). An hour
is far inside the smallest window, so no answer the report gives changes; it
cuts the handshake's writes to zero and the batch's to at most one row per
server per hour. A crash loses at most 10 s of refreshes; the crash makes
every server reconnect, which queues them again.

**Tests (fail before).** Store: with recording, an unchanged enrollment
within the hour commits nothing (`data_version`), one past it commits
nothing until `RefreshEnrolled`, which commits once for 100 servers. Storm
test case "unchanged, recording" (below), with seeded `enrolled_at` = now.
`cmd/aether-edge/admin_retiring_test.go` and `edgetest/pairs_test.go`
keep passing; those that expect a new time after each enrollment need the
clock moved past the hour, which is the behavior change.

**docs/edge.md** ("Monitoring", the paragraph on `aether-edge retiring`):
"each claimed server's relay origin, time and build at each enrollment or
claim" becomes "each claimed server's relay origin and build at each
enrollment or claim, and its time, updated at most once an hour"; "(id,
name, owner login, build, when; ...)" becomes "(id, name, owner login,
build, when, to within an hour; ...)".

**Reviewers will press on.** A server that enrolls, then the edge crashes
within 10 s and the server never returns, shows its older time. Clock
source: the service clock (`s.now`), which the edgetest harness moves.

---

## PR 4. Refuse early and fast

**Goal.** A write that cannot start before its caller's deadline is refused
at once, and an enrollment that needs such a write is refused with a reason
the server's backoff spreads, instead of waiting and timing out.

**"Long", without a flag or a constant.** The store holds a Go-side FIFO
gate in front of its one writer connection: a channel of 1, a count of
waiters, the start of the current hold and a moving average of hold time
(1/8 weight). A write whose context has a deadline is refused with
`ErrBusy` when `(waiters + 1) × max(average hold, current hold so far)`
ends after that deadline. That is F2's rule: admit only what can finish
within the deadline. The Go gate also replaces database/sql's random
hand-off (`TakeRandom`) with arrival order. Writes without a deadline
(`Shutdown`'s egress flush, `StopRecording`, PR 3's batch) wait.

**Where.** After `hello` is verified and the read compare of PR 2 found a
write is needed: unchanged reconnects never meet the gate. Not before the
WebSocket upgrade: a hello costs about 1 ms of CPU (`02-measurements.md` section 7) and the
queue was the store; a cap on handshakes in progress is left until the
measurement shows one is needed.

**Change.**

- `internal/edge/store/edgestore.go`: `ErrBusy`, the gate, `s.write(ctx,
  fn)`; every writer method of PR 1's list goes through it.
- `internal/edge/proto/api.go:161` `Refusal.Status`: a new
  `RefusalBusy` ("the edge is busy and could not record this in time; try
  again shortly") answers 503. Not a wire change: an enrollment refusal is
  the WebSocket close reason, free text every agent logs, and a client shows
  an unknown refusal as `RefusedEdge` with its text.
- `service/access.go:141-157` maps `ErrBusy` to `RefusalBusy`;
  `control.go:203-210` passes refusals through already; `serveControl`
  (`:151-157`) counts it as `reason="edge busy"` instead of `enrollment
  refused`, and logs busy refusals once per second with a count, not one
  line each (the 10,000 run logged 89,664 refusals).
- `connect.go:82-100` `refusal`: through the same mapping a client connect
  whose `UseDevice` or `RecordReach` is refused gets 503 `RefusalBusy`
  in milliseconds instead of a 10 s wait and 500 `internal error`.

**What the server does.** Every release's `Run` (`agent/agent.go:192-238`)
treats it as any failed session: `connected` is 0, so the backoff is not
reset; it waits 1 s plus a random part of a window that doubles to 59 s
(14 s while it holds connections at a regional relay, #1418,
`agent.go:206-217`). No drain hint can be sent before `Ready`. A refused
server returns spread over its window, not at once. The `CarriedGrace`
bound: after an edge restart the edge's `Carried` list is empty, so those
connections close at the first enrollment whatever its timing; while the
edge stays up, a server re-enrolling within its grace sends the same hello
as before (name, policy, origin and build change only with an agent restart,
which closes its relayed connections), so it needs no write and never meets
the gate.

**Tests (fail before).** Store: with the write lock held elsewhere, one
write admitted and waiting, `EnrollServer` of a changed server with a 2 s
deadline returns `ErrBusy` within 100 ms once the current hold passes 1 s
(main: 5 s then `database is locked`; PR 1: waits to its deadline). Storm
test case "changed while busy".

**docs/edge.md.** "Monitoring", after the `MCP connection limit` sentence:
"`reason="edge busy"` counts enrollments and connections refused because
the database could not start their write before the request's deadline;
servers retry with their backoff, and a sustained rise means the database is
the limit." "Checking the connection" or the server log section: the server
logs `edge: control connection ended; reconnecting` with that reason.

**Reviewers will press on.** The estimate before any hold completes (the
average starts at 0; the current hold's age covers a stuck writer). Sign-in
pages also get a fast error on `ErrBusy`; they still answer 500 through the
service's error path (a page-copy change is not in this pull request).
Starvation: none, the gate is FIFO.

---

## PR 5. Keep the control connection when a directory cannot be stored

**Goal.** A directory store that fails for a reason other than the
directory itself is retried while the server stays connected; until it
lands the edge keeps the server's previous directory.

**Change.** `relay/control.go:682-701` `storeDirectories`: on an error that
is not an `edgeproto.Refusal`, log `relay: directory not stored; retrying`
with the delay, keep the entries pending unless a newer push replaced them,
and retry after `directoryInterval`, doubling to 60 s; stop when `reg` ends
(the agent's `sent` starts nil each session, `agent/session.go:603-617`, so
the next session pushes again). A `Refusal` closes the channel as today.
`service/access.go:230-244` returns its validation and not-claimed errors as
`edgeproto.Refusal`, so a malformed or unclaimed directory still closes. The
agent sends a directory only when it changes, so without the edge's retry an
unstored push would never be resent within the session.

**What a stale directory affects, and for how long.** The previous stored
directory (persisted, so present after a restart): a member or invitation
added since is refused at the edge and the server is missing from that
account's list; a member removed since passes the edge and is refused by the
server, which also closed that member's relayed connections itself
(docs/edge.md "Revoking access"). Availability for new members, no access
gained. It lasts while the database is overloaded plus at most one retry
interval (60 s) after; the server's owner report is unaffected (a failed
`TransferOwner` already answers without closing, `control.go:565-576`).

**Tests (fail on main).** `internal/edge/relay`: `fakeDir.ReplaceDirectory`
(`helpers_test.go:231`) fails three times with a plain error: the control
channel stays open and the fourth attempt stores the push; a newer push
during the failures is the one stored; a `Refusal` still closes the channel.
Storm test case "directory while busy".

**docs/edge.md.** "Monitoring": the edge logs `relay: directory not
stored; retrying` with the server id and the delay. Nothing else describes
the close today.

**Reviewers will press on.** Retry storms (bounded: one goroutine per
server, doubling delay, and PR 4's fast `ErrBusy`). `Ownerless` and
`Claimed` reports that fail still close the channel (`control.go:482-486`,
`:530-547`); they are rare and outside this goal.

---

## PR 6. Connections indexed by server and device

**Goal.** No connect, enrollment or disconnect scans every connection under
`Relay.mu`.

**Scans today** (`r.conns`, under `r.mu`) and the index that replaces each:

| Where | Selects | Index |
| --- | --- | --- |
| `control.go:239-243` `enroll` | carried conns of the server | `byServer` |
| `control.go:326-328` `unregister` | does the server carry any | `byServer` |
| `control.go:339-343` carried-grace timer | carried conns of the server | `byServer` |
| `control.go:728-732` `revoke` | SSH conns of the server | `byServer` |
| `connect.go:409-418` `admitLocked` | per-server non-HTTP count, per-device count | `byServer`, `byDevice` |
| `http.go:87-91` `noteHTTPLimit`, `:108-112` `admitHTTPLocked` | HTTP conns of the server | `byServer` |
| `relay.go:572-574` `CloseServer` via `closeConns` | conns of the server | `byServer` |
| `relay.go:541-548` `RevokeDevice` via `closeConns` | conns of the device | `byDevice` |

Left as scans: `AccountDeleted` (`relay.go:553`, rare, by account),
`Metrics` (`:505`, per scrape), `closeSplices` (`:665`, shutdown only),
and `admitUnclaimedLocked`'s scan of `r.servers` (`control.go:294`, only for
unclaimed enrollments).

**Change.** `relay.go:188-191`: `byServer, byDevice
map[string]map[*relayConn]struct{}`; `addConnLocked`/`removeConnLocked`
used at the only three places `r.conns` changes: `open` (`connect.go:284`),
`endCarried` (`:336`), `drop` (`:486-490`).

**Invariants.** `c ∈ r.conns` iff `c ∈ byServer[c.serverID]` iff
`c ∈ byDevice[c.deviceID]` for a non-empty `deviceID`; no empty inner map is
kept; removal only of the same pointer (`drop` checks `r.conns[c.id] == c`).

**Tests.** `internal/edge/relay`: a randomized sequence of opens (SSH,
claim, HTTP, carried), drops and carried ends, after each step comparing
every indexed answer with the scan it replaced, plus the index invariant.
Existing `connect_test.go`, `carried_test.go`, `revoke_test.go`,
`http_test.go` stay green. It does not fail on main (equivalence); the
regression it guards is the lock time measured in PR 7 (E2: 0.66 ms per scan
at 38,400 connections, so about 32 s of lock time for 48,000 client
reconnects).

**docs/edge.md.** None.

---

## The storm test (merge queue)

`internal/edge/edgetest/storm_test.go`, not parallel (it runs before the
package's parallel tests are released), using `newHarness`/`startEdge`/
`stopEdge` (`harness_test.go:116`, `:157`, `:251`).

- Seed in one transaction on a test-side `sql.Open("sqlite", ...)` handle:
  400 accounts, 400 claimed servers, 5 member entries each, owner set. The
  store's methods would cost 1,200 commits.
- Fake servers: `session` and `runServer` from
  `research/.../measure/fake.go` (challenge, signed hello, ready, then the
  real agent's `OwnerTransferred` and `Directory`), ported without the build
  tag, with 5 entries and a redial gate the test controls. They dial the
  edge's back address with the front origin's `Host`, past the logging
  proxy.
- Determinism comes from a held write lock, not from load: after the
  restarted edge listens, the test opens its own connection, holds `BEGIN
  IMMEDIATE` for 10 s, then opens the redial gate. Commits are counted with
  `PRAGMA data_version` on another connection.

| Case (added in) | Assertion | On main |
| --- | --- | --- |
| unchanged (PR 2) | all 400 enrolled within 6 s of the gate opening, data_version unchanged, no control channel closed | 0 enrolled: every `UPDATE` waits 5 s and fails `database is locked` until the lock goes at 10 s |
| unchanged, recording (PR 3) | the same with `recordOrigins` and `enrolled_at` seeded to now | 0 enrolled |
| changed while busy (PR 4) | 40 servers with a new name: at least 30 refused within 1 s with `edge busy`; all enrolled within 20 s of the lock's release | each waits 5 s |
| directory while busy (PR 5) | 40 servers push a changed directory: no channel closed; stored within 20 s of release | closed after 10 s |

Size: 400 servers. The held lock, not N, makes it fail on main, so N only
has to be large enough to show no pile; under `-race` (SQLite 10 to 20 times
slower, docs/testing.md "Unit tests") about 2 s of handshakes per round and
15 to 25 s in all on a shared runner. 1,000 would be about 40 s; 10,000 is a
measurement, not a test. Before `gh pr ready`, run it 200 times plain and
under CPU stress on one CPU.

---

## PR 7. The large measurement

Two cloud machines of one provider and zone: the edge host sized as the
hosted edge (not established; the model's 4 CPUs, 8 GB) and a generator of
8 CPUs or more. "Before" is the edge built from `origin/main` at PR 1's
parent, "after" from the merge of PR 6.

| Dimension | Values |
| --- | --- |
| Servers | 2,000; 5,000; 10,000 |
| Members per server | 5 (expected); 20 (heavy end); 5 with 1% of servers at 1,000 |
| Clients | none; 4.8 SSH connections per server redialing after the restart |
| `edge.db` | tmpfs; the provider's disk, its `fsync` p50 and p99 taken with `fsync.py` before each batch |
| Origin recording | off; on |
| Restart | kill (SIGKILL); drain (SIGTERM) |
| Front | the edge's own TLS; one cell behind Traefik as `compose.yaml` runs it |
| Runs | 3 per cell |

Core: every size × disk × recording × restart, 5 members, no clients,
before and after: 48 cells, 144 runs at up to 5 minutes, about 12 hours.
Then on "after" only: 20 members, the 1,000-member mix, and clients, at
5,000 and 10,000 on the real disk, kill, recording on (about 3 hours).
"Before" at 10,000 runs once per cell; it is known to fail.

Record per run: seconds from listening to 90% and 100% enrolled; the
updater's verdict (at least 90% within 120 s, `edge-update.sh:89-90`,
`:360-373`); refusals by reason from `/metrics`; control channels closed
and why (logs); handshake deadline errors; peak RSS, file descriptors,
threads and goroutines; edge CPU-seconds; WAL size; for clients, connect
success time p50/p99 and failures by status.

What the harness lacks: two-machine mode (edge and seeding on one host,
generator on another, restart and `/proc` readings over SSH); a member-count
flag (`-agent-msgs` sends one entry); seeding in one transaction (store
methods cost 3 commits per server); clients that redial after a restart with
the real client's behavior, which is not established (no redial in
`internal/edge/client`); at least `ceil((servers + clients) / 1024)` source
addresses on the generator, since the TLS listener admits 1,024 open
connections per /32 or /64 (`addrlimit.MaxOpen`), 57 at 10,000 servers with
clients; a `/metrics` scrape; a build of each edge from a named commit; an
RSS guard scaled to the host.

---

## Questions for the lead

1. **"The enrollment-time write made rarer."** A time threshold alone does
   not help a restart after more than that threshold of uptime: every row is
   stale, so every reconnect writes. PR 3 moves the write off the handshake
   into 10 s batches and keeps the 1 hour threshold. Approve batching, and
   the hour?
2. **Clients reconnecting will be bound by writes the approval does not
   cover.** Each client connect commits `UseDevice` twice (nanosecond
   `last_used_at`, `connect.go:140`, `:359`) and runs `RecordReach`, an
   `INSERT ... ON CONFLICT DO NOTHING` that takes the write lock even when
   the pair exists. 48,000 connects at 45 to 85 commits a second is 19 to
   36 minutes of writer time on the measured disk. Servers recover anyway
   after PR 2, but the clients cells will measure this, not the fix. Add
   the same read-first skip for `RecordReach` and an hourly `last_used_at`
   (plan step 14) as one more pull request, or run clients as a separate,
   expected-to-fail cell?
3. **"Refuse early."** The refusal comes after `hello` and the read
   compare, not before the WebSocket upgrade, so unchanged servers are never
   refused. A pre-upgrade cap is left out until the measurement shows
   handshakes piling. Acceptable?
4. **The gate covers every write with a deadline**, so client connects and
   sign-in pages also fail fast under overload (503 for connects, still 500
   on pages). Keep it general, or enrollment only?
5. **"Indexed by server."** Device is added (connect's per-device count and
   `RevokeDevice`). Account deletion and the unclaimed scan stay scans.
6. Whether the hosted edge records origins, its CPU count and disk are not
   established (plan section 7); PR 3 matters only where recording is on,
   and the measurement's host size should match the hosted edge's.
