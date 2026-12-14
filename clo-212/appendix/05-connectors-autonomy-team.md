# CLO-212 · Connectors, autonomy and team: code-true baseline

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

Paths are repository-relative. `file:a-b` means lines a to b at that commit. "Not found" means the search found nothing in the code. This file goes deeper than the earlier research for ticket CLO-174 (CLO-174) and does not repeat its tool inventory. 04-assistant-today.md covers the same ground from the phone side.

The load-bearing claims were checked against the code: `decide.go:209`, `question_answer.go:162-164`, the `queue.go` callers, `read.go:169-182` and `memory.go:97-100`.

## Vocabulary trap

The code uses "connector" for one direction only.

- **Inbound connector.** ChatGPT or Claude drives Cloudfield over MCP: `internal/connector`, `docs/connectors.md`.
- **Outbound integration.** Cloudfield calls Linear, Slack or GitHub. The code has no shared name or package for these.

The dashboard mixes both under **Settings → Connections**, described as "Services Cloudfield works with on your behalf". It lists **ChatGPT and Claude** (inbound), **Linear** and **GitHub** (outbound) (`web/src/routes/settings/registry.ts:31,54-56`). Slack sits under Notifications. The overhaul needs two names. This file says **inbound connector** and **integration**.

---

# Topic 1 · External tools

## 1a. Inbound connector (internal/connector)

- **What it is.** An MCP server behind its own OAuth 2.1 server, for ChatGPT and Claude custom connectors. Its "tools then run in process as that member" (`internal/connector/connector.go:1-5`).
- **Whom it serves.** One member, per device.
  - A connector row holds `Member`, `Device`, `Provider`, `Subject`, `ClientName` and `Scopes` (`internal/store/connector.go:48-63`).
  - Every request re-checks the member and the device that minted the token (`connector.go:256-276`).
  - There is no team connector.
- **How it is authorized.**
  - The member pastes a pairing code from `cfd mcp`, or the edge asserts their account (`internal/connector/authorize.go:320-362`).
  - The consent page sets the scopes. `read` is always granted. `write` (**Launch and message**) and `control` (**Stop and approve**) are checkboxes (`authorize.go:403-412, 650-651`).
- **Tokens.**
  - Access tokens last 1 h, refresh tokens 30 days and authorization codes 60 s (`connector.go:47-50`).
  - Tokens are stored as SHA-256 hashes (`internal/store/connector.go:65-70`, `connector.go:528`).
  - A reused rotated refresh token revokes the connector (`internal/connector/token.go:152-160`).
- **What it serves.**
  - `ops.RegisterConnector` lists the ops of the granted scopes only (`internal/ops/ops.go:410-411`).
  - The same op layer serves the Assistant, filtered by tier instead of scope (`ops.go:212`).
  - Writes are throttled to a burst of 30, then 1 every 2 s (`connector.go:55-58`).
  - Each write is logged with method, target and result (`connector.go:318-319`).
- **Tool budget.**
  - At most 40 tools. At most 15,000 bytes of names, descriptions and schemas in total, and 3,500 per tool (`internal/ops/connector_test.go:267-297`).
  - I ran `go test -run TestConnectorToolList -v ./internal/ops` at HEAD: **35 tools, 14,984 bytes. 16 bytes are left.**
  - Decision D12 of the assistant-liaison plan freezes new tools until R3, then raises the budget by 2,000 bytes (`engineering/plans/2026-12-04-assistant-liaison.md:93`).
  - The 15,000 figure is Cloudfield's own margin under one unverified forum report (`engineering/chatgpt-plugin.md:151-157`).
- **The Assistant's own tool list has no budget.** I found no byte or count test in the `internal/ops`, `internal/mcpbridge` or `internal/assistant` tests.
- **Found on the way: stale consent copy.**
  - The consent page says "every member can read every run on this server, so it can read all of them" (`authorize.go:643`).
  - The guide says a connector reads only the workspaces the member reaches (`docs/connectors.md:355-358`).
  - Workspace access (migration v111, `internal/store/migrate.go:2597-2615`) makes the guide right.

## 1b. Outbound integrations

### Linear

- **Who connects.** Each member, alone, with a personal API key in **Settings → Connections → Linear** (`docs/linear.md:33-40`). There is no admin step. The methods are guarded by `permissions.View` (`internal/sshd/linear.go:37-83`).
- **Where the key lives.**
  - It is one file per member, `<data>/linear/<member-id>.key`, mode 0600 in a 0700 directory, outside `aether.db` (`internal/linear/api/keys.go:21-33`, `docs/linear.md:112-121`).
  - It is never mounted into a session or set in its environment (`docs/linear.md:116-120`).
  - There is no shared or workspace key.
- **API.** Read only: `viewer`, `teams`, the first 50 assigned open issues, and one issue's `identifier`, `title`, `url` and `state` (`internal/linear/api/client.go:73-151`).
  - The package has no GraphQL mutation.
  - The guide says "Cloudfield does not create or update issues" (`docs/linear.md:10`).
