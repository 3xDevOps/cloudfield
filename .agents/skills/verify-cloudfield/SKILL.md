---
name: verify-cloudfield
description: Launch a private, throwaway Cloudfield instance from this checkout (server, `cloudfield gui` dashboard gateway, a signed-in test member and optionally a second one with their own gateway, a workspace and a scripted mock agent), drive the dashboard in dark-mode Chromium and the `cloudfield` CLI the way a person does, keep screenshots and transcripts as proof, and tear it all down. Use it to prove a dashboard, CLI or session change works in the real app, or to make the pictures for a pull request's "What it looks like".
---

# Verify Cloudfield

Cloudfield runs coding agents in sandboxes on a server. Terms used below:

- **server**: `cloudfield-server serve`, which owns the data directory and starts sandboxes in Docker.
- **gateway**: `cloudfield gui`, a loopback HTTP process on the person's machine that serves the dashboard and talks to the server over SSH. Its URL carries a bearer token.
- **member**: a person known to the server, who signs in with a GitHub account. A client config holds a **device** key registered at sign-in.
- **workspace**: a git repository on the server that sessions branch from.
- **session**: one agent working on its own branch in its own sandbox. **Enhanced** mode shows the agent's conversation in the dashboard's Chat; **Standard** shows its terminal.
- **environment**: the member's own sandbox, whose saved image new sessions start from.

`make build` produces `dist/cloudfield` and `dist/cloudfield-server`. Use `cloudfield` and `cloudfield-server` through the run's private `bin/` links. Installed short names are `cfd` and `cfd-server`. CLI startup tries to add missing aliases (`linkSecondName`, `cmd/cloudfield/secondname.go`). Permissions and existing files matter. Git ignores `dist/`.

## The hard rule: only drive an instance this skill started

Never drive, link to, restart or read the data of a server this skill did not launch. In the verification dashboard, never add or switch servers in its settings: the helper's link check is a snapshot, and a switch during a drive sends the next request to the other server. Do not run `cloudfield link`, `cloudfield-internal` or their aliases. Do not read the session runtime directories (including `/run/cloudfield`) or personal CLI settings (including `~/.config/cloudfield`). Do not open a dashboard URL you did not get from this helper.

The helper checks part of this rule:

