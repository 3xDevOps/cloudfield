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
// After (0 for none) and its resolve mark Resolve (0 for none), rendered
// at Seq. Attempt names the launch or open giving it, the same on every
// retry of that attempt. Unreached is an open whose route does not give
// the running agent the pack, as for an adopted session or a
// memory-restored VM, so it owes a notice as an update does. Lines are in
// the order the pack shows them, the whole overflow index included.
type KnowledgePack struct {
	RunID     domain.RunID
	After     int64
	Resolve   int64
	Seq       int
	Hash      string
	Event     KnowledgeDeliveryEvent
	Channel   string
	Attempt   string
	Unreached bool
	Body      string
	Lines     []KnowledgePackLine
}

// KnowledgeResolve is a session's mark that its context must be resolved
// again: why, and the error of the last resolve that failed.
type KnowledgeResolve struct {
	Generation int64
	Cause      string
	Error      string
	MarkedAt   time.Time
}

// KnowledgePending is a live session with delivery work left: its newest
// delivery, nil when it has none, and its resolve mark, nil when none is
// owed.
type KnowledgePending struct {
	RunID   domain.RunID
	Latest  *KnowledgeDelivery
	Resolve *KnowledgeResolve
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
	Attempt     string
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

const knowledgeDeliveryCols = `id, run_id, seq, hash, event, channel, attempt, file_state, file_error, notice_state, notice_key, notice_error,
	created_at, written_at, noticed_at`

// knowledgePendingQuery reads each live session's newest delivery and
// open resolve mark, so its cost follows the live sessions, not the
// deliveries ended sessions left. Its status test repeats idx_runs_live's
// WHERE, which SQLite needs to use that index.
const knowledgePendingQuery = `SELECT r.id, d.id, d.id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM knowledge_packs p WHERE p.delivery_id = d.id),
	k.generation, k.cause, k.error, k.marked_at
FROM visible_runs r
LEFT JOIN knowledge_deliveries d ON d.id = (SELECT n.id FROM knowledge_deliveries n WHERE n.run_id = r.id ORDER BY n.id DESC LIMIT 1)
LEFT JOIN knowledge_resolves k ON k.run_id = r.id AND k.generation > k.resolved
WHERE r.status NOT IN (` + terminalStatuses + `)
	AND (k.run_id IS NOT NULL OR d.file_state IN ('pending', 'failed') OR d.notice_state = 'owed'
		OR (d.id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM knowledge_packs p WHERE p.delivery_id = d.id)))`

func scanKnowledgeDelivery(row interface{ Scan(...any) error }) (*KnowledgeDelivery, error) {
	var (
		d                KnowledgeDelivery
		created          int64
		written, noticed *int64
	)
	if err := row.Scan(&d.ID, &d.RunID, &d.Seq, &d.Hash, &d.Event, &d.Channel, &d.Attempt, &d.File, &d.FileError, &d.Notice, &d.NoticeKey,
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
// returns it, and settles the session's resolve mark when p was resolved
// after its newest one. Recording again the newest pack adds nothing and
// returns that delivery: as an update whatever its stage, and as a launch
// or open only for the same attempt. It refuses with ErrConflict a pack
// resolved after a delivery that is no longer the newest, or for a mark
// that a newer resolve settled, or one naming an item version or session
// no longer stored, so a pack from before a newer one or a purge is
// resolved again; a withdrawn line shows no text and may name a purged
// version. An update, or an open that leaves the running agent unreached,
// owes a notice under a new key when the hash changed and takes over the
// notice still owed at the same seq; any other launch or open carries its
// pack on its route and owes none. The delivery it replaces is never
// written or noticed after.
func (d *DB) RecordKnowledgePack(ctx context.Context, p *KnowledgePack) (*KnowledgeDelivery, error) {
	if p == nil || p.RunID == "" || p.Hash == "" || p.Channel == "" {
		return nil, errors.New("store: record context pack: session, hash and channel are required")
	}
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: record context pack for session %s: begin: %w", p.RunID, err)
	}
	defer func() { _ = tx.Rollback() }()
	stored, err := recordKnowledgePack(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	if p.Resolve > 0 {
		if _, err = tx.ExecContext(ctx, `UPDATE knowledge_resolves SET resolved = generation, error = ''
			WHERE run_id = ? AND resolved < generation AND generation <= ?`, p.RunID, p.Resolve); err != nil {
			return nil, fmt.Errorf("store: record context pack for session %s: settle its resolve mark: %w", p.RunID, err)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: record context pack for session %s: commit: %w", p.RunID, err)
	}
	return stored, nil
}

func recordKnowledgePack(ctx context.Context, tx *sql.Tx, p *KnowledgePack) (*KnowledgeDelivery, error) {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if (p.Event == KnowledgeUpdate) != (p.Attempt == "") {
		return nil, fmt.Errorf("store: record context pack for session %s: a launch or open names its attempt, an update none", p.RunID)
	}
	if p.Unreached && p.Event != KnowledgeOpen {
		return nil, fmt.Errorf("store: record context pack for session %s: only an open can leave the running agent unreached", p.RunID)
	}
	if p.Resolve > 0 {
		var resolved int64
		err = tx.QueryRowContext(ctx, `SELECT resolved FROM knowledge_resolves WHERE run_id = ?`, p.RunID).Scan(&resolved)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: record context pack for session %s: read its resolve mark: %w", p.RunID, err)
		}
		if resolved > p.Resolve {
			return nil, fmt.Errorf("%w: session %s was resolved again after mark %d; its pack is older than the newest", ErrConflict, p.RunID, p.Resolve)
		}
	}
	latest, err := latestKnowledgeDelivery(ctx, tx, p.RunID)
	if err != nil {
		return nil, err
	}
	retry := latest != nil && p.Event == latest.Event && p.Attempt == latest.Attempt
	if latest != nil && latest.Hash == p.Hash && (p.Event == KnowledgeUpdate || retry) {
		var body string
		err = tx.QueryRowContext(ctx, `SELECT body FROM knowledge_packs WHERE delivery_id = ?`, latest.ID).Scan(&body)
		if err == nil && body == p.Body {
			return latest, nil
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
	if p.Event == KnowledgeUpdate || p.Unreached {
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
	if err = tx.QueryRowContext(ctx, `INSERT INTO knowledge_deliveries (run_id, seq, hash, event, channel, attempt, file_state, notice_state, notice_key, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?) RETURNING id`, p.RunID, p.Seq, p.Hash, p.Event, p.Channel, p.Attempt, notice, key, now).Scan(&id); err != nil {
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
			SELECT ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8 WHERE CASE WHEN ?7 = 'withdrawn' THEN 1 WHEN ?3 <> ''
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
	return stored, nil
}

// MarkKnowledgeResolve marks session run's context to be resolved again
// for cause, before the resolve starts, and returns the mark's generation
// for the pack the resolve records. The last failure's error stays until
// a pack covering the mark is recorded.
func (d *DB) MarkKnowledgeResolve(ctx context.Context, run domain.RunID, cause string) (int64, error) {
	now, err := encodeTime(time.Now().UTC())
	if err != nil {
		return 0, err
	}
	var gen int64
	if err = d.db.QueryRowContext(ctx, `INSERT INTO knowledge_resolves (run_id, generation, cause, marked_at) VALUES (?, 1, ?, ?)
		ON CONFLICT (run_id) DO UPDATE SET generation = generation + 1, cause = excluded.cause, marked_at = excluded.marked_at
		RETURNING generation`, run, cause, now).Scan(&gen); err != nil {
		return 0, fmt.Errorf("store: mark the context of session %s to resolve again: %w", run, mapConstraint(err, ErrNotFound))
	}
	return gen, nil
}

// FailKnowledgeResolve records resolveErr against session run's mark gen,
// unless a newer mark or a recorded pack has taken it over.
func (d *DB) FailKnowledgeResolve(ctx context.Context, run domain.RunID, gen int64, resolveErr error) error {
	if resolveErr == nil {
		return errors.New("store: record a failed context resolve: the error is required")
	}
	if _, err := d.db.ExecContext(ctx, `UPDATE knowledge_resolves SET error = ? WHERE run_id = ? AND generation = ? AND resolved < generation`,
		resolveErr.Error(), run, gen); err != nil {
		return fmt.Errorf("store: record the failed context resolve of session %s: %w", run, err)
	}
	return nil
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
// so an older pack's write or notice never stands for the newer one, or
// once a purge deleted its pack, so purged text is never recorded as
// delivered.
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
	var kept bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM knowledge_packs WHERE delivery_id = ?)`, id).Scan(&kept); err != nil {
		return fmt.Errorf("store: read the pack of context delivery %d: %w", id, err)
	}
	if !kept {
		return fmt.Errorf("%w: the pack of context delivery %d of session %s was purged; resolve its context again", ErrConflict, id, got.RunID)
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

// PendingKnowledgeDeliveries returns each live session, spares left out,
// with delivery work left: a resolve mark not yet covered, or a newest
// delivery whose pack is not written, whose notice is still owed, or
// whose pack a purge deleted. Only a session's newest delivery counts:
// recording a newer one settles the older.
func (d *DB) PendingKnowledgeDeliveries(ctx context.Context) ([]*KnowledgePending, error) {
	type row struct {
		pending  KnowledgePending
		latest   *int64
		purged   bool
		gen      *int64
		markedAt *int64
	}
	rows, err := d.db.QueryContext(ctx, knowledgePendingQuery)
	if err != nil {
		return nil, fmt.Errorf("store: list pending context deliveries: %w", err)
	}
	found, err := collect(rows, func(s interface{ Scan(...any) error }) (*row, error) {
		var r row
		var cause, msg *string
		if scanErr := s.Scan(&r.pending.RunID, &r.latest, &r.purged, &r.gen, &cause, &msg, &r.markedAt); scanErr != nil {
			return nil, scanErr
		}
		if r.gen != nil {
			r.pending.Resolve = &KnowledgeResolve{Generation: *r.gen, Cause: *cause, Error: *msg, MarkedAt: decodeTime(*r.markedAt)}
		}
		return &r, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: list pending context deliveries: %w", err)
	}
	out := make([]*KnowledgePending, 0, len(found))
	for _, r := range found {
		if r.latest != nil {
			r.pending.Latest, err = scanKnowledgeDelivery(d.db.QueryRowContext(ctx,
				`SELECT `+knowledgeDeliveryCols+` FROM knowledge_deliveries WHERE id = ?`, *r.latest))
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("store: read context delivery %d: %w", *r.latest, err)
			}
			r.pending.Latest.Purged = r.purged
		}
		out = append(out, &r.pending)
	}
	return out, nil
}
