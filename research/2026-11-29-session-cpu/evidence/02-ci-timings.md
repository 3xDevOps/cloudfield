# 02 - CI timings on GitHub-hosted runners (multi-core data point)

Taken 2026-11-29 with the `gh` CLI only (read-only GETs). Repo
`3xDevOps/cloudfield`, visibility `PUBLIC` (`gh repo view --json visibility`).
Workflow files read at HEAD `d7dc9aad9`. Nothing was re-run, cancelled or
dispatched; no build or test ran locally.

Method for every duration below: `started_at` and `completed_at` of the job or
step object from `gh api repos/3xDevOps/cloudfield/actions/runs/<id>/jobs
--paginate`, difference in seconds (timestamps have 1 s resolution), over
steps/jobs whose `conclusion` is `success`. Median is Python
`statistics.median` (mean of the middle two when n is even), rounded to whole
seconds; min and max are exact. "n" is the number of runs that contained a
successful instance (a skipped job has no timing).

## 1. Jobs that run checks an agent would run locally

`ci.yml` is the workflow `CI` (`name: CI`, `ci.yml:1`). Pull requests run
`changes`, `audit`, `lint`, `build-and-test`, `store-tests`, `dashboard`
(`ci.yml:3-15` comment; `suite` is skipped for `pull_request`, `ci.yml:330`).
The merge queue also runs `suite` = `ci-suite.yml`.

| Job (file:line) | `runs-on` | Command (file:line) |
|---|---|---|
| `build-and-test` (`ci.yml:214-217`) | `ubuntu-latest` | Unit tests `make test TEST_SKIP=./internal/store` (`ci.yml:251-252`); `make build` (`ci.yml:259-260`) which builds the dashboard SPA first; image store tests as root via `go test -c ... ./internal/vmimage` (`ci.yml:255-258`) |
| `store-tests` (`ci.yml:278-281`) | `ubuntu-latest` | `make test-store` (`ci.yml:294-295`) |
| `lint` (`ci.yml:161-164`) | `ubuntu-latest` | `make fmt-check` (`:177-178`), `make lint-workflows` (`:179-180`), `make vulncheck` (non-PR, advisory, `:184-186`), `make lint` (golangci-lint, `:198-199`), `make test-scripts` (`:209-210`), `make test-native-hooks` (`:211-212`) |
| `audit` (`ci.yml:149-152`) | `ubuntu-latest` | `sh scripts/public-audit.sh` (`ci.yml:158-159`) |
| `dashboard` (`ci.yml:297-300`) | `ubuntu-latest` | `bun install --frozen-lockfile` (`:316-317`), `bun run typecheck` (`:319-320`), `bun run test` (`:322-323`) = `vitest run` (`web/package.json:9`) |
| `integration (server-rest, browser)` (`ci-suite.yml:28-30`) | `ubuntu-latest` | `make test-integration INTEGRATION_PKGS=./internal/server INTEGRATION_SKIP_PATTERN=...` (`:69-73`); `make browser-smoke` (`:59-60`); `go test -race ... -run '^TestDockerBrowser'` (`:77`) |
| `integration (server-flows, scheduler, rest, agents, smoke)` (`ci-suite.yml:87-89`) | `ubuntu-latest` | `make test-integration INTEGRATION_PKGS=./internal/server INTEGRATION_RUN=...` twice (`:121-125`); `make test-integration INTEGRATION_SKIP="./internal/harness ./internal/server"` (`:133-136`); `make test-integration INTEGRATION_PKGS=./internal/harness` (`:163`); `make test-agents` (`:171`) |
| `dashboard-e2e (1/2)`, `(2/2)` (`ci-suite.yml:263-270`) | `ubuntu-latest` | `make test-e2e E2E_ARGS='--shard=${{ matrix.shard }}/2'` (`:365`) = `build` then `cd web && bun run test:e2e` (`Makefile:260-261`) = `playwright test` (`web/package.json:11`) |
| `arm64` (`ci-suite.yml:177-178`) | `ubuntu-24.04-arm` | image builds, `make test-integration INTEGRATION_PKGS=./internal/harness` (`:224`), `make browser-smoke` (`:235`), `go test -race ... TestDockerBrowser` (`:237`) |
| `release-build (binaries, desktop, android)` (`ci-suite.yml:457-460`) | `ubuntu-latest` | `make release-binaries` (`:489-490`); `go build ... ./cmd/aether` (`:534`); `aether gui build` (`:535-540`); `aether gui build` with no Node on PATH (`:548`); `make android` (`:609-613`) |
| `windows` (`ci-suite.yml:397-400`) | `windows-latest` | `go build ./cmd/aether` + `go vet` (`:416-421`); `go test ./cmd/aether ...` (`:423-428`) |
| `kvm / make test-kvm` (`kvm.yml:20-21`, run only when `vm` is true, `ci-suite.yml:247-251`) | `ubuntu-latest` | `make test-kvm` under sudo (`kvm.yml:62`) |
| `edge-image / build, smoke and upgrade (amd64)` (`edge-image.yml:24-27,33-34`) | `ubuntu-latest` | `make test-edge-upgrade` (`edge-image.yml:88`) |
| `windows-install` x4, `edge-image (arm64)` | `windows-latest`, `windows-11-arm`, `ubuntu-24.04-arm` (job JSON `labels`) | installer/desktop scenarios; not agent-local checks |

