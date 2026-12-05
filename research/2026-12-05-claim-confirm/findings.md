# Review findings

Attempts: `record` is #2017 (claim record on disk), `small` is #2118 (one wait under the state lock). Status comes from the review files, the branch commits, the walk cases and later rounds; it was not re-run. `fixed`: a commit, a walk case or a later round shows it. `open`: raised and not fixed when the attempt stopped. `documented`: kept as a stated limit. `not checked`: no evidence either way.

## Record attempt

- Pin changed by `edge trust` while a claim is pending: the live session of the old key can accept, report or resolve a claim, or a replay deletes an unrelated code. Fixed: the pin is checked under the state lock and `Trust` removes the record.
- A move probe displaces the control connection during SSH authentication, so no pending record is written. Not checked.
- A refused `--admin` claim leaves the code reserved for the first account. Fixed by restoring the claimant on refusal.
- A refusal after the identity bound but before device approval releases the reservation, so another account can bind to the same admin. Open (the same on main).
- A crash between the reservation write and admission leaves the same `--admin` code unbound. Fixed: an unadmitted record is ignored and the same account can retry.
- A crash after the owner write and before the record removal leaves an owner on an unclaimed edge. Fixed: reconciliation reports the pending claim again.
- `Leave` clears owner and record without the resolver's lock, so a queued success can restore the owner. Fixed: `forgetClaim` takes the lock.
- Removal at the edge of a row whose claim report failed: a replay re-creates the removed server. Not checked.
- An unrecorded claim cannot survive a 61 s outage or a database fault, because the edge's grant expires at 60 s. Documented.
- Every directory change restarts the replay timer, so a replay can be postponed. Not checked.
- Issuance while a claim is pending returns a code that confirmation then deletes. Fixed: issuance refuses an owned server or a pending claim under the lock.
- A stalled control write takes 10 s before the 10 s answer timer starts, so the client's 20 s limit expires first. Not checked.
- The advised bare `edge claim-code` fails after admission created the member; it needs `--admin <member id>`, including after a pin replacement. Not checked.
- A removal assertion in an edgetest accepted `err == nil` where it must require `ErrNotFound`. Not checked.
- A removal at the edge while the server is offline, after a lost answer, leaves the code usable by the removed claimant. Documented.
- A removal that is delivered cancels a used code. Fixed (`aa087073b`).
- A duplicate `ClaimResult` blocks the reader on the state lock while a transfer waits for its reply. Fixed: results are queued and transfer replies stay in the reader.
- `edge status` shows only the owner while both an owner and a pending claim exist. Fixed: both lines.
- A claim cut off by an edge restart ends with a websocket policy-violation close, so the rerun advice does not show. Fixed: the CLI treats that close as an unconfirmed claim.
- An older console binary moves the pin without the state lock, so a reserved code claims through the new key. Fixed (walk case).
- A rolled-back server binary can use a reserved code. Fixed (walk case).
- The state directory is not synced after the rename, so power loss can drop the reservation. Open (predates both attempts).
- A resolver applying an old answer outlives its connection, and a duplicate can win the waiter. Not checked.
- `Unenroll` waits for the state lock while a transfer waits for the reader. Documented: bounded by 10 s, and the same on main.
- Online removal closes the claim socket before the removal banner reaches the client, so the client shows the retry line. Not checked.
- A recovery code tried by an account already bound to another member stays reserved for the wrong account. Not checked.
- `edge status` reads owner, code and record separately and can show a spent code as usable. Not checked.
- A failed owner write after an edge answer leaves a pending record and a healthy session. Fixed: the session closes (walk case).
- `connected` does not mean the edge applied `Ownerless`, so the rerun can get `server is already claimed`. Fixed by waiting for the acknowledgment (walk case); the small attempt documents it instead.
- The advisory `claimed` state is written after the lock is released and can overwrite `unclaimed`. Fixed (walk case).
- The waiter gets a generic error instead of the control connection's close cause. Fixed (walk case).
- The advice names a rerun when the last attempt is spent or the code expired. Fixed (walk case).
- A rollback leaves the pending file, and rollback reconciliation drops it without telling the waiter. Not checked.
- Docs said a bare `edge claim-code` reports the pending diagnostic; it reports the existing-member refusal. Not checked.
- The edge-restart test retried with a new code instead of the same command. Not checked.
- The walk's removal model cancelled an unused code that the product keeps, so some seeds failed. Not checked.
- Walk model: a second enrollment after `Ownerless` keeps the row in the real store but not in the walk; for a non-confirming edge the two completion orders check different invariants. Not checked.
- The 5 s settle wait reports `connected` before the pong, and the timeout text treats it as retryable. Not checked.
- A paused edge hits the client's 20 s handshake deadline and prints only `context canceled`. Fixed in the small attempt (deadline handling in `unconfirmedClaim`).

## Small attempt

- A claim whose data connection outlives the control connection is admitted with no report or answer. Fixed (`e4c3b682f`).
- A crash after the `--admin` identity bound leaves the code usable by a second account, and a crash during the wait restores the spent attempt. Fixed: the code is removed before the first admission write and the attempt is persisted first.
- A pin change during admission makes `writeOwner` store the owner under the new key. Fixed: the pin is checked before and after the owner write.
- A device key reserved by a host passes the pre-check and fails at registration. Fixed (`a98b3a68b`).
- A waiting device on the selected admin link fails the pre-check, but admission would accept it. Fixed (`a98b3a68b`).
- An owner write that succeeds with a failed code unlink was reported as unowned. Fixed: the advice is the link line.
- A device revoked during the wait loses the new-code advice inside a nested banner. Fixed (`df9229ffe`).
- `Unenroll` waits for the claim before deleting the code, so the claimant is told to rerun a doomed code. Fixed: removal is classified and the advice is a new code.
- The CLI deadline test used `os.ErrDeadlineExceeded`, which the websocket read does not return. Fixed (`79b96ff0e`).
- Account deletion is acknowledged before a confirmed claim creates its identity, so the deleted account can be admitted and recorded as owner. Open.
- A used code survives a stop after the owner rename and before the unlink, and an offline removal then lets the claimant reuse it. Open.
- Admission and its pre-check wait on `registerMu` without a context, so a member removal can hold admission past 10 s. Open.
- A lost answer on the last attempt, or a stop after `--admin` invalidation, gives only a rerun hint that cannot work. Open.
- A repin during the wait to a key that already has an owner says no owner is recorded and promises a retry. Open.
- `docs/edge.md` said a successful legacy `--admin` claim leaves the code usable; it removes it. Open.
- The 10 s wait is the server's, the client's own limit is 20 s, and admission after the wait can exceed it. Observed, not fixed.
