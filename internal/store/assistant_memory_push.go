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

// MemoryExportEntries are the member's active entries, with private/ only
// when private is set.
func (d *DB) MemoryExportEntries(ctx context.Context, member domain.MemberID, private bool) ([]memstore.Entry, error) {
	filter, err := audienceFilter(memstore.AudienceExport(private))
	if err != nil {
		return nil, err
	}
	rows, err := d.db.QueryContext(ctx, `SELECT `+memoryColumns+` FROM assistant_memory m
		WHERE m.member_id = ? AND m.state = 'active' AND `+filter+` ORDER BY m.kind, m.slug`, member)
	if err != nil {
		return nil, fmt.Errorf("store: export memory: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []memstore.Entry
	for rows.Next() {
		e, serr := scanMemoryEntry(rows)
		if serr != nil {
			return nil, fmt.Errorf("store: export memory: %w", serr)
		}
		if e.State == memstore.StateActive {
			out = append(out, e)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("store: export memory: %w", err)
	}
	enforced, err := enforcedRules(ctx, d.db, member)
	if err != nil {
		return nil, err
	}
	for i := range out {
		if enforced[out[i].RuleID] {
			out[i].Effect = "enforced"
		}
	}
	return out, nil
}

// enforcedRules are the ids of the member's enforced rules.
func enforcedRules(ctx context.Context, q queryer, member domain.MemberID) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM member_rules WHERE member_id = ? AND enforcement = 'enforced'`, member)
	if err != nil {
		return nil, fmt.Errorf("store: enforced rules: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: enforced rules: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// untilHappenedTx is whether the until event ev has happened; with a
// member, only on a session that member reaches in every workspace, so any
// other reads as one that does not exist.
func untilHappenedTx(ctx context.Context, tx *sql.Tx, ev string, member domain.MemberID) (bool, error) {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT ? AS until_event) m, (SELECT ? AS member_id) e
		JOIN visible_runs r ON r.id = substr(m.until_event, instr(m.until_event, ':') + 1) WHERE (`+untilHappened+`)
		AND (e.member_id = '' OR `+reaches("r.workspace_id")+` AND NOT EXISTS (SELECT 1 FROM run_repos rr WHERE rr.run_id = r.id AND NOT `+reaches("rr.workspace_id")+`))`,
		ev, member).Scan(&n); err != nil {
		return false, fmt.Errorf("store: push memory: %w", err)
	}
	return n > 0, nil
}

// PushMemoryFolder plans the member's pushed files in one transaction and,
// unless p.DryRun, writes them when p.Plan is that plan and no file is
// refused: every edit as a new version by the person, every new file
// quarantined. It writes all or nothing.
func (d *DB) PushMemoryFolder(ctx context.Context, member domain.MemberID, files []memstore.File, p memstore.Push) (memstore.PushPlan, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return memstore.PushPlan{}, fmt.Errorf("store: push memory: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	st, err := pushStateTx(ctx, tx, member, files)
	if err != nil {
		return memstore.PushPlan{}, err
	}
	steps, hash := memstore.PlanPush(files, st)
	out := memstore.PushPlan{Hash: hash, Items: make([]memstore.PushItem, 0, len(steps))}
	refused := false
	for _, s := range steps {
		out.Items = append(out.Items, s.PushItem)
		refused = refused || s.Outcome == memstore.PushRefused
	}
	if p.DryRun {
		return out, nil
	}
	if p.Plan != hash {
		return memstore.PushPlan{}, memstore.ErrStalePlan
	}
	if refused {
		return out, nil
	}
	for _, s := range steps {
		switch s.Outcome {
		case memstore.PushEdit:
			_, err = writeMemoryVersionTx(ctx, tx, s.Base, s.Next, memstore.ChangeEdit, memstore.ByPerson, p.Device)
		case memstore.PushNew:
			w := s.New
			w.Device = p.Device
			_, err = putMemoryEntryTx(ctx, tx, member, "", w)
		}
		if err != nil {
			return memstore.PushPlan{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return memstore.PushPlan{}, fmt.Errorf("store: push memory: %w", err)
	}
	out.Written = true
	return out, nil
}

// pushStateTx reads what a plan needs, keyed by the member first: the
// entries, versions and purges the files' ids name, the quarantined
// paths and the counts against the limits.
func pushStateTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, files []memstore.File) (memstore.PushState, error) {
	st := memstore.PushState{Member: member, Entries: map[string]memstore.Entry{}, Versions: map[string][]memstore.Version{},
		Purged: map[string]memstore.PurgedEntry{}, Apart: map[string]bool{}, Now: time.Now(), Happened: map[string]bool{}}
	ids := memstore.PushIDs(files)
	if len(ids) > 0 {
		args := []any{member}
		for _, id := range ids {
			args = append(args, id)
		}
		in := placeholders(len(ids))
		rows, err := tx.QueryContext(ctx, `SELECT `+memoryColumns+` FROM assistant_memory m WHERE m.member_id = ? AND m.id IN (`+in+`)`, args...)
		if err != nil {
			return st, fmt.Errorf("store: push memory: %w", err)
		}
		for rows.Next() {
			e, serr := scanMemoryEntry(rows)
			if serr != nil {
				rows.Close() //nolint:errcheck,gosec // the scan error is returned
				return st, fmt.Errorf("store: push memory: %w", serr)
			}
			st.Entries[e.ID] = e
		}
		if err = errors.Join(rows.Err(), rows.Close()); err != nil {
			return st, fmt.Errorf("store: push memory: %w", err)
		}
		enforced, err := enforcedRules(ctx, tx, member)
		if err != nil {
			return st, err
		}
		for id, e := range st.Entries {
			if enforced[e.RuleID] {
				e.Effect = "enforced"
			}
			if e.UntilEvent != nil && e.State == memstore.StateActive {
				happened, herr := untilHappenedTx(ctx, tx, e.UntilEvent.String(), "")
				if herr != nil {
					return st, herr
				}
				if happened {
					e.State = memstore.StateRetired
				}
			}
			st.Entries[id] = e
		}
		versions, err := memoryVersions(ctx, tx, member, ids...)
		if err != nil {
			return st, err
		}
		for _, v := range versions {
			st.Versions[v.EntryID] = append(st.Versions[v.EntryID], v)
		}
		purges, err := tx.QueryContext(ctx, `SELECT entry_id, why, purged_at FROM assistant_memory_purges
			WHERE member_id = ? AND entry_id IN (`+in+`)`, args...)
		if err != nil {
			return st, fmt.Errorf("store: push memory: %w", err)
		}
		for purges.Next() {
			var (
				id, why string
				at      int64
			)
			if err = purges.Scan(&id, &why, &at); err != nil {
				purges.Close() //nolint:errcheck,gosec // the scan error is returned
				return st, fmt.Errorf("store: push memory: %w", err)
			}
			st.Purged[id] = memstore.PurgedEntry{EntryID: id, Member: member, Why: why, At: msTime(at)}
		}
		if err = errors.Join(purges.Err(), purges.Close()); err != nil {
			return st, fmt.Errorf("store: push memory: %w", err)
		}
	}
	for _, ev := range memstore.PushEvents(files) {
		if _, seen := st.Happened[ev]; !seen {
			happened, err := untilHappenedTx(ctx, tx, ev, member)
			if err != nil {
				return st, err
			}
			st.Happened[ev] = happened
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT kind, slug FROM assistant_memory WHERE member_id = ? AND state = 'quarantined'`, member)
	if err != nil {
		return st, fmt.Errorf("store: push memory: %w", err)
	}
	for rows.Next() {
		var kind, slug string
		if err = rows.Scan(&kind, &slug); err != nil {
			rows.Close() //nolint:errcheck,gosec // the scan error is returned
			return st, fmt.Errorf("store: push memory: %w", err)
		}
		st.Apart[memstore.Path(memstore.Kind(kind), slug)] = true
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return st, fmt.Errorf("store: push memory: %w", err)
	}
	if err = tx.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(state = 'quarantined'), 0),
		COALESCE(sum(CASE WHEN state = 'active' THEN length(CAST(body AS BLOB)) END), 0)
		FROM assistant_memory WHERE member_id = ?`, member).Scan(&st.Counts.All, &st.Counts.Quarantined, &st.Counts.ActiveBytes); err != nil {
		return st, fmt.Errorf("store: push memory: %w", err)
	}
	return st, nil
}
