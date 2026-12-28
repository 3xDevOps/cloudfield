package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memstore"
)

// memoryLineageTx returns every entry of member reachable from id through
// supersedes and superseded_by in either direction, and every entry with
// the same preference origin, id first.
func memoryLineageTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, id string) ([]memstore.Entry, error) {
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE lineage(id) AS (
			SELECT ?2
			UNION
			SELECT m.id FROM assistant_memory m, lineage l, assistant_memory c
			WHERE c.id = l.id AND c.member_id = ?1 AND m.member_id = ?1
			  AND (m.id = c.supersedes OR m.id = c.superseded_by OR m.supersedes = c.id OR m.superseded_by = c.id
			       OR (c.pref_origin <> '' AND m.pref_origin = c.pref_origin))
		)
		SELECT `+memoryColumns+` FROM assistant_memory m JOIN lineage l ON l.id = m.id
		WHERE m.member_id = ?1 ORDER BY m.id = ?2 DESC, m.created_at, m.id`, member, id)
	if err != nil {
		return nil, fmt.Errorf("store: memory lineage: %w", err)
	}
	defer rows.Close() //nolint:errcheck // read-only iteration
	var out []memstore.Entry
	for rows.Next() {
		e, err := scanMemoryEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("store: memory lineage: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MemoryPurgeHook runs in a purge's transaction with every purged entry.
// Its error aborts the purge.
type MemoryPurgeHook func(ctx context.Context, tx *sql.Tx, member domain.MemberID, purged []memstore.PurgedEntry) error

// RegisterMemoryPurgeHook adds a hook every purge runs; register them
// before the server serves.
func (d *DB) RegisterMemoryPurgeHook(h MemoryPurgeHook) {
	d.memory.purgeHooks = append(d.memory.purgeHooks, h)
}

// MemoryHoldCheck says, in a Forget preview's transaction, whether a Forget
// of the rules ruleIDs keeps a restriction as a hold.
type MemoryHoldCheck func(ctx context.Context, tx *sql.Tx, member domain.MemberID, ruleIDs []string) (bool, error)

// RegisterMemoryHoldCheck adds a check every Forget preview of a rule asks;
// register them before the server serves.
func (d *DB) RegisterMemoryHoldCheck(c MemoryHoldCheck) {
	d.memory.holdChecks = append(d.memory.holdChecks, c)
}

// purgeMemoryLineageTx deletes the lineage of entry id with its versions
// and search rows, records one purge row per entry with no text, and runs
// the purge hooks.
func (d *DB) purgeMemoryLineageTx(ctx context.Context, tx *sql.Tx, member domain.MemberID, id, why, device string) ([]memstore.PurgedEntry, error) {
	lineage, err := memoryLineageTx(ctx, tx, member, id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	purged := make([]memstore.PurgedEntry, 0, len(lineage))
	for _, e := range lineage {
		var versions int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM assistant_memory_versions WHERE entry_id = ?`, e.ID).Scan(&versions); err != nil {
			return nil, fmt.Errorf("store: purge memory: %w", err)
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM assistant_memory WHERE member_id = ? AND id = ?`, member, e.ID); err != nil {
			return nil, fmt.Errorf("store: purge memory: %w", err)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO assistant_memory_purges (entry_id, member_id, kind, rule_id, why, versions, device, purged_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (entry_id) DO UPDATE SET why = excluded.why, purged_at = excluded.purged_at`,
			e.ID, member, string(e.Kind), e.RuleID, why, versions, device, now.UnixMilli()); err != nil {
			return nil, fmt.Errorf("store: purge memory: %w", err)
		}
		purged = append(purged, memstore.PurgedEntry{EntryID: e.ID, Member: member, Kind: e.Kind, RuleID: e.RuleID, Why: why, Versions: versions, Device: device, At: now})
	}
	for _, h := range d.memory.purgeHooks {
		if err = h(ctx, tx, member, purged); err != nil {
			return nil, err
		}
	}
	return purged, nil
}