- **Callers.** Only the member's own control channel (the dashboard). "A connector is refused every one" (`docs/linear.md:128-131`).
- **The Assistant cannot call Linear.**
  - The tool socket's allowlist `tiers` has no `linear.*` method (`internal/assistant/tools/tools.go:44-113`).
  - An unlisted method returns `method not found` (`tools.go:239-244`).
  - Its only Linear touch is a string: `aether_launch_session` takes `linear_issue_url`, or uses the first Linear URL in the task (`internal/ops/write.go:53, 341-345`).
- **What sessions get.**
  - The link goes into the role card and branch name (`internal/scheduler/coauthors.go:102`, `internal/scheduler/branch_name.go:316`).
  - A linked session's PR gets `Fixes <ID>` (`docs/linear.md:30-31`).
  - Sessions never get the key.

### Slack

- **Who connects.**
  - An admin installs the app once on the host with `sudo cfd-server slack setup` (`docs/slack.md:8-60`).
  - Each member then links their own Slack account with a one-use code (`docs/slack.md:78-90`).
- **Credentials.**
  - Two server-wide token files sit under `<data>/slack/` (`internal/slack/tokens.go:23-60`).
  - Each member has a `SlackLink` row with `Member`, `Device`, `TeamID`, `UserID` and `Channel` (`internal/store/slack.go:17-24`).
- **What it does.**
  - It DMs the session owner the same needs web push sends.
  - A thread reply becomes `run.inject` as that member, and buttons answer needs (`docs/slack.md:117-160`, `internal/slack/act.go:124-158`).
  - It acts "through the connector path" with its own write throttle (`internal/slack/slack.go:1-5`, `act.go:220-236`).
- **The Assistant has no Slack access.** It can neither read nor post: `internal/slack` has no non-test reference to the Assistant, and no Assistant method reaches Slack.

### GitHub

- **Who connects.** The dashboard's **Connect GitHub** is admin-only.
  - The component renders nothing for a non-admin (`web/src/components/github-connection.tsx:19,87`).
  - The server refuses a non-admin with `requireAdmin` (`internal/sshd/github.go:21-23, 140`).
- **How.**
  - It runs `gh auth login --web` in the admin's own environment terminal (`internal/scheduler/github_oauth.go`, the exec command in the header).
  - "gh remains the OAuth client and the sole writer of its native credential."
  - This is not a GitHub App install.
- **Credential.** Each member's own `~/.config/gh/hosts.yml` in their home, read through `memberhome` (`internal/github/github.go:25, 67-71`).
- **What the Assistant reads.** `run.pr.status`, `run.pr.feedback` and `run.evidence.list` are `tierRead` (`tools.go:73-75`).
- **What the Assistant writes.** `run.pr.create` and `run.pr.merge` are `tierConfirmed` (`tools.go:97-98`).
  - The server checks `Push` plus `Steer` (`internal/sshd/runrepo.go:113-133`).
  - It acts with the session's **account member** and refuses if that account changed (`runrepo.go:100, 139-141`).
  - Grants map create to `act.pr_create` (not released) and merge to `merge.when` (outside the default ceiling) (`internal/grant/decide.go:118-119, 127`).
- **Sessions** use `gh` from the member home in their own shell (`docs/environment-home.md:11-13`).

| Integration | Who connects | Credential, scope | Assistant reads | Assistant writes |
|---|---|---|---|---|
| Linear | each member | key file per member | none | none (URL on launch) |
| Slack | admin installs; each member links | server token files; `SlackLink` per member | none | none |
| GitHub | admin in the dashboard; any member via own `gh` | `hosts.yml` per member home | PR status, feedback, evidence | PR create, merge (card) |
| Inbound connector | each member, per device | hashed tokens, `connectors` table | n/a | n/a |

## 1c. Can a team give the Assistant a new tool today?

No supported way. Five facts in the code rule it out.

1. **One MCP server, fixed in code.**
   - The Assistant's ACP session gets one MCP server, `aether`, which runs `cloudfield-server mcp --assistant` (`internal/assistant/assistant.go:617-619`).
   - No setting or file adds another.
2. **A Go allowlist.**
   - That server exposes `ops.RegisterAssistant` (`internal/mcpbridge/assistant.go:16-17`).
   - The tool socket refuses any method missing from the Go map `tiers` (`tools.go:42-44, 239-244`).
3. **The home is wiped every start.**
   - Each start deletes everything in the Assistant home except the sign-in files and session directories (`internal/scheduler/assistant_home.go:20-31, 52-95`).
   - That removes `~/.claude.json`, `~/.claude/settings.json`, skills and `~/.codex/config.toml`.
   - The sign-in file is rewritten to an allowlist of keys (`assistant_home.go:162-204`).
   - `docs/security.md:1066-1073` says why: a login file can carry "MCP tokens and plugin secrets".
