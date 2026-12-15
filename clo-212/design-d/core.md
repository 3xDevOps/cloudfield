## D shared core: how a card works, the lists, the switch, no stall, whole input, check twice

Every `path:line` is from `main` at `2fdecb1e1` unless it names a branch.
`R1` is `origin/cloudfield/assistant-reads`; `seams` is
`origin/cloudfield/assistant-track-files`. *Proposed* marks a name D adds.

### 1. A card today, end to end

**The call.** The Assistant's MCP tool (an op in `internal/ops`, registered
for the Assistant by `ops.RegisterAssistant`, `internal/ops/ops.go:415`, from
`Ops`, `internal/ops/ops.go:405`) sends one JSON-RPC line to the member's tool
socket. A line is at most 64 KiB (`maxRequestBytes`,
`internal/assistant/tools/tools.go:31`).

**The socket.** `(*tools.Server).dispatch` (`tools.go:238`):
1. Looks the method up in `tiers` (`tools.go:44-113`); a missing method
   answers `CodeMethodNotFound` naming the allowed methods (`tools.go:239-244`).
   On R1 the lookup is `s.tier(method)` (R1 `tools.go:254`,
   R1 `internal/assistant/tools/access.go:28-35`).
2. Method-specific refusals before any card: `answersQuestions`
   (`tools.go:318`), `refusedWatch` (`tools.go:336`), `refusedLease`
   (`tools.go:354`).
3. A reversible call becomes confirmed when it relays or acts on another
   member's session (`tools.go:257-267`).
4. `run` (`tools.go:396`): `statedReason` takes the Assistant's `reason`
   (cut to `maxReason` = 200 runes, `tools.go:886`, `:915`); `Prepare`
   refuses any `*member_id` field outside `accountFields` (`tools.go:1161-1199`).
   A confirmed call builds a `protocol.AssistantConfirmation`, has the
   server write its summary (`Summarize`, `tools.go:434`), and calls
   `s.Confirm` (`tools.go:410-426`); then `s.Call` (`tools.go:427`, `:461`).

**The summary writers.** `summarize` (`tools.go:519-567`) switches on a few
methods, then looks in `actSummaries` (`internal/assistant/tools/act.go:18-52`,
type `map[string]summarizer`, `act.go:16`). A confirmed method with neither
fails with `no confirmation summary for this method` (`tools.go:566`). A
writer reads the server's own records through the member's caller (for
example `ownedRun`, `tools.go:660`, which marks `OtherMember` via `owner`,
`tools.go:1056`) and may set `c.Shown` to the row's update time
(`act.go:376`).

**The approver.** `Service.approver` (`internal/assistant/confirm.go:54`) is
`Confirm`. It asks `authority` → `grant.Decide` (`confirm.go:68`,
`internal/grant/decide.go:180`): `Pass` (a grant), `Rules` (approval rule,
then auto-approval), `Refuse`, `Park`, `CardOnly`. Rules and auto-approval
pass only `grant.RuleMethods` (`decide.go:92`; `autoApprovable`,
`confirm.go:32-34`; `ruleKey`, `internal/assistant/rules.go:104-107`). A grant
passes only a `released` capability (`decide.go:127`, today
`answer.questions`, for `question.answer` alone, `decide.go:209-260`). A
method in `restricted` (`decide.go:96-100`) gets `Rules` with
`"<method> is never granted"` (`decide.go:202-203`), and, not being in
`RuleMethods`, always raises a card. Otherwise `raise` (`card.go:229`) stores
the card.

**What is stored.** `store.AssistantCard`
(`internal/store/assistant_cards.go:20-42`): `ID`, `MemberID`, `Generation`
(the conversation), `Method`, `Params` (exact JSON), `Card` (the whole
`AssistantConfirmation` as JSON), `Origin`, `State`, `ActionID`, `Result`,
`Error`, `ShownAt`, `DecidedAt`, `CreatedAt`, `ExpiresAt` (`cardRow`,
`card.go:296-307`). `AssistantConfirmation` is
`internal/protocol/assistant.go:90-126`. An equal pending call of the same
conversation reuses the card (`card.go:241-266`).

**States** (`protocol/assistant.go:131-138`): `pending` → `approved` |
`declined` | `expired` | `withdrawn`; `approved` → `running` (the claim,
`card.go:519-534`) → `succeeded` | `failed` (`finishCard`, `card.go:564-588`).
A failed card records a member event, need key `card:<id>:failed`
(`card.go:553-561`, `internal/domain/needkey.go:26`).