Make targets behind the Go checks, `Makefile`:

- `test`: `go test $(TEST_RACE)$(if $(TEST_RACE), $(SQLITE_NOCHECKPTR)) -parallel 16 -timeout 20m $(TEST_PKGS)` (`:229`); `TEST_RACE ?= -race` (`:81`).
- `test-store`: `go test -race $(SQLITE_NOCHECKPTR) -parallel 16 -timeout 20m ./internal/store` (`:233`).
- `test-integration`: `go test $(if $(INTEGRATION_NORACE),,-race) -timeout=30m -tags integration ...` (`:242`).
- `lint`: `$(GOLANGCI_LINT) run` plus edgeupgrade and kvm tag passes (`:328-330`).
- `vet` (`:309-311`) is not a CI step: `ci.yml:195-197` says golangci-lint covers it ("a separate `make vet` would compile the tree a second time").

## 2. Runner size

Source: https://docs.github.com/en/actions/reference/runners/github-hosted-runners,
fetched with curl 2026-11-29.

Table "Standard GitHub-hosted runners for public repositories", rows as
printed (columns: OS, CPU, RAM, SSD, architecture, labels):

- `Linux | 1 | 5 GB | 14 GB | x64 | ubuntu-slim`
- `Linux | 4 | 16 GB | 14 GB | x64 | ubuntu-latest, ubuntu-24.04, ubuntu-22.04, ubuntu-26.04`
- `Windows | 4 | 16 GB | 14 GB | x64 | windows-latest, windows-2025, ...`
- `Linux | 4 | 16 GB | 14 GB | arm64 | ubuntu-24.04-arm, ubuntu-22.04-arm, ubuntu-26.04-arm`
- `Windows | 4 | 16 GB | 14 GB | arm64 | windows-11-arm, windows-11-vs2026-arm`

The same page's private-repository table gives 2 CPU / 8 GB for those same
labels. This repository is PUBLIC, so the public table applies: 4 vCPU / 16
GB for every label this repo's checks use. Not established from the job logs:
the page says what the label should provide; no log read prints a CPU count.

Log reads (two jobs only):

- PR run 46219789461, job 141211819367 (`build-and-test`), and merge-queue run
  46217654972, job 141205516805 (`build-and-test`): "Set up job" prints
  `Runner Image Provisioner / Hosted Compute Agent`, `Image: ubuntu-26.04`,
  `Version: 20261122.9.1`, `Region: eastus3`, `Cloud: Azure`. No hardware
  (CPU/RAM) line. `grep -i -E "nproc|GOMAXPROCS|NumCPU"` finds nothing.