4. **The cwd and the policy are read-only.**
   - `/assistant` is mounted read-only. Managed settings are server-written and mounted read-only over `/etc/claude-code` and `/etc/codex` (`internal/scheduler/assistant_container.go:26-55, 225-236`).
   - The adapter comes from the shipped registry only: "neither a member's definition nor a server-wide override decides what runs" (`internal/scheduler/assistant_host.go:25-28`).
5. **No credentials inside.**
   - The environment is `HOME`, `PATH`, `CLOUDFIELD_ASSISTANT=1`, `NO_BROWSER=1` and the agent's permission env (`assistant_container.go:241`, `assistant.go:590`, `assistant_host.go:37-47`).
   - The container mounts nothing from any member's home and no workspace secret (`assistant_container.go:195-198`).

**The Assistant's shell is not a supported tool path.** Current behaviour, stated as a limit.

- **What is true today.**
  - The agent runs in a mode "that acts without asking": `bypassPermissions` for Claude Code (`assistant_host.go:34-36`, `internal/harness/harness.go:493`).
  - Its container spec sets no `Egress` (`assistant_container.go:272-284`). Egress control limits sessions only: "Sessions are the only containers it limits" (`docs/environments.md:1001-1003`).
- **Why it must not be built on.**
  - A credential given in chat would sit in the transcript.
  - Shell commands raise no card and write no audit row: only tool-socket calls are audited (`internal/sshd/audit.go:135-157`).
  - Nothing persists to the next start.
  - The instructions say not to: "Never reveal secrets", "Never bypass a confirmation: no ... shell command ... or API request", and "Refuse to remember ... tokens" (`internal/assistant/instructions.md:346-349, 373`).

**What the named packages are.** None of them is an external-tool registry.

- `internal/mcpbridge` is the in-container MCP server for **sessions**: coordination tools plus two memory tools (`docs/mcp-bridge.md:1-9`). In `--assistant` mode it is the Assistant's tool bridge (`mcpbridge/assistant.go:12-17`).
- `internal/grant` holds Assistant authority per member per workspace (§2a).
- `internal/permissions` holds role checks.
- `internal/secretstore` keeps workspace secret variables, one 0600 JSON file per workspace (`internal/secretstore/secretstore.go:1-2`).

### What a team does today to have "the Assistant create a Jira ticket"

**A. Delegate to a session.** This works.

1. The workspace owner or a super admin adds `JIRA_API_TOKEN` as a workspace secret (`docs/environments.md:836-850`).
2. If egress control is on, they allow the Jira host (`environments.md:979-995`).
3. The member gives their agent a Jira MCP server or CLI, with `cfd config push` into `~/.claude` (`docs/environment-home.md:253-262`) or a repository `.mcp.json`.
4. The member asks the Assistant to launch a session with "create ticket X". The launch is a card, because `run.launch` is `tierConfirmed` (`tools.go:77`).

The costs:
- The card shows the task, not the Jira write. The Jira call runs under the session's permission tier and Always allow.
- The secret is available to every session in the workspace (`docs/security.md:34`).
- The outcome returns as a report the Assistant can read (`run.report.get`, `tools.go:51`).
- A sandbox runs for one API call.

**B. The Assistant's shell.** Unsupported and unaudited (see above).

**C. Outside Cloudfield.** The member adds a Jira connector and the Cloudfield inbound connector to Claude.ai or ChatGPT, and the external client does both.
- Cloudfield sees only its own calls.
- The v2 plan names this exposure: "the external host's own tools and content, which Aether cannot see" (`engineering/plans/2026-11-03-assistant-v2.md:486-491`).

## 1d. How sessions get external tools today

- **Member home config.**
  - Agent settings, skills, hooks and MCP configuration live in folders such as `~/.claude`, which sessions read from the member's shared home.
  - They are uploaded with `cfd config push` (`docs/environment-home.md:3-5, 253-262`).
  - This is per member.
- **Workspace variables and secrets** come from the workspace owner or a super admin. They apply to every new session (`docs/environments.md:836-850`) and are stored by `secretstore`.
- **Repository files** such as `.mcp.json` arrive with the checkout. The agent reads them itself. Cloudfield does not manage them.
- **Enhanced sessions.** Cloudfield passes only the `aether` MCP server over ACP (`internal/scheduler/acp_driver.go:1355-1368`). The agent adds whatever its home config names.
- **Bounds.**
  - Tools inside a session reach the server only through the coordination socket, which "serves none of these calls" (member-only methods) (`docs/security.md:533-535`).
  - Egress control applies when it is on.

So "the Assistant delegates to a session" works today. The session inherits the member's home config and the workspace secrets.

## 1e. Design constraints for "a team adds a connector"

