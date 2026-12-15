## Memory store

Parts M-02, M-05 and M-06 of release M. Plan sections D, C.4 (memory
paragraph), C.5 (rule rows) and E.2/E.3 (the share filter T-03 reads).
Facts about code are from `main` at `77f8ddec7` and were opened for this
section.

Shared decisions for the three parts, each with its reason:

- **New Go package `internal/memstore`.** `internal/memory` is taken by the
  team notes service (`internal/memory/agent.go:1`, `internal/memory/knowledge.go:1`).
- **Store code in new files** `internal/store/assistant_memory.go`,
  `assistant_memory_versions.go`, `assistant_memory_forget.go`,
  `assistant_memory_share.go` (plan H.3: new code in new per-track files).
- **The old table stays until it is retired.** M1's migrations
  only create tables; `member_preferences` is not copied, moved or dropped.
  While `-assistant-memory` is off it is the only source of truth. At
  switch-on a sync copies it into `assistant_memory` and `member_rules`;
  while on, a mirror writes every change of a preference-origin row back to
  it. The `store.PreferenceStore` methods (`internal/store/preference.go:39-72`)
  keep their interface and pick today's path or the adapter over the new
  tables by the switch. Dropping the table is part M-15, a follow-up.
- **One durability layer.** The tombstone file, its replay and the
  write-ahead log scrub stay in `internal/preference`
  (`internal/preference/tombstone.go:18-41`, `:210-256`;
  `internal/preference/preference.go:316-357`) and cover every memory entry
  id. Memory reuses them and adds no second file.
- **Page methods are `assistant.memory.*`.** `memory.*` is
  taken by the team notes methods (`internal/protocol/memory.go:13-19`).
  The rules methods `assistant.memory.rules.*` belong to the rules part
  (M-07).
- **The release switch** is M1's server option `-assistant-memory`,
  default off, announced as feature `assistant-memory` in `server.info`
  (M-14a). These three parts are all in release M1.

What the three parts need from release W. M merges after W, so these stubs
exist only while M is built, and each one fails closed:

| W part | Interface | Used for | Stub while building |
|---|---|---|---|
| W-17 | `level.Of(ctx)` | the `trust` of a model write (M-02), quarantine (M-02, M-04) | `outside`, so every model write is quarantined |
| W-17 | `level.Lower(ctx, level)`, plus a source-table row per read method | lowering the context on a memory read (called by M-04) | none needed: with the stub above the level is already `outside` |
| W-17 | the free-text audience of each parameter, in the S1 row | M-05's gate | every confirmed call counts as carrying free text |
| W-12 | the wake door result (pass, park, refuse) | M-05's gate verdict in a wake turn | park |
| W-12, W-08 | a parked card of a wake turn is pushed when it parks, with a Needs you item, and the push opens that card (W-08 "push opens the item") | M-05's no silent wait | the conversation path only; no wake turns exist until W-12 |
| W-17 | the `level` gate in S3's list | M-05's `private-read` sits after it (M-05) | `private-read` runs first in M's own group |
| W-03 | the actor column | not used by these parts | none |
| W-05 | history rows with a `context_level` column | not used by M-02, M-05 or M-06; M-10 needs it to search the lasting history (tools section) | none |

### M-02 The memory store (M1)

**Rule the part adds.** Each member's memory is a set of entries in the
database, each with a server-written header, versions and a share class. Only
the member reads or changes their own entries. An admin never can, and no
other member can either. Today's preferences become judged `rules/` entries
in the same table, and the preference tools keep working on them.

**Today.**
- `member_preferences`: id, member, optional workspace (no foreign key),
  text of 1 to 500 characters, enabled, source, source_ref, times
  (`internal/store/migrate.go:2255-2267`). At most 200 per member
  (`internal/store/preference.go:14-15`). Every query is keyed by member
  (`internal/store/preference.go:92-123`).
- The preference service: clean, normalize and scan for secrets
  (`internal/preference/preference.go:96-113`); add, update and delete
  (`:181-295`); edits erase the old text and write tombstones
  (`:221-263`).
- Assistant tool methods `assistant.preferences`, `assistant.remember`,
  `assistant.forget` and `assistant.preference.show`
  (`internal/protocol/preference.go:13-20`) are served by `preferenceCaller`
  (`internal/assistant/preference.go:60-87`). The quote check is at
  `internal/assistant/preference.go:306-346`.
- Dashboard methods `preference.list|add|update|delete`
  (`internal/protocol/preference.go:8-11`) are registered in
  `internal/sshd/preference.go:25-54`. They refuse connectors and
  connector-client calls (`internal/sshd/preference.go:83-87`). The
  dashboard calls them from `web/src/lib/api.ts:1228-1231`, used by
  `web/src/routes/settings/memory.tsx:77` and `:135` and by
  `web/src/lib/preferences.ts:27`, `:33`.
- Other readers of the preference store: the knowledge list
  (`internal/memory/knowledge.go:143`), export (`internal/sshd/export.go:69-74`),
  import (`internal/sshd/import.go:109-110`, `:210`), member delete
  (`internal/sshd/admin.go:247-249`), member merge
  (`internal/store/merge_rows.go:120`).
- Full text search today: `memory_fts` over the team notes table
  (`internal/store/migrate.go:1878-1890`), ranked by bm25 with age decay
  (`internal/store/memory.go:452-518`). The knowledge store's FTS table
  switches on secure delete with
  `INSERT INTO knowledge_fts (knowledge_fts, rank) VALUES ('secure-delete', 1)`
  (`internal/store/migrate.go:2997-3001`). The whole database is opened with
  `secure_delete(1)` (`internal/store/sqlite.go:45-59`).
- Migrations: a positional list, where entry i is version i+1
  (`internal/store/migrate.go:16-19`). It is at v165 (`:3623-3627`).
  `SchemaVersion` is `len(migrations)` (`:3655`).
- Ids: `newID(kind)` gives `<kind>-` and 10 lowercase Crockford characters
  (`internal/store/id.go:8-29`).

**Design.**

*Tables* (provisional migration in M-02, squashed at the release's last
commit per plan H.1). Times are Unix milliseconds, as `member_preferences`
uses.

```sql
CREATE TABLE assistant_memory (
  rowid          INTEGER PRIMARY KEY,
  id             TEXT NOT NULL UNIQUE,              -- 'mem-…'; rows synced from preferences keep 'pref-…'
  member_id      TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  kind           TEXT NOT NULL CHECK (kind IN ('rule','decision','lesson','procedure','context','promise','private')),
  slug           TEXT NOT NULL CHECK (length(slug) BETWEEN 1 AND 48 AND slug NOT GLOB '*[^a-z0-9-]*'
                                     AND slug NOT GLOB '-*' AND slug NOT GLOB '*-'),
  rule_id        TEXT UNIQUE CHECK (rule_id IS NULL OR kind = 'rule'),   -- member_rules.id (M-07)
  workspace_id   TEXT,                               -- NULL = all; no foreign key, as member_preferences
  share          TEXT NOT NULL DEFAULT 'mine' CHECK (share IN ('private','mine','shareable')),
  state          TEXT NOT NULL CHECK (state IN ('active','superseded','retired','quarantined')),
  written_by     TEXT NOT NULL CHECK (written_by IN ('person','assistant','server')),
  source_kind    TEXT NOT NULL CHECK (source_kind IN ('message','question','card','grant','session','lookup','setup','import','settings','wake')),
  source_ref     TEXT NOT NULL DEFAULT '',
  pref_origin    TEXT NOT NULL DEFAULT '',          -- 'pref-…' of the preference this lineage came from, copied to each successor by SupersedeMemoryEntry; '' otherwise
  person_only    INTEGER NOT NULL DEFAULT 0 CHECK (person_only IN (0,1)),     -- source is a person-only question
  trust          TEXT NOT NULL CHECK (trust IN ('person','server','own','team','outside')),
  confirmed      INTEGER NOT NULL CHECK (confirmed IN (0,1)),
  touched_private INTEGER NOT NULL DEFAULT 0 CHECK (touched_private IN (0,1)),
  kept_at        INTEGER,                            -- the person kept a quarantined entry
  said_at        INTEGER,
  reason         TEXT NOT NULL DEFAULT '' CHECK (length(CAST(reason AS BLOB)) <= 500),
  reason_by      TEXT NOT NULL DEFAULT '' CHECK (reason_by IN ('','person','assistant')),
  until_at       INTEGER,
  until_event    TEXT CHECK (until_event IS NULL OR until_event GLOB 'session_ended:*' OR until_event GLOB 'session_merged:*'),   -- same form as member_rules (M-07)
  supersedes     TEXT NOT NULL DEFAULT '',
  superseded_by  TEXT NOT NULL DEFAULT '',
  version        INTEGER NOT NULL CHECK (version >= 1),
  body           TEXT NOT NULL CHECK (length(CAST(body AS BLOB)) BETWEEN 1 AND 8192),
  erase_on_edit  INTEGER NOT NULL DEFAULT 0 CHECK (erase_on_edit IN (0,1)),
  use_count      INTEGER NOT NULL DEFAULT 0,
  last_used_at   INTEGER,
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  CHECK ((kind = 'private') = (share = 'private')),
  CHECK (share <> 'shareable' OR (touched_private = 0 AND state = 'active' AND workspace_id IS NOT NULL AND person_only = 0)),
  CHECK (state <> 'quarantined' OR trust IN ('team','outside')),
  CHECK (trust NOT IN ('team','outside') OR state <> 'active' OR kept_at IS NOT NULL),
  CHECK (kind <> 'rule' OR trust = 'person'),
  CHECK (kind <> 'decision' OR written_by = 'server'),
  CHECK (until_at IS NULL OR until_event IS NULL),
  CHECK (reason = '' OR reason_by <> '')
);
CREATE UNIQUE INDEX idx_assistant_memory_active ON assistant_memory(member_id, kind, slug) WHERE state = 'active';
CREATE UNIQUE INDEX idx_assistant_memory_quarantined ON assistant_memory(member_id, kind, slug) WHERE state = 'quarantined';
CREATE UNIQUE INDEX idx_assistant_memory_pref_origin ON assistant_memory(pref_origin) WHERE pref_origin <> '' AND state <> 'superseded';
CREATE INDEX idx_assistant_memory_member ON assistant_memory(member_id, state, kind, updated_at);
CREATE INDEX idx_assistant_memory_until ON assistant_memory(until_at) WHERE until_at IS NOT NULL AND state = 'active';
CREATE INDEX idx_assistant_memory_event ON assistant_memory(member_id) WHERE until_event IS NOT NULL AND state = 'active';

CREATE TABLE assistant_memory_versions (
  entry_id     TEXT NOT NULL REFERENCES assistant_memory(id) ON DELETE CASCADE,
  version      INTEGER NOT NULL,
  change       TEXT NOT NULL CHECK (change IN ('create','edit','retire','restore','keep','share','unshare','supersede','expire','off','on')),
  body         TEXT NOT NULL,
  reason       TEXT NOT NULL DEFAULT '',
  reason_by    TEXT NOT NULL DEFAULT '',
  state        TEXT NOT NULL,
  share        TEXT NOT NULL,
  written_by   TEXT NOT NULL,
  source_kind  TEXT NOT NULL,
  source_ref   TEXT NOT NULL DEFAULT '',
  trust        TEXT NOT NULL,
  touched_private INTEGER NOT NULL DEFAULT 0,
  workspace_id TEXT,                               -- the scope of this version (NULL = all)
  until_at     INTEGER,                            -- the until of this version
  until_event  TEXT,
  changed_by   TEXT NOT NULL CHECK (changed_by IN ('person','assistant','server')),  -- who made this change; written_by stays the text's author (an Undo by the person copies the earlier author)
  device       TEXT NOT NULL DEFAULT '',          -- the person's signed-in device, for a person's change
  created_at   INTEGER NOT NULL,
  PRIMARY KEY (entry_id, version)
);
CREATE INDEX idx_assistant_memory_versions_age ON assistant_memory_versions(created_at);

CREATE VIRTUAL TABLE assistant_memory_fts USING fts5(slug, body, tokenize = 'porter unicode61');
INSERT INTO assistant_memory_fts (assistant_memory_fts, rank) VALUES ('secure-delete', 1);
-- rowid = assistant_memory.rowid; current body only
CREATE TRIGGER assistant_memory_fts_insert AFTER INSERT ON assistant_memory BEGIN
  INSERT INTO assistant_memory_fts (rowid, slug, body) VALUES (new.rowid, replace(new.slug, '-', ' '), new.body);
END;
CREATE TRIGGER assistant_memory_fts_update AFTER UPDATE OF slug, body ON assistant_memory BEGIN
  DELETE FROM assistant_memory_fts WHERE rowid = old.rowid;
  INSERT INTO assistant_memory_fts (rowid, slug, body) VALUES (new.rowid, replace(new.slug, '-', ' '), new.body);
END;
CREATE TRIGGER assistant_memory_fts_delete AFTER DELETE ON assistant_memory BEGIN
  DELETE FROM assistant_memory_fts WHERE rowid = old.rowid;
END;

CREATE TABLE assistant_memory_purges (
  entry_id   TEXT PRIMARY KEY,
  member_id  TEXT NOT NULL REFERENCES members(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,                        -- never the slug: a slug can carry words
  rule_id    TEXT NOT NULL DEFAULT '',
  why        TEXT NOT NULL CHECK (why IN ('forget','drop','replay')),
  versions   INTEGER NOT NULL,
  device     TEXT NOT NULL DEFAULT '',
  purged_at  INTEGER NOT NULL
);

ALTER TABLE assistant_settings ADD COLUMN memory_history INTEGER NOT NULL DEFAULT 0;
ALTER TABLE assistant_sessions ADD COLUMN private_read_session TEXT NOT NULL DEFAULT '';   -- M-05
```

