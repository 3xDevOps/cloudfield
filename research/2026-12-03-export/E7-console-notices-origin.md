# E7: Console sign-in layout, member notices, origin of control calls

Collector report, facts only. Code citations are `origin/main` at `1d39288d5` (fetched 2026-12-03), as `path:line`. Web pages were fetched 2026-12-03 with WebFetch (a summarising fetch tool, so quotes of long pages are as the tool returned them; where the tool paraphrased, the bullet says so). No credential or real login file was opened. Fixture values below are the tests' made-up ones.

## A. Claude Code "Anthropic Console sign-in" (`~/.config/anthropic`)

### A1. Where the server recognises it

The string "Anthropic Console sign-in" appears in user-facing text only; no launch-option label carries it. Occurrences: `internal/quota/service.go:284,309` (usage-row text), `internal/scheduler/environment.go:860` (refusal of an account share), `internal/scheduler/agent_logins.go:423` (refusal of an API key as an added login; this one says "Anthropic Console API key").

There are two Console forms; the server treats them differently.

1. API key form: `primaryApiKey` in `~/.claude.json` (or legacy `~/.claude/.config.json`).
   - `internal/memberhome/owner_login.go:153-200` (`claudeAPIKeyLogin`): tries `.claude/.config.json` first, then `.claude.json` (`:22-23,158`); skips a missing or zero-byte file (`:160`); `readState` (limit 64 MiB, `login.go:136`); decodes only `{"primaryApiKey": string}` (`:179-181`); signed in when it is non-blank after trim (`:188`).
   - Digest: `loginDigest(rel, key)` = first 8 bytes (16 hex chars) of SHA-256 over `rel + "\x00" + key` (`:189`, `:309-312`). It is the `Stamp` of an `OwnerLogin{File, Stamp}` (`:34-40`). The file is `rel` (the config file path), not a directory.
   - The result is cached per member by file name, size and mtime (`:144-151,171-173`).
2. Keyless "Anthropic profile" form: the directory `~/.config/anthropic` (`owner_login.go:25`, `AnthropicProfileDir` exported at `logins.go:436`).
   - `anthropicProfileLogin` (`owner_login.go:207-265`) reads, in order:
     - `lstatLogin(home, ".config/anthropic")`: a symlink on the path, or a non-directory, means "no login, no error" (`:211-213`).
     - `active_config` (limit `maxProfileName+2` = 252 bytes, `:26-28,214`). Name = trimmed content, `default` when empty (`:218-221`). A name that is not a single path element, is `.`/`..`, or is over 250 bytes means "no login" (`:222-224`).
     - `configs/<name>.json` (limit 1 MiB). Only `authentication.type` is decoded; anything other than `"user_oauth"` (for example `oidc_federation`) means "no login" (`:225-239`). A missing or empty file means "no login".
     - `credentials/<name>.json` (limit 1 MiB). Fields decoded: `access_token` (string), `refresh_token` (string), `expires_at` (any; judged only when a JSON number, read as seconds since the epoch) (`:245-251`). Non-JSON is an error (`:255-257`).
   - "Signed in" rule (`:258-263`): `refresh_token` non-blank (renews), or `access_token` non-blank and not expired (`expires_at > 0 && now >= expires_at` is expired). An empty `{}` credentials file is not signed in (test case "profile without login", `owner_login_test.go:48`).
   - Digest: `loginDigest("credentials/<name>.json", <whole credentials file bytes as string>)` (`:264`). It hashes the entire credentials file, so any field change, including a token refresh, changes it. `OwnerLogin.File` is `.config/anthropic` (the directory).
   - The profile name is chosen by Claude Code and the `ant` CLI, not by the server: it reads `active_config` or falls back to `default`. `ANTHROPIC_PROFILE` / `ANTHROPIC_CONFIG_DIR` set in a workspace are not followed (`docs/harnesses.md:342-344`).
   - File-level safety: every read goes through `openLoginParent` + `readRegularFile` (`login.go:105`, `signing.go:224`); a symlink, other type, extra hard link or oversize file is an error naming the place, never the profile name (`owner_login.go:277-307`).
3. Order of the two (`OwnerLogin`, `owner_login.go:49-71`): the API key form is tried first; the profile only when no key was found. An error from the key file is kept only when the profile finds nothing.

Callers of `OwnerLogin`: `internal/quota/service.go:299`, `internal/scheduler/agent_login.go:82,127`, `internal/scheduler/environment.go:859`, `internal/scheduler/usage_fallback.go:813`, `internal/sshd/agent.go:238`. They use it to decide "login found", to stamp login changes (`agent_login.go:131` appends `own.File + " " + own.Stamp`), and to refuse sharing. None writes it.

The server never writes a Console profile in the owner's home. It does handle a sign-in's copy in an added login:

