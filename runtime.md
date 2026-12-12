# Appendix · Cloudfield agent runtime

[← Report and ranked recommendations](README.md)

Source trace at Cloudfield main `768abba05e45192a0c3068239ab4c1ba1422ecd2`. All file and line references use that tree. Commands below describe what Cloudfield sends. The upstream checks at the end cover selected interfaces only.

## Which process runs

A session runs an agent in a sandbox. A profile defines the commands Cloudfield passes to that agent. **Standard** puts its interactive CLI on a persistent pseudoterminal (PTY). **Enhanced** runs an Agent Client Protocol (ACP) server over stdin/stdout alongside a login shell. **Background** requires a task, takes no follow-up input and ends after one job. Check both the launch mode and `Run.ACP` to know where to find the output. Background can use either transport. ([`docs/adapters.md:3-7`][src-1], [`internal/scheduler/launch_run.go:51-64`][src-2], [`docs/harnesses.md:830-849`][src-3], [`internal/sshd/handlers.go:172-174`][src-4], [`docs/enhanced-sessions.md:1248-1263`][src-5], [`internal/scheduler/driver.go:55-71`][src-6])

- With no mode, `cfd session` requests the server default. Cloudfield selects Enhanced when it finds the ACP executable in the same home as the CLI, otherwise Standard. A lookup error propagates. Without a home manager, the default checks only for an ACP command. The dashboard remembers a choice per agent. The scheduler's own empty-mode fallback is Standard. ([`docs/enhanced-sessions.md:44-55`][src-7], [`internal/sshd/handlers.go:466-471`][src-8], [`internal/scheduler/environment.go:958-974`][src-9], [`internal/memberhome/install.go:65-75`][src-10], [`internal/scheduler/launch.go:293-295`][src-11])
- **ACP first** below means Background uses the Enhanced column when the profile has `EnhancedDefault` and the installation check succeeds. Missing home support, a negative check or a lookup failure leaves the CLI path. This decision precedes startup. An explicit Enhanced launch with no ACP command fails. ([`internal/scheduler/scheduler.go:1380-1404`][src-12], [`internal/scheduler/launch.go:1021-1041`][src-13], [`internal/scheduler/acp_driver.go:1868-1881`][src-14])

These are the agent arguments before optional model and effort flags and the additions below. `T` represents `{task}` within one argument. With no task Cloudfield drops the whole argument. Optional flags go before the first task argument or at the end if absent. ACP gets the task by prompt. Standard and Enhanced accept a taskless start. ([`docs/harnesses.md:875-877`][src-15], [`internal/harness/harness.go:864-887`][src-16], [`internal/scheduler/launch.go:1039-1053`][src-17], [`internal/scheduler/acp_driver.go:1664-1693`][src-18])

| Agent | Standard | Enhanced | Background | Profile |
|---|---|---|---|---|
| `claude` | `claude --dangerously-skip-permissions T` | `claude-agent-acp` | `claude -p --output-format stream-json --verbose --dangerously-skip-permissions T` | [`internal/harness/harness.go:484-498`][src-19] |
| `codex` | `codex --remote U --dangerously-bypass-approvals-and-sandbox T` | `codex-acp` | ACP first, else `codex exec --json --dangerously-bypass-approvals-and-sandbox T` | [`internal/harness/harness.go:563-571`][src-20], [`internal/codexapp/launch.go:100-116`][src-21] |
| `pi` | `pi T` | `pi-acp` | `pi -p T` | [`internal/harness/harness.go:601-617`][src-22] |
| `omp` | `omp --auto-approve T` | `omp acp --auto-approve` | ACP first, else `omp -p --auto-approve T` | [`internal/harness/harness.go:632-646`][src-23] |
| `opencode` | `opencode --prompt=T` plus version handling below | `opencode acp` | ACP first, else `opencode run T` | [`internal/harness/harness.go:676-682`][src-24] |
| `copilot` | `copilot --allow-all --interactive=T` | `copilot --acp --allow-all` | ACP first, else `copilot --allow-all --prompt=T` | [`internal/harness/harness.go:721-731`][src-25] |
| `gemini` | `gemini --approval-mode=yolo --prompt-interactive=T` | `gemini --acp` | ACP first, else `gemini --approval-mode=yolo --prompt=T` | [`internal/harness/harness.go:756-764`][src-26] |
| `cursor` | `agent --force --trust T` | `agent --force acp` | ACP first, else `agent -p --force --trust T` | [`internal/harness/harness.go:783-790`][src-27] |
| `antigravity` | `agy --dangerously-skip-permissions --prompt-interactive=T` | unavailable | `agy --dangerously-skip-permissions --print=T` | [`internal/harness/harness.go:804-810`][src-28] |
| Custom definition | `--standard` argv | optional `--acp` argv | `--background` argv even with ACP installed | [`docs/harnesses.md:1145-1178`][src-29], [`internal/harness/harness.go:244-274`][src-30], [`internal/scheduler/scheduler.go:1380-1389`][src-31] |

**Launch details that change the command**