Choices the plan left open:
- **No `path` column.** The path is `<folder>/<slug>.md` and the folder is
  one-to-one with `kind`, so uniqueness on (member, kind, slug) is uniqueness
  on (member, path).
- **Partial uniqueness.** At most one active entry and one quarantined entry
  per path. Superseded and retired entries keep their slug, which D.6 needs
  to keep them searchable under their path.
- **`trust` has five values**: person, server, own, team,
  outside. A write from a context at person, server or own is stored active;
  one from team or outside is quarantined.
- **`effect` is not stored.** For a rule it is read from `member_rules.enforcement`
  (M-07) by a join. A rule entry with no `rule_id` reads as `judged`.
- **FTS indexes only the current body,** which D.4 searches. Old versions
  are read through History.
- **M changes no grant table.** `delegate_grant_versions` gains
  `rule_id` and `words` in release C1, with widening (C-10). A narrowing in M
  writes no grant version.

*M's provisional migrations, in dependency order.* This is the one list;
every other section's migration refers to it. Each release squashes and
numbers its own at its final rebase (plan H.1); re-check `migrate.go`
versions against `main` before merging.

| # | Release | Part | Adds |
|---|---|---|---|
| 1 | M1 | M-02 | `assistant_memory`, `assistant_memory_versions`, `assistant_memory_fts` with its triggers, `assistant_memory_purges`; `assistant_settings.memory_history`; `assistant_sessions.private_read_session` (for M-05). Creates only; no row is copied and `member_preferences` is unchanged |
| 2 | M1 | M-07 | `member_rules`, `member_rule_events`. Creates only; the preference-to-rule mapping is done by the switch-on sync below, not by the migration |
| 3 | M1 | M-11a | `present_requests` |
| 4 | M1 | M-10 | `assistant_history_fts` (after W-05's table), `questions_fts` with triggers and `rebuild` |
| 5 | M2 | M-12 | the `questions` rebuild (after CLO-177's three migrations and W-14's columns), foreign keys off; it recreates M-10's `questions_fts` triggers, which the drop removes, and ends with `INSERT INTO questions_fts (questions_fts) VALUES ('rebuild')` |
| 6 | follow-up | M-15 | a last import of every preference (`syncPreferencesTx`, in the migration's transaction), then `DROP TABLE member_preferences`, shipped only after M1 has been switched on and proven; not in M1 or M2 |

*Folders.*

| Folder | `kind` | Stored | Who writes (enforced in `memstore.CheckWrite`) |
|---|---|---|---|
| `rules/` | rule | yes, one per `member_rules` row | M-07 store code, and the preference adapter |
| `decisions/` | decision | yes; grant and approval-rule history is a view (D.10) | server only |
| `lessons/` | lesson | yes | server seeds; assistant completes; person adds and edits |
| `procedures/` | procedure | yes | assistant; person adds and edits |
| `context/` | context | yes | assistant; person adds and edits |
| `promises/` | promise | yes | assistant; server closes; person adds and edits |
| `private/` | private | yes | assistant in the member's own conversation, never in a wake turn; person adds and edits |
| `log/<date>.md` | none | no; rendered from records | none |
| `team/<workspace>/` | none | no; team notes and knowledge items, read-only | none |

A person adds an entry on the Memory page with
`written_by: person`, `trust: person`, `confirmed: true` and
`source: settings`. A person adds a rule on the Rules page through
`assistant.memory.rules.add` (M-07), never through the entry methods.

A path is valid when it matches `^(rules|decisions|lessons|procedures|context|promises|private)/[a-z0-9]+(-[a-z0-9]+)*\.md$`
and the slug is 1 to 48 bytes. `memstore.ParsePath(path) (Kind, slug, error)`
refuses anything else, including `log/` and `team/`, with the error in
the Wording list.

*Header fields* (D.2). Every field is set by the server. The model gives
only the body, the kind (by its path), a slug and a reason.

| Field | Values | Set by |
|---|---|---|
| `id` | `mem-…`, or `pref-…` for a row synced from preferences | store on create |
| `path` | `<folder>/<slug>.md` | from the writer's path, checked |
| `kind` | from the folder | derived |
| `effect` | rule only: `enforced`, `judged` | from `member_rules` |
| `scope` | `all` or `workspace:<id>` | person's choice; for a model write, the workspace of the sessions its context read, `all` if more than one (D.2) |
| `share` | `private`, `mine`, `shareable` | `private` for `private/`, else `mine`; only the person sets `shareable` |
| `state` | `active`, `superseded`, `retired`, `quarantined` | store, by the rules below |
| `written_by` | `person`, `assistant`, `server` | the calling path. A rule's quoted words count as `person` |
| `source` | `message:<id>`, `question:<id>`, `card:<id>`, `grant:<id>@<v>`, `session:<id>`, `lookup:<id>`, `setup:v1:q<n>`, `import`, `settings`, `wake:<id>` | the calling path, never the model |
| `trust` | `person`, `server`, `own`, `team`, `outside` | the writing context's level (W-17); `person` on the page; `server` for server writes; `outside` for import |
| `confirmed` | `true`, `false` | `true` for person and server writes and quoted rules; `false` for assistant writes |
| `touched_private` | rendered only when `true` | M-05 |
| `said_at` | date | rules: the message time; synced preferences: `created_at` |
| `reason` | text. If the Assistant wrote it, it renders as `"<text> (the Assistant's summary)"` | the writer; `reason_by` records who |
| `until` | `YYYY-MM-DD`, an event, or absent | M-06 |
| `supersedes` | entry id or absent | the server only (M-06) |
| `version` | integer | store |

*Go types and functions* (`internal/memstore/entry.go`, `render.go`, `parse.go`, `share.go`, `limits.go`):

```go
type Kind string      // KindRule … KindPrivate
type Share string     // SharePrivate, ShareMine, ShareShareable
type State string     // StateActive, StateSuperseded, StateRetired, StateQuarantined
// The trust level is protocol.ContextLevel (person, server, own, team, outside),
// declared by M-04 in internal/protocol/assistant_my_memory.go until W-17 moves it.

type Entry struct {
    ID, Slug, SourceRef, Reason, Supersedes, SupersededBy, RuleID string
    Member         domain.MemberID
    Kind           Kind
    Effect         string         // "", enforced, judged
    WorkspaceID    domain.WorkspaceID // "" = all
    Share          Share
    State          State
    WrittenBy, SourceKind, ReasonBy string
    Trust          protocol.ContextLevel
    Confirmed, TouchedPrivate, PersonOnly, EraseOnEdit bool
    SaidAt, UntilAt, KeptAt, LastUsedAt, CreatedAt, UpdatedAt time.Time
    UntilEvent     *UntilEvent
    Version, UseCount int
    Body           string
}
func (e Entry) Path() string
func Render(e Entry) []byte                       // front matter + body, fixed key order (D.2)
func Parse(b []byte) (Header, string, error)      // for import (part D) and tests
```

`Render` writes `---`, one `key: value` line per header field in the D.2
order, `---`, then the body. It uses `gopkg.in/yaml.v3`, already a direct
dependency (`go.mod:48`), with a struct whose field order is the D.2 order.
Absent values are left out. `Parse` takes only that shape: unknown keys are
an error, a body over 8 KiB is an error, and a missing closing `---` is an
error. Import (part D) uses only `path`, `body`, `reason` and `until` from it,
because every other field is the server's. `TestMemoryRenderParseRoundTrip`
holds `Parse(Render(e))` equal to e's header.

*Store functions* (`internal/store/assistant_memory*.go`). The member always
comes first. A row of another member reads as `ErrNotFound`.

```go
PutMemoryEntry(ctx, member, w MemoryWrite) (Entry, error)                 // create or new version at path
EditMemoryEntry(ctx, member, id string, expectVersion int, w MemoryEdit) (old, cur Entry, err error)
GetMemoryEntry(ctx, member, id string, a Audience) (Entry, error)
GetMemoryEntryByPath(ctx, member, kind, slug string, a Audience) (Entry, error)
MemoryVersions(ctx, member, id string) ([]EntryVersion, error)
ListMemoryEntries(ctx, member, q MemoryList) ([]Entry, MemoryPage, error)  // folder, state, workspace filter, page
MemoryFolderCounts(ctx, member) (MemoryCounts, error)
SearchAssistantMemory(ctx, member, q MemorySearch) ([]Entry, error)       // filters member, audience, scope, state BEFORE scoring; scores as M-10 states, from the member's rows only
TouchMemoryEntries(ctx, member, ids []string, at time.Time) error          // use_count, last_used_at
SetMemoryShare(ctx, member, id string, share Share, expectVersion int, device string) (Entry, error)
KeepQuarantined(ctx, member, id string, expectVersion int, device string) (Entry, error)
RetireMemoryEntry(ctx, member, id string, by, reason string) (Entry, error)
SharedMemoryEntries(ctx, owner domain.MemberID, ws domain.WorkspaceID, q SharedQuery) ([]Entry, error) // for T-03
AssistantWritesSince(ctx, member, since time.Time) (int, error)            // M-04's rate check
UndoMemoryWrite(ctx, member, id string, version int, device string) (Entry, error)        // M-04's assistant.memory.undo; restores a version row whole
ReviewMemoryEntry(ctx, member, id, action string, expectVersion int, device string) (Entry, error) // keep | retire
MemoryChangesSince(ctx, member, t time.Time) ([]MemoryChange, error)       // M-03's delta block
SetUnloadedRules(ctx, member, ids []string) error                          // M-03 records the latest render's rules left out of MEMORY.md, per member, for the Rules page banner; the overflow hold reads the per-context loaded set the service keeps (M-03), not this
// tx-level, package store, for M-07's rule write and edit in one transaction:
putRuleEntryTx(ctx, tx, member, ruleID string, w MemoryWrite) (Entry, error)
setRuleEntryStateTx(ctx, tx, member, entryID string, state State) error   // rule active/superseded/off/retired -> entry state
```

`ListMemoryEntries` with `AudienceStanding` is the index M-03 renders.

*Entry search.* `SearchAssistantMemory` never uses FTS5's `bm25()` or any
other statistic of the whole table. It selects candidates with one query:
`SELECT m.* FROM assistant_memory_fts f JOIN assistant_memory m ON m.rowid = f.rowid
WHERE assistant_memory_fts MATCH ?query AND m.member_id = ?member AND <audience, scope and state filters>
ORDER BY m.updated_at DESC LIMIT 500`, where the query is the words joined by
`OR`, each quoted as a phrase as `ftsPhrase` does
(`internal/store/memory.go:526-530`). It then
scores those candidates in Go by M-10's rule (tools section, M-10 Ranking
step 2): word weights from the member's candidates only, slug weight 2,
body 1, age decay, superseded and retired × 0.5. So another member's rows
change neither which of the member's entries are returned nor their order
or score.

*Which store function each method calls.* The Assistant's
tool-socket methods are `assistant.my_memory.*` (M-04); the dashboard's are
`assistant.memory.*` (this part, undo specified in M-04).

| Method | Store function |
|---|---|
| `assistant.my_memory.search` | `SearchAssistantMemory` (`AudienceConversation` or `AudienceWake`), plus M-10's `SearchHistory`, `SearchQuestions` |
| `assistant.my_memory.read` | `GetMemoryEntryByPath` (or `GetMemoryEntry` for `<folder>/<id>`), `TouchMemoryEntries`, M-05's `MarkPrivateRead` |
| `assistant.my_memory.write` | `MemoryFolderCounts`, `AssistantWritesSince`, `GetMemoryEntryByPath`, `PutMemoryEntry` |
| `assistant.my_memory.retire` | `GetMemoryEntryByPath`, `RetireMemoryEntry` |
| `assistant.memory.list` | `ListMemoryEntries`, `MemoryFolderCounts` |
| `assistant.memory.read` | `GetMemoryEntry` or `GetMemoryEntryByPath` (`AudiencePage`) |
| `assistant.memory.history` | `MemoryVersions` |
| `assistant.memory.edit` | `EditMemoryEntry`, or `PutMemoryEntry` to add |
| `assistant.memory.forget` | M-06's `ForgetPreview` and `Forget` (`ForgetMemoryEntry`) |
| `assistant.memory.share` | `SetMemoryShare` |
| `assistant.memory.quarantine_keep` | `KeepQuarantined` |
| `assistant.memory.quarantine_drop` | `ForgetMemoryEntry` with `why = 'drop'` |
| `assistant.memory.search` | `SearchAssistantMemory` (`AudiencePage`), M-10's `SearchHistory`, `SearchQuestions` |
| `assistant.memory.undo` | `UndoMemoryWrite` |
| `assistant.memory.review` | `ReviewMemoryEntry` |

`Audience` is required on every read. Its zero value refuses the read:

| Audience | Sees |
|---|---|
| `AudiencePage` | everything of the member |
| `AudienceConversation{Session string}` | all but quarantined entries outside search; reading `private/` or `touched_private` sets the M-05 mark |
| `AudienceWake` | no `private/`, no `touched_private`, no quarantined |
| `AudienceExport{Private bool}` | `private/` only when ticked |
| `AudienceStanding` (M-03) | active entries only, no `private/`, no quarantined |
| `AudienceTeammate` | used only inside `SharedMemoryEntries` |

The wake audience also leaves out `touched_private`, so that a wake context
never needs the private mark. Memory writes are allowed in a wake turn and
are quarantined by the same level rule as in any turn, but a write to
`private/` from a wake turn is refused.

*Share, trust, state: the checks in one place* (`internal/memstore/share.go`):

```go
// NeverShareable is the D.7 list. Nil means the person may make e shareable.
func NeverShareable(e Entry) error {
    switch {
    case e.Kind == KindPrivate:          return errPrivateFolder
    case e.TouchedPrivate:               return errTouchedPrivate
    case e.State == StateQuarantined:    return errQuarantined
    case e.PersonOnly:                   return errPersonOnlySource
    case e.WorkspaceID == "":            return errAllWorkspaces   // D.2: scope all is never shareable
    case e.State != StateActive:         return errNotActive
    }
    return nil
}
func StateOnWrite(level protocol.ContextLevel) State   // team, outside -> quarantined; else active
func Confirmed(writtenBy string) bool  // person, server -> true
```

The table's CHECKs repeat these, so the database refuses a forbidden
row. Read time adds the workspace test: `SharedMemoryEntries` returns an
entry only when the owner still reaches its workspace
(`permissions.Actor.Reaches`, `internal/permissions/permissions.go:114-117`,
with the actor from `resolveActor` as `internal/sshd/preference.go:69-80`
does). `SetMemoryShare` to `shareable` makes the same test in its
transaction: the owner must reach the entry's workspace now.

*State machine.*

```
(write, level person/server/own) -> active
(write, level team/outside)      -> quarantined --Keep--> active (kept_at set; trust unchanged)
                                               --Drop--> purged (M-06)
active --write same path--> active (version+1)
active --server supersede--> superseded (new entry active, links both ways)
active --retire | until passed | Off (rule)--> retired --On (rule) | person restore--> active
any   --Forget--> purged (M-06)
```

*Quotas* (`internal/memstore/limits.go`; numbers from D.9, D.5 and
D.3, "to measure"):

| Check | Number | Where |
|---|---|---|
| Body | 8,192 bytes | CHECK and `CheckWrite` |
| Slug | 48 bytes | CHECK |
| Active entries per member | 1,000 | `PutMemoryEntry` counts in the same transaction |
| Active text per member | 2 MiB (2,097,152 bytes) of `body` | same |
| Quarantined per member | 50 | same |
| Assistant writes | 5 per turn, 50 in the last 24 hours | counted from `assistant_memory_versions` where `written_by = 'assistant'`; checked by M-04's tool through `AssistantWritesSince(ctx, member, since)` |
| Versions kept | 365 days; the current version is always kept | daily prune (M-06) |
| Entries in all states | 5,000 (decided here, to measure; stops unbounded growth of retired rows) | `PutMemoryEntry` |

At a limit the write is refused with `store.ErrMemoryLimit{Limit, Count}`
(Wording list). Rules and restrictions are never evicted.

*Today's preferences: off, switch-on sync, on.* This is the
one statement of it; M-07, M-14a and the proofs refer here.

- **Switch off.** `member_preferences` is the only source of truth.
  `store.PreferenceStore`, the preference tools and `preference.*` read and
  write it exactly as today. Nothing reads M's tables, and nothing writes
  them except the removing and narrowing writes listed below.
- **Switch-on sync.** `func (d *DB) SyncPreferencesIntoMemory(ctx context.Context, member domain.MemberID) error`
  in `internal/store/assistant_memory_sync.go`. It runs at each server start
  with `-assistant-memory` on, for every member with preference rows, one
  transaction per member, and is idempotent. It is keyed on the preference id:
  - a new `pref-X` row becomes entry `pref-X` (kind `rule`, slug
    `preference-<x>`, `pref_origin = 'pref-X'`, `erase_on_edit = NOT memory_history`,
    `said_at = created_at`, no reason, `written_by: person`, `trust: person`,
    source mapped below) and M-07's judged narrow rule `rul-X`
    (`from_preference = 1`, `keeps_history = 0`), written through M-07's
    `importPreferenceRuleTx` (below) and `putRuleEntryTx`; then `rule_id` is set;
  - each preference is compared with the current entry of its lineage, the
    one with `pref_origin = 'pref-X'` that is not superseded, never with
    entry `pref-X` itself once an Edit has superseded it;
  - a changed text or workspace becomes one new version of that current
    entry, with the rule's `workspace_id` set in the same transaction (or an
    in-place replace for an `erase_on_edit` entry);
  - a changed `enabled` sets the rule `active` or `off` and the entry
    `active` or `retired`;
  - a row deleted there runs M-06's Forget path with `why = 'replay'` on the
    whole lineage (the rule through `HoldRuleForForgetTx`: a judged rule is
    retired `forgotten` with its words cleared).

  Source mapping, explicit for every value today's `source` takes
  (`internal/protocol/preference.go:26-28`): `assistant` becomes
  `source_kind = 'message'` (entry) and `source = 'message'` (rule), with
  `source_ref` the message id it already holds; `settings` and `import` keep
  their name. Any other value fails that member's sync with the value named,
  and nothing of that member is written. A preference whose workspace no
  longer exists keeps that workspace id on the entry and the rule, which
  read as "a workspace you no longer reach"; it is never widened to all
  workspaces and never dropped.

  `importPreferenceRuleTx(ctx, tx, member, prefID string, w RuleWrite)`, in
  M-07's file, writes the rule row with the id `rul-X`. It skips M-07's
  200-rule count and its identical-rule check: every preference becomes its
  own rule, whatever the member's count, and two preferences with the same
  words stay two rules. A member over 200 after the sync keeps every rule
  and can add none until they are under it.
  Forgets replay from the tombstone file as today. Rows created by M's own
  means (ids not `pref-…`) are never touched. The id is kept because the
  tombstone file holds preference ids (`internal/preference/tombstone.go:24-27`).
  The slug comes from the id because a rule is shown by its words, not its
  slug (D.3).