- The only "cpu" hit is `· cpus: 2` in the "Build binaries" step, printed by
  Next.js. It is the dashboard's own setting, `experimental: { cpus: 2 }` at
  `web/next.config.ts:14` and `:21`, followed by `Collecting page data using 2
  workers`. It is not the runner's CPU count.

## 3. Timings

Sample: the 20 most recent successful `ci.yml` runs per event
(`gh run list --workflow ci.yml --event <e> --status success --limit 20`).
PR runs created 2026-11-29 00:21Z to 03:18Z; merge-queue runs created
2026-11-28 14:52Z to 2026-11-29 02:50Z. Run IDs in the appendix.

Selection effects: a PR run skips jobs by path (`changes` job,
classifier). Of 20 PR runs `build-and-test`, `lint` and `store-tests` ran
(succeeded) in 17, `dashboard` in 8. All 20 merge-queue runs ran every job
except `kvm`, which ran in 12 (`vm` is set only for VM-relevant changes).

Per-run wall-clock (earliest job `created_at` to latest job `completed_at`):
merge queue median 1961 s, min 1493, max 2536 (n=20). Not computed for PR
runs, whose job sets differ run to run.

Every sampled PR run postdates PR #1253's merge (2026-11-28T17:13:08Z), so
their `Unit tests` ran with `-race`. Merge-queue `Unit tests` always ran with
`-race`.

### 3a. Pull-request runs (n = runs with a successful instance)

| Step | Job | n | median s | min | max |
|---|---|---|---|---|---|
| Unit tests (`make test TEST_SKIP=./internal/store`, -race) | build-and-test | 17 | 555 | 307 | 827 |
| Build binaries (`make build`: dashboard SPA + Go) | build-and-test | 17 | 48 | 32 | 72 |
| Image store tests as root | build-and-test | 17 | 3 | 1 | 6 |
| *job total* | build-and-test | 17 | 638 | 392 | 946 |
| Store tests (`make test-store`, -race) | store-tests | 17 | 236 | 169 | 305 |
| *job total* | store-tests | 17 | 273 | 193 | 324 |
| Lint (`make lint`, golangci-lint) | lint | 17 | 158 | 114 | 295 |
| Shell script tests (`make test-scripts`) | lint | 17 | 156 | 132 | 177 |
| Lint workflows | lint | 17 | 6 | 4 | 9 |
| Check formatting | lint | 17 | 2 | 1 | 4 |
| Native hook lifecycle tests | lint | 17 | 1 | 0 | 1 |
| *job total* | lint | 17 | 347 | 308 | 508 |
| Typecheck (`bun run typecheck`) | dashboard | 8 | 26 | 21 | 30 |
| SPA tests (`bun run test`, vitest) | dashboard | 8 | 672 | 527 | 811 |
| *job total* | dashboard | 8 | 714 | 574 | 861 |
| Public boundary | audit | 20 | 0 | 0 | 1 |

### 3b. Merge-queue runs (n = 20 unless stated)

