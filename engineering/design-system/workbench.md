# Workbench

A session page puts its chat on the left and its tools on the right as cards a person arranges: the workbench. Several
tools can be open at once, side by side or stacked, for example Browser above Terminal. How the workbench moves is in
[motion.md](motion.md#workbench); its sizes are tokens ([tokens.md](tokens.md#workbench)).

## The session toolbar

The session toolbar runs across the whole work area on the frame (`--chrome`), above the cards; under it the chat and
each panel are separate cards, 8px apart. It is `--toolbar-height` (44px), padding 0 8px 0 10px, and holds, left to
right:

1. The workspace crumb ([layout.md](layout.md#toolbar)), which opens Home on that workspace. The tile's tab names the
   session, so the toolbar's title is for screen readers only.
2. The [state badge](status-identity.md#state-badge), or the Session tree chip on a session with a tree.
3. The people on the session as a [stack](status-identity.md#stacks), then the controller's name in `text-ui-sm`
   `text-muted` ("You" when it is you), then **Take control** or **Release** as a Small `secondary` button, while the
   session is shared.
4. The state's reason and facts in `text-ui-sm` `text-muted`, which take the spare room and truncate first. While
   a panel is expanded over the chat card, or panels lie over its right side, the access badges from its head follow
   them; panels that cover the card leave its head, and the badges, in sight.
5. The session's actions: the pull request, the main action, **Side questions** and the session menu (`⋯`), on the
   tile that carries the session's controls.
6. A 1px by 18px `--seam` rule, the [panel bar](#panels) and **Layout**, on every tile.

**Show sidebar** sits in the tile strip above the toolbar while the sidebar is hidden. When the toolbar runs short it gives
way in this order: the parent crumb and the word "Layout" drop, the state badge and the people drop their words, then
the chips drop theirs; only then do Side questions and the pull request move into the session menu. The reason truncates
down to 96px, and the crumb and the word "Layout" give way to keep it there; under 96px the reason goes before anything
else does. The panel bar never folds and never leaves the toolbar.

## The chat card

The chat is always the leftmost card: `--canvas`, `rounded-panel`, `shadow-panel`. Its head is `--panel-head-height`
(34px) over a 1px `--seam` line and holds the view switch **Chat**, **Run** and **Trace**, a segmented
[tab list](controls.md#tabs) with an icon per view. A Standard session shows its agent's terminal in place of Chat. A
card showing a panel's view, opened in a tile of its own, names that view (its icon and name) before the switch. At the
head's trailing end sit the access badges: the access tier unless it is Default (Root access as a warning badge, Isolated
neutral), then Always allow (Always allow on as a warning badge, Auto-allow neutral). Their words truncate before the
switch gives way, and they keep clear of **Hide chat** while the chat peeks over an expanded panel. The
chat itself is drawn in [chat.md](chat.md).

## Panels

Five panels, in this fixed order: **Details**, **Changes** (with its file count), **Files**, **Terminal**, **Browser**.

- The panel bar sits in the toolbar after a 1px by 18px `--seam` rule: a sunk track (`shadow-sunk` and a `--seam` ring)
  of 26px chips. An open panel's chip is on: `bg-chosen` with `shadow-chosen`, its label, icon and count in `--text`
  ([controls.md](controls.md#on-chosen-and-current)); any number can be open. Click toggles; the
  tooltip says "Open Terminal" or "Close Terminal".
- After the bar, **Layout** (28px): a picture of the current layout, the word, a chevron.
- Each panel is a frame card (`--canvas`, `rounded-panel`, `shadow-panel`) with a `--panel-head-height` (34px) header
  over a 1px `--seam` line: its icon, its name at weight 500, then **Expand**, **Move** and **Close** as 24px icon
  buttons that name the panel ("Expand Browser"). A tool's panel (Terminal, Browser) puts its own toolbar in the
  header in place of the name (`HeadTools` in `head-tools.tsx`); a press on the toolbar's empty space drags the panel
  as the icon does.
- The chat card stays leftmost. Only Expand covers it.
- In a tile whose chat card shows one of these views (opened in a tile of its own), that view's chip stays pressed and
  does nothing; its tooltip says it is the tile's main view. It keeps the pressed look at full colour, not the disabled
  dimming.

## Opening and placing

- Someone who never arranged panels gets the chat with Details open. **Build** (Browser above Terminal) is one click in
  the Layout menu.
- The first panel opens alone beside the chat. The panel side starts at 30% of the width for Details and Files, half for
  the others. A panel that joins widens the panel side to its own starting share when the side is narrower.
- Each next panel goes under the last panel of the last column. Once that column holds two and the window has room, the
  next one starts a column to its right. So Browser, then Terminal, gives Browser above Terminal in two clicks.
- **Move** opens a menu: **Move up**, **Move down**, **Put beside Browser**, **Put below Changes** (named after the real
  neighbour), then **Open in its own tile**, or **Open in a new tab** where the tiles have no room to split. An item
  that cannot apply is disabled; "No room" says why when the window is too narrow. Its last line: "Or drag the panel
  by its header."
- **Drag.** Drag a panel by its header (its icon turns into a grip under the pointer), or drag a chip from the panel bar
  onto the workbench. A drag starts after 5px of movement. Other panels show a dashed `--accent-mark` outline; the half
  of the panel under the pointer (top, bottom, left or right) fills `bg-accent-soft` with a 1.5px `--accent-mark` ring,
  or grey when it cannot fit. A chip by the pointer says the result in `--accent-text` ("Put above Details", "Open below
  Browser"), or "No room beside at this width" in `--text-muted`. The dragged panel dims to `--opacity-muted` at
  `--scale-lift`. Release places it; `Esc` cancels. A shaky click on a chip that ends on the chip is still a click.
- A panel dragged over another tile, over the tile strip, or within 24px of the workbench's right or bottom edge leaves
  the workbench and becomes a [tile drag](#several-sessions): released, its view opens in that tile, in a new tab, or
  in a tile of its own split off at that edge.
- Content can open a panel: the chat's **In Terminal**, **In Browser** and **Review** open it, or flash a 1.5px
  `--accent-mark` ring on it for 900ms when it is already open.

## Resizing

- The 8px gaps between cards are the handles: chat and panels, column and column, panel and panel. Each shows a 4 by
  22px grip at `--text` 14%; under the pointer, with focus or while dragging, a 2px `--accent-mark` line and an accent
  grip.
- Drag to resize. With focus, arrow keys move 16px, `⇧` with an arrow 64px, `Home` and `End` to either end.
  Double-click splits the two sides evenly.
  `Esc` while dragging puts the sizes back.
- While dragging, sizes go straight to CSS variables; React renders once, on release.

## Expanding

- **Expand** grows the panel from its own place over the whole workbench, with `shadow-dialog`. The chat and the other
  panels become inert.
- An expanded panel's header holds **Chat**, which slides the chat over it from the left (42% of the width, at most
  440px, with a click-away layer behind), and **Back to layout** with an `Esc` keycap.
- While a panel is expanded, the panel bar switches which panel is full size; the expanded panel's chip, or **Back to
  layout**, or `Esc` outside a field, restores the layout exactly. A panel content opens meanwhile, such as Changes
  from the chat's **Review**, opens at what it asked for, full size.
- The keyboard stays on the head: **Expand** hands it to **Back to layout** and back, and **Hide chat** to **Chat**.

## Minimum sizes and narrow windows

The chat's and panels' minimum sizes are tokens ([tokens.md](tokens.md#workbench)).

- When the columns do not fit beside a 380px chat, they stack into one column until the window widens. The Layout menu
  then says "Side by side comes back when the window is wider."
- Where the chat would keep under 300px, the panels lie over it with `shadow-dialog`, so they read as resting on top.
  Where it would keep under 240px, they cover it but its head: they start 8px under it, and its **Chat** and **Trace**
  close them to show that view.
- When a column holds more panels than fit at 150px each, the least recently used fold to their header with a **Show**
  chevron. Clicking a folded header unfolds it and folds the next least used.
- Under 1000px of toolbar, the parent crumbs and the word "Layout" drop. Under 760px, the chips drop their words and
  keep icon, tooltip and pressed state.

## Layouts and what is remembered

- The **Layout** menu offers presets, each with its picture: **Chat only**, **Chat + Details**, **Build** (Browser over
  Terminal), **Review** (Changes wide, Files beside), **Watch** (Browser large, Terminal under). A preset that needs a
  panel the page lacks is not listed.
- **Save this layout** adds the current one under "Saved", each with a remove button.
- Where panels sit and their sizes are one layout, remembered on this device and used in every session there. Which
  views a session has open is remembered with the session; a panel open there that the layout lacks is placed as
  opening it would place it. Expand is not part of it.
- Details is open by default. In a tile alone, where it fits beside a 380px chat, its state is remembered on the device;
  in a tile beside others or a narrower one it opens on demand. Beside a lone tile it gives way to a subagent or Side
  questions.
- A preset or a saved layout opens exactly its panels and closes the others, leaving out the tile's own view and a view
  another tile shows.
- Closing a panel hides it. Terminal keeps running and Changes and Files keep their drafts while closed.

## Keyboard and announcements

- Every chip, header button and handle is reachable with Tab. Handles are separators named "Resize chat and panels",
  "Resize columns" or "Resize Browser and Terminal", with their current size as the value. `⌘.` toggles Details.
- Each change is announced in a polite live region: "Browser opened", "Terminal placed below Browser", "Layout
  restored", "Move cancelled".

## Several sessions

A tile is one session with its own workbench. **Open to the side** (`⌘Enter`) puts another session in a tile beside
the current one. Panels are this session's tools; tiles are other sessions.

- Tiles stand `--panel-gap` apart on the frame. Each starts with its strip of session tabs on the frame; the current
  tab of the focused tile is underlined in `--accent-mark`. The tile in the top right corner ends its strip with the
  [status pill](screens.md#the-status-pill), its most urgent count only, after Split right, Split down and Maximize.
- The Session tree, a subagent and Side questions open as cards right of the workbench, `--panel-gap` from it, where
  the chat keeps 560px beside a panel; otherwise as sheets.
- A phone has no workbench: the chat card fills the view, and each tool panel is a view of its own in the phone's view
  tabs. Details opens as a sheet from the session's menu.
