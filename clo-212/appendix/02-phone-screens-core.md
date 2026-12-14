# Phone inventory, core half (shell, Needs you, Sessions, Run, Assistant, Dictation)

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

Scope: what the dashboard offers on a phone today, for the core half of the app. A phone is a viewport of 767px or less (`mobileScreen`, `web/src/lib/breakpoints.ts`, read through `useIsMobile`). Three other media queries also matter (`web/src/lib/hooks.ts`): `coarsePointer` (`(pointer: coarse)`), `belowSm` (`max-width: 639px`) and `phoneScreen` (coarse and below 640px). The terminal key bar keys on coarse pointer; terminal fit, pan and the text-size stepper key on `phoneScreen`.

Citation rule: all paths are under `web/src/`. `file:line` is a real line read in the source. Where only a symbol is named in place of a line, the line was not recorded; search the symbol. Skipped by design (covered in 03-phone-screens-rest.md): settings, agents/logins, workspaces, members, onboarding, templates, knowledge, memory, insights, linear, environment, admin dialogs, launch dialog details. Only their entry points are named.

Ids: S-NAV (shell), S-NEEDS, S-SESS, S-OVR, S-BOARD, S-LANE, S-ACT, S-RUN (header, chat, composer, requests, details), S-MULTI, S-TERM, S-DIFF, S-FILES, S-BRW, S-TRACE, S-LAUNCH, S-ASSIST, S-DICT, S-OWN (ownership marks), S-MISC.

## 1. Navigation map (phone)

```
Address                     Opens
/ (empty)                   Needs you (lib/url-state.ts addressedRoute)
?run=<id>[&view=..]         Run screen (full screen, no tab bar, no top bar)
?page=board                 Home (board), reached from More
?assistant[&card=<id>]      Assistant sheet over the current screen (App.tsx bindRouteToUrl)
?new=1&prompt=..            New session sheet with the text filled in, never launched

Bottom tab bar (components/shell/phone-tab-bar.tsx; hidden on Run and while a touch keyboard is up)
  Needs you  -> route needs-you      (tabs Waiting | Past questions; badge = asking count)
  Sessions   -> route sessions       (List | Lanes; owner filter; row tap -> Run)
  New        -> New session bottom sheet
  Assistant  -> full-width right sheet
  More       -> bottom drawer
                 workspace switcher: All workspaces (overview), Manage workspaces, Workspace settings
                 nav rows by capability: Home(board), Agents, Environment, Files, Memory, Knowledge,
                   Templates, Insights, Activity(timeline), Linear
                 admin rows: Manage workspaces, Members, Settings
                 update notice; account footer (Profile, Keyboard shortcuts, Theme, Check for updates,
                   Server list, Link another server)

Top bar (components/shell/top-bar.tsx; not on Run): title, workspace subtitle, Sessions List/Lanes switch, Search button, connection line.

Run screen (routes/run)
  Back arrow -> previous page, else Sessions
  Tabs: Chat | Terminal | Changes     (Standard sessions lead with Terminal)
  More menu: Trace, Files, Browser (as offered) | Session details, Session tree, Side questions, Search..., Assistant
             | run commands | Leave a comment..., mode/subscription/editor, subsessions, Captures..., Raw events..., Copy session ID
```

Back and forward use a history `depth` and `entered` state (`lib/url-state.ts`). Changing a Run tab on a phone replaces the entry (`replaceRouteKeepingFocus`, `routes/run/index.tsx`), so Back leaves the session in one step (`phone-header.tsx:40-45`). The `diff` view name maps to `changes`. `#join=` and `#claim=` fragments are removed from the address.

## 2. Shell and navigation

Purpose: frame every screen, carry the one-handed navigation and the connection and update state.

