# Dashboard SPA (`web/`)

The dashboard is the browser client for Cloudfield. A **workspace** is one
repository and base branch; a **session** is one agent working on its own branch
in its own sandbox, a container or virtual machine on the server. The dashboard shows a member's sessions, lets them launch,
watch, message and review them, and holds the pages for agents, files,
templates, members and settings.

It is one static bundle served through either dashboard gateway: `cfd gui`
on the user's machine, or `cloudfield-server --web-port` over HTTPS on the
server's tailnet addresses. Next.js 16.3.4 produces the static export, React
19 + TypeScript render the client runtime, Tailwind v4 and the Radix-based
primitives in `src/components/ui/` provide the components, and Zustand holds
the state. Both gateways use the shared `internal/webgate` API and WebSocket
surfaces; the server gateway authenticates each request with Tailscale WhoIs
and no browser token.

The visual contract is a dense developer workbench on neutral surfaces: in
the dark theme Catppuccin Mocha and in the light one Catppuccin Latte, each
with a sky accent and an ink primary button: flat panes, compact controls, restrained elevation and short
token-driven motion. The [design system](design-system/README.md) defines the tokens, type and motion.

The gateways and their transport boundaries are documented in
`docs/local-gateway.md`. The same bundle serves both, gating machine-local
surfaces on the capabilities descriptor while keeping shared Files,
configuration, runs and terminal surfaces available through either transport.
This guide describes the dashboard's routes, store and components.

A command the reader runs on their own machine names the client by
`useCommandName` (`src/store/hooks.ts`): the name in the local gateway's
`update.check` `update_command` (`cfd`, `cloudfield` or `aether`, whichever
that gateway proved runs its binary; `aether` is its fallback), else
`cloudfield`. A page the server serves, the Android app's page, and a command
the reader hands to an admin or runs on another computer, say `cloudfield`;
hints that take an `aether://` link say `aether`. The manual update command
is the gateway's whole `update_command`, `aether update` when it reports
none.

## Runtime boundary and commands

`src/app/page.tsx` is a minimal Next App Router page. It loads
`src/app/client-runtime.tsx`, which is a client component that dynamically
imports `src/App.tsx` with `ssr: false`. This boundary keeps the browser-only
store, WebSocket, xterm and Electron bridge out of static prerendering. The
page also renders the Cloudfield mark beside that boundary, so `index.html`
carries it and it paints on the themed background while the scripts download.
It appears after 300ms, so a fast load and the desktop launch splash normally do
not show it, and a CSS sibling rule hides it once `App` mounts its
`data-app` root. It sits outside the boundary because React replaces a
client-only boundary's prerendered content when it starts, which would
restart the fade. Next
still emits the document, CSS, fonts and JavaScript assets; the existing
client-side registry and in-memory `navigate()` state remain the dashboard's
navigation model. Next does not run in production.

```sh
make dashboard   # Bun install, then Node 22+ and next build (from repo root)
make build       # dashboard export, then the Go binaries
cd web && bun run dev -- --port 3000 --hostname 127.0.0.1
cd web && bun run test       # vitest
cd web && bun run typecheck  # tsc --noEmit
```

`bun run dev` starts `dev-server.mjs`, the development-only Node loopback
server. It defaults to `127.0.0.1:3000`, accepts `--port`/`-p` and
`--hostname`/`-H`, and uses `CLOUDFIELD_DASHBOARD` as its gateway target. The
target may be a local `cfd gui` URL or a server-hosted HTTPS dashboard;
local targets also proxy `/local`, while both targets proxy `/api` and `/ws`
with WebSocket support. The proxy preserves the browser `Host` and `Origin`
headers so the shared gateway remains the WebSocket origin boundary. Other
requests and Next HMR upgrades go to Next's development handler. The Next
Node inspector attach endpoint is unavailable through this server.

For a local gateway, run it and start the dev server in separate terminals.
The local gateway prints a tokened URL; copy its `token` query value onto the
dev URL:

```sh
# terminal 1
cfd gui --port 8080 --url

# terminal 2
cd web && CLOUDFIELD_DASHBOARD=http://127.0.0.1:8080 \
  bun run dev -- --port 3000 --hostname 127.0.0.1
# open http://127.0.0.1:3000/?token=<token-from-cfd-gui>
```

The client moves `?token=` into `sessionStorage` under `aether.token`, removes
only that query parameter from the address bar, and sends the value as a
Bearer token on HTTP or a `token` query parameter on WebSockets. The token is
minted per `cfd gui` process and stops working when that process exits.
When `CLOUDFIELD_DASHBOARD` points at the server gateway instead, the browser
sends no token: Tailscale WhoIs identifies the phone or development browser
on every request.

The address carries the route (see [URL state](#url-state) and
[local-gateway.md](../docs/local-gateway.md#running-it)).

Node 22+ is required for a hand-run dashboard build. The complete contributor
toolchain and the optional desktop installer workflow are in
[CONTRIBUTING.md](../CONTRIBUTING.md#toolchain).

## Testing on a phone

The shipped phone path is the server-hosted gateway, checked by hand as
[Testing on a real phone](#testing-on-a-real-phone) describes.

For a contributor's loop against a dashboard build that is not embedded in a
server yet, use the development server as a LAN-facing proxy to a local
`cfd gui`:

```sh
# terminal 1, on the computer the phone will reach
cfd gui --port 8080 --url

# terminal 2, with <lan-ip> that computer's address on the phone's network
cd web && CLOUDFIELD_DASHBOARD=http://127.0.0.1:8080 \
  bun run dev -- --port 3000 --hostname <lan-ip>
# on the phone: http://<lan-ip>:3000/?token=<token-from-cfd-gui>
```

- **Binding the LAN address gives up the loopback boundary for as long as
  the dev server runs.** Every device on that network can reach a proxy in
  front of a gateway with the member's authority on the linked server, and
  the local bearer token is the authentication: it travels in clear over
  HTTP, sits in the URL and stays in the phone's history. Use a network you
  trust, and stop the dev server when the session ends. The shipped boundary
  is the loopback rule in [security.md](../docs/security.md#the-dashboard-gateways);
  this is a development-time exception a contributor opts into by hand.
- `--hostname` has to be the address typed on the phone. Next's development
  server permits only localhost and the hostname it was started on; any other
  origin needs `allowedDevOrigins` in `web/next.config.ts`.
- The token is minted per `cfd gui` process, and the phone needs that one.
  Nothing else authenticates the local development proxy.
- A tunnel or proxy in front of this must preserve `Host` and `Origin`. One
  that rewrites `Host` breaks every WebSocket - the terminal, the event feed
  and the attach stream - while plain HTTP keeps working, which makes for a
  confusing half-broken dashboard.
- This serves the Next development build over plain HTTP, not the static
  export the binary embeds, and it needs the computer awake and on the same
  network. It is a contributor's loop, not the shipped phone path.

Automated phone coverage is the `mobile` Playwright project, described in
[testing.md](testing.md).

## Build pipeline and the embed

`web/next.config.ts` sets `output: 'export'` and `distDir: 'dist'` outside
development. `next build` therefore writes a static `web/dist` artifact:
HTML, `_next` assets, CSS and copied public files. There is no production Next
server or Node process in the shipped dashboard.

The Files editor and the Insights System charts are kept out of the
first-page script by `lazyChunk` in `web/src/components/lazy-chunk.tsx`.
`App` fetches them with `preloadChunks` right after the first successful
hydration, so opening a view fetches no script: on an Edge link, another app
can take over the gateway's loopback port after the local GUI exits. A chunk
that failed to load stays failed until the page is reloaded; its view shows
the import error with a Reload button, and nothing reloads on its own.

A script written in the first page's HTML that does not load would leave the
splash up for ever, and Chromium cancels requests in flight when the device
changes network. An inline script (`web/src/app/script-load-script.ts`)
hears the failure and reloads the page once, unlike a view's script above:
the app has not started. It marks the tab in
`sessionStorage` before it does, and `App` clears the mark when it mounts, so
a second failure in a row loads nothing more: the page says `Cloudfield could not load this script, so the
dashboard cannot start:` with the path of the latest script to fail and a
**Reload** button. A browser that refuses `sessionStorage` gets that message
at the first failure, and so does an address that has changed since the page
opened or that carries a fragment or a shared `prompt`: the app takes a
handed `#join=` or `#claim=` link and a shared prompt out of the address
into memory, where a reload would lose them, and one still in the address
would go to whatever answers on the gateway's port by then. A reload does not stop the page it replaces, which
can still start when the framework's second fetch of a script succeeds
first; that page finds `data-script-reload` on the document and leaves the
mark alone. Next writes its stylesheet and scripts ahead of
anything a layout puts in the head, so `bun run build` runs
`web/head-script.ts` after `next build` to move the script to the start of
the head of `web/dist/index.html`, the one page that starts the dashboard;
under `next dev` it stays where the layout renders it. The framework fetches
a script it asked for itself a second time, so `App` also removes the message
when it mounts. After that, a view's own script is `lazyChunk`'s to report.

`web/embed.go` embeds `web/dist` with `//go:embed all:dist`, which fails to
compile against an empty directory. The build output is not committed, so the
invariant is kept by two placeholder files:

- `web/dist/.gitkeep` is committed so a clean checkout compiles the Go server
  before anyone has run the web build.
- `web/public/.gitkeep` is copied into `dist` by every Next build, so emptying
  the output directory never breaks the next Go build.

`.gitignore` ignores generated `web/dist` and Next metadata while retaining
`web/dist/.gitkeep`. A binary built without running the web build serves the
gateway's "dashboard not built" response rather than a blank page.

### The web app manifest

`web/src/app/manifest.ts` is a Next metadata file, so the export writes
`/manifest.webmanifest` and links it from the page. A static export refuses to
collect a metadata route that has not declared itself static, which is what the
`export const dynamic = 'force-static'` in it is for.

It declares `display: standalone` and `start_url: '/'`, and names four icons
from `web/public/icons/`: 192px and 512px in both `any` and `maskable`. 192
and 512 are the pair Chrome and MDN document; what the installability check
enforces is lower - one `any` icon of at least 144px - so shipping both
documented sizes is belt and braces. Installing does not depend on a service
worker: Chromium's installability check no longer looks for one, and the post
announcing the removal
([update-install-criteria](https://developer.chrome.com/blog/update-install-criteria))
scopes it to installing "from the menu, since version 108 on mobile and 112 on
Desktop". The one that ships, `web/public/sw.js`, exists for
[push notifications](#push-notifications) and has no `fetch` handler: the
dashboard is never cached, because it lives inside the server binary and has
to change with it.

**Both mobile browsers read the manifest.** Safari has since iOS 11.3
(`display`, `name`, `short_name`, `start_url`, `scope`), with `theme_color`
since 15 and `icons` since 15.4, so an iPhone's standalone window comes from
the manifest, not from the layout's Apple meta tags. Those tags cover what a
manifest cannot say: the status bar style, which needs
`apple-mobile-web-app-capable` spelled out by hand because Next 16 emits only
the unprefixed `mobile-web-app-capable`. `web/public/icons/apple-touch-icon.png`
stays because Safari prefers it over the manifest icons.

The manifest's `theme_color` and the layout's viewport `themeColor` both read
`web/src/app/theme-color.ts` and take the dark value, the default theme;
`ThemeEffect` switches the page's `theme-color` meta to the light value when
the member picks light. `background_color` is the separate
`iconBackground` from that module, `#000000`, the tile of the Cloudfield
icons: an installed app's splash centres an icon on it, and any other value
would leave the icon's tile showing as a square. The splash changes to the
dashboard's own `--canvas` as the SPA paints over it.

The icons in `web/public/icons/` are the Cloudfield logo set's PNG renders,
copied unchanged from `public/cloudfield/png/` in the website repository
`3xDevOps/aether-web`: `icon-192.png` and `icon-512.png` are the mark on a
rounded tile with transparent corners, because a desktop draws an installed
app's icon as it is; `apple-touch-icon.png` is the square, full-bleed icon,
because iOS rounds it; `icon-maskable-*.png` keep the mark inside the 80% safe
zone; and `favicon-16.png`, `favicon-32.png` and `favicon-48.png` are the
small drawings on the same rounded tile, which the layout links as
`rel="icon"`. The header mark, the splash
logo and the session overview's mask are the set's SVG files from
`public/cloudfield/`, in `web/public/`. The desktop app's icons are the same
set's files, and the Android app's come from `scripts/android-icons.py`
([CONTRIBUTING.md](../CONTRIBUTING.md)).

CI installs Bun with `oven-sh/setup-bun` (version pinned in
`web/.bun-version`) in jobs that run `make build` or `make release-binaries`,
plus a dashboard job that typechecks and tests the SPA on its own.

## The three extension seams

Views and state are added without editing the shell.

**Route registry** (`src/routes/registry.ts`). A route file calls
`registerRoute('board', Board)` at module scope; `src/routes/index.ts` imports
it once for that side effect. The center view looks the current route up by
name and renders it with `route.params`. Navigation is a store action -
`navigate('run', { runId, view: 'terminal' })` - rather than a URL router:
Next supplies the document and static assets, while the dashboard remains one
client screen and every surface uses the same action. The route is mirrored
in the address bar (see [URL state](#url-state)).

**Store slices** (`src/store/`). One Zustand store composed of slice creators,
one file each (`server`, `agent-models`, `workspaces`, `runs`, `members`, `env-terminal`,
`terminal`, `board`, `palette`, `presence`, `cost`, `timeline`,
`diff`, `files`, `collaboration`, `local`, `messages`,
`sessions`, `tiles`, `ui`). A new feature adds a slice file and one spread in
`createRootStore`. Slices are typed against the whole root state, so a slice
may read another's data. Only view preferences and local progress (theme,
text size, sidebar width and collapse state, dock height, Details open and
its folded sections, terminal zoom, single-key shortcuts, diff wrap,
`activeWorkspace`, the owner filter (`ownerFilter`), each member's launch defaults and
[tile layout](#session-tiles) (how the session page is split into panes),
dismissed update versions, onboarding
progress) are persisted under the `aether.ui` key; `persistedUi` in
`store/index.ts` is the list that decides, and the key is written only when
one of those values changes. Server data is always re-fetched.

**Selectors return primitives or stable references.** A selector that builds a
new array or object on every call re-renders its component on every store
write, and under React 19 can loop. Lists of IDs go through `useShallow`
(`useRunIDs(workspace)` in `src/store/hooks.ts`); one entity is read by ID
(`useRun(id)`); a row asks for a boolean (`selected`) or its own state
(`useRunPresentation(run)`) rather than the whole `route` or run map. Derived
maps live in the reducer that changes their inputs. Session rows and board cards
are `React.memo` components; reducers replace only the record of the session that
changed, so an event about one session re-renders that session's row and card and
leaves the rest alone.

**Relative times tick on one shared clock.** `<RelativeTime at>`
(`src/components/ui/relative-time.tsx`) renders a `<time>` whose text comes
from `timeAgo` and subscribes to `useClock()` in `src/lib/clock.ts`: one
30-second interval for the whole app, running only while something
subscribes. Only the `<time>` re-renders on a tick, so "2 minutes ago" on a
board card, a session list row, a feed entry or the members and
devices views keeps moving without re-rendering
the row. `compact` renders `compactAge` instead: the same steps as `timeAgo`
in a few characters ("now" under a minute, then "15m", "3h", "2d", "1w",
"2mo", "1y"). A sidebar session row's accessible name carries the age and a
wait's "checked" age, so the row builds that name inside `useClockText`: a
tick re-renders the row only when the name changes, so a list of hundreds of
sessions does not re-render on every tick. A per-second countdown, such as a queued
message's delivery (`DeliveryCountdown`), is its own small component and
re-renders only its text.

The `messages` slice holds agent mail (`coord.messages.list`) per workspace
or run scope, merged by message ID. A view that shows a scope's list reads
it when it mounts (`useMessageList`). A workspace or thread list is dropped,
with the messages no other list holds, when the last such view unmounts. A
session's list is kept when its last view unmounts, without any read error
it held, so its Chat returns with the rows it left with. It is dropped once
the session is no longer in `runs`, whether a removal, a snapshot or a reset
took it out, and no view shows it; the tab holds one list per session it has
shown. Messages list oldest first;
those created at the same instant keep the order the server inserted them,
which it reports newest first. A `coord.message` event
carries no body, so every held scope the message belongs to re-reads its
newest page, a kept session list included: a view that mounts on one finds
it current. A scope whose first read failed is held empty so it re-reads too,
and so does a scope on screen whose first read has not answered yet: that
answer may predate the message. Two reads of one list can then be in flight:
a newest page that answers after one read later is dropped, rows and error
alike, and so is an older page that answers after a newest page replaced the
list, since its cursor continues rows the list no longer holds.
A failed read records its error only while a view shows the list.
`coord.message.acked` stamps the row. Both re-read the recipient session for its
`unacked_messages`.

**`activeWorkspace` is the scope workspace surfaces read.** It lives on the `ui`
slice and names the workspace the sidebar's session list, the board, launches,
templates, budget dialogs and the activity feed all act on. Empty means "all",
which is what the board falls back to before hydration has named one.
`setActiveWorkspace` carries an open `workspace` route along with it, so the
switcher can never say one workspace while the view beside it acts on another,
and `navigate('workspace', ...)` makes the workspace it opens the active scope
for the same reason.
Member configuration is account-scoped and does not require a workspace.

The last selected workspace survives reopening. Browser and server-hosted
dashboards use the `aether.ui` local-storage preference. The local gateway also
stores it through `workspace.selection`, keyed by server address and member,
because the desktop app's ephemeral port changes the browser origin on each
launch. Startup restores this value before choosing a fallback; a selection
made while startup is loading takes precedence. A failed preference read shows
the gateway's original error in a toast without blocking workspace and run
data: the current valid selection or normal fallback still applies.

Derived data (the session groups, the flat session list, the Needs you counts) lives
in `src/store/selectors.ts` as pure functions over a `StateContext`
(`stateContextOf` in the same file), wrapped by memoizing hooks in
`src/store/hooks.ts`. Selectors that build new arrays must not be passed to
`useStore` directly. A view that owns its own derived shape keeps it beside
the view instead (`src/routes/board/selectors.ts`). `useRunInput` combines
structured native requests and unanswered teammate
questions for the request indicator; the session's state comes from
[Session state](#session-state).

**Slots** (`src/components/slots.tsx`). Where a route registry is too coarse -
something belongs *inside* a surface another ticket owns - the surface renders
`<Slot name="..." />` and contributors call
`registerSlot(name, id, Component)` at module scope. Registration order is
render order, `id` keys the render and makes a double registration an error.
The slots that exist:

| Slot | Props | Where it renders |
| --- | --- | --- |
| `card:meta` | `{ run }` | the session card's footer, after the owner avatar and diff counts |

Its contributors are the file-overlap chips (`routes/diff/conflict-chips.tsx`),
the sync badge (`routes/run-sync`). `card:meta` content renders inside
`CardControls`, above the card's open target, so its links and buttons stay
interactive. Keep it to one short item per contributor: a count or a word,
with details behind a popover.

## Shell

`src/components/shell/` is the shell: a branded navigation header above one
sidebar and one content area, with the desktop window bar above them in the
desktop app. `AppShell` (`app-shell.tsx`) mounts it once, together
with the shell-wide hosts: the command palette, the dialogs the store opens
(`components/palette/dialogs.tsx`: launch, message, forward, close, archive
and free), the shortcuts dialog, the updates dialog (`UpdateCenter`), the
connection announcer, the shell keys (`useNavShortcuts`), the team
refresh (`useTeamRefresh`) and `AppBadge` (`lib/app-badge.ts`), which sets the
installed app's icon badge to the Needs you count while push is on, in any
layout, and clears it when the shell unmounts. It does nothing in the desktop
app, which badges itself.

### Sidebar

The sidebar (`sidebar.tsx`) is a `nav` named "Cloudfield", 260px wide by default
and resizable from 220px to 400px; older saved widths are clamped. `Mod+B`, the
**Hide sidebar** button in its header and Enter on its splitter hide it
completely; the content view's header then shows **Open sidebar** at its left
edge, and on a session page the first tile's strip does
([Session tiles](#session-tiles)). Hiding or showing it hands focus to the control that reverses it. From
top to bottom:

1. **Workspace switcher.** The switcher
   (`workspace-switcher.tsx`) shows the active workspace's name and base
   branch, and the total Needs you count across every workspace. Its menu
   lists each workspace with its own count, **All workspaces** (the
   `overview` route), **Manage workspaces** and **Workspace settings** (the
   workspace page). With one workspace and no `workspace.list` method it is a
   plain label.
2. **New session**, the only filled button in the shell, for a member who may
   launch. A slanted cut splits it in two. The left half, **New session** (`n`),
   opens the New session page (the `launch` route) in the main area, and shows
   as the current place while it is open. See [the forms](#the-forms) for how it
   is left and how drafts resume.
   The right half appears once a launch choice has been saved. It shows the
   saved agent's glyph and launches that agent, mode,
   model, account and fallback at once with no task and with `children: "on"`,
   so subsessions are allowed whatever your Settings choice (`quick-launch.ts`).
   Hovering or focusing it slides out the saved choices.
   A Background launch needs a task, so that half opens the panel instead, as
   it does when the saved choices name an agent or model the account cannot
   use. The panel's **Subsessions** switch follows your Settings choice and
   sends `children` only when flipped, for that session alone; it is off and
   disabled for a Background session. While it is on, **Subsession agents**
   (`subsession-agents.tsx`) opens a menu of checkboxes, one per installed
   agent with its accounts under it when it has several, each with its login
   state; a change saves the member setting at once with `child.settings`
   `choice`, one save after another, and **Settings → Subsessions** shows the
   same menu. An account whose agents could not be listed is named, with the
   server's error, below the row (`choices_error`). On a server with
   `branch-start`, the selector opens a searchable popover, or a sheet on
   phones. **Continue** keeps the selected branch name; selecting a PR continues
   its head. Neither pushes. **New branch name**, empty by
   default, sends what is typed, trimmed, as `branch` on `run.launch`, as the
   whole branch name; no prefix is added. Left blank, the agent
   [names the branch](../docs/coordination.md#name-the-session-branch). A name the
   server refuses shows its error under **Launch failed**. While the page is open it calls
   `workspace.mirror.warm` for its workspace, once when the panel opens or
   the workspace changes and at most every 5 seconds as the task is edited
   (`launch/warm-base.ts`), so a launch right after typing starts from a
   source mirror the server has just refreshed and does not wait for the
   upstream. One call runs at a time, and after one fails the page makes no
   more until the workspace changes or the page is opened again. Nothing is
   shown; the launch reports a source that cannot be fetched.
   **Needs you** (`needs-you-button.tsx`) sits between **New session** and
   the **Assistant** button, for every member whose gateway has
   `attention.list`, so a member who cannot launch keeps the row for it. It
   is a square bell icon button like the **Assistant** button. A corner
   badge, drawn as the phone tab bar's, carries the count the Needs you group
   below shows ("99+" past 99), and nothing at zero, so the row never changes
   width; its name is "Needs you, N waiting". It opens the `needs-you` route
   and is current there (`aria-current="page"`, selection fill), where
   pressing it again does nothing. While the sidebar is hidden it sits in the
   top bar's first row, before the **Assistant** button.
3. **Search and the owner filter**, one row for every member. **Search**
   is a button drawn as a field that opens the command palette and shows
   its shortcut when the row has room. The **owner filter**
   (`owner-filter.tsx`, a select named **Session owner**) lists
   **Everyone**, you as "<name> (you)", then the other members by name, each
   with their avatar; pending members, whom nobody admitted, are not listed. Until
   the chosen member's record has loaded, the button shows the people icon
   and no name. Choosing a person shows only their sessions under Working and
   Finished, here, on [Home](#home-page) and on the phone's Sessions tab,
   which carry the same control in their headers. Needs you still lists
   everything that needs you. The choice is a member ID (`ownerFilter`,
   persisted); a session whose owner merged into that member counts as
   theirs (`ownedBy` in `src/store/selectors.ts`), and once `member.list`
   has loaded, an ID that names no member reads as Everyone
   (`ownerFilterOf` in `src/store/hooks.ts`).
4. **Sessions** (`sidebar-runs.tsx`), a `region` with three groups, **Needs you**,
   **Working** and **Finished** (see [Session state](#session-state)), each an `h2`
   holding an `aria-expanded` disclosure button, a chevron that turns a
   quarter and the count in a `CountBadge`; the count stays in the button's
   name. Every group starts expanded and lists all
   of its sessions; a group
   closes only when its header is pressed, and the list fades back in when
   the viewer reopens it (rows never glide their height, and a group that
   mounts with hydration does not fade). Until the first sessions arrive, six
   row-shaped skeletons stand in for them after ~200ms, announced as
   "Loading sessions". Needs you lists every workspace; a row outside the
   selected workspace leads with that workspace's name. Working and Finished
   list the selected workspace, narrowed by the owner filter. When the filter
   leaves nothing listed but Needs you, and none of its rows in this workspace
   is the chosen person's, while the workspace holds someone else's session, it reads
   "No sessions of Bob here." ("No sessions of yours here." for you) and
   **Show everyone** clears the filter. The region
   scrolls on its own, and while more rows sit below the fold its bottom edge
   fades out. The sidebar never collapses on its own at narrow widths; the
   splitter and `⌘B` stay the reader's call.
5. **Manage workspaces**, **Members** and **Settings**, for every member.
   Home through Activity live in the header instead, leaving the sidebar's
   height for sessions. The current destination carries
   `aria-current="page"`; a workspace's own page keeps **Manage workspaces**
   current. Gates come from `src/lib/surfaces.ts`, which also feeds the
   palette's Navigate group; its `link` entry (Onboarding, opened from
   **Settings › General › Setup guide**) is reached only from a link.
6. **One update notice row** when a server, CLI or desktop update exists, for
   example "Server 0.5.3 is available · Update"; see
   [Update prompts](#update-prompts).
7. **Footer**: the member's avatar (a neutral glyph before the computer is
   linked) and name; the avatar's ring shows the connection (whole when Live,
   cut into strokes while it reconnects, a hairline with muted initials when
   offline), and its word ("Live", "Reconnecting", "Offline") is in the
   button's name and tooltip.
   Its menu holds **Profile** (a dialog: display name, colour, git identity
   and agent account sharing; see [Members, devices and
   Profile](#members-devices-and-profile)), **Keyboard shortcuts**, **Theme**,
   **Check for updates…**, on the local gateway a **Server** group, and a
   **Team** line with who is online and the spend against workspace
   budgets. The button's second line names the server the gateway is on.
   **Server** lists every saved server once (`savedServers` in
   `web/src/lib/saved-servers.ts`: a server saved both as the top-level
   link and under a name is one row under the name, and an unnamed one is
   labelled by its address), with the one the gateway is on checked.
   Choosing another calls `link.switch` and reloads the dashboard; a
   refusal is a toast with the gateway's words, and an unsaved file edit
   refuses the switch before the gateway moves, since the leave warning
   would stop the reload. **Link another server** opens the
   [sign-in screen](#sign-in-screen) where the gateway serves
   `edge.link`. A button with more than one saved server
   carries the workspace picker's up-down mark. While the server is
   unreachable the group stays in reach wherever the shell does (a saved
   page is painted), because the gateway answers it, not the server.

A session row is a 28px `ListRow` (44px on a coarse pointer). From the left: a
static `StatusMark`; the owner mark, a 6px right-pointing triangle filled
with the colour of the session's owner (`member_id`, not the agent account and
not the controller); the title; the row's age; the agent's monochrome glyph;
and the avatars of whoever is on the session. The age is the compact form
("15m", "3h", "2d") of the time the explorer sorts by: when a queued message
or a teammate's question was sent, once the session's room is loaded in this
tab, else the session's last status change
(`since` on the row, `src/store/selectors.ts`). A permission request or
question can open during a running turn, which changes no status, so a row
waiting on one counts from the record's `needs_you_since`, the opening of the
oldest request it lists. The store keeps that time with the requests it was
read with: a `run.input` event that leaves requests open whose time the store
does not hold reads the session before it applies them and takes the time only from a read
of the same requests (`id`, `session_id` and `kind`). A read of other requests
keeps the held time, and one of the same requests never moves it earlier: an
id can return for a later dialog. A server that sends no `needs_you_since` leaves the
status change, and a resume, which brings no `run.input`, reads a session the
store holds without one. The board card, the row's hover ("Waiting since"),
the All workspaces list, the session header and its tab show the same time
(`useRunSince`). Only a snapshot without
`status_changed_at` (see [Session state](#session-state)) leaves an estimate of that
change, which counts a live session's age from its start until its next status
event. The title truncates before anything to its right does. Paused, finished and other
members' working rows recede: their title, workspace prefix and time are in
`text-recede`. Every other row's title is weight 500 in `text-unread`, 3:1
darker than a receding title in light and 2:1 brighter in dark. A selected
or dragged row keeps its usual colors.

**Who is on a session** is every member with a terminal or an Enhanced session
attached to it, the viewer included: the `watching` lists of
`presence.roster`, which covers every workspace (`runWatchers` and
`runPeople` in `src/store/presence.ts`). Their avatars stack at the row's
right edge and the age and the glyph move left to make
room; a session nobody is on reserves none. A root with subsessions shows a
`Network` glyph and their count before the agent glyph, and its name adds
"2 subsessions · 1 working"; its subsessions list under it. Its owner mark
folds the subsessions for this browser session only and points down while
they show; they start open, and the first child to arrive opens with the
mark's turn animation. Folding keeps
subsessions that need you visible. The first avatar sits whole at the edge and
each one after shows from behind it, to its left. First is the
session's controller. While nobody holds control it is the last controller, if
they are still on the session. The rest follow by name. A row draws three
avatars at most: a fourth person turns the stack into two avatars and `+2`.
While a Needs you row shows its action the stack steps aside for it, so the
title keeps its room.

**Session details.** Resting a mouse on a row for 400ms opens a box docked to
the row's right edge (`run-details.tsx`): the whole title, the state's
reason, the workspace, the agent and mode, the branch, a root's subsession counts, when the session started, when it last changed if that is later,
its owner, the account it is on in the header's words when it is on an added
login, a default login billed per use, or a fallback (from a server with the
`logins` feature, or for a run that carries a login), with the **Billed per
use** badge on a login billed per use, and the people on it with the
controller marked **Controlling**. The row itself names no account and
carries no badge.
A live session nobody controls says so above them and names who had control
last, when the server knows. Moving to another row swaps the box without
the delay or the animation. The box takes no pointer events, closes when the
row is pressed, scrolled or left, and gives way to the hint of a button
inside the row. It does not open on keyboard focus, on a coarse pointer, or
under 768px, where the sidebar is a sheet. It replaces the row's native
tooltip.

The title is whole up to 120 characters, where the task fallback and the
server's provisional title stop; an agent's own longer title is cut there
(`clipLabel` in `src/lib/status.ts`). The box cannot scroll, so it lists
seven lines of people at most and ends the list with a count of the rest
("and 16 more"). Under a 120-character title, with every other part at its
tallest, that fits a 600px-tall window at the Default and Large text sizes;
Larger keeps six lines. A box still too tall for its window gives way in
order: people, a line at a time down to a bare count ("22 people"); then
the reason, to one line; then the title, to three.

The row's accessible name starts with the state word, then the workspace
when it is another one, the title, the reason, the age in words, whose session
it is, who controls it and who else is watching ("Working · rewrite the
checkout flow · Agent working · 15 minutes ago · Bob's session · Vera controls ·
you watching"). Its description is the exact time the age counts from.

A Needs you row offers the condition's primary action on hover, focus and a
coarse pointer, the same one its board card shows (see [Home page](#home-page)):
**Reply** opens the session's Chat view with the composer focused, and every
other action goes to the view the condition names. A row whose session can
resume ([the Resume rule](#commands-and-the-palette)) offers a small
`secondary` **Resume** the same way, in place of the row's time and
indicators: a button drawn beside them leaves a title no room in a narrow
sidebar. On a coarse pointer it shows at rest as a `link`, which keeps its
44px tap area. It takes
no tab stop, so keys reach **Resume session** through the row menu. Where the
row's action is a plain **Open**, Resume takes its place: the row itself opens
the session.
Session rows share one tab stop (roving `tabindex`);
Arrow keys, Home and End move within them. `j` and `k` move from anywhere (starting at the open
session), and `u` opens the next session that needs you, oldest first.

A Finished or Failed row does not recede while no member has opened its session
since it finished (`finish_unopened`, see [Session state](#session-state)): its title
stays `text-unread` at weight 500 and its accessible name says "Not opened yet" before
the age. A finished subsession listed under its parent follows the same rule. Once
any member opens the session, the row recedes in every member's dashboard.
An interrupted session, or a failed one with no report from its agent, is
listed in Needs you instead while it is unopened, as the server's `ended`
item is ([Session state](#session-state)).

Every subsession in the list is indented beneath its parent and joined to it
by tree connectors: a vertical trunk under the parent's status mark and a
horizontal wire into each subsession row
([Session rows](design-system/layout.md#session-rows)). A subsession that finished
with nothing left for a person leaves the list: one that reported success
(**Finished: reported to its parent**) or ended `completed`, `merged` or
`abandoned`, such as one its parent stopped. Its parent's last nested line
counts them (**3 finished**, outside the chevron's count) and lists them in place until **Hide finished**,
for this browser session only; the one that is open lists there regardless.
That count is the server's: it includes the finished subsessions the store
has not read, whatever their outcome. Opening the list reads 100 of them,
the failed ones first and then the newest, and **Show older (n)** under it
reads the next 100; a failed one moves up among the listed subsessions once
read.
Under **Finished**, whose badge counts every finished row of the workspace
(the chosen person's under the owner filter), **Show older (n)** reads the
next 100 rows. The group stays while rows are left to read, even when the
owner filter hides every row held.
The parent's count and its Details (**Subsessions**) still include them. One that failed, was interrupted or
needs you stays listed, and a finished one returns while it works again. The
session stays open either way (`settled` in `src/store/selectors.ts`). The owner filter also filters
these subsessions under Working and Finished; Needs you keeps the whole tree
visible. Selecting a session row opens that session, from anywhere on the row
outside its buttons. The whole tree sits in
Needs you while any member needs the viewer, but only those waiting sessions
contribute to that group's count. Relationships come from the session snapshot's
`parent_run_id`, not task text.

On a desktop window with a fine pointer a row also arranges the
[session tiles](#session-tiles). **Open to the side**, a button shown on
hover, and `Mod+Enter` on a focused row open the session in a new tile right
of the focused one, or as a tab of it when there is no room. A row dragged
with a mouse or a pen drops onto a tile. A row whose session is the active
tab of a tile on screen carries a 2px sky bar down its left edge and has
square left corners, so the bar meets the selected fill; the selected row
(`aria-current="page"`) is the focused tile's session.

On a desktop layout a right-click on a row, or the Menu key or Shift+F10 on
a focused one, opens that session's menu at the cursor without opening the
session. It is `RunActions` with `row`, one for the whole list (`RowMenuHost`),
so it and its confirmation outlive a row that moves to another group. The
session's name comes first, then **Close session…**, **Kill session**,
**Delete session** and **Archive session** or **Restore session**, then
**Open to the side** where tiles are offered, then the other verbs of the
session's [More](#header) menu, with **Send a message to the agent…** and
**Hand off…**, then **Copy session ID**. The row keeps its hover fill while
its menu is open, and focus returns to it when the menu or its dialog
closes. Shift+right-click and a touch long press keep the browser's own
menu.

### App header

`top-bar.tsx` is a `banner` at every window width, padded by `--safe-top`.
Its first row, 40px tall, starts with **Home**, **Agents**, **Environment**,
**Files**, **Memory**, **Templates**, **Insights**, **Activity** and **Linear**
(once the member saved a Linear key) in `nav` "Main navigation", then,
while the sidebar is hidden, the **Needs you** and **Assistant** buttons. The
Cloudfield mark ([Top bar](design-system/layout.md#top-bar)) and the server's release tag sit
at its right end, before the desktop
window controls. The tag is the release `server.info`'s `server_version` is
or descends from (`v0.9.0-beta.2` for `v0.9.0-beta.2-45-g1a2b3c4`), or `dev`
for a build from no tag; hovering it shows the whole version. These use the sidebar's `ListRow`
styling and current-page selection. A `ResizeObserver` measures the row and
its buttons, including font and text-size changes. Destinations that do not
fit move into **More navigation**, a click-to-open menu; Home
never moves into it. The current page's selection is one `SlidingIndicator`
that glides between buttons; it sits beside the list, not in it, so the
overflow measuring still counts only buttons, and it hides while the current
page is in **More navigation**. Gateway capability gates still apply. Hidden buttons
are inert and excluded from the accessibility tree.

Under 768px the header is one 48px row: the view's title and **Search**. On
a session page the title is "Session", because the session header under it
already shows the session's title. A connection problem is one line under the
row. On a phone the view's own header keeps only its actions, and its `h1`
stays for screen readers. The header's measured bottom edge sets
`--app-header-bottom` for the command palette's position and height limit.
Navigation moves to the [phone tab bar](#phone-layout).

### Phone layout

Below 768px (`mobileScreen` in `src/lib/breakpoints.ts`) the shell adds a
bottom tab bar, `phone-tab-bar.tsx`, a `nav` named "Main navigation". Desktop
is unchanged. The tabs are at least 44px square, and the bar pads itself by
the bottom and side safe-area insets, so `main` does not pad the bottom on a
phone. Its measured height sets `--phone-tabs-height`, which keeps toasts 8px
above it. On a touch screen the bar hides while the soft keyboard is up: a
text field other than the terminal's has focus and the visible viewport is
more than 150px shorter than the tallest it has been at this width. Android's
Back and iOS's Done close the keyboard without a blur, so focus alone would
keep the bar hidden. With more than one workspace the header shows the active
one's name, muted, after the title.

| Tab | Opens |
| --- | --- |
| **Needs you** | the `needs-you` route; its badge counts what asks you |
| **Sessions** | the `sessions` route: **List**, the sidebar's session list at full width, or **Lanes** ([phone lanes](#lanes)), chosen by a **Sessions view** switch in the top bar beside Search; the choice persists as `sessionsLanes`. Current on a session, the board and All workspaces too |
| **New** | the New session page ([the forms](#the-forms)); named **New session**, current while that page is open, hidden if you cannot launch |
| **Assistant** | the assistant, full screen, with the desktop button's stroke and name |
| **More** | a bottom sheet, a `dialog` named "More"; the tab is **More pages** |

On a phone the Sessions list is regrouped by `attention.list` (`byAttention`
in `src/routes/needs-you/attention.ts`): its Needs you group has the badge's
count and order, and a session the server lists as finished moves to the
review group, newest change first. A session only the dashboard's copy of the
rule puts in Needs you stays listed, last, and is not counted. The session
list, here and in the desktop sidebar, reads the session of each `ended` item
that the store does not hold, with the sessions it is listed under
(`useEndedRuns`), since a session the server ended may be older than the
first page of finished sessions a load reads, or a subsession. A desktop
window that has not read `attention.list` reads it once for this, and again
when a session ends, reopens or is archived or its kept checkout changes
(`useKeptRefresh`), since only the list groups subsessions' kept checkouts
under their ended parent. A read
that answers after the run list was replaced (a change of access) or the
identity changed is dropped, and one that answers after a
`run.finish_opened` for its session leaves the session opened. An archive
clears `finish_unopened` in the store, as the server does.

A phone that opens the dashboard with no `run` or `page` in the address lands
on Needs you (`initialRoute` in `src/lib/url-state.ts`; Back to such an
address does too), or on onboarding on a
first visit, as the board does on desktop. Every other link still opens its
own page. The board is in More, and on a phone its address carries
`page=board`, so a reload stays on it. A gateway without `attention.list`,
whether it does not list the method or answers `-32601` for it, has no Needs
you tab, and its landing page redirects to the board. The Sessions route
exists only on a phone; a wider window redirects it to the board, whose
sidebar has the same list.

A phone screen has one filled button. A page whose own action is filled calls
`useHeaderPrimary(shown)` (`src/store/hooks.ts`) while that action shows; the
`ui` slice counts the holders in `headerPrimaries`, and while the count is
above zero the **New** tab drops its filled pill. The holders are a session
header with a primary action, Environment's **Open** or **Save environment**,
onboarding, Files with a file open, Memory with **Add note** or **Replace
note**, and the Changes view's **Publish…**.

**More** holds the workspace switcher, whose needs-you counts come from
`attention.list` too, every page the desktop header and sidebar link to
(Board, Activity, Insights, Memory, Files, Environment, Agents, Templates,
Members, Settings, Manage workspaces) in a list that scrolls, the
update notice and the profile footer. A tap outside, Escape or any navigation
closes it, and navigation moves focus to the new view's heading. `Mod+B` opens
and closes it; every other shell key stands down while it is open.

**Needs you** (`src/routes/needs-you/`) reads the server's `attention.list`
([local-gateway.md](../docs/local-gateway.md#methods-for-an-external-assistant)), not
the dashboard's copy of the rule. It reads it again within 250ms of any change
to a session's status, state, review, outcome flag, `finish_unopened`, pause,
requests, room messages and their decisions, or controller, on a
`run.finish_opened`, `run.outcome_seen` or `run.pr` event for a session the
list names, which the store may not hold, after a reconnect, and each time
the page opens. One read runs at a time; a change during it asks for one more.
A different member or server clears the list. While the page shows a saved
snapshot and the list has not been read, Needs you lists the saved sessions the
dashboard's own rule puts in Needs you, to open but not answer. A failed read
shows its own error unless the saved-state banner already shows one. The badge counts the same list's
requests, plus the merge proposals to the viewer and the [mentions](#mentions)
of them, as the sidebar's Needs you
does; the proposals' board cards (`MergeProposalCard`) sit above the session cards. Cards are ranked by kind in
the order the server checks them (`needsYouConditions` in
`src/lib/needs-you.ts`): permission, question, queued message, room question,
conversation, disconnected, blocked, needs input, failed, ended, and a kind this dashboard
does not know last. An `ended` card has the Interrupted tone, the server's
reason and **Open**; one whose 7 days ran out leaves at the next read. A dashboard older than the `ended` kind shows the card
in the Needs you tone after every other card and counts it in the badge, but
its desktop sidebar does not list the session, its phone list counts it with
no row when the session is not loaded, and opening the session does not read
the list again, so a phone's count can stay until the next change. Within a kind the server's order holds, oldest first. Each card is
a `RequestCard`. Its title, at most two lines, opens the session's view the
condition names; the request's detail is clamped to five lines with **Show
more**. Then comes its inline answer:

- A permission with `allow_once` and `reject_once` options, each id held
  by that option alone, is answered on the card; one whose id another
  option shares shows only the condition's button, which opens the
  session. Commands are answered on the page, everything else is reviewed
  where its preview is: an agent's request to run a command (`toolRequest`
  in `routes/run/auto-allow.ts`, of a kind in `pageAnswerableKinds`, which
  is `execute` alone) whose title the card shows shows **Review in
  session**, then **No** and **Yes**. A read, search or fetch can name its
  real path only in the tool call's locations, so it is reviewed too, as
  is an edit, delete, move, think or other call, a request whose title the
  card does not show (empty, only spaces, the server's "Permission
  requested", or a title the reason already holds), a plan approval or
  another change of mode, and a request from a server that sends no
  `tool_kind`: they keep **Deny** and **Review**. Both Review buttons open
  the session's view with the request's id in the route's `request`
  param, and its dock starts on that request once the stream has caught
  up, or says "The request you
  opened from Needs you is no longer waiting." When `alwaysOffer` finds the
  session's record in the store a running Enhanced one on a server with
  `auto-allow`, Cloudfield's [Always allow](../docs/local-gateway.md#always-allow)
  choices follow No and Yes, the same `AlwaysAllowChoices` group the
  session's card shows (`stacked` here, so each choice keeps its own line
  at every width): **Always allow in this session**, and for the member who
  launched and owns it **Always allow in all my sessions**, each with its
  scope under it and one line on what still asks. An always answer sends
  `run.input.respond` with `always` and `client: "dashboard"`, then reads
  the run, and after "all my sessions" the launch defaults. The toast says
  only what those reads verified: Always allow on in this session when the
  fresh record shows it; for "all my sessions", that the member's setting
  is on for the sessions they launch when the fresh launch defaults say
  `allow`; that this session still asks when its record does not show it;
  otherwise where to check (the session's Details, or Settings > Launch).
  When an earlier answer won, it says Always allow was not turned on. A
  failed always answer says the state is unknown, reads the run, and locks
  the card until an `attention.list` read that started after the answer
  succeeds (`freshAttention`); a read already in flight does not count.
  While that read fails the card says so and offers **Read again**. Each
  request's refusal lives with that request (`InlineAnswer`, keyed by it),
  so a late failure never shows on, or clears, the next request. A sudo
  request's title is the whole command, so it shows **Deny** and
  **Approve** (the session's own `DecisionButtons`). Every answer sends the
  request's id and that option, so a tap that lands after the request
  changed decides nothing else, and none is sent from a painted snapshot.
  The agent's own allow always is not offered. A Standard session's
  permission has no options and opens the terminal instead.
- An Enhanced session's question shows its form and its options, answered the
  same way. A link question opens the session.
- A turn that ended asking (`needs input`, the condition's **Reply**) shows
  **Reply…**, which opens a focused text field; **Send** or `Mod+Enter` sends
  `run.inject`. The field scrolls into view above the keyboard, and the list
  pads by `--keyboard-inset` for iOS, whose keyboard leaves the layout tall. A
  room question replies with `run.room.post`, correlated to the question. A
  retry of the same text reuses its idempotency key; a reply not sent or
  uncertain keeps its draft.
- Everything else has one button that opens the session. Where the session
  can resume, **Resume** joins it, or replaces a plain **Open**, since the
  card's title opens the session. On a phone the two share the row.

Setup notices the board shows, such as letting agents use Docker, sit above
the cards. While the first read is in flight two skeleton cards show; a failed
read is a failed-tone callout with the server's error and **Retry**, and the
list and badge keep their last values. `already_answered` shows "Already
answered: an earlier answer won". Once the server takes an answer the card
says **Answered** until the list drops the request, so a second tap is never
sent. While another member controls the session, a permission or question card
names them and offers only the session, because `run.input.respond` would
refuse with `-32003`. Any other refusal shows the server's error on the card.
Below the cards, **Finished: review the result** lists the `ready` items as
plain rows. They never count toward the badge and have no Mark complete;
opening one opens the session. A row whose session the store holds shows
**Resume** where the session can resume.

On a gateway with `question.history` the page has two tabs under its header:
**Waiting**, everything above, and **Past questions** (`history.tsx`), which
holds questions only, not command or merge approvals. **Waiting**
carries no count, since the **Needs you** button counts sessions, not
requests. The tab is the route's `tab` param
(`/?page=needs-you&tab=history`), so Back and a reload keep it; a link with
a question id opens **Waiting**. An empty **Waiting** offers **See past
questions**. **Past questions** reads `question.history` when it opens and
again on each `run.question` event while it shows: the closed questions of
the viewer's sessions, newest closed first, under day headings (Today,
Yesterday, then the date, with the year only outside the current one). Each entry has the agent's glyph; a muted line with the session's
title, which opens the session, and when the question closed, relative
under Today and the clock time under any other day; the question's text,
clamped to three lines with **Show more**; and one line, led by a status
mark, on what was decided: "You answered: <label>" (another member's name
for theirs, the words for an answer in words, "through <name>" with the
server's `answered_through`, a connector or the Assistant's grant); an
answer after the default, with the default it took; "Went ahead on its
default: <label>"; who dismissed it; "Not answered here: the session got a
prompt or reported again" for a superseded one; "The session withdrew it"
for a withdrawn one; any other state as the
server names it. "Its pick: <label>" follows, muted, when the session
picked otherwise. An answer has the done tone, a default the held tone,
and a question closed without an answer the closed tone. There are no
answer buttons. **Load more** reads the page after the last one's `next`,
and a read on an event keeps the older pages already loaded, less any
question the fresh page moved up. Two skeletons show while the first page
loads; a failed read is a failed-tone callout, "Could not read past
questions", with the server's error and **Retry**, and a server that
answers `-32601` gets "This server does not keep past questions" with the
server's error and "Update the server to see them." A read that answers
after the member or server changed is dropped. A gateway without
`question.history` shows the page as one list, without tabs.

### Mentions

`attention.list` also carries `mentions`, the unseen messages that mention the
viewer, oldest first; an older server sends none. They are a list of their
own: a mention adds no card to the board, changes no session's state and is
not in a workspace's count in the switcher, which counts sessions. Every
total counts it: the page's **Waiting** tab, the tab of the top bar and of
the phone, the app badge, the sidebar's group and the status pill. The
sidebar's groups read it from `mentionCount` in the store, which
`needs-you/attention.ts` keeps in step with the list. A mention alone keeps
the Needs you group on screen, as a merge proposal does, and neither the
owner filter nor the workspace hides it.

The page shows them as **Mentions**, after the requests and before
**Approvals**, one `MentionCard` each, and the status panel shows both the same way
(`HeadedList`, `src/routes/needs-you/headed-list.tsx`).
The `J` and `K` queue holds only requests. The session list ends its Needs
you group with a **Mentions** sub-group whose rows are part of its arrow keys.
`MentionText` (`src/components/mentions/mention-text.tsx`) draws a message's
text with its chips from the stored ranges.

- **Live.** The private event `room.mention` carries no text. It bumps
  `mentionEvents`, on which a phone's feed and an ordinary desktop window
  (`useQuestionRefresh`) both read the list again. A session deleted, archived
  or back from the archive takes its mentions along without that event, so
  those bump it too, and both read again when access changes.
- **Seen.** Landing on the message and **Mark as read** mark it, and so does
  reading it where it is. `MessageText`
  (`src/components/mentions/message-text.tsx`) draws the text of a note, a
  question, a reply or a message to the agent everywhere but in a list of
  mentions. While it holds a mention the viewer has not seen, it marks it on
  their next pointer move, wheel, touch or key press during which the middle of
  the text is the topmost thing at its place on the page. So a note that is
  scrolled away, folded, in a view or panel behind another or under a dialog
  does not count, and neither does one that was only drawn. One the server
  refused to mark is left to **Mark as read**. `markMentionsSeen` is the one
  write. The mention leaves every surface at once, and `run.room.mention_seen`
  tells the server. A read that started before the mark and answers after it
  brings nothing back, since nothing makes a mention unseen again. When the call
  fails the mention returns with the server's error on its card; a sidebar row
  says it in a toast.
- **Opening one** (`openMention`) goes to the session with `message` and
  `kind` in the route and the [address](#url-state). The focused frame reads
  them once: it puts them in `messageLandings` (`landOnMessage`) for whatever
  draws the message to serve, replaces the address without them, and opens
  Details, or for a message in the chat (`steer_request`) closes the panels that
  cover Chat. So Back and a reload do not land again. A session the store does
  not hold keeps them in its address until it has loaded.
- **Landing on a note** (`useMessageLanding` in `src/routes/run/note-landing.ts`)
  is served by the **Notes** of the tile the route opened, once its panel shows.
  The thread shows every loaded note, **Done** too when the note is there. A
  note it does not hold is looked for in a fresh read of the newest messages,
  then in older pages one at a time; a failed read waits for its **Retry**. The
  row that draws the note then centres itself in Details' own scroller, takes
  focus and wears `--selection` for 1.6 s (`flash` in `src/lib/motion.ts`, as on
  the Memory page). The person's own wheel, touch, press or key gives a
  pending jump up. Once every page is read without it, or when it was deleted,
  **Notes** says "This note is no longer here." until **Dismiss** or the next
  landing. That marks nothing seen: a link can name another session's message,
  and the server lists no mention of a deleted one.
- **Landing on a chat message** is served by the Chat of the tile the route
  opened, once no view or panel hides it, through the same hook. The row needs
  the message, which `run.room.list` pages, and its place in the agent's log,
  which `run.acp.history` pages apart. Chat reads the message first, then the
  log until it reaches back to it. Meanwhile it holds the list at its top, where
  **Loading earlier…** shows. The row then centres in the room above the message
  box, or starts at the top when it is taller, takes focus and its bubble wears
  `--selection` as a note does; a clamp that hides the viewer's name in it opens
  (`LandedRow`). Chat no longer follows the end. When the landing is near the
  end of a running turn, the reply does not push the message away, and **Jump to
  latest** shows once something is below it. The person's own next message pins
  Chat to its end again, unless they scrolled away first. A message that is
  nowhere, or that its author took back, leaves Chat at its end under "This
  message is no longer here.", and marks nothing seen. Trace's **Show in Chat**
  ends the same way, at a row the store always holds.
- **The message box** of an Enhanced session offers people beside files
  ([Chat view](#chat-view)). A message with a mention goes to the agent and the
  teammate alike.
- **Notifications.** `internal/push/mentions.go` pushes each unseen mention
  under a tag of its own, by the rules of an Assistant card
  (`internal/push/cards.go`), and links to the address `openMention` goes to.
  The tag is `mention:` and the id of the message the mention was made in
  (`first_message_id`), so a message that takes over a mention does not notify
  again. Push reads the newest 100, as `attention.list` does, and the ids of
  all: one that newer ones crowd out keeps its notification and does not notify
  again when it is back. The desktop shell shows its own; see
  [Push notifications](#push-notifications).

### Phone session

On a phone a session opens full screen: the `run` route renders no top bar
and the tab bar hides, so the shell pads the top safe area (above the
reconnect banner) and `main` the bottom and side ones.
The header (`routes/run/phone-header.tsx`) is one 48px row: **Back**, the
title with its protection lock, a state line (status mark, state, agent and
mode), the header's primary action when there is one, and **More**. Under it
the tabs **Chat**, **Terminal** and **Changes** fill a 44px row; a Standard
session orders them **Terminal**, **Chat**, **Changes**. **Changes** carries
the muted `+N −M` of the latest snapshot, unless it was truncated, and drops
it below 400px while a fourth tab shows. The lead pull request, with its checks,
**Watch PR** and **+N PRs**, would crowd the tabs, so it sits in a 44px row of
its own under them on the Changes tab only; **+N PRs** opens the Details sheet
at **Branch and pull requests**. A session on an added login, on
a default login billed per use, or moved to another account by a fallback,
has the account on a line of its own
under the title (from a server with the `logins` feature, or for a run that
carries a login; a server without them shows the phone what it did before), wrapping rather than cut: "On your account, login console"
with a **Billed per use** badge, whose tooltip and accessible name say
"Billed per use to your account, login console", or "On Ada's account, …"
on a teammate's; a removed login is named by its id. The line and its
badge hide while the on-screen keyboard is up.

**More** opens with a **Views** group (Trace, Files, Browser, **Session
details**, **Session tree**, **Side questions** where the agent answers them,
**Search…**, **Assistant**), then the session's
commands, Captures and Raw events. A view opened from there joins the tabs
while it shows. The views stay reachable while a command runs. Close, Stop
and Delete are the same commands, with the same confirmations, as on
desktop.

Without a `view` in the address a phone opens the session's last chosen view,
or its default when none was chosen. A link that names a view still opens it.
A phone shows none of the [panels](#panels) a tab keeps for a desktop: a
tab or link that names a panel view replaces the tab's view in place, and a
window that narrows to phone width rewrites the address to the view shown.
A tab switch replaces the history entry instead of pushing one. Each history
entry records its depth, and an entry of a session records the depth at which that session
was opened, carried across the session's own entries, a subagent's included
(`pushedEntry` and `sessionEntry` in `src/lib/url-state.ts`; a
notification's entry records them too). **Back** steps back to the entry
below that one, so it leaves the session in one step. A session opened by a
link or a reload has no app page below it, and **Back** replaces it with
Sessions.

While the soft keyboard is up, the header folds to one 44px row: the title,
the status mark and, from 400px wide, the state's name. The tabs (kept
mounted but visually hidden, since each view's panel is labelled by its
tab), the wait line, the lineage line and the
[multiplayer strip](#multiplayer-controls) leave. The keyboard counts as up
on a touch screen while a text field, the composer or the terminal's input,
has focus and the visible viewport is more than 150px shorter than the
tallest it has been at that width (`useKeyboardUp` in
`src/lib/keyboard-inset.ts`, which the tab bar uses too). Android's Back and
iOS's Done close the keyboard without a blur, so focus alone is not enough.

On a phone the strip shows only while someone else watches, another member
or another of your tabs holds control, the session is not yours, or control,
presence or the stream failed (`useSharedPresence`). A press or first edit
in the composer takes free control for anyone who may steer. The owner can
also take it by sending a message or changing a model, mode or effort
option. What waits for control runs in the order it was asked, each after the one before settles, so an
option chosen before a send reaches the agent first. An option change that does not
get control within 10 seconds says so at the composer. Details lists the people. A hidden tab bar removes
`--phone-tabs-height`, so toasts fall back to the bottom safe area.

The Chat composer is the desktop `ComposerBox`. It pads by
`--keyboard-inset` (`src/lib/keyboard-inset.ts`) less the bottom safe area
that `main` already pads, so it sits on an iOS keyboard. While a request is
open, the request card holds the one filled button: its answers fill the
card's width, and on Chat the header's action and the composer's
**Interrupt** are outlined. A session that is still loading on a phone shows
**Back to sessions**.

### Assistant panel

The assistant is a persistent conversation with an agent running in the
member's own environment; the server side is
[the assistant plan](plans/2026-10-14-assistant.md). `AssistantPanel`
(`components/assistant/panel.tsx`) is mounted by `AppShell` as a flex sibling
after `main`, so it is available on every route, onboarding included. It
renders nothing unless the server lists `assistant.status`, the member can
launch sessions (`useAssistantAllowed`) and their **Use the Assistant** switch
is on (`useAssistantAvailable`); the same check gates every entry point. The
switch is `use_assistant` in `assistant.status` and `assistant.settings`, read
by `assistantSwitchOn` in `store/assistant.ts`. Until the first status read
succeeds, every entry point stays hidden, so none shows and then vanishes for a
member who turned the assistant off; a failed read keeps them hidden and
Settings → Assistant shows its error under **Use the Assistant** with **Try
again**, and a server that sends no `use_assistant` reads as on. A status read
that fails on the assistant stream keeps the switch last read; before one was
read the stream sends no status. With
the switch off the panel, the sidebar and top-bar buttons, the phone tab, the
session menu's **Assistant** item, the shortcut, the palette's assistant
commands, `AskAssistantButton`, the empty board's **Ask Cloudfield** and
setup's **Ask the Assistant (optional)** render nothing; the actions beside each stay.
The panel still reads the status, which is how it learns the switch, and
reads it again whenever the window regains focus or becomes visible, so a
switch turned in another tab or on another device shows here without a
reload; a draft stays in the store while the panel is hidden. With the
switch off and New shown beside Needs you, the phone tab bar keeps an empty
cell where the Assistant tab was, so **New** stays on the centre line.

- **Desktop, docked:** an `aside` named "Assistant", 400px by default and
  resizable from 320px to 640px by a `separator` on its left edge (same keys
  as the sidebar's, mirrored: Left grows). **Close assistant** returns focus
  to the control that opened the panel, or the Assistant button when that
  control is gone. The saved width is a preference: the rendered width
  is capped to what the window leaves after the sidebar and
  `minReadableWidth` (560px, `lib/breakpoints.ts`) of `main`.
- **Desktop, floating:** below 320px of that room, the same `aside` floats
  over the right edge of `main`, raised by a shadow. Over a session it starts
  under the tile's strip and header rows, so the header's panel switches,
  **Details** and **More** stay in reach. Its width is the saved
  width, capped so at least 240px of `main` (`uncoveredWidth`) stays
  uncovered on its left, but never below 320px. It has no backdrop, no focus
  trap and no resize handle, so the session keeps its full width, and the part
  the panel does not cover stays interactive. `Esc` inside it, outside an IME
  composition, closes it and returns focus the same way, unless
  something inside it, such as the **New conversation** confirmation, handled
  the key first; so does `Mod+Shift+Space` from anywhere. Crossing between
  docked and floating restyles the one `aside` rather than remounting it, so
  the draft, the focused composer and the transcript's scroll survive.
- **Phone:** a full-screen `dialog` named "Assistant", over the tab bar, with
  square corners and, with a touch screen, a 16px header inset. Its composer sits at the bottom,
  above the soft keyboard (`--keyboard-inset`).
- **Header:** an `h2`, because the view beside it owns the page's `h1`. It
  takes the height of a tile's strip and header row on a session and the view header's elsewhere, so
  the two seams line up. It holds the agent and state, **Actions**, **New conversation** (confirms, then
  `assistant.reset`) and **Close assistant**. While `auto_approve` is on, a
  line under it says the assistant acts without asking, with **Change in
  Settings**.
- **Body:** by `assistant.status` state. `setup` lists each agent with its
  reason, and **Sign in** opens `AssistantSignIn` in place: a terminal on
  `/ws/terminal?assistant_login=<agent>`; `failed`
  shows the server's error above the transcript with **Retry**
  (`assistant.start`). Otherwise the transcript (`role="log"`), which reuses
  the Chat view's `TimelineRow` and `useFlatRows`, with its
  open blocks, and the constant row context id `assistant`, and the composer (Enter sends, Shift+Enter inserts a
  newline, `Mod+Enter` also sends; **Stop** replaces **Send** while a turn
  runs and reads **Stopping…** while `assistant.cancel` is in flight, so a
  double click cancels once and an agent that ignores it can be stopped
  again; the call aborts after 10 seconds with `assistant.cancel got no
  answer within 10 seconds`). An empty conversation leads with
  `AssistantAccountCheck` (`assistant.account`, shown when the server lists
  it), the [same-account line](../docs/assistant.md#same-account-as-your-sessions),
  which **Settings > Assistant > Sign-in** also shows under each ready agent,
  and offers four example prompts that fill the
  composer, led by the page's own: a failed session offers **Fix this**, one that
  needs you or waits **Why is this stuck?**, one with an open pull request
  (`useOpenPullRequest`) **Review and merge when checks pass**; the board
  **What needs me?**. A session or pull request
  prompt attaches its target through `askAssistant`, so it reaches the
  agent with page sharing off. Harness permission and question prompts render as the Chat
  view's request cards, answered with `assistant.answer`; each pending
  confirmation renders as a card titled with the summary, the method as its
  source line, a **Details** section with the exact params (three, then
  **N more**), or for `run.launch` a **What starts**
  list (`components/assistant/launch-summary.tsx`; the title then stops
  before the quoted task) of kind, workspace,
  agent with model and mode, effort when set, permission tier (`default`
  when unset), account (`Yours` or `<name>'s, shared with you`), fallback, task, and how the member hears back, a
  relative deadline with a bar draining toward it, **Decline**
  and **Approve** (`assistant.confirm`). Confirmations stack above the harness
  prompts in one 40dvh scroll. A card leaves only when a
  `confirmations` frame stops listing it. A card's footer is not sticky: the dock (65dvh with an empty
  conversation, whose suggestion chips it hides, else 40dvh, 50dvh on tall
  screens) scrolls the whole card, so its actions come after every row they
  approve, and rows have no scroll of their own. A card with `rule` adds,
  under `Or save a rule:`, a secondary button labeled with `rule.wording`
  (`assistant.confirm` with `always: true`), marked with an accent left rule
  and `You approved this kind three times in a row.` when `rule.suggested`,
  and, while `auto_approve` is off,
  **Approve everything from now on**: it approves the card, then sets the
  store's `assistantConfirmAutoApprove`, which opens the panel's **Let the
  assistant act without asking?** confirm (`AutoApproveConfirm` in
  `components/assistant/approval-choice.tsx`). While `auto_approve` is off a
  card without `rule` links **Skip these cards…** to Settings > Assistant; a card with
  `other_member` says that member (`other_owner`) owns the session, so it asks
  even with auto-approval on; for a launch it says their account pays.
- **Action cards** (`components/assistant/action-card.tsx`,
  `lib/assistant-actions.ts`): `assistantView` takes each Cloudfield tool call
  out of its step block as a card: one whose `tool_name` ends in an `aether_*`
  tool (Claude Code's `mcp__aether__aether_launch_session`, or the bare name), or
  a Codex call titled `mcp.aether.aether_*`, whose `{server, tool, arguments}`
  input and `{result, error}` output are unwrapped from the call's latest
  snapshot. The block splits at each call, so the card sits where the call
  ran; a part left with no work becomes the rows its prose and notices would
  have been. The card names the verb and target from the inputs and the
  store's names ("Launched session on api with Claude Code", "Messaged run
  fix-login", "Merged PR #42"; a session is named by `runLabel`; a tool with
  several actions, such as `aether_session_lifecycle`,
  takes its verb and the method its card waits on from its `action` input),
  a state
  (`Running`, `Done`, `Failed`, `You declined`, `No answer in 10 minutes`,
  `Withdrawn: the turn ended before you answered`, `Did not finish: the
  turn ended first` for a call still open when its turn ended, approved or
  not, or `Not confirmed: check status before retrying` for an
  `aether_pr_create` whose result says `write: "pending"`) with `approved by you`, `auto-approved` or `approved by your rule <id>` (a record with `approval: "rule"` and its `rule_id`), and its time. A call
  waiting for approval is one line that points at the approval card in the
  composer dock, and the live line under it is dropped. A failure shows the
  server's error verbatim; a declined, expired or withdrawn card keeps the
  error for **Details**. A launch receipt, when the result has one (`result.launch`: the account by
  `access` own, shared or other, `fell back
  from` its `requested_account`, `no fallback` for policy `off` or the
  `ordered` accounts) or a watch result gets one more line; a done launch without a receipt gets the same line from
  the returned session and its inputs (kind, workspace, agent and model, the
  account only when the call named one, `no fallback`). A done launch whose
  session is still active reads **Working in the background** and says
  how the member hears back; `useBackground`, shared with the **Actions**
  list, reads the launched session from the store. The header calls the assistant's own turn
  **Generating…**. The target comes from the result's `link` or
  `url`: a dashboard link (`?run=<id>`, a watch's
  settings link) opens in the app whatever its host, and any other `http(s)`
  address, such as a pull request, opens in a new tab. Without one it comes
  from the created ids, then from `run_id` or `workspace_id` in
  the inputs. A session or workspace the hydrated store no longer holds reads
  "This session no longer exists" and has no link; a launch's own session never does,
  since the transcript can show it before the store hears of it. Failed,
  declined, expired and unfinished cards offer **Retry**, which adds `Retry:
  <summary>` under any text in the composer and focuses it without sending.
  **Details** shows the input and result, and first reads a cut-down item
  whole with `assistant.item`, as does an expanded read. An `aether_*` tool
  without words of its own shows its name and inputs. The card is not a tab
  stop; Tab reaches its link, Retry and Details buttons. Consecutive read tools (and any `aether_list_*` or
  `aether_get_*`) fold into one quiet line, "Read 3 sessions and 1 workspace
  list", that expands to each read. Expansion lives in `expandedRows` under
  `assistant`.
- **Outcome:** a notice carrying an action record (`notice.action`, the
  server's `AssistantAction`) decides the state. Records with the same
  `action.id` replace earlier ones. Records carry no tool call id, so a record
  goes to the card already holding its `action.id`, or else to an unclaimed
  call of the same method whose input names no `run_id` or `workspace_id`
  other than the record's target: the oldest such call in the newest block
  that has one, so identical calls of one block take their records in turn
  and an older block's unrecorded call does not take a new record. An older
  server's `Approved:` note names its session only in the summary: it goes to the
  one unclaimed call of its method, or to the one whose `run_id` the summary
  names, and otherwise stays a row. Without a record, the state comes from the
  tool call's status, a `declined`, `did not answer within` or `ended before
  the member answered` error, a pending
  confirmation of the call's method, and the `Approved:` or `Auto-approved:`
  note. A matched notice is folded into its card instead of showing as a row.
- **Actions** (`components/assistant/action-history.tsx`): a header button
  opening a popover that reads the transcript only while open. It lists this
  conversation's cards (not reads) newest first with outcome, target and
  time, all read from the loaded transcript.
  While earlier messages are not loaded it says so and offers **Show earlier
  actions**, which loads them as **Show earlier messages** does. Focus starts
  on the newest entry. Up, Down, Home and End move, and Enter opens the target
  and closes the popover.
- **Setup question** (`ApprovalChoice` in
  `components/assistant/approval-choice.tsx`): when the status has
  `approval_chosen: false` and the state is not `failed` (a failed status
  carries no stored settings; absent never asks), a notice above the composer
  asks **How should your assistant act?** **Ask before acting** and **Act
  without asking** call `assistant.settings` with `auto_approve` false or
  true; the second shows the auto-approval warning under its button, so it
  opens no dialog. It scrolls past 40% of the viewport height, and the
  auto-approval suggestion waits until it is answered. The answer's settings
  replace the status, which drops the notice, unless another member signed in
  meanwhile; a refusal shows under the buttons.
- **Auto-approval suggestion** (`components/assistant/suggestion.tsx`): when
  the status has `suggest_auto_approve`, the state is `idle`, no turn runs,
  no confirmation or harness prompt waits and the conversation has items, a
  notice between the transcript and the composer asks **Skip approval cards
  for the assistant?** It says what auto-approval passes, that each action is
  still noted, that read text could steer the assistant, and that messaging
  or stopping another member's session still asks. It scrolls past 40% of the
  viewport height, so the composer stays visible. Its three equal buttons call
  `assistant.settings`: **Turn on auto-approval** (`auto_approve: true`, no
  second dialog: the notice is the warning), **Not now** (`suggestion:
  "later"`) and **Don't suggest again** (`suggestion: "never"`). Each leaves a
  one-line answer, focused, with a **Settings → Assistant** link; a **Not
  now** answered with `suggestion_off` says it won't be suggested again. The
  line clears at the next turn or a new conversation, and is dropped if
  another member signed in before the answer arrived. A refusal stays in the
  notice, focused. The server decides when the suggestion is due; see
  [assistant.md](../docs/assistant.md#auto-approval). These links, **Skip these
  cards…** and the **Acts without asking** line's **Change in Settings**
  close the panel when it is a sheet, and leave a docked panel open.

State lives in `store/assistant.ts`. The transcript is the `AcpSession` under
`acpSessions.assistant`, built by the session reducers and kept out of `runs`, so
it never reaches the board, sidebar or palette. The slice holds the status,
the confirmation set, the composer draft and the generation a new
conversation bumps; `assistantOpen` and `assistantWidth` persist.
`store/assistant-stream.ts` connects `/ws/assistant` through
`connectSessionStream` with the assistant endpoint. `AssistantPanel` reads
`assistant.status` once on load, as soon as hydration has set the identity
(`useIdentityKnown` in `store/hooks.ts`; `useAgentList` waits for it too, so
neither read is sent under no identity and repeated), and on each open, then
connects unless the
state is `setup`. It stays connected with the panel closed
only while the state is `running`, `installing` or `starting`, or a confirmation or a
harness prompt is pending. After that, `status` frames carry the state and the
whole confirmation set, so the UI makes no further status calls. A truncated
item in the transcript is read with `assistant.item`. Each pending
confirmation or prompt puts a short peach stroke on the Assistant button, named "Assistant, N
requests waiting". A confirmation card lists its params as labelled rows
(`workspace_id` reads "Workspace"; task and message text stay whole), and its
buttons stay disabled once answered until a status frame removes the card. Only
A prompt being sent and its idempotency key live in the slice next to the
draft, so reopening the panel retries under the same key; a changed draft, a
success or a new conversation clears them. `assistantOpen` on desktop persists; a phone never reopens the sheet on load.
Closing the panel unmounts it. The transcript keeps where the reader left it,
including virtua's measured row sizes, in a module-level record keyed by
member, conversation generation, epoch, history generation and first row,
and reopening the same conversation returns there. Earlier messages loaded
while the panel was closed change the first row, so the transcript starts at
the bottom instead of at a stale offset. A transcript pinned to the bottom stays
pinned, so it follows output that arrived while the panel was closed. A
different conversation starts at the bottom.

`store/view-context.ts` builds the view context (see
[assistant.md](../docs/assistant.md#what-it-sees)): the route's ids, the session view
the focused tile's `RunFrame` reports through `setShownRunView`, the active file only on the
Files page or its own session's Files view, and `viewHistory`, the last 8 pages,
recorded only while sharing is on and never persisted. While the panel is
open and sharing is on, `syncViewContext` sends `syncedViewContext`, the
page the chips show, as `assistant.view` at most once a second when it
changed, one call at a time, retrying a failed one with backoff and sending
it again after each prompt. While the draft's page is removed it sends a
context without `route` at once, which makes the server forget the page, and
Send awaits that call (`flushViewSync`, at most 10 seconds, then
`assistant.view got no answer within 10 seconds`) before `assistant.prompt`; while a
navigation conflict is unanswered it sends nothing; after **where you
started** it keeps the pinned page until the prompt is sent.

A prompt carries `draftViewContext` instead. The first character of a draft,
or an entry point, sets `assistantPin` to the page then shown; while
`trackViewContext` runs it follows the member's later views and open file on
the same session or page. Once they move to another,
`draftConflict` names it and `ContextChips`
(`components/assistant/context-chips.tsx`) shows **You moved to X. Ask
about:** with the new page and **Y (where you started)**; Send with that
unanswered focuses the first choice and sends nothing. Emptying the draft,
with nothing attached, drops the pin. `assistantAttachments` (at most 6) are
what an entry point pointed the draft at; navigation never changes them,
and sharing does not gate them. Past the cap the oldest go and
`assistantError` names them. The chips above the composer are built from
`nextViewContext`, so they show exactly what is sent: the page (unless
removed or unshared, and folded into a session attachment that names
the same page, whose remove button then removes both) and each attachment,
labelled from the store
(`components/assistant/labels.ts`); each chip's remove button is its tab stop
and also takes Delete or Backspace. **Add this page** undoes a removed page.
**Inspect** opens a popover with the **Share the page I am on with the
assistant** checkbox, a list of every field the next message sends, and
**Raw JSON**, the exact payload (`nextViewContext`).

`assistantAttempt` holds the prompt's text, key, context and chips; changing
the text, any chip or the share choice drops it, and a retry of the same text
reuses both. When `assistant.prompt` succeeds, `settleAssistantSend` clears
the sent text and chips and keeps only chips added while it was in flight,
so a chip edit during the send cannot leave the sent message to be sent
again. `assistant.prompt` aborts after 60 seconds with `assistant.prompt got
no answer within 60 seconds`, keeping the draft and its key for a retry. A new key comes from `promptKey`: while another tab's send of
the same text and context under the same member is still in flight (at
most 10 seconds), it reuses that tab's key, so the server runs the prompt
once; `settlePromptKey` clears the record when a send settles, so a second
"yes" after the agent asks again is a new message. Only a SHA-256 of the
draft is stored, in `localStorage` under `aether.assistant.sent`. Over plain
HTTP, where `crypto.subtle` and `crypto.randomUUID` are missing, keys fall
back to a timestamp and random suffix and tabs do not share them. The
assistant reads saved launch choices from the server through
`aether_launch_options`, never from the page. Client
`fit` and `sendableAttachment` trim as the server does (recent pages, then
the open file, then the last attachments, counting bytes as Go's
`json.Marshal` writes them; a check name over 128 bytes or with a control or
format character is dropped), so **Inspect** never shows what the server
drops. A draft or chip changed while the key is being made cancels that
send. The send guard and **Stop** read `assistantSending`
and `assistantStopping` from `getState`, so two presses before a render send
one call. `assistantError` keeps the last failure across closing the panel
until the draft changes, the next send or a new conversation.

`askAssistant({draft, attachments, page})` in `store/assistant.ts` opens the
panel, adds the attachments, fills the draft unless the member has one,
sets `assistantFocus` so the composer takes focus once, and never sends. `AskAssistantButton`
(`components/assistant/ask.tsx`) calls it and renders nothing for a member
who cannot use the assistant. It backs **Fix this** and **Ask the
assistant** on the session failure callout, the button beside each failing
check pill, the button beside an open pull request's number in the session
header; the session menu
and palette offer **Ask the assistant to fix this session** for a failed session and
**Ask the assistant why this is stuck** for one that needs you or waits;
the palette's **Ask about this page** pins the current page.

The share setting itself is `assistant.settings {share_view}`;
`assistantShareChoice` holds the choice until the server saves it, sending
one save at a time so an older choice never lands after a newer one,
retrying with backoff from 3 seconds up to a minute, stopping on `-32004` or
`-32602`, or once another member signs in (`resetAssistant` drops the
choice). `status.share_view` carries it to other tabs and devices.

When the assistant launches or messages a session for the member, the server
watches it ([assistant watches](../docs/watches.md#assistant-watches)) and publishes
`assistant.notice` on `/ws/events` as the session finishes or needs input or
attention; `watch_id` names the watch. The server streams it only to the
member named by `member_id`. `applyAssistantNotice` (`store/assistant-notice.ts`) raises
a toast with an **Open session** action (warning style for `needs_*`, plain for
`finished`) and adds one to `assistantNotices`. The Assistant button counts
those updates beside the waiting requests, named "Assistant, 1 request
waiting, 2 updates", and opening the panel clears them. A notice with
neither `run_id` nor `watch_id`, such as the one of a sign-ins export or
import, is written to no conversation, so it does not count toward the badge,
even replayed. Its toast has an **Open Agents** action instead of **Open
session**, a close button, and stays until closed. A watch's notice with no
`run_id` counts and has no action. The stream does not
mark replayed events, so a notice older than 30 seconds on the server's clock (the offset read from `server.info`) counts toward the
badge but raises no toast. The desktop app shows a notice with a session as an OS
notification that opens the session on click (`desktop/notify.js`), shows none for a notice with no `run_id`, and skips a `needs_attention` one
when a needs-you notification for the same session fired within five
seconds. A phone gets the web push the server sends for the same notice.

Entry points: the **Assistant** button (`components/assistant/button.tsx`, one
component mounted in one place at a time: the sidebar's **New session** row (a
secondary icon button to its right, which keeps the workspace switcher's
room), or the top bar's first row while the sidebar is hidden; under 768px the
**Assistant** tab of the [phone tab bar](#phone-layout) replaces it; keeping
it out of the top bar's row leaves that row to the header destinations),
`Mod+Shift+Space`, the palette's **Ask Cloudfield**, a secondary **Ask
Cloudfield** in the board's empty states, and **Ask the Assistant (optional)** under
each onboarding step.

### Landmarks and headers

**Landmarks.** The skip link "Skip to content" is the first tab stop; the
header navigation is `nav` "Main navigation"; the sidebar is `nav` "Cloudfield"
containing `region` "Sessions"; the content is the one `main`, with one `h1` per
view from `PaneHeader` (`tabIndex=-1`). A session page's `h1` is the focused
tile's title, visually hidden; every other tile's title is an `h2`. An empty
tile has no focusable title heading, and focus sent to it lands in the picker's search field. After a route
change focus moves to that `h1`, unless the view took focus for itself. Unit
and end-to-end tests select by these names.

**Headers.** Every non-session view draws `ViewHeader`
(`src/components/view-header.tsx`), a `PaneHeader` with the title in
`text-title`, an optional one-line subtitle, the view's actions, the sidebar
opener while the sidebar is hidden, and on desktop the connection problem in
place of the subtitle. While `link.status` reports no server configured there
is no connection to report, so neither header shows one.

### Window bar

In the desktop app, the navigation row is also the window's drag area; there
is no separate title-bar strip. On Windows and Linux,
`src/components/shell/window-bar.tsx` adds minimize, maximize/restore and close
at the right edge, wired to `window.aetherDesktop.controls`. Their callbacks
take no arguments: forwarding React's pointer event through Electron's
context bridge fails with `An object could not be cloned.` Those platforms
have no application menu, so a right-click on the row opens the shell's
native menu - **Check for Updates…**, Minimize, Maximize or Restore, Close -
from the window's `system-context-menu` event on a drag region and from
`controls.showMenu(x, y)` elsewhere on the row.

No platform has a View menu, so the shell zooms the window: Cmd on macOS
and Ctrl on Windows and Linux, with `=` or `+` to zoom in, `-` to zoom out
and `0` to return to 100%, matched on the character typed.
`desktop/preload.js` acts only on a key the page has not claimed with
`preventDefault`, so inside a terminal the same keys zoom the terminal
instead. `desktop/zoom.js` scales the window's 960×600 minimum size with
the zoom, so the layout never narrows into the phone toolbar, which has no
window controls or drag region. It refuses a zoom whose minimum would not fit
the display, and on macOS moves the traffic lights to stay centred in the
row, stopping at 91% where **Home** would reach them.

On macOS, the shell keeps the native traffic lights, centers them in the
40px navigation row and reserves 80px before **Home**. The row uses
`-webkit-app-region: drag`; navigation buttons and window controls use
`no-drag`, and so does the release tag, so hovering it shows the whole
version. The logo and unused row space remain draggable at narrow widths.
On an initial connection failure, `App.tsx` renders the same header without
navigation, so the window can still move and close. A browser tab has no
desktop bridge, so its header has neither drag regions nor window controls.

The bridge carries one more thing the SPA cannot do for itself:
`window.aetherDesktop.chooseFolder()` opens the shell's native directory
dialog and resolves to the chosen absolute path, or `""` when it was
cancelled. On macOS the dialog is a sheet on the asking window; on Windows it
is modal to it. On Linux Electron asks xdg-desktop-portal when the portal
offers a file chooser of version 4 or newer, kdialog on KDE when it is
installed, and GTK otherwise. A portal or kdialog chooser runs out of process,
which is why the caller disables its button while one is open; the GTK
fallback runs in process. On KDE under Wayland (`WAYLAND_DISPLAY` set and
`KDE` in `XDG_CURRENT_DESKTOP`) the shell asks without a parent window:
Electron draws on X11 there unless the user sets an ozone platform, and KDE's
portal backend shows nothing for an `x11:` handle. On Linux Electron reports a
failed portal as a cancel and a hung one never answers, so the shell takes the
window losing focus as the sign a chooser opened. A 10s timer runs only while
the window has focus: from the call if the window is focused then, and from
every regained focus; it stops when the window loses focus. When it fires the
call rejects with a message starting `the window held focus for the last 10s`.
A dialog that closes cancelled while the window had focus at the call and
never lost it rejects with one starting
`the folder chooser closed without opening:`. A folder picked after the 10s
rejection arrives through `window.aetherDesktop.onFolderChosen`; the
Repository step applies the first such pick, unless the field was edited,
**Use a different repository** was clicked, the step was left or reset, a
link is in flight or a clone is connected. A window the shell cannot resolve
rejects with `no window asked for the folder dialog`.
Both properties are optional on the type for the same reason `shellVersion`
exists: a shell built by an older `cfd gui build` lacks them.

### Launch splash

`App.tsx` mounts `src/components/launch-splash.tsx` over the shell at desktop
startup. It plays the website's opening, drawn from
`public/cloudfield-logo-small.svg`, not the workbench's visual language
([Launch splash](design-system/motion.md#launch-splash)). A `?raw` import inlines the
file's text into the bundle: Vite does this for Vitest, and the Turbopack rule
in `next.config.ts` runs `raw-loader.cjs` for `next dev` and `next build`, so
the splash fetches nothing. If the file cannot be split into the parts that
move, the splash shows it as a plain `<img>` instead.

The splash requires `window.aetherDesktop` and plays once per desktop window,
recorded by `aether.launchSplashShown` in `sessionStorage`. Browser tabs,
reloads in the same window and `prefers-reduced-motion: reduce` skip
it. A reduced-motion launch still marks the session. If storage cannot be
read, the splash is skipped; a failed write never prevents startup. The
session is marked in an effect rather than during rendering so React
StrictMode does not suppress its own first launch.

The opening runs on the clock, so it waits, its field asleep and the name
undrawn, until the app's startup work is done: the first idle callback
(`requestIdleCallback`), or 1000ms however busy the app stays. A field
frame that comes more than 100ms late resumes where the last one left off
instead of jumping ahead.

It stays for at least 600ms, then fades when hydration succeeds or fails.
A hung connection starts the fade at 2500ms even without a result. The fade
lasts 260ms, releases pointer input as it begins and unmounts the splash at
its end, exposing the shell or the raw connection error and window controls.
A hydrate that lands before 600ms fades the splash while the opening is still
playing; the rest of the name appears at once and dissolves with it.

When the [sign-in screen](#sign-in-screen) is what it uncovers, the splash
lands instead of fading: it waits until the opening has played (1440ms
after it started, `OPENING_MS`), or the 2500ms cap, which skips what is
left of it, then moves its lockup onto the sign-in screen's logo, the
element marked `data-splash-target`, centre on centre and width on width,
while the field stops and it and its background fade. Pointer input passes
through from the start. While it is up it sets `data-splash` on `<html>`,
which keeps the sign-in screen's logo and words hidden. Each frame of the
520ms glide it compares where the lockup is drawn with the sign-in screen's
words (`.signin-rise`), and once the lockup's bottom edge is above them it
sets `data-splash="rise"` and the words rise in, so a late frame never prints
the lockup over the headline. When the
glide's `transitionend` arrives (or at 620ms, for a glide with no distance)
it removes `data-splash`, so the screen's own logo shows where the lockup
landed, fades the lockup out over 160ms, since a lockup rastered mid-glide
draws its strokes a little heavier, and unmounts. A browser tab never sets
it, so there the words rise in at once.

### URL state

`src/lib/url-state.ts` keeps the route in the query string. A session view is
`?run=<id>`, with `&view=session|trace|terminal|changes|files|browser` (an old
`&view=diff` reads as `changes`; `changes` also takes `&repo=<workspace id>|all` on a
[multi-repo session](#multi-repo-sessions); on a desktop a view open as a
[panel](#panels) also takes `&main=<view>`, the main view beside it) and `&message=<id>&kind=<kind>` for a message to
[land on](#mentions), dropped once read, which opens Chat for a message to
the agent (`steer_request`) whatever the view; any other
view is `?page=<name>`, plus `&id=<id>` for a workspace page, a
Settings section or the selected template (`?page=templates&id=<name>`);
the name is the route's, so Activity is `?page=timeline`. The board is the
bare address. The store starts on
the route the address names
(`initialRoute()`), `bindRouteToUrl` pushes a history entry per navigation
(a [panel](#panels) of the session on screen, or a message in it, replaces it
instead),
and back and forward navigate to the entry's route, so reload, back, `Esc`
and a shared link agree. Other query parameters and the hash are kept; the
token is removed on first load as before.

Both shells deliver `cloudfield://run/<id>`, or the same link spelled
`aether://`, as `<dashboard>?run=<id>`. The desktop shell alone delivers
`cloudfield://join?…#<secret>` and `cloudfield://claim?…#<secret>`, as
`<dashboard>#join=<link>` and `#claim=<link>` with the whole link
URL-encoded in the fragment, which never reaches the server
([local-gateway.md](../docs/local-gateway.md#running-it)).
`handedLink()` in `src/lib/url-state.ts` takes `join` and `claim` off the
address on first load, `onHandedLink` does the same on `hashchange` for a
page already open, and the link is held in memory for the
[sign-in screen](#sign-in-screen).
`?run=<id>` opens the session's default view (see [Chat view](#chat-view)). When the first
hydration does not find the session, the dashboard opens the board instead, or
onboarding for a member who has not finished it. A `?page=` name with no
view, or a page the gates in `src/lib/surfaces.ts` do not offer this gateway
or member, opens the board once the first hydration has the capabilities.
These redirects replace the history entry (`redirectRoute`), so back does not
return to the dead link.

On a desktop the address names the focused tile's session and view; the
[tile layout](#session-tiles) is not in it. A focus click, a tab switch, a
close, a maximize or a moved tab replaces the history entry, so back never
steps through them. Opening a tab pushes one; a pick or a drop that only moves or focuses a tab does not. Back and forward
land in the layout as it is now, by the rules a link follows, and never
rebuild a closed tile.

### Window size and overflow

The shell is a fixed row - the sidebar and the content view - under the
desktop window bar or the phone top bar, and nothing in its own chrome
scrolls sideways. A control pushed past an edge is unreachable, not merely off
screen, so every row states what gives way first.

`desktop/zoom.js` sets `MIN_WIDTH = 960` and `MIN_HEIGHT = 600`, the
window's minimum size at 100%. That is the size the desktop rules are
designed against; a browser tab has no such floor, so the same rules degrade
below it rather than break. A phone is the far end of that:
`src/app/layout.tsx` exports the viewport the shell needs there.

- `width=device-width, initial-scale=1` - the page is laid out at the device's
  own width rather than a desktop-sized canvas scaled down.
- `viewport-fit=cover` - the shell paints under the notch and the home
  indicator, and the chrome that touches those edges pads itself back out with
  `env(safe-area-inset-*)`: the phone top bar sideways and downwards, the
  phone tab bar sideways and upwards, the sidebar on the left and the content
  view on the right (and bottom, on desktop). The top inset is the one a surface
  away from that edge also has to read, because an installed iOS app asks for
  a `black-translucent` status bar and gets the whole screen: it is
  `--safe-top` in `src/index.css`, and the top bar's height, the palette's
  drop and the side sheets' top padding all count it. A surface that pads
  itself keeps painting to the edge and insets only what it holds, so the
  notch shows the bar's own colour rather than a gap. Every inset is 0 where
  there is none, so nothing guards them. Toasts sit 8px above the bottom
  inset, and the offset is given to `sonner` twice, as `offset` and as
  `mobileOffset`, because `sonner` swaps to the second below 600px and
  otherwise falls back to its own default.
- `interactive-widget=resizes-content` - on a browser that honours it
  (Chrome and the Android WebView; iOS Safari does not), the soft keyboard
  shrinks the layout viewport instead of sliding the page under itself. That
  is what every `dvh` in the app - dialogs, the palette, selects, menus - is
  already sized against, so they all shorten when the
  keyboard opens. Nothing in the shell uses `vh`.
- `themeColor` is the dark value, the default theme, so browser chrome matches
  the page before the SPA mounts; `ThemeEffect` then follows the member's
  stored theme.

A layout that only changes size belongs in CSS. Layouts that mount different
elements for a finger than for a mouse, or for a narrow window, ask
`useMediaQuery` in `src/lib/hooks.ts`; named constants there are
`coarsePointer`, `belowSm` and `phoneScreen`. A layout that depends on the
room a view has rather than the window, such as Board's columns, measures
itself with `useElementSize`. The `md` edge is `MOBILE_MAX_WIDTH` and `useIsMobile()` in
`src/lib/breakpoints.ts`. The shell has one breakpoint: under 768px
(`useIsMobile()`, Tailwind `max-md:`) the one-row top bar and the
[phone tab bar](#phone-layout) replace the sidebar.

A panel docked beside other content decides from room, not from the
viewport. `minReadableWidth` (560px, `src/lib/breakpoints.ts`) is the width
a session's content keeps beside one. The assistant docks only while `main` keeps
it, and otherwise floats over `main` ([Assistant panel](#assistant-panel)).
The session's Details, Subagent and Side questions inspectors dock only in a
tile that is alone on screen, and only while the session's row,
measured with `useElementSize` and with the inspector inside it, holds the
inspector plus that width; otherwise they open as overlays
([Details](#details)). Measuring the row with the inspector inside it means
opening one never flips the answer, so the layout cannot oscillate. A
narrower session also narrows its terminal, and the shared PTY with it, for every
viewer, which is why the session keeps a readable width rather than giving way to
whatever opens beside it. At the desktop shell's 960px floor with the default
260px sidebar, the assistant floats; it docks from 1140px.

**Touch density is one variant, defined once.** `src/index.css` declares
`@custom-variant coarse (@media (pointer: coarse))`, and a control that a
finger has to hit carries its touch size beside its desktop one - for example
`size-7 coarse:size-11`. It answers for the primary pointer, so a touch
laptop with a trackpad keeps the desktop density. Under it the `Button`
sizes, `Input`, `CommandItem`, `MenuItem`, the `CollapsibleTrigger`,
the `Select` trigger and its options, the dialog close, the palette input,
the top bar, the sidebar session and navigation rows and the sidebar's own
buttons, the session-list title and the files tree rows
grow to 40-44px, and the terminal toolbar row grows with the buttons in it.
Desktop density is untouched.
Use this variant rather than a new breakpoint or a per-component pixel value.

**Header offsets follow the rendered layout.** `--top-bar-height` (48px,
border included) in `src/index.css` sets the phone header row's height.
The app header reports its measured bottom edge through `--app-header-bottom`
for the command palette. Desktop dragging uses the navigation row, not a
separate height token.
`--safe-top` is the top safe-area inset under a name, so that
a surface measuring from the top bar can add the same amount the bar itself
grew by. It carries a `0px` fallback because a bare `env()` in a browser
without it would void every `calc()` height that reads it.

Below `md` every centred dialog opens as a bottom sheet, full width and at
most 85dvh, and scrolls inside itself, so its footer stays in reach of a thumb
and the soft keyboard shortens it from the top. iOS Safari does not resize the
layout viewport for the keyboard, so `useKeyboardInset()`
(`web/src/lib/keyboard-inset.ts`) sets `--keyboard-inset` from
`visualViewport` and the sheet sits that far above the bottom edge; it is 0 on
browsers that resize. `md` is a width breakpoint, so a desktop window
narrower than 768px is treated as a phone here too. A menu with more than six
items also opens as a bottom sheet below `md`.
New session is a page, not a sheet, on a phone too ([the forms](#the-forms)).

What gives way first:

- **Update prompts** live in the updates dialog, which scrolls inside itself;
  the sidebar carries one notice row. Technical output is bounded, and every
  prompt's actions sit on their own row so long diagnostics never hide them.
- **The sidebar** keeps the session list scrollable between its fixed header and
  its navigation rows and footer, from 220px wide up. On a desktop the list
  paints its own `bg-chrome` fill: at 1x scale Chromium scrolls a list on the
  compositor only over an opaque fill, and over a clear one paints it again on
  every frame of a scroll, which with hundreds of sessions costs most of each
  frame.
- **A session tile** is never narrower than 420px or shorter than 400px. A
  split with no room for that adds a tab instead, and a stored layout that no
  longer fits shows the focused tile alone
  ([Session tiles](#session-tiles)).
- **The session header** is one row sized from its own width: under 560px
  the reason and what follows it leave. A row that still overflows folds the
  state's label, then its pull request into **More**, then its panel switches
  into a **Panels** menu ([Header](#header)).
  Above that the mode, the permission badge, the **Auto-allow** (default) or
  **Always allow on** (explicit) badge
  (while `auto_allow` is set; its title names the source, and gives a time
  for an explicit choice; a
  phone's subtitle puts the same label after the state instead),
  the fallback account and
  "Launched via" drop whole, last first, and the reason truncates last, never
  below 96px. A tile's strip never scrolls: tabs that do not fit fold into a
  menu ([Session tiles](#session-tiles)).
- **The board** places its three columns side by side when its own width
  fits them and otherwise stacks them into one list (see [Home page](#home-page)).

## Data flow

`connect()` in `src/store/sync.ts` owns the whole lifecycle. One round of HTTP
fetches hydrates the store (`server.info`, `workspace.list`, `member.list`,
`run.list`, `run.overlaps`, and `GET /api/v1/capabilities`), then `/ws/events`
is the only thing that changes it.

The store never holds every session. `run.list` (asked with `top_level` and
`ancestors`, [Local gateway](../docs/local-gateway.md)) answers the current sessions,
which are every open one, every completed one that awaits its owner's review
and every finished one the scheduler still owns a sandbox or pending cleanup
for, then the first 100 finished rows across every workspace, each with at
most the first 512 bytes of its task. The rows come in the order Finished
shows them, the failed and interrupted ones first and the last to change
status first among them and among the rest, so a page is the head of the
list and no failure waits behind **Show older** while a success is on
screen. Archived rows come the last archived first. A finished
subsession is no row: a list shows it under its parent (`listedUnder` in
`src/store/runs.ts`, which mirrors the server's rule), so the server counts
it on that parent's row (`subsessions`) and leaves it off the page. The
answer's `history` counts, per workspace, the finished and archived rows,
and the sessions of any depth among each that ended failed or interrupted,
in total and per owner (`owners`).

The store keeps what is left to read: `runsLeft` per workspace, and
`subsessionsLeft` on each session with finished subsessions it does not
hold. Both are the server's count less what the store holds, set again from
every answer, so a count on screen is exact whatever is loaded: a Finished
or Archived header, a parent's **N subsessions** and its working, failed and
done counts, **n finished**, the Map's captions and its **N failed** chip.
Under the owner filter a workspace's count is the chosen person's, summed
over the members merged into them (`leftFor` in `src/store/runs.ts`). A
server that predates `owners` counts only the viewer's own
(`finished_mine` and the like), so there your count is exact and anyone
else's is everyone's.
`src/store/run-history.ts` reads further only for these:

- A load, a list re-read or a workspace switch reads the active
  workspace's own next page when one is left: one page, whatever the owner
  filter.
- **Show older (n)** reads a workspace's next page; opening **Archived
  (n)** reads the archived rows. A page holds every member's rows, so under
  the owner filter the read continues page by page until one brings a row
  of the chosen person's or none of theirs is left.
- Opening a parent's **n finished**, the Map, a session's Session tree or
  its Trace reads 100 finished subsessions (`parents`), the failed ones
  first and then the newest; **Show older (n)** beside them reads the next
  100.
- Lanes and **Archive finished sessions…** need subsessions as sessions of
  their own, so they read every finished session of a workspace, newest
  first: Lanes back to its window, the archive confirmation to the end.
- The activity feed, a subsession's lineage, a session opened by its ID and
  an event about a session the store does not hold read that session by ID.

Every one of these reads asks for `ancestors`, so a subsession is never
held without the session it is listed under. The palette's search is no
such read: its hits are rows of the palette alone, and one joins the store
when it is opened. A failed read shows its error
in a toast. A reload re-reads the first page, the archived list a view had
open, and any session a tab or the address shows; an open list of
subsessions and the IDs a view names are asked again. Archiving or deleting
a session the store does not hold, or one with subsessions it has not read,
moves sessions between lists in ways the store cannot follow, so the event
marks the lists stale (`runsStale`) and the connection reads them again
once the burst of events it came in has been applied. That read replaces
every session with what the server held when it started, so the event queue
waits for it as it does for a load, and a read that fails falls back to a
full load. It reads each list's first page only, so rows that **Show older**
had added are dropped and are read again by the same control. A server from before pages answers every session and no
`history`, and is asked for nothing more (`runsPaged`).

Two counts stay bounds, and say so: the Map's and All workspaces' session
totals read **N shown** while the server holds sessions that are not on
screen, and a Lanes section reads **N+ ended before this window** while
finished rows are left to read, whose subsessions the server has not
counted.
`setWorkspaces` keeps a valid selection;
an unset selection or a workspace that has been deleted falls back to the
first by ID, or clears the selection when none remain. An open deleted
workspace route moves to the replacement workspace or **Manage workspaces**;
an open session in a deleted workspace returns to the board. A gateway that
answers the capabilities fetch with an error status or a body that is not
JSON is a legacy gateway: hydration succeeds and the store holds `null`. A
fetch that gets no answer at all, such as Chromium's
`net::ERR_NETWORK_CHANGED` after the host gains a network interface, keeps
the capabilities the connect probe loaded; with none loaded, hydration fails
and retries.
The snapshot also seeds the board's paused map from each session's wire `paused`
field, skipping sessions that do not carry it.

`removeWorkspace` records deleted IDs for the lifetime of the in-memory store.
Every workspace snapshot and upsert excludes those IDs, so an older route or
hydration response cannot resurrect a deletion received from another member.
Removal also repairs the selection and open route before any refresh awaits.

- **The subscription is established first.** Hydration starts only once the
  server acknowledges it (`{"ok":true}`), which is also when the client calls
  itself live. Otherwise a change between the snapshot and the subscription
  would fall in the gap and never be delivered or replayed.
- **Events arriving during a fetch wait in the queue**, and are applied once
  the snapshot lands, so an older snapshot never overwrites a newer event.
- **Events are applied one at a time, in sequence order**, each fully resolved
  before the next begins. The cursor is a single number, so it must never move
  past an event still waiting on a fetch.
- **Listeners hear one change per frame.** The queue drains inside
  `batchNotifications` (`src/store/batch.ts`): every `set()` applies at once,
  so `getState()` and the cursor rules above are unchanged, but subscribers -
  React included - are notified on the next animation frame (a 16 ms timer
  in a hidden tab). The hold outlives an emptied queue, because each socket
  message arrives in its own task and drains before the next one lands; a
  burst of 200 events spread over a few milliseconds renders once. A write
  outside the drain, such as a click, notifies at once.
- **The stream subscribes live on the first connect** (the fetch behind it
  provides the current state) and **replays from the highest applied `seq` on
  reconnect**, with jittered backoff. An event at the cursor is ignored, so a
  replay is idempotent; one strictly *below* it means the server's event log
  restarted (a recreated or restored data dir), and the client zeroes its
  cursor and takes a fresh snapshot rather than silently dropping everything
  the new log sends.
- **A reconnect with no cursor cannot replay** - on a quiet server nothing has
  advanced `seq` - so the client re-fetches the snapshot instead of
  subscribing live and silently missing the outage.
- **Server-gateway reconnects also refresh the snapshot** when replay is
  possible: Tailscale may identify the new connection as a different member.
  Only a local gateway's fixed identity can reuse replay without that refresh.
- **Branch and pull request hints are counters.** `git.branch`, `git.branch.renamed` and
  `run.pr` bump a per-session `gitSeq` and `prSeq`
  (`src/store/workflow-signals.ts`). A view that shows that state keys its
  `run.git.log`, `run.pr.feedback` or `run.get` re-read when the counter changes (a
  store subscription on `gitSeq[runID]`) instead of polling.
  `git.branch.renamed` first re-reads the session's record, which every view
  takes the branch's name from.
- **A page keeps its last answer.** A page that reads its own data keeps
  what it read while it is closed, so opening it again draws that at once
  and the refresh replaces it in place: Memory's notes and brief and
  Insights' numbers through `useKept` (`src/store/kept.ts`), keyed by what
  was read; the Activity feed, which keeps the rows inside the window it
  re-reads; Templates in its own list store; and the Docker offer's status
  in `sysboxStatus`. Kept answers go when the member or the server changes.
  Loading shows only for a page that has never had an answer.
- **A failed hydration retries** on the same backoff, and the affected panes
  say the server is unreachable rather than animating skeletons forever. That
  generic copy never overwrites a more precise error already recorded.
- **The latest request to the server decides the connection state.** The
  failure class lives in `unreachable`, which every failed server read sets
  and a successful hydration clears. A subscription the server acknowledged
  also clears it, including a replay reconnect that skips hydration, unless
  a hydration retry is pending: then the retry runs at once and its result
  decides, because a live stream does not prove reads reach the server. A
  failure recorded by a connection that was torn down (a retry, or a switch
  to another server) is dropped. While `unreachable` is set the footer says
  `Unreachable` rather than `Live`, and the connection line names the layer
  that failed - client to edge, authorization, server registration, or
  end-to-end - with the server id and the next command. When the gateway's
  error carries `data.edge_path`, its `layer`, `server_id` and `edge` are
  used as given, and its `online` list, sent on a server-registration
  failure, is named as the servers the edge does see online beside the
  server id the dashboard is linked to. Each failure is stored with the
  server id it was measured on. A failure measured on another server than
  the linked one means the gateway followed a re-link (`cfd link
  --from-edge`): the dashboard re-reads the link status, resets the
  connection as for any server switch, and shows the failure under the new
  server's id. An offline computer is the client-to-edge layer on a link
  through an edge and client-to-server on a direct SSH link.
- **A total failure replaces the shell with one error page.** When nothing has
  hydrated and an error is recorded, `ConnectionError` takes the window
  instead of an empty sidebar and an empty board behind a toast. On the
  local gateway it is never a dead end: the header names the server that
  failed, and **Use another server** lists the other saved servers with
  **Switch** (`link.switch`, which dials the server it moves to, so the
  stopped one is not asked) and, where the gateway serves `edge.link`,
  **Link another server**. That opens the [sign-in screen](#sign-in-screen),
  which `App` shows without a hydrated server; its **Back** returns to the
  error page. A
  server the new link replaces stays saved (`linkConfig` in
  `internal/cli/link.go`), so it is in the list once it answers again.
  Neither is offered for an expired dashboard token or a stopped gateway,
  which cannot answer them. Which hop
  failed picks the copy: `network` says this machine has no network at all
  and names wifi and a VPN, `server` says the server did not answer through
  the selected transport, `gateway` says the local `cfd gui` process
  stopped answering, `tailnet` says the phone got no answer from the server
  that serves it the page, and an access refusal preserves the gateway's own
  reason. A fetch that got no answer at all is `gateway` only on the desktop
  origin, where that process can be restarted; on the server gateway it is
  `tailnet`, because the page came over the tailnet and there is no local
  process to blame and no wifi advice to give. A refusal on the edge path
  arrives as `data.refusal` on the gateway's `503`, and `refusalHop` in
  `src/store/sync.ts` maps its `kind` to a class, never its wording:
  `edge-server` (the edge holds no live registration for the server id;
  `cfd-server edge status` (`cloudfield-server` where `cfd-server` is not
  found) on that host reports the server's side of the
  same connection and can disagree), `edge-not-claimed` (the edge
  recorded the server's owner, and the server has not applied the claim to
  its live connection yet; says to retry), `edge-refused`
  (the edge's other refusals), `signed-out` (no valid device token; gives
  the `cloudfield login --edge` command), `not-member`, `device-revoked`,
  `device-pending`, `admit-failed` (the server failed while admitting the
  device; says to retry), and `server-refused` for the server's other
  refusals.
  The `device-pending` page, which only a server older than this release
  causes, says that server's admin approves each new device and leaves the
  command to the server's own words under Technical details. A failure
  without a refusal on a link through an edge is `edge` when the
  error names the edge's host: the edge did not answer, so it refused
  nothing. `src/store/edge-sync.test.ts` pins the class of each kind. The
  capabilities probe records
  which gateway serves the page before hydration runs, so the first failure
  is classified too. The gateway's message appears in an initially open
  "Technical details" disclosure, and the page suppresses the toast that
  would otherwise repeat it. Retry clears connection state and remounts the
  subscribe-and-hydrate cycle rather than reloading the page.
- **A local token refusal is reported as access failure, not an unreachable
  server.** `connect` reads `GET /api/v1/capabilities` before it opens the
  stream, and a `401` there means the local gateway refused its token. The
  store records that refusal verbatim, stops retrying and tells the member to
  open a fresh URL from `cfd gui`. The token is minted per process and held
  in the tab's session storage, so a bookmarked URL, a second tab or a
  restarted `cfd gui` needs a newly printed URL. On the server gateway
  there is no token check: WhoIs identifies the source address on every
  request, while a tagged node is denied and an unavailable identity service
  reports its own `403` or `503` refusal.
- **The last snapshot paints before the network answers.** After a
  successful hydration, ten seconds after later changes and when the page is
  hidden, `saveSnapshot` (`src/lib/snapshot-cache.ts`) writes the
  workspaces, sessions, members, server info and capabilities to
  `localStorage` (`aether.snapshot.v1:<origin>`; contents and deletion in
  [privacy.md](../docs/privacy.md#what-the-app-stores-on-the-phone)). It deletes
  the entry instead while the capabilities are unknown or name the Android
  app's gateway, which lists `link.status` without `link.repo`
  (`androidGateway` in `src/lib/capability.ts`): another app could serve
  script from that gateway's fixed loopback port. How the server is linked,
  directly or through an edge, plays no part. `connect`
  calls `paintSnapshot` first, on a cold start only (a reconnect to another
  server never repaints the last one): it fills the store, sets `hydrated` and
  `staleSince` (the save time), and seeds `identityKey` so hydration treats a
  different member or server as an identity change and drops the cache.
  `hydrate` still counts a painted store as a first load (workspace
  selection, onboarding redirect) and clears `staleSince` when it succeeds.
  While `staleSince` is set, or a refresh failed, `StaleBanner` shows one
  line under the top bar: *Saved state from 3 minutes ago*, then the
  hydration error verbatim (or *reconnecting*; tap it to read it all), and
  **Retry**, which fires
  the `online` wake below. While it shows (a saved snapshot, or any failed refresh), the
  toast, the empty-board "Cannot reach the server" cards and (below 768px)
  the header connection line stay out, and the banner is the one place the
  failure is written. On a saved snapshot, every `RequestAction` (Approve,
  Deny, Reply, permission choices) is disabled, and `RequestActions` writes
  *Reconnect to act* beside the row: a disabled button shows no tooltip on
  touch. `runCommands` and `handoffCommands` get `stale` too and disable
  every gateway verb and the Send and Close dialogs, so **Mark complete**,
  the **More** menu (which says *Reconnect to act* at its top) and the
  palette cannot act on a session the agent may have moved on from. Each
  saved session keeps its current paused state from `pausedRuns` and its
  confirmed change time as `status_changed_at`; an estimated time is left
  out and estimated again on paint. Any access refusal (a 401 or 403, or a
  `refused`, `signed-out`, `not-member`, `device-revoked` or
  `device-pending` hop, from a load, the stream or the connect probe)
  calls `refuseSnapshot`: it deletes the saved entry and blocks every save
  until a hydration succeeds. On a painted snapshot it also shows the
  connection error instead. A rejected link token does the same and shows
  the expired-link page as before. Switching servers calls it before the
  reload, whose `pagehide` save would otherwise leave this server's state
  for the next one to paint under its error.
- **Resuming from the pocket also reconnects without an event.**
  `connectEvents` runs a 5 s watchdog; a tick more than 15 s late while the
  tab is visible means the page was frozen, and it replaces the socket like
  `online`. `pageshow` (back/forward cache) counts as a foreground return, and
  a `navigator.connection` change of `type` counts as `online` after it has
  been quiet for 1 s, so a burst of interface events reconnects once. Speed
  estimates (`effectiveType`, `rtt`, `downlink`) never count, and a browser
  that reports no `type` never reconnects on a connection change.
- **The sockets reopen on a foreground or network return.** Both
  `connectEvents` and `connectAttach` subscribe to `visibilitychange`
  (visible) and `online` through `onWake` in `src/lib/stream.ts`. A phone
  freezes a background tab's timers and drops its sockets, so a tab coming
  back from the pocket would otherwise sit out the remainder of a wait that
  caps at 30 seconds. Either event clears the pending retry timer and resets
  the backoff unconditionally - a tab that was away cannot know how long the
  failure lasted - and reopens when there is no socket. The two differ on a
  socket that is still there: a foreground return leaves it, since tearing a
  working subscription down would replay the log for nothing and the tab
  being hidden said nothing about the network. `online` did, so it replaces
  the socket whatever state it reached, an acknowledged one included. A
  wifi-to-cellular switch leaves exactly that socket half open: the browser
  goes on reporting it as connected, the store goes on saying Live, and no
  close ever arrives, because the server's end sees the FIN and the phone
  does not. If an attach is still inside its replay boundary, `online` first
  cancels its serial parser and drain with an explicit cancellation signal,
  clears the partial operations, and drops the socket while keeping the
  terminal hidden. The replacement attach starts one fresh hidden replay, so
  no incomplete prefix can become visible and a stale completion cannot reveal
  the old host. A final replacement refusal settles the gate before showing the
  server's error. The event is rare enough that one resubscribe from `lastSeq`
  and one re-attach with its replay are the cheaper mistake. The 30 second cap
  stays for genuine outages, and an attach the gateway refused - or one parked
  on a `session ended` close, whose transcript cannot change again - is an
  answer rather than a failure, so neither event re-asks it.
- **The hydration retry wakes as well.** A re-hydration that fails after the
  first good one leaves a cursor to replay from, so the reopened stream goes
  live without re-fetching and nothing else would restart that timer. A wake
  with a retry pending clears it, resets its backoff and re-fetches at once;
  a wake with none re-fetches nothing.
- A `run.status` event for a session the client has never seen fetches that session
  before the event is applied, which is what keeps two quick transitions of a
  brand new session in order. If the fetch fails the event is unresolved: the
  cursor stays put and a fresh snapshot is taken to repair the store. The
  snapshot holds no Lanes history, so when the event is one Lanes holds that
  workspace's is dropped and a mounted Lanes view reads it again. A
  `run.deleted` event removes the session from every connected dashboard; a
  `run.status` event that raced a local deletion treats a `404` re-fetch as
  resolved instead of forcing a redundant hydration. An event naming an
  unknown workspace re-fetches `workspace.list`, because workspaces arrive
  only by fetch and a session under an unknown one would render nowhere. An event
  whose actor is not in the members map re-fetches `member.list` for the
  same reason: no `member.*` event exists, so a teammate who joined after
  hydration would otherwise render as a raw ID forever. A
  `workspace.timeline` entry of kind `handoff` re-reads its session the same way,
  because a handoff publishes no `run.status` event to carry the new owner.
  So does a `note` on a session it holds whose message names Always allow,
  except an automatic answer's ("allowed automatically …"), because an
  Always allow change publishes only that note. An automatic answer's note on
  a session shown as asking reads its Always allow state once. The running sessions held
  under it, at every level, are re-read with it, since they follow the change and get no note; a finished one's record
  never carries the state.
  A `run.status` that takes a held session into or out of running reads its
  `auto_allow` and `auto_allow_off` again, which that event does not carry.
  Opening a live ACP stream or changing the agent mode also refreshes the
  choice. If the agent refuses its bypass mode or leaves it, the implicit
  default stops until the agent returns to that mode.
  The server ends a choice whose member can no longer steer the session, so
  the events that change who may steer read the state of every
  running Enhanced session using that workspace, as its own or an extra
  repository, again: a `workspace.access` grant, revocation or new owner,
  and the workspace note "workspace settings: steer_others set to …", the
  only event a steer-others change publishes; that note also reads the
  workspaces again, so `steer_others` is fresh. A change of a member's role
  and a member's removal publish no event of their own to other members,
  but the server ends each choice such a change takes away and writes the
  note "Always allow was turned off: *name* may no longer steer this
  session" on its session, which re-reads it and the sessions under it as
  any Always allow note does. Every read carries `auto_allow_lost_by` with
  the two fields.
  `run.title`, `run.model`, `run.effort`, `run.protected` and `run.archived` follow the
  same fetch-first rule on a session the client has never seen; `run.controller`
  skips an unknown session, whose snapshot carries the holder. `run.account`
  likewise skips an unknown session, and on a known one replaces
  `account_member_id` and `requested_account_member_id` with the payload's, so
  the header names the new account at once. `run.children` re-reads its session,
  which carries the session's own subsession setting and `detached`.
  A `server.update` event lands in the `server` slice, which feeds the update
  prompts.
- **`run.agent` events set a session's `toolActivity`** (`{verb, target, at}` on
  the session record, `src/store/activity.ts`), so a state line can say
  "Reading src/auth.ts" without opening a socket to the session. A tool call
  sets the present tense with the call's detail (file, command, task) or the
  tool name as the target; the tool result that follows turns it past tense
  ("Read", "Ran", "Edited") or `Failed`; a subagent reads "Delegating". An
  Enhanced session's event carries `verb`, which the line shows as is.
  Calls in flight are kept by `tool_use_id`, so a result ends the call it
  names: while another call still runs, the line shows the newest one. Only
  sessions whose agent has an adapter emit these events, so `toolActivity` is
  optional everywhere. An event about a session the client has not loaded is
  dropped rather than fetched. A status change - a turn ending or
  starting, a reopen - clears the activity, so an earlier action never
  reads as current; a session re-read keeps it only while the status is
  unchanged, since no snapshot carries it.

**The capabilities descriptor is the transport seam.** The store holds the
`GET /api/v1/capabilities` answer (`gateway`, `methods`, `ws`, and `local`
where the gateway has local verbs - the server gateway omits it), and
`useCapability()` in `src/store/hooks.ts` wraps it as three predicates -
`hasMethod`, `hasLocal`, `hasWS` - with `methods: ["*"]` meaning everything
and a missing `local` meaning no local verb is available.
When the descriptor is `null` (a gateway that predates the endpoint), the
fallback is the read-and-message method set every gateway has always served,
`events` and `attach` sockets, and no local verbs, so an unknown gateway
degrades to monitoring rather than to "everything". Views gate on these
predicates rather than sniffing the URL, which is what lets the same SPA
render against a gateway with or without the local surfaces
(`docs/local-gateway.md`).

**Capability is half the gate; the caller's role is the other half.**
Transport capability answers what the gateway can carry, not what this member
may do. `useSelfRole()` and `useIsAdmin()` in the same hooks file read the
role off `server.info`'s member record, and every admin affordance needs both
predicates: the gateway can carry the method *and* the caller holds the admin
role. Reads are gated on capability only, so the roster is reachable on the
server-hosted dashboard as well as through `cfd gui`; the server remains
the authority and checks every call again. A non-admin cannot edit membership
or roles but can grant or revoke access to their own agent account.

Every request goes through `src/lib/api.ts` - the only module that knows route
shapes, gateway authentication and error decoding. It carries exactly the
methods the views call. Control calls use `POST /api/v1/<method>`. A refusal's
`ApiError` message is `<method>: <server message>`, or the server's message
alone when it already starts with that method. The diff
patch, disk gauge and capabilities descriptor are read through `GET`;
development and retained capture bytes also use an authenticated binary `GET`,
not base64 in control JSON. The shared browser's observation-only WebSocket is
`/ws/dev/browser/{run_id}`; actions stay on the typed HTTP control API.
`cfd gui` sends its per-process token as `Authorization: Bearer` on HTTP
and as `?token=` on WebSockets. The server-hosted gateway sends no token;
WhoIs authenticates each request.

The disk gauge in **Insights › System** (the Disk tile and the Storage
section) renders when `server.info` carries a `disk` object (`used_bytes`, `total_bytes`). That field does not arrive with
`server.info`: the gateway serves the number on `GET /api/v1/disk` and the
team reads write it onto the stored info, which is the gauge's only reader. The field
stays optional and the gauge stays hidden if the read fails. What `statfs`
answers is the whole filesystem holding the data directory, not the directory
itself, and the gauge is labelled as that: it is the number that says whether
the box is running out of room, and claiming it as Cloudfield's own usage would
be an invention.

`account.usage` is the quota RPC used by Settings > **Usage**. Its params
are `{account_member_id?: string, refresh?: boolean}` and its result is
`{account_member_id, providers}` with independently decoded Claude/Codex
provider rows (`status`, `windows`, optional `plan`, `updated_at`, `retry_at`,
`error`, and `checked_at`). The provider endpoints are subscription services
whose response shapes can change; the server owns credentials, fixed provider
hosts, bounded fetches and cache policy. The dashboard does not refresh
tokens, run provider CLIs, or infer billing/history. The section reads on
open, on an account change, on reconnect and on its refresh button; nothing
polls. An older server that does not know this method is shown as needing an
update.

### Actions

The session’s **More → Switch subscription** dialog reads
`run.subscription.list` when it opens. It shows the current login and waits
for `run.subscription.switch` to finish before closing. The session owner
sees it in the desktop and phone session headers when `server.info` lists
`subscription-switch` and the gateway serves both `run.subscription.*`
methods.

Every action the dashboard sends falls in one of two categories:

- **The client can predict the result**, such as adding a note: the change
  renders at once and is confirmed or reverted when the server answers. A
  refusal reverts it, puts back what the user typed, and shows the server's
  error verbatim (`errorSentence`, inline `Callout`).
- **The server decides the result**, such as approving a teammate's message:
  only the control that sent it shows a pending label, within one frame, and
  past the deadline it reads "Still waiting for the server…".

The deadline is `optimisticDeadlineMs` (`store/optimistic.ts`, 5 seconds).
The slowest `run.room.post` measured through the local gateway over SSH
under load took 57 ms (p99 42 ms); each gateway RPC also costs about three
edge round trips, which were not measured, and 5 seconds leaves room for
three 1.5-second round trips.
`optimistic()` there runs a predictable action: it calls `apply`, then
`send`, and either `confirm`s the server's answer or `revert`s on a refusal
or at the deadline. The returned outcome carries the error and a `retry`
that resends the same request, so `send` must carry one idempotency key
across calls or be idempotent by nature. An answer that arrives after the
deadline is still `confirm`ed, and the store dedupes it by id or idempotency
key, so a late success shows as saved once and clears the error. Once any
attempt of a mutation is answered, no attempt of it reverts, and a **Retry**
still pending resolves as that success. A late
refusal resolves the unanswered outcome's `refused` promise with the
server's error, which replaces the timeout failure and drops **Retry**,
unless an attempt of that mutation was answered first.
Only a JSON-RPC error from the server is a refusal; a failure that carries no
answer, such as `Failed to fetch`, a gateway 502 or 504, the local
gateway's `server unreachable:`, `network unreachable:` or
`server did not answer`, or any error whose data carries an edge-path
`refusal`, is treated like the deadline,
with its own error text and **Retry**, because the server may have
committed.

A server-decided action locks only its own control, and the siblings a
second press would race with, such as the Deny beside a pressed Approve.
`usePastDeadline` (`store/optimistic.ts`) turns true once a pending flag has
held for the deadline; the label then reads "Still waiting for the server…".
Past the deadline, **Cancel** stops waiting and unlocks the control, only
where a resend is deduped or refused and the eventual result still shows:

| Control | Pending label | Cancel past the deadline |
| --- | --- | --- |
| Question **Reply** (Details) | Replying… | Yes: a resend of the same text reuses the idempotency key, and the reply arrives as a room event |
| Teammate message and permission **Approve** / **Deny** (Details) | Approving… / Denying… | No: a second decision would race the first, and its "already decided" refusal would sit beside the first's success |
| Held typed wake **Type it now** / **Dismiss** (Details and its Chat row) | Typing… / Dismissing… | No, for the same reason |
| Composer **Send** and the Enhanced pill's Send, Steer and Queue | Sending… | Yes: the draft keeps its idempotency key, so a resend delivers once |
| Enhanced pill's **Interrupt**, **Stop waiting** and **Resume**, and a session option | None: the pill dims | No: these carry no key, so a late interrupt could stop the turn sent after it |
| **Create workspace** | Creating… | No: `workspace.add` carries no idempotency key |
| **Launch** (New session) | The checkpoints of the start over the box | Leaving the page, or its **Cancel**, works at any time; the request keeps going, a success still opens the session, except an Enhanced one, whose toast offers **Open** instead and whose images are still sent, and a refusal shows as a toast |
| Close dialog **Merged** / **Abandoned**, over another verb's pending prediction | Closing… | The dialog's **Cancel** closes it at any time; the answer shows as a toast |
| Workspace settings **Save**, budget **Set** / **Clear budget** | Saving… / Clearing… | The dialog's own **Cancel** closes it at any time; the call sets values, so a repeat is harmless |
| **Save identity** | Saving… | No: a second save could reach the server before the first and be overwritten by it |
| Settings **Connect my GitHub account** | Connecting as *account* (*provider*) | No: each press asks the server for a new claim code |
| Device **Sign out** (confirm dialog) | Signing out… | The dialog's **Cancel** turns into **Close**; it and `Esc` close the dialog while the request keeps going. A late success still refreshes the list and toasts; a late failure shows as a toast |
| Schedule **Unschedule** | Unscheduling… | No |
| Member **Remove** (confirm dialog) | Removing… | Closes the dialog, as for Device **Sign out** |
| Giving up your own admin role (confirm dialog) | Becoming *role*… | Closes the dialog, as for Device **Sign out** |
| Logins **Automatic** / **Use for shares** switch, **Move up** / **Move down** (Agents) | Saving… / Moving… | No: the control stays locked until the server answers and the list is read again |
| Login **Rename** **Save**, **Remove** (confirm dialog) | Saving… / Removing… | No: the form's **Cancel** stays locked while the call runs |
| Invitation **Create invite** | Creating…, and the new row reads Creating… | No, and no **Retry**: the row stays until the server answers, and the answer carries the join link. The dialog's **Cancel** closes it while the request keeps going; the answer then shows as a toast. A refusal drops the row and shows the error; a failure with no answer re-reads `member.invitation.list` once and keeps the invitation if the server holds it, else drops the row |

## Home page

`src/routes/board/` is **Home**, the default center view and the triage surface,
reached through **Home** in the app header; the sidebar owns the session
explorer and primary New session action. The **Board / List / Map / Lanes** tabs
in the view header choose the layout, stored per workspace in `aether.ui`:
triage columns, the same groups as one list, a session canvas, or a timeline of
sessions. **Board** shows three columns, **Needs you**, **Working** and
**Finished**, each a `bg-chrome` well headed by its name and count that
scrolls on its own under that header. **List** stacks the same three groups
full width in one scroll, with Finished collapsed until opened. `board()` in
`src/routes/board/selectors.ts` reads `runGroups`, so the board has the
sidebar's scoping, ordering and [owner filter](#sidebar): Needs you spans
every workspace and sorts oldest wait first. The filter sits in the view
header's actions for all four views, 160px wide so the view tabs beside it
do not move as the name changes; under 768px it shows only the chosen
person's avatar, or the Everyone icon. The board measures its own width, so the
sidebar and the assistant panel count: under 648px, where three 200px
columns do not fit, **Board** renders the list layout and the **List** tab
is hidden. A group of more than 60 cards renders only the cards its scroll
shows (`card-list.tsx`, virtua).

In a flat session list (`run-list.tsx`) a root lists its subsessions
under it with a toggle naming the count (**Show 2
subsessions**). Subsessions start shown, and a folded one that needs you still shows. Nested rows add the model to the
agent. **All workspaces** leaves out the finished subsessions the sidebar
does (`withoutSettled`), from its rows and its count, except one with
sessions under it.

A card (`run-card.tsx`, on the `Card` primitive) has three parts:

1. the head: the agent's coloured `AgentGlyph` and the title (`runLabel`),
   two lines at most;
2. the description: the Needs you reason in the text colour, elsewhere the
   state's reason (`stateDetail`) in muted; two lines at most, one on a
   Working card, whose live tool activity must not change the card's
   height; a card whose reason only restates its state has none;
3. the footer: a `StateBadge` with the state label, compact wait or change time
   ("4m") and the workspace name for a session outside the active workspace or
   across several repos, which truncates first; then the agent name
   (`agent.list` `display_name`, else the session's `harness` value), owner
   avatar, `+added −deleted` from the newest `run.diff` snapshot (`N files`
   when that snapshot is `truncated`, because its counts are only a floor,
   and **Diff not current** in `state-failed`, titled with the time and the
   server's error, when it carries `not_current`),
   the `card:meta` slot (file overlaps, sync) and the Needs you action.

The agent name shows once the card is 365px wide, where the description and
footer also indent under the title; a narrower card keeps it for screen
readers only. Device and merge-proposal cards use the same frame.

A click anywhere on the card opens the session. `useBoard` reuses a
card's previous object while it is unchanged (`dequal`), so the memoized
`RunCard` skips it.

A **subsession** is a session that another session's agent started with
`cloudfield-internal subsession start` ([subsessions](plans/2026-10-26-subsessions.md));
its parent is that session and its root the top of the tree. Every surface reads
one hierarchy: `runParents` in `map-layout.ts` takes a session's parent
from `parent_run_id`, and
`runTrees` in `src/store/selectors.ts` folds each tree under its root. Child
sessions fold into their
root's card, which adds "N subsessions" and a `StatusMark` count per state.
Subsessions never appear as separate cards. One that needs you puts its root
in Needs you, and the card's description names it:
"`<purpose>`: `<reason>`". A subsession whose parent is not loaded is its own
card. A subsession's label (`runLabel`) is its `child_purpose`, so the palette,
which searches every session, finds it by purpose.

A Needs you card shows its primary action on hover, on keyboard focus and
always on a touch screen (`card-action.tsx`). Each condition in
`src/lib/needs-you.ts` names one action, which the card and the sidebar row
both show:

| Condition | Action |
| --- | --- |
| Enhanced turn interrupted or stopped short, an `owed-wake` or `ready-not-queued` stall, or a `needs input:` question | **Reply**: on the card a popover composer whose message goes through `run.inject` (`Mod+Enter` sends), and which keeps its draft with "Message not sent: <the server's reason>" when the server does not send it; a composer left open when the session turns to a stall a message does not answer reads "A message no longer answers what this session needs. Open it instead." and sends nothing; in the sidebar it opens the session's Chat view with the composer focused |
| Native permission or question on a Standard session; blocked, held, or an Enhanced failure | **Open terminal** |
| Native permission or question on an Enhanced session, or teammate question | **Answer** |
| Usage limit with no account to move to | **Open** |
| Teammate's message waiting for the controller | **Review message** (the session's header says **Agent mail** for a held [typed wake](../docs/harnesses.md#typed-wake)) |
| Unreviewed finish | **Review** |

A card or map card whose session can resume shows a small `secondary`
**Resume** at the end of its footer, without hover. On a Needs you card it
replaces a plain **Open**, since the card opens the session; any other action
stays beside it.

Every action but Approve and the card's Reply goes where the condition's
`target` points: an agent's request or question opens the session's
`defaultView` (Terminal for Standard, Session for Enhanced), a blocked, held
or failed Enhanced session its Terminal view, an unreviewed finish its Changes
view, and a teammate's question or a usage limit the session's last chosen
view. Until the session's record loads, an agent's request also opens the
last chosen view.

While a card has focus, `r` replies and `o` opens (the `card`
key scope, pushed only then and only for the actions that card offers, so
the keys stay free elsewhere). Closing the reply composer returns focus to
the card. A failed send keeps the draft and shows the server's error. The
open composer, its draft, the send in flight and its error live outside the
card, keyed by session (`useReply`), so a card that remounts - its group
crossing 60 cards, or a move to another group - keeps them and still reads
**Sending…**. A send closes or marks failed only the reply it was sent
from, never one opened after it. Authenticating as another member or
server drops the reply.

**Finished footer.** The Finished heading counts every finished row in
scope, read or not. **Show older (n)** reads the next 100 of the n rows the
dashboard has not read, or of the archived ones while they are shown.
**Archived (n)** swaps Finished for archived sessions in
scope (the owner filter applies); **Back to Finished** returns. Archived sessions have no
automatic deletion countdown. **More finished-session actions** (`…`, in the Finished
heading, only when it has an item) holds **Archive finished sessions…**. It
opens the store-hosted confirmation (`src/components/palette/clear-done-dialog.tsx`,
drawn by `src/routes/board/clear-done-dialog.tsx`) over a plan snapshotted
when it opens: `clearDonePlan()` in `src/lib/commands.ts`, over the whole
active workspace whoever owns the session.
The archive confirmation first reads every finished session of the
workspace the store has not read, subsessions included, showing **Checking
sessions…** meanwhile, so its count is of them all; every session whose end
is still under way is already held.
`runClearDone()` runs at most six calls at once,
continue past failures and report each session's real error; archive counts
`CodeNotFound` as done. Archiving hides a session whose status is final or
`completed` (`isTerminal`) from every group without deleting its history.
Before the archive confirmation offers its count, it reads `run.close_check` for
the plan's completed sessions, 50 at a time, and keeps back, with the server's
reasons, each one that still has live subsessions, a pull request not merged
or sessions waiting on it; the server refuses those too, and a
completed session whose result still awaits review, which the single Archive
command does not offer.
The same confirmation offers live sessions that are idle and done:
`idleArchivePlan()` (`src/lib/idle-archive.ts`) takes a running or parked
session whose agent replied, or whose turn ended without a report, with
nothing that needs you, no pending request, no reported wait, no live
subsessions or held background tasks, not paused, and no open parent. The
batched `run.close_check` then says how long each has been idle
(`idle_since`, from its last use) and whether it closes as merged (`merged_pull_request`, else
abandoned); one changed within 24 hours, or on an older server that does not
report `idle_since`, is not included. Each row leads with
its outcome, then why ("Closes as merged · idle 3d, replied"). One with a
close warning, a failed check, or an older server that cannot tell its
outcome starts unchecked and says "Check to close anyway", or "Closing
anyway" once checked; the rest start checked. The section header's select
all takes only rows without warnings, so a warned row always needs its own
click; it shows a full check only when every idle row is checked. On a phone
the Idle header stays at the top of the scrolling body. Every other live session in scope is listed under **Not included**,
collapsed, with what keeps it. The title and primary button say what happens
("Archive 5 sessions, closing 2 first?", **Close 2, archive 5**), Cancel
holds the focus with its ring drawn, and **Check again** rebuilds the whole
plan, as does the retry shown when an idle session's check failed. With idle
sessions offered but none checked the title reads "Choose idle sessions to
close and archive"; "Nothing to archive" means nothing was offered. On desktop the Idle list scrolls in a bounded box that fades at the
bottom while more is below; on a phone the sheet scrolls instead. Each checked session is
closed, then archived, unless it changed since the plan saw it (its status,
review, state, pause or pending requests); one deleted meanwhile is dropped
without an error, and a skipped or
failed close leaves it live and unarchived, and the toast names each session
that failed with its error.

**Empty board.** With no sessions in scope the board names the first unmet
requirement, with one sentence and one button:

1. no workspace: **Add your repository** (onboarding, Repository step); a
   collaborator on a server with workspace access, whose live list is empty,
   gets **Ask for workspace access** with **Check workspace access** (the
   same step) and, with no agent installed, **Set up an agent** (Agents);
2. `files.tree` answers `CodeUnavailable` (no repository yet): **Push your
   base branch**, with the server's error (onboarding, Repository step); any
   other failure shows as an error instead. The check repeats when the window
   regains focus;
3. `agent.list` reports nothing installed: **Set up an agent** (Agents);
4. the owner filter hides every session in scope: "No sessions of Bob"
   ("No sessions of yours") and **Show everyone's sessions**, which clears
   it. Map and Lanes say the same when the filter empties them and the
   chosen person has no older or archived session left to read; otherwise
   they say "No sessions in this view.";
5. otherwise: "A session is one agent working on its own branch in its own
   sandbox, a container or virtual machine on the server." and **New session**, for members who may launch.

Loading shows two delayed card-sized skeletons per group; a hydrated empty
group says "Nothing here.". When the owner filter hid every Working and
Finished session of the workspace while Needs you holds a card, Working and
Finished say "No sessions of Bob here." with **Show everyone**, as the
sidebar does. An unreachable server shows its error in place of the
columns.

**Motion.** Switching between Board, List and Map changes the cards at
once. A live update that moves one to eight cards to another column glides
them and the cards they displace (`useMoveGlide` in
`src/routes/board/glide.ts`). Each Board column clips its own scroll, so a card that
lands in another column glides only vertically there and fades in.
Hydration, a reconnect's snapshot,
a change of workspace, owner filter or archive view, and reorders within a column
change at once, and virtualized groups never glide. Under reduced motion
every change is instant. A polite live region reads "N need you" when the
Needs you count changes.

### Map

**Map** exposes every individual session, subsessions included, finished ones
too. `mapRuns()` reads
the unaggregated `runRows()` presentation rather than Board's folded cards, and `useMapRuns` reuses unchanged card objects
(`dequal`), so a `run.agent` event re-renders one card. A map card opens that
individual session; its primary action still targets the condition that needs
the viewer.

A map card (`map-card.tsx`) has three rows: the agent glyph in a tile, the
session's label over a muted line (agent display name, model, and the workspace
for a session outside the active one) and a `StateBadge`; the reason, two lines at most, in the text colour when it
needs you and muted otherwise; and a meta row with the owner avatar when
it differs from the section's, `+added −deleted` (or **Diff not current**,
as on a board card), the compact age, the
`card:meta` slot, the card's action on hover, focus or a touch screen and, on
a parent session, the fold button. The action and fold button keep their full
width; when the row runs out of room, the rest is clipped from the
`card:meta` end.

The **Map workspace scope** picker selects the active workspace or **All
workspaces**, without changing the sidebar's selected workspace or Board's
triage scope. The owner filter narrows individual Working and Finished
sessions to the chosen person's. As in Board, Needs you stays visible
across workspaces and owners.
Cards from another workspace, and all cards in All workspaces, name their
workspace. **Archived (n)** replaces Finished sessions with individual archived
sessions while keeping Needs you and Working visible; **Back to Finished**
returns. Archived sessions obey workspace and owner filter, and an all-archived scope
keeps the toggle available. **Show older (n)** reads the next page of the
list shown, as in Board.

The Sessions strip counts every card in scope, folded subsessions included: **Sessions
N**, **N working**, and the **N needs you** and **N failed** chips. While the
server holds sessions in scope that are no card yet, it reads **Sessions N
shown**. **N failed** stays exact: it adds the failed sessions the server
counts that are no card yet. Each chip
opens a list (oldest wait first; newest failure first) whose rows bring the
session into view: its family unfolds if folded, the camera centres it at a
readable zoom, and its title takes focus. The failed list ends with "n more
not loaded" while some are no card.

`map-layout.ts` lays out units: a standalone session, or, for a session with subsessions
, a `family` unit with every descendant hanging under the root, captioned
"N subsessions", whoever owns them. N is the server's count. Opening the Map
reads 100 finished subsessions across the families in view, the failed ones
first and then the newest; a
family with more shows **Show older (n)** beside its caption, which reads
its next 100, and its fold button then reads "n shown", the cards it folds.
A session in Needs you elsewhere counts only the subsessions shown with it
and reads none: its finished ones are outside the scope too, so no page
would add a card. Relationships come from `parent_run_id`
(a detached subsession is its own unit). Up to four subsessions hang in one row from
a bus; five or more fill four fixed columns row by row, each on a rail, so a
new subsession is appended without moving the others.

Units are placed newest first by the root session's `created_at`: each takes the
highest free spot in a band of one common width, leftmost on a tie, so the
newest sit top left and older units fill the room under short neighbours.
Subsessions keep spawn order. Sections stack the
viewer's sessions, then other owners by their newest unit, then **Needs you
elsewhere**: Needs you runs present only because Needs you ignores scope and
the owner filter, last so their churn never reflows the rest: the band width and framing
come from owner sections alone. With two or more owner sections each is
framed and headed by its owner and count; Needs you elsewhere is always
framed. A teammate's subsession under your session shows its owner's avatar.
Section headers and family captions grow as the camera zooms out so a distant
map still reads; a caption grows only into the gap above its unit.

Geometry is fixed per text size and pointer. State, reasons, titles,
timestamps and profile edits never move a node. A repack happens only when
sessions are added or removed, ownership or relationships change, a family folds,
or the text size or pointer changes; moved units and cards glide from their
old place, new cards fade in, removed ones fade out, and the camera stays.

A parent's fold button shows its subsession count; folded, `+N`. Folding
fades the subsessions out and repacks, and the camera follows so the parent
stays where it was on screen; a folded family never unfolds by itself.
When hidden subsessions need you the button turns the needs-you colour, as
`+N · k need you`.
Unlike the sidebar, whose fold keeps Needs you subsessions visible, the Map
never moves cards on a state change. Folds persist in `aether.ui`
(`boardMapFolded`), pruned to sessions that still exist.

- Drag the canvas or a card to pan; releasing a drag never opens the card.
  A press released outside the canvas cannot pan on hover or consume the next
  deliberate card click.
- Scroll to pan; Shift-scroll pans horizontally. Ctrl/Cmd-scroll zooms around
  the pointer. Touch supports dragging and two-finger pinch zoom.
- With the canvas focused, arrow keys pan, Shift increases the step,
  `+` / `-` zoom, and `Home` / `0` fit all sessions.
- **Zoom out**, the zoom percentage, **Zoom in** and **Fit** remain available
  in the wrapping Sessions toolbar. Tab reaches every session, its action and its
  fold button in placement order, bringing an offscreen focused card into
  view.

`aether.ui` stores Board/List/Map/Lanes per active workspace and the map camera per
workspace/all-workspaces, owner filter and archive scope. These origin-local
preferences survive view switches, navigation and reloads. A new camera
fits all sessions once, unless that would zoom below 50%: then it opens at 100%
on the top left, where the newest sessions are, panned just enough to show the
first unit's top card whole, so a wide family on a phone opens on its
parent. Live metadata, added or removed
sessions and viewport resizing never reset a chosen camera. Use **Fit** to frame
the changed set. Cameras saved before this layout (persist version 9) are
dropped once.

### Lanes

**Lanes** (`src/routes/board/lanes/`) draws every session in scope as a lane on
one time axis, so you can see what ran when and how the sessions relate. It shares
Map's scope picker (labelled **Lanes workspace scope**), **Archived (n)**, and
Map's merge-proposal and device strips, and follows the owner filter. The toolbar adds:

- **Time window**: 1h, 6h, 24h or 7d. Without a choice it opens on 1h while
  any session is working, else 6h. Ctrl/Cmd-scroll zooms around the pointer and
  the control then reads **Custom**.
- **Links**: which relationships to draw (Agent messages, Overlaps).
- **Group lanes by**: status or owner.
- **Show finished**: a switch; off, finished sessions draw no lane at all
  (see Sections). While **Archived** is on, it reads on and is disabled.
- **Legend**: every bar fill, mail mark and link style with its meaning.
- **Now**, shown only after panning into the past. While the window ends at
  now it follows now.

The axis counts back from now ("−20m") up to an hour wide; wider windows
show clock times, and 7d weekday and date. Shift-scroll, a sideways wheel or
dragging the track pans; the history page loads as the window reaches it.

**On a phone** (below 768px, and in the Sessions tab's **Lanes**) the label
column is 36% of the width, between 112px and 160px, and holds each session's
title, status mark, agent glyph and age. Titles stay in that column while the
track pans; bars carry the state words, cut with an ellipsis. With a touch
screen (`coarse` pointer) the time window's buttons are 44px wide. Everything else folds into one **Filters**
popover: **Workspace** and **Group** selects, an **Archived (n)** switch, under **Show** a **Finished sessions** switch and the relationship checkboxes, **Legend** and **Reset**. The
button counts the filters changed from their defaults (this workspace,
finished shown, not archived, every relationship shown, by status) and turns
accent while any is; Reset restores them. Axis labels that would touch are
dropped. The track keeps the room the live mail arrow needs left of now.

**Sections.** By status, sections follow the sidebar: Needs you (oldest wait
first), Finished: review and Working (newest start first), then Finished
(failed first, then latest end). Finished starts folded into one summary lane ("34
finished · 3 failed", failed ones counted apart) whose strip shows each moment's outcome. By owner, there
is one section per owner, yours first; its finished sessions start folded into
one such lane after the rest, and a folded owner section still lists the
sessions that need you. A section header counts the sessions that
ended before the window and offers the next wider window. The count includes
the finished sessions the store has not read, which are all older than the
window; it reads "N+" while finished rows are left whose subsessions the
server has not counted. When no session reaches
the window, a line above the lanes says so; the axis stays, so panning and
zooming still reach older sessions. A session with subsessions lists as a header lane
(the session's title, "N subsessions" and their counts, with the Network glyph)
followed by the session and its subsessions, oldest first, in the
section of its most urgent member. In a live family the finished subsessions
fold into one summary lane after the others, a failed one counted there too;
subsessions that work, await review or need you stay listed. A family starts
open while live with eight unfinished subsessions or fewer, or when a
subsession needs you; folded, it draws its parent's bar and a strip of its
subsessions' most urgent state over time, and still lists any subsession that needs
you or awaits review. Every summary lane and header has a chevron and opens and folds like any
other tree item.

With **Show finished** off there is no Finished section, no finished
subsession in a family and no summary lane; a live session that has ended
still heads its family. The "ended before this window" counts then leave out
finished sessions, which a wider window would not bring back, and when only
finished sessions reached the window the line above the lanes says so and
offers **Show finished**.

Fold choices and the switch are kept per scope (a workspace, or All
workspaces) in `aether.ui` as `laneScopes`, across leaving the view and a
reload; the newest 200 choices per scope are kept. Needs you is the
exception: folding it lasts until the view unmounts, so a remembered fold
never hides a session that newly needs you.

**Bars.** A bar runs from the session's creation to its end or now. A dashed
outline covers Starting (queued and provisioning); then each span takes the
state `run.status` history gives it. History knows only the server's
needs-attention, so a past span reads **Needed attention**; the span since
the last change shows the viewer's own state (`presentRun`), which alone
knows Needs you, Paused and Finished: review. A request opened in a running
turn changes no status, so a Needs you dated by its request (a permission,
a question, a queued message) starts when the request opened, the time the
card and sidebar show, and runs to now as one segment. Before it, the last
history point holds until the request; only a session with no history point
takes the server's state, or Running when that state is the request itself.
Once a session ends, its working spans take its outcome's colour, so only
live work reads Working. Time before the history read is a dotted outline that says "History not loaded";
if the read fails, bars fall back to the current state and a **Session history**
callout shows the server's error with **Retry**. A working bar has a 2px end
cap and its activity text shimmers; a Needs you bar ends in a **Needs you**
tag. A session awaiting review never gets that tag; its label carries a
review-tone **Finished: review** chip instead of the Needs you chip. Finished
bars add "took 18m" after their end when there is room.

**Messages and overlaps.** Agent mail (`coord.message`, bundled per lane
pair within 24px) draws as marks joined by a hairline: a dot on the
sender's bar and a ring on the recipient's, at the send time, on the bar
edge facing the other lane, and a thin line between them under the bars.
The hairlines are fainter below 768px. Marks within 8px on one edge merge
and show their message count. Mail into a folded family or a summary lane marks that lane. Mail with a session that
has no lane in this view (another workspace, hidden by the owner filter or **Show finished**) keeps its
drawn end, marked on the top edge. A mark's or link's tooltip names sender,
recipient, time and how many messages are not yet acknowledged; a session
folded into a family or Finished keeps its own name and counts.
Each lane's accessible name ends with its mail, such as "messages: sent 2 to
Reviewer and received 1 from Reviewer, 2 not acknowledged".
Mail is not parentage: subsessions show as a family, and nothing draws
dependencies.

Mail that arrives while the view is open (`appendLaneEvent` records it in
`laneArrivals`; history pages never do) also draws a dashed arc from
sender to recipient and tints the recipient's lane; both fade out by 4.5s
and leave the marks. Mail sent over a minute before it arrives (a reconnect
replaying the log) and mail outside the time window draw none. More mail
on the same lane pair restarts its arrow with a count, at most three show at
once (a new pair replaces the oldest), and arrows at one moment step 16px
apart, starting 28px left of the window's end. Both ends sit at the send
time, and the arc bows left by 0.3 of its height (at most 56px), so it
stays clear of the now line and the bars' end caps. An arrow under 24px
tall, such as between adjacent lanes or a stub, stays straight so its head
points at the recipient.
An arrow follows a family that folds or opens while it shows. An end scrolled past the rows gets a pinned **to**/**from** button
that moves to it; mail with a session outside the view draws a short stub
labelled with that session, with the same button when its lane is scrolled
away. Nothing draws while the tab is hidden or Agent
messages is off. A second polite status line announces each burst once,
1.5s after its first message ("New message from Lead to Reviewer", or "3 new
messages: ...", listing at most three pairs).

Hovering, focusing or selecting a lane draws its mail as solid links (a dot
at the sender, an arrowhead at the recipient, hollow until every bundled
message is acknowledged) and greys every other mark and hairline. Chips on the lanes'
labels count that mail from the focused lane's side: `↔ 3` on the focused
lane (sessions it talks with), `→2 ←1` on each of them. Sessions past the
scrolled rows get a pinned **↑**/**↓** button that moves to them, and mail with
sessions outside the view gets a dashed note. File overlaps draw for the
focused lane only, at the now line. Moving the pointer onto a link, mark or
pinned button keeps the lane that drew it. While the pointer heads for one of
the lane's pinned buttons and keeps closing in, the lanes it crosses wait:
one it rests on for 150ms, or crosses after a second and a half, takes the
hover. An
open popover keeps the lane it opened from in focus: lanes the pointer
crosses, or that lie under the popover, show only the hover band until it
closes. Clicking a mark or link opens its
facts, every bundle a merged mark holds;
a mail link reads the bodies through `coord.messages.list` (the thread, else
each sender's newest page, since a mark on a folded lane can bundle several
senders) and shows them with `MessageRow`. [Lanes](design-system/surfaces.md#lanes)
has the colour coding.

**Popovers.** Clicking a bar or pressing Enter on a lane opens its popover
(with one open, one click on another lane, mark or link moves it there,
clicking its own lane again closes it, and dragging the track or a pinned
button closes it):
"agent · state", the title, when it was created and its age (or how long it lasted),
the reason, next step, branch and diff,
unread mail, pending inputs, overlaps and the state span under the pointer,
then the card's primary action (Reply opens the same composer as a card),
**Resume** where the session can resume, **Open session** and, for
Enhanced sessions, **Show agents**, then the
lane's **Messages** by session (`→ sent 2 · ← received 1`, then each bundle with
its direction, time and "not acknowledged"; a session's name moves to its
lane) and any overlaps, each opening the same facts as clicking its link. A popover whose lane leaves the view, as when its session folds
into Finished, closes and puts focus on the lane that now draws the session. Show
agents inserts the session's subagents as sub-lanes: from the live session when
the session is open elsewhere in this tab, else from one `run.acp.history` page of
1000 items, which the empty state says. Selecting a sub-lane opens the
subagent. Escape closes and returns focus to the lane. A session lane that
can resume ends its label with a **Resume** link, and a folded family lane
has one for its parent in the line under its title, whose popover offers it
too. The links take no tab
stop: Enter opens the popover.

**Keyboard.** The lanes are one `tree` named "Session lanes" with one tab stop: Up
and Down move, Home and End jump, Right opens a section, a family or a session's
agents (or moves into it), Left closes it or moves to its parent, Enter or
Space opens the popover or toggles a header, and `o` and `r` open and reply as
on a card. Focusing a lane draws its mail as links and
chips, and its popover lists every message, so nothing depends on hover. The axis is a separate tab stop,
**Timeline window**: Left and Right pan by a tenth, `+` and `-` zoom, `0` or
Home return to now. A polite status line announces sessions that turn Needs you,
Failed, Finished: review or Completed, gathered for 1.5s and at most three at
a time (the Session tree panel's announcer, `src/lib/use-announcement.ts`).

**Data.** `useLaneHistory` holds `laneHistory` in `src/store/lanes.ts` while
the view is mounted and reads `workspace.timeline` backward with
`types: ["run.status", "coord.message", "coord.message.acked"]` and
`no_rereads: true`, 1000 a page,
until it passes the window's start, the log's start or the budget per
workspace: 5000 events for a window up to 6h, 10,000 up to 24h, 25,000
beyond (`historyBudgetFor`; an event held costs the browser about 0.3 KB).
"Older history not loaded" marks the last case, with **Load more** beside
it, which adds 10,000 to the budget and reads on. Both show only while the
window reaches back past what is held and no read has failed (a failed read
shows **Retry**). The budget only rises while a view holds history; a server
switch or a new signed-in member puts it back to the window's own. History counts as read back to the page's `older_time` (how far the server
read, rereads included), or to its first event when a server does not send
one. Of a page that would pass the budget only the newest events that fit
are kept, and history then counts as read back to the oldest of those. `sync.ts` appends
live events of those types, rereads left out, to held history, which keeps a workspace's newest
events up to the budget and moves its loaded boundary past what it drops; the last view to leave
drops it, and a server switch or a new signed-in member clears it for a fresh
read. Lane geometry comes from the model
(`model.ts`, `segments.ts`, `edges.ts`, `axis.ts`), never from DOM
measurement; above 60 lanes only those near the viewport render. Live bars
move on a timer of window width per pixel, between 1s and 30s. Lanes move with
a glide only when they change section, and lanes added after the first render
fade in; reduced motion turns both off. A live update that moves lanes keeps
the view steady: the lane at the top of the scrolled view stays where it was,
an open popover follows its lane, a resting pointer hovers the lane now under
it, and keyboard focus on a lane that leaves moves to the lane that now draws
its session, else to its neighbour.

`aether.ui` stores the window choice, the grouping and hidden link kinds.
Below 768px the label column shrinks to the status mark and agent glyph, and
each lane's title moves into its bar; family members keep their tree elbow and
section headers keep the ended-before count.

### Session state

A session shows one state and one plain-words reason line, derived in
`src/lib/status.ts` (`presentRun`). A live session's state is the server's
`state` field: the scheduler derives it, so the dashboard never infers a wait
from a reason string. A live session or stored `run.status` event from before the
server derived one has no `state`, and a newer server may send a `state`
this dashboard does not know: a `running` one reads **Running** with the
Sliding tiles still in `icon-faint`, never Working, and a `needs-attention` one reads **Turn
ended**. The `idle` older servers wrote reads exactly as `waiting`; no
surface says Idle. The reason line is the server's `status_reason` (`reason` on the
wire) in plain words, such as an agent's waiting summary, "Turn ended
without a report" or "No update for 12m"; the dashboard never invents one.
Details lists the raw `reason` as **Last reason**. An Enhanced session's
`warning` ([Enhanced sessions](../docs/enhanced-sessions.md)) is a field of its own,
set from the run snapshot and every `run.status` event like `reason`, and
never part of the reason line: `ReasonWarning` shows it, with `TriangleAlert`, in
`text-state-needs-you`, on a line under the session header, under the state
in the sidebar row's hover box (clamped with it) and under **Last reason**.

`stateLabel`, `stateTone` and `stateMark` in `src/lib/status.ts` are the one
mapping from state to label, colour and status mark (`markOf` adds Starting's
and Stale wait's own marks); the sidebar, board, session header,
session lists, activity feed and palette all use it. The session header
alone reads Conversation not restored in place of Disconnected while an
Enhanced run has a `conversation_error` (`headerStateName`). Each state has
a status mark, a few short strokes that states sharing a meaning share, and a
text or `aria-label` label, so no state is told by colour alone. Nothing
glows or pulses: Working's tiles slide, Starting's arrow nudges and Needs
you's question mark nods, by transform and opacity only, and every mark rests under
`prefers-reduced-motion`. Waiting states are a muted, still Hourglass; no
other state takes the needs-you colour.

`stateWords` gives a state's words: the reason in place of the label when
the reason names what the session waits on ("Waiting for 2 subsessions", "Waiting
for Ada"), else the label and the reason after
it. `stateDetail` drops a reason that only restates the label or is the
state's default, so an unreported turn end reads a quiet "Turn ended" and an
answer "Answered" or "Answered · *summary*". Outside Needs you, where the
label and the reason alone lead, a board card puts the words' label in its
footer and their detail in its description ("Waiting for CI", "PR 12
checks"); the sidebar's accessible row name reads them joined. A session list
row puts the label in its status chip and the detail in its meta line.

`stateTitle` builds the tooltip each surface puts on a state, and the
sidebar's session details box shows it: "*Words* since *relative* — *reason*.
*What happens next*. Why: *cause*.", for example "Waiting for 2 subsessions
since 3 minutes ago. Mail from its agents can wake it. Why: its subsessions
are live." *What happens next* is said only where it is a fact or a request
of the viewer; no state that asks nothing tells the viewer to send a
message. *Cause* is the session's `cause` in words; it is shown only while the
session is live and shows the state the server chose, so not for a paused session
or a request shown as "Waiting for *name*".

A session that shows a reported wait carries `wait`, what Cloudfield verified
about the conditions the agent named ([Waits Cloudfield can
check](../docs/failure-handling.md#waits-cloudfield-can-check)). `waitLine` words it,
and `stateWords` puts that in place of the agent's summary, even one that
reads "Waiting for ...", which moves to the tooltip as "The agent reported:
*summary*":

| `wait.kind` | Detail | Mark |
| --- | --- | --- |
| `condition` | "Waiting on *detail* · checked 2m ago", aging with the half-minute clock | the state's |
| `source_unknown` | "Waiting on *detail* since 01:10 — *error*": the local time of the last successful read and the source's error verbatim, never the last status as current | Hourglass, muted |
| `system_fault`, still waiting | "Wait fault: *detail* — *error*" | Hourglass, failed colour |
| `system_fault`, Needs you | the Needs you reason, then " — *error*" | Question mark |
| `unverified` | the agent's summary; the tooltip adds "Not verified: the wait names no condition Cloudfield can check." | the state's |

`toneOf` picks the mark's colour, and the tooltip gives the exact time of the last
read. Only the server's `needs-you` state lists a broken wait in Needs you;
a wait's kind never does. A phone's session header adds the wait's line, wrapped,
under the header, since its state line truncates; for a broken wait that
line is the Needs you reason with the error.
Rereads (`reread: true` events) update `wait` in the session store but never
count as a state change in the lanes or trace bars. A reported wait that went
stale (`cause` `wait-expired`) reads "Reported waiting on *summary*, no
update for 30m", and `stateName` labels it **Stale wait** rather than Turn
ended.

The session header's state line shows the words beyond the label the Session tree
chip before it already shows, a CI wait's age first ("42m · PR 12 checks";
a stale one's reason already says "No update for 30m"), since the header
prints no age of its own; `stateTitle` is the tooltip of
the space it fills, there even when the line is empty. Beside the chip the label stays in a
visually hidden `role=status` element, so a screen reader hears only a
change of state; a tile without the session's controls shows the state badge itself. While a session waits for agents,
that tile's state line counts the Enhanced session's running subagents, "2 subagents
running"; beside the chip, the chip's own count stands.

| State | Mark | Comes from | Group |
| --- | --- | --- | --- |
| Working | Sliding tiles, sliding | `state` `working` (a turn is in progress), or `queued` / `provisioning` ("Queued", "Starting") | Working |
| Starting | Start line, nudging | A `running` session whose `aether-acp` stream is live in this tab and last acked `starting`: the launch returned before the agent started | Working |
| Waiting for agents | Hourglass | `waiting-agents`: held background subagents or workflows, ACP Task agents, a session with live subsessions, or a `waiting --for agents` report | Working |
| Waiting for CI | Hourglass | `waiting-ci`: a `waiting --for ci` report | Working |
| Waiting for process | Hourglass | `waiting-tools`: a background task the agent holds, such as Claude's Monitor, or a `waiting --for process` report | Working |
| Turn ended | Reply arrow | `waiting`, legacy `idle`, or a parked session with no `state`: the turn ended without a verified reason. Asks nothing | Working |
| Stale wait | Fading pulse | `waiting` with `cause` `wait-expired`: a waiting report went stale. Asks nothing | Working |
| Waiting | Hourglass | a session whose request waits on another member, read "Waiting for *name*" | Working |
| Answered | Reply arrow | `answered`: an `answered` report, the agent replied with nothing pending. Its reason is the summary, with no call to action. Also a live `finished` session a member answered **Not yet** (no `review`, with a `review_changed_at`), read "Not finished yet" | Working |
| Needs you | Question mark, nodding | `needs-you`: a reported question or blocker, a pending permission, an unanswered question | Needs you, for the member a condition below names |
| Finished: review | Finish line | `finished` (a reported success on a live session) unless answered **Not yet**, or a `completed` run whose `review` is `ready` or `later` | Finished: review, never Needs you |
| Completed / Merged | Check in a ring / Joining streams | `completed`, `merged` | Finished |
| Finished: reported to its parent | Check in a ring in `icon-faint` | an attached subsession's reported success, which is for its parent agent only ([failure-handling.md](../docs/failure-handling.md#needs-you)) | Finished, beneath its parent |
| Closed | Finish line | `abandoned` ("Closed without merging") | Finished |
| Failed | Cross | `failed` (an interactive failure parked for review, or a turn that failed), or `failed` | Needs you for its owner while live and `outcome_unseen`, else Finished, sorted first |
| Interrupted | Cross | `interrupted` | Finished |
| Disconnected | Zz, muted | `disconnected`: the agent session or process ended while the session is open | Needs you for its owner |
| Paused | Pause bars | a live session paused by a member | Working |

The sidebar and session list show Finished: review as its own
quiet group, with its own count, directly below Needs you; the sidebar shows
three of its rows and a **N more** button for the rest. The board lists it at
the head of Finished; the list layout, which folds Finished, shows it as a
group of its own above Working. Lanes sections count a session and its
subsessions as one, as the sidebar does. A finished session asks nothing of anyone, so it
never adds to the Needs you count, a workspace badge or the desktop badge. In
the session view its primary action is **Review**, which opens Changes.

Live actions (stop, pause, message, Stop waiting) still gate on the wire
`status` (`running`, `needs-attention`), not on the state.

**`status_seq`** increments on every change of a session's status, state,
reason, outcome flags or `review`. `applyRunStatus` in `src/store/runs.ts` drops a
`run.status` event whose `status_seq` is not greater than the one it holds,
and `toRecord` keeps every field such an event set (status, reason, state,
`cause`, `status_seq`, `outcome_unseen`, `finish_unopened`, `review`,
`review_changed_at`, `finished_at`) when a
snapshot is older, so an out-of-order event or a late `run.get` never moves a
session back. A snapshot at the same `status_seq` never sets `outcome_unseen` or
`finish_unopened` again once `run.outcome_seen` or opening the session cleared it.
A kill's or close's prediction clears `state` with the status. `applyRunReview` applies
a `run.review` event under the same `status_seq` rule.

**Review** is the owner's answer to a reported success
([failure-handling.md](../docs/failure-handling.md#review)). `run.review` with
`action` `complete` closes a live session as `completed` (or records it on a
`completed` session) and sets `review` to `accepted`; `later` sets it to `later`
and leaves the session where it is; `not-yet` clears it on a live session. All
return `{"run": Run}` and need the same
permission as `run.close`.

The Needs you group, its counts and badges follow the session-state attention
rule push notifications, watches and `cfd sessions --needs-you`
share ([failure-handling.md](../docs/failure-handling.md)): a live session (`running` or
`needs-attention`) that is not paused, with `state` `needs-you`,
`disconnected`, or `failed` while `outcome_unseen`. Waiting, every Waiting
for state, Working, a reported success awaiting review (`review` `ready` or
`later`) and a finished session never count, but for one the server ended:
the `ended` condition holds for an `interrupted` or `failed` session that
is `finish_unopened` and not archived, and that the last `attention.list`
read names as `ended` (the store's `endedItems`), in the item's words.
Without an item the rule stands in for `endedItem` in
`internal/sshd/attention.go`: the owner's session, not `failed` with
`outcome_unseen`, ended within 7 days of `status_changed_at` on the
server's clock, and an attached subsession only once the store holds its
parent as ended and until the list is read. Only the item can say the branch holds unmerged work. An attached subsession's
success or failure is for its parent agent only (`outcomeHeld` in
`src/lib/needs-you.ts`, [failure-handling.md](../docs/failure-handling.md#needs-you)),
so it never counts either: the family stays in its parent's group and counts
the subsession as done or failed. Its run commands offer no **Mark
complete**, **Not yet** or **Review later**, and its finish box is one line
that says it closes with its parent. The sidebar's Needs you count, the workspace badges and the
list's Needs you rows come from the same `runRows`, so they always agree. The request rows below need a live, unpaused session
too.
Needs you means the viewer can resolve it.

The queued message and teammate question rows are the dashboard's own:
they come from the room, which the session's `state` does not cover, so push and
`cfd sessions --needs-you` do not announce them.
`src/lib/needs-you.ts` holds the conditions as one table, checked in order;
`needsYou(run, ctx)` returns the first that applies:

| Condition | Who it needs | Reason line |
| --- | --- | --- |
| Pending sudo command of a Default session | owner or an admin | Permission requested |
| Pending native permission | owner or terminal controller | Permission: … (enhanced: Permission requested) |
| Pending native question | owner or terminal controller | Question: answer in the terminal (enhanced: Question from the agent) |
| Question the session asked its owner (`attention.list` item with a `question`; in a workspace with questions on, the default, a needs-input report files one and this row replaces that report's) | owner or terminal controller | the item's reason: Waits on your answer (a needs-input report) / Asks you / Asks you, and works on with its default meanwhile / Went ahead on its default: … / Asked you before it ended, with **Answer** |
| Queued message from another member | terminal controller | Bob sent a message, approve to deliver; the sender reads Bob's Assistant or Bob (ChatGPT connector) when Bob's Assistant or a connector sent it |
| Held [typed wake](../docs/harnesses.md#typed-wake): a queued message whose `via` is `agent mail`, written as the owner | terminal controller, the owner included | The agent has unread mail. Cloudfield will type a line telling it to read its inbox. |
| Teammate question to the owner | owner | Bob asked you: …, with the same sender words |
| An Enhanced session whose agent did not restore its conversation (`conversation_error`; the `conversation` kind) | owner | Conversation not restored: the agent's error, with **Open chat**, which opens Chat (labelled Disconnected; the session header reads Conversation not restored) |
| A Standard session whose agent is not running (`conversation_error`; the `conversation` kind) | owner | Agent not running: the reason, with **Resume** where the session header offers it, which opens the session's Terminal and starts the agent there, or only un-pauses a paused session whose conversation Cloudfield cannot bring back; otherwise **Open**, which opens the session, where its header offers **New conversation** to a member who may steer |
| `state` `disconnected` (labelled Disconnected) | owner | the reason: Agent disconnected: … / Enhanced could not start: … |
| `state` `needs-you` with a `blocked: <summary>` reason | owner | Blocked: … |
| `state` `needs-you` with a `needs input: <question>` reason, in a workspace with questions off or with no open needs-input question | owner | Agent asks: …, with **Reply** |
| `state` `needs-you` with a usage limit Cloudfield will not resume | owner | Usage limit reached on …, with **Open** |
| `state` `needs-you` after an `account share revoked: ` or `login share revoked: ` stop | owner | the server's reason, with **Open** |
| `state` `needs-you` with an Enhanced `turn interrupted` or `turn ended: <stop reason>` reason | owner | Turn interrupted · reply to continue / Stopped: the reply reached its token limit · reply to continue, with **Reply** |
| `state` `needs-you` with `stalled` set ([stalled](../docs/failure-handling.md#stalled)) | owner | Stalled: <the reason without `wait broken: ` or `Stalled: `>. `owed-wake` adds " · reply to continue" and gets **Reply**; `ready-not-queued` ends with what to do and gets **Reply**, a message that can ask the agent to queue the pull request; `message-behind-turn` gets **Open**, because a message would wait behind the same turn (on the session's own page, whose header and Details card have no button for a session-wide **Open**, Chat's composer has **Interrupt** while the turn runs); a rule the dashboard does not know, and any stalled Background session, get **Open** and no instruction of their own. A `wait broken: ` or `Stalled: ` reason that ends with one of those rules' instructions reads as that rule while `stalled` is missing. On the Needs you page a stalled row's action follows the `attention.list` item's `stalled`, or the rule its reason names, as its words do; it is **Open** too when the loaded session is held on a rule a message does not answer, and for a `ready-not-queued` item whose session is not loaded yet (the item does not say whether the session is Background). A row that offers **Open** drops " · reply to continue" from the server's reason, and a reply typed before the row turned so stays in sight with "A message no longer answers what this session needs. Open it instead." and is not sent. A needs-input item that names no stall keeps the action it had before stalls |
| `state` `needs-you` with a `disk limit: ` reason, which only an older server wrote when it removed a sandbox at its disk limit | owner | the reason as written, with **Open**, which **Resume** replaces where the session can resume |
| `state` `needs-you`, any other reason: a permission or question not loaded yet | owner | Open the session to see its request, with **Open** |
| `state` `failed` with `outcome_unseen` (labelled Failed) | owner | Agent reported failure; review the result / the reason: Turn failed: … |
| An ended, unarchived session the server's `checkout-kept` item names (the store's `keptItems`), or a top-level or detached one with a kept checkout; an attached subsession without an item only until the list is read, once the store holds its parent as ended | owner | the item's reason: Checkout kept for branch …: … / Checkouts kept for 3 subsessions, with **Open** |
| `interrupted`, or `failed` without `outcome_unseen`, unopened (labelled Interrupted or Failed) | owner | Ended by a server restart before it finished · open it to see where it stopped / Ended: … before it finished · …, `Ended: failed` for no reason, with **Open** |

Failed and Disconnected rows show their reason in full-contrast text, as a
Needs you row does.

Merge proposal cards ([Members, devices and
Profile](#members-devices-and-profile)) list before sessions in the board's
Needs you and above the Map, and the sidebar's Needs you counts them.

A condition that applies to someone else leaves the session in Working with
"Waiting for Alice", labelled Waiting when the session needs its owner. A
Background (`headless`) run follows its `state` like any session; the server
does not count its native questions, and neither does the dashboard. It takes
no input, so its row offers **Open**, not **Reply**. A Working session's reason is what its agent is
doing ("Reading src/auth.ts", from `run.agent`), else "Agent working". A
reported success, unreviewed or not, is Finished and never lists in Needs
you.

Needs you sorts oldest wait first (`waitingSince`: the request's or
message's time, else the state change); Working and Finished sort by latest
change. Reason lines that name a wait re-read the shared clock, so "(12
min)" keeps moving.

**The change time** is `stateChangedAt` on the session record. A snapshot's
`status_changed_at` sets it: when the session entered its status, or its reason
while it needs attention. A snapshot can be older than the events already
applied, so for a session still in that status it never moves the time
backwards. A `run.status` event moves it to the event's time
on those same changes and leaves it alone on a same-status rewrite, as the
server does, so a cleanup note added to a session that finished last week
does not make it the newest Finished row. An older gateway, and a session whose status
last changed before the server recorded it, send no `status_changed_at`; the
record then takes the session's finish, start or creation time and is marked
`stateChangedAtEstimated`, and it sorts and shows its change time by that
estimate.

**Terminal controller** comes from `controller_member_id`, which the
gateway decorates from the control lease on `run.get` and `run.list` (empty
when nobody holds it). A `run.controller` event, published whenever a lease
is taken, taken over, released, fenced or runs out its reconnect window,
keeps it current, so a teammate holding control of someone else's session sees
its requests without opening the session. Only a gateway too old to send
the field falls back to the session's cached presence status.

`last_controller_member_id` beside it names the latest member to hold that
lease, the current holder included, and the `run.controller` event carries
the same member as `last_member_id`. The server keeps it in memory with the
leases (`LastHolder` in `internal/control`), so the field is absent until
someone takes control after a server restart, and on a gateway too old to
send it. The explorer then has no last controller to put first or to name.

**Paused** comes from the `paused` field the gateway decorates from the
scheduler on `run.get` and `run.list`; a paused session still reads `running`.
The hydration snapshot seeds `pausedRuns` (`seedPaused`, skipping runs
without the field - a legacy gateway), and live `pause`/`resume` entries on
the `workspace.timeline` stream keep it current (`pausedFromTimeline` in
`src/store/board.ts`).

**Unreviewed outcome** marks a success or failure reported with
`cloudfield-internal report` that the owner has not opened. Interactive Standard
and Enhanced sessions stay live at `needs-attention`, with the reason
`agent reported success` or `agent reported failure`; Background sessions finish.
The server owns `outcome_unseen`, so it survives reloads and needs only the
owner. `watchOutcomeSeen` (`src/store/outcome-seen.ts`) calls `run.seen` when
the owner reveals the session through `navigate()`, or is already on it in a
visible tab when the flag arrives. It makes one call per reveal: a refusal
shows the server's error and is not retried until the owner opens it again.
An answer is not ordered against the event stream, so one that a newer
`run.status` event for the session overtook is dropped and the session is asked about
again.

A reported success presents **Finished: review** whether or not the flag is
set; a reported failure stays a **Failed** row in Needs you until its owner
opens the session, the next turn or Close. A session that has ended is never in
Needs you; it keeps its unopened marker in Finished: review or
Finished.

**Completion review** is the answer to a reported success, held by
the server as the session's `review` (`""`, `ready`, `later`, `accepted`) and
`review_changed_at`. A success report sets `ready`; opening the session does not
change it, so the session stays in Finished: review.

**The finish box** (`FinishBox`, `src/routes/run/finish-box.tsx`) is where a
finished session is ended from its own page. It sits directly above the Chat
composer, under the Asleep and files-changed rows, and at the foot of every
other session view. A live session shows it only once its agent has reported
success; an ended session shows its strip to a member who may resume or
archive it.
While a session is ending it steps aside, and the header and the sandbox
line show the end; an ended session whose end waits (`endWaits`) keeps its
strip, since Resume takes over that end. It has three forms.

*Awaiting review* (a live session in `state` `finished`, whatever its `review`,
or a `completed` one whose `review` is `ready` or `later`). The box reads
`run.close_check` when it shows, again whenever the session's `status_seq`
changes, when a `run.pr` event arrives for it, when one of its direct
subsessions ends, and when the tab returns to the foreground.
It is one row: "Finished · *fact*" behind an up arrow whose details open
above the row, then its
buttons, which wrap to a second line on a narrow screen, lined up with
"Finished". The fact is what
the check says of the session's own work: "merged into *branch*" (in
the done colour) when it reports `merged_pull_request` and no pull request
of the session is still open, naming the base branch of the session's pull
request when the header found it merged and the session's base branch
otherwise, then one short phrase per warning, most
pressing first, joined with " · "; unmerged commits use muted text:

| Warning | Phrase |
| --- | --- |
| one open pull request | PR #412 open, with the checks summary the header already holds |
| several | 3 PRs open |
| `unmerged_work` | commits not merged into main, or "merge not confirmed" when the check ran out of time (`unconfirmed`) |
| `messages` | 3 unread or recent messages from other sessions |
| `awaited` | other sessions wait on it, uncounted: the check leaves out sessions the viewer cannot reach |
| `subsessions` | 2 open subsessions, or "ended subsessions with open work" when none is open |
| `protected` | protected |

With none of these it reads "ready for review"; without a base branch,
"work merged" and "commits not merged". Before the check answers it reads
"checking what closing affects…" and the lead button **Checking…**,
disabled. A failed check reads "could not check what closing affects", with
the server's error and **Check again** on a red line under the row.

The arrow opens a panel, at most 40% of the viewport or 20rem tall: every
warning of the check as `CloseWarningLines` writes it, with the open
subsessions and the ended ones the warning names in `ended_run_ids` under
headings of their own ("2 subsessions are still open. Closing stops them."
and "Ended subsessions with open work:"), the line that
describes the lead button ("Mark complete commits any uncommitted files to
*branch*, closes the session and removes its sandbox with the files git
ignores. The branch stays; Resume starts a new sandbox on it.", or "The
branch stays." for a viewer who cannot resume it), for a session saved to
disk "Asleep: closing starts its sandbox again, without the agent, to commit
its files." on its own line, and the summary of the session's latest success report. The
two lines about the close are the lead button's `aria-describedby` and its
tooltip. The panel starts closed and is not remembered.

The lead button is **Mark complete**, or **Close as merged** when the work
is merged; with a non-Git warning or a failed check it is **Close anyway**, the
same close. The close is a merged one (`run.close` with outcome `merged`)
when the check reports `merged_pull_request` and no pull request of the
session is still open; the session's own `unmerged_work` is then no
warning, a subsession's still is. Otherwise it is the `complete` command
(`run.review {action: "complete"}`). The row states the git facts, an open pull request and
unmerged commits, so a click over those alone closes at once. Over any
other warning of the session's own the button reads **Close anyway…** and
the click opens `CloseConfirmation`, which describes the close with the
panel's line and lists them. Cancel or Escape returns focus to the lead button. A
lead button with nothing to warn of carries a 1px accent border at 60%
over `bg-accent-soft`, in accent text. On a `completed` session the button is always **Mark complete**, never opens
the dialog, and the line reads "The session has already ended; Mark
complete records that its result is accepted."
**Resume** follows the lead button where the session can resume, as on a
completed session or an open one with no sandbox; a refusal toasts the
server's words, since the box also sits under views with no message box.
Every button is `secondary`: the header's **Review** stays the one filled
action. No button takes focus on its own.

A click first reads the check again. If the signed-in identity changed
meanwhile nothing happens; if the session changed (`closeState`) or another
verb on it is pending, nothing is sent and a toast says so; if the check now says
something else the box shows the new facts and opens its panel with "This
changed since it was shown. Read it again, then close." first, and waits for
another click. A refusal puts
the box back and toasts the server's error.

**Not yet** (`not-yet`, a live session only) sends `action: "not-yet"` and
predicts `""`; once the server accepts it, the command opens the Chat view
with the composer focused, from the box, the actions menu or the palette
alike, and the composer's placeholder reads "Say what is left to do". After
Not yet the session reads Answered, "Not finished yet" (`notFinishedYet` in
`src/lib/status.ts`), its Chat view records "*name* said the task is not
finished yet" from the `run.review` event, and the box stays hidden until a
new success report sets `ready` again. **Review later** (`review-later`)
sends `action: "later"` and predicts `later`; the box then keeps one row,
"Kept for later · Finished · merged into main" with **Review now**, which
opens it again. A session with no recorded `review` has no **Review later**.

The box shows to whoever may close the session: the `complete` command of
`runCommands` exists, which needs the gateway's `run.review` method and the
kill permission (an admin, the owner, or a collaborator on an unprotected
session where `steer_others` allows it). When the viewer is not the owner the
row names the owner in place of "Finished" ("Bob's session · merged into
main") and the line ends "The close is recorded in your name." A viewer who
may not close it sees one line and no button: "Finished · Bob owns this
session and is asked to mark it complete." An
attached subsession, which closes with its parent, shows "This subsession
reported to its parent and closes with it:" and a link to the parent.

*Ended* (any ended session that is not awaiting review, for a member who may
resume or archive it). One strip: what it ended as and when ("Marked complete 2 minutes
ago", "Failed 14 minutes ago · agent exited with status 1"), once the sandbox
is gone and nothing is kept where its work is ("· Work is on *branch* at
*sha8*.", the branch and commit in the code face, `closedWork` in
`src/lib/status.ts`), then **Resume** first where the session can resume
(except after a merge or when the server kept a checkout),
and **Archive**
(the `archive` command). For a `completed` session a member who may archive
it gets a strip that reads
`run.close_check` with outcome `completed` first and keeps **Archive** disabled
until it answers; when the server would refuse the archive (`archiveHolds` in
`internal/sshd/close_check.go`: live subsessions or sessions waiting on it)
the strip adds " · archive blocked:" and the phrases above, with **Check again**
in place of the button. Its arrow opens the list. A check that failed shows its error
with **Check again** and leaves **Archive** for the server to answer. For an
`interrupted` or `failed` session the strip reads `run.close_check` with no
outcome and names the session's open pull requests and unmerged commits on
the strip ("Interrupted 5 minutes ago · … · PR #412 open · commits not
merged into main"), its arrow opening their lines, as information, to any viewer, one
who may not archive it included: the server refuses only a completed
session's archive, so **Archive** stays. With nothing to name the strip has
no arrow. A check that failed shows its error with **Check
again**. While they include an unmerged-commits warning, or an open pull
request on a branch whose last commit is not its base (a pull request
warning names no repository), a local gateway with the `pull` verb puts
**Pull branch** beside it, to continue from the branch. After **Archive** succeeds the view
opens the viewer's oldest session awaiting review at that moment, or the
board when there is none; a refusal toasts the server's error and stays. While another of the
viewer's sessions awaits review the strip also offers **Next to review:
*title***.

*Archived*. The same strip reads "Archived *when* · hidden from the sidebar
and lists" with **Restore** (the `restore` command).

The session's actions menu and the palette offer the same commands, except
that until someone opens the result (`finish_unopened`, which any member
opening the session clears) they offer **Review the result**, which opens its
Chat view, in place of **Mark complete**.
An interactive session still accepts messages and terminal input; the reason
line says it remains open for follow-up. Its next working turn returns it
to Working. Archive eligibility and input gates use the wire status, not
the presentation state: a reported interactive outcome is not a closed session.
Use **Close** to end that session; its end removes the sandbox once its work
is committed.

**Unopened finish** marks a Finished or Failed session that no member has opened
since it finished, with or without a report: an exit, a failure, an
interruption and a parent closing its subsessions count as much as a reported
outcome. A session a member closed or stopped is not one: ending it is dealing
with it. The server owns `finish_unopened`, so one member opening the session
settles it for every member and device. `watchOutcomeSeen` makes the same `run.seen` call for any member
who reveals such a session, or is already on it in a visible tab when it
finishes, under the same one-call-per-reveal rule; the owner's call clears
both flags. The flag only keeps the session's sidebar row from receding (see
[Sidebar](#sidebar)); it moves no session between groups and changes no order.

### Execution, input and paused on the wire

**The parked reason survives a fetch.** `protocol.Run` carries `reason` -
the last `run.status` reason, persisted with the session and sanitized
server-side - so a session that was already in needs-attention when the tab
loaded still says why: `waiting for your input` and its siblings when the
agent reported it, `stalled: ...` when the silence heuristic parked it.
`toRecord` in `src/store/runs.ts` prefers the wire reason and falls back to
the previously stored one only when the fetch omits it and the status has
not changed (a legacy gateway); a live `run.status` event still overwrites
it with the event payload's reason. An unanswered
room question remains the card's actionable summary.

**Needs you is an activity, not a new lifecycle.** The persisted/wire
status remains `needs-attention`. Turn completion, silence and prose such as
the legacy `waiting for your input` reason are not evidence of a request;
only the server's `needs-you` state and the request rows above are.

**Requests are independent of execution.** A session snapshot's `pending_inputs`
contains native request identities (`id`, `session_id`, and `kind`: `question`,
`permission`, `form`, or `extension_ui`), never prompt bodies or answers.
The durable `run.input` event replaces that set via `{pending_inputs: [...]}`;
an empty list clears it immediately. Closing one request leaves the others
visible. Session headers, cards, lists and sidebar rows combine this set with
unanswered teammate questions, including room
questions after execution finishes. Counts and tooltips name the source.
Native prompts are answered in the Terminal on a Standard session and in the
Chat view on an Enhanced one, and teammate questions in Details.
Unsupported native integrations show no inferred request.

A terminal lifecycle transition also clears native requests if its empty
`run.input` event is lost. Later native input events cannot revive a request
on a finished session. This does not clear teammate questions.

Hydration is authoritative and queues live events until its snapshot lands.
Ordinary session upserts preserve a known input set, including an empty one, so
an older route, room or launch response cannot resurrect a closed request.
A terminal upsert clears native requests instead.
Input events
for unknown sessions follow the existing fetch-first and ordered-cursor rules.

**An unreviewed finish is server state.** `Run.outcome_unseen` on `run.get`
and `run.list` is true while an agent-reported outcome is unopened by the
owner; absent (an older gateway) means false. Every `run.status` event sets
the flag to its payload's `outcome_unseen`, the row's flag after that event -
a same-status re-label such as a cleanup note included - so a later close or
reopen clears it. A `run.outcome_seen` event, or the Session `run.seen` returns,
clears it. `run.seen` is gated on `cap.hasMethod('run.seen')` and idempotent;
only the owner's call clears this flag.

**So is an unopened finish.** `Run.finish_unopened` on `run.get` and
`run.list` is true while no member has opened a finished session; absent (an
older gateway) means false, so every finished row recedes. Every `run.status`
event sets the flag to its payload's `finish_unopened` the same way. A
`run.finish_opened` event, a `run.outcome_seen` event (the owner's open
clears both flags), or the Session `run.seen` returns, clears it.

**Paused hydrates from the same snapshot.** With `paused` on the wire
(above), a reload shows Paused for a session paused earlier, and the
palette offers the right one of pause/resume. Against a legacy gateway
whose sessions carry no `paused` field the state stays unknown until a live
`workspace.timeline` pause or resume arrives, and neither surface offers a
verb rather than offering the one the server would refuse.

### All workspaces

The global `overview` route (`src/routes/overview.tsx`) is **All workspaces**:
every session in every workspace in one `RunList`, in the board's group order
(Needs you, Working, Finished) with a `StatusMark` and the state word per row.
A subsession whose parent is also listed is indented under it, by the board
map's rule (`runParents` in `src/routes/board/map-layout.ts`); a detached
subsession stays in place. The tree sits where its earliest member falls, so a
subsession that needs you lifts its parent into Needs you. The parent's chevron,
**Hide <n> subsessions**, folds the subsessions that do not need you and is
absent when all of them do. A row whose session can resume ends its title's
line with **Resume** (`ResumeIfAllowed` in `routes/board/card-action.tsx`).
It is reached from the workspace switcher, `g` then `l` and the palette's
**Open all workspaces**.

## Commands and the palette

`src/lib/commands.ts` holds the commands as data: an id, label, icon,
capability gate, optional confirmation and call. Session verbs (`runCommands`):
**Pause session** / **Resume session**, **Send a message to the agent…**, **Forward a
port…** (local gateway), **Close session…**, **Kill session**, **Delete session**, **Free
sandbox…**, **Archive session** / **Restore session**, **Protect session** /
**Unprotect session**, **Resume session** on an ended session (for a subsession
whose parent has ended, **Resume with its parent** and **Resume on its
own…**), **Pull branch** (local gateway), **Export
session** and **Hand off to <member>**. Export session
(`src/lib/session-export.ts`) is offered to anyone who can view the session,
in every status. It reads `run.get`, then every page of `run.acp.history`
(with `run.acp.item` for each cut item) for a session with `acp: true`, or of
`terminal.history` otherwise (an empty page with an unchanged cursor is read
again, five times at most, then the export fails), and saves
`<session-id>.md` through the browser's download. A toast says it is running
and the command is disabled until it ends. It is hidden in the Android app,
whose WebView has no download handler. Pull branch fetches the session branch into the linked
repository; unless you are already on that branch, its toast offers **Switch
to it** (`pull.switch`, which refuses a dirty checkout with git's own
reason) and **Copy command** (`git switch <branch>`, the branch shell-quoted
when it holds characters a shell treats specially). Board verbs (`boardCommands`): **Open Home**, **Open
all workspaces**, **Connect ChatGPT or Claude** (these three in the Navigate
group), **Ask Cloudfield** (opens the assistant; offered when the server
serves `assistant.status` and the member's **Use the Assistant** switch is on), **New session…**, **Launch from a template…**,
**Archive finished sessions…** and the three theme
commands. Each verb is offered only when the server would allow it: the gates
ask the same questions `internal/permissions` does. `useCommandRunner()`
reports gateway success or its real refusal in both the session's More menu and
the palette. Pause, resume, delete, archive, restore,
protect and unprotect follow [Actions](#actions): the command's `predict`
names what the server's success certainly sets (`pausedRuns`; the
session's removal for delete; `archived_at`; `protected`), the runner shows them at
once, and the success toast waits for the answer. A refusal puts back each
predicted field that still holds its predicted value; a field anything else
wrote meanwhile stays. With no answer by the deadline, or a failure that
carries none, the runner does not guess: it re-reads the session with `run.get`
(bounded by the same deadline) and applies the server's record. If the
session's record or pause state changed while the read was pending, that change
is newer than the read, so the read only replaces the predicted fields that
still hold their predicted value. If the read's record shows the predicted
state, the verb counts as confirmed (a field the
wire omits at its zero value, such as `protected`, reads as false) and toasts
its success; otherwise the toast reads "The server did not answer in 5
seconds." with **Retry**. If the re-read fails too, the predicted fields
still on screen are put back and the same toast shows. The toast keeps
**Retry** until it is pressed or the late answer arrives: a late success
dismisses it, a late refusal replaces it. While another predicted verb is
pending on the session, **Retry** sends nothing, stays, and a second toast says
why. Each **Retry** is a new attempt
with its own captured state. Once any attempt of the verb succeeds, no
other attempt puts it back, a re-read answered before the commit is
ignored, and an earlier attempt's late refusal is dropped. Once the
signed-in member changes, the toast is dismissed, its **Retry** sends
nothing, and the press's late answer, re-read or refusal changes and shows
nothing. Kill, close, delete and free
(`slow` on the command) skip the deadline, because the server answers only
after the container stops: `run.kill` waits out the runtime's stop grace,
10 seconds by default; `run.close` also commits and publishes a live session,
and `run.delete` purges its evidence. Past the deadline their prediction stays, More
shows a disabled "Still waiting for the server…" entry (`waiting` on the
session's `predicting` marker), and a late success clears it without a toast.
Their server can publish a new status, such as a killed session's `abandoned`,
before a later step fails, so a refusal re-reads the session with `run.get`,
bounded by the deadline: the session shows what the server holds, the server's
error is toasted, and only a failed re-read puts the prediction back. A failure
that carries no answer still re-reads the session, and if the re-read does not
show the result, toasts that failure's own error with **Retry**. Kill's predicted change time carries
`stateChangedAtPredicted`, so the server's `run.status` event replaces it
even when the status is unchanged; any other estimated time stays. While a
predicted verb is pending on a session (`predicting` in `store/runs.ts`, held
by that attempt's marker so a late answer clears only its own lock), More
and the palette offer no other predicted verb for that session, because one
offered from the predicted state, such as Archive after Kill, could re-read
the session and overwrite the prediction. Both subscribe to the lock, so an open
menu shows the verbs again once the answer lands. An invalid-state refusal
(`codeInvalidState`, such as "session is already paused" after a retry) re-reads
the session with `run.get` instead, bounded by the deadline and applied on the
same condition, and toasts only if the session does not show the
predicted state; a repeated `run.close` with the same outcome is answered
as a success. Delete takes the session off every list at once: `deletingRuns`
(`store/runs.ts`) holds its record, and neither a snapshot nor an event's
`run.get` puts it back before the answer. A re-read that finds the session puts
it back as read, and a refusal whose re-read fails puts back the held
record; `not found` from `run.delete` or from any
re-read counts as deleted, because a **Retry** can resend a delete that
landed and another client can delete the session before its `run.deleted`
event arrives. Over another verb's pending prediction, Delete and the Close
dialog's choice do not predict: they wait for the server, as an
unpredicted verb does. Archive, restore and protect do not overwrite
the server's events with an RPC response.

- **Forward a port…** opens `forward-dialog.tsx` over the local `forward.*`
  verbs. It forwards the port typed to the same port on this machine and
  lists the ports forwarded from that session, each with its local address
  beside **Stop**. A website can have another local port. The dialog opens
  a TCP forward even when the server isn't running yet; for sessions it
  reads `dev.port.list` to tell the person when that is so. Session servers
  can bind to loopback. The Environment page's **Forward port**
  opens the same dialog for the environment, whose ports no method lists.
- **Archive / Restore** are gated on `isTerminal(status)`
  (`src/store/runs.ts`; `completed`, `merged`, `abandoned`, `failed`,
  `interrupted`) plus the kill permission and the `run.archive` capability;
  neither confirms, since archiving is reversible. The palette resolves its
  focused session from the session map by `route.params.runId` rather than the session
  list, so an archived session's own page still offers Restore.
- **Discard kept checkout…** opens the Discard dialog
  (`src/components/palette/discard-dialog.tsx`), "Discard this session's kept
  checkout?". It says that Resume then starts a new sandbox on the branch,
  without the discarded work. It reads the session again and lists each kept
  branch, with why the server keeps its checkout and git's or the server's
  error (a kept checkout's reason without gitengine's opening clause), under
  "What discarding deletes"; **Discard** is live only once that list is there. It
  calls `run.discard`, and a refusal shows the server's error in the dialog
  ([A kept checkout](../docs/failure-handling.md#a-kept-checkout)). It needs
  `run.discard`, the `discard` feature in `server.info`, the kill permission
  and a `publish_refusals` entry with `kept`.
- **Resume session** on an ended session (`canResumeEnded` in
  `lib/commands.ts`) is offered to a viewer who may steer, for every ended
  Standard or Enhanced session, and for an ended Background session where
  `server.info` lists `resume-background`, which reopens it as a Standard
  session; it calls `run.resume`
  ([Resuming an ended session](../docs/failure-handling.md#resuming-an-ended-session)).
  A server without the `sandbox` feature in `server.info` reopens only a
  session whose sandbox it still keeps (`container_retained_until` set,
  `cleanup_pending` not), through `run.relaunch`.
  For a subsession whose
  parent has ended it is two commands: **Resume with its parent**, for a
  viewer who may steer the parent, resumes the parent and then the
  subsession, and **Resume on its own…** confirms first that the subsession
  then reports to no parent, and sends `detach: true`. A parent the store
  does not hold, deleted or out of the viewer's reach, counts as ended: only
  **Resume on its own…** is offered, and its confirm names the parent by ID.
  No resume is offered
  while another verb's prediction is pending, nor while the session's end
  runs (`sandbox.state` `ending`), except an end that waits to go on
  (`endWaits`: step `Waiting to save earlier work` or `Waiting for memory to
  save work`, or a `retry_at`), which Resume takes over. On an open
  session, **Resume session** shows while it is paused or `canResumeOpen`
  (`src/lib/resume.ts`) holds: it has no sandbox and is not `queued` for its
  first one, where it is the retry of a start that failed, or it is a
  Standard session whose agent is not running, whose `conversation_resumable`
  is true and whose sandbox is neither starting nor ending. The status event
  drops `finished_at` and `started_at` restarts.

  **The Resume rule.** `canResume` in `src/lib/resume.ts` decides where a
  Resume button shows, on every surface: the viewer may steer, and
  `canResumeEnded` holds for an ended session, or, on a server that lists
  the `sandbox` feature, `canResumeOpen` for an open one. A session that is only asleep
  or paused gets no Resume on its rows; an asleep one has it on its sandbox
  line. Rows draw `ResumeButton`
  (`routes/board/card-action.tsx`), whose tooltip on an open session with
  `released_at` reads `No sandbox since <time>`. Every button calls
  `useResumeRun`, which runs the command above with no confirm; for a subsession whose parent has
  ended it first opens **Resume this subsession?** (`ResumeChoice` in
  `routes/run/resume-action.tsx`, mounted once in
  `components/palette/dialogs.tsx` and opened through the store's
  `resumeChoice`), with **Resume with its parent** and **Resume on its
  own**: one line per choice, **Resume with its parent** first, and Cancel
  focused, since **Resume on its own** cannot be undone. A refusal is a
  toast, `Resume failed: <error>` (`Retry failed: ...` after a failed
  start), unless the surface keeps it on screen, as the message box does.
- **Hand off** and **Protect** need the session's owner or an admin. Before
  hydration the caller's own record has not arrived, and the mirror answers
  yes rather than making the shell's buttons appear a beat late. **Pull
  branch** is the desktop gateway fetching a published session branch into the
  repository on this machine, so it answers to `hasLocal('pull')` alone. It
  does not refresh a workspace base or authorize a mirror source.

A command with a `confirm` field - Kill and Delete - opens
the session-naming confirmation (`run-command-confirmation.tsx`) from More or the
palette, with Cancel initially focused. The Kill confirm says the agent
stops now and the session ends as Closed without merging, without the
outcome choice and the list of what closing affects that Close has; that
the work is committed to the session's branch, by name, then the sandbox is
removed with the files git ignores and the processes in it; and that Resume starts a new sandbox on
that branch, or, where `canResumeEnded` would not offer it, as on a server
without the `sandbox` feature, that the session cannot be resumed.
**Close session…** opens its own dialog,
which asks whether the work was merged or abandoned; a choice sends the
close and the dialog closes at once. No command predicts a close, a kill
or Mark complete: the session keeps its status until the server sends a new
one, and reads **Closing** while its end runs. The dialog reads `run.close_check` when it opens
and lists the warnings with `CloseWarnings` (`src/components/close-warnings.tsx`),
which orders them by risk (pull requests, read as one line of numbers when
there are several, and unmerged work, then mail, waiting sessions,
subsessions with their own warnings nested under each,
protection). Alongside **Close as abandoned** and **Close as merged**,
**Mark complete** accepts a live session without claiming a merge. It is
primary unless a merge is known or another warning needs attention.
On a phone they stack in reading order, Cancel first. Cancel holds the focus with the ring drawn (`focusRingShown`), and closing the dialog returns focus to what had it when the dialog opened (`useReturnFocus`); the finish box hands over its lead button (`handOverFocus`), which loses focus while it is disabled for the second read. Closing as merged ignores
`unmerged_work`. A command with `closes` (Mark complete from the
actions menu or the palette, outcome `completed`; the finish box names the
warnings on its row, runs the command without `closes`, and opens
`CloseConfirmation` itself only for a warning other than an open pull
request or unmerged commits, with outcome `merged` for a merged close)
is checked by the runner itself before it runs, once at a time per session
(`closeChecking`): with warnings, or a check that failed, the runner opens
`CloseConfirmation` instead, and **Close anyway** runs the command. More locks
while that check and the close run. A check that has not answered within 15
seconds counts as failed, so no close waits on it forever. **Open in Standard** lists the same warnings in its
confirmation. Palette confirmations
capture the authenticated identity with the session and command; an identity
change dismisses a pending or visible confirmation instead of applying it to
another account. More locks while an unpredicted verb is in flight and shows
a spinner in place of its icon, which also stops a second click racing a
branch pull over SSH.

**The command palette** (`src/components/palette/`) opens from **Search** in
the sidebar or the phone top bar, `⌘K` on macOS or `Ctrl+K` elsewhere;
`Cmd/Ctrl+Shift+P` remains an alias. Its groups are **Navigate** (the board
verbs' destinations and the gated `src/lib/surfaces.ts` list), **Sessions**,
**Workspaces**, **Focused session · <title>** on a session page, and **Board
actions**. Navigation comes first, so opening the palette initially selects
**Open Home**, not a mutation. With an empty query **Sessions** lists the
first 50 sessions in group order, Needs you first; a query searches every session:
the ones the store holds, and after 200 ms the active workspace's sessions the
server finds by the words typed (`run.list` with `query`), which stay rows of
the palette until one is opened. A
session matches on its label, branch, agent, workspace name and session ID, never the
full task text. Opening a workspace also makes it the active scope.
While a query is typed, an **Archived** group under **Sessions** lists the
active workspace's archived ended sessions: the
ones the store holds, and on a server that pages the ones a second read
finds (`run.list` with `query` and `archived: true`). Opening one opens its
page, where **Resume** reopens it and clears the archive mark.

A query of two characters or more that a member's display name contains,
in any case, adds a group per such member above **Sessions**: three at
most, you first, pending members left out. The group is headed by
the name ("<name> (you)" for you) and starts with **Show only <name>'s
sessions** (**Show only your sessions**), marked with their avatar, which sets the
[owner filter](#sidebar) and opens Home, followed by up to 8 of that
member's sessions from the rows **Sessions** lists.

Nothing important is reachable only by a shortcut: **New session** is in the
sidebar and on an empty board, destinations are sidebar rows, and every session
view has the header's primary action and **More**. Appearance has explicit
**Use system theme**, **Use light theme** and **Use dark theme** commands
that set the same persisted preference as Settings.

The palette ranks with cmdk's default scorer. A command matches on its label
followed by its aliases, `Command.value` in `src/lib/commands.ts` (a
destination's `keywords` in `src/lib/surfaces.ts`), so a label that starts
with the query outranks an alias match: "delete" ranks **Delete session**
above **Close session…**. cmdk matches subsequences, so check that a new
alias does not pull a destructive command into an unrelated query; typing
never runs a command, and Enter on a confirmed verb opens its confirmation.
The pinned local cmdk patch
in `patches/cmdk@1.1.1.patch` stays because stock cmdk 1.1.1 leaves the
input's `aria-activedescendant` unset for the initial selection and stale
after filtering, and spreads caller props before that attribute, so no
wrapper can correct it. The patch also adds the list's `browseOrder`, which
restores current browse order when a query is cleared, and avoids redundant
scrolling and DOM reordering. Filtering and live data updates keep the
input focused and its active descendant tied to a visible enabled result.

### The forms

Two verbs that need prose open a dialog rather than calling straight
through: send a message to the agent, and launch from a template. Launch has a
page of its own.
The message form is `inject-dialog.tsx` over `run.inject`; each submission
includes a caller-generated `idempotency_key`, which stays the same when the
request is retried and changes only after the message payload changes or the
submission succeeds. The server records the message as a room
`steer_request`, so it follows the controller lease, 45-second queue,
moderation and receipt rules. A message the server did not send keeps the
dialog open on its text, with "Not sent: <the server's reason>", such as
the session moving to another account or login. The message form is a store dialog
(`openPaletteDialog` on the `palette` slice) hosted by `AppShell`, so a
button on any surface opens one by asking the store, with no dependence on
the palette being on screen. New session is the `launch` route: `openLaunch`
and `openLaunchWithTask` (a shared prompt, a Linear issue, a Needs you
follow-up) go to it, and `CenterView` keeps its form mounted by `LaunchHost`
while a draft is kept, so a draft left on another page keeps its images and a
launch in flight. Under the form, `CenterView` keeps the page New session was
opened from mounted in a wrapper that is `inert` and `invisible` (not
`display: none`, so scroll positions and measured sizes hold), as a dialog's
page would stay; its effects and polls keep running. New session is drawn
over it as an opaque layer, since a terminal's recorded output and the desktop
preview set their own `visibility: visible`. `CoveredRoute`
(`store/hooks.ts`) carries that page's route to it: `useKeybindings` registers
no handler under it, Files drops its own Go to file and Search keys, the
Browser leaves Escape to New session, the page's `SidePanel` (docked outside
`main`) shuts, and readers of the address use `usePageRoute`, so an open
decision, a settings entry, a tab or a linked file does not close or move while
covered. Effects that would replace the address also wait for the page to show
again: the tiles following a session, an inspector the assistant squeezes out
and Review opening its newest. A launch or a link to another page replaces the
kept page. The template form's open state lives with
`CommandPalette` in `index.tsx` instead, because the store's dialog union
does not include it. Its body is the composer's template library (see
[Templates](#templates)) with **Launch** as the primary action: it starts the
session with `template.launch`, sending the name and the filled-in parameters,
then reveals it. A refusal shows the server's error and any setup output.

The launch form lives in `components/launch/` (`launch-page.tsx`, its box
`launch-box.tsx`). Top to bottom: the heading; offers and a refusal; the task
in the session chat's composer box; the agent, its model, effort and mode and
the workspace as pills; the form's notes and callouts; the login, where there
is a choice; then More options, whose groups seams separate: the starting
point and branch name; the account and fallback; the permission tier and
permission prompts; subsessions, extra repositories and session limits. The agent picker is a select over
`agent.list`. Each agent shows the vendor glyph in its colour and the display
name, with a status at the right of the closed field and of each entry in
the list: "Ready" or "Sign in after launch"
for a shipped agent (`login_found` checks the launch home for a login, not
for a working session; a server that does not report it shows nothing), or
"Signed out" in the needs-you colour, with `login_problem` as its tooltip,
for any agent whose login file cannot sign it in (`login_blocks_launch`), or
"Sign-in refused" when `login_problem` is only an agent's own refusal. Such
an agent stays selectable: the server refuses the launch itself when
`login_blocks_launch` is set, unless a workspace variable signs the agent in.
`login_found` and `login_problem` speak of the default login only, so while an
added login is picked in **Login** the status speaks of that login instead:
"Ready", or "Signed out" with its `problem` as the tooltip, and then a
needs-you callout "Your login <name> is signed out" with the problem verbatim
and **Sign in to <name> again** (where the gateway serves the terminal
socket; where `agent.login.list` returns `added_refused`, that reason
verbatim instead).
For the chosen agent a needs-you callout under the refusal notes says
"Claude Code is signed out" or "Claude Code's sign-in was refused" (on a
shared account "<owner>'s Claude Code login is signed out" or "<owner>'s
Claude Code sign-in was refused") with `login_problem` verbatim; on the member's own
account it has **Sign in again**, which opens the sign-in dialog over the
New session page on that agent's default login (where the gateway serves the
terminal socket), and on a shared one it says "<owner> signs in again on their Agents
page or with `cloudfield agent login <agent>`". When `login_blocks_launch`
is set it adds "Until you sign in again, a launch on your default login is
refused, unless a workspace variable signs the agent in." (on a shared
account, "Until then a launch here is refused, …"), left out while a healthy
added login is picked. While
the list is read again for another account the last one stays, dimmed and
disabled, and Launch stays off until it answers. An agent
that is not installed is not listed. **Install more agents…**, the list's last
entry after a separator, picks no agent: it closes the dialog and opens
Agents. The last agent is `custom`, the escape hatch that
`agent.list` never returns and that only launches where the deployment pinned
an agent definition with `--agent-definitions`. With nothing installed,
nothing is preselected, Launch stays disabled, and the form says "No agent is
installed in your environment." with a **Set up an agent** button in place of
**Install more agents…**. The list is read each time the dialog opens; a failed read
shows its error and no setup button, and Launch stays disabled.

The Task textarea grows as text is typed or pasted, up to 12rem; longer tasks
scroll inside the field. A shared prompt grows without that cap so the whole
prompt is visible.

The image button under the Task box (`launch-images.tsx`), left of the
dictation mic, attaches images; pasting or dropping images onto the box does
the same. It takes up to eight PNG, JPEG, GIF or WebP images of at most 8 MiB
each, shows them as thumbnails with a remove button in the button's row, and
says why when it refuses a file. The button shows only while images are
offered: in Enhanced mode only, where the gateway serves
`terminal.image` and `run.inject`. A Standard terminal gives the dashboard no
sign that the agent takes input yet, and a Background session takes none.
`run.launch` carries no images: the dashboard holds them in memory and the
session page (`routes/run/launch-images.ts`, in any view) uploads them and
sends them as a message without text once the task's turn (turn 1 or later)
is in the session log, steering that turn when it still runs. A message sent
while the agent starts would reach it ahead of the task. If the send fails, a
toast shows the error and the images wait in the composer as attachments.
Leaving the session page before the send holds the images until you return
to it; reloading the page drops them, since the draft does not keep images.
A launch left before it opened its session sends them at that same point from
wherever you are, also when it first had to wait for room.
Where the Task box takes no images, an image pasted into it shows an info
toast that says where images can go, naming Enhanced when the gateway
offers images; the Assistant composer and the Message
dialog do the same. All three call `noteTextOnlyPaste` (`lib/clipboard.ts`),
which stays quiet when the paste also carries text, since Office apps add a
picture of copied text.

Leaving the page by a link, a tab, the sidebar or Back with a blank or
whitespace-only **Task** saves the agent, mode and model from an edited or
recovered form as launch defaults and discards the draft. With task text,
attached images, active dictation or a launch in progress, the form stays the
draft: `LaunchHost` keeps it mounted, and **Resume new session draft** (a row
under **New session** in the sidebar, an icon beside it in the compact top
bar) and **New session** open it again. **Escape** keeps the draft too,
unless a picker handles Escape first, and goes back to the page New session
was opened from (Home when there is none).

**X** never deletes a draft: a form with task
text joins the closed drafts. **New session** then opens a fresh form with
the newest closed draft at its top: its task, "Closed <time ago>",
**Restore** and **Discard**. **N more closed drafts** lists the others and
**Show fewer** hides them.
**Restore** loads that draft into the form; a task typed in the fresh
form joins the closed drafts in its place. A closed draft stays until it is
restored or discarded, even after another launch; a form closed while its own
launch is in flight leaves the list when that launch succeeds. A closed draft
keeps no images, so X on a form with attached images keeps it as the draft,
as leaving does, and **Restore** drops the images of the form it replaces.
Beside X in the page's toolbar, a fresh form shows
**Cancel**, which deletes it (hidden on a phone). A reopened form (restored,
recovered after a reload, or kept with task text and resumed) shows
**Delete draft** there instead, in the failed colour, on a phone too. X's
tooltip says it keeps the task. All of these keep saved launch defaults and
go back as Escape does. **Enter** in the task launches when **Launch** is
enabled, a held Enter excepted, and **Shift+Enter** adds a line; on a touch
screen Enter adds a line. **Cmd+Enter** on Mac and **Ctrl+Enter** elsewhere
launch from anywhere on the page, except from an open menu, list or popover.
With a mouse or trackpad, **Launch** shows Enter as a keycap.

A summary read only by screen readers describes **Launch**. **Model**
gives the listed name, the exact id for an unlisted model, or **Agent
default**. **Sandbox** shows the **Permission** tier and
**Prompts** shows the selected **Permission prompts** label. Each appears
only when the form offers its control.

The task and launch settings save on change in browser-local storage, scoped
to the server and signed-in member. Refreshing or reopening the dashboard in
the same browser profile restores a collapsed draft and offers the closed
ones. Tabs in that profile share the closed drafts: each change starts from
the stored list, and a tab shows another tab's changes once it changes the
list itself or reloads. Another device, browser
profile or the desktop app has separate storage. The desktop app's gateway
gets a new port each launch, so no page can read what an earlier launch
saved, and the app deletes all `localStorage` when it starts. A local
gateway that did not pick its port for this launch (no `fresh_port` in its
capabilities), such as the Android app's (Edge mode) or `cfd gui --port`,
keeps the draft in memory only, because another program could later serve
script from that port. Until the
gateway's capabilities arrive, the form keeps the draft in memory; when the
signed-in member is known before them, it also says it is waiting for the
gateway. A read error is shown; the current form is kept in
memory until the user starts a fresh draft. Clearing site data removes it. A
successful launch clears the draft; a failed launch keeps it. Collapsing
during launch keeps the pending request, so reopening does not launch twice.
Shared text waits while a draft exists rather than replacing it.

Below 768px New session is the same page. The task box comes first,
focused, with **Launch** inside it; the pills, **Login** among them, wrap
under it. **Cancel** is hidden, and the
toolbar keeps **Delete draft** and X. The workspace starts on the workspace
of your newest session that you started yourself (not a subsession or a
connector launch) in a workspace that still exists, read once when the page
opens; without one, the active workspace. The agent is your saved agent;
with none saved, that session's agent if it can launch; then as on desktop.
A note under the pills says which of the two match that session. A workspace
chosen here affects only this launch. If the chosen workspace is deleted
while the page is open, Launch turns off and a callout says so; the task is
kept. With no workspace at all a note says so and offers **Add a
workspace**, which opens Manage workspaces. A refusal shows first among the
notes under the options, so the box stays put, and scrolls into view. While the on-screen keyboard is up the phone tab bar
hides, and the page pads its end by the keyboard's height, so the box and
**Launch** can be scrolled above it.

**Sharing from another app.** Opening `/?new=1&prompt=<encodeURIComponent(text)>`, or
the gateway URL with `&new=1&prompt=...` through an edge, opens New session
with the text as its task. It is the entry point for sharing from another
app, so the text only fills the form. At load, before any route is written to
history, `initialRoute` (`src/lib/url-state.ts`) takes `new` and `prompt` off
the address with `history.replaceState` and keeps the text in memory, so
neither Back nor a reload brings it back; a `prompt` without `new=1` is
dropped. Once the server has answered (not only a saved snapshot) and no
other form is open,
`useSharedPrompt` (`components/launch/shared-prompt.ts`) opens the form,
keeping the first 8000 characters (counted by code point, so an emoji is never split) and saying so in a toast when it cut any.
Above the task a callout says "Shared from another app: review it before
launching" with the character and line count, and the task field grows to
show all of it; both go back to normal once the text is edited. Only the
address read at load carries a share, so each one meets a fresh form. A
member who cannot launch gets a toast with the reason: the gateway has no
`run.launch`, or the role cannot launch. On desktop the panel opens the same
way.

**Mode**, under Agent, is a row of pills: **Enhanced** (`acp`, see
[enhanced-sessions.md](../docs/enhanced-sessions.md)), **Standard** (`tui`) and
**Background** (`headless`). A line under it describes the chosen one:
"Messages, approvals and progress as Cloudfield controls.",
"Your agent's own terminal. Its conversation stays there, not in Chat." or
"Runs the task once, without a chat.". Enhanced is disabled, with the reason
as its tooltip and under the control, when the agent reports
`enhanced: none` ("<agent> has no Enhanced support.") or the adapter is not
installed ("The Enhanced adapter for <agent> is not installed.", with
**Set up**). A launch never switches mode on its own: the mode sent is the
one the control shows, and a refusal from `run.launch` appears in the dialog
verbatim under "Launch failed" while the dialog stays open, until another
agent or mode is chosen. A refusal naming one of the caller's added logins
as signed out (`scheduler: login is signed out: login <name>: …`) gets
**Sign in to <name> again** beside it, which opens the sign-in dialog on that
login, or, where `agent.login.list` returns `added_refused`, that reason
verbatim. Once a sign-in opened from the dialog closes, the dialog reads the
agents, the logins and the caller's own account row again. On a server whose `server.info` lists `launch-wait` the
dialog sends `wait` and an `idempotency_key`, so a launch the server has no
memory or disk for is not a failure: the server keeps it (unless it is over
the server's limits for waiting launches, which it refuses), the dialog closes with the toast
`The launch waits and starts by itself.` over the server's refusal, such as
`scheduler: the server is restarting for an update, so nothing starts until
it is back; try again in a minute` (or `The server has no room yet.` before
it when the server sent none), and
the dashboard opens the [waiting launch](#missing-run) under the session ID
reserved for it. A launch whose answer never arrived (no response, or the
gateway's "server did not answer") is sent again under the same key when the
member presses Launch with the form unchanged, so the server returns the
launch it kept and not a second. A changed form, a reload and any refusal
but the server's "unavailable", which keeps nothing under the key, each end
it. A launch that does not wait is answered only once the session is
provisioned, which can take seconds, so the dialog navigates only then: until
the answer the button reads "Launching…" with a spinner,
and past the deadline "Still waiting for the server…". A refusal that
arrives after the dialog was closed shows as a toast. The task is
optional in Standard and Enhanced - a taskless launch opens the agent with
no prompt - and required in Background, which takes no input: the Task help
then says "Required in Background mode." and Launch
stays disabled until one is written (`runLaunch` in
`internal/sshd/handlers.go` is the same rule). The mode always goes on the
wire, since a `run.launch` without one starts Enhanced where it is
installed; an empty task is left out.

**Model**, under Mode, is a searchable picker (`ModelPicker` in
`src/components/launch/model-picker.tsx`) whose choice is sent as `model` on
`run.launch` and passed to the agent as is
([per-agent flags](../docs/harnesses.md#choose-a-model)). Its first entry, **Agent
default**, sends no `model` and shows what that default resolves to when the
agent reports it, in the list, on the closed field and above **Launch**
(`Agent default · Opus 5.5`). The summary and picker share the
`agent.models` result for the chosen agent and account for the page session.
On desktop and phone, opening **New session** can list models and start
your environment, even before you expand **More options**. Listing models
on a shared account never starts its owner's environment.
The refresh button asks again with `refresh: true`. The list says when it is
the agent's cache, and shows a failed discovery's error verbatim without
blocking a choice, after **List from <age>** when it keeps the last list that
worked. Search matches id, name and description;
text that matches no id is offered as **Use “<text>”**, so any id works,
including for agents with no discovery. A saved model missing from the list
stays selected. A model that is not a single argument is
refused by `run.launch` and shown under "Launch failed".

**Effort**, beside Model, shows only for an agent whose `agent.list` entry has
`effort_levels`. It is a select (`EffortPicker` in
`src/components/launch/effort-picker.tsx`) of **Agent default**, which sends
no `effort`, then those levels in the agent's order
([per-agent levels](../docs/harnesses.md#choose-an-effort)). It starts at Agent
default and is not remembered; switching to an agent without the chosen level
resets it.

**Permission** (`PermissionControl` in
`src/components/launch/permission-control.tsx`) heads the group below the
account fields when `server.info` lists the `permission` feature. Its three
pills are **Root access**, **Default** and **Isolated**
([permission tiers](../docs/security.md#permission-tiers)); Root access is ringed in
the needs-you color when chosen, and a line under the pills says what the
chosen tier allows. It starts on the saved `permission`, else Default, saves
each change through `launch.defaults.set` at once, and goes on the wire as
`permission`. A server without the feature gets no field and no `permission`.

**Permission prompts** (`PermissionPromptsControl` in
`src/components/launch/permission-prompts-control.tsx`) follows it in every
mode when `server.info` lists `permission-prompt-defaults`. A server with only
`auto-allow` shows it in Enhanced only, with the member’s setting selected.
Without a saved choice, **Auto-allow** in Enhanced starts with native
bypass where available and automatic answers on the member’s own or a
shared account, including after account fallback. It follows the launcher's setting. **Ask me** leaves
eligible ACP tool requests for a person without changing the agent's native
launch settings. Attached subsessions can inherit a Standard session’s
choice. If the agent supports switching to Enhanced, the choice also applies
after the switch. Background adapters answer eligible requests once on any
account unless the person chooses Ask.
A saved choice starts selected and is marked **Your setting**. In Enhanced
mode, choosing **Always allow** shows a line naming what still asks
(`stillAsked` in `routes/run/auto-allow.ts`). The launch sends
`permission_prompts` with `client: "dashboard"` when the person picks one,
including the shown setting value; untouched, it sends neither and the
session follows the setting. It is not saved in the draft. A live change
affects future Enhanced ACP cards only.

Where the gateway offers `launch.defaults.get`, the form starts from the
member's [saved launch choices](../docs/teams.md#saved-launch-choices) on the
server (`store/launch-defaults.ts`), so every browser and device opens on
the same ones. Each open reads them again, since another device or the
assistant may have saved since. The first pick waits for that read and for
the saved account to be applied, then
preselects the saved agent if it can launch, else the agent of the newest
session, else the first launchable one, in that agent's saved mode, else
Enhanced, with its saved model. A successful launch, or leaving the page with
a blank task, saves the agent, mode and model through
`launch.defaults.set` with the revision it read. When another device has
saved since that read, the refusal carries the current
choices, and the form applies its change to those and saves once more. A
failed save shows "Launch choices not saved: " and the server's error. The
saved account is preselected when `account.list` still lists it and `get`
does not mark it invalid, and the saved fallback policy fills the fallback
list, keeping only listed accounts. A launch never saves the account or the
fallback; **Save as default** under **Account** does, and says "Saved
for every device." until the account or fallback changes again. Beside it
reads "For every device.", or "For every device. The login is not saved."
while the **Login** field shows or the caller has several logins. It saves the fallback list as the session sends
it, without the selected account. **Run**, **Default mode** and **Set up** on
Agents, and the onboarding wizard, save their agent and mode the same way
(`rememberChoice`); **Default mode** leaves the preselected agent alone.
Agents reads the saved choices too, and its **Default mode** and **Run** use
the saved mode, else this browser's. **Default mode** tags Enhanced as
Recommended for an agent whose setup suggests it. Saves
run one at a time, each from the last one's answer; a save after the
signed-in member changes is refused, and a failed save reads the choices
again. A read's answer is dropped when another read or a save started or
stored its answer after the read began. A **Saved defaults not used** note lists each saved
account, fallback member, agent, and the chosen agent's mode or model that
`get` reports in `invalid`, with the server's reason.

Where the gateway does not offer `launch.defaults.get`, the form uses this
browser's copy instead: the `launchDefaults` slice (`{mode, model, at}`
keyed by agent name), persisted per member in `savedLaunchDefaults`;
defaults saved before persist version 10 had no owner and are dropped. It
preselects the launchable agent launched most recently, then as above. When
the read fails, the form says "Your saved launch choices could not be read."
with the server's error and **Try again**, and starts from the copy last
read from the server, else this browser's; a retry that reads them presets
the agent, account and fallback from them again. Every launch also updates
this copy; nothing copies it to the server. On a server that offers
`launch.defaults.get` but has nothing saved for the member, the form ignores
this browser's copy and uses the server's defaults, so a new device and an
old one open on the same choices. The form starts over when a different
member signs in while it is open. An Enhanced or remembered mode the agent cannot
use (no Enhanced support, or its adapter not installed) shows as Standard.

**Account** (`account-picker.tsx`), at the top of the group below the agent's
fields, appears when `account.list` returns more than the caller. It is a
select: the caller first, marked "You", then each account shared with them,
marked "Shared".
Launch stays disabled while `account.list` is pending or failed. A failure
shows the server error and **Retry account read**; the saved account is only
replaced after a successful read confirms it is no longer available.
If the gateway does not offer `account.list`, the form uses the caller's
account and does not offer shared-account launches.
The closed field and each entry show what a launch of the chosen agent there
meets, read once per open with `agent.list` and `account.usage` for every account, four reads
at a time, and nothing until that account's `agent.list` answers: "Not
installed", "Needs <owner>'s login", "Your account only" or "Unavailable"
(its error as the tooltip) from the `agent.list` fields below, else the
agent's fullest current usage window as "<n>% used" (the needs-you colour
from 80%, red at 100%, as on Settings > **Usage**; "· stale" with the provider's error as the
tooltip when its last read failed), else "Sign in after launch" when
`login_found` is false, else "Ready". "Signed out" or "Sign-in refused"
(needs-you, `login_problem` as the tooltip) comes before the usage window. A failed `agent.list` reads "Not
checked" with the error as the tooltip; a failed `account.usage` puts its
error on the status's tooltip. Expired windows drop on the half-minute
clock. In the closed **Account** and **Agent** fields a status takes at
most 60% of its line; list entries are not capped. A status clips an owner
name past 13 characters, whole in the tooltip. A shared selection says "Uses <owner>'s <agent> login and quota.
Runs in your environment with your GitHub login.", and
sends its ID as `account_member_id` on `agent.list` and `run.launch`;
`run.launch` refuses an account not shared with the caller with the server's
error under "Launch failed". Under the field sit **Fallback** and **Save as
default**. `agent.list` still
returns the caller's own agents and installations, since the session executes
in the caller's environment, and marks each agent the account's owner has no
login for with `login_missing`, each name that resolves to the caller's own
member-defined agent with `own_account_only`, and each agent whose owner
login exists but cannot be shared with `unavailable` and the launch's own
error. The form takes the reason from those fields, never from `source`: a
member-defined name that is also a server-wide definition launches the
server-wide one, so it can be `login_missing`. Refused agents are disabled in
the agent list ("Needs <owner>'s login", "Your account only", "Unavailable"),
and one note under the agent's fields says "<owner> is not logged in to
<agent>" and that the owner logs in from their own Environment, that the
caller's own definitions run only on their own account (choose your own under Account, or More options →
Account on a phone), and "<agent> cannot launch on this account: " with
the server's error unchanged. On a shared account with nothing installed the
heading reads "Neither you nor <owner> has an agent installed." and the note
says the session uses the owner's login and the caller's installation, or the
owner's when the caller has none.

**Login for Codex.** With `codex-logins` in `server.info`, the shipped
agent and the caller's own account, `codex-login-picker.tsx` offers
**Default login** and the caller's [private logins](../docs/agents.md#named-codex-logins)
when any exist, as the **Login** pill in New session's options row. A fresh
form starts on **Default login**, keeps the normal fallback controls and
sends no `login`. A private choice hides fallback, shows **Private login**
and the billing method under the options row, and reads ChatGPT usage by ID.
Standard, Enhanced and Background send the ID as `run.launch` `login`
with `no_fallback: true` and no fallback list.

The draft keeps the private login ID, name, method and owner separately
from Claude Code's choice. A restored draft waits for live hydration and
the local gateway link before binding a choice. Clearing it after a
connection change lets the caller choose again from a fresh list. Launch
rereads the list on reopen and checks the login, shipped agent, server
and member again on submit.
A missing or changed login, a failed read, `problem`, `added_refused` or
Isolated permission blocks the choice. Switching agents or accounts leaves
Launch disabled until the selection matches again or the caller chooses
**Clear private Codex login**.

**Login** (`login-picker.tsx`) is a pill in New session's options row for
Claude Code on the caller's own account, where `server.info` lists the `logins` feature,
however many logins `agent.login.list` returns. Where the gateway serves the
terminal socket, its last entry, under a separator, is **Add a login…**,
which opens the sign-in dialog to add one over the New session page and, once
one is added, picks it. Where `agent.login.list` returns `added_refused`, the
entry is disabled with that reason verbatim under it. Its value is short:
**Automatic**, which sends no `login`, or the picked login's name; it sends
that login's id as `run.launch` `login` (`default` for the default login). A
line under a picked login says what happens: "Moves to your first other
automatic login with usage left when this one runs out.", or, for a login billed per
use, which has no usage windows, "No usage windows: it moves on only if
Anthropic reports it out of credit; otherwise it stops with Anthropic's
error.", or, when the dialog read it at its limit, "At its limit, so the
session may start on your first other automatic login with usage left." (at
only its own `usage_limit`, "At its 50% limit, so the session …"; with no
other login on Automatic, "…, but you have no other automatic login, so the
session starts here.", or "…, and you have no other automatic login, so the
session may start on another account with usage left." where one is ticked), or,
with `usage_credits` on, no `usage_limit` below 100 and no live `credits_refused_until`, "At its limit,
but set to use usage credits: the session starts here, and moves on or
stops if Claude refuses." Where the chosen model has a window of its own
(`model` in `account.usage`, matched by `modelWindows` in `usage.tsx` as the
server's `quota.ModelWindows` does) and only that is reached, "limit" reads
"Opus limit" in these lines. Three warnings, with their consequence first since
the closed notes line cuts the end off, take the place of what a login does once
none can serve the model (`modelOut`): every subscription login the launch could
start on is read and at its plan limit, one of them on the model's own window
and none on usage credits, and no other account may serve.

- "Can only start on a login billed per use: no subscription login has Opus usage left."
  when a login billed per use that the session can run on is on Automatic: an
  Isolated session cannot run on an added Console login. It names no login,
  since the page is not told of one that ran out; the **Billed per use** note
  right under it, a warning too, still names every login the session can bill.
- "Launch may be refused: no login has Opus usage left." when there is none, and
  the login the launch starts from is itself out of the model: the picked one,
  or the first on Automatic that has no problem and can run the session.
- "Launch may be refused: at its Opus limit, and you have no other automatic
  login." for a picked login that is the only one on Automatic; "at its limit"
  where its five-hour or seven-day window is reached too.

With one of them, the page lists the login notes ahead of its other warnings.
Nothing of a model's own window shows, in these notes or in the menu, until
`agent.login.list` with `workspace_id` answers an empty `paid_by`: it is asked
once such a window is reached (`modelLimited`, `usePayer`). Where a variable or
setting pays instead, the notes and the menu read as with no model chosen.
Automatic otherwise has no line while moves are on. A move goes only
to a login with Automatic on, whatever the session started on. With
automatic changes off the server weighs no usage, so Automatic and a picked
login read "Starts on your first automatic login, even at its limit, and
stays on it: it never moves to <name>." and "Stays on this login: it never
moves to <name>.", naming the logins billed per use a move could have
reached, if any. Under them, on lines of their own led by a coins icon,
it says what can cost and whom it charges, the login's organisation or else
"your account": "<name> is billed per use to <organisation>." for a picked
one, "Can start on <name>, billed per use to <organisation>." when the first
automatic login is, and, while moves are on and another login with Automatic
on that a move could reach is billed per use, "Can move to <name>, billed per
use to <organisation>.". These lines (`loginNotes`) are notes in
the drawer under the options (`NotesDrawer`): what the choice does as one note,
and what it can cost as another, **Billed per use**. The one control for moves, the
**Move to another login when one runs out** box
(**Move to another login or account when one runs out** when another account
is shared with the caller;
`MoveChoice` in `login-picker.tsx`), for Automatic and for a picked login
alike, sets `no_fallback` and sits in **More options** above Account and
Fallback. The menu is 288px wide and its options wrap; each shows as muted detail "Tries <name> first"
for Automatic, and for a login its kind and plan ("Subscription / pro",
"Console · billed per use"), an Automatic that is off, and
"At its limit (<window>), resets in …", by the same rule as the Agents
page, when the dialog read its usage: with several accounts the default
login's alone, read with the accounts'; with only the member's own account
and several logins, each subscription login's (`account.usage`, one request a
login). A lone default login's is not read. A teammate's account never
shows it: only a login's owner names one.

The picked login, id and name, is kept in the launch draft, so it survives
collapsing the form and a reload. Each opening reads `agent.login.list`
afresh, and the pick is sent only once that read holds it: while it is read
the field says "<name>: reading your logins…", a failed read shows "Your
logins could not be read." with the error verbatim and **Retry login read**
(only with a login picked, several logins in the last read, or a saved
"your logins only" below; otherwise, where **Add a login…** would be offered,
the **Login** field says "Your logins could not be read: <error>" with
**Retry login read**, and an Automatic launch goes ahead),
and a login removed meanwhile reads "You have no login <name> any more. Pick
another to launch."; **Launch** stays off in all three. Without a pick,
for a member with several logins in the last read or a saved "your logins
only", **Launch** also waits for the read under "Login · Reading your
logins…", and a failed read keeps the several-logins form, so the saved
choice is sent and saved unchanged. When the caller's only
login has Automatic off, a note says a session that names no
login is refused until Automatic is on, on Agents or with `cloudfield agent
logins auto default on`. With several
logins, **Save as default** still shows, since `no_fallback` also stops
moves between one account's logins.
**Fallback** then holds only what the switch does not: **Fallback accounts ·
Most usage left first** (or **In your order**) **· after your logins**, which
wraps between words on a narrow sheet and never breaks "after your logins", the
other accounts' list without a checkbox, shown while the switch is on and
another account is shared with the caller, and gone otherwise. Unticking
every other account leaves moves between the caller's own logins on: the
caption reads **Fallback accounts · None · your logins only**, and the
launch sends `fallback_account_member_ids` with the caller's own id alone,
which the server reads as that account's logins only; only the switch sends
`no_fallback`. Saved, that is the `ordered` policy with the caller's id,
which has one meaning wherever it is read: on the caller's own account, for
Claude Code on a server with `logins`, it is sent as their own logins only
while they have several or the list cannot be read, and as `no_fallback`
otherwise (another agent, one login). The right half of **New session**
reads `agent.login.list` to send exactly that. **Save as default** in a
dialog that reads it as Off keeps it saved unless the fallback was changed. Settings
→ **Launch** and the assistant's launch card name it "Your logins only".

Where the server offers `run.children.allow`, the form has a **Child
sessions** select: **Use my setting** (naming it, "(off)"), **Allow for this
session** and **Off for this session**, sent as `run.launch` `children: "on"` or
`"off"`; the first sends nothing.

The collapsed **Fallback** under the account list, whose caption reads
"Automatic", "Ordered" or "Off", then "if <owner> runs out" with only
the name truncated (on the caller's own account with several logins it is
**Fallback accounts**, above), holds the [usage
fallback](../docs/teams.md#usage-fallback) controls (`launch-options.tsx`): a
**Fall back to another account** checkbox (left out with several logins,
where the **Move to another login when one runs out** box above **Account**
is that control) and the **Fallback
accounts** list,
each account with a checkbox, "You" or "Shared", the account list's status
("Skipped: <status>" where a launch would be refused, which usage fallback
skips too, and "No saved login" for "Sign in after launch", whose tooltip
says a launch may still fall back there, last, but a running session moves
there only with an API key),
and **Move `<name>` up** / **Move `<name>` down**. A hint names the rule: "At
95% of <owner>'s usage at launch, unless the login uses usage credits, at the login's own lower limit, or at the vendor's limit mid-session, the
session moves to the ticked account with the most usage left.", with "the
first ticked account, top to bottom, with usage left" once the list was
changed; with several logins, "Moves at 95% usage at launch, unless the login uses usage credits, at the login's own lower limit, or at the
vendor's limit mid-session.", since the caption already gives the order.
Untouched,
the form sends neither field and the server
orders by usage left. After a reorder or untick it sends the ticked accounts
in order as `fallback_account_member_ids`; with the checkbox off, or every
account unticked (with a single login), it sends `no_fallback: true`. The list leaves out the
selected account but keeps its place and tick, so selecting another account
and editing the list never drops it; changed from automatic, the list adds
it last, ticked. An account the changed list did not hold, such as one
shared since, joins it unticked.

The launch form does not ask which workspace to launch into: it takes
`activeWorkspace` and says where the session will land, naming the workspace and its
base branch. The switcher is the picker, so a second one inside the dialog
would be a place for the two to disagree.

Launching is gated on `run.launch` **and** on the launch permission
(`canLaunch`). The local gateway advertises every method regardless of who is
behind it, so capability alone would put the button in front of someone the
server would refuse.

Base capture is server-side and precedes row creation. A mirror or local-base
failure is reported by Launch and leaves no session row; the dashboard does not run
a client-side base refresh before trying again.

## Chat view

`src/routes/run/` is the one `run` route. Its params are `runId` and an
optional `view` (`session`, `trace`, `terminal`, `changes`, `files`,
`browser`),
written to the address as `?run=<id>&view=<view>`; the old `?view=diff` reads
as `changes`.
Every way into a session navigates to `run`: board card, sidebar row, session list,
palette, feed entry, approval, conflict chip, template, and the launch and
onboarding forms. A view the address does not name is the one the member last
chose for the session, else `defaultView`. On a desktop, choosing a view
means picking a main view in the [Main view tab](#header) or with `[` or `]`, or
following a link or command that names one; a panel switch, or a link or
command that names a [panel](#panels) view, such as Review changes or a file
path, opens the panel and changes no choice. On a phone, picking a tab and
following any link or command that names a view are choices. An opened
`?view=` address shows its view without choosing it, since a reload reopens
one too. Reply is not a
choice. Session rows, card titles and `u` open the last chosen view even when
the session needs attention. On a desktop a session that already has a
[tab](#session-tiles) opens on that tab's view. Explicit actions, such as Open terminal or Review,
open the view needed for that action without changing the choice. Back and
forward show the view their entry names without choosing it. `runViewMemory`
holds the choices, the newest 200 sessions per signed-in
member, saved under `aether.ui` in `savedRunViews` by identity key, so they last as long as the browser origin's storage (the desktop app's origin changes each launch); deleting a
session drops its entry. A chosen view the session no longer has, such as
Files without a checkout, gives way to `defaultView`.
`defaultView` is
Session for an Enhanced session or any session that streams a session (`acp: true`),
Terminal otherwise. Trace follows Chat for a session with `acp: true` only.
Files is in the list while the session still has its
checkout, on a gateway that serves `files.tree` (`hasFiles` in
`src/routes/run/views.ts`): every session the Files tree lists, a completed one
that is not yet merged or abandoned included. Browser is in the list for
every session that has not finished, on a gateway that serves
`dev.browser.status` (`hasBrowser` in `views.ts`); no
browser has to be running, and opening the view starts none. `isRunRoute` in
`views.ts` keeps a sidebar row lit across views.

`RunFrame` (`index.tsx`) is one view of a session: the header row, the view
and Details. On a desktop each [tile](#session-tiles) on screen holds one; a
phone holds one for the route's session. It stays mounted while its view
changes, unless another tab already holds that view: then that tab's frame
shows. `CenterView` remounts the tile area only for another identity or
event epoch, and the area keys each session by its id, so a phone's frame
remounts for another session. A phone's frame is the same tile's, drawn
without its strip, so crossing 768px keeps the session, its attach and what
is open in it. A tile's main view mounts on its first visit, and Session,
Changes and Files then stay mounted, laid out but `invisible` and `inert`, so
a Publish draft (commit message, an uncertain pull request) survives a view
switch and an open file keeps its scroll position, caret and undo history.
Browser and Trace mount only while shown, so a hidden Browser streams no
screencast and a hidden Trace derives nothing and ticks no clock. On a
desktop, Changes and Files opened in the [panel column](#panels) stay
mounted the same way once their panel closes, in the column, which stays
mounted out of sight when no panel is open, so reopening one shows it at
once with what it held. A Browser panel mounts only while it is open. A
hidden view is dropped the moment another tab holds that view of the
session, as a panel sent to **Open `<view>` in its own tile** is. The
session's one Terminal is always mounted, in one tile: the tile showing
Terminal, else the tile with the Terminal panel open, else the session's
first. There it is shown, in its panel, or hidden with `invisible` and
`inert`, never `display: none`, which measures zero and would resize the
shared PTY. Moving it between a hidden view and a panel, or to another
tile, remounts it on a fresh screen snapshot. Changes and Files remount too
when one that was the tile's main view opens as its panel, and again when
that panel closes, so a Publish draft, or an open file's caret and undo
history, does not survive the move.

`RunSession` (`session-host.tsx`) is mounted once per session on screen,
keyed by identity, event epoch, session id and `created_at`, and its frames
read it through `RunAgentContext`. It owns the agent's attach
(`useAgentTerminal`), the room (`useRunRoom`), the shells (`useRunShells`),
the `TakeoverDialog` and the takeover status line, so switching views, moving
the focus or showing the session in a second tile never reattaches. Each
session on screen costs one attach socket, one presence poll and one shells
poll, however many tiles show it. `useRunRoom` reads the newest room page
once, then follows `workspace.room_message` events. An event naming a
message the store already holds in the event's `state`, such as the author's
own post, reads nothing, unless that message is a steering request, whose
agent delivery the payload does not carry. After the event stream reconnects
it reads back to the cached history, as one page or more, so a gap is
closed; each older page merges below the pages before it, so same-instant
messages keep the server's order. It polls presence every ten seconds with an abortable 15-second
deadline.

While other members draft prompts, Chat pins up to three previews above
the composer in the order they appeared. A preview follows the last edit
in three lines; pressing it reveals the full draft. Hidden and additional
drafts stay live in the avatar popover. Only active edits shimmer, and the
live region announces names, not the text of each edit.

On servers advertising `draft-previews`, `presence.typing` (Steer on the
session) shares the current message box text with other people watching
that session. One sender per session coalesces edits, including a trailing
update. Idle renewals keep the preview visible without counting as activity.
Clearing, sending or closing the last field stops it; a lost sender's draft
expires after 30 seconds. Attachments and `/btw` side questions stay out of
previews. Older clients and servers show names only. No preview is saved
in the event log, transcript, timeline or feed.

The first keystroke in the Chat view's composer of a sleeping session also
calls `run.wake`, once per sleep, so the wake runs while the member writes.
An Enhanced session's composer docked under Changes, Files and Trace does
not: it unmounts while a wake resubscribes the agent stream.

The Chat view's message box stays mounted, with its focus and draft, while a
session falls asleep, wakes or its agent stream reconnects. While the stream
reconnects, Send is off, the session header reads **Reconnecting** and the
box's screen-reader description `Reconnecting to the agent…`. A message to an
Enhanced agent that is not running is
refused with the server's error, shown above the box; the draft is kept.

### Session tiles

The session page is the tile area (`components/tiles/`, `TileArea`). A **tile** is a pane showing one view of one session, and a
**tab** is a session view a tile holds: a tile shows its active tab and keeps
the others in its strip. One session opened once is one tile with one tab.
The **focused tile** is the one the keyboard, the address and the sidebar
selection follow. A phone (under 768px) shows the route's session alone, with
no tile control: `TileArea` draws the one tile that shows it, without its
strip, and the layout still follows the route.

A session tile is two 32px rows (44px on a coarse pointer) over its view:
the strip (`tab-strip.tsx`) and the session's [header row](#header). The
[Main view tab](#header) sits in the chat card's head. None moves when the
focus does. The strip is a `tablist` named "Sessions in this tile":

- Each tab shows the status mark, the agent's glyph, the title and a lock for a
  protected session; its tooltip is the full title, then the state and
  reason, and its close
  button ("Close `<title>`") sits beside it. A session with two or more tabs anywhere in the
  layout adds " · " and the view's icon and name to each of them, and its
  background tabs drop the glyph. A
  background tab of a session that needs you swaps its mark for a **Needs you**
  badge, which stands in for the view's name. A background tab's title
  truncates at 240px. A tab keeps four letters of its title: its floor is 112px, or 192px
  while it names its view or carries the badge. A strip with under 192px a
  tab is tight: its background tabs show the view's icon without the name, on
  a 128px floor that keeps it clear of the close button, and the Needs you
  mark for the badge, all cut to one width. The strip never scrolls. Tabs that do not fit at
  their floor fold into an "N more" menu before "+", the last background tab
  first and those that need you last; the menu carries the Needs you mark while a
  folded tab needs you, and picking a tab there activates it.
- **Add a tab** ("+") opens the picker in a popover.
- **Split right** and **Split down**, on the focused tile, open an empty
  focused tile on that side. A press holds a strip as drawn: one that
  focuses its tile keeps the strip without them, and one on a tab or its
  close button, in any tile, keeps each tab at its width with its label as
  it was and folds or unfolds none. So a first click on "+", a tab or a
  tab's close button acts, and nothing moves under the pointer after it.
  The strip is laid out once when the pointer is off it with no button down
  and no popover or menu opened from it still open; a lifted finger and a
  pointer that left the window count as off it. The Tab key, a resize of
  the tile area and a tile that splits, closes, maximizes or restores let
  it go at once, and a tab that was folded or is new takes its room at once.
  Where the 420 by 400px floor leaves no room they open the picker instead,
  hung from the button that was pressed and led by "No room to split right.
  Add a tab here instead.", and the live region says "No room to split: adds
  a tab".
- **Maximize**, with two or more tiles.
- **Open sidebar**, at the left of the first tile's strip while the sidebar is
  hidden.

Under 560px of tile width the strip drops the agent glyph and the badge, the
Split buttons become icons, and an unfocused tile keeps only "+".

The picker (`picker.tsx`) is headed "Open in this tile" over the search
field "Find a session or view". It lists "Other views of `<title>`" for the
tile's session, or the session an empty tile was split from, then the
sessions in the sidebar's groups, then **Already on screen**. The list takes
the height its tile leaves, or in a popover up to the window's, and fades over its last 32px where more lies below;
**New session** stays under a seam at the foot. A session already on screen opens on its first view no tab holds;
with none left its own tile takes the focus. An empty tile shows the picker
as its body under a strip that reads "New tile" with **Close tile**, and its
foot adds "or drag a session or a view here".

A session shows each view once. A view that another tile shows, as its
active tab's main view or as a [panel](#panels) beside it, carries an arrow
in the Main view tab, the panel switches and the picker, with the tooltip
"On screen in the tile at right" (or left, above, below) or "In a parked
tile". Hovering or focusing it draws a dashed sky outline on that tile, and
choosing it focuses that tile, which keeps the repo its Changes shows. A
view held by a background tab has no arrow; choosing it activates that tab.

**Focus.** A pointer press in a tile, or focus that follows a `Tab` key
press, focuses it. The focused tile's strip is on `--canvas` with a 2px sky
bar under its active tab or its "New tile" label; an unfocused strip is on
`--chrome` with no bar, and a picker marks its active row only while the
keyboard is in it.
With two or more tiles on screen the focused one also has a 1px sky
outline. When a navigation, a pick or a shortcut moves
the focus while the keyboard sits in another tile, the keyboard moves to the
new tile's heading. Only the focused tile answers the session's shortcuts,
reads `agent`, `file`, `line`, `column`, `diff` and `focus` from the route,
reports its view to the assistant and marks its session seen. `focus` is
served once and then dropped from the route, so a tile that takes the focus
again leaves the keyboard where the press put it.

**Tear-off** is dragging a panel out of a tile into a tile of its own. With
a mouse or a pen, a sidebar row, a tab, a panel switch and a panel's title
can be dragged (`drag.tsx`); a press becomes a drag after
4px. The outer fifth of a tile splits it on that side, its middle or strip
adds a tab, and a tab over a strip moves to where the 2px line shows. A
sky preview marks what the drop takes. A split's preview is the rectangle
the new tile will have after the drop, seams moved for the floor and the
room of a tile the drag empties included: it covers what is there now with a
`--canvas` scrim and names what lands on a plate at its centre. The
tile that stays is named in a strip at the top of the room it keeps, over
the same scrim, which also dims a tile the drag takes the only tab of. An
added tab shows as a dashed tab at the end of the strip, in place of the
strip's buttons. A lifted tab leaves a dashed slot, as a lifted view does. A chip by the pointer, kept clear of a split preview's plate, names the
drop:
**Split left**, **Split right**, **Split up**, **Split down**, **Add as tab**
(also where the floor forbids the split, and on a maximized tile) or **Move
tab**. A view another tab already holds moves that tab; nothing opens twice.
`Esc` cancels, shortcuts stand down mid-drag, and a release over what was
lifted is still a click. Splitting left or up and reordering tabs are
drag-only.

**Seams.** The line between two tiles is a `Splitter` named "Resize the
tiles": drag it, press the arrow keys for 16px, `Home` and `End` for the
bounds, or double-click to even the two sides. Each side keeps the floor of
what it holds.

**Maximize and close.** **Maximize**, a double click on a tab or `x` fills
the area with the focused tile. The other tiles are parked: hidden where
they were and still mounted, so restoring them reloads nothing and resizes
no terminal. They are listed as chips in a pill on the strip, those that need
you first. A chip names the tile's tab that needs you, with the **Needs
you** badge, else its active tab, and opens that tab; the tabs and the pill share the
strip half and half, and a pill with under 112px a chip, or 192px for one
that names its view or carries the badge, folds into an "N parked" menu.
A chip swaps the maximized tile, and
**Restore tiles**, `x` or `Esc` brings them back. A stored layout that does
not fit the window is drawn the same way, with no **Restore tiles** and only
the focused tile mounted, and the
stored layout is kept for a wider window. Closing a tab (its close
button, `w`, or `Delete` or `Backspace` on the focused tab) never ends the session. The
next tab becomes active; a tile's last tab takes the tile with it and its
neighbour takes the room and the focus. Closing the only tab of the only
tile, or the last tab beside an empty tile, opens the board in place of the
history entry. Details, the Session tree and the subagent inspector dock
only in a tile that is alone on screen; beside other tiles they open as
sheets. A parked tile keeps the shape, controls and composer it had, so
maximizing docks nothing inside it.

**Controls once per session.** When a session is in several tiles, its
actions, presence and watch button sit in one of them: its
focused tile, else its first in reading order. The others show the view
menu, the panel switches and the state. Every tile draws the lines under the header (lineage,
connection and presence failures), so moving the focus changes no
pane's height; a screen reader is read the connection and presence lines from
the tile that carries the controls alone. Every tile also keeps the room of
**Show details** and **More**, hidden where it lacks the controls, so the
press that moves the controls to a tile does not move its panel switches out
from under the pointer.

**Layout and route.** The layout is `tiles` in the store
(`store/tiles.ts`): a tree of splits, the focused tile and whether it is
maximized. It is saved per signed-in member in `savedTiles` under
`aether.ui`, restored on sign-in, and never written to the address. The tree
is drawn flat, each tile absolutely positioned (`geometry.ts`), so a tile
keeps its terminal and scroll position through splits and closes around it.
`navigate('run', …)` lands in the layout, first match wins:

1. a tab already holds the session on the named view: that tab;
2. the focused tile shows the session: it changes view in place;
3. another tile shows it: that tile;
4. it is a background tab: the first one;
5. otherwise it replaces the focused tile's active tab, or fills an empty
   tile.

The tab's tile takes the focus. A deep link and a reload follow the same
rules against the restored layout. When a session stops offering a view, on
finishing for instance, its tab falls back to the default view, and a tab
that would then repeat another closes at once. A deleted session's tabs close when the
store learns of it, and after a live hydration, never from a stale snapshot;
until then its tile shows the [Missing run](#missing-run) page.

Each tile is a `region` named "`<title>`, `<view>`, tile 2 of 3". A polite
live region announces every split, close, move, maximize, restore and
keyboard focus change. The keys are in
[Keyboard and focus](#keyboard-and-focus), the motion in
[Workbench motion](design-system/motion.md#workbench).

### Header

The header (`header.tsx`) is one 32px row under the tile's strip (44px on a
coarse pointer). The session's title is the tab's: the
agent's last terminal or Enhanced session title,
[until then](../docs/enhanced-sessions.md#status) a taskless Enhanced session's first message
line, else the task's first line cut at 120 characters, with a lock for a
protected session. The row holds, from the left:

- On an Enhanced session that someone else watches or controls, on the tile
  that carries the session's controls, the
  [multiplayer controls](#multiplayer-controls), then a 1px seam.
- The state badge: the status mark and the state's label in a pill. On the tile that carries the session's
  controls, from 560px of row width, they are the
  [Session tree panel](#session-tree-panel)'s chip.
- From 560px of row width, the reason, then `repo +N` on a
  [multi-repo session](#multi-repo-sessions), the mode ("Standard"; the
  tooltip adds the `agent.list` display name, `run.model` and `run.effort`,
  "Claude Code / Standard / opus / high"), "Launched via `<name>`". Each
  part that does not fit drops whole, last first; the reason truncates
  last, and with under 96px left for it drops whole too, leaving the room
  to the parts after it beside a login or a per-use badge; a session with
  neither then drops every part, as before logins.
- "On `<name>`'s account (fallback)" when the session carries
  `requested_account_member_id` and no login to name ([usage
  fallback](../docs/teams.md#usage-fallback); a `run.account` event updates it live
  when the session moves), after the mode as one of the parts above, as it
  was before logins.
- The account line, at the same place for every login: "On
  `<name>`'s account, login `<login>`" (with " (fallback)" after a usage
  fallback), or "On your account, …" to its
  owner, when it is on an added login (`account_login_name`, or the
  `account_login` id once that login is removed, as the activity line
  names it), or "login default" when its default login is billed per use
  (an API key, a Console profile, or a key that `~/.claude/settings.json`
  signs in with), with the full line as its tooltip. Where it says who
  pays, on another member's account or on a login billed per use, it
  truncates past half the row, and below that only once every other part
  has folded (the last step below), and stays under 560px; below 800px a
  teammate's reads "`<name>`'s login `<login>`", keeping " (fallback)". A
  session on a login billed per use (`account_login_per_use`) has a
  **Billed per use** badge,
  led by a coins icon (`PerUseBadge`, the same on every surface), whose
  tooltip and accessible name say "Billed per use to Ada's account, login
  console". Below 800px of row width the
  badge takes the account line's place and names the payer itself in
  short: "Per use · Ada's", or "Per use · yours".
- From 560px, the **Root access** (needs-you tone) or **Isolated** badge and,
  on the tile that carries the session's controls, the watch button. Neither
  yields to a long reason.
- The actions, listed below, only on the tile that carries the session's
  controls, then the [panel bar](#panels) and **Layout**, on every tile.

When the row still overflows, `useRowFold` folds one part at a time, in one
order:

1. The account line naming the viewer's own login, not billed per use,
   which leaves whole, as it does under 560px.
2. The multiplayer controls' watcher pile.
3. The row's words: the state's label, alone or in the Session tree chip,
   shows only its mark, still read out; the state badge closes up around
   the mark.
4. The multiplayer controls' words, in three steps: short words, then none,
   then no countdown ([Multiplayer controls](#multiplayer-controls)).
5. The **Side questions** toggle, which moves into **More**.
6. The pull request and its **+N PRs**, which move into **More**, as they do
   under 560px.
7. The account line on another member's account or a login billed per
   use, which then truncates to what the row has left; under 800px, where
   the per-use badge ("Per use · yours") names who pays instead, the badge
   keeps only its coins, with the same tooltip and accessible name.

What is folded is always the first parts in that order. A part's room is how
much the row's content, all but the reason, narrowed when it folded; a folded
part comes back, the last folded first, once the reason's room holds that and
2px more. A part measured before the row crossed 560px or 800px, or before
the session moved onto or off the viewer's own login, or folded as the row
was laid out for a new width, or a multiplayer controls' part whose words
have changed since, is measured again.
The row watches every part it holds, including one that appears later. A
switch that folds with the keyboard on it hands the keyboard to **Panels**,
and **Panels** or one of its items that unfolds hands it to the same view's
switch, else the first.

The header spans the whole tile, above the panels and any docked Details,
Session tree or subagent inspector, so opening or closing one moves none of
its buttons.
A subsession adds a `nav "Session lineage"` row under the header: its
root and parent as links, then "This subsession", and **Detached** once it
no longer counts toward its parent. The branch, which its row copies on a
click ("Copy branch `<name>`"), the owner, the full task and
the session record are in Details.

A session with `publish_refusals` gets one expandable row under the header
(`components/unpublished-branches.tsx`). It reads **Branch not published**,
**N unpublished branches**, or **Checkout kept** when there are only kept
checkouts. Expand it for the affected backup branches, Git errors with
**Copy error**, the command to raise a size bound, and the reason a VM did
not boot if the timeline says. Identical checkout errors share a block.
The details scroll independently of the summary and actions. A kept
checkout also has an expandable summary in the owner's **Needs you** list.
An item with `kept` is one card under the ended parent: its own checkout
under **This session**, then **Subsessions** with their count, each with its
branches, a summary that folds open to the reason, **Resume** and
**Discard…**. Past five rows it offers **Show N more**.
The header and session tree keep the session's review state or outcome.

**Publish again** makes one `run.republish` call for all retryable branches
in the session. The button reads **Publishing…** and is disabled until
the answer replaces the list. A refusal opens the details with
`Publish again failed: <error>`. The button appears only for someone who
may close the session, with a `retry` entry and no end in progress.
**Discard…** opens the confirmation for all kept checkouts if the viewer
may close the session and the server offers `discard`
([A kept checkout](../docs/failure-handling.md#a-kept-checkout)). A timeline
note that a branch's outcome changed re-reads the session.

A session's own member gets one more row there on a server with
`parked-checkouts` (`components/parked-checkouts.tsx`), read with
`run.parks` while the session has no sandbox, while its sandbox is being
released or while the session is closing. Only the owner's page makes
the call. **Checkout parked** has **Resume**,
**Export** and **Discard…**. **Checkout not parked yet** has only
**Retry**. Export is a form POST into a hidden frame, so the token stays
out of the URL and a refusal, which loads in the frame as JSON, opens the
row with `Export failed: <error>`. Discard sends the manifests shown when
the confirmation opened. If the selection changes, the owner must close
the dialog and start again
([A parked checkout](../docs/failure-handling.md#a-parked-checkout)).

The actions, in order:

1. The state's one primary action, filled in the focused tile and secondary
   elsewhere. It is
   the label the condition names in `lib/needs-you.ts`, the same one the board
   card and sidebar row show, performed inside the frame: **Reply** opens Chat
   with its composer focused, in whichever tile or tab holds the session's
   Chat, and is absent on Chat while a request card waits there, **Open terminal** switches to Terminal and asks for the
   lease, **Answer** focuses the docked request on Chat or reveals the
   question's card in Details, **Review message** (**Agent mail** for a held typed wake) reveals the queued message's
   card in Details, and **Review** opens Changes for a finish. An ended
   session, and an open one with no sandbox, get **Resume**
   in the header
   (`useResumeAction` in `routes/run/resume-action.tsx`, the same commands as
   **More**), **Retry** after a failed start: the filled action when nothing
   else is, and a plain button beside a filled **Review** or other action,
   or while the message box on screen, Chat's or the one docked under
   Changes, Files and Trace, holds text, whose **Resume and send** is then
   the filled one, on the phone header too. Its refusal stays above that
   message box, or above a Standard session's terminal, until the next press
   or **Dismiss**, in the failure row a failed wake uses: **Resume failed**
   (**Retry failed**) and the server's error, which opens to the whole
   error, scrolling past four lines; on
   a view with neither it is a toast, as from **More** and the palette. A
   subsession whose parent has ended asks first
   ([the Resume rule](#commands-and-the-palette)). On the Terminal view there is no terminal action in
   the header; the terminal's control button takes or requests control. Session rows and Details cards
   that send the member elsewhere use secondary buttons.
2. **Side questions**, where the session answers them
   ([Side questions](#side-questions)), filled while the panel is open.
3. **More** (`components/run-actions.tsx`, an icon button): every
   session verb from `lib/commands.ts` except **Send a message to the agent…**,
   which the composer replaces, then **Hand off…**, **Leave a comment…**,
   the mode switch, **Open in editor…**, **Release control** for an owner
   alone in control ([Multiplayer controls](#multiplayer-controls)),
   **Captures…**, **Raw events…** and **Copy session ID**, then **Free
   sandbox…** on an open session that has a sandbox, other than a Background
   one, **Close session…**,
   **Kill session** and **Delete session** after a separator, and
   **Discard kept checkout…** where it applies. Free sandbox, Kill and
   Delete confirm first; a confirmation names the session on its own line
   and sets the branch in code. **Free sandbox…** needs the right to kill
   the session and a server whose `server.info` lists the `release` feature,
   is drawn plain like **Close session…** since the session stays open, and
   calls `run.release`; its confirmation says the work is committed to the
   branch and that running processes, installed packages and files git
   ignores go with the sandbox
   ([Free a sandbox now](../docs/failure-handling.md#free-a-sandbox-now)). Where the server offers
   `run.children.allow`, the owner of a live session also gets
   **Allow subsessions** (`run.children.allow` `on`), and the owner or an
   admin **Turn off subsessions** on a session that allowed them.
   **Leave a comment…** opens Details with the cursor in the note field. On
   a desktop layout, a right-click on Chat in the tile that carries the
   session's controls opens the same menu at the cursor, except over
   selected text, a link, an input, code, an image or a terminal, and on
   Shift+right-click, where the browser keeps its own menu. The desktop app
   has no menu of its own there.

Kill and Delete of a session with unfinished subsessions (live, not detached; the
store's sessions whose `parent_run_id` is this session) say "Its 2 unfinished subsessions
 stop too." Closing a session closes its subsessions with it.

**Open in editor…** (`open-in-editor.tsx`) is offered for a live session the
member may steer, by the same `allowed('steer', …)` question the session verbs
ask, and never on a phone (`phoneScreen`), which has no editor to hand the
session to. A paused session shows it disabled with **Resume the session first**. Its
dialog has a **VS Code**, a **Cursor** and a **Zed** button, each navigating
to that editor's deep link for the ssh host `<run-id>.aether` and the
checkout `/workspace`, then `ssh <session-id>.aether` and `cfd ssh-config` as
copyable commands for whoever has not set the host up. The item is
not offered for a session whose id is not one lowercase host label (`runHost`),
the only kind the links and the command are built from. The dashboard calls
nothing: the server authorizes when the editor connects
([terminal.md](../docs/terminal.md#ssh-and-editors)). The desktop app lets exactly
those three link shapes out of its window, with the host ending `.aether` or
`.cloudfield`.

The mode switch (`mode-switch.tsx`) is **Switch to Enhanced…** or **Switch
to Standard…**, shown only for a live session of an agent `agent.list` reports
as `switchable`. It confirms what happens, then calls `run.mode.switch` with
the lease the tab holds; while the switch runs the item and the state line
read "Switching to Enhanced…". The dashboard decides ahead what it can: with
`enhanced_installed` false the item reads **Enhanced adapter not installed ·
Set up** and opens Agents. A refusal's `data.reason` is kept for the session's
current status: `session_not_reported` disables the item with **Available
after the agent's first turn**, `adapter_not_installed` shows the setup
line, and `not_switchable` hides the item. Every error toast goes through
`errorSentence` (`lib/format.ts`), which drops the leading RPC method and Go
package names (`run.mode.switch: scheduler: `) and keeps the server's
sentence.

The Main view tab (`ChatHead` in `routes/run/header.tsx`) picks the view
that fills the chat card, the leftmost card of the
[workbench](design-system/workbench.md). It sits in the card's 34px head,
over a `--seam` line: a segmented `tablist` named "Main view" with an icon
and a word per main view, in `mainViews` order: Chat and Trace on an
Enhanced session, Terminal and Chat on a Standard one. The current part
sits on a raised highlight that glides to the next one picked. Arrow keys
move between the parts without switching; Enter, Space or a click
switches, and the keyboard stays on the part. `[` and `]` cycle the main
views on a desktop tile. A part's tooltip names where its view is when
another tile shows it, or "Closes the panels to show it" while panels
cover the card. A tile whose main view is a panel view marks no part. A
phone has its own header and tabs; see [Phone session](#phone-session).

A session with a pull request shows one of them before the primary action
(`pull-request.tsx`), and under **More** in a row under 560px or one that
folded it. The first that matches leads:

1. A tracked open pull request (below): the primary repo's, else the one
   with the worst checks, failing, then running, then the rest.
2. The newest open one the server recorded.
3. The primary repo's tracked one, else the newest.

The lead is `#412`, or `api#412` on a
[multi-repo session](#multi-repo-sessions), a link to the pull request on
GitHub. An open one adds the assistant's button and **Watch PR**, then,
when it is the tracked one, the state of its checks as a button, **2
failing**, **Checks running**, **Checks passed** or **No checks**, and
otherwise a muted **Open** or **Draft**. A merged or closed one adds only a muted **Merged**
or **Closed**. Failing wins over running, and running over passed. An answer
that failed part-way, or stopped at its limit of 100 checks, may be missing
some: it still reports a failure it saw, and otherwise reads **Checks
incomplete**, never passed. A row under 480px wide keeps the mark and the
failing count; **No checks** and **Checks incomplete**, which have no mark,
keep their words. A session with more than one pull request adds **+N PRs**
("+1 PR" for one), the number of the others, led by a failed mark when another repo's tracked one
has failing checks; it and the **More** item "All pull requests (10)" open
[Details](#details) at **Branch and pull requests**. **More** names the
lead as "Pull request #412" with its checks or state. An ended session
keeps its lead, read from what the server recorded. The panel is mounted
beside the header, not in that row, so a send waiting for control survives
the row leaving while the composer has focus on a phone. The tracked pull
request of each repo is read live (`routes/diff/publish-pr.ts`):
`run.pr.feedback` for the pull request from the checkout's branch on its
GitHub remote into the session's base branch, the same target the Publish
dialog fills in, or one a member typed into that dialog and found or opened
a pull request at. It asks once when the session page opens, every 60
seconds while the page is visible, after each push or creation in the
dialog, and at once on a `run.pr` or `git.branch` event for the session. The header and the [git card](#changes-view-and-publish)
share one poll per session however many of them are mounted. It re-reads `run.git.status` only when the answer says the branch or
HEAD moved. Both calls execute `git` and `gh` in the session's sandbox, so the
check state exists only while the session is `running` or `needs-attention`.
The board and sidebar show no pull request.
See
[Changes view and Publish](#changes-view-and-publish) for the panel the button
opens.

### Panels

Details, Browser, Changes, Files and, on an Enhanced session, Terminal open
as panels on the right of the main view instead of in its place. Each is a
chip in the toolbar's "Panels" group, pressed (`aria-pressed`) while its
panel is open in this tile, with an arrow while another tile shows it. In a
tile whose main view is one of these, such as one opened by **Open in its
own tile**, that view's chip stays in place, pressed and `aria-disabled`,
with the hint "Changes is this tile's main view", and the chat card's head
names the view before the Main view tab. The chips never fold into a menu;
as the [header row](#header) narrows they drop their words.

A link, a palette command or a board button that names one of these views
opens it as a panel too: beside the main view of the session's tab where it
has one, else in a new tab on Chat; opening a session from elsewhere so
adds a history entry. Opening or closing a panel of the session the focused
tile already shows replaces the current entry instead, whatever opens it:
its switch, a button such as **Review**, Chat's changes bar, a file path
link, the palette, or a localhost link that opens Browser. A switch between
main views, or a subagent opened, adds an entry. An entry that names a panel
also names the main view beside it (`&main=`), so Back and Forward return to
that main view with that panel open, unless another tab of the session shows
that main view: the panel's tab then keeps its own. A link's `file`, `line`, `column` and `diff` reach only the panel the
address names; the other panels get the session alone. Changes keeps the
repo its tab holds whatever opens it or brings it forward; only a pick in its
**Repos** strip, a file link, Back and Forward change it, to the repo they
name, or the primary repo when they name none.

Each session's open panels are remembered per signed-in member in
`runPanelMemory`, the newest 200 sessions, saved under `aether.ui` in
`savedRunPanels` by identity key. Opening, closing or detaching a panel
updates the entry, and so does opening the session's only tab, with the
panels it shows; closing the session's tab does not. A new tab of the
session opened with no view named, as from a sidebar row, a card title or
the next or previous session, or by Back or Forward to a session switched
away from, reopens the remembered panels the session still offers, never
its main view. One opened by a control that names a main view, such as
**Reply** or a Needs you button, shows that view alone, so the session then
remembers no panels. Before the session list loads, only a tab opened on a
panel reopens them, limited to Changes, Files and Browser. On a desktop, the first load of
saved state from before panels (`aether.ui` version 14) turns a chosen
Changes, Files or Browser view into a remembered panel, and a saved tab on
one of them, when no other tab of that session is saved, into a tab on the
session's main view with that panel open; a phone keeps its saved views.

On a desktop the panels are the cards of the workbench
(`components/workbench/`), placed, split, dragged, resized and expanded as
[workbench.md](design-system/workbench.md) describes. `layout.ts` holds the
layout maths with no React: columns of panel ids, the share of the width
the panels take, how the columns split it and how each column's panels
split its height, and the rules that stack columns that do not fit beside
a 380px chat, lay the panels over a chat that would fall under 300px,
cover all of it where under 240px would be left, and fold the least
recently used panels of a column too short to hold them at 150px each.
`useWorkbench` (`workbench.tsx`) keeps the state that is not stored: what
is expanded, a drag, the announcement. The panel bar and Layout menu are
`bar.tsx`; `routes/run/index.tsx` wires them to the session.

What sits where, and the sizes, is one layout for the device,
`runBench` under `aether.ui` (version 16 dropped the panel column's
`runPanelWidth`, `runPanelShares` and `runDetailsWidth`), and the layouts
saved from the Layout menu are `savedBenches`. Which of a session's views
are open is still the tab's `panels`, remembered as above; Details, a panel
of its own, is open by the device's `detailsOpen` in a tile alone and on
demand in a tile beside others or one too narrow for it beside a 380px chat,
and gives way to a subagent's inspector or Side questions beside a lone
tile. A panel open here but missing from the
stored layout is placed as opening it would place it. Every change a person
makes through the workbench stores the layout of the panels open in that
tile. A preset or a saved layout opens exactly its panels.

A panel's head carries its name (a grip under the pointer, to drag it),
**Expand**, **Move** and **Close**. **Move** lists Move up, Move down, Put
beside and Put below, then **Open in its own tile**, or **Open in a new
tab** where the tile area has no room to split the tile, which moves the
keyboard to the heading of the tile the view lands in and keeps the repo
picked in Changes. A panel dragged by its head or chip over another tile,
over the tile strip or within 24px of the workbench's right or bottom edge
is handed to the tile drag, which opens its view there, in a new tab, or in
a tile of its own split off at that edge. A layout from the Layout menu
leaves out the tile's own view and a view another tab holds. While panels
cover the chat they start under its head, so its Main view tab stays in
reach. **Close** moves the
keyboard to the panel's chip. Closed, Changes and Files stay mounted,
invisible and inert, so a Publish draft or an open file survives; a closed
Terminal stays mounted in the chat card, out of sight, so its shell keeps
running.

A resize drag writes each card's place to CSS custom properties on every
move and stores the layout once, on release. A window or tile resize
repaints the cards at once and commits the new size after 120ms without
change; what reads whether panels cover the chat waits for that commit.
While the [assistant](#assistant-panel) floats over the tile, the
workbench ends at the assistant's left edge, so both show. `TileArea`
tells each frame how far its tile's right edge sits from the area's
(`FrameTile.right`), so a tile the assistant does not reach keeps its
width. The Session tree, a subagent's inspector and Side questions open as
cards right of the workbench where room for 560px of chat beside a 320px
panel is left beside them, else as sheets.

A view shows once per session, so a panel opened into a tile leaves the
workbench. When that leaves the tile it came from too narrow for its chat
beside the panels still open there, those panels close too, so the tile
shows the view its tab names; panels that already covered the chat stay.
A phone has no workbench: the chat card is the whole view, each of these
views is a tab of its own, and the panels a tab keeps for a desktop are not
shown ([Phone session](#phone-session)). How the workbench moves is in
[Workbench motion](design-system/motion.md#workbench).

### Multiplayer controls

Enhanced sessions show who controls the agent's session and who watches it
(`routes/run/multiplayer-controls.tsx`), on every view. A desktop draws
`PresenceControls` first in the header row, on the tile that carries the
session's controls. It reads as a sentence with one action:

- The controller's `Avatar` with an accent ring, then who controls
  (`usePresenceSummary`): **You control**, **Bob controls**, **Nobody
  controls**, **Your other tab controls** (its title adds since when),
  with **(last known)** while presence is stale or failed. The holder comes
  from the run's `controller_member_id`, which the `run.controller` event
  updates at once. Only on a gateway without that field does it wait for the
  10-second presence poll, reading **Checking control…** until it loads and
  **Control unknown** if it fails; Details' **In control** row reads
  **Checking…** and **Unknown**, and adds **(last known)** when the words
  are stale.
- While the stream is not live, the amber connection word after a dot,
  which stands in for **(last known)** here and on the phone strip.
- `ControlButton`, or **View only** for a member who may not steer. A
  protected session adds its lock; otherwise the title and screen-reader
  text give the reason: a viewer, or another member's session in a
  workspace where only admins steer others'.
- The watchers other than this member and the controller, as one ghost
  button: an eye, up to three avatars and **+N**, or on a row under 832px
  the eye and a count. Its tooltip counts them as others watching, since
  Details' **Watching** row also lists you. It opens Details at the people
  card, which names everyone.

The group never narrows: its words neither wrap nor truncate, and a name
shows whole or not at all. The state line's reason and mode give way first;
then the header row folds the group in four steps, among its own parts
([Header](#header)):

1. The pile goes, and while the stream is down so does the action the
   connection word already rules out.
2. The words shorten to a form that keeps the name: **You**, **Bob**,
   **Nobody**, **Asking Bob**, **Bob has 6s**, **Bob asks**, or **Bob
   controls** beside the connection word or **View only**, so the name
   never reads as the one reconnecting or the one who is view only.
3. The words go and the ringed avatar stays, its initials and color saying
   who, with a countdown beside it (**has 6s**); with nobody in control,
   the action says it alone. With the stream down, or beside **View only**,
   the avatar goes too, since it would read as the one reconnecting or the
   one who is view only.
4. The countdown goes.

The countdown's digits each keep the widest digit's width, as the font has
no tabular figures, so a tick never changes what the row folds. The whole
sentence stays in the title and for screen readers.

A session that cannot be steered and that nobody else watches draws neither
the group nor its seam.

An owner alone sees none of it (`useSharedPresence`, the rule the phone strip
uses): with nobody else watching and no other member or tab in control,
using the message box takes free control. It appears when a teammate opens the
session, someone else or another tab holds control, the stream drops
(**Reconnecting** or **Offline**), or control or presence fails. A member who
does not own the session always has it, so **Release** stays reachable. An
owner alone who holds control releases it with **Release control** in the
header's **More** menu, which lists it only then.

`ControlButton` (`routes/terminal/control-button.tsx`) is one secondary
button shared by the header, the phone strip and a Standard session's
terminal toolbar. Its label is what a click does:

- **Take control** takes a free lease.
- **Request control**, while someone else holds the lease, sends
  `start` (`use-takeover.ts`). The hook sends `confirm` itself three seconds
  later, and the controller then has seven seconds to answer.
- **Cancel** (named "Cancel request") withdraws the request in either phase,
  as Escape does from anywhere on the page. Switching tabs or apps does not
  cancel; leaving the session does.
- **Release** gives control back. It is disabled while a teammate's request
  is pending, since a release then fails the request for both people with
  `session control generation is stale`; the dialog answers it.

A press within 500 ms of the last one is ignored and a held Enter does not
repeat, so one gesture never both requests and cancels. While a request is
pending, an accent diagonal fill sweeps across **Cancel** over the first
three seconds and clears for the decision. The requester's sentence reads
**Asking Bob for control**, then **Bob has 6s to answer**, then **Waiting for
the server’s decision…** at the deadline; the session's
polite live region says each phase once. The holder's sentence reads **Ana
asks for control**, its disabled **Release** fills red, and a 2px red line fills along
the header row's bottom edge (`progressbar` named the same); under reduced
motion the fills are full at once. When your own other tab asks, every name
reads **Your other tab**. A denial is a muted status line, **Your request for
control was denied.**; any other refusal is the server's error after
**Control request failed:**.

Control, stream and presence failures are lines under the row
(`PresenceErrors`).

A phone renders `MultiplayerControls`, a strip below the view tabs on
Chat, Trace and Changes. It shows the controller and every watcher
with their member name and `Avatar`, protection, the desktop's sentence
and `ControlButton`. A local lease acknowledgement takes precedence
over polled controller metadata; the controller's name remains visible
beside **You control**. **Your other tab controls** appears when
`run.room.status` names your member with a `control_session_id` other than
this tab's: another tab, device or `cfd attach`; its title adds the lease's
`acquired_at`.
**Multiplayer** still opens Details for shared notes and run facts.
The strip is one row whenever the controls fit beside a 6rem roster. Only
when they cannot, as with
**Protected** and a connection word, do the controls wrap to a second line
rather than overlap the roster. The roster takes the space left between
**Multiplayer** and the controls and scrolls horizontally in a `FadeStrip`
rather than replacing names with a count, so a watcher cut at an edge fades out;
below a 34rem strip it shows avatars with the names kept for screen readers,
and below 30rem **Multiplayer** keeps only its icon. The controller summary
truncates at 12rem instead of wrapping. Offline or
failed presence reads mark the retained roster **(last known)**. Control and
presence failures stay beside the action rather than inside a closed composer.

ACP control uses the same server-timed request, seven-second holder dialog,
cancellation and server acknowledgement as Standard sessions. Streaming updates
do not cancel a request; a dropped stream does, since the server cancels a
pending request when either side's stream goes away, so the store forgets it
on any state but live. Explicit control choices and revocations stop
automatic acquisition for the open stream; release carries the current lease
generation. Takeover denials belong to the requester, not the holder.

`MultiplayerControls` renders `ControlLight` (`components/control-light.tsx`)
as the strip's background, and `TerminalPane` renders it behind the agent
terminal's toolbar. The light is a tint, not a texture: the control colour
fading from `--tone-soft` at the bar's right end to `--tone-wash`, and it
does not answer the pointer. A rule on the light's siblings turns
`text-muted` on the bar to `--text`. The tint is clipped from the left by
`--control-reach`, a registered `@property` number (1 empty, 0 full), so it
is revealed from the right edge, where the control button sits. The
acquisition, release and takeover animations drive `--control-reach` and
`color`; once acquisition settles the light holds still. During a hold
`--control-hold` moves a 4rem gradient mask that fades the `--control-light`
tint out and a red copy in. In
Enhanced sessions its appearance follows the acknowledged ACP lease, not the
unused agent terminal's history or connection state, and it shows on every
view that shows the strip; a desktop tile draws no light for an Enhanced
session. Voluntary release retracts it; takeover
feedback requires an explicit revocation matching the held session and
generation. Disconnects, permission loss and other fencing return it to
neutral immediately. The shared component supplies acquisition, holder
progress, takeover loss and reduced-motion behavior.

### Chat view

The Chat view (`session-view.tsx`) is the session's conversation: what was said
to the agent, what it did and asked, and the session's notes. It is a `virtua`
list in a 736px column over `rowsForRun` (`store/sessions.ts`). The list
remounts on every switch between sessions, so each session's measured row
heights are kept in a module-level map with the keys of the rows they were
measured for, until the session leaves the store. A Chat that mounts with
those same rows starts from the kept heights and paints its first frame at
its final scroll position; with any other rows it measures again. For a Standard
session the rows come from the session's `run.agent`, `workspace.timeline`,
`run.status` and `run.review` events (read with `workspace.timeline` filtered by session and type,
then kept live by sync), room messages, the session record and its pending inputs:
`user` (a message to the agent with its delivery word), `note` (the owner's
own question as a Notes thread row, without the thread's own arrival motion;
`comment` messages get no row, they are stickies), `steps` (consecutive
tool calls in one closed block, "Ran 3 commands and read 2 files", expanding
to verb-first steps), `request` (an agent request reads "Answer in
the terminal." with **Open terminal**, or "Answer it from the agent's
session." when the session has no agent terminal; a teammate question offers
**Reply**, the owner's own question is a plain message), `event`,
`finished`, and while the session works with no pending input a `live` row (the
session's `toolActivity`, "Reading src/billing.js", else its state label such as
"Working" or "Waiting for agents", with that state's mark, which slides only
while Working) and a
`terminal-note` row, **Live detail is in the Terminal.** with **Open
terminal**. An "Agent report" event is dropped while the report's agent
message is shown. Request titles and that copy live in `lib/run-requests.ts`, shared
with Details. A timeline message that matches a room message is shown once.
**Show older messages** at the top pages room history back 100 messages at a
time, and a failed history read shows the server's error with **Retry**. The
log keeps the last 2,000 events: the first read pages backward from the log
head (`workspace.timeline` with `newest: true`, then `before_seq` set to the
previous page's `older_seq`) and stops there, and a later read resumes forward
from `next_seq`, which a backward page sets to the head. The list is
`role="log"` with `aria-live="off"`, and each row carries
`aria-setsize`/`aria-posinset`. The docked composer ("Message the agent",
**Send**) posts a room `steer_request` with the lease the tab holds; its rules
are in [Session control](../docs/terminal.md#session-control). A refused send or image upload
shows the error above the textarea (`role="alert"`, **Dismiss**); Details
shows only the failures of its own actions. Details' **Agent messages**
section ends with **Hide from Chat** (**Show in Chat** once hidden),
which drops those messages from the timeline; the choice is per session, in
`hiddenAgentMessages`, until the page reloads. `Esc` in an empty composer focuses the list's
viewport; the next `Esc` is the session's `leave-run`.

The Chat composer is the same height in every [tile](#session-tiles),
focused or not, so focusing a tile moves nothing in its Chat. Trace keeps
the whole composer, as Chat does. A tile on Changes or Files docks a
one-line field under a seam: a draft's first line,
"+N lines" when it has more, and a **Send** icon, for an
Enhanced session this tab may steer, while the session's Chat is not on
screen (a Chat that panels cover all of counts as not on screen), no
request is pending and the agent's stream is live. It opens to
the whole composer on a click or `c`, stays open when the tile loses focus,
and folds on `Esc` in an empty field. For 400ms after
it opens, or until the pointer moves, its toolbar takes no press: the second
press of a double-click on the field opens no menu. A Browser or Terminal tile has none, so the page and
the terminal keep their height.
`c` goes to the session's Chat composer when Chat is on screen, else to this
field, else it opens Chat. The header's **Reply** always opens Chat.

The composer fills the Chat pane with 16px gutters on both sides; on wide
screens, opening Details narrows the pane rather than overlaying the composer.
Its focus highlight follows the outer border around the textarea and attachments.
Transcript rows retain their 736px reading width.

Open `comment` room messages show as a floating sticky rail in the pane's
right gutter (`session-notes.tsx`), not as transcript rows: stacked oldest first,
236px wide, 20px from the top, right and bottom edges, each card rotated a degree
off the last, and not scroll-linked to the rows above it; the rail scrolls its own
contents instead of growing past the pane. A card still being sent shows "Sending…"
in place of the time and an **Assistant** badge or "(ChatGPT connector)" after the name,
the same as a thread row, and its Complete and Delete stay disabled until the
saved copy, under its server id, replaces it. A check completes a
note: red strokes scratch across its text, the text dims, then the card fades
and collapses; an X deletes it the same way with no scratch. Both buttons show
on hover, focus, or touch and need the note's author, the session's owner, or
an admin; there is no undo. A screen reader hears "Note completed." or "Note
deleted." once the server accepts. When the Chat pane is below 1248px wide
(Details or a narrow tile can do that), the rail becomes a strip above
the composer, "N notes ▴", that opens the same cards above it within its own
bounded, scrolling list so expanding it cannot push the composer out of view,
and Details keeps listing open notes as it always did. At 1248px and over,
while Chat is the active view, Details drops that list - the rail already shows
the open ones - and keeps only the open notes that mention someone, which a
mention opens there, the composer and a "Done" history of completed
notes; switching to Terminal, Changes or another view, the rail no longer shows,
so Details lists open comments again. `question` notes are never stickies; they
keep their row in Details and **Reply**. A refused completion or deletion
restores the card with the server's error and **Retry**; if the server answers
after the 5 second deadline, the late refusal replaces the "did not answer"
text with its real reason. If another member already completed or deleted
the note, the card shows the error without **Retry**, and **Dismiss** removes
it.

The subagents bar (`agents-bar.tsx`, a `region "Subagents and workflows"`)
is an item of the composer's tray in Chat at every width, and
is absent until the session has a subagent or workflow. It lists every one
the main agent launched, and any whose launch is not loaded; a workflow is
one row. Its item reads the launch step's summary ("3 subagents and 1
workflow · 2 running, 1 failed"), or the count alone in a composer under 520px. It starts collapsed
(`expandedRows[runID]['agents-bar']`, not persisted). Expanded, at most
192px tall (30% of the viewport on a phone), each row shows the mark, the
label, and the state with its elapsed time, or `3 of 8 agents done` for a
workflow that reports rows. Running rows come first, oldest launch first,
then failed, stopped and the rest, each newest first (`topAgents` in
`store/subagents.ts`, which returns one string so the bar re-renders only
when a row's state changes). A row opens the subagent inspector; the open
one carries `aria-current`. Once every one is done the bar leaves a
finished or ended session; the transcript's cards and the Session tree
still list them.

The to-dos bar (`plan-bar.tsx`, a `region "To-dos"`) is the tray's item
in an Enhanced session's Chat and shows the main agent's
to-do list, `state.plan`. Folded, it shows the Sliding tiles (`working` and
sliding while an entry is `in_progress` and a turn runs, else a list icon in `icon-faint`), "To-dos 2 of 5"
(completed of all), and the current entry: the `in_progress` one, else the
first not completed; under a 520px composer only the count. Open, the item drops the entry and the whole list,
never folded, opens upward, at most 192px tall (30% of the viewport on a
phone), scrolled once as it opens so the current entry sits mid-box. Only
the `in_progress` entry (`aria-current="step"`) is full contrast; done and
pending entries are muted behind a check or an empty circle. Its open state is
`expandedRows[runID]['plan-bar']`, not persisted. It is hidden while there
is no list, once every entry is completed, and once the session is
finished or ended. `state.plan` arrives in the subscribe ack; after that,
`advance` in `store/sessions.ts` replaces it with each main-agent `plan`
item (one without `plan_parent_id`): an emptied list arrives without
entries and clears it, a `truncated` item that lost its entries leaves it,
and a `reset` item clears it.

The changes bar (`changes-bar.tsx`) is the tray's trailing item, "14 files
+612 −140" (named "14 files changed +612 −140"), and **Review**. The tray
(`session-tray.tsx`, `data-slot="composer-tray"`) sits in the composer's
shell under the message box: the working branch with Copy, then to-dos,
subagents and changes, on a grid whose first row holds the open list and
the second the items. Opening one item's list closes
the other two (`toggleSessionBar`, `session-bars.ts`), since three open
lists are taller than a phone, and the list opens above the items, so no
item moves. It counts the session's whole worktree against
its base, the Changes view's **All changes**, so edits made by shell
commands count too. Its source is the newest `run.diff`
stat set. Until the page has received one live, it reads the newest with
`workspace.timeline` (`types: ["run.diff"]`, `newest: true`, `limit: 1`)
on load and again whenever the connection returns, since the page may hold
no replay cursor yet; after that, a resumed event stream replays any it
missed. It starts collapsed and stays expanded per session
once opened. Expanded, it lists each file with its status letter and
`+a −d`, at most 192px tall (30% of the viewport on a phone). A file opens
the Changes view at that file; **Review** opens its **All changes**. A
`truncated` snapshot shows no line counts, because they are only a floor.
A snapshot with `not_current` hides the bar; a failed callout above the
composer (`ChangesNote`, so the message box does not move) reads
"Diff not current since 14:02: " and the server's error, with **Review**,
until a snapshot succeeds; under it, `not_current.reported`, the error a
session's VM gave for its failed snapshot, follows "Reported by the
session:" as plain text in muted monospace in its own element (`SessionReported`). The phone
header's Changes tab says "not current"
in place of its totals. The bar is hidden while nothing has changed and once the session is merged or
abandoned, which removes its checkout, and while the Changes
[panel](#panels) is open beside Chat in the same tile; a
failed read shows the server's error with **Retry** in that callout. Conversation rows carry no file lists: each edit's diff stays in its edit step.

For a session with `acp: true` (Enhanced, or Background over ACP) the rows come
from its [session item log](../docs/enhanced-sessions.md#instructions-and-the-session-log) instead.
With no conversation rows or older-history control, the pane shows a
decorative, low-contrast Cloudfield mark above the session's title, workspace, agent
and mode, branch, owner and creation time. The title and each metadata row
are centered in the conversation pane, including when long metadata needs
scrolling. The overview gives way to the conversation as rows arrive. History
errors and their **Retry** action remain visible above it; the overview does
not imply that the agent is connected. While the stream first connects, a
session with nothing held shows neither the overview nor the people's
messages: after ~200ms a skeleton of three exchanges stands in, announced as
"Loading the conversation…". It gives way to the conversation, or to the
overview when the replay holds no rows or the first connection fails. A
session switching mode opens no stream and shows the overview.

Screenshots with fixture data: [desktop](media/acp-session-desktop.png),
[phone](media/acp-session-phone.png),
[history error](media/acp-session-history-error.png).

`useAgentTerminal` subscribes the session to `/ws/acp/<session>` while the session is open
and not `switching`; `store/session-stream.ts` owns the socket
(`lib/acp-stream.ts`: the events feed's backoff and `onWake`, `after_seq`
resume, an immediate resubscribe on close 1012, a final stop on 1008 or a
`-32602` refusal) and the controller id, so the lease and timed takeover
frames work as on an attach and switching views keeps the stream. The tab asks
for the lease once it has shown Session and the stream has acked, when the
terminal would (the owner, not a phone). A refused
automatic request shows no error: it retries with backoff while the holder is
the viewer or nobody, and again when `run.controller` reports the lease free.
Leaving the session page, by navigating elsewhere in the dashboard or by closing
or reloading the tab, releases a held lease before the stream closes, so a
reload takes it straight back. Navigating away waits up to 2 s for the release's answer, because the
server commits it on the stream's context. Closing the stream resets the
session's stream and lease state. Frames go through `batchNotifications`, so a
burst re-renders once per frame. The client holds the ack until the `replay`
items it announces have arrived and applies them together, so a conversation
never paints half loaded or shows a finished turn as live. A stream that closes
mid-replay drops what arrived, and the next subscribe replays it again.

An ack or history page's `truncated_before` displays the expired-prefix
boundary. The page's `oldest_seq` stops older-page requests at the actual
retained boundary. A same-epoch reset preserves the ack's authoritative
pending approvals and expiry metadata; it cannot synthesize missing frames.
An expired full-item request shows the server's error rather than empty detail.

The `sessions` slice keeps each session's `AcpSession`: items grouped into
turns (`store/session-rows.ts`), the ack's live state (turn in flight,
pending requests, config options, commands, auth, steering), the lease and
the stream state. A `reset` frame or an ack with `oldest_seq` starts the
timeline over. Scrolling within three viewport heights of the top
automatically pages `run.acp.history` before the oldest item held, 1000 items
at a time, along with older room messages, and repeats until that much is
loaded above the viewport or history ends. A page shorter than the request
does not end paging, so a server with a lower `limit` cap still pages to the
start. If the loaded rows do not fill the viewport, paging continues until
they do or history ends; that paging keeps a view that follows the newest row
following. Inactive views and failed reads do not auto-page;
failures keep the server's error with **Retry**. While older items remain, a
room message or agent message from before the oldest item held stays hidden
until the items around it load; a message the agent has not taken yet always
shows. A page can merge into the first loaded row and change its key (a block
gaining the person's message that starts its segment), so the list matches
rows by key from the end. A step's open or shut choice is stored under the
step's own id, so it outlives that change.
While every row below the top visible one keeps its key, it anchors the page
from the end. That keeps the distance from the end, which moves with any row
that resizes below the reader, so an unpinned view also restores the first
visible row that survives, by key and offset; that alone places the view when
live rows arrive with the page. A view at the end follows the newest row, also
while a streamed reply grows its row in place; only the reader's own scrolling
stops it. A closed
turn's rows are derived once and kept; only the open turn re-derives. At most
three sessions stay whole; the least recently
opened others keep their newest 200 items. Rows: `user` (a
right-aligned bubble; the author shows only when it is not the viewer or the
message came through a connector, and the session's appended instructions hide
under its task; **Copy the message** before its author and time shows on
hover or focus, and always on touch), `steps`, `assistant` (markdown through
`react-markdown` and `remark-gfm`, split into blocks with `marked`'s lexer so only the streaming
block re-renders; code in a streaming reply is highlighted with the Lezer
languages once its block is complete, when another block follows or the reply
ends), `live`,
`event` (a wake, a new agent conversation, or a notice outside a block),
`finished` and `agent-message`.

`turnRows` splits a turn into segments at each person's message, wake and
new agent conversation (`store/session-steps.ts`). In a segment, the agent's
prose stays in the conversation as `assistant` rows, and the work between
two pieces of prose (thoughts, tool calls, plans, subagent launches and
answered requests) joins one `steps` block. The prose after the last block
is the answer. A turn's `cloudfield-internal report` call (or `aether_report`
tool) joins the block before the prose it follows, so a reply written before
reporting, as a Background session writes it, stays the answer. A segment without work,
such as `ping` and `pong`, has no block. The
block's header names the work ("Read 12 files, ran 5 commands and edited 3
files") with up to three tool icons, failures, to-do progress ("To-dos
2/5") and tools still running. While the turn is open and the stream live, the header carries the
live state instead: the state's mark, "Running npm test", "Waiting on 2
subagents", "Waiting for your approval: <command>" (or "Waiting for your
answer") in the needs-you colour, else "Working", with the seconds since the
block's work began: the segment's start for its first block.
A turn whose newest row is not a block keeps the `live` row. Steps sit on a
rail: thoughts (a two-line preview that expands to the whole thought), lookups
(consecutive reads, searches and fetches as chips; a chip for a file in the
checkout opens Files,
a page chip a new tab; four, then **+N more**), tool calls (the command, the
edited path with `+a −d`, or an MCP tool's name; a spinner and seconds while
running, the duration, **Failed** or **Exit N** once returned, and "Waiting
for approval" while its permission is pending), the to-do list ("To-dos
2/5") as its segment last updated it, with each entry's state, subagent cards, answered requests, notices and mode changes. A tool
step with detail expands to the command and output tail (the last 40 lines;
**Copy the output** copies all of it, and a copy without clipboard access first
shows every line so the selection holds them), a `DiffBlock` per file, or its **Input** and **Result** (JSON highlighted, ten lines until
**Show all**, which a copy without clipboard access also opens so the
selection holds every line); a body cut to fit the wire is read whole with `run.acp.item`.
A block over 40 steps shows its first 5 and last 30 around **Show N more
steps**, which then reads **Show fewer steps**.

A block is open while it is the newest row of an open turn, or while a
subagent in it runs, and shuts once the agent writes after it or the turn
ends; the viewer's own choice for a block or step
(`expandedRows`, kept until reload) wins. Those defaults, and how much of a
growing block folds, change only while the view follows the newest row and
focus is outside the block, so nothing moves under a reader scrolled up or a
keyboard in the block. An open block's steps and details splice into the same list after its
header, so they virtualize. The answer's footer keeps the turn's outcome,
**Finished in 12s**, in view; its time and **Copy the reply**, which turns
to a check, show on hover. A turn that ends **Cancelled** (stop reason
`cancelled`), **Interrupted** (`interrupted`, a turn a restart or lost
connection cut off) or **Stopped**, or ends without an answer, gets a
`finished` row with its mark instead, matching the session reasons `turn
cancelled` and `turn interrupted`. Rows that arrive while the view is open
rise in, at most eight at a time, and a streaming answer's new blocks fade
in from a blur above the sliding Working mark; a first load, a replay and a history
page do not animate. A person's
message is matched to the room message that carried it for its author. While
older items remain and the same text was sent more than once, a delivered
room message sent within the loaded items, before the row, is matched first.
One not in the log yet shows its delivery word. One polite `status` region
announces a new request, a finished turn and a state change. The row
components (`components/ui/timeline.tsx`, `steps.tsx`, `session-blocks.tsx`,
`markdown.tsx`, `components/messages/message-row.tsx`) serve both modes.

A subagent is the agent that Claude Code's `Agent` or `Task` tool launches,
that another agent announces as an ACP child session, or that a fallback
launch call names; a dynamic workflow is its `Workflow` tool. A launch card is any call with `tool_call.subagent`, or a
Claude `Agent`, `Task` or `Workflow` call. Their items carry a parent link
(`parent_id` in [`internal/acphost/items.go`](../internal/acphost/items.go)), and
`store/subagents.ts` keeps them out of the conversation. Each session holds
an index keyed by the launching tool call's id, with the call's latest
snapshot, the subagent's own items, nested subagents, tool count, latest
activity, and start and settle times. `acpFrames` and `acpOlder` update it
incrementally; a history page that arrives out of order prepends, and a
reset starts it over. Only the turns' own items reach `turnRows`, so a
child item re-renders its card, not the conversation. A launch call
becomes a subagents step, and consecutive launches share one step:
"3 subagents · 2 running", expanded by default. Each card shows a status mark,
the description, the subagent type, the tool and nested counts, and the
elapsed time. A running card shows its latest activity, a settled one the
first line of its report, without Markdown marks. The state comes from the
launch call: `completed` is done, `failed` failed, a call still open when its
turn ended and silent since is stopped, and a call whose snapshot is not
loaded is unknown. Elapsed time counts from the call's opening snapshot, so a
card whose replay starts after it shows none until history reaches it. A
Workflow call, or an Agent call with `run_in_background`, completes as soon
as its work starts. When the call carries `tool_call.task`
([`internal/acphost/items.go`](../internal/acphost/items.go)), the card follows
the task: running, then done, failed or stopped, with elapsed time to the
snapshot that settled it, and a settled subagent card's report is the first
line of the subagent's last message. Without it, the card reads "Launched in the
background", and running once a child item is logged after the call
completed. The launch acknowledgement is never shown as a report. A workflow card lists the subagents whose items name it as parent.
A workflow is labelled with the name it reports (`tool_call.task.workflow.name`),
and a type equal to the label is not shown. While its call carries agent rows,
its card adds `3 of 8 agents` and its second line reads
`Phase 2 of 3: Fix · 2 running` (`2 running · 3 queued` without phases),
`8 agents finished`, `1 of 8 agents failed: <first error line>` or
`Stopped with 2 agents not started`.
A subagent whose launch call is not loaded, or was trimmed, shows its card at
its first held item until a history page brings the launch; without the
call its state is unknown. When the session state lists a live subagent or
workflow task that no held call started, the Chat and Trace views page
`run.acp.history`, up to five pages, until one does or history ends: a reload
replays only the newest 200 items, and leaving a session trims it, either of
which can drop a launch that still runs. A launch id seen again after
its call settled names a new subagent, keyed `<id>@<seq>`. While the main
agent only waits on its subagents, the live steps header reads "Waiting on 2
subagents". A fallback launch shows a card with no nested items;
an agent with neither child sessions nor a launch call renders as before.

A card opens the subagent inspector (`routes/run/subagent-inspector.tsx`)
at `?agent=<tool call id>`. While the session's row holds 448px for it plus
`minReadableWidth` (560px), it is an inline aside that replaces Details
while open; narrower, it is a side sheet, and a bottom sheet on phones.
Until the row is measured neither renders. An inline inspector that loses
that room to the assistant docking beside the session closes instead of reopening
as a modal sheet over it, and focus stays in the assistant
(`replaceRouteKeepingFocus` in `components/shell/center-view.tsx` skips the
focus move to the session heading). Losing the room any other way, such as
showing the sidebar or narrowing the window, reopens it as the side sheet. It shows breadcrumbs back to **Chat** through nested
subagents, **Previous subagent** and **Next subagent** among siblings, and
**Close subagent**; `Esc` closes it before it leaves the session. Stepping
between siblings and closing replace the history entry, so Back does not
reopen it. Below them,
one virtualized list holds the prompt (`raw_input.prompt`, read whole with
`run.acp.item` when the item was cut; a launch input over the log's
16 KiB raw limit is kept cut, so the prompt reads as unavailable), the
subagent's transcript through `turnRows`, `flattenRows` and `TimelineRow`
with every block open, and its report (the completed
call's text content). Until a known subagent's launch call is loaded it pages
`run.acp.history`, at most five pages, then offers **Load earlier history**;
an id the loaded history does not name pages only on that button. A failed
page, or a failed read of the whole launch item, shows the server's error
with **Retry**.

A workflow's agents report rows, not items, so its inspector shows the
workflow view (`routes/run/workflow-view.tsx`, a plain scrolling list) in
place of the transcript:

- A stat row over the rows the server sent (**Agents done** `2 of 8`, then
  each other state that is not zero, then **Tokens**), a 4px bar of the
  done, running and failed shares, one note that workflow agents report a
  status and a short result, and the number `omitted` past the server's
  100 rows.
- The rows, grouped by phase in a step list: each phase shows its number,
  or the working, failed or done mark once an agent runs, one fails or all
  are done, then its title and `1 of 3 done` (`Not started` while the
  workflow runs and the phase has none); rows whose `phase` matches no
  phase come first without one.
- Each row, a ringed box: status mark, label, type, duration or running
  time, `attempt N` from the second attempt, and a second line by state: the last tool and its
  summary, the first line of the result, `Reused a cached result`, the
  error, `Queued` or `Skipped`. Once the workflow's task is not running, a
  row still running reads `Stopped` and one still queued `Not started`
  (`workflowRowState` in `store/subagents.ts`).
- A row is a button with `aria-expanded`; open, it shows the model, tool
  call and token counts, the prompt preview, and the result as Markdown or
  the error verbatim. A failed row starts open. Folds are
  `expandedRows[runID]['wf:<tool call id>:<row index>']`.
- **Log / last N lines** (the last lines the script logged) and **Script**
  (`raw_input.script`), both folded.
- An empty state before the first row: **Starting** (`Agents appear here
  as the script launches them.`), or **No agents** (`This workflow launched
  no agents.`) for a settled one. A settled call with no `task.workflow` says it was recorded
  before per-agent progress, and its script starts open.

A call cut for the wire carries each row's label and state without
previews, so the card and the bar keep their counts. The open inspector
reads the whole item with `run.acp.item` on every snapshot and lays the
cut rows over the last whole ones in between.

A tool call snapshot logged in a later turn than the call's first, as
when a call outlives its turn, joins that first turn and keeps one row.

A path the agent names opens that file in the session's
[Files view](#files-in-a-session): in an answer's, narration's or thought's prose
and inline code, in a tool step's command and output tail, and in a
`DiffBlock`'s caption. A Markdown link whose target is a repository path
opens there as well, where it used to open a dead address in a new tab. A link to a
same-origin dashboard route (`?run=<id>`, `?page=...`) opens in the app
(`OpenRoute`, which the assistant panel supplies so its phone sheet closes
too); any other link opens in a new tab. A notice's description is plain
text except `[text](?<query>)` dashboard links (`LinkedText`), which open
the same way.
Fenced code blocks, a person's own messages and the entry labels, which
toggle their detail, are left as text.

A `turn_start` with `autonomous` is a turn the agent ran with no prompt
(Claude Code reacting to a finished background task). It opens a turn as a
prompt does, so its rows, `live` row and **Steer**, **Queue** and
**Interrupt** work the same. The ack's `state` carries `background` and
`tasks`; `advance` (`store/sessions.ts`) updates them from items newer than
the ack's `seq` only, so a replay of older items cannot bring back tasks the
ack no longer lists. A `background` item replaces `tasks`, and with no turn
in flight sets `background` while a task `holds` or a `follow_up` is owed;
one with no tasks and `stop_reason: "interrupted"` clears them. A turn
boundary sets `turn_in_flight` and, at `turn_end`, `background` from the held
tasks. `backgroundWait` returns the live tasks while the stream is live,
`background` is set, no turn is in flight, and the session is `running` or
parked `stalled:` or `needs input:`. A `running` session's wait adds a `live`
row reading "Working in background" when only a follow-up is owed, or
"Working in background: N tasks" with N held tasks.

The Enhanced composer (`routes/run/composer.tsx`, state in
`composer-state.ts`) sends with `run.inject` and the lease; its send slot reads
**Send**, **Steer** and **Queue** side by side (a turn is running, the box
holds text and the agent advertised steering; the one `Enter` does is ink,
**Queue** while `Mod+Shift` is held), **Queue** alone (no steering) or
**Resume** (a paused session). **Interrupt** (`run.acp.cancel`, a turn is
running) and **Stop waiting** (`run.acp.cancel`, while `backgroundWait`
holds, including a wait that stalled or shows a question) sit in their own
row above the box whatever it holds, except on the collapsed docked box. **Stop waiting** ends the
wait and parks the session `turn cancelled`; the agent's background tasks keep
running, and a later follow-up opens a new autonomous turn. With text typed
during that wait the slot is **Send**, which starts a turn, so a reply to the question still
goes out. `Enter` does what the slot says and nothing without text or
images, `Shift+Enter` adds a line and `Mod+Shift+Enter` queues; on touch only
the slot's buttons send. With the box empty or the caret at the very start,
`ArrowUp` fills the box with the last prompt you sent in this session and each
further press the one before; `ArrowDown` steps forward again and, past the
newest, restores what you had typed. Anywhere else the arrows move the caret,
so a wrapped draft is never replaced. The walk uses the prompts as they were
when it started, and any edit ends it (`composer-history.ts`). `Enter` is a plain key, which the shortcut table stands down
for inside a field, so the textarea answers it itself through `isPress`; the
binding stays registered so the shortcuts reference lists it. A key still composing in an input method
never sends. The shared upload state in
`composer-images.tsx` accepts file selection, native file paste and drops,
and attaches again the images of a message copied from the transcript: each
thumbnail has an empty alt, so the copy carries no "Attached image" text, and
a `data-message-image` attribute naming its run, message and index, which the
paste downloads through `api.roomImage`. Images without that attribute, such
as ones copied from other sites, are ignored, and a failed download shows
"Could not paste the copied image:" with the error. It enforces the
eight-file limit and uploads PNG, JPEG, GIF and WebP through
`terminal.image` and every other file through `terminal.file`, one at a time
and stopping at the first failure. A file over its limit (8 MiB for an image,
64 MiB for anything else) is refused before it joins the draft, naming the
file in the alert; the rest of the batch still goes up. Enhanced
sends pass text and ordered attachment references separately through
`run.inject`; the server resolves images into ACP image blocks and other files
into `resource_link` blocks. Attachment-only messages are allowed, incomplete
uploads block sending, and failures preserve the draft and previews.
`prompt_images` from the ACP snapshot gates sending a message with an image
(`hasImages`), not other files.

Attaching has three surfaces over the one draft. Above the field,
`composer-attachments.tsx` draws one compact chip per file: a 40px thumbnail
for an image (an object URL, revoked when the file goes), an icon with the name and size for any other file, and a state
mark - a spinner while it uploads, a check that shows for a second once it
lands, a failed mark with "Not uploaded" when it did not. Under a fine pointer
the **+** (**Attach files**, `composer-dropzone.tsx`) opens a popover holding
the drop zone, one row per file and a footer. Clicking the zone or pressing
Enter on it opens the file chooser, and a file dropped on it is attached; its
hint states the real limits. A row reads size and **Waiting**, **Uploading…**
(with an indeterminate 2px bar: the upload is a single request with no byte
progress) or **Attached**, or the failure reason beside **Retry**. Uploads run
in order, so a failure marks the first unattached file and the rest read **Not
uploaded**. **Remove** is disabled while an upload runs, because it cannot be
cancelled. The footer counts "Uploading n of m" with the bytes already
attached, then "n files attached", or "n of m attached" with **Retry**, and
**Clear** empties the draft once nothing is uploading. The popover stays open
while files upload and reads the draft store, so a remounted composer shows
the same rows; closing it with files attached returns focus to the field unless the viewer clicked into another control, which keeps focus. Rows animate only for changes seen while the popover is open: a reopened popover replays nothing. A
coarse pointer skips the popover: **+** opens the chooser directly and the
chips carry the progress.

Dragging files over the Chat pane shows a translucent dashed veil with a solid
card in its centre reading "Drop to attach n files". The conversation and
composer use the same drop target, with the composer's current capacity and
disabled state. The docked composer shows an opaque veil over its frame with
the upload icon beside the label on one line. Text and link drags are ignored.
The veil takes no pointer events, so the field keeps its caret. A refused drop
reads "At most n files fit", "Uploading…", "At most 8 files" or "Files cannot
be attached now" (the cursor then shows no drop). `useFileDrop` in
`web/src/lib/file-drag.ts` counts file items and tracks enter and leave events
so movement across children keeps the veil visible. It stops events from the
popover's zone before they reach the Chat pane. A drag over a dialog or
popover opened from the chat, such as the image viewer, is not a drop on the
pane. Folders are not walked:
a dropped folder fails as a file with the browser's own read error. The Session
view and Home both call `useRefuseStrayFileDrops`, so a file dropped outside a
target does nothing instead of replacing the dashboard with that file.

The timeline rows and both composers share `sessionColumn`
(`session-rows.tsx`): the 736px column with 16px gutters, so message text and
the message box line up at every width. The box (`rounded-composer`, 14px)
holds the textarea above one footer row: attach, **Insert a template**, the
agent's mode picker, one picker for its model and effort that reads
`Fable 5.2 High`, the context meter, and the send slot
at the end, with the dictation mic (see [Dictation](#dictation)) just left of
it. The Standard composer's row has attach, **Insert a template**, the mic and
Send (or **Ask** for a side question). **Send** is a
square arrow, also while a turn runs and the box is empty, disabled and named
for what `Enter` will do; the other states show their words. Nothing sits
under the box, so it never moves: what a send does, such as a suggestion's
45-second delivery, is the send slot's tooltip and the box's screen-reader
description (`ComposerHint`). The draft notice sits above the box, and so
does the reason a held `/btw` draft is not sent while side questions are
unavailable, since a disabled **Ask**'s tooltip never shows on touch or to
the keyboard. A footer too narrow for
one row fills its last row first (`wrap-from-end` in `index.css`): the send
slot's row takes the controls before it and the first ones move to a row
above, so the slot never sits on a row alone. The context meter shows the agent's last ACP `usage_update`
(`state.usage` in the snapshot, replaced by each `usage` item) as a share of
its context window, and is a button that opens the **Context window** popover
(`routes/run/context-window.tsx`); hovering it shows the token counts. An agent
that reports no usage shows no meter. The popover holds the model, the tokens
used (it counts to each new report, and jumps under reduced motion), a percent badge
that turns `state-needs-you` at 90%, a 24 by 9 grid of 216 cells, a legend, and
a footer with the tokens left, or by how much the window is exceeded. The agent
reports only used and total tokens, so the grid has only what they imply: used
and free. When the Chat view still holds the turn before the newest one that
reported, and the window grew since, used splits into **Earlier context** and
**Latest turn**; after a compaction or once that turn is trimmed it is one
**Used** row. Pointing at a legend row or a cell dims the other cells and
swaps the headline and footer to that row; touch and a single category skip
this. **Conversation cost** shows only when the agent reported one. The single
`role="meter"` is the headline inside the popover. **Compact** appears only when
the agent advertises `/compact`; it puts `/compact ` in the message box and
focuses it, so **Send** (or the pill's steer and queue rules) still decides
how it goes out. It is inert, with the reason on hover, while a prompt is
being sent, the box holds text or files (a draft is never replaced), or you do
not hold control of the session.

An unsent prompt is a per-session draft held by `composer-state.ts`: the text, the
people picked in it, the attached files with their uploaded paths, and the
idempotency key of the last attempt to send all of it, so sending the same
prompt again delivers it once. `saveComposerDraft` moves the picked names with
whatever writes the text, so dictation, a template and typing keep them;
**Take back** and `ArrowUp` bring a message's back (`draftOf`). The
Standard and Enhanced composers read the same draft, so it survives opening
another session or page, an event-log restart that remounts the session, and a switch
between Standard and Enhanced. A sent prompt empties the draft; deleting the
session, or authenticating as another member or server, drops it.

A send or an upload outlives the composer that started it, so the
request in flight and its error are part of the draft too. A composer that
mounts meanwhile reads **Sending…** or **Uploading…** and stays locked until
the request settles: nothing can be added to a prompt that is being sent, and
it cannot be sent or uploaded a second time. A request settles only the draft
it marked (`beginDraftRequest`), never one that replaced it. Past the
deadline a send reads "Still waiting for the server…" with **Cancel**, which
clears the mark and unlocks the draft, and a resend reuses the draft's key.
A late success then settles nothing; a late failure of an Enhanced prompt
still shows its error on the draft without locking it, unless a newer send
is in flight or the draft no longer carries that send's key. The first focus
of a composer that mounts with text puts the caret after it, and the
suggestion menu follows the selection as well as the text.

Drafts live in memory and end with the page. They sit in their own Zustand
store, not a root-store slice: a root-store write made while events drain
notifies on the next frame, which drops keystrokes in a controlled textarea.

**Insert a template** (shown when the gateway offers `template.list`,
disabled while the draft is locked) opens the template library above the
button, or as a sheet on a phone, over the session's workspace's templates, with
a clock on each scheduled one (`schedule.list`). Its primary action,
**Insert**, writes the filled-in task into the draft: over
the textarea's selection, or after a blank line when nothing is selected.
It never sends. The picker closes and the caret lands after the inserted
text; `Esc` closes it and returns focus to the textarea, while a click
elsewhere leaves focus where it landed.

User rows keep room-message IDs and attachment indices, not image bytes, and
the container paths of other files. A path under
`.aether/terminal-files/<random>/` is a file (`isAttachedFile`); any other
attachment is an image. Image-bearing ACP rows match room messages by those IDs
rather than caption text, so separate image-only messages remain separate; an
ACP row whose `resource_link` URIs name attached files matches the room
message with the same text and the same attachment paths. `message-images.tsx`
fetches authorized image blobs through `api.roomImage` and keeps them as
[pictures in Chat](#pictures-in-chat) are, and shows each other file as a chip
named by its basename with the path as its title. Attachments wrap within
320px, so an image-only message bubble is no wider than its thumbnails.
Thumbnails keep each image's aspect ratio within 320×192px; their composer
radius shrinks on short images so the corners do not meet. Each image is named
by its place in the row ("Image 2 of 3", or "Attached image" when it is alone),
and its thumbnail is a button that opens the same blob in a `Dialog` filling
the window (the whole screen on a phone). The dialog shows the image on a
near-black backdrop, centered in the viewport with the composer's thin border
and corner radius, at up to 80% of the viewport width and height. Escape or
clicking outside the image closes it; the image name stays for screen readers.
Each image fits the frame, enlarging small images when needed. Zoom
runs from fitted to 400% of the larger of the image's native size or fitted
size, in a frame that scrolls and takes keyboard focus; the focus outline
follows the image. A trackpad pinch (a ctrl wheel, or Safari's gesture events,
both kept from zooming the page) or a two-finger touch pinch zooms about the
fingers or pointer. `Mod+=`/`Mod+-` step by 1.25 about the frame's centre while
`Mod+0` fits again. A click on a fitted image zooms downscaled images to 100%
or enlarged images to 125% of fit, preserving the clicked point. A multi-image
gallery has no step buttons: `ArrowLeft` and `ArrowRight`, or a horizontal
swipe, step through loaded images while the image is fitted, stopping at either
end. With a fine pointer, the image name appears at the top right when each
image loads and on a key press, pointer move or scroll over the image, then
fades after one second without input.
Zoomed in, or with a modifier key held or the page pinch-zoomed, the keys and
swipe do not switch. With the image fitted, clicking beside it closes the dialog; while
zoomed, the outer gutters close it and the frame remains scrollable. Losing an
image's blob, as on reconnect, closes the dialog if it was showing that image.
Closing returns focus to the thumbnail of the image last shown. Attachments sit
outside the text-collapse area and remain available through history and reconnect.
The mode menu uses content-sized described rows; the model picker is
`Command` inside `Popover`, preserving every advertised option and provider
group with search by name, ID and description. Under its list a row of
`RadioPills`, labelled with the option's name such as **Effort**, sets the
agent's `thought_level` option. When the agent describes its levels, a line
under the row gives the description of the level the pointer or keyboard
focus last moved to, until either leaves the row, and of the selected level
otherwise; each level is also `aria-describedby` its own. A touch screen lays the levels out in even rows of at most four and
does not focus the search field, which would raise its keyboard.
Each choice is a request to the agent, so the arrow keys, Home and End only
move between levels and Space, Enter or a click chooses one. The chosen
level shimmers until the agent confirms it, then the selection glides to it.
A model or level picked while another change is still being set goes out
once that one settles, so the last pick wins; it is dropped if the agent
refused the change before it, whose error stays at the composer.
Picking a model closes the picker; picking an effort leaves it open. An agent that offers an effort option and no model
option gets the effort as a menu of its own. Selections use
`run.acp.set_option`; `/` completes the agent's commands, led by the
dashboard's own `/btw` ([Side questions](#side-questions)) and `/unwind`
([Unwind](#unwind)). `@` lists the people of `run.room.mentionable` first
(`useMentionable`, as the note box does), at most three until a letter follows,
then paths from the Files tree cache; only paths once the text holds "/" or
".". Rows that arrive late never move the highlight (`useMentionMenu`). A name
typed out counts as picked once the text after it is no longer a name's
(`completeTyped`) or the message is sent (`completeAtEnd`), unless the root of
the checkout has a file or folder of that name (`namesFile`), a member who
cannot open the session shares it, or **Escape** closed the list for that "@".
A `/btw` draft, a Standard session's box and the launch page offer no people.
`run.inject` gets the text without the "@" and the ranges in `mentions`
(`sentMessage`), so what the agent logs pairs with the message by its text. The
composer closes with one line of reason while switching, for a Background
session, while connecting, or while the controller has a pending request
(keeping **Interrupt**). An authorized non-controller can **Send** through the
existing 45-second moderated path even while an agent request waits for an
answer; model and mode menus stay disabled and the hint explains controller
approval. A press or first edit in the composer asks for free control, never a
takeover. A send during that request waits for this tab's grant, not just a
controller event naming the same person. `useImplicitControl`
(`agent-terminal.ts`) lets the owner of a session nobody controls act in one step
on any screen: Send, the Standard composer's Send and a request's options
request the lease and run the action once it is held (given up after 10
seconds). Pending requests dock above it
one at a time, oldest first, with "1 of N" and **Previous request** / **Next
request** in the card header (`routes/run/request-dock.tsx`). The dock holds
the card on screen by request id, so arrivals and other answers never swap
it, and stays empty until the stream has replayed up to the ack's `seq`, so
a session opened with a request waiting shows it whole and without motion. The
dock scrolls at 50dvh (40dvh on phones) and the card's footer sticks to its
bottom.

A request card (`routes/run/session-requests.tsx`, shared with the
assistant) reads "*agent* wants to *action*": the action comes from the tool
call's `tool_kind` ("run a command", "edit totals.go", "edit 4 files"), a
subagent's call names that subagent, and before the tool call arrives it
reads "asks for permission" over the request title. Below come the tool icon
and `tool_name`, the agent's own description of the call as a quote, then a
section: the command, or the files with `+a −d` that open their diff one at a
time (three, then **N more**), or the locations. A truncated item loads whole
first; one the session log itself cut shows what the log kept, with a note
that the preview may be incomplete. Questions show their form and links the
URL with **Copy link** and
**Open**. Options with exactly one `allow_once` and one `allow_always`, all
kinds distinct and set, once the tool call is known and is not a mode switch,
become **How long** pills,
**Just once** (the default, never remembered) and **Agent's own rule**, with a
line that the agent saves its own rule for requests like this one, beside the
`reject_once` option as Deny, `reject_always` as a quiet extra, and Allow
named after the chosen option. Anything else keeps one button per option in
the agent's words, rejects first and the primary (allow once, or accept) last.
A `delete` call's Allow is `danger`.

On a server whose `server.info` lists `auto-allow`, a session's own card
(not the assistant's) adds Cloudfield's
[Always allow](../docs/local-gateway.md#always-allow) as a group of visible buttons
under the answers, when `alwaysOffer` in `routes/run/auto-allow.ts` finds a
pending agent permission request with one `allow_once` option on a running
Enhanced session that is not Background, and the request's own `tool_kind`
is one ACP names other than `switch_mode`: never a `sudo-` request, a
question, a link, a plan approval or a request without a kind. **Always allow in this session** answers with that
option and `always: "session"`; **Always allow in all my sessions**, shown
only when the viewer is both the session's `member_id` and its
`launched_by`, answers with `always: "member"`. Each button has its own line
under it: the first says it covers the session and its subsessions, except
any whose Always allow was ended, until turned off in Details, the second counts the running sessions it covers from
`launch.defaults.get`'s `permission_prompts.sessions`, and where that answer
certainly turns this session on with its own choice (`AlwaysOffer.ownChoice`:
it follows someone else's choice, or `auto_allow_lost_by` is set) adds that
it is turned off in its Details. A plain `off` says nothing more: the record
does not say whose it is, and the setting removes the member's own; one line under both names what still asks. The group sits below the card's sticky answers,
not in them, so on a phone the answers never grow over the command or diff,
and the session view lets the docked card take 70% of a phone's height, up from 40%, so the choices and their lines show without scrolling. The Needs you page's card offers the same group
(see [Phone layout](#phone-layout)). Both pass `client: "dashboard"`, have no digit
and no confirm dialog, read **Sending…** while sent, and show the server's
refusal under the footer, and as a toast, since the answer may already have
taken the card away. After either the dashboard reads the run again, and after "all my
sessions" the launch defaults. In the option-button layout,
an `allow_always` option reads "*name* (agent's rule)" beside them. `1`-`4` pick options in allow-once-first,
allow-always-last order while a card has focus, `1` never an allow-always one;
each button shows its digit as a `Kbd` on a fine pointer. A pressed answer
reads **Sending…**, then "Still waiting for the server…", and errors show
under the footer. When a request leaves `pending` its card fades out and the
dock glides to the next card or closes; there is no Escape binding, since
Escape already closes sheets and an accidental reject cancels the tool call.
The header's **Answer** focuses the docked card on every screen. While Session shows the dock, Details' **Needs
you** shows one link, "1 request, shown below the timeline", that closes a
Details sheet and focuses the card; on other views it lists the cards. `routes/run/session-failure.tsx` shows an adapter failure with
**Retry Enhanced** and **Open in Standard**. The latter switches the current
session when possible. Otherwise, including on `session_not_reported`, it
offers to start a new session. For a [named Codex login](../docs/agents.md#named-codex-logins)
only the owner can switch. A named ChatGPT login serves one session at a time.
When a switch is impossible the row gives the owner steps instead of a
launch button. End this session, free its sandbox, then start a new session
on the same login. **Copy Standard command** copies an example such as
`cloudfield session "review the tests" --agent codex --mode standard --login work --no-fallback`.
Replace the example task with yours.
A named API key allows a second session. The confirmation names the private
login, explains per-use billing and rules out fallback. The new session
requests the login ID with `no_fallback`. Canceling or a refused launch
leaves the original session open.
On a sign-in failure the row opens with the steps above the full error.
The owner ends sessions on that login and frees their sandboxes.
**Copy sign-in command** copies just the command to run on their computer.
For a login named `work` it copies `cloudfield agent login codex --as work --replace`
for ChatGPT or `cloudfield agent login codex --as work --replace --with-api-key`
for a key. The owner then starts a new session with `--login work`.
If the name is missing or invalid, the steps point to
`cloudfield agent logins codex --json` and omit the copy button.
Other viewers see a request to contact the owner.

For other logins a sign-in failure shows the
agent's auth methods, plus **Retry Enhanced** when the agent failed to start,
since signing in does not start it. Each is one row above the message box
(`CalloutRow` in `components/ui/callout.tsx`): the title, the start of the
real error cut at two lines, three below 576px, then the buttons. Below 576px the buttons come
last, under the opened steps; wider, they sit beside the title and drop under
it when they do not fit. An adapter
failure's row quotes the error's first line that starts with an error name
(`Error:`, `TypeError:`) when it has one. A sign-in failure's row quotes the
first it has of: the error, a login problem that blocks launches, the
`added_refused` reason, the auth status. The row's arrow opens the steps, the auth methods and the
whole error. Except for named Codex logins, **Open in Standard** names no
login on a replacement. Cloudfield cannot tell whether the owner or the server
chose a Claude Code login. The owner keeps the session's account, fallback
and subsession setting. Another viewer launches on their own account and
settings. For default and added Claude Code logins and other agents' default
logins on the viewer's own account the row adds **Sign in
again** as its primary action (the terminal buttons turn secondary), where the
gateway serves the terminal socket, which opens the
sign-in dialog in place on the run's login (`account_login`: an added one,
or else the default login). On the default login its hint names the next
step (send the message again, or choose **Retry Enhanced** when the agent
stopped), and when that agent's
`agent.list` row has `login_problem` its title is the alert's ("Claude Code
is signed out" or "Claude Code's sign-in was refused"); a login-file problem
shows verbatim, while a refusal is already the failure the row quotes. On an
added login the title is "Claude Code's sign-in to <name> was refused", the
button reads **Sign in to <name> again**, and the text says the session keeps
its old sign-in until it ends, so the fix is that sign-in and then a new
session on the login, or a login from a terminal in this session. That row
starts open, since signing in alone does not fix the session. Where
`agent.login.list` returns `added_refused` (the card reads it once), there is
no such button: the text says to log in from a terminal in this session, with
that reason verbatim under it. On a run on another member's default login it
says that member signs in again on their Agents page or with
`cloudfield agent login <agent>`; on another member's added login it says
the owner uses Sign in again on that login's row on their Agents page and
then a new session is needed, since this one keeps the old sign-in.

`routes/run/sleep-callout.tsx` shows a session whose agent did not restore
its conversation (`conversation_error` on the run, patched from `run.sleep`)
as the row **Conversation not restored**, in place of the adapter failure
row: the agent's error, its `open the agent conversation: ` and `restore
conversation <id>: ` prefixes folded out of the row and kept in the opened
error, then **Retry** and **Start a new conversation**, both `secondary`,
which call `run.conversation`
([A conversation not restored](../docs/enhanced-sessions.md#a-conversation-not-restored)).
**Start a new conversation** opens an `AlertDialog` saying the earlier
conversation cannot be restored after it and that the files and the timeline
stay; its action is `danger`. While a call runs the row reads **Retrying…**
or **Starting a new conversation…** with no buttons; a refusal shows its
error and both buttons again under the title **Retry failed** or **New
conversation failed**. A member who may not steer sees the error and no
buttons. While the row shows, the message box's placeholder reads `Your
message waits until a conversation opens`, and a message the server marks
`awaits_conversation` reads **Waits for a conversation** in the chat and
`held until a conversation opens` in the receipts other surfaces show
(`receipt` in `routes/diff/agent-send.ts`, `deliveryLabel` in
`components/palette/inject-dialog.tsx`). A paused session shows no
row, since its Resume restores the conversation, and an asleep one its sleep
row. A sign-in failure row stays above it without **Retry Enhanced** and
says to choose **Retry**. The Activity feed words the `run.sleep` event that
carries the error as **Conversation not restored**, and one with no sleep
state and no error as **Awake**. An event whose `agent` field is `stopped`
reads **Agent not running**, and one whose `agent` is `running`, sent when a
Standard session's agent runs again, reads **Agent running**; the server
sets the field for a Standard session only.

A Standard session's `conversation_error` says its agent is not running.
`routes/run/agent-callout.tsx` shows it as the row **Agent not running** with
the reason, and ` · asleep since <time>` while the session sleeps. A member
who may steer gets **Resume**, while `conversation_resumable` is true or the
session is paused, **Open the shell**, while it sleeps, which wakes it to its
shell through `run.wake`,
and, unless it is paused, **Start a new conversation**
([When the agent exits](../docs/terminal.md#when-the-agent-exits)). Open the shell's hint says
the agent stays stopped, or, while `conversation_resumable` is true, that a
session that has to start from its disk runs the agent on its recorded
conversation. The opened row says that **Resume** and **Start a new
conversation** end the shell and any jobs it runs in the background, except
on a paused session whose `conversation_resumable` is not true, where it
says that **Resume** only resumes the session and the shell keeps running.
The session header's one filled button is
**Resume** where the row offers it, and otherwise **New conversation**, which
opens the same confirmation as the row's **Start a new conversation**. A
refusal shows under the title **Resume failed** or **New conversation
failed**; the folded row drops its `invalid session state transition: `
lead-in, and the opened row keeps the whole error. The server marks none of
its messages `awaits_conversation`: the message box's placeholder reads
`Your message waits until the agent runs again`, and a message it holds
reads **Waits for the agent** in the chat (**Sends when the agent runs
again** from an older server, which gives no `cause`).

A session's `sandbox` block (`run.get`, `run.list`, patched from
`run.sleep`) says whether it has a sandbox; when the session ends it is
dropped unless it reads `ending` or `none`, and a `none` loses the fields
only an open session uses
([Resuming an ended session](../docs/failure-handling.md#resuming-an-ended-session)).
`sleep-callout.tsx` shows a start under way as one line with a spinner, the
`step` and, after 10 seconds, the time since this page first saw the start,
which a reload starts again; the session reads **Starting** with the step,
and alone at the first step, `Starting sandbox`. A session whose end saves
its work and removes its sandbox (`state` `ending`) reads **Closing** with
the step, in the header, on board cards and rows, and as one line with a
spinner above Chat's message box and a Standard session's terminal:
"Closing… *step*", with " to *branch*" at `Saving work`, then, while the
end waits after a failed step (`error` and `retry_at`), ". The last try did
not work: *error*. Cloudfield tries again at *time*." ("soon" once that time
has passed), and otherwise, after 10 seconds, the time since this page first
saw the end. Where the session will resume once the end is done, the line
ends "Resume comes back when Cloudfield is done." The message box reads
"The session is closing and takes no messages." unless it offers
**Resume**, and the Finish box is hidden unless the session has ended and
its end waits (`endWaits`). Details' Sandbox row reads
"Closing" ([How a session ends](../docs/failure-handling.md#how-a-session-ends)).
The release of an open session's sandbox (`state` `releasing`) reads
**Freeing the sandbox** in the header and "Freeing the sandbox: *step*" on
the line, with " to *branch*" at `Saving work` and "work saved to *branch*,
removing the sandbox" at `Removing the sandbox`. A release that waits after a
failed step swaps the spinner for a clock and adds ". The last try did not
work: *error*. Next try at *time*." ("soon" once that time has passed). Once
it is done the header reads **No sandbox since <time>**; the session keeps
its status and its place on the board ([Idle release](../docs/failure-handling.md#idle-release)).
Meanwhile the session counts as one with no sandbox: the header's filled
action is **Resume**, never a Standard session's **New conversation**, the
line above a Standard session's terminal offers a plain **Resume**, and the
message box offers **Resume**, under the line "The old sandbox is being
freed." with the same second sentence as with no sandbox, even while the
release waits after a failed step. A message, a key typed in a Standard
session's terminal (unless the session is paused) or Resume asks for a new
sandbox, which starts once the release is done. Details' Sandbox row reads
"Freeing", the terminal toolbar **Freeing the sandbox**.
A start that failed is the row **Sandbox did not start** with the server's
error and **Retry**, which calls `run.resume`, reads **Retrying… Starting a
new sandbox.** until the session's next sandbox record arrives and shows a refusal as **Retry failed** above
the start error; the session header reads **Sandbox did not start** with
the error, and a board card or row **Agent not running** with `Sandbox did
not start: <error>`. **Close session** joins it when `ended_before` is set,
and calls `run.close`, which ends the session again as it had ended. A viewer who may
not steer sees the error and no buttons. A session an older server parked
at its disk limit, with a `disk limit: ` reason, is an open session with no
sandbox like any other. An open session with no sandbox
and no error reads **No sandbox since <time>** in the header, from
`released_at`; above a Standard session's terminal, where no message box
is, it is the row **No sandbox since <time>**, followed by "· type to start
a new one" where a key starts one (not on a touch screen, whose keyboard
does not open on the read-only terminal), with a plain **Resume**, and
the terminal's toolbar names the sandbox alone, with no controller or
**Take control**, as it does while one starts. While there is no sandbox the Enhanced failure
row is hidden, and a Standard session's agent row offers neither **Resume**
nor **Start a new conversation**: the header's **Resume** builds the
sandbox. On a phone, whose Details sheet covers the header, the sheet's
Needs you card carries **Resume** where it has no action of its own. When
any `publish_refusals` entry is `kept`, the phone's Details sheet omits its
**Resume**, and the terminal omits the **No sandbox since** row.

An ended session the viewer can resume keeps its message box in Chat, in
both modes. With the box empty its **Send** is disabled, since the header
offers **Resume**; with text the pill reads
**Resume and send** and is the one filled button. It resumes through
`useResumeRun`, so a subsession of an ended parent asks first, and sends
only once the server took the resume; a refusal keeps the draft and shows
the **Resume failed** row above the box. Its placeholder reads `Write a
message to send when it resumes`. Attaching files waits for the
resume, and typing starts nothing. Send's tooltip and the box's
screen-reader description (`endedHint` in `composer-state.ts`) read "This session has finished. Resume starts a new
sandbox on its branch; running processes and installed packages do not
come back.", with "with the checkout Cloudfield kept" in place of "on its
branch" for a `kept` entry, and " and reopens it as a Standard session"
before the semicolon for a Background session. A viewer who cannot resume
reads "This session has finished." in place of the box, and why: "Only its owner
or an admin can resume it." on a protected session, "You can view it but
not resume it." without the right to steer, and "A Background session
cannot resume; launch a new session on its branch." on a server without
`resume-background`. On an open session with no sandbox the
placeholder reads `Your message waits until the sandbox is up` and the pill
is **Resume and send** while the box holds text, which resumes the same way
and then sends; a refused resume keeps the draft and shows
the **Resume failed** row above the box. With the box empty the pill is a
plain **Resume**, the header's
is the filled one, and its tooltip and the box's description read "The session has no
sandbox. Resume starts a new one on its branch.", or, where typing starts
it, "The session has no sandbox. Start typing, or press Resume, to build a
new one on its branch." After a failed start an empty box shows its
disabled **Send** instead, and the row's and the header's **Retry** start
one. Typing in the box starts the sandbox through `run.wake`,
once each time the session lost it (`released_at`), except while the
session is paused, after a start that failed, or while one is under way.

A message the server holds with a `cause` reads **Waits for the sandbox**,
**Waits for the agent** or **Waits for a conversation**. Its author gets
**Take back**, which calls `run.room.take_back` and puts the text back in
the message box ahead of what it holds, with its attachments as files by
their uploaded paths, and focuses the box; a refusal shows on the row. The
pull request chip reads the branch and checks only while the session has a
sandbox, and otherwise shows the pull requests the server recorded.

### Pictures in Chat

A picture is on screen before the reader scrolls to it, and stays when they
scroll back, as in a group chat:

- The list mounts rows 2000px ahead of the scroll (`readAhead` in
  `session-view.tsx`), and a mounted picture loads at once. `loading="lazy"`
  and an `IntersectionObserver` margin do not work here: neither reaches past
  the edge of a scroller inside the page.
- `lib/chat-pictures.ts` keeps up to 256 MiB of pictures with their size, under
  the session, the message and the source, and lets go of those shown longest
  ago first. The list unmounts a row that leaves
  the screen, and the server sends pictures as `no-store`, so without this each
  pass would download them again. The message is in the key because agents write
  new screenshots to the path of old ones.
- Four download at a time, the nearest to the middle of the window first. A
  picture scrolled past is finished and kept, unless one on the page needs its
  turn.
- A picture is decoded before it shows, so its row grows once. Until then a 16:9
  box holds its place, and keeps it with the error and **Retry** if the read
  fails. A picture nothing can read, such as one of a session whose checkout is
  gone, is one line from the start.
- A change of member, of a member's or a workspace's access (`accessChanges`),
  or of the server's terminal cache epoch releases every kept picture. Deleting a
  session does not.

### Dictation

`components/dictation/` turns speech into text in a message box. Its
`DictationButton` takes `{ textarea, onInsert, hints? }`: the box, a callback
that stores the new text, and optional hints. It is mounted left of **Send** in
the session composer and the assistant composer, and in a row under the New
session **Task** box (`run-fields.tsx`). It renders nothing unless
`server.info` lists the `dictation` feature, which the server sets only once
dictation is installed. When `server.info` also lists `dictation.live` and the
gateway forwards `dictation.stream`, the words appear in the box while the
person speaks ([live text](#live-text)); otherwise the whole recording is
transcribed after it stops.

The button and the composer around it share state through `state.ts`, keyed by
the box's ref: `useDictationState(textarea)` returns `active` (starting,
recording, finishing or transcribing) and the current `notice`. While `active`, the
composer's text-sending actions (Send, Steer, Queue) are disabled and Enter
does nothing, so a missed press cannot send the old draft mid-recording;
Interrupt, Stop waiting and Resume stay available. The mic will not start in
a box that is read-only because its message is still sending, since the sent
draft would replace the dictated words; it shows a notice instead. The New session page and the onboarding
first run hold **Launch** the same way through `useDictating()`, which is true
while any box dictates. `DictationNotice` draws the notice as a strip
above the box: failed tint, alert icon and `role="alert"` for an error, a plain
`role="status"` strip for "No speech was recognized.", and an **x** that
dismisses it and returns focus to the box.

| State | Button | Live region |
| --- | --- | --- |
| Idle | Mic in text colour | - |
| Starting | Neutral pill: spinner, "Starting mic…" | Starting microphone |
| Recording | Red pill: stop square, seven-bar level meter, elapsed time | Recording. Press again to stop, Escape to cancel. |
| Finishing (live text) | Neutral pill: spinner, "Finishing…" | Finishing |
| Transcribing | Neutral pill: spinner, "Transcribing…" | Transcribing |

The button's name is always **Dictate**; `aria-pressed` says whether it is
recording. The pills share one minimum width, so the button does not jump
between states. A tap starts and a second tap stops. A press held 300 ms or
more after recording began stops on release (hold to talk); a press that
outlasted the browser's permission prompt counts as a tap. Enter and Space
toggle like a tap. A pointer press keeps focus in the box, so a phone keeps its
keyboard up. Escape pressed in the box or on the mic while starting, recording,
finishing or transcribing drops the audio or the request in flight; an Escape anywhere
else goes to its own owner. Recording stops by
itself at 2:00.

The browser asks for the microphone on the first press, never on load.
`capture.ts` opens it with `getUserMedia` at the hardware rate (a 16 kHz
`AudioContext` records silence on some macOS devices), downmixes each render
quantum to mono in an `AudioWorklet` loaded from a blob URL, and reads the
meter from an `AnalyserNode` at 15 Hz. The track stops as soon as recording
ends. `wav.ts` averages down to 16 kHz, clips at 120 s and encodes PCM16 mono
WAV; `api.dictationTranscribe` posts it base64 to `dictation.transcribe` with
the hints. Without `hints`, `dictationHints` sends up to 200 names of at most
80 bytes: every workspace, the open workspace's repo and run repos, and its
sessions' titles, newest first. Transcription times out after 240 s, the local gateway's bound.

`insertTranscript` puts the text where the caret or selection was when
recording started; if the text changed meanwhile, at the caret the member left
in the box, or at the end, adding a space on either side only where a word would
otherwise touch it, then focuses the box with the caret after the text. It
never sends: the mic has `type="button"`, so a press inside the New session
form does not launch. Errors show verbatim, with paths and the install command
in code: the server's message (not installed, busy, too long) or the
browser's, as `Microphone: <DOMException name>: <message>`. A
`NotAllowedError` adds, on its own muted line, how to allow the microphone
again. A page served over
plain http to a non-loopback host is not a secure context and has no
microphone; the notice names the origin. The meter keeps reading the level
under reduced motion but drops its transition. On a coarse pointer the mic and
pills are 44px tall.

#### Live text

`live.ts` streams the recording to `dictation.stream`. When recording starts
it sends `seq` 0 with the hints and does not wait for the answer, so the
server loads its model while the person speaks. About once a second it takes
the samples `capture.ts` recorded since the last take, resamples them with
`wav.ts`'s `resampler` (the pieces, joined, are sample for sample the whole
recording's), and sends them as raw PCM16 at 16 kHz with no WAV header.
Requests go one at a time. A backlog left by a slow answer goes in pieces of
at most 44000 bytes, which keep a request under the server's 64 KiB frame,
with `more` on all but the last; less than 0.25 s waits for the next round.
Each answer puts `committed` and `tentative`, joined by a space, where
`insertTranscript` would put the final text, through `onInsert`; until the
first words arrive that place reads "Listening…".

A textarea cannot colour part of its text, so `veil.tsx` greys the live words
with a copy of the text (`TextareaMirror`, `src/components/textarea-mirror.tsx`,
which also tints the [people picked](#mentions) in a box) portalled into the
box's parent, which each caller makes `relative`. The copy takes the box's computed size, padding, border,
font, line height, spacing and wrapping, plus room for a classic scrollbar,
and follows its scroll position and size through a scroll listener and a
`ResizeObserver`. Its text is transparent; the live range wears the first
background painted behind the box at 40%. It takes no pointer events and is
`aria-hidden`. While live words show, the box cancels `beforeinput`, so
typing, pasting, cutting and dropping do nothing while the caret still moves;
it is not made read-only, which means "sending" to the composers and drops a
phone's keyboard. When something else writes the box meanwhile, such as an
inserted template, its text stays. The button compares the box with what it
last wrote there: live words the write left alone come out, what they
replaced goes back and dictation carries on at that place; live words the
write changed stay as its text and dictation carries on at the end.

Stop sends what is left with `final` and shows "Finishing…"; the committed
text replaces the live words as plain text and the caret lands after it. An
empty result puts the box back and shows "No speech was recognized.". Escape
or leaving the composer puts the box back and sends `cancel` without waiting.
When any `dictation.stream` request fails, the live words leave the box,
recording goes on, and stop transcribes the whole recording with
`dictation.transcribe`; only a failure of that shows.

### Trace view

The Trace view (`src/routes/run/trace-view.tsx`) shows when each part of an
Enhanced session ran, as a span tree beside a time waterfall. A span is one
timed piece of the session: the session itself, a turn, a tool call, a subagent, a
wait for a person, an error notice, or a subsession.
`deriveTrace` in `src/store/trace.ts` builds the tree from data the Session
view already holds; nothing new is read from the agent:

| Span | Start | End |
| --- | --- | --- |
| Session | `started_at`, else `created_at` | `finished_at`, else now |
| Turn | its `turn_start` item | its `turn_end`, or its last child's end |
| Tool call | the call's first snapshot | the snapshot that settles it (a background task's own status) |
| Subagent | `startedAt` from the subagent index | `settledAt`, or its last activity for a Workflow or background agent |
| Wait | the `request` item opening it | the item answering or cancelling it |
| Subsession | its `started_at`, else `created_at` | `finished_at`, else now |

A subagent whose launch is not held starts at its first held item and sits
in that item's turn, or under the session when that turn is not held either. A session's
subsessions join the Subsessions group as spans from their creation
(or start) to their end, drawn failed or stopped by their status; they come
from the sessions the dashboard already holds, so a new subsession appears at once.

A call still open when its turn or subagent ended is **Stopped** at that end,
unless it is a background task of a live session. Item times are log times, so a
call that settled within 50ms is instant. A turn is named by the first line
of its prompt, by Cloudfield's wake-up wording ("Woken by new agent messages"),
or `Turn N`. The session's bar is its `run.status` history, coloured by state;
`readTraceLog` (`src/store/trace-log.ts`) reads the session's `run.status` and
`run.cost` events with `workspace.timeline` (newest first, at most 2,000),
and sync appends later ones while the log is held. Until that read finishes
the session's bar stays neutral; a failed read shows its error on the bar, and
the next read starts again from the newest event.

The stats strip shows Duration (shimmering while live), Turns, Tool calls,
Subagents when there are any, and Errors: failed calls, subagents, turns
and error notices. Errors is a button that steps through the failures,
unfolding each one's ancestors and opening its details. Tokens and Cost appear only for a metered
session (`run.cost` with `metered`: Enhanced increments add, headless totals
replace) and never as an invented zero; a failed read shows **Not read**
with the server's error; when the read stopped at 2,000 events they read
`≥`. While earlier history is not held the counts read `≥`. A neutral **Slowest** pill marks the longest finished tool call once
three have finished.

The axis is elapsed session time. A stretch with nothing running that is longer
than a minute and 5% of the active time becomes a fixed break labelled with
its length ("2h idle"); history before the first held item is a hatched
**Not loaded** break. An idle stretch reaching now is a break too, its label
updated once a minute. While the session is live the axis keeps headroom and
steps through a ladder of round lengths, as does a zoom to a running span; a
line and dot mark now, moving each second on the server's clock
(`serverOffset`). While the list is scrolled to its end it stays there
as rows arrive, also those that land inside a running subagent or above
the subsessions, and as the stats or notices above it grow; scrolling up, or opening a row that pushes the end out
of view, stops that, and **Jump to now** returns, with the count of spans
that started since (`Jump to now / 2 new`). Bars are placed through CSS variables on
the list (`--trace-origin`, `--trace-scale`, `--trace-now`), so a zoom or a
scale step glides; the first layout after opening does not. A tool call's bar is accent; running, failed, stopped and waiting bars
take those state tones; a turn's or subagent's bar packs its model time and
its tool calls' density, failures and waits.

Closed turns start folded with a `+N` count; the live and the last turn
are open, as is a running subagent, and the Subsessions group while it has 8 or
fewer. A failed or waiting span shows under its folded parent. The axis header
counts the spans in the list (`16 of 35 spans`), or shows **Whole session**
while zoomed, beside the **Expand all** and **Collapse all** buttons. Before
the first turn the list reads **No turns yet**. Folds, zoom, the
keyboard's row and the older pages read so far are kept per session in this tab
(`traceViews`), not persisted.
Past 200 visible rows the list renders only those in view. The tree takes
one tab stop: Up, Down, Home and End move, Right unfolds or enters, Left
folds or leaves, Enter or Space opens the span's details, and Shift+Enter
zooms the axis to it. Escape closes the details, then leaves the zoom
(**Whole session** does too), then falls through to leaving the session. One polite
status line announces turn starts and ends and new failures, batched over
1.5 seconds; failures in older history as it loads stay silent.

The details open under the bar, or as a bottom sheet on a phone: the kind
("Tool call / Bash", "Turn 4 / autonomous"), state, duration, start and
end ("+43s", the clock time in its tooltip), exit code, spans below, files
changed, context window, the stop reason or exit code of a failure, and the
command and path, each with Copy. The first of **Open subsession**, **Open
subagent** and **Show in Chat** (switches views and scrolls the Chat to that
row, opening its block of steps and any fold that hides the step; for a wait
still open, focuses the docked request) is the main button, with **Zoom to
this span** beside it.

While earlier history is not held, the view reads up to 5 older pages
(`run.acp.history`, 1,000 items each), then leaves **Load earlier**. Expired
history reads "History before 14:02 expired on the server." and a failed
page shows its error with **Retry**. Below 561px each row stays one line:
the time column narrows to 28% of the view (104 to 168px) and each row's
duration sits beside its name. That axis labels only ticks inside it, at
least two across the whole session (a zoom may fit one), and leaves breaks
as bands; a failed status history read shows its whole error above the
list. The view is not offered for a Standard session,
which has no turns or timed tool calls.

### Terminal view

`TerminalView` (`terminal-view.tsx`) stacks the agent's `TerminalPane` and
the selected shell under one toolbar, the panel head in the workbench or a
34px strip of its own (52px on touch): the terminal tabs as chips in a
`FadeStrip` (**Agent**, then each shell; one menu under 768px), **+ Shell**,
**Find**, the **Terminal tools** menu, and on the right the presence summary with
`ControlButton` ([Multiplayer controls](#multiplayer-controls)) and the connection word only
while a live session's attach is not live. On a desktop, a terminal this tab
does not control is drawn scaled: at the text size that fits its
controller's grid into the pane's width, scrolling when it is taller. The
size stops at 70% of the chosen one; a wider grid scrolls sideways. Its
presence moves to a line under the terminal that names the controller beside
the control button: **Request control** while someone controls, **Take
control** once nobody does. The toolbar keeps the control light only while
this tab controls. The attach still asks the server for the grid the pane holds at
the chosen text size, so taking control and a lone watcher get a terminal
that fits. Tile focus changes nothing about a terminal: a focus click sends
no resize and no reattach. A finished session reads "Container
removed · read-only" in muted text there.
Refusals, lost steering and presence errors are one line under the terminal
toolbar. A session with no agent terminal, such as an Enhanced session, shows "No agent
terminal" and the shell controls. Under 768px (`useIsMobile`), the first time
the Terminal view shows for such a session `useRunningShellOnPhone` reads
the shell list with `shells.refresh()`, whose revision counter drops a list
that an **Open shell** overtook. It then shows a running shell a member
started (`started_by: 'member'`) and has not hidden; the agent's own shells
stay behind the tab menu. A failed read shows its error with **Retry**. It
never starts a shell, because viewing a tab must not start a process or take
a lease: the empty state carries a primary **Open shell** (`shells.open`)
instead, with a spinner while it starts and the shell-limit reason under it
when four are running. On that view the Enhanced session's
`MultiplayerControls` strip, which is about the Chat lease, is hidden; the
shell's toolbar shows the shell's own control. These three follow the phone
layout's breakpoint (`useIsMobile`, under 768px, any pointer), because they
are layout. Fitting, read-first focus and the size stepper follow
`phoneScreen` (a coarse pointer under 640px) instead: the same query that
makes a terminal follow the PTY, which fitting needs, and the screens where
focus raises a soft keyboard. `RunSession` renders one `TakeoverDialog`
above every sheet and dialog for the holder's decision; the dialog restores
the interrupted focus.

**Shells.** A shell is a shared development terminal in the session's sandbox
([terminal.md](../docs/terminal.md#session-shells)). **+ Shell** (named "New shell")
starts one with `dev.terminal.start`. `useRunShells(runID, visible)` in
`shells.tsx` lists them with `dev.terminal.list` every two seconds while the
Terminal view is showing and every ten behind another view, and holds what
outlives one mounted shell: the write intent and controller of each
incarnation, and `open`, `show` and `stop`. A session's shells start hidden behind
the agent's terminal (`shellShown: false` in `initialRunShellDock`, keyed by
session id in `shellDocks`).

`TerminalTabs` draws one tab per shell: its name ("Shell 2" for the server's
`tab-2`, so a number never moves), the agent's glyph when `started_by` is
`run_agent`, its process state once it is no longer running, and a close
button. `ShellCloseItems` is what closing means, in the tab's menu and in
**Shell actions** alike: **Hide, keep running** and **Stop shell** for a
running shell, one **Close** for an ended one. Hidden running shells are a
count beside **+ Shell** ("2 hidden") whose menu shows them again; on a phone
they follow **New shell** in the terminal menu. At four running shells started
by people (`maxOwnShells`, mirroring `maxRunShells` in
`internal/scheduler/run_shell.go`) **+ Shell** is `aria-disabled` beside "At
most 4 shells", and the phone's **New shell** carries the reason as its
description. `syncShellTerminals` gives an ended shell a tab only where it
ended in front of this viewer, so a closed one never returns.

`ShellTerminal` (`shell-terminal.tsx`) owns the selected shell's attach on
`/ws/attach/<session>?shell=<terminal_id>` (sockets registered in
`store/terminal.ts`) and its own control lease, independent of the agent's and
the Browser's. A shell that `open` started attaches asking for the lease. In
any other shell nobody else controls, the first `onData` buffers what is typed
and reopens the attach with `write` and `resume`. `sendPending` sends the
buffer under the granted fence once the lease is held and the replay gate is
no longer muted, so keys typed while the shell redraws arrive in order; a
refusal, a release or a dropped connection discards them. If the server
answers with a full replay instead of resuming, that redraw stays on screen
rather than behind "Restoring terminal history", which would blur the terminal
mid-word.
The toolbar shows a primary **Release** while you control the shell, or "<name> controls"
/ "The agent controls" with **Take control**, which confirms; with nobody
controlling it shows neither. Under 768px the controller's name moves to the
line under the toolbar. Leaving the Terminal view releases the lease. **Shell
actions** holds **Take a screenshot** and the close items. `shells.stop` uses
the lease the page holds, or acquires one with `dev.control.acquire` and
releases it afterwards; `StopShellDialog` asks first when someone else holds
it. A member without steer permission gets "You can view this session but not
open a shell in it" in place of the terminal.

`TerminalTools` in `src/components/terminal-pane.tsx` is the **Terminal
tools** menu (a sliders icon): **Find** (**Find in recorded output** while
reading history), the text size with **Smaller text**, **Larger text** and
**Reset text size**, **Copy selection**, **Copy screen**, **Paste**,
**Upload image…** and, on a session, **Captures…**. On `phoneScreen`, except
while reading recorded history (drawn at the
chosen size), the size items follow `useTextSizeStepper` (below), with
**Fit to width** in place of the reset. It is one menu at every
width; on a phone a menu longer than six items opens as a bottom sheet.

The rest of this section is the terminal machinery the session terminal, its
shells and the Environment share.

`CenterView` mounts only the active route, and under New session the page it
was opened from. A terminal key includes the route,
the authenticated identity, the terminal data-generation epoch, and the session id,
so a change of identity or epoch remounts the surface instead of reusing it.
Leaving the session page, closing the session's last tab on screen or parking
its tile closes its WebSocket and disposes xterm; no hidden live
terminal stays warm. A pinned view retains only its static presentation and
history state. Returning attaches again at the compact current screen behind
the saved reading surface, without replacing its content or position. A session
left following live output shows that fresh current screen. Neither path
replays the retained archive into xterm.

The normal session xterm requests up to 5,000 scrollback rows. Once the server
acknowledges geometry, xterm adapts the combined normal and alternate buffers
to stay near 1,000,000 cells; wider terminals therefore retain fewer rows.
That bound is the live surface. `history.tsx` integrates older recorded output
into upward scrolling in the same pane: normal-buffer wheel-up, `PageUp`,
`Home`, scrollbar movement or a downward finger drag freezes the current
presentation and enters reading mode. Ordinary alternate-screen gestures
remain app-owned; `Shift+PageUp` explicitly enters recorded output there,
using a prior captured normal screen if available rather than pretending the
alternate screen is normal scrollback.

The reading surface virtualizes visible rows plus overscan and prefetches near
the oldest loaded rows. Its bounded scroll coordinate window shifts around the
reader for very large archives; it does not discard older pages or impose a
fixed line-count cutoff. Archived rows have stable negative indices, with
the newest at `-1`, and retain their opaque server cursors. Frozen normal-screen
rows have nonnegative indices. An explicit inline boundary separates normalized
recorded text above from frozen VT presentation below. There is no heuristic
text deduplication across that boundary and no claim of exact historical VT
reconstruction.

`history-cache.ts` stores pages, continuation metadata and the frozen HTML view
in IndexedDB, with an eight-page resident text LRU. Where `keptInBrowser`
(`src/lib/snapshot-cache.ts`) says this browser keeps nothing, which is on
a local gateway that did not pick its port for this launch, it keeps pages in
memory only, and the gateway probe, `saveSnapshot` and `refuseSnapshot` delete
the database. A saved view read back is drawn only after `storedRow`
(`src/components/terminal-presentation.ts`) matches each row to the text
capture writes: a `div` of `span`s holding escaped text, with inline styles
of the properties and colour values capture uses. A view with any other row is
dropped. The saved anchor is a stable
row plus its relative pixel offset and horizontal offset, not a distance from
the ever-changing live bottom. Prepending pages and switching A to B to A
preserve that anchor and the same cursor-linked row while output continues.
The frozen rows keep their captured layout through live geometry changes;
shared font zoom scales their presentation without rewrapping them.
Storage is scoped by authenticated identity, terminal-data epoch, session id and
creation time. Identity/epoch changes, authoritative session deletion and stale
async completions cannot restore another scope's data. Leaving cancels fetching,
not the saved view. Browser-storage failures are visible; unavailable storage
allows an in-memory session fallback, not a durable-restore guarantee. Missing
persisted pages are errors, not silent truncation.
The saved continuation also preserves `truncated_before`, so a restored page
still names an expired recording prefix. An expired server cursor leaves the
read location intact and displays the refusal; it never quietly restarts
older-page loading from another window.

Arrows, `PageUp`/`PageDown`, `Home`, wheel and touch browse the read surface.
Scrolling downward to its bottom or pressing `End` returns live. Only a new
reading episode after returning live resets paging to the newest archive
head; remounting a pinned session keeps its continuation and loaded pages.
Empty bounded scan windows continue automatically while yielding to input;
genuine fetch/storage failures appear inline. Existing pane Find searches
retained loaded pages and frozen rows, not unfetched server history; copy
selects from the read surface. Typing, paste and image insertion stay muted
while reading. The hidden native host is inert; input guards block user
actions without suppressing authorized terminal-generated protocol replies.

A same-incarnation resume, when the current surface is still mounted, supplies
only the bounded gap. An invalid cursor, ring, geometry, or incarnation falls
back to a compact current-screen bootstrap through the hidden serial
transaction. A finished session stays read-only until that same session is reopened.
A reopened session reattaches its agent terminal once the old stream ends with
`session ended`. A `run.account` move does the same, because the replacement
session keeps the same name while the session stays live.

Find replaces the toolbar strip's contents while it is open, so it never
obscures a matched terminal line; closing it returns focus to the terminal.

`TerminalPane` lays out its shared toolbar and optional Find row above the
terminal host. During a dashboard session's compact current-screen
bootstrap it receives `replaying={replaying}`: the xterm host is hidden with
CSS visibility while each frame-sized operation is parsed through one serial
xterm write chain. When no saved reading surface covers it, the pane says
**Restoring terminal history** throughout the parse, paint delay, and
saved-viewport restoration; the status clears only when the surface is ready
to reveal. It describes compact bootstrap restoration, not an archive scan.
When a pinned view exists it remains visible instead. The session terminal,
run-shell tabs, and environment dock all use this shared replay gate. User
input and terminal-generated replies remain muted through the final replay
write callback. That callback restores authorized protocol replies, including
while reading; user input remains blocked until returning live. A full replay
remains hidden for two paint turns, then its queued viewport restoration
settles before visibility is restored.

There is one vertical scroll owner at a time: xterm while live, the virtual
read surface while pinned. The host and ancestors suppress competing vertical
overflow. xterm's scrollbar inherits the host's CSS visibility: its
`visible`/`invisible` classes control opacity and must not pick up Tailwind's
visibility utilities. Otherwise an inert live scrollbar remains painted over
the reading surface or compact-bootstrap overlay.

Live xterm follows output at the bottom. Its controller still
protects viewport intent across structural replay or column reflow: it restores
only a current operation, with no intervening viewport interaction and no
normal/alternate-buffer change. The session's saved static reading surface is
independent of those live-buffer operations, so a fresh bootstrap cannot
overwrite it or shift its anchor.

The [scrollbar comparison](media/terminal-scrollbar-visibility.webp) shows,
top to bottom, the leaked scrollbar, the corrected reading surface, and the
return to the live prompt. It uses the real terminal components with synthetic
output; the headless browser suppresses its own native scrollbar in captures.

Terminal tools delegate key behavior to the xterm controller and clipboard
helpers rather than putting those actions in each dock. `useTerminalImage`
owns the hidden file input, preview dialog, validation, upload call, and
shell-quoted path insertion. Its identity (`terminal`, target, active-tab
key, and enabled state) plus a generation token rejects a chooser, paste, or
upload callback that completes after the host or target has changed. The
find overlay sizes to the available width, so a narrow pane clips neither
its input nor its close control.

The image half of clipboard handling is registered by `useTerminalImage` with
`registerClipboardImages` on the current xterm input in capture phase. The
effect cleans up and registers again when the terminal identity changes; it
claims only image-file paste events from a terminal with a live image
handler and leaves text to the native xterm path. Without a live image
handler, **Tools → Paste** calls `pasteClipboard(term, refuse, { preferText:
true })`, which reads the clipboard once and pastes its text before any
image, so an Office copy pastes its text and an image alone gets the refusal
toast.

**Shared terminal geometry.** Every terminal renders the server's acknowledged
grid and subsequent `geometry` frames, including desktop writers whose panes
are larger than another writer's. `useXterm.geometry()` returns the local pane
measurement from FitAddon without resizing the renderer; `setGeometry()` queues
the server resize and optional attach reset between xterm writes. A font or
pane resize reports the local measurement, never the smaller rendered grid,
so a viewer cannot accidentally pin the shared minimum after it grows.
A pane resize is reported 100 ms after the pane stops changing, so the
terminal keeps its old grid during a drag. A font or follow change reports at
once. The server ignores a report of the size it already has.
Terminal padding belongs to the xterm element, not its host: FitAddon subtracts
the element's padding when calculating the rows and columns that fit.
Queued geometry work is discarded when its terminal is disposed.
The server queues geometry with terminal output. SSH and in-process dashboard
attachments request ordered framing, and the gateway emits the geometry frame
before the next output record; independent geometry and output pumps would
allow a repaint to reach xterm at the old size.

**The terminal on a phone.** The PTY is the per-dimension minimum over the
clients that impose a geometry on it, so a client that fits xterm to its own
pane reflows the agent's screen for everyone else. The protocol's answer is
the `follow` flag (`docs/local-gateway.md`): a follower renders the session
at the size it already is, is left out of that minimum whether or not it can
write, and is told the size in the ack and in a `geometry` frame after every
change. On `phoneScreen` - a coarse pointer on a screen narrower than `sm`,
from `src/lib/hooks.ts` - all three terminals follow: the session's terminal, its
shell tabs and the environment dock, each of which is a session someone else
may be watching at a desktop's width.

A following terminal therefore:

- sends `follow` in the attach header. `useXterm`'s `follow` option suppresses
  local measurements and resize reports, while `setGeometry()` applies the
  server's grid just as on desktop. The header carries `standardGeometry`
  (80x24) only for a session being created, such as a new shell tab. On phones
  the live terminal host exposes both axes. `useTerminalPan` reveals the
  cursor on entry, focus, input and viewport changes, without resizing xterm;
  a manual pan pauses following until a tap, focus or input resumes it. It
  rounds fractional viewport bounds inward so the whole cursor cell remains
  visible. History capture keeps the absolute outer pan offset separate from
  accumulated gesture deltas, including when disposal beats the next paint.
  Layout cleanup records the latest pan before host detachment, even if its
  scroll event has not fired. The integrated run-history surface owns both
  axes while reading, with live-grid panning disabled. Holding control still
  keeps this viewer out of the shared size calculation.
- does not ask for control on entry even on the member's own session. **Take
  control** is the only way in, and `disableStdin` holds until the ack grants write - that is
  what makes xterm's textarea read-only, so a tap on a mirror raises no
  keyboard.

**Sizing the PTY to a phone is not done.** A phone could size the PTY
while no wider client is attached, but the server keeps one grid and one
transcript per session, so: every keyboard open and close would resize the
agent's screen and make its TUI redraw; a desktop attaching or leaving would
flip the width, and output drawn at the phone's 45 columns stays in the
recorded transcript that later desktop viewers replay; and an older server
reads an unknown "size only when alone" flag as an ordinary writer imposing
its size, shrinking every desktop viewer. A phone therefore follows, and fits
on the client.

**Fit to width.** `useTerminalFit` (`src/components/terminal-fit.ts`), on
`phoneScreen`, sets xterm's `fontSize` so the followed grid's columns fit the
host's content box: proportional from the drawn `.xterm-screen` width,
floored to 0.25px steps, no larger than the chosen size and no smaller than
`minFitTerminalFontSize` (7px, `src/lib/term-font.ts`), below which the grid
pans. It grows only when the pane, the grid or the preference changes; a
render only shrinks an overflow, so device-pixel rounding cannot make it
oscillate. 80 columns fit a 360px screen at about 7px. The fitted size is
not stored: the store keeps `terminalFitWidth` (persisted, default on) beside
`terminalFontSize`, and `setTerminalFontSize` turns fitting off.
`useTextSizeStepper` (`terminal-keys.tsx`) backs the sheet's bottom row -
**A−**, the drawn size with **Fit**, **A+** - and the phone's Terminal tools menu: a
step is one whole pixel from the drawn size, and a step down to the fitted
size or below the 8px zoom minimum returns to fitting, so **A−** is disabled
while fitted. Only a phone shows the stepper; a tablet keeps the Terminal
tools items. A two-finger pinch on the host draws the size live in 0.5px steps;
on release it returns to fitting when it ends at or below the size fitting
would draw or below 8px, and otherwise stores the size rounded to a whole
pixel.

**Read first.** On `phoneScreen` `focusTerminal()` does nothing, so no
effect - a new shell, a tab change, a closed find bar - raises the soft
keyboard. Only a tap on the terminal's own textarea, or **Show keyboard** in
the more-keys sheet, focuses it.

`TerminalKeys` is shown under the host on any coarse pointer while the
terminal is writable, a tablet included. Its row does not scroll: **Ctrl**,
**Alt**, Esc, Tab, the arrows, Enter and **More keys** share the width at
44px tall. 4px apart. **More keys** (its trigger carries Radix's `aria-expanded`) is a
non-modal `Popover` above the row that keeps focus where it was: symbols a
phone keyboard buries, ^C, Home/End, PgUp/PgDn and Del; **F1–F12**, which
toggles the function keys; Show/Hide keyboard; and the size stepper last,
next to the row. It stays open while keys are tapped and closes on its
trigger or a tap outside. The keyboard label reads the textarea's focus and
whether the visual viewport has lost at least 120px from its tallest,
because Android's Back hides the keyboard and keeps focus. The stepper's
size readout stays focusable at full contrast while fitted, with
`aria-disabled`, rather than a greyed disabled button. Every key goes through
`terminal.input`, so the replay gate and `disableStdin` treat a tap exactly
like a keystroke, refuses focus on `pointerdown` so the keyboard stays as it
was, and then calls `focusTerminal()`, which a tablet honours and a phone
ignores. The row pads its bottom by `--keyboard-inset` (`keyboard-inset.ts`)
so it stays above an iOS keyboard.

Ctrl and Alt are sticky modifiers held in the host (`modifiers`,
`tapModifier`, `clearModifiers` on `XtermController`), because a soft
keyboard sends characters and never a modifier. `terminal-modifiers.ts` has
the rules: a tap arms a modifier for one key, a second tap within 400ms locks
it, the next tap releases it. A locked modifier stays `aria-pressed`, shows a
lock glyph and adds a visually hidden ", locked" to its name. `applyModifiers`
rewrites a single character into its control code (xterm's: Ctrl+Space and
Ctrl+` are NUL, Ctrl+? is DEL, Ctrl+Backspace is ^H) and/or an ESC prefix for
Alt, and the cursor, Home/End, paging and function-key sequences into
xterm's `1;<n>` modifier parameter form. A key it does not cover passes
unmodified and keeps the modifiers armed rather than spending them on the
wrong byte, and a paste (flagged from the DOM `paste` event and around
`terminal.paste()`, which Tools → Paste calls, since xterm hands either to
`onData` like a key) never takes them. The row's arrows, Home
and End send SS3 (`ESC O`) while the program has asked for application
cursor keys (`terminal.modes.applicationCursorKeysMode`).
Losing write access clears them.

In a session's normal buffer, a downward finger drag pans the live grid to its
top before handing off continuously to integrated history. Horizontal drags
do not enter history. Subsequent history swipes browse older pages or return
live at the bottom. Panning either surface does not resize the PTY or raise
an input keyboard. Oversized alternate screens use live-grid panning too;
when the grid fits vertically, application scrolling remains native. Shells
and the Environment keep native xterm scrollback.

- **The socket is `attach.ts`**, framework-free. It reuses `backoff()` from
  `src/lib/stream.ts`, splits paste input below the gateway's 64 KiB frame cap,
  and keeps callbacks bound to the current terminal host. The primary session
  header requests `screen:true` and `interactive:true`; shells and CLI
  attachments keep their existing stream modes. `screen:true` bootstraps the
  compact current screen and bounded scrollback. Upward scrolling fetches older
  normalized output through `terminal.history`, independently of the attach.
  The dashboard does not download the raw archive.
- **Controller lease and compact bootstrap.** A desktop owner's attach asks
  for write once a tile has shown the session's default view
  (Terminal for a Standard session); until then it is a mirror. Other members
  start as mirrors. The server grants write only
  when no controller exists; a second tab cannot become a second writer. A
  mirror shows who controls ("Nobody controls", "<name> controls", "Your
  other tab controls", with "(last known)" while the status is stale) and
  **Take control**, or **Request control** while someone else controls
  ([Multiplayer controls](#multiplayer-controls)). Live, acknowledged local
  control reads "You control" with a secondary **Release**, plus the
  `--control-light` tint behind the terminal toolbar while input is writable
  ([Control bar](design-system/motion.md#control-bar)). They
  never change layout, and return to neutral during replay or history
  reading and after release, mirroring, disconnect or a refused write. Starting sessions keep their spinner;
  ended sessions show no control and replay their recording, or say **This session
  has ended and left no recorded terminal to replay.** Whether a member may
  write is the server's answer: `-32001` downgrades the attach to a mirror
  and disables the control button. An
  occupied write request is a conflict and needs the host's shared confirmed
  takeover.

  The attach ack's `replay` count is the exact bootstrap/live byte boundary,
  even when a WebSocket frame straddles it. For a fresh, live, or finished
  dashboard session attach, those bytes are the compact current-screen snapshot,
  not the complete retained transcript. A valid same-incarnation
  `resume`/`cursor`/`resume_id` supplies only the bounded gap and keeps the
  warm screen. If the cursor or ring cannot serve it, `resumed:false` selects
  a compact snapshot fallback. `connectAttach` parses frame-sized operations
  through one serial xterm write chain. Input and terminal-generated replies
  remain muted through the final write callback; input can then open unless
  the user is reading history. The host stays hidden through two animation
  frames and structural viewport restoration, and remains behind a pinned
  reading surface until return-live. The attach never allocates a
  transcript-sized browser buffer.

  **Control changes stay on this WebSocket.** The client sends
  `{"type":"control","request_id":17,"write":true,"takeover":true,
  "control_generation":8}` (omit `takeover` unless explicitly displacing a
  controller). The ordered response has `type:"control"`, the same
  `request_id`, `ok`, optional `code`/`error`, and authoritative
  `has_control`, `control_session_id`, and `control_generation`. An
  unsolicited lease or steer-permission revocation has no `request_id`; it
  carries `ok:false`, `has_control:false`, and the exact revoked generation.
  An interactive attach remains open as a read-only mirror, with no replay or
  reconnect. Input carries the current `control_generation`; stale input is
  fenced. Take and release do not reconnect or replay, and the UI changes its
  writable state only from acknowledged metadata. Closing or reloading the
  tab sends that release on `pagehide` for a lease the tab holds
  (`routes/terminal/session.ts`), so a reload's write attach takes it
  straight back. A tab that never gets `pagehide`, such as one that crashed
  or a phone discarded, leaves the lease to its reconnect window.
- **A missing session is not a dead terminal.** `-32004` means the session has
  no PTY, and `internal/sshd/attach.go` refuses rather than waits
  for one, so the client is what has to tell a container that is still
  starting apart from a terminal that is gone. A `queued` or `provisioning`
  session is not attached to at all: the tab clears the pane and covers it with
  `TerminalSpinner`, the overlay the environment dock uses, reading
  **Starting the session's sandbox**, and reports no connection state while
  nothing is connecting. The attach effect already re-runs on `run.status`,
  so the session turning `running` attaches on its own. On a session that is up, a
  `-32004` is retried a bounded number of times on the usual `backoff()`
  before it counts as final, because the server names that case transient -
  recovery starts a session under a row that already reads `running` - and
  says the client's retry is what resolves it. Only then does the tab show
  the gateway's error.
- **A dead end gets no Retry.** Retry is offered on every refusal except on
  a session that has finished, where no session will ever answer it.
  `endedStatuses` is that set, and it mirrors `replayableStatus` in
  internal/sshd/attach.go, which is `domain.RunStatus.Terminal()`: the same
  answer decides whether a missing session is worth waiting out, so the
  client cannot drift from the server gate. A session waiting for a human is not
  finished, so it keeps both its retry and the gateway's own words. A session
  that never started has no transcript either, and its `run.reason` carries
  the provisioning failure, so the tab shows that reason directly alongside the
  shared session header. That substitution is keyed on the
  refusal's own code: only a missing session says anything about the session, so
  a revoked token or a withdrawn membership still shows the gateway's own
  message.
- **Every attach answers for itself.** The agent conversation slice is reset when the
  view mounts, and a successful attach clears the standing refusal. Otherwise
  a denial outlives the socket that produced it: leaving the tab and coming
  back would show a live terminal beside a stale error, with steering greyed
  out even after `run.handoff` granted it.
- **Interactive revocation stays on the mirror socket.** The server re-checks
  a live attach's authorization every few seconds. Losing the steer permission
  sends an unsolicited control notification on the existing interactive
  WebSocket; the client applies its exact revoked generation, disables input,
  and remains a read-only mirror without replaying or reconnecting. A raw
  legacy (non-interactive) attach retains the named **1008** close, reason
  `steer permission withdrawn`. Membership withdrawal also uses **1008**,
  reason `membership withdrawn`, and stops reconnecting. A refusal frame's own
  close is handled only when no prior control response explains it.
- **Live Find, zoom, and clipboard share xterm's key handler.**
  `xterm-host.tsx` chains zoom, find, and `clipboardKeys` in that order; the
  first to claim a key stops it reaching the shell. `clipboardKeys` claims
  copy shortcuts but leaves native paste alive. A native copy reaches xterm
  only while its input has the focus, so `registerTerminalCopy`
  (`src/lib/term-clipboard.ts`) listens on the document and serves an
  unhandled copy from the most recently used terminal that is on screen, not
  under `[inert]` and holds a selection; with the focus inside a `[data-tile]`
  only that tile's terminal qualifies. `Ctrl+Shift+F` opens the find bar
  `TerminalPane` (`src/components/terminal-pane.tsx`) places above the
  terminal. Live search uses `@xterm/addon-search`; while reading, the same
  bar delegates to loaded archive pages and frozen rows. **No matches** comes
  from the active surface's answer rather than a tracked count. The read
  surface handles the same find, copy and zoom shortcuts without forwarding
  typing or paste to xterm. `Ctrl+=`, `Ctrl+-` and `Ctrl+0` move
  `UiSlice.terminalFontSize`, clamped to 8-32px by `clampTerminalFontSize` -
  on the way in from a keystroke and again in the store's `merge`, because a
  same-version reload never reaches `migrate` and xterm does not validate
  `fontSize`. The size is one persisted preference behind every terminal,
  applied to the live instance and re-fitted rather than by rebuilding it,
  which would throw the scrollback away. The static reading surface scales
  with that same preference while preserving its row-relative anchor.
- **DOM renderer, deliberately.** `@xterm/addon-webgl` 0.19.0 can reuse stale
  glyph-atlas positions under heavy glyph churn (xtermjs/xterm.js#6038),
  garbling scrolled rows until a forced refresh; the DOM renderer never
  desyncs. The terminals render in the shipped JetBrainsMono Nerd Font Mono
  (`src/lib/term-font.ts`, declared in `src/index.css` from `src/fonts/`, so
  the build gives each file a content-hashed name under `_next/static/media`
  that browsers cache without revalidating), so agent TUIs get
  their powerline and devicon glyphs at the same advance as text. The terminal
  opens only once regular and bold faces are loaded, because xterm caches
  glyph metrics synchronously at `open` and would otherwise bake fallback
  metrics in.
- **Delivered messages need no extra terminal work.** Once a message to the
  agent is delivered, the server writes the attributed member-coloured banner
  into the PTY stream itself, so it arrives as ANSI and xterm renders it like
  any other output.

The terminal's colours are the one place the tokens cannot be used directly:
xterm needs resolved theme values rather than the CSS variables, so the view
reads the computed background and foreground off its own host element and
re-reads them when the dark class on `<html>` changes.

### Changes view and Publish

`src/routes/diff/` is the session's Changes view, and `src/store/diff.ts` holds
both what it renders and the overlap set the conflict chips read.

- **One strip, then the files.** A 32px strip (`strip.tsx`) holds the file
  count and `+a −d` totals, the Compare menu, the conflict chips, and on the
  right **Wrap lines**, **Refresh**, **More** (**Expand all files**,
  **Collapse all files**, **Review locally…**) and **Publish…**. A file list
  (`file-list.tsx`: status letter, name, folder, `+a −d`) runs down the
  view's left edge once the view itself is 780px wide - a container query,
  so opening Details narrows it too; narrower, the count in the strip is a
  menu of the same files. Picking a file opens it and scrolls its header to
  just under the strip. With nothing changed the view is the "No changes
  yet." empty state. `Land` (`land.tsx`) adds a row above the git card only
  after a pull put the session branch on this machine, with the same **Switch to
  it** as the pull's toast.
- **The card scrolls away; the strip stays.** Everything right of the file
  list is one scroller: `Land`, the git card, the strip with the review bar,
  then the patches. Scrolling down moves the card out of view while the
  strip sticks to the top and each file's header sticks under it, so a long
  list of checks never squeezes the diff. A view under 520px tall, such as a
  panel stacked with others, shows the `compact` card (next item), so the strip
  and the first files show without scrolling. The strip's measured height is the
  `--diff-top` CSS variable the file headers stick to, and the virtual file
  list's `startMargin` is its measured offset in the scroller.
- **The git card sits above the strip.** `components/workflow/git-flow.tsx`
  (`GitFlow`, model in `store/git-flow.ts`) is the session branch, its pull
  request, checks and merge readiness in one card that updates in place.
  The header is the pull request's title and `#128` linking to GitHub with
  **Draft**, **Open**, **Merged** or **Closed** and its mark, or the branch
  name before there is a pull request. Its commit list shows at most six
  rows (168px) and scrolls inside the card past that; the rest of the card
  takes the height it needs.
  With `compact` it is the header, the head row, one line of check counts
  and the primary action, with **Show N commits** unfolding the graph. The
  Session tree panel shows it so, and leaves it out while Changes is on
  screen in its tile. A compact card in Changes offers no **Review
  changes**, and its primary action stays the view's one filled button.
- **The graph is `run.git.log`.** One 28px row per commit under one SVG of
  two lanes: the session branch's commits (`commits`) on the accent lane, the
  base's commits the branch does not have (`upstream`) muted on the second,
  interleaved by time, and the merge base at the bottom. A merge curves into
  the base lane from its own row; the branch's first commit bends into the
  merge base. A row shows the subject (focusable, with the full subject in a
  tooltip), a mono pill with the branch or base name at its tip, the short
  SHA, and the author and age once the card is 420px wide. An upstream
  commit that touches a path a merge would conflict on (`paths`) is the
  needs-you colour with a count. More than eight commits fold into **N more commits**, which
  keeps the three newest upstream commits in sight and unfolds the rest; a
  `truncated` log ends in a row that says so, with dotted edges. The top row
  is the pending action, a hollow node with dashed edges to both tips:
  **Open pull request**, **Merge into main**, **Merged into main**, **Closed
  without merging** or **No commits ahead of origin/main**, with its state
  on the right: **2 conflicts** (a button whose popover lists the files), **3
  behind**, **not pushed**, **draft**, **ready**, **merged**, or what else
  holds the merge. The status line under the card reads "7 of 9 checks
  passed · 1 running · 2 ahead · 1 behind origin/main". A failed log read
  keeps the last graph on screen beside the error.
- **Checks, reviews and readiness come from GitHub.** Each check from the
  last `run.pr.feedback` is a pill, failed first, with its name and
  **passed**, **failed** or **running**; its tooltip gives its status and
  conclusion and the pill links to the check on GitHub. Under them, the
  latest approval or change request of each reviewer by name, and the review
  comments behind a disclosure (send them to the agent from the header's
  dialog). **Merge readiness** lists **Draft** for a draft, then **Checks**,
  **Conflicts**, **Review** and **Base**, each with its own mark; one not
  known yet keeps an empty mark's width and reads its state out. With a pull
  request, **Conflicts** and **Base** are GitHub's `mergeable` and
  `merge_state_status`: `CONFLICTING` is "GitHub reports conflicts with
  main", naming the file count when the session's log measured the same merge;
  `BEHIND` is "Behind main"; `BLOCKED`, a branch rule GitHub still
  enforces such as a second required approval, blocks the row and offers
  **Open on GitHub** instead of **Merge**; `UNKNOWN`, which GitHub answers while it is
  still computing, is **Not checked yet**. While the checkout has commits
  the pull request lacks, **Base** reads "Pull request head is behind the
  branch: 2 unpushed commits" and **Merge** is not offered. Before a pull
  request the log only predicts, against the checkout's last fetch of the
  base: "1 file conflicts with origin/main as last fetched" holds the row,
  and "None against origin/main as last fetched" is never counted as done.
  Anything not yet read, read from a failed refresh, or from a partial
  answer is **Not checked yet** or "Incomplete answer from GitHub", though
  a failure or change request it saw still counts. The heading reads
  **Ready to merge** only when every item is grounded.
- **One primary action, by state.** **Review changes** (outside Changes,
  with nothing to publish yet) opens Changes, as a panel on a desktop; **Open pull
  request** opens the Publish dialog, which also appears when the branch is
  ahead of its base with an empty patch; **Ask agent to resolve conflicts**
  sends the session, through `useAgentSend`, one message naming the base, its
  commit and every conflicting file the log found (or only GitHub's report
  when it found none against that base), under the composer's rules, and
  the receipt reads "Sent conflict list to Claude Code."; **Squash and
  merge** calls `run.pr.merge` with the pull request's repository, number,
  `expected_head` (the head on screen), `expected_base` and
  `expected_login`, after a
  confirmation that repeats the checklist, and its menu switches to **Create
  a merge commit** or **Rebase and merge**; **Open on GitHub** covers a
  draft, a blocked, an unpushed, a merged or a closed pull request. A merge
  GitHub accepted but has not done, as through a merge queue, shows `gh`'s
  output, or "GitHub has not merged #128; it is open.". Open, merge and
  resolve need a live session, the collaborator role and leave to steer the session
  (its owner, or anyone the session's protection and the workspace's
  `steer_others` allow), the rules the server applies; resolve also needs a
  member who may message the agent now. While the card
  offers an action, **Publish…** turns secondary, so the view keeps one
  filled button. A running action disables its button with a spinner and
  names itself in the status line. Every error, from the log, the feedback,
  a send or a merge, is shown as the server or GitHub wrote it.
- **The card reads on events, not timers.** The log is read when the first
  card for a session mounts and again on each `git.branch` event for the session (`gitSeq` in
  `store/workflow-signals.ts`), and with each 60s pull request poll, since
  a fetch moves the base without a `git.branch` event. The pull request is
  read again on `run.pr` and `git.branch`. One read
  of each is in flight per session (`store/coalesce.ts`). A refetch keeps every
  row whose commit did not change as the same object, so its memoised row
  does not re-render. A polite screen-reader region repeats the status line
  once it has held for a second.
- **The patch is fetched, the events only say when.** `run.diff` carries
  per-file stats and no patch text, so a snapshot bumps the session's `revision`
  and the view re-fetches the chosen comparison from `GET /api/v1/run/<id>/patch`
  (`docs/local-gateway.md`) whenever that has moved past the `fetched`
  revision the stored patch answers for. Counters rather than a stale flag,
  because a snapshot landing *during* a request would write true over true
  and then be cleared by the response: the answer records the revision it was
  issued at, and anything newer asks again. A failure records the revision
  too, so it cannot spin, and the patch already on screen stays beside the
  server's error and "The changes below are from the last diff that
  loaded."; the next snapshot or **Refresh** asks again. While the newest
  `run.diff` carries `not_current`, a `failed` `Callout` above the patch
  says "Diff not current since 14:02: " and the server's error, then the
  session's own report as in the changes bar; the next snapshot that
  succeeds removes it. Meanwhile the toolbar's file count ends in "as of
  13:58", the server's time on the newest `run.diff` that was current
  (`verifiedAt`): a live one, else the newest in the page `readPersistedDiff`
  reads, which the view calls itself when it opens before any live snapshot,
  as the changes bar does. While the newest `run.diff` carries `left_out`,
  the untracked files its snapshot left out because each alone is over
  128 MiB (at most three, largest first), a `neutral` `Callout`
  (`left-out.tsx`) titled "Left out of the diff" lists each path as plain
  monospace text on its own row with its size in whole MiB, rounded up,
  then "Untracked files over 128 MiB stay in the checkout but are not in the
  diff. Delete them, move them out of the checkout, or add them to
  .gitignore to remove this notice."; the next snapshot that leaves none out
  removes it. One fetch per
  session is in flight at a time, even across a remount of the view. A stored
  patch over 1 MiB is not re-fetched on a snapshot, so a reader is never
  frozen or reshuffled mid-read: the strip's button becomes **New changes ·
  Refresh** and loads them on click. The store keeps one patch per session and
  records which comparison it answers for (`from`); choosing another
  comparison shows a loading state and fetches at once, never the previous
  comparison's text. The loading state, after ~200ms, is a skeleton of a file
  header and ten lines of code, announced as "Loading the diff…". An empty
  comparison is an `EmptyState` with a branch icon and a title without a
  period ("No changes yet").
- **Files are split by scanning, then parsed when read.** `parsePatch`
  (`parse.ts`) finds each `diff --git` boundary and counts a file's
  additions, deletions and content lines without allocating a row per line,
  so a 20 MB patch splits in well under a second. A file's `lines` are parsed
  the first time something reads them, so a closed or off-screen file is never
  split into lines. A refetch hands the previous files back in, and a file
  whose text is unchanged is the same object, so its memoised rows and placed
  review comments are not redone.
- **Compare is a searchable menu.** The Compare menu (`compare-menu.tsx`)
  chooses what the patch is measured against, and its trigger names the
  choice; in a strip under 640px wide, as in a Changes panel, only **All
  changes** folds to the icon. Like the Files location picker it is a
  `Command` list in a `Popover`, with a search field on top that takes focus
  on open, except under a coarse pointer, where the keyboard would cover the
  list. **All changes** (the default)
  is the cumulative diff against the session's effective base, described as
  "Against main @ 1a2b3c4" with the base branch and the short sha the patch
  response names. **Since the session started** appears only when that base
  differs from the fork point on the session record (`base_commit`), meaning the
  session merged upstream work: it requests `?from=<fork_tree>`, so it also
  counts that upstream work. Under **Changes since**, newest first, is one row
  per message sent to the session (a `workspace.timeline` event of kind
  `steer`) and one per move of the session's own branch (a `git.branch` event
  with a `previous` commit; an extra repo's branch makes none).
  A message row shows the message on one line, with its first 500 characters
  as its tooltip, then its sender ("You" or the member's name; "Your Assistant",
  "Bob's Assistant" or "Bob (ChatGPT connector)" when an Assistant or a
  connector sent it) and its local time (with the date when not today). A
  commit row shows the commit's subject from `run.git.log`, read while the
  menu is open ("Commit" when the log does not hold it), then its short sha
  and time. Every loaded row is listed and the list scrolls; typing in the
  search field keeps, still newest first, the rows whose message and sender,
  or subject and sha, contain the text, and the list keeps the height it had
  so the field stays put.
  Rows load from `workspace.timeline` (`types: ["workspace.timeline",
  "git.branch"]`, `newest: true`, `limit: 200`, and the page before while one
  holds none) when the view first opens for a session on this page, and live
  events join them. Choosing a row reads the newest `run.diff` before that
  event's `seq` (`types: ["run.diff"]`, `newest: true`, `limit: 50`,
  `before_seq`), skipping an extra repo's, one without a `tree` and one that is
  `not_current`, paging back while the timeline says `more`, and requests
  `?from=<tree>`: everything that changed since the last snapshot recorded
  before the message or commit. A message first records the changes the watch
  has seen that are not yet in a snapshot, and a commit or any other HEAD move
  records them before its `git.branch`, so edits made before either count as
  before it. A message, or a commit the server publishes itself, as when the
  session starts a subsession, waits at most 2 seconds for that record and
  then goes on without it. An edit made within about 2 seconds after a commit
  counts as before it too. While a commit the
  [publish bound](../docs/teams.md#push-and-publish-bounds) refused waits to be
  published, edits made in the 10 seconds before its publish count as since
  it. The server records at most two of a VM's snapshots per 10 seconds, so on
  a VM session a message or commit within 5 seconds of the last snapshot
  records nothing first, and neither does a message or a commit the server
  publishes itself while the VM runs a guest helper from before
  [`SnapshotNow`](vm-guest.md#the-git-service): a snapshot trails a change by
  2 to 10 seconds, and by up to 60 while files keep changing, so edits made
  that close before such a message or commit count as since it. A watch that
  fell back to checking its files every 60 seconds
  ([failure-handling.md](../docs/failure-handling.md#raise-file-watch-limits))
  may see a commit only at its next check, counting edits made until then as
  before it, and in a VM reports the commit before recording the edits made
  before it, which then count as since it. With no snapshot before it the
  session had changed nothing, and the view shows the same patch as
  **All changes**; when the snapshots before it all failed, the read fails
  with their error. The diff grows as the session goes on and re-fetches on
  each new
  snapshot like the whole diff. The trigger reads "Since 14:02" for a message,
  with the start of the message as its tooltip, or "Since 1a2b3c4" for a commit, drops the
  word in a strip under 640px wide, and is filled while it narrows the diff. An
  empty diff reads "Nothing changed since the 14:02 message." or "Nothing changed
  since commit 1a2b3c4.". A failed read is a toast, "Changes since commit 1a2b3c4
  could not be loaded: " and the server's error, and the comparison stays as
  it was. While the rows load the list says "Loading messages and commits…";
  with none it says "Messages sent to this session and commits it makes are
  listed here."; a failed read shows "Messages and commits could not be
  loaded: " and the server's error with **Retry**. While the timeline says
  `more`, **Load older messages and commits** reads the page before
  (`before_seq`). A link
  with `file` or `diff: 'current'` selects **All changes**.
- **Big files start closed.** Each file (`patch-view.tsx`, `FilePatch`) has a
  sticky header with a chevron, its path, a status word and `+a −d`. A file
  over 500 lines or 256 KiB of patch text, a binary file and a deleted file
  start collapsed; the header then also gives the line count, or the size for
  a file big in bytes but short in lines, such as a minified bundle. Line
  counts here leave out hunk headers. An opened file over 500 lines renders
  its lines through `virtua` in a box of its own. A patch over 1,500 lines in
  total or over 100 files also mounts only the files near the screen, so a
  large diff costs the rows on screen rather than one DOM node per line. The
  file list virtualizes past 100 files, and the strip's file menu lists the
  first 100 and says how many more there are. A line renders at most 3,000
  characters followed by "… N more characters"; review comments still quote
  the whole line. Lines carry old and new line numbers, which `parse.ts`
  reads from the hunk headers.
- **The path opens the file.** Clicking a file's path opens it in the session's
  [Files view](#files-in-a-session) (`openInFiles` in `routes/files/open.ts`),
  without leaving the session. It needs a session that has a Files view. Binary files
  and files the current diff shows as deleted have no link.
- **A link can name a file.** A navigation to the session route with
  `view: 'changes'` and `file: <path>` selects **All changes**, expands that
  file and scrolls to it once the diff has it; `diff: 'current'` selects
  **All changes** alone. The Chat view's changes bar opens these through
  its tile, as the Changes switch does. `file` is not written to the
  address.
- **Lines take comments.** A review comment is a note on one line or a range
  of lines of the diff, held in this browser until it is sent to the agent.
  Each line's number gutter takes a click (`LineGutter`,
  `components/ui/line-gutter.tsx`) and shows a `+` while the pointer is on
  the line or the gutter has focus, and nothing otherwise. A click opens an
  editor under the line (`comment-card.tsx`). **Comment** or `Mod+Enter` pins
  it, **Cancel** closes it, and `Esc` closes one nobody typed into. A pinned
  comment has **Edit comment** and **Delete comment**. For a range, drag
  across the gutters, Shift-click another line while the editor is open, or
  hold `Shift` with `↑`/`↓` and press `Enter`; a range stops at the edge of
  its hunk. A file's gutters are one tab stop and `↑`/`↓` move between its
  lines: only the line the keyboard is on has a real button, so a long file
  adds one control to the page and to a screen reader, not one per line. On a
  touch screen a tap on a line shows its `+`, and a tap on another
  line while the new editor is still empty makes the range. A new editor
  nobody typed into closes when another opens. Commented lines keep a tinted
  gutter and the file header counts its comments. The Files diff pane and the
  Publish dialog pass `FilePatch` no `review`, so their lines stay plain.
- **A review is one message.** The review bar (`review-bar.tsx`) is a row
  under the strip that exists only while a pinned comment waits or the last
  send has a receipt. It holds the count, **Discard** behind a confirmation,
  and **Send to agent**, the view's filled button while it shows (**Publish…**
  turns secondary). Sending builds one message (`reviewMessage` in
  `review.ts`): a numbered block per comment in file order then line order,
  each with `path:line` or `path:start-end`, the lines in a `diff` fence with
  their `+`, `-` or space markers, and the comment. Line numbers are the new
  file's; lines that were only removed give the old numbers and `(removed)`.
  An open editor's text is sent in place of the pinned text; an empty one
  leaves the pinned text as it is. A sent or queued review clears the comments
  it carried, except one changed while the request was out, and leaves "Sent 2
  comments to <agent>." with **Open the chat**; the receipt reads the room
  message from the store, so a later denial or failed delivery replaces it. A
  send the server refuses, cannot deliver or cannot vouch for keeps every
  comment and shows the server's error in the bar, beside the reason when the
  session has since stopped taking messages.
- **`sendToAgent` is the send path.** `src/lib/send-to-agent.ts` takes a session,
  the text and, when the tab holds it, the control lease. It posts a room
  `steer_request` and returns the room message, whose `state` is the receipt,
  so the composer's rules in [Session control](../docs/terminal.md#session-control) apply
  unchanged. A send the server has not answered keeps its idempotency key by
  session and text until it is answered or another member signs in: the same text
  sent again is delivered once, whatever went to the session in between.
  `useAgentSend` (`agent-send.ts`) wraps it for the review bar and the pull
  request panel: it passes the lease and, for the owner of a session nobody
  controls, takes it first (`useImplicitControl`); anyone else's message
  waits 45 seconds for the controller, and both surfaces say so. **Send to
  agent** is disabled, with the composer's own sentence beside it, for a
  finished, starting or switching session, a Background session, a protected session and
  a member who may not message the agent; an ended session the viewer can
  resume reads "This session has ended. Resume it to send this.", since only
  Chat's box resumes a session to send. Both surfaces word their receipts
  with the same `receipt` function.
- **A pull request's feedback is one click from the agent.** The check state
  in the session header ([Header](#header)) opens `publish-feedback.tsx`, a
  dialog that is a bottom sheet on a phone: the pull request's title linking
  to GitHub, its state and target, then **Checks** and **Review comments**
  from the last `run.pr.feedback` answer, with **Refresh** to ask again.
  Failing checks come first, then running ones, each named with its
  conclusion and linking to its page on GitHub; passed checks fold into "7
  passed" under them, and are listed outright when no other check is.
  Comments are the pull request's
  conversation, its inline review comments with their `path:line`, and
  reviews that approve, request changes or carry text, oldest first. Each
  failing check and each comment has **Send to agent**, which sends one
  message: the pull request, its target and head, then the check's name,
  conclusion and link, or the comment with its author, lines, commit and
  diff hunk. The server returns no log for a check, so none is sent; the
  link is what the agent reads it from. The row then shows the receipt, "Sent
  1 check to Claude Code." with **Open the chat**, or the server's error
  with the button still there. One send is out at a time: the other rows'
  buttons are disabled from the click until the server answers, including
  while the owner's tab is taking control, and a send whose control never
  arrives says so and frees them. GitHub's own error, when the read fails,
  shows above the lists with the last answer kept under it.
- **Comments follow their lines.** Unsent comments sit in their own Zustand
  store in `review.ts`, keyed by session, for the reason composer drafts do. They
  survive switching views, opening another page and every diff refresh, and
  end with the page, a deleted session or another identity. A comment stores the
  lines it was written on - kind, text, old and new numbers - and which
  comparison that was: `''` for All changes, `start` for Since the session
  started, `since:<tree>` for a message or commit, naming the snapshot the
  diff starts at (`''` when there was none before it). `locate` finds those lines in the
  diff on screen: at the same numbers first, otherwise where the same block
  appears exactly once. A comment therefore follows code that moved, and is
  never pinned to one of two identical blocks by guess. A comment whose lines
  the diff no longer shows is kept and marked **Outdated** with its quote, at
  the top of its file, or above the files when the file left the diff; it is
  sent with that quote and a note that the lines changed. A comment written
  on another comparison shows wherever its lines appear and is counted
  otherwise.
- **Colour is the whole of the highlighting.** Added and removed lines use the
  `diff-add` and `diff-del` tokens. The dashboard never edits code, so there
  is no editor and no language grammar. The server sends complete session diffs
  up to 64 MiB, and the parser stays tolerant of incomplete input.
- **Long lines wrap or scroll, and the pointer picks which first.** **Wrap
  lines** starts on for a coarse pointer and off for a mouse. The choice is a
  persisted view preference on the UI slice (`diffWrap`), which the Files diff
  pane and the Publish dialog's diffs read too.
- **Review locally is a dialog.** **More → Review locally…** shows the two
  copyable `git` commands that read the session branch in the linked repository,
  with the branch shell-quoted when it needs it, and the output of the last pull (`review-commands.tsx`). It is gated on the
  `pull` local verb: a gateway without it - a phone on the server's
  dashboard - has no repository for those commands to run in.
- **Publish is two steps.** **Publish…** appears with `run.git.status` once
  the diff has a file, and opens `publish-dialog.tsx`, a bottom sheet on a
  phone. One line above both steps names what they act on and as whom,
  "`cloudfield/run-1` at `4f9c2a7d` · as Ada Lovelace · GitHub ada-l", with
  **Refresh status** beside it and the status's own errors under it. **1 ·
  Commit** selects changed paths, reviews their worktree and staged diffs and
  untracked contents, and runs **Commit selected**. **2 · Push and pull
  request** is where the dialog opens when the first status has nothing to
  commit. The dialog's state lives in `publish-state.ts` and stays mounted
  while the session is open, because the Changes view stays mounted after its
  first visit, so a typed message and a PR creation whose outcome is
  uncertain survive switching steps, closing the dialog and switching views.
- **The destination is two sentences.** Step 2 (`publish-push.tsx`) says
  where the work goes instead of asking: "Pushes commit `4f9c2a7d` to
  `https://github.com/acme/app.git` as branch `cloudfield/run-1`. Never a force
  push." and "Opens a pull request into `acme/app:main` from
  `ada/app:cloudfield/run-1` as **ada-l**. It is not merged from here." Under
  them sit only what the member writes, **PR title**, **PR description** and
  **Draft PR**, and the buttons. A pull request the branch already has
  replaces the second sentence with its number, title and state, linking to
  GitHub, and the title fields go. A push to anything but GitHub says no
  pull request is filled in.
- **Push and PR are independent.** A continued branch starts with push
  only. **Commit** shows the file count; **Push** can be used directly.
  A launch from a PR matches its exact head repository, not just the
  name. **Open a pull request** exposes the editable base. The push remote,
  URL and branch and the PR's repository and head fields sit behind one
  disclosure with **Discover existing PR**, the full HEAD, the agent
  account's id and the branch's upstream. It opens by itself only when a
  sentence cannot be written or a destination refused: no checkout Origin, a
  remote with several push URLs, a detached HEAD, a refused push, a failed
  lookup or a failed creation. The reason is on screen with it, in place of
  the sentence or in the outcome under it.
- **Defaults come from the checkout.** Every field starts from what the
  checkout and the workspace already say (`publish-target.ts`), follows each
  status refresh, and stops following once the member edits it. The push
  remote is the branch's upstream, else `origin` when the workspace has a
  checkout Origin; without one `origin` is the server's own repository, so
  nothing is chosen. The push URL is the remote's, when it has exactly one,
  and the branch is the upstream's or the checkout's. The pull request's head
  is that push when its URL is a github.com repository, its base branch is
  the session's, and its repository is the one the workspace's source mirror
  reads (`workspace.mirror.status`), which for a fork Origin is the
  upstream; without a GitHub mirror it is the head repository. The title is
  HEAD's subject (`head_subject`) once the session has a commit of its own.
- **One button publishes, and says how far it got.** With no pull request
  yet the filled button is **Push and open pull request**: it pushes, and
  only if the push landed opens the pull request. Each half reports under
  its own sentence, **Push outcome** and **PR creation outcome**, with the
  server's error and output, so a push that landed stays "Pushed: yes"
  whatever the pull request did. After such a partial result the filled
  button is **Open pull request**, which only creates. **Push only** sits
  beside both. A branch with a pull request, or a push that leads to none,
  has **Push branch** alone. An uncertain creation leaves **Reconcile PR
  read-only**, which looks the exact target up and never creates.
- **The server holds the fences.** Nothing is pushed or opened unless its
  sentence is on screen, and every mutation names the branch and HEAD in
  that sentence: the server refuses it when the checkout moved, refuses a
  push unless the remote still has exactly that URL, and refuses a creation
  when the GitHub login is no longer the one shown. The dialog looks for an
  existing pull request by itself (`run.pr.status`) after every status read,
  which follows opening the dialog, **Refresh status**, a commit and a push,
  provided GitHub is logged in and the target is complete. Editing a field
  stops that until **Discover existing PR** is pressed, so a half-typed
  target is never looked up, and a pull request can be opened only after a
  lookup of the exact target on screen has answered.
- **Conflict chips write their list out for a finger.** The overlapping file
  names live in the chip's tooltip, which a touch screen cannot open, so on a
  coarse pointer the same list is rendered as visible text beside the chip.
  The server names the first three shared files of each pair and counts the
  rest, so the list ends "and n more"; a Lanes overlap link reads every file
  of its pair when opened (`run.overlaps` with `run_id` and `peer_run_id`).
- **Conflict chips are advisory.** `conflict-chips.tsx` registers an overlap
  count into `card:meta`, whose popover lists the chips, and the Changes view
  renders the chips in its strip. It reads the overlap set the conflict radar
  reports (`run.overlaps` at hydration, then `run.overlap` events), names the
  file and the other member, and navigates to their session. Attribution comes
  from the sessions the store already holds; an empty peer list means the overlap
  cleared and the chip goes.

### Multi-repo sessions

A session launched with extra workspaces carries `repos` (`RunRepo`: workspace id,
name, container path, branch, `primary`), the primary first; a single-repo session
has none and shows none of what follows. The dashboard offers it only when the
gateway lists the `run.repos` method.

- **Launch.** With another workspace to add, New session shows **Extra
  repos** (`launch/extra-repos.tsx`), whose **Add** opens a checklist of the
  member's other workspaces. Each pick becomes a chip and goes out as
  `extra_workspace_ids` on `run.launch`; the repo
  is checked out at `/repos/<name>`. A subsession inherits its parent's
  extra repositories.
- **Changes.** The view gains a **Repos** tab strip above it: one tab per repo
  with its changed-file count, then **All repos**. The choice is the `repo`
  query parameter of `?run=<id>&view=changes`, also kept beside a panel
  (`&main=changes`): a workspace id, or `all`. Without it, Changes shows the
  primary repo when it is already in front, for a file, and on Back or
  Forward; brought forward from elsewhere, it keeps the repo its tab holds.
  The primary tab is today's view unchanged. Another repo
  (`repo-changes.tsx`) shows that repo's files against its base, with its own
  review comments (kept under `<session id>#<workspace id>` in `review.ts`),
  **Publish**, pull request and **Merge** (squash); every call carries `repo`.
  It has no Compare menu: a comparison starts at one of the session's diff
  snapshots, which exist for the primary repo only. The primary tab's count comes from the session's snapshot, and from a `run.patch`
  read until the first snapshot arrives. **All repos** lists each repo's changed files under its name, branch
  and pull request; a file opens in its repo. Paths in a repo are relative to
  that repo. Each repo's **All repos** section and an extra repo's tab show
  the primary tab's "Left out of the diff" notice for that repo from the
  `left_out` of the same `run.patch` reply its files come from, so it
  changes when a `run.diff` of that repo refetches the patch.
- **Files.** With extra repos the view gains a **Repos** strip above the tree.
  An extra repo's tree, files, saves and diffs send `workspace_id` of the
  primary plus `repo` (the server refuses another `workspace_id`), and open
  files are keyed by `repo` as well. The changed-file dots come from that
  repo's patch.
- **Pull requests.** A pull request is tracked per session and repo in
  `publish-pr.ts`. The [header](#header) leads with one of them, as
  `api#412`, and counts the rest as **+N PRs**; [Details](#details) groups
  every repo's branch and pull requests under the repo's name, each
  tracked one with a button that opens that repo's checks and review
  comments.
- **Names.** The session header, sidebar rows and board cards read `repo +N` when
  the session has extra repos.

### Browser view

`src/routes/browser/` is the session's **Browser**: on a desktop a
[panel](#panels) beside the main view, which can also open in a
[tile](#session-tiles) of its own, and on a phone a tab. The local SSH
gateway and the server-hosted tailnet gateway serve it in the same bundle. It shows the
session's own Chromium, which the server starts beside the session's container in the
same network namespace, so `http://localhost:3000` is the app in the session, not
the phone or laptop looking at it. The desktop can instead host the session's
shared browser locally for a forwarded site. It keeps guests in a separate
partition and connects the session's browser operations over `/ws/dev/preview`.
A separate tab opened at the local address never joins that connection.
No debugging/CDP endpoint is exposed to the dashboard.

Opening the view reads status, pages and the control lease; it starts no
browser. It re-reads every 1.5 seconds while the tab is visible and the session
is live. The first page starts the browser, which takes longer than later
pages; the pane says **Starting the browser** meanwhile. A server that cannot
run one answers the status read with its reason, and the pane shows that
reason under **Browser unavailable**. A status read that fails shows its
error the same way:

```
dev.browser.status: scheduler: the session has no live environment: the session is provisioning
```

**One row of chrome** (`index.tsx`), a `toolbar` named "Browser", in the
panel head in the workbench. The toolbar's own width, measured, decides what
folds into **Browser actions**, with touch controls counted half as wide again
and **Open in my browser** and your avatar taking their own room first:

- **Back**, **Forward** and **Reload**, icon buttons whose tooltips carry
  their shortcuts. Reload is a spinner while a navigation this tab started is
  in flight. In a toolbar narrower than 380px, Forward is the first item of
  **Browser actions** after the Viewport choices, and keeps its shortcut.
- The **Address** field (`address-bar.tsx`).
- **Ports** (`ports.tsx`): how many ports the session is listening on, with their
  list behind it.
- **Keyboard**, on a coarse pointer only: it opens the phone's keyboard for
  the page, which a tap on the page deliberately does not.
- **Annotate**, a toggle; see Annotate below. Under 300px it starts from
  **Browser actions**, with **Screenshot** and **Open in my browser**, and
  while it is on its toggle takes the place of **Keyboard**.
- **Console and network**, a toggle that counts the rows not yet seen; see
  Console and network below. In a toolbar narrower than 380px it is in **Browser
  actions**, and that button carries a short red stroke instead of the count.
- **Viewport**, a chip at the address field's end that opens a menu: **Fit the
  pane**, **Desktop** 1280 × 800, **Tablet** 820 × 1180, **Phone** 390 × 844.
  In a toolbar narrower than 580px (760px with Desktop | Server browser) the
  same choices head the **Browser actions** menu instead.
- **Browser actions**: **New page**, **Screenshot**, **Release control**
  while this tab drives, **Close page…** and **Reset browser…**.
- Who is driving, when it is not nobody; see Control below.

A second page or a popup adds a `tablist` named "Pages" under the toolbar;
with one page there is no strip. A page that opened by itself carries a short stroke
and "(new)" in its name until it is selected. Selecting a tab selects that
page for the agent and every other viewer. **New page** opens a blank page
and puts the caret in the address field.

Under the chrome there is only the page. Before one is open the pane reads
**Open a page** over the ports the session is listening on, each a button that
opens it (see Ports below), and the address field has focus, except on a
touch device and in a tile that is not the focused one. A message
about an action,
such as a failed navigation or who is driving, is laid over the top of the
page with a **Dismiss** button, so it never changes the page's size.

**Address.** `normalizeAddress` (`address.ts`) gives a scheme to an address
typed without one, because the server accepts absolute `http(s)` URLs and
`about:blank` only: `localhost`, `*.localhost`, an IPv4 literal or a bracketed
IPv6 literal becomes `http://`, any other host `https://`, and an address
that already has a scheme is sent as typed. There is no search fallback and
no history. Focus selects the whole address. What is being typed is kept
until it is submitted, dropped with Escape, or the page moves on while the
field is not focused. Enter navigates the selected page, or opens the first
one. Enter pressed while another action is still in flight runs when that
action ends; of several, the last one. Once its own address has opened, the
field hands the keyboard to the page, unless focus has moved or something
else was typed meanwhile. A navigation the server refuses shows the server's
message and leaves the typed address in the field:

```
dev.browser.navigate: browser: page.goto: net::ERR_CONNECTION_REFUSED at http://localhost:3000/
```

With a page open, the focused field is a `combobox` that offers the listening
ports whose address contains what is typed, in a `listbox` under it. Up and
Down choose one, Enter or a press opens it, and Escape drops the offers with
the draft. With no page open the pane already lists them.

**Ports.** `usePorts` (`ports.tsx`) reads `dev.port.list` when the view opens
and every three seconds while the view is shown, the browser tab is visible
and the session is live. Nothing is pushed, and a server without the method gets
none of this. A port reads as the address that reaches it from inside the session
and the name of the executable listening, as in `localhost:5173 node`:
`localhost` for a port bound to every interface or to loopback, the address
itself for any other binding (`portAddress` in `src/lib/ports.ts`). The ports
are listed before a page is open, behind **Ports** in the toolbar, and under
the address field. Picking one opens it like an address typed and entered:
the first interaction takes the lease, and the keyboard goes to the page once
it is open. With nothing listening the pane says what to do:

```
Nothing in this session is listening on a port yet. Start a server in the Terminal, or ask the agent to, and it appears here.
```

A read that fails shows the server's error where the list would be.

The desktop and local gateway watch running sessions for websites even when
this pane is closed. Each port has one row with the session address, the
forwarding switch and the external open button. When forwarded, the row also
has a copy button and shows the local port if it differs. OAuth callbacks
still require the exact port. See [Forwarding a port](../docs/local-gateway.md#forwarding-a-port).

The server-hosted dashboard has no machine of the viewer's to open a port on.
There the button is **Open on your own computer**, and it shows
`cloudfield forward <session-id> <port>` beside **Copy the command**.

**Control.** Input to the page is serialized by one lease per session browser
(`dev.control.*`, surface `browser`). The server fences every mutation by the
lease's session and generation, an agent may take a free lease but never one
a person holds, and a person may take over from anyone; see
[coordination.md](../docs/coordination.md#development-terminals-browser-and-captures).
A lease held over HTTP does not expire, so the dashboard holds one only
while the Browser is what its user is working in:

- Nobody driving: the first click, key, scroll, toolbar action or Enter takes
  the lease without asking and then acts, so the first click lands on the
  page. A click beside a page that does not fill the pane takes it too. There
  is no **Take control** button.
- This tab driving: your avatar with its control ring ends the toolbar,
  **You are driving** beside it in a wide head, and **Release control** in
  **Browser actions**.
- Someone else driving: the driver row under the head names them ("The agent
  is driving", "Pat is driving", "You are driving in another tab") beside one
  **Take control** button, which displaces exactly the lease it shows. Until then every action
  here does nothing but say who is driving.
- The user goes elsewhere: the tab releases its lease, so the agent or a
  teammate can drive. Elsewhere is the window losing focus or being hidden,
  the view or the dashboard being left, and focus or a key press landing in
  another part of the dashboard, such as the composer in the tile beside a
  Browser tile. A menu or a dialog does not count, since it may be the Browser's
  own. An action still running when focus or a key lands elsewhere in the
  dashboard, such as the first page opening, finishes and then gives its
  lease back, and takes no focus back with it; so does a terminal link
  opened in a Browser tile while the keyboard stays in the terminal's tile. A
  press on the page whose lease arrives after that is dropped with the
  lease. A press, a touch or a wheel in the Browser is a return to it,
  though none of them moves focus. A status read that finds this tab still
  holding the lease while its user is away, because a release failed,
  releases it again. Nothing is shown as blocked on return; the next
  interaction takes the lease again when it is free. A wheel over a window
  that is not focused takes nothing. The release is sent `keepalive`, so it
  survives the tab closing.

A reload starts a new tab-local control identity. A lease the old one still
holds reads "You are driving in another tab".

**Viewport.** While this tab drives, the page's viewport follows a target:
the pane's size (`paneViewport` in `viewport.ts`, inside the 240-2560 by
240-1600 the server accepts) or the chosen preset. A mismatch is corrected
250ms after it last changed, but not until the page has had no input for half
a second, and never while a pointer is down, text is being composed or an
earlier correction is still being applied: a resize invalidates input aimed
at the old viewport. The first page opens at
the target. A preset is remembered for the
session while the dashboard stays open (`browserPresets`). Presets change the
real remote viewport, not the displayed image, and emulate no user agent or
hardware. A page someone else drives keeps their size here and
is shrunk to fit; a frame is never enlarged, so a preset smaller than the
pane shows at its true size.

**Stream.** The page arrives as frames on `/ws/dev/browser/{run_id}`
(`surface.tsx`), one bounded binary frame per WebSocket message (16 KiB
metadata and 2 MiB image maximum). The page renders at pixel ratio 2, so an
image has up to twice the page's width and height, at most 2560x1600 pixels;
the canvas keeps every image pixel and shows the frame at the page size the
metadata gives. An older companion's page-size images show the same way.
The view keeps one pending compressed image
and one decode, closes decoded bitmaps after painting, and never builds an
image history. A stream that closes or is refused reconnects by itself after
0.5, 1, 2, 4 and 8 seconds, with the last frame still on screen and the lease
untouched. A press the page still held is released and what was queued is
dropped; until a fresh frame is painted the page takes no input, since the
real page may have changed under the frame that stopped updating. When the
sixth attempt fails the pane shows **The page stream
stopped**, the server's last refusal or the socket's close reason, and
**Retry**.

**Input.** Click or touch the image to interact. Keys carry their modifiers,
pointer gestures include button and click count, wheel input scrolls the
remote page, and up to ten touch contacts retain distinct IDs. Committed
composition/IME text is sent once rather than forwarding intermediate
candidates. Input uses the metadata of the frame actually painted, including
page revision and viewport ID; coordinates exclude the margin around a shrunk
frame and undo image/page scaling. The ordered input buffer is capped at 32
operations and one second, not counting the time taken to acquire a free
lease; redundant moves for the same contact are coalesced. A changed frame
identity, expired input or changed authority discards pending input with a
visible message. Failed mutations are not retried or replayed. While a toolbar
action or a viewport change is in flight, input is dropped without a message.
A press still held when a toolbar action starts is released first, because
its release could not follow an action that changes the page.
Native hardware-bound login flows and identity providers which reject
automated Chromium remain limitations; use test accounts rather than
importing a personal browser profile.

**Shortcuts.** The page receives every key pressed on it, so the four
Browser bindings are matched first and kept from it; see
[Keyboard and focus](#keyboard-and-focus). The address-bar shortcut shows the
Browser first when no tile shows it. It is also the way out
of the page for a keyboard user, since Tab goes to the page.

**Links from a terminal.** `openRunLink` (`open.ts`) is the link handler of a
session's agent terminal and shells. An `http(s)` link to `localhost`,
`127.0.0.1`, `0.0.0.0` or `[::1]` is recorded in `browserRequests`; the tile
that carries the session's controls shows the Browser, or the tile that
already holds it takes the focus, and the Browser opens
the address as if it had been typed. A path in the session's checkout opens in
its [Files view](#files-in-a-session). Every other link opens in a new tab as
before, and an OAuth callback link is still intercepted first. The
address-bar shortcut uses the same record with an empty address.

Switching to another session view or closing the dashboard detaches observation
only. The app, pages and login continue according to the session's lifetime.
**Close page…** and **Reset browser…** take the lease like any other action
and then confirm in the shared `AlertDialog`. Close removes the selected page
for everyone while leaving the other pages and the session; Reset destroys
shared pages, cookies and logins. Each confirmation captures the session and
control identity and generation, plus the page and revision for Close. A
replacement page, session or authority invalidates it rather than retargeting
the mutation; that includes the lease released by a window blur. Cancel
restores focus to **Browser actions**, and raw failures remain readable in
the confirmation. Closing the session owns stopping the companion itself.

**Annotate.** A person points at what is wrong instead of describing it.
While **Annotate** is on (`annotate.tsx`), the pointer picks elements and
sends the page nothing. Moving it outlines the element under it with a label
such as `button#save 120 × 36`; a click, or a tap on a phone, opens a card
beside that element. The card names the element, shows where it comes from
(`src/components/SaveButton.tsx:12:5` when the page exposes it, its selector
otherwise) and takes the comment. **Comment** pins a numbered marker;
**Cancel**, or Escape in an empty card, drops it. A marker opens its note to
read, edit or delete. Leaving the mode, by the toggle, its shortcut or `Esc`,
keeps what an open card holds.

The outline is drawn beside the canvas from the bounds `dev.browser.inspect`
returns, one read at a time and at most ten a second, so it can trail the
pointer by a frame. Nothing is injected into the page. Inspection is a read:
it needs no control lease, so a page the agent is driving can be annotated
without taking over, and annotating never takes the lease. The wheel still
scrolls the page; keys do not reach it. Markers show while Annotate is on and
the Browser shows the page they were made on at the same viewport size, and
they follow the page's scroll. Picking needs a pointer; a screenshot note and
the console rows below do not.

A server without the method, or a session whose browser companion is older than
the server, cannot annotate. The toggle is dimmed, and its tooltip and a
notice give the reason in the server's words:

```
dev.browser.inspect: this session's browser companion predates dev.browser.inspect; update the server's browser image, then stop and reopen the session to replace the companion: browser: invalid_request: Unknown browser operation
```

**Screenshot** calls the real capture API at its own recorded boundary, not
a canvas copy or the last received frame, and needs no lease. It creates a
private transient capture and a note for it, with its card open: words for
the agent are optional, **Keep as evidence…** opens **Captures** (see
[Captures](#captures)), where a
member inspects and retains it, and **Remove** takes it out of the message
while the capture stays in the session. Taking a screenshot does not publish or
retain anything.

**Send to agent.** Once there is a confirmed note, a screenshot or a ticked
row, a bar under the toolbar (`feedback-bar.tsx`) counts them, "2 annotations,
1 screenshot, 1 failed request", beside **Discard** and **Send to agent**. It
is the Changes view's review bar for a page: one message, sent under the
Chat composer's rules (`useAgentSend`), with delivery reported the same
way. A refused send leaves everything in place under the server's reason.
Sending first uploads each annotated element's picture through
`terminal.image`, which returns a path inside the session. The picture is cut in
the dashboard from the frame that was on the canvas when the element was
picked, with 12 page pixels around it, at the frame's own density, or at page size when that picture would pass the 8 MiB upload limit. A gateway
without `terminal.image` sends the
notes without pictures. The message (`feedbackMessage` in `feedback.ts`)
gives the page URL and viewport, then for each note what the person wrote
followed by what the page says:

````
Feedback from the page in this session's browser: 1 annotation, 1 failed request.
Each screenshot path is an image file inside the session; open it to see what I saw.
Page: http://localhost:3000/settings (viewport 1280x800)

1. button "Save changes"
The label is cut off at this width.
- Screenshot: /home/aether/.aether/terminal-images/image-4f2c.png
- Selector: button#save
- Source: src/components/SaveButton.tsx:12:5
- Component: App > Toolbar > SaveButton
- Role: button
- Name: Save changes
- Text: Save
- Attributes: id="save" class="btn primary"
- Bounds: x 40, y 30, 120 x 36
- Styles: display: block; position: absolute; width: 120px; ...
```html
<button id="save" class="btn primary">Save</button>
```

Failed requests (http://localhost:3000/settings):
- 12:01:04Z GET http://localhost:3000/api/user 500
````

A line is left out when the page has nothing for it: `Source` needs a
development build of React 18 or earlier, `Component` any development build
of React. HTML is trimmed to 1200 characters. No form control's value is in
the message; see `inspect` in
[coordination.md](../docs/coordination.md#development-terminals-browser-and-captures).
A screenshot note names the capture's own path in the session. One message
carries at most 20 notes. What waits to be sent is kept per session while the
dashboard stays open, across view switches.

**Console and network.** The strip under the page (`logs.tsx`) stands in for
developer tools, which a streamed browser cannot offer. It lists what the
server has recorded for the selected page, read every two seconds while the
Browser is shown: console errors and warnings, uncaught errors, and requests
that failed or answered 400 or above. `console.log` output and requests that
succeeded are not recorded, and the empty strip says so. The toggle counts
the rows that arrived while the strip was closed. Ticking rows, or the
header's box for all of them, adds them to the bar above.

`web/e2e/development-browser/` adds real-server Playwright scenarios using the
existing server/SSH-gateway harness, a Node 22.14.0 app process bound only to
run-loopback, and the real browser companion. They cover the first page from
the address bar, invalid credentials, cookie-backed sign-in/logout, module
hot replacement without logout, desktop/phone input, native Chromium
composition, multiple touch contacts, same-page run-principal actions,
popups, fit-to-pane and presets, silent acquisition, watch/takeover and stale
control/viewport rejection, and annotating an element of a page the agent is
driving, with a failed request, into one message. The app container publishes no host port.
Use the normal E2E binary/build prerequisites and a built `aether/browser:test`
image, or the harness's inherited `AETHER_BROWSER_IMAGE` override. The
deterministic harness only holds the session alive: these are not proof of an
authenticated vendor model/tool loop, nor an authenticated Tailscale-hosted
device run.

### Details

In a tile that is alone on screen, while the session's row holds 320px for it
plus `minReadableWidth` (560px),
Details is a `complementary "Session details"` beside the view, under the
header, toggled by
the header button or `Mod+.` and remembered (`detailsOpen`, persisted). When
the row narrows, for example when the assistant docks, the inline panel goes
and comes back once there is room again. Narrower rows, and every tile
beside another, open it as a side sheet over the window's right edge and
phones as a bottom sheet, each a `dialog "Session details"` that returns focus to
whatever opened it.

Off a phone, the `separator "Resize session details"` on the panel's left edge
sets its width from 320px to 560px by drag or arrow keys, 320px until then
(`runDetailsWidth`, persisted). One width serves the inline panel and the
sheet. Inline it is drawn no wider than leaves 560px for the view, less the
320px Session tree rail when that is open beside it; the saved width is kept
and applies again once there is room.

Every section but **Needs you**, **Last interruption** and the facts
(**Details**) is a `FoldSection` (**Done** folds with **Notes**, which holds
it): its title folds the body away, which unmounts it, and `detailsFolded`
(persisted, keyed by the section's element id) keeps the folded ones for every
session on the device. Every jump into Details (`nav.reveal`, **Leave a
comment…**, a capture's **Answer**) goes through `showDetails` in
`routes/run/index.tsx`, which unfolds the section it lands on. A press that
opens a section scrolls it into view (`nearest`). `pinned` holds what stays in
sight while a section is folded: a failed read with its **Retry**, a note that
was not sent, a saved branch that was not restored, and the live region that
announces a teammate's note. `foldedBadge` shows after the count only while
folded. Sections (`details.tsx`), in order:

- **Needs you**: `RequestCard`s for pending native inputs, teammate messages
  awaiting the controller with **Deny** / **Approve** through
  `run.room.decide` and a bar draining toward `deliver_after`, and teammate
  questions with a reply field. A held [typed wake](../docs/harnesses.md#typed-wake)
  is such a message with `via` `agent mail`: its card is titled **Unread
  agent mail** behind the agent's glyph, counts down as **Types in Ns**
  and then reads **Waiting**,
  and answers `run.room.decide` with **Type it now** (`approve`) and a
  `secondary` **Dismiss** (`deny`), under the line "Dismiss types nothing.
  The agent still finds this mail the next time it reads its inbox." It is
  shown to the controller
  although the server writes it as the session's owner, it stays out of the
  composer's history, and Chat draws it as an event row, not a message
  bubble, with its body only while it waits. Message bodies clamp to six lines with
  **Show more**. A pending
  decision or reply locks only its own card ([Actions](#actions)). With none of
  these, one card with the needs-you reason and the header's action as a
  secondary button, or "Nothing is waiting on you." When nothing else is
  waiting, a merged session or one showing **Checkout kept** omits this section.
- **Details**: the task, Owner, Agent account (when it is someone else's),
  Login (an added one, or "default" for a default login billed per use, with the **Billed per use** badge whose tooltip names
  the account and login that pay, since a session does not know the
  login's organisation), Agent and mode, **Permission prompts** (on a server
  with `auto-allow`, while `auto_allow` is set or the session is a running
  Enhanced one: "Always allow on · set on this session", "inherited from its
  parent session", "from your setting" or "from *name*'s setting", "· turned
  on by *name*" and when for an explicit choice, or "Auto-allow · Cloudfield default" with no time
  for implicit allow, with **Turn off in this session**, which sends
  `run.auto_allow.set` `off`, and a line that the setting or the parent
  stays on for other sessions. When the server ended a choice because its
  member could no longer steer the session (`auto_allow_lost_by`), "Always
  allow was turned off: *name* could no longer steer this session." stands
  in for "Asks you", with **Allow in this session** (`run.auto_allow.set` `on`), which replaces
  Ask choices in attached subsessions, on a
  running Enhanced session for a viewer who may steer it by the same check
  as other steer controls (owner, protection and the workspace's
  steer-others rule, which the steer-others note reads again), and no
  follow control,
  since the server refuses `inherit` there; no header badge shows.
  Otherwise "Asks you". When the session's own
  `off` (`auto_allow_off: "session"`) is all that keeps it asking, its owner
  gets a control that sends `inherit` (`followTarget`): on a subsession whose
  running Enhanced parent shows a choice of its own or inherited, **Follow
  its parent session**, beside "its parent session has Always allow on,
  turned on by *name* *when*; this session does not follow it"; else, when
  the viewer launched it and their setting covers it, **Follow my setting**.
  A line under it says what the click does: following the setting stops
  the session asking; following the parent takes the parent's choice,
  which ends at once if its chooser may not steer this session, so it
  promises no end to asking.
  While another member holds the session's control, Turn on and the
  follow controls give way to "*name* controls this session, so Always
  allow can be turned on only once they release it."; Turn off stays. The
  follow controls also need a viewer who may steer the session. Nothing is
  offered when what it would follow also asks, or when the
  parent's record carries no state (not loaded, not running, or not
  Enhanced), since the result is unknown. Each
  call carries `was`, the session's own choice as last read (`ownChoice`); a
  refusal reads the session and the launch defaults again), Created, Changed, In control,
  Watching, Sandbox ("Starting", "Running", "Closing" while the session's
  end runs, or "Removed"; an open session with no sandbox reads "Starting" while its
  new sandbox is built, "Did not start" after a failed start and "None"
  otherwise), Held back (the `lines` of `run.held` verbatim in plain
  text, one per line, with a warning icon in the needs-you colour by the
  label when there is at least one; shown only when there are lines or a
  read failed, on a server that offers `run.held`, for a session that has
  not finished. It is read when Details opens and 10 s after each answer
  while it stays open; closing Details cancels a read in flight, and each
  read gives up after 10 s where the browser has `AbortSignal.any`. The web
  gateway lists every method, so a method-not-found answer from an older
  server hides the row and ends the reads. Any other failed read keeps the
  last lines and shows its error under them in muted text, led by "Could
  not refresh: " when there are lines; an error that names no call, such as
  a timeout, is shown as `run.held: <message>`. Past and current lines look
  alike: the answer does not say which line is which), Sandbox size (the
  session's `sandbox.disk` while the sandbox is awake or asleep: the size
  against its limit, in the needs-you colour with a warning icon from 80
  percent of it and in the failed colour with an alert icon at
  `bound_bytes`, which the server sends only where the sandbox's writes
  fail. Under it, at `bound_bytes`, a line in the text colour says "Writes
  fail with "No space left on device" until files are deleted. The session
  keeps running.", the quoted error never broken across lines; short of it,
  with `bound_bytes` set, a muted line says "Started over its limit and may
  keep that size: writes fail once it grows." for a sandbox over its limit
  with an allowance, or from 80 percent "At the limit, writes fail until
  files are deleted." Then each part on its own line, largest first, then
  saved memory and the checkout base, each with a muted "not counted" kept
  on its size's line, then when it was measured on a muted line.
  Every size of the disk limit, here, in Storage and in the Activity line,
  is in GB to one decimal, as the server writes them), Archived, and **Last
  reason**, the server's `run.reason`, so a parked error or stall detail the
  reason line leaves out is never hidden; it is left out when it repeats the
  Needs you card above word for word.
- **Notes**: a thread (`note-thread.tsx`) of teammates' `question` messages,
  human to human on the session, plus open `comment` messages too, unless
  Chat is the active view and its pane is 1248px or over (however Details or
  its tile narrowed it) - there, the rail already shows open
  comments, so the thread here holds only questions and the comments that
  mention someone, which stay on the rail as well.
  Each note is a row: the author's `Avatar` ringed in their member colour, the name
  (then an **Assistant** badge when the member's Assistant posted it, or "(ChatGPT connector)" when a connector did; the name the message
  carried when the member is gone), a **question** badge, the time, and the
  body indented under the name, clamped to eight lines with **Show more**.
  A reply to a question nests under it behind an L connector. A teammate
  question nobody has answered also has **Reply**, which scrolls to its
  Needs you card; the owner's own question has none. The thread is
  chronological and shows the newest five loaded notes with
  **Show N earlier notes** above them; once every loaded note shows and
  history remains, **Show older** (also shown when the loaded pages hold no
  notes) pages `run.room.list` back 100 room messages at a time and expands
  the thread, and a failed read shows the server's error with **Retry**, as
  does Chat's "Messages could not be read" callout, which shares the read. The
  session's first `run.room.list` read that gets no answer at all, as when the
  browser drops a request because a network interface changed, is retried
  three times with backoff before its error shows. The count beside the title
  is the loaded notes, not a total.
  A note that arrives after the thread settled, yours or a teammate's,
  fades in and rises 4px once, its body 100ms behind its header;
  the first page, **Show earlier** and older pages appear at once, and a
  sent note saved under its server id does not replay it. A teammate's note
  is also announced politely ("Bob added a note: <text>"), folded or not. The field **Add a note**
  (`note-composer.tsx`) is one line that grows with its text: **Enter** adds the
  note, on a touch keyboard too, and **Shift+Enter** starts a line. Typing `@`
  lists the people `run.room.mentionable` names (`useMentionable`, read as the
  box mounts) in a popover over the box, which turns to the side with room, so
  neither the panel's scroller nor a phone's keyboard cuts it off. **Enter**,
  **Tab** or a press picks; **Escape** closes the list for that `@`. The list
  stays open while the text after the `@` still starts a name, spaces included,
  and meanwhile **Enter** never adds the note. A name typed out completes when
  the text stops doing so (`completeTyped`): its whole words become the person
  whose whole name they are, else the one person whose name starts with them,
  and the text after them stays as typed, so "@bob can" reads "@Bob Tran can".
  Adding the note ends a name too (`completeAtEnd`). Words two people share stay
  text, and so do words that also start the name of a teammate who cannot open
  the session, a handle ("@bob-tran") and a path ("@sam/ui"). An input method's composition counts as one
  edit, made when it ends. A pick reads `@Name`, tinted (`MentionTint`),
  and `src/lib/mentions.ts` moves its range with every edit and drops it once
  the name itself is edited. The draft keeps the ranges beside its text, also
  when a failed note goes back into the field. A server without the method, or
  a session nobody else can open, gives a plain field.
  The field and the round **Add note** control (an up arrow) follow
  [Actions](#actions): the field empties and the note shows muted with
  "Sending…" in place of its time, under its idempotency key as its id, until `run.room.post` or
  the `workspace.room_message` refetch brings the server's copy with that
  key. A refusal, the deadline or a failure with no answer removes it and
  shows the note's text and the error as a row marked "Not sent" under the
  thread, or under the title while **Notes** is folded, one row per failed
  note; the text goes back into the field when the field is empty.
  Every failure except a refusal adds **Retry**. Until a saved copy arrives, resending the same text with
  the same mentions by
  **Retry**, **Add note**, or after **Dismiss** reuses its key, so a late answer
  never shows twice; the same words with another person picked are another note. A refusal keeps the key too: `run.room.post` can save
  the note and then fail, so the key is dropped only when a saved copy with
  it arrives or the signed-in member changes. The field, pending keys and failures live in the store
  per session, so they survive closing Details, and are dropped, with any note
  still reading "Sending…", when the signed-in member changes; an answer or failure that arrives after the
  change is dropped too. Adding a note never disables **Reply**,
  **Approve** / **Deny** or the composer.
- **Done**: completed comments, newest first, five shown with **Show all**
  for the rest; each row is the same as a thread row with a done badge, timed
  by when it was completed rather than posted. Deleted comments show nowhere:
  not in Details, the rail, the strip, or the Chat transcript. A delete tombstones
  its id client-side, so a `run.room.list` page already in flight when it lands
  cannot re-add the row, and a retried send that turns out to target an
  already-deleted note drops its own sticky too, rather than leaving an orphan.
- **Waiting until**, when the session carries `wait_conditions`: what its
  agent reported waiting `--until` ([session waits](../docs/watches.md#session-waits)),
  pending first, then the last resolved list under "Nothing is pending. The
  agent last waited on:". Each row has the pull request link (`<repo>#<n>`
  to GitHub, the repository name cut short before the number ever wraps,
  `<owner>/<repo>#<n>` in its tooltip and accessible name) or the session
  link, cut to two lines; while pending, "merges", "checks finish" or
  "finishes"; and a badge: how a resolved condition resolved ("Passed",
  "Merged", "Abandoned", "Reported success"), or the state (Pending,
  Cancelled, Replaced, Expired, Unreadable). Under it: the condition's
  summary and detail unless they repeat the error, and no summary for a
  pull request merged or checks passed, or for a session that ended, which
  the badge already says (a session closed as merged keeps its "by <name>"); the
  pull request state when it is neither open nor the outcome (a checks wait
  whose pull request has since merged), head commit, the session status
  when it differs from the outcome, and
  checks the server last read, as **Required checks** when the base branch
  requires them, else **Checks** ("4 passed, 1 running", leaving out
  zero failed, running and cancelled counts, or "None reported yet"); **Last verified** while pending;
  **Next check** while it is still ahead; **Failures** ("3 in a row:
  <error>") with the source's own error; **Resolved**; **Delivery** ("Delivered to the agent", "Waiting to be
  delivered", or "Not delivered after N attempts: <error>"; while the
  session is still asleep, "Written to the inbox; the session has not
  started yet" with the wake's own error and since when wakes fail); why it ended,
  "Cancelled by <name>" or "Cancelled by you" when a person cancelled it;
  and when a pending one gives up. A finished row has a chevron button at
  its end ("Details for <repo>#<n>") that folds it to its first line. It
  starts folded when it neither failed nor went unreadable (no red badge),
  it reached the agent (not only the inbox of a session that has not
  started yet), and it carries no failed read or error; any other row
  starts open. A row that finishes while on screen folds then too, unless
  the person opened or closed it. Only the session's owner and
  admins get what the server read and the errors. The server publishes
  `run.wait.changed` only when a result changes, not on every read, so a
  next check already past is left out rather than called overdue; the
  state line's `wait` is the server's own judgment of a stale read
  ([session state](#session-state)). **Cancel** (`run.wait.cancel`, for
  whoever may steer the session) ends a pending condition and shows the
  result, unless the linked server or member changed meanwhile or a newer
  read already replaced that condition. The section rereads the session on
  every `run.wait.changed` event.
- **Branch and pull requests** (`branches.tsx`): **Branch** copies the
  checkout name. The header links here. **Backup** is shown
  separately if different. **Saved branches** lets the owner restore a
  private tip to a new workspace branch; the list is read, and a restore
  goes on, while the section is folded (`useSavedBranches`). Under them, the
  session's PRs: those `run.get` lists in `pull_requests`, from **Publish**, the CLI or the
  agent's own `gh` ([coordination.md](../docs/coordination.md#native-git-and-pull-requests)),
  joined on repository and number with the pull request the
  [header](#header) tracks for the checkout's branch, whose fields win; a
  tracked one the server has not recorded is listed too. The tracked one
  comes first, then the other open ones, then the merged and closed ones,
  each newest first. An open or draft one has two lines: its checks' mark, its title as
  a link to GitHub (`#n` alone from a server that records no title) and
  `#n`; then its head branch, " into `<base>`" when that is not the repo's
  base branch, and for the tracked one its checks ("1 failing", "Checks
  running") as a button that opens its checks and review comments (text
  on a touch screen, where the title's tap area covers that line; the
  header and Changes open them there), or for another "Open · checked 3
  hours ago" or "Draft · …", from when the
  server last read it. A merged or closed one is one muted line behind the
  Joining streams or the Finish line, with "Merged 3 hours ago · fix/x into main" or
  "Closed without merging · …" as its tooltip. Every open one shows;
  finished ones all show up to four, else the newest three and **Show N
  earlier**. On a [multi-repo session](#multi-repo-sessions)
  the title reads **Branches and pull requests** and each repo is a group
  under its name with **Changes**, which opens Changes on that repo; Last
  commit is the primary repo's only. The list is read with `run.get` when
  the session's page opens and again on each `run.pr` event for it, and a
  failed read shows its error in a toast. Only the tracked pull request's
  checks are live. On an ended session you launched or that runs on your
  account, a visit asks `run.pr.status` once per repo that has an open pull
  request last checked over 10 minutes ago; the server reads GitHub again
  with the GitHub login of the member who launched it and records what it
  finds. Other sessions, a handed-off one among them, keep their "checked
  ... ago".
- **Subsessions**, where the server offers `run.children` and the session has
  any: every descendant, nearest first and indented by depth, with its
  purpose, state, agent and model, "On `<name>`'s account" plus ", login
  `<login>`" while the store's session is on an added login of that account,
  and "(fallback from `<name>`)" when it carries `requested_account_member_id`,
  its cost or "Cost not reported", its latest report and error, and
  a **Detached** badge. A `queued` or `starting` subsession that carries an
  error is waiting for room on the server: it reads **Waiting to start**
  with the Hourglass, the server's refusal text verbatim in a neutral
  box, **Open Machines**, which opens Settings › Machines when the
  server answers `server.capacity`, and `The server tries it again until it
  has room, for up to 24 hours from the request.`; any other error is in the
  failed colour. **Open** opens a started subsession that is not waiting;
  **Resume** before it shows where the subsession can resume, judged from
  its own record, which the list reads into the store. On an ended parent
  the viewer can resume, a line above the list says that Resume reopens this
  session only and that its N ended subsessions, detached ones left out,
  stay ended until resumed. Under the list: the cost of this session and all its
  descendants, "At least $X: N sessions report no cost" when some are unmetered
  and "Cost not reported" when none are metered, never $0; the split by
  paying account; tokens; and "1 of 8 busy, 1 queued" against the
  workspace limit. The list rereads whenever a
  descendant the store holds changes. A failed read shows the server's
  error with **Retry**.
- **Agent messages**: the session-scoped agent mail, which the Chat view also
  shows inline. Sent and received mail is one list, newest first: the newest
  five, then **Show all** for every loaded message and **Show older** under
  them for the next page. Chat keeps its own order, oldest first. Mail that
  arrives while the top of the list is scrolled out of view above waits
  behind **N new messages**, a button that stays at the top of the panel
  while the section is in view, so the rows being read do not move; the
  button shows the waiting mail and scrolls to it, and so does scrolling
  back to the top of the list. While the top of the list is on screen, new
  mail shows at once and the rows under it move down. A newest page that
  shares no message with the list (over a page of mail missed at once)
  replaces the list, waiting or not. A failed read shows the
  server's error with **Retry**, also when no message has been read yet.
- **Context**: only where the session's workspace has its knowledge switch
  on ([knowledge.md](knowledge.md#the-context-section)): the newest context
  pack the session was given, read from `knowledge.delivery` when Details
  opens, again when the session starts or changes owner, on a
  `memory.change` or knowledge switch note for its workspace, on any
  `run.deleted`, `workspace.access`, `member.access` or
  `workspace.deleted`, and every 5 seconds while a session started under
  5 minutes ago has no pack. Each read is numbered and applied whole,
  delivery and text together; a reply a newer read made stale is
  dropped. While the text is open each re-read asks for it too, so an
  unchanged pack keeps it open; while the pack waits for the first
  message, a change of the session's title, status or mode reads again,
  and so does a session's `context pack ...` timeline note. Version
  ("v2 · built at launch, <time>" or "built when the session reopened",
  the time the pack was built) and Route, each with a muted hint, and
  between them Given: a `StatusMark` in the state's tone before "given",
  "waiting for the session's first message", "not yet given: the agent
  is still starting", "not given: <reason>", "not given: this open sent
  the running agent nothing", or "not given: <error>"
  in the failed tone with the real error, wrapping rather than cut off; the **Show the pack text** secondary
  button, which reads the text from the server into a code block with
  **Copy** and a bottom fade while more is below, or why the
  text is not there (deleted by a purge, the session changed hands and
  the pack was made for another member, not the reader's, or names no
  member and the reader is no admin, or it names a line the reader
  cannot read); a muted line
  naming the over-budget ids the pack named; the lines under
  **Authority**, **Reference** and **Not given in full**, each heading
  with a `CountBadge` and a one-line hint, each line a kind badge and
  title over a muted line of version, why and where it came from, a held
  line with its id in unbroken code font; and a muted count of lines the reader cannot read. With
  no pack it says "No context pack is recorded for this session." (or
  that it is still starting) and which sessions get the team memory
  brief instead. A method-not-found answer from an older server or
  gateway hides the section; any other failed read shows the error with
  **Retry**.

A refused `run.room.decide` shows its error on the message's card and under
its Chat row (`roomActionError` by message id). Any other failed room action
shows its error above the sections with **Dismiss**; the composer's own
failures stay above the composer.

### Session tree panel

The Session tree panel (`src/routes/run/workflow-panel.tsx`) shows what the session
and its agents are doing as a tree; the [Trace view](#trace-view) shows when
they did it. Both list the subsessions the store holds: opening either reads
100 finished ones, the failed first and then the newest, and while more are
left a line under the tree and above the trace reads "Older subsessions not
loaded" with **Show older (n)**
(`src/routes/run/subsessions-notice.tsx`). "Workflow" in the dashboard's copy means a Claude Code workflow
only; the panel's identifiers (`workflowOpen`, `WorkflowTree`) keep the old
name. Its chip sits after any multiplayer controls, on the tile that carries
the session's controls and in place of the state badge, ends in a tree icon, and
mirrors the session's state: `● Working · 2 agents running` (subagents and
workflows running at any depth, a background one included) or
`● Waiting for CI · 3 of 9 checks` (passing checks of the pull request's
checks this tab last read). The chip toggles the panel; a header row under
560px lists **Session tree** under **More** instead. In a tile that is alone on
screen, while the
session's row holds 320px for it plus `minReadableWidth`, the panel is a 320px
`complementary "Session tree"` rail at the right of the frame, remembered per
device (`workflowOpen`, persisted, closed until the chip first opens it). A
row too narrow for it beside Details or the subagent inspector shows those
instead; the chip then closes Details to make room.
Narrower rows open it as a side sheet and phones as a bottom sheet, a
`dialog "Session tree"` that returns focus to the chip, and that closes when a
row opens the subagent inspector or the request, or the view changes. Under the tree, a session
with a branch shows the compact git card (`GitFlow` in
`src/components/workflow/git-flow.tsx`), except on the Changes view, which
shows the full one.

The tree (`src/components/workflow/workflow-tree.tsx`) is derived by
`src/store/workflow.ts` from what the dashboard already holds: the session's
`presentRun` state and reason, and the session's subagent index. Its root is
the session; a session that needs you leads with a Needs you row naming the
request; under it every subagent and nested workflow nests under the agent
that launched it (one whose launch the loaded history lacks sits under the
session, `Not checked yet`), with its label, state and a summary of its tool calls
("Read 3 files and ran 2 commands"), never its prose. Subsessions follow the
agents, each under the session that started it, at any depth; selecting one
opens it. Node ids are server
ids (`run:<id>`, `agent:<tool call id>`), and a re-derivation keeps every
unchanged subtree's object, so only rows that changed re-render.

Each 28px row shows a status mark (shape and text, the vocabulary of
[Session state](#session-state) plus `Not started` and `Not checked yet`), the label,
the muted reason, and at the right the elapsed time in tabular figures, or
on the root real counts (`2 agents running`, counting every depth, or
`3 of 5 tasks done`).
Completed subtrees start folded to their summary row; everything else starts
open. A folded parent still lists every descendant that needs you under it.
Rows below the fourth level collapse into one `Nested tree · N agents`
row that opens that subtree in place, with **Show the whole tree** to go
back. Past 200 visible rows the tree renders only the rows in view.
Selecting an agent row opens it in the subagent inspector; selecting the
Needs you row performs the header's action or reveals the request card.

The tree is a `tree` with one tab stop among its rows: Up and Down move,
Home and End jump, Right opens a folded row or moves to its first child,
Left folds an open row or moves to its parent, and Enter or Space selects.
Links and buttons inside a row, a pull request link or **Task details**, are
tab stops of their own after it. When the focused row disappears, as when a
completed subtree folds, focus moves to its nearest remaining ancestor; in a
virtualized tree the focused row stays mounted while scrolled away. Each
`treeitem` carries `aria-level`, `aria-posinset`, `aria-setsize` and, on a
parent, `aria-expanded`. One polite status region announces rows that come
to need you, fail, finish awaiting review or complete: transitions are
gathered for 1.5 seconds from the first, then up to three are read, Needs
you and Failed first. Only live marks move (Working's tiles slide, Needs you nods), and rows added after the first
render enter with `animate-entrance` (a fade and a 4px rise over 360ms); with
reduced motion requested, neither animates.

### Unwind

`routes/run/unwind.tsx` holds the `/unwind` picker, the confirmation and the
**Unwound** row of
[an unwind](../docs/enhanced-sessions.md#unwind-to-an-earlier-message). They
show where the `agentEntry` has `unwindable`, the server serves `run.unwind`
and the viewer may steer. A draft that is `/unwind` never reaches the agent.

The log keeps every item, so `store/session-unwind.ts` derives what is out of
the conversation from the `unwind` items on each render. `rowsWithUnwinds`
marks a turn's removed rows, which must happen before room messages are
matched to rows: a removed message would otherwise come back as one still to
deliver. `foldUnwound` then moves everything between the first removed row and
the **Unwound** row behind it. A range whose start is not loaded yet folds
from the first loaded row.

The confirmation offers to restore files when the message's turn holds a
`files` item. The server records it beside the prompt, so that no message waits
for it, and drops it at the agent's first tool call, which can change files. The
restore is off while a turn runs: the dashboard interrupts that turn before it
asks for the unwind, so a refusal would come too late.

### Side questions

`routes/run/side-questions.tsx` draws
[side questions](../docs/enhanced-sessions.md#side-questions); `store/side-questions.ts`
holds them. The session's `agentEntry` gives the capability even while it
sleeps: `side_questions` in Enhanced, `standard_side_questions` in Standard,
or `assistant_side_questions` for an agent that needs the asker's Claude
Code Assistant. A CLI absent from the loaded catalogue also needs the
Assistant. **Ask** opens a confirmation for this question only. Only after
**Ask my Assistant** does the request carry `use_assistant: true`, with
`include_activity: true` in Enhanced to share recent work, including tool
output and diffs. Both composers recognize `/btw`; the Enhanced `/` menu lists it
first, dropping an agent command of that name. The header gains the **Side
questions** toggle.

A draft that is `/btw` or starts with `/btw ` never reaches the agent. `Enter`,
the pill, which reads **Ask**, and `Mod+Shift+Enter` call `run.side.ask` under
the draft's idempotency key, with no lease and no moderation; it posts nothing
to the room and stays out of the prompt history. Success clears the draft and
opens the panel with the pending question from the result; a refusal shows at
the composer word for word and keeps the draft. A bare `/btw` only opens the
panel.

The panel takes the subagent inspector's place and rules: a 448px
`complementary "Side questions"` while the row holds it plus
`minReadableWidth`, else a side sheet, and a bottom sheet on phones as tall as
its list, up to the sheet's 85dvh, each a `dialog "Side questions"`. It and the
inspector close each other, Details gives way to either and comes back, and an
inline panel squeezed by the assistant docking closes. Which session's panel is
open (`sideQuestionsPanel`) lives in the tab only, never in `aether.ui` or the
address. Opening it reads `run.side.list`, and while it is open a
`run.side_question` event, which carries only the question's id and state,
reads it again. Any read failure shows word for word in a failed `Callout`.

A `run.side_question` event whose state is `answered` or `failed` for a session
whose panel is not open in this tab marks it in `sideQuestionsUnseen`, which
opening the panel clears. The toggle then carries a short `bg-accent` stroke
(`UnreadMark`) and reads "Side questions, new answer"; folded into **More**,
or on a phone, the item carries the stroke (`ExtraItem.dot`) and **More** reads "More, new answer".
Nothing opens the panel by itself.

Questions run oldest first, scrolled to the newest, and again when its answer
lands: a `MessageRow` bubble
naming the asker when it is not the viewer, then **Answering…** on the live
row, the answer as Markdown with **Copy the answer**, or a failed `Callout`
with the server's error. A polite status region names the question, shortened
by `clipLabel`, and says it was answered, or why not. An empty list shows "No
side questions yet"; a list has a fixed footer under its scroller: "Answers
use the conversation and recorded activity. They can’t run tools."

The inline panel slides in from the right with the sheet easing,
`--ease-sheet` over 220 ms, two frames after it mounts, only when the viewer
opened it in this tab; shown again by a session switch it appears at once, and
it leaves at once. A question or answer that arrives while it shows plays
`animate-entrance`. `Esc` closes it before it leaves the session. Closing
gives the keyboard back to what had it when the panel opened, else to the
composer on screen, else to the toggle; on a phone, Radix returns it to the
opener.

### Captures

**Captures…** in More (and in the terminal's **Terminal tools** menu) opens
`routes/run/captures.tsx`, a dialog titled **Captures** (a bottom sheet on
phones, positioned against the viewport so the session view's scroll containers
cannot clip it). Captures record what was seen, not that it was verified. The
dialog holds, top to bottom:

- **Select transient captures to retain** and **Retain selected captures**:
  a screenshot from the Browser or a shell is private and transient until
  retained here. Nothing is retained or attached to a pull request on its own.
- The session's retained packets, each with **Open**, and **Load older**. An open
  packet shows its summary, changed files, source availability, unresolved
  questions, verification notes and retained captures, with its patch and
  transcript on demand. **Answer** on an unresolved question closes the
  dialog and puts the question in the Notes field.

**Raw events…** opens the session's slice of the activity feed
(`routes/run/raw-events.tsx`) and restores the feed filters on close.

### Missing run

A session id none of the four tabs can find renders one shared `MissingRun`
(`src/components/missing-run.tsx`) instead of that header, its tab strip and
four copies of a sentence with nothing to press. What it says is what the
store actually knows. While the server is unreachable it reports that, in
the same words `run-list.tsx` uses and with the same split - a dead token is
not a server that is retrying, so that one says what the error recorded -
rather than a claim about the session. While the store is still hydrating it is
a skeleton, held behind `useDelayed` so a fast load never flashes one. The
store holds the open sessions and the newest finished ones, so once it has
hydrated the session is read by its ID, with the sessions it is listed
under: found, it opens; a failed read shows its error. Only
when the server answers that it has no such session does it say the session is not on the server, and
offer **Back to board**. A launch waiting for room is not a session yet, so
on a server with `launch-wait` its ID shows the launch in place of "Session
not found" (`src/components/waiting-launch.tsx`), without that read when the store
holds the launch: **Waiting for room on the
server**, the task, that no session exists yet, when the server gives up,
how long ago it was asked, how often it was tried and how many launches
started while it waited, the server's last refusal verbatim, and **Cancel
launch** (`launch.waiting.cancel`). On a server with the `awake-settings`
feature, while it is at its limit of awake sessions (`server.awake`, read every 5 seconds while the launch
waits) it lists them under the refusal, after **Awake now on this server ·
2 of 2** and a line that says sessions in every workspace count: the ones
the member may read with a status mark, **Working** or **Idle**, their
owner, and **Sleep now** (`run.pause`) where they may pause it, then the
rest as a count by owner. For a session at work the button reads **Sleep
now…** and asks first, naming the session and its owner and saying it
stops in the middle of its work until someone presses Resume; **Keep it
working** leaves it. A failed read keeps the last list. **Cancel launch** sits beside **Back to board** (**Back to
sessions** on a phone). A launch that ended without a session reads
**Launch gave up waiting**, **Launch refused** or **Launch cancelled** with
why and when, in the failed colour, and has no Cancel. Once the session
exists its own page takes over.

The store holds these launches (`src/store/waiting-launches.ts`): the
member's own from `launch.waiting.list`, waiting or ended without a session
in the last day (the server leaves out those the member cancelled), and any
other a tab shows, read by ID. Hydration reads them before it closes the
tabs of unknown sessions, so a waiting launch's tab and link survive a
reload and a reconnect; when that read fails, no tab is closed until one
succeeds. While the store holds a launch whose ending it has not seen the
connection asks again every 5 seconds, one read at a time, and once a minute
it reads the list for a launch made elsewhere. A launch that started is
replaced by its session, fetched with `run.get` when its event has not
arrived; when that session has been deleted since, nothing is left of it. An ID the
server answers "not found" for shows "Session not found"; any other read
error is shown as it is and asked again. The phone's Sessions list and the
All workspaces list show the member's launches above their sessions: each
row opens the launch and shows its state and refusal, and a waiting one has
**Cancel launch**. The sidebar shows the same rows without the refusal and
the button, which the launch's page has.

The launch paths seed the session they just started -
both template launches and the onboarding first-session form, the way
`launch-dialog.tsx` does - so a launch never lands on the deleted claim. On
a desktop it fills the tile whose tab names the session, and the tab closes
with its own button.

## Activity and budgets

`src/routes/team/` holds presence and budgets, and `src/routes/activity/` the
workspace activity feed - the readouts of the team features
(`internal/timeline`, `internal/cost`). Watchers show in the session view,
presence and spend are the **Team** line in the sidebar footer menu, and the
full view is a registry route: **Activity** (`timeline`) is in the header
navigation (or its overflow menu), gated on the method it needs.

Teammate questions and queued messages stay contextual to their session, in its
Details **Needs you** section. Unanswered questions to the owner put the session
in **Needs you**.

- **Events keep them current; a full read only fills gaps.**
  `useTeamRefresh` in `src/routes/team/sync.ts` reads everything once
  hydration has listed the workspaces, again whenever the event stream comes
  back live - a reconnect that re-hydrates does not replay what it missed -
  and when the workspace set changes. A read before
  hydration would find no workspaces and be repeated. Between those, `applyEvent` updates the store
  from the events that change these reads:
  - `workspace.budget` carries the state, cap and spend, applied as they
    are. It fires on threshold crossings, refusals and admin edits, not on
    every spend change, so `run.cost` re-reads that workspace's
    `budget.get` to keep the spend and unmetered count current, once 1.5 s
    pass without another result for it. Each budget event is counted per
    workspace, and a read that started before one is dropped. A failed
    read retries after 5 s, doubling to 60 s, until a
    read succeeds, a budget event lands, or the stream leaves `live`.
  - `workspace.presence` names one transition, so it re-reads
    `presence.roster`.
  - `run.typing` is ephemeral: the server sends it to live subscribers
    only, with `seq` 0, so it is never stored, replayed, counted or added
    to the live feed. It sets the actor's entry in `typing` (`src/store/typing.ts`)
    and returns before the cursor check, so it cannot move `lastSeq`.
    `stopped: true` removes the entry.
  These reads start without holding up the events queued behind them (only a
  session fetch does, for the cursor rule), and each is coalesced in
  `src/store/coalesce.ts`: per workspace, one in flight and one queued, so a
  burst of results or attaches costs two requests. `AppShell` mounts the hook
  once, which is also where the presence heartbeat lives (every 15 s, with the
  disk gauge read beside it). It also reads and beats on `onWake`, because a
  backgrounded tab freezes its timers and drops its socket: a phone returns
  with its presence already expired server-side (the TTL is 45s) and may have
  missed events. That read keeps a 2.5 s floor, so app switching cannot
  turn into a request per workspace each time; the heartbeat is one request
  and always goes.
- **One refresh covers every workspace, and there is only the one.** These
  reads are per workspace on the wire, and a workspace is a repo plus its
  team settings. A deployment has a handful of them and they outlive every
  session in them. So `refreshTeam` reads all of them each time rather than
  splitting into a bounded recurring pass and a wide occasional one. The
  Team line asks a whole-deployment question anyway - it claims the worst
  budget state anywhere - and a workspace does not stop being over its cap
  when its last session finishes, so no subset could answer it. Failures leave
  the last good data in place.
- **The heartbeat is narrower.** It claims only the workspace in view -
  `focusedWorkspace` prefers the route's `workspaceId`, then the workspace of
  the session in view, then `activeWorkspace` - because presence is keyed on
  (member, workspace) and beating them all would report you online to
  teammates in workspaces you have never opened.
- **The feed opens at the end of the log.** The feed reads
  `workspace.timeline` forward from a cursor, so the view first asks for a
  page past the end - that answer carries the log head - and opens a window
  back from it. After that the feed is live without reading: while a feed view
  is mounted (`useLiveFeed`), `applyEvent` appends each event the filters
  select by the server reader's own rule (workspace, session or mail to it, actor,
  type; `run.diff`, `run.title`, `run.agent`, `coord.message.acked`,
  `run.pr` and `workspace.presence`
  only when asked for by type),
  skipping a sequence already held. The cursor follows only while the window
  is whole - no read in flight, and no forward read failed or cut short. A
  view reads again when the stream reconnects, and retries a failed or
  cut-short forward read on the next event applied, so one bad response does
  not pin the error until the user changes a filter. Either read goes on from the cursor only once a forward
  page has landed after the current open's probe found the head, since only
  then do the rows on screen run up to it; otherwise it probes the head
  again. "Load older" stays disabled until then, so it never reads under a
  floor the current filters did not find. A read that reaches the log head
  clears the forward failure and the cut-short notice; a "Load older" read
  on a sparse filter can get there too, since its query has no upper bound.
  Otherwise "Load older" leaves them standing, because the stretch from the
  cursor to the head is still unread. Its own failure (`feedOlderError`)
  is kept apart and shows as "Load older failed: <error>" in the same
  callout. The callout's **Retry** is disabled while a read is in flight and
  runs one read per click, the forward one first: the same read the next
  event would run while the forward failure stands, then the failed "Load
  older" read from its restored floor. "Load older" reads the new stretch only, up to where the previous window began,
  keeping what is already loaded: re-reading the whole widened window would
  spend the page budget on history the feed already has and lose the newest
  end of it. Pages merge into the feed in sequence order however they arrive,
  so the window stays oldest-first. When that budget does run out the view
  says so rather than stopping quietly. Every open stamps the read, so pages
  still arriving under the filters the user just left write nothing. Actor
  avatars carry the member's own colour from the member payload. This is the
  one scoped surface that keeps a workspace filter of its own (shown when
  there is more than one workspace), because comparing what happened in one
  workspace against another is the question the view exists to answer; it
  opens on the active workspace and switching it clears the session filter, since
  a session belongs to exactly one workspace.
- **A feed row is a sentence.** `src/components/event-words.tsx` words
  every event type the server declares: "You messaged the agent: “…”",
  "Waiting: turn ended without a report", "Alice approved “Bash: rm -rf build”", "Failed:
  Agent exited with code 1". The viewer is "You", server reasons go through
  `plainReason` (`src/lib/status.ts`), and room ids, session ids and wire enums
  never appear outside Raw events. Its table is keyed by `src/lib/events.ts`'s
  type names, which also name the filter options, so a type cannot gain a
  name without words. `src/lib/events.test.tsx` reads the event, timeline
  and room vocabularies from the Go sources under `internal/`, so a server
  type without words fails the test. A type this dashboard has never heard of
  reads "Something changed" under the type name "Other". A
  [usage fallback](../docs/teams.md#usage-fallback) move reads "Moved from Alice's
  account to your account" (`run.account`, filter **Account changed**); a
  move to or from an added login names both logins, "Moved from login work
  to login console" and the badge "Per use · yours" (or "Per use · <name>'s"),
  titled "Billed per use to your account, login console", when the login that now pays is billed per use, with each account only when the two
  differ, and
  the headless Claude output that triggered it "Usage limit reached: You've
  hit your session limit · resets 3pm (UTC)", the agent's message cut at 160
  characters (`run.usage_limit`, filter **Usage limit reached**).
- **Opening a session is one row.** Viewing a session takes its control and leaving
  releases it; `foldVisits` (`routes/activity/visits.ts`) folds each
  `run.controller` take and the release that ends it into one "Alice viewed
  the session" row ("is viewing" while it lasts). A release with no take on the
  page stays "Control released". **Show › Session control** lists only these
  rows. Raw events does not fold.
- **One Filter popover.** **Filter** in the Activity header holds Workspace,
  **Show** (every event, one event type, or **Agent messages**), Run and
  Member; its label carries a `CountBadge` of what is set (the button is named
  "Filter, 2 active"), so a narrowed feed is not read as an empty log, and **Clear filters** resets it. **More activity
  options** holds the **Raw events** checkbox, which prints each row's wire
  type and JSON payload instead of its description.
- **Loading and empty.** While the first page reads, eight row-shaped
  skeletons stand in after ~200ms ("Loading activity"; "Loading agent
  messages" in the Agent messages view). An empty feed is an `EmptyState` with
  a history icon.
- **Rows share one time column.** Each row is a grid: relative time, a still
  status mark only on `run.status` (the session's new state), the actor's avatar or the
  message kind glyph, the sentence, and the session as a quiet link. A held
  [typed wake](../docs/harnesses.md#typed-wake)'s row has the session's agent glyph
  instead of the avatar of the owner the server wrote it as. On a phone
  the sentence shares the first line with the time and the session link takes
  the full width under it. `coord.message` and `coord.message.acked` rows
  name sender and recipient by their session titles, never
  the payload's ids, and a delivery word only
  once the message is in the messages slice; the event alone does not say
  whether it was delivered.
  `run.sleep` rows that carry a `sandbox` block read it: "Closing: saving
  work" while the session's end runs, "Sandbox removed" once it is done,
  "Starting sandbox" with its step, "Sandbox did not start" with the error,
  or, in an older server's event, "Sandbox removed at its disk limit" with
  the size it reached. A `run.sleep`
  with `reread: true` carries only a new measure of the sandbox's size, or
  the step a launch is at or its end: it patches the session and is left out
  of the feed. With **Show** set to Sleep it reads "Sandbox measured" with
  the size, "Starting sandbox" with the launch's step, or, for a launch's
  end with no measure yet, "Sandbox up". `run.retention`, which servers before this release sent, also sets
  `container_retained_until` and `cleanup_pending` on the session, which
  Resume reads. Its older rows still read, with no business-state mark: the
  grace deadline, pending cleanup and its diagnostic. **Show** no longer
  lists them.
- **The feed is virtualized.** `virtua` mounts only the rows near the
  viewport of the view's scroller (`routes/activity/virtual-list.tsx`); each
  row carries `aria-setsize` and `aria-posinset`, so a screen reader still
  hears the list's real length. When live events land above a reader who
  has scrolled down, the list shifts by their height so the rows in view
  stay put; at the very top the new rows show.
- **Agent messages is the workspace's message history.** Choosing it in
  **Show** swaps the feed for `coord.messages.list` rows, newest first, drawn
  by `components/messages/message-row.tsx`: kind glyph, sender → recipient
  (each a muted link to that session), kind word, delivery word (Sent, Delivered,
  Acknowledged), relative time, and the body clamped at three lines. Sender
  or Recipient asks the server for that session's mail (`run_id`) and keeps the
  chosen side; **Thread** on a question or report asks the server for that
  thread (`correlation_id`), so replies on older pages show too; all three
  are in the Filter popover while Agent messages is shown. The search box filters the bodies already loaded and says so while
  older pages remain; **Show all** reads the older pages, at most 20 per
  click. New mail re-reads the newest page through the messages slice.
- **A budget warns, it never stops anything.** The Team line in the sidebar
  footer menu shows the spend and the worst state any workspace is in (`ok`,
  `warn`, `exceeded`) - every workspace, ones with nothing running included,
  which is what the wide read above is for - and says so in those words, for
  example "1 online · $12.40 spent". The spend is every session's total, not a
  month's. A spend that includes unmetered sessions renders as a floor ("at least
  $1.20 spent"), because an agent with no adapter reports nothing; a zero
  spend reads "no spend yet", or "no spend reported" when only unmetered sessions
  exist.
- Watcher avatars come from the roster's `watching` set, which the gateway
  fills from live PTY attaches - the browser's attaches included.
- The full read and the heartbeat interval read `GET /api/v1/disk` and write
  it onto the stored `server.info`, which is what fills the disk gauge in
  Insights › System. One read runs at a time, so a reconnect or wake joins
  the heartbeat's read, and a read unanswered after 10 seconds is aborted and
  shown as the gauge's error: the loopback gateway speaks HTTP/1.1, so a
  stuck read there holds one of the browser's six connections to the host.

## Linear

`src/routes/linear/` is **Linear** (`?page=linear`), the member's open Linear
issues from `linear.issues` with a title search and a `linear.teams` filter. It
is in the navigation only when `linear.status` (read into the store's `linear`
slice on hydration, without holding it, and by Settings › Connections › Linear)
reports a saved key. The server's `linear.status` answers an empty status
when no key exists, so `readLinear` in `src/store/linear.ts` treats any
failure that is an `ApiError` with a JSON-RPC code other than `codeUnavailable`
and whose message carries the server's `linear: ` text as a saved key:
`connected` stays true with the `error`, and `refused` is set only when that
text starts `Linear refused the API key: ` (the server's marker for an
authentication error in Linear's `errors` array or a 401/403 from Linear; a Go
transport error such as `Post "...": Forbidden` from a proxy lacks it), so Settings can say `Linear refused
your saved key` or `Could not reach Linear` and offer **Disconnect** and
**Replace key** for both. An unconfigured service (`codeUnavailable`) and any
error without the server's text (a proxy's 401, a transport failure) are not
matched at all: `connected` is false with the `error`, so the
entry and **Disconnect** stay away and Settings shows `Cloudfield could not
check the connection. Your key is unchanged.` with **Retry**. The
entry stays hidden until a key is saved by design: Settings › Connections ›
Linear is the way in. `?page=linear` without a key
still opens and shows **Linear is not connected** with the server's error and a
button to Settings; with a refused key it shows **Linear refused your API key** in the failed tone, as Settings does (peach is for not connected),
**Open Linear settings** as the primary button, **Retry** second, and no
search or team filter. The page holds a header primary while an error with a
filled button shows, so the phone's **New** pill is not peach beside it. Status
badges are neutral: Linear's own status glyph (`status-icon.tsx`, by state
type) in muted text, never a session-state colour. The page and the Settings section are keyed by
`identityKey`, and a Connect or Disconnect that finishes after an identity
switch is dropped.

**Start session** calls `openLaunchWithTask("<ID> <title>", { identifier, url })`.
The task carries no URL: `run.launch` links the first Linear URL in the task
when `linear_issue_url` is omitted, so a URL there would link a session the
member unlinked. New session sends the link as `linear_issue_url` and,
unlike text shared from another app, shows no review notice. A chip above Task
says the session will be linked, with **Unlink**. The draft carries the link
(`LaunchDraft.linear`), so a restored draft shows its own chip. The chip's `<ID>` links to the issue. When Start
session is pressed for another issue while a draft is open, or for the same
issue again after **Unlink** (offers are compared by identity, not identifier),
a neutral callout says the draft was kept and offers a secondary **Use `<ID>`
instead**, which replaces the task and link; phone and desktop share one component.

The page picks the table or the stacked list from its own width (920px), shows
the subtitle in the page on a phone, and shows **Open session**, with the
Sliding tiles still, in place of **Start session** for an issue with a live linked session (the run's canonical `linear_issue_url` equals the issue's URL without its slug, so the same ID in another workspace does not match).
`src/routes/run/linear-issue.tsx` is the link to `run.linear_issue_url`: the
identifier alone in the session header and the phone header, and in the Details
panel's **Linear** row with the status from `linear.issue` as muted text beside
the accent `<ID>` link (never a status mark, which belongs to session state). [linear.md](../docs/linear.md) covers the behavior.

## Insights

The page has two tabs, **Activity** (below) and **System**, kept in the route
as `params.tab` (`?page=insights&id=system`). `src/routes/insights/system/`
is the System tab: `use-system-stats.ts` polls `system.stats` every
`interval_ms` while the tab is mounted, the connection is live and the
document is visible, sends the newest `t_ms` as `since_ms`, merges samples
into a one-hour buffer and polls once more after 1.5 s while a container has
no CPU figure. `model.ts` builds the donut slices and keeps each session on its
colour slot (`--series-1` to `--series-8`) while it is present. Charts are
Recharts, framed by `components/ui/chart.tsx`. The Storage section there
replaced the disk rows of Settings › Server. The CPU, Memory and Network
figures change in place on each poll, with no glide; the Disk figure is a
meter.
Storage's container and owner rows are an `InsetList`, a row that names a session
opening it. So is **Sessions by size**, `server.disk`'s `sessions` in the
server's order, largest first: a session's name, or its id when it is not
loaded, and its size with "of <limit>" for a sandbox, in the needs-you
colour with a warning icon from 80 percent of it, or "checkout · sandbox
removed" for a session with no sandbox whose checkout the server keeps. While the first sample is read, six tile skeletons stand in after
~200ms.

`src/routes/insights/` is **Insights** (`?page=insights`), what a member's
agents finished over the last seven local days. It is in the header
navigation after **Activity** when the gateway offers `insights.get`, and
reads that one method; the server computes every number
([insights.md](../docs/insights.md)). The page reads twice, `scope: "mine"` and
`scope: "everyone"`, and re-reads when the workspace changes and when the
event stream comes back live, dropping answers to an older request. Each
section loads, fails and retries on its own.

- **Controls.** **Workspace** (All workspaces or one; shown with more than
  one workspace, opening on `activeWorkspace`). The window is the seven
  local days ending at the next local midnight, so today counts. The
  request carries the browser's IANA time zone for day buckets, or "" (UTC)
  when the browser reports none, which the page then says. The choice lasts
  while the page is open; it is not in the address. On a phone it wraps
  above the content instead of sitting in the header. Sessions in **Needs you**
  follow as a link to the Board.
- **My statistics** and **Team statistics.** Two sections with the same
  layout, mine first. Each has three `StatTile`s and one chart; until they load, four tile skeletons
  and a chart skeleton stand in:
  - *Sessions completed*: `outcomes.runs.done`, with the failed and
    abandoned counts below. Every number is from `outcomes`, work
    that finished in the window, so the box and the chart agree.
  - *Success rate*: sessions that ended with a merged pull request or
    were marked complete, over all that finished, `success.runs`, rounded
    down in integers so 100% means exactly all succeeded; a dash when none finished. Each
    fraction is written out below.
  - *Total tokens used*: `cost.total_tokens` as "100K tokens", with the
    harness at the head of `cost.by_agent` and its share, rounded down
    ("Claude Code used 56% of the 100K tokens") and how many sessions reported no tokens.
- **Outcome chart.** One chart per section: seven day groups, each three
  bars side by side, Done, Failed and Abandoned, from `outcomes.series`. Every bar carries its
  count; the letters D, F and A under each group name its bars, and Failed is
  striped and Abandoned dotted, so no outcome is told by color alone, not
  even when a member's color is red. Hovering or focusing a day highlights
  its group, dims the other six and opens a tooltip with the counts; a day
  stays active while the pointer is on it, whichever day loses focus. Each day is one tab stop labelled with its
  counts. The team chart stacks every bar by member, using the member's
  profile color from `outcomes.members` and a legend of members. A color
  repeats after eight members, so each member also has a two-letter tag
  (numbered when two collide) in the legend and tooltip, and a ringed
  swatch; labels give each member's count. On the team chart the outcome
  swatches in the legend and tooltip are neutral gray, keeping their
  stripes and dots, so they cannot be mistaken for a member's color. The
  chart always draws its
  axes and says so when nothing ended. The y axis tops out at the busiest
  bar.
The sections below cover only the member's own sessions in the same window.

- **Finished work.** The server's 50 most recent sessions that ended, ten shown
  until **Show all**: title, outcome badge, workspace, agent and model
  ("default model" when the session used the agent's own), duration, pull
  request link and relative end time. A row opens the session. The server
  learns a merge only when `run.pr.status` is called for the session, so after
  each load the page calls `run.pr.status {"run_id":"<session-id>"}` one after
  another for up to ten listed sessions whose pull request is recorded `open`,
  then reads `insights.get` again once if any state changed. The team
  statistics do the same for their own list, skipping sessions already
  checked, and a change in either rereads both. A failed call
  leaves the row as it was and puts the error in the pull request link's
  tooltip; a failed second read is shown above the page, which keeps the
  first.
- **Last 26 weeks.** A calendar heatmap of sessions active each day in one
  accent hue, with a Fewer to More scale. It is one tab stop; arrow keys
  move by day and week, and each day is labelled with its date and count.
- **Breakdown.** By workspace and by agent: launched, finished and failed as
  numbers beside a bar.
- **Time.** Median and slowest-10% session time, and, from the server's state
  record, median time working, waiting on you and your response time. When
  fewer sessions have state times than session times it says "measured for N of M
  sessions; Cloudfield records this from <date> on."
- **Usage**, collapsed: cost as a floor ("at least $4.12") with how many
  sessions reported it, tokens, and a link to **Settings › Usage** for
  subscription quota. Cost never stops a session.

A failed read shows the server's error with **Retry** in the section that
failed; a server without `insights.get`, or one whose answer lacks
`outcomes`, `success` or `cost.by_agent`, gets one neutral line asking for
an update. Until the event stream is live the page names the connection
problem instead of loading. With nothing in the window the boxes read zero
and the chart says nothing ended.

## Memory

`src/routes/memory/` is **Memory** (`?page=memory`), the active workspace's
[team memory](../docs/memory.md): short attributed notes every session can search and
write, and the brief a new session starts with. It is in the header navigation
after **Insights** when the gateway offers `memory.search`. It reads
`memory.search`, `memory.show` and `memory.brief`, writes with `memory.add`,
`memory.pin`, `memory.unpin` and `memory.rm`, and re-reads the list, the tab
counts and the brief after each write, 250 ms after the last of a burst of
`memory.change` events for the workspace, and when the event stream comes
back live, dropping answers to an older request.

The header holds **Workspace** (shown with more than one, opening on
`activeWorkspace` or the first; notes belong to one workspace, so there is no
"all"), **Private preferences** (opens Settings → Memory where available)
and, outside Overview, **Brief**. **Preview exact brief** on Overview and
**Brief** elsewhere read and show `memory.brief` for the viewing member.
The size is in bytes against a 3072-byte cap. On a
phone the controls wrap above the notes. The panel is at most 1152px wide,
bordered from 640px and full-bleed below that.

**Overview** opens first. Its atlas groups the pins and recent notes from
the unfiltered list by kind. **Recently learned** shows the six newest of
those notes. **Next session** shows the size in bytes of the viewing member's
brief and the workspace pins, member pins and recent sessions that fit.
With the knowledge switch on, **Team brief** shows that same preview but
sessions get the [context pack](knowledge.md#the-context-pack) instead.

**Map** (`&id=map`) and **Timeline** (`&id=timeline`) read the workspace's
visible notes, including replacements, in pages of 100. An older server that
returns 100 without a cursor gets a notice that the history may be incomplete.

- On **Map**, open a kind or a cited file, then a note. **Connections** shows
  one reason per neighbour: a direct replacement, the same session or pull
  request, or an exact file path. **Search map** matches a substring of
  the title, body, paths, PR URL or session ID, ignoring case. Open a match
  to see its neighbours even outside the search. Use **Open note** for
  the text, provenance and pin controls.
- **Timeline** groups notes by local date, newest first, with links to
  earlier or later versions. **Decisions** filters the timeline. Use
  the slider to jump between dates or parts of a busy date.

**List** (`&id=list`) keeps the server's ranked search and filters.
**Search notes** and **Add note** sit above the filters. Search sends the
words to `memory.search` 250 ms after typing stops. Switching filters keeps
the words. Escape in the field or **Clear search** clears just the words.
When nothing matches, **Reset filters** clears both and focuses search or,
if the composer is open, the draft.

- **Show**, a radio group of pills: **All**, **Pinned**, **Agent notes**,
  **Outcomes**, **Answers** and **Superseded**, which `memory.search` applies
  as `pinned: true`, `source: agent`, `kind: outcome`, `source: answer` and
  `replaced: true`, so a match older than the newest 100 notes is still
  listed. Arrows move the choice; Home and End pick the first and last. Each
  pill counts from the unfiltered pair of reads when there is no search:
  "100+" when a read stopped at 100, no count for Agent notes, Outcomes and
  Answers once the newest read stopped, and none for Superseded.
- **Notes.** Two reads with the same words and filter: the 100 newest pinned
  notes or best pinned matches (`pinned: true`), and the 100 newest notes or
  best matches, which **Pinned** skips. **Superseded** makes only the second
  read, since a replaced note is never pinned. Each note is listed once,
  pinned first, each group in the server's order, so a pin older than the
  newest 100 still leads; **Pinned** and **Newest** (**Best matches** while
  searching) head the groups when both have notes. A row is the title, at
  most two lines, a one-line preview when the body continues after the
  title line, then kind, source (Agent note, Member note, Session report,
  Answer), the author with the agent's display name, the pull
  request or else the session as a link (not on a phone, where the detail lists
  them), the age, the pin badge ("Pinned by
  Dana", or "Pinned for you" or "Pinned for Dana" on a pin for one member's
  briefs) and **Superseded**; cited files are in the detail. Members who
  can change the note see **Pin for every new session** or **Pin for your
  new sessions** (no `scope`, as with `cfd memory pin`), or **Unpin**, on
  the row. **Replace** and **Remove** appear on hover or focus and in the
  detail on touch screens. A replaced note offers only **Remove**. A pin or
  unpin glides the row into its group. While a new search or filter loads,
  the previous list stays dimmed. New results start at the top.
- **Add note** replaces the search and filters with the composer: the text (first line is the
  title), **Kind** as pills (decision, convention, gotcha or preference),
  **Files** (cited repository paths, one per line, sent as `files` trimmed
  and without blank lines), **Only me** (`scope: member`) and **Pin**.
  `Mod+Enter` anywhere in the composer adds and Escape cancels; focus returns
  to **Add note**. On a short screen the composer scrolls. While it holds an
  edit to any field, **Replace** on another note leaves it open and says to
  finish or cancel it first. A duplicate answers with the live note already
  holding the text; its row scrolls into view and wears `--selection` for 1.6 s.
  The composer counts bytes against 1024 and shows its shortcuts under a fine pointer.
- The footer line, a live region: **Undo** after a removal, then the last result ("Added
  note-…", "Replaced note-… with note-…", "Already kept as note-…") for four
  seconds, then what the hovered or focused row does for new sessions ("Pinned
  by Dana · in every new session's brief", "Not pinned · sessions find it by
  searching"), and otherwise the count of listed notes and pins, or matches.
  When a read returns 100 notes it says what the list holds instead: every
  pinned note, or the 100 newest pinned notes or best pinned matches, then
  the 100 newest notes or best matches. Each member's own pins have their own
  budget, so a workspace can hold more than 100 pins; List does not page, and
  an older pin is found by searching. With nothing to say, such as on an
  empty list, the line folds away.

**Remove** hides the note at once and offers **Undo** for five seconds before
it sends `memory.rm`, which cannot be undone. A second removal, a workspace
switch and leaving the page or tab send the waiting one at once; if the tab
closes before that request lands, the note stays. Adding the waiting note's
text again answers with that note, so the removal is dropped. A refusal comes
back as a toast with the server's text and the note returns. Focus that was
on the removed note moves to the next note, else the previous one, else **Add
note**.

A row opens `memory.show`: the note's text, its provenance (author, session and
its ID, commit, pull request, files, the report or question it came from,
when it was written and pinned, what replaced it) and the supersede chain in
replacement order, each other note a link. A member who may push gets **Pin
for me only** (`scope: member`, as `cfd memory pin --me`), **Pin** on a
workspace-scope note, **Unpin**, **Replace…** and **Remove**, which closes the
detail and offers **Undo** in the footer; a replaced note offers no pin and
no **Replace…**. **Replace**, from a row or the detail, opens the composer as
`cfd memory add --supersedes`: the note's text, its kind (an outcome
note's becomes decision), its files and **Only me** for a member-scope note.
It sends `supersedes` with the note's ID; from the detail it then opens the
replacement. For a pinned note the server moves the pin to the replacement in
its own scope, so **Pin** is hidden and **Only me** is disabled at the note's
scope.

Every refusal shows the server's text unchanged, method included, in the
composer, the detail or, for a row's pin, a toast:
`memory.add: rejected, gitleaks rule github-pat at 0:22; remove the secret
and retry`, or `memory.pin: pinned workspace notes use 980 of 1024 bytes;
this note needs 120; unpin one first`. A pin refused after an add
(`memory.add: <id> is stored but not pinned: …`) also re-reads the list,
because the note was stored. A viewer sees no write controls. A server
without `memory.search` gets a neutral line asking for an update. Activity
words `memory.change` as "Dana pinned a team memory note", "The agent
added a team memory note" for a session's write or outcome.

## Files

`src/routes/files/` is the Files explorer and editor. The location picker at
the top of the tree column chooses what the explorer shows: **My files**, the
authenticated member's whole persistent home ([My files](#my-files)), then
each visible workspace's base branch and live session checkouts.
`files.tree`, `files.read`, `files.write`, `files.diff`, `files.upload`,
`files.download`, `files.rename`, `files.remove` and the `home.*` methods are
available through both the local SSH-backed gateway and the server-hosted
WhoIs gateway ([local-gateway.md](../docs/local-gateway.md#files-and-member-configuration)).
Directory requests are lazy and cached in `src/store/files.ts`; file content
comes from `files.read` or `home.read`. A live session's file can switch to
**Changes**, its diff against the base branch. The same explorer and editor
are a view of each session, scoped to that session's checkout: see
[Files in a session](#files-in-a-session).

| File | Holds |
| --- | --- |
| `index.tsx` | `FilesRoute`: the scopes, the picker and the route's tabs |
| `explorer-scope.tsx` | `ScopePicker`, the location picker |
| `ops.ts` | `useFileOps`: one `FileOps` per scope, its calls and what it allows |
| `explorer-provider.tsx` | `ExplorerProvider` and `useExplorer`: selection, naming, pending folders, moves, the dialogs and the transfers |
| `explorer.tsx` | `Explorer`: the tree, its rows and its keyboard |
| `explorer-toolbar.tsx` | `ExplorerToolbar` |
| `entry-menu.tsx` | `EntryMenu`, a row's actions |
| `explorer-state.tsx` | `TreeExpansion`, `useListing` and `touchedPaths` |
| `name-row.tsx` | `NameRow`, the field a name is typed into |
| `dialogs.tsx` | The delete, move and replace dialogs |
| `transfers.ts` | `useTransfers` and `droppedUploads` |
| `zip.ts` | `zipItems`, a zip built in the browser |
| `transfer-status.tsx` | `TransferStatus`, the line under the pane |
| `file-icon.tsx` | `FileIcon`, an icon per file type |
| `pane.tsx` | `FilesPane`, the tree or Search beside the editor or the empty pane, its keys, and `closeTab` |
| `quick-open.tsx` | `QuickOpen`, **Go to file**, and `rankPaths` |
| `search.tsx` | `FileSearch`, find in files, and `byteRange` |
| `compare.tsx` | `Compare`, the file on disk beside unsaved edits |
| `text-menu.tsx` | `TextMenu`, the editor's right-click menu |

`ScopePicker` is a searchable `Command` list in a `Popover`, labelled
**Location**: **My files** under **Personal**, described as **Private to
you, shared by all your sessions**, then under each workspace's name
`<branch> (base branch)`, described as **Saving makes a commit on
<branch>**, and each live session by its label, its state and age beneath
(**Working · 15m**) and its branch in the tooltip and the search. The choice is `filesScope` in the store, kept across reloads; with
none, or one that is gone, the active workspace's base branch shows. Opening
a tab of another scope switches to it, and a link that asks for the home
(`navigate('files', { home: 'open' })`, as the agent configuration prompt
does) picks **My files**. With one scope there is no picker.

Folder chevrons turn as a folder opens. With no file open, the editor's
place says **Drop files here to upload to <folder>** with **Upload** and
**New file**, and takes files dropped on it into the folder the toolbar acts
in; a scope that cannot upload says **Select a file to view it** there.
Folder expansion is kept per scope
(`TreeExpansion`). `FilesPane` measures itself: from 640px the tree is a
280px column beside the editor, starting under the Main view tab; narrower, in a phone, a panel or a narrow
tile, it shows one at a time in the same place, both kept mounted. The tree
shows until a file is open, then the editor, whose **Files** button, an
arrow left, returns to the tree. The tree then has the open file's name and
a right chevron at its top right (**Back to <name>**), which returns to it.
CodeMirror provides syntax highlighting and find/replace. Images, PDFs,
media, tables, Markdown, notebooks and binary files have viewers of their
own ([Viewers](#viewers)). The editor renders complete UTF-8 text without
NUL bytes up to 64 MiB; an oversized response stays read-only.

The save action says what it writes: base files show **Commit…**, its
tooltip **Commit to <branch>: one commit, not pushed**, which opens a dialog
saying the commit lands on that branch and is not pushed upstream, then
creates one file commit (a failed commit keeps the dialog open with the
error); live-run files show **Save**, changing the
session's uncommitted checkout; files in **My files** show **Save**,
changing only the authenticated member's persistent home. Base writes need
the push permission, run writes the steer permission, and home reads and
writes are always for the calling member and need the launch permission. A
text file the member may read but not change shows **Read-only** in place of
the action. The header names a home file as `~/<path>`.

The editor's header is two rows. The first holds the open files' tabs, after
the narrow layout's **Files** button, in a `FadeStrip` that fades the edge
that hides tabs. The second is one 32px row (44px on a coarse pointer) that
never wraps. It holds the path, its folders muted and the name in the text
colour, cut from the left first when the row is full; right after it the save
action or **Read-only**, so the save action appears without moving anything;
then one view switch: **File** | **Changes** for a session file, **Preview**
| **Source** for a kind with a rendered view ([Viewers](#viewers)), and
**Preview** | **Source** | **Changes** for both, **Changes** with the
tooltip **Changes against the base branch**; then the viewer's controls, and
**Word wrap** and **Find and replace** while the text editor or Compare
shows (Compare has no **Find and replace**). Under 400px of pane width
(a container query on the editor) the header leaves out **Download**, which
the tree's toolbar and row menu keep, and a table's row and column count; a
picture's size moves to a muted caption under it. Under 360px with a mouse it
leaves out **Word wrap**, which Alt+Z and the right-click menu keep, so the
path keeps some room beside **Save** and **Preview** | **Source** | **Changes**.
A touch screen has neither, so there **Word wrap** stays at every width and the
path gives way; only the save action beside a **Preview** | **Source** switch
leaves it no room under 360px.

**Word wrap** (`WrapText`, pressed while on, tooltip **Word wrap · Alt+Z**)
wraps long lines instead of scrolling sideways, in the editor, read-only
text and both sides of Compare. A wrapped line's later rows start under its
text, not at its indent, and never past half the row. The indent is a hanging
`text-indent`, so a tab after the text keeps the column it has unwrapped. It
is one choice for every file,
`editorWrap` in the store, kept across reloads and off until turned on. The
editors share a CodeMirror compartment (`wrapLines`) that follows the
store, so turning it on or off keeps the caret, the scroll position and the
undo history. Read-only text, Compare's on-disk side included, takes focus
(`tabindex="0"`), so its keys, Alt+Z among them, work there too. **Find and
replace** shows its key as **Find and replace · Ctrl+F** (⌘F on macOS).

A right click in the editor's text, or Control and a click on macOS, opens
`TextMenu`, the house `Menu` at the pointer: **Cut**, **Copy**, **Paste** · **Select all** · **Undo**,
**Redo** · **Find and replace**, **Go to file** where the location can be
searched · **Word wrap**, a checkbox item. Every label starts after the
checkbox's gutter, so they line up. Each shows its key the way the
reader's keyboard writes it (`formatKeys`): Ctrl+X, Ctrl+C, Ctrl+V, Ctrl+A,
Ctrl+Z, Ctrl+Y (⌘Shift+Z on macOS), Ctrl+F, Ctrl+P and Alt+Z. **Cut** and
**Copy** are off without a selection, **Undo** and **Redo** with nothing to
undo or redo, and read-only text leaves out **Cut**, **Paste**, **Undo** and
**Redo**. A right click outside the selection first moves the caret there;
one inside keeps it. While text is selected the caret's line is not tinted,
since the tint would paint over the selection the menu acts on. Once an item
runs, focus goes back to the editor with its selection, except into **Find
and replace** or **Go to file**, which returns to the editor when it closes.
**Copy** and **Cut** write with `navigator.clipboard.writeText`, and **Cut**
deletes only once the copy landed. **Paste** reads with
`navigator.clipboard.readText` and inserts at
the selection as one undo step. Where the browser refuses or has no
clipboard API (Firefox without clipboard reading, a denied permission, a
plain-HTTP address), a toast says **Could not copy:**, **Could not cut:** or
**Could not paste:** and the browser's reason, or **the browser gives this
page no clipboard access**, then the key to use instead, such as **Press
Ctrl+V to paste instead.** Shift and a right click leaves the browser's own
menu, for spelling and extensions. The menu key and Shift+F10 open the menu
at the caret. A touch screen keeps the browser's long-press menu. Compare's
editable side has the same menu without **Find and replace**, which Compare
has neither a key nor room for; a right click on the on-disk lines that a
narrow Compare shows inside your edits keeps the browser's menu, whose
**Copy** takes their text.

Saves are explicit (**Save**, **Commit…**, or Ctrl/Cmd-S, which
opens the same commit dialog for a base file); there is no autosave or
force-save. The save action shows only while the file has unsaved edits,
and the tab then carries a dot: with a mouse in the place of the tab's ×,
which shows while the tab is hovered or has keyboard focus, and on touch
beside it. A tab closes from its ×, a middle click, or
Delete while it has focus. A file opened with a single click in the tree is
a preview tab, its name in italics: the next file opened with a single click
takes its place. A double click on the row or the tab, or an edit, keeps it.
A file opened from **Go to file**, Search, a link or a row's **Open** opens
kept. Opening a file from **Go to file**, Search or a tab selects its row
and opens the folders above it, as a click on the row does, so the
toolbar's **Download** acts on it. Open tabs and the active one are kept in
the browser per member (`savedFileTabs`), without the tabs of sessions that
have ended, and come back after a reload: a session that ends leaves what is
kept at once, and each list of the sessions the dashboard reads, a reload's
first included, closes the tabs of sessions it shows ended, except a tab
holding unsaved edits. Drafts live in memory only and survive route changes
and reconnects to the same identity. A different authenticated member or
server clears them. The browser warns before unloading dirty buffers. The
revision is the SHA-256 of the complete bytes read. A failed save keeps the
draft and shows its error.

A file that changed on disk is read again (below). With no unsaved edits the
editor shows the new content and says nothing. With unsaved edits, or after
a save the server refused because the file moved past the draft's revision,
the editor keeps the draft and shows **This file changed on disk since you
started editing.**, with the server's refusal and the reread's error under
it, and the save action gives way to three buttons in one row. **Compare**
(**Close compare** while it shows) shows the file on disk, read-only,
beside the draft, which stays editable (`@codemirror/merge`), both
highlighted for the file's language; each column's label is muted and
marked by a 2px bar in its diff colour. Below 640px the two share one
column, the lines on disk shown inline above the draft's, and the two labels
share one row, each after a swatch of its colour. Compare opens scrolled
to the first difference. **Save mine** (**Commit
mine…** on a base branch) saves the draft over the newer revision.
**Discard mine** asks **Discard your edits?**, then discards the draft and
shows the file on disk. A reread that fails, as for a file the agent deleted
or renamed, or that finds a file no longer text, leaves the draft in the
editor: **Compare** is off with the reread's error as its tooltip, or
that the file on disk is not text or is too large, **Save mine** writes the draft with an empty revision, which
creates the file and is refused when one exists, and is off over a file
that is not text, and **Discard mine** leaves the reread's error in place of
the editor.

All sessions the member launches and their Environment mount one shared
read-write persistent HOME, so uploaded configuration and saves are
visible to active and future sessions; a tool may need to reload. Files edits
do not create CLI snapshot history. Optional run
snapshot pins are provenance, not isolated writable copies. Manual profile
push and rollback overlay snapshot files into that same HOME without removing
paths absent from the snapshot; rollback is not an exact-tree restore.

A `run.diff` event drops every listing and document cached for that session,
because its checkout changed; a save into a session's checkout causes one too.
The tree and the editor keep what they last read until the reread lands
(`useListing`, `FileEditor`), and `EditableDocument` then replaces only
the span that differs, so an open folder does not blink and the caret, the
scroll position and the marked line stay where they were. What `useListing`
keeps belongs to one folder of one location, so another location or repo
shows **Loading files…** until its own listing lands. A draft started
during the reread is still based on the revision that was on screen.

### The explorer

`Explorer` is the same tree in every scope: **My files**, a base branch and
a session checkout, on the Files route and in a session's Files view. It is
written against `FileOps` (`ops.ts`): each scope supplies the same calls,
`list`, `write` and `download`, plus `upload`, `mkdir`, `rename` and
`remove` where it has them, and `can`, the flags every button and menu item
reads. A scope shows only the controls it can ever use, except that a base
branch shows **Upload**, **New file** and **New folder** disabled, their
tooltip saying **The base branch is view and edit only. Add files in My
files or a session.**

| Scope | Can |
| --- | --- |
| **My files** | Everything below; **New folder** makes the folder on the server |
| Live session, with steer | **New file**, **New folder** (pending, below), **Upload**, **Rename**, **Move to…**, **Delete** and **Replace** on a conflict, besides **Download** |
| Base branch | **Download**, and **Commit…** with push |

Rename, move, delete, replace and download in a session, and download from a
base branch, need a server that lists `file-ops` in `server.info` features
and a gateway that lists `files.ops` in its capability methods; against an
older server those controls do not show, and a conflicting upload offers
only **Keep both** and **Skip**. The Android app saves no blob downloads, so
it shows no **Download** and no zip (`androidShell`).

`ExplorerProvider` wraps the tree and the editor: the narrow layout hides
the tree, and an upload in progress or an open dialog must outlive that. It
is keyed by the signed-in identity, and every answer is dropped when
`sameIdentity()` says the member changed while it was pending.

The toolbar, `role="toolbar"` and sticky at the top of the tree, leads with
**Upload**, a labelled button with a menu of **Files…** and **Folder…**,
then **New file** and **New folder**, and on the right **Download**,
**Refresh**, **Collapse all** and, for a session, after a seam, **Open in
editor** (`SquareCode`), which opens the session page's dialog under its rules
([Header](#header)). It does not name the root: the location
picker does on the Files route, and the chat does in a session. With more
than one row selected, **N selected** and **Clear** take the place of **New
file** and **New folder**. New and Upload act in the selected folder, or the folder holding
the selected file, or the root; their tooltips name it. **Download** acts on
the selection and says **Select a file or folder** while there is none. On a
coarse pointer **Upload** opens the file picker at once, with no folder
picker, and the toolbar has no **Download** or **Collapse all**; the row
menus still download.

The tree is a `role="tree"` with `aria-multiselectable`, one tab stop on the
selected or open row, or on the folded folder that hides it, or on the first
row once that row is gone. A click selects and opens; Ctrl/Cmd-click adds or
removes a row and Shift-click selects the visible rows from the last one
picked. A selected path that a reread no longer lists leaves the selection. The arrow keys move and select
(Shift extends), Right and Left open, close and climb, Home and End jump,
F2 renames, Delete deletes, Escape clears the selection, and Shift+F10 or
the menu key opens the row's menu. A folder lists 500 entries, then **Show
500 more (of N)**. A listing being read shows **Loading files…**, a failed
one its error and **Retry**, an empty folder **Empty**. An empty root says
**No files yet.** with **New file** and **Upload**, or **This branch has no
files.** on a base branch.

`FileIcon` picks a row's icon from its name: code, image, video, audio,
spreadsheet, JSON, archive or plain text. In a session a file it changed is
tinted with the accent and a folder holding one shows an accent dot
(`touchedPaths`, the session's changed paths). The dot, and a credential
file's lock, sit in a column of their own at the row's end, so the **…**
button appears left of them without moving them. The open file's row has a
2px accent bar down its left edge and medium-weight text, also while other
rows are selected; selected rows have the selection fill. An open folder
draws a 1px `--seam` guide down its children, under its chevron.

Each row has a **…** button in the `ListRow` `hoverAction`, which a coarse
pointer always shows; a right click, or a long press in a browser that
sends it as one, opens the same `Menu`. Items the scope cannot use are left
out:

| Row | Items |
| --- | --- |
| File | **Open**, **Download** · **Rename**, **Move to…**, **Copy path** · **Delete** |
| Folder | **New file**, **New folder**, **Upload files…**, **Upload folder…** · **Download as zip** · **Rename**, **Move to…**, **Copy path** · **Delete** |
| Pending folder | **New file**, **Upload files…** · **Rename** · **Discard** |
| Symlink | **Rename**, **Move to…**, **Copy path** · **Delete** |
| Credential file | **Copy path** · **Delete** |
| Several selected | **Download as zip** · **Move to…**, **Copy paths** · **Delete N items** |

**Copy path** copies the path as the scope shows it: `~/<path>` in **My
files**, relative to the repository elsewhere. **Refresh** drops every
listing of the scope from the store (`refreshTrees`, or `invalidateRun` for
a session), so each open folder is reread; `useListing` keeps the last
listing up meanwhile.

A name is typed where the entry sits. **New file** and **New folder** open
the folder and put `NameRow` first among its children, with the entry's
icon; **Rename**, or F2 on a focused row, replaces the row's label with a
field holding the name, its stem selected. Enter commits, and a new file
then opens in the editor. Escape or leaving the field cancels. A name is one
path segment: an empty one, one with `/`, `.` and `..` are refused before any
request, and a server refusal such as `notes/drafts already exists` shows
under the field, which stays open. When naming ends, focus returns to the
row, to the folder a new entry was named in, or for one at the root to the
tree's tab stop (`takeFocus`). A menu item that opens the field does so from
the menu's `onCloseAutoFocus`: a closing menu returns focus to its button,
which would otherwise blur the new field and cancel it. That button, which
a closing menu or a dialog it opened focuses, hands focus on to its row.

A session has no empty folders: git does not keep them. **New folder** there
adds a pending folder, kept in the explorer and shown in italics, titled
**Empty folder: saved when a file is added**. A file created or uploaded
into it makes it real; until then **Rename** and **Discard** change only the
explorer, and the folder is gone when the explorer unmounts.

**Delete**, or the Delete key, opens an `AlertDialog` titled **Delete
<name>?**, or **Delete N items?** listing them, that says a folder goes with
everything in it and when open files under it have unsaved edits. Confirming
calls `remove` once per topmost path and rereads the folders that held what
was deleted. A refusal stays in the dialog, which then lists only the paths
left, so confirming again goes on with them. Focus then goes to the row
above the first deleted one (`focusAfter`). There is no trash.

Dragging rows onto a folder, or onto the root, moves them at once with
`rename`, then shows **Moved <name> to <folder>/** with **Undo** for 8
seconds, which moves them back; a pending folder moves, and moves back, in
the explorer only. A row cannot land on itself, inside itself, or in the
folder it is already in. **Move to…** in the menu asks for the folder by
path in a dialog, for keyboards and touch. Folders in that path that do not
exist are made: `files.rename` makes them, and in **My files**, where
`home.rename` does not, a rename answered with not found calls `home.mkdir`
for each, taking an already-exists answer as done, then renames again. A folder typed into itself keeps
the dialog open with **<name> cannot be moved into itself**. Focus then goes
to the moved row, or to the folded folder that hides it.

Open tabs stay truthful in every scope. After a rename or a move,
`movePath` rekeys the tabs, documents, drafts and listings of that path and
of everything under it, so a renamed file keeps its tab and its unsaved
draft, and `TreeExpansion` keeps a renamed folder as open as it was. After a
delete, `dropPath` closes those tabs and drops their documents and drafts.
A listing or read in flight under the moved path is dropped, so its reader
asks again at the new one. A save in flight keeps its `saving` state and
settles on the file wherever it is by then: the editor follows the
`pathMoves` recorded since the save began (`followKey`), and drops the
answer when the file was deleted.

**Upload** opens the system picker for files or for a folder. Files and
folders dragged from the desktop upload into the folder under the pointer:
a folder row is that folder, a file row its parent, the toolbar or the
empty pane below the tree is the root, and the empty editor pane is the
folder the toolbar acts in. The folder that would receive them is
outlined, and a folded one opens after 600ms. `droppedUploads` walks dropped
folders with `webkitGetAsEntry`, so their structure is kept; empty folders
are not created. `useTransfers` sends one upload call per file, in order,
first without `overwrite`. A file over 64 MiB fails without being read.
Files the scope already has are collected and asked about once at the end,
in a dialog titled **Replace N files in <folder>?**, or **N files already
exist in <folder>** where the scope cannot replace, that lists them. It
offers **Skip**, **Keep both**, which saves each as `name (1).ext` or the
next free number and has the focus, so Enter is safe, and **Replace** in the
danger colour. Its sentence names the copy Keep both makes of the first
file, such as **sales (1).csv**. Each file that failed is listed with the server's error until
dismissed. One transfer runs at a time: a drop is taken, and a second one
refused, before its folders are walked. An upload or download started as
one member stops when another signs in, before any byte is sent or saved.
While the route is mounted, a file dropped anywhere else on the page is
refused, so it cannot replace the dashboard.

`TransferStatus`, pinned under the tree column, or under a narrow pane so it
shows beside the editor too, shows **Uploading 3 of 12 to ~/notes · name ·
1.2 MB of 9.8 MB** with **Cancel** right after it and a progress bar, **Reading dropped
files…** while a drop is walked, and **Reading folders…** then **Zipping**
for a zip. **Cancel** stops after the file in flight and says **Upload
cancelled. <name> may still have landed; the files after it were not
sent.**, or **Upload cancelled. Nothing was sent.** before the first file,
which also stops the walk of dropped folders. Cancelling a download hides
its status at once and drops its answer. A file downloads with `download` and saves through an object URL.
Several rows or a folder download as one zip built in the browser
(`zipItems`, fflate): it lists the folders first, leaves out symlinks and
credential files, and refuses past 256 MiB with **These files are over the
256 MiB a zip download holds. Download fewer at a time.**, or with nothing
to put in it with **No files to zip. Empty folders, symlinks and credential
files are left out.** Nothing watches a
checkout or the home: a file an agent writes shows after a **Refresh**, or
in a session after its next `run.diff`.

Inline and dialog errors show the server's sentence without its method
prefix (`errorSentence`). A symlink shows a link icon and does not open.
Drag and drop needs a mouse. On a phone every action is in the toolbar or
the row's menu.

### Files in a session

`RunFiles` (`run-files.tsx`) is the session page's Files view: that session's
checkout under its branch name, with the explorer, the editor, the tabs and
the narrow layout of the Files route (`FilesPane`). Its tabs are the open
files of that session; they are the same tabs the Files route shows when the
picker is on that session. A session with more than one repository shows a
tab per repository above the tree, and the explorer acts in the one picked;
the Files route's picker shows the primary repository. The base branch and
**My files** stay on the Files route.

Session operations need permission to steer the session. An upload, a
rename, a move and a delete each change the session's uncommitted checkout,
and `invalidateRun` rereads its listings afterwards.

`openInFiles(runID, { path, line, column })` (`open.ts`) is the one way in
from outside the tree. It navigates to the session route with `view: 'files'`,
`file` and, when named, `line` and `column`; those three are not written to
the address. The view opens the file, opens the folders above it in the tree
and scrolls its row into view (`TreeExpansion reveal`), and the editor puts
the caret at the line and column, scrolls the line to the middle and marks
it with the selection colour. The mark follows edits and stays until another
line is opened. Following the same link again is a new navigation, so it
shows the line again. A line past the end of the file marks the last line.
A file the checkout does not have opens with the server's `files.read` error.

Three things call it: a file's header in the Changes view, a path in the
Chat view and a path in one of the session's terminals.

`findPaths` (`paths.ts`) reads what could name a file: `path`, `path:line`,
`path:line:col` and `path#L12`, relative to the repository, with a leading
`./`, or under `/workspace/`, where every session's checkout is mounted. A lone
word counts only with an extension or a line (`go.mod`, `Makefile:12`).
URLs, absolute paths outside `/workspace`, `..` and `.git` segments are not
paths.

A path is a link only when it is a file in the checkout, and the dashboard
does not ask the server about text that is merely on screen. `isRunFile`
answers from the directory listings in `src/store/files.ts`, the cache the
tree fills, and reads at most two it lacks: the repository root, which rules
out prose such as "and/or" with no request of its own, and the file's
directory. The Chat view asks when the pointer reaches a path or a finger
taps it (`FileLink` in `path-link.tsx`); a terminal asks for the line under
the pointer (`findRunFiles`, through `useXterm`'s `findLinks`, which joins a
wrapped line before it is searched). Each listing is fetched once however
many paths wait on it, so every path in a directory becomes a link together,
and a path that became a link stays one while it is on screen. A path
that is not a file is never styled and does nothing when clicked. Until a
path's directory has been listed it has no link style and cannot be reached
with Tab; the tree is the keyboard's way to any file.

### Go to file and Search

A server that lists `file-search` in `server.info` features, through a
gateway that lists `files.search` in its capability methods, can list and
search a whole session checkout or base branch: `files.find` and
`files.search` ([local-gateway.md](../docs/local-gateway.md#files-and-member-configuration)).
There, above the tree, sit **Go to file**, a search-field-shaped button with
the `FileSearch` icon, and a **Files** | **Search** switch. **My files** has
neither. The header's **Find and replace** has the `TextSearch` icon, so the
plain magnifier only means Search.

**Go to file**, or Ctrl/Cmd-P anywhere on the Files page, or in a session
while focus is in its Files, opens a command palette over the page; neither
key answers inside a dialog. It calls `files.find` once per location and
keeps the list in the store (`pathLists`); **Refresh** and a `run.diff` drop
it, so the next open asks again. `rankPaths` keeps paths whose letters hold
the query in order, scores letters in the file name over the folder, runs
of letters and starts of words, and shows the best 50 with the matched
letters in the accent. Enter opens the file as a kept tab and puts focus in
its editor, or on the file's pane when a viewer shows it; Escape closes and
returns focus to where it was. A list the server cut says **Partial list:
the server sent only the first N files.**; 50,000 paths rank in tens of
milliseconds.

**Search**, or Ctrl/Cmd-Shift-F, puts a search field in place of the tree, a
magnifier before **Search in files**, with **Match case** and **Regex**
toggles. Another location drops the results and searches again. A search runs
on Enter and after a 300ms pause in typing; a newer search aborts the one in
flight and an older answer is dropped. Matches are grouped by file, under its
name, its folder muted and a count, one row per line with its number and the
match marked, cut around the match when the line is long. Up and Down move
between the field and the rows; Enter or a click opens the file as a kept tab
and selects the match and marks its line, through Source for a preview kind. `byteRange` turns
the server's UTF-8 byte offsets into string positions. The line under the
field says **N results in M files**, **No results.** or the server's error as
it is, such as an invalid regular expression; a cut answer adds **Showing the
first N matches. Narrow the search to see the rest.**

### My files

**My files** is the member's whole persistent home, the directory that is
`$HOME` in their Environment and sessions, read one folder at a time
through `home.tree` with nothing filtered. It is offered when the gateway
serves `home.tree`. The methods and the server's rules are in
[local-gateway.md](../docs/local-gateway.md#files-and-member-configuration).

A credential file, `locked` in `home.tree`, shows a lock at the end of its
row, cannot be renamed, moved, dragged or downloaded, and is left out of a
zip. Its menu offers **Copy path** and **Delete**. It opens like any file,
and the editor shows the server's refusal:
`home.read: .claude/.credentials.json is a credential file; read it in the Environment terminal`.

### Viewers

`src/routes/files/viewers/` decides how the editor pane shows the open file.
`viewerFor` (`registry.ts`) picks by extension (`fileKind` in `kinds.ts`):

| Kind | Extensions | Read with | Shows |
| --- | --- | --- | --- |
| Image | png, jpg, jpeg, gif, webp, avif, bmp, ico | download | `img` on a checkerboard, **Fit** or **100%** (hidden when the picture fits at 100%), pixel and file size (under the picture below 400px) |
| PDF | pdf | download | the browser's PDF viewer in an `iframe`, its own toolbar and side panel off (`#toolbar=0&navpanes=0`); the file size in the bar |
| Video, audio | mp4, m4v, webm, mov, ogv; mp3, wav, ogg, oga, opus, m4a, aac, flac | download | `video` or `audio` with controls; the file size in the bar |
| SVG | svg | read | **Preview** in an `img` from a `data:` URL; **Source** |
| CSV, TSV | csv, tsv | read | **Preview** as a table with a sticky header, at most 2,000 rows, 200 columns and 20,000 cells, number columns right-aligned, rows and columns counted in the bar from 400px; **Source** |
| Markdown | md, markdown | read | **Preview** (`MarkdownPreview` in `markdown.tsx`); **Source** |
| Notebook | ipynb | read | **Preview** of the first 500 cells of an nbformat 4 notebook: Markdown cells, highlighted code cells, and text, PNG and JPEG outputs; **Source** |
| Anything else | | read | the editor |

Read is `files.read` or `home.read`, as before. Download is the source's
`FileOps.download` (`ops.ts`): `files.download` for a session checkout or a
base branch, `home.download` for My files. A byte file is never sent through
`files.read`, and is read once: the reread a session change causes for text
files skips it, and **Reload** reads it again. Its object URL is made in an
effect and revoked when the file closes or its bytes change.

The header's view switch holds **Preview** and **Source**, and its path
row the viewer's controls: a picture's **Fit** and **100%**, **Reload** for
byte files, and **Download** where `ops.can.download` allows it (not in the
Android app, which saves no blob downloads). A preview kind opens in
**Preview**, or in **Source** when a link opened it at a line, when it is
empty, when it has unsaved edits, or when it is Markdown over 32 KiB
(`previewAbove` in `registry.ts`): crafted emphasis takes the Markdown parser
time that grows with the square of its length. A notebook Markdown cell over
32 KiB shows as plain text. A cut table or notebook says how much it shows,
and that **Source** has the whole file. **Source**
is the editor, with **Save** and **Commit…** as for any file,
and **Preview** shows the draft. Byte and binary files have no **Save**.
The header's **Find and replace** shows only while the editor is.

The Markdown preview sets its own type: larger headings, the first with a
seam under it, 0.75rem between blocks, line height 1.6, table headers on
`chrome`, and task lists without bullets (`.file-markdown` in `index.css`).
A relative link or image is read from the file's folder as GitHub reads it
(`linkedPath`): a link opens that file in Files from the same source, a
`#anchor` scrolls the preview to the element with that id or the heading
GitHub would give it, and an image of a picture kind (image or SVG) is read
with the source's download. Each path is read once per preview, one at a
time, and once the pictures read pass 16 MiB, or a folder listing already
sizes the next one past it, the rest are not read. An image that is not a
picture, is not read or fails to load shows its alt text. A link to another
site opens in a new tab, and an image from one, in the preview or a notebook
Markdown cell, is fetched with no referrer. Raw HTML shows as text, and
`javascript:` and `data:` links are dropped.

A blob URL opened as a page, from **Open image in new tab** for instance,
runs with the dashboard's origin. So every blob the viewers make is typed
from the extension by a fixed list of picture, PDF, video and audio types,
anything else `application/octet-stream` (`blobType` in `kinds.ts`), which a
browser saves rather than renders; an SVG, which runs script as a page, is
drawn by an `img` from a `data:` URL, which has no origin; notebook HTML
outputs are not rendered; and only a PDF goes in an `iframe`: when
`navigator.pdfViewerEnabled` and its bytes start with `%PDF-`. Nothing else
is put in an `iframe`, `object` or `embed`.

A file `files.read` marks binary shows a card with its name, size,
**Download** and **Open as text**, which shows the server's text read-only.
A picture the browser cannot draw (a Git LFS pointer, an empty file), a PDF
it cannot show and a video or audio file it cannot play show the card with
the reason, where **Open as text** shows the downloaded bytes as text. A
byte file that fails to download shows the server's error on the card, such
as the 64 MiB refusal; on a server without the `file-ops` feature, which
brought `files.download`, it starts with **This server is too old to send
this file:**. A notebook that is not nbformat 4 JSON says why in place of
the preview. A viewer that throws shows its error in place of the file;
the next file opens as usual.

A file over 16 MiB by its folder listing is not read until **Open anyway**,
with **Download** beside it. A file not yet read whose folder has no
listing, as when a link opens it, asks for that listing (`useListing`) and
is read once the listing answers; a listing that fails or lacks the file
lets it be read. Text over 2 MiB opens without highlighting. Highlighting comes from
`@codemirror/language-data`, matched by file name (`Dockerfile`) or
extension; each language's parser is a chunk fetched the first time a file
needs it, not by `preloadChunks`, and one that fails to load leaves the file
plain. `editorHighlight` (`document.tsx`) colours keywords, strings,
literals, comments, names being defined, properties, types and functions,
tags, operators and Markdown headings from the theme's tokens.

## Templates

`src/routes/templates/` is a two-pane library of the active workspace's
templates (`template.list`). The list, sorted by name, has a search over
name, task, agent, mode and model, and one row per template: agent glyph,
name, a clock when it is scheduled and the mode word (Standard, Enhanced,
Background). The arrow keys, `Home` and `End` move the selection and focus
together; `ArrowDown` in the search enters the list and `Esc` clears it. The
selection is the address's `id`; with none, or a name the workspace lacks
("That template is not in this workspace."), the first row is shown. A new
or duplicated template is selected once saved, and deleting the selected one
selects the next.

The detail shows the name, the mode, **Edit**, **Schedule** and a menu with
**Duplicate** and **Delete**; a meta line with the agent, the model or
"agent default", the effort when set, the schedule or
when it was saved, and the advisory budget; then the task. The schedule
reads in words when the editor's fields can show its rule (`Scheduled
weekdays at 09:30 Europe/Berlin, next in 3 hours`), with the time in the
browser's locale format, and as the rule otherwise (`Scheduled */15 * * * *
UTC`). Each `{{name}}`
placeholder (the server's pattern in `internal/templates/render.go`) is an
inline field at its first occurrence, prefilled with the template's default;
later occurrences mirror it. "N of M filled" counts placeholders with a value
or a default, and a preview shows the rendered task. The footer shows "~N
tokens" (characters / 4, an estimate whatever the agent's tokenizer), a
field's default while it has focus, or "Fill N more to launch" on the
disabled **Launch**; **Copy** copies the rendered task. `Enter` in a field
moves to the next empty one, or launches once none is left. **Launch** sends
`template.launch` with only the values typed over a default, never the task,
reads "Launching…", with every **Launch** held, until the server answers so
one click starts one session, and opens the new session; a refusal toasts the
server's error. Typed values last, per workspace, while the page is open.
On a phone the list and the detail are one pane at a time, with
**Templates** to go back. A failed `template.list` read shows the
server's error with **Retry**.

**Schedule** opens the schedule editor in a dialog
(`schedule-editor.tsx`, rules in `schedule.ts`). **Repeats** picks Daily,
Weekly, Monthly or Cron. Weekly ticks days, Monday first; Monthly picks a
day from 1 to 28. All three take a time (default 09:00) and an IANA zone
(the browser's for a new schedule, the rule's own when editing), and show
the rule they save, such as `CRON_TZ=Europe/Berlin 30 9 * * 1-5`; a UTC rule
has no prefix. The rule keeps the zone the server already took; any other
Area/Location name is saved in the browser's canonical spelling, which
Go's zone database loads (`europe/berlin` saves as `Europe/Berlin`).
A name without a slash other than UTC is refused, since `Intl` maps
abbreviations such as `BST` to surprising zones ("Use a full zone name
such as America/Los_Angeles."), and so is an Area/Location name `Intl`
does not take ("Not an IANA zone name. Check the spelling."). Save is
disabled at once; the message shows when the field is left or Enter is
pressed in it, when the editor opens with a refused zone, and when a rule
carried from Cron brings one. Cron takes the rule as text and is where a
rule the fields cannot show exactly opens. Switching to Cron fills in the
rule the fields made, unless Cron holds a rule only it can show, and a
rule typed in Cron carries back into the fields when they can show it.
While the form shows the saved rule, the next launch is the `next_fire_at` that
`schedule.save` returned, shown relative and in the viewer's local time
("your time"), never computed in the browser. **Duplicate** opens the form
prefilled under
`<name> copy`. The form's agent select lists the agents from `agent.list` by
display name and keeps the template's current agent as an extra option when
the list omits it. An **Effort** field, as in New session, shows for an agent with
`effort_levels`, and picking an agent that lacks the chosen level clears it. Its **Parameters** group lists each `{{name}}` the task
uses, live, with an optional default (clearing the field removes it); defaults for names the task no longer
uses are dropped, and the template's budget hint is kept, so an edit never
wipes either. With no templates the view says what one is and offers
**New template**.

Save, **Delete** and the schedule save follow [Actions](#actions): the dialog
closes on Save or Delete and the list shows the result at once; a saved
schedule shows at once and its next launch arrives with the server's answer.
A refusal puts the list back and shows the dialog again, reopened if closed,
with what was typed and the server's error. At the deadline it shows "The
server did not answer in 5 seconds." with **Retry**. `template.save` and `schedule.save`
upsert by name, and a delete retry treats "not found" as deleted, so a retry
never applies twice. A refusal or deadline puts back the last value the
server confirmed, and only while the row still shows that action's
prediction. A late success shows the saved row or removes the deleted one,
and closes the dialog only if it still shows that unedited draft. If another
dialog is open when a failure arrives, it stays as it is and a toast shows
the error with **Reopen**, plus **Retry** at the deadline; a late refusal
replaces that toast, and is dropped once a **Retry** of that action was
answered. A late success of that action dismisses its toast. After the
signed-in member changes, the toast is dismissed, its **Retry** and
**Reopen** do nothing, a later failure of that action is not shown, and its
late answer or rollback leaves the lists alone.
The same toast shows a failure that arrives after you
left Templates, or after a workspace switch, and its **Reopen** opens
Templates in the workspace the action was sent from, with the dialog as it
was. A form reopened before the first `template.list` read answers keeps
what it saves.
**Retry** in a dialog sends what the dialog shows now, so edits made after
the deadline are not lost. A template whose save the server has not answered, past the deadline
too, offers no **Launch**, **Delete** or **Schedule**, since
`template.launch` sends the name and the filled-in parameters, never the
task. **Unschedule** reads "Unscheduling…", then
"Still waiting for the server…" past the deadline; while a schedule save for
that template in that workspace is unanswered it reads "Saving…" and is disabled, so the delete
cannot land before the save. Both holds last across leaving Templates and
coming back, and so do the lists, kept per workspace in
`src/store/templates.ts`: coming back shows them at once, an answer or
rollback that arrives after you left still lands on them, and the composer
and palette pickers read and refresh the same lists.
When saves of one template, or of its schedule, overlap, only
the answer to the last one sent is written; an earlier answer leaves the
list alone. An earlier save's answer becomes the value a later pending
save of that template, or of its schedule, puts back on a refusal or
deadline. A `template.list` or `schedule.list` answer older than the last
one applied in that workspace, or sent before the signed-in member
changed, is dropped. A `template.list` or `schedule.list` read,
on opening, on a workspace switch or after **Unschedule**, keeps the
templates and schedules saved or removed here while it was pending, and
those whose save is still unanswered. A
refused delete puts the template back only if none of that name was saved
meanwhile, and a successful delete removes the row, or its schedule, only if
none of that name was saved after the delete was sent. An answer or rollback that arrives after the active workspace
changed lands on the list of the workspace it was sent from, not the shown one.

## Agents

An **agent** is the coding CLI a session starts, such as Claude Code or Codex.
The **Agents** page (`src/routes/agents/`) and onboarding's Agent step
share `src/components/agents/`. In the page header **Compare modes** opens
the Standard and Enhanced cards (`ModeOverview`). **Add agent…** registers
a custom CLI where the gateway serves `agent.register`. **All agents**
returns from setup or registration. Leaving registration with **Cancel**
or **All agents** returns focus to **Add agent…**. Closing the comparison
returns focus to **Compare modes**.

While `agent.list` is pending, three row skeletons appear after 200ms.
Before the first install, **Available agents** lists each CLI, its modes
and **Set up** where available. After the first install, the heading
counts agents ready to run or needing attention. **More agents** lists
the remaining setup actions below the installed agents, and the **More
agents** link beside the heading moves focus to that list's heading.
If the gateway offers neither `agent.install` nor a terminal socket, both
catalogs show a command to run on your computer for each uninstalled
shipped agent, such as `cloudfield agent add codex`. The command uses
`useCommandName` and the exact `agent.name`. Custom agents get no command.

**All agents** returns focus to the agent's action.
After installation, **Done** waits for the refreshed list before focusing
the installed agent's action.

Installed rows pair a coloured `AgentGlyph` with "Ready", "No login found"
or "Installed" when the agent reports no login status. Gateways without
launch access show "Login found" in place of "Ready". A usage limit or
login warning marks the row that needs attention. "Signed out" and
"Sign-in refused" keep `login_problem` below unless it repeats the status.
On older servers the Codex row offers only the default login.
Where `agent.list` gives `sign_in_sandbox` or `sign_in_refused`,
`DefaultSignIn` and `AgentSetup` render `SignInElsewhere` (the CLI command,
or the server's reason) in place of every default sign-in: no terminal tab
opens and no API key is sent. `DefaultSignIn` keeps that for the open
dialog whatever a later read says. A running sign-in with
`replaces: "default"`, in the dialog's target or in `agent.login.list`,
makes `AddedSignIn` and `NamedCodexSignIn` render `DefaultSignInRuns`:
the same command, no sign-in socket, no `agent.login.add` and no result
wait.
Onboarding and Settings keep the installation status and supported modes
on each row.

On the Agents page the first control beside the name is **Run** when
ready or **Log in** for setup. With a terminal socket and `login_command`,
**Sign in** or **Sign in again** opens the dialog for the default login.
When an added login makes **Run** available, **Sign in again** appears
beside it only with sign-in support and an explicit `login_problem` on
the default login. For a missing default, Claude Code offers **Sign in**
in the login list and Codex offers **Sign in to default** on its agent row
when sign-in is available. When the server
refuses added logins, only the default login can make **Run** available
on the agent row or in the login panel.
The onboarding Agent step passes `signInOnly="claude"`, so only Claude Code's
row offers **Sign in** there; other rows keep **Log in**, which opens setup.
The step reads `agent.list` again when the dialog closes, as Agents does.
The first setup action is primary before any install.
Missing logins get equally prominent **Sign in** actions. A running sign-in takes precedence over both.

**More** holds **Set up again** for runnable agents. Where the gateway
serves `agent.remove`, it also offers **Remove…** for an installed agent
or a member's custom definition.
It opens `RemoveAgent` (`remove-agent.tsx`), a confirmation that says what is
deleted (`~/.local/bin/<executable>`, plus the Enhanced adapter's link, or the
member's definition) and what stays; a refusal appears in the open dialog, and
success reloads the shared agent list, so the launcher's picker updates too.

Tab order follows each row from left to right: **Default mode**, the main
action, **More**, then the login controls under the row. Mode moves below
the name on narrow rows. Agents without Enhanced support show "No Enhanced mode"
beside **Default mode** and keep Standard and Background available.
**Default mode** writes `launchDefaults` without changing
which agent **New session** preselects.
**Run** remembers the agent and its default mode and opens **New session** on it;
in onboarding it moves to First session with that agent preselected. **Add
agent…** (`add-agent.tsx`) asks for a name, a Standard and a Background
command and an optional Enhanced command, Enhanced start mode and login file,
sent through `agent.register`. The Background default follows the Standard
command's first word, which is also the executable. A session that is not
signed in offers its terminal login method, typed as the ACP server command
(`agent_command` in the session state) with the method's args.

**Private Codex logins.** On servers advertising `codex-logins`, members
with launch permission can read their own shipped Codex logins through
`agent.login.list`. The Codex row groups **Default login** with **Switch
account** and the private count with **Add private login**. The count opens
**Private Codex logins** in the same panel as Claude Code's list. **Remove**
sits beside each login name. On phones **New session** opens the launch
dialog where the caller chooses a login. Each ChatGPT meter uses `account.usage` with
`login` set to that ID. API keys show per-use billing without a meter.
There are no order, sharing or automatic switches. `added_refused`
disables adding and replacing and shows the server's reason. **Remove**
confirms deletion before sending `agent.login.remove` with the ID. A
refusal keeps the dialog open with the server error.

**Claude Code logins.** With the `logins` feature in `server.info` and a
terminal socket, **Add named login** on the Claude Code row opens
the sign-in dialog. **Sign in** still signs in the default login.
The login count opens the list when there are several logins or a lone
default login has a switch off, usage credits on or a usage limit below 100, or its `using_credits_at`
is set. A lone login with every setting as it starts has no **Use only up
to** or **Use usage credits**, and with `using_credits_at` no switch at all, since the server
refuses to change one. With Automatic off there, the list's lead says that a
session that names no login is refused until Automatic is on, here or with
`cfd agent logins auto default on`, since New session's
**Automatic** names none. Turned back on, the server drops the row; the page keeps
it, and the focus on its switch, until the member leaves the page. With multiple
logins the status shows the count, such as "3 logins". A `login_problem`
adds "default login signed out" when `login_blocks_launch` is set and
"default login sign-in refused" otherwise. The row offers **Run** while
any login works. An added login counts when the list reads its kind
and names no `problem`. **Manage logins** moves focus to **Claude Code
logins**, replacing the gallery on desktop and opening a dedicated view
with the mode picker, **Run** and **Add named login** on phone. **All agents**
returns to the count. The list shows `agent.login.list` in priority order.
Each switch's accessible name includes the login, for example “Automatic,
work”. Cancelling removal returns focus to that login's **More** button.

The overview and list share `account.usage` reads. The overview shows
the first eligible automatic login before usage is weighed and the
percentage left in its current 5-hour and 7-day windows. Codex uses the
provider's window labels. Missing, expired and stale windows supply no
overview meter. The list retains stale usage with its error.
The introduction distinguishes launch selection from a
running session's automatic switch, which requires fallback and a recognized
usage-limit response. Everything owner-only there, the list and its reads,
whom the account is shared with, **Add named login** and its outcome and the
running sign-in, belongs to the signed-in identity: a gateway bound to
another member shows none of it, and an answer read for the previous one
never lands. Each login has its rank (1, 2, 3) beside
**Move <name> up** and **Move <name> down**, disabled at the ends
(`agent.login.order`, every id). Each control is a server-decided action
(see [Actions](#actions)): while its call and the read of the list after it
are pending, it alone is locked (a switch with `aria-disabled`, so it keeps
focus) and shows "Saving…" beside a switch or
"Moving…" in the moved row, then "Still waiting for the server…" past the
deadline. Any outcome of a change, an answer, a refusal or a failure that
may hide a committed change, reads the list again, and only the newest read
of the list lands; a call waits for that newest read. Every arrow waits for
an order call until a list read after it lands, since the next move is built
from the order the server keeps. If that read fails, the arrows stay off
until **Retry** lands a list. "Logins not read" and **Retry** appear above
the login list or on the Claude Code row when no list is visible.
Each login shows its name, kind and plan, "Tried first" on the
first eligible automatic login, a **Billed per use** badge,
and, with a warning triangle, "At its limit (<window>),
resets in …" while its 5-hour or 7-day window is at 95% or more (the
server's `ExhaustedPercent`) in a current (`ok`) read, naming the window that
resets last: those are the windows and the read the server starts and moves
every session on, so a `stale` read, or a model's own window, which counts
only for a launch that asks for that model, shows as usage only. At
only its own `usage_limit` it reads "At its 60% limit (<window>), …", muted
with no triangle, and that alone leaves the agent's row **Ready** and out of the "needs
attention" count (`loginLimit`, `LimitLine`); email and
organisation; with Use for shares on, a line only where it adds a fact
beyond the switch: whom the share serves, "Sessions of <teammates> can run
here too." (the teammates from `account.list` `shared_with`), which for a
login billed per use adds ", charged per use to <organisation>" ("login
<name>" when it has no organisation); "No new teammate session starts or
moves onto it while Automatic is off; one already on it keeps running."; or "A share cannot use this kind of login." for a default login
kept as an API key or a Console profile, which has no file a share mounts.
The teammates line is left out while `account.list` is unanswered, whose
error the list's lead shows verbatim, and when the account is shared with
nobody, which the lead says. The other two do not wait for it.
**How logins work** below the heading links to [agents.md](../docs/agents.md#several-logins).
The badge's tooltip and accessible name name the payer, "Billed
per use to <organisation>"; its
**Automatic** (`agent.login.automatic`) and **Use for shares**
(`agent.login.share`) switches; where `server.info` lists
`logins-usage-limit`, on a subscription login or one with `usage_limit` still
below 100, the **Use only up to** slider (`agent.login.usage_limit`), across
both switch columns, whose value and line follow a drag and which saves once,
when the pointer that drags is let go (`Slider`). Its line reads "Sessions
start on this login until its plan limit." at 100 ("Sessions start on this
login up to its plan limit, then spend usage credits." with `usage_credits`
on) and "From 60% used, new sessions start on another login with usage left."
below; "Saving…" takes its place while it saves, and **How it works** in the
list's lead says what the limit counts and lets through; and, where
`server.info` lists `logins-usage-credits`, on a subscription login or one
with `usage_credits` still on, **Use usage credits**
(`agent.login.usage_credits`), across both switch columns, whose line is only "No effect while Use only up to
is below 100%." while the limit is lower, and otherwise adds
"Sessions of <teammates> here spend them too." while it, Automatic and Use for
shares are on and the account is shared; "Claude refused at the limit. Passed over until
<time>." while `credits_refused_until` is ahead; with `using_credits_at`, a
"Using usage credits" badge and "A session on this login reported using usage
credits at <time>." (each `account.usage` answer for a login with either field
reads the list again, once); and its usage windows
(`account.usage` with `login`), whose reset reads in days and hours past 24
hours ("resets in 1d 16h"), as New session's limit lines do; Settings →
Usage reads hours ("resets in 76h"). A Console login, whose usage the server
reports `unsupported`, reads "No usage windows"; any other
read error shows verbatim, and windows kept from a refresh that failed (`stale`)
add "Last read, not current:" with its error. A login billed per use with Automatic on, below
the first automatic login, adds "Sessions can move here when the automatic
logins above it run out, charged per use to <organisation>." An added login has **Rename** (inline,
`agent.login.rename`) and **Remove** under **More** on its name line;
**Remove** confirms first, naming the email and organisation recorded for
the login when there are any and saying it does not sign the login out at
Anthropic (`agent.login.remove`). **Save** of a rename and **Remove** close
once their call answers, and the list is read again after. A
refusal shows verbatim and leaves only **Cancel** until the dialog is opened
again; on a login off for shares that teammates' sessions still hold, a line
above it says "Use for shares is off, so no teammate's session starts or
moves onto this login now; one already on it holds it until it ends." It links each of the caller's sessions it
lists after "your sessions", and, when it names `cloudfield account revoke`, links
Members, where a share is revoked. The default login has neither button and
says "Your default login, kept in your home. It cannot be renamed or
removed." A login that cannot sign Claude Code in shows why verbatim (the
default login's `login_problem` from `agent.list`, an added login's `problem`).
The default login then has **Sign in again** under it, or **Sign in** with
none found; signed in with no problem, it has **Switch account** (named
"Switch the account of default") when `agent.list` gives Claude Code a
`console_login_command`, as without one the dialog offers no choice of kind.
While the list is hidden, a Claude Code default login that `agent.list`
reads as found with no `login_problem`, with a `console_login_command`, puts
**Switch account** ("Switch the account of Claude Code") beside **Default mode**
on the agent's row. Both open
`{ agent: 'claude', mode: 'again', switching: true }`. Every added login has **Sign in again** under its facts,
whether or not it shows a problem, as the vendor can reject a login whose
files look fine. Each opens the sign-in dialog on that login. Each switch
references its explanation with `aria-describedby`. The switches sit beside the
login details when the list is at least 42rem wide and above the usage
bars on narrower lists.

**Sign-in dialog.** `AppShell` mounts `SignInDialog`
(`components/agents/sign-in-dialog.tsx`). A surface opens it with
`openSignIn({ agent, mode, login })` from `store/sign-in-dialog.ts`: `first`
signs a default login in, `add` adds a named login (with `login`, it
returns to that running sign-in), `again` signs a login in again (with
`login`, an added one; `switching` from **Switch account**); `onAdded` hears of the login an `add` added, which
New session picks. The store holds only that, never anything typed, and
is not persisted. Terminal sign-in needs the gateway's terminal socket
(`useCanSignIn`). An uninstalled agent offers **Open Agents** for setup.
The dialog is a portal over the page, so the signed-out
band coming or going above the page never resizes its terminal. Below
768px the actions stay above the keyboard while the body scrolls.
Codex uses a bottom sheet sized to its contents. Its terminal and other
agents use the full height. On wider screens the dialog is up to 576px
wide, or 768px for Codex and any terminal step. A
`StepIndicator` (`ui/step-indicator.tsx`) shows Name, Sign in and Done for
`add`, Sign in and Done otherwise, each step checked once done; a sign-in
that added nothing crosses out the last step and names it "Not added".

**Default Codex login.** **Sign in**, **Sign in again** and **Switch account** offer
two methods before anything runs. Cloudfield keeps one default Codex
login across workspaces. When the server reports `saved_login_kind`,
the Agents row and replacement prompt show **API key** or **ChatGPT
sign-in**. Confirm **Replace my existing Codex login**
to overwrite it, even if the old login has expired. **Add private login**
keeps the default intact.

- **ChatGPT device code** uses the ChatGPT plan. **Start device sign-in**
  runs `codex login --device-auth` in a new Environment terminal tab.
  Enable device codes in ChatGPT security settings or workspace permissions.
  After an account switch the old login may still be present. The dialog
  reports **Account change unconfirmed** because `agent.list` cannot
  identify the account.
- **OpenAI API key** bills API usage separately. **Save API key** sends
  `agent.login.api_key` for the caller's default Codex login with
  `replace: true` only after confirmation. The server passes the key on
  private standard input and checks that Codex saved it. OpenAI checks it
  on use. Anyone with access to that home can read the key. Active shares
  or sessions using the login can block the save. The saved login works in
  Standard, Enhanced and Background. In Background sessions running
  `codex exec`, `CODEX_API_KEY` overrides the saved login. An adapter may
  ignore that variable. Verify the saved key with a request that uses it.

Only shipped Codex with `api_key_login` in `agent.list` offers key entry
and **Switch account** in the agent row with **Default mode**.
The dialog reads `agent.list` on open and again on **Start device sign-in**
or **Save API key**.
A healthy existing login requires `agent.login.check` each time.
If the server lacks that check or accepts only Claude Code, ask an admin
to update the Cloudfield server before replacing a Codex login.
First-time device sign-in still works. Signed-out recovery skips the
session check so a waiting session can resume. The server checks key saves.
If the login files are in use, end those sessions. Include sessions
using your home on another account.

If the login or sign-in options change before submission, the dialog
stops and explains why. Review the options, enter the key again if
needed and confirm any replacement.

The masked field requires a secure context and a gateway that serves
`agent.login.api_key`. **Save API key** stays disabled until the field has
a value and any replacement is confirmed. For `cloudfield gui` the dialog
matches the displayed member and link against `server.info` and
`link.status` before entry and submission. It sends the opening
`link_key` as `gateway_link`. If the dialog cannot match the server and
account to the opening details, reload Cloudfield and check both before
signing in. Submission, changing methods and closing clear the field.
Key errors use fixed messages.

Where a gateway cannot start the selected method, run
`cloudfield agent login codex` on your computer for ChatGPT. On a server
that supports key sign-in, use `cloudfield agent login codex --with-api-key`,
adding `--replace` to replace an existing login.

**Private Codex sign-in.** **Add a private Codex login** explains who can
choose the login before asking for a name. `named-codex-sign-in.tsx`
checks the name before offering device sign-in or a key. Replacement
requires confirmation and keeps the method.
ChatGPT sends `agent.login.add` with `name` to add or
`replace` set to the existing ID, omitting `shared` and `console`. The
returned `login_id` opens the dedicated terminal and identifies the
`agent.login.result` and `agent.login.cancel` calls. A listed `sign_in`
offers **Return to the sign-in** and **Cancel sign-in**. Returning after
completion reads the retained result by the original ID. A failed list
refresh leaves the attached terminal and cancellation available.

Keys use the same masked field and link checks as the default. On entry
and submission the dialog checks the server feature, member and agent.
It reads the list again before sending `agent.login.api_key` with either
`name` or both `login_id` and `replace: true`. A stale connection or changed
target stops submission. Once the request is sent, the dialog stays open
until the save answers. A named save must return a matching login record.

**Other shipped agents.** The default sign-in step and setup show the
agent's native sign-in and its named environment alternative from
[Per-agent setup](../docs/harnesses.md#per-agent-setup). Anyone who can start or
message a session in a workspace can read its workspace secrets.

When `agent.list` gives the agent a `console_login_command` (Claude Code on a
current server), every path but one asks **Sign in with** before anything
runs; **Sign in again** of an added login of known kind runs that kind
(below):
`SignInKindChoice` (`components/agents/sign-in-parts.tsx`), a radio group of
two options, "Claude subscription" ("Pro, Max, Ultra, Team or Enterprise,
signed in at claude.ai") and "Anthropic Console" ("API usage billing"), on the Name step of
`add`, and, for a default login, on a step of its own before the terminal
opens. While `agent.login.add` is pending the options are disabled. Each option is a bordered card with a radio dot; the checked one has
the accent border and dot over a faint accent fill (`bg-accent-soft`). "Anthropic Console" adds a line on what Claude
Code may ask next (`ConsoleDetail`), starting "If Claude Code asks how to
sign in": "Sign in with your Console account" creates no API key, and a
sign-in that saves one adds nothing for an added login, replaces nothing
when it signs an added login in again, and for the default login keeps it in
Claude Code's configuration, billed per use. The
default login's dialog shows "Reading your logins…" with **Start sign-in**
disabled until `agent.login.list` answers, then starts at "Anthropic Console"
when the default login's `kind` is `console` or `api_key`, else at "Claude
subscription". A failed read shows its error verbatim under "Your logins
were not read" with **Retry**, and neither option checked: **Start
sign-in** waits for a pick or a read. **Start sign-in** fixes the command,
so a later read changes neither the choice nor what the terminal types.
**Sign in again** of an added login of kind `subscription` or `console`
asks nothing and says, in body text, "Signs in with Anthropic Console, as
this login does; to sign in with a Claude subscription, add a new login."
(the two kinds swapped for a subscription login), since the server refuses
a sign-in again of another kind, with `ConsoleDetail` under it in the muted
helper style for a Console login; one of an unknown kind keeps
the choice. A Console login on a server whose `agent.list` gives no
`console_login_command`, as an older server served by a newer `cloudfield
gui` does, is not signed in again: the dialog says the server cannot run an
Anthropic Console sign-in and must be updated, with **Close**. The
choice sends `console: true` to `agent.login.add`, or makes the default login
type `console_login_command`. **Start again** and **Return to the sign-in**
keep the kind the sign-in ran as; a listed sign-in without `console` ran as
a subscription. **Return to the sign-in** on the Agents row passes the
listed sign-in's name, `replaces` and `console` into the dialog's target, so
a sign-in that ends before the dialog reads the list still offers **Start
again** as the same Sign in again or add, of the same kind. Until `agent.list` answers, the `add` and `again` dialog
shows "Reading your agents…", and its failure verbatim under "Your agents
were not read" with **Retry**: only an answer without a
`console_login_command` asks nothing, sends nothing, and drops "or Anthropic
Console account" from the Name step's description.

Until `agent.login.list` answers, **Start sign-in** and **Use for shares**
are disabled; a failed read, a later one too, shows the error verbatim
with **Retry** and **Cancel**. A refused **Start sign-in** shows the
server's words verbatim whatever else the step shows.

**Name** checks the name as it is typed against the server's rule
(`lib/login-name.ts`, matching `domain.ValidateLoginName`, and not a name the
member has), showing the rule under the field and the server's words in its
place once the name breaks it, the field bordered in the failed colour.
**Use for shares** starts from `share_new` in `agent.login.list` and says
"Sessions of the teammates you share your account with (<names from
`account.list`>) can run on this login too.", the words its row and Done
use; with nobody it is disabled, saying "Your account is not shared with
anyone, so this has no effect until you share it.", and its value is still
sent. **Start sign-in** calls `agent.login.add` with `shared`. A server
without the `logins-share-choice` feature adds a subscription login shared
whatever it is sent: there the switch shows on and disabled, saying "This
server always adds a subscription login for shares; turn sharing off on the
last step.", and no `shared` is sent. A server without
`logins-per-use-unshared` adds every login shared, a Console one too: there
it says "This server adds every login, a Console one too, on for shares,
and a teammate's session on a Console login is charged per use; turn
sharing off on the last step." A line says Automatic is on and what it
does.

**Sign in** runs the sign-in on `/ws/terminal?agent_login=<id>` in
`SignInTerminal` (`components/assistant/sign-in.tsx`), its terminal always
shown, under "Runs `<command>` in a sandbox of its own." naming the command
the sign-in runs, from `sign_in.console` when it is returned to. Above it, the link the terminal printed, when it is an https page on
the vendor's hosts, with **Open sign-in page** and **Copy link**, and a
**Paste code** field that types the code and Enter into the terminal and
clears itself; the code stays in that field's state alone. Until the
sign-in prints something, a spinner says "Starting the sign-in…" and the
field is disabled. Once a code is sent, the panel keeps its height and
shows "Finishing the sign-in…" with **Send another code**, and the footer
drops the countdown and disables **Cancel sign-in** until the outcome. While
the field has focus, a touch screen's terminal key
bar is hidden, and a terminal made shorter, as by a keyboard, keeps its
last rows in view. A device code is
read in the terminal, never picked out of its words. The terminal opens only
the links the button would; any other prints "Not opened, as it is not a
<vendor> sign-in page:" and the link as text. For an agent whose sign-in
hosts Cloudfield does not know, every link prints "Not opened: Cloudfield
opens only the sign-in pages it knows, and it knows none for <agent>. Copy
the link from the terminal:" and the link. A link printed before the
dialog attached arrives in the replayed screen, which drops terminal link
targets: it is read from the drawn rows, joining the rows the terminal
wrapped, and one ending at the right edge is left to the terminal, as the
agent may have broken it across lines. From 768px the terminal starts at 12
rows and grows with what it printed. The footer reads "Close keeps it
running. If you do not finish, it stops in about <n> minutes and adds
nothing.", <n>
from `sign_in.ends_at` and updated as it passes. **Cancel sign-in** calls
`agent.login.cancel` and shows a refusal verbatim; **Close** leaves the
sign-in running. The dialog waits on `agent.login.result`, waiting again on
an answer the server did not give, such as a proxy's 502 or 504 without a
protocol error code.

**Done** shows the login's kind and plan, email and organisation, its place
("Added second in your Claude Code login order") and its live **Automatic** and **Use
for shares** switches, the same calls as on its row; a login billed per use
says why it is off for shares. A sign-in that added nothing shows the
server's words verbatim at once. **Start again** waits for an
`agent.login.list` read made after the sign-in ended; a failed read shows
its error verbatim under the refusal, which then carries the heading
"Sign-in result", with **Read logins again** instead.
A guide the server names in its words (`docs/<file>.md#<anchor>`) is a link
to that guide on GitHub (`ui/server-text.tsx`).

A running sign-in comes from `sign_in` in `agent.login.list`, so a reload or
another device finds it: the Claude Code row and every dialog entry show
"Sign-in for <name> is still running", the same "If you do not finish" line,
**Return to the sign-in** and **Cancel sign-in**. While the page shows a
filled Sign in or Return to the sign-in, it holds the header primary, so the
phone tab bar's **New** is drawn unfilled. The page and the dialog's card
wait on its result and read the list again when it ends, so one finished
or cancelled on another device disappears; the dialog drops its card on
the result itself, before that read; the page reads it again when
the dialog closes. **Return to the sign-in** takes the listed sign-in as
it is: an add ends as "Added", one with `sign_in.replaces` as "Signed in
again", and **Start again** repeats that same kind. **Sign in again** of an
added login sends `replace` with the login's id; a running sign-in whose
`sign_in.replaces` names a login is one too, so returning to it from Agents
titles it "Sign in to <name> again" and the card "Sign-in again for
<name>". It ends as "Signed in again: <name>", the login kept in its place,
or as "Not signed in again: <name>" with the server's words. **Sign in
again** of a login the list no longer has, as one removed on another
device, says "Login <name> is no longer in your logins." with **Close**.

When `agent.login.list` carries `added_refused`, the server starts no
added login of this agent (on a server whose `--agent-definitions` entry
gives `claude` its own executable, for one): **Add named login** and each added login's **Sign in again** show
disabled, and one line under **Add named login**, "Added logins cannot run on
this server:" and the reason verbatim, describes them all
(`aria-describedby`). The dialog opened in add or again mode shows the
title "Added logins cannot run on this server", the reason verbatim and
**Close**, with no steps, and a sign-in that ended refused offers no
**Start again**. The default login's
**Sign in** stays. **Start again** of a **Sign in again** shows only while
that read still lists the login.

For a default login through the terminal, the agent's
`login_command`, or `console_login_command` when "Anthropic Console" is
chosen, runs in a fresh Environment terminal tab
(`login-<agent>-<6 characters>`) as `<command>; exit`, so nothing typed
after the agent exits reaches a shell. The description above names the
command before start. For Claude Code, opening with `switching` first calls `agent.login.check`:
"Checking the sessions on your default login…", then the refusal verbatim
with **Retry** and **Cancel**, or the choice. Only Claude Code accepts
method not found from an older server. **Start sign-in** checks again, showing a refusal the same
way, and types the command only once the check passes; **Start again**
checks again too. **Start again** after a failed sign-in returns to the choice. **Paste code** shows for Claude Code
only. **Cancel sign-in** is enabled once the terminal attached, as the
command is typed at the attach; it sends Ctrl-C, then `exit` two seconds
later if the tab is still open. When the tab exits the dialog reads `agent.list` again and
shows the login it found, or why the agent is still signed out. For
Claude Code, **Done** shows the default login's facts and switches only
from the `agent.login.list` read after the exit: "Reading your logins…"
until it lands, and a failed read verbatim with **Retry**. When the kind
read back is not the one chosen (a subscription after "Anthropic Console",
or a Console profile or API key after "Claude subscription"), the callout
turns needs-you, its heading shows the kind and plan without the email or
organization (those come from Claude Code's configuration, which the new
sign-in may have written), and an alert says what Cloudfield found in which file
(`~/.claude/.credentials.json`, `~/.config/anthropic/credentials/<profile>.json`,
`primaryApiKey`), then what Anthropic documents Claude Code uses;
for a subscription read after the Console it also says Cloudfield cannot
tell which of a subscription and a saved API key Claude Code uses. After a
switch, a default login read back with the kind it had in the list at
**Start sign-in**, and the same organization id and email, at least one of them recorded, turns the callout needs-you with
"Your default login did not change: …", after the kind alert when the kind
is not the one chosen, and puts **Start again** beside
**Done**, since the terminal's exit carries no result. A default
Console or API-key login's **Use for shares** says "A share cannot use this
kind of login.", as on its row. A dropped
connection leaves the tab running and says so.

**Signed-out logins.** `SignedOutAlert` (`components/shell/signed-out-alert.tsx`),
mounted by `AppShell` under `StaleBanner`, shows while any installed agent in
the member's own `agent.list` has `login_problem`: a needs-you band with one
line per agent, "Claude Code is signed out" when the login file cannot sign
it in (`login_blocks_launch`) or "Claude Code's sign-in was refused" when an
agent refused, then the problem verbatim, **Sign in again** and a dismiss
button at the right. **Sign in again** opens the sign-in dialog in place on
that agent's default login; with several agents signed out there is one per
agent, at the end of its line (under it on narrow screens), named and hinted
"Sign in to <agent> again", and where the gateway serves no terminal
socket there is none. On narrow screens each agent's label and problem stack;
the actions stay beside them. Dismissal hides the alert for the current app
launch; it appears again next launch. Otherwise it leaves out what already
sits beside its own sign-in action: everything on the Agents page, and, in
the Chat view of a session on the member's own account and default login whose reason is a
refused turn or open, that session's agent. If not dismissed, it goes when a
read no longer reports the problem. `agent.list`
has no event, so it reads again every 60 seconds while the page is visible,
on window focus, and when one of the member's runs gets a new
`enhanced turn failed: ` or `enhanced session failed: ` reason.

The **Agent settings** section lists **GitHub** and the other available controls.
On the Agents page, **Git identity** appears when the gateway serves
`member.git`. It explains that agents commit with the name and email in
the member's Profile and opens it with **Set it in Profile**.
**Agent config files** requires both `config.roots` and `config.import`.
It gives the member a prompt for an agent on their computer to upload
its configuration.

**Set up** opens `agent-setup.tsx`, three numbered steps: **Choose how sessions
show it**, **Install and log in** and **Check**. The first is
`mode-comparison.tsx`: a `radiogroup` of two cards (`ModeOverview` draws the
same cards as a static list, Enhanced first, with agent-neutral notes), side by side
when its container is at least 640px wide and stacked below, each with a mock
at least 160px tall above its description, trade-off and note. The mocks
draw one canned item log (`mock-moment.ts`, `SessionItem` shapes): the
Standard card as a terminal still, the Enhanced card through `session-mock.tsx`
as messages and tool lines. Neither shows a permission prompt, since both
modes run with full permissions by default. Both are spans with `aria-hidden`, static, so they can sit inside
the radio's button; the description and
trade-off are its `aria-describedby`. Below the cards a `dl` gives the
per-agent lines from `agent-copy.ts`: support, setup, switching (from
`switchable`, otherwise "Chosen when the session starts"), fallback, and billing
for Claude Code. An agent whose `enhanced` is not `native` or `adapter` gets
the Enhanced card disabled with the reason as its note; otherwise the note
is `permissionNote` from `agent-copy.ts`, which says per shipped agent how it
runs without asking and whether a session mode can ask. The selection starts
on the remembered default, else Enhanced when `enhanced_default` is set,
else `default_mode`. Setup reads the saved launch choices itself, and a read
that lands late moves the selection until the member picks a mode. **Done**
saves the picked mode. With none picked it keeps the remembered mode,
Background included, or saves the shown one when none is remembered; while the
read is pending or has failed it saves nothing.

For an agent with `enhanced_default` and Enhanced support (`suggestsEnhanced`),
the Enhanced card comes first with the tag **Recommended**, and a line above
the cards says Enhanced is needed for full functionality. While Standard is
selected, a warning callout under the cards lists what it lacks
(`standardLosses` in `agent-copy.ts`; the cost line is for Claude Code only),
and its **Use Enhanced** selects Enhanced and moves the focus to that card.
Other agents get Standard first and none of these. For every agent the
Standard card's trade-off says that Chat shows none of the agent's messages,
tool calls or diffs, since on a phone the callout is below the fold.

**Install and log in** calls `agent.install` with `enhanced` set when Enhanced
is chosen and shows the answer: the log tail in an **Install output**
disclosure, open when `error` is set, and **Install failed** with the error.
While **Install** or **Done** is filled, the phone’s **New** tab stays plain.
Once Codex is installed, **Codex sign-in** replaces the step heading.
**ChatGPT device code** and **OpenAI API key**
open the same sign-in sheet with the chosen method selected. Setup mounts
the sheet locally so it also works in onboarding without `AppShell`.
Closing it refreshes **Check**. A gateway without a terminal can still
serve the key method. Even a gateway that only lists agents offers setup
for installed shipped agents so the CLI instructions stay reachable.

An installed shipped Claude Code with a `login_command`, on a gateway with a
terminal socket, gets **Sign in to Claude Code** first: the same local sheet
runs `DefaultSignIn`, as a signed-in default login's switch when one is
found. When the sheet closes, setup checks. If the agent could not run when
the sheet opened and now can, setup finishes at once (`signedIn` in
`agent-setup.tsx`); otherwise it stays, with **Check** or **Done**.
The manual steps below sit in **Use the terminal instead**.

For other agents setup mounts an Environment dock. Claude Code offers
**Claude subscription** or **Anthropic Console** when both commands are
available. The login or install command appears above the dock.
Use **Copy login command** or
**Copy install command**, paste at a shell prompt, review the command, then
press Enter. Resize the dock by dragging its visible top grip or using the expand/shrink button;
both stop at the space available to the dock. A gateway without a terminal
socket prints the `cloudfield terminal` commands.
**Check** re-reads `agent.list` and lists
**Installed**, **Enhanced installed** and **Login found** or **No login
found**, or **Signed out:** or **Sign-in refused:** with `login_problem` when
the server reports one;
the copy never says "signed in", because the probe checks for a
file. **Done** appears once the agent is installed with no missing login and
calls `rememberLaunch` with the chosen mode, which seeds **New session** and
First session. Setup does not save the Environment image: the install lands in
the member's home directory, which every container mounts.

**GitHub (member-scoped terminal setup).** `github-connect.tsx` remains the
Agents page's native setup and the collaborator onboarding path. Administrator
onboarding instead uses the shared browser connection described under
[Manage workspaces](#manage-workspaces), including a persisted status check on
the Agent step so Repository-step authorization need not be repeated.
The terminal setup's closed `<section aria-label="Connect GitHub">` says what a connection
buys - sessions push branches and open pull requests as the member, and commits
are signed with a key kept in their home directory - and **Connect GitHub**
opens the sub-screen. The sub-screen mounts the same `TerminalDock` the
setup screen uses and calls `github.probe` once that dock reports a running
container: the probe runs `gh --version` inside it and refuses when there
is nothing to run it in. Until then the screen says it is waiting for that
terminal to start, and once it has one, that it is checking it for gh;
through both it shows no login command and types nothing. **I've logged
in** stays live there on purpose: `github.connect` makes the same check
itself, so it is the way out of a probe that never settles.

Once the probe answers with a gh that can do the login, `initialLine`
becomes `typedLoginCommand` from `src/lib/github.ts`: `gh auth login
--hostname github.com --git-protocol https --web --scopes
admin:ssh_signing_key`, prefixed with Ctrl-U. The member can have typed at
the prompt while the check was out, so the line clears it rather than
landing on top of it. Ctrl-U kills backward from the cursor, so anything to
its right survives and is appended to the login command; Ctrl-K would cover
that, but the terminal falls back to `/bin/sh` on an image without bash and
dash passes Ctrl-K through as input, which breaks the command. The byte is
raw input either way, so a member sitting in an editor or a pager gets it as
one. The screen echoes the command itself, without the prefix, in a code
block for anyone who would rather type it, and says what that login looks
like from inside a container: gh asks the member to press Enter to open a
browser and then reports that it could not open one, so the member presses
Enter, ignores the failure and opens the printed URL with the one-time code.

A probe reporting no gh, a gh that would not run, or one too old for the
login check replaces the login command and its explanation - not the dock,
which is where the remedy is carried out. In their place comes the screen's
own sentence about the gh the probe found, then the server's commands as
`CopyableCommand`s - the admin one when there is one, then the member's -
and gh's own answer in the same monospace pane refusals use; no login
command is offered at all, and **I've logged in** is disabled, because
connecting would only collect the matching refusal.

There are three shapes. A gh the member installed into their own home
directory - which the probe reports as `path`, and which comes first on PATH
and survives every image - is named as the file it is, with no image command
at all. A member on their own saved image is offered the install-and-save that
keeps it first, and told that `cloudfield env reset` removes it. A member on the
server's standard image is told an admin runs the command, or just to reopen
the terminal when the image has already moved without them. Every remedy the
copy names is reachable from the dock right below: **Save environment**,
**Stop…**, or **Reset to standard…** in **Environment actions**.
**Check again** re-runs the probe, because none of those three restarts the
container by itself.

A probe that fails, or a dock that never got a terminal at all, puts the
login command back - shown, not typed, and said to be untyped - because a
member whose gh is fine must not be stopped by a check that could not run.
A dock that has a terminal and merely refused a write is not that, and does
not release it. A failed probe renders its own error above **Check again**;
a dock that could not open reports in its own pane, and gets no button,
because a second probe cannot run without a container and the attach is
already retrying.

**I've logged in** calls `github.connect`, which does the non-interactive
rest on the server; success names the account and the signing key's
fingerprint, and **Close** returns to the page, whose **GitHub** disclosure
then opens on "Connected in this session as `<login>`" - the connection is
React state that a reload loses. Server refusals - most often `github: not
logged in to github.com in the environment terminal; run cloudfield github
connect` - render verbatim in the same
monospace pane the Repository step gives git's output, because gh's answer
runs to several lines, and leave the screen open to retry.

Where the gateway serves no terminal socket the screen gives the CLI path
and nothing else: `cloudfield terminal`, the same `gh auth login`, then `cloudfield
github connect`. There is no **I've logged in** button there - with no
terminal to log in through, the whole flow is the CLI's. The login command
itself lives in `src/lib/github.ts`, so the screen and the Playwright spec
assert one string.

### Agent config files

`src/components/agents/config-prompt.tsx` fills the **Agent config files**
disclosure on Agents and in onboarding's Agent step whenever `config.roots`
and `config.import` are advertised, on both gateways, without a workspace.
There is no separate route: typing "config files" in the command palette
finds **Agents**, through the `keywords` its entry in `src/lib/surfaces.ts`
carries.

The browser reads and uploads nothing. The section gives the member a prompt
to paste into a coding agent on the computer that has their configuration;
that agent picks the files, asks the member, and uploads them with
`cloudfield config ls` and `cloudfield config push`, so that computer needs the
`cloudfield` CLI linked to this server. The two sentences above the prompt say so and link
the quickstart's install and link steps.

The prompt is `configPrompt` in `src/lib/config-prompt.ts`, a plain module
so the Playwright spec can import it; the user docs print the same text byte
for byte. It shows in a read-only, focusable monospace block that keeps its
line breaks, wraps long lines and scrolls past 18rem. **Copy prompt** goes
through `copyText` (`src/lib/clipboard.ts`): it toasts **Copied**, or, when
the clipboard refuses, selects the whole prompt and toasts **Selected. Press
Ctrl+C to copy.** **Open remote files** navigates to the `files` route with
`home: 'open'`, which picks [My files](#my-files), where the uploads are. Agent
logins are separate. See
[Agent configuration](../docs/harnesses.md#agent-configuration-import-and-files) for
the user workflow and [the
protocol](../docs/local-gateway.md#files-and-member-configuration) for the
`config.*` methods.

## Environment

`src/routes/environment/` is the member's **Environment**: a shell into their
own long-lived sandbox, where they install tools, log in to agents and save
the result as the image new sessions start from
([environment-home.md](../docs/environment-home.md)). It is reached through the
header's **Environment** button (or **More navigation → Environment**) or
`g e`, and only when the gateway advertises the `terminal` WebSocket.

The view mounts `TerminalDock` (`terminal-dock.tsx`) with
`containment="fill"`, so the dock fills the view with no resize handle and no
collapse control. While the status is read the pane shows a spinner and
"Checking environment…"; a failed read is a `FailureCallout` (with **Retry**
before the container exists). Before the container exists the view says
"Your environment starts on first open" with **Open**. On desktop the dock hands
its actions to the view's header (`header` prop): **Save environment** is the
header's only filled button while the container runs, **Environment
actions** (`…`) holds the rest, and the save hint **Installs here reach
agents after you save.** is the header's second line while nothing is saved.
On a phone the top bar already names the view, so the actions sit at the end
of the tab row. The tab strip is 32px, 44px on a touch screen, and holds up
to six tabs; **Add terminal tab** opens another. Before the first open there
is no **Add terminal tab**, and no strip at all when it would be empty; the
empty state's **Open** starts the environment.

**Environment actions** holds capability-gated **Forward port**, **Stop
environment…** and **Reset to standard…**. Stopping the container and
discarding the saved image are separate decisions with separate
confirmations: Stop confirms with a plain primary button and says the saved
image is kept. Reset appears only when there is a `saved_image` to throw
away, confirms with the image's own name ("Reset to the standard image?") and
carries the only destructive button either dialog has; that confirmation
names the container only while there is one to stop, because Reset outlives
it. Stopping carries the rest of the status forward, so Reset stays on offer
with the environment stopped. Closing a dialog opened from the menu returns
focus to its trigger, or to **Open** if stopping or resetting removed the
menu.

From the moment a tab opens until its attach is acked, a spinner covers the
terminal. The words follow what the dock knows: a terminal it has not seen
running is **Starting your environment**, the wait its sandbox's
start accounts for; a second tab, a tab switch or an expanded dock
is **Connecting to your environment**. A refused or failed start replaces the
terminal with the gateway's own error and **Retry**.

The same dock mounts inline, collapsible and resizable, on the Agents setup
screen and the GitHub connect screen, with its actions in its own tab row.
There it has a persisted height (`UiSlice.terminalDockHeight`) and, on a fine
pointer, a resizer; under `coarse` the separator is not rendered and a header
control toggles between half of the room it has and all of it.
`TerminalDock` mounted with `openOnMount` expands itself once, because those
screens type into it.

The environment dock's state and socket registry live in
`src/store/env-terminal.ts` (session shells use `src/store/terminal.ts`). The
live attachment objects stay outside persisted Zustand state, but a dock
socket can outlive the component that last displayed it. When a new xterm
host adopts one, the dock calls `Attachment.rebind()` with fresh callbacks.
`rebind(next)` is a host-replacement boundary: it cancels any old replay
parser or drain with an explicit cancellation signal, drops the old socket,
updates the handlers, and starts one fresh full replay after cancellation.
Docks must not separately call `reopen()` after `rebind()`. Host
subscriptions are removed on cleanup, while closing a tab or an exited shell
unregisters its socket, so route changes and tab remounts cannot deliver late
output, resizes, or image actions to a disposed host.

The same stop confirmation (`StopEnvironmentDialog`) backs the Members
page's notice after a member's first account share: containers started
before that share lack the in-place mount of Claude Code's login file
([security.md](../docs/security.md#account-sharing)), so when the store's
`envTerminal.status`, re-read with `terminal.status` at the share, says the
container is running, or that re-read fails, the roster says so and offers
**Stop environment**. The advice follows the first share the
server answered while no other grant was saved; a later share shows
nothing, because the page cannot tell whether the container predates the
first one.

## Members, devices and Profile

`src/routes/members/` is one page, **Members**. Its top row is the muted
member count ("5 members") and, for an admin on a server that serves
`member.invitation.create`, the primary **Invite member**. Below come
**Waiting for a GitHub account** with its count, the members a tailnet
login left pending in a release that let one join; a super admin's notice
of members who can't sign in; the people list under **Members** with its
count; and **Invitations** with its count. The pending and invitation
sections show only when they have rows. A team
of one (no other member, none pending, no open invitation) sees its own
row, then the empty state **Invite your team**, "Teammates sign in with
GitHub. Invite them by their GitHub username.", with the same button.

Each **Waiting for a GitHub account** row reads "Tailscale login
gus@example.test · not a member yet · joins as Collaborator": the member's
tailnet login, then the role they join as. A super admin sees the Needs you
mark before the name, **Decline** and **Attach GitHub account**, the same dialog
as the can't-sign-in notice below. Here it ends "When <name> opens it, they
join as <role>.": opening the link its command prints admits the member.
Anyone else reads "Waiting for a super admin". **Decline** asks first, then
removes the member with `member.remove`; their tailnet login then signs
nobody in.

The people list shows each member on a row: avatar, name, then one line
with their GitHub login (`@login`), the role as text when the viewer
cannot change it, how many workspaces they reach when the row has no
workspaces button (for a super admin, from `workspace.access.list` of
every workspace; a super admin member reaches **every workspace**), last
seen (**Online**, "seen 3 days ago" or **Offline**), "shares their agent
logins with you" when they do, and **N devices**, which opens the
member's [signed-in devices](#signed-in-devices) directly under that
line. Signing out a device there moves focus to the member's row; once
none is left, the button and the panel go. The line wraps where it runs out of room, a
login longer than the line ends in an ellipsis, and a line never starts
or ends with a separator dot. A member who can't sign in (below) shows
**Can't sign in** in place of last seen, which moves focus to their
**Attach GitHub account**. The login and devices come from
`member.identity.list`, asked only for the members the server lets the
viewer read: every member for a super admin, the members below admin for
an admin, and the viewer alone otherwise. They, the member list and the
invitations are read again whenever the devices are: on a
`member.device` event, which accepting an invitation publishes, or a
wake. A failed read shows the server's error in a callout naming the
members; a refusal, from a role changed since the list was read, is
dropped. The row's controls sit on it in fixed columns, 28px tall but
for the 16px switch: **Can use my agent logins**, a switch that lets
that member launch on the viewer's agent account (`account.share`,
`account.revoke`); the role select (super admins; giving up your own
super admin role asks first); the workspaces button; and the trash
button that removes the member (super admins). On a phone the controls
go under the name, the switch on its own line. What sharing hands over,
and the omp warning, sit behind **What sharing your agent logins
allows** above the list.

The workspaces button, for an admin on a server that scopes workspaces,
reads how many workspaces the member reaches (or **Workspaces** when the
viewer cannot count them all) and opens **<name>'s workspaces**: a
checklist of the workspaces the viewer administers, with **Select all**;
checking grants and unchecking revokes at once and shows the server's
error verbatim. A workspace the member owns is checked and locked. It is
not offered for a super admin, the viewer, or, to an admin who is not a
super admin, another admin. Over six workspaces, this checklist and the
invite form's get a search field, where Enter does nothing, and **Select
all matching** acts on the matches.

**Remove** asks first: "<name> loses access at once. Their sessions and
schedules must be deleted, and their workspaces handed to someone else,
first." A refusal stays in the dialog word for word. An `in use` refusal
(sessions or schedules) or an owned-workspaces refusal, which retrying
cannot change, retitles the dialog "<name> can't be removed yet", repeats
that sentence, and leaves **Close** and **Show <name>'s sessions**, which
sets the session list's owner filter to that member and opens it. A
refusal belongs to the member it was about: one that arrives after its
dialog closed never shows on another member's.

A super admin sees **<name> can't sign in**, or **N members can't sign
in**, above the people list for the members with no GitHub account among
their sign-ins, unless they have a tailnet login and the server signs people
in by it (`server.info` carries `tailnet_identity_auth`). With tailnet
sign-in off, a member whose only sign-in is a tailnet login is listed. Each
has **Attach GitHub account**: for the viewer's own member it opens **Link a GitHub account** (below); for
another member, a field for their GitHub username and the command
`cloudfield member link --github <login> --member <member-id>` to run in a
terminal where cloudfield is linked to this server
([teams.md](../docs/teams.md#link-or-merge-sign-ins)), on one line that scrolls
sideways when it is longer than the dialog. The dialog ends "When <name>
opens it, they can sign in again.".

**Invitations** lists the open invitations: `@login` or the email, the role
(or **Links to <member>** for a link made in Profile), the workspaces it
grants, who invited (`invited by you` for your own), and `expires in N
days`. Every row but a Profile link offers **Copy link**. The server
returns a join link only once, so an invitation this tab created keeps its
link in memory and the button copies it; on any other row its hint says
"Makes a new link; the old one stops working.", and it invites the same
account with the same role and workspaces, shows the new link in the
result, and then revokes the old invitation. Closing that result moves
focus to the new row's **Copy link**, or to the **Invitations** heading
when that row is gone. When the server refuses that
invitation, the form shows the refusal under **Couldn't create the
invite**, and **Copy a new link** under the field sends it again and still
revokes the old one. Every row has **Revoke**. An
email invitation an earlier version stored for another provider shows that
provider, such as `dana@example.com on google`.

**Invite member** opens one form. **GitHub username** sits behind an `@`
and keeps only the login of a typed `@login` or a pasted `github.com/<login>`
profile link; the link **Invite by email instead** swaps it for the email
of their GitHub account and moves focus there. A value that cannot be a
GitHub login (a character other than a letter, digit, `-` or `_`, or a
leading `-` or `_`) says so under the field on **Create invite**, without
sending it; the server judges the rest. A login or email that already has
an open invitation says "@login already has an invitation." under the
field, with **Copy a new link**, which does what that row's **Copy link**
does; **Create invite** stays off, so no second invitation is made.
**Role** is a radio list of the roles the inviter may grant, each with one
line: Viewer "Can watch sessions.", Collaborator "Can launch and steer
sessions.", Admin "Can create workspaces and manage the ones they own."
and, from a super admin, Super admin "Can manage every workspace, member
and server setting.". **Workspaces** is a checklist of the workspaces the
inviter administers with **Select all**.
An admin who is not a super admin may invite only a viewer or a collaborator
and must tick a workspace, which the line under the label says; a super
admin may tick none ("Leave all unchecked to choose later."; for a
collaborator with none ticked, "No workspaces selected. They can join, but
they need access to a workspace to start a session. You can grant access
later."), and a super
admin invitee takes none. A refusal shows above **Create invite** under
**Couldn't create the invite**, with the server's text unchanged. The
answer turns
the dialog into its result: "@login is invited", the role and workspaces it
grants, "Tell @login to sign in to Cloudfield with GitHub and select Join. Or
send them this link: it opens this server directly, with no ID to check.",
the link in a read-only field with a secondary **Copy link**, when the
invitation expires, that it stays under **Invitations** until they join,
**Invite another**, which keeps the role and workspaces, and **Done**, the
primary button. Nothing notifies the invitee, so the admin tells them. Revoking
an invitation that adds a member confirms that the person "can no longer join
this server"; revoking a link to an existing member, that they "can no longer
sign in as <member> with this link". On a phone the form's
**Cancel** and **Create invite** stay pinned to the bottom of the sheet.
When `server.edge` shows no edge URL,
or an edge that has not recorded the server (no owner and not claimed), the
dialog says what to do instead of showing the form: the commands that turn
GitHub sign-in on, each shown in full, wrapped, with a copy button, or
connecting a GitHub account in **Settings › Remote
access**, which **Open Remote access** opens for a super admin.

**Manage workspaces** shows each workspace's owner. Where the caller's `role`
in `workspace.list` is `admin`, a row's **Access** button, or **Access…** under
**Team** on the workspace's settings page, opens the owner, a search field and
a scrolling list of every other member, each with a checkbox; ticking grants
and unticking revokes at once, showing the server's error verbatim. Super
admins are ticked and locked, since they reach every workspace, and an admin
who is not a super admin cannot tick or untick another admin. Super admins
also get **Change owner…** on the owner's line. A grant,
revoke, `workspace.access` event or `member.access` event reloads the workspace
list. `member.access` (workspace id `server`) goes only to the member whose
access changed, so a member who just lost a workspace still gets it. Server-wide
controls (server update, session limits, Docker inside sessions, remote access)
show to super admins; the dashboard hides what the caller cannot use and the
server refuses it regardless.

A role change and a confirmed **Revoke** follow [Actions](#actions): the
radio moves or the invitation row goes at once. A refusal puts it back and
shows the server's error above the people list or the invitations. At the deadline the change is put
back with "The server did not answer in 5 seconds." and **Retry**, which
resends the same call, unless a server record for that member arrived
meanwhile; your own name and colour in the header then follow that record.
When overlapping changes of one field all fail, the field returns to the
last value the server confirmed. Starting an action clears only that
action's earlier error, such as the same member's role or the same
invitation's revoke. A retried revoke that is refused as not found counts
as revoked, because the first `member.invitation.revoke` landed; a first
revoke refused as not found, such as of an invitation already accepted,
puts the row back and shows the server's error. A late
success applies the change again and clears its error; a late refusal shows
its error even after newer actions, unless a **Retry** of that action was
answered, and an older answer never overwrites a newer one, and writes only
the field that action changed, also across closing and reopening Profile
(`nextMemberOrder` in `store/members.ts`). A `member.list` read keeps the
record of a member changed anywhere since the read was sent, Profile
included; for a member with a change still pending it keeps only the
fields that change touches and takes the rest from the read. This holds
for every `member.list` read, including the read after **Remove**, the reads a `member.changed` event or
an unknown actor triggers, and the reconnect snapshot unless the signed-in
member changed. The `member.invitation.list` read made
when the section mounts keeps rows created or revoked while it was pending,
and rows whose create or revoke is still unanswered, so switching tabs and
back keeps a **Creating…** row and leaves a revoked row out. An answer that arrives
after the signed-in member changed leaves the invitations alone. **Remove**
and giving up your admin role read "Removing…" and "Becoming *role*…", then
"Still waiting for the server…" past the deadline, when the dialog can be
closed and the request goes on.

**Create invite** lists the invitation at once with **Creating…** in
place of its expiry, then swaps in the server's row. The join link comes
only in the server's answer, so the dialog stays open and **Create invite**
reads "Creating…", then "Still waiting for the server…", until
the answer shows the link. `member.invitation.create` takes no idempotency
key, so nothing offers a resend that could create a second invitation. A
refusal, early or late, drops the row and shows the server's error in the
dialog, with what was typed. A failure with no answer, such as `Failed to
fetch`, re-reads `member.invitation.list` once: an invitation the server
holds for that account and role replaces the row, and the error says its
link was lost with the answer, so revoke it and invite again. Otherwise, or
if that read fails too, the row goes and the error warns that the
invitation may have been created, since the create may still be running;
nothing resends it. If that dialog was closed, or you have left Members, a
toast shows the error with **Reopen**, which opens Members with the dialog
as it was, or shows `Invited <account>` with **Show link**, which opens the
dialog on the link. Once the signed-in member changes, that toast is
dismissed, its action does nothing, and a later answer to that invite is
not shown.

### Signed-in devices

A device is one computer whose GitHub account signed in. A member's
signed-in devices (`src/routes/members/devices.tsx`), under their row on
Members and in Profile's **Sign-ins**, are those with status `registered`
or `approved`; a revoked one, and a `pending` one from a server that still
approves each device, are left out. Each shows its label and when it was
last seen (or, never seen, when it signed in), and its account when the
list holds more than one. **Sign out**, which revokes the device, shows on
the member's own devices, on every device but an `approved` one (the device
that claimed the server, or one a person approved under an older release), and,
for a super admin, on every device; it confirms first and
shows every server refusal verbatim.

Personal settings are not on this page. The sidebar footer menu's
**Profile** opens the **Profile** dialog (`src/routes/members/personal.tsx`):
the member's name and role, **Display name** (an input with **Save**, sent
as `member.rename`), **Colour** and **Git identity** (the name and email
the member's agents commit as, saved with `member.git`; the same form
onboarding shows). Agent account sharing lives on **Members**. Profile is the
one place that edits the git identity; Agents links to it.

Display name, colour, and share or revoke follow [Actions](#actions): the
header, roster and avatars take the new name or colour, and the teammate's
row flips, at once; that row's button stays disabled until the server
answers. A refusal restores the earlier value, keeps the typed name in the
field, and shows the server's error under the section. A share or revoke
goes back to the last grant the server confirmed for that teammate, which
a late answer to an earlier press may have changed. At the deadline the
change is put back with "The server did not answer in 5 seconds." and
**Retry**, which resends the same call; each is idempotent by nature. A late
success shows the change again unless a newer one for the same field or
teammate has started, and a late refusal shows its error even after a newer
change saved, unless a **Retry** of that change was answered. A failure that arrives after Profile closed shows as a toast
with the server's error, **Retry** at the deadline, and for the display name
**Reopen**, which opens Profile with the typed name and the error. Once the
signed-in member changes, that toast is dismissed, its **Retry** and
**Reopen** do nothing, and the action's later failures are not shown, so
nothing is resent as the new member.
The `account.list` read made when Profile opens keeps the shown state of a
teammate shared or revoked since it was sent.
A `member.changed` event re-reads `member.list` in every other open
dashboard, and updates the viewer's own name when it is theirs.

**Sign-ins** in Profile (`src/routes/members/sign-ins.tsx`) lists, from
`member.identity.list` (readable by the member or an admin), the member's
tailnet login and GitHub accounts, then their
[signed-in devices](#signed-in-devices), re-read whenever the devices are (a
`member.device` event or a wake), since signing in with a link binds an
account. **Link a GitHub account**
sends `member.identity.link` for the viewer and shows the join link with
the next step: open it on a device signed in as that account, or `aether
link '<link>'`; that sign-in binds the account. **Merge with another member**
opens a dialog with two tabs:

- **Get a merge code** sends `member.merge.start` and shows the code, a
  per-second expiry countdown and `cloudfield member merge <code>`. Proposing
  and cancelling publish no event, so `connect` re-reads
  `member.merge.pending` every 5 seconds while that code is valid or a
  proposal is open, dialog closed or not, and when the tab wakes. Only the
  latest read lands, and a cancel or accept outdates reads already sent;
  a failed read keeps the proposals shown and its error shows on the
  board and in Sign-ins.
- **I have a merge code** sends `member.merge.preview` and shows both
  members side by side (role, sign-ins, devices, sessions, schedules,
  added logins, settings), stacked at phone width. **Keep settings from** has no
  default; choosing a side lists what the other loses: its home, with its
  default logins, archived, and its added logins moving to the survivor,
  off for shares, each under the name it arrives with: "If <survivor>
  already has a login with the same name, the moved login is renamed
  `<name>-2`, or the next free number". The preview does not say that the
  server keeps each moved login's Automatic switch, puts it after the
  survivor's own logins, and cuts a long name to fit 32 characters before
  the suffix ([teams.md](../docs/teams.md#link-or-merge-sign-ins)). A plan from a
  server without logins carries none and the preview says nothing of them.
  Each card lists
  its added logins with what the plan carries for each, name, agent and id;
  the plan has no account or billing for them. The accepting side's card
  lists the same. The confirming checkboxes and **Propose merge** stay in
  view at the dialog's foot while it scrolls. When the roles
  differ the resulting role is stated, and the admin side gets **Keep the
  merged member an admin** only when the plan carries
  `role_with_keep_admin`. **Propose merge** (danger style) stays disabled
  until a side is chosen and **Discard the listed settings** is ticked,
  then sends `member.merge.propose` with the plan's `plan_digest`; the
  answer says the other sign-in must accept. A refused propose shows the
  error and drops the preview, as does editing the code, so only a new
  **Preview** can propose.

A proposal for the viewer to accept (`member.merge.pending` where the viewer
minted the code) shows in Sign-ins, in the code tab, as a Needs you card and
as a row in the sidebar's Needs you; **Review** and the row open Profile at
Sign-ins. Profile is mounted by the app shell (`profileOpen` in
`store/ui.ts`), not the sidebar, so **Review** works with the sidebar
collapsed or the phone's More sheet closed. It lists the proposer's sign-ins,
the settings kept, what is discarded and the resulting role; **Accept and
merge** (danger style) needs the same tick and sends `member.merge.accept`
with the proposal's digest, and **Cancel** sends `member.merge.cancel`. A
refused accept clears the tick and re-reads the proposals, so a `refusal` the
server now reports disables **Accept and merge**. A proposal the server could
not plan shows only its `refusal` and **Cancel**, and the viewer's own open
proposals show with **Cancel**. Every RPC error shows verbatim, as a toast
when it arrives after its dialog or Profile closed, unless the signed-in
member changed. After a merge the record shows in Sign-ins; **Merge history**
lists `member.merge.list` with the discarded settings, custom agent
definitions included, and the archive path.

`member.list`'s `merged_into` is kept as `mergedInto`. `memberName` and
`resolveMember` in `lib/member-name.ts` follow it, so an id history names
(events, sessions, costs, comments, devices) shows the survivor's name
with `(merged)`. A `member.merged` event (workspace id `server`) takes a
fresh snapshot: a merge moves runs and roles without their own events, and
a session absorbed by the merge then shows the survivor, with its role,
without a reload.

## Manage workspaces

`src/routes/workspaces/` lists workspaces as rows, with three row skeletons
while the list loads. A row's name opens the
workspace: it becomes the active one and the board shows. Below the name sit
its base branch and its owner, and beside
it two buttons, never a menu: **Access** (for the workspace's admin) and
**Settings** (the workspace page, for every member). **Current** marks the
active workspace beside its name. **Add
workspace** in the header shows the creation choices above the list; with no
workspace yet they show without it. Open the page from the sidebar, the
workspace switcher or the command palette.

The creation choices are the shared `src/components/workspace-create.tsx`,
the same ones onboarding's Repository step shows:

- **Add GitHub repository** is the primary administrator path, using shared
  `GitHubConnection` (`components/github-connection.tsx`) and
  `GitHubRepositoryDialog` (`routes/admin-dialogs/github-repository-dialog.tsx`).
  Connect displays a one-time code, **Copy code and open GitHub**, a visible
  **Open GitHub** fallback and **Cancel connection**. It completes automatically:
  no terminal or **I've logged in** confirmation is required. Status is read
  from the server on mount, not inferred from a previous React session.
  Connection controls explicitly use `type="button"` so authorization inside
  source settings cannot accidentally save or rebind a mirror.
  The picker labels the account, searches loaded pages and offers **Load more**.
  Private collaborator repositories with read-only access are selectable.
  Selection changes only local form state. Name and branch use the repository's
  actual defaults. A writable selected repository is proposed as the publishing
  destination and shown before import; read-only sources leave it unconfigured.
  **Advanced** lets the admin change the name, branch or destination, including
  choosing **None — do not publish**.
  **Review repository** imports with `auth:"github"` and the list's numeric
  `github_account_id`, then shows the actual observed branch/SHA inline.
  **Use repository** explicitly adopts that generation and the exact displayed
  SHA (`expected_commit`) before reporting success. Generation pins source
  configuration; the SHA pins the reviewed code even if another actor refreshes
  the candidate without changing configuration. A stale review keeps the
  workspace and displays the server error without fetching or accepting the new
  candidate automatically. **Check source status** deliberately loads the latest
  candidate for review; **Use repository** then accepts that reviewed SHA.
  A failed fetch retains the workspace ID: **Retry fetch** refreshes it, never
  creates another workspace. **Source settings** opens the existing source
  dialog locally; closing it returns to this same workspace and reads status
  before another action. Saving a different account/branch requires a fresh
  review. Lost mutation responses are shown as uncertain, not automatically
  retried; use **Check source status**, or inspect Workspaces if creation itself
  was uncertain.
- **Import a remote repository** opens **Import repository**.
  Public sources use credential-free HTTPS. This manual alternative's private
  sources use a server-held, read-only deploy key, installed by an administrator of the upstream
  repository. Generic SSH sources also require independently verified
  `known_hosts` entries. Import retains the new workspace even if fetching
  fails and then opens its repository page; repair the source there rather
  than importing again. **Fetch branch** checks the installed key. Review
  the commit, then choose **Use this commit**. If it changed, **Check status**
  loads the latest candidate for a new review. Reconfiguring rotates the key;
  fetching does not.
- **From a local clone** opens **Create from local clone** on a local
  gateway. Name the workspace and the base branch that exists in the clone;
  the repository page then opens with the clone link started. A hosted
  gateway instead gives the desktop/CLI path; it neither creates an unusable
  local workspace nor pretends to browse the member's filesystem.

Creation and remote source administration require an administrator. A
collaborator can link a clone to an existing workspace; a viewer cannot push
its base.

The GitHub entry is available only to admins with `workspace.import`,
`github.oauth.start` and `github.repositories.list`; local-clone controls retain
their gateway capability gates. Async connection/list/import results are fenced
by client, server identity/connection epoch and member/role. Context changes
discard stale selections/results; unmount or terminal OAuth states stop polling.
An account change between repository pages clears the selection rather than
mixing identities. Server permission checks independently reject forged calls.

**Delete…** asks first and lists what is permanently removed; **Cancel**
leaves the workspace untouched. The server refuses active work, pending
cleanup and configured schedules rather than stopping them. Failures remain
in the dialog verbatim, so the admin can resolve the blocker and retry. See
[workspace deletion](../docs/teams.md#workspaces) for the CLI and cleanup rules.

![Workspace deletion confirmation](media/workspace-delete-confirmation.webp)

![Deletion refused while a schedule remains](media/workspace-delete-refusal.webp)

After deletion, the list and workspace switcher update together.
`workspace.deleted` events reconcile other connected dashboards, including
their selection and any open deleted workspace or run.

### Workspace settings page

The workspace switcher's **Workspace settings** item and a row's **Settings**
button in Manage workspaces open `routes/workspace.tsx`. It is one
workspace in sections: **Repository** (remote source and starting branch,
publish destination, local clone); **Session branch prefix**, shown when the
workspace carries `branch_prefix`, with **Change…** for its admin;
**Environment**, below; and **Team**:
**Access**, naming the owner, with **Access…** for the workspace's admin; the
budget with **Set budget…** (`budget.set`) and who may message others'
sessions with **Change…** (`workspace.settings`), whose dialog also has a
**Questions** switch, shown only when the workspace carries `questions` and
sent only when changed, and a **Session branch prefix** field with an example
name, shown only when it carries `branch_prefix`, sent only when changed; a
refusal that names the session branch prefix shows under the field, which is
marked invalid and focused until the field is edited; and, where the server offers
`workspace.child_limits`, the subsession limit ("8 subsessions busy at once per parent session"). The
admin's **Change…** dialog edits it as **Busy at once**, saving with
`workspace.child_limits`. Last, for the workspace's admin, **Danger zone**
holds **Delete…** (`workspace.delete`), which confirms, then lands on Manage
workspaces. Each button is gated by its
server-side permission; a member without it reads the same facts. The page
lists no sessions: the board does.

**Environment** (`components/workspace-environment.tsx`) is the workspace's
setup script, variables and egress control ([environments.md](../docs/environments.md#workspace-environment)),
read with `workspace.environment.get` when the page opens. A link that opens
the page with `section: 'environment'` scrolls that section into view once it
has loaded.

- The workspace's owner or a super admin edits the **Setup script** in a monospace field and each variable
  as a row: name, value, a **Secret** checkbox and **Remove**. A saved secret
  shows a fixed row of dots, since the page never holds its value: its name is
  read-only, **Replace** swaps the dots for an empty field and **Keep
  current** puts them back. Ticking **Secret** on a plain variable masks the
  field and saves it as one; a saved secret cannot be made plain, only removed.
  A value with line breaks, whether loaded, imported or pasted into the
  one-line field, is edited in a multi-line field that does not wrap. As a
  secret it shows the dots and **Replace** instead, since that field cannot
  mask. A saved variable the server gives a `note` (a name Cloudfield sets
  inside sessions) shows that note under its row until the name is changed.
- **Import .env…** (`components/workspace-environment-import.tsx`) takes
  pasted `NAME=VALUE` lines or a chosen file, parsed by `lib/dotenv.ts`, the
  format `cfd workspace env import` reads. It lists each name as **New** or
  **Replaces the current value**, counts the lines it skips, and has **Store
  as secrets** ticked. An empty value has nothing to hide and is added
  plain; over a saved secret it stays a secret with no value, which **Save**
  refuses, so the saved one is not removed unnoticed. **Add _n_ variables**
  puts them in the list; nothing is sent yet.
- **Limit outbound traffic** is a checkbox. While it is ticked, the allowed
  hosts show, each with **Remove**, over a field with **Allow** that refuses a
  URL, a port or a repeat before anything is sent. Its help says that on and
  off reach sessions launched afterwards and the host list reaches limited sessions at
  once. A server from before egress control gets no such row.
- **Save** sends one `workspace.environment.set` holding only what changed,
  so an untouched secret is never named. It is disabled until something
  differs; **Unsaved changes.** and **Discard** show while it does. Beside it
  the page says what a save reaches: sessions launched afterwards, not sandboxes
  that exist. A row that cannot be saved - no name, a name used twice, `=` in
  a name, a secret with no value - is marked on **Save**, which focuses it and
  sends nothing. The server's refusal shows verbatim under **Not saved**, and
  the edits stay. A result's `warning` shows under **Saved**.
- Any other member reads the script, each name and each plain value, with
  **Secret** in place of a secret's value and a variable's `note` under it, whether egress is limited and to
  which hosts, and **Only an admin can change this.** A failed read shows the server's error with **Retry**.

When the setup script fails a launch, the New session and template launch
dialogs show the server's reason and, under **Setup script output**, what
the script printed (`components/launch/setup-output.tsx`, from the error's
`setup_output`).
When the refusal is a pending source mirror with a revision to adopt (error
data `adopt_command`), New session shows the server's reason with
its closing `cloudfield workspace mirror adopt` command moved into a code block
with a copy button. An admin also gets **Open workspace settings**, which leads to
**Review commit → Use this commit**; other members read where an admin
adopts it.
When the refusal is the [live-session limit](../docs/environments.md#live-sessions-per-member)
(error data `holding`), New session lists the member's sessions
that hold a sandbox under it, least recently used first, at desktop and phone
width, each with **Free sandbox**, which calls `run.release` with no further
confirmation, since the line above the list says what goes, and then reads
**Freed** (`components/launch/holding-sandboxes.tsx`). A Background session's
row reads "Background: freed when it ends" instead, and a server without the
`release` feature gets no buttons. The list scrolls past a fifth of the
screen's height, so the heading, the error and **Launch** stay in view. Once
a row reads **Freed** the heading reads "A sandbox is free. Press Launch to
try again."

**Choose from GitHub** shares a repository picker with workspace creation.
It sends the selected account ID and repository URL. **Use Git URL** opens
public HTTPS or, for a super admin, deploy-key setup. **Connect and fetch**
configures once. Deploy keys pause for installation before **Fetch branch**.
**Use this commit** accepts the displayed SHA and configuration generation;
rewritten or diverged history asks for confirmation. **Fetch latest** only
refreshes. **Disconnect** confirms returning to the local base. The separate
**Publish destination** row sets or clears the origin of new checkouts.
The empty board and first session check the mirror when enabled, not
an unrelated branch from the original local workspace.

## Settings

`src/routes/settings/` is available through either gateway. A nav on the
left lists categories in three groups, the open one marked by a selection
that glides between them on desktop; the selected category fills the
content pane, a `PageBody`. `registry.ts` holds the categories and one entry per setting
(id, label, help, keywords, and a gate over capabilities, admin, assistant
availability, onboarding and membership). A category shows in the nav only
while one of its entries is visible, so the nav and search never disagree.

| Group | Category (`id`) | Sections and rows (anchor ids) |
|---|---|---|
| You | General (`general`) | Appearance: Theme (`theme`), Text size (`text-size`); Keyboard (`keyboard`); Profile (`profile`); Setup guide (`setup-guide`) |
| You | Launch (`launch`) | Saved defaults (`saved-launch-defaults`): Answer tool requests automatically, on a server with `permission-prompt-defaults`, a switch that sends `member.permission_prompts.set` `allow` or `ask` with `client: "dashboard"`; implicit allow has no `set_at` and offers **Allow in all my sessions** for existing sessions and custom commands. Explicit Allow clears ordinary Ask choices on running top-level sessions; explicit Ask is stored. Turning the switch back on also applies explicit Allow. The switch shows the number of running Enhanced sessions it covers when at least one qualifies. Native launch settings do not change. Servers with only `auto-allow` show **Always allow in all my sessions** |
| You | Connections (`connections`) | ChatGPT and Claude (`connectors`); GitHub (`github`) |
| You | Notifications (`notifications`) | Push notifications (`push`); Watch notifications: push devices (`watch-push`), Quiet hours (`quiet-hours`); Slack (`slack`) |
| You | Watches (`watches`) | Watches (`watch-list`) |
| You | Memory (`memory`) | Assistant: Use my preferences in the assistant (`preferences-enabled`); Preferences (`preference-list`); Export and import (`export-import`) |
| You | Assistant (`assistant`) | Approvals (`auto-approve`) |
| You | Subsessions (`children`) | Subsessions (`child-runs`): the on/off switch, Limits (`child-limits`) |
| You | Usage (`usage`) | Subscription usage (`subscription-usage`) |
| This computer | This computer (`this-computer`) | Link (`link`); Syncing: Sync daemon (`sync-daemon`), Mirror session files (`mirror`); Updates: Update automatically (`client-auto-update`); Danger zone (`danger-zone`) |
| Server | Server (`server`) | Status: Version (`version`), Tailnet dashboard, Disk and performance (`disk`); Admin: Live sessions per member (`live-session-limit`), Awake sessions (`awake-sessions`), Docker inside sessions (`docker`) |
| Server | Machines (`machines`) | The server's machine (`machine`), titled This server (primary) once a host exists; one section per host; Last refusals, Last 24 hours and 14 days |
| Server | Remote access (`remote-access`) | Edge (`edge`) |

**Export and import** (`memory-portable.tsx`), at the end of Memory, has
two buttons. **Export…** opens a dialog with a box for each section,
preferences, notes and the environment recipe, all ticked. Each choice
calls `member.export` with `dry_run`, `only` naming exactly the ticked
sections and `recipe: true` when the recipe is one of them. Rows show
only the answer to the request the boxes make now: a count for preferences
and notes, and for the recipe its size, **None** with `cloudfield env
draft` to write one, or **Left out** with the reason from `left_out`, such
as a control character or a viewer's missing launch right. An answer to an
earlier choice is never shown, and **Download** stays off until the
current one arrives. A server older than the recipe section refuses
`only` with `unknown section "recipe"`; the dialog shows that error and a
line saying this server does not carry the recipe and to untick it, and
unticks nothing itself. The dialog also shows what was left
out and why, what is never included and the secret scan; **Download** sends
the request of the dry run shown, without `dry_run`. If its answer
differs from the dry run shown in size, sections, counts, the recipe's size
or `left_out`, it saves nothing, shows the new answer and says the export
changed since it was shown, or that it now holds nothing to export; otherwise it checks the file's SHA-256 in the browser and saves
`cloudfield-export-<YYYY-MM-DD>.json`, or saves nothing and shows the
mismatch; closing the dialog first discards the download. With nothing to
export it reads **Nothing to export yet**.
**Import…** takes a file and shows `member.import`'s dry run item by item,
each group in the file's order, a **Left out** row in warning text with
its reason; each group shows 20 rows and **Show N more**
the next 20, and its tally counts them all. A workspace name in the file
that matched none, or several, of the member's workspaces in any dry run,
as the server reports it, gets a select (20, then **Show N more**) that
maps it, by id, to one of them (`workspaces`) or leaves its items out
(`leave_out`); a name several workspaces share is told apart by base
branch, owner, origin and id. Rows of a name the latest dry run could not
resolve, and no choice covers, read **Needs a workspace**, and a line beside
**Import** counts them, such as `7 items need a workspace`; left out, they
read **Left out**, muted, with the server's reason. A row mapped to a
workspace of another name shows both, such as `"old-project" → "project"`.
Each choice runs the dry
run again, and **Import** waits for it and sends the same `workspaces` and
`leave_out`; the plan digest covers every planned item, with its workspace,
and the `leave_out` names. Text from the file
or the server shows as the CLI's `visible()` shows it: control characters as
spaces, format characters as `\u` escapes. **Import** sends the same call
without `dry_run` and with the preview's `plan`, and locks the selects and
**Cancel** until it answers; a `-32003` refusal shows the server's message
and **Preview again**, and **Import** stays off until the new dry run
answers. A dry run the server answers with a 5xx, such as `member import
capacity is busy; retry later`, with a 408 because the upload timed out,
or that loses its connection offers **Preview again** too; a failed write
shows its error as it is, and **Import** sends the same `plan` again, which
the server refuses if the first write landed. A 408 on the write leaves
**Import** on for the same `plan`: the gateway answers 408 only while it
reads the upload, before the server sees the call. A refused file, or one with nothing new, shows only
**Close**.
Every import call sends `recipe: true`. A file's recipe is its own group,
**Environment recipe**: `~/.aether/environment.sh` and its size, and, while
it would be written, a line that import does not run it and that it runs
as you, with sudo, when you run it. **Import** sends the previewed recipe's
SHA-256 as `recipe_sha256`, and the server writes no other recipe. A
recipe left out shows the server's reason, such as a control character;
one the secret scanner flags shows only `recipe, text not shown` and its
reason, without path or size. The dialog has no replace choice: a
different text recipe already there stays left out with a line naming
`cloudfield import` with `--overwrite`, which shows only for that reason,
not for a binary file already there, which import never replaces. While
the plan writes a recipe, a line beside the sticky **Import** says
`Writes ~/.aether/environment.sh without running it. When you run it, it
runs as you, with sudo.` A file with no items reads `The file holds no
preferences or notes.` when the server left its recipe alone.
After the write the dialog lists what was added, with **Pin for me** on an
added note the file had pinned for its exporter, and the preferences
reload. The file stays in the dialog's own state: never in the store, local
storage or a log. An imported preference reads **Imported** in the list.

**Addressing.** The route is `{name: "settings", params: {section}}`, and
the URL is `?page=settings&id=<id>`. A category id opens that category; a
section or row id opens its category, scrolls the element to the top, moves
focus to its first enabled control (or the section heading) and tints it
with `bg-selection` for 1.5 seconds. An id that is hidden for this member
names it above the default view (`Rules is not available here.`); an unknown
id shows `That setting is not available here.`
With no id the desktop shows General and a phone shows the category list;
`?page=settings` is never rewritten. On first load only, a `#<id>` hash with
no `id` is read as the id. Choosing a nav item focuses the category's `h2`.

**Search.** The `Search settings` field at the top of the nav (`/` focuses
it while Settings is open and single-key shortcuts are on) matches every
whitespace-separated word, as a substring, against an entry's label, help,
keywords and category title. Label matches come first, then nav order. While
the query is non-empty the nav lists the results with their category, and a
polite status reads `N settings` or `No settings match “q”`. Enter opens the
first result; ArrowDown moves to the results; Escape clears the query, then
leaves the field. Three results leave the page: **Workspace settings and
budget** and **Session branch prefix**, offered only when the active workspace
carries `branch_prefix`, open the active workspace's settings
page, and **Members** opens Members.

**Phone.** Below 768px the category list is the page. A category shows on its
own, under a **Settings** back button that returns to the list and focuses
the category it left; browser Back does the same. `/` in a category returns
to the list and focuses the search field.

**Sections.** `SettingsSection` (`layout.tsx`) is an `h3` with an optional
neutral scope badge (`This browser`, `This device`, `Your account`,
`Server · admins`) over a bordered card of `SettingRow`s. `tone="danger"`
draws the card border in `state-failed`. Below `sm`, a row's select takes the
full width under its label; checkboxes and icon buttons stay on the right.
While a row's first read is pending its help reads `Reading …` and its
controls are disabled. A failed read shows the error verbatim in a
`role="alert"` callout with **Try again**, which reads again (Slack,
Assistant, Linked server, Sync daemon, Docker inside sessions, Remote access).

Categories:

- **General**: **Theme** (Dark, the default, Light, System; the palette and the footer
  menu offer the same), **Text size** (Default, Large, Larger; it scales the
  interface type tokens through `data-text-size` on the root element and
  leaves terminal zoom alone), **Single-key shortcuts** (see
  [Keyboard and focus](#keyboard-and-focus)), **Open profile** (the
  sidebar footer's profile dialog), and **Open guide**, which reopens
  onboarding where the member left it.
- **ChatGPT and Claude**, first in **Connections**
  (`src/routes/settings/connectors.tsx`, element id and `section` param
  `connectors`): one exported `ConnectorsSection
  {client}`, remounted when `identityKey` changes so a code never outlives
  its member. A ChatGPT / Claude segmented control picks numbered steps.
  `connector.list` gives the URL to show at once (`url`), the edge's
  `universal_url`, that URL at every address of the edge
  (`universal_urls`) and `sign_in`. A URL in `universal_urls` is treated as
  `universal_url` everywhere below. With `sign_in` the third step mints no code
  and **Watch for the connection** polls for 10 minutes, then says nothing
  connected; otherwise **Get a
  code** calls `connector.code` and shows its code with `useCountdown`. A
  `url` other than `universal_url` adds how to link a GitHub account. Without
  a `url`, `server.edge` only says whether the server has an edge or is
  connected to it. When `server.edge` answers with no edge URL, the section
  shows only that explanation and the Edge guide link in a neutral callout,
  without the tabs, steps, **Get a code** or the **No connectors yet** row. While a code or watch lives, `connector.list` is polled
  every 3 s, and once more when it ends; a
  connector of the tab's app at the URL shown, absent at mint time, or for a
  sign-in absent from the list shown before **Watch for the connection**,
  since the sign-in may be done already, shows **<client> (<host>) connected** in the section's one `role="status"`
  region and focuses its **Done** button. A
  failed poll shows its error until the next one succeeds. Rows list each
  connector's scopes, its `resource` as **Universal URL** or the server's own
  URL, added and last-used times, **Move to the universal URL** (where `url`
  is universal and the connector's is not: confirm, start watching for a
  connector at `universal_url` with the old one's `client_id`, preferring
  one with a `last_used_at`, and `connector.revoke` the old connector only
  once it has one; `localStorage` key `aether:connector-move-claims`
  records which move took which new connector, so two tabs never revoke two
  connectors for one; a move that ends without one says the old connector
  was kept), **Reconnect** (confirm, then the same watch on that client's
  tab, the tab from the `client_id` host or, from an older server, the
  `redirect_host`, at the connector's own `resource`: a connector at the
  server's own URL reconnects there with a code even under `sign_in`; a
  failed mint revokes nothing) and **Revoke** (confirm). A move or
  reconnect stays in progress past its code or watch, so **Get a code** or
  **Watch for the connection** continues it at its URL, until its
  replacement calls Cloudfield or **Stop** ends it; until then the status region
  names it and the other **Move** and **Reconnect** buttons are disabled.
  Errors show verbatim with a fix:
  a server without `connector.list` (`-32601`) gets the update command and
  hides the steps, the no-edge and not-connected errors link `docs/edge.md`,
  anything else links the connector troubleshooting. The palette's **Connect
  ChatGPT or Claude** and the first session step's optional **Open connector
  settings for ChatGPT or Claude**, both shown only where the gateway serves
  `connector.list`, navigate with `{section: "connectors"}`.
- **GitHub**, in **Connections** for admins when the GitHub OAuth methods
  are available: a **Connection** row holding the same `GitHubConnection` used in
  onboarding, and a **Repositories** row whose **Add repository** opens the
  shared picker, not another importer. Existing native authorization is
  reused. Successful explicit revision acceptance upserts/selects the
  workspace and opens its repository page. Non-admins see neither row.
- **Notifications**: **Notify this device when a session needs me**, described
  under [Push notifications](#push-notifications), **Watch notifications**
  and Slack direct messages ([slack.md](../docs/slack.md)). Watch notifications
  (`notify.prefs.get` and `notify.prefs.set`, shown when the server has
  them) holds **Watch notifications on push devices**, whose help states
  where notices go now (`Push to 2 devices`, `Push is off`, `No push
  device subscribed, so in-app only`, or `No push (<push.status error>), so
  in-app only` when the server has no Web Push, then the desktop app and
  in-app; it is re-read when this device subscribes or unsubscribes above), and **Quiet hours**: turning it on saves 22:00 to 07:00 in the browser's time
  zone; **From**, **Until** and **Time zone** change it, with **Save**; a
  quiet-hours save leaves `push` out so the server keeps its value; a
  refused change shows its error on that row. See
  [Watches](#watches).
- **Assistant**, where the member may use the assistant (`useAssistantAllowed`),
  with the switch on or off: **On or off** holds **Use the Assistant**, a
  checkbox like its neighbours that reads and sets `assistant.settings`
  `use_assistant`. Its help names what it hides (the Assistant button and
  phone tab, the panel, the shortcut from `shortcutLabel('assistant')`, the
  Ask Cloudfield and Fix this buttons); the On text says turning it off ends
  a running turn and keeps the conversation. It shows the new position while it
  saves, and a refusal shows under the row and re-reads the stored value, since
  a turn-off that failed to stop the assistant is still stored. The page reads
  the settings again when the window regains focus or becomes visible, so a
  switch turned on another device shows here. Its saved
  settings update `assistantStatus`, so every entry point appears or goes at
  once. While it is off, **Sign-in** is hidden, and with no agent yet the
  Model row reads **Turn on Use the Assistant above to choose its agent and
  sign in.** With an agent, the Model row shows the stored model as muted `Model: …` text and
  reads **Turn on Use the Assistant above to change the model.**, since listing
  the models (`agent.models`) can start the member's environment; the picker
  comes back once it is on. Approvals stay settable.
  **Model the assistant uses** is New session's `ModelPicker` for the
  assistant's agent (`assistantStatus.agent`), reading and setting
  `assistant.settings` `model` with `model_agent`; a model stored for
  another agent shows as Agent default, and Agent default reads plain
  `Agent default` in normal text (`plainDefault`), since a conversation keeps
  the default it started with. A stored model the loaded list
  lacks shows as it is, with `Not in <agent>’s list now. The assistant still asks for it; pick another model or Agent default to change it.` The picker shows once the setting is read. On a phone
  the picker sits under the text at full width. A pick shows at once while it saves
  and goes back to the stored value when the server refuses it, with the
  refusal under the row. With no agent yet the row says **Choose the
  assistant's agent first: open the assistant and sign in.** and has no
  control. **Let the assistant act without asking** reads and sets `assistant.settings`
  `auto_approve`. Under it, **What auto-approval covers** lists what sessions
  without a card, what always asks and that the assistant's shell and file
  tools are unaffected. Turning it on first asks **Let the assistant act
  without asking?** with the warning that the assistant will launch sessions,
  message and stop the member's sessions and save the environment on its own;
  turning it off does not ask. A refusal stays in the dialog or under the
  row. **Approval rules** (`routes/settings/approval-rules.tsx`) lists
  `assistant.rules`: each rule's wording, `From:` the card it came from,
  when it was created and last used and how many times, `Inactive: <reason>`
  when set, and **Revoke** (`assistant.rules.revoke`), which drops the row
  once the server answers and reads the list again; with none it says **No rules yet**, and a failed
  read shows `Couldn’t read your rules` with its error and **Try again**. A
  muted line under the heading says rules work with auto-approval off; an
  inactive rule's wording is muted with an `Inactive` badge. It reads again when a card saves a
  rule (the store's `ruleSaves`) or another member signs in. **Change in Settings** in the assistant panel opens
  `{section: "auto-approve"}`; the Syncing badge opens `mirror` and the
  Insights quota link opens `usage`.
- **Agents** appears when the gateway offers `agent.list`. Search for
  "set up", "sign in" or an agent such as "Codex". **Set up** opens
  `AgentSetup` for a missing agent. A missing default login gets **Sign in**
  and a `login_problem` gets **Sign in again**. Both open the default
  sign-in dialog. Terminal sign-in needs a terminal socket and
  `login_command`. Codex can also accept a key without a terminal when
  the agent offers `api_key_login` and the gateway serves `agent.login.api_key`.
  Where an action is unavailable, the row shows CLI instructions or
  **Sign-in options** for the instructions in setup. Above the mode previews,
  **Go to installation** or **Go to sign-in** moves focus to the next step.
  Installing still requires choosing **Install** or running the command.
  Returning from setup or sign-in refreshes `agent.list` and focuses the
  row's action, or the row itself when the action is gone. **Open Agents**
  leads to the full list to manage logins, change modes or remove an agent.
- **Launch**, where the server offers `launch.defaults.get`: **Saved
  defaults** says who saved them (you or the assistant) and when, or
  "Nothing saved yet". It lists each agent's saved mode and model with
  **Forget**, a **Not usable now** list of `invalid` choices with the
  server's reason, and the `unknown` ones as "Not checked: " and the
  reason. When the saved account or a fallback member is invalid, **Remove
  unusable accounts** saves both repaired at once: your own account, and
  the order without them, or fallback off when none are left. **Account** and **Fallback** (any account, off, or the saved
  ordered list, "Your logins only" when it names your own account alone)
  save on change; the order itself is set in the launch
  dialog with **Save as default**. **Clear** asks first, then clears
  them. Each change uses `launch.defaults.set` with the revision read and
  retries once on a conflict, as New session does. The section starts
  over, closing **Clear**'s confirmation, when a different member signs in. Subsessions keep
  their own choices in **Subsessions**.
- **Subsessions**, where the server offers `child.settings`: **Let my sessions
  start subsessions** (`enabled`, on by default), with a **What subsessions
  cover** list (what it allows, that budgets and limits apply, how to override it for one session). The switch saves
  on change; a refused change rereads the setting and keeps the error under
  the row. **Subsession agents**, once the server lists `choices`, is the
  New session's agent menu; a refused change there shows the server's error
  in a toast and rereads the setting. Where the server offers
  `workspace.child_limits`, a read-only row gives the active workspace's limit.
- **Usage**: the subscription usage of your account, or of an account
  shared with you. A provider that reports `unauthenticated` keeps the
  server's error and adds **Sign in again** at the row's end, which opens the sign-in dialog
  in place, where the gateway serves the terminal socket. Once that dialog
  closes the section reads the usage again with `refresh`.
- **This computer**, only on the local gateway: the **Linked server** and
  **Repository** (`link.status`) with **Link another server** (**Link a
  server** before any) and **Manage workspaces**, **Saved servers** (the
  same list as the sidebar footer menu's **Server** group) with **Switch**,
  which calls `link.switch` and reloads the dashboard, the **Sync daemon** (`daemon.status`), and
  **Mirror session files**, which starts and stops a live session's sync overlay
  (`sync.status`). Each row says in one sentence what it does and prefills
  its target read-only: the daemon the linked server and repository, the
  mirror the newest live session (or the one already mirroring). **Change** edits
  the target; **Install** and **Start mirroring** are secondary buttons.
  The daemon's enable command stays across category changes until a read
  finds no daemon. **Update automatically** is a switch over `update.auto`;
  when an environment variable turns it off, the switch is off and disabled
  and its help line names the variable.
  **Danger zone** comes last, with a red **Clear local state** button. Its
  confirmation dialog names what goes - `config.json`, the edge device key
  and tokens, and the dashboard's saved settings - and what stays: the clone
  and the server's data. Confirming calls `link.reset`,
  clears `localStorage` and reloads into onboarding, so the computer can link
  to a different server from scratch. A refusal stays in the dialog.
- **Server**: the server version and protocol, **Check for updates…** (named
  **Check now** after a failed check, whose error shows verbatim below it)
  and **Update…** when an update is waiting; **Tailnet dashboard**, only
  when `server.info` carries `tailnet_dashboard_error`, with that error
  verbatim and the restart command a config change needs, re-read every 30
  seconds while the category is open because the server keeps retrying;
  **Staging git**, only when `server.info` carries `staging_git_unconfined`
  (`git-view` is off), with what a view needs, the server's start line in the
  warning colour, and the commands that turn the view back on and restart
  the server; if the server then does not start, its help names
  `sudo journalctl -u aether-server`, whose log shows why and the command
  that turns the view back off; and
  **Disk and performance**, a link to [Insights › System](#insights).
- **Machines**, when the server answers `server.capacity`
  (`machines.tsx`): one section per machine, today the one the server runs
  on, with figures in GiB as `cfd-server status` prints them.
  - **Can a session launch now?** says when the figures were read and
    whether a launch would start or be refused, or `Not known` when a
    memory stall could not be read, and why: what could not be
    measured, memory or a disk under its launch line (what the server keeps
    free plus the least a launch needs), or the server's memory stall at
    its limit. A disk under its line only for what writes under way have
    booked says so, and when nothing else refuses the launch the verdict
    ends *Launch again once they end; what they write may still leave too
    little free, and this page then says how much.*
  - **Memory** and each **Disk** show free against total as a meter marked
    at the launch line. A disk's line counts what is booked by the server's writes
    under way (`booked_bytes`), which the caption names apart from what is kept free, and the row says how much of what
    is kept free is the reserve and how much is for saving session VM memory (`save_band_bytes`). A disk with less free than what is
    kept free plus a launch says how much to free and how: close or delete sessions you no longer need. **Memory stall** shows the server's figure over 60
    seconds against the limit that refuses launches and the host's over 10
    seconds against the limit that saves session VMs, or `Not measured`
    with the reason. Each carries a `Launch fits` or `Launch refused` badge;
    a row that could not be measured reads `Launch refused`, a stall that
    could not be measured `Not measured`. `memory_error`, `stall_error` and
    `disk_error` show verbatim. With the disk check off (`disk_unchecked`)
    **Disk** says so instead of listing none, and a runtime that could not
    be asked still shows its error.
  - **Session VMs** counts awake, frozen by the memory brake, asleep in
    memory, asleep on disk and asleep with nothing kept, then how many VMs
    of closed sessions still hold memory.
  - **Last refusals** gives the last launch and wake refused in 14 days:
    when, in local time with its zone; the cause in words; `A wake the
    server tried by itself` for `wake-auto`; the server's text verbatim
    with a copy button; and, for a super admin, the session: a link when
    the dashboard holds it, its id otherwise.
  - **Last 24 hours and 14 days**, in whole UTC hours: launches refused (a
    waiting subsession's retries included), subsessions that waited for
    room, the mean and the longest wait that ended in a start, the share of
    the memory in use at memory and stall refusals that sessions idle over
    an hour or closed held, wakes refused (`wake` and `wake-auto`) and how
    many of those the server tried by itself. Then, unless the server
    gives no awake time and counted no freeze or save (one whose sessions
    are containers), the awake VM hours (`awake_vm_seconds_day` and
    `awake_vm_seconds_fortnight` / 3600) and, per awake VM hour, to two
    significant digits: the seconds frozen (`waited_seconds` of
    `freeze thawed`), the saves of working VMs (`save working`), and the
    saves with a background task the agent does not wait for, such as a
    shell (`save background`, which only an Enhanced Claude Code session
    reports), split by the idle sleep (`idle-sleep`) and by the memory
    guard (`memory`). A column whose awake hours round to under one says
    `rate from N h` under its first rate, and under the others for a screen
    reader only. The fields are left out when zero, so beside a fortnight's
    awake time a missing day reads `0 h` and plain zeros. Without the
    fortnight's (a server before it, or no VM awake yet) both columns read
    `–` for the hours and show totals marked `total`, and the labels drop
    "per awake VM hour" and the frozen row's "3600 means frozen the whole
    hour". **All N counters** opens the raw counters. Nothing counted
    reads `Nothing counted in 14 days`.
  - The page reads `server.capacity` again every 5 seconds while it is
    open, the tab is visible and the connection is live, and has
    **Refresh**. After a failed read it asks less often, up to once a
    minute, and not again by itself after `method not found`. Not
    connected, it says so and **Refresh** is disabled. A failed read shows the error verbatim with **Try again**
    and keeps the last figures, saying they are from the last good read.

  - **Hosts.** A host is a machine that joined the server with
    `cfd-server host join` to run its session VMs. When the server
    answers `host.list` (`hosts.tsx`), the page reads it on the same
    schedule as `server.capacity`. With no host, and no failed read of
    them, the page is exactly the one above; so is it when `host.list`
    answers `method not found`. Above the hosts: `A host runs no sessions in this
    release. Turning one on does not start sessions there yet.` With one, the first section is
    titled **This server (primary)**, and each host follows it as its own
    section, titled with its name, its mode as a badge (`Joined, not taking
    sessions`, `Off`, `Only when named`, `On`):
    - **Link**: `Connected` with the round trip, `Unreachable` since when,
      or `Not connected` since the server started; the server's last
      refusal of the host's key (`refusal`) verbatim; and, when
      `second_connection_at` is set, that another machine connected with
      the host's key while it was connected and the server closed it.
    - **Release**, with `Needs update` when `needs_update` is set.
    - **Fingerprint** of the host's key, with a copy button. A `joined`
      host says a super admin compares it with the one the join command
      printed, then turns the machine on; a super admin's card also
      carries `Not checked yet`.
    - **Mode**, for a super admin: **Off**, **Only when named** and **On**
      as pills, each with one line on what it means. A `joined` host has
      none chosen; picking one opens **Is this the machine you joined?**
      with the fingerprint, and **They match** saves it. Later picks save
      at once (`host.set`).
    - **Let this machine serve my home**, every member's own switch
      (`host.member.set`): a machine that serves your home can read and
      write all of it: your agent logins, your gh token, and files your
      sessions on every machine use.
    - **Session cap**: a number and **Save** for a super admin
      (`host.set`), the number for anyone else.
    - **Workspaces**, for a super admin: one checkbox per workspace,
      saved on click (`host.workspace.set`). A workspace the super admin
      does not reach shows by its id.
    - **Memory** and **Disk** from the host's last report, as meters marked
      at what the host keeps free, and **Session VMs** with
      `vm_host_error` verbatim. With no current report the page says when
      the last one arrived, or that none has, and shows no figure.
    - **Remove this machine**, for a super admin, behind a confirmation
      that says what removing does not erase (`host.remove`).

    Not connected to the server, the page says the hosts are as last read.
    A failed read of an empty list leaves the page hostless.
    On a `joined` host the switch, the cap and the workspaces are disabled
    until a super admin picks a mode. A failed change shows the server's
    error under its control.
  [failure-handling.md](../docs/failure-handling.md#what-the-server-did-for-want-of-memory-or-disk)
  defines the counters.
- **Live sessions per member**, a row in **Server › Admin**, for super admins
  when the server answers `server.live_session_limit`: a text field with a
  numeric keyboard, empty for no limit, digits for a limit, and anything else
  refused with Save disabled, **Save**, and **Use <n>** that fills in the suggested
  value, the most live sessions any member owns now. The help line says the
  saved limit and the suggestion. A failed read shows the error and **Try
  again**; a failed save shows the server's error under the row.
- **Awake sessions**, a row in **Server › Admin**, for super admins when the
  server lists the `awake-settings` feature and answers
  `server.awake_settings`: **Awake now** and **Server** (its physical
  cores) on their own lines, then seven number fields in two columns (one
  on a phone) under **Limits on awake sessions**, **Starts that wait** and
  **Fast starts**, each with its help line, and the **Limit how fast
  sessions start** switch, whose help gives the limits a minute, an hour
  and a day from `start_limits`. An empty field is `0`; its placeholder
  reads **Default:** and what that means (**no limit**, **off**,
  **unchanged**) or the number in force. **Hours a start waits** is sent as
  seconds. The example under **Cores kept for the host** uses the server's
  own core count. **Save** is under the fields, beside a line that says
  it keeps every field and the switch and, with a change not yet saved,
  **Unsaved changes**. A field that is no number the setting takes names
  itself under the row and disables **Save**, which sends all eight
  settings at once. Where the operator owns the settings (`managed`) the
  fields show what is in force, nothing can be changed and there is no
  **Save**. A failed read shows the error and
  **Try again**; a failed save shows the server's error under the row.
- **Session limits**, a row in **Server › Admin**, for admins when the server
  answers `server.run_limits`: CPUs, memory in GiB and processes, empty
  meaning the flag or automatic value shown in grey, and **Save**. Memory is
  shown to two decimals (two significant digits under 1 GiB): 12000000000
  bytes reads `11.18`. Memory typed is the number typed times 2^30,
  rounded to whole bytes. Saving another field while the memory field has not
  been edited since it loaded sends the limit's exact bytes, so memory stays as it
  was; an edit typed back to the same text counts as typed. The launch
  dialog reads the same method for the grey values and sends a
  session's own `limits` under **Session limits**. A server whose
  `server.info` lists `launch-limits` holds a non-super-admin's `limits` to
  its own, field by field; on such a server, for a member a typed value above the grey one turns the help line into `This session gets
  8 CPUs, not 64: that is the server limit. A super admin can raise it in
  Settings → Server → Session limits.`, naming each such field, and the
  section's header shows what the session gets; Launch stays enabled. A super admin's help line adds `As a super
  admin you may go above it.` When the `run.launch` result carries `limits_asked`, the toast
  reads `Session launched within the server limit: 8 CPUs, not 64.` (a
  waiting launch appends the same clause), built from the result's `limits`
  and `limits_asked`, not from the form.
- **Docker inside sessions**, a row in **Server › Admin**, for admins when the
  server answers `server.sysbox.status` (`src/lib/use-sysbox.ts`). States:
  **On**, **Off** with **Install**, `Unavailable on this host` plus the
  server's reason, `Installing… this takes a minute or two`, and **Install
  failed** with the reason, **Show output** (the install log in a
  `CodeBlock`) and **Try again**. **Install** calls `server.sysbox.install`,
  which returns at once; the row then polls `server.sysbox.status` every 2
  seconds while the state is `installing`. Reaching **On** from an install
  announces `New sessions get it now. Reopen your Environment to use it there.`
  in a polite status region, because an existing Environment keeps its old
  container. The last state read lives in the store until the dashboard
  follows another server, so an install that finishes while another
  category is open still announces itself on return. On the board, an admin whose server reports `off` sees a
  neutral callout, `Let agents use Docker in their sessions`, with **Install**
  and **Dismiss** (`src/components/sysbox-nudge.tsx`). It stays through
  `installing` and `failed`, and shows `unsupported` (with the reason) only
  after an install the admin started from it; it never shows for a plain
  `on` or `unsupported`. Dismissal is persisted as `sysboxNudgeDismissed`.
  Non-admins and older servers see neither. An `off` reason is shown
  verbatim; the not-root reason, which contains `sudo cloudfield-server sysbox
  install`, hides **Install** and offers that command with a copy button.
- **Remote access**, when the server answers `server.edge` (the `edge`
  store slice, read at hydration): the **Edge** URL or `Off`, the copyable
  **Server id**, the **Owner**
  (`<login> (github)` or `Unclaimed`) and the **Connection**: `Connected`,
  `Not connected`, or `Connected, but the edge has not recorded this server`
  while the edge reports it unclaimed. For a super admin of a server with no
  owner, a dashboard with the local verbs `edge.status`, `edge.login` and
  `edge.claim` shows **Connect my GitHub account**, followed by `(<login>)`
  when `edge.status` reports this machine signed in at the server's edge: it
  signs in there first if not, showing the sign-in code, calls
  `server.edge.claimcode`, passes the code to `edge.claim` unless it names
  another server than the one shown (`The gateway now reaches another
  server; reload and try again.`), and reads `server.edge` again. A
  `token-revoked` or `not-signed-in` refusal from the claim signs in again
  and repeats it once. Without those verbs it shows `cloudfield edge connect` to
  copy ([edge.md](../docs/edge.md#server-id-and-claiming)).

Repository settings, base freshness and the source mirror live on the
[Workspace settings page](#workspace-settings-page) on either gateway.

### Watches

A **watch** is a member's standing request that the server tell them when a
session or a pull request needs them or finishes; the server evaluates
it, so it keeps checking with every page closed. Notices appear in the
dashboard and go to the member's push devices when push is on. The server side and the
conditions are in [watches.md](../docs/watches.md). The dashboard's parts:

- **Settings › Watches** (`src/routes/settings/watches.tsx`), shown when the
  server has `watch.list`: the member's watches from the `watches` store
  slice (`src/store/watches.ts`, read at hydration and on wake) in an
  `InsetList`. A row holds the label or target title, the target kind
  (followed by `Kept by the assistant` for a watch whose `source` is
  `assistant`, also shown in the detail's header), a
  `StateLine` (`Watching`, `Paused`, `Cannot check`, `Done`, `Expired`) with
  the conditions, the server's error verbatim for `error`, the last notice
  and the last and next check. **Active** (the default) hides done and
  expired watches; **All** shows them. With none, the empty state says what
  a watch is and where to add one.
- **Detail** (`src/routes/settings/watch-detail.tsx`): a row opens
  `?page=settings&id=watches&watch=<id>`, a dialog that is a full-screen
  sheet under 768px. Its **Open session** or **Open pull
  request** link is built from `watch.target`, since `watch.link` is the
  watch's own page. It reads `watch.get` and shows what the server sees
  (`observed`), the conditions, label and end date to change
  (`watch.update` with only the fields the member changed, the end at most
  90 days from now). An untouched form follows changes made elsewhere, such
  as by the assistant. An expired watch shows the same form with **Watch
  again**, which needs a new end date; a done watch shows when it finished.
  **Pause** or **Resume**,
  **Delete…** (confirmed), and up to 50 notices, each with one line per
  delivery: `Push delivered to 2 devices`, `Push off: <why>`, `No push
  device - in-app only`, `Held for quiet hours: Until 07:00 CET`, `Push
  pending: <why>`, `Push not sent: resolved before delivery`, `Push skipped:
  <why>`, `Push withdrawn from your devices: the need ended` (or the
  server's detail), `Push failed: <error>`, and `In the assistant chat` for a notice
  the assistant also wrote into its chat. Opening or closing it keeps focus in
  the dialog's hands rather than the category heading.
- **Creating**: **Watch…** in a live session's menu and the palette
  (`runCommands`, when the server has `watch.create`), and **Watch PR** beside a session's pull request status open
  `WatchDialog` (`src/components/palette/watch-dialog.tsx`). It pre-checks
  the target's default conditions, describes each (Finished means the agent
  reported done; Merged means GitHub merged the PR), and sends one
  idempotency key per open form. The success toast is the server's receipt
  with **View watch**; a refusal stays in the form verbatim.
- **Watched sessions**: the session header's state line shows **Watch on** (or
  **Watch paused**, **Watch failing**) while the member has a live watch on
  the session; its hint names the watch's conditions, or why it is paused or
  failing, and it opens the watch. A watched pull request shows **Watching PR**.
- **Live**: `watch.changed` reaches only the watch's owner. The dashboard
  re-reads `watch.get` (`src/store/watch-notice.ts`); when the event names a
  new notice and is not a replayed catch-up (older than 30 seconds on the
  server's clock), it toasts the notice's title and body with **Open**,
  which follows the notice's link: a dashboard link in place, a GitHub link
  in a new tab. A watch the assistant made (`source: assistant`) toasts
  through its `assistant.notice` instead, here and in the desktop app; one
  you asked for too (`adopted`) notifies on its own, here and in the desktop
  app, while the assistant is off, since no `assistant.notice` is sent then.
- **Desktop app**: `desktop/notify.js` shows each new watch notice natively
  and opens its link on click. A session's needs-you or finished notice shares
  the session's five-second duplicate window with `run.status`, so one need or
  one outcome shows once, in either order. A live failure the owner has not
  seen is a needs-you notice on the server, so it shares the need's window. A need's notice closes when the
  need is answered, a finish's when its outcome is seen or put off.

### Push notifications

`src/routes/settings/notifications.tsx` is one row over `src/lib/push.ts`.
What a notification is sent for, and what the server needs, is in
[networking.md](../docs/networking.md#notifications); the server side is
`internal/push`.

`readPush` gives the row its state, and the checkbox is enabled only for the
first two:

| State | When | The row shows |
| --- | --- | --- |
| on | the browser holds a push subscription and `push.status` says the server holds it too | checked, with **Send test notification** |
| off | no subscription, or one the server has dropped | unchecked |
| blocked | `Notification.permission` is `denied` | how to allow notifications in the browser |
| unsupported, `desktop` | the Electron shell | that the desktop app notifies by itself |
| unsupported, `gateway` | any gateway but the server's own | that `cfd gui` cannot be opened by a notification later |
| unsupported, `home-screen` | no Web Push, on an iPhone or iPad outside a home-screen app | install steps in a dismissible callout (kept in `localStorage`) in place of the switch, and a link to [Add it to your home screen](../docs/networking.md#add-it-to-your-home-screen) |
| unsupported, `browser` | no Web Push anywhere else, the Android app's WebView included | the same link |

`enablePush` calls `Notification.requestPermission()` before anything else is
awaited, because Safari grants the prompt only straight from the tap. It then
registers `/sw.js`, subscribes with the key `push.status` returns and hands
the subscription to `push.subscribe`. A subscription the browser made for
another server key is replaced. `disablePush` unsubscribes on the server and
then in the browser. A failure of either, or of **Send test notification**
(`push.test`), is shown as the error the browser or the server gave.

`web/public/sw.js` is the whole worker. On `push` it shows the notification
under the message's own `tag` when it has one, as every [watch](../docs/watches.md)
notice does so the session's clears never replace it; otherwise under the session's
ID, `budget:<workspace>` for a budget notice, or the message's `url` for a
notice about another page. A newer one replaces the older, and it shows a fallback for a message it
cannot read, because Safari drops a subscription whose push shows nothing.
A message with `clear` set means the session's need, or the watch's, ended: for
the same reason it is not simply closed but replaced, under the same tag and keeping the shown
title, by a `silent` notification with the server's body,
`No longer needs you`, or `No longer awaiting review` for a finished session's. The server sends it only to the devices whose push
service took the need, when the need ends or the session changes hands,
under the session's Web Push topic, so a need still queued at the push service
is never shown, and tries again a minute later for a device it could not
reach. The worker handles pushes in arrival order, so a clear still reading
the shown notification never lands over a newer need. An assistant's news
about the session, such as that it finished, carries `notice`; a clear that
finds it shown shows it again, silently, as it was. An assistant's notice of
a need carries no `notice`, so a clear replaces it like any need. On
`notificationclick` it focuses a dashboard window that is already open and
posts it `{type: 'aether:open-run', run}`, `{type: 'aether:open-url', url}`
or `{type: 'aether:open-workspace', workspace}`; it never reloads the page,
which would lose its unsent drafts. The page acknowledges
`aether:open-url` on the message's port; a dashboard from an older build
that does not within a second is navigated to `url`, or a new window opens
when the worker cannot navigate it. When no window is open, it opens `url`,
`/?run=<id>` or `/?page=workspace&id=<id>`.
`watchPush`, started with the connection in `src/store/sync.ts`, navigates on
that message; for `url` on this origin it also puts the full `url` in the
address bar, so query keys the route does not carry still reach the page. It also calls `push.active` at most every 20 seconds while the
pointer, the keyboard or the wheel is in use, which is what makes the server
hold a member's notifications while they are at a dashboard. A server that
has no such method, or that the member is still pending on, is not asked
again.

The desktop shell does not use Web Push. `desktop/notify.js` applies push's
rule to each `run.status` event (see
[failure-handling.md](../docs/failure-handling.md#session-activity)): it reads the session
with `run.get` for its title, `paused` and `member_id`, and
announces only sessions the signed-in member owns, as push does. When `run.get`
fails it announces nothing. It notifies once per need, keyed on the session's status, state, reason and `status_changed_at`, and
words it as `internal/push/need.go` does. An event whose `status_seq` is not
above the last one seen is ignored. `waiting`, `waiting-*` and `working`
never notify. A need counts toward the dock badge and its notification
closes when the need ends, including on `run.outcome_seen` for an unseen
failure and on a `run.review` event that sets `later` or `accepted`. A
review `ready` gets one silent, low-urgency notice per entry into `ready`,
counted in the badge; an unseen failure of a session that already ended gets
one outside it.
It also shows watch notices; see [Watches](#watches).
On `room.mention` and `member.access`, when it connects, and, while it shows
one, on `run.archived` and `run.deleted`, it reads the member's
[mentions](#mentions) from `attention.list` and shows each unseen one once, by
its `first_message_id` or else `message_id`, in push's words. They count
toward the badge, close when seen anywhere, and stay through a lost
connection, so a reconnect alerts only for new ones. One older than a full list
stays too, since it may still wait. As for Assistant cards, a focused window
does not hold them back.
`cd desktop && node --test` runs `desktop/notify.test.js`; `make
test-scripts` includes it.
Clicking it pushes `?run=<id>` onto the page's history and dispatches
`popstate`, which `bindRouteToUrl` follows, so the session opens without the
reload that would discard an unsent message.

## Sign-in screen

`src/routes/onboarding/sign-in.tsx` is the first screen, and it fills the
window: `App` shows it instead of the shell while the local gateway links
no server (`link.status` answers `server_configured: false`), for
**Link another server** (`?page=onboarding` with `link=another`, from the
profile menu, Settings › This computer and the connection error page), and
for a join or claim link the shell hands over. On the desktop a bare
draggable row along its top holds the window controls; once a server is
linked the row also holds **Back**, which forgets a handed link and returns
to the board, or to the error page behind it. Every state shares one
column, at most 28rem wide, which starts 20vh from the top (12vh on a
phone) in every state, so the logo keeps its place from the button through
the server list. The column opens on the Cloudfield lockup, `cloudfield-logo-small.svg` at 200px wide: an image in
the dark theme, a mask in `text` in the light one. The box carries
`data-splash-target`, which the [launch splash](#launch-splash) lands on.

Signed out it shows **Sign in to Cloudfield**, one line, **Use your GitHub
account to find your servers.**, and one primary button, **Sign in with
GitHub** with the GitHub mark. A handed link replaces the line: a join link
says to sign in with the GitHub account the invitation names, a claim link
that claiming makes you its admin. The button runs the gateway's GitHub
sign-in (`src/routes/onboarding/edge-link.tsx`), which keeps the device
token: it opens the sign-in page, then the line says `Enter this code in
your browser.` over the code in `text-stat`, a primary **Copy code** and a
secondary **Open sign-in page**, `Waiting for you to confirm the code` while
it polls `edge.status` every 2s, and a quiet **Cancel** back to the button,
which calls `edge.login.cancel` so the gateway stops polling and the code
signs nothing in.
A sign-in already pending when the screen opens resumes. Errors, from
`edge.login`, a failed sign-in or a sign-in another window replaced, show
word for word, muted, in a failure callout titled `Sign-in did not
finish.` above the button, which then reads **Sign in again**; a saved
sign-in the edge revoked is titled `Signed out.`. While no server is linked, the screen asks
`link.status` again whenever the window gets focus, so a link made from a
terminal moves it on to the wizard.

When the state changes because of a control the person used, focus moves to
the new state's primary control: **Copy code** after
**Sign in with GitHub**, and the sign-in button after **Cancel** or a
sign-out. `Waiting for you to confirm the code` is a status region that stays
mounted through every state, so screen readers announce it.

Under the column, at the bottom of the window, the sidebar's
[notice row](#update-prompts) shows whenever it has a line, such as
`Cloudfield <version> is available · Update`; **Update** opens the same
**Updates** dialog as in the app. An out-of-date desktop app can be why
signing in fails, so it can update before signing in. The row sits outside
the column, so the logo stays where the splash lands it.

Signed in, the headline becomes **Your servers** over `Signed in as
@<login>` with the account's avatar and a quiet **Sign out**, which calls
`edge.logout` for that edge. That revokes this computer at the edge, which
cuts every saved link through it (each `link.status` link carries its
`edge_url`), so **Sign out** first asks, with **Sign out** and **Cancel**:
`Signing out disconnects <server> on this computer until you sign in
again.` when the server this computer is on goes through it, `Signing out
disconnects the servers this computer reaches through <edge host> until
you sign in again.` when other saved servers do, and `Signing out
disconnects <server> and the other servers this computer reaches through
<edge host> until you sign in again.` when both do. `src/routes/onboarding/servers.tsx` lists
the servers `edge.servers` reports in one `InsetList`, each row with a status
mark (the Check in a ring in `state-done` online, a muted Zz offline), its
name (muted offline), its role and Online or Offline, and its action. A
server the edge marks `invited`, one the account joins by signing in, says
`Invited as <role>` instead and sorts first, after a link's row; the rest
keep the edge's order.

- **Open** on a server the edge lists. The edge supplies that server id,
  and an edge that lists a false id could send a first link to another
  server, so the row first unfolds `Anyone can name a server <name>; its
  ID proves which one it is. Ask the person who runs it to read you the ID
  their server shows, and open it only if it matches:` with the id and a
  copy button, then `They run:`
  over `sudo aether-server edge status` in a copyable block, and links (`edge.link`, which pins the host key the id
  derives from) only on **Trust and open**, which takes the focus;
  **Cancel** folds it and gives the focus back to the row's **Open**. The
  server this computer already links opens the board without a link.
- **Join**, the primary button, on a server the edge marks `invited`. It
  unfolds the same check, ending `join only if it matches:`, and joins with
  **Trust and join**: `edge.link` with the id alone, which the server
  accepts for the account its invitation names. Under the buttons a muted
  line says `Have an invite link from them? Paste it below instead; it
  skips this check.`
- **Join** on the row of a join link, named by the listed server it
  invites to when the edge lists it, else by its server id, with the role
  and `Invite link`, and no mark until the server is the account's. It sends the link to `edge.join`, which admits the device at once and pins the host
  key the link's server id derives from.
- **Claim** on a claim link's `Your new server` row (`Claim link · makes
  @<login> its admin`). It sends the code to `edge.claim` through the edge
  the link names; the gateway pins the host key the code's server id
  derives from.

A server the account is invited to that the edge does not mark shows
**Open**. For an invitation that links the account to an existing member, or
one from a server older than the mark, the server's refusal asks for the
invitation's link; on an edge older than the mark, **Open** joins a server of
this release as **Join** does. **Have a link to a server?** (placeholder
`Paste an invite or claim link` in the UI font; a pasted link shows in the
code font) takes either link, or a bare claim code, and **Use link** turns it
into that row; anything else answers `That is not a claim or invite link.` A
claim link naming another edge than the
one signed in to moves the sign-in there, as a handed one does. With no
servers and no link a bordered box the list's width replaces it, with one
muted line, `No servers yet. Ask the person who runs your server to invite
@<login>, or set up your own below.`, and the **Set up your own server**
disclosure starts open. It shows the install command (`--role server`),
that setup prints the claim link, and `sudo cloudfield-server edge
claim-code`, each command on one line in a block that scrolls sideways
beside its copy button. A pasted link folds it, since the link's row is
what to use next.
When `edge.servers` sets `identity_stale`, the same bordered box says `You
have an invitation to a server. Your GitHub sign-in is over 24 hours old,
so sign in again to see it.` above the list, if any, with **Sign in
again**, the primary button, which starts the sign-in. It replaces the `No
servers yet` box, and **Set up your own server** stays folded.

A link's refusal shows on its row word for word, including the
`device-pending` text of a server older than this release; nothing retries
by itself. `join-wrong` adds **Sign
in with another account** and `identity-stale` **Sign in again**, which
start a new sign-in on the same screen; `not-signed-in` and
`token-revoked` return to signing in with the refusal above the button. A
row stays busy until the dashboard moves: success forgets the handed link,
reconnects and routes to the wizard, which opens at Repository. A join or
claim that could not move the clone's `aether` remote shows the gateway's
`remote_error` as an error toast; the link stays. A gateway without
`edge.join` or `edge.claim`, such as the Android app's Tailscale-mode
dashboard, shows a handed link and the `aether link` command to copy
instead. Signed in to more than one edge, the screen asks whose servers to
list first; an edge's retiring notice shows as a callout, and a retired
edge shows no list. Linking by address is a gateway verb this screen does
not offer.

## Onboarding wizard

`src/routes/onboarding/` is the guided first-session path: three steps under
one header, **Repository**, **Agent** and **First session**. Signing in comes
before it, on the [sign-in screen](#sign-in-screen). The header is the view's
`PaneHeader` with the steps as numbered chips in its right-hand slot; there is
no step counter or second header. Remote import, server-side agent setup and
configuration do not require a clone or SSH identity on the browser's
machine. Only the local clone controls
require local capabilities, and their hosted replacement names the exact
desktop/CLI handoff. Each step's action row holds its filled button, so on a
phone the top bar's **New session** is an icon throughout onboarding.

Each step is a file: `repository-step.tsx`, `agent-step.tsx` and
`first-run-step.tsx`, all built on
`Step` from `layout.tsx`, which draws the step's `<section aria-label>`, its
title and lead line, and the sticky action row. Git identity is
`git-identity.tsx`, a form rather than a step. The shared
`workspace-create.tsx` and `workspace-repository.tsx` components keep initial
and later workspace setup on the same paths; local linking is `repo-step.tsx`.
The Agent step and the **Agents** page share `src/components/agents/`.

Navigation is two levels: the step index, and one sub-screen name owned by
whichever step has sub-screens. The Agent step owns all of today's - an
agent's setup, named by the agent, **Add agent…** (`@custom`) and the GitHub
connect screen (`@github`) - and the wizard holds the name, so **Back**
closes an open sub-screen first and leaves the step only from the step's own
screen. A step with sub-screens takes them as `setup` and `onSetup` rather
than keeping them in its own state.

The wizard passes a **Back** action to each step. While a local clone form
is open, its **Cancel** closes it. Returning from Agent preserves the selected
workspace and repository state; changing workspaces never applies the
previous workspace's link or Git result.

In the step header, every step the member has already reached carries a check
(a dash for a skipped Agent step) and is a button that jumps to it, forwards
as well as back, so walking backwards does not strand them on a step they
cannot leave. The current step and the ones never reached are inert text.
Leaving the wizard keeps its progress, and **Settings › General › Open
guide** reopens it at the furthest step reached; only finishing First session
starts it over.

Git identity is the name and email the member's commits are authored as,
saved on the server with `member.git` by **Save identity**. Repository shows
it after the workspace choices; with a workspace chosen, `WorkspaceRepository`
takes it as children and shows it above the Continue row. Where the gateway serves `git.identity` it prefills
them from this machine's own `git config`, without overwriting a field the
user has typed in; what the member already saved wins over both. Moving on
without saving leaves the server's fallback in place, so it never blocks the
wizard. See [teams.md](../docs/teams.md) for what the identity does once it is set.

Repository's first line defines the word: a workspace is one repository and
base branch, and the sessions started from it. With no workspace chosen it lists
the member's workspaces with **Use** and, for an admin whose gateway serves
`workspace.import` or `workspace.add`, the shared **Add a workspace** choices.
**Add GitHub repository** leads when its methods are available on either
gateway; manual remote import and local-clone creation remain alternatives.
After explicit GitHub revision acceptance, onboarding continues to Agent.
A member who cannot add one and finds
none gets **Ask an admin to add a workspace** and **Continue to Agent**,
because Agent setup does not depend on a workspace. A collaborator on a
server with workspace access gets **Ask for workspace access** instead, with
**Check again** beside **Continue to Agent**, which reads the list again and
is disabled while it does; a failed read shows its error and retry only. Once a workspace is chosen
the step shows it as one row with **Change**, followed by the same repository
controls as workspace settings: remote source, publish destination and
optional local clone.

**Link local repository** opens the local path form; its path must be
absolute, accepting a leading `/`, a drive letter or a UNC prefix. The field
offers folders `link.status` already knows: the current clone and named
profiles as a `datalist`. In the desktop shell it also gets a **Choose
folder** button, which opens the native directory dialog through
`window.aetherDesktop.chooseFolder`, writes the answer into the field and
clears any error the last attempt left; cancelling leaves both alone, a dialog
that fails puts the shell's own error under the form, and the whole path form
waits while a dialog is open, because a chooser that is not modal to the
window leaves it live. On Linux the shell gives up once the window has held
focus for 10s and puts its error under the form; a folder picked after that
fills the field unless it was edited or the step moved on since (see the
bridge paragraph above). On a shell built before that, leaving the step and
coming back is the way out of a chooser that died without answering. Typing
stays the fallback, because a browser tab has no dialog and a shell built by
an older `cfd gui build` has no method.

The step adds the `aether` remote (`link.repo`) and then seeds the workspace:
where the local gateway serves `repo.push` it shows a **Push now** button.
The gateway compares the clone's base branch with the workspace's copy before
pushing and answers with one of four states, so the second member to join a
workspace reads what happened instead of git's `! [rejected] main -> main
(fetch first)`.

Local-only workspaces retain **Push now**, **Fast-forward my clone**, daemon
base pushes and direct base writes. A mirrored workspace owns its base on the
server and rejects direct base writes; session branches can still be pulled.
The dashboard withholds base push controls while an administrator's source
status is unresolved or identifies a mirror. Configuring or fetching a source
never silently authorizes its candidate.

When `link.repo` answers an `origin`, the connected line adds `Sessions push to
<origin>`: the upstream a session pushes to, the same one `cfd link --repo`
prints. That push destination is separate from the Source control read source.
A link that recorded none says nothing about one.

`pushed` names the branch that landed; `up-to-date` names the commit the
workspace already has. Both keep git's output in a "What git did" panel,
open on arrival because `Everything up-to-date` and `[new branch]` are both
success and mean different things, and Continue moves on.

`behind` means the workspace is ahead. The step names both tips and offers
**Fast-forward my clone**, which runs `repo.fast-forward` and then reports
the new tip, whether that branch was the checked-out one, and whether the
working tree is dirty. The panel then shows both outputs in the order git
produced them: the comparison's fetch, then the fast-forward. `diverged`
means both sides moved on: the step names both tips and offers the fetch,
log, rebase and push commands to resolve it by hand, copyable as one block,
with no fast-forward button, because Cloudfield never force-pushes.

Both states keep **Push now**, which re-compares - the thing to do after
resolving by hand - and both take away the copyable `git push -u aether
<branch>`: it is the command that produced the rejection this comparison
exists to replace. That command stays only where it is the right one, which
is a clone the workspace has not moved past: before any push, after one that
failed, and after one that landed. A refusal keeps the user on the step with
git's own output in a monospace block. The three outcome panels - behind,
diverged and the fast-forward result - are `aria-live="polite"`, because they
appear without a page change.

The branch is the workspace's base branch, so a workspace created with
`--base` seeds the branch its sessions fork from. When `repo.push` is unavailable,
the step shows only the copyable command.

Link, push and fast-forward always carry the selected workspace ID. Each
server profile has one current clone, not a clone per workspace. The UI
rechecks `link.status` on entry, focus and before Git mutations; a remembered
connection for a different current clone must be linked again. The gateway
also checks that the clone's `aether` remote names the requested workspace.

What the step settled - the clone path, the remote the gateway wrote,
git's push answer, and the fast-forward once one has run - lives on the UI
slice as `onboardingRepo`, not in the component. Each answer is written onto
the record as it stands in the store rather than the one captured at render,
so a push and a fast-forward started from the same screen cannot lose each
other's result. Each answer also carries the clone it ran against. A member
who re-points while a request is in flight has that answer - and its error -
dropped rather than merged onto the repository that replaced it, and the new
form starts with its own push button rather than the old request's spinner.
A member who picks another workspace keeps the answer on the record it was
issued for, and the step, which shows only the record matching the selected
workspace, never renders it against the workspace that replaced it.
Returning to the step shows that connected
repo with **Use a different repository** to go back to the form, prefilled
with the old path; a blank form there would ask again for a remote that
already exists.

The UI slice persists the resume point, furthest step reached, selected
workspace, source choice, connected repository and First session draft. Finishing
the wizard or navigating away clears these fields. Steps are stored by name
rather than position, so inserting a step never
relocates someone who is mid-wizard. The persisted state is versioned, and one
migration in `web/src/store/index.ts` covers every older shape: versions 0
through 2 stored the resume point as an index, so those numbers are read back
as the steps they named; versions 0 and 1 stored a Repository answer this build
cannot use - version 0's predates the comparison states and version 1's carries
no link id - so it is dropped rather than rehydrating a blank panel; and
no version before 4 has a furthest step, so the resume point becomes it, or
the first backward jump would turn every later step inert. Versions before 8
named the six steps of the old wizard; each maps to the step that absorbed it
(Link and Git identity to Connect, Workspace to Repository, Agents to Agent).
Versions before 15 could stop on Connect, which became the sign-in screen
ahead of the wizard, so a walk saved there, or on Link or Git identity,
resumes at Repository. Anything it cannot place starts over. Repository without a workspace opens on
the workspace list; Agent never needs one; First session without one says so and
offers **Choose a repository**, or, for a collaborator with an empty live list
on a server with workspace access, asks for access and offers **Check
workspace access**.

Hydration reads `link.status` first for a local gateway. A linked machine with
no in-progress workspace is marked onboarded on initial hydration. An
unlinked local gateway shows the sign-in screen and routes to the wizard
behind it. Hosted onboarding
also resumes after reload when its saved workspace still exists, even after
the first import. A linked clone must not erase a resumed wizard's workspace
or draft, and a reconnect must not redirect navigation.
Authorized session deep links take precedence. Completing the final step or
navigating elsewhere marks the UI onboarded and clears wizard state.

The Agent step opens with the agent list, **Add agent…** and the extras
described under [Agents](#agents); each agent's setup starts with the
Standard and Enhanced choice. Its primary action is **Continue** once any
agent is installed; before that the **Set up** of Claude Code, else Codex,
else the first agent is the filled button, with **Skip for now** beside Back. A skipped Agent step shows
a dash in the step list instead of a check. On a phone the setup
sub-screen's Back row scrolls with the page rather than sticking over the
cards. A gateway that cannot
install agents says to run `cloudfield agent add` from a terminal instead.

First session is the launch form, not a copy of it: `RunFields` in
`src/components/launch/run-fields.tsx` renders the **New session** dialog's
own `TaskField`, `AgentField` and `AgentOptions` over `useAgentChoice`, so
the task, the agent picker and the
**Mode** control follow the same rules - task optional except for
Background, a mode the agent cannot use disabled with its reason. The persisted
draft's agent wins the first pick, then the most recently remembered launch
default, which the Agent step's **Done** or **Run** just set. With nothing
installed the step drops the form, says **No agent is installed yet** and
offers **Set up an agent**, which jumps back to Agent. A failed `agent.list`
shows the server's error with **Retry**, because a gateway that could not
answer is not the same fact as an account with nothing installed. Launch
sends `mode` unless it is Standard and records it with `rememberLaunch`.

Before enabling **Launch**, the step checks the selected workspace's base
through `files.tree` where available and reads available mirror status for
every role. A mirrored workspace must have a ready source and an accepted
commit. Missing branches, pending authorization and source errors show as
**The base branch is not ready** with **Check again** and **Review
repository**. Empty workspace creation is not source readiness. The server
rechecks permission and source policy at launch. One line says what happens
between **Launch** and the first output: the container starts, the image is
pulled the first time the server uses it, then the agent starts, about 5 s
more in Enhanced. The fake agent is documented in
[quickstart.md](../docs/quickstart.md#prove-the-plumbing-without-an-agent-subscription),
not on the step.

## Update prompts

The dashboard tracks three update targets: the **server**, **this client**
(the CLI binary running `cfd gui`) and the **desktop shell**.
`src/store/updates.ts` derives each target's state from the store:
`up_to_date`, `checking`, `check_failed`, `available`, `required`,
`scheduled`, `channel_wait`, `applying`, `restarting`, `ready_to_restart`,
`failed` or `rolled_back`. Every surface below renders from those states:

- the sidebar notice row, which the [sign-in screen](#sign-in-screen)
  also shows,
- the **Updates** dialog (`UpdateCenter` in
  `src/components/update-banner.tsx`, mounted by `AppShell` and the
  sign-in screen),
- the required-update gate (`src/components/update-gate.tsx`, mounted by
  `App`),
- **Settings › Server**.

The client row lives in `src/components/cli-update-banner.tsx`. The pieces
the rows share are in `src/components/update-banner-shared.tsx`. Versions
compare with `src/lib/version.ts`, which follows `internal/selfupdate`'s
semver precedence:

- numeric prerelease identifiers order numerically;
- a `git describe` tail ranks just above its tag;
- an unparseable version (`dev`, a bare commit) is never behind.

That order decides only the dashboard's own comparisons, and only when a
side reports no signed build. When the client and the server both report
one (`cli_build` in `update.check`, `build` in `server.info`), the notice
that the server is older than this client (`serverTooOld`) orders by
`(build, hotfix)`, as the server's client gate does, so a beta promoted
from a nightly is not older than that nightly.

- **Release channel.** **Settings › Server** has a **Release channel**
  section (`src/routes/settings/release-channel.tsx`) with Stable, Beta and
  Nightly pills, shown once `server.update_status` names a `channel`. Every
  member sees the current channel; only a super admin gets the pills.
  Picking Nightly always asks **Switch to nightly builds?** first. Picking
  Stable or Beta runs `server.release_channel_set` with `dry_run`, and when
  the answer says `wait` (the running build is above that channel's newest),
  or the channel's newest release could not be read, shows **Switch to
  beta?** with the running and target versions and builds, or the dry run's
  `target_error` verbatim. Anything else saves at once. Saving installs
  nothing; a pending update the new channel does not take is cancelled and
  the section says so. A server error shows as it came. On a nightly or beta
  server a super admin also sees the newest beta, with the days since it
  was cut, and the newest nightly, from `channel_pointers` in
  `server.update_status` (each present only when the last check verified
  that pointer, and absent after a restart until the first check). Each has
  a **Promote** link to
  `https://github.com/3xDevOps/cloudfield/actions/workflows/promote.yml`. The
  link only opens that page; its Run button promotes.
- **Automatic updates.** The same section has an **Automatic updates** row
  (`src/routes/settings/auto-update.tsx`), shown once `server.update_status`
  carries `auto_update`: **Off**, **When idle** and **As soon as released**
  pills for a super admin, the current value as a badge for everyone else,
  and under it what the current value does, including how often the server
  looks for a release: every 6 hours under Off, every 5 minutes otherwise
  ([install.md](../docs/install.md#automatic-updates)). Off and When idle save at
  once with `server.auto_update_set`. As soon as released first asks
  **Update as soon as a release is out?**, which lists what a person with a
  running session meets during an update: agents keep working, except one
  the server cannot reattach to (an Enhanced turn stops, a Background task
  can be sent again to a new session); a message sent in the instant of
  the stop can end *Turn interrupted* and is sent again; the server waits for sessions that
  are starting, waking or reopening, looks again once the release has
  downloaded, and puts the update back when one is starting then;
  attached terminals disconnect and the dashboard reconnects its own; SSH
  connections into sessions are cut, and what ran in them is gone;
  `cfd sync` stops; from that look until the server is back, a
  launch, wake or reopen that arrives is refused, and a launch that may
  wait for room is kept once its base is captured and starts on the
  updated server, while a caller whose connection the restart closes first
  sends it again, and a session that reaches its usage limit in that window
  is not moved to another account; every older app and CLI must update before it
  connects again; a release that fails to start is rolled back, and when it
  changed the database the rollback restores the copy taken as the update
  began, so everything stored since, including what sessions reported, is
  lost, and the rollback's error says how long that was; and how often:
  on nightly, *at most about once an hour* published, and the server
  *restarts about that often*, within 5 minutes of each nightly, more when a
  nightly is built by hand or a release is rolled back. On a server that
  follows nightly the dialog's first line adds *This server follows nightly,
  so it restarts up to about once an hour*, and its last item that *each
  restart cuts attached terminals and refuses launches for a moment*. Once saved,
  the row keeps the same list under **What an update interrupts**. When
  turning it off cancels the update the server had scheduled itself, the
  row says so. A save applies the server's answer at once: the setting,
  the retired update, and no prompt unless the setting is Off. When the
  status read after it fails, the row says the setting was saved and shows
  that read's error. From the save until that read answers the pills are
  marked busy (`aria-busy`, `aria-disabled`) and keep focus. The arrow keys,
  Home and End move between the pills without choosing; Space or a click chooses, so
  passing a choice saves nothing. Cancelling
  or closing the question returns focus to **As soon as released**.
  Settings search offers the row under the same condition. A server that
  updated itself before the setting existed
  shows a super admin a note there, *Automatic updates are now off: this
  server no longer updates itself when idle.*, with no pill selected
  until one is chosen; choosing any, Off included, ends the note. In the
  Updates dialog the note's choice stays after it, with the setting's
  meaning and what the save said, until the dialog closes. To turn
  automatic updates off, pick **Off**.
- **Channel wait.** While `server.update_status` reports `channel_wait`, the
  server row says the server stays on its build, with both builds, until the
  channel reaches it, instead of "up to date" or an offer. An update the
  server scheduled itself (`pending.by_server`) reads "Scheduled by the
  server".

The server always comes first. It updates before its clients, and a server
that runs a newer release than a client refuses that client
([install.md](../docs/install.md#upgrading)).

- **The reads.** `src/components/update-checks.tsx` is mounted by `App`, so
  it keeps running behind the gate. It reads `update.check` from the local
  gateway and `server.update_status` from the server at these times:
  - on mount;
  - on a timer of 30 minutes ±10%, so dashboards opened together do not
    check together;
  - on window `focus` and `visibilitychange`, at most once a minute.

  `server.update_status` is read again after every reconnect, and whenever
  `server.info` names a different version. A reconnect that finds an update
  in flight (`preflight`, `applying`, `restarting`, `verifying`) re-reads
  the status every 3 seconds, up to 20 times, so a server that came back
  verifying is seen to reach `applied` instead of timing out. The timer and
  focus reads skip the status while the stream is not live, or while the
  newest status read is still out. Nothing is read while the window is hidden,
  except in a desktop shell that can notify: there the reads run in the
  background too.

  The CLI and shell rows come from `update.check`, because the dashboard can
  update only the machine running `cfd gui`. The server row comes from
  the server's own background release check. Any member may read the
  server's status.

  Reads of each kind are numbered, and only the newest one's answer is
  written, so a click supersedes reads already out and an older status
  cannot overwrite a newer one. A status read also counts the
  `server.update` frames applied while it was out; when one landed, it
  asks again, since its answer may predate that frame. A frame that needs
  the status starts a read unless the newest one is still out, since a
  superseded read writes nothing. The periodic read
  stands down while an install runs, so it cannot rename the release the
  row names.

  A failed read is recorded, not swallowed. The last good answer stays on
  the store, so an offer already on screen does not vanish. The error shows
  wherever the target has nothing better to say, even over an older status.
  The server counts as up to date only when its status names a latest
  release. When the gateway's release
  lookup fails, `update.check` answers with `cli_error`; that is a failed
  check too.
- **Check for updates.** **Check for updates…** is always in the sidebar
  footer menu and in **Settings › Server**, and **Check now** is in the
  dialog footer. The desktop shell's **Check for Updates…** menu item runs
  the same check. It:
  1. clears the dismissals;
  2. opens the dialog;
  3. reads `update.check` and `server.update_status` with `refresh: true`.

  The server runs its release check there and then, and the gateway skips
  its cache. The check always answers. With nothing to update, the dialog
  says *You're up to date (vX). Checked HH:MM.*, and each row says the same
  for its target; an out-of-date desktop app withholds that line. A check that failed shows the error verbatim:
  - *Could not check for a new Cloudfield release.*
  - *The server could not check for a new release.*
  - *Could not read the server's update status.* when the status read
    itself failed.

  Settings › Server shows the same error under **Version**, and its button
  reads **Check now**. The **Version** row otherwise shows the notice
  row's line below, without dismissals and without the automatic-updates
  note, which has its own row; it names a newer server release to every
  member whether or not the server prompts for it, and says *Up to date*
  only when the server's own check says so, never from a current client.
- **The notice row.** The sidebar shows one line, linked to the dialog by
  **Update**. In priority order:
  1. *Server update scheduled*, linked by **Details**, while an update
     waits, then *Server update in progress, terminals reconnect briefly*
     while it downloads and restarts;
  2. for super admins, *Server update to X failed* or *The server update
     was rolled back*;
  3. for super admins, *Server update available*, with *Server X is
     available* as its tooltip and as the text a screen reader reads. This is the prompt of a
     server whose automatic updates are off: one line per release
     (`status.prompt`), on every page, until that release is applied,
     declined or replaced by a newer one, or the super admin dismisses it
     in the dialog on this browser. A cancel of that release ends the line
     at once, unless the cancel says why (turning the setting off, a
     channel change, or a decline the server could not record), since
     those decline nothing. A server that updates itself, has its checks off
     (`CLOUDFIELD_NO_UPDATE_CHECK`) or cannot update itself sets no `prompt`
     and gets no line; the dialog and Settings still show its release.
     Members of a server with the setting get no line. Nothing prompts
     while `server.update_status` is unread, or its read failed. A server
     from before the setting (no `auto_update`), or one that answers the
     method as unknown, gets the line whenever it is behind, and its
     members get *Server X is available, ask an admin*. On a phone the line
     is in **More**, whose tab carries a short peach stroke while there is one and adds
     the line's whole sentence to its name, as in *More pages, Server 1.3.0
     is available*;
  4. for super admins, *Auto-updates are now off*, linked by **Choose**, on
     a server that updated itself before the setting existed, until one
     chooses. A release prompt outranks it; the dialog its **Update**
     opens shows the note above the server's row;
  5. *Update to Cloudfield X failed* or *Cloudfield X is available*, but
     not while `update.check` reports `server_first`: the gateway refuses
     that install until the server updates;
  6. *The desktop app is out of date*.
- **The dialog lists the server first.**
  - **Admins** get the server's version, the latest release and the
    release notes link. What else the row offers comes from
    `server.update_status`:
    - *capable*: **Update now** and **Update when idle**. Update now opens
      a confirm dialog. It counts the sessions active in this member's own session
      list, using the server's definition of busy: a paused session and one
      parked at needs-attention do not count. The dialog says what the
      restart costs: sessions keep going because the server reattaches to
      their sandboxes, and attached terminals reconnect on their own. The
      confirm calls `server.update` with `when: "now"`. Update when idle
      sends `when: "idle"`, and the row becomes *Server X is scheduled.
      Scheduled by <member>, applies when no session is active.*, with a
      **Cancel update** that sends `when: "cancel"`. A scheduled row also names
      what the update is still waiting for (`status.waiting`), because a
      live terminal attach holds it back the same way a working session does.
      An update the server scheduled under As soon as released reads
      *Scheduled by the server, applies as soon as no session is starting.*
      and names only the sessions still starting. After the server took
      an attempt back, for a session that was starting or for room that
      writes under way have booked, a scheduled row under either rule
      says the earliest the next attempt is (`waiting.retry_at`), after
      any sessions still starting. Who
      scheduled it and the rule are the status's `pending` record for that
      release, ahead of the frame's, since the setting can change while an
      update waits; a frame's take-back reason is kept only while the
      pending update is for the same release under the same rule. Above the server's row, a
      server that updated itself before the setting existed shows the
      automatic-updates note with the three pills.
    - *not capable*: no buttons. The row shows the server's own reason,
      then the commands to run on the server host, each with a copy button.
      A server without `server.update_status` falls back to
      `update.check`'s `server_behind`.

    While the server is behind (its row says *available*, or
    `update.check` reports `server_behind` because the server's own
    release check failed), the client row adds *Update the server first,
    from its row above or with cloudfield server update; this client updates
    after it.* When `update.check` reports `server_first`, `update.apply`
    would refuse, so the client row drops **Update now**; a member is told
    to ask an admin to run `cloudfield server update`.
  - **Members** see *Server X is available.* and *Ask an admin to run
    `cloudfield server update`; this client updates after it.*, with no
    buttons. A failed update shows the server's error and says to ask an
    admin.
- **Server phases.** `server.update` events land on the `server` slice
  through `applyEvent`. They arrive once per workspace and once more from
  the RPC result, so the slice keeps the furthest phase of one update,
  never the last frame to arrive. The phases render as:
  - *preflight* and *applying*: *Updating the server to X…*, saying nothing
    has been replaced yet;
  - *restarting* and *verifying*: *Restarting the server on X…*;
  - *failed*: the server's error verbatim, then the manual commands;
  - *rolled_back*: *The server update was rolled back; it runs Y again.*,
    with the error.

  Once one update is `applied`, `failed` or `rolled_back`, a late
  `applying`, `restarting` or `verifying` frame for the same version is
  ignored. A *scheduled* frame with a `detail` is the server taking an
  attempt back (a session was starting, the server became busy, or the
  setting or channel changed during the download): it replaces any phase,
  the row reads *scheduled* again with *The server took the last attempt
  back: <detail>*, and the 10-minute timeout no longer runs. A *scheduled*
  frame without one never moves an update backwards.
  **Update now** and **Update when idle** clear the settled phase
  before they ask. A **Cancel update** result ends a schedule at once, ahead of
  the status read before it that still lists `pending`.

  `server.update_status` carries the same `phase`, `error`, `from_version`
  and `to_version`. A status still in flight seeds the progress after a
  reload. A status with a settled `phase` (`applied`, `failed`,
  `rolled_back`, `idle`) ends it, and so does, on an older server, a
  `server_version` at or past the version the phases were about.
  `failed` and `rolled_back` show only while the server is still behind
  the latest release and its status prompts for no other release; a
  prompt for a newer one is offered instead, and the row names the last
  attempt under it: *The last update, to X, failed:* with its error. A server whose phases stop for 10 minutes becomes
  *failed*: *The server did not finish updating to X within 10 minutes.
  Last error: …*, with the last error the status, the last attempt or the
  status read reported. Every phase is also a row in the activity feed,
  filterable as *Server updates*. A row the server caused itself ends with
  its rule: *Server update to X is available (automatic updates are off)*,
  *Server update to X scheduled for when no session is active (automatic
  updates: when idle)*, *Server update to X scheduled for as soon as no
  session is starting (automatic updates: as soon as released)*, *Server updated to X (automatic updates: as soon
  as released)*. The `available` phase is a prompt, not an update in
  progress, and never becomes the row's phase: it re-reads the status,
  which alone carries the prompt, so a frame replayed on reconnect cannot
  raise a line or a notification the status no longer has. A *scheduled*
  frame with a `detail` re-reads it too, for the new `waiting.retry_at`.
  The copies of one frame share a read, asked once more when a copy lands
  while it is out.
- **The client row is for everyone.** It names the new version and the
  running one, says what updating costs, and offers **Update now**, the
  release notes and a dismiss. Updating replaces the CLI binary on
  this machine and restarts the dashboard, which stops attached terminals
  and any running sync session; the sessions keep going on the server.

  What the button does is decided before the click, from `update.check`'s
  `install_method` (`docs/local-gateway.md`):
  - *direct*: the button and nothing more.
  - *admin-prompt* (macOS with a GUI session and a `cli_path` in a
    directory only root can write, such as `/usr/local/bin/aether`): the
    button, and before the click: *macOS will ask for an administrator
    password: {cli_path} is in a directory this account cannot write to.
    The dialog is labelled osascript, the tool Cloudfield asks
    through. Cloudfield never sees your password.*
  - *manual*: no button. The row shows `sudo` and the `update_command` the
    gateway reports (`aether update` when it reports none), with a copy button.

  When `update.check`'s top-level `can_self_update` is not `true` (a packaged or a
  development build), there is no button and no
  `cloudfield update`. One line names `target_version`, such as *This cloudfield cannot
  update itself. Install vX from its release page.*, followed by a link to
  that tag's GitHub release page. The link appears only when the tag has
  the `vMAJOR.MINOR.PATCH[-PRERELEASE]` form.

  `applyClientUpdate` in `src/store/updates.ts` runs the click, shared with
  the gate:
  1. It re-reads `update.check` with `refresh: true`. A fresh answer that
     finds this machine current installs nothing and says *Cloudfield vX is the
     newest release. Nothing was downloaded.* A fresh `cli_error` is the
     click's error, except on a gated client whose `target_version` is
     set: the server's release was found anyway, so the install goes on.
  2. It calls `update.apply`. While a desktop-app rebuild runs, it polls
     `update.status` every second.

  The outcome stays on the store, so the row keeps saying what happened
  after the re-checks report this machine as current:
  - the paths replaced;
  - the `restart_command` for a co-located `cloudfield-server`;
  - a rebuild still running, or its real error with `cloudfield gui build`.

  A `403` answer means the macOS dialog was cancelled or the password
  refused: *Update cancelled, nothing was changed.*, muted, with the
  gateway's words, and the button comes back. Any other refusal is
  rendered verbatim. A failure or cancel is about one release: a later
  check that names another one clears it and offers the new release.

  When the gateway reports the CLI as `packaged` (the Android app), the
  client row and its notice are gone. The dialog says *Updates come from
  the Android app: install its new version to update Cloudfield.*, followed,
  when a newer release exists, by *Cloudfield <tag> is released; the app's
  banner says when and where to update.* The app's own banner is the
  notice ([install.md](../docs/install.md#android-app)).
- **The required-update gate.** The gate replaces the whole dashboard while
  this client is gated:
  - after any call answers `-32005` or HTTP 426 (`onUpgradeRequired` in
    `src/lib/api.ts` hears every one);
  - after the events stream's subscribe ack does
    (`{"ok":false,"code":-32005}`);
  - when `update.check` reports `client_update_required`.

  `App` renders the gate ahead of `ConnectionError`, because a gated client
  is refused everything except `server.info` and `server.update_status`.
  The hydration retry and the event stream stop for good, since every
  retry would be refused the same way.

  The reverse direction is `ServerTooOldBanner`: when the server release
  is older than this client's (release cores compared, so a source build of
  the same release does not count), `App` floats *This server is older than
  this app*, the versions and `cloudfield server update` over the mounted
  shell. The check can answer while a form is half filled, so the warning
  never replaces the shell or takes focus. The server version is whichever
  was read last: `server.info` on a hydration, or the live server half of
  a later `update.check`, which writes it back into `info` unless a
  hydration replaced `info` while the check was out. The server
  refuses nothing in this direction, so **Continue anyway** dismisses it for
  that pair of versions (`aether.server-too-old-continued` in `localStorage`),
  so a reload or a killed WebView does not bring it back until either
  version changes. It is only reachable where
  `update.check` is: the local gateway, which includes the Android app. The
  server gateway serves a dashboard built into the server itself.

  The gate cannot be dismissed. It is a region labelled by its heading,
  which takes focus when the gate appears. It shows the server's own
  message once, which names both versions, and the `min_client_version`
  the server accepts. **Update now** runs `applyClientUpdate`. While gated,
  `update.apply` installs the server's release, named by `update.check`'s
  `target_version`, not the latest one. An empty `target_version` means no
  published release matches the server; the click then installs nothing
  and shows that error. Progress, the real error and a cancelled
  administrator prompt share one status live region. The manual command
  (the gateway's `update_command`, with `sudo` before it for a *manual* install;
  `aether update` when the gateway reports none) is
  chosen by the dashboard; the `command` a -32005 carries is ignored, so a
  server cannot choose what a member pastes into a terminal. It is
  followed by what makes it take effect: *Then restart `cloudfield gui` and
  reload this page.* (with the `useCommandName` name in place of `cloudfield`), or in the desktop shell *Then quit and reopen the
  desktop app.*, because the running gateway keeps the binary it started
  with. A client that cannot update itself gets neither button nor
  command, only the line and release link the client row shows; a
  *packaged* one (the Android app) reads *Updates come from the Android
  app: install its vX release to update Cloudfield.* What follows a finished
  update depends on the gateway:
  - under the desktop shell, the gateway relaunches and the page comes
    back on the new version;
  - in a browser tab, the gate says *Cloudfield X is installed.*, says to
    restart `cloudfield gui` (by the same name), and offers **Reload**.

  A later `update.check` that reached the server (`server_version` set, no
  `server_error`) and reports `client_update_required: false` ends the
  gate with one reload, since the stopped stream restarts only on a
  reload. It reloads once per client version per tab session
  (`aether.update-gate-reloaded` in `sessionStorage`), so a server that
  keeps refusing leaves the gate up rather than looping.

  **Without a click.** `src/components/auto-update.ts` starts one automatic
  `applyClientUpdate` for each refusal when `update.check` reports
  `auto_apply`. Otherwise, and after a failure, the gate and its button are
  all there is, with `auto_blocked` above the button when the gateway names
  one. That button sends a plain `update.apply`. The automatic one sends this
  tab's id as `hold`, so the relaunch waits for `update.restart`. The page
  sends that once `safeToRestart()` is true, and asks once a second while the
  restart waits. That one function decides every case: the update is this
  tab's, its build is known to have worked, and nothing is unsent. A new case
  is a row in its table test (`src/components/auto-update.test.tsx`). The
  gateway's half is `mayRestart` in `internal/localgw/autoupdate.go`, because
  only the gateway knows a build's end while no page is open, and which other
  pages have unsent work: each says so with `update.unsent` while refused. The gate then says *Update ready. Restart to finish.* with
  **Restart now**. A page that finds a `held_update` follows it: its own to
  the end, another tab's with the button only.

  While an automatic update runs, the gate is titled *Updating Cloudfield*
  and leaves out the terminal command. An update that another gateway on the
  computer runs shows the same way (`installing`), then as installed
  (`installed`).

  `unsentWork()` counts the drafts, files and sends the stores keep, any
  field on the page with text a person typed (`src/lib/unsent.ts`), and an
  open dialog. A component whose unsent work lives only in itself registers
  it with `useHoldRestart` or `holdWhile`.

  When there is unsent work at the refusal, `updateBehindShell` keeps the
  shell mounted, because the gate would unmount the box that holds the text.
  The update runs under a callout (`src/components/update-callout.tsx`) with
  the same line and button, or the real error. The gate takes over once
  nothing is unsent, or at once when the server answers and `auto_apply` is
  false. A held update is followed even while the server does not answer. After the
  restart, `updated_to` raises one toast, *Updated to vX*. A rebuild that
  failed restarts nothing: its error and **Update now** stay.

  The way out is always there:
  - **Copy details** copies the versions, the message, the manual command
    and the last error;
  - **Reload**;
  - **Switch to <name>** for every other saved server, through
    `link.switch`.

  A dashboard served by the server itself is never gated. It reloads
  instead when the server comes back on a different version, since its
  pages are that server's build.
- **Dismissal is per version and it persists.** `dismissedUpdates` on the
  `ui` slice records which version was dismissed for each target. It rides
  the persisted preferences, so a dismissal survives a reload, and the next
  release shows the prompt again. A dismissal hides only an offer. A
  scheduled, applying, failed or rolled-back server update still shows.
- **Desktop notifications.** In the desktop shell, a newly available
  release raises one OS notification per target and version, through
  `desktop/notify.js`. It names the server release for an admin whom the
  server prompts, as the notice row's line 3 decides (a server from before
  the automatic-updates setting: whenever it is behind), so never before
  the server's status is read, and the client release otherwise, unless
  `update.check` reports `server_first`. It fires
  only while
  no app window is focused; in front, the notice row is the notice. The
  shell owns the record of what it announced, keyed `server:<tag>` or
  `cli:<tag>`, in `announced-updates.json` under Electron's `userData`
  directory: the gateway listens on a new port every launch, so the page's
  own storage would start empty each time. Clicking the notification opens
  the dialog and runs a check.
- **The desktop shell has a prompt of its own.** The SPA ships inside the
  CLI, but the Electron shell around it is whatever `cfd gui build`
  last installed. The shell's `package.json` carries the complete CLI
  version beside its npm-valid version, and the install records the CLI's
  executable path in `resources/aether-cli.json`.
  `desktop/main.js` starts the recorded binary ahead of `PATH` (unless
  `CLOUDFIELD_BIN` overrides it) and hands the build version to the renderer.
  `desktop/preload.js` exposes it as `window.aetherDesktop.shellVersion`.
  On a local gateway, a shell whose version differs from the capabilities
  version by release precedence raises *The desktop app is out of date.*
  with `cfd gui build`. Two builds of one tag do not count as
  different. A browser tab and a server-hosted dashboard have no local
  shell to compare. The prompt is independent of `update_available`: the
  CLI is usually current *after* an update that left the shell old.

  The bridge also carries `onCheckForUpdates` (the menu item) and
  `notifyUpdate`. On Windows and Linux, `controls.showMenu` opens the
  title-bar menu. All three are optional, because a shell built by an older
  `cfd gui build` lacks them.

## Keyboard and focus

Everything the dashboard can do is reachable without a mouse, and every control
a keyboard reaches draws the same focus indicator.

**One focus indicator.** `focusRing` in `src/lib/utils.ts` is the shared
outline utility. Every focusable primitive composes it, including
`SelectTrigger`, `SelectItem`, `Checkbox` and `CollapsibleTrigger`. Raw
buttons, links, menu items, dialog close controls and resize handles use it
too. Controls that fill a scroll container use the inset variant so the
outline is not clipped. Keyboard outlines appear immediately, without a
colour transition, and focus remains on a real control when a row or pane
changes. Verify focus, keyboard and accessibility as observable behavior, not
CSS class or source-string contracts.

**Only after Tab.** Browsers match `:focus-visible` after any key press
followed by a scripted focus move - Enter sending a message, a shortcut, a
dialog returning focus - so a control nobody tabbed to could wear an outline.
`index.css` redefines the `focus-visible:` variant to also need
`data-tabbing` on the root, which an effect in `App.tsx` sets on Tab and
clears on the next pointer press, and removes the browser's own
ring outside that state. Text fields keep the native rule, so a clicked field
still shows its outline.

It is an outline rather than a ring, for two reasons. Windows High Contrast
(`forced-colors: active`) discards box shadows, which is what Tailwind's
`ring-*` compiles to, and would leave the app with no focus indicator at all.
And `ring-*` already means "selected" on the member colour swatches, where a
focus ring in the same property could not be told apart from the selection.

The outline sits 2px outside the control, except where the control has no
room outside it: a row that fills its scroll container - a sidebar session, a session
list entry, a changed-file row, a board card - and a menu item, which sits flush
against its neighbours. There it is drawn 2px inside instead. An outline
outside a full-bleed row is clipped at both edges by the scroller, and padding
the container would inset the dividers that are meant to run edge to edge. The
inset has to carry the same variant as the token
(`focus-visible:-outline-offset-2`): a bare `-outline-offset-2` is one
pseudo-class less specific and loses at the moment the outline is drawn.

`MenuContent` and `DialogContent` suppress the outline on themselves:
each takes focus programmatically when it opens and has nothing to show for
it. Their contents are not the same case. A `MenuItem` takes real DOM
focus under Radix's roving tabindex, so it wears the outline like any other
control, keeping its `focus:` background as well. A `SelectItem` is that case
again: Radix moves DOM focus onto the highlighted option, so it wears the
outline inset like a menu item, and `SelectContent` suppresses its own for the
reason the other two containers do. A `CommandItem` suppresses the outline
too, and that one is deliberate: cmdk never moves focus to it at all, leaving
it on the input and tracking the highlighted row with `aria-activedescendant`,
so a background is all it has, and all it needs. It is the one row the focus
sweep is told to skip.

**One keybinding table.** `src/lib/keybindings.ts` lists every shortcut as `{
id, keys, scope, label, when? }`, with `keys` in
[tinykeys](https://github.com/jamiebuilds/tinykeys) syntax (`$mod` is Cmd on
Apple platforms and Ctrl elsewhere; a space separates the two presses of a
sequence). The table drives the handlers, the tooltips (`shortcutLabel(id)`)
and the shortcuts dialog (`?`, or **Keyboard shortcuts** in the sidebar footer
menu), which groups it by scope and adds the keys a focused tab strip,
splitter, Changes line, Files or terminal owns itself. Files answers
Ctrl/Cmd-P (**Go to file**) and Ctrl/Cmd-Shift-F (**Search**) anywhere on
the Files page, and in a session only while focus is inside its Files, so
the chat and a session's other tiles keep those keys; neither answers inside
a dialog. Alt+Z (**Word wrap**) answers only in the editor's text. It is
matched by its key code, as in VS Code, because on macOS Alt+Z types a
character (`Ω`, or `ż` on a Polish layout): the editor's text gives that
character up, and every other field, such as **Find**, a rename or the
Assistant's message, keeps it. `keybindings.test.ts` fails when two
bindings in overlapping scopes share keys, or one begins the other's sequence.

| Key | Scope | What it does |
| --- | --- | --- |
| `⌘K` / `Ctrl+K` | global | Open the command palette |
| `⌘Shift+P` / `Ctrl+Shift+P` | global | Open the command palette |
| `⌘B` / `Ctrl+B` | global | Show or hide the sidebar |
| `⌘Shift+Space` / `Ctrl+Shift+Space` | global | Open or close the assistant, from a field, an editor or a terminal too |
| `?` | global | Open the shortcuts dialog |
| `n` | global | New session |
| `u` | global | Open the next session that needs you |
| `j` / `k` | global | Focus the next or previous session in the sidebar |
| `g` then `b`, `l`, `a`, `f`, `g`, `e`, `,` | global | Go to Home, all workspaces, activity, files, agents, environment, settings |
| `[` / `]` | run | Show the previous or next session view in the focused tile: on a desktop its main views, Chat and Trace on an Enhanced session or Terminal and Chat on a Standard one; on a phone every view. Views another tab holds are skipped |
| `⌘.` / `Ctrl+.` | run | Show or hide session details |
| `c` | run | Message the agent: the session's Chat composer when Chat is on screen, else the focused tile's one-line field |
| `Esc` | run | Close the subagent inspector or the Side questions panel, else restore the tiles from maximize, else leave for the board |
| `⌘\` / `Ctrl+\` | run | Split the focused tile right; works from a field, and a terminal keeps `Ctrl+\` |
| `⌘Shift+\` / `Ctrl+Shift+\` | run | Split the focused tile down |
| `⌘1` to `⌘9` / `Ctrl+1` to `Ctrl+9` | run | Focus a tile by its place in reading order, from a field or a terminal too; with two or more tiles |
| `g` then `t` | run | Focus the next tile; with two or more tiles |
| `x` | run | Maximize the focused tile, or restore the tiles; with two or more tiles |
| `w` | run | Close the focused tab; with two or more tabs in the layout |
| `s` | run | Pick a session or view to add to the focused tile |
| `⌘Enter` / `Ctrl+Enter` | sidebar row | Open the session to the side of the focused tile |
| `⌘L` / `Ctrl+L` | browser | Focus the Browser's address bar, from anywhere in the session |
| `⌘R` / `Ctrl+R` | browser | Reload the page |
| `⌘[` / `Alt+←` | browser | Go back |
| `⌘]` / `Alt+→` | browser | Go forward |
| `⌘Shift+C` / `Ctrl+Shift+C` | browser | Annotate the page for the agent |
| `Enter` | composer | Send the message, or steer the running turn |
| `⌘Shift+Enter` / `Ctrl+Shift+Enter` | composer | Queue the message for after this turn |
| `⌘Enter` / `Ctrl+Enter` | launch | Launch when the New session form is ready |
| `1` to `4` | request | Pick that option of the focused Session request; Escape does not deny it |

A component answers its bindings with `useKeybindings(scope, handlers)`, which
pushes the scope onto the stack in `src/lib/key-scope.ts` while it is mounted.
The scopes are `global`, `run`, `browser`, `card`, `request`, `composer` and
`launch`; `card` is the board's `r`/`o` on the focused card, `request` the
option digits on a focused Session request, `composer` the send keys while
the Chat composer has focus and `browser` the keys of a session's Browser
while it is on screen. `launch` is the New session form's Cmd/Ctrl+Enter,
which the form answers itself in its keydown handler with `isPress`, so no
component pushes it. `Esc` is the session's, to leave it, and the table gives a
key to one binding; while a page is being annotated the Browser answers
`Esc` itself first and stops annotating instead. When a key matches in two live scopes, the
innermost wins. A binding without a handler does
nothing and is left out of the dialog: `n` is offered only to a member who
may launch, and a `g` destination only when the gateway serves it. A session's
keys are listed even from the board, where no session scope is on screen.
The tile area registers the tile keys and the one `Esc` in the `run` scope;
the focused tile's frame registers the view keys in the same scope, and an
unfocused frame registers none. The split keys are off while a tile is
maximized. A tile key says what it did through the area's live region, and
every shortcut stands down while a tile drag is in flight.

A dialog a shortcut opens has no trigger to return to, so `useReturnFocus` in
`src/lib/hooks.ts` records what had focus when it opened and puts focus back
there on close: New session (`n`), the shortcuts dialog (`?`) and every dialog the
palette opens. A palette command that opens a dialog hands the palette's own
invoker over (`handOverFocus`), so closing New session after `⌘K` returns to
where `⌘K` was pressed, not to the vanished palette input.

Two window listeners serve every scope. Chords (a modifier beyond Shift) are
matched while the event is capturing, so a terminal's own handler never turns
them into input. Single keys are matched while it bubbles, after Radix and any
component that acts on the key first have had their chance to mark it handled.

The single keys stand down whenever something else has the keyboard:
`keyboardBusy` and `inModal` in `src/lib/keys.ts` cover a text field or a
select, a live terminal or its focused history surface, an open menu or list
box, or an open dialog. A stray `n` typed at an agent has to reach the agent;
in history it does nothing. In a menu it is that menu's typeahead, and on a
select it jumps to the option that starts with it. The guard finds a select by
its `combobox` role, since the control is a button. **Settings > General >
Single-key shortcuts** (on by default, persisted with the other view
preferences) turns off every character key: `n`, `?`, `u`, `j`, `k`, `/` in
Settings, the `g` sequences and the board card's `r` and `o`. Escape and the chords stay
live. The `g` prefix waits 1.5s for the key that completes it, and any key
that goes somewhere else ends the wait.

A chord's own handler or its `when` decides where it stands down. The palette
chords cannot be mistaken for typing, and with the terminal holding the focus
and swallowing Tab they are the way out of a session. They stand down for a modal
rather than for anything that has the keyboard, through `inModal` and the
store flag that names the form the shell is hosting. They take the key from
the browser either way, so a stand-down cannot land the reader in the address
bar. `Mod+B` stands down like a single key, so a terminal keeps Ctrl+B for
tmux.

The Browser's chords are the host browser's own, taken from it only where
they are about the page. `Mod+L` answers anywhere in the session except inside a
terminal, a menu or a dialog, so Ctrl+L still clears a shell; the session frame
registers it, so it works before the Browser is on screen. Reload, back
and forward answer only while focus is inside the Browser (its page, its
address field or its toolbar); anywhere else the host browser or the desktop
shell keeps them. History uses the platform's keys, `⌘[` and `⌘]` on macOS
and `Alt+←` and `Alt+→` elsewhere, because Alt and an arrow moves a caret by
a word on macOS. Each handler prevents the default and stops the event while
it is still capturing, so neither the host browser nor the remote page, which
is sent every other key, acts on it.

That guard reads the event target rather than the document. Radix dismisses an
overlay from a capturing document listener without stopping the event, and
React commits the close in a microtask that runs before a window listener is
reached: asking the DOM what is open would find the dialog already gone and
let Escape both close the dialog and leave the session. The shell also stands down
on `defaultPrevented`, which is how Radix marks the Escape it just acted on.
The document is asked in one case only, by both guards: a key that landed on
`body`, where focus falls when an overlay removes the control that was holding
it, or merely disables it - Radix's focus scope watches for removals and does
not take the keyboard back from a button that disabled itself mid-flight.
There is no target left to read, so the fallback asks whether a dialog or a
menu is open, and a dialog playing its exit animation does not count. It does
not ask about terminals: focus on `body` with a terminal on screen is
ordinary, and closing a shell hands the keyboard to the next running shell or,
when there is none, to the selected terminal tab or **+ Shell** rather than
orphaning it.

An open tooltip is the one overlay that neither guard names, and it does not
need to: a tooltip owns no keys, and its trigger is an ordinary control.
Escape is the exception. Radix closes the tooltip and marks that press
handled, so the shell ignores it: on a session, the first Escape closes the
tooltip and the second leaves. Every other key reaches the shell as usual, and a
tooltip closes on the first of them whatever it is, so a pending `g` is
untouched.

Blocking a control with `aria-disabled` rather than `disabled` keeps it in the
tab order, which is the point; the Styleguide rule below says why. The session's
More trigger, the shell button and the Session mode toggle keep their tab stops
while their verbs are unavailable, and each guards its own handler rather
than relying on the browser.

**The modifier is named after the reader's keyboard.** `$mod` is Cmd on Apple
platforms and Ctrl elsewhere, read from `navigator.platform` as tinykeys does,
and `formatKeys` in `src/lib/keybindings.ts` prints the same side: the palette
badge reads `⌘K` on macOS and `Ctrl+K` elsewhere. Terminal zoom belongs to
xterm, not the table, and accepts Ctrl and Meta alike. Terminal copy, paste and
find are Ctrl on every platform, because that is what xterm binds; see
[terminal.md](../docs/terminal.md).

**Tab strips behave as tab lists.** A phone's session view tabs ("Session
views" in `routes/run/phone-header.tsx`) are a Radix `Tabs` whose panels
are the session's views, so Radix wires `aria-controls` and the
`tabpanel`s. The terminal strip in the session toolbar
(`TerminalTabs` in `routes/run/shells.tsx`, named "Terminals") and the
Environment dock (`components/dock.tsx`) carry `role="tablist"`,
`aria-selected`, a single tab stop that follows focus, and Left/Right/Home/End
through `onTabListKeyDown` in `src/lib/keys.ts`. The terminal strip's Agent
tab controls the agent pane and each shell tab the shell pane, both
`tabpanel`s while a shell is open; with only the agent there is one terminal
and no tab list. A removable dock tab and a shell tab advertise unmodified
Delete and Backspace through `aria-keyshortcuts`. A tile's strip
("Sessions in this tile") is a Radix `Tabs` too, with manual activation: its
panel is the tile's body, and Delete or Backspace on a tab closes it and
moves focus to the tab that became active.

Those keys move focus and nothing else. Selection does not follow focus here,
which the ARIA tab list pattern reserves for panels that are cheap to swap:
behind these tabs are websocket attaches, a patch fetch and xterm hosts, so
arrowing must not open the tab it lands on. Enter or Space opens the focused
tab, and a click opens the tab it landed on. Delete or Backspace closes the
focused removable dock tab. A close repairs focus to the next surviving tab,
the previous one when closing the last tab, or **Add terminal tab** when the
dock becomes empty. On a shell tab the same keys open its close choices, or
close a shell that has ended.

**Resize handles are window splitters.** The sidebar's, the assistant's and the
docks' `separator` handles take Tab, name the pane they size with `aria-controls`,
report `aria-valuenow` against their available bounds, move 16px per arrow
press, snap to those bounds on Home and End, and collapse the pane on Enter,
handing focus to the control that restores it. Pointer dragging stays within
the available space and follows the same bounds. Both handles set
`touch-action: none`, without which the browser claims the drag as a pan and
cancels the pointer stream the drag listens to. The sidebar's is a drag a
finger makes: it grows to a 24px hit area centred on its edge under
`coarse:`, without changing what it paints, and carries a `z-index` so the
half of it that overhangs the pane beside it is not covered by that pane.
The docks' is not - dragging a horizontal edge to size a terminal on a phone
is not something a finger does well - so that handle is not drawn on a
coarse pointer at all and the dock offers collapsed, half and full instead
(see [Environment](#environment)).

## Styleguide

- **Tokens only.** See [tokens.md](design-system/tokens.md) for the palette, interaction
  tokens, `--state-*` tokens, geometry, radii, fonts and the one inline-colour
  exception for member attributes. Components use semantic token classes rather
  than route-specific colour literals.
- **Dark, light, system.** Settings > General and explicit palette commands
  set the stored preference; `system` follows `prefers-color-scheme` live.
  There is no additional theme mode or cycling status icon.
- **Typography and density.** Instrument Sans at 13px with 12px supporting copy, on
  the type scale in [tokens.md](design-system/tokens.md#scale). JetBrainsMono NFM is the
  terminal's alone; code uses the system monospace stack. Use the 28px
  control and row, 24px small control, 44px view header and 32px tile strip and session header row,
  and avoid promotional titles or oversized cards.
- **Flat shell and palette host.** One 220-400px sidebar beside the content
  view; under 768px a 48px top bar and the sidebar as a side sheet. Mount the
  command palette, the shortcuts dialog and the updates dialog once in
  `AppShell`.
- **Agent and state are separate.** The agent glyph says who is running;
  the status mark says what state. `StatusMark`
  (`src/components/ui/status-dot.tsx`) is the only session-state mark: a few
  short strokes in the state's colour, one drawing per meaning (`stateMark` and
  `markOf` in `src/lib/status.ts`), named by the state word where it stands
  alone. `StateBadge` is the pill of mark and word, `StateLine` pairs the
  mark with the reason, and `UnreadMark` is the short stroke that marks
  unread where no status mark leads. The states are described under
  [Session state](#session-state).
- **Live marks move, nothing pulses.** Working's tiles slide, Starting's arrow
  nudges off its line and Needs you's question mark nods wherever they show;
  each moving part is its own small `<svg>` that animates `transform`, and a
  Working tile its `opacity` too.
  Every other mark is still.
- **Motion is optional.** Every animation and transition stops under
  `prefers-reduced-motion: reduce`: the status marks, the Session live
  shimmer, row and answer-block entrances, overlay and sheet entrances, tab indicators, disclosures, spinners
  and skeletons. The controlling terminal's 1px accent outline is always static.
  There is no startup scene or reveal-flash animation.
- **Primitives first.** `src/components/ui/` holds the house primitives on
  Radix: `Button` (`primary`, `secondary`, `ghost`, `danger`, `link` and the
  muted `quiet` link), `Input`, `Textarea`, `Label`, `FormField`, `Select`,
  `Checkbox`, `Radio`, `Collapsible`, `Dialog`, `AlertDialog`, `Menu`,
  `Popover`, `Tooltip`, `Tabs`, `Command`, `Card`, `Callout`, `Badge`,
  `CountBadge`, `ProgressBar`, `TextSwap`, `IconSwap`, `SlidingIndicator`,
  `ListRow`, `PageBody`, `InsetList`, `StatTile`, `IconTile`, `PaneHeader`,
  `EmptyState`, `RequestCard` with its `request-section` and `request-choice`
  parts, `StatusMark`, `Skeleton`, `CopyButton` and the Session `timeline`,
  `steps` and `session-blocks` rows. They are tuned to the shared scale and
  `focusRing`, and preserve props, events, refs and accessibility contracts.
  Use them instead of raw form elements. Fields and buttons are 28px, small
  buttons 24px, all 44px on a coarse pointer;
  adjoining panes and rows are square, and controls use the 8px
  `--radius-control`. `Input`, `Textarea` and `SelectTrigger` compose the
  shared `field` style with contrast-tuned `--control-border` borders,
  readable placeholders and explicit disabled/read-only states.
  Shared `Label` captions are block-level; stacked caption-to-field gaps must
  measure 4px, including wrapped inputs, rather than relying on inline margins.
- **The empty string belongs to the Select placeholder.** Use a named,
  non-empty sentinel for an empty API or filter value, then map it back at
  that boundary. The Select wrapper ignores the empty report Radix can send
  through its hidden native select while options arrive.
- **Name the Select trigger.** Pair the caption's `htmlFor` with the trigger's
  `id`, so the control announces its purpose rather than only its current
  option.
- **Disclosures normally unmount closed content.** `CollapsibleTrigger`
  supplies the marker, which turns over 200ms; the body glides its height
  open and shut and unmounts once the closing glide ends.
- **Status and metadata pills are `Badge`.** It takes a session-state `tone` or
  stays neutral. A `Badge` takes no `title` of its own, so a pill whose text
  can be clipped wears one on the span around it. Session and dock tab strips
  retain their custom manual tab semantics.
- **A hint a reader needs is a `Tooltip`, not a `title`.** A `title` is drawn
  by the pointer and by nothing else, so on a control a keyboard can land on
  it is information that reader can never get at. A Tooltip opens on focus and
  hover, with a 250ms hover delay that a tooltip closed in the last 300ms
  skips, and points the control's `aria-describedby`
  at itself. It is a description rather than the name: an icon-only `Button`
  takes `label`, which sets both. A `title` stays only on what a keyboard
  cannot land on - a truncated path, a timestamp, a breakdown - since a
  tooltip needs a focusable trigger, and a hint on a mark would buy a tab stop
  per feed row or per card. A mark that names itself needs `role="img"` first:
  a bare `<span>` is `generic`, and ARIA gives `generic` no name.
- **A yes-or-no confirm is an `AlertDialog`, not a `Dialog`.** The role
  interrupts rather than announcing a form, it takes the close X away, and an
  outside click no longer dismisses it. A dialog that asks which of several
  outcomes to record - closing a session as merged or abandoned - is a choice
  rather than a confirm, and stays a `Dialog`. `AlertDialogAction` is
  destructive unless the caller says otherwise. A confirm that reports its own
  failure prevents the default on that click and closes on the answer instead,
  or the refusal would be unmounted with the dialog.
- **A control a reader still needs is `aria-disabled`, not `disabled`.** A
  `disabled` button takes neither focus nor a pointer, so anything it had to
  say - the full verb behind a shortened label, why a row cannot be opened -
  goes with it. Those keep their place in the tab order, guard their own
  handler, and drop the hover the enabled state paints.
- **One focus indicator, one source:** `focusRing`; see
  [Keyboard and focus](#keyboard-and-focus).
- **Member colour attributes, it does not fill.** The avatar rings itself in
  the member's colour and keeps its initials in the foreground token, because
  the colour is arbitrary server data with no contrast guarantee in either
  theme.
- **Loading feedback matches duration.** Skeletons appear only after ~200ms
  (`useDelayed`), so a fast response never flashes. A skeleton has the shape
  of what it stands for (rows, tiles, a diff's header and lines), is capped
  at about ten rows however long the real list is, and its words stay in a
  `role="status"` for assistive technology. A failure is a `FailureCallout`
  with **Retry**, and an empty page is an `EmptyState`: an icon, a title
  without a period, one line and at most one action.
- **Pages share one anatomy.** A scrolling page is a `PageBody` (a centred
  column, 32px between sections, a short fade in), its lists are `InsetList`s
  of `InsetListItem`s (with `onOpen` the whole row is one button), its figures
  are `StatTile`s (`text-stat`, 24px) and a glyph that leads a row sits in an
  `IconTile`.

## Tests

The dashboard tests use Vitest, jsdom and Testing Library for observable
client behavior, with fixtures and stub API/WebSocket transports where a
server is not required. Store slices, selectors, token bootstrap, stream
lifecycle, terminal attach/reconnect behavior, permissions and error paths
remain covered as state transitions. Component tests should assert labels,
accessible names, focus handoff, keyboard actions, navigation, loading and
empty states, server errors, capability gates and mutation results.

Session component fixtures unmount before restoring timers or browser globals.
Await the stream-disposal batch, then reset the root store to cancel its held
notification frame and fallback timer.

Session actions cover a session's end: Close chooses merged or abandoned,
the Kill confirmation says the work is committed before the sandbox goes,
and Resume session appears on every ended Standard or Enhanced session on a
server with the `sandbox` feature except while its end runs, on an ended
Background session only with `resume-background`, and on a
server without `sandbox` only for a kept sandbox, through `run.relaunch`.
`src/lib/resume.test.ts` checks the Resume rule as one table. Sidebar
tests cover group disclosure: every group starts expanded and closes when
its header is pressed.
They also cover an unopened finish: the row and a nested subsession keep the text
colour and say so in their names until `finish_unopened` clears. They also
cover a session row's age, owner mark, people stack and details box.
`src/lib/needs-you.test.ts` has one case per Needs you condition.
`src/routes/board/lanes/model.test.ts` covers lane segments from status
history, section order and folding, axis ticks and link
bundling; the board test's `lanes view` cases cover the tree keyboard, the
session popover and its links, a popover whose lane folds away, an empty
window, bundled mail bodies and failed history reads. `e2e/lanes.spec.ts`
moves a real pointer over Lanes, with sessions and mail answered in the
browser: from a lane to its popover and off it, one click from one lane's
popover to another's, a drag and a pinned button closing it, and from a lane
to its pinned button, on a held clock. Its live cases send `run.status`
through the events socket: a session leaving above the view, one arriving
above an open popover, and the focused lane folding into Finished.

[Session tiles](#session-tiles): `src/store/tiles.test.ts` covers the layout
operations, the five navigation rules, pruning only after a live hydration
and the persisted layout; `src/components/tiles/geometry.test.ts` the
rectangles, floors, fit and drop zones; `tiles.test.tsx` the strip, picker,
focus, arrows, controls once per session, the header row's widths, the
folded and docked composer, seams, maximize, closing, the sidebar,
the glide and the tile keys; `tiles-drag.test.tsx` every drag source, zone
and cancel, and a pressed tab's strip keeping its tabs and their widths;
`tiles-control.test.tsx` no resize or reattach on a focus click,
write control, the scaled terminal, the first click in a tile that is not
focused ("+", a background tab, a tab's close button, the tile's controls
appearing at the release), the strip keeping its layout until the pointer is off it
or a double click maximizes its tile,
a session's update rendering no other session's Chat, the right-click
session menu only in the controls tile, and the glide's two-frame hold and
empty pane; and `src/routes/run/session-host.test.tsx` the per-session host
and what an unfocused frame leaves alone. `e2e/session-tiles.spec.ts` moves
a real pointer over tiles whose sessions are answered in the browser: Split
right and a pick, **Open to the side**, a sidebar row dropped on an edge, a
tab dropped on a tile, a first click on "+", a background tab and a close
button in a tile that is not focused, whose strip keeps its layout while
the picker is open, a view torn off, a seam drag, the focus outline,
maximize and restore, the strip and header row holding their place, a
reload, a deep link and Back. Its last case attaches two real terminals,
needs Docker, and checks that focus clicks open no socket and send no
resize.

`src/a11y.test.tsx` exercises the session tab strip, dock tabs and sidebar
splitter with keyboard events: arrow navigation, Enter and Space activation,
Delete and Backspace close, focus handoff, clamped resizing and collapse.
`src/store/trace.test.ts` covers span derivation (open, stopped and
background calls, subagents with and without a held launch, waits, turn
names and stop reasons, the status lane), stats, folding, bar segments, idle
breaks and a 5,000-span derive and flatten budget;
`src/routes/run/trace-view.test.tsx` covers the Trace tree's keyboard,
details, zoom and Escape order, the Errors stat, metered-only and capped
cost, a history read retried after a partial failure, history notices, virtualization and which
failures are announced.
`src/components/shell/nav-shortcuts.test.tsx` covers the shell shortcut
precedence across fields, dialogs, menus, lists and selects, and the
Single-key shortcuts setting; `src/lib/keybindings.test.ts` fails on two
bindings sharing keys in overlapping scopes.
`src/components/ui/controls.test.tsx` and `primitives.test.tsx` check the
primitives: button and field sizes per pointer, tooltips and names,
`aria-disabled` tab stops, form-field labels and Select behavior. These are
behavior assertions against rendered controls; source scans, literal class
assertions and CSS text checks are not behavior coverage.

Route and shared-header tests cover the board, global overview, terminal,
Browser, diff, files, workspace, onboarding, team, members, settings, agents,
templates, palette and update surfaces. Keep assertions on what a member can
observe: a route or control appears or disappears under its capability and
role, a focus or navigation action lands in the expected view, a loading or
error message is shown, or the API receives the mutation only after the
relevant confirmation. Preserve verbatim gateway errors in assertions when
they are part of the contract.

`web/e2e/` is the layout and browser-behavior layer. Playwright drives a real
browser against the local `cfd gui` gateway and the server it proxies,
while the same static bundle is also usable through the server-hosted
gateway. `keyboard-focus` checks Escape ordering across an open dialog, the
footer menu and a session view, confirms that a focused control paints the app
outline, and drags the sidebar resizer. `window-sizing` exercises the updates
dialog at the smallest desktop window and below it, and the sign-in screen's
update row at the smallest. `run-deep-link` checks
that the address follows navigation, survives a reload and agrees with back
and Escape. `run-session` streams an Enhanced session, answers a permission,
sends a message and stops it with Interrupt, then checks its Trace tab.

The touch shell is driven by the `mobile` project, which
[testing.md](testing.md) describes: `phone-shell.mobile.spec.ts` checks the
tab bar at 360px and 430px with no sideways scroll, Needs you as the landing
page and its badge, and approves a permission and replies to a question from
their cards; `shell-drawer.mobile.spec.ts` taps a session in the Sessions tab
and finds it on screen with focus on its heading;
`dialog-anchor.mobile.spec.ts` checks that a short dialog sits at the top
rather than the middle, and that the launch form keeps its footer on screen on
a viewport as short as a keyboard leaves; `toast-clearance.mobile.spec.ts`
checks that a toast comes to rest 8px clear of the bottom edge;
`home-screen.mobile.spec.ts` checks the manifest, icons, favicons and that the top bar
clears a phone status bar and the tab bar shows; `run-views.mobile.spec.ts`
protects a session from More and reads its changes; and
`files-browser.mobile.spec.ts` goes back to the tree from an open file and
opens a second one.
`sidebar-drawer.spec.ts` stays on the desktop project because its keyboard
contract - `Mod+B` closing the drawer and the palette coming back once it is
gone - needs a narrow window with a keyboard rather than a phone.
`sign-ins-merge.spec.ts` gets a merge code as one member and previews it as
another at phone width, both members signed in with GitHub, and
`src/routes/members/sign-ins.test.tsx` covers
choosing, proposing and accepting. `board-card`, `run-switch`,
`run-attach-retry`, `run-provisioning`, `terminal-tools` and the onboarding
scenarios cover the corresponding real UI transitions, gateway responses and
terminal behavior. Run the full browser workflow with `make test-e2e`; its
scenario inventory and setup details live in [testing.md](testing.md).

`run-room.spec.ts` and `run-room.mobile.spec.ts` cover shared notes,
moderated messages, explicit control transfer, the phone Details sheet and
Captures on a phone; `run-evidence.spec.ts` and `run-evidence.mobile.spec.ts`
cover retained captures. `src/routes/run/frame.test.tsx` covers the view
switch, header actions, Details sections and composer gating;
`shells.test.tsx` covers the shell tabs, closing, the limit and shell
control; `terminal.test.tsx` covers the agent
attach, presence and occupied-lease fencing; `src/store/sessions.test.ts`
covers the Session rows; `src/store/session-rows.test.ts`,
`acp-sessions.test.ts`, `src/lib/acp-stream.test.ts`,
`src/routes/run/composer-state.test.ts` and `session.test.tsx` cover the
Enhanced rows and their blocks of steps, store, stream client, composer and
requests, and
`src/store/session-perf.test.tsx` (`RUN_PERF=1`) streams 5,000 items and
opens 2,000. `e2e/chat-switch.spec.ts` reads a returned Chat's scroll
position on every frame. `src/routes/browser/index.test.tsx` covers the first page,
silent acquisition, takeover, release on blur and on focus elsewhere, the
address field and its queue, shortcuts, fit-to-pane and presets, the page
strip, close/reset identity fencing and raw refusals; `surface.test.tsx`
covers input queued across acquiring a lease, watching, wheel input, stream
reconnection and its failure; `address.test.ts` covers the
scheme rules; `ports.test.tsx` covers the port list in the empty pane, the
toolbar and the address field, its polling, and opening a port on this
computer or showing the command for it; and `src/routes/run/frame.test.tsx`
covers when Browser and Files are offered and run-local
terminal links.
`src/routes/files/explorer.test.tsx` covers the explorer on **My files**:
each kind of row's menu, the keyboard and selection, naming in place, delete,
download and zip with its limit, upload from the picker and from a drop with
Replace, Keep both and Cancel, and moving by drag and by **Move to…** with
Undo. `files.test.tsx` covers the location picker, saves and the narrow
layout. `src/routes/files/run-files.test.tsx` covers the session's Files
view, a drop uploaded into its checkout, pending folders, rename and delete
in a session, and path
links in the Chat view, `paths.test.ts` what reads as a path, and
`src/routes/run/terminal-links.test.tsx` a path link in a terminal.
`src/routes/settings/settings.test.tsx` covers Appearance without local RPCs.
`src/routes/settings/notifications.test.tsx` covers every state of the
Notifications row, `src/lib/push.test.ts` the browser side behind it
(permission before anything else, the server key, the activity report), and
`src/sw.test.ts` runs `public/sw.js` against a stand-in for the worker scope.
`src/routes/settings/watches.test.tsx` covers the Watches list, detail,
delivery lines, pause, resume and delete, the Watch form, the watch
notification preferences, the phone sheet and `watch.changed` toasts.
`src/components/workspace-environment.test.tsx` covers the workspace
Environment section: the change a save sends, replacing a secret, the `.env`
preview, rows that cannot be saved, egress control, the server's refusal and
the read-only view.

Use the browser workflow for real computed geometry, top bar and sidebar
behavior, responsive overflow, keyboard focus and gateway-backed transitions.
Exercise both themes and narrow and desktop widths against the actual surface;
do not pin CSS classes, source strings, token declarations or component
plumbing. When changing a visible contract, update the assertion at the layer
that can observe it. Use a component test for state, text, role, focus and
navigation behavior, and Playwright for computed layout, actual browser focus
outlines, responsive overflow, Escape ordering and gateway-backed flows.

### Testing on a real phone
The browser suite exercises the local gateway path; the server-hosted gateway
and a real touch device are checked by hand. Give the server a dashboard port
and restart it:

```sh
sudo cfd-server config set web-port 443
sudo systemctl restart cloudfield-server
```

Then open `https://<the server's MagicDNS name>/` on a phone joined to the
same tailnet. Expect hosted onboarding for a member who has not completed
setup, even when other members have created workspaces; completed members
start on the board. WhoIs already identifies the member. The machine-local
Link step, update notice, pull, forward and sync controls are absent
because the descriptor carries no `local` verbs. Repository linking instead
shows a local-client/CLI handoff. Settings remains available for General.
Files and configuration editing also remain available through the
server-hosted gateway.

The installed app is a manual check too, because no browser lets a test
emulate the `display-mode: standalone` a real install gives. On Android,
Chrome's ⋮ menu should offer **Install app**; on iPhone, Safari's **Share >
Add to Home Screen**. The icon that lands on the home screen should be the
white Cloudfield mark on a black tile, and opening it should give a full-screen dashboard
with the shell's own top bar, safe-area padding intact under
the notch, and the soft keyboard still shortening the layout rather than
covering it. Watch what the server saw with:

```sh
journalctl -u aether-server -f
```

Prerequisites and the refusals a bad tailnet setup produces are in
[networking.md](../docs/networking.md#the-dashboard).

The [Android app](../docs/install.md#android-app) is the same page in a WebView, served
by the server in Tailscale mode and by a local gateway in Edge mode, so the
same expectations hold there. It is worth checking separately for two
things the browser does not exercise: whether the top bar and the content
clear the system bars, which depends on the WebView forwarding safe-area
insets, and whether the soft keyboard shortens the layout rather than covering
it.

```sh
make android-debug
adb install -r dist/aether-android-debug.apk
```

A debug APK allows `chrome://inspect` from a computer on the same USB
connection, which is how to read the page's console and its computed
`env(safe-area-inset-*)` values on the device. A release APK does not. The
shell falls back to padding for the system bars itself on a WebView older
than Chromium 140, so check `chrome://version` on the phone before
concluding the page is wrong.
