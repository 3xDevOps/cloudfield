package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
)

// Every function here takes the member first and keys each query by it, so
// another member's entry reads as not found, exactly as a missing one.

// AssistantMemoryStore is a member's Assistant memory (internal/memstore).
type AssistantMemoryStore interface {
	PutMemoryEntry(ctx context.Context, member domain.MemberID, w memstore.Write) (memstore.Entry, error)
	EditMemoryEntry(ctx context.Context, member domain.MemberID, id string, expectVersion int, e memstore.Edit) (old, cur memstore.Entry, err error)
	GetMemoryEntry(ctx context.Context, member domain.MemberID, id string, a memstore.Audience) (memstore.Entry, error)
	GetMemoryEntryByPath(ctx context.Context, member domain.MemberID, kind memstore.Kind, slug string, a memstore.Audience) (memstore.Entry, error)
	MemoryVersions(ctx context.Context, member domain.MemberID, id string) ([]memstore.Version, error)
	ListMemoryEntries(ctx context.Context, member domain.MemberID, q memstore.List) ([]memstore.Entry, memstore.Page, error)
	MemoryFolderCounts(ctx context.Context, member domain.MemberID) (memstore.Counts, error)
	SearchAssistantMemory(ctx context.Context, member domain.MemberID, q memstore.Search) ([]memstore.Entry, error)
	TouchMemoryEntries(ctx context.Context, member domain.MemberID, ids []string, at time.Time) error
	SetMemoryShare(ctx context.Context, member domain.MemberID, id string, share memstore.Share, expectVersion int, device string) (memstore.Entry, error)
	KeepQuarantined(ctx context.Context, member domain.MemberID, id string, expectVersion int, device string) (memstore.Entry, error)
	RetireMemoryEntry(ctx context.Context, member domain.MemberID, id string, r memstore.Retire) (memstore.Entry, error)
	ReviewMemoryEntry(ctx context.Context, member domain.MemberID, id, action string, expectVersion int, device string) (memstore.Entry, error)
	UndoMemoryWrite(ctx context.Context, member domain.MemberID, id string, version int, device string) (memstore.Entry, error)
	SharedMemoryEntries(ctx context.Context, owner domain.MemberID, ws domain.WorkspaceID, q memstore.SharedQuery) ([]memstore.Entry, error)
	AssistantWritesSince(ctx context.Context, member domain.MemberID, since time.Time) ([]time.Time, error)
	MemoryChangesSince(ctx context.Context, member domain.MemberID, t time.Time) ([]memstore.Change, error)
	SetMemoryHistory(ctx context.Context, member domain.MemberID) error
	MemoryForgetPreview(ctx context.Context, member domain.MemberID, id string, expectVersion int) (memstore.ForgetPreview, error)
	ForgetMemoryEntry(ctx context.Context, member domain.MemberID, id string, expectVersion int, why, device string, commit func([]memstore.PurgedEntry) error) ([]memstore.PurgedEntry, []PresentRequest, error)
	MemoryExportEntries(ctx context.Context, member domain.MemberID, private bool) ([]memstore.Entry, error)
	PushMemoryFolder(ctx context.Context, member domain.MemberID, files []memstore.File, p memstore.Push) (memstore.PushPlan, error)
	AssistantMemoryOn() bool
}

var _ AssistantMemoryStore = (*DB)(nil)

// memoryError is a memstore error that also matches the store's sentinel,
// so callers can test either.
type memoryError struct {
	err error
	is  error
}

func (e *memoryError) Error() string   { return e.err.Error() }
func (e *memoryError) Unwrap() []error { return []error{e.err, e.is} }

func entryNotFound(id string) error {
	return &memoryError{err: &memstore.NotFoundError{ID: id}, is: ErrNotFound}
}

func entryStale(id string) error {
	return &memoryError{err: &memstore.StaleError{ID: id}, is: ErrConflict}
}