How reached: always mounted (`components/shell/app-shell.tsx`).

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-NAV-01 Tab bar | Switch between Needs you, Sessions, New, Assistant, More | Phone only. Hidden on Run and while the soft keyboard is up on a touch pointer; sets `--phone-tabs-height`; a pointer-down redirects the click to the tab pressed | components/shell/phone-tab-bar.tsx:169-206, app-shell.tsx:60 |
| S-NAV-02 Needs you tab | Go to Needs you; see how many are asking | Badge is the asking count. Shown only if `useAttentionSupported` | phone-tab-bar.tsx:208-217 |
| S-NAV-03 Sessions tab | Go to the session list; stays lit on board, run, overview | `sessionRoutes` | phone-tab-bar.tsx:99, 218 |
| S-NAV-04 New tab | Open the New session sheet | Needs `canLaunch`; `aria-disabled` when launch is blocked; filled style when the header has no primary action | phone-tab-bar.tsx:219-228 |
| S-NAV-05 Assistant tab | Open or close the Assistant sheet | Dot when requests wait or updates exist. Needs `useAssistantAvailable`. Opening another tab closes it first | phone-tab-bar.tsx:163, 229-241 |
| S-NAV-06 More tab | Open the drawer | Dot when an update notice exists | phone-tab-bar.tsx:244-254 |
| S-NAV-07 More drawer | Pick a page, switch workspace, read the update notice, open the account menu | Bottom-sheet Dialog id `sidebar-drawer`, title "More"; closes on any route change. Desktop sidebar content (quick launch, Needs you button, Assistant button, search, owner filter, waiting launches, run list, admin rows) is not shown | components/shell/sidebar.tsx:92-135, 268-286 |
| S-NAV-08 Nav rows | Open Home, Agents, Environment, Files, Memory, Knowledge, Templates, Insights, Activity, Linear | Offered by `surfaces(cap)`; a stale link to a withheld page redirects to Home | lib/surfaces.ts, components/shell/center-view.tsx:304-306 |
| S-NAV-09 Workspace switcher | Pick a workspace (with its needs-you count), All workspaces, Manage workspaces, Workspace settings | A plain label when there is one workspace and no `workspace.list` | components/shell/workspace-switcher.tsx:435-462 |
| S-NAV-10 Account menu | Profile, Keyboard shortcuts, Theme, Check for updates, switch server, Link another server | Theme is a flat radio list on a phone, a submenu on desktop. Server rows need `link.switch` and `edge.link` | components/shell/sidebar-footer.tsx:112-154 |
| S-NAV-11 Update notice | See that an update exists and open the Updates dialog | Status line with an Update link in the drawer | sidebar-footer.tsx:36-53 |
| S-NAV-12 Top bar | Read the title and active workspace; open search | `PhoneToolbar` replaces the desktop header navigation. Hidden on Run (`stacked`) | components/shell/top-bar.tsx:198-221, app-shell.tsx:32-45 |
| S-NAV-13 Search (command palette) | Search commands, sessions, people, workspaces; run commands on the focused session | Opened by the top-bar Search button or the Run More menu. Placeholder "Search commands, sessions, people, workspaces…". Empty: "No commands, sessions, people, or workspaces match." Groups: Navigate, per-person filters, Sessions, Archived, Workspaces, "Focused session", Board actions | components/palette/palette.tsx, index.tsx |
| S-NAV-14 Palette dialogs | Launch, close, clear done, discard, forward, inject, watch, resume choice, close confirmation | The "Resume new session draft" side handle is desktop only; on a phone a closed draft is offered inside New session | components/palette/dialogs.tsx:42-51 |
| S-NAV-15 Hardware keys | Shortcut keys still work with a keyboard attached | `useKeybindings('global')` stays registered; composer send keys are off on coarse pointers | sidebar.tsx:78-86, components/shortcuts/index.tsx |
| S-NAV-16 Skip link | Keyboard users jump to content | Same as desktop | app-shell.tsx:35-44 |
| S-NAV-17 Connection line | See stream state and the real problem sentence (network, gateway, tailnet, server, edge, signed-out, not-member, device-revoked, device-pending, admit-failed, refused, identity) | Hidden below md while the stale banner is shown | components/shell/connection.tsx:60-122, 156-157 |
| S-NAV-18 Connection announcer | Screen reader hears connection changes | Live region, same as desktop | connection.tsx (ConnectionAnnouncer) |
| S-NAV-19 Stale banner | See "Saved state from X" with the error and reconnecting line; tap to expand; Retry | Retry dispatches the window `online` event | components/shell/stale-banner.tsx |
| S-NAV-20 Signed-out alert | Sign in again or dismiss when an installed agent has a `login_problem` | `role=alert`, stacked column on a phone; hidden on the Agents page and where the run's own Chat shows the refusal; re-reads every 60 s, on focus, on a refused-run event | components/shell/signed-out-alert.tsx |
| S-NAV-21 Update center | Check now; see server and client rows, shell banner, auto-update notice | A dialog; mounted always | components/update-banner.tsx:90-131, 206 |
| S-NAV-22 CLI update banner | See a CLI update notice | Same as desktop | components/cli-update-banner.tsx:162 |
| S-NAV-23 Server too old | Copy `cloudfield server update`, or Continue anyway | Fixed bottom card; choice kept in localStorage `aether.server-too-old-continued` | components/server-too-old-banner.tsx:11-44, App.tsx |
| S-NAV-24 Update gate | Reload, apply the client update, copy details, switch server | Full-screen gate | components/update-gate.tsx:31 |
| S-NAV-25 Connection error screen | Retry, switch to another saved server, link another | Full screen when the first read fails | components/connection-error.tsx:299 |
| S-NAV-26 Sign-in screen | Link or sign in when unlinked or linking another server | Full screen, fits a phone (e2e onboarding-link.mobile) | App.tsx (SignInScreen) |
| S-NAV-27 Toasts | Read errors and notices | Offset above the tab bar: `calc(8px + var(--phone-tabs-height, env(safe-area-inset-bottom)))` | App.tsx:21-24 |
| S-NAV-28 App badge | Home-screen badge shows the asking count | Only without the desktop bridge and with `setAppBadge`; used when a push subscription exists on `/sw.js`; cleared on unmount | lib/app-badge.ts |
| S-NAV-29 Notification click | Open the run or workspace from a push | `/?run=..` or `/?page=workspace&id=..`, or posts `aether:open-run`, `aether:open-workspace`, `aether:open-url` | web/public/sw.js (notificationclick) |
| S-NAV-30 Shared prompt | Share text to open New session filled in | `?new=1&prompt=` kept in memory, cut at `sharedLimit`, removed from the address, never launched | lib/url-state.ts (takeSharedPrompt), phone-launch e2e |
| S-NAV-31 Safe areas and keyboard | Content stays clear of status bar and keyboard | `pt-[var(--safe-top)]` on Run; `useKeyboardInset`; leave warning while a draft is dirty (`useLeaveWarning`) | app-shell.tsx:34, 53; App.tsx |
| S-NAV-32 Hover details off | n/a | Run hover-details box disabled on a phone | components/shell/run-details.tsx:56 |

Loading and error: first read shows the connection error screen (S-NAV-25) with the raw error; later drops show the stale banner with saved state.

## 3. Needs you (the phone's home)

Purpose: answer what agents are waiting on without opening each session.

How reached: empty address, the Needs you tab, a notification.

Entry route: `routes/needs-you/index.tsx`. Tabs Waiting and Past questions (when `question.history`). The feed runs from the shell on a phone (`app-shell.tsx:59`).

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-NEEDS-01 Waiting list | See every waiting item with title, time, reason, clamped detail | Page title is screen-reader only | routes/needs-you/index.tsx |
| S-NEEDS-02 Open session | Tap the title to open the run | Navigates to `run` | routes/needs-you/index.tsx (AttentionCard) |
| S-NEEDS-03 Permission, quick answer | Yes or No on a permission that has allow and deny | Stacked buttons; Review in session; Always allow choices; lock and "Read again" after a failed always-answer | routes/needs-you/index.tsx (ToolDecision, AlwaysAllowChoices) |
| S-NEEDS-04 Permission, Deny and Review | Deny, or Review (opens the run Chat with the request) | Used when the quick answer is not safe, such as sudo or a full preview | same; components/decision-buttons.tsx |
| S-NEEDS-05 Question options | Tap an option or fill form fields | Same as desktop | routes/needs-you/index.tsx (FormFields) |
| S-NEEDS-06 Reply | Reply to room-question or needs-input in a textarea (placeholder "Reply to the agent…", rows 2); Cancel, Send | Kept in view above the keyboard (`visualViewport`); Cmd/Ctrl+Enter sends; idempotency key reused on retry | same |
| S-NEEDS-07 Resume or Open | Resume a conversation (goes to Terminal) or Open | Refused or stalled shows Open | same (ConversationAction, OpenOrResume) |
| S-NEEDS-08 Controlled elsewhere | Read "X controls this session, so the request is theirs to answer." | Same as desktop | same |
| S-NEEDS-09 Ask card | Answer by option (the pick is primary), "Answer in words" (placeholder "Your answer…"), Dismiss for an ended session, "Launch a follow-up", "Send a different answer", Open session | Facts: pick and reason, default and deadline, blocking or fyi, in person, ended | routes/needs-you/ask-card.tsx |
| S-NEEDS-10 Went ahead on default | Review asks the agent already took its default on | Section "Went ahead on their default · n" | ask-card.tsx |
| S-NEEDS-11 Finished: review | Review finished results; Resume | Section "Finished: review the result · n" | routes/needs-you/index.tsx (FinishedItem) |
| S-NEEDS-12 Approvals | Review merge proposals | Review calls `reopen('sign-ins')` | routes/needs-you/merge-card.tsx |
| S-NEEDS-13 Past questions | Read answered questions, Load more | Own tab | routes/needs-you/history.tsx |
| S-NEEDS-14 Saved needs | See the last snapshot when the connection dropped | "Saved before the connection dropped. Reconnect to answer." | routes/needs-you/index.tsx (SavedNeeds) |
| S-NEEDS-15 Edge notice | See an edge problem; Retry for super admins | Callout | same (EdgeNoticeCard) |
| S-NEEDS-16 Sysbox nudge | Read a one-time nudge | Same as desktop | same |

