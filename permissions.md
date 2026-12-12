# Appendix · When an agent can still stop

[← Report and ranked recommendations](README.md)

Cloudfield source references use commit `768abba05e45192a0c3068239ab4c1ba1422ecd2`.
Vendor checks use the versions linked below. All unversioned pages were checked on **2026-12-12**.

**A launch flag alone cannot guarantee unattended completion.** Standard leaves prompts in the agent’s terminal. Enhanced receives requests over the Agent Client Protocol (ACP) and can answer some automatically. Background accepts no conversation input. Distinguish a wait for an answer from a refused action or a failed launch ([`docs/enhanced-sessions.md:558–580`][src-1], [`docs/enhanced-sessions.md:678–692`][src-2], [`docs/enhanced-sessions.md:1248–1263`][src-3]). Root access changes what the session can do with `sudo`. Agent approvals are independent of that choice ([`docs/security.md:356–376`][src-4]).

## Launch matrix

Each row gives the permission-related arguments and settings Cloudfield supplies. **Native** means the CLI serves ACP itself. **Adapter** means a separate program serves it ([`internal/harness/acp.go:13–24`][src-5]). **ACP first** means Cloudfield uses the Enhanced command if it detects the ACP server. Otherwise it runs the headless command shown ([`internal/scheduler/launch.go:1017–1040`][src-6], [`internal/scheduler/scheduler.go:1380–1403`][src-7], [`docs/enhanced-sessions.md:1248–1263`][src-3]).

| Agent and Cloudfield source | Standard | Enhanced | Background |
| --- | --- | --- | --- |
| `claude` · `IS_SANDBOX=1` throughout ([`internal/harness/harness.go:488–519`][src-8]) | `claude --dangerously-skip-permissions`. [First-use warning, ask rules and safety checks][cm] | Adapter `claude-agent-acp`, mode `bypassPermissions`. [Safety checks can still ask][ca] | `claude -p --output-format stream-json --verbose` with the Standard flag. [An unanswered check can deny the action][cm] |
| `codex` ([`internal/harness/harness.go:565–578`][src-9]) | `codex --dangerously-bypass-approvals-and-sandbox`. [Startup hooks can need review][ct] | Adapter `codex-acp`, mode `agent-full-access`. [Changed modes can ask][cx] | ACP first, else `codex exec --json` with the Standard flag. [Project trust is separate][ce] |
| `pi` ([`internal/harness/harness.go:600–618`][src-10]) | `pi` with no bypass. [Project trust can ask][pt] | Adapter `pi-acp`, no mode. [Extensions can request input][pa] | `pi -p` with no bypass. [Unresolved default trust skips project resources][pt] |
| `omp` ([`internal/harness/harness.go:635–646`][src-11]) | `omp --auto-approve`. [Restricted folders can ask][oa] | Native `omp acp --auto-approve`. [Forms can wait][of] | ACP first, else `omp -p --auto-approve`. [A required check can fail without a UI][ow] |
| `opencode` · `OPENCODE_CONFIG_CONTENT={"permission":"allow"}` throughout ([`internal/harness/harness.go:678–683`][src-12]) | `opencode`. [An overriding rule can ask][op] | Native `opencode acp`. [Rules can still ask][op] | ACP first, else `opencode run`. [1.19.6 rejects remaining requests][or] |
| `copilot` · `COPILOT_ALLOW_ALL=true` throughout ([`internal/harness/harness.go:724–734`][src-13]) | `copilot --allow-all`. [Policy can suppress it][gh] | Native `copilot --acp --allow-all`. [Policy still matters][gh] | ACP first, else `copilot --allow-all --prompt={task}`. [Denials still apply][gh] |
| `gemini` · `GEMINI_CLI_TRUST_WORKSPACE=true` throughout ([`internal/harness/harness.go:759–770`][src-14]) | `gemini --approval-mode=yolo`. [Interactive questions remain][gy] | Native `gemini --acp`, mode `yolo`. [Attaching a file outside the workspace can prompt][ga] | ACP first, else `gemini --approval-mode=yolo --prompt={task}`. [Policy can stop startup][gc] |
| `cursor` ([`internal/harness/harness.go:786–789`][src-15]) | `agent --force --trust`. [Auto-run][cu], exceptions unverified | Native `agent --force acp`. Cloudfield reports admin settings can restore prompts ([`docs/harnesses.md:678–680`][src-16]) | ACP first, else `agent -p --force --trust`. [Auto-run][cu], policy outcome unverified |
| `antigravity` ([`internal/harness/harness.go:804–810`][src-17]) | `agy --dangerously-skip-permissions`. [Sensitive browser steps can ask][ag] | Unavailable ([`docs/harnesses.md:695–697`][src-18]) | `agy --dangerously-skip-permissions --print={task}`. [Blocked actions can still yield exit 0][ag] |
| Custom name ([`docs/harnesses.md:1145–1178`][src-19], [`internal/harness/harness.go:244–274`][src-20]) | `--standard` command decides | Optional `--acp` command and `--acp-mode`. Without a mode, the agent’s default can ask | `--background` command decides. No automatic ACP preference |

