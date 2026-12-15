## Rules

One part, M-07, in release M1. It also holds the server side of the Rules settings page next to Memory (M-09's methods) and the `rule` kind of `assistant.present` (F.1). The page itself, the `present` envelope (M-11a), the rule chip component (M-11a, `web/src/components/assistant/screens/rule-chip.tsx`, with this section's wording) and the memory store belong to other designers; where this section needs them it names the function it calls.

### M-07 Rules as rows (M1)

#### 1. Rule the part adds

A person's narrowing in plain words is stored at once as a rule row with their quoted words. A rule with a typed predicate is enforced: the server turns every matching call that would otherwise pass alone into a card, whether or not the rule's text was loaded. A rule without one is judged: the model applies it and can miss it. Until release C1 (part C-10), a rule can only make the Assistant ask more: every widening request is refused.

#### 2. Today

Opened on `main` at `77f8ddec7`.

- The approver is one closure: turn origin (`internal/assistant/confirm.go:62`), the grant decision (`:68-72`), then a switch where `grant.Pass` passes by grant (`:74-75`), `grant.Rules` tries an approval rule then auto-approval (`:76-80`), `grant.Refuse` refuses (`:81-82`); anything not passed raises a card or parks it (`:87-101`). Seam S3 turns this into an ordered gate list.
- Only `tierConfirmed` calls reach `Confirm` (`internal/assistant/tools/tools.go:410-425`); read and reversible calls do not (`:427`). Reversible methods: `run.pause`, `run.resume`, `assistant.remember`, `watch.create`, `watch.update` (`:80-81`, `:103`, `:109-110`); a relaying watch, a pause or resume of another member's session, and a resume that reopens an ended session or starts a sandbox for an open one that has none are raised to confirmed (`:265-267`, `:298-304`).
- What can pass alone today: a grant passes `question.answer` in a running turn (`internal/grant/decide.go:127` releases only `answer.questions`; the pass path is `:213-258`); an approval rule or auto-approval passes `run.launch`, `run.inject`, `run.kill`, `env.save` (`internal/grant/decide.go:92`, `internal/assistant/confirm.go:31-35`, `internal/assistant/rules.go:31-68`). A call with no running turn parks or is refused, never passes (`internal/grant/decide.go:384-447`).
- Method to capability map: `internal/grant/decide.go:105-123`; `Capability(method, confirmed)` at `:140-149`. `env.save` is restricted and names no capability (`:96-100`).
- Approval rules: key built only from typed params (`internal/assistant/rules.go:97-151`), server wording (`:172-215`), stored in `assistant_rules` (`internal/store/assistant_rules.go:12-38`), listed and revoked only from the member's own client (`internal/sshd/assistant.go:246-252`, `:254-280`).
- The person-or-agent check: `memberOnly` refuses a call from the Assistant's tool socket (`fromAssistant`, `internal/sshd/local.go:40-45`) or from a connector (`connIdentity.connector`, `internal/sshd/edge.go:33-50`), with "only you can change what the Assistant may do without asking, from the Cloudfield app or the cloudfield CLI" (`internal/sshd/assistant.go:246-252`). `grant.set`, `grant.revoke`, ceiling set and resume use it (`internal/sshd/grant.go:109`, `:159`, `:197`, `:229`). Preferences refuse a connector and any `domain.ViaFrom` call the same way (`internal/sshd/preference.go:85`, `internal/domain/domain.go:1129-1139`). A connection's device id is `connIdentity.device`; the tailnet dashboard's in-process client carries none (`internal/sshd/edge.go:52-56`), and grant writes record it (`internal/sshd/grant.go:50-55`).
- The quote check: `quoted(message, text)` returns the run of whole words of the member's latest message that `text` quotes, outside quoted lines and code blocks, at least `preference.MinWords` (3) words and `MinChars` (12) characters (`internal/assistant/preference.go:300-346`, `internal/preference/words.go:9-14`). It reads the message from `CurrentPrompt`, which is false in an autonomous turn and on a restored session before its first prompt (`internal/acphost/turn.go:532-540`; used at `internal/assistant/preference.go:216-220`). The prompt records no device (`internal/acphost/turn.go:525-530`); its origin records a door (`internal/assistant/card.go:56-78`, `internal/protocol/assistant.go:144-158`).
- Memory off and temporary chat: `memoryOff` (`internal/assistant/preference.go:114-132`). Secret scan on saved text: `internal/preference/preference.go:105-112`.
- Grant tables: `delegate_grants`, `delegate_grant_versions` (no rule column), capabilities as a CHECK list (`internal/store/migrate.go:3137-3180`). A member with any grant row or a Pause is "engaged" (`internal/store/delegate_grant.go:164-166`), which changes how every unattended call of theirs is decided (`internal/grant/decide.go:181-188`).
- Facts the server types about a call's target: the session (`domain.Run`: `WorkspaceID`, `MemberID`, `Branch`, `Extras []RunRepo` with `BaseBranch`, `RootRunID`, `ExtraWorkspaces()`; `internal/domain/domain.go:955-1090`, `:1230-1239`); a workspace is one repository with one `Origin` and `BaseBranch` (`internal/domain/domain.go:494-505`); a launch's `workspace_id`, `extra_workspace_ids`, `branch` (`internal/protocol/wire.go:648-710`); a pull request's target base (`RunPRTarget.BaseBranch`, `internal/protocol/runrepo.go:230-235`) and a merge's `ExpectedBase` (`:420-432`); a question's session (`internal/grant/decide.go:220-247`); the session's changed files in the newest `run.diff` event (`internal/store/memory.go:995-1029`, payload `internal/events/event.go:386-411`); close-check codes (`internal/protocol/close_check.go:9-16`); a terminal status (`internal/domain/domain.go:82`).
- Glob matching: `github.com/bmatcuk/doublestar/v4` is already a dependency (`go.mod:11`, used in `internal/memory/context.go`).
- `member_preferences`: `id` (`pref-…`, `internal/store/preference.go:126`), `member_id`, `workspace_id`, `text` (1 to 500), `enabled`, `source` (`assistant`, `settings`, `import`; `internal/protocol/preference.go:26-28`), `source_ref`, `created_at`, `updated_at`, `last_used_at` (`internal/store/migrate.go:2255-2267`).
- Cards are stored as JSON in `assistant_cards.card` (`internal/store/migrate.go:2494-2510`); `AssistantConfirmation.Rule` is the approval-rule offer (`internal/protocol/assistant.go:116`).
- The method name `assistant.rules` is taken by approval rules (`internal/protocol/assistant.go:32-33`). Handlers register from `init` (`internal/sshd/control.go:351-361`).

#### 3. Design

**Files.** All new unless marked.

| File | Holds |
|---|---|
| `internal/store/member_rules.go` | Table access, the one-transaction writer, lapse, hold, the memory budget selection |
| `internal/memberrule/predicate.go` | The closed predicate schema, its validation, scope and until types |
| `internal/memberrule/match.go` | Facts of a call and the match |
| `internal/memberrule/sentence.go` | The server's sentence for a rule |
| `internal/assistant/rules_gate.go` | The `narrowing` gate |
| `internal/assistant/present_rule.go` | The `rule` kind of `present`: checks, write, result |
| `internal/sshd/member_rules.go` | `assistant.memory.rules.*` handlers for the Rules page |
| `internal/protocol/member_rule.go` | Wire types and method names |
| `internal/assistant/instructions/rules.md` | Model instructions for the kind (S8 directory) |
| `internal/store/migrate.go` (edit) | One provisional migration (H.1), step 2 of the M migration list in the store section |
| `internal/protocol/assistant.go` (edit) | One field on `AssistantConfirmation`: `AskedBy` |
| `docs/assistant.md` (edit) | "Rules" beside "Approval rules" |

