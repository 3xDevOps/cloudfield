package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// KnowledgeDeliveryEvent is what gave a session a pack: its launch, a
// re-open (restore, wake, mode switch, account move) or an update while it
// runs.
type KnowledgeDeliveryEvent string

const (
	KnowledgeLaunch KnowledgeDeliveryEvent = "launch"
	KnowledgeOpen   KnowledgeDeliveryEvent = "open"
	KnowledgeUpdate KnowledgeDeliveryEvent = "update"
)

// KnowledgeFileState is where a delivery's pack stands in the session's
// context.md.
type KnowledgeFileState string

const (
	KnowledgeFilePending KnowledgeFileState = "pending"
	KnowledgeFileWritten KnowledgeFileState = "written"
	KnowledgeFileFailed  KnowledgeFileState = "failed"
	// KnowledgeFileSuperseded is a pack a newer delivery replaced before
	// it was written; it is never written.
	KnowledgeFileSuperseded KnowledgeFileState = "superseded"
)

// KnowledgeNoticeState is where the mail telling a session its context
// version changed stands. A retired notice was owed until a newer
// delivery took it over or made it moot.
type KnowledgeNoticeState string

const (
	KnowledgeNoticeNone    KnowledgeNoticeState = "none"
	KnowledgeNoticeOwed    KnowledgeNoticeState = "owed"
	KnowledgeNoticeSent    KnowledgeNoticeState = "sent"
	KnowledgeNoticeRetired KnowledgeNoticeState = "retired"
)

// KnowledgePackLine is one item version, or one session, a pack shows:
// its block (authority or reference), how it is shown (full, indexed,
// title, withdrawn or omitted) and why the session gets it.
type KnowledgePackLine struct {
	ItemID  string
	Version int
	RunID   domain.RunID
	Block   string
	Shown   string
	Why     string
}

// KnowledgePack is a pack resolved for session RunID after its delivery
// After (0 for none), rendered at Seq. Lines are in the order the pack
// shows them, the whole overflow index included.
type KnowledgePack struct {
	RunID   domain.RunID
	After   int64
	Seq     int
	Hash    string
	Event   KnowledgeDeliveryEvent
	Channel string
	Body    string
	Lines   []KnowledgePackLine
}

// KnowledgeDelivery is one pack given to a session. NoticeKey is the
// idempotency key of the notice for its seq, the same for every delivery
// that owes it. Body and Lines are read only by GetKnowledgeDelivery;
// Purged is a pack a purge deleted, whose lines stay.
type KnowledgeDelivery struct {
	ID          int64
	RunID       domain.RunID
	Seq         int
	Hash        string
	Event       KnowledgeDeliveryEvent
	Channel     string
	File        KnowledgeFileState
	FileError   string
	Notice      KnowledgeNoticeState
	NoticeKey   string
	NoticeError string
	CreatedAt   time.Time
	WrittenAt   *time.Time
	NoticedAt   *time.Time
	Body        string
	Purged      bool
	Lines       []KnowledgePackLine
}

const knowledgeDeliveryCols = `id, run_id, seq, hash, event, channel, file_state, file_error, notice_state, notice_key, notice_error,
	created_at, written_at, noticed_at`

// knowledgeDeliveryPending is the WHERE of migration v138's partial
// index, which SQLite uses only for a query that repeats it.
const knowledgeDeliveryPending = `(file_state IN ('pending', 'failed') OR notice_state = 'owed')`

func scanKnowledgeDelivery(row interface{ Scan(...any) error }) (*KnowledgeDelivery, error) {
	var (
		d                KnowledgeDelivery
		created          int64
		written, noticed *int64
	)
	if err := row.Scan(&d.ID, &d.RunID, &d.Seq, &d.Hash, &d.Event, &d.Channel, &d.File, &d.FileError, &d.Notice, &d.NoticeKey,
		&d.NoticeError, &created, &written, &noticed); err != nil {
		return nil, err
	}
	d.CreatedAt, d.WrittenAt, d.NoticedAt = decodeTime(created), decodeTimePtr(written), decodeTimePtr(noticed)
	return &d, nil
}

