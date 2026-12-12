# Appendix · Agent environments

[← Report and ranked recommendations](README.md)

Cloudfield baseline `768abba05e45192a0c3068239ab4c1ba1422ecd2`. All file references use that tree. Public sources, including unversioned guides, installers and moving tags, checked **2026-12-12**. Commands, paths and variables describe Cloudfield's configuration.

A workspace groups a repository and its base branch. A session runs one agent CLI on a task in its own sandbox. The member's environment supplies the image and persistent home. Standard exposes the terminal, Enhanced uses the Agent Client Protocol (ACP), and Background runs once. ([`docs/README.md:23-33`][src-1], [`docs/environments.md:19-24`][src-2], [`docs/harnesses.md:12-16`][src-3])

**For reproducibility, record the effective CLI, adapter, mode and login separately.** The install check resolves home executables, the adapter can select a different CLI, and the model list comes from the account's environment terminal. ([`internal/memberhome/install.go:65-75`][src-4], [`internal/harness/acp.go:114-143`][src-5], [`internal/scheduler/agent_models.go:80-108`][src-6])

## What gets installed

`cfd agent add <name> [--enhanced]` opens a fresh environment tab on a terminal. Without one, the CLI requests a server install with a ten-minute limit and log tail. Dashboard **Set up** calls `agent.install` when available and rechecks inventory. The target is `~/.local/bin`. Saving the environment is needed for software installed outside the home. ([`cmd/aether/agent.go:328-352`][src-7], [`internal/sshd/agent.go:268-296`][src-8], [`web/src/components/agents/agent-setup.tsx:65-75`][src-9], [`web/src/components/agents/agent-setup.tsx:92-102`][src-10], [`docs/harnesses.md:95-114`][src-11], [`docs/environments.md:19-24`][src-2])

All nine base install commands omit a version. The **npm** update path uses a lookup with `npm view <package> version`, a staged install of that exact result when the CLI differs, then a package exchange. It requires the home npm package directory. [`internal/harness/harness.go:435-456` and row references]

| Agent | Base install input → update | Enhanced entry point | Cloudfield profile |
|---|---|---|---|
| Claude Code | Native install script → `claude update`, session auto-updater disabled | `claude-agent-acp` | [`internal/harness/harness.go:491-497`][src-12], [`internal/harness/harness.go:517-520`][src-13], [`internal/harness/harness.go:554-557`][src-14] |
| Codex | `@openai/codex` → npm | `codex-acp` | [`internal/harness/harness.go:568-571`][src-15], [`internal/harness/harness.go:588-598`][src-16] |
| pi | `@earendil-works/pi-coding-agent` → npm, both with `--ignore-scripts` | `pi-acp` | [`internal/harness/harness.go:605-607`][src-17], [`internal/harness/harness.go:618-624`][src-18] |
| oh-my-pi | `omp.sh/install` → `omp update` | `omp acp --auto-approve` | [`internal/harness/harness.go:632-645`][src-19], [`internal/harness/harness.go:666-668`][src-20] |
| OpenCode | `opencode-ai` with `--ignore-scripts=false` → manual | `opencode acp` | [`internal/harness/harness.go:675-692`][src-21], [`internal/harness/harness.go:709-717`][src-22] |
| GitHub Copilot CLI | `@github/copilot` → npm | `copilot --acp --allow-all` | [`internal/harness/harness.go:721-728`][src-23], [`internal/harness/harness.go:749-754`][src-24] |
| Gemini CLI | `@google/gemini-cli` → npm | `gemini --acp` | [`internal/harness/harness.go:756-764`][src-25], [`internal/harness/harness.go:777-780`][src-26] |
| Cursor CLI | Cursor install script → `agent update` | `agent --force acp` | [`internal/harness/harness.go:783-790`][src-27], [`internal/harness/harness.go:799-802`][src-28] |
| Antigravity CLI | Google install script → `agy update` | None registered | [`internal/harness/harness.go:804-824`][src-29] |
| Custom name | Register with `--standard` and `--background`, install and sign in manually | Optional `--acp`, optional initial `--acp-mode` | [`cmd/aether/agent.go:354-382`][src-30], [`docs/harnesses.md:1145-1169`][src-31] |

