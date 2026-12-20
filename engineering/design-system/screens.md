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
  as first crumb, the view switch (Board, List, Map, Lanes), the owner filter.
- **Summary row**, 12px under the toolbar and shared by every view: the Needs you and failed counts as
  [filter chips](controls.md#filter-chips) with a chevron ("4 need you", "1 failed") that open what they count,
  "3 working / 1 paused" in `text-ui-sm` `text-muted`, the `U` keycap with "next that needs you", then the view's own
  options at the trailing end. It is Home's own row, not a frame status bar.
- **Board:** columns Needs you, Working, Finished, 12px under the summary row and 8px apart; every column folds. A
  [card](surfaces.md#cards): agent logo and title (two lines at most); what it asks or does, the live step shimmering;
  the [state badge](status-identity.md#state-badge) only where it adds to the column, age, `+a -d`, the owner's avatar
  when not yours, and one visible action.
- **A column** is a well of `--chrome` inside the main panel ([foundations.md](foundations.md#surfaces)): 18px radius
  (the card's 14px plus its 4px inset), padding 3px 4px 4px, a 1px inner ring of `--text` at 3%; its cards sit 6px
  apart. A 34px head holds a 28px fold button with the column's status mark, its name as a `text-eyebrow` in
  `text-muted` and its count (the Needs you count in peach), then a `⋯` menu on Finished. Finished holds sub-groups
  under `text-ui-xs` `--icon-faint` labels with counts: Failed (failed and interrupted), To review (Finished: review),
  Done (the rest). Its foot holds 26px `quiet` buttons: "Show older (12)" and "Show archived (4)". A folded column is 42px
  wide, its name running down it. An empty column says what lands there, with no button.
- **The action** is the card's one action from [Actions by state](status-identity.md#actions-by-state). Only Answer and
  Reply act inside Home; the side panel's preview answers the [request card](chat.md#request-cards) in place, in its
  expanded layout.
- **List** is grouped two-line rows, actions visible at rest. **Map** draws owner frames of session trees; live updates
  never move a node or reset the camera. **Lanes** draws one [lane](surfaces.md#lanes) per session on a time axis.
- **States:** While you were away tops the board only when something happened since the last visit, one row and one
  action per event; Got it folds it. First run shows one start, a setup check and three suggested tasks, without view
  switch or owner filter. Offline is one [banner](surfaces.md#banners-and-callouts) with the real error.

## Needs you

A queue of everything waiting on you, worked through one request at a time.

- **Template:** Inbox ([layout.md](layout.md#page-templates)). The queue column: **Waiting** (count) and **Past
  questions** as segmented [tabs](controls.md#tabs); groups Waiting on you, Approvals, Stalled or failed, and one While
  you were away row; a key legend at its foot.
- **Focus column:** the [request card](chat.md#request-cards) in its expanded layout, as the page: agent, kind badge,
  "Blocks the session", age; the question as the page's one `text-page-title`; the reason in `text-prose`
  `text-muted`; numbered options with tags (Its pick, Assistant, "Default in 3:57"); "Or answer in words…"; Open
  session and Later.
- **Side panel:** the session's badge, facts, last steps, Open to the side; under 1200px of window, under the request.
- **Order and keys:** the request about to take its default is pinned on top with a countdown. Digits answer, `J` `K`
  move, `Esc` puts it off and never answers. Always allow asks twice ([controls.md](controls.md#answer-buttons)). After an answer the session turns Working, the next request slides in and
  the [count](status-identity.md#needs-you-count) falls everywhere at once.
- **States:** empty is the good-news [empty state](surfaces.md#empty-states) with Working now and Decided today. Past
  questions is a searchable [table](surfaces.md#tables): Question, Decision (who on a second line), When. A decision
  that went ahead on its default is grey, never peach. The unread stroke of a queue row that leads with its kind icon
  sits at the row's trailing end ([status-identity.md](status-identity.md#unread)).

## A session

One agent's work: the conversation on the left, its tools on the right, to read, steer and answer it.

- **Template:** the [workbench](workbench.md): its toolbar across the work area on the frame, over the chat card and
  the panels.
- **Toolbar:** in the order on [workbench.md](workbench.md#the-session-toolbar): crumbs, the state badge, the people
  on the session and who controls it, Take control or Release, the session menu `⋯`, the panel bar and Layout.
- **Chat card:** a 34px head with the view switch **Chat**, **Run**, **Trace** ([workbench.md](workbench.md#the-chat-card));
  a Standard session shows its agent's terminal.
- **Chat** ([chat.md](chat.md#chat-and-thread)): agent turns under logo, name and time; the work summary ("Read
  2 files, edited 4 files, ran 2 commands / 38s") folded; code with a header and Copy; the outcome row with Open in
  Trace. The dock holds one live status and at most one card above the [composer](chat.md#the-composer): a request
  card in its compact layout, or a [moment card](chat.md#moment-cards) when the turn finished or failed.
- **Run:** the agent's plan as a page: each to-do unfolds into the tools that ran under it, then the latest reply.
- **States:** history renders settled; nothing animates on open. An empty conversation shows the Cloudfield mark,
  subdued, over the session's title and facts. When others acted since you read it, a While you were away card sits
  where you stopped and the page opens there. A sandbox or conversation fault replaces the state word ("No sandbox").
  The toolbar gives way in the order in [layout.md](layout.md#toolbar).
- **Main action:** Send, or Steer while the agent works; on a request card, its main answer.

## The session's side panels

A session's tools are [workbench](workbench.md) panels, several open at once: Details, Changes, Files,
Terminal, Browser. A tool's own toolbar is its panel head (34px). Trace is a view of the chat card and Review a
decision; both read the same session.

### Details

The session's facts and rarer actions. Minimum 300px wide; `⌘.` opens and closes it.

- Label and value [rows](surfaces.md#rows-and-lists), labels 124px wide (84px under a 300px panel): Status (badge and
  sentence), Owner, Agent, Permission prompts, Sandbox ("3.1 of 20 GB").
- **Branch:** the name in code font with Copy, "From main at f9ff3671", Pull branch, Open in editor…, then the pull
  request row ("No pull request yet" with Open pull request, or the PR and its checks).
- **Notes** for people, **Subsessions**, **Agent messages**, **Side questions**; **More** folds the rest.

### Changes

The diff, read and commented on before it is published. Minimum 360px wide.

- **Toolbar:** compare picker ("All changes vs main"), "4 files +86 -12", Unified | Split, Wrap, Expand or Collapse all,
  Refresh, Review locally, **Publish…** (ink).
- **File rail:** a tree or list with a filter, comment counts, `+a -d`, a check once viewed, "1 of 4 viewed".
- **Body:** notices in one card, one row each; [file cards](surfaces.md#code-and-diffs) with a sticky header. Split
  falls back to unified under about 900px; over 100 files or 1500 lines the list is virtualised.
- **Comments:** hover a line for `+`, Comment with `⌘Enter`. The tray ("3 comments on 2 files") holds Discard… and
  **Send to agent**, which takes the ink while comments wait.
- **Publish** is a three-step [dialog](surfaces.md#dialogs): Commit, Push, Pull request, each with its own action and
  error. **Playback**, the second mode, replays the agent's edits on a turn timeline.

### Review

Where a finished session gets its decision.

- **In the session:** a finished [moment card](chat.md#moment-cards) above the composer holds the decision. Its title
  is the state's word, "Finished: review", and its head holds **Review changes**, which opens Changes. One line says
  what the filled action does ("Mark complete commits open changes and closes the session."), then the actions:
  **Mark complete** (Close as merged when the work is merged), Open pull request (or Merge), **Not yet**, which answers
  the agent that the work is not done, then Close… and Later as ghost buttons. A rule picks the filled action, never
  Merge while checks run. The actions wrap, never clip.
- Closing removes the sandbox, so the check of what closing affects runs again before every close.

### Trace

Turns, tool calls, subagents and subsessions on one time axis: who did what, how long it took, what it cost.

- **Session tree** on the left: who started whom, each with state, time, cost, context and branch. Picking one scopes
  the timeline to it ("Only Map the public API routes ×"; `Esc` goes back).
- **Middle:** the lenses Timeline | Context | Cost ("Why it failed" first for a failed session); filters with counts and
  Find a step; the [trace waterfall](surfaces.md#trace-waterfall) under a stats strip (Duration, Turns, Tool calls,
  Subagents, Errors, Tokens, Cost). The picked step opens beside it: What came in, What it did, What went out.
- **States:** a skeleton while connecting; "Jump to now / 2 new" when scrolled away; "Whole session `Esc`" while zoomed;
  a read error with Retry; "≥" before figures from partial history. Lenses draw only what agents report.

### Browser

A browser in the session's sandbox, shared by the agent and people. Minimum 360px wide.

- **Page tabs**, then the panel head as its toolbar: Back, Forward, Reload; the address, its icon saying where the page
  runs (the server or this computer); the viewport; **Ports** with its count; Annotate, Screenshot, Page log, Browser
  actions.
- **Driver row** between toolbar and page: "The agent is driving / Claude Code / since 2:41 PM" with **Take control**. The
  driver shows by identity: a person's avatar in their colour ring, or the agent in `--state-working`. While someone
  else drives, the page is inert and ringed. Notices (Starting, Browser paused with the server's reason, Connection
  lost) sit in this row, never over the page.
- **Page log** folds to one line under the page; console and network rows tick to send to the agent. **Empty:** "Open a
  page" with the listening ports. A page smaller than its pane is centred, never enlarged.

### Terminal

The agent's terminal and the session's shells. Minimum 340px wide.

- **The panel head** is its one toolbar: tabs as chips (agent logo on agent-started shells, `+ Shell`); Find, Copy,
  Paste, Upload image, text size and the tools menu; then who controls it, by identity (a person's avatar in their
  colour ring, or the agent in `--state-working`): "You control" with **Release**, or "Bob Tran controls" with **Request
  control** ([motion.md](motion.md#control-bar)). xterm draws the terminal; only its chrome follows this system.
- Find ("3 of 7") and the history reader's "Back to live" float over the output: nothing ever resizes the grid.
- **States** in the strip: Reconnecting, Offline, Sandbox starting, Closing / read-only. An Enhanced session has no
  agent tab: "No agent terminal" with Open shell.
- **Environment**, your own long-lived sandbox, is a page on the same terminal: Running badge, Stop…, **Save
  environment** (ink), a menu with Forward port and Reset to standard; a side column says what new sessions get, which
  agents are signed in and which ports are forwarded. Stop is off while a save runs.

### Files

The session's checkout as a tree and an editor. Minimum 260px wide. The same pieces make the **Files** page.

- **Tree** ([surfaces.md](surfaces.md#file-trees)): Files | Search; `+a -d` on files the session changed; a lock on
  credential files; the open file's row in `bg-selection` (`--text` at 12%).
- **Editor:** tabs (a preview tab in italics, an unsaved mark), the path, File | Changes, Find, Download, Open in
  editor, **Save** `⌘S`, a status line. CodeMirror draws the code.
- **Files page:** a location picker (My files, a base branch, a live session), Go to file `⌘P`, Upload, New file, New
  folder. A base branch is "View and edit only" and Save becomes Commit….
- **States:** a folder overview with a drop zone; changed on disk, with a compare; too large to open; unsaved on close.

## New session

Write the task, pick agent, model, mode and workspace, launch.

- **Template:** Form in a dialog, 640px wide ([layout.md](layout.md#page-templates)), task first, then agent, account
  and permission. Its top edge stays 84px below the window's, so it does not move as notes or More options open; the
  body scrolls between the fixed header and footer. In the phone layout it is a bottom sheet.
- **Header:** the title "New session" and Close. Close keeps a form with a task as a closed draft, which New session
  offers next time.
- **Offers above the task:** the newest closed draft as a neutral [callout](surfaces.md#banners-and-callouts) with
  Restore and Discard, the older ones behind "2 more closed drafts"; a Linear issue or a Needs you follow-up offered
  while a draft is open ("Use ENG-9 instead", "Keep the draft"); text shared from another app ("Shared from another
  app: review it before launching") with its size and "Nothing runs until you choose Launch."
- **Task box:** the [composer](chat.md#the-composer) shell, holding the text box, the note slot and More options. In
  the text box, the linked issue ("ENG-123 will be linked", with Unlink) and attached images sit as 30px chips above
  the text. The text is `text-prose` and grows to 320px. The tools row under it holds Attach (+, off outside Enhanced
  with the reason as its tooltip, so the pills never move), then the pickers as pills
  ([forms.md](forms.md#selects-and-comboboxes)), wrapping under +, then Dictate at the trailing end:
  - **Agent:** the agent's logo in colour, its name in 500, and its state only when it is not Ready ("Sign in after
    launch", "Signed out" in `--state-warning`). The list shows every installed agent with its state at the right,
    those that cannot launch off, then custom (Server-defined) and Install more agents….
  - **Model:** the model, or "Agent default / Opus 4.5". Its popover searches, takes a typed id and refreshes the list.
  - **Effort:** only when the agent lists levels; "Default effort" until one is picked.
  - **Mode:** the mode's icon and word. Each option has one line on what it does, or why this agent cannot run it;
    "Set up Enhanced…" ends the list when the mode only needs installing.
  - **Workspace:** the workspace tile and name, and the branch the session starts from in code font.
- **Note slot,** under the text box: one line per note, failures first, then what needs you, warnings and facts, so
  the worst comes first. A note is a 14px sign in its tone (`CircleX` failed, `CircleAlert` needs you, `TriangleAlert`
  warning, `Info` in `--icon-faint` for a fact), the sentence in `text-ui-sm` `--text`, the detail under it in
  `--text-muted` (a login's problem in code font), and its one action as a card-size secondary button at the trailing
  end: Retry account read, Sign in again, Set up an agent, Add a workspace. The parts are `LaunchNote`
  (`web/src/components/launch/launch-note.tsx`).
- **More options,** the tray at the foot of the shell: a 40px row with a live summary of what differs from a plain
  launch, joined by ` / `: the access level ("Default access", Root access in `--state-warning` with its triangle),
  permission prompts other than Default, whose account, the picked login, "Billed per use" with `Coins` when the
  launch can start on or move to a login billed per use, a starting point other than the default ("on orders",
  "Continue #12"), a typed branch name, extra repos ("+1 repo"), session limits and a changed Subsessions, on one line
  that ends in an ellipsis when it runs out of room. Folded by default; it opens itself when the server refuses the
  branch name and for a restored draft with a starting point. Inside, in
  groups split by a `--seam` line: the starting point and New branch name (Optional); Account, Login with "Move to
  another login when one runs out", Fallback and Save as default; Permission as
  [choice cards](forms.md#radios-and-choice-cards) that keep their consequence, and Permission prompts; Subsessions
  as a checkbox, Extra repos and Session limits. On a phone Login stays above the tray.
- **Footer:** at the leading end "`Esc` closes and keeps the draft" with a fine pointer; in its place, the reason
  Launch is off ("A Background session needs a task.", "Reading accounts…"), then "Launching…" and, after 5 seconds,
  "Still waiting for the server…". At the trailing end Cancel (Delete draft, `danger`, for a reopened draft) and
  **Launch** with its `⌘Enter` keycap; busy, Launch keeps its label and width, with a spinner in its keycap's place.
  On a phone Launch fills the row, "Launching…" is only read out, and the sheet's close keeps the draft.
- **Closing:** Esc or a click on the scrim keeps a form with a task, images or a launch in flight as the current
  draft; **Resume new session draft** (`FilePen`) then takes its own line under New session in the sidebar, or sits beside
  it in the top bar. A blank
  form is dropped, remembering the agent, mode and model.
- **Failed:** a failed callout under the shell with the server's words, the setup script's output, the adopt command,
  Sign in again for a signed-out login, or the sessions that hold a sandbox with Free sandbox.
- **Waiting launch page:** a launch the server keeps until it has room opens its own page: a soft-filled block
  (`rounded-card`, `bg-state-paused-soft`, `bg-state-failed-soft` once it ended) with its state, the task, when it
  gives up, the awake sessions with Sleep now, and Cancel launch.

## Agents

Which agent CLIs are ready, which need a sign-in, and the defaults New session uses.

- **Template:** [List and detail](layout.md#page-templates). Toolbar: "4 ready / 2 need sign-in / 1 failed / 1
  installing" in rolling figures, Compare modes, Add agent. A view switch: **Agents** or **Logins and limits**.
- **Cards** grouped Ready to run, Needs attention, Installing: [logo](status-identity.md#agent-logos) tile, name, badge,
  one facts line, mode and model chips, the default login's 5-hour meter (in `--state-warning` from 80%), **Run**. A
  card needing attention shows the real error in a code well and its one fix (Sign in again, Try again, Sign in).
- **Detail panel:** Run, `⋯`; Defaults for New session (mode as a [segmented control](controls.md#segmented-controls),
  model); Logins with Add named login. A login row: order and drag handle, name, badge, Switch account; 5-hour and 7-day
  meters with resets, reading "% used", in `--state-warning` from 80% and "At its limit" at 100%; Automatic and Use for
  shares switches.
- **Set up** is one dialog with a step bar for every flow: Install, Name, Sign in, Done.
- **Narrow:** one column of cards under 640px of page; the count words hide under 660px.

## Activity

The workspace's log: what happened, who did it, and Undo where the app can reverse it.

- **Template:** List and detail. A controls row with **Filter** (event kind, session, member, workspace) that leaves
  removable chips ([controls.md](controls.md#filtering-a-list)), and Raw events in the `⋯` menu. Agent messages are one event kind, filtered by
  sender, recipient and thread.
- **Feed:** day headers with counts, then two-line rows: time, a 24px tile (agent logo, member avatar, or an icon for
  server, budget and memory events), the sentence, a meta line. A new event rises in on top; when you have scrolled
  down, a "1 new" pill shows instead ([motion.md](motion.md#new-content)).
- **Side panel:** what happened for that event type, and the raw JSON with Copy.
- **Undo** appears only where the app can reverse the event, while it is the latest of its pair: archive, protect,
  pause, subsessions off, take control. Undoing adds an event and marks the old one Undone.
- **Empty** names the kinds of events that appear and offers New session; no filter match is the no-match state in
  [controls.md](controls.md#filtering-a-list): "No events match".

## Insights and Usage

How sessions ended, what they cost, where the time went, and whether the server is healthy.

- **Template:** Dashboard of tiles. Toolbar: the workspace crumb (the server's name on System), the view switch
  **Overview**, **Spend**, **Time**, **System**, then Mine | Everyone and 7d | 30d | 90d. Views keep only icons under
  1060px of main panel.
- **Overview:** stat tiles with change against the previous period, outcomes per day, finished work, active days, by
  workspace and agent. **Spend:** cost as a floor ("at least $48.20"), subscription limits with their pace, cost by
  session (a row opens Session cost in the side panel). **Time:** Working, Waiting on you, Idle. **System:** a live chip
  ("Live / every 5 s", "Paused while this tab is hidden", or the error and Retry), six stat tiles, resources by session,
  history charts sharing one cursor and one tooltip, storage.
- **States:** skeletons in the shape of the tiles; a failed read keeps the last figures dimmed beside the error; a new
  server shows "Nothing has ended yet" with New session, plus server health and agent logins, which work on day one.
- **Usage** (Settings > Usage): per agent login, a pace chart for each window (5-hour, weekly) to its limit and reset,
  under one verdict ("At this pace, Claude runs out of its 5-hour window around 15:45") and Change fallback.

## Memory

Team memory: the notes agents and people write, and what the next session gets.

- **Template:** List and detail. Views **Notes**, **Map**, **Next session**, **Knowledge**; search; **Add note**.
- **Notes:** Show All / Pinned / Superseded, Filter, Group by kind, file or newest. A row: kind icon, title, PR state,
  where it came from ("Claude Code note", "Your answer", "Typed by Bob"), author, age, a visible pin button.
- **Side panel:** Pin (a split button: for every new session, or for me only), Replace…, Remove with a 5-second Undo;
  the facts; Where it came from; History; Related.
- **Map:** sources in a middle column, notes clustered by topic and file around them, a line to each source. **Next
  session:** the brief under a budget bar ("1,147 of 3,072 bytes"), and notes worth pinning with their cost.
- **Empty:** "Team memory is empty", Add the first note, How memory works, three example notes, the CLI command.
- What the Assistant keeps about you is Assistant memory, in Settings > Memory ([wording.md](wording.md#glossary)).

## Templates

Reusable tasks a person launches by hand or on a schedule.

- **Template:** List and detail. Views **Templates** and **Schedules**; search with a count while filtering ("3 of 9");
  All / Scheduled / By hand.
- **Card:** logo and name; the task in two lines, blanks as chips (filled in `--accent-text` `#89dceb`, empty outlined);
  agent, mode, model; the schedule ("Daily at 03:00 / in 16h 20m") with a [switch](forms.md#switches), or "Launched
  by hand"; the last launch in its state's colour; **Launch**, which asks for empty blanks first.
- **Side panel:** Edit, Schedule, Launches, `⋯`; the fill-in sentence ("1 of 2"), Copy, Launch `⌘Enter`; the schedule in
  words with its time zone and next three launches (Skip); the last launches.
- **Schedules:** a week of launches as lanes on a day ruler, Pause all, and a warning when two start together.
- **Editor:** a full page: the task with `{{blanks}}`, the schedule (Not scheduled, Daily, Weekly, Monthly, Cron; time
  zone; one sentence in words), agent and sandbox, Danger zone; the side panel previews the launch and its CLI commands.
- **Empty:** "No templates yet", New template, the CLI command, three starters with Add.

## Members

Who is on the server and what each may do; invitations; workspaces.

- **Template:** List and detail. Toolbar: **Invite member** (ink). A title and one line; a stat strip (members online,
  needs an admin, invitations, spend against budgets); the controls row with search and the role filter
  ([layout.md](layout.md#page-head)).
- **Table** ([surfaces.md](surfaces.md#tables)): Member, Role, Workspaces, Devices, Can use my agent logins; groups
  Needs you, Members, Invited. Role is a select with each role's one line. Remove sits in the row menu; your own row's
  menu opens Profile and Sign-ins. **Team map**, the second view, draws each member over the sessions they run.
- **Invite** is a dialog: GitHub usernames as [input chips](controls.md#input-chips), role as four choice cards,
  workspaces, a live list of what they will be able to do; the result gives one link per person with Copy link.
- **Workspaces** (Manage workspaces): cards with the [workspace icon](status-identity.md#workspace-icons), repository,
  base branch, counts and budget meter; Open on Home, Access…, Settings. The last card adds a workspace.
- **Workspace settings** use the Settings template: Repository, Sessions, Session setup, Team and budget, Danger zone
  (type the name to delete). A save bar appears only for unsaved session setup.

## Settings

Many small choices, grouped by whose they are: You, This computer, Server.

- **Template:** Settings ([layout.md](layout.md#page-templates)). Its own navigation sits inside the main panel beside
  the content: Search settings (`/`), the groups, and the sections of a long page under it.
- **A page:** title and one line, then sections: a heading, one line, a card of rows. A control that saves at once shows
  a tick; a failed save shows the server's error with Try again.
- **Without asking** answers "what runs without asking you": your sessions' agents (Always allow tool requests with a
  counted bar, "Allows 3 for you / asks you 4"), subsessions, your Assistant, what always asks, approval rules.
- **Connections:** a directory grouped by job; each card has the service's mark, its state and the one action that fits.
  **Watches:** a list sorted by what needs a look, each row with its Watching [switch](forms.md#switches).
- A rule, host, connection or watch opens in the side panel beside its list. Agents leads to the Agents page; Usage is
  under [Insights and Usage](#insights-and-usage).

## Onboarding

From sign-in to a first session.

- **Outside the app:** sign-in, server choice and every blocking state share one whole-window frame: a 52px top bar
  (mark, name, version) and a centred column.
- **Sign in** with GitHub; a device code shows in read-only slots with Copy code; a trust check shows the server ID
  before Trust and join. Cannot reach the server marks the failing hop, with Retry connection and the raw error; Update
  required shows both versions, Update now and the terminal command.
- **Wizard,** after a Welcome screen shown once per person: a step bar (Repository, Agent, First session), each segment
  with a result line from real state and clickable once reached. Footer: Back, Continue (its tooltip says why it is
  off); Skip for now on Agent. The last step: a summary with Edit per row, the task, suggestions, **Launch**.
- **Splash:** the [launch splash](motion.md#launch-splash) lands on the sign-in screen; a failed script shows Reload.

## The Assistant

Cloudfield's own chat helper: it reads sessions and acts for you, with your approval.

- **Template:** a panel docked at the right of any page but a session, opened by **Assistant** in the sidebar or
  `⌘⇧Space`. Its mark is lucide Sparkles ([status-identity.md](status-identity.md#the-assistant)).
- **Header:** mark, "Assistant", state badge, Actions, Temporary chat, New conversation, Close. One notice line under
  it; "+2" folds out the rest.
- **Conversation:** your messages with where they came from ("from phone / 9:13"); a reads line ("Read 9 sessions /
  0.4s") and action rows that fold open to input and result; the working pill with the real step.
- **Cards:** an answer with numbered citations into sessions; launch approvals with a checkbox per launch, Decline all,
  Approve 3 `⌘Enter`; an agent's question with the Assistant's pick; a session summary.
- **Dock and composer:** one card at a time above the composer ("1 of 2", Later), its own approvals first. The composer
  adds a context chip ("Page / Home") and a "Page shared" pill; Send becomes Queue and Stop during a turn.
- **First open:** sign in an agent, then choose Ask before acting or Act without asking. **Dictation** lands its text in
  the box with "From dictation / 0:12 / Undo" and never sends.

## Command palette and other overlays

- **Command palette** ([layout.md](layout.md#command-palette)): results are [command items](controls.md#command-items).
  Typed text always offers "Ask the Assistant" and "Start a session".
- **Keyboard shortcuts** (`?`): a dialog 820px wide, the one dialog wider than 640px, since its rows need two columns.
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

- **Sessions:** List | Lanes; a one-line While you were away card; groups Needs you, Launching, Working, Finished as
  [inset lists](surfaces.md#inset-list) of 62px rows: status mark, title, a meta line, and the action as a button
  ([Actions by state](status-identity.md#actions-by-state)). Press and hold opens the session's
  [sheet](surfaces.md#sheets).
- **A session:** a compact header (back, title, badge, agent, people, menu); the views as one swipeable tab row (Chat,
  Changes, Terminal, Trace, Files, Browser, Details); a chip row (live status, to-dos, files, branch) over the pinned
  composer, replaced by a request when one waits.
- **Needs you:** one request per screen, the next peeking behind, large answer buttons. Dragging sideways moves it to
  the back of the queue and never answers. "All 5" opens the queue as a sheet.
- **New session:** a bottom sheet: the task box first, then six [picker tiles](layout.md#phone) in two columns
  (Repository, Start, Agent, Model, Mode, Login); More options opens a second sheet on top; a full-width Launch.