1. **Where a registry could live.**
   - There is no integration table, package or method namespace. `integration_candidates` is git integration and unrelated (`internal/store/migrate.go:958-977`).
   - Authority hangs off three Go maps:
     - `tiers` (`tools.go:42-43`), which a test holds equal to the ops list;
     - `capabilities` (`decide.go:105-119`);
     - `RuleMethods` (`decide.go:92`).
   - `TestEveryActionHasAGrantCapability` (`internal/assistant/tools/grant_test.go:17`) fails on a new method that lacks a capability.
   - A registry therefore needs either a generic server method ("call integration tool X") or per-tool server code.
   - A second MCP server on the ACP session (`assistant.go:617`) would bypass cards and audit.
2. **Credentials.**
   - Every outbound credential today is per member: the Linear key file, the Slack link, the `gh` login in the member home.
   - Team-level stores are only workspace secrets, which every session reads, and Slack's host-only files.
   - A shared credential that sessions must not see has no store.
   - The Linear pattern fits personal sign-ins: outside the DB, never mounted, member-only methods, refused to inbound connectors (`docs/linear.md:112-131`).
3. **Confirming an external write.**
   - Cards carry `Method`, `Summary` and `Params` (`internal/protocol/assistant.go:90-104`).
   - Summaries are written per method (`tools.go:515-525`).
   - A parked card is rebuilt and refused when the proposal changed (CLO-174).
   - Auto-approval and rules pass only `RuleMethods` (`run.launch`, `run.inject`, `run.kill`, `env.save`) and never another member's run (`decide.go:92`, `internal/assistant/confirm.go:31-35`).
   - A new `tierConfirmed` integration method would get a card automatically and no automatic pass. It then needs a grant capability or a `restricted` entry, plus a summary that names the external target.
4. **Audit.** Every Assistant write is audited with `via=assistant` (`internal/sshd/audit.go:31, 135-157`). A server-side integration method inherits this. A shell call does not.
5. **Tool-list size.**
   - The inbound list has 16 bytes free.
   - The Assistant list has no budget. Nobody measures its context cost.
6. **Egress.**
   - The Assistant container has unrestricted egress. Sessions follow the workspace list.
   - Server-side calls, as Linear and Slack make, keep credentials out of every sandbox.
7. **Who may add an integration.**
   - Workspace settings, environment and secrets need `WorkspaceAdmin` (`internal/sshd/settings.go:22`, `internal/sshd/environment.go:22`).
   - Server-wide items need a super admin or the host (`docs/slack.md:10`, `internal/sshd/run_limits.go:99`).
   - A team integration maps onto `WorkspaceAdmin`. A personal one maps onto the Linear pattern.

---

# Topic 2 · How much the Assistant decides alone

## 2a. Acting with and without a tap

The method's tier decides first (`tools.go:44-113`).

- **No card: `tierRead`.** All reads.
- **No card: `tierReversible`.**
  - Covers `run.pause`, `run.resume`, `assistant.remember`, `watch.create` and `watch.update` (`tools.go:80-81, 103, 109-110`).
  - Reopening an ended session is promoted to a card (`tools.go:261-267, 279-296`), as is a watch that relays into sessions (`tools.go:257, 265-266`).
- **Card: `tierConfirmed`.** Everything else.

A confirmed call passes without a tap in three ways, checked in this order (`confirm.go:43-53`).

1. **Grant.** `grant.Decide` passes when every condition holds (`decide.go:205-305`):
   - the member's grant for the workspace holds the capability;
   - the ceiling allows it;
   - a turn is running;
   - the session is the member's own;
   - nothing is paused.

   Only `answer.questions` is released, and `observe` gates nothing (`decide.go:125-134`). An answer must be one option on an open question that is not `in_person` (`decide.go:213-245`).
2. **Approval rule.** The member creates one with "Always approve this kind" (`internal/assistant/rules.go`). Rules cover `RuleMethods` only, and never another member's session (`rules.go:100-106`).
3. **Auto-approval.** A per-member switch, off by default. It covers `RuleMethods` and never another member's run (`confirm.go:31-35`).

**Never passed without a tap:**
- the `restricted` list: template launch, env save, launch defaults set, protect, handoff, adopt, memory pin and unpin, remember, forget, discard (`decide.go:96-100`);
- `memory.add`, which no capability names (`decide.go:103`);
- anything on another member's session (`decide.go:209`);
- any call no running turn vouches for (`confirm.go:51-52`, `decide.go:181, 210`).

**Session tool permissions are a separate system.**
- Always allow is set per session, defaulting from a member setting (`internal/acphost/session.go:81-83`, `cmd/aether/run_prompts.go:15-56`).
- It answers only a unique `allow_once` option on allowed tool kinds (`internal/acphost/items.go:223-244`) and records `Auto{By, From}` (`items.go:220`).
- The Assistant may not set it (`internal/sshd/auto_allow.go:35-37`).

