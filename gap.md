# Agent sign-in in the dashboard: gap analysis (read-only, 2026-12-03)

Repository: /workspace at d53ebc636. Every statement cites file:line. "Not verified" means read in code, not run.

## 1. Entry points

### 1a. Agents page — PARTIAL
- **Add login** exists for Claude Code only: `routes/agents/index.tsx:69` renders it in the row's `extra` slot when `agent.name === loginAgent && onAddLogin`; `onAddLogin` is set only when `logins.logins && caps.hasWS('terminal')` (`index.tsx:216`). `loginAgent = 'claude'` (`components/agents/agent-logins.tsx:28`). It shows even for a member with only the default login (test `agents.test.tsx:281`).
- The button is on the agent row, not beside each login. The login list (`LoginList`, `agent-logins.tsx:381-457`) appears only when there is more than one login or a switch is off (`index.tsx:125-129`).
- **"Sign in" where the agent has none**: the row button reads **Log in** when installed and not runnable, **Set up** when not installed (`components/agents/agent-list.tsx:68`). **Log in** opens `AgentSetup` (see item 4). It does not run a sign-in.
- Gotcha: a signed-out default login next to a working added login makes the row **Run**, not **Log in** (`agent-list.tsx:64-68`, `addedLoginFound`). The default login's sign-in is then reachable only through the overflow menu's **Set up again** (`agent-list.tsx:100`). That breaks the CLAUDE.md rule that common actions sit on the surface.
- An added login's signed-out state is not shown on its row. `protocol.AgentLogin` has no problem field (`internal/protocol/agent_logins.go:97-109`; web `lib/types.ts:450-466`). The server computes it (`addedLoginProblem`, `internal/scheduler/agent_logins_launch.go:186-202`) but only for launches. The row shows only the usage read's error text (`agent-logins.tsx:307,366`). Whether that read says "unauthenticated" for a signed-out added login: not verified.
- Files: `web/src/routes/agents/index.tsx`, `web/src/components/agents/agent-list.tsx`, `web/src/components/agents/agent-logins.tsx`, `internal/protocol/agent_logins.go`, `internal/sshd/agent_logins.go` (`agentLoginWire` :114-133), `web/src/lib/types.ts`.

