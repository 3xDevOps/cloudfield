## Screen requests

Parts M-11a (release M1 "Memory and rules"), M-11b and M-12 (release M2
"Screens") of release M (plan H.2, table "M Memory and screens";
plan sections B.5, C.3, C.4, E.3, F.1 to F.4, H.4, H.7, J). Code facts are
from `main` at `77f8ddec7` unless marked "proof" (`cloudfield/clo-177-proof`
at `67e9cf3ef`, whose base is `d4f45203d`). Every `file:line` below was opened
for this section.

Shared words used below:
- *Proposal*: a question row with source `assistant` (from `decide`) or
  `member` (from T-05's `ask_person`) and no session.
- *Session question*: a question row a session asked (sources `ask`,
  `report`, `needs-input`), as today.

### Corrections to the plan's citations

- The plan lists `answered_device` as a new column (F.3). It exists since v132:
  `internal/store/migrate.go:3100`, written by `CloseQuestion`
  (`internal/store/questions.go:326-327`) and the dismissal
  (`:478`). M-12 only exposes it and adds `answered_door` (below).
- The plan's `source (session | assistant | member)` collides with the
  existing column `source TEXT NOT NULL CHECK (source IN ('ask', 'report',
  'needs-input'))` (`internal/store/migrate.go:3085`), which
  `AttentionQuestion.Source` already sends (proof
  `internal/protocol/attention.go:117`). Decision: keep the one column and
  widen its enum to `ask | report | needs-input | assistant | member`. The
  three session values together are "session". One field, no rename, and old
  rows need no rewrite.
- The plan says "the table and the two tables keyed by it are rebuilt" (F.3).
  Only `questions` changes shape. `question_versions` and `question_keys`
  (proof `internal/store/migrate.go:3653-3674`) keep `run_id NOT NULL`,
  because a proposal never has a second version and never takes an ask key.
  They are left alone; the rebuild runs with foreign keys off and ends with
  `PRAGMA foreign_key_check` (`internal/store/migrate.go:3753-3758`).

---

### M-11a The present envelope, the rule kind and the screen item (M1)

M-11 is built in two parts. M-11a (M1) holds the
`assistant.present` envelope and `present_requests`, idempotency, the hour
limit, subject reach, the tool `aether_present` offered with the one kind
`rule`, the `screen` conversation item with screen kinds `rule` (the rule
chip) and `memory` (M-04's memory-write chip), `ScreenStep` and the rule chip
component. M-11b (M2, the next part) adds the kinds `recommend`, `order` and
`open`, the client `kinds` declaration and the update row. Nothing in M-11a
needs M-11b.

In M1 a client that does not know the `screen` item kind skips it (unknown
kinds are skipped, `internal/acphost/items.go:14-15`); the rule or entry is
saved either way. The update row arrives with M-11b.

#### 1. Rule the part adds

The Assistant shows the person a screen only through one typed operation,
`present`. The server checks every reference against the member's own access,
derives audience, priority and allowed actions itself, and the app draws the
screen from coded components. In M1 the one kind is `rule`; the server also
writes a `screen` item for each memory write the Assistant makes.

#### 2. Today

- **The Assistant's tools.** Tiers are one hand-kept map
  (`internal/assistant/tools/tools.go:44-113`); dispatch looks a method up
  there and refuses any other (`:238-244`). `assistant.remember` is
  `tierReversible` (`:103`) and has no control-channel handler: the
  Assistant service intercepts it in `preferenceCaller.Call`
  (`internal/assistant/preference.go:60-87`), which sits in the caller chain
  built at `internal/assistant/assistant.go:563`. `present` follows this
  precedent.
- **No connector scope.** An op with `Scope == ""` is never offered to a
  connector: `RegisterConnector` filters `o.Scope != "" && granted(o.Scope)`
  (`internal/ops/ops.go:410-412`); `RegisterAssistant` offers every op with a
  tier (`:415-417`). The `Op` field says "empty means no connector does"
  (`:186-188`). On the server side, "A connector may call no method missing
  here" (`internal/sshd/connector_scope.go:34-38`). Verified as the plan
  states (`ops.go:405-417`).
- **Tool names and descriptions.** Ops are named `aether_<name>`
  (`internal/ops/preference.go:27-40`); the Assistant's description is
  prefixed by tier (`internal/ops/ops.go:389-402`).
- **The quote check** a `rule` relies on is `quoted(message, text)`
  (`internal/assistant/preference.go:306`), which reads the person's current
  prompt from the live session (`:50-57`).
- **Conversation log and unknown kinds.** `acphost.Kind` says "Clients switch
  on it; unknown kinds must be skipped, not rejected"
  (`internal/acphost/items.go:14-15`); kinds are listed at `:18-36`; `Item`
  carries one payload field per kind (`:68-103`). The dashboard's row builder
  switches on `item.kind` with no default branch
  (`web/src/store/session-rows.ts:247`), and the wire types say "Clients skip
  item kinds they do not know" (`web/src/lib/session-types.ts:1-2`). The
  Assistant service appends server-written items to the member's log with or
  without a live session (`internal/assistant/notice.go:101-146`,
  `internal/acphost/session.go:692-696`).

#### 3. Design

##### 3.1 Where `present` registers

- **S1 method table row** (after the seams), from M's own file
  `internal/assistant/tools/rows_present.go`:
  method `assistant.present`, tier `reversible`, `Switch: "memory"`, class `plain` (C.3), no
  connector scope, wake door `pass` (W-12: it only shows things to the
  person), context-level read entry: none (it is a write; it reads nothing
  that lowers the level).
- **Op** in a new file `internal/ops/present.go`:
  `opOf("aether_present", "Show a screen", "", false, ...)`
  `.offer(TierReversible).calling(protocol.MethodAssistantPresent)`.
  Scope `""`, so `RegisterConnector` never lists it. The op's description
  and schema depend on the switches: with `-assistant-memory` on and
  `-assistant-screens` off it offers only `rule` (the M1 text in 3.7); with
  both on, all five kinds (the M2 text, M-11b 3.5). `-assistant-screens`
  takes effect only while `-assistant-memory` is on.
- **Handler**: `presentCaller` in a new file
  `internal/assistant/present.go`, wrapped around `preferenceCaller` at
  `internal/assistant/assistant.go:563` (one-line edit, or W's caller hook if
  W leaves one; H.4 says W owns `assistant.go`). There is no control-channel
  method `assistant.present`: no person client, connector or session can call
  it, only the Assistant's tool socket.
- **Checks and storage**: a new package `internal/present` (service + store
  interface), called by `presentCaller` with the member's own `tools.Caller`
  for every access read, so each reference is checked by the same handlers a
  person's own read uses.
- **Before the seams land**: add `protocol.MethodAssistantPresent:
  tierReversible` to `tools.go:44-113` in M's own blank-line group (H.3
  convention) and the op to `ops.Ops` (`internal/ops/ops.go:405`).
- **Grant class**: `assistant.present` changes state and no capability names
  it, so it is listed in `ungranted` (`internal/grant/decide.go:102-103`),
  which `grant.Acts` reads (`:152-155`); the S1 row carries the same class
  once S1 lands.

##### 3.2 Protocol types (`internal/protocol/present.go`, new)

```go
const MethodAssistantPresent = "assistant.present"

const PresentVersion = 1

// Kinds. M-11a accepts only PresentRule; M-11b and M-12 add the rest.
const (
	PresentRecommend = "recommend"
	PresentDecide    = "decide"
	PresentOrder     = "order"
	PresentRule      = "rule"
	PresentOpen      = "open"
)

// States of a request.
const (
	PresentShown   = "shown"   // drawn now: in Needs you, or in the conversation the person has open
	PresentParked  = "parked"  // valid and stored; drawn when the person next opens the Assistant
	PresentRefused = "refused" // not stored as shown; Reason says why and Limit names the limit
)

// Limits (F.4); each refusal names the one it hit.
const (
	PresentMaxKeyBytes         = 128
	PresentMaxReasonBytes      = 512
	PresentMaxBodyBytes        = 16 << 10
	PresentMaxOpenDecide       = 3  // open proposals with source assistant, per member, all workspaces
	PresentMaxOrderItems       = 8
	PresentMinOptions          = 2
	PresentMaxOptions          = 4
	PresentMaxOptionPictures   = 4  // = CoordMaxOptionPictures (proof internal/protocol/question.go:159)
	PresentMaxEvidence         = 8
	PresentMaxPerHour          = 20 // per member, rolling hour
	PresentMaxLineBytes        = 160 // an order line
	PresentMaxConsequenceBytes = 256
	PresentMaxLabelBytes       = 64  // an open button's label
)

type PresentParams struct {
	V       int             `json:"v"`
	Kind    string          `json:"kind"`
	Key     string          `json:"key"`
	Subject PresentSubject  `json:"subject"`
	Reason  string          `json:"reason"`
	Body    json.RawMessage `json:"body"`
}

// PresentSubject is what the screen is about. Questions and pull requests
// are named in the body, which the per-kind checks read; two fields here
// keep the tool inside its byte share (3.7).
type PresentSubject struct {
	Workspace string `json:"workspace"`
	Run       string `json:"run,omitempty"`
}

type PresentResult struct {
	RequestID  string             `json:"request_id"`
	State      string             `json:"state"`
	Reason     string             `json:"reason,omitempty"`      // the refusal, worded for the model
	Limit      string             `json:"limit,omitempty"`       // e.g. "decide_open", "per_hour", "order_items"
	QuestionID string             `json:"question_id,omitempty"` // decide: the new row
	Rule       *PresentRuleResult `json:"rule,omitempty"`        // rule: M-07's result (rule_id, enforcement, sentence)
}
```

The kind constants, limits and envelope are M-11a's. `PresentRuleBody` and
`PresentRuleResult` are M-07's types (`internal/protocol/member_rule.go`),
passed through whole. `PresentRecommendBody`, `PresentOrderBody`,
`PresentOpenBody` and `PresentTarget` are M-11b's (M-11b 3.1).
`PresentDecideBody`, `PresentOption` and `OptionAction` are M-12's.

Decoding uses `decodeLaunchParams`-style strict decoding (refuses unknown
fields; `internal/sshd/control.go:383-386`): a request that names
`audience`, `priority`, `urgency`, `in_person`, `deadline`, `default` or any
other field the server derives is refused as `invalid params`.

##### 3.3 The table (`internal/store/present.go`, migration provisional, step 3 of the store section's migration list)

```sql
CREATE TABLE present_requests (
	id               TEXT PRIMARY KEY,                       -- 'prs-…'
	member_id        TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
	workspace_id     TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	kind             TEXT NOT NULL CHECK (kind IN ('recommend', 'decide', 'order', 'rule', 'open')),
	idempotency_key  TEXT NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 128),
	payload_hash     TEXT NOT NULL,                          -- sha256 of the canonical JSON of {v, kind, subject, reason, body}
	subject          TEXT NOT NULL,                          -- JSON as accepted
	reason           TEXT NOT NULL,
	body             TEXT NOT NULL,                          -- JSON as accepted, with server-resolved pictures
	state            TEXT NOT NULL CHECK (state IN ('shown', 'parked', 'refused', 'withdrawn', 'closed')),  -- parked rule: waits for Save rule
	refusal          TEXT NOT NULL DEFAULT '',
	refusal_limit    TEXT NOT NULL DEFAULT '',
	question_id      TEXT,                                   -- decide: its row; recommend: its target
	origin           TEXT NOT NULL CHECK (origin IN ('conversation', 'wake')),
	context_level    TEXT NOT NULL CHECK (context_level IN ('person', 'server', 'own', 'team', 'outside')),
	item_seq         INTEGER,                                -- the screen item written for it
	created_at       INTEGER NOT NULL,
	closed_at        INTEGER,
	UNIQUE (member_id, idempotency_key),
	CHECK ((state = 'refused') = (refusal <> ''))
);
CREATE INDEX idx_present_requests_hour ON present_requests(member_id, created_at);
```

The `kind` CHECK holds all five kinds from M1, so M2 adds no migration here.

- `question_id` has no foreign key, so M-12's rebuild of `questions` needs no
  change here.
- **Idempotency**: `(member_id, idempotency_key)`. A repeat with the same
  `payload_hash` returns the stored result, whatever its state, with no new
  checks and no new item. A repeat with another hash is refused
  `CodeConflict`: "present: key K was used for another request; use a new key
  for a new request". That refusal is not stored. A stored refusal is final
  for its key (decided so a retry under the same key always gets the same
  answer; the refusal says to change the request and use a new key).
- **The hour limit** counts rows of the member with `created_at` in the last
  hour, except rows refused by the hour limit itself.

##### 3.4 Order of checks (`internal/present/present.go`, `Service.Present`)

Each step refuses with the reason shown in the wording list and stops.

1. **Release switches** (M-14a, M-14b own them and their texts): the server
   options `-assistant-memory` (feature `assistant-memory`) and
   `-assistant-screens` (feature `assistant-screens`), each default off.
   With `-assistant-memory` off, `aether_present` is not in the Assistant's
   tool list, and a call that still arrives is refused `CodeUnavailable`
   "`assistant.present`: screen requests are not switched on on this
   server", stored nothing. With `-assistant-screens` off, a kind other than
   `rule` is refused `CodeUnavailable` "`assistant.present`: kind <kind> is
   not switched on on this server", stored nothing. Today's behaviour holds
   exactly per switch.
2. **Envelope**: `v == 1`; kind known; key 1 to 128 bytes, no `\x00\r\n`;
   reason valid UTF-8, at most 512 bytes, not empty for `recommend` and
   `decide`; body at most 16 KiB; `subject.workspace` set. Strict decode.
3. **Idempotency** lookup (3.3).
4. **Hour limit**: 20 per member per rolling hour.
5. **Subject reach**, each through the member's own caller:
   `workspace.get(subject.workspace)`; `run.get(subject.run)` and the run is in
   that workspace. Every question the body names is checked in step 6 by
   being listed for the member in `attention.list{workspace_id}` (so the
   recipient rule is `answersFor`, proof
   `internal/sshd/attention_ask.go:100-110`, exactly); a pull request target
   by `run.pr.status`. A reference the member cannot reach is refused with the same words as one
   that does not exist: "present: subject.run run-… not found". No probe
   tells a teammate's item from a missing one.
6. **Per-kind checks** (`rule` in 3.5; the M2 kinds in M-11b 3.2 and M-12).
7. **Kind limits**: order items, options, pictures, evidence, open decide.
8. **Store** the request and its effect in one transaction (recommend: the
   pick; decide: the row).
9. **Screen item**: append to the member's conversation log (3.6). If the
   append fails, the call returns the error with the request id; the stored
   effect stays (a recommend or decide is already in Needs you).

**Derived by the server, never read from the request:**
- *Audience*: the requesting member only. `owner_member_id` of a proposal is
  the member of the tool socket (`tools.Server.Member`,
  `internal/assistant/tools/tools.go:128-130`).
- *Priority*: a proposal is `urgency = 'soon'`, `in_person = 1`, no default,
  no deadline. A recommendation changes no urgency.
- *Allowed actions*: per option, the action that passed its check (M-12);
  the stored option carries it, and the app draws Confirm only for it.
- *State*: `shown` when the effect is in Needs you (`recommend`, `decide`)
  or the member's conversation is live with a person's turn; `parked` for
  `order` and `open` from a wake turn (the item is written to the log and
  read when the person next opens the Assistant), and for a `rule` that
  M-07 parks (3.5).

##### 3.5 The `rule` kind

Envelope only here. Steps 1 to 5 run; then `present` calls the interface
`present.RuleSaver`, which M-07 implements in
`internal/assistant/present_rule.go` and injects into `present.Service`, with
the person's current message, which `presentCaller` reads as
`preferenceCaller` does (`internal/assistant/preference.go:50-57`):

```go
type RuleSaver interface {
	SaveRuleRequest(ctx context.Context, member domain.MemberID, prompt acphost.UserMessage, havePrompt bool,
		origin protocol.AssistantOrigin, requestID string, body json.RawMessage) (protocol.PresentRuleResult, error)
}
```

The body is M-07's `{words, reason?, direction?, predicate?, nearest?,
scope, until?}`. The result's state becomes the request's state and goes
back in `PresentResult.Rule`:
- `shown`: the rule is saved; `question_id` is empty and `body` stores
  `{"rule_id": …, "nearest": …}` only (`nearest` when the request carried a
  validated one), so `assistant.memory.rules.edit {nearest_of}` (M-07) reads
  the predicate there and the words live only in the rule.
- `parked`: M-07's check 7 parked it (a context below `server`, memory off,
  a temporary chat); the request is stored `parked` with its validated body,
  and its `screen` item carries that body's words, sentence, scope and end
  (`ScreenRule`, 3.6), so the person reads what **Save rule** saves; its
  sentence names a workspace by the same name the saved rule uses.
  **Save rule** sends `assistant.memory.rules.add {request_id,
  payload_hash}` (M-07); the server saves the stored body only while its
  `payload_hash` equals the one sent, and in the same transaction replaces
  `body` with `{"rule_id": …, "nearest": …}` as for `shown`.
- **Forget** of a rule (M-06) clears, in its own transaction, the `body`,
  `reason` and `payload_hash` of every `present_requests` row that names the
  rule or any version of it, and sets the row `closed`; after commit it
  appends a `screen` item for each such request with state `closed` and no
  `rule`, which replaces the chip. A later **Save rule**
  or `nearest_of` on that request is refused as not found; a replay of its
  key gets `CodeConflict`.
- `refused`: a widening (M-07's sentence), a failed quote check or field;
  `present` stores that refusal under the key. From a wake turn there is no
  person's message, so M-07 refuses; `present` stores that refusal. A field
  refusal reads `<field>: <kind of failure>` (W-302) and never repeats the
  value sent. The request's `reason` and `body` are stored only when the
  request is accepted (`shown` or `parked`); a refused row keeps its
  refusal and `payload_hash`.

**A parked request blocks nothing.** Until the person taps **Save rule**
the request is only a chip: no session call, card or grant decision waits
on it or reads it, and the calls it would have narrowed run as they did
before it. So it raises no push and no Needs you row.

`recommend`, `order` and `open` are M-11b; `decide` is M-12.

##### 3.6 The `screen` conversation item

New file `internal/acphost/screen.go`; one field added to `Item`
(`internal/acphost/items.go:68-103`) and one constant beside the kinds
(`:18-36`).

```go
const KindScreen Kind = "screen"

