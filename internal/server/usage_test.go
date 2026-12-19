package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

func TestUsageReportAndDisk(t *testing.T) {
	s, dir, admin, ws := newWorkspaceDeletionServer(t)
	if s.usage != nil {
		t.Fatal("usage enabled by default")
	}
	ctx := t.Context()
	for _, login := range []string{"one@example.test", "two@example.test"} {
		if err := s.db.CreateMember(ctx, &domain.Member{DisplayName: login, TailnetLogin: login, Role: domain.RoleSuperAdmin}); err != nil {
			t.Fatal(err)
		}
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: admin.ID, Task: "private-task", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := s.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	u := usageMeter{dir: dir, db: s.db}
	now := time.Now()
	if err := s.db.RecordSizeHeld(ctx, run.ID, "private-size", now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	u.changed(store.AwakeChange{Run: run.ID, Member: admin.ID, From: "none", To: "awake", Cause: "wake", At: now.Add(-time.Minute)})
	// A checkpoint must flush a pending pause even when a full hour at a size is due.
	u.pending = append(u.pending, store.AwakeChange{Run: run.ID, Member: admin.ID, From: "awake", To: "asleep", Cause: "pause", At: now})
	if err := u.checkpoint(ctx); err != nil || len(u.pending) != 0 {
		t.Fatalf("checkpoint left %d pending changes: %v", len(u.pending), err)
	}
	rt := sizedRuntime{sizes: map[string]uint64{string(run.ID): 1_500_000_000, "terminal:one": 999, "unknown": 999}}
	if err := u.sample(ctx, rt); err != nil {
		t.Fatal(err)
	}
	rt.sizes = nil
	if err := u.sample(ctx, rt); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	u.report(w, httptest.NewRequest("GET", "/v1/usage", nil))
	var report struct {
		Version int
		Rows    []store.UsageTotal
	}
	if err := json.Unmarshal(w.Body.Bytes(), &report); err != nil || report.Version != 1 || len(report.Rows) == 0 {
		t.Fatalf("report %s: %v", w.Body, err)
	}
	var hours float64
	for _, row := range report.Rows {
		hours += row.AwakeSessionHours
	}
	last := report.Rows[len(report.Rows)-1]
	if last.Builders != 3 || last.SessionGBDays != 1.5 || last.ControllerGBDays <= 0 || last.DiskReadings != 1 || hours < 1.0/60 || hours > 2.0/60 {
		t.Fatalf("usage: %s", w.Body)
	}
	for _, private := range []string{string(run.ID), string(admin.ID), string(ws.ID), run.Task, admin.DisplayName, "private-size", "size_period"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("identifier in usage response: %s", w.Body)
		}
	}
}

func TestUsageCappedReading(t *testing.T) {
	s, dir, _, _ := newWorkspaceDeletionServer(t)
	ctx := t.Context()
	deep := filepath.Join(dir, "scratch", "deep", strings.Repeat("d/", disk.SessionDepth+2))
	if err := os.MkdirAll(deep, 0o700); err != nil {
		t.Fatal(err)
	}
	u := usageMeter{dir: dir, db: s.db}
	before := time.Now()
	if err := u.sample(ctx, sizedRuntime{}); err != nil {
		t.Fatal(err)
	}
	if due, err := s.db.UsageDiskDue(ctx, before); err != nil || due {
		t.Fatalf("capped reading due again: %v, error %v", due, err)
	}
	// A small team's completed week must carry the partial flag too.
	rows, err := s.db.UsageTotals(ctx, before.AddDate(0, 0, 8))
	if err != nil || len(rows) != 1 || rows[0].Period != "week" || rows[0].PartialDiskReadings != 1 || rows[0].DiskReadings != 0 || rows[0].ControllerGBDays <= 0 {
		t.Fatalf("partial reading: %+v, error %v", rows, err)
	}
}

func TestUsageDiskRetry(t *testing.T) {
	var delay time.Duration
	for _, minutes := range []time.Duration{5, 10, 20, 40, 60, 60} {
		delay = usageRetryDelay(delay)
		if delay != minutes*time.Minute {
			t.Fatalf("retry after %s, want %d minutes", delay, minutes)
		}
	}
}
