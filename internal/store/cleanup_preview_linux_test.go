package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestCleanupPreview(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	var ids []domain.RunID
	for range 8 {
		ids = append(ids, mustCreateRun(t, db, w.ID, m.ID, domain.RunCompleted).ID)
	}
	slices.Sort(ids)
	if _, err := db.db.Exec("UPDATE runs SET last_used_at=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("UPDATE runs SET last_used_at=1 WHERE id=?", ids[7]); err != nil {
		t.Fatal(err)
	}
	ok := CleanupEvidence{true, true, true, true, true}
	evidence := map[domain.RunID]CleanupEvidence{ids[0]: ok, ids[1]: ok, ids[7]: ok}
	for i := range 4 {
		e := ok
		*([]*bool{&e.HoldsClear, &e.Unpinned, &e.RecoverableElsewhere, &e.Published}[i]) = false
		evidence[ids[i+2]] = e
	}
	check := func(id domain.RunID) CleanupEvidence { return evidence[id] }
	p, err := db.PreviewCleanup(ctx, m.ID, 8, 0, check, nil)
	if err != nil || p.TargetMet || p.EstimatedBytesAfterGC != nil || !slices.Equal(p.Runs, []domain.RunID{ids[7], ids[0], ids[1]}) {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = db.PreviewCleanup(ctx, m.ID, 2, 0, check, nil)
	if err != nil || !p.TargetMet || !slices.Equal(p.Runs, []domain.RunID{ids[7], ids[0]}) {
		t.Fatalf("%+v %v", p, err)
	}
	delete(evidence, ids[7])
	for i, id := range ids[:2] {
		manifest := artifact.Digest{byte(i)}
		if _, err = db.db.Exec("INSERT INTO state_points(run_id,generation,captured_at,manifest,point) VALUES (?,1,1,?,?)", id, manifest[:], []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	estimate := func(context.Context, artifact.Digest) (map[artifact.Digest]int64, error) {
		return map[artifact.Digest]int64{{3}: 1_000_000_000}, nil
	}
	p, err = db.previewCleanup(ctx, m.ID, 0, 1, check, estimate)
	if err != nil || !p.TargetMet || !slices.Equal(p.Runs, ids[:2]) {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err = db.PreviewCleanup(ctx, m.ID, 0, 1, check, nil); !errors.Is(err, ErrCleanupUnavailable) {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("INSERT INTO run_holds VALUES (?, 'provider','test',1,0,1)", ids[1]); err != nil {
		t.Fatal(err)
	}
	p, err = db.previewCleanup(ctx, m.ID, 0, 1, check, estimate)
	if err != nil || p.TargetMet || !slices.Equal(p.Runs, ids[:1]) || *p.EstimatedBytesAfterGC != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err = db.db.Exec("UPDATE state_points SET kept=1 WHERE run_id=?", ids[0]); err != nil {
		t.Fatal(err)
	}
	p, err = db.PreviewCleanup(ctx, m.ID, 1, 0, check, nil)
	if err != nil || len(p.Runs) != 0 || p.TargetMet {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestCleanupPreviewSharedRecovery(t *testing.T) {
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
	check := func(domain.RunID) CleanupEvidence { return CleanupEvidence{true, true, true, true, true} }
	save := func(member domain.MemberID) artifact.Point {
		t.Helper()
		r := mustCreateRun(t, db, w.ID, member, domain.RunCompleted)
		p, captureErr := db.CaptureState(ctx, objects, artifact.Capture{Run: r.ID, At: time.Now()}, []string{"state"}, strings.NewReader("shared"))
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		return p
	}
	first := save(m.ID)
	sizes, err := objects.RecoverySizes(ctx, first.Manifest)
	if err != nil || len(sizes) != 2 {
		t.Fatalf("object count %d: %v", len(sizes), err)
	}
	preview := func(want int64) {
		t.Helper()
		p, previewErr := db.PreviewCleanup(ctx, m.ID, 1, 0, check, objects)
		if previewErr != nil || !p.TargetMet || !slices.Equal(p.Runs, []domain.RunID{first.Run}) || p.EstimatedBytesAfterGC == nil || *p.EstimatedBytesAfterGC != want {
			t.Fatalf("preview %+v, want %d bytes: %v", p, want, previewErr)
		}
	}
	preview(sizes[first.Manifest] + sizes[first.Disk])
	other := save(mustCreateMember(t, db).ID)
	preview(sizes[first.Manifest])
	if err = db.DeleteRun(ctx, other.Run); err != nil {
		t.Fatal(err)
	}
	preview(sizes[first.Manifest] + sizes[first.Disk])
	if err = db.KeepStatePoints(ctx, first.Run, first.Manifest); err != nil {
		t.Fatal(err)
	}
	p, err := db.PreviewCleanup(ctx, m.ID, 0, 1, check, objects)
	if err != nil || len(p.Runs) != 0 || p.TargetMet {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestCleanupPreviewAfterChildDeletion(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	parent := mustCreateRun(t, db, w.ID, m.ID, domain.RunCompleted)
	child := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	_, _, err := db.ReserveChild(ctx, &domain.ChildReservation{RunID: child.ID, ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID),
		WorkspaceID: w.ID, OwnerID: m.ID, AccountID: m.ID, Harness: "claude", Mode: domain.LaunchTUI, Purpose: "child", Task: "child", IdempotencyKey: "child", RequestHash: "child"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(domain.RunID) CleanupEvidence { return CleanupEvidence{true, true, true, true, true} }
	preview := func(want ...domain.RunID) {
		t.Helper()
		p, previewErr := db.PreviewCleanup(ctx, m.ID, 1, 0, check, nil)
		if previewErr != nil || !slices.Equal(p.Runs, want) {
			t.Fatalf("got %v, want %v: %v", p.Runs, want, previewErr)
		}
	}
	preview()
	if err = db.SetChildState(ctx, child.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
		t.Fatal(err)
	}
	preview()
	if err = db.DeleteRun(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	preview(parent.ID)
}
