## Pages: Settings → Memory and Settings → Rules

Group "Pages" of release M1 "Memory and rules": part M-08 (Settings → Memory,
desktop and phone, including the page side of M-10's search) and part M-09
(Settings → Rules). Both are M1 and need no M2 part.
The mockups use made-up content. Every
`file:line` below is `main` at `77f8ddec7`, opened for this section.

Owner decisions applied (settled, not re-offered): the names **Rules**,
**Memory**, **Handled for you**, **Between Assistants**, **How I work** stand;
**Forget** is gone for good at once after a confirmation that names what goes,
with no bin; the phone app follows direction B of
`clo-212/04-mobile-design.html` on branch `reports/clo-212-mobile-assistant` at `1b5686e83` (a thread with a Now bar), and section
"Phone app (direction B)" places both pages in it.

### Shared ground for both parts

#### What Settings → Memory shows today

`web/src/routes/settings/memory.tsx` (283 lines) renders, in order:

| Region | Today | Lines |
|---|---|---|
| Category heading and purpose | "Memory" · "Private preferences the assistant uses." | `registry.ts:34`, `index.tsx:158-159` |
| Privacy note | "Only you can see these. Teammates, admins, your sessions and connected apps can't. Server operators can read the server database." and "The assistant uses them when they fit; what you say in a message always wins." | `memory.tsx:183-186` |
| Switch | **Use my preferences in the assistant** (`assistant.settings {preferences_enabled}`), shown only when the Assistant is allowed | `memory.tsx:189-209`, `memory.tsx:25` |
| Add | **Add a preference** textarea, **Applies to** pills (All my workspaces · This workspace), **Add** | `memory.tsx:211-223`, `memory-row.tsx:21-28` |
| Forgotten notice | A callout with **Undo** and **Dismiss** after a forget | `memory.tsx:224-239` |
| Search | A client-side filter over the preference text | `memory.tsx:240-245`, `memory.tsx:108-111` |
| List | One `PreferenceRow` per preference: text, scope badge, Off badge, source line ("You said in the assistant · 14 Dec", "Added in Settings", "Imported"), Updated and Last used. Desktop: **Edit**, **Turn off**, **Forget** as visible ghost buttons; phone: the same three behind an `Ellipsis` menu. Forget confirms inline with `forgetWarning` | `memory.tsx:251-271`, `memory-row.tsx:30-36`, `:129-145`, `:150-161`, `:16-17` |
| Empty | "Nothing remembered yet" · "Tell the assistant "remember that I prefer table output", or add a preference above." | `memory.tsx:274-278` |
| Export and import | One file with preferences, the team-memory notes the member typed and the environment recipe; **Export…**, **Import…**; an optional encrypted sign-ins file | `memory.tsx:280`, `memory-portable.tsx:103-141` |

Addressing: Settings is `?page=settings&id=<category or entry id>`
(`web/src/lib/url-state.ts:7-14`, `:33-35`), and Settings already carries an
`entry` key (`url-state.ts:16`, `:37`, `:58`). Today `entry` is a preference id
that highlights a row for 1.5 s and is then dropped from the address
(`memory.tsx:29-35`, `:113-123`). The Assistant's Saved notice links there
(`web/src/lib/assistant-actions.ts:190`). The settings route does not move
focus when only `entry` changes (`index.tsx:99`).

A second page is also called Memory: the top-level team notes page
(`web/src/routes/memory/index.tsx:325`, nav label `web/src/lib/surfaces.ts:41`,
its own copy says "Team memory belongs to a workspace",
`routes/memory/index.tsx:334`). It links to Settings → Memory
(`routes/memory/index.tsx:314`).

Approval rules today live in Settings → Assistant as **Approval rules**
(`web/src/routes/settings/approval-rules.tsx:12`, rows at `:49-82`, mounted at
`assistant.tsx:143`), read with `assistant.rules`
(`internal/protocol/assistant.go:32-33`, `web/src/lib/api.ts:833-834`).

#### How M relates to today's page

| Today | With M switched on |
|---|---|
| Category **Memory** | Stays **Memory**. Its body becomes the document browser |
| **Use my preferences in the assistant** | Stays at the top of Memory, same setting (`preferences_enabled`, `internal/protocol/assistant.go:231`), relabelled **Use my memory in the Assistant** |
| Preference list and **Add a preference** | Move to **Rules**: plan D.10 migrates each preference to a judged rule. **Add a preference** becomes **Add a rule** on the Rules page |
| Forget with **Undo** | Forget is a purge with no Undo (decided). The confirmation names what goes |
| Client-side search over preferences | One server search over memory, the log and earlier conversations (M-10) |
| **Export and import** (one file) | Stays on Memory, unchanged, below the browser. The folder export and `cfd memory pull/push` are release D (part D-11) and are not in M |
| Approval rules in Settings → Assistant | Stay where they are, unchanged. Rules and Approval rules link to each other in one line each |
| `entry=<preference id>` links | Resolve to the migrated rule; the page replaces the address with the Rules link |

**While M's switch is off** the Memory page is exactly today's page. The
release switch is M1's server option `-assistant-memory`, announced as
feature `assistant-memory` in `server.info` (M-14a). The dashboard
reads features from `info.features` (`web/src/lib/types.ts:979`) with one hook
per feature (`web/src/store/hooks.ts:213` is the pattern); M adds
`useAssistantMemory()` there and a `memory` boolean to `Gates`
(`registry.ts:7`), set in `index.tsx:75`. The M registry entries are gated on
`g.memory`, and today's entries (`registry.ts:63-65`) on its absence. The
Rules category does not exist (no visible entry). Only
one string changes for everyone: the Memory category's purpose becomes "What
your Assistant remembers for you.", which reads true both ways (decided so the
category type needs no gate-aware purpose).

#### Information architecture and addresses

Two categories in the **You** group, in this order after **Watches**:
**Memory** (existing id `memory`) and **Rules** (new id `rules`), then
**Assistant**. Rules gets its own sidebar row because people open it often
(`engineering/styles.md:20-32`). Approval rules stay in **Assistant**.

| Target | Address | Works with the Assistant off |
|---|---|---|
| Memory, first folder | `?page=settings&id=memory` | yes |
| A folder | `?page=settings&id=memory&entry=procedures/` (trailing slash) | yes |
| An entry | `?page=settings&id=memory&entry=procedures/release-checklist.md` | yes |
| An entry's History at a version | `…&entry=procedures/release-checklist.md@2` | yes |
| Quarantined list | `…&entry=:quarantined` | yes |
| Keep or remove list | `…&entry=:review` | yes |
| Team notes of a workspace | `…&entry=team/shop/` | yes |
| Rules | `?page=settings&id=rules` | yes |
| One rule (opens its detail) | `?page=settings&id=rules&entry=rul-mig1` | yes |
| A rule's History at a version | `…&entry=rul-rel2@1` | yes |
| Approval rules (unchanged, in Settings → Assistant) | `?page=settings&id=approval-rules` | yes |

- `entry` becomes the persistent selection on both pages: opening pushes a
  history entry, so Back closes the document on a phone. Paths are unique per
  member (plan D.2), `[a-z0-9-/.]` only, so `@` and a leading `:` never collide.
  Search text is not addressed.
- A missing entry, a forgotten one and another member's look identical:
  "That entry does not exist. It may have been forgotten." The server returns
  one not-found for all three.
- No new query key: `url-state.ts` already keeps `entry` for Settings.

#### Client calls (seam S6)

The dashboard's convention is a camelCase method on `api` calling a dotted
method (`api.ts:620-631`, `:833-834`, `:1228-1232`). `memory.*` is taken by
team notes (`internal/protocol/memory.go:13-19`) and `assistant.rules` by
approval rules (`internal/protocol/assistant.go:32-33`). So the member's memory
sits under `assistant.memory.*` and its rules under
`assistant.memory.rules.*` (plan D.8: Rules is the `rules/` folder). The verb
lists and their params are the owners': entries (M-02, with `undo` specified
in M-04) `list`, `read`, `edit`, `forget`, `share`, `quarantine_keep`,
`quarantine_drop`, `search`, `history`, `undo`, `review`; rules (M-07) `list`,
`read`, `add`, `edit`, `set_state`, `undo`, `lift_hold`, `remove`. Every entry
method that names one entry takes `path` (the active entry at that path; for
the quarantine methods, the quarantined one) or `id` (any entry). The page
reads by `path` or `id`, but every change it sends (edit, review, forget,
share, quarantine keep and drop, and the chip's undo) names the entry's
immutable `id` and the `expected_version` it showed, never a path alone; the
one exception is **New entry**, which sends a path with `expected_version: 0`.
A rule's change names the rule's `id` and `expected_changed_at`. The page
holds the `id` and version of the entry it shows and sends those, so a
change made elsewhere to that path answers the server's conflict, never a
change to another entry. The page uses only these:

| Client function (file `web/src/lib/api-memory.ts` after S6; before S6, one blank-line group in `api.ts`) | Method | Used by |
|---|---|---|
| `assistantMemoryList({ folder? })` | `assistant.memory.list` | folders with counts, entries of a folder, `limits`, `review` counts |
| `assistantMemoryRead({ path \| id, version? })` | `assistant.memory.read` | the document; accepts a legacy preference id and returns the migrated rule's id |
| `assistantMemoryHistory({ path \| id, from?, to? })` | `assistant.memory.history` | versions with bodies; with `from`/`to`, a `patch` the server makes with `go-difflib` (unified diff text starting `diff --git a/<path> b/<path>`) |
| `assistantMemoryEdit({ id, body, expected_version })`, or `({ path, body, expected_version: 0 })` for **New entry** only | `assistant.memory.edit` | Edit; `expected_version: 0` with a path that has no active entry is **New entry** |
| `assistantMemoryReview({ id, action: 'keep' \| 'retire', expected_version })` | `assistant.memory.review` | **Keep** and **Remove** on Keep or remove |
| `assistantMemoryForget({ id, expected_version })` | `assistant.memory.forget` | Forget, and Forget the words of a rule |
| `assistantMemoryShare({ id, share, expected_version })` | `assistant.memory.share` | the share control |
| `assistantMemoryQuarantineKeep({ id, expected_version })`, `assistantMemoryQuarantineDrop({ id, expected_version })` | `assistant.memory.quarantine_keep`, `…quarantine_drop` | Quarantined: Keep, and Drop |
| `assistantMemorySearch({ query, folder?, state?, limit: 20, cursor? })` | `assistant.memory.search` | the search box (entries through M-02; conversations and past questions through M-10) |
| `assistantMemoryUndo({ id, version })` | `assistant.memory.undo` | not used by the page; the memory chip's **Undo** (M-04), with the `entry_id` of the `screen` item (M-11a 3.6) |
| `assistantMemoryRules()` | `assistant.memory.rules.list` | Rules, with `budget: { bytes, limit, left_ids }`, and per rule and hold `waiting: { count, oldest_at, items: [{ kind: 'card', id, run_id, workspace_id, since }] }`: the calls held now because of that rule, the member's own only (fields M-07 provides) |
| `assistantMemoryRule({ id, from?, to? })` | `assistant.memory.rules.read` | rule detail and History patch |
| `assistantMemoryRuleAdd({ words, reason?, scope?, until?, merges? })` | `assistant.memory.rules.add` | **Add a rule** (a judged narrowing); with `merges: [ids]` (active judged rules only) the over-budget merge, which sets those `off` in the same transaction. The rule chip's **Save rule** sends `{ request_id }` instead (M-11a) |
| `assistantMemoryRuleEdit({ id, expected_changed_at, words?, reason?, until?, scope? })` | `assistant.memory.rules.edit` | Edit, and Keep on a lapsed rule; `until: null` and `scope: null` clear them |
| `assistantMemoryRuleState({ id, state: 'active' \| 'off', expected_changed_at })` | `assistant.memory.rules.set_state` | the switch, and **Undo** in the toast after Off or On (sets the state back) |
| `assistantMemoryRuleUndo({ id })` | `assistant.memory.rules.undo` | **Undo** in the toast after Edit (restores the rule it superseded; 24-hour window, M-07) |
| `assistantMemoryRuleRemove({ id })` | `assistant.memory.rules.remove` | **Remove** on a lapsed rule |
| `assistantMemoryRuleLiftHold({ id })` | `assistant.memory.rules.lift_hold` | Lift |

`assistant.settings {preferences_enabled}` stays the memory switch. The
opt-in to versions for migrated rules and entries (plan D.6) is the field
`memory_history` on the existing `assistant.settings` (M-02); the
page sends `assistant.settings {memory_history: true}`. The page re-reads on a member event for memory changes; its name is the
store designer's (today the page re-reads on the Assistant's preference
notices, `memory.tsx:50`, `:94`).

