# Phone dashboard inventory, non-core half

Research for CLO-212 · main at 9d08a81a1 · 2026-12-14 · read-only; nothing here is built.

Scope: viewport <= 767px (`web/src/lib/breakpoints.ts` `MOBILE_MAX_WIDTH`, `useIsMobile`, `mobileScreen`). Paths are under `web/src/`. Research only; nothing was changed or run. Every row now cites file:line read directly. A claim that turned out wrong was fixed in place and is listed under "Corrections" at the end. Tailwind `sm:` is 640px, so `max-sm:` rules apply only on narrow phones; a 640-767px device still gets the `sm:` layout.

## 0. How the phone reaches these screens

- Phone bar tabs: Needs you (if `attention`), Sessions, New (if `canLaunch`, `components/shell/phone-tab-bar.tsx:136-146`), Assistant (if available, line 147), More (`phone-tab-bar.tsx:16-175`). The bar is hidden on the `run` route and when the touch keyboard is up.
- More opens the Sidebar drawer as a bottom sheet (`components/shell/sidebar.tsx:105-135`, `MoreContent` 268-286). It holds the WorkspaceSwitcher, a nav row for every `surfaces(cap)` entry whose `place !== 'link'`, `UpdateNotice`, and `SidebarFooter`.
- Capability gates for More rows (`lib/surfaces.ts:32-61`): Agents needs `agent.list` (34); Environment needs ws `terminal` (36); Files needs `files.tree` or `home.tree` (38); Memory needs `memory.search` (40); Knowledge needs `knowledge.list` and `cap.knowledgeOn` (42); Templates needs `template.save` (44); Insights needs `insights.get` or `server.disk` (47); Activity (route `timeline`) needs `workspace.timeline` (49); Linear needs `linear.issues` and a connected key (51); Manage workspaces needs `workspace.list` (53); Members needs `member.list` (55); Settings always (57).
- Onboarding is `place: 'link'` (`lib/surfaces.ts:58-59`, offered when the gateway has `link.status` or the member has `member.git` and `agent.list`), so it is not in More. Ways in: Settings > General "Open guide" (`routes/settings/general.tsx:87-93`); the empty board's "Add your repository" (`routes/board/empty-board.tsx:64-69`); an automatic redirect on a first visit to board or Needs you when not yet `onboarded` (`store/sync.ts:355-370`); a redirect when the gateway has no linked server (`store/sync.ts:1236-1244`); a handed link (`lib/url-state.ts:79,254`). "Link another server" (footer, Settings > This computer, the connection error page) does not open the wizard: it opens the full-window sign-in screen (`App.tsx:48,160`, section R-ONB-05).
- Home: the empty address on a phone opens Needs you (`lib/url-state.ts:73`, `addressedRoute`), and the board then needs the explicit name `page=board` (line 32). `navigate('board')` is not redirected, so More > Home and palette "Open Home" render the board on a phone.
- Top bar on phone: `PhoneToolbar` (`components/shell/top-bar.tsx:198-221`): title, List/Lanes switch on sessions (213), Search button (214, opens the command palette), connection line (218).
- Default dialogs render as bottom sheets at `max-md` (`components/ui/dialog.tsx:31-34`, `bottomSheet` 25); sticky footers have `max-md` variants (line 89).
- A server-hosted dashboard on a phone has no local verbs: `hasLocal(verb)` is true only for local gateways and the Android app (`lib/capability.ts`; `androidGateway` ~line 43 is `link.status` present and `link.repo` absent).

## R-NAV. More drawer and footer menu

Purpose: reach every non-tab surface and account-level actions.
How reached: tab bar > More.

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-NAV-01 | Workspace switcher | Pick the current workspace (with needs-you counts), All workspaces (route `overview`), Manage workspaces, Workspace settings | Inside the More sheet with per-workspace counts from the server (`needsYou` prop) | `components/shell/workspace-switcher.tsx:21,57,82,87,90`; `components/shell/sidebar.tsx:272-274` |
| R-NAV-02 | Surface rows | Open Home, Agents, Environment, Files, Memory, Knowledge, Templates, Insights, Activity, Linear, Manage workspaces, Members, Settings | Each row hidden when its capability is missing | `components/shell/sidebar.tsx:268-300`, `lib/surfaces.ts:32-61` |
| R-NAV-03 | Update notice | Shows update text; "Update" link opens the Update center | Rendered in More | `components/shell/sidebar.tsx:281`, `components/shell/sidebar-footer.tsx:36-53` |
| R-NAV-04 | Footer menu: Profile | Opens ProfileDialog (R-MBR-07) | Only when `self` is known; same as desktop | `components/shell/sidebar-footer.tsx:112-117` |
| R-NAV-05 | Footer menu: Keyboard shortcuts | Opens the shortcut table (no keyboard on a phone; still listed) | same as desktop | `components/shell/sidebar-footer.tsx:118-121`, `components/shortcuts/index.tsx:153-176` |
| R-NAV-06 | Footer menu: Theme | Dark/Light/System | Inline radio group on phone, submenu on desktop | `components/shell/sidebar-footer.tsx:122-132` |
| R-NAV-07 | Footer menu: Check for updates | Runs `useCheckForUpdates` and opens the Update center | same as desktop | `components/shell/sidebar-footer.tsx:133-136`, `components/update-banner.tsx:69` |
| R-NAV-08 | Footer menu: Switch server | Switch between saved servers | Only with capability `link.switch` and at least one saved server | `components/shell/sidebar-footer.tsx:137-145` |
| R-NAV-09 | Footer menu: Link another server | Opens the sign-in screen (R-ONB-05) | Needs `link.switch`, a saved server and `edge.link`. Also reachable from Settings > This computer (`routes/settings/this-computer.tsx:95-101`) and the connection error page (`components/connection-error.tsx:390`) | `components/shell/sidebar-footer.tsx:146-151` |
| R-NAV-10 | Team summary | "N online, $X spent, budget state" line | At the bottom of the footer menu, not in More itself; hidden when there is nothing to show | `routes/team/budget.tsx:9-35`, `components/shell/sidebar-footer.tsx:154` |

## R-PAL. Command palette (top-bar Search)

Purpose: search and run any command. How reached: top-bar Search button on phone (`components/shell/top-bar.tsx:214`).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-PAL-01 | Navigate commands | Open Home, Open all workspaces, Connect ChatGPT or Claude, Ask Cloudfield, Ask about this page, theme dark/light/system, go to any surface | Same list as desktop. Each also has a tab or More route except Open all workspaces, theme commands and Ask about this page | `components/palette/palette.tsx:231-243`, `lib/commands.ts:672-757` |
| R-PAL-02 | New session | "New session..." opens the launch sheet | same; the New tab does the same (`phone-tab-bar.tsx:143`) | `lib/commands.ts:711-719` (`canLaunch` 653-662, `launchBlocked` 666) |
| R-PAL-03 | Launch from a template | Opens `TemplateDialog` (picker) | Palette command needs `template.launch` and launch role. NOT the only phone path: More > Templates > open a template has a Launch button (R-TPL-03). The launch sheet itself has no template control | `lib/commands.ts:720-727`, `components/palette/index.tsx:114,123`, `components/launch/template-dialog.tsx:16-40` |
| R-PAL-04 | Archive finished sessions | Bulk archive idle/done sessions | same; also in the board page's overflow menu (`routes/board/index.tsx:264`) | `lib/commands.ts:729-737`, `components/palette/palette.tsx:296-298` |
| R-PAL-05 | Show only X's sessions | Filter by person | Opens the board (`go('board')`) | `components/palette/palette.tsx:245-262` |
| R-PAL-06 | Jump to a session or workspace | Search sessions, archived sessions, workspaces | same | `components/palette/palette.tsx:264-286` |
| R-PAL-07 | Watch a session | "Watch..." opens the watch dialog for the focused session | Only for a focused, unfinished session (`!finished`, `watch.create`). Watches are also created from a session's pull-request button "Watch PR" (`routes/run/pull-request.tsx:138-141`, icon-only until a 480px container; label `@min-[480px]/views`) and by the Assistant (`lib/assistant-actions.ts:69`). Settings > Watches only lists and edits | `lib/commands.ts:381-389`, `components/palette/dialogs.tsx:57`, `store/palette.ts:171` |
| R-PAL-08 | Focused-session commands | Message the agent, Forward a port, Watch, Close, Delete, Discard kept checkout, Kill, Archive, Pull branch, Export and more | Forward port needs local verb `forward.start` | `components/palette/palette.tsx:288-295`, `lib/commands.ts:364-382,465,521` |

