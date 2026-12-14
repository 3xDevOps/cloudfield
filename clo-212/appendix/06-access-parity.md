# CLO-212 · Access parity: what a member can do in Cloudfield that the Assistant cannot

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

Paths are repository-relative. In the tables, handler paths drop the leading `internal/`. "Not found" means I searched and the code has nothing. This file builds on 04-assistant-today.md §3 and 05-connectors-autonomy-team.md and does not repeat them.

**Method.** I did not count by hand.

- **Member methods.** I compiled a throwaway test into `internal/sshd` through `go test -overlay`, so the repository was not modified. It printed every key of `methodHandlers` (`internal/sshd/control.go:349-361`), the one control-channel registry. The CLI, the dashboard (`POST /api/v1/{method}`, `internal/webgate/gateway.go:100`, which passes any method through to `dispatch`), connectors and the Assistant all call through it (`internal/sshd/local.go:66-83`).
- **Assistant reach.** I parsed the `tiers` map (`internal/assistant/tools/tools.go:42-112`) and `connectorMethodScopes` (`internal/sshd/connector_scope.go:40-104`).
- **Tool reach.** A second overlay test printed `ops.Ops` (`internal/ops/ops.go:405`) with each op's Scope, Tier and declared methods.
- **Permissions.** For each handler, I took the capability from its `registerGuarded`/`registerMemory`/`registerDevelopment` line. For an unguarded `registerMethod` handler, I took it from the checks in its body (`requireSuperAdmin`, `requireIn`, `memberOnly`, `hostChange`, and so on). I read every deliberate Assistant refusal: `git grep 'fromAssistant(ctx)'` lists 17 call sites.

The raw lists behind the counts (method names, ops, tiers) are not part of this report; rerun the overlay test to regenerate them.

## 1. Counts

