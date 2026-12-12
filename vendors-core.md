# Four coding agents and their integration contracts

[← Report and ranked recommendations](README.md)

**Recommendation.** Keep Agent Client Protocol (ACP) v1 as the common interface.
Evaluate direct Codex app-server first if a client needs finer control of turns
or approvals. Check the Claude adapter and its SDK together. For Copilot and
Cursor, verify the capabilities of the launched CLI before promising that a
conversation can survive a restart.

**Snapshot, 2026-12-12 UTC.** All Cloudfield references are to
`768abba05e45192a0c3068239ab4c1ba1422ecd2`. Every unversioned guide, registry
entry, installer and release channel linked below was read on **2026-12-12**.
Versions identify the releases compared. Rolling guides do not establish which
build first shipped a feature.

## What moves independently

Cloudfield shows the terminal in Standard sessions and drives the agent over
ACP in Enhanced sessions ([`docs/harnesses.md:12-16`][src-1]). For a single Background
task, Claude uses `claude -p`. The other three use ACP when installed and fall
back to the headless CLI ([`docs/enhanced-sessions.md:1248-1256`][src-2]).

| Agent | Current CLI | Cloudfield Enhanced launch and pins | Current ACP distribution |
| --- | --- | --- | --- |
| Claude Code | [2.1.346](https://github.com/anthropics/claude-code/releases/tag/v2.1.346) on [latest](https://downloads.claude.ai/claude-code-releases/latest), [2.1.332 stable](https://downloads.claude.ai/claude-code-releases/stable) | `claude-agent-acp` **0.86.0**, CLI comparison version **2.1.287**, mode `bypassPermissions` ([`internal/harness/acp.go:52`][src-3], [`internal/harness/harness.go:491-493`][src-4]) | [0.117.1](https://registry.npmjs.org/@agentclientprotocol/claude-agent-acp/0.117.1) depends on Agent SDK 0.3.341, up from [0.3.287 in 0.86.0](https://registry.npmjs.org/@agentclientprotocol/claude-agent-acp/0.86.0). [SDK release notes](https://github.com/anthropics/claude-agent-sdk-typescript/blob/main/CHANGELOG.md) pair them with CLI 2.1.341 and 2.1.287 respectively. |
| Codex | [0.177.3](https://github.com/openai/codex/releases/tag/rust-v0.177.3) on [npm latest](https://registry.npmjs.org/@openai/codex/latest) | `codex-acp` **2.13.0**, CLI comparison version **0.172.0**, mode `agent-full-access` ([`internal/harness/acp.go:53`][src-5], [`internal/harness/harness.go:568-570`][src-6]) | [2.14.0](https://registry.npmjs.org/@agentclientprotocol/codex-acp/2.14.0) depends on `@openai/codex ^0.176.0`, up from [`^0.172.0` in 2.13.0](https://registry.npmjs.org/@agentclientprotocol/codex-acp/2.13.0). Under [npm's caret rules](https://github.com/npm/node-semver), both ranges exclude 0.177.3. |
| GitHub Copilot CLI | [1.0.125](https://github.com/github/copilot-cli/releases/tag/v1.0.125) on [npm latest](https://registry.npmjs.org/@github/copilot/latest) | `copilot --acp --allow-all`, unpinned npm install ([`internal/harness/harness.go:724-727`][src-7], [`749-754`][src-8]) | [CLI 1.0.125 with `--acp`](https://github.com/agentclientprotocol/registry/blob/main/github-copilot-cli/agent.json) |
| Cursor CLI | [2026.12.10-bbb5732](https://cursor.com/install) from the installer text | `agent --force acp`, unpinned installer and `agent update` ([`internal/harness/harness.go:785-789`][src-9], [`797-802`][src-10]) | [Registry 2026.12.10](https://github.com/agentclientprotocol/registry/blob/main/cursor/agent.json) points to that build's `cursor-agent acp`. |

The [ACP registry](https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json)
credits Anthropic and OpenAI respectively alongside Zed Industries and JetBrains
for the two adapters published under `@agentclientprotocol`. Copilot and Cursor
serve ACP in their own binaries. Registry versions identify distributions.
Check the [negotiated wire version](https://agentclientprotocol.com/protocol/v1/initialization.md)
independently of package versions.

Cloudfield pins the two adapter packages ([`internal/harness/acp.go:46-53`][src-11], [`181-183`][src-12]).
A sufficiently new CLI on `PATH` can replace the adapter's copy via
`CLAUDE_CODE_EXECUTABLE` or `CODEX_PATH`,
and explicit settings win ([`internal/harness/acp.go:123-142`][src-13],
[`docs/harnesses.md:316-339`][src-14]). The separate Assistant install pins Codex itself
([`internal/scheduler/assistant_container.go:483-492`][src-15], [`internal/harness/acp.go:53`][src-5]).
Ordinary CLI updates run asynchronously ([`docs/harnesses.md:739-746`][src-16]).
Record the actual executable version alongside the adapter. Test the bundled
and overridden pairs separately, especially Codex outside the declared range.

## The wire contract

- **v1.** Cloudfield sends and requires version 1 ([`go.mod:12`][src-17],
  [Go SDK v0.13.5](https://github.com/coder/acp-go-sdk/blob/v0.13.5/constants_gen.go#L5-L6),
  [`internal/acphost/conn.go:307-329`][src-18]). It tries the advertised restore methods
  in order, [`session/resume` without history, then `session/load` with replay](https://agentclientprotocol.com/protocol/v1/session-setup.md),
  filtering replayed conversation items ([`internal/acphost/session.go:539-563`][src-19],
  [`internal/acphost/conn.go:365-378`][src-20], [`583-589`][src-21], [`637-650`][src-22]). If neither is advertised,
  it opens a new conversation ([`internal/acphost/session.go:544-563`][src-23], [`573-578`][src-24]).
- **Turn boundary.** [v1](https://agentclientprotocol.com/protocol/v1/prompt-turn.md)
  streams `session/update` messages and tool calls, asks via
  `session/request_permission` and ends a successful `session/prompt` RPC with
  `stopReason`, including after cancellation. Cloudfield reads that response
  ([`internal/acphost/conn.go:397-412`][src-25], [`566-589`][src-26], [`624-625`][src-27]).
  [v2 preview](https://agentclientprotocol.com/protocol/v2/migration.md) acknowledges
  insertion first. Completion moves to an idle `state_update`, replay to
  `session/resume` with `replayFrom`, and modes to config options. Treat v2
  as a separate implementation. Counting its prompt reply as completion would
  mark work finished while the agent is still running.

Cloudfield lets users switch Claude and Codex to modes that ask for approval
([`docs/enhanced-sessions.md:27-28`][src-28]). Even Claude's initial mode can still prompt
([`docs/enhanced-sessions.md:560-566`][src-29]). Test an explicit approval path
before inferring permission support from an unattended run.

## Claude Code

[Anthropic's headless guide](https://code.claude.com/docs/en/headless.md)
covers `claude -p --output-format stream-json --verbose` and `--resume <id>`.
For embedded conversations, [Anthropic recommends the Agent SDK](https://code.claude.com/docs/en/agent-sdk/overview.md)
([TypeScript 0.3.346](https://registry.npmjs.org/@anthropic-ai/claude-agent-sdk/0.3.346),
[Python 0.2.193](https://pypi.org/pypi/claude-agent-sdk/0.2.193/json)).
In [TypeScript](https://code.claude.com/docs/en/agent-sdk/typescript.md),
stream input to `query()` for interruptible turns, opt into partial
`stream_event` messages and consume the result per turn.
[`canUseTool`](https://code.claude.com/docs/en/agent-sdk/user-input.md)
receives unresolved approvals and clarification questions. Save the
[session ID and conversation state](https://code.claude.com/docs/en/agent-sdk/sessions.md)
for targeted resume. File contents need separate recovery.

The [0.86.0 SDK adapter](https://github.com/agentclientprotocol/claude-agent-acp/blob/v0.86.0/README.md)
[advertises v1, both restore methods and steering](https://github.com/agentclientprotocol/claude-agent-acp/blob/7b5c61a4ed55c03028ac60e1768bc57d92df24a4/src/acp-agent.ts#L2660-L2739).
[0.117.1](https://github.com/agentclientprotocol/claude-agent-acp/blob/v0.117.1/README.md)
serves both protocols and documents steering only on v1. Keep v1 for that
workflow. A direct SDK integration also needs an authentication decision.
[Anthropic's guidance](https://code.claude.com/docs/en/legal-and-compliance.md)
distinguishes users signing into an unmodified hosted CLI under its conditions
from embedding an agent in a third-party application, for which it directs
developers to API keys or supported providers.

## Codex

[OpenAI recommends app-server for custom clients](https://learn.chatgpt.com/docs/app-server.md).
Its bidirectional JSON-RPC omits the `jsonrpc` field. Use stdio by default.
The guide also describes Unix sockets and labels TCP WebSocket transport
experimental. Use `thread/start` or `thread/resume`, then `turn/start`, `turn/steer`
with `expectedTurnId`, and `turn/interrupt`. Track item deltas, answer command
and file approval requests by RPC ID and wait for `turn/completed` even on
interrupt. For automation, [TypeScript 0.177.3](https://github.com/openai/codex/blob/rust-v0.177.3/sdk/typescript/README.md)
wraps [`codex exec`](https://github.com/openai/codex/blob/rust-v0.177.3/sdk/typescript/src/exec.ts#L95)
with `runStreamed()` and `resumeThread()`. [Python 0.177.3](https://pypi.org/pypi/openai-codex/0.177.3/json)
[drives app-server](https://learn.chatgpt.com/docs/codex-sdk.md).

Cloudfield Standard already attaches the terminal over a Unix socket and
requires 0.131.0 or newer ([`internal/codexapp/launch.go:34-36`][src-30], [`99-115`][src-31],
[`docs/harnesses.md:515-526`][src-32]). Enhanced launches the adapter
([`internal/harness/harness.go:568-570`][src-6]).
[Adapter 2.13.0](https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/README.md)
starts app-server, maps tools and approvals, and offers child sessions by
opt-in on v1. It [advertises both v1 restore paths](https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/src/CodexAcpServer.ts#L940-L971).
Both [2.13.0](https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/src/AcpAgentRouter.ts#L309-L318)
and [2.14.0](https://github.com/agentclientprotocol/codex-acp/blob/4cbb1beb6f8daf675c4b79fb79123994db70b593/src/AcpAgentRouter.ts#L306)
route v1 and v2. Cloudfield omits the child opt-in
([`docs/harnesses.md:1406-1408`][src-33]). Evaluate that option before replacing ACP
solely to show nested work.

## GitHub Copilot CLI

[GitHub's ACP guide](https://docs.github.com/en/copilot/reference/copilot-cli-reference/acp-server)
labels `copilot --acp` public preview, recommends child-process stdio for editors and
offers TCP for a persistent server. Its example handles `agent_message_chunk`
and permission requests. GitHub documents [loading existing sessions since
0.0.410](https://github.com/github/copilot-cli/releases/tag/v0.0.410) and
[mid-turn follow-ups in 1.0.125](https://github.com/github/copilot-cli/releases/tag/v1.0.125).
Neither establishes a numeric ACP version, no-replay resume or the exact
[`_session/steering` extension](https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/docs/steering.md)
that Cloudfield looks for ([`internal/acphost/conn.go:38`][src-34], [`329`][src-35], [`455-465`][src-36]).
Check capabilities at initialization and test steering during a turn.
For one-shot jobs the
[CLI reference](https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-command-reference)
offers `-p` with `--output-format=json` (JSONL). Cloudfield's Enhanced launch
fixes `--allow-all` for the session ([`docs/harnesses.md:641-644`][src-37]).

[Microsoft Copilot SDK 2.0.12](https://github.com/microsoft/copilot-sdk/blob/v2.0.12/README.md),
the new name for GitHub Copilot SDK, uses a separate native runtime over
protocol-4 JSON-RPC, in process by default, with child-process and
`copilot-runtime --server` options. In
[`@microsoft/copilot-sdk`](https://registry.npmjs.org/@microsoft/copilot-sdk/2.0.12),
the [TypeScript API](https://github.com/microsoft/copilot-sdk/blob/v2.0.12/nodejs/README.md)
offers `resumeSession`, `permissions.onRequest`, `assistant.message_delta` and
`session.idle`. If no client handles a required approval, the runtime denies
the request. Budget for a runtime change if choosing the SDK.

## Cursor CLI

[Cursor's ACP announcement](https://cursor.com/changelog/03-04-26) and the
[registry entry](https://github.com/agentclientprotocol/registry/blob/main/cursor/agent.json)
support the editor integration. The [linked ACP guide](https://cursor.com/docs/cli/acp)
now redirects to [Grok's `grok agent stdio` example](https://docs.grok.com/build/cli/headless-scripting.md).
Its v1 example cannot establish the wire version, events, permission callbacks
or restart support of `agent acp` build 2026.12.10-bbb5732. Cloudfield documents
that team policy can still prompt with `--force` ([`docs/harnesses.md:678-680`][src-38]).
Keep those capabilities conditional until observed.

For a new integration, [`@cursor/sdk` 1.6.0](https://registry.npmjs.org/@cursor/sdk/1.6.0)
has a [Grok Build TypeScript guide](https://docs.grok.com/build/agents-window/sdk/typescript.md)
covering local and cloud agents, `Agent.resume(id)` and `run.stream()`.
Local runs default to automatic tool execution and SQLite persistence.
Use hooks such as `preToolUse` to gate actions. I found no documented
interchange between SDK agent IDs and CLI ACP sessions.

## Verification limits

I checked public links, release metadata, adapter sources and baseline citations.
No installer or agent ran. I did not verify installed versions, authentication,
managed policy, negotiated capabilities, event ordering, cross-version
compatibility, cancellation races or recovery after a process restart.
Before changing defaults, capture the handshake and test one approval, one
mid-turn message, interruption and cold resume against each exact pairing.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L12-L16
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1248-L1256
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L52
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L491-L493
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L53
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L568-L570
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L724-L727
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L749-L754
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L785-L789
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L797-L802
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L46-L53
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L181-L183
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L123-L142
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L316-L339
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/assistant_container.go#L483-L492
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L739-L746
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/go.mod#L12
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L307-L329
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L539-L563
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L365-L378
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L583-L589
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L637-L650
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L544-L563
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L573-L578
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L397-L412
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L566-L589
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L624-L625
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L27-L28
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L560-L566
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L34-L36
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L99-L115
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L515-L526
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1406-L1408
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L38
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L329
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L455-L465
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L641-L644
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L678-L680