## Who answers an ACP request

- **Enhanced.** `cfd session "<task>" --agent <name> --mode enhanced --permission-prompts allow` opts into **Always allow**. `ask` leaves requests to a person. Neither changes the agent’s launch mode or makes it submit requests. Cloudfield checks the session’s choice, then its nearest attached ancestor with a choice, then the owner setting if one member launched and owns the whole chain. `cfd session set <session-id> --permission-prompts follow` clears an ordinary session choice ([`docs/enhanced-sessions.md:649–663`][src-21], [`docs/enhanced-sessions.md:772–788`][src-22], [`internal/store/auto_allow.go:257–315`][src-23]).
- **Eligibility.** For [`session/request_permission`][sdk] the first `allow_once` must have a unique, nonempty ID and the request must name a recognized tool kind other than `switch_mode`. Existing prompts and requests already logged before a restart stay manual. The chooser must still be able to steer, nobody else may control the session and the answer must be recordable ([`internal/acphost/conn.go:796–824`][src-24], [`internal/acphost/items.go:223–245`][src-25], [`internal/domain/auto_allow.go:25–34`][src-26], [`internal/scheduler/auto_allow.go:19–94`][src-27]).
- **Enhanced questions.** Forms and links use [`elicitation/create`][sdk] and wait for a person. Cloudfield cancels forms marked `_meta.codex.delivery="async"`. Always allow also excludes plan approvals, `sudo` and Cloudfield’s own approvals ([`go.mod:12`][src-28], [`internal/acphost/conn.go:624–628`][src-29], [`internal/acphost/conn.go:872–912`][src-30], [`docs/enhanced-sessions.md:678–692`][src-2]).
- **Background over ACP.** Cloudfield enables automatic permission handling for one-shot ACP runs independently of the Enhanced choice. Headless commands have no ACP callback ([`internal/scheduler/acp_driver.go:995–998`][src-31], [`internal/scheduler/acp_driver.go:1381–1387`][src-32], [`internal/acphost/session.go:454`][src-33], [`docs/enhanced-sessions.md:1248–1256`][src-34]).

## Resume and overrides

