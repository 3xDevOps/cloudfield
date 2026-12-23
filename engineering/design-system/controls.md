# Controls

Every interactive control in the dashboard: its anatomy, states, keys, and when to use it. Each section names its
shared component; the whole list is in [components.md](components.md). Pass a component's `variant`, `size` or `tone`
instead of restyling it. Fields, selects, checkboxes, radios and switches are on [forms.md](forms.md). Values are
tokens from [tokens.md](tokens.md); when to use each colour is in [foundations.md](foundations.md).

## Every control

- Heights come from [tokens.md](tokens.md#controls); on a coarse pointer a control a finger must hit is 44px.
- Mark and word sit level, the label in the middle of its box, and every flex button names its `items-*` class
  ([foundations.md](foundations.md#alignment)).
- Never use a bare `<button>` outside `web/src/components/ui/`; use `Button`.
- Labels never wrap. A label that can be long truncates with an ellipsis; its icon, keycap and count keep their size.
- Keyboard focus shows `focusRing` (`lib/utils.ts`): a 2px `--focus-ring` (sky) outline at a 2px offset;
  `focusRingInset` inside a box that clips. One ring per control: a field with buttons inside shows its ring on the
  outside only. A text field shows focus with its own ring and the caret instead ([forms.md](forms.md#fields)).
- Hover changes fill and colour, never position or size, over `--duration-hover` (150ms) on `--ease-hover`. A control
  that is on keeps its look under the pointer. Under a fine pointer, buttons, icon buttons, tabs and chips press in to
  `--scale-press` (0.97); a finger darkens them instead ([motion.md](motion.md#press-and-hover)).
- Quiet text in `--icon-faint` sits only on `--chrome` and `--canvas`; elsewhere it is `--text-muted`
  ([foundations.md](foundations.md#contrast)).
- A control that cannot act fades to `--opacity-muted` and takes no hover and no press. Where there is a reason, its
  tooltip says why (Reconnect to act); `aria-disabled` keeps it focusable so the tooltip can be reached.

## On, chosen and current

A control that is on (a pressed toggle, a toggle-bar chip, a filter chip), chosen (a segment) or current (the page tab,
a head chip, the phone tab bar's tab) reads as on at a glance in both themes, never by a faint tint alone.

| Part | On | Off |
| --- | --- | --- |
| Fill | `bg-chosen` over the whole control: `--text` at 18% (light 24%) | None, or the track's own fill |
| Ring | `shadow-chosen`: 1px inside the edge, `--text` at 55% | None |
| Label and icon | `--text` | Label `--text-muted`; icon `--text-muted` or `--icon-faint` |
| Under the pointer | Unchanged | The hover fill; label and icon turn `--text` |

`web/src/design-system.test.ts` measures these in both themes and fails below each floor:

| Pair | Floor | Dark | Light |
| --- | --- | --- | --- |
| On fill against the bar or surface under it (`--chrome`, `--canvas`, `--soft`, `--raised`) | 1.5:1 | 1.53 to 1.59 | 1.54 to 1.56 |
| Ring against the same surfaces | 3:1 | 5.15 to 5.71 | 3.98 to 4.15 |
| On label (`--text`) against off label (`--text-muted`) | 1.7:1 | 1.71 | 1.95 |
| On fill against the hover fill on the same surface | 1.2:1 | 1.29 to 1.47 | 1.40 to 1.45 |
| `--text` on the on fill | 4.5:1 | 6.79 to 8.49 | 6.69 to 7.15 |

The hover fill itself stays at 1.08:1 to 1.21:1 against its surface (light 1.06:1 to 1.12:1), so hover never reads as on.

- Text inside an on control is `--text`; a chosen segment turns a `text-muted` count inside it to `--text` itself.
  `--text-muted` there is for an icon only (3:1 or more), such as an agent's mark
  in a head chip. A count with a tone (Needs you, Review) keeps the surface its tint is measured on under it:
  `bg-chrome` in a page tab, `bg-soft` in a segment or a page tile.
- `Button` draws on for `aria-pressed` on `secondary` and `ghost` at every size, and for `aria-current="page"` on icon
  buttons. The segmented highlight (`segmented.thumb`), the toggle bar, page tabs, head chips (`headChip`), the phone
  tab bar and the phone's page tiles take the same fill and ring. Never restyle on at a call site.
- Focus keeps its sky ring. On a segment, a page tab or a head chip the ring sits inside the box: its outer edge holds
  3:1 against the track; in the light theme its inner edge measures 2.7:1 to 2.9:1 against the chosen fill.
- On is never peach, which is Needs you only, and never sky.
- A selected row in a list is not a control: it takes `--selection` and weight 500
  ([foundations.md](foundations.md#surfaces)). Its fill stays fainter (1.17:1 in light, 1.30:1 in dark), the most its
  `--text-muted` lines allow at 4.5:1 in a dialog or menu, and its weight marks it.
- A chosen choice card keeps its own look: `shadow-card-chosen` (1.5px, `--text` at 55%) and its filled radio or check
  ([forms.md](forms.md#radios-and-choice-cards)).
- A checked menu item shows its check and its label in `--text` ([Menus](#menus)).

## Surface the common actions

A control nobody can see is a control nobody uses.

- Put the actions people use most on the surface, as visible buttons beside what they act on. A value someone changes
  in place, such as a member's role, is a select in the cell that shows it.
- The More menu (the `Ellipsis` icon button) holds rare actions. Never make it, or a hover-only control, the only way to
  a common one. A sidebar session row is the one exception ([layout.md](layout.md#session-rows)).
- Pick a list of checkboxes with a search field over adding items one at a time from a dropdown.
- A page people need often gets its own place in the frame ([layout.md](layout.md#the-app-frame)), not a menu item two
  levels down. When a surface gets crowded, regroup it rather than folding actions into menus.

### Row actions

- A row shows at most two actions at rest, at its trailing end; the rest go in its `...` menu, which shows on hover and
  focus and opens on right-click and Shift+F10.
- In a 30px row an action is a 24px ghost icon button, and only when [the icon table](foundations.md#icons) gives it an
  obvious icon (Copy, Delete, Open to the side). In a taller row (a table, an inset list) an action is a Small (28px)
  `secondary` button with words; on a card it is the card-size button ([surfaces.md](surfaces.md#cards)).
- An action may rest quieter (`text-icon-faint`) and brighten while the row is hovered, selected or holds focus.
- A value that stays on or off (a schedule, a watch) is a compact [switch](forms.md#switches) in the row, named by the
  setting. Something that happens once (Launch now, Retry, Delete) is a button.
- A destructive action may sit on its row as a ghost icon button; it asks first as [surfaces.md](surfaces.md#dialogs)
  says.

## Match the control to the choice

Show a choice's options where one press changes them; a menu is only for a list too long to show.

| Choice | Control |
| --- | --- |
| One of two or three short options | [Segmented control](#segmented-controls) |
| Options that each need a sentence | [Choice cards](forms.md#radios-and-choice-cards) |
| Yes or no, sent with the form's button | [Checkbox](forms.md#checkboxes) |
| On or off, applied at once | [Switch](forms.md#switches) |
| A level on a scale | [Level](#levels) |
| One of a long or growing list | [Select or picker](forms.md#selects-and-comboboxes) |

New session's options follow it ([screens.md](screens.md#new-session)).

## Buttons

`Button` (`button.tsx`). A label is a verb and an object in sentence case ([wording.md](wording.md#buttons)).

| Variant | Rest | Hover | Use |
| --- | --- | --- | --- |
| `primary` | `bg-action` (ink), `text-on-accent` | `bg-action-hover`; pressed `bg-action-pressed` | The one main action in a view. |
| `secondary` | `bg-soft`, `text-text`, `shadow-button` (lit edge, `--seam` ring) | `bg-hover`; the shadow stays | Every other action. |
| `ghost` | No fill, `text-muted`, icon `--icon-faint` | `bg-hover`, `text-text` | Toolbars, rows, low-stakes actions such as Copy branch name. |
| `danger` | `bg-state-failed-soft` (12%), `text-state-failed` | The same tint at `--tone-ring` (20%) | An action that loses something: Delete, Discard. |
| `link`, `quiet` | Words, no box | See [Links and text buttons](#links-and-text-buttons) | Inline actions in a sentence. |

- Peach never fills a button. The main answer of a request card is ink like every main action
  ([Answer buttons](#answer-buttons)); peach is the card's ring, the Needs you mark, badge, count and countdown. A
  control that leads to Needs you is an ordinary button or tab carrying a peach [count](#counts-and-tags).
- There is no green confirm button. Outside a request card, Approve (a launch), Save and a harmless confirm use
  `primary`; only a loss uses `danger`.
- An action the app suggests, such as an approval rule after several approvals of one kind, stays `secondary` with one
  `text-muted` line saying why. No stripe, no accent fill ([foundations.md](foundations.md#no-left-edge-stripes)).

| Size | Height | Side padding | Gap | Label | Icon | Radius | For |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Large (`lg`) | 37px (`h-9.25`) | 14px | 8px | `text-ui` 500 | 16px | `rounded-control` (8px) | A main action that stands alone, such as Resume. |
| Default (`md`) | 32px (`h-8`) | 12px | 8px | `text-ui` 500 | 14px | `rounded-control` | Form and dialog footers. |
| Small (`sm`) | 28px (`h-7`) | 9px | 6px | `text-ui` 500 | 14px | `rounded-control` | Every toolbar, a page's own actions included; answers to a request; table and inset-list rows; toasts and callouts. |
| In a card (`card`) | 26px (`h-6.5`) | 9px | 6px | `text-ui` 500 | 14px | `rounded-control` | The one action on a card. |
| In a panel header (`header`) | 24px (`h-6`) | 8px | 6px | `text-ui` 500 | 14px | `rounded-control-sm` (7px) | A workbench panel's 34px header. |

| State | Look and behaviour |
| --- | --- |
| Focus | `focusRing`, following the button's radius. |
| Pressed | Scales to `--scale-press`; `primary` also takes `bg-action-pressed`. |
| Busy | `busy`: the label stays and a 14px `Spinner` takes the leading icon's place, so the width stays too; without one, a trailing keycap gives its place and keeps its width under the spinner, and a button with neither gets the spinner before its label. The button keeps its look, sets `aria-busy` and `aria-disabled`, so it reads as unavailable, and ignores further clicks. |
| Disabled | Every variant fades to `--opacity-muted`, with no hover or press; its tooltip says why ([Every control](#every-control)). |
| Folded | `fold` takes a container query that hides the words, such as `@max-[34rem]/finish:sr-only`: short of room the button keeps its icon, its words stay its accessible name, and its tooltip says them while they are hidden ([layout.md](layout.md#rows-keep-one-line)). |
| Confirmed | A button that reports its result in place keeps its width: Copy branch name becomes Copied with a `text-state-done` check, swapped through `TextSwap` and `IconSwap` ([motion.md](motion.md#content-swap)). `CopyButton` does this for 1.4s and shows no toast: with words as its `children` it is a text button that keeps the width of the longer of its words and Copied; without, a 24px ghost icon button named by `label`. |

### One main action per view

- A view has one `primary`: a page, a dialog, a popover, a focused panel. Sessions shown side by side are tiles; in a
  tile that is not focused, `primary` draws as `secondary`, so the split view still shows one main action.
- One exception: on Home, each card in the Needs you column draws its one action (Answer, Reply, Review) as
  `primary`, since each card is its own item waiting on you, and so does each Needs you row's labelled Answer in the
  phone's Sessions list, and a [mention](screens.md#needs-you) card's Open. Every other card action is `secondary`. In a 45px row that Answer is drawn 32px tall over its
  44px touch target, so the buttons of neighbouring rows stay apart.
- Toasts, banners and callouts float over a view that has its own main action, so their actions (Retry, Update now)
  are `secondary`.
- Buttons in a row sit 8px apart. In a dialog or popover footer they sit at the right end, the main action last and
  Cancel to its left.
- Do: give a harmless confirm the `primary` button. Do not: put two `primary` buttons side by side, or make Cancel one.

### Split buttons

New session is two buttons in a `role="group"` named New session. Both halves are `bg-action` with `text-on-accent`,
1px apart; outer corners are `rounded-control`, the corners beside the gap 2px (`rounded-r-xs`, `rounded-l-xs`). The gap
is structure, not an accent. The main half holds a 15px plus icon, the words and, while single-key shortcuts are on, the
`N` keycap. The second half is square, shows the logo of the agent the last session ran, and its tooltip says what it
repeats (Launch again: Claude Code / Enhanced). Each half has its own name and focus ring. A pressed half takes
`bg-action-pressed` and does not scale. In the sidebar both are `--row-height` (30px); the compact form is 28px with no
keycap. While the New session page is open, the group shows the current place: both halves take `bg-selection` with
`--text`, as a selected row does, and the main half carries `aria-current="page"`, so the page's own Launch is its one
ink button.

### Answer buttons

The answers to one agent request, in the compact layout of a request card ([chat.md](chat.md#request-cards)), are Small
buttons in the agent's own order and words, `RequestActions` (`request-choice.tsx`). The one that lets the work go on
(Allow, Approve) is the main answer, `primary` (ink); a refusal and every other answer are `secondary`. The request
card around them carries the peach: its `--state-needs-you` ring ([chat.md](chat.md#request-cards)). Answers split a narrow card into halves and sit at their own width on the right of a wide one.

- On a fine pointer each answer shows its number as a keycap (1, 2, 3) and that digit answers. No other key answers:
  `Esc` closes or puts off whatever holds the request.
- The label swaps through `TextSwap` once sent. When the request can no longer be answered from this view, every
  answer is disabled and one `text-muted` line beside them says why, such as Reconnect to act.

## Icon buttons

`Button` with an icon size. It requires `label`, which becomes its accessible name and tooltip; `hint` adds a tooltip
to any button. Name the action ("Open to the side"), not the icon.

| Size | Box | Icon | Radius | For |
| --- | --- | --- | --- | --- |
| Default (`icon`) | 28px | 15px | `rounded-control` (8px) | Toolbars, page and panel heads. |
| Small (`icon-sm`) | 24px | 14px | `rounded-control-sm` (7px) | Dense rows, workbench panel headers. |

Both grow to 44px on a coarse pointer. The click target extends 2px past the painted square (`after:-inset-0.5`), so
neighbours 2px apart never overlap.

| Look | Rest | Hover | For |
| --- | --- | --- | --- |
| Ghost | No fill, icon `text-muted` | `bg-hover`, icon `text-text` | The default. An open menu's trigger keeps the hover look. |
| Secondary | `bg-soft`, `shadow-button`, icon `text-muted` | `bg-hover`, icon `text-text` | A standing action in the top bar or beside a field, such as Assistant. |
| Pressed | `bg-chosen`, `shadow-chosen`, icon `text-text` | The same | A toggle that is on (`aria-pressed`), the current item (`aria-current`) ([On, chosen and current](#on-chosen-and-current)). |
| Solid | `bg-action`, icon `text-on-accent` | `bg-action-hover` | Send in the composer. |

Do not: rely on an icon button for a common action whose icon is not obvious; use a button with words.

## Links and text buttons

- A link is `text-accent` (sky), with no underline at rest and an underline 3px below on hover. A link that leaves the
  app ends with a 13px `ExternalLink` icon, 4px from the words.
- Use `<a>` for a place, and the `link` button for an action that reads as words in a sentence, such as Pull branch.
- A `quiet` text button is `text-muted` and turns `text-text` with an underline on hover: a secondary inline action
  inside muted copy, such as Show older (12), Retry account read or Sign in again in a note.
- Neither has a height or padding of its own. Both set their words in `text-ui`; inside a 12px line use `size="sm"`,
  which sets them in `text-ui-sm`, so the words match the sentence. Both widen their touch target to 44px on a coarse
  pointer; their focus ring takes `rounded-chip`. Do not colour either with a state colour, or underline it at rest:
  there is no third, underlined look.

## Segmented controls

`RadioPills` (`radio-pills.tsx`). One of a few short options: a view (Board, List, Map, Lanes), a mode (Enhanced,
Standard, Background), how often something repeats, how long an answer holds. It applies at once, except inside a form
confirmed by a button, where it is a draft like every field ([forms.md](forms.md#form-layout)).

- Track: 28px (`h-7`), `bg-soft`, `shadow-sunk`, `rounded-control`, 3px padding, as wide as its segments and never
  wider than its container; its segments never wrap. Where they do not fit on one line the control shows as a
  [select](forms.md#selects-and-comboboxes) with the same name, value and choices, and turns back once its container has room. Segment: 22px (`h-5.5`), 8px side padding,
  `text-ui-sm` 500 `text-muted`, a 13px icon 6px from the word; hover `text-text`. On a coarse pointer the track is
  44px; each segment is 38px tall and at least 44px wide, and its hit area spans the track's full height.
- A track inside a strip that scrolls sideways (`FadeStrip`) stays one row (`max-w-none flex-nowrap`) and scrolls.
- The chosen segment is `text-text` on the chosen highlight (`bg-chosen`, `shadow-chosen`, `rounded-chip`) that glides
  to a new choice over `--duration-glide` (300ms) on `--ease-glide`, through `SlidingIndicator`
  ([On, chosen and current](#on-chosen-and-current)).
- A segment may carry a [count](#counts-and-tags). The chosen option's help sits under the control in `text-ui-sm`.
- Where room is short, a segment may be its icon or agent logo alone, named by `aria-label` and its tooltip; the chosen
  one adds its word in a place as wide as the longest, so a new choice never moves what follows (New session's agents
  and mode).
- One tab stop (`role="radiogroup"`): arrow keys move and choose, Home and End choose the ends; the highlight can be
  dragged across. In the composer a choice is a request to the agent, so arrows only move focus there and Space, Enter
  or a click chooses.

Do not: use it for options that need a sentence each, or for more than fit at the narrowest width.

## Levels

A level on a short, ordered scale is drawn as the scale, filled from its lowest step up to the chosen one, so one press
changes it and its place on the scale shows. It is a radio group: one tab stop, arrows move the choice. Never use one
for a number, which stays a number field ([Sliders](#sliders)).

- **Bars** (`LevelBars`, `level-bars.tsx`) when the steps need no printed names, such as effort: the scale's `icon`
  first, then one 6px bar a step in a 12px target, rising in height, `--text` up to the chosen one and `--icon-faint`
  after it (`--text` under the pointer). The chosen step's name follows the bars in a place as wide as the longest and
  changes by [content swap](motion.md#content-swap); each bar's tooltip is its name. Pressing the chosen bar again
  clears the choice and prints the empty label, such as Default. A value that is not a step on the scale, such as
  auto, sits after the bars as a chip. Where the bars do not fit on their line, and always on a coarse pointer, they
  fold to a select pill: the bars drawn small to the chosen step, then its name, which a `fold` container query can
  hide; its tooltip says the level.
- **Track** (`LevelTrack`, `level-track.tsx`) when each step has a name, such as sandbox access: a
  [segmented control](#segmented-controls) whose stops rise from the start, its track filled from its start up to the
  chosen stop, which takes the chosen look and meets the fill square, so the two read as one band. Each stop has a
  tone for how much it lets an agent do: `safe` (`--state-done`), `plain` or `warning` (`--state-warning`). Chosen, a
  toned stop draws its icon in its tone, and its name too in the dark theme; the light theme's tones are under 4.5:1
  on the chosen fill, so there the name keeps `--text`. The fill is the tone's soft fill (`bg-chosen` for plain), so
  the band turns with the level. `levelTones` holds the classes for a control that is not a track, such as a
  segmented choice with the same meaning. Each stop's tooltip is its meaning in one line.
  Where the stops do not fit it folds to a select, each meaning under its choice.

## Tabs

Page tabs move between pages; in-panel tabs switch views inside a panel or a card. `Tabs` (`tabs.tsx`).

**Page tabs** sit in the top bar, which sets their order and overflow ([layout.md](layout.md#top-bar)): 28px, 10px
side padding, 7px gap, `rounded-control`, `text-ui` `text-muted`, a 14px `--icon-faint` icon. Hover:
`bg-hover-chrome`, label and icon `text-text`. Current (`aria-current="page"`): a `bg-chosen` highlight with
`shadow-chosen` that glides between tabs, label and icon `text-text`. A count follows the label; Needs you carries its
peach count, on `bg-chrome` while its tab is current.

**In-panel tabs** come in two looks, set by `TabsList` `look`:

- `underline`, for the views of a panel's body: 34px tall with 2px side padding, 20px apart, `text-ui` 500
  `text-muted`; hover `text-text`. Selected: `text-text` and a 2px `--text` bar along the bottom (2px radius) that
  glides to the new tab. The strip's container draws the `--seam` line under it (`border-b border-seam`), so the line
  runs the full width of the panel.
- `segmented`, for a view switch in a card head or at the top of a queue page (the chat card's Chat, Run and Trace;
  Needs you's Waiting and Past questions): drawn as a [segmented control](#segmented-controls) from the same parts
  (`segmented` in `radio-pills.tsx`), each tab with its icon and its count.

**Head chips** switch what a tool's head shows: a terminal or shell, or a browser page (`headChip` in
`head-tools.tsx`). 26px, `rounded-control`, 8px side padding, a 14px icon or agent logo 6px from the label, `text-ui`
`text-muted`; hover `bg-hover`. The current one is `bg-chosen` with `shadow-chosen` and `text-text` at 500 and shows its
20px Close; the others show Close on hover. A chip truncates its label; the row scrolls sideways.

Both: a count follows the label; one tab stop, arrow keys move, Enter or Space shows the tab (a tab can mount a heavy
panel, such as a terminal, so moving alone never does), Home and End go to the ends; the indicator follows the shown
tab and stays on it in a scrolling strip.

The panels beside a session (Details, Changes, Files, Terminal, Browser) are not tabs: several open at once, so they
use the [toggle bar](#toggle-bar).

## Chips

### Filter chips

Toggle buttons where several can be on, such as the board's Needs you, Working, Finished and Failed: 28px,
`rounded-control`, 7px padding left and 10px right, 6px gap, a status mark or icon first. Off: no fill, a `--seam` ring,
`--icon-faint` text, the mark at `--opacity-muted`; hover `text-muted`. On (`aria-pressed="true"`): `bg-chosen`,
`shadow-chosen`, `text-text`, the mark at full strength. A chip that also opens a menu of what it counts ends in a 12px
chevron-down ("4 need you").

### Toggle bar

Toggles in one sunk track, for panels or layers that can be on together, such as the workbench's panel toggles
([workbench.md](workbench.md#panels)). Track: `bg-soft`, `shadow-sunk`, 2px padding, 2px between chips. Chip: 26px
(`h-6.5`), 8px padding left and 9px right, 6px gap, a 14px `--icon-faint` icon, `text-muted`; hover: label and icon
`text-text`. On (`aria-pressed="true"`): `bg-chosen`, `shadow-chosen`, label, icon and count `text-text`.

### Input chips

`InputChip` (`input-chip.tsx`). A chosen value inside a field, such as a scope or a workspace, or a filter's value in a
page's controls row: 24px, `bg-soft`, `rounded-chip`, `text-ui-sm` `text-text`, 8px padding on the left, 6px before a
16px remove button. The button's `×` is `--icon-faint`, turning `text-text` on
`bg-hover` under the pointer; its name says what it removes (Remove repo).

## Filtering a list

Filters sit in the page's controls row after the search field ([layout.md](layout.md#page-head)). Pick the control by
the choice:

| The choice | Control |
| --- | --- |
| One of a few fixed slices of the list (All / Scheduled / By hand) | A [segmented control](#segmented-controls) |
| Several states at once (the board's Needs you, Working, Finished) | [Filter chips](#filter-chips) |
| One person or role (Everyone, Mine, Bob; a role) | A quiet button with the value and a chevron that opens a [menu](#menus), as the sidebar's owner filter |
| Values across several fields (event kind, session, member, workspace) | A **Filter** button (`ListFilter`) that opens a popover; each chosen value then shows as a removable [input chip](#input-chips) in the row |

- While a filter or search narrows the list, the row's trailing end counts it: "3 of 9", `text-ui-sm` `--icon-faint`,
  `tabular-nums`.
- When nothing matches, the list's place shows the pane [empty state](surfaces.md#empty-states) with no icon: the title
  "No {things} match" and a quiet **Clear filters** button. A filter never hides Needs you items silently: say so in the
  filter's menu, as the owner filter does.

## Counts and tags

`CountBadge` (`count-badge.tsx`) and `Badge` (`badge.tsx`). The state badge belongs to
[status-identity.md](status-identity.md#state-badge).

- A count is 18px tall and at least 18px wide, 5px side padding, `rounded-full`, `text-ui-xs` 600 in `tabular-nums`,
  `text-muted` on `bg-soft`. The Needs you count (`tone="needs-you"`) is `text-state-needs-you` on
  `bg-state-needs-you-soft` instead ([status-identity.md](status-identity.md#needs-you-count)), and the Review count
  (`tone="done"`) is `text-state-done` on `bg-state-done-soft`. Over 99 a count reads 99+.
- A count changes at once, except the Needs you count, which pops. The count is part of its control's accessible name:
  Needs you, 2.
- A tag is a short fixed label on a row or card, such as a due time: 18px, 6px side padding, `rounded-chip`,
  `text-ui-xs` 500. Neutral: `text-muted` on `bg-soft`. A tag about a state takes that state's colour as text on its
  soft fill; a state colour is never decoration ([foundations.md](foundations.md#colour-roles)). A warning tag (Root
  access, Always allow; `tone="warning"`) leads with a 12px `TriangleAlert` and takes `--state-warning` on its soft fill
  ([foundations.md](foundations.md#warning)). A tag is also how a schedule, watch or check shows its own state
  ([status-identity.md](status-identity.md#other-objects)).

## Keycaps

`Kbd` (`kbd.tsx`): 18px tall, at least 17px wide, 4px side padding plus 1px at the bottom for the key's edge,
`rounded-chip`, `bg-soft`, `text-ui-xs` `text-muted`, `shadow-keycap` (a 1px ring and a 2px bottom edge in
`currentColor`). On a `primary` button it takes the button's text colour, so the edge still shows. A chord is one cap.
A sequence is one cap per key with the word "then" between them; alternatives take "or" and a range "to" (`Ctrl+1`
to `9`). The words are `text-ui-xs` `text-muted`, 4px from the caps.

| Shortcut | Mac | Windows, Linux |
| --- | --- | --- |
| A single key | `N` | `N` |
| A sequence | `G` then `B` | `G` then `B` |
| A chord | `⌘K` | `Ctrl+K` |
| With Shift | `⌘⇧P` | `Ctrl+Shift+P` |
| With Enter | `⌘Enter` | `Ctrl+Enter` |
| Alternatives | `⌘K` or `⌘⇧P` | `Ctrl+K` or `Ctrl+Shift+P` |

Letters print in capitals (N, J, K). Named keys print in sentence case (Esc, Enter, Tab, Space). Modifiers print as
symbols on macOS (⌘ ⇧ ⌥ ⌃) and as words elsewhere. Detect the platform: never print the Mac key on Windows or Linux.
`formatKeys` and `shortcutLabel` (`web/src/lib/keybindings.ts`) write a binding this way; a sequence comes out as
"G then B", split on "then" for the caps.

## Menus

`Menu` (`menu.tsx`) draws dropdown and context menus.

- Surface: `bg-raised`, `rounded-panel` (12px), `shadow-overlay`, 4px padding, as wide as its longest item and at least
  180px, at most 480px tall, then it scrolls; labels truncate before it leaves the window. It opens 6px from its trigger and scales in from the corner
  nearest it ([motion.md](motion.md#overlays)).
- Item: `--menu-item-height` (32px), 9px side padding, 9px gap, `rounded-control`, `text-ui` `text-muted`, a 15px
  `--icon-faint` icon. Highlighted by pointer or keys: `bg-hover`, `text-text`, at once; the highlight never glides.
  Forced-colors mode paints over the fill, so there the highlighted item also takes a 2px inset outline.
  With a second line it is 46px, the line `text-ui-sm` `text-muted`.
- At the right end: the shortcut as keycaps, a 13px chevron for a submenu, or a 14px `text-text` check for an item that
  is on (`menuitemcheckbox`, `menuitemradio`), whose label turns `text-text` too. The room for the check stays when the
  item is off, so the labels of a group keep one edge.
- Disabled: stays in place, label `--icon-faint`, icon at half strength, its reason in the second line (No commit to
  pull yet). Arrow keys skip it.
- Destructive: last, after a separator; label and icon `text-state-failed`; highlighted `bg-state-failed-soft`.
- A separator is a 1px `--seam` line with 4px above and below, inside the menu's padding. A group label is
  `text-eyebrow` `text-muted`.
- A submenu opens to the right, 9px from its trigger item, or to the left when the right would leave the window.
- One thing, one menu: the More button, a right-click and the phone sheet show the same items in the same order. A
  context menu opens at the pointer, or below the focused row from the keyboard. On a phone a menu of more than six
  items is a bottom sheet ([surfaces.md](surfaces.md#sheets)).

| Key | Does |
| --- | --- |
| Enter, Space or ↓ on the trigger | Opens on the first item; ↑ opens on the last. |
| ↑ ↓, Home, End | Move, skipping disabled items; Home and End go to the first and last item. |
| A letter | Jumps to the next item that starts with it; letters typed within 600ms make a word. |
| An item's shortcut | Picks that item. |
| → / ← | Opens a submenu / goes back from it. |
| Enter, Space | Picks the item. A check item stays open. |
| Escape | Closes the submenu, or the menu, and returns focus to the trigger. |
| Tab | Closes the menu. |
| Shift+F10, the context menu key | Opens the focused row's context menu. |

## Command items

`CommandItem` (`command.tsx`). The command palette ([layout.md](layout.md#command-palette)) lists items with the menu
item's anatomy: icon, name, and the shortcut as keycaps at the right end. A command row is 36px. The highlighted row
takes `bg-hover` at once, and in forced-colors mode the same 2px inset outline as a menu item.

A session result is 46px with two lines. It leads with a 24px tile holding the agent's muted logo; the title in
`text-ui` 500 over its workspace and branch, joined by a comma because the branch holds a slash
([wording.md](wording.md#separators-in-text)); at the trailing end the age in `text-ui-sm` `--icon-faint` and the
[state badge](status-identity.md#state-badge). The search field draws no ring of its own: the caret shows where
typing goes and the highlight where Enter goes.
Groups, keys and size belong to the palette.

## Tooltips

`Tooltip` (`tooltip.tsx`), never the `title` attribute.

- A tooltip names an icon button, then its shortcut as text after " / ": Hide sidebar / ⌘B. A tooltip holds no keycap.
  It also says why a disabled control cannot act, and gives the exact time behind a relative one. Nothing else a person
  needs goes in it.
- `bg-raised`, `rounded-thumb` (6px), `shadow-overlay`, 4px by 8px padding, `text-ui-sm` 500 `text-text`, one line, 6px
  from its trigger.
- It opens after a hover delay, and at once when focus arrives from a navigation key or when the pointer moves along a
  toolbar from one tooltip to the next. Focus the app moves on its own, such as into an opening dialog, shows none. The
  delays live in `Tooltip` ([motion.md](motion.md#overlays)); do not set your own. Escape closes it; it arrives with
  `animate-overlay-in` and leaves at once.

## Hover cards

A hover card explains a term or previews what a name points to: a branch, a file, a member, a session.

- The trigger is a term with a dotted underline in `--text` at 35%, 4px below, or a code chip such as a branch name.
- It opens on hover, keyboard focus and tap, so unlike a tooltip it may hold information.
- `bg-raised`, `rounded-panel`, `shadow-overlay`. A term's card holds at most 25 words and a Guide link. A preview leads
  with a 28px [icon tile](surfaces.md#icon-tiles-and-wells) and the name in `font-code`, then one or two facts (4 files
  changed, +86 -12).
- A person's card shows who controls as [status-identity.md](status-identity.md#presence) words it, never in a state
  colour.
- Put it on the first use of a term on a surface only ([wording.md](wording.md#where-detail-goes)).

## Sliders

A number is a number field. `Slider` (`slider.tsx`) sets a share of a whole in coarse steps, where the end points say
what the ends do: Use only up to, 5% to 100% by 5. It follows the percent sliders of
[ui-dsn](https://github.com/3xDevOps/ui-dsn)'s Spend Planner (`screens/ai-chat-spend`; `.ws31-levers` in
`src/collections/workspace/styles.css`) in this system's tokens.

- A native range input. The track is 4px with an 8px radius, `--text` at `--slider-track`, filled to the value with
  `--accent-mark`. The thumb is a 16px `--text` circle with `shadow-thumb`, and the focus ring goes round it. Forced
  colours bring the browser's own drawing back, with the ring inside the input.
- The input is 28px tall, and 44px on a coarse pointer, so a finger can hit the 4px track.
- The label sits above. The value (`60%`, `text-ui-sm` `--text`, `tabular-nums`) sits 20px after the track in a
  fixed width, so the track keeps its length; it is also the `aria-valuetext`. Help goes under the track, since it
  changes with the value and must not move the thumb ([forms.md](forms.md#fields)).
- The value and the help follow the drag. It saves once, when the pointer that drags or the key is let go or the focus
  leaves; another finger changes nothing. When the browser takes the pointer to scroll, the stored value comes back.
  While it saves it fades and "Saving…" takes the help's place, so nothing below moves.

Where a person scrubs through a sequence, such as the edits in a session's playback, the track is `role="slider"`. Its
value text names the step ("Edit 3 of 9, src/api/router.ts"), ← and → step, Home and End jump to the ends, and a
pointer drags.
