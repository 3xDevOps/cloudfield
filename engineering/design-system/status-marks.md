# Status marks

A status mark is the small drawing that names a session's state. This page draws each mark: its strokes or tiles, its
motion, its sizes and how it lines up with its word. Which state takes which mark, and the rules for using marks, are in
[status-identity.md](status-identity.md#status-marks).

## The drawing

Every mark but Working's follows the same drawing rules, so the set reads as one family. Working's mark is the one
exception: filled square tiles instead of strokes, drawn for each size ([Sliding tiles](#sliding-tiles)).

| Part | Value |
| --- | --- |
| Box | 14 by 14px at the default size. Positions below are in this box: x to the right, y down, centre (7, 7). |
| Angles | 0 degrees points right (3 o'clock); positive angles turn clockwise. |
| Stroke | 1.6px at 14px, round caps, round joins. |
| Colour | One colour, the state's ([status-identity.md](status-identity.md#session-states)). No fill. |
| Effects | None: no glow, shadow, halo or filled disc. |

The shapes are ones people already know (pause bars, a check, a cross, an hourglass, "Zz"), drawn in the round strokes
of the launch splash's field.

## The twelve marks

| Mark | Means | Strokes | Moves |
| --- | --- | --- | --- |
| Sliding tiles | In progress: the agent works now | None: 3 tiles in a tray of 4 slots | Slides |
| Start line | Setting off: a sandbox or agent is starting | 3 | Nudges forward |
| Question mark | Asks you something | 2 | Nods |
| Fading pulse | No progress: the beat died out | 3 | No |
| Hourglass | Waits on something else | 4 | No |
| Pause bars | Paused | 2 | No |
| Zz | The agent is not running | 2 | No |
| Reply arrow | The turn is over; nothing is asked | 2 | No |
| Finish line | Reached its end | 3 | No |
| Check in a ring | Completed | 2 | No |
| Joining streams | Merged | 2 | No |
| Cross | Failed | 2 | No |

Start line and Finish line are a pair: one leaves the start line, the other reaches the finish line.

### Drawings

1. **Sliding tiles.** A 2 by 2 tray of square slots with three tiles in it; see [Sliding tiles](#sliding-tiles).
2. **Start line.** A bar at x 2.25 from y 3.5 to 10.5 (7px). A shaft along y 7 from x 4.75 to 12 (7.25px). A head of
   two 3.9px strokes at 45 degrees, from (9.25, 4.25) and (9.25, 9.75) to the tip (12, 7).
3. **Question mark.** A hook from (4.1, 4.75) up over a crown at (7, 1.9), down the right side through (9.9, 4.5),
   curling in to (8, 7.05) and ending straight down at (7, 8.85). Its point is a 0.5px stroke at x 7 from y 11.4 to
   11.9.
4. **Fading pulse.** One line along y 7: flat from x 1.75 to 3, up to (4.25, 4), down to (5.5, 10), back to
   (6.75, 7), flat to x 7.5. Then a dash from x 9.25 to 10 at 55% opacity and a dash from x 11.75 to 12.25 at 25%.
5. **Hourglass.** Bars at y 2.5 and y 11.5, each from x 3.5 to 10.5 (7px). Two sides leave the top bar at x 4.5 and
   x 9.5, bow in to meet at the centre (7, 7), and bow out again to x 4.5 and 9.5 at the bottom bar.
6. **Pause bars.** Two upright strokes at x 4.5 and x 9.5 (5px apart), each from y 3.5 to 10.5 (7px).
7. **Zz.** A large Z: top from (2.25, 6.25) to (7.25, 6.25), diagonal to (2.25, 11.75), bottom to (7.25, 11.75). A
   small z: top from (8.25, 2.5) to (11.75, 2.5), diagonal to (8.25, 6), bottom to (11.75, 6).
8. **Reply arrow.** A stem from (11.5, 11) up to y 8.75, curving with a radius of about 2.75px into a line along y 6
   that runs left to x 3. A head of two 3.9px strokes at 45 degrees, from (5.75, 3.25) and (5.75, 8.75) to the tip
   (3, 6).
9. **Finish line.** A shaft along y 7 from x 2 to 9.25. A head of two 3.9px strokes at 45 degrees, from (6.5, 4.25)
   and (6.5, 9.75) to the tip (9.25, 7). A bar at x 11.75 from y 3.5 to 10.5.
10. **Check in a ring.** A full circle of radius 5.5 round the centre. A check from (4.6, 7.2) down to (6.3, 8.9) and
    up to (9.4, 5.4).
11. **Joining streams.** An upper stream from (2.5, 3.5), level at first, bending down into a join at (8.25, 7), then
    straight on to x 11.5. A lower stream mirrors it from (2.5, 10.5), bending up into the same join.
12. **Cross.** Diagonals from (3.5, 3.5) to (10.5, 10.5) and from (10.5, 3.5) to (3.5, 10.5).

### Sliding tiles

Working's mark is a small sliding-tile puzzle: a 2 by 2 tray with one slot always empty. Each step the tile clockwise
of the gap slides into it and lands brightest, so the gap and the newest tile walk clockwise round the tray, one slot a
step, without end. Its outline never changes while it moves.

| Part | Value |
| --- | --- |
| Slots | The box in quarters. Each slot is a square 1px inside its quarter, so slots sit 2px apart and 1px from the box's edge: 4px at 12px, 5px at 14px, 6px at 16px, 8px at 20px. Every edge at rest falls on a whole pixel at 1x and 2x. |
| Corners | 0.5px at 12 and 14px, 1px at 16 and 20px: square enough that a tile never reads as a dot. |
| Tray | All four slots at `--opacity-track` (0.2), drawn once, so the empty slot always shows. |
| Tiles | Three, in `currentColor`, over the slots: the newest at full colour, the one before at `--mark-tile-mid`, the oldest at `--mark-tile-dim` ([tokens.md](tokens.md#tints)). At the dim step a tile over its slot holds 3:1 on every surface a mark sits on, in both themes. |
| Still frame | The frame the loop starts on: the top-left tile dimmest, the top-right in the middle, the bottom-right brightest and the bottom-left slot empty, a tray three-quarters filled clockwise with the next slot open. Under reduced motion and with `still` (Running, and work shown in the working colour that is not live) the mark shows this frame. A mark that turns live joins the page's shared place in the loop rather than starting from it. |
| Colour | One colour, the state's. No stroke, glow or outline. |

`Tiles` in `status-dot.tsx` draws the tray and places each tile from the list of slots; `motion.css` holds the motion.
A unit test replays the motion from `motion.css` step by step: three tiles on three slots, each step one tile sliding
into the empty slot beside it and landing brightest, the others dimming one level, and the loop closing.

## Motion

Three marks move wherever they show ([status-identity.md](status-identity.md#live-states)); the other nine are still.

| Mark | What moves | How | Loop | Easing |
| --- | --- | --- | --- | --- |
| Sliding tiles | Each tile; the tray stays | The tile clockwise of the gap slides one slot into it over the first 60% of a step and brightens as it lands, while the others dim one level. A tile moves every third step and goes round all four slots in twelve | 2s, four steps of 500ms (`--duration-mark-slide`); a tile's own loop is twelve steps | `--ease-standard` |
| Start line | The shaft and head; the bar stays | Right by 14% of the box (2px at 14px), then back: out over 0.72s, back over 0.88s | 1.6s (`--duration-pulse`) | Out `--ease-enter`, back `--ease-in-out` |
| Question mark | The whole mark, about a point halfway across and 85% down the box, near its point | Still for the first 64% of the loop, then turns to -12 degrees at 74%, +7 at 84%, -2 at 92% and 0 at 100% | 3.2s (`--duration-mark-nod`) | `--ease-glide` |

- Each moving part is its own small `<svg>` layer, placed over the box, and only its `transform` animates
  (`animate-mark-nudge`, `animate-mark-nod`), or for a tile its `transform` and `opacity` (`animate-mark-slide`), so
  the compositor runs it. Never animate a path, `stroke-dashoffset`, a filter, a shadow, the stroke width, the size or
  the colour. The cost on a page is in [motion.md](motion.md#idle-budget).
- Every live Working mark on a page steps at the same moment, so thirty move as one and a row that scrolls in never
  ticks out of step. A mark that starts to move sets its tiles' `startTime` to 0, the origin of the document
  timeline, so its place in the loop is the document clock's and it joins the others in the same frame however late
  it mounted. A negative `animation-delay` puts each tile its own number of steps further into the loop.
- A moving mark's box clips its layers (`overflow: clip` with a 2px clip margin, so no stroke is cut). Unclipped, a
  moving layer counts as overlapping everything painted after it, and each later item needs a compositor layer of its
  own. The margin is a plain length: Chromium drops a `calc()` there. An engine without `overflow-clip-margin` leaves
  the mark unclipped.
- A stroke mark that does not move is one `<svg>` in the flow, with no positioned layers: a long list draws
  hundreds of them. Working's tray keeps its layers at rest, so its still frame is the frame the loop starts on.
- The resting drawing is the one drawn above; Working's is its still frame. Under reduced motion every mark shows it
  and nothing moves: the motion sits behind `motion-safe:`, so no rule can outrank the switch.

## Sizes

A stroke mark keeps its drawing at every size; only the stroke changes, as 0.9 + 0.05 x size px, at most 2.6px.
Working's tiles are drawn for each size instead ([Sliding tiles](#sliding-tiles)). `StatusMark` and `Spinner` take
`size` 12, 14, 16 or 20.

| Mark | Stroke | Tile | Sits in | Where |
| --- | --- | --- | --- | --- |
| 12px | 1.5px | 4px | An 18px state badge: 3px above and below | The [state badge](status-identity.md#state-badge), the status pill's counts among them |
| 14px | 1.6px | 5px | A 30px row (8px above and below) or a 26px button (6px) | Rows, lanes, board columns, palette results, filter chips |
| 16px | 1.7px | 6px | A 28px row (6px above and below) or a 20px lead | The chat's live line: the thinking indicator and the lead of a live block of steps |
| 20px | 1.9px | 8px | A box of even height | Larger surfaces |

- The mark's size has the same evenness as the height of the box it sits in, so its top lands on a whole pixel and its
  strokes stay crisp.
- Never set a stroke width on a mark from outside: the component sets it from the size.
- The component sets each layer's box, colour and stroke inline, so a parent's rule for the icons inside it (a row's or
  a button's `[&_svg]` size or colour) never reaches a mark.

## Vertical alignment

The mark's box is centred on the middle of its word's capital letters, and the word sits in the middle of its own box,
to the pixel. With Instrument Sans this needs no nudges, only whole-pixel boxes.

| Text size | Ascent and descent (px, as Chromium rounds them) | Line box that fits them |
| --- | --- | --- |
| 11px | 11 and 3 | 14px |
| 12px | 12 and 3 | 15px |
| 13px | 13 and 3 | 16px |

- Instrument Sans has an ascent of 0.97em, a descent of 0.25em and a cap height of 0.735em. At 11 to 13px the middle of
  the capitals is within 0.25px of the middle of the line box, so centring the line box centres the capitals.
- Mark and word sit in one flex row with `items-center`. No `translate` or `top` nudge, and no `text-box-trim`, which
  Chromium 130 lacks.
- A box that wraps the mark, such as a parent row's fold button, is a flex box too. In a plain inline wrapper the mark
  sits on the text's baseline, 2px above the middle of a 20px line.
- The word's line height is a whole pixel with the same evenness as its box, as
  [foundations.md](foundations.md#alignment) says.
- Measured in Chromium: in a sidebar row the mark sits 0.22px above the middle of the title's capitals; in a state badge
  it sits 0.04px below the word's.

## Adding a mark that moves in steps

A mark whose motion is a few distinct moves, like the sliding tiles, is a set of layers on one shared loop:

1. Draw the resting frame from a small description in code, such as a list of slots, never as pasted path data.
2. Give every moving layer the same keyframes, each layer further into the loop by a whole number of steps, so the
   layers cannot drift apart and the loop has no seam.
3. Animate only `transform` and `opacity`, in one keyframes rule per layer, behind `motion-safe:`, with a duration
   token for one step ([motion.md](motion.md#what-may-animate)).
4. Make the first frame of the loop the one that says the state best: reduced motion and `still` show it.
5. Add a unit test that replays the keyframes from `motion.css` step by step and checks the rules the motion depends
   on, and lock the phase to the document clock as [Motion](#motion) says.

## Adding a mark

A new mark is for a new meaning only; a state that shares a meaning with another takes its mark
([status-identity.md](status-identity.md#adding-a-state)).

1. Draw it in the 14px box by [The drawing](#the-drawing): two to four strokes, round caps, one colour, no fill, a
   shape people already know.
2. Greyscale check: set it at 12px in greyscale beside the other marks. Its shape alone must tell it apart.
3. Family check: the same stroke weight, caps and kind of short-stroke drawing as the rest, so the set reads as one
   family at 14px and in a state badge.
4. Check its [vertical alignment](#vertical-alignment) beside a word at 11, 12 and 13px.
5. Give it motion only when its state is live, by [Motion](#motion).
6. Add its drawing and its row to [The twelve marks](#the-twelve-marks) and the shared mark component, and show it beside
   the others in the pull request's pictures for the design review ([README.md](README.md#how-to-add-or-change-ui)).