## R-LCH. Launching a session (New tab)

Purpose: start an agent on a task in a workspace.
How reached: tab bar > New; palette > New session; Needs you follow-up; Linear "Start session"; Android share target; board empty state "New session" (`routes/board/empty-board.tsx:117`).
Phone render: `PhoneLaunchSheet`, a bottom-sheet `Dialog variant="bottom"` (`components/launch/launch-dialog.tsx:661-703`, `components/launch/phone-launch.tsx:18-161`). Desktop is a resizable `SlideOut` with grouped sections (`launch-dialog.tsx:706-797`).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-LCH-01 | Task field | Type the prompt ("What should the agent do?"); Background mode requires a task | Textarea first in sheet, autofocus | `components/launch/run-fields.tsx:184-218,285`, `phone-launch.tsx:94` |
| R-LCH-02 | Image attach | Attach PNG/JPEG/GIF/WebP, up to `maxAttachments`; thumbnails; paste or drop | Only in Enhanced mode (`offersImages`); Standard and Background show a text-only note | `run-fields.tsx:197-202,274-301`, `components/launch/launch-images.tsx:40-50` |
| R-LCH-03 | Dictation in task field | Dictate the task | Mic button inside the task box | `run-fields.tsx:304` |
| R-LCH-05 | No workspace empty state | "No workspace to launch in yet." with "Add a workspace" button, which closes the sheet and opens Manage workspaces | phone only | `phone-launch.tsx:95-99`, `launch-dialog.tsx:682` |
| R-LCH-06 | Repository chip (the workspace choice) | Select the repository (the workspace); "from <base_branch>" shown beside it | Hint "Repository from your last session." / "Same repository and agent as your last session." | `phone-launch.tsx:102-114,129-131`, `launch-dialog.tsx:681` |
| R-LCH-07 | Agent chip | Pick the agent | Lists only `launchable` agents (installed, login present, not own-account-only, available) plus a `custom` entry; no status text. Desktop `AgentPicker` shows Ready / Sign in after launch / Needs X's login / Signed out / Your account only / Unavailable and disabled rows, so an agent needing sign-in is simply absent on phone | `phone-launch.tsx:81,116-127`, `components/launch/agent-picker.tsx:13-15,28-40,64-70` |
| R-LCH-08 | Install more agents | "Install more agents..." entry, which opens agent setup | Last entry of the Agent select, hidden when no agent is installed | `phone-launch.tsx:124`, `agent-picker.tsx:42,103-110`, `launch-dialog.tsx:675` |
| R-LCH-09 | Login field | Automatic / named login / "Add a login..." | Kept above More options on phone | `launch-dialog.tsx:576-597,600-603`, `phone-launch.tsx:133`, `components/launch/login-picker.tsx:75-123` |
| R-LCH-10 | Per-use cost line | Text "X is billed per use to Y" when the picked login is per-use; option detail says "billed per use" | A text line. The `PerUseBadge` component is not used in the launch sheet | `login-picker.tsx:91,94,131-132`, `components/per-use-badge.tsx:9` |
| R-LCH-11 | Private Codex logins | Choose own Codex login | Same slot as the Claude login field | `launch-dialog.tsx:597`, `components/launch/codex-login-picker.tsx:16-39` |
| R-LCH-12 | More options collapsible | Opens the advanced group; closed trigger summarises mode and account | Phone groups all advanced fields here; help text elsewhere says "Options" (Corrections) | `phone-launch.tsx:134-149`, `launch-dialog.tsx:683-694` |
| R-LCH-13 | Mode | Enhanced (acp), Standard (tui), Background (headless) with refusals and "Set up" | Pills, wrap on narrow widths | `run-fields.tsx:231`, `components/launch/mode-control.tsx:9-63` |
| R-LCH-14 | Model | Searchable popover, `Use "X"` for a typed id, Refresh models; loading/error/cache notes | same | `run-fields.tsx:232-234,311`, `components/launch/model-picker.tsx:45,63,110,119,128` |
| R-LCH-15 | Effort | "Agent default" plus levels | Shown only for an agent with levels | `run-fields.tsx:235,325`, `components/launch/effort-picker.tsx:20` |
| R-LCH-16 | Account | Choose the account; usage and readiness shown | Shown only with more than one account; refusal text points to "More options → Account" | `launch-dialog.tsx:539,600-602`, `components/launch/account-picker.tsx:102` |
| R-LCH-17 | Fallback accounts | Reorder up/down, tick accounts | Shown with several accounts or logins | `launch-dialog.tsx:598,604-606`, `components/launch/launch-options.tsx:47,119-144` |
| R-LCH-18 | Save as default | Save account choice as default | same | `launch-dialog.tsx:607`, `components/launch/saved-defaults.tsx:54-66` |
| R-LCH-19 | Permission | Root access / Default / Isolated, with details | Offered conditionally (`permissionOffered`; gate not traced) | `launch-dialog.tsx:632`, `components/launch/permission-control.tsx:9-31` |
| R-LCH-20 | Permission prompts | Default/Auto-allow, Ask me, Always allow | same (`promptsChoice`; gate not traced) | `launch-dialog.tsx:235,688`, `components/launch/permission-prompts-control.tsx:9-12,44,52-62` |
| R-LCH-21 | Subsessions switch | Allow child runs; choose subsession agents | Disabled text for Background mode | `launch-dialog.tsx:633`, `launch-options.tsx:166-199`, `components/launch/subsession-agents.tsx:53` |
| R-LCH-22 | Extra repositories | Add popover with checkboxes | same | `launch-dialog.tsx:635`, `components/launch/extra-repos.tsx:9-35` |
| R-LCH-23 | Run limits | CPUs, Memory (GiB), Processes | Three fields, one column at `max-sm` | `launch-dialog.tsx:636`, `launch-options.tsx:259`, `components/launch/run-limits.tsx:106-113` |
| R-LCH-24 | Branch name | "New branch name" | same | `launch-dialog.tsx:634,692`, `launch-options.tsx:209-220` |
| R-LCH-25 | Launch summary | Line summarising choices | Below the form, above Launch | `launch-dialog.tsx:657-659,700,800`, `phone-launch.tsx:153` |
| R-LCH-26 | Launch button | Full-width Launch; waits for room ("The server has no room yet...") | Full width; idempotent `launchOnce`; "still waiting" label after a delay | `launch-dialog.tsx:388,438-454,637-644,701` |
| R-LCH-27 | Failure callout | Real error, setup output, adopt command, Free sandbox, "Sign in to X again" for a signed-out login, "Open workspace settings" for an unadopted source | same | `launch-dialog.tsx:613-631`, `components/launch/setup-output.tsx`, `components/launch/holding-sandboxes.tsx` |
| R-LCH-28 | Refusal notes | Explains why launch is blocked | Wording uses phone place names ("More options → Account") | `launch-dialog.tsx:484,539`, `agent-picker.tsx:114` |
| R-LCH-29 | Drafts | Draft saved per identity in localStorage; reopen a closed draft; Delete draft | `ClosedDrafts` in the linked area on phone; "Draft could not be saved in this browser" toasts; Delete draft button beside Launch when a draft was reopened | `launch-dialog.tsx:152,154,306,352`, `phone-launch.tsx:155-157`, `linked-issue.tsx:55` |
| R-LCH-30 | Linked Linear issue / follow-up | Link, unlink, offered issue, offered follow-up | same | `launch-dialog.tsx:155-160`, `linked-issue.tsx:11,22,36` |
| R-LCH-31 | Shared text (Android) | Share text from other apps into the sheet (8000 character cap, toast when cut) | Android share target; refused with a toast when the role cannot launch | `components/launch/shared-prompt.ts:8-9,16-38`, `run-fields.tsx:205-206` |
| R-LCH-32 | Warm base wait | Polls `workspaceMirrorWarm` every 5s while the sheet is open | invisible; needs `workspace.mirror.warm` | `components/launch/warm-base.ts:5-19`, `launch-dialog.tsx:237` |
| R-LCH-33 | Quick relaunch ("Launch again") | One-click relaunch of last run | Does not exist on phone: `SplitNewRun` is rendered only by `SidebarContent`, which only `DesktopSidebar` mounts; the phone branch mounts `MoreContent`. The New tab calls `openDialog('launch')` | `components/shell/new-run-button.tsx:59-111`, `components/shell/sidebar.tsx:181,204,229,131`, `phone-tab-bar.tsx:143`, `components/launch/quick-launch.ts:37` |