- **Switch on: the mirror.** The new tables are the source of truth for the
  Assistant and the pages. `func mirrorPreferenceTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string, change MirrorChange) error`,
  in the same file and owned by M-02, runs inside the transaction of every
  store write that reaches a preference-origin entry or rule (a `pref-…`
  entry or a `from_preference = 1` rule): from the preference adapter (the
  tools and `preference.*`), from `assistant.memory.rules.edit` and
  `set_state` and `undo` (M-07 calls it) and from Forget (M-06). It finds the
  row by the entry's `pref_origin`, so an Edit that made a successor entry
  still writes `pref-X`. Edit sets `member_preferences.text` and
  `workspace_id` (a scope change included); Off and On set `enabled`; a
  rule Undo writes the restored rule's words, scope and state; Forget or
  delete deletes the row (Forget writes the tombstone line as today).
  `AddPreference` while on inserts into `member_preferences` and the new
  tables in one transaction with the same `pref-X` id. So switching off
  again shows the member the same preferences they last saw.
- **Forget and erase reach M's copy in both switch states.** While off, a
  preference delete through today's path also runs M-06's purge of the
  `pref_origin = 'pref-X'` lineage in the same transaction, and an edit of a
  preference whose current entry is `erase_on_edit` replaces that entry's
  body in place, when M's tables hold one. While off, M's tables take no
  new row; the only writes are these, member removal, tombstone replay,
  the leave hook and a member merge (Members and workspaces), each of which
  removes, narrows or moves what the member already has.
