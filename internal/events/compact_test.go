package events

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// storedEvent is one row of the events table as SQLite holds it.
type storedEvent struct {
	Seq                               uint64
	ID                                string
	TS                                int64
	Workspace, Run, Actor, Type, Body string
}

func storedEvents(t *testing.T, log *SQLiteLog) []storedEvent {
	t.Helper()
	rows, err := log.reads.QueryContext(t.Context(),
		`SELECT seq, id, ts, workspace_id, run_id, actor_id, type, payload FROM events ORDER BY seq`)
	if err != nil {
		t.Fatalf("read the events table: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []storedEvent
	for rows.Next() {
		var e storedEvent
		if err := rows.Scan(&e.Seq, &e.ID, &e.TS, &e.Workspace, &e.Run, &e.Actor, &e.Type, &e.Body); err != nil {
			t.Fatalf("scan the events table: %v", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the events table: %v", err)
	}
	return out
}

// rewrittenSeqs lists every update of an events row, in the order made, as
// the trigger seedOverlapHistory installs recorded them.
func rewrittenSeqs(t *testing.T, log *SQLiteLog) []uint64 {
	t.Helper()
	rows, err := log.reads.QueryContext(t.Context(), `SELECT seq FROM rewritten ORDER BY rowid`)
	if err != nil {
		t.Fatalf("read the recorded rewrites: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []uint64
	for rows.Next() {
		var seq uint64
		if err := rows.Scan(&seq); err != nil {
			t.Fatalf("scan a recorded rewrite: %v", err)
		}
		out = append(out, seq)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the recorded rewrites: %v", err)
	}
	return out
}

func compactedThrough(t *testing.T, log *SQLiteLog) uint64 {
	t.Helper()
	var seq uint64
	if err := log.reads.QueryRowContext(t.Context(),
		`SELECT seq FROM overlap_compaction`).Scan(&seq); err != nil {
		t.Fatalf("read how far overlap events are compacted: %v", err)
	}
	return seq
}

// seedOverlapHistory fills the log as a server from before file counts left
// it: listed run.overlap events that name every shared path of three peers,
// each followed by an event of another type, and among them overlap events
// that are small, cleared, or stored since as summaries. A payload without
// counts encodes to the bytes that server stored. It returns the seqs of
// the events that list every path.
func seedOverlapHistory(t *testing.T, log *SQLiteLog, listed int) []uint64 {
	t.Helper()
	var (
		seq       uint64
		oversized []uint64
	)
	add := func(workspace domain.WorkspaceID, run domain.RunID, p Payload) {
		seq++
		appendN(t, log, logEvent(seq, workspace, run, p))
	}
	paths := func(peer, n int) []string {
		out := make([]string, n)
		for f := range out {
			out[f] = fmt.Sprintf("internal/billing/export/handler_%03d_%04d.go", (peer+f)%5, f)
		}
		return out
	}
	for i := range listed {
		workspace := domain.WorkspaceID(fmt.Sprintf("ws-%d", i%2))
		run := domain.RunID(fmt.Sprintf("run-%d", i%7))
		add(workspace, run, OverlapPayload{With: []OverlapPeer{
			{RunID: "run-peer-a", Files: paths(0, 30+i%8)},
			{RunID: "run-peer-b", Files: paths(1, 30+i%8)},
			{RunID: "run-peer-c", Files: paths(2, 30+i%8)},
		}})
		oversized = append(oversized, seq)
		switch i % 3 {
		case 0:
			add(workspace, run, RunDiffPayload{Head: "abc123", Files: []FileDiffStat{{Path: "internal/billing/export.go", Additions: i, Deletions: 1}}})
		case 1:
			add(workspace, "run-peer-a", CoordMessagePayload{MessageID: fmt.Sprintf("msg-%d", i), WorkspaceID: workspace, FromRunID: "run-peer-a", ToRunID: run, Kind: "note"})
		case 2:
			add(workspace, run, RunStatusPayload{From: domain.RunProvisioning, To: domain.RunRunning})
		}
		if i%200 != 0 {
			continue
		}
		add(workspace, run, OverlapPayload{With: []OverlapPeer{{RunID: "run-peer-a", Files: []string{"go.mod", "go.sum"}}}})
		add(workspace, run, OverlapPayload{})
		add(workspace, run, OverlapPayload{FileCount: 9, With: []OverlapPeer{{RunID: "run-peer-a", Files: paths(0, OverlapSampleFiles), FileCount: 9}}})
		crowd := OverlapPayload{FileCount: 5}
		for peer := range 60 {
			crowd.With = append(crowd.With, OverlapPeer{RunID: domain.RunID(fmt.Sprintf("run-crowd-%02d", peer)), Files: paths(peer, OverlapSampleFiles), FileCount: 5})
		}
		add(workspace, run, crowd)
	}
	if _, err := log.db.ExecContext(t.Context(), `
		CREATE TABLE rewritten (seq INTEGER NOT NULL);
		CREATE TRIGGER record_rewrite AFTER UPDATE ON events
		BEGIN INSERT INTO rewritten (seq) VALUES (old.seq); END`); err != nil {
		t.Fatalf("record rewrites: %v", err)
	}
	return oversized
}

// overlapReads is what readers holding cursors from before the pass are
// handed: pages by type, workspace and session in both directions, and
// single events.
func overlapReads(t *testing.T, log *SQLiteLog, oversized []uint64) [][]Event {
	t.Helper()
	ctx := t.Context()
	third, top := oversized[len(oversized)/3], oversized[len(oversized)-1]
	page := func(events []Event, err error) []Event {
		t.Helper()
		if err != nil {
			t.Fatalf("read the log: %v", err)
		}
		if len(events) == 0 {
			t.Fatal("a read of the log answered no event")
		}
		return events
	}
	overlaps := Filter{Types: []Type{TypeRunOverlap}}
	out := [][]Event{
		page(log.Read(ctx, Filter{}, 0, 0, 200)),
		page(log.Read(ctx, overlaps, third, 0, 200)),
		page(log.ReadBefore(ctx, overlaps, 0, top+1, 200)),
		page(log.ReadBefore(ctx, Filter{Workspace: "ws-1"}, third, 2*third, 200)),
		page(log.Read(ctx, Filter{Runs: []domain.RunID{"run-3"}}, third, 0, 200)),
		page(log.Read(ctx, Filter{Run: "run-5", Types: []Type{TypeRunOverlap, TypeRunDiff}}, 0, top, 200)),
	}
	for _, e := range slices.Concat(out[0][:5], out[2][:5]) {
		got, err := log.Get(ctx, e.ID)
		out = append(out, page([]Event{got}, err))
	}
	return out
}

// A log holding thousands of run.overlap events that each list every shared
// path is rewritten to their summaries by a pass that is interrupted and
// resumed: every listed event is rewritten once, no reader is handed
// anything it was not handed before, no other row changes, and a pass with
// nothing left to do writes nothing.
func TestCompactOverlapsRewritesStoredFileListsOnceAndChangesNoRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "cloudfield.db")
		db, err := storetest.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		open := func() *SQLiteLog {
			t.Helper()
			log, openErr := OpenSQLiteLog(path)
			if openErr != nil {
				t.Fatalf("open the event log: %v", openErr)
			}
			return log
		}
		log := open()
		defer func() { _ = log.Close() }()

		const listed = 2400
		oversized := seedOverlapHistory(t, log, listed)
		before := storedEvents(t, log)
		readBefore := overlapReads(t, log, oversized)

		const batches = 11
		passCtx, interrupt := context.WithCancel(ctx)
		interrupted := make(chan error, 1)
		go func() { interrupted <- log.CompactOverlaps(passCtx) }()
		time.Sleep(batches*overlapCompactPause - overlapCompactPause/2)
		interrupt()
		if err = <-interrupted; !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted pass = %v, want context.Canceled", err)
		}
		// A batch is the next events over the size bound; a summary of 60
		// peers is one of them and is left as it is.
		var seen, reached uint64
		var done []uint64
		for _, e := range before {
			if e.Type != string(TypeRunOverlap) || len(e.Body) <= overlapCompactBytes {
				continue
			}
			if seen++; seen > batches*overlapCompactBatch {
				break
			}
			reached = e.Seq
			if _, listedEvery := slices.BinarySearch(oversized, e.Seq); listedEvery {
				done = append(done, e.Seq)
			}
		}
		if len(done) == 0 || len(done) == len(oversized) {
			t.Fatalf("the pass is interrupted after %d of %d rewrites, want it part way", len(done), len(oversized))
		}
		if got := rewrittenSeqs(t, log); !slices.Equal(got, done) {
			t.Fatalf("the interrupted pass rewrote %d events, want the first %d that list every path", len(got), len(done))
		}
		if got := compactedThrough(t, log); got != reached {
			t.Fatalf("the interrupted pass recorded seq %d, want %d, the last event of its last batch", got, reached)
		}

		if err = log.Close(); err != nil {
			t.Fatalf("close the event log: %v", err)
		}
		log = open()
		if err = log.CompactOverlaps(ctx); err != nil {
			t.Fatalf("resumed pass: %v", err)
		}
		if got := rewrittenSeqs(t, log); !slices.Equal(got, oversized) {
			t.Fatalf("the two passes made %d rewrites, want one of each of the %d events that list every path, oldest first", len(got), len(oversized))
		}

		after := storedEvents(t, log)
		if len(after) != len(before) {
			t.Fatalf("the log holds %d events, want the %d it held", len(after), len(before))
		}
		var largestBefore, largestAfter int
		for i, was := range before {
			now := after[i]
			if _, listedEvery := slices.BinarySearch(oversized, was.Seq); !listedEvery {
				if now != was {
					t.Fatalf("event %d (%s) changed: stored %+v, was %+v", was.Seq, was.Type, now, was)
				}
				continue
			}
			payload, decodeErr := DecodePayload(TypeRunOverlap, []byte(was.Body))
			if decodeErr != nil {
				t.Fatal(decodeErr)
			}
			summary, encodeErr := json.Marshal(payload)
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			largestBefore, largestAfter = max(largestBefore, len(was.Body)), max(largestAfter, len(now.Body))
			was.Body = string(summary)
			if now != was {
				t.Fatalf("event %d is stored as %+v, want its id, time, workspace, session and actor unchanged and the payload a reader was handed for it, %s", was.Seq, now, summary)
			}
			if len(now.Body) > overlapCompactBytes {
				t.Fatalf("event %d is stored in %d bytes, want at most %d", was.Seq, len(now.Body), overlapCompactBytes)
			}
		}
		t.Logf("largest event that listed every path: %d bytes stored before, %d after", largestBefore, largestAfter)
		first := after[0]
		if want := `{"with":[{"run_id":"run-peer-a","files":["internal/billing/export/handler_000_0000.go","internal/billing/export/handler_001_0001.go","internal/billing/export/handler_002_0002.go"],"file_count":30},` +
			`{"run_id":"run-peer-b","files":["internal/billing/export/handler_001_0000.go","internal/billing/export/handler_002_0001.go","internal/billing/export/handler_003_0002.go"],"file_count":30},` +
			`{"run_id":"run-peer-c","files":["internal/billing/export/handler_002_0000.go","internal/billing/export/handler_003_0001.go","internal/billing/export/handler_004_0002.go"],"file_count":30}],"file_count":90}`; first.Body != want {
			t.Fatalf("the first event is stored as %s, want %s", first.Body, want)
		}
		if readAfter := overlapReads(t, log, oversized); !reflect.DeepEqual(readAfter, readBefore) {
			t.Fatal("a reader is handed other events after the pass than before it")
		}

		top, err := log.LastSeq(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := compactedThrough(t, log); got != top {
			t.Fatalf("the finished pass recorded seq %d, want %d, the newest event", got, top)
		}
		if err = log.CompactOverlaps(ctx); err != nil {
			t.Fatalf("second pass: %v", err)
		}

		crowd := OverlapPayload{FileCount: 7}
		for peer := range 80 {
			crowd.With = append(crowd.With, OverlapPeer{RunID: domain.RunID(fmt.Sprintf("run-crowd-%02d", peer)), Files: []string{"go.mod", "go.sum", "internal/billing/export.go"}, FileCount: 7})
		}
		appendN(t, log, logEvent(top+1, "ws-0", "run-1", crowd), logEvent(top+2, "ws-0", "run-1", OverlapPayload{}))
		if err = log.Close(); err != nil {
			t.Fatalf("close the event log: %v", err)
		}
		log = open()
		if err = log.CompactOverlaps(ctx); err != nil {
			t.Fatalf("pass after a later start: %v", err)
		}
		if got := rewrittenSeqs(t, log); len(got) != len(oversized) {
			t.Fatalf("passes with nothing left to rewrite made %d rewrites", len(got)-len(oversized))
		}
		if got := compactedThrough(t, log); got != top+2 {
			t.Fatalf("the pass after a later start recorded seq %d, want %d", got, top+2)
		}

		plan := explain(t, log, oversizedOverlapsQuery, string(TypeRunOverlap), top, top+2, overlapCompactBytes, overlapCompactBatch)
		if want := "SEARCH events USING INDEX idx_events_type (type=? AND rowid>? AND rowid<?)"; plan != want {
			t.Fatalf("oversized overlap events are found by %q, want %q: only the events stored since the last pass", plan, want)
		}
	})
}

// A writer that holds the database for longer than a batch waits for it, as
// the store does while it deletes a workspace's events, costs the pass that
// batch and no more: the batch is tried again until it is written.
func TestCompactOverlapsOutlastsAWriterThatHoldsTheDatabase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "cloudfield.db")
		db, err := storetest.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		log, err := OpenSQLiteLog(path)
		if err != nil {
			t.Fatalf("open the event log: %v", err)
		}
		defer func() { _ = log.Close() }()
		oversized := seedOverlapHistory(t, log, 5*overlapCompactBatch)

		writer, err := sql.Open("sqlite", "file:"+sqliteURIPath.Replace(path)+"?_pragma=busy_timeout(5000)&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = writer.Close() }()

		finished := make(chan error, 1)
		go func() { finished <- log.CompactOverlaps(ctx) }()
		time.Sleep(overlapCompactPause + overlapCompactPause/2)
		held, err := writer.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("hold the database: %v", err)
		}
		// The next batch waits its 5 seconds for the database, which this
		// clock does not count, and fails.
		time.Sleep(2 * overlapCompactPause)
		select {
		case err = <-finished:
			t.Fatalf("the pass ended with %v while another writer held the database, want it to try the batch again", err)
		default:
		}
		if got := rewrittenSeqs(t, log); len(got) == 0 || len(got) >= len(oversized) {
			t.Fatalf("%d of %d events are rewritten while another writer holds the database, want the pass part way", len(got), len(oversized))
		}
		if err = held.Commit(); err != nil {
			t.Fatalf("release the database: %v", err)
		}
		if err = <-finished; err != nil {
			t.Fatalf("the pass after the writer released the database: %v", err)
		}
		if got := rewrittenSeqs(t, log); !slices.Equal(got, oversized) {
			t.Fatalf("the pass made %d rewrites, want one of each of the %d events that list every path, oldest first", len(got), len(oversized))
		}
	})
}

