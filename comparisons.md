# Appendix — How four hosts run third-party coding agents

[← Report and ranked recommendations](README.md)

**What survives a restart?** A readable transcript can belong to a dead process.
A reopened conversation can lack a current turn. For each agent and launch
mode, test history replay, conversation restore and takeover of live work
separately. Use a pending permission request to tell them apart.

Cloudfield baseline `768abba05e45192a0c3068239ab4c1ba1422ecd2`

A Cloudfield session is one agent working on a task in a sandbox
([`docs/harness-integration.md:3-6`][src-1]).
Standard exposes its terminal, Enhanced uses the Agent Client Protocol (ACP)
and Background runs once ([`docs/harnesses.md:12-16`][src-2]). A custom agent can supply
separate commands for all three ([`docs/harnesses.md:1158-1169`][src-3]). The shipped
profiles distinguish turn reporting, wake, steering, mode switching and sleep
([`internal/harness/capabilities.go:9-56`][src-4]).

Each section examines one integration at the linked source revision.
Test references describe assertions only.

## Coder AgentAPI · terminal · `7c468d5b25ec`

- **Transport and state.** The [default path][a-start] runs the command in a
  [pseudoterminal][a-pty]. It builds the latest agent message from a
  [screen diff][a-diff]. A [stable status][a-stable] requires matching snapshots,
  initial readiness and no queued or active send.
- **Recovery and permissions.** The [optional state file][a-flags] stores
  [messages, initial prompt and a sent flag][a-save]. On [reload][a-load], a
  different prompt clears that flag. The [snapshot loop][a-queue] marks it sent
  when queued. A successful [raw input request][a-input] confirms a write.
  It cannot establish which permission request a person answered.
- **Extensions and drift.** [Input-box detection][a-ready] uses a generic check
  for custom agents and a dedicated one for Codex. [Readiness tests][a-test]
  require positive and negative examples per listed agent, keyed by agent name
  without an explicit version check.

**Transfer.** Add paired screen fixtures per CLI version when testing terminal
readiness. Keep successful writes separate from acknowledgement. Cloudfield
can type an inbox notice into a Standard terminal, but mail stays unread
until the inbox acknowledges it ([`docs/harnesses.md:1232-1241`][src-5],
[`docs/harnesses.md:1339-1340`][src-6]). A stable screen cannot establish that a turn ended.

## Zed · external ACP agent · `3eac46f51dbe`

- **Transport and drift.** Zed [resolves a registered external command][z-command].
  With the beta flag, [ACP v2 over stdio falls back to v1][z-select] only on
  unsupported version or invalid initialization response. Tests cover
  [mislabeled responses][z-cases] and [distinct processes on retry][z-process].
  A separate [handshake test][z-smoke] specifies `claude-agent-acp@0.94.0`.
- **State and recovery in v2.** [Load and resume][z-modes] both use a
  [resume request][z-open]. Load requests history from the start. In the
  [missing-state test][z-test], a thread with replayed messages remains
  unconfirmed. A late idle update changes it to idle.
- **Permissions and extensions in v2.** Zed [routes by session and cancels by
  request ID][z-perm]. It passes Model Context Protocol (MCP) servers according
  to [separate stdio and HTTP capabilities][z-mcp].

**Transfer.** Test missing, late and repeated state independently of replay.
Confine any protocol retry to initial negotiation. Cloudfield checks the
protocol version and records resume and load separately
([`internal/acphost/conn.go:319-337`][src-7]). It tries resume before load when both are
advertised ([`internal/acphost/session.go:539-559`][src-8]). A new agent process cannot
take over a live turn by replaying history. In Enhanced mode a keeper process
holds the agent’s input and output open across a Cloudfield server restart
([`docs/enhanced-sessions.md:912-916`][src-9], [`docs/enhanced-sessions.md:928-936`][src-10]).

## Vibe Kanban · Codex app-server · `09576b3e6589`

- **Transport and state.** The [default command][v-cmd] pins Codex 0.132.0
  and starts `app-server`. A [JSON-RPC peer][v-rpc] uses the child’s input
  and output pipes. For ordinary chat, [supplying a prior session ID][v-fork]
  forks the thread and starts the turn on the returned ID. The
  [log reader][v-state] records that ID.
- **Permissions and extensions.** When automatic approval is off, the
  [command handler][v-perm] [waits by approval ID][v-wait] and
  [declines on timeout][v-decision]. The [MCP status handler][v-mcp]
  pages through servers and lists their tools.
- **Recovery and drift.** A [pin test][v-pin] compares the npm version with
  [two Rust protocol dependencies][v-crates]. Separately, the
  [log reader][v-old] fills a missing session ID from the thread ID and uses
  zero for missing completion times in older logs. The [regression test][v-test]
  covers both substitutions and an unchanged current record.

**Transfer.** Test historical logs across upgrades even when dependency pins
match. Reserve forks for intentional branches. Cloudfield’s Standard Codex
terminal shares a thread with the server ([`docs/harnesses.md:515-522`][src-11]).
When a message sent to a running turn times out, the client returns an
error without starting another turn ([`internal/codexapp/client.go:192-224`][src-12]).
A fork cannot tell whether the original turn received the message.

## T3 Code · Claude Agent SDK · `16e3e96445d6`

- **Transport and extensions.** The server declares [SDK range
  `^0.3.321`][t-package]. Its [query runner][t-query] supplies a CLI spawn
  callback and gives initialization and MCP registration separate deadlines.
- **State and recovery.** The [adapter][t-id] supplies the native thread ID as
  either `sessionId` or `resume`. Without a matching live query, [resume
  checks][t-resume] reject an empty transcript or a missing imported conversation.