- **Enforced narrowings** saved while on stay enforced after switching off
  (M-07; off never widens).

The preference adapter, used only while on. `internal/store/preference.go`
keeps its interface (`:39-72`) and picks the path by the switch; while on:

| Old call | Acts on |
|---|---|
| `ListPreferences` | rule entries from preferences, `Enabled = state = 'active'`, `Text = body` |
| `AddPreference` | a new `pref-X` row in `member_preferences` and, in the same transaction, entry `pref-X` and M-07's `AddMemberRule` (judged, narrow) rule `rul-X`. Cap stays 200 for this path |
| `UpdatePreference` text | an `erase_on_edit` entry: body replaced, versions cut to the new one, tombstone edit lines as today (`internal/preference/preference.go:235-263`). Otherwise a new version. Mirrored |
| `UpdatePreference` enabled | state `active` or `retired` (versions `on`/`off`), and rule `active`/`off`. Mirrored |
| `DeletePreference` | the M-06 purge, mirrored |
| `DeleteMemberWithPreferences` | collects every entry id of the member (all kinds and states) and every preference id for the tombstones; it does so with the switch off too (Members and workspaces) |
| `PreferenceTimes`, `ApplyPreferenceTombstones` | every `assistant_memory` id and every `member_preferences` id (M-06); the replay over `assistant_memory` runs with the switch off too |
| `TouchPreferences` | `TouchMemoryEntries` |

`assistant.remember` while on writes a rule, so M-07's "A legacy save
follows these checks" decides it before the adapter is called (checks 2,
3, 5 and 7 of the `rule` kind). Where check 7 would park, the save is
refused with M-07's text, and a `replaces` id is always refused: only the
person's Edit on the Rules page replaces a rule's words. The adapter then
writes only new judged rules from preferences.

*No silent wait.* Nothing in M-02 makes a call wait on the person. A parked
`rule` request waiting for **Save rule** and a quarantined entry waiting
for **Keep** block no call: the turn goes on, and nothing is held for them.

The tool names `assistant.preferences`, `assistant.remember`,
`assistant.forget`, `assistant.preference.show` and the dashboard's
`preference.*` stay as they are, and the preference tools stay in the tool
list beside the new tools: M-14a's switch adds tools and removes none.

A member merge moves the absorbed member's whole memory and rules, in
`mergeRows`' transaction and with the switch on or off. The statement at
`merge_rows.go:120` stays, and the steps after it, in order:
1. rename each absorbed slug that collides with the survivor's at the same
   (kind, slug) in the same state group, active or quarantined, to
   `substr(slug,1,41) || '-' || substr(id,-6)`;
2. `UPDATE assistant_memory SET member_id = ?2 WHERE member_id = ?1`
   (versions and FTS rows follow by entry id and rowid);
3. the same for `assistant_memory_purges`, `member_rules` and
   `member_rule_events`, so every held, enforced and judged rule keeps its
   state and words under the survivor;
4. none of these steps is refused by the survivor's limits: a survivor over
   200 rules or 1,000 entries keeps them all and can add none until under.
The merge fails as a whole if any step fails.

*Opting into history.* `assistant.settings` with `memory_history: true`
(a new field on the existing settings method, which already carries
`preferences_enabled`, `docs/assistant.md:870-871`) sets
`assistant_settings.memory_history = 1`, clears `erase_on_edit` on all
the member's entries and sets `member_rules.keeps_history = 1` (M-07) on
all the member's rules, in one transaction. One name everywhere; the page's control is M-09's "Keep versions of rules from before
memory". It cannot be switched back.
Earlier text that was already erased stays erased.

*Switching the release off and undoing.* With `-assistant-memory`
off, today's behaviour holds exactly: the `assistant.memory.*` methods
answer M-14a's "the Assistant's memory is not switched on on this server",
M-03, M-04 and M-08 are inert, and `memory_history` cannot be set.
`member_preferences` is the store of preferences (above), so the old
**Settings → Memory** list, `preference.*` and the four assistant tools work
on the same rows with today's erase-on-edit, and M's tables take no new
row (the removing and narrowing writes above still run). Switching off after on shows the preferences the member last saw,
because the mirror kept the old table current. Enforced narrowings saved
while the switch was on stay enforced when it is switched off again (M-07;
off never widens). Going back never needs the update snapshot: merging
with the switch off changes no row a person has. An older binary reads the
same table and the same tombstone file, whose line format does not change
(`internal/preference/tombstone.go:162-199`).

*Members and workspaces* (D.9).
- **Leaves a workspace:** the reads for loading, wake and sharing filter on
  `Reaches(workspace)`, so entries scoped there stop loading and stop being
  shareable at once. A hook at the grant revoke
  (`internal/store/workspace_access.go:171-174`), in the revoke's
  transaction and with the switch on or off, also sets `share = 'mine'` on
  that member's entries scoped there whose share is `shareable`, and on no
  other row (`private/` entries stay `private`). Rejoining shares nothing
  again until the person sets it, and `SetMemoryShare` refuses `shareable`
  while the owner does not reach the workspace.
- **Removed:** `DeleteMemberWithPreferences` deletes the member, with the
  switch on or off. It first collects every `assistant_memory` id of the
  member (all kinds and states) with the preference ids, and the commit
  writes a `deleted` tombstone for each before the transaction commits. The
  cascade removes entries, versions, purges and FTS rows, because the
  delete trigger fires on the cascade, as `memory_fts` relies on
  (`internal/store/migrate.go:1844-1846`). The replay over
  `assistant_memory` runs at every start whatever the switch, so a restored
  copy brings none of the entries back. In the same transaction it calls
  M-12's `DeleteMemberProposalsTx(tx, member)` (screens section, M-12),
  which deletes every proposal of the member, open or closed, and with it
  its `questions_fts` rows; `present_requests` rows go by their member
  foreign key. M-12 makes the same call from `DeleteMember`.
- **Workspace deleted:** entries stay, and they read as scope "a workspace you
  no longer reach". There is no foreign key, as in `member_preferences`.

*Page methods* (`internal/protocol/assistant_memory.go`,
`internal/sshd/assistant_memory.go`, registered from `init` like
`internal/sshd/preference.go:24-55`). There are eleven, nine for reading
and correcting plus `undo` and `review`. The folder counts and the
limits are modes of `list`, and the confirmation preview is a mode of
`forget`. **Preview as teammate** is not in M: T-03 owns its method and its
page control, beside the share control.

