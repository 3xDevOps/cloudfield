# Appendix · Agent CLI maintenance history

[← Report and ranked recommendations](README.md)

**Estimate launch, coordination and upgrades separately.** Test a real turn,
idle wake and conversation recovery wherever those features are promised.
Record the executable and adapter versions together. A command-line check alone
cannot establish any of those outcomes.

Cloudfield baseline · [768abba05] · 2026-12-12

A session runs one agent on one task. Standard presents its terminal,
Enhanced uses the Agent Client Protocol (ACP), and Background runs once
without input ([docs/README.md:26-27], [docs/harnesses.md:12-16]).

## What it took to add a CLI

For a trial, register launch commands with `cfd agent add mycli --standard "mycli {task}" --background "mycli -p {task}"`.
Add `--acp <argv>` for Enhanced. A new name gets no packaged
inbox hooks. Explicit reads, hooks at turn boundaries and waking an idle agent
are separate levels of integration
([docs/harnesses.md:1145-1169], [docs/harness-integration.md:10-17]).

The shipped profile guide calls for a registry entry, tests and documentation
([docs/adapters.md:13-16], [docs/adapters.md:86-93]). Tests also check each
agent’s Enhanced support by name. Shipped agents with Enhanced must support
Standard idle wake to pass. Mode switching requires resume arguments
([internal/harness/acp_test.go:65-81],
[internal/harness/capabilities_test.go:50-75]).

| Change in 2026 | Whole commit, files and lines added/deleted | Capability at the baseline |
| --- | --- | --- |
| Oct 16 · [84924ff71] | 27 files, +604/−132 for Copilot, Gemini and Cursor | Cloudfield uses built-in ACP for all three. Standard has managed hooks for Copilot and manual hooks for the other two ([docs/harnesses.md:37-39], [bd140a9d3]). |
| Oct 17 · [caa0fc316] | 20 files, +238/−29 for Antigravity, including dashboard setup, tests and docs | No Enhanced or Standard wake ([docs/harnesses.md:1401-1411]). |
| Oct 25 · [312ad63c7] | 59 files, +2,548/−421 for Standard Codex | Cloudfield uses the app-server for idle wake and mid-turn messages ([docs/harnesses.md:515-524]). |
| Nov 28 · [42a011b63] | 73 files, +2,331/−181 to wake Copilot, Gemini and Cursor by typing | Cloudfield types a notice into the terminal under input and idle checks ([docs/harnesses.md:1232-1254]). |

These are `git show --shortstat` totals including tests and guides. Shared work
cannot be divided into a per-CLI estimate or converted into engineering hours.

## Fixed failures and remaining dependencies

- **2026-11-05 · Download failures.** [bfa8363fc] records an arm64 smoke
  build failing at the OpenCode installer (exit 2, version unrecorded).
  The smoke image now allows three attempts per install and checks the
  executable each time. A persistent outage still fails the build
  ([images/smoke/Dockerfile:22-40]).