**Expiry.** 10 minutes for a card raised in an Aether-door turn
(`confirmTTL`, `card.go:30`), 24 hours for a connector turn (`parkTTL`,
`card.go:33`); set at `card.go:270-273`, timer `expireAt` (`card.go:464`).
`Confirm` on a pending card past `ExpiresAt` moves it to `expired`
(`card.go:383-387`). The waiting call gives up at expiry + 1 minute
(`confirm.go:120`); a call that stops waiting leaves the card open and an
approval then runs it on the server (`runParked`, `card.go:591`).

**On server restart** (`Service.Resume`, `card.go:677-740`): pending cards
get their expiry timer again; approved cards run once runs are recovered
(`runParked`); running cards fail with `the server restarted while it ran;
check before retrying` (`card.go:35`), never run again.

**On Assistant off** (`turnOff`, `internal/assistant/off.go:66-84`): pending
cards are withdrawn (`off.go:76-81`).

**On New conversation** (`resetLocked`, `internal/assistant/assistant.go:795`):
`withdrawAll` (`card.go:503-516`) withdraws pending and approved cards; a card
of an older generation is refused by `Confirm` and `claim`
(`card.go:375-381`, `:520-526`).

**The dashboard.** Pending and running cards come with the Assistant status;
`ConfirmationCard` (`web/src/components/assistant/cards.tsx:133-210`) shows
the method, origin, the summary as title, every param as a row
(`paramRows`, `cards.tsx:63-72`; launch rows from `useLaunchRows`,
`cards.tsx:144`), expiry, **Decline** and **Approve** (`cards.tsx:164-165`),
and the rule offer. Outcomes are action records drawn by `ActionCard`
(`web/src/components/assistant/action-card.tsx:135`); tool → method and verb
rows are `toolMethods` and `phrases` (`web/src/lib/assistant-actions.ts:49`,
`:637`), which seams moves to `web/src/lib/assistant-tools/` (`index.ts`,
`core.ts`, `row.ts`).

**The person's decision.** `assistant.confirm` (`internal/sshd/assistant.go:58`,
handler `:212-240`) calls `Service.Confirm` (`card.go:365`) → `decide`
(`card.go:399`), which moves the card and hands the approval to the waiting
call or spawns `runParked`.

**The call runs as the member.** The tool server's caller is
`grantGate{preferenceCaller{actionCaller{s.cfg.Caller(m.id)}}}`
(`toolServer`, `internal/assistant/assistant.go:562`; R1 `assistant.go:576-590`).
`actionCaller.Call` (`confirm.go:500`) takes the held action and sets a
`grant.Voucher` naming the card (`confirm.go:506`). The base caller is
`sshd.AssistantLocal` (`internal/sshd/local.go:36`, marked for `fromAssistant`,
`local.go:42`) → `Local.Call` (`local.go:67`) → `Server.dispatch`
(`internal/sshd/control.go:299`): version gate, pending-member gate,
`connectorScopeRefusal`, `grantBackstop` (`control.go:327`;
`internal/sshd/grant_backstop.go:20-55`, which lets an Assistant write pass
only with a running turn or a `running` card whose method and params match
exactly), then the handler. A handler registered with `registerGuarded`
(`internal/sshd/guard.go:96-127`) re-reads the caller's role and checks the
capability on the resolved target on every call.

**Audit.** `auditCall` (`internal/sshd/audit.go:143`) records every write by
the Assistant: any method not listed as a read in `connectorMethodScopes`
(`internal/sshd/connector_scope.go:40`) or `assistantReads`
(`audit.go:94-99`) (`audit.go:153-158`). The entry keeps ids, never params.
The outcome is also written into the conversation (`actionCaller.record`,
`confirm.go:536`).

### 2. The hand-kept lists a new confirmed method must appear in

