# Refutation check: /tmp/lead/causes/windows.md (#1480, #1445, #1481)

## Verdict

Not enough evidence, for all three. The report agrees: it names no proven cause for any of them and proposes diagnostics, not fixes. Its reasoning holds up against the code and the logs. It has no wrong step that would change the conclusion. The holes are below. One proposed diagnostic for #1480 would add a new failure mode, and one proposed fix option for #1445 cannot work.

## What I checked and how

- Read whole, at origin/main a3f4e8f70: internal/localops/shelllink_windows_test.go, internal/localops/shelllink_windows.go (writeShellLink), internal/coordtransport/retry_test.go, client.go, retry.go, and scripts/install-smoke.ps1:300-372. None of these files changed between the report's base 9e719b088 and a3f4e8f70 (`git diff --stat`).
- Read the saved job logs in /tmp/lead/scratch/win/. Every failure line the report quotes is there word for word:
  - job-144123877762.log:298-301 (fixture 297 ms, link 87 ms, 30.04 s, marker missing);
  - job-141080649002.log:308 (inbox_read, attempts=1);
  - job-141778658398.log:348;
  - job-140629382156.log:866-893.
- Ran `GOOS=windows go list -deps ./cmd/aether`. It includes coordtransport but not coordcli or mcpbridge. Every non-test `coordtransport.Call` site is in cmd/aether-server, internal/coordcli or internal/mcpbridge (`git grep`). The report's claim that this reaches no Windows user holds.
- Ran the report's scratch experiment for #1445 in a private worktree, scaled down: `time.Sleep(4s)` before `conn.Close()` at retry_test.go:69, then `-run TestCallRetriesSentRequestOnlyWhenRepeatable/inbox_read`, 9 runs on Linux.
  - Every run failed at 3.01 s with `attempts=1` and "the request was sent and may already have applied".
  - The cause text was `i/o timeout` in 1 run and `use of closed network connection` in the others. The timeline printed accept and read request, and no close.

## Holes

1. **#1445: the scratch does not give "exactly the issue's message" every time.** client.go:250 (`context.AfterFunc` closes the conn) and client.go:252 (`SetDeadline`) fire at the same instant and race. On Linux, starving the server (interleaving A) usually ends with "use of closed network connection" and only sometimes with "i/o timeout".
   - Both set `timedOut` at client.go:269, so the path and the outcome match.
   - Neither Windows failure carries the "closed" variant. That is weak evidence for nothing, because two samples cannot tell the variants apart.
   - The report says it did not run this experiment. Its sentence "exactly the issue's message, on Linux too" is not exact.
2. **#1445: one of the two proposed fixes for interleaving B cannot work.** "Keep reading after handle, and close only after the client's next action" does not fit the client: after its write at client.go:258, the client only blocks in ReadLine at :267, so it has no next action and the test would wait for the client's deadline. The other option, a reset instead of an orderly close, has no API on `*net.UnixConn` (it has no `SetLinger`). As the report says, it needs a Windows check first.
3. **#1445: the 3 s and 30 s failures are treated as one cause.** The 30 s case makes starvation (A) implausible there. For the 3 s inbox_read case (job 141080649002, package 106 s under parallel load), A is not implausible. The two may differ, so a timeline from one recurrence does not settle the other.
4. **#1480: the proposed part 1 adds a new way to fail.** Under the proposal, Go polls for the marker and no longer waits for the fixture to exit. The fixture can then still be running, with `fixture & 日本.exe` open, when `t.TempDir` cleanup runs. On Windows, testing.removeAll (GOROOT src/testing/testing.go:1649-1667) retries for only 2 s, and then the test fails with a cleanup error.
   - The fix must still wait for the fixture to exit, by its pid from `[Diagnostics.Process]::Start` (`$p.WaitForExit()` after printing the pid) or from Go, within the same 30 s limit.
   - It must still compare the marker's full contents (shelllink_windows_test.go:96-102), not only check that the file exists. A poll can see a partly written file.
5. **#1480: the report's line numbers are off by 2-3 lines.** It cites :73-76 for the launch, :84-89 for the marker check and :94-96 for the read. The real lines are :76-81, :87-92 and :96-98. The content it describes is right.
6. **#1480: the inference that "-Wait is ruled out" holds against the code.**
   - The fixture's first statement writes the marker (:35).
   - If the working directory had been ignored, the marker would have been written in `launcher cwd` and `-Wait` would have returned.
   - The kill at 30 s ends only powershell, and the marker is checked after it (:88).
   - I found no second reading that gives "no marker and no return". One more sub-case belongs in (c): a modal shell prompt (open-with or security warning) that nobody can see in the runner's session. The proposed `ShellExecute returned pid` line covers that sub-case too.
7. **#1481: the report's account holds.** The log shows `<ws connected>` and then a 30000 ms timeout (log :866-875). install-smoke.ps1:321-325 picks the port and releases it. A collision there could not produce a `/devtools/browser/<uuid>` endpoint. The `/json/list` diagnostic is the issue's own next step.
   - Not in the report: node printed its error at 16:49:04.83, but PowerShell threw at 16:49:28.94 (:888). Node took about 24 s to exit after the failure, probably holding the CDP socket open. A diagnostic should exit explicitly after printing.

## What the fix must do differently

- **#1480:** keep the diagnostic split, but wait for the fixture process to exit (by pid, within the 30 s) before the test returns, and keep the full-contents marker check. Do not raise the limit, and do not retry.
- **#1445:** drop the "close after the client's next action" option. Before choosing between A and B, get a timeline from a recurrence (#1387 already prints it), and treat the 3 s and 30 s failures as possibly separate. No skip, and no longer deadline.
- **#1481:** as the report proposes, plus an explicit `process.exit` after the diagnostic output.
