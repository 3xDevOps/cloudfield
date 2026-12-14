# Seams refactor (CLO-212, plan v2 H.3): part list for the builders

Code facts are READ at main `77f8ddec7` and cite `path:line` there. Release 1
(R1) is being built on a branch that is not pushed, so its design
(`clo-212/03-release-1-design.md`, read as a copy) is the only source for its
file set; every R1 path below comes from that design, not from code. Names
marked *proposed* are new; every other name exists today.

## Summary

R1's file set (from its design's "Files." lists, §0.3 shared places and part
texts): `cmd/aether-server/main.go`, `internal/server/server.go`,
`internal/assistant/{assistant,queue,confirm,connector,card}.go`,
`internal/assistant/instructions.md` (R1-a), `internal/sshd/assistant_ask.go`,
`internal/assistant/tools/tools.go` (`accessTiers`, `fields`, `Access`),
`internal/assistant/tools/ops_test.go` (R1-c extends `TestOpsMethodsAreTiered`),
`internal/coordtransport/client.go` (R1-c, R1-m), `internal/grant/decide.go`
(R1-m, `restricted` only), `internal/sshd/audit.go` (R1-d..o `assistantReads`,
R1-i `auditedMethods`), `internal/sshd/handlers.go` (R1-m),
`internal/sshd/{development_stream,github}.go`, new `internal/sshd/{capture_image,server_log,pr_read}.go`,
new `internal/protocol/{capture_image,server_log,pr_read}.go`, `internal/protocol/serverupdate.go`,
`internal/ops/ops.go` (multi-line `Ops`, `.behindAccess()`), `internal/ops/{read,write}.go` (R1-l, R1-m),
new `internal/ops/{files,screens,capture,server_state,pullrequest,team,settings,linear}.go`,
`internal/mcpbridge/{mcpbridge,assistant}.go`, `internal/acphost/project.go`,
`internal/memberhome/home.go`, new `internal/secretscreen`, new `internal/serverlog`,
`internal/serverupdate/check.go` + new `notes.go`, `internal/selfupdate/releasetest`,
`internal/github/{pulls,checklog,mergequeue}.go`, `internal/assistant/eval/{scenario,fake}.go`
+ `testdata/scenarios.json`, new `internal/ops/assistant_list_test.go`, scheduler
and `acpmock` files for R1-b (named by function, not path), the verify skill, and
`docs/{assistant,install,failure-handling}.md`. No `web/` file.

Other open drafts, read with `gh pr view --json files` and `git diff` (read-only):
#2727 touches no seam file. #2728 changes `web/src/components/assistant/panel.tsx`
(hunks at :407-455, outside `Body`) and `states.tsx`. The CLO-177 branches
`cloudfield/clo-177-1a-question-versions`, `-1c-cli-ask` and `-2-focus` change
`tools/tools.go` (a new refusal in `dispatch`, not the `tiers` map),
`tools/ops_test.go` (the `attentionCaller` fixture at :59-62, not the params map),
`coordtransport/client.go` (not `ConfirmedMethods`), `sshd/audit.go`
(`auditedMethods` :85-89 and a new `questionAuditMethods`), `panel.tsx` (`Body`
:173-223, adds `<AssistantDecisions />` in both branches) and `web/src/lib/api.ts`
(`questionAnswer` near :812, a type import near :177).