- **Standard.** A kept Docker process continues as it was. After a cold start only Claude, Codex and oh-my-pi normally return to a recorded conversation. Claude repeats its flag with `--resume <id>` and oh-my-pi with `--resume=<id>`. Cloudfield attaches Codex’s terminal to `codex app-server` with `--remote`. Its `codex resume <id>` omits the bypass and can inherit [saved permissions][cr] ([`docs/terminal.md:344–381`][src-35], [`internal/codexapp/launch.go:99–116`][src-36], [`internal/harness/harness.go:576–578`][src-37]).
- **Shell fallback.** OpenCode has a `--session=<id>` template but Cloudfield records no Standard conversation ID for it. It returns to a shell, as do pi, Copilot, Gemini, Cursor, Antigravity and custom agents. Manual starts are outside Cloudfield’s tracking ([`internal/harness/harness.go:682–683`][src-38], [`internal/scheduler/terminal_agent.go:33–45`][src-39], [`docs/terminal.md:337–340`][src-40], [`docs/terminal.md:370–381`][src-41]).
- **ACP.** New sessions request the configured mode when set. Claude, Codex and Gemini can switch to a mode that asks ([`docs/enhanced-sessions.md:13–28`][src-42]). A restore prefers the recorded mode, including one that asks. Reattaching to a surviving agent leaves its mode alone. A refused switch shows **Mode not set** and continues in the available mode ([`internal/scheduler/acp_driver.go:1037–1048`][src-43], [`internal/scheduler/acp_driver.go:1529–1549`][src-44]). Separately, completion, merge or abandonment clears a session’s own automatic allow. An explicit ask survives reopening ([`internal/store/auto_allow.go:106–122`][src-45]).
- **Background.** A finished run cannot reopen. An interrupted ACP turn can receive a continuation after restart. Only Claude supplies a headless account-fallback template, repeating its flag with `--resume <id>` ([`docs/harnesses.md:844–849`][src-46], [`internal/scheduler/acp_turn.go:149–165`][src-47], [`internal/scheduler/usage_fallback.go:1093–1102`][src-48], [`internal/harness/harness.go:501–502`][src-49]).
- **Environment.** Workspace variables then secrets can replace OpenCode’s `permission` key. Cloudfield copies fixed profile values last, including the Claude, Copilot and Gemini variables in the matrix ([`internal/scheduler/environment.go:465–485`][src-50], [`internal/harness/launch_env.go:23–62`][src-51]). The coordinated Standard OpenCode wrapper adds plugins on v1. On v2 it adds `--standalone` and can pin a provider. It preserves the permission field ([`internal/harness/native_opencode.go:26–74`][src-52], [`internal/harness/native_opencode.go:83–119`][src-53], [`internal/coordcli/opencode_config.go:32–58`][src-54]).
- **Definitions.** Server `--agent-definitions` wins over member registration, then shipped defaults. Members cannot replace shipped names or register the literal `custom`. A replacement for a shipped name with `Executable` set replaces commands and loses resume templates and the Background ACP preference, but inherits fixed environment variables, permission defaults and the original ACP mode when omitted. With `Executable` empty, a shipped profile retains its Standard resume template, ACP mode and ACP preference. Neither automatically adds shipped bypass flags to replacement commands ([`docs/harnesses.md:1171–1178`][src-55], [`internal/scheduler/scheduler.go:1411–1463`][src-56], [`internal/harness/harness.go:244–274`][src-20], [`internal/harness/harness.go:825`][src-57]).

## Vendor checks and missing options

The test image pins Claude Code 2.1.308, Codex 0.173.0 and OpenCode 1.19.6 and 2.4.5. Its setup pre-accepts Claude’s warning and seeds project trust for Claude and Codex. It cannot establish fresh-install behavior ([`images/agents/Dockerfile:1–12`][src-58], [`internal/server/realagents_integration_test.go:150–165`][src-59]). Cloudfield pins three adapters ([`internal/harness/acpregistry.json:6–36`][src-60]). It prefers an installed CLI on `PATH` from Claude Code 2.1.287 or Codex 0.172.0 onward. Explicit `CLAUDE_CODE_EXECUTABLE` and `CODEX_PATH` win ([`internal/harness/acp.go:46–54`][src-61], [`internal/harness/acp.go:114–142`][src-62]).

- **Claude Code.** [CLI reference, unversioned][cc] equates the flag with `--permission-mode bypassPermissions`. [The unversioned permission guide][cm] distinguishes the first interactive warning (`skipDangerousModePermissionPrompt`), explicit ask rules and critical-path removals. [2.1.308 release history][cn] records the removal timeout. [Adapter 0.86.0][ca] forwards surviving checks and [honors][cd] `permissions.disableBypassPermissionsMode="disable"`. [Its root check][cs] reads `IS_SANDBOX`. Cloudfield’s test expects an Enhanced removal prompt even after setup ([`internal/server/autoallow_integration_test.go:25–32`][src-63], [`internal/server/autoallow_integration_test.go:63–80`][src-64]).
  - The shipped profile and hook settings omit warning acceptance and `CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS=1` ([`internal/harness/harness.go:488–526`][src-65], [`internal/harness/native_claude.go:45–59`][src-66]). [That launch-only variable][cm] requires **2.1.311+** and covers the critical-path check in bypass mode only. Both Claude reference versions predate it. [2.1.308 also documents][cnarrow] `CLAUDE_CODE_DISABLE_SUBSTITUTION_RM_PROMPT=1` for a target consisting solely of command substitution. Both variables target specific checks. The profile also omits the [print option][cc] `--permission-prompts none` (2.1.259+), which denies remaining requests ([`internal/harness/harness.go:488–519`][src-8]).