// Item gains: Screen *Screen `json:"screen,omitempty"`

// Screen is a screen the app draws from server records. It carries
// references only; the client reads their state live. A later item with the
// same RequestID replaces the state shown (withdrawn, closed).
type Screen struct {
	RequestID   string                  `json:"request_id"` // empty for memory
	Kind        string                  `json:"kind"`  // rule | memory (M-11a); recommend | decide | order | open (M2)
	State       string                  `json:"state"` // shown | parked | withdrawn | closed
	WorkspaceID string                  `json:"workspace_id"`
	Reason      string                  `json:"reason,omitempty"` // the Assistant's words
	QuestionIDs []string                `json:"question_ids,omitempty"` // recommend 1, decide 1, order up to 8 (M2)
	Lines       []string                `json:"lines,omitempty"`        // order: one per QuestionIDs entry (M2)
	Target      *protocol.PresentTarget `json:"target,omitempty"`       // open (M2)
	Label       string                  `json:"label,omitempty"`        // open (M2)
	RuleID      string                  `json:"rule_id,omitempty"`      // rule
	Rule        *ScreenRule             `json:"rule,omitempty"`         // rule, parked only
	Memory      *ScreenMemory           `json:"memory,omitempty"`       // memory: M-04's write chip
}

// ScreenRule is a parked rule request's validated body as stored, shown on
// the chip before Save rule. PayloadHash is sent back with Save rule.
type ScreenRule struct {
	Words       string `json:"words"`
	Sentence    string `json:"sentence"`    // M-07's server sentence
	Enforcement string `json:"enforcement"` // enforced | judged
	Scope       string `json:"scope"`       // as the Rules page words it
	Until       string `json:"until,omitempty"`
	PayloadHash string `json:"payload_hash"`
}

// ScreenMemory is one memory write or retire by the Assistant (M-04). It is
// not a present request; the server writes it after the store call. EntryID
// is the entry's immutable id; Undo names it, never the path alone.
type ScreenMemory struct {
	EntryID string `json:"entry_id"`
	Path    string `json:"path"`
	Version int    `json:"version"`
	State   string `json:"state"` // active | retired | quarantined
}
```

The struct carries the M2 fields from M1 so the item shape does not change
between releases; M-11a writes only `rule` and `memory` screens.

Stored example (the line the log holds; an `order` screen, written from M2):

```json
{"seq":412,"epoch":3,"time":"2026-12-20T10:41:07Z","turn":57,"kind":"screen",
 "screen":{"request_id":"prs-8k2mq4","kind":"order","state":"shown","workspace_id":"ws-shop",
  "reason":"These three block the release; the migration one first.",
  "question_ids":["q-3n1c","q-7x0d","q-9pa2"],
  "lines":["Migration order for the orders table","Button colour on checkout","Copy on the empty cart"]}}
```

Written by a new `Service.recordScreen(ctx, m, acphost.Screen)` in
`internal/assistant/present.go` (M-04 calls it for the memory chip, in the
conversation the call came in, or the member's conversation for a wake
turn), the same path as `note`
(`internal/assistant/notice.go:139-146`), with a new
`(*acphost.Session).RecordScreen` beside `Record`
(`internal/acphost/session.go:692`).

**Dashboard.**
- `web/src/lib/session-types.ts`: add `'screen'` to `SessionItemKind` and a
  `SessionScreen` type mirroring `Screen`.
- `web/src/store/session-rows.ts:247`: add `case 'screen'` producing a step
  `{kind: 'screen', id: 'screen:<request_id>', at, screen}`; a later item
  with the same `request_id` replaces it.
- New directory `web/src/components/assistant/screens/`:
  - `screen-step.tsx`: `ScreenStep` dispatches on `screen.kind`;
    `memory` mounts M-04's `memory-chip.tsx`; a kind it does not draw yet
    makes nothing.
  - `rule-chip.tsx` (about 150 lines with its test): the rule chip,
    with M-07's wording; **Undo** calls `assistant.memory.rules.undo`; a
    parked chip shows `screen.rule`'s words and sentence, a parked judged
    chip shows W-119's words "I apply this myself and can miss it" beside
    its **Judged** badge, a saved judged chip offers W-120 (**Enforce
    this**) when the server found a nearest enforced rule for the saved
    request, and **Save rule**
    calls `assistant.memory.rules.add {request_id, payload_hash}`; **Dismiss**
    is client only in M1: the parked request stays `parked`
    until the conversation is replaced.
  - M-11b adds `recommend-line.tsx`, `order-list.tsx` and `open-button.tsx`;
    M-12 adds `decide-card.tsx`.

##### 3.7 Context level, audience, and the M1 tool text

`present` itself is a typed call shown only to the person. Its free text
(`reason`, and in M2 order `line`s and open `label`s) has the audience
*person*: it is shown in the member's own app as "the Assistant's words" and
goes nowhere else, so it passes at every context level. The request stores
the level `level.Of(ctx)` returns (W-17, interface table in part 6). Until
W-17 lands the stub returns `outside`, so every request is stored as
`outside` (failing closed). `rule` follows M-07's check, which takes only the
person's own words. What the level changes for option actions is in M-12.

Counted as the tool-list budget test counts a tool: name plus description
plus compact input schema (`internal/ops/connector_test.go:285`). The
description includes the tier prefix the Assistant's list adds
(`internal/ops/ops.go:395-396`). Measured with `wc -c` on the texts below
(the text quoted above). M's allocation is 3,000 bytes
for M1 and M2 together; the four memory tools measure 1,201
(M-04).

| Part | M1 (`rule` only) |
|---|---|
| Name `aether_present` | 14 |
| Description | 398 |
| Input schema | 350 |
| **`aether_present`** | **762** |
| With the four memory tools (1,201) | **1,963** |

Description in M1 (`-assistant-memory` on, `-assistant-screens` off), exactly:

```
Reversible tier, runs immediately. Show the member a screen. v=1, kind rule: save a rule the member just said. body {words: their exact words, predicate?: {capability, repo, branch, path_glob[]}, scope: {workspace?, session_tree?}, until?: {at} or {event}, reason?: {quote} or {summary}}. With a predicate the server enforces it; without, you apply it. New key per request. Refusals name the field.
```

Input schema in M1, exactly:

```json
{"type":"object","required":["v","kind","key","subject","reason","body"],"properties":{"v":{"type":"integer"},"kind":{"type":"string","enum":["rule"]},"key":{"type":"string"},"subject":{"type":"object","required":["workspace"],"properties":{"workspace":{"type":"string"},"run":{"type":"string"}}},"reason":{"type":"string"},"body":{"type":"object"}}}
```

How it fits:
- `body` is one untyped object; its shapes are named in the description,
  and the server's strict decode refuses anything else naming the field, so
  the model learns the rest from refusals.
- `subject` has only `workspace` and `run`; questions and pull requests are
  named in the body (3.2).
- The rule body's fields are M-07's (`words`, `reason`, `direction`,
  `predicate`, `nearest`, `scope`, `until`); the description names the ones
  the model needs to save a narrowing. `direction` defaults to `narrow` and
  `nearest` is learned from the instructions file and refusals.
- One test per release pins its total: M1's `TestAssistantMemoryToolBytes`
  (M-04) and M2's `TestAssistantScreensToolBytes` (M-11b); the sum stays at
  or under 3,000.
- Not verified: that the schema generator emits exactly this text for the
  Go struct (`body` as `map[string]any`, no nested `additionalProperties`).
  If it emits more, the op's `shape` trims it (it already edits schemas,
  `internal/ops/ops.go:357-386`).

#### 4. Requirements with named tests

Go (`internal/present`, `internal/assistant`, `internal/sshd`, `internal/ops`):
- `TestPresentRefusedWhileSwitchOff`: `-assistant-memory` off refuses every kind; nothing stored.
- `TestPresentEnvelopeRefusals`: v 2, unknown kind, 129-byte key, 513-byte reason, unknown field `priority` each refused with their words.
- `TestPresentKeyReplaysSameRequest`: same key and data returns the stored `request_id` and state; no second item in the log.
- `TestPresentKeyReuseWithOtherDataRefused`: same key, other body: `CodeConflict`, nothing stored.
- `TestPresentRefusalIsFinalForItsKey`: a refused request repeated under its key returns the same refusal after the limit clears.
- `TestPresentTwentyFirstInAnHourRefused`: the 21st names `per_hour`; the 20th passes; a rate refusal does not count.
- `TestPresentSubjectUnreachableReadsAsNotFound`: a teammate's private run and a missing run give byte-identical refusals.
- `TestPresentAcrossMembers`: member-b's Assistant naming member-a's run, question or proposal is refused as not found; member-b's `attention.list`, `question.history`, event stream and `present_requests` reads never list, count or reveal member-a's requests, picks or rows.
- `TestPresentDerivesAudienceAndPriority`: a stored proposal's owner is the socket's member, urgency `soon`, `in_person` 1, whatever the request held.
- `TestRuleEnvelopeCallsRulesFunction`: `rule` passes the person's prompt to `RuleSaver.SaveRuleRequest`; a parked result is stored `parked` with its body; from a wake turn it is refused.
- `TestRuleWideningRefused`: a `rule` request for a widening is refused with the rules package's sentence; nothing is saved.
- `TestPresentNotOfferedToConnectors`: `aether_present` is absent from every connector scope's tool list and present in the Assistant's (`internal/ops`).
- `TestPresentNotAControlMethod`: a person client and a connector calling `assistant.present` get method not found.
- `TestPresentOffKeepsToday`: with `-assistant-memory` off, `aether_present` is absent from the Assistant's tool list and `server.info` does not announce `assistant-memory`.
- `TestPresentScreensOffOffersOnlyRule`: with `-assistant-memory` on and `-assistant-screens` off, the schema's `kind` enum is `["rule"]`, a `recommend` is refused with the M-14b text, and `server.info` does not announce `assistant-screens`.
- `TestScreenMemoryItem`: `recordScreen` with a `memory` screen writes one `screen` item with entry id, path, version and state and no request id.
- `TestRuleRequestBlocksNoCall` (no silent wait): with a parked `rule` request whose predicate matches, the matching session call runs as with no request; no card, push or Needs you row is made; after **Save rule** the rule applies from the next call.
- `TestPresentIsUngranted`: `grant.Acts("assistant.present")` is true and `grant.Capability` names no capability for it; the existing `TestEveryActionHasAGrantCapability` (`internal/assistant/tools/grant_test.go:17-23`) passes with the row added.
- `TestForgetRuleScrubsRequestCopies`: a rule saved from a parked request, then edited, then forgotten: every `present_requests` row naming it or an earlier version has empty `reason`, `payload_hash` and no words in `body`, state `closed`; **Save rule** and `nearest_of` on those requests answer not found; a closed `screen` item replaces each chip.
- `TestParkedAndNearestRoundTrip`: a parked request's `screen` item carries the stored words and sentence; **Save rule** with that `payload_hash` saves exactly them, with another hash is refused and saves nothing; after a judged save with `nearest`, `assistant.memory.rules.edit {nearest_of: <request id>}` makes the rule enforced with that predicate, and the request's `body` holds no words.

Web (`bun run test`):
- `screens.test.tsx`: `ScreenStep` draws `rule` and `memory`; a replaced item shows its new state.
- `rule-chip.test.tsx`: shown, parked and refused chips in M-07's wording; a parked chip shows the item's words and sentence; **Undo** calls `assistant.memory.rules.undo`; **Save rule** calls `assistant.memory.rules.add` with the request id and payload hash.
- `session-rows.test.ts`: a `screen` item makes a `screen` step; an unknown kind still makes nothing.

#### 5. Size

| Piece | Lines |
|---|---|
| Protocol types (envelope, kinds, limits, `ScreenRule`) | 110 |
| `internal/present` envelope checks, store, migration | 350 |
| `presentCaller`, `rule` pass-through, screen item, request scrub on Forget | 230 |
| Op and tool row, grant class | 80 |
| `ScreenStep`, session rows | 100 |
| Rule chip and its test | 150 |
| Go tests | 420 |
| Web tests | 130 |
| Docs | 50 |
| **Total** | **about 1,620** |

Re-split estimate of the original M-11 (2,600) plus the rule chip, which had
no owner. The plan's 900 for all of M-11 does not hold: it predates the
stream rewrite, the per-kind checks through the member's own caller, and the
specs at three widths. A settings page with its spec costs about 2,000
merged (H.6).

#### 6. Needs and order

M merges after W, so each stub below exists only while M is built, and
each fails closed (`outside`). This table also serves M-11b and M-12.

| W part | Interface M-11a, M-11b and M-12 need | Stub while M is built |
|---|---|---|
| W-17 | `level.Of(ctx)` (the turn's context level) and `level.Lower(ctx, level)`; a source-table row per read method `present` calls | `level.Of` returns `outside`; `level.Lower` keeps `outside` |
| W-05 | history rows with a `context_level` column (the screen item's turn) | `present_requests.context_level` alone |
| W-12 | the wake door result for `assistant.present`: `pass` | none while no wake turn exists |
| W-03 | the actor column (M-12 writes `person`) | the empty `answered_through` |
| W-14 | the `assistant_pick` and `assistant_reason` columns and their setter, with the member and question version each pick was written for, and reads that show a pick only to that member at that version (M-11b 3.2) | `recommend` (M-11b) waits for W-14; nothing stubbed |

Other needs:
- **S1** (method table): before it lands, add the row to `tools.go:44-113`
  and `ops.Ops` in M's own group.
- **M-07** `RuleSaver.SaveRuleRequest` for `rule` (M1, same release);
  `rule` is refused until it lands.
- **M-04** calls `recordScreen` with a `memory` screen for its chip; M-11a
  owns the item, M-04 owns `memory-chip.tsx`.
- **M-13a** R1's scripted Assistant with scripted tool calls;
  the proof steps and specs assume it.
- **CLO-177**: not needed.
- **Releases**: M-11a needs no M2 part.
- **Migration**: `present_requests` is step 3 of M's migration list in the
  store section.
- Can be built before W merges on M's own files: the protocol types, the
  table, `internal/present` with fake callers, and `ScreenStep` and the rule
  chip. The caller-chain line waits for W (`assistant.go` is W's).

#### 7. Proof steps (M1 proof "remember"; acceptance plan I)

- The scripted Assistant (M-13a) sends a `rule` request; the rule chip shows
  the person's words with **Undo** (M-07's steps).
- The memory-write chip of M-04 arrives as a `screen` item.
- With `-assistant-screens` off, `aether_present` lists only `rule`.
- The 21st `present` in an hour is refused naming the limit.
- Audit shows zero connector calls (acceptance pass bar).

#### 8. Open decisions

1. (reviewer) A stored refusal is final for its key (picked), against
   re-checking a refused key.

Decided, not open: `-assistant-screens` takes effect only while
`-assistant-memory` is on; the rule chip's **Dismiss** is client only in M1;
in M2 it reaches the server (M2 part list in design-m.md).

#### 9. Wording

| Surface | Text |
|---|---|
| Tool title | Show a screen |
| Tool description (model) | The M1 text in 3.7, exactly |
| Refusal (rule, widening) | The rules package's sentence for a widening request |
| Refusal (memory switch off) | `assistant.present`: screen requests are not switched on on this server (M-14a's text) |
| Refusal | present: key K was used for another request; use a new key for a new request |
| Refusal | present: at most 20 requests an hour; 20 were sent since 10:05; put questions in one order instead |
| Refusal | present: subject.run run-… not found |
| Refusal | present: priority is set by the server; leave it out |
| Rule chip | M-07's chip wording, exactly |
| Refusal (Save rule, request changed or forgotten) | assistant.memory.rules.add: request prs-… not found |

---

### M-11b Kinds recommend, order and open; the client kinds declaration (M2)

Built on M-11a's envelope, table, checks and `screen` item.

#### 1. Rule the part adds

The Assistant can recommend an option on a session's question, order
several open questions, and offer a button that opens a typed target, each
checked against the member's own access. A client that cannot draw a kind
gets one plain update row, never a text stand-in for a decision.

#### 2. Today

As M-11a for the Assistant's tools and the conversation log, plus:

- **The conversation stream.** `/ws/assistant` takes the header
  `AssistantStreamRequest{after_seq, epoch}`
  (`internal/protocol/assistant.go:446-451`), read by the server at
  `internal/sshd/assistant.go:452-456` and served through
  `svc.Subscribe` (`:467`). Older items come from `assistant.history`
  (`AssistantHistoryParams{before_seq, limit}`,
  `internal/protocol/assistant.go:427-430`) and one item from
  `assistant.item` (`:432-434`). The dashboard opens the stream at
  `web/src/store/assistant-stream.ts:44-45` and pages history at `:66`.
- **Needs you list.** `attention.list` takes
  `AttentionListParams{workspace_id, defaulted_since}`
  (`internal/protocol/attention.go:54-57`); the dashboard calls it at
  `web/src/lib/api.ts:813`.
- **Clients that carry their own dashboard.** The gateway serves the SPA
  embedded in its own binary (`internal/webgate/gateway.go:75-81`,
  `web/embed.go:6-7`). The desktop app spawns the CLI's `gui` command as its
  gateway (`desktop/main.js:169`) and loads it (`:462-466`). The Android
  shell's Edge mode is "the bundled CLI serves the dashboard on loopback"
  (`android/app/src/main/kotlin/io/aether/android/Prefs.kt:27-29`). So a
  desktop app or an Edge phone runs the dashboard of its own CLI build, which
  can be older than the server. The server's own HTTPS dashboard
  (`internal/servergw/`) is always the server's build.
- **No client declares what it draws today.** The only version gate is the
  SSH banner (`internal/sshd/clientgate.go:20-25`), refusing with -32005; the
  dashboard handles that at `web/src/lib/api.ts:345-365`.
- **Session question pick.** Questions carry the asker's own pick
  (`asker_pick`, `asker_reason`, `internal/store/migrate.go:3089-3090`).
  There is no field for the Assistant's pick on main.
- **Question versions** exist only on the proof (proof
  `internal/store/migrate.go:3640`, `version INTEGER NOT NULL DEFAULT 1`).

#### 3. Design

##### 3.1 Protocol types (`internal/protocol/present.go`, M-11b's group)

```go
type PresentRecommendBody struct {
	Question string `json:"question"`
	Version  int    `json:"version"`
	Option   string `json:"option"` // an option id, or "none"
}

