# Round 1: omp reviewer (openai-codex/gpt-6.2-astra) findings

Received as coordination messages; the reviewer's report was refused for size.

## 2026-12-04T07:59:23Z

Review complete, PR #1805 (711-line plan). The required success report with full findings was refused by mandatory Git evidence capture: “retained Git input exceeds 67108864 bytes”. No files changed. Delivering the results here because that report cannot finalize.

BLOCKERS (line numbers in plan):
1. R2 328–345: two ACP sockets in one container are not isolated origins. Chat socket is in a member-wide mount, mode 0666 (internal/scheduler/assistant_container.go:149–176; internal/assistant/assistant.go:633–652). A wake process can reach chat authority during its turn, before cleanup. Give wakes a separate execution/mount boundary with no human endpoint or credentials; prove both origins cannot cross when concurrent.
2. Grants/R3 290–325,518–525: a grant in workspace A doesn't bind launch extras in B or chosen permission tier. The person may have roles in both; the delegate need not. ExtraWorkspaceIDs and Permission are passed at internal/ops/write.go:395–407, PR calls can target an extra repo; root tier skips sudo review (docs/security.md, Permission tiers). Bind resolved inputs to the grant, including tier/accounts and every mounted/targeted workspace, for launches and descendants.
3. R3 518–531: a capacity-queued Assistant launch can start after revoke. internal/ops/write.go:408–409 opts into waiting. internal/sshd/launch_wait.go:124–129,395–416,502–539 replays as Local(member) with no Assistant grant. Record lineage on the intent/reservation before a run exists, recheck grant/hold/budget under actual admission, or forbid deferred starts.
4. R1 171–205: needs-input has no default but deadlines tell the lead its default stands. Reply mail does not wake protected/non-mail-wakeable Standard sessions; today's direct reply arrives as their next prompt (docs/coordination.md:748–757,1614–1621). Keep blocking questions open/escalate and preserve explicit prompt/resume delivery. Test with Assistant off.
5. R3 499–513: closing as merged can falsely produce “Merged at <sha>”. internal/ops/progress.go:173–199 distinguishes this precise conflict; a merged close check even skips unmerged_work (internal/protocol/close_check.go:19–22); stored PR record has no commit (internal/store/insights.go:33–46). Require repository/PR/subject merge evidence for Delivered and label a close as an assertion.
6. R2 359–363 into R3/4: SQL cannot transact atomically with GitHub dispatch. internal/sshd/runrepo.go:335–350 says GitHub can act before recording fails. Crash may replay an actual action or mark an unperformed one handled. Keep atomic question/mail writes; use stable per-action intents, reconciled outcomes and an explicit uncertain state for external effects.


## 2026-12-04T08:00:17Z

SHOULD FIX:
7. R1 209–245: `question` already means harness input, and attentionItem returns only the first matching row (internal/sshd/attention.go:377–387,537–544). A run with a permission and two async questions hides one kind. The CLI question branch calls run.input.respond, not question.answer (cmd/cloudfield/answer.go:235–253,282). Give async questions a distinct discriminator/enumerable IDs; test concurrent kinds in dashboard, connector and `cloudfield answer`.
8. R1 165–167,212–215,577–582: stored recipient becomes stale when controller releases/disconnects or run changes hands. Today's controller is read live; disconnected lease expires in 15 s (internal/sshd/attention.go:193–197; internal/control/lease.go:14–16). Re-route open questions and check current authority at answer time.
9. R1 56,149–155,202–206: a question written only in a success summary remains invisible because the new questions field is optional. And a Background success with a *structured* question ends before its reply; terminal sessions read no mail (internal/coord/mailbox.go:1291–1307). Scope promise to structured questions and guide producers; give ended askers an explicit terminal disposition or parent/follow-up destination.
10. R1/R2 178–181,193–196,224–226: direct connector answer is neither human/device nor Assistant grant. Treating write scope as human also bypasses in_person. Persist/authenticate connector principal separately in mail/record, deny on device-only questions; test direct connector with Assistant off.
11. R2 274–279,452–459: allowed 5-min `soon` deadline expires before 10-min wake batch. Worse, blanket push hold in Answer workspace is at least 12 minutes for a blocking need; native sudo is high-priority, never grant-covered, times out in 10 (internal/push/need.go:59–69; internal/scheduler/sudo.go:24,135). Bound batches by earliest deadline; defer only currently covered specific needs; promptly notify for human-only, paused/off cases.


## 2026-12-04T08:00:17Z

12. R2/R4 259–283,491–494,551–555: a failed check reruns green at the same head with nothing else happening. Checks never wake alone, and UNIQUE key check:<repo>#<n>@<sha> already consumed. No path drives the armed merge. internal/watch/pr_source.go:249–264 distinguishes same-head check changes. Reevaluate durable conditional actions on relevant transitions, separate observation identity from one-shot action, and route objective failures to replacement rather than ordinary finish digest. Test those sole events.
13. R2 57,84,589–594: audit.list is explicitly denied to connectors with all scopes (internal/sshd/connector_scope_test.go:89–90); Handled/Overrule via cloudfield_ask_assistant fails when Assistant is off. Add scoped direct reads/overrule via existing tools; do not broadly expose audit.list. Test without a model turn.
14. R2 441–448,646: Android periodic background work has a 15-min minimum and Doze delays it; outage just after poll misses promised 2-min alert (developer.android.com/reference/androidx/work/PeriodicWorkRequest). Give separate foreground/background guarantees or use an independent monitor.
15. R2 398–400,660: internal/acphost/wakeups.go:12–19,28–48 observes *completed* native calls; those timers live in the agent process, which the plan keeps alive. Socket refusal cannot stop them. Disable in managed adapter policy or end the whole disposable adapter, and prove that boundary rather than a mock server RPC.
16. R3 7–10,489–494,540–547: PR 3.4 requires the knowledge resolver/failed-run handoff but lists only 3.1–3.3. The cited sister plan is absent from this checkout; 3.6 requires knowledge-layer R2. Pin/link/order that dependency, and define a replacement brief from durable branch/evidence/criteria when an abrupt failure left no handoff.

CHECKED TRUE: peer coord.ask is durable/nonblocking; dashboard and connector prompt handlers start turns, watch Transcribe records a notice without prompting; card TTLs 10 min/24 h, four auto-approved methods; memberOnly rejects Assistant/connector calls, registerGuarded rereads roles, handoff requires no acceptance; bus AfterSeq replay/drop detection, up-to-24h capacity requeue for children, Session.SetModel, expected_head and queue acceptance distinct from actual merge (internal/ops/pr.go:119–133).