const memoryColumns = `m.id, m.member_id, m.kind, m.slug, COALESCE(m.rule_id, ''), COALESCE(m.workspace_id, ''), m.share, m.state,
	m.written_by, m.source_kind, m.source_ref, m.pref_origin, m.person_only, m.trust, m.confirmed, m.touched_private,
	COALESCE(m.kept_at, 0), COALESCE(m.said_at, 0), m.reason, m.reason_by, COALESCE(m.until_at, 0), COALESCE(m.until_event, ''),
	m.supersedes, m.superseded_by, m.version, m.body, m.erase_on_edit, m.use_count, COALESCE(m.last_used_at, 0),
	m.created_at, m.updated_at`

func msTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func nullMS(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func untilEventText(u *memstore.UntilEvent) any {
	if u == nil {
		return nil
	}
	return u.String()
}

func scanMemoryEntry(row interface{ Scan(...any) error }) (memstore.Entry, error) {
	var (
		e                                         memstore.Entry
		kind, share, state, trust, ws, untilEvent string
		kept, said, until, used, created, updated int64
	)
	err := row.Scan(&e.ID, &e.Member, &kind, &e.Slug, &e.RuleID, &ws, &share, &state,
		&e.WrittenBy, &e.SourceKind, &e.SourceRef, &e.PrefOrigin, &e.PersonOnly, &trust, &e.Confirmed, &e.TouchedPrivate,
		&kept, &said, &e.Reason, &e.ReasonBy, &until, &untilEvent,
		&e.Supersedes, &e.SupersededBy, &e.Version, &e.Body, &e.EraseOnEdit, &e.UseCount, &used,
		&created, &updated)
	if err != nil {
		return memstore.Entry{}, err
	}
	e.Kind, e.Share, e.State, e.Trust = memstore.Kind(kind), memstore.Share(share), memstore.State(state), memstore.Level(trust)
	e.WorkspaceID = domain.WorkspaceID(ws)
	e.KeptAt, e.SaidAt, e.UntilAt, e.LastUsedAt = msTime(kept), msTime(said), msTime(until), msTime(used)
	e.CreatedAt, e.UpdatedAt = msTime(created), msTime(updated)
	if untilEvent != "" {
		u, perr := memstore.ParseUntilEvent(untilEvent)
		if perr != nil {
			return memstore.Entry{}, perr
		}
		e.UntilEvent = &u
	}
	if e.Kind == memstore.KindRule {
		e.Effect = "judged"
	}
	if e.State == memstore.StateActive && !e.UntilAt.IsZero() && !e.UntilAt.After(time.Now()) {
		e.State = memstore.StateRetired
	}
	return e, nil
}

// audienceFilter is the SQL an audience adds to a read of m, or an error
// for the zero audience.
func audienceFilter(a memstore.Audience) (string, error) {
	switch a.Kind {
	case memstore.AudienceKindPage:
		return "1", nil
	case memstore.AudienceKindConversation:
		return "m.state <> 'quarantined'", nil
	case memstore.AudienceKindWake:
		return "m.kind <> 'private' AND m.touched_private = 0 AND m.state <> 'quarantined'", nil
	case memstore.AudienceKindExport:
		if a.Private {
			return "1", nil
		}
		return "m.kind <> 'private'", nil
	case memstore.AudienceKindStanding:
		return "m.state = 'active' AND m.kind <> 'private' AND (m.until_at IS NULL OR m.until_at > unixepoch('subsec') * 1000)", nil
	}
	return "", memstore.ErrNoAudience
}

// lookupFilter is audienceFilter for a read of one entry by id or path:
// the conversation reads its quarantined entries one at a time, so the
// Assistant can update its own, and never finds them in a list or search.
func lookupFilter(a memstore.Audience) (string, error) {
	if a.Kind == memstore.AudienceKindConversation {
		return "1", nil
	}
	return audienceFilter(a)
}

func getMemoryEntry(ctx context.Context, q queryRower, member domain.MemberID, where string, args ...any) (memstore.Entry, error) {
	return scanMemoryEntry(q.QueryRowContext(ctx,
		`SELECT `+memoryColumns+` FROM assistant_memory m WHERE m.member_id = ? AND `+where, append([]any{member}, args...)...))
}

func (d *DB) GetMemoryEntry(ctx context.Context, member domain.MemberID, id string, a memstore.Audience) (memstore.Entry, error) {
	filter, err := lookupFilter(a)
	if err != nil {
		return memstore.Entry{}, err
	}
	e, err := getMemoryEntry(ctx, d.db, member, `m.id = ? AND `+filter, id)
	if errors.Is(err, sql.ErrNoRows) {
		return memstore.Entry{}, entryNotFound(id)
	}
	if err != nil {
		return memstore.Entry{}, fmt.Errorf("store: get memory entry: %w", err)
	}
	if err = d.markIfPrivate(ctx, member, a, e); err != nil {
		return memstore.Entry{}, err
	}
	return e, nil
}

// GetMemoryEntryByPath returns the active entry at the path, or for the
// page and the conversation the quarantined one when none there is active.
func (d *DB) GetMemoryEntryByPath(ctx context.Context, member domain.MemberID, kind memstore.Kind, slug string, a memstore.Audience) (memstore.Entry, error) {
	filter, err := lookupFilter(a)
	if err != nil {
		return memstore.Entry{}, err
	}
	e, err := getMemoryEntry(ctx, d.db, member,
		`m.kind = ? AND m.slug = ? AND m.state IN ('active','quarantined') AND `+filter+` ORDER BY m.state = 'quarantined' LIMIT 1`,
		string(kind), slug)
	if errors.Is(err, sql.ErrNoRows) {
		return memstore.Entry{}, entryNotFound(memstore.Path(kind, slug))
	}
	if err != nil {
		return memstore.Entry{}, fmt.Errorf("store: get memory entry: %w", err)
	}
	if err = d.markIfPrivate(ctx, member, a, e); err != nil {
		return memstore.Entry{}, err
	}
	return e, nil
}

// memoryLimitsTx refuses a write that would take the member past a limit.
// Only the member's own rows count.
func memoryLimitsTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, state memstore.State, addBytes int, replaced string) error {
	var all, active, quarantined, bytes int
	if err := tx.QueryRowContext(ctx, `SELECT count(*),
		COALESCE(sum(state = 'active' AND id <> ?2), 0),
		COALESCE(sum(state = 'quarantined' AND id <> ?2), 0),
		COALESCE(sum(CASE WHEN state = 'active' AND id <> ?2 THEN length(CAST(body AS BLOB)) END), 0)
		FROM assistant_memory WHERE member_id = ?1`, member, replaced).Scan(&all, &active, &quarantined, &bytes); err != nil {
		return fmt.Errorf("store: memory limits: %w", err)
	}
	switch {
	case replaced == "" && all >= memstore.MaxEntries:
		return &memstore.LimitError{Limit: memstore.LimitEntries, Count: all}
	case state == memstore.StateActive && replaced == "" && active >= memstore.MaxActiveEntries:
		return &memstore.LimitError{Limit: memstore.LimitActive, Count: active}
	case state == memstore.StateActive && bytes+addBytes > memstore.MaxActiveBytes:
		return &memstore.LimitError{Limit: memstore.LimitBytes, Count: bytes + addBytes}
	case state == memstore.StateQuarantined && replaced == "" && quarantined >= memstore.MaxQuarantined:
		return &memstore.LimitError{Limit: memstore.LimitQuarantined, Count: quarantined}
	}
	return nil
}

