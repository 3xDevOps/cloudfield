# Round 4 review: round-3 fixes of docs/plans/2026-12-04-assistant-liaison.md (1ab678f59 vs a92ee0556)

Citations checked and correct: internal/devexec/supervisor_linux.go:170 (`Setpgid: true`) and :219 (`unix.Kill(-child.Process.Pid, sig)`, a group kill); internal/github/snapshot.go:651-656 (`Key` doc: changes with every counted check run or status ID; `Key string` at 656); internal/watch/pr_source.go:249-264 (`moved` on `Checks().Key`); internal/assistant/assistant.go:560-565 (acphost.Start config with the `mcp --assistant` bridge). Fix 5 (blank table line) is done: lines 365-373 are one table. Schema now lists `workspace_id` and `owner_member_id` (lines 167-168). The Overrule connector text (line 742) now agrees with lines 201-203.

## 1. should-fix - plan lines 193-194 vs 207-209: ended subsessions' questions now fill the lead's cap for good
Fix text (207-209): a non-needs-input question "stays open until it is answered or withdrawn, also after its run ends". Line 193-194: "At most 3 open questions per run ... A subsession's questions count against its lead."
Scenario: a lead starts 8 subsessions overnight; three of them report `success` with one structured question each (no default, allowed by line 175) and end. Nobody can withdraw them (the askers ended) and the person is asleep, so all three stay `open` with no deadline (line 204). The lead's next `ask --owner`, and every question from its five live subsessions, is now over the cap of 3 until the person answers the three ended ones. Before the fix these closed at run end, so this is a regression the fix causes, and lead fleets are the plan's main use.
Fix: count only questions of live runs against the per-run and lead cap (an ended run's open question no longer occupies a slot).

## 2. should-fix - plan lines 207-209 and 262-265: a question from an ended or archived run has no way out of Needs you but answering
The fix keeps such questions `open` indefinitely, and Needs you reads them from the open-question index by owner (262-265), independent of the run list. Today Needs you skips archived runs (`run.ArchivedAt != nil`, internal/sshd/attention.go:87) and shows ended runs only while unopened within `endedShownFor` (:97). The plan names no state or action that closes an open question except answer, deadline (none here) and withdraw (only the asker, who has ended).
Scenario: a Background session reports `success` with "Should I also migrate the v1 callers?" and ends. The person reads the summary, decides it does not matter, and archives the run. The `ask` row, its badge count and its phone presence stay in Needs you forever; the only way to clear it is to answer a question they chose not to answer, which then offers **Launch a follow-up with this answer**. This breaks Needs you as "the one list of what waits on a person" (line 258).
Fix: close an ended run's open questions when the run is archived (and let the person dismiss one), with a named state for it (e.g. add `dismissed` to line 183-184). The same gap applies to line 205-206: a needs-input question "stays open until ... the run reports again" also has no state to move to; name it.

## 3. minor - plan lines 409-417: "every other process in the container" includes PID 1, which stops the container
Fix text: at turn end the server stops the adapter tree "and then every other process in the container ... The container stays up". The Assistant container's PID 1 is `/bin/sh -c "trap 'exit 0' TERM; while :; do sleep 3600 & wait $!; done"` (internal/scheduler/assistant_container.go:37, `Command: assistantIdle` at :193).
Scenario: built as written, the turn-end sweep signals PID 1; its TERM trap exits, the container stops after every turn, contradicting "The container stays up", and every turn pays a fresh container plus the vendor sign-in path that PR 2.3 is meant to measure on a live container.
Fix: say "every process in the container other than its PID 1 (`assistantIdle`)", e.g. kill by the container user's processes excluding PID 1, or by the exec's cgroup.

## Notes (not counted)
- Line 416-417 is an unwrapped long line (style).
- The knowledge-layer plan's copy of the schema ("same in both plans", line 161) is not in this repo; it cannot be checked here whether it gained `workspace_id` and `owner_member_id`.
- Overrule of a delegate's answer on an ended run (now possible, because ended runs' questions stay open and a delegate may answer them): line 537 gives the dashboard **Launch a follow-up**; the connector row (line 742) has no ended-run counterpart. Minor, not counted.

REAL FINDINGS: 3
