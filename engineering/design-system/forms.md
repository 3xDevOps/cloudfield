# Forms

Fields, selects, checkboxes, radios and switches, and how they make up a form. Every control here also follows
[controls.md](controls.md#every-control); components are listed in [components.md](components.md). Values are tokens from
[tokens.md](tokens.md).

## Form layout

A form is a stack of rows, each a label, its control and at most one hint line.

- Rows sit 16px apart, in a page section, a popover and a dialog body alike. Other blocks in a dialog body (a callout,
  a well of facts) sit 14px apart ([surfaces.md](surfaces.md#dialogs)).
- A required field gets no mark; an optional one adds the word Optional after its label ([Fields](#fields)).
- The form's main action stays off until every required field holds a value, and its tooltip says which one is
  missing. A value the server refuses shows on its field after the action, never before.
- A form confirmed by a button (a dialog, a popover with Save) keeps every choice as a draft until the button. In it, a
  yes-or-no choice is a [checkbox](#checkboxes) and one of a few short options is a
  [segmented control](controls.md#segmented-controls). A [switch](#switches) never sits in such a form, since a switch
  acts at once.
- Esc or Cancel drops the form; a dialog that can lose typed work keeps it as a draft ([surfaces.md](surfaces.md#dialogs)).

## Fields

`Input` and `Textarea`, wrapped in `FormField`, which ties the label, hint and error to the control. A field whose
value comes in kinds (a GitHub username or an email) puts the [segmented control](controls.md#segmented-controls)
that picks the kind at the right end of the label row (`action`), so the label is not said twice.

- Label: `text-ui` 500 `text-text`, 6px above the field. An optional field (`FormField` `optional`) adds the word
  Optional after it in `text-ui-sm` `text-muted`, 6px away, on the same baseline and outside the label, so the field's
  name stays its label. A required field gets no visible mark; its control carries `aria-required`.
- Field: 32px (`h-8`), 10px side padding, `rounded-control`, `bg-canvas`, `text-ui` `text-text`; placeholder
  `--icon-faint`. Machine values (IDs, scripts, paths, commands) use `font-code` at 12px. A one-line value or
  placeholder that does not fit ends in an ellipsis while the field is not focused (`Input` carries `text-ellipsis`),
  so a cut address or name never looks whole.
- Hint: one line 6px below, `text-ui-sm` `--text-muted` on every surface. An error replaces the hint in
  `text-state-failed`, in the server's own words ([wording.md](wording.md#errors)). A length limit shows as `7/32` at
  the right end of that line, in `tabular-nums`. A field whose error can come and go keeps a standing hint, so the
  error takes its line and nothing under the field moves.
- A line that comes and goes never moves the control a person aims at. It replaces the hint in place, or sits on the
  side away from the box's anchored edge: above a box anchored at the bottom (a composer), after the send row of one
  anchored at the top (New session, a popover hanging from a card). A choice whose consequence differs per option
  keeps every option's line in one place sized to the longest, so picking one moves nothing.

| State | Look |
| --- | --- |
| Rest | `shadow-field`: the sunk shade and a `--seam` ring. |
| Hover | `shadow-field-hover`. |
| Focused or open | `shadow-field-focus`: a 1px `--text` ring at `--field-focus-ring`, 3:1 on its surface, plus the caret. A text field shows keyboard focus this way, never with the sky outline; it is the one exception to the focus ring ([foundations.md](foundations.md#surfaces)). |
| Invalid | `shadow-field-invalid` (`--state-failed` ring), `aria-invalid`, the error line. |
| Disabled | Fades to `--opacity-muted`; no hover. |
| Read-only | No clear button; a copy button when the value is worth copying, such as a session ID. |

- A field shows its whole edge and all four corners, at rest and focused. Its ring is drawn 1px outside its box and
  a control's focus outline reaches 4px out (2px at a 2px offset), so every box that clips what it holds (a scroll
  container, `overflow: hidden`, `contain: paint`) keeps at least 4px (`p-1`) between its edge and any field or control
  that can reach it. A field that sits flush under a head takes that room from the head, not from its own edge: New
  session's head keeps 8px under its title and its scrolling form starts 4px above the task box. `fieldEdgeProblems`
  in `web/e2e/layout-scan.ts` checks every text box on every page, dialog and panel, at 1440px, 1180px and phone
  width, in both themes.
- A prefix is fixed text in `text-muted` (`cloudfield/`, `$`) or a 14px icon in `--icon-faint` 8px from the text. A
  suffix may be the keycap that focuses the field.
- Inline actions are 24px square buttons, `rounded-chip`, icon `--icon-faint`, hover `bg-soft` with `text-text`: clear
  (while the field holds an editable value), show or hide a secret, copy (its icon turns to a `text-state-done` check).
- Do not: stack the error under the hint, put help in the placeholder, or let inline actions crowd out the text.

- **Text areas** take the same ring and states, with 7px top and bottom padding. They grow with their text from 40px to
  140px (`field-sizing: content`), then scroll. A field for long text passes a taller cap: 320px (`max-h-80`) for a
  script, a task, a message, a commit message, a pull request description or a list of host keys; 256px for a rule.
  No resize handle, except in a browser without `field-sizing`, where the box keeps its rows, drops the cap and takes
  the handle. The 24px expand button at the top right that opens long text in a tall editor has no component yet. The
  hint may name the key that sends it: ⌘Enter saves the template. A box that writes to an agent, as New session's
  task does, is the [composer](chat.md#the-composer), not a text area.
  A box that starts as one line, such as Notes' Add a note, is a text area with one row at a field's height (32px, 44px
  on touch) that grows the same way. Enter sends it and Shift+Enter starts a line.
- **Search fields** are `SearchField` (`input.tsx`): the 14px search icon in `--icon-faint` leads, 10px in, and the text
  starts 32px in. They end with the keycap of the key that focuses them, and name what they search in the placeholder:
  "Search schedules". The browser's own clear button stays unless the field puts its own action at the trailing end (a
  clear button, a count). On a page it sits in the controls row at 28px tall (`size="sm"`) and 248px wide, and `/`
  focuses it ([layout.md](layout.md#page-head)). The sidebar's search box is raised instead of sunk because it sits on `--chrome`
  ([layout.md](layout.md#sidebar)).
- **Number fields** put − and + steppers inside the right end; they stop at the limits. A unit sits in the prefix or
  suffix. A port or ID shows no thousands separator.
- **Tag fields** hold each value as an [input chip](controls.md#input-chips). Enter adds one; a pasted list becomes one
  chip per item; the placeholder after the last chip says "Add more…".

### Mentioning people

Typing `@` in a box that can mention people lists them ([components.md](components.md#status-and-identity)).

- The list is a popover over the box, never inside its panel, at least 256px wide and at most 256px tall, on the side
  with room. Chat's box lists people above the files in [its own list](chat.md#the-composer). Rows are 32px, 44px on touch: the avatar, the name, and an email or role only where two people share a name.
- The first row is active. ↑ ↓ move, Enter, Tab or a press picks, Escape closes, and focus never leaves the box.
  A name typed out completes by itself once the text goes on, when it is one person's; what follows it stays as typed.
- The picked name is tinted at once ([status-identity.md](status-identity.md#where-the-colour-shows)) and stays plain
  text to type around. The placeholder names the key: "Add a note, @ to mention someone". No line under the box does.

### Time fields

A time of day is one typed, keyboard-driven field on every platform, never the browser's `type="time"`, whose look and
keys differ by browser.

- A field 112px wide: a 14px `Clock` icon in `--icon-faint` at the leading end, the time in `text-ui` with
  `tabular-nums`, and a 24px chevron button named "Pick a time" at the trailing end.
- It shows the time as [`clockTime`](wording.md#numbers-and-time) prints it, in the person's locale. Typing takes
  hours and minutes on a 24-hour clock, with or without the colon (`0300`, `3:00`, `15:45`). Enter or leaving the
  field commits it.
- A typed value that is no time (`25:00`, `abc`) puts the last valid time back and the hint reads, in
  `text-state-failed`: "Type a time such as 09:30."
- The chevron opens a [menu](controls.md#menus) 112px wide and at most 232px tall, listing every half hour. The chosen
  time has a check and is scrolled to the middle; ↑ ↓ move, Enter picks, Escape closes.
- The hint names the time zone by its IANA name ("Times in Europe/Berlin"), and a schedule shows the next launch in
  the person's own zone when the zones differ.
- A date field has the same anatomy with a calendar icon. It has no shared component yet; build it with the time field.
- The time field has no shared component yet. Until it has, a time of day is an `Input` with `type="time"`, 120px wide
  (`w-30`) so a 12-hour time keeps its AM or PM beside the browser's clock icon.

## Selects and comboboxes

`Select` (`select.tsx`) picks one value from a list.

- The trigger is a field: 32px, the field states, the chosen value with its icon (an agent's logo, a workspace's
  picture), and an `--icon-faint` chevron at the right that stays still when the list opens.
- A value changed in place in a table cell, such as a member's role, uses the quiet trigger (`look="quiet"`): 28px, no
  field fill or edge at rest, `bg-hover` under the pointer and while its list is open, so a column of them reads as
  text.
- A select is not a text field: keyboard focus on its trigger is the sky `focusRing`, as on every other control. So is
  a button drawn as a field, such as a popover's field trigger (`PopoverFieldTrigger`).
- Open, the trigger takes `shadow-field-focus` and the list opens 6px below on a [menu](controls.md#menus) surface, at
  least as wide as the trigger. Options use menu items: 32px, or 46px with a second line such as the agent's modes or
  why it is off (Not installed on this server). A disabled option stays, with its reason. The chosen one has a check at
  the right.
- Option icons are icons from the set or real logos, never a colour dot.
- In a composer's tools row a picker is a pill (`look="pill"` on `SelectTrigger` and `PopoverFieldTrigger`): 30px,
  `rounded-control`, no fill until hover or open, which take `bg-hover`; its icon or logo, the value in `text-ui`, and a
  12px chevron in `--icon-faint`. It is as wide as its value, at most 256px, and truncates it; its list is as wide as
  its options need, not as wide as the pill, and the pill carries an `aria-label` naming what it picks (Agent, Model,
  Mode). When the row wraps, its leading and trailing buttons stay on the first line. Where its line is short, a
  `fold` container query on `SelectTrigger` and on a span around the value leaves the pill its icon alone, and a
  tooltip around it says the value.

A combobox is a select with search, for long lists and for picking several. Typing in the trigger filters the list.
Chosen values show as input chips in the trigger; a single choice is one removable chip. The list's footer counts the
choice and names the keys with keycaps: 1 selected, ↑ ↓ to move, Enter to toggle.

Keys: Enter, Space or ↓ opens; ↑ ↓ move; typing jumps to a match (select) or filters (combobox); Enter chooses, closing
a select and leaving a combobox open; Escape closes and returns focus to the trigger. For a few short options, use a
[segmented control](controls.md#segmented-controls) instead.

A list that needs an empty choice (None) is a native `<select>` wearing `field` and `focusRing`, since `Select` has no
empty value.

## Checkboxes

`Checkbox` (`checkbox.tsx`).

- A 16px box, `rounded-chip`, with a 1px `border-control` edge and no fill while unchecked. Checked or mixed, it fills with
  `bg-action` and draws its mark in `text-on-accent` at a 2px stroke, the mark drawing itself in 200ms on
  `--ease-enter`. Mixed is a short dash.
- The label sits 10px to the right; the box aligns with its first line. An optional hint sits under it in `text-ui-sm`.
  The whole label is the target. Rows sit 10px apart. Space toggles. Under a finger the box, a radio and a switch reach
  16px further each way (`coarseHitArea`), past 44px; a scroller that holds one at its edge pads 16px for it.
- A parent shows mixed while only some children are on. Children indent 26px, so their boxes line up under the parent's
  label.
- A checkbox whose choice needs a consequence line may sit in a bordered option: `rounded-control`, a `--seam` ring,
  10px by 12px padding, a soft fill while checked. Invalid: a `--state-failed` edge and the error under the label.

Use checkboxes for several of a list, or for a yes-or-no choice in a form confirmed by a button.

## Radios and choice cards

`RadioGroup` and `Radio` (`radio.tsx`).

- The radio mark is a 16px circle with a 1.5px `--control-border` ring. Chosen, it fills with `bg-action` and a 6px
  `--on-accent` dot fades and scales in (200ms, `--ease-enter`).
- A group whose options each need a sentence is a stack of choice cards (`ChoiceCard`), 8px apart. A card is
  `rounded-card`, `bg-canvas`, `shadow-card`, 12px by 14px padding: the mark, 12px gap, the name in 500 and one
  `text-ui-sm` `text-muted` line. A tag such as Default or Team limit (`tag`) keeps the card's trailing top corner
  while a long name wraps as text beside it, never dropping under it alone. A card that holds more, such as a
  preview of a mode, puts it in the card's children. Three cards whose lines are short sit side by side once their own
  column is 34rem wide (`@container` on the group's parent, `@min-[34rem]:grid-cols-3`), so every meaning shows before
  the choice; the window's width does not decide, since the same group sits in a page column and in a dialog. Hover
  takes the hover fill; the chosen card adds a 1.5px ring of `--text` at 55% (`shadow-card-chosen`) and its filled
  radio mark is the one sign of the choice, with no second check. It is the one selected item that takes a ring.
  Another surface whose whole area is the radio item draws its mark with `RadioMark`, the same circle and dot; a card
  with no radio mark, such as a decision's option, shows a check at its trailing end instead. A choice that opens
  controls of its own, such as colour swatches, keeps them inside its card: the card surface wraps a bare
  `ChoiceCard` and, once chosen, the controls under it, lined up with its name.
- A risky choice keeps its consequence on its card: "Each sudo waits for you. The agent can still change your home."
- The group is one tab stop (`role="radiogroup"`); arrow keys move the choice and the focus together. Options with no
  sentence of their own are a [segmented control](controls.md#segmented-controls).

## Switches

`Switch` (`switch.tsx`). Track 34 x 20px, `rounded-control`, 2px inset; thumb 16px, `rounded-thumb` (6px), 14px
travel. The compact switch (`size="compact"`) has a 28 x 16px track (6px radius), a 12px thumb (4px radius) and 12px
travel. The track has a transparent 1px edge, which forced-colors mode paints; there the thumb turns `CanvasText`, so
the switch and its state still show.

- Off: the track is `--text` at 14% and the thumb is `--text`. On: the track is `bg-action` and the thumb turns
  `--canvas`. The thumb glides in 200ms on `--ease-pop`; while pressed it stretches 4px toward where it will go.
- A switch lives in a settings row: the label (500) and at most one help line on the left, the switch at the right end.
  The whole row is the target (`role="switch"`, `aria-checked`), 12px above and below, rows divided by a `--seam` line.
  The compact switch sits 10px from an inline label in dense panels and rows. Space and Enter toggle.
- In a list, a value that stays on or off (a schedule, a watch) is a compact switch in the row, named by the setting
  (Scheduled, Watching), never by an action ([controls.md](controls.md#surface-the-common-actions)).

Use a switch for a setting that applies at once, never inside a form confirmed by a button. Help never restates On or
Off; the switch shows it.
