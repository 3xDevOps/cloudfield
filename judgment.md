# Appendix · Agent integration decision

[← Report and ranked recommendations](README.md)

**Choose A for recovery. Use B to qualify changes.** Preventing repeated side effects outweighs easier onboarding. Keep Standard’s terminal, Enhanced’s Agent Client Protocol (ACP) chat and Background’s unattended task on the existing drivers ([`docs/harnesses.md:12-16`][src-1], [`internal/scheduler/driver.go:55-71`][src-2]).

All references use Cloudfield `768abba05e45192a0c3068239ab4c1ba1422ecd2`.

| Criterion | A · Delivery | B · Capabilities |
| --- | --- | --- |
| Prevent repeated work | Wins. Makes the restart decision explicit. | Identifies the risk but leaves it outside the tickets. |
| Preserve user choices | Keeps existing routes. | Wins. Separates setup advice from unattended execution. |
| Prove behavior | Stronger on interruption and ambiguous writes. | Stronger on coverage across modes and upgrades. |
| Cost to reverse | Local recovery guards are narrow. Stored recovery state needs migration tests. | Reporting and installation tests can ship independently of runtime changes. |

## Ship in this order

1. **Stop ambiguous Background replay (A1).** After an interrupted ACP task loses both restore methods, Cloudfield opens a new conversation and logs a reset. The reset masks interruption and the scheduler resends the task ([`internal/acphost/session.go:544-575`][src-3], [`internal/acphost/log.go:684-691`][src-4], [`internal/scheduler/acp_turn.go:151-165`][src-5]). The restart test expects two copies in history ([`internal/scheduler/acp_background_test.go:516-554`][src-6]). Cloudfield logs before sending, so that test cannot establish duplicate execution ([`internal/acphost/turn.go:426-437`][src-7], [`internal/acphost/turn.go:557-561`][src-8]). Interrupt after a counted side effect. Require one effect, one failed finalization with cause and no replay. Preserve adoption of a running turn and continuation after successful restore ([`internal/scheduler/acp_driver.go:1686-1689`][src-9], [`internal/scheduler/acp_background_test.go:482-514`][src-10]).

2. **Expose missing coverage (B3), then extend installation tests (B4).** A retry and an early return after compaction can both leave tests green ([`internal/server/realagents_integration_test.go:289-294`][src-11], [`internal/server/realagents_integration_test.go:416-421`][src-12], [`internal/server/realagents_integration_test.go:462-464`][src-13]). Report retries, untested steps and failures separately per mode. Enumerate all three pins, including `pi-acp`, instead of two. Distinguish a missing version from an outage. Any lookup error currently skips the test ([`internal/harness/acp.go:51-54`][src-14], [`internal/harness/acp_integration_test.go:31-36`][src-15], [`internal/harness/acp_integration_test.go:66-72`][src-16]).

3. **Protect populated Enhanced conversations (A2).** Cloudfield can surface a restore error when the agent advertises resume or load. With neither, it starts over ([`internal/acphost/session.go:544-560`][src-17]). Record prior support with the conversation. On regression, park before replacement and preserve queued order through Retry. Test legacy records and empty conversations separately ([`docs/enhanced-sessions.md:1056-1064`][src-18], [`docs/enhanced-sessions.md:1094-1102`][src-19], [`internal/scheduler/conversation.go:61-77`][src-20]).

4. **Separate Background routing (B2).** Changing the profile’s setup suggestion alone can reroute an installed agent ([`internal/harness/capabilities.go:31-35`][src-21], [`internal/scheduler/scheduler.go:1380-1389`][src-22]). Test both installation states, overrides and recovery from the saved choice ([`internal/scheduler/scheduler.go:1427-1445`][src-23], [`internal/scheduler/recovery.go:1605-1613`][src-24]).

5. **Constrain Standard steering fallback (A5).** Cloudfield discards lookup errors and tries a new turn after a steer error while the request context remains live ([`internal/codexapp/client.go:192-224`][src-25], [`internal/codexapp/client.go:259-269`][src-26]). Distinguish failed lookup from an empty list. Require definite rejection and a fresh idle check before fallback. Test a late answer and a turn starting between check and send ([`internal/codexapp/late_steer_test.go:10-40`][src-27], [`internal/codexapp/client.go:183-187`][src-28]).

6. **Flag mail skipped across turns (A3).** An unrelated prompt can hide older mail from the parked-session check ([`internal/scheduler/owed_wake.go:100-104`][src-29], [`internal/scheduler/owed_wake.go:134-148`][src-30], [`internal/store/coord_observer.go:76-85`][src-31]). Retain holds and dismissal. Say “mail remains unread” only for mail never returned by an inbox read. Test a read without acknowledgement.

## Reject or defer

- **Reject suppressing reminders by hashing the whole inbox (A4).** After one reminder covers two batches, acknowledging only the first changes the hash. After restart the remaining batch can trigger a duplicate reminder. Cloudfield tracks individual messages ([`docs/coordination.md:316-330`][src-32], [`internal/coord/acp_wake.go:361-382`][src-33]). The keeper, which manages the agent connection ([`docs/enhanced-sessions.md:912-915`][src-34]), records tags before writing to the agent ([`internal/acpkeeper/keeper.go:653-660`][src-35], [`internal/acpkeeper/keeper.go:191-198`][src-36]). Cloudfield’s ACP host can report “sent” when a timer expires ([`internal/acphost/turn.go:345-363`][src-37]). Keep uncertain writes separate from inbox acknowledgement.
- **Defer Enhanced without Standard wake (B1) until a profile needs it.** The test forbids that pairing. The runtime refusal already targets Standard, and subsession choices include Enhanced when installed ([`internal/harness/capabilities_test.go:59-61`][src-38], [`internal/harness/capabilities.go:73-78`][src-39], [`internal/children/accounts.go:141-149`][src-40]).
- **Defer update gates and holds (A6, B5).** Test partial upgrades first. The CLI updates before the adapter and a later failure can leave it changed ([`internal/harness/acp.go:185-200`][src-41], [`internal/scheduler/harness_update.go:195-200`][src-42]).

**Limits.** Reviewed guides, source and test assertions only. No builds, test runs, vendor verification, live upgrades or frequency estimates.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L12-L16
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L55-L71
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L544-L575
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/log.go#L684-L691
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L151-L165
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L516-L554
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L426-L437
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L557-L561
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1686-L1689
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L482-L514
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L289-L294
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L416-L421
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L462-L464
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L51-L54
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_integration_test.go#L31-L36
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_integration_test.go#L66-L72
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L544-L560
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1056-L1064
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1094-L1102
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/conversation.go#L61-L77
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L31-L35
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1389
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1427-L1445
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/recovery.go#L1605-L1613
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L192-L224
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L259-L269
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/late_steer_test.go#L10-L40
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L183-L187
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/owed_wake.go#L100-L104
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/owed_wake.go#L134-L148
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/store/coord_observer.go#L76-L85
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L316-L330
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/coord/acp_wake.go#L361-L382
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L912-L915
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acpkeeper/keeper.go#L653-L660
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acpkeeper/keeper.go#L191-L198
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L345-L363
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities_test.go#L59-L61
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L73-L78
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/accounts.go#L141-L149
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L185-L200
[src-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/harness_update.go#L195-L200
