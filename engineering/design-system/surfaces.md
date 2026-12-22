# Surfaces

A surface is anything that holds content: a card, a row, a panel, a dialog, a toast, a chart. This page gives each its
anatomy, variants and states; fills and shadows by layer are in
[foundations.md](foundations.md#surfaces-and-elevation), motion in [motion.md](motion.md), and the surfaces of a
session's chat in [chat.md](chat.md). Each section names its component ([components.md](components.md)).

## Choosing a surface

- One object a person opens or acts on: a [card](#cards). Many objects of one kind: [rows](#rows-and-lists) or a
  [table](#tables), never a column of cards.
- A small task tied to one control: a [popover](#popovers). A decision that blocks, or a loss that needs consent: a
  [dialog](#dialogs). The result of what you just did: a [toast](#toasts). A problem or fact about the app or one place
  in it: a [banner or callout](#banners-and-callouts). Nothing yet: an [empty state](#empty-states).

## Cards

`Card` (`card.tsx`). A card is one object a person can open or act on: a session on the Home board, a stat, a file in a
diff.

- `rounded-card` (14px), `bg-canvas`, `shadow-card`: it sits on a panel of the same fill and reads by its ring and lit
  top edge. Padding 12px at the top and foot, 14px at the sides; 4px between lines.
- Title: `text-ui` 500 after a 13px agent logo or icon, 8px apart; two lines at most, then an ellipsis. A session's logo
  is in colour, named, and its tooltip says agent, mode and model. Body: one `text-ui-sm` line in `text-muted`, what
  the object is doing now, shimmering while it is live; a request waiting on you is up to two lines in `--text`. Body
  and footer start under the title, past the logo.
- Footer, 6px below, in `text-ui-sm` `text-icon-faint` with `tabular-nums` and 8px gaps: the state badge only when the
  column does not already say it, the age, the change size (`+a -d`, a zero count hidden), the owner's 20px avatar when
  it is not yours, then the one action as a card-size button ([controls.md](controls.md#buttons)) at the trailing end.
  Its fill follows [One main action per view](controls.md#one-main-action-per-view). A parent's subsessions are one
  fact, the tree mark and the total, then how many need you and how many failed when any do, the whole split in its
  tooltip and name; the overlaps chip keeps its number and drops its word under 30rem of footer. The footer
  (`CardFooter`) keeps the avatar and the action at the trailing end of its first line; the facts take the room left,
  the badge's words truncating first, and only where a narrow column leaves no other room do they flow as peers onto
  a second line beside the action ([layout.md](layout.md#rows-keep-one-line)).
- The whole card is one focus stop and opens its object; the action button is the only other target. Name the one action
  the object needs ([status-identity.md](status-identity.md#actions-by-state)); the rest goes in its hover card or menu.
- Hover, when the card opens something: `shadow-card-hover`. Selected, while its popover is open (a reply to its
  agent): `bg-selection` over the whole card, never a ring. A transparent 1px border keeps its edge in forced colours.
- Loading: a card-shaped [skeleton](#loading) of two text bars, an age bar and a button box.

## Rows and lists

`ListRow` (`list-row.tsx`). A row is one line in a list: a file, a member, a child in a fold. Sidebar rows:
[layout.md](layout.md#session-rows).

- `--row-height` (30px), `rounded-control` (8px), padding 10px leading and 4px trailing, 8px gap. A 14px leading icon in
  `text-icon-faint` or a status mark; the label in `text-ui` `text-muted`; trailing meta in `text-ui-sm`,
  `tabular-nums`.
- Rest: no fill. Hover: `bg-hover`. Selected or current: `bg-selection` over the whole row, the label in `text-text` at
  500 ([foundations.md](foundations.md#surfaces)). Actions follow [Row actions](controls.md#row-actions). A long label
  truncates; meta, counts and buttons never shrink or wrap.
- A scrolling list fades the edge that hides content with a mask (`FadeStrip`), never a coloured overlay: 16px at the
  top and 12px at the bottom of the chat, 22px on a sideways strip. The fade goes once the end is reached. A mouse's
  upright wheel scrolls a sideways strip until it reaches an end, then scrolls the page.

### Folds

- A fold is a titled group that opens in place (Subsessions, a section of Details): a 30px `rounded-control` header with
  a 14px chevron-right in `text-icon-faint` that turns 90 degrees when open, the title in `text-ui` 500 `text-text` and
  its count; children are 30px rows indented 30px ([motion.md](motion.md#folds)). Folds stacked above the composer open
  upward, so the header stays under the pointer. The "How it works" fold under a help line
  ([wording.md](wording.md#where-detail-goes)) has the same chevron and starts closed: `HowItWorks`, a 24px trigger
  in `text-ui-sm` `text-muted` and its text 6px under it in the same style.

### Inset list

- A grouped list for sets like workspaces, connections, logins: `rounded-card`, `shadow-card`, rows divided by
  `border-seam` and clipped to the corners.
- A row is 56px with two lines, 44px with one; 16px gutters, 12px gap, a 24px leading icon or tile, the title in
  `text-ui` 500 over a `text-ui-sm` line. A row that opens something is one button named by its content, fills
  `bg-hover` under the pointer and ends in a 14px chevron. A 44px foot row may hold one link, such as Manage workspaces.
- On a phone a session row is 62px: its status mark, the title over a meta line, and its one action as a Small button
  ([layout.md](layout.md#phone)).

## Tables

A table is for rows that share columns a person compares: members, past questions, cost. It has no component yet:
build its rows on a [card](#cards).

| Part | Value |
| --- | --- |
| Header row | 36px, `text-ui-sm` `--icon-faint`, over a 1px `--seam` line; the same padding as the rows |
| Row | 44px with one line; at least 54px with a 30px avatar and two lines. Padding 14px leading, 10px trailing; 10px between columns |
| First column | Takes the remaining width, at least 150px. The name in `text-ui` 500 `text-text`; a second line in `text-ui-sm` `--icon-faint` |
| Other cells | `text-ui-sm` `text-muted`, figures in `tabular-nums`; a person is a 20px avatar and their name |
| Fixed columns | Each fits its longest value at Default text size, on the 4px grid: a select (a role) 140px, a count 96px, a person 144px, the `...` menu 30px. A column of words, such as a role or "Every workspace", is sized in `--text-ui-sm` (`calc(var(--text-ui-sm)*11.7)` for 140px) so it grows with the text size |
| Groups | A group row is a `text-eyebrow` label, its count and at most one short note, with a `--seam` line above it; rows inside a group have no dividers |
| Hover, selected, focus | `bg-hover`; `bg-selection` while the row's detail is open; `focusRingInset` |

- Labels and cells truncate. A value a person changes in place, such as a member's role, is a quiet select in its
  cell ([forms.md](forms.md#selects-and-comboboxes)); actions follow [Row actions](controls.md#row-actions).
- A row that unfolds detail, such as a member's devices, keeps `bg-hover` while open and shows the detail under its
  first column's text, across the remaining columns.
- Counts that summarise the table sit in a stat strip above it: one card of equal cells split by `--seam` hairlines,
  each a `text-ui-sm` label, the figure in `text-stat` and one `text-ui-sm` `--icon-faint` line. A figure that waits
  on the viewer takes `--state-needs-you`.
- Under 768px a table becomes an [inset list](#inset-list) ([layout.md](layout.md#phone)).

## Icon tiles and wells

`IconTile` (`icon-tile.tsx`). An icon tile is a square that names a kind of thing beside its title: `bg-soft` with the
lit edge and the icon in `text-muted`, or for a tone `bg-<tone>-soft` with the icon in the tone.

| Tile | Icon | Radius | Where |
| --- | --- | --- | --- |
| 20px | 12px | `rounded-chip` | Tool tiles in a work summary ([chat.md](chat.md#work-and-steps)) |
| 24px | 14px | `rounded-control-sm` | Activity rows, inset-list rows, palette results |
| 28px | 14px | `rounded-control` | Banners and callouts, hover-card previews |
| 32px | 16px | `rounded-control` | Dialog headers, request and moment card heads |

A well is a quiet block inside a card, dialog or panel that holds facts or output: `bg-soft`, a 1px `--seam` border
(not an inset ring: line numbers and diff tints inside would paint over a ring, and forced colours drop it), padding
10px 12px, `rounded-control` inside a card or dialog and `rounded-panel` when it stands alone in a panel. Every well
takes its surface from one class, `well` (`code.tsx`), and adds only its padding and type. A code well is a well of
machine text (`CodeBlock`): `font-code` 12/20 `text-text`, padding 8px 12px, Copy at its trailing top. Its lines do
not wrap and it scrolls sideways, except an error and a command you are asked to approve, which wrap, so the whole of
it is in view.

## Panels

- A panel is a frame surface: the main panel, a page's side panel, a workbench panel ([layout.md](layout.md)).
  `bg-canvas`, `rounded-panel` (12px), `shadow-panel` (no drop shadow). Cards, rows and wells go inside.
- Header (`PaneHeader`): `--toolbar-height` (44px) on a page panel, `--panel-head-height` (34px) on a workbench panel;
  padding 14px; the title in `text-ui` 500 over a `border-seam` line. The body scrolls; the header stays.

## Dialogs

`Dialog` (`dialog.tsx`); an alert is `AlertDialog` (`alert-dialog.tsx`). A dialog asks for one decision and blocks the
page until it gets it.

- Width 480px by default (Close session, Hand off, Watch); 400px for a confirm with one consequence and one action
  (Delete, Kill, Stop shell); 640px for a wide form, one with two columns or long text, such as Add note. Only
  Keyboard shortcuts is wider ([screens.md](screens.md#command-palette-and-other-overlays)). `DialogContent` takes
  them as `size`: `sm`, `md` (the default) and `lg`; an alert starts at `sm`. Each is `min(width, 100%)` inside a 24px
  window margin; taller content scrolls in the body. In the phone layout (under 768px)
  a dialog becomes a [bottom sheet](#sheets).
- Surface: `bg-raised`, `rounded-dialog` (16px), `shadow-dialog`, over `--scrim` (no blur).
- Header: padding 16px, 14px trailing, 12px gap. A 32px [icon tile](#icon-tiles-and-wells) names the kind: the icon of
  the command that opened it, passed as `icon` to `DialogHeader` or `AlertDialogHeader`; a person gets their avatar;
  only Delete and Kill get `bg-state-failed-soft` with a `text-state-failed` icon (`danger`). A list of people or
  targets to pick from, such as Hand off, is an [inset list](#inset-list) of rows. The title is the
  question, in `text-title`; a form that creates something takes a noun instead (New schedule, New template). Under it
  the subject (a session title in `text-ui` 500, one line) and at most one sentence in `text-muted`. A 26px close button
  sits top right, except on an alert.
- An alert is a dialog that confirms what cannot be undone: close, kill or delete a session, free its sandbox, delete
  a template or a schedule. It has no close button; Cancel takes focus with its ring showing
  ([layout.md](layout.md#focus-and-keyboard)); the footer's leading end shows the `Esc` keycap and "keeps it", except
  on a touch screen and in the phone layout, where no key is at hand, and wherever Escape would not keep it: while the
  action runs, and on an alert that ignores Escape, such as a request for control that passes when its countdown ends
  (`AlertDialogFooter escapeHint={false}`). An alert with a second choice or long button labels takes 480px, so the
  hint and the buttons share one row.
- A delete started from a row or a menu asks in a 400px alert. A confirm popover is only for a second step inside a
  dialog or a form, where a second dialog may not open.
- Body: padding 16px; form rows 16px apart and other blocks 14px ([forms.md](forms.md#form-layout)). Facts are rows or
  a [well](#icon-tiles-and-wells), not paragraphs.
- Footer: padding 14px, 16px leading, Default (32px) buttons per [controls.md](controls.md#one-main-action-per-view):
  Cancel, then the action named by its verb ("Close session", "Hand off to Bob"), `danger` only for a loss. The action
  stays off until every required field is set ([forms.md](forms.md#form-layout)).
- Outcomes that differ (Mark complete, Close as merged, Close as abandoned) are choice rows with one line each. Nothing
  is preselected; the action reads "Pick an outcome" and stays off until one is picked, then names it.
- Busy: the dialog stays open, the action is busy ([controls.md](controls.md#buttons)) and Cancel is off. After 5
  seconds without an answer (`optimisticDeadlineMs` in `web/src/store/optimistic.ts`) the footer's leading end says
  "Still waiting for the server…" and Cancel becomes Close. Failed: a failed callout in the body holds the real error
  in a code well, and both buttons work again.
- Focus and Esc: [layout.md](layout.md#escape-and-focus-return); Esc keeps any draft. Do not open a dialog over a
  dialog: a second step is a [popover](#popovers) under its button or a step inside the same dialog.

## Sheets

- Bottom sheet, in the phone layout: full width, top corners `rounded-dialog`, at most the window height less 52px,
  over the scrim, scrolling inside itself. The title row comes first with **Close** at its right; the footer's buttons
  stack full width, the main action on top. How sheets open and close: [layout.md](layout.md#phone).
- Slide-out (`SlideOut`): a surface that slides out of the sidebar's edge, clipped there, with no scrim: the session
  hover card docked to its row, the Launch again card. `shadow-dialog` when it holds a task, `shadow-overlay` when it
  previews. With the sidebar hidden it comes from the window edge.

## Popovers

- `Popover` (`popover.tsx`). A popover holds a small task tied to one control: a schedule, a filter, a confirm under
  its button. `bg-raised`, `rounded-panel`, `shadow-overlay`, beside its trigger. The title in `text-ui` 500, at most
  one line of help in `text-ui-sm` `text-muted`, then the choices. A choice inside is a draft until Save; Cancel or Esc
  drops it.
- A confirm popover (344px, padding 13px 14px 12px) states the one consequence and holds Cancel and the action. Menus
  and hover cards are controls ([controls.md](controls.md#menus)).

## Toasts

`Toaster` (`toast.tsx`) shows the toasts code raises with `toast()` from `sonner`. A toast reports the result of
something you just did, or a session event you asked to hear about (a watch notice, an Assistant notice), to the side,
without blocking. It names the session it is about. Something you must act on later is Needs you or a callout instead.

| Part | Value |
| --- | --- |
| Place | Bottom right, 20px from both edges and above a page's docked bar (Review's decision), 372px wide. In the phone layout: centred, 8px above the tab bar or the composer, as wide as the window less 16px each side |
| Surface | `bg-raised`, `rounded-panel`, `shadow-overlay`; padding 13px, 14px leading, 36px trailing; 11px between columns |
| Mark | 16px, 2px from the top so it sits on the title's first line: `CircleCheck` in `--state-done`, `CircleX` in `--state-failed`, `TriangleAlert` in `--state-warning`, `Info` in `--accent-mark`, or a `Spinner` while loading |
| Text | The title in `text-ui` 500, at most two lines; the subject under it in `text-ui-sm` `text-muted`, one line; 2px apart |
| Actions | At most two Small (28px) `secondary` buttons at the trailing end, centred on the text; two stack, 6px apart. They keep their size up to 40% of the toast, then truncate |
| Close | A 22px ghost icon button labelled Dismiss, a 12px `X` in `--icon-faint`, inset 8px from the top right; it shows on hover and focus, and always on a failed or sticky toast and on a touch screen |
| Countdown | A 1px line of `--text` at 16%, 14px in from each side, along the bottom, running down over the toast's 5 seconds ([tokens.md](tokens.md#component-values)) |

- A failed toast names what failed, then the real error after a colon in the server's words, machine text in
  `font-code` ([wording.md](wording.md#notices)). It is sticky: a `--state-failed` wash (`--tone-wash`) and
  `shadow-overlay-failed`, whose tone ring replaces the neutral one; no countdown. An error longer than the title's two
  lines shows its first line there and the whole text in a [code well](#icon-tiles-and-wells) that folds open under
  the subject. A failure offers Retry.
- A warning toast (`toast.warning`) takes a `--state-warning` wash and `shadow-overlay-warning` the same way.
- Retry turns the toast into a loading toast in place; its result then replaces it. A loading toast stays until its
  result replaces it. A long job shows 4px step segments and "Packaging / step 5 of 6".
- Up to four show, the newest nearest the corner. At rest the stack is folded: only the newest shows whole, and up to
  two behind it peek 10px each, scaled to 0.97 and 0.95, their content hidden. Hovering or focusing the stack fans it
  out, 10px apart, and pauses every countdown; under reduced motion the countdown line holds still.
- The stack is a `region` named "Notifications, Alt T", `aria-live="polite"`; a failed toast is `role="alert"`. Alt+T
  reaches the stack, ↑ ↓ move, Esc or Delete dismiss; a sideways swipe dismisses.

## Banners and callouts

`Callout` and `CalloutRow` (`callout.tsx`); a failure with Retry is `FailureCallout`. Both are notices: a sentence
about a problem or a fact, and what to do. A banner is about the whole app (not connected, server too old, an update)
and sits at the top of the main panel. A callout is about one place (a failed read, a stalled turn) and sits where the
problem is.

- Box: `rounded-card` with the lit edge, the tone at `--tone-wash` (6%) over `--canvas`, and a 1px ring of the tone at
  `--tone-ring` (20%). The sentence stays `--text` in every tone. Severity shows through the tile, the wash and the ring
  together, plus the icon's shape; never a line down the left edge, and never a coloured title alone.
- Row: at least 46px, padding 9px 9px 9px 10px, 11px gap. Text that wraps ends 9px from the foot, as a filled tile
  starts 9px from the top; a neutral tile has no fill of its own, so there the text keeps its leading at the top and
  the foot, one line centres on the tile, and buttons that drop under the text keep as much room below them as the
  first line keeps above its letters. A 28px [icon tile](#icon-tiles-and-wells) in `bg-<tone>-soft`, its 14px icon in
  the tone, level with the first line wherever the buttons beside it centre the text, so it stays beside the first
  line when the text wraps; the
  sentence in `text-ui` 500, then the detail in `text-ui-sm` `text-muted` on the same line, wrapping under it when
  narrow: one flow, never two columns; a detail that is its own paragraph, a list or a command starts under the
  sentence. At the trailing end one Small `secondary` button, and Dismiss where it can go away. The buttons drop under
  the text, at the trailing end, when the text would get narrower than 192px, and wrap onto a second line when they
  are wider than the callout. A banner's one button is `secondary`
  even when it is Update now ([controls.md](controls.md#one-main-action-per-view)); a second choice such as Continue
  anyway is a `quiet` text button.
- A notice that is one block of text, such as a raw error, has no sentence above it: the block is `text-ui` at 400.
- A fold under the row holds the raw error in a [code well](#icon-tiles-and-wells), indented 48px to the text.
- A grouped notice covers one problem in several things ("2 agents need you to sign in again"). Under its row sits one
  sub-row per thing, indented 48px to the text and 4px apart: a 34px [well](#icon-tiles-and-wells) with the thing's
  13px logo, its name, the raw error in `font-code` `text-muted` that truncates, and its own Small action (Sign in
  again).
- A failure is `role="alert"`, keeps the real error visible and offers Retry. Every other notice is `role="status"`.
- A notice card holds the notices about one tool's content, such as a diff: one `rounded-card` with `shadow-card`, a
  row each, divided by `--seam` lines, worst first. A row is at least 36px, padding 8px 12px: the tone's 14px icon in
  its colour (a neutral fact may show its own icon, such as a branch), then the sentence and its detail in one flow,
  then at most one Small action. The real error stays in its row, never folded away.

| Tone | Colour and icon | For |
| --- | --- | --- |
| Failed | `--state-failed`, `CircleX` | Something broke: not connected, a read failed, an update failed |
| Needs you | `--state-needs-you`, `CircleAlert` | A session or a request waits on the person: a session stopped until they sign in again |
| Warning | `--state-warning`, `TriangleAlert` | Incomplete or risky content; a limit at 80% or more, or at its limit; an agent or login signed out; work not published or parked; a server or app too old |
| Info | `--accent-mark`, `Info` | News: an update is available |
| Working | `--state-working`, `Spinner` | Something runs: an update applying its steps |
| Done | `--state-done`, `CircleCheck` | It worked: the update is in |
| Neutral | `--text` at 3%, a `--seam` ring, a muted tile | An offer or a plain fact |

- Banners sort by severity. Collapsed, the first shows with two peeking edges and "N more notices"; expanded, they stand
  6px apart. A short reconnect is a 30px pill ("Reconnecting / Your sessions keep running") on `bg-raised` with
  `shadow-overlay`, centred 12px below the top of the panels, not a red banner. It shows once the reconnect outlasts a
  blip (600ms) and is not read out: the connection announcer says it. A reconnect leaves the toolbar's quiet line to
  real failures.
- A callout row is a callout folded to one line above the composer ("Possibly stalled / No progress for 6 minutes"): a
  chevron, the title in its state's colour, the detail, up to two small actions and a `quiet` text button for a costly
  second choice (Resend last prompt). Its detail opens above the line. Padding 6px 8px; on touch the row is 44px tall.
  Narrow, the actions drop under the line and keep as much room below them as the line leaves above its letters; on
  touch a wrapped line of text buttons sits 14px under the buttons, so their 44px targets do not overlap.

## Empty states

`EmptyState` (`empty-state.tsx`). An empty state says what will appear here and offers the one action that fills it,
never "Nothing here."

- Centred: a 42px `rounded-full` circle of `--text` at 5% holding a 16px icon in `text-muted`; 16px below, the title in
  `text-title` with no full stop; 6px below, one line in `text-ui` `text-muted`, at most 300px wide, wrapped evenly;
  18px below, one Small button. It is `secondary` when the page already shows its main action, such as New template in
  the toolbar; otherwise it is the page's `primary`. When empty is good news ("Nothing needs you"), the circle is
  `bg-state-done-soft` with a `text-state-done` icon, and the page may show live work under it.
- Framed, on a page: a `rounded-card` block at least 264px tall, filled with `--text` at 3% and edged with a 1px inner
  ring of `--seam` (`ring-1 ring-inset ring-seam`); it casts no shadow. In a pane: no frame; padding 12px on top, 16px
  at the sides and foot.

## Stream field

`StreamField` (`web/src/components/stream-field.tsx`). Thin lines of a current flow down behind a view and part around
its message box like water around a stone, with a soft light pooled at the box. It is the one decorative background,
and it may show in two places only: behind an empty Enhanced conversation
([chat.md](chat.md#an-empty-conversation)), and behind the message box of New session.

- **Drawing.** `web/src/lib/streamlines.ts` traces the lines once per window: levels of the stream function of a
  current leaning 0.22 radians off straight down past an ellipse around the box, with two unequal eddies behind it,
  15px apart far from the box. Each point keeps the flow's travel time to it, which paces the motions. The field is
  centred on the box (the `around` element) and as wide as 3.5 boxes, so it fits a box of any width; a box narrower
  than three quarters of 680px draws every other line, 1.4px wide, so the spacing holds on a phone. The rest drawing
  is a grid of canvases 300px square at the display's density, capped at 2x, drawn by a worker
  (`web/src/lib/stream-host.ts`).
- **Colour.** The launch splash's run from tokens: `--series-7` at the top left through `--agent-pi`, `--series-1`
  and `--accent-mark` to `--series-3` at the bottom right, in each theme's values, as 16 solid bands along the run.
  Lines are 1px at full, 0.72 or 0.46, so some read as heavier currents.
- **Strength.** `full` where the field is the page's picture, as on New session; `calm`, at 0.8 of it, behind work. The lines
  sit at 0.24 in the dark theme and 0.26 in the light one, faded by distance: dimmer where they crowd the box's ends,
  strongest a little way out, and nothing at the field's edge, so a tall or wide window never shows where they stop.
- **Light.** One layer, still at rest: an ellipse pooled at the box, `--accent-mark` at `--tone-soft` in the dark theme and a
  lift toward white in the light one, so dark text near it gains contrast; and a faint `--series-7` wash at
  `--tone-wash` in the far top left. This and the launch splash are the only gradients and glows in the dashboard.
- **Words.** No line passes behind a word: text over the field sits on an oval plate of the surface's fill, spread
  52px past the text's box and soft over 40px more (`field-plate`). It is a shadow, so it never makes a scroller scroll.
  On New session the heading and the options row sit inside the calm ellipse around the box, which no line crosses;
  its notes and options sit on a rounded plate spread 16px and soft over 24px more
  (`field-plate-block`).
- **The still.** At rest, and always under reduced motion, the field is the rest drawing alone: plain continuous lines.
- It takes no pointer events, never changes layout, and draws behind everything else in its positioned parent, which
  isolates. Its motion is in [motion.md](motion.md#stream-field).

## Loading

- Patterns and timing: [motion.md](motion.md#loading). A fast load shows nothing. Data on screen stays during a refresh
  or poll. Stale figures dim to `--opacity-muted` beside a notice; the page never falls back to a skeleton.
- A skeleton (`Skeleton`) is shaped like the result from these pieces, filled with `--text` at 12%, one band sweeping
  the whole of it: a text line is a 10px `rounded-full` bar centred in its line box, 60% of its column for a title and
  40% for a second line; a time or count is a 24px bar; an avatar or status mark is a circle of its size; a badge or
  button is a box of its size and radius.
- An action in flight shows its spinner inside the button that started it ([controls.md](controls.md#buttons)).
  Background work reports through a loading [toast](#toasts); a thinking agent through the
  [live status](chat.md#the-dock).
- A progress bar (`ProgressBar`) is a 4px `rounded-full` track of its fill's colour at `--opacity-track`; with
  `role="meter"` or `role="progressbar"` it reports `value` of `max`. Its fill slides with `transform`, so a new value
  lays nothing out.
- A meter is a labelled progress bar for a limit: the label at the left in `text-ui-sm` `text-muted`; at the right the
  value in `text-ui-sm` 500 `text-text` and " of {limit}" in `text-muted`, `tabular-nums`; the bar 6px under them. The
  fill is `--accent-mark`, and `--state-warning` from 80% of the limit, at the limit included.
- A usage window of an agent login (`LoginMeters`, `web/src/components/agents/login-meters.tsx`) reads its share
  used ("42% used") in place of " of {limit}", with its reset time under the bar in `text-ui-sm` `text-muted`; its
  track is the fill's colour at `--tone-ring`.
- A limit a person sets below a meter's end is a line across its bar: 2px wide, `--text`, `rounded-full`, with a 1px
  `--canvas` ring that parts it from the fill, half the bar's height past each edge, at the limit's share of the bar.
  A login's usage limit is 8px tall on a 4px bar (`LoginMeters` `limit`), a machine's launch line 16px on 8px (`Room`,
  `web/src/routes/settings/room.tsx`). The line is hidden from a screen reader, and the meter's `aria-valuetext` says
  it ("62% used; use only up to 60%"). The placement is that of
  [ui-dsn](https://github.com/3xDevOps/ui-dsn)'s Context Compaction (`components/context-compaction`). The colour is
  not its orange: peach means Needs you and yellow warns here, and a limit its owner chose is no fault.

## Steps

`StepIndicator` (`step-indicator.tsx`). Steps show a task of a few stages: a step bar along the top of a wizard or a
Set up dialog, a step list down a launch.

- Each step leads with a mark in a 14px box: done is the Check in a ring in `--state-done`, current the Working mark
  held still (the step waits on the person, not on work), failed the Cross in `--state-failed`, and a step not reached
  its number in `text-ui-xs` `--icon-faint`. No hollow circle and no dot.
- Labels: the current step in `text-ui` 500 `text-text`, done steps in `text-muted`, steps not reached in
  `--icon-faint`. A result line under a label in `text-ui-sm` `text-muted` says what the step found; a failed step's
  line is the real error in `text-state-failed`.
- A step list runs down, its marks joined by a 1px `--seam` line; the current step may hold rows of detail under it. A
  step bar runs across, its steps joined by a 24px `--seam` line; a step already reached is a button that goes back.
- A wizard's step bar puts a result line under every step: "In progress" on the current one, "Not started" on one not
  reached, and what a reached step found ("project on main", "Claude Code ready"). A step reached but skipped, or left
  without what it asks for, keeps its number and its line says "Skipped". When the bar does not fit, it scrolls
  sideways with faded ends and keeps the current step in view.
- The current step has `aria-current="step"`; each mark's state is in the step's accessible name ("Agent, done").

## Code and diffs

- A code block: `rounded-panel`, a well (`bg-soft`), a 1px `--seam` border. A 36px header over a `--seam` line: a file
  icon, the path in 12px code `text-text`, `+a -d`, then "Show all 64 lines" and Copy at the trailing end.
- Body: `--font-code` 12/20 with 8px above and below; line numbers in a 34px column, right aligned, `text-muted` (faint
  text does not hold on `bg-soft`), and they stay put while the lines scroll; a 16px sign column. Lines never wrap; the
  block scrolls sideways. A fenced block in a reply names its language where a file would name its path.
- Each file in a diff is a card (`rounded-card`, `bg-canvas`, `shadow-card`), inset 8px in its list. Its 42px head
  sticks while its lines scroll: a chevron that turns, the file's type icon, the folder in `text-muted` and the name in
  `text-text` (the folder gives way first; the pair opens the file in Files), an Added, Deleted or Binary tag in the
  diff colours, the comment count, the size while folded, `+a -d`. A file card inside a box of its own, such as a
  memory's history, drops the card and keeps the lines.
- Lines are `--font-code` 12/20: the old and new numbers (right aligned, `text-icon-faint`, each as wide as the
  longest), an 18px sign column, the code; a wrapped line hangs under the code, not the sign. Added lines take
  `bg-diff-add-bg` across the full row and the sign in `text-diff-add`; removed lines `bg-diff-del-bg` and
  `text-diff-del`; the number cells take the tint a second time. No bar runs beside a changed line: its tint and sign
  say it.
- A hunk header is a 32px row in `text-muted` with an accent wash (`--tone-wash`).
- Commenting: hovering a line fades in a 16px `--accent-mark` "+" at the number edge; click picks the line, Shift-click
  a range; picked and commented lines tint `--accent-mark` at `--tone-soft` across the row, over their own tint. A
  comment is a card (`rounded-card`, the accent at `--tone-wash` over `--raised` with a `--tone-ring` ring, at most
  640px) indented to the code, or 12px in a panel under 480px; its head is the line range in `text-ui` 500; Edit and
  Delete show on hover and focus, always on a touch screen.

## File trees

- Rows are [list rows](#rows-and-lists), 30px: a 12px chevron in `text-icon-faint` that turns 90 degrees, an icon
  coloured by file type, the name in `text-text`. Indent guides are 1px structure lines.
- File types: code `--series-1`, data (JSON, CSV, notebooks) `--series-3`, pictures, video and sound `--series-5`;
  documents, archives and folders stay `text-muted`. No type takes a state colour.
- Hover `bg-hover`; selected `bg-selection`; the file open in the editor is at weight 500 and takes `bg-selection`
  while no other row is selected.
- Trailing: `+a -d` in the diff colours on a file the session changed, the summed `+a -d` in `text-icon-faint` on a
  folder that holds changes, a lock on a file the session may not read. On hover and focus a `...` button shows beside
  them; right-click opens the same menu.
- A list of changed files uses the same row: type icon, name, folder in `text-muted`, then a letter chip for an added
  (A), deleted (D) or binary (B) file in its diff colour, and `+a -d`.

## Charts

Charts are hand-drawn SVG; Insights > System uses recharts (`ChartContainer`, `web/src/components/ui/chart.tsx`).
Charts draw at once, with no growth on first view ([motion.md](motion.md#numbers)).

- Marks use `fill-*` and `stroke-*` token utilities or `currentColor`, never an inline colour except a member's own,
  and carry no shadow. An area is a flat tint of its colour at `--tone-soft`; no gradients.
- Outcomes take the state colours: Done `--state-done`, Failed `--state-failed`, Abandoned `--state-paused`. Categories
  take `--series-*` in order, line charts skipping slot 6 (peach). Members take their own member colour, with their
  initials beside the swatch.
- Nothing depends on colour alone: every colour has a text legend, failed bars also carry a stripe texture, and every
  mark is named by its label or a summary.
- Axis and legend text in `text-ui-xs` or `text-ui-sm`, `text-muted`, tabular figures; gridlines dashed `--seam`.
- A sequential scale (the activity heatmap): zero is a faint `--text` wash; levels 1 to 4 are `--accent-mark` at 24%,
  46%, 70% and 100%. A neutral count is a `fill-icon-faint` bar; an empty track is at `--opacity-track` (0.2).
- Legends count their series ("Failed 3"), and a stacked part prints its count inside it where the count fits. The
  tooltip (`bg-raised`, `rounded-panel`, `shadow-overlay`) shows on hover and keyboard focus, on the chart under the
  pointer only, and sits beside the bar it reads, slid back inside the chart where it would cross its edge: the date
  over a `--seam` line, a row per series with its swatch and count, then the total. A chart is one tab stop; Left,
  Right, Home and End move between points, and each point is named by its label (`role="img"`).
- A chart scaled with `preserveAspectRatio="none"` draws its strokes with `vector-effect: non-scaling-stroke`.
- The context window's grid cells and legend swatches are `rounded-xs` (2px).
- Stat tile (`StatTile`): a card with the label in `text-ui-sm` `text-muted`, the figure in `text-stat` (24/28, 500)
  with its unit after it in `text-ui` `text-muted` (`StatUnit`), detail lines, and a spark pinned to the foot so tiles
  in a row align. A spark is a line over its area, ending in a 6px mark for now; before two readings it is a dashed
  baseline. A figure of a limit at 80% or more, and its spark or meter, take `--state-warning` (`warning`).
- A value read on a timer, such as a 5-second poll, updates in place: it does not roll, glide or redraw its chart
  with motion.

## Trace waterfall

The Trace view draws a session's turns, tool calls and subagents as bars on one time axis.

- Rows 30px (44px on touch); the name column is 30% of the trace, from 256px to 400px, or 72% of a trace under 561px
  wide; 14px indent per level (10px narrow), six levels at most. Each row: a chevron when it has children, a 20px
  [icon tile](#icon-tiles-and-wells) with the kind's icon or the agent's logo on the session and a subsession, the
  name in `text-ui` (500 for a parent), its detail in `text-ui-sm` `text-muted`, then "+N" when folded or the span's
  status mark when it waits, failed or runs. Hover `bg-hover`; selected `bg-selection` with the name at 500; keyboard
  focus an inset ring.
- Bars are 14px tall, 8px from the row's top, 4px radius: their colour at `--tone-ring` (20%) with a 0.75px inner edge
  at 55%, a failed bar at `--tone-strong` (33%); hovered or selected, the edge is 1px at full colour. Running is
  `--state-working` with the live shimmer; a finished step `--accent-mark`; a finished subsession `--state-done`;
  failed `--state-failed`; waiting on a person `--state-needs-you`; stopped `--state-paused`; a turn, a group or the
  session `--text` at 7% with its edge at 14%. In forced-colors mode each bar gets a 1px outline inside its edge.
- Segments inside a bar are 6px tall: model time in `--text` at `--tone-soft`, tool calls in the accent. The session's
  own row draws its state history: each state's span in its soft fill; idle, ended and other neutral spans in `--text`
  at `--tone-soft`.
- The duration sits 6px after the bar in `text-ui-sm`; near the track's end it slides back by its own width over the
  bar's end. A bar that starts past the track's end, as a zoom leaves the later ones, has none. "Slowest" is a neutral [badge](controls.md#counts-and-tags) after it, not a warning; under 561px the
  duration moves into the name column and the slowest span shows a snail.
- Gridlines are 1px of `--text` at `--tone-wash`. Idle stretches are drawn short, as a `--chrome` band with `--seam`
  edges and an "idle 10m" label in the axis; history not loaded is hatched; the now line is 1px of `--state-working`
  at 70% under a cap on the axis: a 2 by 8px stroke of the same colour, never a dot.
- Stats strip: 12px above and below, cells split by 1px `--seam` lines, each a label in `text-ui-sm` `text-muted` over
  its figure in `text-prose` 500 `tabular-nums`; one row while each cell gets 96px, else two rows; under 561px three to
  a row. The last cell fills its row.
- Jump to now is a Small `secondary` button centred in a bar under the rows, over a `--seam` line, so it never covers
  the last row. It enters like an overlay and names what arrived since the person scrolled away ("Jump to now / 2
  new").

## Lanes

Home's Lanes view draws one lane per session on a time axis. The chart rules above apply.

- The lanes sit in a `rounded-card` well (`bg-soft`). A lane is 44px; a subsession's lane is 34px under its parent,
  joined by a 1.4px elbow in `--text` at 16%. The label column is 272px; section headers are 34px with a chevron and a
  count.
- Bars are 24px (16px for a subsession), 1px between state spans (neighbours of one fill draw as one), 6px radius at the
  ends. A span is its state's colour at `--lane-tint` (26%) with a 1px ring of it at `--tone-strong`; its text is
  `text-ui-xs` 500, inside a bar 100px or wider and beside it otherwise.
- Spans take their state colour; Finished: review takes `--accent-mark`. A live working bar ends in a 2px cap at its now
  edge. Needs you is hatched, and a live one ends in a "Needs you" pill (`rounded-full`, `bg-canvas`) led by the
  Needs you mark. Starting is hollow with a dashed `--seam` edge; history not loaded is hollow with a dotted
  `--icon-faint` edge.
- A bar that starts before the window fades in over its first 28px through a mask, not a colour.
- The axis is 32px with tabular labels over dashed `--seam` gridlines; the now line is 1px of `--text-muted` under a
  "now" chip. Hover `bg-hover`; selected `bg-selection`; keyboard focus an inset ring.
- Messages between sessions: a filled 7px mark where a message left and a ring where it arrived, each cut from the bar
  by a 2px ring of the lane's fill; a live message draws an arrow ([motion.md](motion.md#live-loops)). These are chart
  points on a time axis, like a scatter mark, not status: they never stand for a session's state, never glow and never
  pulse, so the dot ban does not cover them. A mark's hit target is as wide as a bar is tall and 12px deep; a link's
  hit path is 16px wide. Dragging a track to look back selects no text.
- A legend under the lanes names every fill and link; every encoding differs by line style or marker, not colour alone.