| List | Where (main) | Go type | Row from `init` in a D file? |
|---|---|---|---|
| `tiers` | `assistant/tools/tools.go:44` | `map[string]string` | Yes, but D does not use it: rows here are served with the switch off. D uses R1's `accessTiers` (R1 `tools/access.go:19`, `map[string]string`) and `fields` (R1 `access.go:25`, `map[string]secretscreen.Shape`) plus D-15's `dailyMethods` |
| summary | `actSummaries`, `assistant/tools/act.go:18` | `map[string]summarizer` | Yes |
| `ConfirmedMethods` | `coordtransport/client.go:40` | `[]string` | Yes (`append`) |
| `restricted` | `grant/decide.go:96` | `[]string` | Yes (`append`); this also makes `grant.Acts` true (`decide.go:153-156`), which the backstop needs |
| `capabilities`, `ungranted`, `RuleMethods` | `decide.go:105`, `:103`, `:92` | map / slices | D adds no row (ruling 1) |
| `accountFields` | `tools.go:1194` | `map[string][]string` | Yes, only for a method naming an account |
| audit | `auditedMethods` `audit.go:55`; `assistantReads` `audit.go:94` | `map[string]bool` | No row needed for a write (audited by default); a D read with no connector scope goes in `assistantReads` |
| ops | `Ops`, `ops/ops.go:405` | `[]Op` | Yes (`Ops = append(Ops, dailyOps...)`); `var` initialisers run before `init` |
| private push wording | `privateSummaries`, `assistant/cards_changed.go:43` | `map[string]string` | Yes, only for a method that carries a saved preference |
| server handler | `methodHandlers` via `registerMethod`/`registerGuarded` (`sshd/control.go:351`, `guard.go:96`) | map | Yes, built for `init` |

Tests that hold the lists:
- `TestEveryActionHasAGrantCapability` (`assistant/tools/grant_test.go:17`;
  R1 iterates `tiers` and `accessTiers`, R1 `grant_test.go:17-26`).
- `TestOpsMethodsAreTiered` (`assistant/tools/ops_test.go:19`; R1 resolves
  with `(&Server{Access: true}).tier(m)`).
- `TestEveryConfirmedMethodHasItsOwnSummary` (`ops_test.go:84`): its
  `params` and `want` are local maps (`ops_test.go:85-140`), so a row cannot
  be added from `init`. It iterates `tiers`; D's methods, in
  `accessTiers`, are held by D's own `TestDailyMethodsHaveTheirOwnCard`.
- `TestAPauseOrResumeCallOutlastsItsCard` (`tools_test.go:451`), R1
  `TestAccessMethodsAreTiered` (R1 `tools/access_test.go:79`, which also
  requires an op calling an `accessTiers` method to be `Access`).
- R1 `TestBridgeListsTodaysToolsWhileAccessIsOff`
  (R1 `internal/mcpbridge/access_test.go:25`), R1
  `TestNewOpsHaveNoConnectorScope` (R1 `internal/ops/access_test.go:44`).
- `TestConnectorToolList` (`internal/ops/connector_test.go:273-296`) holds
  the connector's list to 15,000 bytes, 3,500 per tool; D-15 adds
  `TestDailyToolsFitTheirBudget` for D's tools, measured the same way.
  `TestInstructionsNameOnlyToolsThatExistOrAreMarkedOptional`
  (`internal/assistant/instructions_test.go:40`) holds the instructions to the
  tool list.

**Recipe for one new D method `daily.x`** (each line in a D-named file):
1. `internal/protocol/daily_x.go`: `MethodDailyX` and its params type.
2. `internal/sshd/daily_x.go`: `func init() { registerGuarded(protocol.MethodDailyX, cap, resolver, (*Server).dailyX) }`
   and the handler, which refuses person-only fields (ruling 7) with a
   named test.
3. `internal/grant/daily.go` `init`: `restricted = append(restricted, protocol.MethodDailyX)`.
4. `internal/coordtransport/daily.go` `init`: `ConfirmedMethods = append(ConfirmedMethods, protocol.MethodDailyX)`.
5. `internal/assistant/tools/daily_x.go` `init`: `accessTiers[MethodDailyX] = tierConfirmed`,
   `fields[MethodDailyX] = shape`, `dailyMethods[MethodDailyX] = true` (D-15),
   `actSummaries[MethodDailyX] = summarizeDailyX`, `dailyFacts[MethodDailyX] = readDailyXFacts` (section 6).
   The summarizer fills `c.Daily` (section 5) and `c.Summary`.
6. `internal/ops/daily.go` `init`: append the op to `Ops`, `Tier: TierConfirmed`,
   `Access: true`, `Daily: true`, `Scope: ""`, grouped under one tool with an
   `action` enum (ruling 6).
7. Test file `internal/assistant/tools/daily_x_test.go`: a row in D's own
   `dailyCases` map (`params`, `wantCard`) that `TestDailyMethodsHaveTheirOwnCard` iterates.