States: loading models and accounts show inline notes; no workspace has an empty state (R-LCH-05); failures show a Callout with the real error (R-LCH-27).

## R-TPL. Templates

Purpose: reusable prompts with `{{name}}` parameters, optional schedule.
How reached: More > Templates (page); palette > Launch from a template (picker dialog); the run composer's template button opens Templates (`routes/run/composer-templates.tsx:46`).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-TPL-01 | Template list | Search and open a template | List fills the screen; opening pushes the detail via `navigate`, Back returns | `routes/templates/index.tsx:93,102-108,337-371`, `components/templates/template-list.tsx:77-84` |
| R-TPL-02 | Detail pane | Read prompt, agent, model, effort, timing, budget hint | Own screen with a "Templates" back button | `routes/templates/detail-pane.tsx:26-129`, `routes/templates/index.tsx:371,389` |
| R-TPL-03 | Launch from template | Fill placeholders, press Launch (primary in the footer); success toast and opens the run | Inline placeholder fields; this is a phone path that needs no palette | `components/templates/prompt-fill.tsx:69,178-186`, `detail-pane.tsx:123,126`, `routes/templates/index.tsx:131-142,380-388` |
| R-TPL-04 | New / Edit template | Name, Task with `{{name}}`, Parameter defaults, Agent, Mode, Model, Effort | `Dialog`, so a bottom sheet; New button only when the list is non-empty | `routes/templates/template-form.tsx:90-194`, `routes/templates/index.tsx:361` |
| R-TPL-05 | Schedule | Daily/Weekly/Monthly/Cron and time zone | same | `routes/templates/schedule-editor.tsx:18,76,131-157` |
| R-TPL-06 | Duplicate, Delete | Copy or delete a template | Only in an overflow menu "More for <name>" (common action behind a menu) | `routes/templates/detail-pane.tsx:83-100` |
| R-TPL-07 | Picker dialog | List then detail with "Templates" back button; footer Copy prompt and primary action; empty state "Open Templates" | phone shows one pane at a time | `components/templates/template-picker.tsx:26,66,112,137`, `prompt-fill.tsx:220` |

## R-SET. Settings

Purpose: personal and server configuration.
How reached: More > Settings. Phone is a drilldown: category list (with search box, `routes/settings/nav.tsx:38-39`), then a category page with a "Settings" back button (`routes/settings/index.tsx:63,140,154`). Registry with 14 categories in 3 groups (`routes/settings/registry.ts:28-41`) and per-entry `visible` gates (47-88).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-SET-01 | Settings search | Filter settings by text | Shown above the category list | `routes/settings/nav.tsx:38-39,62` |
| R-SET-02 | General: Theme, Text size | Choose theme and text size | Selects `w-full` below `sm` | `routes/settings/general.tsx:36-67` |
| R-SET-03 | General: Single-key shortcuts | Checkbox (section "Keyboard") | Still shown though a phone has no keyboard | `routes/settings/general.tsx:69-76` |
| R-SET-04 | General: Profile, Setup guide | "Open profile" opens ProfileDialog; "Open guide" reopens Onboarding | Not the only way to Onboarding (section 0) | `routes/settings/general.tsx:77-93`, `registry.ts:50-51` |
| R-SET-05 | Launch defaults | Always-allow switch ("Always allow in all my sessions" / "Answer tool requests automatically"), last saved launch (Clear), forget agent defaults, default Account and Fallback, remove unusable accounts | same | `routes/settings/launch.tsx:54-78,122-131,138-146,181-188` |
| R-SET-06 | Agents summary | Agent list with compact actions and "Open Agents" | same | `routes/settings/agents.tsx:91-101` |
| R-SET-07 | Connections: ChatGPT/Claude connector | Get a code (once, 10 minutes, countdown); watch for the connection (10 minutes); Reconnect, Revoke, Move to universal URL (each behind Confirm) | same | `routes/settings/connectors.tsx:104-113,140,193-207,252,311` |
| R-SET-08 | Connections: Linear | API key form, View issues, Disconnect, Retry | same | `routes/settings/linear.tsx:71,86-90,102-103,114,119` |
| R-SET-09 | Connections: GitHub | Admin only (`return null` otherwise). Device-code flow ("Copy code and open GitHub"), Cancel, Check connection, Add repository | same | `routes/settings/github.tsx:24`, `components/github-connection.tsx:111,118,120` |
| R-SET-10 | Notifications: Push | Checkbox "Notify this device when a session needs me" (enable/disable); "Send test notification"; iOS install-to-home-screen hint; Android distributor and blocked help; "unsupported" text on desktop/gateway | Push is a phone feature; help is platform specific | `routes/settings/notifications.tsx:33-51,166,220-244` |
| R-SET-11 | Notifications: How often | Radio: "Blockers now, the rest daily", "Blockers now, the rest every half hour" (default), "Everything at once"; digest time field only for the daily level | same | `routes/settings/notifications.tsx:340-376` |
| R-SET-12 | Notifications: Watch push | Checkbox "Watch notifications on push devices" | same | `routes/settings/notifications.tsx:381-390` |
| R-SET-13 | Quiet hours | Checkbox; then From, Until, Time zone (datalist from `Intl.supportedValuesOf`) | same | `routes/settings/notifications.tsx:392-420` |
| R-SET-14 | Slack | "Link Slack" shows a code to send to the bot in Slack within 10 minutes; "New code", "Check again"; Unlink | same; no bot configured shows the admin command | `routes/settings/notifications.tsx:61-120,135` |
| R-SET-15 | Watches list | Active/All pills, rows | Detail opens full screen on phone | `routes/settings/watches.tsx:62-113` |
| R-SET-16 | Watch detail | See what the server sees, delivery; Edit conditions/label/Ends on; Pause/Resume; Delete (confirm) | Creation is not here (R-PAL-07) | `routes/settings/watch-detail.tsx:138,211,233,301-314` |
| R-SET-17 | Memory: Assistant toggle, add preference | Turn memory on; add a preference with scope pills; search | same | `routes/settings/memory.tsx:190,218-222,242-243` |
| R-SET-18 | Memory row actions | Edit, Turn off, Forget; Undo forget | Inline buttons from 640px up; an "Actions" overflow menu only below 640px (`max-sm:hidden` / `sm:hidden`) | `routes/settings/memory-row.tsx:129-142,155` |
| R-SET-19 | Memory export/import | Export and Import preferences, notes, environment recipe; sign-ins encrypted with a passphrase; import preview; insecure-page warning | Export is a blob download via `saveFile` (`lib/download.ts`); import uses a file picker | `routes/settings/memory-portable.tsx:86,103-113,144`, `memory-signins.tsx` |
| R-SET-20 | Assistant | Use the Assistant; per-agent Sign-in; Model; Approvals auto-approve with Confirm; Approval rules with Revoke | same | `routes/settings/assistant.tsx:102-139,173,221-263`, `approval-rules.tsx:37` |
| R-SET-21 | Subsessions | Let my sessions start subsessions; subsession agents menu; workspace limits read-only | Help text says "Options -> Subsessions in the launch dialog" but the phone label is "More options" | `routes/settings/children.tsx:18,42-49,82,109-112` |
| R-SET-22 | Usage | Account select, Refresh, provider rows, Sign in again | same | `routes/settings/usage.tsx:96-135` |
| R-SET-23 | This computer | Link, saved servers/Switch, sync daemon, mirror, clear local state | Hidden on a hosted phone. Android gateway gets Link, Saved servers, Clear local state; other rows need `hasLocal` | `routes/settings/this-computer.tsx:26-34,81-101,116-124,187,244,286-306`, `lib/capability.ts` |
| R-SET-24 | Server: version and updates | Version, Check for updates, Update..., tailnet error, staging git, "Open Insights > System" | same | `routes/settings/server.tsx:68-90,108-116,126-128` |
| R-SET-25 | Release channel | Radio pills (Stable/Beta/Nightly) with confirms; promote link | same | `routes/settings/release-channel.tsx:28,37,56,131-135,159` |
| R-SET-26 | Automatic updates | Radio pills (`aria-disabled`) with confirm | same | `routes/settings/auto-update.tsx:118-135` |
| R-SET-27 | Super-admin rows | Session limits, Live sessions per member, Docker inside sessions (Sysbox install) | Visible to super admin only | `routes/settings/server.tsx:132,145,203,293`, `registry.ts:81-83` |
| R-SET-28 | Machines | Capacity "Can a session launch now?", Refresh, memory/stall/disk rows, Session VMs, last launch and wake refusals with copy; per host: mode (Off, Only when named, On), fingerprint check, session cap, workspace checkboxes; Remove machine (super admin) | same | `routes/settings/machines.tsx:134-182,298,316-335`, `routes/settings/hosts.tsx:28-30,97-106,149-156` |
| R-SET-29 | Remote access | Edge URL, server id, owner, connection. "Connect my GitHub account" runs only on a local gateway; a hosted gateway shows `cloudfield edge connect` to run from a linked terminal | same | `routes/settings/remote-access.tsx:47-98`, `remote-access-notice.tsx` |
| R-SET-30 | Link entries | "Members", "Workspace settings and budget" and "Session branch prefix" link out to those routes | same | `routes/settings/registry.ts:84-86` |

