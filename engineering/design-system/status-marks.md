# Status marks

A status mark is the small drawing that names a session's state. This page draws each mark: its strokes, its motion,
its sizes and how it lines up with its word. Which state takes which mark, and the rules for using marks, are in
[status-identity.md](status-identity.md#status-marks).

## The drawing

Every mark follows the same drawing rules, so the twelve read as one family.

| Part | Value |
| --- | --- |
| Box | 14 by 14px at the default size. Positions below are in this box: x to the right, y down, centre (7, 7). |
| Angles | 0 degrees points right (3 o'clock); positive angles turn clockwise. |
| Stroke | 1.6px at 14px, round caps, round joins. |
| Colour | One colour, the state's ([status-identity.md](status-identity.md#session-states)). No fill. |
| Effects | None: no glow, shadow, halo or filled disc. |

The shapes are ones people already know (circular arrows, pause bars, a check, a cross, an hourglass, "Zz"), drawn in
the round strokes of the launch splash's field.

## The twelve marks

| Mark | Means | Strokes | Moves |
| --- | --- | --- | --- |
| Turning arrows | In progress: the agent works now | 4 | Turns |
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

1. **Turning arrows.** Two arcs on a circle of radius 5 round the centre, each 125 degrees long, with 55 degrees
   between them. One runs from 200 degrees (2.3, 5.29) over the top to 325 degrees (11.1, 4.13); the other from 20
   degrees (11.7, 8.71) under the bottom to 145 degrees (2.9, 9.87). Each arc ends in an arrowhead of two 2.6px
   strokes, each 42 degrees off the arc's line, pointing back along it.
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

## Motion

Three marks move wherever they show ([status-identity.md](status-identity.md#live-states)); the other nine are still.

| Mark | What moves | How | Loop | Easing |
| --- | --- | --- | --- | --- |
| Turning arrows | The whole mark | One full clockwise turn | 3s (`--duration-mark-turn`), forever | `--ease-linear` |
| Start line | The shaft and head; the bar stays | Right by 14% of the box (2px at 14px), then back: out over 0.72s, back over 0.88s | 1.6s (`--duration-pulse`) | Out `--ease-enter`, back `--ease-in-out` |
| Question mark | The whole mark, about a point halfway across and 85% down the box, near its point | Still for the first 64% of the loop, then turns to -12 degrees at 74%, +7 at 84%, -2 at 92% and 0 at 100% | 3.2s (`--duration-mark-nod`) | `--ease-glide` |

- Each moving part is its own small `<svg>` layer, placed over the box, and only its `transform` animates
  (`animate-mark-turn`, `animate-mark-nudge`, `animate-mark-nod`), so the compositor runs it. Never animate a path, `stroke-dashoffset`, a filter, a shadow, the stroke width, the size or the
  colour. The cost on a page is in [motion.md](motion.md#idle-budget).
- A moving mark's box clips its layers (`overflow: clip` with a 2px clip margin, so no stroke is cut). Unclipped, a
  moving layer counts as overlapping everything painted after it, and each later item needs a compositor layer of its
  own. The margin is a plain length: Chromium drops a `calc()` there. An engine without `overflow-clip-margin` leaves
  the mark unclipped.
- A mark that does not move is one `<svg>` in the flow, with no positioned layers: a long list draws hundreds of
  them.
- The resting drawing is the one drawn above. Under reduced motion every mark shows it and nothing moves.

## Sizes

A mark keeps its drawing at every size; only the stroke changes, as 0.9 + 0.05 x size px, at most 2.6px.

| Mark | Stroke | Sits in | Where |
| --- | --- | --- | --- |
| 12px | 1.5px | An 18px state badge: 3px above and below | The [state badge](status-identity.md#state-badge) |
| 14px | 1.6px | A 30px row (8px above and below) or a 26px button (6px) | Rows, lanes, board columns, palette results, filter chips |
| 16px, 20px, 32px | 1.7px, 1.9px, 2.5px | A box of even height | Larger surfaces |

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
- The word's line height is a whole pixel with the same evenness as its box, as
  [foundations.md](foundations.md#alignment) says.
- Measured in Chromium: in a sidebar row the mark sits 0.22px above the middle of the title's capitals; in a state badge
  it sits 0.04px below the word's.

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