8. `docs/assistant.md`: the action under the guide's list; `internal/assistant/instructions.md` only if the tool is named there.

**Dashboard row** (seams): add `web/src/lib/assistant-tools/daily.ts`
exporting `daily: Record<string, ToolRow>` (`ToolRow`, seams `row.ts:11-21`:
`methods`, `read`, `phrase`, `target`, `unlinked`), one row per D tool, the
`methods` function mapping the `action` enum to methods as
`aether_session_lifecycle` does (seams `core.ts`), `phrase` from `words` /
`runVerb` (seams `row.ts:31-36`). Then one import and `...daily` in
`index.ts` (seams `index.ts:4-6`). Its test: `daily.test.ts` asserting each
D method maps from exactly one tool and action, and that `core` rows are
unchanged (seams `today.test-fixture.ts`).

Lines D edits outside its own files, all in D-15 or D-16 (*proposed* name for
the shared card part) and listed there: the switch check sites (D-15), one
field on `AssistantConfirmation` (section 5), the run-time re-check call
(section 6), `index.ts` spread, and the `Server{Access: true}` literal in
`TestOpsMethodsAreTiered`.

### D-15 The release switch `assistant-actions`

- **Rule.** A server option `assistant-actions`, default off. Off: D's methods
  answer `method not found` on the Assistant's socket, an approved D card
  fails without running, and D's tools are not in the Assistant's list. On:
  D's tools are listed and each still raises a card. A member who never
  opens the Assistant sees nothing new either way. On needs
  `assistant-access` on; the server refuses to start otherwise.
- **Today.** R1 declares `assistant-access`: flag at R1
  `cmd/aether-server/main.go:408-409`, passed as `AssistantAccess` (R1
  `main.go:547`) to `server.Config` (R1 `internal/server/server.go:141-143`) →
  `assistant.Config.Access` (R1 `server.go:657`, R1
  `internal/assistant/assistant.go:88-90`) → `tools.Server.Access` (R1
  `assistant.go:578`, R1 `tools/tools.go:138-140`). Check sites: `tier`
  serves `accessTiers` only with `Access` (R1 `tools/access.go:28-35`);
  `dispatch` answers `Reachable` (R1 `tools.go:254-258`); `runParked` checks
  `Reachable` before running an approved card (R1
  `internal/assistant/card.go:620`); the bridge gets
  `CLOUDFIELD_ASSISTANT_ACCESS=1` (R1 `assistant.go:647-649`, R1
  `internal/coordtransport/paths.go:77-80`) and lists `Op.Access` ops only
  with it (R1 `internal/mcpbridge/assistant.go:20-24`, R1
  `internal/ops/ops.go:437-438`, field R1 `ops.go:193-195`).
- **Files.**
  - `cmd/aether-server/main.go`: the flag beside `assistant-access`; refuse start
    when on without `assistant-access`.
  - `internal/server/server.go`: `AssistantActions bool`, passed on.
  - `internal/assistant/assistant.go`: `Config.Actions`; `tools.Server.Actions`;
    env `CLOUDFIELD_ASSISTANT_ACTIONS=1` beside R1's.
  - `internal/coordtransport/paths.go`: `AssistantActionsEnv`.
  - `internal/assistant/tools/access.go`: `tier` also requires `s.Actions` for
    `dailyMethods`; `allowedMethods` leaves them out while off.
  - `internal/assistant/tools/daily_switch.go` (new): `var dailyMethods = map[string]bool{}`.
  - `internal/ops/ops.go`: `Op.Daily bool`; `RegisterAssistant(srv, call, access, actions bool)`
    offers `o.Daily` only with `actions`.
  - `internal/mcpbridge/assistant.go`: reads `AssistantActionsEnv`.
  - `docs/assistant.md`, `docs/` server options page: the option.
- **Data shapes.**
  ```go
  // cmd/aether-server/main.go
  o.assistantActions = fs.Bool("assistant-actions", false,
      "let each member's assistant offer the actions its guide lists under \"What it does on a card\" (docs/assistant.md); needs -assistant-access")
  // internal/assistant/tools/access.go
  func (s *Server) tier(method string) (string, bool) {
      if tier, ok := tiers[method]; ok { return tier, true }
      tier, ok := accessTiers[method]
      return tier, ok && s.Access && (!dailyMethods[method] || s.Actions)
  }
  ```
