# Screens

One section per area of the dashboard: its job, its page template, its pieces, its states, and the decisions worth
knowing. Read the section for the screen you change, then the pages it links.

An Enhanced session shows the agent's conversation as chat; a Standard one shows its terminal. Other terms are in the
[glossary](wording.md#glossary).

Every screen keeps three rules: the common actions are visible buttons
([controls.md](controls.md#surface-the-common-actions)); a view has at most one ink button
([controls.md](controls.md#one-main-action-per-view)); peach means Needs you and nothing else
([foundations.md](foundations.md#state-colours)).

## Home

Every session in the chosen workspace by state, so a person sees what needs them and acts from one place.

- **Template:** Board ([layout.md](layout.md#page-templates)); Home is the landing page. Toolbar: the workspace switcher
  as first crumb, the view switch (Board, List, Map, Lanes, Overlaps), the owner filter, and on Overlaps the side
  panel toggle. On a desktop under 760px of page, where every word would crowd the title beside the status pill, only
  the chosen view keeps its word; the others show their icon, and their word on hover. A phone keeps every word and puts the switch on its own row under the title.
- **Summary row**, 12px under the toolbar and shared by every view: the Needs you and failed counts as
  [filter chips](controls.md#filter-chips) with a chevron ("4 need you", "1 failed") that list what they count, merge
  proposals among what needs you, archived failures while Show archived is on; picking one opens it where it is
  answered, or on Map brings it into view. Then the Working mark with "3 working / 1 paused" in `text-ui-sm`
  `text-muted`, the `U` keycap with "next that needs you" while single-key shortcuts are on, then the view's own
  options at the trailing end: on Map Show older, Show archived and the workspace scope; on Lanes Show archived, Links
  (the agent messages and overlaps drawn between lanes), Show finished, Legend, the grouping, the workspace scope and
  the time window. The counts are peers that flow onto a second line before a control moves; where they would keep
  less than 9rem beside the controls, as on a phone's Lanes, the controls move as one to a line of their own at the
  end. Under the width where
  every option fits (1200px of row on Lanes, 720px on Map, so always on a phone) the options fold into one **Filters**
  button whose popover holds them, counts those changed from the defaults ("Filters, 2 changed") and resets them; the
  time window and Now stay in the row. Its controls are 28px tall and its selects fit their value, so the row keeps
  its height from view to view; under 1024px of row the `U` hint goes whole, never leaving a bare keycap. The lanes,
  the chips and Show older count the sessions, so the row does not. It is Home's own row, not a frame status bar.
- **Board:** columns Needs you, Working, Finished, 12px under the summary row and 8px apart; every column folds. A
  [card](surfaces.md#cards): agent logo and title (two lines at most); what it asks or does, the live step shimmering;
  the [state badge](status-identity.md#state-badge) only where it adds to the column, age, a parent's subsessions as
  the tree mark and total with how many need you or failed, `+a -d`, the overlaps count, then the owner's avatar when
  not yours and one visible action, which keep the footer's first line whatever the facts need.
- **A column** is a well of `--chrome` inside the main panel ([foundations.md](foundations.md#surfaces)): 18px radius
  (the card's 14px plus its 4px inset), padding 3px 4px 4px, a 1px inner ring of `--text` at 3%; its cards sit 6px
  apart. A 34px head holds a 28px fold button with the column's status mark (still), its name as a `text-eyebrow` in
  `text-muted` and its count (the Needs you count in peach, absent at zero), then a `⋯` menu on Finished (Archive
  finished sessions…). Finished holds sub-groups under `text-ui-xs` `--text-muted` labels with counts: Failed (failed and
  interrupted), To review (Finished: review) with Mark all complete… at its trailing end while one of them is yours,
  Turn ended (open sessions with nothing pending), Done (the rest). A card's badge never repeats its sub-group;
  Turn ended keeps its reply arrow. The foot holds
  26px quiet buttons: "Show older (12)" and "Show archived (4)", which turns Finished into Archived until "Back to
  Finished". A folded column is 42px wide, its name running down it. An empty column says what lands there ("Nothing
  needs you", "Finished sessions show here"), with no button.
- **The action** is the card's one action from [Actions by state](status-identity.md#actions-by-state): `primary` on a
  card in the Needs you column, `secondary` elsewhere, with Resume beside it where the session can resume. Reply opens
  a reply popover on the card (the message, Send, `⌘Enter`); every other action opens the session where it is answered,
  a question in Needs you. `R` replies and `O` opens on a focused card.
- **List** is grouped two-line rows under a header row (Session, Agent, Owner, Changes, Age): the status mark, the
  title over the badge (where it adds to the group) and what the session does, then the agent's muted logo and name,
  the owner when not yours, `+a -d`, the age, then any overlap count, the action and Resume, all visible at rest; a
  control never sits under the title, where a finger-sized target would cover it. Columns drop as the list
  narrows: Agent under 1024px, Owner under 768px, Changes and Age under 512px; what a dropped column held (the agent
  logo, the owner's avatar, `+a -d`, the age) joins the line under the title. There what the session does truncates
  first, and a fact that still does not fit wraps to a third line, never under the action. Groups (Needs you, Finished:
  review, Working, Finished) fold with a chevron, their menu still on the folded head. Finished starts folded and
  names how many turns ended, if any. Under 648px of page, Board draws this list.
- **Map** draws owner frames of session trees in a `--chrome` well; each session is the board card at a fixed size,
  its badge always shown and its words giving way to the facts, the model and workspace after the age (truncated
  first), an overlap count as its icon and number; a parent's subsessions' fold sits in the card's head beside the
  title, where the sidebar puts it, so the footer keeps its facts. Zoom out, the zoom, zoom in and Fit float at the canvas's bottom
  right. Live updates never move a node or reset the camera. **Lanes** draws one [lane](surfaces.md#lanes) per session
  on a time axis; a status section's head is its column's mark, name and count.
- **Overlaps** lists the files more than one live session of the workspace changes, from the sessions the member can
  see. Under the summary row a `text-title` headline counts the files, over one `text-ui-sm` line naming the
  sessions' owners and the workspace. Then a [card](surfaces.md#cards) holding the overlap table: a sticky file column
  (the folder in `text-muted`, the name in `--text`, "2 sessions / 2 people" under it, the whole path on hover), then
  one column per session, 144 to 192px, grouped under owner bands (a 20px avatar and the name; "You" with no avatar
  for yours) that fold to one column with a count. A band's name and fold sit over its first column and stay beside
  the file column while the band scrolls past. The table scrolls sideways under the file column and fades its right
  edge while sessions sit past it. A session's head is its title on two lines at most
  (the whole title on hover), then its status mark, state word and muted agent logo. A cell draws that session's edit
  to the file as a 6px `bg-accent` bar, 12 to 64px long by its share of the largest edit, over `+a -d`; "Changed"
  while its size is unread. Selecting a row fills it with `bg-selection` and opens the file in the side panel
  (Shared file), showing the panel if it was hidden: the whole path, wrapped, "Changed by 3 live sessions of 2 people", a line verdict as a callout, then each session
  as a card with its status mark, its title (which opens the session), `+a -d`, owner and agent, branch "from" its
  base (the branch gives way first), then **Open in Changes** and, where the member may steer it, **Message the agent**. The verdict names the base lines
  two sessions both change (warning), says they each add the file (warning) or change different lines, or, on
  different base commits, that their lines do not line up; it reads nothing until a file is open. Without room for the side panel, the file opens in
  a dialog; on a phone each file is one row with its sessions under it. At rest the view is a framed
  [empty state](surfaces.md#empty-states), "No overlaps", with how many live sessions the workspace has, then the
  last overlap that ended in a well, when the event history has one. A failed read is a failed callout with the
  error word for word and Retry; loading is a skeleton of the table after 200ms. The same table, without bands and
  with "This session" first, fills a card's overlap popover, whose marks open the file in that session's Changes.
- **States:** loading shows two card-shaped [skeletons](surfaces.md#loading) per column after 200ms. With nothing
  loaded and the server out of reach, one callout names the real error. A workspace with no sessions shows one framed
  [empty state](surfaces.md#empty-states) with the one step that fills it (ask for access, add your repository, push
  the base branch, set up an agent, start your first session) and Ask Cloudfield, without view switch or owner filter.
  When the owner filter hides every session, the same framed state says whose sessions show and offers Show everyone's
  sessions.

## All workspaces

Every session in the workspaces a person can use, in one table. It opens from the workspace switcher's All
workspaces, the palette and `G` then `L`.

- **Template:** Single list, in the [page column](layout.md#widths). Title "All workspaces"; its one line
  counts the sessions ("4 sessions", "4 sessions shown" while older ones are not read yet).
- **Waiting launches** sit first, as a card of rows: an hourglass (a crossed circle once the launch ended), the task in
  `text-ui` 500 over "Waiting for room on the server / asked 3m ago / gives up in 2h", the server's refusal in at most
  two `text-muted` lines, and Cancel launch.
- **Table** ([surfaces.md](surfaces.md#tables)): Session, Owner, Status, Changed. Session is the title (two lines at
  most) over the agent's muted logo with the agent and model and the branch in code (selectable), then what the session
  does now in full, wrapped, with Resume at its trailing end where the session can resume. Owner is the 20px avatar and the name; no row carries a stripe in the
  owner's colour. Status is the [state badge](status-identity.md#state-badge), then the peach request count that opens
  the session while requests wait. Changed is the relative time, the exact time in its tooltip. The row opens its
  session. Subsessions list under their parent, folded by the chevron before its title, with the tree lines in the
  indent; one that needs you stays when folded. Under 48rem of table a row stacks, its owner, status and compact time
  ("44m", the exact time in its tooltip) on one line under the title.
- **States:** loading shows three skeleton rows after 200ms; with the server out of reach, a failed callout says
  "Cannot reach the server. Retrying.", or gives the token error word for word once nothing retries. Nothing yet is a
  framed [empty state](surfaces.md#empty-states), "No sessions yet". "Show older (12)" follows the
  table while older sessions are unread.

## Needs you

Everything waiting on you, one card per request, worked through from the top.

- **Template:** Single list ([layout.md](layout.md#page-templates)): one centred column up to 800px with even
  scrollbar gutters. At its top, 12px under the toolbar, **Waiting** (its [count](status-identity.md#needs-you-count))
  and **Past questions** as segmented [tabs](controls.md#tabs); no title.
- **Waiting** is one list of [request cards](chat.md#request-cards) in their listed layout, 8px apart: requests first,
  then sessions that stalled, failed or ended, oldest first within a kind. A session's decisions with pictures are one
  card that opens each decision in place ([Decisions](#decisions-with-pictures)). Notices (a failed read, the Docker
  offer, the server's edge, a refused answer) sit above the list as [callouts](surfaces.md#banners-and-callouts).
- **A card:** a 32px tile with the agent's logo in colour, the session's title as a button that opens it, how long
  ago it asked, and its [state badge](status-identity.md#state-badge) naming what is asked (Permission, Question,
  Reply, Start request) or the session's state (Stalled, Failed, Disconnected). Tags beside the age say how urgent it
  is: Blocks the session, No reply needed, Only you can answer. Under them, 44px in: the reason in `text-ui-sm`
  `text-muted`, the question or request in `text-ui` (a command in a code well), then the answers.
- **Kept checkouts of an ended session's subsessions** are one card under that session. One muted line says what Resume
  and Discard do. Then **This session**, if it keeps one too, and **Subsessions** with its count, each an
  [inset list](surfaces.md#inset-list): five rows, then Show N more. A row has the title, per repository a short summary
  that folds open to the whole reason, and the branch, with its own Resume and Discard…. The footer has only Open and
  Later: Resume always sits in the row it acts on.
- **Answers** are numbered [answer rows](chat.md#request-cards) in the agent's words and order. A question's rows put
  the session's pick first, tagged Its pick with its reason as the row's line; the Assistant's pick and the default's
  countdown ("Default in 3:57", peach) are tags. A field "Or answer in words…" follows. A reply is a field that is
  always open. Cards that answer nothing here (Open, Resume, Open card) show those as Small `secondary` buttons. While
  another member controls the session a soft-filled note with a lock says so, in place of the answers. Where no row
  carries them (held, went ahead, or on the default it went ahead with) a question says its pick with the reason, the
  Assistant's pick and the default as muted lines under its text. An answered card adds none.
- **Keys:** the card the keys act on carries the 1.5px peach ring and the lift; it is the first card until the person
  moves. `J` and `K` move to the next or previous card and focus it, `1` to `4` pick its rows, `Esc` puts it off to the
  end of the list and never answers. Each card ends with **Later**, which does the same; the card in hand shows its
  `Esc` keycap. Focusing anything inside a card makes it the one in hand.
- **After an answer** the card shows its outcome in a green soft-filled line (Answered; Dismissed in grey) until the
  list drops it, and the [count](status-identity.md#needs-you-count) falls everywhere at once.
- **Below the list:** **Mentions** (`AtSign`) under its own head: a card per message that mentions you, in the listed
  layout with the writer's 32px avatar, "Bob Tran mentioned you", the session's title and the age, the text with its
  [mention chips](status-identity.md#where-the-colour-shows) clamped to eight lines, then Mark as read
  (`quiet`) and Open, which lands on the message. The list's keys leave them alone. Then **Approvals** (sign-in merges) under
  its own head, then **While you were away** ("Since 13:40"):
  what went ahead on its default, as grey cards with Send a different answer, and Finished: review as rows
  with Resume, Mark all complete… at the trailing end of its head.
- **States:** empty is the good-news [empty state](surfaces.md#empty-states) with See past questions. Loading is two
  card-shaped skeletons after 200ms. Offline keeps the saved sessions that need you as rows under one line, answers
  locked. A link to a decision that is loading, failed or closed says so above the list.
- **Past questions** is a [table](surfaces.md#tables) on one card, grouped by day: each row the agent's logo, the
  session's title, the time, the question, what was decided with its mark and who, and an "Asked earlier (2)" fold
  whose earlier versions sit in a soft-filled block with their pictures. A decision that went ahead on its default is
  grey, never peach. Load more at the foot.

### Decisions with pictures

A session's group of decisions is one card: the blocker first with Review blocker, the rest as rows with their
pictures. A decision opens in place of the list, with its options, pictures at a chosen size, Zoom, and its actions
pinned to the foot of the page. Pictures out of date or expired are [warnings](foundations.md#warning).

- Each option is a card on `--canvas` with `shadow-card`: a 112 by 64px thumbnail on a wide view, the letter in
  `text-muted` and the label, the agent's pick as a neutral [tag](controls.md#counts-and-tags). The chosen one takes
  `shadow-card-chosen` and, having no radio mark, a check ([choice cards](forms.md#radios-and-choice-cards)).
- Controls take their standard sizes and grow to 44px only under a finger. The picture size is a
  [segmented control](controls.md#segmented-controls) (Desktop, Phone, Compare); the pager and Zoom are icon buttons.
- An answer recorded here stays in the group as a row on the done wash with a done tile: what was confirmed, the
  proof the pictures gave, and where the answer went.

## Review

Finished sessions that wait for a person's decision, in every workspace, read and decided one at a time.

- **Template:** List and detail, with the open session beside the list in the main panel rather than the side panel,
  since it holds a diff ([layout.md](layout.md#page-templates)). Toolbar: the title, then the owner filter. The tab sits
  after Needs you with its own count ([layout.md](layout.md#top-bar)).
- **The list**, 320px wide (256px under 896px of panel) with a 1px `--seam` line on its right: **To review**, newest
  finished first, then **Kept for later**, each under a 32px sentence-case head with its [count](controls.md#counts-and-tags).
  A row is a 52px [list row](surfaces.md#rows-and-lists) (60px on touch): the session's status mark, still, level with
  the title; the title, weight 500 while open; under it the agent's muted logo, the owner's avatar when not yours and
  "workspace / owner / 4m"; at the trailing end the pull request's checks once the dashboard has read them ("2 failing",
  "Checks passed") over `+a -d`. A 40px foot shows the `J` `K` keycaps while single-key shortcuts are on.
- **The open session** fills the rest in three bands. First its facts, capped at 45% of the height and scrolling on
  their own: the [state badge](status-identity.md#state-badge) and **Open session**; the title in `text-page-title`;
  the agent's logo in colour and its name, the owner when not you, the workspace and when it finished, joined with
  " / "; **Task**, then **What it did**, the agent's success report. Then the session's [Changes](#changes) view, as the
  session shows it; its repository tabs stay on Review. Then the decision.
- **The decision** is the session's finish row ([Review in a session](#the-sessions-side-panels)) with two more
  actions after its own: **Open pull request** (secondary, while the session is open and no pull request is), which
  opens the Publish dialog, and **Close…** (ghost), which opens the Close dialog. The finish row's rules hold here:
  the fresh check before a close, the confirmation for what closes with it, and Mark complete once a member opened the
  result, which opening a session here does.
- **Keys:** Up and Down move focus through the list, Home and End to its ends, Enter opens the session in focus. `J`
  and `K` open the next and previous session while single-key shortcuts are on. No single key decides.
- **After a decision** the session leaves the list and stays open with its outcome; its Next to review names and opens
  the session the list opens next, as `J` does.
- **States:** loading is three row-shaped [skeletons](surfaces.md#loading) after 200ms. With nothing loaded and the
  server out of reach, one callout names the real error. Empty is the [empty state](surfaces.md#empty-states) "Nothing
  to review" with Open Home, then **Still working**: the sessions on their way, as rows that open them. A success
  report that cannot be read says so in `text-state-failed` with the error.
- **Phone:** the list first, then the open session as a screen of its own under a **Review** back button. The page is a
  tile in More, with the tab's count.

## A session

One agent's work: the conversation on the left, its tools on the right, to read, steer and answer it.

- **Template:** the [workbench](workbench.md): its toolbar across the work area on the frame, over the chat card and
  the panels.
- **Toolbar:** in the order on [workbench.md](workbench.md#the-session-toolbar): crumbs, the state badge, the people
  on the session and who controls it, Take control or Release, the session menu `⋯`, the panel bar and Layout.
- **Chat card:** a 34px head with the view switch **Chat**, **Run**, **Trace** and the access badges at its end
  ([workbench.md](workbench.md#the-chat-card)); a Standard session shows its agent's terminal.
- **Chat** ([chat.md](chat.md#chat-and-thread)): agent turns under logo, name and time; the work summary ("Read
  2 files, edited 4 files, ran 2 commands / 38s") folded; code with a header and Copy; the outcome row with Open in
  Trace. The dock holds one live status and at most one card above the [composer](chat.md#the-composer): a request
  card in its compact layout, or a [moment card](chat.md#moment-cards) when the turn finished or failed.
- **Run:** the agent's plan as a page: each to-do unfolds into the tools that ran under it, then the latest reply.
- **Carried work:** while the owner's Assistant carries the session, a strip under the toolbar, for the owner only:
  the Assistant's 20px tile, the state in 500 weight ("Carried by your Assistant"), its facts after " / " in
  `text-muted` ("may merge" in `--state-warning`), a command to resume it as a code chip that copies, and at the
  trailing end the Small `secondary` buttons that change it; Let this one merge, in `--state-warning`, is never the
  last. While paused it is a [warning](foundations.md#warning): a `TriangleAlert` tile and the warning wash. On a phone
  the buttons stack full width under the line.
- **States:** history renders settled. A session opened for the first time in this window
  [enters](motion.md#session-entrance); a return does not. An empty Enhanced conversation shows the Cloudfield mark,
  subdued, over the session's title and facts, on the calm [stream field](surfaces.md#stream-field)
  ([chat.md](chat.md#an-empty-conversation)). When others acted since you read it, a While you were away card sits
  where you stopped and the page opens there. A sandbox or conversation fault replaces the state word ("No sandbox").
  The toolbar gives way in the order in [workbench.md](workbench.md#the-session-toolbar).
- **Main action:** Send, or Steer while the agent works; on a request card, its main answer.

## The session's side panels

A session's tools are [workbench](workbench.md) panels, several open at once: Details, Changes, Files,
Terminal, Browser. A tool's own toolbar is its panel head (34px), or one 34px row under it where its controls do not
fit there (Changes, Files). Trace is a view of the chat card and Review a
decision; both read the same session.

### Details

The session's facts and rarer actions. Minimum 300px wide; `⌘.` opens and closes it.

- **Needs you** first, while the session waits on someone: its request cards, a condition card (Conversation not
  restored, with the real error in a code well) or, while the chat's dock shows the session's requests, one card that
  names the first and goes to it ("1 request, shown below the timeline").
- Label and value [rows](surfaces.md#rows-and-lists) in `text-ui`, labels 124px wide (84px under a 300px panel):
  Status (badge and sentence; Working stands alone, without the step the agent runs), Owner, Agent (its logo, then
  agent / mode), Permission prompts, Sandbox and its size, then the account and login, who controls and who watches,
  Linear, Created, Changed, the last reason and the task.
  A row's buttons and notes (Permission prompts' Allow, Turn off and Follow) sit on a line of their own under the
  label and value, across the row's whole width, so their labels stay on one line in a narrow panel. Nothing here
  folds: who pays, which login and the current state stay on the surface
  ([wording.md](wording.md#never-fold)).
- Then sections divided by `--seam` lines: **Notes** for people, right under the facts, **Waiting until**, **Branch and
  pull requests** (the branch in a code well that copies it, base, starting commit, the pull requests and their checks),
  **Subsessions**, **Agent messages** and **Context**. A message's head keeps one line: the sender and recipient
  truncate with their whole names on hover, the delivery word and a compact time ("22m") keep their size.
- Each of those sections is a [fold](surfaces.md#folds), open until someone shuts it; the device remembers which are
  shut, for every session. The title, its count and the heading's own action (Changes) stay, and so does an error: a
  failed read with its Retry, a note that was not sent, a saved branch that was not restored. While shut, Subsessions
  adds a state badge after its count for what it hides: "1 needs you" or "2 need you", else "1 failed". A jump to a
  section, such as Leave a comment, opens it; a press that opens one scrolls the panel only as far as showing it takes.
  One to a note, as from a mention, also centres the note, focuses it and [marks it](motion.md#confirmations). The body
  keeps the panel's whole width instead of a fold's indent, and fades in ([motion.md](motion.md#folds)).

### Changes

The diff, read and commented on before it is published. Minimum 360px wide.

- **Toolbar:** a 34px row under the panel head: "4 files +86 -12" (under 780px a button that lists the files), the
  compare picker (All changes; secondary while it shows less), the overlaps chip, then Wrap, Expand all, Collapse all,
  Refresh ("Load new changes" while a large diff waits), `⋯` with Review locally…, and **Publish…** (ink). It keeps
  one line: as the toolbar narrows (it measures itself, so the file rail narrows it too), `+a -d` goes under 640px, All
  changes keeps its icon and a narrower comparison truncates its words, the overlaps chip keeps its number under
  30rem, the menu chevrons go under 26rem and Load new changes keeps its icon under 30rem; the tools keep their place. On a phone, whose tools are finger-sized, they take a line of their own under the files.
- **File rail:** from 780px wide, the changed files: type icon, name, folder, a letter for added, deleted and binary
  files, `+a -d`. The last file jumped to is selected.
- **Body:** the [git card](surfaces.md#cards), then the toolbar, then the notices in one
  [notice card](surfaces.md#banners-and-callouts), a row each, then [file cards](surfaces.md#code-and-diffs) with a
  sticky header. Over 100 files or 1500 lines the list is virtualised. Empty says what it compares against; loading
  is a file card's skeleton.
- **Git card:** a [card](surfaces.md#cards) above the toolbar: the pull request's title and number with its state mark
  and word, or the branch in code font; the commit graph, 28px a commit, own commits in `--text` and their lane
  in `--text-muted`, upstream ones in `--icon-faint`, a conflicted commit with a failed tag; the checks as 24px chips with their status
  mark, Fix with the Assistant beside a failed one; reviews, with review comments in a well behind a fold; merge
  readiness; each error a failed callout; then the status line ("4 of 5 checks passed / 3 ahead, 1 behind main") and
  its one action. In the session tree it is compact: the head row, Show 5 commits, and one line of checks.
- **Comments:** hover a line for `+`, Comment with `⌘Enter`. The review tray ("3 comments") floats at the foot of the
  list with Discard and **Send to agent**, which takes the ink while comments wait; the 45 s wait for a controller, or
  why nothing can be sent, is a muted line beside Send that describes it, never only a tooltip, which a finger never
  opens. Once sent it holds the receipt and Open the chat.
- **Publish** is a 640px [dialog](surfaces.md#dialogs) with Commit (its path count) and Push as tabs, each with its own
  action and error; warnings show the warning icon beside the sentence. A pull request's checks and review comments
  open from its status beside the repository.

### Review

Where a finished session gets its decision.

- **In the session:** a finished [moment card](chat.md#moment-cards) above the composer holds the decision. Its title
  is the state's word, "Finished: review", and its head holds **Review changes**, which opens Changes. One line says
  what the filled action does ("Mark complete commits open changes and closes the session."), then the actions:
  **Mark complete** (Close as merged when the work is merged), Open pull request (or Merge), **Not yet**, which answers
  the agent that the work is not done, then Close… and Later as ghost buttons. A rule picks the filled action, never
  Merge while checks run. The bar is a container and keeps its line and actions on one line: as it narrows, Open pull
  request (under 44rem) and Review later (under 38rem) keep their icon and drop their words, their name and tooltip
  staying; under 34rem the line and the actions stack, every bar alike, and the actions take their words back until
  the bar is narrower still (31rem, 27rem, and 22rem for Not yet). Mark complete keeps its words. A touch screen shows
  no tooltip to name an icon, so there the bar always stacks and every action keeps its words, the actions flowing onto
  a second line where they must.
- Closing removes the sandbox, so the check of what closing affects runs again before every close.

### Trace

Turns, tool calls, subagents and subsessions on one time axis: who did what and how long it took.

- **Stats strip:** Duration, Turns, Tool calls, Subagents (when there are any), Errors, Tokens, Cost. Errors with
  failures is a `danger` pill that steps through them, opening each failed span in turn.
- **Notices** sit under the strip, one per fact: a read error as a failed callout with Retry; loading, not loaded with
  Load earlier, expired history and older subsessions as quiet rows.
- **Axis header:** "18 of 55 spans", Whole session with its `Esc` keycap while zoomed, Expand all and Collapse all as
  icon buttons; then the time ticks. Under it the [trace waterfall](surfaces.md#trace-waterfall).
- **The picked span** opens in a popover under its bar, a bottom sheet on a phone: its kind's icon, name and kind line
  ("Tool call / Bash") with its state badge beside them, a well of facts, the context meter, a failed callout with the
  stop reason or exit code, the answer, and Command and Path as code wells with Copy. Its main way out (Open
  subsession, Open subagent or Show in Chat) is the ink button; Zoom to this span sits beside it, `Shift+Enter` in its
  tooltip.
- **Workflow:** a subagent that ran a workflow script shows, in its inspector, a stat row (Agents done "3 of 5",
  Running, Failed, Tokens) over a 4px bar of the same shares and one note that workflow agents report a status and a
  short result; then the agents, grouped by phase in a [step list](surfaces.md#steps), each a flat row in a box with a
  1px `--seam` border (hover `bg-hover`, focus an inset ring, no Open) that opens to its prompt, result or error; then
  the Log and Script folds.
- **States:** a skeleton of span rows while connecting; "No turns yet" before the first turn; "Switching to Standard…";
  "Jump to now / 2 new" when scrolled away from the live end; "≥" before figures from partial history. Under 561px the
  names take most of each row, durations move beside them and the slowest span shows a snail.

### Browser

A browser in the session's sandbox, shared by the agent and people. Minimum 360px wide.

- **The panel head** is its toolbar: Back, Forward, Reload; the address field, a pill whose leading icon says where the
  page runs (the server or this computer), with the viewport (Fit, Desktop, Tablet, Phone) as a chip at its end and a
  2px line sweeping along its foot while the page loads; **Ports** with its count; Annotate, Screenshot, Console and
  network (with the count of unseen rows in `--state-failed`), Browser actions. In the server browser, while you drive, your
  avatar with its control ring ends the row ("You are driving"). A page on this computer has no such mark: it would come
  and go with every click in and out of the page.
- The toolbar's own width decides the folds, a touch control counting half as wide again and Open in my browser and
  your avatar taking their own room first: under 580px the viewport chip
  moves into Browser actions; under 380px Forward and Console and network do too; under 300px Annotate,
  Screenshot and Open in my browser do too, and the address shrinks before anything runs under the panel's own buttons. Browser actions always holds New page, Screenshot, Close page… and Reset
  browser…, and in the desktop app the choice of This computer or Server browser.
- **Page tabs**, from two pages, sit under the head as chips: the page's title, a spinner while it loads, the unread
  stroke on a page opened since you looked, Close on the current tab and **+** for New page.
- **Driver row** under the head while someone else drives: their identity (a person's avatar with its control ring, the
  agent's logo or the Assistant's mark in `--state-working`), "The agent is driving", then **Take control** and, for
  your own Assistant, **Stop steps**. The page is ringed in the driver's colour. Notices sit in a row under it, an info
  icon or a red `CircleX` first, never over the page; the page scales down a little beside one rather than resizing.
- **Console and network** opens as a strip under the page; its rows tick to send them to the agent. **Empty:** "Open a
  page" with the listening ports in a card. Before a page: Checking, Starting, Browser paused, Browser connection lost
  and Browser unavailable, each with its own tile and the server's reason. A page smaller than its pane is centred,
  never enlarged.

### Terminal

The agent's terminal and the session's shells. Minimum 340px wide.

- **The panel head** is its one toolbar: tabs as chips (agent logo on the Agent tab and on agent-started shells,
  `+ Shell`); Find, Copy selection, Paste, Upload image and the text size, then **Terminal tools** with every one
  of them; then who controls it, by identity (a person's avatar with its control ring, or the agent's logo in
  `--state-working`): "You control" with **Release**, or "Bob Tran controls" with **Request control**
  ([motion.md](motion.md#control-bar)). Short of room, Upload, Paste, Copy and the size fold into the menu in that
  order, "You control" keeps its avatar only, `+ Shell` its icon, then Find folds too; the tabs scroll sideways with a
  fade at the hidden edge and keep the chosen one in view. xterm draws the terminal; only its chrome follows this system.
- Find floats at the top right of the output, and "No matches" turns red; reading recorded output shows **Back to
  live** `End` at its foot. Nothing ever resizes the grid. A wait is one pill on the terminal's fill: Starting the
  session's sandbox, Loading the latest state, Restoring terminal history.
- **States** in the head: Reconnecting (a spinner), Offline (`WifiOff`, red), Sandbox starting (the Starting mark),
  Closing / read-only (a lock). An Enhanced session has no agent tab: "No agent terminal" with Open shell.
- **Environment**, your own long-lived sandbox, is a page on the same terminal frame: its head holds Running (or
  Stopped) with "started 12m ago", **Stop…**, **Save environment** (ink) and a menu with Forward port and Reset to
  standard. The tab chips (`main` and up to six) and the terminal's tools share one head. A side column, from 896px of
  page, says what new sessions get. Stop is off while a save runs. The state line ends in an ellipsis rather than cut a
  word. On a phone the actions share the tabs' row, the tabs giving way and Stop keeping only its icon; Running or
  Stopped and its age lead the line under that, and the hint until the first save takes a line of its own.

### Files

The session's checkout as a tree and an editor. Minimum 260px wide. The same pieces make the **Files** page.

- **Tree** ([surfaces.md](surfaces.md#file-trees)): Go to file `⌘P` and Files | Search above it; a toolbar with
  Upload, New file, New folder, Download, Refresh, Collapse all and Open in editor; `+a -d` on files the session
  changed; a lock on credential files; the open file at weight 500, its row in `bg-selection` while no other row is
  selected.
- **Editor:** tabs (a preview tab in italics, a pencil while unsaved, which turns into the close button under the
  pointer), the path, Preview | Source | Changes, the viewer's own facts, Word wrap, Find, **Save** `⌘S`. CodeMirror
  draws the code. The Changes tab is this file's [file card](surfaces.md#code-and-diffs).
- **Files page:** a location picker (My files, a base branch, a live session with its status mark) at the right of
  the page toolbar; on a phone it fills that row. On a base branch the add actions are off with the reason in their
  tooltip, and Save becomes Commit….
- **States:** with no file open, a dashed drop zone for the folder the toolbar acts in; changed on disk, a warning
  callout with Compare; too large to open; closing a tab with unsaved edits asks first in an alert.

## New session

Write the task, pick agent, model, mode and workspace, launch.

- **Template:** a page of its own in the main panel (`&page=launch`), with the top tabs and the sidebar beside it, so
  it reads like the session it starts. Every way in opens it: **New session** and its `N` key, Resume new session
  draft, the palette's New session…, an empty board's New session, the tile picker, a waiting launch page, an agent's
  Run, Linear's Start session, a Needs you follow-up, text shared from another app, and Launch again when the last
  launch needs a task. While it is open, the sidebar's New session shows as the current place (`bg-selection`,
  `aria-current="page"`) and the phone's New session tab as the current tab: the page's own **Launch** is its one ink
  button. The page it was opened from stays mounted under it, hidden and inert with its side panel shut, answers no
  shortcut and never changes the address, so leaving finds that page as it was: typed text, scroll, open panels and
  choices. A launch or a link to another page lets it go.
- **Toolbar:** the 44px [toolbar](layout.md#toolbar) titled New session, with "`Esc` leaves and keeps the draft" as
  its quiet line on a fine pointer. Its actions are Cancel (Delete draft, `danger`, for a reopened draft) and Close
  (`X`); Close keeps a form with a task as a closed draft, which New session offers next time. A phone shows only
  Delete draft and Close, on their own row.
- **Panel:** one rounded panel up to 1000px wide: the task box, the stations on their route, then the notes. Offers
  sit above it. The window's size alone places it, `max(20px, 40dvh - 160px)` from the top (20px where the stations
  stack), so nothing that appears under the box moves it.
- **Heading:** "What should the agent do?" in `text-page-title`, centred, 24px above the box (16px on a phone). It is
  the page's second heading: the toolbar's New session is the `h1`. Once a launch has taken 200ms, the
  [checkpoints](chat.md#a-start) of its start take the heading's place, growing upward from it, so the box never
  moves; stacked, without their times. They scroll into view if they are out of it, and Launch and the route line dim to
  `--opacity-muted` with the rest of the panel. For an Enhanced session they stay until its agent has taken the task,
  or did not start; then the page hands over. Leaving before that, at any checkpoint, leaves the person where they
  went, with a toast that offers Open. A refused launch gives the heading back.
- **Field:** the [stream field](surfaces.md#stream-field) at full strength behind the column, parting around the box,
  under the toolbar and never over the sidebar or the page kept under New session. It is released from upstream each
  time the page opens while the box is already drawn and focused, and bends under a mouse pointer
  ([motion.md](motion.md#stream-field)). It fills the panel behind the scrolling column and parts around the empty
  box's place, so neither a longer task nor scrolling moves a line.
- **Above the box,** so nothing pushes the box from below: the newest closed draft as a neutral
  [callout](surfaces.md#banners-and-callouts) with Restore and Discard, the older ones behind "2 more closed drafts";
  a Linear issue or a Needs you follow-up offered while a draft is open ("Use ENG-9 instead", "Keep the draft"); text
  shared from another app ("Shared from another app: review it before launching", with its size
  and "Nothing runs until you choose Launch."), an image that cannot be attached, and a dictation notice.
- **Box:** the session chat's [composer](chat.md#the-composer), named Task, with "Describe the task" as its
  placeholder. The linked issue ("ENG-123 will be linked", with Unlink) and attached images sit as 30px chips above
  the text, which grows to 320px (120px on a phone) and then scrolls; shared text shows whole until it is edited. The
  tools row holds Attach (+, off outside Enhanced with the reason as its tooltip, so nothing moves), and at the
  trailing end the reason Launch is off ("A Background session needs a task.", "Loading agents…") in `text-ui-sm`
  `--text-muted`, which wraps rather than truncates, as a phone has no tooltip to read the rest, then Dictate and
  **Launch**: an ink Small button with its Enter keycap, its tooltip naming Enter and
  `⌘Enter`. Busy, Launch keeps its label and width, with a spinner in its keycap's place, and "Launching…" is only
  read out. Images dragged over the box show the composer's drop overlay.
- **Keys:** Enter launches whenever Launch is on, with no task too where the mode allows one, and Shift+Enter adds a
  line, as in a session's chat; a held Enter launches nothing. Enter in the branch name field launches too, and `⌘Enter`
  from anywhere on the page. On a touch screen Enter adds a line and the Launch button launches. An accepted launch
  hands the page over to the session ([motion.md](motion.md#launch-hand-off)); a refused one leaves it as it was, with
  the server's reason first among the notes. Esc goes back to the page New session was opened from, keeping the draft. Esc,
  Cancel, Delete draft and Close give focus back to what opened New session; the Resume new session draft row, which
  hides while the page shows, comes back as a new button that `data-launch-opener` finds.
- **Stations:** the options stand in three named groups (`LaunchStations`,
  `web/src/components/launch/launch-stations.tsx`): Where, Agent and Guardrails. Each is a `SectionLabel` over exactly
  three lines, 30px tall (44px on a coarse pointer) and 4px apart, each led by a 14px icon in `--icon-faint` in a 16px
  column, which names the line in place of a caption. A control that does not apply to the agent, mode or login leaves
  its place empty and its line stays, so the block keeps one height and nothing moves the box. Three equal columns
  16 to 24px apart (2.5% of the `chat` container) down to a 55em container, about 210px a station; under it, and at
  any width on a touch screen, the stations stack 16px apart beside the route's 16px lane, each line at most 384px wide
  so what ends it stays near what it belongs to. No line wraps: a short line lets words go first (`stationFold`,
  `web/src/components/launch/station-fold.ts`): the login's name, then the chosen mode's name, both sooner while Set
  up shows, the effort's name, the subsession agents' logos for their count, then that summary, the words of Add
  repos, and the starting point's "from" or "on" before its branch name; Subsessions and Limits keep their words in
  columns. New | Continue, sandbox access and permission prompts fold to their selects, and the agent rail holds fewer
  logos. Each choice takes the control for its kind ([controls.md](controls.md#match-the-control-to-the-choice)).
  - **Where:** the workspace's name as a pill, its picture as the line's icon (plain text with one workspace), with the machine as
    a pill at the line's end on a server with a joined machine; New |
    Continue, then the starting point as a pill ("from main", "on orders", "Continue #42") that opens Branches and
    pull requests, a sheet on a phone, the whole starting point in its tooltip; in New, the branch name field,
    "auto-named" until typed in and as wide as its code-font text, with Add repos and its count at the line's end.
  - **Agent:** the agents as a segmented control of their logos, off where they cannot launch; the chosen one adds its
    name in a place as wide as the longest, up to 96px, and each tooltip gives the name and its state ("Signed out",
    "Sign in after launch"). The rail holds as many as fit, the chosen one always, then the More pill (`Ellipsis`),
    counted by `railFit` (`web/src/components/launch/rail-fit.ts`) from widths that do not change with what the rail
    draws, so it never flips between two counts. The longest name's place holds only while every logo fits beside it;
    narrower, the chosen name takes its own width, then the other logos go into More one by one, and only a name that
    no longer fits alone gives way to its logo, alone beside More, its tooltip still naming it. More holds the agent
    list with every installed agent, custom (Server-defined, on the rail only while chosen) and Install more agents….
    Next, the model as a
    pill, "Agent default / Opus 4.5" until one is picked, whose popover searches, takes a typed id and refreshes the
    list, and at that line's end effort as [level bars](controls.md#levels) after the Effort gauge when the agent lists
    levels, so a longer model name never moves them. The model keeps "Agent default" whole; where the bars do not fit
    beside it, and always on a touch screen, effort is one pill, the bars drawn small to the chosen level and its name,
    whose list starts with Default. Last, the mode as a segmented control of its icons, the chosen one with its word; a
    mode the agent cannot run is off with the reason in its tooltip and in the notes, and Set up follows where setup
    fixes it. The Login pill (`KeyRound`) ends that line for Claude Code (Automatic or a login; the list ends with Add a
    login…) and for Codex with a private login (Default login or a login); where the mode switch leaves no room for
    Automatic, it is its key alone, the login in its tooltip.
  - **Guardrails:** sandbox access as a [level track](controls.md#levels): Isolated (`ShieldCheck`, safe), Default
    (plain), Root access (`TriangleAlert`, warning), each stop's meaning in its tooltip, with what the agent can still
    change; the track fills up to the chosen stop in its tone's soft fill, so it reads as how much access. Permission
    prompts as a segmented control: Ask me (safe) and Always allow (warning), after the default entry (Default or
    Auto-allow) unless your own setting chooses. The default entry takes the warning tone where it allows tool requests
    as Always allow does (Auto-allow, and Default in Background), plain otherwise. Its tooltip says in one line what the
    choice does, and its description is the whole sentence. The chosen value's tone colours its icon, its name in the
    dark theme, and the line's own icon (`Shield`, `MessagesSquare`). The Subsessions checkbox, the enabled
    subsession agents after it while it is on (two logos overlapping slightly, +N for the rest, `TriangleAlert` when one
    needs attention; their count on a shorter line, and on a shorter one still only Settings > Subsessions reaches
    them), and Session limits at the line's end:
    "Limits" or the limits set, in full in its tooltip. A Background session cannot start subsessions, and the notes say so.
- **Route line:** `RouteLine` (`web/src/components/launch/route-line.tsx`, `web/src/route-line.css`), decoration
  hidden from assistive technology that takes no pointer events: a 1px line in the stream field's colours at
  `--tone-strong`, with an 8px ring, a stop, at the start of each station above its name. In columns it crosses a 16px
  row above the stations, fading in 24px past the panel's leading edge, and turns up a quarter circle 48px short of
  the trailing end, under the middle of Launch, into the box; its last fifth is drawn twice, so it brightens as it
  arrives. Stacked, it runs down the lane, fading at both ends. Its motion is on
  [motion.md](motion.md#route-line).
- **Notes,** under the stations, as a drawer (`NotesDrawer`, `web/src/components/launch/launch-note.tsx`) that opens
  downward only, so the box never moves. Closed, it is one line, 30px (44px on a touch screen), only while there is a
  note: the most urgent note's sign, its first short sentence cut at a whole word, that note's likeliest action as a
  card-size secondary button (Retry, Sign in, Set up, Clear, its full name in its tooltip), "+2" when more wait, and
  a chevron. The line is the toggle, named "Notes: 3"; a fact alone reads in `--text-muted` with no count. A press
  opens every note in full with the collapsible glide (at once under reduced motion); Esc inside closes it and stays
  on the page. Urgency is one order the line and the list share: failures (the refused launch, read errors), then
  warnings (a signed-out agent or login, an agent that cannot launch, a mode refusal with no Set up, a fork, saved
  defaults not used), then facts (Billed per use, the login's lines, the starting point, the last session). A note
  arriving while it is closed only changes the line; a failure there is still read out as an alert. A note is a 14px
  sign in its tone (`CircleX` failed, `TriangleAlert` warning, `Info` in `--icon-faint` for a fact), the sentence in
  `text-ui-sm` `--text`, the detail under it in `--text-muted` (a login's problem in code font), and its action at the
  trailing end (`LaunchNote`). The starting point's note names a branch another live session uses, a fork's risk or
  "Separate checkout. No automatic push.", then a pull request's head → target in code font. Billed per use names
  the selected login with `Coins`.
- **Leaving:** Esc, an action that goes to another page (Set up an agent, Add a workspace, Open workspace settings) or
  a launch in flight keeps the form as the current draft. Leaving by any other way (a tab, the sidebar, Back) keeps a
  form with a task, images, dictation or a launch in flight, and drops a blank one, remembering the agent, mode and
  model. A kept draft stays mounted, images and a launch in flight included; **Resume new session draft** (`FilePen`)
  then takes its own line under New session in the sidebar, or sits beside it in the top bar.
- **Launched:** the new session, or the waiting launch, takes the page's place, so Back from it returns to where New
  session was opened. A refused launch stays on the page and opens the notes drawer at once, with the server's words in
  a failed callout first among the notes, read out as an alert and scrolled into view,
  the setup script's output, the adopt command, Sign in again for a signed-out login, or the sessions that hold a
  sandbox with Free sandbox; the draft is kept.
- **Waiting launch page:** a launch the server keeps until it has room opens its own page: a soft-filled block
  (`rounded-card`, `bg-state-paused-soft`, `bg-state-failed-soft` once it ended) with its state, the task, when it
  gives up, the awake sessions with Sleep now, and Cancel launch.

## Agents

Which agent CLIs are installed and ready, which need a sign-in, and the defaults New session uses.

- **Template:** [List and detail](layout.md#page-templates), the list in the [page column](layout.md#widths). Toolbar:
  **Compare modes** and **Add agent…**; the counts are the installed heading in the page, not a toolbar line. Sections
  stand 32px apart.
- **Installed:** a heading that counts the agents ("2 ready to run / 1 needs sign-in", "Sign-in in progress",
  "Installed"), at one size in every state, after its status mark; then one [card](surfaces.md#cards) of rows divided
  by `--seam` lines. A row, left to right: the [logo](status-identity.md#agent-logos) in colour on a 28px
  [icon tile](surfaces.md#icon-tiles-and-wells), the name, the [state badge](status-identity.md#state-badge), the
  default mode as a quiet select, the main action as a Small button (Run, Sign in, Sign in again, Log in; a
  `secondary` See why where the server signs the agent in nowhere) and `⋯` (Set up again; Remove… in
  `--state-failed`). A signed-out login's real error sits under the row, indented to the name, in code and in full.
- **Badges:** Ready, Installed and Login found are Done; Sign-in in progress is Working; No login found, Signed out,
  Sign-in refused and Needs attention (a plan limit, Automatic off, a read error) are warning tags.
- **Under a row**, indented to the name: Claude Code's logins line ("Uses work", **N logins**),
  Codex's default and private logins, the default login's [meters](surfaces.md#loading), a limit line, and **Switch
  account**, **Add named login** and **Add private login** as ghost Small buttons; then its notices: a running
  sign-in as a working callout, a failed login read with Retry.
- **Columns:** from 704px of list every row shares them: tile, name, badge (136px), mode (136px), action (128px),
  `⋯`. Narrower, the badge and mode move to a second line under the name.
- **More agents** (**Available agents**, listed first, before any install): the same card and rows with "Standard /
  Enhanced" and **Set up**; on a dashboard that cannot install, the `cloudfield agent add <name>` command. Before any
  install the first **Set up** is the page's ink button. A quiet **More agents** link beside the installed heading
  jumps to it.
- **Agent settings:** the heading, "Shared by all your agents.", and a card of three [folds](surfaces.md#folds): Git
  identity, GitHub, Agent config files. Connect GitHub and Copy prompt are `secondary`: neither is the page's main
  action.
- **Logins:** **N logins** opens Claude Code's logins (**N private logins**, Codex's) beside the list from 900px of
  page, in half the page up to 640px after a `--seam` line, its 44px head sticking while it scrolls; below 900px they
  open as a full page with **All agents**. The row whose logins are open takes `bg-selection`. A login row: its rank,
  the name, a Used by default badge, **Move up** and **Move down**, `⋯` (Rename, Remove); kind and account on one line;
  on the default login, that it cannot be renamed or removed; meters, the Automatic [switch](forms.md#switches) and
  its sign-in action. Above the list, one line of help with How logins work. Automatic picks the first eligible login
  for a new session when you don't name one. A usage limit never changes that choice.
- **Meters** read the share used ("42% used") over the reset time, in `--state-warning` from 80%. A login has one for
  every window its plan reports, each model's own included; the agent's row shows the 5 hour and 7 day ones alone.
- **Set up** is a page of numbered steps (how sessions show it, install, sign in, finish); a step that is done takes
  the Check mark in place of its number, and the one ink button sits in the first step that still needs something.
  A sign-in or install that runs in a terminal opens it under its step, from 200px tall, with its grip on the bottom
  edge: the hint and the state in one line above it, Check now and Cancel below. The mode choice is two [choice cards](forms.md#radios-and-choice-cards) with a
  still preview each. Where Set up suggests Enhanced, its card comes first with a Recommended tag, one line above the
  cards says why, and choosing Standard shows a warning [callout](surfaces.md#banners-and-callouts) under them that
  lists what it leaves out, with **Use Enhanced**. A running install is a well: a head with a spinner, the phase, one
  line on how long it can take and what comes next, the bytes received and the elapsed time, over 192px of its output
  in code. It folds to "Installed in 1m 28s" after a success and stays open under the failed callout after a failure.
- **Sign-in dialog:** 640px, a [step bar](surfaces.md#steps) (Name, Sign in, Done), a spinner beside every wait, the
  sign-in link and Paste code in a well over the terminal. Where the server keeps a default sign-in out of the
  dashboard, the dialog and Set up show the `cloudfield agent login <agent>` command in a code well with Copy, or the
  server's reason in a Needs you callout, and nothing starts.
- **States:** loading is a skeleton of the card; a failed list read is a failed callout with Retry above Agent
  settings, or at the top of the logins while they are open; no agents is the empty state with **Add agent…**.

## Activity

The workspace's log: what happened, and who did it.

- **Template:** Single list. The page title, then a controls row: **Filter** (Show, session, member, and workspace
  when there are several) whose chosen values stay in the row as removable chips
  ([controls.md](controls.md#filtering-a-list)). Raw events is the one item of the toolbar's `⋯` menu. **Agent
  messages** is a choice of Show: it puts the search field first in the row, narrows by sender, recipient and thread,
  and counts what the search keeps ("12 of 40").
- **Feed:** newest first, rows divided by `--seam`: the time (relative, the exact time on hover), a 24px tile (the
  member who acted, else the session's agent logo, or the server icon for an event of neither; an icon for an agent
  message's kind), the sentence after the state's mark, and the session under it as a quiet link with its full name on
  hover. A raw row shows the event type in code and its payload.
- **States:** a skeleton of eight rows in the same grid; a failed read is a failed callout with Retry above the list;
  **Load older** and the page-budget note end the list.
- **Empty** says what appears here ("Nothing here yet"); with a filter it is the no-match state in
  [controls.md](controls.md#filtering-a-list): "No events match" with **Clear filters**.

## Insights and Usage

How sessions ended, what they cost, where the time went, and whether the server is healthy.

- **Template:** Dashboard of tiles. Toolbar: **Insights**, the view switch **Activity** | **System** (icons only on a
  phone), then at its right the workspace select on Activity, or the time range **5m** | **15m** | **1h** on System.
- **Activity:** **My statistics** and **Team statistics**, each three stat tiles over "Sessions ended per day": one
  stacked bar per day (Done, Failed with its stripe, Abandoned), its total on top and each part's count inside it where
  it fits, a dashed scale of three lines and a legend that counts each outcome; the team's chart switches **By
  outcome** | **By member**, and By member swaps the legend for the members and their counts. Short of room the chart's
  head stacks on purpose: the legend takes the line under the summary, never beside it by length. Below them, for your
  sessions: **Finished work** as a table (two-line rows when the column is narrow), **Last 26 weeks** beside **Time**,
  **By workspace** and **By agent** (one split bar per row and the Launched, Finished and Failed counts), and the
  **Usage** fold, whose head shows the cost floor ("at least $4.12 / 90K in, 10K out").
- **System:** **Server** with its status at the right ("Live / every 5 s", "Paused while this tab is hidden", or the
  poll's real error), six stat tiles with trends (five fill the grid when the server reports no pressure);
  **Resources by session** with CPU | Memory: CPU is the share in use, one bar split by sandbox, a key whose sandboxes
  filter the ranked rows, and Everything else; Memory is one dot per sandbox piled over the memory it uses, scaled to
  the largest sandbox and never to the server, whose ranges filter the same rows; the rows scroll in their own window.
  **History**; **Storage**: Disk, Sessions by size (a treemap whose blocks open their session, one gray strip for those
  too small to press, and a closed list the strip filters), Docker storage, Container
  writable layers and Largest storage owners, long notes folded under "How it works".
- **States:** skeletons in the shape of the tiles; a failed poll keeps the last figures at `--opacity-muted` beside
  the error; a server too old for a view says so in a neutral notice. Limits from 80% take `--state-warning`.
- **Usage** (Settings > Usage): for your agent logins, a pace chart for each window (5-hour, weekly) to its limit and
  reset, under one verdict ("At this pace, Claude runs out of its 5-hour window around 15:45").

## Memory

Team memory: the notes agents and people write, and what the next session gets.

- **Template:** List and detail. Crumbs start with the workspace (a select when the member reaches several). Views
  **Notes** (with its count), **Map**, **Next session** (a ring of how full the brief is; **Team brief** while Knowledge
  is on) and **Knowledge** (only while the workspace has it on). Actions: **Assistant memory** (opens Settings > Memory),
  **Add note**, or **Write rule** / **Propose rule** on Knowledge, then the side panel toggle.
- **Notes:** search, Show **All / Pinned / Superseded** with counts, **Filter** (Kind; Where it came from: Agent notes,
  Typed by people, Answers, Session reports) whose choices stay as removable chips, and **Group** by Kind, File or
  Newest first. Notes sit in [folds](surfaces.md#folds), pinned first; while searching, one fold of best matches. A
  row: the kind icon (left out inside a kind's fold), title, PR and Superseded tags, where it came from ("Claude Code
  note", "Your answer", "Typed by Bob") with the agent's logo, the author's avatar, age, and a visible pin button. A
  read that stops at 100 says so in one line at the list's end. **Newest first** reads every note instead, 48 to a
  page, with **Newer**, **Jump to date** and **Older** under the list. On a phone the workspace select sits above the
  controls, since the crumbs drop. The controls keep one line: short of room Filter and Group keep their icon and drop
  their words (Group's name and tooltip keep the chosen grouping), and a phone gives the search a line of its own.
- **Side panel:** with no note open, what the next session gets: the brief size, its pins (each opens its note) and
  recent sessions. An open note shows its kind, title and text; Pin (a split button: for every new session, or for me
  only) or Unpin, Replace…, Remove with a 5-second Undo toast; its facts (In briefs with what a pin would cost, author,
  commit, pull request, files, written, ID with Copy); Where it came from; History; Related.
- **Add note** and **Replace…** open a 640px dialog: Kind, Title, Details, Files, Only for my sessions' briefs, Pin.
- **Map:** the sessions and people notes came from in a middle column, notes clustered by the place in the repository
  they cite (or by kind) on both sides, five to a cluster before "n more", and a line from each note to its source.
  Pointing at a source lights its notes; search dims what does not match. Under 560px the sources stack above the
  clusters, without lines. Its count says "9 notes from 5 sources", and "9 notes" when the row is short, the source
  column naming the sources. **Next session:** the brief under a budget
  bar ("642 of 3,072 bytes") split into its parts with each pin budget, then Readable or Exact text; the side panel
  lists notes not pinned yet with what each pin costs.
- **Knowledge:** a summary line ("2 rules / 1 directive / 0 proposals"), then folds Proposals, Directives and Rules,
  each with its one line; a rule's actions stay on its row. Write rule opens a dialog.
- **Empty:** "No notes yet", Add the first note, and a How it works fold with the CLI command.
- What the Assistant keeps about you is Assistant memory, in Settings > Memory ([wording.md](wording.md#glossary)).

## Automations

Templates: reusable tasks launched by hand, on a schedule or by another tool's web request.

- **Template:** List and detail ([layout.md](layout.md#page-templates)). The toolbar reads "project / Automations" and
  holds **New template**. A line under the title ties the page to what it lists: "Templates your agents launch by hand,
  on a schedule or when another tool asks." The controls row holds the search, All / On web request / Scheduled / By
  hand as a segmented control with a count on each (On web request only once a tool is connected), and "3 of 9" while
  either narrows the list.
- **Trigger on web request:** above the controls row, one 72px tile per tool: its [logo or
  name](status-identity.md#tool-logos), then **Connect** in the accent, "Waiting for a request", "1 template" with a check
  once a request has arrived, or "Finish setup" as a [warning](foundations.md#warning). Five to a row, three in a
  narrow column, two on a phone; the last tile takes the room left and says what qualifies. The tiles hold their place
  while the list loads. A list that cannot be read, or a server no tool can reach, says so in place of the tiles. A
  member who may not launch does not get the section.
- **Card:** the templates are cards in a grid of at most three columns. A card holds the agent's logo in colour and the
  name, on two lines at most, with the mode at the right; the task in two lines with its blanks as chips (a value in
  `--accent-text` on its soft fill, an empty blank outlined); then when it launches next and the schedule in words
  ("Launches tomorrow / Mondays at 06:00 Europe/Berlin"; a narrow card cuts the rule), the tools that launch it with
  when the last request came, or "By hand". The whole card is one option of the list: a click or the arrow keys open it
  in the side panel, and the selected card takes `bg-selection`.
- **Side panel:** the agent and mode, the name in `text-title`, "Saved 3 weeks ago"; **Edit** and `⋯` (Duplicate…,
  Delete…); "Launches when", a list with a row for each tool and the schedule ("Mondays at 06:00 Europe/Berlin,
  launches tomorrow"), each opening its dialog, over **Connect tool…** and, until there is a schedule, **Add
  schedule…**; the task in a well: "Task" with one 8 by 4px stroke per blank (`--accent-mark` once filled,
  `--control-border` before) and "1 of 2 filled", the sentence with a field at each blank, the Preview, the status line
  (the token estimate, the focused blank's default, "Fill 1 more to launch", "Copied to clipboard"), **Copy** and
  **Launch**, which stay at the panel's bottom edge while a long task scrolls; then, where a tool launches it, "Recent
  requests", five rows and **Show 3 more**: the problem's title, which opens its session, the session's state badge or
  what became of the request, "seen 14 times", the time, and a link to the problem in the tool; then the facts: Model,
  Effort, Sandbox access when it is not Default, Budget ("a hint, not a cap").
- **Dialogs:** New, Edit and Duplicate template: Name, Task, the default of each parameter, Agent with its logo, Mode
  as a segmented control with its line, Model, Effort and Sandbox access as New session shows it. Schedule: Repeats
  (Daily, Weekly, Monthly, Cron) as a segmented control, days as checkboxes, a time and a time zone, the rule it saves
  and, once saved, the next launch in your own time; **Unschedule** beside **Schedule**. Delete is an alert. A
  connected tool's tile opens its connections, each with its state, and **Connect another template**; any other opens
  on the template to pick, none chosen, with its task in a well over what the task decides and who can put words in a
  request, and **Connect**. Then that tool's own steps, numbered, each value with **Copy**, a key behind dots that Copy
  takes whole, with "Copy the key now. It is not shown again."; a line that listens for the first request and turns to
  "Connected" when it arrives; the hourly limit. The main button is **Save** while a secret or limit is typed, **Finish
  later** (secondary) while the secret is missing, else **Done**. **New key…** and **Disconnect…** confirm in a
  [popover](surfaces.md#popovers). Another member's connection shows whose it is and, to an admin, **Make it mine**
  with what that stops.
- **Empty:** "No templates yet", one line, **New template**.
- **Phone:** the same search and filter over the templates as rows; a template opens as its own page with
  **Automations** to go back. A row names the tools that launch it, or says "Finish setup".

## Members

Who is on the server and what each may do; invitations; workspaces.

- **Template:** List and detail. Toolbar: **Invite member** (ink). A title and one line (non-super-admins read who
  they see instead); for admins a stat strip: Members with how many are online, Needs an admin (peach for a super
  admin while someone waits) and Invitations with how many expire within a day. On a phone the cells sit two to a
  row. A team of one sees no strip, only Invite your team.
- **Table** ([surfaces.md](surfaces.md#tables)): Member, Role, Workspaces, Devices;
  groups Needs an admin (tailnet sign-ins waiting for a GitHub account), Members, Invited. Role is a quiet select
  with each role's icon and one line. A member with no GitHub account sits first in Members, with a "Can't sign in"
  tag and Attach under the name; their devices stay in Devices. Devices unfold under the row. Remove is a ghost icon
  button at the row's end, faint until the row is hovered. The Workspaces column closes for a viewer who can neither
  see nor change anyone's. The table wraps to two-line rows by its own width (under 50rem), not the window's, so an open sidebar or
  Assistant never pushes a column out of the card.
- **Invited rows:** a mail tile, who, "expires in 6 days / invited by you" (wrapping, never cut), role, workspaces,
  then Copy link when the link is known or New link (its tooltip says the old link stops working) and Revoke.
- **Invite** is a 640px dialog: the field with a Username / Email switch at the right end of its label row, role as
  four choice cards two to a row, workspaces; the result gives the link with Copy link, Invite another and Done.
- **Attach a GitHub account** is two numbered steps: the username, then the command that appears once it is valid.
- **Workspaces** (Manage workspaces): one table card of workspaces with the
  [workspace icon](status-identity.md#workspace-icons), name, Current, "on main, you own it", the budget as spent of
  limit over a meter, then Access…, Settings and Open. Under 44rem of card the rows wrap and Budget hides.
- **Workspace settings** use the settings page shape: Repository, Sessions (branch prefix, messages to others'
  sessions, subsessions), Environment, Team and budget, Danger zone. The toolbar reads Manage workspaces / the
  workspace's name, and the page title is Workspace settings. From the warning threshold on, the budget row leads
  with the warning icon.
- **Workspace dialogs:** Workspace settings and the budget are 480px forms; Questions is a checkbox, since Save
  confirms the form, and the budget dialog opens on the current budget with Clear budget at the footer's leading end.
  Add GitHub repository and Import repository are 640px: what was chosen or found sits in a well of label and value
  rows, Advanced folds under the choice, the source's authentication is a segmented control, a deploy key is a code
  well with Copy, and a failure or an unconfirmed result is a callout with the server's words. Help past one line
  folds under How it works; who sees the imported code and the host-key check stay on the surface.
- **Profile** (account menu, then Profile) is a dialog: your avatar, name and role under the title, then Display name,
  Picture, Colour, Git identity and Sign-ins, each shown only when the server offers it.
  - **Picture**, on a server that fetches GitHub pictures: your 40px avatar, one line (from GitHub, or none yet) and
    **Refresh from GitHub** (secondary), busy while it asks; GitHub's error shows word for word under it.
  - **Colour**, on a server that draws colours: two [choice cards](forms.md#radios-and-choice-cards), **Automatic, from
    your picture** (the default; it shows your avatar and the drawn colour's swatch) and **Choose your own**. Choosing
    your own opens, inside its card, six suggested swatches, each 3:1 on every surface of both themes, and **Any
    colour**, the system colour picker, which sends once it closes. Picking a swatch or a colour sends it at once; going back to Automatic
    asks the server to draw again. Both show before the server answers and go back, with its error, when refused.
  - On a server that draws one colour and fetches no pictures, Colour is a row of six swatches and Picture is absent.

## Linear

The open Linear issues assigned to you, each a session away. The tab shows while Linear is connected.

- **Template:** Single list, in the [page column](layout.md#widths). Title "Linear" and one line, "Open
  issues assigned to you in Acme". The controls row holds Search issues (248px) and the Team filter as a quiet select.
- **Table:** the head counts the issues ("3 open issues"), then Status, Team and Updated. A 44px row holds the
  identifier in `text-muted` and the title, Linear's own status glyph and name in a neutral tag (never a session
  state's colour), the team key, the compact age, then Start session, or Open session with the still Working mark while
  a linked session is live, and Open in Linear. Under 52rem of table a row wraps, and so does its title.
- **States:** loading shows skeleton rows after 200ms, and the rows on screen stay while a search reads. A search or
  team that matches nothing says "No issues match" with Clear filters; no issue at all says "No open issues". Without
  a key a needs-you callout says "Linear is not connected" and "Save a personal API key in Settings > Connections >
  Linear." with Open Linear settings, and the controls row hides. A refused key is a failed callout with Linear's
  error, Open Linear settings (ink) and Retry; any other failed read keeps the real error with Retry first. A failed
  team list has its own callout with Retry.

## Settings

Many small choices, grouped by whose they are: You, This computer, Server.

- **Template:** Settings ([layout.md](layout.md#page-templates)). The toolbar reads Settings / the open page, and the
  Settings crumb goes back to the first page. Its own navigation sits inside the main panel beside the content: Search
  settings (`/`), then the pages in the groups You, This computer and Server. Entries that live on another page
  (Members, Workspace settings, Session branch prefix) appear only in search and open that page.
- **A page:** title and one line, then sections: a heading, an optional scope and line, a card of rows
  ([layout.md](layout.md#page-templates)).
- **Controls by job:** a setting that applies at once is a [switch](forms.md#switches); one of a few short options is
  a [segmented control](controls.md#segmented-controls) (Theme with its icons, Text size); options that each need a
  sentence are [choice cards](forms.md#radios-and-choice-cards) (How often, Automatic updates, Release channel, a
  machine's New sessions, the Assistant's level). A choice that widens what runs without you (Let the assistant act without
  asking, As soon as released, Nightly) confirms in a dialog first; Clear defaults, Revoke, Lift restriction and
  Remove machine confirm too.
- **States:** a read in progress says so in the row's help; a failed read shows the server's error where it happened,
  with Try again; a failed save shows its error under its row and the control shows what the server holds.
- **Wording:** at most one help line per row. How a setting behaves, what it covers and its edge cases sit in a
  "How it works" fold under the row ([wording.md](wording.md#where-detail-goes)); the consequence of a risky choice
  stays on the surface.
- Rules, Memory, Watches and Machines keep their own lists inside the page; a rule's history and a watch's detail open
  in a dialog.
- **Sync** (This computer): Mirroring shows the Working mark and its word; a conflict pauses it, shown by the Pause
  mark and a warning callout; a refused start is a failed callout with Force.

## Onboarding

From sign-in to a first session.

- **Outside the app:** sign-in, server choice and every blocking state share the
  [frame outside the app](layout.md#outside-the-app).
- **Sign in** with GitHub; the device code shows one character per slot, inline boxes that select and copy as one
  string, with **Copy code** and **Open sign-in page**. Your servers lists each server with its role and state, tagged Invited or Current; a trust check shows the server ID
  before **Trust and join**. Cannot reach the server names what failed, with **Retry connection**, other saved servers
  and the raw error; Update required gives the server's words, **Update now** and the terminal command,
  or updates by itself.
- **Wizard:** a step bar (Repository, Agent, First session) with a [result line](surfaces.md#steps) under each step,
  clickable once reached. Each step has its title in `text-page-title`, one lead line, the body, and a sticky footer:
  Go to board at the start of First session, then Back, then the step's main action, whose tooltip says why when it
  cannot act. On Agent the main action is Skip for now until an agent is ready, then Continue. A sub-screen (an
  agent's set-up, Add agent, Connect GitHub) shows the crumb "Agent / Claude Code" over it. **Ask the Assistant**
  sits in the toolbar.
- **Server too old:** a Needs you [banner](surfaces.md#banners-and-callouts) under the top bar with the update command
  and **Continue anyway**, remembered per pair of versions.
- **Updating with unsent work:** a banner in the same place, working and then info, with **Restart now**.
- **Splash:** the [launch splash](motion.md#launch-splash) lands on the sign-in screen; a failed script shows Reload.

## The Assistant

Cloudfield's own chat helper: it reads sessions and acts for you, with your approval.

- **Template:** an inset panel at the right of any page, 400px at first, 320 to 640px by its left edge; it floats over
  a page that would keep under 560px and is a full-width sheet on a phone. **Assistant** in the sidebar or `⌘⇧Space`
  opens it. Its mark is lucide Sparkles ([status-identity.md](status-identity.md#the-assistant)).
- **Header:** the mark in a 20px tile, "Assistant", a [state badge](status-identity.md#state-badge) (Ready takes the
  answered mark; Waiting for you whenever a card or request waits; folded under 380px of panel, 480px under a finger,
  its word then in a tooltip), the agent's name beside it in `text-icon-faint`; the two take only the room the title
  and buttons leave, the name truncating first. Then Actions, Temporary chat (pressed while on), New conversation, a
  1px `--seam` divider and Close, so Close stands apart.
- **Notices:** one [callout](surfaces.md#banners-and-callouts) per problem under the header: a refused or unreadable
  conversation (failed), approvals held (Needs you), acting without asking (warning, with Change in Settings), expired
  history (neutral). A stream that is not live is a 30px pill over the end of the conversation (Reconnecting…,
  Offline. Retrying… with `WifiOff`).
- **Conversation:** your messages and the Assistant's turns as a session's chat draws them. What it did follows its
  turn as [cards](surfaces.md#cards): the status mark, the summary, the time; the state and who approved it in the
  state's colour; then Open, Undo or Retry where they apply, and Details, a fold. Reads fold into one line ("Read 3
  sessions / 1 failed"). Rules, memory, recommendations, orders and open buttons are cards on the answers' left edge;
  prompts that wait or never reached the conversation are wells at its end.
- **Dock and composer:** waiting approval cards and the Assistant's own requests stack above the composer, with a count
  sentence over two or more ([chat.md](chat.md#the-dock)). The composer is one `rounded-composer` box on `shadow-card`,
  ringed with focus as a [text field](forms.md) is (a 1px `--text` ring at `--field-focus-ring`):
  [input chips](controls.md#input-chips) for what the message carries ("Page Home") and Inspect, the text box, then
  Dictate, Stop during a turn, and Send, a 30px ink square named Queue during a turn. Temporary chat adds one line
  above the box. A failed Assistant shows its callout with Retry where the composer was, under any waiting cards.
- **First open:** "Set up the Assistant" over the agents as an [inset list](surfaces.md#inset-list) (logo in colour,
  why it is not ready, Sign in). Once signed in, "How should your assistant act?" stands where the conversation will:
  Ask before acting (ink, Recommended) and Act without asking, its warning on screen with `TriangleAlert`.
- **Empty conversation:** the [empty state](surfaces.md#empty-states)'s circle with Sparkles, "What should I do?", one
  line on what it asks before doing, the account check (a check for the same account, a warning for another), up to
  four suggestion chips with an icon each, the page's own first (a chip fills the box and never sends), and the
  shortcut in a keycap.

## The status pill

How many sessions need you, failed and are working, from any page, and a panel to answer what needs you without
leaving it. It sits at the far right of every toolbar ([layout.md](layout.md#toolbar)).

- **The pill:** a 28px `rounded-full` ghost button with a `--seam` ring, 5px before its first segment and 8px after
  its 12px chevron. Its segments are [state badges](status-identity.md#state-badge), most urgent first: "2 need you"
  (Needs you, the only peach in it), "1 failed" (Failed), "3 working" (Working); a segment at zero is not drawn. With
  nothing to count it is the Zz mark and "All quiet" in `text-muted`; before the sessions list has loaded it is an
  empty mark, named "Loading sessions". Compact (a toolbar under 880px, the session's tile strip, a phone) keeps the
  numbers and drops the words, which stay in its name and tooltip. The session's tile strip and a phone page head,
  which share their row with tabs or the workspace switcher, keep only the most urgent count.
- **Its numbers** come from the sidebar's groups: the [Needs you count](status-identity.md#needs-you-count) (the
  Needs you group, mentions included, and the Assistant's waiting cards), the same number the Needs you tab, the Needs you page and the
  app badge show; the failures among it (a session that failed and that nobody has opened; one a server restart ended
  needs you but did not fail), so failed is a part of need you, never added to it; the Working group, which follows
  the workspace and owner filter as the sidebar does. The Needs you segment pops as it rises; every other number
  changes at once.
- **Arrivals:** when a session starts needing you, fails or finishes, a flag hangs 6px under the pill for 6s: its
  mark, what happened in `text-text` 500 (Needs you, Failed or Finished), then its title in `text-muted`;
  `bg-raised`, `rounded-control`, `shadow-overlay`, at most 320px. It never takes the pointer or focus, so the toolbar
  never moves, and a polite live region reads "Title: what happened" once. The most urgent of a burst shows. A phone
  draws no flag: its pill sits mid-bar, where the flag would run off the screen. Toasts stay as they are.
- **The panel** opens from the pill or `⌘J` (`Alt+J` on Windows and Linux) as a [popover](surfaces.md#popovers),
  480px wide at most and aligned to the pill's right edge; on a phone it is a [bottom sheet](surfaces.md#sheets).
  Sections in `text-eyebrow` with their count, 16px apart: **Needs you**, the same cards as the
  [Needs you](#needs-you) page, answered in place, with **Mentions** and **Approvals** under the page's own heads; **Working**, rows with the status mark, the title, the to-dos done
  ("2/3") where the agent reports them and the age; **Since you looked**, the sessions in Finished and Finished: review
  that nobody has opened, each with **Open**. A sticky footer over a `--seam` line holds **Open Needs
  you**, **Open Home** and "⌘J opens this anywhere". A refused answer stays as a callout until dismissed, as on
  Needs you, even once its question has left the list. With nothing in it the panel is the "All quiet" empty state;
  before the sessions list has loaded it is a skeleton, or the error that stopped the load.
- **Keys and focus:** opening moves focus into the panel; `Esc` closes it and returns focus to the pill; every
  navigation closes it, one to the page already on screen too.
- **Cost:** the pill reads its own small store, so a change to the app's store that leaves its numbers alone does not
  render it. One watcher in the shell reads the sessions list for every pill. No timer runs while nothing arrives.

## Command palette and other overlays

- **Command palette** ([layout.md](layout.md#command-palette)): results are [command items](controls.md#command-items).
  Typed text always offers "Ask the Assistant" and "Start a session".
- **Keyboard shortcuts** (`?`): a dialog 820px wide and at most 660px tall, the one dialog wider than 640px, since its
  rows need two columns. Each row is the action in `text-ui` `text-text` with its keycaps at the trailing end, rows
  divided by `--seam` lines under a sticky eyebrow per group. A group whose keys answer only somewhere particular
  says where under its eyebrow ("On a line number that has focus"); two keys for one action share a row.
  A filter that matches key names too; on the left a list of groups with their counts that jumps to each; rows
  of [keycaps](controls.md#keycaps), the words "then" and "or" between them; a platform switch, and the Single-key
  shortcuts switch in its footer.
- **Banners** ([surfaces.md](surfaces.md#banners-and-callouts)): Update now confirms in a fold under the button that
  says how many sessions are active. **Toasts**: [surfaces.md](surfaces.md#toasts).
- **Hover cards** ([controls.md](controls.md#hover-cards)): a session row's card docks to its row; an owner avatar opens
  a member card (role, presence, sessions, "Show only Bob's sessions").
- **Session menu:** Open, Open to the side; Pause, Send a message, Forward a port, Watch; Mark complete, Pull branch;
  Hand off (a submenu), Protect; the closing verbs last, Kill and Delete in `--state-failed` (`#f38ba8`).
- **Close session** ([surfaces.md](surfaces.md#dialogs)) offers its outcomes as rows and one button named after the
  pick; with warnings nothing is preselected and the button reads "Pick an outcome".

## Phone layout

Under 768px of window ([layout.md](layout.md#phone)). Each screen does one job, actions in the thumb zone.

- **Sessions:** List | Lanes beside the title; the sidebar's groups and rows at full width, each row's common action
  at rest as a Small button with its word ([layout.md](layout.md#session-rows)). Every other action is in the session's
  menu once it is open.
- **A session:** a compact header (back, title, state, agent and mode, the main action, menu); the views as one tab row
  that scrolls sideways (Chat, Changes, Terminal, Trace, Files, Browser), Details in the menu; the pinned composer
  under a request when one waits: its shelf (to-dos, subagents and files as icon and number, then Interrupt), the box
  with its tools on one line of icons, and its tray (the branch, the sandbox's meters folded as far as the width
  needs: bars without words, then one mark, then none; Review).
- **Needs you:** the same list, full width; the answer rows and buttons grow to 44px, keycaps hide, and the reply
  field stays above the keyboard.
- **New session:** the same page: the box first, the stations stacked beside the route scrolling under it;
  the tab bar hides while the keyboard is up, so the box and Launch stay in sight.