// A run.overlap event whose stored payload does not decode is left as it
// is: the events after it are still rewritten and the pass ends.
func TestCompactOverlapsPassesAnEventItCannotDecode(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		log := newTestLog(t)
		oversized := seedOverlapHistory(t, log, 3*overlapCompactBatch)
		// The trigger records this update too, as the first rewrite.
		if _, err := log.db.ExecContext(ctx,
			`UPDATE events SET payload = substr(payload, 1, ?) WHERE seq = ?`, overlapCompactBytes+1, oversized[0]); err != nil {
			t.Fatalf("truncate a stored payload: %v", err)
		}
		before := storedEvents(t, log)[oversized[0]-1]

		if err := log.CompactOverlaps(ctx); err != nil {
			t.Fatalf("the pass over an event that does not decode: %v", err)
		}
		if got := rewrittenSeqs(t, log); !slices.Equal(got, oversized) {
			t.Fatalf("the pass made %d rewrites, want one of each of the %d events after the one that does not decode", len(got)-1, len(oversized)-1)
		}
		if after := storedEvents(t, log)[oversized[0]-1]; after != before {
			t.Fatalf("the event that does not decode is stored as %+v, want it left as %+v", after, before)
		}
	})
}

// The file lists a rewrite takes out of the events are overwritten, as the
// store overwrites what it deletes: none is left in the file's free pages
// for a copy of the file to carry.
func TestCompactOverlapsLeavesNoFileListInTheDatabaseFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "cloudfield.db")
		log, err := OpenSQLiteLog(path)
		if err != nil {
			t.Fatalf("open the event log: %v", err)
		}
		defer func() { _ = log.Close() }()
		seedOverlapHistory(t, log, 2*overlapCompactBatch)
		// Every listed event names this path and no summary does.
		listed := []byte("handler_004_0029.go")
		holds := func() int {
			t.Helper()
			if _, checkpointErr := log.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); checkpointErr != nil {
				t.Fatalf("checkpoint the database: %v", checkpointErr)
			}
			file, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			return bytes.Count(file, listed)
		}
		if got := holds(); got == 0 {
			t.Fatal("the database file holds no listed path before the pass")
		}
		if err = log.CompactOverlaps(ctx); err != nil {
			t.Fatalf("pass: %v", err)
		}
		if got := holds(); got != 0 {
			t.Fatalf("the database file still holds %d copies of a path the rewrite took out of its events", got)
		}
	})
}