**What is logged.**
- Every pass is written to the transcript before it runs. "One that cannot be recorded does not run" (`confirm.go:52-53`, `noteAction` at `confirm.go:372-395`).
- A grant pass names the grant version (`confirm.go:250-251`).
- Audit entries carry `Approval`, `GrantID`, `GrantVersion` and `CardID` (`internal/store/audit.go:37-56`).

## 2b. Can an event wake the Assistant?

No. The pipeline is built up to the last step.

| Stage | State | Source |
|---|---|---|
| Record | Built. Questions and failed cards become member events | `internal/coord/questions.go:153`, `internal/assistant/card.go:556`, wired `internal/server/server.go:650` |
| Route | Built. Routes to handled, dropped, digest, inbox or open. "Open" needs the member's own session, inside a grant, not in-person, not FYI and not finished | `internal/memberevent/policy.go:43-60` |
| Batch | Built. 2 min for blocking, 10 min otherwise, earlier ahead of deadlines | `internal/store/wake_batch.go:17-22, 47-60, 126` |
| Follow | Built. Grants keep watches on eligible runs and sweep missed needs | `internal/watch/grant_follow.go:16-34` |
| Prepare | Built, never called. `BuildStatePack` is called only by tests, and its budget line reads "not counted yet" | `internal/assistant/statepack.go:22-24, 48, 172` |
| Start a turn | **Missing.** `Service.Prompt` has two callers: the dashboard and the inbound connector | `internal/assistant/queue.go:83`, `internal/sshd/assistant.go:132`, `internal/sshd/assistant_ask.go:255` |

- Watches write a notice into the conversation and start no turn (`internal/watch/assistant.go:30-41`, `internal/assistant/notice.go:40`).
- Claude Code's own timers, `ScheduleWakeup` and `CronCreate`, are denied (`assistant_container.go:43-45`, `assistant.go:626-627`).
- A finished session routes to the digest and never wakes (`policy.go:52-53`).

**What is missing.** This confirms CLO-174.

- **Trigger.** Nothing consumes a closed batch. `WakeState` has no caller outside the unused state pack.
- **Authority.**
  - `grant.Decide` requires `Origin.Running` (`decide.go:39-46, 181, 210`), and no code makes an origin for a wake turn.
  - Only `answer.questions` is released.
- **Budget.**
  - D10 plans 100 wakes per rolling 24 h per member and 24 answered needs per lead tree (`assistant-liaison plan:91`).
  - `Grant` has no budget field (`internal/store/delegate_grant.go:78-93`).
  - `over_budget` does not appear in non-test Go code.
- **Log.**
  - Audit and `delegate_actions` cover answers (`internal/sshd/question_answer.go:170-196`).
  - Not found: the stored reason and evidence the plan asks for.
  - Not found: "Handled for you" and Overrule in `web/src`. Plan R2.4 (dashboard) and R2.5 (health pushes) are not found.

The standing-jobs plan (`engineering/plans/2026-11-03-assistant-signin-and-standing-jobs.md`) deferred "run a standing job" (`:212`) and phase 2c (`:248-290`). The December assistant-liaison plan supersedes it.

## 2c. Who answers a session's question or permission request

- **Owner questions** (`ask --owner`):
  - The question goes to `cmp.Or(controller, owner)`, when that person holds `Steer` (`internal/sshd/attention_ask.go:88-95`).
  - It is answered through `question.answer`.
  - In-person questions are refused to connectors (`question_answer.go:376-388`) and to the Assistant "even on a card" (`question_answer.go:162-164`).
  - The Assistant also needs grants engaged (`tools.go:298-317`).
- **Permission requests.** These are `run.input.respond`, which the Assistant calls as `decide_approval` on a card.
  - The call is admitted without a lease only when nobody else holds control (`internal/sshd/input_respond.go:87-121`).
  - It can never grant persistent allow (CLO-174).

**Records.**
- `store.Question` has `AnsweredBy`, `AnsweredThrough` and `AnsweredDevice` (`internal/store/questions.go:70-96`).
- `QuestionAnswer` has `By`, `ByName`, `Through`, `Device` and `Delegate` (`questions.go:48-62`).

**An Assistant answer is not a typed actor.**
- `AnsweredBy` is always the member.
- The Assistant shows only in three places:
  - the `AnsweredThrough` text "Assistant under grant <id> v<n>" (`question_answer.go:173`);
  - a `delegate_actions` row, written before the call and marked failed on error (`question_answer.go:170-196`);
  - `via=assistant` on the audit row.
- A card a person approved is recorded as the person's answer (`question_answer.go:152-156`).
- `internal/attribution` is only the member colour palette (`internal/attribution/attribution.go:1-4`).
- Assistant messages carry `via = "the Assistant"` (`internal/sshd/collaboration.go:303-310`, `internal/domain/via.go:12`) and show an **Assistant** badge (`docs/connectors.md:1168-1169`).

**CLO-177 drafts.** All four were open when I ran `gh pr view`. None adds a typed answering-actor field.