| Seam | What moves | Files touched | Lines code / tests / fixtures | Needed by (H.2) | Buildable now? |
|---|---|---|---|---|---|
| S1 method table (Go) | Per-method facts from 8 lists today + 2 R1 lists into one leaf table; old lists derived | new `internal/assistant/methods/` (*proposed*); `internal/assistant/tools/{tools,act}.go`; `internal/coordtransport/client.go`; `internal/grant/decide.go`; `internal/sshd/audit.go` | 450 / 250 / 120 | W-17, C-04, D-01, D-02, D-04..D-08, T-08 | after R1: tools.go, client.go, decide.go, audit.go are R1 files, and `accessTiers`/`fields` exist only after R1 |
| S1 ops list | `Ops` concat to per-file registration | `internal/ops/ops.go` and the 11 files holding `*Ops` slices | 60 / 40 / 0 | every track adding an op | after R1: ops.go (R1-c rewrites :405), read.go, write.go |
| S1 confirmed fixtures | `params`/`want` maps of `TestEveryConfirmedMethodHasItsOwnSummary` to per-track test files | `internal/assistant/tools/ops_test.go` → new `confirmed_*_test.go` | 0 / 150 moved / 0 | every track adding a confirmed method | after R1: ops_test.go (R1-c, R1-m) |
| S1 dashboard actions | `toolMethods`, `readTools`, `phrases`, `target` special cases to per-track TS files | `web/src/lib/assistant-actions.ts`; new `web/src/lib/assistant-tools/` (*proposed*) | 200 moved + 40 / 60 / 0 | D-01..D-08, X-06, M-11 (inferred: each adds a tool row) | **yes**: no R1, onboarding or CLO-177 file |
| S2 conditions | Question pass path out of `Decide` into a condition file; dispatch as a table | `internal/grant/decide.go`; new `internal/grant/answer_questions.go` (*proposed*) | 250 / 120 / 0 | C-05, C-06, C-17..C-21, X-09 | after R1: decide.go (R1-m edits `restricted` :96-100 only; S2 edits :180-262, disjoint hunks) |
| S3 gate list | `approver` closure's pass order into named gates | `internal/assistant/confirm.go`; new `internal/assistant/gates.go` (*proposed*) | 220 / 120 / 0 | W-12, M-07, C-10 | after R1: confirm.go (R1-c adds the outside-read mark in the same code) |
| S4 standing sections | `statePack` body into registered sections with byte budgets | `internal/assistant/statepack.go`; new `internal/assistant/statepack_sections.go` (*proposed*) | 150 / 100 / 40 | W-11, M-03 | **yes**: no R1 file |
| S5 panel slots | `Body` sections into named slots | `web/src/components/assistant/panel.tsx`; new `web/src/components/assistant/slots.tsx` (*proposed*) | 180 / 80 / 0 | M-11, C-12, every panel part (H.5 chain 4) | yes for R1; held by #2728 (H.7) and overlaps the CLO-177 `-2-focus` hunks in `Body` |
| S6 client calls | `call` exported | `web/src/lib/api.ts` (:417) | 2 / 0 / 0 | every track's client methods (H.4) | **yes**: CLO-177 edits api.ts elsewhere (near :177, :812) |
| S7 settings lists | `CategoryID` and `Gates` one member per line | `web/src/routes/settings/registry.ts` (:5, :7) | 40 / 0 / 0 | X-04, M-08, M-09, C-13, C-14 | **yes**: no other open change touches it |
| S8 instructions | One embedded file → directory, one file per track | `internal/assistant/instructions.go`, `instructions.md` → new `internal/assistant/instructions/` | 15 + 398 moved / 10 / 0 | T-08, every track's prompt text | after R1: R1-a edits `instructions.md:3-5, 16-17` |

## Parts

### S1 method table

**Today: the lists that hold a fact about a method.**

| # | List | Fact it holds |
|---|---|---|
| 1 | `tiers` `internal/assistant/tools/tools.go:44-113` (`map[string]string`, 66 rows, 23 `tierConfirmed`) | the Assistant may call it, and its tier; `Reversible` :117 and `allowedMethods` :1257-1264 read it |
| 2 | `actSummaries` `internal/assistant/tools/act.go:18-53` (`map[string]summarizer`, 17 rows) plus the `switch` in `summarize` `tools.go:519-567` (10 methods) | how its card is written |
| 3 | `ConfirmedMethods` `internal/coordtransport/client.go:40-45` (`[]string`, 27) | the client waits `callConfirmedTimeout` (:68) |
| 4 | `RuleMethods` `internal/grant/decide.go:92` (`[]string`, 4) | an approval rule or auto-approval may pass it (`confirm.go:34`, `decide.go:194`) |
| 5 | `restricted` `decide.go:96-100` (11) | no grant passes it (`Capability` :141, `Unattended` :389-390) |
| 6 | `ungranted` `decide.go:103` (1) | it acts but no capability names it (`Acts` :153-156) |
| 7 | `capabilities` `decide.go:105-123` (`map[string]store.GrantCapability`, 17) | the grant capability it needs |
| 8 | `assistantReads` `internal/sshd/audit.go:94-99` (`map[string]bool`, 4; two are not in `tiers`: `grant.get`, `ceiling.get`) | an Assistant call of it is not audited (:155-158) |
| R1 | `accessTiers` beside `tiers` (R1-c, design §1.2) | tier while `assistant-access` is on |
| R1 | `fields` beside `accessTiers` (R1-c, design §1.5) | result fields kept by the screen |

