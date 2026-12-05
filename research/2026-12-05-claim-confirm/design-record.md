# Design: the edge confirms a claim before the server spends its code (#1879)

Base: origin/main d517ce491 (#1768, #1793 merged). Read-only; nothing run.
## 1. Protocol
New wire pieces, no protocol number (section 3):
- `Ready.ConfirmsClaims bool` (`confirms_claims`, omitempty): this edge answers a `Claimed` that asks for it.
- `Claimed.Confirm bool` (`confirm`, omitempty): the server waits for the answer and keeps its code until then.
- `ClaimResult{ConnID, Owner, Error}` (edge to server, `claim_result`), shaped like `OwnerTransferResult`.
  Empty `Error`: the edge's row for this server holds `Owner`. Otherwise a definitive refusal, `ownership report refused: <reason>`.
Binding: `ConnID` is the claim grant's conn id, which the edge signed in the grant and keeps in `Relay.claims`
with server id and account; `Owner` must equal the grant's account (today's checks in `claimReported`). No code
hash goes on the wire: the edge never sees the code.

Edge, `claimReported` with `Confirm` set:
1. Take the server's turn (`r.turn`, on `r.ctx` + `directoryTimeout`, not `reg.ctx`), as enroll, leave and `Remove` do.
2. Record only from the current registration (`r.servers[id] == reg`). Otherwise send nothing: `reg` is being
   cancelled with `errReplaced`, and the server reports again on its next connection.
3. Grant present (not expired, this server, this account): `RecordClaim`. Delete the grant only once it commits
   or is refused; a store or context failure keeps it, closes the channel as today, and the server reports again.
4. Grant absent (consumed, expired, dropped by a leave, or lost in an edge restart): read the row (new
   `Directory.ClaimedBy`, backed by `Store.Server`). Owner equals `Owner`: answer success and mark `reg.claimed`,
   recording nothing. Anything else: answer the refusal. Nothing is recorded without a grant.
5. `RecordClaim` on a row that already has this owner returns nil (checked in the same transaction), so a
   repeated report is a success, not `ErrHasOwner`. 6. A refusal is answered with `ClaimResult`; the channel stays open.
`leave` and `Remove` drop the server's entries in `Relay.claims` while they hold the turn. A report that arrives
after a removal therefore finds no grant and no row, and is refused. That is the fence the round-4 omp review
(P1) asked for, without a generation counter.
Without `Confirm` (an older server) `claimReported` stays exactly as on main, `errClaimRecorded` included.

Server (agent), when the live session's `Ready` had `ConfirmsClaims`:
- `attemptClaim` under the state lock: check the code, spend the attempt, run `claimServer` (member and device,
  as today), write `keys/sha256-<fp>/claim_pending.json` {conn_id, owner, admin, since}, release the lock.
  Then send `Claimed{Confirm}` and wait outside the lock: an answer, or a session change, after which it sends
  again on the next live session. The wait lasts `handshakeTimeout` (10 s), inside sshd's 30 s handshake and the
  CLI's 20 s.
- Success: under the lock, write the owner, remove the code and the pending file, `setClaimed`; SSH auth succeeds.
  This is the only point where the code is spent and the owner stored.
- Refusal: remove the pending file; the code keeps its spent attempt (as for a `claim()` error today); the person
  sees the edge's text in the claim banner (`RefusedClaimFailed` detail).
- No answer in 10 s: the pending file stays and the code stays reserved. The person sees
  `the edge has not confirmed the claim yet; the server reports it again when it reconnects. Check with
  cloudfield link <server id> in a minute` (wording settled in the PR). Another attempt while a pending file
  exists is refused with `a claim of this server waits for the edge to confirm it`.
- `edge status` owner line (`cmd/aether-server/edge.go:266-271`): `none; claim by github <subject> waits for
  the edge to confirm it (since <time>)`.
- A `ClaimResult` with no waiter (duplicate or late): applied under the lock only if the pending file has the same
  conn id and owner; otherwise logged at Info and ignored, as `transferAnswered` does.

## 2. Recovery
A pending file is reported again (`Claimed{Confirm}`, same conn id) by whichever live session sees it under the
state lock with no in-process waiter on it: in `reconcileOwner` (before `setLive`, answer read in `serve`), and
on the `pushDirectory` tick (`directoryRefresh`, 1 min) for a pending file another process wrote after this
session reconciled (the old daemon in a restart). The outcomes:
- Reconnect or move probe: the grant was kept (step 3), so the report on the new connection records it; or it
  was recorded and the answer lost, so step 4 answers success. The SSH claim usually succeeds inside its 10 s
  (redial backoff starts at 1 s).