States: Settings sections use inline Callouts for errors and read-only text where a capability is missing (not enumerated per row here).

## R-AGT. Agents

Purpose: add, sign in, remove agents and manage logins.
How reached: More > Agents (needs `agent.list`); Settings > Agents "Open Agents".
Phone render: container-query layout (`@min-[900px]/agents`); single column, detail replaces list with a back arrow (`routes/agents/index.tsx:294-296,394`), "More agents" jump link (`routes/agents/directory.tsx:18,48-50`).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-AGT-01 | Compare modes | Dialog comparing Enhanced and Standard | Bottom sheet (`sm:max-w-3xl` only above 640px) | `routes/agents/index.tsx:396-408` |
| R-AGT-02 | Add agent | Name, Standard/Background/Enhanced commands, Enhanced start mode, Login file | A page screen, not a dialog (`setScreen(addScreen)`) with a Cancel back; needs `agent.register` | `routes/agents/index.tsx:410-418`, `components/agents/add-agent.tsx:65-95` |
| R-AGT-03 | Agent row actions | Run (needs `run.launch`), Sign in / Sign in again / Log in / Set up | 44px touch buttons | `components/agents/agent-list.tsx:96-123`, `routes/agents/index.tsx:455` |
| R-AGT-04 | "More for X" menu | Set up again (only when runnable), Remove... | Overflow menu on all widths | `components/agents/agent-list.tsx:124-136` |
| R-AGT-05 | Default mode per agent | Select | same | `routes/agents/index.tsx:50-62` |
| R-AGT-06 | Usage meters | Remaining quota meters; summary | same | `routes/agents/index.tsx:370`, `components/agents/remaining-meters.tsx:13` |
| R-AGT-07 | Switch account, Add login | Switch the account (link button), add another login / "Add private login" for Codex | same | `routes/agents/index.tsx:226-236,462-467,482` |
| R-AGT-08 | Login list | Reorder up/down, Automatic switch, "Use for shares" switch, Rename, Remove (AlertDialog) | Rename/Remove under a "More for <login>" menu | `components/agents/agent-logins.tsx:306-313,384-405,182-242` |
| R-AGT-09 | Private Codex logins | Add named Codex login | same | `components/agents/named-codex-sign-in.tsx:90-108` |
| R-AGT-10 | Agent setup | Install, install output, Codex setup, embedded terminal, Check/Done | Terminal sized for `max-md` (`AddedTerminal`) | `components/agents/agent-setup.tsx:125-144`, `components/agents/sign-in-parts.tsx:84,291-310` |
| R-AGT-11 | Sign-in dialogs | Terminal sign-in, Codex device code or API key | Only if `useCanSignIn` (ws `terminal`) | `store/sign-in-dialog.ts:25`, `components/agents/sign-in-dialog.tsx:185-229`, `components/agents/codex-sign-in.tsx` |
| R-AGT-12 | Remove agent | Confirm remove | same | `routes/agents/index.tsx:456,495`, `components/agents/remove-agent.tsx` |
| R-AGT-13 | Extras | Git identity (R-ONB-07), GitHub section, Agent config files (Copy prompt, Open remote files) | Collapsibles | `components/agents/agent-extras.tsx:15-23,47-66`, `components/agents/config-prompt.tsx:23-48`, `routes/agents/index.tsx:261-266` |

## R-ENV. Environment

Purpose: the member's persistent environment terminal.
How reached: More > Environment (ws `terminal`).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-ENV-01 | Environment terminal | Use a shell in the persistent environment | Own "Environment" header (`routes/environment/index.tsx:7-12`); `TerminalDock containment="fill"`, terminal `follow: phone`; Dock has tabs and Collapse, no resize handle on coarse pointers | `routes/environment/index.tsx:12-16`, `routes/environment/terminal-dock.tsx:169-174,515-537`, `components/dock.tsx:241` |
| R-ENV-02 | Save environment | Primary button (when running); "Saved - new sessions use this environment" | Actions sit in the dock's persistent row on phone (no page header) | `routes/environment/terminal-dock.tsx:451-461,501-506,535-536` |
| R-ENV-03 | Environment actions menu | Stop environment..., Reset to standard... | Overflow menu "Environment actions" | `routes/environment/terminal-dock.tsx:462-500`, `stop-environment-dialog.tsx` |
| R-ENV-04 | Forward port | Forward a port to this machine | Inside the actions menu; absent unless running and local verb `forward.start` | `routes/environment/terminal-dock.tsx:471-478` |
| R-ENV-05 | Empty state | "Your environment starts on first open" with Open | same | `routes/environment/terminal-dock.tsx:558-567` |

## R-WS. Workspaces

