# Release M design: Memory, rules and screens

Status: a design for review. Nothing here is built. It details release M of
the Assistant overhaul plan (`clo-212/plan-v2.md` on branch
`reports/clo-212-plan-v2` at `848b27f7d`, below "the plan"). Where this design
and the plan differ, the difference is listed under
[Changes to the plan](#changes-to-the-plan) and waits for the reviewer.

Facts about today's code are from `main` at `77f8ddec7` and cite `file:line`.
Facts about the decision components of CLO-177 are from branch
`cloudfield/clo-177-proof` at `67e9cf3ef` and say "proof". Sizes are line
counts including tests and guides, and are estimates. Names of members,
workspaces and hosts in examples are made up.

The words of the plan apply (Assistant, entry, rule, enforced, judged, context
level, screen request, part, release). New here:

- *Quarantined*: an entry stored apart because it was written after the
  context read text from a teammate or from outside. It is never loaded, never
  shareable and never a rule until the person keeps it.
- *Hold*: what stays of an enforced narrowing rule after the person forgets
  its words: the restriction, with no words.
- *Chip*: one line in the conversation that shows what was just saved, with
  **Undo**.
- *Proposal*: a decision the Assistant asks its own member to make (the
  `decide` screen request).

## Contents

| File | Holds |
|---|---|
| this file | The two releases, every part with its size and needs, the build order, what can be built at once, the proofs, the switches, the decisions |
| [design-m/store.md](design-m/store.md) | M-02 the store and the entry format, M-05 private entries, M-06 supersede, expiry and Forget, M-15 the follow-up |
| [design-m/tools.md](design-m/tools.md) | M-03 `MEMORY.md` and its 16 KiB budget, M-04 the four memory tools, quarantine and the flush turn, M-10 search, M-13 evals and proofs, M-14 the switches |
| [design-m/rules.md](design-m/rules.md) | M-07 rules as rows, the typed predicate, the `narrowing` gate, the methods of the Rules page |
| [design-m/pages.md](design-m/pages.md) | M-08 Settings → Memory, M-09 Settings → Rules, desktop and phone |
| [design-m/screens.md](design-m/screens.md) | M-11 the `present` operation and its kinds, the `screen` item, M-12 proposals and option actions |
| [design-m/wording.md](design-m/wording.md) | Every label and sentence a person reads, to confirm |
| [design-m/review.md](design-m/review.md) | The requirements and named tests that came from the review round |
| [design-m-screens.html](design-m-screens.html) | Mockups of the Memory page, the Rules page and one proposal, at 1440 and 390, dark and light, from the dashboard's components with made-up data |

Each part in the five section files has the same nine headings: the rule the
part adds, today's code, the design, requirements with named tests, size,
needs and order, proof steps, open decisions, wording.

## 1. Two releases

Release M is built as two release pull requests, each on its own integration
branch, each with its own proof and its own switch.

| Release | A person can | Parts | Lines | Switch (default off) |
|---|---|---|---|---|
| **M1 Memory and rules** | Read and correct what the Assistant remembers, as documents with dates and sources. Say "ask me about X" and see it saved as a rule that the server enforces where it can type it | M-02 to M-09, M-11a, M-13a, M-14a | about 21,300 | `-assistant-memory` |
| **M2 Screens** | Find the Assistant's recommendation beside a question, in the order it suggests, and answer the Assistant's own proposals as decisions on desktop and phone, with the Assistant on or off | M-11b, M-12, M-13b, M-14b | about 7,100 | `-assistant-screens` |
| Follow-up | Nothing new | M-15 | about 340 | none |

Why the cut is here: M-12 sits on the CLO-177 decision components, which are
not merged; release C1 needs rules and memory and nothing of M2
([section 6](#6-what-release-c1-needs)); a smaller first pull request is
reviewed and merged sooner.

No M1 part needs an M2 part. The one piece of M-11 that M1 needs is M-11a:
the `present` envelope offered with one kind, `rule`, and the `screen`
conversation item that draws the rule chip and the memory chip. Without it a
person's sentence could not become an enforced rule in M1.

`-assistant-screens` takes effect only while `-assistant-memory` is on.

## 2. The parts

Risk: **high** = changes who may act, stored member data or what one member
can learn about another; two reviewers and the security pass. **normal** = one
reviewer.

### M1 Memory and rules

| Part | Rule it adds | Lines | Plan said | Risk | Section |
|---|---|---|---|---|---|
| M-14a | With `-assistant-memory` never switched on, the server behaves as it does today and writes no row to M's tables; switched off after on, saved rules keep applying | 320 | 100 (whole of M-14) | high | tools |
| M-02 | An entry belongs to one member; every read, list, search and count takes that member first, and no other member or admin can read it. Today's preferences stay in their own table and are synced in at switch-on | 4,250 | 1,800 | high | store |
| M-06 | A write makes a version; an entry past its end is retired; Forget purges every version and search row at once, and never widens what passes | 985 | 400 | high | store |
| M-05 | A context that read a private entry is marked; what it writes can never be shareable, and its free text to anything outside memory becomes a card | 535 | 300 | high | store |
| M-07 | A rule is the person's quoted words with a typed predicate where the server can type one. An enforced narrowing turns a matching call into a card. A widening is refused until release C1 | 4,400 | 2,000 | high | rules |
| M-11a | The Assistant sends a `rule` request; the server checks it and the app draws the chip. A client that does not know the `screen` item skips it | 1,620 | part of 900 | high | screens |
| M-04 | Memory is written through four tools. A write from a context at level *team* or *outside* is quarantined. A read or search lowers the context level. Before a context is replaced, one short flush turn runs | 2,000 | 700 | high | tools |
| M-03 | `MEMORY.md` is at most 16 KiB, holds only what the person or the server wrote, cuts nothing silently, and never cuts a rule without telling the person | 830 | 500 | normal | tools |
| M-08 | Settings → Memory shows every entry as a document with its source, and Edit, History, Forget and the share control work with the Assistant off | 3,490 | 1,800 | normal | pages |
| M-09 | Settings → Rules lists every rule with its words, scope, enforced or judged, and Off, Edit, History; it works with the Assistant off | 2,160 | 1,100 | normal | pages |
| M-13a | The proof "remember" and the memory evals | 700 | part of 400 | normal | tools |
| **M1** | | **21,290** | | | |

### M2 Screens

| Part | Rule it adds | Lines | Plan said | Risk | Section |
|---|---|---|---|---|---|
| M-14b | With `-assistant-screens` off, `aether_present` offers only `rule`; proposals already open stay answerable | 120 | | high | tools |
| M-11b | `recommend`, `order` and `open`; a client declares the kinds it can draw, and one that did not gets one plain update row, never a text fallback | 1,370 | part of 900 | high | screens |
| M-12 | A proposal is a question row with source `assistant` and no session. Only its member answers it, from a signed-in device. Confirm runs the option's shown action under the person's own authority | 5,440 | 3,000 | high | screens |
| M-13b | The proof "decide" and its evals | 150 | part of 400 | normal | tools |
| **M2** | | **7,080** | | | |

In M2, **Dismiss** on a waiting rule chip reaches the server and clears the request's words and reason, and Forget covers a rule request that was never saved: `TestDismissedRuleRequestKeepsNoWords`.

### Later release

| Part | Rule it adds | Lines | Plan said | Risk | Section |
|---|---|---|---|---|---|
| M-10 | Search covers kept conversation history and past questions, filtered by member, scope and state before ranking. M1's search covers entries | 900 | 300 | normal | tools |

### Follow-up

| Part | Rule it adds | Lines | When |
|---|---|---|---|
| M-15 | The old preferences table and its mirror are removed | 340 | Its own small pull request, only after M1 has been switched on and proven |

### Why the sizes are above the plan

The plan priced M at 13,300 lines. The parts above come to about 29,200 for
M1, M2 and M-10 together, with nothing counted twice. Where the difference is:

- The plan priced the store without the methods the pages call, the sync with
  today's preferences, or the tests that hold one member's entries apart from
  another's (M-02, +2,450).
- Rules: the eight page methods, expiry, the hold left by Forget and the
  fresh-snapshot check were not priced (M-07, +2,400).
- Pages: two pages, each with desktop and phone layouts, every state and
  end-to-end specs at three widths (M-08 and M-09, +2,750).
- Tools: the flush turn, the chips and Undo, and 30 refusal texts with tests
  (M-04, +1,300).
- Screens: the stream rewrite for clients that did not declare a kind, five
  action kinds each checked at request and at Confirm, three answering
  clients (M-11 and M-12, +4,530).

No rule and no test was cut to lower a number.

## 3. What is decided across parts

These hold in every section.

**Names.**

| Thing | Name |
|---|---|
| Store package | `internal/memstore` (the name `memory` belongs to team notes: `internal/protocol/memory.go:13-19`) |
| Dashboard methods | `assistant.memory.*` for entries, `assistant.memory.rules.*` for rules (`assistant.rules` is the approval-rules method: `internal/protocol/assistant.go:32`) |
| Tool-socket methods | `assistant.my_memory.*`, `assistant.present` |
| Tools | `aether_my_memory_search`, `aether_my_memory_read`, `aether_my_memory_write`, `aether_my_memory_retire`, `aether_present` |
| Tables | `assistant_memory`, `assistant_memory_versions`, `assistant_memory_fts`, `assistant_memory_purges`, `member_rules`, `member_rule_events`, `present_requests`, `assistant_history_fts`, `questions_fts` |
| Gates | `private-read` (M-05), `narrowing` (M-07) |

**The entry.** One Markdown document with a header the server writes
([store.md](design-m/store.md), M-02). The model supplies the body, the kind,
a path slug and a reason. `trust` has five values, the plan's five context
levels: person, server, own, team, outside. An entry written from a context
at person, server or own is stored active; from team or outside it is
quarantined, at most 50 per member.

**Share classes.** `private` (the member, and their Assistant in the member's
own conversation; never in a wake turn, a lookup or an export unless ticked),
`mine` (every entry starts here), `shareable` (a teammate's Assistant may be
given it through a lookup, release T). Only the person makes an entry
shareable. Never shareable: `private/`, anything written by a context that
read a private entry, anything quarantined, anything whose source is a
person-only question, anything scoped to more than one workspace.

**Today's preferences.** M1's migrations create the new tables and change
nothing else. While the switch is off, `member_preferences` is the only
source of truth and nothing reads or writes the new tables. At each server
start with the switch on, one sync per member, keyed on the preference id,
brings preferences in as judged rules. While the switch is on, a write that
reaches a rule that came from a preference is also written to
`member_preferences` in the same transaction, so switching off shows the
member the preferences they last saw. Removing the old table is M-15.

**Off after on.** On a server where the switch was never on, M's tables hold
nothing and the server behaves as it does today. Once it has been on and is
switched off again, nothing new of M is offered, but what the person already
saved keeps applying: the `narrowing` gate keeps enforcing, and the rules
part of `MEMORY.md` keeps being written and loaded, so judged rules still
load and no call waits because a rule was not loaded. The person can still
switch a rule off, forget it or lift a hold. Writes that remove, narrow or
move rows (a member leaving a workspace, a member removed, an account merge,
a replayed forget) reach M's tables whatever the switch says.

**No silent wait.** A rule never leaves work stalled without the person
seeing it. Whenever a call waits on the person because of M (an enforced
narrowing or a hold made a card, the private-read gate made a card, a fresh
snapshot could not be taken, a proposal was raised), the person gets a push
and a Needs you item at once, in a conversation turn and in a wake turn. The
item opens the card or the decision itself and is answered in one tap, or
one option and Confirm. The card names the rule in the person's words. The
rule's row on the Rules page shows what waits because of it and for how
long. A rule request waiting for a tap and a quarantined entry block no
call. One test per gate walks every outcome and asserts that each waiting
outcome made a push and an item. Skipping the setup screen of release C1
writes no rule.

**Connector turns.** The memory tools refuse in a turn started by a
connector, a connector's reply never carries rule words or entry titles, and
the cards of M's two gates are decided only in Cloudfield from a signed-in
device.

**Naming an entry.** Every change to an entry names it by its id and the
version read; only adding takes a path. Search ranks inside the member's own
rows only.

**Grant tables.** M changes none. An enforced narrowing is enforced by the
`narrowing` gate from `member_rules`. M ships the one-transaction writer of a
rule (row, `rules/` entry, event, audit) with a hook that release C1 calls to
add a grant version in the same transaction.

**Widening.** M refuses a widening request with a stated sentence.
`member_rules.direction` holds both values so C1 adds no table rebuild. The
Rules page has no **Turn on** in M.

**What an enforced rule covers.** The gate sees calls that need confirmation
(`internal/assistant/tools/tools.go:410-425`). The chip's sentence, written
by the server from the predicate, lists only what is enforced; anything else
the person asked for is saved as a judged rule. Before the gate decides a
call that a path rule could cover, the server takes a fresh diff snapshot of
the session the call names; if it cannot, the call counts as matching.

**Gate order.** `authority`, then the context-level gate of W-17, then
`private-read`, then `narrowing`, then the gates that can pass a call, then
`raise`. One test pins it.

**Memory off and temporary chat.** Nothing personal is read or written.
Enforced rules stay enforced and judged rules still load, so switching
memory off never widens what passes.

**Undo.** **Undo** on a chip works for 24 hours. For an entry it retires a
new one or restores the version before, with that version's own source,
scope and end. It never purges; Forget is the one purge, and it purges the
whole chain of earlier versions, the stored copies of a rule request and the
instruction files' copy before the call returns.

**Who may relax a rule.** Editing a rule, switching it off, undoing a rule
change and lifting a hold need a person's signed-in device. Adding a rule
can only make the Assistant ask more.

**Tool-list bytes.** M's allocation is 3,000 bytes. Measured: the four
memory tools 1,201; `aether_present` with only `rule` 762; with all five
kinds 1,211. M1 totals 1,963 and M2 totals 2,412. One test per release pins
its total.

## 4. Migrations

Each is provisional while its part is built, then squashed into its
release's last commit and numbered at the final rebase
(`internal/store/migrate.go:16-19` makes the list positional).

| # | Release | Part | Adds |
|---|---|---|---|
| 1 | M1 | M-02 | `assistant_memory`, `assistant_memory_versions`, `assistant_memory_fts` with triggers, `assistant_memory_purges`; one settings column for kept versions; one column for the private-read mark |
| 2 | M1 | M-07 | `member_rules`, `member_rule_events` |
| 3 | M1 | M-11a | `present_requests` |
| 4 | M1 | M-10 | `assistant_history_fts` (after W-05's table), `questions_fts` with triggers |
| 5 | M2 | M-12 | The rebuild of `questions` that widens its source and makes the session optional, after the CLO-177 migrations and W-14's columns; it recreates the triggers of `questions_fts` |
| 6 | follow-up | M-15 | Drops `member_preferences` |

No M1 migration copies, moves or drops existing data.

## 5. What M needs from other work

M merges after release W. Until then each need has a stub that fails closed:
an unknown context level counts as *outside*, so every memory write is
quarantined and every rule request waits for the person's tap.

| From | What M needs | Used by | Until it exists |
|---|---|---|---|
| W-17 | `level.Of(ctx)`, `level.Lower(ctx, level)`, a source-table row per read method, the audience of each free-text parameter | M-02, M-04, M-05, M-07, M-10, M-11a | Stub returns *outside* |
| W-05 | Kept history rows with a `context_level` column and a mark for text that came from a private entry | M-10; links from M-08 | M-10 is built after W merges, and adds the mark if W-05 has none |
| W, at context replacement | `func (s *Service) OnBeforeContextReplaced(f func(ctx context.Context, member domain.MemberID, reason ContextReplaceReason) error)`, called before New conversation and before an agent switch; the caller ignores its error | M-04 (the flush turn) | M-04 calls its flush behind the same signature |
| W-12 | The wake door's result: pass, park or refuse | M-04, M-05, M-07 | Treated as park |
| W-12, W-08 | A card parked in a wake turn pushes and lists in Needs you when it parks; the push and the item open that card by id | M-05, M-07 | M's parts state the requirement and its test; the push is wired after W merges |
| W-02, W-10 | A wake session starts in the Assistant's directory and loads its instruction file; a hook before a wake session opens | M-03 | `MEMORY.md` is rebuilt at conversation open only |
| W-03 | The typed actor on an answer | M-12 | M-12 is built after W merges |
| W-14 | `assistant_pick`, `assistant_reason` and their setter; a pick records the member it was written for and the question version, and reads honour both | M-11b | M-11b is built after W merges; settling this is its first task |
| W-13 | Counts of how often a rule applied | M-07, M-09 | The count shows from M's own events |
| Seams S1, S3, S4, S5, S6, S7, S8 | The method table, the gate list, standing sections, panel slots, client calls, settings lists, instruction files | most parts | Each section states the edit it makes to today's file if the seam has not landed |
| Floor F-01 | The check that a call comes from a person's signed-in device; a call with no device is not one | M-02, M-07, M-12 | M's stub requires a device id |
| CLO-177 | The decision components and the three question migrations | M-12 only | M-12 is built last |
| Release R1 | A scripted Assistant for private instances | M-13a, M-13b | M-13a extends it with scripted tool calls if it lacks them (worst case 250 lines) |

## 6. What release C1 needs

C1 needs M1 and nothing of M2.

| C1 part | Needs | From |
|---|---|---|
| C-10 widening rules as a gate | The rule writer and its transaction hook, the `direction` column, the gate slot after `narrowing`, the place on the Rules page for **Turn on** | M-07, M-09 (M1) |
| C-11 inference proposals | The `screen` item and the chip; a proposal is drawn as a `screen` item, not as a `decide` | M-11a (M1) |
| C-12 setup screen | The rule writer with source `setup`; skipping the screen writes no rule, so work keeps running | M-07 (M1) |
| C-13 How I work | The target of **Open the source** for a `setup` rule | M-08 (M1) |
| C-15 evals | M-13a's evals, re-run | M-13a (M1) |

C-23 (the result page, release C2) and T-05 (`ask_person`, release T) need
M2: M-11b and M-12.

## 7. Build order and what is built at once

### M1

Four builders can work at once after the first step.

| Step | Lane A: store | Lane B: rules and requests | Lane C: tools | Lane D: pages |
|---|---|---|---|---|
| 1 | M-14a, then M-02's tables, entry type and protocol files | | | |
| 2 | M-02 methods and the preference sync | M-07 table, predicate, writer | M-11a envelope and `screen` item | M-08 against the protocol types and a fake server |
| 3 | M-06 | M-07 gate and page methods; M-11a's rule saver and chip | M-04 tools, chip, Undo | M-09 |
| 4 | M-05 | | M-03 | end-to-end specs |
| after W merges | | swap the stubs for W-17 and W-12 | the flush hook; swap the stubs | |
| last | | | M-13a proof | pictures |

Built before W merges ("M's own files"): M-14a, M-02, M-06, M-05, M-07,
M-11a, M-04 without the flush hook, M-03 without the wake hook, M-08, M-09.
Waiting for W: the stub swaps, the flush and wake hooks, M-13a.

Each part is reviewed on its commit range; M-02, M-04, M-05, M-06, M-07,
M-11a and M-14a get a second reviewer from another model family. Then one
whole-release pass and one security-minded pass.

### M2

| Step | Server | Web |
|---|---|---|
| 1 (after M1 and W merge) | M-14b, M-11b | the `recommend` line, the `order` list, the update row |
| 2 (after CLO-177 merges) | M-12 rebuild, `decide`, option actions, answering | the proposal view on the proof's components; phone flow |
| 3 | CLI, desktop link, Android check | end-to-end specs at 360, 390, 430 |
| last | M-13b proof | pictures |

If CLO-177 lands late, M2 can merge with M-11b alone: it then ships and
proves `recommend`, `order`, `open` and the update row, and M-12 follows as
its own pull request.

## 8. Proofs

Both run on a private instance with two made-up members, `member-a` and
`member-b`, workspace `shop`, and the scripted Assistant. The full numbered
scripts are in [tools.md](design-m/tools.md) under M-13a and M-13b.

**M1, "remember".** A stated preference appears as a dated entry with its
source and in `MEMORY.md` on the next turn. A correction on the page
supersedes it, and History shows both versions. A write from a context that
read a teammate's text is stored quarantined and cannot become a rule; the
*outside* level is held by a unit test, since a private instance has no
outside source. A private entry never appears in an outbound write, and a
context that read one gets a card for its free text. "Ask me about
migrations" becomes an enforced rule that turns the next matching call into a
card. A widening request is refused with its sentence. Forget removes an
entry from the page, the search and `MEMORY.md`. A card raised by a rule
pushes at once, opens from the push and shows on the rule's row with how
long it has waited. On a server where the switch was never on, no row is
written to M's tables; after on, then off, the member sees the same
preferences and saved rules still apply. `member-b` can never read, list,
search or count `member-a`'s entries. The proof states the measured token cost of
`MEMORY.md` per turn kind and the measured wait the fresh snapshot adds.

**M2, "decide".** A session's question shows the Assistant's recommendation
line outside the options and the person's answer is unaffected. An `order`
lists three questions with a tally. Three proposals are answered on a phone,
one with the Assistant switched off, and each runs its shown action once.
A proposal's push opens the decision. After a server restart in the middle
of an action, the proposal says so and never runs it twice.
Another member, the Assistant and a wake cannot answer a proposal. A client
that did not declare the kinds shows the update row.

## 9. Switches

| Switch | Off means | On for everyone |
|---|---|---|
| `-assistant-memory` (M-14a) | The memory tools and `aether_present` are not offered; `MEMORY.md` is not written; no flush turn; Settings → Memory is today's page and Rules is not listed; today's preference tools and table work as today. After it has been on: saved rules keep applying and stay reachable on the Rules page for Off, Forget and Lift (section 3, "Off after on") | A one-line follow-up that flips the default, after the proof "remember" |
| `-assistant-screens` (M-14b) | `aether_present` offers only `rule`; no new proposal is created; proposals already open stay answerable by their member and run their shown action | A one-line follow-up, after the proof "decide" |
| Per member | Memory off and temporary chat, as today | |

## 10. Changes to the plan

| Plan | This design | Why |
|---|---|---|
| One release M of 13,300 lines | Two releases, M1 and M2, about 29,200 lines, and a follow-up M-15 | Section 1 and section 2 |
| M-11 is one part | M-11a (M1) and M-11b (M2) | M1 needs the `rule` request and the chip |
| D.2: `delegate_grant_versions` gains `rule_id` and `words` in M | C1 adds them with widening | H.3 of the plan gives the grant tables to C1 and C2; a narrowing needs no grant version |
| M-07: a rule is written with its grant version | M writes the rule in one transaction and leaves the hook for C1 | The same |
| D.10: preferences become `rules/` entries by migration | Synced at switch-on; the old table stays until M-15 | A release that merges switched off changes nothing a person could lose |
| D.2: `trust` has four values | Five, the context levels of C.4 | An entry written from an own session's text must be told apart from person text |
| D.4: tools named `memory_search` and so on | `aether_my_memory_*` | `aether_memory_search` is the team-notes tool |
| C.5: Rules under Settings → Assistant | Its own settings page next to Memory | It is the `rules/` folder of memory and is used with the Assistant off |
| D.8: **Preview as teammate** on the Memory page | Arrives with T-03 | M shows no control that does nothing |
| D.5: the flush turn has no part | M-04 | |
| F.3: `answered_device` and a question `source` are new columns | Both exist; M-12 widens the source's values and only `questions` is rebuilt | proof `internal/store/migrate.go:3085`, `:3100` |
| H.3: M gets 2,000 tool-list bytes | 3,000 | The measured need is 2,412 with usable descriptions |
| M's proof reads from *outside* | A teammate read on the instance; *outside* by unit test | A private instance has no outside source |

## 11. Decisions

### For the reviewer (technical; the pick, then the alternative)

| # | Part | Question | Pick | Alternative |
|---|---|---|---|---|
| 1 | M-07 | Which context levels save a rule at once | *person* and *server*; lower levels wait for the person's tap | Only *person* |
| 2 | M-07 | Does a member's enforced narrowing also apply to that member's own connector clients | Not in M; decided with C-03, which sets one floor for every client | In M |
| 3 | M-07 | Does a path rule on a session cover its subsessions | The named session only | The whole tree |
| 4 | M-07 | A CLI for rules | None in M | Extend `cloudfield member assistant` |
| 5 | M-07 | Merged judged rules | Set `off` | `superseded` |
| 6 | M-06 | Forgetting a judged rule | It is retired without words | An opaque judged hold |
| 7 | M-06 | Events an `until` may name | `session_ended`, `session_merged` | Pull request events, when a stored pull request state exists |
| 8 | M-02 | Cap on entries in every state | 5,000 per member, to measure | None |
| 9 | M-02 | Preferences that came from an import | Stay active | Quarantined |
| 10 | M-05 | In a conversation that read a private entry, text the person asks to be sent as written | Also a card | Passes |
| 11 | M-03 | Rules that pass the budget | Said on the Rules page | Also one line in the conversation |
| 12 | M-03 | A wake session that cannot load the instruction file | The standing section carries `MEMORY.md` in the wake prompt | No memory in that wake |
| 13 | M-10 | Weights of entries, history and questions in ranking | 1.0, 0.8, 0.6, to measure | Equal |
| 14 | M-13a | The proof's drive scripts | Committed with the verify skill, so each switch-on re-runs them | Scratch |
| 15 | M-13a | Who runs the token measurement, which needs a real agent sign-in | The person who switches M1 on | Left out of the proof |
| 16 | M-08 | History's diff | Made by the server with the diff library it already uses | Made in the browser |
| 17 | M-11a | A refused request and its key | The refusal is stored for the key | Re-checked on retry |
| 18 | M-11a | **Dismiss** on a waiting rule chip | Client only in M1; in M2 a server state that clears the request's words and reason | A server state in M1 |
| 19 | M-11b | A `recommend` on an item whose pick is hidden for W-13's sample | The pick shows and the item leaves the sample | `recommend` is refused |
| 20 | M-12 | **Dismiss** on a proposal | Allowed; it is an event for the next wake | Only an option closes it |
| 21 | M-12 | An answer in words to a proposal | Refused | Recorded for the next wake |
| 22 | M-12 | The receipt | Names the kind of client; the device id is recorded | Names the device |
| 23 | M-12 | Proposals and the workspace's questions setting | Proposals do not follow it | They follow it |
| 24 | M-14a | Switched off after it has been on | Saved rules keep applying and stay loaded; nothing else of M runs; feature `assistant-rules` tells the dashboard to keep the Rules page listed for Off, Forget and Lift | Off stops loading rules, which would widen, or holds their scope, which would make work wait |
| 25 | M-07 | Which rule methods need a signed-in device | Those that end or relax a restriction: edit, off, undo, lift | Every method |
| 26 | M-12 | A dashboard reached with no device identity | Cannot answer a proposal | F-01 counts that identity as a device |
| 27 | M-04 | A connector's reply after memory was read in that conversation | Only the line that the reply is in Cloudfield | Withhold the matching text only |
| 28 | M-06 | What Forget clears | The whole chain of earlier versions, for every kind of entry | Only for rules |
| 29 | M-02 | The older `remember` tool while the switch is on | Follows the rule request's checks; it replaces only a judged rule that came from a preference | Unchanged |
| 30 | M-12 | The selected look of the shared segmented control | An accent outline and a check mark, for every such control in the dashboard | Only on M's screens |

### For the owner (what people read)

Settled already: the names Rules, Memory, Handled for you, Between
Assistants and "How I work"; Forget is gone for good at once, after a
confirmation that names what goes.

| # | Part | Question | Pick | Alternative |
|---|---|---|---|---|
| 1 | all | Every label and sentence in [wording.md](design-m/wording.md) | As written | The owner's own |
| 2 | M-08 | The top-level team notes page is also called Memory | Rename it **Team memory** | Keep both and add one line that says where team notes are |
| 3 | M-08 | The label for entries kept apart | **Quarantined** | **Held for review** |
| 4 | M-04, M-07 | How long **Undo** works | 24 hours | Until the conversation is replaced |
| 5 | M-09 | A lapsed rule | Shows **Keep** and **Remove** | Removed without asking |
| 6 | M-09 | The line "Always comes to you" on Rules | Shown | Left out |
| 7 | M-08, M-09 | Adding an entry or a rule by typing on the page | Allowed; a typed rule is judged | Only through the Assistant |
| 8 | M-04 | The guide says the Assistant saves nothing unasked and reads no past conversations (`docs/assistant.md:894-896`) | Rewritten for M: it writes lessons and procedures with a chip, and searches kept history | |
| 9 | M-11b | Where **Update** on the update row leads | The app's own update check | A page that explains |
| 10 | M-12 | The push for a proposal | "Your Assistant has a decision for you", with no proposal text | The text, clipped |
| 11 | M-12 | The CLI command | `cloudfield decisions` | |

## 12. The review round

The design had one review round on paper, by a reviewer from another model
family, limited to data safety between members, authority and feasibility.
There is no second round on paper: each of its 31 points is a requirement
with a named test in the part that owns it, listed in
[design-m/review.md](design-m/review.md). Where the mechanism is not settled
on paper, the requirement is marked "first task" of its part, so the builder
settles it with the test in hand.

The mockups had one design critique. Its fourteen points are applied to the
page designs and the frames.

## 13. Mockups

[design-m-screens.html](design-m-screens.html) is one self-contained file of
25 frames. It shows Settings → Memory, Settings → Rules and one proposal at
1440 and 390, dark and light, and these states: History with a diff, the
quarantined entry, the Forget confirmation on a phone, the kept restriction
on a phone, the add-a-rule sheet, the Memory list on a phone, and the way
into Rules and Memory from the phone's thread. The frames are built from the
dashboard's own components and tokens;
the memory browser, the rule rows and the phone shell are new and composed
from existing pieces. The phone frames sit in the thread-with-a-Now-bar
shell of the mobile design. Wording in the frames is not final.
