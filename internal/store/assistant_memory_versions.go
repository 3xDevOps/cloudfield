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

func (d *DB) MemoryVersions(ctx context.Context, member domain.MemberID, id string) ([]memstore.Version, error) {
	out, err := memoryVersions(ctx, d.db, member, id)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, entryNotFound(id)
	}
	return out, nil
}

// UndoMemoryWrite undoes the change that made version of the entry: a
// create is retired; any other change restores the version before it
// whole, with that version's own author, trust, source, scope, until,
// share and state. The person is recorded only as who changed it. Only
// the latest change, within memstore.UndoWindow, is undone; Undo never
// purges.
func (d *DB) UndoMemoryWrite(ctx context.Context, member domain.MemberID, id string, version int, device string) (memstore.Entry, error) {
	refused := func(e memstore.Entry) error {
		return &memoryError{err: &memstore.UndoError{Path: e.Path()}, is: ErrConflict}
	}
	old, cur, err := d.changeMemoryEntry(ctx, member, id, version, func(tx *sql.Tx, e memstore.Entry) (memstore.Entry, string, error) {
		if err := ruleOrDecision(e.Kind); err != nil {
			return e, "", err
		}
		var at int64
		if qerr := tx.QueryRowContext(ctx, `SELECT created_at FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`,
			id, version).Scan(&at); qerr != nil && !errors.Is(qerr, sql.ErrNoRows) {
			return e, "", fmt.Errorf("store: undo memory write: %w", qerr)
		}
		if at == 0 || time.Since(msTime(at)) > memstore.UndoWindow {
			return e, "", refused(e)
		}
		if version == 1 {
			if e.State == memstore.StateRetired {
				return e, "", entryStale(id)
			}
			e.State = memstore.StateRetired
			if e.Share == memstore.ShareShareable {
				e.Share = memstore.ShareMine
			}
			return e, memstore.ChangeRetire, nil
		}
		var (
			prev                       memstore.Version
			state, share, trust, ws, u string
			until                      int64
		)
		err := tx.QueryRowContext(ctx, `SELECT body, reason, reason_by, state, share, written_by, source_kind, source_ref,
			trust, touched_private, COALESCE(workspace_id, ''), COALESCE(until_at, 0), COALESCE(until_event, '')
			FROM assistant_memory_versions WHERE entry_id = ? AND version = ?`, id, version-1).Scan(
			&prev.Body, &prev.Reason, &prev.ReasonBy, &state, &share, &prev.WrittenBy, &prev.SourceKind, &prev.SourceRef,
			&trust, &prev.TouchedPrivate, &ws, &until, &u)
		if errors.Is(err, sql.ErrNoRows) {
			return e, "", entryStale(id)
		}
		if err != nil {
			return e, "", fmt.Errorf("store: undo memory write: %w", err)
		}
		shared := e.Share == memstore.ShareShareable
		e.Body, e.Reason, e.ReasonBy, e.WrittenBy = prev.Body, prev.Reason, prev.ReasonBy, prev.WrittenBy
		e.SourceKind, e.SourceRef, e.Trust = prev.SourceKind, prev.SourceRef, memstore.Level(trust)
		e.Confirmed = memstore.Confirmed(prev.WrittenBy)
		e.TouchedPrivate = e.TouchedPrivate || prev.TouchedPrivate
		e.State, e.Share, e.WorkspaceID = memstore.State(state), memstore.Share(share), domain.WorkspaceID(ws)
		e.UntilAt, e.UntilEvent = msTime(until), nil
		if u != "" {
			ev, perr := memstore.ParseUntilEvent(u)
			if perr != nil {
				return e, "", perr
			}
			e.UntilEvent = &ev
		}
		// Only the person's Share makes an entry shareable; Undo never does.
		if e.Share == memstore.ShareShareable && (e.TouchedPrivate || !shared) {
			e.Share = memstore.ShareMine
		}
		if e.State == memstore.StateSuperseded {
			e.State = memstore.StateRetired
		}
		return e, memstore.ChangeRestore, nil
	}, memstore.ByPerson, device)
	var stale *memstore.StaleError
	if errors.As(err, &stale) {
		return cur, refused(old)
	}
	return cur, err
}

