package store

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func readSizeUsage(t *testing.T, db *DB) []usageRecord {
	t.Helper()
	rows, err := db.db.QueryContext(t.Context(), "SELECT record, digest FROM usage_v1 ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var records []usageRecord
	var previous []byte
	for rows.Next() {
		var body, digest []byte
		if err = rows.Scan(&body, &digest); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(append(previous, body...))
		if !bytes.Equal(sum[:], digest) {
			t.Fatalf("broken chain at %s", body)
		}
		previous = digest
		var record usageRecord
		if err = json.Unmarshal(body, &record); err != nil {
			t.Fatal(err)
		}
		if record.Version != 1 || boolToInt(record.Change != nil)+boolToInt(record.Held != nil)+boolToInt(record.Awake != nil)+boolToInt(record.Disk != nil) != 1 {
			t.Fatalf("unexpected record %s", body)
		}
		records = append(records, record)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return records
}

func TestSizeUsageCountsAPauseWithoutAddingAwakeTime(t *testing.T) {
	db := usageTeam(t, 3)
	ctx := t.Context()
	start := time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC)
	pause := start.Add(20 * time.Minute)
	if err := db.RecordSizeHeld(ctx, "vm", "base", start); err != nil {
		t.Fatal(err)
	}
	for _, c := range []AwakeChange{
		{"vm", "owner", "none", "awake", "start", start},
		{"vm", "owner", "awake", "asleep", "pause", pause},
	} {
		if err := db.RecordAwake(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.RecordUsageDisk(ctx, UsageDisk{At: pause, Controller: 10, Sessions: 20}); err != nil {
		t.Fatal(err)
	}
	end := start.Add(2 * time.Hour)
	before, err := db.UsageTotals(ctx, end)
	if err != nil || len(before) != 1 || before[0].PeakAwake != 1 || before[0].AwakeSessionHours != 1.0/3 || before[0].DiskReadings != 1 {
		t.Fatalf("before checkpoint %+v: %v", before, err)
	}
	for _, at := range []time.Time{pause, start.Add(time.Hour), end, end} {
		if err = db.CheckpointUsage(ctx, at); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err = db.RecordSizeHeld(ctx, "vm", "", end); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.CheckpointUsage(ctx, end.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	after, err := db.UsageTotals(ctx, end)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("size accounting changed team totals %+v: %v", after, err)
	}
	records := readSizeUsage(t, db)
	if len(records) != 5 {
		t.Fatalf("got %d records, want two awake, one disk and two held", len(records))
	}
	for i, want := range []string{
		`{"version":1,"awake":{"session":"vm","member":"owner","from":"none","to":"awake","cause":"start","at":"2026-12-15T23:30:00Z"}}`,
		`{"version":1,"awake":{"session":"vm","member":"owner","from":"awake","to":"asleep","cause":"pause","at":"2026-12-15T23:50:00Z"}}`,
		`{"version":1,"disk":{"at":"2026-12-15T23:50:00Z","controller_bytes":10,"session_bytes":20}}`,
	} {
		var body []byte
		if err = db.db.QueryRowContext(ctx, "SELECT record FROM usage_v1 ORDER BY id LIMIT 1 OFFSET ?", i).Scan(&body); err != nil || string(body) != want {
			t.Fatalf("legacy record %d changed to %s: %v", i, body, err)
		}
	}
	for i, r := range records[3:] {
		at := start.Add(time.Duration(i) * time.Hour)
		if r.Held == nil || *r.Held != (sizePeriod{"vm", "base", at, at.Add(time.Hour)}) {
			t.Fatalf("hour %d: %+v", i, r.Held)
		}
	}
}

func TestSizeUsageChangeRollsBackWithItsOperation(t *testing.T) {
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	start := time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC)
	change := start.Add(10 * time.Minute)
	if err = db.RecordSizeHeld(ctx, "vm", "base", start); err != nil {
		t.Fatal(err)
	}
	abort := errors.New("operation rolled back")
	if err = db.inTx(ctx, func(tx *sql.Tx) error {
		if e := recordSizeChange(ctx, tx, "vm", "base", "large", true, change); e != nil {
			return e
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	if records := readSizeUsage(t, db); len(records) != 0 {
		t.Fatal("rolled-back change left records")
	}
	if err = db.inTx(ctx, func(tx *sql.Tx) error {
		return recordSizeChange(ctx, tx, "vm", "base", "large", true, change)
	}); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for range 2 {
		if err = db.RecoverSizeUsage(ctx, map[domain.RunID]string{"vm": "large"}, change.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.inTx(ctx, func(tx *sql.Tx) error {
		return recordSizeChange(ctx, tx, "vm", "base", "large", true, change)
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale operation: %v", err)
	}
	release := change.Add(90 * time.Minute)
	if err = db.inTx(ctx, func(tx *sql.Tx) error {
		return recordSizeChange(ctx, tx, "vm", "large", "base", false, release)
	}); err != nil {
		t.Fatal(err)
	}
	if err = db.CheckpointUsage(ctx, release.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	want := []usageRecord{
		{Version: 1, Held: &sizePeriod{"vm", "base", start, change}},
		{Version: 1, Change: &sizeChange{"vm", "base", "large", change}},
		{Version: 1, Held: &sizePeriod{"vm", "large", change, change.Add(time.Hour)}},
		{Version: 1, Held: &sizePeriod{"vm", "large", change.Add(time.Hour), release}},
		{Version: 1, Change: &sizeChange{"vm", "large", "base", release}},
	}
	if got := readSizeUsage(t, db); !reflect.DeepEqual(got, want) {
		b, _ := json.Marshal(got)
		t.Fatalf("unexpected size history %s", b)
	}
}

func TestSizeUsageClockCorrectionAcrossReopen(t *testing.T) {
	path := templateDBPath(t)
	db := openDBAt(t, path)
	ctx := t.Context()
	start := time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC)
	at := func(seconds int) time.Time { return start.Add(time.Duration(seconds) * time.Second) }
	hold := func(run domain.RunID, size string, seconds int) {
		t.Helper()
		if err := db.RecordSizeHeld(ctx, run, size, at(seconds)); err != nil {
			t.Fatal(err)
		}
	}
	hold("vm", "base", 0)
	if err := db.CheckpointUsage(ctx, at(90)); err != nil {
		t.Fatal(err)
	}
	hold("vm", "", 60)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = openDBAt(t, path)
	hold("vm", "base", 75)
	hold("other", "base", 75)
	hold("vm", "", 120)
	hold("other", "", 120)

	hold("vm", "base", 150)
	if err := db.CheckpointUsage(ctx, at(180)); err != nil {
		t.Fatal(err)
	}
	if err := db.RecoverSizeUsage(ctx, map[domain.RunID]string{"vm": "large"}, at(165)); err != nil {
		t.Fatal(err)
	}
	hold("vm", "", 210)
	want := []usageRecord{
		{Version: 1, Held: &sizePeriod{"vm", "base", at(0), at(90)}},
		{Version: 1, Held: &sizePeriod{"vm", "base", at(90), at(120)}},
		{Version: 1, Held: &sizePeriod{"other", "base", at(75), at(120)}},
		{Version: 1, Held: &sizePeriod{"vm", "base", at(150), at(180)}},
		{Version: 1, Held: &sizePeriod{"vm", "large", at(180), at(210)}},
	}
	if got := readSizeUsage(t, db); !reflect.DeepEqual(got, want) {
		b, _ := json.Marshal(got)
		t.Fatalf("unexpected size history after clock correction %s", b)
	}
}

func TestSizeUsageRecoveryEndsMissingVMAtLastObservation(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	start := time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC)
	last := start.Add(15 * time.Minute)
	if err := db.RecordSizeHeld(ctx, "gone", "base", start); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckpointUsage(ctx, last); err != nil {
		t.Fatal(err)
	}
	restart := start.Add(5 * time.Hour)
	if err := db.RecoverSizeUsage(ctx, map[domain.RunID]string{"new": "large"}, restart); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckpointUsage(ctx, restart.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.RecoverSizeUsage(ctx, nil, restart.Add(24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	want := []usageRecord{
		{Version: 1, Held: &sizePeriod{"gone", "base", start, last}},
		{Version: 1, Held: &sizePeriod{"new", "large", restart, restart.Add(20 * time.Minute)}},
	}
	if got := readSizeUsage(t, db); !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected records after restart or disable: %+v", got)
	}
}

func TestSizeUsageRetriesAnInterruptedCheckpoint(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	start := time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC)
	held := map[domain.RunID]string{"a": "base", "b": "large"}
	if err := db.RecoverSizeUsage(ctx, held, start); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.ExecContext(ctx, `CREATE TRIGGER interrupt_checkpoint BEFORE UPDATE ON usage_size
		WHEN OLD.run='b' BEGIN SELECT RAISE(ABORT,'interrupted'); END`); err != nil {
		t.Fatal(err)
	}
	end := start.Add(2*time.Hour + 10*time.Minute)
	if err := db.CheckpointUsage(ctx, end); err == nil {
		t.Fatal("expected interrupted checkpoint")
	}
	if len(readSizeUsage(t, db)) != 0 {
		t.Fatal("partial checkpoint committed")
	}
	if _, err := db.db.ExecContext(ctx, "DROP TRIGGER interrupt_checkpoint"); err != nil {
		t.Fatal(err)
	}
	if err := db.CheckpointUsage(ctx, end); err != nil {
		t.Fatal(err)
	}
	corrected := end.Add(-time.Minute)
	if err := db.RecoverSizeUsage(ctx, held, corrected); err != nil {
		t.Fatal(err)
	}
	if len(held) != 2 {
		t.Fatal("recovery mutated its caller's inventory")
	}
	if err := db.inTx(ctx, func(tx *sql.Tx) error {
		return recordSizeChange(ctx, tx, "b", "large", "base", false, corrected)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.RecoverSizeUsage(ctx, nil, end.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	hour := start.Add(time.Hour)
	two := hour.Add(time.Hour)
	want := []usageRecord{
		{Version: 1, Held: &sizePeriod{"a", "base", start, hour}},
		{Version: 1, Held: &sizePeriod{"a", "base", hour, two}},
		{Version: 1, Held: &sizePeriod{"b", "large", start, hour}},
		{Version: 1, Held: &sizePeriod{"b", "large", hour, two}},
		{Version: 1, Held: &sizePeriod{"b", "large", two, end}},
		{Version: 1, Change: &sizeChange{"b", "large", "base", end}},
		{Version: 1, Held: &sizePeriod{"a", "base", two, end}},
	}
	if got := readSizeUsage(t, db); !reflect.DeepEqual(got, want) {
		b, _ := json.Marshal(got)
		t.Fatalf("unexpected size history after retry %s", b)
	}
}