- **#2693.**
  - Questions get a `version`. Options can carry up to 4 pictures, and `replaces` makes version n+1.
  - `question.answer` takes `version` and `idempotency_key`. A mismatch returns `version_changed`.
  - Answers record their kind (`option`, `words`, `default`). CHECK constraints in migration v166 stop a default from naming a person.
- **#2710.**
  - Inbound connectors answer by the version shown, under key `connector-answer-<id>-v<version>`.
  - The Assistant's rows for picture, grouped or later-version questions omit the version and point at the person. So **the Assistant cannot answer those questions**.
- **#2713.**
  - An unknown or unreachable question returns `CodeNotFound`.
  - The audit `Target` becomes the question id.
  - `audit.list` shows another member's entry only to a reader who reaches all workspaces of the asking session.
- **#2724.**
  - It turns on `PictureQuestions`, which is a compiled-in value.
  - It waits on the owner and 16 PRs.

## 2d. Settings an autonomy level could reuse

| Machinery | Scope | Source |
|---|---|---|
| Grant: capabilities, expiry, version, writer `By/Via/Device/Card` | **member × workspace** | `internal/store/delegate_grant.go:66-93` |
| Ceiling. Default: everything but `merge.when` and `directive.broadcast` | workspace, set by admin | `delegate_grant.go:39-45`, `decide.go:291-305` |
| Pause (suspends all grants) | member | `decide.go` (`GetPause`), `cfd grant pause` |
| Assistant settings: `AutoApprove`, rules, `ShareView`, preferences, Off, model | member | `internal/store/assistant.go:39-67`, `confirm.go:266-349` |
| Preferences | member, optionally per workspace | `internal/store/preference.go:14-39` |
| Launch defaults | member | `internal/ops/defaults.go:20-31` |
| Always allow (session tools) | session, defaults from member | `internal/acphost/session.go:81-83`, `internal/ops/write.go:326,373,423` |
| Run limits (CPU, memory, pids) | session override, server limit | `internal/domain/domain.go:454-460`, `internal/protocol/run_limits.go:3-28`, `internal/sshd/run_limits.go:99` |
| Cost budget (refuses new runs only) | workspace | `internal/cost/budget.go:13-30` |
| Subsession limit `MaxLive` | workspace, per parent tree | `cmd/aether/workspace_settings.go:22,50,118` |
| `questions`, `steer_others` | workspace | `internal/sshd/settings.go:22` |

- **Per person and workspace.** The grant already has this shape, and it is versioned.
- **Per piece of work.** Not found. No grant, rule or setting is keyed by session, launch or objective.
  - The R3 objective is the planned home (`assistant-liaison plan:58, 663-685`).
  - Always allow is per session, but it governs the session agent's tools, not the Assistant.

## 2e. Safety rails that exist

- **In-person questions** are refused to the Assistant, to connectors and to grants. They route to the inbox and never wake the Assistant (`question_answer.go:162-164, 384-386`, `decide.go:230`, `policy.go:54-55`).
- **Another member's session** is never auto-approved, covered by a rule, or granted (`confirm.go:31-35`, `rules.go:100-106`, `decide.go:209`).
- **The restricted list** (`decide.go:96-100`), and capabilities not yet released (`decide.go:127`).
- **Merges** need the expected head (CLO-174, `pr.go`), and merging is outside the default ceiling.
- **No control lease.**
  - The Assistant is refused `control_session_id` and `control_generation` (`internal/sshd/local.go:49-55`).
  - Its inject into a session another member controls waits 45 s for that member to moderate (`internal/collab/collab.go:26-28`).
- **Protected sessions.** `Steer` and `Kill` are denied on a protected session (`internal/permissions/permissions.go:221-240`).
- **Close check.** `run.close_check` is only a read (`tools.go:48`). Not found: any enforcement beyond the card.
- **Spend.**
  - The only limit is the workspace cost budget, checked at launch.
  - The Assistant's own turns bill the member's login and are counted nowhere ("not counted yet").
- **CLAUDE.md merge gate.** Changes to "anything that answers for a person (such as always allow)" need a security pass. Every autonomy level is such a change.

---

# Topic 3 · Team

## 3a. Whose Assistant

- **One per member.**
  - `Service.members` is a `map[domain.MemberID]*member` (`internal/assistant/assistant.go:129, 231-239`).
  - The tool socket is bound to the member (`assistant.go:70`), wired as `s.ssh.AssistantLocal(member)` (`internal/server/server.go:645`).
- **Each member's Assistant has its own:**
  - **sandbox:** everything under `<assistant dir>/<member>/` (`assistant_container.go:64-86`);
  - **login** (`assistant_home.go:20-22`, `docs/security.md:1063-1068`);
  - **conversation:** `store.AssistantSession{MemberID}` (`assistant.go:604`);
  - **settings, rules, grants and private preferences** (CLO-174).
- **Memory.** No private Assistant memory exists beyond preferences. Claude auto-memory is off (`assistant_host.go:50-52`).
- **No team Assistant and no shared conversation.** Not found.

