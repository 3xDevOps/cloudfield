# Knowledge

The knowledge store is replacing [team memory](../docs/memory.md). It holds the
workspace's **rules**, what every session in their scope must or must not
do, written once in full and kept as versions, beside today's team memory
notes.

**Not switched on yet.** The commands and methods below exist, but are left
out of `cfd help`, `cloudfield-internal --help`, the skill text, the
MCP tool list and every capability list, and the dashboard shows the
[Knowledge page](#the-knowledge-page) and a session's
[Context section](#the-context-section) only for a workspace with the
knowledge switch on. A session is given its rules only where the
workspace's knowledge switch is on; everywhere else the brief a session
starts with is still team memory's. Until the release
that delivers rules is switched on, use them only to try the store on a
private instance.

Each workspace has a **knowledge switch**, off for every workspace, old
and new. While it is off, every knowledge method a session calls is
refused with error code -32002, for example
`knowledge.propose: knowledge is not switched on in this workspace`. A
workspace admin turns it on with `workspace.settings` and
`"knowledge": true` (`false` turns it off); no command or dashboard
control does yet. Send it only to a server that has the switch: a server
from before it ignores `knowledge` and, given no other setting in the
call, resets message-others to everyone. A member's own calls over SSH
are not gated by it. With the switch on, a session's launch and every
later open give it the [context pack](#the-context-pack) in place of the
team memory brief; with it off, they give the brief as before.

## Items

An **item** is one entry in the store. It has a type, a scope, a state, a
trust level and versions; every change to its text adds a version and keeps
the earlier ones.

| Type | What it is |
| --- | --- |
| `rule` | What agents must or must not do, up to 2 KiB |
| directive | A rule that expires within 24 hours, such as "hold merges to main" |
| `knowledge`, `decision` | Today's team memory notes, copied with their ids |

**Scope** is where a rule applies: `workspace` (the default), `repository`
(a repository name), `path` (newline-joined globs), `member` (one member's
sessions) or `run` (one session).

**State** is `proposed`, `active`, `superseded`, `invalidated` (withdrawn
or rejected) or `expired`. A directive past its expiry reads as expired at
once; the server marks it so within a minute.

Team memory notes are still written, pinned, unpinned and removed with
`cfd memory`, whose commands and output are unchanged. The knowledge
methods read notes but refuse to change one.

## Session outcomes

A **session outcome** is what a session's `success` or `failure` report
says: its summary and next action, titled `success: <first line>` or
`failure: <first line>`, with the files of the session's latest diff.
Today team memory writes it as an `outcome` note
([memory.md](../docs/memory.md#what-is-captured-automatically)), and every such
note is an item here with the note's id.

In a workspace with the knowledge switch on, a report writes no note: the
outcome is stored only here, as an item with a `kn-` id, which
`cfd memory` does not list. A session that already has an outcome
note keeps it, and its later reports rewrite that note as before; a
session whose outcome is an item keeps the item if the switch goes off.

Whether a report has an outcome is decided when it is finalized, by team
memory's rule: none for an isolated session, or for one whose owner is
then pending, removed or a viewer. A later role change adds or
removes none. A summary holding a secret gitleaks finds is stored as
`(withheld: gitleaks rule <rule> at <line:col>)`. A session's later
report adds a version, and search shows the latest.

`knowledge ls` and `knowledge search` leave session outcomes out.
`knowledge search --sessions` (`sessions: true`) searches only them, of
the sessions whose workspaces you reach; `knowledge show` prints one.
Deleting a session deletes its outcome, unless it is a pinned note.
`cfd memory rm <id>` and `cfd memory rm --run <session>`
remove an outcome stored only here as they remove an outcome note, for
the same members, and for good. The `knowledge` methods refuse to change
one.

## Who may do what

| Action | Who |
| --- | --- |
| Read items | Every member who reaches the workspace, and their sessions |
| Write or propose a rule | A collaborator or admin; a session, as a proposal only |
| Make a workspace, repository or path rule active, edit, supersede or restore it | A workspace admin |
| The same for a `member` rule | That member, or a workspace admin |
| The same for a `run` rule | The session's owner, or a workspace admin |
| Withdraw an active rule | Whoever may make it active now; approving or writing it earlier is not enough |
| Reject a proposal | Whoever may make it active, or its author |

A rule written by a person who may make it active is active at once;
anyone else's is a proposal. `propose` always writes a proposal, and never
changes an active rule. A rule no person approved, in any state, is seen by
the session that proposed it and by members, never by another session. A
session cannot activate, edit, withdraw or restore anything, and an
isolated session cannot write at all. No connector can call these methods.
A rule for a session needs a writer who reaches every workspace that
session mounts, and reaches only readers who do.

A refusal, error code -32001, names the rule:

```
knowledge.activate: permission denied: a collaborator may propose a workspace rule; a workspace admin makes it active (knowledge.activate kn-7vdys4dfm4 at the version reviewed, docs/knowledge.md)
```

A text, `scope_ref` or withdrawal `reason` holding a secret gitleaks
finds, a NUL byte, or a `<team-memory` or `<cloudfield-context`,
`-preferences`, `-reference` or `-handoff` tag is refused. A session writes
at most 20 notes and items in all. A rule whose text, directive flag and
scope equal an active rule's, or a proposal the same person wrote from the
same session, is refused with error code -32003 naming that rule.

## The Knowledge page

The dashboard's **Knowledge** page sits beside **Memory** in the navigation
while a workspace you reach has the knowledge switch on, and follows the
switch as it changes. Until the dashboard has read the server live, not
from its saved copy, the page shows nothing. It acts on the workspace chosen at its top, the
dashboard's active workspace; while that workspace has the switch off, the
page says so and reads nothing. It has one tab, **Rules**: proposals, then
the active directives and rules, each with its exact text, scope, version,
approver or proposer, expiry and id. A collaborator sees proposals last.

| Button | On | Calls |
| --- | --- | --- |
| **Write rule** | The page, where you may make the chosen scope active | `knowledge.write`, with a scope and, for a directive, an expiry 1 to 12 hours ahead |
| **Propose rule** | The page, anywhere else, including a session the page cannot confirm is yours | `knowledge.propose`, with the same fields |
| **Edit** | A rule or directive | `knowledge.write` with `id` and the version shown |
| **Edit** | A proposal | `knowledge.propose` with `id` and the version shown, so it stays a proposal |
| **Withdraw** | A rule or directive, or your own proposal | `knowledge.invalidate`, with an optional reason |
| **Send a go** | A directive | `knowledge.supersede` with the go you type, as a directive expiring when the one it replaces would have |
| **Approve** | A proposal | `knowledge.activate` at the version shown |
| **Reject** | Someone else's proposal | `knowledge.invalidate`, with an optional reason |

A button shows only where [Who may do what](#who-may-do-what) lets you
act; a refusal shows the server's error as it is. **Withdraw**, **Reject**
and **Send a go** first read the item again, and refuse with
"changed since this page read it" if its state or version moved: the
server's `knowledge.invalidate` and `knowledge.supersede` take no version,
so a change in the moment between that read and the call is not caught.
The page reads again when a directive expires and when its browser tab
comes back into view.

`knowledge.list` returns at most 100 items, newest first, and has no way
to ask for older ones; the page says so when a list reaches 100. The page
does not show how many sessions acknowledged a rule yet.

The dashboard gateways serve only the knowledge methods the Rules tab
calls (`knowledge.list`, `show`, `write`, `propose`, `activate`,
`supersede` and `invalidate`), and refuse each one, with error code
-32002, for a workspace whose switch is off. The `cloudfield gui` gateway
does not resend a knowledge change whose answer was lost.

## Commands

| Command | What it does |
| --- | --- |
| `cfd knowledge ls [--type T] [--state S]` | List items, newest first. `--type preference` lists your own private preferences, to you only |
| `cfd knowledge search WORDS` | List active items matching any word, best first |
| `cfd knowledge search --sessions WORDS` | List [session outcomes](#session-outcomes) matching any word, best first |
| `cfd knowledge show ID` | Print an item and every version of it |
| `cfd knowledge write [--scope S --ref R] TEXT` | Write a rule |
| `cfd knowledge write --directive --expires 4h TEXT` | Write a directive |
| `cfd knowledge propose ...` | Write a rule that waits for a person |
| `cfd knowledge edit --version N ID TEXT` | Write the next version; refused if the rule changed since version N |
| `cfd knowledge activate --version N ID` | Make the version of a proposal you reviewed active |
| `cfd knowledge supersede ID TEXT` | Replace an active rule with a new one in its scope, such as a hold with a go |
| `cfd knowledge withdraw [--reason R] ID` | Withdraw a rule or reject a proposal |
| `cfd knowledge restore ID` | Bring back a withdrawn rule; an expired directive stays expired |
| `cfd knowledge context --session SESSION` | Print the context pack that session would get now, then why each line is in it |

A session uses `cloudfield-internal knowledge list|search|show|propose`, or the
MCP tools `cloudfield_knowledge_search` and `cloudfield_knowledge_propose`.

## Methods

A member's SSH connection serves every method below; the session socket
serves `knowledge.list`, `knowledge.search`, `knowledge.show`,
`knowledge.write` and `knowledge.propose`.

| Method | Parameters | What it does |
| --- | --- | --- |
| `knowledge.list` | `type`, `state`, `limit` | List items, newest first. `type: "preference"` lists the caller's own private preferences, to them only, `state` `active` (the default) or `stopped` |
| `knowledge.search` | `words`, `type`, `sessions`, `limit` | List active items matching any word, best first; `sessions: true` searches session outcomes only |
| `knowledge.show` | `id` | An item and every version of it |
| `knowledge.write` | `type: "rule"`, `text`, `scope`, `scope_ref`, `directive`, `expires_at` | Write a rule or directive; with `id` and `expected_version`, write the next version of that rule |
| `knowledge.propose` | as `knowledge.write` | Write a rule that waits for a person |
| `knowledge.activate` | `id`, `version` | Make the reviewed version of a proposal active |
| `knowledge.supersede` | `id`, `text`, `directive`, `expires_at` | Replace an active rule with a new one in its scope, such as a hold with a go |
| `knowledge.invalidate` | `id`, `reason` | Withdraw a rule or reject a proposal |
| `knowledge.restore` | `id` | Bring back a withdrawn rule; an expired directive stays expired |
| `knowledge.context` | `run_id` | The context pack that session would get now, and why each line is in it; reading it records nothing |
| `knowledge.delivery` | `run_id`, `text` | The newest pack that session was given, as its [Context section](#the-context-section) shows it |

Every method but `knowledge.context` and `knowledge.delivery` takes
`workspace_id`; a session's calls use its own workspace. Those two need
permission to view the session, and no session can call them.

## The context pack

The **context pack** is the text that replaces the team memory brief in
a session's instructions where the workspace's knowledge switch is on.
`knowledge.context` shows what it would hold now, to a member who may view the
session, refused while the session's owner or that member does not reach
every workspace it mounts. A member's own rules, pins and decisions go
only into that member's context packs and are listed in Details only for
that member; they stay searchable by everyone who reaches the workspace,
as for any team memory note ([Pin a note](../docs/memory.md#pin-a-note)). It has
two blocks:

- `<cloudfield-context>`: the active rules, directives and decisions a
  person approved whose scope covers the session, each in full with its
  id, version, approver and scope. A `path` rule counts once a file it
  matches is in the session's latest diff of any of its repositories, or
  its task names one (a word with a slash or a dot, such as `go.mod`, but
  not `./...`).
  Directives come first, then decisions, then path rules matching a
  changed file, then path rules matching only a named file, then the
  rest. The block holds at most 8 KiB: the longest run of items in that
  order that fits in full, then as many of the rest as fit by id with
  `cloudfield-internal knowledge show <id>`, then a line counting those
  left. Once one item is not in full, the pack is marked `overflow`. The
  member preview, `knowledge.context` and `cfd knowledge context`,
  lists every id, the counted ones as `omitted`. A path rule whose glob is not valid is
  left out and listed with the reason; `knowledge.write` refuses such a
  glob. The `hash` is a SHA-256 over each selected item's id, version and
  rendered text, sorted by id, those listed by id or counted included, so
  it changes only when an item in the block changes.
- `<cloudfield-reference>`: data, not instructions, framed as team memory
  is today: pinned notes by title, the session's own proposals, up to 10
  recorded decisions (decision notes nobody approved, those citing a
  changed or named file first), and the sessions that finished in the
  last 48 hours. It holds at most 2 KiB, dropping session lines first,
  then items from the end, and counting what it dropped in its last line.

Text from items, notes and tasks cannot open or close either block: every
pack tag in it is broken, and control characters are removed, keeping line
breaks and tabs in a rule's text.

### How a session gets it

A session in a workspace whose switch is on gets the pack when it
launches and at every later open. A launch or open reads the switch as it
starts and again as it writes the pack: one the switch went off for in
between writes what the switch off gives, records the pack as not given with
`withdrawn: the knowledge switch is off`, and leaves no context file;
a switch turned on in between applies from the next open, except on an
Enhanced launch's fresh conversation, below. A launch checks
its pack again as a Standard task that carries the pack is built, as its
Enhanced open starts, once its Enhanced agent has started and just before
its conversation opens with the system prompt, and as its task is sent; a
restore whose agent never opened a conversation checks the same way. A
purge or a switch-off between the write and one of these checks leaves
that pack out, recorded as not written with `withdrawn: a purge deleted its text`
or `withdrawn: the knowledge switch is off`, and the agent gets what the
switch off gives. Only a purge found as the Enhanced open starts, before
the agent starts, gives a pack resolved again. An Enhanced launch whose
switch was off builds its team memory brief again at the last two of
these checks, for the owner then: a note removed before is not in it, and
a switch turned on in between gives the pack the switch on gives. An owner
being handed off at that moment leaves the role card without the brief.
An Enhanced Claude Code conversation restored with its system prompt,
not adopted, is checked the same way once its agent has started and just
before the restore sends it: a pack withdrawn by then is left out and
recorded as not written, and a brief is built again for the owner then.
A Background session restored into a conversation whose turn did not end
is sent its task again with instructions checked the same way. A delivery
whose command was written stays given: a later purge or switch-off takes
the pack out of the files but never changes it. The server resolves the pack
and puts it after the role card and the co-author rule, where the brief
would be, on the agent's route in
[Agents](../docs/harnesses.md#agent-instructions-and-the-team-memory-brief): the
system prompt or developer instructions argument, the instructions file
written as the session is provisioned, the task argument, Enhanced
`systemPrompt.append`, or an Enhanced first message. The route carries
the pack within 8 KiB for its authority block and 2 KiB for its
reference block. Codex's `-c developer_instructions=...` carries it as a
quoted string, so there the whole pack also stays within 12 KiB once
quoted. What does not fit is listed under `Not shown (over budget)` by
id, with `cloudfield-internal knowledge show <id>` for its text. The
pack opens with
`<cloudfield-context session="<run>" version="<n>" hash="...">`, where
the version counts the session's packs with different authority blocks.
An Enhanced agent that takes instructions in its first message gets the
task and the pack as two text blocks of that message, the second opening
with a blank line. The session's transcript records the task alone.

A launch whose agent has no route, such as a Gemini, Cursor, Antigravity
or custom launch with no task, or whose command has no `{task}`, gets
what it gets with the switch off, and no pack is recorded.

The session's `/run/cloudfield/context.md` holds the whole pack the session
was given last, as `knowledge.context` renders it, whatever its route
carried. The launch writes it with the route, and every open that
records a pack rewrites it. The
file holds only a pack of the session's owner, and none with the switch
off:

- A launch with the switch off, or with no route, writes none.
- An open that finds the switch off, gives no pack because it cannot
  build one, or cannot write the file removes it.
- A handoff removes the previous owner's pack under the session's
  ownership hold, before ownership moves, and gives a Copilot or opencode
  instructions file that carries a pack or the owner's team memory brief
  the role card alone. An
  instructions file that cannot be rewritten is removed, the handoff
  goes on, and the timeline note `instructions file not rewritten: <error>`
  says why. A handoff that cannot remove a file it could not clear is
  refused with `take the context pack out of the session's files: <error>`,
  and the session stays with its owner. The next open writes the new
  owner's.
- Removing or purging a note or rule version a live session's pack
  holds, deleting a session a pack names, and turning the switch off
  each clear the files of every live session concerned at once, found
  from the session alone, also after a server restart: `context.md` is
  removed, and a Standard session's Copilot or opencode instructions
  file and its `instruction-arg` file get the role card alone, or what
  the switch off writes. A Standard session never given a pack gets
  them each time too: the role card alone with the switch on, and with
  it off what the switch off writes, the brief as it stands. A Standard
  launch or move does the same once its session's files are set up, so a
  note removed meanwhile is not in them, and a task that carries the
  brief is built again, as it stands, as its container is created. An
  instructions file that cannot be rewritten is removed, with the
  timeline note
  `instructions file not rewritten: <error>`. A session whose files
  cannot be cleared gets the timeline note
  `context pack not taken out of the session's files: <error>`; the
  removal, purge or switch-off still stands. Nothing is recorded, so a
  new conversation started before the next open has no pack.
- An open whose agent did not run while it was stopped (a resume after a
  pause, the wake of a VM kept in memory, a relaunch, a switch between
  Standard and Enhanced) removes it, as needed, before the agent runs
  again, also when a purge deleted the text of the pack it holds. One that cannot remove it fails with the error and leaves the
  session as it was: paused, asleep, closed or in its mode.

The server writes a session's packs one at a time, recording each before
it writes it and fencing the write against a purge after it: a pack a
purge refuses there is resolved again and its bytes replaced. A failed
write records the pack not given with the error, such as
`write the session's context file: <error>`.

The session-start hook
(`cloudfield-internal hook <agent> SessionStart` or `sessionStart`)
asks the server for the pack the session was given last. It prints that
pack when the agent names the start's source `resume` or `compact`, as
Claude Code does, and in place of the brief where it prints the role
card. The server answers with the pack only while the switch is on, the
pack was given, it was resolved for the session's current owner, and no
purge deleted its text; otherwise the hook prints none. A server that
cannot read it answers with the error, and the hook prints
`Context pack unavailable: <error>`. Printing the pack again records no
delivery: the agent gets bytes a delivery already records.

Every later open of an Enhanced session (a server restart, a wake, a
resume after a pause, a switch from Standard or a manual login switch)
records its own pack, resolved for the owner the session has then, and
notes it in the session's timeline (`context pack v<n> recorded at
open`). Claude Code gets it in the system prompt of the conversation it
restores. That pack, like an Enhanced Claude launch's, is given once
the agent's start opened the conversation, and not given, with the
start's error, when the start fails first. A conversation the server adopts from the agent's keeper
after a restart is sent nothing, so its pack is recorded with no route
bytes and owes the agent a notice. Another Enhanced agent gets it with
its next message while its conversation, restored or started anew, has
answered nothing, its task's first prompt included, as after a refused
sign-in or a usage limit; otherwise its pack is recorded the same way. A
resume after a pause and the wake of a VM kept in memory keep the
conversation: instructions still owed to its first message carry the
pack resolved then, unless a message that took them is still waiting for
the agent, which then gives them or hands them back. A switch to another
of your logins sends those instructions with its continuation prompt, as a
second text block opening with a blank line.
With the switch off, an open gives what it gives without the pack, the
team memory brief built from the knowledge store's pins, and records
nothing.

Every later open of a Standard session records its own pack, resolved
for the owner the session has then, on the route the agent's launch
gave it. An open that starts the agent's command again gives the pack
in that command, as a launch does: a switch from Enhanced, a manual
login switch, **Resume** or **Start a new conversation** in a terminal
whose agent is not running, and a VM started again from its disk with the
command that reopens the conversation. That pack is given once the
command started, and not given, with the error, when it failed first.
For a switch, **Resume**, **Start a new conversation**, a VM started from
its disk, and a Standard terminal's move, started means the agent still
runs 3 seconds after its command began; an agent that exited by then,
leaving a login shell, is not given:
`the agent's terminal exited with code <n> as it started; the Terminal tab shows its output`.
A background session's move runs the agent as the container's own
process, so its start is the container's. A purge after the command
went out does not change what it records.
An open whose agent keeps running (a server restart, a resume after a
pause, the wake of a VM kept in memory or restored from its save, the
relaunch of a frozen session) gives the agent nothing on a system prompt or developer
instructions route, so its pack is recorded with no route bytes and
owes the agent a notice. A task the agent was launched with is never
sent again, so an open of such a session records its pack the same way.
The session's `next-command` file, the command a switch to Standard
starts and a Standard VM's wake leaves to start a new conversation should
reopening the old one fail, never holds instructions or a pack. For
Claude Code, Codex, Pi and omp, which take instructions as an argument,
the command reads that argument's value from the session's
`/run/cloudfield/instruction-arg` file as it runs; a missing file gives
empty instructions. The command a Standard VM's wake starts reads it the
same way. Every open that records a pack writes that file with the
pack, or removes it, so it never holds an older pack than the
session's last. The session's `supervisor` file holds its sandbox's launch
command, which is no part of any command line in the sandbox: a pack given
on that command stays in it, as
[What removal reaches](../docs/privacy.md) says of launch commands.
A switch to Standard whose terminal does not start, or whose command
cannot be written, leaves the session Enhanced: its pack is not given,
and owes the agent a notice, which the pack the reopened Enhanced
conversation records keeps when it does not reach the agent, and
retires when it does. A Standard session gives no
Enhanced first message, so a pack still waiting for one when the
session switches to Standard is not given, with `a newer pack replaced
it before the first message`. Copilot and opencode read their
instructions file while they run: an open whose agent keeps running
rewrites that file with the pack, given once written. A resume, wake or
relaunch that cannot rewrite the file fails. Before the agent of a
paused session, a halted VM or a VM restored from its save runs again,
whether for a wake, a restart's take-up or the run before an idle VM's
save to disk,
a file holding a pack made for another member than the owner, any pack
once the switch is off, or any pack while a handoff holds the session,
gets the role card alone, or what the switch off writes; one that cannot
write it fails. A restart that cannot rewrite it removes it, leaves the
agent running without it and adds the timeline note
`instructions file not rewritten: <error>`. One that cannot remove it
either does not take the session up: it keeps the container, adds
`session not taken up after the restart: <error>`, and the next server
start tries again. With the switch off, a
Standard open gives what it gives without the pack, and such a file
gets what the switch off writes; nothing is recorded.

A restart or move before an Enhanced launch's first conversation was
recorded still owes the launch, so it gives the launch's pack. So does
an Enhanced session handed to another member before its first
conversation: that conversation gets the new owner's pack.

A launch holds the session's ownership from reading its owner until the
agent has its first delivery, so the pack is always that of the member
who owned the session when the agent got it. Only the launch waits for
that hold, at most 2 minutes, before it takes any other lock; a claimed
spare's launch takes it without waiting. A Standard launch holds it
through its container's create and start; an Enhanced launch holds it
on through its open, which its connect timeout of 1 minute bounds, once
more when a claimed spare's agent has to be started again. No timer
bounds the create and start, with the switch on or off: a stuck start
holds the hold until the runtime's call returns or the server stops.
Before its own create, a launch that holds the hold also waits, with no
time limit, for the member's other session starts to finish: each holds
the member's cache lock until its container has started and its record
is written. So a session launched right after another one by the same
member cannot be handed off until that earlier start and its own have
both finished. A launch that fails lets go of the hold before it
removes its container. A handoff while the launch holds it is refused,
and nothing changes:
`the session is still giving its first context; hand it off again in a moment`.

Everything else only tries the hold. An open that still owes the
session its first conversation (a relaunch, a restart, a login switch)
and finds it held opens the session once it is let go, with the owner
the session has then. An Enhanced open of a conversation the agent
already has opens at once without the pack, and records the pack for
the owner the session has once the hold is let go. A Standard open
holds it from reading the owner until the agent's command started, and
one that finds it held starts the command with the role card alone, or
leaves the instructions file as it is after a restart, and records the
pack, or rewrites the file, for the owner the session has once the hold
is let go, under the switch as it is then. A resume, a wake or a relaunch that
finds it held first removes the context file and gives the instructions
file the role card alone. A handoff takes the previous owner's pack out
under the hold, before ownership moves. An Enhanced agent
with no task that takes instructions in its first message gets the pack
with that message, as it stands when the message is sent: the new
owner's when the session was handed off before it, one resolved again
when a purge or a newer pack replaced the one held, and what the switch
off gives once it is off. What the switch off gives, after a launch or a
resume with the switch off too, is built when the message is sent: the
brief as it stands, for the owner then. A message that waits behind a
running turn, in the session's queue or carried to the next session
across a save, gets its instructions built again the same way when its
turn starts or it is steered in; one whose turn starts while the hold is
taken goes without the instructions, and the next message carries them.
A message sent while the hold is taken is not
sent, with
`agent prompt was not sent: a handoff of this session is in progress; send it again`;
a mail wake, or a wake that has to open the session again, is tried
again by the coordination service and arrives once, carrying the new
owner's pack.

The server records the pack a launch or an open gives: the
whole pack, the bytes on its route, none for an open that reached no
route, the route, the member it was resolved for, and each item version and
session it names and why. It reads the session's owner under the hold,
so a handoff that lands after the session was created and before the
launch holds it leaves no record of the previous owner's pack. It
records the pack before the agent gets it, and builds the pack again
when a note or rule in it was purged in between. A pack resolved again
for another member is a new record, even with the same bytes.

A pack that goes with an Enhanced agent's first message is recorded as
waiting for that message. Once the agent takes the message it is given;
a message refused, for example during a handoff, leaves it waiting. It
is not given, with the reason, when something gives the agent the brief
first, as an open does once the switch is off: a resume after a pause,
also after a server restart (`the session paused before its first
message`), a wake, also one that starts the VM from its disk (`the
session slept before its first message`), a switch to Standard, recorded
with the session's mode (`the session switched to Standard before its
first message`), a manual login switch, any other open of the
session (`the session was opened again before its first message`), a
newer pack, such as the new owner's after a handoff or an open's (`a
newer pack replaced it before the first message`), a launch whose open
failed (`the launch failed before its first message`) or any other open
that failed (`the session failed to open before its first message`), a
purge, a newer pack or the switch-off found as the message is sent
(`withdrawn: a purge deleted its text`, `withdrawn: a newer pack replaced
it`, `withdrawn: the knowledge switch is off`), or the end of the session (`the session ended before its first message`).
A server restart while the agent's keeper holds the first message, sent
but not yet answered, records the pack as given once the next server
adopts the conversation; one that runs out of time to reach that keeper
leaves it waiting. A pack that cannot be built refuses the launch with
the error, such as
`build the context pack: <error>`. After a server restart before an
Enhanced launch's first conversation was recorded, the session fails
with that error in the notice `Enhanced agent failed` and is never sent
its task. An Enhanced launch whose agent refuses its first prompt fails
with the same notice and `send the task to the agent: <error>`, also
when the refusal comes after the prompt was taken as sent. An agent that
exits during its first prompt refused nothing: the exit is handled as
with the switch off. A usage limit or a refused sign-in is handled as
with the switch off. Neither changes the session's login.

### What removing a note reaches

Removing a note takes it out of everything the server holds and out of
every session's files and unsent messages; it cannot take it out of what
an agent has already read. A handoff, a switch-off or a removed note
does not make a running agent forget what it received: what was given
to a session stays with that session, in its agent's context, its launch
command and its recordings, until the session is deleted with
`cfd delete <session-id>`. What stays by design:

- The server's record of a pack (`knowledge_packs`) stays after a
  switch-off or a handoff as the record of what was given. Only the
  member it was resolved for and workspace admins read its text
  ([The Context section](#the-context-section)). Removing a note
  deletes every record holding it.
- Text the agent has is the agent's own state, like its conversation:
  the system prompt an Enhanced Claude Code session opened with, and a
  session VM's saved memory.
- For an agent whose instructions ride the task (Gemini, Cursor,
  Antigravity or a custom command), the pack is part of the command
  that starts the agent, the container's launch command, and is not
  stored in the session's task.
- A Standard session's terminal recording holds what its terminal
  showed, so a pack that rode the task (Gemini, Cursor, Antigravity or
  a custom command), or anything the agent's own interface printed, can
  appear there. Every member with View on the session reads the
  recording.
- Removing a note does not edit the transcripts and terminal recordings
  of sessions that already received it. Deleting such a session does:
  `cfd delete <session-id>` (`run.delete`) removes its transcript, its
  terminal recording and the recording's archives from the server.

### The Context section

In a workspace whose switch is on, a session's Details panel in the
dashboard has a **Context** section, read from
`knowledge.delivery` when Details opens, and again when the session
starts or changes hands, a note or rule is removed, any session is deleted, your access to any workspace changes,
or the switch changes. With the switch off it is not there. It shows
the session's newest pack:

- **Version**: the pack's `version`, what built it ("built at launch",
  or "built when the session reopened" for an `open`) and when. For
  example: `v2 · built when the session reopened, 3 minutes ago`.
- **Given**: whether the pack reached the agent (the response's `state`,
  with `state_reason`), led by a status mark in the state's tone:
  "given" (done) once its route, or the session's first message,
  carried it, a time the server does not record for a first message;
  "waiting for the session's first message" (working) while the agent
  runs and the pack waits for the first message anyone sends; "not yet
  given: the agent is still starting" (working) while its write, which
  lands as the agent starts or reopens, has not completed; "not given:
  <reason>" (muted) when the first message never carried it, with the
  reason the server recorded; "not given: this open sent the running
  agent nothing" (muted) for an open that sent the agent nothing; and
  "not given: <error>" (failed) with the recorded error when its write,
  or for a Claude pack the agent's start, failed. The response does not
  say which of the two failed, so the line names neither. A purge that deletes the pack's text keeps this row.
  While a pack waits for the first message, the section reads again
  when the session's title, status or mode changes, and on any open's
  timeline note.
- **Route**: the route that carries the pack to the agent, such as
  `system prompt`.
- A line naming the authority items over budget whose ids alone the
  pack named, and counting those it did not name at all. Both count only
  lines you may read.
- **Authority** and **Reference**: each item and session the pack gave,
  with its kind, title and version, why the session got it ("always on
  for this workspace", "pinned note"), and where it came from: who
  approved or wrote it, and the session, agent and model it was written
  from.
- **Not given in full**: each item the pack named by id or only counted
  because it was over budget, and each path rule left out because its
  glob is not valid, with that reason.
- **Show the pack text**: reads the pack as the route carried it from
  the server (`text: true`), with a Copy button. For an open that sent
  the agent nothing, the lines and text are the whole pack it recorded.

You see only the lines you may read; a count stands for the rest: items
outside the workspaces you reach and, for the member the pack was made
for, items removed since. A member's own rules, pins and decisions are
listed only for the member the pack was made for: anyone else, admins and a new
owner after a handoff too, gets no line or count for one, nor for an
item removed since. `knowledge_packs` records are readable by the member
they were made for, and by a workspace admin only when the pack holds
none of another member's own items. The member it was made for reads
its text also after a handoff; a new owner does not, since the pack may quote what only the
member it was made for could read. A pack recorded before packs named
their member is read by the session's owner only if the session was
never handed off; after a handoff only admins read it, and the section
says so. Either way, only when they may read every line. A pack a
purge deleted shows its lines without text. A session with no pack says
"No context pack is recorded for this session.", or that it is still
starting; sessions launched before the switch was on, or on agents with
no route, get the team memory brief instead. An Enhanced session's pack
is recorded after it starts running, so Details reads again every 5
seconds for 5 minutes after the session started while no pack is
recorded.
Acknowledgements are not shown yet: no session acknowledges a pack yet.