Purpose: add and configure repositories.
How reached: More > Manage workspaces; switcher > Manage/Workspace settings.

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-WS-01 | Workspace list | Open, Current badge, base branch, owner | same | `routes/workspaces/index.tsx:74,145-148` |
| R-WS-02 | Access... per row | Change members and owner (admin/scoped) | Dialog as bottom sheet | `routes/workspaces/index.tsx:153-154,169`, `routes/workspaces/access-dialog.tsx` |
| R-WS-03 | Add workspace | Add GitHub repository, Import repository, Create from local clone | Local clone hidden on the Android gateway (`androidGateway`); on a hosted gateway shows CLI text "This hosted gateway cannot reach your clone..." | `routes/workspaces/index.tsx:97`, `components/workspace-create.tsx:73-90`, `components/workspace-repository.tsx:62`, `routes/onboarding/repo-step.tsx:311-320` |
| R-WS-04 | Workspace page | Base branch (read-only), session branch prefix Change... | same | `routes/workspace.tsx:87-99` |
| R-WS-05 | Source and clone | Link local repository (where allowed), Advanced: source mirror, checkout origin CLI text | Local link needs a local gateway | `components/workspace-repository.tsx:62-81` |
| R-WS-06 | Mirror dialog | Adopt candidate, Disable source, Save/Refresh/Verify, copy deploy key | same | `components/workspace-mirror-dialog.tsx:164,190,208,332-341,381` |
| R-WS-07 | Environment | Setup script; variables (Import .env..., Add variable, Replace/Keep current, Secret); Limit outbound traffic with allowed hosts; Save/Discard | `max-sm` layout tweaks | `components/workspace-environment.tsx:172-195,321-373,417-427` |
| R-WS-08 | Team section | Access..., Budget Set budget..., messages to others' sessions, subsession limits (Change...) | same | `routes/workspace.tsx:126-163`, `routes/admin-dialogs/budget-dialog.tsx` |
| R-WS-09 | Danger zone | Delete workspace | same | `routes/workspace.tsx:166-192` |
| R-WS-10 | Unknown workspace | EmptyState | same | `routes/workspace.tsx:76` |
| R-WS-11 | Copy mismatch | Workspaces page says "The sidebar shows one workspace at a time", which is false on phone (no sidebar) | phone-only inaccuracy | `routes/workspaces/index.tsx:104` |
| R-WS-12 | Workspace settings dialog | Switch "Questions" and the other workspace settings opened by "Change..." | Dialog as bottom sheet | `routes/admin-dialogs/workspace-settings-dialog.tsx:184-196`, `routes/workspace.tsx:99,130-150` |

## R-MBR. Members

Purpose: invite and manage people.
How reached: More > Members (`member.list`); Settings link entry.

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-MBR-01 | Roster | List people, role Select, "can use my agent logins" switch, workspaces count button, devices toggle, Remove (super admin) | Role select `max-sm:flex-1`; actions full width on `max-sm` | `routes/members/roster.tsx:219,246-261,283-310` |
| R-MBR-02 | Pending members | Decline (super admin); Attach GitHub | same | `routes/members/roster.tsx:116,256-261`, `routes/members/no-github.tsx:24-37` |
| R-MBR-03 | Invite member | GitHub username or email, role radio, workspaces; created-link view | Bottom sheet; button hidden for an empty team where the empty state carries it | `routes/members/index.tsx:32,85,94`, `routes/members/invitations.tsx:44-77` |
| R-MBR-04 | Invitations | Copy link, Revoke | same | `routes/members/invitations.tsx:130-141,185` |
| R-MBR-05 | Member workspace access | Choose workspaces per member | same | `routes/members/member-access.tsx:20-31` |
| R-MBR-06 | Signed-in devices | List devices, Sign out (Confirm) | same | `routes/members/devices.tsx:34-56` |
| R-MBR-07 | Profile dialog | Display name, colour, git identity, Sign-ins (needs `member.rename`, `member.color`, `member.git`, `member.identity.list`) | `sm:max-w-xl` only; bottom sheet on phone; reached from footer menu and Settings > General | `routes/members/personal.tsx:23-77` |
| R-MBR-08 | Account sharing note and Stop environment | Explains sharing; Stop environment | same | `routes/members/account-sharing.tsx:135,167` |
| R-MBR-09 | Empty state | "Invite your team" | same | `routes/members/index.tsx:35,85` |
| R-MBR-10 | Sign-ins list | See every way you reach this server (tailnet login, GitHub accounts); Signed-in devices with Sign out | Inside Profile; section scrolls to itself when opened with `focus` | `routes/members/sign-ins.tsx:127-187,189-209` |
| R-MBR-11 | Link a GitHub account | Enter a GitHub login, Create link, copy "Join link"; open it on a device signed in as that account or run `aether link '<link>'` there | Needs `member.identity.link`; dialog is a bottom sheet; the code field scrolls sideways | `routes/members/sign-ins.tsx:179,211-228,230-292` |
| R-MBR-12 | Merge with another member | Dialog with tabs "Get a merge code" (code shown once, 10 minutes, countdown, "Get a new code") and "I have a merge code" (Preview, then choose "Keep settings from", tick "Keep the merged member an admin" and "Discard the listed settings", "Propose merge") | Needs `member.merge.start`; `sm:max-w-2xl` dialog is a bottom sheet; the two sides stack in one column; confirm controls stick to the sheet's foot with 44px rows | `routes/members/sign-ins.tsx:180,294-372,374-453,466-534,614-658` |
| R-MBR-13 | Open merge proposals | "Accept and merge" or Cancel a proposal made to you; Cancel one you made; refusal text | Shown as callouts at the top of Sign-ins | `routes/members/sign-ins.tsx:35-96,660-734` |
| R-MBR-14 | Merge history | List past merges with role change and discarded settings | Needs `member.merge.list`; a "Merged" callout shows the result right after | `routes/members/sign-ins.tsx:182,736-802` |

## R-KNW. Knowledge (needs `knowledge.list` and `cap.knowledgeOn`)

Purpose: see and write workspace rules reaching sessions.

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-KNW-01 | Workspace select, one tab | Pick workspace in the page header; one tab, "Rules" | Tab list padded `px-4 sm:px-0` | `routes/knowledge/index.tsx:45-62` |
| R-KNW-02 | Rule list | Read rules in sections | same | `routes/knowledge/index.tsx:145-151`, `routes/knowledge/row.tsx` |
| R-KNW-03 | Write or Propose rule | Rule text, Applies to, reference, globs, Expires in | Form uses fixed widths (`w-44`, `w-28`) inside a wrapping row; no phone-specific layout | `routes/knowledge/write-rule.tsx:58,82-127` |
| R-KNW-04 | States | Neutral callout, failed callout with Retry | same | `routes/knowledge/index.tsx:67,160` |

## R-MEM. Team memory (route, not Settings)

Purpose: team notes.

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-MEM-01 | Views | Overview, Map, Timeline, List tabs | Workspace select, Private preferences link and Brief toggle move into a toolbar under the header | `routes/memory/index.tsx:300-325,328-347` |
| R-MEM-02 | Add note | Note text, files, Cancel/Add | Button in the tab row, not shown in List view (separate button at 375) | `routes/memory/add-note.tsx`, `routes/memory/index.tsx:291-295,350,375` |
| R-MEM-03 | Workspace select, Settings link | Pick workspace; jump to Settings > Memory | In the phone toolbar; the link label is `sm:max-lg:sr-only` | `routes/memory/index.tsx:302-317` |
| R-MEM-04 | Team brief | Brief size meter and "Preview exact brief" | Size label `max-sm:sr-only` (a `sm:hidden` byte count replaces it) | `routes/memory/brief.tsx:17-40`, `routes/memory/context-panel.tsx:47,82` |
| R-MEM-05 | Row detail | Open a note; kind icon, PR link and run link hidden on phone | `max-sm:hidden` | `routes/memory/row.tsx:73-86` |
| R-MEM-06 | Footer | Status text | Clamped to 2 lines | `routes/memory/footer.tsx:18-32` |
| R-MEM-07 | States | Waiting callout, no-workspace EmptyState, unsupported callout | same | `routes/memory/index.tsx:331-338` |