// ForgetMemoryEntry purges the member's entry and its whole lineage for
// good, with the preference of every entry in the lineage. It also closes
// and clears every rule request of the member still waiting for Save rule
// and every saved one naming a rule of the lineage, and returns those
// requests. commit runs with the purged entries before the transaction
// commits, to write their tombstones; its error forgets nothing.
func (d *DB) ForgetMemoryEntry(ctx context.Context, member domain.MemberID, id string, expectVersion int, why, device string, commit func([]memstore.PurgedEntry) error) ([]memstore.PurgedEntry, []PresentRequest, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("store: forget memory: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	e, err := getMemoryEntry(ctx, tx, member, `m.id = ?`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, entryNotFound(id)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("store: forget memory: %w", err)
	}
	if e.Version != expectVersion {
		return nil, nil, entryStale(id)
	}
	if why == memstore.PurgeDrop && e.State != memstore.StateQuarantined {
		return nil, nil, memstore.ErrNotQuarantined
	}
	lineage, err := memoryLineageTx(ctx, tx, member, id)
	if err != nil {
		return nil, nil, err
	}
	var ruleIDs []string
	for _, l := range lineage {
		ids, rerr := ruleIDsOfEntryTx(ctx, tx, member, l.ID)
		if rerr != nil {
			return nil, nil, rerr
		}
		ruleIDs = append(ruleIDs, ids...)
	}
	closed, err := closeForgottenRuleRequestsTx(ctx, tx, member, ruleIDs, time.Now())
	if err != nil {
		return nil, nil, err
	}
	purged, err := d.purgeMemoryLineageTx(ctx, tx, member, id, why, device)
	if err != nil {
		return nil, nil, err
	}
	// A preference's entry has the preference's id, so the purged ids
	// commit records as erased name every preference deleted here.
	for _, l := range lineage {
		if l.PrefOrigin == "" {
			continue
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM member_preferences WHERE member_id = ? AND id = ?`, member, l.PrefOrigin); err != nil {
			return nil, nil, fmt.Errorf("store: forget memory: %w", err)
		}
	}
	if err = commit(purged); err != nil {
		return nil, nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, nil, fmt.Errorf("store: forget memory: %w", err)
	}
	return purged, closed, nil
}

// replayMemoryTombstonesTx purges again each entry a tombstone names, and
// deletes erase_on_edit entries last updated no later than their replaced
// time, whatever the switch.
func (d *DB) replayMemoryTombstonesTx(ctx context.Context, tx *sql.Tx, deleted []string, replaced map[string]time.Time) (int64, error) {
	var removed int64
	purge := func(id string) error {
		var member domain.MemberID
		err := tx.QueryRowContext(ctx, `SELECT member_id FROM assistant_memory WHERE id = ?`, id).Scan(&member)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		purged, err := d.purgeMemoryLineageTx(ctx, tx, member, id, memstore.PurgeReplay, "")
		removed += int64(len(purged))
		return err
	}
	for _, id := range deleted {
		if err := purge(id); err != nil {
			return 0, fmt.Errorf("store: replay memory tombstones: %w", err)
		}
	}
	for id, at := range replaced {
		res, err := tx.ExecContext(ctx, `DELETE FROM assistant_memory WHERE id = ? AND erase_on_edit = 1 AND updated_at <= ?`, id, at.UnixMilli())
		if err != nil {
			return 0, fmt.Errorf("store: replay memory tombstones: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("store: replay memory tombstones: %w", err)
		}
		removed += n
	}
	return removed, nil
}

// MemoryForgetPreview counts what a Forget of the member's entry removes,
// and changes nothing.
func (d *DB) MemoryForgetPreview(ctx context.Context, member domain.MemberID, id string, expectVersion int) (memstore.ForgetPreview, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return memstore.ForgetPreview{}, fmt.Errorf("store: forget preview: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only
	lineage, err := memoryLineageTx(ctx, tx, member, id)
	if err != nil {
		return memstore.ForgetPreview{}, err
	}
	if len(lineage) == 0 {
		return memstore.ForgetPreview{}, entryNotFound(id)
	}
	if lineage[0].Version != expectVersion {
		return memstore.ForgetPreview{}, entryStale(id)
	}
	p := memstore.ForgetPreview{Entries: len(lineage), SearchRows: len(lineage), Effect: lineage[0].Effect}
	var rules []string
	for _, e := range lineage {
		if e.RuleID != "" {
			rules = append(rules, e.RuleID)
		}
		var n int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM assistant_memory_versions WHERE entry_id = ?`, e.ID).Scan(&n); err != nil {
			return memstore.ForgetPreview{}, fmt.Errorf("store: forget preview: %w", err)
		}
		p.Versions += n
		if e.Kind == memstore.KindRule && e.ID != id {
			p.EarlierWordings++
		}
		p.Shareable = p.Shareable || e.Share == memstore.ShareShareable
	}
	for _, check := range d.memory.holdChecks {
		if len(rules) == 0 || p.KeepsRestriction {
			break
		}
		if p.KeepsRestriction, err = check(ctx, tx, member, rules); err != nil {
			return memstore.ForgetPreview{}, fmt.Errorf("store: forget preview: %w", err)
		}
	}
	return p, nil
}

