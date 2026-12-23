# Design tokens

A token is a named design value: a colour, a size, a curve. Code names the token, never the literal value, so one edit
changes every screen that uses it. This page lists every token in the dashboard, its value in the dark theme (the
default), and what it is for. [foundations.md](foundations.md) says when to use each colour, surface and type step;
[motion.md](motion.md) builds the motion patterns from the motion tokens. A row marked "With its component" is
declared by the change that first builds that component.

## Where tokens live

| File and block | Holds | Example |
| --- | --- | --- |
| `web/src/index.css`, `:root` (light) and `.dark` (dark) | Colours, tints and shadows: one value per theme, named by role | `--canvas` |
| `index.css`, `@theme inline` | The Tailwind name for each value above | `--color-canvas` gives `bg-canvas` |
| `index.css`, `@theme static` | Values shared by both themes: fonts, type scale, radius | `--radius-card` gives `rounded-card` |
| `index.css`, `:root` | Frame sizes, read as `h-(--row-height)` | `--row-height` |
| `web/src/motion.css`, `@theme static` | Easing, duration, scale, distance, keyframes | `--ease-enter`, `animate-entrance` |
| `web/src/components/icons.ts` | Icon stroke | `strokeWidth: 1.75` |

- Use the utility (`bg-hover`) or `var(--hover)`. `web/src/design-system.test.ts` rejects a Tailwind palette colour, a
  colour in an arbitrary class (`bg-[#f38ba8]`) and a size outside the type scale. A hex value anywhere else (a style
  prop, a constant, plain CSS) is a review rule: write the token.
- Some fills and rings on these pages read "`--text` at N%". Write that as an opacity modifier on the token
  (`bg-text/12`, `ring-text/9`) or as `color-mix(in srgb, var(--text) 12%, transparent)` in CSS, at the percentage
  the page gives. A percentage two components share becomes a named token.
