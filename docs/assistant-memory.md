# Control what your Assistant remembers
As a Cloudfield member, save personal notes and require approval for actions you choose.

## Turn it on

Server admins enable memory for all members. It's off by default.
Restarting interrupts connections. When memory is on, startup copies saved
preferences into rules. On the server, run

```sh
sudo cfd-server config set assistant-memory true
sudo systemctl restart cloudfield-server
```

Check the dashboard for folders in **Settings → Memory** and a **Rules** page.
Use a signed-in device. Even admins manage only their own entries here.

## Settings → Memory

1. Open **Context → New entry**. Use up to 48 characters.
   Separate groups of lowercase letters or digits with single hyphens.
   Enter Markdown and choose **Save**.
   Check the path `context/<name>.md` and author.
2. Check **Who can read it** before changing access. Choices save immediately.
   Look for the selected audience beside the entry.
3. Use **Search memory** to find the entry by its words. Search covers entries only. **Edit** makes
   you the author. Your own reason stays and an Assistant summary goes.
   After saving, compare versions in **History → Changes** or **Whole text**.

Turning off **Use my memory in the Assistant** stops Assistant reads and
writes. A temporary conversation does the same until **New conversation**.
Your rules still apply.

### Forget

Forgetting permanently removes the entry and its versions. It can leave
a restriction in force. Choose **Forget** and review **What goes** and
**What stays**. Only then choose **Forget for good**. Check that the entry
is gone and look in **Rules** for **Restriction kept**.

## Settings → Rules

A rule can only make your Assistant ask more often. **Enforced** means
Cloudfield checks every matching action. **Judged** means your Assistant
interprets your words and can miss them. Only enforced uses are counted.

### Ask in the Assistant

1. In the Cloudfield app, ask “Make this an enforced rule. Ask me before
   merging anything in shop.” Replace `shop` with your project workspace.
   Look for **Not saved yet**. Even a temporary conversation requires you
   to save the rule yourself.
2. Compare **Enforced as** with your intended action and scope. Check
   workspace, session and its subsessions, repository, branch or changed
   paths. Choose **Dismiss** for a mismatch.
3. Choose **Save rule**. Check for `Rule saved / Enforced`. If the result
   is judged, review **Enforce this** if offered. Verify it in **Settings →
   Rules**. Connectors cannot request rules.

### Add a rule

For a judged rule, fill in **Add a rule**, **Applies to**, **Until** and
optional **Why**. Choose **Add** and check **Judged**. **Ask for an enforced
rule** opens a draft in the Assistant instead.

### Change a rule

| Goal | Action and check |
| --- | --- |
| Stop asking | **Off** disables the rule. Check **Off**. The toast offers **Undo** for eight seconds. |
| Change scope, reason or expiry | **Edit** and check the caption. Editing enforced wording leaves the actual test unchanged. Request a new rule to change the test. |
| Forget wording | This ends a judged rule. For enforced rules, **History → Forget the words…** leaves **Restriction kept**. To remove that protection, choose **Lift… → Lift restriction** and check the row disappears. |
| Renew | In **Lapsed**, **Keep…** sets a new end. Check the active list. **Remove** hides a lapsed rule. |
| Fit more rules | If warned that rules exceed what the Assistant reads, use **Merge judged rules…**. Review the combined wording and check which rules remain on. |

## Edit your memory as files