// MemoryChangesSince is every version and purge of the member's entries
// strictly after t, oldest first. A version carries the entry as it left
// it: that version's author, body, state and scope.
func (d *DB) MemoryChangesSince(ctx context.Context, member domain.MemberID, t time.Time) ([]memstore.Change, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT m.id, m.kind, m.slug, v.version, v.change, v.body, v.state, v.written_by,
			v.trust, v.touched_private, COALESCE(v.workspace_id, ''), v.created_at
		FROM assistant_memory_versions v JOIN assistant_memory m ON m.id = v.entry_id
		WHERE m.member_id = ?1 AND v.created_at > ?2
		UNION ALL
		SELECT entry_id, kind, '', 0, why, '', '', '', '', 0, '', purged_at
		FROM assistant_memory_purges WHERE member_id = ?1 AND purged_at > ?2
		ORDER BY 12, 1, 4`, member, t.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("store: memory changes: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []memstore.Change
	for rows.Next() {
		var (
			c                      memstore.Change
			kind, state, trust, ws string
			at                     int64
		)
		e := &c.Entry
		if err = rows.Scan(&e.ID, &kind, &e.Slug, &e.Version, &c.Change, &e.Body, &state, &e.WrittenBy,
			&trust, &e.TouchedPrivate, &ws, &at); err != nil {
			return nil, fmt.Errorf("store: memory changes: %w", err)
		}
		e.Member, e.Kind, e.State, e.Trust, e.WorkspaceID = member, memstore.Kind(kind), memstore.State(state), memstore.Level(trust), domain.WorkspaceID(ws)
		c.At = msTime(at)
		e.UpdatedAt = c.At
		out = append(out, c)
	}
	return out, rows.Err()
}

// putRuleEntryTx writes the rules/ entry of rule ruleID in the caller's
// transaction: a new entry, or a new version of the one the rule has. A
// new rule that replaces another by Edit names the old rule's entry in
// supersedes, so its entry supersedes that one and Forget finds the chain.
func putRuleEntryTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleID, supersedes string, w memstore.Write) (memstore.Entry, error) {
	w.Kind = memstore.KindRule
	cur, err := getMemoryEntry(ctx, tx, member, `m.rule_id = ?`, ruleID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		w.ExpectedVersion = 0
		var e memstore.Entry
		if supersedes != "" {
			_, e, err = supersedeMemoryEntryTx(ctx, tx, member, supersedes, w)
		} else {
			e, err = putMemoryEntryTx(ctx, tx, member, "", w, false)
		}
		if err != nil {
			return e, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET rule_id = ? WHERE member_id = ? AND id = ?`, ruleID, member, e.ID); err != nil {
			return e, fmt.Errorf("store: put rule entry: %w", mapConstraint(err, ErrConflict))
		}
		e.RuleID = ruleID
		return e, nil
	case err != nil:
		return memstore.Entry{}, fmt.Errorf("store: put rule entry: %w", err)
	}
	touched, err := touchedPrivateTx(ctx, tx, member, w)
	if err != nil {
		return memstore.Entry{}, err
	}
	next := cur
	next.Body, next.Reason, next.ReasonBy, next.WorkspaceID = w.Body, w.Reason, w.ReasonBy, w.WorkspaceID
	next.UntilAt, next.UntilEvent, next.SourceKind, next.SourceRef = w.UntilAt, w.UntilEvent, w.SourceKind, w.SourceRef
	next.TouchedPrivate = cur.TouchedPrivate || touched
	changedBy := w.ChangedBy
	if changedBy == "" {
		changedBy = w.WrittenBy
	}
	return writeMemoryVersionTx(ctx, tx, cur, next, memstore.ChangeEdit, changedBy, w.Device)
}

