# Release D "Daily actions": detailed design

Status: a design to review, for release D of the Assistant overhaul. It
details section H.2 (D) of `clo-212/plan-v2.md` (branch
`reports/clo-212-plan-v2`, `848b27f7d`). Where this design and the plan
differ, section 2 says so and why. Nothing here is built.

Facts about today's code are from `main` at `2fdecb1e1` and cite `file:line`.
Facts marked "R1" are from branch `cloudfield/assistant-reads` at `7e5fac128`
(Release 1, in build). Facts marked "CLO-177" are from branch
`cloudfield/clo-177-train`. Facts marked "seams" are from
`cloudfield/assistant-track-files`, merged as #2744. Interfaces of releases W
and M are taken from their designs (`reports/clo-212-design-w`,
`reports/clo-212-design-m`) and marked "designed, not built". Sizes are lines
with tests and guides.

The part sections are in `clo-212/design-d/`:

| File | Holds |
|---|---|
| [core.md](design-d/core.md) | How a card works today, the lists a method joins, D-15 the switch, and the shared card that section 2 names D-16: no stall, whole input, check twice |
| [sessions.md](design-d/sessions.md) | D-01, D-06 |
| [questions-launch.md](design-d/questions-launch.md) | D-02, D-03, D-04 |
| [checkout-terminal.md](design-d/checkout-terminal.md) | D-05, D-08 (a, b, c) |
| [administration.md](design-d/administration.md) | D-07 (a, b, c) |
| [memory-why.md](design-d/memory-why.md) | D-09 to D-14 |
| [cards.html](design-d/cards.html) | Every card at 1440 and 390, dark. Open it in a browser |

