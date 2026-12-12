# Cloudfield agent sign-in investigation

12 December 2026 · [Cloudfield dcc5c1fdd](https://github.com/3xDevOps/cloudfield/tree/dcc5c1fdd) · [Before screenshots](CLO-145-before.png)

**Follow-up** · [Per-process Codex homes, execution tests and the proposed implementation](CLO-145-codex-homes.md)

## What failed

On a private server and gateway built from that commit, with invented logins and a stand-in executable, **Agents → Sign in to Codex** immediately sent `codex login --device-auth`. **Set up again** offered only that command. I checked both in dark Chromium at 1280×720 and 412×839. No browser visited a vendor sign-in page. The dashboard has its own copy in `web/src/components/agents/agent-copy.ts`, separate from `internal/harness/harness.go`. The CLI on that same instance returned the following.

```console
$ cloudfield agent login codex --as work
cloudfield: only Claude Code keeps added logins, so codex has none; cloudfield agent login codex signs in its one login
$ cloudfield agent login codex --with-api-key
cloudfield: flag provided but not defined: -with-api-key
usage: cloudfield agent login <name> [--console] [--as <login>]
       cloudfield agent login <name> --attach <login-id>
see cloudfield agent login --help
```

I could not reproduce `--device-login`. No match in tracked text with `git grep -i -- '--device-login'` or in the available history searched with `git log --all -S'--device-login' -- docs web/src cmd/aether internal/harness`. Installed `codex login --help` under an empty temporary home lists `--device-auth`, `--with-api-key` and `--with-access-token`. An older installation or external instruction remains unverified.

## The hidden route

[OpenAI authentication](https://developers.openai.com/codex/auth/) describes ChatGPT subscription access and separately billed API access. Cloudfield's [harness guide](https://github.com/3xDevOps/cloudfield/blob/dcc5c1fdd/docs/harnesses.md#codex) and `internal/sshd/signins_import.go` point to `codex login --with-api-key` inside the Environment terminal. A person could pipe a key there, or use Codex's own onboarding. The command on its own refuses a TTY and reads a pipe to EOF. See [0.172.0](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/cli/src/login.rs#L359-L379) and [0.173.0](https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/cli/src/login.rs#L359-L379), the versions pinned in Cloudfield's Enhanced adapter definition and test image. The usage label comes from `internal/quota/credentials.go` detecting a key without OAuth tokens. It tells us neither how the key got there nor whether it works.

| Session | Saved login | Server or workspace variable |
| --- | --- | --- |
| Standard | Codex app-server uses the configured login | Cloudfield does not count CODEX_API_KEY as sign-in |
| Enhanced | The Codex adapter can use the saved login | Same limitation |
| Background | Uses the saved login unless superseded | CODEX_API_KEY applies to codex exec. With the adapter installed Cloudfield runs one-shot ACP instead. Use a saved login there. |

See `internal/scheduler/agent_login.go` (environmentSignsIn and signInKeys), `internal/harness/harness.go`, [Codex exec](https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/exec/src/lib.rs#L821-L825) and [Cloudfield Background sessions](https://github.com/3xDevOps/cloudfield/blob/dcc5c1fdd/docs/enhanced-sessions.md#background-sessions). OPENAI_API_KEY is not a general replacement for the login. Workspace secrets are readable by workspace sessions and are a different scope from a personal login.

Cloudfield's scheduler counts the variable for Background generally, even though [app-server disables that override](https://github.com/openai/codex/blob/rust-v0.177.1/codex-rs/app-server/src/lib.rs#L602-L604). The [adapter checks for an explicit authentication request](https://github.com/agentclientprotocol/codex-acp/blob/v2.13.0/src/CodexAcpServer.ts#L1225-L1242). I found no DEFAULT_AUTH_REQUEST in Cloudfield's internal packages. The [offline comparison](CLO-145-codex-homes.md) confirms which setting won with two invented logins. The Assistant has a separate environment and login, outside the agent setup path.

## Separate Codex homes work

On 12 December the unpinned [Cloudfield installer](https://github.com/3xDevOps/cloudfield/blob/dcc5c1fdd/internal/harness/harness.go#L592-L595) resolved to Codex 0.177.3 in the public npm registry. The [Enhanced adapter pin](https://github.com/3xDevOps/cloudfield/blob/dcc5c1fdd/internal/harness/acp.go#L53) is 0.172.0. Both [0.177.3](https://github.com/openai/codex/blob/rust-v0.177.3/codex-rs/utils/home-dir/src/lib.rs#L13-L46) and [0.172.0](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/utils/home-dir/src/lib.rs#L13-L46) resolve CODEX_HOME per process and require an existing directory. [File storage](https://github.com/openai/codex/blob/rust-v0.177.3/codex-rs/login/src/auth/storage.rs#L167-L169) uses auth.json inside it.

I ran each published Linux binary in a fresh network-disabled container with an empty environment, one temporary HOME, two pre-created Codex directories and invented inputs. Two concurrent processes piped distinct test values to codex login --with-api-key with CODEX_HOME set to A and B respectively. Each created a separate mode-0600 record with its expected test value. Replacing A left B byte-for-byte unchanged. The default login remained absent. This passed on 0.177.3, 0.172.0 and the 0.173.0 test image version. This proves local separation. No real sign-in, OAuth refresh or vendor request was attempted.

## Cloudfield account choice

The Codex CLI offers one active cached credential per configured store. A [file store](https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/login/src/auth/storage.rs#L275-L295) replaces auth.json by rename beneath CODEX_HOME. There are also other store settings such as keyring. [A CLI profile cannot select a login](https://github.com/openai/codex/blob/rust-v0.177.1/codex-rs/cli/src/main.rs#L2030-L2055). [Saving a key clears the token fields](https://github.com/openai/codex/blob/rust-v0.177.1/codex-rs/login/src/auth/manager.rs#L1135-L1155). A different home can separate CLI state, but changing homes also changes where Codex looks for other state. Cloudfield tracks one .codex/auth.json, .codex/config.toml and conversation paths under .codex. Its [added-login service](https://github.com/3xDevOps/cloudfield/blob/dcc5c1fdd/internal/sshd/agent_logins.go) and [scheduler](https://github.com/3xDevOps/cloudfield/blob/dcc5c1fdd/internal/scheduler/agent_logins.go) both require Claude. The session subscription switch filters Codex API keys out in internal/scheduler/subscription_switch.go.

Cloudfield cannot currently register, persist, select and resume a second personal Codex login end to end in any mode. A second member's shared account is a different feature. Copying login files, pointing every session at another home or reusing Claude's single-file mount would risk losing refreshes or changing the payer of a running session. A future implementation would need independent storage and refresh, explicit selection and isolation through launch, restart, resume and usage accounting, including containers and VMs.

Until Cloudfield can select a separate home at launch, a change of the default needs an explicit replacement warning and an in-use check. A separate local Codex home can keep another login without replacing the Cloudfield default. Never recommend exporting, swapping or pasting credential files. Preserve all existing sharing rules and explain the implications of an existing account share before saving a key.

## Other shipped agents

The following paths are in `internal/harness/harness.go`, `web/src/components/agents/agent-copy.ts` and [per-agent setup](https://github.com/3xDevOps/cloudfield/blob/dcc5c1fdd/docs/harnesses.md#per-agent-setup). The dashboard and CLI should name the native choice and, where relevant, the variable and its scope. Vendor sign-ins were not exercised.

| Agent | Current path | Alternative to surface |
| --- | --- | --- |
| Claude Code | claude auth login | [Subscription or Console](https://code.claude.com/docs/en/authentication), already available with --console. Setup still points to /login. ANTHROPIC_API_KEY is separate. |
| Copilot | copilot login --device-code | [COPILOT_GITHUB_TOKEN](https://docs.github.com/en/copilot/how-tos/copilot-cli/set-up-copilot-cli/authenticate-copilot-cli) |
| Cursor | NO_OPEN_BROWSER=1 agent login | CURSOR_API_KEY |
| Gemini | NO_BROWSER=true gemini | [Paid GEMINI_API_KEY or supported Google account](https://geminicli.com/docs/get-started/authentication/) |
| Antigravity | agy | Google OAuth or Cloud project. GEMINI_API_KEY also needs modelProvider set to gemini in the agent settings. |
| OpenCode | opencode auth login | [Provider-specific sign-in](https://opencode.ai/docs/providers/) or provider key |
| pi | pi then /login | [Provider OAuth or key](https://docs.pi.dev/latest/providers) |
| oh-my-pi | omp then /login | [Provider OAuth or key](https://github.com/can1357/oh-my-pi/blob/main/docs/providers.md) |

Keep vendor choices inside the native picker where they vary by provider. Managed identity, enterprise-specific options and personal access token provisioning are separate from an API-key field. No new key vault or shared workspace secret should be created as a side effect of personal sign-in.