- **Codex.** [0.173.0][ch] separates tool bypass from `--dangerously-bypass-hook-trust` and [`exec --trust`][ce]. Cloudfield supplies neither ([`internal/harness/harness.go:565–578`][src-9]). [Persistent resume excludes the startup hook override][chook]. [Adapter 2.13.0][cx] maps full access to `never` and `danger-full-access`, [marks session roots trusted][cp] and [passes the policy per turn][cturn]. Cloudfield’s read-only test expects an escalation request ([`internal/server/realagents_codex_integration_test.go:92–121`][src-67]).
- **Pi.** [1.10.0][pt] can ask for project trust even without routine tool prompts. RPC and print skip undecided resources under the default `ask` setting. Neither `--approve` nor `--no-approve` appears in the shipped command ([`internal/harness/harness.go:603–606`][src-68]). [pi-acp 0.0.34][pa] starts `pi --mode rpc --no-themes`, supports `PI_ACP_PI_COMMAND` and forwards extension input (`dist/index.js` lines 129–135, 1331–1390 and 1949).
- **oh-my-pi 19.5.1.** [ACP uses the CLI parser][ocmd]. [`--auto-approve` forces `yolo`][oa] while retaining tool rules and restricted folders. [Provider checks][ow] can still require interaction. The 18.20.3 pin is for the VM login broker ([`internal/serversetup/omp.go:15–20`][src-69]), while Cloudfield updates the session CLI with `omp update` ([`internal/harness/harness.go:666–668`][src-70]).
- **OpenCode.** The profile omits `--auto` ([`internal/harness/harness.go:678–683`][src-12]). Both [1.19.6][op] and [2.4.5][o2] expose it for the terminal and `run`. It approves requests unless explicitly denied. The [2.4.5 ACP command][oacp] declares no such option. [1.19.6][ocfg] merges managed settings and `OPENCODE_PERMISSION` after the inline configuration. [2.4.5][onorm] translates singular `permission` to rules before native `permissions`.
- **Copilot CLI, unversioned.** [GitHub][gh] confirms `--allow-all` covers tools, paths and URLs, and exact `COPILOT_ALLOW_ALL=true` adds directory trust. Deny rules prevail. Managed `permissions.disableBypassPermissionsMode="disable"` suppresses the flags. Cloudfield documents no in-session revocation for Enhanced ([`docs/harnesses.md:641–644`][src-71]). The [ACP reference][gacp] did not confirm that limit.
- **Gemini CLI 0.73.0.** [`--skip-trust` sets the same variable][gt] Cloudfield already supplies ([`internal/harness/harness.go:759–770`][src-14]). [CLI startup][gc] rejects YOLO under `security.disableYoloMode` or `admin.secureModeEnabled`. [ACP offers YOLO][gm] and [sets the mode separately][gs]. The CLI startup check alone does not establish ACP policy behavior.
- **Cursor CLI, unversioned.** The [2026-02-18 changelog][cu] says `--force` includes workspace trust. Omission of `--trust` from ACP ([`internal/harness/harness.go:786–789`][src-15]) therefore does not establish a missing approval control. I could not verify current ACP semantics, the standalone trust flag or the admin exception in versioned vendor material.
- **Antigravity CLI, unversioned.** [Google][ag] documents explicit denies and sensitive browser prompts, automatic blocking in print mode and no default print timeout. Cloudfield omits `--print-timeout` ([`internal/harness/harness.go:808–809`][src-72]). That option would bound the wait.