func (d *DB) PutMemoryEntry(ctx context.Context, member domain.MemberID, w memstore.Write) (memstore.Entry, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return memstore.Entry{}, fmt.Errorf("store: put memory entry: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	e, err := putMemoryEntryTx(ctx, tx, member, "", w, d.memory.team.Load())
	if err != nil {
		return memstore.Entry{}, err
	}
	if err = tx.Commit(); err != nil {
		return memstore.Entry{}, fmt.Errorf("store: put memory entry: %w", err)
	}
	return e, nil
}

// putMemoryEntryTx creates the entry at w's path, or writes a new version
// of the one there in the same state group. id names the new entry; ""
// makes a mem- id.
func putMemoryEntryTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, id string, w memstore.Write, team bool) (memstore.Entry, error) {
	if err := memstore.CheckWrite(w); err != nil {
		return memstore.Entry{}, err
	}
	touched, err := touchedPrivateTx(ctx, tx, member, w)
	if err != nil {
		return memstore.Entry{}, err
	}
	w.TouchedPrivate = touched
	state := w.State
	if state == "" {
		state = memstore.StateOnWrite(w.Trust)
	}
	share := w.Share
	if share == "" {
		share = memstore.ShareMine
		if w.Kind == memstore.KindPrivate {
			share = memstore.SharePrivate
		}
	}
	changedBy := w.ChangedBy
	if changedBy == "" {
		changedBy = w.WrittenBy
	}
	cur, err := getMemoryEntry(ctx, tx, member, `m.kind = ? AND m.slug = ? AND m.state = ?`, string(w.Kind), w.Slug, string(state))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if w.ExpectedVersion != 0 {
			return memstore.Entry{}, entryStale(memstore.Path(w.Kind, w.Slug))
		}
	case err != nil:
		return memstore.Entry{}, fmt.Errorf("store: put memory entry: %w", err)
	default:
		if w.ExpectedVersion != cur.Version {
			return memstore.Entry{}, entryStale(cur.ID)
		}
		if err = memoryLimitsTx(ctx, tx, member, state, len(w.Body), cur.ID); err != nil {
			return memstore.Entry{}, err
		}
		next := cur
		next.Body, next.Reason, next.ReasonBy = w.Body, w.Reason, w.ReasonBy
		next.WrittenBy, next.SourceKind, next.SourceRef, next.Trust = w.WrittenBy, w.SourceKind, w.SourceRef, w.Trust
		next.Confirmed = memstore.Confirmed(w.WrittenBy)
		next.TouchedPrivate = next.TouchedPrivate || w.TouchedPrivate
		next.WorkspaceID, next.UntilAt, next.UntilEvent = w.WorkspaceID, w.UntilAt, w.UntilEvent
		if (team || next.TouchedPrivate) && next.Share == memstore.ShareShareable {
			next.Share = memstore.ShareMine
		}
		return writeMemoryVersionTx(ctx, tx, cur, next, memstore.ChangeEdit, changedBy, w.Device)
	}
	if err = memoryLimitsTx(ctx, tx, member, state, len(w.Body), ""); err != nil {
		return memstore.Entry{}, err
	}
	if id == "" {
		if id, err = newID("mem"); err != nil {
			return memstore.Entry{}, err
		}
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	e := memstore.Entry{
		ID: id, Member: member, Kind: w.Kind, Slug: w.Slug, WorkspaceID: w.WorkspaceID, Share: share, State: state,
		WrittenBy: w.WrittenBy, SourceKind: w.SourceKind, SourceRef: w.SourceRef, PersonOnly: w.PersonOnly, Trust: w.Trust,
		Confirmed: memstore.Confirmed(w.WrittenBy), TouchedPrivate: w.TouchedPrivate, SaidAt: w.SaidAt,
		Reason: w.Reason, ReasonBy: w.ReasonBy, UntilAt: w.UntilAt, UntilEvent: w.UntilEvent,
		Version: 1, Body: w.Body, CreatedAt: now, UpdatedAt: now,
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO assistant_memory (id, member_id, kind, slug, workspace_id, share, state,
		written_by, source_kind, source_ref, person_only, trust, confirmed, touched_private, said_at, reason, reason_by,
		until_at, until_event, version, body, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?)`,
		e.ID, member, string(e.Kind), e.Slug, nullText(string(e.WorkspaceID)), string(e.Share), string(e.State),
		e.WrittenBy, e.SourceKind, e.SourceRef, e.PersonOnly, string(e.Trust), e.Confirmed, e.TouchedPrivate, nullMS(e.SaidAt),
		e.Reason, e.ReasonBy, nullMS(e.UntilAt), untilEventText(e.UntilEvent), e.Body, now.UnixMilli(), now.UnixMilli()); err != nil {
		return memstore.Entry{}, fmt.Errorf("store: put memory entry: %w", mapConstraint(err, ErrConflict))
	}
	if err = insertMemoryVersionTx(ctx, tx, e, memstore.ChangeCreate, changedBy, w.Device); err != nil {
		return memstore.Entry{}, err
	}
	return e, nil
}

// writeMemoryVersionTx stores next as old's next version with one version
// row. An erase_on_edit entry keeps only its current version.
func writeMemoryVersionTx(ctx context.Context, tx *sql.Tx, old, next memstore.Entry, change, changedBy, device string) (memstore.Entry, error) {
	next.Version = old.Version + 1
	next.UpdatedAt = time.Now().UTC().Truncate(time.Millisecond)
	res, err := tx.ExecContext(ctx, `UPDATE assistant_memory SET body = ?, reason = ?, reason_by = ?, written_by = ?,
		source_kind = ?, source_ref = ?, trust = ?, confirmed = ?, touched_private = ?, workspace_id = ?, until_at = ?,
		until_event = ?, share = ?, state = ?, kept_at = ?, superseded_by = ?, version = ?, updated_at = ?
		WHERE member_id = ? AND id = ? AND version = ?`,
		next.Body, next.Reason, next.ReasonBy, next.WrittenBy, next.SourceKind, next.SourceRef, string(next.Trust),
		next.Confirmed, next.TouchedPrivate, nullText(string(next.WorkspaceID)), nullMS(next.UntilAt),
		untilEventText(next.UntilEvent), string(next.Share), string(next.State), nullMS(next.KeptAt), next.SupersededBy,
		next.Version, next.UpdatedAt.UnixMilli(), old.Member, old.ID, old.Version)
	if err != nil {
		return memstore.Entry{}, fmt.Errorf("store: write memory version: %w", mapConstraint(err, ErrConflict))
	}
	if n, rerr := res.RowsAffected(); rerr != nil || n != 1 {
		if rerr != nil {
			return memstore.Entry{}, fmt.Errorf("store: write memory version: %w", rerr)
		}
		return memstore.Entry{}, entryStale(old.ID)
	}
	if next.EraseOnEdit {
		if _, err = tx.ExecContext(ctx, `DELETE FROM assistant_memory_versions WHERE entry_id = ?`, old.ID); err != nil {
			return memstore.Entry{}, fmt.Errorf("store: write memory version: %w", err)
		}
	}
	if err = insertMemoryVersionTx(ctx, tx, next, change, changedBy, device); err != nil {
		return memstore.Entry{}, err
	}
	return next, nil
}

func insertMemoryVersionTx(ctx context.Context, tx *sql.Tx, e memstore.Entry, change, changedBy, device string) error {
	selected := change == changeShareSelected
	if selected {
		change = memstore.ChangeShare
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO assistant_memory_versions (entry_id, version, change, body, reason,
		reason_by, state, share, written_by, source_kind, source_ref, trust, touched_private, workspace_id, until_at,
		until_event, changed_by, device, created_at, share_selected) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.Version, change, e.Body, e.Reason, e.ReasonBy, string(e.State), string(e.Share), e.WrittenBy,
		e.SourceKind, e.SourceRef, string(e.Trust), e.TouchedPrivate, nullText(string(e.WorkspaceID)), nullMS(e.UntilAt),
		untilEventText(e.UntilEvent), changedBy, device, e.UpdatedAt.UnixMilli(), selected); err != nil {
		return fmt.Errorf("store: write memory version: %w", err)
	}
	return nil
}

// changeMemoryEntry reads the member's entry id at expectVersion in one
// transaction, lets change make the next version, and stores it.
func (d *DB) changeMemoryEntry(ctx context.Context, member domain.MemberID, id string, expectVersion int,
	change func(tx *sql.Tx, cur memstore.Entry) (next memstore.Entry, kind string, err error), changedBy, device string,
) (old, cur memstore.Entry, err error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return old, cur, fmt.Errorf("store: change memory entry: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	old, err = getMemoryEntry(ctx, tx, member, `m.id = ?`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return old, cur, entryNotFound(id)
	}
	if err != nil {
		return old, cur, fmt.Errorf("store: change memory entry: %w", err)
	}
	if expectVersion >= 0 && old.Version != expectVersion {
		return old, cur, entryStale(id)
	}
	next, kind, err := change(tx, old)
	if err != nil {
		return old, cur, err
	}
	if kind == changeShareSelected && expectVersion < 1 {
		kind = memstore.ChangeShare
	}
	if d.memory.team.Load() && next.Share == memstore.ShareShareable && kind != changeShareSelected {
		next.Share = memstore.ShareMine
	}
	if cur, err = writeMemoryVersionTx(ctx, tx, old, next, kind, changedBy, device); err != nil {
		return old, cur, err
	}
	if kind == changeShareSelected {
		if d.memory.team.Load() {
			if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
				return old, cur, context.DeadlineExceeded
			}
		} else if until, ok := ctx.Value(teamShareDeadlineKey{}).(time.Time); ok && !time.Now().Before(until) {
			if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory_versions SET share_selected = 0
				WHERE entry_id = ? AND version = ?`, cur.ID, cur.Version); err != nil {
				return old, cur, fmt.Errorf("store: record personal share: %w", err)
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return old, cur, fmt.Errorf("store: change memory entry: %w", err)
	}
	return old, cur, nil
}

