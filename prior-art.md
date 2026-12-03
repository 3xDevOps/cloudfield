# Prior art: signing in a coding-agent account from inside the app

Method: shallow clones under /tmp/login-work/src/ (HEAD as of 2026-12-03), read only, nothing run. Paths below are relative to each clone. "Not found" means I looked and did not find it; it does not mean it does not exist.

Sources read: T3 Code (pingdotgg/t3code), Orca (stablyai/orca), opencode (sst/opencode, web app), Zed (zed-industries/zed), Vibe Kanban (BloopAI/vibe-kanban). Conductor: not read (no public source checked).

Orca is confirmed as the coding-agent app: README.md says "Bots inside your agent IDE ... your Claude Code or Codex, your local or remote machines".

---

## 1. T3 Code (pingdotgg/t3code)

Two different stories: Codex and ACP-registry agents get an in-app sign-in; Claude Code does not.

### (a) Entry points
- Settings > provider card: `apps/web/src/components/settings/ProviderAuthenticationSection.tsx`, one "Account" row with a single button ("Sign in" / "Change account" / "Retry sign-in" / "Connect"; label chosen from `signedIn`, `auth?.phase`).
- Add-provider wizard final step: `ProviderWizardAuthenticationStep.tsx` with a "Skip for now" / "Done" footer button.
- Second Codex account: `AddCodexAccountDialog.tsx`, description string: "Each account has its own Codex instance and sign-in. Choose the other account on the sign-in page."
- Mobile: `apps/mobile/src/features/settings/SettingsProviderAccountsRouteScreen.tsx`, `ClaudeAccounts.tsx`.

### (b) Flow steps
- Server state machine in `packages/contracts/src/providerSetup.ts`: `phase` is one of `idle | starting | waiting | verifying | succeeded | failed | cancelled`; the state carries `authorizationUrl`, `expiresAt`, `message`, `methods[]`, `interaction`.
- `interaction` is a union: `browser` (url, `requiresConsent`, `acceptsCallback`), `deviceCode` (url, `userCode`), `terminal` (output, `outputOffset`), `credentials` (fields).
- Service API in `apps/server/src/provider/ProviderAuthService.ts`: `start`, `complete`, `respond`, `cancel`, `logout`, `removeMethod`, `subscribe`. The client subscribes to state; it does not poll.
- Codex: T3 runs its own ChatGPT OAuth client (`apps/server/src/provider/CodexChatGptAuth.ts`: discovery `https://auth.openai.com/.well-known/openid-configuration`, loopback listener, token store). It does not shell out to `codex login`.
- Claude: no `auth` controller flow found for it. `ClaudeProvider.ts` ~L835-857 only reports `auth: { status: "unauthenticated" }` with the message "Claude Code is not authenticated. Run `claude auth login` and try again." The longer variant in `Drivers/ClaudeHome.ts` L177-186: "Claude could not authenticate. For subscription login, run `claude auth login` on this environment's machine from <cwd>, with CLAUDE_CONFIG_DIR set to <dir>, then start a new thread."
- Detection for Claude is from the SDK init `account` object (email, subscriptionType, tokenSource, apiKeySource): `claudeAuthStatus()` in `ClaudeProvider.ts` L208-224, with the comment "Probe completion only proves Claude started. Only tokenSource: "none" disproves auth." Codex uses JSON-RPC `account/read` with `requiresOpenaiAuth` (`CodexProvider.ts` L763, L1150-1156: "Codex CLI is not authenticated. Run `codex login` ... and try again.").
- ACP-registry agents with a `terminal` auth method: T3 spawns the agent's login in a server-side PTY and streams it into an embedded terminal (`packages/provider-acp-registry/src/server/auth.ts` `runTerminal`, ~L204-290: `pty.spawn`, 80x24, transcript kept to the last 16,384 chars, input forwarded with `process.write`). Client terminal is Ghostty (`ProviderAuthTerminal.tsx`), `onLinkActivate` opens only `^https?://` links via `shell.openExternal`.