States: loading is a skeleton. Empty is "Nothing needs you" with "See past questions". Errors: "Could not read what needs you" with Retry; a proposals read error; history says "This server does not keep past questions" or shows its error with Retry; empty history "No past questions yet". A decided request shows "Answered".

## 4. Sessions, Overview, Home board, Lanes

### Sessions (phone only)

Purpose: the session list, grouped by what needs attention.

How reached: Sessions tab. The route redirects to Home when not on a phone (`routes/sessions.tsx`).

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-SESS-01 List mode | Scan groups; tap a row to open | Groups collapse with a count badge; Finished has "Show older (n)"; a review group shows 3 rows and "n more" | components/shell/sidebar-runs.tsx:231-279 |
| S-SESS-02 Lanes mode | Switch to the lanes timeline | List and Lanes RadioPills live in the top bar | routes/sessions.tsx:40-49 |
| S-SESS-03 Owner filter | Show one person's sessions | Select "Session owner". Needs you ignores it | components/owner-filter.tsx |
| S-SESS-04 Owner hidden line | See "No sessions of X here. Show everyone" | Same as desktop | sidebar-runs.tsx:196 |
| S-SESS-05 Row | See status dot, owner colour, workspace prefix, title, protected lock, relative time, child count, agent glyph, up to 3 avatars | The aria-label reads state, warnings, "Not opened yet", whose session, who controls, who watches | sidebar-runs.tsx:441-456 |
| S-SESS-06 Row action | Resume, or Answer (opens Chat with the composer focused) | Open-to-the-side is `!coarse && !mobile` only | sidebar-runs.tsx (hoverAction, `beside`) |
| S-SESS-07 Subsession families | Expand and collapse children; "n finished", Hide finished, Show older | Chevron toggle | sidebar-runs.tsx:319-338, 508-531 |
| S-SESS-08 Merge proposals row | Open merge proposals waiting | `reopen('sign-ins')` | sidebar-runs.tsx:345-355 |
| S-SESS-09 Waiting launches | See launches waiting for capacity | List above the runs | components/waiting-launch.tsx |
| S-SESS-10 Row menu | Not available | Right-click menu is off on a phone (`onContextMenu={mobile ? undefined : ...}`); run actions come from the Run header More | sidebar-runs.tsx:475 |

States: "No sessions yet."; "Cannot reach the server. Retrying." or the real error; skeleton while loading.

### Overview (All workspaces)

Reached: workspace switcher "All workspaces", palette. `routes/overview.tsx`.

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-OVR-01 Run list across workspaces | Open a session; badge "n sessions" | Subsession toggle "Hide/Show n subsessions"; status chip; "Show older (n)" | routes/overview.tsx, components/run-list.tsx |
| S-OVR-02 Waiting launches | See and open waiting launches | Same as desktop | routes/overview.tsx |

Empty: "No sessions yet."

### Home (board)

Reached: More, Home. `routes/board/index.tsx` (route `board`, labelled Home).

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-BOARD-01 Layouts | Switch Board, List, Map, Lanes | List tab hidden unless the pane is 648px wide; on a phone Board shows the list layout | routes/board/index.tsx:72-73, 161-166 |
| S-BOARD-02 Groups | Read Needs you (with merges), Working, Finished; collapse Finished | Review group in list only | routes/board/index.tsx |
| S-BOARD-03 Finished menu | "Archive finished sessions…", Show older (n), Archived (n), Back to Finished | Palette dialog `clear-done` | routes/board/index.tsx (FinishedMenu, FinishedFooter) |
| S-BOARD-04 Owner filter | Filter by owner | Name hidden: `max-md:[&_[data-slot=owner-name]]:sr-only` | routes/board/index.tsx:167 |
| S-BOARD-05 Run card | Open run, read description, state and time, workspace, agent, child counts, owner avatar, diff totals or "Diff not current" | Card action button visible on coarse pointers (`coarse:flex`) | routes/board/run-card.tsx |
| S-BOARD-06 Card actions | Resume, inline reply popover | Same as desktop | run-card.tsx (ResumeButton, ReplyComposer) |
| S-BOARD-07 Card meta slot | See Syncing badge (opens the settings mirror section) and conflict warning | Entry point only | run-card.tsx (`card:meta`) |
| S-BOARD-08 Map layout | Pan a run map | Larger coarse metrics (+20px) | routes/board/run-map.tsx |
| S-BOARD-09 Empty board | New session button | Secondary variant on a phone | routes/board/empty-board.tsx:117 |
| S-BOARD-10 Merge proposals | Review proposals on map and lanes layouts | Region | routes/board/index.tsx |

Error: "Cannot reach the server" callout.

### Lanes

`routes/board/lanes/board-lanes.tsx`, phone query `(max-width: 767px)`.

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-LANE-01 Window control | Pick a time window | Radiogroup in a compact header; "Sessions n" heading is screen-reader only | board-lanes.tsx |
| S-LANE-02 Filters popover | Workspace scope, group by status or owner, Archived switch with count, Show finished, edge kinds (Agent messages, Overlaps), Reset | `PhoneFilters` popover replaces the desktop toolbar | board-lanes.tsx (PhoneFilters) |
| S-LANE-03 Now | Jump to now when not following | Button | board-lanes.tsx |
| S-LANE-04 Show more history | Load older; Retry the "Session history" callout | Loading state | board-lanes.tsx |
| S-LANE-05 Lane tap | Popover with Resume, Open session, reply; family and edge popovers | Label width 112-160 on a phone; lane 44, bar 32, section 44, sub 36 (`coarseMetrics`) | board-lanes.tsx |
| S-LANE-06 Widen lane | "Show n", Retry on a lane | Same as desktop | board-lanes.tsx |

### Activity

Reached: More, Activity (route `timeline`). `routes/activity/index.tsx`.

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-ACT-01 Event feed | Read events; open the session from a row | Region "Activity feed"; row grid tweaks at `max-sm` | routes/activity/index.tsx, components/feed-entry.tsx |
| S-ACT-02 Filter | Workspace, event types, Session, Member; Clear filters | Popover `min(320px, 100vw-16px)`; count badge | routes/activity/filter.tsx |
| S-ACT-03 More options | "Raw events" checkbox | Not in messages mode; subtitle "n entries" hidden on phone | routes/activity/index.tsx |
| S-ACT-04 Agent messages mode | Search ("Search agent messages"), Show all, thread filter, Sender and Recipient filters | Same as desktop | routes/activity/index.tsx (MessageHistory) |
| S-ACT-05 Load older | Page back through events | Button | routes/activity/index.tsx |

States: skeleton; "Nothing here yet"; "No agent messages yet" or "No messages match"; error callout with Retry.

## 5. Run screen

Purpose: work inside one session.

How reached: a Sessions row, a board card, a Needs you title, a notification, `?run=<id>`.