Addressing: `read` and `history` take `path` (the active entry at that
path) or `id` (any entry). Every method that changes an entry takes its
`id`, never a path, with `expected_version`; the store checks member, id
and version in the change's transaction, so a change never lands on
another entry that took the same path. Only `edit` that adds takes a
`path`, with `expected_version: 0`. Below, `entry` means `path` or `id` and
`id` means the id alone.

| Method | Params | Result |
|---|---|---|
| `assistant.memory.list` | `folder?`, `state?`, `workspace_id?`, `page?` | with no `folder`: folders with counts by state, quarantined count, active entries and bytes against limits. With `folder`: entries (header and a body excerpt of at most 2 KiB) |
| `assistant.memory.read` | `entry` | entry, rendered Markdown, rule effect, source link target |
| `assistant.memory.history` | `entry`, `from?`, `to?` | all versions with bodies; with `from` and `to`, a unified diff `patch` made by the server with `go-difflib` |
| `assistant.memory.edit` | `id`, `body`, `reason?`, `until?`, `expected_version`; to add, a `path` with no active entry and `expected_version: 0`, plus `workspace_id?` | new version, or a new entry with `written_by: person`, `trust: person`. Refused on `rules/` (the Rules page's `assistant.memory.rules.*`), `decisions/` and quarantined entries |
| `assistant.memory.forget` | `id`, `expected_version`, `confirm` | `confirm: false` returns what goes (M-06) and changes nothing; `confirm: true` purges |
| `assistant.memory.share` | `id`, `share` (`mine`, `shareable`), `expected_version` | entry, or the `NeverShareable` refusal |
| `assistant.memory.quarantine_keep` | `id` (a quarantined entry), `expected_version` | entry, now active |
| `assistant.memory.quarantine_drop` | `id` (a quarantined entry), `expected_version` | the purge (M-06) |
| `assistant.memory.search` | `query`, `folder?`, `state?`, `limit?` (at most 20), `cursor?` | the page's search box: entries through `SearchAssistantMemory` with `AudiencePage`, conversations and past questions through M-10's `SearchHistory` and `SearchQuestions`; ranking is M-10's |
| `assistant.memory.undo` | `id`, `version` | specified and counted in M-04: undoes a write shown in a memory chip within 24 hours; a create is retired, an edit restores the version before, a retire is set active, a quarantined write is retired. Never purges; Forget stays the one purge |
| `assistant.memory.review` | `id`, `action` (`keep`, `retire`), `expected_version` | Keep or remove on the Memory page (D.6): `keep` marks it reviewed and leaves it active; `retire` retires it (a new version, still searchable, can be forgotten) |

Authority, checked in `assistantMemoryMethod` (a copy of the shape at
`internal/sshd/preference.go:81-101`):
1. A connector or connector-client call is refused, as for preferences
   (`:83-87`).
2. The call must come from a signed-in device. The rule is the check
   Floor F-01 adds. Until then the test is `connDevice(ctx) != ""`
   (`internal/sshd/question_answer.go:389-394`). The device is stored on
   the version row.
3. Every method acts on the caller's own member id. No method takes a member
   id, so an admin reads only their own memory.
4. A write may carry `expected_member_id`; `sameMember`
   (`internal/sshd/preference.go:57-63`) refuses one that names another
   member and accepts an empty one, since every method acts on the caller
   anyway (point 3).
5. No `assistant.memory.*` method is in the assistant tool table, which is
   S1's row "dashboard only". The Assistant reaches memory only through its
   own tools `aether_my_memory_*` (M-04). Today that table is `tiers`,
   `internal/assistant/tools/tools.go:44-69`. The writes go into the
   gateway's no-replay list next to `preference.*`
   (`internal/localgw/backend.go:552-554`).
6. With the Assistant off, every method works (D.8). With
   `-assistant-memory` off, every method answers M-14a's "the Assistant's
   memory is not switched on on this server".

Web client calls go in a per-track file, `web/src/lib/api-memory.ts`
(seam S6). Before S6 they go beside `api.ts:1228-1231`.

**Requirements with named tests.**

| Requirement | Test |
|---|---|
| M1's migrations create tables only and leave every `member_preferences` row as it was | `TestMemoryMigrationLeavesPreferences` |
| Switch on, then off: the member sees the same preferences they last saw, including edits, Off and adds made while on | `TestPreferencesOffAfterOnShowSameRows` |
| Edit a preference while off, then switch on: the entry shows the edit once (one new version) | `TestPreferencesEditWhileOffSyncsOnceAtSwitchOn` |
| Forget a preference-origin entry while on: the `member_preferences` row is deleted in the same transaction and the tombstone is written | `TestPreferencesForgetWhileOnRemovesOldRow` |
| The sync run twice changes nothing the second time | `TestPreferencesSyncIsIdempotent` |
| The sync never touches rows M created itself (ids not `pref-…`) | `TestPreferencesSyncLeavesMemoryOwnRows` |
| `preference.list/add/update/delete` and the four assistant tools give the same results with the switch off and on, except that while on a `remember` M-07's legacy-save checks refuse is refused | `TestMemoryPreferenceAPIUnchanged` (runs `internal/preference/preference_test.go` cases both ways) |
| A migrated row's text edit erases the old text until history is on; then it versions | `TestMemoryEraseOnEditUntilHistoryOn` |
| Every CHECK refuses its forbidden row (private share, shareable quarantined, rule not from person) | `TestMemorySchemaChecks` |
| Paths outside the seven folders, bad slugs, and `log/` or `team/` are refused | `TestMemoryParsePath` |
| Render and Parse round-trip; Parse refuses unknown keys and over 8 KiB | `TestMemoryRenderParseRoundTrip`, `TestMemoryParseRefuses` |
| Limits: the 1,001st active entry, 2 MiB plus one byte, the 51st quarantined entry are refused with the count | `TestMemoryLimits` |
| A team or outside write is quarantined and needs Keep to become active | `TestMemoryStateOnWrite` |
| **Member A can never read, list, search, count or infer B's entries**: every store function with B's id or entry id returns not found or empty; counts and limits ignore B; a slug taken by B does not refuse A | `TestMemoryIsolationAcrossMembers` |
| Search filters by member before scoring and scores from the member's rows only: B's matching entries, private or shareable, change neither A's results, their order nor their scores | `TestMemorySearchFiltersMemberFirst`, M-10's `TestOtherMemberCannotMoveRank` (entries half) |
| An admin calling every `assistant.memory.*` method reads only their own memory | `TestMemoryMethodsAdminReadsOnlyOwn` |
| A connector, a call with no device and the assistant tool socket are refused | `TestMemoryMethodsRefuseConnectorAndNoDevice`, `TestMemoryMethodsNotOnToolSocket` |
| A person adds an entry on the page: stored active, `written_by: person`, `trust: person`; refused in `rules/`, `decisions/`, `log/`, `team/` | `TestMemoryPersonAddsEntry` |
| A wake-turn write from a team or outside context is quarantined; a wake write to `private/` is refused | `TestMemoryWakeWrites` |
| Leaving a workspace stops its entries loading and sharing; rejoining does not share again | `TestMemoryLeaveWorkspace` |
| Leaving a workspace with the switch on or off sets only its `shareable` entries to `mine`, leaves `private/` entries private, and after rejoining with the switch on nothing is shared until the person sets it; `shareable` is refused for a workspace the owner does not reach | `TestLeaveOffRejoin` |
| Removing a member deletes entries, versions, FTS rows and purges, and writes tombstones | `TestMemoryDeleteMemberPurgesAll` |
| Removing a member deletes their proposals and those proposals' search rows in the same transaction | M-12's `TestRemoveMemberDeletesProposals` (run through `DeleteMemberWithPreferences`) |
| Removing a member with the switch off writes a tombstone for every entry id of theirs; restoring the earlier database copy and starting with the switch off, then on, brings back no entry, version or FTS row | `TestRemoveMemberOffRestore` |
| A member merge moves entries and renames colliding slugs | `TestMemoryMergeMembers` |
| A member merge, with the switch on or off, moves every entry (active and quarantined collisions renamed), purge row, rule and rule event; a call the absorbed member's held rule cards is still a card for the survivor; a survivor at 200 rules keeps all of them | `TestMergePreservesHeldRules` |
| `SharedMemoryEntries` returns only active, shareable, workspace-scoped, untouched entries of a reached workspace | `TestMemorySharedFilter` |
| With the switch on, the adapter is reached only after M-07's legacy-save checks: `replaces` is refused and below `server` the save is refused, with no rule, entry or preference changed | `TestRememberCannotReplaceRule` (M-07's test, run through the adapter) |
| Clearing or setting a preference's workspace while off, then switching on, changes the current entry's and rule's scope; with history on, an Edit's successor stays current across restarts and the sync never reactivates its predecessor; rule Undo and Forget reach `member_preferences` | `TestPreferenceScopeAndSuccessorRestart` |
| A preference with source `assistant` syncs as source `message` with its message id; one whose workspace was deleted keeps that scope, unreached, never all; a wake-turn write is stored with source `wake:<id>` | `TestSyncOrphanAssistantPreference` |
| A member at 200 active rules who adds a preference while off gets it as a rule at the next start; two preferences with the same words stay two rules with their own ids | `TestSyncAtCapAndDuplicates` |
| A parked rule request and a quarantined entry make no call wait | `TestParkedRequestAndQuarantineBlockNoCall` |
| `-assistant-memory` off: `assistant.memory.*` answer M-14a's refusal, `preference.*` and the four preference tools behave exactly as today on `member_preferences`, and no row is written to M's tables | `TestMemorySwitchOffKeepsPreferences` |
| `review` keeps or retires an active entry, never purges, and refuses a stale version | `TestMemoryReviewKeepOrRetire` |
| `read` and `history` name an entry by `path` or `id`; every change names it by `id` and `expected_version`; another member's path or id reads as not found | `TestMemoryMethodsPathOrID` |
| An entry retired on another device and a new entry created at the same path: a change sent with the old id and version changes nothing and answers stale; a quarantined and an active entry at one path are each changed only by their own id | `TestPathReuseCannotShareOrUndo` |
| `history` with `from` and `to` returns the server's unified diff | `TestMemoryHistoryPatch` |