type PresentOrderBody struct {
	Items []PresentOrderItem `json:"items"`
}
type PresentOrderItem struct {
	Question string `json:"question"`
	Version  int    `json:"version"`
	Line     string `json:"line"`
}

type PresentOpenBody struct {
	Target PresentTarget `json:"target"`
	Label  string        `json:"label,omitempty"`
}

// PresentTarget is the closed list of things a button opens.
type PresentTarget struct {
	Kind     string `json:"kind"`               // session | pr | page | question
	Run      string `json:"run,omitempty"`      // session, pr
	View     string `json:"view,omitempty"`     // session: one of web/src/routes/run/views.ts:7
	Page     string `json:"page,omitempty"`     // page: needs-you | memory | settings | insights | templates | workspace
	Workspace string `json:"workspace,omitempty"` // page workspace
	Question string `json:"question,omitempty"` // question
}
```

The envelope, limits, table and check order are M-11a's (3.2 to 3.4); with
`-assistant-screens` off these kinds are refused at M-11a's step 1.

##### 3.2 Per kind

**`recommend`.** Body `{question, version, option}`.
- The question is a session question (not a proposal), `open`, listed for
  the member with `answers: true`, and at `version` (refused "question q-…
  is at version N now; read it again"). Before CLO-177 merges, every question
  is version 1 and `version` must be 1.
- `option` is one of the question's option ids or `none`.
- A grouped, pictured or person-only question may be recommended; only
  answering is reserved for people.
- Writes the pick fields on the session's own row; never `group_id`,
  `asker_pick`, the answer, or anything that changes who may answer.
- **One field, not two, with W-14.** W-14 shows "the pick beside a question"
  from wake turns; `recommend` shows it from a conversation. Both use W-14's
  columns `assistant_pick` and `assistant_reason` on `questions` and W-14's
  setter; M adds no pick column. The setter M-11b needs (interface table in
  M-11a part 6) writes only while the question is open at the version named and
  fails `ErrQuestionChanged` otherwise; M-11b requires a setter that pins
  the version. M-12's rebuild carries W-14's
  columns as they are. The protocol fields are W-14's; M-11b adds none.
- **A pick is its writer's.** The setter stores the member whose Assistant
  wrote the pick and the version it names, and checks on write that this
  member is the question's recipient (`answersFor`) at that version. Every
  read (`attention.list`, `question.history`, events, and the rows after a
  handoff or a change of control) shows the pick and its reason only to that
  member while the question is at that version; any other member, and that
  member after the version moves, sees no pick. How W-14's columns carry the
  member and version is the first task of M-11b.2, with
  `TestControllerPickPrivate` in hand.
- W-13's hidden-pick sample: a `recommend` on a question whose wake pick is
  hidden makes the pick visible; W-13 drops that item from the sample. The
  interface is W's (open decision 1).

**`order`.** Body `{items: [{question, version, line}]}`, 1 to 8 items.
- Each question is open, listed for the member with `answers: true`, at its
  version. Proposals may be listed too.
- No group is created; no answer is sent; the order is the list's order.
- The item references questions only; the app reads their state live from
  `attention.list`, so an item answered elsewhere drops from the tally.

**`open`.** Body `{target, label}`. Closed target list:
- `session`: `run` reachable (`run.get`), `view` in `session | trace |
  terminal | changes | files | browser` (`web/src/routes/run/views.ts:7`).
- `pr`: `run` reachable and `run.pr.status` returns a pull request; the app
  opens the link the server read, never one from the request.
- `page`: one of `needs-you | memory | settings | insights | templates |
  workspace` (route names from `web/src/lib/url-state.ts:7-14`);
  `workspace` needs `workspace` reachable.
- `question`: listed for the member; opens `/?page=needs-you&id=<id>`.
- `label` at most 64 bytes; default per target ("Open session").

`recommend`, `order` and `open` carry typed references only and pass at
every context level (M-11a 3.7). None of them holds a call or makes a
session wait: they only point at questions that already have their own
Needs you row and push.

##### 3.3 Dashboard screens (`web/src/components/assistant/screens/`)

- `recommend-line.tsx`: `RecommendLine`: "The Assistant recommends B on
  <session title>'s question, because <reason>" with **Open question**;
  the line beside the question itself is W-14's.
- `order-list.tsx`: `OrderList`: the tally ("3 to answer") and one row per
  question with its line; a row opens the decision; answered rows show
  "Answered". On a phone, **Start** opens the first and then one decision
  per screen with **Next** and **Back**; the header keeps "2 left · 1 new".
- `open-button.tsx`: `OpenTarget`: one button; on a phone it closes the
  Assistant sheet first (as `AssistantDecisions` does,
  proof `web/src/components/focus/assistant-decisions.tsx:85-89`).
- `decide-card.tsx` (M-12): `DecideCard`: the sentence and **Open decision**;
  the decision itself is drawn in the decisions slot and Needs you (M-12).

`ScreenStep` (M-11a) gains the cases for these kinds.

##### 3.4 The client `kinds` declaration

**Names** (`internal/protocol/kinds.go`, new; `web/src/lib/kinds.ts`, new):

```go
const (
	DrawScreenRecommend = "screen:recommend"
	DrawScreenDecide    = "screen:decide"
	DrawScreenOrder     = "screen:order"
	DrawScreenRule      = "screen:rule"
	DrawScreenOpen      = "screen:open"
	DrawScreenMemory    = "screen:memory"
	DrawAskAssistant    = "ask:assistant" // proposals in attention.list (M-12)
	DrawAskMember       = "ask:member"    // ask_person rows (T-05 adds the renderer)
)
```

**Wire**: a field `kinds []string` (`json:"kinds,omitempty"`) on
- `AttentionListParams` (`internal/protocol/attention.go:54-57`),
- `AssistantStreamRequest` (`internal/protocol/assistant.go:446-451`), the
  `/ws/assistant` header,
- `AssistantHistoryParams` and `AssistantItemParams` (`:427-434`), so a page
  of history follows the same rule as the live stream.

The dashboard sends its constant list on all four
(`web/src/lib/api.ts:813`, `:835`, `:840`; `web/src/store/assistant-stream.ts:45`).
The CLI sends `["ask:assistant"]` on `attention.list` (M-12). Unknown names
are ignored, so a newer client can name kinds a server does not have.

**What a client that did not declare a kind gets**:
- *Conversation* (`internal/sshd/assistant.go` stream writer, and the history
  and item handlers): a `screen` item whose `screen:<kind>` is not declared is
  sent as a `notice` item with the same `seq`, `epoch`, `turn` and `time`:
  `{"severity":"info","title":"1 decision needs a newer app","description":"Update the app to see it."}`
  for `decide`, `order` and `recommend`; title "This needs a newer app" for
  `open`, `rule` and `memory`. Every client draws notices
  (`web/src/store/session-rows.ts:304-318`).
- *Needs you* (`attention.list`): proposals whose `ask:<source>` is not
  declared are left out, and one item takes their place per call:
  `{"kind":"update","run_id":"","workspace_id":"<first one's workspace>","title":"1 decision needs a newer app","reason":"Update","harness":""}`
  (`"N decisions need a newer app"` for N > 1). New constant
  `AttentionKindUpdate = "update"`. A dashboard that declares the kinds draws
  `update` with an **Update** button; an older dashboard draws it as a generic
  row with its title and reason (`AttentionCard`,
  `web/src/routes/needs-you/index.tsx:442-499`), and its count joins the
  badge (`asking`, `web/src/routes/needs-you/attention.ts:44-47`). No
  approval is ever sent as text.
- *Connectors*: a connector's `attention.list`, at any scope and whatever
  `kinds` it names, never carries a proposal or an `update` row; proposals
  are left out before anything is counted. The `kinds` gate and the update
  row apply only to a person's client and the member's own Assistant.

##### 3.5 The M2 tool text: 1,211 bytes

Measured as in M-11a 3.7.

| Part | M2 (all five kinds) |
|---|---|
| Name `aether_present` | 14 |
| Description | 811 |
| Input schema | 386 |
| **`aether_present`** | **1,211** |
| With the four memory tools (1,201) | **2,412** |

Description in M2 (both switches on), exactly:

```
Reversible tier, runs immediately. Show the member a screen. v=1. body by kind: recommend {question, version, option|"none"}; order {items: [{question, version, line}]} max 8; open {target: {kind: session|pr|page|question, run, view, page, question}, label}; decide {text, options: [{id, label, consequence, action, open, pictures}] 2-4, pick, evidence: [target] max 8} or {withdraw: id}, at most 3 open, at most 4 pictures an option, only from subject.run's captures; action {kind: answer|message|launch|mark_reviewed|close|none, ...}; rule {words: the member's exact words, predicate?: {capability, repo, branch, path_glob[]}, scope: {workspace?, session_tree?}, until?, reason?}: with a predicate the server enforces it. Options act only on the member's Confirm. New key per request. Refusals name the limit.
```

Input schema in M2, exactly:

```json
{"type":"object","required":["v","kind","key","subject","reason","body"],"properties":{"v":{"type":"integer"},"kind":{"type":"string","enum":["recommend","decide","order","rule","open"]},"key":{"type":"string"},"subject":{"type":"object","required":["workspace"],"properties":{"workspace":{"type":"string"},"run":{"type":"string"}}},"reason":{"type":"string"},"body":{"type":"object"}}}
```

- The M2 text names the option, picture and evidence shapes and the
  `decide` limits, so a first `decide` with an action, pictures or evidence
  passes; the action's per-kind fields are left to the refusals, which name
  the field and the allowed values.
- The margin to 3,000 is 588 bytes.

#### 4. Requirements with named tests

Go:
- `TestRecommendWritesPickPinnedToVersion`: writes the pick fields; a version behind is refused; a closed question is refused; `asker_pick`, group and answer unchanged.
- `TestRecommendNotForProposals`: a proposal's id is refused.
- `TestOrderLimitAndNoAnswer`: 9 items refused naming `order_items`; 8 pass; no question changes state.
- `TestOpenTargetsClosedList`: an unknown target kind, a view outside the list and a page outside the list are refused; a pull request link comes from `run.pr.status`.
- `TestScreenItemSkippedByUndeclaredClient` (M-11b): the stream, `assistant.history` and `assistant.item` send a `notice` with the same seq to a client without `screen:order`, and the `screen` item to one with it.
- `TestEveryScreenKindHasADrawName`: each `Present*` kind and `memory` has a `screen:` name.
- `TestControllerPickPrivate`: member-b controls member-a's session and member-b's Assistant recommends on its question; member-a's `attention.list`, `question.history` and event stream show no pick or reason, before and after control ends and after a handoff to member-a; member-b sees it only at the version it named; a recommend from a member who is not the recipient is refused as not found.
- `TestProposalInvisible` (with M-12): a read, write and control connector calling `attention.list` with `kinds: ["ask:assistant"]` and with no `kinds` gets no proposal and no `update` row, and the same items as with no proposal open.
- `TestAssistantScreensToolBytes`: with both switches on, the four memory tools and the five-kind `aether_present` measure 2,412 bytes and at most 3,000, counted as name, description and compact schema (3.5). M1's total is pinned by M-04's `TestAssistantMemoryToolBytes`.

Web (`bun run test`):
- `screens.test.tsx` (additions): `ScreenStep` draws `recommend`, `order` and `open`; an `order` row opens the decision; a replaced item shows `withdrawn`.
- `kinds.test.ts`: `attentionList`, the stream header and `assistantHistory` send `kinds`.

End to end (`web/e2e/`):
- `assistant-screens.spec.ts` and `assistant-screens.mobile.spec.ts`: a scripted Assistant sends `order` and `open`; desktop and 360/430 dark; keyboard and screen reader names.
- `old-client-update-row.spec.ts`: a stream header and `attention.list` without `kinds` get the notice and the update row.

#### 5. Size

| Piece | Lines |
|---|---|
| Protocol types and kinds | 100 |
| `recommend`, `order`, `open` checks; pick writer and version on reads; connector filter | 190 |
| Stream, history and item rewrite for undeclared kinds | 150 |
| Web screens, kinds, rows | 300 |
| Go tests | 380 |
| Web tests and two specs | 200 |
| Docs | 50 |
| **Total** | **about 1,370** |

Re-split estimate of the original M-11.

#### 6. Needs and order

- **M-11a**: envelope, table, checks, `screen` item, `ScreenStep`.
- **W**: the interface table in M-11a part 6; `recommend` waits for W-14.
- **S5** (panel slots): the screen steps live in the transcript, not a slot;
  only `DecideCard`'s target (the decisions slot) needs the proof's
  `AssistantDecisions` mount (proof panel diff at
  `web/src/components/assistant/panel.tsx:177-181, 226`).
- **M-13b** the scripted Assistant for the proof "decide".
- **CLO-177**: not needed (version pins to 1 before it merges).
- The stream rewrite waits for W (the conversation view is W's).

#### 7. Proof steps (M2 proof "decide")

- In the conversation, the scripted Assistant (M-13b) sends `order` over
  three questions; the list shows with its tally; each opens its decision.
- It sends `recommend` on one; the line "The Assistant recommends B, because
  …" shows beside the question; the person's answer is unaffected.
- **An older client shows the update row**: a gateway built without `kinds`
  (the stream header and `attention.list` sent without it) shows "1 decision
  needs a newer app" in the conversation and in Needs you.

#### 8. Open decisions

1. (reviewer) W-13's hidden pick and `recommend`: the pick becomes visible
   and the item leaves the sample (picked here), or `recommend` is refused
   while a hidden pick stands.
2. (owner) Where **Update** on the update row leads: the desktop app's and
   the Android shell's own update check (picked), or a page that explains.

#### 9. Wording

| Surface | Text |
|---|---|
| Tool description (model) | The M2 text in 3.5, exactly |
| Refusal (screens switch off, kind other than rule) | `assistant.present`: kind <kind> is not switched on on this server (M-14b's text) |
| Refusal | present: an order lists at most 8 questions; this one lists 9 |
| Refusal | present: question q-… is at version 3 now; read it again and send that version |
| Refusal | present: question q-… is no longer open |
| Refusal | present: open targets are session, pr, page or question; got "x" |
| Refusal | present: view must be one of session, trace, terminal, changes, files, browser |
| Conversation, recommend | The Assistant recommends B on "Checkout redesign"'s question, because … · **Open question** |
| Conversation, order | 3 to answer · **Start** (phone) / each row opens its decision; answered rows say **Answered** |
| Phone header in an order | 2 left · 1 new |
| Conversation, open | **Open session** / **Open pull request** / **Open Needs you** / **Open question** (defaults when no label) |
| Conversation, decide | Decision: <sentence> · **Open decision** |
| Conversation, withdrawn screen | Withdrawn by the Assistant |
| Old client, conversation | 1 decision needs a newer app. Update the app to see it. |
| Old client, conversation (open, rule, memory) | This needs a newer app. Update the app to see it. |
| Old client, Needs you | 1 decision needs a newer app · Update |
| Old client, Needs you (several) | 3 decisions need a newer app · Update |

---

### M-12 Proposals: question rows with a source and no session; `decide` with option actions; who answered and on which device (M2)

#### 1. Rule the part adds

A proposal of the Assistant is a question row with source `assistant` and no
session, answered only by its member from a signed-in device. On Confirm the
server runs the option's typed action under that person's own authority,
whether the Assistant is on or off, exactly once.

#### 2. Today

**The question table and the two keyed by it, as on the proof** (v132
`internal/store/migrate.go:3080-3104`, plus proof v166 to v168 at proof
`internal/store/migrate.go:3629-3700`):

```sql
CREATE TABLE questions (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	owner_member_id TEXT NOT NULL,
	source TEXT NOT NULL CHECK (source IN ('ask', 'report', 'needs-input')),
	idempotency_key TEXT NOT NULL,
	text TEXT NOT NULL,
	options TEXT NOT NULL DEFAULT '[]',
	asker_pick TEXT NOT NULL DEFAULT '', asker_reason TEXT NOT NULL DEFAULT '',
	default_option TEXT NOT NULL DEFAULT '', deadline INTEGER,
	urgency TEXT NOT NULL CHECK (urgency IN ('blocking', 'soon', 'fyi')),
	in_person INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL CHECK (state IN ('open', 'answered', 'defaulted', 'answered_late', 'withdrawn',
		'answered_by_standing', 'overruled', 'superseded', 'dismissed')),
	answer TEXT NOT NULL DEFAULT '', answered_by TEXT NOT NULL DEFAULT '',
	answered_through TEXT NOT NULL DEFAULT '', answered_device TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL, closed_at INTEGER,
	UNIQUE (run_id, idempotency_key)
	-- v166:
	, version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)
	, group_id TEXT NOT NULL DEFAULT '', group_name TEXT NOT NULL DEFAULT ''
	, answer_kind TEXT NOT NULL DEFAULT '' CHECK (answer_kind IN ('', 'option', 'words', 'default'))
	    CHECK (answer_kind <> 'default' OR (answered_by = '' AND answered_through = '' AND answered_device = '' AND state = 'defaulted'))
	    CHECK (answer_kind NOT IN ('option', 'words') OR answered_by <> '')
	    CHECK (state <> 'defaulted' OR answer_kind IN ('', 'default'))
	, answer_option TEXT NOT NULL DEFAULT '', answer_words TEXT NOT NULL DEFAULT ''
	, answer_version INTEGER NOT NULL DEFAULT 0, answer_key TEXT NOT NULL DEFAULT ''
	, deadline_minutes INTEGER NOT NULL DEFAULT 0
	-- v167:
	, pictures_requested_version INTEGER NOT NULL DEFAULT 0 CHECK (pictures_requested_version >= 0 AND pictures_requested_version <= version)
	, pictures_requested_at INTEGER CHECK ((pictures_requested_at IS NULL) = (pictures_requested_version = 0))
	, pictures_requested_by TEXT NOT NULL DEFAULT '' CHECK ((pictures_requested_by = '') = (pictures_requested_version = 0))
	, pictures_requested_by_name TEXT NOT NULL DEFAULT '', pictures_requested_key TEXT NOT NULL DEFAULT ''
	-- v168:
	, answer_checkout TEXT NOT NULL DEFAULT ''
	, answer_checkout_dirty INTEGER NOT NULL DEFAULT 0 CHECK (answer_checkout_dirty IN (0, 1)) CHECK (answer_checkout_dirty = 0 OR answer_checkout <> '')
	, answer_out_of_date INTEGER NOT NULL DEFAULT 0 CHECK (answer_out_of_date IN (0, 1)) CHECK (answer_out_of_date = 0 OR (answer_kind = 'option' AND answer_checkout <> ''))
	, answer_checkout_observed_at INTEGER CHECK ((answer_checkout_observed_at IS NULL) = (answer_checkout = ''))
);
-- indexes: idx_questions_open (workspace_id, owner_member_id) WHERE state = 'open' (:3105);
-- idx_questions_due (deadline) WHERE state = 'open' AND deadline IS NOT NULL (:3106);
-- idx_questions_run (run_id, state) (:3107); idx_questions_defaulted (:3123); idx_questions_closed (:3493)