Frame: `RunRoute` is a `TileArea` with a single frame; on a phone tiles, dock, drag and side-by-side are off (`components/shell/tile-area.tsx` `phone = useIsMobile()`; `store/tiles.ts` `ctx.phone`; `routes/run/index.tsx`). Opening a panel view replaces the tab in place. Context menu on right-click is off (`routes/run/index.tsx:475`).

### Header

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-RUN-01 Back | Return to the previous page, else Sessions | Steps back past the session's pushed entries | routes/run/phone-header.tsx:40-45, 47-138 |
| S-RUN-02 Title and state | Read run label, protected lock, status dot, state, auto-allow label, agent, mode, Linear issue | `PhoneRunHeader` | phone-header.tsx |
| S-RUN-03 Primary and beside actions | One filled primary action (for example Resume) and a secondary beside it | Secondary variant when a request is asking in Chat | phone-header.tsx |
| S-RUN-04 Tabs | Chat, Terminal, Changes; Changes shows "not current" and +N -N | Totals hidden under 400px (`max-[399px]`); Standard sessions lead with Terminal | phone-header.tsx:29-31 |
| S-RUN-05 PR row | See PR status on the Changes tab | Hidden while the keyboard is up | phone-header.tsx |
| S-RUN-06 Keyboard fold | More space while typing | Header folds to 44px, tabs become screen-reader only, primary, beside, account and PR hide (`useKeyboardFold`: coarse and a focused textarea) | phone-header.tsx |
| S-RUN-07 More menu | Views not shown as tabs (Trace, Files, Browser), Session details, Session tree, Side questions (dot "new answer"), Search…, Assistant, then run commands | Compact `RunActions`; closing verbs last | components/run-actions.tsx, phone-header.tsx |
| S-RUN-08 Extra More items | Leave a comment…, switch mode, switch subscription, open in editor, Allow/Turn off subsessions, Release control, Captures…, Raw events…, Copy session ID | Listed in More only | routes/run/header.tsx:530-540, child-runs.tsx:196-217 |
| S-RUN-09 Run commands | Resume (with parent or on its own), Pause, Send a message…, Forward a port…, Watch…, Review, Mark complete, Not yet, Review later, Free sandbox…, Close session…, Kill, Delete, Discard kept checkout…, Restore, Archive, Protect or Unprotect, Pull branch, Export session, Ask the assistant to fix or explain | "Send a message…" hidden from this menu because the composer replaces it; Export hidden in the Android shell (`androidShell()`); hand-off to another agent in "Hand off…" dialog | lib/commands.ts:251, 275-640 |
| S-RUN-10 Stale actions | See "Reconnect to act" | Disabled | components/run-actions.tsx |
| S-RUN-11 Close dialog | Cancel, Close as abandoned, Close as merged, after reading "What closing affects" (pull request, unmerged work, messages, awaited, subsessions, protected) | Buttons stack in a column; disabled "Checking…" until the check returns; warnings scroll in `max-h-[min(50dvh,24rem)]` | components/palette/close-dialog.tsx, components/close-warnings.tsx |
| S-RUN-12 Lineage and callouts | Read "Session lineage" breadcrumb (Detached badge), wait line, reason warning, unpublished branches, New conversation | Rendered by the mobile header branch | routes/run/header.tsx:551-576 |
| S-RUN-13 Account line | See account and per-use badge | Hidden with the keyboard up | phone-header.tsx |

### Chat (view `session`)

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-RUN-20 Transcript | Read messages, thoughts, tool steps, plans, narration, subagent groups, live activity | `role=log` "Chat", virtualised, follows the end (pinned) | routes/run/session-view.tsx, store/session-rows.ts |
| S-RUN-21 Older history | Load earlier | Enhanced loads within 3 viewports ("Loading earlier…"); the legacy log has a "Show older messages" button | session-view.tsx |
| S-RUN-22 User messages | See author, via-mark, delivery status, countdown; "Deliver now" or "Take back" own queued messages; copy | Same as desktop | routes/run/session-rows.tsx:351-410 |
| S-RUN-23 Steer others | Approve or Deny another member's steering message; "Take control to decide" | Same as desktop | session-rows.tsx (SteerDecision) |
| S-RUN-24 Assistant replies | Read markdown, copy reply | Same as desktop | session-rows.tsx |
| S-RUN-25 Terminal note | "Live detail is in the Terminal" with Open terminal | Same as desktop | session-rows.tsx |
| S-RUN-26 Agent mail | Read agent messages (Participants, delivery word, Show more/less, Full report region, Copy full report, Thread, Retry) | Report region `max-sm:max-h-none` | components/messages/message-row.tsx |
| S-RUN-27 Welcome | See mark, workspace, agent and mode, branch, owner, created | Shown when empty | session-view.tsx (SessionWelcome) |
| S-RUN-28 Callouts | Stall (stop turn or open trace), sleep, failure, finish box (Review now, Mark complete, Not yet, Review later, Pull branch, Restore, Archive) | Same as desktop | routes/run/finish-box.tsx, session-view.tsx |
| S-RUN-29 Bars | Expand Changes, Agents, Plan bars | List max-h 30dvh on max-md | session-view.tsx |
| S-RUN-30 Notes strip | Read notes | The NotesRail is wide-only; a phone gets the strip | session-view.tsx (`notesRailMinWidth`) |
| S-RUN-31 Images in messages | Open an image, pinch zoom, swipe a gallery, "Open X full size" | Touch handlers; Esc hint hidden on coarse | components/messages/message-images.tsx:204-219, 257 |
| S-RUN-32 Image drop | Drop overlay | Present; touch path is the attach button | session-view.tsx |

States: LoadingChat skeleton; callouts with Retry for "The conversation history could not be read", "Earlier items could not be read", "Messages could not be read"; "Earlier Enhanced history has expired…".

### Composer

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-RUN-40 Message box | Write to the agent | aria-label "Message the agent"; max height 7.5rem on max-md; Enter inserts a newline on coarse pointers, send is the pill | routes/run/composer.tsx |
| S-RUN-41 Send pills | Send, Steer, Queue, Interrupt, Stop waiting, Resume, Resume and send, Ask | Interrupt is secondary on mobile | composer.tsx:113-122 |
| S-RUN-42 Attach | Attach files and images | Coarse opens the native picker directly; elsewhere a popover with a drop zone. Chips, "Retry upload", "This agent does not support image prompts.", error callout with Dismiss | composer.tsx (AttachButton) |
| S-RUN-43 Template insert | Pick a template to insert (never sends) | Dialog `h-[min(36rem,85dvh)]` on a phone | composer.tsx (TemplateInsert) |
| S-RUN-44 Option pills | Change agent config options | Same as desktop | composer.tsx (OptionPills) |
| S-RUN-45 Context window | See usage and compact | Same as desktop | composer.tsx (ContextWindow) |
| S-RUN-46 Slash and @ menus | `/` commands (including `/btw`), `@` files | Items `coarse:h-11` | routes/run/composer-menus.tsx |
| S-RUN-47 Dictation | See section 8 | | composer.tsx:816 |
| S-RUN-48 Typing indicator and draft failure | See others typing; see a failed draft | Same as desktop | composer.tsx |
| S-RUN-49 Closed gate | Interrupt from a closed state | | composer.tsx (Closed) |
| S-RUN-50 Docked composer | Not available | Needs `tile`; `useHeaderActions` docked is `!useIsMobile()` | routes/run/index.tsx |