**Table.** One migration.

```sql
CREATE TABLE member_rules (
  id               TEXT PRIMARY KEY,                     -- 'rul-' + newID suffix
  member_id        TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  workspace_id     TEXT,                                 -- NULL = every workspace; no foreign key, as assistant_memory: a deleted workspace's rule keeps its scope, unreached
  work_id          TEXT,                                 -- a root session id; NULL = all work
  entry_id         TEXT UNIQUE,                          -- the rules/ entry (M-02); NULL only when held or forgotten
  words            TEXT NOT NULL CHECK (length(words) <= 500),
  source           TEXT NOT NULL CHECK (source IN ('message', 'setup', 'settings', 'import')),
  source_ref       TEXT NOT NULL DEFAULT '',             -- message id, 'setup:v1:q3', ''
  said_at          INTEGER NOT NULL,
  reason           TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 300),
  reason_by        TEXT NOT NULL DEFAULT '' CHECK (reason_by IN ('', 'person', 'assistant')),   -- same name and values as assistant_memory.reason_by
  until_at         INTEGER,
  until_event      TEXT CHECK (until_event IS NULL OR until_event GLOB 'session_ended:*' OR until_event GLOB 'session_merged:*'),  -- the same text form as assistant_memory.until_event (M-02)
  direction        TEXT NOT NULL CHECK (direction IN ('narrow', 'widen')),
  enforcement      TEXT NOT NULL CHECK (enforcement IN ('enforced', 'judged')),
  predicate        TEXT CHECK (predicate IS NULL OR json_valid(predicate)),
  state            TEXT NOT NULL CHECK (state IN ('active', 'superseded', 'retired', 'off')),
  ended_reason     TEXT NOT NULL DEFAULT '' CHECK (ended_reason IN ('', 'edit', 'off', 'undo', 'lapsed', 'lifted', 'forgotten')),
  held             INTEGER NOT NULL DEFAULT 0 CHECK (held IN (0, 1)),
  supersedes       TEXT REFERENCES member_rules(id),
  from_preference  INTEGER NOT NULL DEFAULT 0 CHECK (from_preference IN (0, 1)),
  keeps_history    INTEGER NOT NULL DEFAULT 1 CHECK (keeps_history IN (0, 1)),   -- set to 1 for all the member's rules when they turn memory_history on (M-02)
  grant_id         TEXT,
  grant_version    INTEGER,
  confirmed_via    TEXT NOT NULL DEFAULT '',             -- dashboard | phone | desktop | cli | setup | server
  confirmed_device TEXT NOT NULL DEFAULT '',
  applied_count    INTEGER NOT NULL DEFAULT 0 CHECK (applied_count >= 0),
  last_applied_at  INTEGER,
  reviewed_at      INTEGER,
  created_at       INTEGER NOT NULL,
  changed_at       INTEGER NOT NULL,
  CHECK (direction = 'narrow' OR enforcement = 'enforced'),
  CHECK ((enforcement = 'enforced') = (predicate IS NOT NULL)),
  CHECK (until_at IS NULL OR until_event IS NULL),
  CHECK (direction = 'narrow' OR grant_id IS NOT NULL),
  CHECK ((grant_id IS NULL) = (grant_version IS NULL)),
  CHECK (held = 0 OR (direction = 'narrow' AND enforcement = 'enforced' AND words = '' AND reason = '' AND entry_id IS NULL)),
  CHECK (held = 1 OR ended_reason = 'forgotten' OR (words <> '' AND entry_id IS NOT NULL)),
  CHECK (CASE state WHEN 'active' THEN ended_reason = '' WHEN 'superseded' THEN ended_reason = 'edit'
         WHEN 'off' THEN ended_reason = 'off' ELSE ended_reason IN ('undo', 'lapsed', 'lifted', 'forgotten') END),
  FOREIGN KEY (grant_id, grant_version) REFERENCES delegate_grant_versions(grant_id, version) ON DELETE CASCADE
);
CREATE INDEX member_rules_gate ON member_rules(member_id, state, enforcement);
CREATE INDEX member_rules_supersedes ON member_rules(supersedes);

CREATE TABLE member_rule_events (
  id        INTEGER PRIMARY KEY,
  rule_id   TEXT NOT NULL REFERENCES member_rules(id) ON DELETE CASCADE,
  member_id TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  kind      TEXT NOT NULL CHECK (kind IN ('saved', 'edited', 'off', 'on', 'undone', 'lapsed', 'held', 'lifted', 'dismissed')),
  at        INTEGER NOT NULL,
  via       TEXT NOT NULL,
  device    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX member_rule_events_rule ON member_rule_events(rule_id, id);
```

Decisions the plan left open, one line each:
- `work_id` is the plan's predicate field `session_tree`, kept as a scope column so a judged rule can be scoped to one session tree too; the stored predicate never carries it.
- `member_rule_events` holds no words, so a Forget purges words from `member_rules` and the entry and nowhere else.
- `from_preference` marks rows the switch-on sync writes from `member_preferences` (D.10; the switch-on sync of M-02): they never changed what passed, so they load after every other rule and never cause the overflow hold below.
- No FK on `work_id`: the gate compares ids, and the write checks the session is the member's own root session.

**Grant versions.** M adds no column to `delegate_grant_versions` and a narrowing writes no grant version. Why: a grant version is a set of capabilities per workspace (`internal/store/migrate.go:3146-3164`), so a narrowing on a branch or a path cannot be written as one, and writing a first version for a member with no grant would make them engaged and change how all their unattended calls are decided (`internal/grant/decide.go:181-188`). H.3 keeps the grant tables to C1 and C2. C1 adds `rule_id` and `words` to `delegate_grant_versions` with the first writer that needs them (C-10 **Turn on**, C-12 setup); the `member_rules.grant_id`/`grant_version` columns exist from M so C1 does not rebuild this table. When C1 adds `words` there, its Forget path must purge them too (D.6).

**Rule row and memory entry.** The row is the truth for enforcement; the `rules/` entry is the readable document. One function writes both in one transaction:

```go
// internal/store/member_rules.go
func (d *DB) AddMemberRule(ctx context.Context, w RuleWrite) (*MemberRule, error)          // opens the transaction
func addMemberRuleTx(ctx context.Context, tx *sql.Tx, w RuleWrite) (*MemberRule, error)  // C1's grant writer calls this inside its own tx
```

`addMemberRuleTx`, in order: checks the member's active-rule count (limit 200) and an identical active rule (same normalized words, scope, direction, predicate: returns it, writes nothing); if `w.Supersedes` is set, moves that row to `superseded`/`edit` after checking `w.BaseChangedAt` against its `changed_at` (else `ErrConflict`); if `w.Merges` is set, sets each listed rule `off` (`ended_reason` `off`, entry `retired`), refusing the whole write when any is not an active judged rule of the member; generates the rule id, then calls M-02's `putRuleEntryTx(ctx, tx, member, ruleID, MemoryWrite{Kind: rule, Slug, Body: words, Scope, SourceKind, SourceRef, Trust: person, Confirmed: true, SaidAt, Reason, ReasonBy, Until, Supersedes: <old entry id>})` and stores the returned id in `entry_id`; inserts the row; inserts a `saved` or `edited` event; writes an audit entry (method `assistant.memory.rules.add` or `assistant.memory.rules.edit`) in the same transaction, as grant writes do (`internal/store/delegate_grant.go:316`). Every later state change (`off`, `on`, `undo`, `lapse`, `lift`) updates the row, calls M-02's `setRuleEntryStateTx(ctx, tx, member, entryID, state)` (rule `active` to entry `active`; `superseded` to `superseded`; `off` and `retired` to `retired`), and adds an event, in one transaction. The slug is `[a-z0-9-]`, at most 48 characters, from the first words; a clash takes a `-2` suffix.