func latestKnowledgeDelivery(ctx context.Context, q memoryQuerier, run domain.RunID) (*KnowledgeDelivery, error) {
	d, err := scanKnowledgeDelivery(q.QueryRowContext(ctx, `SELECT `+knowledgeDeliveryCols+` FROM knowledge_deliveries
		WHERE run_id = ? ORDER BY id DESC LIMIT 1`, run))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: read the latest context delivery of session %s: %w", run, err)
	}
	return d, nil
}

// LatestKnowledgeDelivery returns session run's newest delivery, nil when
// it has none.
func (d *DB) LatestKnowledgeDelivery(ctx context.Context, run domain.RunID) (*KnowledgeDelivery, error) {
	return latestKnowledgeDelivery(ctx, d.db, run)
}

// NextKnowledgeSeq is the seq of a pack with hash after latest: 1 for a
// session's first, one more than latest's when the hash changed.
func NextKnowledgeSeq(latest *KnowledgeDelivery, hash string) int {
	switch {
	case latest == nil:
		return 1
	case latest.Hash != hash:
		return latest.Seq + 1
	}
	return latest.Seq
}

// RecordKnowledgePack stores p as its session's newest delivery and
// returns it. Recording again the newest pack, as an update or by the same
// event, returns that delivery and adds nothing. It refuses with
// ErrConflict a pack resolved after a delivery that is no longer the
// newest, or one naming an item version or session no longer stored, so a
// pack from before a newer one or a purge is resolved again. An update
// whose hash changed owes a notice under a new key, and one at the same
// seq takes over the notice still owed; a launch or open carries its pack
// on its route and owes none. The delivery it replaces is never written
// or noticed after.
func (d *DB) RecordKnowledgePack(ctx context.Context, p *KnowledgePack) (*KnowledgeDelivery, error) {
	if p == nil || p.RunID == "" || p.Hash == "" || p.Channel == "" {
		return nil, errors.New("store: record context pack: session, hash and channel are required")
	}
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: record context pack for session %s: begin: %w", p.RunID, err)
	}
	defer func() { _ = tx.Rollback() }()
	latest, err := latestKnowledgeDelivery(ctx, tx, p.RunID)
	if err != nil {
		return nil, err
	}
	if latest != nil && latest.Hash == p.Hash && (p.Event == KnowledgeUpdate || p.Event == latest.Event) {
		var body string
		err = tx.QueryRowContext(ctx, `SELECT body FROM knowledge_packs WHERE delivery_id = ?`, latest.ID).Scan(&body)
		if err == nil && body == p.Body {
			return latest, tx.Commit()
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: record context pack for session %s: %w", p.RunID, err)
		}
	}
	var after int64
	if latest != nil {
		after = latest.ID
	}
	if p.After != after {
		return nil, fmt.Errorf("%w: session %s has context delivery %d, newer than %d; resolve its pack again", ErrConflict, p.RunID, after, p.After)
	}
	if want := NextKnowledgeSeq(latest, p.Hash); p.Seq != want {
		return nil, fmt.Errorf("store: record context pack for session %s: rendered at seq %d; want seq %d", p.RunID, p.Seq, want)
	}
	notice, key := KnowledgeNoticeNone, ""
	if p.Event == KnowledgeUpdate {
		switch {
		case latest == nil || latest.Hash != p.Hash:
			if key, err = newID("kn-notice"); err != nil {
				return nil, err
			}
			notice = KnowledgeNoticeOwed
		case latest.Notice == KnowledgeNoticeOwed:
			notice, key = KnowledgeNoticeOwed, latest.NoticeKey
		}
	}
	if latest != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE knowledge_deliveries SET
				file_state = CASE WHEN file_state IN ('pending', 'failed') THEN 'superseded' ELSE file_state END,
				notice_state = CASE notice_state WHEN 'owed' THEN 'retired' ELSE notice_state END
			WHERE id = ?`, latest.ID); err != nil {
			return nil, fmt.Errorf("store: replace context delivery %d: %w", latest.ID, err)
		}
	}
	var id int64
	if err = tx.QueryRowContext(ctx, `INSERT INTO knowledge_deliveries (run_id, seq, hash, event, channel, file_state, notice_state, notice_key, created_at)
		VALUES (?, ?, ?, ?, ?, 'pending', ?, ?, ?) RETURNING id`, p.RunID, p.Seq, p.Hash, p.Event, p.Channel, notice, key, now).Scan(&id); err != nil {
		return nil, fmt.Errorf("store: record context pack for session %s: %w", p.RunID, mapConstraint(err, ErrNotFound))
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO knowledge_packs (delivery_id, body) VALUES (?, ?)`, id, p.Body); err != nil {
		return nil, fmt.Errorf("store: record context pack for session %s: %w", p.RunID, err)
	}
	for i, l := range p.Lines {
		if (l.ItemID == "") == (l.RunID == "") {
			return nil, fmt.Errorf("store: record context pack for session %s: line %d must name one item version or one session", p.RunID, i)
		}
		var res sql.Result
		if res, err = tx.ExecContext(ctx, `INSERT INTO knowledge_delivery_items (delivery_id, position, item_id, version, run_id, block, shown, why)
			SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8 WHERE CASE WHEN ?3 <> ''
				THEN EXISTS (SELECT 1 FROM knowledge_versions WHERE item_id = ?3 AND version = ?4)
				ELSE EXISTS (SELECT 1 FROM visible_runs WHERE id = ?5) END`,
			id, i, l.ItemID, l.Version, l.RunID, l.Block, l.Shown, l.Why); err != nil {
			return nil, fmt.Errorf("store: record context pack for session %s: line %d: %w", p.RunID, i, err)
		}
		var n int64
		if n, err = res.RowsAffected(); err != nil {
			return nil, fmt.Errorf("store: record context pack for session %s: line %d: %w", p.RunID, i, err)
		}
		if n == 0 {
			named := "session " + string(l.RunID)
			if l.ItemID != "" {
				named = fmt.Sprintf("%s v%d", l.ItemID, l.Version)
			}
			return nil, fmt.Errorf("%w: the pack for session %s names %s, which is no longer stored; resolve it again", ErrConflict, p.RunID, named)
		}
	}
	stored, err := scanKnowledgeDelivery(tx.QueryRowContext(ctx, `SELECT `+knowledgeDeliveryCols+` FROM knowledge_deliveries WHERE id = ?`, id))
	if err != nil {
		return nil, fmt.Errorf("store: read context delivery %d: %w", id, err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: record context pack for session %s: commit: %w", p.RunID, err)
	}
	return stored, nil
}