// EditMemoryEntry is the person's Edit on the Memory page: refused on a
// rule, a decision and a quarantined entry. A new body makes the entry the
// person's, so it keeps only a reason the person wrote.
func (d *DB) EditMemoryEntry(ctx context.Context, member domain.MemberID, id string, expectVersion int, ed memstore.Edit) (old, cur memstore.Entry, err error) {
	return d.changeMemoryEntry(ctx, member, id, expectVersion, func(_ *sql.Tx, e memstore.Entry) (memstore.Entry, string, error) {
		switch {
		case e.Kind == memstore.KindRule:
			return e, "", memstore.ErrEditRule
		case e.Kind == memstore.KindDecision:
			return e, "", memstore.ErrEditDecision
		case e.State == memstore.StateQuarantined:
			return e, "", memstore.ErrEditQuarantined
		}
		if ed.Body != nil {
			if n := len(*ed.Body); n == 0 || n > memstore.MaxBody {
				return e, "", &memstore.LimitError{Limit: memstore.LimitBody, Count: n}
			}
			e.Body = *ed.Body
			e.WrittenBy, e.Trust, e.Confirmed = memstore.ByPerson, memstore.LevelPerson, true
			e.SourceKind, e.SourceRef = memstore.SourceSettings, ""
			if e.ReasonBy != memstore.ByPerson {
				e.Reason, e.ReasonBy = "", ""
			}
		}
		if ed.Reason != nil {
			e.Reason, e.ReasonBy = *ed.Reason, ed.ReasonBy
			if e.Reason == "" {
				e.ReasonBy = ""
			}
		}
		switch {
		case ed.ClearUntil:
			e.UntilAt, e.UntilEvent = time.Time{}, nil
		case ed.UntilAt != nil:
			e.UntilAt, e.UntilEvent = *ed.UntilAt, nil
		case ed.UntilEvent != nil:
			e.UntilAt, e.UntilEvent = time.Time{}, ed.UntilEvent
		}
		if ed.WorkspaceID != nil {
			e.WorkspaceID = *ed.WorkspaceID
			if e.WorkspaceID == "" && e.Share == memstore.ShareShareable {
				e.Share = memstore.ShareMine
			}
		}
		return e, memstore.ChangeEdit, nil
	}, memstore.ByPerson, ed.Device)
}

