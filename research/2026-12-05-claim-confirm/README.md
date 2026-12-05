# Claim confirmation attempts (#1879)

Issue #1879: the server spends a claim code and stores an owner before the edge has stored the claim. A lost answer, a move probe, an edge restart or `edge leave` during the claim leaves the server and the edge disagreeing about who owns the server.

## What was tried

- Record attempt (#2017): the edge confirms a stored claim with a new `ClaimResult` message. The server keeps a claim record on disk (`edge/claim.json`) across connections, reports a pending claim again after a reconnect or restart, and spends the code only on the edge's answer. Design: `design-record.md`.
- Small attempt (#2118): the same edge answer, but the server waits for it once, under the state lock that `attemptClaim` already holds. Nothing new is stored on disk. A lost answer closes the control connection, and main's `Ownerless` reconciliation corrects the edge on the next one. Design: `design-small.md`.

## Why both stopped

Each review round found new faults in the server's claim state: crash images between the owner write, the code removal and the record, pin changes during a claim, removal while offline, admission before confirmation, and advice text that named a command that could not succeed. A fix in one place opened the next. `findings.md` lists each distinct finding with the attempt it applied to and what became of it.

## Decision

The server's claim stays as on main. A separate pull request makes the client explain a dropped claim (`unconfirmedClaim` in `internal/cli/edge.go` on those branches).

## Where a later attempt should start

- Admission (member, identity, device) runs before the edge's answer on main. Admitting only after the answer needs a read-only pre-check in `internal/sshd`; `design-small.md` section 5 and the small attempt's `a98b3a68b` show one.
- A removal at the edge while the server is offline, or a lost `Unenroll`, cannot be told apart from a lost answer without edge-side state (`findings.md`, offline removal).
- Define the crash images first (owner written, code unlinked, `--admin` identity bound), then write the walk cases, then the code.
- The edge side (`internal/edge/relay/confirm.go`) was not the source of the faults; the design for it is in `design-record.md` section 1.

## Test harness

`walk/` holds the seeded random walk of the small attempt and `walk-record/` that of the record attempt, as `.go.txt` so they do not compile here. To restore one, copy the files into `internal/edge/agent/` and drop `.txt`. Each needs the attempt's own product code (branches `fix/edgeagent-claim-confirm-small` and `fix/edgeagent-confirmed-claim`). Run with `go test ./internal/edge/agent -run TestClaimWalk -args -claim-seeds=5000`.
