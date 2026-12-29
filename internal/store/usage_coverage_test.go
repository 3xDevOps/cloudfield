package store

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// Fixtures supply the observation independently of the daily projection.
func fixtureObservation(t *testing.T, d *DB, start, end time.Time) UsageObservation {
	t.Helper()
	o := UsageObservation{Start: start, Through: end}
	var digest []byte
	if err := d.db.QueryRow("SELECT id,digest FROM usage_v1 ORDER BY id DESC LIMIT 1").Scan(&o.LastID, &digest); err != nil {
		t.Fatal(err)
	}
	copy(o.Digest[:], digest)
	return o
}

func TestUsageCoverageMonth(t *testing.T) {
	d := usageTeam(t, 1)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	first := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := first.AddDate(0, 1, 0)
	start := first.Add(usageDay - 400000001)
	for i := 0; i < 30; i++ {
		day := first.Add(time.Duration(i) * usageDay)
		if i == 0 {
			check(d.RecordAwake(ctx, AwakeChange{Run: "one", Member: "owner", To: "awake", Cause: "launch", At: start.Add(-time.Second)}))
		}
		for range 2 {
			check(d.RecordUsageDisk(ctx, UsageDisk{At: day.Add(usageDay - 1), Controller: 123, Sessions: uint64(i)}))
		}
		if i == 0 {
			check(d.RecordAwake(ctx, AwakeChange{Run: "one", From: "awake", Cause: "stop", At: first.Add(usageDay + 600000000)}))
		}
	}
	check(d.RecordUsageDisk(ctx, UsageDisk{At: end}))
	obs := fixtureObservation(t, d, start, end)
	var total int64
	for i := 0; i < 30; i++ {
		day := first.Add(time.Duration(i) * usageDay)
		if i == 0 {
			day = start
		}
		midnight := day.Truncate(usageDay).Add(usageDay)
		got, err := d.ReadClosedUsage(ctx, day, midnight, obs)
		check(err)
		again, err := d.ReadClosedUsage(ctx, day, midnight, obs)
		check(err)
		want := map[int]int64{0: 400000001, 1: 600000000}[i]
		if got != again || got.SessionNS != want || got.Disk.Controller != 123 || got.Disk.Sessions != uint64(i) {
			t.Fatalf("day %d: %+v", i, got)
		}
		total += got.SessionNS
	}
	if total != 1000000001 {
		t.Fatal(total)
	}
}