Sections: [1 the release in one page](#1-the-release-in-one-page) ·
[2 rulings across parts](#2-rulings-across-parts) ·
[3 order and builders](#3-order-and-builders) ·
[4 proof and off switches](#4-proof-and-off-switches) ·
[5 decisions for the liaison](#5-decisions-for-the-liaison) ·
[6 review record](#6-review-record)

## 1. The release in one page

**A person can**, when D is switched on: have the Assistant do on a card what
they do by hand in Cloudfield: stop a turn, change a session's model, wake or
free a session, answer a session's question, launch on a branch, edit, commit
and push a checkout, administer a workspace and their own settings, work in
their environment; ask **Why?** on anything the Assistant handled; keep a
lesson after an overrule; pull and push memory as a folder; propose a team
note; pin notes on a capture and send them to the session.

**The app does the work.** The Assistant sends one typed request. The server
reads the facts, writes the card, shows the whole input, waits for a person's
tap on a signed-in device, reads the facts again and runs the call as the
member. Nothing D adds runs without that tap.

**Parts**

| Part | Adds | Lines | Plan | Risk | Needs | Range |
|---|---|---|---|---|---|---|
| D-15 | The option `assistant-actions`, off | 140 | 80 | high | R1 | 1 |
| D-16 | The shared card: one payload and one component for every D card; the facts read again when a card runs; a Needs you row for a waiting card | 900 | new | high | D-15 | 1 |
| D-01 | Stop a turn, change model and effort, wake, end a wait, free the sandbox, replace a conversation, cancel a queued launch, allow subsessions | 750 | 350 | normal | D-16 | 1 |
| D-02 | Answer a session's question on a card; mark reviewed, dismiss a question, ask a side question, resolve or take back a room message | 600 | 350 | high | D-16 | 1 |
| D-04 | Branch, effort and permission prompts on a launch card | 320 | 300 | high | D-16 | 1 |
| D-05 | Edit, rename and remove files, commit and push a session's checkout | 700 | 350 | normal | D-16 | 1 |
| D-06 | Publish a session's branches again | 200 | 150 | high | D-01, Floor (#2736) | 1 |
| D-07a | Templates, schedules, removing a team note | 450 | 900 for D-07 | high | D-16 | 1 |
| D-07b | Workspace administration | 900 | | high | D-07a | 2 |
| D-07c | The member's own settings; narrowing the Assistant's own permission | 700 | | high | D-07a | 2 |
| D-08a | The member's environment: reset, recipe, agent config, profile, agents | 750 | 900 for D-08 | high | D-16 | 2 |
| D-12 | Team knowledge: read and propose | 420 | 350 | high | D-16 | 2 |
| D-08b | A session's development terminal, with a lease holder that yields to a person | 600 | | high | D-16 | 3 |
| D-08c | A session's browser and captures | 450 | | high | D-08b | 3 |
| D-03 | An answer carries the question version it read | 250 | 250 | high | CLO-177 merged, D-02 | after #2745 |
| D-13 | Pin notes on a capture and send them to the session | 640 | 600 | normal | CLO-177 merged | after #2745 |
| D-09 | **Why?** on a handled item | 820 | 500 | normal | W-13, M-02 | after M |
| D-10 | A lesson proposed after an overrule, kept on a tap | 520 | 400 | normal | M-02, C-07 | after C1 |
| D-11 | Memory as a folder: export, CLI pull and push | 1,250 | 700 | high | M-02 | after M |
| D-14 | Evals and the proof "a day by hand, on cards" | 520 | 500 | normal | all | last |
| | | **about 12,000** | 6,700 | | | |

Why it is larger than the plan: the plan priced a card action at the handler
and its summary. Each action here also carries the facts it pins and reads
again, a refusal test per person-only field, and a card that shows the input
whole; D-07 and D-08 each cover two or three of the first plan's parts.

## 2. Rulings across parts

Where a part section and this section differ, this section stands.

1. **Every action D adds is a card.** Its method is tier confirmed and in
   `restricted` (`internal/grant/decide.go:96`), so no rule, grant or
   auto-approval passes it. D adds no row to `RuleMethods`, `capabilities` or
   `ungranted`. D-09's and D-12's reads, and the person's own actions D-10,
   D-11 and D-13, raise no card.
2. **Rows go into R1's switched lists**, not `tiers`: `accessTiers` and
   `fields` (R1 `internal/assistant/tools/access.go:19`, `:25`) plus D-15's
   `dailyMethods`. Where a part section says `tiers`, read `accessTiers`. The
   recipe is core section 2. Every row is added from `init` in a D-named
   file.
3. **D sits on Release 1.** The integration branch is cut from
   `cloudfield/assistant-reads` and follows it by merge. `assistant-actions`
   needs `assistant-access`; the server refuses to start with the first on and
   the second off. D's parameters therefore pass R1's secret screen.
4. **One card payload**, `protocol.DailyCard` (core section 5): title,
   target, lines, facts, and at most one body of kind text, diff, command or
   table, 32 KiB and 1,000 lines. Over a limit the call is refused with the
   limit named. Nothing is cut. One dashboard component draws it.
5. **Facts are read twice** (core section 6). Each D method declares the
   facts its card pins; `Recheck` reads them again after the tap on both
   paths; a changed fact runs nothing and the card names it. The handler
   still checks the same fact as a typed parameter where it takes one.
6. **A call D opens that a handler reserves for a person runs only from a
   confirmed card** (D-06, D-04's `permission_prompts` and `branch`, D-07c's
   narrowing): the handler reads the running card behind the call, its method
   and parameters equal to the call, and the signed-in device that approved
   it (the Floor's record). `cardCall` in `internal/sshd/daily_card.go` is the
   one helper; D-04 and D-07c use it too.
7. **A session another member controls, and a teammate's session,** follow
   the rule pause and resume follow (`77f8ddec7`): the card names the
   teammate. Actions that could never run while another member holds control
   are refused before a card is made, with that reason.
8. **Person-only stays person-only.** Every method the first plan's parity
   table keeps for a person stays off the socket with the option on;
   `TestPersonOnlyMethodsStayClosed` (`internal/assistant/tools`) holds the
   whole list. Fields are refused by the server: secret values and a variable
   whose name holds a secret, `steer_others`, deploy keys, `allow_secret`,
   `login`, `limits`, `cached_base`, a control lease.
9. **No stall** (core section 4). A D card is pushed once by today's path, is
   a Needs you row with **Open card**, opens on a phone with **Approve** in
   reach without a scroll, and never ends without a line that says why. Each
   has a named test; `daily-card-from-push.spec.ts` runs at 390.
10. **The Assistant is optional.** With the option on, a member who never
    opens the Assistant sees the same board, sessions and Needs you:
    `TestActionsSwitchChangesNothingForAMemberWithTheAssistantOff`, and the
    proof's before and after pictures of the board.
11. **Shared files D edits**, each by one named builder (section 3): the
    switch check sites (D-15); one field on `AssistantConfirmation`, the
    re-check call in `confirm.go` and `card.go`, the attention kind (D-16);
    the existing answer and launch paths (D-02, D-04: `tools.go`,
    `question_answer.go`, `side_question.go`, `handlers.go`, `confirm.go`,
    `decide.go`, `ops/write.go`); three `memberOnly` call sites (D-07c); four
    lease files (D-08b); one spread line in
    `web/src/lib/assistant-tools/index.ts`.
12. **Tools.** Few tools with an `action` enum, no connector scope:
    `aether_session_control` (D-01, D-06), `aether_session_follow_up` (D-02),
    `aether_checkout_change` (D-05), `aether_workspace_admin` (D-07a, b),
    `aether_my_settings` (D-07c), `aether_environment` (D-08a),
    `aether_session_drive` (D-08b, c), `aether_team_knowledge` (D-12),
    `aether_why` (D-09). `TestDailyToolsFitTheirBudget` (`internal/ops`)
    holds the total: 4,000 bytes for range 1 (decision 4 of section 5).
13. **D's guide** is `docs/assistant-actions.md`, "What the Assistant does on
    a card", linked from `docs/README.md` under the Assistant task.
    `docs/assistant.md` keeps the core.
14. **Migrations.** D-09's `assistant_card_basis` and D-10's lesson proposals
    are the only new tables. Each is provisional in its part and squashed into
    the release's last commit against `len(migrations)` (plan H.1).

**Where this design differs from the plan**

| Plan | Here | Why |
|---|---|---|
| D-01 to D-08 "need only the seams" | They need R1's switched lists; rows are added from D's own `init` files until the method table exists | A row in `tiers` is served with D's option off |
| No shared part | D-16 | One payload, one component, one re-check, instead of one per part |
| D-02 is the answer card | Also the five follow-up actions of the first plan's "PR 7" | Same tool, same files |
| D-03 keeps a later version refused | A question in a later version may be answered on a card when the answer carries the version now current (plan F.2: "pinned to the question version read") | The person sees and confirms that version; person-only, pictured and grouped questions stay with the person |
| D-05 opens uploads and a workspace base | Neither | A card cannot show bytes whole; a base edit is a commit every new session starts from |
| D-05 push | A push to the repository's base branch is refused from the Assistant | Plan C.3 keeps protected and default branches for the server's own methods |
| D-07 900, D-08 900 | 2,050 and 1,800, each in three sub-parts | Each covers several of the first plan's parts |
| D-08 `terminal.exec` | Not opened (decision 2) | The server cannot say what a command reads |
| D-08 a lease card | One card per batch of at most 20 steps shown whole; the Assistant holds the lease only while a confirmed batch runs, at most 2 minutes | Every keystroke the Assistant sends is on a card a person confirmed |
| D-12, D-13 wait for M | D-12 needs only the knowledge methods on `main`; D-13 needs only CLO-177 | Read in the code |

## 3. Order and builders

One integration branch, `cloudfield/assistant-daily-actions`, cut from R1;
one draft release pull request; parts as commit ranges. At most two heavy
commands at once across all builders, through one lock.

**Range 1** (about 4,200 lines), the first reviewed draft:

| Step | Lane | Parts | Files it owns |
|---|---|---|---|
| 1 | Core (one builder) | D-15, then D-16 server | switch sites; `internal/protocol/daily_card.go`; `internal/assistant/tools/daily_facts.go`, `daily_switch.go`; the `confirm.go` and `card.go` re-check lines; `internal/sshd/daily_card.go`; the attention kind |
| 1 | Screens (one builder, Opus) | D-16 web | `web/src/components/assistant/daily-card.tsx`, `web/src/lib/assistant-tools/daily.ts`, the Needs you row, `daily-card-from-push.spec.ts`; then each part's rows and phrases as the part lands |
| 2 | A | D-01, then D-06 | `internal/protocol/daily_session.go`, `internal/sshd/daily_session*.go`, `tools/daily_session*.go`, `ops/daily_session.go` |
| 2 | B | D-04, then D-02 | every edit to the existing launch and answer paths (ruling 11); `tools/daily_launch.go`, `daily_answer.go`, `ops/daily_follow_up.go` |
| 2 | C | D-05, then D-07a | `internal/sshd/daily_checkout*.go`, `daily_admin_templates.go`, their `tools/` and `ops/` files |

Lanes A, B and C write tests and handlers against the types in this design
while step 1 runs, and compile on top of it when it lands. No two lanes edit
one file. Lane B takes `confirm.go` after the core lane's edit.

**Range 2** (about 2,800): D-07b and D-07c (lane C), D-08a (lane A), D-12
(lane B). **Range 3** (about 1,050): D-08b, D-08c. **After #2745:** D-03,
D-13. **After M and C1:** D-09, D-11, D-10. **Last:** D-14, the whole-release
pass, the security pass, the proof, CI on the final head.

**Reviews** (plan H.1): each part on its commit range by one fresh Opus
reviewer as it lands; every part marked high also by a Codex reviewer on
gpt-6.3-astra. One whole-release reviewer and one security-minded pass.
Tests come first on every refusal and every record of who approved.

## 4. Proof and off switches

The proof "a day by hand, on cards" is written step by step in part D-14: a
private instance from the release head, two made-up members, the scripted
Assistant, scripted sessions and the stand-in forge, no real sign-in.

| The plan's proof line | Shown by |
|---|---|
| Each action runs from a card that shows the whole input | One proof step per tool; `TestDailyMethodsHaveTheirOwnCard`, `TestDailyCardKeepsTheBodyByteForByte` |
| **Why?** names the rule used | Proof step on a handled item; D-09's tests |
| An exported folder pushed back changes nothing | Proof step; D-11's tests |
| A pushed file that widens a rule is refused | Proof step; D-11's tests |
| The board is the same for a person who never opens the Assistant | Before and after pictures of the board, option off and on; ruling 10's test |
| A card raised while the person is away is answered in one tap at 390 | Proof step on a phone-width browser from the push link; `daily-card-from-push.spec.ts` |

**Off switches:** the option `assistant-actions` (D's methods answer
`method not found`, its tools are not listed, an approved card left from
before does not run); `assistant-access`; **Use the Assistant** off; each
action is a card a person can decline.

## 5. Decisions for the liaison

Decided by the liaison: 1 to 4. Open, with the lead's pick: the rest.

| # | Part | Question | Pick | Why |
|---|---|---|---|---|
| 1 | all | One release pull request or two | Decided: one, built in the three ranges of section 3 | |
| 2 | D-08a | Does `terminal.exec` (run any command in the member's environment) ship in D? | Decided: no | Installing an agent has its own action |
| 3 | D-06 | Publish-again and subscription switch on a card | Decided: publish-again yes, only from a card approved on a signed-in device, after the Floor merges. Subscription switch stays with the person by hand: what changes what a person pays is not on a card | `sessions.md` describes both; only publish-again is built |
| 4 | all | The tool-list allocation for D | Decided: 4,000 bytes for range 1; ranges 2 and 3 ask again with measured numbers | |
| 5 | D-03 | A question in a later version: answerable on a card with the current version pinned, or kept for a person | Answerable on a card | Section 2, differences table |
| 6 | D-07 | Acting on other members | The member's own only, plus an admin revoking workspace access or an invitation, each card naming the person | Plan C.3 class `teammate` |
| 7 | D-07b | Deleting a workspace from a card | One tap on a danger button named after the workspace; the card counts sessions and those with unmerged work; no typed name | The server refuses while a session is live; the dashboard asks once today |
| 8 | D-07b | The egress allow list on a card | Open on a card | It is shown whole, before and after |
| 9 | D-04 | `effort` alone on a launch | Stays passable by a saved rule whose key names it; `branch` and `permission_prompts` are card-only | Saved rules keep working |
| 10 | D-05 | Uploads; edits to a workspace base | Neither | Section 2 |
| 11 | D-08b | One card per batch of steps, no lease card | Yes | Section 2 |
| 12 | D-11 | A pushed edit to the person's own entry | Saved at trust `person` after the preview shows its diff; a new file arrives quarantined | The person ran the push from their own device and saw the diff |
| 13 | D-11 | The command | `cloudfield member assistant memory pull` and `push` | `cloudfield memory` is the team-notes command |
| 14 | D-11 | A push with one refused file | Writes nothing | One outcome to read |
| 15 | D-09 | **Why?** on a card raised in a person's own conversation | A small table written with the card | Otherwise Why? shows only how it ran |
| 16 | D-10 | Lessons after a declined card; the narrowing rule after a second overrule | Neither in D-10; the second is C1's | The plan gives D-10 the overrule only |
| 17 | D-12 | Revising an existing team rule from the Assistant | Refused; proposing a new one is a card | Activation stays with a person |

For the owner, through the liaison: the screens in `cards.html`; every
Wording list in the part sections; the feature names **Why?**, **Annotate**,
"Memory as files", "What the Assistant does on a card".

## 6. Review record

One review round was run on this design before it was published, limited to
authority and feasibility, and one design critique of the mockups. The
requirements they added are listed here; each is checked by its named test in
the build.

| Review | Reviewer | Confirmed as requirements | Where |
|---|---|---|---|
| Authority and feasibility | Codex, gpt-6.3-astra; each point then traced in the code by an Opus reader | 24 requirements | [requirements-a.md](design-d/requirements-a.md) (D-01, D-02, D-03, D-05, D-15, D-16), [requirements-b.md](design-d/requirements-b.md) (D-07, D-08, D-12) |
| Mockups | Opus, from pictures at 1440 and 390 | 32 requirements | [screens.md](design-d/screens.md); `cards.html` redrawn to them |

Where a requirement and a part section differ, the requirement stands. The
ones that change what a part opens:

- R-07b-2: the setup script is changed by a person.
- R-07b-3: import and mirror configuration from the Assistant take public sources.
- R-08b-1: text, paste and key steps in a development terminal are sent by a person; D-08b is about 300 lines.
- R-16-4: `cardCall` reads the running card and no separate device record.
- R-16-2: approving a D card names the digest of the card the dashboard drew.

Also settled since the first commit: subscription switch and `terminal.exec`
are not opened (section 5, decisions 2 and 3), so their cards are gone from
`cards.html`.

No further paper review is planned; each requirement is checked by its named
test in the build.
