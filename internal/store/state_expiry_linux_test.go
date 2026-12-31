package store

import (
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestOnlyAnUnusedFinishedSessionExpires(t *testing.T) {
	t.Parallel()
	before := time.Now().Add(-90 * 24 * time.Hour)
	for name, change := range map[string]string{
		"":                       "",
		"open":                   "UPDATE runs SET status='needs_attention' WHERE id=?",
		"used since":             "UPDATE runs SET last_used_at=unixepoch()*1000000000 WHERE id=?",
		"ended since":            "UPDATE runs SET finished_at=unixepoch()*1000000000 WHERE id=?",
		"protected":              "UPDATE runs SET protected=1 WHERE id=?",
		"held for its owner":     "UPDATE runs SET held_for_owner_at=1 WHERE id=?",
		"adoption needed":        "UPDATE runs SET adoption_needed=1 WHERE id=?",
		"on a machine":           "UPDATE runs SET machine='workers:none' WHERE id=?",
		"spare":                  "UPDATE runs SET spare=1 WHERE id=?",
		"held by the operator":   "INSERT INTO run_holds VALUES (?,'provider','test',1,0,1)",
		"unpublished work":       "INSERT INTO run_publish_refusals (run_id,repo_key,workspace_id,branch,refused_tip,head,size,whole,bound,outcome,updated_at) VALUES (?,'k','w','b','t','h',1,0,1,'refused',1)",
		"kept point":             "UPDATE state_points SET kept=1 WHERE run_id=?",
		"parked checkout":        "INSERT INTO parked_checkouts (run_id,checkout,manifest,park) VALUES (?,'c',zeroblob(32),'{}')",
		"moving from a machine":  "INSERT INTO run_transfers VALUES (?,'host',1,'{}','','restoring',1)",
		"moved from one earlier": "INSERT INTO run_transfers VALUES (?,'host',1,'{}','','done',1)",
		"queued child":           "queued",
		"live child":             "started",
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db := openTestDB(t)
			w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
			run := mustCreateRun(t, db, w.ID, m.ID, domain.RunCompleted)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := db.db.Exec(query, args...); err != nil {
					t.Fatal(err)
				}
			}
			old := before.Add(-time.Hour).UnixNano()
			exec("UPDATE runs SET created_at=?, last_used_at=?, finished_at=?, status_changed_at=?, harness_session_id='c1' WHERE id=?", old, old, old, old, run.ID)
			exec("INSERT INTO state_points (run_id,generation,captured_at,manifest,point) VALUES (?,1,1,zeroblob(32),'{}')", run.ID)
			switch {
			case strings.Contains(change, "run_transfers"):
				exec("PRAGMA foreign_keys=0")
				exec(change, run.ID)
			case change == "queued", change == "started":
				child := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
				if _, _, err := db.ReserveChild(ctx, &domain.ChildReservation{RunID: child.ID, ParentRunID: run.ID, RootRunID: run.ID, TreeKey: string(run.ID),
					WorkspaceID: w.ID, OwnerID: m.ID, AccountID: m.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "child", Task: "child", IdempotencyKey: "child", RequestHash: "child"}); err != nil {
					t.Fatal(err)
				}
				exec("UPDATE run_children SET state=? WHERE run_id=?", change, child.ID)
			case change != "":
				exec(change, run.ID)
			}
			want := name == "" || name == "moved from one earlier"
			listed, err := db.UnusedRuns(ctx, before)
			if err != nil || (len(listed) == 1) != want || want && (listed[0].ID != run.ID || !listed[0].Points) {
				t.Fatalf("listed %+v, %v; want it listed: %t", listed, err, want)
			}
			conversation, expired, err := db.ExpireRunState(ctx, run.ID, before, true)
			if err != nil || expired != want || (conversation == "c1") != want {
				t.Fatalf("expired %t with conversation %q, %v; want %t", expired, conversation, err, want)
			}
			var points int
			var recorded string
			if err = db.db.QueryRow("SELECT (SELECT COUNT(*) FROM state_points WHERE run_id=r.id), harness_session_id FROM runs r WHERE id=?", run.ID).Scan(&points, &recorded); err != nil ||
				(points == 0) != want || (recorded == "") != want {
				t.Fatalf("%d points and conversation %q left, %v", points, recorded, err)
			}
		})
	}
}

func TestExpiryKeepsBlocksAnotherSessionShares(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := OpenDurable(t.TempDir() + "/sessions.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	save := func(content string) artifact.Point {
		t.Helper()
		r := mustCreateRun(t, db, w.ID, m.ID, domain.RunCompleted)
		p, captureErr := db.CaptureState(ctx, objects, artifact.Capture{Run: r.ID, At: time.Now()}, []string{"state"}, strings.NewReader(content))
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		return p
	}
	shared, alone, live := save("shared"), save("alone"), save("shared")
	before := time.Now().Add(time.Hour)
	for _, p := range []artifact.Point{shared, alone} {
		if _, expired, expireErr := db.ExpireRunState(ctx, p.Run, before, false); expireErr != nil || !expired {
			t.Fatalf("expired %t, %v", expired, expireErr)
		}
	}
	for day := range 3 {
		if err = objects.Sweep(ctx, time.Now().Add(time.Duration(day)*25*time.Hour), db.RecoveryManifests); err != nil {
			t.Fatal(err)
		}
	}
	if err = objects.CheckState(ctx, live); err != nil {
		t.Errorf("the other session's point: %v", err)
	}
	if err = objects.CheckState(ctx, alone); err == nil {
		t.Error("blocks only the expired session used are still there")
	}
}