// GetKnowledgeDelivery returns delivery id with its pack and lines.
func (d *DB) GetKnowledgeDelivery(ctx context.Context, id int64) (*KnowledgeDelivery, error) {
	got, err := scanKnowledgeDelivery(d.db.QueryRowContext(ctx, `SELECT `+knowledgeDeliveryCols+` FROM knowledge_deliveries WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: context delivery %d", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("store: read context delivery %d: %w", id, err)
	}
	err = d.db.QueryRowContext(ctx, `SELECT body FROM knowledge_packs WHERE delivery_id = ?`, id).Scan(&got.Body)
	if got.Purged = errors.Is(err, sql.ErrNoRows); err != nil && !got.Purged {
		return nil, fmt.Errorf("store: read the pack of context delivery %d: %w", id, err)
	}
	rows, err := d.db.QueryContext(ctx, `SELECT item_id, version, run_id, block, shown, why FROM knowledge_delivery_items
		WHERE delivery_id = ? ORDER BY position`, id)
	if err != nil {
		return nil, fmt.Errorf("store: read the lines of context delivery %d: %w", id, err)
	}
	lines, err := collect(rows, func(row interface{ Scan(...any) error }) (*KnowledgePackLine, error) {
		var l KnowledgePackLine
		return &l, row.Scan(&l.ItemID, &l.Version, &l.RunID, &l.Block, &l.Shown, &l.Why)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the lines of context delivery %d: %w", id, err)
	}
	for _, l := range lines {
		got.Lines = append(got.Lines, *l)
	}
	return got, nil
}

// changeLatestDelivery lets change update delivery id in one transaction,
// refusing with ErrConflict once a newer delivery of its session exists,
// so an older pack's write or notice never stands for the newer one.
func (d *DB) changeLatestDelivery(ctx context.Context, id int64, change func(*sql.Tx, *KnowledgeDelivery, int64) error) error {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return err
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: change context delivery %d: begin: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	got, err := scanKnowledgeDelivery(tx.QueryRowContext(ctx, `SELECT `+knowledgeDeliveryCols+` FROM knowledge_deliveries WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: context delivery %d", ErrNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("store: read context delivery %d: %w", id, err)
	}
	latest, err := latestKnowledgeDelivery(ctx, tx, got.RunID)
	if err != nil {
		return err
	}
	if latest.ID != got.ID {
		return fmt.Errorf("%w: context delivery %d of session %s was replaced by delivery %d", ErrConflict, id, got.RunID, latest.ID)
	}
	if err = change(tx, got, now); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("store: change context delivery %d: commit: %w", id, err)
	}
	return nil
}