**Size.** Code: schema and migration 210, store 785, `memstore` 450,
preference adapter switching by the switch 150, switch-on sync and mirror
560 with their tests, member merge, leave and removal in both switch states
55, page methods and protocol 420, `review` 40. Tests 1,520. Docs 80.
**About 4,250 with the page methods, against the plan's 1,800.** The plan's figure did not include the page methods, the preference
adapter, the sync and mirror or the isolation tests. `assistant.memory.undo` is counted in M-04,
where it is specified; the web client calls are counted in M-08.

**Needs / order.** Built on M's own files before W merges. From W it needs
only W-17's `level.Of(ctx)` for the `trust` of a model write. M-04 passes the
level in, and until W-17 lands the stub is `outside` (table at the top). It
also takes the device rule from Floor F-01's check (stub above), the S1 row
"dashboard only" (stub: not listed in `tiers`) and S6 for the client file. The migration is provisional and renumbered at the
final rebase (also re-check `migrate.go` versions against `main` before
merging).

**Proof steps.** M1's proof "remember": (1) on a private instance with
the switch off, a member has two preferences; the database after the M1
update still holds both rows unchanged and M's tables are empty. Switch on
and restart: both show as `rules/preference-….md` entries with their dates,
and `preference.list` returns them unchanged. Edit one on the Rules page,
switch off and restart: Settings → Memory shows the edited text. (2) A stated preference appears as a dated entry with
its source (with M-04, M-03). (3) `member-b` signs in and calls every
`assistant.memory.*` method. None returns `member-a`'s data, and the admin's calls
return only their own. Acceptance (plan I): step 2's `rules/` entry. M-02
claims neither clause of step 25.

**Open decisions.**
- Reviewer: the 5,000 all-state entry cap. Pick: 5,000. Alternative: no
  all-state cap, only the 1,000 active entries and 2 MiB.
- Reviewer: whether old `import`-sourced preferences stay active. Pick: yes,
  as today. Alternative: synced quarantined like new imports.

**Wording.**