## R-INS. Insights

Insights has two tabs, Activity and System, in a `TabsList` (`routes/insights/index.tsx:164-167`; tab kept in the route param `tab=system`, line 139, 162).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-INS-01 | Activity tab | My and Team statistics, finished work, by workspace/agent, time, heatmap, usage/cost | Workspace select moves to a toolbar in the body (`mobile && controls`); heatmap cells 10px instead of 14 | `routes/insights/index.tsx:156,160,168-201`, `heatmap.tsx:18`, `sections.tsx:58,124,181,203,235` |
| R-INS-02 | System tab: range and live status | Pick 5m, 15m (default) or 1h; see "Live · every 5s", or "Paused while this tab is hidden / the server is unreachable" or the error | Range pills and status line wrap (`flex-wrap`); polling stops when the page is hidden or offline | `routes/insights/system/index.tsx:19-34,40,51-54`, `system/model.ts:183-187`, `system/use-system-stats.ts:9,52-120` |
| R-INS-03 | Quota link | Button to Settings > Usage ("Subscription quota is in Settings > Usage") | same | `routes/insights/sections.tsx:260-262` |
| R-INS-04 | Empty/load states | "Show all N" on Finished work; "N sessions need you" link to the board; "no time zone" note; connecting callout; unsupported callout | The needs-you link opens the board (`navigate('board')`) | `routes/insights/sections.tsx:150`, `routes/insights/index.tsx:170-188` |
| R-INS-05 | System: KPI tiles | CPU, Memory, Disk, Network, Sandboxes (running count: sessions, browsers, environments, uptime) and, when the host reports it, Pressure; sparklines | One column under 480px, two columns from `min-[30rem]`; skeleton while reading | `routes/insights/system/kpis.tsx:14-79`, `system/index.tsx:55-60` |
| R-INS-06 | System: Resources by session | CPU/Memory toggle; donut (tap a slice or legend button to filter, "Show all" to clear); ranked list of sandboxes with usage, limit bar, "near limit", throttled; tap a row to open that session (or your Environment); "Everything else" breakdown | Two columns only from `md`, so one column on phone; per-row sparkline hidden below `sm` (`hidden sm:block`); empty text "No sandboxes are running." | `routes/insights/system/consumers.tsx:50-58,60-171,173-258,260-281` |
| R-INS-07 | System: History charts | Time charts for CPU, Memory, Load average (with core-count reference line), Pressure (if reported), Network, Disk I/O; legend and tooltip | One column below `lg` (all of phone); chart 180px high | `routes/insights/system/charts.tsx:66-143,145-162` |
| R-INS-08 | System: Storage | Disk meter; Cloudfield data by category; Sessions by size (rows open the session, near-limit warning); Docker storage; Container writable layers; "Largest storage owners" in a `details` | Same stack on phone; unavailable text "Storage accounting unavailable." | `routes/insights/system/storage.tsx:27-40,70-96,98-132,134-159,161-198,200-248` |
| R-INS-09 | System: states | Callout "This server does not report system stats. Update the server to see them."; host error callout; reduced opacity while the last poll failed | same | `routes/insights/system/index.tsx:47-48,62-63` |

## R-ACT. Activity (route `timeline`)

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-ACT-01 | Event feed | Read team events; open run | Grid areas reflow at `max-sm` (time right-aligned, run button shifted) | `routes/activity/event-feed.tsx`, `routes/activity/event-row.tsx:54-67` |
| R-ACT-02 | Filter | Show kind, workspace, run, member; Clear filters | Popover width `min(320px, 100vw-16px)` | `routes/activity/filter.tsx:116-131` |
| R-ACT-03 | Agent messages | Message history by thread, chosen as the "Agent messages" kind in the Filter | same | `routes/activity/filter.tsx:61-67`, `routes/activity/index.tsx:29,55,95-98`, `routes/activity/message-history.tsx` |
| R-ACT-04 | Raw events | Checkbox in overflow menu "More activity options" | overflow only; hidden while viewing messages | `routes/activity/index.tsx:103-116` |
| R-ACT-05 | Empty state | "Nothing here yet" | same | `routes/activity/event-feed.tsx:50-53` |

## R-LIN. Linear (needs a connected key)

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-LIN-01 | Issue list | Search issues; browse; Team select | Table or card list chosen by the container's width (`pane.width >= tableWidth`), not by `useIsMobile`, so a narrow pane gets cards; select `max-sm:flex-1` | `routes/linear/index.tsx:92-99,128-205` |
| R-LIN-02 | Start session | Opens launch with the issue linked | same | `routes/linear/index.tsx:52` |
| R-LIN-03 | Open existing session | Navigate to linked run | same | `routes/linear/index.tsx:47-49` |
| R-LIN-04 | Faults | Not connected, refused key, failed load; Retry, Open Linear settings | same | `routes/linear/index.tsx:63-79,160` |
| R-LIN-05 | Open in Linear | Link out to the issue | same | `routes/linear/index.tsx:54-56` |

## R-ONB. Onboarding wizard and the sign-in screen

Steps: Repository, Agent, First session (`store/ui.ts:82`). Entry points are listed in section 0. The wizard renders a `ViewHeader` "Onboarding" with the step chips and a body of `max-w-3xl` (`routes/onboarding/index.tsx:86-139`); every step has a sticky action row (`routes/onboarding/layout.tsx:7-8,39`) and, when the Assistant is available, a "Stuck? Ask Cloudfield" link (`layout.tsx:34-38`).

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-ONB-01 | Step chips and Back | Jump to a visited step; Back goes to the previous step or closes a sub-screen | Chips scroll horizontally; tighter gaps `max-sm` | `routes/onboarding/index.tsx:15-53,79-84` |
| R-ONB-02 | Repository step | Optional Git identity (R-ONB-07); "Your workspaces" with Use; Change; add a repository via `WorkspaceCreate`; link a clone and source (R-ONB-09/10); "Continue to Agent" and an "Ask an admin to add a workspace" callout for a non-admin with no workspace; Retry workspace list | same | `routes/onboarding/repository-step.tsx:68-153` |
| R-ONB-03 | Agent step | Agent list (Run, Sign in, Set up), Continue or "Skip for now", "Add agent..." (needs `agent.register`), "This gateway cannot install agents; run `<cli> agent add`" text, extras (Git identity, GitHub, config files) | Back row `max-sm:static`; setup, add-agent and GitHub screens replace the step with only Back | `routes/onboarding/agent-step.tsx:55-121` |
| R-ONB-04 | First session | Task field and agent/mode/model/effort via `RunFields`; Launch; Go to board; "Set up an agent" when none; base-branch check with "Check again" / "Review repository"; optional link "Finish setup and connect ChatGPT or Claude" (needs `connector.list`) | Launch failure shows the real error. The last line mentions ChatGPT/Claude "on your phone too", not the Assistant | `routes/onboarding/first-run-step.tsx:18-45,97-106,137-201` |
| R-ONB-05 | Link a server (sign-in screen) | Sign in with GitHub (code, "Copy code and open sign-in page", Cancel); "Your servers" list with Join or Open, each behind a "Trust and open/join" server-id check; paste an invite or claim link ("Use link"); "Set up your own server" install command; Sign out (with Confirm); pick among several edge addresses; retiring or retired address notice | Full window with no app chrome, `pt-[12vh]` on phone; shown when the gateway is unlinked or on `onboarding?link=another`; a hosted gateway cannot link and shows `aether link ...` text instead | `routes/onboarding/sign-in.tsx:44-132`, `routes/onboarding/edge-link.tsx:249-420,422-431,445-521`, `routes/onboarding/servers.tsx:32-238,260-290,293-354`, `App.tsx:48,118,160` |
| R-ONB-06 | Sign-in screen chrome | Back (only when already linked); update notice and Update center | Safe-area bottom padding | `routes/onboarding/sign-in.tsx:102-129` |
| R-ONB-07 | Git identity | Name and email, "Save identity"; fills from the computer's `git config` on a local gateway | Fields stack in one column below `sm`; same form in Profile and Agents extras | `routes/onboarding/git-identity.tsx:13-112`, `routes/members/personal.tsx:69-73` |
| R-ONB-08 | Connect GitHub (agent extras) | Admin: the `GitHubConnection` device flow. Non-admin: an Environment terminal plus "I've logged in", a check for `gh`, CLI fallback text when there is no terminal socket | Embeds a `TerminalDock` in the step on phone | `routes/onboarding/github-connect.tsx:22-219`, `routes/onboarding/agent-step.tsx:58-59` |
| R-ONB-09 | Server-fetched source | Shows source mirror status; admins get "Set up source mirror" / "Review source mirror" | same | `routes/onboarding/source-option.tsx:10-116` |
| R-ONB-10 | Link a local clone | Path field, "Choose folder" (desktop shell only), "Add remote", Push now, Fast-forward my clone, copy push and resolve commands, "Use a different repository" | Needs `link.repo`; a hosted phone gets the CLI text instead (R-WS-03) | `routes/onboarding/repo-step.tsx:311-320,322-379,431-466,538,581-590` |