- Added login directory layout: `<data-dir>/logins/<member>/claude/<login-id>/` with `credentials.json` (created empty, mode 0600), `anthropic/` (mode 0700), `identity.json` (`internal/memberhome/logins.go:20-30,163-168`; `docs/privacy.md:596-604`). Scratch during sign-in: `.claude.json`, `backups/`, `legacy-mask` (`logins.go:26-28`).
- Stamp of an added login: `stampIn(dir, ["credentials.json","anthropic"])` = lines `rel size mtimeUnixNano`, plus one line per direct entry of `anthropic/` (name, size, mtime); not a hash, not the content (`logins.go:198`, `login.go:272-303`).
- Kind detection in the added login: `claudeIdentity` (`logins.go:449-517`): subscription (`claudeAiOauth.accessToken|refreshToken` non-blank in `credentials.json`) wins, then `primaryApiKey` in `.claude.json` (kind `api_key`), then `anthropicProfileSignedIn` (kind `console`, same rule as above, run on the login's own `anthropic/`). It also reads `oauthAccount.emailAddress|organizationUuid|organizationName` from `.claude.json` (limit 8 MiB, `logins.go:440`) into `identity.json`. `identity.json` holds `kind, plan, email, organization_id, organization_name`; "no secret" (`logins.go:39-48`).
- An `api_key` kind is refused as an added login, with the reason that Claude Code copies the key into backups (`internal/scheduler/agent_logins.go:422-423`). A `console` kind is accepted.
- Mounting (`internal/scheduler/agent_logins_launch.go:24-135`): `credentials.json` over `~/.claude/.credentials.json`, `anthropic/` over `~/.config/anthropic` (`:112-113`); the store the login does not use is read-only; a Console login's `anthropic/` is writable (`ReadOnly: !sign && !console`, `:113`) so Claude Code can renew the token; an Isolated session cannot use a Console login (`:81-83`); session VMs cannot use an added login at all (`:37-39`). Env: `ANTHROPIC_CONFIG_DIR=$HOME/.config/anthropic`, `ANTHROPIC_PROFILE=""` (`:142,146`).
- Before launch the server re-runs `Inspect` and refuses if the kind changed (`:52-67`).

Docs that describe it:
- `docs/harnesses.md:321-344`: table row "Anthropic Console, without an API key | An Anthropic profile: `~/.config/anthropic/credentials/<profile>.json`, for the profile `~/.config/anthropic/active_config` names, or `default`"; limits "configuration file over 64 MiB, or a profile file over 1 MiB"; "A profile whose token has expired and holds no refresh token is not counted"; an Isolated session "discards: a profile token Claude Code renews there is not written back" (`:329-331`).
- `docs/security.md:386-398`: the server "keeps a digest of it, never the key or token"; a member an account is shared with can learn the sign-in exists and which of the three paths holds it.
- `docs/agents.md:193-196,405-412`; `docs/teams.md:694-702`; `docs/privacy.md:600-604` (`anthropic/` "A Console login's Anthropic profile, with its token"); `docs/plans/2026-11-26-multiple-logins.md:18-22`.
- "kind" on the wire: `internal/protocol/agent_logins.go:91-93` ("console" is "a keyless Anthropic Console sign-in").

Fixtures (made-up) that build a Console profile:
- `internal/memberhome/owner_login_test.go:33-54,129,154-155,174-175`: `configs/default.json` = `{"authentication":{"type":"user_oauth"}}`; `credentials/default.json` = `{"access_token":"fixture-access"}`, `{"refresh_token":"fixture-refresh"}`, `{"access_token":..,"expires_at":1}`, `{"access_token":..,"refresh_token":..,"expires_at":1}`; `active_config` = `work\n`; a federation profile `{"authentication":{"type":"oidc_federation"}}`.
- `internal/scheduler/agent_logins_claude_integration_test.go:228-229`, `agent_logins_launch_test.go:1060-1061`: credentials `{"access_token":..,"refresh_token":..,"expires_at":4102444800}`.
- `internal/quota/service_test.go:56-59`, `internal/scheduler/agent_login_test.go:278-279`, `internal/sshd/agent_enhanced_test.go:123` (same shapes).

### A2. What Claude Code and Anthropic document

Fetched: https://code.claude.com/docs/en/authentication ; https://platform.claude.com/docs/en/manage-claude/wif-reference ; https://platform.claude.com/docs/en/cli-sdks-libraries/cli/authentication ; https://code.claude.com/docs/en/errors (sections at offsets 100000 and 200000) ; https://unpkg.com/@anthropic-ai/sdk@0.115.0/src/core/credentials.ts (the SDK source for profile files).

Layout and location:
- "A profile is a named credential configuration file in your Anthropic configuration directory, by default `~/.config/anthropic` on macOS and Linux or `%APPDATA%\Anthropic` on Windows. A profile's auth mode is `oidc_federation` when you set it up for Workload Identity Federation (WIF) or `user_oauth` when `ant auth login` wrote it or you signed in to a Console account without an API key." (authentication, "Anthropic profiles and federation credentials")
- Config dir order: "1. `$ANTHROPIC_CONFIG_DIR`. 2. `~/.config/anthropic` on Linux and macOS. 3. `%APPDATA%\Anthropic` on Windows." (WIF reference, "Configuration directory"). The SDK source also honours `XDG_CONFIG_HOME` (`<xdg>/anthropic`) before `~/.config/anthropic` (credentials.ts, as returned by the fetch tool; line numbers not shown by the tool).
- Active profile order: "1. `$ANTHROPIC_PROFILE`. 2. The contents of `<config_dir>/active_config`. `ant profile activate <name>` writes this one-line file. So does `ant auth login` when it names a profile or when the file doesn't exist yet. 3. The literal name `default`." "Claude Code and the Claude Agent SDK honor this same resolution order".
- File layout table (WIF reference, "File layout"): "`<config_dir>/configs/<profile>.json` | `version`, the `authentication` block, `organization_id`, `workspace_id`, and `base_url`. | Non-secret. Safe to commit or build into an image." and "`<config_dir>/credentials/<profile>.json` | `version`, the cached `access_token`, `expires_at`, and (for interactive sign-in) `refresh_token`. | Secret. The SDK writes this file with mode `0600`." Both carry a top-level string `version`, `major.minor`, such as `"1.0"`.
- The SDK source (credentials.ts, fetch tool's extract) types the credentials file as: `version?: string; type: 'oauth_token'; access_token: string; expires_at?: number; refresh_token?: string; scope?: string; organization_uuid?: string; organization_name?: string; account_email?: string`, and reads profile names matching `/^[A-Za-z0-9_.-]+$/`, not `.`/`..`. A header comment: "Current schema version written to `credentials/<profile>.json`. Absent on read => "1.0"." The `user_oauth` authentication block has a client id "OAuth client ID for refresh. Empty -> access token is treated as static." These come from the SDK, not Claude Code; that Claude Code writes exactly this shape is not stated.
- `ant auth login` page: "Signing in writes credentials to `credentials/<profile>.json`. The first sign-in for a profile also creates `configs/<profile>.json`." `ant auth status` sample shows `Config dir: ~/.config/anthropic`, `Profile config: ~/.config/anthropic/configs/default.json`, `Credentials: ~/.config/anthropic/credentials/default.json`, and a masked token that shows the documented OAuth access-token prefix followed by `EXA...`.
- Writable keys of `ant profile set`: `workspace_id, base_url, organization_id, scope, client_id, console_url` (CLI authentication page). These are config-file keys beyond the three the server reads.
- Config example (federation) shows `configs/<name>.json` with `authentication{type, federation_rule_id, service_account_id, identity_token{source, path}}, organization_id, workspace_id, base_url`; no `user_oauth` example JSON is shown on any page fetched.

What kind of token:
- "Claude Code keeps the OAuth token from that sign-in and stores it as an Anthropic profile. It creates no API key" versus "Create an API key, labeled `(legacy)`: Claude Code creates a Console API key for you and stores it with your other credentials". "In practice, the profile stores an OAuth login while an API key is a static credential." (authentication, "Sign in without an API key"; requires Claude Code v2.1.242 or later).
- So the keyless form is an OAuth access token (the documented OAuth access-token prefix, per the WIF response table and `ant auth status` sample) plus an optional refresh token. The API-key form is a Console API key stored "with your other credentials" (location per the same page not stated; the server reads `primaryApiKey` in `~/.claude.json`, `owner_login.go:180`).
- The token is "scoped to that workspace" ("The issued token is scoped to that workspace", CLI authentication page: one workspace chosen in the browser at the first sign-in of a profile).

Expiry and refresh:
- "Claude Code refreshes the profile's login automatically, and when refresh fails, requests fail with an expired profile login error until you sign in again."
- Errors page, "Anthropic profile login expired": "whose saved login credential has expired, and the profile holds no refresh credential Claude Code can use to renew it. Claude Code stops each request locally without retrying." Fix: "run `/login` on a machine that offers the keyless sign-in... Claude Code replaces the expired credential in that profile".
- Lifetime of the access token and of the refresh token: not stated on any page fetched. (For federation the minted token lifetime is `60`-`86400` s, default `3600`; that is federation, not `user_oauth`.)
- Undo: "run `/logout`, which removes and revokes the credential this sign-in wrote". `ant auth logout` "revokes the tokens on the server and removes every profile and credential" (with `--all`).
- Side effect: "Claude Code signs you out of any claude.ai login stored on the machine" when it writes the profile.

Two machines / concurrency:
- Not documented for a profile. The only concurrency text found is for the claude.ai login: "Another Claude Code process on the same machine held the shared refresh lock, or exited and left it behind" (errors page, "Could not refresh your login because another Claude Code process is refreshing it"). It is scoped to one machine and to the claude.ai login.
- No page says whether the refresh token rotates on use, whether the same refresh token may be used from two machines, or whether a copy of a profile revokes the other. Not documented.
- Doc statement that Console sign-ins "without an API key" are kept outside `CLAUDE_CONFIG_DIR`: "Separate directories don't keep two Claude Console sign-ins without an API key apart, because Claude Code stores that kind of sign-in outside the configuration directory." (authentication, "Log in with multiple accounts").
- Machine-bound or not: not stated.

Other documented facts that bear on an export:
- Credential precedence puts the profile at rank 6, below `ANTHROPIC_API_KEY`, `apiKeyHelper` and `CLAUDE_CODE_OAUTH_TOKEN`; an `ant auth login` profile "ranks here only when you name it in `ANTHROPIC_PROFILE`; otherwise it ranks below `/login`" (authentication, "Authentication precedence"). "If `/login` saved an API key and `CI` isn't set, Claude Code uses that key instead of any of these sources."
- "Claude Code refuses the session if a profile and an API key are both on the machine" (only in the managed-settings paragraph).
- Linux storage of the claude.ai login: `~/.claude/.credentials.json` mode `0600`; with `CLAUDE_CONFIG_DIR` under that directory (authentication, "Credential management"). The page does not say where the legacy API key is stored.
- `apiKeyHelper`: "configure the `apiKeyHelper` setting to run a shell script that returns an API key". The server only checks that `apiKeyHelper` is non-blank in `~/.claude/settings.json` (`owner_login.go:76-142`).
- `claude auth login --console`: not found on the authentication page or the errors page text read (the page speaks of `/login` and "Choose the Anthropic Console account"). Not verified in the CLI reference page, which was not fetched.

### A3. Conclusion: facts only

Field list shown by code + docs + fixtures, file by file (home paths; an added login mirrors them under `<login-dir>/anthropic/`):

| File | Fields the server reads | Fields shown to exist by docs/SDK, not read by the server |
| --- | --- | --- |
| `~/.config/anthropic/active_config` | whole file, trimmed: a profile name (one line) | none |
| `~/.config/anthropic/configs/<name>.json` | `authentication.type` (must be `user_oauth`) | `version`, `authentication.*` (client id for refresh, others), `organization_id`, `workspace_id`, `base_url`, and `scope, client_id, console_url` as writable keys |
| `~/.config/anthropic/credentials/<name>.json` | `access_token`, `refresh_token`, `expires_at` (seconds, number); whole bytes hashed for the digest | `version`, `type` (`oauth_token`), `scope`, `organization_uuid`, `organization_name`, `account_email` (SDK type) |
| `~/.claude.json` / `~/.claude/.config.json` (API-key form) | `primaryApiKey`; for identity of an added login also `oauthAccount.{emailAddress,organizationUuid,organizationName}` | everything else in the file (grows per project, up to the 64 MiB read limit) |

Unknown or not established:
- Whether the files hold other keys than the above: not established; the code decodes only the keys listed and ignores the rest, and the only complete schema found is the SDK's TypeScript type, not Claude Code's.
- Lifetime of the access token and of the refresh token; whether the refresh token rotates; whether a copied profile works from a second machine, or invalidates the original: not documented anywhere fetched.
- Whether a profile may hold more than one credentials file used at once (named profiles): documented as supported (`ant auth login --profile`), the server reads only the active one.
- Where Claude Code stores the legacy "Create an API key" key besides `primaryApiKey` in `~/.claude.json` (the server assumes that field only): the docs say "stores it with your other credentials".
- Whether `claude auth login --console` exists: not found in fetched pages.
- The server-side `credentials.json` of an added login for a Console sign-in is "empty" (`docs/privacy.md:602`); the claim that Claude Code leaves nothing else in the login directory (besides scratch) is the code's `Inspect` and mounts, not verified by a run.

## B. Notices: how the server tells one member something

### B1. Web Push

Sending to all of a member's devices:
- `(*Service).Deliver(ctx, member, Message)` (`internal/push/deliver.go:50-68`): builds the payload and `deliverPayload` lists the member's subscriptions (`ListPushSubscriptions`) and sends to each (`:92-106`). "Deliver does not wait for member to leave a dashboard" (`:48`). It does not read `notify_prefs`.
- `(*Service).Push(ctx, member, Message, need)` (`:73-90`): `Deliver` plus a burst join: within `burstWindow` of the member's last push it replaces that one with a summary.
- `(*Service).Notify(...)` (`service.go:629-663`): waits until the member has been away from every dashboard for `DefaultQuiet` = 1 minute (`:36-38,631-642`), then sends. Sends to every subscription; does not read `notify_prefs`.
- Subscription management: `Subscribe`, `Unsubscribe`, `Test` (`service.go:694-733`), RPCs `push.status/subscribe/unsubscribe/test/active` (`internal/protocol/push.go:7-17`).

Payload (JSON, encrypted to the subscription, RFC 8291; `service.go:158-173`, `deliver.go:42-46`):
- `title`, `body` (clipped: `fallbackTitleRunes`, `maxBodyRunes`), `run`, `workspace`, `clear` (bool), `notice` (bool: news that a later clear leaves shown), `quiet` (bool: replaces without alerting), `card` (assistant card id), plus `url` (dashboard path a click opens) and `tag` (the Topic). Web Push `Urgency` header is `high` when `Message.Urgent`, else normal (`deliver.go:59-62`). A Web Push topic header is derived from `Topic` (`:63-66`).
- Service worker reads these: `web/public/sw.js:14-65` (tag falls back to `message.tag || message.run || budget:<workspace> || url || 'aether'`; `message.quiet` => silent, otherwise `renotify: true`). A message that does not parse still shows "Cloudfield" / "A session needs you." (`sw.js:50-51`, Safari drops a subscription whose push shows nothing, `sw.js:19-21`).

What sends a push today (all in `origin/main`):
1. A session's need (permission, question, status) to its owner: `internal/push/service.go:504-537` (`offer`), routed by `routed` (`:542-576`) through the member's level and quiet hours; kind `need` (`level.go:12-22`).
2. A need that ended: quiet replacement (`service.go:418-480`, `withdraw`; body "No longer needs you", `service.go:177-180`).
3. Workspace budget warning or cap, to each admin of the workspace: `internal/push/budget.go:159-208`; payload has `workspace`; urgency high when exceeded (`:193-196`); not routed by level or quiet hours; also calls the Slack sink (`:204`).
4. Assistant cards: `internal/push/cards.go:238-264` (`announceCard`; routed by `RouteOf(prefs, KindCard, ...)`, `Urgent: true`), and the decided outcome (`cards.go:226`, `Clear: true`).
5. Watch notices and their withdrawal: `internal/watch/deliver.go:131-138,174-178,300` (`Push`, `Urgent` only for `needs_you`, `Notice` otherwise).
6. A waiting launch that ended without a session: `internal/sshd/launch_wait.go:253-272` (`Notify(..., urgent=true, nil, nil)`; title "A waiting launch did not start").
7. A digest of queued items: `internal/push/digest.go:231-235,266-284` (title/body from `digestText`, `Notice: true`, tag `digest`).
8. The test push: `service.go:721-733` ("Cloudfield" / "Notifications work on this device.", urgency high).

`notify_prefs` and quiet hours:
- Columns: `push`, `quiet_start`, `quiet_end`, `quiet_tz`, `level` (`blockers|batched|all`, default `batched`), `digest_at` (default `09:00`), `digest_tz` (`internal/store/migrate.go:2135,2545-2547`; `internal/store/watch_notify.go:203-212`; wire type `internal/protocol/watch.go:209-243`, RPCs `notify.prefs.get/set`, `watch.go:11-12`).
- `Push` (the flag) is read only by the watch service: `internal/watch/deliver.go:230` ("Push is off in your notification settings"), `internal/watch/evaluate.go:470`, `internal/watch/api.go:414`. It is not read by `internal/push` for needs, cards, budget, launch-ended or digests (`grep prefs.Push` over `internal/push` finds nothing). `protocol.NotifyPrefs` comment: "Push sends watch notices to their Web Push devices" (`watch.go:230-233`).
- Quiet hours: `RouteOf` (`level.go:37-47`): "Quiet hours hold everything; otherwise the level decides"; inside quiet hours every kind, including `need` and `card`, goes `RouteOvernight` (queued for the digest sent when they end). `QuietUntil` at `level.go:86-109`.
- Priority/category: the only categories are the route kinds `need, card, done, failed, merged, checks, other` (`level.go:12-22`; "Only a need and an assistant card are blockers") and the `Urgent`/`Notice` flags. There is no "security" category. Quiet hours do not hold: (a) `Deliver` and `Notify` and the budget sender, which never call `RouteOf`; (b) the quiet clear (`watch/deliver.go:140-143`: "sent through quiet hours and while they use a dashboard: it does not alert"). So a notice sent through `Deliver`/`Push`-without-routing today ignores quiet hours, `level` and the `push` flag. `Push` itself does not route either (`deliver.go:73-90`); routing is each caller's job (`routed`, `announceCard`, watch `evaluate`).
- Dashboard presence hold: `Notify` and the need watcher wait until away for 1 minute (`service.go:36-38,629-642`); `Deliver` does not.

Shells:
- Browser/PWA: `web/public/sw.js` (above); settings UI `web/src/routes/settings/notifications.tsx`.
- Android: UnifiedPush `AetherPushService.onMessage` drops a message "not encrypted to this phone" (`android/app/src/main/kotlin/io/aether/android/Notifications.kt:52-58`), `parsePush` mirrors `sw.js` (`PushNotice.kt:12-94`: `title, body, tag, run, workspace, url, card, clear, notice, quiet`). Two channels: `needs-you` (IMPORTANCE_HIGH) and `updates` (IMPORTANCE_DEFAULT) (`Notifications.kt:21-22,142-143`); `pushChannel` sends to `updates` when `notice` is set, a `workspace` is set, or the tag is the fallback `aether` (`PushNotice.kt:29-41`), else `needs-you`. So a notice with `notice:true` lands in the quieter channel.
- Desktop (Electron): no Web Push; `desktop/notify.js:1-12,197` raises native notifications for runs that need the member, fed by the gateway's event stream (the file's first lines). Not a channel for member notices without a run (`if (!Notification.isSupported() || !p.run_id) return`, `:197`).

### B2. In-dashboard notices

- No per-member notification list, inbox or toast feed was found. Searched `web/src` for "notification", "notice", "toast", "Needs you", "inbox". Toasts are `sonner` toasts fired by the client's own actions and failures (`web/src/App.tsx:2,129,138`, `components/failure.ts`, `components/confirm.tsx:21,59`), not server-sent notices. The "Needs you" wording is a state tone (`StatusDot tone='needs-you'`), not a feed.
- Notification settings page: `web/src/routes/settings/notifications.tsx:127-` (`NotificationSections`), registry entries `push, level, watch-push, quiet-hours, slack` (`web/src/routes/settings/registry.ts:57-61`). It configures delivery; it does not list received notices. A watch's notices have a per-watch list (`web/src/routes/settings/watch-detail.tsx:91-94`, "Notifications" section).
- Assistant panel: the one member-level, workspace-independent feed that exists. Server: `internal/assistant/notice.go:36-82` (`Transcribe`) writes an `acphost.Notice{Severity, Title, Description}` into the member's assistant conversation (`recordLocked`, `:102-135`, appended to the member's item log) and publishes `events.AssistantNoticePayload{MemberID, RunID, WatchID, Kind, Title, Body}` (`internal/events/assistant.go:5-28`) under `cmp.Or(n.WorkspaceID, events.ServerScope)` (`notice.go:76`). Dashboard: the store counts notices that arrive while the panel is closed (`web/src/store/assistant.ts:118-119,183,190`), the assistant button shows a dot and "N updates" in its label (`web/src/components/assistant/button.tsx:11-16,31,47`), and the notice is shown in the transcript (`docs/assistant.md:541`). Shows: severity (`info|warning|error`), title, description text; time from the item log; source is the watch (a link "Stop or change this watch"). Today it is only produced by watch notices (`Transcribe` callers via `watch.AssistantNotice`); the assistant must be available to the member (`useAssistantAvailable`: role + `assistant.status` + Launch capability, `button.tsx:19-23`).
- Workspace-less event scope exists: `events.ServerScope = "server"` (`internal/events/device.go:9-11`); `InProc.Publish` refuses an empty workspace id (`ErrNoWorkspace`, `internal/events/inproc.go:85-87`) but accepts `ServerScope`. A payload that implements `Recipient() domain.MemberID` is "streamed to its recipient alone" (`internal/events/stream.go:48-51,91-92,139-148`); stored-log readers apply the same rule (`VisibleTo`, `:134-143`). Existing private payloads: `AssistantNoticePayload`, `AssistantCardsPayload` (`events/assistant_cards.go:17`), `WatchChangedPayload` (`events/watch.go:19`), `MemberAccessPayload` (`events/workspace_access.go:32`). These events have a UI consumer only for assistant notices (counter, above); a new type would need its own consumer.
- Audit history in the dashboard: not found. `audit.list` is a CLI/RPC method (`internal/protocol/audit.go:5`, registered `internal/sshd/audit.go:20`); `cloudfield audit` is the documented reader (`docs/connectors.md:1135-1139`). `grep -i audit web/src` finds no route or component (only an unrelated template test and `types.ts:1895` for merge records). So no dashboard route or label for it.
- Activity page (`web/src/routes/activity/`) shows the workspace event feed (`event-feed.tsx`, `event-row.tsx`), i.e. workspace-scoped events.