#### Registry (seam S7)

`registry.ts` gains, one member per line after S7:

- `CategoryID` member `'rules'`; category
  `{ id: 'rules', group: 'You', title: 'Rules', purpose: 'Your own words that change what your Assistant asks you about.', Icon: Shield }`
  and `width: 'xl'` on Memory (Rules keeps the default width). `index.tsx:145` passes `width={current.width}`
  to `PageBody` (`page-body.tsx:4`, xl is `max-w-6xl`).
- Entries (all `visible: (g) => g.member && g.memory`):
  `memory-enabled` (Memory: "Use my memory in the Assistant"; also needs
  `g.assistant`), `memory-browser` ("What your Assistant remembers"),
  `memory-search` ("Search memory"), `rule-list` (Rules: "Rules"),
  `rule-add` ("Add a rule"). `approval-rules` stays in `assistant`, unchanged.
- Today's three Memory entries get `&& !g.memory`,
  except `export-import`, which stays as is.

### M-08 Settings → Memory (M1)

**Rule the part adds.** A member can read every entry of their own memory as a
document with its header, correct it, see its versions, change who can read it,
and forget it for good, on desktop and phone, with the Assistant on or off; the
page never shows another member's entry or a count that includes one.

**Today.** As in "What Settings → Memory shows today" above. Reused parts:
`SettingsSection`/`SettingRow`/`TryAgain` (`routes/settings/layout.tsx:7`,
`:27`, `:60`), `ListRow` (`components/ui/list-row.tsx:4`), `InsetList`/
`InsetListItem` (`components/ui/inset-list.tsx:4`, `:16`), `Markdown`
(`components/ui/markdown.tsx:194`, with `overrides`), `parsePatch`
(`routes/diff/parse.ts:47`) and `FilePatch` (`routes/diff/patch-view.tsx:54`),
`AlertDialog` (`components/ui/alert-dialog.tsx:17`, a bottom sheet below 768 px
by `dialogContentClass('center')`, `components/ui/dialog.tsx:29-37`),
`RadioPills` (`components/ui/radio-pills.tsx`), `Badge`
(`components/ui/badge.tsx:5`), `Callout` and `FailureCallout`
(`components/ui/callout.tsx:7`, `components/ui/failure-callout.tsx:5`),
`EmptyState` (`components/ui/empty-state.tsx:9`), `Skeleton` with `useDelayed`
(`memory.tsx:69`), `RelativeTime`, `CountBadge`, `Collapsible`, `CodeBlock`
(`components/ui/code.tsx:14`), `Textarea`, `Input`, `FadeStrip`, `CopyButton`,
`errorSentence` (`memory.tsx:14`), `useIsMobile` (`lib/breakpoints.ts:7-9`,
phone is under 768 px). The server already makes unified diffs with
`go-difflib` (`internal/acphost/project.go:738`), so History reuses the
Changes view's parser and renderer; no diff library is added.

#### Desktop layout (1440)

Settings nav 224 px (`index.tsx:138`, `w-56`), then the Memory page in an
`xl` `PageBody` (1,152 px max, 24 px side padding: 1,104 px of content).

```text
┌ Memory ─────────────────────────────────────────────────────────────────────────────┐
│ What your Assistant remembers for you.                                              │
│ Assistant memory · only you can read it.            Use my memory in the Assistant (●)│
│ [🔍 Search memory, the log and earlier conversations                             ]  │
├──────────────┬────────────────────────┬─────────────────────────────────────────────┤
│ FOLDERS 200  │ PROCEDURES · 3   304   │ DOCUMENT (flex, about 600)                  │
│ ⛨ Quarantined 1│ release-checklist 14 Dec│ procedures/release-checklist.md   [Shareable]│
│ ▣ Keep or    │  Release checklist for…│ You said this on 14 Dec in the Assistant ·   │
│   remove   3 │ preview-deploys    4 Dec│ because CI is flaky on the release branch   │
│ ───────────  │  Every pull request in…│ this week · until 21 Dec · used 12 times     │
│ Rules      5›│ migration-numbering 1 Dec│ [Edit] [History 3] [Open the source]  [Forget]│
│ Decisions  2🔒│  Number a new migrat… │ Who can read it                              │
│ Lessons    2 │  [Shareable]           │ ○ Private  Unavailable: only notes in Private│
│              │                        │ ● Mine     You and your Assistant.           │
│              │                        │ ○ Shareable Also a teammate's Assistant …    │
│ Procedures 3 │ ─ Show 1 older ─       │ ─────────────────────────────────────────── │
│ Context    4 │                        │ ## Release checklist for shop  (Markdown)    │
│ Promises   1 │                        │ 1. Cut release/2026-12 …                     │
│ Private    1🔒│                        │ ▸ Header                                     │
│ Log        2🔒│                        │                                              │
│ Team: shop 2🔒│                        │                                              │
└──────────────┴────────────────────────┴─────────────────────────────────────────────┘
  Export and import (today's section, unchanged)
```

- **Compact header** : one 44 px row under the
  purpose line holds the privacy line on the left, `text-ui-sm text-muted`,
  "Assistant memory · only you can read it." with a tooltip "Teammates
  and admins cannot read it. Server operators can read the server database."
  (`CircleHelp` icon, `components/icons.ts`), and the memory switch on the right
  (`Switch` with its label). The search box follows at once, so the browser
  starts about 200 px below the page top instead of 389 px. The words
  "Assistant memory" are used wherever this page must be told apart from the
  team notes page: this header, the team notes page's link to it
  (`routes/memory/index.tsx:314`, hint "Settings → Assistant memory") and the
  Team folder's note. The settings nav and page title stay **Memory**.
- The browser block is as tall as the settings pane allows
  (`calc(100dvh - its top)`, at least 480 px). Each of the three panes scrolls
  on its own; the page above them does not move while reading.
- Panes are divided by 1 px `border-seam`, no shadows, inside one
  `rounded-panel` border (`styles.md:555-590`).
- **1024 to 1279**: the folder column becomes a `RadioPills` strip with counts
  inside a `FadeStrip` above two panes (entries 288 px, document flex).
- **768 to 1023**: two panes, entries 260 px, document flex; strip as above.
- **Under 768**: the phone layout below.

**Folder column** (`ListRow`, 28 px, 44 px on touch). Order and contents:

| Row | Leading icon (`components/icons.ts`) | Trailing | When shown |
|---|---|---|---|
| Quarantined | `ShieldOff`, `text-state-needs-you` | count | count > 0 |
| Keep or remove | `Archive` | count | count > 0 |
| Rules | `Shield` | count, then `ChevronRight`; opens `?page=settings&id=rules` | always |
| Decisions | `CircleCheck` | count, `Lock` | always |
| Lessons | `RotateCcw` | count | always |
| Procedures | `ListTodo` | count | always |
| Context | `BookMarked` | count | always |
| Promises | `Hourglass` | count | always |
| Private | `EyeOff` | count | always |
| Log | `ScrollText` | days, `Lock` | always |
| Team: *workspace* | `Users` | count, `Lock` | one per workspace the member is in, sorted by name |

Counts are active entries only, from `assistant.memory.list`. A `Lock` is never
alone: the row's accessible name says "read-only".

**Entry list** (`InsetList` with `onOpen` rows, two lines, 52 px; 60 px on
touch). Line 1: the file name without `.md` (`font-code text-ui`), date right
(`14 Dec`, `RelativeTime` for under 7 days: "2 h ago"). Line 2: the body's
first line of text, one line, `text-ui-sm text-muted`, with at most two badges
at its end: Shareable, Private, Inferred, Superseded, Retired, Quarantined.
Sorted newest change first. Superseded and retired entries are under
**Show N older** (`Collapsible`) at the list's end. The Log lists days, newest
first; Team lists note titles and authors ("by member-b").

