# How Cloudfield should run coding agents

Research report · 12 December 2026 · [main at 768abba05e45192a0c3068239ab4c1ba1422ecd2](https://github.com/3xDevOps/cloudfield/tree/768abba05e45192a0c3068239ab4c1ba1422ecd2)

**Keep the native terminal and the structured chat driver. Fix what happens when the process or the version changes.** First isolate the merge queue from new vendor releases. Then test the Codex adapter with both its declared CLI dependency and the newer CLI the test image supplies. Neither requires migrating a user's existing session.

A session runs a coding agent in its own sandbox and checkout. Standard gives the person the agent's terminal. Enhanced gives Cloudfield structured events through the Agent Client Protocol (ACP). Background runs one task unattended. The scheduler already separates the terminal, the Codex app-server and ACP. Background can use the terminal driver or ACP. See [`docs/README.md:23–28`][src-1], [`docs/harnesses.md:832–849`][src-2] and [`internal/scheduler/driver.go:12–71`][src-3].

[Owner decisions](README.md#decisions-for-the-owner) · [Design diagram](design.md) · [Permission matrix](permissions.md) · [Independent judgment](judgment.md)

| Priority | Work to schedule |
| --- | --- |
| First | [1–3](README.md#1-separate-merge-checks-from-vendor-discovery) · Isolate the queue, compare Codex versions and expose incomplete checks. |
| Next | [4–6](README.md#4-stop-automatic-replay-after-background-loses-its-conversation) · Verify replay exposure, protect existing conversations and identify the selected executable. |
| Integration checks | [7–9](README.md#7-test-every-pinned-adapter-installation) · Test the adapters, check pi turn completion and qualify Antigravity. |
| Targeted improvements | [10–14](README.md#10-let-a-parent-request-subsession-effort) · Preserve effort, surface unread mail, separate Background routing, test side questions and handle uncertain steering. |

## What changed the ranking

- **A replay can repeat work.** A scripted Background restart test drops the adapter during a turn and removes both restore capabilities. No shipped build was confirmed to hit this path. The expected history has a reset and two copies of the same task. The scheduler takes the path that resubmits the original prompt. Logging precedes transmission, so the test alone establishes neither two deliveries nor two executions ([`internal/acphost/turn.go:426–437`][src-4], [`557–561`][src-5]). See [`internal/scheduler/acp_background_test.go:516–554`][src-6], [`internal/scheduler/acp_turn.go:149–166`][src-7] and [`internal/acphost/session.go:539–581`][src-8].
- **A pin can mean four things.** The test image supplies Codex 0.173.0 alongside adapter 2.13.0, whose declared CLI range ends before 0.173.0. This warrants testing, without implying incompatibility. [Follow one Codex launch](design.md#which-codex-ran). The merge queue also builds an unpinned smoke image. An unused release lookup can fail that job. See [failure history](history.md) and [`.github/workflows/ci-suite.yml:159–193`][src-9].
- **Adding a command is the easy part.** The change adding three CLIs touched 27 files. A later shared change to wake those agents in Standard touched 73. These counts include tests and guides. They show where integration spreads, without measuring engineering time. See [the commit comparisons](history.md#what-it-took-to-add-a-cli).
- **A protocol name cannot guarantee recovery.** A terminal write, a message inserted into a conversation, a completed turn and an acknowledged inbox batch are different events. The [ACP v2 preview](https://agentclientprotocol.com/protocol/v2/migration) changes which one a prompt reply represents. See [the current paths and migration test](design.md) and [how four other hosts handle state](comparisons.md).

## Evidence by question

| Question | Read |
| --- | --- |
| What process runs and what survives? | [Design and diagram](design.md) · [Agent by mode](runtime.md) |
| Which binary, login, model, usage source and connectors apply? | [Environment and integrations](environment.md) |
| Where can a person still be asked? | [Permission matrix](permissions.md) |
| What has actually broken? | [Changes, failures and test gaps](history.md) |
| What do vendors support today? | [Claude Code, Codex, Copilot and Cursor](vendors-core.md) · [Antigravity, Gemini, OMP, OpenCode and pi](vendors-more.md) |
| Which ideas transfer from other products? | [Coder AgentAPI, Zed, Vibe Kanban and T3 Code](comparisons.md) |

## Ranked work

Rank reflects consequence, strength of evidence, reach and reversibility. Cost is a scope estimate. **Small** changes one path or fixture. **Medium** connects several components. Each item has a separate stopping point. The order below governs over the alternatives in the research notes.

### 1. Separate merge checks from vendor discovery

**Medium change.** Use the tested CLI versions for the queue's no-login command checks. Preserve their clean environment. Keep an independent latest-release check on the existing scheduled path. Remove the unused OpenCode lookup from both smoke builds. A maintainer gets a reproducible version choice and a separate early warning. The warning can go unnoticed, so assign ownership before moving it. This controls top-level versions only. Package resolution and downloads can still fail.

**Done when** a simulated incompatible latest version fails the discovery check while the unchanged pinned job passes, and a broken flag in the pinned command still fails the queue. Compare [`.github/workflows/ci.yml:4–22`][src-10], [`.github/workflows/ci-suite.yml:159–193`][src-9], [`237–252`][src-11], [`images/smoke/Dockerfile:6–40`][src-12] and [`docs/testing.md:905–932`][src-13].

### 2. Test the declared Codex pair and the newer override separately

**Medium change.** Add a two-case Enhanced Codex check to pin review. The image supplies CLI 0.173.0, outside the 2.13.0 adapter’s declared dependency range. A newer executable can still work through the override. Replace the single comparison with a reference case using the resolved in-range CLI and a separate case forcing the image CLI. This would tell maintainers which path regressed. It adds test time. Keep the user’s ability to select the CLI.

**Done when** both cases identify the CLI and adapter actually selected, open a thread, complete a mock turn, restore it and verify that the next turn has its context. Name the failing pair in the test result. Do not classify a version difference alone as a failure. See [the version arithmetic](design.md#which-codex-ran) and [`docs/testing.md:709–729`][src-14].

### 3. Make incomplete pin checks visible

**Small change.** Replace a single apparent pass with per-agent, per-mode results for the existing mock-model scenarios. Distinguish a pass on retry from an unexecuted step. This tells a maintainer what a pin change actually exercised. More output can obscure the failure, so summarize exceptions first.

**Done when** the OpenCode 2 first-request retry, OpenCode 1 early exit and an ordinary assertion failure produce distinct results. Retain the original failure text. See [the documented exceptions](history.md#what-a-passing-suite-leaves-open) and [`internal/server/realagents_integration_test.go:289–294`][src-15], [`416–421`][src-16], [`462–464`][src-17].

### 4. Stop automatic replay after Background loses its conversation

**Small change, pending a handshake check.** No shipped version was confirmed to reach this branch. Of the six Background ACP candidates, [codex-acp 2.13.0](vendors-core.md#codex), [OMP 19.5.1, OpenCode 1.19.6 and 2.5.1, and Gemini 0.73.0](vendors-more.md) provide at least one restore method. [Copilot documents loading](vendors-core.md#github-copilot-cli). [Cursor’s current handshake remains unclear](vendors-core.md#cursor-cli). Capture the initialization capabilities of each of those last two builds before changing default behavior. If all six advertise restoration, keep this as a regression test and defer the behavior change until a real pairing needs it. A new custom name runs Background headlessly ([routing](runtime.md#which-process-runs)).

A failed advertised restore is a different path. With a recorded ID, a one-shot run cannot take the empty interactive exception. Failure of all advertised methods returns a restore error ([`internal/scheduler/acp_driver.go:1052`][src-18], [`1382`][src-19], [`internal/acphost/session.go:544–560`][src-20]).

When a previously submitted ACP task was interrupted and a replacement cannot restore it, fail the job with the reason and retain its results for inspection. Replace the reset-and-resend branch only. Preserve first launch, adoption of a live turn, settlement of a completed turn and continuation of the same conversation. A person may need to start another job. The benefit is avoiding an unattended repeat of work whose effects are unknown.

**Acceptance test.** Have a scripted agent record a side effect before losing its process and advertise neither restore method on restart. Assert a single task submission, one finalization and a visible reason. Test the four preserved paths separately. See the [restart evidence above](#what-changed-the-ranking).

### 5. Pause on lost Enhanced restore support

**Medium change.** Remember the restore methods advertised for a populated conversation. If an upgrade drops both, offer the current retry or explicit new-conversation choice before replacement. Today a new handshake advertising neither can lead directly to a reset ([`internal/acphost/session.go:539–581`][src-8], [`internal/acphost/restore_test.go:61–80`][src-21]). This protects continuity at the price of an extra decision and optional stored state.

**Done when** a scripted downgrade preserves held-message order through retry, explicit replacement works and old records, never-restorable agents and empty conversations retain their documented paths. Keep live keeper adoption unchanged. See [`docs/enhanced-sessions.md:1033–1126`][src-22].

### 6. Show how an Enhanced Codex launch chose its executable

**Medium change.** Add one diagnostic to the existing session timeline for the selected source, observed CLI and adapter versions, negotiated protocol and restore capabilities. Label the origin of each observation. Use **unknown** where the wrapper cannot establish the result. Have the in-sandbox wrapper return a bounded selection result separately from ACP traffic. Its branch decision is local today. The peer version in the handshake cannot identify the inner CLI ([`internal/harness/acp.go:123–142`][src-23], [`internal/acphost/conn.go:324–337`][src-24]). Exclude paths, environment contents and task text. Replace support guesses based on the install pin. An extra probe could slow launch, and a cached version could mislead.

**Done when** bundled, newer local, explicit override and indeterminate fixtures show distinct evidence without an extra CLI startup. A later updater event must leave the earlier launch record intact. See [the Codex example](design.md#which-codex-ran).

### 7. Test every pinned adapter installation

**Small change.** Replace the two-name list with the three adapter pins. Distinguish an unavailable registry from a missing pinned package. This exposes package drift before rollout. A handshake can still pass while a real turn fails.

**Done when** all three executable and v1 handshake results appear, including a pi fixture with its CLI prerequisite. A missing package must fail the candidate. A registry outage must leave a visible unknown result. See [`internal/harness/acp.go:51–54`][src-25] and [`internal/harness/acp_integration_test.go:20–36`][src-26], [`66–72`][src-27].

### 8. Qualify the pi adapter against handled prompts

**Small change.** Test the [pi 1.10.0 and pi-acp 0.0.34 interaction](vendors-more.md#pi) with a scripted RPC child. Compare 0.0.36. A prompt consumed by an extension should finish without waiting for model activity. A premature finish would hide a retry. The newer bridge also raises the minimum supported pi version.

**Done when** the old and proposed pins are tested against handled input and a normal turn with a delayed follow-up. Promote the replacement only with a documented minimum version and passing cases. Otherwise retain the pin and publish the failed case. This is a predicted hang, with no incident rate.

### 9. Offer native Antigravity ACP after a compatibility check

**Medium change.** The baseline omits Enhanced ([`internal/harness/harness.go:804–824`][src-28]). [Antigravity CLI 1.5.29](vendors-more.md#antigravity-cli) makes native integration worth revisiting. Test an explicitly selected Enhanced path before widening the setup recommendation. Leave Standard wake and Background unchanged. Guard older installations. This would give users structured chat and a way to receive idle mail. An executable named `agy` alone cannot prove ACP support.

**Done when** the test covers an older CLI without the command, a v1 handshake, reused test login, a tool request, cancellation, long replay, idle mail and one settled child turn. The refusal already checks Standard only. Change its text so it no longer claims Enhanced is unavailable and Background is the only possible child mode. Update the test coupling Enhanced availability to Standard wake ([`internal/harness/capabilities_test.go:59–61`][src-29], [`internal/harness/capabilities.go:70–79`][src-30]). Check child choices in [`internal/children/accounts.go:140–149`][src-31], [`277–289`][src-32] and the default in [`internal/scheduler/environment.go:958–974`][src-33]. If explicit opt-in cannot be isolated, stop at a compatibility result before offering the mode.

### 10. Let a parent request subsession effort

**Medium change.** Carry optional effort through the child request, reservation, dispatch and receipt. Reuse ordinary launch validation. Distinguish requested from confirmed settings. This replaces reliance on prose when delegating a model-specific level. Older clients and unsupported model combinations are the compatibility risk.

**Done when** an effort survives queueing and restart, invalid levels are reported, conflicting retries fail, and an omitted field leaves old requests and hashes unchanged. See [the missing field and test](design.md#delegating-at-a-particular-effort).

### 11. Flag mail that falls between turns

**Small change.** Keep the existing delivery path. Change only the stalled-mail check for otherwise eligible parked sessions. A later unrelated turn can remove unread mail from consideration ([`docs/failure-handling.md:297–314`][src-34], [`internal/store/coord_observer.go:63–85`][src-35]). Use evidence of an inbox read and preserve dismissal and hold rules. A waiting parent gains visibility into stranded child results. Extra alerts are the cost.

**Done when** a scripted unrelated turn leaves a never-returned batch eligible after the existing delay, including after restart. A read without a subsequent acknowledgement, a dismissed notice and protected or held sessions must not generate that new alert. See [`docs/failure-handling.md:159–170`][src-36] and [`docs/coordination.md:314–350`][src-37].

### 12. Separate Background routing from setup advice

**Small change.** Make Background ACP eligibility independent of the setup suggestion. Preserve every current route. This lets maintainers change onboarding without silently changing how unattended work runs. One more profile field could drift from reality. See [`internal/harness/capabilities.go:31–35`][src-38] and [`internal/scheduler/scheduler.go:1380–1404`][src-39], [`1427–1454`][src-40].

**Done when** toggling only the suggestion leaves the command and recovery path unchanged for all nine profiles, an override and a new custom name, with and without an installed ACP server.

### 13. Require evidence before expanding side questions

**Small change.** Use one candidate, pi, to test whether a separate tool-free process can answer from bounded recent chat, following the OMP precedent. [pi 1.10.0](https://unpkg.com/@earendil-works/pi-coding-agent@1.10.0/docs/cli.md) documents separate controls for disabling tools, extensions, MCP, context files and session persistence. The existing Enhanced feature covers Claude Code and OMP with different context sources ([`docs/enhanced-sessions.md:528–556`][src-41]). This would replace a capability guess with a yes or no for a third agent. Extra inference costs money. Partial context can yield incomplete answers.

**Done when** a fixture identifies the exact text sent, proves the side process cannot run tools, extensions or MCP, and shows no main-history change, including on cancellation. Stop at a documented rejection if any condition fails. Do not advertise the feature based on a resume command alone. See [pi’s interfaces](vendors-more.md#pi).

### 14. Distinguish failed Codex lookup from an idle thread

**Small change.** For Standard Codex, preserve the timeout guard and stop treating a failed turn lookup like an empty result. Fall back from steering to a new turn only on definite rejection and a fresh idle check. Return uncertainty if the outcome is unknown. This can require a manual resend, but avoids starting a new turn on ambiguous evidence. A check cannot eliminate a concurrent turn start.

**Done when** a failed lookup, a late steer response, explicit rejection and a concurrent start each have a separate test. See [`internal/codexapp/client.go:183–224`][src-42], [`259–269`][src-43] and [`internal/codexapp/late_steer_test.go:10–40`][src-44]. This is a defensive change. No duplicate incident was established.

## Decisions for the owner

| Choice | Recommended default | Cost accepted |
| --- | --- | --- |
| When the original Background conversation is gone, should the job try again? | Fail with preserved results. Require an explicit new job. | Fewer unattended completions. Same-conversation continuation still cannot promise exactly-once external actions. |
| Should every latest release block merges? | Block on the reviewed versions. Give a named maintainer responsibility for the latest check and failed pin updates. | Compatibility problems may be discovered after a vendor releases. |
| Should a tested version become mandatory for users? | Keep user choice. Test the [out-of-range pairing](design.md#which-codex-ran) separately before trusting an override. | More combinations to diagnose. Reconsider a per-installation hold after the first documented need. |
| How much parity should a new agent need? | Permit Enhanced without Standard wake only with a qualifying integration. The [independent assessment](judgment.md#reject-or-defer) would wait for a concrete need. The Antigravity pilot in item 9 supplies one if it passes. Require demonstrated restore, switching, side questions and connectors separately. | Some agents will have fewer features. |
| Should the product change what people authorize? | Treat vendor bypass, answering an eligible tool request and answering a person’s question separately. Decide policy outside a driver migration. | Some sessions still require a person. See [permission evidence](permissions.md). |

## What to keep and what to defer

Keep the native terminal for interactive use, ACP v1 as the common structured path and the existing Codex app-server integration. Keep explicit commands for custom CLIs. Replacing every driver with an SDK would require several implementations of event ordering, recovery, permission mapping and accounting. Replacing every driver with terminal automation would leave the host inferring state from output. [The four host comparisons](comparisons.md) show where each cost appears.

Defer ACP v2 as a default until the insertion and completion tests in [the design note](design.md) pass against a named peer. For Codex child visibility, first evaluate the existing adapter's v1 opt-in with nested requests and interruption. A new direct Enhanced driver would need a demonstrated gap beyond that [adapter contract](vendors-core.md#codex).

Keep account sign-in and Agents page changes independent. Use [the environment map](environment.md) to distinguish an installed CLI, recognized login, model list, remaining subscription quota and actual turn usage. Do not infer one from another.

## How to read the research

The [recovery proposal](option-a.md) and [integration proposal](option-b.md) were developed independently. Their local priority orders are alternatives. See the [independent assessment](judgment.md) for the tradeoffs. I put queue isolation ahead of the judge’s replay guard because no shipped version was shown to take that recovery path, while the [OpenCode installer incident](history.md#fixed-failures-and-remaining-dependencies) already affected unrelated checks. I would change the Standard wake assumption only alongside the Antigravity pilot. I ruled out whole-inbox deduplication because acknowledging a partial batch changes the set even if no new mail arrived ([assessment](judgment.md#reject-or-defer)).

A fresh Claude Opus 5 review covered the full draft. It prompted the separate Codex comparison, the reachability condition on replay and a higher estimate for recording the selected executable. It also clarified the Antigravity decision, the Standard refusal and the history of the resume test.

**Limits.** This is a source review. Product behavior refers to the named commit, including the test expectations there. A published release, installer channel or registry snapshot is evidence about distribution, never a measurement of a member's machine. Versioned sources are linked in each chapter. Rolling guides are dated and marked where exact version behavior remains unknown. We did not run agents, builds or compatibility suites, inspect private installations or conversations, reproduce failures against live accounts, measure costs or failure rates, or verify changes beyond the baseline. Proposed acceptance tests have not been run.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/README.md#L23-L28
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L832-L849
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L12-L71
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L426-L437
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L557-L561
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L516-L554
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L149-L166
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L539-L581
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/.github/workflows/ci-suite.yml#L159-L193
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/.github/workflows/ci.yml#L4-L22
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/.github/workflows/ci-suite.yml#L237-L252
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/smoke/Dockerfile#L6-L40
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L905-L932
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/testing.md#L709-L729
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L289-L294
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L416-L421
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L462-L464
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1052
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1382
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L544-L560
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/restore_test.go#L61-L80
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1033-L1126
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L123-L142
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L324-L337
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L51-L54
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_integration_test.go#L20-L36
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp_integration_test.go#L66-L72
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L804-L824
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities_test.go#L59-L61
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L70-L79
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/accounts.go#L140-L149
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/accounts.go#L277-L289
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L958-L974
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L297-L314
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/store/coord_observer.go#L63-L85
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L159-L170
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L314-L350
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L31-L35
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1404
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1427-L1454
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L528-L556
[src-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L183-L224
[src-43]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L259-L269
[src-44]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/late_steer_test.go#L10-L40
