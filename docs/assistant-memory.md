# Assistant memory and rules

**Developer nightly only.** This guide needs a build newer than v0.10.0 and
the server option `assistant-memory`, which is off by default.

With the option on, the [Assistant](assistant.md) keeps a **memory** for
each member. These Markdown documents, called entries, belong to you and
your Assistant. You choose which entries to share in a workspace.
A **rule** is a sentence in your own words that
makes the Assistant ask you before it acts, such as "ask me before merging
anything".

## Turn it on

An admin of the server sets the option on the host and restarts the server
([Server options](install.md#server-options), [Upgrading to the Assistant's memory](install.md#upgrading-to-the-assistants-memory)):

```sh
sudo cfd-server config set assistant-memory true
sudo systemctl restart cloudfield-server
```

The dashboard then lists **Settings → Memory** as the memory below and
adds **Settings → Rules**. On a server that never had it on, nothing
changes. At every start with the option on, the server copies each
member's [preferences](assistant.md#preferences) into their memory as
rules ([Preferences you saved before](#preferences-you-saved-before)).

To turn it off again, run `sudo cfd-server config set assistant-memory false`
and restart. Rules saved while it was on keep applying, and for a member
who has rules **Settings → Rules** stays listed with **Off**, **History**, **Forget the
words…** and **Lift…**; the server refuses adding, editing, turning a rule
on, **Undo**, **Keep…** and **Remove** with
`<method>: the Assistant's memory is not switched on on this server`. The
memory tools, the entry index in `MEMORY.md`, rule chips and the memory
pages stop, and **Settings → Memory** shows your preferences as before.

## Settings → Memory

With Team lookups off, the header reads **Assistant memory · only you can
read it.** With lookups on, the header reads **Assistant memory** and
explains which notes teammates’ Assistants can receive.

The **Use my memory in the Assistant** switch replaces **Use my preferences
in the assistant**. When it’s off, the Assistant neither reads nor writes
memory, and your rules still apply. A [temporary
conversation](assistant.md#preferences) works the same until **New conversation**.

Entries sit in folders:

| Folder | Who writes it |
| --- | --- |
| **Rules** | You, in your own words. Opens Settings → Rules |
| **Decisions** | The server, from your answers, cards and grants. Read-only |
| **Lessons** | Your Assistant; you can edit |
| **Procedures**, **Context** | Your Assistant; you can edit or add |
| **Promises** | Your Assistant; you can edit |
| **Private** | You or your Assistant, in your own conversation |

**Quarantined** and **Keep or remove** appear above the folders when they
hold something. **Open Team memory** goes to your workspace's
[team memory](memory.md), which is a separate store.

Open an entry to read it as a document. Its caption says who wrote it and
when, why, until when, and how often it was used, for example `Your
Assistant wrote this on 14 Dec after reading text from outside your team ·
not used`. Its buttons:

- **Edit** changes the body, at most 8 KiB. Your edit makes you the
  author and drops a `because …` reason marked `(the Assistant's
  summary)`; a reason you wrote stays. A change made since you opened it
  fails with `entry <id> changed since you saw it, so nothing was changed; reload it`
  and offers **Show the new version**.
- **History** lists every version; open one for its **Changes** or
  **Whole text**. Versions are kept for a year.
- **Who can read it**: **Private** (only for entries in Private), **Mine**
  (you and your Assistant) or **Shareable** (a teammate's Assistant asking
  about your work in that workspace). With [Team lookups](install.md#server-options)
  off, teammates’ Assistants receive no entries. With lookups on, share
  a specific version from a signed-in device. Editing or restoring the
  entry returns it to **Mine**. Share the new version separately.
  When Team lookups start, entries without a record that you selected
  the current version return to **Mine**. To stop sharing a decision,
  choose **Mine** beside its **Shareable** badge.
- With lookups on, select **Preview as teammate** from a signed-in device
  to check the whole quote for this workspace and version. The quote
  includes the text, source, writer, date and version. A whole quote must
  fit in a 4 KiB answer. Rules stay personal.
- Unsharing or forgetting an entry removes saved answers that used it,
  including reused answers. Words already delivered cannot be recalled.
- **Review share suggestions** lets you check a proposed quote for a
  future lookup. Only you see it. **Share it** shares that version in
  the named workspace. **Not this one** dismisses the suggestion for
  that version. Neither choice sends a reply to the earlier request.
- **Forget** is below.

**New entry** in Procedures, Context or Private asks for a name of `a-z`,
`0-9` and `-`, at most 48 characters, saved as `<folder>/<name>.md`.

An entry with an end date, shown as `until <date>` in its caption, is
retired when the date passes: it stays readable, marked `Retired on <date>:
its end date passed. Your Assistant no longer loads it.`

**Keep or remove** lists entries not used for 60 days, rules and decisions
excepted. **Keep** keeps one; **Remove** retires it.

**Search memory** finds entries by their words.

### Forget

**Forget** opens `Forget <path>?` with `This cannot be undone. Forgotten
entries are gone for good.` and the server's lists of **What goes** and
**What stays** ([what Forget removes](privacy.md#assistant-memory-and-rules)).
**Forget for good** runs it.

## Edit your memory as files

With the server option `assistant-actions` also on
([Server options](install.md#server-options)), **Settings → Memory** shows
**Memory as files** below the folders; on a phone it is a row of the
Memory list.

**Export as .zip** downloads your memory as Markdown files on this
device, in `cloudfield-memory-<date>.zip`. Cloudfield keeps no copy of the
download. Each active entry is one file at `<folder>/<name>.md`, its header
between two `---` lines, then its body. Quarantined, retired and replaced
entries are left out. Private notes are left out of an export unless you
tick **Include private notes**. Anyone who can open the downloaded files
can read them.

**Push a folder…** takes a folder, or on a phone the `.zip`, and shows a
preview: `<n> unchanged · <n> edits · <n> new · <n> refused`, then a row
for each file that changes, refused files first, then edits, then new
files. An edit shows its body's diff under one line that names the header
lines that change; **Show header lines** shows those lines. **Push** saves
every change or none. While any file is refused, Push is off and the
preview says `Push is off: <n> files are refused. Undo those changes and
push again.` Afterwards the page reads `Pushed: <n> edits saved, <n> new
entries kept apart in Quarantined for your review.` with **Review**, which
opens the first new entry in **Quarantined**, marked `from a pushed
folder`. With no new file the line ends after the edits. A count of one
reads `1 edit` and `1 new entry`.

The same from the CLI:

```sh
cloudfield member assistant memory pull --private ./memory
cloudfield member assistant memory push ./memory
```

`pull` writes into a new or empty folder only; the destination itself may
not be a link. `push` reads every file
under the folder whose name does not start with `.`, prints `PATH
OUTCOME DETAIL` for each file that changes, and asks `Push these changes?
[y/N]` unless you pass `--yes`. It ends with `Pushed: <n> edits saved, <n>
new entries kept apart. Review them in Settings → Memory → Quarantined.`

In a file you change the body, `reason` and `until` (a date still ahead
such as `2026-12-31`, or `session_ended:<run id>` for a session you can
see that has not ended, or one that does not exist yet). Cloudfield sets every other
header line. Windows line endings (CRLF) read as plain line breaks, so
saving a file in a Windows editor changes nothing by itself. A new file starts with two `---` lines, or a header with
`reason` and `until`, then its body.

| File | What a push does |
| --- | --- |
| The same as your entry now, or as an older version of it that Cloudfield still holds | Nothing |
| A changed body, `reason` or `until`, at the entry's current `version` | Saves a new version, written by you, with source `import` |
| No `id` line, or an `id` that is not one of your entries | Keeps it apart in **Quarantined** until you keep it |
| Any change or new file in `rules/` or `decisions/` | Refused |
| Another header line changed | Refused |
| Changes at an older `version`, or any file at a `version` Cloudfield no longer holds | Refused: pull again |
| The `id` of an entry you forgot or dropped | Refused |

Edits to your entries are saved as new versions. New files are kept apart
until you keep them. Rules and decisions are changed only on their pages.
Push never deletes or forgets anything: an entry with no file in the folder
stays as it is, and a push never retires or shares one.

With Team lookups on, pushing an edit returns a **Shareable** entry to
**Mine**. The preview shows this change. Share the new version
separately. If the entry is open, choose **Show the new version** before
editing it. If you have an unsaved draft, copy it before choosing
**Cancel**.

With `assistant-memory` off, both answer `the Assistant's memory is not
switched on on this server`; with `assistant-actions` off, `method not
found: <method>`.

## What the Assistant writes

The Assistant saves to Lessons, Procedures, Context, Promises and Private
with its memory tools, and the conversation shows a chip such as `Kept
apart for your review: <path>` with **Review** and **Undo**. It cannot
write Rules or Decisions. The server does not stop it from storing pull
request, CI or session state in an entry; its instructions tell it never to
save session, PR or CI state as memory.

What a write does depends on the conversation's level: the least trusted
text it has read so far, from highest to lowest `person` (only your
words), `server` (Cloudfield's own records), `own` (your sessions), `team`
(a teammate's words) and `outside` (anything else, such as a pull request,
CI or a tool's error). A new Claude Code conversation with the server
option `assistant-sandbox` on starts at `server`; any other conversation
starts at `outside`. A level only goes down until **New conversation**.
Reading or searching the Assistant's memory lowers it to the least trusted
entry returned. With `assistant-sandbox` off, every conversation counts as
`outside`.

- At `person` or `server`, a write lands in its folder and the Assistant
  can change or retire an entry you kept.
- At `own`, `team` or `outside` a write is kept apart and a retire is
  refused; only a conversation at `person` or `server` writes an entry
  that takes effect or retires one. A kept-apart write lands in
  **Quarantined**: never loaded and never shared until you keep it, and
  the Assistant cannot change an entry you kept. A write from `own` is
  stored as from `outside`. Open it from **Review** or the Quarantined
  list, then **Keep** it into its folder or **Drop** it (`Drop for good`).

The Assistant's own memory write, retire and rule request never ask with
a card at any level; what they may do is the list above for the
conversation's level, or for `outside` in a conversation that read text
through [assistant access](assistant.md#what-it-reads).

**Undo** on a chip works for 24 hours and only while the entry has not
changed since.

After the Assistant reads an entry in Private, every action in that
conversation asks with a card that reads `This conversation has read a
private note, so I ask before I send anything.`, whatever your grants,
approval rules or auto-approval allow. **New conversation** ends that.

With the server option `assistant-sandbox` also on, **New conversation**
and a switch to another agent first give the Assistant one turn, of at
most 50 seconds, in which only its memory tools and the built-in guides
answer, to save what the conversation taught it. A turn still running is
stopped first. The turn runs only while the Assistant is running and the
conversation had a turn since the last one, and never in a temporary
conversation or with **Use my memory in the Assistant** off. If it fails,
the new conversation opens with `Saving what I learned before the new
conversation failed: <error>`; the conversation is replaced either way.
Until it is replaced, a prompt is refused with `assistant.prompt: a new
conversation is starting; send this again in a moment` and nothing is
queued; the dashboard keeps your text to send again.

## Settings → Rules

Rules come in two kinds:

- **Enforced**: the server checks it every time. It names an action, such
  as merging pull requests or launching sessions, and optionally a
  workspace, a session and its subsessions, a repository, a branch or the
  paths a session changed. **Enforced as:** shows the server's sentence,
  for example `I ask you first before I merge pull requests in shop`.
- **Judged**: your Assistant applies it from your words and can miss one.
  A judged rule is not counted.

A rule can only make the Assistant ask you more. A request to ask less is
refused with `I can't stop asking about this yet. For now, rules can only
make me ask more. Nothing changed.`

**Always comes to you** lists what asks whatever your rules say: questions
with pictures, anything on a teammate's session, sign-ins and keys, and
anything that changes what your Assistant may do.

### Add a rule

Type it under **Add a rule** (`Ask me before … in your words`), choose
**Applies to** (**All my workspaces** or the current workspace), **Until**
(**No end**, **Today**, **Friday**, **In a week** or **Pick a date…**) and
**Why (optional)**, then **Add**. A rule typed here is judged. **Ask for an
enforced rule** opens the Assistant with `Make this an enforced rule:
<words>` in the message box.

### Ask in the Assistant

Say "ask me before merging anything in shop". The Assistant shows a rule
chip with your words, **Enforced** or **Judged**, and the server's
sentence. Every rule request waits for you, at every level: the chip says
why, such as `Not saved yet: this conversation has read text from outside
your team.` (or `your sessions` or `a teammate` for the conversation's
level, `this is a temporary conversation`, `memory is off`), or at
`person` or `server` `Not saved yet: tap Save rule to keep it.`, with
**Save rule** and **Dismiss**. **Save rule** saves exactly what the chip shows; the chip
then reads `Rule saved · Enforced` or `Rule saved · I apply this myself and
can miss it`, with **Undo** for 24 hours. A judged chip may offer
**Enforce this** with the closest enforced rule. A rule request can lower
the conversation to `outside` until **New conversation**.

Only your own message in the Cloudfield app makes a rule: a request from a
connector's turn is refused with `Rules come only from your own message in
the Cloudfield app.` One message saves at most 3 rules.

### Change a rule

Each rule shows its words, badges for its kind and scope, and a caption
with where you said it, why, until when and, for an enforced rule, how
often it applied.

- **On**/**Off** switches it; the toast offers **Undo** for 8 seconds.
- **Edit** changes the words, **Why**, **Until** and **Applies to**.
  Changing an enforced rule's words does not change what is enforced; say
  the new rule in the conversation instead.
- **History** lists each wording as `Version <n> · <date> · <state>`.
  **Forget the words…** there opens the Forget dialog. A forgotten
  enforced rule stays as `Restriction kept · Review or lift`, still
  holding calls, until you choose **Lift…** and confirm **Lift this
  restriction?**. A forgotten judged rule ends.
- A rule whose end passed moves to **Lapsed** (`It no longer applies.`):
  **Keep…** sets a new end, **Remove** takes it off the page.
- When a rule holds cards now, the row shows `Waiting on you: <n> ·
  oldest <age>` with a link to each card.

When your rules do not all fit in `MEMORY.md`, the page shows **Your rules
are longer than your Assistant always reads** with **Merge judged
rules…**, which joins the judged rules you select into one. Until then the
Assistant asks before any step a rule it could not read might cover.

### Rules on approval cards

An enforced rule turns a matching action into a card even where a
[grant](assistant.md#grants-and-pause), an
[approval rule](assistant.md#approval-rules) or
[auto-approval](assistant.md#auto-approval) would pass it. Such a card
offers no **Always approve** and carries one line on why it asks:

| Line | When |
| --- | --- |
| `Asked because of your rule: "<words>"` | The rule covers the action |
| `Asked because of a restriction you kept` | A rule whose words you forgot covers it |
| `Asked because your rule "<words>" did not fit in what I load. Review your rules on the Rules page in Settings.` | A judged rule left out of `MEMORY.md` may cover it |
| `Asked because your rule "<words>" needs the session's changed files, and they could not be read: <error>` | A path rule could not read the session's changes |
| `Asked because your rules could not be read: <error>` | The server could not read your rules |

A row on Rules reads `Asks even where your approval rule "<wording>" would
pass` when the two overlap.

## Recommendations, orders and buttons

With the server option `assistant-screens` also on
([Server options](install.md#server-options)), the Assistant can show three
more things in the conversation. Each names questions, sessions or pages you
already reach; it answers nothing and no session waits on it.

- **A recommendation** on a question a session asked you: `The Assistant
  recommends B on "Checkout redesign"'s question, because …` with **Open
  question**. In Needs you the question shows `Your Assistant recommends B`
  in its decision, or `Your Assistant recommends: <option>` on its card,
  beside the agent's pick. Only you see your Assistant's
  recommendation, and only until the question changes or is answered; a
  teammate, a connector, or the session's owner while you control it does
  not. Once the question changes, the conversation reads `The question
  changed since this recommendation.` A question with an option whose id
  is `none` takes a recommendation of `none` as that option.
- **An order** of up to 8 open questions, such as `3 to answer`, one row
  per question; a row opens its decision, and one you answered elsewhere
  reads **Answered**. On a phone, **Start** opens the first, then one
  decision a screen with **Next** and **Back**, under a header such as
  `2 left · 1 new`.
- **A button** that opens a session view, its pull request, a page
  (Needs you, Memory, Settings, Insights, Templates or a workspace) or a
  question, labelled by the Assistant or, by default, **Open session**,
  **Open pull request**, **Open Needs you** or **Open question**. On a
  phone it closes the Assistant first.

The Assistant names the version of each question it read. A question that
moved on is refused with `present: question q-… is at version N now; read
it again and send that version`; one that took its default, or that you can
no longer answer, with `present: question q-… is no longer open`; and one
answered meanwhile, which Needs you no longer lists, with `present:
question q-… not found`. An order's row needs a line: one without is
refused with `present: question q-… needs a line`.

With `assistant-screens` off, the Assistant shows rule chips only, and any
other kind is refused with `` `assistant.present`: kind <kind> is not
switched on on this server ``. An older app shows `1 decision needs a newer
app` or `This needs a newer app` in place of these.

## Preferences you saved before

At each start with the option on, the server copies each member's
preferences into **Rules** as judged rules, off where the preference was
off. Changing one on the Rules page changes the preference too, so
switching the option off shows the preferences as you last left them.
Until you turn on **Keep versions of rules from before memory** on the
Rules page, editing one of those rules replaces it in place.

With the option on, the Assistant saves a preference itself only from a
conversation at `person` or `server`. Below that its save is refused with
`preferences are saved only from a conversation that has read nothing but
the member's words and server records; send a rule request with
aether_present so the member can tap Save rule`, and a request to remember
something shows a rule chip that waits for **Save rule**.

## MEMORY.md

The server writes `MEMORY.md` for each member into the Assistant's
read-only working directory `/assistant` (on the host,
`<data>/assistant/<member>/instructions/MEMORY.md`) and appends the same
text to the `CLAUDE.md` and `AGENTS.md` there. It holds your rules, a
summary of what the Assistant may do now (pause, grants, approval rules,
auto-approval) and an index of your active entries, at most 16 KiB in
all. When everything does not fit, enforced rules are left out first,
since the server checks them anyway. The server writes it again when the
Assistant opens a conversation and after a Forget; the Assistant cannot
edit it. A turn the Assistant starts on its own
([While you are away](assistant.md#while-you-are-away)) loads none of it:
the server writes the instructions alone to `CLAUDE.md` and `AGENTS.md`
and removes `MEMORY.md`, which the next conversation writes again.

## Privacy

Where memory and rules are stored, who can read them, and what **Forget**,
a backup restore and removing a member do are in
[Privacy](privacy.md#assistant-memory-and-rules).

## Limits

| What | Limit |
| --- | --- |
| Entry body | 8 KiB |
| Active entries | 1,000, holding at most 2 MiB |
| Entries in Quarantined | 50 |
| Entries in all states | 5,000 |
| Assistant writes | 5 a turn, 50 in 24 hours |
| Rules | 200; words at most 500 characters, **Why** at most 300 |
| Chips and screens from the Assistant | 20 requests an hour, 3 rules a message, 8 questions an order, button labels 64 bytes |
| `MEMORY.md` | 16 KiB |
| **Undo** on a chip | 24 hours |
| One push of a folder | 1,050 files, 4 MiB |

## Not in this release

- No Log folder and no team folders in Settings → Memory; team notes stay
  in [Team memory](memory.md).
- Nothing writes Decisions yet.
- Search covers entries only, not earlier conversations or questions.
- Judged rules are not counted.
- A rule's History is a plain list of versions, without a diff.
- The server does not yet enforce what kinds of content the Assistant may
  write to memory.

## Troubleshooting

| Message | Fix |
| --- | --- |
| `the entry is <n> bytes; the limit is 8,192` | Shorten the entry or split it |
| `you keep 1,000 active entries, the limit; retire or forget one first (Keep or remove)` | Open **Keep or remove**, or forget entries |
| `your active entries hold <n> of 2 MiB; retire or forget one first (Keep or remove)` | The same |
| `50 entries already wait for you to keep or drop; drop some first` | Open **Quarantined** and keep or drop entries |
| `entry <id> changed since you saw it, so nothing was changed; reload it` | Reload the entry and make the change again |
| `a rule is changed on the Rules page` | Edit rules in Settings → Rules |
| `You keep 200 rules; turn some off or remove them first.` | Turn rules off or remove lapsed ones |
| `This rule ended on <date>. Set a new end with Edit.` | Edit the rule's **Until** before turning it on |
| `assistant.memory.rules.add: request <id> not found` | The request is gone; ask for the rule again |
| `<method>: the Assistant's memory is not switched on on this server` | The server runs with `assistant-memory` off |
| `assistant.memory.push: <path>: rules are changed on the Rules page; a push changes no rule` | Change the rule in Settings → Rules, then pull again |
| `assistant.memory.push: <path>: decisions are written by Cloudfield; a push changes none` | Put the decision file back as exported, or remove it from the folder |
| `assistant.memory.push: <path>: <field> is set by Cloudfield; change it on the Memory page` | Put the header line back as exported |
| `assistant.memory.push: <path>: this entry was forgotten on <date>; push does not bring it back. Remove its id line to add it as a new entry`, or `dropped on <date>` | Remove the file's `id` line, or the file |
| `assistant.memory.push: <path>: changed since the export: version <n> is current; pull again` | Pull into a new folder and make the change there |
| `assistant.memory.push: <path>: the push would keep <n> entries apart for review; at most 50 can wait` | Keep or drop entries in **Quarantined**, or push fewer new files |
| `assistant.memory.push: your memory or the folder changed since the preview; preview again` | Push the folder again to see a new preview |
| `assistant.memory.push: <path>: until <value> has already passed; a push does not retire an entry` | Set a later `until`; in an edited file you can instead put the line back as exported, in a new file remove it |
| `assistant.memory.push: <path>: until <value> does not name a session id` | Write the session's run id after `session_ended:` or `session_merged:` |
| `signed in as a different member. Reload the page to push as the member you are signed in as.` | The dashboard signed in as another member after you picked the folder: reload the page and push again |
| `<dir> is a link; pull into a new folder` | Pass a path that does not exist yet |
