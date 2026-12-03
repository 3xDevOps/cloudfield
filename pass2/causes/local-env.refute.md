# Refutation check: local-env.md (#1566, #1508, #1485, #1525)

Verdict: cause holds for all four. The fixes are right as proposed, with the small gaps below. None of them hides a product fault.

Checked in my own worktree /tmp/wt/refute-local-env at origin/main 7042a1ae1 (the report used 9e719b088; none of the cited files changed in between, and every cited line matched). Everything ran as uid 1000 with GOFLAGS=-p=2 in this session's environment: AETHER_ENHANCED=1, AETHER_HARNESS set, every CLOUDFIELD_ session name set to "".

## #1566 coordcli tests in a session: holds

Read: hooks_test.go:34-39 (`outsideEnhancedRun` clears AETHER_ENHANCED only), hooks.go:77 and :86, hook_install.go:100,103, envname.go:22-28 (a non-empty CLOUDFIELD_ name wins), coordtransport/paths.go:67 (SessionEnv), scheduler/environment.go:463-471.

Ran:
- Old code with `CLOUDFIELD_ENHANCED=1 CLOUDFIELD_HARNESS=x CLOUDFIELD_MANAGED_HOOKS=1`: 27 top-level `--- FAIL` lines. The report says 31; it may have counted subtests too. Either way the old code fails.
- The report's TestMain diff (/tmp/lead/scratch/local-env/1566-testmain.diff), run with all six CLOUDFIELD_ session names (ENHANCED, HARNESS, MANAGED_HOOKS, ROLE_CARD, BACKGROUND, IDLE_WAKE) set to "1" or "x": `ok ... 37.480s`.
- The diff weakens no assertion. The tests that set AETHER_ENHANCED or AETHER_HARNESS themselves (cli_test.go:170-172, :512, :534, :552; hooks_test.go:158, :182) still take effect, because nothing can override them once the CLOUDFIELD_ names are unset.

Product reading: the hook reading CLOUDFIELD_ first and staying silent in Enhanced sessions is the intended contract (hooks.go:77). Test fault, as the report says.

Holes:
1. Same fault class outside coordcli (outside #1566's scope, so not a defect of this fix). `go test ./internal/coordhooks/` with `CLOUDFIELD_ENHANCED=1 CLOUDFIELD_BACKGROUND=1` fails `TestProtectedRunWaitsInItsTurn` (guide_test.go:154). guide.go:177-178 reads BackgroundEnv and EnhancedEnv through envname. It passes in this session's real env and with AETHER_ENHANCED unset. Worth a "Found on the way" issue, or the same TestMain there if the lead widens the scope.
2. Socket part: I checked the claim by reading only and did not rerun the long-TMPDIR table. newCLISocket (cli_test.go:31-41) is the only test that binds a unix socket. hooks_test.go:223 writes a regular file named coord3.sock and expects any error, so a long path cannot turn it into a false pass or fail. The plan to capture the original temp root in TestMain before tests reset TMPDIR (cli_test.go:238, :356; hook_claude_wake_test.go:122; hooks_test.go:473) is sound.
3. Not known, as the report also says: how the #1558 reviewer got CLOUDFIELD_ENHANCED=1. The fix covers both spellings, so this does not change the fix.

## #1508 update test with an installed aether on PATH: holds

Read: links_test.go:23-95 and update.go:111-113, :395-422.

Ran:
- Old code: fails exactly as in the issue, including `testing.go:1617: TempDir RemoveAll cleanup: unlinkat .../001/aether: permission denied`. I chmod'ed the mode-555 leftover and removed it.
- Old code plus the PATH line (`"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH")` appended to cmd.Env, before HOME): `-count=2` gives `ok`.

update.go:412 is the only LookPath in cmd/aether/update.go and internal/selfupdate, so the prepended PATH changes nothing else. With the change, the `os.SameFile` branch of `warnShadowed` now runs in CI too: before, CI had no aether on PATH and returned at LookPath. The test checks more, not less.

The `t.Cleanup(chmod 0o755)` must be registered after `t.TempDir()` (it is, at :72) so that LIFO runs it before RemoveAll. Correct as proposed.

The unproven Windows point is stated in the report. No holes.

## #1485 guest helper AlreadyExists under -count>1: holds

Read: helper_linux_test.go:23-29, :111-120, process_linux.go:160-161 (errExists), :548-578 (retire keeps records), :387 (ID limit 1024 bytes, so the suffix is safe).

Ran:
- Old code, `-count=2 -run '^TestPipeProcess$'`: iteration 2 fails with `helper_linux_test.go:139: guest: spawn TestPipeProcess/pipe: rpc error: code = AlreadyExists desc = process ID was already used`.
- With /tmp/lead/scratch/local-env/1485-spawn.diff, `-count=3` on TestPipeProcess and TestRecordsStayUntilTheirCallersAreDone: `ok 19.786s`.

The suffix leaves every assertion intact. Tests take IDs from `p.ID()` (:207, :617, :678), and the reuse-refusal check at :390 spawns `p.ID()` again, so it still checks AlreadyExists.

Hole: the scratch diff covers only `spawn`. The direct `t.Name()` IDs at helper_linux_test.go:282, 304, 365, 376, 379, 386, 408 and process_home_linux_test.go:116 still collide under -count wherever a record is kept. The report lists them but did not run them. The fix PR must suffix them as well and run the whole package with `-count=2`. Otherwise #1485 ("the package cannot be run with -count") is not closed. The per-test `"boot-"+t.Name()` service names (helper_linux_test.go:85, frames_linux_test.go:59, :96) did not block the three tests in the run above, but I did not check them package-wide.

## #1525 stale root port claims: holds (read only, as in the report)

Read: web/e2e/harness/process.ts:10-24, :38-69, :89-96; cfv.ts:491-500; docs/testing.md:1201-1209.

The steps match the code. chmod fails silently (:43-45). The `wx` write gets EEXIST. The owner pid is dead. `unlinkSync` gets EPERM in a sticky root-owned directory, so `claim` returns false and `reservePort` moves on.

The fix (each worker unlinks the claims that hold its own pid on 'exit', plus a doc line with `sudo rm -r /tmp/aether-e2e-ports`) is right in kind. Removing a claim while a child server may still hold the port is harmless, because `reservePort` also requires `bindable(port)` (:94).

Hole, stated in the report: I do not know whether Playwright workers always end through a path that fires `process.on('exit')`. A worker killed on timeout or by SIGKILL still leaves its claims. Prove it with a real root run followed by `ls -l /tmp/aether-e2e-ports`, not only the single-process `sudo node` probe the report proposes.

## What the fixes must do differently
- #1485: suffix the direct `t.Name()` Spawn IDs too, and prove it with a whole-package `-count=2` run.
- #1525: prove the exit cleanup through a real Playwright root run.
- #1566: optionally open an issue for the same env leak in internal/coordhooks.
- #1508: nothing.
