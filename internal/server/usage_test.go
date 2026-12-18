package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
	u.changed(store.AwakeChange{Run: run.ID, Member: admin.ID, From: "none", To: "awake", Cause: "start", At: time.Now().Add(-time.Minute)})
	u.changed(store.AwakeChange{Run: run.ID, Member: admin.ID, From: "awake", To: "none", Cause: "end", At: time.Now()})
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
	for _, private := range []string{string(run.ID), string(admin.ID), string(ws.ID), run.Task, admin.DisplayName} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatalf("identifier in usage response: %s", w.Body)
		}
	}
}