- **2026-12-03 and 05 · Installer mismatch.** The smoke build passed version 2.4.4
  to the OpenCode 1 installer ([#1677], [774ea3e31]). Separately, member
  installs landed outside the directory Cloudfield checked ([#2077], [b1100554d]).
  The [OpenCode 1 installer] rejects major 2 and targets `~/.opencode/bin`
  (unversioned script checked 2026-12-12). Both paths now install
  `opencode-ai` under `~/.local` ([images/smoke/Dockerfile:33-40],
  [internal/harness/harness.go:709-717]). CI still sets a failing
  exit status if the release lookup fails even though the smoke image ignores
  that version ([.github/workflows/ci-suite.yml:159-193], [images/smoke/Dockerfile:6-12]).
- **2026-12-05 · Version parsing.** Cloudfield's Standard wrapper exited 64 on
  `opencode v2.4.5`. [f1b2e6169] strips the prefix. Unknown majors still exit
  64 by design ([internal/harness/native_opencode.go:26-34],
  [internal/harness/native_opencode.go:73-80], [internal/harness/native_test.go:40-50]).
- **2026-12-06 · Premature completion.** [OpenCode 2.4.5] returns from a
  subagent call while the child runs. Enhanced showed `answered` too early
  ([#2093], [8ecb4027d]). Cloudfield now requests child updates and holds
  the session until the child finishes, fails or stops
  ([internal/harness/harness.go:675-682], [internal/acphost/conn.go:299-306],
  [internal/acphost/background.go:239-256]). Cloudfield infers the end of the
  follow-up turn after two quiet minutes, or 15 with an open tool call
  ([docs/enhanced-sessions.md:850-861]). The capability table's “no” for
  OpenCode background tasks omits this narrower `ChildUpdates` path
  ([docs/harnesses.md:32-42], [internal/harness/capabilities.go:41-52],
  [internal/harness/capabilities_test.go:38-46]).
- **2026-12-10 · Smoke assertion.** [Codex 0.176.0] can emit `Not logged in`
  locally. [35bb60c12] added that evidence of accepted arguments alongside
  `401` and `unauthorized`. This check still depends on output text
  ([internal/harness/smoke_integration_test.go:227-240],
  [internal/harness/smoke_integration_test.go:332-357]).

## What a passing suite leaves open

The unpinned headless smoke check covers Claude Code, Codex and OpenCode
([images/smoke/Dockerfile:22-40], [internal/harness/smoke_integration_test.go:236-240]).
The mock-model suite drives real CLIs in three modes. Its image pins Claude
Code 2.1.308, Codex 0.173.0 and OpenCode 1.19.6 and 2.4.5
([images/agents/Dockerfile:9-24], [docs/testing.md:709-729]).
This suite covers three of the nine shipped names
([internal/server/realagents_integration_test.go:232-239], [docs/harnesses.md:32-42]).

| Evidence in 2026 | How to read the result |
| --- | --- |
| Nov 30 · [9cfd26d13] | **Fixed test race.** A sibling process inherited a writer for the fake OpenCode executable. The launcher saw `ETXTBSY` and exit 126. A child now writes the fixture before launch, preserving the assertion of exit 17 ([internal/harness/native_test.go:51-65], [internal/harness/native_test.go:103-105]). |
| Dec 11 · [#2584], [bda3fd3c3] | **Test ordering fixed within [#2565](https://github.com/3xDevOps/cloudfield/pull/2565).** The Standard Claude Code resume test deleted a conversation too early, allowing a late write to recreate it. It now stops the agent before deletion. The issue records a subsequent pass ([internal/server/realagents_terminal_integration_test.go:68-99]). |
| Dec 11 · [#2586], [cd65cd5fd] | **Skipped.** The Claude Code 2.1.308 Background transcript test depended on another session's cleanup. It skips before checking that a 31-day file survives while a 4,000-day control disappears. Retention remains unproved by this case ([internal/server/realagents_keep_integration_test.go:24-60]). |
| Dec 5 · [#2092], [3686ec08d] | **Conditional early returns.** The OpenCode 1.19.6 Standard test accepts a slow start after two minutes without a model request if still working with instructions recorded. [#2097] corrects an earlier hang diagnosis. Enhanced can omit later turns after a compaction stall with no final request ([docs/testing.md:767-781]). |
| Dec 5 · [3686ec08d] | **One retry.** The Standard OpenCode 2.4.5 test relaunches after a specific first-turn `ModelUnavailableError` before a mock request. A second refusal fails ([docs/testing.md:789-797], [internal/server/realagents_integration_test.go:289-294]). |
| Dec 4 · [#1900], [4649ae89f] | **Limited visibility.** Cloudfield withholds the child-session capability for Enhanced Codex, showing the spawn prompt only ([docs/harnesses.md:1406-1408], [internal/harness/harness.go:562-569], [codex-acp 2.13.0 negotiation]). The subagent check tolerates idle states for Codex or Standard mode but fails if the session shows `Needs you` ([internal/server/realagents_integration_test.go:423-456]). |

## What is pinned

- **Members.** Cloudfield pins the ACP packages for Claude Code, Codex and pi
  to 0.86.0, 2.13.0 and 0.0.34 respectively ([internal/harness/acp.go:46-55],
  [internal/harness/acp_test.go:40-62]). On 2026-11-12 [604bc66f1] fixed
  `Invalid params` when the model picker used Codex 0.167.2 and Enhanced
  used 0.159.3 ([docs/harnesses.md:316-324]).
  Cloudfield prefers Claude Code or Codex on `PATH` if its version meets
  the recorded minimum. An explicit path wins ([docs/harnesses.md:316-339],
  [internal/harness/acp.go:123-142]).
  Eligible home installs update asynchronously. OpenCode is excluded and
  Cloudfield provides no automatic rollback ([docs/harnesses.md:739-771]).
- **Codex illustrates the difference.** The member install pins the adapter
  version ([internal/harness/acp.go:181-183]). The [codex-acp 2.13.0 manifest]
  specifies `^0.172.0`. Cloudfield records 0.172.0 as the comparison version
  and pins it explicitly for the Assistant ([internal/harness/acp.go:51-54],
  [internal/scheduler/assistant_container.go:483-492]).
  A member's resolved dependency cannot be inferred from the adapter pin alone.
- **Maintenance.** The Monday job requires a configured app
  ([.github/workflows/agent-pins.yml:7-33]). On 2026-12-04 two commits reported
  that check had failed. Moving the test Codex CLI to 0.173.0 changed one line
  ([cd8ef1ede], [images/agents/Dockerfile:9-12]). The codex-acp upgrade from
  2.1.1 to 2.13.0 included protocol handling, dashboard changes and tests across
  30 files ([4649ae89f], [internal/harness/acp.go:51-54]).
  Verify the last successful bump before relying on the schedule.

**Evidence limits.** Selected history through the baseline and public issue
reports read 2026-12-12. “Fixed” means the change is present in that tree.
I did not reproduce incidents, run agents or tests, inspect CI logs or current
job configuration, resolve installed packages, or independently verify the
reported cleanup timing. The installer snapshot cannot establish its exact
historical contents. These cases supply no denominator for a failure rate.

[768abba05]: https://github.com/3xDevOps/cloudfield/commit/768abba05e45192a0c3068239ab4c1ba1422ecd2
[docs/README.md:26-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/README.md#L26-L27
[docs/harnesses.md:12-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L12-L16
[docs/harnesses.md:1145-1169]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1145-L1169
[docs/harness-integration.md:10-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harness-integration.md#L10-L17
[docs/adapters.md:13-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/adapters.md#L13-L16
[docs/adapters.md:86-93]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/adapters.md#L86-L93
[internal/harness/acp_test.go:65-81]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_test.go#L65-L81
[internal/harness/capabilities_test.go:50-75]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities_test.go#L50-L75
[84924ff71]: https://github.com/3xDevOps/cloudfield/commit/84924ff71a14b6cf55337fe7ce2642df1cee2bdc
[docs/harnesses.md:37-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L37-L39
[bd140a9d3]: https://github.com/3xDevOps/cloudfield/commit/bd140a9d3920e92c0354bf113a48b568662dbeca
[caa0fc316]: https://github.com/3xDevOps/cloudfield/commit/caa0fc316ffdd888d28a31a7dd6f5106914af625
[docs/harnesses.md:1401-1411]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1401-L1411
[312ad63c7]: https://github.com/3xDevOps/cloudfield/commit/312ad63c7376ab71745a94e301853ec2ceba4a8c
[docs/harnesses.md:515-524]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L515-L524
[42a011b63]: https://github.com/3xDevOps/cloudfield/commit/42a011b632a260499867da6673e3a7e29a311465
[docs/harnesses.md:1232-1254]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1232-L1254
[bfa8363fc]: https://github.com/3xDevOps/cloudfield/commit/bfa8363fc4283633611c81102529bd057546fff2
[images/smoke/Dockerfile:22-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/smoke/Dockerfile#L22-L40
[#1677]: https://github.com/3xDevOps/cloudfield/issues/1677
[774ea3e31]: https://github.com/3xDevOps/cloudfield/commit/774ea3e3127adf5591ca320bb3a281b77d762028
[#2077]: https://github.com/3xDevOps/cloudfield/issues/2077
[b1100554d]: https://github.com/3xDevOps/cloudfield/commit/b1100554d7138286ed04b3bf97a0f79cb736ea60
[OpenCode 1 installer]: https://github.com/anomalyco/opencode/blob/c618499abc63a8f3006ab640c698e45b1e77ccf8/install#L70-L80
[images/smoke/Dockerfile:33-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/smoke/Dockerfile#L33-L40
[internal/harness/harness.go:709-717]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L709-L717
[.github/workflows/ci-suite.yml:159-193]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/.github/workflows/ci-suite.yml#L159-L193
[images/smoke/Dockerfile:6-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/smoke/Dockerfile#L6-L12
[f1b2e6169]: https://github.com/3xDevOps/cloudfield/commit/f1b2e6169a23e7db7bb4828543c5a05dba58b510
[internal/harness/native_opencode.go:26-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_opencode.go#L26-L34
[internal/harness/native_opencode.go:73-80]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_opencode.go#L73-L80
[internal/harness/native_test.go:40-50]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_test.go#L40-L50
[OpenCode 2.4.5]: https://github.com/anomalyco/opencode/blob/891bb1ba27226896e237752663fa4d9e5067ed1d/packages/core/src/tool/plugin/subagent.ts#L53
[#2093]: https://github.com/3xDevOps/cloudfield/issues/2093
[8ecb4027d]: https://github.com/3xDevOps/cloudfield/commit/8ecb4027def3f23cf42f652d258f1b317d90194b
[internal/harness/harness.go:675-682]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L675-L682
[internal/acphost/conn.go:299-306]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L299-L306
[internal/acphost/background.go:239-256]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/background.go#L239-L256
[docs/enhanced-sessions.md:850-861]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L850-L861
[docs/harnesses.md:32-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L32-L42
[internal/harness/capabilities.go:41-52]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L41-L52
[internal/harness/capabilities_test.go:38-46]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities_test.go#L38-L46
[Codex 0.176.0]: https://github.com/openai/codex/blob/131c5624e2f3e6f26b062c41594b1a53d8eb1981/codex-rs/exec/src/lib.rs#L1159-L1162
[35bb60c12]: https://github.com/3xDevOps/cloudfield/commit/35bb60c12a59d49747ff2b5ad3287b150ef170c9
[internal/harness/smoke_integration_test.go:227-240]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/smoke_integration_test.go#L227-L240
[internal/harness/smoke_integration_test.go:332-357]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/smoke_integration_test.go#L332-L357
[internal/harness/smoke_integration_test.go:236-240]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/smoke_integration_test.go#L236-L240
[images/agents/Dockerfile:9-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/agents/Dockerfile#L9-L24
[docs/testing.md:709-729]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L709-L729
[internal/server/realagents_integration_test.go:232-239]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L232-L239
[9cfd26d13]: https://github.com/3xDevOps/cloudfield/commit/9cfd26d1322e095d89f5a745b14df38b789f6bee
[internal/harness/native_test.go:51-65]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_test.go#L51-L65
[internal/harness/native_test.go:103-105]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_test.go#L103-L105
[#2584]: https://github.com/3xDevOps/cloudfield/issues/2584
[bda3fd3c3]: https://github.com/3xDevOps/cloudfield/commit/bda3fd3c36409e280fdbbe120d88aa22dfa76bac
[internal/server/realagents_terminal_integration_test.go:68-99]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_terminal_integration_test.go#L68-L99
[#2586]: https://github.com/3xDevOps/cloudfield/issues/2586
[cd65cd5fd]: https://github.com/3xDevOps/cloudfield/commit/cd65cd5fd1ba6b14ef2ed36a1a61a04064583573
[internal/server/realagents_keep_integration_test.go:24-60]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_keep_integration_test.go#L24-L60
[#2092]: https://github.com/3xDevOps/cloudfield/issues/2092
[3686ec08d]: https://github.com/3xDevOps/cloudfield/commit/3686ec08dce1dad1019342456043afe3c4f013df
[#2097]: https://github.com/3xDevOps/cloudfield/issues/2097
[docs/testing.md:767-781]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L767-L781
[docs/testing.md:789-797]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L789-L797
[internal/server/realagents_integration_test.go:289-294]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L289-L294
[#1900]: https://github.com/3xDevOps/cloudfield/issues/1900
[4649ae89f]: https://github.com/3xDevOps/cloudfield/commit/4649ae89fad2b871652808a8fcdfecb5a1bcf8ed
[docs/harnesses.md:1406-1408]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1406-L1408
[internal/harness/harness.go:562-569]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L562-L569
[codex-acp 2.13.0 negotiation]: https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/src/subagents/AcpSubagents.ts#L48-L60
[internal/server/realagents_integration_test.go:423-456]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L423-L456
[internal/harness/acp.go:46-55]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L46-L55
[internal/harness/acp_test.go:40-62]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_test.go#L40-L62
[604bc66f1]: https://github.com/3xDevOps/cloudfield/commit/604bc66f1d96f06c05e10b033fdd44e8c1987517
[docs/harnesses.md:316-324]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L316-L324
[docs/harnesses.md:316-339]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L316-L339
[internal/harness/acp.go:123-142]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L123-L142
[docs/harnesses.md:739-771]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L739-L771
[internal/harness/acp.go:181-183]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L181-L183
[codex-acp 2.13.0 manifest]: https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/package.json#L72
[internal/harness/acp.go:51-54]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L51-L54
[internal/scheduler/assistant_container.go:483-492]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/assistant_container.go#L483-L492
[.github/workflows/agent-pins.yml:7-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/.github/workflows/agent-pins.yml#L7-L33
[cd8ef1ede]: https://github.com/3xDevOps/cloudfield/commit/cd8ef1edee75b4a362fffba672c9791ac6a871b5
[images/agents/Dockerfile:9-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/agents/Dockerfile#L9-L12