func TestUsageCoverageHolds(t *testing.T) {
	for _, kind := range []string{
		"missing", "partial", "early", "at end", "missing controller", "missing sessions",
		"tail", "unobserved", "late start", "duplicate", "recovery", "discovery", "projection", "lost record",
		"reversed", "short checkpoint", "false idle", "unprojected session", "digest",
	} {
		t.Run(kind, func(t *testing.T) {
			d := usageTeam(t, 1)
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			start := time.Date(2026, 11, 1, 1, 0, 0, 1, time.UTC)
			end := start.Add(time.Hour)
			check(d.RecordAwake(ctx, AwakeChange{Run: "one", Member: "owner", To: "awake", Cause: "launch", At: start.Add(-time.Second)}))
			disk := UsageDisk{At: start, Partial: kind == "partial"}
			if kind == "early" {
				disk.At = start.Add(-1)
			} else if kind == "at end" {
				disk.At = end
			}
			if kind != "missing" {
				check(d.RecordUsageDisk(ctx, disk))
			}
			if kind == "duplicate" {
				check(d.inTx(ctx, func(tx *sql.Tx) error { return appendUsage(ctx, tx, usageRecord{Version: 1, Disk: &disk}) }))
			}
			if kind == "recovery" {
				check(d.RecordAwake(ctx, AwakeChange{Run: "one", From: "awake", Cause: "recovery", At: end}))
			}
			if kind == "discovery" {
				check(d.RecordAwake(ctx, AwakeChange{Run: "two", Member: "owner", To: "awake", Cause: "recovery", At: start.Add(time.Minute)}))
			}
			if kind == "unprojected session" {
				check(d.RecordAwake(ctx, AwakeChange{Run: "one", From: "awake", Cause: "stop", At: start.Add(1)}))
			}
			if kind != "short checkpoint" && kind != "false idle" {
				check(d.CheckpointUsage(ctx, end))
			}
			obs := fixtureObservation(t, d, start, end)
			switch kind {
			case "tail":
				obs.Through = end.Add(-1)
			case "unobserved":
				obs = UsageObservation{}
			case "late start":
				obs.Start = start.Add(1)
			case "digest":
				obs.Digest[0] ^= 1
			case "false idle":
				_, err := d.db.Exec("UPDATE usage_daily SET awake=0")
				check(err)
			case "unprojected session":
				_, err := d.db.Exec("UPDATE usage_daily SET through=?,session_ns=?", start.UnixNano(), int64(time.Second))
				check(err)
			case "missing controller":
				_, err := d.db.Exec("UPDATE usage_daily SET controller_bytes=NULL")
				check(err)
			case "missing sessions":
				_, err := d.db.Exec("UPDATE usage_daily SET session_bytes=NULL")
				check(err)
			case "projection":
				_, err := d.db.Exec("UPDATE usage_daily SET session_ns=session_ns+1")
				check(err)
			case "lost record":
				_, err := d.db.Exec("DELETE FROM usage_v1 WHERE id=1")
				check(err)
			case "reversed":
				start, end = end, start
			}
			got, err := d.ReadClosedUsage(ctx, start, end, obs)
			if err != ErrUsageIncomplete || got != (ClosedUsage{}) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestUsageCoveragePartialDay(t *testing.T) {
	ctx := t.Context()
	d := usageTeam(t, 1)
	start := time.Date(2026, 11, 1, 1, 0, 0, 1, time.UTC)
	end := start.Add(time.Second)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(d.RecordUsageDisk(ctx, UsageDisk{At: start}))
	before := fixtureObservation(t, d, start, end)
	for _, at := range []time.Time{start, end} {
		check(d.RecordAwake(ctx, AwakeChange{Run: "one", Member: "owner", To: "awake", Cause: "launch", At: at}))
		check(d.RecordAwake(ctx, AwakeChange{Run: "one", From: "awake", Cause: "stop", At: at.Add(749999999)}))
	}
	obs := fixtureObservation(t, d, start, end)
	if _, err := d.ReadClosedUsage(ctx, start, end, before); err != ErrUsageIncomplete {
		t.Fatal(err)
	}
	obs.LastID = 3
	var digest []byte
	check(d.db.QueryRow("SELECT digest FROM usage_v1 WHERE id=3").Scan(&digest))
	copy(obs.Digest[:], digest)
	got, err := d.ReadClosedUsage(ctx, start, end, obs)
	check(err)
	if got.SessionNS != 749999999 {
		t.Fatal(got.SessionNS)
	}
}

func TestUsageCoverageIdleTail(t *testing.T) {
	d := usageTeam(t, 1)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	end := start.Add(usageDay)
	disk := UsageDisk{At: start.Add(time.Hour)}
	check(d.RecordUsageDisk(ctx, disk))
	check(d.CheckpointUsage(ctx, end))
	idle := fixtureObservation(t, d, start, end)
	want := ClosedUsage{Start: start, End: end, Disk: disk}
	if got, err := d.ReadClosedUsage(ctx, start, end, idle); err != nil || got != want {
		t.Fatalf("observed zero: %+v, %v", got, err)
	}

	check(d.RecordAwake(ctx, AwakeChange{Run: "one", Member: "owner", To: "awake", Cause: "launch", At: end.Add(-2)}))
	check(d.RecordAwake(ctx, AwakeChange{Run: "one", From: "awake", Cause: "stop", At: end.Add(-1)}))
	check(d.CheckpointUsage(ctx, end))
	if got, err := d.ReadClosedUsage(ctx, start, end, idle); err != ErrUsageIncomplete || got != (ClosedUsage{}) {
		t.Fatalf("unobserved change: %+v, %v", got, err)
	}
	obs := fixtureObservation(t, d, start, end)
	want.SessionNS = 1
	for range 2 {
		if got, err := d.ReadClosedUsage(ctx, start, end, obs); err != nil || got != want {
			t.Fatalf("idle after stop: %+v, %v", got, err)
		}
		check(d.RecordUsageDisk(ctx, UsageDisk{At: end, Controller: 1, Sessions: 2}))
	}
}

func TestUsageCoverageReplayAcrossMidnight(t *testing.T) {
	d := usageTeam(t, 1)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	end := time.Date(2026, 12, 1, 5, 30, 0, 0, time.FixedZone("east", 5*3600+1800))
	start := end.Add(-time.Second)
	check(d.RecordAwake(ctx, AwakeChange{Run: "one", Member: "owner", To: "awake", Cause: "launch", At: start.Add(-1)}))
	check(d.RecordUsageDisk(ctx, UsageDisk{At: start, Controller: 123, Sessions: 456}))
	check(d.RecordAwake(ctx, AwakeChange{Run: "two", Member: "owner", To: "awake", Cause: "launch", At: end.Add(-1)}))
	check(d.CheckpointUsage(ctx, end))
	obs := fixtureObservation(t, d, start, end)
	want := ClosedUsage{Start: start.UTC(), End: end.UTC(), SessionNS: 1_000_000_001,
		Disk: UsageDisk{At: start.UTC(), Controller: 123, Sessions: 456}}
	if got, err := d.ReadClosedUsage(ctx, start, end, obs); err != nil || got != want {
		t.Fatalf("before next day: %+v, %v", got, err)
	}

	// The next day's disk write can win the lock ahead of an earlier transition.
	check(d.RecordUsageDisk(ctx, UsageDisk{At: end.Add(2)}))
	check(d.RecordAwake(ctx, AwakeChange{Run: "one", From: "awake", Cause: "stop", At: end.Add(1)}))
	check(d.CheckpointUsage(ctx, end.Add(usageDay)))
	if got, err := d.ReadClosedUsage(ctx, start, end, obs); err != nil || got != want {
		t.Fatalf("replay: %+v, %v", got, err)
	}
	next := fixtureObservation(t, d, end, end.Add(usageDay))
	if got, err := d.ReadClosedUsage(ctx, next.Start, next.Through, next); err != ErrUsageIncomplete || got != (ClosedUsage{}) {
		t.Fatalf("out of order: %+v, %v", got, err)
	}

	disk := UsageDisk{At: next.Through.UTC(), Controller: 789, Sessions: 321}
	check(d.RecordUsageDisk(ctx, disk))
	check(d.CheckpointUsage(ctx, disk.At.Add(usageDay)))
	later := fixtureObservation(t, d, disk.At, disk.At.Add(usageDay))
	want = ClosedUsage{Start: later.Start, End: later.Through, SessionNS: int64(usageDay), Disk: disk}
	if got, err := d.ReadClosedUsage(ctx, later.Start, later.Through, later); err != nil || got != want {
		t.Fatalf("survivor the following day: %+v, %v", got, err)
	}

	check(d.RecordAwake(ctx, AwakeChange{Run: "two", From: "awake", Cause: "stop", At: end.Add(-1)}))
	if got, err := d.ReadClosedUsage(ctx, start, end, obs); err != ErrUsageIncomplete || got != (ClosedUsage{}) {
		t.Fatalf("late event in observed day: %+v, %v", got, err)
	}
	check(d.RecordAwake(ctx, AwakeChange{Run: "two", Member: "owner", To: "awake", Cause: "launch", At: end.Add(-1)}))
	later = fixtureObservation(t, d, later.Start, later.Through)
	if got, err := d.ReadClosedUsage(ctx, later.Start, later.Through, later); err != ErrUsageIncomplete || got != (ClosedUsage{}) {
		t.Fatalf("backdated pair after midnight: %+v, %v", got, err)
	}
}

func TestUsageCoverageWhileWriting(t *testing.T) {
	d := usageTeam(t, 1)
	ctx := t.Context()
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	disk := UsageDisk{At: start, Controller: 123, Sessions: 456}
	if err := d.RecordUsageDisk(ctx, disk); err != nil {
		t.Fatal(err)
	}
	obs := fixtureObservation(t, d, start, start.Add(usageDay))
	writer, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writer.Rollback() }()
	if _, err = writer.ExecContext(ctx, "UPDATE usage_daily SET controller_bytes=0"); err != nil {
		t.Fatal(err)
	}

	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	want := ClosedUsage{Start: obs.Start, End: obs.Through, Disk: disk}
	if got, err := d.ReadClosedUsage(read, obs.Start, obs.Through, obs); err != nil || got != want {
		t.Fatalf("read committed sample while writing: %+v, %v", got, err)
	}
}
