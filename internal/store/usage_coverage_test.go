package store

import (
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
	for _, kind := range []string{"missing", "partial", "early", "tail", "unobserved", "late start", "duplicate", "recovery", "projection", "lost record", "reversed", "short checkpoint"} {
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
			if kind != "short checkpoint" {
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