Smaller per-method facts in code, moved into the row as well: `accountFields`
`tools.go:1194-1199`; the lease-refused slice `tools.go:355`; the followed
methods `tools.go:500-517`; the confirmed watch→`act.message` case
`decide.go:145-147`. Kept outside the table: `released` `decide.go:127`
(a capability fact, owned by C1), and `connectorMethodScopes`
(`internal/sshd/connector_scope.go:40`, connector surface, not the Assistant).

Also hand-kept and in scope: `Ops` `internal/ops/ops.go:405`
(`slices.Concat` of 12 slices, one per file: `read.go:80`, `launch.go:163`,
`changes.go:20`, `write.go:108`, `write.go:138`, `act.go:40`, `pr.go:30`,
`memory.go:26`, `watch.go:41`, `ask.go:24`, `assistant.go:35`, `preference.go:26`);
`toolMethods` `web/src/lib/assistant-actions.ts:49-71`, `readTools` :79-100,
`phrases` :637-680 and the tool cases in `target` :187-208; the `params` (:85-115)
and `want` (:116-141) maps of `TestEveryConfirmedMethodHasItsOwnSummary`
`internal/assistant/tools/ops_test.go:84-174`.

**After.** Package `internal/assistant/methods` (*proposed*), importing only
`internal/protocol` and `internal/store` (both already in `coordtransport`'s
dependencies: RAN `go list -deps ./internal/coordtransport`). Type `Row`
(*proposed*) with `Name`, `Tier` (`Read|Reversible|Confirmed`), `Access bool`
(R1's switch), `Fields []string`, `WaitsForCard bool`, `Rule bool`,
`Restricted bool`, `Acts bool`, `Capability store.GrantCapability`,
`AuditedRead bool`, `AccountFields []string`, `NoLease bool`, `Follows bool`.
`register(Row)` (*proposed*) panics on a duplicate, as `registerMethod` does
(`internal/sshd/control.go:351-361`). Rows live in per-track files inside the
leaf package, registered from `init`: `core.go` (today's 66 rows plus
`grant.get`/`ceiling.get` as audit-only rows), `reads.go` (R1's rows), and later
`wake.go`, `carry.go`, `daily.go`, `team.go` (*proposed*). Rows sit in the leaf,
not in each consumer, so `coordtransport` and `grant` see every row by
importing one package.

Derived, each a one-line function or `init` fill in its current package so
callers keep their names: `tiers`/`accessTiers` (tools), `ConfirmedMethods`
(coordtransport, sorted), `RuleMethods`, `restricted`, `ungranted`,
`capabilities` (grant), `assistantReads` (sshd), `accountFields`.
Card writers stay in `tools` (they need `*Server`): `actSummaries` becomes the
only map, filled by `registerSummary(method, summarizer)` (*proposed*) from
`init` in per-track files; the `summarize` switch cases move into it. A track
adds one row file in `methods/` and one summary file in `tools/` and edits
neither another track's file nor `dispatch`.

Ops: `registerOps(...Op)` (*proposed*) from an `init` in each of the 12 files;
`Ops` sorted by name. Order is not observable: go-sdk v1.7.0 lists tools
sorted (READ, `mcp/features.go:103`), and the other readers of `Ops` test
membership (`internal/assistant/instructions_test.go`, `internal/assistant/eval/fake.go:156`).

Fixtures: the two maps split into `confirmed_core_test.go` (today's 23) and a
file per track, each filling the maps from `init` in a `_test.go` file;
`TestEveryConfirmedMethodHasItsOwnSummary` keeps its body.

Dashboard: `web/src/lib/assistant-tools/` (*proposed*) with `core.ts` holding
today's rows as one `ToolRow` (*proposed*: `methods`, `read?: [noun, plural]`,
`phrase?`, `target?`) per tool, and `index.ts` importing each track file in
its own blank-line group and building the three maps
`assistant-actions.ts` reads today. A track adds a file and one import line.

**Pin.** Commit 1 adds `TestTodaysMethodFactsHold` (*proposed*) in
`internal/assistant/tools/methods_facts_test.go` and
`internal/assistant/tools/testdata/method-facts.json` (*proposed*), generated
once from the hand lists on main after R1 merges (not from `77f8ddec7`: R1
adds rows to `tiers`-side lists, `ConfirmedMethods` and `restricted`). One JSON
row per method name in the union of the lists: tier, access tier, fields,
in `ConfirmedMethods`, in `RuleMethods`, `grant.Capability(m, false)` and
`(m, true)`, `grant.Acts(m)`, has a summarizer. The test asserts every golden
row still holds; rows not in the golden are allowed, so later tracks never
edit the fixture and a change to an existing fact shows as a fixture edit.
`assistantReads` is unexported, so `internal/sshd/audit_facts_test.go`
(*proposed*) reads the same file by relative path and checks its column. Ops:
`TestTodaysOpsHold` (*proposed*) in `internal/ops` compares name, tier, scope
and methods of every op against `internal/ops/testdata/ops.json` (*proposed*),
same superset rule. Commit 1 passes on the hand lists; every later commit
passes it unchanged. Dashboard: `assistant-actions.test.ts` gains
"keeps today's tool rows", comparing `toolMethod`, `readNoun`,
`isKnownAction` and `actionSummary` for every tool named today against a
literal table captured before the split (`web/src/lib/assistant-tools/today.test-fixture.ts`, *proposed*).

**Parts and order.**
1. S1-a (now, PR A): dashboard rows to `assistant-tools/` with its pin test.
2. S1-b: golden facts and ops fixtures plus the two tests, on the hand lists.
3. S1-c: leaf package with `core.go`/`reads.go`; tools and grant derive their lists.
4. S1-d: coordtransport and sshd derive theirs.
5. S1-e: summary registration; `summarize` switch emptied into per-file summaries.
6. S1-f: ops registration; confirmed-fixture split.

**Risk.** High tier in H.1's terms: the lists decide who may pass a call. The
facts test is the guard; a second reviewer reads S1-c/S1-d. `coordtransport`
is client code: run `make vet-client`. Package `init` order inside `methods`
does not matter because derived lists are built lazily or sorted.

### S2 grant conditions

**Today.** `Decide` `internal/grant/decide.go:180-262`: the rule shortcut
(:194-196), the resume-of-an-ended-session capability (:197-200), a `switch`
of refusals (:201-212), then the pass path written for `question.answer`
(:213-261: decode `QuestionAnswerParams`, option checks, question state,
session ownership, `DelegateAuthority`, `Holds`, `NeedKey`).

**After.** `type condition func(ctx context.Context, d *Decider, c Call, capability store.GrantCapability) (Decision, error)`
and `conditions map[store.GrantCapability]condition` (*proposed*), filled from
`init` in one file per capability; today one row, `store.CapAnswerQuestions` →
`answerQuestion` in `internal/grant/answer_questions.go` (*proposed*, the body
of :213-261 moved unchanged). The refusal `switch` becomes an ordered
`[]check` (*proposed*, each `{name, func(Call, capability) (Decision, bool)}`),
so W-12 inserts its wake-door check by name and X-09 adds a condition file.
A released capability with no condition answers `rules("no condition passes " + …)`
(*proposed* wording), unreachable today because `released` holds only
`CapAnswerQuestions`.

**Pin.** Existing `internal/grant/decide_test.go` (`TestDecideComposition` :113,
`TestDecideWithoutGrantsIsTodaysCheck` :220, `TestDecideUnattended` :272,
`TestResumeOfAnEndedSessionNeedsTheLaunchCapability` :367 and three more) and
`internal/assistant/grant_test.go`, `unattended_test.go` run unchanged. Add
`TestDecideCheckOrder` (*proposed*) asserting the check names in order, and
`TestEveryReleasedCapabilityHasACondition` (*proposed*).

**Order.** S2-a move the pass path (pure move); S2-b checks as a list. **Risk:**
high (who may act); second reviewer.

### S3 gate list

**Today.** `approver` `internal/assistant/confirm.go:54-169`: connector origin
(`liveOrigin` :62, `connector.go:106`), grant decision (`authority` :68,
`connector.go:314`), then `switch d.Kind` :73-83: `Pass` → `approveByGrant`
(:263); `Rules` → `approveByRule` (`rules.go:31`) then `autoApprove` (:238-259,
`autoApprovable` :33-35, `carriesPreference` `preference.go:468`); `Refuse`.
Then the card (`raise` :90), queue record (:95), wait (:114-133), `claim`
(:139), the pause/resume `unchanged` check (:145-153), `noteAction` (:157), `hold` (:166).
R1-c adds the outside-read mark ahead of rule, auto-approval and grant.

**After.** `type gate struct{ name string; pass func(ctx, conv context.Context, s *Service, m *member, c *protocol.AssistantConfirmation, g gateInput) (bool, error) }`
and `var passGates = []gate{…}` (*proposed*) in `internal/assistant/gates.go`,
in today's order with R1's mark in place: `outside-read` (R1), `grant`,
`rule`, `auto-approval`. A second list `afterApproval` (*proposed*) holds
`claim` and `unchanged`. Each gate's body stays in its file (`rules.go`,
`confirm.go`, R1's file); W, M and C1 each add a gate file and one line in
`passGates`, in the merge order H.4 sets.

**Pin.** All 19 tests of `confirm_test.go` and those of `rules_test.go`,
`unattended_test.go`, `connector_test.go` unchanged, plus `TestPassGateOrder`
(*proposed*) comparing the names with a literal list.

**Order.** One part after S2 (the grant gate calls `Decide`). **Risk:** high; second reviewer.

### S4 standing sections

**Today.** `statePack` `internal/assistant/statepack.go:71-174` writes six
blocks in one function: batch header :80-81, events :83-99, questions
:101-125, sessions :127-138, grants :140-171, budget line :172. Its only
callers are `BuildStatePack` :48 and `statepack_test.go`; nothing outside the
package calls `BuildStatePack` (READ, grep at `77f8ddec7`).

**After.** `type section struct{ name string; budget int; write func(b *packWriter, s *store.WakeState, now time.Time) }`
and `var sections = []section{…}` (*proposed*) in
`internal/assistant/statepack_sections.go`, one entry per block above.
`packWriter` (*proposed*) carries `fact`/`untrusted` and the shared `questions`/`runs`
collected by events. A section over its budget ends with one fact line
naming the section and the bytes cut (*proposed*). W-11 and M-03 add a
section file and one entry.

**Pin.** `TestStatePackSectionsKeepTodaysText` (*proposed*): the fixture of
`statepack_test.go` (batch, events, questions, runs, grants) rendered before
the split into `internal/assistant/testdata/statepack-sections.golden`
(*proposed*), one block per section name; after the split each of today's six
sections renders byte-equal; new sections are not compared. Existing
`TestStatePackKeepsAgentTextUntrusted` :119 and `TestStatePackFacts` :166 run
unchanged. Budgets are set above the fixture's sizes.

**Order.** Golden first, then the split. **Risk:** normal; no production caller.

### S5 panel slots

**Today.** `Body` `web/src/components/assistant/panel.tsx:146-244` is one tree
with two branches: setup (:173-188: `DecidedCard`, cards, queued prompts,
`AutoApproveConfirm`, `AssistantSetup`) and the rest (:190-243: `DecidedCard`,
`AssistantFailed`, refused stream, `AutoApproveLine`, expired notice,
`Transcript` or `EmptyConversation`, connection line, `ApprovalChoice`,
`AutoApproveConfirm`, `AutoApproveSuggestion`, `AssistantComposer` with its dock).

**After.** `web/src/components/assistant/slots.tsx` (*proposed*) exports
`top`, `belowConversation` and `dock` arrays of `{ id, Component }`, one
blank-line group per track, and `<Slot name>` rendering them in order.
Today's elements become the first group (`DecidedCard` in `top`, etc.).
CLO-177's `<AssistantDecisions />` becomes one `top` entry instead of two
inline insertions. A track ships its component file and one entry line.

**Pin.** `panel-slots.test.tsx` (*proposed*): renders the panel in setup,
failed, empty and with-rows states from fixed store states and asserts that
today's elements (by role/text) appear in today's order as a subsequence.
`assistant.test.tsx` runs unchanged.

**Order.** After #2728 merges; rebase onto CLO-177 `-2-focus` if it merged
first. **Risk:** normal; layout regressions show in e2e.

### S6 client calls

**Today.** `async function call<T>(…)` `web/src/lib/api.ts:417-432`, private;
`export const api = {` :606 … `}` :1389; `export type Api = typeof api` :1391
is imported by test fakes (e.g. `web/src/components/agents/agent-setup.test.tsx`).

**After.** `export async function call<T>` (one word). New tracks write
`web/src/lib/api/<track>.ts` (*proposed* directory) exporting their own
object (e.g. `memoryApi`) that calls `call`; `api` and `Api` stay as they
are. No empty track files are created now.

**Pin.** `bun run typecheck`; no runtime change. **Order/risk:** one commit, none.

### S7 settings lists

**Today.** `web/src/routes/settings/registry.ts:5` `export type CategoryID = 'general' | … | 'remote-access'`
(14 members on one line) and :7 `export type Gates = { cap: …; branchPrefix: boolean }`
(9 fields on one line). `categories` :28-42 and `entries` :46-88 are already
one item per line.

**After.** One member per line in both, in today's order; tracks append in
their own blank-line group. **Pin:** `bun run typecheck`. **Risk:** none (types only).

### S8 instructions

**Today.** `internal/assistant/instructions.go:8-9`
`//go:embed instructions.md` → `var Instructions string`; 398 lines with
`##` sections at :7, :19, :98, :136, :166, :223, :332, :361 (`### Tools that may
exist` :63). Readers: `assistant.go:525` (writes AGENTS.md and CLAUDE.md),
`internal/assistant/eval/run.go:107`, `instructions_test.go:40`.

**After.** `internal/assistant/instructions/` with files split at today's
`##` headings, numbered with gaps (`10-cloudfield.md`, `20-tools.md`,
`30-session-state.md`, `40-where.md`, `50-brief.md`, `60-playbooks.md`,
`70-rules.md`, `80-preferences.md`, *proposed*); `//go:embed instructions/*.md`
into an `embed.FS`, joined in name order into `Instructions` at `init`.
A track adds its own numbered file.

**Pin.** The split commit is a pure move: `cat instructions/*.md | cmp - <(git show HEAD~1:internal/assistant/instructions.md)`
in the PR transcript, and `TestInstructionsJoinToOneText` (*proposed*)
checking the joined text starts with `# Cloudfield assistant` and holds every
heading once. `TestInstructionsNameOnlyToolsThatExistOrAreMarkedOptional`
runs unchanged. A lasting hash test is not proposed: every later prompt edit would break it.

**Order/risk.** After R1-a. Normal; H.3 asks the instruction eval to re-run per release.

## Order and pull requests

Two pull requests instead of one:

1. **PR A, now** (`refactor(assistant): give each track its own file for actions and wake facts`,
   *proposed*; scope `assistant` because it spans server and dashboard):
   S1-a, S4, S6, S7. About 650 lines (300 of them moves). It touches
   `web/src/lib/assistant-actions.ts`, new `web/src/lib/assistant-tools/`,
   `internal/assistant/statepack.go` + new section file and golden,
   `web/src/lib/api.ts:417`, `web/src/routes/settings/registry.ts:5,7`.
   **Exposure for R1: none.** No file is in R1's set; R1 rebases over no line.
   Exposure elsewhere: CLO-177 `-1c`/`-2-focus` edit `api.ts` at other lines
   (clean merge expected).
2. **PR B, after R1 merges** (`refactor(assistant): …`, the plan's PR): S1-b..f,
   S2, S3, S8, and S5 if #2728 has merged (else S5 follows as its own small
   pull request when it does). About 2,200 lines with S5, 1,950 without
   (S8 is 400 of moves).

Total about 2,850 diff lines against the plan's 2,000; about 1,000 are moved
lines (instructions, dashboard rows, the confirmed fixtures, the question pass
path), so new code and tests stay near 1,850.

## Checks

| Part | Local check |
|---|---|
| S1-a | from `web/`: `bun run typecheck`; `bun run test src/lib/assistant-actions.test.ts src/components/assistant/action-history.test.tsx src/components/assistant/action-cards.test.tsx` |
| S1-b..e | `go test ./internal/assistant/tools/ ./internal/assistant/methods/ ./internal/grant/ ./internal/coordtransport/ -run .`; `go test ./internal/sshd/ -run 'Audit'`; `go test ./internal/assistant/ -run 'Confirm|Approver|Rule|Unattended|Connector'`; `make vet-client` |
| S1-f | `go test ./internal/ops/ ./internal/assistant/tools/ -run .`; `go test ./internal/assistant/ -run TestInstructions` |
| S2 | `go test ./internal/grant/ -run .`; `go test ./internal/assistant/ -run 'Grant|Unattended|Approver'` |
| S3 | `go test ./internal/assistant/ -run 'Confirm|Approver|Rule|AutoApproval|Connector|Unattended|Gate'` |
| S4 | `go test ./internal/assistant/ -run StatePack` |
| S5 | `bun run typecheck`; `bun run test src/components/assistant/` |
| S6, S7 | `bun run typecheck`; S7 also `bun run test src/routes/settings/` |
| S8 | `go test ./internal/assistant/ -run TestInstructions`; the instruction eval locally (`internal/assistant/eval`, never in CI) |
| each PR | `make fmt-check`, `make vet`, `make lint` (with `GOLANGCI_LINT_CACHE=/aether-cache/golangci-lint`), `-race` on touched Go packages |

Dashboard end-to-end: S1-a changes how action rows are named, so
`web/e2e/assistant-journeys.spec.ts`, `assistant-journeys.mobile.spec.ts`,
`assistant-auto-approve.spec.ts` and `assistant-approval-rules(.mobile).spec.ts`
are the affected specs (the merge queue runs them). S5 affects every
`web/e2e/assistant-*.spec.ts`. S4, S6, S7, S8 and the Go parts of S1-S3
affect no spec.

## Not verified

- R1's file set comes from its design only; the R1 branch is not pushed.
  R1-b and R1-l name no "Files." list: their paths here come from the text
  (§0.3 for `internal/ops/team.go`, R1-l's `runRow` in `internal/ops/read.go`).
  Whether R1's builders add rows for R1's 11 tools to
  `web/src/lib/assistant-actions.ts` is not in the design; if they do, S1-a
  in PR A changes their target file to `assistant-tools/`.
- The "two more lists that R1 adds" are taken as `accessTiers` and `fields`
  (design §0.3). The design does not say where the canned replies of
  `TestEveryStringOfANewReadIsScreened` live.
- CLO-177 files come from three `origin/cloudfield/clo-177-*` branches as of
  2026-12-14; other CLO-177 branches are review branches and were not diffed.
- Line counts are estimates from the code read, not from a build.
- No test was run; nothing here was compiled. go-sdk's sorted tool list is
  READ in the module cache (`go-sdk@v1.7.0/mcp/features.go:103`), not RAN.
- e2e spec impact is inferred from spec names, not from reading each spec.
