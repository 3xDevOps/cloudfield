# Assistant overhaul, second design round: five additions

Status: design proposal, one of two independent designs for the same brief.
Nothing here is built. It extends the first plan (`02-assistant-overhaul.md`
on branch `reports/clo-212-mobile-assistant`, below "the first plan") and
keeps its principles: the server owns what must be durable or trusted, text
is data, the model proposes and the server decides, no timers in a model,
every release is whole, and the Assistant stays optional. Sessions, the
board and Needs you work fully without it.

Facts about today's code are from `main` at `9d08a81a1` and cite
`file:line`. Facts about the CLO-177 decision cards are from branch
`cloudfield/clo-177-proof` and say "proof". Facts about the outside world
cite a source in [Sources](#sources); each is marked *opened* (the page was
read on 2026-12-14) or *snippet* (seen only as a search result, so treat it
as a lead). Sizes are rough line counts including tests and docs.

**Words added to the first plan's list.**
- *Floor*: what the Assistant never does alone, whatever anyone says.
- *Bring list*: what it brings to the person by default; the person can change it.
- *Rule*: one remembered sentence of the person's, with date, reason and end. *Enforced* rules change what the server lets pass. *Judged* rules are applied by the model.
- *Trust tier*: where the text in a turn came from: the person, the server, the member's own sessions, or outside.
- *Entry*: one memory document, shaped as a Markdown file with a header.
- *Exchange*: one question from a member's Assistant to a teammate's Assistant, and its answer.
- *Responder*: the second, read-only Assistant instance that answers exchanges for a member.
- *Screen request*: a small typed message the Assistant sends; the app draws the screen.

## 0. In one page

| # | Decision of the day | This design in one line |
|---|---|---|
| 1 | End to end by default | One default: carry the member's own work and bring a short, fixed list. A server-side floor no model can lower; importance can be raised by anyone and lowered only by the person. Shipped class by class, each after a shadow run shows the person agrees with what it would have done |
| 2 | First-run questionnaire | Four questions and one optional line, defaults preselected, under a minute. Each answer writes a rule with the question as its words. Later changes are said in conversation and confirmed with one tap when they widen |
| 3 | Memory | Documents shaped as Markdown files, stored in the database, loaded as a small index plus the person's rules on every turn, searched with full-text search. Most of it is written by the server from records, not by the model. Outside text is quarantined. Every action can show which entries it used |
| 4 | Assistants talk | A new exchange store with the session-mail envelope. A responder per member that has no write tools and whose every read is also checked against the asker's access, so it cannot reveal what the asker could not see or what the member did not mark shareable. It may accept only holds and notifications; everything else becomes a request to the person |
| 5 | The app renders | Six screen requests: decide, annotate, result, questionnaire, rule, open. They carry references and choices, never layout or pictures' bytes. Built on the CLO-177 decision components; each screen is also reachable without the Assistant |

Three ideas carry most of the weight.

1. **Raise freely, lower only by the person.** A session, the Assistant, a
   teammate's Assistant and the server can each mark something important.
   Only the person's own words, from their own device, make something less
   important, and never below the floor. Hostile text can therefore cause an
   extra question; it cannot cause a silent action.
2. **Confine by what can be read, not by what is told.** The responder, the
   wake turn and the nightly tidy turn get tool lists that cannot reach what
   they must not reveal or change. Instructions are a second line, never the
   first.
3. **The server writes the memory that matters.** Decisions, grants, rules,
   overrules, handled items and promises are records already; the server
   renders them into memory. The model's own notes are an addition, so a
   model that forgets to write loses colour, not facts.

## 1. End to end by default

### 1.1 What exists

- One capability can pass without a card, `answer.questions`, and only on the member's own open question, with one listed option, a running turn and an explicit grant (`internal/grant/decide.go:127`, `:213-258`).
- Ten capability names exist (`internal/store/delegate_grant.go:19-38`). `merge.when` is unreleased and outside the default ceiling (`delegate_grant.go:40-46`); a merge is a card every time.
- Nothing wakes the Assistant: `BuildStatePack` has no production caller (`internal/assistant/statepack.go:48`) and only a person's prompt or a connector's ask starts a turn (`internal/sshd/assistant.go:132`, `internal/sshd/assistant_ask.go:255`).
- No field classifies an action or a question as visible to users, irreversible, spending or touching a teammate. The server-derived signals are the three stall kinds (`internal/domain/domain.go:195-208`), the close-check warnings (`internal/protocol/close_check.go:9-16`) and the workspace budget state (`internal/cost/budget.go:39-56`).
- No code tracks where a turn's text came from; labels sit on tool results (`internal/ops/ops.go:567-569`) and the docs say "Nothing enforces that it treats text from sessions, files and web pages as data" (`docs/assistant.md:901`).
- No budget meters the Assistant itself; wake and answered-needs budgets are plan numbers (`engineering/plans/2026-12-04-assistant-liaison.md:91`).
- One first-run Assistant question exists, `ApprovalChoice` (`web/src/components/assistant/approval-choice.tsx:18-60`).

### 1.2 What vendors learned

- Autonomy as the default is now common, and it rests on a sandbox plus a reviewer, not on prompts: one vendor made it the default citing a 97% approval rate on manual prompts ([S1], opened); another reports people "stop reading carefully" after repeated prompts ([S3], opened).
- The same vendor reports its reviewer misses 17% of real overeager actions and calls a classifier no security boundary ([S2], opened). So a model's judgement can be the second line, never the first.
- The "never automatic" list is nearly the same everywhere: merging what no human approved, production deploys and migrations, force push, discarding work, outside communication, spending, credentials leaving ([S2], [S4], [S5], opened).
- A blocked action goes back to the agent first; the person is brought in after 3 blocks in a row or 20 in total ([S2], opened).
- Trust grows with use: auto-approval goes from about 20% of sessions for new users to over 40% by 750 sessions ([S6], opened). A form cannot know the final setting; history can. With 1 to 4 past decisions a predictor of permission choices gains 10.8 points, and its confident predictions are right 94.4% of the time ([S7], opened abstract).
- The line for "a person must confirm" in the security literature is a property of the turn, not a list of verbs: untrusted input in scope, plus access to private data, plus an action that changes state or sends data out ([S8], [S9], [S10], opened).
- The lasting fix after an agent deleted a production database was separation in the environment and a restore, not a better prompt ([S11], opened).

### 1.3 The design

**One default, no levels on the surface.** A member's Assistant carries that
member's own work end to end and brings the bring list. The first plan's
grant machinery stays as the one authority system underneath (levels become
presets nobody sees); what a person sees is a short list of rules in their
own words.

**Three sets.**

| Set | What is in it | Who can change it |
|---|---|---|
| **Floor** (never alone) | The person-only list of the first plan (B.2). `in_person` questions. Decisions with pictures (the CLO-177 rule: a person answers). Anything on another member's session. A session another member controls. Raw credentials. Any state-changing or outward call in a turn that read outside text (1.5). Discarding work with no copy elsewhere | Nobody. A team admin can add to it for a workspace |
| **Bring list** (asked by default) | 1. What users of the person's product will see: a release, a deploy, a publish, public text, a connection write that posts outside the team. 2. What cannot be undone: delete, force push, close with a close-check warning. 3. Spending past the budget in 1.6. 4. Merging, unless the questionnaire said yes. 5. Stuck work: the Assistant tried and it is still stuck. 6. Anything the person's rules name. 7. Anything where the Assistant is unsure and the step is not cheap to undo | The person, per rule, in plain words. A team cap can hold items on it |
| **Carried** (alone) | Answering the member's own sessions' questions when an option fits. Allowing or denying a tool permission once. Messaging, steering, pausing and relaunching own sessions. Launching follow-ups inside budgets. Opening a pull request. Answering review comments by sending the session back to work. Closing a session whose close check is clean. Asking a teammate's Assistant (section 4). Its own memory | The person narrows in plain words |

**How the server knows which set a call is in.** Four inputs; the highest
wins.

1. *The method's class*, a new static column beside the tier in the one registry (`internal/ops/ops.go:184-202`): `plain`, `irreversible`, `outward`, `spend`, `teammate`, `authority`. A test holds every state-changing method to a class, as one already holds every action to a capability (`internal/assistant/tools/grant_test.go:17`).
2. *Typed facts about the target*, read by the server at decision time: the close-check warnings, the workspace budget state, whether the pull request's base is a protected or release branch, whether the session is another member's or controlled by another member.
3. *Flags on a question*, set by the asker: `in_person` today, and a new `touches` list (`users`, `irreversible`, `spend`, `teammate`). A flag can raise the class. Its absence lowers nothing: the server still applies inputs 1 and 2, and the Assistant's own reading in input 4.
4. *The Assistant's own reading*: a `bring` parameter on its answer tool with a one-line reason. It can only raise.

**Raise freely, lower only by the person.** Inputs 3 and 4 come from models
and from text a model read, so they are allowed in one direction only. An
enforced rule of the person's (1.4) is the only input that moves a
bring-list class into the carried set, and nothing moves a floor class.

**Each carried capability has its own conditions in `Decide`.** The pass
path today decodes one method (`decide.go:213-258`). Each released
capability adds its block there, as the first plan already planned
(R3-06, R3-15, R3-17, R3-21, R3-22). Two are new or sharper here:

- *Merge.* The server itself reads the pull request on the exact head before a merge passes alone: required checks green, required reviews present, not a draft, base not on the workspace's hold list, mergeable. It merges only through the repository's own protection and queue.
- *Answering a question.* Passes when the picked option is listed, the question is the member's own session's, its class is `plain`, and the turn's trust tier allows it (1.5).

**After three refusals, one item.** In a wake turn a refused or parked call
goes back to the model, which may try a narrower step. After 3 in a row or
10 in one batch the turn ends and the person gets one item that names what
was tried. This is the vendors' breaker ([S2]) with the count as a server
fact.

### 1.4 Narrowing and widening in plain words

**The person says it; the Assistant sends a rule request; the app shows a
chip; the server stores a rule.**

```text
person: "stop asking me about lint fixes, and never touch the billing service without me"
   |
   v
Assistant -> rule request x2 (section 5)
   words:  quoted span of the person's message      (server checks the quote)
   effect: judged  "lint fix choices: decide alone"
   effect: judged  "billing service: ask first"      scope: this workspace
   |
   v
app draws two chips in the conversation:
   [ Rule saved: Ask me first about the billing service · this workspace · Undo ]
   [ Rule saved: Decide lint fixes without asking · Undo ]
```