// RecordKnowledgeWrite records the outcome of writing delivery id's pack
// to context.md: written, or failed with writeErr. It refuses with
// ErrConflict once a newer delivery of the session exists.
func (d *DB) RecordKnowledgeWrite(ctx context.Context, id int64, writeErr error) error {
	return d.changeLatestDelivery(ctx, id, func(tx *sql.Tx, _ *KnowledgeDelivery, now int64) error {
		state, msg, at := KnowledgeFileWritten, "", &now
		if writeErr != nil {
			state, msg, at = KnowledgeFileFailed, writeErr.Error(), nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE knowledge_deliveries SET file_state = ?, file_error = ?, written_at = COALESCE(?, written_at)
			WHERE id = ?`, state, msg, at, id); err != nil {
			return fmt.Errorf("store: record the write of context delivery %d: %w", id, err)
		}
		return nil
	})
}

// RecordKnowledgeNotice records the outcome of sending delivery id's owed
// notice: sent, or still owed with noticeErr. Recording a sent notice
// again adds nothing. It refuses with ErrConflict a delivery that owes no
// notice, whose pack is not written, since the notice would point at an
// older file, or that a newer delivery replaced.
func (d *DB) RecordKnowledgeNotice(ctx context.Context, id int64, noticeErr error) error {
	return d.changeLatestDelivery(ctx, id, func(tx *sql.Tx, got *KnowledgeDelivery, now int64) error {
		switch {
		case got.Notice == KnowledgeNoticeSent && noticeErr == nil:
			return nil
		case got.Notice != KnowledgeNoticeOwed:
			return fmt.Errorf("%w: context delivery %d owes no notice: it is %s", ErrConflict, id, got.Notice)
		case got.File != KnowledgeFileWritten:
			return fmt.Errorf("%w: the pack of context delivery %d is %s, not written; its notice would point at an older file", ErrConflict, id, got.File)
		}
		state, msg, at := KnowledgeNoticeSent, "", &now
		if noticeErr != nil {
			state, msg, at = KnowledgeNoticeOwed, noticeErr.Error(), nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE knowledge_deliveries SET notice_state = ?, notice_error = ?, noticed_at = ? WHERE id = ?`,
			state, msg, at, id); err != nil {
			return fmt.Errorf("store: record the notice of context delivery %d: %w", id, err)
		}
		return nil
	})
}

// PendingKnowledgeDeliveries returns, oldest first, the delivery of each
// live session, spares left out, whose pack is not written or whose notice
// is still owed. Only a session's newest can be: recording a newer one
// settles the older.
func (d *DB) PendingKnowledgeDeliveries(ctx context.Context) ([]*KnowledgeDelivery, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT `+knowledgeDeliveryCols+` FROM knowledge_deliveries WHERE `+knowledgeDeliveryPending+`
		AND run_id IN (SELECT id FROM visible_runs WHERE status NOT IN (`+terminalStatuses+`)) ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: list pending context deliveries: %w", err)
	}
	pending, err := collect(rows, scanKnowledgeDelivery)
	if err != nil {
		return nil, fmt.Errorf("store: list pending context deliveries: %w", err)
	}
	return pending, nil
}
