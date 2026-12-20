# Connectors: MCP server and tool names, listings, connector text

Group `connectors`. Inventory: `inventory/connectors-listings.json` (22
records), `inventory/connectors-listings.gaps.json` (12 missed, 5 wrong
claims), and what `installed-system.json`, `release-history.json`,
`coverage.json` and `sessions-containers.json` say about the same names.
Every file:line below was opened on `main` at `204dfacdd`. Measurements were
run on scratch copies under `/tmp/nuh/connectors/` (`measure.sh`,
`count.sh`, `leftover.sh`).

## Facts the options rest on

Verified in the code:

- **Two names make the in-session prefix, not one.** `mcpbridge.ServerName =
  "aether"` (`internal/mcpbridge/mcpbridge.go:29`) is only the
  `serverInfo.name` the bridge (`mcpbridge.go:70`) and the remote connector
  (`internal/connector/connector.go:291`, Title already `Cloudfield`) send.
  The name an agent namespaces tools under is the ACP config name, a separate
  literal: `internal/scheduler/acp_driver.go:635` (sessions) and
  `internal/assistant/assistant.go:564` (assistant), both `Name: "aether"`.
  Claude Code shows `mcp__aether__aether_report`, Codex titles a call
  `mcp.aether.aether_*` (`web/src/lib/assistant-actions.ts:102-115`). The
  inventory's "one constant" is wrong.
- **Tool names are literals.** 45 ops in `internal/ops` (43 `aether_*` plus
  bare `search` and `fetch`, `internal/ops/read.go`), registered by name at
  `internal/ops/ops.go:436`; 35 are served to a connector with every scope,
  39 to the assistant (`ops.go:410-417`). 12 bridge tools:
  `internal/mcpbridge/tools.go:20-25`, `children.go`, `memory.go:16-17`.
  53 distinct names. About 300 non-test source lines, 770 test lines and 210
  lines in 22 docs name them (`count.sh`; approximate, it filters
  `aether_edge_*`, `aether_signing`, `aether_config` by hand).
- **MCP has no alias.** The Go SDK's `Tool` (go-sdk v1.7.0,
  `mcp/protocol.go:1898`) has `name`, `title`, `description`, `inputSchema`,
  `outputSchema`, `annotations`, `icons`, `_meta`, nothing else. An unknown
  name fails with `unknown tool` (`mcp/server.go:960`). A server can rewrite a
  call's name before dispatch with `AddReceivingMiddleware`
  (`mcp/server.go:1770`), which lets it accept a name it does not list.
- **A running session keeps its names.** A server update reattaches to the
  ACP keeper; the agent and its MCP config keep running
  (`docs/enhanced-sessions.md:698-713`). "A session sandbox keeps the server
  binary it was created with" (`docs/enhanced-sessions.md:751`), and the
  bridge is that binary at `/opt/aether/aether-server mcp`. When the
  conversation is restored instead, the new server re-sends its config name
  in `session/resume` or `session/load` (`internal/acphost/session.go:434-445`)
  while the old bridge still lists old tool names.
- **Server-written text names tools.** Role card and rules
  (`internal/coordhooks/guide.go:86-128`), the wake reminder
  `CoordReportReminder` (`internal/protocol/coord.go:84`, sent by
  `internal/coord/acp_wake.go:251` and the hooks), the report reminder lead
  (`guide.go:128`, matched by `internal/scheduler/acp_session.go:425,442` and
  `web/src/routes/run/stall-recovery.tsx:30`), the connector instructions
  (`connector.go:68-71`), the assistant's `internal/assistant/instructions.md`.
  The server already chooses text per container for the CLI name:
  `containerCLI` inspects the container's mounts
  (`internal/scheduler/coordination.go:321-342`) and VM sessions keep the old
  name.
- **The assistant follows the server.** Its container mounts the current
  staged binary, and "a container mounting an older one no longer matches its
  fingerprint" (`internal/scheduler/assistant_container.go:168-169`), so an
  update or rollback gives it a container whose bridge matches the server.