- Interactive and ACP launches use `/bin/sh -c <script> aether-run-supervisor` with any terminal argv passed positionally. ACP starts separately through a managed exec, normally under `acp-keeper`. The scheduler appends selected effort to Copilot's ACP command. Plain Background runs its argv on the primary PTY. ([`internal/scheduler/scheduler.go:1522-1541`][src-32], [`internal/scheduler/supervisor.go:26-51`][src-33], [`internal/scheduler/acp_keeper_ahead.go:26-64`][src-34], [`internal/harness/harness.go:729-731`][src-35], [`internal/scheduler/driver.go:55-63`][src-36])
- Cloudfield pins three adapters, [claude-agent-acp 0.86.0](https://registry.npmjs.org/@agentclientprotocol/claude-agent-acp/0.86.0), [codex-acp 2.13.0](https://registry.npmjs.org/@agentclientprotocol/codex-acp/2.13.0) and [pi-acp 0.0.34](https://registry.npmjs.org/pi-acp/0.0.34). The other five shipped ACP commands invoke the CLI directly. For Claude and Codex, Cloudfield can populate an empty `CLAUDE_CODE_EXECUTABLE` or `CODEX_PATH` through a shell wrapper. It compares the local CLI against 2.1.287 or 0.172.0 respectively, using installed metadata or a bounded version probe, leaving selection to the adapter if too old. These values do not identify the running versions. ([`internal/harness/acp.go:46-65`][src-37], [`internal/harness/acp.go:114-143`][src-38], [`docs/enhanced-sessions.md:11-25`][src-39])
- Standard Codex starts `codex app-server --listen U` with the instruction arguments, then attaches the terminal above. `U` is the Unix socket URI under the temporary directory. Cloudfield runs `codex-bridge` to follow the thread. The wrapper rejects parsed versions below 0.131.0 and passes unrecognized version strings through. It needs the staged binary even when conflict coordination is off. ([`internal/scheduler/launch.go:723-728`][src-40], [`internal/scheduler/launch.go:775-780`][src-41], [`internal/codexapp/launch.go:25-36`][src-42], [`internal/codexapp/launch.go:47-63`][src-43], [`internal/codexapp/launch.go:100-159`][src-44], [`internal/scheduler/codex_driver.go:290-318`][src-45])
- Server definitions win over member definitions, then shipped profiles. A member definition requires its own account and matching Standard and Background executables. ACP can use another executable. A replacement loses managed Standard status, wake, instruction flags, switching and side questions. The CLI splits templates on whitespace and defaults to `<name> T` and `<standard executable> -p T`. The reserved `custom` entry has no command by itself. An argv-only server override can retain the shipped `EnhancedDefault` flag. The `fake` fixture can take a non-ACP command from `CLOUDFIELD_FAKE_AGENT`. ([`cmd/aether/agent.go:277-311`][src-46], [`internal/scheduler/scheduler.go:214-234`][src-47], [`internal/scheduler/scheduler.go:1411-1463`][src-48], [`internal/harness/harness.go:112-142`][src-49], [`internal/harness/harness.go:193-205`][src-50], [`internal/harness/harness.go:825`][src-51], [`docs/harnesses.md:1169-1194`][src-52], [`internal/scheduler/launch.go:1030-1035`][src-53])
- Profile ACP modes travel separately. Cloudfield requests `bypassPermissions` for Claude, `agent-full-access` for Codex, `yolo` for Gemini or a configured `--acp-mode` for custom. A recorded mode can replace that on restore. Adoption skips the change. A matching Enhanced VM spare can already have its process running before the conversation opens. ([`docs/enhanced-sessions.md:13-23`][src-54], [`internal/scheduler/acp_driver.go:1041-1048`][src-55], [`internal/scheduler/acp_driver.go:1530-1545`][src-56], [`docs/enhanced-sessions.md:163-167`][src-57], [`internal/scheduler/spare.go:151-160`][src-58])

## Standard turns and mail

An inbox hook tells the agent to check its inbox. An idle wake starts a turn. A lifecycle reporter supplies turn boundaries. These capabilities vary independently. The table assumes conflict coordination is on. `D` is the session directory, `/run/cloudfield` in a new Docker container or `/run/aether` in a VM. Cloudfield appends separate status arguments, then instruction arguments, then native hook arguments. ([`internal/harness/capabilities.go:13-30`][src-59], [`internal/scheduler/coordination.go:156-190`][src-60], [`internal/scheduler/coordination.go:448-453`][src-61], [`internal/coordtransport/paths.go:13-19`][src-62], [`internal/scheduler/launch.go:775-780`][src-41], [`internal/harness/native.go:33-38`][src-63])

| Agent | Turn status | Mail and launch additions | Evidence |
|---|---|---|---|
| `claude` | Start and end | One `--settings D/claude-settings.json` merges status and inbox hooks. Async wake at SessionStart and Stop, including before a first task. Escape suspends wake until a turn completes. | [`internal/harness/native_claude.go:13-59`][src-64], [`internal/agentstatus/agentstatus.go:180`][src-65], [`docs/harnesses.md:1212-1223`][src-66] |
| `codex` | Working, asking, idle, failed | No hooks. Cloudfield sends mail notices to a connected thread with `turn/start` when idle or `turn/steer` while working. | [`internal/scheduler/codex_driver.go:113-131`][src-67], [`internal/scheduler/codex_driver.go:182-197`][src-68], [`internal/scheduler/codex_driver.go:384-436`][src-69], [`internal/codexapp/client.go:192-224`][src-70] |
| `pi`, `omp` | Start and end via `-e D/status.ts` | Boundary notices and idle main-session wake via `-e D/aether.ts` for pi or `-e D` for omp. The reporter waits for settlement or idle. Extension opt-outs can suppress hooks. | [`internal/harness/harness.go:614-617`][src-71], [`internal/harness/harness.go:663-665`][src-72], [`internal/agentstatus/agentstatus.go:320`][src-73], [`internal/agentstatus/status.ts:139-191`][src-74], [`internal/harness/native.go:64-87`][src-75], [`docs/harnesses.md:1217-1229`][src-76] |
| `opencode` | Start and end via plugin | Boundary notices and main-session idle wake after first turn. Managed wrapper reads `--version`. Major 1 loads JSON config. Major 2 discovers plugins, removes `--model`, inserts `--standalone`. Other majors exit 64. `OPENCODE_PURE=1` or `true` skips wrapper and reporter. | [`internal/harness/native_opencode.go:22-87`][src-77], [`internal/harness/native_opencode.go:123-145`][src-78], [`docs/harnesses.md:1219-1230`][src-79] |
| `copilot` | None | Managed `--plugin-dir D` for boundary notices, typed idle wake. | [`internal/harness/native.go:90-101`][src-80], [`internal/harness/harness.go:727`][src-81] |
| `gemini`, `cursor` | None | Optional hand-installed boundary hooks, typed idle wake even without them. | [`docs/harnesses.md:699-719`][src-82], [`docs/harnesses.md:1232-1243`][src-83] |
| `antigravity`, custom | None packaged | Explicit inbox reads. No managed hook or typed wake. | [`docs/harnesses.md:1344-1352`][src-84], [`docs/harness-integration.md:40-64`][src-85], [`internal/harness/harness.go:804-825`][src-86] |

**Typed wake** pastes an unread count and inbox instructions, omitting bodies, then submits after 200 ms. Automatic delivery needs bracketed paste, 3 s of output quiet, 10 s without input, no recorded pending request and a running agent. A controller normally gets 45 s to act. Dismissal suppresses that notice across restarts and leaves the mail unread. Mail to a subsession under human control waits until release. An active `inbox --wait` takes delivery itself. ([`docs/harnesses.md:1232-1307`][src-87], [`internal/scheduler/typed_wake.go:91-127`][src-88])

## Prompts, wakes and outcomes

- **People.** A controller's message goes directly to the agent. Other messages normally wait up to 45 s for a decision. Standard writes through the PTY, with bracketed paste where enabled. OpenCode uses two carriage returns. Reported terminal input requests can block injection. Codex uses its thread when connected, falling back to the terminal path for a person's message if client or thread is absent. Mail has no such Codex fallback. ([`docs/terminal.md:175-218`][src-89], [`internal/scheduler/held.go:273-299`][src-90], [`internal/harness/harness.go:693-695`][src-91], [`internal/harness/harness.go:833-837`][src-92], [`internal/scheduler/codex_driver.go:98-131`][src-93])
- **Enhanced.** Cloudfield checks the protocol version at `initialize` and reads advertised capabilities. An idle prompt starts a turn. During a turn, explicit steering with advertised support uses `_session/steering`, otherwise input queues. If a steer unexpectedly starts its own turn Cloudfield cancels it and warns against duplicate delivery. Dashboard Enter steers where available. `Mod+Shift+Enter` queues. `cfd message` queues during a turn unless `--steer` applies. Enhanced can send supported images as content. Standard sends attachment paths. ([`internal/acphost/conn.go:292-334`][src-94], [`internal/acphost/conn.go:38`][src-95], [`internal/acphost/turn.go:158-189`][src-96], [`internal/acphost/turn.go:271-307`][src-97], [`docs/enhanced-sessions.md:464-480`][src-98], [`docs/enhanced-sessions.md:509-526`][src-99], [`docs/terminal.md:220-228`][src-100])
- **Mail.** Delivery is at least once. `cloudfield-internal inbox` prints the oldest frozen batch and saves its token. The next read acknowledges that batch. Repeat until the result is empty. Enhanced coalesces new unread mail into one idle prompt per set per opening, even when steering is available. Protection, pause, switching and human control of a subsession defer the prompt. The Enhanced idle check requires no active turn or queued prompt on a live session. A sleeping Standard VM wakes before terminal delivery. Background gets no mail wake. ([`docs/coordination.md:314-338`][src-101], [`docs/enhanced-sessions.md:865-879`][src-102], [`docs/enhanced-sessions.md:905-908`][src-103], [`internal/scheduler/acp_session.go:479-528`][src-104], [`internal/scheduler/acp_session.go:577-603`][src-105], [`docs/enhanced-sessions.md:1260-1263`][src-106])
- **Waits.** A waiting report can give `--until` conditions. The first resolution triggers a wake. A condition wake undelivered for five minutes or unread mail left without a turn for ten minutes after applicable holds can surface as `wait broken`. VM sleep preserves processes but can delay their timers. Cloudfield keeps Enhanced Claude awake for recognized pending wakeups. ([`docs/failure-handling.md:97-111`][src-107], [`docs/failure-handling.md:159-170`][src-108], [`docs/failure-handling.md:2273-2279`][src-109])
- **Status.** `run.status` tracks lifecycle. `run.report` supplies transient working or waiting signals, while `coord.report` records the durable outcome. Interactive success or failure becomes reviewable at a settled turn boundary and leaves the session open. A turn ending without a report can park as waiting. ACP handles both turn boundaries in either mode. Plain Background has no lifecycle reporter. Standard agents without a reporter rely on silence and file activity. Enhanced measures progress by turn phase, excluding history replay and option updates. ([`docs/harnesses.md:1356-1365`][src-110], [`internal/events/event.go:26-27`][src-111], [`docs/coordination.md:2138-2165`][src-112], [`internal/scheduler/liveness.go:82-105`][src-113], [`docs/failure-handling.md:3176-3208`][src-114])
- **Missing reports.** Standard Claude can hold Stop once. Standard Codex checks the last completed turn for an agent message before prompting once. Enhanced can add one reminder after `end_turn`. A queued follow-up, pending request, active background work or controller can prevent that reminder. Other Standard agents and Background get none. ([`docs/coordination.md:2167-2201`][src-115], [`docs/enhanced-sessions.md:881-900`][src-116], [`internal/scheduler/acp_turn.go:252-276`][src-117])
- **Events.** ACP records typed items including messages, thoughts, plans, tool calls, requests, notices, turn boundaries and resets. It also publishes tool activity as `run.agent`. Only non-ACP Background goes through the PTY output adapter manager. Its one registered key is `claude`, even for an override under that name. It parses session, tool, Task, result and cost events and forwards result text. Even `codex exec --json` has no matching parser here. Unparsed output still has terminal and diff history. ([`internal/acphost/items.go:14-35`][src-118], [`internal/scheduler/acp_driver.go:2000-2008`][src-119], [`internal/events/event.go:77-83`][src-120], [`internal/adapter/manager.go:165-179`][src-121], [`internal/adapter/manager.go:246-257`][src-122], [`internal/adapter/adapter.go:1-13`][src-123], [`internal/adapter/adapter.go:33-46`][src-124], [`internal/adapter/claude.go:86-153`][src-125])
- **Work after a prompt.** Enhanced Claude tracks background agents, workflows and commands. The guide’s summary table omits a narrower OpenCode case. Cloudfield also requests child status updates for OpenCode 2 and can stay in `waiting-agents` through completion. The guide excludes major 1. Autonomous follow-ups without a result settle after 2 minutes of quiet or 15 with an open tool. Cloudfield omits ACP subagent capability for Claude and Codex. Codex spawns appear as tool calls without nested work. It dismisses asynchronous Codex questions with a notice. Ordinary questions can still pause a turn. ([`docs/harnesses.md:30-44`][src-126], [`internal/acphost/session.go:453-459`][src-127], [`internal/acphost/conn.go:299-306`][src-128], [`internal/scheduler/acp_driver.go:1388-1393`][src-129], [`docs/enhanced-sessions.md:810-822`][src-130], [`docs/enhanced-sessions.md:838-863`][src-131], [`docs/enhanced-sessions.md:1282-1294`][src-132])

## What resumes

| Record | Contents and lifetime |
|---|---|
| Terminal | `<data-dir>/transcripts/<run_id>.cast` records output only. Earlier incarnations can have separate segments. Close, checkout cleanup and archive keep the recording. Session deletion removes it. ([`internal/server/server.go:439`][src-133], [`internal/ptyhost/ptyhost.go:630-649`][src-134], [`internal/ptyhost/transcript.go:75`][src-135], [`internal/ptyhost/transcript.go:636-637`][src-136], [`docs/terminal.md:630-645`][src-137]) |
| ACP transcript | Enhanced and ACP Background add `<data-dir>/transcripts/<run_id>.items.jsonl`. Cloudfield retains the item log until deletion, with no overall age or size limit. Individual items can shrink. Injected instruction text is excluded. ([`docs/privacy.md:379-390`][src-138], [`docs/enhanced-sessions.md:1275-1278`][src-139], [`internal/acphost/items.go:282-312`][src-140], [`internal/scheduler/acp_driver.go:1782-1794`][src-141]) |
| Agent conversation | Cloudfield saves the agent's ID separately. It has targeted home cleanup for Claude (`~/.claude/projects`, `file-history`), Codex (`~/.codex/sessions`, `archived_sessions`), pi (`~/.pi/agent/sessions`) and omp (`~/.omp/agent/sessions`, `blobs`). Deletion checks UUID, file birth time and other references. Shared files and other agents' home histories can remain. On Docker a shared omp account uses the account owner's store. ([`internal/scheduler/report.go:74`][src-142], [`internal/scheduler/acp_driver.go:1559`][src-143], [`docs/privacy.md:488-521`][src-144]) |
| VM storage | Session disks can separately hold databases and indexes for Codex, OpenCode, Cursor, omp, Copilot and Antigravity. They survive resume until deletion. Workspace overrides can change placement. The omp session and blob directories normally remain in the member home. Losing an Isolated sandbox can lose its private conversation copy. ([`docs/harnesses.md:895-924`][src-145], [`docs/harnesses.md:970-977`][src-146], [`internal/scheduler/terminal_agent.go:47-53`][src-147]) |

**Standard.** Agent exit leaves a login shell. Messages queue across a server restart until Cloudfield starts the agent again. Mail alone cannot start it there. A manually started CLI runs outside that tracking. `cfd resume <session-id>` needs a usable recorded ID and a resume template to reopen the conversation. `cfd session conversation <session-id> new` replaces the shell with a fresh agent. ([`docs/terminal.md:248-297`][src-148], [`docs/terminal.md:328-340`][src-149], [`internal/scheduler/terminal_agent.go:28-45`][src-150])

| Standard cold start | What Cloudfield can do |
|---|---|
| Claude, Codex, omp | Run `claude --dangerously-skip-permissions --resume ID`, `codex --remote U resume ID` or `omp --auto-approve --resume=ID`. Each can take a first prompt. ([`internal/harness/harness.go:498`][src-151], [`internal/harness/harness.go:578`][src-152], [`internal/harness/harness.go:646`][src-153], [`internal/scheduler/mode_switch.go:405-437`][src-154], [`docs/terminal.md:356-374`][src-155]) |
| OpenCode, pi | OpenCode has `opencode --session=ID` but Cloudfield records no Standard conversation ID. pi can report an ID but has no resume template. Both return to a shell. ([`internal/harness/harness.go:682`][src-156], [`docs/terminal.md:375-376`][src-157]) |
| Copilot, Gemini, Cursor, Antigravity, custom | Return to a shell. No managed conversation restart. ([`docs/terminal.md:342-356`][src-158], [`docs/terminal.md:377-381`][src-159]) |

**Enhanced.** On a server restart Cloudfield first tries to adopt the running agent through its keeper. Adoption preserves in-flight work, open requests and queued delivery. An exited or incompatible keeper, overflow beyond 32 MiB while detached or an incomplete open can force a fresh process. A reattach timeout instead leaves the keeper available for retry. Interrupted turns can need a new message. Check delivery state before resending. A killed agent or lost conversation can trigger one automatic restart, with a five-minute guard against repetition. ([`docs/enhanced-sessions.md:910-982`][src-160], [`docs/enhanced-sessions.md:995-1021`][src-161])

With a saved ID, the ACP host tries advertised `session/resume`, then advertised `session/load` on absence or failure. It discards duplicate history replay. Refusal of supported restoration normally parks the interactive session with `conversation_error` and holds new messages. Choose `cfd session conversation <session-id> retry` or `new`. Choosing `new` attaches a brief with prior work to the first prompt. Cloudfield can open a new conversation automatically if it has no ID, the agent advertised neither method or the failed conversation was verifiably empty. A readable item log does not guarantee a resumable conversation. ([`internal/acphost/session.go:540-584`][src-162], [`internal/acphost/conn.go:354-373`][src-163], [`internal/scheduler/acp_driver.go:1052`][src-164], [`docs/enhanced-sessions.md:1033-1063`][src-165], [`docs/enhanced-sessions.md:1094-1126`][src-166])

**Background.** A surviving PTY can reattach. An adopted ACP turn still in flight runs on. If restoration finds an interrupted turn, Cloudfield sends a continuation prompt. Refusal of an advertised restore method with no successful alternative can end the job. If neither method is advertised after process loss, a reset can lead to resubmission of the original task ([`internal/scheduler/acp_background_test.go:516–554`][src-167], [`internal/acphost/session.go:539–581`][src-168]). An already recorded end can settle without another prompt. ACP maps `end_turn` to success and other settled stops to failure. Finalization attempts commit and publish, gives a kill or recorded terminal outcome priority over exit code and normally destroys the sandbox. Ended Background sessions cannot reopen. Start a new session on the branch. ([`docs/enhanced-sessions.md:1124-1126`][src-169], [`internal/scheduler/recovery.go:1419-1429`][src-170], [`internal/scheduler/driver.go:34-40`][src-171], [`internal/scheduler/acp_driver.go:1682-1689`][src-172], [`internal/scheduler/acp_turn.go:87-94`][src-173], [`internal/scheduler/acp_turn.go:150-167`][src-174], [`internal/scheduler/supervise.go:191-240`][src-175], [`internal/scheduler/supervise.go:314-338`][src-176], [`docs/failure-handling.md:3005-3013`][src-177])

**Sleep, close and switch.** Docker idle sleep is limited to eligible Enhanced Claude sessions, excluding those started Standard. VMs can sleep with any interactive agent and preserve processes. A kept Standard or mode-switched Docker container stays paused on close. A cold start or replacement must reopen the conversation. Only shipped Claude and omp switch live. `cfd session switch <session-id> --mode enhanced` or `--mode standard` requires a recorded conversation and the target command. Switching interrupts the turn and leaves a gap in the ACP timeline. A failed switch attempts rollback. ([`docs/failure-handling.md:2052-2082`][src-178], [`docs/failure-handling.md:2222-2235`][src-179], [`docs/failure-handling.md:3086-3092`][src-180], [`docs/failure-handling.md:3116-3129`][src-181], [`docs/enhanced-sessions.md:1196-1246`][src-182])

## Side questions

`/btw` runs a second process in the sandbox, outside the main conversation. Cloudfield checks for **Enhanced mode**, a supported profile, a conversation ID and a live, unpaused session. ACP Background fails the mode check. One pending question per session, two-minute timeout, 8 KiB question and 128 KiB answer. The panel shows the newest 100 entries from the separate `side_questions` table. History is drawn from the last 20 answers filtered to this conversation. Restart fails pending requests. ([`docs/enhanced-sessions.md:528-556`][src-183], [`internal/scheduler/side_question.go:22-28`][src-184], [`internal/scheduler/side_question.go:45-99`][src-185], [`internal/protocol/side_question.go:11-18`][src-186], [`internal/store/side_questions.go:67-98`][src-187], [`internal/sshd/side_question.go:22-24`][src-188], [`internal/sshd/side_question.go:87-116`][src-189], [`internal/server/server.go:971`][src-190])

- **Claude** uses `claude-agent-acp --cli -p --resume ID --no-session-persistence --input-format stream-json --output-format stream-json --verbose --settings {"disableAllHooks":true} --strict-mcp-config`. Cloudfield sends `initialize` then `side_question` control requests with question and history. ([`internal/harness/harness.go:503-506`][src-191], [`internal/harness/acp.go:100-111`][src-192], [`internal/scheduler/side_question.go:149-198`][src-193])
- **omp** uses a Cloudfield wrapper under `timeout -k 5 120` that requires at least 19.2.0 and runs `omp --mode=rpc --no-session --no-tools --no-extensions --no-skills --no-rules --no-context-files --no-title --system-prompt <instructions>`. The `btw` request carries up to 256 top-level chat messages within 32 KiB since the last reset or return from Standard, plus up to 32 KiB of complete side exchanges. It excludes tool output and attachments. ([`internal/harness/acp.go:93-111`][src-194], [`internal/harness/harness.go:638-641`][src-195], [`internal/scheduler/side_question_omp.go:19-35`][src-196], [`internal/scheduler/side_question_omp.go:65-121`][src-197])

## Coordination instructions

Cloudfield builds a role card, co-author rule and team memory brief. With workspace knowledge enabled, a context pack replaces the brief. The card asks for one report per completed turn. A wake-capable card includes `waiting`. Otherwise it directs the agent to wait in-turn with `cloudfield-internal inbox --wait 30`. Background omits `answered`, `waiting` and `needs-input`. With `--conflict-coordination=false` the card drops reporting and peer guidance. The transport and instruction routes remain. Standard loses managed hooks and lifecycle reporting. ACP still tracks turns. ([`docs/coordination.md:776-786`][src-198], [`internal/scheduler/coauthors.go:38-78`][src-199], [`internal/coordhooks/guide.go:213-244`][src-200], [`docs/coordination.md:824-844`][src-201], [`internal/scheduler/coordination.go:119-141`][src-202], [`internal/scheduler/coordination.go:159-190`][src-203], [`internal/scheduler/launch.go:715-728`][src-204], [`internal/scheduler/launch.go:765-770`][src-205])

| Route | Delivery |
|---|---|
| Standard and CLI Background | Claude, pi and omp append `--append-system-prompt <text>`. Codex gets `-c developer_instructions=<JSON string>`, prepending readable top-level instructions from `~/.codex/config.toml`. For Standard these go to the app-server. ([`docs/harnesses.md:1119-1134`][src-206], [`internal/scheduler/coauthors.go:112-139`][src-207], [`internal/harness/harness.go:933-938`][src-208], [`internal/scheduler/launch.go:775-780`][src-41]) |
| Same modes, file delivery | OpenCode receives `D/instructions.md` via `OPENCODE_CONFIG_CONTENT`. Copilot receives `D/aether.instructions.md` via `COPILOT_CUSTOM_INSTRUCTIONS_DIRS`. ([`internal/harness/harness.go:703-708`][src-209], [`internal/harness/harness.go:735-738`][src-210]) |
| Same modes, task delivery | Gemini, Cursor, Antigravity, custom and overrides receive instructions after the task. No task or no placeholder means no delivery by that route. With or without a pack this route sets wake false in the card builder, even for Gemini and Cursor. Without a pack it also passes an empty run ID. Check live capabilities with `cloudfield-internal skill`. ([`internal/scheduler/launch.go:1045-1053`][src-211], [`internal/scheduler/launch.go:1081-1090`][src-212], [`internal/harness/harness.go:868-881`][src-213], [`docs/harnesses.md:1129-1143`][src-214], [`internal/scheduler/scheduler.go:1443-1454`][src-215]) |
| Enhanced and ACP Background | Claude gets `_meta.systemPrompt.append`. Others get the task plus instructions or, if taskless, pending instructions with the first message. Compaction can lose prompt-only context. On reopen Cloudfield can refresh a pack. Adoption can record the pack without sending new text to a running agent. ([`internal/acphost/session.go:510-523`][src-216], [`internal/scheduler/acp_driver.go:1282-1286`][src-217], [`internal/scheduler/acp_driver.go:1603-1630`][src-218], [`docs/enhanced-sessions.md:1265-1273`][src-219], [`docs/knowledge.md:363-380`][src-220]) |

For a delivery trace, inspect `session instructions` in `cfd timeline <workspace>`. A session-start hook can repeat the last available pack on resume or compaction. ([`docs/coordination.md:871-875`][src-221], [`docs/knowledge.md:351-361`][src-222])

## Subsessions

A Cloudfield subsession has fresh context, a sandbox, checkout and branch based on the parent's published commit. It inherits extra repositories and excludes uncommitted changes and parent transcript. Native subagents operate within the agent's session. `cloudfield-internal subsession options` lists choices. `cloudfield-internal subsession fetch --run-id <run-id>` copies the child branch to `refs/remotes/children/<run-id>`. ([`docs/coordination.md:1719-1735`][src-223], [`docs/coordination.md:1743-1783`][src-224], [`docs/coordination.md:1810-1815`][src-225], [`docs/teams.md:1355-1362`][src-226])

- **Eligibility.** One level. Background, ended and handed-off parents are refused, as are disabled subsessions. The default child uses Enhanced when installed, else Standard, except that shipped Antigravity requires Background and cannot parent. The Standard wake check consults shipped capabilities. It exempts custom names and server overrides, so admission alone cannot establish working idle delivery. ([`internal/children/policy.go:48-65`][src-227], [`internal/children/accounts.go:277-289`][src-228], [`internal/harness/capabilities.go:70-79`][src-229], [`internal/scheduler/launch.go:1126-1134`][src-230])
- **Scheduling.** A child using the same agent defaults to the parent’s account. Other agents default to the owner’s. The busy limit defaults to eight per parent. Excess work queues. Unfinished children can hold a parked parent in `waiting-agents` and prevent success. Closing the parent stops working children and cancels queued ones. Pausing it leaves them running. ([`docs/coordination.md:1763-1781`][src-231], [`docs/teams.md:1334-1346`][src-232], [`docs/coordination.md:1860-1887`][src-233])
- **Results.** Success, failure and blocked reports reach the parent's durable inbox. After 15 s without a newer turn or an active wait, a child still present can send a provisional result. Standard Claude and Codex supply last text, pi, omp and OpenCode supply `(none)`, and agents without lifecycle signals supply no turn end. Interrupted Claude and Codex turns can skip forwarding. ACP can forward the last message on normal completion, limits, refusal or error. If the child ends without a final report, the parent receives an end notice. ([`internal/scheduler/provisional.go:11-49`][src-234], [`internal/scheduler/acp_turn.go:67-86`][src-235], [`docs/harnesses.md:1377-1390`][src-236], [`docs/coordination.md:1820-1845`][src-237])

## Evidence limits

Primary references checked **2026-12-12**. [ACP v1 session setup](https://agentclientprotocol.com/protocol/v1/session-setup) describes capability-gated loading and history replay. Cloudfield’s optional `TestLiveAdapters` expects protocol 1, load, resume, list and steering from the two pinned Claude and Codex adapters. It checks the handshake and session opening without sending a prompt. I did not run it or establish the advertised capabilities of any installed agent. ([`internal/acphost/live_integration_test.go:17-29`][src-238], [`internal/acphost/live_integration_test.go:68-75`][src-239])

Unversioned primary sources checked on that date for individual arguments were [Claude system prompt](https://code.claude.com/docs/en/cli-reference), [Codex Unix socket transport](https://learn.chatgpt.com/docs/app-server), [pi argument parser](https://raw.githubusercontent.com/earendil-works/pi/main/packages/coding-agent/src/cli/args.ts), [omp print mode](https://omp.sh/docs/headless), [OpenCode run](https://opencode.ai/docs/cli/), [Copilot ACP](https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-command-reference), [Gemini interactive prompt](https://geminicli.com/docs/cli/cli-reference/) and [Antigravity print mode](https://antigravity.google/docs/cli/reference/). The [Cursor release announcement](https://forum.cursor.com/t/cursor-is-now-available-in-jetbrains-ides/153584) of 2026-03-04 shows `agent acp`. The [parameters URL](https://cursor.com/docs/cli/reference/parameters) redirected to unrelated documentation. The complete Cursor flag combinations rest on the Cloudfield profile alone.

No builds, agent executions, live account checks, product server probes or restart tests. Package manifests confirm adapter names and versions only. Exact CLI compatibility, hook firing, private protocol extensions, configured overrides and recovery of real conversations remain unverified. Installation, authentication, model selection, usage, MCP and permission policy are outside this appendix.

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/adapters.md#L3-L7
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch_run.go#L51-L64
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L830-L849
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/handlers.go#L172-L174
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1248-L1263
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L55-L71
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L44-L55
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/handlers.go#L466-L471
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L958-L974
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/memberhome/install.go#L65-L75
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L293-L295
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1404
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1021-L1041
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1868-L1881
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L875-L877
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L864-L887
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1039-L1053
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1664-L1693
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L484-L498
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L563-L571
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L100-L116
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L601-L617
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L632-L646
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L676-L682
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L721-L731
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L756-L764
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L783-L790
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L804-L810
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1145-L1178
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L244-L274
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1389
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1522-L1541
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/supervisor.go#L26-L51
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_keeper_ahead.go#L26-L64
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L729-L731
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L55-L63
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L46-L65
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L114-L143
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L11-L25
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L723-L728
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L775-L780
[src-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L25-L36
[src-43]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L47-L63
[src-44]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L100-L159
[src-45]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/codex_driver.go#L290-L318
[src-46]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/cmd/aether/agent.go#L277-L311
[src-47]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L214-L234
[src-48]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1411-L1463
[src-49]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L112-L142
[src-50]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L193-L205
[src-51]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L825
[src-52]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1169-L1194
[src-53]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1030-L1035
[src-54]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L13-L23
[src-55]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1041-L1048
[src-56]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1530-L1545
[src-57]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L163-L167
[src-58]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/spare.go#L151-L160
[src-59]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L13-L30
[src-60]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/coordination.go#L156-L190
[src-61]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/coordination.go#L448-L453
[src-62]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/coordtransport/paths.go#L13-L19
[src-63]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native.go#L33-L38
[src-64]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_claude.go#L13-L59
[src-65]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/agentstatus/agentstatus.go#L180
[src-66]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1212-L1223
[src-67]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/codex_driver.go#L113-L131
[src-68]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/codex_driver.go#L182-L197
[src-69]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/codex_driver.go#L384-L436
[src-70]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/client.go#L192-L224
[src-71]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L614-L617
[src-72]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L663-L665
[src-73]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/agentstatus/agentstatus.go#L320
[src-74]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/agentstatus/status.ts#L139-L191
[src-75]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native.go#L64-L87
[src-76]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1217-L1229
[src-77]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_opencode.go#L22-L87
[src-78]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_opencode.go#L123-L145
[src-79]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1219-L1230
[src-80]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native.go#L90-L101
[src-81]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L727
[src-82]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L699-L719
[src-83]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1232-L1243
[src-84]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1344-L1352
[src-85]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harness-integration.md#L40-L64
[src-86]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L804-L825
[src-87]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1232-L1307
[src-88]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/typed_wake.go#L91-L127
[src-89]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L175-L218
[src-90]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/held.go#L273-L299
[src-91]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L693-L695
[src-92]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L833-L837
[src-93]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/codex_driver.go#L98-L131
[src-94]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L292-L334
[src-95]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L38
[src-96]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L158-L189
[src-97]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/turn.go#L271-L307
[src-98]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L464-L480
[src-99]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L509-L526
[src-100]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L220-L228
[src-101]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L314-L338
[src-102]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L865-L879
[src-103]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L905-L908
[src-104]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_session.go#L479-L528
[src-105]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_session.go#L577-L603
[src-106]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1260-L1263
[src-107]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L97-L111
[src-108]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L159-L170
[src-109]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L2273-L2279
[src-110]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1356-L1365
[src-111]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/events/event.go#L26-L27
[src-112]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L2138-L2165
[src-113]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/liveness.go#L82-L105
[src-114]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L3176-L3208
[src-115]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L2167-L2201
[src-116]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L881-L900
[src-117]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L252-L276
[src-118]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/items.go#L14-L35
[src-119]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L2000-L2008
[src-120]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/events/event.go#L77-L83
[src-121]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/adapter/manager.go#L165-L179
[src-122]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/adapter/manager.go#L246-L257
[src-123]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/adapter/adapter.go#L1-L13
[src-124]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/adapter/adapter.go#L33-L46
[src-125]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/adapter/claude.go#L86-L153
[src-126]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L30-L44
[src-127]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L453-L459
[src-128]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L299-L306
[src-129]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1388-L1393
[src-130]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L810-L822
[src-131]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L838-L863
[src-132]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1282-L1294
[src-133]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/server.go#L439
[src-134]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/ptyhost/ptyhost.go#L630-L649
[src-135]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/ptyhost/transcript.go#L75
[src-136]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/ptyhost/transcript.go#L636-L637
[src-137]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L630-L645
[src-138]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/privacy.md#L379-L390
[src-139]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1275-L1278
[src-140]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/items.go#L282-L312
[src-141]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1782-L1794
[src-142]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/report.go#L74
[src-143]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1559
[src-144]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/privacy.md#L488-L521
[src-145]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L895-L924
[src-146]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L970-L977
[src-147]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/terminal_agent.go#L47-L53
[src-148]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L248-L297
[src-149]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L328-L340
[src-150]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/terminal_agent.go#L28-L45
[src-151]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L498
[src-152]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L578
[src-153]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L646
[src-154]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/mode_switch.go#L405-L437
[src-155]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L356-L374
[src-156]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L682
[src-157]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L375-L376
[src-158]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L342-L356
[src-159]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L377-L381
[src-160]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L910-L982
[src-161]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L995-L1021
[src-162]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L540-L584
[src-163]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L354-L373
[src-164]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1052
[src-165]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1033-L1063
[src-166]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1094-L1126
[src-167]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_background_test.go#L516-L554
[src-168]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L539-L581
[src-169]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1124-L1126
[src-170]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/recovery.go#L1419-L1429
[src-171]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/driver.go#L34-L40
[src-172]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1682-L1689
[src-173]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L87-L94
[src-174]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L150-L167
[src-175]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/supervise.go#L191-L240
[src-176]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/supervise.go#L314-L338
[src-177]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L3005-L3013
[src-178]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L2052-L2082
[src-179]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L2222-L2235
[src-180]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L3086-L3092
[src-181]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/failure-handling.md#L3116-L3129
[src-182]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1196-L1246
[src-183]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L528-L556
[src-184]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/side_question.go#L22-L28
[src-185]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/side_question.go#L45-L99
[src-186]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/protocol/side_question.go#L11-L18
[src-187]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/store/side_questions.go#L67-L98
[src-188]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/side_question.go#L22-L24
[src-189]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/sshd/side_question.go#L87-L116
[src-190]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/server.go#L971
[src-191]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L503-L506
[src-192]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L100-L111
[src-193]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/side_question.go#L149-L198
[src-194]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L93-L111
[src-195]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L638-L641
[src-196]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/side_question_omp.go#L19-L35
[src-197]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/side_question_omp.go#L65-L121
[src-198]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L776-L786
[src-199]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/coauthors.go#L38-L78
[src-200]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/coordhooks/guide.go#L213-L244
[src-201]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L824-L844
[src-202]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/coordination.go#L119-L141
[src-203]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/coordination.go#L159-L190
[src-204]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L715-L728
[src-205]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L765-L770
[src-206]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1119-L1134
[src-207]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/coauthors.go#L112-L139
[src-208]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L933-L938
[src-209]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L703-L708
[src-210]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L735-L738
[src-211]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1045-L1053
[src-212]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1081-L1090
[src-213]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L868-L881
[src-214]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1129-L1143
[src-215]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1443-L1454
[src-216]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L510-L523
[src-217]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1282-L1286
[src-218]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1603-L1630
[src-219]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1265-L1273
[src-220]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/knowledge.md#L363-L380
[src-221]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L871-L875
[src-222]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/knowledge.md#L351-L361
[src-223]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1719-L1735
[src-224]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1743-L1783
[src-225]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1810-L1815
[src-226]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L1355-L1362
[src-227]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/policy.go#L48-L65
[src-228]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/children/accounts.go#L277-L289
[src-229]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/capabilities.go#L70-L79
[src-230]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1126-L1134
[src-231]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1763-L1781
[src-232]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/teams.md#L1334-L1346
[src-233]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1860-L1887
[src-234]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/provisional.go#L11-L49
[src-235]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L67-L86
[src-236]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1377-L1390
[src-237]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/coordination.md#L1820-L1845
[src-238]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/live_integration_test.go#L17-L29
[src-239]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/live_integration_test.go#L68-L75