// A transaction ends with the event that brings what it rewrites to
// overlapCompactBatchBytes, so the events of megabytes a server from before
// file counts stored for sessions sharing a generated tree hold the write
// lock no longer than the usual ones do, and the WAL is cleared between
// transactions.
func TestCompactOverlapsEndsATransactionAtItsBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		path := filepath.Join(t.TempDir(), "cloudfield.db")
		log, err := OpenSQLiteLog(path)
		if err != nil {
			t.Fatalf("open the event log: %v", err)
		}
		defer func() { _ = log.Close() }()
		// A path is stored in 44 bytes: 44 KB, 1.1 MB, 176 KB, 2.8 MB and
		// 528 KB an event.
		files := slices.Concat(slices.Repeat([]int{1_000}, 10), slices.Repeat([]int{25_000, 4_000, 64_000, 64_000, 12_000}, 3))
		for i, n := range files {
			peer := OverlapPeer{RunID: "run-peer-a", Files: make([]string, n)}
			for f := range peer.Files {
				peer.Files[f] = fmt.Sprintf("internal/billing/export/handler_%06d.go", f)
			}
			appendN(t, log, logEvent(uint64(i+1), "ws-0", "run-1", OverlapPayload{With: []OverlapPeer{peer}}))
		}
		if _, err = log.db.ExecContext(ctx, `
			INSERT INTO overlap_compaction (id, seq) VALUES (1, 0);
			CREATE TABLE written (bytes INTEGER);
			CREATE TRIGGER record_rewrite AFTER UPDATE ON events
			BEGIN INSERT INTO written (bytes) VALUES (octet_length(old.payload)); END;
			CREATE TRIGGER record_transaction AFTER UPDATE ON overlap_compaction
			BEGIN INSERT INTO written (bytes) VALUES (NULL); END`); err != nil {
			t.Fatalf("record transactions: %v", err)
		}
		if _, err = log.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			t.Fatalf("checkpoint the database: %v", err)
		}

		if err = log.CompactOverlaps(ctx); err != nil {
			t.Fatalf("pass: %v", err)
		}
		rows, err := log.reads.QueryContext(ctx, `SELECT bytes FROM written ORDER BY rowid`)
		if err != nil {
			t.Fatalf("read the recorded transactions: %v", err)
		}
		defer func() { _ = rows.Close() }()
		var (
			events []int
			sizes  [][]int64
			open   []int64
			total  int64
		)
		for rows.Next() {
			var rewrote sql.NullInt64
			if err = rows.Scan(&rewrote); err != nil {
				t.Fatalf("scan a recorded transaction: %v", err)
			}
			if rewrote.Valid {
				open, total = append(open, rewrote.Int64), total+rewrote.Int64
				continue
			}
			events, sizes, open = append(events, len(open)), append(sizes, open), nil
		}
		if err = rows.Err(); err != nil {
			t.Fatalf("read the recorded transactions: %v", err)
		}
		// Eight small events; then one of 2.8 MB ends each transaction it
		// is in, and is alone in the one after another.
		if want := []int{overlapCompactBatch, 5, 1, 4, 1, 4, 1, 1}; !slices.Equal(events, want) {
			t.Fatalf("the pass rewrote %v events a transaction, of %v bytes, want %v", events, sizes, want)
		}
		// SQLite never shrinks the WAL file here, so its size is the most
		// it held.
		wal, err := os.Stat(path + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		if wal.Size() > total/2 {
			t.Fatalf("the WAL held %d bytes during a pass that rewrote %d, want it cleared between transactions", wal.Size(), total)
		}
	})
}