**Predicate.** JSON, decoded with unknown fields refused:

```text
predicate {
  capability?: one of answer.questions | answer.permissions | act.message | act.launch | act.steer | act.close | act.pr_create | merge.when
  class?:      refused in M ("method classes are not available yet"); accepted once C-04 exists
  repo?:       a workspace id the member reaches
  branch?:     a branch name, or a pattern with '*' (path.Match on the name), at most 200 bytes
  path_glob?:  1 to 8 doublestar globs, each relative, no '..', at most 200 bytes
}
scope { workspace?: id | null, session_tree?: root session id | null }
until { at?: date or time, at most 1 year ahead | event?: { kind: session_ended | session_merged, session: id } } | null
```

An empty predicate `{}` is valid: every call in scope that could pass alone. `observe` is refused as a capability: it gates no call. `env.save` cannot be typed: it names no capability (`internal/grant/decide.go:96-100`).

**What M can enforce.** The gate sees only confirmed-tier calls (`internal/assistant/tools/tools.go:410-425`), so the methods a capability covers in M are those of `internal/grant/decide.go:105-123` minus reversible calls: `act.steer` covers `run.mode.switch` and a pause or resume that the socket raised to confirmed, and never the member's own pause, nor the member's own resume of an open session that has a sandbox; `act.message` covers `run.inject`, `run.room.post` and a relaying watch. The chip sentence lists only what the gate sees. A request that names only calls the gate never sees (for example "ask me before you pause anything") is never offered as enforced: it is saved judged.

**Fresh facts for a path rule.** Before the gate decides a call that an active `path_glob` rule of that member could cover (same member, scope and capability), the server reads the changed paths of every checkout of the session the call names (its own and each extra repository's) at that moment, and matches against them. The read answers only with paths read after the call arrived, from every checkout, or with an error; it never answers with an earlier snapshot. An error, a timeout or a checkout it cannot read counts as matching, so the call is a card. The first task of M-07 settles how a checkout in a VM is read, with `TestPathRuleBetweenSnapshots` in hand.

**Facts of a call** (`memberrule.Facts`, built by `match.go` from the store, never from text the model wrote):

| Call | Session | Workspaces (`repo`) | Branches (`branch`) | Changed paths (`path_glob`) |
|---|---|---|---|---|
| `question.answer` | the question's session | the session's and its extras | the session's branch and its base branch | a fresh snapshot of the session (above), else its newest `run.diff` when no path rule could cover the call |
| `run.input.respond`, `run.inject`, `run.kill`, `run.close`, `run.archive`, `run.relaunch`, `run.mode.switch`, `run.pause`, `run.resume` | `run_id` | same | same | same |
| `run.pr.create` | `run_id` | same | the session's branch and `target.base_branch` (or the session's base when empty) | same |
| `run.pr.merge` | `run_id` | same | the session's branch and `expected_base` (unknown when empty) | same |
| `run.launch`, `template.launch` | none | `workspace_id` and `extra_workspace_ids` | `branch` param and the workspace's base branch | none |
| `run.room.post`, watches | the session named | same | same | same |

**Match.** A rule matches a call when all of these hold: it is `active`, `narrow`, `enforced`; its `workspace_id` is NULL or the call's session (or launch) workspace; its `work_id` is NULL or the session's `RootRunID` (or its own id when it is a root); the call's capability is the predicate's (or the predicate has none); `repo` is among the call's workspaces; `branch` matches one of the call's branches; one of the changed paths matches one `path_glob`. A fact the predicate names but the call lacks (a launch has no changed paths) does not match, except that an unknown value fails closed and matches: a snapshot that cannot be taken or read, a truncated snapshot, a session with commits (`Run.LastCommit` set) and no snapshot, a merge with no `expected_base`. A path rule covers the named session.

So "ask me about database migrations first" is typed as `predicate {path_glob: ["**/migrations/**"]}` in the scope workspace; the matching calls are the calls of the table above that name a session whose fresh snapshot lists a path under a `migrations` folder. The diff watch's `snapshotNow` (`internal/gitengine/diffwatch.go:36-41`, `:829-838`) is paced for the dashboard; the gate needs a read at call time, so M adds one exported engine method in a new file, `(*Engine).SnapshotRun(ctx, run) (events.RunDiffPayload, error)`, which reads every checkout of the run at call time, bounded by the existing snapshot time limits (`internal/gitengine/diffwatch.go:27-31`). A rule matches on typed facts only; a rule about the words of a task is saved judged.

**Who writes the predicate.** The model proposes one in the `rule` request. The server validates it against the schema above and writes the sentence the person sees from the predicate alone (`sentence.go`). The model never writes the chip text. A judged request may carry `nearest`, a predicate the server validates and offers on the chip as **Enforce this**; the tap is the person's Edit. The enforced rule keeps the source and the said-at time of the words it enforces; the rule's events record the tap with its own time and device. A person never makes a rule enforced by typing: a predicate reaches a row only from a validated `rule` request (its `predicate` or `nearest`), carried by request id.

**The `rule` kind of `present`** (the envelope, `key`, `subject`, `reason` and the request store `present_requests` are M-11a's, in M1). `present` calls this part through its `present.RuleSaver` interface, implemented here in `internal/assistant/present_rule.go`:

```go
func (s *Service) SaveRuleRequest(ctx context.Context, member domain.MemberID, prompt acphost.UserMessage, havePrompt bool,
	origin protocol.AssistantOrigin, requestID string, body json.RawMessage) (protocol.PresentRuleResult, error)
```

The result is `PresentRuleResult {state: shown | parked | refused, rule_id?, enforcement?, sentence, reason?}`, carried in `PresentResult.Rule`. A parked request is stored by M-11a with state `parked` in `present_requests`; `assistant.memory.rules.add {request_id, payload_hash}` reads its body there.

```text
body (rule) {
  words:       the person's words, <= 500 characters
  reason?:     { quote: words of the same message } | { summary: <= 300 characters }
  direction?:  narrow (default) | widen
  predicate?:  as above, or absent for judged
  nearest?:    a predicate, only when predicate is absent
  scope:       { workspace?, session_tree? }
  until?:      as above
}
-> { request_id, state: shown | parked | refused(reason), rule_id?, enforcement?, sentence }
```

Checks, in order; the first that fails decides:
1. The release switch `-assistant-memory` (feature `assistant-memory` in `server.info`, default off) is on. This is `present`'s step 1 (M-11a), with M-14a's refusal text; this function does not repeat it.
2. The turn is a person's: origin is not a connector (`Origin.Door`) and `CurrentPrompt` returns a message. Else `refused`: "Rules come only from your own message in the Cloudfield app." A wake turn always fails here.
3. The quote check: `quoted(msg.Text, body.words)`, unchanged; a reason quote is checked the same way. The secret scan of `internal/preference/preference.go:105-112` runs on the words and the reason.
4. `direction = widen`: `refused` with the sentence in the wording list. Why: a stored widening nothing enforces would show the person a promise the server does not keep, and C.5 requires the chip to state how many of the last 20 decisions it would change, which needs W-13's records and C-10's gate.
5. At most 3 rule requests per message (as `maxSavesPerTurn`, `internal/assistant/preference.go:27`).
6. Predicate, `nearest`, scope and until validate; the member reaches `scope.workspace` and `repo` (`resolveActor(...).Reaches`, `internal/sshd/preference.go:70-75`); `session_tree` is a root session the member owns in that workspace. A failure returns `refused` with the exact field and reason, so the model corrects it.
7. Where the context stands: the context level (W-17) is `person` or `server`, memory is on and the chat is not temporary (`memoryOff`). Then the row is written (`AddMemberRule`, source `message`, `source_ref` the message id, `confirmed_via` the door) and the result is `shown`. Otherwise the request is stored `parked` and the chip shows **Save rule**; nothing is written until the person taps it (`assistant.memory.rules.add` with the `request_id`). Memory off and temporary chat park because nothing personal is written there without the person's own tap. Why `server` passes: server text is typed records, and the quote already binds the words to the person's message. Why lower levels park and do not refuse: a person often says a rule right after the Assistant read a session report, and a tap from their device is their own act.

M reads the level with W-17's `level.Of(ctx)` (interfaces in section 6). An error or a context with no level is `outside`, so the request parks for a tap.

**The gate.** `narrowing`, in `internal/assistant/rules_gate.go`, registered in S3's pinned list. The order, the same statement as in M-05: `authority` (the grant decision; S3's name) → W-17's `level` gate → `private-read` (M-05) → `narrowing` (M-07) → `grant-pass` → `approval-rule` → `auto-approval` → `raise`. C-10's widening gate goes after `narrowing`, so a widening never replaces a narrowing. Names other than M's two are S3's and W's. When both M gates match, `private-read` answers first and `narrowing` does not count that call.

