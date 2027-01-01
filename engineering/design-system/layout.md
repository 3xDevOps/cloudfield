# Layout

This page says where things go: the app frame, the page templates and page head, widths, the phone layout, overlays,
and focus. The session page's workbench is on [workbench.md](workbench.md). Sizes are tokens from
[tokens.md](tokens.md); colours and surfaces are explained in [foundations.md](foundations.md); the controls named here
are drawn in [controls.md](controls.md).

## The app frame

The frame is the same on every desktop page:

| Part | Size | Surface |
| --- | --- | --- |
| Top bar: page tabs, then the Cloudfield mark and window controls | `--top-bar-height` 44px, full width | `--chrome` |
| Sidebar: workspace, Search, New session, the sessions list, your account | `--sidebar-width` 258px | `--chrome` |
| Main panel: a 44px toolbar over the page | Fills the rest | `--canvas`, `rounded-panel` (12px), `shadow-panel` |
| Side panel (any page but a session) or the workbench (a session) | `--side-panel-width` 340px; the workbench sizes itself | `--canvas`, `rounded-panel`, `shadow-panel` |

- Panels sit inset on the frame with `--panel-gap` (8px) to their right, below them and between them. The top bar needs
  no gap above the panels; the sidebar's own padding is the gap on its side, and an 8px gutter while it is hidden.
- A banner for the whole app (saved state while it refreshes, an agent signed out) sits under the top bar, 8px in from
  each side, with an 8px gap below it before the panels.