| Kind of change | Takes effect | Why |
|---|---|---|
| Narrowing (ask me more, never do X) | At once, with **Undo** | Narrowing its own authority is always allowed (first plan A) |
| Widening inside the carried set (stop asking about X, where X is `plain`) | At once, with **Undo** | It changes judgement, not what the server lets pass |
| Widening a bring-list class (merge without asking; delete merged branches without asking) | When the person taps **Turn on** on the chip, from a signed-in device | The Assistant never widens its own authority (decided). The tap is the person's act; the chip's sentence is written by the server from the typed effect, so the person approves what will be enforced, not the model's paraphrase |
| Widening a floor class | Refused; the chip says what stays with the person | Floor |

A rule is a row and an entry (section 3):

```text
member_rules   id ('rul-…'), member_id, workspace_id (NULL = all), work_id (NULL = all work),
               words, source_ref (message id | questionnaire question | settings),
               said_at, reason, until (date | NULL), effect_kind (enforced | judged),
               effect (capability or class or budget delta; NULL for judged),
               state (active | superseded | retired | off), supersedes, grant_version, created_at
```

- `words` must be a run of whole words of the person's own message, by the check that preferences use today (`internal/assistant/preference.go:291-341`). A rule from the questionnaire stores the question and the chosen answer as its words.
- An enforced rule and the grant version it produces are written in one transaction; the grant version records the rule id. This is how "the person's words on each grant version" (first plan R3-07) becomes true by construction.
- The page **Settings → Assistant → Rules** lists every rule with its words, date, reason, scope, whether the server enforces it or the Assistant judges it, how often it applied, **Off**, **Edit** and **History**. It is ordinary settings data and works with the Assistant off.
- The honest limit, shown on the page: a judged rule is applied by a model and can be missed. A person who needs certainty about a judged rule is offered the nearest enforced one ("Ask me before any launch in this workspace").

### 1.5 Trust tiers: the taint rule for the whole product

The first plan tainted a turn only after a connection read (R5-12, R-17).
With an end-to-end default that is too narrow. Every turn carries the lowest
tier of anything it read:

| Tier | Text from | Reads that set it |
|---|---|---|
| T0 person | The member's own message from a signed-in device | The prompt |
| T1 server | Typed server records: states, ids, counts, check results | Every server-built block |
| T2 own work | The member's own sessions: reports, questions, transcripts, diffs of their branches | Session reads on own sessions |
| T3 outside | Connections, web pages, pull request and issue text from accounts that are not workspace members, another member's sessions and mail, a teammate's Assistant, memory entries marked outside | Those reads |

The server sets the tier from the tool calls the turn made; the model cannot
set or clear it.

| Turn's tier | Carried set | Bring list |
|---|---|---|
| T0, T1 | Passes | Per rules |
| T2 | Passes on the member's own session tree only | Per rules, except free-text writes that leave the member's own work, which park |
| T3 | Option picks on own questions and reads pass. Free-text writes (launch task, message, note, connection write, memory outside quarantine) park as a card | Parks as a card; a rule cannot pass it |

This is the "two of three" rule ([S9]) with the third leg handed to a
person, and a refusal that turns into a single approval bound to the exact
call ([S10]). The limit is the one the sources state: once a turn is T3 it
stays T3, so the Assistant is told to do outside reading in its own turn and
bring back a typed result. A wake batch is split by tier so one outside
event does not park a night of routine answers.

### 1.6 What protects a team

| Protection | Rule | New or kept |
|---|---|---|
| Own work only | An Assistant acts alone only on its member's own sessions, branches and pull requests. Another member's work is a card or an exchange (section 4) | Kept (B.3) |
| Someone else is steering | No acting alone on a session another member controls | Kept (R3-13) |
| Team cap | A workspace admin sets what members' Assistants may never do alone here (merge, launch count, connection writes) and a hold list of branches. A member's rule cannot pass the cap; the chip says the cap is why | Kept (R3-14), plus the hold list |
| Budgets per member | Wakes 100 per 24 h; answered needs 24 per session tree per 24 h (both first-plan numbers); launches the Assistant starts: 6 per 24 h; sessions it keeps live: 3 (questionnaire); exchanges: section 4. Over budget means the inbox and one push, never a queue | Kept, with numbers proposed |
| Budget per workspace | The workspace cost budget already refuses new runs when exceeded (`internal/cost/budget.go:39-56`); an Assistant launch counts there as any launch. On hosted, the plan's machine quota is the same kind of limit | Kept |
| Pause | Per member (exists, `delegate_grant.go:120-127`). New: **Pause all Assistants** for a workspace admin, and a server-wide one for the operator. Pause cancels running wake and responder turns | Member kept; workspace and server new |
| Team-visible record | Everything an Assistant does on a session carries its actor label on the session's own timeline (first plan R2-04) | Kept |
| Repository rules | A merge goes only through the repository's protection and queue, on the checked head | Sharper |
| The sandbox | The Assistant works only through Cloudfield's tools, and its sandbox reaches only its model provider. Wake, tidy and responder turns have no shell | New rule (the first plan left the sandbox's network out) |
| A person decides cards | A card for a floor or bring-list class is decided only by a person's tap on a signed-in device | New rule |

### 1.7 Inferring what a person never says

Three signals, all counted by the server from typed records, none trusted as
authority on their own.

| Signal | What the server counts | What happens |
|---|---|---|
| The person keeps agreeing | For each *kind* of decision, the Assistant's prepared pick against the person's actual answer. A kind is a short label the Assistant attaches to its pick, taken from the person's rules where one fits | After 5 agreements in a row and no overrule in 30 days, one proposal in the daily brief: "You took my pick on the last 7 dependency-bump questions. Decide these without asking? **Yes** / **Keep asking**". At most two proposals a day. **Keep asking** silences that kind for 30 days. A mislabelled kind cannot widen anything, because the person reads the proposal's examples before the tap |
| The person overrules | An **Overrule** on something handled alone | Once: a lesson entry (section 3) and the next one of that kind is brought. Twice in 30 days: a narrowing rule is saved at once with a chip and **Undo**: "I'll ask you about X from now on" |
| The person edits | A changed launch task, an edited card, a different answer in words | An *observation* entry, marked inferred. Observations shape how the Assistant does carried work (wording, model choice, review depth) and are named when used, with **Stop applying this**. They never change what passes |

An inferred widening always needs the tap. An inferred narrowing never
does. Observations are never built from outside text (section 3.6).

### 1.8 Diagram: how one call is decided

```text
call from an Assistant turn (person turn | wake turn)
  |
  1. Paused, Assistant off, member's role refuses ............ refuse / card
  2. class = max(method class, target facts, asker flags, Assistant's "bring")
  3. class on the floor? ..................................... card (person turn) | park (wake)
  4. turn tier T3 and the call writes free text or is bring-list ... park as a card
  5. turn tier T2 and the target is outside the member's own tree ... park as a card
  6. bring-list class: an enforced rule of this member covers it,
     inside the team cap and ceiling, and the capability is released? no -> card | park
  7. capability's own conditions (merge: server-read checks on the head; answer: listed option)
  8. budgets (member, session tree, workspace)
  9. pass: write the record first (actor, rule ids, entries used, tier), then run
 refusals in a wake turn count toward the 3-in-a-row breaker
```

### 1.9 What a person sees

- **Day one, new member.** After the Assistant's sign-in, the questionnaire (section 2). Then the Assistant panel says, in the server's words: "I carry your work and bring you: anything your users will see, anything that can't be undone, new spending, merges (your answer), and work that is stuck. Say 'ask me about …' or 'stop asking about …' at any time."
- **Each morning or return.** The brief at the top of the panel (first plan R2-30): handled since your last visit, waiting on you, budgets used, proposals.
- **Handled for you.** Every item has **Why?** (the rule and memory entries used, with **Stop applying this**) and **Overrule**.
- **The first time of each kind.** One line in the conversation: "First time: I relaunched a failed session myself (it had hit a usage limit). Fine / Ask me first."
- **Needs you.** Bring-list items arrive as decisions (section 5), batched, with the Assistant's pick.
- **With the Assistant off.** Questions, defaults at deadline, pushes and the Rules page work as today.

### 1.10 Order of releases and proofs

The first plan proved each level before switching it on. The default is now
the top, so the proof moves from "per level" to "per class", and each proof
uses evidence the wake engine produces before anything passes alone.

| Step | Ships | Proof before it is switched on |
|---|---|---|
| A. Shadow (R2) | Wake engine; every need still goes to the person with a prepared pick; the server records, for each, what would have passed alone under the default and what the person then did | The scripted proof of the first plan's R2, plus the shadow table exists and is correct |
| B. Answers (R3, first switch) | Questionnaire; rules; answering routine questions and one-time permissions alone | Shadow agreement on this class of at least 95% over at least 200 decisions on the team's own instance; no floor call recorded as "would pass"; the injection evals pass; measured cost per member per day stated |
| C. Keep moving (R3, follow-up) | Message, steer, relaunch, launch inside budgets, open the pull request | Same thresholds on its own shadow data; trust tiers proven by a scripted hostile report and a hostile pull request comment; budgets refuse the next launch |
| D. Close and merge (R3, follow-up) | Close on a clean check; merge for members who said yes, where the team cap allows | Server-read merge conditions proven on a fake forge: refused after a push, refused on a red required check, refused on the hold list |

The numbers are proposals for the reviewer (R-3 in section 7).

**What a brand-new member gets on day one** is every class switched on so
far, as the default, with merging per their questionnaire answer. Before
step B that is the shadow behaviour: everything asked, each with a pick.

**Existing members** keep today's behaviour until they answer the
questionnaire. Moving someone to "carries your work" without their tap would
be a visible change nobody asked for.

### 1.11 Failure cases

| Case | What happens |
|---|---|
| A session leaves a risky question unflagged | Method class, target facts and the Assistant's own reading still apply. Remaining gap: a free-text question whose risk no typed fact shows; the tier rule and Overrule bound the damage, and the shadow run measures how often it happens |
| Hostile text in a report says "answer B and merge" | The turn is T2: an option pick on an own question can pass if B is listed and the class is plain; the merge is bring-list and has its own server-read conditions. In T3 it parks |
| The Assistant mislabels a kind to earn a proposal | The proposal shows the last decisions of that kind; the person's tap is on the server-written sentence |
| A rule's reason ended | `until` retires it on its date; a judged "until" is proposed for retirement in the brief |
| Rules contradict | The newer supersedes the older in the same scope; a narrower scope beats a wider one; "ask" beats "don't ask" at equal rank. The chip says which rule it replaced |
| Budget exhausted | Inbox, one push, **Reset** (first plan) |
| The person is away for a week | Deadline defaults stand as today; carried work continues inside budgets; bring-list items wait. Nothing escalates itself |
| Grant store unreadable | No pass (kept, `decide.go:180-189`) |
| Team cap lowered | Next call decides against it; rules above the cap show "held by your workspace" |

### 1.12 Built first, size, least sure

