# Status and identity

This page says how the dashboard shows what a session is doing and who or what stands behind it: people, workspaces
and agents. A member is a person with an account on the server. Colour values are in
[tokens.md](tokens.md#session-states); when to use each colour is in [foundations.md](foundations.md#state-colours).

## Session states

A session shows one state at a time: a word, a colour and a status mark. `web/src/lib/status.ts` holds the only
mapping from a state to its word (`stateLabel`), colour (`stateTone`) and mark; the sidebar, Home, the session
toolbar, lists, the activity feed and the palette all read it. The server derives the state (`state` on the wire),
and the dashboard never infers one from a reason string. The mark and the word say what happened; marks are named and
drawn in [status-marks.md](status-marks.md#the-twelve-marks).

| Word | Colour | Mark | Group | Shown when |
| --- | --- | --- | --- | --- |
| Working | `--state-working` | Sliding tiles | Working | A turn is in progress (`working`), or the session is queued or provisioning; its reason line then says Queued or Starting. |
| Starting | `--state-working` | Start line | Working | The session is open but its sandbox or agent has not started yet (`cause` `sandbox-start` or `agent-start`). |
| Running | `--icon-faint` | Sliding tiles, still | Working | The server sent `running`, or a state this dashboard does not know. Never read as Working. |
| Needs you | `--state-needs-you` | Question mark | Needs you | `needs-you`: a question, permission request or blocker waits on a person. |
| Waiting for agents | `--text-muted` | Hourglass | Working | `waiting-agents`: live subsessions, or background subagents or workflows the agent holds. |
| Waiting for CI | `--text-muted` | Hourglass | Working | `waiting-ci`: the agent reported it waits for CI. |
| Waiting for process | `--text-muted` | Hourglass | Working | `waiting-tools`: a background task the agent holds, such as a monitor. |
| Waiting for *name* | `--text-muted` | Hourglass | Working | A request in the session waits on another member; Waiting when no name is known. |
| Possibly stalled | `--text-muted` | Fading pulse | Working | `stalled`: the stall check found no progress, though the turn may still be running. |
| Stale wait | `--text-muted` | Fading pulse | Working | `waiting` with `cause` `wait-expired`: a reported wait went stale. |
| Turn ended | `--text-muted` | Reply arrow | Turn ended; on the board, Finished → Turn ended | `waiting`: the turn ended with nothing pending. Asks nothing. |
| Answered | `--text-muted` | Reply arrow | Turn ended; on the board, Finished → Turn ended | `answered`: the agent replied with nothing pending, or a member answered **Not yet**. |
| Disconnected | `--text-muted` | Zz | Working | `disconnected`: the agent's process ended while the session is open. |
| Agent not running | `--text-muted` | Zz | Working | A Standard session whose terminal runs a login shell instead of the agent, or whose sandbox did not start. |
| Paused | `--state-paused` | Pause bars | Working | A member paused the live session. |
| Finished: review | `--accent-text` | Finish line | Finished: review | The agent reported success and its owner has not marked it complete: `finished`. |
| Completed | `--state-done` | Check in a ring | Finished | `completed`. |
| Finished: reported to its parent | `--icon-faint` | Check in a ring | Finished | An attached subsession reported success to its parent agent; it is for the parent only. |
| Merged | `--state-done` | Joining streams | Finished | `merged`. |
| Closing | `--text-muted` | Finish line | Finished | The close is saving the session's work and removing its sandbox. |
| Closed | `--text-muted` | Finish line | Finished | `abandoned`: closed without merging. |
| Failed | `--state-failed` | Cross | Finished | `failed`. |
| Interrupted | `--state-failed` | Cross | Finished | `interrupted`: it ended before it finished, for example on a server restart. |

- The Group column is where a session lists when nothing waits on you; the [Needs you rule](#needs-you-rule) moves it
  to Needs you. Groups: [layout.md](layout.md#session-groups) and [screens.md](screens.md#home).
- Text and marks use the state's text utility (`text-state-working`, `text-accent`, `text-muted`); a badge's fill is
  its soft tint at `--tone-soft` (`bg-state-working-soft`, `bg-accent-soft`), or `bg-chrome` for a state in
  `--text-muted` or `--icon-faint`.
- A wait Cloudfield cannot read right now (`wait.kind` `source_unknown`) keeps its word and mark in `--text-muted`; its
  detail line says what it waits on and since when. A wait that broke (`system_fault`) turns the mark `--state-failed`
  and its detail line starts "Wait fault:".
- The session toolbar may name a sandbox or conversation fault in place of the word (`headerStateName`: "No
  sandbox", "Waiting for room", "Conversation not restored").
- While the agent works, the session toolbar and Details' Status row say Working alone. The step it runs ("Running
  npm test") shows in the thread's live row, and on surfaces away from the session, never beside the session's own
  badge. Every other reason stays: why the session needs you, failed, waits or stalled.
- No state is told by colour alone. Its mark and its word say it, in text or in the accessible name. A row's
  accessible name starts with the state word.
- Do not: add a state, a word, a colour or a mark in one surface. Follow [Adding a state](#adding-a-state).

### Whose move

The colour says whose move it is; pick a state's colour from this table.

| Whose move | Colour | States |
| --- | --- | --- |
| The agent's: it works now | `--state-working` (mauve) | Working, Starting |
| A person's: something waits on them | `--state-needs-you` (peach) | Needs you |
| Nobody's: it waits on something else, or its turn is over | `--text-muted` | The waits, Possibly stalled, Stale wait, Turn ended, Answered, Disconnected, Agent not running, Closing, Closed |
| A person paused it | `--state-paused` (grey) | Paused |
| Its owner's review, which asks nothing | `--accent-text` (sky) | Finished: review |
| It ended well | `--state-done` (green) | Completed, Merged |
| It broke | `--state-failed` (red) | Failed, Interrupted |
| Not for this view to judge | `--icon-faint` | Running, Finished: reported to its parent |

Warning yellow is never a session state's colour. A rate limit or a limit reached is a reason under the state (a wait,
in `--text-muted`), with a warning tag where it matters ([foundations.md](foundations.md#warning)). Finished: review
asks nothing, so it is sky, never peach, and never adds to a Needs you count.

### Needs you rule

A session lists under Needs you, for one member, when something in it waits on that member. Its word, colour and mark
stay its own state's. Something waits on a member when:

- a permission request, question, sudo request or form waits on them: the member in control, else the owner;
- the session or a teammate asked them a question, or a message to the agent waits for their review;
- they own it and it is Disconnected or Agent not running, its conversation was not restored, it is blocked, its
  turn stopped and a reply would let it go on, or its model provider refused several turns in a row;
- they own it and it failed or was interrupted and nobody has opened it yet, its diff is not current, or it ended with
  a checkout kept.

A message that mentions you waits on you too, until you have seen it, as an item of its own: its session keeps its state
and its group.

The Needs you count is the number of such items for you ([Needs you count](#needs-you-count)). The owner filter never
hides them.

### Actions by state

A card, a phone row and a palette result offer one action, picked here; a sidebar row offers it on hover when it is
Answer or Resume, beside Open to the side ([layout.md](layout.md#session-rows)).

| What waits, or the state | Action |
| --- | --- |
| A permission request, question or sudo request | Answer; in a Standard session, Open terminal |
| A question to you from the session or a teammate | Answer |
| A message to the agent waiting for your review | Review message |
| A turn that stopped where a reply lets it go on | Reply |
| Disconnected, or a conversation not restored | Open chat; in a Standard session, Open terminal |
| Blocked | Open terminal |
| Failed, not opened by its owner | Review |
| Any other Needs you item (the model provider keeps refusing, diff not current, checkout kept, ended before it finished) | Open |
| Not in Needs you, and the session can resume (paused, failed, interrupted, sandbox freed) | Resume, or Retry when its start failed or waits for room |
| Finished: review | Review |
| Every other state | Open |

### State sentence

A mark or badge with no reason line beside it carries the state's sentence in its tooltip or hover card. `stateTitle`
builds it: the word and since when, then the reason after a colon, then what happens next where that is a fact or a
request of you, then "Why:" and the cause while the session is live. For example: "Waiting for 2 subsessions since 3
minutes ago. Mail from its agents can wake it. Why: its subsessions are live."

### Adding a state

A new state goes through every step here in one pull request; a missing step leaves one surface out of step.

1. **The wire.** The server sends it, as a `state` value or a `cause` under an existing state. The dashboard never
   derives a state from a reason string.
2. **The word**, one to three words in sentence case, in `stateLabel`; a new term also goes in the
   [glossary](wording.md#glossary).
3. **The colour**, from [Whose move](#whose-move), in `stateTone`.
4. **The mark.** A state that shares a meaning shares its mark (every wait takes the Hourglass). A new meaning needs a
   new mark: [status-marks.md](status-marks.md#adding-a-mark).
5. **The group**: Working while work is pending, Finished when the session or its turn ends (`groupOf`), though the
   sidebar lists an ended turn under Turn ended; Needs you only through the [Needs you rule](#needs-you-rule).
6. **Live or still.** Only a state in which the agent works now moves ([Live states](#live-states)).
7. **Unread or receding** ([Unread](#unread)), and its **action** ([Actions by state](#actions-by-state)).
8. **The sentence**: what `stateTitle` says for it ([State sentence](#state-sentence)).
9. **The rows** of this page's tables, and the tests beside `status.ts` that cover every state.

## Live states

Working, Starting and Needs you are live, and their marks move: Working's tiles slide, Starting's arrow nudges off its
start line, Needs you's question mark nods. Every other mark is still, Running's included.

- A live mark moves wherever it shows: rows, cards, badges, the session toolbar, the palette.
- A mark in a record of what happened (an Activity entry, a past step in Chat) is still, whatever its state.
- Something shown in the working colour that is not work going on now, such as an open pull request, a watch that
  watches or **Open session** on a Linear issue, takes the Sliding tiles still (`still`).
- Motion, timing and cost: [status-marks.md](status-marks.md#motion). Under reduced motion every mark rests.

## State badge

A state badge is a pill holding the status mark and the word.

| Part | Value |
| --- | --- |
| Height | 18px (`h-4.5`) |
| Shape | `rounded-full` |
| Padding | 6px before the mark, 8px after the word |
| Gap | 5px |
| Mark | 12px box (`size-3`), 3px above and below |
| Word | `text-ui-xs` (11px) at weight 500 on its own 16px line, one line |
| Colour | Mark and word in the state colour, on the state's soft fill |

There is one size. The badge has no hover, pressed or focus look: it is never a button. Put the action beside it.

- One badge per item.
- The word is the state's word. In a Needs you list it names what is asked instead: Permission, Question, Reply.
- Do not repeat the group. A Working card under the Working column shows no badge; a Paused card under Working
  does.
- In a row the badge keeps its width and the title truncates first. In a column narrower than the badge, the badge
  takes the column's width and its word ends in an ellipsis; the mark stays.
- When the session toolbar or the Assistant's header drops words to fit, the badge drops its word too and closes to an
  18px circle round the mark (`folded`); the word stays in its accessible name.

| Surface | Shows |
| --- | --- |
| Sidebar row | The mark only, in a 14px box at the row's start ([layout.md](layout.md#session-rows)) |
| Session toolbar | The badge after the title ([layout.md](layout.md#toolbar)) |
| Home board card | The badge in the card's footer, when it adds to the column |
| Home list row | The mark at the start, the badge on the second line, when it adds to the group |
| Lanes | The mark on the row; the badge in the session's preview |
| Hover card, Details, subsession rows, Needs you cards | The badge |

### Needs you count

The number of things waiting on you, on the **Needs you** tab, on the Needs you group in the sidebar and on each
workspace in the switcher and its menu. The tab and the group count mentions and sign-in merges with the sessions; a
workspace's number counts only its sessions.

- Above zero it is a [count](controls.md#counts-and-tags) in `text-state-needs-you` on `bg-state-needs-you-soft`
  (`CountBadge` `tone="needs-you"`): on the Needs you tab, a board column head and each workspace in the switcher. In a
  sidebar group head it is the plain number in `text-state-needs-you`, as the other groups' numbers are plain. It is
  never a filled peach pill. At zero it is not drawn.
- It plays `animate-count-pop` when it rises ([motion.md](motion.md#numbers)).

## Other objects

A schedule, a watch, a check or a template is not a session, so it never takes a state badge or a session state's
word. It shows its own state with words, a [tag](controls.md#counts-and-tags) and, for work that runs or failed, the
matching status mark.

| The object | Shows |
| --- | --- |
| On, as planned (a schedule that is on, a watch that watches) | Its [switch](forms.md#switches) on and its next time ("Daily at 03:00 / in 16h 20m"); no tag |
| Off, turned off by a person | Its switch off; its time line reads "Paused" in `text-muted` |
| Running now (a check, a launch) | The Working mark and its word in `text-muted` |
| Its last run failed | A failed tag: the Cross and the words ("Last launch failed") in `text-state-failed` on `bg-state-failed-soft` |
| Done (a check that passed) | The Check in a ring in `--state-done` and its word |

## Status marks

A status mark is a small drawing that names a session's state. Status is never a glowing, pulsing or haloed dot
([foundations.md](foundations.md#no-glowing-dots)); the marks are what replaces the dot.

The motif comes from the launch splash, which draws Cloudfield's field: one short stroke at each point of a 12px
lattice, each turned along four slowly drifting vortices, in hues from mauve to teal. A mark is a tiny piece of such a
field.

- A mark is a few short strokes with round caps, in the state's colour. No filled discs, no halos, no glow. Working's
  mark is the one drawn in filled tiles ([status-marks.md](status-marks.md#sliding-tiles)).
- Shape alone tells every mark from every other. Check the set in greyscale at 12px. States that share a meaning share
  a mark (the four waits share the Hourglass); their words tell them apart.
- A state has one mark everywhere: row, badge, card, lane, palette. One shared component draws them all
  ([components.md](components.md#status-and-identity)). Do not draw a state glyph of your own.
- Other status indicators (a check running or failed, a page that polls) use the same marks, never a dot: running work
  takes the Sliding tiles, a failure the Cross, a passed check or a reachable server the Check in a ring, a server the
  edge cannot see Zz, a queued step the Hourglass, a merged pull request the Joining streams.
- Something with no state of its own (a plain event, a step not started) shows no mark. In a row, grid or indent it
  keeps the mark's empty box, so columns and indents hold and its label is still read out. Where the box would stand
  alone, as in a button, there is no box and the words stay in sight. On a step rail it keeps the rail's 4px node.
- The mark is 12px in an 18px badge, 14px in a 30px row or a 26px button and 16px on the chat's live line, so it
  starts on a whole pixel. Sizes and strokes: [status-marks.md](status-marks.md#sizes). Never set a stroke width on a
  mark.
- A mark holds 3:1 against every surface it sits on, hover and selection fills included
  ([foundations.md](foundations.md#contrast)).
- Mark and word sit level, the mark centred on the word's capitals ([foundations.md](foundations.md#alignment),
  [status-marks.md](status-marks.md#vertical-alignment)).
- Beside its word the mark is `aria-hidden`. Alone it is `role="img"` with the state word as its label.

### Mark drawings

The twelve marks, their strokes, motion and sizes are on [status-marks.md](status-marks.md). Which state takes which
mark is in the [Session states](#session-states) table.

## Presence and unread

### Unread

Unread is never a dot. An unread title is weight 600 in `--text-unread` (the `--text` colour in the dark theme); a read
title is weight 400.

- A sidebar row recedes when it asks nothing new of you. That is: a paused session; a session that waits on agents, CI,
  a process or another member; another member's live session; and a finished one that a member has opened. Its title,
  workspace prefix and time take `--text-recede`, never opacity.
- Every other sidebar row is unread: it needs you, it is your own live session, its turn ended or was answered since
  you last opened it, or it finished and nobody has opened it. Its title takes `--text-unread` at weight 600.
- The open session's row is selected, so its title is `--text` at weight 500 ([foundations.md](foundations.md#surfaces))
  and never recedes; a row being dragged keeps the look it had.
- A row in the Finished group does not recede until a member opens its session; its accessible name says "Not
  opened yet" before the age. Once one member opens it, it recedes for everyone.
- A row that leads with a status mark shows unread by its title alone. A row with no status mark, such as an event or
  a notice, also shows an 8 by 2px stroke in `--accent-mark` with 1px rounded ends where a dot would be: centred in a
  16px leading gutter, or, when the row leads with an icon or tile, at its trailing end level with the title. The
  stroke is `role="img"`, labelled Unread.
- A control that holds something new (a menu with a new item, a panel button with a new answer, a tab whose page has
  new logs) shows the same stroke at its top-right corner, in `--accent-mark`, or in the colour of what waits: peach
  for an approval, red for failed logs. Its accessible name says what is new.

### Presence

Presence says who is on the server and who is on a session: online or away, viewing a session (it is open on their
screen), or in control (typing into it). It is drawn on the avatar's own ring, never as a dot.

| Presence | The avatar |
| --- | --- |
| Online | As it is: the 1.5px ring in the member's colour inside its edge. Nothing else. |
| Away | That ring cut into six strokes of 40 degrees with 20-degree gaps, in the member's colour; the picture in full colour. |
| Offline | No colour ring: a 1px `--seam` hairline keeps its edge. The picture turns greyscale at `--opacity-muted`. |
| In control | The usual ring plus a second 1.5px ring in the member's colour, 3px outside the avatar's edge. |

- Presence always exists in words too: on a member row ("Online", "Seen 2h ago"), in a tooltip ("You control / Bob
  Tran is viewing") or in the avatar's accessible name ("Alice Park, online").
- An avatar with initials and no picture shows offline by its hairline and its initials in `--text-muted`.
- Your own avatar on the account button shows this dashboard's connection: Live is online, Connecting and Reconnecting
  are away, Offline and Unreachable are offline. The connection word is in the button's tooltip and accessible name.
- A control line is the controller's avatar with its control ring, the name in `--text` and the verb in `--text-muted`:
  "Bob Tran controls", "You control". The agent in control shows its logo and its name with the verb; the working
  colour is for the agent's mark only, never for a person ([screens.md](screens.md#terminal)).

## Member avatars

`Avatar` (`avatar.tsx`). A person is always their avatar: a disc ringed with their member colour. Never a generic user
icon.

- The disc is `rounded-full`, filled with the colour of the surface it sits on, so the gap between ring and picture
  matches its surroundings. The ring is 1.5px inside the edge, in the member's colour.
- When the server has the member's GitHub profile picture (`picture` on the member, its version), it is cropped to a
  circle (`object-fit: cover`) and inset 2.5px from the edge (2px below 20px), so a sliver of the disc separates it
  from the ring. Every presence keeps that inset: the ring's 1.5px is border or padding in each state.
- Without a picture, while it loads, or when it fails to load or decode, the disc shows initials: the first letters of
  the first and last words of the name (split at spaces, `_` and `-`), upper case, in `text-avatar` (10/1, weight 500)
  and `--text`, `word-spacing: normal`. Below 20px it shows only the first. An empty name shows `?`. A failed picture
  never shows a broken image and is not asked for again until its version changes, the connection to the server comes
  back or another member signs in.
- Pictures come from the gateway (`GET /api/v1/member/{id}/picture`) through one cache in `web/src/lib/pictures.ts`:
  one read per member and version for the whole app, however many avatars show them, held as an object URL that is
  revoked when a new version or another signed-in member replaces it. A component never fetches a picture itself.
- Pass the member to `Avatar` (`member`), never a colour; it takes the ring colour and the picture from it.
- The avatar is `role="img"`, labelled with the name; the picture inside it has an empty `alt`.

| Size | Where |
| --- | --- |
| 14px | The owner on a session row, when it is not your session |
| 16px | Inline in a line: the owner filter, timelines, chart legends, activity meta |
| 20px | The people on a session in its toolbar; authors of comments and notes; palette rows; a person in a table cell |
| 22px | Your account button at the foot of the sidebar |
| 30px | The first column of a member table or list; the account menu |
| 40px | The picture on Profile; its initials are `text-prose` |

### Stacks

Several people on one thing (who is on a session, who edited a file) show as a stack.

- At most three avatars, overlapping by 4px. A fourth person turns the stack into two avatars and a count of the
  rest (`+2`).
- Whoever controls the session sits at the trailing end, whole and on top; else whoever controlled it last, if they
  are still on it. The others tuck behind it to the left, by name.
- Each avatar is cut from the one behind by a 2px ring in the colour of the surface under the stack.
- The stack's tooltip and accessible name say who controls and who is viewing.

## Member colour

Every member has one colour, so their avatar reads as theirs on every screen. The server draws it, so every device
shows the same one and colours stay apart across the team. A member may choose their own on Profile, and it is kept.
The colour is data, not a token: the server sends it and the dashboard applies it inline. Tell people apart by picture
and name, never by colour alone.

- **Which field.** `color` is readable on both themes. A server that draws a shade per theme also sends `color_dark`,
  the vivid one for the dark theme. The light theme shows `color`; the dark theme shows `color_dark`, else `color`.
- **One helper.** `memberColor` (`web/src/lib/member-name.ts`) picks it, as a CSS `light-dark()` colour that follows
  the theme without a re-render. A browser without `light-dark()` (Safari before 17.5) gets `color` on both themes. Every surface that draws a member colour takes it from there, or passes the member to
  `Avatar`; no component reads `color` or `color_dark` to draw.
- **As text.** The server draws colours to read as a ring, at 3:1. `memberInk` beside it mixes 55% of the colour into
  `--text`, which takes every colour the server draws to 4.5:1 on a `--tone-soft` wash of itself, in both themes; one a
  member chose can fall short. Words take the colour from there; only a mention does.
- **Chosen or drawn.** `color_chosen` marks a colour the member picked. Profile offers the choice
  ([screens.md](screens.md#members)); the server, never the dashboard, draws the automatic colours, and other members'
  colours that move arrive with `member.changed`.

### Where the colour shows

The member colour attributes; but for a mention's wash and tint, it never fills.

- The ring of the member's avatar, wherever a person shows: session rows, the session toolbar's stack, lanes grouped
  by owner, comments and notes, the member list, control of a terminal or browser.
- The swatch on Profile.
- A mention in a message: `@name` at 500 in the mentioned member's `memberInk`, on a `--tone-soft` wash of it
  (`MentionText`). Hovering it shows their current name when that has changed. On a sticky note the wash lies on
  `--canvas`, since the colour falls under 4.5:1 on the note's own fill.
- A person picked with `@` in a text box, drawn as the mention it becomes (`MentionTint`): the same colour and wash,
  painted over the box's own letters by a copy of the text. While the caret or a selection touches the name only the
  wash stays, in `--text`, so both show. The wash reaches 1px past the name as a shadow and the weight stays
  400, since anything that takes room would move the copy off the box's text.
- The MEMBER column of `cfd sessions` in a terminal with true colour.

Do not:

- Fill a surface, badge, button or bar with it, or colour a name with it, a mention aside. Names stay `--text`.
- Use it as a chart series. A chart split by member uses the series colours
  ([tokens.md](tokens.md#charts-agents-and-members)) and puts the member's avatar beside each swatch, since a member
  colour can sit next to a state colour.
- Put it where a state colour belongs. A lane bar, a mark or a badge always shows the state, whoever owns the session.
- Draw it as a stripe down a row's left edge ([foundations.md](foundations.md#no-left-edge-stripes)).
- Colour a text cursor or a pointer with it.

## Workspace icons

A workspace's icon is a rounded square beside its name: the GitHub picture of its repository's owner (the user or
organisation in the origin URL) when the server has it, else a letter tile.

- The square's corner is `--radius-chip` (5px) or 28% of its size, whichever is larger.
- A picture fills it (`object-fit: cover`), with a 1px inner edge at `--text` 12% so a dark or light picture keeps
  its outline.
- **Letter tile.** A local clone, another Git host, or an owner picture that did not load shows the workspace name's
  first letter, upper case, in the type step nearest 58% of the tile (`text-avatar` on the 18px tile) and weight 600,
  in `--accent-text` on `--accent-mark` at 16%.
- **All workspaces** uses the same tile with lucide `LayoutGrid` at 62% of it.
- Pass the workspace to `WorkspaceIcon` (`workspace`: its id, name and `icon`, the picture's version). The picture
  comes from `GET /api/v1/workspace/{id}/icon` through the same cache as member pictures
  ([Member avatars](#member-avatars)), and a new one arrives with `workspace.icon.changed`.
- Two workspaces with one owner share an icon. Their names tell them apart, so the icon never stands without the name;
  it is `aria-hidden`.

| Size | Where |
| --- | --- |
| 14px | Group headings under All workspaces |
| 16px | The crumb before a session's title; workspace results in the command palette, in its icon column |
| 18px | The workspace switcher and its menu; New session's workspace choice; Insights' By workspace |
| 24px | Lists of workspaces |
| 32px | Rows on the Workspaces page |

## Agent logos

Every agent is shown with its maker's real logo. Never an invented glyph, a letter tile, a pixel mark, or a generic
robot for an agent the dashboard knows.

| Agent | Mark | In colour |
| --- | --- | --- |
| Claude Code | Claude's mark | `--agent-claude` |
| Codex | OpenAI's mark | `--text`: OpenAI forbids recolouring |
| pi | pi's mark | `--agent-pi` |
| oh-my-pi | its mark | `--agent-omp` |
| OpenCode | its mark | `--text`: OpenCode forbids recolouring |
| GitHub Copilot CLI | GitHub's mark | `--text`: GitHub forbids recolouring |
| Cursor CLI | Cursor's mark | `--text` |
| Gemini CLI | Google's full-colour icon file, unchanged | As drawn |
| Antigravity CLI | Google's full-colour icon file, unchanged | As drawn |
| A custom agent | lucide `Wrench` | `--text-muted` |
| An agent this dashboard does not know | lucide `Bot` | `--text-muted` |

- **Colour or muted.** A logo is in colour where the agent itself is the subject: the Agents page, the agent picker,
  and the head of a card. In dense rows and meta lines it is muted: one colour, `--text-muted`. Muted, Gemini CLI and
  Antigravity CLI switch to their one-colour marks, since Google's files may not be altered.
- **Sizes.** 14px (`size-3.5`) by default; 13px (`size-3.25`) in a 30px row and in a 12px line.
- **Label.** Beside the agent's name the logo is `aria-hidden`; alone it is `role="img"` labelled with the name.
- **Where they live.** One-colour marks are paths in `web/src/components/icons.ts`; Google's files are in
  `web/public/agents/`. `AgentGlyph` (`web/src/components/ui/agent-glyph.tsx`) picks one by the agent's registry key.
- **Adding an agent.** Use the maker's own mark and follow their rules on recolouring. A tint, if allowed, equals no
  state, warning, accent or action colour. Judge it beside the status marks: teal sits near sky and lavender near mauve, and
  `web/src/design-system.test.ts` only rejects an exact match. Add its row here.

### Tool logos

A tool that launches templates, such as Sentry, is shown by its maker's logo only where the maker publishes the file
and asks for no permission first, or agreed in writing. Every other tool is lucide `Webhook` and its name.

| Tool | Shown as | Why |
| --- | --- | --- |
| Sentry | Its wordmark with glyph | It publishes the files; no terms of use found on 2026-12-31 |
| PagerDuty | Its wordmark, never under 80px wide | It publishes the files and sets that width |
| Datadog, Grafana | Name | Their terms ask for written permission first |
| Any other tool | "Another tool" | |

- **The maker's file, as it is.** No recolouring, cropping or redrawing. The white file is for dark themes, the black
  one for light: `web/public/tools/{provider}-light.svg` and `-dark.svg`. `docs/notices.md` lists where each is from.
- **The logo is the name.** It is `role="img"` labelled with the tool's name, with no name beside it.
- **Adding one.** Read the maker's rules, add the files and sizes to `tools`
  (`web/src/components/templates/tool-name.tsx`), and a row here and in `docs/notices.md`.

### The Assistant

The Cloudfield Assistant is not a coding agent. Its mark is lucide `Sparkles`, never an agent logo, and no agent takes
`Sparkles`. It sits in a 20px tile beside the Assistant's name, and alone in the empty state's 42px circle at the
head of a start; it is `text-muted`, never a state or accent colour.