### Requests, side questions, details, subagents, captures

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-RUN-60 Request dock | Answer permissions and questions above the composer; page with Previous/Next "n of m" | `max-md:max-h-[70dvh]`; note "The request you opened from Needs you is no longer waiting." | routes/run/request-dock.tsx |
| S-RUN-61 Request card | Choose "Just once", "Agent's own rule", or buttons; fill form fields; Always allow choices; "Take control to answer" | More than 2 choices stack vertically on coarse (`max-md:coarse:flex-col`) | routes/run/session-requests.tsx |
| S-RUN-62 Side questions | Ask `/btw`; read answers | Bottom sheet on a phone; also from More | routes/run/side-questions.tsx:193-264 |
| S-RUN-63 Details sheet | Needs you cards, waits (Details, Cancel), branches and PRs (Open changes, Copy branch), subsessions (Open), agent messages, notes (add, complete, delete), context, facts (owner, account, login, agent, permission prompts, Linear, created, changed, In control, Watching, sandbox, archived) | Bottom sheet `variant="bottom"`; the PR "Checks" button is `!coarse` only; mobile resume fallback line | routes/run/details.tsx:648, routes/run/index.tsx:636-661 |
| S-RUN-64 Session tree | See the workflow tree | Bottom sheet `max-h-[85dvh]`; "Hide the session tree" | routes/run/index.tsx (WorkflowPanel) |
| S-RUN-65 Subagent inspector | Walk a subagent path, Previous, Next, Close, "Load earlier history" | Bottom sheet `h-[calc(85dvh-var(--keyboard-inset))]` | routes/run/index.tsx, subagent-inspector |
| S-RUN-66 Captures | Read packets, Summary, Patch, Transcript; retain | Full-width sheet in a short phone | routes/run/index.tsx (CapturesDialog) |
| S-RUN-67 Raw events | Read raw events; Load older | Dialog | routes/run/index.tsx |
| S-RUN-68 Child runs | Allow or turn off subsessions; Open or Open Machines; usage | Menu item and Details section | child-runs.tsx:196-217 |

### Multiplayer on Run

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-MULTI-01 Controls strip | See who watches, who controls; Take control, Request control, Release, Cancel request; open the Multiplayer section of Details | Strip shown for ACP sessions, on chat-like views, when shared and the keyboard is down; label sr-only below 30rem, names below 34rem | routes/run/multiplayer-controls.tsx:138-211, routes/run/index.tsx:449 |
| S-MULTI-02 Takeover decision | Accept or Deny a takeover (with a timer) | Dialog; "Accept to hand over control, or Deny to keep it" | multiplayer-controls.tsx (useTakeoverParty) |
| S-MULTI-03 States | "You control", "X controls", "Nobody controls", "Control unknown", "Asking X for control", "View only", "Presence unavailable: …", "(last known)" | | multiplayer-controls.tsx |
| S-MULTI-04 Protected | See the shield and the lock in the header | Header lock label is longer than the list mark | phone-header.tsx, components/protected-mark |

## 6. Terminal, Changes, Files, Browser, Trace

### Terminal

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-TERM-01 Terminal view | Watch and type into the agent PTY | On a phone the view follows the PTY and keeps control in the toolbar (`watching = !phoneScreen && mirror`) | routes/run/terminal-view.tsx:168 |
| S-TERM-02 Key bar | Ctrl and Alt (tap once, second tap within 400 ms locks), Esc, Tab, arrows, Enter | Shown when `coarse && writable && keys && !readingSurface`; arrows follow DECCKM | components/terminal-keys.tsx:413, terminal-modifiers.ts |
| S-TERM-03 More keys | `| ~ / \ - _ \` ^`, Ctrl+C, Home, End, PgUp, PgDn, Del, F1 to F12, Show/Hide keyboard | Popover "More keys" | terminal-keys.tsx |
| S-TERM-04 Text size | Smaller, Larger, Fit to width | In the key bar and the Terminal tools menu; label "Text size X px, fitted to width"; stored as `terminalFontSize`, `terminalFitWidth` | terminal-keys.tsx, components/terminal-pane.tsx |
| S-TERM-05 Pan | Drag to pan the screen and scroll history | 6px threshold; at the top of the normal buffer history takes the drag | components/terminal-pan.ts |
| S-TERM-06 Terminal tools | Find (Previous, Next, Close), Copy selection, Copy screen, Paste, Upload image…, Captures… | Icon menu "Terminal tools" on `phoneScreen` | routes/run/terminal-view.tsx |
| S-TERM-07 Shell tabs | Switch Agent, shells, New shell, Show hidden | A dropdown "Terminal: label" on a phone; a tablist with Close on desktop | routes/run/shells.tsx |
| S-TERM-08 Shell actions | Take or Release control (confirm), Take a screenshot, Hide, Stop shell, Close an ended shell | "X controls" toolbar text hidden; shown as a notice line | routes/run/shell-terminal.tsx |
| S-TERM-09 Open shell | Start a shell for an Enhanced session | "No agent terminal" EmptyState with Open shell (phone only) | terminal-view.tsx |
| S-TERM-10 Running shell | First view shows a member-started shell; never starts one | Failure shows Retry | terminal-view.tsx (`useRunningShellOnPhone`) |
| S-TERM-11 Read-only notices | "You can watch this session but not type in it.", "Closing · read-only", "Sandbox removed · read-only", "Sandbox starting", "Freeing the sandbox", "No sandbox" | "Nobody controls" becomes "No one" under 400px | terminal-view.tsx |
| S-TERM-12 History | Read "Restoring terminal history"; "Saved terminal view unavailable"; scrollback | Spinners: "Starting the session's sandbox", "Loading the latest state" | components/terminal/history.tsx |

### Changes (routes/diff)

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-DIFF-01 File list | Jump to a file | Count menu on a phone; the always-visible list is desktop (`hidden @min-[780px]:block`) | routes/diff/file-list.tsx:64 |
| S-DIFF-02 Compare | Compare against All changes, start, message, commit | Menu with search | routes/diff (CompareMenu) |
| S-DIFF-03 Repo tabs | Switch repo | Segmented "Repos" | routes/diff (RepoTabs) |
| S-DIFF-04 Git flow | Review changes, Publish… (commit, push, PR), resolve conflicts, Merge methods with confirmation, Pulled branch and Switch to it | Publish dialog `md:max-w-3xl`, so full width on a phone | routes/diff (GitFlow, PublishDialog, Land) |
| S-DIFF-05 Toggles | Wrap lines; Refresh or "New changes · Refresh"; Expand all, Collapse all, Review locally… | Wrap defaults on for coarse when unset | routes/diff |
| S-DIFF-06 Conflicts | Tap conflict chips | Tap list on coarse | routes/diff (ConflictChips) |
| S-DIFF-07 Line comments | Comment on a line; tap another line to make a range on coarse; Edit, Delete | | routes/diff/comment-card.tsx:92 |
| S-DIFF-08 Review bar | Count comments, Discard (confirm), Send to agent, Open the chat, Dismiss | | routes/diff (ReviewBar) |
| S-DIFF-09 Open in Files | Open a file from a diff | `onOpen` | routes/diff |