- The frame never scrolls. The sessions list, the page and each panel scroll inside themselves.
- There is no icon rail and no frame-wide status bar. Home's summary row belongs to Home
  ([screens.md](screens.md#home)).

## Outside the app

Sign-in, choosing a server and every screen that blocks the app (cannot reach the server, update required) share one
frame: the top bar without page tabs over one main panel, inset on `--chrome` by `--panel-gap` like the app's.

- The top bar keeps its right end: the mark, the release string and, in the desktop app, the window controls. **Back**
  sits at its start when a server is already linked; who is signed in and a ghost **Sign out** sit before the mark. A
  phone drops the words "Signed in as" but keeps the login.
- The panel holds a centred column that starts 10 to 16% of the window down: 416px for sign-in, 560px for Your servers,
  640px for a blocking screen. It scrolls inside the panel.
- A blocking screen leads with its 32px [icon tile](surfaces.md#icon-tiles-and-wells) in its tone, then a `text-ui-sm`
  eyebrow naming what failed, the title in `text-page-title`, one paragraph of at most 580px, the one way forward as the
  ink button, the other ways out, and the raw error in a code well.

## Top bar

Page tabs, in this order: **Home**, **Needs you**, **Review**, **Agents**, **Environment**, **Files**, **Memory**, **Automations**,
**Insights**, **Activity**, then the tab of an optional integration while it is connected. Home is the landing page.
Knowledge is a view inside Memory, not a tab. Members and Settings sit in the
sidebar's account row; Workspaces opens from the workspace switcher.

- A new area is a view of the area it belongs to, unless people open it every day and it fits none of the tabs; only
  then is it a tab, placed before Activity. Review, the second queue of work for a person, sits after Needs you. A tab
  is never a second name for an area that exists.

- Tabs are page tabs ([controls.md](controls.md#tabs)), 2px apart; the bar has 6px padding on the left, 10px on the
  right. **Needs you** carries its count ([status-identity.md](status-identity.md#needs-you-count)); **Review** carries
  the number of finished sessions waiting for a decision, in the done colour (`CountBadge` `tone="done"`), absent at
  zero.
- When the tabs do not fit, the strip scrolls sideways with no scrollbar and fades whichever end hides tabs, over
  22px (`FadeStrip`). A mouse's upright wheel scrolls it too. The current page's tab, and a tab that takes keyboard
  focus, scroll into view. No tab moves into a menu. Home is always first.
- The right end holds the Cloudfield mark (18px) and the release string (`v0.9.1`, `dev`) in `text-ui-xs`
  `--icon-faint`, cut to 112px with the whole version on hover. The mark is `web/public/cloudfield-mark.svg` (white) in
  the dark theme and `cloudfield-mark-for-light-backgrounds.svg` (black) in light; its centre dot is the file's centre,
  so a centred image sits on the tabs' centre line.
- On Windows and Linux the desktop app adds Minimize, Maximize and Close as 28px icon buttons after a 1px `--seam` line.
  On macOS the top bar leaves room for the native traffic lights, at the inset the desktop app sets.
- In the desktop app the top bar is the window's drag region; its tabs and buttons are not.
- While the sidebar is hidden, **New session** (28px, its **Launch again** half naming what it launches in its tooltip)
  and **Assistant** sit before the mark, and your account button (your avatar, 28px) sits after the mark, before any
  window controls; its menu adds **Members** and **Settings**. The frame shows each of these once: in the sidebar, or
  here.

## Sidebar

From top to bottom, inside 10px of side padding:

| Row | Height | Holds |
| --- | --- | --- |
| Head | `--toolbar-height` 44px | The workspace switcher, filling the row; **Hide sidebar** (28px icon button, `⌘B`) |
| Search | `--row-height` 30px, 8px below | Search icon, "Search", `⌘K` keycap at the right. `bg-canvas`, `shadow-thumb`, `--icon-faint` text. Opens the command palette |
| Actions | 30px, 10px below, 6px gap | **New session**, the one ink button of the frame; **Assistant**, a 30px square on `bg-soft` with `shadow-button` |
| Kept draft | 30px, 6px below, only while New session keeps a draft and its page is not open | **Resume new session draft** with `FilePen`, a full-width secondary button in `text-ui-sm`, so New session keeps its label at the narrowest sidebar |
| Waiting launches | Only while a launch of yours waits for room | Each launch's task over its state line, after an hourglass, or a crossed circle in `--state-failed` once it ended |
| Sessions | 32px, 6px above | `text-eyebrow` "Sessions" and the owner filter |
| List | Fills the rest, scrolls without a visible scrollbar | Session groups and rows |
| Update line | Only while an update needs attention | The short sentence in `text-ui-sm` `--text-muted` and its action: "Server update available / Update" |
| Account | 34px, after a 1px `--seam` line and 6px | Your account button; **Members** and **Settings** as 28px icon buttons, `bg-chosen` with `shadow-chosen` while that page is open |

- **Width.** 258px by default. Drag its right edge between 220 and 420px. The handle is a 9px strip centred on the edge;
  under the pointer or with focus it shows a 3px `--accent-mark` line. With focus, Left and Right move it 16px. The
  width glides over `--duration-glide`, except while dragging.
- **Hide.** `⌘B` or **Hide sidebar** hides it completely. The toolbar then starts with **Show sidebar** (`⌘B`), and New
  session, Assistant and your account move to the top bar.
- **Workspace switcher.** A 30px button: the workspace icon ([status-identity.md](status-identity.md)), the name, that
  workspace's [Needs you count](status-identity.md#needs-you-count), and an up-down chevron. Its menu lists each
  workspace with its count and a check on the current one, then **All workspaces**, then **Manage workspaces** and
  **Workspace settings**.
- **New session** is the ink [split button](controls.md#split-buttons) with **Launch again** as its second half. It
  opens the [New session page](screens.md#new-session); while that page is open, the group shows as the current place
  instead of the frame's ink action.
- **Owner filter.** A 24px quiet button in `text-ui-sm`: Everyone, Mine or a first name, with the person's avatar. Its
  menu lists Everyone and each member, then one line: "Needs you ignores this filter." The Needs you group always shows
  everything waiting on you.

### Session groups

Groups in order: **Needs you**, **Turn ended**, **Finished: review**, **Working**, **Finished**. Each state's group, and
the rule that moves a session into Needs you, are in [status-identity.md](status-identity.md#session-states). Turn ended
holds the sessions whose turn ended with nothing pending, which the board keeps in its Finished column. Turn ended and
Finished: review each show three rows and any session on screen, then "2 more". Finished lists failed and interrupted sessions first.

- A group header is a 28px disclosure button in `text-ui-sm` `--icon-faint`, `--text-muted` under the pointer, with its
  count at the right in tabular figures. The Needs you group's count is the [Needs you
  count](status-identity.md#needs-you-count), its plain number in `text-state-needs-you`.
- Needs you ends with **Mentions**, a 26px head with an `AtSign` icon in the marks' 14px box, over a row per message that
  mentions you: the writer's avatar at 14px, their name (at most 45% of the row), "/ session title" in `text-muted` and
  the age, which gives way to **Mark as read** (`Check`) under the pointer and sits beside it on touch. The row opens the
  session at the message.
- The chevron shows under the pointer, with focus, and while the group is folded; open, it points down. Groups are 6px
  apart.
- A group with no rows is not drawn. **Finished** ends with "Show older (12)", a 26px quiet row.
- When the owner filter leaves nothing, the list says "No sessions of Bob Tran here." with a **Show everyone** button.

### Session rows

A row is `--row-height` (30px), `rounded-control`, padding 0 6px 0 4px, 8px gaps, rows 1px apart.

- Left to right: the status mark in a 14px box, the title (one line, ellipsis), then quiet meta in `text-ui-sm`
  `--icon-faint` tabular figures: the subsession count, the age ("14m"), the agent's
  [logo](status-identity.md#agent-logos), and the owner's avatar at 14px when it is not your session.
- Under **All workspaces** the title starts with "project / ". The workspace part stops at 45% of the row, so the title
  always shows.
- Subsessions list under their parent, indented and joined to it by 1px `--icon-faint` tree lines: a trunk under the
  centre of the parent's status mark, and a line from it to each child, level with the child's mark. The lines stay in
  the indent, outside every row's hover, selection and focus box.
- Under the pointer the row fills `bg-hover-chrome` and its title turns `--text`, its weight unchanged. The open
  session's row is `--text` at weight 500 on `bg-selection`, and that fill glides between rows. A session open in a
  split beside it also sits on `bg-selection`, at its usual weight. Unread titles are weight 600; unread and receding
  titles: [status-identity.md](status-identity.md#presence-and-unread). On a selection fill the meta is `--text-muted`;
  on a receding row it is `--text-recede`.
- A parent row's status mark is also its fold button ("Collapse 2 subsessions"): under the pointer or with focus the
  mark gives way to a chevron that points down while the subsessions show.
- The people on a session are not drawn in its row. Its accessible name, its hover card and the session toolbar say
  who controls it and who is viewing it.
- On hover or focus, the row's common actions replace its meta as 24px icon buttons (on a coarse pointer, at rest):
  **Answer** (named after what it does: Reply, Review, Answer; a speech bubble when it replies, an up-right arrow when
  it opens the session, never a glyph a status mark uses) or **Resume** (its tooltip adds "No sandbox since 14:02" when
  the sandbox is gone) where [Actions by state](status-identity.md#actions-by-state) gives the row one, then **Open to
  the side** (`⌘Enter`). Touch has no tooltips, so on a coarse pointer Answer is a Small button with its word.
  Pressing the row itself opens the session. These are the one exception to visible row actions: they are shortcuts
  for what the open session offers, and the title keeps its room at rest.
- Right-click, or `⇧F10` with focus, opens the session's menu: only the verbs its state allows, closing verbs last after
  a divider, destructive ones in `--state-failed`. It opens below the pointer, else above its row, else beside the
  sidebar, so it never covers its own row. `⇧` with right-click keeps the browser's menu.
- Hovering or focusing a row opens its hover card, docked flush to the row's right edge with a square corner where they
  meet ([controls.md](controls.md#hover-cards)).

### Account

The account button is your avatar (22px), your name, the server in use in `text-ui-sm` `--text-muted` where the app
can switch servers (it truncates before your name), and an up-down chevron. Its menu opens upward, 264px wide: you
(avatar, name, "lab / Live"), **Profile**, **Keyboard shortcuts** (`?`), **Theme** as a submenu of Dark / Light /
System (its choices inline on a phone), **Check for updates…** on one line with the release string at its end, which
truncates first; under "Server" each linked server with its address and **Link another server**; under "Team" one
line, "2 online / $1.37 spent today".

## Toolbar

Every main panel starts with a toolbar: `--toolbar-height` (44px), padding 0 8px 0 10px, 2px gaps. Left to right:

1. **Show sidebar**, only while the sidebar is hidden.
2. Crumbs: parent crumbs are 28px links in `--icon-faint`, `--text` on `bg-hover-chrome` under the pointer, each at
   most 160px with an ellipsis and its whole name in a tooltip, then a quiet " / ". The last crumb is the page or
   session title in `--text` at weight 500, and the page's `h1`. A parent crumb that drops out of sight leaves the tab
   order too. A page's one quiet line (a scope such as "Agent messages", or a connection problem) follows the
   title, or the view switch where the page has one, so the switch never moves; it is `text-ui-sm` `--icon-faint`
   and truncates before the title.
3. The state badge, on a session ([status-identity.md](status-identity.md#state-badge)).
4. A view switch, on a page with several views: a segmented control right after the crumbs. Each page's views are in
   [screens.md](screens.md).
5. Space, then the page's actions, then the side panel toggle or the workbench's panel bar.
6. The [status pill](screens.md#the-status-pill), 8px after the actions, at the far right of every page's toolbar. A
   session page carries it at the right end of the tile strip of the tile in the top right corner
   ([workbench.md](workbench.md#several-sessions)). It is the frame's, so a page never passes it, and it is the one
   summary of session states in a toolbar. After a page's actions its slot keeps the width of three counts (152px,
   288px once the words show) and the pill sits at its right end, so a count that changes never moves the actions.
   The slot gives up that spare room first when the toolbar runs short, never the pill itself.

- **Actions.** A page's own actions live here, as Small (28px) buttons, never in the page body; the actions people use
  most are visible, rare ones go in one `⋯` menu at the end. A page has at most one ink button of its own; New session
  is the frame's.
- The toolbar sits inside the main panel, on its fill. A session's toolbar runs across the work area on the frame
  instead ([workbench.md](workbench.md#the-session-toolbar)).
- **When it runs short,** it gives way in this order: the status slot's spare room goes, parent crumbs drop (the title
  keeps its room), then labelled controls drop their words and keep their icon, tooltip and pressed state. The status
  pill keeps only its numbers once the toolbar is under 880px (`@container/toolbar`), and the owner filter keeps only
  its avatar or icon under 640px, as on a phone, so the toolbar holds beside the Assistant or a side panel. Buttons never fold into a menu
  to save space. The title truncates last.
- Icon buttons are 28px with 15px icons, each with a tooltip ([controls.md](controls.md#tooltips)).

## Main panel and side panel

- The main panel's body does not scroll itself: each page gives its own scroll container (`h-full overflow-auto`,
  `min-h-0` on flex children). Scrollbars are thin, with a `--seam` thumb on a clear track.
- The page never scrolls sideways. Code, diffs, terminals and wide tables scroll inside their own surface.
- **Side panel.** Any page but a session may have one side panel at its right: a 44px strip of 26px tabs over its view.
  The selected tab is `bg-canvas` with `shadow-thumb`, the strip ends in the view's own actions (Close note), and a
  `--seam` line runs under it. It starts at `--side-panel-width` (340px), and a person drags its left edge between 280
  and 640px (16px per arrow key), never so far that the main panel narrows below 560px (`minReadableWidth`). The
  toolbar's last button, **Show side panel** / **Hide side panel**, toggles it; it slides shut over `--duration-glide`
  and keeps its content mounted. Width and open state are kept on the device, one for every page. An item opened
  into it takes focus, and `Esc` inside it closes the item and returns focus to its row. A phone has no side panel,
  nor does a window where even a 280px panel would leave the main panel under 560px: what it would show opens as a
  [dialog](surfaces.md#dialogs), a [bottom sheet](surfaces.md#sheets) on a phone.
- A session page has the workbench instead (below).

## Page templates

Pick the template that matches the job, then fill it. Rows, cards and dialogs are drawn per
[surfaces.md](surfaces.md).

| Template | Use it for | Shape | Pages |
| --- | --- | --- | --- |
| List and detail | Browsing items, one open at a time | The list in the page column; the open item in the side panel | Memory, Automations, Members, Agents, Review |
| Single list | One list or table with nothing to open beside it, or a queue worked through from the top | The list in the page column, no side panel; a queue with a view switch and no title in a centred column up to 800px | Activity, Manage workspaces, All workspaces, Linear; Needs you and its Past questions |
| Board | Everything at a glance, by state | The full panel width; views in the toolbar's view switch | Home |
| Settings | Many small choices | A 236px nav column, then a centred 658px column of sections | Settings |
| Form in a dialog | A short task that returns you to where you were | A dialog over the page ([surfaces.md](surfaces.md#dialogs)) | Hand off, Close session, Forward a port |
| Prompt | Starting work from one message | A centred column up to 1000px wide: a heading, the composer near the middle of the page and the choices under it | New session |
| Dashboard of tiles | Numbers and charts | The page column, tiles 16px apart; the time range as a segmented control at the toolbar's right | Insights |
| Full-bleed tool | A terminal, a browser, a diff, a file tree | The tool fills its panel edge to edge; its own toolbar is the 34px panel head, or one 34px row under it where the controls do not fit there; no page padding | Environment, Files, [workbench](workbench.md) panels |

- **List and detail.** Opening an item fills the side panel and marks its row `bg-selection`. An item that holds a
  diff opens beside the list in the main panel instead, the list a fixed column at the left
  ([Review](screens.md#review)).
- **Settings.** The nav column sits inside the main panel, beside the content, with a 1px `--seam` line on its right
  and 12px by 10px of padding. It has a search field named Search settings that ends in the `/` keycap while it is
  empty and single-key shortcuts are on (typed words bring back the field's clear button), then groups. A group label
  ("You", "This computer", "Server") is sentence case, never an eyebrow: `text-ui-sm` `--icon-faint` in a 30px line.
  Its rows are 30px with a 14px icon and the label in `text-muted`; hover turns the label `--text`; the current row is
  `bg-selection` with its label `--text` at 500, and that fill glides between rows. While a search has words, the
  results take the groups' place: each hit's label, wrapping, with the page it belongs to under it in `text-ui-sm`
  `text-muted`, under a "3 settings" or "No settings match" line. On a phone the nav is the whole page and a page
  opens with a "Settings" back button above its title.
- **A settings page** has its title in `text-page-title` and one line in `text-ui` `text-muted`, then sections 32px
  apart. A section is a `text-title` heading, an optional scope beside it as a 12px icon and a word in `text-muted`
  (This browser, This device, Admins only; a setting of your own account has none), an optional one-line description,
  then a card of rows: `rounded-card`, `bg-canvas`, `shadow-card`, rows divided by `--seam` hairlines and clipped to
  the corners. A row has 12px above and below, 14px leading and 12px trailing: the label in `text-ui` 500 and at most
  one help line in `text-ui-sm` `text-muted` on the left, the control at the trailing end, and anything more (a list,
  choice cards, an error, a "How it works" fold) 10px under them. The card is a container: under 30rem every row of it
  puts its control under its label, aligned to the label's left edge, and none does above that; a lone switch stays
  beside its label at any width. A destructive section's card adds a ring of
  `--state-failed` at 33%. Notes inside a row are wells ([surfaces.md](surfaces.md#icon-tiles-and-wells)).
- Sections on a page stand 32px apart ([foundations.md](foundations.md#spacing)). How each template's top starts is in
  [Page head](#page-head).

### Page head

| Template | Top of the page |
| --- | --- |
| Settings, List and detail, Single list, Dashboard of tiles | The page title 48px below the toolbar, at the left edge of the [page column](#widths), then the controls row |
| Board | The summary row 12px below the toolbar, the columns 12px below that; no title |
| Single list with a view switch (Needs you) | The view switch 12px below the toolbar; no title |
| List and detail with the item beside the list (Review) | The list and the open item start at the toolbar; no title |
| Full-bleed tool | Nothing: the tool starts at the toolbar |
| Prompt | The heading 40% of the window's height less 160px below the toolbar, 20px at least; 20px on a phone |

- **Title.** `text-page-title`, the same words as the toolbar's last crumb. One line under it, 6px below, in `text-ui`
  `text-muted`, at most 580px, says what the page is for; most pages need none.
- **Controls row**, 16px under the title or its line: 28px tall, its controls 8px apart. The search field first
  ([forms.md](forms.md#fields)), then the filters ([controls.md](controls.md#filtering-a-list)), then, at the trailing
  end, the count while filtering ("3 of 9"). The page's actions stay in the toolbar.
- **Workspace scope.** A page whose content belongs to one workspace starts its crumbs with the workspace, as Home
  does; a page about you, the server or every workspace does not. On Home that crumb is the workspace switcher in the
  crumb's look: the workspace icon, the name and an up-down chevron, no count. It opens the switcher's menu, so a person
  can change workspace while the sidebar is hidden.

## Workbench

A session page has the workbench instead of a side panel: its chat and its tools as cards a person opens, splits,
drags and expands. Its toolbar, chat card and panels are on [workbench.md](workbench.md).

## Widths

The frame must work from 1180 to 1920px wide and beyond, with nothing clipped, overlapping or stretched.

| Window | What happens |
| --- | --- |
| 1180px | Every frame part keeps its size. The workbench puts the chat near 380px and stacks columns that do not fit. Toolbars drop words in the give-way order. |
| 1440px | Every label shows. |
| 1920px | Capped columns centre in their panel; the workbench has room for a second column. Nothing stretches into long lines. |

Maximum widths of content columns:

| Content | Max width |
| --- | --- |
| A session's chat and its composer | 680px, less 56px of side margin when the card is narrower |
| Settings sections | 658px; 800px for wide pages |
| A single list or queue page with no title (Needs you, Review's list) | 800px |
| The page column of every page with a title (Agents, Memory, Automations, Insights, Activity, Members, Manage workspaces, Workspace settings, All workspaces, Linear) | 1040px |
| A help line under a heading | 580px |

- **One page column.** Every page with a title, other than Settings, sits in the same centred 1040px column
  (`PageBody`, `max-w-260`) with 24px of side padding and, from 768px wide, symmetric scrollbar gutters (a phone keeps
  its content on the edges its bars and action rows use), its title at the column's left edge. The title therefore starts at the same place on every page at a given window width; a page's lists, tables,
  cards and tiles fill that column rather than setting a width of their own; template cards run three to a row at
  most. Memory's map drops the cap and fills the panel.

- Long names truncate with an ellipsis or wrap cleanly. Times, counts and buttons never wrap or get pushed out.
  How a row keeps one line is [Rows keep one line](#rows-keep-one-line).
- Never let a capped column sit to one side of a wide panel with the other half empty: centre it, or give the room to a
  side panel or the workbench.
- A centred column keeps symmetric scrollbar gutters, so it does not shift when a scrollbar appears.
- Menus and popovers stay inside the window and scroll to their last item.

## Rows keep one line

A row is a run of facts and controls side by side: a card's footer, a list row's meta, a panel or page head, a summary
row, a toolbar. Nothing in it breaks onto a second line by its length.

1. **Facts keep one line.** When a row runs short it gives way in this order: a fact the surface already shows is
   cut, then words fold to an icon or a number (the words stay the tooltip and the accessible name), then the one
   flexible text truncates with an ellipsis. Times, counts, marks and buttons keep their size.
2. **Actions have a fixed place**, at the trailing end of the row's first line; no fact pushes one onto a line of its
   own. Short of room a secondary action keeps its icon and drops its words (`Button` `fold`); the main action keeps
   its words.
3. **Say it once.** A row does not repeat what its surface says: the column's or group's state, a total beside its
   own parts, a count the badge states, a word the icon's tooltip gives.
4. **Stack on purpose, never by luck.** A row that cannot fit stacks as a whole at a width of its own container: the
   control under its label, the actions under the line, for every row of the card or list at once.
5. **Only peers flow.** A group of equal items with no action inside it (filter chips, a legend, and a card's or summary
   row's facts beside their pinned actions once rule 1 has cut and folded what it can) may wrap like text. So may the
   few layouts that wrap as a whole by their own rule: a callout's actions under its text, a phone page's view switch
   under its title, a table's rows stacked by the table's width, Home's summary row whose controls move as one under its
   facts, and the Finish actions on a touch screen. Mark each `data-flow`; the check still fails it on an overlap or a
   spill. Nothing else wraps.
6. **Measure the container, not the window.** Folds and stacks follow the row's own container (a container query, or
   `useOverflowFold` where only the content can tell), because the sidebar, the side panel, the Assistant and the
   workbench change a row's width at any window width. Window breakpoints are for the phone layout only.

`web/e2e/rows-one-line.spec.ts` and its phone twin scan every page at 1440, 1180, 1040, 900, 412 and 360px with busy
data and fail on a row that wraps, overlaps or spills; `rowProblems` in `web/e2e/layout-scan.ts` is the check.

## Phone

Under 768px of window width the app takes its phone layout.

- **Tab bar** along the bottom, solid `--chrome` with no blur: **Needs you**, **Sessions**, **New session**,
  **Assistant**, **More**. Each tab is at least 56px tall: a 20px icon in a 56 by 30px box over its 11px label
  (`text-ui-xs`). The current tab is `--text` with a `bg-chosen` pill and its `shadow-chosen` ring behind its icon that
  glides between tabs; the others are `--text-muted`. New session is always an ink tile, and the current tab while its
  page is open. The bar hides inside a session and while the keyboard is up.
- Needs you's [count](status-identity.md#needs-you-count) sits on the top right corner of its icon, over 99
  reading 99+. A tab with something unread (an Assistant reply, an update under More) shows the 8 by 2px unread stroke
  there instead ([status-identity.md](status-identity.md#unread)).
- **Home and Sessions** start with a 52px header row (the workspace switcher, the status pill, Search, then the page's
  actions, such as the owner filter) over the page title in `text-page-title`, with the page's view switch at the
  title's right. Under 400px the owner filter keeps its icon or avatar and drops the name, so the workspace's name
  shows whole.
- **Every other page** starts with a 44px bar on `--chrome` over a `--seam` line: the page's name in `text-ui` at weight
  500 (then the workspace's name in `text-ui-sm` `--text-muted` when the page belongs to one workspace and there are
  several), the status pill and Search. The page's view switch and actions follow in a 52px row on the content's side
  edges (16px, 24px from 640px wide), so their 44px targets keep 4px above and below. The page's large title is left
  out: the bar already names the page. A Settings page is the exception the Settings template describes.
- **More** is a bottom sheet: the workspace switcher with its counts, Search, every page as a 52px tile in two columns
  (`bg-soft` with `shadow-button`, the current page `bg-chosen` with `shadow-chosen`), server pages for admins among
  them, the update line, then your account button, whose menu holds your servers and your team. A tile's name wraps
  onto a second line rather than being cut.
- **Sheets** rise from the bottom over the scrim, at most the screen's height less 52px, and scroll inside themselves;
  a long form pins its footer. They close with **Close**, `Esc` or a tap on the scrim. A dialog opens as a sheet.
- **A session** has a compact header (back, title, state mark and word, agent and mode, the main action, menu), then its
  views as one tab row that scrolls sideways with faded edges: every view the session offers, in the order Chat,
  Changes, Terminal, Trace, Files, Browser; a Standard session leads with Terminal. Each tab keeps its whole label on
  one line, Changes with its counts after the word, and the chosen tab scrolls into sight clear of the faded edges. The
  tabs past the second are also in the session's menu: the access badges can push them off-screen. The access badges
  sit at the row's right end; the branch is under the message box. **Session details**, **Session tree** and **Side questions** open as sheets from the session's menu.
  The composer is pinned to the bottom. With the keyboard up the header shrinks to one row and the view tabs hide.
- The workbench does not exist on a phone: each tool panel is a view. Layout, Move and resize lines are gone.
- **On its side** a phone is wider than 768px and takes the desktop frame at its short height: the sidebar, toolbars
  and the workbench keep their sizes, panels lie over the chat as they do in any narrow window, and menus, dialogs and
  lists scroll inside themselves.
- **Tables** become stacked rows: the first column's name as the title, the next facts on a meta line joined by " / ",
  and the row's controls and actions under them, every one visible. Nothing waits behind press and hold.
- Every control a finger hits is at least 44px (`coarse:h-11`). At 360px every action is still reachable, through the
  More sheet, a session's menu or a stacked form.

## Overlays

### Command palette

- One palette for the whole app, opened from **Search** in the sidebar, `⌘K` or `⌘⇧P`.
- It sits 84px from the top of the window, centred, one pane 640px wide (never wider than the window less 32px), over
  the `--scrim`. `rounded-dialog` (16px), `bg-raised`, `shadow-dialog`.
- A 50px search row, then grouped results under `text-eyebrow` labels: Suggested, Sessions, Go to, People, Actions,
  Settings, Workspaces. Opened inside a session, "This session" comes first. Command rows are 36px; session rows 46px
  with two lines ([controls.md](controls.md#command-items)). The highlighted row takes `bg-hover` at once; Tab jumps to
  the next group.
- A footer names its keys as keycaps. Enter runs the row and closes the palette; the first `Esc` clears the text, the
  next closes it.

### Layers

| Layer | z-index | Holds |
| --- | --- | --- |
| The page | none | Panels and their content |
| In the page | `z-10` to `z-40` | A toolbar over scrolled content, an expanded workbench panel, drop targets |
| Overlays, in a portal | `z-50` | Menus, selects, popovers, tooltips, hover cards, dialogs, sheets, the palette |
| Above overlays | `z-[51]` | A menu shown as a phone sheet, a dragged tile |

- One dialog sits above every other dialog and sheet: someone asking for control of your session's terminal.
- Dialogs, sheets and the palette have a [scrim](foundations.md#scrims) behind them; menus, popovers, hover cards and
  tooltips have none.

### Escape and focus return

- `Esc` closes or cancels the topmost thing only, one per press. In the workbench: a drag or resize in progress, then an
  open menu, then the chat over an expanded panel, then the expanded panel.
- Dialogs, sheets and the palette trap focus while open and return it to the control that opened them.
- On the New session page, `Esc` goes back to the page it was opened from, kept as it was left, and returns focus to
  the control that opened it.
- Menus put focus on their first item, move with the arrow keys, answer to typeahead, and return focus to their trigger
  on `Esc`. Shared primitives keep their props, events, refs and accessibility contracts.

## Focus and keyboard

- **Focus ring.** `focusRing` ([controls.md](controls.md#every-control)) shows only after keyboard navigation
  (`:focus-visible`), never after a click. Forced-colors mode keeps it.
- Inside a clipped list (sidebar rows), the ring sits 2px inside the row. Menu items show focus as their `bg-hover`
  fill.
- One exception shows the ring on open: in a confirmation that cannot be undone (close, kill or delete a session, free
  its sandbox, resume a subsession on its own), **Cancel** takes focus with its ring showing (`focusRingShown`), so the
  safe choice is visible.
- A text field shows focus on its own ring, not the focus ring ([forms.md](forms.md#fields)). The composer draws it on
  its whole box ([chat.md](chat.md#the-composer)).
- **Tab order** follows the page from top to bottom and left to right: top bar, sidebar (switcher, Hide sidebar, Search,
  New session, Launch again, Assistant, owner filter, groups and rows, account row), toolbar, page, side panel or
  workbench panels. Never set a positive `tabIndex`.

### Shortcuts

Shortcuts show as keycaps ([controls.md](controls.md#keycaps)) in buttons (`N` in New session, `⌘K` in Search,
`Esc` in Back to layout) and at the right of menu and palette rows, and as text in tooltips
([controls.md](controls.md#tooltips)). On Windows and Linux every `⌘` reads Ctrl.

| Keys | Does |
| --- | --- |
| `⌘K`, `⌘⇧P` | Command palette |
| `N` | New session |
| `⌘B` | Hide or show the sidebar |
| `⌘Enter` | Open the focused session to the side |
| `⇧F10` | The focused row's menu |
| `⌘⇧Space` | Assistant |
| `⌘.` | Details panel |
| `⌘J`; `Alt+J` on Windows and Linux | The status panel, from any page. `Ctrl+J` is the browser's Downloads there, and inside a terminal there `Alt+J` stays with the terminal |
| `U` | The next session that needs you |
| `J`, `K`, `1` to `4`, `Esc` | On Needs you: the next or previous request, pick one of its answers, put it off |
| `J`, `K` | On Review: open the next or previous session |
| `?` | Keyboard shortcuts |
| `G` then a letter | Go to a page |
| `Esc` | Close or cancel the topmost thing |

Single-key shortcuts work outside text fields and turn off in **Settings > General**. The full list lives in the
Keyboard shortcuts sheet, generated from the bindings table so it cannot drift.