**Document pane.**

1. Path heading: `h3`, `font-code text-ui font-medium`, `tabIndex=-1`, with a
   `CopyButton` named "Copy path". State badges after it.
2. Caption: one line, wrapping, `text-ui-sm text-muted`, in the plan's form
   (D.8). Built by `memoryCaption(entry)` from header fields:

   | Header | Caption start |
   |---|---|
   | `written_by: person`, `source: message` | "You said this on 14 Dec in the Assistant" |
   | `written_by: person`, `source: settings` | "You wrote this on 14 Dec in Settings" |
   | `written_by: assistant`, `source: message` | "Your Assistant wrote this on 4 Dec in the Assistant, from your words" |
   | `written_by: assistant`, `source: session` | "Your Assistant wrote this on 12 Nov from the session *Map the repository*" |
   | `written_by: assistant`, `confirmed: false` | "Your Assistant noticed this on 10 Dec from …" and "· inferred" before the count |
   | `written_by: server`, `source: question` | "Recorded by the server on 11 Dec from your answer to a session's question" |
   | `written_by: server`, `source: card` | "… from an approval card" |
   | `written_by: server`, `source: grant` | "… from a grant" |
   | `source: setup:*` | "You answered this on 2 Dec on the setup screen" |
   | `source: import` | "Imported on 14 Dec" |
   | `trust: team` or `outside` (quarantined) | "… after reading text from your team" / "from outside your team" and the source in brackets |

   Then, each only when present: "because *reason*" (with " (the Assistant's
   summary)" when the person did not state it, plan D.2), "until 21 Dec" or
   "until *event*", "used 12 times" / "used once" / "not used". Dates: "today
   09:41", "14 Dec", "14 Dec 2025" outside the current year.
3. Action row, visible buttons, `size="sm"`: **Edit** (secondary),
   **History** with the version count, **Open the source** (ghost, only when
   the source has a page the member can open), and at the row's end **Forget**
   (ghost, `Trash2`, `text-state-failed` on hover). Read-only folders show only
   **History** where versions exist and **Open the source**.
4. Share row: label **Who can read it**, a vertical `RadioGroup`/`Radio`
   (`components/ui/radio.tsx:6`, `:10`) with three options. Each option shows,
   under its name and before anything is chosen, who can read it:

   | Option | Line under it |
   |---|---|
   | Private | "Only you, and your Assistant in your own conversation. Never in a wake, a lookup or an export unless you tick it." |
   | Mine | "You and your Assistant." |
   | Shareable | "Also a teammate's Assistant, when it asks about your work in shop." |

   Choosing an option saves at once (`assistant.memory.share`); a failed save
   puts the old choice back with the server's text. An option that cannot be
   chosen here is disabled, its name muted, and its line replaced by one line
   "Unavailable: *reason*", one of:
   "applies to all your workspaces, so it cannot be shared." ·
   "written after reading a private note, so it cannot be shared." ·
   "quarantined entries cannot be shared." ·
   "comes from a question only you may answer, so it cannot be shared." ·
   "only notes in Private are private. Write a new entry there." (Private on
   an entry outside `private/`) · "notes in Private stay private. Write it as
   a new entry to share it." (Mine and Shareable on a `private/` entry).
   The folder decides whether an entry is private (decided so the share
   control never moves files between folders). Before release T is switched on
   (no `lookup.*` method advertised; the exact method is T's) the Shareable
   line adds: "No teammate's Assistant asks yet." Read-only folders show the
   class as a `Badge`, no control. Replacing the pills with radios means the
   unavailable state and its reason sit in the text, not only in a tooltip.
5. Body: `Markdown` with `overrides` for `img` (renders "Image: *alt* ·
   *address*" as text; the page loads nothing from outside the server) and for
   `a` (the existing `Link`, `markdown.tsx:100`). A quarantined body renders as
   its source text in `CodeBlock` with wrapping, never as Markdown.
6. **Header** (`Collapsible`, closed): a `dl` of every D.2 field in file order:
   id, path, kind, effect, scope (workspace name), share, state, written_by,
   source, trust, confirmed, said_at, reason, until, supersedes (a link),
   version.

**Edit.** The body turns into a `Textarea` (monospace, grows to 24 lines, then
scrolls), with a byte count shown from 75% of 8 KiB ("6.2 of 8 KiB"), **Save**
(primary) and **Cancel**. Only the body is editable; every header field is the
server's (plan D.2). Save sends `expected_version`; a newer version answers the
server's error, shown as is in a failed `Callout` with **Show the new version**.
Edit is offered in Lessons, Procedures, Context, Promises and Private.

**New entry.** A **New entry** secondary button at the top of the entry list in
Procedures, Context and Private: a name field (`a-z`, `0-9` and `-`, not starting or ending with `-`, at most 48
characters, plan D.2) shown with the folder prefix, and the body editor. The
entry is written by the person, trust person, confirmed. Decided because today's
page lets a person add (`memory.tsx:211-223`) and D.2 names the person as a
writer of these folders. Settled: `written_by: person`,
`trust: person`.

**History.** Spans the entry list and the document columns (the folder column
stays), so the diff has about 900 px at 1440. Title `h3` "Version 2 → 3" with
the path under it. Left, a 176 px list of versions, newest first: "Version 3 ·
today 09:30 · you", "Version 2 · 2 Dec · you", "Version 1 · 20 Nov · your
Assistant"; choosing one shows the change from the version before it:
`parsePatch(patch)` then `FilePatch` with no line numbers, wrapping at word
boundaries. Today `wrap` breaks anywhere (`break-all`,
`routes/diff/patch-view.tsx:363`); M adds a `wrapWords` prop that uses
`whitespace-pre-wrap` with `overflow-wrap: anywhere`, so lines break between
words and only a token longer than the line breaks inside. `RadioPills` above
it: **Changes · Whole text** (Whole text renders that version with
`Markdown`). Footer line: "Versions are kept for a year." (D.9). **Back to the
entry** returns. While History is open, the **History** button shows the
selection look (`bg-selection`, `aria-pressed="true"`), never the primary
look. No restore button in M; Edit is the way back.

**Forget.** `AlertDialog`, initial focus on **Cancel**.

- Title: "Forget procedures/release-checklist.md?"
- Directly under the title: "This cannot be undone. Forgotten entries are gone
  for good." (W-301)
- Body in two labelled parts (`h4`, `text-ui font-medium`):
  - **What goes**: "The entry and its 3 versions. Its search rows. Its lines
    in your log. The server keeps only its id and the time it was forgotten."
    For a shareable entry, also: "Teammates' Assistants can no longer read it."
  - **What stays**, led by the conversation line: "Your current conversation
    keeps it until New conversation. The conversation where it was said keeps
    it until you delete that history. Sessions already started keep the text
    they were given. Copies a connected app or agent made. Server backups taken
    earlier; restoring one forgets it again." For a narrowing rule's words,
    also: "The restriction: it shows on Rules as "Restriction kept" until you
    lift it."
- Buttons: **Forget for good** (`danger`), **Cancel**. On a phone the footer
  uses the decision footer's bottom inset (`stickyFooterClass`,
  `dialog.tsx:89`: 1rem plus `env(safe-area-inset-bottom)`), so **Cancel** sits
  at the same height as a decision's footer.
- After: the list drops the row, a `role="status"` line says "Forgot
  procedures/release-checklist.md.", focus moves to the next entry row, else the
  previous, else the folder's list heading.

**Open the source.**

| `source` | Opens |
|---|---|
| `message:<id>` | the Assistant conversation at that message (W-05's link; not verified until W merges). With the Assistant off the caption keeps the words and the button is not shown |
| `question:<id>` | `?page=needs-you&id=<id>` (`internal/push/need.go:179` per plan F.4) |
| `session:<id>` | `?run=<id>` |
| `card:<id>` | the card's session, or Activity when W-15 is in (not verified) |
| `grant:<id>` | `?page=settings&id=approval-rules` |
| `setup:*` | Settings → Assistant (How I work arrives with C-13) |
| `import`, `lookup` | no button in M |

**Quarantined** (`entry=:quarantined`). The entry list header:
"Quarantined · 1 of 50" and one line: "Written after your Assistant read text
from your team or from outside it. Never loaded and never shared until you keep
it." The list is for choosing only: each row shows path, date and the trust
("from outside your team"), no buttons. The document pane (on a phone, the
pushed document screen) shows, in order: the path heading and caption; the line
"Read in: *source*" (for example "Read in: a pull request comment on #421")
with **Open the source** when it has a page; the full text, inert, as plain
text in a wrapping `CodeBlock` (no Markdown, no links, no images); then one
pair **Keep** (secondary) and **Drop** (ghost). There is no share control; in
its place one line: "Not used and not shared until you keep it. No work waits on it." Drop uses the
Forget dialog titled "Drop context/payment-api-upgrade.md?" with **Drop for
good**. Keep needs no confirmation and moves the entry to its folder; its
caption then adds "kept by you on 14 Dec", and focus moves to the next
quarantined row, else the list header.

**Keep or remove** (`entry=:review`). Header line: "Unused for 60 days,
overruled twice, or saying the same as another entry." Each row shows the
reason ("Not used for 74 days", "You overruled it twice in the last 30 days",
"Says the same as context/shop-stack.md", with that path as a link), then
**Keep** and **Remove** (`assistant.memory.review` with `action: keep` or `retire`, above). Remove retires the entry: it stops loading, stays in
History and search marked Retired, and can be forgotten from there. Lapsed
rules are not here; they are on Rules.

**Superseded and retired entries.** Opened from search or **Show N older**.
A neutral `Callout` above the caption:
"Superseded on 4 Dec by procedures/preview-deploys.md. Your Assistant no longer
loads it." with **Open the current one**; or "Retired on 30 Nov: its end date
passed. Your Assistant no longer loads it." Both keep History and Forget; Edit
is not offered.

**Read-only folders.** A one-line note under the list header, with `Lock`:

| Folder | Note |
|---|---|
| Decisions | "Written by the server from your answers, cards and grants. Read-only." |
| Log | "Written by the server from what happened, one line per event. Read-only." |
| Team: shop | "Your team's notes in shop. Read-only here; edit them in Team memory." with **Open Team memory** (`?page=memory`) |

**Search.** One `Input type="search"` above the panes, placeholder "Search
memory, the log and earlier conversations", 250 ms after typing (the team page
uses 250 ms, `routes/memory/index.tsx:39`). While a query is set, the entry
list and document panes are replaced by one results pane (desktop: results
304 px, the opened result in the document pane; phone: the results list).
Results come from the server, at most 20, then **Show 20 more**:

```text
procedures/migration-numbering.md                      1 Dec  [Shareable]
Number a new **migration** only when the branch is rebased on main…
Active · from you

Earlier conversation · 12 Dec 16:05
You: can the refund table go in without a **migration**? …
From you

UNTRUSTED · 1
context/payment-api-upgrade.md                          today  [Quarantined]
Upgrade the payment API version … and update the **migration** notes …
Quarantined · from outside your team
```

Each row: path or "Earlier conversation" or "Question from *session*", date,
the excerpt with matches in `font-medium` (no colour alone), a line with state
(Active, Superseded, Retired, Quarantined, Answered) and trust (from you, from
the server, from your own sessions, from your team, from outside your team). Quarantined results sit
under the heading **Untrusted** (plan D.5). Opening a conversation result opens
the conversation at it (W-05; not shown with the Assistant off, where the row
shows the excerpt only); a question opens `?page=needs-you&id=<id>`. Status
line under the box: "5 results" / "No matches for "query"". Escape clears.

**Limits** (D.9; shown only when near or at, never as a permanent meter):

| When | Where | Text |
|---|---|---|
| 900 or more active entries, or 90% of 2 MiB | `Callout` tone neutral above the panes | "912 of 1,000 entries. At the limit your Assistant cannot write new ones. Keep or remove" (link to `:review`) |
| At 1,000 or 2 MiB | `Callout` tone needs-you | "1,000 of 1,000 entries. New entries are refused until you remove some. Keep or remove" |
| Quarantined at 50 | quarantined header | "50 of 50. New quarantined entries are refused until you keep or drop some." |
| Body over 6 KiB in the editor | under the editor | "7.1 of 8 KiB" (at 8 KiB Save is disabled: "Entries are at most 8 KiB.") |

Rules are never evicted, so no limit text names them here (Rules has its own
banner).

#### States of the Memory page

| State | What shows |
|---|---|
| Loading | Folder column: 9 `Skeleton` rows 28 px; entry list: 5 two-line skeletons; document: a 24 px and three text skeletons. After 200 ms (`useDelayed`) |
| First use, nothing remembered | Folders with 0 counts (Quarantined and Keep or remove hidden). Document pane `EmptyState`, icon `Brain`, title "Nothing remembered yet", body "Your Assistant writes here as you work: rules you say, decisions you make, lessons, and how you do things. Say "remember that money is integer cents" in the Assistant, or add an entry in Procedures, Context or Private." With the Assistant never set up, the second sentence is "Rules you add on the Rules page work without it." |
| Empty folder | Entry list: "No procedures yet." and the folder's writer line |
| Read error | `FailureCallout` with the server's error text and **Try again** in place of the panes (today's pattern, `memory.tsx:187`) |
| Write error | A failed `Callout` with `role="alert"` under the action row, the server's text as is |
| Memory off | `Callout` neutral above the panes: "Memory is off. Your Assistant does not read or write memory. Your rules still apply. You can still read, edit and forget everything here." Enforced rules stay enforced and judged rules still load |
| Temporary chat | `Callout` neutral: "Your current conversation is temporary: your Assistant does not read or write memory in it until New conversation. Rules still apply." (from `assistantStatus.temporary`, `lib/assistant-types.ts:145`) |
| Assistant off | `Callout` neutral: "The Assistant is off. Everything here stays readable, and Edit and Forget work." The memory switch is hidden as today (`memory.tsx:189`); **Open the source** hides for conversation sources |
| At a limit | The limits table above |
| Read-only folder | Note with `Lock`; no Edit, Forget, New entry, share control |
| Quarantined entry | "Read in: *source*", the full text inert in `CodeBlock`; badge Quarantined; one Keep and Drop pair instead of Edit; no share control, the line "Not used and not shared until you keep it. No work waits on it." |
| Superseded or retired | The callouts above; no Edit |
| Entry changed while open | A neutral line above the body: "Changed since you opened it." with **Show the new version**; the reader's scroll stays |
| Link to a missing entry | "That entry does not exist. It may have been forgotten." in a neutral `Callout` above the panes, and the first folder |
| Member switch | The page is keyed by identity as today (`memory.tsx:37-41`); the next member's page starts empty and loading |