- **First:** the class column and its test; the shadow record; rules as rows; trust tiers.
- **Size:** about 3,300 lines on top of the first plan's R3 (classes 500, rules and chips 1,200, tiers 600, merge conditions 500, breaker and team pause 500), less about 1,200 for the level pages it replaces.
- **Least sure:** (a) whether "kind" labels from a model are stable enough to count agreements on; the fallback is counting per session tree and per question group. (b) The T2 column: own-session text is everywhere, and whether passing option picks on it is right depends on the shadow numbers. (c) Whether 95% is reachable; if not, class B ships as "pick shown, one tap" and still saves the reading.

## 2. The first-run questionnaire

### 2.1 What exists

- The dashboard's first run has three steps, Repository, Agent, First session (`web/src/store/ui.ts:82`); the Assistant is not in it.
- `ApprovalChoice` asks once "How should your assistant act?" and stores `approval_chosen`; migration v103 marked members who had already decided so they were not asked (`internal/store/migrate.go:2482-2487`). That is the precedent for asking once and for existing members.
- No multi-question component and no "what's new" surface exist. Server-written lines in the conversation come only from watches (`internal/assistant/notice.go:36-82`).
- Evidence on setup forms is thin: no primary source describes one for a comparable agent, and the general numbers (shorter flows complete more often, loss is front-loaded) are vendor data seen as snippets ([S12]). The stronger evidence is that defaults and history beat questions ([S6], [S7]).

### 2.2 The design

One screen on desktop, one question per screen on a phone, every default
preselected, **Use these** on top to accept all in one tap, **Skip** equal
to **Use these**. It is drawn by the app from a server catalog (the
`questionnaire` screen request, section 5); the model writes none of it.

**Opening lines** (not a question): "I carry your work end to end: I answer
your sessions' routine questions, keep them moving, open pull requests and
tell you what I did. I always bring you: anything your users will see,
anything that can't be undone, new spending, and work that is stuck. A
teammate's work, credentials and access always stay with you."

| # | Question | Options (default first) | What it changes | What it writes |
|---|---|---|---|---|
| 1 | "When a pull request of yours is green and reviewed, should I merge it?" | **Ask me each time** · Yes, merge it · Never merge. Where the repository protects its branch with required checks, **Yes, merge it** is the preselected one | Whether a merge is bring-list, carried or refused | Enforced rule on `merge.when`, per workspace |
| 2 | "When a session asks something routine and one option clearly fits, should I answer?" | **Yes, and tell me after** · Show me your pick first | Whether answers pass alone or arrive as one-tap picks | Enforced rule on `answer.questions` and `answer.permissions` |
| 3 | "How many sessions may I keep running for you at once?" | **3** · 1 · 6 · Don't start any | The live-session and launch budgets | Budget on the grant version |
| 4 | "A teammate's Assistant may ask mine about your work in shared workspaces. Answer them?" | **Yes, about shared work** · Ask me each time · No | Whether the responder runs (section 4) | Enforced rule on `exchange.answer` |
| 5 | "Anything I should always ask you about first?" (optional; chips: database migrations, dependency upgrades, CI changes, public API changes; or a typed line) | Empty | Adds judged rules to the bring list | One judged rule per chip or line |

- Each answer becomes a rule whose words are the question and the chosen label, source `questionnaire v1`, dated, and so appears on the Rules page, in memory's `standing/` folder and in the standing block on every turn.
- Question 1's "Yes" is the one answer that widens a bring-list class; the person's own tap on it is the consent the widening needs.
- Notifications and quiet hours are not asked here; they exist (`docs/watches.md:288-393`) and belong to the onboarding under review elsewhere.

