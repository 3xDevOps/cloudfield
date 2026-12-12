# Proposal B — Check for existing work before launch and before edits

**Cloudfield can prevent some repeat requests and isolate checkouts. Two
independent sessions can still implement the same fix or make incompatible
changes, whether one person owns both or teammates own one each.** Pilot a
server check at launch and an advisory check before the first write. Keep
Git integration a separate decision.

## What the source establishes

Cloudfield main `768abba05e45192a0c3068239ab4c1ba1422ecd2`. Observed in
source, guides and test assertions, with high confidence for these paths.

| Stage | What happens today |
| --- | --- |
| Start | A workspace is a repository plus settings. A session runs one agent on a task in its own sandbox and branch. Git reserves branch names atomically even for identical tasks. `docs/teams.md:362-366`, `docs/quickstart.md:337-340`, `internal/gitengine/checkout.go:256-268` |
| Retry | `run.launch` replays a recorded result by member and idempotency key, checking the request fingerprint. An empty key goes through each time. A failed receipt write can leave a started session without replay. The test expects two identical keyless calls to launch twice. `internal/sshd/launch_replay.go:28-46`, `internal/sshd/launch_replay.go:62-76`, `internal/sshd/launch_replay.go:84-98`, `internal/sshd/launch_replay_test.go:41-63` |
| Find prior work | Keyless connector launches can reuse that member's matching session within 60 seconds, subject to option and state checks. Keyless templates only deduplicate in flight. The Linear page offers **Open session** on a live issue match in its local list, with no owner filter. `docs/connectors.md:674-682`, `docs/connectors.md:863-870`, `internal/ops/write.go:325-375`, `web/src/routes/linear/index.tsx:43-52` |
| Coordinate | The memory brief includes up to five recent finished sessions. Agent status prioritizes parents and subsessions, then active or recent overlaps, then other eligible workspace peers, capped at 32 peers and 16 files per peer. Agents should message affected peers before editing. A sent message can still be unread. `docs/memory.md:46-55`, `docs/coordination.md:214-240`, `docs/coordination.md:273-275`, `docs/coordination.md:1287-1296` |
| Edit | Radar pairs distinct active sessions by primary workspace and exact changed path regardless of owner. A failed snapshot marked `NotCurrent` leaves previous paths in place. Extra repositories are skipped. CLI and dashboard warn without blocking. Supported hooks can warn agents, while Enhanced agents must check status. `internal/overlap/index.go:211-237`, `internal/overlap/index.go:392-418`, `internal/overlap/index_test.go:107-115`, `docs/teams.md:904-912`, `docs/coordination.md:476-480` |
| Integrate | `run.git.log` predicts conflicts between HEAD and the locally known upstream base. `Landed` checks whether a change reached the server's base history. Neither comparison takes two live working trees as inputs. `docs/local-gateway.md:2037-2051`, `internal/gitengine/landed.go:51-56` |

The extra-repository exclusion dates to PR #522 (`31b6656fd`). PR #2363
(`fa1d92a34`) added the stale-snapshot exclusion.

**Inference, high confidence within these paths.** Separate keys or separate
members can pass admission for the same issue. The handler resolves the link
and stores it with the task without testing for a competing goal
(`internal/sshd/handlers.go:225-236`, `internal/sshd/handlers.go:279-295`,
`internal/sshd/handlers.go:309-329`, `internal/scheduler/launch_run.go:51-73`,
`internal/store/runs.go:125-160`). Radar needs both diffs. Two edits to
unrelated functions in one file can warn. Conversely, changing a producer
to emit milliseconds while adding a consumer that expects seconds in
another file can merge cleanly and break behavior. These are constructed
examples. Frequency and cost are unknown.

## Proposed sequence, one ticket per step

**1. Guard interactive launches (medium).** Offer a checked start in the
dashboard and CLI, negotiated with the server. On one server, look for
nonterminal sessions in the same primary workspace. Match the same linked
Linear issue by canonical URL across owners. For the same current owner,
also match two unlinked tasks with nonempty, byte-identical text. Ignore titles,
summaries, model and billing account. Show the reason and **Open session**
or **Start separately**. Never attach, steer or transfer work automatically.

- Put the check in `run.launch` after replay and fresh authorization, under
  the existing admission mutex. Query live rows directly, filter visibility
  before limiting results and keep Git and network calls out of the check.
  The mutex spans durable creation or spare adoption
  (`internal/sshd/server.go:218-226`, `internal/sshd/handlers.go:433-449`,
  `internal/sshd/handlers.go:488-498`, `internal/scheduler/launch.go:410-446`,
  `internal/scheduler/spare_claim.go:160-180`). Thus two equivalent checked
  starts with mutual visibility admit one while it stays live. No new lock
  or ownership table. Measure contention on this shared path.