CREATE TABLE question_versions (               -- proof v166
	question_id TEXT NOT NULL REFERENCES questions(id) ON DELETE CASCADE,
	version INTEGER NOT NULL CHECK (version >= 1),
	run_id TEXT NOT NULL, idempotency_key TEXT NOT NULL,
	options TEXT NOT NULL, asker_pick TEXT NOT NULL DEFAULT '', asker_reason TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	PRIMARY KEY (question_id, version), UNIQUE (run_id, idempotency_key));
CREATE TABLE question_keys (                   -- proof v166
	run_id TEXT NOT NULL, idempotency_key TEXT NOT NULL, question_id TEXT NOT NULL, version INTEGER NOT NULL,
	PRIMARY KEY (run_id, idempotency_key),
	FOREIGN KEY (question_id, version) REFERENCES question_versions(question_id, version) ON DELETE CASCADE);
```

The proof adds three migrations to these tables: **v166** (versions, groups,
answer columns, `question_versions`, `question_keys`), **v167** (pictures
requested), **v168** (answer checkout). Main ends at v165
(`internal/store/migrate.go:3623`). M-12's rebuild comes after v168.

**Who may answer today.**
- `question.answer` is guarded by Steer on the asking session
  (`questionTarget`, `internal/sshd/question_answer.go:66`), then
  `admitRecipient` (`:240`; proof `:302-332`): the member in control while
  one is, else the run's owner, with Steer.
- The Assistant: `intendDelegateAnswer` refuses a person-only question
  (`internal/sshd/question_answer.go:157-165`); on the proof also one with
  pictures, a group or a later version (proof `:212-227`), and pins the
  version it judged (proof `:227`).
- Connectors: refused on a person-only question, and held to a scope
  (`internal/sshd/question_answer.go:375-385`; proof `:454-466`).
- The device is the connection's (`connDevice`, proof
  `internal/sshd/question_answer.go:470-473`), from `connIdentity.device`
  (`internal/sshd/edge.go:33-36`); the tailnet dashboard's in-process client
  carries no identity (`:52-54`). `fromAssistant` marks the Assistant's calls
  (`internal/sshd/local.go:42-45`).
- Tests that hold these: proof `TestQuestionIsItsRecipientsToAnswer`
  (`internal/sshd/question_answer_test.go:212`),
  `TestAssistantCannotAnswerAQuestionWithPicturesOrALaterVersion`
  (`internal/sshd/question_delegate_test.go:130`),
  `TestInPersonNeedsInputRefusesConnectors` (`question_answer_test.go:195`),
  `TestConnectorQuestionAnswerScopes` (`:152`),
  `TestQuestionAnswerAndDismissRecordTheDevice` (`:516`).

**Versioned, idempotent answers** on the proof:
`QuestionAnswerParams{question_id, option_id, text, version, idempotency_key, shown_checkout}`
(proof `internal/protocol/question.go:343-350`); the store replays a retry
under the same key and refuses another answer under it (proof
`internal/store/questions.go:478-487, 555-564`); the dashboard reserves one
key per pending answer and resends it (proof
`web/src/components/focus/decision.tsx:657-668`). Validation of options and
pictures is proof `internal/protocol/question.go:248-324`; pictures are
resolved against a session's retained captures (proof
`internal/coord/question_pictures.go:41-64`).

**Needs you.** Ask rows are built per session: `workspaceAsks` groups by
`q.RunID` and reads missing runs by id (proof
`internal/sshd/attention_ask.go:36-99`); `askItem` fills the item from the
run (`:172-194`). `AttentionItem` has `run_id` (`internal/protocol/attention.go:83-96`).
A link to `/?page=needs-you&id=<id>` routes to `params.question`
(`web/src/lib/url-state.ts:7-14`) and opens Focus on the proof (proof
`web/src/routes/needs-you/index.tsx:595, 611`). Focus groups only rows with a
group or pictures (proof `web/src/components/focus/decisions.ts:25, 46-58`).

**Push.** The question link is `QuestionLink(id)` = `"/?page=needs-you&id=" + id`
(`internal/push/need.go:178-179`); question needs are built per run
(`:85-129`). A push `Message` has `Title, Body, URL, Run, Topic, Urgent,
Notice, Clear, Card` (`internal/push/deliver.go:33-41`). Android opens
`notice.url` (`android/app/src/main/kotlin/io/aether/android/PushNotice.kt:116-119`),
accepts any `/?` path (`isDashboardPath`, same file), adds actions only to a
card (`pushActions`, `:107-111`; `Notifications.kt:114-131`) and posts
`VISIBILITY_PRIVATE` (`Notifications.kt:180-181`). The desktop app listens on
`/ws/events` (`desktop/notify.js:1-3`), handles `assistant.cards`
(`:138`), and opens a `/?` link in place (`desktop/main.js:589-609`).

**Events.** A payload with `Recipient()` goes to that member only
(`internal/events/stream.go:48-51, 145-150`; example
`internal/events/assistant_cards.go:10-17`). `run.question` events are
workspace events (proof `internal/coord/questions.go:226-227`).

**CLI.** `cloudfield answer <session-id> <question-id> [--version <n>] --option <id> | <answer> | -`
(proof `cmd/aether/answer.go:22-33`), parsed at `:97-147`, answered by
`answerAsk` with a fresh key (`:397-447`).

**Actions the options run** (existing methods): `run.inject`
(`RunInjectParams`, `internal/protocol/wire.go:938-948`), `run.launch`
(`RunLaunchParams`, `:647`), `run.review` with `complete`
(`internal/protocol/protocol.go:153-157`, `wire.go:975`), `run.close` with
outcome `merged` or `abandoned` (`internal/sshd/handlers.go:838-841`).
Permissions are `view`, `steer`, `kill`, `launch`
(`internal/permissions/permissions.go:46-59`). In-process dispatch as a
member is `(*Server).dispatch` (`internal/sshd/control.go:300`).

#### 3. Design

##### 3.1 The rebuild (one migration, after v168; provisional number; step 5 of M's migration list in the store section)

The repository's rebuild pattern is `CREATE TABLE x_migrate AS SELECT …;
DROP TABLE x; CREATE TABLE x (…); INSERT …; DROP TABLE x_migrate`
(`internal/store/migrate.go:1291-1295`, `:1383-1388`), in a version listed in
`foreignKeysOffMigrations` (`:3651`), which runs with foreign keys off and
checks them before commit (`:3753-3758`). Dropping `questions` with keys on
would cascade into `question_versions` and `question_keys`.

After-shape (changes marked `-- M-12`; W-14's pick columns carried):

```sql
CREATE TABLE questions (
	id TEXT PRIMARY KEY,
	run_id TEXT REFERENCES runs(id) ON DELETE CASCADE,                      -- M-12: nullable
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	owner_member_id TEXT NOT NULL,
	source TEXT NOT NULL CHECK (source IN ('ask', 'report', 'needs-input', 'assistant', 'member')),  -- M-12
	idempotency_key TEXT NOT NULL,
	text TEXT NOT NULL,
	options TEXT NOT NULL DEFAULT '[]',          -- M-12: an option may hold consequence, action, open (JSON)
	asker_pick TEXT NOT NULL DEFAULT '', asker_reason TEXT NOT NULL DEFAULT '',
	default_option TEXT NOT NULL DEFAULT '', deadline INTEGER,
	urgency TEXT NOT NULL CHECK (urgency IN ('blocking', 'soon', 'fyi')),
	in_person INTEGER NOT NULL DEFAULT 0,
	state TEXT NOT NULL CHECK (state IN (… unchanged nine …)),
	answer TEXT NOT NULL DEFAULT '', answered_by TEXT NOT NULL DEFAULT '',
	answered_through TEXT NOT NULL DEFAULT '', answered_device TEXT NOT NULL DEFAULT '',
	answered_door TEXT NOT NULL DEFAULT '' CHECK (answered_door IN ('', 'phone', 'desktop', 'cli')),  -- M-12
	created_at INTEGER NOT NULL, closed_at INTEGER,
	… v166, v167, v168 columns and CHECKs verbatim …,
	assistant_pick …, assistant_reason …,  -- W-14's columns, carried as W-14 defines them
	… every other column the table holds when this migration runs, W-03's actor and W-17's context_level among them, verbatim …,
	subject_run_id TEXT,                                                    -- M-12
	subject_question_id TEXT,                                               -- M-12
	present_request_id TEXT,                                                -- M-12
	action_state TEXT NOT NULL DEFAULT '' CHECK (action_state IN ('', 'running', 'done', 'failed', 'uncertain')),  -- M-12
	action_error TEXT NOT NULL DEFAULT '',                                  -- M-12: the real error
	action_result TEXT NOT NULL DEFAULT '',                                 -- M-12: JSON ids it produced
	action_at INTEGER,                                                      -- M-12
	UNIQUE (run_id, idempotency_key),
	CHECK ((source IN ('assistant', 'member')) = (run_id IS NULL)),                                   -- M-12
	CHECK (run_id IS NOT NULL OR (default_option = '' AND deadline IS NULL AND in_person = 1
	       AND version = 1 AND group_id = '' AND state NOT IN ('defaulted', 'answered_late',
	       'answered_by_standing', 'overruled', 'superseded'))),                                        -- M-12
	CHECK (run_id IS NULL OR (subject_run_id IS NULL AND subject_question_id IS NULL
	       AND present_request_id IS NULL AND action_state = '')),                                     -- M-12
	CHECK (source <> 'assistant' OR present_request_id IS NOT NULL)                                    -- M-12
);
-- the five indexes as before, plus:
CREATE UNIQUE INDEX idx_questions_own_keys ON questions(owner_member_id, idempotency_key) WHERE run_id IS NULL;  -- M-12
CREATE INDEX idx_questions_proposals ON questions(owner_member_id, state) WHERE run_id IS NULL;                 -- M-12
CREATE INDEX idx_questions_subject ON questions(subject_run_id) WHERE run_id IS NULL AND state = 'open';      -- M-12
```

- **Separate retry keys for session-less rows**: `UNIQUE (run_id,
  idempotency_key)` does not hold for `NULL` runs (SQLite treats each `NULL`
  as distinct), so proposals get `idx_questions_own_keys` on
  `(owner_member_id, idempotency_key)`. A proposal's key is
  `present:<request id>`.
- **Option `action` and `consequence`** go in the options JSON, not in
  columns: an action belongs to one option of one version, and options are
  already stored per version as JSON (decided for that reason).
- **Steps**: (1) `CREATE TABLE questions_migrate AS SELECT * FROM questions`;
  (2) `DROP TABLE questions`; (3) create the after-shape; (4) `INSERT INTO
  questions (<every old column>) SELECT <same> FROM questions_migrate`;
  (5) `DROP TABLE questions_migrate`; (6) recreate the eight indexes;
  (7) recreate M-10's `questions_fts` triggers (M1's migration step 4;
  dropping `questions` drops them) and end with
  `INSERT INTO questions_fts (questions_fts) VALUES ('rebuild')`;
  (8) add the version to `foreignKeysOffMigrations`.
- **Numbering**: provisional `len(migrations)`; the release's last commit
  squashes and numbers it (H.1), and whoever merges second renumbers it and
  the `foreignKeysOffMigrations` entry with it (H.4). The rebuild must come
  after every CLO-177 migration that touches `questions`; the builder checks
  the proof's final list at rebase.
- `question_versions` and `question_keys` are not rebuilt (correction above).
  A proposal writes no `question_versions` row: its options live on the row
  and never change.
- **Every column survives.** The after-shape is written from the table as it
  stands at the rebuild's version, not from this list: every column, with
  its type, default and CHECKs, that v168 and any W migration before it
  added. `TestRebuildWDatabaseReadProposal` compares `PRAGMA table_info` and
  the table's CHECKs before and after.
- **Reads take a NULL run.** `scanQuestion` (proof
  `internal/store/questions.go:247-259`) scans `run_id` through a nullable
  value (`sql.NullString`), so every reader that lists questions takes a
  proposal row; option decoding accepts the `consequence`, `action` and
  `open` fields.

##### 3.2 Protocol (`internal/protocol/proposal.go`, new; small additions to existing types)

```go
// decide's body (M-11's envelope).
type PresentDecideBody struct {
	Text     string          `json:"text,omitempty"`     // 1 to CoordMaxBodyBytes
	Options  []PresentOption `json:"options,omitempty"`  // 2 to 4
	Pick     string          `json:"pick,omitempty"`
	Evidence []PresentTarget `json:"evidence,omitempty"` // up to 8
	Withdraw string          `json:"withdraw,omitempty"` // alone: withdraw this proposal
}

