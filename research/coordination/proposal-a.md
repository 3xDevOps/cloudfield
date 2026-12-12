# Find related work before starting another session

**Cloudfield can still start the same work twice for one person or across
a team.** It isolates checkouts, handles some retries and warns about
shared files. Pilot search beside
**Launch** so people can reuse a session or agree on a split before spending
time on it. Defer locks.

## What Cloudfield stops today

Static observations at Cloudfield main `768abba05e45192a0c3068239ab4c1ba1422ecd2`.
High confidence in the cited paths. I read the tests without running them.

| Question | Evidence |
| --- | --- |
| Can two agents overwrite the same working copy? | A workspace contains a repository and its base. Each session (one agent on a task) gets a separate checkout and branch, including a child session. Subagents within a session share its checkout. `docs/README.md:23-28`, `docs/coordination.md:1721-1731` |
| Will a repeat start twice? | `run.launch` replays a recorded request by member and idempotency key. Its test expects two launches for identical keyless calls. The connector separately reuses eligible matching launches by that member within 60 seconds. `internal/sshd/launch_replay.go:28-46`, `internal/sshd/launch_replay_test.go:41-63`, `internal/ops/write.go:26-28`, `internal/ops/write.go:325-372` |
| Can people find existing work? | `cfd sessions` lists visible work. Dashboard Search supports owner filtering. The Linear page offers **Open session** for the first matching live issue link in client state. A child can inherit that link. `docs/teams.md:786-792`, `docs/dashboard-frontend.md:3297-3317`, `web/src/routes/linear/index.tsx:43-53`, `internal/children/dispatch.go:631-635` |
| Can agents coordinate before edits? | Yes. With coordination enabled, `cloudfield-internal status` lists parent and children first, then current or recent overlaps, then other permitted workspace peers. It returns at most 32 peers with bounded tasks. Agents are asked to send plans before editing. A receipt only confirms queuing. `docs/coordination.md:214-240`, `docs/coordination.md:274-275`, `docs/coordination.md:794-796` |
| What triggers a warning? | Radar pairs distinct active sessions by primary workspace and identical changed path, independent of owner or branch. It skips extra repositories and stale snapshot events, and clears terminal sessions. The dashboard and CLI warn without blocking. `internal/overlap/index.go:206-237`, `internal/overlap/index.go:392-419`, `docs/teams.md:904-912` |
| Will the agent hear it? | Supported hooks and working Standard Codex sessions can get notices. Enhanced agents must check status. Radar stays active even with coordination disabled. `docs/coordination.md:407-414`, `docs/coordination.md:476-480`, `docs/coordination.md:2247-2253` |

PR #388 (`25562c81d`) added workspace discovery before file overlap.
For ordinary workspace peers, protection and workspace policy can limit
contact with another member's session. Viewer-owned sessions have no peers
(`docs/coordination.md:195-212`).
The memory brief lists recent finishes and a live count (`docs/memory.md:46-55`).
The optional context pack also covers recent finishes (`docs/knowledge.md:237-242`).

**Inference, high confidence.** One person using fresh keys or two teammates
using the same key can commission the same fix. The launch path passes
the issue through as session data
(`internal/sshd/handlers.go:225-236`, `internal/sshd/handlers.go:310-316`,
`internal/store/runs.go:130-148`). I found no task reservation on this path.
Two investigations can duplicate all their effort with empty diffs. Edits
to separate functions in one file can trigger radar. Git's conflict preview
compares a session with its last fetched base
(`docs/local-gateway.md:2037-2051`). None of these signals proves two
independent changes will work together.

## Proposed workflow

1. **Discover** related work with a read-only server query at launch.
   Within the primary workspace, rank visible open sessions by matching
   nonempty canonical Linear URL, then identical nonempty trimmed task. Limit results
   after matching. Offer manual word search for rephrased work and list
   recent finishes separately for people. Reuse issue parsing and session
   search filters (`internal/linear/issueurl.go:21-38`,
   `internal/store/run_list.go:131-180`). Keep retry keys independent.
2. **Choose** from up to three matches showing reason, owner, label, state and
   age. Group children under a visible parent. Keep the draft. For your
   work offer **Open** or **Resume** where allowed. For a teammate offer
   **Open** and, if allowed, **Message** to propose a split. Confirm before
   sending. Keep **Launch separately** visible for reviews and agreed splits.
3. **Catch races** by repeating the query when the new session appears.
   Exclude the new session and previously accepted matches. Include delayed
   starts since a waiting request has no session yet
   (`docs/failure-handling.md:1507-1516`). Show late matches once per pair,
   with no automatic stop or wake. On lookup failure show the error and
   allow launch. Two simultaneous previews can still lead to two starts.
4. **Recheck before editing** via the same query using the agent's stored
   task and optional search words. For different fixes in one file, agree
   on functions and integration order by message. Refer unresolved scope
   to the owner.

**Trust boundary.** Resolve the caller on the server. Apply session visibility
including extra repositories before ranking, grouping or counting. For agents
return only live, messageable peers within existing summary limits. A match grants
no contact or control. Recheck every action after handoff or permission changes
(`docs/teams.md:751-766`, `internal/coord/peers.go:115-130`,
`internal/coord/peers.go:154-167`, `internal/coord/peers.go:205-219`).
Treat labels and replies as untrusted data. Keep search inputs out of persistent
logs and storage. Match locally on the server.

## Investment choices and delivery order

| Option | Relative cost and trade-off |
| --- | --- |
| Keep current behavior | No build cost. People must remember to search and agents must spot relevant peers. |
| Require a search in team guidance | Small. Reinforce one lead per goal (`docs/teams.md:919-921`) and assign files. Independent launchers can skip it. |
| **Shared discovery** | Medium. Two workspace lookups per dashboard start. Catches shared links across different files. Misses unlinked paraphrases unless someone searches. |
| Exclusive issue or file claims | High. Atomic acquisition, expiry, recovery, transfer and override across every start and edit path. Could serialize exact claims but strand abandoned work or block legitimate reviews. |

Ship in three independent steps, with the third conditional on measured need.

1. **Dashboard pilot.** Add the bounded lookup and decision beside Launch,
   including the late check. Test two members racing and a hidden match.
2. **CLI and agents.** Expose the lookup to interactive CLI launches and
   agents before delegation or edits. Keep unattended starts nonblocking.
   Test a match beyond the status cap and a review inheriting its issue.
3. **Only if unrelated tasks still collide.** Allow a session to declare
   intended primary paths. Compare declarations with each other and observed
   changes. Label plans separately, expire them on timeout or session end,
   and let authors withdraw them. Keep declarations out of radar permissions.

## Evaluation and stop rules

Compare current behavior, guidance and the pilot on matched scripted tasks,
separately for one owner and teammates. Include simultaneous starts,
paraphrases, read-only research, intentional reviews, disjoint edits in one
file, incompatible edits across files, revoked access and delayed launches.

Have reviewers count same-goal pairs where a second agent repeats substantive
work, including research. Exclude planned splits. Measure rework minutes per
conflicting pair, irrelevant prompts per unrelated launch and time to first
useful action.

**Proposed thresholds.** Advance only if duplicate work falls at least
25% relative to guidance in both groups, irrelevant prompts affect at most
5% of unrelated starts and rework does not rise. Stop immediately on any
visibility violation or blocked intentional launch.
If the only remaining losses come from simultaneous starts on an explicit
issue, test an optional atomic reservation for that issue.

Confidence in benefit is low until measured. No live usage, incident rates,
agent compliance, latency, cross-server behavior or external merge outcomes
were checked.
