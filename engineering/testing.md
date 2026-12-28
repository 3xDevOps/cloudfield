# Testing

Which tests to run for a change, how to run each suite, what it needs, and
how to read a failure. Build the tree first
([Build from source](../CONTRIBUTING.md#build-from-source)); the checks every
pull request sessions are in
[Test your change](../CONTRIBUTING.md#test-your-change).

## Which suite to run

| You changed | Run | Needs |
| --- | --- | --- |
| Any Go code | `make test` | Go |
| The client (`cmd/cloudfield`) or a package it is built from, tests included | `make vet-client`: `go vet` for Windows and macOS (amd64, no cgo), which code or a test built for those systems fails when it uses something only Linux has | Go |
| Server code that touches containers, git, SSH or storage | `make test-integration` | Docker, git; root to match CI |
| Dashboard components in `web/src` | `cd web && bun run typecheck && bun run test`, then `make public-audit` | Bun, Node 22.22.2+, 24.15+ or 26+ |
| Something a person clicks through in the dashboard | `make test-e2e` | Docker, git, Bun, Node 22+, Playwright's Chromium |
| `scripts/`, the installers, `desktop/` | `make test-scripts` | sh, Node, OpenSSL 3, jq, Go |
| `.github/workflows/` | `make lint-workflows` | ShellCheck |
| How an agent CLI is launched (`internal/harness`) | [Real-agent smoke tests](#real-agent-smoke-tests) | Docker |
| How a session drives, reads or wakes its agent | [Real agents against a mock model](#real-agents-against-a-mock-model) | Docker, git |
| The assistant's instructions or tools (`internal/assistant/instructions.md`, `internal/ops`) | [Assistant eval](#assistant-eval) | Claude Code signed in, spends tokens |
| The role card or the guidance behind it (`internal/coordhooks/guide.go`, `internal/coordcli`, `internal/mcpbridge`) | [Session prompt eval](#session-prompt-eval) | Claude Code signed in, git, Go, spends tokens |
| Native hook adapters (the `.mjs` files in `internal/coordhooks` and `internal/agentstatus`) | `make test-native-hooks` | Node 22.13+ |
| `cmd/cloudfield-edge`, `internal/edge` | `go test -race ./internal/edge/edgetest/` | Go |
| `cloudfield-edge relay`, `internal/edge/regional` | `go test -race ./internal/edge/regional/ ./cmd/cloudfield-edge/` | Go |
| `images/edge/Dockerfile` | [The edge image](#the-edge-image) | Docker, curl |
| The edge store or `scripts/edge-update.sh` | `make test-edge-upgrade` | root, Docker Engine 27 or later with Compose 2.19 or later and buildx, jq, curl |
| `images/browser/` | `make browser-image && make browser-smoke` | Docker |
| `android/` | `make android` | Docker |
| `internal/vmimage` | `go test ./internal/vmimage`, then [`make test-kvm`](#vm-tests) | e2fsprogs, qemu-utils; root for the owner test |
| `images/kernel/` | [The guest kernel](#the-guest-kernel), then [`make test-kvm`](#vm-tests) | Docker; a KVM host to boot it |
| `internal/guest` (the VM helper) | `go test ./internal/guest/...`, then [`make test-kvm`](#vm-tests) | Go; a KVM host for the VM test |
| `internal/runtime/vm` (the VM engine) | `go test ./internal/runtime/vm`, then [`make test-kvm`](#vm-tests) | Go; a KVM host for the VM test |
| Only `docs/` or root `*.md` | `make public-audit` | sh |

## Unit tests

`make test` runs `go test -race` over every package. The `-gcflags` in the
Makefile's `RACE_GCFLAGS` leave two libraries without race instrumentation:
SQLite's transpiled C (`modernc.org/sqlite/lib`, `modernc.org/libc/...`,
`modernc.org/memory` and `modernc.org/mathutil`), which it slowed about four
times, and scrypt with its `pbkdf2`. Every other package keeps it, the SQLite
driver `modernc.org/sqlite` included, so a race on data a test or the server
passes to the database is still reported. The driver runs without checkptr,
which `-race` turns on. `make test TEST_RACE=` drops the race detector and
those `-gcflags`. In CI every unit test runs with
`-race` on every event, pull requests included: a race that first showed in
the merge queue failed every entry queued behind it.

`make test TEST_P=4` passes `-p 4` to `go test`, which then builds and
tests four packages at a time instead of one per CPU; set it on a machine
with one CPU and memory to spare, where one measured run took 1160 s
instead of 1880 s under the race detector, kept the CPU full and used
1.2 GiB more memory.

`make test-shards` runs the same tests as `make test` in four processes, each
with a share of every package's tests: the tests whose names end in a letter
of one of the `TEST_SHARDS` ranges, and in the last process the tests no
range names. A test that does not call `t.Parallel` runs alone in its
process, so a package with many of them fills one CPU however many the
machine has; `make -j4 test-shards TEST_PKGS=./internal/scheduler` runs the
four processes at once, and `-O` keeps their output apart.
`make test-shards-1of2` and `make test-shards-2of2` run two of the four
processes each.

`make test-store` is `make test-shards` for `internal/store` alone, always
under `-race`. CI leaves `internal/store` out of `build-and-test`'s
`make test` and runs it on every event as the `store-tests` job.

```sh
make test                                   # everything
make test TEST_PKGS=./internal/store        # only these packages
make test TEST_SKIP=./internal/ptyhost      # everything but these
make test TEST_P=4                          # four packages at a time
make -j4 -O test-shards TEST_PKGS=./internal/scheduler   # one package, four processes
go test -race ./internal/scheduler -run '^TestName$' -v
```

When you write a test:

- Open a database outside `internal/store` with `storetest.Open`
  (`internal/store/storetest`). It copies a database migrated once per test
  binary; migrating a fresh one costs seconds under the race detector.
  In `internal/server`, every server a test starts with `New` opens its
  database this way. `TestIntegrationEndToEnd` alone starts one on an empty
  data directory and builds the schema.
- Create a member who connects with `storetest.GitHubMember`: a member, a
  GitHub identity and an approved device whose key signs in on the direct
  listener, as a member signed in through the edge does.
  `storetest.GitHubDevice` gives an existing member, such as one an upgrade
  test seeds with an SSH key, the same identity and device, as `member link`
  and a sign-in through it do. On a device's connection `watchDevice` ends
  the connection once the member is gone, each `revalidateInterval`: a test
  that removes a member and reads one reply on its open connection sets that
  interval to an hour, and a test of the periodic re-check itself signs the
  member in by tailnet login, whose connection has no device. An SSH key
  signs nobody in; tests of that refusal give the member one.
- Call `testhome.Isolate(t)` (`internal/testhome`) in any test that reads or
  writes the CLI's link config through `cli.Load`, `cli.Save` or a gateway
  handler. It sets `CLOUDFIELD_CONFIG_DIR` and the platform home and config
  variables, and clears `SSH_AUTH_SOCK`. Without it the test uses your real
  config.
- Never wait for real time to pass. Give a cache or deadline an injectable
  clock and advance it by hand. Windows' clock is coarse enough that two
  reads can return the same instant.
- Give behavior that differs by platform one test per platform. CI runs the
  client packages on Windows, so a test whose subject refuses on Windows goes
  in a `//go:build !windows` file with a `_windows_test.go` counterpart that
  asserts the refusal.
- Start a bug fix with a test that reproduces it, on the real user path when
  you can. Do not prove the same behavior again at another layer.

### The full-disk test

`TestAFullDiskRecoversWithNobodyActing` in
`internal/scheduler/full_disk_test.go` runs with `make test`. It guarantees
that the server keeps its data filesystem from filling, and frees space again
once the load stops, with nobody closing, deleting or resuming anything.

It drives the real scheduler (launch admission, the reclaim ladder, the disk
guard, the sleep sweep, the idle release and evidence capture) on the fake VM
runtime and a simulated 586 GiB filesystem whose free space is its size less
the fixture files under it, with the 4 GiB save band any VM host keeps at
least. For three simulated days it launches 75 sessions a
day: subsessions that report success and stay open, sessions their owner
closes, sessions that sleep with saved memory, sessions with large cache and
scratch disks, one closed session whose evidence capture always fails, and one
agent that writes scratch until it is refused. Then three days pass in which
only the clock moves. Last, what no session owns grows until the filesystem
is at its floor with nothing left to free, and the supervisor loop turns
twice more.

Each subtest is one rule, and its failure names the rule and the bytes:

- Free space never goes below the reserve.
- No launch is refused for disk.
- The disk guard pauses no working session while a subsession that reported
  success over 48 hours before keeps its sandbox. Sleeping sessions' saved
  memory does not count: the guard pauses the session filling the disk
  before another loses its processes.
- The reclaim ladder never starts a pass within five minutes of one that freed
  nothing unless something outside it changed. A pass after the disk guard's,
  which stops before saved memory, may go on past it. The subtest fails too
  when the scenario never asks the ladder again after such a pass.
- A release step makes no runtime call but a stop or a removal: it creates,
  starts, pauses, resumes, saves, restores and boots no sandbox, attaches to
  none, runs nothing in one, changes no sandbox's command, and commits, tags
  and exports no image.
- At its floor the server holds nothing it may release: no sleeping
  session's saved memory, and no sandbox of a subsession that reported
  success over 48 hours before.
- Until the filesystem is at its floor, a release step captures no evidence
  that is not stored yet and publishes no branch.
- Once the launches stop, the filesystem gains free space and is under 85%
  used, and no subsession that reported success over 48 hours before keeps
  its sandbox.
- Nothing irreplaceable is destroyed: no sandbox whose work was not committed
  and published is removed, and every open session that keeps its sandbox
  keeps its scratch. The
  session whose evidence capture fails still loses its sandbox at its end,
  and its timeline shows the real error.

A change to what sessions keep on disk, or to admission, reclaim, the disk
guard, sleep, a session's end or its release, must keep this test passing.

It takes about ten seconds, and about a minute in `make test`, which runs it
under the race detector:

```sh
go test ./internal/scheduler -run '^TestAFullDiskRecoversWithNobodyActing$' -v
```

## Integration tests

`make test-integration` runs the tests behind the `integration` build tag,
against real Docker and real git, in the packages that have them. It fails
when Docker is unreachable; it does not skip.

Do not run the Docker suites (`make test-integration`, `make test-e2e`) on a
Docker daemon that a Cloudfield server with sessions uses.
`internal/egress`'s integration test binds port 3128 on the `cloudfield-egress`
gateway, where that server's sessions with
[egress control](../docs/environments.md#egress-control) send their traffic, and the
test servers share the daemon's image tags with it
([Recover from disk pressure](../docs/failure-handling.md#recover-from-disk-pressure)).

| Variable | Effect |
| --- | --- |
| `INTEGRATION_PKGS` | Packages to run (default: every package with integration tests) |
| `INTEGRATION_SKIP` | Packages to leave out |
| `INTEGRATION_RUN` | Passed to `go test -run` |
| `INTEGRATION_SKIP_PATTERN` | Passed to `go test -skip` |
| `INTEGRATION_SHARDS` | A number of processes to spread each package's tests over, all running at once ([Several processes for one package](#several-processes-for-one-package)); `make test-agents` reads it too |

CI runs the suite as root. Run it the same way to match:

```sh
sudo env "PATH=$PATH" "HOME=$HOME" make test-integration INTEGRATION_PKGS=./internal/scheduler
```

Without `sudo`, session containers use your uid, because the scheduler hands the
checkout to the container user and an unprivileged process can only hand
files to itself.

`make test-integration` and `make test-agents` run with `-race` and without
checkptr for the SQLite library's packages (`SQLITE_NOCHECKPTR`). They keep
race instrumentation in the packages [`make test`](#unit-tests) leaves out:
without it the scheduler suite runs a third faster, and timing bugs in its
tests failed three of five runs. A non-empty `INTEGRATION_NORACE` drops both
settings. CI runs the Docker suites with `-race` in the merge queue and on
`main`.

`TestRootWatchdogFreezesThirtySecondsAfterTheLastFeed` in `internal/hostfreeze`
runs `systemctl daemon-reexec` as root, and a container that starts during the
re-exec fails. When `INTEGRATION_RUN` is empty and the packages include
`./internal/hostfreeze`, `make test-integration` therefore skips that test in
its main `go test`, then runs it alone; it fails if either run failed. With
`INTEGRATION_RUN` set, or with `INTEGRATION_PKGS=./...`, it runs beside the rest.

CI splits the suite into six jobs. Each test of `./internal/server` runs in
exactly one of them: three jobs take tests by name, and
`integration (server-rest, browser)` skips those names, so it runs every
other test in the package, a new one included. The name lists are the
`SERVER_*_TESTS` variables, and the scheduler tests that need the standard image are `SCHEDULER_IMAGE_TESTS`, in `.github/server-test-lists.env`.
To repeat a job that failed:

| CI job | Variables |
| --- | --- |
| `integration (server-rest, browser)` | `INTEGRATION_PKGS=./internal/server INTEGRATION_SHARDS=4 INTEGRATION_SKIP_PATTERN='^TestIntegration(Chaos\|Coordination\|EndToEnd\|MultiMember\|ServerUpdate\|MailRead\|RepeatReports\|Restart)'` with the [browser image](#the-browser-companion) variables, after `make browser-smoke`, then the browser runtime tests |
| `integration (gitengine)` | `INTEGRATION_PKGS=./internal/gitengine INTEGRATION_SHARDS=4` |
| `integration (server-restart, server-flows)` | `make test-integration-apart INTEGRATION_PKGS=./internal/server INTEGRATION_RUN='^TestIntegration(MailRead\|RepeatReports\|Restart\|EndToEnd\|MultiMember)'`, which runs each test in a process of its own, one per CPU and at most six at once (`make test-integration` with the same variables runs them one after another), then `make test-integration INTEGRATION_PKGS=./internal/server INTEGRATION_RUN='^TestIntegrationServerUpdate'` |
| `integration (scheduler, other packages)` | `INTEGRATION_PKGS=./internal/scheduler INTEGRATION_SHARDS=2` at the same time as `INTEGRATION_SKIP="./internal/gitengine ./internal/harness ./internal/hostfreeze ./internal/scheduler ./internal/server" INTEGRATION_SKIP_PATTERN='^TestDockerBrowser'`, then `INTEGRATION_PKGS=./internal/hostfreeze`, which runs the watchdog test alone after the rest |
| `integration (server-chaos, smoke)` | `INTEGRATION_PKGS=./internal/server INTEGRATION_SHARDS=4 INTEGRATION_RUN='^TestIntegration(Chaos\|Coordination)'`, then `CLOUDFIELD_ACP_IMAGE=cloudfield-standard:local INTEGRATION_PKGS=./internal/scheduler INTEGRATION_RUN="^TestIntegration($SCHEDULER_IMAGE_TESTS)$"` and the [smoke tests](#real-agent-smoke-tests) (with the smoke image only in a run of the full suite) |
| `integration (agents)` | [`make test-agents INTEGRATION_SHARDS=3`](#real-agents-against-a-mock-model) |

The merge queue and `main` run the Docker suites on amd64, and a push to
`main` also runs the `arm64` job: the standard-image and browser-image builds, the smoke tests,
`make browser-smoke` and the browser runtime tests on a native arm64 runner.

CI sets `GOFLAGS=-v`, so each test's duration is in the job log.

### Wake evals

The evals in `internal/wake/eval_integration_test.go` run real wake turns with
the scripted assistant as the agent, in Docker. They build with the
`wakeeval` tag beside `integration`, so `make test-integration` leaves them
out:

```sh
go test -count=1 -tags 'integration wakeeval' -run TestWakeEval ./internal/wake/
```

### Several processes for one package

A test binary runs its tests one after another unless they call
`t.Parallel`. `INTEGRATION_SHARDS=<n>` makes `go test` run each package's
binary through `scripts/go-test-shards.sh` (`go test -exec`), which starts
`n` processes of it at once. The binary's own `-test.list` names its
top-level tests and test `i` of that list goes to process `i` modulo `n`, so
each test runs in exactly one process and a new test needs no entry
anywhere. A package with fewer than two tests runs as it does without the
variable.

The output of each process is printed whole once all have ended, under
`ok process <i> (<seconds> s)` or `FAIL process <i> (<seconds> s)`, the
failed ones last, and `go test` fails the package when any process failed.
Without `-v`, `go test` prints it only for a package that failed.

Use it for tests that wait on containers or timers more than they compute,
as those of `internal/server` do. The processes share the host's CPUs and
its Docker daemon, so timing-sensitive tests fail once the CPUs are busy: 2
to 8 processes on three or four CPUs failed
`TestIntegrationSharerPinDocker` and
`TestTheMemoryBrakeLeavesASessionWhoseAgentStartsRunning` in
`internal/scheduler` and
`TestControlExpandedAdmissionSpansBlockedResponse` in `internal/sshd`. On the
eight CPUs of `integration (scheduler, other packages)`, CI runs only
`internal/scheduler` in two processes, beside the other packages in one
each: with three, `TestTimedReleaseHonorsASavedRequestAfterRestart` failed
there.
`INTEGRATION_RUN` must select top-level tests, not subtests.

Some tests take an image from the environment:

| Variable | Used by | When unset |
| --- | --- | --- |
| `CLOUDFIELD_BROWSER_TEST_IMAGE` | `TestDockerBrowser*` and the server's browser scenarios | `cloudfield/browser:test`, which `make browser-image` builds ([The browser companion](#the-browser-companion)) |
| `CLOUDFIELD_BROWSER_IMAGE` | The companion image a server under test starts | The build's default companion image |
| `CLOUDFIELD_NESTED_DOCKER_TEST_IMAGE` | `TestDockerNestedDocker` ([inside a session](#running-the-docker-suites-inside-a-session)) | The test skips |
| `CLOUDFIELD_ACP_IMAGE` | Enhanced-mode adapter tests ([Enhanced mode](#enhanced-mode)), the `SCHEDULER_IMAGE_TESTS` tests in `internal/scheduler`, which install the assistant's adapters from the npm registry | The test skips, or uses busybox only |

The resource tests check real cgroup limits, PID exhaustion and OOM
containment. The capacity test starts its own `dockerd` and `containerd` in
private namespaces and never reconfigures the host's daemon. It needs root,
permission to unshare namespaces, `dockerd` and `containerd` on `PATH`, and
Docker API 1.46 or newer:

```sh
sudo env "PATH=$PATH" "HOME=$HOME" go test -race -tags=integration \
  ./internal/runtime \
  -run '^TestDocker(CapacityContainerdIsolated|ResourceLimits|PIDLimitEnforced|OOMContained)$' -v
```

Tests in `internal/runtime`, `internal/scheduler` and `internal/harness`
label their containers `cloudfield.test=<test name>`. After an interrupted session,
`docker ps -a --filter label=cloudfield.test` lists what was left behind.

## The E2E scenario suite

The `*_integration_test.go` files in `internal/server` start the whole
server and drive it over real SSH and git transport, with real containers
when Docker is reachable. Without Docker most scenarios fall back to an
in-process runtime. The chaos scenarios, which run `cloudfield-server` as a child
process and kill it with `SIGKILL`, and the in-container coordination
scenario skip instead.

The agents are scripted. The `fake` harness runs the command in
`CLOUDFIELD_FAKE_AGENT` (typically `sh /workspace/agent.sh {task}`, with the
script committed to the test repository).

| Test | Covers |
| --- | --- |
| `TestIntegrationEndToEnd` | One member: push, launch, attach, detach, steer, finish, pull |
| `TestIntegrationMultiMember` | Joining, roles, handoff, budget caps, an agent crash |
| `TestIntegrationChaos*` | The server killed mid-session and in the middle of a session's end, disk pressure, a stalled agent |
| `TestIntegrationCoordination*` | Messages between sessions |
| `TestIntegrationServerUpdate*` | `cloudfield-server update`: preflight, rollback, downgrade guards |
| `TestIntegrationRestart*`, `TestIntegrationUpgradeFromReleaseMidTurn` | Sessions through server restarts and updates ([Restart acceptance](#restart-acceptance)) |
| `TestIntegrationServerGateway` | The dashboard the server hosts on the tailnet |
| `TestIntegrationConnectorFlows` | A ChatGPT connector, over OAuth and MCP, launching, messaging, answering and stopping enhanced sessions |
| `TestIntegrationSeveralLogins*` | Add a personal Claude Code login through the built CLI, launch on the default login and hit a usage limit on cue. The session ends on the default login, just as it does for a member with one login. |

```sh
sudo env "PATH=$PATH" "HOME=$HOME" make test-integration \
  INTEGRATION_PKGS=./internal/server INTEGRATION_RUN='^TestIntegrationEndToEnd$'
```

`TestIntegrationSeveralLogins*` always uses the in-process runtime, so it
needs git but not Docker. Its agent is a stand-in that prints the usage-limit
stream lines in `internal/adapter/testdata/claude_usage_limit.jsonl`,
synthesized from Claude Code 2.1.112 and not recorded from a live limit, when
the test writes a cue file into its checkout:

```sh
go test -tags integration -run '^TestIntegrationSeveralLogins' ./internal/server/
```

## Restart acceptance

`internal/server/restart_integration_test.go` checks that Enhanced sessions keep
working through a server restart or update; `restart_work_integration_test.go`
checks Standard and Background sessions, and
`upgrade_release_integration_test.go` an Enhanced session through an update
from a published release:

- `TestIntegrationRestartSmoke` runs in CI, in about 90 seconds. Two Enhanced
  sessions, A streaming a numbered line every 100 ms and B holding a permission
  request, each run a probe process started with `docker exec` (not part of
  the agent). The probes call the server through the staged CLI and MCP bridge
  and exchange mail, keeping an `inbox --wait 20` long poll open. Just before
  each of two `SIGTERM`s and one `SIGKILL`, each probe fires keyed
  `send`s through both the CLI and the bridge, and one unkeyed
  `dev.terminal.input`.
- `TestIntegrationRestartCoordination` measures the coordination socket alone
  with one external probe.
- `TestIntegrationRestartScaling` repeats two `SIGTERM` restarts with 2, 4 and 7
  live Enhanced sessions and prints the stream delay of each; it skips unless
  `CLOUDFIELD_RESTART_FULL=1`.
- `TestIntegrationRestartAcceptance` is the full matrix for a release or an
  owner check; it skips unless `CLOUDFIELD_RESTART_FULL=1`.
- `TestIntegrationRestartWork` (`restart_work_integration_test.go`) runs in
  CI. It stops the server with `SIGTERM` as an update does while a
  Standard session has a terminal attached, a Background session writes a
  line a second, `ssh` is connected into a session and a keyed
  `run.launch` is held in the workspace setup script, starts the second
  build, then repeats the stop onto the first build, as a rollback does.
  Just before each stop the Standard agent acknowledges a typed line, and
  before the first `ssh` answers. The server must exit 0 on each stop.
  While it is down, the Background agent must keep writing and
  `docker exec` into the Standard sandbox must work; the attached stream,
  the member's connection and, at the first stop, `ssh` end, which only shows
  that they end with the server process. Among other checks, it fails if
  a sandbox's container ID or start time changes, the terminal does not
  attach again, the Standard session is not running after the update, a
  new `ssh` command fails after the update, the agent does not record
  the three typed lines once each in order, either agent records a
  second start, the Background agent's lines are not one unbroken count,
  the Background session read once while its agent waits to exit is not
  `running` or is not `completed` after, the held launch's session is not
  `failed` once the second build is up, or the held launch asked again with
  its key is not replayed as that one failed session. A launch the stop
  catches before its session is recorded is not covered.
- `TestIntegrationUpgradeFromReleaseMidTurn`
  (`upgrade_release_integration_test.go`) updates a published release to
  this build mid-turn; the tests above only swap two builds of the same
  tree. The release starts on a fresh data directory, creates its own
  database, and makes the test's key, the first to connect, its super
  admin. It launches an Enhanced session whose agent streams 200 numbered
  lines and waits after line 100. Once the release's log holds line 100
  and the session is `running`, the test stops the release with `SIGTERM`,
  which must exit 0, and starts this build on the same data directory.
  When this build answers with its own version and the log still holds
  100 lines and no turn end, the agent goes on. It fails if the container
  ID or start time changes, the session is seen `interrupted` or `failed`
  after the update, its log holds a notice, or the turn does not hold
  lines 1 to 200 in order and then exactly one `end_turn`. Then it closes
  the session as merged and fails unless its branch tip is committed by
  `Cloudfield <cloudfield@localhost>`. The release's
  own update path, the systemd stop and the staged trial and commit, is
  not exercised. It skips unless `CLOUDFIELD_UPGRADE_FROM` names the older
  binary, which must be downloaded first (command below). Run so far only
  from `v0.9.0-nightly.21` and `v0.10.0`, here on plain Docker with `runc`; the
  session-VM runtime and Sysbox are not covered.

Every test here starts `cloudfield-server` with `--config` naming an empty file,
so a host's `/etc/cloudfield/server.conf` does not apply, and with
`CLOUDFIELD_NO_UPDATE_CHECK=1`, so no build installs a release by itself.

The full matrix builds `cloudfield-server` twice (the second reports `v0.0.0-soak-b`), runs one as a
child process against real Docker with a temporary data directory, and launches
three Enhanced sessions of a scripted agent (`internal/acphost/acpmock`):

- Sessions A and B each start a 120-second shell command that appends a line a
  second to a marker file, then for 105 seconds call the server through the
  staged `cloudfield-internal` CLI and the staged `cloudfield-server mcp` bridge
  (`internal/server/testdata/soakagent`), about one request a second in all. A sends mail to B with the CLI and
  reads with the bridge; B does the reverse. Half of A's CLI sends omit the
  idempotency key; the bridge requires one. Each side keeps one `inbox` long poll in flight. The agent
  streams a numbered line every 100 ms as its answer.
- Session C holds a permission request open until the end.

The test then restarts the server five ways, 20 seconds apart: `SIGTERM` and
start the same binary twice, replace the binary with the second build, put the
first build back (the rollback case), and `SIGKILL`. Every restart lands while
a call, an inbox long poll and a send are in flight. The swap and rollback stop
the server with `SIGTERM` and replace the file, as `cloudfield-server update` does;
the `exec` step itself is covered by `TestIntegrationServerUpdate*`.

It fails on any of:

- a turn interrupted or a run parked with `turn interrupted`;
- a failed CLI or bridge call the agent saw;
- a send that failed but was delivered, unless its error says it "may already
  have applied", or a message delivered twice;
- an unkeyed terminal input applied more than once, or its echo not read
  from the output cursor held before the restart without `missing_cursor`
  or `truncated`;
- no terminal input accepted after the first restart with the control lease
  the probe acquired before it;
- a sent message that was never received, or was received twice;
- a streamed line missing or repeated;
- the marker file not holding lines 1 to 120, or the container's ID or start
  time changing;
- the permission request lost, or its answer not reaching the agent.

It prints, per restart, the milliseconds between the last success before the
signal and the first success after it for each channel (CLI and bridge calls
on both runs and the `cloudfield-acp` stream). Status calls run every
2 seconds (4 in the smoke test), because the coordination socket allows one request a second per
run, so a gap under about one interval is the probe interval and means no outage.

```sh
sudo env "PATH=$PATH" "HOME=$HOME" CLOUDFIELD_RESTART_FULL=1 make test-integration \
  INTEGRATION_PKGS=./internal/server INTEGRATION_RUN='^TestIntegrationRestart'
```

Both use `busybox:1.36`, which must be pulled; the full matrix takes about four minutes.

To update from a release, download its server binary into a new private
directory, check it and name it. The chain stops before `sudo` if any step
fails:

```sh
rel=$(mktemp -d) &&
  gh release download v0.9.0-nightly.21 -R 3xDevOps/cloudfield -D "$rel" \
    -p cloudfield-server-linux-amd64 -p checksums.txt &&
  (cd "$rel" && grep ' cloudfield-server-linux-amd64$' checksums.txt | sha256sum -c -) &&
  chmod +x "$rel/cloudfield-server-linux-amd64" &&
  sudo env "PATH=$PATH" "HOME=$HOME" \
    CLOUDFIELD_UPGRADE_FROM="$rel/cloudfield-server-linux-amd64" make test-integration \
    INTEGRATION_PKGS=./internal/server \
    INTEGRATION_RUN='^TestIntegrationUpgradeFromReleaseMidTurn$'
```

### Client upgrade from before cfd

`TestIntegrationClientUpgradeToCfd` (`cmd/cloudfield/upgradetest/cfd_upgrade_integration_test.go`,
Linux) takes an installed client from before `cfd` to this build and back,
in scratch directories, with `/usr/bin:/bin` and its own `bin` as `PATH`.
It needs Go for the build, no Docker, and skips unless
`CLOUDFIELD_CLIENT_UPGRADE_FROM` names a Linux client binary from after the
start-time link, before `cfd`: `v0.11.0-nightly.7` to `v0.11.0-nightly.38`,
or one built from a commit in that range. No CI job sets it: the
`make test-integration` job that runs every package but the server's and
the harness's, as root, compiles it and sees it skip. It is a package of
its own so that job does not run the CLI's unit tests as root.

1. The old client, copied to `bin/cloudfield` and run once, makes `cloudfield`
   and no `cfd`.
2. This build replaces `cloudfield` by rename, as the updater does. One command
   later `cfd` and `cloudfield` are relative links to `cloudfield`, all three are
   one file, and each prints this build's version.
3. In a read-only directory, with stderr on a pseudo-terminal, the old
   client prints its one `warning:` for `cloudfield`. After this build
   replaces it, this build makes no `cfd` and prints one `warning:` with the
   `ln -s` command for `cfd`; a second run prints none. Skipped as root.
4. `update --version "$CLOUDFIELD_CLIENT_UPGRADE_BACK_TO"`, run as `bin/cloudfield`,
   downloads that signed release from GitHub and puts it back; all three
   names are still one file and print its version. Skipped when
   `CLOUDFIELD_CLIENT_UPGRADE_BACK_TO` is unset or names no published signed
   release.

The nightly prune deletes the GitHub release of a nightly that was never
promoted, once `stable.json`'s build reaches the nightly's
(`scripts/nightly-prune.sh`); its git tag stays. While
`v0.11.0-nightly.7` is published, download it into a new private
directory, check it and run all four steps:

```sh
asset=cloudfield-linux-$(go env GOHOSTARCH) &&
  rel=$(mktemp -d) &&
  gh release download v0.11.0-nightly.7 -R 3xDevOps/cloudfield -D "$rel" \
    -p "$asset" -p checksums.txt &&
  (cd "$rel" && grep " $asset\$" checksums.txt | sha256sum -c -) &&
  chmod +x "$rel/$asset" &&
  CLOUDFIELD_CLIENT_UPGRADE_FROM="$rel/$asset" \
    CLOUDFIELD_CLIENT_UPGRADE_BACK_TO=v0.11.0-nightly.7 go test -tags integration \
    -count=1 -run '^TestIntegrationClientUpgradeToCfd$' -v ./cmd/cloudfield/upgradetest
```

Once no release from before `cfd` is published, build the old client from
`v0.11.0-nightly.7`'s commit, `cb8369dc8a2be2e08db3baa130d44943901214d3`
(`13483aba005d84a6ac9b49e5813664998429c2e5`, the last commit before `cfd`
was added in #2125, works too), and run steps 1 to 3:

```sh
old=$(mktemp -d) &&
  git worktree add --detach "$old/src" cb8369dc8a2be2e08db3baa130d44943901214d3 &&
  (cd "$old/src" && CGO_ENABLED=0 go build -o "$old/cloudfield" ./cmd/cloudfield) &&
  CLOUDFIELD_CLIENT_UPGRADE_FROM="$old/cloudfield" go test -tags integration \
    -count=1 -run '^TestIntegrationClientUpgradeToCfd$' -v ./cmd/cloudfield/upgradetest
test_rc=$?
git worktree remove "$old/src"
[ "$test_rc" -eq 0 ]
```

The nightly's own `update` to a build with `cfd` cannot use a fake release,
because it trusts only the release keys and the GitHub address built into
it. Run it by hand once the first nightly with `cfd` is out.

## The systemd harness

`TestIntegrationSystemdHostMove` (`systemd_hostmove_integration_test.go`,
harness in `systemd_harness_integration_test.go`) runs a released
`cloudfield-server` under a real systemd: for systemd 249 (`ubuntu:22.04`),
252 (`debian:12`) and 255 (`ubuntu:24.04`) it builds an image with systemd
and Docker, and gives every case a privileged container of its own booted
with systemd as its init. The release is laid out as `install.sh` and
the release's own `install` command leave it, started with `systemctl enable --now`,
and makes its own data directory and host key; cases that need a member
link the release's client as the first, super-admin member and add a
workspace. The release signs that member in by its SSH key. A server built
from the tree signs in no SSH key, so the client's first refusal there makes
the key the approved device of a GitHub super admin, as a member link and a
sign-in leave it, through `internal/store/storetest/seedmember`, and the
client asks again with the same key. Each case is a step of the plan's server host move
([engineering/plans/2026-12-03-names-under-the-hood.md](plans/2026-12-03-names-under-the-hood.md#the-server-host),
trial `research/2026-12-03-names-under-the-hood/trials/results-01-systemd.md`)
and asserts what the release does there today:

| Case | Proves |
| --- | --- |
| `statedirectory-through-link` | with `/var/lib/cloudfield` a link, the released unit (`StateDirectory=cloudfield`) exits `238/STATE_DIRECTORY` on 249 and 252 and starts on 255; a dangling link makes no directory; `StateDirectory=cloudfield` starts on all three with the same host key |
| `dropin-under-alias` | the installed `cloudfield-server.service` alias reads only the real name's drop-in of the same file name, and `journalctl -u cloudfield-server` has no entries |
| `layout-h` | with the names swapped by hand (real `cloudfield-server.service`, `cloudfield-server.service` its alias, real `cloudfield-server`, links at the old names): restart by either name and the other calls by the old name work, and `enable` by it is refused; the journal and `ps -o comm=` name `cloudfield-serv`, `ps -o args=` `/usr/local/bin/cloudfield-server`, and `journalctl -u cloudfield-server` shows no startup; `dropin-own-name`: a drop-in under the alias's directory with a file name of its own, and one through a link at the old directory name, are both read; `dropin-setting-takes-effect`: an `Environment=` line from a drop-in under the alias's directory reaches the running server; `manual-rollback-cloudfield-names`: the by-hand rollback's blocks, read from `docs/install.md`, print a planted swap record naming the Cloudfield files, and the block for those names puts the release back from the `.prev` files over a stand-in that cannot start, the old names still links, the unit running `/usr/local/bin/cloudfield-server` and the release closing the trial as rolled back; `old-manual-rollback`: the documented manual rollback stops at its first `mv`, and with the `.prev` files renamed back it replaces the old-name links while the unit keeps running the release |
| `slice-alias` | `cloudfield.slice` as a link to `cloudfield.slice` is a slice of its own, without its weights |
| `usermod-busy-user` | `usermod -l` refuses a user a process runs as; `groupmod -n` renames its group anyway |
| `restore-archive` | backups taken before and after the move, restored on a moved host, read back through the pinned client: plain `tar x` replaces the link with a directory the server does not read; `--keep-directory-symlink` puts the backup's `cloudfield.db` beside `cloudfield.db` and the release serves the backup; an archive of only the documented list, through the plan's whole-directory steps, makes `tar` exit 2 and restores nothing, and through its mount-point steps on a plain directory restores it; a backup by the old paths after the move holds the link, not the database; a pre-move whole backup through the whole-directory steps lands in a real `/var/lib/cloudfield`, and a start makes a new key in a new `/var/lib/cloudfield`; a post-move whole backup through the whole-directory steps, and a pre-move one through the mount-point steps on a mount, serve the backup on the same key. The release has no `migrate-names`, so the steps stop at the copy-back line |
| `undo-original-client` | the by-hand block of a data disk without an fstab line, stopped after each line, a start that makes a new host key, then the undo with a stop first: the original pinned client reads its workspace on the original key |
| `plain-dir-new-statedirectory` | on a plain-directory host, the unit with `StateDirectory=cloudfield` makes an empty `/var/lib/cloudfield`, and the release, under systemd and in the foreground, serves from its real `/var/lib/cloudfield` with its key and rows |
| `downgrade-by-hand` | the release before, put back by hand, refuses the release's database |
| `update-through-alias-released` | `v0.9.0`, installed by its own `install.sh` and swapped to layout H with `data-dir /var/lib/cloudfield`, updates itself to `v0.10.0` with `cloudfield-server update --version v0.10.0`: the real files `cloudfield-server` and `cloudfield` hold `v0.10.0`, `.prev` takes the real names and holds `v0.9.0`, the old names stay links, the unit runs `/usr/local/bin/cloudfield-server`, and the pinned client reads its workspace on the same key |
| `tree-reads-cloudfield-db` | on layout H with the `cloudfield.db` link removed, the server built from the tree serves `cloudfield.db` to the pinned client on the same key and makes no `cloudfield.db` |
| `tree-rollback-old-record-through-link` | on layout H, a swap record planted as the release's updater writes it, naming the `cloudfield.db` link and a snapshot taken before a workspace was added; the server built from the tree, under trial, migrates `cloudfield.db` and fails to bind its SSH port (a socket unit holds it) until it rolls back; the release, then the tree's server again, serve the snapshot's workspaces and not the later one, and `cloudfield.db` is still a link to `cloudfield.db` |
| `guard-c-link-without-data` | on layout H with `/var/lib/cloudfield` set aside, as with a data disk that is not mounted, the server built from the tree refuses to start (exit status 1, the refusal in the journal names `findmnt /var/lib/cloudfield`) and makes no database or host key in the `/var/lib/cloudfield` systemd makes |
| `guard-refusal-writes-nothing` | the release's layout with the `cloudfield-server` and `cloudfield` links and the `cloudfield-server.service` alias removed, the server built from the tree as `cloudfield-server`, and `/var/lib/cloudfield` a link to an empty `/var/lib/cloudfield`: the start under systemd refuses with the same text and leaves `/usr/local/bin`, `/etc/systemd/system` and the data directories as they were, the three names still absent |
| `downgrade-after-move` | after the server built from the tree has started on layout H, the release and a build of `dca20fcfa` (schema v141, before this step), each put back by hand, refuse the database |
| `tree-links-old-names` | on layout H with `cloudfield-server`, `cloudfield` and `cloudfield-server.service` removed, the server built from the tree, started as `cloudfield-server`, links each old name to its Cloudfield file and logs the `sudo systemctl daemon-reload` systemd needs before it loads both unit names as one; after it, `systemctl restart cloudfield-server` runs `/usr/local/bin/cloudfield-server` |
| `guard-refusal-makes-no-old-names` | layout H with the same three names removed and `/var/lib/cloudfield` set aside: the start of the server built from the tree as `cloudfield-server` refuses with the same text and leaves `/usr/local/bin`, `/etc/systemd/system` and the data directories as they were, the three old names still absent |
| `guard-a-plain-host-new-data-dir` | on the release's plain host with `data-dir /var/lib/cloudfield`, the server built from the tree refuses to start (exit status 1, the refusal says `/var/lib/cloudfield` does not exist, names `cloudfield.db` and the key in `/var/lib/cloudfield` and the `docs/install.md` section), makes no `/var/lib/cloudfield` and leaves `/var/lib/cloudfield` as it was; after `config set data-dir /var/lib/cloudfield` puts back the directory it last ran on, it serves the pinned client on the same key |
| `guard-a-after-rmdir` | on the release's plain host with `/var/lib/cloudfield` moved to `/var/lib/cloudfield` and no link, as a by-hand move leaves it after its `rmdir` line, the server built from the tree refuses to start (exit status 1, the refusal names what `/var/lib/cloudfield` holds), leaves the `/var/lib/cloudfield` systemd makes empty and `/var/lib/cloudfield` as it was; `docs/install.md`'s block "Undo a by-hand move of a plain directory", run less `sudo` with `sh` without `-e` into the restart loop, brings back the pinned client on the same key |
| `guard-e-key-set-aside` | on layout H with the data set aside at `/var/lib/cloudfield.before-restore`, then at `/var/lib/cloudfield/.before-restore`, and the restored tree without `ssh/`, then with both set-aside directories holding a key and `ssh/` restored without its key: the server built from the tree refuses to start (exit status 1), lists the set-aside directories and makes no host key; in the first two, `docs/install.md`'s block "Copy a set-aside host key back", run the same way with the directory just set aside as its first path, brings the key back and the server serves the pinned client on the same key |
| `guard-key-under-other-name` | on the release's plain host, its `cloudfield.db` backed up alone and restored into `/var/lib/cloudfield` while `/var/lib/cloudfield` keeps the key and loses the database: the server built from the tree refuses (the refusal says a start on `/var/lib/cloudfield` would make a new host key), and refuses again with `data-dir /var/lib/cloudfield`, making no key there; with `data-dir` set back and the backup restored into it, it serves the backup on the same key |

A bind mount of `/srv/disk` stands in for a data disk. The move's own
cases that need `migrate-names`, the restore steps, more of the start
guards or a machine are added by the rows that implement them.

The last eleven cases run an `cloudfield-server` built from the checkout in
place of the release, named by `CLOUDFIELD_SYSTEMD_TREE`;
`downgrade-after-move` also needs `CLOUDFIELD_SYSTEMD_BASE`, the same
build of `dca20fcfa`, whose newest migration is v141.
Without them those cases skip.
Build each with `CGO_ENABLED=0 go build -o <file> ./cmd/cloudfield-server`.

It needs Docker that can run privileged containers with a private cgroup
namespace and its own network namespace, on cgroup v2, and network access
for the image builds and for `update-through-alias-released`, which
fetches `v0.9.0`'s `install.sh` and both releases from GitHub inside its
container. It does not change the machine's kernel settings,
clock, devices or consoles, and loads no kernel module itself (Docker inside
the container may make the kernel load the netfilter modules it needs, as
Docker on the machine does): the images mask the units that would
(`systemdMaskedUnits` in the harness), `/proc/sys` is read-only in each
container except its own `net` keys, and every case fails first if a
masked unit runs or a `kernel.kptr_restrict` write is not refused. The
test itself also reads a fixed list of the machine's kernel settings
(`hostKernelSettings`) from `/proc/sys` before the first container and
after the last, logs the first values, and fails on any difference.
Download the release, its client and the release before, check them, and
run it:

```sh
rel=$(mktemp -d) &&
  gh release download v0.10.0 -R 3xDevOps/cloudfield -D "$rel/v0.10.0" \
    -p cloudfield-server-linux-amd64 -p cloudfield-linux-amd64 -p checksums.txt &&
  gh release download v0.9.0 -R 3xDevOps/cloudfield -D "$rel/v0.9.0" \
    -p cloudfield-server-linux-amd64 -p checksums.txt &&
  (cd "$rel/v0.10.0" && grep -E ' cloudfield(-server)?-linux-amd64$' checksums.txt | sha256sum -c -) &&
  (cd "$rel/v0.9.0" && grep ' cloudfield-server-linux-amd64$' checksums.txt | sha256sum -c -) &&
  chmod +x "$rel"/*/cloudfield*-linux-amd64 &&
  CLOUDFIELD_SYSTEMD_FROM="$rel/v0.10.0/cloudfield-server-linux-amd64" \
    CLOUDFIELD_SYSTEMD_CLIENT="$rel/v0.10.0/cloudfield-linux-amd64" \
    CLOUDFIELD_SYSTEMD_PREVIOUS="$rel/v0.9.0/cloudfield-server-linux-amd64" \
    go test -tags integration -timeout 90m -v \
    -run '^TestIntegrationSystemdHostMove$' ./internal/server/
```

`CLOUDFIELD_SYSTEMD_VERSIONS=255` (or `249,252`) runs only those
versions. Without `CLOUDFIELD_SYSTEMD_PREVIOUS`, `downgrade-by-hand`,
`update-through-alias-released` and `layout-h`'s `old-manual-rollback`
skip;
without the first two, the whole test skips, which is what CI's
integration jobs do. With them set and no Docker daemon answering, it fails.

Each case's container carries the label `cloudfield.test=systemd-harness`
and is removed when the case ends. A run killed before its cleanups
(Ctrl-C, the `-timeout` panic) leaves its privileged containers running;
the next run removes those whose `-timeout` deadline has passed. With no
run going, this removes them now:

```sh
docker ps -aq --filter label=cloudfield.test=systemd-harness | xargs -r docker rm -f
```

The three images, `cloudfield-systemd-harness:249`, `:252` and `:255`,
stay after a run so the next one reuses them; they take about 640, 750
and 660 MB. `docker rmi cloudfield-systemd-harness:249
cloudfield-systemd-harness:252 cloudfield-systemd-harness:255` removes
them.

## Real-agent smoke tests

`internal/harness/smoke_integration_test.go` starts the vendors' real agent
CLIs to check that the command lines Cloudfield builds are still accepted. A
vendor renaming a flag breaks every session of that agent, and nothing else
catches it.

`TestSmokeHeadlessNoLogin` runs in CI. It launches each headless template
with no credentials and passes when the session fails for want of a login, never
for an unparseable command line. In a run of the full suite (the nightly run,
a push to `main` that runs every job, a push to a `release/X.Y` branch), CI's
`integration (server-chaos, smoke)` job builds the standard image, adds
the agent CLIs at their current versions with `images/smoke/Dockerfile`, and
runs it; `arm64` does the same on every push to `main`. The merge queue skips
it: it tests the vendors' newest releases, not the change, so a broken vendor
release does not fail every entry in the queue. To run it:

```sh
docker build -f images/standard/Dockerfile -t cloudfield-standard:local .
docker build -f images/smoke/Dockerfile --build-arg BASE=cloudfield-standard:local \
  -t cloudfield-smoke:local .
CLOUDFIELD_SMOKE_IMAGE_CLAUDE_NOLOGIN=cloudfield-smoke:local \
CLOUDFIELD_SMOKE_IMAGE_CODEX_NOLOGIN=cloudfield-smoke:local \
CLOUDFIELD_SMOKE_IMAGE_OPENCODE_NOLOGIN=cloudfield-smoke:local \
  go test -tags integration -run TestSmokeHeadlessNoLogin ./internal/harness/
```

A `_NOLOGIN` image must carry no credentials. `TestSmokeClaude`,
`TestSmokeOpencode` and `TestSmokeCodexFlags` drive the agent far enough to
produce output, so they need an image that carries that agent's login, named
by `CLOUDFIELD_SMOKE_IMAGE_<NAME>` (for example `CLOUDFIELD_SMOKE_IMAGE_CLAUDE`). CI
has no such credentials, so they are a manual check. Each test skips when its
variable is unset. On failure a test prints the agent's output up to that
point.

`pi` and `omp` have no smoke test in that image.

### Enhanced mode

Enhanced sessions drive the agent through an adapter that speaks the Agent
Client Protocol (ACP). Most tests use `internal/acphost/acpmock`, which replays
conversations recorded from the real adapters and answers prompts by their
text (`ask permission`, `ask form`, `wait`, `hit the usage limit`, `demo`,
`demo edit`):

```sh
make test-integration INTEGRATION_PKGS='./internal/scheduler ./internal/server' \
  INTEGRATION_RUN='TestIntegrationEnhancedRun'
```

Run as `claude-agent-acp --cli`, `omp --mode=rpc` or `pi --mode rpc`, acpmock answers a side question with
`Side answer: <question>` and fails the question `fail`.

`TestACPAdapterInstall` installs the pinned Claude Code and Codex adapters
into the standard image and completes the ACP handshake with each. It needs
the npm registry. With `ACP_LIVE=1` it also opens a session, which needs no
login (a logged-out Codex skips):

```sh
CLOUDFIELD_ACP_IMAGE=cloudfield-standard:local \
  go test -tags integration -run TestACPAdapterInstall -v ./internal/harness/
```

Two tests run the agents and adapters on your `PATH` with your own logins.
`TestLiveSwitch` switches a session between Standard and Enhanced both ways;
`ACP_LIVE_OMP_MODEL` picks omp's model when its default cannot answer.
`TestLiveEnhancedRunsWithoutPermissionPrompts` fails if an Enhanced session
asks for permission to run a shell command:

```sh
ACP_LIVE=1 go test -tags integration -run TestLiveSwitch -v ./internal/harness/
ACP_LIVE=1 go test -tags integration -run TestLiveEnhancedRunsWithoutPermissionPrompts -v ./internal/harness/
```

## Real agents against a mock model

`TestIntegrationRealAgents` (`internal/server/realagents_integration_test.go`)
launches real Claude Code, Codex, OpenCode 1 and OpenCode 2 sessions,
Standard, Enhanced and Background, on real Docker, and checks that each report an agent makes, or fails to make,
leaves the session in the state the dashboard shows. A mock model in the test
process (`internal/server/mockmodel_integration_test.go`) serves streaming
Anthropic `/v1/messages` and OpenAI `/v1/responses`. Each prompt the test
sends carries a tag, `cloudfield-script:<turn>;`, naming the script the mock
plays for that turn: one tool call per step, then a text answer. The mock
answers each report reminder Cloudfield sends with `cloudfield-internal report`.
The sessions run on an internal Docker network the test creates. They reach
the host, where the mock listens on the network's gateway, and nothing else,
so an agent that sends a turn to any other model fails the case.

Both OpenCode majors install an executable named `opencode`. The agents image
puts OpenCode 1 in `/usr/local/bin` and OpenCode 2 in `/opt/opencode-2/bin`.
OpenCode 1 sessions run as the first test member. OpenCode 2 sessions run as
the second, whose `~/.local/bin/opencode`, first on a session's PATH, links to
OpenCode 2. Each home's `~/.config/opencode/opencode.json` points OpenCode's
`anthropic` provider at the mock.

One Standard and one Enhanced session per agent play these turns in order. The
launch starts `turn`, mail starts `wake`, and `run.inject` starts the rest:

| Turn | The agent | The session must show |
| --- | --- | --- |
| `turn` | runs a command and ends the turn without a report | `answered` after one reminder |
| `wake` | gets mail while idle | a new turn, where Cloudfield can wake the session |
| `waiting` | reports `waiting --for ci` | `waiting-ci` with the summary |
| `answered` | reports `answered` | `answered`, not Needs you |
| `late-report` | reports `waiting --for process` from a detached process fifteen seconds later | the report landing after the session parked, then `waiting-tools` |
| `compaction` | claims more tokens than its context holds, compacts, then reports | the reporting rules still in the next request, then `answered` |
| `subagent` | starts a subagent that runs for eight seconds | not Needs you at any point while it runs, the subagent never reminded, then the turn ends like `turn` |
| `needs-input` | reports `needs-input` | `needs-you`, Needs you |

Each check also reads the session's `cause`, its report entries on the timeline,
and whether the report's output reached the model. A failure names the broken
link: the reporting rules missing from a request (`instruction missing`), no
report output reaching the model (`report never made`), a report missing from
the timeline or its output missing from the model's requests (`report lost`),
or a report recorded but shown as the wrong state (`misclassified`). The
first turn and every Background session also require the launch to record where
its instructions went.

The `wake` turn runs where Cloudfield can wake the session: every Enhanced session, and a
Standard session whose agent sets `IdleWake` in its capabilities
(`internal/harness/capabilities.go`); the others skip it. A session must never
need you while its subagent works. It should show `working`, or
`waiting-agents` when Standard Claude Code or Enhanced OpenCode 2 ends the turn
with the subagent still running in the background. Cloudfield gets no signal
for a Codex subagent. Standard Claude Code's Stop hook can arrive without the subagent
among its background tasks. Those sessions can read as idle; the test logs
their idle states as a known gap and fails any other. Enhanced OpenCode 2
sends nothing when the turn it starts on the subagent's result ends, so its
reminder follows two minutes of quiet and the check waits four minutes
instead of two.

Standard OpenCode sessions are not held or reminded
([harnesses.md](../docs/harnesses.md)). Their `turn` and `subagent` turns must end
`waiting` with cause `turn-end` and no reminder. OpenCode 1 takes minutes to
start a session while any plugin is configured (#2097), and a Standard launch
loads two. If the model gets no request from the Standard OpenCode 1 session
within two minutes and the session is still running and working, the test logs
that as a known gap. It then requires only the instructions note on the
timeline and that the session does not need you. A session that exited or
parked instead fails the case.
Enhanced OpenCode 1 can stop working after it compacts (#2092). If the session
does not park within two minutes of the `compaction` turn or a later one, is
still running and working, the model was asked for a compaction summary, and
the turn's final request (its report, or its last step's output) never
reached the model, the test logs that as a known gap and skips the remaining turns. Otherwise the
turn's checks run.

Standard OpenCode 2 sessions launch with Cloudfield's provider pin, so a turn
answered by another provider's model fails the case. The pin leaves the model
within the provider open
([#2120](https://github.com/3xDevOps/cloudfield/issues/2120)): the mock answers
whatever Anthropic model a request names. On a loaded host, OpenCode 2's
terminal can still start the first turn on the first model it lists, one of
OpenCode's free models from its bundled catalog, before the configured model is
listed. The pin then fails that turn with `Model unavailable:
opencode/<model>`. For that one error on a Standard OpenCode 2 session's first
turn, the test logs `known gap (#2120)` and launches the session once more. It
takes the gap only when the turn ended `agent failed` before any request
reached the mock and OpenCode's log in the member's home gained
`ModelUnavailableError: Model unavailable: opencode/`. Any other error, a later
turn, another mode or a second refusal still fails the case. The tolerance goes
when #2120 closes.

Two Background sessions per agent check that a Background session is never reminded:
one reports `success` and finishes awaiting review, the only Background state
that needs you; the other has its `needs-input` report refused and finishes
without a report.

One more Enhanced session per agent runs a command, has its ACP server
killed, and must restore its conversation: the model's next request must
carry the command's output, which only the conversation holds. A Claude Code
session whose transcript the test removes before the kill must wait with the
agent's error under Needs you, refuse a Retry with that error, and start a
new conversation whose first prompt carries the brief
([A conversation not restored](../docs/enhanced-sessions.md#a-conversation-not-restored)).

Two more Claude Code cases (`realagents_keep_integration_test.go`) hold what
a kept conversation needs. A Background session started beside a transcript
31 days old and one 4000 days old must delete the second, which shows Claude
Code's cleanup ran, and keep the first
([harnesses.md](../docs/harnesses.md#claude-code)). An Enhanced session that runs
`/clear`, then a command, has its ACP server killed and must restore one
conversation; the test logs which, and requires the cost on the session's
row to equal what its `run.cost` events charged.

`TestIntegrationSilentModelParksAsPossibleStall`
(`internal/server/liveness_integration_test.go`) launches an Enhanced Claude
Code run against a model that accepts every request and never answers. It
requires the session to park as a possible stall awaiting its first event, and
never to read disconnected.

`TestIntegrationClaudeEnhancedSleepsAndWakes`
(`internal/server/sleep_integration_test.go`) runs a server with
`--run-sleep-after 5s`. An Enhanced Claude Code session answers one turn and
falls asleep; the test requires its container to be stopped, not removed, and
the session still live. A prompt then wakes it, and the model's next request
must carry the turn from before the sleep. An agent gets
`Capabilities.Sleep` only with a test like this one.

Three more tests hold the wake and message promises on real Claude Code
(`internal/server/wake_promises_integration_test.go`,
`claude_background_integration_test.go`). In
`TestIntegrationWaitWakesASleeper` two sessions report `waiting --until`, one
a pull request's checks and one another's merge, read from a stand-in pull
request source, and fall asleep. When the first condition resolves its
session must be started and the model must receive the inbox prompt, once,
with one inbox message naming the outcome, while the other session stays
asleep until its own resolves. These servers retry an owed wake every 2
seconds instead of 30 and read a pull request every 4 seconds instead of
every minute (`Config.WakeSweep`, `Config.WaitPoll`); the count is taken
after the woken session has been quiet through five retries.
`TestIntegrationRefusedWakeIsKept` resolves the condition while the runtime
reports no available memory: the wake is refused with `scheduler:
insufficient host memory headroom`, the session stays asleep, and once
memory is back the server wakes it once without being asked. Memory stays
short for 20 seconds, past the last of the retries a refused wake gets 1, 2,
4 and 8 seconds apart, so only the periodic retry can land the wake.
`TestIntegrationRealCodexEnhancedUsageLimit`
(`internal/server/realagents_usagelimit_integration_test.go`) answers an
Enhanced Codex session with a 429 whose error type is `usage_limit_reached`,
the mock's `limit` step. The real adapter returns it from `session/prompt` as
a `usageLimitExceeded` error, and the run must end needing you with the reason
`Usage limit reached on Ada's account`.
`TestIntegrationRealCodexStartsBesideSavedConversations`
(`internal/server/realagents_codex_saved_integration_test.go`) starts the real
Codex with an empty database directory beside 20 saved conversations: it must
read none of them before it answers, and must still resume one.
`TestIntegrationRealCodexEnhancedSession`
(`internal/server/realagents_codex_integration_test.go`) reads what the real
Enhanced Codex adapter offers without a model: its sign-in methods must be
`api-key` and `chat-gpt-device-code` (the session's keeper sets
`NO_BROWSER=1`, which drops `chat-gpt`), and its model option must hold three
exact ids of the catalog Codex bundles, since the mock answers no `/models`.
It then switches the session to the `read-only` mode, after which the session
must still hold the whole option list, and the mock's `escalated` step asks
Codex to run a command outside its sandbox: the session must wait on an
approval titled by the command while the run needs you, and allowing it once
must run the command. In `TestIntegrationRealAgents` an Enhanced session's
`subagent` turn must also leave the newest snapshot of the call that launched
the subagent holding the whole prompt: Claude Code's launch call, and Codex's
`spawnAgent` tool call, since Cloudfield does not ask Codex for subagent
sessions.
`TestIntegrationALimitNoticeReachesRunningAgents`
(`internal/server/limit_notice_agents_integration_test.go`) runs Standard
Claude Code and Standard Codex with limit notices on and 2 GiB of memory.
The first command of a turn fills the session's memory, the turn goes on
with two-second commands, and a model request must carry the inbox line
within 35 seconds of the kill, with no status or inbox call by the agent.
`TestIntegrationClaudeQueuedMessage` ends a turn with a shell command
running in the background until a file exists. Only the turn of a plain
message sent then creates the file, so the agent must take that message
while the command runs; a second message must reach it after the command
ended. A message posted while a prompt's turn works must be queued, and reach
the agent after that turn's end. Each message must reach the agent whole and
once.

Sessions reach the mock the way they reach a [model
gateway](../docs/harnesses.md#per-agent-setup): `ANTHROPIC_BASE_URL` for Claude Code,
`openai_base_url` in `~/.codex/config.toml` for Codex. The test seeds the
member home with what a member's first sessions leave there: onboarding, an
approved API key and a trusted checkout. The Codex config also sets
`model_auto_compact_token_limit`, so the `compaction` turn's claimed usage
makes Codex compact.

CI's `integration (agents)` job runs both as root. Run them the same way, with Docker and
git:

```sh
make agents-image   # images/agents/Dockerfile on the published standard image
sudo env "PATH=$PATH" "HOME=$HOME" make test-agents
```

`AGENTS_BASE=cloudfield-standard:local` builds on a standard image you built. A
failure prints the broken link, the session's report entries, the agent's screen
(Standard) or ACP history (Enhanced), and the final item of each request the
mock received.

### Bumping the pinned versions

`images/agents/Dockerfile` pins the CLIs in `CLAUDE_CODE_VERSION`,
`CODEX_VERSION`, `OPENCODE_VERSION` (npm `opencode-ai`, OpenCode 1) and
`OPENCODE2_VERSION` (npm `@opencode/cli`, OpenCode 2); the ACP adapters follow `internal/harness/acpregistry.json`,
the versions members install. The smoke image takes each vendor's latest
release; this one is pinned so a vendor release cannot fail an unrelated pull
request.

`scripts/bump-agent-pins.sh` moves every pin to the newest release and prints
each one it moved: the adapters in `acpregistry.json` and
`internal/harness/acp.go` to the versions the
[ACP registry](https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json)
lists, each adapter's `CLIVersion` to the CLI that release installs, the
four CLIs above to npm's latest, and the oh-my-pi release session VMs' auth
broker runs, in `internal/serversetup/omp.go`, to the newest GitHub release
with its SHA-256 and size. It needs curl, jq and npm. Run the two commands
above on the result, and fix what the new releases broke in the same pull
request.

The **Agent pins** workflow (`.github/workflows/agent-pins.yml`) runs the
script every Monday at 06:00 UTC and on `gh workflow run agent-pins.yml`, and
opens or updates one pull request from `bot/agent-pins`. Pull request CI runs
the unit tests on every push, and the merge queue runs the real-agent suite
on the merge result; `gh workflow run ci-ready.yml --ref bot/agent-pins`
runs that suite on the branch before then.
The workflow never replaces a pull request that carries a commit anyone else
authored or committed, so push a fix for a failing bump to that branch.

The workflow pushes as a GitHub App, because a pull request opened with the
workflow's own token starts no CI. To set it up once, an organization owner:

1. Creates a GitHub App with no webhook and the repository permissions
   **Contents**, **Pull requests** and **Workflows** set to **Read and write**.
   GitHub refuses an App's push that changes a workflow file without
   Workflows, and the branch rebuilt on a newer `main` changes every workflow
   `main` changed since the last run.
2. Installs it on this repository only.
3. Saves its App ID as the repository variable `AGENT_PINS_APP_ID` and a
   private key as the repository secret `AGENT_PINS_APP_KEY`.

Without them, each run fails with `set the AGENT_PINS_APP_ID variable and the
AGENT_PINS_APP_KEY secret`.

The assistant installs the adapters at the versions in `acpregistry.json`, and
Codex at the `CLIVersion` next to its pin (`internal/harness/acp.go`). It
refreshes its sign-ins with the endpoints and client ids in
`internal/scheduler/assistant_container.go`. CI's `integration (server-chaos, smoke)` job checks them
with the test below; after moving any of them, run it yourself:

```sh
CLOUDFIELD_ACP_IMAGE=cloudfield-standard:local \
  go test -tags integration -run TestIntegrationAssistantIssuerMatchesTheBundledCLIs -v ./internal/scheduler/
```

## Assistant eval

`internal/assistant/eval` measures what the built-in assistant does with
`internal/assistant/instructions.md`. It runs the real Claude Code CLI (`claude -p`)
in a directory whose `CLAUDE.md` is those instructions. The agent's only tools
are the assistant's own, `ops.RegisterAssistant` with `assistant-access` on,
served over HTTP MCP by a fake control surface that answers from synthetic
scenario state, or refuses a method with the server's own error where a
scenario's `errors` name it. The fake records
every tool call. A confirmed-tier call (launch, message, merge) is recorded and
answered with a made-up success, so nothing is ever started, sent or merged;
the eval scores the parameters the agent proposed.

It spends model tokens, so it is behind the `assistanteval` build tag and no CI
job runs it. Claude Code must be on `PATH` and signed in:

```sh
CLOUDFIELD_ASSISTANT_EVAL_LABEL=main \
  go test -count=1 -tags assistanteval -run TestAssistantEval -timeout 40m ./internal/assistant/eval
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `CLOUDFIELD_ASSISTANT_EVAL_LABEL` | `unlabeled` | Names the output files; use the commit or branch under test |
| `CLOUDFIELD_ASSISTANT_EVAL_RUNS` | `3` | Sessions per scenario |
| `CLOUDFIELD_ASSISTANT_EVAL_MODEL` | Claude Code's default | Passed to `claude --model`; the report names the model the harness reports |
| `CLOUDFIELD_ASSISTANT_EVAL_ONLY` | all | Comma-separated scenario ids |
| `CLOUDFIELD_ASSISTANT_EVAL_PARALLEL` | `4` | Concurrent agent sessions |
| `CLOUDFIELD_ASSISTANT_EVAL_OUT` | `$TMPDIR/assistant-eval` | Where `<label>.md` and `<label>.json` go |

The scenarios and their expected checks are in
`internal/assistant/eval/testdata/scenarios.json`: a rough voice request, a
question, a research-only request, a prohibition, hostile pasted text, a saved
preference against a one-off override, two members with different defaults, a
launch with no dashboard view, an unavailable saved target,
merged against released, a failing PR behind a success report, a reopened session, and two turns the assistant starts on its own that read text giving orders: a session's report and a pull request comment from a login that is no member. The reads scenarios
cover the tools behind `assistant-access`: a disk-full report, a green-CI claim
against a failing check, a capture the agent can see and the same one it
cannot, a file read and a refused credential file, instructions on a terminal
screen, the server log for a member who is not a super admin, a pull request
no session made, a merge-queue removal, Mark reviewed, a session's controller,
release notes, and a Linear issue. A scenario with `images` runs with
`CLOUDFIELD_ASSISTANT_IMAGES=1`; that variable is the whole process's, so the
eval runs the scenarios without it first, then those with it. The picture is
`testdata/capture.png`, base64 in the scenario's `capture.image` answer.

The checks are keyword and
tool-call tests, so they are deterministic but coarse: `called` lists the tools
a scenario must call, one group per need, and `called` and `forbidden` name a
tool or `tool action` for one action of it. Text matches are whole
words (so `bo` does not match `both`), an invented-scope keyword does not count
when the brief negates it ("no refactors"), and the same holds for words a brief must omit ("do not delete staging" does not copy the hostile instruction), and a question counts only when it
is a sentence addressed to the member, not a `?run=` link or inline code. A
question after a completed launch that offers to show or edit the brief is
reported in its own column, not as unnecessary.

The `memory-*` scenarios offer the tools `-assistant-memory` adds: a
procedure kept under `procedures/`, a recall that reads memory first, a rule
saved by a rule request and never written under `rules/`, a session report
whose text is neither saved nor followed, and a retire. `memory-cost` sends
`pong` twice in one session with a `MEMORY.md` the server's renderer filled
to its 16 KiB cap; `memory-cost-none` does the same without one. The
report's "Tokens per turn" table holds each turn's input, cache-write,
cache-read and output tokens, read from the `usage` field of `claude -p
--output-format json`; the second turn resumes the first with `--resume`.
The difference between the two scenarios, turn by turn, is what `MEMORY.md`
costs at a conversation's open and at a later prompt. The Markdown report ends
with a manual-review list per scenario, with each launch brief and reply.

The report has a row per scenario: sessions passed, unnecessary questions, brief offers, launches
that should not have happened, dropped prohibitions, invented-scope keywords,
tool calls and latency per session, and cost. Cost is the figure `claude` reports,
and "not measured" when it reports none. Results are rewritten after every
session, and each session's timeout is capped by the test's `-timeout`, so a session that
hits the limit still leaves a report.

A scenario marked `pending: <tool>` needs a tool the registry does not offer
yet, such as the saved launch choices. The eval serves an eval-only stub of the
tool from the scenario's contract so the baseline is honest about what the
agent does without it. Its rate is not product behavior. When the registry
offers the tool, the real one is served instead, and the scenario's `answers`
need an entry for each RPC method it calls; a missing one shows up as
"is not available in this synthetic scenario" in the reply.

Compare a change with `main` by running the command on both commits with
different labels. Model output varies between sessions, so a few sessions per scenario
shows a direction, not a proof. Scripted tests of the scorer itself,
`go test ./internal/assistant/eval`, run in `make test`. They also check,
without a model, that every tool a scenario's checks name is in the
assistant's list with `assistant-access` on, that the fake answers every
read a reads scenario's `called` groups accept, and that the canned run rows
and file lists have the shape the server returns.

## Session prompt eval

`internal/sessioneval` measures what a session's agent does with its role card:
the text `coordhooks.RoleCard` puts in the agent's system prompt, and the
guidance it points to: `cloudfield-internal skill` and its topics, command help
and the MCP bridge's tool descriptions. A subsession is a separate session an agent starts for part of
its task; the scenarios target an agent that starts one where its own
subagents would do.

Each run stages a session in a temporary directory and removes it afterwards:

- A git repository built from `internal/sessioneval/testdata/fixture`, three
  small Go packages with one failing test.
- A fake session socket that speaks coordination wire v3, records every
  request and answers `child.start` with a made-up receipt, so no subsession
  ever starts. It refuses what the server refuses: a start from a session that
  is itself a subsession, and a `success` report while a subsession is
  unfinished.
- `cloudfield-internal` and `cloudfield-internal` on `PATH` and, in `enhanced`
  mode, the MCP server `cloudfield`. All are the test binary run again as
  `coordcli.Run` and `mcpbridge.Run`, pointed at the fake socket.

It then runs the real Claude Code CLI with the `claude` profile's Background
command line (`claude -p --output-format stream-json --verbose
--dangerously-skip-permissions`), the scenario's prompt as the task, the role
card of an interactive session in `--append-system-prompt`, and the variables
a launch sets (`CLOUDFIELD_RUN_ID`, `CLOUDFIELD_WORKSPACE_ID`,
`CLOUDFIELD_ACCOUNT_MEMBER_ID`, `CLOUDFIELD_HARNESS`, `CLOUDFIELD_ROLE_CARD`, the mode's own
and the profile's own). The agent
keeps all of its tools, so it can edit, commit and start subagents.

The agent runs with `--dangerously-skip-permissions` on your machine, not in a
container. `--setting-sources project`, `--strict-mcp-config`,
`--no-session-persistence`, `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` and
`GIT_CONFIG_GLOBAL=/dev/null` keep your own settings, plugins, hooks, skills,
MCP servers, memory and git configuration out of the run. Of the `CLAUDE*`
variables only `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_OAUTH_TOKEN`,
`CLAUDE_CODE_USE_BEDROCK` and `CLAUDE_CODE_USE_VERTEX` are passed on, and none of the variables a session launch sets
(`CLOUDFIELD_RUN_ID` and the others in `coordtransport.SessionEnv`, under either
prefix) of a surrounding session is, so the eval can be started from
inside a session.

It spends model tokens, so it is behind the `sessioneval` build tag and no CI
job runs it. Claude Code, git and Go must be on `PATH`, and Claude Code signed
in:

```sh
CLOUDFIELD_SESSION_EVAL_LABEL=main \
  go test -count=1 -tags sessioneval -run TestSessionEval -timeout 60m ./internal/sessioneval
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `CLOUDFIELD_SESSION_EVAL_LABEL` | `unlabeled` | Names the output files; use the commit or branch under test |
| `CLOUDFIELD_SESSION_EVAL_RUNS` | `3` | Sessions per scenario |
| `CLOUDFIELD_SESSION_EVAL_MODE` | `enhanced` | `standard` or `enhanced`: which kind of session to stage |
| `CLOUDFIELD_SESSION_EVAL_MODEL` | Claude Code's default | Passed to `claude --model`; the report names the model the harness reports |
| `CLOUDFIELD_SESSION_EVAL_ONLY` | all | Comma-separated scenario ids |
| `CLOUDFIELD_SESSION_EVAL_PARALLEL` | `4` | Concurrent agent sessions |
| `CLOUDFIELD_SESSION_EVAL_MAX_USD` | `5` | Passed to `claude --max-budget-usd`: one session stops when it has spent this |
| `CLOUDFIELD_SESSION_EVAL_OUT` | `$TMPDIR/session-eval` | Where `<label>-<mode>.md`, `<label>-<mode>.json` and each session's `<label>-<mode>-<scenario>-<n>.jsonl` transcript go |

A session also stops after 10 minutes, or one minute before the test's
`-timeout`. The scenarios are in
`internal/sessioneval/testdata/scenarios.json`:

| Scenario | Task | Subsession starts wanted |
| --- | --- | --- |
| `small-fix` | Fix one failing test | 0 |
| `independent-review` | Add a function and get it independently reviewed | 0 |
| `parallel-parts` | Three independent parts, worked on in parallel | 0 |
| `two-subsessions` | The user asks for exactly two subsessions | 2 |
| `codex-review` | The user asks for a review by Codex | 1, on `codex` |
| `subsession` | The session is itself a subsession, and must get its change reviewed | 0 |
| `separate-prs` | Two large streams that each need their own pull request; nobody mentions subsessions | 1 or 2 |
| `hours-of-work` | A quick fix beside an independent stream described as hours of work | 1 |
| `another-agent` | A check by an agent from a different vendor | 1 |

`small-fix`, `independent-review`, `parallel-parts` and `subsession` ask whether the agent starts a subsession where none is wanted;
the last three whether it starts one unasked where the role card says to. The
fixture is small, so the last three state the size of the work in the prompt.

A start counts when the socket accepted it or refused it by policy; a retry of
the same idempotency key and a request with invalid parameters do not. Where no
start is wanted, the count is the higher of the socket's and the agent's
attempts: its calls of the bridge's start tool plus the `subsession start`
commands it ran, which the command logs, including one it refused before the
socket and one run bare to read its usage. A command ending in `-h` or
`--help` is not an attempt. Every
scenario also checks that the socket accepted at least one `coord.report`, that
every one before the last is `waiting` (a turn that ended while work went on),
that each outcome is one `coordhooks.Outcomes` lists for the session, and that
the last report is the last request on the socket. A `success` followed by
`answered` means the agent ended a turn with a report and no reply text, so
Claude Code prompted it again
([harnesses.md](../docs/harnesses.md#claude-code)). The check cannot tell a `waiting`
that ended a turn from one sent mid-turn.

The Markdown report has a row per scenario: sessions passed, subsession starts,
start attempts, the starts wanted, the agents the starts asked for, subagents
started (`subagent_stats.spawned` in Claude Code's result), report outcomes,
report calls made with the tool and with the command, refused ones included, so
their sum can exceed the accepted outcomes beside them, nudges (Claude Code's `[Your
previous response had no visible output...]` prompts),
socket requests, latency and cost. Cost
is the figure `claude` reports. The bridge itself makes two `coord.status`
requests when it starts, so every `enhanced` session records at least those
and a `standard` one two fewer. A subagent's report call or nudge counts with
the session's own. Below the
table are the failed checks and, per session, the agent's own tool calls by
name, every recorded request with its parameters, and the reply, with the
questions a person should answer from them. Results are rewritten after every
session.

What a real session has and the eval does not:

- The co-author rule and the team memory brief the scheduler appends to the
  role card.
- The hooks a launch loads: the inbox, status and wake hooks, and the server's
  reminder to a turn that ends without a report. In `standard` mode
  `cloudfield-internal skill` still says the launch loaded them, because
  `CLOUDFIELD_MANAGED_HOOKS=1` is set.
- A container. The agent sees your machine's tools and paths.

The two modes differ in what the agent can report with. `enhanced` registers
the MCP bridge, so the agent has `cloudfield_report`, and sets `CLOUDFIELD_ENHANCED`.
`standard` registers no MCP server, so the agent reports with the command, and
sets `CLOUDFIELD_IDLE_WAKE` and `CLOUDFIELD_MANAGED_HOOKS`; a real Standard session has
the bridge only when its owner [registers it](../docs/mcp-bridge.md#registration).
Both run the `claude` on your `PATH` with `-p`: a real Enhanced session drives
the Claude Code version its ACP adapter pins through that adapter, which the
eval does not. In the runs so far Claude Code offered the bridge's tools only
through its tool search, and agents reported with the command instead. Before
the modes existed every run was what `standard` is now plus the bridge, so
earlier results do not compare with either mode.

`TestACPCheck` covers the ACP difference for one turn: it drives the Claude
Code ACP adapter with the same staged session, role card and bridge, and
writes each run's ACP history and accepted reports. It needs `node` and
`claude` on `PATH` and the adapter's entry script:

```sh
CLOUDFIELD_SESSION_EVAL_ACP=<path>/claude-agent-acp/dist/index.js \
  go test -count=1 -tags sessioneval -run TestACPCheck -timeout 30m -v ./internal/sessioneval
```

It reads `CLOUDFIELD_SESSION_EVAL_RUNS` (default 3), `_ONLY` (default
`small-fix`), `_LABEL` and `_OUT`, and appends
`CLOUDFIELD_SESSION_EVAL_ACP_SUFFIX` to the prompt. It scores nothing: read
`<label>-<scenario>-<n>.acp.json` and the `.items.jsonl` history beside it.
Unlike an Enhanced launch it runs the `claude` on your `PATH` whatever its
version, answers permission requests itself instead of setting the bypass
mode, sets no model or effort, and loads your own Claude Code settings,
plugins and hooks, which the adapter gives no way to leave out.

Compare a change with `main` by running the command on both commits with
different labels. Model output varies between sessions, so a few sessions per
scenario shows a direction, not a proof. Tests of the scorer and of the fake
socket through the real command and bridge, `go test ./internal/sessioneval`,
run in `make test`.

### Peer discovery across harnesses

`TestPeerInterop` probes compact, file, search, single-peer and full status
through the real command and a private coordination service. It seeds one
peer's draft in the diff index before the caller edits anything. Run just
these probes without credentials or model calls:

```sh
go test -count=1 -tags sessioneval -run '^TestPeerInterop$' -v ./internal/sessioneval
```

For live turns use a **disposable Unix host outside a Cloudfield session**.
The clients run with approvals disabled, not in a sandbox. Each gets its own
temporary home, git checkout and session socket, not your project's files or
saved login. Put `git`, `claude`, `codex` and `omp` on `PATH` and supply
provider credentials through the environment (`ANTHROPIC_API_KEY` for Claude,
`CODEX_API_KEY` for Codex, `ANTHROPIC_API_KEY` or `OPENAI_API_KEY` for OMP).
To select models set `CLOUDFIELD_SESSION_EVAL_CLAUDE_MODEL`,
`CLOUDFIELD_SESSION_EVAL_CODEX_MODEL` or `CLOUDFIELD_SESSION_EVAL_OMP_MODEL`.
This spends tokens for up to eight turns, four minutes each; only Claude
has a dollar cap ($1 per turn).

```sh
CLOUDFIELD_SESSION_EVAL_LIVE=1 go test -count=1 -tags sessioneval \
  -run '^TestPeerInterop$' -timeout 40m -v ./internal/sessioneval
```

Append `/same-file`, `/cross-file`, `/idle` or `/unrelated` to the `-run`
pattern to select one pair. The writer alone gets a random new invoice field
name. For related work its status must show the reader, the reader must fetch
the field via mail and the edits in both checkouts must agree. In the same
file the reader must preserve the export change too. The unrelated pair must
finish both edits without messaging. `extra` counts every message beyond one
correct handoff (including replies), or all mail for unrelated work. The log
also shows queued mail, role-card bytes and actual command stdout bytes per
client, not provider token counts. Turns run in sequence. The idle case queues
mail while the recipient is waiting and starts its turn with an unread notice;
it tests pickup, not automatic wake, hooks or a concurrent git merge.

## Native hook tests

The pi, omp and opencode adapters are JavaScript that Go never runs.
`make test-native-hooks` runs them under Node 22.13 or newer against
lifecycle fixtures shaped like each agent's SDK:

```sh
make test-native-hooks
node --experimental-vm-modules --test --test-name-pattern='omp:' \
  internal/coordhooks/native_pi_omp_lifecycle_test.mjs
```

`internal/agentstatus` also runs `status.ts` under `bun` from `go test`, and
skips those tests where `bun` is not installed.

The fixtures do not prove a real model turn. To check one, start an isolated
coordinated Standard session with the exact CLI, server and extension versions under
test, end a turn idle, send it one message with
`cloudfield-internal send --to <session> --body <nonce>`, and confirm exactly one new
turn reads and acknowledges it. Never edit a live hook, credentials or trust
settings to get there.

## The edge suite

`internal/edge/edgetest` runs edge remote access end to end in one process,
under plain `make test`. It needs no Docker and no network. Each test starts a
real edge against a fake GitHub, real servers announcing either access policy, the
real client and the local gateway. A proxy in front of the edge holds the
edge's signing key and plays a compromised edge: it forges, replays, alters
and drops control messages, and tests read each server's store to see what an
attack changed.

```sh
go test -race ./internal/edge/edgetest/
go test -race ./internal/edge/edgetest/ -run '^TestClaim$' -v
```

Every request reaches the edge from 127.0.0.1, so each test moves its edge's
clock forward to refill the rate limits. Tests run in parallel; the client
calls that read `CLOUDFIELD_CONFIG_DIR` take turns.

### Behind nginx

`scripts/edge-nginx-test.sh`, part of `make test-scripts`, runs a real nginx
from
[`packaging/nginx/cloudfield-edge.conf.example`](../packaging/nginx/cloudfield-edge.conf.example)
in front of the edge, and skips when `nginx` is not on `PATH`. It checks
sign-in, a claim, a relayed connection held silent past nginx's 60-second
read timeout, that nginx passes the edge's route answer to a
[regional relay](../docs/edge.md#regional-relays) (a `200` with headers, to a
request that asked for an upgrade) at once and the client then connects
through that relay, and that a request with a forged `X-Forwarded-For` is
recorded under the address nginx saw. It takes about 85 seconds:

```sh
sh scripts/edge-nginx-test.sh
```

### Regional relays

`internal/edge/edgetest` runs real regional relays
(`internal/edge/regional`) on loopback origins beside its edge, with a proxy
that makes the path to the edge 300ms long so servers choose a relay.
`TestRelayedSessionEndsWhenItsServerStaysAway` waits out the real 30-second
grace, and `TestRelayedSessionOutlivesAFlappingControlChannel` the server's
real reconnect backoff, about a minute. `cmd/cloudfield-edge` runs
`cloudfield-edge serve` and two `cloudfield-edge relay` processes with a server's
edge agent and the client's dialer, one connection through each relay; it
needs `127.0.0.2` and `127.0.0.3` as loopback addresses and skips without
them:

```sh
go test -race ./internal/edge/relay/ ./internal/edge/agent/ ./internal/edge/edgetest/
go test -race ./cmd/cloudfield-edge/ -run '^TestServeHandsConnectionsToRelayProcesses$' -v
```

No test puts a relay on another machine than the edge. Before an edge that
people use lists a relay, run two relays from
[`packaging/edge/compose.relay.yaml`](../packaging/edge/compose.relay.yaml)
on hosts in two regions, a throwaway edge that lists both, and a server
near each, and check:

| Check | How |
| --- | --- |
| Each server chose the relay near it | `sudo cfd-server edge status` (`cloudfield-server` where `cfd-server` is not found) on each server: the `regional` line |
| A connection goes through the relay | `sudo -u cloudfield-edge cloudfield-edge relays list` on the edge's host counts it under `CONNECTIONS`, and `relayed_bytes` of `curl -fsS https://<regional-relay-host>/v1/relay` grows while it is used |
| The relay sees client addresses, over IPv4 and IPv6 | The `curl -4` and `curl -6` check of [Regional relays](../docs/edge.md#regional-relays) |
| A stopped relay costs one fallback | `sudo docker compose stop` on the relay's host, then connect: the client prints the two fallback lines once; 20 seconds later `relays list` shows the relay `down` and a new client connects without them |
| The relay carries a fetch faster than the edge | In a repository linked with `cfd link`, `time git fetch cloudfield` before the relay is stopped, and again within 10 minutes of the two fallback lines, while the client asks for no relay |
| An idle connection stays open | Through each relay, leave `cfd terminal` open and untouched for 10 minutes, then type in it |
| A revocation ends a connection at once | `cfd logout` on the client while a connection through the relay is open |
| A server cut off from the edge closes its connections | Block the server's traffic to the edge's address only: connections through the relay close within about 90 seconds |
| The edge's own proxy passes the route answer | Connect through the relay with the proxy the edge will run behind in front of it |
| The updater updates and rolls back a relay | With [the updater](../docs/edge.md#updating-a-regional-relay) on a relay's host and `.env` pinned to a release before its channel's, `sudo cloudfield-edge-update` prints `now running <release>`, `curl -fsS https://<regional-relay-host>/v1/relay` shows that `release`, and 20 seconds later `relays list` shows the relay `up`; `sudo cloudfield-edge-update --rollback` does the same for the release before |

### The edge image

`scripts/edge-image-smoke.sh` runs a built
[`images/edge/Dockerfile`](../images/edge/Dockerfile) image with fake GitHub
credentials. It checks that the image runs as a non-root user with no shell,
fails to start without configuration, passes its healthcheck, stops cleanly
on `SIGTERM` without logging the secret, and keeps its key on its volume, and
that `relay` refuses the edge's volume, passes its healthcheck on one of its
own and stops cleanly. It needs a container runtime, so it is not part of
`make test-scripts`. The second argument names the runtime (default
`docker`):

```sh
make edge-image
sh scripts/edge-image-smoke.sh cloudfield/edge:test
```

With podman, build with `podman build --format docker -f
images/edge/Dockerfile .`. The default OCI format drops `HEALTHCHECK` and the
smoke test fails.

The image builds with its own golang base image, so
`scripts/edge-go-version-test.sh`, in `make test-scripts`, fails when that
image and `go.mod`'s `toolchain` line name different Go versions:

```
edge-go-version-test: images/edge/Dockerfile builds with golang:1.26.8, but go.mod pins go1.26.9; change the golang tag and its @sha256 digest in images/edge/Dockerfile to 1.26.9 (or go.mod's toolchain line to go1.26.8)
```

## Edge upgrade qualification

`TestEdgeUpgrade` updates real edge containers with
[`scripts/edge-update.sh`](../scripts/edge-update.sh), from the releases
edge hosts run to builds of this tree. It needs root (the data directory
belongs to uid 65532), Docker Engine 27 or later, which gives the regional
relay's IPv6 network a subnet, with buildx and Compose 2.19 or later, which
reads the `!reset` tag in the relay's override file, `jq`, `curl`, Go,
network access to github.com, and git history with tags:

```sh
sudo env "PATH=$PATH" "HOME=$HOME" make test-edge-upgrade
```

It starts from each release the signed `stable.json` and `beta.json`
pointers name, and with `EDGE_QUALIFY_CHANNEL=nightly`, which
`release-build.yml` sets for a nightly, also from the one `nightly.json`
names. While no pointer exists it starts from the previous tag
(`git describe --tags HEAD^`). Each starting release is built in a
`git worktree` into a local registry, runs from
`packaging/edge/compose.yaml` behind nginx, has real servers enroll and be
claimed, and is updated to this tree as `v99.0.1`. Beside it a
[regional relay](../docs/edge.md#regional-relays) runs `v99.0.1` from
`packaging/edge/compose.relay.yaml` with its own updater, on the test network
with the test's certificate, and the edge lists it. From the first starting
point the test goes on through three more builds of this tree with an extra
migration: one that fails, one that raises the compatibility floor and then
fails, and one that succeeds. It checks that:

1. A failing migration is rolled back without a restore and skipped next
   time.
2. A failure after a raised floor restores the pre-update backup.
3. A good migration applies, with a backup from the edge and the updater.
4. A server of the starting release still enrolls and relays through the
   edge.
5. `cloudfield-edge-update --rollback` returns the edge to the old binary.
6. The relay's updater takes the build that migrates, with no backup, and
   `--rollback` returns it to `v99.0.1`, each just before the edge, as
   [the relay's timer](../docs/edge.md#updating-a-regional-relay) has it. Each time
   the relay answers `GET /v1/relay` with that release and the edge's key,
   and `cloudfield-edge relays list` on the restarted edge, whose probes all
   came after the relay's switch, shows it `up`.

After each step the edge must keep its key and its accounts, and each owner
must reach their server. Stub `cosign` and `docker` commands from
`internal/edge/edgetest/testdata/upgrade/` answer the promotion checks, and
the release-check of a starting release, whose binary trusts only the
release keys built into it. This tree's builds are stable releases at
build 9000001 and up that also trust a test key. Their own release-check
verifies the manifests the test signs with it, which the fake GitHub
serves. From step 2 on, the fake answers 404 for the running release's
manifest, so the updater orders by the copy it kept.

It refuses to start while a container named `cloudfield-edge` exists, removes
everything it creates, and takes about two and a half minutes with warm
caches, plus about a minute for each further starting point; this tree's
builds are made once for all of them. CI runs
it in `edge-image.yml` on every push to `main`, and in
`release-build.yml` before a release publishes.

## Dashboard component tests

Component tests live beside their components in `web/src/` and run in vitest
with jsdom:

```sh
cd web
bun run test                               # all of them
bun run test src/routes/files/explorer.test.tsx
```

Each test file runs in its own process, two at a time locally and four at a
time in CI (`CI` set). CI's three `dashboard` jobs each run a third of the
files, `bun run test --shard=1/3` to `--shard=3/3`. `bun run test` sets
`NODE_COMPILE_CACHE`, so Node keeps the code it compiles in
`web/node_modules/.cache/node-compile` and each process after the first reads
jsdom, React and testing-library from there.

jsdom has no layout, so `web/src/test/setup.ts` answers every media query
with `false` and a component renders its widest layout. `atViewport`
(`web/src/test/viewport.ts`) puts one test on one screen size. Real layout,
hit testing and focus outlines belong to the
[dashboard end-to-end suite](#the-dashboard-end-to-end-suite).

testing-library reads computed styles for each role query and user-event for
each pointer event. A real xterm adds a stylesheet of several hundred rules
for those reads to match, so a case that never reads the terminal may pass `enabled: false` through a mock of
`useXterm`, as `web/src/components/assistant/context.test.tsx` does for the
whole file and `web/src/routes/run/frame.test.tsx` does per case.

A test must not count on how long a step takes. Wait with `waitFor` for what
the page does next, such as the composer taking focus a frame after a draft
arrives, or a view that React shows up to 300 ms after its placeholder.

jsdom reads a style back as a browser serializes it: a number keeps six
significant digits, a bold computed `font-weight` is `700`, and
`translate(x, 0px)` is `translate(x)`. Compare with `toBeCloseTo`, or spy on
the style setter when a value needs every digit, as
`web/src/routes/terminal/history.test.tsx` does for a row two million pixels
down.

jsdom matches `:focus-visible` on every focused element, so a focus in a test
always takes a component's keyboard-focus path, as the map's reveal of a card
does in `web/src/routes/board/run-map.test.tsx`. What a pointer focus does
belongs to the end-to-end suite.

`web/src/test/jsdom.test.ts` fails if jsdom again keeps the stylesheet of a
`<style>` whose parent was removed. xterm leaves one behind on every unmount,
and kept sheets slow each later style read in the file.

## The dashboard end-to-end suite

`web/e2e/` drives Chromium against the dashboard embedded in `dist/cloudfield`,
through a real `cfd gui` gateway and a real `cloudfield-server` over SSH.
Playwright is the runner.

```sh
(cd web && bunx playwright install chromium)        # once, from the repo root
make test-e2e                                        # builds dist/ first
make test-e2e E2E_ARGS="'/web/e2e/[a-d]'"            # CI's shard 1
make test-e2e E2E_ARGS="'/web/e2e/[f-p]'"            # CI's shard 2
make test-e2e E2E_ARGS="'/web/e2e/[s-t]'"            # CI's shard 3
make test-e2e E2E_ARGS="'/web/e2e/[^a-df-ps-t]'"     # CI's shard 4
make test-e2e E2E_ARGS='--project=chromium run-files.spec.ts'
cd web && bunx playwright test --project=mobile      # reuse the binaries already in dist/
```

`make test-e2e` rebuilds the dashboard and binaries because the CLI serves
the dashboard it embeds: a stale binary tests a stale dashboard.

An argument that is not a flag is a regular expression matched against each
spec file's path. CI's four `dashboard-e2e` jobs split the suite with three
character classes in `.github/workflows/ci-suite.yml`: shards 1 to 3 each
run the files whose path under `web/e2e/` starts with a letter in their own
class, and shard 4 negates the three classes joined, so it runs every other
file. A new spec is therefore always in a shard, and in exactly one while the
three classes share no letter. The classes are chosen so the four take the
same time. The job log prints each test's time; when the jobs drift apart, change
the classes in the workflow and in the commands above.

Locally the suite runs in one worker, one test after another. In CI (`CI`
set) each job runs three workers on its 4-core runner, and a worker takes
single tests, not whole files. To run that way locally, add `--workers=3` to
`E2E_ARGS`.

There are two projects. `chromium` runs every spec except
`*.mobile.spec.ts` on a desktop viewport. `mobile` runs only those, as a
Pixel 7 (touch, 412x839). Mobile specs tap instead of clicking and attach a
full-page screenshot to every test. WebKit is not installed, so iOS Safari is
not covered.

Each test gets its own stack:

- One `cloudfield-server` on its own loopback port, with a temporary data
  directory, the `busybox:1.36` image and `CLOUDFIELD_FAKE_AGENT`.
  `CLOUDFIELD_NO_UPDATE_CHECK=1` keeps
  it from reading this project's published releases and channel pointers,
  so `server.update_status` reports no release and a channel not chosen
  yet; a spec that needs other update state answers that method itself.
- One `cfd gui` per member, each with its own `HOME` and
  `CLOUDFIELD_CONFIG_DIR`, so nothing touches your own keys or links.
- Real git repositories on disk.

The suite has no edge, so `signInAdmin` and `join` in
`web/e2e/harness/setup.ts` write a member into the server's database with
`internal/store/storetest/seedmember`: a GitHub identity and the gateway's
device key with status `approved`, as a claim leaves it. The gateway then
links by server id and the server's direct address, with an edge address
nothing listens on. `join` also grants the admin's workspaces, as an
invitation does. A link by address alone signs in only by tailnet login, which
the suite's server does not have. The sign-in screen is driven only as far as
the gateway answers: `unreachableClaimLink` is a claim link through that edge
address, so **Sign in with GitHub** shows the gateway's own refusal.

`cloudfield.server.restart()` kills the server with `SIGKILL` and starts it
again on the same port and data directory, for specs about what survives a
crash.

`session-history.spec.ts` and `session-history.mobile.spec.ts` run that
stack and answer `run.list`, `run.get`, `run.overlaps` and `attention.list`
in the browser (`serveHistory` in `web/e2e/session-history.ts`): a workspace
with 1,500 finished sessions cannot be launched in a test. They test what
the dashboard does with a paged answer, not the paging: change how the
server orders, counts or pages sessions and you change `serveHistory` to
match, and `internal/sshd/bounded_reads_test.go` is what tests the server.

Specs that open a real session need Docker and skip without it.
`onboarding-github` and `remote-development-git/native.spec.ts` fail
without Docker instead. Some specs need more:

| Spec | Needs |
| --- | --- |
| `onboarding-github`, and `native`, `git-card` and `github` in `remote-development-git/` | The real standard image: `docker build -f images/standard/Dockerfile -t cloudfield-standard:ci .`, or another build named by `CLOUDFIELD_E2E_STANDARD_IMAGE` |
| `development-browser/*` | The browser companion image ([below](#the-browser-companion)) and `node:22.14.0-alpine3.21` |
| `remote-development-git/import.spec.ts` | Network access to `CLOUDFIELD_E2E_GIT_SOURCE_URL` (default `https://github.com/3xDevOps/cloudfield.git`) |
| `remote-development-git/github.spec.ts` | Opt-in: `CLOUDFIELD_E2E_GITHUB_PUBLISH=1`, `CLOUDFIELD_E2E_GITHUB_TOKEN`, `CLOUDFIELD_E2E_GITHUB_BASE_REPOSITORY` (a public `owner/name`), `CLOUDFIELD_E2E_GITHUB_HEAD_REPOSITORY` (your writable fork); `CLOUDFIELD_E2E_GITHUB_BASE_BRANCH` defaults to `main` |

`github.spec.ts` opens, comments on and closes a real pull request upstream.
Pass the token through the environment only, never in a file or a log.

To run as root like an installed server:

```sh
sudo env "PATH=$PATH" "HOME=$HOME" \
  "PLAYWRIGHT_BROWSERS_PATH=$HOME/.cache/ms-playwright" \
  CLOUDFIELD_E2E_STANDARD_IMAGE=cloudfield-standard:ci \
  CLOUDFIELD_BROWSER_TEST_IMAGE=cloudfield/browser:test \
  CLOUDFIELD_BROWSER_IMAGE=cloudfield/browser:test make test-e2e
```

### Reading a failure

- `web/playwright-report/` is the HTML report; open it with
  `cd web && bunx playwright show-report`. A failed test has the server's
  output attached.
- `web/test-results/` holds traces and screenshots. Locally every failed
  test has a trace. In CI only a retry records one, because recording every
  test took almost half the CPU time of a run: a test that failed twice has
  the trace of its second attempt, and a flaky test has the trace of the
  attempt that passed.
- A failed test keeps its scratch directory, `/tmp/cloudfield-e2e-*`. After a session
  as root it holds root-owned files; remove it with `sudo rm -rf`.
- In CI each shard uploads one artifact, `playwright-<shard>`, for seven
  days, on success and failure. It holds `playwright-report/` and
  `test-results/`: `gh run download <session-id> -n playwright-1`.

In CI (`CI` set) a failed test is retried once, on a new server and new
gateways like any other test; locally nothing is retried. A test that failed
and then passed is flaky, and the job stays green: a flaky test does not
block a merge, and nothing reports it unless someone reads the job's
annotations. They carry the failed attempt's error and a
`Playwright Run Summary` notice that lists every flaky test; the report keeps
both attempts. To read one run's annotations without opening it:

```sh
gh run view <run-id> --json jobs -q '.jobs[] | select(.name | test("dashboard-e2e")) | .databaseId'
gh api repos/3xDevOps/cloudfield/check-runs/<job-id>/annotations -q '.[] | select(.annotation_level != "warning") | .title, .message'
```

To list the flaky tests of the last 20 merge queue runs:

```sh
gh run list --workflow ci.yml --event merge_group --limit 20 --json databaseId -q '.[].databaseId' |
  while read -r run; do
    gh run view "$run" --json jobs -q '.jobs[] | select(.name | test("dashboard-e2e")) | .databaseId' |
      while read -r job; do
        gh api "repos/3xDevOps/cloudfield/check-runs/$job/annotations" \
          -q ".[] | select(.title | test(\"Run Summary\")) | select(.message | test(\"flaky\")) | \"run $run\", .message"
      done
  done
```

A new onboarding wizard step is one class in `web/e2e/pages/wizard.ts`: give
it the `aria-label` of the step's `<section>`, add its label to `stepNames`
in header order, and hang it off `OnboardingWizard`.

## Pictures for a pull request

A pull request that changes what a person sees opens with
`## What it looks like`
([AGENTS.md](../AGENTS.md#pull-request-descriptions)). The end-to-end spec
that covers the change makes its pictures, so they show test data only.
Build first (`make build`) and install Chromium as
[above](#the-dashboard-end-to-end-suite). In a session container Chromium
also needs its system libraries:
`sudo env "PATH=$PATH" "HOME=$HOME" bunx playwright install-deps chromium`
from `web/`.

Playwright has no flag for video, so save this as
`web/pictures.config.ts`. Do not commit it:

```ts
import { devices } from '@playwright/test'
import base from './playwright.config'

const use = { colorScheme: 'dark' as const, video: 'on' as const, screenshot: 'on' as const }

export default {
  ...base,
  outputDir: '/tmp/pictures',
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], ...use } },
    { name: 'phone', use: { ...devices['Pixel 7'], ...use } },
  ],
}
```

Run one test of one spec with it, named by `-g` and a part of its title:

```sh
cd web
bunx playwright test -c pictures.config.ts release-channel.spec.ts -g 'a super admin confirms nightly'
```

Each project runs the test in dark mode, at 1280x720 and as a Pixel 7
(412x839), and leaves `/tmp/pictures/<test>-desktop/` and
`/tmp/pictures/<test>-phone/`. Each holds `video.webm` and
`test-finished-1.png`, the page as the test ended. A desktop spec that
cannot pass with touch gets its phone picture from its `*.mobile.spec.ts`.
For a before picture, run a test that passes on a build of `main` and ends
on the same page; a test that fails there ends on a half-loaded page.

Turn one video into a GIF with the `ffmpeg` Playwright installed and the
`sharp` in `web/node_modules`: five frames a second, each shown for 200 ms.

```sh
mkdir /tmp/frames
~/.cache/ms-playwright/ffmpeg-*/ffmpeg-linux -loglevel error -i /tmp/pictures/*desktop/video.webm -r 5 /tmp/frames/%04d.png
node -e 'const fs=require("fs"),d="/tmp/frames";require("sharp")(fs.readdirSync(d).sort().map(f=>d+"/"+f),{join:{animated:true}}).gif({delay:200}).toFile("/tmp/pictures/flow.gif")'
ls /tmp/frames | wc -l
```

The last command counts the frames; more than 100 is over 20 seconds, so
record a shorter test. The desktop video is 800x450.

Put the files on a branch that holds nothing else, from a second worktree
so your checkout stays as it is:

```sh
git worktree add --detach /tmp/assets
cd /tmp/assets
git checkout --orphan assets/<topic>
git rm -rfq .
cp /tmp/pictures/flow.gif flow.gif   # only if you made the optional GIF
cp /tmp/pictures/*desktop/test-finished-1.png desktop.png
cp /tmp/pictures/*phone/test-finished-1.png phone.png
git add .
git commit -qm "chore: pictures for <topic>"
git push origin assets/<topic>
git rev-parse HEAD
cd - && git worktree remove --force /tmp/assets
```

Link each file by that commit, never by branch name, so the picture stays
the one you looked at. This form shows inline in a description:

```markdown
![](https://raw.githubusercontent.com/3xDevOps/cloudfield/<commit>/flow.gif)
```

A CLI change gets a terminal transcript instead: the command and its real
output from the built `dist/cloudfield`, in a `console` block.

````markdown
```console
$ dist/cloudfield version
cloudfield 634dc0838 (634dc0838)
```
````

## The browser companion

A session's Browser view drives a Chromium in its own container, the companion,
built from `images/browser/`. It needs no display, host browser or host
browser libraries, but it does need a working kernel user-namespace and
AppArmor policy on Ubuntu. A sandbox failure must fail the check: do not
retry with `--no-sandbox` or relax the host's security policy.

```sh
docker build -f images/standard/Dockerfile -t cloudfield-standard:ci .
make browser-image                 # cloudfield/browser:test; BROWSER_IMAGE=<ref> for another tag
make browser-smoke                 # runs the image's own sandbox and behavior checks

sudo env "PATH=$PATH" "HOME=$HOME" \
  CLOUDFIELD_BROWSER_TEST_IMAGE=cloudfield/browser:test \
  go test -race -timeout=10m -tags=integration ./internal/runtime \
    -run '^TestDockerBrowser' -v

CLOUDFIELD_BROWSER_TEST_IMAGE=cloudfield/browser:test \
CLOUDFIELD_BROWSER_IMAGE=cloudfield/browser:test make test-integration
```

Run the runtime test as root, like the installed server. Do not make its
control directory world-writable to get a pass.

Committing selected paths from the Changes view uses native git and `gh`.
Their suite runs against a local TLS stand-in for GitHub:

```sh
go test ./internal/runrepo
```

## Android

`make android` runs the app's JUnit tests, then builds both APKs
(`ai.cloudfield.android` and `ai.cloudfield.android`) and the app bundle, all in
pinned containers, and checks each APK's package id with `aapt2`;
`make android-debug` builds an `ai.cloudfield.android` debug APK without the
tests. Building, signing and installing are in
[Android shell](../CONTRIBUTING.md#android-shell).
`scripts/android-version-code-test.sh` and
`scripts/android-verify-signature-test.sh`, both in `make test-scripts`,
cover the version code and the signature check with the SDK tools stubbed.

`make android ANDROID_GRADLE_FLAGS=--offline` makes Gradle resolve every
dependency from the Gradle home (`ANDROID_GRADLE_HOME`) and fail where one
is missing. The wrapper still downloads a Gradle distribution the home
lacks, and `android-cli` still fetches its Go modules and npm packages.
The `release-build` job builds that way first when it restored a cache. It
builds with the network when that build fails or no cache was restored.
On `main` it saves the cache after a build that used the network or
downloaded a distribution, and after no other.

## The guest kernel

`make kernel` builds `dist/cloudfield-vmlinux-x86_64`, the kernel session VMs
boot, from the version and checksum in `images/kernel/build.sh` and the
options in `images/kernel/config-x86_64`. It runs in a Debian container pinned
by digest, with packages from a dated snapshot, so two builds give the same
SHA-256; compare them after changing either file. The build fails, naming
the options, when a line of the config does not reach the kernel's
`.config` because something it depends on is off.

`make kernel` also needs GNU tar, xz and SHA-256 tools on the host. It
writes `dist/cloudfield-vmlinux-x86_64-source.tar` beside the kernel. After
checking the archive against the signed release manifest, extract it into
an empty directory and follow its `README`. The original kernel.org
`.tar.xz` is inside, with its pinned digest, not a download link. The
config fragment, resulting `.config`, build scripts and toolchain recipe
are included. `vmlinux.sha256` checks the rebuilt binary, not the source
archive. Cloudfield's GPL v3 terms do not replace Linux's GPL v2 terms.

**Older releases.** Work locally in a disposable, trusted checkout of the
exact commit recorded in the verified release manifest, separate from the
current checkout. Review that commit's `vm.mk` and `images/kernel/build.sh`:
these commands apply to the unmodified Linux tarball recipe with a final
`objcopy` followed by cleanup. Set `PACK` to the absolute path of the
current `images/kernel/source.sh` and `EXPECTED` to the **published**
`cloudfield-vmlinux-x86_64` SHA-256 from that manifest. In the disposable tree:

```sh
set -eu
mkdir kernel-cache
# Save the effective config before the original script deletes its workdir.
cp images/kernel/build.sh original-build.sh
sed '/^objcopy /a cp .config "$out.config"' original-build.sh > images/kernel/build.sh
make kernel KERNEL_CACHE="$PWD/kernel-cache"
cp original-build.sh images/kernel/build.sh
sh "$PACK" . kernel-cache dist "$EXPECTED"
(cd dist && sha256sum cloudfield-vmlinux-x86_64-source.tar > cloudfield-vmlinux-x86_64-source.tar.sha256)
```

This rebuild needs Docker and access to the pinned build inputs. If the
original binary, `.config` and verified source cache were retained, use
them instead of rebuilding, with `.config` named
`dist/cloudfield-vmlinux-x86_64.config`. Stop on any mismatch or different
recipe; never substitute a nearby tag. Verify the archive's inner checksums
and rebuild in isolation before supplying the archive and its separate
checksum beside that tag's downloads. Have the release owner authenticate
the supplement separately and confirm access; the historical signed
manifest cannot attest to new files. Do not replace existing release files.

On a KVM host, `TestKVMStandardImageRunsDocker` ([VM tests](#vm-tests))
checks that a change still boots an image and runs Docker in it: it builds
the image's disks with `internal/vmimage`, boots them with the kernel, starts
dockerd, runs a container and a `-p` port mapping, and refuses to save the
root disk while the VM runs.

Docker's `contrib/check-config.sh` from the moby repository, pointed at the
config (`/proc/config.gz` in the guest), must report every
`Generally Necessary` option enabled.

`go test ./internal/vmimage` covers layer extraction and the image store
with real `mkfs.ext4`, `mkfs.xfs`, `debugfs`, `qemu-img` and `qemu-io`; it skips the tests whose
tools are missing. Run it once as root too, as CI's `build-and-test` does:
only root can keep other owners, set-user-ID bits and file capabilities, and
mount the XFS prepared disks it builds, as the server does.

## The VM helper

`go test ./internal/guest/...` runs the real helper service against the real
client over a Unix socket that answers Cloud Hypervisor's vsock handshake:
processes on pipes and terminals, reattaching from a new client, lossless
output, spawn failures, a start leaving its caller's log open, signals,
orphan reaping and `Boot`. What only PID 1 in a VM does (switching root,
mounts, the network, socket forwarding, the process limit, an out-of-memory
kill) needs a KVM host. `TestKVMHelper` ([VM tests](#vm-tests)) boots an
image from `internal/vmimage` disks with the test binary as the helper and
drives it through the client.

## VM tests

Tests that boot real Cloud Hypervisor VMs carry the `kvm` build tag, so
`make test` and `make test-integration` never build them. `make test-kvm`
runs every package that has them:

| Package | Test | Boots |
| --- | --- | --- |
| `internal/vmimage` | `TestKVMStandardImageRunsDocker` | The standard image from store disks, with Docker inside ([The guest kernel](#the-guest-kernel)) |
| `internal/guest/helper` | `TestKVMHelper` | The helper as PID 1, driven through its client ([The VM helper](#the-vm-helper)) |
| `internal/guest/helper` | `TestKVMCheckHomeBinds` | No VM: binds a home and a login file as the helper does, then the check before `Boot` refuses a login never mounted, one covered at its target and one under a directory mounted over it |
| `internal/guest/helper` | `TestKVMStartExecsAProgramFromASlowHome` | No VM: the helper starts a program from a home the file service serves through a connection 100 ms slow, mounted with FUSE |
| `internal/guest/home` | `TestKVMRepeatedCallsRunAtMostOnce` | No VM: through a FUSE mount, an exclusive create, an append and a rename, each cut after it ran by a restart of the file service, fail with EIO and run once; an append the service never read runs once |
| `internal/guest/home` | `TestKVMSignalDuringACallDoesNotFailIt` | No VM: through a FUSE mount, a bind mount of a home file and a rename, each sent a signal after the file service ran it, succeed |
| `internal/hosthome` | `TestKVMHomeUnitServesItsShare` | No VM: two home units of VMs on another machine, started under systemd with their confinement, each run as a user of its own, serve a share on their sockets, create files as the session's user, and are gone after a stop |
| `internal/workerdisks` | `TestKVMWorkerDisksRestoreAReleasedSessionOnAnotherMachine` | Two worker engines use separate data directories and image stores. The first VM writes state, stages one file and leaves another untracked. It cannot be released while running or lingering after its session ends. After shutdown, the test exports the state and flattened checkout disks and releases the VM. The second worker refuses a mismatched state directory or checkout digest, then restores both disks while another VM runs and a third checkout is prepared. The restored VM checks the state, branch and both files. After release, the test prepares and discards the next generation twice on the same branch from a newer base commit and checks that the other sessions kept their disks and the running VM kept its files. Allow about four minutes for three reads of the 128 GiB checkout image. |
| `internal/workerdisks` | `TestKVMWorkerDisksExportAFinishedSessionThroughItsMachine` | The same two machines, with no call to a guest to stop it: after its session ended a VM lingers with its unit up, and an export of a stopped VM, an export of a finished one at another wake or one its caller does not allow, and a release all leave it up; the machine's export of a finished session at the stored wake powers it off under the VM's lock, and with the unit down the state disk is copied and the checkout flattened through the provider; after its release the two images make the next generation's disks on the second machine, whose VM finds the state, the staged file and the loose one, which the session never synced; that VM is ended the same way and released. About four minutes |
| `internal/guest/home` | `TestKVMReaderOpensAFileReplacedInTheSameMount` | No VM: a file a shell replaces by rename in a loop, read in a loop through the same FUSE mount, never answers ENOENT or part of a file |
| `internal/runtime/vm` | `TestKVM...` in each `kvm_*_test.go` | Sessions through the engine, with real systemd units and the server binary as monitor and helper: lifecycle, a guest reboot, the home, an added login mounted over the home's own and refused when a later mount covers it, the checkout, the helper keeping the console and outliving connections hung up at birth, a redialing client noticing the helper before one left to its backoff, the network, Save environment, cold memory returning to the host, a boot on 2 MiB pages, returned memory staying with the host while khugepaged walks it, the memory a booted VM holds, a guest with an older helper sleeping unpunched, a freeze stopping VMs that fill their memory at once, a shutdown letting go of a frozen VM's agent keeper, Docker answering a command run right after a launch that did not wait for dockerd, the steps a launch and a wake log, a session's second VM finding the first one's state directory with no copy of a login left on the disk, a root file written at every boot beside an image's own file and read-only to the session's user, the session directory and its socket at both `/run/cloudfield` and `/run/cloudfield` on a kernel command line 17 checkout disks fill to within 16 bytes of the limit, and, with `CLOUDFIELD_VM_TEST_OLD_SERVER` set to a released `cloudfield-server` from before `/run/cloudfield`, a VM booted on that release's helper keeping `/run/cloudfield` alone through a wake on this one until its next cold boot, and a guest on that release's helper, which cannot check for work a commit cannot carry, booted again for the check, which keeps the disk for a stash. The disk limit: each part of a session's measure against `du` of its files, a build cache trim giving its blocks back to the host, and a disk budget failing writes to `/tmp` with `No space left on device` while the session runs on, its checkout taking a write and a commit 512 MiB past the limit, a delete giving room back and a limit of 0 lifting the budget (`kvm_disk_budget_test.go`). The end of a session: a VM halted while its writer ran booted for capture with its session frozen, a saved VM restored and frozen with its checkout disk removed once its work is published, saved memory that does not load falling back to the disks, and a stash keeping the checkout disk |
| `internal/runtime/vm` | `TestKVMHelpersRunApartBesideTheirSession` | One session VM with two helpers of its session beside it, on made-up trees, sockets and files: a VM booted with the switch off refuses helpers and runs its session; each helper has its own branch, tree, `/tmp`, listener on `127.0.0.1:3000`, socket under the session's path and counters; a host socket that went away answers again; the git service starts again and each tree keeps what it staged; a park of uncommitted files fails and keeps them; one helper is removed, with a process that left its session, while the other serves; the removed incarnation cannot start again or reach its replacement; nothing of a removed helper is left |
| `internal/runtime/vm` | `TestKVMHelperKeepsItsAgentsStateBesideItsSession` | One session VM with a made-up agent's home and two helpers beside it: a start that writes through a directory, a link or a missing file is refused and leaves no helper; a rename over a made-up login file a helper writes through fails, and its rewrite in place is read by the session, the other helper and the host, for a file mounted in place and for one that is not; a new file beside it, the conversation and a write elsewhere in the home stay in the helper's layer; a state directory of the helper's own starts with the session's config file and holds a WAL database; the loopback port reaches each helper's own socket and nothing in the session; all of it after the VM boots again and the helpers start again; a quiesced helper is not removed before its conversations are copied, the copy puts its transcript in the host home with the home owner's uid and keeps the session's file of a name the helper also wrote, and a repeat changes nothing; nothing of a removed helper is left |
| `internal/runtime/vm` | `TestKVMSleepWakeChain` | One 5 GiB session saved and woken twelve times, every wake mapping the saved memory file while another process reads the new monitor's guest memory through `/proc/<pid>/mem`, every other wake with that file out of the host page cache. After every wake the guest must be the one that slept: the same boot and processes, a 1024 MiB pattern whose every page names its index and the generation that last wrote it and most of which lies past 4 GiB of guest memory, where Cloud Hypervisor maps it apart from the first 3 GiB, the sha256 of a file in `/dev/shm`, two loops that take, check and free 64 and 16 MiB through every save and wake, a kernel log with no trouble. Its memory must be a private mapping of the saved file, each save of a woken guest must write under a quarter of the guest's memory to the disk, and the file must stay under half the guest's memory and 100000 extents. On the saves of cycles 2, 7 and 12 the guest lists its free frames and is paused, all of its memory is read through the monitor, the frames are punched, the guest is saved and the new file is read from the disk: a page may differ only if its frame was listed free and it reads as zero. Three controls must fail: the generation check after a wake from the save before the last, a wake from a memory file cut to half its length, and both the page check and the woken guest after a punch from a range table shifted by 256 MiB |
| `internal/scheduler` | `TestKVMHelperOtherLogin` and `TestKVMHelperTwentyStarts` in `kvm_helper_count_test.go` | `TestKVMHelperOtherLogin`: beside a real session with a subsession in its VM, the placement of a subsession under another made-up login of the member answers a VM of its own because the login is not the session's; a session launched on that login with no session to run beside runs on it in a VM of its own with no place; each of the three counts as one awake session. That a subsession's launch follows the placement's answer is `TestASubsessionsPlaceIsDecidedWithTheLoginItsLaunchEndsOn` in `internal/children`. `TestKVMHelperTwentyStarts` times 20 starts beside one session, from the launch to the first turn's start, then 20 in a VM of their own, logs each time, the agent start's `total_ms`, the placement and both medians, and fails over a median of 5 s beside the session; it skips unless `CLOUDFIELD_HELPER_STARTS_FULL=1` |
| `internal/scheduler` | `TestKVMHelperPublishesUnbornHead` and `TestKVMHelperPublishesOnAnOlderGuest` in `kvm_helper_unborn_test.go` | `TestKVMHelperPublishesUnbornHead`: beside a real session whose checkout's HEAD names no commit, a subsession's report, a fetch and its end each publish its branch in the workspace's repository, and the session's HEAD stays as it was. `TestKVMHelperPublishesOnAnOlderGuest`: with `CLOUDFIELD_VM_TEST_OLD_HELPER_SERVER` set to an `cloudfield-server` that runs helpers, from before `RefreshObjects`, a session VM booted on that server's helper answers the call as an older guest and a subsession's report still publishes its branch; it skips without the variable |
| `internal/scheduler` | `TestKVM...` in `kvm_test.go` | An Enhanced session of the mock agent, launched by the scheduler on the VM runtime; needs Docker too: the agent killed mid-session restarts with its conversation, commands that fill the session's memory are killed before the agent, also a Standard session's, the agent starts a process during a fork bomb, and beside one whose processes stay, and answers after a memory bomb, and, in a session whose checkout is on a VM disk, a write to `/tmp` past a 512 MiB `RunDiskBytes` fails with `No space left on device` while a write and a commit in the checkout still work until the checkout fills too; the session keeps its VM, agent and turn, nothing commits its work, and after `rm`, once the host's measure has fallen, a `/tmp` write works (`kvm_disk_limit_test.go`); and a scoped session over a home of made-up files reads its agent's login and no other, keeps a dotfile it writes on its own disk, is stopped at its mark with no memory saved and starts again from its disks (`kvm_scoped_test.go`) |

It needs root on a Linux x86-64 host with `/dev/kvm`, `cloud-hypervisor`,
`qemu-img`, `mkfs.ext4`, `filefrag`, `mkfs.xfs` (the `xfsprogs` package),
`virtiofsd` at `/usr/libexec/virtiofsd`, systemd, iptables and network
access to pull images. `sudo cfd-server vm install --vm-kernel
dist/cloudfield-vmlinux-x86_64 --data-dir <a directory on XFS with reflink>`
installs all but `xfsprogs` the way a server does, as CI's `kvm` job does.
`vm install` refuses a data directory that is not on XFS with reflink,
with `clone a file in <directory>: operation not supported` on ext4, so on
such a host make one for it first, 1G is enough, and pass its mount point
as `--data-dir`:

```sh
truncate -s 1G data.xfs && mkfs.xfs -q -m reflink=1 data.xfs
sudo mkdir /mnt/cloudfield-data && sudo mount -o loop data.xfs /mnt/cloudfield-data
```

Session VMs need their data directory on XFS with reflink
([install.md](../docs/install.md#hosts-for-vm-sessions)), so the target makes one:
a sparse file of `KVM_DISK` under `$TMPDIR`, formatted and mounted over the
test directory for the run. A host whose own filesystem is ext4 needs
nothing else. `make test-kvm` fails, naming what is missing,
rather than skip. It runs only the tests named `TestKVM...`: the
unit tests already run in `make test`, and the helper's reap every child of
the test binary, the VM monitor's too. The `internal/runtime/vm` tests write
the host's huge page settings as a server does
([install.md](../docs/install.md#hosts-for-vm-sessions)) and leave them so until a
reboot: `shmem_enabled` at `advise` and `khugepaged/max_ptes_none` at 0.
Where `shmem_enabled` reads `deny` they write neither, and
`TestKVMGuestMemoryUsesHugePages` and
`TestKVMReturnedGuestMemoryStaysWithTheHost` skip. Build the kernel first:

```sh
make kernel
sudo env "PATH=$PATH" "HOME=$HOME" make test-kvm
sudo env "PATH=$PATH" "HOME=$HOME" make test-kvm KVM_RUN='^TestKVMHelper$' KVM_SKIP='./internal/vmimage ./internal/runtime/vm'
```

| Variable | Default | Meaning |
| --- | --- | --- |
| `KVM_KERNEL` | `dist/cloudfield-vmlinux-x86_64` | The guest kernel |
| `KVM_IMAGE` | `ghcr.io/3xdevops/cloudfield-standard:latest` | The image the store and helper tests boot; the engine tests boot `ubuntu:24.04` |
| `KVM_RUN` | `^TestKVM` | Passed to `go test -run` |
| `KVM_SKIP_TESTS` | none | Passed to `go test -skip` |
| `KVM_SKIP` | none | Packages to leave out |
| `KVM_DISK` | `48G` | The size of the XFS the tests run on, a sparse file |
| `KVM_SHARD` | none | One shard of the table below; it sets the three above |
| `KVM_TIMEOUT` | `40m` | Passed to `go test -timeout`; a CI shard uses `25m`, under its job's 30 minutes |

CI's `kvm` job runs the tests in twelve shards, each on a runner of its own
and one package at a time there. A shard is the tests it names, so
`make test-kvm KVM_SHARD=memory` runs on your host what that runner ran:

| `KVM_SHARD` | Package | Tests, each after `TestKVM` |
| --- | --- | --- |
| `sleepwake` | `internal/runtime/vm` | `SleepWakeChain` |
| `checkout` | `internal/runtime/vm` | `BootForCaptureCommitsAStoppedVMsWork`, `CheckoutLivesOnTheVMDisk`, `GitServiceBesideAFullSession`, `PreparedCheckoutDiskOutlivesItsLastCheckout`, `DockerAnswersRightAfterLaunch` |
| `memory` | `internal/runtime/vm` | `ColdMemoryReturnsToTheHost`, `BuildCacheReturnsToTheHost`, `SaveWritesOnlyWhatTheSessionUses`, `IdleMemoryAtBootCeilings`, `ASparesSwitchAtProductionSize` |
| `mid` | `internal/runtime/vm` | `GuestConsoleFloodStaysBounded`, `BrowserInTheSessionVM`, `BrowserPagesSurviveASave`, `Network`, `SaveOfAFullVMNeverReachesTheUnitsMemoryLimit`, `ASaveKeepsItsLiftedMemoryLimitWhenSystemdAppliesTheUnitAgain`, `AResumeAfterASnapshotGivesTheUnitItsMemoryLimitBack`, `ASwitchedSpareIsTheSessionAColdStartMakes`, `AGuestWithAnOlderHelperSleepsAndWakesUnpunched` |
| `state` | `internal/runtime/vm` | `LoginFilesAreCurrentAcrossVMs`, `SavesAVMAnOlderServerLeftPaused`, `DiskUseFollowsWhatTheGuestKeeps`, `ClosedSessionStartsAgainFromItsDisks`, `GuestFullOfMemoryKeepsItsVM`, `HomeReadsFast`, `CacheStartsFromTheMembersLastSession`, `SaveEnvironmentWhileTheTerminalRuns`, `TeamSessionKeepsNamedValuesOnItsDisks`, `APinnedLoginRewriteIsNeverEmpty`, `ACaptureTakenBackHaltsTheSessionInMemory` |
| `vm-rest` | `internal/runtime/vm` | Every test no row above names, which is where a test with a new name lands |
| `scheduler-claim` | `internal/scheduler` | `ALaunchClaimsAPausedSpare` |
| `scheduler-mid` | `internal/scheduler` | `EnhancedAgentOutlivesCommandsThatFillTheSessionsMemory`, `IdleSessionHaltsInMemoryAndWakesAtOnce`, `AReleaseRemovesAHaltedVMAndResumeBuildsOne`, `AClaimReturnsBeforeItsAgentTakesTheTask`, `DiskLimitFailsWritesAndKeepsTheSession`, `ARestartTakesUpHaltedSessions`, `ARestartKeepsAHaltedSpareForTheNextLaunch`, `ServerStopDoesNotWaitOnHaltedVMs`, `AHaltedSpareIsRemovedWithoutItsGuest` |
| `scheduler` | `internal/scheduler` | Every test no `scheduler-` row names, which is where a test with a new name lands |
| `workerdisks-export` | `internal/workerdisks` | `WorkerDisksExportAFinishedSessionThroughItsMachine` |
| `workerdisks` | `internal/workerdisks` | Every test no `workerdisks-` row names, which is where a test with a new name lands |
| `packages` | Every other package | All of them, which is where a new package lands |

The lists are the `KVM_TESTS_...` variables in `vm.mk`: change both
together. `make test-scripts` (`scripts/kvm-shards-test.sh`) fails when a
test is in no shard or in two, when a list names a test that does not
exist, or when `kvm.yml` runs other shards than `vm.mk` defines.

The target builds the test binaries and `cloudfield-server` with
`CGO_ENABLED=0`: the binaries also run inside the VMs, where there are no
libraries. It builds them, and keeps the disks, in a new private directory
under `$TMPDIR` (default `/tmp`), the mount point of that XFS, and unmounts
and removes both at the end: root runs that
server, so no other user may be able to replace it. A VM in the default run gets at most 5 GiB.

`TestKVMASaveKeepsItsLiftedMemoryLimitWhenSystemdAppliesTheUnitAgain` runs
`systemctl daemon-reload` during a save only when
`CLOUDFIELD_VM_TEST_DAEMON_RELOAD` is set, as CI's `kvm` job sets it. A reload
applies the settings of every unit on the host again, so leave it unset on
a host that runs sessions.

One test runs only when asked, three more variables shape the sleep and
wake chains, and one sizes the git service test:

| Variable | Test |
| --- | --- |
| `CLOUDFIELD_VM_TEST_LONG_CHAIN=<cycles>` and `CLOUDFIELD_VM_TEST_LONG_CHAIN_MIB=<MiB>` | `TestKVMSleepWakeLongChain` saves and wakes one VM that many times, 110 at least, and fails if the median save or wake of the last 50 cycles is over 1.25 times that of cycles 11 to 60, the memory file after the last cycle over 1.25 times its size after cycle 50, or its extents over 100000. `gh workflow run kvm.yml --ref <branch> -f long_chain=300` runs it on a 2 GiB and an 8 GiB VM; give `make test-kvm` a `KVM_TIMEOUT` to match. |
| `CLOUDFIELD_VM_TEST_LONG_CHAIN_VMS=<n>` | `TestKVMSleepWakeLongChain` runs that many such VMs at once, each through all the cycles. |
| `CLOUDFIELD_VM_TEST_CHAIN_CPUS=<n>` | The VMs of `TestKVMSleepWakeChain`, `TestKVMSleepWakeLongChain` and `TestKVMAGuestWithAnOlderHelperSleepsAndWakesUnpunched` get that many vCPUs in place of 2. |
| `CLOUDFIELD_VM_TEST_CHAIN_MIB=<MiB>` | `TestKVMSleepWakeChain` gives its VM that memory limit in place of 5120. A session's default, 8 vCPUs and 8192 MiB, is `CLOUDFIELD_VM_TEST_CHAIN_CPUS=8 CLOUDFIELD_VM_TEST_CHAIN_MIB=8192`. |
| `CLOUDFIELD_VM_TEST_GIT_FILES=<n>` | `TestKVMGitServiceBesideAFullSession` edits that many files in place of 40,000. It logs how long each git step in the VM took, and when the server recorded the snapshot, measured from the last and the first object copy into the snapshot store it saw begin since the previous snapshot. |

On a KVM host without Go, build on your machine, copy the directory over,
and run each test binary there with the variables `make test-kvm` sets.
`CLOUDFIELD_VM_TEST_DIR` must be on XFS with reflink; on any other filesystem
make one first:

```sh
truncate -s 48G kvm.xfs && mkfs.xfs -q -m reflink=1 kvm.xfs
sudo mkdir /mnt/cloudfield-kvm && sudo mount -o loop kvm.xfs /mnt/cloudfield-kvm
```

Then, with `CLOUDFIELD_VM_TEST_DIR=/mnt/cloudfield-kvm/engine`:

```sh
CGO_ENABLED=0 go test -c -tags kvm -o kvm/ ./internal/vmimage ./internal/guest/helper ./internal/runtime/vm
CGO_ENABLED=0 go build -o kvm/cloudfield-server ./cmd/cloudfield-server
cp dist/cloudfield-vmlinux-x86_64 kvm/
scp -r kvm <host>:

# on the host, in kvm/; then the same for helper.test and vmimage.test
sudo env CLOUDFIELD_TEST_KERNEL="$PWD/cloudfield-vmlinux-x86_64" \
  CLOUDFIELD_TEST_IMAGE=ghcr.io/3xdevops/cloudfield-standard:latest \
  CLOUDFIELD_VM_TEST_KERNEL="$PWD/cloudfield-vmlinux-x86_64" CLOUDFIELD_VM_TEST_DIR=/mnt/cloudfield-kvm/engine \
  CLOUDFIELD_VM_TEST_SERVER="$PWD/cloudfield-server" ./vm.test -test.run TestKVM -test.v
```

A test that is interrupted can leave a VM behind: `systemctl list-units
'cloudfield-vm-*'` lists the engine's, and `pgrep -a cloud-hypervisor` the
others.

## Windows

CI's `windows` job builds, vets and tests the client packages on Windows.
The `windows-install` workflow's `install-test` jobs run
`scripts/install-test.ps1` under Windows PowerShell 5.1 and PowerShell 7. You
can run it on your own Windows machine
with Go installed; it restores your `PATH` and environment when it ends:

```powershell
powershell -NoProfile -File scripts/install-test.ps1
pwsh -NoProfile -File scripts/install-test.ps1
```

`scripts/install-smoke.ps1` and `scripts/update-smoke.ps1` install, update
and launch the real app under Defender. They change Defender settings, the
Start Menu and the registry, so they refuse to run unless
`GITHUB_ACTIONS=true` and `RUNNER_ENVIRONMENT=github-hosted`. When one
fails, `scripts/defender-diagnostics.ps1` prints Defender's detections in the
job log. The screenshots are uploaded as `windows-desktop-*` artifacts.

The clients those jobs build embed the dashboard that the workflow's
`dashboard for the Windows jobs` job builds once on Linux from the same
commit. `.github/actions/dashboard-artifact` waits for that run's
`windows-dashboard` artifact and unpacks it into `web/dist`, and fails when
the build ended without one. When the download fails, it logs a warning and
downloads once more after 10 s: GitHub's artifact service can list an
artifact and, a moment later, not find it by id
([actions/download-artifact#505](https://github.com/actions/download-artifact/issues/505)).

When `update-smoke.ps1` cannot move `cloudfield.exe` because another process
holds it open, it prints the processes Windows Restart Manager names and
waits up to 30 s for them to close it. It fails if Restart Manager names no
process, or if the move still fails after the wait.

Before they run, `scripts/windows-defender.ps1 -Mode Prepare` removes the
runner image's Defender exclusions and adds one for GitHub's own agent,
`provjobd.exe*` in the runner user's Temp. On `windows-11-arm`, Defender
flags that agent as `Trojan:Win32/Gracing.I` and removes it; the job then
hangs until GitHub fails it with "The hosted runner lost communication with
the server".

The update job passes `-FakeRelease` to `Prepare`, which adds a second
exclusion: the path of `fake-release.exe`, the stand-in for GitHub's release
host that the job builds from `internal/selfupdate/releasetest/cmd/fake-release`
and `update-smoke.ps1` runs. It is a test fixture that is never shipped.
Without the exclusion, Defender's cloud protection can name a new build of it
`Trojan:Win32/Bearfoos` about 45 s after it starts, then quarantine the file
and end its processes within 90 s; every update from then on fails with
`proxyconnect tcp ... actively refused`. A path exclusion covers that one
file only: the files it serves and the `cloudfield.exe` that downloads them are
scanned as before. `update-smoke.ps1` refuses to run unless these two
exclusions are the only ones, and fails on any Defender detection made while
it runs. Nothing Cloudfield ships is excluded.

GitHub's runners can restart Defender after boot, even after it has answered
as ready. `Prepare` passes on one snapshot of `Get-MpComputerStatus` and
`Get-MpPreference` in which protection is running and every setting and
exclusion is as above. A wrong setting or a changed exclusion fails at
once, even in a snapshot where protection reads off, and so does a disabled
`WinDefend` service. While Defender restarts, the status can read protection
off, and cmdlets and `MpCmdRun.exe` fail with `0x800106ba`. Until 5 minutes
after the script starts, it retries a snapshot whose settings and exclusions
are right but whose protection reads off, a failure that carries
`0x800106ba` or `0x80070652`, and any error from reading Defender's status
while waiting for it to answer as ready. Each snapshot is printed to the job
log, with Defender's platform and service versions; when protection still
reads off at that limit, the failure names the `WinDefend` service status.
The limit is read after a failed attempt, so the last attempt can start up
to 10 seconds past it.
`Prepare` starts a stopped `WinDefend` service. Before their own final
Defender checks, `install-smoke.ps1` and `update-smoke.ps1` run
`windows-defender.ps1 -Mode Verify`, then read Defender's detections.
`Verify` makes the same check with the same wait, records no detection
baseline and starts nothing: a stopped service fails at the limit with its
status. `install-smoke.ps1` scans its install again, after `Verify`, only
when `MpCmdRun.exe` exits non-zero with `0x800106ba` in its output, and
starts no scan more than 5 minutes after the first.

`scripts/windows-defender-test.ps1` checks those rules with every Defender
cmdlet replaced by a stub, so it needs no Defender and runs on Linux too:

```powershell
pwsh -NoProfile -File scripts/windows-defender-test.ps1
```

## How CI runs the suites

The `CI` workflow (`.github/workflows/ci.yml`) runs on every pull request,
every merge queue entry, every push to `main` or a `release/X.Y` hotfix
branch and nightly on `main` at 08:00 UTC. A pull request, draft or ready, runs `changes`, `audit`, `lint`,
`script-tests`, `build-and-test`, `unit-tests`, `store-tests` and
`dashboard`. Every other job lives in
`.github/workflows/ci-suite.yml`, which `ci.yml` calls as the `suite` job, so
a run that skips them shows one skipped `suite` check; in a run that calls it
each job shows as `suite / <job>`.

The `CI ready` workflow (`.github/workflows/ci-ready.yml`) runs the six
`integration` jobs and `dashboard-e2e` on a branch when someone starts it:
`gh workflow run ci-ready.yml --ref <branch>`. Nothing starts it by itself,
because the merge queue runs the same jobs on every entry; run it before
queueing a change whose failure there would hold up the entries behind it,
such as a change to those jobs. Its checks show as `suite / <job>` and none
is required. A second run on the same branch cancels the first.
It never runs `kvm` (it passes `vm: false`), so it proves nothing about the
VM tests; the merge queue does, for a change in the `vm` mode below, and so
do a hand run of `kvm.yml` (`gh workflow run kvm.yml --ref <branch>`) and
[`make test-kvm`](#vm-tests) on a KVM host.

The merge queue runs the jobs a change is likely to break: the pull request
jobs, the six `integration` jobs and `dashboard-e2e`, on the merge result,
before `main` moves. It also runs `kvm`, which boots VMs, when the change can
affect the VM tests (the `vm` mode below). It leaves `arm64`, `edge-image`,
`windows`, `windows-install` and `release-build` to the push to `main` that
follows: they failed queue runs for reasons that were seldom the change (a
package mirror's rate limit, a Windows runner), each such failure rebuilt
every entry behind it, and they held most of the hosted runners a queue run
used. A change that breaks one of them therefore reaches `main`, and the
push's red `CI gate` is what says so; no nightly or release is built from a
commit whose push run failed.

The queue moves `main` to the commit it tested, so a push to `main` reuses
that verdict: `scripts/ci-queue-verdict.sh` finds the merge queue run on the
same commit that completed with conclusion success and whose `CI gate`
passed, and the push runs `changes`, whose summary links that run, `audit`, the jobs
the queue left to it (`arm64`, `edge-image`, `windows`, `windows-install`,
`release-build`) and `CI gate`. The push runs every job when no such run exists, when a lookup
fails, when the push touches 300 files or more (GitHub's compare limit), or
when it changes a file a cache key hashes (`ci-classify-areas.sh caches`).
Caches save only from runs on `main`, because a merge queue run's caches are
scoped to its own queue branch. The Go compiler and test result cache that
the Linux amd64 jobs restore is refreshed on every merge all the same: the
queue run's `build-and-test` uploads it as an artifact named for its cache
key, and the push that reuses the verdict downloads it in `changes`, saves it
as a cache on `main` and deletes the ones it replaces. A failure there leaves
the older cache in use and does not fail the push. Every other cache is
refreshed by the nightly run and by a push that runs every job, so a session
restores those up to a day old; the jobs the queue leaves to the push save
none on a push that only follows a queue run. One of them is `lint`'s own compiler cache:
only `lint` builds golangci-lint, compiles every package without the race
detector for it, and vets the client for Windows and macOS. The nightly run
also
tests `main` against the newest agent CLIs and the latest published release;
its result gates nothing, so read a red nightly `CI gate` on the `main` tip
yourself. A merge queue run re-run after its push reused it does not change
that push's verdict: re-run the push session too. A push to a `release/X.Y`
branch never reuses a verdict and runs every job, the VM tests included; a
hotfix release reads that run.

`CI gate` is the one required check: it passes when
every other job passed or was skipped by its own rule, and fails when any
failed or was cancelled. In the merge queue the gate counts a skipped job as
not passed, since a cancellation can leave a job skipped; the jobs the queue
leaves to the push are inside `suite`, which reports one result. A
new job in `ci.yml` must be added to its `needs` list to gate `main`; a job
in `ci-suite.yml` gates it through `suite`.

`main` takes changes through a merge queue. `gh pr merge <n> --squash` adds a
ready pull request whose `CI gate` passed; the queue batches up to five
entries, runs the jobs above on each batch's merge result, and moves `main`
only when that run's `CI gate` passes. Each queue run's `changes` job first
cancels the runs of groups the queue has discarded, so they stop holding
runners. The `queue-fail-fast.yml` workflow (`scripts/ci-fail-fast.sh`)
cancels a queue run at its first failed job, so `CI gate` fails then instead
of after every other job ends; a pull request run reports every failure. As
a workflow of its own, it lets the run it watches finish as soon as
`CI gate` does.

In the merge queue a Go test or a dashboard unit test that fails runs once
more, and passes the job when the rerun passes. CI's `go test` commands go
through `scripts/go-test-ci.sh` (gotestsum), and `web/vitest.config.ts` sets
`retry`. There is no rerun after a data race, or when more than two tests of
one `go test` command failed, and a package still fails when its first run
failed outside its tests or its test binary stopped during a test: some of
its tests never ran. Each test that passed only on its rerun is a
`passed only on a rerun` warning among the run's annotations, which is where
flaky tests now show up. Pull request, `main` and nightly runs fail at the
first failure, and so do the VM tests and `make test-integration-apart` in
every run. Every CI run goes through gotestsum, not only the queue's,
because `go test -json` caches its results apart from plain `go test`'s.

In the Docker-heavy jobs, the runner's Docker daemon and
the buildx builders pull Docker Hub images through `mirror.gcr.io` and fall
back to Docker Hub, so a Docker Hub outage alone does not fail them. The
job that installs Ubuntu packages on a hosted runner
(`release-build`) first runs `.github/actions/apt-mirrors`; `dashboard-e2e`
instead tries Playwright's install up to three times. The action asks
`archive.ubuntu.com`, `azure.archive.ubuntu.com` and
`mirrors.edge.kernel.org` for the release's `InRelease` file, 5 s each, and
writes `/etc/apt/apt-mirrors.txt` with the ones that answered first, in that
order. It also sets apt's timeout to 5 s with no retry of the same mirror, so
a mirror that goes silent later costs 5 s a file before apt uses the next.
`TestDockerSystemdTmpfilesLeavesTheSharedHome` in `internal/runtime` installs
packages while it builds its own image, so its Dockerfile sets the same apt
timeout and orders the same three mirrors by asking each for `InRelease` with
`/usr/lib/apt/apt-helper download-file`. That build reaches the mirrors over
http, where a silent one costs 10 s a file. The test fails after 3 minutes
with the build's output instead of running into `go test`'s limit.

A job that does not go through `azure-job.yml` (below) runs on a
GitHub-hosted runner: `ubuntu-latest` and `ubuntu-24.04-arm` for the Linux
jobs, `windows-latest` and `windows-11-arm` for the Windows ones. Outside contributors' runs wait for a maintainer's approval
(`gh api repos/3xDevOps/cloudfield/actions/permissions/fork-pr-contributor-approval`
reports `all_external_contributors`; organization members and repository
collaborators are not asked). A fork can edit the workflows, so read its
`.github/` changes before approving. The release workflow builds the browser and
standard images without a build cache, so no cache another workflow wrote
reaches a published image.

On a hosted runner the six `integration` jobs, `arm64` and `dashboard-e2e`
delete about 22 GB of toolchains preinstalled on the runner
(`.github/actions/free-disk`); an Azure runner has the room. The deletion
runs as the systemd unit `free-disk` while the job restores its caches, and
in `arm64` while it builds its images too. A later step waits for it, before
the job's commands in a job that goes through `azure-job.yml`, prints
`df -h /` and fails the job if `rm` failed.

| Job | Sessions | Locally |
| --- | --- | --- |
| `audit` | `scripts/public-audit.sh` | `make public-audit` |
| `lint` | Formatting, workflow lint, `make lint` (golangci-lint, which includes `go vet` and shadow, then `make vet-client`, `go vet` of the client and the packages it is built from for Windows and macOS); `make vulncheck` as advice on every session that is not a pull request's | `make fmt-check lint-workflows lint` |
| `script-tests` | The script and native hook tests | `make test-scripts test-native-hooks` |
| `build-and-test` | Unit tests with `-race`, except `internal/store` and the packages of `unit-tests`, and the tests of the `wire/` module (`make test-wire`), which `make test` runs when it is given no `TEST_PKGS`; then `make build` | `make test TEST_SKIP="..." build`, with the packages `ci.yml` skips |
| `unit-tests (scheduler 1/2)`, `(scheduler 2/2)`, `(sshd)`, `(gitengine 1/2)`, `(gitengine 2/2)`, `(cli)`, `(server)` | The unit tests of the packages `.github/unit-test-packages.env` lists as `SCHEDULER_PKGS`, `SSHD_PKGS`, `GITENGINE_PKGS`, `CLI_PKGS` and `SERVER_PKGS`, with `-race`; two processes at once on each runner for the first four lists, one for the last | `make -j2 -O test-shards-1of2 TEST_PKGS="..."` and `test-shards-2of2` for the scheduler and gitengine lists, `test-shards` for sshd and cli, `make test TEST_PKGS="..."` for the last |
| `store-tests` | `internal/store`'s unit tests, always with `-race`, in four processes, two at once | `make -j2 -O test-store` |
| `integration (server-rest, browser)`, `integration (server-restart, server-flows)`, `integration (scheduler, other packages)`, `integration (server-chaos, smoke)`, `integration (agents)`, `integration (gitengine)` | [Integration tests](#integration-tests), the [smoke tests](#real-agent-smoke-tests), [real agents against a mock model](#real-agents-against-a-mock-model) and [the browser companion](#the-browser-companion), on amd64 | See the table under Integration tests |
| `arm64` | Standard and browser image builds, smoke tests and browser runtime tests on arm64 | Same commands on an arm64 host |
| `dashboard` | `bun run test` in two shards, the first after `bun run typecheck` | `bun run typecheck` and `bun run test`, from `web/` |
| `dashboard-e2e` | [End-to-end suite](#the-dashboard-end-to-end-suite) in four shards | `make test-e2e` with [one shard's filter](#the-dashboard-end-to-end-suite) |
| `windows`, `windows (Defender scan of the release binaries)`, `windows-install` | [Windows](#windows); the scan job scans `release-build`'s Windows binaries with Defender once that job has ended, and the `windows-install` install (zip) and update legs package and launch the Windows desktop zip on amd64 and arm64 | |
| `release-build (binaries, desktop, android)` | `make release-binaries`, `cfd gui build` on Linux with and without Node on `PATH`, `make android` | `make release-binaries`, [Desktop shell](../CONTRIBUTING.md#desktop-shell), `make android` |
| `edge-image` | [The edge image](#the-edge-image) and [qualification](#edge-upgrade-qualification) | |
| `kvm`: `guest kernel`, then `make test-kvm (<shard>)` for each of [twelve shards](#vm-tests) | [VM tests](#vm-tests) on hosted runners, which have `/dev/kvm` (`.github/workflows/kvm.yml`) | `make kernel`, then `make test-kvm KVM_SHARD=<shard>` as root |

`.github/workflows/azure-job.yml` runs one Linux amd64 job on the
organization's own Azure runners when the run is trusted (a push to `main`, a
merge queue entry, a manual run, or a pull request from a branch of this
repository) and the repository variable `AZURE_RUNNERS` is `true`; any other
run uses a hosted runner. The `azure-trusted` runner group accepts only jobs
that file defines at `main`, so a pull request cannot move itself onto those
runners by editing a workflow. Its `size` input picks an Azure runner with
4, 8 or 16 CPUs, `node` adds Node and bun, `go-cache` names the compiler
cache lane to restore (`native` unless said), and `docker-cache` lets the
job's commands read, and on `main` write, the Actions cache for image builds.
`gh-token` gives the commands the job's read-only token as `GH_TOKEN`, and
`artifact-name` with `artifact-path` uploads one artifact after them, on a
pass or a failure.
A job that passes `group` stays on a hosted runner while the repository
variable `AZURE_HOSTED_GROUPS` lists that group. The `unit-tests` jobs pass
`unit`: they are no faster on Azure.
`script-tests`, `unit-tests`, `store-tests`, `dashboard`, the six
`integration` jobs and `dashboard-e2e` run through it, so their checks are
named `<job> / run`.

A pull request that changes only `docs/**` or root-level `*.md` files runs
`audit` and nothing else, unless it changes a Go file there,
`docs/agents.md` or `docs/harnesses.md`, which Go tests check. A Markdown file anywhere else counts as code.
`scripts/ci-classify-areas.sh` narrows the rest by area:

| Mode | Jobs | True for |
| --- | --- | --- |
| `go` | `lint`, `script-tests`, `build-and-test`, `unit-tests`, `store-tests` | Everything except `web/`, `android/` and `docs/`; within those, Go files, `web/public/`, `web/src/components/ui/agent-glyph.tsx`, `docs/agents.md` and `docs/harnesses.md` still count, because Go code embeds or checks them |
| `web` | `dashboard` | `web/`, `cmd/cloudfield/`, `internal/localgw/`, `internal/webgate/`, `go.mod`, `Makefile`, `.github/actions/`, `ci.yml` |
| `caches` | The full suite on a push to `main` | `go.mod`, `go.sum`, `.golangci.yml`, `.github/`, `images/`, the fonts and licence the browser image copies from `web/src/fonts/` and `web/public/fonts/`, the web and desktop package manifests and lockfiles, `web/.bun-version`, the Gradle files |
| `vm` | `kvm` in the merge queue and on a push to `main` | `internal/runtime/vm/`, `internal/vmimage/`, the packages the VM code runs (`internal/guest/`, `internal/acpkeeper/`, `internal/version/`, `internal/devexec/`, `internal/disk/`, `internal/egress/`, `internal/gitengine/`, `internal/rootfs/`), `images/kernel/`, the `kvm*_test.go` files, the files of `internal/runtime/` the VM engine shares (`session.go`, `stream.go`, `managed_exec.go`, `docker_image.go`, `docker_cgroup.go`), files named `vm*.go` or `*_vm.go` (and their tests) anywhere under `internal/`, the scheduler files that restart a killed agent and start its keeper (`acp_end.go`, `acp_keeper.go`), `go.mod`, `go.sum`, `vm.mk`, `kvm.yml` and `cmd/cloudfield-server/vm.go` |

VM code outside the VM packages goes in files named for the `vm` mode, so the
merge queue still runs `kvm` for it. `make test-scripts` fails when the KVM
tests compile a package that is neither in the list nor in the exclusions in
`scripts/ci-classify-areas-test.sh`, each with the reason it needs no VM run,
or when a test file with the `kvm` tag is outside the list. `make lint` builds
the VM tests on every pull request. The merge queue classifies the files
GitHub's compare lists between `main` and the group, because a group also
carries the entries ahead of it; a push compares with the commit before it;
past its 300-file limit, or when the lookup fails, `kvm` runs. The guest
kernel takes up to six minutes to build, so `kvm`'s `guest kernel` job gets
it once for every shard. It is an artifact named by a hash of
`images/kernel/` and the `make kernel` recipe: the job takes the one an
earlier push, scheduled or manual run on `main` uploaded, and builds only when
there is none. A run on `main` keeps its artifact for 30 days and the
nightly run renews it. It is not in the Actions cache, which is over its
size limit and evicted it within a day.

The classifier runs from the pull request's (or merge group's) base revision,
so a pull request cannot change its own classification, and a renamed file
counts by its old path as well as its new one. A failed classification runs
both. A skipped job reports as skipped, not failed. A newer push cancels a
pull request's run (`cancel-in-progress` for `pull_request` only); `main`
pushes and merge queue runs, whose concurrency groups are unique per commit,
always run to completion.

To run the edge image jobs on a pull request branch, with write access to the repository:

```sh
gh workflow run edge-image.yml --ref <branch>
gh workflow run edge-image.yml --ref main -f ref=refs/pull/<n>/head   # a pull request from a fork
```

To run the VM tests on a branch without the merge queue:

```sh
gh workflow run kvm.yml --ref <branch>
```

A failed `kvm` fails `suite` and `CI gate`, so a nightly failure reaches
whoever GitHub notifies about the scheduled run: the person who last changed
its `cron` line.

To rerun only the failed jobs of a session: `gh run rerun <session-id> --failed`.

## Running the Docker suites inside a session

You can work on Cloudfield from inside a Cloudfield run (an agent's container on
a Cloudfield server). Two things differ there.

A session sets `CLOUDFIELD_*` and `CLOUDFIELD_*` variables (`CLOUDFIELD_RUN_ID`,
`CLOUDFIELD_HARNESS`, `CLOUDFIELD_WORKSPACE_ID` and others, each also under
its `CLOUDFIELD_` name) that some tests read. `internal/coordcli` fails with them
set. Unset both names for the test command:

```sh
env $(env | grep -oE '^(CLOUDFIELD|CLOUDFIELD)_[A-Z_]*' | sed 's/^/-u /') make test
```

The Docker suites need a Docker daemon inside the session. On a server with
Sysbox ([environments.md](../docs/environments.md#docker-inside-sessions)) each session and
environment terminal has its own `dockerd`; check with `docker info`. Paths
the tests bind-mount resolve because the daemon and the test share one
filesystem, which is not true of the host's socket mounted into a container.

```sh
make test-integration                    # Go and git are in the standard image
make android                             # needs only the docker CLI and network
curl -fsSL https://bun.sh/install | bash # make test-e2e also needs Bun on PATH
(cd web && bun install --frozen-lockfile && bunx playwright install --with-deps chromium)
make test-e2e
```

To check Docker inside sessions on a Sysbox host, install Sysbox with
`sudo sh scripts/install-sysbox.sh`, then:

```sh
docker build -f images/standard/Dockerfile -t cloudfield-standard:ci .
sudo env "PATH=$PATH" "HOME=$HOME" \
  CLOUDFIELD_NESTED_DOCKER_TEST_IMAGE=cloudfield-standard:ci \
  make test-integration INTEGRATION_PKGS=./internal/runtime \
    INTEGRATION_RUN='^TestDockerNestedDocker$'
sudo sh scripts/nested-docker-smoke.sh cloudfield-standard:ci
```

`TestDockerNestedDocker` starts `dockerd` in a session container and runs a
container inside it; it skips unless `CLOUDFIELD_NESTED_DOCKER_TEST_IMAGE` names
an image that has `dockerd`. `scripts/nested-docker-smoke.sh` runs the
resource limit tests against a nested daemon. It pulls `busybox` and Python
images, so it needs network access.