### (c) Link and code handling
- Browser interaction: "Open browser" button plus an icon-only "Copy sign-in link" button (`ProviderAuthenticationSection.tsx` `openBrowser`). If `requiresConsent`, it records consent (`respond {type:"browser", action:"accept"}`) before opening or copying. It reserves a tab with `window.open("", "_blank")` before awaiting consent because "browsers block later opens", and sets `opener = null`.
- URLs are checked: `SignInUrl` schema `isPattern(/^https?:\/\//i)` with the comment "a `javascript:` URL would run as the client".
- Paste field: a form "If the final localhost page does not load, paste its full URL here." posts `complete({flowId, callbackUrl})`. This is the loopback-redirect fallback, not a typed code.
- Device code is shown with `interaction.userCode` (ProviderAuthenticationSection ~L360). Terminal methods show the embedded terminal, so a pasted code is typed into the real prompt.

### (d) Success, failure, identity
- Row text becomes "Signed in as <email>" with the email redacted by default; click to reveal (`RedactedSensitiveText`, tooltips "Click to reveal email"). Plan is shown for Codex as e.g. "ChatGPT Plus Subscription" (`CodexProvider.ts` ~L209-245) and for Claude via `claudeSubscriptionLabel`.
- While active the row says "Starting sign-in…", "Checking your account…", "Complete sign-in in the terminal below.", "Finish signing in in your browser."
- A failed flow shows `auth.message` in a `role="status"` paragraph, then the button reads "Retry sign-in". Errors from the server surface through `thrownErrorMessage`, falling back to "Provider sign-in failed. Try again."

### (e) Several accounts
- One provider instance per account. Codex: "Add ChatGPT account" dialog with an "Account name" field, placeholder "e.g. Personal or Work", description "Shown in the provider list and model picker." Claude: instance with its own `homePath` = CLAUDE_CONFIG_DIR (`apps/mobile/src/features/settings/claude-accounts.ts`: name and configDir both required, "Enter a name for this account.").
- Conflict guard: `checkSharedBinding` in `ProviderAuthService.ts`: "Another provider instance is changing this shared sign-in. Finish or cancel it first." Changing credentials stops that provider's running sessions (`stopSessions`, detail "Provider sign-in changed.").
- Identity drift check: `Drivers/ClaudeDriver.ts` ~L358-375 compares the new email and organization id with the previous ones.

### (f) Cancel and resume
- "Cancel" ghost button replaces the sign-in button while `active`. Closing a wizard step is blocked while active (`disabled={active}` on the footer button).
- Resume is partial: `providerAuthFlow.ts` `requireFlow` rejects a response from any other owner with "This sign-in is no longer active in this client." (checks `active.owner !== owner` and `expiresAt`). So a second device can see state via `subscribe` but cannot answer the flow. Also "Finish or cancel the existing sign-in first." for a second start.

### (g) Weak or wrong
- Claude Code, the most common agent, has no in-app sign-in; the person gets a message telling them to run `claude auth login` on "this environment's machine", with no copy button for the command in the files I read.
- Claude "is it signed in" is inferred from an SDK probe, with a comment admitting the probe only proves the process started.
- Owner-bound flows: no hand-over from desktop to phone.
- The sign-in UI is a single settings row; the terminal appears inline below it, not in a dialog, so long output and a small phone screen compete for space (inference from layout code, not tested).

---

## 2. Orca (stablyai/orca)

The closest match to the Cloudfield case: it runs the agent's own login on a host and relays the link and the pasted code to a client on another device.

