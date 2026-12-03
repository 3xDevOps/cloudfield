---
name: verify-cloudfield
description: Launch a private, throwaway Cloudfield instance from this checkout (server, `cloudfield gui` dashboard gateway, a signed-in test member, a workspace and a scripted mock agent), drive the dashboard in dark-mode Chromium and the `cloudfield` CLI the way a person does, keep screenshots and transcripts as proof, and tear it all down. Use it to prove a dashboard, CLI or session change works in the real app, or to make the pictures for a pull request's "What it looks like".
---

# Verify Cloudfield

Cloudfield runs coding agents in sandboxes on a server. Terms used below:

- **server**: `cloudfield-server serve`, which owns the data directory and starts sandboxes in Docker.
- **gateway**: `cloudfield gui`, a loopback HTTP process on the person's machine that serves the dashboard and talks to the server over SSH. Its URL carries a bearer token.
- **member**: a person known to the server. The first one to link becomes `super_admin`.
- **workspace**: a git repository on the server that sessions branch from.
- **session**: one agent working on its own branch in its own sandbox. **Enhanced** mode shows the agent's conversation in the dashboard's Chat; **Standard** shows its terminal.
- **environment**: the member's own sandbox, whose saved image new sessions start from.

A dev build names the binaries `dist/aether` and `dist/aether-server`. An installed host links them as `cloudfield` and `cloudfield-server`, the names a person types. The helper puts `cloudfield` and `cloudfield-server` links to `dist/` in the run's own `bin/`, so every command in this skill uses the typed names.

## The hard rule: only drive an instance this skill started

Real people work on every other Cloudfield server, including the one your own session may be running on. Never drive, link to, restart or read the data of a server this skill did not launch. Do not run `cloudfield link`, `cloudfield-internal` or `aether-internal`, do not read `/run/aether`, `~/.config/aether` or `~/.config/cloudfield`, and do not open a dashboard URL you did not get from this helper.

The helper enforces this in code. Every subcommand except `launch` takes a run directory and refuses unless it matches `/tmp/cfv-XXXXXX` and holds the `meta.json` and `state.json` that `launch` wrote. `doctor` checks that the recorded pids still run this run's binaries on its data directory and ports. `cli` runs only `cloudfield`, with `HOME` and `AETHER_CONFIG_DIR` set to the run's test member. It refuses `link`, `init`, `gui`, `update`, `server`, `login`, `logout`, `edge`, `edge-ssh`, `servers`, `daemon`, `mcp`, `github` and `slack`, which re-point the profile, reach an outside service or replace a binary. The stack starts with `env -i`, so a Cloudfield session's `AETHER_*` variables never reach it.

**Never share a Docker daemon with another Cloudfield server.** Most of what a server does in Docker is keyed on its own store: run containers by run id, environment images `aether/member-<member-id>`, terminals and updaters by member id, dictation engines by data directory, and all ids are random. Two paths are not, so a private server on a daemon a real server uses can break that server's sessions:

- At startup and in its hourly sweep, the server untags every `ghcr.io/3xdevops/aether-standard` tag that its own store does not reference (`sweepUnusedImages`, `internal/scheduler/environment_save.go`; called from `sweepCaches`, `internal/scheduler/cache.go`). Docker refuses only for an image a container uses, so the other server's standard image goes and its next session waits for a pull. This happens even with `--standard-image busybox:1.36`, because the sweep keys on the build's default image.
- Every server's egress proxy listens on the gateway of the shared network `aether-egress`, port 3128 (`internal/egress/proxy.go`, `listen`). The first to bind it serves every server's egress-limited sessions, and looks their runs up in its own store; the other server's sessions get `look up session ...` errors (`source`). The server tries to bind at startup when the network exists (`internal/server/server.go`, "resume the egress proxy").

So `launch` refuses, before it creates anything, when the daemon shows a container labelled `aether.managed=true` that mounts nothing under `/tmp/cfv-*` or the e2e harness's `$TMPDIR/aether-e2e-*`, any `ghcr.io/3xdevops/aether-standard` image, or a listener on the `aether-egress` gateway's port 3128. It lists what it found. Use a machine or session sandbox whose Docker daemon holds nothing else; if a listed image is your own and unused, `docker rmi` it. Another verification run or `make test-e2e` on the same daemon does not trip the refusal.