Your admin also needs [`assistant-access` and `assistant-actions`](server-admin.md#server-options).
Anyone with the downloaded files can read them. Use a private location
outside your repository. On your computer, run

```sh
cloudfield member assistant memory pull ./memory
```

Check `wrote … to ./memory`. The destination must be new or empty and
cannot be a link. Only active entries export. To include private notes,
use `pull --private ./memory`. Quarantined, retired and replaced entries stay out.

Edit a file, then run this on the same computer. Push reads all regular
files except dotfiles and hidden directories. It saves all changes together.
Omitting a file never deletes, retires or shares anything.

```sh
cloudfield member assistant memory push ./memory
```

Check `PATH OUTCOME DETAIL` before answering `Push these changes? [y/N]`.
Look for `Pushed:` and review new entries in **Settings → Memory →
Quarantined**. Without a terminal, use `push --yes ./memory` to skip confirmation.

| File | Result |
| --- | --- |
| Matches current or retained older version | Unchanged. Windows line endings alone make no difference. |
| Current version | Change only body, `reason` and `until`. An edit creates a version by you with source `import`. |
| Expiry | Use a future date (`YYYY-MM-DD`) or a pending event like `session_ended:<run-id>` or `session_merged:<run-id>`. A session can be new. |
| New file | Start with two `---` lines, optionally enclosing `reason` and `until`, then Markdown. Missing or unknown IDs go to **Quarantined**. |
| Refusal | Restore server fields and unchanged Rules and Decisions. Pull fresh versions before reapplying stale edits. See [recovery](#troubleshooting). |

## Privacy

| Audience or folder | Access |
| --- | --- |
| **Mine** | You and your Assistant. **Procedures** and **Context** allow new entries. You can also edit **Lessons** and **Promises**. **Decisions** is read-only and stays empty in this release. Edit **Rules** separately. |
| **Private** | Create entries here for your own conversations only. No background reads, teammate lookups or automatic inclusion in folder exports. |
| **Shareable** | Cloudfield saves this choice, but teammates' Assistants cannot look up your entries yet. You cannot mark global, private, quarantined or person-only entries as shareable, or entries written after reading private notes. [Team memory](memory.md) is separate. |
| Expiry and review | Retired entries stay readable but stop loading. After 60 days unused, **Keep or remove** offers **Keep** or retirement with **Remove**, except rules and decisions. |

Check [storage, backups and member removal](privacy.md#assistant-memory-and-rules)
before relying on deletion.

## What the Assistant writes

The Assistant can write Lessons, Procedures, Context, Promises and Private
without a card. Its instructions discourage saving session, pull request
and CI state. Cloudfield cannot enforce that content limit. Review entries yourself.

A conversation keeps the lowest trust level it encounters, including
memory search results. New sandboxed Claude Code conversations start at
`server`. Other agents, unsandboxed conversations and resumes without
saved trust start at `outside`. Start a new conversation to reset.

| Level or event | Effect |
| --- | --- |
| `person` (your words), `server` (Cloudfield records) | Writes take effect. Your Assistant can change or retire kept entries and save preferences. |
| `own` (your sessions), `team` (teammates), `outside` (external text, including pull requests) | No retirement, preference saves or overwrites of kept entries. Writes go to **Quarantined**. Cloudfield records `own` writes as `outside`. Outside text read through [Assistant access](assistant.md#what-it-reads) counts too. Rule requests can lower trust. |
| **Quarantined** | No loading or sharing before **Review → Keep**. **Drop for good** permanently discards a suggestion. A conversation chip offers **Undo** for 24 hours if unchanged. |
| Private note read | Launches, messages, stops and other actions that use cards need your approval regardless of grants, approval rules or auto-approval until **New conversation**. [Immediate actions](assistant.md#what-it-can-do) can still run. Memory tools and rule suggestions still use their own checks. |
| New conversation or agent switch with `assistant-sandbox` | Stops a running turn first. A running Assistant with new activity can spend 50 seconds saving lessons with only memory tools and built-in guides. Skipped for temporary chats and memory off. Replacement proceeds even if saving fails. |

### Rules on approval cards

An enforced match overrides [grants](assistant.md#grants-and-pause),
[approval rules](assistant.md#approval-rules) and
[auto-approval](assistant.md#auto-approval). Check **Waiting on you** on
the rule for linked cards. These cards omit **Always approve**.

| Card explanation | Check |
| --- | --- |
| `Asked because of your rule` or `Asked because of a restriction you kept` | Check scope and overlapping approval rules. Picture questions, teammates' sessions, credentials and changes to Assistant authority already require you. |
| `did not fit in what I load` | Review omitted judged rules. Potential matches still ask. |
| `needs the session's changed files` or `Asked because your rules could not be read` | Read the attached error. Inspect the changes or rules before approving. |

## Recommendations, orders and buttons

With `assistant-screens` and memory enabled, these suggestions use things
you can already open. They never answer or hold up a session.

| Suggestion | Check |
| --- | --- |
| Recommendation | **Open question** in **Needs you**. Only you see your Assistant's pick alongside the agent's until the question changes or closes. An option named `none` can itself be the pick. |
| Order | Open a row. On phones use **Start**, **Next** and **Back**. Completed rows read **Answered**. |
| Button | Opens a session view, pull request, question, Needs you, Memory, Settings, Insights, Automations or workspace. On phones the Assistant closes first. |

## Turn memory off

Switching memory off keeps existing rules active. Members with rules retain
**Off**, **History**, **Forget the words…** and **Lift…**. Adding, editing,
reactivating, undoing, keeping and removing rules stop. Memory tools, the
entry index and suggestions stop. **Settings → Memory** returns to preferences.
Restarting interrupts connections. To disable memory, run on the server

```sh
sudo cfd-server config set assistant-memory false
sudo systemctl restart cloudfield-server
```

Check that **Settings → Memory** shows preferences again.

## MEMORY.md

Cloudfield rebuilds read-only `/assistant/MEMORY.md` at conversation open
and after forgetting. It appends the same rules, current authority and
active entry index to `CLAUDE.md` and `AGENTS.md`. Private notes stay out.
Enforced rules drop out first when space runs short. Cloudfield still checks
them. [Unattended turns](assistant.md#while-you-are-away) get plain
instructions and remove the file until the next conversation.

## Limits

| Item | Limit |
| --- | --- |
| Entries | 8 KiB each, 1,000 active totaling 2 MiB, 50 quarantined, 5,000 overall. Version retention is 365 days. |
| Assistant writes | 5 per turn, 50 in 24 hours |
| Rules | 200 active, 500 characters per rule, 300 for **Why** |
| Suggestions | 20 requests per hour, 3 rules per message, 8 questions per order, 64 bytes per button label |
| Files | 16 KiB for `MEMORY.md`. Each push accepts 1,050 files totaling 4 MiB. |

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
| `assistant.memory.rules.add: request <id> not found` | Ask for the rule again. The request is gone. |
| `<method>: the Assistant's memory is not switched on on this server` | The server runs with `assistant-memory` off |
| `assistant.memory.push: <path>: rules are changed on the Rules page; a push changes no rule` | Change the rule in Settings → Rules, then pull again |
| `assistant.memory.push: <path>: decisions are written by Cloudfield; a push changes none` | Put the decision file back as exported, or remove it from the folder |
| `assistant.memory.push: <path>: <field> is set by Cloudfield; change it on the Memory page` | Put the header line back as exported |
| `assistant.memory.push: <path>: this entry was forgotten on <date>; push does not bring it back. Remove its id line to add it as a new entry`, or `dropped on <date>` | Remove the file's `id` line, or the file |
| `assistant.memory.push: <path>: changed since the export: version <n> is current; pull again` | Pull into a new folder and make the change there |
| `assistant.memory.push: <path>: the push would keep <n> entries apart for review; at most 50 can wait` | Keep or drop entries in **Quarantined**, or push fewer new files |
| `assistant.memory.push: your memory or the folder changed since the preview; preview again` | Push the folder again to see a new preview |
| `assistant.memory.push: <path>: until <value> has already passed; a push does not retire an entry` | Set a later `until`. You can also restore the exported line in an edited file or remove it in a new file. |
| `assistant.memory.push: <path>: until <value> does not name a session id` | Write the session's run id after `session_ended:` or `session_merged:` |
| `signed in as a different member. Reload the page to push as the member you are signed in as.` | Check which member is signed in. Reload the page and push again under the intended account. |
| `<dir> is a link; pull into a new folder` | Pass a path that does not exist yet |
| `method not found: <method>` on file operations | Check `assistant-actions` and its prerequisite `assistant-access`. |
| `assistant.prompt: a new conversation is starting; send this again in a moment` | Send the retained draft again. Nothing queued. Check for `Saving what I learned before the new conversation failed:` and review unsaved notes. |
| `I can't stop asking about this yet.` | Rules can only add checks. Review the existing restriction. |
| `present: question … is at version … now`, `is no longer open` or `not found` | Refresh **Needs you** and request a new suggestion for an open question. For `needs a line`, include a description per row. |
| Server refuses the suggestion kind | Check `assistant-screens`. |

## Edit files in the dashboard

**Include private notes** exposes those notes in the download. In
**Settings → Memory → Memory as files**, choose **Export as .zip**.
Check `cloudfield-memory-<date>.zip`. Choose **Push a folder…** (ZIP on phones).
Check the counts, diffs and **Show header lines** before **Push**.
Resolve every refusal first. Check **Pushed** and choose **Review**.
