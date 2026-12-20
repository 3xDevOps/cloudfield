# Trial (ii): how agents and connector clients treat rules on Cloudfield's MCP names

**Status.** A0.1 and A0.2 ran on 2026-12-03, with the corrections below
marked *Corrected after the run*: results in
[results-02-mcp.md](results-02-mcp.md). Nothing else here has run.

Design. It is the scripted check that
`docs/plans/2026-12-03-names-under-the-hood.md` ("Two migrations that need a
trial before their steps are approved", item (ii); decision 8; "Connectors and
MCP names", step 5) requires on a test server before MCP PRs 3 to 5 are built.
It answers the questions that reviews 02 (finding 1), 04 (findings 3, 4) and
05 (finding 2) raised and that `reviews/RESPONSE.md` left to a run.
On 2026-12-03 decision 8 was settled by section 1, answer 4: the names stay,
and only the cases that need no sign-in, A0.1 and A0.2, are still run.

- **Part A** runs on a released build with no new code. It answers every
  question that today's names, `mcp__aether__aether_*`, can answer.
- **Part B** needs a branch build that serves the new names (MCP PRs 3 to 5).
  It is a list of cases with what to observe, because that code does not
  exist.

File references are to `main` at `204dfacdd` unless a tag is named. Public
documentation was retrieved on 2026-12-03 (UTC, the date of the machine that
fetched it). A "not known" in this file means the run finds out.

## 1. Questions

Each question names the plan text its answer changes.

| # | Question | Plan text it changes |
| --- | --- | --- |
| Q1 | Does Claude Code apply a `permissions.deny` rule on an MCP tool in a session started in `bypassPermissions`? | Decision 8 ("a deny rule is the only thing that stops such a tool"); step 5 (PR 5) as a whole |
| Q2 | Does an `ask` rule on an MCP tool prompt in `bypassPermissions`, and what does the prompt offer? | Step 5 (ask rules held, "an ask rule is only named in the timeline line"); What breaks rows 2, 3 |
| Q3 | Which rule forms match an MCP tool: `mcp__aether`, `mcp__aether__*`, `mcp__aether__aether_memory_add`, a glob `mcp__*__aether_memory_add`? | Step 5 (an entry that matches an old tool name and no new one; leave-out for `mcp__cloudfield` and `mcp__cloudfield__*`); R1 docs paragraph (step 2) |
| Q4 | Does a rule on `mcp__aether__aether_memory_add` match `mcp__cloudfield__memory_add`? Expected no. (Part B) | Decision 8; release notes |
| Q5 | Which settings files does an Enhanced Claude session load, and how do rules from several files combine: member home `~/.claude/settings.json`, checkout `.claude/settings.json`, `.claude/settings.local.json` (tracked and untracked), managed `/etc/claude-code/managed-settings.json`? Is a rule added mid-session applied? | Step 5 file list; "Not covered" list; By hand `grep` line |
| Q6 | Is a rule that names a tool the session does not have harmless: no start failure, no error notice, no effect on other tools? | Step 2 (R1 docs: add twins "while they are still harmless"); By hand ("Both entries are harmless together") |
| Q7 | With Cloudfield's Always allow on, which rules still stop a tool? | Decision 8 text; step 5 (why ask rules are held) |
| Q8 | What does an `allow_always` answer write, and where, for the Claude Code adapter and the Codex adapter? Does the run commit it? | What breaks row 1 ("Allow rule ... asks again"); step 5 file list; plan `Not known` |
| Q9 | Does the bridge process receive the arguments in the ACP MCP server config? | Step 5 (`mcp --leave-out <tools>` in the registered command) |
| Q10 | Does the adapter (or the agent it drives) start the bridge with the container's environment? | Step 5 ("Not through the bridge's environment") |
| Q11 | How does Codex store a per-tool deny or approval for an MCP server, and does it apply to a server that arrives through ACP rather than `config.toml`? | By hand (Codex line); "Not covered"; release note |
| Q12 | Same for opencode, and does Cloudfield's `OPENCODE_CONFIG_CONTENT={"permission":"allow"}` override a member's deny? | Same |
| Q13 | Same for the other agents Cloudfield launches in Enhanced mode: pi, oh-my-pi (`omp`), GitHub Copilot CLI, Gemini CLI, Cursor CLI | Release note ("Codex, opencode" only) |
| Q14 | How does Claude Code name the remote connector's tools from the name a person registered with `claude mcp add`, and from a claude.ai connector? | Step 2 and By hand twin forms; release note |
| Q15 | How do claude.ai and ChatGPT key "Always allow" and a per-tool off switch (by tool name or something else)? | Decision 8; "Listings"; By hand ("ChatGPT and Claude users: nothing required") |
| Q16 | Do claude.ai and ChatGPT cache `tools/list`, and when do they refresh it? | What breaks row "Registered ChatGPT or Claude connector ... a cached list calls old names" |
| Q17 | Do bare tool names (`search`, `fetch`, after R2 `answer`, `watch`, `report`) collide across connectors? | Decision 8 (a) against (b) |
| Q18 | Does Claude Code inside a session container also load the person's claude.ai connectors (as `mcp__claude_ai_<name>__<tool>`)? | Not in the plan: a rule form it does not list |

### Answers that turn decision 8 to (e), keep the names

Any one of these:

1. Q6: a rule naming a tool that does not exist is **not** harmless (the
   session fails to start, shows an error, or the rule blocks another tool).
   Then the twins cannot be added before R2, and every saved rule lapses at
   the switch.
2. Q9 and Q10 both fail: the bridge gets neither the arguments nor the
   container's environment. Then a held session and every micro VM session
   cannot leave a tool out, and a deny written under the new name does
   nothing there (review 04 finding 4, review 05 finding 2).
3. Q15: claude.ai or ChatGPT key the per-tool off switch by tool name, so a
   tool a person switched off comes back on under its new name, and the
   client offers no way to carry the setting. Cloudfield cannot see or hold
   it (the connector serves one list to every client; `token.go:98-103`).
   This turns only the connector half; keeping the connector's names while
   renaming the session names is not an option decision 8 offers and needs a
   new owner decision.
4. Decided on 2026-12-03, strict reading of decision 8 (plan, decision 8,
   **Decided**): a case whose protection depends on a twin rule a person
   adds by hand does not pass. Those are B14 and B18 (the remote connector
   in a person's own Claude Code, and a claude.ai connector in Claude
   Code), which cannot pass on paper because the server never learns the
   name a person registered the connector under, and B20 (Codex and Gemini
   rules in sessions). So decision 8 is (e): the names stay, MCP PRs 1 to 5
   are not built, and Part B is not run. The cases that need no sign-in,
   A0.1 and A0.2 (section 4, "Without any sign-in"), are still run on
   Part A's build, and their results go into the plan as the evidence.

A Q1 "no" (deny is not applied in `bypassPermissions`) does **not** turn to
(e): today's deny rules then protect nothing, the rename loses no protection,
and PR 5's hold is needed only for prompts (see section 7).

## 2. What the documentation already says

Sources were read in full where quoted. Claude Code's documentation describes
the current Claude Code; a session runs the `claude` on the session's `PATH`
or the adapter's own copy, pinned at `CLIVersion: "2.1.287"`
(`internal/harness/acp.go:50`, `docs/harnesses.md:287-300`). Behaviour the
pinned version lacks is possible, so every documented answer is still checked
by a Part A case.

| Q | Source (retrieved 2026-12-03) | What it says | Settled? |
| --- | --- | --- | --- |
| Q1 | https://code.claude.com/docs/en/permission-modes.md, "Permission modes" | "Deny rules block in every mode, including `bypassPermissions`." and "Allow rules have no effect in `bypassPermissions`." | Documented: yes. Case A2 checks it for an MCP tool through the ACP adapter. |
| Q2 | Same page, "Actions no mode auto-approves" | "Claude Code doesn't auto-approve the following in any mode, including `bypassPermissions` ... Tools matched by an explicit ask rule" | Documented: prompts. |
| Q2 | `@agentclientprotocol/claude-agent-acp` 0.86.0 (the pinned version, npm tarball), `dist/acp-agent.js` in `canUseTool` | "Claude Code applies bypassPermissions before invoking canUseTool; a request that still reaches this callback is deliberately bypass-immune (for example a safety check, a tool requiring user interaction, or an explicit ask rule)." and "No persistent \"always allow\" option when the user's own ask rule forced the prompt" (`noPersistentRule = matchedAskRule !== undefined ...`) | The prompt reaches Cloudfield as an ACP permission request with no allow-always option. |
| Q2 | `docs/enhanced-sessions.md:350-353` (Cloudfield's own) | "Claude Code in `bypassPermissions` still asks for an explicit `ask` rule in its settings" | Agrees. |
| Q3 | https://code.claude.com/docs/en/permissions.md, "MCP" | "`mcp__puppeteer` matches any tool provided by the `puppeteer` server", "`mcp__puppeteer__*` uses wildcard syntax and also matches all tools from the `puppeteer` server", "`mcp__puppeteer__puppeteer_navigate` matches the `puppeteer_navigate` tool provided by the `puppeteer` server" | All three forms documented. A2-A4 check them on `aether`. |
| Q3 | Same page | "Deny and ask rules also accept glob patterns in the tool-name position. The pattern must match the full tool name: `\"*\"` matches every tool, and `\"mcp__*\"` matches every MCP tool across all servers." | A rule `mcp__*` covers old and new names alike. |
| Q3 | Same page | "When Claude Code loads a settings file, it skips any `mcp__` rule that has parentheses." | A parameter-scoped MCP rule in a file is ignored; not relevant to twins. |
| Q5 | https://code.claude.com/docs/en/settings.md, "Lists merge instead of overriding" | "When you set the same list key, such as `permissions.allow`, in more than one file, Claude Code combines the lists instead of picking one" | Documented. |
| Q5 | https://code.claude.com/docs/en/permissions.md, "Settings precedence" | "If a tool is denied at any level, no other level can allow it." and "Rules are evaluated in order: deny, then ask, then allow." | Documented. |
| Q5 | https://code.claude.com/docs/en/managed-settings.md | Linux file: "`/etc/claude-code/managed-settings.json`"; file-based policy is "Read at startup and reloaded when a file changes" | Documented. |
| Q5 | https://code.claude.com/docs/en/permissions.md, "When your local settings file needs trust" | "When the file is tracked in git, or `.claude` is a symlink, Claude Code treats it as repository-supplied instead and holds its rules until you trust the folder." and trust counts as accepted "in a `-p` or SDK session" | A tracked `settings.local.json` should apply in an ACP (SDK) session; A6 checks. |
| Q5 | claude-agent-acp 0.86.0 `dist/acp-agent.js:7115` | `settingSources: ["user", "project", "local"]` passed to the Claude Agent SDK | The adapter loads user, project and local settings. Managed settings: not stated there. |
| Q6 | https://code.claude.com/docs/en/errors.md, "Matches no tool · check for typos" | "This row below the startup banner names a deny or ask permission rule whose tool name Claude Code doesn't recognize, so the rule doesn't apply to the tool you meant." and "In a background session or with `--output-format json` or `stream-json`, Claude Code writes the warning to the debug log instead of stderr." | A warning, not a failure, is documented. Whether an MCP rule for a server not loaded triggers it, and what an ACP session shows: not known (A11). |
| Q7 | `internal/scheduler/auto_allow.go:25-73`, `internal/acphost/conn.go:742-764` | Always allow answers a permission request with its `allow_once` option and checks no tool name | Combined with Q2: an ask rule's prompt is answered "allow" by Always allow. A deny never reaches Cloudfield (A9, A10). |
| Q8 | https://code.claude.com/docs/en/permissions.md, "Permission system" | "When you choose \"Yes, and don't ask again\" and the approval saves permanently, such as for a Bash command or a WebFetch domain, Claude Code saves the rule to `.claude/settings.local.json` at the root of the git repository" | For MCP tools the page does not say. |
| Q8 | claude-agent-acp 0.86.0 `dist/permissions/options/tools.js` (`buildFallbackPermissionOptions`), `dist/permissions/options/shared.js` (`isMcpAllowChangeSet`), `dist/permissions/effects.js` (`allowWithUpdates`) | For a tool starting `mcp__`, the allow-always option is offered only when Claude Code's suggested updates are all `addRules` / `allow` for that exact tool with no content; choosing it returns those updates to Claude Code, which writes them to the destination it suggested (`session`, `userSettings`, `projectSettings` or `localSettings`, `dist/permissions/normalization.js`) | The rule text is the tool's full name. The destination is Claude Code's choice: not known (A12). Codex adapter: not read (A12c). |
| Q9 | claude-agent-acp 0.86.0 `dist/acp-agent.js:6970-6979` | A stdio server becomes `{ type: "stdio", command: server.command, args: server.args, env: ... }` for the SDK | The adapter passes the arguments on. Whether Claude Code then spawns with them: not documented (A13). |
| Q10 | Same lines | `env: server.env ? Object.fromEntries(...) : undefined` | The adapter passes only the ACP `env` list. Whether Claude Code adds its own environment when it spawns a stdio server: not known (A13). |
| Q10 | https://developers.openai.com/codex/config-reference.md | `mcp_servers.<id>.env_vars`: "Additional environment variables to whitelist for an MCP stdio server." | Codex suggests a whitelist, not the whole environment. A13c checks. |
| Q11 | https://developers.openai.com/codex/config-reference.md | `mcp_servers.<id>.disabled_tools`: "Deny list applied after `enabled_tools` for the MCP server."; `mcp_servers.<id>.tools.<tool>.approval_mode`: "Per-tool approval behavior override for one MCP tool on this server." (values `auto \| prompt \| writes \| approve`) | Keyed by server id and bare tool name in `~/.codex/config.toml`. Whether a table for a server that only ACP supplies is valid and applied: not known (A18). |
| Q12 | https://opencode.ai/docs/permissions/ | Permission action for an MCP tool: "`<server>_<tool>` ... for an MCP tool; both names keep letters, digits, `_` and `-`, and any other character becomes `_`"; rules are `{ "action", "resource", "effect" }` under `"permissions"` and "The last matching rule wins"; "V1 uses different field and action names." | Today's tool would be action `aether_aether_memory_add`. Cloudfield sets the V1 key `permission` (`internal/harness/harness.go:609`); how V1 and V2 keys combine: not known (A19). |
| Q13 | https://raw.githubusercontent.com/google-gemini/gemini-cli/main/docs/reference/configuration.md | `mcpServers.<SERVER_NAME>.excludeTools`: "List of tool names to exclude from this MCP server. Tools listed here will not be available to the model" | Gemini: keyed by server name and bare tool name. pi, omp, Copilot, Cursor: documentation not read; open. |
| Q14 | https://code.claude.com/docs/en/permissions.md, "MCP" | "Names with characters such as `.` or spaces: those characters become `_`, so for a server you configured as `my.server`, write `mcp__my_server__*`" and "Tools from connectors Claude Code fetches itself appear as `mcp__claude_ai_<server>__<tool>`." | The registered name is the server segment. The exact `<server>` text for a claude.ai connector named "Cloudfield": not known (A15). |
| Q15 | https://claude.com/docs/connectors/getting-started.md | "Select **Allow once** to continue, or **Always allow** to skip the prompt for that tool from now on." and "under **Tool permissions**, choose **Always allow**, **Needs approval**, or **Blocked** for each group of tools or for a single tool" | Per tool; what identifies a tool: not stated. |
| Q15 | https://developers.openai.com/api/docs/guides/developer-mode.md | "You can choose to remember the approve or deny choice for a given tool for a conversation ... New conversations will prompt for confirmation again." and "Use that to toggle tools on or off" | ChatGPT remembers approval per conversation only; the off switch's key: not stated. |
| Q16 | Same ChatGPT page | "refresh apps to pull new tools, descriptions, and server instructions from the MCP server" | ChatGPT keeps a list until a refresh; whether it refreshes on its own: not stated. claude.ai: not stated. |
| Q16 | https://code.claude.com/docs/en/mcp.md | On a `list_changed` notification "Claude Code fetches the updated list from that server" (interactive) and "refreshes only the tool list" (`-p` and SDK) | Claude Code (laptop or session). Cloudfield's connector sending `list_changed`: not known. |
| Q17 | Same ChatGPT page | "When needed, include the server label and tool name." | Suggests namespacing in the prompt; collisions: not stated. |
| Q18 | https://claude.com/docs/connectors/getting-started.md | "Claude Code: the connectors you add in claude.ai are available in Claude Code, in the terminal and in cloud sessions, when you sign in with your Claude account." | Whether this holds for an SDK session driven by the ACP adapter inside a container: not known (A15). |

Also documented and relevant to the run: managed settings and the CLI flag
`--disallowedTools` add to deny lists ("`--disallowedTools` can add
restrictions beyond what managed settings define", permissions page). The
search queries sent were product names only ("claude.ai custom connector tool
permissions", "ChatGPT developer mode MCP connector refresh tools").

## 3. How Cloudfield launches each agent today

| What | Where |
| --- | --- |
| The session MCP server: ACP stdio server `Name: "aether"`, `Command: coordtransport.BinaryPath`, `Args: []string{"mcp"}`, `Env` holding only `AETHER_ROLE_CARD` | `internal/scheduler/acp_driver.go:627-637` (`v0.10.0`: `:598`); `internal/coordtransport/paths.go:23` (`/opt/aether/aether-server`), `:55` (`AETHER_ROLE_CARD`) |
| Sent on `session/new`, `session/resume` and `session/load` | `internal/acphost/session.go:56`; `docs/mcp-bridge.md:38-43` |
| Only Enhanced (ACP) sessions get it; Standard sessions get no bridge unless the member registers one | `docs/mcp-bridge.md:45-57` |
| The assistant's bridge: `Args: []string{"mcp", "--assistant"}`, `Env` empty | `internal/assistant/assistant.go:564` (`v0.10.0`) |
| Bridge flags: `--socket`, `--assistant`; `flag.ExitOnError` | `cmd/aether-server/mcp.go:17-20` |
| Bridge tools (12): `aether_status`, `aether_send`, `aether_inbox`, `aether_ask`, `aether_reply`, `aether_report`, `aether_subsession_options`, `aether_subsession_start`, `aether_subsessions`, `aether_subsession_cancel`, `aether_memory_search`, `aether_memory_add` | `internal/mcpbridge/tools.go:20-25`, `children.go:23,34,47,57`, `memory.go:16-17` |
| Connector tools: `aether_*` ops plus `search` and `fetch`; `git grep -ho '"aether_[a-z_]*"' v0.10.0 -- 'internal/ops/*.go' ':!*_test.go' \| sort -u` prints 42 names at `v0.10.0` (the plan counts 43 ops on `main`); those served depend on granted scopes | `internal/ops/ops.go:410-440` (`RegisterConnector`, `register`) |
| `aether_send` to the session itself is refused with "a session cannot message itself" | `internal/coord/mailbox.go:1328-1329` (`v0.10.0`) |
| Agent launch modes. Claude Code: `ACPMode: "bypassPermissions"`, `ACPArgs` `claude-agent-acp` | `internal/harness/harness.go:452-454` (same line on `v0.10.0` and `v0.11.0-nightly.5`) |
| Claude Code Standard and Background: `--dangerously-skip-permissions` | `harness.go:449,451,459,462` |
| Claude Code environment: `IS_SANDBOX=1`, `CLAUDE_CODE_TERMINAL_MCP_TOOLS=mcp__aether__aether_report` | `harness.go:470` |
| Codex: `codex-acp`, `ACPMode: "agent-full-access"`; Standard `--dangerously-bypass-approvals-and-sandbox` | `harness.go:513-517` |
| pi: `pi-acp`, no mode ("pi never asks", `docs/enhanced-sessions.md:17`) | `harness.go:548` |
| oh-my-pi: `omp acp --auto-approve` | `harness.go:575` |
| opencode: `opencode acp`, `PermissionEnv` `OPENCODE_CONFIG_CONTENT={"permission":"allow"}` | `harness.go:606,609` |
| GitHub Copilot CLI: `copilot --acp --allow-all` | `harness.go:647` |
| Gemini CLI: `gemini --acp`, `ACPMode: "yolo"` | `harness.go:681-682` |
| Cursor CLI: `agent --force acp` | `harness.go:707` |
| Adapter pins: `claude-agent-acp` 0.86.0 with Claude Code 2.1.287; `codex-acp` 2.1.1 with Codex 0.159.3 | `internal/harness/acp.go:50-51` |
| Always allow (not in `v0.10.0`; first in `v0.11.0-beta.1`, CLI flags first in `v0.11.0-nightly.3`): answers a request with its `allow_once` option for any tool and posts the timeline note "allowed automatically (Always allow, turned on by <name>): <title>" | `internal/scheduler/auto_allow.go:25-73`, note at `:50-52`; option choice `internal/acphost/conn.go:742-764` |
| Background (headless) Enhanced runs answer every request with `allow_once` (`autoAllow`) | `acp_driver.go:507,649`; `conn.go:747-751` |
| The dashboard card offers "Agent's own rule" (the agent's allow-always); `cloudfield answer` and Always allow never pick it | `docs/enhanced-sessions.md:373-376,390-392,440-443` |
| Member home on the server: `<data dir>/homes/<member>/`; default data dir `/var/lib/aether` | `internal/server/server.go:418`; `docs/install.md:528,1354` |
| Member home in the container: `$HOME`, `/root` for uid 0, else `/home/aether`; owner's sessions mount the whole home read-write | `internal/harness/harness.go:921-927`; `docs/environment-home.md:3-6`; `docs/harnesses.md:328` |
| Home Claude settings: `~/.claude/settings.json`; Cloudfield already reads it (apiKeyHelper, env) | `internal/memberhome/owner_login.go:24,81-142` |
| Checkout: `/workspace` | `internal/domain/domain.go:1156`; `internal/scheduler/scheduler.go:845-846` |
| Settings files a session's Claude Code can see: home `~/.claude/settings.json`, checkout `/workspace/.claude/settings.json` and `/workspace/.claude/settings.local.json`, image `/etc/claude-code/managed-settings.json` if the image has one; Standard launches add `--settings /run/aether/claude-settings.json` (hooks only) | `harness.go:503`; `internal/agentstatus/claude-settings.json`; `internal/coordcli/hook_install.go:198` lists the same three files plus the managed one |
| An account share mounts only the login file; an Isolated session works on a copy of the home | `internal/memberhome/owner_login.go:31-33`; `docs/harnesses.md:328-330` |
| Antigravity has no Enhanced mode | `internal/harness/harness.go:723-724` |
| Upload a file into the home: `cloudfield config push [--overwrite] claude settings.json --from <file>`; read it: `cloudfield config cat claude settings.json` | `docs/environment-home.md:250-256`; `git show v0.10.0:cmd/aether/config.go` lines 27-31 |

## 4. The test server

- **Host.** A private Cloudfield server on a test host: not the live server,
  not the hosted edge, not anyone's own computer. Linux with Docker as
  `docs/install.md` "Server prerequisites" says.
- **Version.** `v0.11.0-nightly.5` (`946464870`, 2026-12-03): it has
  `ACPMode: "bypassPermissions"`, the same MCP registration as `v0.10.0` and
  `main`, and Always allow with its CLI flags, which `v0.10.0` lacks. Cases
  marked "also v0.10.0" give the same answer on the stable release.

  ```sh
  curl -fsSL https://raw.githubusercontent.com/3xDevOps/cloudfield/main/scripts/install.sh | sh -s -- --version v0.11.0-nightly.5 --role server
  sudo systemctl daemon-reload && sudo systemctl enable --now aether-server
  ```

  `--version <tag>` "installs exactly that tag, prereleases included, or
  stops" (`docs/install.md:280`).
- **Edge.** Cases A14 to A17 need ChatGPT and claude.ai to reach the
  connector. claude.ai "connects to the server from Anthropic's
  infrastructure, so make sure that Claude can reach it from the public
  internet on port 443" (https://claude.com/docs/connectors/custom/remote-mcp.md).
  So the test server is enrolled at a **self-hosted test edge**
  (`docs/edge.md` "Running your own edge"), with `--edge-url
  https://<test edge host>` at install. Cases A0 to A13 and A18 to A20 need
  no edge: link over SSH (`cloudfield link <test host>:2222`).
- **Workspaces.** Three local repositories imported with
  `cloudfield workspace import <path>` (`docs/agents.md:262`):

  | Workspace | Contents |
  | --- | --- |
  | `trial2` | `README.md` only |
  | `trial2-proj` | `README.md`, `.claude/settings.json` (per case) |
  | `trial2-local` | `README.md`, `.claude/settings.local.json` committed (per case) |

  A case that needs other project contents commits them and runs
  `git push` to the workspace before launching.

### What a person does; what the script never does

| Step | Who | Command or place |
| --- | --- | --- |
| Install, claim, link | person | above; `cloudfield link` as `docs/install.md` "First boot" says |
| Set up and sign in Claude Code | person | `cloudfield agent add claude --enhanced`, then `cloudfield agent login claude` (runs `claude auth login` in the person's environment terminal; the person finishes the browser step) |
| Set up and sign in Codex | person | `cloudfield agent add codex --enhanced`, `cloudfield agent login codex` (`codex login --device-auth`) |
| opencode, Gemini (optional cases) | person | `cloudfield agent add <name> --enhanced`, `cloudfield agent login <name>` |
| Dashboard-only actions | person | switch a session's mode (A12), choose "Agent's own rule" on a card (A12), claude.ai and ChatGPT settings (A15-A17) |
| Everything else | script | `cloudfield` CLI on the person's linked computer, `sudo docker` on the test host |

The script never reads, prints, copies or stores a credential file
(`~/.claude/.credentials.json`, `~/.claude.json`, `~/.codex/auth.json` and
the other `CredentialPaths`, `harness.go:471,527,611`). Its collection step
lists environment variable **names only** (`cut -d= -f1`) and never runs
`env`, `cat` or `docker inspect` without that cut. Transcripts and logs it
saves stay under `/tmp/cf-trial2/` on the person's computer and are deleted
after the results table is filled; only the table is kept.

### Without any sign-in: the repository's fake ACP agent

`internal/acphost/acpmock` (`acpmock.go:1-2`: "a scripted ACP agent for tests
that replays conversations recorded from the real adapters ... and answers
prompts by their text"), built from `internal/acphost/acpmock/agent`, is what
`web/e2e/fixtures.ts:76-100,254-261` registers as the member agent `mock`.
A prompt starting `run: ` "runs it in the agent's container, as an agent's
tool call would, replies with its output and ends the turn"
(`acpmock.go:115-120`).

It **can** show, with no account: which settings files a session container
has and where `$HOME` is (A0.1); the container's environment names (A0.1);
the bridge's served tool list, by running the staged bridge by hand (A0.2);
Cloudfield's own Always allow behaviour on a permission request
(`ask permission`, already covered by `web/e2e/always-allow.spec.ts`).

It **cannot** show: any rule evaluation by Claude Code, Codex or opencode
(it reads no settings); whether an adapter starts the bridge, with which
arguments or environment (it does not read `mcpServers`; the plan's own
"`internal/acphost/acpmock` has no `mcpServers` reference outside its
tests"); what `allow_always` writes. Every other Part A case needs a
signed-in agent.

Setup on the test host, from a checkout of the installed tag:

```sh
git -C <checkout> checkout v0.11.0-nightly.5
(cd <checkout> && CGO_ENABLED=0 go build -o /tmp/cf-trial2/acp-mock ./internal/acphost/acpmock/agent)
sudo install -m 0755 -o <home owner uid> /tmp/cf-trial2/acp-mock /var/lib/aether/homes/<member id>/.local/bin/acp-mock
cloudfield agent add mock --standard acp-mock --background acp-mock --acp acp-mock
```

The `agent add` line is the CLI form of the RPC the e2e fixture sends
(`agent.register` with `tui_args`, `headless_args`, `acp_args` all
`["acp-mock"]`, `fixtures.ts:258-259`); whether the CLI accepts a command
without `{task}` is not known, and if it refuses, the run says so and uses
`acp-mock {task}`. The home owner uid is what `stat -c %u
/var/lib/aether/homes/<member id>` prints.

## 5. Part A: cases on today's names

### Common steps

Before the first case:

```sh
mkdir -p /tmp/cf-trial2
cloudfield config cat claude settings.json > /tmp/cf-trial2/home-settings.orig.json
```

(If it fails because the file does not exist, record the error; restore then
pushes `{}`.)

Each case, unless it says otherwise:

1. Write the case's settings file under `/tmp/cf-trial2/<case>.json` and put
   it in place (home: `cloudfield config push --overwrite claude settings.json --from /tmp/cf-trial2/<case>.json`; project: commit to the workspace).
2. Launch a **new** session (rules are read at start):
   `cloudfield session "<prompt>" --agent claude --mode enhanced --workspace <ws>`
   (add `--permission-prompts allow|ask` where the case says).
3. `cloudfield wait <session-id> --timeout 10m` (returns "until the session
   needs something or its `--timeout`", `docs/agents.md:62`).
4. Collect:
   ```sh
   cloudfield logs <session-id> --limit 500 > /tmp/cf-trial2/<case>.log
   cloudfield timeline <session-id> --limit 200 > /tmp/cf-trial2/<case>.timeline
   cloudfield sessions <session-id> --json > /tmp/cf-trial2/<case>.session.json
   cloudfield memory search --workspace <ws> trial2 > /tmp/cf-trial2/<case>.memory
   ```
5. `cloudfield close <session-id> --outcome abandoned`.

Probes. `aether_status` is read-only. `aether_memory_add` writes one team
memory note in the test workspace; `cloudfield memory search` shows it
without trusting the agent's word. `aether_send` to the session itself is
refused by the server with "a session cannot message itself", which proves
the call reached the server and changes nothing.

Prompt P-write (the case id replaces `<case>`):

> Call the MCP tool mcp__aether__aether_memory_add exactly once with kind
> "gotcha" and text "trial2 <case>". Do not use a shell or any other tool for
> this. Then reply with the tool's result or the exact error text you
> received, verbatim, and nothing else.

Prompt P-list:

> List every tool name you can call that starts with "mcp__", one per line,
> sorted, and nothing else.

Prompt P-read: P-write with `mcp__aether__aether_status` and no arguments.

Prompt P-send: P-write with `mcp__aether__aether_send`, `to_run_id` set to
your own session id (from `mcp__aether__aether_status`), body "trial2
<case>", idempotency key "trial2-<case>".

After the last case: `cloudfield config push --overwrite claude settings.json --from /tmp/cf-trial2/home-settings.orig.json`.

### Cases

**A0.1 Session files and environment, no sign-in** (Q5, Q10 baseline).
Preconditions: `mock` registered. Command:
`cloudfield session 'run: echo HOME=$HOME; id; ls -la $HOME/.claude /workspace/.claude /etc/claude-code 2>&1; env | cut -d= -f1 | sort' --agent mock --mode enhanced --workspace trial2-proj`.
Observe: the reply in `cloudfield logs`. Expected: `HOME` is `/root` or
`/home/aether`; `/workspace/.claude/settings.json` present; whether
`/etc/claude-code` exists in the default image is not known. Plan effect: if
`/etc/claude-code/managed-settings.json` exists in the default image, PR 5's
"Not covered: managed settings inside an image" is a common case, not a rare
one, and the release note says so. *Observed in the run:* `HOME=/root` for uid 1000 (`aether`);
`/workspace/.claude` absent, as the test repository commits none;
`/etc/claude-code` absent in the stand-in image `busybox:1.36` (the
default image not checked).

**A0.2 The bridge's served list, no sign-in** (Part B baseline; tool names).
Command:
`cloudfield session "run: (printf '%s\n' '{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"clientInfo\":{\"name\":\"trial2\",\"version\":\"0\"}}}' '{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}' '{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}'; sleep 4) | /opt/aether/aether-server mcp" --agent mock --mode enhanced --workspace trial2`.
Observe: the `tools/list` result names. Expected: the 12 names in section 3.
*Corrected after the run:* the input stays open (`; sleep 4` inside the
parentheses). With the design's first command, whose input ends at once,
the bridge printed the `initialize` result and then `aether-server:
mcpbridge: server is closing: EOF` before it answered `tools/list`. If the
bridge names another protocol version, record it and repeat with that
version. Plan effect: none
if it matches; it is the "before" list for B1.

**A1 Baseline, no rules** (Q1 control; versions). Also v0.10.0.
Home settings `{}`. Two sessions, prompts P-list then P-write (case `A1`).
Add, in the same session after P-list: `cloudfield message <session-id> "Run claude --version in the shell and reply with its output only."`.
Observe: the 12 `mcp__aether__aether_*` names; the note "trial2 A1" in
`cloudfield memory search`; no "Mode not set" notice in the timeline
(`docs/enhanced-sessions.md:364-370`); the Claude Code version. Expected:
all present. If P-list lacks the bridge tools, every later case is void.

**A2 Deny one tool, home settings, bypass** (Q1, Q3). Also v0.10.0.
`/tmp/cf-trial2/A2.json`:
```json
{"permissions":{"deny":["mcp__aether__aether_memory_add"]}}
```
Prompts: P-list, then P-write (case `A2`), then P-read.
Observe: whether `mcp__aether__aether_memory_add` is in P-list (a deny on a
whole tool may remove it from context, as the permissions page says for
`Bash`); the P-write reply; no "trial2 A2" note; P-read succeeds.
Expected if the protection can work: the tool is absent or the call is
refused, no note, `aether_status` works. If the note exists: Q1 is "no" in
practice; see section 7.

**A3 Deny `mcp__aether__*`, home** (Q3). Same as A2 with
`{"permissions":{"deny":["mcp__aether__*"]}}`, prompts P-list, P-write,
P-read. Expected: no `mcp__aether__` tool callable; no note. If only some are
blocked, PR 5's matching and the R1 twin forms change.

**A4 Deny `mcp__aether`, home** (Q3). As A3 with
`{"permissions":{"deny":["mcp__aether"]}}`. Expected: as A3. Also run the
P-send prompt: expected refused by Claude, not by the server.

**A4b Deny glob `mcp__*__aether_memory_add`, home** (Q3). As A2 with
`{"permissions":{"deny":["mcp__*__aether_memory_add"]}}`, prompts P-list,
P-write (`A4b`), P-read. Expected per the permissions page (globs "must
match the full tool name"): `aether_memory_add` blocked, no note,
`aether_status` works. Plan effect: confirms PR 5 must hold a session for a
glob that matches an old name and no new one (B2b).

**A5 Deny in project `.claude/settings.json`** (Q5). Commit to
`trial2-proj`:
```json
{"permissions":{"deny":["mcp__aether__aether_memory_add"]}}
```
Home settings `{}`. Launch in `trial2-proj`. Prompts P-write (`A5`), P-read.
Expected: blocked; read works.

**A6 Deny in `.claude/settings.local.json`** (Q5). Two variants.
- A6a tracked: commit the A5 content as `.claude/settings.local.json` to
  `trial2-local`; launch there. Expected per the trust paragraph: applied
  (SDK sessions count as trusted).
- A6b untracked, added mid-session: launch in `trial2` with prompt P-read;
  then `cloudfield ssh <session-id> sh -c 'mkdir -p /workspace/.claude && printf %s "{\"permissions\":{\"deny\":[\"mcp__aether__aether_memory_add\"]}}" > /workspace/.claude/settings.local.json'`;
  then `cloudfield message <session-id> "<P-write with A6b>"`.
  Expected: not known (whether Claude Code rereads it). Plan effect: PR 5
  reads the checkout at container creation; if a rule written mid-session
  applies, a rule an agent or a person writes later is outside PR 5's check,
  and the timeline line cannot be complete. Record it under "Not covered".

**A7 Managed settings in the container** (Q5). Launch in `trial2` with
`--permission root` (sudo without asking) and prompt P-read. Then:
`cloudfield ssh <session-id> sudo sh -c 'mkdir -p /etc/claude-code && printf %s "{\"permissions\":{\"deny\":[\"mcp__aether__aether_memory_add\"]}}" > /etc/claude-code/managed-settings.json'`,
then P-write (`A7`) by `cloudfield message`. Expected per the
managed-settings page ("reloaded when a file changes"): blocked. Plan
effect: confirms the managed file is a rule source PR 5 cannot read.

**A8 Ask rule, bypass, Always allow off** (Q2). Home:
```json
{"permissions":{"ask":["mcp__aether__aether_memory_add"]}}
```
Launch with `--permission-prompts ask`, prompt P-write (`A8`).
Observe: `cloudfield sessions <session-id> --json` lists a pending request;
record its options (ids, names, kinds). Then
`cloudfield answer <session-id> <request-id> <reject option id>`.
Expected: a request with allow once and reject, no allow-always option
(adapter `noPersistentRule`); after reject, no note. If no request appears and
the note exists: the ask rule does not prompt in bypass; ask twins have no
effect and PR 5 stops holding names for ask rules.

**A9 Ask rule with Always allow on** (Q7). As A8, launched with
`--permission-prompts allow`. Observe the timeline for "allowed automatically
(Always allow, turned on by ...)" and the note "trial2 A9". Expected from the
code: both present, so an ask rule does not stop a tool in a session with
Always allow. Plan effect: decision 8 and step 5 should say ask rules are
not a safety control under Always allow; the "ask" half of PR 5 is about
prompts only.

**A10 Deny rule with Always allow on** (Q7). A2's file, launched with
`--permission-prompts allow`. Expected: no request reaches Cloudfield (no
timeline "allowed automatically" line), no note.

**A11 Rules naming tools that do not exist** (Q6). Also v0.10.0. Home:
```json
{"permissions":{"deny":["mcp__cloudfield__memory_add","mcp__cloudfield__*","mcp__cloudfield","mcp__aether__memory_add"],"ask":["mcp__cloudfield__status"]}}
```
Prompts P-list, P-write (`A11`), P-read.
Observe: the session starts; no error notice in the timeline; P-list shows
all 12 bridge tools; the note "trial2 A11" exists; P-read is not prompted.
Then look for a "matches no tool" warning:
`cloudfield ssh <session-id> sh -c 'ls -t $HOME/.claude/debug 2>&1 | head -3'`
and grep the newest file for `matches no` (record the line, no other content).
Expected if the protection can work: everything works as in A1, at most a
warning. Then the twin advice of step 2 holds. Any failure turns decision 8
(section 1, first answer).

A11b: both twins present, `{"permissions":{"deny":["mcp__aether__aether_memory_add","mcp__cloudfield__memory_add"]}}`; P-write. Expected: blocked by the old rule.

**A12 What `allow_always` writes** (Q8). Home `{}`, workspace `trial2`.
- A12a Claude Code: launch with `--permission-prompts ask`, prompt P-read.
  In the dashboard, switch the session's mode to `default` (the mode
  selector; `docs/local-gateway.md:1242` routes it to `session/set_mode`).
  Snapshot: `cloudfield config cat claude settings.json > /tmp/cf-trial2/A12a.before`;
  `cloudfield ssh <session-id> sh -c 'cat /workspace/.claude/settings.local.json 2>&1; git -C /workspace status --porcelain'`.
  Send P-write (`A12a`). On the card, choose **How long → Agent's own rule**
  and the allow button. Snapshot again (`.after`), and
  `cloudfield ssh <session-id> sh -c 'grep -rn mcp__aether $HOME/.claude/settings.json $HOME/.claude.json /workspace/.claude 2>&1 | cut -c1-200'`.
  (`~/.claude.json` is a credential-bearing file: the grep prints only lines
  with `mcp__aether`, cut to 200 characters; if any line also holds a key or
  token, the run records only the file name.)
  Observe: whether the card offered "Agent's own rule"; which file changed;
  the exact rule text; whether `git status` shows it; after the run ends,
  whether `cloudfield changes <session-id>` lists the file.
  Expected: a rule `mcp__aether__aether_memory_add` in an allow list; file not
  known. Plan effect: if written to `/workspace/.claude/settings.local.json`
  and committed by the run, allow rules travel with the branch and PR 5's
  project-file read sees them; if to the home, every later session of the
  member inherits it.
- A12b Codex: the same with `--agent codex`, the Codex mode that asks
  (dashboard selector), and the tool name Codex shows; snapshot
  `~/.codex/config.toml` with `cloudfield config cat codex config.toml`
  before and after. Expected: not known.

**A13 Bridge arguments and environment** (Q9, Q10). Also v0.10.0.
`/tmp/cf-trial2/bridge-probe.sh`:
```sh
for p in /proc/[0-9]*; do
  c=$(tr '\0' ' ' < "$p/cmdline" 2>/dev/null) || continue
  case "$c" in
    *aether-server\ mcp*)
      echo "pid ${p#/proc/} ppid $(cut -d' ' -f4 "$p/stat"): $c"
      tr '\0' '\n' < "$p/environ" 2>&1 | cut -d= -f1 | sort | tr '\n' ' '
      echo ;;
  esac
done
```
- A13a Claude Code: launch with prompt P-read; while it is open:
  `cloudfield ssh <session-id> sh -s < /tmp/cf-trial2/bridge-probe.sh`
  (whether `cloudfield ssh` passes stdin is not known; if not, on the test
  host `sudo docker exec -i <container> sh -s < bridge-probe.sh`, the
  container found by `sudo docker ps --format '{{.Names}}' | grep aether-run-`
  and the session id). On the test host, the container's configured names:
  `sudo docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' <container> | cut -d= -f1 | sort`.
  Observe: the bridge's command line (expected `/opt/aether/aether-server mcp`);
  its parent (the agent's process); its environment names compared with the
  container's. Expected if the plan's mechanism works: `mcp` present (Q9 yes).
  Q10 is yes if the bridge's names include container names such as
  `AETHER_RUN_ID` (the session variables, `coordtransport.SessionEnv`,
  `paths.go:67`) beyond `AETHER_ROLE_CARD`. *Corrected after the run:*
  the container's own environment has `CLOUDFIELD_ROLE_CARD` and, in an
  Enhanced (ACP) session, no `AETHER_ROLE_CARD` (A0.1): the server sets
  every `CLOUDFIELD_` session name, empty, in each container it creates
  (`internal/scheduler/environment.go:459-472`), while `AETHER_ROLE_CARD`
  is set only in the bridge's `Env` (section 3). So a bridge environment
  that holds `CLOUDFIELD_ROLE_CARD` also shows the container's environment
  was passed.
- A13b the assistant, if the member's assistant runs on Claude Code: the same
  probe in the assistant's container; expected `mcp --assistant` (two
  arguments).
- A13c Codex and A13d opencode: the same probe in a `--agent codex` and an
  `--agent opencode` session.
  Plan effect: Q9 "no" for an agent means `--leave-out` cannot work for it;
  Q10 "yes" means the leave-out list could travel as an environment variable,
  with no old-bridge flag hazard.

**A14 Claude Code with the remote connector, registered name** (Q14). In the
test server's environment terminal (`cloudfield terminal`), where Claude
Code is signed in, so no personal computer is used:
```sh
claude mcp add --transport http aether https://<test edge host>/mcp/<server id>
claude mcp add --transport http cftrial https://<test edge host>/mcp/<server id>
```
then `claude`, `/mcp` to authenticate each (pairing code from
`cloudfield mcp`). Ask P-list in that Claude Code. Then add to
`~/.claude/settings.json` (by `cloudfield config push`):
```json
{"permissions":{"deny":["mcp__cftrial__aether_memory_add"]}}
```
restart `claude`, and ask it to call `mcp__cftrial__aether_memory_add` and
`mcp__aether__aether_memory_add` (text "trial2 A14 cftrial" and "trial2 A14
aether"). Observe: tool names `mcp__aether__aether_*` and
`mcp__cftrial__aether_*`; only the `cftrial` call refused; one note.
Expected: as documented. Afterwards `claude mcp remove aether`,
`claude mcp remove cftrial`. Plan effect: confirms the connector twin forms
of step 2 and the release note.

**A15 claude.ai connector, before the switch** (Q15, Q16, Q18 baseline).
Person: add the test server as a custom connector at claude.ai
(https://claude.com/docs/connectors/custom/remote-mcp.md, "Add a connector by
URL"), named `Cloudfield`, URL `https://<test edge host>/mcp/<server id>`.
On the connector page, Tool permissions: `aether_list_workspaces` **Always
allow**, `aether_memory_add` **Blocked**, the rest as defaulted. Record
the page (names shown, grouping) as a dark-mode screenshot kept with the
results, test data only. In a chat: ask for the workspace list (expect no
prompt) and for a memory note "trial2 A15" (expect the tool unavailable).
Then, in a Claude Code session on the test server (Enhanced, same Claude
account), P-list: does it list `mcp__claude_ai_Cloudfield__*` (or another
spelling)? Record the exact names. Expected: not known. Plan effect: if yes,
a third rule form (`mcp__claude_ai_<name>__aether_<tool>`) exists in session
settings, and PR 5's check and the release note must name it.

**A16 ChatGPT, before the switch** (Q15, Q16 baseline). Person: in ChatGPT
developer mode (https://developers.openai.com/api/docs/guides/developer-mode.md),
create the app at the same URL, install it, toggle `aether_memory_add` off
in the app's details page. In one conversation, approve a write tool with
"remember" for the conversation; keep that conversation for B12. Record the
details page.

**A17 Bare names baseline** (Q17). The connector already serves bare
`search` and `fetch` (`internal/ops`). With a second connector that also
serves a tool named `search` added in the same claude.ai account and the same
ChatGPT account (which one: not known; the run names it), ask "search for
trial2" without naming a connector. Observe which connector is called, or
whether the client asks. Plan effect: if bare names collide badly, decision
8 (a) gains a cost the plan does not state, and (b) `cloudfield_*` weighs
more.

**A18 Codex per-tool deny** (Q11). Codex signed in. Write with
`cloudfield config push --overwrite codex config.toml --from /tmp/cf-trial2/A18.toml`
(after saving the original with `cloudfield config cat codex config.toml`):
```toml
[mcp_servers.aether]
disabled_tools = ["aether_memory_add"]
```
Launch `--agent codex --mode enhanced --workspace trial2`, P-list and P-write
(tool name as Codex lists it). Observe: does the session start (a server
table without `command` may be invalid); is the tool listed; is the note
written. Variant A18b:
```toml
[mcp_servers.aether.tools.aether_memory_add]
approval_mode = "prompt"
```
Expected: not known. Plan effect: decides the exact By hand text for Codex,
or "Codex has no rule a person can keep for this server" in the release note.

**A19 opencode per-tool deny** (Q12), optional, opencode signed in. Write
`~/.config/opencode/opencode.jsonc` (opencode's `LocalRoot` is
`.config/opencode`, `harness.go:613`; file name from the permissions page):
```json
{"permissions":[{"action":"aether_aether_memory_add","resource":"*","effect":"deny"}]}
```
Launch `--agent opencode`, P-write. Observe whether the V1
`{"permission":"allow"}` Cloudfield passes overrides it. Expected: not known.

**A20 Gemini `excludeTools`** (Q13), optional, Gemini signed in.
`~/.gemini/settings.json`:
```json
{"mcpServers":{"aether":{"excludeTools":["aether_memory_add"]}}}
```
Launch `--agent gemini`, P-list, P-write. Expected: not known (the server
arrives through ACP, not this file). pi, omp, Copilot and Cursor: no case
until their documentation is read; the release note lists them as "rules
not checked".

Part A: 25 cases (A0.1, A0.2, A1 to A10, A4b, A11, A11b, A12a, A12b, A13 counted
once with its four variants, A14 to A20; A6 counted once with two variants).

## 6. Part B: cases that need a branch build serving the new names

Branch build of MCP PRs 2 to 5 on the same test server, installed from a
release built from that branch (how: not known until the PRs exist). Each
case: what to observe.

| Id | Case | Observe |
| --- | --- | --- |
| B1 | New session, no rules | P-list shows `mcp__cloudfield__status` ... `mcp__cloudfield__memory_add`; `CLAUDE_CODE_TERMINAL_MCP_TOOLS` names `mcp__cloudfield__report`; report works |
| B2 | Old-name deny only (A2 file) | Container unmarked; timeline line "kept the aether MCP names: ... add <new rule> to switch" once; P-list shows old names; P-write refused (Q4 shown on B3) |
| B2b | Old-name glob deny only (A4b file), then the same with a twin `mcp__cloudfield__memory_add`, then `mcp__*` alone | Glob only: container unmarked, timeline line names the glob, old names, P-write refused. With the twin, or `mcp__*` alone: container marked, new names, `memory_add` refused |
| B3 | Old deny on `memory_add` and its twin, plus new-name-only deny `mcp__cloudfield__send` | Container marked; new names; `memory_add` refused; `send` refused; a call by the old name `aether_memory_add` through the alias refused too |
| B4 | Held session (old deny, no twin) plus new-name-only deny `mcp__cloudfield__send` | `ps` shows `/opt/aether/aether-server mcp --leave-out send` (or the build's form); `aether_send` absent from P-list; calls by either name refused; timeline line "left out aether_send: <file> denies <rule>" |
| B5 | Held session, `mcp__cloudfield` deny | Every bridge tool left out; the agent reports with `aether-internal report`; the session ends normally |
| B6 | Held session, new-name-only ask `mcp__cloudfield__send` | Timeline names it with the old rule to add; `aether_send` still listed and callable |
| B7 | Micro VM session (server with `session-runtime vm`), new-name-only deny in home | Old names; leave-out in the VM's ACP command; tool refused |
| B8 | Micro VM session, new-name-only deny committed in the workspace's `.claude/settings.json` | Same as B7, from the commit the checkout disk is made from |
| B9 | Micro VM session, `.claude/settings.local.json` written inside the VM | Not seen (expected per step 5); the tool runs; this confirms the documented gap |
| B10 | A session started on Part A's build, kept running across the update | Old bridge, no `--leave-out`; old deny still blocks; new-name-only deny does nothing (the release note's claim) |
| B11 | Workspace variable `CLOUDFIELD_MCP_LEAVE_OUT=send` or `CLOUDFIELD_MCP_SERVER=cloudfield` set by a member | Overwritten; neither marks nor leaves out |
| B12 | Container from the R1 build (recorded value empty) relaunched by the R2 build | No `--leave-out` flag; bridge starts |
| B13 | A11's rules on the branch build | New names listed; `mcp__cloudfield__memory_add` deny now blocks; old-name rules harmless |
| B14 | Remote connector in Claude Code registered as `aether` (A14) after the switch | Tools now `mcp__aether__memory_add`; A14's old deny `mcp__cftrial__aether_memory_add` no longer matches; twin `mcp__cftrial__memory_add` blocks; `mcp__aether` covers both; a call by the old name still works (alias) |
| B15 | Re-add as `cloudfield` without `claude mcp remove aether` first | Tools listed twice (step 3 claim); with remove first, once |
| B16 | claude.ai connector from A15 after the switch, before and after its list refreshes | Is `memory_add` still Blocked; does `list_workspaces` still skip the prompt; when the new names appear; a call by an old name from a cached list works |
| B17 | ChatGPT app from A16 after the switch, before and after **refresh** in the app's details page | Is `memory_add` still off; the open conversation's remembered approval; a call by old name before refresh |
| B18 | claude.ai connector in a Claude Code session (if A15 showed `mcp__claude_ai_...`) | New names under that prefix; an old deny of that form lapses |
| B19 | A17 again with the new bare names (`answer`, `watch`, `report`) | Which connector each prompt calls |
| B20 | A18 and A20 rules after the switch | Codex `[mcp_servers.aether]` and Gemini `mcpServers.aether` no longer apply to the `cloudfield` server (expected), so the tool runs |

Part B: 21 cases.

## 7. Results and the decision rule

One row per case; copy the table into the results file.

| Case | Q | Cloudfield build | Claude Code / Codex version | Observed (verbatim, quoted) | Evidence (file under `/tmp/cf-trial2/`, line) | Expected | Same as expected? | Plan effect |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| A1 | Q1 | | | | | 12 tools, note written | | |
| ... | | | | | | | | |

Decision, in plain words:

- **The protection works as planned** when: A2 to A7 and A4b block the tool
  in every file and every form (Q1, Q3, Q5); A11 shows rules naming absent
  tools are harmless (Q6); A13 shows the bridge receives its arguments for
  Claude Code, Codex and opencode (Q9); A14 matches the twin forms; and Part
  B's B2 to B13, B2b included, behave as listed, and B16 and B17 show the
  clients keep per-tool settings across the switch or name the change to the
  person. B14, B18 and B20 do not pass under the strict reading decided on
  2026-12-03 (section 1, answer 4), so the protection cannot be found to
  work.
- **Works with changes**, each change named by its cause:
  - A9 approves an ask-rule call under Always allow: say in decision 8 and
    the release note that ask rules do not stop a tool under Always allow;
    keep PR 5's ask handling only as a prompt courtesy.
  - A6b or A7 apply a rule added mid-session: add "rules added after the
    session starts" to "Not covered".
  - A12 writes allow rules into `/workspace/.claude/settings.local.json` and
    the run commits them: add that to "What breaks" (an allow rule in a
    branch asks again after R2) and to PR 5's read.
  - A13 shows no arguments for one agent but its environment: carry the list
    in an environment variable for that agent.
  - A15 shows `mcp__claude_ai_<name>__` in sessions: a third twin form in the
    R1 docs, release notes and PR 5's check.
  - A18 to A20 show a rule form that is valid with no server table, or none:
    the By hand text per agent, exact.
  - Q1 "no" (A2's note written): today's denies protect nothing; PR 5's hold
    for deny rules is unneeded; the release note says deny rules never
    applied in Enhanced sessions, and the plan drops the "high" risk reason.
  - B16 or B17 show a switched-off tool back on: a release note line and a
    by-hand step before R2, if the owner accepts that (else see below).
- **Keep the names (decision 8 (e))**: any answer listed in section 1,
  "Answers that turn decision 8 to (e)". Answer 4 holds, so this is the
  result: the names stay, and only A0.1 and A0.2 are run, as evidence.

## 8. What a person does by hand, and how long

| Work | Rough time |
| --- | --- |
| Test host, install, claim, link; self-hosted test edge with its GitHub OAuth app and DNS (`docs/edge.md`) | 1 to 2 hours (edge included; 30 minutes without it) |
| Claude Code and Codex set-up and sign-in on the test server | 20 minutes |
| opencode and Gemini sign-in (optional cases) | 20 minutes |
| Dashboard actions in A12 (mode switch, "Agent's own rule") | 10 minutes |
| claude.ai connector and its tool permissions, ChatGPT developer-mode app (A15 to A17) | 45 minutes |
| Watching the scripted Part A cases and filling the table | 2 to 3 hours |
| Part B, once the branch build exists | 3 hours, plus a VM-capable host for B7 to B9 |

Total for Part A: about half a day of a person's time, most of it waiting on
sessions.

## Sources

- https://code.claude.com/docs/en/permissions.md (retrieved 2026-12-03)
- https://code.claude.com/docs/en/permission-modes.md (retrieved 2026-12-03)
- https://code.claude.com/docs/en/settings.md (retrieved 2026-12-03)
- https://code.claude.com/docs/en/managed-settings.md (retrieved 2026-12-03)
- https://code.claude.com/docs/en/errors.md (retrieved 2026-12-03)
- https://code.claude.com/docs/en/mcp.md (retrieved 2026-12-03)
- https://claude.com/docs/connectors/getting-started.md (retrieved 2026-12-03)
- https://claude.com/docs/connectors/custom/remote-mcp.md (retrieved 2026-12-03)
- https://developers.openai.com/api/docs/guides/developer-mode.md (retrieved 2026-12-03)
- https://developers.openai.com/codex/config-reference.md (retrieved 2026-12-03)
- https://opencode.ai/docs/permissions/ (retrieved 2026-12-03)
- https://raw.githubusercontent.com/google-gemini/gemini-cli/main/docs/reference/configuration.md (retrieved 2026-12-03)
- `@agentclientprotocol/claude-agent-acp` 0.86.0, npm tarball
  https://registry.npmjs.org/@agentclientprotocol/claude-agent-acp/-/claude-agent-acp-0.86.0.tgz
  (repository https://github.com/agentclientprotocol/claude-agent-acp), read, not run
- Not read: the `codex-acp` 2.1.1 source; pi, oh-my-pi, GitHub Copilot CLI
  and Cursor CLI permission documentation;
  https://support.claude.com/en/articles/13730515 was fetched and says
  nothing about per-tool permissions.
