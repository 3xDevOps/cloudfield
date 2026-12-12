# Option A · Keep native sessions and make delivery verifiable

[← Report and ranked recommendations](README.md)

**Decision.** Preserve the user's interface and run one driver per session. Drivers report what reached the agent. Cloudfield decides when to retry. A duplicate inbox hint may cost a turn. Replaying a task may repeat an irreversible action.

Repository references use `768abba05e45192a0c3068239ab4c1ba1422ecd2`. Unversioned upstream pages and moving branches below were checked 2026-12-12. They identify candidates for testing.

## Keep these routes

The table describes Cloudfield wiring, including hook installation ([`docs/harnesses.md:699-706`][src-1]). Standard runs the agent's terminal. Enhanced drives chat over Agent Client Protocol (ACP). Background takes one task, publishes results and ends without mail wake or reopening. Background cells marked ACP fall back to headless when unavailable ([`docs/harnesses.md:830-849`][src-2], [`docs/enhanced-sessions.md:1248-1263`][src-3]).

| Agent | Standard mail wake and cold conversation recovery | Enhanced | Background | Baseline |
|---|---|---|---|---|
| Claude Code | Managed hooks, resume by ID | Adapter | Headless | [`docs/harnesses.md:35`][src-4], [`docs/terminal.md:372`][src-5] |
| Codex | App-server, mid-turn steer, resume by ID | Adapter | ACP | [`docs/harnesses.md:36`][src-6], [`docs/harnesses.md:515-524`][src-7], [`docs/terminal.md:373`][src-8] |
| [oh-my-pi](https://omp.sh/docs/acp) | Managed hooks, resume by ID | Native ACP | ACP | [`docs/harnesses.md:40`][src-9], [`docs/terminal.md:374`][src-10] |
| [OpenCode](https://opencode.ai/docs/cli/acp/) | Hooks, wake after first turn, shell without recorded ID | Native ACP | ACP | [`docs/harnesses.md:41`][src-11], [`docs/harnesses.md:1220-1223`][src-12], [`docs/terminal.md:375`][src-13] |
| pi | Managed hooks, shell with recorded ID | Adapter | Headless | [`docs/harnesses.md:42`][src-14], [`docs/terminal.md:376`][src-15] |
| [Copilot](https://docs.github.com/en/copilot/reference/copilot-cli-reference/acp-server) | Managed boundary hooks, typed wake, shell | Native ACP | ACP | [`docs/harnesses.md:37`][src-16], [`docs/terminal.md:377`][src-17] |
| [Gemini](https://raw.githubusercontent.com/google-gemini/gemini-cli/main/packages/cli/src/config/config.ts), Cursor | Optional manual hooks, typed wake, shell | Native ACP | ACP | [`docs/harnesses.md:38-39`][src-18], [`docs/terminal.md:378-380`][src-19] |
| Antigravity | Manual inbox, shell | None | Headless | [`docs/harnesses.md:34`][src-20], [`docs/harnesses.md:1206-1213`][src-21], [`docs/terminal.md:379`][src-22] |
| Custom | Explicit inbox unless integrated, shell | Optional `--acp` | Defined command | [`docs/harnesses.md:1145-1178`][src-23], [`docs/terminal.md:381`][src-24] |

Preserve command overrides and launch preferences. Keep live switching limited to Claude Code and oh-my-pi ([`docs/adapters.md:82-84`][src-25], [`docs/harnesses.md:76-81`][src-26], [`docs/enhanced-sessions.md:1211-1246`][src-27]). Require surviving state and a valid ID for Standard cold resume ([`internal/scheduler/terminal_agent.go:28-52`][src-28]). Preserve VM process sleep for interactive sessions and container sleep only for Enhanced Claude Code ([`docs/failure-handling.md:2052-2063`][src-29], [`docs/failure-handling.md:2191-2225`][src-30]).

## Who owns what

Extend the results of `AgentDriver.Deliver` and `SessionWaker.Wake` ([`internal/scheduler/driver.go:12-26`][src-31], [`internal/coord/acp_wake.go:32-42`][src-32]). Bind attempts to session, conversation, process generation and message IDs. Reject stale callbacks. Separate two obligations.

- **Human prompt.** Keep control, attribution, ordered queue, steering and interrupt ([`docs/terminal.md:181-198`][src-33], [`docs/enhanced-sessions.md:464-479`][src-34], [`internal/collab/collab.go:67-71`][src-35]). Distinguish queued, proven unsent, written, accepted and uncertain internally. A terminal write or elapsed ACP grace period leaves model receipt unproven ([`docs/terminal.md:188-190`][src-36], [`internal/acphost/turn.go:345-363`][src-37]). On reconnect, reconcile keeper tags first. Resend only queued work proven unsent. Leave ambiguous writes at **Delivery uncertain** ([`internal/collab/collab.go:138-144`][src-38], [`docs/enhanced-sessions.md:965-970`][src-39]).
- **Agent mail.** Keep idempotent sends, frozen batches and token acknowledgement. Only the recipient acknowledges ([`docs/coordination.md:314-349`][src-40]). Prefer an active inbox reader. Coalesce unread IDs into one idle prompt in Enhanced ([`docs/coordination.md:1320-1323`][src-41], [`docs/enhanced-sessions.md:865-879`][src-42]). Recheck protection, pause, takeover and turn eligibility after waking the sandbox. Preserve Stop, dismissal, new-mail and refusal rules ([`docs/harness-integration.md:141-157`][src-43], [`docs/harnesses.md:1243-1269`][src-44], [`docs/harnesses.md:1296-1316`][src-45], [`docs/enhanced-sessions.md:875-879`][src-46]). Retry blocked admission with backoff. Escalate an ignored hint once.

First reattach the keeper, the sandbox process that owns the ACP connection ([`docs/enhanced-sessions.md:912-940`][src-47]). A slow VM could previously trigger agent replacement. Preserve the fix that saves it again and backs off ([`internal/scheduler/wake_slow_guest_test.go:42-86`][src-48]). On confirmed loss, try advertised resume, then load by ID if needed. Discard replayed history. Keep held prompts behind **Retry** or explicit **Start a new conversation** on refusal ([`internal/acphost/session.go:539-564`][src-49], [`internal/acphost/conn.go:365-378`][src-50], [`docs/enhanced-sessions.md:1033-1068`][src-51], [`docs/enhanced-sessions.md:1094-1102`][src-52]).

## Protocol choice

[ACP v1](https://agentclientprotocol.com/protocol/v1/prompt-turn) answers at turn end. [Resume and load](https://agentclientprotocol.com/protocol/v1/session-setup) are optional. Keep v1 and negotiate per connection ([`internal/acphost/conn.go:318-337`][src-53]). Prototype [v2 preview](https://agentclientprotocol.com/protocol/v2/prompt-lifecycle) separately when an agent supports it. Its insertion receipt identifies a message and state updates signal completion. Neither proves inbox acknowledgement.

Universal ACP would displace native terminals. Terminal-only delivery loses structured acceptance. Keep typed wake confined to Copilot, Gemini and Cursor with existing controls ([`docs/harnesses.md:1232-1269`][src-54]). A native driver per vendor multiplies recovery paths. [Pi RPC](https://docs.pi.dev/latest/rpc) distinguishes handling from settlement but requires a subprocess integration. [MCP tools, 2025-11-25](https://modelcontextprotocol.io/specification/2025-11-25/server/tools) suit inbox reads. An idle agent still needs a turn. [Claude Code channels](https://code.claude.com/docs/en/channels) can push into live sessions but remain a research preview.

## Independent tickets, in priority order

Small changes affect one path. Medium changes cross a storage or process boundary.

1. **Prevent Background replay · small.** After interruption with neither ACP restore method available, fail with the cause instead of repeating the task. The restart test expects two task copies ([`internal/scheduler/acp_background_test.go:516-554`][src-55], [`internal/scheduler/acp_turn.go:149-166`][src-56]). Trade unattended completion for fewer repeated effects. Test one side effect across restart, one finalization and successful same-ID continuation. Revert the restart check for future runs.
2. **Protect Enhanced history · medium.** Persist prior restore support beside the conversation ID. If both methods disappear for a populated conversation, park before automatic replacement ([`internal/acphost/restore_test.go:61-80`][src-57]). Preserve fallback for legacy records and empty sessions. Expect more manual retries. Test all three cases and held-message order. Revert the check and ignore the optional field.
3. **Catch mail skipped by a turn · small.** Check eligible parked sessions for mail no inbox read returned, even across turns. Today a later turn can mask it ([`docs/failure-handling.md:309-314`][src-58], [`internal/store/coord_observer.go:63-85`][src-59]). Reuse the ten-minute alert, stating that mail remains unread ([`docs/failure-handling.md:170`][src-60]). This may increase alerts. Test unrelated turns, read without ack, restart, holds and dismissal. Restore the time filter to roll back.
4. **Deduplicate Enhanced wakes across restart · medium.** Supplement in-memory suppression ([`internal/coord/coord.go:343-344`][src-61], [`internal/coord/acp_wake.go:280-289`][src-62]) with a distinct keeper tag hashing unread IDs, as with human prompt tags ([`internal/scheduler/acp_driver.go:349`][src-63], [`internal/scheduler/acp_session.go:639`][src-64]). Suppress a repeated hint on exact match after reattachment. A tag never acknowledges mail. Tags are bounded and prove queueing alone ([`internal/acpkeeper/keeper.go:32-34`][src-65], [`internal/acpkeeper/keeper.go:653-660`][src-66]). Failed input could suppress a hint. Test restart around write, replacement, refusal and new arrivals. Ignore wake tags to roll back.
5. **Constrain Codex fallback · small.** Cloudfield ignores lookup errors and falls through to start on steer errors before timeout ([`internal/codexapp/client.go:192-224`][src-67]). [Codex 0.131.0](https://raw.githubusercontent.com/openai/codex/rust-v0.131.0/codex-rs/app-server/README.md) documents multiple rejection causes and experimental turn listing. [0.173.0](https://raw.githubusercontent.com/openai/codex/rust-v0.173.0/codex-rs/app-server-protocol/schema/json/v2/TurnSteerParams.json) requires the expected turn ID. Return unsent on failed lookup. Require definite rejection and refreshed idle state before fallback to avoid duplicates. Users may need to resend. Test empty thread, busy rejection, failed lookup and late reply ([`internal/codexapp/late_steer_test.go:10-40`][src-68]). Revert client policy independently.
6. **Gate managed Codex upgrades · medium.** Cloudfield records a flag change breaking every headless Claude Code launch ([`internal/harness/smoke_integration_test.go:208-214`][src-69], incident version unknown). Adapter pins still permit newer executables ([`internal/harness/acp.go:46-54`][src-70], [`internal/harness/acp.go:114-123`][src-71]). Replace automatic latest selection ([`internal/harness/harness.go:451-456`][src-72], [`internal/harness/harness.go:596-598`][src-73]) with the tested CLI version, pairing any installed adapter ([`images/agents/Dockerfile:9-23`][src-74]). Extend mock-model checks ([`docs/testing.md:709-737`][src-75], [`docs/testing.md:804-810`][src-76]) to upgrade between turns, then verify one wake, acknowledgement and prior context in Standard and Enhanced. Block promotion on skips. New models may arrive later. Revert candidate selection without downgrading user state.

**Owner decisions.** I recommend failing ambiguous Background restarts and accepting slower managed updates for tested pairs. Keep manual installs available. Next test [pi’s full-ID resume](https://docs.pi.dev/latest/cli) and [Antigravity’s native ACP](https://antigravity.google/docs/cli/acp/) in isolation. [CLI 1.5.15](https://antigravity.google/docs/changelog/?tab=cli) documents fixes for early load replies and premature turn completion. Require long replay and child-work tests before enabling it.

**Limits.** Source review only. No live agents, installations, builds, failure-rate measurements or compatibility runs. Cursor's [documentation link](https://cursor.com/docs/cli/acp) redirected to another CLI. Its current contract and all installed versions remain unverified. Sign-in, permission defaults and interface changes are out of scope.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L699-L706
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L830-L849
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1248-L1263
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L35
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L372
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L36
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L515-L524
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L373
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L40
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L374
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L41
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1220-L1223
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L375
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L42
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L376
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L37
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L377
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L38-L39
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L378-L380
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L34
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1206-L1213
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L379
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1145-L1178
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L381
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/adapters.md#L82-L84
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L76-L81
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1211-L1246
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/terminal_agent.go#L28-L52
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L2052-L2063
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L2191-L2225
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L12-L26
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/coord/acp_wake.go#L32-L42
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L181-L198
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L464-L479
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/collab/collab.go#L67-L71
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L188-L190
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L345-L363
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/collab/collab.go#L138-L144
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L965-L970
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L314-L349
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1320-L1323
[src-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L865-L879
[src-43]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harness-integration.md#L141-L157
[src-44]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1243-L1269
[src-45]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1296-L1316
[src-46]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L875-L879
[src-47]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L912-L940
[src-48]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/wake_slow_guest_test.go#L42-L86
[src-49]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L539-L564
[src-50]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L365-L378
[src-51]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1033-L1068
[src-52]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1094-L1102
[src-53]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L318-L337
[src-54]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1232-L1269
[src-55]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L516-L554
[src-56]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L149-L166
[src-57]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/restore_test.go#L61-L80
[src-58]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L309-L314
[src-59]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/store/coord_observer.go#L63-L85
[src-60]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L170
[src-61]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/coord/coord.go#L343-L344
[src-62]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/coord/acp_wake.go#L280-L289
[src-63]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L349
[src-64]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_session.go#L639
[src-65]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acpkeeper/keeper.go#L32-L34
[src-66]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acpkeeper/keeper.go#L653-L660
[src-67]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L192-L224
[src-68]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/late_steer_test.go#L10-L40
[src-69]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/smoke_integration_test.go#L208-L214
[src-70]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L46-L54
[src-71]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L114-L123
[src-72]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L451-L456
[src-73]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L596-L598
[src-74]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/agents/Dockerfile#L9-L23
[src-75]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L709-L737
[src-76]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L804-L810
