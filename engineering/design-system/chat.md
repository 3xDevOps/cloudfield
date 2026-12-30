# Chat

A session's chat is where a person reads what the agent did, answers what it asks and writes to it. This page draws
the composer, the thread, request and moment cards, and the dock between them. The chat sits in a card of the session's
workbench ([workbench.md](workbench.md)); general surfaces are on [surfaces.md](surfaces.md), and the components are
listed in [components.md](components.md#chat).

## The composer

The composer is where a person writes to an agent: in a session, on the New session page and in the Assistant. A
session's composer is three pieces that read as one: the shelf over the text box, the box, and the tray under it.
Around the box and the tray its shell draws `rounded-composer` (14px), `bg-soft` and a 1px `--seam` ring. The text
box, or the gate that stands in for it, sits flush on the shell's top and sides, so the shell reads as the tray's
drawer rather than a frame. Without a tray the shell draws nothing of its own.

1. Attachments: 30px chips (`rounded-control`, `bg-soft`, `--seam` ring): a 22px thumbnail or a file icon, the name in
   `text-ui-sm` `text-text` 500, the size in `text-muted`, the upload's mark, a 22px remove button. They wrap, 6px
   apart, above the text.
2. Text box: `bg-canvas`, `rounded-composer`, lit edge, a 1px `--text` ring at 10% and a soft drop
   ([tokens.md](tokens.md#component-values)); the ring rises to 20% while the text has focus. Padding 11px 10px 8px.
   The text is `text-prose`; the box grows with it from 44px to 180px (120px in the phone layout), then scrolls. The
   placeholder in `text-icon-faint` says what the box does now.
3. Tools row, 6px below, 30px controls 2px apart: Attach (+), Insert template, the mode pill (a shield and the mode's
   name); at the trailing end the model pill (agent logo, model, effort in `text-icon-faint`), the context ring with its
   percentage, Dictate, the send slot. The pills are ghost buttons that open popovers; the model popover has search, a
   check on the pick, and effort as a segmented control. The row is one line at every width: its words fold to their
   icons (Narrow, below) and nothing wraps.
4. Shelf: a `bg-soft` tab with a 1px `--seam` ring and 14px top corners, on the box's top edge, 32px tall (50px on a
   touch screen), drawn only while it holds something. It starts 20px in from the box's leading edge, clear of the box's
   corner, and runs to the trailing edge; it reaches the leading edge once its items need the room. It tucks 14px behind
   the box, so the box's corners sit on its fill. From its leading end: To-dos `n of m` with the current one in
   `text-text`, the subagents, and the changed files with `+a -d`; at its trailing end what the session's sandbox or
   turn can do now: Interrupt while a turn runs, or while the session sleeps a moon, "Asleep since 3:38 PM, processes
   stopped" and Resume (Waking… once pressed). Sleep is a quiet fact with one action, so it never takes a row of its own
   above the composer; only a wake that failed does. Narrow, it drops "processes stopped", then the time, then the word
   Asleep; Resume keeps its word. The to-do in hand and the subagents' summary give way to it at every width. An item is a 26px ghost button: its mark or icon, the words in `text-ui-sm`
   `text-muted`, the count in `text-text` 500, and a chevron that turns up while its list is open. Each item opens its
   list upward, inside the shelf above its items, one at a time, at most 192px tall (30dvh in the phone layout) before
   it scrolls; no item moves when a list opens. A changes note (the diff is not current, or could not be read) is a
   failed callout above the composer, with Review or Retry, never a line in the shelf. The shelf shows over Chat's box
   only, also over the gate.
5. Tray: a 36px strip in the shell under the box: the session's branch, its live checkout, in code font as an item that
   opens Details on **Branch and pull requests**, with Copy (never under 96px, at most half the strip; shortened, it
   keeps its end; a detached checkout reads Detached HEAD, without Copy), the sandbox's meters in the room that leaves,
   and Review at the trailing end while the session has changed files. The tray shows under Chat only, also under the
   gate. Where Chat is not on screen, the branch is in Details, which every width reaches.

- Meters: in the tray's free width, between the branch and Review, the session's sandbox against its limits: Memory,
  CPU and Disk, each its word in `text-ui-sm` `text-muted` and a 32 by 4px bar on a `--seam` track, 12px apart. Words, not
  icons: at 12px the memory, chip and disk icons read alike. The fill is `--text-muted`, `--state-warning` from 80% of
  the limit and `--state-failed` from 95%, with the word in the same tone; a new reading moves the fill by `transform`
  at once, without a glide. The three are one 26px ghost button: its tooltip holds a line each and its name joins them
  ("Memory 1.2 GB of 8.0 GB, CPU 0.40 of 2 cores, Disk 3.4 GB of 32.0 GB"), and a press opens Details at the Sandbox
  rows, which list Memory and CPU above Sandbox size: a touch screen opens no tooltip. Memory and CPU show while the
  sandbox is awake and Chat or Details is on screen, read every 5 seconds by one poll for the page, and only for the
  session's owner and super admins, who may see the sandbox's readings; Disk is the session's last measure while its
  sandbox is awake or asleep. A resource the server does not limit, or a reading not in yet, has no bar; with no bar,
  nothing shows. They take only the width the other items leave, so they give way first: under 21em of it (252px at
  the default text size) the words go, under 144px the bars fold into one Gauge mark in the worst tone whose tooltip
  keeps the lines, under 28px nothing shows. A failed read, or a sample the server holds over a failed one, puts a
  `CircleAlert` in `--state-failed` before the bars, in the Gauge's place once they fold, keeps the last bars at
  `--opacity-muted`, and adds the error to the button's name, its tooltip and the Details rows. The mark and its gap
  take 26px, so while it shows the words go under 23.25em and the bars fold under 170px.
- Send slot: Send is a 30px square, `rounded-control`, `bg-action` with `text-on-accent`, at `--opacity-muted` while
  the box is empty. While a turn runs and the box holds text, Queue (ghost) and Steer replace it; the one Enter does is
  ink and carries an Enter keycap, so Queue turns ink while Ctrl or Cmd and Shift are held. An agent that cannot steer
  shows Queue alone, in ink. An empty box during a turn shows the square, disabled, named for what Enter will do. Resume,
  Resume and send, and Ask are ink buttons with words in the same slot; a busy one reads Sending… or Still waiting with
  Cancel beside it. A queued message stays in the conversation, marked Queued, with Deliver now
  for whoever controls the session, whoever sent it; one that mentions someone reads Queued for the agent, since
  they are told already.
- Interrupt: while a turn runs, Interrupt sits at the trailing end of the shelf, whatever the box holds, away from
  Send: a shelf item in `text-text` 500 with a `--state-failed` stop square, which tints red (`bg-state-failed-soft`)
  under the pointer. While the agent only waits on background work, Stop waiting takes its place. Neither takes a key.
- Gate: when the composer cannot send, the box becomes a 48px line: a lock icon in `text-icon-faint`, the reason in
  `text-ui-sm` `text-muted`, and the action that lifts it at the trailing end ("Answer the request above to continue."
  beside Interrupt).
- One composer per session. Trace, Chat's other view, keeps it whole. A tile showing Changes or Files while the
  session's Chat is off screen folds it to one line with Send at its end; it opens whole when it takes focus (`C`)
  and folds again on `Esc`.
- Errors: a refused send, option or upload shows the exact error as a failed [callout](surfaces.md#banners-and-callouts) above the box,
  with Dismiss; a refused resume is a callout row titled "Resume failed".
- Dictate: a ghost mic icon button. Starting, finishing and transcribing, it is a Small `secondary` button holding a
  spinner and the word (Starting mic…, Transcribing…). Recording, it is a toggle that is on: `bg-selection`, a 12px
  stop square, a seven-bar level meter that follows the microphone and the elapsed time in `tabular-nums`, with Cancel
  dictation (`Esc`) as a 24px ghost icon button before it. Both keep a 112px minimum width, so the row does not jump
  between states, and the word always shows whole. Dictate takes its room from the tools before it, which fold
  further (Narrow, below); in the Assistant's box a row too narrow for it wraps (Dictate moves above Stop and Send).
  A failure is a failed callout above the box with the real error and Dismiss; an empty result
  ("No speech was recognized.") is a neutral one. Words heard so far show greyed in the box until the recording ends.
- Nothing sits under the shell, so the box never moves. The sentence for what a send does now (a suggestion that waits
  45 s, a finished session that resumes first) is the text box's screen-reader description, never a visible line.
  "People watching can see your draft", and why a held `/btw` draft is not sent, sit above the box with the errors; an
  upload shows on its chip and on Attach, and on Send in the one-line docked box.
- Suggestions: `/` and `@` open a list 8px above the box (`bg-raised`, `rounded-panel`, `shadow-overlay`), at most 256px
  tall. Its groups, Commands, or People then Files, are headed in `text-eyebrow`; a heading stays at the top while its
  group scrolls under it. People rows are those of [the note box](forms.md#mentioning-people). Rows are 32px: a 14px
  icon in `text-icon-faint`, the command, or the file or folder name within the typed folder, in `text-ui-sm` code in
  `text-text`, its description in `text-muted`; the picked row is on `bg-hover` with an Enter keycap. Picking a file
  inserts its whole path. The empty box says it in one line on a 360px phone, in the list's order: "Message, / commands,
  @ people and files", or "Message the agent, / for commands, @ for files" where there is nobody to mention.
- Drop: dragged files show an overlay inset 6px with a 1.5px dashed edge, an upload icon and one line on what a drop
  does. A drop that attaches turns the edge `--accent-mark` with an accent wash (`--tone-wash`); a refused one keeps a
  `--control-border` edge and no wash. Over the whole chat the overlay lays an 80% `--canvas` scrim and sets its line
  on a raised pill.
- Narrow: the tools row, the shelf and the tray each stay one line at every width. Words fold to their icons one at a
  time; nothing wraps, overlaps or leaves the box. The folds are container queries in em of the box's text (13px by
  default, so the pixels below are for that size and a larger text size folds sooner), kept in
  `web/src/routes/run/composer-fold.ts`. A folded control keeps its accessible name and says it in its tooltip.
  - Tools row. The tools before Dictate fold by the room Dictate and the send slot leave them, in this order: the
    mode's name, leaving its shield (under 36em of room, 468px); the effort (24.75em, 322px); the context percentage
    (21.5em, 280px); the model's name, leaving the agent's logo (18.75em, 244px). The send slot folds last, by the
    box's own width: the word Queue (under 38.5em, 500px), the Enter keycap (28.5em, 370px), then the button's word,
    leaving its icon (25em, 325px). Before a fold a long mode or model name truncates. The tools keep the room of
    two icons, so a longer word in the send slot, as "Still waiting for the server…" beside Cancel, truncates.
  - On a touch screen the row's controls are 44px tall and wider, so each fold comes sooner (39.5em, 28.5em, 25.25em
    and 22.75em of room; the button's word under 29em), and in a box under 30em (390px) the icon controls narrow from
    44 to 36px. That fits a 360px phone with every control showing as an icon.
  - A row with no room even for the icons, as a recording on a phone leaves, lets go of the model and the context ring
    (under 156px of room, 188px on a touch screen), then the mode (94px, 112px), until the room is back.
  - Shelf, by the box's width: the to-do in hand truncates, then hides (under 46em, 598px); the words To-dos and
    files, and the subagents' summary, give way to counts (43em, 559px); the chevrons and `+a -d` go (34em, 442px);
    Interrupt keeps its stop square (23em, 299px). "Still waiting for the server…" on Interrupt truncates before
    any other item gives way.
  - Tray: the branch truncates to its 96px floor, the meters fold as above, and Review keeps its width.

## Chat and thread

The chat is a session's conversation: one column `min(680px, 100% - 56px)` wide, centred; 14px each side when its panel
is under 560px. 26px at the top, 24px between turns, 10px between blocks of a turn. History renders settled, finished
work folded; only blocks that arrive later play the entrance ([motion.md](motion.md#new-content)).

### An empty conversation

An Enhanced session whose chat has no message yet shows the Cloudfield mark, subdued, over the session's title and
facts (Workspace, Agent, Branch, Owner, Created), centred in the log's place.

- Behind it the calm [stream field](surfaces.md#stream-field) flows down the card and parts around the docked
  composer. The title and facts sit on a plate of `--canvas`, so no line passes behind a word.
- At the first keystroke in the box or the first message from anyone, a ring leaves the caret and the calm current
  runs out behind it ([motion.md](motion.md#stream-field)). It never comes back for that session, even when the box
  is emptied.
- A Standard session shows its terminal, with no field.

### A start

While an Enhanced session with no message yet starts, its overview shows the session's title over four checkpoints
in place of the mark and the facts: **Branch**, **Sandbox**, **Setup** and the agent (`LaunchTrack`,
`web/src/components/launch/launch-track.tsx`). New session shows the same ones for a session launched there
([screens.md](screens.md#new-session)) and opens it once the agent has taken the task, so a person meets them in the
chat only when they left New session early or opened the session from elsewhere. The times carry over.

- The checkpoints are the steps the server names (`sandbox.step` in
  [the gateway's reference](../../docs/local-gateway.md)), then the agent's own start. A step the server passes over
  is passed here too, with no time. A server that names no step leaves the start at Sandbox.
- They sit on one 2px line in the [stream field](surfaces.md#stream-field)'s colours, each in the run's next one. The
  way behind is drawn solid; along the way under way a streak runs; the way ahead is dashed in `--icon-faint` at
  `--opacity-muted`. The line fades in before the first and out past the last.
- A stop is a 32px ring (28px on a stacked New session) around a 16px icon: `GitBranch`, `Box`, `Wrench`, and the
  agent's own logo. Ahead it is `--seam` and `--icon-faint`. Reached, it fills with its colour at `--tone-ring`:
  under way inside a ring of that colour with its icon in `--text`, passed around a check. The agent keeps its logo.
- Its name sits 8px under it in `text-ui-sm`, `text-text` for the one under way and `text-muted` for the rest. Under
  that, in `text-ui-xs` `tabular-nums`, the seconds the step has taken, from the first; once passed, its time
  ("0.8s", "14s"). A step this window did not see begin shows none.
- A session opened while it starts stays at its agent until the agent's stream is live. When the agent is up all four are passed and stay until the first message lands, at most 2 seconds, so the facts
  never flash between them. A session with no task goes to its facts at once.
- The list is named "Starting the session", the step under way carries `aria-current="step"`, and a status reads each
  one out.

### Messages

- A person's message: on the trailing side, a bubble at most 82% wide on `bg-hover`, padding 8px 13px, 16px corners with
  5px at the bottom trailing corner, in `text-prose`. 6px under it: "Sent 48 seconds ago" in `text-ui-sm`
  `text-icon-faint`, and Copy on hover and focus. A teammate's message names them and rings in their member colour
  ([status-identity.md](status-identity.md#where-the-colour-shows)). A sent file is a chip under the bubble. A message
  a mention brings its person to is centred above the composer, and its bubble is lit in its own shape, under the
  border ([motion.md](motion.md#confirmations)).
- An agent's turn opens with a 20px author row: the agent's logo, its name in `text-ui` 500, the time in
  `text-icon-faint`. The row shows once per turn, on its first block after a person's message or the last outcome. Prose
  is `text-prose` in `text-text`, 10px between paragraphs; streaming text ends in a still 7 by 14px caret in
  `--state-working`, after its last line of prose or under the block it is still writing. A quote in a reply is a
  `bg-soft` block with `rounded-control` corners, never a bar on its left.
- An outcome row closes the turn: 30px, `text-ui-sm` `text-muted`, the outcome's mark (the Check in a ring when it
  finished) and "Finished in 38s / 2:42 PM", then Copy and Open in Trace as 26px ghost buttons, over a `--seam` line. A
  long outcome, such as a failure's reason, wraps in full; the mark and buttons stay on its first line and the time
  follows the reason. Under a 460px chat card Open in Trace keeps only its icon. A reply in the middle of a turn shows
  its time and Copy on hover and focus.

### Work and steps

- Work summary: a 28px row with up to three 20px tool tiles overlapping by 5px (`rounded-chip`, `bg-canvas`,
  `shadow-card`), the summary ("Read 2 files, edited 4 files, ran 2 commands"), " / 38s" in `text-icon-faint`, a
  chevron. It is open only while its turn is live.
- Steps sit 14px in, under a 1px `--seam` indent guide. A step row is 28px: a 14px `text-icon-faint` icon, the label in
  `text-ui-sm` `text-muted` with paths in code font, file chips (22px, `rounded-chip`, `bg-soft`, 12px code), `+a -d`.
  Its status sits at the end: a check and the time, the Working mark and a live timer, or the Needs you mark and
  "Waiting for you" in `--state-needs-you`. A failed command's result is in `--state-failed`.
- A step with output opens a [code well](surfaces.md#icon-tiles-and-wells) under it: a head at least 30px tall with
  `$ command` (wrapped in full, never cut), the exit code and Copy, then the output in `text-ui-sm` code, its last line
  in `text-text`. An edit opens its diff as a [code block](surfaces.md#code-and-diffs) without line numbers: a tool
  call's patch is a snippet, so its numbers would start at 1.
- Reasoning: a step row with the Brain icon (`--state-working` while thinking, `text-icon-faint` after), "Thinking" with
  the live shimmer, then "Thought for 6s", and a chevron. Shut, two lines of the reasoning show under it; open, all of
  it, in `text-ui-sm` `text-muted`.
- To-dos: a `rounded-card` well (`bg-soft`, `--seam` ring). Its head holds "To-dos", a bar of 18 by 4px segments (done
  `--state-done`, current `--state-working`, open `--seam`) and "2 of 3 done" until all are done; then 28px rows, each
  leading with a mark in a 14px box. A done item shows the Check in a ring in `--state-done` and its text in
  `text-muted`, never struck through; the current item shows the Working mark (still under reduced motion) and its text
  in `text-text`; an open item shows no mark and its text in `text-muted`. No ring or dot marks an item.
- Subagent and subsession cards: 48px, `rounded-card`, `shadow-card`; the state's mark, title in `text-ui` 500 over a
  `text-ui-sm` line of progress, and Open when the card opens the agent beside the chat. A workflow's agent rows use
  the same lines without the card ([Trace](screens.md#trace)). Several in a row are 6px apart under one summary line.
  Notes from Cloudfield itself are `text-icon-faint`, with Show to open their text in a well.
- Agent mail, a message, question, reply or report between two sessions, is a row on a 24px gutter: an
  [icon tile](surfaces.md#icon-tiles-and-wells) with the kind's icon (MessageSquare, CircleHelp, Reply,
  ClipboardCheck); "From → To" with each session's name in `text-ui` 500 as a quiet button that opens it; at the
  trailing end the kind, the delivery word (Sent, Delivered, Acknowledged) and the age in `text-ui-sm` `text-muted`,
  joined by " / ", which move under the names when the line is too narrow for both, and always on a phone. The
  body is `text-ui` `text-text`, three lines until Show more. A report adds Outcome, Summary and Next as label and
  value rows, and Full report (2.0 KB) opens a [code well](surfaces.md#icon-tiles-and-wells) with Copy; a failed read
  is a failed callout with Retry. The same row shows in the thread, in Details and in Activity.
- Event rows say what happened, inline in the log ("The turn stopped / usage limit reached"): one sentence in
  `text-ui-sm` `text-muted`, at least 28px, after a 14px icon or mark. The part after " / " takes its meaning's colour:
  a failure's reason `--state-failed`, "waiting for you" `--state-needs-you`, a settled answer `text-icon-faint`.

### Request cards

`RequestCard` (`request-card.tsx`). A request card is one item of Needs you: a permission request, a question, a form,
an approval. One card serves the session, Home and the Needs you page, in two layouts: compact in a session's dock,
expanded where the request is what the view is about (Home's preview panel, the Needs you list).

- Card: `rounded-card`, `bg-canvas`, lit edge, a 1.5px ring of `--state-needs-you` at full strength and a lift
  ([tokens.md](tokens.md#component-values)) so it stands above the log (`requestLift`). A card in another tone, such
  as a session's condition in Details, keeps the card's own edge (`shadow-card`) and shows its status mark at the
  head's trailing end. In the dock the scrolling box carries the ring, so it stays whole while a long card scrolls.
- A deadline's 2px bar runs along the card's top edge.
- Head, padding 14px: a 32px tile with the agent's logo; the request as a sentence ("Claude Code wants to run a
  command") in `text-ui`, key words at 500; for an attached subsession, "Subsession of" and a link to its lead in
  `text-ui-sm` `text-muted` directly under the title (`lineage`), outside the agent's words; the tool under it in
  `text-ui-sm` `text-icon-faint`; a pager ("‹ 1 of 2 ›")
  at the trailing end when more wait.
- Then the agent's reason in plain `text-ui-sm` `text-muted` aligned with the title (no quote bar), and the exact
  command or path in a 38px [code well](surfaces.md#icon-tiles-and-wells) with Copy, `$` before the command. Files,
  locations and a link follow in the same 14px padding, with no rule between them.
- **Compact.** How long the answer holds is a full-width segmented control (Just once, Agent's own rule, This session,
  All my sessions) in the card's body, with a line on the chosen one's consequence, Just once's included; This session
  and All my sessions add a "How it works" fold that says what still asks. Every scope's line holds one place, sized to
  the longest, so picking a scope moves neither the control nor the answers. Only the scopes the request can take show: the last two need
  Cloudfield's Always allow for this request, and All my sessions a session you launched and own. The main answer
  takes the chosen scope's words (the agent's own for its two, "Always allow in this session" for Cloudfield's) and no
  digit for Cloudfield's, so a digit never widens permission. Picking the scope is the first of the two presses that
  Always allow asks for. Where the agent's answers are not one Just once and one rule, they stay its own buttons and
  Always allow is its own block under the footer: the line on what still asks, then the two choices, each with its
  consequence. Footer: a `--seam` line, padding 10px 12px 12px 16px, `bg-canvas`, sticky at the bottom of a long card;
  on a fine pointer, while the card has focus and you can answer, a `text-icon-faint` hint at the leading end ("Press a
  number to answer"), as digits answer only then. The card does not take focus when it arrives, so it never cuts into
  your typing; the hint keeps its room while hidden, so focusing the card moves no button. The [answer buttons](controls.md#answer-buttons)
  sit at the trailing end, the main answer ink (`primary`).
- **Expanded.** The answers are numbered rows, `AnswerRows` (`request-choice.tsx`), in a group framed by a 1px inner
  `--seam` ring, `rounded-panel`, 4px padding, rows 2px apart and `rounded-control`. A row is at least 36px (44px on a
  coarse pointer): a 20px keycap with its digit for the first four, the answer in `text-ui` 500 with its tags (Its pick,
  Assistant, the default's countdown "Default in 3:57" as a peach tag), and one line in `text-ui-sm` `text-muted`; hover
  `bg-hover`, a press scales it to 0.985. The row is named by its answer alone; its tags and line describe it. A row
  answers on a click, or on its digit when its card holds the keys, and only then names the digit as its shortcut.
  Always allow is its own framed row under the group, holding its scope as a segmented control (This session, All my
  sessions) and a "How it works" fold.
- **Listed**, in the Needs you list ([screens.md](screens.md#needs-you)): `bg-canvas` with the card's lit edge and ring
  (`shadow-card`), and the 1.5px `--state-needs-you` ring with the overlay's lift only on the card the keys act on
  (`listedRequest`). The head names the session; the state badge at its trailing end names what is asked. The footer has
  no band of its own: it sits under the text, 44px in (`listedFooter`); on a phone the text and footer run the card's
  full width. A question ends with a field "Or answer in words…", then Open session and Later, whose `Esc` keycap shows
  on the card in hand. On a phone the footer's bordered actions share its width; Open session and Later keep their own,
  at its leading and trailing edges.
- A question lists its options as those rows; the agent's own pick is tagged; the last row takes your own words.
  Decline sits in the footer. A form lays out its fields as in [forms.md](forms.md#form-layout); its Accept stays off
  until every required field is set.
- A choice that widens permission (Always allow) asks twice: the first press arms the row and says what the second does.
  A deadline drains a 2px `--state-needs-you` bar toward the moment the default is taken, beside a countdown.
- After an answer the card shows its outcome, then folds away; the log keeps a step note ("allowed with a saved rule").
- Peach shows on the ring, the state badge, the countdown and "Waiting for you", never on an answer. In the compact
  layout the main answer, the one that lets the work go on, is ink (`primary`) and the refusal is secondary. In the
  expanded layout no row is filled.

### Moment cards

A moment card docks above the composer when a turn ends in a way that wants a choice: finished, or failed.

- The request card's shape with its ring in the tone (`--state-done` or `--state-failed` at `--tone-strong`). Head: a
  32px tile in `bg-<tone>-soft` with the icon in the tone at stroke 2, the title in `text-ui` 500 ("Prompt failed"), a
  meta line in `text-ui-sm` `text-icon-faint`.
- The real error sits in a code well indented to the title; its full text folds only when it runs past one line.
- Actions on a `--seam`-topped row: the primary first at the leading end ("Retry Enhanced"), then the secondary ones, a
  rare one as a ghost button at the trailing end. They wrap. One line above them may say why one action is filled.
- The head may hold one Small `secondary` button at its trailing end that opens what the decision is about, such as
  Review changes. It never holds a decision.

### The dock

The dock is the area between the log and the composer. It holds the composer and, on one surface over it, a row for
each notice.

- Notices: one `bg-soft` surface with 14px top corners and a 1px `--seam` ring, as wide as the box, a row per notice
  split by `--seam` hairlines, the last hairline being the shelf's top edge. The pressing notice is first and the
  finished session's decision last, next to the box. None hides behind a count: a count once hid Close as merged
  behind a line that only said the session slept. Marks, titles and the shelf's icons share one left edge; actions
  share the trailing one. Past 45dvh the rows scroll, from the first; a row whose detail
  opens is brought into view.
- One live status: a 30px pill (`bg-canvas`, `shadow-card`) with the thinking indicator (the sliding Working mark and
  what runs now, shimmering) and the timer in `text-icon-faint` ([motion.md](motion.md#thinking)). The header and
  Details say Working without the step ([status-identity.md](status-identity.md#session-states)). Interrupt is in
  the composer's shelf ([The composer](#the-composer)).
- Jump to latest: a 28px `rounded-full` pill on `bg-raised` with `shadow-overlay`, centred over the thread, 8px above
  its end. It floats: the thread shows around it right down to the composer, and it comes and goes without resizing
  the log. It shows while the reader is scrolled up from the end, scrolls to the end (at once under reduced motion)
  and leaves focus on the log.

### Session notices

The session composer floats over the log. Use the same column for both.
Measure the entire footer for the last row’s clearance and the floating
Jump to latest control. Fade the log itself above the shelf. Leave the
space beside the composer transparent and selectable.

Show every applicable notice, a row each, in this order from the top.
Sign-in or agent failure comes first, followed by stall recovery,
sandbox or conversation state, changes, then the finish decision. Keep
the full error in the disclosure and fold actions from right to left,
the primary action last. A finish decision folds to one word (Close,
Complete) before its icon. Use a menu before cutting the title. Reserve
footer clearance for the overview and keyboard focus.