- Daemon restart: the new daemon reports the old daemon's pending file; success writes the owner and spends the code.
- Edge restart before the commit: the grant is gone from memory and there is no row, so the report is refused.
  Pending removed and the attempt refunded. The claim connection went through that edge and was cut, so the person
  saw it fail. This is the one case where they claim again (section 6).
- `edge leave`: `Agent.Leave` also removes the pending file. If the claim committed first, the leave reads
  claimed and deletes the row. If the leave's channel came first, the claim is not recorded (step 2), the leave
  drops the grant, and any later report is refused. A daemon owner written after the leave cleared state is
  cleared at its next `Ready` unclaimed (`forgetOwner`). Since only the current registration records, no `Ready`
  unclaimed can be stale, and `forgetOwner` stays as it is.
- Idempotent both ways: the edge (step 4 or 5) answers a repeat with success, and the server applies an answer
  only to a matching pending file.

## 3. Compatibility
- New server, old edge: `Ready` has no `ConfirmsClaims`. The server sends `Claimed` without `Confirm` and spends on
  the write, as today, so nothing hangs. A pending file left from a newer edge (rollback) is removed with a warning
  and the attempt refunded.
- Old server, new edge: no `Confirm`, so main's path, unchanged.
- Old edge receiving `Claimed.Confirm`: never sent (gated on `Ready`); `json.Unmarshal` would ignore it anyway.
  Old server receiving `ClaimResult`: never sent without `Confirm`; `readMessage` skips unknown types anyway.
- Protocol number: none needed. A number is cumulative ("first version whose servers ..."), and the
  next numbers are claimed by other work. Capability fields follow the `Hello.NoticeNonce`/`Ready.Notices`
  precedent. Until `Ready` is signed, a party on the path could strip the flag, which only falls back to main's behaviour.
- `packaging/edge/upgrade.json`: unchanged (protocol stays 7, no migration, store_schema 3, no listed file changes).
- docs/edge.md "Server id and claiming": confirmation, pending status line, retry text, refusal, mixed versions.
## 4. The orderings from #1879
1. Claim during `edge leave`: the leave channel installs, so the running channel is not current and its report
   records nothing; the leave drops the grant and the redialled report is refused. No row, no owner, no code,
   `left` is true. If the claim is first: recorded, then removed by the leave.
2. Claim overtaken by a restarting daemon: the old report is not current, so nothing is recorded; the new daemon
   reports the pending file; the grant is kept, so it is recorded on the new registration, the owner is stored,
   and the code spent. Agree.
3. Report cannot be recorded: replaced or store error keeps the grant and the report is repeated (recorded, or
   success by step 4); the code is unspent until then. Edge restart: refused, refunded, person reruns (section 6).
4. Recovery claim and leave: both run in the turn. Claim first: the leave deletes the row (the leave was later).
   Leave first: grants dropped, refused; no write-back after the DELETE.
5. Claim between the leave channel's read and its swap: the swap is in the turn, so as in 1.
## 5. Sizes and split (estimates)
- PR A `feat(edge): confirm a stored claim to a server that asks`: proto (fields, `ClaimResult`, encode tests),
  relay `claimReported` confirm path, grants dropped in `leave`/`Remove`, `ClaimedBy`, idempotent `RecordClaim`,
  relay and store tests with a scripted server. About 450 lines. Inert until a server sets `Confirm`.
- PR B `fix(edgeagent): spend a claim code only after the edge confirms the claim`: pending file, wait and
  resend, reconcile and tick, `Agent.Leave`, status line, docs, edgetest scenarios with real agent, relay and
  store: move probe, `edge leave` both orders, late claim after a removed row, server restart after spending,
  server restart while pending, old/new pairings in `compat_test.go`. About 550 lines. Closes #1879.
- A lands before B and can ship alone. B is over 400 lines because its tests need the real agent's pending path
  and cannot precede it.

## 6. Unsure
- An edge restart between receiving the report and committing it makes the person claim again. Avoiding that needs
  durable claim grants (an edge migration and a store_schema bump), or recording from the server-held signed grant
  past expiry. The second reopens the late-claim-after-leave fault. Is this one case acceptable?
- Whether the relayed claim SSH connection survives a control-channel replacement in every case. A round-3 review
  review says the claimant saw success after a probe. If it does not, the person sees the "not confirmed yet"
  text and `cloudfield link` later.
- `aether-edge servers remove` runs in another process and cannot drop in-memory grants, so a report within 60 s
  can re-create the row. That is a claim the server validated; it is not changed here.
- `claimServer` keeps the member and device when the edge refuses, as on main when the send fails.
- Taking the turn blocks the reporting channel's reader for at most about 20 s (turn plus record), below the idle
  timeout, as #1793 measured.