| Step | Job | n | median s | min | max |
|---|---|---|---|---|---|
| Unit tests (-race) | build-and-test | 20 | 640 | 321 | 797 |
| Build binaries | build-and-test | 20 | 54 | 29 | 67 |
| *job total* | build-and-test | 20 | 740 | 396 | 904 |
| Store tests | store-tests | 20 | 238 | 167 | 311 |
| *job total* | store-tests | 20 | 265 | 192 | 333 |
| Lint | lint | 20 | 168 | 104 | 211 |
| Shell script tests | lint | 20 | 150 | 135 | 173 |
| Vulnerability scan (advisory) | lint | 20 | 30 | 24 | 40 |
| *job total* | lint | 20 | 386 | 313 | 462 |
| Typecheck | dashboard | 20 | 23 | 18 | 32 |
| SPA tests | dashboard | 20 | 600 | 479 | 846 |
| *job total* | dashboard | 20 | 642 | 510 | 895 |
| Dashboard end-to-end suite, shard 1/2 | dashboard-e2e (1/2) | 20 | 675 | 567 | 808 |
| *job total* shard 1/2 | | 20 | 904 | 739 | 1062 |
| Dashboard end-to-end suite, shard 2/2 | dashboard-e2e (2/2) | 20 | 920 | 841 | 1024 |
| *job total* shard 2/2 | | 20 | 1180 | 1030 | 1301 |
| Integration tests (server-rest; `make test-integration`) | integration (server-rest, browser) | 20 | 1616 | 1245 | 1686 |
| *job total* | integration (server-rest, browser) | 20 | 1770 | 1424 | 1867 |
| Server flow integration tests (2 invocations) | integration (server-flows, ...) | 20 | 470 | 416 | 586 |
| Integration tests of every other package | integration (server-flows, ...) | 20 | 480 | 419 | 556 |
| Real agents against a mock model (`make test-agents`) | integration (server-flows, ...) | 20 | 115 | 97 | 131 |
| Real-harness smoke test | integration (server-flows, ...) | 20 | 30 | 28 | 34 |
| *job total* | integration (server-flows, ...) | 20 | 1430 | 1252 | 1593 |
| VM tests (`make test-kvm`) | kvm / make test-kvm | 12 | 1398 | 1310 | 1512 |
| *job total* | kvm / make test-kvm | 12 | 1451 | 1358 | 1570 |
| Qualify an edge upgrade (`make test-edge-upgrade`) | edge-image amd64 | 20 | 248 (15 runs) / 250 (5 runs, step number differs) | 201 | 300 |
| *job total* | edge-image amd64 | 20 | 344 | 286 | 408 |
| Cross-compile release binaries | release-build | 20 | 78 | 45 | 112 |
| aether gui build / without Node | release-build | 20 | 6 / 5 | 4 / 4 | 8 / 7 |
| Build and test unsigned Android artifacts (`make android`) | release-build | 20 | 214 | 167 | 236 |
| *job total* | release-build | 20 | 386 | 313 | 447 |
| Client unit tests (`go test ./cmd/aether ...`, Windows) | windows | 20 | 112 | 66 | 118 |
| *job total* | windows | 20 | 228 | 169 | 258 |
| Real-harness smoke test | arm64 | 20 | 32 | 24 | 37 |
| *job total* | arm64 | 20 | 168 | 150 | 197 |
| *job total* | edge-image arm64 | 20 | 58 | 54 | 80 |
| *job totals* windows-install (4 jobs) | | 20 each | 434, 443, 800, 826 | 330 to 742 | 482 to 921 |

The dashboard SPA build has no step of its own in the e2e or `dashboard`
jobs: it runs inside `make build` ("Build binaries", 48 s PR / 54 s queue
median) and inside `make test-e2e` (included in the e2e step time).

### 3c. Cache state

- Go caches are restored in a composite step `./.github/actions/go-cache`
  (`.github/actions/go-cache/action.yml`), shown as one step in the API.
  Its duration is the only cross-run signal: `build-and-test` median 15 s
  (PR, range 12-24) and 14 s (queue, 9-22); `store-tests` 15 s; `lint` 14 s;
  e2e and integration jobs 14-16 s (max 33 s). Not proof of a hit.
- Hit/miss read from logs of two jobs only (PR run 46219789461 job
  141211819367; queue run 46217654972 job 141205516805): both printed `Cache
  hit for: go-modules-v2-Linux-X64-github-hosted-go1.26.11-...` (~384 MB), and
  `Cache hit for restore-key: go-build-v2-...-native-657b69d6b...` (queue job:
  ~425 MB). That is a restore-key (prefix) hit on an earlier commit's compiler
  cache, not an exact-sha hit (`action.yml` keys the compiler cache on
  `github.sha` and falls back to the prefix). The queue job also hit
  `bun-v2-...` (~164 MB). Hit/miss for the other 38 runs: not established.
- Per `ci.yml:30-37`, only runs on `main` save caches, so PR and queue runs
  restore what `main` wrote.

