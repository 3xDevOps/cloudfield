# Spike a: a wake turn with no shell in each supported agent's adapter

Checkout: `77f8ddec7`. Scratch work: `/tmp/spike-a/` only; no file in the repository was changed.

## Answer

The Assistant runs two agents, Claude Code and Codex (READ `internal/assistant/agents.go:12`, `internal/scheduler/assistant_container.go:158`).

- **Claude Code (claude-agent-acp 0.86.0): works.** One `session/new` with `_meta.claudeCode.options.tools = []` gets a model request whose only tool is the Cloudfield MCP tool. Another session in the same adapter process, opened before or after it without that option, still gets the full 27-tool set. Shell, file, web, subagent, skill and cron tools are **not offered** to the model at all. `settingSources: ["project"]` drops the user-level `CLAUDE.md` and keeps the project one. `settings.autoMemoryEnabled: false` or `env.CLAUDE_CODE_DISABLE_AUTO_MEMORY` removes the memory section, per session. (RAN)
- **Codex (codex-acp 2.13.0 with @openai/codex 0.172.0): works with a change.** codex-acp takes Codex configuration only for the whole process, from the `CODEX_CONFIG` environment variable. `session/new` carries no tool or config option, so a wake turn needs its own adapter process. With feature flags, `web_search = "disabled"`, `agents.enabled = false` and a `model_catalog_json` copy of the model entry without `apply_patch_tool_type`, the shell (`exec_command`, `write_stdin`), `apply_patch`, web search, `view_image`, goals, sleep and every multi-agent tool are **not offered** (RAN). Some built-in tools stay on, and no setting found removes them: `request_user_input`, `list/read_mcp_resource(s)`, `tool_search` (gpt-5.5) or the code-mode `exec` JavaScript tool (gpt-6.x). Through those, the model reaches the Cloudfield MCP tools as deferred tools. The user-level `~/.codex/AGENTS.md` is loaded in every configuration tried, so it stays out only if the wake process's home has no such file (RAN).

## What was run

### How the Assistant starts each agent (READ)

- **Adapters, pinned by the registry.** `internal/harness/acp.go:52-53` pins `@agentclientprotocol/claude-agent-acp` 0.86.0 (CLI bundled by its Agent SDK, 2.1.287) and `@agentclientprotocol/codex-acp` 2.13.0 (with `@openai/codex` 0.172.0). The scheduler installs them into the member's install directory with `npm install` (`internal/scheduler/assistant_container.go:399-480`, deps `:486-492`).
- **Profiles.** `ACPArgs` / `ACPMode`: `claude-agent-acp` in `bypassPermissions` (`internal/harness/harness.go:491-493`), `codex-acp` in `agent-full-access` (`:568-570`).
- **Environment and policy.** `AssistantAdapter` builds the environment from the profile plus `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` (`internal/scheduler/assistant_host.go:29-52`). Managed settings: `/etc/claude-code/managed-settings.json` denies `ScheduleWakeup`, `CronCreate`; `/etc/codex` is empty (`internal/scheduler/assistant_container.go:38-55`).
- **One adapter process per conversation.** `openSession` starts one adapter exec per Assistant conversation (`internal/assistant/assistant.go:579-653`). The exec is started through `StartAssistantExec`, which calls `freshAssistantContainer`. That replaces the member's Assistant container and sweeps the home down to the sign-in files and resumable sessions, before every start (`internal/scheduler/assistant_host.go:54-71,145-207`; `internal/scheduler/assistant_home.go:20-31,52-131`).
- **Instructions.** They are `AGENTS.md` and `CLAUDE.md` written into the read-only cwd `/assistant` (`internal/assistant/assistant.go:520-528`).
- **Cloudfield's tools.** They are one stdio MCP server, `aether`, run as `/opt/aether/aether-server mcp --assistant`, passed in ACP `session/new` `mcpServers` (`internal/assistant/assistant.go:617-619`).
- **`session/new` `_meta`.** It carries only `systemPrompt.append` and, for Claude when `Config.ClaudeCode` is set, `claudeCode.emitRawSDKMessages` / `forwardSubagentText` (`internal/acphost/session.go:512-526`, sent at `internal/acphost/conn.go:343`). The Assistant's `acphost.Config` sets neither (`internal/assistant/assistant.go:614-625`).
- **Permissions.** Permission requests flow through acphost. For Claude, `DenyTools` refuses named tools at the permission callback, so the tool is offered and each call is refused (`internal/acphost/session.go:89-97,995-1020`; set at `internal/assistant/assistant.go:626-628`).
- **The eval's form for Claude.** It is `--tools "" --allowedTools mcp__aether --setting-sources project --permission-mode dontAsk` plus `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1` (`internal/assistant/eval/run.go:49-56`). The side question uses `claude-agent-acp --cli -p ... --tools ""` (`internal/scheduler/side_question.go:160-163`).