type PresentOption struct {
	ID          string            `json:"id"`
	Label       string            `json:"label"`
	Consequence string            `json:"consequence"`        // one line, at most 256 bytes
	Action      *OptionAction     `json:"action,omitempty"`   // absent: "The Assistant carries this out"
	Open        *PresentTarget    `json:"open,omitempty"`     // the manual route
	Pictures    []QuestionPicture `json:"pictures,omitempty"` // from subject.run's retained captures
}

// OptionAction is the closed list (F.2). Exactly the fields of Kind are set.
type OptionAction struct {
	Kind     string         `json:"kind"` // answer | message | launch | mark_reviewed | close | none
	Question string         `json:"question,omitempty"` // answer
	Version  int            `json:"version,omitempty"`  // answer
	Option   string         `json:"option,omitempty"`   // answer
	Run      string         `json:"run,omitempty"`      // message, mark_reviewed, close
	Text     string         `json:"text,omitempty"`     // message: shown whole
	Outcome  string         `json:"outcome,omitempty"`  // close: merged | abandoned
	Launch   *OptionLaunch  `json:"launch,omitempty"`   // launch: shown whole
}

type OptionLaunch struct {
	Workspace string `json:"workspace"`
	Task      string `json:"task"`
	Harness   string `json:"harness"`
	Model     string `json:"model,omitempty"`
	Effort    string `json:"effort,omitempty"`
}

const (
	OptionAnswer       = "answer"
	OptionMessage      = "message"
	OptionLaunchKind   = "launch"
	OptionMarkReviewed = "mark_reviewed"
	OptionClose        = "close"
	OptionNone         = "none"
	// "merge" arrives with C-19.
)
```

Additions to existing wire types (all `omitempty`, so session questions are
unchanged on the wire):

- `CoordQuestionOption` (proof `internal/protocol/question.go:189-193`):
  `Consequence string`, `Action *OptionAction`, `Open *PresentTarget`,
  `Refused string` (`json:"refused"`: why the action cannot run now, from the
  attention read, such as "session run-… ended").
- `AttentionQuestion` (proof `internal/protocol/attention.go:110-132`):
  `Subject *QuestionSubject` (`{run_id, question_id, workspace_id}`),
  `Evidence []PresentTarget`, `WrittenAfter string`
  (`'' | 'own_other' | 'team' | 'outside'`, see 3.6).
- `AttentionItem` (`internal/protocol/attention.go:83-96`): comment says
  `run_id` is empty for a proposal; `Title` is the proposal's text clipped
  to 120 runes; `Harness` is empty.
- `QuestionAnswerParams` (proof `:343-350`): `Door string`
  (`json:"door,omitempty"`, `phone | desktop | cli`; a client's name for
  itself, decides nothing, as `AssistantOrigin.Door`,
  `internal/protocol/assistant.go:141-150`).
- `QuestionAnswerResult` (proof `:362-365`): `Action *ActionOutcome`
  (`{kind, state, error, result}`) for a proposal.
- `QuestionHistoryItem` (main `internal/protocol/question.go:54-66`):
  `AnsweredDoor string`, `AnsweredDevice string`, `Action *ActionOutcome`,
  `Source string`.
- New private event `internal/events/decision.go`:
  `TypeDecisionChanged = "decision.changed"`,
  `DecisionChangedPayload{MemberID, QuestionID, State, Door string, At time.Time}`
  with `Recipient() = MemberID`.

Full wire example of a proposal in `attention.list` (the mobile gate needs
this stable):

```json
{"kind":"ask","run_id":"","workspace_id":"ws-shop","title":"Send the checkout session back to fix the failing check?",
 "harness":"","reason":"Your Assistant proposes","since":"2026-12-20T10:41:07Z",
 "question":{"id":"q-5h2k","version":1,"text":"Send the checkout session back to fix the failing check?",
  "source":"assistant","urgency":"soon","in_person":true,"state":"open","answers":true,
  "pick":"a","reason":"The check failed on the migration step; the session can fix it.",
  "subject":{"workspace_id":"ws-shop","run_id":"run-c4k8m2q9pz"},
  "written_after":"outside",
  "evidence":[{"kind":"session","run":"run-c4k8m2q9pz","view":"changes"}],
  "options":[
   {"id":"a","label":"Send it back","consequence":"The session gets this message and keeps working.",
    "action":{"kind":"message","run":"run-c4k8m2q9pz","text":"The required check failed at the migration step. Fix it and push again."}},
   {"id":"b","label":"Leave it","consequence":"Nothing is sent.","action":{"kind":"none"}},
   {"id":"c","label":"I'll look myself","consequence":"Opens the session.",
    "open":{"kind":"session","run":"run-c4k8m2q9pz","view":"session"}}]}}