## 3b. What member A's Assistant may do to member B's sessions

The Assistant uses the same handlers as its member.
- `AssistantLocal` dispatches like A's SSH channel, plus a context flag (`internal/sshd/local.go:15-45, 75-91`).
- `registerGuarded` re-reads A's role and runs `permissions.Check` on every call (`internal/sshd/guard.go:92-146`).

The permission rules (`internal/permissions/permissions.go`):
- A workspace A does not reach reads as "not found" (`:93-120`).
- `Steer` and `Kill` need collaborator. They pass for the session owner. They are denied on a protected session or under `steer_others=admins_only` (`:221-240`).
- Handoff needs the owner or an admin (`:206-210`).
- Protect needs the owner or an admin (`:211-220`).
- Access comes from `workspace_grants` and `owner_member_id`, migration v111 (`internal/store/migrate.go:2597-2615`).

| On B's session | A by hand | A's Assistant |
|---|---|---|
| Read state, history, reports | yes, if A reaches the workspace (`internal/sshd/run_list.go:26-31`) | same |
| Message | yes; held 45 s if someone controls | always a card, marked `OtherMember` (`tools.go:643-650, 1039-1058`) |
| Pause or resume an open session | yes | reversible tier (`tools.go:80-81`); the plan puts it behind a card |
| Stop, close, archive, switch mode | with `Kill` or `Steer` | always a card |
| Take control (lease) | yes | **never** (`local.go:49-55`) |
| Answer B's owner question | only if A holds control | **no**: A is not the recipient (`question_answer.go:240-259`) |
| Decide B's permission request | yes if A steers | card, only when nobody holds control (`input_respond.go:87-121`) |
| Handoff, protect | owner or admin | card; on the grants' restricted list |
| Set Always allow | yes if A steers | **never** (`auto_allow.go:35-37`) |

**The Assistant is never wider than its member.** It is narrower in five ways:
- it holds no lease;
- every write to another member's session needs a card;
- no rule, auto-approval or grant covers another member's session;
- it cannot answer in-person questions;
- it cannot set Always allow or adopt (`internal/sshd/run_adopt.go:24-27`).


## 3c. Who is steering

- **Control is a lease.** `control.Service` gives "ephemeral authority to steer one run" (`internal/control/lease.go:1, 15-44`).
- **The wire already names the people.** `Run` has `MemberID` (owner), `ControllerMemberID`, `LastControllerMemberID` and `LaunchedBy` (`internal/protocol/wire.go:18-20, 62, 128-134`).
- **Moderation.** Inject moderation and the 45 s steering delay live in `internal/collab/collab.go:26-28, 483-485`.
- **The Assistant cannot see any of this.**
  - `runRow` has id, state, activity, needs_you, workspace, harness, created_at, url, waiting_until and untrusted text (`internal/ops/read.go:169-182`).
  - `get_session` adds the launch receipt, branch, questions, report, PR, parent and children (`read.go:445-640`).
  - `grep` finds no owner, controller or `member_id` field in `read.go`.
  - So it cannot say "member X owns this, member Y is steering".
  - It learns the owner only from a card summary or a control-held error (`tools.go:1039-1058`).
  - Presence and watchers: not found on its read path.

## 3d. Team memory

- **Reads.** `memory_search` and `memory_show` are `tierRead` (`tools.go:66, 90`).
- **Writes.**
  - `memory_add`, `memory_pin` and unpin are `tierConfirmed` (`tools.go:91, 99-100`).
  - The server requires `Push`, which means collaborator (`internal/sshd/memory.go:40-45`).
  - The Assistant has no remove tool.
- **Pinning.**
  - Pin is on the restricted list, so it always needs a card (`decide.go:96-100`).
  - The Assistant pins at workspace scope (`internal/ops/memory.go:122`), so the pin reaches every new session's brief.
- **Attribution.**
  - An Assistant-added note is stored as `Source: MemoryFromMember`, `AuthorID: member` (`internal/memory/memory.go:97-100`), the same as a note the member added.
  - Only the `via=assistant` audit row tells them apart (`internal/sshd/audit.go:135-157`).
- **Private versus team.** Private preferences stay with the member and never reach sessions (CLO-174). Team notes are shared across the workspace.

## 3e. Agent-to-agent layer (internal/coord)

- **No mail tools.** The Assistant has no `coord.send`, `coord.ask`, inbox or report method.
  - It can only list messages, read-only (`coord.messages.list`, `tools.go:69`), filtered by reach (`internal/sshd/coord_messages.go:80-84`).
- **How it reaches a session.** Three ways: `run.inject` (a person-style prompt, card), `run.room.post` (card), or a watch's `relay_to` notice (`tools.go:79, 87`).
  - A person-style prompt cancels the session's wait conditions (CLO-174).