### B3. What the server knows about where a call came from

- SSH control channel identity: `connIdentity{member, device, client, legacyClient, connector, connectorClient, scopes, edgeSignIn}` (`internal/sshd/edge.go:27-47`), stored in the connection context (`server.go:697`). No remote address and no device name is in it.
  - `device` is set only for an edge device key (relayed or direct) and for a connector's grant device (`edge.go:27-31`, `edgeConnIdentity` `:226-236`). A plain member key or tailnet "none" auth has no device: `authenticate` returns only `memberIDExtension` (`server.go:418`; tailnet: `whois.go:157`).
  - `client` comes from the SSH client version banner, `parseClientBanner(string(sconn.ClientVersion()))` (`server.go:689`, `clientgate.go:41-47`). It is self-declared ("it is not access control", `clientgate.go:61-64`); it carries a release version and build.
  - Device name: `domain.Device` has `Name`, `Label`, `Email`, `Login`, `Provider`, `LastSeenAt`, `Status` (`internal/domain/edge.go:49-67`); the name is looked up by device id, not on the connection.
  - Remote address: the server's own `ssh.ConnMetadata.RemoteAddr()` is read only for tailnet WhoIs (`whois.go:130`, `server.go:396`) and for the loopback check (`server.go:421-424`). For relayed connections "nc's RemoteAddr is whatever the relay put there and is never read" (`edge.go:71`).