### Adapter source at the pinned versions (READ)

The tarballs were fetched with `curl` from registry.npmjs.org into `/tmp/spike-a/dl/`, without install scripts.

claude-agent-acp 0.86.0, `dist/acp-agent.js`:
- `:7002` `const sessionMeta = params._meta;`, `:7015` `const userProvidedOptions = sessionMeta?.claudeCode?.options;`
- `:7036-7037` `const tools = userProvidedOptions?.tools ?? (params._meta?.disableBuiltInTools === true ? [] : { type: "preset", preset: "claude_code" });`
- `:7115-7117` `settingSources: ["user", "project", "local"], ... ...userProvidedOptions,`: per-session options override the default, including `settingSources`, `settings`, `env`, `strictMcpConfig`, `allowedTools`.
- `:7159` `disallowedTools: [...(userProvidedOptions?.disallowedTools || []), ...disallowedTools]`
- `:298-360` `OPTION_REBUILDS_SESSION`: each session's options start its own Query (CLI) process.

@anthropic-ai/claude-agent-sdk 0.3.287:
- `sdk.mjs:136` maps `tools: []` to `--tools ""`, `settingSources` to `--setting-sources=`, `strictMcpConfig` to `--strict-mcp-config`.
- `sdk.d.ts:1630-1638`: "`[]` (empty array) - Disable all built-in tools".
- `sdk.d.ts:2240-2250`: "Pass `[]` to disable filesystem settings ... Must include `'project'` to load CLAUDE.md files".
- `sdk.d.ts:9111-9114`: `autoMemoryEnabled`: "When false, Claude will not read from or write to the auto-memory directory".

codex-acp 2.13.0, `dist/index.js`:
- `:60245-60285`: `startAcpServer` reads `process.env["CODEX_CONFIG"]` (JSON) once and gives it to every `CodexAcpClient`.
- `:45687-45699`: `newSession` sends `thread/start` with `config` built by `createSessionConfig` (`:45900-45960`) from that process config plus the ACP `mcpServers`. The only `_meta` it reads is for additional directories and custom instructions (`:45689`, `:45720-45727`).

### Runs (RAN)

Setup:
- **Node.** v24.11.1 downloaded to `/tmp/spike-a/node`.
- **Packages.** `npm install --ignore-scripts` of the pinned adapters, `@openai/codex@0.172.0`, and the SDK's platform package (Claude Code 2.1.287 binary, `manifest.json` version `2.1.287`). The installed `claude` and `codex` were never run.
- **User and home.** Every adapter ran as user `nobody`, with a new empty `HOME` / `CODEX_HOME` / `XDG_CONFIG_HOME` under `/tmp/spike-a/h-*` and made-up API keys.
- **Mock model.** Requests went to a local mock model (`/tmp/spike-a/scripts/mock.mjs`) on 127.0.0.1. The binaries were first checked to read the overrides: `ANTHROPIC_BASE_URL` appears in the fetched binary, and the repository's own real-agent suite uses `ANTHROPIC_BASE_URL` and Codex `openai_base_url` (`internal/server/realagents_integration_test.go:148,163`).
- **Client and MCP server.** A minimal ACP client (`/tmp/spike-a/scripts/client.mjs`) opened sessions with an `aether` stdio MCP server (`/tmp/spike-a/scripts/mcp.mjs`, one tool `aether_status`).
- **Marker files.** `PROJMARK-4410` was in the cwd's `CLAUDE.md` / `AGENTS.md`, and `USERMARK-7731` in the user-level `~/.claude/CLAUDE.md` / `~/.codex/AGENTS.md`.

**Claude, one adapter process, sessions opened in this order, mode `bypassPermissions`.** Tools are listed as the mock saw them in each session's first `/v1/messages` request:

```
full        ntools=27 markers=[PROJMARK-4410, USERMARK-7731]
  Agent,Bash,CronCreate,CronDelete,CronList,Edit,EnterPlanMode,EnterWorktree,ExitPlanMode,ExitWorktree,ListAgents,NotebookEdit,Read,ReportFindings,ScheduleWakeup,SendMessage,Skill,TaskCreate,TaskGet,TaskList,TaskStop,TaskUpdate,WebFetch,WebSearch,Workflow,Write,mcp__aether__aether_status
noshell     {tools:[], settingSources:["project"], strictMcpConfig:true, settings:{autoMemoryEnabled:false}}
            ntools=1 markers=[PROJMARK-4410]          tools: mcp__aether__aether_status
nosources   {tools:[], settingSources:[], strictMcpConfig:true, env:{CLAUDE_CODE_DISABLE_AUTO_MEMORY:"1"}}
            ntools=1 markers=[]                       tools: mcp__aether__aether_status
full-again  ntools=27 markers=[PROJMARK-4410, USERMARK-7731]   (same 27 tools)
```

**Second Claude process, one option at a time.** "memory" means the system prompt section "You have a persistent file-based memory at ...":

```
toolsonly        {tools:[]}                         ntools=1  user+project instructions, memory section present
memoff-settings  {settings:{autoMemoryEnabled:false}} ntools=27 memory section absent
memoff-env       {env:{CLAUDE_CODE_DISABLE_AUTO_MEMORY:"1"}} ntools=27 memory section absent
projectonly      {settingSources:["project"]}       ntools=27 PROJMARK only, USERMARK absent
disallowed       {disallowedTools:[Bash,Write,Edit,NotebookEdit]} ntools=25: those four gone, Glob and Grep added
```

No `session/request_permission` reached the client in any Claude session. A deny list adds `Glob`/`Grep` when `Bash` goes, so the allow form (`tools`) is the one to use.

**Codex.** One adapter process per configuration, mode `agent-full-access`. `codex features list` was run on the fetched binary under the same isolation (`shell_tool`, `unified_exec`, `view_image`, `multi_agent`, `goals`, `sleep_tool`, `apps`, `plugins` stable and on; `memories` stable and **off**). Tools offered in the first `/v1/responses` request:

```
A  mock-model, no CODEX_CONFIG:
   exec_command, write_stdin, view_image, web_search, multi_agent_v1/{spawn_agent,...}, get/create/update_goal,
   request_user_input, list_mcp_resources, list_mcp_resource_templates, read_mcp_resource, mcp__aether/aether_status
   A second session in the same process sent an unrecognised _meta key: same 13 tools (no per-session path).
C1 gpt-5.5, no restriction: apply_patch, create_goal, exec_command, get_goal, list_mcp_resource_templates,
   list_mcp_resources, read_mcp_resource, request_user_input, tool_search, update_goal, view_image, web_search, write_stdin
C2 gpt-5.5, restriction R + model_catalog_json without apply_patch_tool_type:
   list_mcp_resource_templates, list_mcp_resources, read_mcp_resource, request_user_input, tool_search
   ("Deferred tool namespaces: mcp__aether" in the developer message)
B1 gpt-6.2-astra, no restriction: additional_tools = clock/sleep, collaboration/{spawn_agent,...}, functions/{exec,
   request_user_input, request_user_input_async, send_message_to_user_async, wait}; exec's nested tools include
   apply_patch, exec_command, write_stdin, view_image, web__run, goals
B3 gpt-6.2-astra, restriction R: functions/{exec, request_user_input, request_user_input_async,
   send_message_to_user_async, wait}; nested: apply_patch, list/read MCP resources, clock__curr_time
B4 = B3 + model_catalog_json without apply_patch_tool_type: nested apply_patch gone
```

Restriction R, passed as `CODEX_CONFIG`:
- `web_search = "disabled"`, `agents.enabled = false`
- `skills.include_instructions = false`, `skills.bundled.enabled = false`
- `memories.use_memories = false`, `memories.generate_memories = false`
- `features`: `shell_tool`, `unified_exec`, `multi_agent`, `multi_agent_v2`, `goals`, `view_image`, `apps`, `plugins`, `image_generation`, `browser_use`, `computer_use`, `sleep_tool`, `tool_suggest`, `skill_search`, `hooks` and `memories` all false.

Effects:
- `PROJMARK-4410` and `USERMARK-7731` were present in every Codex request, R included.
- `skills_instructions` and `multi_agent_role` disappear with R (B3).