- **The dashboard runs older than the server.** `cloudfield gui` serves the
  dashboard compiled into the person's CLI (`docs/local-gateway.md:3-5,
  368-369`), so a laptop's dashboard can be any older release.
- **Cloudfield writes no allow rule.** `CLAUDE_CODE_TERMINAL_MCP_TOOLS=
  mcp__aether__aether_report` (`internal/harness/harness.go:470`) is the only
  fully qualified name it composes for an agent; it is set per container
  (`docs/harnesses.md:394-395`). Rules come from people and from the agent:
  answering an agent's `allow_always` option "can persist a rule into
  settings the run commits" (`internal/acphost/conn.go:742`). Cloudfield's own
  Always allow matches no tool name (`docs/enhanced-sessions.md:438-452`).
- **Budget.** `TestConnectorToolList` (`internal/ops/connector_test.go:272-296`):
  at most 40 tools, 15000 bytes of names, descriptions and schemas, 3500 per
  tool. Measured with a blanket prefix replace in `internal/ops`,
  `internal/protocol`, `internal/coordhooks`, `internal/mcpbridge`,
  `internal/connector`:

  | Prefix | Bytes (of 15000) | Largest tool | tools/list JSON |
  | --- | --- | --- | --- |
  | `aether_` (main) | 14814 | `aether_launch_session` 2041 | 20953 |
  | `cloudfield_` | 14998 | 2049 | 21137 |
  | `cf_` | 14630 | 2033 | 20769 |
  | none | 14492 | `launch_session` 2027 | 20631 |
  | both lists | about 29600, 70 tools | | fails |

Not known (how to find out):

- How ChatGPT and Claude (claude.ai) key "Always allow": by connector and
  tool name, or otherwise. `docs/connectors.md:1078-1080` says Claude offers
  **Allow once** and **Always allow** per tool and ChatGPT remembers for a
  conversation. Find out with a connector added before the switch, on a
  test server, after the switch.
- Whether either client caches `tools/list` for a registered connector and
  when it refreshes; whether either displays `serverInfo.name`; whether
  either flattens tool names across connectors (collision of bare names such
  as `answer` or `watch`). Same live test.
- What the Claude Code and Codex ACP adapters write for `allow_always`, and
  where. Read the adapters' source or answer one in a test session and
  `grep -rn mcp__aether__ ~/.claude .claude`.
- Whether `CLAUDE_CODE_TERMINAL_MCP_TOOLS` takes a list. Claude Code's
  documentation or source; this design does not need it.
- How a VM session's guest gets its bridge binary. Read
  `internal/runtime/vm`; until known, VM sessions keep the old names, as they
  keep the old CLI name.

## 1. MCP server name and tool names (one family)

Members: ACP config name in `acp_driver.go:635` and `assistant.go:564`;
`mcpbridge.ServerName` (bridge and connector `serverInfo.name`); the 43 ops
and 12 bridge tool names; the fully qualified `mcp__aether__aether_*` and
`mcp.aether.aether_*`; the `CLAUDE_CODE_TERMINAL_MCP_TOOLS` value; tool names
in server-written text and jsonschema tags (`internal/protocol/coord.go:272,286`,
`internal/protocol/children.go:98,101`); the dashboard parsers
(`assistant-actions.ts:102-124,240`, `web/src/store/session-steps.ts:148`,
`stall-recovery.tsx:28-30`); `internal/assistant/eval/run.go:44,50`,
`eval/fake.go:123`, `internal/sessioneval/run.go:263,277-278`; the manual
config in `docs/mcp-bridge.md:41,49-53` (`/tmp/aether-mcp.json`, key
`aether`); `docs/claude-connector.md:163`; `docs/dashboard-frontend.md:929-930`;
`docs/harnesses.md:391-395`.

Class **a**. A person meets it in Claude Code's and Codex's permission
prompts and `/mcp` inside a session, in the dashboard's permission card
("Claude Code wants to use mcp__…", `web/src/routes/run/request-options.test.ts:49`
shows the form), in ChatGPT's and Claude's tool list and confirmations, in
the transcript, and in the docs.

Advice: **rename**.

### The options

**Owner decision: the new scheme.** My pick is (1).

1. **Server `cloudfield`, tools unprefixed** (`mcp__cloudfield__report`,
   `mcp__cloudfield__launch_session`; ChatGPT and Claude list
   `launch_session` under the connector). Frees 322 bytes of budget. Every
   client whose code we know namespaces by server name, and the bare
   `search` and `fetch` tools already ship unprefixed. Cost: the dashboard
   can no longer tell a Cloudfield tool by a bare name, only by its server
   segment (`mcp__cloudfield__`, `mcp.cloudfield.`, Codex `raw.server`);
   whether ChatGPT or Claude show bare names next to other connectors' tools
   is not known. Prose changes from "aether_report" to "the report tool".
2. **`cloudfield_*`** (`mcp__cloudfield__cloudfield_report`). Reads twice,
   and leaves 2 bytes of the budget: the next description change fails the
   test, so it needs about 200 bytes cut from descriptions first, or a
   higher limit, which was set for an unverified 5000-token ChatGPT limit
   (`docs/chatgpt-plugin.md:151-160`). Rejected for the stutter and the
   budget.
3. **`cf_*`**. 14630 bytes. Rejected: decision 2 of the rename plan refused
   `cf` because it is already Cloud Foundry's and Cloudflare's CLI, and a
   model with a Cloudflare connector would read `cf_` as Cloudflare.
4. **Serve both names in the list.** MCP has no alias field, so "both" means
   listing 70 connector tools in about 29600 bytes: fails the 40-tool and
   15000-byte limits, and a model sees each tool twice. In the bridge, 24
   tools in every permission list and tool list. A second MCP server entry
   (`aether` and `cloudfield` both running the bridge) doubles the same way.
   Rejected.
5. **Hidden alias** (kept, as part of 1): list only the new names; accept a
   call by either name through a receiving middleware that rewrites the
   name. Zero budget. It helps a client that cached the old list and a
   script that calls `tools/call` by name; it cannot help Claude Code or
   Codex, which only let a model call tools from the current list.

Alternative to all of them: keep the names (old decision 8). It saves every
saved approval and costs no work; rejected because the owner wants no old
name a person meets and nothing breaks for good under (1): saved allow rules
ask again once per tool.

### Migration (scheme 1)

1. **Accept and write.**
   - Step 1 (release N): every reader accepts both. The dashboard
     recognises `mcp__(aether|cloudfield)__`, `mcp.(aether|cloudfield).`,
     `raw.server` `aether` or `cloudfield`, tool names with or without
     `aether_`, both report reminder leads, and keeps today's legacy table
     (section 3). The server matches both reminder leads
     (`acp_session.go:425,442`). The server gets one names table (old
     `aether_<x>` to new `<x>`, built from the ops and bridge lists) and a
     per-container choice: a container is "new" when its configured
     environment carries a marker set only by servers from step 2 on (for
     example `CLOUDFIELD_MCP_SERVER=cloudfield`; read through
     `runtime.ContainerInfo.Env`, `internal/runtime/runtime.go:206-216`).
     For a new container the server sends ACP name `cloudfield`, the
     `CLAUDE_CODE_TERMINAL_MCP_TOOLS` value `mcp__cloudfield__report`, and
     text naming new tools; for an old or VM container, all as today. The
     connector and the assistant bridge accept calls by either name (option
     5). Nothing writes a new name yet.
   - Step 2 (release N+k): new containers get the marker; the bridge and the
     ops registry list the new names; `ServerName` becomes `cloudfield`; the
     connector lists new names and still accepts old ones; docs, packages
     and prompts say the new names.
   - Old names stop being written to new containers in step 2. They stay
     written to containers created before it, for as long as each lives.
   - Never stop reading: stored transcripts keep `mcp__aether__aether_*`
     forever, and the alias table costs nothing. The rename plan's rule is no
     end date unless a date is given.
2. **Update with live sessions.** The server restarts; Enhanced agents keep
   running under their keepers with their old config. A session started
   before the update keeps `aether` and `aether_*`, and the new server keeps
   naming those in its text to that container because it has no marker.
   This holds across Reopen, Retry Enhanced, Pause and resume, which reuse
   the container (`docs/enhanced-sessions.md:754-756`); it ends when the
   session gets a new container (a new session, or an account switch at a
   usage limit). Sessions launched after the update get the new names. The
   assistant gets a new container on its next use, so its names follow the
   server at once; its restored conversation holds old calls in history.
   Connector clients see new names on their next `tools/list`; calls by old
   names keep working.
3. **Downgrade and trial rollback.**
   - Step 2 to step 1 (the release servers will have by then): clean. Step 1
     reads the marker and keeps serving new names to containers created
     under step 2; the connector and assistant accept both.
   - Step 2 straight back to a release before step 1 (a server that jumped
     over step 1 and failed its trial, or `--version`): containers created
     under step 2 list `report` while the old server tells them
     `aether_report`. `CoordReportReminder` already says "or
     /usr/local/bin/aether-internal report where you have no aether_report
     tool", so agents report through the CLI; reports reach the server by
     socket method, not tool name, so no report is lost. Claude Code adds
     one empty-response rerun per turn there, because the container's
     `CLAUDE_CODE_TERMINAL_MCP_TOOLS` names `mcp__cloudfield__report` and
     the old server sends name `aether` on restore. The old dashboard shows
     those calls as plain tool steps. For a trial rollback that window is
     minutes; for a deliberate downgrade, until those sessions get new
     containers.
4. **Half-finished.** No data moves. The marker, the environment value and
   the staged bridge are written together when a container is created, so a
   container is wholly old or wholly new. A failed update is the updater's
   rollback (point 3). Nothing to finish by hand.
5. **By hand.**
   - Server admin: nothing.
   - Claude Code users who added the connector: optional, to match the
     docs: `claude mcp remove aether`, then
     `claude mcp add --transport http cloudfield https://edge.cloudfield.ai/mcp`
     and `/mcp` to sign in again. Either way, allow rules naming
     `mcp__aether__aether_*` stop matching and the tool asks again. Find
     them with `grep -rn 'mcp__aether__aether_' ~/.claude/settings.json .claude/settings.json .claude/settings.local.json`.
   - Members whose project settings hold rules saved through an agent's
     `allow_always` answer: the same grep in the repository; the agent asks
     again otherwise, and Cloudfield's Always allow, if on, answers.
   - ChatGPT and Claude users: nothing required; each write tool may ask for
     approval again (not known, see above).
