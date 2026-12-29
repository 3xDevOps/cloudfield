# Foundations

The rules every screen is built on: which colour does which job, how text is set, how corners, depth and spacing
work, which icons to use, how to separate things, and the two things the dashboard never draws. Values live in
[tokens.md](tokens.md); this page says when to use each one. Code names the token, never the value.

## Colour roles

Cloudfield is dark-first: design and judge a screen in the dark theme, then check light. Dark is the default theme;
light and system (which follows `prefers-color-scheme` live) are the others. `web/src/app/layout.tsx` applies the
stored theme before the first paint, so a page never flashes the wrong theme, and the desktop and Android windows open
dark. The light theme keeps every role on this page and darkens each colour until the contrast test passes.

The dashboard is a dense work tool on calm, neutral surfaces. Use only the colours in [tokens.md](tokens.md#colour):
no other saturated colour, no gradient, no backdrop blur. The [stream field](surfaces.md#stream-field) is the one
background with a gradient light.

### Surfaces

The dashboard has three layers and four fills that sit on them.

| Role | Token | Use it for |
| --- | --- | --- |
| Frame | `--chrome` (`bg-chrome`) | The top bar, the sidebar and the gutter around panels. |
| Panel | `--canvas` (`bg-canvas`) | The main panel, side panels, and the cards and fields on them. |
| Floating | `--raised` (`bg-raised`) | Menus, popovers, hover cards, tooltips, toasts, dialogs. |
| Quiet fill | `--soft` (`bg-soft`) | Secondary buttons, chips, keycaps, wells, segmented tracks, quote blocks inside a panel. |
| Hover | `--hover` (`bg-hover`) | Under the pointer on a panel or a floating surface: buttons, menu items, list rows. |
| Navigation hover | `--hover-chrome` (`bg-hover-chrome`) | Under the pointer in the frame: sidebar rows, page tabs, breadcrumb links, sidebar group headers. |
| Selected | `--selection` (`bg-selection`) | A selected row: the open session's row, a selected list row, the current settings page in its nav. |
| On | `--chosen` (`bg-chosen`) | A control that is on, chosen or current: a pressed toggle, a toggle-bar chip, a chosen segment, the current page tab or head chip. |

Values are in [tokens.md](tokens.md#surfaces).

- Panels sit inset on the frame, and a panel never sits inside another panel. The frame colour appears inside a panel
  only as a board column's well on Home ([screens.md](screens.md#home)) and as the fill of a state badge in a muted
  colour ([status-identity.md](status-identity.md#state-badge)). The well is the deepest fill, so the cards in it stand
  out.
- `--soft` is a resting fill. Do not use it for hover; hover is `--hover` on panels and `--hover-chrome` in the frame.
- `--raised` is for things that float above the page. Do not use it for a panel, a card or a resting button.
- A selected row takes `--selection` over its whole box, its text in `--text` at weight 500. Hover takes the hover
  fill and keeps the weight. No ring and no edge mark a selected row
  ([No left-edge stripes](#no-left-edge-stripes)). Keyboard focus is the sky focus ring, except on a text field, which
  shows focus on its own ring ([forms.md](forms.md#fields)). Faint text inside a selected row becomes
  `--text-muted` ([Contrast](#contrast)).
- A control that is on takes `--chosen` over its whole box and the 1px `shadow-chosen` ring, its label and icon in
  `--text`; off, its label is `--text-muted`. Hover never changes it. The numbers are in
  [controls.md](controls.md#on-chosen-and-current).

### Text

| Level | Token | Use it for |
| --- | --- | --- |
| Primary | `--text` (`text-text`) | Titles, labels, values, body text. |
| Secondary | `--text-muted` (`text-muted`) | Descriptions, secondary lines, resting rows and tabs and their icons. |
| Faint | `--icon-faint` (`text-icon-faint`) | Hints, placeholders, times and meta on `--chrome` and `--canvas`; decorative icons and disabled text anywhere. |

Three levels are enough; do not make a fourth with opacity. Session rows add two: `--text-recede` for a read title and
`--text-unread` for an unread one; see [status-identity.md](status-identity.md#unread).

### Lines

- `--seam` (`--text` at 10%) is every border and divider, on any surface. It is the default border colour.
- `--control-border` is only the box of an unchecked checkbox or radio, which must hold 3:1 on its
  surface, hovered or not. Fields draw their edge with `shadow-field`, not with this colour.

### Ink, peach and sky

Three colours do three jobs, and none borrows another's.

| Colour | Tokens | Means | Never |
| --- | --- | --- | --- |
| Ink | `--accent-fill` (`bg-action`), text `--on-accent` | Act: the one primary button in a view; checked checkboxes, radios and switches. | Status, decoration, a second primary button in the same view. |
| Peach | `--state-needs-you` | Needs you: the mark, the badge, the count, the countdown and the ring of a request card. | A button fill, a link, a warning, decoration. |
| Sky | `--accent-text` (links, info text), `--accent-mark` (`bg-accent`), `--focus-ring` | Links, info, progress fills, drop targets, the resize line under the pointer, the unread stroke, the Finished: review state, overlaps (edit bars, Lanes brackets, the overlap count), keyboard focus. | A selected row's fill or ring, a checked control. |

- One primary button per view. Its hover is `bg-action-hover` and its pressed state `bg-action-pressed`.
- Ink acts everywhere, also inside a request card, so peach is never something to press: it only says what waits on you.
- Finished: review, a reported success waiting for its owner, is sky because it asks nothing. It is never peach.
- Do: an ink **Allow** as a request card's main answer, with **Reject** secondary beside it, inside the card's peach
  ring. Do not: a peach **Allow**, **Save**, **Launch** or **Retry**; a peach button reads as an alert.

### State colours

A session's state has one colour: working mauve `--state-working`, Needs you peach, done green `--state-done`, failed
red `--state-failed`, paused grey `--state-paused`, and `--text-muted` for the waits, turn ends, closes and
disconnects. Which state takes which, and why: [status-identity.md](status-identity.md#session-states).

- A state colour appears only where it reports that state, on its mark, its badge or a callout about it.
- Two states carry one more meaning each. Red also marks errors, destructive actions and removed lines; green also
  marks added lines.
- As an action colour, red marks only actions that lose something. A destructive button is a soft red fill
  (`bg-state-failed-soft`); see [controls.md](controls.md#buttons).
- Soft fills are the state colour at `--tone-soft` (12%), as `bg-state-failed-soft` or `bg-accent-soft`. Text on a
  solid state fill is `--on-failed` or `--on-done`.
- Do not: colour a heading, an icon, a border or a chart series with a state colour for looks. Charts use the series
  colours in [tokens.md](tokens.md#charts-agents-and-members), which keep peach out of line charts.

### Warning

`--state-warning` (yellow) marks a warning: incomplete or risky content, a limit at 80% or more, "At its
limit", an agent or login signed out, work not published or parked, a server or app too old, and the Root access and
Always allow tags. Peach stays for what Needs you lists and counts, and for a session stopped until its person acts.

- A warning shows the `TriangleAlert` icon in `--state-warning`, in an icon tile or inline. A callout or toast adds a
  `--tone-wash` wash and a `--tone-ring` ring of the same colour; its text stays `--text`.
- `Badge`, `Callout` and the toast take the warning's text and soft fill from one place, `toneClasses('warning')`
  (`status-dot.tsx`); a new part that warns does the same.
- Peach never means warning, a warning never borrows a state colour, and no session state takes warning yellow.
- Code syntax colours are their own palette and never stand for a warning.

### Identity colours

A member's colour comes from the server and is applied inline. Agent logos drawn
in one colour take an agent tint (`--agent-claude` and its siblings). Both identify; they never report a state and
never replace a state colour. How both are drawn: [status-identity.md](status-identity.md).

### Scrims

`--scrim` sits behind dialogs and sheets, `--scrim-strong` behind the full-size image viewer
([tokens.md](tokens.md#scrims-and-the-control-bar)). Nothing in the dashboard blurs what is behind it.

## Contrast

`web/src/design-system.test.ts` checks token pairs in both themes ([checklist.md](checklist.md#what-the-tests-enforce));
a new text or mark colour adds its pairs there. Member colours are data, so no test checks them.

| What | Floor | Measured against |
| --- | --- | --- |
| Any text, including links and a state colour used as text | 4.5:1 | Every surface it sits on, `--selection` and `--chosen` |
| A state colour or the accent as text on its own soft fill | 4.5:1 | That fill over `--canvas` and over `--chrome` |
| Status marks, control edges, the focus ring, agent tints, member colours | 3:1 | Every surface it sits on, including hover and selection fills |
| `--text` against `--text-muted` | 1.7:1 apart | Each other, so the two levels, and an on label and an off one, read as two |
| An on control's fill | 1.5:1 | The bar or surface it sits on: `--chrome`, `--canvas`, `--soft`, `--raised` |
| An on control's ring | 3:1 | The same surfaces |

- `--icon-faint` holds 4.5:1 only on `--chrome` (5.1:1) and `--canvas` (4.8:1). On `--raised`, `--soft`, `--hover` or
  `--selection`, faint text becomes `--text-muted`. Do: a 12px time in `--icon-faint` on a resting list row, and
  in `--text-muted` on the same row hovered or selected.
- Disabled text and decorative icons are exempt. They use `--icon-faint` anywhere.

## Type

### Typeface

- All UI text is Instrument Sans (`--font-sans`), weights 400, 500 and 600. Nothing else: no 300, 550 or 700.
- Full stop, comma, colon, semicolon and ellipsis come from a companion face, `Cloudfield Punctuation`, listed first in
  `--font-sans` and limited to those five characters. Instrument Sans draws them too small at 13px, so "Fable 5.1"
  reads as "Fable 51".
- Do not set another `font-family` on prose that contains a file name or a version. It drops the companion and the
  full stops shrink again.
- Word spacing is `--word-spacing` (0.1em), set on `body` and inherited by buttons and fields. Code, terminals and
  avatar initials set `word-spacing: normal`.
- Code, paths, branch names, commands and SHAs are in `--font-code` (`font-code`). Prose that mentions a file stays in
  the UI face; only the file name itself, as code, changes face.
- Fonts ship in the bundle; faces and fallbacks are in [tokens.md](tokens.md#faces).

### Scale

Every size comes from the type scale in [tokens.md](tokens.md#scale), which says what each step is for;
`design-system.test.ts` rejects any other size. Build with the utilities, so **Settings > General > Text size** moves
every step.

- Body text, labels, row titles and button labels are `text-ui` (13px); labels, row titles and button labels take 500.
- Headers stay at `text-title` (14px, 600) or smaller. `text-page-title` (24px) is the one larger title, and a page has
  one.
- An eyebrow (`text-eyebrow`) labels a group, one per group, sparingly. It is the only uppercase text and the only text
  with added tracking. Everything else is sentence case with normal tracking.
- Every size is a step of the scale: no half pixels and no size between steps.

### Numbers and long text

- Digits that change use `tabular-nums`: times, counts, `+a -d`, costs, meters, stat figures. They then hold their
  width as they tick.
- A name that can grow (a session title, a branch, a path, a member) truncates on one line with an ellipsis, or wraps
  to a fixed number of lines. It never pushes a neighbour out of its box or deforms its row.
- A name that wraps breaks inside a long unbroken string, such as a URL or a path (`wrap-anywhere`), so a card or a
  table cell keeps its width.
- A name written in a right-to-left script reads from its own start: the shared row, card and tab titles take their
  direction from their text (`unicode-bidi: plaintext`) and stay aligned left, so a cut title ends in an ellipsis on
  its left and its first words stay in view. A row that adds words to a name ("<title> / <workspace>", "<name>
  proposes ...") wraps each name in `<bdi>`, so a right-to-left name cannot turn the whole row around.
- Wide windows do not stretch text into long lines; page widths are in [layout.md](layout.md#widths).

## Alignment

In every pill, button, chip, tab and row, the mark and the word sit level, and the label sits in the middle of its
box to the pixel.

- Centre icon and label with `items-center`. Set the text's line height from the scale (20px for 13px, 16px for 12px
  and 11px) and make up the rest of the box with padding.
- A line height and the box around it share their evenness, and so do a mark or icon and its box, so each starts on a
  whole pixel: a 20px line or a 14px mark in a 30px row; a 16px line and a 12px mark in an 18px badge. The numbers
  behind this rule are in [status-marks.md](status-marks.md#vertical-alignment).
- The desktop app runs Chromium 130, which has no `text-box-trim`; fix a label that sits high or low with line height
  and padding.
- Chromium 130 also gives `<button>` `align-items: flex-start`. A flex `<button>` always names its `items-*` class, or
  its children misalign and fail to truncate in the desktop app only.
- Text of two sizes on one line, such as a 13px title and its 12px time, shares one baseline rather than one centre.
- Check on a 2x crop, at every width the screen supports.

## Shape

Corners grow with the size of the box, from `--radius-chip` (5px) on a chip to `--radius-dialog` (16px) on a dialog.
Which box takes which radius: [tokens.md](tokens.md#radius).

- A radius nested inside another is the outer one minus the inset between them, so the two curves run parallel: a
  12px menu with 4px padding holds 8px items; an 8px track with 2px padding holds a 6px thumb.
- Edges that meet another surface stay square: a sheet's edge at the screen edge, the joined sides of grouped buttons,
  an edge where one box docks to another.
- A switch has a rounded-square thumb, and the send button is an 8px rounded square. Besides radio buttons, the only
  round shapes are those that take `rounded-full` in [tokens.md](tokens.md#radius).

## Surfaces and elevation

Depth is drawn with three things: a 1px ring, a lit top edge and a shadow. Values are in
[tokens.md](tokens.md#shadow).

| Layer | Fill | Edge and depth | Corner |
| --- | --- | --- | --- |
| Frame | `--chrome` | None | None |
| Panel | `--canvas` | `shadow-panel`: a 1px ring at `--text` 6%, no shadow | 12px |
| Card | `--canvas` | `shadow-card`: lit edge, 1px ring, a small contact shadow | 14px |
| Secondary button | `--soft` | `shadow-button`: lit edge and a `--seam` ring | 8px |
| Field | `--canvas` | `shadow-field`: sunk shade and a `--seam` ring | 8px |
| Segmented track | `--soft` | `shadow-sunk`, with the chosen highlight (`bg-chosen`, `shadow-chosen`) inside | 8px |
| Floating | `--raised` | `shadow-overlay`: lit edge, ring, deep shadow | 12px; tooltips 6px |
| Modal | `--raised` | `shadow-dialog` over `--scrim` | 16px; a sheet is square where it meets the screen edge |

- **Inset panels.** The main panel and each side panel sit on the frame, `--panel-gap` (8px) from each other and from
  the window, with 12px corners and the 1px ring. The sidebar is part of the frame, not a panel.
- **The ring.** The edge of a panel, card, field, button or floating surface is a 1px ring drawn by its shadow
  utility, not a visible `border`.
- **The lit edge.** Anything raised above its surface carries a faint highlight along its top (`shadow-lit`, `--text`
  at 6%): secondary buttons, cards, menus, popovers, toasts, dialogs, a segmented highlight, keycaps. The shadow
  utilities above already include it; do not add it twice.
- **Sunk.** Fields and tracks are pressed into their panel with an inner top shade instead.
- **The two shadows.** Only floating and modal surfaces cast a real shadow: `shadow-overlay` for menus, popovers,
  hover cards, tooltips and toasts; `shadow-dialog` for dialogs, sheets, the command palette and an expanded workbench
  panel. Panels and fields cast none.
- **Hover.** A card that opens something lifts to `shadow-card-hover` under the pointer. A secondary button changes
  its fill to `--hover` and keeps its shadow.
- A shadow that must read as none is written `0 0 #0000`, never `none`, so it still composes with ring utilities.
- Forced-colors mode drops every shadow, so each surface edged by a shadow gets its edge back there. The `surface`
  helper in `web/src/lib/utils.ts` (menus, popovers, select lists, toasts, dialogs) and the callout box add a 1px
  outline under the `forced-colors:` variant, which moves nothing inside them, so a 12px menu with 4px padding still
  holds 8px items. The `field` helper (fields), `Card`, `Button` `secondary` and `Tooltip` carry a transparent 1px
  border (`border border-transparent`), which that mode paints. A new surface edged by a shadow takes one of the two.
  Never put a `--seam` border under a shadow. Check with Chromium's forced-colors emulation.
- That mode also paints over every fill, so a state or control a fill alone draws gets an edge there too. `bg-selection`
  and `bg-chosen` carry a 1px `Highlight` outline inside their box under any variant that sets them (a `@utility` in
  `index.css`), so a selected row, the current tab or page and a pressed toggle still stand out; `bg-chosen` leaves it
  out while the control has keyboard focus, so the focus ring shows. `Button` `primary` and `danger` add a 1px outline
  under the `forced-colors:` variant. A new state drawn by another fill does the same.
- Do not: add a drop shadow to a panel, a second ring around a card, or a backdrop blur behind anything.

## Density

The dashboard is a dense work tool. Heights are fixed per place, so every row and bar lines up across screens: bars
44px (`--top-bar-height`, `--toolbar-height`), rows 30px (`--row-height`), menu items 32px (`--menu-item-height`),
buttons and fields 32px. Every height and where it applies: [tokens.md](tokens.md#size).

- Use the named height for its place; never size a bar, row or control by eye.
- Controls that sit side by side share one height. When a control gets smaller, its padding, icon size and radius
  step down with it (24px and under take `--radius-control-sm`).
- On a coarse pointer, anything a finger must hit is 44px (`coarse:h-11`).

### Spacing

Spacing comes from Tailwind's 4px scale in quarter steps (`h-7.5` is 30px). Choose a gap by relationship: the closer
two things belong, the smaller the gap.

| Gap | Between |
| --- | --- |
| 2px | Icon buttons in a toolbar; page tabs in the top bar. |
| 8px | Panels (`--panel-gap`); stacked cards. |
| 12px | Rows of a label and value list, such as a session's Details. |
| 16px | A panel's edge and the content inside it; rows of a form. |
| 32px | Sections on a page. |
| 48px | The top of a page and its title, on the templates that have one ([layout.md](layout.md#page-head)). |

- Do not snap every dimension to a multiple of 8. A 1px nudge that puts a label on its neighbour's baseline is right.
- Gaps inside controls and forms are in [controls.md](controls.md); page and panel widths in [layout.md](layout.md).
- Scrollbars are thin (`scrollbar-width: thin`) with a `--seam` thumb on a transparent track.

## Icons

- Icons are lucide, imported only through `web/src/components/icons.ts`, which sets stroke 1.75. Add a name there;
  never import `lucide-react` elsewhere, and use one name per icon (no lucide aliases). The design-system test enforces
  both.
- One icon per idea across the app. Use the icon the table below gives; for an idea it lacks, search `icons.ts` for one
  already in use, and add the idea to the table.
- An icon's size follows its line: 14px (`size-3.5`) by default; the other sizes and their places are in
  [tokens.md](tokens.md#icons).
- An icon beside a label takes the label's colour. An icon on its own that only decorates is `--icon-faint`.
- Disclosure is a chevron-right that turns 90 degrees as its fold opens. A row that opens another view ends in a
  chevron-right that does not turn. A select's chevron points down and stays down when the list is open.
- Status marks and agent logos draw their own strokes; never set a stroke width on them.
- Use identity, not an icon, for things that have one: an agent is its real logo, a person their avatar, a workspace
  its icon, the Assistant the `Sparkles` icon. Never a generic bot or user icon for a known agent or person. How each
  is drawn: [status-identity.md](status-identity.md).
- A button that signs in with or connects GitHub leads with the GitHub mark at the button's icon size, in the button's
  own text colour, never a brand colour. `docs/notices.md` lists where each mark comes from.

| Idea | Icon | Idea | Icon |
| --- | --- | --- | --- |
| Add, new | `Plus` | Close, dismiss, remove a value | `X` |
| Delete | `Trash2` | Edit | `Pencil` |
| Search | `Search` | Filter | `ListFilter` |
| Retry, refresh | `RefreshCw` | Undo | `Undo2` |
| Start, resume, launch now | `Play` | Pause | `Pause` |
| Schedule, a time | `Clock` | History, activity | `History` |
| Copy | `Copy` | More actions | `Ellipsis` |
| Open outside the app | `ExternalLink` | Settings | `Settings` |
| Branch | `GitBranch` | Pull request | `GitPullRequest` |
| Members | `Users` | Invite | `UserPlus` |
| Pin | `Pin` | Upload, download | `Upload`, `Download` |
| Warning | `TriangleAlert` | Info | `Info` |
| Failed | `CircleX` | Needs you, in a notice | `CircleAlert` |
| Done | `CircleCheck` | The Assistant | `Sparkles` |
| Overlap, shared files | `Layers2` | A mention | `AtSign` |

## Separators

1px `--seam` hairlines divide rows of a grouped list, groups in a menu, columns and panes. They are structure, not
accents. Facts on one line of text are joined with " / ": [wording.md](wording.md#separators-in-text).

## No left-edge stripes

Never mark a card, row, callout, banner, quote or selected item with a line down its left edge. On a rounded box the
line bends round the corners. This covers a `border-left` in any colour, an inset stripe such as
`box-shadow: inset 2px 0 0 ...`, and a bar drawn by a pseudo-element, coloured or grey.

Say the same thing another way:

| To show | Use |
| --- | --- |
| A selected row | `--selection` over the whole row, its text in `--text` at weight 500 ([Surfaces](#surfaces)). |
| A control that is on or current | `--chosen` and its ring over the whole control ([controls.md](controls.md#on-chosen-and-current)). |
| A state or a severity | A status mark, a state badge or an icon tile. |
| A quote or the agent's reason | A `--soft` block over the whole quote, or plain indented text in `--text-muted`. |
| A callout or a comment card | A soft fill over the whole box, with an icon tile for its tone; see [surfaces.md](surfaces.md#banners-and-callouts). |
| A changed line in a diff | Its full-row tint (`bg-diff-add-bg`, `bg-diff-del-bg`) and its `+` or `-` in the gutter. |

Structure stays: hairlines between columns or panes, tree and indent guides, the divider in a split button, timeline
connectors and playheads, and an editor's change gutter.

## No glowing dots

Nothing in the dashboard is a status dot, glowing or not. That covers working pulses, Needs you rings, live dots,
thinking dots, online dots, unread dots, control dots and update dots.

- A session's state is shown with Cloudfield's status marks: small drawings made of short strokes, like the field in
  the launch splash. Use the shared mark and badge components ([components.md](components.md)); do not draw your own.
  The agent thinking is the sliding Working mark beside a shimmering word ([motion.md](motion.md#thinking)).
- Presence is drawn on the avatar's ring and unread by the title's weight
  ([status-identity.md](status-identity.md#presence-and-unread)).
- An update that is available is a small count or a word, never a dot.
- See [status marks](status-identity.md#status-marks) and [presence and unread](status-identity.md#presence-and-unread).