- **Server checks.**
  1. Off: a D method on the raw socket answers `CodeMethodNotFound` and is not
     in the allowed list; the caller is never reached.
     `TestDailyMethodsAreNotFoundWhileActionsAreOff` (`tools`).
  2. Off: an approved D card left from an earlier run fails at `runParked`
     with `method not found`. `TestApprovedDailyCardFailsWhileActionsAreOff` (`assistant`).
  3. Off with access on: the bridge lists exactly R1's tools.
     `TestBridgeListsR1ToolsWhileActionsAreOff` (`mcpbridge`).
  4. On: every D op is listed, every D method resolves to `confirmed`.
     `TestDailyOpsAreListedOnlyWithActions` (`ops`), `TestDailyMethodsAreConfirmed` (`tools`).
  5. Every D method is in `restricted` and `ConfirmedMethods`, never in
     `tiers`, `RuleMethods`, `capabilities`. `TestDailyMethodsAreRestricted` (`tools`).
  6. No D op has a connector scope. `TestDailyOpsHaveNoConnectorScope` (`ops`).
  7. D adds at most 3,000 bytes (names + descriptions + compact input
     schemas, measured as `TestConnectorToolList` does) to the Assistant's
     list. `TestDailyToolsFitTheirBudget` (`ops`).
  8. Start refuses `-assistant-actions` without `-assistant-access`, naming
     both. `TestActionsNeedAccess` (`cmd/aether-server`).
  9. A member with the Assistant off sees no change in `attention.list`,
     pushes or the dashboard with the switch on.
     `TestActionsSwitchChangesNothingForAMemberWithTheAssistantOff` (`assistant`).
- **The card.** None of its own. With the switch off a stale card reads the
  real error in its failed state.
- **Tests.** Checks 1-9, all written first.
- **Size.** About 140 lines with tests and docs. **Needs** R1 merged.
  **Can be built beside** D-16.
- **Wording.**
  - Flag help (above). States a limit: "needs -assistant-access".
  - Start error: `-assistant-actions needs -assistant-access: turn both on, or neither`.
  - Socket error: `method not found: <method>; allowed methods: …` (today's text).
  - `docs/assistant.md` heading "What it does on a card" (new feature name).

### 4. No stall: how a waiting card reaches a person

**Facts today.**
- A card change publishes `AssistantCardsPayload` on the bus
  (`internal/assistant/cards_changed.go:113-128`, called from `raise`,
  `decide`, `withdraw`).
- Push: `push.Service.cardsChanged` (`internal/push/cards.go:135-190`) reads
  pending cards (`Service.PendingCards`, `cards_changed.go:22-39`), withdraws
  pushes of cards no longer pending (`cards.go:145-165`), and pushes each new
  one once the member has left every dashboard for `DefaultQuiet` = 1 minute
  (`cards.go:166-169`, `internal/push/service.go:37-39`, `:736-740`). Quiet
  hours route it to the digest (`cards.go:244-255`). Title
  `Assistant asks for approval`, body the summary cut to fit (`cards.go:20`,
  `:62-77`; `maxBodyRunes` = 240, `internal/push/need.go:43`). A card is
  pushed with any notify level (`internal/push/level.go:43`).
- The push link is `/?assistant=1&card=<id>` (`CardLink`, `cards.go:27`,
  `cardLink` `:60`). The dashboard opens the Assistant panel and focuses that
  card (`web/src/App.tsx:108-113`, `web/src/lib/push.ts:150`,
  `web/src/store/assistant.ts:168-174`, `NotifiedCard`
  `web/src/components/assistant/panel.tsx:86-110`); a card no longer pending
  shows what became of it (`DecidedCard`, `panel.tsx:117-130`).
- The notification offers **Review…** and **Decline** when the whole
  summary fits and the card is not private (`cards.go:256-259`, `m.Card` at `:258`,
  `web/public/sw.js:58-63`); Decline is decided from the notification
  (`sw.js:67-107`). Approve is only on the card in the panel.
- The Assistant button and the phone tab bar show a dot and "N requests
  waiting" for pending cards (`web/src/components/assistant/button.tsx:11-54`,
  `web/src/components/shell/phone-tab-bar.tsx:70`).
- A card is not an `attention.list` item: the kinds are
  `internal/protocol/attention.go:29-48`, none for a card. A failed card is a
  member event (`card.go:553-561`).

