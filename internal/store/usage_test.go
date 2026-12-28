package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func usageTeam(t *testing.T, n int) *DB {
	t.Helper()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	for i := 0; i < n; i++ {
		m := mustCreateMember(t, db)
		if err := db.GrantWorkspace(t.Context(), ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestUsageTransitions(t *testing.T) {
	db := usageTeam(t, 3)
	ctx := t.Context()
	midnight := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	changes := []AwakeChange{
		{"lead", "owner", "none", "awake", "start", midnight.Add(-time.Hour)},
		{"helper", "owner", "none", "awake", "start", midnight.Add(-30 * time.Minute)},
		{"lead", "owner", "awake", "asleep", "sleep", midnight.Add(15 * time.Minute)},
		{"lead", "owner", "asleep", "awake", "wake", midnight.Add(30 * time.Minute)},
		{"helper", "owner", "awake", "none", "end", midnight.Add(time.Hour)},
	}
	for _, c := range changes {
		for range 2 {
			if err := db.RecordAwake(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	open, err := db.UsageAwake(ctx)
	if err != nil || len(open) != 1 || open["lead"] != "owner" {
		t.Fatalf("open %v: %v", open, err)
	}
	got, err := db.UsageTotals(ctx, midnight.Add(2*time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("totals %v: %v", got, err)
	}
	if got[0].AwakeSessionHours != 1.5 || got[1].AwakeSessionHours != 2.75 || got[0].PeakAwake != 2 || got[1].PeakAwake != 2 || got[1].Builders != 3 {
		t.Fatalf("daily totals %+v", got)
	}

	rows, err := db.db.QueryContext(ctx, `SELECT record,digest FROM usage_v1 ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var previous []byte
	for _, want := range changes {
		var body, digest []byte
		if !rows.Next() {
			t.Fatalf("missing %v: %v", want, rows.Err())
		}
		if err = rows.Scan(&body, &digest); err != nil {
			t.Fatal(err)
		}
		var record usageRecord
		if err = json.Unmarshal(body, &record); err != nil || record.Version != 1 || record.Awake == nil || *record.Awake != want {
			t.Fatalf("record %s: %v", body, err)
		}
		hash := sha256.Sum256(append(previous, body...))
		if !bytes.Equal(hash[:], digest) {
			t.Fatal("broken record chain")
		}
		previous = digest
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("unexpected record or row error: %v", rows.Err())
	}
}

func TestUsageDiskMonth(t *testing.T) {
	db := usageTeam(t, 3)
	ctx := t.Context()
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	var expected uint64
	for i := range 30 {
		at := start.AddDate(0, 0, i)
		disk := UsageDisk{At: at, Controller: 1_234_567_890, Sessions: uint64(i) * 500_000_000}
		expected += disk.Controller + disk.Sessions
		if err := db.RecordUsageDisk(ctx, disk); err != nil {
			t.Fatal(err)
		}
		if due, err := db.UsageDiskDue(ctx, at); err != nil || due {
			t.Fatalf("day %d due %v: %v", i, due, err)
		}
		if err := db.RecordUsageDisk(ctx, UsageDisk{At: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.UsageTotals(ctx, start.AddDate(0, 1, 0))
	if err != nil || len(rows) != 30 {
		t.Fatalf("days %v: %v", rows, err)
	}
	var month float64
	for _, row := range rows {
		if row.Period != "day" || row.DiskReadings != 1 {
			t.Fatalf("day %+v", row)
		}
		month += row.ControllerGBDays + row.SessionGBDays
	}
	t.Logf("daily sum %.9f GB-days, independent bytes %d", month, expected)
	if math.Abs(month-float64(expected)/1e9) > 1e-9 {
		t.Fatalf("month %.12f GB-days", month)
	}
}

func TestUsageSmallTeam(t *testing.T) {
	db := usageTeam(t, 2)
	ctx := t.Context()
	outsider := mustCreateTeammate(t, db)
	ws := mustCreateWorkspace(t, db)
	for _, m := range []*domain.Member{
		{DisplayName: "Viewer", TailnetLogin: "viewer@example.test", Role: domain.RoleViewer},
		{DisplayName: "Pending", TailnetLogin: "pending@example.test", Role: domain.RoleCollaborator, Pending: true},
	} {
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if err := db.GrantWorkspace(ctx, ws.ID, m.ID, ""); err != nil {
			t.Fatal(err)
		}
	}
	monday := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	for i := range 7 {
		if err := db.RecordUsageDisk(ctx, UsageDisk{At: monday.AddDate(0, 0, i), Controller: 2e9, Sessions: 500e6}); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.UsageTotals(ctx, monday.AddDate(0, 0, 6)); err != nil || len(got) != 0 {
		t.Fatalf("partial week %v: %v", got, err)
	}
	if err := db.GrantWorkspace(ctx, ws.ID, outsider.ID, ""); err != nil {
		t.Fatal(err)
	}
	next := monday.AddDate(0, 0, 7)
	if err := db.RecordUsageDisk(ctx, UsageDisk{At: next, Controller: 1e9}); err != nil {
		t.Fatal(err)
	}
	got, err := db.UsageTotals(ctx, next)
	want := UsageTotal{Period: "week", Start: "2026-12-14", Builders: 2, ControllerGBDays: 14, SessionGBDays: 3.5, DiskReadings: 7}
	if err != nil || len(got) != 2 || got[0] != want || got[1].Period != "day" {
		t.Fatalf("after adding a builder %+v: %v", got, err)
	}
}

func TestUsageRollback(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	if _, err := db.db.Exec(`CREATE TRIGGER reject_usage BEFORE INSERT ON usage_daily BEGIN SELECT RAISE(ABORT,'busy'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordAwake(ctx, AwakeChange{Run: "run", Member: "member", From: "none", To: "awake", Cause: "start", At: time.Now()}); err == nil {
		t.Fatal("write succeeded")
	}
	var count int
	if err := db.db.QueryRow(`SELECT (SELECT count(*) FROM usage_v1)+(SELECT count(*) FROM usage_awake)`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial writes %d: %v", count, err)
	}
}

func TestUsageOpenAcrossMissingReadings(t *testing.T) {
	db := usageTeam(t, 3)
	ctx := t.Context()
	midnight := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	if err := db.RecordAwake(ctx, AwakeChange{Run: "one", Member: "owner", From: "none", To: "awake", Cause: "start", At: midnight.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	now := midnight.Add(25 * time.Hour)
	before, err := db.UsageTotals(ctx, now)
	if err != nil || len(before) != 3 || before[0].AwakeSessionHours != 1 || before[1].AwakeSessionHours != 24 || before[2].AwakeSessionHours != 1 || before[1].DiskReadings != 0 {
		t.Fatalf("open across midnight %+v: %v", before, err)
	}
	if err = db.RecordAwake(ctx, AwakeChange{Run: "one", Member: "owner", From: "awake", To: "none", Cause: "end", At: now}); err != nil {
		t.Fatal(err)
	}
	after, err := db.UsageTotals(ctx, now.Add(time.Hour))
	if err != nil || !slices.Equal(after, before) {
		t.Fatalf("closed interval changed the report %+v: %v", after, err)
	}
}

func TestUsageSessionOwner(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	owner := mustCreateMember(t, db)
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, owner.ID, domain.RunRunning)
	if err := db.RecordAwake(ctx, AwakeChange{Run: run.ID, Member: "home", From: "asleep", To: "awake", Cause: "resumed", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.UsageAwake(ctx); err != nil || got[run.ID] != owner.ID {
		t.Fatalf("awake sessions: %v, %v", got, err)
	}
}

func TestUsageBuildersAcrossWeeks(t *testing.T) {
	db := usageTeam(t, 2)
	ctx := t.Context()
	ws := mustCreateWorkspace(t, db)
	member := mustCreateTeammate(t, db)
	if err := db.GrantWorkspace(ctx, ws.ID, member.ID, ""); err != nil {
		t.Fatal(err)
	}
	monday := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	if err := db.RecordAwake(ctx, AwakeChange{"a", member.ID, "none", "awake", "start", monday.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := db.RevokeWorkspaceGrant(ctx, ws.ID, member.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.RecordAwake(ctx, AwakeChange{"a", member.ID, "awake", "none", "end", monday.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := db.GrantWorkspace(ctx, ws.ID, member.ID, ""); err != nil {
		t.Fatal(err)
	}
	got, err := db.UsageTotals(ctx, monday.AddDate(0, 0, 7))
	want := []UsageTotal{
		{Start: "2026-12-13", Period: "day", Builders: 3, PeakAwake: 1, AwakeSessionHours: 1},
		{Start: "2026-12-14", Period: "week", Builders: 2, PeakAwake: 1, AwakeSessionHours: 1},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("after rejoining: %+v, want %+v: %v", got, want, err)
	}
}

func TestUsageRecoveryGap(t *testing.T) {
	for _, cause := range []string{"recovery", "recording disabled"} {
		t.Run(cause, func(t *testing.T) {
			db := usageTeam(t, 3)
			ctx := t.Context()
			last := time.Date(2026, 12, 15, 23, 0, 0, 0, time.UTC)
			start := last.Add(-time.Hour)
			restart := last.Add(2 * time.Hour)
			record := func(c AwakeChange) {
				t.Helper()
				if err := db.RecordAwake(ctx, c); err != nil {
					t.Fatal(err)
				}
			}
			for _, id := range []domain.RunID{"gone", "survivor"} {
				record(AwakeChange{id, "owner", "none", "awake", "start", start})
			}
			if err := db.CheckpointUsage(ctx, last); err != nil {
				t.Fatal(err)
			}
			record(AwakeChange{"gone", "owner", "awake", "none", cause, restart})
			wantTimes := []time.Time{start, start, last}
			want := []float64{2}
			if cause == "recovery" {
				record(AwakeChange{"new", "owner", "none", "awake", cause, restart})
				wantTimes = append(wantTimes, restart)
				want = []float64{3, 3}
			} else {
				record(AwakeChange{"survivor", "owner", "awake", "none", cause, restart})
				wantTimes = append(wantTimes, last)
			}
			totals, err := db.UsageTotals(ctx, restart.Add(time.Hour))
			if err != nil || len(totals) != len(want) {
				t.Fatalf("totals %+v: %v", totals, err)
			}
			for i, hours := range want {
				if totals[i].AwakeSessionHours != hours || totals[i].PeakAwake != 2 {
					t.Fatalf("day %d: %+v, want %v hours and peak 2", i, totals[i], hours)
				}
			}
			rows, err := db.db.QueryContext(ctx, `SELECT record FROM usage_v1 ORDER BY id`)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rows.Close() }()
			for _, at := range wantTimes {
				var body []byte
				var r usageRecord
				if !rows.Next() || rows.Scan(&body) != nil || json.Unmarshal(body, &r) != nil || r.Awake == nil || !r.Awake.At.Equal(at) {
					t.Fatalf("record %s, want time %s", body, at)
				}
			}
			if rows.Next() || rows.Err() != nil {
				t.Fatalf("unexpected record or row error: %v", rows.Err())
			}
		})
	}
}