func (d *DB) RetireMemoryEntry(ctx context.Context, member domain.MemberID, id string, r memstore.Retire) (memstore.Entry, error) {
	_, cur, err := d.changeMemoryEntry(ctx, member, id, r.ExpectedVersion, func(tx *sql.Tx, e memstore.Entry) (memstore.Entry, string, error) {
		if err := ruleOrDecision(e.Kind); err != nil {
			return e, "", err
		}
		if e.State == memstore.StateRetired {
			return e, "", entryStale(id)
		}
		e.State = memstore.StateRetired
		if e.Share == memstore.ShareShareable {
			e.Share = memstore.ShareMine
		}
		if r.Reason != "" {
			e.Reason, e.ReasonBy = r.Reason, r.By
			touched, err := touchedPrivateTx(ctx, tx, member, memstore.Write{FromConversation: r.FromConversation})
			if err != nil {
				return e, "", err
			}
			e.TouchedPrivate = e.TouchedPrivate || touched
		}
		return e, memstore.ChangeRetire, nil
	}, r.By, "")
	return cur, err
}

// ReviewMemoryEntry is Keep or remove on the Memory page: keep marks the
// active entry used now; retire retires it. Neither purges. Rules and
// decisions are never offered: a rule changes on the Rules page only.
func (d *DB) ReviewMemoryEntry(ctx context.Context, member domain.MemberID, id, action string, expectVersion int, device string) (memstore.Entry, error) {
	if err := notRuleOrDecision(ctx, d.db, member, id); err != nil {
		return memstore.Entry{}, err
	}
	switch action {
	case "keep":
		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			return memstore.Entry{}, fmt.Errorf("store: review memory entry: %w", err)
		}
		defer tx.Rollback() //nolint:errcheck // no-op after Commit
		e, err := getMemoryEntry(ctx, tx, member, `m.id = ?`, id)
		if errors.Is(err, sql.ErrNoRows) {
			return memstore.Entry{}, entryNotFound(id)
		}
		if err != nil {
			return memstore.Entry{}, fmt.Errorf("store: review memory entry: %w", err)
		}
		if e.Version != expectVersion || e.State != memstore.StateActive {
			return memstore.Entry{}, entryStale(id)
		}
		e.LastUsedAt = time.Now().UTC().Truncate(time.Millisecond)
		if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET last_used_at = ? WHERE member_id = ? AND id = ?`,
			e.LastUsedAt.UnixMilli(), member, id); err != nil {
			return memstore.Entry{}, fmt.Errorf("store: review memory entry: %w", err)
		}
		if err = tx.Commit(); err != nil {
			return memstore.Entry{}, fmt.Errorf("store: review memory entry: %w", err)
		}
		return e, nil
	case "retire":
		_, cur, err := d.changeMemoryEntry(ctx, member, id, expectVersion, func(_ *sql.Tx, e memstore.Entry) (memstore.Entry, string, error) {
			if e.State != memstore.StateActive {
				return e, "", entryStale(id)
			}
			e.State = memstore.StateRetired
			if e.Share == memstore.ShareShareable {
				e.Share = memstore.ShareMine
			}
			return e, memstore.ChangeRetire, nil
		}, memstore.ByPerson, device)
		return cur, err
	}
	return memstore.Entry{}, memstore.ErrReviewAction
}

// notRuleOrDecision refuses a generic entry change to the member's rule or
// decision id.
func notRuleOrDecision(ctx context.Context, q queryRower, member domain.MemberID, id string) error {
	var kind string
	err := q.QueryRowContext(ctx, `SELECT kind FROM assistant_memory WHERE member_id = ? AND id = ?`, member, id).Scan(&kind)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return entryNotFound(id)
	case err != nil:
		return fmt.Errorf("store: read memory entry kind: %w", err)
	}
	return ruleOrDecision(memstore.Kind(kind))
}

// ruleOrDecision refuses a generic entry change to a rule, which changes
// with its rule only, or to a decision, which the server writes.
func ruleOrDecision(k memstore.Kind) error {
	switch k {
	case memstore.KindRule:
		return memstore.ErrEditRule
	case memstore.KindDecision:
		return memstore.ErrEditDecision
	}
	return nil
}

// KeepQuarantined makes the person's quarantined entry active. An active
// entry at the same path is superseded by it.
func (d *DB) KeepQuarantined(ctx context.Context, member domain.MemberID, id string, expectVersion int, device string) (memstore.Entry, error) {
	_, cur, err := d.changeMemoryEntry(ctx, member, id, expectVersion, func(tx *sql.Tx, e memstore.Entry) (memstore.Entry, string, error) {
		if e.State != memstore.StateQuarantined {
			return e, "", memstore.ErrNotQuarantined
		}
		active, err := getMemoryEntry(ctx, tx, member, `m.kind = ? AND m.slug = ? AND m.state = 'active'`, string(e.Kind), e.Slug)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return e, "", fmt.Errorf("store: keep memory entry: %w", err)
		default:
			old := active
			active.State, active.SupersededBy = memstore.StateSuperseded, e.ID
			if active.Share == memstore.ShareShareable {
				active.Share = memstore.ShareMine
			}
			if _, err = writeMemoryVersionTx(ctx, tx, old, active, memstore.ChangeSupersede, memstore.ByPerson, device); err != nil {
				return e, "", err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET supersedes = ? WHERE member_id = ? AND id = ?`, old.ID, member, e.ID); err != nil {
				return e, "", fmt.Errorf("store: keep memory entry: %w", err)
			}
			e.Supersedes = old.ID
		}
		if err = memoryLimitsTx(ctx, tx, member, memstore.StateActive, len(e.Body), ""); err != nil {
			return e, "", err
		}
		e.State, e.KeptAt = memstore.StateActive, time.Now().UTC().Truncate(time.Millisecond)
		return e, memstore.ChangeKeep, nil
	}, memstore.ByPerson, device)
	return cur, err
}