#### Phone layout (390; also 360 and 430)

Ships in M inside today's phone Settings: the Settings list, then a category
with **‹ Settings** (`index.tsx:137-156`). Memory adds two levels below it,
each a full-width screen in the same scroll area:

1. **Memory list** (`?page=settings&id=memory`): heading, purpose, the compact
   header (privacy line, then the memory switch on its own 44 px row), the
   search box, Quarantined and Keep or remove rows (when non-zero, with their
   counts, "Quarantined · 1") as an `InsetList` in needs-you tone, then the
   folders as an `InsetList` of 44 px rows with count and `ChevronRight`, then
   Export and import. Back from a folder or a document returns to this list at
   the same scroll position (the settings pane's scroll top is kept per
   `entry` level and restored on Back).
2. **Folder** (`entry=procedures/`): **‹ Memory** back button (ghost, as
   `index.tsx:148-155`), folder title `h2`, writer line, **New entry** where
   allowed, then the entry rows (60 px).
3. **Document** (`entry=<path>`): **‹ Procedures**, path heading, caption,
   share row (pills wrap under the label), body, Header. A bottom action bar,
   sticky, `bg-chrome` with a seam top border, 56 px plus
   `env(safe-area-inset-bottom)`: **Edit** · **History** · **Forget**, three
   equal 44 px buttons with icon above label (`Pencil`, `History`, `Trash2`).
   **Open the source** sits under the caption as a `link` button. Read-only:
   the bar holds only **History** (or no bar when there are no versions).

- **History at 390**: a screen with **‹ release-checklist**, the versions as a
  list (44 px rows); tapping one opens its change: `FilePatch` with `wrap` (no
  horizontal scroll), pills **Changes · Whole text** at the top. No page-level
  horizontal overflow at 360 (`styles.md:620-624`).
- **Forget at 390**: the same `AlertDialog`, which is a bottom sheet under
  768 px; **Forget for good** full width at the bottom, **Cancel** above it
  (`dialogFooterClass` is `flex-col-reverse`, `dialog.tsx:85`). The keyboard is
  never open there.
- **Edit at 390**: the editor fills the screen above the keyboard; the bar
  becomes **Cancel** · **Save** and stays above the keyboard
  (`--keyboard-inset`, `dialog.tsx:25`).
- **Search at 390**: results replace the folder list; opening a result pushes
  the document screen; Back returns to the results with the query kept.
- Focus: opening a level focuses its `h2`/`h3`; Back focuses the row that
  opened it (the pattern of `index.tsx:121-130`).

#### Phone app (direction B)

Applies when the phone app's B shell exists; M ships the dashboard phone
layout above, and the shell reuses those screens unchanged.

- **Reached from** two places, each with links to both pages, drawn as one
  frame "Getting there" (390): the drawer's Settings group, which in the mockup
  lists "What you've told me · 3" and "Tools the Assistant can use"; with the
  owner's names it lists **Rules · 5** and **Memory** (counts: active rules;
  Memory has none); and Now → Handled for you, whose top row, where the mockup
  shows "What you've told me · 3", reads **Rules · 5 · Memory**, two links. A
  rule chip's "Saved in Rules" link in the thread opens the rule
  (`?page=settings&id=rules&entry=rul-…`). A memory write chip opens the entry.
- **The pages are pushed screens** over the thread with a back arrow, as the
  mockup's decision page and session detail are. The composer is not shown.
- **No Now bar in Settings pages**: on every Memory
  and Rules screen the Now bar is hidden; its four counts read as tabs and
  would take the thumb zone the page needs. The bottom belongs to the page: the
  document's action bar on Memory, **Add a rule** docked on the Rules list. The
  Now bar returns when the person goes back to the thread. Urgent items still
  reach the person by push and in the thread.
- The mockup's "What you've told me" sheet content maps here: the quoted words
  with date and Undo are Rules rows; "Always comes to you" is the Rules floor
  line below; the preset and "Wakes today" lines are How I work (C-13), not M.

#### Accessibility (Memory)