- Include the proposed check option in the fingerprint and queued request.
  A waiting request reserves no goal. Check again on dispatch. Return a
  conflict before creation, end a waiting conflict as refused and store
  only a generic reason. Resolve visible links afresh. A deliberate override
  uses a new key. Never retry a conflict automatically. Extend queue storage
  and dispatch (`internal/sshd/launch_wait.go:111-129`,
  `internal/sshd/launch_wait.go:400-467`).
- Exclude resumes, delegated work, schedules and older callers from the
  guarantee. Show when checking is unavailable. Split assignments, reviews
  and paused sessions make even exact matches ambiguous.

**2. Check intended edits (medium).** Advertise an optional coordination
call and CLI command in the agent instructions. Before writing, an agent
submits a bounded set of exact repository-relative paths, replacing its
previous plan. Atomically register and compare plans on the server so the
second caller sees the first. Compare those paths against observed changes
even from agents that never declared a plan. Batch the lookup against
`internal/overlap/index.go:274-307`. Start with primary workspaces.

Return only shared paths, eligible peers and evidence marked **planned**,
**changed** or **stale**. Track snapshot freshness separately from retained
paths. Missing data means **unknown**. On a hit, prompt the second agent
to propose a split by message and continue independent work. Expire plans
after ten minutes unless explicitly renewed, clear on release, handoff or
end, and require redeclaration after restart. Use a server generation and
revision to reject late replacements. Plans confer no rights and never
feed radar. Skipping this call still leaves the existing warnings.

**Trust boundary for all steps.** Derive identity on the server. Require
current access to every repository of each result. For agent responses
also require enabled coordination and ordinary peer messaging permission.
Filter before counts, recheck before delivery and treat paths as data.
Reuse `internal/sshd/workspace_scope.go:69-88`,
`internal/coord/peers.go:211-226` and `docs/coordination.md:2247-2253`.
Keep plans in memory. Collect aggregate counts only.

**3. Defer pairwise Git prediction (high).** If path warnings prove noisy,
offer an on-demand comparison for one visible overlapping pair. Use the
server's immutable snapshot trees at a common base. Equal complete trees
show identical content, even if the goals differ. Otherwise make temporary
sibling commits on that base and run Git's merge prediction in disposable
storage. Reuse the scratch pattern in `internal/gitengine/landed.go:133-166`
and validate both trees (`internal/gitengine/snapshot.go:884-903`). Never
execute either checkout. Bound time, bytes and parallelism. Treat stale or
incomplete snapshots and mismatched bases as **unknown**
(`internal/events/event.go:386-415`).
Report Git conflicts or a clean simulation for that pair only. For the
units example, run a producer-to-consumer test on the combined revision
in CI. A clean simulation cannot settle that question.

## Decision and stop conditions

Doing nothing costs no engineering time and leaves discovery to people and
agents. A cheap client-only issue or task hint extends the Linear pattern
but misses simultaneous starts. Prefer step 1 for duplicate starts and
step 2 for different tasks converging on the same code. Neither catches
paraphrases on disjoint paths. Avoid automatic semantic vetoes and file
locks. They would obstruct deliberate parallel work on ambiguous evidence.

**Proposed evaluation.** Compare current, hint-only and checked flows on
the same labeled synthetic tasks, separately for one owner and teammates.
Race launches, retries, spare claims and queued dispatch. Include
independent reviews, disjoint edits, conflicting edits,
equivalent patches, cross-file behavior changes, access changes, expiry
and restart. Score duplicate implementations begun, warnings before the
second edit, interruptions of intentional work, integration failures and
p95 admission latency. Count skipped checks in the denominator.

Stop rollout on any double admission within the guarantee, visibility error
or lost intentional launch. Keep hints unless step 1 cuts duplicate starts
and saves more time than interruptions and latency cost. Drop step 2 if
it fails to reduce rework time across all eligible pairs, skips included.
Prototype step 3 only if false alarms dominate review time. Drop it if
comparison costs exceed measured savings or any stale result reads clean.

**Limits.** Medium confidence in feasibility, unknown adoption and savings.
Static repository review only. No runtime, agent, deployment or usage
checks, incident sampling, exhaustive launch-surface audit or benchmarks.