// setRuleEntryStateTx follows a rule's state onto its entry: active,
// superseded, or retired for a rule that is off or retired.
func setRuleEntryStateTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, entryID string, state memstore.State) error {
	cur, err := getMemoryEntry(ctx, tx, member, `m.id = ? AND m.kind = 'rule'`, entryID)
	if errors.Is(err, sql.ErrNoRows) {
		return entryNotFound(entryID)
	}
	if err != nil {
		return fmt.Errorf("store: set rule entry state: %w", err)
	}
	// A passed end reads as retired; the stored state is what counts.
	var stored string
	if err = tx.QueryRowContext(ctx, `SELECT state FROM assistant_memory WHERE member_id = ? AND id = ?`, member, entryID).Scan(&stored); err != nil {
		return fmt.Errorf("store: set rule entry state: %w", err)
	}
	if memstore.State(stored) == state {
		return nil
	}
	change := map[memstore.State]string{
		memstore.StateActive: memstore.ChangeOn, memstore.StateRetired: memstore.ChangeOff, memstore.StateSuperseded: memstore.ChangeSupersede,
	}[state]
	if change == "" {
		return fmt.Errorf("store: set rule entry state: %s", state)
	}
	// A preference has one current entry: the entry an Undo brings back
	// takes the origin from its successor, which stays in the lineage by
	// its supersedes link.
	if state == memstore.StateActive && memstore.State(stored) == memstore.StateSuperseded && cur.PrefOrigin != "" {
		if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET pref_origin = '' WHERE member_id = ? AND pref_origin = ?
			AND id <> ? AND state <> 'superseded'`, member, cur.PrefOrigin, entryID); err != nil {
			return fmt.Errorf("store: set rule entry state: %w", err)
		}
	}
	next := cur
	next.State = state
	if state != memstore.StateActive && next.Share == memstore.ShareShareable {
		next.Share = memstore.ShareMine
	}
	_, err = writeMemoryVersionTx(ctx, tx, cur, next, change, memstore.ByPerson, "")
	return err
}

// SupersedeMemoryEntry replaces the member's entry oldID with a new active
// entry written from w, linking the two both ways. Only server paths call
// it; a preference-origin lineage carries its origin to the new entry.
func (d *DB) SupersedeMemoryEntry(ctx context.Context, member domain.MemberID, oldID string, w memstore.Write) (old, cur memstore.Entry, err error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return old, cur, fmt.Errorf("store: supersede memory entry: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	if old, cur, err = supersedeMemoryEntryTx(ctx, tx, member, oldID, w); err != nil {
		return old, cur, err
	}
	if err = tx.Commit(); err != nil {
		return old, cur, fmt.Errorf("store: supersede memory entry: %w", err)
	}
	return old, cur, nil
}

func supersedeMemoryEntryTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, oldID string, w memstore.Write) (old, cur memstore.Entry, err error) {
	old, err = getMemoryEntry(ctx, tx, member, `m.id = ?`, oldID)
	if errors.Is(err, sql.ErrNoRows) {
		return old, cur, entryNotFound(oldID)
	}
	if err != nil {
		return old, cur, fmt.Errorf("store: supersede memory entry: %w", err)
	}
	if old.State != memstore.StateActive {
		return old, cur, entryStale(oldID)
	}
	succ, err := newID("mem")
	if err != nil {
		return old, cur, err
	}
	next := old
	next.State, next.SupersededBy = memstore.StateSuperseded, succ
	if next.Share == memstore.ShareShareable {
		next.Share = memstore.ShareMine
	}
	changedBy := w.ChangedBy
	if changedBy == "" {
		changedBy = w.WrittenBy
	}
	if old, err = writeMemoryVersionTx(ctx, tx, old, next, memstore.ChangeSupersede, changedBy, w.Device); err != nil {
		return old, cur, err
	}
	w.ExpectedVersion, w.State = 0, memstore.StateActive
	if cur, err = putMemoryEntryTx(ctx, tx, member, succ, w, false); err != nil {
		return old, cur, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE assistant_memory SET supersedes = ?, pref_origin = ?, erase_on_edit = ? WHERE member_id = ? AND id = ?`,
		oldID, old.PrefOrigin, old.EraseOnEdit, member, succ); err != nil {
		return old, cur, fmt.Errorf("store: supersede memory entry: %w", err)
	}
	cur.Supersedes, cur.PrefOrigin, cur.EraseOnEdit = oldID, old.PrefOrigin, old.EraseOnEdit
	return old, cur, nil
}

const memoryVersionColumns = `v.entry_id, v.version, v.change, v.body, v.reason, v.reason_by, v.state,
	v.share, v.written_by, v.source_kind, v.source_ref, v.trust, v.touched_private, COALESCE(v.workspace_id, ''),
	COALESCE(v.until_at, 0), COALESCE(v.until_event, ''), v.changed_by, v.device, v.created_at`

// memoryVersions are the stored versions of the member's entries ids,
// newest first.
func memoryVersions(ctx context.Context, q queryer, member domain.MemberID, ids ...string) ([]memstore.Version, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := []any{member}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := q.QueryContext(ctx, `SELECT `+memoryVersionColumns+`
		FROM assistant_memory_versions v JOIN assistant_memory m ON m.id = v.entry_id
		WHERE m.member_id = ? AND m.id IN (`+placeholders(len(ids))+`) ORDER BY v.entry_id, v.version DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: memory versions: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []memstore.Version
	for rows.Next() {
		var (
			v                          memstore.Version
			state, share, trust, ws, u string
			until, created             int64
		)
		if err = rows.Scan(&v.EntryID, &v.Version, &v.Change, &v.Body, &v.Reason, &v.ReasonBy, &state, &share,
			&v.WrittenBy, &v.SourceKind, &v.SourceRef, &trust, &v.TouchedPrivate, &ws, &until, &u, &v.ChangedBy,
			&v.Device, &created); err != nil {
			return nil, fmt.Errorf("store: memory versions: %w", err)
		}
		v.State, v.Share, v.Trust, v.WorkspaceID = memstore.State(state), memstore.Share(share), memstore.Level(trust), domain.WorkspaceID(ws)
		v.UntilAt, v.CreatedAt = msTime(until), msTime(created)
		if u != "" {
			ev, perr := memstore.ParseUntilEvent(u)
			if perr != nil {
				return nil, perr
			}
			v.UntilEvent = &ev
		}
		out = append(out, v)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: memory versions: %w", err)
	}
	return out, nil
}