6. **Hard-coded old names.**
   - A person's CLAUDE.md, AGENTS.md, saved prompt or team-memory note that
     says "call aether_report": in a new container that tool does not
     exist; the agent sees `report` in its list, or uses the CLI. The alias
     does not cover it (the client refuses unlisted names). Release note.
   - Allow and deny rules in agent settings: stop matching; ask again. A
     deny rule on an old name stops denying; that is the one silent change
     and goes in the release note.
   - A script calling the connector or bridge by old name: covered by the
     alias.
   - A person's `/tmp/aether-mcp.json` for Standard sessions
     (`docs/mcp-bridge.md:49-53`): keeps working; their key is theirs; new
     containers' bridges list new names under it.
   - A registered connector in ChatGPT or Claude: keeps working (same URL);
     cached lists call old names through the alias.
7. **Tests.**
   - Unit (`internal/ops`): every op's old name dispatches to the same op on
     the connector and the assistant, both directions; the names table maps
     each op (old = `aether_` + new); `TestConnectorToolList` at 14492 bytes.
   - Unit (`internal/scheduler`): container without marker, with marker,
     and VM give the expected ACP name, environment value and text, as the
     `containerCLI` tests do.
   - Web (`bun run test`): `assistant-actions.test.ts`,
     `session-rows.test.ts`, `stall-recovery.test.tsx` and
     `action-cards.test.tsx` cases for both schemes and both leads, and old
     transcripts unchanged.
   - Integration: `TestIntegrationUpgradeFromReleaseMidTurn`
     (`internal/server/upgrade_release_integration_test.go`, needs
     `AETHER_UPGRADE_FROM`) must also check that the release's session keeps
     ACP name `aether` and `aether_*` on its bridge after the update, and
     that a session launched after it gets `cloudfield` names. Add a
     downgrade variant: launch on this build, stop, restore the data
     directory copy as the trial does, start the step-1 release, check the
     marked container still gets name `cloudfield` and new-name text.
     `internal/server/testdata/coordagent/main.go:32-34` and
     `soakagent/main.go` hard-code tool names: take them from `tools/list`
     so `TestIntegrationRestartSmoke` and `TestIntegrationRestartAcceptance`
     (`AETHER_RESTART_FULL=1`) run against either bridge. The ACP mock
     (`internal/acphost/acpmock`) must record the config name it received;
     if it does not, add that.
   - Evals: `internal/sessioneval/run.go:277-278`,
     `internal/assistant/eval/testdata/scenarios.json`.
   - By the owner, once, on a test server: a ChatGPT and a Claude connector
     added before step 2, then after it: list refresh, a call by old name,
     approval prompts. This settles the not-known items.
