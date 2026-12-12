# Where parallel sessions can duplicate work

**Give each outcome one owner before launch.** Cloudfield separates branches and
catches some retries. Two sessions can still pursue the same goal or make
incompatible changes, whether one person or two teammates launched them. The
conflict radar needs a shared path in both sessions’ reported changes
(`docs/coordination.md:3-10`, `internal/overlap/index.go:392-418`).

**Scope.** Cloudfield main `768abba05e45192a0c3068239ab4c1ba1422ecd2`. Assume
one server with coordination enabled. Confidence is high in the mechanisms
observed in source, guides and test assertions. Each bulleted scenario is an
inference and a proposed synthetic check. Confidence is moderate in how people
or agents might respond. No tests or live experiments ran. Incident history,
frequency, latency and merge outcomes are unknown.

## What Cloudfield protects

A workspace represents a repository. Each session runs an agent in its own
sandbox on its own branch. Cloudfield atomically reserves the branch name and
tries the full session ID on collision. An existing test gives two sessions the
identical task and colliding short IDs, then checks independent publication
(`docs/agents.md:8-11`, `internal/gitengine/checkout.go:273-294,309-322`,
`internal/gitengine/integration_test.go:361-397`).

The radar takes each active session's latest usable primary diff, groups by
workspace and exact path, then pairs distinct sessions regardless of owner.
A terminal status removes the session. The CLI and dashboard warn without
blocking. A test with two owners expects both rows flagged and the flags cleared
on merge (`internal/overlap/index.go:206-237,245-267,392-418`,
`internal/sshd/overlap_test.go:17-20,107-134`, `docs/teams.md:904-912`).

## Before edits

**Independent requests for one issue.** The Linear page shows **Open session**
when the dashboard already knows of a live matching link. The server attaches
the link to the launch. It looks up a retry by member and key, compares
parameters and returns a recorded session on a match. An empty key goes straight
to launch (`web/src/routes/linear/index.tsx:43-53`,
`internal/sshd/handlers.go:225-236,279-283,310-316`,
`internal/sshd/launch_replay.go:41-46,50-54,62-93`,
`internal/scheduler/launch_run.go:51-73`, `internal/store/runs.go:135-148`).

- Two drafts open before either launch appears. Model them with two admissible
  `run.launch` requests for one link from one member with distinct keys, then
  repeat across members using the same key. Expect two sessions in each pair.
  Retrying a recorded launch with the same member, key and parameters should
  return the original. Reuse the key after uncertain responses
  (`internal/sshd/launch_replay_test.go:41-63`).

**Same goal in different words.** For ordinary connector launches without a key,
identical in-flight calls can share a key. A separate lookup checks the member's
own workspace sessions created less than 60 seconds ago for exact task text and
compatible options
(`internal/ops/write.go:26-28,156-158,202-223,325-337,353-375,415-434`,
`internal/assistant/tools/tools.go:1163-1177`).

- Compare “retry failed exports” with “try exporting again after failure”.
  Expect two launches even seconds apart. With identical text and options and an
  eligible running session, expect reuse
  (`internal/ops/launch_test.go:278-315`). Parallel investigations can finish
  without generating any shared path. Split one goal explicitly
  (`internal/overlap/index.go:392-406`, `docs/teams.md:919-921`).

**A launch is still waiting.** Under capacity pressure, a request with `wait`
can reserve an ID and base in a separate table. Live peer discovery queries
session rows. When room returns, the dispatcher retries the stored request
(`internal/store/launch_intents.go:109-115,145-150`,
`internal/store/runs.go:328-338`,
`internal/sshd/launch_wait.go:118-129,379-390,413-430`,
`docs/failure-handling.md:1497-1517`).

- Lose the connection while waiting, submit a replacement with a fresh key, then
  restore capacity for both. Expect two starts. Compare a same-key retry with
  one start. Follow the original launch or confirm its cancellation first
  (`docs/agents.md:220-233`,
  `internal/sshd/launch_wait_test.go:96-107,131-140,157-164`).

**Unknown teammate.** Agent status prioritizes parent and child sessions and
radar matches among eligible peers. It returns up to 32 peers and 512 bytes per
task. A collaborator can see their own other session while a teammate's session
is absent even from the total under restricted workspace messaging
(`internal/coord/peers.go:120-130,154-171,205-219`,
`internal/protocol/coord.go:161-164,176,228`,
`internal/coord/peers_test.go:292-309,321-331`).