| Measure | Count | Source |
|---|---|---|
| Member control-channel methods registered | **323** | `methodHandlers` dump; `registerMethod` `control.go:353` |
| ... by registration capability | 126 checked in the handler (`registerMethod`), 72 View, 54 Steer, 32 Launch, 15 Push, 9 WorkspaceAdmin, 8 Kill, 5 CreateWorkspace, 1 Handoff, 1 Protect | registration lines |
| Methods on the Assistant's tool socket (`tiers`) | **66** = 61 member methods + 5 Assistant-only (`assistant.docs`, `assistant.view_context`, `assistant.preferences`, `assistant.remember`, `assistant.forget`) | `tools.go:42-112`; the 5 are answered in `tools.go:389-392` and `internal/assistant/preference.go:60-75` |
| ... of the 61 member methods: read / reversible / confirmed | **35 / 4 / 22** | `tiers` |
| ... of all 66: read / reversible / confirmed | 38 / 5 / 23 | `tiers` |
| Assistant tools (ops with a Tier) | 40, calling 65 of the 66 methods | ops dump |
| Member method in `tiers` that no Assistant tool calls | 1: `coord.messages.list` (the model has no tool for it) | ops dump vs `tools.go:69` |
| Methods a connector may call (`connectorMethodScopes`) | **63**: 35 read, 20 write, 6 control, 2 write-or-control | `connector_scope.go:40-104` |
| ... actually called by a connector tool (35 tools) | 57 | ops dump |
| ... listed but called by no tool | 6: `coord.messages.list`, `launch.waiting.list`, `launch.waiting.cancel`, `run.wait.cancel`, `run.wake`, `workspace.get` | ops dump |
| Connector-reachable through a tool but not the Assistant | 2: `run.review` (`aether_mark_reviewed`) and `assistant.ask` (the connector's own door, not applicable) | ops dump |
| **Member methods the Assistant cannot reach** | **262 of 323** | the method dump |
| ... recommended OPEN ON A CARD | 87 | section 2 |
| ... recommended OPEN AS READ | 79 | section 2 |
| ... recommended KEEP PERSON-ONLY | 58 | section 2 |
| ... NOT APPLICABLE | 34 | section 2 |
| ... already covered by an Assistant-only method (`preference.*`) | 4 | section 2, group 11 |

Not counted above: the SSH subsystems the dashboard and CLI use besides the control channel. They are `aether-attach` (interactive terminal), `aether-acp` (live Enhanced stream, where control leases are held), `aether-events`, `aether-sync`, `aether-terminal`, `aether-dev-browser`, `aether-dev-artifact` (picture bytes) and `aether-run-ssh` (`internal/protocol/protocol.go:19-28`, `acp.go:7`, `development_stream.go:12-13`, `run_ssh.go:9`). The Assistant has none of them. It does not need the interactive ones. Picture bytes are the one that matters (section 3).

**The boundary is `tiers`, not the tool list.**
- The socket refuses any method missing from `tiers` with `method not found` (`tools.go:238-244`).
- The ops layer additionally refuses a method its op did not declare (`ops.go:424-428`).
- The tool socket is mounted into the Assistant's container (`internal/scheduler/assistant_container.go:218, 264`). So any method in `tiers` is reachable to code in that container, with or without a tool.

### Reachable, but narrower than the member

| Method | What the Assistant cannot do with it | Source |
|---|---|---|
| `run.launch` | Set `permission_prompts` or `branch`. Neither surface can set `effort`, `limits`, `login` or `cached_base`, which `RunLaunchParams` takes | `internal/ops/write.go:114`; `internal/protocol/wire.go:648-709` vs `write.go:39-60`; refusal of `permission_prompts` from the Assistant `sshd/handlers.go:211`, `auto_allow.go:34-37` |
| `run.launch` `wait` | Ignored for the Assistant | `sshd/handlers.go:248` |
| `run.input.respond` | Pass `always` or `digest` | `ops/write.go:141` |
| `question.answer` | Answer at all unless the member uses grants; never an `in_person` question; per #2703 (draft) no picture, group or version > 1 question | `tools.go:301-317`, `sshd/question_answer.go:159-164`; 04 §6 |
| `run.inject`, `run.room.post`, `run.mode.switch` | Name a control lease | `tools.go:337-349`, `sshd/local.go:47-55` |
| `watch.create` | Any `source` but `assistant` | `sshd/watch.go:29-35`, `tools.go:319-334` |
| `server.info` | Its version reaches the model only through `aether_launch_options` | `ops/launch.go:319` |
| `run.list`, `run.get` | Owner, controller and launched-by are on the wire but dropped from op rows | 05 §3c (`ops/read.go:169-182`, `protocol/wire.go:18-20, 62, 128-134`) |
| `coord.messages.list` | In `tiers` with no tool | ops dump |

## 2. The full diff: every member method the Assistant cannot reach

Columns:
- **Who by hand:** the role a person needs. "collaborator+ with Steer" means the session's owner, or a collaborator or admin on others' sessions unless they are protected or the workspace sets `steer_others=admins_only` (`internal/permissions/permissions.go:221-240`, as in 05 §3b).
- **Connector:** whether an inbound connector reaches the method through a tool.
- **Why:** "never added to `tiers`" means no refusal exists; the method was simply not listed (`tools.go:42-112`).

Pull requests and CI have no row because all four `run.pr.*` methods are reachable (`tools.go:74-75, 97-98`). Their gaps are outside the product (section 3).

### 1. Sessions: lifecycle and steering

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `launch.waiting.cancel` | `sshd/launch_wait.go:213` | own launches; super admin all | scope `write` listed, no tool calls it | never added to `tiers`; connector scope `write` listed (`connector_scope.go:79`) but no op calls it | **OPEN ON A CARD**. Cancel a launch the Assistant itself queued. |
| `launch.waiting.list` | `sshd/launch_wait.go:170` | own launches; super admin all | scope `read` listed, no tool calls it | never added to `tiers`; connector scope `read` listed (`connector_scope.go:75`) but no op calls it | **OPEN AS READ**. Launches waiting for room; a waiting launch from `aether_launch_session` cannot be seen afterwards. |
| `run.adopt` | `sshd/run_adopt.go:22` | the session's owner, in person | no | deliberate refusal: "only the session's owner adopts it, in person" (`run_adopt.go:18-26`): adopting brings a handed-off session under the member's grants | **KEEP PERSON-ONLY**. Widens what the Assistant's own grants reach. |
| `run.auto_allow.set` | `sshd/auto_allow.go:282` | collaborator+ with Steer | no | deliberate refusal: "the assistant cannot turn Always allow on; a person does, on the permission card" (`auto_allow.go:28-37`) | **KEEP PERSON-ONLY**. Always allow answers for a person (CLAUDE.md security-pass class). Turning it OFF could be opened on a card later; ON stays person-only. |
| `run.conversation` | `sshd/handlers.go:707` | collaborator+ with Steer | no | never added to `tiers` | **OPEN ON A CARD**. Retry or replace a live session's lost conversation; no sandbox change. |
| `run.delete` | `sshd/handlers.go:635` | collaborator+ with Kill | no | never added to `tiers` | **OPEN ON A CARD**. Irreversible: deletes checkout, transcripts and record (`scheduler/steer.go:430-433`). Add to the grant `restricted` list so no rule or auto-approval passes it. |
| `run.held` | `sshd/held.go:21` | any member who reaches the run | no | never added to `tiers` | **OPEN AS READ**. What held a session's VM back for CPU/memory (`protocol/held.go:3-5`). |
| `run.interrupt` | `sshd/interrupt.go:16` | collaborator+ with Steer | no | never added to `tiers` | **OPEN ON A CARD**. Lease-free stop of the current turn (`protocol` comment: "for a caller with no ACP stream"), the right shape for the Assistant. |
| `run.option.set` | `sshd/option_set.go:18` | collaborator+ with Steer | no | never added to `tiers` | **OPEN ON A CARD**. Lease-free model/effort change of an Enhanced session; refused while another member holds control (`option_set.go:51`). |
| `run.patch` | `sshd/gateway.go:35` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. Checkout diff against its fork point; `aether_session_changes` covers most of it via `run.git.diff`. |
| `run.pull` | `sshd/handlers.go:1187` | any member who reaches the run | no | never added to `tiers` | **NOT APPLICABLE**. Returns the branch for `cloudfield pull` to fetch onto the person's own computer. |
| `run.release` | `sshd/handlers.go:631` | collaborator+ with Kill | no | never added to `tiers` | **OPEN ON A CARD**. Frees a sandbox now and keeps the session open (`scheduler/release.go:19`); useful for disk relief. |
| `run.republish` | `sshd/run_republish.go:22` | collaborator+ with Kill on the session, in person | no | deliberate refusal: "a person publishes a session's branches again, in person" (`run_republish.go:18-26`); no reason beyond "in person" is written | **OPEN ON A CARD**. Same action the hourly retry takes; nothing about it changes the Assistant's limits. Reversing the refusal needs the owner's yes. |
| `run.seen` | `sshd/handlers.go:663` | any member who reaches it | no | never added to `tiers` | **NOT APPLICABLE**. Records that the person opened a session (clears `finish_unopened`); an Assistant read must not clear the person's unseen marks. |
| `run.subscription.list` | `sshd/subscription_switch.go:17` | collaborator+ with Steer | no | never added to `tiers` | **OPEN AS READ**. Which accounts a session could switch to. |
| `run.subscription.switch` | `sshd/subscription_switch.go:38` | collaborator+ with Steer | no | deliberate refusal: "switch subscriptions from the session menu" (`subscription_switch.go:43-45`) | **OPEN ON A CARD**. Choosing among accounts the member may use is already on the launch card (`account_member_id`); the switch is the same choice later. |
| `run.wait.cancel` | `sshd/run_wait.go:177` | collaborator+ with Steer | scope `write` listed, no tool calls it | never added to `tiers`; connector scope `write` listed (`connector_scope.go:85`) but no op calls it | **OPEN ON A CARD**. Ends a session's `wait --until`; a person-style message already cancels waits, so a card is enough. |
| `run.wake` | `sshd/resume.go:237` | collaborator+ with Steer | scope `write` listed, no tool calls it | never added to `tiers`; connector scope `write` listed (`connector_scope.go:87`) but no op calls it | **OPEN ON A CARD**. Same effect as `aether_resume_session` on a sleeping session; reversible tier fits like `run.pause`. |

### 2. Sessions: live agent controls that need a control lease

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `presence.typing` | `sshd/approval.go:42` | collaborator+ with Steer | no | never added to `tiers` | **NOT APPLICABLE**. A person's typing indicator. |
| `run.acp.cancel` | `sshd/acp_rpc.go:61` | collaborator+ with Steer | no | needs the caller's ACP control lease (`protocol/acp_rpc.go:5-6`); the Assistant holds none (`local.go:47-55`) | **NOT APPLICABLE**. Lease-free equivalent is `run.interrupt` (row in group 1). |
| `run.acp.set_option` | `sshd/acp_rpc.go:78` | collaborator+ with Steer | no | needs the caller's ACP control lease (`protocol/acp_rpc.go:5-6`); the Assistant holds none (`local.go:47-55`) | **NOT APPLICABLE**. Lease-free equivalent is `run.option.set` (row in group 1). |
| `run.input.answer` | `sshd/acp_rpc.go:30` | collaborator+ with Steer | no | needs the caller's ACP control lease (`protocol/acp_rpc.go:5-6`); the Assistant holds none (`local.go:47-55`) | **NOT APPLICABLE**. Lease-free equivalent `run.input.respond` is reachable (`aether_decide_approval`). |
| `run.room.decide` | `sshd/collaboration.go:381` | collaborator+ with Steer | no | approve/deny a teammate's held message as the session's controller; passes `control_session_id`/`control_generation` (`collaboration.go:381-410`) | **NOT APPLICABLE**. Moderation belongs to whoever holds control; the Assistant never does. |

### 3. Questions, Needs you and review

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `question.dismiss` | `sshd/question_answer.go:299` | collaborator+ with Steer | no | never added to `tiers` | **OPEN ON A CARD**. Closes an open question of an ended session (`question_answer.go:297-299`). |
| `question.history` | `sshd/question_history.go:28` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. Closed questions and who answered them, with version history after CLO-177. |
| `run.review` | `sshd/handlers.go:853` | collaborator+ with Kill | yes: `aether_mark_reviewed` (write) | never added to `tiers`; connector reaches it through `aether_mark_reviewed` (scope `write`) | **OPEN ON A CARD**. Accept / later / not-yet on a reported success. The connector has it; the Assistant does not. |
| `run.side.ask` | `sshd/side_question.go:41` | collaborator+ with Steer | no | never added to `tiers` | **OPEN ON A CARD**. Side question answered from a session's conversation without adding to it; spends the session's account, so a card (or reversible tier). |
| `run.side.list` | `sshd/side_question.go:160` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ** |

### 4. Changes, files, git and evidence

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `files.diff` | `sshd/files.go:443` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. The Assistant can see a session's diff (`run.git.diff`) but cannot open one file whole, list or search a checkout or the workspace base. |
| `files.download` | `sshd/files.go:125` | any member who reaches it | no | never added to `tiers` | **NOT APPLICABLE**. Raw bytes up to 64 MiB for a device (`files.go:125-136`); `files.read` covers what a model reads. |
| `files.find` | `sshd/files.go:140` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. The Assistant can see a session's diff (`run.git.diff`) but cannot open one file whole, list or search a checkout or the workspace base. |
| `files.read` | `sshd/files.go:105` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. The Assistant can see a session's diff (`run.git.diff`) but cannot open one file whole, list or search a checkout or the workspace base. |
| `files.remove` | `sshd/files.go:313` | collaborator+ with Steer on the run (Push for a workspace base) | no | never added to `tiers` | **OPEN ON A CARD**. Edits a session checkout or workspace base under `Push`/`Steer` (`changeFiles`, `files.go:256-330`). Every edit on a card; never a rule. |
| `files.rename` | `sshd/files.go:293` | collaborator+ with Steer on the run (Push for a workspace base) | no | never added to `tiers` | **OPEN ON A CARD**. Edits a session checkout or workspace base under `Push`/`Steer` (`changeFiles`, `files.go:256-330`). Every edit on a card; never a rule. |
| `files.search` | `sshd/files.go:159` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. The Assistant can see a session's diff (`run.git.diff`) but cannot open one file whole, list or search a checkout or the workspace base. |
| `files.tree` | `sshd/files.go:64` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. The Assistant can see a session's diff (`run.git.diff`) but cannot open one file whole, list or search a checkout or the workspace base. |
| `files.upload` | `sshd/files.go:278` | collaborator+ with Steer on the run (Push for a workspace base) | no | never added to `tiers` | **OPEN ON A CARD**. Edits a session checkout or workspace base under `Push`/`Steer` (`changeFiles`, `files.go:256-330`). Every edit on a card; never a rule. |
| `files.write` | `sshd/files.go:256` | collaborator+ with Steer on the run (Push for a workspace base) | no | never added to `tiers` | **OPEN ON A CARD**. Edits a session checkout or workspace base under `Push`/`Steer` (`changeFiles`, `files.go:256-330`). Every edit on a card; never a rule. |
| `run.evidence.get` | `sshd/collaboration.go:500` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. `aether_session_changes` returns packet notes only (`run.evidence.list`); the packet, its patch and transcript are unreadable. |
| `run.evidence.patch` | `sshd/collaboration.go:519` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. `aether_session_changes` returns packet notes only (`run.evidence.list`); the packet, its patch and transcript are unreadable. |
| `run.evidence.transcript` | `sshd/collaboration.go:545` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. `aether_session_changes` returns packet notes only (`run.evidence.list`); the packet, its patch and transcript are unreadable. |
| `run.git.commit` | `sshd/runrepo.go:274` | collaborator+ (Push) | no | never added to `tiers` | **OPEN ON A CARD**. Commit and push a session's checkout as the session's account, like `run.pr.create` already does. |
| `run.git.push` | `sshd/runrepo.go:287` | collaborator+ (Push) | no | never added to `tiers` | **OPEN ON A CARD**. Commit and push a session's checkout as the session's account, like `run.pr.create` already does. |
| `run.git.status` | `sshd/runrepo.go:213` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ** |

### 5. Development terminals, browser, captures and ports

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `dev.artifact.delete` | `sshd/development.go:58` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD** |
| `dev.artifact.get` | `sshd/development.go:57` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Capture metadata; picture bytes are served only over HTTP (`webgate/gateway.go:112`) and the dev-artifact subsystem, so a picture read needs a new image-returning op. |
| `dev.artifact.list` | `sshd/development.go:56` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Capture metadata; picture bytes are served only over HTTP (`webgate/gateway.go:112`) and the dev-artifact subsystem, so a picture read needs a new image-returning op. |
| `dev.artifact.retain` | `sshd/development.go:59` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD** |
| `dev.browser.action` | `sshd/development.go:45` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Browser mutations are fenced by the `dev.control` lease; a person principal "may take over from anyone" (`engineering/dashboard-frontend.md:7052-7056`). Open only with an Assistant principal that, like an agent, never takes a lease a person holds. |
| `dev.browser.close` | `sshd/development.go:52` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Browser mutations are fenced by the `dev.control` lease; a person principal "may take over from anyone" (`engineering/dashboard-frontend.md:7052-7056`). Open only with an Assistant principal that, like an agent, never takes a lease a person holds. |
| `dev.browser.console` | `sshd/development.go:49` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Look at a session's preview browser; screenshot needs image tool results. |
| `dev.browser.inspect` | `sshd/development.go:44` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Look at a session's preview browser; screenshot needs image tool results. |
| `dev.browser.navigate` | `sshd/development.go:42` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Browser mutations are fenced by the `dev.control` lease; a person principal "may take over from anyone" (`engineering/dashboard-frontend.md:7052-7056`). Open only with an Assistant principal that, like an agent, never takes a lease a person holds. |
| `dev.browser.network` | `sshd/development.go:50` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Look at a session's preview browser; screenshot needs image tool results. |
| `dev.browser.open` | `sshd/development.go:40` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Browser mutations are fenced by the `dev.control` lease; a person principal "may take over from anyone" (`engineering/dashboard-frontend.md:7052-7056`). Open only with an Assistant principal that, like an agent, never takes a lease a person holds. |
| `dev.browser.pages` | `sshd/development.go:41` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Look at a session's preview browser; screenshot needs image tool results. |
| `dev.browser.reset` | `sshd/development.go:51` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Browser mutations are fenced by the `dev.control` lease; a person principal "may take over from anyone" (`engineering/dashboard-frontend.md:7052-7056`). Open only with an Assistant principal that, like an agent, never takes a lease a person holds. |
| `dev.browser.screenshot` | `sshd/development.go:46` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Look at a session's preview browser; screenshot needs image tool results. |
| `dev.browser.snapshot` | `sshd/development.go:43` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Look at a session's preview browser; screenshot needs image tool results. |
| `dev.browser.status` | `sshd/development.go:39` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Look at a session's preview browser; screenshot needs image tool results. |
| `dev.browser.viewport` | `sshd/development.go:47` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Browser mutations are fenced by the `dev.control` lease; a person principal "may take over from anyone" (`engineering/dashboard-frontend.md:7052-7056`). Open only with an Assistant principal that, like an agent, never takes a lease a person holds. |
| `dev.browser.wait` | `sshd/development.go:48` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Browser mutations are fenced by the `dev.control` lease; a person principal "may take over from anyone" (`engineering/dashboard-frontend.md:7052-7056`). Open only with an Assistant principal that, like an agent, never takes a lease a person holds. |
| `dev.control.acquire` | `sshd/development.go:54` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **NOT APPLICABLE**. Not as a person: see the browser row. Needs a new non-person principal first. |
| `dev.control.release` | `sshd/development.go:55` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **NOT APPLICABLE**. Not as a person: see the browser row. Needs a new non-person principal first. |
| `dev.control.status` | `sshd/development.go:53` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ** |
| `dev.port.list` | `sshd/development.go:60` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Forwarding itself is `cloudfield forward` on the person's computer: not applicable. |
| `dev.terminal.input` | `sshd/development.go:35` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Type into a session's terminal; card shows the exact input. |
| `dev.terminal.list` | `sshd/development.go:30` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Read a session's dev terminals. Steer-gated today, so reads need the member's Steer. |
| `dev.terminal.output` | `sshd/development.go:32` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Read a session's dev terminals. Steer-gated today, so reads need the member's Steer. |
| `dev.terminal.resize` | `sshd/development.go:36` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Type into a session's terminal; card shows the exact input. |
| `dev.terminal.screen` | `sshd/development.go:33` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Read a session's dev terminals. Steer-gated today, so reads need the member's Steer. |
| `dev.terminal.screenshot` | `sshd/development.go:34` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Read a session's dev terminals. Steer-gated today, so reads need the member's Steer. |
| `dev.terminal.start` | `sshd/development.go:31` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Type into a session's terminal; card shows the exact input. |
| `dev.terminal.stop` | `sshd/development.go:38` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN ON A CARD**. Type into a session's terminal; card shows the exact input. |
| `dev.terminal.wait` | `sshd/development.go:37` | collaborator+ with Steer | no | never added to `tiers`; served by the development service as a `PrincipalMember` (`development.go:110-145`) | **OPEN AS READ**. Read a session's dev terminals. Steer-gated today, so reads need the member's Steer. |

### 6. Subsessions

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `child.settings` | `sshd/children.go:42` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Member's own subsession default; read part is a read. |
| `run.children.allow` | `sshd/children.go:72` | any member who reaches it | no | never added to `tiers` | **OPEN ON A CARD**. Set one session's subsession switch. Starting a subsession (`child.start`) is a session-socket tool only (`internal/mcpbridge/children.go`); no member method starts one. |

### 7. Coordination rooms

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `run.room.resolve` | `sshd/collaboration.go:417` | any member who reaches it | no | never added to `tiers` | **OPEN ON A CARD** |
| `run.room.status` | `sshd/collaboration.go:261` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ** |
| `run.room.take_back` | `sshd/collaboration.go:440` | any member who reaches it | no | never added to `tiers` | **OPEN ON A CARD**. Withdraw a message the member posted while it still waits for the agent (`protocol/sandbox.go:154-156`); lets the Assistant undo its own `run.room.post`. |
| `sync.conflict` | `sshd/sync.go:547` | collaborator+ with Steer | no | never added to `tiers` | **NOT APPLICABLE**. Sync-bridge notification between two members' file syncs. |

### 8. Notifications, push and Slack

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `notify.prefs.get` | `sshd/watch.go:53` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ** |
| `notify.prefs.set` | `sshd/watch.go:56` | any member who reaches it | no | never added to `tiers` | **OPEN ON A CARD**. Push level, quiet hours. |
| `push.active` | `sshd/push.go:120` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. A browser's own subscription and presence. |
| `push.status` | `sshd/push.go:58` | any member, own | no | never added to `tiers` | **OPEN AS READ** |
| `push.subscribe` | `sshd/push.go:78` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. A browser's own subscription and presence. |
| `push.test` | `sshd/push.go:97` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Lets the Assistant check "is my phone getting pushes?"; shows the push service's own error. |
| `push.unsubscribe` | `sshd/push.go:93` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. A browser's own subscription and presence. |
| `slack.link` | `sshd/slack.go:73` | any member, own; not an edge-signed-in connector | no | never added to `tiers` | **NOT APPLICABLE**. One-use code the person DMs to the bot from their own Slack, bound to their edge device (`protocol` comment). |
| `slack.status` | `sshd/slack.go:62` | any member, own | no | never added to `tiers` | **OPEN AS READ** |
| `slack.unlink` | `sshd/slack.go:91` | any member, own | no | never added to `tiers` | **OPEN ON A CARD** |

### 9. Templates and schedules

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `schedule.delete` | `sshd/template.go:242` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. A schedule launches on cron without a further card: put `schedule.save` on the grant `restricted` list and say so on the card. |
| `schedule.list` | `sshd/template.go:186` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ** |
| `schedule.save` | `sshd/template.go:210` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. A schedule launches on cron without a further card: put `schedule.save` on the grant `restricted` list and say so on the card. |
| `template.delete` | `sshd/template.go:114` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD**. Workspace admin only by hand (`template.go:75,114`). |
| `template.save` | `sshd/template.go:75` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD**. Workspace admin only by hand (`template.go:75,114`). |

### 10. Team memory and knowledge

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `knowledge.activate` | `sshd/memory.go:53` | collaborator+ (Push) | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN ON A CARD**. Directives reach every new session's brief, like a pin: put write/activate on the `restricted` list. |
| `knowledge.context` | `sshd/memory.go:59` | any member who reaches it | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN AS READ**. Typed knowledge (rules, directives) layer. |
| `knowledge.delivery` | `sshd/memory.go:60` | any member who reaches it | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN AS READ**. Typed knowledge (rules, directives) layer. |
| `knowledge.invalidate` | `sshd/memory.go:55` | collaborator+ (Push) | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN ON A CARD**. Directives reach every new session's brief, like a pin: put write/activate on the `restricted` list. |
| `knowledge.list` | `sshd/memory.go:48` | any member who reaches it | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN AS READ**. Typed knowledge (rules, directives) layer. |
| `knowledge.propose` | `sshd/memory.go:52` | collaborator+ (Push) | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN ON A CARD**. Directives reach every new session's brief, like a pin: put write/activate on the `restricted` list. |
| `knowledge.restore` | `sshd/memory.go:56` | collaborator+ (Push) | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN ON A CARD**. Directives reach every new session's brief, like a pin: put write/activate on the `restricted` list. |
| `knowledge.search` | `sshd/memory.go:49` | any member who reaches it | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN AS READ**. Typed knowledge (rules, directives) layer. |
| `knowledge.show` | `sshd/memory.go:50` | any member who reaches it | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN AS READ**. Typed knowledge (rules, directives) layer. |
| `knowledge.supersede` | `sshd/memory.go:54` | collaborator+ (Push) | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN ON A CARD**. Directives reach every new session's brief, like a pin: put write/activate on the `restricted` list. |
| `knowledge.write` | `sshd/memory.go:51` | collaborator+ (Push) | no | never added to `tiers`; also no connector (`memory.go:47`) | **OPEN ON A CARD**. Directives reach every new session's brief, like a pin: put write/activate on the `restricted` list. |
| `memory.brief` | `sshd/memory.go:98` | any reader for own brief; workspace owner for another member's | no | never added to `tiers` | **OPEN AS READ**. The brief a new session would get; another member's brief needs workspace admin (`memory.go:98`). |
| `memory.rm` | `sshd/memory.go:45` | collaborator+ (Push) | no | never added to `tiers` | **OPEN ON A CARD**. The Assistant can add and pin but not remove a note. |

### 11. Private preferences and launch defaults

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `preference.add` | `sshd/preference.go:29` | any member who reaches it | no | served to the Assistant through its own methods `assistant.preferences`/`remember`/`forget`, handled in `internal/assistant/preference.go:60-75` | **COVERED**. No change needed. |
| `preference.delete` | `sshd/preference.go:47` | any member who reaches it | no | served to the Assistant through its own methods `assistant.preferences`/`remember`/`forget`, handled in `internal/assistant/preference.go:60-75` | **COVERED**. No change needed. |
| `preference.list` | `sshd/preference.go:26` | any member who reaches it | no | served to the Assistant through its own methods `assistant.preferences`/`remember`/`forget`, handled in `internal/assistant/preference.go:60-75` | **COVERED**. No change needed. |
| `preference.update` | `sshd/preference.go:38` | any member who reaches it | no | served to the Assistant through its own methods `assistant.preferences`/`remember`/`forget`, handled in `internal/assistant/preference.go:60-75` | **COVERED**. No change needed. |

### 12. The member's environment and agent configuration

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `agent.install` | `sshd/agent.go:283` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. Installs or defines an agent in the member's own environment. |
| `agent.register` | `sshd/agent.go:35` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Installs or defines an agent in the member's own environment. |
| `agent.remove` | `sshd/agent.go:313` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. Installs or defines an agent in the member's own environment. |
| `config.import` | `sshd/config.go:330` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. Skills, hooks and MCP servers every session of the member reads: on `restricted`. |
| `config.read` | `sshd/config.go:276` | collaborator+ | no | never added to `tiers` | **OPEN AS READ**. Agent config folders with credentials hidden (`memberhome/config.go:389`, `:619-623`). |
| `config.roots` | `sshd/config.go:241` | collaborator+ | no | never added to `tiers` | **OPEN AS READ**. Agent config folders with credentials hidden (`memberhome/config.go:389`, `:619-623`). |
| `config.stat` | `sshd/config.go:294` | collaborator+ | no | never added to `tiers` | **OPEN AS READ**. Agent config folders with credentials hidden (`memberhome/config.go:389`, `:619-623`). |
| `config.tree` | `sshd/config.go:255` | collaborator+ | no | never added to `tiers` | **OPEN AS READ**. Agent config folders with credentials hidden (`memberhome/config.go:389`, `:619-623`). |
| `config.write` | `sshd/config.go:312` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. Skills, hooks and MCP servers every session of the member reads: on `restricted`. |
| `env.draft` | `sshd/terminal.go:381` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. Drafts and writes the environment recipe (`terminal.go:381`). |
| `env.reset` | `sshd/terminal.go:374` | any member, own environment | no | never added to `tiers` | **OPEN ON A CARD** |
| `home.download` | `sshd/home.go:101` | collaborator+ | no | never added to `tiers` | **KEEP PERSON-ONLY**. The member home holds the agents' sign-in files; `HomeTree` lists "credential files ... included" (`memberhome/home.go:217-218`) and `HomeRead` has no credential filter (`memberhome/home.go:266-276`). Use `config.*` instead. |
| `home.locks` | `sshd/home.go:115` | collaborator+ | no | never added to `tiers` | **OPEN AS READ**. Names and lock holders only. |
| `home.mkdir` | `sshd/home.go:77` | collaborator+ | no | never added to `tiers` | **KEEP PERSON-ONLY**. The member home holds the agents' sign-in files; `HomeTree` lists "credential files ... included" (`memberhome/home.go:217-218`) and `HomeRead` has no credential filter (`memberhome/home.go:266-276`). Use `config.*` instead. |
| `home.read` | `sshd/home.go:63` | collaborator+ | no | never added to `tiers` | **KEEP PERSON-ONLY**. The member home holds the agents' sign-in files; `HomeTree` lists "credential files ... included" (`memberhome/home.go:217-218`) and `HomeRead` has no credential filter (`memberhome/home.go:266-276`). Use `config.*` instead. |
| `home.remove` | `sshd/home.go:89` | collaborator+ | no | never added to `tiers` | **KEEP PERSON-ONLY**. The member home holds the agents' sign-in files; `HomeTree` lists "credential files ... included" (`memberhome/home.go:217-218`) and `HomeRead` has no credential filter (`memberhome/home.go:266-276`). Use `config.*` instead. |
| `home.rename` | `sshd/home.go:83` | collaborator+ | no | never added to `tiers` | **KEEP PERSON-ONLY**. The member home holds the agents' sign-in files; `HomeTree` lists "credential files ... included" (`memberhome/home.go:217-218`) and `HomeRead` has no credential filter (`memberhome/home.go:266-276`). Use `config.*` instead. |
| `home.tree` | `sshd/home.go:52` | collaborator+ | no | never added to `tiers` | **OPEN AS READ**. Names and lock holders only. |
| `home.upload` | `sshd/home.go:95` | collaborator+ | no | never added to `tiers` | **KEEP PERSON-ONLY**. The member home holds the agents' sign-in files; `HomeTree` lists "credential files ... included" (`memberhome/home.go:217-218`) and `HomeRead` has no credential filter (`memberhome/home.go:266-276`). Use `config.*` instead. |
| `home.write` | `sshd/home.go:70` | collaborator+ | no | never added to `tiers` | **KEEP PERSON-ONLY**. The member home holds the agents' sign-in files; `HomeTree` lists "credential files ... included" (`memberhome/home.go:217-218`) and `HomeRead` has no credential filter (`memberhome/home.go:266-276`). Use `config.*` instead. |
| `profile.push` | `sshd/profile.go:49` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. Skills, hooks and MCP servers every session of the member reads: on `restricted`. |
| `profile.rollback` | `sshd/profile.go:158` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD**. Skills, hooks and MCP servers every session of the member reads: on `restricted`. |
| `profile.status` | `sshd/profile.go:113` | any member, own | no | never added to `tiers` | **OPEN AS READ** |
| `terminal.exec` | `sshd/terminal.go:351` | any member, own environment | no | never added to `tiers` | **OPEN ON A CARD**. Runs a command in the member's environment terminal, where their sign-ins live. Card shows the exact command; put it on `restricted`. This is the one tool that lets the Assistant install or inspect anything a member can. |
| `terminal.file` | `sshd/terminal_image.go:51` | any member; Steer on a run target (`checkSteer`) | no | never added to `tiers` | **NOT APPLICABLE**. Stores a pasted image/file for a terminal; the Assistant takes text only (`web/src/components/assistant/composer.tsx:159`). |
| `terminal.image` | `sshd/terminal_image.go:24` | any member; Steer on a run target (`checkSteer`) | no | never added to `tiers` | **NOT APPLICABLE**. Stores a pasted image/file for a terminal; the Assistant takes text only (`web/src/components/assistant/composer.tsx:159`). |
| `terminal.stop` | `sshd/terminal.go:344` | any member, own environment | no | never added to `tiers` | **OPEN ON A CARD** |

### 13. Agent logins and account sharing

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `account.revoke` | `sshd/account.go:96` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Narrowing; moves teammates' running sessions off the account. |
| `account.share` | `sshd/account.go:68` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. Gives another member use of this member's accounts (`account.go:68-93`): a credential grant to a person. |
| `agent.login.add` | `sshd/agent_logins.go:194` | any member, own | no | deliberate refusal: "only you sign an agent in ... the assistant cannot" (`agent_logins.go:184-192`) | **KEEP PERSON-ONLY**. Sign-in is a browser/device flow that writes a credential. |
| `agent.login.api_key` | `sshd/agent_login_key.go:17` | any member, own, in person | no | in-person only (`signInsInPerson`, `signins.go:106-112`) | **KEEP PERSON-ONLY**. Takes a raw API key. |
| `agent.login.automatic` | `sshd/agent_logins.go:490` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Order/automatic change which login launches and fallback use. |
| `agent.login.cancel` | `sshd/agent_logins.go:263` | any member, own | no | deliberate refusal: "only you sign an agent in ... the assistant cannot" (`agent_logins.go:184-192`) | **KEEP PERSON-ONLY**. Sign-in is a browser/device flow that writes a credential. |
| `agent.login.check` | `sshd/agent_logins.go:287` | any member, own | no | deliberate refusal: "only you sign an agent in ... the assistant cannot" (`agent_logins.go:184-192`) | **KEEP PERSON-ONLY**. Sign-in is a browser/device flow that writes a credential. |
| `agent.login.list` | `sshd/agent_logins.go:117` | any member, own | no | never added to `tiers` | **OPEN AS READ** |
| `agent.login.order` | `sshd/agent_logins.go:461` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Order/automatic change which login launches and fallback use. |
| `agent.login.remove` | `sshd/agent_logins.go:405` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Deletes a login's directory; does not sign out at the vendor (`agent_logins.go:402-405`). |
| `agent.login.rename` | `sshd/agent_logins.go:376` | any member, own | no | never added to `tiers` | **OPEN ON A CARD**. Order/automatic change which login launches and fallback use. |
| `agent.login.result` | `sshd/agent_logins.go:353` | any member, own | no | deliberate refusal: "only you sign an agent in ... the assistant cannot" (`agent_logins.go:184-192`) | **KEEP PERSON-ONLY**. Sign-in is a browser/device flow that writes a credential. |
| `agent.login.share` | `sshd/agent_logins.go:625` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. Turning sharing ON lets teammates run on the member's login: widening who uses a credential. OFF could be a card. |

### 14. Workspaces

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `budget.get` | `sshd/cost.go:143` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ** |
| `budget.set` | `sshd/cost.go:163` | workspace owner or super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. The workspace budget is the only spend limit on launches (`internal/cost/budget.go:13-30`), the Assistant's included. |
| `workspace.access.grant` | `sshd/workspace_access.go:83` | workspace owner or super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Lets people into a workspace: an authorization change for people. |
| `workspace.access.list` | `sshd/workspace_access.go:28` | workspace owner or super admin | no | never added to `tiers` | **OPEN AS READ** |
| `workspace.access.revoke` | `sshd/workspace_access.go:146` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD**. Narrowing. |
| `workspace.add` | `sshd/admin.go:56` | admin+ | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.child_limits` | `sshd/children.go:94` | any reader; workspace owner or super admin to change | no | never added to `tiers` | **KEEP PERSON-ONLY**. Read part: open as read. Setting it changes limits on subsessions the Assistant's launches can start. |
| `workspace.delete` | `sshd/admin.go:95` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD**. Deletes every session and event in it (`docs/coordination.md:703`): `restricted`. |
| `workspace.environment.get` | `sshd/environment.go:73` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. Secrets are listed by name, values never returned (`protocol` comment). |
| `workspace.environment.set` | `sshd/environment.go:93` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD**. Setup script and plain variables on a card; secret VALUES stay person-only (raw credentials). |
| `workspace.import` | `sshd/workspace_import.go:24` | super admin | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.mirror.adopt` | `sshd/mirror.go:174` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.mirror.configure` | `sshd/mirror.go:90` | workspace owner; some changes super admin | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.mirror.disable` | `sshd/mirror.go:208` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.mirror.refresh` | `sshd/mirror.go:149` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.mirror.status` | `sshd/mirror.go:49` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ** |
| `workspace.mirror.warm` | `sshd/mirror.go:72` | collaborator+ | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.origin` | `sshd/settings.go:198` | collaborator+ (Push) | no | never added to `tiers` | **OPEN ON A CARD** |
| `workspace.owner.set` | `sshd/workspace_access.go:258` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Transfers workspace administration. |
| `workspace.settings` | `sshd/settings.go:30` | workspace owner or super admin | no | never added to `tiers` | **OPEN ON A CARD**. Except `steer_others`, which decides who may steer others' sessions (`wire.go:1030`): keep that field person-only. |

### 15. Members, invitations, devices, identities

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `member.color` | `sshd/color.go:19` | self; admin for members below admin; super admin for anyone | no | never added to `tiers` | **OPEN ON A CARD**. Own profile; another member's needs admin (`color.go:19`, `gitidentity.go:19`). |
| `member.device.list` | `sshd/identity.go:102` | self; admin sees every member's | no | never added to `tiers` | **OPEN AS READ** |
| `member.device.revoke` | `sshd/identity.go:146` | self or admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. How people sign in; one wrong call locks a person out. |
| `member.export` | `sshd/export.go:20` | any member who reaches it | no | in-person only: "no connector, session or assistant" (`protocol/export.go:8-12`) | **NOT APPLICABLE**. Produces or takes a portable file on the person's device. |
| `member.git` | `sshd/gitidentity.go:19` | self; admin for members below admin; super admin for anyone | no | never added to `tiers` | **OPEN ON A CARD**. Own profile; another member's needs admin (`color.go:19`, `gitidentity.go:19`). |
| `member.identity.link` | `sshd/identity.go:266` | self; super admin for anyone | no | never added to `tiers` | **KEEP PERSON-ONLY**. How people sign in; one wrong call locks a person out. |
| `member.identity.list` | `sshd/identity.go:296` | self or admin | no | never added to `tiers` | **OPEN AS READ** |
| `member.identity.remove` | `sshd/identity.go:344` | self or admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. How people sign in; one wrong call locks a person out. |
| `member.import` | `sshd/import.go:24` | any member who reaches it | no | in-person only: "no connector, session or assistant" (`protocol/export.go:8-12`) | **NOT APPLICABLE**. Produces or takes a portable file on the person's device. |
| `member.invitation.create` | `sshd/identity.go:211` | admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Admits a new person to the server. |
| `member.invitation.list` | `sshd/identity.go:498` | own; admin sees every one | no | never added to `tiers` | **OPEN AS READ** |
| `member.invitation.revoke` | `sshd/identity.go:520` | creator or admin | no | never added to `tiers` | **OPEN ON A CARD** |
| `member.merge.accept` | `sshd/merge.go:201` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. Merges two members' identities and sign-ins. |
| `member.merge.cancel` | `sshd/merge.go:424` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. Merges two members' identities and sign-ins. |
| `member.merge.list` | `sshd/merge.go:591` | own; admin sees every one | no | never added to `tiers` | **OPEN AS READ** |
| `member.merge.pending` | `sshd/merge.go:172` | any member, own | no | never added to `tiers` | **OPEN AS READ** |
| `member.merge.preview` | `sshd/merge.go:118` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. Merges two members' identities and sign-ins. |
| `member.merge.propose` | `sshd/merge.go:140` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. Merges two members' identities and sign-ins. |
| `member.merge.start` | `sshd/merge.go:92` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. Merges two members' identities and sign-ins. |
| `member.permission_prompts.set` | `sshd/auto_allow.go:405` | any collaborator+, own setting, from a dashboard | no | refused through `autoAllowClient` (`auto_allow.go:34-37`); "Only a dashboard may call it" (`protocol` comment) | **KEEP PERSON-ONLY**. Makes every session the member launches answer permission requests without asking. |
| `member.remove` | `sshd/admin.go:153` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Who may administer the server. |
| `member.rename` | `sshd/rename.go:23` | self; admin for members below admin; super admin for anyone | no | never added to `tiers` | **OPEN ON A CARD**. Own profile; another member's needs admin (`color.go:19`, `gitidentity.go:19`). |
| `member.reviewer.link` | `sshd/reviewer.go:27` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. How people sign in; one wrong call locks a person out. |
| `member.role` | `sshd/role.go:33` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Who may administer the server. |
| `member.signins.export` | `sshd/signins.go:50` | collaborator+, own, in person | no | in-person only (`signins.go:106-112`; `protocol/signins.go:64-67`) | **KEEP PERSON-ONLY**. Encrypted sign-ins: raw credentials. |
| `member.signins.import` | `sshd/signins_import.go:60` | collaborator+, own, in person | no | in-person only (`signins.go:106-112`; `protocol/signins.go:64-67`) | **KEEP PERSON-ONLY**. Encrypted sign-ins: raw credentials. |

### 16. Inbound connectors and integrations

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `connector.code` | `sshd/connector.go:300` | any member, own; not an edge-signed-in connector | no | never added to `tiers` | **KEEP PERSON-ONLY**. Mints a pairing code that authorizes an outside client to act as the member: a credential. |
| `connector.list` | `sshd/connector.go:427` | any member, own | no | never added to `tiers` | **OPEN AS READ** |
| `connector.revoke` | `sshd/connector.go:466` | self; admin for anyone's | no | never added to `tiers` | **OPEN ON A CARD**. Narrowing; an admin may revoke anyone's. |
| `github.connect` | `sshd/github.go:30` | any member, own | no | never added to `tiers` | **KEEP PERSON-ONLY**. GitHub sign-in: `gh auth login --web` in a terminal or an OAuth flow in a browser; writes `hosts.yml`. |
| `github.oauth.cancel` | `sshd/github.go:175` | admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. GitHub sign-in: `gh auth login --web` in a terminal or an OAuth flow in a browser; writes `hosts.yml`. |
| `github.oauth.start` | `sshd/github.go:134` | admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. GitHub sign-in: `gh auth login --web` in a terminal or an OAuth flow in a browser; writes `hosts.yml`. |
| `github.oauth.status` | `sshd/github.go:154` | admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. GitHub sign-in: `gh auth login --web` in a terminal or an OAuth flow in a browser; writes `hosts.yml`. |
| `github.probe` | `sshd/github.go:45` | any member, own | no | never added to `tiers` | **OPEN AS READ** |
| `github.repositories.list` | `sshd/github.go:199` | admin | no | never added to `tiers` | **OPEN AS READ**. Lists repositories to create a workspace from. |
| `linear.connect` | `sshd/linear.go:41` | any member who reaches it | no | never added to `tiers` | **KEEP PERSON-ONLY**. Takes a raw Linear API key. |
| `linear.disconnect` | `sshd/linear.go:64` | any member who reaches it | no | never added to `tiers` | **OPEN ON A CARD** |
| `linear.issue` | `sshd/linear.go:83` | any member who reaches it | no | never added to `tiers`; no connector either (`docs/linear.md:128-131`) | **OPEN AS READ**. Server-side calls with the member's key; the key never reaches the Assistant (`linear/api/keys.go:21-33`). |
| `linear.issues` | `sshd/linear.go:75` | any member who reaches it | no | never added to `tiers`; no connector either (`docs/linear.md:128-131`) | **OPEN AS READ**. Server-side calls with the member's key; the key never reaches the Assistant (`linear/api/keys.go:21-33`). |
| `linear.status` | `sshd/linear.go:37` | any member who reaches it | no | never added to `tiers`; no connector either (`docs/linear.md:128-131`) | **OPEN AS READ**. Server-side calls with the member's key; the key never reaches the Assistant (`linear/api/keys.go:21-33`). |
| `linear.teams` | `sshd/linear.go:67` | any member who reaches it | no | never added to `tiers`; no connector either (`docs/linear.md:128-131`) | **OPEN AS READ**. Server-side calls with the member's key; the key never reaches the Assistant (`linear/api/keys.go:21-33`). |

### 17. The Assistant itself: settings, rules, grants

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `assistant.account` | `sshd/assistant.go:84` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.answer` | `sshd/assistant.go:194` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.ask` | `sshd/assistant_ask.go:41` | collaborator+ | yes: `aether_ask_assistant` (write) | refused unless the caller is a connector (`assistant_ask.go:41-47`) | **NOT APPLICABLE**. The connector's door into the conversation. |
| `assistant.cancel` | `sshd/assistant.go:183` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.confirm` | `sshd/assistant.go:212` | any member, own | no | `memberOnly` (`assistant.go:243-252`) | **KEEP PERSON-ONLY**. Deciding its own cards is approving itself. |
| `assistant.history` | `sshd/assistant.go:342` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.item` | `sshd/assistant.go:369` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.prompt` | `sshd/assistant.go:116` | collaborator+ | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.queue.remove` | `sshd/assistant.go:141` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.reset` | `sshd/assistant.go:330` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.rules` | `sshd/assistant.go:254` | any member, own | no | `memberOnly` (`assistant.go:243-252`) | **OPEN AS READ**. Listing rules widens nothing; reverse the refusal for the list only. |
| `assistant.rules.revoke` | `sshd/assistant.go:269` | any member, own | no | `memberOnly` (`assistant.go:243-252`) | **OPEN ON A CARD**. Narrowing only: lets the Assistant drop a rule when asked. |
| `assistant.settings` | `sshd/assistant.go:293` | any member, own | no | deliberately absent: "the assistant cannot change what gates it" (`assistant.go:290-292`) | **KEEP PERSON-ONLY**. Auto-approve, model, Off, share view. A read-only view of its own settings could be opened. |
| `assistant.start` | `sshd/assistant.go:100` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.status` | `sshd/assistant.go:72` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `assistant.view` | `sshd/assistant.go:161` | any member, own | no | never added to `tiers` | **NOT APPLICABLE**. The person's own conversation plumbing; the Assistant calling them would be talking to itself. `assistant.queue.remove` is noted "The assistant's tool socket does not serve it" (`protocol/assistant.go:37-38`). |
| `ceiling.get` | `sshd/grant.go:180` | any member (View on the workspace) | no | never added to `tiers` | **OPEN AS READ** |
| `ceiling.set` | `sshd/grant.go:196` | workspace owner or super admin, in person | no | `memberOnly` (`grant.go:109,197,229`) | **KEEP PERSON-ONLY**. Its own authority. |
| `delegate.pause` | `sshd/grant.go:220` | any member, own | no | never added to `tiers`; the handler says "delegatePause is open to the Assistant, which may stop itself" (`grant.go:219`) but `tiers` leaves it out | **OPEN ON A CARD**. Narrowing; the code already intends it. |
| `delegate.resume` | `sshd/grant.go:228` | any member, own, in person | no | `memberOnly` (`grant.go:109,197,229`) | **KEEP PERSON-ONLY**. Its own authority. |
| `grant.get` | `sshd/grant.go:74` | any member, own grant (View on the workspace) | no | never added to `tiers` | **OPEN AS READ** |
| `grant.revoke` | `sshd/grant.go:158` | any member, own grant, in person | no | `memberOnly` (`grant.go:159`) | **OPEN ON A CARD**. Narrowing only. |
| `grant.set` | `sshd/grant.go:108` | any member, own grant, in person | no | `memberOnly` (`grant.go:109,197,229`) | **KEEP PERSON-ONLY**. Its own authority. |

### 18. Insights, cost and audit

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `audit.list` | `sshd/audit.go:311` | self; admin sees every member's | no | never added to `tiers` | **OPEN AS READ**. The caller's own entries, every member's for an admin (`protocol/audit.go:3-4`). |
| `cost.report` | `sshd/cost.go:92` | any member who reaches it | no | never added to `tiers` | **OPEN AS READ**. Per-run and per-member token usage. |

### 19. Server state and administration

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `host.list` | `sshd/hosts.go:50` | any member | no | never added to `tiers` | **OPEN AS READ**. Detail beyond a member's view is kept for super admins (`capacity.go:24-41`). |
| `host.member.set` | `sshd/hosts.go:227` | any member, own home (super admin rules apply to others) | no | deliberate refusal: "the assistant cannot change a host; a person does" (`hosts.go:136-142`) | **KEEP PERSON-ONLY**. Machines and where homes are served. |
| `host.remove` | `sshd/hosts.go:186` | any member, own | no | deliberate refusal: "the assistant cannot change a host; a person does" (`hosts.go:136-142`) | **KEEP PERSON-ONLY**. Machines and where homes are served. |
| `host.set` | `sshd/hosts.go:157` | any member, own | no | deliberate refusal: "the assistant cannot change a host; a person does" (`hosts.go:136-142`) | **KEEP PERSON-ONLY**. Machines and where homes are served. |
| `host.workspace.set` | `sshd/hosts.go:202` | any member, own | no | deliberate refusal: "the assistant cannot change a host; a person does" (`hosts.go:136-142`) | **KEEP PERSON-ONLY**. Machines and where homes are served. |
| `server.auto_update_set` | `sshd/serverupdate.go:139` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Replaces the code that enforces the Assistant's own limits and restarts the server; releases are person-only. |
| `server.capacity` | `sshd/capacity.go:17` | any member; super admin sees errors | no | never added to `tiers` | **OPEN AS READ**. Detail beyond a member's view is kept for super admins (`capacity.go:24-41`). |
| `server.disk` | `sshd/gateway.go:100` | any member | no | never added to `tiers` | **OPEN AS READ**. Detail beyond a member's view is kept for super admins (`capacity.go:24-41`). |
| `server.edge` | `sshd/server_edge.go:22` | any member | no | never added to `tiers` | **OPEN AS READ**. Detail beyond a member's view is kept for super admins (`capacity.go:24-41`). |
| `server.edge.claimcode` | `sshd/server_edge.go:100` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Edge ownership and claim codes. |
| `server.live_session_limit` | `sshd/run_limits.go:135` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Server-wide limits on what sessions, the Assistant's included, may use. |
| `server.owner.transfer` | `sshd/owner.go:81` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Edge ownership and claim codes. |
| `server.release_channel_set` | `sshd/serverupdate.go:115` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Replaces the code that enforces the Assistant's own limits and restarts the server; releases are person-only. |
| `server.run_limits` | `sshd/run_limits.go:89` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Server-wide limits on what sessions, the Assistant's included, may use. |
| `server.sysbox.install` | `sshd/sysbox.go:42` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Root install on the host. |
| `server.sysbox.status` | `sshd/sysbox.go:34` | any member | no | never added to `tiers` | **OPEN AS READ**. Detail beyond a member's view is kept for super admins (`capacity.go:24-41`). |
| `server.update` | `sshd/serverupdate.go:74` | super admin | no | never added to `tiers` | **KEEP PERSON-ONLY**. Replaces the code that enforces the Assistant's own limits and restarts the server; releases are person-only. |
| `server.update_status` | `sshd/serverupdate.go:55` | any member | no | never added to `tiers` | **OPEN AS READ**. Version, build, channel, latest release, notes URL (`protocol/serverupdate.go:215-248`). |
| `system.stats` | `sshd/system.go:25` | any member | no | never added to `tiers` | **OPEN AS READ**. Detail beyond a member's view is kept for super admins (`capacity.go:24-41`). |

### 20. Presence and dictation

| Method | Handler | Who by hand | Connector | Why the Assistant cannot | Recommendation |
|---|---|---|---|---|---|
| `dictation.stream` | `sshd/dictation.go:67` | any member who reaches it | no | never added to `tiers` | **NOT APPLICABLE**. Audio from the person's microphone. |
| `dictation.transcribe` | `sshd/dictation.go:39` | any member who reaches it | no | never added to `tiers` | **NOT APPLICABLE**. Audio from the person's microphone. |
| `presence.heartbeat` | `sshd/approval.go:27` | any member who reaches it | no | never added to `tiers` | **NOT APPLICABLE**. A person's online state. |
| `presence.roster` | `sshd/approval.go:65` | any member, own | no | never added to `tiers` | **OPEN AS READ**. Who is online and what they watch: team awareness the Assistant lacks. |

## 3. Things a member does outside the product today

| Need | Method or command that exists | Who may call it | Assistant | Smallest new READ |
|---|---|---|---|---|
| Server logs | **Not found** as a method. `cloudfield logs` prints a *session's* agent output, not the server's (`cmd/aether/logs.go:20-28`). The guides send people to the host: `journalctl -u aether-server -u docker -b --no-pager -n 200` (`docs/failure-handling.md:1224`) | host root only | no | `server.log.tail {since, grep, limit}`, super admin only, newest N lines of the server's own log with paths redacted as `server.disk` already does (`sshd/gateway.go:109-112`). A member-level version would leak other members' run ids and paths |
| Host disk and load | Exists: `server.disk` (`sshd/gateway.go:100`), `system.stats` (`sshd/system.go:25`), `server.capacity` (`sshd/capacity.go:17`), `run.held` (`sshd/held.go:21`). The Insights System tab uses them (`web/src/routes/insights/system/`) | any member; errors and launch-refusal run ids only for a super admin (`capacity.go:24-41`) | no | None. Open the four as reads |
| Which version the server runs | `server.info.server_version`/`build` (`protocol/wire.go:461-491`), and `server.update_status` with channel, latest, auto-update, pending update and `refresh` (`protocol/serverupdate.go:135-137, 215-248`; handler `sshd/serverupdate.go:52-69`, open to any member) | any member | version only, inside `aether_launch_options` (`ops/launch.go:319`) | None. Open `server.update_status` as a read |
| A release's contents and signature | `server.update_status` gives `notes_url` (a GitHub release page, `internal/selfupdate/cmd/release-manifest/main.go:156`) and `channel_pointers`, present "only for a pointer the server fetched and verified" (`protocol/serverupdate.go:250-252`). The notes text is **not found** in any method; the signature check is internal | any member | no | Add the notes text to the signed manifest and return it in `server.update_status`, or a `server.release.notes {version}` read that fetches `notes_url` server-side. Verification stays as is |
| The merge queue | Per PR only. `internal/github/mergequeue.go:20-35` reads `isInMergeQueue`, `CanMerge` and the last removal for one PR. It reaches members only inside a session's `merged` wait as `in_merge_queue`/`ready_since` (`protocol/wait.go:90-95`). `run.pr.feedback` adds `mergeable`/`merge_state_status` (`protocol/runrepo.go:371-372`). `run.pr.merge` can return "accepted ... not merged yet, as with a merge queue" (`ops/pr.go:133`). **The queue's entries and order: not found** | anyone who reaches the session | partly, through `aether_get_session` waits and `aether_pr_status` | `run.pr.queue {run_id}`: the existing `MergeQueue` struct (queued, can merge, last removal and reason) for the session's PR. A repository-wide `mergeQueue { entries }` read is new GraphQL |
| A CI job's failing test output | **Not found.** `RunPRCheck` is `name`, `status`, `conclusion`, `url` (`protocol/runrepo.go:313-317`). The snapshot keeps check-run ids (`internal/github/snapshot.go:95-98`) but no log | — | no | `run.pr.check_log {run_id, check}`: the last N KiB of that check's job log, fetched server-side with the session account's `gh` credential (the same account check `run.pr.status` uses, `sshd/runrepo.go:100, 139-141`) |
| A PR's file list and size | **Not in** `RunPullRequest` (`protocol/runrepo.go:260-271`). For a PR made from a session, `run.git.diff` with `base: true` (`protocol/runrepo.go:119-125`) gives the same changes, and the Assistant can read it (`aether_session_changes`). For a PR not from a session: not found | anyone who reaches the session | session PRs only | Add `changed_files`, `additions`, `deletions` and a bounded `files[]` to `run.pr.status` |
| Capture pictures of a session's proof | `dev.artifact.list`/`get` return metadata (`sshd/development.go:56-57`, Steer). The bytes come only over `GET /api/v1/dev/{run}/artifacts/{artifact}` (`webgate/gateway.go:112`) or the `aether-dev-artifact` subsystem. `dev.browser.screenshot` and `dev.terminal.screenshot` take new ones. Evidence packets: `run.evidence.get` | collaborator+ with Steer | no; 04 §7 found no capture read in `internal/ops` | `aether_view_capture {run_id, artifact_id}`: one artifact as MCP image content, size-bounded, read through the scheduler's `OpenDevelopmentArtifact` as `PrincipalMember` (`scheduler/development_test.go:88` shows the call) |
| A session's terminal output | Exists and reachable: `terminal.history` is in `tiers` (`tools.go:52`) | any reader | yes | None |
| Who owns or steers a session | On the wire (`protocol/wire.go:18-20, 62, 128-134`); dropped by op rows (05 §3c) | any reader | no | Add fields to `runRow`/`get_session`; no new method |

## 4. Reverse check

**Nothing the Assistant does exceeds its member's role.** Five things hold this in place:
- Every tool-socket call goes through `AssistantLocal` into the same `dispatch` as the member's SSH channel (`sshd/local.go:34-37, 66-83`; `control.go:300-345`).
- `registerGuarded` re-reads the member's role and runs `permissions.Check` on every call (`sshd/guard.go:90-131`).
- `grantBackstop` also refuses a state change that no running turn or approved card vouches for (`sshd/grant_backstop.go:16-55`).
- The five Assistant-only methods act on the member's own data: guides, held view, private preferences (`tools.go:389-392`, `assistant/preference.go:60-75`).
- The Assistant is narrower than its member in the ways 05 §3b lists: no lease, cards on others' sessions, no Always allow, no adopt, no in-person answers.

**Planned change.** Pause and resume are reversible-tier calls (`tools.go:80-81`). PR 0 puts resume and pause on another member's session, and resume of a session whose sandbox was released, behind a card.

## 5. Close list

### Rules every new tool follows

These come from the code.

1. **Listing.** Add the method to `tiers` (`tools.go:42-112`) and to an op with `.offer(Tier...)` (`ops.go:310-320`).
2. **Grant entry.** Give it a grant capability, or put it on `restricted`/`ungranted` (`internal/grant/decide.go:94-123`). `TestEveryActionHasAGrantCapability` fails otherwise (`internal/assistant/tools/grant_test.go:17`).
3. **Card summary.** A confirmed method needs one that names the target (`tools.go:485-530`, `tools/act.go:47`).
4. **Assistant-only.** Leave `Scope` empty. The connector list has 16 bytes left, and assistant-liaison plan D12 freezes new connector tools (05 §1a).
5. **Group by action.** Prefer one op per area with an `action` enum over one op per method. The Assistant's list has no size budget and nobody measures its context cost (05 §1a).
6. **Never pass without a tap.** Every new write goes on `restricted` unless a later grant release names it. No new method joins `RuleMethods` (`decide.go:92`).

### Candidate pull requests, in order

Line counts are my estimates.

| # | Pull request | Methods | Tier | Est. lines |
|---|---|---|---|---|
| 0 | feat(assistant): put resume and pause on another member's session behind a card | `run.pause`, `run.resume`: card when `OtherMember` or no sandbox | — | ~150 |
| 1 | feat(assistant): read files, evidence and git state of a session | `files.tree`, `files.read`, `files.find`, `files.search`, `files.diff`, `run.git.status`, `run.patch`, `run.evidence.get`, `run.evidence.patch`, `run.evidence.transcript` | read | ~350 |
| 2 | feat(assistant): see a session's captures, terminals and browser | `dev.artifact.list`, `dev.artifact.get` + image content, `dev.terminal.list`/`output`/`screen`/`screenshot`/`wait`, `dev.browser.status`/`pages`/`snapshot`/`screenshot`/`console`/`network`/`inspect`, `dev.control.status`, `dev.port.list` | read | ~400 |
| 3 | feat(assistant): read the server's version, update state, disk and load | `server.update_status`, `server.capacity`, `server.disk`, `system.stats`, `run.held`, `server.edge`, `server.sysbox.status`, `host.list`, `cost.report`, `budget.get`, `audit.list` | read | ~300 |
| 4 | feat(assistant): read team and settings state | `presence.roster`, `question.history`, `run.side.list`, `run.room.status`, `launch.waiting.list`, `run.subscription.list`, `schedule.list`, `workspace.access.list`, `workspace.environment.get`, `workspace.mirror.status`, `grant.get`, `ceiling.get`, `notify.prefs.get`, `push.status`, `slack.status`, `connector.list`, `agent.login.list`, `member.device.list`, `member.identity.list`, `member.invitation.list`, `member.merge.list`, `member.merge.pending`, `profile.status`, `config.roots`/`tree`/`stat`/`read`, `home.tree`, `home.locks`, `github.probe`, `github.repositories.list`, `memory.brief`, `knowledge.list`/`search`/`show`/`context`/`delivery`; plus owner/controller fields on op rows | read | ~400 (split at the knowledge reads if it grows) |
| 5 | feat(assistant): read Linear issues | `linear.status`, `linear.teams`, `linear.issues`, `linear.issue` | read | ~200 |
| 6 | feat(assistant): stop a turn, change a session's model, wake, release and cancel waits | `run.interrupt`, `run.option.set`, `run.wake`, `run.wait.cancel`, `run.release`, `run.conversation`, `launch.waiting.cancel`, `run.children.allow` | card | ~350 |
| 7 | feat(assistant): mark results reviewed and close questions | `run.review` (offer the existing `aether_mark_reviewed`), `question.dismiss`, `run.side.ask`, `run.room.resolve`, `run.room.take_back` | card | ~250 |
| 8 | feat(assistant): edit, commit and push a session's checkout | `files.write`, `files.upload`, `files.rename`, `files.remove`, `run.git.commit`, `run.git.push` | card, `restricted` | ~350 |
| 9 | feat(assistant): add PR check logs, file lists and merge queue state | new `run.pr.check_log`, `run.pr.queue`; files and size on `run.pr.status` (section 3) | read | ~400 (server + op) |
| 10 | feat(assistant): open a session's capture as a picture | new `aether_view_capture` (section 3), if PR 2 cannot carry image content alone | read | ~250 |
| 11 | feat(assistant): manage templates, schedules, notes and knowledge | `template.save`, `template.delete`, `schedule.save`, `schedule.delete`, `memory.rm`, `knowledge.write`, `knowledge.propose`, `knowledge.activate`, `knowledge.supersede`, `knowledge.invalidate`, `knowledge.restore` | card, `restricted` | ~400 |
| 12 | feat(assistant): work in the member's environment and agent config | `terminal.exec`, `terminal.stop`, `env.reset`, `env.draft`, `config.write`, `config.import`, `profile.push`, `profile.rollback`, `agent.install`, `agent.remove`, `agent.register` | card, `restricted` | ~400 |
| 13 | feat(assistant): administer workspaces | `workspace.add`, `workspace.import`, `workspace.delete`, `workspace.settings` (refuse `steer_others` from the Assistant), `workspace.origin`, `workspace.environment.set` (refuse secret values from the Assistant), `workspace.mirror.warm`/`refresh`/`adopt`/`disable`/`configure`, `workspace.access.revoke`, `child.settings` | card, `restricted` | ~400 |
| 14 | feat(assistant): change the member's own settings and narrow access | `notify.prefs.set`, `push.test`, `member.rename`, `member.color`, `member.git`, `agent.login.rename`/`order`/`automatic`/`remove`, `account.revoke`, `linear.disconnect`, `slack.unlink`, `connector.revoke`, `member.invitation.revoke`, `dev.artifact.retain`, `dev.artifact.delete` | card | ~400 |
| 15 | feat(assistant): let the Assistant pause its own grants and drop its rules | `delegate.pause` (already intended, `sshd/grant.go:219`), `grant.revoke`, `assistant.rules` (list), `assistant.rules.revoke`. Narrowing only. Removes three `memberOnly` refusals for the narrowing direction. Needs the CLAUDE.md security pass | card / read | ~250 |
| 16 | feat(assistant): drive a session's terminal and browser | `dev.terminal.start`/`input`/`resize`/`stop`, `dev.browser.open`/`navigate`/`action`/`viewport`/`wait`/`reset`/`close`. Needs a new `control.Principal` kind that, like a run agent, never takes a lease a person holds (`engineering/dashboard-frontend.md:7052-7056`) | card | ~400, possibly 2 PRs |
| 17 | feat(assistant): republish branches and switch a session's subscription | `run.republish`, `run.subscription.switch`. Reverses two deliberate refusals (`run_republish.go:18-26`, `subscription_switch.go:43-45`); **ask the owner first** | card | ~150 |

PR 0 changes confirmation, so the CLAUDE.md security pass applies. PRs 13 and 15 touch authorization and get the second reviewer.

### KEEP PERSON-ONLY (58 methods, plus 2 fields)

- **The Assistant's own authority.**
  - `grant.set`, `ceiling.set`, `delegate.resume`: they widen what it does unasked (`memberOnly`, `sshd/grant.go:109, 197, 229`).
  - `assistant.settings` (write), `assistant.confirm`: auto-approve, model and Off; approving its own cards (`sshd/assistant.go:243-252, 290-292`).
  - `run.adopt`: brings a session under its grants (`run_adopt.go:18-26`).
  - `budget.set`: the only spend limit on its launches (`internal/cost/budget.go:13-30`).
  - `workspace.child_limits` (set), `server.run_limits`, `server.live_session_limit`: limits on what its launches may use.
- **Answering for a person.**
  - `run.auto_allow.set` (on): refused today (`auto_allow.go:28-37`).
  - `member.permission_prompts.set`: dashboard only.
- **Raw credentials and sign-in.**
  - `agent.login.add`, `agent.login.result`, `agent.login.cancel`, `agent.login.check`: refused today (`agent_logins.go:184-192`).
  - `agent.login.api_key`: in person only (`signins.go:106-112`).
  - `linear.connect`: a pasted key.
  - `github.connect`, `github.oauth.start`, `github.oauth.status`, `github.oauth.cancel`: browser or terminal OAuth that writes `hosts.yml`.
  - `connector.code`: mints authority for an outside client.
  - `member.signins.export`, `member.signins.import`: encrypted sign-ins.
  - `home.read`, `home.download`, `home.write`, `home.upload`, `home.mkdir`, `home.rename`, `home.remove`: the member home holds sign-in files with no filter (`memberhome/home.go:217-218, 266-276`).
  - Field: secret values in `workspace.environment.set`.
- **Giving people use of a credential.**
  - `account.share`, `agent.login.share` (on): let teammates run on the member's paid login.
- **Who may act on the server.**
  - `workspace.access.grant`, `workspace.owner.set`, `member.invitation.create`, `member.role`, `member.remove`.
  - Field: `steer_others` in `workspace.settings`.
- **How people sign in.**
  - `member.device.revoke`, `member.identity.link`, `member.identity.remove`, `member.reviewer.link`, `member.merge.start`/`preview`/`propose`/`accept`/`cancel`: one wrong call locks a person out or merges identities.
- **The server's code, releases and host.**
  - `server.update`, `server.auto_update_set`, `server.release_channel_set`: they replace the code that enforces the Assistant's limits and restart the server.
  - `server.sysbox.install`: root install on the host.
  - `server.edge.claimcode`, `server.owner.transfer`: edge ownership.
  - `host.set`, `host.remove`, `host.workspace.set`, `host.member.set`: refused today (`hosts.go:136-142`).

Two judgment calls the owner should confirm:
- I extended "limits on itself" to authorization changes for other people (grant access, roles, invitations, ownership) and to sign-in management. I kept those person-only even though the stated rule names only the Assistant's own limits.
- I recommend relaxing three deliberate refusals: `run.republish`, `run.subscription.switch`, and the narrowing half of `memberOnly`.