8. **Cost: 4 pull requests. Risk: medium** (a move with a fallback; nothing
   stored moves; other people's agent settings do not follow, and the
   failure is a repeated approval prompt, not a break).
   - PR 1 `feat(dashboard)`: read both server names, both tool schemes and
     both reminder leads (step 1).
   - PR 2 `feat(server)`: names table, per-container choice by marker, both
     reminder leads, call alias on connector and assistant (step 1).
   - PR 3 `feat(connector)`: ops names, connector and
     assistant lists, `ServerName`, `instructions.md`, evals, ChatGPT test
     cases' `tools_triggered`, `docs/connectors.md`, `docs/assistant.md`,
     `docs/chatgpt-plugin.md`, `docs/claude-connector.md`,
     `claude mcp add ... cloudfield` (step 2).
   - PR 4 `feat(scheduler)`: marker on new containers, bridge names, ACP
     name, environment value, coordhooks text, `docs/mcp-bridge.md`,
     `docs/harnesses.md`, `docs/coordination.md`, `docs/dashboard-frontend.md`
     (step 2, same release as PR 3).
   PR 3 and PR 4 each pass 400 lines with tests and docs; they cannot be
   split further without a release where the bridge and the connector
   disagree for no reason.
9. **Moves with:** section 2 (docs command), section 3 (dashboard table
   grows), section 4 (budget). `/opt/aether/aether-server mcp` is the
   sessions-containers group's path; it need not move with this.