| Surface | Text |
|---|---|
| Path refusal | `<path> is not a memory path: use rules/, decisions/, lessons/, procedures/, context/, promises/ or private/, then a name of a-z, 0-9 and -, at most 48 characters, ending .md` |
| Read-only folder | `log/ and team/ are shown, not stored; nothing can be written there` |
| Body too long | `the entry is <n> bytes; the limit is 8,192` |
| Active limit | `you keep 1,000 active entries, the limit; retire or forget one first (Keep or remove)` |
| Text limit | `your active entries hold <n> of 2 MiB; retire or forget one first (Keep or remove)` |
| Quarantine limit | `50 entries already wait for you to keep or drop; drop some first` |
| Stale edit | `entry <id> changed since you saw it, so nothing was changed; reload it` |
| Not yours / missing | `entry <id> not found` |
| Edit refused on a rule | `a rule is changed on the Rules page` |
| Edit refused on a decision | `decisions are written by the server from records; nothing to edit` |
| No device | `memory is changed only by you in the Cloudfield app or CLI on a signed-in device` |
| Connector refusal | `memory is private: only you can read or change it, in the Cloudfield app` |
| History opt-in | the control is M-09's "Keep versions of rules from before memory"; no second label here |
| Add on the page, wrong folder | `entries are added in lessons/, procedures/, context/, promises/ or private/; add a rule on the Rules page` |
| Wake write to private | `private notes are never read or written in a wake turn` |
| Switch off | M-14a's `the Assistant's memory is not switched on on this server` |
| Review, wrong action | `action must be keep or retire` |
| Scope caption of a left workspace | "Scoped to a workspace you no longer reach; not loaded" (shown by M-08) |

### M-05 Private entries, and the check that keeps them out of outbound writes (M1)

**Rule the part adds.** Only the member's own conversation reads `private/`.
A context that has read a private or private-touched entry is marked until
the context is replaced. In a marked context, every memory write is stored
`touched_private`, and every free-text write to anything outside memory is
a card. No grant, rule or auto-approval passes it. Private is never in a
wake turn, a lookup or an export unless ticked.

**Today.**
- Today's text-match check makes a card when a launch or message carries a
  preference's words. It is `carriesPreference`
  (`internal/assistant/preference.go:464-488`), called by auto-approval
  (`internal/assistant/confirm.go:245`) and approval rules
  (`internal/assistant/rules.go:150`).
- The gate order is the closure `approver`
  (`internal/assistant/confirm.go:54-160`), which S3 turns into a named
  list.
- The conversation's stored row is `assistant_sessions`, one per member, with
  `harness_session_id`, `generation` and `temporary`
  (`internal/store/migrate.go:1698-1705`, `:2269`;
  `internal/store/assistant.go:15-35`). **New conversation** clears
  `harness_session_id` and bumps `generation`
  (`internal/store/assistant.go:150-172`, called from
  `internal/assistant/assistant.go:817`). A start records the harness
  session id the agent reports (`internal/assistant/assistant.go:603-650`).

**Design.**

*Where the mark lives.* The column is
`assistant_sessions.private_read_session TEXT NOT NULL DEFAULT ''`. Reading a
`private/` or `touched_private` entry sets it to the row's current
`harness_session_id`, in the same transaction as the read. If the write
fails, the read fails. The mark holds when
`private_read_session <> '' AND private_read_session = harness_session_id`.
That clears it with no extra code wherever the context is replaced: **New
conversation** blanks `harness_session_id`; an agent switch, or a lost
session the host replaces, stores a new one. It survives a restart because
it is a column. Store function:
`MarkPrivateRead(ctx, member, harnessSession string) error` and
`PrivateRead(ctx, member) (bool, error)`.

The mark needs nothing from W: the conversation is the only context that
can read private. A wake turn neither reads nor writes `private/`
(`AudienceWake`), so a wake context is never marked.

*`touched_private` on later writes.* `PutMemoryEntry` takes
`MemoryWrite.Context` (the member id and whether the write comes from the
conversation or a wake turn). It reads
`PrivateRead` in its own transaction and sets `touched_private = 1`, which
the CHECK then keeps from ever being shareable. Rule entries written by M-07
from a marked context get the same flag.

*The one gate.* The gate is `privateReadGate` in
`internal/assistant/gate_private.go`, registered in S3's ordered list as
`"private-read"`, in the list W then M edit (plan H.4). The order, stated
the same in M-07: `authority` (the grant decision; S3's name) → W-17's
`level` gate → `private-read` (M-05) → `narrowing` (M-07) → `grant-pass` →
`approval-rule` → `auto-approval` → `raise`; C-10's widening gate goes after
`narrowing`. Names other than M's are S3's and W's. When both M gates match,
`private-read` answers first (its card offers nothing to approve) and
`narrowing` does not count that call. Its logic:

```go
// A call carrying free text to any audience outside memory, from a context
// that read private memory, becomes a card; nothing passes it alone.
func privateReadGate(ctx context.Context, g *Gatecall) Verdict {
    if g.Decision.Kind != grant.Pass && g.Decision.Kind != grant.Rules { return Next } // Refuse stays terminal; CardOnly and Park already reach the person
    if !g.Context.PrivateRead { return Next }
    if len(methods.FreeTextParams(g.Method, g.Params)) == 0 { return Next } // S1 row: free-text params and their audience (W-17)
    if methods.IsMemoryWrite(g.Method) { return Next }                     // memory writes carry touched_private instead
    return CardOnly("this conversation has read a private note")
}
```

- **In a wake turn** the verdict is "park", following W-12's door. It cannot
  happen while `AudienceWake` holds.
- **Before S3:** `approver` (`internal/assistant/confirm.go:54`), after
  the grant decision `d` is computed and the context level is read, first
  returns the refusal when `d.Kind` is `Refuse` (today's text,
  `confirm.go:81-82`), then calls `privateReadGate`, then M-07's
  `narrowing`, and only then the switch on the other kinds; each gate
  returns early with a card. This gives the pinned order authority (a
  refusal ends there), level, `private-read`, `narrowing`, the pass gates,
  raise. M-07 states the same layout.
- **A refusal is terminal.** No M gate turns a `Refuse` into a card, in the
  stub or in S3's list; `private-read` acts only when the decision is
  `Pass` or `Rules`.
- **Before W-17's free-text table:** every confirmed call counts as carrying
  free text, which fails closed.

`carriesPreference` stays as it is, since it reads the same rows through the
adapter.

*No silent wait.* A call the gate turns into a card waits on the person, so:
- **Pushed at once.** The card is raised through today's `raise`
  (`internal/assistant/confirm.go:87-101`) and pushed through the card push
  path (`announceCard`, `internal/push/cards.go:233-238`) with a Needs you item,
  in a conversation turn and in a wake turn alike. M adds no delay or
  batching; the person's own digest and quiet-hours settings apply as to
  any card. In a wake turn the call parks and the push goes out when it
  parks (W-12's door, W-08's push; table at the top).
- **Private push.** The push and the Needs you item say only what kind of
  action waits and why ("a private note was read"), never the call's text,
  as a private card's push does today (`Card.Private`, `internal/push/cards.go:30-33`).
- **One tap.** The push opens the card itself (`CardLink` with the card id,
  `internal/push/cards.go:25-27`, `:60`), where **Approve** and **Deny** are
  one tap each; **Start fresh** sits beside them. **Start fresh** runs the
  Assistant panel's New conversation action, with its confirmation; a
  pending card ends with the conversation.
- **Only the member decides it.** The private-read card follows M-07's
  connector rule for both M gates (rules section, M-07 "The gate",
  connector turns): it is decided only by the member in a Cloudfield client,
  and a connector sees only that it waits there. Tested by M-07's
  `TestConnectorCannotEchoNarrowing` (private-read half).
- **It says why.** The card's reason names the cause (Wording). There is no
  rule to name. The card counts in the waiting list of the session the call
  names, which M-11b and M-12 show (screens section).
- **Nothing waits without an item.** Every outcome of the gate that waits
  (card in a conversation, park in a wake turn) has a push and an item
  until it is answered, expires or its session ends.

*Never in a wake, lookup or export.* `AudienceWake` and `AudienceStanding`
leave out `private/`. `SharedMemoryEntries` can never return it (the
`NeverShareable` CHECK). `AudienceExport{Private: false}` is the default, and
part D's export sets `true` only from the tick on the page.

**Requirements with named tests.**

| Requirement | Test |
|---|---|
| Reading a private or private-touched entry in the conversation sets the mark in the same transaction | `TestMemoryPrivateReadMarks` |
| The mark survives a server restart (reopen the store) | `TestMemoryPrivateMarkSurvivesRestart` |
| New conversation and an agent switch clear it | `TestMemoryPrivateMarkClearsOnNewContext` |
| A write from a marked context is `touched_private` and refused `shareable` | `TestMemoryTouchedPrivateNeverShareable` |
| A marked context's free-text call becomes a card even with a grant, an approval rule and auto-approval that would pass it | `TestAssistantPrivateGateCardsFreeText` |
| A typed call with no free text still follows class and rules | `TestAssistantPrivateGateTypedPasses` |
| The gate is in S3's pinned order after `level`, before `narrowing` and every passing gate | `TestGateOrderPinned` (S3's test; M adds two rows) |
| Wake, standing, teammate and default export audiences never return `private/` | `TestMemoryPrivateAudiences` |
| Member B's private read never marks A's context, and A's mark is not visible to B | `TestMemoryPrivateMarkPerMember` |
| A grant decision of `Refuse` in a marked context stays a refusal with its text, in the stub and in S3's list; no card is raised | `TestPrivateNeverConvertsRefusal` |
| A private-read card in a conversation turn, and a private-read park in a wake turn, each make a push and a Needs you item at once; the push carries no text of the call and opens that card | `TestPrivateReadCardPushesAtOnce` |
| Walking every outcome of the gate (next, card, park, and each decision kind), every outcome that waits has a push and an item until it is answered, expires or its session ends | `TestPrivateReadNoWaitWithoutItem` |

**Size.** Code 210, tests 290, docs 35: **about 535, against the plan's
300.** The gate's test matrix, the refusal order and the push tests are the
difference.

**Needs / order.** M-02. S3, or the stub at `confirm.go:54`. W-17's
free-text audience in the S1 row and W-12's wake door (stubs in the table at
the top: every confirmed call counts as free text; park). The mark column and
store functions are M's own files. The gate registration waits for W's
gate list.

**Proof steps.** M1's proof "remember", "a private entry never appears in an outbound write": in
the conversation, the member asks about a `private/` note, then asks the
Assistant to message a session with it. A card shows, although an approval
rule covers messages. Then **New conversation**: the same message with no
private read passes by the rule. Acceptance step 25, private-note clause:
the private note is in no launch, export (unticked), lookup or connector
read.

**Open decisions.**
- Reviewer: whether a person's typed text in the same marked conversation
  ("send this exactly: …") should also card. Pick: yes; in a marked conversation
  every free-text write to anything outside memory is a card. Alternative: pass text the person typed
  verbatim in the turn's prompt.

**Wording.**

| Surface | Text |
|---|---|
| Card reason | "This conversation has read a private note, so I ask before I send anything. **Start fresh**" |
| Push body and Needs you item, private-read card | "<kind of action> waits for you: this conversation read a private note" (no text of the call; W-285) |
| Share refusal, private folder | `private notes are never shared` |
| Share refusal, touched | `this entry was written after reading a private note, so it is never shared` |
| Export checkbox | **Include private notes** |

### M-06 Supersede, expiry, Forget (M1)

**Rule the part adds.** Every change of an entry is a version, and only the
server links entries with `supersedes`. An entry retires on its `until` date
or event, by a server sweep with no model. Forget purges the entry at once
and for good, after a confirmation that names what goes. It removes every
version and every earlier entry the entry superseded or was superseded by, the search rows, the old text in the log, and any copy a restored
backup would bring back. Forgetting never widens what passes: forgetting the
words of an enforced narrowing rule keeps its restriction as a hold only the
person lifts. Switching memory off disables no enforced rule.

**Today.**
- Forget: the delete runs in one transaction with a tombstone synced before
  commit (`internal/preference/preference.go:268-295`;
  `internal/store/preference.go:216-237`). Then the log scrub with retry
  (`internal/preference/preference.go:316-357`), and replay at start
  (`internal/preference/tombstone.go:202-256`, called at
  `internal/server/server.go:348-351`).
- Periodic job pattern: `expireKnowledge`, a one-minute ticker started with
  the server (`internal/server/knowledge_expiry.go:11-29`,
  `internal/server/server.go:1098`).
- Member removal with tombstones: `internal/store/preference.go:239-286`.

**Design.**

*Versions.* Every `PutMemoryEntry`, `EditMemoryEntry`, share, keep,
retire, expire and on or off writes `version + 1` and one
`assistant_memory_versions` row with the `change` kind, in the same
transaction. The row holds the whole header of that version, scope and until
included, so M-04's Undo (`UndoMemoryWrite`) restores an earlier version
whole: body, reason, author (`written_by`), trust, source, scope, until,
share, `touched_private` and state, with the person and device recorded in
`changed_by` and `device` only. An `erase_on_edit` entry keeps only its current version (M-02).

*Supersede.* `SupersedeMemoryEntry(ctx, member, oldID string, w MemoryWrite) (old, cur Entry, err error)`
sets the old entry `superseded` with `superseded_by`. It creates the new one
`active` with `supersedes`, at the same or another slug. Only server paths
call it:
- M-07's rule **Edit** by the person, through `putRuleEntryTx` in the rule's
  transaction (C.5);
- the person's **Keep** of a quarantined entry that shares a path with an
  active one. The quarantined entry becomes active and the active one is
  superseded.

No tool parameter reaches it. Superseded entries stay searchable, labelled
as superseded (D.6).

*Expiry.* The sweep is `expireMemory(ctx, db)` in
`internal/server/memory_expiry.go`, a copy of `expireKnowledge`: at start,
then every minute. It calls `db.ExpireMemory(ctx, now)`, which:
1. retires active entries with `until_at <= now` (change `expire`);
2. retires active entries whose `until_event` has happened. Event kinds
   resolve from store rows only, in the form M-07 uses: `session_ended:<run id>`
   when the run's status is terminal; `session_merged:<run id>` when the
   session's close check reports `merged_pull_request` (M-07). Other kinds
   are refused at write. A pull request event is added when a stored
   pull request state exists;
3. for members with a due `rules/` entry, calls M-07's
   `lapseDue(ctx, tx, member, now)` in the same transaction, so the rule and
   its entry lapse together (M-07 also lapses on read). Lapsed rules show
   **Remove** or **Keep** (supports acceptance step 25, lapsed-rule
   clause, which M-07 and M-09 claim);
4. once a day, deletes version rows older than 365 days other than each
   entry's current one, then runs the log scrub. Retention is not a forget,
   so it writes no tombstones.

Readers treat an entry past `until_at` as retired before the sweep runs, as
knowledge readers do (`internal/server/knowledge_expiry.go:13-15`).

*Forget.* There is no bin (owner decision).

```go
// internal/memstore/forget.go
func (s *Service) ForgetPreview(ctx, member, id string) (ForgetPreview, error)  // assistant.memory.forget with confirm false: entries of the lineage n, versions n, search rows, rule effect, kept restriction, cited answers n (T)
func (s *Service) Forget(ctx, member, id string, expectVersion int, device string) (ForgetResult, error)
// internal/store/assistant_memory_forget.go
ForgetMemoryEntry(ctx, member, id string, expectVersion int, why, device string, commit func(PurgedEntry) error) (PurgedEntry, error)
```

`ForgetMemoryEntry`, in one transaction:
1. reads the entry, keyed by member, and refuses a stale `expectVersion`;
2. collects its lineage: every entry of the member reachable from it
   through `supersedes` and `superseded_by` in either direction, and, for a
   preference-origin entry, every entry with its `pref_origin`. Forget acts
   on all of them; the preview counts them;
3. for each entry of the lineage with `rule_id` set, calls M-07's
   `HoldRuleForForgetTx`: the active enforced narrowing keeps its hold, and
   every other rule row of the chain (superseded, off, retired) is retired
   `forgotten` with words and reason cleared, so no Undo or restore can
   bring a forgotten row back;
4. deletes every entry of the lineage, so the cascade removes the versions
   and the trigger removes the FTS rows (secure delete is on in both the
   database and the FTS table);
5. inserts one `assistant_memory_purges` row per entry (id, kind, rule id,
   version count, device, time; never text);
6. runs each registered purge hook with every purged entry and rule id.
   T-03 registers one that deletes stored peer answers citing the entry
   (E.5). M-11a registers one that deletes or blanks the stored body of
   every `present_requests` row that wrote or names a rule of the lineage,
   parked ones included. M-03 registers one that marks the member's
   instruction files (`MEMORY.md`, `AGENTS.md`, `CLAUDE.md`) stale, so they
   are rewritten without the words before any agent session reads them
   again;
7. runs `commit`, which appends `<id> deleted` for every entry id of the
   lineage to the tombstone file and syncs it before the commit, exactly as
   `Delete` does (`internal/preference/preference.go:274-281`).

After the commit, `preference.Service.scrub()` clears the log. The
preference service gains two exported methods so memstore reuses them
without a copy: `RecordDeleted(ids ...string) error` and `Scrub()`. A
preference delete through `preference.delete` takes the same path.
**Drop** on a quarantined entry is the same purge with `why = 'drop'`.

*Replay after a restored backup.* `ApplyPreferenceTombstones` runs over
`member_preferences` as today and, with the switch on or off, over
`assistant_memory`. For each `deleted` id still present, it runs the same
purge with `why = 'replay'`, including `HoldRuleForForgetTx`, so a restored
copy does not bring the words back. Each lineage id has its own line, so a
restored copy loses the whole chain. `replaced` lines
delete only `erase_on_edit` entries, as today
(`internal/store/preference.go:344-381`). The tombstone line format does not
change, so an older binary still reads the file.

*The hold, and the interface M-07 exposes* (package `store`, M-07's
file `internal/store/member_rules.go`; M-07 owns the definitions):

```go
// HoldRuleForForgetTx runs in the purge's transaction, idempotent so a replay does the same:
//  enforced narrow -> stays active, held = 1, words, reason and entry_id cleared
//  judged          -> retired (ended_reason 'forgotten'), words and reason cleared; the row stays
func HoldRuleForForgetTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string) error