- **`ask --owner`.**
  - The question is addressed to a person: the owner or the controller.
  - The Assistant sees it only through its own member's `attention.list`.
  - It can answer only for its own member, under a grant, with an option, and never an in-person question (`attention_ask.go:88-95`, `decide.go:205-245`).
- **No session can address the Assistant.** Not found.

## 3f. Roles

- **The roles** are `viewer`, `collaborator`, `admin` and `super_admin` (`internal/domain/domain.go:478-489`).
- **Workspace owner.** `owner_member_id` names it, and the owner is always an admin (`internal/sshd/admin.go:366-368`).
- **Admin reach.**
  - A super admin reaches everything.
  - An admin reaches only the workspaces they own.
  - A granted admin acts as a collaborator (`permissions.go:97-112`).
- **Who controls what a team connector would touch.**
  - `WorkspaceAdmin`: settings, environment and secrets, templates, budget, access (`internal/sshd/settings.go:22`, `environment.go:22`, `cost.go:19`, `workspace_access.go:95,160`).
  - Admin: GitHub connect (`sshd/github.go:21-23`).
  - Host only: Slack setup.
  - Any member: Linear.
  - Super admin: run limits, members, hosts, edge.
- **The Assistant reaches none of these.** It has no settings, access, role, integration or server method (`tools.go:44-113`).

---

# Design constraints and openings

Ranked, most load-bearing first.

1. **Use the grant as the autonomy dial.** *Reuse as-is, then release capabilities.*
   - The grant is already per member × workspace, versioned, with expiry, Pause, an admin ceiling and writer attribution (`delegate_grant.go:66-93`, `decide.go:205-305`).
   - All ten capability names exist (`delegate_grant.go:20-29`), but only `answer.questions` is released.
   - A "bring me everything ↔ carry it end to end" setting can be a named preset of capabilities.
   - Each release is a server change to `released` plus enforcement for that capability.
2. **The wake consumer is the missing engine.** *Server change.*
   - Missing: the batch → turn consumer, with an `Origin`.
   - Missing: the D10 counters.
   - Missing: a stored reason and evidence per decision.
   - Missing: Handled for you.
   - Without these, every level above "on request" is cosmetic.
3. **Attribution is the sharpest edge.**
   - `AnsweredBy` names the member for an Assistant answer, and an Assistant note reads as the member's own.
   - The only traces are `via=assistant` (audit, messages), `delegate_actions` and the free text in `AnsweredThrough`.
   - "Logged and visible" needs a typed actor on questions, notes, cards and audit: person, Assistant on card, Assistant under grant, or default.
   - CLO-177 adds answer kind, but no actor.
4. **Per-work autonomy has no key.**
   - Authority today is per member or per workspace.
   - A per-session or per-objective level needs new storage, and R3 objectives are the planned place.
   - It must never widen past the member's grant and the workspace ceiling.
5. **Integrations go through the tool socket, never the sandbox.** *Server change.*
   - Cards, rules, grants and audit all hang off method names in the Go maps `tiers`, `capabilities` and `RuleMethods`.
   - Expose integration tools as server methods whose summaries name the external target.
   - Never add a member-configured MCP server to the ACP session (`assistant.go:617`). The home sweep exists to stop persisted MCP tokens.
6. **Credentials: per member versus team.**
   - Copy the Linear pattern for personal sign-ins.
   - A team credential needs a new store. Workspace secrets leak to every session (`docs/security.md:34`), and Slack's are host-only.
   - Decide whether the Assistant acts as the member, as today without exception, or as the team.
   - `WorkspaceAdmin` fits who may add a team credential.
7. **Keep the Assistant narrower than its member.**
   - Keep the lease refusal, cards on others' sessions and the in-person refusals.
   - Put resume and pause on another member's session behind a card (`tools.go:80-81`).
   - After #2710 the Assistant cannot answer picture or versioned questions. Either extend version binding to it or accept the limit.
8. **Team awareness is a small read change.** Add owner, controller and launched-by to `runRow` and `get_session` (`read.go:169-182`). The wire already carries them (`wire.go:18-20, 62, 128-134`).
9. **Two vocabularies.**
   - Separate inbound "ChatGPT and Claude" from outbound integrations, now mixed under Connections (`registry.ts:31,54-56`).
   - Fix the stale consent copy (`authorize.go:643`).
10. **Tool budget.**
    - The inbound list has 16 bytes left, so any integration tool exposed to ChatGPT or Claude costs bytes elsewhere.
    - Measure the Assistant's list before adding tools.
11. **Egress asymmetry.**
    - The Assistant sandbox runs in bypass mode with unrestricted network, while sessions honour the workspace list.
    - Server-side integration calls avoid widening this.
    - Do not build on shell access from the Assistant container.
12. **Delegating to a session works now, as a fallback.**
    - Each action costs a sandbox.
    - The secret is exposed to the whole workspace.
    - Only the launch is carded, not the external write.
    - The result is a report, not a typed result.