States: "No changes yet"; callouts: recorded checkout removed, snapshot history, "Diff not current since …", files left out, load error, truncated diff; outdated comments; virtualised list.

### Files

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-FILES-01 Pane | Browse or edit | Tree OR editor (`narrow = mobile || ...`); "Back to <file>"; Go to file; Files and Search tabs | routes/files/pane.tsx |
| S-FILES-02 Toolbar | Upload, New file, New folder, Refresh, selection count, Clear | Upload goes straight to the native picker; Download and Collapse all are `!coarse` | routes/files/explorer-toolbar.tsx:93, 108 |
| S-FILES-03 Entry menu | Open, Download, New file, New folder, Upload files…, Download as zip, Rename, Move to…, Copy path, Delete | "Upload folder…" is `!coarse`; drag is off on coarse | routes/files/explorer.tsx:214 |
| S-FILES-04 Editor | Tabs, unsaved dot, Save, Read-only badge, Word wrap, Find and replace, Changes view | `text-menu` skipped on coarse | routes/files/editor.tsx, text-menu.tsx:82 |
| S-FILES-05 Disk conflict | Keep, Reload, Discard mine; discard-edits dialog | | editor.tsx |
| S-FILES-06 Viewers | Image, markdown, notebook, csv, bytes | | routes/files |
| S-FILES-07 Search and transfers | Search files; see upload and download status | | routes/files (FileSearch, TransferStatus) |

### Browser

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-BRW-01 Toolbar | Back, Forward, Reload, address bar with ports, ports control | `compact = width < 480` moves Forward into More | routes/browser/index.tsx |
| S-BRW-02 Keyboard button | Show the keyboard | `hidden coarse:inline-flex`; hidden while annotating on a tight layout | routes/browser/index.tsx |
| S-BRW-03 Annotate | Annotate and comment | `tight = compact && coarse` puts it in More | routes/browser/index.tsx |
| S-BRW-04 Console and network | Read logs, unseen dot | Compact puts them in More | routes/browser/index.tsx |
| S-BRW-05 Viewport | Pick presets including Phone 390x844 | Compact puts it in More | routes/browser/viewport.ts |
| S-BRW-06 Browser actions | New page, Screenshot, Release control, Close page…, Reset browser… (confirm) | | routes/browser/index.tsx |
| S-BRW-07 Driving | See "You are driving"; Take over from another driver | | routes/browser/index.tsx |

States: "Browser unavailable", "Checking the browser", "Starting browser", open-a-page ports, Reset browser… on bad status.

### Trace

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-TRACE-01 Trace view | Read spans; stats strip; show the next failure; Jump to now; Whole run; Trace actions; Load earlier | Reached from More | routes/run/trace-view.tsx |
| S-TRACE-02 Span details | Read one span | Bottom Dialog instead of a popover on a phone | trace-view.tsx:390-396 |

State: "Status history not read" callout.

## 7. Launch (summary level)

Purpose: start a session. Details are in 03-phone-screens-rest.md.

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-LAUNCH-01 New session sheet | Write a task, pick repository and agent, launch | Bottom-sheet Dialog "New session", `max-h min(85dvh, 100dvh - keyboard inset - safe-top)`, landscape layout | components/launch/phone-launch.tsx |
| S-LAUNCH-02 Defaults from last session | Reuse the last repository and agent | Phone only; notes "Repository from your last session." and "Same repository and agent as your last session." | components/launch/launch-dialog.tsx:73, 824 |
| S-LAUNCH-03 More options | Mode, account, agent options, permissions, prompts, child runs, extra repos, limits, branch | Collapsible | phone-launch.tsx |
| S-LAUNCH-04 Draft | Close keeps a draft; reopen with Delete draft | Closed drafts listed inside the sheet | phone-launch.tsx, palette/dialogs.tsx |
| S-LAUNCH-05 No workspace | "No workspace" callout with Add a workspace | | phone-launch.tsx |
| S-LAUNCH-06 Quick launch | "Launch again: harness, mode" split button | Desktop sidebar only | components/shell/new-run-button.tsx |
| S-LAUNCH-07 Waiting launch page | Cancel launch, New session; see "Gives up in …", attempts, last refusal | Back goes to Sessions on a phone, Home elsewhere | components/waiting-launch.tsx |
| S-LAUNCH-08 Missing session | See "Session unavailable" with the real error, "Session not found", or a loading state with "Back to sessions" (phone only) | Error and not-found buttons say "Back to board" (not phone-aware) | components/missing-run.tsx |

## 8. Assistant on a phone

Purpose: ask Cloudfield in plain language; it acts with the member's permissions.

How reached: the Assistant tab (toggles `assistantOpen`), Run More "Assistant", palette "Ask Cloudfield" or "Ask about this page", notification `?assistant&card=<id>`. Offered only when the member can launch and `assistant.status` exists (`useAssistantAllowed`), and the Use the Assistant switch is on (`useAssistantAvailable`, `components/assistant/button.tsx:19-30`). On a phone the desktop `AssistantButton` is not mounted ("A phone has its Assistant tab instead", button.tsx:32).