- The same test checks the contrast of text and mark colours on the surfaces they sit on, in both themes; the pairs it
  covers are in [checklist.md](checklist.md#what-the-tests-enforce). A colour written as `--text` mixed over
  transparent (`--hover-chrome`, `--selection`, `--chosen`) is measured over `--chrome` and `--canvas`; `--selection` and
  `--chosen` also over `--soft` and `--raised`, the dialogs, tracks and menus they sit on.
- This page gives dark values, and a light one where the light theme takes its own share or a colour derived for it;
  the rest are in `index.css`. A shadow's theme value is `--<role>-shadow`; its utility is `shadow-<role>`.

## Adding a token

1. Look here for a token with the same role first. Two names for one value is a bug.
2. Name it by role, not by look: `--hover`, never `--grey-2`.
3. A colour or shadow gets a value in both `:root` and `.dark`, then a `--color-*` or `--shadow-*` line in
   `@theme inline`. A colour used only as text gets a `--text-color-<name>` line instead, which gives `text-<name>`
   without `bg-<name>`; that is why `text-accent` (links) and `bg-accent` (`--accent-mark`) differ. Anything else goes
   in `@theme static` in `index.css` or `motion.css`.
4. A radius, shadow, type, easing, duration or animation name also goes into `cn()` in `web/src/lib/utils.ts`, so a
   later class replaces an earlier one (`rounded-card` after `rounded-control`).
5. A text or mark colour gets its contrast pairs in `design-system.test.ts`: 4.5:1 for text, 3:1 for marks and edges.
6. Add its row to this page in the same pull request.

## Colour

Cloudfield's palette is navy and pastel. The values below are not stock Catppuccin; do not reset them to it. The light
theme darkens each colour until the contrast test passes.

### Surfaces

| Token | Utility | Value | For |
| --- | --- | --- | --- |
| `--chrome` | `bg-chrome` | `#11111b` | The frame: top bar, sidebar, and the gutter around panels. Inside a panel only where [foundations.md](foundations.md#surfaces) allows it. |
| `--canvas` | `bg-canvas` | `#181825` | Panels: the main panel and side panels, the cards and fields on them. |
| `--raised` | `bg-raised` | `#222233` | Floating surfaces: menus, popovers, hover cards, tooltips, toasts, dialogs. Never a panel or card. |
| `--soft` | `bg-soft` | `#1f1f2e` | A quiet fill inside a panel: secondary buttons, chips, keycaps, wells, segmented tracks. Never a hover. |
| `--hover` | `bg-hover` | `#27283a` | Under the pointer on a panel or floating surface: buttons, icon buttons, menu items, list rows. |
| `--hover-chrome` | `bg-hover-chrome` | `--text` at 5% (`#1a1b26` on `--chrome`) | Under the pointer on navigation: sidebar rows, page tabs, breadcrumb links, sidebar group headers. |
| `--selection` | `bg-selection` | `--text` at 12% (`#282935` on `--chrome`, `#2e2f3e` on `--canvas`); light 9.5% (`#d5d8df`, `#dddfe4`). Held there so `--text-muted` on it keeps 4.5:1 over `--soft` and `--raised` too, in the dialogs, menus and wells a row sits in | A selected row: the open session's row, a selected list row, the current settings page in its nav, the line a link opened in the editor. A fill over the whole item. Never selected text, which it is too faint to show: the Files editor paints that `--accent-mark` at `--tone-ring`, the terminal `--accent-mark` at 25%. |
| `--chosen` | `bg-chosen` | `--text` at 18% (`#333442` on `--chrome`, `#393a4a` on `--canvas`); light 24% (`#babdc6` on `--chrome`, `#c1c3cb` on `--canvas`, `#bdbfc8` on `--soft`) | A control that is on, chosen or current: a pressed toggle, a toggle-bar chip, a segmented control's chosen segment, the current page tab or head chip. 1.5:1 or more against every surface it sits on, always with `shadow-chosen` ([controls.md](controls.md#on-chosen-and-current)). |

### Text

| Token | Utility | Value | For |
| --- | --- | --- | --- |
| `--text` | `text-text` | `#cdd6f4` | Titles, labels, values, body. 12:1 on `--canvas`. |
| `--text-muted` | `text-muted` | `#9da4be` | Secondary lines, descriptions, resting rows and tabs and their icons, and the label of a control that is off: 1.71:1 under `--text` (light 1.95:1). |
| `--icon-faint` | `text-icon-faint` | `#7f849c` | The third level: hints, placeholders, times and meta on `--chrome` (5.1:1) and `--canvas` (4.8:1) only; decorative icons and disabled text anywhere. On `--raised`, `--soft`, `--hover` or `--selection` it falls under 4.5:1, so text there uses `--text-muted`. |
| `--text-recede` | `text-recede` | `#9095ad` | The title of a read sidebar row. |
| `--text-unread` | `text-unread` | `#cdd6f4` | The title of an unread sidebar row; see [status-identity.md](status-identity.md#unread). |

### Lines

| Token | Utility | Value | For |
| --- | --- | --- | --- |
| `--seam` | `border-seam` | `#cdd6f4` at 10% | Every border and divider, on any surface; the default border colour. The ring of fields and secondary buttons. |
| `--control-border` | `border-control` | `#8c91a8` | The box of an unchecked checkbox or radio: it must hold 3:1 on its surface, hovered or not. |

### Action, accent and focus

| Token | Utility | Value | For |
| --- | --- | --- | --- |
| `--accent-fill` | `bg-action` | `#cdd6f4`, the `--text` colour of the theme | The action colour, called ink: the one primary button in a view, and checked checkboxes, radios and switches. Ink acts so that peach can mean only Needs you. |
| | `bg-action-hover` | `--accent-fill` 88% over `--chrome` (`#b6beda`) | The primary button under the pointer. |
| | `bg-action-pressed` | `--accent-fill` 80% over `--chrome` (`#a7afc9`) | The primary button while pressed. |
| `--on-accent` | `text-on-accent` | `#11111b` | Text and icons on `bg-action` and `bg-accent`. |
| `--accent-mark` | `bg-accent`, `border-accent` | `#89dceb` (sky) | Progress and [slider](controls.md#sliders) fills, info marks, drop targets, the resize line under the pointer, the unread stroke. Never a selected row's fill or a checked control. |
| `--accent-text` | `text-accent` | `#89dceb` | Links, info text, the Finished: review mark and word. |
| `--focus-ring` | `outline-focus` | `#89dceb` | The keyboard focus outline, 2px wide at a 2px offset (`focusRing` in `lib/utils.ts`). |

### Session states

A session's state has one colour, used for its status mark, its state badge and any callout about it. Which state
takes which colour: [status-identity.md](status-identity.md#session-states); contrast floors:
[foundations.md](foundations.md#contrast).

| Token | Utility | Value | For |
| --- | --- | --- | --- |
| `--state-working` | `state-working` | `#cba6f7` (mauve) | The agent is working or starting. |
| `--state-needs-you` | `state-needs-you` | `#fab387` (peach) | Needs you: the session waits on a person. The mark, badge, count, countdown and a request card's ring. Never a button fill, a link, a warning or decoration. |
| `--state-done` | `state-done` | `#a6e3a1` (green) | Completed and Merged; added lines. |
| `--state-failed` | `state-failed` | `#f38ba8` (red) | Failed, Interrupted, a broken wait, errors, destructive actions; removed lines. |
| `--state-paused` | `state-paused` | `#9399b2` (grey) | Paused. |
| `--on-failed`, `--on-done` | `text-on-failed`, `text-on-done` | `#11111b` | Text on a filled failed or done badge. |

### Warning

| Token | Utility | Value | For |
| --- | --- | --- | --- |
| `--state-warning` | `state-warning` | `#f9e2af` (yellow); light `#885712`, darkened until the contrast test passes | Incomplete or risky content, a limit at 80% or more, At its limit (the plan's, not one its owner set), the Root access and Always allow tags. Its icon is `TriangleAlert`. Never a session state's colour. |

### Tints

A tint of a state, warning or accent colour comes from one scale of four steps; a value between steps rounds to the
nearest. Diffs and lanes keep their own steps below; other tints off the scale are [component values](#component-values).

| Token | Value | For |
| --- | --- | --- |
| `--tone-wash` | 6% (light 4%) | The wash over a whole callout, toast or comment card; a hunk gap. |
| `--tone-soft` | 12% (light 8%) | The soft fill of a state or the accent: `bg-state-failed-soft`, `bg-accent-soft`. Badges, counts, tags, icon tiles, the destructive button, picked diff lines, chart areas. `--text` at this step is a neutral Trace span (`bg-text/(--tone-soft)`). |
| `--tone-ring` | 20% (light 13%) | A 1px ring of the tone round a callout, toast or comment card; a Trace bar's fill. |
| `--tone-strong` | 33% (light 22%) | The ring of a moment card; a lane span's ring; a failed Trace bar. |
| `--diff-bg` | 10% (light 8%) | `bg-diff-add-bg` and `bg-diff-del-bg`, the full-row tint of a changed line; text is `text-diff-add` and `text-diff-del`. |
| `--diff-intraline` | 24% (light 19%) | The changed words inside a changed line. |
| `--lane-tint` | 26% (light 16%) | A lane's fill on Home. |
| `--field-focus-ring` | 45% (light 60%) | The ring of a focused field, `--text` at this strength in `shadow-field-focus`, so it holds 3:1 on `--canvas`, `--chrome`, `--raised` and `--soft` in both themes; `design-system.test.ts` checks it. |
| `--slider-track` | 42% (light 56%) | The unfilled [slider](controls.md#sliders) track, `--text` at this strength, so it holds 3:1 on `--canvas`, `--chrome`, `--raised` and `--soft` in both themes; `design-system.test.ts` checks it. |
| `--mark-tile-dim`, `--mark-tile-mid` | 49% and 72% (light 68% and 84%) | The opacity of the Working mark's dimmest and middle tiles ([status-marks.md](status-marks.md#sliding-tiles)). At the dim step a tile over its slot holds 3:1 on every surface a mark sits on, so the light values are higher; `design-system.test.ts` checks it. |

### Charts, agents and members

| Token | Value | For |
| --- | --- | --- |
| `--series-1` to `--series-8` | `#89b4fa`, `#a6e3a1`, `#94e2d5`, `#f9e2af`, `#f5c2e7`, `#fab387`, `#cba6f7`, `#f38ba8` | Chart series in this order. Slot 6 is peach, so line charts and mail marks use slots 1 to 5 and 8; only a donut that hands out slots in order reaches it. |
| `--series-other`, `--series-rest` | `#7f849c`, `#45475a` | The "other" slice and an empty remainder. |
| `--agent-claude`, `--agent-pi`, `--agent-omp` | `#f2cdcd`, `#b4befe`, `#94e2d5` | The tint of an agent logo drawn in one colour. Other logos keep their makers' own colours or `--text`. No agent tint equals a state, warning, accent or action colour. |

A member's colour is not a token: the server sends it and the dashboard applies it inline
([status-identity.md](status-identity.md#member-colour)). It never replaces a state colour.

Code syntax colours are a palette of their own; they never stand for a state or a warning, and none is peach.
Keywords, headings and links take `--accent-text`, comments and punctuation `--text-muted`.

| Token | Dark | Light | For |
| --- | --- | --- | --- |
| `--syntax-string` | `#a6e3a1` | `#2c6e1d` | Strings, patterns and inserted text. |
| `--syntax-constant` | `#f5c2e7` | `#a8458f` | Numbers, booleans, null, constants and changed text. |
| `--syntax-function` | `#89b4fa` | `#1a56d6` | Functions, types, classes and namespaces. |
| `--syntax-invalid` | `#f38ba8` | `#bb0d33` | Invalid and deleted text. |

### Scrims and the control bar

| Token | Value | For |
| --- | --- | --- |
| `--scrim` | black at 56% | Behind dialogs and sheets. No backdrop blur. |
| `--scrim-strong` | black at 85% | Behind the full-size image viewer. |
| `--control-light` | `#89dceb` (sky, the `--accent-mark` value) | The light of the bar that shows who steers a session's terminal or browser, while you do: the colour at `--tone-soft` under the control button, fading to `--tone-wash` ([motion.md](motion.md#control-bar)). |

## Type

### Faces

Fonts ship in the bundle, Latin subset only; nothing is fetched at run time. The exact family lists are in `index.css`.

| Token | Value | For |
| --- | --- | --- |
| `--font-sans` | `'Cloudfield Punctuation'`, `'Instrument Sans Variable'`, the two bundled symbol faces, `'Instrument Sans Fallback'`, `system-ui`, `sans-serif` | All UI text. Instrument Sans from `@fontsource-variable/instrument-sans`, weights 400 to 700. |
| `Cloudfield Punctuation` | Inter (`@fontsource-variable/inter`), `unicode-range: U+002C, U+002E, U+003A, U+003B, U+2026` | Full stop, comma, colon, semicolon and ellipsis. Instrument Sans draws them too small at 13px, so "5.1" reads as "51". The range keeps it off every other character. |
| `Instrument Sans Fallback` | `local('Arial'), local('Liberation Sans')` with `size-adjust: 102.74%`, `ascent-override: 94.42%`, `descent-override: 24.33%` and `line-gap-override: 0%`, computed from Instrument Sans's metrics as `next/font` does | Shown until the web font loads, so the swap moves no line. |
| `--font-code` | The two bundled symbol faces, `ui-monospace`, `'SF Mono'`, `Menlo`, `Consolas`, `monospace` | Code, paths, branch names, commands and SHAs; `font-mono` maps to it. Never set a family on prose that merely contains a file name. |
| `--word-spacing` | `0.1em` | Set on `body` and inherited by buttons and fields. Code, terminals and avatar initials set `word-spacing: normal`. |

The first symbol face (Noto Sans Symbols 2) covers geometric shapes and Braille spinner frames; the second covers the
private-use icons in agent titles. xterm uses `JetBrainsMono NFM` through `web/src/lib/term-font.ts`.

### Scale

| Utility | Size / line height | Weight | For |
| --- | --- | --- | --- |
| `text-page-title` | 24 / 34 | 600 | The title at the top of a page. One per page. |
| `text-title` | 14 / 21 | 600 | Section, dialog, panel and empty-state titles. |
| `text-prose` | 14 / 22 | 400 | Messages in a session's chat, rendered Markdown. |
| `text-ui` | 13 / 20 | 400; 500 for labels, row titles and button labels; 600 for an unread sidebar title | The default; the body is 13px. |
| `text-ui-sm` | 12 / 16 | 400; 500 in segments and tooltips | Quiet lines: hints, captions, times, meta. Code at 12px in `font-code`. |
| `text-ui-xs` | 11 / 16 | 400; 500 in state badges, 600 in counts | State badges, counts, keycaps. A state badge sets it on a 14px line ([foundations.md](foundations.md#alignment)). |
| `text-eyebrow` | 10 / 16 | 500, uppercase, 0.04em tracking | A group label over a list, such as the sidebar's Sessions, drawn by `SectionLabel` (`section-label.tsx`). One per group, sparingly. A section's heading is a `text-title` heading, never an eyebrow; text that holds a path or a name someone typed is never an eyebrow either. |
| `text-avatar` | 10 / 1 | 500 | Avatar initials only. |
| `text-stat` | 24 / 28 | 500 | The figure in a stat tile. |

`text-page-title`, `text-title` and `text-eyebrow` set their own weight; do not add `font-*` to them. There are no
half-pixel or in-between sizes.

**Settings > General > Text size** (Default, Large, Larger) sets `data-text-size` on the root, which raises these steps
one pixel at a time; the others keep their size. Terminals keep their own zoom. Weights, numbers and case:
[foundations.md](foundations.md#type).

| Utility | Default | Large | Larger |
| --- | --- | --- | --- |
| `text-ui-xs` | 11 / 16 | 12 / 16 | 13 / 18 |
| `text-ui-sm` | 12 / 16 | 13 / 18 | 14 / 20 |
| `text-ui` | 13 / 20 | 14 / 20 | 15 / 22 |
| `text-prose` | 14 / 22 | 15 / 24 | 16 / 26 |
| `text-title` | 14 / 21 | 15 / 22 | 16 / 24 |

## Radius

| Token | Utility | Value | For |
| --- | --- | --- | --- |
| `--radius-xs` | `rounded-xs` | 2px | Context window grid cells, legend swatches and Trace segments; the joined corners of a split button. |
| `--radius-bar` | `rounded-bar` | 4px | Trace bars and their skeleton; the compact switch's thumb. |
| `--radius-chip` | `rounded-chip` | 5px | Tags, chips, keycaps, checkboxes, tree rows, the highlight inside a segmented control. |
| `--radius-thumb` | `rounded-thumb` | 6px | A switch thumb, tooltips. |
| `--radius-control-sm` | `rounded-control-sm` | 7px | Buttons and icon buttons 24px tall or less. |
| `--radius-control` | `rounded-control` | 8px | Buttons, icon buttons, fields, selects, menu items, rows, page tabs, segmented and switch tracks. |
| `--radius-panel` | `rounded-panel` | 12px | Frame panels, workbench panels, menus, popovers, hover cards, toasts, code blocks. |
| `--radius-card` | `rounded-card` | 14px | Cards and the framed empty state. |
| `--radius-composer` | `rounded-composer` | 14px | The message composer. |
| `--radius-dialog` | `rounded-dialog` | 16px | Dialogs and the command palette. |
| `--radius-column` | `rounded-column` | `--radius-card` plus 4px | A Home board column and a framed Map section, which hold their cards 4px in. |
| Tailwind's own | `rounded-full` | full | State badges, counts, avatars, the empty-state icon circle. |

Tailwind's `rounded-sm` maps to `--radius-control`, and `rounded-md` through `rounded-4xl` map to `--radius-panel`, so
a stray default still lands on the scale.

## Shadow

Raised things carry a lit edge: a faint highlight along their top. Fields and tracks carry a sunk shade. Frame panels
cast no shadow; floating surfaces cast the deepest. Forced-colors mode drops every shadow, so a surface edged by one
gets its edge back as a forced-colors outline or a transparent 1px border
([foundations.md](foundations.md#surfaces-and-elevation)). Never draw a `--seam` border under a shadow.

| Utility | Value (dark) | For |
| --- | --- | --- |
| `shadow-lit` | `inset 0 1px 0 rgb(205 214 244 / 6%)` | The lit edge alone. The composites below already include it. |
| `shadow-sunk` | `inset 0 1px 0 rgb(0 0 0 / 42%), inset 0 3px 6px -2px rgb(0 0 0 / 32%)` | The sunk shade alone: segmented tracks. |
| `shadow-panel` | `0 0 0 1px` `--text` at 6% | Frame panels: the main panel, side panels, workbench panels. |
| `shadow-card` | lit, `0 0 0 1px` `--text` at 7%, `0 1px 2px rgb(0 0 0 / 30%)` | Cards. |
| `shadow-card-hover` | lit, `0 0 0 1px` `--text` at 9%, `0 6px 16px -8px rgb(0 0 0 / 60%)` | A card that opens something, under the pointer. |
| `shadow-card-chosen` | lit, `0 0 0 1.5px` `--text` at 55% | The chosen choice card. |
| `shadow-chosen` | `inset 0 0 0 1px` `--text` at 55% | The ring of a control that is on, with `bg-chosen`: 5.2:1 to 5.7:1 against the surface around it (light 4.0:1 to 4.2:1). |
| `shadow-button` | lit, `inset 0 0 0 1px var(--seam)` | Secondary buttons on `bg-soft`. Hover changes the fill to `bg-hover`, not the shadow. |
| `shadow-hairline` | `inset 0 0 0 1px var(--seam)` | A chip on `bg-soft` that is not a button: an attachment in the composer. |
| `shadow-composer`, `shadow-composer-focus` | lit, `0 0 0 1px` `--text` at 10% (20% with focus), then `--composer-drop`: `0 8px 24px -14px` black at 70% (20% in the light theme) | The message composer, and the box that stands in for it when the session takes no message. |
| `shadow-scrim-up`, `shadow-scrim-up-raised` | `0 -1rem 1rem -0.5rem` in `--canvas` or `--raised` | The fade above pinned actions, over the content scrolling under them. |
| `shadow-thumb` | lit, `0 0 0 1px` `--text` at 9%, `0 1px 2px rgb(0 0 0 / 30%)` | A small raised piece on the frame or a panel: the sidebar's search box, a side panel's title chip, a [slider](controls.md#sliders) thumb. |
| `shadow-keycap` | lit, `inset 0 0 0 1px` and `inset 0 -2px 0`, both `currentColor` at 24% | Keyboard keys. `currentColor` keeps a keycap right on the primary button. |
| `shadow-field` | sunk, `0 0 0 1px var(--seam)` | A field, select or time field at rest. |
| `shadow-field-hover` | sunk, `0 0 0 1px` `--text` at 17% | The same under the pointer. |
| `shadow-field-focus` | sunk, `0 0 0 1px` `--text` at `--field-focus-ring` | The same focused or open: 3:1 on `--canvas`, `--chrome`, `--raised` and `--soft`. |
| `shadow-field-invalid` | sunk, `0 0 0 1px var(--state-failed)` | The same when its value is refused. |
| `shadow-overlay` | lit, `0 0 0 1px` `--text` at 9%, then `--overlay-drop`: `0 1px 2px rgb(0 0 0 / 30%), 0 8px 24px -8px rgb(0 0 0 / 55%)` | Menus, popovers, hover cards, tooltips, toasts. `--overlay-drop` is its drop alone, which the tone shadows below and a floating notice reuse. |
| `shadow-overlay-failed`, `shadow-overlay-warning` | lit, `0 0 0 1px` of `--state-failed` or `--state-warning` at `--tone-ring` (20%), then `--overlay-drop`: `shadow-overlay` with its ring replaced | A failed or warning toast. The tone ring replaces the neutral ring; there is never a second ring. |
| `shadow-dialog` | lit, `0 0 0 1px` `--text` at 9%, `0 1px 2px rgb(0 0 0 / 30%), 0 12px 32px -8px rgb(0 0 0 / 60%)` | Dialogs, the command palette, an expanded workbench panel. |

`--lifted-shadow`, `0 0 0 1px var(--control-border)`, is the edge a gliding workbench tile draws from script.

## Size

Spacing and sizes come from Tailwind's 4px scale, in quarter steps (`h-7.5` is 30px). The frame's repeating sizes are
named so every part of the frame agrees. There are no z-index tokens: [layout.md](layout.md#layers).

### Frame

| Token | Value | For |
| --- | --- | --- |
| `--top-bar-height` | 44px | The top bar: page tabs, Assistant, window controls. Grows by `--safe-top` in an installed iOS app. |
| `--toolbar-height` | 44px | A panel's toolbar (breadcrumb, state badge, actions), the sidebar's head row, a side panel's tab strip. |
| `--panel-gap` | 8px | The gutter around and between panels. Between workbench panels it is also the resize handle. |
| `--sidebar-width` | 258px | The sidebar. A person drags it between 220 and 420px; `⌘B` hides it completely. |
| `--side-panel-width` | 340px | A page's single side panel. Dragged between 280 and 640px. |
| `--row-height` | 30px | Sidebar rows, list and tree rows, the sidebar's search and New session buttons. |
| `--menu-item-height` | 32px | Menu and select items. |
| `--panel-head-height` | 34px | A workbench panel's header, which is also the toolbar of the tool inside it. |

### Workbench

How the workbench places, splits and folds panels: [workbench.md](workbench.md).

| Token | Value | For |
| --- | --- | --- |
| `--chat-min-width` | 380px | The chat never gets narrower while panels sit beside it. |
| `--chat-floor-width` | 300px | Where the chat would fall under this, the panels lie over it instead. |
| `--panel-min-height` | 150px | A panel that would be shorter folds to its header. |
| `--panel-min-width` | 320px | A panel's narrowest width, unless it sets its own: Files 260px, Details 300px, Terminal 340px, Changes and Browser 360px. |

### Controls

| Height | Class | For |
| --- | --- | --- |
| 18px | `h-4.5` | State badges, counts. |
| 22px | `h-5.5` | The segments inside a segmented control. |
| 24px | `h-6` | Small icon buttons, buttons in a panel header. |
| 26px | `h-6.5` | Side panel tabs, the workbench's panel toggles, small buttons inside cards. |
| 28px | `h-7` | Icon buttons, page tabs, small buttons, breadcrumb links, segmented tracks. |
| 30px | `h-(--row-height)` | Rows. |
| 32px | `h-8` | Buttons, fields, selects. |
| 37px | `h-9.25` | Large buttons. |
| 44px | `coarse:h-11` | Any control a finger must hit. `coarse:` answers for the primary pointer, so a touch laptop with a trackpad keeps the desktop sizes. |

### Icons

Icons are lucide, through `web/src/components/icons.ts`, at stroke 1.75. Status marks and agent logos draw their own
strokes ([status-marks.md](status-marks.md#sizes), [status-identity.md](status-identity.md#agent-logos)).

| Size | Class | For |
| --- | --- | --- |
| 12px | `size-3` | Inside badges, chevrons in 24px controls, meta lines. |
| 13px | `size-3.25` | Agent logos in a 30px row; glyphs in a 12px line. |
| 14px | `size-3.5` | The default: buttons, rows, fields, panel headers, page tabs. |
| 15px | `size-3.75` | Toolbar icon buttons, menu items. |
| 16px | `size-4` | Large buttons, the empty-state icon. |

## Motion

Every shared motion value is a token in `web/src/motion.css`. Script animations read the same tokens through `time()`
and `easing()` in `web/src/lib/motion.ts`; code names a token, never a literal time or curve. Under
`prefers-reduced-motion: reduce` all of it stops; see [motion.md](motion.md).

### Easing

| Token | Value | For |
| --- | --- | --- |
| `--ease-hover` | `cubic-bezier(0.25, 0.1, 0.25, 1)` | Colour, fill and shadow fades; the default for a bare `transition-*`. |
| `--ease-standard` | `cubic-bezier(0.4, 0, 0.2, 1)` | Fades that come and go: scrims, chevron turns, folds closing. |
| `--ease-enter` | `cubic-bezier(0.2, 0, 0, 1)` | Anything arriving: menus, dialogs, folds opening, entrances, toasts. |
| `--ease-glide` | `cubic-bezier(0.25, 1, 0.5, 1)` | Moving highlights, panel and layout glides, content swaps, number rolls. |
| `--ease-press` | `cubic-bezier(0.16, 1, 0.3, 1)` | Press and release. |
| `--ease-pop` | `cubic-bezier(0.34, 1.56, 0.64, 1)` | A small overshoot: the switch thumb, a count that changed, a landed file. |
| `--ease-sheet` | `cubic-bezier(0.32, 0.72, 0, 1)` | Sheets sliding in from an edge. |
| `--ease-in-out` | `cubic-bezier(0.42, 0, 0.58, 1)` | Sweeps and wobbles: progress, shake, bob. |
| `--ease-linear` | `linear` | Shimmer bands and spinners. |
| `--ease-exit` | `cubic-bezier(0.4, 0, 1, 1)` | The launch splash leaving. |
| `--ease-control-close` | `cubic-bezier(0.333333, 0.5, 0.666667, 1)` | The control light pouring and draining: it starts at 1.5x speed. |

### Duration

| Token | Value | For |
| --- | --- | --- |
| `--duration-instant` | 0ms | A swap with no fade. |
| `--duration-hover` | 150ms | Hover fades; the default for a bare `transition-*`. |
| `--duration-press` | 150ms | A control going down when pressed. |
| `--duration-release` | 130ms | The same control coming back. |
| `--duration-popover` | 130ms | Menus, popovers, selects and tooltips arriving. |
| `--duration-expand` | 250ms | A fold opening. |
| `--duration-glide` | 300ms | Highlights, panels and layouts gliding; a swapped block changing size. |
| `--duration-pulse` | 1600ms | The period of live loops: the live shimmer, a running Trace bar, a skeleton, the Starting mark. |
| `--duration-mail-live` | 4500ms | A live mail arrow on Home, in and out. |
| `--duration-mark-slide` | 500ms (`--duration-500`) | One step of the Working mark: a tile slides into the empty slot. |
| `--duration-mark-nod` | 3200ms | One loop of the Needs you mark's nod. |
| `--duration-launch-fade`, `-land`, `-settle`, `-lockup`, `-dash` | 260, 520, 160, 140, 120ms | The launch splash's fade, landing glide, settle, lockup fade and ring dashes ([motion.md](motion.md#launch-splash)); `launch-splash.tsx` times its unmounts to the first three. |
| `--duration-signin-rise` | 260ms | The first screen's lines rising in after the splash lands. |
| `--duration-control-travel`, `-takeover`, `-fade` | 720, 1440, 540ms | The control light pouring or draining across the whole bar, a lost takeover's drain, and its turn to red first ([motion.md](motion.md#control-bar)). |
| `--duration-field-enter` | 820ms | The stream field released from upstream. |
| `--duration-field-run-out` | 680ms | The stream field's ring from the caret and its current running out, at a first keystroke or message. |
| `--duration-field-surge` | 520ms | The stream field carried off downstream into an Enhanced session. |
| `--duration-field-comb` | 620ms | The stream field combed flat into a Standard session's rows. |
| `--duration-launch-travel` | 540ms | The session's message box travelling from New session's box to its dock. |
| `--duration-launch-rise` | 420ms | The task rising from New session's box to the session's first message or prompt line. |
| `--duration-launch-handoff` | 560ms | New session handing over to an Enhanced session, from the session showing to the page going. |
| `--duration-route-draw` | 620ms | New session's route line drawn in with the page's entrance; stop i of n shows at i / n of it. |

Each role has a `duration-<role>` utility that also sets `--tw-duration`, so a later `transition-*` class cannot reset
it. Raw steps cover the rest: `--duration-100`, `-130`, `-150`, `-200`, `-220`, `-250`, `-300`, `-360`, `-450`, `-500`,
`-900`, `-1000`, `-1400`, `-1600`. Common uses: 200ms for dialogs, scrims, folds closing, chevrons and content swaps;
220ms for sheets; 500ms for number rolls. A new transition takes 130, 150, 200, 250 or 300ms, whichever is nearest.

### Scale, distance and stagger

A scale below 1 is one of 0.95, 0.97, 0.98 and 0.985.

| Token | Value | For |
| --- | --- | --- |
| `--scale-press` | 0.97 | A pressed button, tab or chip. |
| `--scale-popover` | 0.98 | Menus, popovers and tooltips start here, from the corner nearest their trigger. |
| `--scale-enter` | 0.95 | Dialogs and the command palette start here. |
| `--scale-lift` | 0.985 | A workbench panel lifted to be dragged, at `--opacity-muted`. |
| `--scale-count` | 1.15 | A count that changed settles from here. |
| `--scale-route-stop` | 1.75 | A route line stop pops to this once when its station's value changes. |
| `--opacity-muted` | 0.45 | Something held back: a disabled control, a lifted panel, rows waiting on a new filter, an offline member's picture. |
| `--opacity-track` | 0.2 | An empty track behind a fill; the Working mark's slots. |
| `--blur-swap` | 4px | Content swapped in place starts this blurred. |
| `--rise-entrance` | 6px | New rows and chat blocks rise this far as they arrive. |
| `--slide-toast` | 12px | A toast slides in this far from the right. |
| `--stagger-row` | 40ms | Between rows arriving together, up to the eighth; the rest arrive with it. |
| `--stagger-rise` | 75ms | Between the first screen's lines rising in. |
| `--stagger-cell` | 2ms | Between cells of the context window grid. |

### Animations

| Utility | What it plays | For |
| --- | --- | --- |
| `animate-overlay-in` | Fade, scale from `--scale-popover`; 130ms `--ease-enter` | Menus, popovers, selects, hover cards, tooltips. They leave at once. |
| `animate-dialog-in` | Fade, scale from `--scale-enter`; 200ms `--ease-enter` | Dialogs, the command palette. |
| `animate-scrim-in` | Fade; 200ms `--ease-standard` | The scrim. |
| `animate-fade-in` | Fade; 200ms `--ease-enter` | Content that appears in place. |
| `animate-swap-in` | Fade from `--blur-swap`; 200ms `--ease-glide` | Content swapped in place. |
| `animate-entrance` | Fade, rise `--rise-entrance`; 300ms `--ease-enter` | Rows and chat blocks added after the first render. |
| `animate-toast-in` | Fade, slide `--slide-toast` from the right; 250ms `--ease-enter` | Toasts. |
| `animate-count-pop` | Scale from `--scale-count`; 200ms `--ease-pop` | A Needs you count that changed. |
| `animate-sheet-up`, `-left`, `-right`, `-left-out` | Slide from an edge; 220ms `--ease-sheet` | Sheets. |
| `animate-expand-right` | Wipe from the left; 220ms `--ease-enter` | A box that opens from the row it docks to. |
| `animate-collapsible-down`, `-up` | Height; 250ms `--ease-enter` open, 200ms `--ease-standard` shut | Folds. |
| `animate-skeleton-sweep` | A band crossing; 1600ms linear loop | Skeletons. |
| `animate-progress-sweep` | A third-width fill crossing; 1400ms `--ease-in-out` loop | Work with no known progress. |
| `animate-spin` | A turn; 900ms linear loop | Spinners. |
| `animate-pop-in` | Fade, scale from 0.5; 250ms `--ease-pop` | A landed file's check. |
| `animate-shake` | 3px each way; 360ms `--ease-in-out` | A row that failed, once. |
| `animate-bob` | 3px up and back; 450ms, alternating | The arrow in a drop zone being dragged over. |
| `animate-mail-live`, `-travel`, `-bow`, `-ping` | Mail arrows on Home | Live messages between sessions. |
| `animate-mark-slide` | A tile's place and shade over 12 steps of `--duration-mark-slide` on `--ease-standard`, endless | The Working mark's tiles. |
| `animate-mark-nudge` | 14% right and back; `--duration-pulse`, out on `--ease-enter`, back on `--ease-in-out`, endless | The Starting mark's arrow. |
| `animate-mark-nod` | Still, then -12, +7, -2 and 0 degrees; `--duration-mark-nod` on `--ease-glide`, endless | The Needs you mark. |

## Component values

A value two or more components use is a token. A value only one component uses is built from tokens inside it; one
that no token fits is listed here. Each is a custom property or constant in that component's own file, declared by the
change that first builds the component; nothing else repeats it.

| Component | Values |
| --- | --- |
| Request card | Ring 1.5px; the lift is the overlay's drop (`--overlay-drop`), so it follows the theme ([chat.md](chat.md#request-cards)) |
| Diff intraline words; in-panel tab bar | 3px radius; 2px radius |
| Streaming caret | 7 by 14px, 2px radius ([chat.md](chat.md#messages)) |
| Person's message bubble | 16px corners (`rounded-dialog`), 5px at the trailing foot (`rounded-chip`); a teammate's ring 1.5px at 80% |
| Control bar | Request fill 3s ([motion.md](motion.md#control-bar)) |
| Tooltip | Opens after 250ms; at once within 300ms of another closing |
| Toast | Stays 5s, then leaves, unless it is sticky or loading ([surfaces.md](surfaces.md#toasts)) |
| Workbench | A window resize commits after 120ms without change |
| Off-scale tints | Activity heatmap levels `--accent-mark` at 24%, 46%, 70% and 100%; a Trace bar's inner edge 55%, a Trace turn or group bar `--text` at 7% with its edge at 14%, the Trace now line `--state-working` at 70%, the running Trace bar's light 35%; the workspace letter tile `--accent-mark` at 16%; the sticky note `--accent-mark` at 24% over `--canvas`, its edge at 38% |
| Launch splash | Its `#181825` sky and the field's six colour stops, the same in every theme, in `index.css` and `launch-splash-opening.tsx`; its times are the `--duration-launch-*` tokens ([motion.md](motion.md#launch-splash)) |
| Stream field | Lines at 0.24 (dark) and 0.26 (light), 0.8 of that in its calm strength; heads up to 3.6 times as strong, lifted 35% toward white in the dark theme, dimmed to a third from 48px to 16px from the box; the first keystroke's ring 12px deep and 3 times as bright at its crest; the light pool white at 70% in the light theme; the pointer's lens 104px, its bend 6px at most, 36px from the pointer; the motions' shapes as shares of their durations in `web/src/lib/stream-draw.ts` ([motion.md](motion.md#stream-field)) |