```

##### 3.3 `decide` (in `internal/present/decide.go`)

Checks in order, after M-11's steps 1 to 5:
1. `withdraw` alone: the id is an open proposal of this member with source
   `assistant`; it becomes `withdrawn`; nothing else in the body.
2. Text 1 to `CoordMaxBodyBytes`; options 2 to 4; then
   `protocol.ValidateQuestion(text, choice)` with the options (proof
   `internal/protocol/question.go:248-305`), which also runs
   `validatePictures` (`:307-324`); a pick names an option. No default, no
   deadline, no group, no urgency, no `in_person` are accepted from the
   request (strict decode refuses them).
3. Each consequence one line, at most 256 bytes.
4. Pictures need `subject.run`; each resolves through coord's
   `resolvePictures` for that run (proof `internal/coord/question_pictures.go:19`,
   exported as `ResolvePictures(ctx, run, choice)`), so only that session's
   retained captures with a digest pass (`:41-64`).
5. Evidence: at most 8 `PresentTarget`s, each checked as `open` checks it.
6. Each option's action, against the member's own authority now (3.4).
7. At most 3 open proposals with source `assistant` for the member, all
   workspaces (`idx_questions_proposals`).
8. One transaction: insert the `present_requests` row and the question row
   (`run_id NULL`, `source 'assistant'`, `owner_member_id` = member,
   `workspace_id` = subject.workspace, `idempotency_key` = `present:<request id>`,
   `asker_pick` = body pick, `asker_reason` = envelope reason,
   `urgency 'soon'`, `in_person 1`, `subject_*`, `present_request_id`).
9. After commit: the private `decision.changed` event (state `open`), the
   member event `memberevent.QuestionEvent` (`internal/memberevent/record.go:118-124`,
   `RunID` empty), the push (3.9) and the screen item (M-11).

New store functions in `internal/store/proposals.go`:
`CreateProposal`, `OpenProposals(member)`, `OpenProposalsIn(ws, member)`,
`WithdrawProposal(member, id)`, `WithdrawEndedProposals(at)`,
`ClaimProposalAnswer(QuestionClose)`, `FinishProposalAction(id, state, err, result)`,
`StaleRunningProposals()`, `DeleteMemberProposalsTx(tx, member)`.

**Removing a member** deletes every row with `run_id IS NULL` and
`owner_member_id` = that member, whatever its state, in the transaction that
removes the member (`DeleteMember`, `internal/store/sqlite.go:845`, and
`DeleteMemberWithPreferences`, `internal/store/preference.go:239`), so its
`questions_fts` rows go with it through M-10's delete trigger.
`present_requests` rows go by their member foreign key (M-11a 3.3).

##### 3.4 Option actions (F.2)

| Kind | Typed shape | Check at request time (member's own authority) | Runs on Confirm as the person |
|---|---|---|---|
| `answer` | `{question, version, option}` | The question is a session question, open, listed for the member with `answers: true`, at `version`, has `option`. **Refused** when the question is person-only, has pictures, a group or a version above 1: "question q-… is for a person to answer in Needs you; offer an open target to it instead" | `question.answer {question_id, version, option_id, idempotency_key: <action key>}` |
| `message` | `{run, text}` | `run.get`: the run is the member's own (`member_id` = member), live, and the member has Steer; text 1 to `CoordMaxBodyBytes` | `run.inject {run_id, message: text, idempotency_key: <action key>}` |
| `launch` | `{launch: {workspace, task, harness, model?, effort?}}` | `workspace.get` reachable; Launch permission; harness in `agent.list` | `run.launch` with those fields and `idempotency_key: <action key>` |
| `mark_reviewed` | `{run}` | `run.get`: own run, Kill permission (run.review is Kill-gated, `internal/protocol/protocol.go:153-157`), reported success awaiting review; the option stores that report's identity and whether the session is live | `run.review {run_id, action: "complete"}` on the reported-only path (as `connectorReviewReportedOnly` sets it, `internal/sshd/handlers.go:866`; `internal/scheduler/review.go:78-79`), so it completes only while that same report still awaits review; a live session is ended by it, and the option says so |
| `close` | `{run, outcome}` | `run.get`: own run, Kill permission; outcome `merged` or `abandoned`; `run.close_check` read and its warnings stored with the option | `run.close {run_id, outcome}` |

- **The action key** is opaque: `dk-` and 32 hex of
  SHA-256(`"decide\x00" + proposal id + "\x00" + option id`). It names no
  proposal or option.
- **Effects without a replay key** (`close`, `mark_reviewed`: neither params
  type has one, `internal/protocol/wire.go:952-955, 982-985`) are reconciled
  before any second run: a `close` whose run is already at the option's
  outcome, or a `mark_reviewed` whose run's review is accepted, is recorded
  `done` without calling again; any other state of that run is `failed`
  with the real reason.
| `none` | `{}` | nothing | nothing; the answer is recorded and is an event for the next wake |
| `merge` | arrives with C-19 | | |

- **Again at Confirm**: the server re-reads the same facts (owner, live,
  version, close check) before running, then runs the action through
  `(*Server).dispatch(ctx, member, method, params)`
  (`internal/sshd/control.go:300`) with the person's own connection identity,
  so the method's guard, audit and refusals apply as if the person had
  called it. The re-read runs before the claim (3.5 step 6): a changed fact
  refuses with the real error and leaves the proposal open. A fact that
  changes between the claim and the call is caught by the target method
  itself and recorded `failed` with its error. For `mark_reviewed`, how the
  option pins the report it was shown for, so that a later report is never
  completed by it, is the first task of M-12c, with
  `TestReviewCannotCloseResumedRun` in hand.
- **Assistant on or off**: nothing reads the Assistant's state on this path.
- **Free text shown whole**: the message text and the launch task are sent
  whole in `attention.list` and drawn whole above Confirm.

##### 3.5 Answering a proposal (`internal/sshd/question_answer_own.go`, new)

`question.answer` keeps one method and one answer path. Where
`questionTarget` (`internal/sshd/question_answer.go:66`) finds `run_id` empty
it first checks `owner_member_id == member` and answers `unknownQuestion`
(the same not-found as a missing id) otherwise, before any guard, caller
check or connector check, so no caller can tell another member's proposal
from a missing one. Then it returns the workspace as the target with
`View`, and `questionAnswer` hands the call to `answerOwnQuestion`. Order:

1. `fromAssistant(ctx)` (a conversation turn or a wake): `CodeDenied` "question
   q-… is your own decision; only you answer it, in Needs you or with
   `cloudfield answer`". The grant decision never sees it.
2. A connector (`connIdentity.connector != ""`): `CodeDenied` with the same
   words as the in-person refusal (`question_answer.go:381-383`); `in_person
   = 1` makes the existing check refuse it too.
3. Not from a person's signed-in device (`personDevice(ctx)` false, 3.12):
   `CodeDenied` "question q-… is your own decision; answer it in the
   Cloudfield app on a signed-in device or with `cloudfield answer`".
4. A text answer: `invalid params` "a decision is answered with one of its
   options".
5. `version` must be 1 (0 is taken as 1); option must exist; the option's
   action passes its check again (3.4, "Again at Confirm"), else the real
   error and the proposal stays open.
6. **Claim**: `ClaimProposalAnswer` moves `open → answered` with
   `answer_kind 'option'`, `answered_by`, `answered_device` (`connDevice`),
   `answered_door` (params `door`), `answer_key` (params `idempotency_key`),
   `action_state 'running'`, in one statement, as `CloseQuestion` does (proof
   `internal/store/questions.go:533-537`). No mail: `questionReply` is skipped
   for `run_id NULL`.
7. **Run** the action (3.4), then `FinishProposalAction` writes `done`,
   `failed` with the error, or `uncertain` (an internal error after the call
   may have landed, as `deliverNeedsInputAnswer` treats it, proof
   `internal/sshd/question_answer.go:269-296`).
8. **Retry**: the same `idempotency_key` and option return the stored result
   (`ErrAnswerReplayed`, proof `internal/store/questions.go:555-558`); if
   `action_state` is `failed` or `uncertain`, the replay runs the action again
   under the same action key, which the target
   method replays or refuses itself (`close` and `mark_reviewed` are
   reconciled first, 3.4). Another key after the claim gets
   `already_answered` with who and when (proof `question_answer.go:398-438`).
   **After a crash**: at server start, before the control channel serves,
   `StaleRunningProposals` finds every row left `running` (no call can be in
   flight then) and sets it `uncertain` with the error "the server stopped
   while this ran"; nothing re-runs on its own. The person's **Try again** is the retry above.
9. **Record**: who (`answered_by`), device (`answered_device`), door
   (`answered_door`), actor `person` (W-03's column; until W-03, the empty
   `answered_through` means a person, as main documents at
   `internal/protocol/question.go:47-53`), and the dispatch audit of the
   action.
10. **Events**: `decision.changed` (private) with state and door; the member
    event (settled, with the action outcome) for the next wake; the
    `present_requests` row closes.

Dismissal: `question.dismiss` on a proposal (owner check first as above,
then person only from a signed-in device) closes
it `dismissed`; it is an event for the next wake. This gives the person a way
to decline without an option.

##### 3.6 Context level and audience of a proposal's free text (C.4)

- The proposal's text, labels, consequences and reason have audience
  *person*: shown only in the member's own app.
- A `message` action's text has audience *own* with the target session tree;
  a `launch` task has audience *own* with a new tree.
- Nothing passes alone: every action waits for the person's Confirm, which
  is the card C.4's matrix asks for. So the level never blocks a `decide`.
- The level still shows. The request's stored level (M-11a, 3.7) sets
  `written_after` on the row: `outside` or `team` when the context read
  such text; `own_other` when it read an own session tree other than the
  action's target. The option then shows "Written after reading text from
  outside your team. Read it before you confirm." (or the teammate or other
  session wording).
- **W-17 not built**: the stub level is `outside`, so every free-text action
  carries the line until W-17 lands (fail closed). Typed actions (`answer`,
  `mark_reviewed`, `close`, `none`) show no line.
- From a wake turn, `decide` is allowed and shown in Needs you (the person is
  away; the proposal waits for them).

##### 3.7 Withdrawal

- **By the Assistant**: `decide` with `withdraw` (3.3 step 1).
- **When its subject ends**, in coord's minute sweep (proof
  `internal/coord/questions.go:690-701`), a new `withdrawEndedProposals` closes
  open proposals as `withdrawn` when `subject_run_id`'s run is terminal or
  archived or gone, or `subject_question_id`'s question is no longer open.
- **Never** by switching the Assistant off, Pause, Revoke or **New
  conversation**: none of those paths touches proposals.
- A withdrawn proposal leaves Needs you; an open Focus view shows "Withdrawn
  by the Assistant" or "Its session ended".

##### 3.8 Every query that assumes a session (proof unless marked main)

| Place | What it does | For a proposal |
|---|---|---|
| `internal/store/questions.go:289-290` `CreateQuestion` requires `RunID` | creates session questions | unchanged; proposals use `CreateProposal` |
| `:316, :343-344, :373-374` keys and alike match by `run_id` | ask retries | never reached |
| `:381-393` reads `visible_runs` and the lead's open cap | ask path | never reached |
| `:472` `questionRunLive`, `:516-523` from-states | defaulted and late | proposals never default (CHECK) |
| `:533-537` `CloseQuestion` WHERE `questionsOn` | answers only in workspaces with questions on | proposals use `ClaimProposalAnswer`, which does not read the workspace setting: the setting is about sessions asking |
| `:566` `questionReply(q.RunID, …)` | writes the reply mail | skipped for `run_id NULL` (it would return `ErrQuestionNoReader`, `:602-604`) |
| `:666-667` `ReopenQuestion` | needs-input only | never reached |
| `:706` `DismissQuestion` needs a terminal run | dismiss | proposals: new `DismissProposal(member, id)` |
| `:755, :763` `WithdrawQuestion` by run | session withdraws | proposals: `WithdrawProposal` |
| `:796` `DueQuestions` live runs | deadline sweep | never due (CHECK) |
| `:811-813` `OpenQuestionsOwnedBy` (query at `:812`) (no run filter) | Needs you asks | **add `AND run_id IS NOT NULL`**; proposals come from `OpenProposalsIn` |
| `:826-828` `MemberOpenQuestions` (query at `:827`) (no run filter) | watch sweep records events (`internal/watch/grant_follow.go:156`) | **add `AND run_id IS NOT NULL`**: a proposal is the Assistant's own; its answer is the event |
| `:851` `DefaultedQuestionsOwnedBy` | defaults | none for proposals (CHECK) |
| `:867` `WithdrawnQuestions(run)`, `:889` `RunQuestions(runs)` | push and asks by run | `NULL` never matches |
| `:937` `closedQuestionsQuery` | history | includes proposals; history reads them without a run (below) |
| `:988` supersede needs-input by run, `:1000` `dismissQuestions` by run (called at `internal/store/runs.go:1079`) | sessions | never match |
| `internal/store/question_versions.go:105-106, :138, :218-219` | replace and reader | session only |
| `internal/store/question_pictures_request.go:69-73, :100` | ask for new pictures | refused for a proposal: "a decision has no session to take new pictures" |
| `internal/sshd/attention_ask.go:42-99` `workspaceAsks` | groups by `RunID`, reads missing runs | unaffected after the filter; proposals added by `workspaceProposals` |
| `internal/sshd/attention_ask.go:172-194` `askItem(run, q)` | builds from the run | `proposalItem(q)` builds without one |
| `internal/sshd/question_history.go:83-108` reads runs by id; skips a missing run | history | proposals listed with `run_id ""`, title from text; `ClosedQuestionsOwnedBy` gets every reachable workspace for proposals, not only those with questions on (`:67-72`) |
| `internal/sshd/question_answer.go:92-106` `questionTarget` | Steer on the run | workspace View for a proposal (3.5) |
| `:302-332` `admitRecipient` | controller or owner | not used; owner only (3.5) |
| `:444-449` `QuestionAnswerScopes` | connector scopes | never reached (refused first) |
| `internal/grant/decide.go:220-240, :460-470` | grant pass for an answer, target run | never reached; `TestGrantNeverSeesAProposal` holds it |
| `internal/coord/questions.go:224-237` `questionChanged` publishes `run.question` | workspace event | proposals publish the private `decision.changed` instead, so a teammate's stream never sees one |
| `internal/coord/questions.go:452-587` `AnswerQuestion` | mail and versions | not used for proposals |
| `internal/push/need.go:85-176` | needs per run | proposals pushed by `internal/push/proposal.go` (3.9) |
| `internal/memberevent/record.go:118-124` `QuestionEvent` | `RunID` from the row | empty for a proposal; W-10 batches it under the member, level *person* (interface note for W) |
| `web/src/components/focus/decisions.ts:25, 46-58` (proof) | groups only grouped or pictured rows, keyed by `run_id` | proposals grouped by `proposalGroups` (3.10) |
| `web/src/components/focus/decision.tsx:197-207` (proof) `standing` | holder and Steer from the run | with no run loaded it returns `steers: true`, no holder: unchanged |
| `web/src/routes/needs-you/attention.ts:37` (main) `setAskItems` keyed by `run_id` | session headers | filter `run_id !== ''` |
| `web/src/routes/needs-you/index.tsx:442-499` (main) `AttentionCard` navigates to the run | generic rows | proposals never reach it; they draw in Focus |
| `cmd/aether/answer.go:397-447` (proof) `answerAsk` needs a run | CLI | new form (3.11) |

##### 3.9 Attention rows without a session; push

- `attention.list`: after the per-workspace session rows, a new
  `workspaceProposals(ctx, ws, member)` (new file
  `internal/sshd/attention_proposals.go`) reads `OpenProposalsIn(ws, member)`
  and appends `proposalItem(q)` (example in 3.2), whether or not the
  workspace has questions on. `answers: true` always (the caller is the
  owner). An option whose action no longer passes its request-time check
  carries `refused` with the real reason; its Confirm is disabled and the
  option's `open` stays. Kinds gate (M-11b, 3.4): without `ask:assistant`, the
  rows become the update row. A connector's call skips `workspaceProposals`
  entirely (M-11b 3.4, "Connectors"), at any scope and with any `kinds`.
- **Push** (new file `internal/push/proposal.go`): on `decision.changed` with
  state `open`, `Push(member, Message{Title: "Cloudfield", Body: "Your
  Assistant has a decision for you", URL: QuestionLink(id), Topic:
  "decision:" + id}, true)`; on any closed state, a `Clear` under the same
  topic. No `Card`, so no action on Android (`pushActions` needs a card) and
  no proposal text in the push: nothing answerable and nothing readable on a
  lock screen.
- **No silent wait.** The push goes out at once when the proposal is
  created, from a conversation turn or a wake turn alike, with no batching
  delay M adds; the Needs you row exists from the same commit until the
  proposal is answered, dismissed or withdrawn. Opening the push lands on
  the decision itself (`/?page=needs-you&id=<id>` opens Focus at it), where
  the answer is one option, then **Confirm**; nothing routes through
  Settings. A proposal never holds a session: no session call waits on it,
  and the limit of 3 open proposals (3.3 step 7) refuses only the
  Assistant's fourth `decide`, never a session's work.

##### 3.10 Screens (F.4), on the proof's components

New wrappers; the proof's components get only optional props whose defaults
keep today's behaviour:

| New file | What it is |
|---|---|
| `web/src/components/focus/proposals.ts` | `proposalGroups(items)`: one `DecisionGroup` per proposal, key `proposal:<id>`; Needs you (proof `index.tsx:610`) and `AssistantDecisions` (proof `assistant-decisions.tsx:76`) use `[...decisionGroups(asks.filter((i) => i.run_id !== "")), ...proposalGroups(asks.filter((i) => i.run_id === ""))]`: the rows are split before grouping, so a proposal, pictured or not, is drawn only by `ProposalDecision` with its action, never by the session `Decision` path |
| `web/src/components/focus/proposal-decision.tsx` | `ProposalDecision`: wraps `Decision` for a proposal: passes `pictureRun = subject.run_id`, `optionDetail`, `words={false}` (no answer in words: a proposal is answered only with one of its options), `askPictures={false}`, `dismissible`; shows the Assistant's reason under "The Assistant's words" and the evidence buttons |
| `web/src/components/focus/option-action.tsx` | `OptionAction`: the consequence line, then what Confirm runs: the "Option action" lines of the wording list below ("Sends to <session title>: <text>", "Starts a session in <workspace> with <agent>: <task>", "Answers <session title>'s question with <letter>: <label>", "Marks <session title> reviewed" or, for a running session, "Marks <session title> reviewed and ends the session", "Closes <session title> as merged / as abandoned"), the message text and the launch task shown whole, plus a close's close-check warnings, the `written_after` line, or the no-action line |
| `web/src/components/focus/receipt.tsx` | `DecisionReceipt`: "Answered on your phone · 10:42", from the answer result, `decision.changed` or `question.history`'s `answered_door` |
| `web/src/components/focus/evidence-checks.tsx` | `EvidenceChecks`: one block with one line per `pr` evidence target, all lines together: the pull request number, its check state (running when any check is not completed, failing when any conclusion is other than `success`, `skipped` or `neutral`, else passing) and **View checks**, which opens the first failing check's `url`, else the first check's. The state is read live with `run.pr.feedback` for the target's run (`checks[]` of `{name, status, conclusion, url}`, `internal/protocol/runrepo.go:313-318, 358`; `web/src/lib/api.ts:698`), never from the request |
| `web/src/routes/needs-you/update-row.tsx` | the `update` row with **Update** |

Optional props added to `Decision` (proof `decision.tsx:518-531`):
`pictureRun?: string` (defaults to `item.run_id`; used for `Picture`,
`Frame`, `CompareView`, `ZoomButton`), `optionDetail?: (c: Choice) => ReactNode`,
`words?: boolean` (default `true`), `askPictures?: boolean` (default `true`),
`dismissible?: boolean` (default: today's rule),
`firstView?: 'desktop' | 'phone'` (default: today's choice, `fits` at proof
`decision.tsx:613`), `confirmNamesChoice?: boolean` (default `false`),
`actionNote?: (c: Choice) => ReactNode` (default none),
`aboveActions?: ReactNode` (default none). Not verified: that
`Decision` draws an option with no pictures as a radio row; the builder first
renders a proposal with no pictures in a vitest and, if it does not, draws the
option list in `ProposalDecision` with the proof's radio semantics.

`api.questionAnswer` (proof `web/src/lib/api.ts`) sends `door` from the same
helper the composer uses (`web/src/components/assistant/composer.tsx:103`).

- **Desktop**: Needs you shows the list beside the open decision (the proof's
  Focus); the Assistant panel's decisions slot shows the same proposal.
- **Phone**: the list, then one decision per screen with Confirm pinned in
  the thumb zone (the proof's `pinnedActions`, `decision.tsx:170`), **Next**
  and **Back**, and the tally in the header.
- **Phone view first** (on a phone): `ProposalDecision` passes
  `firstView="phone"` when the decision's container is narrower than the
  proof's `@3xl` breakpoint, so an option with phone pictures opens on its
  Phone picture, not the desktop one shrunk; an option with none falls back
  to `fits`. The proof's view control (the "Picture size" pills, proof
  `decision.tsx:823-833`) sits directly above the picture it switches, with
  nothing between them. Zoom (the proof's `ZoomButton`) and `EvidenceChecks`
  come after the picture and before the footer; the footer's scroll padding
  (`pinnedActions`) lets each scroll fully clear of it.
- **The pinned button names the choice.** With `confirmNamesChoice`, the
  narrow form of Confirm (today `Confirm B`, proof `decision.tsx:907`) shows
  the option's own `label`, clipped to one line with an ellipsis, and its
  accessible name is `Confirm B: <label>`. The wide form stays the proof's
  `Confirm B · <label>` (`:908`). The client forms both from the option's
  `label`; no field is added. Above the button, inside the pinned footer
  (`data-actions`, `:862`), `actionNote` draws the chosen option's
  `consequence` as one line, clipped with an ellipsis; the whole line and the
  action's full text are in the option above.
- **One primary action.** In a proposal's footer Confirm is the only primary
  button. **Dismiss** is a ghost button set apart at the footer's start, and
  "Ask for new pictures" is not drawn (`askPictures={false}`; proof
  `:897-901`). The evidence buttons are links in the body, not footer buttons.
- **Check states together.** `ProposalDecision` passes `EvidenceChecks` as
  `aboveActions`, drawn as the last block before the footer: both pull
  requests' check states show side by side on desktop and stacked on a
  phone, and the footer never covers or fades them.
- **Selected segment.** The selected item of a segmented control carries an
  accent outline and a check mark as well as its fill, in dark and light.
  This is one change to `RadioPillsItem`'s checked state
  (`web/src/components/ui/radio-pills.tsx:31-50`, on main), so the Picture
  size pills here and the Memory page's controls get it together. The
  selected option row of a decision gets the same accent outline and a
  check mark.
- **Receipt**: on Confirm the device that answered shows "Answered on this
  phone · 10:42" ... see wording; every other open view of it gets
  `decision.changed` and shows "Answered on your phone · 10:42" in place of
  Confirm. A link to an answered proposal shows the receipt from
  `question.history`.
- **Assistant off**: the panel's status says off; options without an action
  show "The Assistant is off: do this yourself" and their `open` button.

##### 3.11 CLI, desktop link, Android shell

- **CLI** (`cmd/aether/decisions.go`, new; `cmd/aether/answer.go`):
  - `cloudfield decisions [--workspace <name>]` lists open proposals from
    `attention.list` with `kinds: ["ask:assistant"]`: the text, each option
    with its consequence and the exact action, and the command that answers
    it.
  - `cloudfield answer <question-id> --option <option-id>` answers a
    proposal; `cloudfield answer <question-id> --dismiss` dismisses it. The
    form is told apart by its second argument starting with `--`, which the
    session form refuses today (proof `answer.go:97-99`). It sends
    `door: "cli"` and a fresh key; on a failed action it prints the server's
    error and the retry command with the same key (`--key <k>`).
  - `cloudfield sessions --needs-you` ends with "2 decisions from your
    Assistant: cloudfield decisions" when there are any.
- **Desktop** (`desktop/notify.js`): handle `decision.changed`: state `open`
  shows a notification "Your Assistant has a decision for you" whose click
  calls `openLink('/?page=needs-you&id=' + id)`, which `showLink` opens in
  place (`desktop/main.js:606-609`); a closed state closes it. Test in
  `desktop/notify.test.js`.
- **Android shell**: no code change. The push carries `url`
  `/?page=needs-you&id=q-…`, which `pushPath` opens
  (`PushNotice.kt:116-119`) and `isDashboardPath` accepts; no card means no
  lock-screen action. In Edge mode the shell runs its CLI's dashboard copy, so
  an Edge phone on an older CLI gets the update row (M-11). Test added to
  `android/app/src/test/kotlin/io/aether/android/PushNoticeTest.kt`.

##### 3.12 Who may answer a proposal

Only its member, from a signed-in device: never the Assistant (conversation
or wake), a connector, a call with no device, or another member. The checks
are the owner check and 3.5 steps 1 to 3;
`in_person = 1` also makes today's in-person refusals apply
(`internal/sshd/question_answer.go:162-165, :381-383`). On the proof the
Assistant is refused a pictured, grouped, later-version or person-only
question (proof `question_answer.go:212-227`), and a connector a person-only
one, and is otherwise held to a scope (proof `:454-465`); M-12 refuses both
every proposal. Floor F-01
("a card is approved from a person's signed-in device") defines the device
predicate; M-12 calls it (`personDevice(ctx) bool`), stubbed until F-01
merges as `!fromAssistant(ctx) && connector == "" && device != ""`
(`connIdentity.device`, `internal/sshd/edge.go:33-36`): a call carrying no
connection identity, such as the tailnet dashboard's in-process client
(`:52-55`), is not a signed-in device. The same predicate holds for every
proposal action the answer runs.

#### 4. Requirements with named tests

Store and migration (`internal/store`):
- `TestQuestionsRebuildKeepsRowsAndChecks`: a v168 database with session questions, versions, keys and pictures requests migrates; every row, version and key is unchanged; `PRAGMA foreign_key_check` is empty; each proof CHECK still refuses its bad row.
- `TestProposalRowShape`: a row with a run and source `assistant`, a row without a run and source `ask`, a proposal with a deadline, group or version 2 are each refused.
- `TestProposalKeysAreSeparate`: two members may use the same key; one member's repeat key is refused; a session's key never collides with a proposal's.
- `TestSessionQueriesSkipProposals`: `OpenQuestionsOwnedBy`, `MemberOpenQuestions`, `DueQuestions`, `RunQuestions` return no proposal.
- `TestProposalsAcrossMembers`: member-b's `OpenProposalsIn`, history and counts never include member-a's proposals.
- `TestRebuildWDatabaseReadProposal`: a database at the version before the rebuild, with W's columns (actor, `context_level`) set on session questions, migrates with every column, value and CHECK kept (`PRAGMA table_info` equal but for M-12's changes); then a proposal is created and read back through `OpenProposalsIn`, `ClosedQuestionsOwnedBy` and every list that scans `questionCols`, with its option actions decoded.
- `TestRemoveMemberDeletesProposals`: removing member-a (both removal paths) deletes every proposal of member-a, open or closed, its `present_requests` rows and its `questions_fts` rows; member-b's search finds none of its words.

Server (`internal/sshd`, `internal/present`, `internal/coord`):
- `TestDecideCreatesAProposal`: the row, the request, the private event, the member event, one push to the owner.
- `TestDecideLimits`: 5 options, 5 pictures on one option, 9 evidence, a fourth open proposal: each refused naming its limit.
- `TestDecidePicturesOnlyFromSubjectSession`: a capture of another session is refused; one without a digest is refused.
- `TestDecideActionCheckedAgainstOwnAuthority`: a message to a teammate's session, a launch in an unreachable workspace, a close without Kill: each refused at request time.
- `TestDecideAnswerActionRefusedForPersonQuestions`: an answer action on a person-only, pictured, grouped or version-2 question is refused with the open hint; an `open` target to it passes.
- `TestProposalAnsweredOnlyByItsMember`: member-b's answer and dismissal get the same not-found as an unknown id.
- `TestProposalInvisible`: member-b's person client, member-b's Assistant and member-b's connectors answering or dismissing member-a's proposal id get a refusal byte-identical to a made-up id's; any connector's `attention.list`, with or without `kinds`, carries no proposal and no `update` row (M-11b).
- `TestProposalMetadataPrivate`: after member-a confirms a `message` option, member-b with View lists the session's room messages and finds neither the proposal id nor the option id in any field; member-b as workspace admin lists audit and sees no entry of member-a's answer or dismissal.
- `TestDeviceLessCannotAuthorize`: a call with no connection identity, the Assistant and a connector each get `CodeDenied` answering or dismissing the member's own proposal; no action runs.
- `TestProposalRefusesTheAssistant`: from a conversation turn and from a wake context: denied; the grant decision is not called (`TestGrantNeverSeesAProposal`).
- `TestProposalRefusesConnectors`: every connector scope is refused.
- `TestReviewCannotCloseResumedRun`: a `mark_reviewed` option shown for a reported success; the session resumes work (a new turn or a later report) before Confirm; Confirm refuses with the real error, the session stays live, the proposal stays open.
- `TestProposalCrashAroundDispatch`: with the call failing before and after the target method commits, and with the server stopped between claim and call: a restart sets `running` rows `uncertain` without running anything; **Try again** sends one message, launches one session, and for `close` and `mark_reviewed` records `done` without a second call when the run already shows the effect; a fact changed before the claim leaves the proposal open.
- `TestProposalAnswerRunsActionAsPerson`: each action kind runs through `dispatch` as the member and is in the audit as the member's call.
- `TestProposalActionRecheckedAtConfirm`: the session ended between request and Confirm: refused with the real error, proposal stays open.
- `TestProposalAnswerWithAssistantOff`: the member switched the Assistant off: the answer runs its action.
- `TestProposalRetryRunsOnce`: the same key twice launches one session and sends one message; a failed action re-runs under the same action key on retry; another key gets `already_answered`.
- `TestProposalPushOpensDecisionOneTap` (no silent wait): a `decide` from a conversation turn and from a wake turn each push at once and list a Needs you row in the same commit; the push URL opens Focus at that decision; one option and **Confirm** answer it; a fourth `decide` is refused while every session call of the member still runs.
- `TestProposalRecordsWhoAndDevice`: `answered_by`, `answered_device` from the connection, `answered_door` from the params, in history.
- `TestProposalWithdrawnOnlyByAssistantOrSubject`: withdraw, subject run ended, subject question closed each withdraw; Assistant off, Pause and New conversation do not.
- `TestProposalAnswerIsAWakeEvent`: the member event records the answer and the action outcome.
- `TestProposalEventIsPrivate`: member-b's `/ws/events` and stored log never carry member-a's `decision.changed`.
- `TestProposalPushHasNoContent`: body is the fixed sentence, no card, URL is the needs-you link.
- `TestAttentionListProposals`: listed with `run_id ""`, whatever the questions setting; an undeclared client gets one update row with the count.

CLI (`cmd/aether`): `TestDecisionsListsProposals`, `TestAnswerProposalForm` (parse, `door: cli`, refusal printing), `TestSessionsNeedsYouCountsDecisions`.
Desktop: `notify.test.js` "a decision opens Needs you at its id".
Android: `PushNoticeTest` "a decision push opens Needs you and offers no action".
Web (vitest): `proposals.test.tsx` (groups, option action lines, written-after line, Assistant-off line, receipt, refused option disabled), `decision.test.tsx` addition: the new props' defaults change nothing.
- `proposals.test.tsx` "TestOnlyFullActionCanConfirm": a pictured proposal and a pictured session question in one list: the proposal is in no `decisionGroups` group, opens only in `ProposalDecision`, and its Confirm is drawn only with the option's action line above it.
- `proposal-decision.test.tsx` "opens on the phone picture when narrow": a narrow container with an option holding desktop and phone pictures shows Phone checked and the phone picture; with no phone picture it shows the desktop one.
- `proposal-decision.test.tsx` "the pinned button names the choice": choosing option B labelled "Keep cart drawer" makes the narrow button read "Keep cart drawer", its accessible name "Confirm B: Keep cart drawer", and the line above it the option's consequence.
- `proposal-decision.test.tsx` "one primary action": the footer holds exactly one primary button (Confirm); Dismiss is a ghost button; no "Ask for new pictures".
- `evidence-checks.test.tsx` "both check states together": two `pr` evidence targets give two lines in one block, each with its state from `run.pr.feedback` and a link to its check result; a failed read shows "Checks unknown: <server's error>".
- `radio-pills.test.tsx` "the selected item is marked": the checked item renders a check mark and the accent outline class; the others do not.
End to end: `assistant-decisions.spec.ts` and `assistant-decisions.mobile.spec.ts` (desktop, 360 and 430, dark): a scripted Assistant proposes three decisions; each is confirmed and its action seen on the session; one with the Assistant off; the receipt on a second browser context; keyboard and screen-reader names. The mobile spec also checks, at 360 and 430: the Phone picture opens first; the view control is directly above the picture; Zoom and both check-result links can be scrolled into view and clicked with the pinned footer in place (`elementFromPoint` at each one's centre is that element); the pinned button reads the option's label. The desktop spec checks that both check states are visible together above the footer with nothing drawn over them.

#### 5. Size

| Piece | Lines |
|---|---|
| Migration and store (nullable scan, member removal, start-up recovery) | 710 |
| `decide`, actions, answer path (owner check first, device, recheck before claim, reconcile, report pin), withdrawal sweep | 880 |
| Attention rows (connector filter), event, push | 310 |
| CLI | 300 |
| Desktop | 60 |
| Web wrappers (split before grouping), receipt, update row, phone flow | 710 |
| Go tests | 1,750 |
| Web tests and specs, desktop and Android tests | 720 |
| Docs | 200 |
| **Total** | **about 5,440** |

The plan's 3,000 does not hold. The rebuild with its whole-table check
test, five action kinds each checked twice, and three answering clients cost
more than a capability's pass path (about 730 merged, H.6).

#### 6. Needs and order

- **CLO-177 merged** (H.7): the rebuild follows its migrations; the
  components are the proof's. Built last in M.
- **H.4 order**: `question_answer.go`, `question.go`, `attention.go` after
  W-03; `needs-you/index.tsx` after W-14.
- **W parts**: the interface table in M-11a part 6 (W-03 actor column, W-17
  `level.Of` and `level.Lower`, W-14 pick columns). W-03: write `person`; stub by the empty
  `answered_through`.
- **W-09/W-10**: the member event for an answered proposal; W batches it
  under the member at level *person*. Stub: recorded, no consumer.
- **W-17**: `written_after` from the stored level; stub `outside`.
- **Release switch** `-assistant-screens` (M-14b): `decide` is a kind of
  `aether_present` offered only while it is on. Proposals already open when
  the switch goes off stay answerable by their member and run their shown
  action; no new one is created.
- **M1**: M-11a's envelope, table and `screen` item; M-11b's `kinds`
  declaration. M-12 is built after M1 merges and the CLO-177 train merges.
- **Floor F-01**: `personDevice`; stub in 3.12.
- **M-11a** (envelope, table, screen item) and **M-11b** (kinds, update row).
- **T-05** uses source `member` and the same rows, answer path and
  `ask:member` kind; T adds its own columns by `ALTER TABLE`.
- **C-19** adds the `merge` action kind.
- Nothing in M-12 can be built before CLO-177 merges except the protocol
  types and the CLI parser.

#### 7. Proof steps (M2 proof "decide"; acceptance steps 9 and 26)

- The scripted Assistant (M-13b) proposes three decisions (a message to an own
  session, a launch from a brief, a mark reviewed); push opens each on a
  phone at `/?page=needs-you&id=…`; each is confirmed one per screen and its
  action is seen: the message in the session, the new session, the review
  mark.
- The Assistant is switched off before the third; it is still answerable and
  runs its action.
- The desktop shows "Answered on your phone · 10:42" for each.
- member-b sees none of them anywhere, and gets not-found answering one by
  id.
- A retried Confirm launches one session.
- The audit shows each action as the member's own call and zero connector
  calls.
- An answer action on a pictured question is refused at `present`.

**If CLO-177 lands late** (plan L): M1 does not wait for it. M2 merges with
M-11b and without M-12; `decide` moves to a follow-up release the reviewer
names. M-11b alone ships `recommend`, `order`, `open` and the `kinds`
declaration on all four calls. It still proves: screens drawn from typed
requests with references checked against the member; the update notice for
an older client in the conversation. The mobile gate's `kinds` declaration
(J) is met; the session-less decisions row of J waits for the follow-up.

#### 8. Open decisions

1. (reviewer) A person may **Dismiss** a proposal (picked: it keeps the person
   in control and is a wake event), or a proposal closes only by an option.
2. (reviewer) The receipt names the door the client declared (`phone`,
   `desktop`, `cli`), which decides nothing; the device id is recorded for
   audit. Pick: door for the words, device for the record; alternative: the
   receipt names the device's stored name.
3. (reviewer) Proposals ignore the workspace's questions setting (picked: the
   setting governs sessions asking), or a workspace with questions off also
   gets no proposals.
4. (owner) The push text "Your Assistant has a decision for you" carries no
   proposal text (picked: private on a lock screen), or the text clipped.
5. (owner) The CLI command name: `cloudfield decisions` (picked), or a
   `--decisions` flag on `cloudfield sessions --needs-you`.

Decided, not open: an answer in words to a proposal is refused; no screen
offers a words field on a proposal.

#### 9. Wording

| Surface | Text |
|---|---|
| Needs you row reason | Your Assistant proposes |
| Decision, reason heading | The Assistant's words |
| Option, no action, Assistant on | The Assistant carries this out |
| Option, no action, Assistant off | The Assistant is off: do this yourself |
| Option action, message | Sends to <session title>: <text> |
| Option action, launch | Starts a session in <workspace> with <agent>: <task> |
| Option action, answer | Answers <session title>'s question with <letter>: <label> |
| Option action, mark reviewed | Marks <session title> reviewed |
| Option action, mark reviewed, session still running | Marks <session title> reviewed and ends the session |
| Option action, close | Closes <session title> as merged / as abandoned |
| Option, written after outside | Written after reading text from outside your team. Read it before you confirm. |
| Option, written after teammate | Written after reading a teammate's text. Read it before you confirm. |
| Option, written after another session | Written after reading another session's text. Read it before you confirm. |
| Option, refused now | Can't run now: <server's error> |
| Button | Confirm |
| Pinned button, phone (proposal) | <option label>, one line; accessible name "Confirm B: <option label>" |
| Line above the pinned button (proposal) | <the chosen option's consequence>, one line |
| Check state line | PR #41 · Checks passing · **View checks** / PR #42 · Checks failing · **View checks** / PR #43 · Checks running · **View checks** |
| Check state line, read failed | PR #42 · Checks unknown: <server's error> |
| Button | Dismiss |
| Button | Next / Back |
| Receipt, this device | Answered on this phone · 10:42 / Answered on this computer · 10:42 |
| Receipt, other device | Answered on your phone · 10:42 / Answered on your desktop · 10:42 / Answered from the CLI · 10:42 |
| Action outcome | Done / Failed: <server's error> · Try again / Not sure it ran: <server's error> · Check the session |
| Withdrawn | Withdrawn by the Assistant |
| Subject ended | Its session ended, so this decision was withdrawn |
| Push title / body | Cloudfield / Your Assistant has a decision for you |
| Desktop notification | Your Assistant has a decision for you |
| Refusal (Assistant answers) | question q-… is your own decision; only you answer it, in Needs you or with `cloudfield answer` |
| Refusal (no signed-in device) | question q-… is your own decision; answer it in the Cloudfield app on a signed-in device or with `cloudfield answer` |
| Action outcome after a server restart | Not sure it ran: the server stopped while this ran · Check the session |
| Refusal (words) | a decision is answered with one of its options |
| Refusal (pictures request) | a decision has no session to take new pictures |
| Refusal (answer action on person question) | question q-… is for a person to answer in Needs you; offer an open target to it instead |
| Refusal (open limit) | present: at most 3 open decisions; 3 are open (q-…, q-…, q-…): withdraw one or wait for an answer |
| Refusal (options) | present: a decision offers 2 to 4 options; this one offers 5 |
| Refusal (pictures) | present: option b shows at most 4 pictures; it shows 5 |
| Refusal (subject pictures) | present: pictures need subject.run, the session whose captures they are |
| CLI list line | q-5h2k decision: Send the checkout session back to fix the failing check? |
| CLI option line | a  Send it back: the session gets this message and keeps working. Sends to run-…: "…" |
| CLI command line | cloudfield answer q-5h2k --option a |
| CLI after answering | decision q-5h2k: answered a (Send it back); sent to run-… |
| CLI footer | 2 decisions from your Assistant: cloudfield decisions |
| Guide | `docs/assistant-decisions.md`, linked from `docs/README.md` under the Assistant task; one line in `docs/assistant.md` pointing to it |

---

### Builder-sized steps

| Step | Release | Content | Sits on | Lines |
|---|---|---|---|---|
| M-11a.1 | M1 | Protocol types, `present_requests`, `internal/present` envelope, idempotency, hour limit, subject checks | S1 (or stub) | 600 |
| M-11a.2 | M1 | `screen` item with kinds `rule` and `memory`, `presentCaller`, `rule` envelope to `RuleSaver.SaveRuleRequest` | W's `assistant.go`, M-07 | 550 |
| M-11a.3 | M1 | `ScreenStep`, rule chip, their tests | S5 | 470 |
| M-11b.1 | M2 | `open`, `order`; stream, history and item rewrite for undeclared kinds, `kinds` on four calls | M-11a | 620 |
| M-11b.2 | M2 | `recommend` on W-14's columns, pick writer and version on reads | W-14 | 350 |
| M-11b.3 | M2 | Web screens for `recommend`, `order`, `open`, update notice, specs | M-11b.1 | 400 |

| Step | Release | Content | Sits on | Lines |
|---|---|---|---|---|
| M-12a | M2 | Rebuild migration, proposal store, session-query filters, cross-member store tests | CLO-177 merged | 1,180 |
| M-12b | M2 | `decide`, action checks, withdrawal sweep, attention rows, private event, push | M-12a, M-11a | 1,400 |
| M-12c | M2 | Answer path, actions as the person, retries, crash recovery, receipts in history | M-12b, W-03 | 1,320 |
| M-12d | M2 | Web wrappers, phone flow, receipt, update row; CLI; desktop; Android test | M-12c, W-14 | 1,340 |
| M-12e | M2 | Guide | all | 200 |

### What release C1 needs from these parts

| C1 part | Needs | From |
|---|---|---|
| C-11 (inference) | M-11a: the `screen` item and the rule chip, to show a proposal and its **Turn on** (C-11's proposal is drawn as a `screen` item, not as a `decide`) | M1 |
| C-02 (question class) | none of M-12's code; it edits `question_answer.go`, `question.go` and `attention.go` after M-12 in the H.4 order | M2 only for file order |
