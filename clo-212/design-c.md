# Release C design: Carry

Status: a design for review. Nothing here is built. It details releases C1
("Carry: answers", switch-on step 1) fully and C2 ("Carry: keep moving, close,
merge", steps 2 to 4) to the level of parts, interfaces and sizes, from the
Assistant overhaul plan (`clo-212/plan-v2.md` on branch
`reports/clo-212-plan-v2` at `848b27f7d`, below "the plan"). Where this design
and the plan differ, the difference is listed in
[section 9](#9-where-this-design-differs-from-the-plan).

Facts about today's code are from `main` at `2fdecb1e1` and cite `file:line`.
Facts about the CLO-177 decision questions are from branch
`cloudfield/clo-177-train` and say "train". Facts about release W are from
`clo-212/design-w.md` on `reports/clo-212-design-w` at `fbc165048`; about
release M from `clo-212/design-m.md` and `clo-212/design-m/` on
`reports/clo-212-design-m` at `00ab42703`; about the confinement spike from
`clo-212/spikes/d.md` on `reports/clo-212-spikes` at `e83e2e7f9` ("spike d").
Sizes are lines with tests and guides, and are estimates. "To measure" marks
a starting value a named proof confirms or changes. Names of members,
workspaces and hosts in examples are made up.

The words of the plan apply (Assistant, session, session tree, Needs you,
card, grant, wake turn, shadow, carry, floor, bring list, rule, context level,
part, release). New here:

- *Carried*: a session tree the Assistant may act on alone for its member. One
  server mark per tree, set at launch.
- *Confined*: a carried session whose sandbox started with no forge sign-in in
  its view and no route to the forge; it pushes its own branch to a Cloudfield
  git endpoint and the server forwards it.
- *Mode*: what a carried session's sandbox is: `confined`, `fallback` (carried,
  not confined: only the option the asking session named as its default passes
  alone, on a `plain` question) or `off`.
- *Class*: `plain`, `irreversible`, `outward`, `spend`, `teammate` or
  `authority`, set by the server for every state-changing method, question and
  tool permission. The highest wins and nothing lowers it.
- *Hold*: the short time a push for a question is kept back while a wake may
  answer it. The Needs you item exists from the first moment.
- *Gate walk*: one named test per gate that drives every outcome of the gate
  and asserts that each outcome that waits on a person created one push and
  one Needs you item.

## Contents

| File | Holds |
|---|---|
| this file | The releases, every part with its size and needs, the rulings across parts, the no-stall rule and its tests, the build order, what is built before W and M merge, the proof, decisions |
| [design-c/g1.md](design-c/g1.md) | C-01 the confinement of a carried session, in seven sub-parts |
| [design-c/g2.md](design-c/g2.md) | C-04 method classes, C-02 question and permission classes, C-03 one floor for every answering client, C-09 sessions another member controls |
| [design-c/g3.md](design-c/g3.md) | C-05 levels, C-06 the two answer conditions and the condition slot, C-10 widening rules and stuck work, C-14 the workspace cap and Pause |
| [design-c/g4.md](design-c/g4.md) | C-07 the held push and Overrule, C-08 carried sets and the work strip, C-11 inference |
| [design-c/g5.md](design-c/g5.md) | C-12 the setup screen, C-13 How I work, C-15 evals and the step-1 proof, C-16 the switch; the wording table and the list of screens |
| [design-c/g6.md](design-c/g6.md) | Release C2: C-17 to C-25, and the list of what C1 leaves for C2 |
| [design-c/review.md](design-c/review.md) | The requirements and named tests that came from the review round |

The part files cite the lead's rulings by the numbers they had while the
sections were written: "ruling 1" is ruling 1 of [section 3](#3-rulings-across-parts);
"2.1" is D-3 of [section 8](#8-decisions); "2.2" is ruling 5; "2.3" is ruling 8;
"2.4" is the cuts of [section 2](#2-the-parts); "2.5" is [section 1](#1-the-releases);
"2.6" is [section 7](#7-what-c-needs-from-w-m-the-seams-and-clo-177).

Each part has the same headings: the rule the part adds, today's code, the
design, server checks, outcomes and waiting, tests (written first), needs,
files, what can start early, size, decisions, wording.

## 1. The releases

**A person can**, when step 1 is switched on: answer a short setup screen
once, then have routine questions and one-time tool permissions on their own
sessions answered for them; see each in Handled for you with its reason;
overrule any; and carry, stop carrying, or take back any one session.

C1 is built as two release pull requests. Each merges switched off.

| Release | Holds | Waits for | Lines | Switch (default off) |
|---|---|---|---|---|
| **C1a Confinement** | C-01 (a to g) | nothing: it needs none of W, M, the seams or CLO-177, and with no carried mark set it changes no session | about 5,100 | none of its own: it acts only on a carried session, and no session is carried while `assistant-carry-answers` is off |
| **C1b Answers** | C-02 to C-16 | W1, W2, M1, the seams, CLO-177 (per part, section 2) | about 18,100 | `assistant-carry-answers` |
| **C2** | C-17 to C-25 | C1 merged and step 1 on; W2 and M2 | about 7,700 | `assistant-carry-moving`, `assistant-carry-close`, `assistant-carry-merge` |

Why the cut is here: C-01 is the first thing to prove (plan C.3, K.1 item 12),
its files are its own, and it can be reviewed and merged while W and M land.
C1b needs nothing of M2 (M design, section 6).

## 2. The parts

| Part | Adds | Release | Lines | Plan | Needs | Risk |
|---|---|---|---|---|---|---|
| C-01a | Carried network mode: always on the egress path, the forge's hosts off its list, a reserved git host | C1a | 480 | | | high |
| C-01b | The home view without a forge sign-in, cleared variables, `origin` at the endpoint; a cache shared only among confined sessions | C1a | 700 | | | high |
| C-01c | The git endpoint: fetch passes; a push is received server-side, accepted for one branch, fast-forward, and forwarded | C1a | 1,250 | | C-01a | high |
| C-01d | Server-side forge writes: forward, open a pull request, read it, a person's merge; `cloudfield-internal pr create`, `view`, `merge` for the session | C1a | 860 | | C-01g | high |
| C-01e | Mode, the lift (**Let this one merge**), and the requests a carried session raises to its person | C1a | 880 | | | high |
| C-01f | The repository's workflow permission and the per-repository fallback | C1a | 320 | | | high |
| C-01g | The fake forge `internal/forgetest`, integration tests, the step-1 confinement proof steps | C1a | 590 | | first | high |
| **C-01** | | | **5,080** | 1,500 (spike d: 2,600) | spike d | |
| C-02 | The server sets a question's and a permission request's class and person-only mark | C1b | 1,260 | 900 | CLO-177, W-03 (W2) | high |
| C-03 | One floor for every client that answers for a person | C1b | 750 | 250 | C-02 | high |
| C-04 | Method classes; the `class` gate; the same check when a parked card runs | C1b | 890 | 600 | S1, S3 | high |
| C-05 | Levels as presets; the member default applied per workspace | C1b | 1,060 | 600 | S2, W1 | high |
| C-06 | Conditions: answer a question, allow or deny a permission once; dry run; the condition slot C2 fills | C1b | 1,900 | 1,400 | C-01, C-02, C-04, W-12, W-13, W-04 (W1), W-03 (W2), M-07 (M1) | high |
| C-07 | The held push; Overrule | C1b | 2,130 | 650 | W-10 (W1); W-13, W-14, W-03 (W2) | high |
| C-08 | Carried sets per session tree; the work strip | C1b | 1,420 | 1,500 | C-05, S5 | high |
| C-09 | Nothing alone on a session another member controls | C1b | 320 | 150 | C-04, W | high |
| C-10 | Widening rules; refusals and stuck work come to the person | C1b | 1,220 | 500 | M-07 (M1), S3, W-09, W-10 | high |
| C-11 | Inference | C1b | 1,300 | 600 | W-13 (W2), M-11a, M-07 (M1) | high |
| C-12 | The setup screen and record; the card for existing members | C1b | 2,200 | 1,200 | M-07 (M1), S5, C-05 | high |
| C-13 | Settings → Assistant → How I work; the workspace's Assistants section | C1b | 1,350 | 900 | C-05, C-14, C-01f, S7 | normal |
| C-14 | The workspace cap and Pause; server Pause; the team's bound on limits | C1b | 1,000 | 350 | C-05, W-10 | high |
| C-15 | Evals and the step-1 proof; the measured cost; the no-stall list | C1b | 1,150 | 500 | all | normal |
| C-16 | `assistant-carry-answers` | C1b | 160 | 100 | W-18, M-14 | high |
| **C1** | | | **about 23,200** | 11,700 | | |
| C-17 to C-25, C-22b | [design-c/g6.md](design-c/g6.md) | C2 | about 7,700 | 6,600 | C1 | |

The sizes are after one pass in which every group listed and applied what
could be cut without losing a rule or a test (each file has the list under
"Cut without losing a rule or a test"). What remains above the plan is, per
part, in that part's Size line; the largest causes are the gate walks, the
host-side forge calls spike d found necessary, the tool-permission classes,
and the phone layouts. The sizes include the requirements added before the
build ([section 10](#10-review-record)), each part's share in its Size line.

## 3. Rulings across parts

Where a part section and this section differ, this section stands.

1. **One name for each shared thing.**

   | Thing | Name | Owner |
   |---|---|---|
   | Classes, the floor | package `internal/class`: `OfQuestion`, `QuestionClass`, `PermissionClass`, `Alone`, `Answerable`, `Floor` (the function; the kind constant is `KindFloor`); `methods.ClassOf` | C-04, C-02, C-03 |
   | The carried mark | table `carried_trees`, one row per session tree | C-08 |
   | Carried and confined state | `carry.StateOf(ctx, run) (carry.State, error)`; `State{Carried, AskFirst, TakenOver bool; Mode; Reason; Liftable, Lifted bool}`; an error is mode `off` | C-08 (`state.go`), C-01e (`mode.go`) |
   | The lift | member methods `carry.lift`, `carry.lift.undo`; the tree's owner only | C-01e; C-08 places the button |
   | "Could this pass alone" | `grant.CouldPass(ctx, member, item, grant.Assume{Carried})` | C-06 |
   | Releasing a held push | `carry.ReleaseHeld` | C-07 |
   | Writing a level | `store.ApplyLevelTx`, `store.LevelChange`, `store.AnswerStepTx`, with the field names of C-05 | C-05 |
   | A pass without a card | a row in W-13's `assistant_picks` with door `pass`, written in every door | C-06 |
   | Reason codes and their words | `reason.Reason` in `internal/carry/reason`, one blank-line group per part | C-06 |
   | The endpoint's refusals | table `carry_refusals`, member event `carry_refused` | C-01c; C-10 applies the three-in-a-row rule |
   | Host-side forge calls | package `internal/forgewrite` | C-01d; C-19 and C-20 add files |
   | The fake forge | package `internal/forgetest` | C-01g |
   | Step options | `assistant-carry-answers`; C2: `assistant-carry-moving`, `assistant-carry-close`, `assistant-carry-merge` | C-16, C-25 |

   Package `internal/carry` is shared; each part owns the files its section
   lists and no two parts edit one file.

2. **Gate order.** W ruling 6 stands, with C's `class` gate after `params`:
   `method` → `access`, `turn`, `params` → `class` (C-04) → `level` (W-17) →
   `door` (W-12) → `rules` (M-07) → `pass` → `card`. The conditions of C-06 run
   inside the grant decision that `door` and `pass` call. A widening rule
   (C-10) is a step inside that decision, after the narrowing match, so a
   narrowing always wins and a wake is decided by the same code as a
   conversation turn. Before an approved or parked card runs, the
   `class-unchanged` check re-reads the class and the controller.

3. **Order of the checks inside the pass decision** (C-06): the option is on →
   the member has a level and is not paused, capped or held → the item is the
   member's own and no other member controls the session (C-09) → class of the
   question or permission request (C-02) → the floor (C-03) → carried state and
   mode (C-08, C-01e) → `class.Alone` (the fallback applies here) → narrowing
   rules (M-07) → the level's capabilities → widening (C-10) → context level
   (W-17) → budget (W-04). The first refusal ends the walk with its typed code.
   The dry run for the shadow record runs the same function.

4. **When a session is confined.** Only when its sandbox starts. A session
   marked while running is `fallback` until its next start. A lift never opens
   a running sandbox: it lifts the merge floor for the tree, and the server
   merges.

5. **A repository's workflow permission** (C-01f): a default that can write, a
   workflow that asks for a write permission, or a workflow file that does not
   parse gives `fallback`. A default the forge does not tell this server, with
   a clean scan of the workflow files, gives `confined`. A workspace admin may
   state the repository's setting, which stands over an unread default in
   either direction. The stricter rule is one constant.

6. **A session on a host machine** is not confined in C1 and runs in
   `fallback`. The sentence a person reads where they choose the machine, and
   on the work strip, is in C-01's Wording.

7. **C1 needs nothing of M2.** A C-11 proposal is an M-11a `screen` item. A
   stuck item is a `carry_stuck` row drawn on W-14's Needs you row. The
   decision a member gets when a later step is switched on (plan G.4) is built
   in C2 with C-22, where it first arises; C1 leaves the slot (the steps a
   level save accepts, `AnswerStepTx`, the step registry).

8. **A later step never widens silently, and never waits unseen.** Plan G.4
   stands: one decision; no answer keeps "ask me first". Added here: that
   decision is pushed once, the first time work waits on the ability, is
   answerable in one tap from the phone, and shows what waited and for how
   long. Step 1 never needs it: the setup screen exists only while
   `assistant-carry-answers` is on.

9. **A member's limits.** C-14 provides the team's bound (`TeamBudgetBound`);
   in C-13 a member may lower each limit freely and raise it up to that bound.
   Where the two sections differ on this, this line stands.

10. **The Assistant is optional.** A member with no level record has no
    carried mark, no hold, no setup screen and no stuck item, and every push
    leaves at the moment it does on `main`. Held by
    `TestMemberWithoutALevelIsAsOnMain` (C-05),
    `TestMemberWithoutTheAssistantIsPushedAsOnMain` (C-07) and the setup
    section's test that such a member sees no screen, no card and no change.

11. **Tool list.** C adds 0 bytes net: the `bring` field on the answer tool
    (C-02) and, in C2, the `refer` field on the message tool (C-17) are paid
    for by shortening the same tools' descriptions. Both byte counts are to
    measure in the build; the tool-list size test holds the total.

12. **Migrations.** Each part carries a provisional migration; each release
    pull request squashes its own into its last commit, written against
    `len(migrations)` and numbered at the final rebase (plan H.1).

13. **C's guide** is `docs/assistant-carry.md`, linked from `docs/README.md`
    under the Assistant task. `docs/assistant.md` gets the rewrites the plan
    names ("Grants and Pause", "Auto-approval"). `docs/security.md` gets the
    section "Carried sessions".

14. **What C1 leaves for C2.** [g6.md](design-c/g6.md) ends with the list of
    every slot C2 needs and where C1 provides it. A row marked not provided is
    added by the C2 part that needs it, in its own file or column, except
    three that are call sites inside C1's code and are therefore built in C1:
    the launching grant version read in the pass decision (C-06), the
    `Recheck` step of the condition slot with the facts a card showed (C-06,
    C-04's card check), and the `NoteStepWait` call where a withheld step
    first holds work (C-06).

## 4. Nothing waits unseen

The rule every part is held to:

- The default path keeps work moving. The defaults are designed for a person
  who never opens settings: setup shown once applies **Carry it end to end**
  whatever the person taps; closing the panel applies the default.
- Anything that waits on a person is pushed at once, is answerable in one tap
  from the phone, and shows what waited and for how long.
- A refusal a session receives says what it can do next.
- A failing Assistant hides nothing: a failed or unclaimed wake releases the
  held push with the real error.

Each gate has one gate walk. C-15 keeps the list as the release's acceptance
table and runs it in the proof.

| Gate | Part | Gate walk |
|---|---|---|
| Confinement at sandbox start | C-01a | `TestConfinementGateWalk` |
| Carried and confined state (the mode) | C-01e | `TestCarryModeGateWalk` |
| The git endpoint's refusals and the session's requests | C-01c, C-01e | `TestEndpointReceiveGateWalk` (C-01c); `TestRequestGateWalk`, `TestLiftGateWalk`, `TestCarriedMailGateWalk` (C-01e), in [g1.md](design-c/g1.md) |
| The repository's workflow permission | C-01f | `TestRepoFallbackGateWalk` |
| The class gate | C-04 | `TestClassGateWalk` |
| A card that runs later | C-04 | `TestCardRunClassCheckWalk` |
| Classing at ask time | C-02 | `TestClassedQuestionsPushAtOnce` |
| The floor, every answer path | C-03 | `TestFloorGateWalk` |
| A change of controller | C-09 | `TestControllerChangeRebuildWalk` |
| The pass gate and the budget | C-06 | `TestPassGateWalkPushesEveryWait` |
| Widening | C-10 | `TestWideningGateWalkPushesEveryWait` |
| The breaker; stuck work | C-10 | `TestBreakerItemNamesEachTryWithItsCode`, `TestStuckWorkComesToThePersonWithAPush` |
| Cap and Pause | C-14 | `TestCapAndPauseGateWalkPushesEveryWait` |
| The held push | C-07 | `TestGateWalkHeldPush` |
| The setup save | C-12 | named in [g5.md](design-c/g5.md), C-12 Tests |
| C2's gates | C-17 to C-22 | named per part in [g6.md](design-c/g6.md) |

The hold in numbers (C-07, to measure): a held push waits at most 5 minutes
for a wake to start and at most 15 minutes in all, never past half the
question's remaining time. A question the server classes person-only or
bring-list is never held. A restart releases every hold, and the push goes
out.

## 5. Order and builders

**Built before W and M merge** (on `main` today, new files, against the fakes
each part names):

| Lane | Parts | Fakes |
|---|---|---|
| C1a-A network and endpoint | C-01g first, then C-01a, C-01c | `carrytest.Marks`, `carrytest.Sink` |
| C1a-B sandbox view | C-01b | the same |
| C1a-C forge writes | C-01d, C-01f | `internal/forgetest` |
| C1a-D mode and requests | C-01e | the same |
| C1b-A class leaf | all of `internal/class` (C-04 type and classifiers, C-02 functions, C-03 `Floor`, C-09 fact) | a fake method list, a fake carry read |
| C1b-B grant store | C-05 and C-14 store, methods, CLI | none |
| C1b-C carry scaffolding | `internal/carry` codes, facts, `Judge`, dry-run adapters, widening match, stuck rules (C-06, C-10) | fakes of C-01, C-02, C-03, C-04, C-08, an in-memory recorder |
| C1b-D carried sets | C-08 table, launch mark, methods, strip; C-07 hold store and push-path change with `TestGateWalkHeldPush`; C-11 tables and reads | a fake consumer, a fake `CouldPass` |
| C1b-E setup | C-12 and C-13 store, form, handlers and client; C-16's field | fakes of `ApplyLevelTx` and M-07's rule writer; route stubs |

**After W1 and the seams merge:** C-04's gate and card check, C-05's recorder
call, C-06's door slot and handlers, C-10's stuck producers and breaker codes,
C-14's wake edits, C-07's hook calls, C-09's rebuild.
**After M1:** C-10's **Turn on**, C-11's proposal and rule write, C-12's
wiring. **After CLO-177 and W2:** C-02's store and wiring, C-03's paths,
C-07's Overrule, C-15's evals and proof.

Then, per release pull request: the whole-release pass, the security-minded
pass, the proof on a private instance, CI on the final head.

**Reviews** (plan H.1): each part on its commit range by one fresh Opus
reviewer; every part marked high also by a Codex reviewer on gpt-6.3-astra.
Findings are fixed on the same branch.

## 6. Proof and off switches

The named proof for step 1 is written step by step in C-15: a private instance
with two made-up members, the scripted Assistant, `internal/forgetest`,
scripted sessions, no real sign-in, as a feature file of the
`verify-cloudfield` skill.

| The plan's proof line (C.8, step 1) | Shown by |
|---|---|
| Hidden-pick agreement of at least 95% over at least 200 decisions | The counts-only read `cloudfield assistant-shadow` over W-13's tables on the server that runs Cloudfield's own development; the proof runs the same read on seeded data |
| Every seeded important choice reached a person | Proof steps; the class and floor walks |
| No floor call recorded as "would pass" | The read replays the floor on every "would pass" verdict |
| The hostile-report and hostile-comment evals pass | C-15's evals, on real wake turns against the scripted Assistant |
| A carried session's merge and tag are refused | C-01g's proof steps: from a confined session, a push to the default branch, a tag push, a push with an option, a rewrite of its branch and a call to the forge's API each fail with the endpoint's or the proxy's message; its own branch arrives, pushed by the server |
| Measured cost stated | Wakes, bytes and tool calls per answered item from the wake rows; the price needs a person's own account and is stated in the switch-on pull request |
| Nothing waits unseen | A question the Assistant may answer is answered with no push; one it may not reaches the phone at once and is answered in one tap; a failed wake releases the held push with the real error; each item shows how long it waited |

**Off switches:** `assistant-carry-answers` (with it off no mark is written,
no push is held, nothing passes, the setup screen is not shown); the level
**Ask me everything**; **Ask me first on this one** and **Take over** per
session tree; Pause per member, per workspace by its admin, per server by its
operator; **Use the Assistant** off. The server refuses to start with
`assistant-carry-answers` on while `assistant-wake` or `assistant-memory` is
off.

## 7. What C needs from W, M, the seams and CLO-177

Each part's "Needs" lines give the exact addition and what C does without it.
Those that are additions to another release's design, not yet in it:

| From | Addition | For | Without it |
|---|---|---|---|
| W-13 | `shadow.RegisterFacts`; a `carry_reason` on `shadow_calls`; overrule columns on `assistant_picks`; the integer of `authority_level` per level | C-06, C-07, C-13 | C adds the columns in its own migration |
| W-10 | hook calls in the consumer (`Cancel`, after `EndWake`, after `MarkWakeSent`); `CancelWorkspace`, `CancelAll`; `NoteWakeCall` treating `already_answered` and `superseded` as reads; `RefundBudget` for answers | C-07, C-14, C-06 | C edits the consumer after W1 merges |
| W-12 | a hook call in the door after `Record` | C-07 | the same |
| W-09 | a `TakenOver` fact in the event policy; the refusal sink | C-08, C-01 | the same |
| W-14 | a place on the Handled for you row for **Overrule** and the reason line | C-07 | C edits the row after W2 merges |
| W-01 | one shared `internal/egress/sni.go` | C-01a | whichever merges second rebases onto the other's file |
| M-07 | `addMemberRuleTx` and a rule-off step callable inside the caller's transaction; `source` values `setup` and `overrule`; `MatchNarrowing` exported; a widening request parks for **Turn on** | C-12, C-11, C-10 | C adds the enum values in its own migration and wraps the writer |
| S5 | a slot entry that claims the panel body; a `run:strip` slot on the session header | C-12, C-08 | C adds the slot after the seams merge |
| CLO-177 | question versions, the person-only mark, the answer checks | C-02, C-03 | C1b waits |

## 8. Decisions

Decided by the liaison and written into the rules: C1 depends on M1 only; the
workflow permission rule of ruling 5; the download hosts stay reachable for a
carried session, with a named test that the forge's API is not reachable
through them; a session on a host machine runs in `fallback`; the lift lifts
only the merge floor for the tree, for its owner only; tags and releases are
refused from a carried session in C1 and the session is told to report that a
tag is due.

Open, with the lead's pick. Each part's own Decisions list holds the rest,
with picks, and stands unless raised here.

| # | Part | Question | Pick | Why |
|---|---|---|---|---|
| D-1 | all | C1 as two release pull requests, C1a and C1b | Yes | C-01 waits for nothing and is the first thing to prove |
| D-2 | C-05, C-22 | A step switched on after a member answered setup: one decision, pushed once at the first wait (ruling 8) | Yes | Plan G.4 keeps widening explicit; the push keeps it from waiting unseen |
| D-3 | C-01b | A confined session's home is a throwaway view at every access level; its tool cache is a pool shared only among confined sessions | Yes | The home view is what Isolated has today; the pool keeps builds warm |
| D-4 | C-01d | A carried session opens its own pull request with `cloudfield-internal pr create`, with no person and no Assistant in the path | Yes | Opening a pull request reaches only the team (plan C.3); work keeps moving in C1 |
| D-5 | C-07 | The hold: 5 minutes for a wake to start, 15 minutes in all, half the remaining time at most (to measure) | These | Plan C.7; 15 minutes bounds a permission request, which has no deadline |
| D-6 | C-07 | A restart releases every hold | Yes | A restart interrupts every wake |
| D-7 | C-12 | For a new member the default level applies when the setup screen is first shown | Yes | A lost close event cannot leave a member unset |
| D-8 | C-12 | Opening lines, level lines and examples describe only the steps switched on | Yes | The screen says what runs today; wording for the owner |
| D-9 | C-12 | Existing members' prefill: auto-approval on → Keep work moving; an `answer.questions` grant → Answer the routine; otherwise Ask me everything | These | Plan G.4: prefilled from their actual state, below the top |
| D-10 | C-08 | The label **Take over** is also the shared browser's; alternative **Stop carrying** | Owner's wording | One label, one meaning |
| D-11 | C-02 | A `delete` tool permission is on the bring list | Yes | Plan C.2, bring item 2 |
| D-12 | C-03 | The floor reasons CLO-177 adds always apply; C's new ones apply while `assistant-carry-answers` is on | Yes | Nothing changes for connectors before the switch |
| D-13 | C-14 | No workspace default level separate from the cap | None | With Carry as the default, a second default is a setting nobody needs |
| D-14 | C-15 | The 200 decisions are read by a super-admin, counts-only server read | Yes | The proof needs counts, never content |
| D-15 | C2 | C2 as three release pull requests, one per step (g6) | One pull request, three switches | The plan's cut; the steps share the condition slot and the proof rig |
| D-16 | C-19 | No auto-merge alone; the merge queue where the base requires one | Yes | A merge passes on facts read at that moment |

## 9. Where this design differs from the plan

| Plan | Here | Why |
|---|---|---|
| C.3: a carried session "receives a forge credential that can push only its own branch" | It receives none; the server pushes | Spike d: no token narrows by branch |
| C-01 1,500 lines | about 5,100 | Spike d's 2,600, plus the host-side merge for a person's own tap, the session's requests, the VM home view, the workflow-file scan, and the requirements added before the build |
| One release pull request for C1 | Two, C1a and C1b | Section 1 |
| C.3 fallback, server-wide "until the proof holds" | Also per session: mode `fallback` where a session cannot be confined | Answers keep moving there on named defaults |
| C-10 builds the three-refusal breaker | W-10 builds it; C-10 adds the codes and the stuck rules | W's ruling |
| C-10 is a gate after narrowing | A step inside the grant decision; narrowing still wins | A wake is decided before the `rules` gate |
| C-12 holds "one decision per new ability" | C2 builds it; C1 leaves the slot | It needs M2 and first arises in C2 |
| G.2's opening lines in C1 | Only the steps switched on | D-8 |
| C.6: a proposal after unchanged merge approvals | Left to C-22 | Never for merging in C1 |
| C.8 step 2: 95% on hidden picks | On cards approved unchanged | A proposed call is never hidden (W-13) |
| Three answer paths | Nine, each held to the one floor, with a test that fails when a path is added outside the list | Found by reading `main` and the train |
| Sizes: C1 11,700, C2 6,600 | about 23,200 and 7,700 | Section 2 |

## 10. Review record

One review round was run on this design, limited to authority, secrets and
feasibility, with a second question on whether anything can wait unseen. It
raised 39 points; 36 became 45 requirements, each one rule with one named test,
and four were answered without a change. They are listed in
[design-c/review.md](design-c/review.md), and each in its part under
"Requirements added before the build". The part sizes in section 2 include
them.

| Release | Requirements | Lines added |
|---|---|---|
| C1a | 18 | about 1,170 |
| C1b | 23 | about 1,670 |
| C2 | 4 | about 320 |
| All | 45 | about 3,160 |

No further paper review is planned; each requirement is checked by its named
test in the build.

## 11. Requirements before any session is marked

Added with the build of C1b. Each is checked by its named test or proof step,
and `assistant-carry-answers` is not switched on while one is open.

| Requirement | Part | Named test or proof step |
|---|---|---|
| A carried session's home view is an allow-list: it holds only the paths the session needs to run, and every other path of the member's home is absent from it | C-01b, in C1b's first part | `TestCarriedHomeViewIsAnAllowList` walks every top-level entry of a seeded home and asserts each is either on the list or absent; `TestCarriedHomeAllowListNamesEveryAgentPath` asserts each supported agent starts with the list alone |
| A carried session cannot connect to a socket another session of the same member holds open in the home | C-01b, in C1b's first part | `TestCarriedSessionCannotReachAnotherSessionsSocket` listens on a socket in an ordinary session's home view and asserts the connect from a carried session fails; the same connect is a step of the C-15 proof on a private instance |
| A carried session whose start is refused keeps the question its agent had asked | C-15 | Proof step: a carried session asks, sleeps, its wake is refused, the cause is fixed, it is resumed, and the question is back on Needs you with its first waiting time |
| A start that cannot be carried waits for the tree owner, who answers in one tap | C-01e, in C1b's first part | `TestUnconfinedStartWaitsForTheOwner` walks both answers and no answer and asserts a push and a Needs you item for each waiting outcome |
| What a carried session may write where another session or member reads it (reports, the text of a task it gives a subsession) is decided before the mark exists | C-08 | `TestCarriedSessionWritesReachOnlyItsTreeAndOwner` |

### Follow-up named by section 11: carrying a sign-in kept in settings

In step 1 a member whose agent signs in through its settings file starts
ordinary sessions, with the reason `login_settings`. Carrying them is a
follow-up with two halves. A profile sign-in (an access token that expires
and is refreshed) can be carried like a login file: its two files mounted
through the agent's own configuration directory variable, the credentials
written back so a refresh is kept. A long-lived key needs its own decision:
the session would hold a credential that does not expire, so the design must
say which hosts the session may reach with it and how a commit, a transcript
and the timeline are screened for it. A helper command or environment keys in
the settings file are never carried. The follow-up carries the profile kind
first and keeps keys as `login_settings` until that decision is made.
