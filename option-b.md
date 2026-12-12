# Option B · Make each agent capability independently testable

[← Report and ranked recommendations](README.md)

**Keep the user's CLI in its sandbox. Aim to add an agent with one launch profile, a test case per supported mode and guide entries.** Add agent-specific code only for behavior the shared drivers cannot deliver. Judge parity against each agent's existing behavior. Measure progress by scheduler edits per new agent, manual fixes per version bump and regressions per supported mode.

Cloudfield baseline `768abba05e45192a0c3068239ab4c1ba1422ecd2`. A session runs one agent on a task in a container or VM ([`docs/harness-integration.md:3-7`][src-1]). Sign-in, permission defaults and UI are out of scope.

## Separate the user's choice from how commands travel

Extend the Go profile that defines launch commands. Reuse the scheduler's `AgentDriver` for process lifetime and message delivery ([`internal/harness/harness.go:277-295`][src-2], [`internal/scheduler/driver.go:12-26`][src-3], [`internal/scheduler/driver.go:55-71`][src-4]). Keep conversation and tools with the agent. Give Cloudfield responsibility for control, delivery receipts, recovery and publication. Avoid a plugin loader or second agent loop.

- **Standard** keeps the native terminal, attach and shell after exit. **Enhanced** keeps structured chat over Agent Client Protocol (ACP) alongside a shell. Honor explicit mode. When the CLI mode is omitted, keep Enhanced when installed, otherwise Standard ([`docs/harnesses.md:832-843`][src-5], [`docs/enhanced-sessions.md:3-7`][src-6]).
- **Background** takes one task without interactive input or mail wake, commits and publishes, then exits. Preserve both transports below. Recover using the recorded ACP choice even if installation changed ([`docs/enhanced-sessions.md:1248-1263`][src-7], [`internal/scheduler/recovery.go:1605-1613`][src-8]).

### Cloudfield routes to preserve

“Conditional” means ACP when installed, headless CLI otherwise ([`docs/enhanced-sessions.md:1250-1253`][src-9]). Hooks below are for coordinated Standard sessions. A typed wake submits an inbox reminder through the terminal ([`docs/harnesses.md:1206-1213`][src-10], [`docs/harnesses.md:1232-1241`][src-11]).

| Agent | Standard | Enhanced | Background | Evidence |
|---|---|---|---|---|
| Claude Code | Hooks, wake, status | Adapter, task tracking, sleep | CLI | [`docs/harnesses.md:35`][src-12] |
| Codex | App-server, wake, steer, status | Adapter, spawn calls without nested work | Conditional | [`docs/harnesses.md:515-523`][src-13], [`docs/enhanced-sessions.md:1284-1286`][src-14], [`docs/harnesses.md:36`][src-15] |
| pi | Hooks, wake, status | Adapter | CLI | [`docs/harnesses.md:42`][src-16] |
| oh-my-pi | Hooks, wake, status | Native ACP | Conditional | [`docs/harnesses.md:40`][src-17] |
| OpenCode | Hooks, wake after first turn, status | Native ACP, child tracking for OpenCode 2 | Conditional | [`docs/harnesses.md:41`][src-18], [`docs/harnesses.md:1220-1223`][src-19], [`docs/enhanced-sessions.md:850-861`][src-20] |
| Copilot | Managed hooks, typed wake, no status | Native ACP | Conditional | [`docs/harnesses.md:37`][src-21], [`docs/harnesses.md:701-705`][src-22] |
| Cursor and Gemini | Manual hooks, typed wake, no status | Native ACP | Conditional | [`docs/harnesses.md:38-39`][src-23] |
| Antigravity | No hooks, wake or status | Unavailable | CLI | [`docs/harnesses.md:34`][src-24] |
| Custom | Owner's command, explicit inbox | Optional `--acp` | Owner's command | [`docs/harnesses.md:1145-1178`][src-25], [`docs/harness-integration.md:10-14`][src-26] |

Preserve switching and side questions for Claude Code and oh-my-pi only. Require two-way conversation continuity before expanding switching. Keep VM sleep independent of container sleep ([`docs/harnesses.md:32-42`][src-27], [`docs/harnesses.md:65-75`][src-28], [`internal/harness/switch_live_test.go:76-83`][src-29]).