The key names come from the Codex configuration reference (DOC, https://learn.chatgpt.com/docs/config-file/config-reference, redirected from https://developers.openai.com/codex/config-reference): `features.shell_tool` "Enable command execution tools", `features.view_image`, `features.multi_agent`, `agents.enabled`, top-level `web_search` `disabled | cached | indexed | live`, `skills.include_instructions`, `skills.bundled.enabled`, `memories.use_memories`, `memories.generate_memories`, `mcp_servers.<id>.enabled_tools` / `disabled_tools`. The reference lists no key that removes `apply_patch`. `model_catalog_json` appears in the binary's strings, and B4 shows its effect. The catalog entry was copied from the catalog bundled in the fetched binary.

### Per session or per process (RAN for both)

- **Claude.** Restricted and unrestricted sessions alternate in one adapter process and keep their own tool sets, because each ACP session starts its own CLI process with its own options. A wake turn can be a second session on the conversation's adapter or a new adapter; either works.
- **Codex.** The configuration belongs to the adapter process. A wake turn, and the T-12 responder, each need their own `codex-acp` process started with their own `CODEX_CONFIG`. The rule to add for W-02, both agents: start the wake adapter as a second exec in the member's running Assistant container. Today `StartAssistantExec` replaces the container on every start (`internal/scheduler/assistant_host.go:54-71`), which would end a live conversation's adapter. Otherwise the wake runs only while no conversation adapter runs, which is E.6's queueing for the responder.

## What it means for the plan

- **W-02 (600): low; about 1,100.** The parts:
  - Claude is small: an options field in `acphost.Config` sent as `_meta.claudeCode.options` with `tools: []`, `settingSources`, `strictMcpConfig` and memory off.
  - Codex needs a second adapter process with a server-written `CODEX_CONFIG`. It also needs a per-model catalog entry without `apply_patch_tool_type`, taken from the pinned CLI and kept in step with `scripts/bump-agent-pins.sh`. A pin test must fail when a new Codex adds a tool to the wake's list.
  - It needs a second exec in the running Assistant container that does not replace it, or a stated rule that a wake waits for no conversation adapter.
  - It needs one mock-model test per agent that asserts the exact tool list of a wake's first request. The scripts here are the pattern; the repository's `mockmodel_integration_test.go` already records tool names.
- **W-01 (1,200): holds for Claude; about 1,400 with Codex.**
  - Claude memory and user files: per session (`settingSources` without `user`, `autoMemoryEnabled: false`).
  - Codex memory is off by default (`features.memories` off) and can be pinned off with `memories.*`.
  - Codex user-level `AGENTS.md` has no off switch. The rule to add: the wake process's `CODEX_HOME` holds no `AGENTS.md`, `config.toml` instructions, skills or hooks, as the start sweep leaves it (`internal/scheduler/assistant_home.go:52-95`), and the wake is checked to have read none.
  - Codex keeps tools no setting removes (`request_user_input*`, `send_message_to_user_async`, `wait`, MCP resource reads, and `tool_search` or the code-mode `exec`). W-01's statement "no turn has a shell or file-write tool" holds. "Each action is a Cloudfield tool call" holds only if the client answers `request_user_input` in a wake with a refusal; the rule to add is that answer.
- **T-12 (1,900): holds, plus about 150.** It reuses W-02's session kind. "Three tools only" is exact for Claude: `tools: []` plus a responder-only tool list from Cloudfield's own MCP server. For Codex it is three Cloudfield tools plus the built-ins above, so T-12 needs the same refusal of `request_user_input` and a test that the responder's MCP server lists only its three tools.

## Not tested

- **Codex calling the MCP tool with the restriction on.** The mock's scripted `custom_tool_call` of `exec` was not acted on by Codex (two tries), so these are READ from the tool description only:
  - that the code-mode `exec` reaches `aether_status` with R on;
  - that its V8 isolate has no file system, process or network access ("Evaluates the provided JavaScript code in a fresh V8 isolate").
  - The same holds for `tool_search` on gpt-5.5. What was shown is only that the MCP namespace is announced as deferred.
- **Claude calling the MCP tool in a restricted session.** Not driven. Only the tool list was shown.
- **Real models.** Tool lists depend on model metadata. Only `mock-model`, `gpt-5.5` and `gpt-6.2-astra` from the bundled catalog were tried, against a mock, never a vendor. Other models may add tools.
- **Paths not run:**
  - The adapters inside a real Assistant container, a VM, or the Cloudfield server.
  - `session/resume` / `session/load` of a restricted Claude session.
  - Codex `project_doc_max_bytes = 0` as a way to skip `AGENTS.md`.
- **Host managed settings.** The managed settings file on this host (`/etc/claude-code/managed-settings.d/`, `cleanupPeriodDays` only) was in effect for the Claude runs.
- **DOC claims.** The Codex reference was read through a summarizing fetch tool; its key names match the runs where tried (`shell_tool`, `view_image`, `agents.enabled`, `web_search`).