**Limits.** Cloudfield’s opt-in permission test covers one shell write for five Enhanced agents ([`internal/harness/permission_live_test.go:18–26`][src-73], [`internal/harness/permission_live_test.go:50–60`][src-74]). I checked source, public package contents and test expectations. I did not run agents or tests, inspect installed versions or settings, exercise policy combinations, measure prompt frequency or verify arbitrary custom commands.

[sdk]: https://github.com/coder/acp-go-sdk/blob/v0.13.5/constants_gen.go#L43-L49
[cm]: https://code.claude.com/docs/en/permission-modes
[cc]: https://code.claude.com/docs/en/cli-reference
[cn]: https://github.com/anthropics/claude-code/blob/v2.1.308/CHANGELOG.md#L2059
[ca]: https://github.com/agentclientprotocol/claude-agent-acp/blob/7b5c61a4ed55c03028ac60e1768bc57d92df24a4/src/acp-agent.ts#L8364-L8375
[cd]: https://github.com/agentclientprotocol/claude-agent-acp/blob/7b5c61a4ed55c03028ac60e1768bc57d92df24a4/src/acp-agent.ts#L9290-L9295
[cs]: https://github.com/agentclientprotocol/claude-agent-acp/blob/7b5c61a4ed55c03028ac60e1768bc57d92df24a4/src/permissions/modes.ts#L7-L9
[ct]: https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/tui/src/startup_hooks_review.rs#L70-L81
[chook]: https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/tui/src/lib.rs#L2148
[cnarrow]: https://github.com/anthropics/claude-code/blob/v2.1.308/CHANGELOG.md#L1956
[cr]: https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/tui/src/resume_permissions.rs#L1-L35
[cx]: https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/src/AgentMode.ts#L49-L103
[ch]: https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/utils/cli/src/shared_options.rs#L51-L64
[ce]: https://github.com/openai/codex/blob/rust-v0.173.0/codex-rs/exec/src/cli.rs#L58-L61
[cp]: https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/src/CodexAcpClient.ts#L1302-L1329
[cturn]: https://github.com/agentclientprotocol/codex-acp/blob/71ac83e8f1cef0ebf2d9d4187c534c8005ac2dd2/src/CodexAcpClient.ts#L1594-L1609
[pt]: https://github.com/earendil-works/pi/blob/v1.10.0/packages/coding-agent/docs/security.md#L3-L83
[pa]: https://unpkg.com/pi-acp@0.0.34/dist/index.js
[oa]: https://unpkg.com/@oh-my-pi/pi-coding-agent@19.5.1/src/tools/approval.ts
[of]: https://unpkg.com/@oh-my-pi/pi-coding-agent@19.5.1/src/modes/acp/acp-agent.ts
[ow]: https://unpkg.com/@oh-my-pi/pi-coding-agent@19.5.1/src/extensibility/extensions/wrapper.ts
[ocmd]: https://unpkg.com/@oh-my-pi/pi-coding-agent@19.5.1/src/commands/acp.ts
[op]: https://github.com/anomalyco/opencode/blob/v1.19.6/packages/web/src/content/docs/permissions.mdx#L6-L64
[or]: https://github.com/anomalyco/opencode/blob/v1.19.6/packages/opencode/src/cli/cmd/run.ts#L791-L812
[o2]: https://github.com/anomalyco/opencode/blob/v2.4.5/packages/cli/src/commands/commands.ts#L48-L468
[oacp]: https://github.com/anomalyco/opencode/blob/v2.4.5/packages/cli/src/commands/commands.ts#L123-L131
[ocfg]: https://github.com/anomalyco/opencode/blob/v1.19.6/packages/opencode/src/config/config.ts#L482-L562
[onorm]: https://github.com/anomalyco/opencode/blob/v2.4.5/packages/core/src/config/normalize.ts#L190-L201
[gh]: https://docs.github.com/en/copilot/reference/copilot-cli-reference/cli-command-reference
[gacp]: https://docs.github.com/en/copilot/reference/copilot-cli-reference/acp-server
[gy]: https://github.com/google-gemini/gemini-cli/blob/v0.73.0/packages/core/src/policy/policies/yolo.toml#L31-L57
[ga]: https://github.com/google-gemini/gemini-cli/blob/v0.73.0/packages/cli/src/acp/acpSession.ts#L1158-L1200
[gc]: https://github.com/google-gemini/gemini-cli/blob/v0.73.0/packages/cli/src/config/config.ts#L816-L844
[gt]: https://github.com/google-gemini/gemini-cli/blob/v0.73.0/packages/cli/src/config/config.ts#L530-L532
[gm]: https://github.com/google-gemini/gemini-cli/blob/v0.73.0/packages/cli/src/acp/acpUtils.ts#L268-L287
[gs]: https://github.com/google-gemini/gemini-cli/blob/v0.73.0/packages/cli/src/acp/acpSession.ts#L235-L246
[cu]: https://cursor.com/changelog/cli-feb-18-2026
[ag]: https://antigravity.google/docs/learn/permissions-and-unattended-runs/