## R-UPD. Banners and system components

| ID | Feature | What a person can do | Phone-specific behaviour | file:line |
|---|---|---|---|---|
| R-UPD-01 | Update center | Dialog: server and client updates | Mounted in the shell and on the sign-in screen | `components/update-banner.tsx:90`, `components/shell/app-shell.tsx:66`, `routes/onboarding/sign-in.tsx:129` |
| R-UPD-02 | Update gate | Reload / apply client update; copy details; switch server | App-level, replaces the whole app | `components/update-gate.tsx:31-179`, `App.tsx:155-157` |
| R-UPD-03 | CLI update banner | Update the CLI | Only meaningful with a local CLI | `components/cli-update-banner.tsx:162`, `components/update-banner.tsx:161,187` |
| R-UPD-04 | Server-too-old banner | Continue anyway | App-level | `components/server-too-old-banner.tsx:39`, `App.tsx:178-189` |
| R-UPD-05 | Sysbox nudge | Install Docker for sessions / Dismiss | Shown atop Needs you and Board (admin) | `components/sysbox-nudge.tsx:10-27`, `routes/needs-you/index.tsx:603`, `routes/board/index.tsx:178` |
| R-UPD-06 | Per-use badge | Marks per-use billing | Badge only; used in run header, event words, agent logins, not the launch sheet | `components/per-use-badge.tsx:9`, `routes/run/phone-header.tsx` |
| R-UPD-07 | Control matrix | Multiplayer control grid in the terminal pane and run controls | Covered in 02-phone-screens-core.md (session screen) | `components/terminal-pane.tsx:365`, `routes/run/multiplayer-controls.tsx:158` |
| R-UPD-09 | Shortcuts dialog | Reference table | Single-key rows only if enabled (note at line 176); Keyboard shortcuts menu item still on phone | `components/shortcuts/index.tsx:33-39,153-176` |

## Desktop-only today

- Quick relaunch ("Launch again") and the resizable launch panel: `components/launch/quick-launch.ts:37`, `components/shell/new-run-button.tsx:59-111`, mounted only by the desktop sidebar (`components/shell/sidebar.tsx:181,229`).
- Desktop agent picker status text and disabled rows (R-LCH-07).
- Settings "This computer" rows on a hosted phone, mirror, sync daemon (R-SET-23); Environment Forward port; Link local repository; Create workspace from a local clone; the "Choose folder" button (needs `hasLocal` or the desktop shell).
- Memory row inline buttons below 640px differ; Insights workspace control placement differs; the System tab's per-row sparkline is dropped (`consumers.tsx:220`). All remain reachable.
- Sidebar-only affordances: the sidebar workspace listing and `WorkspaceLine`.

## Degraded on phone (reachable only through an overflow menu or palette)

- Template Duplicate and Delete (R-TPL-06); Settings memory Edit/Turn off/Forget below 640px (R-SET-18); Activity Raw events (R-ACT-04); Agent Remove and Set up again (R-AGT-04).
- "Watch..." on a focused session is reachable only from the palette (R-PAL-07); the session screen's "Watch PR" button and the Assistant are the other ways to create a watch.
- Archive finished sessions: palette or the board's overflow menu (R-PAL-04).
- Items that conflict with the "surface the common actions" rule in `CLAUDE.md`: the first, third and fourth bullets are the clear cases.

## Copy that is wrong on phone

- Settings > Subsessions says "Options -> Subsessions in the launch dialog" (`routes/settings/children.tsx:18`); phone label is "More options" (`phone-launch.tsx:136`).
- Workspaces page mentions "the sidebar" (R-WS-11).
- Single-key shortcuts checkbox and Keyboard shortcuts menu item appear on a keyboardless device.
- Link a GitHub account dialog hard-codes `aether link '<link>'` (`routes/members/sign-ins.tsx:260`) and the merge dialog hard-codes `cloudfield member merge` (352), while `Proposed` uses the configured command name (`useCommandName`, 456-460).

## Not in the dashboard at all (docs with no phone, or any, dashboard surface)

Method: for each guide I read its headings and every line that mentions the dashboard, then grepped `web/src` for the control or route it names. Result per guide:

- `docs/install.md`: installing, removing and the install script are shell only. Upgrading is NOT shell only: Settings > Server has Version, Check for updates, Update... (R-SET-24), Release channel (R-SET-25), Automatic updates (R-SET-26), the Update center (R-UPD-01) and the Update gate (R-UPD-02); the Android app's notifications are Settings > Notifications (R-SET-10). Host and VM prerequisites, XFS moves and uninstalling have no dashboard surface.
- `docs/quickstart.md`: install and server start are shell. Steps 3 to 6 and the teammate invite have dashboard equivalents: sign-in and claim (R-ONB-05), Create a workspace and set up an agent (R-ONB-02, R-ONB-03), launch (R-ONB-04, R-LCH), Invite member (R-MBR-03). "Starting over" has no surface.
- `docs/local-gateway.md`: running `cfd gui` and the HTTP and WebSocket contract are not UI. The dashboard is the client of that contract; Forward port (R-ENV-04, R-PAL-08) and the OAuth forward in terminals are its UI.
- `docs/edge.md`: running an edge (requirements, DNS, nginx, regional relays, updates, operator commands) has no dashboard; the doc itself says the edge serves no dashboard (`docs/edge.md:1204`). The member side does: sign-in and server list (R-ONB-05), Settings > Remote access (R-SET-29), connector moves (R-SET-07). Account deletion and console recovery have no `web/src` surface (no "Delete account" text).
- `docs/edge-retire.md`: operator steps are CLI. The member-facing notice is in the dashboard: `RetiringNotice` (`routes/onboarding/edge-link.tsx:445-478`), the Remote access move steps (`routes/settings/remote-access-notice.tsx`) and "Move to universal URL" (`routes/settings/connectors.tsx:150-207`).
- `docs/networking.md`: choosing a route is not UI. Its dashboard sections map to Settings > Notifications (home-screen install hint, `notifications.tsx:166`, link at 240).
- `docs/mcp-bridge.md`, `docs/harness-integration.md`: in-container MCP server and the mailbox integration; grep of `web/src` for `mcp-bridge`, `harness-integration`, `aether_withdraw` finds no surface (the "Connections" connector in R-SET-07 is a different feature).
- `docs/harnesses.md`: Add agent, Set up, Sign in, Remove and the usage meters are in the dashboard (R-AGT-02..R-AGT-12); registering an unsupported agent's integration is CLI and config.
- `docs/security.md`, `docs/privacy.md`, `docs/notices.md`: reading only; `web/src` contains no link to them and no in-app policy or licence screen (grep for licence terms matches only `lib/passphrase.ts`). The Android app's first screen links the licence, outside `web/src`. The controls they describe (Sysbox install R-SET-27, memory export R-SET-19, delete a session) exist as separate rows.
- `docs/coordination.md`: agent-to-agent messaging is visible in Activity "Agent messages" (R-ACT-03); the workspace "Questions" switch is in the workspace settings dialog (R-WS-12); "Unread agent mail" is in `routes/run/requests.tsx` and the "Full report" button in `components/messages/message-row.tsx` (see 02-phone-screens-core.md).
- `docs/machines.md`: nightly; running `cloudfield-server host join` is a CLI step, and the dashboard names it as text (`routes/settings/hosts.tsx:75`). Settings > Machines shows and edits hosts (R-SET-28).
- `docs/environments.md`, `docs/environment-home.md`: installing tools happens in the Environment terminal (R-ENV-01); Save environment (R-ENV-02), workspace variables and egress (R-WS-07), Free sandbox (R-LCH-27), connecting GitHub (R-SET-09, R-ONB-08) and the Files "My files" scope (`routes/files/explorer-scope.tsx`) are dashboard features.
- `docs/dictation.md`, `docs/assistant.md`, `docs/slack.md`, `docs/linear.md`, `docs/connectors.md`, `docs/watches.md`, `docs/knowledge.md`, `docs/memory.md`, `docs/insights.md`: have dashboard surfaces (above or in the core half). Not re-opened in this pass.

## Corrections

Claims in the first version that proved wrong:

1. Section 0, Home: "The board route redirects to `needs-you` on phone (`lib/url-state.ts:73`)" was wrong. Line 73 maps only the empty address; `navigate('board')` still renders the board (line 32 names it `page=board`).
2. Section 0 and R-ONB: "Onboarding ... reached from ... the footer 'Link another server'" was wrong. That item opens the sign-in screen (`App.tsx:48,160`), not the wizard; the wizard is also reached from the empty board and an automatic first-visit redirect.
3. R-SET-04 "Only phone path to Onboarding" was wrong for the same reason.
4. R-NAV-08 and R-NAV-09 gating was incomplete: both need `link.switch` and at least one saved server (`sidebar-footer.tsx:137`).
5. R-NAV-10: the team summary lives in the footer menu (`sidebar-footer.tsx:154`), not in More itself.
6. R-PAL-02 cited `commands.ts:653-666`, which is `canLaunch` and `launchBlocked`; the command is at 711-719.
7. Claim "the top-bar Search is the only phone path to Launch from a template" is FALSE: More > Templates > a template > Launch exists (`routes/templates/index.tsx:131-142,380-388`, `detail-pane.tsx:126`). The Search button does exist and reaches the palette (`top-bar.tsx:214`). Text in R-PAL-03, R-TPL-03, the degraded list and the not-in-dashboard list was fixed.
8. Claim "the palette is the only path to creating a watch" is FALSE: the session screen's "Watch PR" button creates one (`routes/run/pull-request.tsx:138-141`), and the Assistant does (`lib/assistant-actions.ts:69`). The palette command is "Watch..." and only for a focused, unfinished session (`commands.ts:381-389`), not a global "create a watch". R-PAL-07 rewritten.
9. Claim "one-click Launch again does not exist on phone" is TRUE: `SplitNewRun` (`new-run-button.tsx:59-111`) is mounted only in `SidebarContent` (`sidebar.tsx:229`), which only `DesktopSidebar` renders (`sidebar.tsx:181`); the phone returns `MoreContent` (131). The New tab calls `openDialog('launch')` (`phone-tab-bar.tsx:143`).
10. R-PAL-08 listed "clear done" as a focused-session command; it is a board action (`commands.ts:731`, `palette.tsx:296-298`).
11. R-LCH-04 and R-LCH-06 described one control twice: the "Repository" select is the workspace choice (`phone-launch.tsx:102-109`). R-LCH-04 deleted into R-LCH-06.
12. R-LCH-07: the phone list also has a `custom` entry (`phone-launch.tsx:123`) and an unusable agent is absent, not just unlabelled.
13. R-LCH-10: the launch sheet shows a text cost line, not `PerUseBadge` (`login-picker.tsx:131-132`).
14. R-LCH-02: images attach only in Enhanced mode (`run-fields.tsx:197`).
15. R-LCH-23 cited `run-limits.tsx:391-425`; the file has 132 lines. The grid is at `run-limits.tsx:113`.
16. R-LCH-27 cited `launch-dialog.tsx:484-565`, which is the notes block; the failure callout is at 615-631.
17. R-LCH-25 cited `launch-dialog.tsx:800-816` as the summary placement; 800 is the `LaunchSummary` component, placement is 657-659 and 700.
18. R-LCH-04's workspace select was a duplicate of R-LCH-06 (see 11).
19. R-SET-10 said "Enable push"; it is a checkbox, and R-SET-11 labels were "blockers / batched / all": the visible labels differ and the digest time field shows only for the daily level (`notifications.tsx:340-376`). R-SET-14 said "Link or unlink Slack"; linking is a code exchange.
20. R-SET-18 said overflow "on phone"; it is only below 640px (`memory-row.tsx:129,134`).
21. R-SET-29: "Connect my GitHub account" works only on a local gateway; hosted shows `cloudfield edge connect` (`remote-access.tsx:77-86`).
22. R-AGT-02 said "Dialog as bottom sheet"; Add agent is a full page screen (`routes/agents/index.tsx:410-418`).
23. R-ENV-02 to R-ENV-05 cited `routes/environment/index.tsx`, which holds only the route wrapper (`index.tsx:5-17`); the controls are in `terminal-dock.tsx:448-567`.
24. R-KNW-01 said "switch tabs"; there is one tab, "Rules" (`knowledge/index.tsx:60-62`).
25. R-LIN-01 said the card layout uses `useIsMobile`; it uses the container's width (`linear/index.tsx:99,170`).
26. R-INS-02 listed ranges "15m..."; the ranges are 5m, 15m, 1h (`system/model.ts:183-187`). R-INS-04 cited `index.tsx:178` for "Show all N"; that button is `sections.tsx:150`.
27. R-ONB-04 said the first-session step "mentions the Assistant on phone"; it mentions connecting ChatGPT or Claude (`first-run-step.tsx:194-199`). Assistant appears only as the layout's "Stuck? Ask Cloudfield" link (`layout.tsx:34-38`).
28. R-ONB-05/06 as first written treated the sign-in screen as a wizard step; it is a separate full-window screen with its own screens (R-ONB-05).
29. R-MBR-07 and R-MBR rows missed the Sign-ins section (link GitHub account, merge, history); added as R-MBR-10 to R-MBR-14. R-WS-12 (Questions switch) and R-ONB-08 to R-ONB-10 and R-INS-05 to R-INS-09 were also missing.
30. R-UPD-08 ("Workflow/git graph", core half, no concrete control) deleted.
31. "Not in the dashboard at all" listed install, quickstart, edge, edge-retire, networking, coordination, machines, environments as "no surface"; each has real dashboard surfaces, now stated per guide.
