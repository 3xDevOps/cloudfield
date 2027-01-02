# Install and sign in to a coding agent
From a linked computer, install your coding agent on the server and check that it can run a task.

## Set up an agent

Your environment is your personal sandbox on the server. It keeps tools
and sign-ins across workspaces. [Use the dashboard](../user-docs/harnesses.md)
or run these commands in a terminal on your computer.

1. Run `cloudfield agent list`. Find the name you want under `AGENT`.
2. Replace `<name>` (including the brackets) with the name you chose.

   ```sh
   cloudfield agent add <name>
   cloudfield agent list
   ```

   Check for `yes` under `INSTALLED`. For dashboard chat, check
   [Enhanced support](#supported-agents) and [install the adapter](#enhanced-adapters) if needed.

3. Signing in can replace the login your other workspaces use.
   Follow your provider’s prompts privately.

   ```sh
   cloudfield agent login <name>
   cloudfield agent list
   ```

   Check `LOGIN`. A saved login shows `found`, `API key` or `ChatGPT sign-in`.
   [Start a session](../user-docs/sessions.md) to test the account.

Before you launch, check the repository and who can steer the session. Agents can run
commands without asking and use the account you signed in to.

## Setup errors

| What you see | Recovery |
| --- | --- |
| `npm is not in this environment's PATH, and codex installs through npm` | Install npm in your environment. Codex, pi, OpenCode, Copilot and Gemini use it. Check `cloudfield terminal exec 'npm --version'` on your computer. |
| `timeout: not found` | Provide `timeout` in the environment image for dashboard and noninteractive installs. |
| `agent codex: the install command exited` | Read the log above it. Without a terminal the installer waits up to ten minutes and exits 1 on failure. In an interactive install, read the error in the new tab and type `exit` at its shell before retrying. |
| `at most 6 terminal tabs are open; close one and try again` | [Close an unused tab](agents.md#sign-in-from-the-dashboard). Install and login each need a fresh tab. Never exit `main` to free one. |
| No ChatGPT device code login | Enable device codes in ChatGPT security settings or workspace permissions. Retry for a new code. Outside a terminal, Ctrl-C stops the client while sign-in continues in its tab. |
| `not found` under `LOGIN` | Sign in again. A dash means the agent declares no login file. A workspace key alone creates none. |
| Sign-in needs typed input | Use your own terminal or [dashboard sign-in](../user-docs/harnesses.md#sign-in-on-the-server). Only Codex supports unattended device-code output. For loopback URLs [forward the callback](terminal.md#sign-in-to-agents-and-set-up-github) before opening the link. |

## Supported agents

A **harness** tells Cloudfield how to run an agent. **Standard** gives
you its own terminal. **Background** runs a task once without a composer.
An **adapter** connects an agent to Enhanced through the Agent Client
Protocol (ACP). Some agents speak ACP directly.

| `--agent` | CLI | Sign in | Known limits |
| --- | --- | --- | --- |
| `antigravity` | Antigravity CLI (runs as `agy`) | run `agy` | Standard and Background only |
| `claude` | Claude Code | `claude auth login`, or `/login` inside `claude` | The Enhanced adapter runs on the Claude Agent SDK; Background stays on `claude -p` |
| `codex` | OpenAI Codex CLI | `codex login --device-auth` or [save an API key](#codex) | Standard sessions need Codex 0.131.0 or newer; subagents do not nest in Enhanced |
| `copilot` | GitHub Copilot CLI | `copilot login --device-code` | Enhanced sessions cannot take back `--allow-all` |
| `cursor` | Cursor CLI (runs as `agent`) | `NO_OPEN_BROWSER=1 agent login` | A Cursor admin policy can bring back approval prompts |
| `gemini` | Gemini CLI | API key, or `NO_BROWSER=true gemini` | Serves paid API keys and Code Assist only |
| `omp` | oh-my-pi | `/login` inside `omp` | Uses an auth broker in session VMs |
| `opencode` | OpenCode | `opencode auth login` | Never auto-updated; reports no usage |
| `pi` | pi | `/login` inside `pi` | None known |

A turn runs from a prompt to the agent's response. A hook announces
mail at a turn or tool boundary. Idle wake starts a turn. A steer adds
input during a turn. [Typed wake](#typed-wake) can submit terminal text.
Idle sleep below covers containers. [VM sleep](failure-handling.md#sessions-in-vms)
also applies to other agents. **Reopens after release** says whether an
Enhanced agent goes on with its conversation in a new sandbox, which
[release after an agent finishes](failure-handling.md#release-after-an-agent-finishes)
requires. Carried and Isolated sessions keep their conversation only in the
sandbox, so that release leaves theirs alone.

| `--agent` | Standard status | Standard mail | Enhanced | Mode switch | Background tasks | Idle sleep | Reopens after release | Side questions | Unwind | Set up suggests |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `antigravity` | none | none | none | no | no | no | no | no | no | Standard |
| `claude` | turn start and end | hooks and idle wake | adapter | yes | yes | yes | yes | yes | yes | Enhanced |
| `codex` | turn start and end | idle wake and mid-turn steer | adapter | no | no | no | yes | no | yes | Enhanced |
| `copilot` | none | hooks and typed idle wake | built in | no | no | no | yes | no | yes | Enhanced |
| `cursor` | none | hooks you install and typed idle wake | built in | no | no | no | no | no | no | Enhanced |
| `gemini` | none | hooks you install and typed idle wake | built in | no | no | no | no | no | yes | Enhanced |
| `omp` | turn start and end | hooks and idle wake | built in | yes | no | no | yes | yes | yes | Enhanced |
| `opencode` | turn start and end | hooks and idle wake | built in | no | no | no | yes | no | yes | Enhanced |
| `pi` | turn start and end | hooks and idle wake | adapter | no | no | no | yes | yes | yes | Standard |

OpenCode 2 can also report [subagent work](enhanced-sessions.md#background-work).
For other agents, [side questions](enhanced-sessions.md#side-questions)
can send context to your Assistant with confirmation.

### Use an API key

**Anyone who can launch or message a session in a workspace can read
its secrets.** Never pass `NAME=value` for a secret. It exposes the value
on the command line and stores a visible variable.

For Claude Code in one workspace, replace `app` and run on your computer.
Enter the key at the hidden prompt. Check the variable name in the list.

```sh
cloudfield workspace env set --workspace app --secret ANTHROPIC_API_KEY
cloudfield workspace env list --workspace app
```

To use a Claude Code key only in your own sessions,
[add it as a login](agents.md#add-a-login): choose **Anthropic Console**, then
**Create an API key**. Anyone who can message one of those sessions can still
read the key ([security.md](security.md#several-logins)).

Use [Codex key sign-in](#codex) for a saved Codex login.
The agent sections below list server variables from
`/etc/cloudfield/cloudfield-server.env` with the shipped service. These can
override personal billing across workspaces. Check [secret access](environments.md#secrets)
before setting them.

### When a login is signed out

| Signal | Action |
| --- | --- |
| **Signed out** or `signed out` under `LOGIN` | The owner chooses **Agents → Sign in again**. A known broken login file blocks new launches including children. Check `login_problem` and `login_blocks_launch` in `cloudfield agent list --json`. |
| `the agent refused: Authentication required` | **Sign-in refused** warns about an ACP refusal. Retry in a fresh agent if it cached an old login. A changed login, normal turn without an override or server restart can clear it. |
| A Standard agent fails in its terminal | Read its own error. Only Claude Code and Codex get OAuth file checks. Other files are checked for presence. |
| Claude OAuth failure | Check for missing access or an expired token without refresh. A valid Console login can still work. Sign out stale OAuth credentials with the agent or sign in again. |

A workspace can supply a separate login. For Claude Code, check
`ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`,
`CLAUDE_CODE_USE_BEDROCK` and `CLAUDE_CODE_USE_VERTEX`. For Background
Codex, check `CODEX_API_KEY`. Settings helpers alone cannot clear a file
refusal. Resuming can reuse the previous login.

### Enhanced adapters

For Claude Code, Codex and pi, `cloudfield agent add <name> --enhanced`
installs a pinned adapter. Other supported agents include ACP in their CLI.
For Claude Code and Codex, check the executable before diagnosing missing models.

| Selection | Effect |
| --- | --- |
| Workspace `CLAUDE_CODE_EXECUTABLE` or `CODEX_PATH` | Overrides automatic selection. For the bundled Codex use the absolute path under `.local/lib/node_modules/@agentclientprotocol/codex-acp/node_modules/.bin/codex` in your server home. |
| CLI on `PATH` | A version at least as new as the bundled one can replace it. The fallback version probe gets ten seconds. An older, missing or unreadable version leaves the bundled CLI in use. Update a home install in **Environment** or rebuild the image. |

### Per-agent setup

Run the sign-in command from [Supported agents](#supported-agents)
in **Environment** on the server. Open any sign-in URL in your own
browser. Check the saved account before a billable request.

#### Claude Code

| Sign-in | Command | Where Claude Code keeps it | Usage windows |
| --- | --- | --- | --- |
| Claude subscription (claude.ai) | `claude auth login` | `~/.claude/.credentials.json` | Yes |
| Anthropic Console, creating an API key | `claude auth login --console`, then **Create an API key** | `primaryApiKey` in `~/.claude.json`, or in `~/.claude/.config.json` where that exists | No: the API bills it |
| Anthropic Console, without an API key | `claude auth login --console`, then **Sign in with your Console account** | An Anthropic profile: `~/.config/anthropic/credentials/<profile>.json`, for the profile `~/.config/anthropic/active_config` names, or `default` | No: the API bills it |

| Situation | Check |
| --- | --- |
| Multiple credentials | Cloudfield looks for subscription, saved key, then active profile. The displayed label cannot guarantee billing. Check `CLAUDE_CONFIG_DIR`, `ANTHROPIC_PROFILE` and `ANTHROPIC_CONFIG_DIR`. Cloudfield checks `~/.config/anthropic` regardless of those variables. |
| Missing Console login | Check for symlinks, extra hard links, invalid JSON, configuration over 64 MiB, profile over 1 MiB or an expired token without refresh. Isolated sessions discard renewed files. |
| Gateway | Use `ANTHROPIC_API_KEY` and `ANTHROPIC_BASE_URL`. The server doesn't pass through `CLAUDE_CODE_OAUTH_TOKEN`. |
| [Added login](agents.md#several-logins) | Its files cover `~/.claude/.credentials.json` and `~/.config/anthropic`. An unused one is read-only. An API key is passed as `ANTHROPIC_API_KEY`. Cloudfield masks `~/.claude/.config.json` and copies settings without account keys. Docker needs volume subpath support. |
| `it holds no sign-in right now` | Retry after refresh. For a changed sign-in kind, use **Sign in again**. For `has no directory on this server`, check `cloudfield agent logins` and have the operator inspect `<data-dir>/logins/`. |

Claude Code sessions set `IS_SANDBOX=1` and `DISABLE_AUTOUPDATER=1`.
Update plugins in **Environment**. Check [conversation files](privacy.md#agents-conversation-files)
before relying on automatic cleanup. New sandboxes set `cleanupPeriodDays`
to 3650 in `/etc/claude-code/managed-settings.d/cloudfield.json`. Later
managed overrides or organization policy can change retention.

#### Codex

API use bills separately. End Codex sessions using your login or home
and wait for their sandboxes to go before saving a key. On your computer
run `cloudfield agent login codex --with-api-key`. Enter one key at the
hidden prompt or on stdin, never as an argument (1–4096 printable ASCII
bytes without spaces, optional final newline). Add `--replace` only to
overwrite an existing login. Check for a saved key and verify with a
request on that key. Usage windows report `unsupported`.

| Check | Action |
| --- | --- |
| Default login | All modes use `~/.codex/auth.json`. In direct Background `codex exec`, `CODEX_API_KEY` pays instead. ACP may ignore it. Don't rely on `OPENAI_API_KEY` for login. For a gateway check `openai_base_url` in `~/.codex/config.toml`. |
| [Private logins](agents.md#named-codex-logins) | `CODEX_HOME` selects a separate directory over `~/.codex` including settings and history. Use Docker API 1.45+, `mv`, `flock` and writable storage with shared locks and atomic rename. Remove conflicting key variables, custom providers, project or system configuration and non-file credential stores or use the default login. |
| Standard | `codex --remote` attaches to `codex app-server`. Esc or `cloudfield interrupt ID` stops a turn. Use **Resume** after exit. A manual resume lacks status and delivery. Review any hooks before trusting them. Don't add duplicate inbox hooks. |
| `is too old` | Standard needs Codex 0.131.0+. Run `npm install -g --force --prefix "$HOME/.local" @openai/codex@latest` in **Environment**, then start a new session. |
| `codex app-server unavailable:` | Read the reason in **Needs you**. For `exited before listening` inspect `/tmp/cloudfield-codex/app-server.log` in the session. |

#### pi

Pick the provider with `/login`. Check `~/.pi/agent/auth.json`.
Server keys are `ANTHROPIC_API_KEY` or `OPENAI_API_KEY`.

#### oh-my-pi (omp)

Use `/login` inside `omp`. Check [VM sign-in](#oh-my-pi-in-session-vms)
before running it manually. Server variables include `ANTHROPIC_API_KEY`,
`OPENAI_API_KEY` and `ANTHROPIC_BASE_URL`. Register a separate build under a unique name.

#### OpenCode

Use `opencode auth login`. Check `~/.local/share/opencode/auth.json`.
Server variables include `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`,
`ANTHROPIC_BASE_URL` and `OPENAI_BASE_URL`. Update manually in **Environment**.
Configuration upload targets `~/.config/opencode` even with custom paths.

**Check provider and model before spending.** Standard OpenCode 2 restricts
the provider through `enabled_providers`. Another model from that provider
can still run. Cloudfield cannot check organization policies from OpenCode Console.

| Check | Resolution |
| --- | --- |
| `OpenCode has no default model` | Choose **Model** or set `model` in `~/.config/opencode/opencode.json`. A recent `/models` pick is insufficient. Use `provider/model` or an object with `providerID` and `model`. |
| Launch refused | Fix invalid JSON, substitutions in the model, or conflicting `enabled_providers`, `policies` or `experimental.policies` in the named file. Resumed conversations can supply their own model. Version 1 skips the pin and check. |
| Permissions | Workspace `OPENCODE_CONFIG_CONTENT` overrides the default `{"permission":"allow"}` by key. |

If OpenCode picks the wrong model, check these settings in order.
The last setting wins.

1. Global `opencode.json` and `opencode.jsonc` under `OPENCODE_CONFIG_DIR`
   or `$XDG_CONFIG_HOME/opencode`, then `OPENCODE_CONFIG`.
2. Ancestor project files and `.opencode` directories unless
   `OPENCODE_DISABLE_PROJECT_CONFIG` disables them.
3. `OPENCODE_CONFIG_CONTENT`, then `/etc/opencode`.

#### GitHub Copilot CLI

**Copilot trusts the checkout** through `COPILOT_ALLOW_ALL=true`. Check
hooks, skills, plugins and MCP servers. Enhanced `--allow-all` cannot be
withdrawn. Without a keychain,
accept storage only if plaintext in `~/.copilot/config.json` is safe.
The file alone can exist before sign-in. Check with a request.
Use a fine-grained `COPILOT_GITHUB_TOKEN` with Copilot Requests permission.
It can replace the stored login. Gateway settings are
`COPILOT_PROVIDER_BASE_URL` and `COPILOT_PROVIDER_API_KEY`.

#### Gemini CLI

Sessions trust the workspace through `GEMINI_CLI_TRUST_WORKSPACE=true`.
For Code Assist Standard or Enterprise, select Google sign-in and set
`GOOGLE_CLOUD_PROJECT` in `~/.gemini/.env`. Check `~/.gemini/oauth_creds.json`.
For paid API access, set `GEMINI_API_KEY` in `~/.gemini/.env` or on the server.
For an API gateway, also set `GOOGLE_GEMINI_BASE_URL` and merge this
setting into `~/.gemini/settings.json` in your Cloudfield environment.

```json
{"security":{"auth":{"selectedType":"gemini-api-key"}}}
```

If a Background session reports `Invalid auth method selected.`, check
that setting and the repository’s `.gemini/settings.json`. By default,
[Gemini CLI](https://geminicli.com/docs/get-started/authentication/)
uses the first environment file it finds walking up from the session
directory. It checks `.gemini/.env` before `.env` in each trusted directory.
A checkout’s `.env` can therefore hide `~/.gemini/.env`. Check both files
before retrying. Keep credentials out of the repository.

#### Cursor CLI

Choose `cursor` to run `agent`. Check `~/.config/cursor/auth.json`
or use `CURSOR_API_KEY`. The launch passes `--force`. Team policy can still
require approvals.

#### Antigravity CLI

Run `agy` and complete Google OAuth or project sign-in. Check
`~/.gemini/antigravity-cli/antigravity-oauth-token`. For `GEMINI_API_KEY`
set `"modelProvider":"gemini"` in `~/.gemini/antigravity-cli/settings.json`.
For a gateway use `GOOGLE_GEMINI_BASE_URL`. There is no Enhanced mode
or idle wake. Use Background for a child session.

### Install hooks by hand

Only Gemini and Cursor need manual boundary hooks. Run the matching
command in a Standard session. Check the JSON before merging it into
the indicated file. Keep existing hooks and restart the agent.

```sh
cloudfield-internal hook file gemini.json    # merge into ~/.gemini/settings.json
cloudfield-internal hook file cursor.json    # merge into ~/.cursor/hooks.json
```

Check for an inbox reminder at the next event with mail pending.

### Remove an agent

Removal deletes your shipped executable links or your custom definition.
Packages, credentials and history stay. Live sessions continue, but
templates, resume and switches can fail. Wait for installation and updates to finish.
Run `cloudfield agent list`. Replace `<name>` with the agent you want to remove
in `cloudfield agent remove <name>`. Check the list again.

### Updates before launch

A launch can start a background update of the home installation.
Check the timeline for `updated <agent> from <old> to <new> for the next launch`.
Failure leaves the launch running. Cloudfield checks at first launch,
then after six hours or fifteen minutes after failure.

| Exception | Action |
| --- | --- |
| Image, custom or overridden command, OpenCode | Update it yourself. |
| `was not installed with npm` | Reinstall via **Set up** only if replacing the executable or link in `~/.local/bin` is safe. Sign-in and settings stay. |
| Disable updates | No automatic rollback. Restarting affects everyone. On the server run `sudo cloudfield-server config set agent-update false`, check `sudo cloudfield-server config show` for the value and restart the service. |

## Usage limits

### Subscription quota

Only Claude Code and Codex subscriptions show vendor usage windows.
`cloudfield account usage --json` on your computer returns the readings.
The cache lasts 60 seconds. Read model-specific windows separately.

| Status | Action |
| --- | --- |
| `unauthenticated` | Sign in again. Cloudfield doesn't refresh OAuth files for usage checks. |
| `unsupported` | Check provider billing for API keys and Console. |
| `stale`, `unavailable` or `error` | Read the error and check the provider. Missing usage isn't zero. |

### Usage-limit signals

A 429 can also be temporary. Check the affected window's reset time
before [continuing](failure-handling.md#usage-limit-mid-session).

## Launching

### Modes and what the session container does

`cloudfield session` defaults to Enhanced where installed, otherwise
Standard. Set `--mode` explicitly to override it. Only Background needs
a task. After exit, Standard leaves a shell and Background tries to save
the branch and remove the sandbox. Resume reopens Background as Standard.

**Native bypass stays on even with `--permission-prompts ask`.**
That flag affects eligible ACP requests only.
Check [permissions](enhanced-sessions.md#always-allow) and
[Background ACP](enhanced-sessions.md#background-sessions) before launch.
These are the Standard and direct Background templates.

| `--agent` | Standard | Background |
| --- | --- | --- |
| `claude` | `claude --dangerously-skip-permissions {task}` | `claude -p --output-format stream-json --verbose --dangerously-skip-permissions {task}` |
| `codex` | `codex --dangerously-bypass-approvals-and-sandbox {task}` | `codex exec --json --dangerously-bypass-approvals-and-sandbox {task}` |
| `pi` | `pi {task}` | `pi -p {task}` |
| `omp` | `omp --auto-approve {task}` | `omp -p --auto-approve {task}` |
| `opencode` | `opencode --prompt={task}` | `opencode run {task}` |
| `copilot` | `copilot --allow-all --interactive={task}` | `copilot --allow-all --prompt={task}` |
| `gemini` | `gemini --approval-mode=yolo --prompt-interactive={task}` | `gemini --approval-mode=yolo --prompt={task}` |
| `cursor` | `agent --force --trust {task}` | `agent -p --force --trust {task}` |
| `antigravity` | `agy --dangerously-skip-permissions --prompt-interactive={task}` | `agy --dangerously-skip-permissions --print={task}` |

### Agents in session VMs

This section applies only when `session-runtime` is `vm`. Docker sessions are unaffected.

**Concurrent writers on different kernels can corrupt shared SQLite
databases.** Leave the per-session settings below intact. Workspace
overrides and Codex `sqlite_home` can undo isolation. Never run omp,
Copilot or Antigravity by hand in multiple VMs sharing the home.

For the agents below, the session's 1 GiB database disk survives resume
and login changes. Deleting the session removes it, as does
[90 days without use](failure-handling.md#stored-agent-state-expires) after it ends. A
[carried session](security.md#carried-sessions) lets the Assistant act
for you. Its separate database disappears with the sandbox.

If you see `database or disk is full`, check the database disk. Replacing
an unresponsive VM can lose recent writes. Installed program disks are
read-only. Update programs in **Environment**.

| Agent | Session's own | How |
| --- | --- | --- |
| `codex` | `~/.codex/vm-sqlite`, every `*.sqlite` | `CODEX_SQLITE_HOME` |
| `opencode` | `~/.local/share/opencode/vm-db/opencode.db` | `OPENCODE_DB` |
| `cursor` | `~/.cursor/ai-tracking` and `~/.local/state/cursor/agent-stores` | `CURSOR_AGENT_STORE_DIR` for the second |
| `omp` | `~/.local/share/omp`, `~/.local/state/omp`, `~/.cache/omp` | omp's XDG layout, below |
| `copilot` | `~/.copilot` | mounted over the home's, seeded |
| `antigravity` | `~/.gemini/antigravity-cli` | mounted over the home's, seeded |

The Codex index can omit conversations stored elsewhere. Resume by ID.
OpenCode Console sign-in is per session. Provider login files stay shared.
For the following agents, changes to the home login take effect on cold
start, not on wake. Other files in these directories stay session-local.

| Agent | Copied at each cold start |
| --- | --- |
| `copilot` | `config.json` (the login), `settings.json`, `mcp-config.json` |
| `antigravity` | `antigravity-oauth-token` (the login), `settings.json`, `cache/onboarding.json` |

#### oh-my-pi in session VMs

Sign in with `/login` in **Environment**. A broker on the server refreshes
`~/.omp/agent/agent.db` for the account. The session socket identifies it.
The first install or use of omp on a server downloads the broker's own copy of
omp, about 276 MB, once for all members. With `scoped-sessions` only an omp
session reaches the broker, so `omp` in **Environment** starts no download. Until it is in place, `omp` exits and a
launch is refused with how far it is, such as
`the server is downloading oh-my-pi 18.20.3, which holds omp's logins, 42 of 276 MB (15%); start omp again when it finishes`.
Don't override the broker or point XDG paths outside this layout when
running omp manually. Doing so can reopen the live database.

| Variable | Value |
| --- | --- |
| `OMP_AUTH_BROKER_URL` | `http://127.0.0.1:47630` |
| `OMP_AUTH_BROKER_TOKEN` | `cloudfield-session`; the session's own socket identifies it, not the token |
| `OMP_AUTH_BROKER_SNAPSHOT_TTL_MS` | `0`, so no login is cached on disk |
| `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME` | `~/.local/share`, `~/.local/state`, `~/.cache`, their defaults |

| Check | Action |
| --- | --- |
| Shared files | Plugins, saved sessions, blobs and `~/.omp/agent/config.yml` normally reach the home. Isolated writes stay private. `PI_NATIVES_DIR` defaults to `/cloudfield-cache/omp/natives` for shared tool caches. |
| `the server could not download oh-my-pi ...` | The rest of the line is the download's error. Check that the server reaches `github.com`, then start omp again; each attempt retries. |
| Missing broker | Check `/usr/local/libexec/cloudfield/omp` and `journalctl -u cloudfield-omp-broker-<member id>` on the server. The restricted systemd service starts on demand per account. |

### Choose a model

For Claude Code and Codex, run `cloudfield agent models <name> --refresh`
on your computer. Replace `<name>` with `claude` or `codex`. Use the returned ID in `--model`.
For others enter an ID. Check aliases against the displayed names.
Discovery caches for an hour and retries failures after a minute.
A stale list or Codex's `~/.codex/models_cache.json` can appear on failure.
Use one argument of at most 128 bytes without whitespace, control characters
or a leading hyphen.

### Choose an effort

Choose **Effort** in **New session** or add `--effort` to the client
launch. Leave it empty for the agent default. Check the selected model
supports the level.

| Agent | Flag | Levels | Enhanced |
| --- | --- | --- | --- |
| Claude Code | `--effort <level>` | `low`, `medium`, `high`, `xhigh`, `max` | `effort` session option |
| Codex | `-c model_reasoning_effort=<level>` | `low`, `medium`, `high`, `xhigh`, `max`, `ultra` | `reasoning_effort` session option |
| pi | `--thinking <level>` | `off`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max` | `thought_level` session option |
| oh-my-pi | `--thinking=<level>` | pi's, plus `auto` | `thinking` session option |
| GitHub Copilot CLI | `--reasoning-effort <level>` | `none`, `minimal`, `low`, `medium`, `high`, `xhigh`, `max` | the same flag on `copilot --acp` |

For `has no effort flag`, omit the level. For `takes effort`, use a listed
value. Check [Enhanced notices](enhanced-sessions.md#launch-an-enhanced-session)
for refused choices.

### Agent instructions and the team memory brief

Cloudfield supplies [instructions](coordination.md#agent-instructions)
and a [memory brief](memory.md#what-sessions-see-automatically).
A workspace [context pack](knowledge.md#the-context-pack) can replace
the brief. Read it at `/run/cloudfield/context.md` in the session.

| Agent | Delivery |
| --- | --- |
| `claude`, `pi`, `omp` | `--append-system-prompt` |
| `codex` | `-c developer_instructions=...`, passed to `codex app-server`, which replaces any `developer_instructions` in your `config.toml`. Cloudfield copies the top-level value of `~/.codex/config.toml` in first. In a carried session ([security.md](security.md#carried-sessions)) this setting alone carries them, after the same screen as an instruction file; the session's own `~/.codex/config.toml` holds none. A value in a Codex profile, a project `.codex/config.toml` or a workspace `CODEX_HOME` is replaced for that launch: put such instructions in `AGENTS.md` |
| `opencode`, `copilot` | An instructions file the agent loads through its config or `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` |
| `gemini`, `cursor`, `antigravity` | After the task prompt. A launch with no task gets none |
| Enhanced sessions | Over ACP ([Enhanced sessions](enhanced-sessions.md#instructions-and-the-session-log)) |

Task text can disappear during compaction. Recover with
`cloudfield-internal skill` and `cloudfield-internal memory brief`.

### Custom and unlisted agents

In the dashboard, open **Agents** and choose **Add agent…**. Give a name and
the command that starts it, then follow the steps: install it with its own
command, and sign in. If the install puts the command outside `~/.local/bin`,
where sessions look for it, setup offers to link it there.

Or use a terminal on your computer. Replace `mycli` with an unused name and its commands.

```sh
cloudfield agent add mycli --standard "mycli {task}" --background "mycli -p {task}"
```

Check `cloudfield agent list` for `member`. In **Environment** install
the executable in `~/.local/bin`, check `command -v mycli` and sign in.
`{task}` passes as one argument without a shell.

| Option | Effect |
| --- | --- |
| `--acp` | Supplies the Enhanced command. `--acp-mode` selects its initial mode without whitespace. Check its permissions. |
| `--login` | Declares a login file for detection. Quote a path such as `'~/.cursor/auth.json'`. |
| Server `--agent-definitions` | Overrides personal and shipped commands. You can also set `CLOUDFIELD_AGENT_DEFINITIONS`. Shipped overrides can retain environment and ACP mode but lose managed hooks, status and instruction flags. |

Personal definitions apply only to your account. Avoid shipped names,
`custom` and `fake`. [Connect the inbox](harness-integration.md).

#### The `fake` agent

Use a **disposable test server** with the default service configuration
and a linked computer. This stops the service and lets a repository
script run in the sandbox without a provider login. Never use a shared
server or an untrusted checkout.

1. On your computer, start outside any repository. Use an unused name
   for the directory and workspace. Check for `pushed main to workspace demo`.

   ```sh
   (
     set -e
     mkdir demo
     cd demo
     git init -b main
     echo 'echo hello > result.txt' > agent.sh
     git add agent.sh
     git commit -m seed
     cloudfield workspace import "$PWD" --name demo
   )
   ```

2. On the test server, start the foreground process. Leave it running.

   ```sh
   sudo systemctl stop cloudfield-server &&
     sudo CLOUDFIELD_FAKE_AGENT="sh /workspace/agent.sh" cloudfield-server serve
   ```

3. On your computer, check that `cloudfield status` reaches the server.
   Launch the script and look for `result.txt` containing `hello` in
   **Changes**. Close the test session.

   ```sh
   cloudfield session "write a result file" --workspace demo --agent fake --mode standard
   ```

4. Even if the test fails, press Ctrl+C on the server to end the foreground
   process. Restore the service there. Check for `active`.

   ```sh
   sudo systemctl start cloudfield-server
   sudo systemctl is-active cloudfield-server
   ```

## Incoming coordination hooks

A coordinated Standard session can receive reminders to run
`cloudfield-internal inbox`. Without hooks or wake, read explicitly.
Background, overridden commands and `--conflict-coordination=false`
lack managed hooks. [Enhanced mail](enhanced-sessions.md#mail) uses prompts.

| Agent | Check |
| --- | --- |
| Claude Code | **Stop hook feedback** can start a turn even before your first prompt. Esc suspends wake until a turn completes. |
| Codex | The app-server delivers prompts or steers the running turn. |
| pi, omp, OpenCode | Keep extensions enabled. OpenCode needs a first turn. `OPENCODE_PURE=1` or `true` disables plugins and reporting. |
| Copilot | Boundary hooks announce mail. Idle delivery uses typed wake. |

### Typed wake

**Check for unsent text and dialogs.** In Standard Copilot, Gemini and
Cursor, Cloudfield can paste an inbox reminder and press Enter. That
can confirm a highlighted choice or submit text left after a completion,
control change or restart. The server sees keystrokes, not the input box.
The transcript records the reminder without mail bodies. Delivery does
not acknowledge mail.

| Situation | What to do |
| --- | --- |
| **Unread agent mail** in **Details → Needs you** | **Dismiss** suppresses this notice's wake across restarts. Mail stays readable. New mail can trigger a new notice. |
| **Type it now** | Clear drafts first. Any key since Enter, including arrows or Esc, can hold delivery. The server waits up to two seconds for 750 ms of quiet. If refused, read the reason. |
| No decision | While you control the terminal, delivery waits 45 seconds and holds on unsent input. CLI controllers see no card. After disconnecting, you keep control for 15 seconds. Controlled child sessions wait for release. |
| **Waiting** | Normal delivery requires bracketed paste, three seconds without output and ten without input. Check for pending requests, pause, protection, switches or an active inbox wait. Mail can wake a sleeping VM. |
| **Not sent** | The agent may have read mail first. Protection or switching to Enhanced can cancel a notice. After exit use **Resume** to restore managed delivery. |

## Status reporting

Check [status](enhanced-sessions.md#status). Standard agents without a
reporter can park after `--stall-threshold`. Answer Standard Codex
questions in the terminal. Standard Claude Code can hold a stop once for
a missing report. Standard Codex can prompt again after a completed reply
unless protected or controlled. Interrupted turns don't forward provisional
reports. A reporting child can wake its parent with its last message
(Claude Code or Codex) or `(none)`.

## Agent configuration: import and Files

Review the [upload preview](environment-home.md#upload-and-edit-configuration)
before `cloudfield config push` on your computer. **Files → My files**
edits the server home. Existing sessions sharing those files can see edits.

## Limits

Enhanced Codex shows a `spawnAgent` call without nested subagent work.
Only Claude Code and omp support [live mode switches](enhanced-sessions.md#switching-a-running-agent).
See [dashboard setup](../user-docs/harnesses.md) and
[environment management](environments.md).