## 4. PR #1253 table versus these medians

PR #1253 ("ci: run pull request unit tests under the race detector", merged
2026-11-28T17:13:08Z) body, "The cost, plainly":

```
| | "Unit tests" step | whole job |
| pull request runs without -race, the 25 most recent successful on 2026-11-28 | median 341 s (296 to 369) | median 439 s |
| merge queue runs with -race, the 25 most recent successful on 2026-11-28 | median 740 s (440 to 795; a reviewer's sample: 392 to 795) | median 857 s |
| this pull request, same commit 3239ce5aa: draft run 46157621700 without -race | 358 s | |
| this pull request, same commit: ready run 46159989471 with -race | 351 s | |
```

Its final head with `-race`: 569 s step.

Comparison:

| | #1253 | this sample |
|---|---|---|
| Queue Unit tests, median (min-max) | 740 s (440-795) | 640 s (321-797) |
| Queue build-and-test job, median | 857 s | 740 s |
| PR Unit tests with -race | 351 s and 569 s (single runs) | 555 s (307-827), n=17 |
| PR without -race | 341 s | not applicable (all sampled PR runs have -race) |

They differ. The queue medians here are 100 s (step) and 117 s (job) lower;
the maxima agree (795 vs 797). The two samples cover different runs (different
windows and n), so a different mix of Go cache hits and changed packages is a
likely cause, but the cause is not established. The PR median with `-race`
(555 s) sits between #1253's two single-run figures (351 s, 569 s) and near
its queue figure, as #1253 predicted for PRs that rebuild much of the tree.

## 5. Parallelism settings

- `Makefile:229`, `:233`: `-parallel 16` for `make test` and `make test-store`
  (comment `Makefile:79-80`: "-parallel 16 lets the tests that wait on a timer
  or a socket overlap instead of queueing behind GOMAXPROCS"). `-p` is not set;
  Go's default package parallelism and GOMAXPROCS follow the machine CPU
  count.
- `GOMAXPROCS`, `-p N`, `nproc`, `--jobs`: no match in `.github/workflows/*.yml`,
  `Makefile`, `scripts/*.sh`, `web/package.json`.
- Sharding: `dashboard-e2e` matrix `shard: [1, 2]` (`ci-suite.yml:269-270`),
  `--shard=${{ matrix.shard }}/2` (`ci-suite.yml:365`). Integration is split
  by hand into two jobs plus the `arm64` job (job names above), not by flag.
- `web/vitest.config.ts:15`: `maxWorkers: 2,`.
- `web/playwright.config.ts:18-19`: `fullyParallel: true,` and `workers: 1,`
  (so two shards at one worker each; with `--shard` each job runs serially).
- `web/next.config.ts:14,21`: `experimental: { cpus: 2 }` (build step workers).
- `GOFLAGS: -v` is the only GOFLAGS use (`ci-suite.yml:66,120,132`; `kvm.yml:60`).

## Appendix: sampled run IDs

`ci.yml`, event `pull_request`, conclusion success, newest first:
46219789461, 46219601565, 46216819470, 46216817344, 46215197562,
46215144136, 46213986400, 46213492541, 46212889660, 46212367476,
46211498179, 46210887768, 46209752508, 46208991305, 46208945860,
46208933841, 46208722574, 46206286506, 46206043133, 46205970697.
(`build-and-test`/`lint`/`store-tests` skipped in 46219601565, 46213492541,
46206286506; `dashboard` ran only in 46219789461, 46215197562, 46215144136,
46213986400, 46213492541, 46210887768, 46208945860, 46206286506.)

`ci.yml`, event `merge_group`, conclusion success, newest first:
46217654972, 46216993893, 46214356563, 46214355221, 46209049605,
46204836726, 46203655096, 46190484369, 46187480568, 46185730621,
46181365727, 46180105021, 46178857687, 46176105811, 46173728177,
46166411639, 46162160392, 46160147376, 46157322055, 46156862609.