**Rules D adds** (built in D-16, *proposed* "Shared card"):
1. A D card is pushed by today's path with no change of rule: one push per
   card, withdrawn when decided. Regression `TestDailyCardIsPushedOnceAndWithdrawnWhenDecided` (`push`).
2. A D card is an `attention.list` item of new kind `assistant_card`
   (`protocol.AttentionKindAssistantCard`, *proposed*) for its member only,
   listing title, target and expiry, with one button **Open card** that
   goes to `/?assistant=1&card=<id>`. Needs you does not approve: Approve
   stays beside the whole input. `TestDailyCardIsANeedsYouItemOfItsMemberOnly` (`sshd`).
3. Opening the link on a phone with the panel closed opens the panel with
   the card in view and **Approve** reachable with no scroll at 390 wide.
   E2E `daily-card-from-push.spec.ts` (dashboard e2e).
4. A D card whose facts changed (section 6) is moved to `failed` with the
   changed fact named, never left pending until it expires; the panel and Needs
   you show that line. `TestChangedFactFailsTheCardAndSaysWhich` (`assistant`).
5. Expired, withdrawn (New conversation, Assistant off) and restart-failed D
   cards leave a line in the conversation (today's `noteOutcome`,
   `confirm.go:439`) and their Needs you item goes away with the reason
   shown once. `TestDailyCardNeverEndsWithoutALine` (`assistant`), cases:
   expire, reset, off, restart while running.
6. A parked D card (connector turn) cannot exist: D methods are
   `accessTiers`, which R1 refuses in a connector turn.
   `TestConnectorTurnRaisesNoDailyCard` (`assistant`).

### 5. Whole input (ruling 2)

**Today.** Summaries are one line. `truncate` and `firstLine` cut text to
`maxSummaryText` = 120 runes with `…` (`tools.go:1132-1153`); the reason is cut
to 200 runes (`tools.go:886`, `:915`); pushes cut at 240 runes
(`push/need.go:43`). The dashboard also lists every param uncut
(`cards.tsx:63-72`), as raw JSON for non-strings. A connector shows a card
as `FullText`, every field quoted on its own line (`card.go:113-133`).

**D's card payload** (`internal/protocol/daily_card.go`, *proposed*), carried
as one new field on `AssistantConfirmation`:
```go
// on protocol.AssistantConfirmation (protocol/assistant.go:90)
Daily *DailyCard `json:"daily,omitempty"`

type DailyCard struct {
    Title  string      `json:"title"`          // ≤ 120 runes, server-written
    Target DailyTarget `json:"target"`         // what it acts on
    Lines  []DailyLine `json:"lines"`          // ≤ 16 rows
    Body   *DailyBody  `json:"body,omitempty"` // at most one
    Facts  []DailyFact `json:"facts"`          // section 6; also drawn as lines
}
type DailyTarget struct {
    Kind  string `json:"kind"` // run | workspace | question | environment | terminal | memory
    ID    string `json:"id"`
    Label string `json:"label"` // ≤ 120 runes
}
type DailyLine struct {
    Label string `json:"label"` // ≤ 40 runes
    Value string `json:"value"` // ≤ 1,000 runes, whole or refused
}
type DailyBody struct {
    Kind  string     `json:"kind"`            // text | diff | command | table
    Label string     `json:"label"`           // e.g. "Diff of main.go"
    Text  string     `json:"text,omitempty"`  // text, diff, command
    Rows  [][]string `json:"rows,omitempty"`  // table: first row is the header
}
const (
    DailyBodyMaxBytes  = 32 << 10 // whole body, as UTF-8
    DailyBodyMaxLines  = 1000     // text, diff, command
    DailyTableMaxRows  = 200
    DailyTableMaxCells = 8        // per row
)
```
The limits stay under the socket's 64 KiB line (`tools.go:31`) with params
and card both inside one stored row. `c.Summary` stays a one-line
`Title: Target.Label` for push, transcript and `unchanged`.

**Server rule.** The summarizer builds `DailyCard` only from typed params and
the server's reads; `ValidateDailyCard` (*proposed*, same file) refuses a card
whose body or a line is over its limit with `CodeInvalidParams` and the
limit named; nothing is cut. Text is shown as sent (no `oneLine` escaping in
the body; control characters other than `\n` and `\t` are refused).