### 1b. Launch dialog Login field — MISSING
- `LoginPicker` (`components/launch/login-picker.tsx:75-132`) offers **Automatic** and each login (:115-118). It has no "Add a login…" entry.
- The field renders only when `severalLogins || login` (`components/launch/launch-dialog.tsx:454-457`, `severalLogins` :153). A member with one login sees no Login field. The only exception is a note when that lone login has Automatic off (`launch-dialog.tsx:414-418`).
- Files: `login-picker.tsx`, `launch-dialog.tsx` (both touched by open PR #1190), plus whatever hosts the shared dialog.

### 1c. Signed-out surfaces — PARTIAL (a route button only, no in-place sign-in)
**Sign in on Agents** is always `navigate('agents')`. It lands on the Agents list with `screen = ''` and opens no sign-in. Where it appears:
- Shell banner: `components/shell/signed-out-alert.tsx:66`. Driven by `agent.login_problem`, which covers the default login only (:52).
- Launch dialog `SignedOutNote`: `components/launch/agent-picker.tsx:144-158`. `onSignIn = setUp`, which closes the dialog, then navigates (`launch-dialog.tsx:279-282`).
- Session failure: `routes/run/session-failure.tsx:203`. Beside it, `LoginActions` (:137-159) opens a session terminal and can type the agent's method command.
- Settings → Usage: `routes/settings/usage.tsx:133`.
- An added login's launch refusal (`scheduler: login is signed out: login <name> ...`) appears only as raw text in **Launch failed** (`launch-dialog.tsx:487-497`), with no button.

What the docs tell a person to type:
- **Default login**: "The account's owner signs in again on the **Agents** page (**Log in**) or with `cloudfield agent login <name>`" (`docs/harnesses.md:274`). The server's text is "dashboard Agents page, or cloudfield agent login <agent>" (`internal/scheduler/agent_login.go:157-162`).
- **Added login**: remove, then add again. There is no in-place re-sign-in. Sources: `docs/harnesses.md:372-373`, `readdSteps` at `internal/scheduler/agent_login.go:418-421`, the reason text at :396-399, and "A login is signed in once, when it is added".

What remove plus re-add loses:
- A new id, and "the place and switches a new login gets" (`docs/agents.md:474-475`). New-login placement is at `scheduler/agent_logins.go:482-502`. Shares go on unless the login is billed per use (:468). Run-out records are forgotten (test `sshd/agent_logins_test.go:607`).
- **Remove is refused while anything may still mount the login**: a session that has not ended, a closed session's kept container (30 days by default), a move, or a queued subsession (`docs/agents.md:485-497`; `sshd/agent_logins.go:209-240`, `LoginInUse` at `scheduler/agent_logins_launch.go:560`). Sessions running on the login therefore block the remove.
- A re-add of the same account while the old login exists is refused: "this sign-in is the account and organisation your login %q is signed in to" (`scheduler/agent_logins.go:432-460`). So "remove then add" is not just a UI shortcut. Remove must succeed first.

Files: `signed-out-alert.tsx`, `agent-picker.tsx`, `launch-dialog.tsx`, `session-failure.tsx`, `routes/settings/usage.tsx`, `routes/agents/index.tsx` (screen deep link).

## 2. The flow as one dialog

Mounting today: not a dialog. `screen === '@login'` swaps the whole page body for `<AddLogin>` (`routes/agents/index.tsx:36-38,149-152,186-187`). The header button becomes **All agents** (:180-182). `AddLogin` returns a `<form>`, a callout `<section>`, or a `<div>` (`components/agents/add-login.tsx:106-237`). `agent-logins.tsx` only provides `RemoveLogin` as an `AlertDialog` (:174-236).

### 2a. Name step — PARTIAL
- Client side: submit is disabled only while the name is blank (`add-login.tsx:233`). The name is trimmed (:182). The hint says "Lowercase letters, digits and `-`, up to 32 characters" (:212). It omits "starts with a letter or digit", the refusal of `default` and `lgn-`, and uniqueness.
- The CLI does no client-side check: `addLogin` sends the name straight to the server (`cmd/aether/agent_logins.go:31-36`).
- The server checks `domain.ValidateLoginName` (`internal/domain/login.go:72-91`) in `sshd/agent_logins.go:143` and again in `scheduler/agent_logins.go:96`. Uniqueness is checked at `scheduler/agent_logins.go:103-107`. The docs rule is at `docs/agents.md:401-403`.

### 2b. Terminal — EXISTS (Claude/Codex-tuned)
- `SignInTerminal` (`components/assistant/sign-in.tsx:38-276`) uses `connectAttach` on `client.agentLoginSocket(id)`, which is `/ws/terminal?agent_login=<id>` (`lib/api.ts:1257-1258`).
  - `reattaches` turns a drop into "Reconnecting to the sign-in…" (:140-148, :241).
  - An exit closes the socket so nothing restarts (:156-159).
  - Ctrl-C sent before the attach is accepted is held until the attach (:72-74, :118-122, :246-254).
- Regexes in `web/src/lib/sign-in-prompt.ts`:
  - `escapes` (:5) strips OSC, CSI and two-byte escapes. It depends on no words.
  - OSC 8 link targets `\x1b]8;...;(https://...)` (:35). These depend on the CLI emitting hyperlinks, not on words.
  - Plain URLs `https://\S+(?=\s)` (:36). These depend on whitespace after the URL, not on words.
  - Code: `/one-time code[^\n]*\n\s*(\S+)\s/` (:39). **This depends on Codex's words "one-time code"** and the code sitting on the next line. If those words change, the code chip disappears. The URL button still works.
  - `add-login.tsx:17` `runningSignIn` depends on the server's English refusal `the sign-in of login "x" (lgn-…) is still running` (`scheduler/agent_logins.go:117`). This is the only way the page rediscovers a running sign-in.
  - `agent-logins.tsx:169` parses the server's remove refusal.
  - `signed-out-alert.tsx:12` mirrors `acp_turn.go` prefixes, and `:48` matches `Authentication required`.
- **Open link**: `<a target=_blank rel=noopener noreferrer>` "Open {Claude|Codex} sign-in" (`sign-in.tsx:219`). It is shown only when the URL is linked or matches one printed live (:179). The terminal's own links pass through `onLink` with the same allow-list (:90-94); refused ones are listed (:261-265). Otherwise xterm-host calls `window.open` (`components/xterm-host.tsx:538-539`).
- **Allow-list** `vendorURL`: https only, hosts claude.com, claude.ai and anthropic.com for claude, openai.com and chatgpt.com for codex (`sign-in-prompt.ts:16-23`). Every other agent gets no button.
- **Paste field**: shown for `agent.name === 'claude'` only (`sign-in.tsx:226-234`). It sends the code and then `\r` as two frames (:182-191). It says "Code sent"; the terminal shows whether it worked (:235).
- Unit test: `web/src/lib/sign-in-prompt.test.ts`.

### 2c. Result step — EXISTS
- The `Callout` shows kind · email · organisation plus a per-use badge (`add-login.tsx:115-125`; `kindWords` with plan at `agent-logins.tsx:69-74`).
- It shows the order position (:126-131) and the two live switches (`AddedSwitches`, :35-67).
- A refusal shows the server text with **Start again** (:134-137).
- The result is fetched by `useLoginSignInWait`, which repeats `agent.login.result` on unanswered errors (`store/login-sign-in.ts:36-66`).

### Leave, reload and cancel
- **Leave or close**: the sign-in keeps running. The Agents row shows "Sign-in for <name> is still running" with **Return to the sign-in** (`index.tsx:220-225`). A server reattach is a no-op start when the PTY session is active (`scheduler/agent_logins.go:160-162`). This matches CLI `--attach` (`cmd/aether/agent_login.go:30,83-84`; `agent_logins.go:47-54`).
- **Reload**: `useLoginSignIn` is a plain zustand store in memory, with no persist (`store/login-sign-in.ts:14`). After a reload the page learns of the running sign-in only when **Start sign-in** is refused and the text matches the regex (`add-login.tsx:193-199`; the docs say the same at `add-login.tsx:27-29`).
- **No server method lists a running sign-in.** The methods are list, add, result, rename, remove, order, automatic and share (`protocol/agent_logins.go:8-26`; `sshd/agent_logins.go:21-29`). Running sign-ins live in `s.loginSignIns` in memory and are lost on a server restart (`docs/agents.md:432-434`).
- **Cancel** sends `\x03` and then closes the panel (`sign-in.tsx:246-254`, `onCancel = onClose`).
  - Server, before the terminal ever opens: the reservation ends after 10 minutes, and nothing was written yet (`scheduler/agent_logins.go:124-132`). The directory is made only in `startSignInContainer` (:212).
  - After it opens: the command exits, which fires the `endingAttachment` end, then `finishLoginSignIn` (:176, :317-329). `cleanUpSignIn` then removes the container by creation key, releases the terminal-user reservation, and removes the PTY transcript (:290-313). `settleLoginSignIn` finds no kind and fails with "ended before Claude Code saved a login" (:419-421). `endLoginSignIn` removes the volume and the login directory because `created` is set (:344-351), and keeps the result for 10 minutes (:375-381).
  - If the container cannot be removed, the directory and transcript stay until the next start's reconcile (:302-307).
  - A 15-minute timer removes the container regardless (:187-191).
  - Whether `claude auth login` exits on Ctrl-C (SIGINT through the PTY): **not verified**.

Files for 2: `add-login.tsx`, `sign-in.tsx`, `sign-in-prompt.ts`, `store/login-sign-in.ts`, `routes/agents/index.tsx`, `components/ui/dialog`; the server only if adding a running-sign-in read (2, 6).

## 3. Reach across shells and gateways
- `/ws/terminal` is served by `webgate` (`internal/webgate/gateway.go:110`). `handleTerminal` reads `agent_login` and checks it against `^[a-z0-9-]{1,32}$` (`webgate/terminal.go:13,31-35`), then passes `TerminalRequest.AgentLogin` (:47-55).
- The gateway is used by both the server-hosted dashboard (`internal/servergw/backend.go:42-48`, which passes the request through) and `cloudfield gui` (`internal/localgw/backend.go:678-690`, which uses an SSH `TerminalStream`).
- `/api/v1/{method}` has **no method allow-list** (`webgate/api.go:50-53`).
- `localgw` marks `agent.login.add/rename/remove/order/automatic/share` as not replayed (`localgw/backend.go:498-503`). It bounds `agent.login.result` at 10 + 5 + 15 minutes plus `callTimeout` (:288-289). servergw's bound for that call: not checked.
- **Edge**: the relay splices client SSH without decrypting it (`internal/edge/relay/relay.go:1-5`). Its HTTP forwarding is for MCP connector paths only (`relay/http.go:119-123`). There is no terminal or path allow-list there, so a gateway over the edge reaches the same `serveTerminal`.
- **Desktop**: `setWindowOpenHandler` and `will-navigate` send http(s) to `shell.openExternal` (`desktop/main.js:521-543`).
- **Android**:
  - Edge mode: `onCreateWindow` hands off to a popup WebView, then `openExternally` (`android/app/src/main/kotlin/io/aether/android/MainActivity.kt:669-678,705-721,934-936`).
  - Tailscale mode: `target=_blank` arrives at `shouldOverrideUrlLoading`, then `navigationFor` returns EXTERNAL for http, https, mailto and tel (`MainActivity.kt:456-474`; `Navigation.kt:20,41-46`).
- **Phone width**: the terminal box is `h-[min(32rem,70dvh)] min-h-64` (`sign-in.tsx:270`). No phone-specific layout exists for `AddLogin`.
- **e2e**: no spec covers Add login or `agent_login`. A grep of `web/e2e` for "Add login|agent_login|Start sign-in|Return to the sign-in" found none. The closest is `assistant-sign-in.spec.ts`, which fakes `/ws/terminal?assistant_login=claude` with `page.routeWebSocket` (:1-40) and runs on the `chromium` project (Desktop Chrome, `playwright.config.ts:51-64`). `agent-signed-out.spec.ts` uses 1440×900 dark (:33) and covers only the default-login banner. Unit coverage is `routes/agents/agents.test.tsx:252-480` and `components/agents/agent-logins.test.tsx`.

## 4. First sign-in of the default login — PARTIAL (instructions plus a terminal, nothing typed)
- **Log in** opens `AgentSetup` (`routes/agents/index.tsx:194`; also onboarding `routes/onboarding/agent-step.tsx:62`). It shows "Log in once by running `<command>` in your environment terminal" (`components/agents/agent-setup.tsx:176-180`), a **Copy login command** button (:181-191), and the environment `TerminalDock openOnMount` (:193). It does not type the command.
- `TerminalDock` can type a line (`initialLine`, `routes/environment/terminal-dock.tsx:69,278-280`), and GitHub connect uses that (`routes/onboarding/github-connect.tsx:187`). AgentSetup does not.
- The dashboard's commands come from its own table (`components/agents/agent-copy.ts:10-30`), not from the server:
  - claude is `claude`, then `/login`; the server uses `claude auth login`.
  - **cursor is missing**, so no command line and no copy button.
  - The server's `LoginCommand` per agent (`internal/harness/harness.go`):

    | Agent | Command | Line |
    | --- | --- | --- |
    | claude | `claude auth login` | :508 |
    | codex | `codex login --device-auth` (DeviceLogin) | :540-541 |
    | pi | `pi` | :567 |
    | omp | `omp` | :602 |
    | opencode | `opencode auth login` | :640 |
    | copilot | `copilot login --device-code` | :678 |
    | gemini | `NO_BROWSER=true gemini` | :704 |
    | cursor | `NO_OPEN_BROWSER=1 agent login` | :726 |
    | antigravity | `agy` | :747 |

  - `agent.list` already sends `login_command` and `login_kind` (`protocol/wire.go:1203-1207`; `sshd/agent.go:214-220`). The web `AgentInfo` type does not read them.
- **The CLI's `cloudfield agent login <agent>`** (`cmd/aether/agent_login.go:26-97`):
  - On a TTY, `typeInTerminal` opens the member's environment terminal and types `LoginCommand + "\n"` (`cmd/aether/agent.go:418-445`). The request is `TerminalRequest{Cols,Rows}`, so the tab defaults to `main` (`sshd/terminal.go:200-203`).
  - Without a TTY and with a device agent, `deviceLogin` opens a new tab `login-<agent>-xxxxxx`, types `cmd; echo <mark> $?; exit`, and checks `login_found` and `login_problem` afterwards (`agent_login.go:117-172,176-194`).
  - It uses the same SSH terminal subsystem as the dashboard's environment terminal (`/ws/terminal?tab=`, `lib/api.ts:1253-1254`). There is no dedicated server method for a default-login sign-in.
- **Differences** between the dashboard and the CLI:
  - The dashboard types nothing.
  - The dashboard's commands differ (claude) or are missing (cursor).
  - The dashboard has no exit and `login_problem` check; there is a manual **Check** button (`agent-setup.tsx:204-226`).
  - The dashboard has no URL or code helper. `SignInTerminal` is not used there, and its allow-list knows only claude and codex.
- Files: `agent-setup.tsx`, `agent-copy.ts`, `lib/types.ts`, `terminal-dock.tsx` or `SignInTerminal`, and `sign-in-prompt.ts` hosts for other vendors.

## 5. In person only
- **Connector** — refused, no specific test.
  - `connectorMethodScopes` (`internal/sshd/connector_scope.go:39`) lists no `agent.login.*`. `connectorScopeRefusal` refuses every unlisted method to a connector (:111-123).
  - Connectors call through `ConnectorLocal` (`sshd/local.go:46-53`), which is RPC only, so there is no terminal path.
  - The tests are generic: `TestConnectorScopesGateEachMethod` (`connector_scope_test.go:49+`) and `TestOpsMethodsFitTheirConnectorScope`. **No test names `agent.login.*`.**
- **Session's own tools** — refused, no specific test.
  - The coordination socket dispatches a closed set: coord.*, run.report, memory, development and child methods. Everything else is "method not found" (`internal/coord/socket.go:584-593`).
  - `coord/socket_test.go:111-126` asserts this for `run.kill` and `linear.*` only. **No `agent.login.*` assertion.** `dev.terminal.*` runs inside the session's own container (`coord/socket.go:614+`).
- **Assistant** — no server-side gate.
  - `AssistantLocal` (`sshd/local.go:33-38`) passes `fromAssistant` but has no method allow-list. Reach is limited by the assistant's tool set (`internal/assistant/tools/tools.go`, `act.go`), which calls no `agent.login.*` or terminal stream.
  - No test asserts this.
  - A ready gate exists: `memberOnly(ctx, what)` (`sshd/assistant.go:246-251`) refuses both the assistant and any connector. `hostChange` (`sshd/hosts.go:140`) shows the same `fromAssistant` pattern.
- **Sign-in terminal admission**: `checkMember`, then `mayLaunch` (collaborator or above), then `StartLoginSignIn` (`sshd/terminal.go:219-241`; `sshd/agent_logins.go:417-428`). `agent.login.add` checks the same (`sshd/agent_logins.go:135-158`).
- **Recording**:
  - The sign-in runs on a ptyhost session `login-signin:<member>:<id>`, so its *output* goes to `<data>/transcripts/login-signin-<member>-<id>.cast` like any key (`ptyhost/key.go:31-34`; `ptyhost/ptyhost.go:361,889-892`). It is removed at cleanup (`scheduler/agent_logins.go:308-311`) and kept if container removal fails (:302-307).
  - Input is not recorded as events. Whether `claude auth login` echoes a pasted code: not verified.
  - The default-login sign-in in the environment terminal stays in that tab's transcript, which is not removed.
  - No event-store entry was found.
- **Audit**: `auditedMethods` (`sshd/audit.go:48-71`) has no `agent.login.*`. A dashboard or CLI write that is not listed is skipped (:135-146). **No audit entry for add, remove or rename.** A grep for audit or events in `scheduler/agent_logins.go` and `sshd/agent_logins.go` found none.
- **Secret-leak test**: none found asserting that a pasted code or token stays out of logs, errors or state. The scheduler sign-in tests (`scheduler/agent_logins_test.go:132-697`) do not cover it. `assistant_signin_test.go:225-248` checks transcript removal for the assistant's sign-in only.

## 6. Server work
- **Add**: no new mechanism needed. Reuse `BeginLoginSignIn` and `StartLoginSignIn` (`scheduler/agent_logins.go:92-194`) through `agent.login.add` plus `/ws/terminal?agent_login=`.
- **Re-sign-in of an added login in place**: missing. Today the only path is remove plus add: a new id and default place and switches, refused while sessions hold the login, and refused as a duplicate if the old one still exists. It would need a sign-in that targets an existing login id and replaces its files on success.
- **Default login**: no dedicated server path, and none is needed to match the CLI. The CLI types `LoginCommand` into the environment terminal. The dashboard could do the same, or add a contained sign-in.
- **Running sign-in after reload**: missing (no list or get method).
- **Audit entry**: missing (`auditedMethods`).
- **Added-login signed-out state in `agent.login.list`**: missing (`agentLoginWire`).

## A. Open PRs touching these files (gh, 2026-12-03)

| PR | Status | Overlapping files |
| --- | --- | --- |
| #1190 | draft | `web/src/components/launch/launch-dialog.tsx`, `docs/dashboard-frontend.md` |
| #1262 | draft | `docs/dashboard-frontend.md`, `internal/localgw/backend.go`, `internal/sshd/connector_scope.go`, `web/src/lib/api.ts`, `web/src/lib/types.ts` |
| #1240 | draft | `internal/sshd/connector_scope.go` (+ test) |
| #1575 | draft | `internal/webgate/api.go`, `gateway.go` |
| #1535 | draft | `desktop/main.js`, `docs/dashboard-frontend.md`, `docs/harnesses.md` |
| #1539 | draft | `web/src/lib/api.ts`, `web/src/lib/types.ts`, `docs/dashboard-frontend.md` |
| #1569 | draft | none of these |
| #1214 | — | `internal/localgw/backend.go` |
| #1304 | — | `docs/dashboard-frontend.md` |

No open PR touches `terminal-pane.tsx`, `xterm-host.tsx`, `add-login.tsx`, `sign-in.tsx`, `login-picker.tsx`, `agent-setup.tsx`, `signed-out-alert.tsx`, `session-failure.tsx`, `sshd/terminal.go` or `webgate/terminal.go`. I found no open "dashboard bug batch" PR on terminal sizing. Raw output: /tmp/login-work/prs.txt.

## B. verify-cloudfield
- Layout: `.agents/skills/verify-cloudfield/` contains `SKILL.md` (226 lines), `cfv.ts`, `control-cloudfield`, `drives/{launch-session,message-permission}.ts`, and `features/{README,environment,launch-session,memory,message-and-permission,review-and-close}.md`.
- Feature file contract (`features/README.md`, "Feature entry contract"): an H1, one paragraph, then the H2s Sub-features, How to get to it (user POV), Driving it with control-cloudfield (starting `Preconditions:`), and Gotchas.
- Mock agent:
  - `acpmock` is built with `go build -o <run>/bin/acp-mock ./internal/acphost/acpmock/agent` (SKILL.md:82). `cfv.ts:597-603` copies it into `<memberHome>/.local/bin/acp-mock` and registers agent `mock` through `agent.register` with only `executable`, `tui_args`, `headless_args` and `acp_args`.
  - SKILL.md:203: "No agent login ... is exercised."
  - **It cannot stand in for a sign-in.** Added logins require agent `claude` and a profile with `LoginCommand` and `AccountConfig` (`scheduler/agent_logins.go:68-87`), and a member definition with `executable` is refused (:84).
  - A stand-in would need a fake `claude` in the member's `~/.local/bin`, since the sign-in runs that file (`docs/agents.md:372-377`). It would print a URL, accept a code and write `~/.claude/.credentials.json`, and would have to run in the `busybox:1.36` image. Not found and not tried.
  - Alternatively, fake the socket in Playwright as `assistant-sign-in.spec.ts` does.