10. **Release step:** PR 1 and PR 2 are step 1 and can ship alone. PR 3 and
    PR 4 are step 2: after step 1 is in a **stable** release, so the release
    a stable server rolls back to reads new names, and so laptops' `gui`
    dashboards on stable read them. **Owner decision: submit the Claude and
    ChatGPT listings after step 2**, not before; both guides say nothing is
    submitted, and a published listing's tool change needs re-review
    (rename plan, "Resubmitting the listings", C2). My pick: wait.
11. **Release note:** "Cloudfield's MCP server is now `cloudfield` and its
    tools drop the `aether_` prefix (`mcp__cloudfield__report`); sessions
    started before this release keep the old names, old names still work
    in calls, and saved allow or deny rules for `mcp__aether__aether_*`
    must be saved again."

## 2. `claude mcp add --transport http aether …` in the docs

`docs/connectors.md:328`. Class **a**: a person types it, and the key becomes
the prefix of every tool in their Claude Code. Advice: **rename** to
`claude mcp add --transport http cloudfield https://edge.cloudfield.ai/mcp`,
with one line for people who added it before: their entry keeps working; to
rename it, `claude mcp remove aether` first, or Claude Code lists two servers
with the same tools. Cost 0 (inside PR 3). Risk low (doc only; the entry
lives in the person's own config). Ships with PR 3 so a person changes their
rules once. Release note: covered by section 1's.

## 3. Legacy tool-name aliases in the dashboard

`web/src/lib/assistant-actions.ts:107-110` (`aether_child_*`,
`aether_children`, `*_run(s)` read under today's names) and names no op
registers any more: `aether_list_agents` (`:86`), `aether_integration` (`:98`),
`aether_relaunch_session` (`:58,637`), `aether_close_session` (`:645`)
(coverage.json uncovered record). Class **b**: a person sees the rendered
card verb, never the name. Stays because saved transcripts hold these names
and the dashboard must keep reading them; section 1 adds one layer (strip
`aether_`) in front of this table, it does not replace it. To see it: open
a raw transcript or the file. Found on the way: `internal/assistant/instructions.md:66`
tells the assistant to call `aether_relaunch_session`, which no op registers
(`aether_session_lifecycle` relaunches, `internal/ops/act.go:41`); same on
`main`, for an issue, not this plan.

## 4. Tool-description budget

`internal/ops/connector_test.go:272-296`; numbers in `docs/chatgpt-plugin.md:164-167`.
Class **b**: a contributor sees it fail. Stays as a constraint, not a name. It
decides section 1's scheme: unprefixed frees 322 bytes, `cloudfield_` leaves
2. To see it: `go test ./internal/ops -run 'TestConnectorToolList$' -v`.
PR 3 updates the doc's numbers.

## 5. ChatGPT plugin package identity

`packaging/chatgpt-plugin/plugin.json:3` (`"name": "aether"`),
`packaging/chatgpt-plugin/mcp.json:4` (server key `aether`), the zip
`dist/aether-chatgpt-plugin.zip` (`Makefile:483`, `scripts/chatgpt-plugin.sh:4`,
`docs/chatgpt-plugin.md:29-30,38,83,86`), `scripts/chatgpt-plugin-test.sh:49`
(`.mcpServers.aether`), the plan's check line
`docs/plans/2026-11-15-cloudfield-rename.md:912`, and the review workspace
`aether-demo` (`plugin.json:53,55,64,85`, `docs/chatgpt-plugin.md:244,261,269,279`).
With it, the Claude package directory `dist/aether-claude-connector`
(`Makefile:487`, `scripts/claude-connector.sh:5`,
`docs/claude-connector.md:86,216`, plan `:911`); the Claude listing's name
and slug are already `Cloudfield` and `cloudfield`
(`packaging/claude-connector/listing.json:5,10`).

Class **a**: the developer submitting in the OpenAI portal selects the MCP
`aether` (`docs/chatgpt-plugin.md:86`) and sees the plugin id; reviewers read
`aether-demo` in the test prompts. Whether ChatGPT users see the `mcp.json`
key is not known.

It would be class **c** once published. `docs/chatgpt-plugin.md:58` says
"Nothing here is submitted or approved", so it can still change for free.

Migration:

1. Rename `name` to `cloudfield`, the `mcp.json` key to `cloudfield`, the
   zip to `dist/cloudfield-chatgpt-plugin.zip`, the Claude directory to
   `dist/cloudfield-claude-connector`, `aether-demo` to `cloudfield-demo`.
   Nothing reads the old names after that; no overlap is needed because
   nothing is published.
2. No server, session or update involvement.
3. Downgrade: not applicable (a package, not a release binary).
4. Half-finished: not applicable; one commit.
5. By hand, **owner decision**: before the PR, check both portals as the
   plan's C2 says (`https://platform.openai.com/plugins`, look for a plugin
   named Cloudfield Coding Agents or Aether Coding Agents or its `aether`
   MCP). If one exists, the name is class c: leave it and change only the
   zip and demo names. My pick: rename, after that check.
6. Hard-coded: the plan's C1 check (`jq -r .mcpServers.aether.url`) changes
   to `.mcpServers.cloudfield.url`; nothing else outside the repository.
7. Tests: `make test-scripts` (runs `scripts/chatgpt-plugin-test.sh`) and
   `make chatgpt-plugin claude-connector`.
8. Cost 1 PR (`build: name the listing packages cloudfield`). Risk low.
9. Moves with nothing; do it before either submission.
10. Step 1, alone, now.
11. Release note: none (no shipped behaviour); the PR body says it.

## 6. HMAC context `aether-connector-<purpose>-v1`

`internal/connector/connector.go:512`; the only purpose is `consent`
(`internal/connector/authorize.go`). Class **b**. Stays: it is input to an
HMAC over a consent form that lives for one page view; renaming only voids
consent pages open at the restart and gains nothing. To see it: read the
source or `strings` the server binary. Token prefixes, scopes, audience and
client ids carry no `aether`.

## 7. MCP `_meta` keys `aether/error_code` and `aether/inbox_call_id`

`internal/ops/ops.go:99`, `internal/mcpbridge/tools.go:30,208`,
`internal/mcpbridge/gate.go:313-333`, documented at `docs/mcp-bridge.md:196`.
Class **b**. Stays: `inbox_call_id` is written and read by the same bridge;
`error_code` may be read by a client's code, and changing a key breaks it for
nothing a person sees. To see it: capture a raw MCP error response, or read
`docs/mcp-bridge.md:196`.

## 8. ACP `clientInfo.name` `aether`

`internal/acphost/conn.go:294`. Class **b**. Stays: sent to the agent
adapter at initialize; whether an adapter branches on it is not known, so a
rename risks behaviour for no visible gain. To see it: an adapter's debug
log.

## 9. Assistant prompt markers

`aether://view-context`, `<aether-view-context>`, `<aether-preference-changes>`
(`internal/assistant/viewcontext.go:21,148-149`,
`internal/assistant/preference.go:511`, `instructions.md:133-134`,
`internal/assistant/eval/run.go:92`). Class **b**. Stays: framing the server
puts around data in the assistant's prompt; no screen shows it. To see it:
read a raw assistant transcript in the assistant's home.

## 10. Leftover text: Cloudfield CLI commands in connector-facing text

Prose that prints the old command. Fixed by the copy sweep; both names
resolve today (`docs/connectors.md:100`). Lines:

- `internal/connector/authorize.go:196,350,520` (comment), `:653`;
  `internal/connector/token.go:28`; `internal/connector/connector.go:4`
  (comment).
- `internal/ops/launch.go:192,194`; `internal/mcpbridge/memory.go:96`;
  `internal/assistant/instructions.md:17`.
- `cmd/aether/mcp.go:58,103,153,156,158,165`.
- `packaging/claude-connector/listing.json:16` ("a one-time code from aether
  mcp").
- `internal/scheduler/agent_login.go:159,161`;
  `internal/children/accounts.go:118,153,162` (found by the second pass; may
  also sit in another group's sweep).
- `docs/connectors.md:27,71,109,122,153,155,160,376,1195,1196,1199,1214`;
  `docs/chatgpt-plugin.md:215`. Several quote error text the code prints;
  change them with the code.

35 lines. `sudo aether-server` and `systemctl … aether-server` lines follow
the rename plan's server-unit row: `cloudfield-server.service` is created on
hosts by `v0.9.0` and `v0.10.0` (`internal/serverunit/serverunit.go` at both
tags), so printed lines may switch. `internal/edge/service/templates/choose.html:8`
belongs to the edge group.

## 11. Leftover text: dashboard Settings commands

- `web/src/routes/settings/connectors.tsx:45` (`sudo aether-server update`),
  `:200` (`aether member link --github <login>`), `:477`
  (`sudo aether-server edge status`), `:578,590` (`aether mcp code`).
- `web/src/routes/settings/remote-access.tsx:89-90` (`aether edge connect`,
  a copy button).
- `web/src/routes/settings/server.tsx:112` (copy button
  `sudo systemctl restart aether-server`).
- `web/src/routes/settings/notifications.tsx:43` (`aether gui`), `:95`
  (`sudo aether-server slack setup`).
- `web/src/routes/settings/this-computer.tsx:91` (`aether link`), `:299`
  (`aether logout`), `:40` (comment).

13 lines. The CLI's own help already says `cloudfield`
(`cmd/aether/mcp.go:20-28`), so Settings disagrees with it today.

## 12. Records that belong to other groups

| Record | Group |
| --- | --- |
| `edge.onaether.dev` in connector resource URLs | edge |
| `aether-internal` / `cloudfield-internal` in prompts | sessions-containers |
| Hook, plugin and extension names (`aether.ts`, `aether-inbox`, `aether-mailbox`, …) and their internal keys (`aether.opencode.mailbox`, `aether-mailbox-pending`, …) | sessions-containers |
| `AETHER_NATIVE_HOOK_OWNER`, `AETHER_MANAGED_NATIVE_WAKE`, `AETHER_STATUS_OWNER` | sessions-containers |
| `AETHER_RUN_ID` and the other seven `SessionEnv` names | sessions-containers |
| `/run/aether-signing` | sessions-containers |
| `/run/aether-assistant`, `/opt/aether-assistant`, `AETHER_ASSISTANT=1` | sessions-containers |
| SSH subsystem `aether-assistant` | server-data |
| `aether:connector-move-claims`, `aether.ios-install-hint.dismissed` (dashboard storage keys) | desktop-phone-syncd |
| `io.aether.android`, `aether-android.aab`, `aether://run` in the listing | desktop-phone-syncd |
| `aether_edge_refusals_total`, `AETHER_EDGE_OPENAI_CHALLENGE`, `AETHER_EDGE_REVIEWER_ACCOUNT_FILE`, `/var/lib/aether-edge/reviewer.json`, `/etc/aether-edge/aether-edge.env` | edge |
