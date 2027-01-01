# Wording

Every word on screen follows this page: labels, help lines, notices, dialogs, toasts, tooltips, empty states,
placeholders and errors. How each of those looks is on its component's page; this page says what it says.

The reader is a developer new to Cloudfield. They know git, a shell, containers and coding-agent CLIs; they do not
know Cloudfield's own terms until the screen introduces them. The [glossary](#glossary) defines every term.

In examples, a name in braces (`{branch}`, `{cli}`) is a value filled in at run time.

## Voice

- **Lead with what happens.** The first words say the effect, not the conditions: "Deletes ~/.local/bin/{executable}
  from your environment."
- **One idea per sentence.** Split at "and", ";" and "except": "Notes are for people. The agent never sees them."
- **Cut preambles and repeated nouns.** No "This setting…", "This lets you…" or "can help you", and no noun three times
  in a line: "Interface text. Terminals keep their own zoom."
- **Say only what the screen does not.** Drop a line that repeats a label, a button or a logo beside it, and anything
  shown only because the system knows it. Ask of every line: would a person miss it? A row that shows an agent's logo
  does not also name the agent.
- **Shorter stays true.** A warning a person needs stays on screen in one plain line ([Never fold](#never-fold)).
- **Exact things stay exact.** Commands, paths, flags, branch names, numbers and errors appear word for word. Name the
  file or flag an action touches, and give the command itself, never a pointer to it.
- **Sentence case** for titles, labels, buttons, menu items and tabs. Capitals only for names: Cloudfield, Needs you,
  Enhanced, Standard, Background, Environment, Assistant, GitHub, and agent and product names such as Claude Code.
- **No exclamation marks, no "please", no "simply".**
- **The person's words, not the code's.** Session, not run. "You" is the reader, "the agent" the coding agent, and
  Cloudfield acting on its own is "Cloudfield": "Cloudfield allows eligible tool requests."
- **Explain a concept once per surface, then use it bare.** The first use carries a hover card
  ([Where detail goes](#where-detail-goes)).
- **Simple never means less control.** A shorter screen moves detail one click away; it never removes a choice, a
  setting or a way out.

## Glossary

One name per thing, everywhere: labels, help, toasts, the command palette and the guides in `docs/`. Never swap in a
synonym for variety. Add a term here before a new one goes on screen. Product terms (Permission, Watching,
Environment, the Assistant and the rest) keep the names below; a rename changes every surface and guide in one pull
request. Session state words (Working, Needs you,
Finished: review and the rest) are in [status-identity.md](status-identity.md#session-states).

| Use | Means | Not |
| --- | --- | --- |
| session | One agent working on its own branch in its own sandbox. | the noun run or runs (the code's name) |
| launch | Starting a session, by hand, on a schedule or on a web request: Launch, Launch now, the next launch, the last launches. The verb run is for commands, tests and an agent CLI (Run tests), never for a session. | run, for a session |
| Automations | The page that lists a workspace's templates and what launches each one. One entry is a template. | Templates, for the page |
| schedule | When a template launches on its own. A template's schedule shows on its card and in its panel. | cron job, timer |
| web request | What a tool such as Sentry sends to launch a template: "Trigger on web request", "Recent requests". A tool is connected and disconnected; the address it sends to is its trigger, a word for the CLI and the guides. | webhook, except for the tool's own field or button |
| subsession | A session another session started. | subagent |
| subagent | A helper an agent runs inside its own session, such as a Claude Code subagent. | subsession |
| workspace | A repository and the base branch sessions start from. Onboarding and its hover card use this one definition. | any other definition |
| Home | The page. Board, List, Map and Lanes are its views. | "board" for the page: "Back to Home", not "Back to board" |
| Needs you | Everything waiting on a person: questions, permission requests, approvals, mentions. | Blockers, Waiting on you |
| Enhanced, Standard, Background | The three session modes. | headless, Native messages |
| sandbox | The container or virtual machine one session runs in. | container, as the general word |
| machine | A computer that runs sessions: the main machine, or one joined to it. Everywhere it shows by the name people gave it. | host, worker, node |
| main machine | The machine the Cloudfield server itself runs on, beside joined ones. | primary |
| Environment | A member's own long-lived sandbox with their home, for installing agents and signing in. | the sandbox |
| Permission prompts: Ask me, Always allow | Whether Cloudfield answers an agent's tool requests for you. | Auto-allow, Prompts, Answer tool requests automatically |
| the agent's answer words | The options of one agent request in the agent's own words and order, such as Allow and Reject; the same words in the session and in Needs you. | Yes, No |
| the Assistant | Cloudfield's own chat helper. Always a capital A. | the assistant; "the Assistant" for an external MCP client |
| MCP connector | A supported MCP client's remote connection to Cloudfield. Name the client in setup steps and attribution. | a list of brands as the feature name; "any MCP client" |
| sign in, signed in | The act, for Cloudfield and for agents. A command keeps its own word (`agent login`). | log in, logged in |
| login | One saved agent credential: a Claude subscription, Console, ChatGPT or API key login. | sign-in, for a credential |
| account | A member's Cloudfield account. The vendor's side is a Claude account or a ChatGPT account. | a bare "account" for the vendor's side |
| edge | The relay that lets devices outside your network reach the server. Its page is Settings > Remote access. | an unexplained "edge" |
| the dashboard your server hosts, the desktop app | Where the dashboard comes from. | gateway, hosted gateway |
| control | Who is typing into a session's terminal or browser right now. Take control when it is free or the agent holds it; Request control when a person holds it; Release to hand it back. | Take over |
| watch | The server keeps checking a session or pull request and notifies you. | |
| Team memory, Assistant memory | The Memory page's shared notes; what the Assistant keeps about you (Settings > Memory). | a bare "Memory" for either |
| publish destination | Where session branches are pushed. | Origin, push destination |
| `{cli}` | The CLI's name: whatever `useCommandName()` in `web/src/store/hooks.ts` returns. | a hard-coded command name |

## Fold detail away

A control gets a short label and at most one short line of help. A label that says it all gets none. A paragraph never
sits inside a row, card, dialog or banner.

### Where detail goes

Anything past that one line goes to one of three places, picked by what it is.

| Detail | Place | Form |
| --- | --- | --- |
| How a setting behaves, coverage lists, edge cases, the second and later sentences of help | A fold under the control | A closed disclosure named "How it works", with a chevron-right, right under the help line ([surfaces.md](surfaces.md#folds)). |
| A concept: workspace, sandbox, Environment, edge, context pack, Enhanced, Needs you, subsession | A hover card on the term | A dotted underline on the first use on each surface only; at most 25 words and a Guide link ([controls.md](controls.md#hover-cards)). |
| Procedures, multi-step setup, platform steps, troubleshooting, policy | The guide in `docs/` | A link whose text names the task: Connector guide, Edge guide. |

- Do not name the fold "Details": a session already has a Details panel.
- Do not put detail in a tooltip. A tooltip only names an icon button, says why a control is disabled or gives an
  exact time, and touch screens never show it ([controls.md](controls.md#tooltips)).
- When too many facts show at once, keep the ones a person acts on and move the rest one click away: a fold, a hover
  card or the session's Details panel. Each area's defaults are in [screens.md](screens.md).

### Never fold

These stay on the surface, in one plain line where the person decides:

- The consequence of an irreversible or permission-widening choice: delete, discard, close and archive, merging
  members, Always allow, root access in a sandbox, the Assistant acting without approval cards,
  a connector's right to stop sessions, approve requests and merge pull requests, updating as soon as a release ships.
- Who pays: whether the selected login is billed per use.
- Who can see it: workspace variables, side questions, captures.
- The real error, and the exact command that fixes it.
- The current state: On or Off, which login, which account, which access level.

A risky choice states what widens or is lost, and how to undo it: "Each sudo waits for you. The agent can still change
your home."

## Buttons

The same rules cover buttons, menu items, palette commands and link text.

- **Verb first, then the object:** Remove login, Sign in again, Save digest time, Create from local clone. The object
  may go where the surface already names it, as in a session's menu: Watch…, Hand off….
- **Never** Yes, No, OK, a bare noun, or "Click here". An answer to an agent's request uses the agent's own
  words ([glossary](#glossary)). One pattern is allowed: "New {object}" for an action that creates one (New session,
  New template, New file).
- **A trailing "…"** means the command asks for more before it acts, in a dialog or a picker: Close session…, Watch…,
  Free sandbox…. A command that acts at once has none.
- **While it runs,** the button keeps its label and its place; a spinner shows it is busy
  ([controls.md](controls.md#buttons)).
- **A copy confirms in place:** a check and "Copied" for 1.4s, never a toast.
- **One action, one name** on its button, menu item, palette command and shortcut list. "Message the agent" in one
  place and "Message my agent" in another are a bug.
- **Link text names the task or the place:** Connector guide, Manage workspaces, Show everyone's sessions. Never
  "here".
- **An icon button's label names the action, not the icon:** Open to the side, not Columns. The label is also its
  tooltip and its accessible name ([controls.md](controls.md#icon-buttons)).
- **A switch or checkbox label names the setting,** not an action: Always allow tool requests. Its help line may lead
  with the state: "On by default: Cloudfield allows eligible tool requests in new Enhanced sessions."
- **A control that cannot act says why, in its tooltip:** Reconnect to act, No commit to pull yet
  ([controls.md](controls.md#every-control)).

## Titles and empty states

- Titles are sentence case with no full stop. Keep them short and stable; links and tests point at them.
- A page title names the place: Launch, Agents. A section title names what it holds: Saved defaults, Tool requests.
  At most one line under it says what it is for: "Defaults for New session, on every device."
- A dialog title is the question: "Close this session?", "Resume this subsession?". Never "Are you sure?". A form that
  creates something is titled by what it makes: New session, New schedule.
- A badge or tag is one to three words: Billed per use, Blocks the session, No reply needed.
- An empty state has three parts: a title that says the state or the first step, one line that says what will fill
  it, and the one button that fills it.

| Title | Line | Button |
| --- | --- | --- |
| Start your first session | A session is one agent on its own branch, in its own sandbox. | New session |
| Invite your team | Teammates sign in with GitHub. Invite them by their GitHub username. | Invite |
| No past questions yet | Answered questions appear here. | (none: nothing to do) |
| No notes yet | Decisions, conventions and gotchas for the team. Sessions search every note; pinned titles go into new sessions' briefs. | Add the first note |

- Do not write "Nothing here." Say what fills the place. When empty is good news, say so: Nothing needs you.

## Notices

Layout and tone of each notice are in [surfaces.md](surfaces.md#toasts) and
[surfaces.md](surfaces.md#banners-and-callouts); the words follow these rules.

- **A toast says what happened, in under 8 words:** "Repository ready for new sessions". Its subject line names what it
  was about. Anything to do is an action button, not a sentence.
- **A failed toast** names what failed, then the real error after a colon, which does not count toward the 8 words:
  "Pause failed: the server did not answer".
- **A banner or callout says what is wrong, then what to do,** one sentence each, then the button or the exact
  command: "This server has no edge, so remote MCP connectors cannot reach it. An admin can enable one: Edge guide."
- **A notice that is not a problem** says what is new and what it gives: the title "Let agents use Docker", then
  "Containers run inside each session's sandbox, isolated from this server."
- Something the person must act on later is not a toast; it is a request in Needs you or a callout.

## Confirmations

A confirmation for a destructive or irreversible action says three things, in this order, in plain lines:

1. What is lost, naming the files, paths and outside effects.
2. What stays.
3. How to undo it, when it can be undone.

The button repeats the verb of the title: Discard, Remove login, Clear local state. Cancel is the other choice. The
consequence is never folded, never in a tooltip and never cut to fit.

| Confirms | Body | Button |
| --- | --- | --- |
| Discarding a session's checkouts | Discard deletes every kept checkout for this session. Any work saved only there will be lost. Workspace branches and session history stay. | Discard |
| Removing an agent login | Signed in as {who}. Deletes it from the server; no session will use it again. It stays signed in at Anthropic until it expires or you revoke it. | Remove login |
| Removing an agent | Deletes ~/.local/bin/{executable} from your environment. New sessions can't start it; running sessions keep going. Its login, settings and package files stay. Set up installs it again. | Remove |
| Clearing this computer's state | Deletes `config.json`, the edge device key and tokens, and this app's settings. Your clone and the server's data stay. Run `{cli} logout` first so the edge stops listing this computer. | Clear local state |

## Errors

Show the real error, then what to do.

- **The real error, word for word.** Show the server's or the tool's own words, in code font when they are machine
  text: after a colon in a line or a toast, or under the notice's title in a code well, as "Not signed in" over
  `codex login --device-auth ended, but no login was found in your home`. Never a friendlier summary in their place.
- **Then the way out,** in one sentence: the action button (Retry, Sign in again), the exact command, or who can fix it
  and with what: "The dashboard token is no longer valid. Open a new link with `{cli} gui` and try again." A command
  is shown and copyable, never pointed at ("run the log command under Technical details").
- **Render server text with `ServerText`** (`web/src/components/ui/server-text.tsx`). It keeps the words as sent and
  turns each `docs/<file>.md#<anchor>` they name into a link to the guide. `errorSentence(err)` in
  `web/src/lib/format.ts` drops only a leading source prefix such as `store.open: `; the rest stays as sent.
- **A long error** shows its first line where the problem is and the whole text in a fold below it, in a code well;
  never truncated with no way to read it.
- Where each error sits: a field's error replaces its hint ([forms.md](forms.md#fields)); a toast, a callout and
  a dialog each have their place in [surfaces.md](surfaces.md#banners-and-callouts).

## Placeholders

- A placeholder shows an example of a valid value or the question the field answers: "What should the agent do?",
  `https://mcp.example.com/mcp`, `npm ci`, `octocat`. It is never the label; the label stays above the field
  ([forms.md](forms.md#fields)).
- It holds nothing the person needs once they start typing, because it disappears. A rule or a limit goes in the hint
  line.
- A search field says what it searches, and no more: Search members, Search templates, Search events.
- Example values are safe to copy: `example.com` hosts, sample names, never a real or credential-shaped value. A
  token's format shows its prefix only: `lin_api_…`.
- It fits the narrowest field it appears in. On a phone the composer says "Message the agent", not a longer line cut
  mid-word.

## Numbers and time

- Digits, always: "3 sessions", "every 30 minutes", never "three" or "half an hour".
- A space separates a number and its unit: "10 minutes", "128 MiB". The compact ages in dense rows ("2m", "14m",
  "3h"), the other compact forms the helpers below print ("6.9s", "2m 03s") and a percentage ("96%") take none.
- One unit for one figure everywhere, and the unit the CLI and the server print for it. Sizes count in steps of 1024;
  a size follows the server's own wording of that figure (KiB or MiB where the server says so).
- A count names its unit where a neighbour could misread it: "+2 PRs" beside a failing check, not "+2".
- Digits that change use `tabular-nums` ([foundations.md](foundations.md#numbers-and-long-text)).
- Never format a date, time, size or amount by hand. Use the helpers in `web/src/lib/format.ts`:

| Figure | Reads | Helper |
| --- | --- | --- |
| Age in a row, card or tab | now, 14m, 8h, 3d, 2w, 5mo, 1y | `compactAge`, or `<RelativeTime at={…} compact />` |
| Age in a sentence or a detail row | 5 minutes ago, yesterday | `timeAgo`, or `<RelativeTime at={…} />` |
| Time since a start, in a list | 14m; under a minute, <1m | `elapsed` |
| Clock time | Local time in the person's locale (12-hour or 24-hour as the locale has it), with the date when it is not today | `clockTime` |
| Time until a moment | in 16h 20m | "in " and `formatDuration` of the gap |
| Duration | 640ms, 6.9s, 42s, 2m 03s, 1h 12m, 3d 4h | `formatDuration` |
| Size | B, KB, MB, GB in steps of 1024, one decimal under 10 | `formatBytes`; `formatBytes(bytes, true)` for a sandbox's disk, which the server words in GB |
| Money | US dollars in the person's locale | `money` |

- Every relative time shows the exact local date and time in its tooltip.
- A count over 99 reads 99+. More avatars than fit read +N. Hidden rows read "N more", and older ones "Show older (12)".
- A countdown reads minutes and seconds: "Stops in 7:40".
- A version is the release tag with its v: v0.9.2. A build from no tag reads dev.
- A time that depends on a zone names the zone by its IANA name: "Times in Europe/Berlin". The browser's own zone comes
  from `browserZone()`.

## Separators in text

- A slash with a normal space on each side joins facts in a meta line, a badge row or a toast's subject line:
  "Claude Code / Enhanced / 14m". The slash takes `--icon-faint`. A sentence uses words and punctuation instead.
- Never a middle dot (`·`) between facts.
- Where a neighbour already holds a slash or reads as a path, branch, URL, date, fraction, ratio or time zone
  (`cloudfield/add-rate-limiting`, `src/api/router.ts`, `3/4`, `12/19`), or the line sits in a slash breadcrumb, a
  slash would confuse. Use a word ("in", "at", "from"), a comma, or separate elements with space between them:
  "project, base branch main", "+86 -12 in 4 files", "Uploads to project/, up to 64 MiB each", "Use this browser's
  zone, Europe/Lisbon". A middle dot is the last resort, only when nothing else reads well.
- A place in the app, inside a sentence, is written with " > ": "Turn off in Settings > Launch." The breadcrumb in a
  toolbar draws its own separator ([layout.md](layout.md#toolbar)).
- Never an em dash, and never a hyphen standing in for one. Use a full stop, a colon or a comma.
- A colon introduces the detail or the real error: "Off: a teammate's session here would bill {payer} per use."
- A one-line status that already holds a colon joins the problem and what to do about it with a semicolon: "Client to
  server failed: this computer is offline; reconnect to wifi or your VPN".
- An ellipsis is the single character "…" (U+2026), never three full stops. The punctuation face draws it at the right
  size ([foundations.md](foundations.md#typeface)). Text cut to fit ends in the same ellipsis
  ([foundations.md](foundations.md#numbers-and-long-text)).
- A list in a sentence takes commas, then "and" or "or" before the last item: "PNG, JPEG, GIF or WebP".

## Worked rewrites

Each row shows a wordy draft and the line that ships. The right column names the rule that did the work.

| Draft | Ships | Rule |
| --- | --- | --- |
| Answered. Check Settings > Launch to see whether your Always allow setting is on. Check the session's Details to see whether Always allow is on in it. | Answered. Always allow not confirmed: check Details. | A toast says what happened. |
| The session ended: nothing reads an answer now. Launch a follow-up session with your answer, or dismiss the question. | The session ended before you answered. | Buttons beside it (Launch a follow-up, Dismiss) say the rest. |
| Blocking: the session says its work waits on this. | Blocks the session | A badge is a few words. |
| Each question your sessions ask you shows up here once it closes, with what was decided. | Answered questions appear here. | An empty state says what fills it. |
| Yes / No, on a tool request in Needs you | Allow / Reject, as in the session | The agent's own answer words, one name per thing. |
| Blockers now, the rest every half hour | Needs you now, the rest every 30 minutes | Glossary term; digits and one unit. |
| The agent, mode and model your launches start from, on every device. | Defaults for New session, on every device. | Lead with what it is; the page lists the rest. |
| Needs iOS 16.4 or later. In Safari, tap Share (the square with an arrow; under ⋯ if hidden), then Add to Home Screen. Chrome on iOS can add it too. Open Cloudfield from the new icon and turn this on there. | Needs iOS 16.4 or later. Add Cloudfield to your home screen, then turn this on there. | Platform steps go to the guide, linked by its task. |
| New conversations and launches won't use it. Sessions already started keep the text they were given. Server backups and update snapshots taken earlier may still contain it until replaced. The current assistant conversation keeps it until New conversation. Copies a connected app or agent made aren't removed. | New conversations and launches won't use it. Running sessions, the current conversation, earlier backups and copies made by connected apps or agents may keep it. | Shorter, and every consequence stays. |
| Signed in as {who}. Deletes this login's files from the server, so no session starts or moves onto it again. It does not sign the login out at Anthropic: its sign-in stays valid there until Anthropic expires it or you revoke it. | Signed in as {who}. Deletes it from the server; no session will use it again. It stays signed in at Anthropic until it expires or you revoke it. | What is lost, what stays. |
| Set in every new session's sandbox. Anyone who can launch a session here can print them inside it, secrets included. A secret's value is never shown on this page again. | Set in every new session's sandbox. Anyone who can launch here can read them, secrets included. Secret values are not shown again. | Who can see it stays. |
| A session is one agent working on its own branch in its own sandbox, a container or virtual machine on the server. | A session is one agent on its own branch, in its own sandbox. | Define once; the hover card on "sandbox" holds the rest. |
| Updating replaces the server binaries and restarts the server. Sessions keep going - the server reattaches to their sandboxes when it comes back - and attached terminals reconnect on their own. Clients update after the server. | The server restarts. Sessions keep running and terminals reconnect. Apps and the CLI update after. | One idea per sentence. |
| Your machine could not reach the network at all, so nothing was asked of the server yet. Reconnect to wifi or your VPN, then try again. | This computer has no network. Reconnect to Wi-Fi or your VPN, then retry. | What is wrong, then what to do. |
| You are not logged in to {agents}, so you cannot launch. Log in from your Environment terminal; then open this dialog again. | You are not signed in to {agents}. Sign in from Environment, then reopen this dialog. | Sign in, not log in. |
| Your only login has Automatic off, so a session that names no login is refused until you turn Automatic on, on Agents or with {cli} agent logins auto {name} on. | Your only login has Automatic off, so this launch is refused. Turn it on in Agents or run `{cli} agent logins auto {name} on` | The command stays exact, in code font. |
| Untracked files over 128 MiB stay in the checkout but are not in the diff. Delete them, move them out of the checkout, or add them to .gitignore to remove this notice. | Untracked files over 128 MiB are left out of the diff. Delete, move or .gitignore them to hide this. | The limit stays exact; the fix in a few words. |
| The Assistant can help you manage sessions and answer questions. It uses a separate sign-in. Choose an agent below, or close this panel to keep working without the Assistant. | The Assistant manages sessions and answers questions. It needs its own login: choose an agent below. | No preamble; a credential is a login. |
| No cost reported for {n} sessions (headless Claude reports cost; other agents do not). | No cost reported for {n} sessions. Only Background Claude Code reports cost. | Mode names from the glossary. |
| Deletes ~/.local/bin/{executable} from your environment. New sessions can't start it; running sessions keep going. Its login, settings and package files stay. Set up installs it again. | (ships as drafted) | Names the file; what goes, what stays, how to undo. |