## Surfaces

- **Dashboard** (primary): the web UI served by `cloudfield gui`. Most features are visible only here.
- **`cloudfield` CLI**: the same server methods from a terminal. Use it as a second view of what the dashboard did.
- **`cloudfield-server`**: admin commands on the server host. Commands that read an options file (`status`, `config`) default to `/var/lib/aether`, the real server's data. The helper does not run them.
- **Inside a session**: what the agent sees (`/workspace`, `cloudfield-internal`). The mock agent replaces a real one, so prove agent-side behavior with prompts from [the mock agent](features/README.md#the-mock-agent), not by calling the session helper yourself.

## Prerequisites (once per checkout)

| Need | Command or check |
| --- | --- |
| Go (for `make build` and the mock agent) | `go version` |
| Bun, the version in `web/.bun-version` | `curl -fsSL https://bun.sh/install \| bash -s bun-v$(cat web/.bun-version)`, then `export PATH=$HOME/.bun/bin:$PATH` |
| Dashboard dependencies | `cd web && bun install --frozen-lockfile` |
| Chromium for Playwright | `cd web && bunx playwright install chromium`; in a container also `sudo env "PATH=$PATH" "HOME=$HOME" bunx playwright install-deps chromium` |
| Docker daemon | `docker info --format '{{.ServerVersion}}'` prints a version |
| `busybox:1.36` | pulled by the first session if missing; `cleanup` removes it again only when this run pulled it |
| Build from this checkout | `make build` (writes `dist/aether`, `dist/aether-server`, `dist/aether-edge` with the dashboard embedded) |
| Root | `sudo -n true` succeeds, or you are root. Why: see Launch |

Inside a Cloudfield session, build with the session's variables removed: `env $(env | grep -o '^AETHER_[A-Z_]*' | sed 's/^/-u /') make build` (docs/testing.md, "Running the Docker suites inside a session"). The proof runs built with `GOTOOLCHAIN=go1.26.11`, the `toolchain` line of `go.mod`; the mock agent built fine with the sandbox's Go 1.27.0. If `docker info` fails there, the session has no daemon yet: start `sudo dockerd` in a separate long-lived terminal and make the socket reachable (`sudo chmod 666 /var/run/docker.sock` was what the proof sandbox used).

Rebuild with `make build` after every change to `cmd/`, `internal/` or `web/src`: the CLI serves the dashboard embedded at build time, so a stale `dist/` proves the old code. `launch` refuses a `dist/` built from another commit; it cannot see uncommitted edits, and `doctor` prints a note when there are some.

## Launch

Run as your own user (not under `sudo`), from anywhere:

```sh
H=<checkout>/.agents/skills/verify-cloudfield/control-cloudfield
$H launch
```

It prints the run directory (`/tmp/cfv-XXXXXX`) and the evidence directory, then:

1. Checks that `dist/aether` and `dist/aether-server` report the checkout's `HEAD` commit (`dist/aether version` prints `aether <version> (<commit>)`), that `docker info` answers, and that the daemon shows no other Cloudfield server (see the hard rule).
2. Writes `meta.json` (who launched, the commit, which shared Docker networks and images already existed).
3. Links `bin/cloudfield` and `bin/cloudfield-server` to `dist/`, and builds the mock agent: `CGO_ENABLED=0 go build -o <run>/bin/acp-mock ./internal/acphost/acpmock/agent`.
4. Starts `cfv.ts stack` in the background, as root through `sudo -n` when needed. It reuses the e2e harness in `web/e2e/harness/`: `startServer` runs `aether-server serve --data-dir <run>/data --addr 127.0.0.1:<port> --config <run>/server-options --standard-image busybox:1.36` with `AETHER_FAKE_AGENT` and `AETHER_NO_UPDATE_CHECK=1`. `startGateway` runs `aether gui --json --port <port>` with its own `HOME` and `AETHER_CONFIG_DIR` under `<run>/alice/`. `seedRepo` and `seedWorkspace` create `<run>/repos/project`, link member `alice` (the first member, so `super_admin`), create workspace `project` and push `main`. The stack then copies the mock agent into the member's home on the server and registers it as agent `mock` (`agent.register`).
5. Waits up to 180 s for `<run>/state.json`, then prints the server and gateway addresses and pids, the member id, the workspace id and the clone path. The gateway's tokened URL stays in `state.json` (mode 600) and is never printed.

Ports come from a random block between 10000 and 24999 with the harness's claim files in `/tmp/aether-e2e-ports`, so two runs, or a run beside `make test-e2e`, do not collide. Launch took about 15 s in the proof sandbox; each drive of `drives/launch-session.ts` about 25 s on a warm daemon. A loaded machine stretches every step: a cold reader at load average 15-20 saw pages hold `Not connected` or `Loading session details…` for over a minute and drives take 100 s or more. Check `uptime` before driving (see Doctor).

**Why root.** Before it admits a launch, the server checks Docker's disk use and `lstat`s `<DockerRootDir>/engine-id` (`verifyLocalDocker`, `internal/runtime/docker_disk.go`). On a stock Docker that file is `-rw------- root` under `drwx--x--- /var/lib/docker`, so a server run as your user refuses every session with:

```
scheduler: host capacity unavailable: runtime filesystems and host memory: Docker capacity filesystem discovery unavailable: local daemon identity could not be verified: lstat [redacted]: permission denied.
```

`launch` checks whether your user can read that file. If it cannot, the stack, `cli` and `cleanup` run their root steps with `sudo -n`. The browser and the evidence stay with your user.

When launch fails it prints the last 30 lines of `<run>/stack.log` and the cleanup command. Run that cleanup before trying again.

## Doctor

Read-only. Run it before the first drive, and again after anything surprising:

```sh
$H doctor /tmp/cfv-XXXXXX
```

Each line is `ok` or `FAIL`. It checks that the supervisor, server and gateway pids run this run's command lines, that `dist/aether` matches `HEAD` and the launch commit, that the gateway answers this run's token (`GET /api/v1/capabilities`, version and commit), that `link.status` points at this run's server, that `server.info` signs in as this run's member, that workspace `project` exists, that agent `mock` is installed, and that `docker info` answers. It ends with `worth driving` (exit 0) or `not worth driving` (exit 1). On a FAIL, clean up and launch again rather than repairing by hand.

Doctor cannot see a browser. The sidebar's `Not connected` (the dashboard has no `server.info` answer yet) and `Loading session details…` are the page waiting on the same gateway calls doctor makes, so doctor times its `server.info` call and reads the load average. When the load average is above the CPU count or the call took over 2 s, it prints a `note` line (not a FAIL): wait until `uptime` drops, run doctor again, and expect such pages until then. A drive does not wait for the dashboard to connect; its `expect` calls wait up to 30 s each.

## Drive

### Browser

```sh
$H drive /tmp/cfv-XXXXXX <script.ts> [--viewport desktop|phone] [--label name]
```

`drive` runs as your user. It loads `@playwright/test` from `web/node_modules`, opens headless Chromium with `colorScheme: 'dark'`, as Playwright's `Desktop Chrome` (1280x720) or `Pixel 7` (412x839, touch), with the timeouts of `web/playwright.config.ts` (30 s per action and per `expect`). It records a video and calls the script's default export with:

| Name | What it is |
| --- | --- |
| `page`, `expect` | Playwright's page and `expect` |
| `open(query?)` | opens the tokened dashboard URL, adding `&<query>`, for example `open('run=' + id)` or `open('page=needs-you')` |
| `step(title, fn)` | awaits `fn`, logs `ok` with its time or `FAIL` with the error, and rethrows, so the first failing step ends the drive (`failure.png`, exit 1) |
| `shot(name)` | saves `NN-name.png` and the page's ARIA snapshot `NN-name.aria.txt` |
| `rpc(method, params)`, `local(verb, params)` | a second view through the same gateway: `POST /api/v1/<method>` and `/local/v1/<verb>` |
| `cli(...args)` | runs `cloudfield <args>` through `$H cli` synchronously (no `await`), returns `{ code, stdout, stderr }`; it does not throw on a non-zero `code` |
| `note(key, value)` | writes `values.json` |
| `viewport`, `state` | `desktop` or `phone`; `{ member_id, workspace_id, server_addr, repo }` |

`rpc` answers are the protocol's JSON (`internal/protocol/wire.go`); for example `run.launch` answers `{ run: { id, ... } }`.

Write your scripts outside the checkout (for example in `/tmp`). [`drives/launch-session.ts`](drives/launch-session.ts) is a complete example for feature 1, and [`drives/message-permission.ts`](drives/message-permission.ts) drives every entry point of [message-and-permission](features/message-and-permission.md). Copy their shape:

```sh
$H drive /tmp/cfv-XXXXXX $(dirname $H)/drives/launch-session.ts
$H drive /tmp/cfv-XXXXXX $(dirname $H)/drives/launch-session.ts --viewport phone
```

Prefer ARIA roles and names, route parameters and the mock agent's prompt strings, as the feature files list them. On a phone (`Pixel 7` has a coarse pointer) use `tap()`, and send from the composer with the `Send` button, because Enter adds a new line.

### Terminal

```sh
$H cli /tmp/cfv-XXXXXX -- cloudfield <command> [args]
```

It runs `<run>/bin/cloudfield` as the test member, with the clone `<run>/repos/project` as the working directory, so commands that need a workspace find `project`. It prints the output and appends `$ cloudfield ...`, the output and `[exit N]` to `cli-transcript.txt` in the evidence directory. Interactive commands (`attach`, `terminal` without `exec`, `ssh`) have no terminal here; use their non-interactive forms. Examples that ran in the proof:

```sh
$H cli /tmp/cfv-XXXXXX -- cloudfield status
$H cli /tmp/cfv-XXXXXX -- cloudfield sessions
$H cli /tmp/cfv-XXXXXX -- cloudfield memory add --kind convention "Use bun in web/; never npm."
```

## Evidence

Everything lands in `/tmp/cloudfield-verify-evidence/<cfv-XXXXXX>/`, which `cleanup` never removes:

- `<label>-<viewport>/`: `steps.log` (each step, its time and result), `NN-name.png`, `NN-name.aria.txt`, `video.webm`, `values.json`, and `failure.png` when a drive failed. A drive never reuses a directory: a second drive with the same label and viewport writes `<label>-<viewport>-2/`, then `-3/`, and prints the directory first. The label defaults to the script's file name.
- The drive's own output is `steps.log`. For a transcript of every command you ran, pipe each through `2>&1 | tee -a <file>`; the token never reaches the terminal, so the file holds none.
- `cli-transcript.txt`: every `cli` call, its output and exit code.
- `server.log` and `stack.log`: copied by `cleanup` from the run directory.

A proof meets these standards:

- It goes the way a person goes: dashboard controls and `cloudfield` commands. `rpc` is for setup a journey is not about and for second views, never in place of the step being proven.
- It shows the action and the state after it: a shot before and after, not only the final screen.
- It checks the side effect from a second view: `run.get`, `cloudfield sessions <id>`, `memory.brief`, `docker images`.
- It names the feature id and the entry point used, and calls an unreached entry point a failure with the missing precondition, never "verified" through another path.
- It holds test data only and never the gateway token. Page screenshots do not include an address bar. `drive` replaces the token with `[token]` in its logs and ARIA snapshots and refuses to finish if a text file still holds it. Check before sharing: `grep -rl 'token=' /tmp/cloudfield-verify-evidence/<cfv-XXXXXX>` prints nothing. `state.json` holds the token and is scratch, removed by cleanup.

For a pull request's "What it looks like" (docs/testing.md, "Pictures for a pull request"), the shots are already dark mode at desktop and phone width. Turn `video.webm` into a GIF with the commands there.

## Cleanup

```sh
$H cleanup /tmp/cfv-XXXXXX
```

Run it after every run, failed ones included. It acts only on what this run recorded or owns, never on a process name:

1. Sends `SIGTERM` to the recorded supervisor pid. The supervisor asks the server for its members and runs (`member.list`, `run.list`), stops the gateway, then the server (`SIGTERM`, `SIGKILL` after 10 s), removes the containers `aether-run-<run-id>` and `aether-run-aether-terminal-<member-id>`, the agent updater containers and the saved environment images `aether/member-<member-id>`, and deletes its port claims. After 120 s without exit, the supervisor is killed, and so are the recorded server and gateway pids if they still run this run's command lines.
2. Removes any container labelled `aether.managed=true` that mounts a path under the run directory, and `aether/member-<member-id>` images.
3. Removes the `aether-agents` and `aether-egress` networks only if they did not exist before launch and `docker ps -a --filter network=<name>` lists no container: Docker removes a network that only stopped containers use, and they cannot start again. Removes `busybox:1.36` only if it did not exist before launch, and otherwise prints `keeping image busybox:1.36: it existed before launch`; Docker refuses while any container, stopped included, uses it, and a run that needs it later pulls it again.
4. Copies `server.log` and `stack.log` into the evidence directory, then removes the run directory with `rm -rf --one-file-system` (as root when the run used root).
5. Prints whether any root-owned file is left in the checkout, and lists the evidence directory.

Check afterwards: `docker ps -a` shows no `aether-run-` container of this run, `ls /tmp/cfv-XXXXXX` fails, and `git status --short` in the checkout is as before. The helper writes nothing in the checkout: state lives in the run directory and evidence outside it.

## What a session sandbox can run, and what the proof did not do

A Cloudfield session with Docker (Sysbox, or a daemon you started) runs all of this. It has no `/dev/kvm`, so VM sessions (`--session-runtime vm`, `make test-kvm`) cannot run there. Container sessions stand in for them.

Every step below differs from a real installation. A behavior that depends on one is unverified until a run on a real host covers it:

- The mock agent (`acpmock`, scripted replies) stands in for Claude Code, Codex and the rest. No agent login, model call, agent install (`agent.install`) or harness update is exercised. It is registered with `agent.register`, not installed.
- `busybox:1.36` stands in for the published standard image: no `apt-get`, `git` or language tools in sessions or the environment.
- Container sessions stand in for VM sessions, and the sandbox's daemon runs `runc`, not `sysbox-runc`.
- A dev build from `dist/`, linked as `cloudfield` in a private `bin/`, stands in for an installed release: no `install.sh`, no systemd unit, no self-update, no `/etc/aether/server.conf` (the options file is empty), and `AETHER_NO_UPDATE_CHECK=1` turns off release checks.
- The server is a child process under `sudo`, not the systemd service, on a loopback port instead of `:2222`.
- A loopback gateway in headless Chromium stands in for the desktop app, the Android shell, the edge and the tailnet dashboard. No edge sign-in, invite through the edge or device approval is exercised.
- The member is linked through the gateway's `link.apply` (the call the onboarding wizard's Connect step makes), not by clicking through the wizard, and the workspace comes from a local repository pushed with `repo.push`, not from GitHub. Publishing a pull request needs GitHub and is not reachable.
- One member only. Multiplayer flows need a second gateway, which the helper does not start.
- The Docker daemon is the sandbox's own and holds no other Cloudfield server; `launch` refuses one that does (see the hard rule). Two verification runs, or a run beside `make test-e2e`, share the networks `aether-agents` and `aether-egress`, the egress proxy port and the host's memory and disk; only the first server to bind port 3128 serves egress-limited sessions, so test those with one run on the daemon.

## Helpers

| File | Invocation |
| --- | --- |
| `control-cloudfield` | `$H launch`, `$H doctor <run>`, `$H drive <run> <script> [--viewport desktop\|phone] [--label name]`, `$H cli <run> -- cloudfield <args>`, `$H cleanup <run>`. It finds `bun` on `PATH` or in `~/.bun/bin` and runs `cfv.ts`. |
| `cfv.ts` | The subcommands above, plus `stack`, which only `launch` starts. |
| `drives/launch-session.ts` | A drive script: `$H drive <run> $(dirname $H)/drives/launch-session.ts [--viewport phone]`. |
| `drives/message-permission.ts` | A drive script: `$H drive <run> $(dirname $H)/drives/message-permission.ts [--viewport phone]`. |

## Feature map

[features/README.md](features/README.md) lists the features, the baseline every recipe starts from, and the mock agent's prompts. A proof covers every entry point the feature file lists.

To keep the map honest as the app changes, use the `maintain-verification-skill` skill (`.agents/skills/maintain-verification-skill/SKILL.md`).
