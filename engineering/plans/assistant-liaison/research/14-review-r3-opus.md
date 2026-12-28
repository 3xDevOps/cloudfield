# Round 3 review: round-2 fixes of docs/plans/2026-12-04-assistant-liaison.md (a92ee0556 vs 2913b2c37)

Citations checked and correct: internal/assistant/assistant.go:560-565 (acphost.Start, bridge `mcp --assistant` with Env), internal/children/dispatch.go:80 (`launch`) and :217 (capacity retry under `capacityWaitLimit` = 24h, :240), internal/sshd/connector_scope.go:143-158 (`connectorAnswerRefusal`: write, control for permission/sudo; run.inject is write at :79), audit.list absent from `connectorMethodScopes` (refused, connector_scope_test.go:90), docs/coordination.md:748-757, internal/watch/pr_source.go:249-264 (moved on `Checks().Key`).

## 1. blocker - plan line 204-205: default-less questions close when the run ends
Fix text: "any other stays open until it is answered or withdrawn, or the run ends."
Scenario: a Background session reports `success` with `questions: [...]` and no default (it cannot continue, so no default is required, line 173). A Background session ends when its turn ends (docs/coordination.md:755-757). The question therefore closes at once. Lines 231-235 promise this exact case ("a Background `success`") is answered into **Launch a follow-up with this answer**, and the R1 acceptance test "A question in the `questions` field of a `success` report appears in Needs you" fails for it: the question never reaches Needs you. Also, no state in line 181-182 says "closed because the run ended" (`withdrawn` is the asker's act), so the store cannot even record it.
Fix: a default-less question from a run that ends stays open (answered into the follow-up button or the parent, as lines 231-235 say); only the needs-input-derived kind closes when the run reports again. If ending must close something, name the state.

## 2. should-fix - plan line 734 vs lines 199-201: connector Overrule is "a late answer", but overrule is now its own transition
Round 2 added `overruled` (only from `answered`, only by a person). Surfaces still says the connector Overrule is "`cloudfield_answer` on the question (a late answer)". `answered_late` is only from `defaulted` (lines 196-198), and an answer changes state only from `open` (line 192). Scenario: a person in ChatGPT overrules the Assistant's 02:05 answer via `cloudfield_answer` on q-...; the question is `answered`, so the answer path refuses it (not `open`, not `defaulted`) and the overrule never reaches the lead. Also unstated whether a connector call counts as "a person" for `overruled`.
Fix: say `cloudfield_answer` on an `answered` question by a delegate performs the overrule (`answered` -> `overruled`, needs `write`/`control` as for answering), and drop "(a late answer)".

## 3. should-fix - plan lines 404-410: "process tree" kill does not end daemonized processes, and the token now sits in a readable environment
Round 1 said the server kills every process in the container except the adapter. Round 2 narrows it to "the adapter's whole process tree" and puts the turn's token in the bridge's environment. Today's stop is a process-group kill (`stopExec` -> devexec supervisor `unix.Kill(-child.Process.Pid, ...)`, internal/devexec/supervisor_linux.go:117/219; `Setpgid` at :170). Scenario (attack A1): during a turn the agent runs `setsid sh -c '...' &`; it leaves the group and is reparented, so it is not in the adapter's tree at turn end and survives (the container stays up). Next turn it reads the new bridge's `/proc/<pid>/environ` (same user) and calls the tool socket with the live token, acting under that turn's origin, which is exactly what per-call origin was meant to stop. The acceptance test at line 822 (call after its turn ended parks) does not catch it.
Fix: at turn end, kill every process in the Assistant's container (or the exec's cgroup) other than the server's own helpers, as round 1 said, and test with a `setsid` survivor that tries the next turn's token.

## 4. should-fix - plan line 691 vs line 315: event identity for checks
Round 2 says "an event's identity includes the check run id and attempt", but the plan's need key for checks is `check:<repo>#<n>@<sha>:<check>:<conclusion>` with UNIQUE(member_id, need_key) (lines 309-316): no run id, no attempt. Scenario: check X fails at sha S (event created), is rerun and fails again at S: same need_key, so the second failure is dropped as a duplicate. The source's `Checks().Key` (internal/github/snapshot.go:651-656, :834) hashes check run IDs and conclusions; it has no "attempt". merge.when itself is safe (re-evaluated on observations), but the sentence is false against the plan's own key.
Fix: either add the check run id to the `check:` need key, or reword line 690-693 to "re-evaluated on every PR observation (`moved` on `Checks().Key`, which changes with each check run id)" and drop "event's identity ... attempt".

## 5. should-fix - plan lines 367-370: capability table still split
The fix moved the `conditional` and `restricted` rows up but left a blank line at 367, which ends the table. Rows 368-370 have no header and delimiter row, so GitHub renders them as a pipe-filled paragraph; the restricted list, the key security boundary, is unreadable to the reader approving the plan.
Fix: delete line 367.

## Notes (not counted)
- Line 209 adds `owner_member_id` and line 259 indexes on it, but the "shared schema text, same in both plans" (lines 158-185) lists neither `owner_member_id` nor `workspace_id`. Add both to the schema block (and to the knowledge-layer plan's copy, not in this repo).
- Line 261: stray ",:" punctuation; and reading controlled runs' questions by `run_id` (as `attentionRun` reads `ListOpenRoomRequests` per run, internal/sshd/attention.go:198-204) is a per-run lookup, which sits oddly beside "no per-row lookup" in the same sentence.

REAL FINDINGS: 5