**Dashboard.** One component `DailyCardBody`
(`web/src/components/assistant/daily-card.tsx`, *proposed*) inside
`ConfirmationCard` when `confirmation.daily` is set, in place of
`paramRows`: title, target, label/value rows, and the body drawn by kind
(`diff` with the existing diff colours, `command` monospace with a copy
button, `table` as a table, `text` pre-wrapped). The body scrolls inside
the card at most 60% of the viewport high; Approve and Decline stay pinned
below it. At 390 wide, rows stack label above value and tables scroll
sideways.

**Tests** (written first): `TestDailyCardRefusesAnOversizeBodyNamingTheLimit`,
`TestDailyCardRefusesAnOversizeLine`, `TestDailyCardKeepsTheBodyByteForByte`,
`TestDailyCardRefusesControlCharacters` (`protocol`);
`TestDailyCardIsBuiltOnlyFromParamsAndServerReads` (`tools`);
`daily-card.test.tsx` (each kind, the 390 layout, Approve visible beside a
1,000-line diff) (`web`).

**Wording.**
- Refusal: `<method>: <field> is <n> bytes; a card shows at most 32768 bytes, whole. Send a smaller change.` (states a limit)
- Refusal: `<method>: <field> has <n> lines; a card shows at most 1000 lines, whole.` (limit)
- Refusal: `<method>: <field> holds a control character at byte <n>; a card shows text as it is sent.`
- Body labels are each part's own.

### 6. Check twice (ruling 3)

**Today.**
- At the card: the summarizer reads the target (`ownedRun`, `tools.go:660`),
  and may pin a version (`c.Shown`, kept on the row as `ShownAt`,
  `assistant_cards.go:36-38`; a reused card must match it, `card.go:248`).
- At run, parked path: `runParked` re-writes the card with `Resummarize`
  and refuses when it reads differently (`unchanged`, `card.go:641-656`;
  R1 adds `Reachable` first, R1 `card.go:620`), `CodeConflict` with both
  texts.
- At run, waiting path: `claim` (`confirm.go:139`), then `unchanged` for
  `run.pause` and `run.resume` (`confirm.go:145-153`).
- At run, every path: the handler's own checks run as the member:
  `registerGuarded` re-reads role and target (`guard.go:96-127`);
  `grantBackstop` matches the running card's method and params
  (`grant_backstop.go:33-40`); typed expectations such as `expected_head`
  on `run.pr.merge` (`internal/sshd/runrepo.go:576`) and the template pin.

**D's helper** (`internal/assistant/tools/daily_facts.go`, *proposed*):
```go
// protocol/daily_card.go
type DailyFact struct {
    Name  string `json:"name"`  // controller | question_version | head | role | branch | workspace_policy | …
    Label string `json:"label"` // what the card shows, e.g. "Head commit"
    Value string `json:"value"` // as read when the card was made
}
// tools/daily_facts.go
type factReader func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error)
var dailyFacts = map[string]factReader{} // filled from init in each D file
// Recheck reads c's facts again and names the first that differs.
func (s *Server) Recheck(ctx context.Context, c protocol.AssistantConfirmation) *protocol.Error
```
- The summarizer calls the method's `factReader` and stores the facts on
  `c.Daily.Facts`, drawn as lines.
- `Recheck` runs after `claim` on both paths: in the approver beside the
  pause/resume check (`confirm.go:145`, condition widened to
  `tools.Rechecks(c.Method)`) and in `unchanged` (`card.go:641`) before the
  summary comparison. A reader error refuses the run.
- The handler still checks the same fact as a typed param where the action
  takes one (`expected_head`, `question_version`, `control_generation` is
  never accepted from the Assistant, `tools.go:354-363`), so a change between
  `Recheck` and the write is refused by the handler.
- A D method with no `dailyFacts` row fails `TestEveryDailyMethodDeclaresItsFacts`.

**Tests** (`assistant` unless named; written first):
`TestEveryDailyMethodDeclaresItsFacts` (`tools`);
`TestRecheckNamesTheChangedFact` (`tools`);
`TestApprovedDailyCardRefusesWhenAFactChangedWhileWaiting`;
`TestParkedDailyCardRefusesWhenAFactChanged`;
`TestRecheckReadErrorRunsNothing`;
`TestDailyCardRunsWhenNoFactChanged`.

**Wording.**
- `Nothing was run: <Label> changed after the card was made. It was <old>; it is now <new>.` (`CodeConflict`; says what happens to a person's request)
- `Nothing was run: <Label> could not be read again: <error>`