- User commands acting on a run check `/tmp/cfv-XXXXXX`, directory and `meta.json` ownership, no group or other directory permissions, and matching creator, path and launcher uid. Moving a copy breaks the path check. `doctor`, `drive`, `cli` and `stand-in` also check `state.json`. Cleanup checks it if present. `copy-file` needs only run metadata.
- `cleanup` refuses while a `launch` is still starting the run (the run's `launching` file names a process that still runs: its pid and its start time from `/proc/<pid>/stat`, so the path you call the helper by does not matter). Only that launch aborts it: send it `SIGINT` or `SIGTERM` and it cleans up after itself.
- `stack` runs only when `launch` starts it, once, on the run directory it just made: it needs the launch's one-time value in its environment and refuses when `state.json`, `supervisor.pid` or `data/` already exist.
- `drive` and `cli` first check, as `doctor` does, that the recorded supervisor, server and gateway pids (both gateways in a run with a second member) still run this run's command lines on loopback, then that each gateway's `link.status` names this run's server, and refuse otherwise. `doctor` stops before sending the gateway token once one of those process checks fails, and before calling that gateway's backend if its link check fails; the stack's teardown skips asking a re-linked gateway what it owns.
- `cli` runs these `cloudfield` commands: `status`, `sessions`, `session`, `message`, `interrupt`, `answer`, `close`, `pull`, `reopen`, `memory`, `terminal`, `env`, `wait`, `logs`, `export`, `import`, `home`, `grant`, `adopt`, `agent login` and `agent logins`, and `member list` and `member color`, with `HOME` and `CLOUDFIELD_CONFIG_DIR` set to the run's test member. It refuses every other command (`link` and `gui` among them) and `message --attach`, which uploads a host file. `--as bob` runs it as the second member, with bob's `HOME`, `CLOUDFIELD_CONFIG_DIR` and clone. To allow another command, check that it takes no host path or outside address, add it to `allowedCommands` in `cfv.ts` and to the feature file that drives it. A command that takes a host path gets its paths confined in code, as `export` and `import` do (see [Files](#files)).
- A drive's `local()` calls only the gateway verbs that read: `link.status`, `daemon.status`, `edge.status`, `forward.status`, `sync.status`, `update.status`, `git.identity`. Other verbs are refused, including `link.apply`, `link.repo`, `link.switch`, `repo.push` and `forward.start` (`internal/localgw/local.go`).
- The stack starts with `env -i`, so it does not inherit the caller's session variables.

**Never share a Docker daemon with another Cloudfield server.** Most of what a server does in Docker is keyed on its own store: run containers by run id, environment images `cloudfield/member-<member-id>`, terminals and updaters by member id, dictation engines by install directory. Two shared resources matter here:

- The image sweep, at startup, during hourly maintenance and under disk pressure, untags from Docker only default standard and browser image tags tracked through the server's own `<data-dir>/scheduler/default-images` (`sweepUnusedImages`, `internal/scheduler/environment_save.go`). A server lists the standard tag only while it runs its build's default image, and a `ghcr.io/cloudfield-ai/cloudfield-browser` tag only after Docker created a browser companion from its build's default browser image; a build not made at a release tag uses `cloudfield/browser:test` instead. So this skill's server, started with `--standard-image busybox:1.36` from such a build, lists and removes no tag of either repository. The list says what a server used, not that no other server uses it: when two servers on one daemon both used a tag, the first to stop using it untags it while the other may still need it.
- Every server's egress proxy listens on the gateway of the shared network `cloudfield-egress`, port 3128 (`internal/egress/proxy.go`, `listen`), and the one holding it looks every session up in its own store; another server's sessions get `look up session ...` errors (`source`). A server binds it when it launches an egress-limited session, and at startup (`Resume`) only when a container on `cloudfield-egress` is one of its own runs. Two servers that both have egress-limited sessions still cannot share a daemon.

Use a dedicated daemon. Before it creates a run, `launch` checks for managed containers without a recognized test mount, containers it cannot inspect under that label, images from the repositories in `serverRepos` and listeners on the egress gateway's port 3128. See `otherServers` and `testRunPrefixes` in `cfv.ts`. The check only covers the names it lists. A passing check does not establish that the daemon is unused.

Use a machine or sandbox whose Docker daemon you know holds nothing else. An idle server with a custom standard image, no containers and no egress network can escape detection. Another test run can also block launch.

`launch` and `cleanup` also refuse when `DOCKER_HOST` or `DOCKER_CONTEXT` is set to anything else, or the current `docker context` is not `default`: the server, started with `env -i`, always uses `unix:///var/run/docker.sock`, and the helper pins its Docker calls to that default, so the checks, the server and `cleanup` see one daemon.

`cleanup` removes, after the run's containers and images, only the Docker volumes labelled `cloudfield.managed=true` whose `device` option (the bind path) lies under the run directory; an added login's sign-in leaves one per base directory. It never prunes volumes globally. A prior process or Docker failure skips volume removal. A partial removal may leave fewer volumes to retry.

### VM verification on a dedicated host

`launch` uses Docker. For a VM-specific run, use a disposable checkout and
pass `args: ['--session-runtime', 'vm', '--vm-kernel', kernelPath]` and
`standardImage: 'buildpack-deps:bookworm-scm'` in the options to
`startServer` in `cfv.ts`. Set `kernelPath` to the absolute path to the
installed guest kernel. Keep any existing `env` options. The image needs
Git. Put `export PATH="$HOME/.local/bin:$PATH"` in the test member's
`~/.profile` before starting a session with a stand-in.

Use a dedicated systemd host with [the VM prerequisites](../../../docs/server-admin.md#hosts-for-vm-sessions).
Check `test -r /dev/kvm && test -w /dev/kvm`, `xfs_info /tmp` for
`reflink=1`, and `df -h /tmp` for more than 10 GiB free plus image space.
The helper creates its data directory under `/tmp`.

After `$H cleanup "$RUN"`, check `systemctl list-units 'cloudfield-vm-*.service'`
for remaining monitors. Cleanup checks each local VM's systemd command for
the exact run directory before stopping its unit. If ownership cannot be
confirmed or a stop fails, it keeps the run. Inspect the reported unit with
`systemctl show --property=ExecStart <unit>`, resolve the failure and repeat
cleanup. Never stop units by wildcard.

## Surfaces

- **Dashboard** (primary): the web UI served by `cloudfield gui`.
- **`cloudfield` CLI**: the same server methods from a terminal. Use it as a second view of what the dashboard did.
- **`cloudfield-server`**: admin commands on the server host. `status` measures the configured server (see `DefaultDataDir` in `internal/server/server.go`). `config` works with the options file. The helper runs neither.
- **Inside a session**: what the agent sees (`/workspace`, `cloudfield-internal`). The mock agent replaces a real one, so prove agent-side behavior with prompts from [the mock agent](features/README.md#the-mock-agent), not by calling the session helper yourself.

## Prerequisites (once per checkout)

| Need | Command or check |
| --- | --- |
| Go (for `make build` and the mock agent) | `go version` |
| Bun, the version in `web/.bun-version` | `bun --version` should match `cat web/.bun-version` |
| Node.js 22 or later (`Makefile` checks that Node exists, not its major version) | `node --version` prints `v22` or higher |
| Dashboard dependencies | `cd web && bun install --frozen-lockfile` |
| Chromium for Playwright | `cd web && bunx playwright install --with-deps chromium` as in CI |
| Docker daemon your user can reach on `/var/run/docker.sock` | `docker info --format '{{.ServerVersion}}'` prints a version, with `DOCKER_HOST` and `DOCKER_CONTEXT` unset |
| `busybox:1.36` | If the image is missing, Cloudfield tries to pull it when it creates the container. An offline daemon needs the image in advance. `cleanup` leaves it in place. |
| Build from this checkout | `make build` (writes `dist/cloudfield`, `dist/cloudfield-server`, `dist/cloudfield-edge`). The client and server embed the dashboard |
| Linux socket inspection | `ss -V` |
| If the caller cannot read Docker's `engine-id` | `sudo -n true` succeeds, or you are root. Why: see Launch |

Build in a clean shell without session variables (engineering/testing.md, "Running the Docker suites inside a session"). `go.mod` pins `go1.26.11`. If `docker info` fails, check the selected daemon and socket permissions. If the session has no daemon of its own, switch to a private test machine with Docker running. Verify the server version before building. Keep the socket private.

Rebuild with `make build` after every change to `cmd/`, `internal/` or `web/src`: the CLI serves the dashboard embedded at build time, so a stale `dist/` proves the old code. `launch` refuses a `dist/` built from another commit; it cannot see uncommitted edits, and `doctor` prints a note when there are some. A rebuild does not reach a running instance: run `cleanup`, then `launch` again.

## Launch

Use your own unprivileged account for these tests. The helper skips `sudo` for UID 0. Run from any directory.

```sh
H=<checkout>/.agents/skills/verify-cloudfield/control-cloudfield
$H launch                    # alice only
$H launch --second-member    # alice and bob
$H launch --scripted-assistant   # the claude assistant is the scripted acp-mock
```

In this order, it:

1. Checks that `dist/cloudfield` and `dist/cloudfield-server` report an abbreviation of the checkout's `HEAD` commit (`dist/cloudfield version` prints `<command> <version> (<commit>)` with the local command name. The commit length follows `git rev-parse --short`), that `docker` resolves to the default socket and answers, and that the daemon shows no other Cloudfield server (see the hard rule).
2. Checks that the evidence root is yours, creates the run directory `/tmp/cfv-XXXXXX`, writes `launching` (its own pid and start time) and `meta.json` (mode 600: your uid, the full commit, whether root steps use sudo, a one-time value that lets only this launch start the stack), then prints the run and evidence directories.
3. Links `bin/cloudfield` and `bin/cloudfield-server` to `dist/`. Builds `./internal/acphost/acpmock/agent` into `<run>/bin/acp-mock`, then `./internal/store/storetest/seedmember` into `<run>/bin/seedmember`. Each build runs in its own process group with `CGO_ENABLED=0` and `GOTMPDIR=<run>/go-tmp`. For each PID obtained, it rewrites `<run>/build.pid` with the PID and, when available, its start time.
4. Starts `cfv.ts stack` in the background, as root through `sudo -n` when needed. It reuses the e2e harness in `web/e2e/harness/`: `startServer` runs `cloudfield-server serve --data-dir <run>/data --addr 127.0.0.1:<port> --config <run>/server-options --standard-image busybox:1.36` with `CLOUDFIELD_FAKE_AGENT` and `CLOUDFIELD_NO_UPDATE_CHECK=1`. `startGateway` runs `cloudfield gui --json --port 0` with its own `HOME` and `CLOUDFIELD_CONFIG_DIR` under `<run>/alice/`. `seedRepo` and `seedWorkspace` create `<run>/repos/project`, sign member `alice` in as `super_admin`, create workspace `project` and push `main`. There is no edge, so the sign-in is written into the server's database: `internal/store/storetest/seedmember` adds the member, a GitHub identity and the gateway's device key with status `approved`, as a claim leaves it, and the gateway links by server id and the server's direct address (`edge.link`). The stack then copies the mock agent into the member's home on the server and registers it as agent `mock` (`agent.register`). With `--second-member` it then adds `bob` with `join` (`web/e2e/harness/setup.ts`), as the e2e specs do: a second `startGateway` under `<run>/bob/` is signed in the same way as a `collaborator`, and alice grants him every workspace she reaches, so bob is a `collaborator` of `project`; his own clone `<run>/repos/project-bob` (`cloneRepo`) is linked to the workspace with `link.repo`, the call behind onboarding's `Add remote`, and `mock` is registered for him too. With `--scripted-assistant` the server also runs with `CLOUDFIELD_FAKE_ASSISTANT=1`, and the mock agent is copied to `<run>/data/assistant/<member-id>/install/claude/node_modules/.bin/acp-mock` for each member, where the assistant container's `PATH` finds it; see [assistant-reads.md](features/assistant-reads.md).
5. Waits up to 180 s for `<run>/state.json`, then prints the server and gateway addresses and pids, the member id, the workspace id and the clone path, and the same for bob. The gateways' tokened URLs stay in `state.json` (mode 600) and are never printed. If the stack exits or the wait runs out, launch says which (the exit code or signal, or the 180 s limit), prints the last 30 lines of `<run>/stack.log` and runs `cleanup` itself. On success it removes `launching` just before it prints those lines.

Until it removes `launching`, launch owns the run. `cleanup` refuses with `launch <pid> is still starting <run>` and exits 1. To abort a launch, press Ctrl-C or send its pid `SIGINT` or `SIGTERM`: it stops the build's process group (`go` and its compile and link children), stops the stack if it has started (the stack handles `SIGTERM` once its handlers are installed before server start), attempts cleanup and exits 1. If launch itself was killed (`SIGKILL`), its `launching` file names a process that no longer runs (gone, or left as a zombie by a parent that does not reap it) and `cleanup` proceeds: it stops the build recorded in `build.pid` if that process still runs, then the stack.

The harness claims the server port in `/tmp/cloudfield-e2e-ports` from a random block between 10000 and 24999. The kernel picks each gateway's port. The stack matches the loopback address each gateway reports to the `gui --json` child that listens there, using `ss -H4ltnp src 127.0.0.1:<port>`. This distinguishes alice and bob even when both command lines say `--port 0`.

Check `uptime` before driving. Record the load if a drive times out.

**Why root.** Before admitting a launch, the server checks Docker disk use. `verifyLocalDocker` in `internal/runtime/docker_disk.go` calls `lstat` on `<DockerRootDir>/engine-id`. If the error contains `local daemon identity could not be verified`, check the path and directory permissions.

`launch` checks whether your user can read that file. If it cannot, the stack, `cli`, `stand-in` and `cleanup` run their root steps with `sudo -n`. In that case `doctor`, `drive` and `cli` also use `sudo -n ss` to see which root process owns each listener. The browser and the evidence stay with your user.

A refused check (the build's commit, the Docker selection, `docker info`, another server, `sudo -n`, an evidence root that is not yours) stops launch before it creates a run: there is nothing to clean up. A failure during build or stack startup (a failed build, a stack that does not become ready) ends in launch's own cleanup; retry as instructed if the run still has `meta.json`.

## Doctor

The version probe can add missing binary aliases. Run `doctor` before the first drive and again after unexpected behavior.

```sh
$H doctor /tmp/cfv-XXXXXX
```

Doctor prints `ok` or `FAIL` for each check. It checks the supervisor and server command lines and the server's loopback address. Each recorded gateway pid must still be a `gui --json` child of the supervisor listening on the loopback address in its dashboard URL. The commit from `dist/cloudfield version` must match both `HEAD` and the launch commit.

Only if those checks pass does doctor contact each gateway in turn. It checks that `link.status` points at this run's server, that the gateway answers its token (`GET /api/v1/capabilities`, version and commit), that `server.info` signs in as its member, that the member reaches workspace `project` and that agent `mock` is installed for them. Finally it checks that `docker info` answers. It ends with `worth driving` (exit 0) or `not worth driving` (exit 1). On a FAIL, clean up and launch again.

Doctor cannot see the browser. The sidebar shows `Not connected` when the member's display name is unavailable, including before `server.info` returns. `Loading session details…` concerns session data. Doctor reports a note if the load average exceeds the CPU count or `server.info` takes over two seconds. Wait for the load to drop and rerun `doctor`. A drive starts without waiting for the dashboard to connect. Its `expect` calls wait up to 30 seconds each.

## Drive

### Browser

```sh
$H drive /tmp/cfv-XXXXXX <script.ts> [--viewport desktop|phone] [--label name]
```

`drive` runs as your user. It loads `@playwright/test` from `web/node_modules`, opens headless Chromium with `colorScheme: 'dark'`, as Playwright's `Desktop Chrome` or `Pixel 7` (see the drive log for dimensions), with the timeouts of `web/playwright.config.ts` (30 s per action and per `expect`). It refuses to start when `DEBUG` turns on Playwright's log (a positive pattern starting `pw` or holding `*`) or `PWDEBUG` is nonempty: Playwright then prints each navigation's tokened URL where no redaction sees it. It records a video and calls the script's default export with:

| Name | What it is |
| --- | --- |
| `page`, `expect` | Playwright's page and `expect` |
| `open(query?)` | opens the tokened dashboard URL, adding `&<query>`, for example `open('run=' + id)` or `open('page=needs-you')` |
| `step(title, fn)` | awaits `fn`, logs `ok` with its time or `FAIL` with the error, and rethrows, so an uncaught failure ends the drive (attempts `failure.png`, exit 1) |
| `shot(name)` | saves `NN-name.png` and the page's ARIA snapshot `NN-name.aria.txt` |
| `rpc(method, params)`, `local(verb, params)` | a second view through the same gateway: `POST /api/v1/<method>` and `/local/v1/<verb>`; `rpc` throws for a string outside the dotted method syntax (`run.get`), since the method becomes the URL path; `local` throws for a verb that is not read-only (see the hard rule) |
| `file(name)` | the path of `name` in the run's `files/`, refused outside it (see [Files](#files)) |
| `cli(...args)` | runs `cloudfield <args>` through `$H cli` synchronously (no `await`), returns `{ code, stdout, stderr }`; it does not throw on a non-zero `code`. The wrapper writes combined CLI output to stdout |
| `note(key, value)` | writes `values.json`, known gateway tokens redacted in string values |
| `unreached(entry, reason)` | records an entry point this viewport cannot reach: logs `unreached: <entry>: <reason>`, adds it to `values.json` under `unreached`, and an otherwise successful drive's last line then reads `partial (N entry points unreached ...)` instead of `passed` (exit 0) |
| `viewport`, `state` | `desktop` or `phone`; `{ member_id, workspace_id, server_addr, repo }` |
| `bob` | in a run launched with `--second-member`, the second member: `{ page, open, rpc, local, cli, shot, member_id, repo }`, the same calls as alice's on bob's own gateway, page and clone. `page` is in its own browser context, so it shares no storage with alice's; `shot` saves `NN-bob-name`. `undefined` otherwise |

`rpc` answers are the protocol's JSON (`internal/protocol/wire.go`); for example a successful immediate `run.launch` answers `{ run: { id, ... } }`. `rpc` reaches every method the gateway proxies, `run.handoff` among them: `rpc('run.handoff', { run_id, to_member_id: bob.member_id })` gives alice's session to bob.

Write your scripts outside the checkout (for example in `/tmp`). [`drives/launch-session.ts`](drives/launch-session.ts) is a launch example, and [`drives/message-permission.ts`](drives/message-permission.ts) covers selected entry points of [message-and-permission](features/message-and-permission.md). Copy their shape:

```sh
$H drive /tmp/cfv-XXXXXX $(dirname $H)/drives/launch-session.ts
$H drive /tmp/cfv-XXXXXX $(dirname $H)/drives/launch-session.ts --viewport phone
```

[`drives/two-members.ts`](drives/two-members.ts) drives both members: alice launches a session and saves a private preference, bob sees the session but not the preference, and alice hands the session to bob from More → Hand off….

Prefer ARIA roles and names, route parameters and the mock agent's prompt strings, as the feature files list them. On a phone (`Pixel 7` has a coarse pointer) use `tap()`, and send from the composer with the `Send` button, because Enter adds a new line.

### Terminal

```sh
$H cli /tmp/cfv-XXXXXX [--as bob] -- cloudfield <command> [args]
```

It runs `<run>/bin/cloudfield` as the test member, with the clone `<run>/repos/project` as the working directory, so commands that need a workspace find `project`; `--as bob` runs it as bob, in `<run>/repos/project-bob`. It prints the output and appends `$ cloudfield ...` (`bob$ cloudfield ...` for bob), the output and `[exit N]` to `cli-transcript.txt` in the evidence directory. Bare `terminal` is interactive. By default there is no TTY. Use `terminal exec` for a command, or `status` or `stop` for control. Commands outside the allowed list (see the hard rule) are refused. Examples:

```sh
$H cli /tmp/cfv-XXXXXX -- cloudfield status
$H cli /tmp/cfv-XXXXXX -- cloudfield sessions
$H cli /tmp/cfv-XXXXXX -- cloudfield memory add --kind convention "Use bun in web/; never npm."
```

### Files

`export` and `import` read and write host files, so every file they touch lives directly in the run's own `<run>/files/` (mode 700, made on first use). `cfv.ts` parses their arguments itself (`cliargs.ts`) and passes the CLI a rebuilt argument list, so what it checked is what runs:

- A path is a bare file name (`--out notes.json` means `<run>/files/notes.json`) or an absolute path whose parent, after symlinks, is `<run>/files`. Names match `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`.
- Refused: a path outside, a relative path with a `/`, `..` or `-` as the file name, an absolute path whose directory does not resolve to `files/` (one through `..` that does resolve there passes), `/dev/stdin`, a symlink or directory in `files/`, a missing import file, a flag either command does not have (`--help` and `--` included), a repeated `--only` or `--out` (Boolean flags and import mappings can repeat), and `export` without `--out` unless `--dry-run` (the CLI's default writes into the test clone). An existing regular file passes `--out`, so the CLI's own refusal to replace it shows.
- When using sudo, `cli` tries to hand the exported file back to you (`chown -h`).
- A drive gets `file(name)`, the same check, for `download.saveAs(file(...))` and `chooser.setFiles(file(...))`; Chromium's downloads land in `<run>/downloads/`. The drive script is your own code, so this holds only while the script uses `file()`.

To transfer a test export on one machine, run the servers in sequence. Use the saved export because `copy-file` needs both run directories.

1. Export `a.json` in run A. Set `evidence_a` to the evidence directory printed at launch. Clean up run A and check that it saved `files/a.json` there.
2. Launch a fresh run B and run `doctor`. Set `run_b` to B's run directory. Before any drive, export or import in B, copy the test file.

   ```sh
   test -d "$run_b" && test -f "$evidence_a/files/a.json" &&
   mkdir -m 700 "$run_b/files" && install -m 600 "$evidence_a/files/a.json" "$run_b/files/a.json"
   ```

3. If `mkdir` reports that `files/` already exists, stop and check the run. Import `a.json` through `cli` in B only after the copy succeeds.

The argument checks have a test: `bun test ./.agents/skills/verify-cloudfield/` from the checkout. No CI job runs it.

## Evidence

Everything lands in `/tmp/cloudfield-verify-evidence-<uid>/<cfv-XXXXXX>/`, one root per user (`<uid>` is `id -u`), mode 700, which `cleanup` never removes. `launch` refuses when that root exists and is not yours.

- `<label>-<viewport>/` (mode 700): `steps.log` (each step, its time and result), `NN-name.png`, `NN-name.aria.txt`, `video.webm`, `values.json` after `note` or `unreached`, and best-effort `failure.png` on script failure; with a second member also `NN-bob-name.*`, `video-bob.webm` and `failure-bob.png`. A drive never reuses a directory: a second drive with the same label and viewport writes `<label>-<viewport>-2/`, then `-3/`, and prints the directory first. The label defaults to the script's file name without its last extension; `--label` takes one name of letters, digits, `.`, `_` and `-` with no leading dot.
- `steps.log` holds helper log calls. `2>&1 | tee -a <file>` also captures script output, which can contain secrets. Review it before sharing.
- `cli-transcript.txt`: CLI commands run after the checks, its output and exit code. For `export` and `import` it shows the rebuilt arguments, absolute paths included.
- `files/`: regular files from the run's `files/`, copied by `cleanup`.
- `server.log` and `stack.log`: copied by `cleanup` from the run directory.

A proof meets these standards:

- It goes the way a person goes: dashboard controls and `cloudfield` commands. `rpc` is for setup a journey is not about and for second views, never in place of the step being proven.
- It shows the action and the state after it: a shot before and after, not only the final screen.
- It checks the side effect from a second view: `run.get`, `cloudfield sessions <id>`, `memory.brief`, `docker images`.
- It names the feature id and the entry point used, and calls an unreached entry point a failure with the missing precondition, never "verified" through another path.
- It holds test data only and never a gateway token. Page screenshots do not include an address bar. The helper redacts known gateway tokens and `token=<value>` matches in step logs, ARIA snapshots, note strings and CLI transcripts. In a `finally` around browser shutdown it scans regular files under that drive's evidence directory for the exact gateway tokens, removes matches and fails. Treat a failed scan as unsafe. Review all artifacts separately, especially exports. A search for `token=` alone cannot prove safety. `state.json` holds the tokens and is scratch, removed by cleanup.

For a pull request's "What it looks like" (engineering/testing.md, "Pictures for a pull request"), drive each width separately in dark mode. Attach the screenshots and optional GIF directly to the PR description. Never commit the evidence or push a branch for it. See [Pictures for a pull request](../../../engineering/testing.md#pictures-for-a-pull-request) for the upload commands.

## Cleanup

```sh
$H cleanup /tmp/cfv-XXXXXX
```

Run it after every run, failed ones included. It acts only on what this run recorded or owns, never on a process name:

0. Refuses and exits 1 while a `launch` is still starting the run (see Launch). When the launch that made the run died, it first stops that launch's mock-agent build: the process group of the pid in `build.pid`, if that pid still has the recorded start time.
1. Sends `SIGTERM` to the recorded supervisor pid, after noting its child processes. The supervisor checks that its gateway still listens on the recorded loopback address and links to this run's server, then asks the server for its members and runs (`member.list`, `run.list`), stops the gateways, then the server (`SIGTERM`, `SIGKILL` after 10 s), then any child it started that had no handle yet (a launch aborted during startup), removes the containers `cloudfield-run-<run-id>` and `cloudfield-run-terminal-<member-id>`, the agent updater containers and the saved environment images `cloudfield/member-<member-id>:<tag>` of every member by tag, and deletes its own port claims in `/tmp/cloudfield-e2e-ports`: the files named for the 500 ports of its block that are regular files holding its pid, including ports it claimed but found taken and a claim an aborted startup left. After 120 s without exit, the supervisor is killed, and so are its remaining children if their command lines still match. Cleanup checks the recorded server separately for `serve`, `--data-dir` and the recorded directory. Even if the supervisor died, `cleanup` stops a recorded gateway only if its pid still runs `gui --json` and listens on its recorded loopback address.
2. Removes any container labelled `cloudfield.managed=true` that mounts a path under the run directory, and each member's `cloudfield/member-<member-id>` tags (`docker rmi <tag>`, never by image id).
3. Leaves `busybox:1.36` and the networks `cloudfield-agents` and `cloudfield-egress` alone for the next run to reuse.
4. Copies `server.log`, `stack.log` and the regular files in `files/` into the evidence directory; a log copy that fails is reported and cleanup goes on.
5. When a process of this run still runs, Docker cannot be asked, or a removal fails, it prints what is left, keeps the run directory (so the same command can run again) and exits 1. Otherwise it removes the run directory with `rm -rf --one-file-system` (as root when the run used root), `meta.json` last. Without root, when a session left root-owned files, it first hands the directory back to you with the harness's `reclaimOwnership` (a `busybox:1.36` container running `chown -R`). Failure before the last removal leaves `meta.json` for a retry. If the final removal fails after metadata is gone, cleanup refuses a retry. Inspect the reported path.
6. Prints whether any root-owned file is left in the checkout, and lists the evidence directory.

Check afterwards: `docker ps -a` shows no `cloudfield-run-` container from this run, `ls /tmp/cfv-XXXXXX` fails, and `git status --short` in the checkout is as before. State and evidence live outside the checkout. CLI startup can add aliases under the ignored `dist/`. Check your own script's effects too.

## What a session sandbox can run, and what the proof did not do

Use a Linux sandbox meeting the prerequisites. Without `/dev/kvm`, VM sessions (`--session-runtime vm`, `make test-kvm`) cannot run. These recipes use containers.

Every step below differs from a real installation. A behavior that depends on one is unverified until a run on a real host covers it:

- A stand-in `claude` (`stand-ins/claude`, a POSIX `sh` script installed into the member's `~/.local/bin` by `$H stand-in <run> claude`, which only the sign-in recipe runs) answers `claude auth login`, `claude auth login --console` and `--version` only; see [agent-sign-in.md](features/agent-sign-in.md).
- The mock agent (`acpmock`, scripted replies) stands in for Claude Code, Codex and the rest. No real agent login, model call, agent install (`agent.install`) or harness update is exercised. It is registered with `agent.register`, not installed. With `--scripted-assistant` it also stands in for the Assistant's Claude Code: the bridge, the tool socket, cards and server handlers are real, but no model chooses a call and no adapter install or Assistant sign-in runs.
- `busybox:1.36` stands in for the published standard image: do not assume `apt-get`, `git` or language tools are available.
- Container sessions stand in for VM sessions. Check the daemon separately for its runtime.
- A dev build from `dist/`, linked as `cloudfield` in a private `bin/`, stands in for an installed release: no `install.sh`, no systemd unit, no self-update, no `/etc/cloudfield/server.conf` (the options file is empty), and `CLOUDFIELD_NO_UPDATE_CHECK=1` turns off release checks.
- The server is a child process under `sudo` when needed, not the systemd service, on a loopback port instead of `:2222`.
- A loopback gateway in headless Chromium stands in for the desktop app, the Android shell, the edge and the tailnet dashboard. No edge sign-in, claim or invitation is exercised.
- The members are written into the server's database and linked through the gateway's `edge.link` by server id and direct address, not by signing in at an edge or clicking through the wizard, and the workspace comes from a local repository pushed with `repo.push`, not from GitHub. Publishing a pull request needs GitHub and is not reachable.
- At most two members, `alice` (`super_admin`) and, with `--second-member`, `bob` (`collaborator`); no `admin` or `viewer`, and no join by GitHub login or edge invitation.
- The Docker daemon is the sandbox's own and holds no other Cloudfield server; `launch` refuses the signs it can see of one (see the hard rule). Two verification runs, or a run beside `make test-e2e`, share the networks `cloudfield-agents` and `cloudfield-egress`, the egress proxy port and the host's memory and disk; only the first server to bind port 3128 serves egress-limited sessions, so test those with one run on the daemon.

## Helpers

| File | Invocation |
| --- | --- |
| `control-cloudfield` | `$H launch [--second-member] [--scripted-assistant]`, `$H doctor <run>`, `$H drive <run> <script> [--viewport desktop\|phone] [--label name]`, `$H cli <run> [--as bob] [--pty\|--send <text>] -- cloudfield <args>`, `$H copy-file <from-run> <file-name> <to-run>`, `$H stand-in <run> claude`, `$H cleanup <run>`. It finds `bun` on `PATH` or in `~/.bun/bin` and runs `cfv.ts`. |
| `cfv.ts` | The subcommands above, plus `stack`, which only `launch` starts. |
| `cliargs.ts`, `cliargs.test.ts` | The argument checks of `export` and `import` (see [Files](#files)) and of `cli`'s own flags, and their test. |
| `stand-ins/claude` | Copied by `$H stand-in <run> claude` to alice's `~/.local/bin/claude`; `launch` does not install it, because an installed `claude` joins New session's agent list. |
| `drives/launch-session.ts` | A drive script: `$H drive <run> $(dirname $H)/drives/launch-session.ts [--viewport phone]`. |
| `drives/message-permission.ts` | A drive script: `$H drive <run> $(dirname $H)/drives/message-permission.ts [--viewport phone]`. |
| `drives/export-import.ts` | Three checks expect old text in the section, dialog and download step. Follow [Export and import](features/export-and-import.md) to run a corrected copy. |
| `drives/two-members.ts` | A drive script for a run launched with `--second-member`: `$H drive <run> $(dirname $H)/drives/two-members.ts [--viewport phone]`. |
| `drives/readme-demo.ts` | A drive script that records the README demo video: `$H drive <run> $(dirname $H)/drives/readme-demo.ts`. Desktop only; see [engineering/media/README.md](../../../engineering/media/README.md). |

## Feature map

[features/README.md](features/README.md) lists the features, the baseline every recipe starts from, and the mock agent's prompts. A proof covers every entry point the feature file lists.

To keep the map honest as the app changes, use the `maintain-verification-skill` skill (`.agents/skills/maintain-verification-skill/SKILL.md`).