Presentation: full-width right-side Dialog (`variant="side" side="right"`, `w-full rounded-none border-l-0`, id `assistant`) (`components/assistant/panel.tsx:456-475`). Only the textarea takes focus on open; focus is not returned to the trigger on close (`panel.tsx:412`). Docking, floating and resizing are desktop only.

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-ASSIST-01 Header | Read state (Waiting for you, Needs setup, Ready, Installing, Starting, Generating…, Failed); Close assistant | Header `h-14` on a Run route | panel.tsx |
| S-ASSIST-02 Action history | Open "Actions in this conversation" popover | Same as desktop | action-history.tsx:68-106 |
| S-ASSIST-03 Temporary chat | Toggle a chat the server forgets; banner while on | Shown when `status.temporary` is defined | temporary.tsx:10-43 |
| S-ASSIST-04 New conversation | Reset after a confirm "Start a new conversation?" | | panel.tsx (`api.assistantReset`) |
| S-ASSIST-05 Transcript | Read the conversation | `role=log` "Assistant conversation" | transcript.tsx:153 |
| S-ASSIST-06 Empty conversation | Tap a suggested prompt (up to 4, page-aware) to fill the draft | Section "Suggestions" | states.tsx:146-171 |
| S-ASSIST-07 Composer | Write and Send or Queue; Stop a running turn | aria-label "Message the assistant", placeholder "Ask Cloudfield" or "Queue a prompt for after this turn"; max height 6.5rem on max-md; Enter does not send on coarse; pasted images refused: "The Assistant takes text only. Paste images into a session's message box." | composer.tsx:37-183 |
| S-ASSIST-08 Prompt origin | Prompts from the Android shell are tagged `phone` | `door()` | composer.tsx:32-34, labels.ts:10-25 |
| S-ASSIST-09 Context chips | See what is sent with the next message; remove a chip; "Inspect what is shared" popover (Sent with the next message, Raw JSON) | Remove target enlarged on coarse | context-chips.tsx:76-188 |
| S-ASSIST-10 Action card | Read the call summary, state, facts; open the target (link); Retry on failed, declined, expired, unfinished; Details (input, error, result) | Approval state shows one line "... below" | action-card.tsx:135-244 |
| S-ASSIST-11 Reads line | Expand grouped reads | `coarse:min-h-11` | action-card.tsx:244-285 |
| S-ASSIST-12 Confirmation card | Decline or Approve a launch, message, stop or environment save; read "What starts" and Details | Label "Approve this action? ..." | cards.tsx:133-237 |
| S-ASSIST-13 Always approve | Let one kind skip its card; confirm turning auto-approve on | Card shows whole title and rows inside the screen (e2e) | cards.tsx, approval-choice.tsx:64 |
| S-ASSIST-14 Queued prompts | Remove or Dismiss queued or unsent prompts | `Queued:` or `Not sent:` group | cards.tsx:86-129 |
| S-ASSIST-15 Request card | Answer a session request the assistant raised | In the composer dock | cards.tsx:48 (AssistantRequestCard) |
| S-ASSIST-16 Notified card | Land on the card named by `?card=`, outlined and focused ("From your notification: …") | | panel.tsx |
| S-ASSIST-17 Approval choice | Choose "Ask before acting" (recommended) or "Act without asking" | One-time callout, `max-h-[40dvh]` | approval-choice.tsx:18-61 |
| S-ASSIST-18 Auto-approve suggestion | "Turn on auto-approval", "Not now", "Don't suggest again" | `max-h-[40dvh]` | suggestion.tsx:48-109 |
| S-ASSIST-19 Auto-approve line | Read "Acts without asking…"; Change in Settings (closes the sheet, opens the section `auto-approve`) | Settings link closes the modal | suggestion.tsx:13, panel.tsx |
| S-ASSIST-20 Preferences | See used preferences; Undo a saved one | | preference-notice.tsx:52-109 |
| S-ASSIST-21 Setup | Sign in to an agent for the assistant; Ready or Not ready; sign-in terminal with link, Paste code, Send another code, Show terminal | Terminal `h-[min(32rem,70dvh)]`; first sign-in starts on its own once | states.tsx:48-117, sign-in.tsx:36-341 |
| S-ASSIST-22 Account check | Read whether the assistant uses the same account as your sessions | Information only | account-check.tsx:11-62 |
| S-ASSIST-23 Failure | Retry after "The assistant stopped" | | states.tsx:119-144 |
| S-ASSIST-24 Connection and errors | See Connecting…, Reconnecting…, Offline. Retrying…; "The assistant could not be reached" with Retry; refused stream; expired history | | panel.tsx |
| S-ASSIST-25 Dock height | Keep room for rows | `max-h-[40dvh]`, 65dvh with no rows | panel.tsx |

## 9. Dictation on a phone

Offered only when `server.info.features` includes `dictation` and the gateway has `dictation.transcribe`; live streaming needs `dictation.live` and `dictation.stream` (`components/dictation/dictation-button.tsx:17-27`). The button is used in the Run composer (`routes/run/composer.tsx`), the Assistant composer (`assistant/composer.tsx:171`) and the launch fields (`components/launch/run-fields.tsx`).

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-DICT-01 Mic button | Tap to start and stop, or hold 300 ms to talk and release to stop | Pointer capture, context menu and mouse-down suppressed so the soft keyboard stays up | dictation-button.tsx:29, 300-320 |
| S-DICT-02 Recording pill | See meter and clock; stop; Escape cancels; stops at the max length | Pill `coarse:min-w-32` | dictation-button.tsx:322-340 |
| S-DICT-03 Progress | "Starting mic…", "Finishing…", "Transcribing…" | Status live region | dictation-button.tsx:43, 341-350 |
| S-DICT-04 Insert | Words land in place of the selection | Text veil shows the interim text | dictation-button.tsx:45, veil.tsx |
| S-DICT-05 Failure notice | Read the verbatim error above the box; Dismiss | "Microphone: NotAllowedError: ..." with a hint to allow the mic for the site | dictation-notice.tsx, dictation-button.tsx:50-51 |
| S-DICT-06 Disables send | Enter-send and the send pill are off while dictating | | routes/run/composer.tsx, assistant/composer.tsx:175 |

## 10. Ownership and presence marks

| Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|
| S-OWN-01 Owner filter | Everyone, you, or one member | Select "Session owner"; on Home the name is hidden | components/owner-filter.tsx |
| S-OWN-02 Owner mark and avatars | Read owner colour, PeopleStack (3 plus n), board card avatar | | sidebar-runs.tsx:441-456, run-card.tsx |
| S-OWN-03 Protected mark | See a lock with "Protected: only its owner or an admin can steer, message or close it" | List mark; header uses a longer label | components/protected-mark |
| S-OWN-04 Via mark | See "via Assistant" or "(X connector)" on messages | Hidden for agent mail | components/via-mark |
| S-OWN-05 Control in row label | Hear "you control", "X controls", "nobody controls", "X watching" | Screen reader only on a phone | sidebar-runs.tsx:441-456 |

## 11. Phone end-to-end specs (`web/e2e/*.mobile.spec.ts`)

The mobile Playwright project emulates a Pixel 7: touch, 412px viewport (`web/e2e/mobile.ts:1-6`). `shrinkToKeyboardHeight` stands in for a soft keyboard (`mobile.ts`).