- Selected option of a segmented control: M changes the shared component
  (`components/ui/radio-pills.tsx:25`): the selected item adds a 1 px `ring-accent`
  outline and a 12 px `Check` before its label, in dark and light. This
  changes every `RadioPills` (Memory's strip and Changes · Whole text, and the
  decision view's Desktop · Phone · Compare), and `engineering/styles.md:284-290`
  says so in the same change.

- Keyboard order: heading, memory switch, search, folder rows, entry rows,
  path heading, action row (Edit, History, Open the source, Forget), share
  pills (one tab stop, arrows move, `styles.md:284-290`), body links, Header.
  `j`/`k` are not added.
- Opening an entry focuses its path heading; closing History focuses
  **History**; closing Edit focuses **Edit**; closing the Forget dialog with
  Cancel focuses **Forget**; after a forget, see above.
- Names: folder row "Procedures, 3 entries"; read-only rows add ", read-only";
  entry row "release-checklist, 14 Dec, Shareable"; History button "History, 3
  versions"; Forget "Forget procedures/release-checklist.md"; share group
  "Who can read it"; search box "Search memory, the log and earlier
  conversations"; results region "Search results" with a `role="status"`
  count; the action bar `role="toolbar"` "Entry actions".
- Badges carry words, never colour alone; the Quarantined row's tone is backed
  by its count and name.
- Contrast: tokens only (`text-text`, `text-muted`, `state-*`), so the light
  theme is held by `web/src/design-system.test.ts` (`styles.md:9-12`). Diff
  colours are the Changes view's.
- Reduced motion: no new motion beyond `PageBody`'s fade.

#### Components (M-08)

| Region | Reuse (file:line) | New file (component) |
|---|---|---|
| Page body, intro, switch | `routes/settings/memory.tsx:37-41` (identity key), `layout.tsx:7`, `:27` | `routes/settings/memory-browser.tsx` (`MemoryBrowser`; `MemorySection` renders it when `server.info` announces the feature `assistant-memory`, else today's body) |
| Folder column and phone folder list | `components/ui/list-row.tsx:4`, `inset-list.tsx:16`, `count-badge.tsx:5` | `routes/settings/memory-folders.tsx` (`MemoryFolders`) |
| Entry list, Quarantined, Keep or remove | `inset-list.tsx:4`, `relative-time.tsx:5`, `badge.tsx:5`, `collapsible.tsx:6` | `routes/settings/memory-entries.tsx` (`MemoryEntries`), `routes/settings/memory-review.tsx` (`QuarantinedList`, `ReviewList`) |
| Document | `components/ui/markdown.tsx:194`, `code.tsx:14`, `copy-button.tsx` | `routes/settings/memory-document.tsx` (`MemoryDocument`, `EntryActions`, `EntryEditor`) |
| Caption | none | `routes/settings/memory-caption.ts` (`memoryCaption`, pure) |
| Share control | `components/ui/radio.tsx:6`, `:10` | `routes/settings/memory-share.tsx` (`ShareControl`) |
| History | `routes/diff/parse.ts:47`, `routes/diff/patch-view.tsx:54` (new `wrapWords` prop, `:363`) | `routes/settings/memory-history.tsx` (`EntryHistory`) |
| Selected segmented option | `components/ui/radio-pills.tsx:25` | change only |
| Forget | `components/ui/alert-dialog.tsx:17` | `routes/settings/memory-forget.tsx` (`ForgetDialog`, also used by Rules) |
| Search | `components/ui/input.tsx` | `routes/settings/memory-search.tsx` (`MemorySearch`) |
| Client calls and types | `lib/api.ts:417` (`call`, exported by S6), `:606` (`api`) | `lib/api-memory.ts`, `lib/memory-types.ts` |
| Registry, width | `routes/settings/registry.ts:5`, `:27-42`, `index.tsx:145` | changes only |

**Requirements with named tests (M-08).** Unit tests run with vitest in
`web/`; end-to-end specs in `web/e2e/`.

| Requirement | Test |
|---|---|
| With the feature `assistant-memory` not announced the page is today's page, byte for byte in its labels | `memory.test.tsx` "keeps today's preferences page while the assistant-memory feature is not announced" |
| Folders list in the fixed order with counts; Quarantined and Keep or remove only when non-zero | `memory-browser.test.tsx` "lists every folder with its count in order" |
| `entry=<path>` opens the entry and stays in the address; Back closes it on a phone | `memory-browser.test.tsx` "opens an entry from the address and keeps it there"; `settings-memory.mobile.spec.ts` "a phone goes Memory, folder, entry and back with focus on the row it left" |
| Caption follows the plan's form for every writer and source | `memory-caption.test.ts` "writes the caption for each writer, source, reason, until and use count" |
| Read-only folders show who writes them and offer no Edit, Forget, share control | `memory-browser.test.tsx` "a read-only folder names its writer and offers no edit" |
| Forget names the versions and the hold, purges, and moves focus | `memory-forget.test.tsx` "names every version and the kept restriction before forgetting"; `settings-memory.spec.ts` "Forget removes the entry, its versions and its search hits" |
| History shows the server's patch through FilePatch | `memory-history.test.tsx` "shows versions newest first and the change from the one before" |
| Share: each option says who can read it before a choice; an unavailable one says Unavailable and why | `memory-share.test.tsx` "shows who can read under each option and Unavailable with its reason" |
| Quarantined: the list only selects; the reader shows the source, the full text inert, one Keep and Drop pair and no share control | `memory-review.test.tsx` "a quarantined entry opens in the reader as plain text with its source and one Keep and Drop" |
| History spans both columns, is titled Version n → m and wraps at word boundaries | `memory-history.test.tsx` "History is titled with both versions and breaks lines between words" |
| Forget splits What goes and What stays and leads What stays with the conversation | `memory-forget.test.tsx` "lists What goes, then What stays starting with the conversation" |
| The compact header holds the privacy line and the switch above search | `memory-browser.test.tsx` "the header row holds Assistant memory and the switch, then search" |
| The selected segmented option has an outline and a check in dark and light | `radio-pills.test.tsx` "the checked pill shows a check and an accent ring"; `design-system.test.ts` contrast of `ring-accent` on the canvas in both themes |
| Back on a phone keeps the Memory list's scroll position | `settings-memory.mobile.spec.ts` "Back from a document returns to the list where it was" |
| Images in a body are never loaded | `memory-browser.test.tsx` "renders an image as its alt text and address" |
| Search rows show path, date, state, trust; quarantined under Untrusted | `memory-search.test.tsx` "groups quarantined results under Untrusted with state and trust" |
| A missing link, a forgotten one and another member's read the same | `settings-memory.spec.ts` "member-b opening member-a's entry link sees the same notice as a missing entry" |
| member-b's page never lists, counts or finds member-a's entries | `settings-memory.spec.ts` "member-b's folders, counts and search hold none of member-a's entries" |
| A member switch shows no entry of the previous member | `memory-browser.test.tsx` "a member switch clears the list before the next member's arrives" |
| Edit supersedes; a stale edit shows the server's error | `settings-memory.spec.ts` "a stated preference shows as a dated entry with its source and an edit on the page makes version 2"; `memory-document.test.tsx` "a stale save shows the server's error and Show the new version" |
| Every change the page and the memory chip send names the entry's id and the version shown, never a path alone (New entry excepted) | `memory-document.test.tsx` "TestPathReuseCannotShareOrUndo: Edit, Share, Forget, Keep, Drop and Remove send the shown entry's id and version; after the entry is retired elsewhere and a new one takes its path, Share answers the server's conflict and the new entry is unchanged"; `memory-chip.test.tsx` "Undo sends the item's entry id and version" |
| A quarantined entry waits for Keep or Drop and holds up no session's work; the page says nothing is waiting on it | `memory-review.test.tsx` "a quarantined entry says it is not used and that nothing waits on it" |
| Limits show only near or at | `memory-browser.test.tsx` "shows the entry limit at 900 and refuses wording at 1,000" |
| Memory off, temporary chat and Assistant off say so and keep the page working | `memory-browser.test.tsx` "memory off, temporary chat and Assistant off each show their line" |
| No page overflow and a thumb-zone action bar at 360, 390, 430 | `settings-memory.mobile.spec.ts` "the document's actions sit in a bottom bar without horizontal overflow at 360, 390 and 430" |
| Forget confirms in a bottom sheet on a phone, Cancel at the decision footer's inset | `settings-memory.mobile.spec.ts` "Forget confirms in a bottom sheet with Cancel at the footer inset and returns focus" |
| Keyboard reaches every action in order | `settings-memory.spec.ts` "keyboard alone opens, edits, shows history and forgets an entry" |
| Address keeps `@version` and `:quarantined` | `url-state.test.ts` "keeps a memory path with a version in the settings entry" |

Page object: `web/e2e/pages/memory-settings.ts` (`MemorySettings`: `folder(name)`,
`entry(path)`, `document`, `actions`, `history`, `forgetSheet`, `search`,
`quarantined`, `review`), on the pattern of `web/e2e/pages/wizard.ts`.

**Size (M-08).** Code about 1,950 (browser 350, folders 120, entries 150,
review 180, document 300, caption 80, share 90, history 180, forget 90,
search 180, client calls and types 150, registry/index/url changes 80); unit
tests about 940; end-to-end specs and page object about 450; guide about 150.
About **3,490**. The plan's 1,800 does not hold: H.6 prices one settings page
with its spec at about 2,000, and this is a three-pane browser with search,
history and review lists.

**Needs / order.** M-02 (entries, versions, counts, share), M-04 (quarantine
state, which M-08 only reads), M-06 (forget, retire, hold), M-10 (conversation
and question results in search; the page shows entry and log results without
it), W-05 (conversation links), S6 and S7. Stubs until they land: a fake
client implementing `api-memory.ts` from the made-up example content for unit tests and
mockups. M's own files: everything here except the conversation links and
M-10 rows can be built before W merges.

**Proof steps.** M1's proof "remember" (H.2): the stated preference opens as a
dated entry with its caption and source; a correction on the page makes
version 2 and History shows the diff; the quarantined entry from an outside
read is listed under Quarantined and is not loadable until kept; member-b's
search and counts hold none of member-a's entries. Acceptance step 24:
yesterday's decisions are found by the search box. M-08 claims no clause of
acceptance step 25 (the private-note clause is M-05's).

**Open decisions (M-08).**
- Owner: rename the top-level team notes page to **Team memory** (pick; its
  own copy already says "Team memory"), so two pages are not both "Memory".
  Alternative: keep both names and add "Team notes are on the Memory page" to
  Settings → Memory.
- Owner: label for quarantined entries: **Quarantined** (pick, the plan's
  word, with its one-line explanation). Alternative: **Held for review**.
- Reviewer: one not-found for missing, forgotten and other members' entries
  (pick). Alternative: say "forgotten" for an entry the member forgot.

Decided: Preview as teammate is not in M; it arrives with T-03, which owns
the filter and adds the button beside the share control. History's patch is
made by the server with `go-difflib` (M-02's `history` returns it).

### M-09 Settings → Rules (M1)

**Rule the part adds.** Every rule a member has, in their own words, is listed
with its date, reason, scope, end, whether it is enforced or judged and how
often it applied, and the member can switch it off, edit it, read its history,
keep or remove it after it lapses, and lift a kept restriction, on desktop and
phone with the Assistant on or off; a rule typed on the page is always a judged
narrowing. M refuses a widening in the conversation, so the page
never shows one.

**While the switch is off after it was on** (`server.info` lists `assistant-rules`, not `assistant-memory`; M-14a), Rules stays listed for a member who has rules, read-mostly: rows, captions and Waiting on you show, and **Off**, **Lift** and **Forget** work; Add, **Edit**, **On** and Undo are not shown. Where the switch was never on, there is no Rules entry.

**Today.** Approval rules: `approval-rules.tsx:49-82` lists each with its
wording, source card, created and last used, and **Revoke**; empty "No rules
yet" with "Approve a card with Always approve…" (`:52-54`). Preferences, the
rows that become judged rules (plan D.10), are listed on Memory as above.
`Switch` exists (`components/ui/switch.tsx:6`; 28×16 px, `styles.md:261-265`).

#### Desktop layout

`xl` `PageBody` is not needed: Rules uses the default `md` width (768 px), read
top to bottom.

```text
Rules
Your own words that change what your Assistant asks you about.
┌ Add a rule ────────────────────────────────────────────────────────────┐
│ [ Ask me before … in your words                                      ] │
│ Applies to (All my workspaces | shop)  Until [none ▾]  Why (optional) │
│ [Add]  Judged: your Assistant applies it and can miss one. Typed here, │
│        it is judged.                                                   │
│ [Ask for an enforced rule]  Enforced: the server checks it every time. │
└────────────────────────────────────────────────────────────────────────┘
ENFORCED · 3
│ "Never merge into the release branch without me."        (●) On       │
│ [Enforced] [shop]                                                      │
│ You said this on 14 Dec in the Assistant · because CI is flaky on the  │
│ release branch this week · until 21 Dec · applied 12 times             │
│ Enforced as: asks you before any merge into release/* in shop.         │
│                                                   [Edit] [History 2]   │
│ Restriction kept · Review or lift                                       │
│ Asks you before closing any session in shop. Since 28 Nov · words      │
│ forgotten 12 Dec · applied 4 times                [Review] [Lift…]     │
JUDGED · 2
│ A judged rule is applied by your Assistant from your words. It can     │
│ miss one; when it does, nothing is done that an enforced rule stops.   │
│ "ask me about anything touching billing logic"            (●) On       │
LAPSED · 1
│ "don't launch new sessions on the payments service until the PCI       │
│ review is done"   [Ended 11 Dec] [shop]                                │
│ You said this on 1 Dec in the Assistant · because the PCI review is in │
│ progress · applied 2 times                                             │
│ It no longer applies.                         [Keep…] [Remove]         │
OFF · 1   ▸
ALWAYS COMES TO YOU
│ Questions with pictures, anything on a teammate's session, sign-ins    │
│ and keys, and anything that changes what your Assistant may do.        │
Approval rules from Always approve on a card are in Settings → Assistant. Open
```

- Groups in this order, each a `SettingsSection` with a `CountBadge`:
  **Enforced** (holds at the end of it), **Judged**, **Lapsed**, **Off** (a
  `Collapsible`, closed), **Always comes to you**, then the one-line link to
  Approval rules. Active rules come first. Empty groups are not shown. Within a group: newest said
  first.
- Row (`SettingRow` shape with its own markup, 12 px gutters):
  1. Words in quotes, `text-ui font-medium`, wrapping; never truncated.
  2. Badges: **Enforced** or **Judged**, scope
     (workspace name or "All my workspaces"), "Only *session tree*" when
     `work_id` is set.
  3. Caption, built like Memory's (`memoryCaption` handles rules): "You said
     this on 14 Dec in the Assistant · because … · until 21 Dec · applied 12
     times". Enforced rules count "applied" (the server counted it); judged
     rules count "used" from W-13's record of rules used (plan D.5) and show
     "Judged: not counted" while that record names none (M-07).
  4. Enforced only: "Enforced as: *server sentence*", the server's own words
     from the predicate (C.5).
  5. Controls on the row's right: a `Switch` (On/Off, visible text beside it)
     for active and off rules; under the caption, **Edit** and **History**
     (ghost, `sm`) as visible buttons.
  6. **Waiting on you** (only while the count is above 0): "Waiting on you:
     2 · oldest 1 h 20 min", a `Callout` line under the caption, with one link
     per waiting item ("Card on *session title*" opens Needs you at the card;
     "*session title*" opens the session). It reads the rule's `waiting` field
     from `assistant.memory.rules.list` (M-07, below) and re-reads on the
     member event for cards and questions, so an answered item leaves at
     once. A hold row shows the same line.
- **Off** applies at once. A toast (`Toaster`) confirms "Rule off: *words*"
  with **Undo** for 8 s, which calls `assistant.memory.rules.set_state` with
  `active` (a narrowing, so at once); On's toast undoes with `off`. Edit's
  toast "Rule saved" has **Undo**, which calls `assistant.memory.rules.undo`
  (it restores the rule the edit superseded, within M-07's 24 hours). Off
  on an enforced narrowing makes it apply to the next call, not to a card
  already open.
- **Edit** opens an inline editor in the row: words (`Textarea`), **Why**,
  **Until** (`Select`: No end · Today · Friday · In a week · Pick a date…),
  **Applies to** (`ScopePills`, `memory-row.tsx:21-28`), **Save** / **Cancel**.
  Under the words: "Changing the words does not change what is enforced. To
  change that, say it in the conversation." for enforced rules. Saving makes a
  new version that supersedes the old one (plan C.5).
- **History** opens the rule detail (`entry=rul-…`): desktop a right side sheet
  (`Dialog` variant `side`, 480 px), phone a pushed screen. It holds the full
  row, every header field, the versions with the same `EntryHistory` diff, and
  at its foot **Forget the words…** (ghost, danger) using `ForgetDialog`. For a
  migrated preference with no versions: "Earlier changes to this rule replaced
  it in place. Turn on Keep versions below to keep them from now on."
- **Lapsed** (until passed; the rule no longer applies): instead of the
  Enforced or Judged badge, one neutral `Badge` "Ended 11 Dec" (no `state-*`
  colour), the line "It no longer applies." and **Keep…** (secondary) and
  **Remove** (ghost), both visible on the row. Remove
  (`assistant.memory.rules.remove`) takes it off at once: it leaves the page, stays in History and search as Retired.
  Keep opens the Until select inline with **Keep** to confirm a new end
  (`assistant.memory.rules.edit`); the kept rule applies at once. Wording follows
  acceptance step 25 ("listed as lapsed with Remove or Keep").
- **Hold** (`held: true`, no words; M-07): a row with no quotes, title **Restriction kept ·
  Review or lift**, then the server sentence and "Since 28 Nov · words
  forgotten 12 Dec · applied 4 times". **Review** opens the detail (server
  sentence, scope, dates, no words). **Lift…** opens an `AlertDialog`: "Lift
  this restriction?" · "Your Assistant will no longer ask you before closing
  any session in shop because of it. Your other rules and the default still
  apply." · **Lift** (danger) · **Cancel**. Plan D.6: only the person lifts it.
- **Always comes to you**: one fixed, server-written line naming the floor
  (C.2), with no controls. Decided so the person sees what no rule changes.
- **Link to Approval rules**: one line at the page's end, "Approval rules
  from Always approve on a card are in Settings → Assistant." with **Open**
  (`?page=settings&id=approval-rules`). The Approval rules section in Settings →
  Assistant (`approval-rules.tsx:12`, `assistant.tsx:143`) gains one line,
  "Rules in your own words are on the Rules page." with **Open**
  (`?page=settings&id=rules`), shown only with `g.memory`; nothing else in
  it changes.
- **Keep versions** row at the page's end when migrated rules exist:
  `SettingRow` "Keep versions of rules from before memory" with a `Switch`
  that sends `assistant.settings {memory_history: true}` (M-02; it cannot be
  switched back); help "Until you turn this on, editing one of those rules
  replaces it." (plan D.6).

**Add a rule** (allowed with the Assistant on or off). The plan
lists `settings` as a rule source (`source_ref`, C.5) and today's page lets a
person add (`memory.tsx:211-223`). A typed rule is the person's own text from a
signed-in device; it is stored as a **judged narrowing**, because no model types
a predicate here and a judged rule can only make the Assistant ask more.
Beside **Add**, two short lines state both guarantees: "Enforced: the server
checks it every time." and "Judged: your Assistant applies it and can miss one.
Typed here, it is judged." **Add** is paired with the judged line, the kind a
typed rule is saved as, and **Ask for an enforced rule** (`link` button) with
the enforced line; on a phone each pair stacks, line first. It opens the
Assistant with the typed words in its composer, prefixed
"Make this an enforced rule: ", so the conversation can type a predicate (the
panel's way to prefill the composer is the panel's; not verified). It is hidden
with the Assistant off. Nothing typed here widens: the help under the field
says "A rule here can only make your Assistant ask you more." With the Assistant off the rule is saved
and waits with the others ("rules are data and wait"). Limits come from the
server (today's preference limits are 3 words, 12 to 500 characters,
`docs/assistant.md:847-849`); its error text shows as is.

**Over the always-loaded budget** (D.3: rules over 6 KiB). A needs-you
`Callout` at the top: title "Your rules are longer than your Assistant always
reads", body "Rules take 6.8 KiB; your Assistant always reads 6 KiB of them.
Until you merge some, it holds any step a rule it could not read might cover.
Enforced rules are checked in code whether or not it read them." **Merge judged
rules…** opens merge mode: a `Checkbox` on each judged rule, a sticky bar
"3 selected · 412 bytes" with **Merge** and **Cancel**. Merge shows one editor
prefilled with the selected words joined by new lines; **Save** writes one
judged rule and sets the selected ones `off` in one transaction
(`assistant.memory.rules.add` with `merges`; M-07). Enforced rules are
not selectable (merging them could only lose what the server types).

#### States of the Rules page

| State | What shows |
|---|---|
| Loading | Add field visible; 4 row skeletons, 72 px, after 200 ms |
| Empty | `EmptyState`, icon `Shield`, title "No rules yet", body "Say "ask me before merging anything" to your Assistant, or add one above." The floor line and the Approval rules link still show |
| Read error | "Couldn't read your rules" with the server's text and **Try again** (`approval-rules.tsx:77-81` pattern) |
| Write error | Failed `Callout` `role="alert"` in the row, server text as is |
| Assistant off | Neutral `Callout`: "The Assistant is off. Your rules are kept and wait. When you turn it on, it lists what resumes before anything passes." Every control still works (W-07) |
| Memory off | Neutral `Callout`: "Memory is off, but your rules still apply." Enforced rules stay enforced and judged rules still load |
| Temporary chat | Neutral `Callout`: "Your current conversation is temporary. Your rules still apply in it." |
| Over budget | The banner above |
| Lapsed, hold, off, superseded | As above; superseded versions only in History |
| Link to a missing rule | "That rule does not exist. It may have been forgotten." |

#### Phone (390; also 360 and 430)

- One column. **Add a rule…** is docked at the bottom of the Rules list
  (56 px plus `env(safe-area-inset-bottom)`, `bg-chrome`, seam top border), so
  it never scrolls away. It opens the add sheet (`Dialog` `bottom`), drawn as
  its own frame: words, Applies to, Until, Why, the two guarantee lines, **Ask
  for an enforced rule**, and **Add** pinned above the keyboard.
- A rule row: words full width; at the top right, the `Switch` and its visible
  "On"/"Off" text inside one `label` that is the target, at least 44 × 44 px
  (the 28 × 16 px track alone is too small, `styles.md:261-265`); badges and
  caption wrap below; **Edit** and **History** as
  two 44 px ghost buttons on the row's last line, left-aligned (no overflow
  menu, unlike today's preference rows, `memory-row.tsx:134-145`).
- Lapsed: **Keep…** and **Remove** side by side, full width halves. Hold:
  **Review** and **Lift…** the same.
- Rule detail and History are pushed screens with **‹ Rules**; Forget the
  words and Lift confirm in bottom sheets.
- In the B shell: reached from the drawer's **Rules · 5**, Handled for you's
  top row and a rule chip; the Now bar is hidden on every Rules screen (as for
  Memory).

#### Accessibility (Rules)

- Order: heading, banner (if any), Add field, then groups top to bottom; in a
  row: Switch, Edit, History, then lapsed or hold buttons.
- The `Switch` (Radix, `role="switch"`, `aria-checked`) is labelled by the
  rule's words (`aria-labelledby` the quote) and described by its caption, so a
  screen reader says "Never merge into the release branch without me, switch,
  on". A hold's buttons are named "Review restriction: asks you before closing
  any session in shop" and "Lift restriction: …".
- After Off, focus stays on the switch; after Remove or Lift, it moves to the
  next row's first control, else the group heading; the toast is
  `role="status"`.
- Each group is a `section` named by its heading with the count in the name.
- Contrast and motion as for Memory; Enforced and Judged are words.

#### Components (M-09)

| Region | Reuse (file:line) | New file (component) |
|---|---|---|
| Page | `layout.tsx:7`, `:27`, `:60` | `routes/settings/rules.tsx` (`RulesSection`) |
| Row, switch, inline editor | `components/ui/switch.tsx:6`, `memory-row.tsx:21` (`ScopePills`), `textarea.tsx:5`, `select.tsx` | `routes/settings/rule-row.tsx` (`RuleRow`, `RuleEditor`) |
| Detail and History | `dialog.tsx:29` (`side`), `memory-history.tsx` (M-08) | `routes/settings/rule-detail.tsx` (`RuleDetail`) |
| Add | `textarea.tsx:5` | `routes/settings/rule-add.tsx` (`RuleAdd`) |
| Budget banner and merge | `callout.tsx:7`, `checkbox.tsx` | `routes/settings/rule-merge.tsx` (`RuleBudget`, `RuleMerge`) |
| Hold and lapsed actions | `alert-dialog.tsx:17`, `memory-forget.tsx` (M-08) | in `rule-row.tsx` |
| Link to and from Approval rules | `approval-rules.tsx:12` (one line added) | in `rules.tsx` |
| Caption | `memory-caption.ts` (M-08) | none |

**Requirements with named tests (M-09).**

| Requirement | Test |
|---|---|
| Groups in order: enforced (holds last), judged, lapsed, off | `rules.test.tsx` "groups rules enforced, judged, lapsed, off" |
| A lapsed row has the neutral "Ended *date*" badge, not Enforced, with Keep and Remove visible | `rules.test.tsx` "a lapsed rule shows Ended with its date, never the Enforced badge" |
| Each row shows words, date, reason, scope, until, enforced or judged, count | `rules.test.tsx` "a row shows the words, caption and enforced sentence"; `settings-rules.spec.ts` "a rule said in the Assistant shows with its words, until date and Enforced (acceptance 2)" |
| Off applies at once with Undo | `rules.test.tsx` "Off saves at once and Undo turns it back on" |
| A lapsed rule offers Keep and Remove; Remove takes it off the page | `settings-rules.spec.ts` "after its end the rule is listed as lapsed and Remove takes it off (acceptance 25)" |
| A hold reads "Restriction kept · Review or lift" and lifts after confirmation | `rules.test.tsx` "a hold row has no words and lifts only after Lift"; `settings-rules.spec.ts` "forgetting a narrowing rule's words keeps the restriction until lifted" |
| The page never shows a widening or a Turn on control | `rules.test.tsx` "a list holding a widening row shows no row and no Turn on" |
| The judged limit is stated | `rules.test.tsx` "the Judged group states that a model applies it and can miss one" |
| Over 6 KiB: banner; merge only judged rules | `rule-merge.test.tsx` "the banner appears over the budget and only judged rules can be selected" |
| Add states both guarantees beside it and offers Ask for an enforced rule with the Assistant on | `rule-add.test.tsx` "Add shows the enforced and judged lines and opens the Assistant with the words" |
| A rule typed on the page is a judged narrowing from settings, with the Assistant off too | `settings-rules.spec.ts` "a rule typed on the page with the Assistant off is saved judged and listed" |
| Rules exists only with the feature; Approval rules stay in Assistant and each links to the other | `settings.test.tsx` "Rules shows only with assistant-memory and links to Approval rules, which link back" |
| member-b never sees member-a's rules, counts or holds | `settings-rules.spec.ts` "member-b's Rules page holds none of member-a's rules and a link to one reads as missing" |
| Phone rows keep Edit and History visible, switch in reach, no overflow | `settings-rules.mobile.spec.ts` "rule actions are visible buttons without horizontal overflow at 360, 390 and 430" |
| The switch and its On label share one target of at least 44 × 44 px | `settings-rules.mobile.spec.ts` "tapping the On label switches the rule and the target is at least 44 px" |
| Add a rule stays docked at the bottom while the list scrolls; no Now bar on Settings pages | `settings-rules.mobile.spec.ts` "Add a rule stays docked while scrolling and no Now bar shows" |
| Keyboard and screen-reader names | `settings-rules.spec.ts` "keyboard alone switches a rule off, edits it and opens its history; the switch is named by its words" |
| A rule or hold that holds calls shows how many, the oldest's age and a link to each; it leaves when answered (no silent wait) | `rules.test.tsx` "TestNarrowingWaitShownOnRuleAndSession: a rule with two waiting items reads Waiting on you: 2 · oldest 1 h 20 min with a link to each, a hold the same, a rule with none shows no line"; `settings-rules.spec.ts` "an enforced rule's card is linked from its row and the line leaves once it is approved" |

Page object: `web/e2e/pages/rules-settings.ts` (`RulesSettings`: `group(name)`,
`rule(words)`, `hold(sentence)`, `add`, `banner`, `detail`).

**Size (M-09).** Code about 1,200 (page 300, row and editor 220, detail 200,
add 120, merge 120, hold and lapsed 60, waiting line 60, client part 70,
links 10); unit tests about 600; specs and page object about 360. About
**2,160**; the
plan's 1,100 does not hold. The Rules guide (`docs/assistant.md` "## Rules",
which describes this page) is M-07's and counted there; the page's server
methods are M-07's too.

**Needs / order.** M-07 (rule rows, the hold, the predicate sentence), M-06
(forget keeps a hold), M-08 (caption, history, forget dialog), W-07 (rules wait
with the Assistant off). Widening and **Turn on** are release C1 (C-10) and
add to this page then. M's own files: all of M-09.

**Proof steps.** H.2: "ask me about migrations" shows on Rules as an enforced
rule with its words and until date, and switching it off on the page lets the
next matching call take its normal path. Acceptance step 2 (the Rules page
shows the chip's rule) and acceptance step 25, lapsed-rule clause (listed as
lapsed with Remove or Keep).

**Open decisions (M-09).**
- Owner: the floor line "Always comes to you" on Rules (pick: shown).
  Alternative: leave it out and name the floor only in the guide.

Decided: the mobile mockup's "What you've told me" becomes **Rules** in the
drawer and Handled for you, per the settled names.

#### What release C1 needs from these parts

| C1 part | Needs | Release |
|---|---|---|
| C-10 (widening rules) | the M-09 Rules page, to which it adds the widening section and **Turn on** | M1 |
| C-13 (How I work) | the `setup:*` source target on M-08's **Open the source** | M1 |
| C-11, C-12 | nothing from M-08 or M-09 | none |

### Screenshots the release needs

Dark first, `colorScheme: 'dark'` (`engineering/testing.md:1590`), test data
from the made-up example content only.

| Surface | 1440 | 390 | 360 and 430 | Light 1440 |
|---|---|---|---|---|
| Memory: document with caption, share, actions | yes | yes | yes | yes |
| Memory: History with diff | yes | yes | | |
| Memory: Forget confirmation | yes | yes (sheet) | | |
| Memory: Quarantined, entry open in the reader | yes | yes | | |
| Phone: getting there (drawer, and Now → Handled for you with Rules and Memory links) | | yes | | |
| Memory: phone list with search and the quarantined count | | yes | yes | |
| Rules: phone add sheet | | yes | | |
| Memory: Keep or remove | yes | | | |
| Memory: search with Untrusted | yes | yes | | |
| Memory: first use, empty | yes | yes | | |
| Memory: at the entry limit | yes | | | |
| Memory: folder list and entry list (phone levels) | | yes | yes | |
| Memory: M switch off (today's page) | yes | | | |
| Rules: full list with every group | yes | yes | yes | yes |
| Rules: lapsed, Keep… open | yes | yes | | |
| Rules: hold, Lift confirmation | yes | yes (sheet) | | |
| Rules: over-budget banner and merge mode | yes | | | |
| Rules: Assistant off | yes | yes | | |

### Wording (both parts)

| Surface | Text |
|---|---|
| Settings nav, Memory purpose | What your Assistant remembers for you. |
| Settings nav, Rules | Rules |
| Rules purpose | Your own words that change what your Assistant asks you about. |
| Registry entry labels | Use my memory in the Assistant · What your Assistant remembers · Search memory · Rules · Add a rule |
| Registry help: Use my memory | Turn off to stop your Assistant reading or writing memory. Rules still apply. |
| Registry help: What your Assistant remembers | Read, edit, share and forget what your Assistant remembers. |
| Registry help: Search memory | Search memory, the log and earlier conversations. |
| Registry help: Rules | Your rules, with Off, Edit and History. |
| Registry help: Add a rule | Type a rule your Assistant applies from your words. |
| Memory header line | Assistant memory · only you can read it. · tooltip: Teammates and admins cannot read it. Server operators can read the server database. |
| Team notes page link | Settings → Assistant memory |
| Memory switch label | Use my memory in the Assistant |
| Memory switch help, on | On. Your Assistant reads memory when it fits and writes what you ask it to keep. This setting applies only while Use the Assistant (Settings → Assistant) is on. |
| Memory switch help, off | Off. Your Assistant does not read or write memory. Your rules still apply. This setting applies only while Use the Assistant (Settings → Assistant) is on. |
| Search placeholder and name | Search memory, the log and earlier conversations |
| Search status | 1 result · 5 results · No matches for "*query*" |
| Search headings and rows | Untrusted · Earlier conversation · Question from *session* · Show 20 more |
| State words | Active · Superseded · Retired · Quarantined · Answered · Lapsed · Off |
| Trust words | from you · from the server · from your own sessions · from your team · from outside your team |
| Folder names | Quarantined · Keep or remove · Rules · Decisions · Lessons · Procedures · Context · Promises · Private · Log · Team: *workspace* |
| Folder writer lines | rules: "You, in your own words" · decisions: "The server, from your answers, cards and grants" · lessons: "The server starts them; your Assistant completes them; you can edit" · procedures and context: "Your Assistant writes them; you can edit" · promises: "Your Assistant writes them; the server closes them" · private: "You or your Assistant, in your own conversation" · log: "The server, from what happened" · team: "Your team's notes in shop. Edit them in Team memory" |
| Read-only notes | Written by the server from your answers, cards and grants. Read-only. · Written by the server from what happened, one line per event. Read-only. · Your team's notes in *workspace*. Read-only here; edit them in Team memory. |
| Team link | Open Team memory |
| Empty folder | No *folder* yet. |
| Show older | Show 1 older · Show 3 older |
| Entry buttons | Edit · History · Open the source · Forget · Copy path · New entry · Save · Cancel · Back to the entry · Show the new version · Open the current one |
| Caption parts | You said this on *date* in the Assistant · You wrote this on *date* in Settings · Your Assistant wrote this on *date* in the Assistant, from your words · Your Assistant wrote this on *date* from the session *title* · Your Assistant noticed this on *date* from *source* · Recorded by the server on *date* from your answer to a session's question / from an approval card / from a grant · You answered this on *date* on the setup screen · Imported on *date* · after reading text from your team · after reading text from outside your team · because *reason* · (the Assistant's summary) · until *date* · until *event* · inferred · used *n* times · used once · not used · applied *n* times · applied once · kept by you on *date* |
| Share label and items | Who can read it · Private · Mine · Shareable |
| Share lines (under each option) | Private: Only you, and your Assistant in your own conversation. Never in a wake, a lookup or an export unless you tick it. · Mine: You and your Assistant. · Shareable: Also a teammate's Assistant, when it asks about your work in *workspace*. · No teammate's Assistant asks yet. |
| Share unavailable | Unavailable: *reason* · applies to all your workspaces, so it cannot be shared. · written after reading a private note, so it cannot be shared. · quarantined entries cannot be shared. · comes from a question only you may answer, so it cannot be shared. · only notes in Private are private. Write a new entry there. · notes in Private stay private. Write it as a new entry to share it. |
| Header disclosure | Header |
| Editor | Name · *n* of 8 KiB · Entries are at most 8 KiB. |
| History | Version *n* → *m* · Version *n* · you · your Assistant · the server · Changes · Whole text · Versions are kept for a year. |
| Forget title | Forget *path*? |
| Forget confirmation | This cannot be undone. Forgotten entries are gone for good. |
| Forget, what goes | What goes · The entry and its *n* versions. Its search rows. Its lines in your log. The server keeps only its id and the time it was forgotten. · Teammates' Assistants can no longer read it. |
| Forget, what stays | What stays · Your current conversation keeps it until New conversation. The conversation where it was said keeps it until you delete that history. Sessions already started keep the text they were given. Copies a connected app or agent made. Server backups taken earlier; restoring one forgets it again. · The restriction: it shows on Rules as "Restriction kept" until you lift it. |
| Forget buttons and status | Forget for good · Cancel · Forgot *path*. |
| Quarantined header | Quarantined · *n* of 50 |
| Quarantined line | Written after your Assistant read text from your team or from outside it. Never loaded and never shared until you keep it. |
| Quarantined buttons | Keep · Drop · Drop *path*? · Drop for good |
| Quarantined reader | Read in: *source* · Not used and not shared until you keep it. No work waits on it. |
| Keep or remove header | Unused for 60 days, overruled twice, or saying the same as another entry. |
| Keep or remove reasons | Not used for *n* days · You overruled it twice in the last 30 days · Says the same as *path* |
| Keep or remove buttons | Keep · Remove |
| Superseded callout | Superseded on *date* by *path*. Your Assistant no longer loads it. |
| Retired callout | Retired on *date*: its end date passed. Your Assistant no longer loads it. · Retired on *date*: you removed it. |
| Changed while open | Changed since you opened it. |
| Missing link | That entry does not exist. It may have been forgotten. · That rule does not exist. It may have been forgotten. |
| Empty Memory | Nothing remembered yet · Your Assistant writes here as you work: rules you say, decisions you make, lessons, and how you do things. Say "remember that money is integer cents" in the Assistant, or add an entry in Procedures, Context or Private. · Rules you add on the Rules page work without it. |
| Memory off | Memory is off. Your Assistant does not read or write memory. Your rules still apply. You can still read, edit and forget everything here. |
| Temporary chat (Memory) | Your current conversation is temporary: your Assistant does not read or write memory in it until New conversation. Rules still apply. |
| Assistant off (Memory) | The Assistant is off. Everything here stays readable, and Edit and Forget work. |
| Limits | *n* of 1,000 entries. At the limit your Assistant cannot write new ones. Keep or remove · 1,000 of 1,000 entries. New entries are refused until you remove some. Keep or remove · 50 of 50. New quarantined entries are refused until you keep or drop some. |
| Read error | Couldn't read your memory · Couldn't read your rules · Try again (then the server's text) |
| Image in a body | Image: *alt* · *address* |
| Phone back buttons | ‹ Settings · ‹ Memory · ‹ *Folder* · ‹ *entry name* · ‹ Rules |
| Phone action bar name | Entry actions |
| Rules group headings | Enforced · Judged · Lapsed · Off · Always comes to you |
| Lapsed badge | Ended *date* |
| Rules badges | Enforced · Judged · All my workspaces · *workspace* · Only *session tree* |
| Enforced line | Enforced as: *server sentence* |
| Judged line | A judged rule is applied by your Assistant from your words. It can miss one; when it does, nothing is done that an enforced rule stops. |
| Switch text and toast | On · Off · Rule off: *words* · Rule on: *words* · Rule saved · Undo · Judged: not counted |
| Rule edit | Why · Until · No end · Today · Friday · In a week · Pick a date… · Applies to · Changing the words does not change what is enforced. To change that, say it in the conversation. |
| Lapsed | It no longer applies. · Keep… · Remove · Keep |
| Hold | Restriction kept · Review or lift · Since *date* · words forgotten *date* · Review · Lift… |
| Rule or hold row, calls held now | Waiting on you: *n* · oldest *1 h 20 min* · Card on *session title* · *session title* |
| Lift dialog | Lift this restriction? · Your Assistant will no longer “*server sentence, unchanged*” because of it. Your other rules and the default still apply. · Lift · Cancel |
| Floor line | Questions with pictures, anything on a teammate's session, sign-ins and keys, and anything that changes what your Assistant may do. |
| Link on Rules | Approval rules from Always approve on a card are in Settings → Assistant. · Open |
| Link on Approval rules | Rules in your own words are on the Rules page. · Open |
| Add a rule | Add a rule · Ask me before … in your words · Applies to · Until · Why (optional) · Add · Adding… · A rule here can only make your Assistant ask you more. |
| Add, guarantees | Enforced: the server checks it every time. · Judged: your Assistant applies it and can miss one. Typed here, it is judged. · Ask for an enforced rule · Make this an enforced rule: *words* |
| Phone add row | Add a rule… |
| Rules empty | No rules yet · Say "ask me before merging anything" to your Assistant, or add one above. |
| Assistant off (Rules) | The Assistant is off. Your rules are kept and wait. When you turn it on, it lists what resumes before anything passes. |
| Memory off (Rules) | Memory is off, but your rules still apply. |
| Temporary chat (Rules) | Your current conversation is temporary. Your rules still apply in it. |
| Budget banner | Your rules are longer than your Assistant always reads · Rules take *x* KiB; your Assistant always reads 6 KiB of them. Until you merge some, it holds any step a rule it could not read might cover. Enforced rules are checked in code whether or not it read them. · Merge judged rules… · *n* selected · *bytes* bytes · Merge · Cancel |
| Rule detail, migrated | Earlier changes to this rule replaced it in place. Turn on Keep versions below to keep them from now on. · Forget the words… |
| Keep versions row | Keep versions of rules from before memory · Until you turn this on, editing one of those rules replaces it. |
| Rule caption specials | Restriction kept since *date* · ended *date* · off since *date* |
| Aria names | *Folder*, *n* entries[, read-only] · *name*, *date*[, *badges*] · History, *n* versions · Forget *path* · Who can read it · Search results · Entry actions · Review restriction: *sentence* · Lift restriction: *sentence* · *Group*, *n* rules |
| B shell drawer and Handled | Rules · *n* · Memory · Saved in Rules (Handled for you's top row: Rules · *n* · Memory, two links) |

Server error texts (limits, version conflicts, refusals) are the store
designer's and show as the server sends them; today's conflict text is
`changed since you saw it` (`docs/assistant.md:865`).
