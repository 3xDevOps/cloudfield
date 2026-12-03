# Windows-only failures: #1480, #1445, #1481

Checkout: origin/main at 9e719b088 (2026-12-03). There is no Windows machine, no Wine and no pwsh here. Everything about Windows below comes from Actions job logs and from reading the code. I reproduced nothing on Windows.

Occurrence search: all 37 failed `merge_group` runs of workflow CI created on or after 2026-11-30 00:00Z (`gh run list --event merge_group --status failure --created '>=2026-11-30'`). I listed their failed jobs and saved the log of every failed Windows job under /tmp/lead/scratch/win/ (script: /tmp/lead/scratch/win/jobs.sh, list: failedjobs.txt). The failed Windows jobs:

| run | job | job name | failure |
|---|---|---|---|
| 46369264905 | 141684645167 | suite / windows | #1480 (first) |
| 46397332445 | 141778658398 | suite / windows | #1445 (TestCallReusesOneKeyAcrossAttempts) |
| 46403271815 | 141795040778 | windows-install / update | `ASSERT: the ren...` (update smoke, not one of these three) |
| 46958574876 | 143739890044 | windows-install / install (powershell, zip) | bun `IntegrityCheckFailed` for @testing-library/dom (before #1401) |
| 46984463427 | 143834393301 | suite / windows | TestRelayFailureFallsBackToTheEdgeOnce/unreachable (regional_test.go:425; not one of these three) |
| 47034381726 | 144006896521 | windows-install / install | `Unable to download artifact(s)` |
| 47050687900 | 144061657269 | windows-install / install | `go run goversioninfo`: `dial tcp ...:443: bind: An operation on a socket could not be performed because the system lacked sufficient buffer space` |
| 47069140475 | 144123877762 | suite / windows | #1480 (second, filed as #1537) |
| 47128719571 | 144332316783 | windows-install / install (pwsh, Node downloaded, source) | `The AppsFolder desktop did not exit after closing its window.` (install-smoke.ps1:309; not #1481) |

Totals for the window: #1480 2 occurrences, #1445 1 (the 2026-11-28 one is before the window; I read its log, job 141080649002, which has not expired), #1481 0. The #1481 log (job 140629382156, 2026-11-27) has not expired either, and I read it.

---

## #1480 TestShellLinkLaunchesNativeConsumer

### Still real today
Yes, as far as anyone can tell. `git log -- internal/localops/shelllink_windows*.go`:
- 10e017a94 (#1502, merged 2026-12-03 09:14Z) adds a `powershell started <time>` stderr line and the marker check. Diagnostics only.
- 8bc6c4f36 (#1384, 2026-11-30) adds the timing logs.
- c2bf897ba (#1388) changes `writeShellLink` callers (retrying the save). The launch path is unchanged.

No change fixes a stalled launch. Both failures came before #1502 (07:01Z 11-30 and 08:47Z 12-03), so no failure yet has #1502's output. Neither does any run in the window.

### Cause (steps with file:line)
The exact stalled step is not known. What the code and the second log show:

1. internal/localops/shelllink_windows_test.go:53-57 builds the fixture (297 ms in job 144123877762). :61-64 writes the link with `writeShellLink` (87 ms). The product code finished fast.
2. :73-76 runs `powershell.exe -NoLogo -NoProfile -NonInteractive -File launch-shortcut.ps1 <lnk>` under a 30 s context. The script (:71) is `Start-Process -FilePath <lnk> -Wait -PassThru`.
3. Start-Process on a `.lnk` goes through ShellExecuteEx, which resolves the link and creates the target process with the link's working directory.
4. The fixture's first and only statement is `os.WriteFile("shell-link-marker.txt", ...)` relative to its working directory (source at :30-38).
5. After 30.04 s the context killed powershell. At :84-89 the test found that `shortcut target & José\shell-link-marker.txt` did not exist (log line: `fixture marker: GetFileAttributesEx ... The system cannot find the file specified.`).

What step 5 rules out: the stall is not in the `-Wait` part of Start-Process.
- If the fixture had run, it would have written the marker as its first act and exited.
- If ShellExecute had ignored the link's working directory, the fixture would have written the marker into `launcher cwd`, exited, and `-Wait` would have returned. The test would then have failed at :94-96 ("read marker"), not with a timeout.

So the 30 s went into one of these steps:
- (a) Windows PowerShell 5.1 start;
- (b) autoload of Microsoft.PowerShell.Management for `Start-Process`;
- (c) ShellExecuteEx resolving and launching the `.lnk`;
- (d) process creation or the loader of the new `fixture & 日本.exe`, before Go's `main` ran.

No log names which one. #1502's line splits (a) from (b)-(d), but nothing yet splits (b), (c) and (d). I found no evidence for "Start-Process -Wait on a .lnk under a service account can legally hang": the missing marker puts the stall before the fixture ran, and `-Wait` only begins after the process exists.

How this differs from what the product does: when a person opens the shortcut, the product (scripts/install.ps1:983-1000, `Open-AetherDesktop`) calls `[Diagnostics.Process]::Start` with `UseShellExecute = $true` on the `.lnk` and does not wait. The same ShellExecuteEx path runs in scripts/install-test.ps1:642-660, which then polls for a `launched.txt` marker for 30 s. That check runs in every `windows-install` job. None of the windows-install failures in the window was that step.

Background load at both failures: `go test ./cmd/aether <all client deps>` runs packages in parallel. In job 144123877762, internal/store took 93 s and internal/coordtransport 106 s in the same window as localops (73 s). That is context, not a cause.

### Evidence
- Ran: `gh run view --job 144123877762 --log`, lines 298-303:
  `built shortcut fixture in 297.4718ms`; `wrote shortcut in 87.1565ms`; `launch shortcut through Start-Process after 30.0439961s: exit status 1 (context deadline exceeded); fixture marker: GetFileAttributesEx ...shell-link-marker.txt: The system cannot find the file specified.`
  Combined output was empty. The script before #1502 wrote nothing before Start-Process returned.
- Ran: `gh run view --job 141684645167 --log`: `--- FAIL: TestShellLinkLaunchesNativeConsumer (30.65s) shelllink_windows_test.go:77: launch shortcut through Start-Process: exit status 1`.
- Runner image at the second failure: windows-2025-vs2026, 20261129.326.1.
- Searched 37 failed merge_group runs since 2026-11-30: 2 occurrences, none after #1502.
- Read only: the test, shelllink_windows.go, install.ps1 `Open-AetherDesktop`, install-test.ps1:615-663.
- Reproduction: none. The test has a `windows` build tag and this host cannot run it.

### Test fault or product fault
Most likely a test fault, but this is not proven. The product writes the link correctly every time: the link is written in under 0.1 s, and when the fixture runs, it runs in the link's directory. The product never runs `Start-Process -Wait` or PowerShell 5.1 to open the link.

If the stall turns out to be in (c), ShellExecuteEx itself, the product's `Open-AetherDesktop` shares that path. It would hang the installer's final "open the app" step for a person, and that would be a product `fix`. No data yet tells (c) from (a), (b) or (d).

### Proposed fix
Two parts in internal/localops/shelllink_windows_test.go. Part 1 names the stalled step; part 2 removes a waiting mechanism the product does not use.

1. Split the launch script into steps that each print a timestamp to stderr. `[Console]::Error` autoflushes, so `CombinedOutput` keeps the lines after the kill, with `WaitDelay` 2 s.
   - The test already prints `powershell started` (#1502).
   - Then run `Import-Module Microsoft.PowerShell.Management` and print `module loaded`. This splits (b).
   - Then do what the product does instead of `Start-Process -Wait`: `$psi = New-Object Diagnostics.ProcessStartInfo $args[0]; $psi.UseShellExecute = $true; $p = [Diagnostics.Process]::Start($psi)`, then print `ShellExecute returned pid $($p.Id)`. This splits (c) from (d).
   - Go then waits on the event the test is about: the marker file appearing in `workingDir`. Poll it within the same 30 s limit, rather than waiting on powershell's exit.
2. On timeout, before the context kill (or right after, while the fixture may still exist), have the test run `tasklist /v /fo csv` or `Get-CimInstance Win32_Process` filtered to `fixture*` and to children of the powershell pid, and log the output. A fixture process that exists without a marker means (d). No fixture process after `ShellExecute returned` would be surprising and would itself name the fault.

Do not raise the 30 s limit. Nothing shows the launch needs more time: a healthy run takes well under a second, so a 30 s stall is a hang.

### How to prove it
- On a Windows machine, quiet: `go test ./internal/localops -run TestShellLinkLaunchesNativeConsumer -count=200 -race`. With the CPU limited (Windows has no `taskset`): `start /affinity 3 go test ...` (2 CPUs) while another package's tests run in parallel, `-count=200`.
- Scratch change that makes the old code fail every time, which proves the new diagnostics name each step:
  - in the fixture source (:30-38), add `time.Sleep(40*time.Second)` before `os.WriteFile`. Old code: timeout with no output. New code: `ShellExecute returned pid N`, then the process list shows the fixture. That is (d).
  - or, in the script, add `Start-Sleep 40` before `Import-Module`. The new output stops after `powershell started`. That is (b).
- Both scratch changes are untested here: this host cannot run Windows tests.

### Not known
- Which of (a)-(d) stalled. Neither failure carries output that can tell them apart.
- Whether the GitHub-hosted runner process runs in session 0 or in an interactive desktop session. It affects whether ShellExecute can show UI and block. I have not seen it in a log.
- Whether Defender realtime scanning was active in the `suite / windows` job. The issue says it was off there; I did not verify this from the log.

---

## #1445 coordtransport retry tests, `read unix ...: i/o timeout`

### Still real today
Unknown. No fix has merged. `git log -- internal/coordtransport/`:
- 648baddb0 (#1387, 2026-11-30 13:28Z) prints the test server's timeline on failure. Diagnostics only.
- 6919d98d5 (#1358) adds a wait in another test.

Both failures predate #1387:
- 2026-11-28 18:53Z, job 141080649002, `TestCallRetriesSentRequestOnlyWhenRepeatable/inbox_read`, 3.00 s.
- 2026-11-30 10:21Z, job 141778658398, `TestCallReusesOneKeyAcrossAttempts`, 30.00 s.

No occurrence appears in the 37 failed merge_group runs since 2026-11-30, so no timeline has been printed yet.

### Cause (steps with file:line)
What the code shows, using `cutAfterRead`/`TestCallReusesOneKeyAcrossAttempts`:

1. Client: internal/coordtransport/client.go:242 dials the unix socket. :252 sets the deadline to the attempt's timeout (`callTimeout`):
   - `coord.inbox` with `WaitSeconds: 0` is `callMargin` = 3 s (client.go:56-57);
   - keyed `coord.send` is `callDefaultTimeout` = 30 s (client.go:28).
   These match the failing durations of 3.00 s and 30.00 s.
2. Client: client.go:258 writes the line. :267 blocks in `protocol.ReadLine` on the conn.
3. Server: retry_test.go:56 accepts. :64 reads the line. :67 calls `handle`. On the first connection, `handle` increments `n` to 1 and returns without writing (retry_test.go:115-116, 161-163). :69 calls `conn.Close()`.
4. Expected: the client's read at client.go:267 sees EOF (or a reset). `transportFailure{timedOut:false}` is `retryable` (retry.go:45-48), the request is `safe` (keyed or inbox, retry.go:54-62), the client retries, and connection 2 gets `okLine`.
5. Observed: the read ended only by its deadline. client.go:269 marks `timedOut: true`, so `retryable` is false, and client.go:178-179 returns `unavailableSent` ("not reachable after retrying: read unix ...: i/o timeout"). The 11-28 log says `attempts=1`, so step 3's `handle` ran exactly once. The server had read the full request line.

So between step 3 (server handled and is about to close) and the client's deadline, the client never learned the connection closed. Only two interleavings are possible:
- (A) the server goroutine did not reach `conn.Close()` (retry_test.go:69) before the client's deadline. Between :67 and :69 there is only `note()`, a mutex and an append, so this needs the goroutine starved for 3 s or 30 s;
- (B) the server closed its accepted AF_UNIX socket, and Windows/Go did not complete the client's pending overlapped read with EOF or reset.

The 30 s case makes (A) very unlikely. A 30 s starvation of one goroutine in a process whose other goroutines kept running is implausible. I cannot prove (B) without Windows. A web search found no matching Go issue: the nearest are golang/go#28477, #60315 and #41002, and none is this symptom. #1387's timeline answers (A) against (B) directly: the timestamp of `conn 1 close err=<nil>` against the client's failure at about 3 s or 30 s.

Product impact on Windows: none found. `coordtransport.Call` is never used by the Windows CLI.
- `GOOS=windows go list -deps ./cmd/aether` includes coordtransport only through internal/agentstatus, which uses the constant `coordtransport.BinaryPath` (agentstatus.go:102).
- `grep coordtransport.Call` in cmd/aether, internal/cli, internal/agentstatus and internal/coordhooks finds nothing.
- `Call` runs inside Linux run containers and the Linux server.

So even if (B) is a real Windows AF_UNIX quirk, it reaches no Windows user.

### Evidence
- Ran: `gh run view --job 141080649002 --log`: `--- FAIL: TestCallRetriesSentRequestOnlyWhenRepeatable/inbox_read (3.00s) retry_test.go:122: err=coord.inbox: coordination is not reachable after retrying: read unix @->C:\...\act-2098271025\coord.sock: i/o timeout; the request was sent and may already have applied [aether error -32004] attempts=1`. The package took 106.206 s.
- Ran: `gh run view --job 141778658398 --log`: `--- FAIL: TestCallReusesOneKeyAcrossAttempts (30.00s) retry_test.go:148: coord.send: ... read unix ...: i/o timeout ...`. The package took 136.284 s. There is no timeline (#1387 not yet merged).
- Ran on Linux: `GOFLAGS=-p=2 go test -count=1 -v ./internal/coordtransport/`. All pass, in 73.5 s; the retry tests take 0.10-0.32 s. Most of the package time is the parallel 30 s long-poll tests in client_test.go, which run after the sequential retry tests.
- Read: client.go, retry.go, retry_test.go, paths.go.
- No reproduction: the failure is Windows-only and needs a Windows AF_UNIX stack.

### Test fault or product fault
A test fault on Windows, or a Windows platform quirk the test depends on. The product's retry logic matches its documented contract. A read cut by the deadline is deliberately not retried (retry.go:43-44), and the Windows client never makes these calls.

On Linux the same sequence (server closes after reading) gives EOF, and the tests pass. If (A) holds, the cause is runner starvation and the test cannot be made robust by time. If (B) holds, the test relies on peer-close delivery that Windows AF_UNIX does not always give.

### Proposed fix
Get the deciding data first. A blind change is not justified, because the two interleavings need different fixes.
- If #1387's timeline next shows `conn 1 close` early and the client still timed out (B): make the test server's "server dies mid-call" cut unambiguous on every platform. Close the listener and the accepted connection so the client gets a reset, not an orderly shutdown. Or make the test server keep reading after `handle`, and close only after the client's next action. Which Windows AF_UNIX close semantics actually deliver is not known; whoever writes the fix must check that on Windows first. Raising the client deadlines in the test is not acceptable: the 30 s case already proves time is not the issue.
- If it shows `conn 1 close` late or missing (A): find what blocked the server goroutine. That needs goroutine dumps on failure, for example `t.Cleanup` writing `runtime/pprof.Lookup("goroutine").WriteTo(..., 2)` when `t.Failed()`.

### How to prove it
- On Windows: `go test ./internal/coordtransport -run 'TestCallRetriesSentRequestOnlyWhenRepeatable|TestCallReusesOneKeyAcrossAttempts' -count=200 -race`. Then repeat with `start /affinity 1` and a parallel CPU load, for example `go test ./internal/store` alongside.
- Scratch to show the client behaviour the failure needs: in retry_test.go:69, replace `conn.Close()` with `time.Sleep(35*time.Second); conn.Close()`. Both tests then fail every time with exactly the issue's message, on Linux too. That reproduces (A)'s outcome; I did not run it, because it costs 35 s or more per run. If the timeline shows close early, the scratch change for (B) cannot be made on Linux.

### Not known
- Whether (A) or (B) occurred. No failure since #1387 merged.
- Whether Windows AF_UNIX can drop peer-close notification to a pending overlapped recv. I found no source that says so.

---

## #1481 Windows install smoke: desktop did not render onboarding

### Still real today
Unknown. There is one occurrence (job 140629382156, 2026-11-27 16:49Z) and none in the 37 failed merge_group runs since 2026-11-30. The windows-install failures in the window were all other causes (table above). The only later change to scripts/install-smoke.ps1 is 008547a79 (#1401), which only moved where the Playwright path comes from (`-Playwright` param). The CDP steps are unchanged.

### Cause (steps with file:line)
Only part of it is knowable:

1. scripts/install-smoke.ps1:319-322 picks a free loopback port with `TcpListener(…, 0)`, then stops the listener.
2. :325 runs `Start-Process` on the shortcut with `--remote-debugging-port=$debugPort --user-data-dir=...`.
3. :331-343 polls `/json/version` and takes `webSocketDebuggerUrl`. That succeeded.
4. verify-desktop.cjs (:345-362) line 3, `chromium.connectOverCDP(endpoint)`. The log shows `<ws connecting>` then `<ws connected> ws://127.0.0.1:52001/devtools/browser/8531ef5e-...`, then `Timeout 30000ms exceeded` at 16:49:04.83.
5. :364 throws `The installed desktop did not render onboarding.`

So the browser endpoint answered HTTP and accepted the WebSocket, but Playwright's connect handshake after the socket opened did not finish in 30 s. The log does not say which CDP reply or target attach it waited on. The port is picked and released (steps 1-2), which in principle lets another process take it. But the endpoint returned a `/devtools/browser/<uuid>` URL, and nothing else on the runner serves that path, so a port collision is not the cause.

### Evidence
- Ran: `gh run view --job 140629382156 --log`, lines 866-893 (quoted above).
  - Before them: `The exact AppsFolder item opened the installed desktop and closed with its CLI sidecar.` at 16:48:32.9. The first launch worked.
  - In the same job, Defender realtime protection was on: the script asserts that at :370.
- Searched the failed merge_group runs since 2026-11-30: 0 recurrences.
- No reproduction: it needs Windows, Electron and Defender.

### Test fault or product fault
Cannot be decided from one log without target information.

### Proposed fix
The issue's own next step is right. In verify-desktop.cjs, wrap `connectOverCDP` so that on timeout it fetches `http://127.0.0.1:<port>/json/list` (and `/json/version`) and prints them before exiting non-zero. The port comes from the endpoint URL. Pass `connectOverCDP` an explicit `timeout`, so the fetch runs before the PowerShell step gives up. The output names the target (page, service worker or other) whose attach hung, and whether the page had a URL.

### How to prove it
On Windows, run the `windows-install / install (powershell, Node on PATH, desktop zip)` job's script 30 times. Scratch change that makes it fail every time: launch the desktop with `--remote-debugging-port` while an extra target is stalled. For example, add `--inspect-brk` or run `setTimeout(()=>{}, 1e9)` busy work in the renderer via a test preload. Then check that the new output lists the stuck target. Not designed in detail; untested.

### Not known
Which target or CDP command stalled, and whether Defender realtime scanning of the freshly unpacked, unsigned Electron files slowed renderer start (both launches were on the same files, and the first succeeded).

---

## Found on the way (not in these issues)
- 2026-12-03 14:44Z, job 144332316783: `The AppsFolder desktop did not exit after closing its window.` (scripts/install-smoke.ps1:309). This is a different Windows install flake; I did not search for an issue.
- 2026-12-03 06:32Z, job 144061657269: `bind: An operation on a socket could not be performed because the system lacked sufficient buffer space or because a queue was full` while dialing proxy.golang.org. This is socket or ephemeral-port exhaustion on the runner (WSAENOBUFS) at the start of the job.
- 2026-12-02 22:25Z, job 143834393301: `TestRelayFailureFallsBackToTheEdgeOnce/unreachable` (regional_test.go:425) got `connectex: ... actively refused` where it wanted the relay's failure.