**Upstream snapshots, 2026-12-12.** Public npm `latest` tags pointed to [Codex 0.177.3](https://registry.npmjs.org/@openai%2fcodex/0.177.3), [pi 1.10.0](https://registry.npmjs.org/@earendil-works%2fpi-coding-agent/1.10.0), [OpenCode 1.19.6](https://registry.npmjs.org/opencode-ai/1.19.6), [Copilot 1.0.125](https://registry.npmjs.org/@github%2fcopilot/1.0.125) and [Gemini 0.73.0](https://registry.npmjs.org/@google%2fgemini-cli/0.73.0). These versions are examples, never evidence of a member's install.

[Claude's native setup guide](https://code.claude.com/docs/en/setup) documents the default latest channel, [Cursor's script](https://cursor.com/install) linked `agent` to `2026.12.10-bbb5732`, and [Google's script](https://antigravity.google/cli/install.sh) reads a platform manifest (all unversioned). The [oh-my-pi installer](https://omp.sh/install) (unversioned) requests the latest stable binary by default, as does its [18.20.3 source](https://github.com/can1357/oh-my-pi/blob/v18.20.3/scripts/install.sh#L284-L315).

### Which version runs

1. **Executable lookup.** Cloudfield prepends the launcher's `~/.local/bin` to `PATH`. When borrowing an installation from a shared account, it mounts the owner's installation read-only and appends its bin directory after the image paths. With managed homes, **Installed** checks executable files and resolvable links in homes. **Enhanced installed** requires both executables from the same home. An image-only CLI can therefore be on `PATH` while absent from inventory. ([`internal/scheduler/environment.go:174-181`][src-32], [`internal/scheduler/environment.go:255-264`][src-33], [`internal/scheduler/environment.go:793-837`][src-34], [`internal/memberhome/install.go:18-75`][src-35], [`internal/sshd/agent.go:255-266`][src-36])
2. **Mode.** The server defaults to Enhanced when that check succeeds. Dashboard setup initially suggests Standard for Claude Code, pi and Antigravity. Background only takes ACP for Codex, oh-my-pi, OpenCode, Copilot, Gemini and Cursor when detected. Otherwise it uses the headless CLI, including Claude Code and pi even with adapters. A fresh custom name can opt into Enhanced but lacks the Background ACP default. ([`docs/harnesses.md:32-42`][src-37], [`internal/scheduler/environment.go:958-974`][src-38], [`internal/scheduler/scheduler.go:1380-1403`][src-39], [`internal/harness/harness.go:244-274`][src-40], [`docs/enhanced-sessions.md:1248-1253`][src-41])
3. **Adapter.** For the three adapter profiles `--enhanced` appends the corresponding pinned npm install. For Claude Code and Codex a nonempty executable override wins. Otherwise Cloudfield compares the launcher's npm manifest version or native filename with the threshold below. An older version, including a prerelease at the threshold, leaves the choice to the adapter immediately. A qualifying version selects the session's executable in `~/.local/bin` if present. Only unknown metadata or a missing executable on that qualifying path triggers a ten-second `PATH` probe with `--version`. The probe sets the override only if the CLI qualifies. ([`internal/harness/acp.go:51-55`][src-42], [`internal/harness/acp.go:123-143`][src-43], [`internal/harness/acp.go:164-182`][src-44], [`internal/memberhome/install.go:111-147`][src-45], [`internal/scheduler/acp_keeper_ahead.go:39-60`][src-46])

| Cloudfield pin | Published resolution when Cloudfield supplies no path |
|---|---|
| `@agentclientprotocol/claude-agent-acp@0.86.0` · `CLAUDE_CODE_EXECUTABLE` · 2.1.287 ([`internal/harness/acp.go:52`][src-47]) | [Adapter 0.86.0](https://registry.npmjs.org/@agentclientprotocol%2fclaude-agent-acp/0.86.0) specifies [Agent SDK 0.3.287](https://registry.npmjs.org/@anthropic-ai%2fclaude-agent-sdk/0.3.287), whose `claudeCodeVersion` is 2.1.287. [Adapter code](https://cdn.jsdelivr.net/npm/@agentclientprotocol/claude-agent-acp@0.86.0/dist/acp-agent.js) resolves the SDK's platform binary in `claudeCliPath`. |
| `@agentclientprotocol/codex-acp@2.13.0` · `CODEX_PATH` · 0.172.0 ([`internal/harness/acp.go:53`][src-48]) | [Adapter 2.13.0](https://registry.npmjs.org/@agentclientprotocol%2fcodex-acp/2.13.0) declares `@openai/codex ^0.172.0`. [`startCodexConnection`](https://cdn.jsdelivr.net/npm/@agentclientprotocol/codex-acp@2.13.0/dist/index.js) resolves the dependency. Cloudfield records the highest match at pin refresh, so the installed patch can differ ([`scripts/bump-agent-pins.sh:51-54`][src-49]). |
| `pi-acp@0.0.34` · no CLI threshold ([`internal/harness/acp.go:54`][src-50]) | [Adapter 0.0.34](https://cdn.jsdelivr.net/npm/pi-acp@0.0.34/dist/index.js) starts `PI_ACP_PI_COMMAND` or `pi` on Linux with `--mode rpc --no-themes` (`getPiCommand`, `PiRpcProcess.spawn`). |

**Separate version checks.** Standard Codex rejects recognizable versions below 0.131.0 and lets unrecognized output proceed. Cloudfield pins the VM oh-my-pi login broker at 18.20.3 and checks the session executable for at least 19.2.0 for side questions. The built-in Assistant has its own home, login and pinned adapter installation, including an exact Codex dependency. ([`internal/codexapp/launch.go:34-36`][src-51], [`internal/codexapp/launch.go:121-160`][src-52], [`internal/serversetup/omp.go:15-26`][src-53], [`internal/harness/acp.go:93-98`][src-54], [`docs/assistant.md:16-30`][src-55], [`internal/scheduler/assistant_container.go:484-492`][src-56])

**Updates.** Launch starts a due check asynchronously per home and agent, initially after server start, then after six hours or 15 minutes on failure. Image-only, borrowed-only, overridden and custom installs and OpenCode are skipped. `sudo cfd-server config set agent-update false` plus restart disables checks. After CLI update success the updater reconciles an existing adapter package to its pin, never adding a missing package. The timeline compares CLI version output, so an adapter-only change can pass silently. In VMs, processes already running from a program disk keep their version. A new process can read the updated program through the file service before the next cold boot. ([`docs/harnesses.md:739-771`][src-57], [`internal/scheduler/harness_update.go:49-85`][src-58], [`internal/harness/acp.go:185-201`][src-59], [`internal/scheduler/harness_update.go:170-204`][src-60], [`docs/vm-guest.md:929-961`][src-61])

**CI coverage.** The unpinned smoke fixture checks headless argument parsing without logins for Claude Code, Codex and OpenCode. The separate mock-model suite covers all three modes for [Claude Code 2.1.308](https://registry.npmjs.org/@anthropic-ai%2fclaude-code/2.1.308), [Codex 0.173.0](https://registry.npmjs.org/@openai%2fcodex/0.173.0), [OpenCode 1.19.6](https://registry.npmjs.org/opencode-ai/1.19.6) and [OpenCode 2.4.5](https://registry.npmjs.org/@opencode%2fcli/2.4.5). Its image selects only the Claude and Codex adapter pins. The registry test checks all three adapter pins against the snapshot. Six agents fall outside that real-agent matrix. ([`.github/workflows/ci-suite.yml:185-192`][src-62], [`images/smoke/Dockerfile:28-40`][src-63], [`docs/testing.md:645-660`][src-64], [`images/agents/Dockerfile:9-25`][src-65], [`docs/testing.md:709-722`][src-66], [`internal/harness/acp_test.go:41-62`][src-67])

**Reading test evidence.** The weekly pin job proposes updates through a pull request. ACP initialization reads the peer's advertised version. Recorded fixtures can lag the pin. The Codex fixture identifies `codex-acp` 2.1.1 while this baseline installs 2.13.0. ([`docs/testing.md:914-929`][src-68], [`internal/acphost/conn.go:318-337`][src-69], [`internal/acphost/acpmock/fixtures/codex.json:4-7`][src-70], [`internal/harness/acp.go:53`][src-48])

## How a login reaches a session

`cfd agent login <name>` and **Agents → Sign in** run the registered command in the member's environment. Only Codex is marked for non-terminal device login. Copilot's device command still takes the interactive route. The sign-in dialog does no callback forwarding. For a loopback callback use `cfd forward terminal <callback-port>` on the client. ([`cmd/aether/agent_login.go:75-110`][src-71], [`docs/harnesses.md:119-163`][src-72], [`internal/harness/harness.go:751-753`][src-73])

Paths are relative to the home. Passthrough lists the server variables copied into sessions when set. Workspace variables, then secrets, overlay those values before fixed profile settings and model configuration. Use `cfd workspace env set --secret ANTHROPIC_API_KEY` to supply a workspace key from stdin. Passing a variable establishes no guarantee about which credential the agent uses. ([`docs/harnesses.md:218-228`][src-74], [`internal/harness/harness.go:1047-1058`][src-75], [`internal/scheduler/environment.go:465-485`][src-76], [`internal/scheduler/environment.go:159-173`][src-77])

| Agent | Login command | Default path checked | Server passthrough | Cloudfield profile |
|---|---|---|---|---|
| Claude Code | `claude auth login` or add `--console` | `.claude/.credentials.json` plus owner checks below | `ANTHROPIC_API_KEY`, `ANTHROPIC_BASE_URL` | [`internal/harness/harness.go:507-520`][src-78], [`internal/harness/harness.go:554-556`][src-79] |
| Codex | `codex login --device-auth` | `.codex/auth.json` | `CODEX_API_KEY`, `OPENAI_API_KEY` | [`internal/harness/harness.go:579-580`][src-80], [`internal/harness/harness.go:594-595`][src-81] |
| pi | `pi` | `.pi/agent/auth.json` | `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` | [`internal/harness/harness.go:610-611`][src-82], [`internal/harness/harness.go:621`][src-83] |
| oh-my-pi | `omp` | `.omp/agent` directory | pi's pair plus `ANTHROPIC_BASE_URL` | [`internal/harness/harness.go:649-655`][src-84], [`internal/harness/harness.go:667`][src-85] |
| OpenCode | `opencode auth login` | `.local/share/opencode/auth.json` | oh-my-pi's three plus `OPENAI_BASE_URL` | [`internal/harness/harness.go:684-685`][src-86], [`internal/harness/harness.go:715`][src-87] |
| Copilot | `copilot login --device-code` | `.copilot/config.json` | `COPILOT_GITHUB_TOKEN`, `COPILOT_PROVIDER_BASE_URL`, `COPILOT_PROVIDER_API_KEY` | [`internal/harness/harness.go:739-753`][src-88] |
| Gemini | `NO_BROWSER=true gemini` | `.gemini/oauth_creds.json` or `.gemini/.env` | `GEMINI_API_KEY`, `GOOGLE_GEMINI_BASE_URL` | [`internal/harness/harness.go:771-779`][src-89] |
| Cursor | `NO_OPEN_BROWSER=1 agent login` | `.config/cursor/auth.json` | `CURSOR_API_KEY` | [`internal/harness/harness.go:791-801`][src-90] |
| Antigravity | `agy` | `.gemini/antigravity-cli/antigravity-oauth-token` | Gemini's pair | [`internal/harness/harness.go:813-822`][src-91] |
| Fresh custom name | Manual | Optional `--login <path>` | None declared | [`docs/harnesses.md:1153-1165`][src-92], [`internal/harness/harness.go:244-274`][src-40] |

- **Presence and refusal.** `cfd agent list --json` separates `login_found` (any nonempty declared file or directory), `login_problem` and `login_blocks_launch`. With only a default login, a missing personal file alone permits launch. Only Claude Code and Codex get local OAuth checks that can block a new session. ACP authentication refusals warn until the login changes, a qualifying turn succeeds or the server restarts. ([`internal/protocol/wire.go:1314-1324`][src-93], [`internal/sshd/agent.go:225-252`][src-94], [`internal/memberhome/login.go:217-246`][src-95], [`internal/quota/credentials.go:83-115`][src-96], [`docs/harnesses.md:239-265`][src-97], [`docs/harnesses.md:285-297`][src-98], [`docs/teams.md:960-966`][src-99])
- **Variable exceptions.** Cloudfield bypasses the file block for a nonempty `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_USE_BEDROCK` or `CLAUDE_CODE_USE_VERTEX` for Claude, or `CODEX_API_KEY` for Background Codex. That check uses the mode even when Background takes ACP. For all modes the guide recommends `codex login --with-api-key`. ([`internal/scheduler/agent_login.go:168-197`][src-100], [`internal/scheduler/agent_login.go:308-319`][src-101], [`docs/harnesses.md:225-230`][src-102]) [Codex adapter 2.13.0](https://cdn.jsdelivr.net/npm/@agentclientprotocol/codex-acp@2.13.0/dist/index.js) checks `CODEX_API_KEY` then `OPENAI_API_KEY` in its API-key authentication handler. Its `checkAuthorization` can still return `auth_required` without a default authentication request. Key-only Background ACP remains unverified.
- **Shared accounts.** The launcher keeps their home, image and Git identity. The account owner supplies the declared login paths, quota and cost attribution. Missing owner login blocks a share. Cloudfield pins Claude and Gemini OAuth files across containers for refresh visibility on Docker Engine 26.0 or later. Isolated sessions overlay the home and mount existing individual login files through it. ([`internal/scheduler/environment.go:660-684`][src-103], [`docs/teams.md:980-985`][src-104], [`docs/teams.md:1004-1020`][src-105], [`internal/scheduler/environment.go:196-229`][src-106], [`internal/scheduler/environment.go:853-875`][src-107])
- **Claude logins.** For the owner's default login Cloudfield labels subscription first, then Console key (`~/.claude.json` or legacy `~/.claude/.config.json`), then profile (`~/.config/anthropic`). Billing can differ. A default share carries only the subscription file. `cfd agent login claude --as <name> [--console]` creates a separately mounted subscription or Console profile, excluding saved API keys. Only the owner names a login. Shared selection follows the owner's order, requiring automatic use and sharing. Cloudfield clears passthrough variables for the added-login sign-in. At launch, a competing sign-in from variables or `~/.claude/settings.json` can block that login. Isolated sessions refuse added Console logins. ([`docs/harnesses.md:371-419`][src-108], [`internal/scheduler/agent_logins.go:349`][src-109], [`internal/scheduler/environment.go:163-168`][src-110], [`internal/scheduler/agent_login.go:267-299`][src-111], [`internal/scheduler/agent_logins_launch.go:50-92`][src-112], [`docs/teams.md:1036-1063`][src-113], [`docs/agents.md:793-805`][src-114])
- **Reauthentication.** Switching a healthy default Claude login checks for sessions using it. Replacing an added login leaves running sessions on the old files. Start a new session for the replacement. On Enhanced auth failure the dashboard offers terminal methods advertised by the ACP server. Signing in alone does not restart a stopped agent. ([`docs/agents.md:403-421`][src-115], [`docs/agents.md:681-694`][src-116], [`web/src/routes/run/session-failure.tsx:140-161`][src-117], [`web/src/routes/run/session-failure.tsx:216-245`][src-118])
- **VM exceptions.** Copilot and Antigravity get seeded login and settings files at cold start, including Copilot's `mcp-config.json`. OpenCode's provider file remains shared while its Console database is session-local by default. Docker shares the oh-my-pi directory. VMs use the account's broker for logins and refresh, with session-local databases. ([`docs/harnesses.md:908-957`][src-119], [`docs/harnesses.md:970-977`][src-120], [`docs/harnesses.md:1419-1422`][src-121])
- **Custom definitions.** Member definitions run only on the member's own account. Shipped names, `custom` and `fake` are reserved. An administrator's `--agent-definitions` wins. An explicit executable override of a shipped name inherits registry environment and model/effort settings but loses managed updates. Inventory still describes shipped names from the registry. ([`internal/sshd/agent.go:46-52`][src-122], [`docs/harnesses.md:1171-1178`][src-123], [`internal/scheduler/scheduler.go:1411-1463`][src-124], [`internal/harness/harness.go:244-274`][src-40], [`internal/sshd/agent.go:154-173`][src-125])

**Moving sign-ins between servers.** Among agents, `cfd export --logins` includes Claude subscriptions and supported Codex logins in a separate encrypted file. `cfd import --logins` creates added Claude logins outside the home and skips Codex, which needs a fresh sign-in. ([`docs/privacy.md:1021-1051`][src-126], [`docs/privacy.md:1216-1222`][src-127], [`docs/privacy.md:1257-1276`][src-128])

## Models and effort

**Discovery.** The dashboard, `cfd agent models <name> [--account <member-id>] [--refresh]` and connector `aether_launch_options` use `agent.models`. Only Claude Code (safe-mode stream-JSON initialization) and Codex (app-server `model/list`, hidden entries removed) have probes. All other names return an empty list. The picker accepts typed IDs. ([`cmd/aether/agent.go:163-170`][src-129], [`web/src/components/launch/model-picker.tsx:16-41`][src-130], [`internal/ops/launch.go:381-404`][src-131], [`internal/scheduler/agent_models.go:20-43`][src-132], [`internal/scheduler/agent_models.go:87-91`][src-133], [`internal/scheduler/agent_models.go:330-389`][src-134])

The probe runs the account owner's CLI with server passthrough in their environment terminal. For a share the owner's terminal must already be running. The cache key is member plus agent. It cannot distinguish added logins, workspaces or adapter versions. Success lasts an hour, failure one minute. Failure returns the error with the last good list. Without one Codex tries `~/.codex/models_cache.json`. The updater expires the entry on a CLI version change or failure. ([`internal/scheduler/agent_models.go:45-63`][src-135], [`internal/scheduler/agent_models.go:103-130`][src-136], [`internal/scheduler/agent_models.go:201-221`][src-137], [`internal/scheduler/agent_models.go:252-285`][src-138], [`internal/scheduler/harness_update.go:195-198`][src-139])

**Selection.** `cfd session --model <id> --effort <level>` accepts single arguments up to 128 and 32 bytes respectively, without leading dash, whitespace or controls. Empty leaves the agent default. The nine profiles above declare `--model <id>` for direct execution, with oh-my-pi using `--model=<id>`. Only five publish `effort_levels` via `agent.list`. The dashboard shows the effort picker only for those five. ([`internal/domain/domain.go:317-327`][src-140], [`internal/domain/domain.go:354-364`][src-141], [`docs/harnesses.md:1040-1054`][src-142], [`internal/harness/harness.go:645`][src-143], [`internal/sshd/agent.go:194-206`][src-144], [`docs/harnesses.md:1081-1099`][src-145])

| Agent | Direct flag → expected ACP option | Cloudfield launch levels | Source |
|---|---|---|---|
| Claude Code | `--effort` → `effort` | low, medium, high, xhigh, max | [`docs/harnesses.md:1090`][src-146] |
| Codex | `-c model_reasoning_effort=…` → `reasoning_effort` | low, medium, high, xhigh, max, ultra | [`docs/harnesses.md:1091`][src-147] |
| pi | `--thinking` → `thought_level` | off, minimal, low, medium, high, xhigh, max | [`docs/harnesses.md:1092`][src-148] |
| oh-my-pi | `--thinking=…` → `thinking` | pi's levels plus auto | [`docs/harnesses.md:1093`][src-149] |
| Copilot | `--reasoning-effort` on both commands | none, minimal, low, medium, high, xhigh, max | [`internal/harness/harness.go:729-731`][src-150], [`internal/scheduler/acp_keeper_ahead.go:35-41`][src-151] |

- For direct execution Cloudfield rejects a requested model or effort when the profile lacks its flag. With ACP, listed levels still constrain launch, but an empty list allows an effort request through to the agent. This covers OpenCode, Gemini, Cursor and custom ACP. Cloudfield sets the advertised model option or calls `session/set_model`, then finds effort by category `thought_level` except for Copilot's startup flag. ([`internal/scheduler/launch.go:1024-1053`][src-152], [`internal/harness/harness.go:889-903`][src-153], [`internal/acphost/options.go:369-427`][src-154], [`internal/scheduler/acp_opening.go:230-274`][src-155])
- Enhanced records refusal notices and can continue on the current/default model. Background over ACP fails on refusal. In Enhanced, `cfd session set <session-id> --model <id> --effort <level>` uses live options. A successful model change survives a failed effort change. Standard changes stay in the terminal. ([`internal/scheduler/acp_driver.go:1676-1680`][src-156], [`docs/enhanced-sessions.md:89-149`][src-157])
- OpenCode also gets `OPENCODE_CONFIG_CONTENT`. Its managed Standard wrapper accepts majors 1 and 2. On 2 it removes `--model`, requires a configured model for fresh sessions and restricts the provider, leaving the exact model within it uncertain. `OPENCODE_PURE=1` skips this wrapper. ([`internal/harness/harness.go:689-692`][src-158], [`internal/harness/native_opencode.go:22-86`][src-159], [`docs/harnesses.md:597-625`][src-160])

## What usage means

| Question | Cloudfield evidence and limits |
|---|---|
| How much subscription quota remains? | `cfd account usage [--json]` and the dashboard use server-side reads of native Claude and Codex logins against vendor endpoints. The service caches success for 60 seconds, can return stale or unavailable data and does no OAuth refresh. The guide flags the endpoints as nonpublic. API keys, Console and all other agents lack quota windows. The RPC can target an owner's added login. A share exposes only the default login to that read. ([`docs/harnesses.md:194-205`][src-161], [`docs/harnesses.md:775-793`][src-162], [`internal/quota/service.go:241-287`][src-163], [`internal/sshd/usage.go:34-46`][src-164], [`internal/sshd/usage.go:107-116`][src-165]) |
| Could Cloudfield change accounts? | At launch, 95% in a current five-hour or seven-day Claude window or primary or secondary Codex window triggers fallback consideration. A read gets three seconds. Fallback cannot borrow another owner's installation. An unreadable result normally preserves the requested account. Eligible automatic logins on the account come first, then eligible accounts by remaining quota or specified order. An unnamed per-use login yields to known capacity. `--no-fallback` disables automatic moves. ([`internal/fallback/fallback.go:24-32`][src-166], [`internal/fallback/fallback.go:49-58`][src-167], [`internal/fallback/fallback.go:485-530`][src-168], [`internal/scheduler/environment.go:976-989`][src-169], [`docs/teams.md:1090-1116`][src-170], [`docs/agents.md:815-837`][src-171]) |
| What happens mid-session? | A recognized limit signal can move Claude Code in Enhanced, Background or reporting Standard, and Codex only over ACP. OpenCode's quota error can stop work without a fallback. Other agents have no automatic move. Only spent balance qualifies for switching Claude logins within one account. An owner's reported exhaustion with unreadable usage can be remembered for 30 minutes. ([`internal/acphost/usagelimit.go:13-43`][src-172], [`docs/harnesses.md:795-825`][src-173], [`docs/agents.md:853-862`][src-174], [`docs/agents.md:884-894`][src-175]) |
| What did a session consume? | Enhanced can display context used and size. For spend, Cloudfield counts increases in reported USD totals and drops ACP turn tokens without a cost report. Claude Background has a separate stream-JSON parser. Insights documents metering for Claude Enhanced and Background, plus oh-my-pi and OpenCode over ACP. Standard and the remaining cases are unmetered, so totals are a lower bound. ([`internal/acphost/project.go:199-209`][src-176], [`internal/acphost/session.go:818-831`][src-177], [`internal/acphost/spend.go:44-53`][src-178], [`internal/scheduler/acp_driver.go:1955-1967`][src-179], [`internal/adapter/claude.go:133-146`][src-180], [`docs/insights.md:82-105`][src-181]) |

## Which way MCP runs

**Inside a session.** Cloudfield's Model Context Protocol (MCP) bridge exposes session operations such as `aether_inbox`, `aether_report` and memory search over the session socket. A shell-capable agent can use `cloudfield-internal` directly. Standard and direct Background get no automatic MCP registration. With a coordination directory, the ACP driver offers one stdio server, `aether`, running `/opt/aether/aether-server mcp` on new, resume and load, including Background over ACP and custom Enhanced. ([`docs/mcp-bridge.md:54-75`][src-182], [`internal/scheduler/launch.go:1024-1043`][src-183], [`internal/scheduler/coordination.go:156-161`][src-184], [`docs/mcp-bridge.md:92-122`][src-185], [`internal/scheduler/acp_driver.go:995-998`][src-186], [`internal/scheduler/acp_driver.go:1354-1384`][src-187], [`internal/acphost/conn.go:342-372`][src-188])

[ACP v1 session setup](https://agentclientprotocol.com/protocol/v1/session-setup) defines the server list. Treat delivery of that list and successful tool discovery as separate checks.

| Agent | Upstream evidence for processing the list |
|---|---|
| Claude Code, Codex | [Claude adapter 0.86.0](https://cdn.jsdelivr.net/npm/@agentclientprotocol/claude-agent-acp@0.86.0/dist/acp-agent.js) merges requested servers into SDK options. [Codex adapter 2.13.0](https://cdn.jsdelivr.net/npm/@agentclientprotocol/codex-acp@2.13.0/dist/index.js) builds `mcp_servers` in `createSessionConfig` and can skip duplicate names. |
| pi | [pi-acp 0.0.34](https://cdn.jsdelivr.net/npm/pi-acp@0.0.34/dist/index.js) stores `this.mcpServers`. I found no subsequent read or forwarding into the pi RPC process. Plan on the session CLI for coordination. |
| oh-my-pi, OpenCode | [oh-my-pi 19.5.1](https://github.com/can1357/oh-my-pi/blob/v19.5.1/packages/coding-agent/src/modes/acp/acp-agent.ts#L3597-L3708) configures an MCP manager. [OpenCode 1.19.6](https://github.com/anomalyco/opencode/blob/v1.19.6/packages/opencode/src/acp/service.ts#L1010-L1078) registers local commands. [OpenCode 2.5.1](https://github.com/anomalyco/opencode/blob/v2.5.1/packages/cli/src/acp/service.ts#L287-L298) accepts client-supplied stdio and HTTP, rejecting SSE. |
| Gemini, Copilot | [Gemini 0.73.0](https://cdn.jsdelivr.net/npm/@google/gemini-cli@0.73.0/bundle/gemini-26TLSIQJ.js) merges ACP entries over settings in `newSessionConfig`. [GitHub's ACP guide](https://docs.github.com/en/copilot/reference/copilot-cli-reference/acp-server) documents MCP servers in `session/new` (unversioned, Copilot 1.0.125 implementation unchecked). |
| Cursor, Antigravity | [Cursor's 2026-01-16 CLI notes](https://cursor.com/changelog/cli-jan-16-2026) describe interactive MCP management. ACP list handling remains unverified. Google documents [local and remote MCP](https://antigravity.google/docs/mcp/) and [`agy acp`](https://antigravity.google/docs/cli/acp/) (both unversioned). This differs from the baseline guide's upstream assertion. Cloudfield still has no Antigravity ACP route ([`docs/harnesses.md:695-697`][src-189], [`internal/harness/harness.go:804-824`][src-29]). |
| Custom | Depends on the supplied server. Cloudfield accepts its command and initial mode without declaring MCP support ([`internal/harness/harness.go:96-110`][src-190], [`internal/harness/harness.go:127-142`][src-191]). |

**External tools used by an agent.** Cloudfield leaves user MCP configuration to the agent. `cfd config push` excludes credential and runtime paths and copies eligible files under registered roots, with shipped roots for Claude Code, Codex, pi, oh-my-pi and OpenCode. **Files → My files** also reaches the rest of the home. A reload may be needed. ([`internal/scheduler/coordination.go:156-161`][src-184], [`internal/sshd/config.go:96-132`][src-192], [`internal/harness/harness.go:547`][src-193], [`internal/harness/harness.go:582`][src-194], [`internal/harness/harness.go:612`][src-195], [`internal/harness/harness.go:660`][src-196], [`internal/harness/harness.go:687`][src-197], [`docs/environment-home.md:244-265`][src-198], [`docs/environment-home.md:280-285`][src-199], [`docs/environment-home.md:305-312`][src-200]) For example, [Codex's default MCP configuration](https://developers.openai.com/codex/mcp/) is inside `~/.codex/config.toml`, while [Claude Code's user-scoped servers](https://code.claude.com/docs/en/mcp) live in `~/.claude.json`, outside `~/.claude/` (both unversioned).

**External clients using Cloudfield.** The ChatGPT and Claude connector endpoint exposes Cloudfield through the edge over Streamable HTTP with member OAuth and read, write or control scopes. `aether_launch_options` reports accounts, agents, modes, usage and optional model discovery. Direct connector launch accepts a model and account fallback choices but has no effort or named-login field. The Assistant uses its own socket and tool registration. ([`docs/connectors.md:1-24`][src-201], [`docs/connectors.md:344-371`][src-202], [`internal/connector/connector.go:191-205`][src-203], [`internal/connector/connector.go:282-321`][src-204], [`internal/ops/launch.go:157-168`][src-205], [`internal/ops/write.go:30-59`][src-206], [`docs/mcp-bridge.md:285-296`][src-207])

## Verification boundary

Static source and guide review only. I checked package metadata and compared the linked adapter and Gemini JavaScript byte-for-byte with files from integrity-checked npm archives. The live Claude installer was inaccessible. I used its published setup guide. I did not resolve platform downloads, inspect installed versions or accounts, run installers, agents, CI or tests, exercise login, query quota, confirm billing or model entitlement, or establish any MCP connection. Product behavior outside the cited versions remains unverified.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/README.md#L23-L33
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/environments.md#L19-L24
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L12-L16
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/memberhome/install.go#L65-L75
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L114-L143
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L80-L108
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/cmd/aether/agent.go#L328-L352
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/agent.go#L268-L296
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/web/src/components/agents/agent-setup.tsx#L65-L75
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/web/src/components/agents/agent-setup.tsx#L92-L102
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L95-L114
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L491-L497
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L517-L520
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L554-L557
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L568-L571
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L588-L598
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L605-L607
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L618-L624
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L632-L645
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L666-L668
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L675-L692
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L709-L717
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L721-L728
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L749-L754
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L756-L764
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L777-L780
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L783-L790
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L799-L802
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L804-L824
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/cmd/aether/agent.go#L354-L382
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1145-L1169
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L174-L181
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L255-L264
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L793-L837
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/memberhome/install.go#L18-L75
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/agent.go#L255-L266
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L32-L42
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L958-L974
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1403
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L244-L274
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1248-L1253
[src-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L51-L55
[src-43]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L123-L143
[src-44]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L164-L182
[src-45]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/memberhome/install.go#L111-L147
[src-46]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_keeper_ahead.go#L39-L60
[src-47]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L52
[src-48]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L53
[src-49]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/scripts/bump-agent-pins.sh#L51-L54
[src-50]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L54
[src-51]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L34-L36
[src-52]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L121-L160
[src-53]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/serversetup/omp.go#L15-L26
[src-54]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L93-L98
[src-55]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/assistant.md#L16-L30
[src-56]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/assistant_container.go#L484-L492
[src-57]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L739-L771
[src-58]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/harness_update.go#L49-L85
[src-59]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L185-L201
[src-60]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/harness_update.go#L170-L204
[src-61]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/vm-guest.md#L929-L961
[src-62]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/.github/workflows/ci-suite.yml#L185-L192
[src-63]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/smoke/Dockerfile#L28-L40
[src-64]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L645-L660
[src-65]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/agents/Dockerfile#L9-L25
[src-66]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L709-L722
[src-67]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_test.go#L41-L62
[src-68]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L914-L929
[src-69]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L318-L337
[src-70]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/acpmock/fixtures/codex.json#L4-L7
[src-71]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/cmd/aether/agent_login.go#L75-L110
[src-72]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L119-L163
[src-73]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L751-L753
[src-74]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L218-L228
[src-75]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L1047-L1058
[src-76]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L465-L485
[src-77]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L159-L173
[src-78]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L507-L520
[src-79]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L554-L556
[src-80]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L579-L580
[src-81]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L594-L595
[src-82]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L610-L611
[src-83]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L621
[src-84]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L649-L655
[src-85]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L667
[src-86]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L684-L685
[src-87]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L715
[src-88]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L739-L753
[src-89]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L771-L779
[src-90]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L791-L801
[src-91]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L813-L822
[src-92]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1153-L1165
[src-93]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/protocol/wire.go#L1314-L1324
[src-94]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/agent.go#L225-L252
[src-95]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/memberhome/login.go#L217-L246
[src-96]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/quota/credentials.go#L83-L115
[src-97]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L239-L265
[src-98]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L285-L297
[src-99]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L960-L966
[src-100]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_login.go#L168-L197
[src-101]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_login.go#L308-L319
[src-102]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L225-L230
[src-103]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L660-L684
[src-104]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L980-L985
[src-105]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L1004-L1020
[src-106]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L196-L229
[src-107]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L853-L875
[src-108]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L371-L419
[src-109]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_logins.go#L349
[src-110]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L163-L168
[src-111]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_login.go#L267-L299
[src-112]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_logins_launch.go#L50-L92
[src-113]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L1036-L1063
[src-114]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/agents.md#L793-L805
[src-115]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/agents.md#L403-L421
[src-116]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/agents.md#L681-L694
[src-117]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/web/src/routes/run/session-failure.tsx#L140-L161
[src-118]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/web/src/routes/run/session-failure.tsx#L216-L245
[src-119]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L908-L957
[src-120]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L970-L977
[src-121]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1419-L1422
[src-122]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/agent.go#L46-L52
[src-123]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1171-L1178
[src-124]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1411-L1463
[src-125]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/agent.go#L154-L173
[src-126]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/privacy.md#L1021-L1051
[src-127]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/privacy.md#L1216-L1222
[src-128]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/privacy.md#L1257-L1276
[src-129]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/cmd/aether/agent.go#L163-L170
[src-130]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/web/src/components/launch/model-picker.tsx#L16-L41
[src-131]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/ops/launch.go#L381-L404
[src-132]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L20-L43
[src-133]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L87-L91
[src-134]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L330-L389
[src-135]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L45-L63
[src-136]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L103-L130
[src-137]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L201-L221
[src-138]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/agent_models.go#L252-L285
[src-139]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/harness_update.go#L195-L198
[src-140]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/domain/domain.go#L317-L327
[src-141]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/domain/domain.go#L354-L364
[src-142]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1040-L1054
[src-143]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L645
[src-144]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/agent.go#L194-L206
[src-145]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1081-L1099
[src-146]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1090
[src-147]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1091
[src-148]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1092
[src-149]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1093
[src-150]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L729-L731
[src-151]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_keeper_ahead.go#L35-L41
[src-152]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1024-L1053
[src-153]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L889-L903
[src-154]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/options.go#L369-L427
[src-155]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_opening.go#L230-L274
[src-156]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1676-L1680
[src-157]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L89-L149
[src-158]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L689-L692
[src-159]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_opencode.go#L22-L86
[src-160]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L597-L625
[src-161]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L194-L205
[src-162]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L775-L793
[src-163]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/quota/service.go#L241-L287
[src-164]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/usage.go#L34-L46
[src-165]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/usage.go#L107-L116
[src-166]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/fallback/fallback.go#L24-L32
[src-167]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/fallback/fallback.go#L49-L58
[src-168]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/fallback/fallback.go#L485-L530
[src-169]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L976-L989
[src-170]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L1090-L1116
[src-171]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/agents.md#L815-L837
[src-172]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/usagelimit.go#L13-L43
[src-173]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L795-L825
[src-174]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/agents.md#L853-L862
[src-175]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/agents.md#L884-L894
[src-176]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/project.go#L199-L209
[src-177]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L818-L831
[src-178]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/spend.go#L44-L53
[src-179]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1955-L1967
[src-180]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/adapter/claude.go#L133-L146
[src-181]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/insights.md#L82-L105
[src-182]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/mcp-bridge.md#L54-L75
[src-183]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1024-L1043
[src-184]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/coordination.go#L156-L161
[src-185]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/mcp-bridge.md#L92-L122
[src-186]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L995-L998
[src-187]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1354-L1384
[src-188]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L342-L372
[src-189]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L695-L697
[src-190]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L96-L110
[src-191]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L127-L142
[src-192]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/config.go#L96-L132
[src-193]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L547
[src-194]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L582
[src-195]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L612
[src-196]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L660
[src-197]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L687
[src-198]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/environment-home.md#L244-L265
[src-199]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/environment-home.md#L280-L285
[src-200]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/environment-home.md#L305-L312
[src-201]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/connectors.md#L1-L24
[src-202]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/connectors.md#L344-L371
[src-203]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/connector/connector.go#L191-L205
[src-204]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/connector/connector.go#L282-L321
[src-205]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/ops/launch.go#L157-L168
[src-206]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/ops/write.go#L30-L59
[src-207]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/mcp-bridge.md#L285-L296