### (a) Entry points
- Settings > Accounts pane: `src/renderer/src/components/settings/accounts/claude/accounts-pane-claude-section.tsx` and `codex/accounts-pane-codex-section.tsx`, each with an "Add account" button (L160 / L192).
- Copy about the default: "Optional. Orca can use your normal Claude login; add accounts only if you want quick switching without moving chat sessions." (Codex: "...quick switching in Orca.")
- A chevron "More sign-in options" menu next to the button holds "Copy sign-in link instead" (`claude-sign-in-link-menu.tsx`). This is an overflow for a rarely used variant, which is fine there.
- Per row: "Sign in again" (`accounts-pane-claude-account-row.tsx` L86, L138, L156).
- For a server: "No managed Claude accounts on {{host}}. It uses its system default Claude login; add accounts on that server." (section L279).

### (b) Flow steps (Claude, local)
- Main process runs `claude auth login --claudeai` with stdin kept open (`src/main/claude-accounts/sign-in/claude-login-session.ts`, `claude-command-process.ts`). Piped stdio, not a PTY (`stdio: [... 'pipe','pipe','pipe']`).
- Orca writes a throwaway `BROWSER` helper script (`.orca-sign-in-browser`, `claude-sign-in-browser.ts`: `printf '%s' "$1" > "$0.tmp" && mv ...`) so that the CLI hands the link to Orca instead of opening a browser. Comment: "Claude discards BROWSER stdout; its printed link uses a different pasted-code flow."
- After success Orca reads the login (email, organization uuid/name), rejects duplicates (`claude-duplicate-account.ts`: "Organizations and runtime scopes have separate accounts even when emails match"; message "This Claude account is already added."), and registers the account with `authMethod: 'subscription-oauth'`. Failure "Claude login completed, but Orca could not resolve the account email."
- Codex: `codex login --device-auth` (`src/main/codex-accounts/login/codex-login-session.ts` L64 comment: "Runs `codex login --device-auth` on a Linux/macOS host for a person on another device").

### (c) Link and code handling (remote host case)
- Status type `HostAccountSignInStatus` in `src/shared/agent-accounts/host-account-sign-in-types.ts`: `phase` = `starting | waiting | verifying | signedIn | failed | cancelled`, `revision`, `prompt {url, userCode, needsCode}`, `error`, `errorCode`.
- UI `sign-in/HostAccountSignInPrompt.tsx`: status line "Open this page on this device and sign in. The account is saved on {{host}}." then the URL in a monospace truncated box with "Copy link" and "Open" buttons. For Codex: "Enter this code on that page:" with the code and "Copy code". For Claude (`needsCode`): a `PastedCodeForm` with help "After you sign in, the page shows a code. Paste it here." and a "Continue" button; refusal is shown inline under the field as `role="alert"`.
- Server side Claude (`claude-pasted-code-login.ts`): scans stdout with `/(https:\/\/\S+)\s/g`, accepts only hosts `claude.com`/`claude.ai` and paths `/cai/oauth/authorize` or `/oauth/authorize`, then waits for the pasted code and writes `${code}\n` to the CLI's stdin. Comment: "Claude 2.1.330+ shortens the full /cai/ link to /oauth/authorize without code or redirect_uri."
- Codex parse (`codex-device-auth-prompt.ts`): looks for the marker "one-time code", the first https link before it, and code regex `^\s*([A-Z0-9]{4,}(?:-[A-Z0-9]{4,})+)\s`; requires trailing whitespace "to prove the streamed code is complete".
- The client re-checks the link before opening it: `isHostAccountSignInPage` allows only `https` + hosts `claude.com`, `claude.ai` (Claude) and `auth.openai.com` (Codex). Comment: "the host publishes this page and the client opens it, so neither trusts the other."