func (d *DB) TouchMemoryEntries(ctx context.Context, member domain.MemberID, ids []string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	args := []any{at.UnixMilli(), member}
	for _, id := range ids {
		args = append(args, id)
	}
	if _, err := d.db.ExecContext(ctx, `UPDATE assistant_memory SET use_count = use_count + 1, last_used_at = ?
		WHERE member_id = ? AND id IN (`+placeholders(len(ids))+`)`, args...); err != nil {
		return fmt.Errorf("store: touch memory entries: %w", err)
	}
	return nil
}

func (d *DB) AssistantWritesSince(ctx context.Context, member domain.MemberID, since time.Time) ([]time.Time, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT v.created_at FROM assistant_memory_versions v
		JOIN assistant_memory m ON m.id = v.entry_id
		WHERE m.member_id = ? AND v.changed_by = 'assistant' AND v.created_at >= ?
		ORDER BY v.created_at`, member, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("store: assistant memory writes: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []time.Time
	for rows.Next() {
		var ms int64
		if err = rows.Scan(&ms); err != nil {
			return nil, fmt.Errorf("store: assistant memory writes: %w", err)
		}
		out = append(out, time.UnixMilli(ms).UTC())
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: assistant memory writes: %w", err)
	}
	return out, nil
}

// SetMemoryHistory opts the member into versions of entries from before
// memory: erase_on_edit is cleared on every entry and every rule keeps its
// history. It cannot be undone.
func (d *DB) SetMemoryHistory(ctx context.Context, member domain.MemberID) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: memory history: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if _, err = tx.ExecContext(ctx, `INSERT INTO assistant_settings (member_id, memory_history, updated_at) VALUES (?, 1, ?)
		ON CONFLICT (member_id) DO UPDATE SET memory_history = 1`, member, time.Now().UnixMilli()); err != nil {
		return fmt.Errorf("store: memory history: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET erase_on_edit = 0 WHERE member_id = ?`, member); err != nil {
		return fmt.Errorf("store: memory history: %w", err)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE member_rules SET keeps_history = 1 WHERE member_id = ? AND keeps_history = 0`, member); err != nil {
		return fmt.Errorf("store: memory history: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: memory history: %w", err)
	}
	return nil
}
