# Motion

Motion in the dashboard explains a change: where something came from, where it went, or what it turned into. This
page gives each motion pattern with its values and where it is used, then the rules that keep motion cheap. Every value
is a token in [tokens.md](tokens.md#motion); code names the token, never the number.

## Principles

- Motion answers a change the person caused, or marks something that is live right now. It never decorates still data.
- Motion is short and calm. Most of it lasts 130 to 300ms. Only `--ease-pop` overshoots, and only on a switch thumb,
  a changed Needs you count and a landed file.
- Motion never blocks. A person can act while anything moves, and a new change starts from wherever the last one is.
- Content does not animate on a first load, hydration, a replay, a history page, a session switch or a scope change.
  The person did not cause those, and they would set the whole screen moving. A session opened for the first time in
  the window enters once ([Session entrance](#session-entrance)); going back to it does not replay that.
- A press never blanks the screen, even for one frame. What a press opens is drawn complete in the first frame that
  shows it, and everything the press did not change holds still ([Kept content](#kept-content)).
- Only something live loops, and the loop stops when the live thing stops.
- A changing value never shifts its neighbours: counts keep a fixed width and numbers use `tabular-nums`.
- `prefers-reduced-motion: reduce` stops all of it ([Reduced motion](#reduced-motion)).
- Two motions are decorative: the desktop launch splash, once per launch ([Launch splash](#launch-splash)), and the
  stream field, which the current draws in and carries off, and which bends under a pointer
  ([Stream field](#stream-field)).

## Press and hover

| Pattern | Values | Used on |
| --- | --- | --- |
| Hover | Colour, fill, border and shadow fade over `--duration-hover` (150ms) on `--ease-hover` | Every control, row, menu item, tab and card |
| Press | Scale to `--scale-press` (0.97) over `--duration-press` (150ms) on `--ease-press`; back over `--duration-release` (130ms) | Buttons, icon buttons, tabs, chips, panel toggles |
| Switch thumb | Slides over `--duration-200` on `--ease-pop`; while pressed it stretches 4px toward its travel over `--duration-press` | Switches ([forms.md](forms.md#switches)) |
| Checkbox mark | Draws in over `--duration-200` on `--ease-enter` | Checked and mixed checkboxes |

- A control scales only under a fine pointer. Under `coarse:` (a finger) it shows its pressed fill instead.
- Joined buttons (a split button, segments in a track) never scale, since they share an edge; a pressed half changes
  its fill instead.
- Links, quiet text buttons and disabled controls do not press.
- Focus outlines, row selection and the current page change at once. Do not fade a focus outline: it must be where the
  keyboard is now.
- A card that opens something swaps `shadow-card` for `shadow-card-hover` on hover.

## Glide

A glide moves one selection indicator between items when the choice changes: the raised thumb of a segmented
control, the underline of tabs, the current top-bar tab, the open session's sidebar row, the current row of a settings
list.

- The indicator moves over `--duration-glide` (300ms) on `--ease-glide`. `SlidingIndicator` draws it: items carry
  `data-indicator-key` and the indicator's parent is the positioned container.
- A highlight is not a selection. The menu, select or palette item under the pointer or the keyboard takes the hover
  fill at once and never glides.
- The selected item's own fill stays transparent, so the item and the indicator never show at once.
- The indicator follows keyboard selection too, and stays on its item when a strip scrolls.
- It jumps into place without a glide on its first measured layout and on a window resize.

## Folds

| Part | Values |
| --- | --- |
| Opening | `animate-collapsible-down`: height from 0 to the content over `--duration-expand` (250ms) on `--ease-enter`; the content fades in with `animate-fade-in` (200ms) |
| Shutting | `animate-collapsible-up`: height to 0 over `--duration-200` on `--ease-standard` |
| Chevron | A right-pointing chevron turns 90 degrees over `--duration-200` on `--ease-standard` |

- The clip lives only in the keyframes, so an open body never cuts the focus outlines of the controls inside it.
- `Collapsible` unmounts a body once it is shut.
- Never glide the height of a virtual list or of a list that can hold hundreds of rows, such as a sidebar group: turn
  the chevron and fade the rows in. Opening a block of steps in the chat splices rows into its virtual list at once.
- A select's chevron does not turn when its list opens.

## Overlays

| Surface | Enters | Leaves |
| --- | --- | --- |
| Menu, popover, select list, hover card | `animate-overlay-in`: fade and scale from `--scale-popover` (0.98) over `--duration-popover` (130ms) on `--ease-enter` | At once |
| Tooltip | `animate-overlay-in` | At once |
| Dialog, command palette | `animate-dialog-in`: fade and scale from `--scale-enter` (0.95) over 200ms on `--ease-enter` | At once |
| Scrim | `animate-scrim-in`: fade over 200ms on `--ease-standard` | At once |
| Sheet | `animate-sheet-up`, `-left` or `-right`: slides from its edge over 220ms on `--ease-sheet` | At once; the sidebar sheet slides back with `animate-sheet-left-out` |
| Box docked to a row | `animate-expand-right`: wipes open from the row over 220ms on `--ease-enter` | At once |
| Toast | Fades in and slides `--slide-toast` (12px) from the right over 250ms on `--ease-enter` | Fades over 250ms while it slides down out of the stack over `--duration-glide`; a swipe throws it to the side |

Anything this page gives no exit for leaves at once.

- A floating surface scales from the corner nearest its trigger: set its origin to the Radix transform-origin
  variable, such as `origin-(--radix-popover-content-transform-origin)`.
- A centred dialog scales with `transform` and keeps its centring in the separate `translate` property. An animation
  that sets `translate` moves it off centre.
- A tooltip opens 250ms after the pointer arrives, at once on keyboard focus, and at once within 300ms of another
  tooltip closing, so moving along a toolbar does not wait at every button.
- A closing tooltip never animates: Radix keeps an animating tooltip mounted on top, where it takes the Escape meant
  for the layer under it.
- A surface that slides out from under an edge is clipped at that edge.

## Content swap

When content is replaced in place (a state word, a button label, a pill's text, a tab body), it crossfades.

- `animate-swap-in`: the new copy fades in from a `--blur-swap` (4px) blur over 200ms on `--ease-glide`; the old copy
  fades out over the same 200ms.
- The box's size follows over `--duration-glide` (300ms) on `--ease-glide`, so a longer label does not jump.
- `TextSwap` swaps a word and `IconSwap` an icon. Assistive technology hears only the incoming copy.
- Key a swap by the state it shows, never by a ticking value: a clock would crossfade every second.
- Blur only text and small blocks. A blur on a list or a panel repaints the whole box on every frame.
- A confirmation such as Copied holds for 1.4s (`useTimedFlag`), then swaps back.

## Kept content

An entrance is for an item that just arrived, never for content that was already known.

- A page, a page's view, a settings section, a session and an empty state appear at once, on every visit. None of
  them fades in.
- A page that reads its own data keeps its last answer: opening it again draws that answer at once while it reads
  again, and the fresh answer replaces it in place. A word such as Loading shows only when the page has never had an
  answer, and a skeleton only after 200ms of waiting. A kept answer that offers an action waits instead: a session's
  request dock stays empty until its stream catches up, since a request read on an earlier visit may have been answered
  elsewhere, and Settings > Agents draws the list it read last time with each row's sign-in action left out until the
  fresh list lands.
- A state that waits on a connection, such as the composer's Connecting to the agent, waits 600ms before it shows,
  the blip the reconnect pill waits out too ([surfaces.md](surfaces.md#banners-and-callouts)), so a session opened
  again keeps its look while its stream reopens. For those 600ms the session also keeps the control its stream last
  held, when the stream asks for it back on its own (its owner, on a computer) and no other member holds it now, so In
  control, Watching, the message box and the buttons that need control do not change and change back. A press that
  needs the stream or its control in that time shows Connecting to the agent at once instead of doing nothing.
- One press changes everything it changes in the same frame: the current tab and the page it opens, a row and the
  session it opens. A callout or a dock that a page shows does not arrive a frame later and push the page down.

`web/e2e/no-flicker.spec.ts` records every frame around the common presses with `watchFrames`
(`web/e2e/harness/frames.ts`) and fails on a frame that blanks or moves what the press did not change.

## New content

Rows, cards and chat blocks added after the first render enter with `animate-entrance`: they fade in and rise
`--rise-entrance` (6px) over 300ms on `--ease-enter`.

- In a burst each waits `--stagger-row` (40ms) after the one before, up to the eighth; the rest arrive with the
  eighth. `playEntrance` takes the row's `index` and applies the cap.
- The chat plays it only for blocks new since its last render: a new message, a streamed burst, the steps a person
  just opened. A streaming answer's new Markdown blocks enter the same way, with no blur.
- It never plays on a first load, a replay, a history page or a session switch.
- The request dock above the composer: an answered request fades out over `--duration-200`, then the dock glides its
  height over `--duration-glide` to the next card, which fades in over `--duration-250`. A preview that arrives late
  glides the card open.
- A list waiting on a new filter or search holds its old rows at `--opacity-muted` (0.45) until the answer lands; the
  new rows then enter.
- A short list the person reorders, and at most eight cards moving between Home's columns, glide each item from its
  old place with `transform` only (`web/src/lib/flip.ts`). Never in a virtual list.
- Rows leave at once.

## Session entrance

A session opened for the first time in this window enters: a new session, a new tab of one, or one picked into a new
pane. It plays only when the person caused it (the page has had a press or a key) and never when they come back to a
session already shown in this window. `web/src/routes/run/first-open.ts` decides and plays it. All of it ends within
400ms, and nothing starts from blank: what the person saw before is replaced in the same frame.

| Part | Motion |
| --- | --- |
| Chat card | Rises 8px into place over `--duration-300` on `--ease-enter`; it never fades, so its content shows from the first frame |
| Tab | Its contents slide 8px in from the leading side and brighten from `--opacity-muted` over `--duration-220` on `--ease-enter`; the tab itself holds still, so its underline stays measured |
| Toolbar items | The same, each `--stagger-row` after the one before, from the tab up to the fourth item |
| First messages | Up to three first rows of a conversation that was empty, or that opened with the session, play the [entrance](#new-content) as they land |

- A new split pane first glides in as [Workbench](#workbench) says; its session enters when it lands.
- Under reduced motion the tab and toolbar items only brighten, and the card and rows hold still.

## Stream field

The [stream field](surfaces.md#stream-field) belongs to its current: it arrives and leaves the way the flow would, and
rests in between. Each motion draws every frame from the lines and the flow's travel time along them.

| Moment | Motion |
| --- | --- |
| Enters | The current is released from upstream over `--duration-field-enter` (820ms). Each line is drawn behind a bright head that leaves the upstream edge as the front reaches it, races down its own line at the flow's speed or faster, parts around the box and runs on; a head dims to a third as it passes within 48px of the box, where the lines crowd beside the words. The light blooms from 0.9 of its size on `--ease-enter`. The rest drawing takes over in the last fifth. Only when its session [enters](#session-entrance); otherwise the rest drawing fades in over `--duration-200` once it is painted |
| Pointer | Lines within 104px of a mouse pointer bow apart along their normals, most 36px from it and by at most 6px, as if the pointer pressed into strings. The bend follows the pointer and eases back when it stops or leaves. Not on touch, and not over the box |
| First keystroke | At the first keystroke or the first message, one ring leaves the caret and crosses the field, bowing the lines up to 12px as it passes and brightening them at its crest; behind it the current runs out, its lines breaking into streaks that stretch and are carried off downstream. All of it over `--duration-field-run-out` (680ms); the light fades over `--duration-360` |
| Surges | Leaving New session for an Enhanced session, the current surges: streaks with bright heads on the heaviest lines are carried off downstream over `--duration-field-surge` (520ms), and the whole field slides 140px downstream with them |
| Combs | Leaving New session for a Standard session, the streaks stop, slide on and lie flat on the terminal's rows, each row fading as its text lands, over `--duration-field-comb` (620ms). Only the terminal's text block takes rows; streaks outside it are gone by 300ms |

- At rest the field does no work: no timer, no frame callback, no running animation.
- A worker draws every frame, on canvases the page hands it (`transferControlToOffscreen`), so the page's main thread
  does no field work during an enter, a leave or a bend. One worker serves every field on the page and stops with
  the last one. The page measures the field and its box on a layout or theme change, which a `ResizeObserver` on
  both coalesces to one a frame, and passes the mouse pointer on. A browser without such a worker shows no field.
- The worker draws only during an enter or a leave, each under a second; while a mouse pointer moves over the field,
  one repaint a frame of only the region around the pointer, found through an index of the line segments by 32px
  cell; and on a layout or theme change.
- The rest drawing is a grid of canvases 300px square at the display's density, capped at 2x, painted a few a frame.
  A pointer frame repaints and hands the compositor only the one to four tiles it touches, and allocates nothing.
  Enter and leave frames draw at the same density on one more canvas that shows only while they run, with the
  field's fade as a CSS mask, so the lines never soften or sharpen at a hand-off. A moving line is one device pixel
  wide, as much brighter as the line it stands for is wider, because a wider stroke takes the slow path where the
  browser draws without a GPU; lines that move draw in eight colour bands instead of sixteen. At the end of an enter
  the compositor cross-fades the motion canvas into the rest drawing.
- Every motion runs once on a scratch canvas in the worker after its first field rests, so the first real frame does
  not run cold.
- The light layer animates `transform` and `opacity` only.
- Under reduced motion the field is a still that fades in and out over `--duration-200`: no enter, ring, streaks or
  bend.

## Route line

New session's [route line](screens.md#new-session) (`web/src/components/launch/route-line.tsx`,
`web/src/route-line.css`) moves like one of the stream field's lines.

| Moment | Motion |
| --- | --- |
| Arrives | When the page opens, the line draws from its leading end over `--duration-route-draw` (620ms) on `--ease-linear`. Each stop pops in (`--animate-pop-in`) as the line reaches it, at i / n of the draw, and its station's label and lines play the [entrance](#new-content) from `--stagger-rise` after the stop, `--stagger-row` apart |
| Pointer | While a mouse pointer moves over the stations, the line bows toward it by the stream field's bend (at most 6px, within 104px), redrawn at most once a frame and not at all while the pointer is out of reach. The drawing's place is read once per visit, and again after a scroll, a resize or a pause in the pointer's movement (the stations can move under a still pointer); its box is contained, so a redraw lays out the drawing alone, never the page. When the pointer leaves, it glides flat over `--duration-glide` on `--ease-glide`. Not on touch |
| A change | Once a press or key has reached the stations, the stop of the station whose value changed scales to `--scale-route-stop` (1.75) and back over `--duration-300` on `--ease-standard`, its ring turning `--accent-mark` at the peak. Once per change; saved choices loading before that, and a typed branch name or limit, pop nothing |
| Arrives | Its brighter last stretch fades in (`--animate-fade-in`) as the draw reaches it, at 0.8 of the draw |
| Launch | When the [hand-off](#launch-hand-off) starts, a 1.5px light runs the line from its start into the box under Launch over `--duration-300` on `--ease-in-out`. It never delays the launch |

- At rest the line does no work: no timer, no frame callback, no running animation. It listens only for the pointer
  over the stations, and a `ResizeObserver` redraws it when its size changes.
- Under reduced motion the line and its stops are simply there.

## Checkpoints

The [checkpoints of a start](chat.md#a-start) (`web/src/launch-track.css`).

| Moment | Motion |
| --- | --- |
| Arrive | On New session the heading fades out over `--duration-200` on `--ease-standard` as they fade in (`--animate-fade-in`) |
| Under way | A streak a third of the way long crosses the way to the next stop, `--animate-progress-sweep` |
| Passed | The way fills from its start over `--duration-300` on `--ease-glide`, the stop takes its fill over `--duration-200`, and its check pops in (`--animate-pop-in`) |
| Handed over | They drop away with the heading's place ([launch hand-off](#launch-hand-off)) |

- Under reduced motion there is no streak, fade or pop: each state is simply there.

## Launch hand-off

A launch from New session hands the page over to the session it started (`web/src/components/launch/launch-leave.ts`).
Nothing moves until the server has accepted the launch and the session is on screen under the page: a chat once its
box and its first message or overview show, so no loading skeleton shows mid-move, and a terminal once its rows do.
An Enhanced session is not opened before its agent has taken the task (`conversation-begun.ts`): New session waits with
its [checkpoints](chat.md#a-start), so there is one wait, in one place, and the words always land on the message. Until
the session is on screen the page holds still, on top and inert, and a plain layer
over it takes the clicks that would reach the hidden session. A refused launch never starts the hand-off, so the page
keeps its words and shows the server's reason. After 1.2s a chat whose box shows takes over without waiting for its
first message, and any other session that has not shown gets the page's fade.

The page then shows only over the session's chat card. The rest of the session is there at once, with its
[entrance](#session-entrance), except the card's rise, which the hand-off takes the place of.

| Part | Enhanced | Standard |
| --- | --- | --- |
| Heading, or the checkpoints | Drops 12px and fades over `--duration-100` on `--ease-exit` | The same |
| Options and notes | Drop 8px and fade over `--duration-220` on `--ease-exit`, and their panel fades with them | Drop and fade the same |
| Box | The session's own box travels from the page's box to its dock, centre to centre, by `glideFrom` (`web/src/lib/flip.ts`) over `--duration-launch-travel` (540ms) on `--ease-standard`; its contents fade in from 150ms over `--duration-200` | The page's box folds flat (`scale: 1 0.03`) and fades over `--duration-300` on `--ease-exit` |
| Field | [Surges](#stream-field) | [Combs](#stream-field) onto the terminal's rows, measured from the terminal |
| Task | A copy rises from the box once the heading has gone, from 100ms over `--duration-launch-rise` (420ms) on `--ease-glide`, onto the first message's own words, wrapped as they are, which show as it lands | The copy rises to the terminal's prompt line; 30% into its flight it dips to 0.3 and takes the terminal's typeface in one step, then fades as it lands |
| Conversation | Fades in from 150ms over `--duration-200`, after the heading has gone, so their words never overlap | None |
| Page | Sits under the session, showing through the card's fill, and goes at `--duration-launch-handoff` (560ms) | Sits over the session, its fill fading from 200ms over `--duration-200`, and goes at `--duration-field-comb` (620ms) |

- Esc, or going anywhere else, New session included, ends it at once: what moves lands and the page goes.
- Focus goes to the session's heading, as when the page closes; the leaving page holds none.
- Every listener, timer and frame callback ends with it, and the page's field stops with the page.
- The page renders once as it starts; each step after writes to the page element and the field alone.
- Where the field cannot draw (no worker that draws on a handed-over canvas) the page closes at once.
- Under reduced motion, and for a Background session, the page fades over `--duration-200` once the session shows.

## Numbers

- A number that changes on screen rolls: each digit is a column that slides with `transform` over `--duration-500` on
  `--ease-glide`, and every other character holds still. Stats, `+a -d` and token totals roll.
- A number shows its value at once on first render. It does not roll in.
- A value that changes on a timer never rolls or glides: clocks, countdowns, elapsed and live durations are plain
  text. Each clock renders in its own small component, so a tick re-renders only that text. A new clock reads a
  one-second ticker the page's clocks share rather than starting its own timer, as `useCountdown` and
  `useSecondsUntil` in `web/src/lib/hooks.ts` do.
- The Needs you count pops when it changes: `animate-count-pop` from `--scale-count` (1.15) over 200ms on `--ease-pop`,
  in a fixed-width box. Every other count changes at once.
- A grid of cells that recolours, such as the context window, turns each cell `--stagger-cell` (2ms) after the one
  before, on `--ease-glide`. It moves when a new report arrives or the pointer singles out a category, never on open.
- A progress fill glides to its value over `--duration-glide`, by `transform`. A caller that sets a value every frame turns the
  transition off, or each value restarts the glide and the fill lags near empty.
- Charts draw at once: bars, lines and slices do not animate.

## Confirmations

| Pattern | Values | Used on |
| --- | --- | --- |
| Landed | `animate-pop-in`: fade and scale from 0.5 over 250ms on `--ease-pop` | The check on a file chip or attachment that finished |
| Refused | `animate-shake`: 3px each way over 360ms on `--ease-in-out`, once | A file row that failed |
| Brought here | `flash` (`web/src/lib/motion.ts`): `--selection` over the whole item for 1600ms, at full strength for the first 40% while the eye arrives, then fading on `--ease-standard` | The note a jump lands on in Details and in Memory, the bubble of a message in Chat |
| Drop here | `animate-bob`: 3px up and back over 450ms, alternating | The arrow in a drop zone while a file is dragged over it |

Landed, refused and brought here play once; bob runs only while the drag is over the zone.

## Loading

| Pattern | Values | Use |
| --- | --- | --- |
| Skeleton | Shaped like the result from the pieces in [surfaces.md](surfaces.md#loading), about ten rows at most; a band sweeps across (`animate-skeleton-sweep`, 1600ms, linear); shows only after 200ms (`useDelayed`); fades out over `--duration-360` when content lands | A page or panel loading |
| Spinner | A quarter arc turning every 900ms (`animate-spin`) over a track at `--opacity-track` (0.2) | A busy button or row, a short wait |
| Indeterminate progress | A third-width fill crossing its track (`animate-progress-sweep`, 1400ms, `--ease-in-out`) | Work with no known progress |
| Live shimmer | A light band crosses muted text once per `--duration-pulse` (1600ms), linear, then rests | What an agent is doing right now; a loading label; a running Trace bar |
| First-load mark | The Cloudfield mark fades in over 200ms after a 300ms delay, then holds still | The dashboard starting |

The live shimmer moves only `transform`. Its band is a bright copy of the text (an `::after` filled from `data-text`)
masked to 60px; the band slides right while the copy slides left by as much, so the glyphs hold still. Its host sets
`overflow: clip`, so the moving band never widens a scroller. `Shimmer` in `web/src/components/ui/shimmer.tsx` builds
it.

- Do not shimmer with `background-position` or a gradient over the text: it repaints every frame.

## Thinking

- While the agent thinks, the thinking indicator shows the 16px Working mark, its tiles sliding
  ([status-marks.md](status-marks.md#motion)), followed by the current step's word with the live shimmer.
- A new word arrives as a [content swap](#content-swap).
- The mark rests on its still frame and the shimmer stops the moment the agent answers or the turn ends.
- Do not show thinking with dots, a spinner, rays or a pulse.

## Live loops

Something is honestly live when it changes because the world changed: an agent working, a stream arriving, a clock
ticking, a countdown running, a message travelling, a person holding control. Only these may loop.

- Status marks: the Working, Starting and Needs you marks move wherever they show
  ([status-identity.md](status-identity.md#live-states)); each moving part is a small layer that animates
  `transform`, and Working's tiles `opacity` too ([status-marks.md](status-marks.md#motion)). Every Working mark on a
  page steps at the same moment. A state is never a glowing, pulsing or haloed dot
  ([foundations.md](foundations.md#no-glowing-dots)).
- Live message arrows on Home last `--duration-mail-live` (4500ms), under WCAG 2.2.2's five seconds: they fade in, hold
  and fade out, a dot runs the arc once over 500ms and a ring grows at the head once. Each arrow is its own HTML box.
  The dot and ring are chart marks of a message, not status ([surfaces.md](surfaces.md#lanes)).
- A loop that shows nothing live plays a few times and rests on its last frame: a preview plays once, an illustration
  two or three times, a cursor in a picture blinks six times.
- An endless loop whose section is scrolled out of view is paused.
- A value on a timer updates in place. Never start a glide on each tick (a lane bar, a Trace bar, the now
  line); glide only on a person's action, such as a zoom.

## Workbench

How panels are placed, split and folded: [workbench.md](workbench.md). This is how they move. Every glide below
moves a panel's position and size over `--duration-glide` (300ms) on `--ease-glide`.

| Change | Motion |
| --- | --- |
| Open a panel | It grows from the edge it opens on (the right edge for a new column, the bottom for a panel stacked under another) while the others glide to make room; its content shows from the first frame, clipped by the growing card |
| Close a panel | It fades out over `--duration-200` while the rest glide into its room |
| Move, layout preset, Expand, Back to layout | Every panel glides to its new rectangle |
| Lift a panel to drag it | Scales to `--scale-lift` (0.985) over `--duration-200` on `--ease-enter`, at `--opacity-muted` |
| Drag over panels | The other panels show a dashed outline that fades in (`animate-fade-in`); the half under the pointer fills and slides between halves over `--duration-hover` on `--ease-glide`; a chip by the pointer names the result |
| Ask for a panel that is already open | A 1.5px `--accent-mark` ring shows around its card for `--duration-900`, then fades over 300ms on `--ease-hover` |
| Show the chat over an expanded panel | It slides 16px in from the left and fades in over `--duration-250` on `--ease-enter` |
| Resize | No transition |

- Panels glide only while a layout change plays. A layout restored on load or by a session switch, a resize drag
  and a window resize put panels in place at once.
- A resize drag writes sizes straight to CSS custom properties on each pointer move: no transition and no React
  render until the pointer is released, which commits once.
- A window resize re-lays the panels at once and commits to React state after 120ms without change.
- A terminal or a browser page is sized once, when a glide ends, never on every frame: refitting a terminal is costly.
- The drag chip follows the pointer with no transition. Escape cancels the drag and the panel settles back.
- The sidebar's collapse glides its width over `--duration-glide`; dragging its edge does not glide.

## Control bar

The bar that holds **Take control**, **Request control** and **Release** shows who steers a session's terminal or
browser ([screens.md](screens.md#terminal); the verbs are in the [glossary](wording.md#glossary)). It names the controller by identity: a person's avatar in their colour ring, or
the agent in `--state-working` ([status-identity.md](status-identity.md#presence)). Its light sits behind its text and
controls: a tint of the light at `--tone-soft` under the control button, fading to `--tone-wash` at the bar's left end.
It takes no pointer events and never changes layout. It is never a grid of dots.

- The light is `--control-light` (sky) while this tab holds live, acknowledged control. A lost takeover or an occupied
  hold turns it `--state-failed`.
- Gaining control pours the light leftward from the bar's right end, under the control button, over 720ms,
  decelerating; a release drains it back to the right the same way. A lost takeover turns it red over 540ms and
  drains it over 1440ms. Settled, it holds still; the bar's text is `--text`.
- A request for control fills the holder's disabled **Release** diagonally in red over its first 3 seconds, and the
  requester's **Cancel** the same way in `--accent-mark` with `--on-accent` text. The fill decelerates while the
  countdown stays linear. The control button is always `secondary`.

## Launch splash

The desktop app opens on the launch splash: the Cloudfield logo draws itself over the field the status marks come
from. It plays on `#181825` in every theme. Its keyframes are scoped to `launch-splash` in `web/src/index.css`;
`web/src/components/launch-splash-opening.tsx` inlines `web/public/cloudfield-logo-small.svg` at build time and splits
it into the parts that move, so a new logo file changes the splash with no code edit (a file it cannot split shows as
a plain image). The lockup is `clamp(260px, 38vw, 520px)` wide, 3vh above centre.

| From first paint | What happens |
| --- | --- |
| 30ms, then every 30ms | An outer-ring dash of the c draws in over 120ms |
| 170ms, then every 30ms | An inner-ring dash draws in over 120ms |
| 420ms | The c's centre dot appears |
| 450ms, then every 40ms | A letter rises 26 units over 150ms; its lines draw over 200ms, 24ms apart |
| 820ms | The field wakes outward from the c's centre over 620ms |

- The field is one stroke per 12px lattice point, turned along four drifting vortices, coloured from mauve `#cba6f7`
  at the top left through `#b4befe`, `#89b4fa`, `#74c7ec` and `#89dceb` to teal `#94e2d5` at the bottom right. Past
  15,000 strokes the lattice widens. Until it wakes, every stroke is a flat dash at 2/6 opacity, drawn once; the frame
  loop starts at the wake. Awake it runs at 0.85 opacity, and within 95px of the lockup strokes shorten by up to half
  and dim to 0.46, so the name stays the brightest thing on screen.
- Leaving, whatever is not drawn yet appears at once, and the lockup fades over the first 140ms of a 260ms fade, so it
  never shows over the top bar's mark.
- Over the sign-in screen it lands instead: the lockup glides onto the screen's logo (the same file, 200px wide) by
  `transform` over 520ms on `--ease-standard` while the field and its sky fade over 360ms. The headline, the line
  under it and the action then rise 8px and fade in (`signin-rise`, 260ms on `--ease-enter`), 75ms apart.
- Reduced motion skips it. If the preference turns on while it shows, the lockup stops and the field holds its last
  frame.

## What may animate

- A loop animates only `transform` and `opacity`, which Chromium runs on the compositor, off the main thread.
  `web/src/design-system.test.ts` fails when a looping keyframe in `index.css` or `motion.css` animates anything else.
  The rule covers `::before` and `::after` loops too.
- In a loop, never animate `background-position`, a gradient, `filter`, `box-shadow`, `stroke-dashoffset`, a tweened
  custom property, or `scale`, `translate` or `rotate` on a shape or group inside an SVG. Each repaints on the main
  thread every frame.
- To move or spin an SVG drawing, animate the outer `<svg>` element as a box, or an HTML wrapper around it; never a
  shape or group inside it. A status mark splits into one small `<svg>` layer per moving part for this reason.
- Give a looping layer one animation, with every property it changes in one keyframes rule. React listens for
  animation events, so each running animation wakes the main thread for a style pass at its iterations; two
  animations on a layer, or a short loop, multiply that. A loop that many elements run together starts them all at
  the timeline's origin (`startTime = 0`), so their iterations land in the same frame.
- Clip a looping layer to its own small box (`overflow: clip`, with a clip margin where strokes reach the edge). The
  compositor treats an unclipped moving layer as overlapping everything painted after it, so each later row, card or
  panel needs a layer of its own, and every repaint on the page, a keystroke or a scrolled list, costs more.
- A one-shot change may animate layout (a fold's height, a workbench panel's rectangle, the sidebar's width) because
  it ends.
- Script repaints a canvas only for a one-shot or while the pointer moves, as the [stream field](#stream-field) does;
  never on a timer. Never animate layout in a loop, during a drag, on a timer, or inside a virtual list.
- A blur runs only in a one-shot swap of a small block. Surfaces never use a backdrop blur.

## Idle budget

A page at rest does next to nothing. With motion on, it stays under 60ms of main-thread work a second and at 0 layouts
a second. With reduced motion it is close to 0ms. An honestly live element may add to that: a ticking clock costs one
layout a second; forty moving status marks on one page cost 10 to 20ms of main-thread work and about two style passes a
second, with no layouts, measured as [Measuring](#measuring) says; a shimmer costs composited frames. Nothing else may
run.

| Idle cost | Fix |
| --- | --- |
| A shimmer or skeleton sweep on `background-position` | A band that moves with `transform` |
| Every clock re-rendering its parent several times a second | One shared one-second ticker; the clock text in its own small component |
| A long list re-rendering every row on the half-minute tick | Each row reads only the text it shows from the clock (`useClockText`), and re-renders when that text changes |
| An animation on a shape inside an SVG | Animate the outer `<svg>` or an HTML wrapper |
| A decorative loop that never ends | Play it a few times, then rest |
| A glide restarted on every data tick | Glide only on a person's action |
| Loops in a section scrolled out of view | Pause them |
| An auto-advancing demo or preview | Stop it under reduced motion; keep click to step |

## Reduced motion

Under `prefers-reduced-motion: reduce` every animation and transition stops and the final state shows at once. Holds
and timers keep their length: a tooltip still waits 250ms, Copied still holds 1.4s, a skeleton still waits 200ms.

| Pattern | Becomes |
| --- | --- |
| Hover, press | The hover or pressed look at once; no scale |
| Glide | The indicator jumps |
| Fold | Opens and shuts at once |
| Overlays, sheets, toasts | Appear and leave at once |
| Content swap | The new copy at once |
| Entrance, stagger, reorder | Rows appear in place |
| Number roll, count pop | The final value at once |
| Landed, refused, drop here | The check, the failed row and the arrow show still |
| Brought here | The fill shows still and goes when its time ends |
| Live shimmer | Plain muted text |
| Skeleton | A flat fill |
| Spinner | A still arc |
| Indeterminate progress | The fill covers its track at `--opacity-muted` |
| Thinking | The Working mark's still frame beside the plain word |
| Status marks | The resting drawing; Working shows its still frame |
| Workbench | Panels take their new place at once; a lifted panel shows its lifted look at once |
| Message arrow | The arrow and tint show still, with no dot or ring, and go when their time ends |
| Terminal control bar | The light changes at once; fills become still marks with a countdown |
| Launch splash | Skipped |
| Session entrance | The tab and toolbar items brighten in place; the card and rows hold still |
| Stream field | A still that fades in and out over 200ms; no enter, ring, streaks or bend |
| Route line | Line and stops still; no draw, bow, pop or light |
| Launch hand-off | New session fades over 200ms once the session shows; nothing travels |

- On a utility, add `motion-reduce:animate-none`. A state variant such as `data-[state=open]:animate-...` outranks it,
  so put `motion-safe:` in front of a state-driven animation instead.
- In CSS, put an `@media (prefers-reduced-motion: reduce)` block beside the keyframes it stops.
- In a script, ask `prefersReducedMotion()` or `useReducedMotion()` from `web/src/lib/hooks.ts`. `playEntrance` already
  plays nothing.

## CSS or script

1. A CSS transition for anything that can reverse halfway: hover, press, a glide, a fold, a workbench rectangle. A
   transition starts again from where it is.
2. A CSS animation (an `animate-*` utility) for a one-shot entrance or a live loop.
3. The Web Animations API, through `play()` and `playEntrance()` in `web/src/lib/motion.ts`, when a script must set
   the timing: a position in a burst, a reorder from a measured place. Both read the tokens through `time()` and
   `easing()`.

- There is no spring and no animation library: CSS and the Web Animations API cover every pattern on this page.
- Use the `duration-<role>` utilities ([tokens.md](tokens.md#duration)); a later `transition-*` class cannot reset
  them.
- Never write a literal time or curve in code. Add a token first ([tokens.md](tokens.md#adding-a-token)).

## Measuring

Measure in Chromium, the engine of the desktop app, at 1440 by 900 in dark mode:

1. Load the page and let it settle for 6 seconds.
2. Over the DevTools Protocol, send `Performance.enable`, then read `Performance.getMetrics` twice, 4 seconds apart.
3. Busy ms a second is the `TaskDuration` difference times 1000, divided by 4. Layouts a second is the `LayoutCount`
   difference divided by 4; style recalcs a second the same for `RecalcStyleCount`.
4. Reload with reduced motion emulated (Playwright's `page.emulateMedia({ reducedMotion: 'reduce' })`) and measure
   again.
5. Run `document.getAnimations()` in the console. Each animation still running must be a `transform` or `opacity`
   loop on something live.

- A loaded machine can read two to three times higher on one run. Repeat a high reading before acting on it; layout
  counts do not drift with load.
- For a drag, record React commits in the Profiler: none during the drag, one on release.
- Check the budget at 1180, 1440 and 1920px wide, and on a screen with forty live status marks.