// lapseDue retires every due rule row and its entry, in the caller's transaction.
func lapseDue(ctx context.Context, tx *sql.Tx, member domain.MemberID, now time.Time) error

// putRuleEntryTx and setRuleEntryStateTx (M-02's) write or change the rule's entry in M-07's transaction.
```

The hold is M-07's `held` column with its CHECKs. M has no widening rule
and writes no grant version; release C1 adds the widening case and
blanks the words it stores on its grant version through the hook M-07's
one-transaction writer leaves. Only the person lifts a hold, with
`assistant.memory.rules.lift_hold` (M-07, on the M-09 page), from a
signed-in device.

A judged rule keeps no restriction after Forget: its restriction lives only
in its words, and it never changes what the server lets pass (C.5), so
retiring it without words widens nothing. Preference-origin rules are
judged, so their forget behaves as today; while the switch is on, Forget of
a `pref-…` entry also deletes its `member_preferences` row through
`mirrorPreferenceTx` in the same transaction (M-02).

*A hold is never silent.* Forget itself makes no call wait. A held rule is
listed on the Rules page as "Restriction kept · Review or lift" from the
moment of the Forget, and a call it turns into a card is pushed and shown as
M-07 states for any enforced narrowing, with the hold line in place of the
words. The Forget preview names the kept restriction before the person
confirms.

*Memory off.* `assistant_settings.preferences_enabled = 0`
(memory off) and temporary chat stop every read and write of personal
entries by the model (`internal/assistant/preference.go:96-132`). Rules are
the exception, so that switching memory off never widens what passes:
enforced rules stay enforced, because M-07's gate reads `member_rules` and
never this setting, and judged rules still load (M-03 reads them with
`AudienceStanding` whatever the setting). With
`-assistant-memory` off, today's behaviour holds exactly (M-14a).

**Requirements with named tests.**

| Requirement | Test |
|---|---|
| Every change writes exactly one version with its change kind | `TestMemoryVersionPerChange` |
| A version row holds its scope, until, author, trust, source, share and `touched_private`; `UndoMemoryWrite` of an Assistant edit restores the earlier version with its own author, trust, scope and until, and records the person only in `changed_by` | `TestMemoryVersionRowsCarryRestrictions`, with M-04's `TestUndoCannotPromoteModelText` |
| Only server paths set `supersedes`; a tool write to an existing path versions it | `TestMemorySupersedeServerOnly` |
| An entry past `until_at` reads as retired before and after the sweep | `TestMemoryExpiryByDate` |
| `session_ended:<run id>` and `session_merged:<run id>` retire their entries; an unknown event kind is refused at write | `TestMemoryExpiryByEvent` |
| A rule entry and its rule lapse in one transaction through M-07's `lapseDue` | `TestMemoryExpiryRuleTogether` |
| Versions older than 365 days are pruned except the current one | `TestMemoryVersionRetention` |
| Forget removes the entry, every version and its FTS row; a search for its words finds nothing; the purge row holds no text | `TestMemoryForgetPurgesAll` |
| The tombstone is synced before the commit, and a failed sync forgets nothing | `TestMemoryForgetTombstoneFirst` |
| Restoring an older database copy and restarting purges the entry again, including the rule's words | `TestMemoryForgetReplayAfterRestore` |
| The log scrub runs after Forget and retries while a reader holds the log | `TestMemoryForgetScrubsLog` |
| Forgetting an enforced narrowing rule's words keeps the rule enforced, held, with no words anywhere | `TestMemoryForgetNarrowKeepsHold` |
| Forget writes no grant version and changes no grant table | `TestMemoryForgetTouchesNoGrant` |
| No forget makes a call pass that passed nothing before (each rule kind, replayed against the `narrowing` gate) | `TestMemoryForgetNeverWidens` |
| Memory off and temporary chat leave every enforced rule enforced, and judged rules still load | `TestMemoryOffKeepsRules` |
| Member A cannot forget, preview or expire-affect B's entry; B's purge rows never appear to A | `TestMemoryForgetIsolation` |
| A stale `expected_version` forgets nothing | `TestMemoryForgetStale` |
| Forget of a rule edited once or more (saved from a parked request, edited, reopened) purges every entry of its lineage, clears the words of every rule row of the chain, writes a tombstone per entry id, and leaves an enforced narrowing held; no search, history, Undo or restore returns earlier words, and restoring the earlier database copy brings none back | `TestForgetEditedRuleRestore` |
| Forget runs M-11a's and M-03's purge hooks: no `present_requests` body and no instruction file read by a later agent session holds the forgotten words | `TestForgetScrubsRequestsAndInstructionFiles` (hooks registered by M-11a and M-03) |
| A preference deleted, or an `erase_on_edit` one edited, with the switch off leaves no copy of the old words in M's tables or FTS | `TestPreferenceForgetWhileOffPurgesMemoryCopy` |
| A held rule is listed on the Rules page from the moment of the Forget, and the Forget preview names it | `TestForgetHoldListedAtOnce` |

**Size.** Code 420, tests 510, docs 55: **about 985, against the plan's
400.** The replay and never-widens tests across rule kinds and the lineage
purge are most of the difference.

**Needs / order.** M-02. M-07 for `HoldRuleForForgetTx` and `lapseDue`;
until M-07 is on the branch, rule entries have no `rule_id` (exactly the
synced preferences) and the purge calls nothing. Its own files can be
built before W merges. T-03 registers its purge hook later.

**Proof steps.** M1's proof "remember", "a correction on the page supersedes it": the member edits a
procedure entry, and History shows both versions with a diff. Then the
member forgets an enforced narrowing rule ("ask me about migrations"). Its
words are gone from the Rules page, search and `MEMORY.md`. The Rules page
shows "Restriction kept · Review or lift", and the next matching call is
still a card. Restore an earlier copy of the database and restart: the
words stay gone (tombstone replay).
Acceptance step 25, lapsed-rule clause: supported by the sweep; M-07 and
M-09 claim it.

**Open decisions.**
- Reviewer: forgetting a judged rule. Pick: retire it without words (M-07's
  `HoldRuleForForgetTx`). Alternative: keep an opaque judged hold, which
  would give the model nothing to apply.
- Reviewer: the event kinds for `until`. Pick: `session_ended` and
  `session_merged` only. Alternative: add pull request events once a pull
  request state is stored.

**Wording.** Server texts only. The Forget and Drop confirmations, Keep, the
quarantine heading, the superseded and retired labels and the hold line are
page texts, owned by M-08 (Memory) and M-09 (Rules). The facts the Forget
confirmation must state (versions, search rows, kept restriction, teammates'
stored answers removed, the conversation kept until its history is deleted)
come from `ForgetPreview`.

| Surface | Text |
|---|---|
| Unknown event refusal | `until must be a date or one of: session_ended, session_merged` |
| Stale forget | `entry <id> changed since you saw it, so nothing was changed; reload it` |
| Forget confirmation fact, a rule edited before (page text, M-08) | "Its earlier wordings (<n>), from before each Edit." (W-284) |

### What release C1 needs from these parts

| C1 part | Needs | From |
|---|---|---|
| C-10 (widening rules) | Forget of a widening rule's words blanks the words C1 stores on its grant version, inside M-06's Forget transaction through M-07's `HoldRuleForForgetTx` and the hook M-07's writer leaves | M1 |
| C-12 (setup screen) | Setup rules are written through M-07, which writes M-02's `rules/` entry with `putRuleEntryTx` (source `setup:v1:q<n>`) | M1 |

### M-15 Retire the old preferences table (follow-up, after M1 is switched on and proven)

**Rule the part adds.** Once M1 has been switched on and proven,
`member_preferences` is dropped and the assistant memory tables are the only
store of preferences.

**Today.** After M1, `member_preferences` (`internal/store/migrate.go:2255-2267`)
is the source of truth while `-assistant-memory` is off, and M-02's
`SyncPreferencesIntoMemory` and `mirrorPreferenceTx` keep it and the new
tables equal (M-02).

**Design.** One small pull request with its own migration, not in M1 or M2:
the migration imports every member's preferences one last time, then runs
`DROP TABLE member_preferences` (step 6 of the migration list), both inside
the migration's own transaction. The import is the transaction-level body
of the sync, `syncPreferencesTx(ctx, tx, member)`, which
`SyncPreferencesIntoMemory` wraps in its own transaction in M1. The
migrator calls it for every member with preference rows, in the
transaction it already holds for that version, the way it runs Go steps for
`questionsOnMigration` (`internal/store/migrate.go:3816-3837`); it never
opens a second writer, since writes begin `IMMEDIATE`
(`internal/store/sqlite.go:41-43`, `:58-59`). A database that never ran M1's
switch-on, or that skips straight from before M1, gets every preference
imported by this step, because M1's create-only migrations run earlier in
the same upgrade.
It removes `SyncPreferencesIntoMemory`, `mirrorPreferenceTx`, the off path
of the preference adapter and its switch check; `store.PreferenceStore`
keeps its interface over the new tables only. `ApplyPreferenceTombstones`
then runs over `assistant_memory` only.

**Requirements with named tests.**
- The migration leaves every preference as a `rules/` entry and a judged rule with the same id and text: `TestRetirePreferencesTableKeepsEveryPreference`.
- `preference.*` and the four preference tools give the same results before and after: `TestMemoryPreferenceAPIUnchanged` (re-run).
- A tombstone written before the drop still replays: `TestRetirePreferencesTableReplaysTombstones`.
- A database from before M1 with preferences, opened directly by the M-15 build, ends with every preference as a `rules/` entry and a judged rule, in one migration transaction with no second writer: `TestUpgradeDirectlyToM15`.

**Size.** About 340: migration and its Go step 50, code removed or changed 120, tests 140, docs 30.

**Needs / order.** M1 merged, `-assistant-memory` switched on by its
follow-up, and the proof "remember" passed on that state. Nothing in M2 or
C1 needs it.

**Proof steps.** On a private instance switched on since M1: preferences
and rules are the same before and after the migration.

**Open decisions.** None.

**Wording.** None new.