- Server-hosted dashboard (`internal/servergw`): identity by tailnet WhoIs on `r.RemoteAddr` (`servergw.go:73`), then `Server.Local(member)`: an in-process client with no `connIdentity` (`internal/sshd/local.go:23-32`), so audit `via` is `dashboard`.
- `internal/webgate`: the gateway library behind `cloudfield gui`/the dashboard. It forwards requests over an SSH client the CLI owns; the only `RemoteAddr` use found is a loopback check for static files (`internal/webgate/static.go:139-142`). No remote address or device name is forwarded to the server. The `cloudfield gui` process dials SSH with the member's key (`docs/install.md:766`); the server sees that connection like any CLI's.
- Audit entry (`internal/store/audit.go:36-48`, wire `internal/protocol/audit.go:22-39`): `Seq, At, Member, Via (dashboard|cli|connector|assistant), ConnectorID, Client (the connector's client name, e.g. ChatGPT, or the Slack link), Method, WorkspaceID, Target, Code, Security`. No device id, no device name, no address, no SSH client banner. `via` is derived in `internal/sshd/audit.go:123-133`: connector if `id.connector != ""`; `cli` for any other SSH connection ("any SSH client, including the desktop app and `cloudfield gui`", `docs/connectors.md:1131-1133`); `assistant`; else `dashboard`.
- What could appear in a notice with today's data without new plumbing: `via` (cli/dashboard/connector/assistant), connector client name and id, time; with a small addition the device id/label for device-key connections (`connIdentity.device`), and the SSH client release (`connIdentity.client`). A remote address is available inside `authenticate` and in `handleConn`'s `net.Conn` for direct connections only; it is not on `connIdentity`, and is meaningless behind an edge (source = relay, never read). The address of a tailnet request is a tailnet IP resolvable to a node via WhoIs (`whois.go:35-99`). The server-hosted dashboard has the HTTP `RemoteAddr` (`servergw.go:73`) but passes only the member into `Local`.

