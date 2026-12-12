# Can two Cloudfield agents still do the same work?

**Yes, for one person and across teammates.** Start with one lead per outcome and
tests of shared interfaces. Pilot A’s discovery before investing in B’s checked
launch. A can find unlinked work across teammates without extending the shared
launch lock. Choose B first if simultaneous starts on one issue
dominate avoidable effort.

## What the evidence supports

Static observations for a single server at Cloudfield main
`768abba05e45192a0c3068239ab4c1ba1422ecd2`. Research references below are in this
directory at [`4ea69e458`](https://github.com/3xDevOps/cloudfield/commit/4ea69e458).

- Each session runs an agent in its own checkout and branch of a workspace (a
  repository and its base). Subagents inside a session share its checkout
  (`docs/README.md:23-28`, `docs/coordination.md:1721-1730`).
- `run.launch` replays recorded requests by member and key. Its test expects
  identical keyless calls to start twice. Connectors can reuse eligible
  same-member launches within 60 seconds. The Linear page offers to open a match
  already in client state (`internal/sshd/launch_replay.go:28-46`,
  `internal/sshd/launch_replay_test.go:41-63`, `docs/connectors.md:674-682`,
  `web/src/routes/linear/index.tsx:43-53`).
- The server stores the issue link. I infer one member using different keys
  or two members using the same key can start the same goal.
  Radar pairs active sessions reporting the same primary workspace path,
  regardless of owner. It skips extra repositories.
  Dashboard warnings leave edits unblocked
  (`internal/sshd/handlers.go:225-236,310-316,488-498`,
  `internal/scheduler/launch_run.go:51-73`, `internal/store/runs.go:130-148`,
  `internal/overlap/index.go:211-237,245-268,392-418`, `docs/teams.md:904-912`).
- With coordination enabled, agents can message eligible peers before editing.
  A queued note can remain unread. Enhanced agents must check status for overlap
  (`docs/coordination.md:3-7,232-240,476-480,1287-1291`).

**Historical evidence.** I repeated the path comparison for 300 PRs
(`replay.md:7-17,85-386`). Of 1,035 pairs open together with a common final path,
**439 shared only** `docs/dashboard-frontend.md`. Test for false alarms on shared guides.
Suppressing all docs would miss real conflicts like PR #2563’s Watch row
(`3963bf55b`, verified by remerge). The ledger records conflicting updates in 29
PRs, with 206 lacking a qualifying update (`replay.md:27-39,41-80`). Matching code
can also arise in one commit, as with the stale indicators on both cards in
`fa1d92a34` (`clones.md:16-23`). Neither measure identifies duplicate intent,
session ownership or hours lost.

## Trade-offs for both ownership groups

Expected effects assuming visible work in one primary workspace. Costs are
relative estimates. A and B refer to `proposal-a.md:43-73,86-94` and
`proposal-b.md:39-104`.

| Option | Duplicate goal before edits, including different files | Simultaneous starts | Incompatible edits | Deliberate parallel work | Added cost |
|---|---|---|---|---|---|
| Keep today | Manual discovery | Independent starts can pass | Same-path warning | No extra step | None |
| One lead, explicit split, combined tests | Can recognize paraphrases | Can split if both consult lead | Tests can catch cross-file failures | Lead assigns reviews | Low, ongoing |
| A | Same link or identical trimmed task across owners, manual word search | Both previews can miss. Late check warns after launch | Optional shared-path plans | Visible separate launch | Medium, two reads plus attention |
| B | Shared link across owners, identical unlinked text only within owner | Can intercept second checked start | Optional plans and Git simulation for shared paths | Override needed on match | Higher, serialized lookup, queue recovery and plan state |
| Exclusive issue claim | Shared identifier only | Serializes participating launchers | Misses distinct issues | Needs split and takeover rules | High, durable lifecycle |

## Feasibility and dissent

**A can miss races.** Two previews can both return empty. A late check may save
work only if someone sees it in time. Match before limiting. Agent status caps
peers at 32 and tasks at 512 bytes. Reuse the indexed nonterminal filter for exact
matches. Word search ranks hits across fields and can bury a match. Apply
visibility including extra repositories before ranking, then require messaging
rights for agents. A child may inherit its parent’s link, so group related reviews
and preserve **Launch separately** (`docs/coordination.md:195-228,274-275`,
`docs/teams.md:751-766`, `internal/store/run_list.go:131-180,374-380`,
`internal/children/dispatch.go:631-635`).

**B can serialize matching starts.** After replay, check under the existing
admission mutex held through creation. Include queued and provisioning rows. Using
`Live()` would miss both. For two matching checked launches with stable mutual
visibility, the second sees the first while it remains nonterminal. Exclude
overrides, resumes and unchecked callers. Test spare adoption with unlinked tasks
only (`internal/sshd/server.go:218-226`,
`internal/sshd/handlers.go:279-283,433-449,488-498`,
`internal/scheduler/launch.go:410-446`, `internal/domain/domain.go:64-88,109-113`,
`internal/scheduler/spare.go:151-160`,
`internal/scheduler/spare_claim.go:160-180`).

**Reject B’s queued refusal as specified.** Waiting creates no session. Recheck at
dispatch, but preserve a recoverable draft first. The dashboard discards it on
queuing. Refusal clears stored parameters, leaving at most 200 task bytes. A new
key alone cannot restore a planned review (`docs/failure-handling.md:1507-1517`,
`internal/sshd/launch_wait.go:56-57,125-129,384-416`,
`web/src/components/launch/launch-dialog.tsx:417-426`,
`internal/store/launch_intents.go:247-250`).

**Defer plans and pairwise Git.** Plans need participation, expiry and atomic
comparison. Each radar snapshot lookup lists active sessions and can return
stale paths. Batch reads and track freshness separately
(`internal/overlap/index.go:211-225,274-307`). A producer changing units and a new
consumer assuming old units can merge cleanly. Test them together
(`gaps.md:107-117`, `sources.md:68-73`).

## Ranked trials and rejection rules

1. Compare current practice with explicit ownership and combined tests
   (`docs/teams.md:919-921`). Keep current practice if added time exceeds
   time saved on duplicate work and rework.
2. Test A against the better baseline. Use identical scripted pairs separately for
   one owner and teammates. Include read-only research, paraphrases, inherited
   reviews, shared guides, hidden matches and simultaneous starts. Require
   fewer substantive repeats and net minutes saved in both groups, counting
   skipped checks and interruptions. Measure irrelevant prompts per unrelated
   launch. Reject any visibility error or lost split.
3. Test B against A for issue races. Race retries, delayed dispatch
   and unrelated launches. Check recovery of a long draft after refusal.
   Reject any double admission in scope, lost draft or savings erased by
   contention. Measure p95 admission time. Trial plans separately if same-path
   rework persists. Reject unless net rework time falls.

High confidence in cited mechanics, moderate in feasibility, low in savings.
Static review and ledger checks only. No live trials, adoption data, latency
measurements, full replay rerun or independent external replication.