```go
// rules_gate.go
type narrowed struct {
	Rule     string // rule id; for the overflow hold, the rule left out
	Overflow bool
}
func (s *Service) narrowing(ctx context.Context, m *member, c *protocol.AssistantConfirmation, d grant.Decision) (*narrowed, error)
```

- Inputs: the member, the call (method, params, `OtherMember`), the decision `d`. It reads the member's `active` `enforced` `narrow` rules from the store on every call (index `member_rules_gate`), never from loaded text.
- `d.Kind` is `Pass` or `Rules` and a rule matches: the gate returns the rule; the list skips every pass gate and raises: `c.Rule = nil` (no approval-rule offer on this card), `c.AskedBy = {rule_id}`. The card's words are read from the rule when the card is served, never stored in the card, so Forget leaves no copy. A card whose rule row is gone shows no line; a held rule's card shows "Asked because of a restriction you kept", with no words.
- `d.Kind` is `Refuse`: unchanged. `CardOnly` or `Park`: unchanged; a match is still counted.
- Several match: the card names the one with the narrowest scope (`work_id`, then `workspace_id`, then all), then most predicate facts, then the newest.
- Store or fact read error: fails closed. The call raises a card whose reason is "your rules could not be read: <error>".
- Overflow hold: each active judged rule not from a preference that is not in the context's loaded set (M-03: what its `MEMORY.md` part 1 holds plus what its delta block has shown) matches every call in its scope, with `Overflow` set. The gate reads that one set; it never recomputes what fits. With `-assistant-memory` switched off after it was on, M-03 still writes and loads the rules part (M-14a), so the loaded set and the hold work exactly as while on; preference rules load through today's notes.
- Connector turns: a card either M gate raises (`AskedBy` set, or the `private-read` card) is decided only by the member in a Cloudfield client, never by a connector: `connectorCard` returns it `AetherOnly`, so a connector sees "Waiting for your approval in Cloudfield" (`internal/protocol/assistant_ask.go:37`) and an `assistant.ask` decision on it is refused (`internal/sshd/assistant_ask.go:182-185`). Other cards stay as today.
- In a wake turn the gate's answer is the same; W-12's wake door result (pass, park, refuse) turns "raise" into park. The gate never returns pass, so a narrowed wake call parks or is refused.
- Counting: each match increments `applied_count` and sets `last_applied_at`, in the gate, after the card is raised. Judged rules are not counted by M; their count comes from W-13's record of rules used, read at list time, and shows "not counted" while that record names none.
- Switch off: with `-assistant-memory` switched off after it was on, the rules already saved keep applying exactly as while on: the gate enforces every enforced narrowing, judged rules still load in the rules part of `MEMORY.md`, and nothing is held because a rule was not loaded (M-14a). No new rule can be saved and none edited while it is off; **Off**, **Lift** and **Forget** stay reachable on the Rules page. On a server where it was never on, no rule exists and the gate matches nothing. Memory off and temporary chat do not change it either (D.8).
- Approval rules stay where they are, on their own page, unchanged; the Rules page and the Approval rules page each link to the other in one line. An enforced narrowing wins over an approval rule, auto-approval and a grant pass: all three are earlier widenings by the person, and the newer narrowing names the call. `assistant.memory.rules.list` reports, per narrowing, the approval rules it overrides (same capability through `run.launch` to `act.launch`, `run.inject` to `act.message`, `run.kill` to `act.close`, and a workspace equal to or inside the rule's scope).
- A card a person approved before the rule was saved is not asked again, nor is a watch relay its card approved (`internal/grant/decide.go:482-503`).

**No silent wait.** Every call M-07 makes wait is a card the person sees at once, in a conversation turn and in a wake turn alike:
- In a conversation turn the card is raised as any card, so today's card push (`internal/push/cards.go`) sends it; M adds no delay of its own. In a wake turn the call parks, and W-12's parked card is a pending card that pushes and lists in Needs you when it parks (needs table, section 6). The push and the item open the card itself (W-08), where Approve or Deny is one tap. The push summary hides the rule's words (`push.Card.Private`, `internal/push/cards.go:30-38`); the card shows them.
- The card names what made the call wait: the rule's words (card line), "a restriction you kept" for a held rule, the left-out rule's words for the overflow hold, the read error, and for a path rule whose files could not be read, that error.
- `assistant.memory.rules.list` returns per rule, held rules included, `waiting {count, oldest_at, items: [{kind, id, run_id, workspace_id, since}]}` (the field names of M-09's client, pages.md) from the member's own pending and parked cards whose `AskedBy` names it; each is `kind: card` with the card id, since a narrowed call, `question.answer` included, waits as a card. M-09 shows it on the rule's row ("Waiting on you"), the session page shows the line for its own cards, and the brief counts them; those surfaces are M-09's and their owners', this part supplies the data.
- A waiting card lasts until it is decided, expires or its session ends; nothing M-07 holds is without a card.
- A rule request waiting for a tap (parked, **Save rule**) blocks no call, and neither does a quarantined entry (M-04).

If S3 is not on `main` when M builds, the stub layout is the same as in M-05: `approver` (`internal/assistant/confirm.go:54`) calls, after the grant decision `d` is computed and the context level is read, first returns the refusal when `d.Kind` is `Refuse`, then calls `privateReadGate`, then `narrowing`, and only then the switch on the other kinds; each gate returns early with a card. A refusal is never turned into a card. This gives the pinned order authority → level → private-read → narrowing → pass gates → raise. Both gates move into the list when S3 lands.

**States.**

| From | Event | To | Who |
|---|---|---|---|
| (none) | saved (request shown, **Save rule**, added on the page as judged, setup, preference sync) | `active` | person's message or tap; server for the preference sync |
| `active` | **Edit** | `superseded` (`edit`); the new row `active`, `supersedes` = old | person |
| `active` | **Off** | `off` | person |
| `off` | **On** | `active`; refused when `until_at` passed: "This rule ended on <date>. Set a new end with Edit." | person |
| `active` | **Undo** within 24 hours of the row's `created_at` | `retired` (`undo`); if it superseded a row, that row returns to `active` | person |
| `active` | `until_at` passed, or its event happened | `retired` (`lapsed`) | server, on read |
| `active` enforced narrow | Forget of its words | stays `active`, `held = 1`, words, reason and `entry_id` cleared | M-06's Forget transaction calls `HoldRuleForForgetTx` |
| `active` judged, in the overflow hold when its words are forgotten | Forget of its words | stays `active`, `held = 1`, `enforcement` `enforced` with predicate `{}`, scope kept, words, reason and `entry_id` cleared: the restriction it held stays until **Lift** | same; the first task of M-07 settles how the purge transaction knows the rule is held, starting from the latest render's `unloaded` record (M-02's `SetUnloadedRules`) |
| `active`/`off` judged, otherwise | Forget of its words | `retired` (`forgotten`), words and reason cleared | same |
| held | **Lift** | `retired` (`lifted`) | person |
| `retired` (`lapsed`) | **Keep** | an Edit with a new end or none | person |
| `retired` (`lapsed`) | **Remove** | sets `reviewed_at`; the row stays in History | person |

- `supersedes` is set only by the person's Edit (or Keep). A `rule` request from the model only adds.
- Lapse is computed on read: the gate, `assistant.memory.rules.list`, `assistant.memory.rules.read` and `RulesForMemory` call `lapseDue(ctx, tx, member, now) error` first, which retires every due row and its entry in one transaction. M-06's minute sweep also calls `lapseDue` for members with due rule entries, so a rule and its entry lapse together. `session_ended:<id>` is due when the session's status is terminal; `session_merged:<id>` when the session's close check reports `merged_pull_request` (`internal/protocol/close_check.go:25-38`).
- Saving a parked request, Edit and Keep re-run checks 4 to 6 of the request.
- **Added on the page** (`assistant.memory.rules.add` with words, no request id): the person types the words, an optional reason, scope and end, with the Assistant on or off and with memory on or off; it needs the release switch on. The row is always a judged narrowing, source `settings`, `reason_by` `person`; the method accepts no predicate and no direction. Typing alone never makes a rule enforced or a widening. With `merges` the new judged rule replaces the listed judged rules, which go `off` in the same transaction.
- Edit of a row with `keeps_history = 0` (from a preference, D.6, until the member turns `memory_history` on) overwrites the words in place through M-02's erase-on-edit and tombstone path instead of making a new row.
- The hold function, called inside M-02's purge transaction, idempotent so a replay after a restored backup does the same:

```go
func HoldRuleForForgetTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string) error
```

**Precedence.** In M every rule narrows, so any match asks. From C-10: among rules of one direction the narrower scope wins, then the newer; a widening never replaces a narrowing; only the person's **Off** on the narrowing does.

**Budget.** `func (d *DB) RulesForMemory(ctx, member) (loaded, left []MemberRule, bytes int, err error)`, which M-03 calls to render part 1 of `MEMORY.md` and the gate calls for the overflow hold. Order: enforced rules first (oldest first), then judged rules not from preferences (newest first), then rules from preferences (newest first). M-03's render loads them in that order into part 1: its own 6 KiB first, then the bytes part 3 lends, up to 16,384 bytes minus part 2 minus 200 (M-03, "Line rules"). What one render loads, with what that context's delta block shows later, is the context's loaded set, and the gate's overflow hold reads that set (above). `budget.limit` 6,144 on the list is part 1's own budget, past which rules take index space. Enforced rules are checked in code wherever they fall. A judged rule left out that is not `from_preference` triggers the overflow hold and the Rules page banner. A held rule renders as one server line without words. With the member's memory off or in a temporary chat the rules part still renders, judged rules included, so switching memory off never widens what passes.

**Preferences become judged rules** (D.10; the switch-on sync, stated once in M-02). M-07's migration is step 2 of the M migration list in the store section and only creates `member_rules` and `member_rule_events`; it copies, moves and drops nothing. While `-assistant-memory` is off, `member_preferences` stays the only source of truth. At switch-on, M-02's `SyncPreferencesIntoMemory` writes, for each preference `pref-X`, the entry `pref-X` and the judged narrow rule `rul-X` (`from_preference = 1`, `keeps_history = 0`, state `active`, or `off` for a disabled preference with its entry `retired`) through `importPreferenceRuleTx` (M-02 states it: it keeps the id mapping and skips the 200-rule count and the identical-rule check) and M-02's `putRuleEntryTx`, then sets the entry's `rule_id`. No reason, until, applied count or last applied date is invented: `last_used_at` counted listings, not applications, so it stays on the entry; `said_at` is the preference's `created_at`. While the switch is on, every M-07 write to a `from_preference = 1` rule (`assistant.memory.rules.edit`, `set_state`, and the Forget hold path) calls M-02's `mirrorPreferenceTx` in the same transaction, so `member_preferences` shows the same text and on or off state. Dropping `member_preferences` and the mirror is part M-15, a follow-up.

**A legacy save follows these checks.** With the switch on, `aether_remember` (`assistant.remember`, `internal/assistant/preference.go:204-264`) saves a judged rule only as a `rule` request would: checks 2 (a person's turn), 3 (the quote and the secret scan), 5 (three per message) and 7 (the context level) of the `rule` kind run first. It has no chip to park on, so where check 7 would park, it is refused ("preferences are saved only from a conversation that has read nothing but the member's words and server records; send a rule request with aether_present so the member can tap Save rule"). A `replaces` id is refused ("a saved rule is changed only by the member, with Edit in Settings → Rules; save the new words without replaces"): only the person's Edit replaces a rule's words. The rest of the save is M-02's preference adapter. With the switch off, `aether_remember` is today's.

**Server methods for the Rules page.** In `internal/sshd/member_rules.go`. Every one first runs `memberOnly` and refuses `domain.ViaFrom(ctx) != ""`, as `internal/sshd/assistant.go:246-252` and `internal/sshd/preference.go:85` do; none is in `internal/ops`, so no connector or Assistant surface offers them. They read and write the store directly, not through the Assistant service, so they work with the Assistant off. Every query is `WHERE member_id = ?`; another member's id answers exactly as a missing one. `edit`, `set_state`, `undo` and `lift_hold`, which can end or relax a restriction, also need a signed-in device: until Floor F-01's check, `connDevice(ctx) != ""` (`internal/sshd/question_answer.go:389-394`), as M-02's memory methods do; a call with none is refused ("rules are changed only by you in the Cloudfield app or CLI on a signed-in device") and the device is stored on the event row. A rule saved from a turn whose prompt carried no device only makes the Assistant ask more, so it needs none in M; C-10's **Turn on** needs one.

| Method | Params | Result | Notes |
|---|---|---|---|
| `assistant.memory.rules.list` | `view: active | ended | all`, `workspace_id?` | rules with sentence, words (or held), enforcement, scope names, until, `said_at`, reason and its source, `applied_count`, `last_applied_at`, state, `ended_reason`, `lapsed`, `overrides` (approval rule ids), `waiting` (per rule and per hold, "No silent wait" above); `budget {bytes, limit: 6144, left_ids}` | runs `lapseDue` first |
| `assistant.memory.rules.read` | `id` | the rule, its supersede chain both ways, its events | |
| `assistant.memory.rules.add` | either `request_id` and `payload_hash` (a parked `rule` request in `present_requests`, and the hash of its stored content the person saw, M-11a), or `words`, `reason?`, `scope?`, `until?`; optional `merges: [ids]` | the rule | with `request_id`: refused unless `payload_hash` equals the stored row's, checked in the save's transaction; re-checks, source `message`, `confirmed_device` from `connIdentity.device`; with words: a judged narrowing only, source `settings`; no predicate or direction accepted; `merges`: active judged rules of the member set `off` in the same transaction, refused when any is enforced or not the member's |
| `assistant.memory.rules.edit` | `id`, `expected_changed_at`, `words?`, `reason?`, `until?`, `scope?`, and either `nearest_of` (a request id whose validated `nearest` becomes the predicate) or `judged: true` | the new rule | source `settings` and the edit's time as `said_at`; with `nearest_of` and no `words`, the source and `said_at` of the words it enforces, and the tap's time and device on its event; `until: null` clears the end, `scope: null` sets every workspace; keeps the old predicate unless one of the two is given; refuses `widen` |
| `assistant.memory.rules.set_state` | `id`, `expected_changed_at`, `state: off | active` | the rule | **Off** and **On** |
| `assistant.memory.rules.undo` | `id` | the rule, and the restored one if any | 24-hour window |
| `assistant.memory.rules.lift_hold` | `id` (a held rule) | the rule | **Lift** |
| `assistant.memory.rules.remove` | `id` (a lapsed rule) | the rule | **Remove**: sets `reviewed_at`; the row stays in History |

No `turn_on` method is in M; a widening's **Turn on** arrives with C-10. With `-assistant-memory` off, `list`, `read`, `set_state` to `off` and `lift_hold` still work for a member who has rules (the Rules page stays listed, read-mostly, M-14a); `add`, `edit`, `set_state` to `active`, `undo` and `remove` answer M-14a's text, "the Assistant's memory is not switched on on this server". Forget of a rule's words is M-02's `assistant.memory.forget` on its `rules/` entry, also allowed while off.

**Wire.** `internal/protocol/member_rule.go`: `MemberRule`, `MemberRulePredicate`, `MemberRuleScope`, `MemberRuleUntil`, `RulesListParams/Result`, one params type per method above, `PresentRuleBody` (field `words`), `PresentRuleResult`. `AssistantConfirmation` gains `AskedBy *AssistantAskedBy` (`rule_id`, `overflow`), with `words` filled when served.

**Limits** (to measure): 200 active rules per member (today's preference limit); words 500 characters; reason 300; 8 globs of 200 bytes; until at most 1 year; 3 rule requests per message; Undo for 24 hours (the same window as the memory chip's Undo, M-04); rules part of `MEMORY.md` 6 KiB. The `rule` body's fields (`words`, `predicate`, `scope`, `until`, `reason`) are named in the `aether_present` description; its measured size is in the screens section (762 bytes for the M1 tool, which offers only `rule`). The remaining field rules live in the instructions file and in the refusal messages, which name the field and the kind of failure and never repeat the value sent (W-302).

#### 4. Requirements with named tests

Store (`internal/store/member_rules_test.go`):
- `TestMemberRuleWriteIsOneTransaction`: a failing entry write leaves no rule row, event or audit; a failing row insert leaves no entry.
- `TestMemberRuleChecks`: the CHECKs refuse a judged widening, an enforced rule without a predicate, both untils, a widening without a grant version, a held rule with words, a state with the wrong `ended_reason`.
- `TestMemberRuleDuplicateReturnsExisting`: the same words, scope and predicate return the active row and write nothing.
- `TestMemberRuleEditSupersedes`: Edit makes the old row `superseded` and links the new one; a stale `expected_changed_at` is `ErrConflict`.
- `TestMemberRuleUndoRestoresSuperseded`: Undo of an Edit retires the new row and reactivates the old; after 24 hours Undo is refused.
- `TestMemberRuleLapsesOnRead`: past `until_at`, a terminal session, a merged session each retire the rule as `lapsed` on the next read, with its entry `retired`.
- `TestMemberRuleForgetKeepsHold`: `HoldRuleForForgetTx` on an enforced narrowing keeps it active and enforced with no words; on a judged rule retires it; run twice, the same result.
- `TestOverflowHeldAcrossForget`: 7 KiB of judged rules; the one left out holds its scope; Forget of its words keeps it `active`, `held`, enforced with predicate `{}`, and the next call in its scope is still a card until **Lift**.
- `TestMemberRuleLimit`: the 201st active rule is refused with the count.
- `TestRulesForMemoryOrder`: enforced first, preferences last, 6 KiB filled, `left` lists the rest.
- `TestPreferenceSyncWritesJudgedRule`: at switch-on each preference becomes one judged narrow rule with the mapping `pref-X` entry to `rul-X` rule (both `rule_id` and `entry_id` set), `said_at = created_at`, no reason, `off` for a disabled one, `from_preference = 1`, `keeps_history = 0`; `member_preferences` is unchanged. The sync's other tests and the mirror's are M-02's.
- `TestRuleEditMirrorsPreference`: with the switch on, Edit, Off and On of a `from_preference` rule change `member_preferences` in the same transaction; a failing mirror write leaves the rule unchanged.
- `TestMemberRuleMergeTurnsMergedOff`: `add` with `merges` writes one judged rule and sets the listed ones `off` in one transaction; an enforced or another member's id refuses the whole write.
- `TestMemoryHistorySetsKeepsHistory`: turning `memory_history` on sets `keeps_history = 1` on every rule of the member and no other member's.
- Across members: `TestMemberRulesNeverCrossMembers`: member B's list, read, add (with A's request id), edit, set_state, undo, lift_hold, remove and `RulesForMemory` never return, change or count member A's rows, and A's rule id given by B answers as missing, byte for byte.

Predicate and match (`internal/memberrule/*_test.go`):
- `TestPredicateClosedSchema`: unknown keys, `class`, `observe`, an absolute or `..` glob, a ninth glob, a bad branch pattern are refused with the field named.
- `TestMatchFacts`: one case per row of the facts table, including launch never matching `path_glob`.
- `TestMatchFailsClosed`: read error, truncated snapshot, commits without snapshot, a merge with no `expected_base` each match.
- `TestNarrowingTakesFreshSnapshotForPathRule`: a session's newest `run.diff` lists no migration; its checkout now holds `db/migrations/0003.sql`; with an active path rule the gate takes a fresh snapshot and raises a card; when the snapshot fails the call is a card with the error; with no path rule that could cover the call, no snapshot is taken.
- `TestPathRuleBetweenSnapshots`: the diff watch has just snapshotted and is inside its minimum interval; the session then writes `db/migrations/0004.sql` in its checkout, and in a second run in an extra repository's checkout; the next call is a card both times; a checkout that cannot be read makes a card naming the error.
- `TestUntypedActionsSavedJudged`: a request whose predicate covers only calls the gate never sees is saved judged, and its sentence claims no enforcement.
- `TestSentenceFromPredicateOnly`: the sentence is the same whatever the request's words, and never lists `run.pause` for `act.steer` unless raised.

Gate (`internal/assistant/rules_gate_test.go`):
- `TestNarrowingTurnsGrantPassIntoCard`: a member with grant `answer.questions`; a session whose diff lists `db/migrations/0002.sql`; `question.answer` raises a card naming the rule; without the rule it passes by grant.
- `TestNarrowingBeatsApprovalRuleAndAutoApproval`: `run.inject` under an approval rule and under auto-approval raises a card with no rule offer.
- `TestNarrowingLeavesRefusalAndParking`: `Refuse` stays a refusal; `Park` stays parked and the match is counted.
- `TestNarrowingReadsStoreNotMemory`: a rule left out of `MEMORY.md` still turns its call into a card.
- `TestNarrowingOverflowHold`: a judged rule left out holds every passable call in its scope, and its card names that rule's words.
- `TestOverflowUsesContextLoadedSet`: a judged rule loaded only through the index space part 3 lent does not hold; a rule added mid-conversation that the delta block only counted holds in that context and not in a newer context that loaded it.
- `TestSwitchOffAfterOnStillLoadsRules` (M-14a's, gate half): after the switch goes off, an enforced narrowing still cards its calls, a judged rule from a message is in the context's loaded set and holds nothing, and Off, Lift and Forget of a rule still work while add and Edit answer the off text; `TestSwitchNeverOnBehavesAsToday` (M-14a) holds the never-on case.
- `TestConnectorCannotEchoNarrowing`: a connector turn's `run.inject` that a narrowing (and, the same, the private-read gate) turns into a card shows the connector only "Waiting for your approval in Cloudfield", and a decision on the card from the connector is refused; the member approves it in the app.
- `TestNarrowingCardPushesAtOnce`: the card from a match pushes with no delay M adds, the push summary holds no rule words, and the push opens that card; in a wake turn the parked card pushes when it parks.
- `TestNarrowingWaitShownOnRuleAndSession`: two cards held by one rule and one by a held rule: `assistant.memory.rules.list` gives each rule `waiting` with the count, the oldest time and each card and session.
- `TestNoWaitWithoutItem`: walks every outcome of the gate (match, overflow, held, read error, path read error, refuse, park, no match) in a conversation and in a wake turn; each outcome that waits has a pending or parked card with a push, and the others have none.
- `TestRuleRequestBlocksNoCall`: with a rule request parked for **Save rule**, the calls of the turn are decided as without it.
- `TestNarrowingStoreErrorRaisesCard`: a failing read raises a card with the real error.
- `TestNarrowingWhileSwitchOff`: `-assistant-memory` switched off after a rule was saved, memory off, temporary chat: still enforced; a new `rule` request is refused while off.
- `TestNarrowingWakeParks`: in a wake origin the same call parks.
- `TestNarrowingCountsApplied`: `applied_count` and `last_applied_at` move per match.
- `TestCardWordsNotStored`: the stored card JSON holds the rule id and no words.
- `TestGateOrderPinned` (S3's test; M adds two rows): `private-read` then `narrowing`, after W-17's `level` gate and before every pass gate.

Request (`internal/assistant/present_rule_test.go`):
- `TestPresentRuleQuoteCheck`: `words` that are a paraphrase, a quoted line or a code block is refused with today's message.
- `TestPresentRuleOnlyFromPersonTurn`: a connector origin and a wake turn are refused.
- `TestPresentRuleParksBelowServer`: level `own`, `team`, `outside`, unknown, memory off and temporary chat park; nothing is written until `assistant.memory.rules.add` with the request id.
- `TestPresentRuleRefusesWidening`: `widen` is refused with the stated sentence and nothing is stored; a body with no `direction` is a narrowing.
- `TestPresentRuleParkedRequestSavedByAdd`: a parked request is stored `parked` in `present_requests`; `assistant.memory.rules.add {request_id, payload_hash}` re-checks and saves it; a `payload_hash` other than the stored one saves nothing; another member's request id answers as missing.
- `TestPresentRuleJudgedNearest`: a judged rule with a valid `nearest` returns its sentence; an invalid one is refused.
- `TestPresentRuleThreePerMessage`.
- `TestRememberCannotReplaceRule`: with the switch on, `aether_remember` with `replaces` is refused and changes no rule, entry or preference; without it, below `server` it is refused, and at `person` it saves a judged rule after the same checks as a `rule` request.

Handlers (`internal/sshd/member_rules_test.go`):
- `TestRulesMethodsRefuseAssistantAndConnector`: each method from the Assistant's socket and from a connector is refused with the `memberOnly` sentence.
- `TestRulesMethodsWorkWithAssistantOff`.
- `TestDeviceLessCannotAuthorize`: `edit`, `set_state`, `undo` and `lift_hold` from a caller with no device are refused and change nothing; from a signed-in device they work and the event row holds the device.
- `TestRulesAddTypedIsJudgedNarrowing`: `assistant.memory.rules.add` with words saves a judged narrowing with the Assistant off and with memory off; a `predicate` or `direction` field is refused as unknown.
- `TestRulesEditCannotTypeAPredicate`: Edit sets a predicate only from a request's validated `nearest`.
- `TestJudgedRulesLoadWithMemoryOff`: with memory off and in a temporary chat, `RulesForMemory` still returns judged rules for `MEMORY.md`.
- `TestRulesListOverrides`: a narrowing on `act.launch` in `shop` lists the approval rule for launches in `shop`.

Web (M-09 owns the page and M-11a the rule chip; the spec that needs these methods): `web/e2e/rules.spec.ts` "says a rule, sees it enforced, undoes it" at desktop, 360 and 430 widths in dark mode.

#### 5. Size

| Piece | Code | Tests |
|---|---|---|
| Store, migration, preference sync rule path and mirror calls, budget selection, overflow hold on Forget | 530 | 600 |
| `memberrule` (schema, facts, match, sentence) | 400 | 450 |
| Gate, overflow by loaded set, connector cards, waiting data | 270 | 450 |
| `present` rule kind, legacy save checks and instructions | 260 | 320 |
| `assistant.memory.rules.*` handlers, device check and wire types | 345 | 360 |
| Fresh read of every checkout (`SnapshotRun`) and its use in the gate | 160 | 200 |
| Guide | 60 | |
| **Total** | **2,025** | **2,380** |

About **4,400 lines** (the switch-on sync's rule path and the mirror calls included). The plan's 2,000 is low: it priced the rows and the gate, not the Rules page's eight server methods, the lapse and hold paths, the fresh snapshot, or the preference sync. Set against H.6's "a store with a migration about 3,000". M-09's page budget then needs none of this. The guide line is the one Rules guide (`docs/assistant.md` "## Rules", which also describes the M-09 page); M-09 counts no guide. The rule chip's web component is counted in M-11a.

#### 6. Needs and order

All of M-07's needs are in M1; it needs no M2 part.
- **M-02** (M1): `putRuleEntryTx`, `setRuleEntryStateTx`, `SyncPreferencesIntoMemory` (the entry `pref-X` for each preference), `mirrorPreferenceTx`, and `memory_history`. **M-06** (M1): the Forget transaction that calls `HoldRuleForForgetTx` and the sweep that calls `lapseDue`. Stub: a test double that records calls; the store tests run without it.
- **S3**: the pinned gate list. Without it, one call in `approver` (above).
- **M-11a** (M1): the `assistant.present` envelope (tool `aether_present`, which in M1 offers only `rule`), the stored request in `present_requests` that `assistant.memory.rules.add` reads by `request_id`, the `screen` item and the rule chip component.
- **M-03** (M1): calls `RulesForMemory`.
- **gitengine**: `(*Engine).SnapshotRun`, added by this part in a new file.

Interfaces from release W. M merges after W, so these stubs exist only while M is built; each fails closed.

| W part | Interface M uses | Used for | Stub while building |
|---|---|---|---|
| W-17 | `level.Of(ctx)`; `level.Lower(ctx, level)`; a source-table row per read method | check 7 of the request (person or server saves, lower parks) | `outside`: every request parks for a tap |
| W-12 | the wake door result: pass, park, refuse | a narrowed call in a wake turn parks | park for every call with no running turn, as today (`internal/grant/decide.go:384-447`) |
| W-03 | the actor column | none in M-07 | none |
| W-05 | history rows with a `context_level` column | none in M-07 | none |
| W-14 | `assistant_pick`, `assistant_reason` and their setter | none in M-07 | none |
| W-13 | the record of rules used per handled item | judged rules' counts on the page | "not counted" |
| W-12 | a parked card is a pending card: it pushes and lists in Needs you when it parks, with the `AskedBy` M-07 set | no silent wait in a wake turn | no wake turns exist |
| W-08 | the push and the Needs you item open the card itself (link by card id), where Approve or Deny is one tap | no silent wait, one tap | today's `CardLink` opens the Assistant panel, where the card is (`internal/push/cards.go`) |

M's own files, buildable before W merges: the store, the migration, `memberrule`, the handlers, the wire types. The gate needs S3 (or the interim call); the request needs M-11a and the stubs.

What release C1 needs from this part:

| C1 part | Needs | Release |
|---|---|---|
| C-10 | `addMemberRuleTx` (called inside C1's grant transaction), the `direction` column and its CHECK, `grant_id`/`grant_version`, the gate slot after `narrowing`; C1 adds `rule_id` and `words` to `delegate_grant_versions` | M1 |
| C-12 | `addMemberRuleTx` with source `setup` and `source_ref` `setup:v1:q<n>`; M-07 writes no rule of its own (no default rule, none on a skip), so "Use defaults for now" calls no writer, writes no narrowing and leaves work running end to end | M1 |

#### 7. Proof steps

For M1's proof "remember" (H.2), on a private instance with `member-a`, workspace `shop`, a grant `answer.questions` in `shop`, and an approval rule for messages to her sessions in `shop`:
1. She types "ask me about database migrations first, until Friday, we are mid-freeze". The chip shows her words, **Enforced**, the server sentence with `**/migrations/**`, "until Fri", and **Undo**. The Rules page and `MEMORY.md` show it.
2. A scripted session in `shop` changes `db/migrations/0002.sql` and asks a question. The Assistant's `question.answer` and a `run.inject` to it each raise a card that says "Asked because of your rule". A second session without migrations is answered by the grant with no card.
3. The page shows "Applied 2 times".
4. After a read of an outside pull request comment in the same conversation, a new rule request parks with **Save rule**; no row until she taps.
5. "Stop asking me before you merge" is refused with the widening sentence; nothing is stored.
6. The session writes `db/migrations/0003.sql` and asks at once: a path rule takes a fresh snapshot before it decides, so the card does not depend on the diff watch.
7. With `-assistant-memory` switched off again, step 2 still raises cards.
8. On the Rules page, with the Assistant off, she adds "check with me before touching billing code": it is listed **Judged**.
9. Forget the rule's words on the Memory page: the card still comes, naming "a restriction you kept"; **Lift** ends it and the next call passes by grant.

The Assistant's turns in these steps are scripted (R1's scripted Assistant with scripted tool calls, M-13a).

Acceptance (plan I): step 2 (chip, Rules page, `MEMORY.md`), step 8 (the matching question comes as a card), step 25, lapsed-rule clause only (after Friday, listed lapsed with **Remove** or **Keep**; the private-note clause is M-05's), step 26 (with the Assistant off the Rules page works and nothing passes).

#### 8. Open decisions

Reviewer (technical):
1. Which calls a narrowing covers. Pick: the Assistant's calls, connector turns included. Alternative: also a connector's direct confirmed calls through `internal/ops`.
2. A path rule covers the named session. Pick: named session. Alternative: the named session and every subsession in its tree.
3. A typed key for `env.save`, which names no capability. Pick: none; it stays judged. Alternative: a new predicate key `env` that the gate matches on `env.save`.
4. No CLI for rules in M. Pick: none; the CLI lists approval rules today and a `cfd member assistant rules` extension can follow. Alternative: a read-only `rules` listing in the CLI in M.

Decided, no longer open: the fresh snapshot for a path rule, matching when it cannot be taken (the M1 proof states the measured wait, bounded by `vmSnapshotTimeout`, `internal/gitengine/diffwatch.go:30-31`); widening refused with a sentence until C1; no grant table change in M; Rules as its own settings page; levels `person` and `server` save at once and lower levels park for a tap, so a rule request from a context that read a teammate's text parks; `merges` sets the merged judged rules `off` (the `supersedes` column holds one id); the gate order above; Undo lasts 24 hours for the rule chip and the memory chip alike.

Owner (what people read):
1. A lapsed rule shows **Keep** and **Remove**. Pick: as in acceptance step 25. Alternative: a lapsed rule leaves the page and shows only in History.
2. The wording below. Pick: as listed. Alternative: the owner's edits to any row.

#### 9. Wording

| Surface | Text |
|---|---|
| Chip, enforced | Rule saved · Enforced |
| Chip, enforced, line 2 | The server sentence, for example: "I ask you first before I act on sessions in shop whose changes touch `**/migrations/**`, until Fri 19 Dec." |
| Chip, judged | Rule saved · I apply this myself and can miss it |
| Chip, judged with nearest | Enforce instead: <server sentence> · **Enforce this** |
| Chip buttons | **Undo** |
| Chip, after Undo | Rule removed. Nothing else changed. |
| Chip, parked (lower context) | Not saved yet: this conversation has read text from <your sessions / a teammate / outside your team>. · **Save rule** · **Dismiss** |
| Chip, parked (temporary) | Not saved yet: this is a temporary conversation. · **Save rule** · **Dismiss** |
| Chip, parked (memory off) | Not saved yet: memory is off. · **Save rule** · **Dismiss** |
| Refusal, widening | I can't stop asking about this yet. For now, rules can only make me ask more. Nothing changed. |
| Refusal, not a person's turn | Rules come only from your own message in the Cloudfield app. |
| Refusal, switch off | M-14a's texts (`present` step 1 and the dashboard methods); none here |
| Sentence parts, actions | answer your sessions' questions · answer tool permission requests · message sessions or post in rooms · launch or relaunch sessions · switch a session's mode · stop, close or archive sessions · open pull requests · merge pull requests · act alone |
| Sentence parts, place | in <workspace> · in every workspace · on <session> and its subsessions |
| Sentence parts, facts | that touch <workspace> · on branch <pattern> (the session's branch or the one it merges into) · whose changes touch <globs> |
| Sentence parts, end | until <date> · until <session> ends · until <session>'s work is merged |
| Card line | Asked because of your rule: "<words>" |
| Card line, held | Asked because of a restriction you kept |
| Card line, overflow | Asked because your rule "<words>" did not fit in what I load. Review your rules on the Rules page in Settings. |
| Card line, read error | Asked because your rules could not be read: <error> |
| Card line, path read error | Asked because your rule "<words>" needs the session's changed files, and they could not be read: <error> |
| Push and Needs you item, rule card | <kind of action> waits for you because of one of your rules |
| Rules page text | M-09's wording list ([pages.md](pages.md)): captions, reason, use counts, buttons, budget banner, judged limit, empty, add, the links between Rules and Approval rules |
| Rules page, row | Enforced · Judged · Off · Lapsed |
| Rules page, row | Asks even where your approval rule "<wording>" would pass |
| Rules page, held row | Restriction kept · Review or lift |
| Error, On after end | This rule ended on <date>. Set a new end with Edit. |
| Error, limit | You keep 200 rules; turn some off or remove them first. |
| Error, from Assistant or connector | (today's `memberOnly` sentence) only you can change what the Assistant may do without asking, from the Cloudfield app or the cloudfield CLI |
| Error, no device | rules are changed only by you in the Cloudfield app or CLI on a signed-in device |
| Refusal to the model, legacy save from a lower context | preferences are saved only from a conversation that has read nothing but the member's words and server records; send a rule request with aether_present so the member can tap Save rule |
| Refusal to the model, legacy save with `replaces` | a saved rule is changed only by the member, with Edit in Settings → Rules; save the new words without replaces |

**Guide outline.** `docs/assistant.md` gains "## Rules" after "## Approval rules":
1. What a rule is: your own words, saved when you say "ask me before …" or "never … without me", with date, reason and end.
2. Enforced and judged: an enforced rule names typed facts (action, workspace, branch, changed paths) and the server turns each matching action into a card; a judged rule is applied by the model and can be missed.
3. What wins: a rule that asks beats an approval rule, auto-approval and a grant; rules apply with the Assistant off, memory off and in temporary chats.
4. The Rules page in Settings, next to Memory: add a judged rule by typing, Off, On, Edit, History, Undo for 24 hours, lapsed rules, a kept restriction after Forget.
5. Limits: rules can only make it ask more in this release; 200 rules, 500 characters each; only you change them, from the Cloudfield app.