// untilHappened is whether m.until_event names the run r and r has
// ended, or merged.
const untilHappened = `(m.until_event = 'session_ended:' || r.id AND r.status IN ('completed', 'merged', 'abandoned', 'failed', 'interrupted'))
	OR (m.until_event = 'session_merged:' || r.id AND r.status = 'merged')`

// ExpireMemory retires every active entry whose until date has passed or
// whose until event has happened: its session ended, or merged. A rule's
// entry lapses with its rule, through lapseDue, in the same transaction.
func (d *DB) ExpireMemory(ctx context.Context, now time.Time) (int, error) {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: expire memory: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit
	rows, err := tx.QueryContext(ctx, `SELECT `+memoryColumns+` FROM assistant_memory m
		WHERE m.state = 'active' AND (m.until_at <= ?1 OR EXISTS (SELECT 1 FROM visible_runs r WHERE `+untilHappened+`))`, now.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("store: expire memory: %w", err)
	}
	var due []memstore.Entry
	for rows.Next() {
		e, serr := scanMemoryEntry(rows)
		if serr != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("store: expire memory: %w", serr)
		}
		e.State = memstore.StateActive
		due = append(due, e)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, fmt.Errorf("store: expire memory: %w", err)
	}
	lapsed := map[domain.MemberID]bool{}
	for _, e := range due {
		if e.RuleID == "" || lapsed[e.Member] {
			continue
		}
		lapsed[e.Member] = true
		if err = d.lapseDue(ctx, tx, e.Member, now); err != nil {
			return 0, fmt.Errorf("store: expire memory: %w", err)
		}
	}
	for _, e := range due {
		if e.RuleID != "" {
			continue
		}
		next := e
		next.State = memstore.StateRetired
		if next.Share == memstore.ShareShareable {
			next.Share = memstore.ShareMine
		}
		if _, err = writeMemoryVersionTx(ctx, tx, e, next, memstore.ChangeExpire, memstore.ByServer, ""); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: expire memory: %w", err)
	}
	return len(due), nil
}

// PruneMemoryVersions deletes version rows older than the retention, other
// than each entry's current version. It writes no tombstone: retention is
// not a forget.
func (d *DB) PruneMemoryVersions(ctx context.Context, now time.Time) (int64, error) {
	res, err := d.db.ExecContext(ctx, `DELETE FROM assistant_memory_versions
		WHERE created_at < ? AND version < (SELECT m.version FROM assistant_memory m WHERE m.id = entry_id)`,
		now.AddDate(0, 0, -memstore.VersionRetentionDays).UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("store: prune memory versions: %w", err)
	}
	return res.RowsAffected()
}