### (d) Success, failure, identity
- Row subtitle is built from organization, plan, and email: `joinAccountDetails([organization, plan, namedEmail])`; when `needsSignIn`: `[email, organization, "Sign in again to use this account"]`. Tooltip: "Last signed in: <timestamp>". Organization is named because "Same-email rows differ only by organization".
- Rejected code message: "Claude did not accept that code. Start the sign-in again." (`CLAUDE_PASTED_CODE_REJECTED_MESSAGE`, only when the CLI exits after a code was sent). Denial/timeouts keep the CLI's own error (`CLAUDE_AUTH_DENIED_PATTERN` regex in `claude-command-process.ts`).
- Fixed failure texts in `HOST_ACCOUNT_SIGN_IN_FAILURE_COPY`: "The device that started this sign-in stopped answering.", "An account change on this host stopped the sign-in. Start it again.", "The server's login command didn't show a sign-in link within a minute. Update Orca on the server, then try again."

### (e) Several accounts
- First-class: managed accounts per provider, each with its own config dir (`CLAUDE_CONFIG_DIR` in `claude-profile-provisioning.ts` L209), plus a "System default" row. Identity key = email + organization + runtime scope (host/WSL distro). Rename dialog (`account-rename-dialog.tsx`). Selection applies to new launches; a setting controls switching of running sessions (`running-session-switch-setting.tsx`).