- **Permissions.** [Accept for session][t-perm] targets SDK permission updates
  to the session. Cancellation returns a denial with an interrupt.
- **Drift.** On resume the adapter [clears accumulated model usage][t-ledger]
  for an unknown CLI version or one below [its 2.1.280 cutoff][t-cutoff].
  [Tests simulate 2.1.111 and 2.1.332][t-test] and check per-turn usage.
  Treat the cutoff as T3 Code’s assumption.

**Transfer.** Test resumed counters with both cumulative and per-process
inputs. Keep permission scope explicit. Cloudfield’s Enhanced **Always allow**
answers eligible new requests with the agent’s one-time option
([`docs/enhanced-sessions.md:649-657`][src-13]). Translating that choice into an SDK
session rule would move future decisions to the agent.

## What to verify on an upgrade

Cloudfield checks adapter pins against the registry snapshot
([`internal/harness/acp_test.go:19-55`][src-14]), but Enhanced Claude Code and Codex can
run a different CLI from the one bundled with the adapter
([`docs/harnesses.md:316-323`][src-15], [`internal/harness/acp.go:114-142`][src-16]).
Record the actual CLI, adapter and negotiated protocol for each test.
Use the mock model ([`docs/testing.md:709-718`][src-17]) to repeat these scenarios with
the bundled CLI and a newer CLI on `PATH`.

1. **Agent survives.** Restart the server process with two requests
   open. Require one answer per original request and no duplicate prompt,
   even if replay order changes. Cloudfield tests prompt adoption and
   reordered questions ([`internal/acphost/adopt_test.go:36-63`][src-18],
   [`internal/acphost/adopt_test.go:122-177`][src-19]).
2. **Agent exits.** Check the native conversation ID, history and usage
   separately. Verify that an old answer cannot satisfy a new request.
   Include a refused restore. When an Enhanced session parks after a
   refusal, Cloudfield shows the error and offers **Retry** for the same
   conversation
   ([`docs/enhanced-sessions.md:1033-1057`][src-20]).

**Limits.** Static review of versioned sources only. No builds, test runs,
live agents, restart experiments or measurements. Installed dependencies,
vendor internals and other backends were outside scope. The examples do
not establish live turn survival across a host crash or compatibility with
other versions.

[a-start]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/cmd/server/server.go#L160-L197
[a-pty]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/termexec/termexec.go#L37-L54
[a-diff]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/screentracker/pty_conversation.go#L322-L366
[a-stable]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/screentracker/pty_conversation.go#L537-L590
[a-flags]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/cmd/server/server.go#L111-L142
[a-save]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/screentracker/pty_conversation.go#L667-L674
[a-load]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/screentracker/pty_conversation.go#L731-L766
[a-queue]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/screentracker/pty_conversation.go#L212-L257
[a-input]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/httpapi/server.go#L473-L492
[a-ready]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/msgfmt/agent_readiness.go#L3-L50
[a-test]: https://github.com/coder/agentapi/blob/7c468d5b25ec9d3d76c41313cf4e08904ff5968d/lib/msgfmt/agent_readiness_test.go#L10-L55
[z-command]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/custom.rs#L260-L284
[z-select]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp.rs#L137-L180
[z-cases]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp.rs#L1344-L1367
[z-process]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp.rs#L1565-L1579
[z-smoke]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp.rs#L1631-L1656
[z-modes]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp/v2.rs#L1537-L1565
[z-open]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp/v2.rs#L1087-L1107
[z-test]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp/v2.rs#L6903-L6990
[z-perm]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp.rs#L1102-L1155
[z-mcp]: https://github.com/zed-industries/zed/blob/3eac46f51dbe8de1931d2d6a617278879551c5fd/crates/agent_servers/src/acp/v2.rs#L655-L693
[v-cmd]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex.rs#L447-L459
[v-rpc]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex.rs#L651-L716
[v-fork]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex.rs#L593-L632
[v-state]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex/normalize_logs.rs#L2479-L2499
[v-perm]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex/client.rs#L344-L373
[v-wait]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex/client.rs#L457-L499
[v-decision]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex/client.rs#L679-L704
[v-mcp]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex/slash_commands.rs#L599-L629
[v-pin]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex.rs#L769-L785
[v-crates]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/Cargo.toml#L40-L41
[v-old]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex/normalize_logs.rs#L1489-L1563
[v-test]: https://github.com/BloopAI/vibe-kanban/blob/09576b3e6589abe3ee11d090fc1abd506bc39272/crates/executors/src/executors/codex/normalize_logs.rs#L2972-L2997
[t-package]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/package.json#L36-L39
[t-query]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts#L2107-L2159
[t-id]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts#L2888-L2891
[t-resume]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts#L17156-L17200
[t-perm]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts#L5400-L5452
[t-ledger]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts#L15595-L15614
[t-cutoff]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.ts#L5778-L5787
[t-test]: https://github.com/pingdotgg/t3code/blob/16e3e96445d6d49ad3d95f57a4142d39f9851a07/apps/server/src/orchestration-v2/Adapters/ClaudeAdapterV2.test.ts#L9303-L9358

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harness-integration.md#L3-L6
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L12-L16
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1158-L1169
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L9-L56
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1232-L1241
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1339-L1340
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L319-L337
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L539-L559
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L912-L916
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L928-L936
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L515-L522
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L192-L224
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L649-L657
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_test.go#L19-L55
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L316-L323
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L114-L142
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L709-L718
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/adopt_test.go#L36-L63
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/adopt_test.go#L122-L177
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1033-L1057