### B4. Slack DM

- Table `slack_links(member_id PK, device_id, team_id, user_id, channel_id, created_at)` (`internal/store/migrate.go:1957-1966`); `docs/security.md:1202-1206` describes the link.
- What Slack sends today: `internal/slack/notify.go`: `Need` (a run's need, with buttons, `:40-`), `Clear`, and `Notice(member, push.Notice{Workspace, Title, Body})` (`:135-159`): posts a new message to the member's linked DM channel (`link.Channel`) with a bold title, body and an "Open in Cloudfield" link to the workspace (`:152-157`); "a member with no link hears nothing" (`:132-133,138`). Only caller of `sink.Notice`: the workspace budget sender (`internal/push/budget.go:204`). `sink.Need` is called from `internal/push/service.go:401` and `sink.Clear` from `:351`. Watch notices, cards, launch-ended notices and digests do not go to Slack in the code read (`grep sink\.` finds only the three callers).
- The Slack path runs after the member's devices and is retried while it fails (`service.go:98-108`).
- The Slack message is built from the member's linked `Local` connector client (`internal/slack/notify.go:143-150`); an unlinked member gets nothing, no fallback.

## C. Control-channel origin: inside a session sandbox or outside

### C1. How a sandbox reaches the server

- Coordination: a unix socket per run, bind-mounted into the container (`internal/coord/socket.go:49-59`: "the mount is the only thing that grants access, so the socket's own mode carries no authorization"); method allow-list in `coord/socket.go:662` area. For session VMs the guest helper is served over vsock (`internal/guest/client.go:144-207`, `internal/guest/config.go:19-21,132`). This is a separate protocol from the SSH control channel.
- SSH control port: `Addr` default `:2222` (`internal/server/server.go:59,93`; CLI flag `--addr`, `cmd/aether-server/main.go:312`), `net.Listen("tcp", s.cfg.Addr)` (`internal/sshd/server.go:499`): all interfaces, unless the operator sets another.
- Docker sessions: network `aether-agents`, a bridge with inter-container traffic off; "They reach the host and the internet but not each other" (`internal/runtime/docker_network.go:13-16`; `docs/security.md:128-133`). With egress control: `aether-egress`, `Internal`, "reach only the host, where the egress proxy listens on the network's gateway" (`docker_network.go:18-22`; `docs/security.md:134-136`). Nothing found that blocks a container's connection to the host's `:2222` (no iptables/nft rule in `internal/runtime` for Docker; the only firewall code is the VM table, below). `docs/security.md:123` "Treat root in a session as able to do anything its sandbox can reach."
- VM sessions: each VM has a /30 in `10.200.0.0/16`, `.1` host tap end, `.2` guest (`internal/runtime/vm/network.go:24-27,58-`); "It reaches the server host and whatever the host routes to over its LAN and VPN links" (`docs/environments.md:481-492`). The nftables table `inet aether_vm`, source `internal/runtime/vm/network.go:169-212`:
  - `chain input` (policy accept): for egress-control taps (`aethervme*`) everything to the host is rejected except the proxy `10.200.0.1:3128` and DNS (`:186-190`); for ordinary taps (`aethervm*`) only the DNS relay ports are allowed to the proxy address and nothing rejects other host destinations (`:191-194`). `docs/environments.md:518-520`: "While the table is gone ... what they send to the host itself is unfiltered".
  - `chain prerouting` drops IPv6 and `fib saddr . iif oif missing` (reverse-path check) from taps (`:174-175`) so a guest cannot send from another address (`docs/environments.md:490-491`; `network.go:127-129`: "the firewall drops a packet whose source is not its own tap's guest, so the address names the VM it came from").
  - `chain forward`: open VMs may leave only by uplinks; `postrouting` masquerades `10.200.0.0/16` leaving it (`:196-210`).
  - So an ordinary (non-egress) VM can open TCP to the host's address on `:2222`: input policy is accept and no rule matches it (`docs/security.md:1036-1040` and `docs/security.md:886-890` say the same of host-local processes: "SSH on port `2222` has the same boundary"). This is derived from the rule text; no live test was run.
- Multi-machine plan acknowledges the class: "a session VM's traffic leaves its machine masqueraded as that machine ... A session on a host that is somebody's tailnet node could therefore sign in to the primary as that person. Three rules close it: a host on a tailnet must be a tagged node ...; the primary gives no tailnet identity to an address registered as a host; and a host's firewall drops traffic from its VMs to the primary's address." (`docs/plans/2026-11-27-multi-machine.md:391-402`, risk table `:1355`). This is a plan, not shipped.
- Egress proxy: `internal/egress/hosts.go:16` (`Port = 3128`); it never connects to loopback, private, link-local, tailnet or "the server's own" addresses (`proxy.go:415-438`; `docs/environments.md:762-764`).
- A client key signed in inside a session: "Never sign the `cloudfield` CLI in inside a session or your environment terminal. Its client key would sit in your home, where every session can read it and act as you" (`docs/security.md:793-795`). The home is mounted read-write into the member's own sessions (`docs/security.md:146`). Such a key would authenticate on the SSH port from a sandbox.

### C2. Source address the server sees

- Docker bridge: the container's address on `aether-agents`. The subnet is not chosen by Cloudfield: `ensureNetwork` creates the network without an IPAM config (`docker_network.go:29-49`), the daemon picks it; docs say an operator may create the network first "with its own subnet or MTU" (`docker_network.go:51-52`, `docs/security.md:131-133`). The server learns an address by asking Docker: `ContainerIP` (`internal/runtime/docker.go:875-893`) and, for egress, `EgressCreationKey` listing containers on `aether-egress` (`docker_network.go:92-108`). A fixed, server-known Docker subnet: not found. Whether a container connecting to the host's bridge gateway address arrives with its container IP as source: not verified (Docker behaviour, no test here). A nested container under Sysbox reaches the host through the outer container: not examined.
- VM tap: guest `10.200.<n>.<2>`-style address from a /30; `vmSubnet = 10.200.0.0/16` is a compile-time constant (`vm/network.go:27`) and `netAddrs(index)` computes host/guest (`:58-`); `guestIndex(ip)` maps back (`:131`). The source is reverse-path checked (above). For a connection to the host itself there is no masquerade (postrouting only matches `daddr != subnet` for forwarded traffic), so the server sees the guest address; for a connection to another machine the source is masqueraded (`network.go:209`; plan `:393-394`).
- Via `cloudfield gui` on the member's computer: the gateway dials SSH from the computer; the server sees that computer's address (or relay, or tailnet). If the gateway runs inside a session, it dials from the sandbox and the server sees a sandbox address (same as above).
- Via an edge relay: the server accepts the relayed stream from its own edge agent (`internal/edge/agent/relay.go:139`, `internal/edge/agent/agent.go:32-35`) and "RemoteAddr is whatever the relay put there and is never read" (`sshd/edge.go:71`). Whether the relay's `net.Conn` reports a loopback or other address: not examined; the code states it is not read. Identity for relayed connections is the grant's device key (`edge.go:226-236`).
- Via tailnet "none" auth: source is the peer's tailnet address, resolved by `tailscaled` WhoIs (`whois.go:127-158`, `:70-99`). A process on the host connecting to the host's own tailnet address "is served as the node's owner" (`docs/security.md:886-890`).
- Via the dashboard server (`servergw`): the HTTP `RemoteAddr` of the request, tailnet-resolved (`servergw.go:73`); not passed to `Local`.

### C3. Existing precedents of refusing by origin

- `fromLoopback(cm)`: `sshd/server.go:421-424`; used for the first-admin key on a fresh server with an edge (`:384-391`; banner `:429-439`) and with tailnet sign-in, where the key must come "over the tailnet or from loopback" (`:392-402`). Docs: `docs/security.md:1033-1040` (a host forwarder that shows outside clients as loopback "defeats this").
- WhoIs and tagged nodes: a tagged tailnet node gets no identity (`sshd/whois.go:160-176`, `docs/networking.md:101-102`).
- `fromLoopback(r)` in webgate: static file serving, `internal/webgate/static.go:72,84,139-142`.
- Edge: relayed connections get a stricter config: key auth only, no `none`, no WhoIs, no bootstrap (`sshd/edge.go:63-79`).
- `servergw` refuses requests from another site's page and tagged nodes (`docs/security.md:882-884`).
- `internal/sshd/local.go`: the in-process client `Local` is not a network origin; "Local trusts the member it is given the way handleConn trusts a completed handshake" (`:21-22`). Connector grants carry a device and scopes (`:47-54`).
- Origin check by source address of a sandbox: the egress proxy maps a source IP to a run (`internal/egress/proxy.go:228-252`, `EgressCreationKey`), and the VM firewall treats source address as the VM's identity (`vm/network.go:127-129`). These identify a sandbox by source for the proxy only; no check by sandbox source exists in `internal/sshd` (searched `RemoteAddr`, `IsLoopback`, `fromLoopback`, `WhoIs` across `internal/sshd`, `internal/servergw`, `internal/webgate`, `internal/localgw`, `internal/server`).
- Admin unix socket: not found (searched `net.Listen("unix"`, `SO_PEERCRED` in `internal/sshd`, `internal/server`, `cmd/aether-server`: no hits). The coordination socket is a unix socket (`coord/socket.go`); its authorization is the mount, as quoted above.

### C4. What "source is in a sandbox subnet => refuse" would and would not cover

Facts from code or docs; "not found" where there is no evidence.

Would cover (by source address on the SSH port):
- A process in an ordinary session VM connecting to the host's own address: source is its guest address in `10.200.0.0/16` (constant, `vm/network.go:27`), reverse-path enforced (`:175`).
- A process in an egress-control VM or container: rejected before reaching `:2222` already, except the proxy (`vm/network.go:186-190`; Docker `aether-egress` is `Internal` and reaches only the host's gateway, where the proxy listens; whether `:2222` on that gateway is reachable from `aether-egress` was not tested).
- A process in a Docker session connecting to the host: source is in the `aether-agents` subnet, which the server can read from Docker (`NetworkInspect` in `docker_network.go:29-49,75-90`) but does not fix; an operator-created network has any subnet.

Would not cover (each a fact or "not found"):
- Through an edge relay: the server never reads the remote address of relayed connections (`sshd/edge.go:71`). A sandbox that reaches the public edge sends a relayed connection whose origin the server cannot see. Whether a session can reach the edge: sessions "reach the host and the internet" (`docs/security.md:128-130`), except egress-controlled ones. Whether the edge signs the sandbox's SSH key in: it needs a device key approved for a member (`edge.go:114-`), so it needs a key the sandbox holds.
- Through the host's tailnet address or the host's LAN address: for a VM, packets to the host's own addresses are local delivery with the guest's tap address as source (derived; not tested), so the subnet check still sees it; for a Docker container the same is expected but not verified. A VM that goes out through `tailscale0` to another tailnet node, which then connects back to `:2222`, arrives masqueraded as the VM host's address (`vm/network.go:209`; plan `:393-394`): the source is not in the sandbox subnet. Egress-control sessions cannot (reject rules).
- Through another machine: a session on a second host (multi-machine) reaches the primary from the host's address (plan `:393-402`); the plan's mitigation is a host firewall rule plus tagging, not a source-subnet check on the primary. The plan is not shipped.
- Through the dashboard gateways: `servergw` passes only the member to `Local` (`servergw.go:73`, `local.go:30`), so an HTTP request from a sandbox to the tailnet dashboard address is judged by tailnet WhoIs, not by a sandbox subnet; a sandbox's request would arrive from its own address (not a tailnet address), so WhoIs would fail with no identity; whether the server-hosted dashboard is bound to addresses a sandbox can reach: it "binds the host's tailnet addresses only" (`docs/security.md:880-882`); a VM reaching a tailnet address of the host is a local delivery, and `docs/security.md:886-890` says a process on the host connecting to the host's own tailnet address is served as the node's owner. Whether the same holds for a sandbox's source address was not tested.
- A `cloudfield gui` gateway run inside a session dials from the sandbox's address, so it would be refused by the check; run on the member's own computer it dials from there. Neither case reveals which one the server sees without a test (not run).
- Cases outside the control channel: `internal/connector` (ChatGPT/Claude, Slack) use `ConnectorLocal` in-process (`sshd/local.go:51-54`, `internal/connector/connector.go:286`), which carries no network origin at all.
- The sandbox-origin address list can drift: Docker subnet is the daemon's choice, VM subnet is a constant; a nested Docker (Sysbox) inside a session is not examined; an operator-supplied `--addr` bound to one address (for example only a tailnet IP) would change what is reachable from a sandbox at all (`server.go:499`), not examined further.
- What a source check cannot say: which member or key is behind a connection that passed; a client key stolen from a home can be used from outside any sandbox (`docs/security.md:793-795` warns of it).

### What could not be established

- Anything about Claude Code's token lifetimes, refresh-token rotation, or two-machine use: no page says.
- The complete field list of `configs/<profile>.json` and `credentials/<profile>.json` as Claude Code itself writes them: only the SDK's TypeScript type (not Claude Code's) and the doc's field-name summary.
- Whether `claude auth login --console` exists (not on the pages read).
- Live behaviour of sandbox-to-host connections (no test run): whether a Docker container's connection to the host's `:2222` carries its container IP; whether anything outside this repository (ufw, cloud firewall) blocks it.
- Where a connection's remote address could be added to a notice: no code carries it past authentication.
