# Queue runs since the window closed

Written by `scripts/since_window.py`. `merge_group` runs of `ci.yml` created from 2026-11-30T02:27:03Z to 2026-11-30T09:55:08Z and finished when fetched: 40 (cancelled 7, failure 7, success 26). Runs with a failed job other than `CI gate`: 8. Test names are read from the failed jobs' logs (`--- FAIL`, a failed vitest file, a failed Playwright case); subtests are left out. The class of each failure is not judged here.

| run id | PR | created | conclusion | failed job | exiting step | tests named as failed |
| --- | --- | --- | --- | --- | --- | --- |
| 46353341024 | #686 | 11-30T04:27 | failure | build-and-test | Unit tests | TestAFullDiskRecoversWithNobodyActing |
| 46360352793 | #1356 | 11-30T05:33 | failure | suite / integration (server-chaos, agents, smoke) | Real agents against a mock model (real Docker, real git) | TestIntegrationClaudeQueuedMessage |
| 46361701475 | #686 | 11-30T05:45 | cancelled | dashboard | SPA tests | src/routes/run/subsessions-notice.test.tsx |
| 46365824179 | #1356 | 11-30T06:22 | failure | build-and-test | Unit tests | TestAFullDiskRecoversWithNobodyActing |
| 46369264905 | #1362 | 11-30T06:50 | failure | suite / windows | Client unit tests | TestShellLinkLaunchesNativeConsumer |
| 46371683888 | #1357 | 11-30T07:10 | failure | suite / integration (server-chaos, agents, smoke) | Real agents against a mock model (real Docker, real git) | TestIntegrationClaudeQueuedMessage |
| 46377927624 | #1357 | 11-30T07:59 | failure | build-and-test | Unit tests | TestTheGuardDoesNotWaitForASpareWithNoVMYet |
| 46377927624 | #1357 | 11-30T07:59 | failure | suite / integration (server-chaos, agents, smoke) | Real agents against a mock model (real Docker, real git) | TestIntegrationClaudeQueuedMessage |
| 46380957460 | #1367 | 11-30T08:21 | failure | lint | Lint | none found |

| test | runs it failed in | of finished runs | run ids |
| --- | --- | --- | --- |
| `TestIntegrationClaudeQueuedMessage` | 3 | 3 of 40 | 46360352793, 46371683888, 46377927624 |
| `TestAFullDiskRecoversWithNobodyActing` | 2 | 2 of 40 | 46353341024, 46365824179 |
| `src/routes/run/subsessions-notice.test.tsx` | 1 | 1 of 40 | 46361701475 |
| `TestShellLinkLaunchesNativeConsumer` | 1 | 1 of 40 | 46369264905 |
| `TestTheGuardDoesNotWaitForASpareWithNoVMYet` | 1 | 1 of 40 | 46377927624 |
