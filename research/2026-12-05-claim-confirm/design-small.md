# Design B-small: the server side of #1879 with no claim state on disk

Read: the record attempt head 37f0d161d and its body, design-record.md, all review rounds of the record attempt, origin/main 0bbd0e430 (`internal/edge/agent/{claim,state,session,signed}.go`, `internal/sshd/edge.go`, `internal/edge/relay/confirm.go`). Read-only, nothing run.
Anchor on main: `State.attemptClaim` already holds the state flock across `claim(admin)`, and `transferOwner` already holds it while it waits for the edge's answer. B-small is main's claim with that same wait added, plus four in-memory guards. `claim.json` keeps main's shape.

## 1. Design
1. Edge without `confirms_claims`: main's path, byte for byte.
2. Confirming edge, in `claimAttempt`: an in-process `a.claiming` TryLock. A second attempt while one runs is refused at once, with no attempt spent: `a claim of this server waits for the edge to confirm it; retry in a minute`.
3. `attemptClaim` as on main, under the flock: owner check, code check, the attempt counted, then `claim(admin)`, which is today's `claimServer` (member, identity, device). Admission runs before the report, as on main (see 5).
4. A code issued with `--admin` is removed right after admission succeeds, before the report, so it can never bind a second account. A crash between admission and the removal leaves the same window main has.
5. Still under the flock: `liveSession()` gives s. Register an in-memory waiter on s keyed by `grant.ConnID`, send `Claimed{Confirm}`, and wait. The reader hands the `ClaimResult` over without the lock, as `transferAnswered` does. One deadline of `handshakeTimeout` (10 s) covers both the send and the wait.
6. Success, with matching ConnID and Owner, and the pin still equal to `s.edgeKey`: `writeOwner` + remove the code in one locked step (main's `errors.Join`), then `setClaimed(reports)`. main's generation guard stays.
7. Anything else, with nothing written but main's spent attempt: a refusal, s ending (its close cause kept), a send error, the timeout, a failed owner write, or a pin mismatch. The claim also closes s (`CloseNow`) unless the edge refused, so the next enrollment runs main's `reconcileOwner`. An edge that stored the claim reports `claimed`, the server has no owner, and it sends `Ownerless`. The edge drops the owner, and the same code then claims again.
8. `reconcileOwner` reads the owner and sends `Ownerless` or `OwnerTransferred` under the flock. It therefore orders after a running claim: a success written first is re-asserted, never undone by a stale `Ownerless`.
9. The reader's `Unenroll`: it first fails s's waiters (terminal, nothing follows), then under the flock runs `ClearOwner` and `RemoveClaimCode`. An online removal cancels any code. `Agent.Leave` clears under the flock too.
10. `IssueClaimCode` refuses an owned server under the flock. It waits for at most one running claim.
11. Rollback: nothing new is on disk. An older binary's `reconcileOwner` sends `Ownerless` for a lost answer in the same way.

## 2. Reviewer findings (r1 omp 1-12, r2 Opus 1 + omp 1-9, r3 omp 1-10, b1 Opus 1 + omp 1-8, walk Opus 1 + omp 1-9; "o" = omp, "O" = Opus, w = walk)
Removed by construction: there is no record, no replay, no reservation, no pending claim and no resolver.
- r1o3, r1o4, r1o6, r1o7, r1o8, r2o6, r2o7, r3o3, r3o5, r3o9, wo3, wo5: they concern the pending claim, its replay, its resolver or its crash images. None exists.
- r2o1, r3o4, r3o8, b1O1, b1o2: they concern a reservation written before admission, its fsync, or its rollback field. None exists.
- r1o1, r2o3, r3o2, r3o10, wo4: pin and Trust races. The flock spans check, send, wait and owner write (step 6), and `Trust` takes it.
- Each removed by one small guard: r2o4 (the answer is handed over without the lock, and one with no waiter is dropped), r1o5 (Leave under the flock), r1o9 and r2o5 (issuance checks the owner under the flock), r2o2 (online removal removes the code), b1o4 (a failed owner write closes s), b1o6 (main's `setClaimed` guard), b1o7 (the close cause is kept), r1o10 (one deadline), wo6 (no 5 s settle wait), wO1, wo8 and wo9 (the walk models, adapted).
Kept from #2017: r2O1 (the CLI policy-close hint, f7fc9d473), and r1o12 and r2o9 (the test assertions, kept when the tests move).
Remains, with why:
- r3o1, b1o1, wo2: a removal at the edge while the server is offline, or a lost `Unenroll`, leaves the code usable by its holder until expiry or replacement. The server cannot tell it apart without edge-side state. Documented.
- b1o5: right after a lost answer, a rerun can get the real `server is already claimed (HTTP 409)` until the reconnect's `Ownerless` lands.
- r1o2, wo1: `BindIdentity` succeeds, then device approval fails. The `--admin` code stays usable after that failure, as on main. Outside #1879.
- r1o11, r2o8: after an unconfirmed fresh claim, the claimant is already admitted, so a replacement code needs `--admin <member id>`. The text says so.
- r3o6, r3o7: `Unenroll` or `reconcileOwner` can wait up to 10 s behind a running claim. After a removal, the CLI line may say rerun, and the rerun then shows the real `no claim code` refusal.
- Handled by a small change rather than removed: b1o3 (an older console that moves the pin without the flock; step 6's pin check stops the owner write), b1o8 (the server's text picks "same command" or "new code" from the code's attempts and expiry at failure), wo7 (the client's own 20 s handshake deadline also gets the CLI line).

## 3. What the person sees in each lost-answer case
- The edge stored the claim and the answer was lost (dropped or probed connection, database fault, 10 s timeout): the real cause, then `no owner is recorded on the server; it reconnects and tells the edge it is unowned. Run the same command again; if the edge answers server is already claimed, it has not reconnected yet: wait a few seconds.` When the code has no attempts left or has expired, the line names `sudo cloudfield-server edge claim-code --admin <member id>` instead. A recovery code always gets that line (step 4).
- The edge never stored it (replaced registration, edge restart before the commit): the same text. The rerun claims.
- The claim connection itself was cut (the edge stopped, the server process died): the client's real error plus #2017's CLI line. After a server crash the attempt was never written as spent.
- The edge refused: `the edge did not record the claim: <edge text>`. The code keeps its spent attempt, as on main.
- The answer arrived but the owner write failed: the real write error and a new-code line. The code was removed and the edge is corrected on reconnect.

## 4. Kept from #2017, and size (estimates, not measured)
- Kept: `internal/cli/edge.go` `unconfirmedClaim` and its test (plus the deadline case), `cmd/aether-server/edge.go` unchanged from main, and the docs/edge.md section rewritten shorter.
- Kept tests: edgetest `TestLostAnswerThenTheSameCommandClaims`, `TestClaimLostInAMoveProbeRunsAgain`, `TestClaimLostInAnEdgeRestart`, `TestFailedClaimRecordRecovers`, `TestClaimThenLeave`, `TestLeaveBeforeTheClaimIsRecorded`, `TestRemovalWhileTheClaimsAnswerIsLost`, `TestClaimWithAnEdgeThatDoesNotConfirm`.
- Walk: `TestClaimWalk` adapted. The pending, reservation and rollback-field model goes, and the rollback becomes plain main code on the same files. `TestClaimWalkCases` stays for the "remains" lines.
- Size: product code about 150-200 lines (claim.go about 90, session.go about 30, state.go about 20, Leave and issuance about 10, docs about 60), against about 830 in #2017. Tests about 1500, the walk about 1100 of them. A new branch from main, cherry-picking the CLI commits.

## 5. Unsure
- Admission before confirmation (step 3) keeps main's partial admission: an unconfirmed fresh claimant stays a super admin, with no edge owner. Admitting only after the edge confirms needs a read-only pre-check in `internal/sshd` (+60-80 lines), because otherwise the edge would briefly list a refused account as owner. Undoing admission needs store deletes that a crash cannot run. This needs a decision.
- Holding the flock in `reconcileOwner` delays enrollment by up to 10 s. I have not checked the edge's limit on the time from `Ready` to the first message.
- Whether to keep #2017's in-memory pong wait to close the 409 window (b1o5). wo6 shows it is not exact either.
- Removing any code on `Unenroll` (step 9) is new behaviour. On main, `Unenroll` keeps the code.