[src-1]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L558-L580
[src-2]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L678-L692
[src-3]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1248-L1263
[src-4]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/security.md#L356-L376
[src-5]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L13-L24
[src-6]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/launch.go#L1017-L1040
[src-7]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1380-L1403
[src-8]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L488-L519
[src-9]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L565-L578
[src-10]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L600-L618
[src-11]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L635-L646
[src-12]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L678-L683
[src-13]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L724-L734
[src-14]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L759-L770
[src-15]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L786-L789
[src-16]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L678-L680
[src-17]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L804-L810
[src-18]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L695-L697
[src-19]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1145-L1178
[src-20]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L244-L274
[src-21]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L649-L663
[src-22]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L772-L788
[src-23]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/store/auto_allow.go#L257-L315
[src-24]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L796-L824
[src-25]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/items.go#L223-L245
[src-26]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/domain/auto_allow.go#L25-L34
[src-27]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/auto_allow.go#L19-L94
[src-28]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/go.mod#L12
[src-29]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L624-L628
[src-30]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/conn.go#L872-L912
[src-31]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L995-L998
[src-32]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1381-L1387
[src-33]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/acphost/session.go#L454
[src-34]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L1248-L1256
[src-35]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L344-L381
[src-36]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/codexapp/launch.go#L99-L116
[src-37]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L576-L578
[src-38]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L682-L683
[src-39]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/terminal_agent.go#L33-L45
[src-40]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L337-L340
[src-41]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/terminal.md#L370-L381
[src-42]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/enhanced-sessions.md#L13-L28
[src-43]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1037-L1048
[src-44]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_driver.go#L1529-L1549
[src-45]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/store/auto_allow.go#L106-L122
[src-46]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L844-L849
[src-47]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/acp_turn.go#L149-L165
[src-48]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/usage_fallback.go#L1093-L1102
[src-49]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L501-L502
[src-50]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/environment.go#L465-L485
[src-51]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/launch_env.go#L23-L62
[src-52]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_opencode.go#L26-L74
[src-53]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_opencode.go#L83-L119
[src-54]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/coordcli/opencode_config.go#L32-L58
[src-55]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L1171-L1178
[src-56]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/scheduler/scheduler.go#L1411-L1463
[src-57]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L825
[src-58]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/images/agents/Dockerfile#L1-L12
[src-59]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_integration_test.go#L150-L165
[src-60]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acpregistry.json#L6-L36
[src-61]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L46-L54
[src-62]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/acp.go#L114-L142
[src-63]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/autoallow_integration_test.go#L25-L32
[src-64]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/autoallow_integration_test.go#L63-L80
[src-65]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L488-L526
[src-66]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/native_claude.go#L45-L59
[src-67]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/server/realagents_codex_integration_test.go#L92-L121
[src-68]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L603-L606
[src-69]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/serversetup/omp.go#L15-L20
[src-70]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L666-L668
[src-71]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/docs/harnesses.md#L641-L644
[src-72]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/harness.go#L808-L809
[src-73]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/permission_live_test.go#L18-L26
[src-74]: https://github.com/3xDevOps/cloudfield/blob/768abba05e45192a0c3068239ab4c1ba1422ecd2/internal/harness/permission_live_test.go#L50-L60