## Protocol choice

Prefer native [ACP v1](https://agentclientprotocol.com/protocol/v1/initialization), then a tested adapter. Enable a feature only when the profile allows it and the running agent supports it. An [ACP v1 load declaration](https://agentclientprotocol.com/protocol/v1/session-setup) permits history replay. Prove restoration with prior tool output after a kill ([`docs/testing.md:804-810`][src-30]). [ACP v1 child exposure](https://agentclientprotocol.com/protocol/v1/subagents) is optional even when requested. Track observed children separately from parent completion. Cloudfield already distinguishes child updates from full task tracking ([`internal/scheduler/acp_driver.go:1388-1391`][src-31], [`internal/acphost/session.go:436-459`][src-32]).

Defer [ACP v2 Preview](https://agentclientprotocol.com/protocol/v2/migration). Prompt replies acknowledge acceptance. State notifications signal completion. Treating acceptance as a completed turn could end Background early ([`internal/acphost/turn.go:642-655`][src-33], [`internal/scheduler/acp_background_test.go:78-102`][src-34]). Require a separate decoder and replay tests before opting in.

Retain the [Codex app-server 0.131.0](https://github.com/openai/codex/blob/rust-v0.131.0/codex-rs/app-server/README.md) support for steering and interrupting regular turns in Standard ([`docs/harnesses.md:515-526`][src-35]). Prefer this narrow exception over maintaining a vendor SDK per agent. Terminal-only automation loses structured questions. A replacement model loop would have to reproduce native configuration, tools and history. Consider [MCP 2025-11-25](https://modelcontextprotocol.io/specification/2025-11-25) for tools and [A2A 1.0.0](https://a2a-protocol.org/v1.0.0/specification/) for peer delegation if needed. Neither role establishes local terminal continuity.

## What earns support

Start with explicit inbox reads. Enable wake only when the selected mechanism is active. Keep disabled extensions disabled, and distinguish notification from acknowledgment ([`internal/harness/native.go:45-56`][src-36], [`docs/harnesses.md:1225-1230`][src-37], [`docs/harness-integration.md:59-64`][src-38]). Preserve administrator overrides and member-only custom commands ([`internal/scheduler/scheduler.go:1411-1463`][src-39]).

Derive test cases from declared capabilities. Verify instructions, model and effort where supported. For interactive drivers, interrupt during a question and restart with mail queued. Check conversation identity and delivery count. For Background, assert one publication and no wake. Preserve Enhanced refusal notices and fail unattended ACP tasks before prompting on rejected settings ([`docs/enhanced-sessions.md:89-114`][src-40], [`internal/scheduler/acp_background_test.go:452-479`][src-41]). Test reattaching to a surviving process separately from process loss ([`docs/enhanced-sessions.md:928-940`][src-42], [`docs/enhanced-sessions.md:958-970`][src-43]).

For each weekly pin review ([`docs/testing.md:905-930`][src-44]), compare candidate and previous versions against the same mock model where supported ([`docs/testing.md:709-722`][src-45]). Record CLI, adapter, protocol and runtime together. The test image pins Codex 0.173.0, the adapter profile pairs 2.13.0 with 0.172.0, and launch can select a newer CLI ([`images/agents/Dockerfile:9-12`][src-46], [`internal/harness/acp.go:51-54`][src-47], [`docs/harnesses.md:316-338`][src-48]). Exercise both selection paths. Label untested combinations unknown.

## Independently shippable tickets

1. **Allow Enhanced without Standard wake · small.** A test rejects this combination because the error message assumes both are absent ([`internal/harness/capabilities_test.go:59-61`][src-49], [`internal/harness/capabilities.go:70-79`][src-50]). Replace that assumption with a mode-specific refusal. A new ACP agent can ship without terminal automation. Risk is stranded mail. Test a synthetic profile with and without ACP installed. Subsessions should select Enhanced or Background and reject explicit Standard ([`internal/children/accounts.go:141-149`][src-51], [`internal/children/accounts.go:282-289`][src-52]). Revert the rule and wording together.

2. **Separate Background eligibility · small.** Replace the setup suggestion check with an independent profile field so setup changes cannot reroute jobs ([`internal/harness/capabilities.go:31-35`][src-53], [`internal/scheduler/scheduler.go:1380-1389`][src-54]). Preserve override semantics ([`internal/scheduler/scheduler.go:1427-1454`][src-55]). Test every row with installation toggled, including overrides and restart. Routing Codex through the CLI loses usage fallback ([`docs/harnesses.md:807-812`][src-56]). Roll back the selector for new launches only.

3. **Expose incomplete compatibility checks · small.** Replace log-only exceptions with per-mode results for pin reviews. The real-agent suite retries a Standard OpenCode 2 first-model refusal and can stop checking Enhanced OpenCode 1 after compaction stalls ([`internal/server/realagents_integration_test.go:289-294`][src-57], [`docs/testing.md:776-797`][src-58]). Report retried, skipped and failed separately. Test both exceptions and an unrelated failure. Avoid noisy blocks by flagging only new gaps for review. Revert reporting independently.

4. **Include pi in adapter installation tests · small.** Have the two-agent install test enumerate all pinned adapters ([`internal/harness/acp_integration_test.go:20-36`][src-59], [`internal/harness/acp.go:51-54`][src-47]). Catch broken packages before adoption. Verify executable and v1 handshake without prompting. Registry outages could obscure coverage. Mark those results unknown. Keep turn tests separate. Roll back to the explicit list.

5. **Let owners hold updates per agent · medium.** Supplement the server-wide switch with a per-installation hold checked before scheduling. The updater already keys by home and agent, and a failed update can leave the CLI changed ([`internal/scheduler/harness_update.go:49-85`][src-60], [`internal/scheduler/harness_update.go:195-200`][src-61], [`docs/harnesses.md:762-770`][src-62]). Limit breakage while other agents advance. Risk is stale installations. Test isolation and restart. Let in-flight updates finish. Release holds to restore automatic updates. A hold cannot undo an installed update.

**Owner decisions.** I recommend retaining automatic updates where enabled, requiring review of new compatibility gaps, and declining new typed wakes. Decide separately whether Background may repeat work when restore support disappears. Cloudfield tests resending the task into a fresh conversation ([`internal/scheduler/acp_background_test.go:516-558`][src-63]). I favor failing with the cause after possible execution.

**Limits.** Checked baseline source, tests and linked specifications on 2026-12-12. Routes describe Cloudfield integration only. I did not run agents, builds or tests, verify vendor implementations or logins, or measure incident rates or costs. Estimates are relative.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harness-integration.md#L3-L7
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L277-L295
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L12-L26
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L55-L71
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L832-L843
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L3-L7
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1248-L1263
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/recovery.go#L1605-L1613
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1250-L1253
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1206-L1213
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1232-L1241
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L35
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L515-L523
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1284-L1286
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L36
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L42
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L40
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L41
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1220-L1223
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L850-L861
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L37
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L701-L705
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L38-L39
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L34
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1145-L1178
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harness-integration.md#L10-L14
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L32-L42
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L65-L75
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/switch_live_test.go#L76-L83
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L804-L810
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1388-L1391
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L436-L459
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L642-L655
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L78-L102
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L515-L526
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native.go#L45-L56
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1225-L1230
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harness-integration.md#L59-L64
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1411-L1463
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L89-L114
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L452-L479
[src-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L928-L940
[src-43]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L958-L970
[src-44]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L905-L930
[src-45]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L709-L722
[src-46]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/agents/Dockerfile#L9-L12
[src-47]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L51-L54
[src-48]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L316-L338
[src-49]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities_test.go#L59-L61
[src-50]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L70-L79
[src-51]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/accounts.go#L141-L149
[src-52]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/accounts.go#L282-L289
[src-53]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L31-L35
[src-54]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1389
[src-55]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1427-L1454
[src-56]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L807-L812
[src-57]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L289-L294
[src-58]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L776-L797
[src-59]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_integration_test.go#L20-L36
[src-60]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/harness_update.go#L49-L85
[src-61]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/harness_update.go#L195-L200
[src-62]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L762-L770
[src-63]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L516-L558