### (f) Cancel and resume
- "Cancel" ghost button with an X at the top right of the prompt; failure to cancel on the host is shown (`showHostCancelFailure`).
- Closing Settings does not lose the flow: the prompt reads from a store with `useSyncExternalStore`; comment "Keep the prompt bound to its server across Settings reopenings."
- Timeouts: 600,000 ms for Claude login ("allow time to sign in on another device"), 900,000 ms for Codex device auth (matches the code's validity). Host keeps an unattended sign-in `HOST_ACCOUNT_SIGN_IN_OWNER_SILENCE_MS = 10 * 60_000`, with the note that "a phone on the sign-in page is suspended and can't ask" (older hosts ended it after 90 s). So a phone as the signing-in device is a design case.
- The code field is remounted per flow id ("Remount by flow/owner so typed codes cannot cross server sign-ins").

### (g) Weak or wrong
- Heavy output parsing: regexes over stdout for the Claude link and the Codex code, pinned to CLI version behavior (the 2.1.330 comment). When no link matches, the only evidence is a `console.warn` with the last 600 chars (with query strings masked); the person sees the generic "didn't show a sign-in link within a minute. Update Orca on the server".
- Pasted code has no format check beyond non-empty and 4,096 max; a wrong code only fails after the CLI exits.
- "Copy sign-in link" for Claude is unsupported on Windows hosts (`claude-sign-in-link.ts`: "Claude spawns BROWSER without a shell, and Windows has no sh script to point it at").
- No raw terminal view: the person never sees what the CLI printed, so any new CLI prompt (trust folder, theme, etc.) is a dead end (inference: only `url`/`userCode`/`needsCode` are relayed).
- The copy-link variant is hidden in a chevron menu.

---

## 3. opencode (sst/opencode, packages/app web/desktop app)

### (a) Entry points
- Provider dialog `packages/app/src/providers/connect/dialog.tsx`: searchable list with groups "Connected", "Popular", "Services"; each row can show "Needs sign-in" (en.ts `dialog.provider.needsSignIn`). Connected providers have "Add account", "Remove {{account}}?" and "{{account}} options" (`dialog.provider.accounts.*`).
- Also in settings (`settings/providers/providers.tsx`) and from usage-limit panels (`session/composer/free-limit-panel.tsx`).

### (b) Flow steps
- A pure state machine (`machine.ts`, `dialog-machine.ts`, tested in `*.test.ts`) with sign-in kinds `key | browser | code | command | external`, events like `oauth.started`, `polled`, `paste.submitted`, `retry`, `back`. Attempts are numbered and stale events dropped.
- A provider may list several methods (e.g. "Connect" method list with `provider.connect.methods.description`); the person picks one.
- Claude Code as an agent provider (`ClaudeAgentSetup` in dialog.tsx ~L1337-1380): it does not sign in for you. It shows "Use your Claude plan or another Claude Code login. Install Claude Code and sign in first.", a read-only monospace field "Sign-in command" holding `claude auth login` with a copy button, an "Install Claude Code" button linking https://code.claude.com/docs/en/setup, and a "Connect" / "Check again" button ("Checking Claude Code" while busy). Timeout text: "Couldn't confirm that Claude Code is ready. Make sure it's installed and signed in, then check again."
- Command-type methods run a server command and show its output in a `<pre>` (`CommandView`, max-h-60) with a disabled "Waiting for command to finish" button.

### (c) Link and code handling
- Browser OAuth: "Open browser" button, copyable link (TextInput `showCopyButton`), "We couldn't open your browser. Select Open browser to try again.", polling for completion. Device code is taken from the URL `user_code` query param or from instructions after a colon ("Enter code: ABCD-1234"), see `code` memo ~L516-527 (parsing, with a comment noting other instructions are not a code).
- Remote case is a disclosure: toggle "Signing in from another device?" reveals "If your browser can't reach the machine running OpenCode, paste the URL it was redirected to." with a `RedirectPasteForm`; comment in machine.ts: "The browser's own callback still completes the sign-in meanwhile."
- Authorization expiry text: "Authorization expired".

### (d) Success, failure, identity
- Toast `provider.connect.toast.connected.title`: "{{provider}} connected". Errors: `ErrorLine` with `role="alert"` and "Retry" button. Identity shown in a "Connected accounts" list (label only; I did not trace email/plan fields).

### (e) Several accounts
- "Add account", "Connected accounts", remove with confirmation; `accounts.synced` events keep the dialog in step with the server.

### (f) Cancel and resume
- A "cancel" effect exists per attempt (`machine.ts` effects `cancel` with `target: "oauth" | "command"`), "back" returns to the method list, breadcrumb in the header. Disposing the dialog cancels the attempt (`disposed` event). No resume after closing found.

### (g) Weak or wrong
- For Claude, the person must leave the app, run the command in their own terminal, and come back to press "Check again". Fine locally, a dead end for a server container unless they have a shell there.
- Command methods show output only as text in a `<pre>`; no input. A prompt waiting for input could not be answered from that view (inference from `CommandView`, which has no input).

---

## 4. Zed (zed-industries/zed, crates/agent_ui)

### (a) Entry points
- When an external agent (e.g. Claude Code, Gemini) needs auth, the thread view shows an "Authenticate to {agent}" state with one button per advertised auth method (`conversation_view.rs` ~L2925-3010; `auth_buttons`, title "Authenticate to {}", pending "Authenticating to {}…").
- Typing `/login` or `/logout` in the message editor re-opens that state when the agent has auth methods (`conversation_view/thread_view.rs` L2301-2330).
- A preflight runs at connect time (`preflight_auth`, `conversation_view.rs` L1599-1660) using the agent's `auth_status` (ACP v2 `AuthStatusResponse`, `agent_servers/src/acp/auth_status.rs`).

### (b) Flow steps
- Methods are ACP `Agent` or `Terminal` (`acp_thread/src/auth_methods.rs`: `is_supported`). A terminal method is spawned into Zed's own terminal panel (`spawn_external_agent_login`, ~L2783-2900); the person completes the login in a real terminal.
- Success detection: for method ids `claude-login` and the Gemini one, it polls terminal content every second for the strings "Login successful" or "Type your message"; otherwise waits for exit and treats a non-zero code as "Login command failed with exit code: {code}".
- On failure: `authentication_failed` shows the error message.
- Remote-project special case: a one-time retry for Gemini login (`previous_attempt`).

### (c) Link and code
- Nothing special: the link and the code prompt are in the real terminal; Zed does not parse them. Whatever the terminal supports (click link, type code) is the UX.

### (d) Identity
- `AgentAccountLabels` (`agent_panel.rs` ~L130-160) renders the active account as a muted one-line label: "{label} · {organization | name | email | description}" taken from the agent-reported `accounts[]` (`active`, `email`, `organization`). Identity comes from the agent through the protocol, not from reading config files.

### (e) Several accounts
- The protocol carries `accounts[]` with `active`; only the active one is shown when one is active. No add-account flow found beyond re-running login.

### (f) Cancel and resume
- `auth_task` is held on the view; the terminal is a normal panel tab and can be closed. A dedicated cancel button in the auth state: not found.

### (g) Weak or wrong
- Success detection by substring match on terminal text ("Login successful") is brittle and specific to two method ids.
- Failure text is just the exit code.

---

## 5. Vibe Kanban (BloopAI/vibe-kanban)

### (a) Entry points
- A "Sign in" button inside the conversation, shown on the error entry when an agent "needs_setup" and has the `SetupHelper` capability (`packages/web-core/src/features/workspace-chat/ui/DisplayConversationEntry.tsx` ~L419-430, `SetupRequiredActions`). Capability list: Codex, Cursor, Copilot have `SetupHelper`; Claude Code, Opencode, Gemini, Amp, Droid do not (`crates/executors/src/executors/mod.rs` L268-290).

### (b) Flow
- `POST` run-agent-setup (`crates/server/src/routes/workspaces/agent_setup.rs`, `codex_setup.rs`): runs `codex login` as a bash "Tool Install Script" in the workspace container, then re-runs the prompt that failed ("so the prompt that failed for lack of setup runs after it"). Button stays disabled after click to avoid a second login.

### (c) Link and code
- `DeviceCodeCard`: shows the code in large monospace and one primary button "copy and open {host}" that copies the code and opens the URL in a new tab (copy started before `window.open` because the browser refuses clipboard writes after focus loss; `navigator.clipboard` missing on plain-http remote hosts is handled by a try). Copied / "copy failed" messages beside it.
- Parsing: `model/parseDeviceCode.ts`, line by line, URL `/https?:\/\/[^\s'"<>]+/` and code `/\b[A-Z0-9]{4,}(?:-[A-Z0-9]{4,})+\b/`; null unless both are on the same line.

### (d) Success/failure/identity
- Setup process appears as a script entry in the log; failure shows "conversation.signInFailed" with the error. No identity (email/plan) display found for the agent login. Claude detection is `get_availability_info` in `crates/executors/src/executors/claude.rs` ~L604-621: if `~/.claude.json` exists, `LoginDetected { last_auth_timestamp: mtime }`.

### (e)-(f)
- Multiple accounts: not found. Cancel: only by stopping the script process; dedicated cancel: not found. Resume: the prompt is derived from the running script's output, so it reappears with the log stream.

### (g) Weak or wrong
- Claude Code has no in-app sign-in at all.
- "Signed in" for Claude = the file `~/.claude.json` exists (and mtime), which is true of any Claude Code install that has ever run, signed in or not.
- Device-code only; no pasted-code path (Claude's flow) is supported.

---

## Take

1. Run the agent's own login, relay only what the person needs, and keep a real fallback. Orca's `HostAccountSignInStatus` has an explicit phase set (`starting | waiting | verifying | signedIn | failed | cancelled`); T3 has the same plus `idle`. Cloudfield's terminal-in-dialog already gives the raw fallback both lack. (Orca, T3)
2. Make the link a first-class control on top of the terminal: a visible link box with "Copy link" and "Open" buttons, and a "Copy code" for device codes; do not rely on terminal link-clicking alone, especially on a phone. (Orca `HostAccountSignInPrompt.tsx`; T3 "Open browser" + copy icon; Zed shows the gap by leaving it to the terminal)
3. Start the clipboard write inside the click handler, before opening the tab, and handle `navigator.clipboard` being unavailable on plain-http hosts; show "Copied" / "Could not copy" next to the button. (Vibe Kanban `handleCopyAndOpen`; T3 comment "Copy during the click to retain clipboard activation"; T3 reserves the tab before awaiting)
4. Allow-list the sign-in URL before opening it: https only and a fixed host list per provider (Orca `isHostAccountSignInPage`: `claude.com`, `claude.ai`, `auth.openai.com`; T3 `SignInUrl` rejects non-http(s)). The server publishes the URL and the client opens it, so check it on the client.
5. Ask for the pasted code in the dialog next to the link with a label that says where it comes from ("After you sign in, the page shows a code. Paste it here."), submit on Enter, show a refusal inline as an alert, remount the field per flow id so a code cannot cross flows. (Orca `PastedCodeForm`)
6. Say where the account is saved: "The account is saved on {{host}}." and "Sign in on {{environment}}." (Orca, T3 account row). Important for a remote container.
7. Show identity as a one-line subtitle made of organization, plan and email, name the organization when two rows share an email, refuse duplicates with a clear message, and keep "Sign in again" on the row that needs it plus "Last signed in" as a tooltip. (Orca account row and `claude-duplicate-account.ts`; T3 "Signed in as <email>"; Zed's `{label} · {detail}` line)
8. Let the flow outlive the dialog: keep the flow in server state keyed by flow id, resubscribe on reopen, and give long timeouts that match the code lifetime (600 s Claude, 900 s Codex device in Orca). Keep a Cancel button visible for the whole flow. (Orca "bound to its server across Settings reopenings"; T3 `subscribe` stream and Cancel)
9. Treat a stale flow as a named state: "This sign-in is no longer active" / "The device that started this sign-in stopped answering" rather than a silent hang. (T3 `requireFlow`, Orca failure copy table)
10. After a failed attempt put "Retry sign-in" in the same place as the original button and keep the previous error text visible. (T3 button label logic; opencode ErrorRow with Retry)

## Avoid

1. No in-app sign-in for Claude Code, only "run `claude auth login`" in a terminal somewhere else. T3 Code (`ClaudeHome.ts` message), opencode (`ClaudeAgentSetup`: copy field + "Check again"), Vibe Kanban (no `SetupHelper` for Claude). On a server container the person may have no shell, so this is a dead end.
2. Inferring "signed in" from a side signal: Vibe Kanban treats the existence of `~/.claude.json` as `LoginDetected`; T3 admits its probe "only proves Claude started". Prefer the agent's own account/status output, and show the real error when it fails.
3. Detecting success by substring matching terminal text. Zed matches "Login successful" / "Type your message" for two method ids; any wording change breaks it silently. Use the process exit code plus an explicit status check.
4. Regex-parsing agent output for the link and code with CLI-version-specific paths (Orca's `/oauth/authorize` vs `/cai/oauth/authorize` change in 2.1.330; Vibe Kanban's one-line URL+code rule). When it misses, the person gets a generic message and the evidence goes only to a console log (Orca). If Cloudfield parses, keep the raw terminal visible and show what was printed.
5. Hiding the alternate path in an overflow menu: Orca puts "Copy sign-in link instead" in a chevron menu. Surface it, per Cloudfield's own rule on common actions.
6. Making a flow owner-bound with no hand-over: T3 rejects a response from another client ("no longer active in this client"); Orca's owner-silence timeout kills a flow when the client suspends (phone). Plan for the person switching from desktop to phone mid-flow.
7. Letting the pasted code fail only after the CLI exits with a generic message ("Claude did not accept that code. Start the sign-in again." in Orca). Acceptable as a fallback, but say what the person can do next (start again from the same dialog) and keep the terminal text.
8. A second sign-in started while one is running without a clear refusal: both T3 ("Finish or cancel the existing sign-in first.") and Vibe Kanban (disabled button, no message) differ; do the T3 thing and name the running one.
9. Windows-only gaps stated in a comment but not in the UI (Orca copy-link unsupported on Windows hosts). If a path is unavailable, hide or explain it in the dialog.
10. Device code only (Vibe Kanban `parseDeviceCode`): Claude's flow needs a code pasted back, so a code-display-only card does not cover it.
