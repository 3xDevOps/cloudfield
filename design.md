# How a task becomes a running agent

[← Report and ranked recommendations](README.md)

Unless marked otherwise, all Cloudfield citations refer to [main, 768abba05e45192a0c3068239ab4c1ba1422ecd2](https://github.com/3xDevOps/cloudfield/tree/768abba05e45192a0c3068239ab4c1ba1422ecd2). A workspace pairs a repository with its base branch. A session is one run with its checkout and sandbox. A harness is the description of how Cloudfield drives a particular coding CLI. A subsession is another Cloudfield run with a fresh context and branch. An agent's internal subagent stays under that agent. See `docs/README.md` under Concepts, [`docs/teams.md:1222–1268`][src-1] and [`docs/enhanced-sessions.md:1282–1290`][src-2].

```text
person or parent session
           |
           v
  launch request + account + workspace + mode
           |
  scheduler resolves profile, available installation, model and effort
           |
           +-- Standard -------------------+-- terminal (PTY), hooks where supported
           |                               +-- Codex terminal on its app-server
           |
           +-- Enhanced -------------------+-- keeper runs native ACP server or adapter
           |                               |   host streams events and input requests
           +-- Background, eligible -------+   one task if Background
           |
           +-- Background, other ------------- headless command on primary PTY

  alongside the agent
      coordination service <---- inbox, receipts, reports, child results
      session history      <---- terminal output or ACP items
      vendor storage       <---- agent's own conversation and resume handle
```

**Trace the fork.** The scheduler resolves an administrator definition before a member definition before a shipped profile. An override can drop status assets and update behavior. The command builder chooses the actual protocol. A pseudo-terminal (PTY) carries the agent’s terminal input and output. The Agent Client Protocol (ACP) carries structured messages. The driver interface already separates start, resume, stop, activity and delivery. A second general adapter interface would need to solve a more specific problem than launching a process. See [`internal/scheduler/scheduler.go:1411–1463`][src-3], [`internal/scheduler/launch.go:1010–1054`][src-4], [`internal/scheduler/driver.go:12–71`][src-5], [`internal/scheduler/acp_driver.go:69–76`][src-6] and [the runtime trace](runtime.md).

**Three different decisions.** What setup recommends, what an omitted mode launches and how a Background job runs can differ. Setup uses a profile preference. A `cfd session` launch without a mode selects Enhanced when installed. Background also consults the setup preference and installation. For example, installing the Claude adapter can change the second choice while leaving Background on `claude -p`. Installing the Codex adapter can change both. Compare [`internal/harness/capabilities.go:31–38`][src-7], [`internal/harness/harness.go:486–494`][src-8], [`565–571`][src-9], [`internal/scheduler/environment.go:958–974`][src-10], [`internal/scheduler/scheduler.go:1380–1404`][src-11] and [`docs/harnesses.md:832–849`][src-12].

**Three different receipts.** A peer can have durable mail before its agent has been woken. A wake can start a turn without the agent acknowledging the inbox. Acknowledgement retires a batch without establishing that the requested work succeeded. Track each separately. A retry of a send with the same inputs and key recovers the original receipt. A follow-up inbox read with the token acknowledges a frozen batch. A report carries the outcome. See [`docs/coordination.md:314–350`][src-13], `docs/coordination.md` under Report an outcome and [`docs/harnesses.md:1339–1345`][src-14].

**Three different kinds of recovery.** Reattaching to a live process, reopening a vendor conversation and displaying old transcript entries have different guarantees. For Enhanced, the keeper can preserve work through a server restart. A fresh adapter may need to resume by ID or load and replay. Cloudfield suppresses duplicate replay. A restore error can require an explicit decision to start fresh. A user reading an old answer in the dashboard cannot infer that the model still has it. See [`internal/scheduler/acp_driver.go:69–76`][src-6], [`internal/acphost/session.go:541–570`][src-15], [`internal/acphost/conn.go:365–377`][src-16] and [`docs/enhanced-sessions.md:1049–1126`][src-17], [`1274–1278`][src-18].

## Why protocol version matters

Cloudfield uses the [Go ACP SDK v0.13.5](https://github.com/coder/acp-go-sdk/blob/v0.13.5/constants_gen.go#L6) pinned in [`go.mod:12`][src-19]. Its host requests the SDK protocol version and rejects a mismatch. The fixture shows v1. The host parses a prompt reply for its stop reason and usage, then the foreground turn path emits an end item and can start the next queued turn. There are separate paths for autonomous work. See [`internal/acphost/acpmock/fixtures/claude.json:3`][src-20], [`internal/acphost/conn.go:307–337`][src-21], [`398–418`][src-22], [`internal/acphost/turn.go:557–628`][src-23] and [`internal/acphost/background.go:535`][src-24].

[ACP v1](https://agentclientprotocol.com/protocol/v1/prompt-turn) keeps a prompt pending through the turn. In the [v2 preview migration guide](https://agentclientprotocol.com/protocol/v2/migration) a successful reply identifies the inserted message. Foreground completion comes later via a state update. Restoration changes too. The v1 load operation disappears and the v2 session capability requires resume. The preview recommends supporting both versions by negotiation. Checked 12 December 2026. This is a specification comparison, with no assumption about which installed adapters offer v2.

**Failure to guard against.** Simply relaxing the version check could let a future host mark a task finished on insertion, release queued work and miss a later error. The existing version check protects against this mismatch. Before requesting v2, replay the following synthetic sequence against a separate decoder. Keep the existing v1 path and reject unsupported versions.

| Input in a proposed test | Invariant |
| --- | --- |
| Prompt response with message ID, then an interruption of the connection | Record insertion once. Keep completion unknown until recovery supplies evidence. |
| Running, request for input, running, idle with an error | Show the wait, then resume. Emit one failed turn. Never mark a Background job successful at insertion. |
| Reconnect with the same message present | Reconcile history. No second submission or double charging of usage. |
| A v1-only peer answers initialize | Retain today's v1 completion and restore behavior. |

This test would establish a boundary for a future migration. It would leave the terminal, the Codex app-server and custom headless commands alone.

## Which Codex ran?

Consider an Enhanced launch on a new member installation. The following values answer different questions. None establishes the executable on a particular machine.

| Question | Evidence at the review cutoff |
| --- | --- |
| What does Cloudfield ask npm to install? | The CLI package without a version and, when requested, adapter 2.13.0. See [`internal/harness/harness.go:593–598`][src-25] and [`internal/harness/acp.go:52–54`][src-26], [`164–169`][src-27], [`181–182`][src-28]. |
| What does that adapter depend on? | [codex-acp 2.13.0](https://registry.npmjs.org/@agentclientprotocol/codex-acp/2.13.0) declares `@openai/codex` at `^0.172.0`. The profile compares against 0.172.0. The separate built-in Assistant pins its CLI dependency directly ([`internal/scheduler/assistant_container.go:483–491`][src-29]). |
| What can the adapter be told to execute? | An explicit `CODEX_PATH` wins. Otherwise an eligible installation on the session path can beat the bundled copy. The version test is in [`internal/harness/acp.go:114–142`][src-30]. See also [`docs/harnesses.md:316–340`][src-31]. |
| What does the real-agent test image install? | Codex 0.173.0 plus the snapshot adapter. The smoke image separately resolves an unversioned CLI ([`images/agents/Dockerfile:9–26`][src-32], [`images/smoke/Dockerfile:28–40`][src-33]). |
| What did the public registry offer? | On 12 December 2026 the npm latest endpoints returned [CLI 0.177.3](https://registry.npmjs.org/@openai/codex/0.177.3) and [adapter 2.14.0](https://registry.npmjs.org/@agentclientprotocol/codex-acp/2.14.0), the latter declaring `^0.176.0`. These are independent observations, with no compatibility claim for the pair. |

**The comparison runs in two directions.** [npm’s caret rules](https://github.com/npm/node-semver#caret-ranges-123-025-004) limit `^0.172.0` to stable versions from 0.172.0 up to but excluding 0.173.0. The bump script chooses the newest version in that range for the profile, then independently selects npm latest for the test image ([`scripts/bump-agent-pins.sh:51–60`][src-34]). The wrapper uses the profile value as a minimum. Consequently the image’s 0.173.0 can be selected outside the range. The same issue arises comparing 0.177.3 with the 2.14.0 adapter’s `^0.176.0`. A package dependency constrains what npm installs. It does not establish what the adapter can drive through an override. No image was executed here.

A support report needs the launch route and the component each observed version describes. The ACP handshake exposes optional peer information ([`internal/acphost/conn.go:324–337`][src-35]). The timeline can show an update for a later launch ([`docs/harnesses.md:740–766`][src-36]). Neither alone proves which inner CLI ran. Record unknown when the process did not establish that fact.

## Delegating at a particular effort

A person can ask for a model and effort with `cfd session --agent codex --model <model> --effort high "<task>"`. The effort still depends on model support ([`docs/harnesses.md:1081–1113`][src-37]). A parent can name the agent, model, mode and account when starting a subsession. Its request has no effort field. Dispatch carries the model and parent permission tier into launch options. Writing “high effort” in the task cannot certify that the requested model setting took effect. See [`internal/protocol/children.go:96–105`][src-38], [`internal/children/agent.go:163–176`][src-39], [`224–230`][src-40] and [`internal/children/dispatch.go:578–636`][src-41].

This is one concrete gap worth fixing independently of agent protocols. A meaningful test would queue a child behind a busy slot, restart the mock scheduler, then check that the original setting reaches the agent. A retry using the same idempotency key with a different effort must conflict. An old request with an omitted field must keep its original hash.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L1222-L1268
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1282-L1290
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1411-L1463
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1010-L1054
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L12-L71
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L69-L76
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L31-L38
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L486-L494
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L565-L571
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L958-L974
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1404
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L832-L849
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L314-L350
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1339-L1345
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L541-L570
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L365-L377
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1049-L1126
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1274-L1278
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/go.mod#L12
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/acpmock/fixtures/claude.json#L3
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L307-L337
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L398-L418
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L557-L628
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/background.go#L535
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L593-L598
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L52-L54
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L164-L169
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L181-L182
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/assistant_container.go#L483-L491
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L114-L142
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L316-L340
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/agents/Dockerfile#L9-L26
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/smoke/Dockerfile#L28-L40
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/scripts/bump-agent-pins.sh#L51-L60
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L324-L337
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L740-L766
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1081-L1113
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/protocol/children.go#L96-L105
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/agent.go#L163-L176
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/agent.go#L224-L230
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/dispatch.go#L578-L636
