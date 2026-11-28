package events

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

const (
	// overlapCompactBytes is one database page: SQLite keeps a larger
	// payload on overflow pages, which rewriting it releases.
	overlapCompactBytes = 4096
	// overlapCompactBatch events are rewritten per transaction, fewer once
	// they hold overlapCompactBatchBytes. Overwriting what a rewrite frees
	// is what holds the database's write lock, and nothing bounded the
	// size of an event stored before file counts.
	overlapCompactBatch      = 8
	overlapCompactBatchBytes = 5 << 19
	// overlapCompactPause between transactions leaves the write lock to
	// the server's other writers nearly all of the time.
	overlapCompactPause = 250 * time.Millisecond
	// overlapCompactRetry is the longest wait before a batch that failed is
	// tried again. The wait doubles from the pause on each failure in a row.
	overlapCompactRetry = time.Hour
)

// CompactOverlaps rewrites each run.overlap event stored before file
// counts, which lists every shared path of every peer, as the summary a
// reader of the log is already handed for it. That frees the pages the
// lists fill: SQLite reuses them for new rows and does not shrink the file.
//
// It returns once it has seen every event stored before it began; the
// events stored since are summaries already. The seq it has reached is
// stored with each batch, so an interrupted pass resumes there and a later
// one reads only the events stored since. A batch that fails, as when
// another writer holds the database or the disk is full, is tried again.
func (l *SQLiteLog) CompactOverlaps(ctx context.Context) error {
	top, err := l.LastSeq(ctx)
	if err != nil {
		return err
	}
	var reached uint64
	if err = l.reads.QueryRowContext(ctx,
		`SELECT COALESCE((SELECT seq FROM overlap_compaction), 0)`,
	).Scan(&reached); err != nil {
		return fmt.Errorf("events: read how far overlap events are compacted: %w", err)
	}
	var rewritten, freed int64
	pause := overlapCompactPause
	for reached < top {
		next, n, bytes, batchErr := l.compactOverlapBatch(ctx, reached, top)
		switch {
		case batchErr == nil:
			if rewritten == 0 && n > 0 {
				slog.Info("events: rewriting stored overlap events as summaries")
			}
			reached, rewritten, freed, pause = next, rewritten+n, freed+bytes, overlapCompactPause
		case ctx.Err() != nil:
			return ctx.Err()
		default:
			pause = min(2*pause, overlapCompactRetry)
			slog.Warn("events: rewrite stored overlap events as summaries; trying again", "in", pause, "error", batchErr)
		}
		if reached >= top {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
	if rewritten > 0 {
		slog.Info("events: rewrote stored overlap events as summaries", "events", rewritten, "freed_in_file_bytes", freed)
	}
	return nil
}

// oversizedOverlapsQuery walks one type's index entries after a seq.
// octet_length reads a payload's size from its row header, so an event that
// is not oversized costs no read of its payload.
const oversizedOverlapsQuery = `SELECT seq, payload FROM events INDEXED BY idx_events_type
	WHERE type = ? AND seq > ? AND seq <= ? AND octet_length(payload) > ?
	ORDER BY seq LIMIT ?`

// compactOverlapBatch rewrites the first oversized run.overlap events in
// (after, top], up to the one that brings them to overlapCompactBatch or to
// overlapCompactBatchBytes, and returns the seq it reached, top once none
// is left. Payloads are read and summarised before the transaction that
// writes them begins, so it holds the write lock only to write.
func (l *SQLiteLog) compactOverlapBatch(ctx context.Context, after, top uint64) (reached uint64, rewritten, freed int64, err error) {
	rows, err := l.reads.QueryContext(ctx, oversizedOverlapsQuery,
		string(TypeRunOverlap), after, top, overlapCompactBytes, overlapCompactBatch)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("events: find oversized overlap events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	type summary struct {
		seq   uint64
		body  []byte
		saves int64
	}
	var (
		found, held int
		last        uint64
		smaller     []summary
	)
	for held < overlapCompactBatchBytes && rows.Next() {
		var stored []byte
		if err = rows.Scan(&last, &stored); err != nil {
			return 0, 0, 0, fmt.Errorf("events: scan oversized overlap event: %w", err)
		}
		found, held = found+1, held+len(stored)
		payload, decodeErr := DecodePayload(TypeRunOverlap, stored)
		if decodeErr != nil {
			// No retry decodes it, and failing here would keep every
			// event after it at full size.
			slog.Warn("events: leave a stored overlap event as it is", "seq", last, "error", decodeErr)
			continue
		}
		body, encodeErr := json.Marshal(payload)
		if encodeErr != nil {
			return 0, 0, 0, fmt.Errorf("events: compact overlap event %d: encode payload: %w", last, encodeErr)
		}
		// A summary of many peers is oversized too and is stored already.
		if len(body) < len(stored) {
			smaller = append(smaller, summary{seq: last, body: body, saves: int64(len(stored) - len(body))})
		}
	}
	if err = rows.Err(); err != nil {
		return 0, 0, 0, fmt.Errorf("events: find oversized overlap events: %w", err)
	}
	// A read left open keeps the checkpoint after the write from clearing
	// the WAL, which then grows for the whole pass.
	if err = rows.Close(); err != nil {
		return 0, 0, 0, fmt.Errorf("events: find oversized overlap events: %w", err)
	}
	reached = top
	if found == overlapCompactBatch || held >= overlapCompactBatchBytes {
		reached = last
	}

	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("events: compact overlap events: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, s := range smaller {
		res, execErr := tx.ExecContext(ctx, `UPDATE events SET payload = ? WHERE seq = ?`, string(s.body), s.seq)
		if execErr != nil {
			return 0, 0, 0, fmt.Errorf("events: compact overlap event %d: %w", s.seq, execErr)
		}
		// A session deleted since the read took its events with it.
		if n, _ := res.RowsAffected(); n == 1 {
			rewritten, freed = rewritten+1, freed+s.saves
		}
	}
	if _, err = tx.ExecContext(ctx,
		`INSERT INTO overlap_compaction (id, seq) VALUES (1, ?)
		 ON CONFLICT (id) DO UPDATE SET seq = excluded.seq`, reached); err != nil {
		return 0, 0, 0, fmt.Errorf("events: record how far overlap events are compacted: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, 0, fmt.Errorf("events: compact overlap events: %w", err)
	}
	return reached, rewritten, freed, nil
}