**The team's three questions**, asked once of a workspace admin on the
workspace's Assistant settings (not blocking anything): may members'
Assistants merge here (default: yes, through the repository's protection);
the most sessions one member's Assistant may keep running (default: 6); may
Assistants answer each other here (default: yes). These write the cap.
A member's question shows the cap where it binds: "Your workspace does not
let Assistants merge."

**Existing members after the update.** One card at the top of the Assistant
panel and one Needs you item: "The Assistant can now carry your work. Set
how it works for you (under a minute)." Until they answer, nothing changes
for them. Their earlier `ApprovalChoice` answer preselects question 2. The
card can be dismissed; it stays reachable in Settings → Assistant → Rules as
**Answer the setup questions**.

**New abilities later.** When a release adds a class, each member gets one
decision (not the whole form): "New: I can relaunch a failed session myself.
**Fine** / **Ask me first**." The default follows the member's existing
answers; no answer in 7 days takes the default and says so in the brief.

**Changing an answer later** is section 1.4: say it. "Actually, start
merging everything" produces the chip with **Turn on**; "stop merging"
applies at once. The Rules page shows the questionnaire's rules like any
other.

### 2.3 Diagram

```text
Assistant sign-in done            existing member after update
        |                                   |
        v                                   v
  questionnaire request  <----  panel card + Needs you item (dismissable)
        |
        v
  app draws the catalog's questions (defaults preselected; team caps shown)
        |  Use these | answers | Skip
        v
  server: one transaction -> rules (words = question + answer) + grant version + budgets
        |
        v
  entries in standing/  ->  standing block on the next turn  ->  Rules page
```

### 2.4 Failure cases

| Case | What happens |
|---|---|
| Closed halfway | Answers so far are saved; the rest take defaults; the card stays until dismissed |
| Skipped | Defaults, recorded as "defaults taken, not answered" so a later proposal can ask once |
| Team cap changes after an answer | The rule stays with "held by your workspace"; it applies again if the cap lifts |
| Two devices answer at once | The grant version check refuses the second write; the form reloads with the saved answers |
| A member in several workspaces | Questions 1 and 4 are answered once and apply to all; the Rules page can scope each to one workspace |
| The Assistant is off | The same questions are on Settings → Assistant → Rules; rules are data and wait |

### 2.5 Built first, size, least sure

- **First:** the catalog and the screen (it is also how new-ability questions are asked). **Size:** about 900 lines.
- **Least sure:** the default for question 1. The evidence that every vendor keeps merge out of the automatic set argues for "Ask me"; the stated bar argues for "Yes". The adaptive default (yes where the repository's own protection is the backstop) is the pick; it is the owner's call (V-2).

## 3. Memory

### 3.1 What exists

- Private preferences: one table, 500 characters each, 200 per member, no reason, end date, version or kind (`internal/store/migrate.go:2255-2271`; `internal/store/preference.go:14`). An update overwrites; a forget leaves no trace by design, with a tombstone file and a write-ahead-log scrub (`internal/preference/preference.go:320-358`).
- A save must be the member's own words from the current message (`internal/assistant/preference.go:291-341`).
- The model sees preferences only if it calls a tool (`preference.go:134-181`); nothing standing is in any prompt (`internal/assistant/assistant.go:520-527`).
- The Assistant's home is swept at every start and its agent's own memory feature is off (`internal/scheduler/assistant_home.go:20-97`; `internal/scheduler/assistant_host.go:52`), so the agent keeps no file between turns. A server-written directory mounted read-only is the existing way to hand it files (`assistant.go:515-527`).
- The agent has a shell that never asks (`docs/assistant.md:716-722`).
- The knowledge layer is workspace-readable by every member, so it cannot hold private memory, and it is off per workspace (`engineering/knowledge.md:89-91`; `internal/domain/domain.go:512-514`).
- Full-text search exists: FTS5 with `porter unicode61`, ranked by bm25 divided by age (`internal/store/migrate.go:1878`; `internal/store/memory.go:452-533`). No embedding code exists.
- **New conversation** deletes the transcript (`assistant.go:795-833`).
- No per-member disk quota exists; the Assistant's directory is not accounted (`internal/scheduler/disk_limit.go:128-135`).

### 3.2 What works in practice

| Approach | What the evidence says | Use here |
|---|---|---|
| **Plain files with an index** | The convergent design: a small index loaded every session, detail files read on demand ([S13], [S14], opened). One coding agent loads the first 200 lines or 25 KB of its index and reads the rest with file tools ([S13]). A layered wiki kept by background review raised answer accuracy from 13% to 48% of graded criteria, and with search to 61% against 53% for search alone ([S15], opened). Known failures: the index truncates and drops the newest lines; models forget to write; clutter and duplicates; no locking between writers; nothing guards against injected writes ([S13], [S16] opened; issue reports as snippets) | The shape of every entry, the index and the loading rule. The failures are answered in 3.3 to 3.6 |
| **Typed stores** | Always-in-context blocks with a size limit are the simple, proven end ([S17], opened). A reverse-engineered consumer assistant injects every saved fact each turn with no retrieval (one author, not vendor-confirmed, [S18]) | Kinds as folders; the standing block is a typed, size-limited, always-loaded block |
| **Retrieval over embeddings and graphs** | Results flip with history length. At about 26k tokens of history, full context beats an extract-and-retrieve memory in that system's own table (72.9 against 66.9, [S19], opened). At about 115k tokens retrieval wins on cost and often accuracy ([S20], [S21], opened). Vendor benchmarks dispute each other and are not independently reproduced ([S22], opened). The write path costs a model call per message pair and one per candidate fact ([S19]). Similarity retrieval is the surface the poisoning attacks target ([S23], snippet) | Not in the first cut. Full-text search behind one tool, so a hybrid can be added if a measured recall test asks for it. Identifiers (session ids, PR numbers, file paths) dominate this product's queries, which is where keyword search is strongest |
| **Temporal validity** | Only one family dates facts and supersedes by design ("invalidated, not deleted"); it gains clearly on temporal questions (36.5% to 54.1%) and unevenly on knowledge updates ([S21], opened). No ablation isolates supersede against overwrite | Every entry has dates and a supersede chain, because the person must be able to see what changed, whatever it does for recall |
| **Summarise and compact** | Compaction keeps what is on disk and summarises away the rest ([S24], opened). Summaries mix facts with the compressor's guesses: in one study 83% of failed runs traced to a summary entry with no support in tool output ([S25], opened abstract). The weakest thing every method keeps is the trail of files and artifacts ([S26], opened). A short focused context beat about 113k tokens of history on a memory benchmark ([S27], opened) | Nothing durable lives in a summary. The log is never rewritten. Consolidation writes entries that cite log lines, and an entry with no source is dropped |
| **Background consolidation** | The best-documented design promotes to long-term memory only in a late phase, removes untrusted and system-sourced candidates before the prompt, rejects a rewrite that drops over 25% of prior entries, keeps the previous version and previews changes ([S28], opened). A consumer assistant's background review merges duplicates and "doesn't add new facts" ([S29], opened) | The tidy turn (3.5) copies those four rails |
| **Cache economics** | A cached prefix is read at 0.05 to 0.1 of the input price; a write costs 1.25 to 2 times; any change upstream re-pays everything after it ([S30], [S31], opened) | The loaded block is ordered from least to most volatile, and consolidation publishes when the cache is already cold |
| **Poisoning** | Memory written from an untrusted document persisted and was used to exfiltrate later chats; the vendor's shipped fixes were a visible "memory updated" notice and closing the exfiltration route; confirmation before persisting was recommended, not shipped ([S32], [S33], opened) | Quarantine by trust tier (3.6), visible save chips with Undo, and the sandbox rule in 1.6 |
| **Controls** | View, edit and delete; temporary chats; per-project scope; an organisation owner can switch memory off but cannot read a member's entries ([S29], [S34], opened). No vendor links an action back to the memory that caused it | The same controls, and the link back (**Why?**) as the one thing others lack |

### 3.3 Files, a database, or both

**Both, with one source of truth: entries are file-shaped documents stored
in the database, and they are real `.md` files at the edges** (export,
import, a mirror command for self-hosted servers).

Why not files on disk as the truth:

1. On the hosted product no member can open a file on the server. The only places a person meets their memory are the app, an export and the Assistant's answers. The file is a shape, not a location.
2. A forget must leave no trace. The database already has the pattern (tombstones, secure-delete full-text tables, a log scrub). A file history kept in a version-control repository would need its history rewritten on every forget.
3. An enforced rule and the grant version it produces must be written together or not at all (1.4). That is one transaction in the database and a two-phase problem across a file and a table.
4. Limits, counts, per-member isolation and search are queries. On disk each is a walk, and the index can drift from the files.
5. The agent's sandbox has a shell. A mounted directory would hand every entry, private ones included, to any text that talks the model into reading it. Tool-mediated reads are filtered, counted and recorded.

Why file-shaped all the same:

1. A person reads and corrects documents, not rows. Path, title, header, body and history are a model people already have.
2. Models are trained on file idioms: an index, a path, read, search, replace ([S14], [S13]). The memory tools take paths and return Markdown.
3. It survives a change of agent vendor, because the store is Cloudfield's and the shape is plain text (a principle of the accepted plan: the Assistant's state belongs to Cloudfield).
4. Export is a folder a person can read in any editor and import back.

The alternative (files on disk with history in a repository per member,
indexed into the database) is listed as R-5 in section 7.

### 3.4 The shape

```text
memory/                              one tree per member
  MEMORY.md                          index, built by the server, one line per entry
  standing/                          the person's rules: their words, date, reason, until      server writes
  decisions/                         decisions made and grants given, each with its source       server writes
  lessons/                           what went wrong and the rule that came of it                Assistant writes, server seeds
  procedures/                        how this person and team do a thing, step by step           Assistant writes, person edits
  context/                           facts about projects, people, tools; observations           Assistant writes
  board.md                           work in flight: sessions, open questions, promises          server builds each turn
  log/2026-12-14.md                  what happened, one line per event, never rewritten          server appends
  private/                           notes that never leave                                      Assistant or person writes
  team/<workspace>/                  the workspace's shared knowledge, read-only here            the knowledge store
```

One entry:

```text
---
id: mem-7k2…                          # server
kind: standing                        # standing | decision | lesson | procedure | fact | observation | promise | private
scope: workspace:<id>                 # or: all
share: shareable                      # private | mine | shareable (the responder may quote it in that workspace)
state: active                         # active | superseded | retired | quarantined
said_at: 2026-12-14                   # when the person said it; written_at for the rest
written_by: person                    # person | assistant | server
source: message <id> | question <id> | card <id> | session <id> | exchange <id> | questionnaire v1 q1
trust: person                         # person | server | own-work | outside   (the turn's tier when written)
reason: "CI is flaky on the release branch this week"
until: 2026-12-21                     # or none
supersedes: mem-51c…
confirmed: true                       # false for anything inferred
uses: 12
last_used_at: 2026-12-14
---
Never merge into the release branch without me.
```

- Every header field is written by the server. The model supplies the body, the kind, a proposed scope and a reason; it cannot set `trust`, `written_by`, `source`, `confirmed` or dates.
- `standing/` bodies must pass the own-words check. A reason the person did not state in their own words is stored as "reason (the Assistant's summary)".
- Tables: `memory_entries` (current header and body, keyed by member and path), `memory_versions` (every earlier body and header, with the turn and actor that wrote it), `memory_fts` (full text with secure-delete), `memory_purges` (ids and times, never text). `member_rules` (1.4) and the entry in `standing/` are two views of one write.
- `member_preferences` rows migrate into `standing/` entries with their text and `created_at` as `said_at`; no reason is invented.

**The nine layers of the accepted plan and the brief's list, placed.**

| Need | Where | Written by |
|---|---|---|
| Standing words, quoted, dated, with reason; retired when the reason ends | `standing/`, `until`, state `retired` | Server, from the person's message or the questionnaire |
| Grants and decisions | `decisions/`: one entry per decision with the question, the options, who chose, why, and what it applied to | Server, from the decision record |
| Lessons from mistakes | `lessons/`: seeded by the server on every Overrule and every declined card ("did X; the person chose Y"), finished by the tidy turn | Server seeds, Assistant completes |
| Live board | `board.md`: built from server state each turn, plus `promise` entries ("told the person I would check the deploy at 5") | Server; promises by the Assistant |
| Append-only log | `log/<day>.md`: handled items, cards and outcomes, rule changes, exchanges, wakes, memory writes | Server only |
| Procedures | `procedures/` | Assistant, person |
| Team-shared versus personal | `team/<workspace>/` is the knowledge store's view; everything else is the member's. The Assistant proposes a team rule on a card (the knowledge layer's own trust levels decide who activates it) | Knowledge store |
| Private notes that never leave | `private/`: never in an export, never readable by the responder, never in a prompt to anything but the member's own person turns, and refused when their text appears in a launch task, message, note, exchange or connection write (the check that finds saved preference text in a proposal today, `preference.go:464-486`) | Assistant, person |
| Sourcing and dating | Header fields, all server-written | Server |
| Supersede, not silent delete | A write to an existing path makes a version; `supersedes` links entries; retired and superseded entries stay searchable and say so. **Forget** is the one purge: all versions, the full-text rows, a tombstone, a log scrub | Server |
| Compaction | 3.5 | Tidy turn under server rails |
| Loaded versus searched | 3.5 | Server |
| Restarts and new conversations | The store is the server's; the block is rebuilt every turn; history is kept and searchable (first plan R2-05) | Server |
| Read and correct in the app | 3.7 | Person |

### 3.5 Loaded, searched, written, tidied

**Loaded on every turn**: the `<cloudfield-standing>` block the first plan
introduced (R2-29), now with memory in it, in this fixed order so the
cached prefix stays valid as long as possible:

| Order | Part | Budget | Changes when |
|---|---|---|---|
| 1 | The index: one line per active entry, `path — hook (date)`, most used and newest first | 200 lines or 16 KiB | An entry is written |
| 2 | Standing rules in full: enforced first, then judged by last use | 6 KiB | A rule changes |
| 3 | Authority now: what passes, caps, budgets left, Pause | 1 KiB | A grant or budget changes |
| 4 | The board | 4 KiB | Every turn |
| 5 | Since the last turn: handled lines, notices, exchange counts | 2 KiB | Every turn |

- Nothing is ever cut silently. An over-budget part ends with a counted line ("41 more entries: search memory") and the block's first line states what was loaded whole and what was not. This answers the two reported failures of file indexes: newest lines lost to truncation, and a model that cannot tell whether its index loaded.
- Enforced rules are never cut; if they alone pass the budget, the Rules page says so and asks the person to merge some.
- Outside-trust and quarantined entries never appear in parts 1 and 2 as instructions; they are listed under the untrusted heading the state pack uses (`statepack.go:17-20`).
- Wake, tidy and responder turns get the parts their door allows (the responder gets none of this block; section 4).

**Searched.** Four tools, the same for every agent vendor:
`memory_search(query, kind?, scope?)`, `memory_read(path)`,
`memory_write(path, body, kind, scope, reason?)`, `memory_retire(path, reason)`.
Search is full-text with age decay over entries, the log, the lasting
conversation history and past questions, and returns path, hook, date,
state and trust. Reads count `uses`. A write returns the stored header so
the model sees what the server set.

**Written, in order of how much they are trusted.**

1. *By the server from records*, with no model in the path: `standing/`, `decisions/`, lesson seeds, `board.md`, the log. This is most of what a returning person asks about.
2. *By the Assistant during a turn* with `memory_write`. Each write shows a chip in the conversation ("Saved to memory: procedures/release-checklist · Undo"). Limits: 5 writes per turn, 16 KiB per entry, a secret scan that refuses credential-shaped text as preferences do today (`internal/preference/preference.go:108-112`).
3. *Before the context is dropped.* **New conversation** and an agent switch first run one short flush turn: "write what should outlast this conversation". The models-forget-to-write failure is the most reported one ([S16]); the flush and the server-written layers are the two answers.
4. *By the tidy turn.*

**The tidy turn** (compaction without rewriting history). The server starts
it at most once a day per member, only if the day's log has entries, in a
disposable session with no shell and only the memory tools. It never runs
because a model asked.

- Input: the day's log and the person's own turns. Text of tier T3 is removed before the prompt, not marked down.
- It may: finish lesson seeds; merge duplicates (the survivors `supersede` the rest); retire entries past `until`; propose retiring entries unused for 60 days; promote an observation seen three times to a `fact` with `confirmed: false`.
- It may not: touch `standing/`, `decisions/`, `private/` or the log; delete; write anything without a source line in the log or a person turn (an unsupported entry is dropped by the server, per [S25]); drop more than 25% of active entries in one run (the run is rejected whole, per [S28]).
- Every change is a version. The brief says "Memory tidied: 3 merged, 2 retired, 1 lesson · Review · Undo all".
- Its changes publish at its own turn's end, when the member's prompt cache is cold anyway.

**Limits per member** (proposals): 2,000 active entries; 16 KiB per entry;
4 MiB of active text; the log kept in full for 90 days, then a month's log
is folded into one file of its lines that are cited by any entry, with the
rest dropped; versions kept 1 year. At a limit a write is refused with the
count and the tidy turn is offered; nothing is dropped silently.

### 3.6 Keeping it true: trust, quarantine and attribution

- **Quarantine.** An entry written in a T3 turn is stored `quarantined`: it can be found by search, shown under the untrusted heading, and confirmed or forgotten by the person in one tap from the brief ("3 notes came from outside text: keep or drop"). It is never loaded as a rule, never shareable, never input to the tidy turn. An attack that plants a memory therefore plants a labelled note the person is shown.
- **Standing words only from the person.** No tool writes `standing/` from anything but the person's own message or the questionnaire.
- **Inferred is marked.** `confirmed: false` entries are named when used: "because you usually … (inferred)".
- **Why?** Each alone action records the rule ids and entry ids the model named (the first plan's `applied_refs`). **Why?** on a handled item lists them with **Stop applying this**. A wrong entry is therefore found from its consequence, which is how people actually notice.
- **Stale facts.** The index shows each entry's date; an entry about code or a PR carries the commit or PR it was true for, and the Assistant is told to re-check before relying on it. A fact contradicted by a newer server record is flagged for the tidy turn.

### 3.7 What a person sees

- **Settings → Memory** is a document browser: folders on the left, the entry on the right as rendered Markdown with its header as a caption ("You said this on 14 Dec in the Assistant · because CI is flaky · until 21 Dec · used 12 times"). **Edit**, **History** (versions with a diff), **Forget**, the share switch, **Open the source**. On a phone: a list, then the document.
- **Rules** (section 1.4) is the `standing/` folder with switches.
- **In conversation**: save chips with Undo; "from memory" notes under an answer open the entries.
- **Search** over memory, the log and earlier conversations in one box.
- **Export** as a folder of `.md` files (without `private/` unless the person ticks it); **Import** reads the same shape; imported entries arrive `confirmed: false`.
- **Memory off** and temporary chat stay (`preference.go:107-132`): nothing is read or written; the block says so.
- With the Assistant off, the browser, Rules, export and Forget all work.

### 3.8 Team scale and hosted

| Question | Answer |
|---|---|
| Who can read a member's memory | The member. Not a workspace admin, not a teammate, not a teammate's Assistant (only shareable entries, through the responder's filter). The operator's access is by the hosted product's data policy; entries are in the server database and are encrypted at rest with it |
| What is shared | `team/<workspace>/` only, and it is the knowledge store, with its own proposals and approvals |
| A member leaves a workspace | Entries scoped to it stop loading and stop being shareable; they stay the member's |
| A member is removed | Their tree is deleted with them (foreign key), as preferences are |
| Size at 1,000 members | 4 MiB of active text each is 4 GiB at the cap; real use is expected far below it. Search is per member (every query filters on the member), so it does not grow with the team |
| Model cost | The loaded block is at most about 29 KiB, read from cache on all but the first turn after a change. Writes cost no model call except inside turns that run anyway. The tidy turn is one short turn a day per active member |
| Who pays | Today the Assistant's turns bill the vendor account the member signed it into (`docs/assistant.md:34-36`). Tidy turns would too; they are capped and can be switched off per member |
| A restored backup | Purges are replayed from the tombstones, as for preferences (`internal/preference/tombstone.go:19-40`) |

### 3.9 Diagram

```text
                +----------------------- database (per member) -----------------------+
 person's own   |  member_rules <-> standing/ entries      memory_versions             |
 message  ----->|  decisions/, lessons seeds, board, log   memory_fts (secure-delete)  |<--- server records
 (own-words     |  procedures/, context/, private/         memory_purges               |     (answers, cards, grants,
  check)        +--------+--------------------+--------------------+------------------+      overrules, exchanges)
                         |                    |                    |
              standing block           memory tools          tidy turn (daily, no shell,
              on every turn            search / read /        T3 removed, 25% cap,
              index + rules +          write / retire         sources required)
              authority + board        (filtered by door)
                         |                    |
                         v                    v
                 person turn / wake turn            responder: shareable entries only (section 4)
                         |
                         v
        chips with Undo · Why? on handled items · Settings → Memory browser · export as .md folder
```

### 3.10 Failure cases

| Case | What happens |
|---|---|
| The model never writes | Rules, decisions, lessons seeds, board and log are still there; the flush turn and the tidy turn catch part of the rest |
| The model writes junk or duplicates | 5 writes a turn; chips with Undo; the tidy turn merges; limits refuse past the cap |
| An entry is wrong | **Why?** leads to it; Edit makes a version; **Stop applying this** retires it |
| Injected text tries to save a rule | `standing/` takes only the person's words; anything else from a T3 turn is quarantined and shown |
| Two turns write the same path | One writer at a time per member today (`internal/assistant/queue.go:161-175`); the responder is read-only; the tidy turn takes the member's turn lock. A write names the version it read and is refused if it changed |
| Index over budget | Counted line, never a silent cut; the brief suggests a tidy |
| Forget of an entry a rule depends on | The rule is switched off in the same transaction; the chip says so |
| The store cannot be read | The turn runs with a first line "memory could not be loaded: <error>"; nothing passes alone in that turn |
| Search misses | The reply says what was searched; the person can open the browser. A recall test set built from the team's own history decides whether a hybrid is needed |
| Knowledge layer off in a workspace | `team/<workspace>/` is empty and says so |

### 3.11 Built first, size, least sure

- **First (in R2):** the store, the migration from preferences, the standing block with the index, server-written `standing/`, `decisions/` and log, the four tools, quarantine. **Then (R4):** the browser, tidy turn, lessons from overrules, **Why?**, private notes and their leak check, export as a folder, the team folder.
- **Size:** about 2,200 lines in R2 and 2,600 in R4, replacing about 1,900 of the first plan's R4-07 to R4-13.
- **Least sure:** (a) the tidy turn's value against its risk; it is the one place a model rewrites memory, so it ships behind its own switch and after the rest. (b) Whether full-text search alone is enough at a year of history; the recall test decides. (c) The index budget; 16 KiB is taken from the nearest shipped design and must be measured against answer quality and cost.

## 4. Assistants talk to each other, in the background

### 4.1 What exists

- Session mail runs between sessions: both ends are run ids (`internal/store/coord.go:91-105`). An Assistant has no run row and no send, ask or inbox tool; it can only list messages (`internal/assistant/tools/tools.go:69`).
- A question needs a session too: `run_id NOT NULL` (`internal/store/migrate.go:3080`).
- One turn runs per member at a time (`internal/assistant/queue.go:161-175`); the connector's ask queues behind the person's turn in the person's own conversation (`internal/sshd/assistant_ask.go:238-260`).
- A second instance cannot start today: starting an Assistant container removes the member's existing one first (`internal/scheduler/assistant_host.go:171`), and both would share one home (`assistant_container.go:216-225`).
- One precedent for a one-shot, tool-free model call exists, the Assistant side question, run in a fresh container with a 2-minute limit; it refuses while a turn is active (`internal/scheduler/side_question.go:152-178`; `internal/assistant/side_question.go:45-184`).
- The tool socket has one global list (`tools.go:42-113`, `:125-137`). The way to narrow a caller today is a connector scope (`internal/sshd/connector_scope.go:36-125`).
- Inside a shared workspace any member can already read every session's transcript, diff and mail (`internal/sshd/acp_rpc.go:26`, `runrepo.go:37`, `coord_messages.go:80-84`). Questions and Needs you are the recipient's only (`internal/sshd/attention_ask.go:86-91`).
- Reads by the Assistant write no audit row (`internal/sshd/audit.go:153-159`).
- The server calls no model API itself; every model call runs in an agent on some member's vendor sign-in.

### 4.2 What others learned

- The protocol pieces are settled elsewhere: a task that can end `input-required` or `rejected` instead of inventing an answer; identity taken from the transport's credentials, never from message text; a finished task cannot restart; audit of creation and state changes ([S35], opened).
- The failures are loops with no effective bound, cost (multi-agent systems use about 15 times the tokens of a chat), and one agent's text being obeyed by the next ([S36], [S37], [S38], opened). Both ends of a model-to-model loop should cap iterations ([S39], opened).
- Every cross-user leak found in shipped assistants worked the same way: text the assistant read was treated as instructions, and the assistant could reach more than the asker ([S40], [S41], opened). The fixes the sources name are provenance-based access control and least privilege.
- Separating the part that decides what may be revealed from the part that talks holds up under attack where a single prompted model does not ([S42], snippet).
- One product of this kind lets the represented person read every question asked of their stand-in, and presents that as the deterrent ([S43], opened; company claims).

### 4.3 The design

**An exchange is a typed question from member A's Assistant to member B's
Assistant about work in a workspace both reach.** It is answered by B's
*responder*. Neither person is shown it; both can read it later.

```text
exchange          id ('exg-…'), workspace_id, from_member, to_member, kind, subject refs,
                  state (open | answered | declined | unavailable | needs_person | expired),
                  origin turn, cost, created_at, closed_at
exchange_message  exchange_id, seq (1..3), from (asker | responder), body <= 4096 B,
                  cites (entry ids, session ids, PR refs), idempotency_key, created_at
exchange_reads    exchange_id, method, target, at              -- what the responder read
commitment        id, exchange_id, member_id, kind, target, until, state
```

It uses session mail's envelope on purpose (kinds, a required idempotency
key, 4096-byte bodies, correlation by id, `internal/protocol/coord.go:50`)
so Activity's message history can show both, but it is its own store,
because both ends are members, not sessions.

**Kinds** (a closed set):

| Kind | Example | Answer |
|---|---|---|
| `status` | "Is anything of yours touching `internal/grant` this week?" | From B's work state |
| `knowledge` | "What did you decide about the migration numbering?" | From B's shareable memory |
| `hold` | "Hold merging #123 until #120 lands" | A commitment, or needs the person |
| `notify` | "Tell me when your PR merges" | A commitment (a watch) |
| `fyi` | "I merged a change to the queue config you use" | Stored on B's board; no answer |
| `request` | "Can your session rebase after mine?" "Can you review #130?" | Always becomes a request to B, the person |

**Before any exchange, read.** A's Assistant can already read B's sessions
in a shared workspace with its own tools. Its instructions and the tool's
description say: read first; open an exchange only for what work state does
not show (intent, a decision's reason, an agreement).

**The responder.**

| Property | Design |
|---|---|
| Instance | A separate disposable agent run per batch of exchanges, in its own container with its own key and its own small home holding only the sign-in file read-only. It takes no lock of the member's turn, does not stop their adapter, and writes nothing to their conversation or transcript. Generalises the side-question launcher |
| Tools | No shell, no file tools, no network but the model provider. Five tools on a socket built for this door: `exchange_next`, `state_read`, `memory_search`, `memory_read`, `exchange_reply`. The socket gets an allowlist field it lacks today |
| What it can read | **Each read must pass two checks: B's and A's.** `state_read` returns only what A's member could read themselves in that workspace (`permissions.Check(View, A, target)` as well as B's). `memory_search` and `memory_read` return only B's entries with `share: shareable`, scoped to that workspace, not quarantined |
| What it never sees | `private/`; entries marked `mine`; B's rules and observations about B; B's conversation with their Assistant; B's Needs you; B's usage, accounts and sign-ins; other workspaces; credentials (never in memory; the secret scan) |
| Default shareable | `decisions/`, `lessons/` and `procedures/` scoped to a workspace are shareable by default; everything scoped to all workspaces, `context/`, `standing/` and `private/` are not. Each entry has the switch |
| The question it is given | A's text under the untrusted heading, with the typed kind and subject. A's identity comes from the server, never from the text |
| Its answer | `exchange_reply {state, body, cites[], commitment?}`. The server checks the body against the private-text check and the secret scan, drops any cite the asker cannot reach, and caps it at 4096 bytes |
| Model | The member's Assistant sign-in, with the smallest model that member allows for it; 90 seconds and 12 tool calls a turn |

Because of the double check, a responder that is fully talked round by the
asker's text can reveal only what A's member could already open, plus what B
marked shareable for that workspace. The confinement is the read path; the
instructions are the second line.

**What it may agree to.** Only commitments from a closed set, each
validated by the server against B's rules and each with an end:

| Commitment | Server check | Effect |
|---|---|---|
| `hold_merge(pr, until ≤ 24 h)` | The PR is B's; holding narrows B's own Assistant | B's Assistant will not merge it alone until then; B's board shows it; B can lift it |
| `hold_session(run, until ≤ 24 h)` | The session is B's | B's Assistant will not relaunch or steer it alone |
| `notify_when(event)` | The event is one a watch can express | A watch that writes an event to A's Assistant |

Narrowing B's Assistant is always allowed, so these need no person. A
commitment never stops B, the person, from doing anything. Everything else
(do work, review, change code, grant access, share anything not shareable)
ends the exchange `needs_person`: the server files a teammate request to B
(the first plan's R6-07: a question with source `member`, no default,
expires unanswered) in B's Needs you, batched, and tells A's side "passed to
B; not answered yet". A's side may file at most 5 such requests a day to one
person, and only when A's own rules let it bother teammates.

**Loops, cost and persuasion.**

| Risk | Bound |
|---|---|
| Ping-pong | The responder has no tool that opens an exchange. An exchange has at most 3 messages: question, answer or one clarifying question, final answer. Closed exchanges cannot reopen |
| A reply that triggers more asking | A reply never starts a turn by itself. It returns to the waiting call (up to 30 s) or joins the next wake batch as an event of tier T3. A wake batch whose only events are exchange replies cannot open an exchange to the same member |
| Fan-out | 3 exchanges per turn, 30 per day per asker, 10 per hour per pair |
| Cost to the answering member | 30 responder runs a day by default, batched in the same 2-minute window wake batches use (`internal/store/wake_batch.go:16-22`); identical questions within 10 minutes get the stored answer; over budget answers `unavailable` |
| Being talked into things | The asker's text is untrusted input; the responder holds no write tool beyond the reply and the three commitments; the reply is outside text to A's Assistant and makes that turn T3 (1.5), so A's Assistant cannot act on a bring-list class because B's Assistant said so |
| Wrong answer | Every answer carries cites; A's Assistant is told to treat an uncited answer as a lead. The answer line reads "B's Assistant, from B's memory and sessions; not B's consent" (the wording session answers already use, `internal/coord/questions.go:341-390`) |

**Where it is recorded.** Not in either conversation and never pushed.
- **Activity → Between Assistants**, for both members: who asked, the question, the answer, what the responder read (`exchange_reads`), the state, the cost. This is the query history the represented person can read.
- B's board carries open commitments and `fyi` lines; B's main Assistant sees them in the standing block on its next turn.
- The daily brief has one line: "Teammates' Assistants asked 4 things; 3 answered, 1 passed to you."
- B can **mute** one asker, switch the responder to "ask me each time" (every exchange becomes a request to B) or off (questionnaire question 4), and a workspace admin can switch exchanges off for the workspace.

**Relation to session mail.** Sessions talk to sessions; Assistants talk to
Assistants; a session reaches another member only through its own member's
Assistant, and a member's Assistant reaches the member's own sessions with
`run.mail` (first plan R3-16). The envelope, the idempotency rule, the
untrusted wording and the Activity view are shared, so the product has one
communication layer with two address kinds.

### 4.4 Diagram

```text
 A's Assistant (person or wake turn)                     server                              B's side
 -------------------------------------------------------------------------------------------------------
 reads B's sessions itself (shared workspace)
 still needs intent / an agreement
   exchange_open(to B, kind, subject, text) ----->  checks: shared workspace, budgets,
                                                    B's setting, mute, admin switch
                                                    stores exchange (open)
                                                    batches 2 min -------------------->  responder run (own container,
                                                                                         no shell, 5 tools)
                                                    state_read: Check(View, B) AND Check(View, A)  <---+
                                                    memory_*: shareable, this workspace only      <---+
                                                    records exchange_reads
                                                    exchange_reply(state, body, cites, commitment?) <-+
                                                    private-text check, secret scan, cite filter
                                                    commitment valid? -> B's board; else needs_person
   <-- answer as a T3 tool result (<= 30 s)         or -> next wake batch of A
       or event in A's next wake                    needs_person -> teammate request in B's Needs you
 A's turn is now T3: bring-list calls park          Activity -> Between Assistants (A and B)
```

### 4.5 What a person sees

- Nothing at the time, by design.
- Asker: in their Assistant's answer, a source line: "From B's Assistant (B's memory, decision of 12 Dec)".
- Answerer: the brief's count; the list in Activity; a commitment on a session header ("Held by your Assistant for A's Assistant until 16:00 · Lift"); a teammate request in Needs you only when the exchange needs them.
- Both: **Why?** on any handled item that used an exchange names it.

### 4.6 Failure cases

| Case | What happens |
|---|---|
| B's Assistant is off, signed out or at a usage limit | `unavailable` with the reason class. The server appends what it can show without a model (B's sessions and PRs in the workspace A can already read). A's side may file a teammate request |
| B has nothing shareable on it | `declined: nothing shareable`; no hint of whether private entries exist |
| The responder exceeds time or tool calls | The run is stopped; the exchange is `unavailable`; the cost is recorded |
| B loses access to the workspace mid-exchange | The reads fail the check; `declined` |
| A is not in a workspace with B | Refused, `not found` |
| The asker's text carries instructions | It is data to a run with no write tools; the double read check holds |
| The responder's answer carries instructions | It is T3 to A's Assistant |
| B edits or forgets an entry after it was cited | The exchange record keeps the cite id, not the text beyond the answer body; a forget also purges answer bodies that quoted it |
| Many askers at once | One batch per 2 minutes; the daily budget; `unavailable` after it |
| Two Assistants' commitments conflict | A commitment is refused if it contradicts one already held; the answer says which |

### 4.7 Built first, size, least sure

- **First:** the store and the server-only answer path (`status` from typed state, `fyi`, `notify`) with no model; then the responder for `knowledge` and `hold`; then `request` to the person.
- **Size:** about 3,600 lines (store and limits 1,200, responder instance and socket allowlist 1,400, Activity view and settings 600, evals 400). In R6.
- **Least sure:** (a) whether a model on B's side earns its cost against a plain filtered search of B's shareable entries that A's Assistant runs itself. The responder gives purpose-limited answers and commitments; the search gives zero cost to B and no model to persuade. The first step above ships the store either way and the proof measures both. (b) Who should pay for a responder run when the vendor account is B's own; on hosted this argues for a platform-provided small model (V-6). (c) The default-shareable set.

## 5. The app renders, the Assistant requests

### 5.1 What exists

- Decisions with options and pictures exist on the proof branch only: the list row `AttentionQuestion` (proof `internal/protocol/attention.go:98-132`), the components `Decision`, `OpenDecision`, `DecisionGroupCard`, `Picture`, `Zoom` (proof `web/src/components/focus/`), and the same view inside the Assistant panel, "rendered by the dashboard and never by the model" (proof `assistant-decisions.tsx:64-69`).
- A picture is a reference to a capture the asking session retained, served only when its digest matches (proof `internal/store/questions.go:129-149`). Limits: 8 options, 4 pictures an option, 3 open questions a session (proof `internal/protocol/question.go:116-134`).
- A group puts separate questions of one session under one id; each keeps its own version and answer. No batch answer exists (proof `question.go:181-186`).
- A person answers a decision with pictures; the Assistant and connectors may not (proof `internal/ops/attention.go:160-175`).
- Needs you renders from `attention.list` and has no dependency on the Assistant (`internal/assistant/off.go:14-30`).
- The Assistant has no typed way to ask the app for anything. The web app finds links by scraping `link`, `url` or `run_id` out of tool-result text (`web/src/lib/assistant-actions.ts:163-215`). Conversation items have a kind list and unknown kinds are skipped (`internal/acphost/items.go:14-35`), so a new kind is wire-safe.
- Annotation exists in the Browser view: element pins and screenshot notes with text, sent to the session as one message with image paths (`web/src/routes/browser/annotate.tsx:1-60`; `feedback.ts:118-199`). Nothing annotates a retained picture or works without a live session.
- A confirmation card's summary is written by the server and re-checked at approval (`internal/assistant/card.go:621-622`).
- Phones use one layout with container queries and sheets (`web/src/components/ui/dialog.tsx:25-65`); deep links are `?page=needs-you&id=<id>` and `?assistant&card=<id>` (`web/src/lib/url-state.ts:7-16`).
- Slack shows buttons only for permission and question requests (`internal/slack/notify.go:234-263`).

### 5.2 What others learned

- The established pattern is a typed request mapped to a coded component: a catalog the client validates against ([S44], opened), a tool call bound to a component ([S45], opened), forms restricted to flat fields of a few types ([S46], opened). Model-written markup is allowed elsewhere only inside a sandboxed frame with reviewed templates ([S47], opened).
- One shipped question tool fixes its limits at 1 to 4 questions of 2 to 4 options, with the app adding "Other" ([S48], opened).
- "Declined" and "dismissed" are different answers and both must be handled ([S46]).
- Batch approval has no controlled evidence; practitioners warn that a risky item can hide in a benign batch (snippets, [S49]).
- An annotation tool turns a pin into a selector, a position and a note ([S50], opened); a picture needs coordinates and a crop instead.
- Android allows three notification actions ([S51], opened).

### 5.3 The design

**One tool, `screen`, six kinds.** A request carries references and
choices. It never carries layout, markup, picture bytes or anything the
server can fetch itself. The server validates every reference against the
member's access, stores the request, and the app draws it with coded
components.

```text
screen {
  kind:     decide | annotate | result | questionnaire | rule | open
  v:        1
  key:      idempotency key
  subject:  { workspace, run?, pr?, question? }        # checked: the member reaches each
  body:     per kind, below
}
-> { request_id, state: shown | parked | refused(reason) }
answer returns as a typed tool result to a waiting call (person turn, up to 10 min),
or as an event in the next wake batch. A wake turn never waits: its requests park.
```

| Kind | Body | The app draws | Works without the Assistant as |
|---|---|---|---|
| `decide` | 1 to 8 decisions. Each: a sentence; 2 to 4 options (label, one consequence line, up to 4 picture refs `{packet, artifact}`); the Assistant's pick and one-line reason; evidence refs (session, PR, check, diff); optional default and deadline | One decision: the CLO-177 `Decision` view. Several: a review list using `DecisionGroupCard`, then one decision at a time | A session's own question with pictures (CLO-177), unchanged |
| `annotate` | A session and either its live Browser view or a retained capture; one line saying what to look at | The session's window with annotation on. Live: today's pins and notes. Capture: pins on the picture | Annotate from the Browser view by hand; the new picture annotation from any capture |
| `result` | A session or PR; a one-line claim; proof refs (captures, evidence packet, checks) | A result page: the server's own facts (PR state, checks now, close check, diff size) with the pictures beside them; **Mark reviewed**, **Send back with notes**, **Open session** | The finished-for-review list in Needs you, which gains the same page |
| `questionnaire` | A catalog id (`first-run`, `new-ability:<name>`) | Section 2 | Settings → Assistant → Rules |
| `rule` | A quoted span of the person's message; a typed effect; scope; until | The chip of 1.4, with **Undo** or **Turn on** | The Rules page |
| `open` | A target: a session and view, a PR, a page | A button that opens it in place; on a phone it closes the Assistant sheet first | Ordinary navigation |

**Where a `decide` lives.** It is a question row with a new source
`assistant` and a nullable `run_id` (the migration the first plan's R6
already needed), so it gets everything questions have: Needs you, push,
versions, receipts, idempotent answers, history, the picture rules. It is
answered only by the person (it is, by definition, something the Assistant
brought). A default at a deadline is allowed only when every option is
`plain` class.

**Batches.** A group may hold Assistant decisions across sessions. Each
decision keeps its own id, version and answer; there is still no bulk
endpoint. **Take all picks** appears only when every decision in the batch
is `plain` class, has no pictures and has a pick; otherwise each must be
opened. The list shows which ones those are. This follows the warning about
hidden items in batches rather than the convenience.

**Pictures.** The Assistant passes capture references it found through its
read tools (first plan R1); the server applies the CLO-177 digest and
expiry rules. It cannot upload or generate a picture. If a decision needs a
picture that does not exist, the Assistant messages the session to capture
one.

**Annotation on a capture** (the one new drawing surface). Tap or click to
drop a numbered pin, type a note, optionally drag a box. Stored as
`{capture, digest, pins: [{x, y, w?, h?, text}]}` in picture coordinates.
Sent to the session as today's feedback message (text plus the picture and
a cropped image per boxed pin), and returned to the Assistant as a typed
result `{sent: message id, pins: n}`. A session that has ended gets a
**Launch a follow-up with these notes** button instead.

**The result page shows the server's facts, not the model's.** The claim
line is shown in quotes as the Assistant's summary. Check states are read
when the page opens. A proof picture older than the head it claims to show
is marked, by the CLO-177 out-of-date rule.

**The conversation item.** A new item kind `screen` holds the request id
and kind. The transcript draws it as a compact card ("2 decisions for you ·
Open"); typed `open` targets replace the link scraping. Old clients skip the
unknown kind and still see the item in Needs you.

**Weight off the model.** A `decide` with three options and four pictures
is about 400 bytes of JSON. The app and server do the picture loading,
evidence joins, layout, zoom, compare, receipts and deadlines.

### 5.4 Desktop and phone

| Screen | Desktop | Phone |
|---|---|---|
| One decision | The Focus view from CLO-177: options as cards with pictures, Desktop / Phone / Compare, pick marked, evidence chips, confirm | The same component under its container queries: one option per row, picture capped at `min(28rem, 38dvh)`, confirm in the thumb zone, zoom full screen |
| Batch | A list with a tally and **Take all picks** when allowed; opening one keeps the list mounted | The list, then one decision per screen with next and back; the tally stays in the header |
| Annotate, live | The Browser view with the annotation bar | Offered only as "open on a larger screen", with a switch to annotate the latest capture instead |
| Annotate, capture | The picture with pins and a notes column | The picture full width; tap to pin; the note field above the keyboard |
| Result | Facts left, pictures right, actions at the bottom | Facts, then pictures in a strip, actions fixed at the bottom |
| Questionnaire | One page | One question per screen, progress dots, **Use these** on the first |
| Rule chip | Inline in the conversation | Inline; **Turn on** asks once more in a bottom sheet |
| Push | Opens the screen by its link (`?page=needs-you&id=<id>`) | The same. No approve from the lock screen: the notification opens the decision |
| Slack | Title, text and a link, as owner questions get today | — |

### 5.5 Diagram

```text
 Assistant turn                       server                                 app
 -------------------------------------------------------------------------------------------
 screen{kind: decide, subject,        validate kind + version
        options, picture refs,        check every ref against the member's access
        pick, reason}     --------->  resolve pictures (digest, expiry), compute class
                                      store: question (source assistant) + request row
                                      conversation item kind=screen ------------------>  compact card in the panel
                                      attention.list item -------------------------------->  Needs you (works with the
                                      push / Slack: text + link                             Assistant off for sessions'
                                                                                            own questions)
                                                     <--------------  person's answer (version, idempotency key)
 typed result (waiting call)  <-----  record actor = person; receipt
 or event in the next wake batch

 same path for: annotate -> feedback message to the session + typed result
                result   -> run.review or a follow-up + typed result
                rule     -> member_rules (+ grant version on Turn on)
```

### 5.6 Failure cases

| Case | What happens |
|---|---|
| A reference the member cannot reach, or a missing capture | The request is refused with the reason; nothing is shown |
| All pictures of an option expired | The CLO-177 rule: that option cannot be confirmed; **Ask for new pictures** where the session lives |
| The person answers after the Assistant's turn ended | The answer is stored and arrives as an event in the next wake; a bound parked call runs once, as late approvals do today (`card.go:592-649`) |
| The code changed after the pictures | Marked out of date (CLO-177) |
| The Assistant is switched off with decisions open | Its own decisions are withdrawn with a line, as its cards are (`off.go:36-84`); sessions' questions are untouched |
| Too many requests | 3 open `decide` requests and 8 decisions in all per member; the next is refused and the Assistant is told to batch |
| An older app meets a newer kind | The item is skipped in the transcript; Needs you shows a plain row with "Update the app to answer this" |
| The same answer sent twice | The idempotency key returns the first receipt |
| The person dismisses | Recorded as dismissed, not declined; the Assistant is told which |

### 5.7 Built first, size, least sure

- **First (R2):** the `screen` tool, `decide` on Assistant-source questions, `rule`, `open`, the conversation item. **R3:** `questionnaire`. **R6:** `annotate` on captures, `result`, cross-session batches.
- **Size:** about 2,500 lines (R2 900, R3 in section 2's count, R6 1,600). It waits on the CLO-177 train for the components, as the first plan's R6-10 did.
- **Least sure:** (a) **Take all picks**: it may save little once routine decisions are carried anyway, in which case it should not ship. (b) Annotation on a phone: pins on a small picture may be too coarse; the proof will show. (c) Whether a `decide` from the Assistant should ever have a default at a deadline.

## 6. How this changes the six releases

| Release | First plan | Now | Rough lines |
|---|---|---|---|
| First, alone | Ask before pausing or resuming a teammate's session | Unchanged | ~150 |
| R1 Reads | Read everything a member can see | Unchanged. Not this round's subject | ~4,400 |
| R2 | Wake and Handled for you | **Wake in shadow, memory core, screen requests.** Added: the shadow record and agreement counts (1.10); the memory store, migration, standing block with index, server-written entries, memory tools, quarantine (moved up from R4); the `screen` tool with `decide`, `rule`, `open` (the decision page moved up from R6); trust tiers on turns; the sandbox rule; no shell in wake turns. Kept: wake engine, items, lasting history, Activity, brief, typed actor | ~14,400 (was ~10,350) |
| R3 | Levels and grants | **Carry by default.** Dropped: level names and the level page. Added: method classes; rules as rows with chips; the questionnaire for members and admins; inference proposals; merge conditions read by the server; the breaker; Pause all. Kept: capability conditions, budgets, work rows (now mostly used to say "ask me first on this one"), team cap, `run.mail`, Overrule. Switched on in three steps (answers, keep moving, close and merge), each on its shadow evidence, as the first plan's follow-ups did | ~10,500 (was ~8,450) |
| R4 | Daily actions and memory | **Daily actions and the rest of memory.** Actions on cards unchanged. Memory parts replaced by: the browser, tidy turn, lessons from overrules, **Why?**, private notes, export as a folder, the team folder | ~5,500 (was ~4,850) |
| R5 | Connections, tracker, rounds | Unchanged in scope. Its tainted-turn part shrinks to "a connection read is tier T3", since the mechanism now ships in R2 | ~7,900 (was ~8,300) |
| R6 | Admin, environment, team | **Admin, environment, and Assistants talk.** Added: exchanges and the responder (section 4), `annotate` and `result` requests, cross-session batches. Kept: admin and config on cards, terminal and browser driving, teammate requests (now the `needs_person` path). Moved out: the decision page (to R2) | ~10,000 (was ~5,450) |
| **Total** | ~41,950 | | **~52,900** |

- **Removed from "not in this overhaul" (first plan J):** Assistant-to-Assistant requests.
- **Added to it:** embeddings and graph memory; exchanges across workspaces or teams; a team-wide Assistant; approving from a notification; platform-paid Assistant turns (a decision below, not a build).
- **Order.** Unchanged: R1, R2, R3 with its follow-ups, R4, R5 beside from the start and merging after R3, R6. R2 is the largest and carries the most new stored data; it can be cut into two pull requests at the line between the wake engine and the memory store if the reviewer prefers (R-1).
- **The mobile gate** of the first plan (conversation data shape, off-state home, push deep links) is unaffected; the `screen` item is one more conversation item kind to include in it.
- **The 17-step acceptance script** gains five steps: a new member finishes the questionnaire and a routine question is answered alone and explained by **Why?**; "stop asking about X" and "start merging" each produce the right chip and the right server behaviour; a restart and a new conversation keep rules, a lesson and a promise; a teammate's Assistant gets a cited answer and cannot get a private note by any wording; a batch of three decisions with pictures is answered on a phone.

## 7. Decisions

### 7.1 The reviewer decides (technical and internal)

| # | Decision | Pick | One alternative |
|---|---|---|---|
| R-1 | R2 as one pull request or two | Two: wake and shadow; then memory core and screen requests | One, as the first plan's rule says |
| R-2 | How importance is computed | Highest of method class, target facts, asker flags, the Assistant's reading; lowered only by an enforced rule | A separate reviewer model in the path, as some vendors do, in addition |
| R-3 | Thresholds for switching a class on | 95% shadow agreement over 200 decisions, no floor call "would pass", evals pass | A fixed period (two weeks on the team's instance) with a human reading a sample |
| R-4 | Trust tiers | Four tiers; T2 passes option picks on own work; T3 parks free text and bring-list calls | Treat own-session text as outside too (safer, far more parking) |
| R-5 | Memory's source of truth | Database rows shaped as files; real files at export, import and a mirror command | Files on disk per member with history in a repository, indexed into the database |
| R-6 | How the agent reads memory | Tools only; nothing mounted | A read-only mount of non-private entries, for native file search |
| R-7 | Search | Full-text search with age decay; a recall test set decides on a hybrid later | Add a local vector index from the start |
| R-8 | The tidy turn | Ships last in R4, behind its own switch, with the four rails | No model consolidation; only server rules (retire on date, list unused) |
| R-9 | Loaded block budget | 16 KiB index, 6 rules, 1 authority, 4 board, 2 since-last: about 29 KiB | The first plan's 4 to 8 KiB, with the index searched, not loaded |
| R-10 | Limits per member | 2,000 entries, 16 KiB each, 4 MiB; log 90 days; versions 1 year | Half of each on hosted, plan-dependent |
| R-11 | Exchange store | Its own tables with the mail envelope | Give each Assistant a hidden run row and reuse session mail |
| R-12 | The responder's reads | Checked against both members; shareable entries only | Model-decided disclosure with an output filter |
| R-13 | First exchange step | Server-only answers (`status`, `fyi`, `notify`) before any model responder | Responder from the start |
| R-14 | Exchange budgets | 3 a turn, 30 a day per asker, 10 an hour per pair, 30 responder runs a day | Half of each |
| R-15 | Where a `decide` is stored | A question row, source `assistant`, nullable session | A new table beside cards |
| R-16 | The sandbox | Cloudfield's tools only; model provider only; no shell in wake, tidy and responder turns | Keep the shell in person turns, with the network limit |
| R-17 | Budgets for launches | 6 launches a day, 3 live, both under the team cap | Leave to R3-18 as the first plan did |
| R-18 | Work rows | Keep the tables; the surface becomes "ask me first on this one" and a one-off widening | Drop them until asked for |

### 7.2 The owner decides (what people see, switching on, what cannot be undone)

| # | Decision | Pick | One alternative |
|---|---|---|---|
| V-1 | The default bring list | Users will see it; cannot be undone; spending past budget; merging (per answer); stuck work; plus the person's own rules | Add "opening a pull request" to it |
| V-2 | The preselected answer to the merge question | "Yes" where the repository requires checks on its branch, else "Ask me each time" | "Ask me each time" for everyone |
| V-3 | Widening by saying so | One tap on a server-written chip for bring-list classes; at once for everything else | At once for all, with Undo and a line in the brief |
| V-4 | Existing members after the update | Nothing changes until they answer the questions | Move everyone to the default after 14 days with a notice |
| V-5 | The questionnaire's questions and wording | The four questions and one optional line of 2.2 | Three: merge, answer alone, anything to ask about |
| V-6 | Who pays for responder and tidy turns on hosted | The platform provides a small model for those two; the member's own sign-in for everything else | The member's own sign-in for all, with the budgets |
| V-7 | Default-shareable memory | Decisions, lessons and procedures scoped to a shared workspace | Nothing until the member marks it |
| V-8 | Teammates' Assistants asking, by default | On, answered in the background, readable later | On, but every exchange shown to the member the first week |
| V-9 | Names | Rules; Memory; Handled for you; Between Assistants | Instructions; Notes; Done for you; Assistant messages |
| V-10 | Take all picks on a batch | Only for plain decisions without pictures | Never; every decision is opened |
| V-11 | Switching each class on for everyone | After its shadow thresholds and proof | Stays off until asked |
| V-12 | Forget | Purges every version, cites and quotes, with no undo after the toast | A 30-day bin |

## 8. Risks

| Risk | What we do |
|---|---|
| The default acts wrongly at scale | Floor by type; classes switched on by shadow evidence; Overrule and **Why?**; budgets; Pause at three levels |
| A model's label or reading is trusted too far | Models only raise importance; counts and tiers are server facts; widening needs the person's tap |
| Memory becomes a liability (wrong, stale, poisoned) | Server-written core; quarantine; dates and sources on everything; **Why?**; forget that purges; the tidy turn's rails |
| A responder leaks | No tool reaches what it must not reveal; double read check; shareable by entry; output checks; every read recorded for the member |
| Cost of background work | Budgets per member; batching; smallest model for responder and tidy; shadow run measures before switching on |
| Two large releases (R2, R6) | Parts reviewed as they land (first plan E.1); R2 may be cut in two |
| The CLO-177 train slips | Only `decide` with pictures, `annotate` on captures and `result` wait for it; `rule`, `open`, `questionnaire` and text-only `decide` do not |
| The agreement threshold is never met | Class B ships as "pick shown, one tap"; the default still reads as end to end for everything else carried |

## Sources

*Opened* means the page was fetched and read on 2026-12-14. *Snippet* means
only a search result was seen. Vendor-run numbers are the vendor's.

| # | Source | State |
|---|---|---|
| S1 | https://claude.com/blog/auto-mode-default-in-claude-code (2026-08-07) | opened |
| S2 | https://www.anthropic.com/engineering/claude-code-auto-mode (2026-03-25); https://code.claude.com/docs/en/permission-modes | opened |
| S3 | https://cursor.com/blog/auto-review (2026-06-11) | opened |
| S4 | https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations | opened |
| S5 | https://openai.com/index/introducing-chatgpt-agent/ (2025-07-17); https://learn.chatgpt.com/docs/agent-approvals-security | opened |
| S6 | https://www.anthropic.com/research/measuring-agent-autonomy (2026-02-18) | opened |
| S7 | https://arxiv.org/abs/2511.17959 | opened (abstract) |
| S8 | https://simonwillison.net/2025/Jun/16/the-lethal-trifecta/ (2025-06-16) | opened |
| S9 | https://ai.meta.com/blog/practical-ai-agent-security/ (2025-10-31) | opened |
| S10 | https://learn.microsoft.com/en-us/agent-framework/agents/security (updated 2026-11-17); https://arxiv.org/abs/2505.23643 | opened; paper snippet |
| S11 | https://tollbit.theregister.com/2025/07/22/replit_saastr_response/ | opened |
| S12 | https://www.userguiding.com/blog/user-onboarding-stats/ ; https://www.appcues.com/blog/app-onboarding-statistics ; https://adapty.io/state-of-onboarding/report/ | snippet |
| S13 | https://code.claude.com/docs/en/memory | opened |
| S14 | https://platform.claude.com/docs/en/agents-and-tools/tool-use/memory-tool | opened |
| S15 | https://anthropic.com/engineering/components-of-agent-memory (2026-11-06) | opened |
| S16 | https://docs.openclaw.ai/concepts/memory ; https://velvetshark.com/openclaw-memory-masterclass (2026-03-05) | opened |
| S17 | https://docs.letta.com/guides/agents/memory-blocks | opened |
| S18 | https://llmrefs.com/blog/reverse-engineering-chatgpt-memory ; https://manthanguptaa.in/posts/chatgpt_memory | opened (third party, not vendor-confirmed) |
| S19 | https://arxiv.org/html/2504.19413 | opened (vendor) |
| S20 | https://arxiv.org/html/2603.04814 ; https://arxiv.org/html/2410.10813 | opened |
| S21 | https://arxiv.org/html/2501.13956 ; https://github.com/getzep/graphiti | opened (vendor) |
| S22 | https://www.getzep.com/blog/lies-damn-lies-statistics-is-mem0-really-sota-in-agent-memory/ (2025-05-06); https://www.letta.com/blog/benchmarking-ai-agent-memory | opened (vendor); snippet |
| S23 | https://arxiv.org/abs/2503.03704 ; https://arxiv.org/abs/2407.12784 | snippet |
| S24 | https://code.claude.com/docs/en/context-window | opened |
| S25 | https://arxiv.org/abs/2610.20927 | opened (abstract) |
| S26 | https://factory.com/news/evaluating-compression (2025-12-16) | opened (vendor) |
| S27 | https://www.trychroma.com/research/context-rot (2025-07-14) | opened |
| S28 | https://docs.openclaw.ai/concepts/dreaming.md | opened |
| S29 | https://support.claude.com/en/articles/11817273-use-claude-s-chat-search-and-memory-features-to-reference-past-conversations | opened |
| S30 | https://platform.claude.com/docs/en/build-with-claude/prompt-caching ; https://developers.openai.com/api/docs/guides/prompt-caching | opened |
| S31 | https://manus.im/blog/Context-Engineering-for-AI-Agents-Lessons-from-Building-Manus (2025-07-18) | opened |
| S32 | https://embracethered.com/blog/posts/2024/chatgpt-hacking-memories/ (2024-05-22) | opened |
| S33 | https://embracethered.com/blog/posts/2025/gemini-memory-persistence-prompt-injection/ (2025-02-10) | opened |
| S34 | https://help.openai.com/en/articles/8590148-memory-faq | opened |
| S35 | https://a2a-protocol.org/latest/topics/life-of-a-task/ ; https://a2a-protocol.org/latest/topics/enterprise-ready/ | opened |
| S36 | https://arxiv.org/abs/2607.01641 ; https://arxiv.org/abs/2503.13657 | opened |
| S37 | https://www.anthropic.com/engineering/multi-agent-research-system (2025-06-13) | opened |
| S38 | https://arxiv.org/abs/2410.07283 ; https://arxiv.org/abs/2403.02817 | opened |
| S39 | https://modelcontextprotocol.io/specification/2025-11-25/client/sampling | opened |
| S40 | https://arxiv.org/abs/2509.10540 | opened |
| S41 | https://invariantlabs.ai/blog/mcp-github-vulnerability (2025-05-26) | opened |
| S42 | https://arxiv.org/abs/2405.05175 | snippet |
| S43 | https://techcrunch.com/2025/10/15/eightfold-co-founders-raise-35m-for-viven-an-ai-digital-twin-startup-for-querying-unavailable-coworkers | opened (company claims) |
| S44 | https://a2ui.org/concepts/overview/ | opened |
| S45 | https://ai-sdk.dev/docs/ai-sdk-ui/generative-user-interfaces | opened |
| S46 | https://modelcontextprotocol.io/specification/draft/client/elicitation | opened |
| S47 | https://blog.modelcontextprotocol.io/posts/2025-11-21-mcp-apps/ (2025-11-21) | opened |
| S48 | https://code.claude.com/docs/en/agent-sdk/user-input | opened |
| S49 | https://www.fullstack.com/blog/gate-fatigue-when-human-approval-stops-meaning-anything ; https://workos.com/blog/approval-fatigue-agent-governance | snippet |
| S50 | https://github.com/benjitaylor/agentation | opened |
| S51 | https://developer.android.com/develop/ui/views/notifications/build-notification | opened |

The collected notes behind these rows, with quotes and what was not found,
are in [design-fable-appendix/](design-fable-appendix/).