- `android-back.mobile.spec.ts`: Android shell takes a page opened from outside home to Needs you without a reload.
- `android-push.mobile.spec.ts`: Android app names a missing push distributor, then turns notifications on.
- `assistant-approval-rules.mobile.spec.ts`: a launch card shows its whole title and rows before Always approve, inside the screen.
- `assistant-journeys.mobile.spec.ts`: Fix this launches a run from the approval card and opens it from the action card.
- `connectors.mobile.spec.ts`: Settings waits for the signed-in identity; Reconnect and Move dialogs stay open (covered in 03-phone-screens-rest.md).
- `dialog-anchor.mobile.spec.ts`: confirm opens as a bottom sheet; launch footer stays on screen with keyboard up; a refusal sits below the form.
- `ended-session.mobile.spec.ts`: server-ended sessions counted and listed; ended session keeps its message box with Resume and one filled button; closed-from-header flow and Retry.
- `files-browser.mobile.spec.ts`: Files opens a second file from the tree swapped for the editor.
- `home-screen.mobile.spec.ts`: phone gets what it needs to install the dashboard; top bar clears the status bar.
- `lanes-finished.mobile.spec.ts`: Filters has a Finished sessions switch; finished lane shows Resume.
- `memory.mobile.spec.ts`: a new note keeps the filter strip scroll (covered in 03-phone-screens-rest.md).
- `onboarding-link.mobile.spec.ts`: sign-in screen fits a phone; repository page stays inside after a Git push (covered in 03-phone-screens-rest.md).
- `phone-launch.mobile.spec.ts`: + New uses the last repository and agent; shared prompt fills without launching; closing keeps a draft.
- `phone-session.mobile.spec.ts`: Enhanced opens on Chat with a pinned composer; a view link wins and Back returns to Needs you; Standard opens on Terminal; Back leaves in one step and tabs return with keyboard down.
- `phone-shell.mobile.spec.ts`: tab bar fits at several widths and Needs you is home; Needs you denies a permission and replies to a question.
- `phone-terminal.mobile.spec.ts`: Enhanced session offers a shell that fits a phone with sticky Ctrl; ended Standard session keeps its screen.
- `reconnect.mobile.spec.ts`: returning phone paints saved state, shows the real error, reconnects.
- `run-evidence.mobile.spec.ts`: captures stay tappable in a short sheet.
- `run-room.mobile.spec.ts`: Run details sheet does not resize the PTY; captures in a full-width sheet; control decisions usable over sheets.
- `run-views.mobile.spec.ts`: phone protects a run from More and reads its changes.
- `session-history.mobile.spec.ts`: Sessions list counts finished sessions and reads older on request.
- `settings.mobile.spec.ts`: settings list and category navigation, search opens a setting (covered in 03-phone-screens-rest.md).
- `shell-drawer.mobile.spec.ts`: Sessions tab opens a run full screen.
- `side-questions.mobile.spec.ts`: `/btw` opens the side answer in a bottom sheet for each harness and mode; More reopens it; setup offered without an Assistant login.
- `sign-in-dialog.mobile.spec.ts`: add a login from a full-height sheet with selectable terminal text (covered in 03-phone-screens-rest.md).
- `sign-in-entries.mobile.spec.ts`: Add a login in the launch sheet comes back with it picked (covered in 03-phone-screens-rest.md).
- `terminal-phone.mobile.spec.ts`: phone types into a desktop-sized agent without resizing it; touch continues into history across a page.
- `toast-clearance.mobile.spec.ts`: a toast clears the tab bar.
- `wait-truth.mobile.spec.ts`: a waiting run says what was last read.
- `watches.mobile.spec.ts`: create, pause, resume, delete a watch and see its notice after reload.

Desktop specs that also touch phone-relevant code and were seen by name only: `dictation.spec.ts`, `terminal-tools.spec.ts`, `keyboard-focus.spec.ts`, `window-sizing.spec.ts`.

## 12. Desktop-only today (hidden or disabled under 768px)

| Item | Code that hides it |
|---|---|
| Tiles, dock, drag, side-by-side runs, panels beside a run | `tile-area.tsx` (`phone` forces maximized; `tile` undefined; `panels: []`), `store/tiles.ts` `ctx.phone` |
| Open to the side from a row | `beside = !coarse && !mobile` in `components/shell/sidebar-runs.tsx` |
| Row right-click menu | `onContextMenu={mobile ? undefined : ...}` sidebar-runs.tsx:475; Run context menu routes/run/index.tsx:475 |
| Desktop sidebar (quick launch, Needs you button, Assistant button, search, owner filter, runs, admin rows) | `components/shell/sidebar.tsx:141-265`; `needs-you-button.tsx` |
| Desktop header navigation, version, logo | `top-bar.tsx:48-71, 76-193` |
| Docked and floating Assistant, resize | `components/assistant/panel.tsx` (`DesktopAside`, `useAssistantDocked`, `useAssistantFloating`) |
| Resume new session draft handle | `components/palette/dialogs.tsx:42-51` (`!phone`) |
| Docked collapsed Run composer | `useHeaderActions` docked is `!useIsMobile()` |
| Notes rail | `notesRailMinWidth` in `session-view.tsx` |
| Always-visible diff file list | `file-list.tsx:64` (`@min-[780px]`) |
| Board List tab | `routes/board/index.tsx` (`fits`, `boardMinWidth` 648) |
| Run hover details box | `components/shell/run-details.tsx:56` |
| Files Download, Collapse all, Upload folder, drag | `explorer-toolbar.tsx:93, 108`; `explorer.tsx:214` |
| Files text menu | `text-menu.tsx:82` |
| PR Checks button in Details | `!coarse` in `details.tsx` |
| Terminal desktop shell-tab strip and Close buttons; "n hidden shells" menu | `routes/run/shells.tsx` |
| Window controls and launch splash | need `desktopBridge()` (`window.aetherDesktop`), `components/shell/window-bar.tsx`, `components/launch-splash.tsx:33-41` |
| Sessions route itself | redirects to Home when not a phone (`routes/sessions.tsx`) |
| Hardware Enter-to-send | off on coarse pointers (Run composer and Assistant composer) |
| Browser keyboard button | shown only on coarse (inverse; `routes/browser/index.tsx`) |

## 13. Rough edges seen in code

- Run tabs on a phone use `replaceRouteKeepingFocus`, so Back skips tab history by design; reopening lands on the tab chosen last (`rememberRunView`).
- `components/missing-run.tsx` says "Back to board" on error and not-found, while the loading state's phone button says "Back to sessions"; the code notes the first is not phone-aware.
- The phone has two separate "More" surfaces: the tab-bar More drawer (navigation) and the Run More menu (actions). Row-level actions are reachable only inside the run.
- The Home page is named Home but its route is `board`; Activity is route `timeline`; the workspace tab maps to `workspaces` through `pageOf`.
- Terminal key bar keys on coarse pointer while fit, pan and text size key on coarse and below 640px, so a coarse 640 to 767px viewport gets the key bar but desktop fit behaviour.
- `useKeyboardOpen` in the terminal is a heuristic (viewport shrink of 120px or more), not a platform signal; the e2e keyboard is a shrunken viewport, and iOS real-keyboard behaviour stays a manual check (`web/e2e/mobile.ts`).
- Keybinding registrations stay on for phones with a hardware keyboard (`sidebar.tsx:78-86`).
- A search for `webmanifest` under `web/` finds no file; the manifest is generated by `web/src/app/manifest.ts:16-43` and the gateway serves `.webmanifest` (`internal/webgate/static.go`). Install details are in 01-mobile-build.md section 3.
- No TODO or FIXME audit was run across the whole tree; none were noted in the files read.
- Dictation, Assistant context and sign-in terminal behaviour on a phone were read from code only; their e2e specs are desktop (`dictation.spec.ts`, `assistant-sign-in.spec.ts`, `assistant-context.spec.ts`).