- Two teammates pick up the same bug. Put the first session 33rd among eligible
  peers, then move it into the first 32 with the bug description after byte 512.
  Expect an omitted session, then a clipped task. Check `peers_truncated` and
  `task_truncated`. Neither flags ineligible peers. Lead with the outcome and
  confirm ownership with the team (`internal/coord/mailbox.go:145-151`,
  `internal/coord/peers_test.go:259-289`).

## During edits

**Both check first.** Agents are told to notify peers whose work may overlap.
The checkout watcher schedules snapshots after changes and publishes paths
relative to the effective base (`internal/coordhooks/guide.go:95-99`,
`internal/gitengine/diffwatch.go:858-868,930-944,962-973`,
`internal/gitengine/diffstats.go:27-43`).

- Two agents with different tasks independently choose the same helper. Check
  radar before either write, after the first diff and after both. Expect a pair
  only after the second, even for unrelated functions in that file. Agree on
  shared files before editing. For competing decisions, ask and wait for a reply
  (`docs/coordination.md:1287-1291`).

**Different files or repository roles.** Within a workspace, the index compares
paths and skips diffs marked as extra repositories. The watcher sets that marker
from the checkout registration (`internal/gitengine/engine.go:102-117`,
`internal/gitengine/diffwatch.go:1095-1106`,
`internal/overlap/index.go:211-225,392-417`).

- One agent changes a producer from seconds to milliseconds. Another adds a
  consumer assuming seconds. Expect no pair for distinct paths. Likewise, edit
  one schema through an extra checkout and as another session's primary
  repository. Make both primary in the same workspace to see a pair. Assign the
  interface and test both sides together.

## When a warning could help

**Stale files.** A failed diff can publish `NotCurrent` and schedule a retry.
The index ignores the failure and keeps prior files
(`internal/gitengine/diffwatch.go:937-944,1053-1071`,
`internal/overlap/index.go:211-225`, `internal/overlap/index_test.go:107-116`).

- Move edits from one file to another during a failed snapshot. With peers on
  each, expect the old warning to persist and the new one to be absent until a
  successful refresh. Verify current diffs first.

**Missing warning.** Enhanced agents get no automatic overlap prompt. A working
Standard Codex session can receive one per changed set. Separately, a failed
initial dashboard overlap read becomes an empty list, which hides the chips
(`docs/coordination.md:407-415,476-480`,
`internal/scheduler/acp_session.go:553-561`,
`internal/coord/acp_wake.go:169-183,244-249,273-276`,
`web/src/store/sync.ts:252-260,330`, `web/src/store/diff.ts:267-282`,
`web/src/routes/diff/conflict-chips.tsx:15-21,68-70`).

- Keep the same overlap, fail only that read and compare agent modes. An
  Enhanced agent and its owner could both miss it. Inject a later overlap event
  to restore the chip. Check `cloudfield-internal status` at handoff
  (`docs/teams.md:914-917`, `web/src/store/sync.ts:749-762`,
  `internal/coord/acp_wake_test.go:498-519`).

**Unseen handoff.** A member controlling a subsession delays incoming mail. A
receipt can say `held`. Releasing the recipient's sandbox retires unacknowledged
mail, leaving history without future delivery
(`internal/coord/mailbox.go:303-312,1252-1272`,
`docs/coordination.md:637-640,1855-1858`,
`internal/coord/socket.go:221-224,267-270`, `internal/store/coord.go:605-617`).

- Send a change in file ownership. Compare release of human control followed by
  an inbox read with sandbox removal before any read. Expect delivery in the
  first case and retirement in the second. Keep the assignment open until the
  recipient agrees (`internal/coord/peers_test.go:142-164,204-217,227-235`).

**Late change of plan.** A send stores mail before waking readers. Unread mail
normally blocks a new success report. After a refusal and an inbox read, the
next report can pass that check even if new mail arrived
(`internal/coord/mailbox.go:433-439,687-695,1382-1387,1413-1416`,
`internal/coord/report.go:376-393`, `docs/coordination.md:1942-1953`).

- Refuse a report for unread mail, read it, then queue a scope change
  immediately before retry. Expect the retry to pass the mail check while the
  change remains unread. Recheck for scope changes before integrating. Delivery
  and acknowledgement record inbox progress only
  (`docs/coordination.md:232-240`).
