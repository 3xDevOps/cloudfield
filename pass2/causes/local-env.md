# Local-environment test faults: #1566, #1508, #1485, #1525

Checked against origin/main 9e719b088 in my own worktree, /tmp/wt/local-env. Nothing under /workspace was edited. This session runs as uid 1000 with HOME=/root. It has `/root/.local/bin/aether` on PATH. Its session variables are `AETHER_ENHANCED=1`, `AETHER_HARNESS=claude`, and `CLOUDFIELD_ENHANCED`, `CLOUDFIELD_HARNESS` and the other `CLOUDFIELD_` session names all set to the empty string. The scheduler empties those names on purpose (`internal/scheduler/environment.go:463-471`, `createContainer`). There is no sudo here. Go is 1.27.0, Node is v24.20.0, and bun is not on PATH.

Scratch diffs:
- /tmp/lead/scratch/local-env/1566-testmain.diff
- /tmp/lead/scratch/local-env/1485-spawn.diff

Scripts:
- /tmp/lead/scratch/local-env/coordcli.sh
- /tmp/lead/scratch/local-env/sockpath.sh

---

## #1566: coordcli tests run in Enhanced mode inside a session

### Still real today
Yes. The last commits to touch these files are 3445e7f9b (#1593, wording only) and 4f206e380 (#1558, the PR that found it). Neither changes the helper. `outsideEnhancedRun` (`internal/coordcli/hooks_test.go:34-39`) still runs `t.Setenv(coordtransport.EnhancedEnv, "")`, which clears `AETHER_ENHANCED` only.

### Cause (steps with file:line)
1. A Cloudfield session's container sets `AETHER_ENHANCED=1` and `AETHER_HARNESS=<agent>`. On a current server it also sets every `CLOUDFIELD_` session name to "" (`internal/scheduler/environment.go:469-471`). `coordtransport.SessionEnv` lists those names (`internal/coordtransport/paths.go:67`).
2. The product reads each name through `envname.Getenv`, and the `CLOUDFIELD_` name wins when it is not empty (`internal/envname/envname.go:22-28`). The readers that matter here:
   - the hook (`internal/coordcli/hooks.go:77`)
   - the skill text (`internal/coordcli/hook_install.go:100,103,111,211`)
3. There are two failure shapes, depending on which spelling the shell has set.
   - **Shape A: `AETHER_ENHANCED=1`, `CLOUDFIELD_ENHANCED` empty.** This is what a current server gives, and it is this session. Tests that call `outsideEnhancedRun` pass. Tests that never call it run in Enhanced mode:
     - `TestSubagentStartFollowsCapabilities` (`hooks_test.go:330-345`). `hook()` returns `ExitOK` at `hooks.go:77-81` before any status call, so it fails with "hook = 0 after 0 status calls, want one".
     - `TestCLISkillForAnAgentNamedApartFromItsCommand`, `TestCLISkillForCursorReportsCursorHooks` and `TestCLISkillForAntigravityReportsNoPackagedHooks` (`cli_test.go:510-565`). `writeSkill` takes the Enhanced branch at `hook_install.go:211` and prints "Inbox hooks: not used in Enhanced sessions…" instead of the summary these tests expect.
   - **Shape B: `CLOUDFIELD_ENHANCED=1`.** This is what the #1558 reviewer had. The helper's empty `AETHER_ENHANCED` does not matter, because `envname.Get` returns the `CLOUDFIELD_` value first. Every hook and waiter test then short-circuits at `hooks.go:77`, including `TestClaudeWakeAfterCompactionOnlyForMailNotWoken` (`hook_claude_wake_test.go:120-143`, which fails with "compaction waiter = 0, <nil>, \"\"").
4. Other session names can break tests the same way:
   - A non-empty `CLOUDFIELD_HARNESS` overrides the tests' `t.Setenv("AETHER_HARNESS", …)` (`cli_test.go:511,532,552`).
   - A non-empty `CLOUDFIELD_MANAGED_HOOKS` overrides `TestClaudeStopIsInertOnlyInManagedLaunch`'s `AETHER_` setting (`hooks.go:86`).

### Evidence (what I ran)
All runs used `GOFLAGS=-p=2` in /tmp/wt/local-env.
- `go test -count=1 ./internal/coordcli/` with this session's env (shape A): FAIL. The four tests named under shape A fail. `TestClaudeWakeAfterCompactionOnlyForMailNotWoken` PASSES here (`-v` run), because `CLOUDFIELD_ENHANCED` is empty in this session.
- `/tmp/lead/scratch/local-env/coordcli.sh`:
  - **A:** `env -u AETHER_ENHANCED`. One failure, `TestHookStopWithEmptyInboxDoesNotContinue` (11 s); I did not capture its message. Run alone 3 times under the same env, it passed every time. See Not known.
  - **B:** `env -u AETHER_ENHANCED CLOUDFIELD_ENHANCED=1`. 31 tests fail, among them every `TestClaudeWake*` and `TestHookWake*`. This matches the reviewer's report, with the line `hook_claude_wake_test.go:138: compaction waiter = 0, <nil>, ""`.
  - **C:** all `AETHER_`/`CLOUDFIELD_` session names unset. `ok` in 44 s.
- Proposed fix applied as a scratch change (TestMain, below). With `CLOUDFIELD_ENHANCED=1 CLOUDFIELD_HARNESS=x CLOUDFIELD_MANAGED_HOOKS=1` on top of this session's `AETHER_ENHANCED=1`, the run gives `ok github.com/3xDevOps/cloudfield/internal/coordcli 31.108s`.

### Unix socket path length (the note in #1566)
Real on Linux once `TMPDIR` is long enough. CI and a default `/tmp` are not affected.

- `newCLISocket` binds `filepath.Join(t.TempDir(), "coord3.sock")` (`internal/coordcli/cli_test.go:31-41`).
- `t.TempDir()` is `$TMPDIR/<test name, up to 64 bytes><up to 10 random digits>/001` (Go `testing.go`, `TempDir`: `pattern[:min(len(pattern), 64)]`, then `os.MkdirTemp`).
- Linux refuses a path longer than 108 bytes (`syscall_linux.go:550`, `n > len(sa.raw.Path)`). Darwin refuses 104 or more (`syscall_bsd.go:191`).
- Example: `TestCLIGeneratedKeyWriteFailurePreventsMutation/send` gives 51 name bytes, plus 10 digits, plus `/001/coord3.sock` (16), plus the separator. That fits only while `TMPDIR` is at most about 31 bytes.

Results from `sockpath.sh`, running the socket tests with the session names cleared:

| TMPDIR | Failed tests | `bind: invalid argument` lines |
| --- | --- | --- |
| `/tmp` (4 bytes) | 0 | 0 |
| 32 bytes | 2 | 5 |
| 52 bytes | 15 | 20 |

Sample line: `cli_test.go:437: listen unix /tmp/lead/scratch/local-env/txxx/TestCLIGeneratedKeyWriteFailurePreventsMutationsend2423011847/001/coord3.sock: bind: invalid argument`.

macOS (TMPDIR of about 49 bytes under /var/folders) would fail every `newCLISocket` test. I did not run it there. `internal/coordcli` is not a dependency of `cmd/aether` for darwin or windows (`go list -deps` count 0), so no CI job builds it on macOS.

Several tests set `TMPDIR` to a long `t.TempDir()` before they bind (`hook_claude_wake_test.go:122`, `cli_test.go:238,356`, `hooks_test.go:473`). Because of that, a fix that only switches to `os.MkdirTemp("", …)` still nests under a long directory in those tests.

### Test fault or product fault
Both parts are test faults.
- The product is right to read `CLOUDFIELD_` first and to go silent in Enhanced sessions; `TestEnhancedRunHooksStaySilent` asserts exactly that.
- The tests fail to isolate themselves from the variables the session they run in sets.
- The socket path limit is a property of the platform, not of the product.

### Proposed fix
Env part, one commit, `test(coordcli): clear the session's variables before the tests run`:
- In `internal/coordcli` (for example in `hooks_test.go`), add a TestMain that unsets every name in `coordtransport.SessionEnv`, plus its `envname.New(name)` spelling, before `m.Run()`. The exact diff is in `/tmp/lead/scratch/local-env/1566-testmain.diff`.
- `outsideEnhancedRun` then does nothing useful. Delete it and its 12 call sites; the code style forbids dead code.
- If the lead wants the issue's narrower direction instead, the helper must clear both spellings and must also be called in `TestSubagentStartFollowsCapabilities` and the three `TestCLISkillFor*` tests. Otherwise shape A still fails.
- There is no event to wait on; this is environment isolation.

Socket part. This is a separate fault, so a separate commit or PR, because a summary covering both needs "and":
- `newCLISocket` should bind in a short directory that does not depend on the test name or on a `TMPDIR` a test changed.
- The simplest form: `os.MkdirTemp(root, "cs-")` with `t.Cleanup(os.RemoveAll)`, where `root` is the original temporary root captured once in the TestMain above, before any test changes `TMPDIR`.
- `hookRun` already does the short-directory half of this (`hooks_test.go:44`, `os.MkdirTemp("", "ah-")`).

### How to prove it
- Env part:
  ```
  CLOUDFIELD_ENHANCED=1 AETHER_ENHANCED=1 CLOUDFIELD_HARNESS=x CLOUDFIELD_MANAGED_HOOKS=1 GOFLAGS=-p=2 go test -count=1 ./internal/coordcli/
  ```
  - Old code: 31 tests fail every time; this is deterministic, not timing.
  - New code: passes.
  - There is no interleaving, so 200 runs prove nothing extra. One run each way, plus the normal `go test -race ./internal/coordcli/` in CI, is enough.
- Socket part:
  ```
  TMPDIR=/tmp/<52-byte dir> go test -count=1 -run 'TestCLI|TestSubagent|TestDevelopmentSkill|TestClaudeWakeAfter|TestMemory' ./internal/coordcli/
  ```
  - Old code: 15 failures, all `bind: invalid argument`.
  - New code: 0 failures.

### Not known
- How the #1558 reviewer's shell got `CLOUDFIELD_ENHANCED=1`. A current server empties it (`environment.go:469-471`, since #982 on 2026-11-16), and this session has it empty. A workspace variable cannot set it, because `createContainer` empties it last. Possibly the reviewer or a subagent set it in its shell. I do not know.
- Why `TestHookStopWithEmptyInboxDoesNotContinue` failed once in the full-package run with `AETHER_ENHANCED` unset (11.08 s). It passed alone 3 of 3. I did not capture its message, and I do not claim a cause.

---

## #1508: TestUpdateWithNothingToInstallLinks fails with an installed aether on PATH

### Still real today
Yes. `cmd/aether/links_test.go` was last touched by 4983519d6 (#1026, the module path change). `warnShadowed` (`cmd/aether/update.go:411-422`) is unchanged.

### Cause (steps with file:line)
1. The test copies its own binary to `dir/aether` (`links_test.go:36-50`) and makes `dir` read-only (`links_test.go:72`).
2. `update()` runs that copy with `os.Environ()` minus `AETHER_*` (`links_test.go:56-60`). The developer's `PATH` is passed through unchanged.
3. In the child, `runUpdate` reaches `version.Version == *tag` and calls `reportBinary()` (`update.go:111-113`).
4. `reportBinary()` calls `warnShadowed(os.Stderr, self)` (`update.go:402`). `exec.LookPath("aether")` finds `~/.local/bin/aether` (`update.go:412`), which is not the same file as `dir/aether` (`update.go:417`), so it prints "warning: aether in PATH is …, a different binary" (`update.go:421`).
5. The test treats any "warning" as a failure and calls `t.Fatalf` (`links_test.go:75-77`). The restoring `os.Chmod(dir, 0o755)` (`links_test.go:78`) is skipped. `t.TempDir`'s cleanup then cannot unlink `dir/aether` ("permission denied") and leaves `/tmp/TestUpdateWithNothingToInstallLinks*/001` behind at mode 555.

The test skips as root (`links_test.go:29-31`), which is the only reason CI as root would never see it; CI runners also have no installed aether.

### Evidence (what I ran)
- `go test -count=1 -run '^TestUpdateWithNothingToInstallLinks$' ./cmd/aether/` (uid 1000, `/root/.local/bin/aether` on PATH): FAIL. The output matches the issue word for word, including `testing.go:1617: TempDir RemoveAll cleanup: unlinkat …/001/aether: permission denied`.
- The same with `/root/.local/bin` removed from PATH: `ok`.
- Scratch fix (both changes below): `-count=3` with the installed aether on PATH, `ok`.
- Cleanup line alone (without the PATH change): the test still fails on the warning, but the "permission denied" cleanup line is gone.
- I removed the leftover mode-555 directory from my first run.

### Test fault or product fault
Test fault. The warning is correct product behaviour: a different aether is on PATH and will not be updated. The test's precondition, that the installed binary is the one the shell finds, does not hold on a contributor's machine.

### Proposed fix
In `cmd/aether/links_test.go`, one commit `test(cli): run the update test with its own aether first on PATH`:
- In `update()`, append `"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH")` to `cmd.Env`. `os/exec` keeps the last duplicate, so this wins.
  - The child's `LookPath("aether")` then finds the copy itself, the `SameFile` check passes, and no warning is printed.
  - The rest of PATH stays, so `systemctl`/`docker` lookups on the update path behave as before.
  - On Windows, `LookPath` finds `aether.exe` in `dir`. The Windows queue job must confirm this; I did not run it.
- Right after `os.Chmod(dir, 0o555)` (`links_test.go:72`), add `t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })`, so a failure no longer leaves an undeletable directory.
- Optional, same file: the env filter drops `AETHER_*` but keeps `CLOUDFIELD_*`. A `CLOUDFIELD_PACKAGED` from a desktop-app machine would make the child refuse (`update.go:70-72` reads `selfupdate.PackagedEnv` = `AETHER_PACKAGED` through envname). I did not reproduce this; it is a line I read only.

### How to prove it
- On a non-root machine with any `aether` placed on PATH (`mkdir /tmp/fakebin; cp /bin/true /tmp/fakebin/aether; PATH=/tmp/fakebin:$PATH`), run:
  ```
  go test -count=1 -run '^TestUpdateWithNothingToInstallLinks$' ./cmd/aether/
  ```
  The old code fails every time and the new code passes.
- The fake aether on PATH is itself the scratch change that makes the old code fail; nothing in the repository needs a delay.
- The failure is deterministic. A few runs are enough; 200 add nothing.

### Not known
- Whether the Windows job is happy with the prepended PATH. I believe it is, from reading `os/exec`, but I did not run it.

---

## #1485: guest helper tests fail with AlreadyExists under `go test -count>1`

### Still real today
Yes. Since the issue's commit 204dfacdd, two changes touched `internal/guest/helper`:
- aef2dee07 (#1543) gave each Wait its own deadline. It did not change IDs.
- 5c7c2f462 (#1524) is in the home file service.

`spawn` still builds `t.Name() + "/" + spec.ID` (`helper_linux_test.go:113`).

### Cause (steps with file:line)
1. The test binary has one process table, `testProcs` (`helper_linux_test.go:23-29`). Every `startHelper` serves it (`:85`, `newService(testProcs, …)`), and it outlives a test.
2. `spawn` names the process `t.Name()+"/"+spec.ID` (`:113`), which is identical in every `-count` iteration.
3. Records are kept on purpose: the newest `maxExited` exits, and unread ones longer, are kept by `retire` (`process_linux.go:544-578`). `TestRecordsStayUntilTheirCallersAreDone` and `TestNewestRecordsStayWhileOlderOnesAreUnread` end with their own records still in `byID`.
4. In iteration 2, `processes.spawn` finds the ID in `t.byID` and returns `errExists` (`process_linux.go:160-161`). The service maps that to `codes.AlreadyExists` (`service_linux.go:271`), and the test fails at its first `spawn`.
5. The same applies to any test whose last records are still in the table. `TestPipeProcess` fails the same way.

`TestReadAndAbandonedRecordsAreForgotten`, run alone with `-count=2`, passed here. Its own 166 spawns push its earlier records out of the table, so I could not confirm the issue's claim for that test alone.

### Evidence (what I ran)
All runs used `GOFLAGS=-p=2`, as uid 1000, without -race.

| Test, run with `-count=2 -run '^<test>$'` | Result |
| --- | --- |
| `TestRecordsStayUntilTheirCallersAreDone` | Iteration 1 PASS, iteration 2 FAIL: `helper_linux_test.go:607: guest: spawn TestRecordsStayUntilTheirCallersAreDone/unread: rpc error: code = AlreadyExists desc = process ID was already used` |
| `TestNewestRecordsStayWhileOlderOnesAreUnread` | Iteration 1 PASS, iteration 2 FAIL at `:709` on `…/unread-0` |
| `TestPipeProcess` | Iteration 1 PASS, iteration 2 FAIL at `:139` on `TestPipeProcess/pipe` |
| `TestReadAndAbandonedRecordsAreForgotten` | PASS twice |

Other runs:
- The three record tests together with `-count=2`: all pass. In that order, the 166 spawns of `TestReadAndAbandonedRecordsAreForgotten` evict the others' records first.
- Scratch fix (`/tmp/lead/scratch/local-env/1485-spawn.diff`): `-count=2` on `TestPipeProcess`, `TestRecordsStayUntilTheirCallersAreDone` and `TestNewestRecordsStayWhileOlderOnesAreUnread` passes all 6.

### Test fault or product fault
Test fault. Refusing a reused process ID is the helper's contract (`errExists`). In a VM, one boot never reuses IDs. The shared test table breaks the assumption that each test starts with an empty table.

### Proposed fix
In `internal/guest/helper/helper_linux_test.go`, commit `test(guest): give each spawned process an ID no earlier run used`:
- Add a package counter `spawned atomic.Uint64` beside `testProcs`.
- In `spawn`, build the ID as `fmt.Sprintf("%s/%s-%d", t.Name(), spec.ID, spawned.Add(1))`.
- Tests use `p.ID()` afterwards (`:207`, `:617`, `:678`); none spells an ID out. `TestReattachAfterClientRestart` uses `p.ID()`, so it is unaffected.
- The direct `client.Spawn`/`testProcs.spawn` calls with `t.Name()` IDs need the same suffix for `-count` to work package-wide:
  - `helper_linux_test.go:282,304,365,376,379,386,408`
  - `process_home_linux_test.go:116`

  Some of those processes fail to start and may never get a record; I did not check each one.
- Do not delete the earlier records' `byID` entries in a cleanup instead. `retire` later deletes by ID (`process_linux.go:570`), so it would delete the next iteration's entry of the same name.

### How to prove it
- Run on a quiet machine (non-root):
  ```
  go test -race -count=5 -run '^(TestPipeProcess|TestRecordsStayUntilTheirCallersAreDone|TestNewestRecordsStayWhileOlderOnesAreUnread)$' ./internal/guest/helper/
  ```
  - Old code: fails from iteration 2, every time.
  - New code: passes.
- Then run the whole package with `-count=2` to find the remaining direct `t.Name()` sites.
- The failure is deterministic, and the old code itself is the failing variant.

### Not known
- Whether the whole package passes with `-count=2` after the fix. I ran only three tests, to stay inside the shared machine's budget.
- Which of the direct `Spawn` sites leave a record.

---

## #1525: a non-root e2e run cannot replace a stale port claim left by a root run (read only)

### Still real today
Yes. `web/e2e/harness/process.ts` was last changed by 296c5dff8 (#1396). `claim` (`process.ts:38-69`) is unchanged, and nothing in `web/e2e` removes a claim. A grep for `process.on('exit'` and `globalTeardown` in `web/e2e` and `web/playwright.config.ts` finds nothing. The `verify-cloudfield` helper removes its own claims (`.agents/skills/verify-cloudfield/cfv.ts:494-496`). The suite does not.

### Cause (steps with file:line)
1. Root runs the suite in CI (`.github/workflows/ci-suite.yml:470`) and per the testing guide (`docs/testing.md:1201-1209`).
2. In a root run, `claim` creates `os.tmpdir()/aether-e2e-ports`, root-owned (`process.ts:39`), sets mode 1777 (`process.ts:42`), and writes one root-owned file per port, holding root's worker pid (`process.ts:49`). No code removes those files when the worker exits.
3. Later, an ordinary user's `reservePort` (`process.ts:89-96`) calls `claim(port)`:
   - `chmodSync` fails and is ignored (`:43-45`).
   - The `'wx'` write fails with EEXIST (`:49-52`).
   - The read succeeds at mode 644. At mode 600 it fails, and `continue` repeats the attempt until the loop ends.
   - The owner is dead, so `alive` returns false (`:23-29`, `:60`).
   - `unlinkSync` fails, because the directory is sticky and owned by root and the caller owns neither the file nor the directory (unlink(2), EPERM). `claim` returns false (`:61-65`).
4. `reservePort` moves to the next port. That port is lost to every non-root run on that host until someone removes the file. One worker's block is 500 ports (`process.ts:15-17`); `CLOUDFIELD_E2E_PORT_BASE` is random per run, so each root run leaves claims spread across the range.

### Evidence
Read only. There is no sudo here, so I cannot make a root-owned claim, and bun is not installed.
- The steps above are from the source, with the line numbers given.
- The kernel rule is unlink(2) EPERM for sticky directories.
- The issue reports a probe on b3207e1d2 with the same outcome. I did not repeat it.

### Test fault or product fault
Test-harness fault. The fault is in `web/e2e/harness`, not in the product: the harness never releases what it claims.

### Proposed fix
In `web/e2e/harness/process.ts`, one commit `test(dashboard): remove a worker's port claims when it exits`:
- Keep a `Set` of the ports this worker claimed.
- Register, once, a `process.on('exit', …)` handler that unlinks each claim file still holding `String(process.pid)`, as `cfv.ts:494-496` does: a regular file whose content is this pid.
- This removes the leftovers a root run makes from now on. It cannot remove the files earlier root runs left.
- So also add one line to `docs/testing.md` beside the root command (`:1201-1209`): after a root run on a machine where non-root runs follow, run `sudo rm -r /tmp/aether-e2e-ports`.
- Update the comment at `process.ts:19-21`, which says the claims are shared, to say a worker removes its own claims on exit.

There is no event to wait on.

### How to prove it
1. On a machine with sudo, run `sudo node` with a small script that imports `reservePort` from `web/e2e/harness/process.ts` (Node 24 strips the types), takes one port and exits normally.
2. Check `ls -l /tmp/aether-e2e-ports`:
   - Old code: a root-owned claim file stays.
   - New code: no file.
3. Then, as a normal user, call `reservePort` with `TEST_PARALLEL_INDEX` and `CLOUDFIELD_E2E_PORT_BASE` chosen so that the stale port is the first one tried:
   - Old code: it returns the next port.
   - New code: it returns that port.

This is deterministic and needs no repeat runs.

### Not known
- Whether Playwright workers always exit through `process.exit`, so that `'exit'` handlers run, rather than being killed. A worker killed with SIGKILL, or one that times out, would still leave its claims. The doc line covers that case.
- Whether any existing machine relies on the leftover claims. I know of none.
