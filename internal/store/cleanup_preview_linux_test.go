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
	p, err = db.previewCleanup(ctx, m.ID, 0, 1_000_000_000, check, estimate)
	if err != nil || !p.TargetMet || !slices.Equal(p.Runs, ids[:2]) {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = db.previewCleanup(ctx, m.ID, 0, 1_000_000_001, check, estimate)
	if err != nil || p.TargetMet || p.EstimatedBytesAfterGC == nil || *p.EstimatedBytesAfterGC != 1_000_000_000 {
		t.Fatalf("target above shared size: %+v, %v", p, err)
	}
	if _, err = db.PreviewCleanup(ctx, m.ID, 0, 1_000_000_000, check, nil); !errors.Is(err, ErrCleanupUnavailable) {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("INSERT INTO run_holds VALUES (?, 'provider','test',1,0,1)", ids[1]); err != nil {
		t.Fatal(err)
	}
	p, err = db.previewCleanup(ctx, m.ID, 0, 1_000_000_000, check, estimate)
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
	// A draft can hold the same block independently of its editor's session.
	if _, err = db.db.ExecContext(ctx, "CREATE TABLE draft_points(point BLOB NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.ExecContext(ctx, `INSERT INTO draft_points VALUES (json_object('Point',json_object('Manifest',hex(?))))`, other.Manifest[:]); err != nil {
		t.Fatal(err)
	}
	preview(sizes[first.Manifest])
	if err = db.KeepStatePoints(ctx, first.Run, first.Manifest); err != nil {
		t.Fatal(err)
	}
	p, err := db.PreviewCleanup(ctx, m.ID, 0, 1_000_000_000, check, objects)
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

func TestCleanupReview(t *testing.T) {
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
	allowed := CleanupEvidence{true, true, true, true, true}
	check := func(domain.RunID) CleanupEvidence { return allowed }
	save := func(owner domain.MemberID) artifact.Point {
		t.Helper()
		r := mustCreateRun(t, db, w.ID, owner, domain.RunCompleted)
		p, captureErr := db.CaptureState(ctx, objects, artifact.Capture{Run: r.ID, At: time.Now()}, []string{"state"}, strings.NewReader("shared"))
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		return p
	}
	a, b := save(m.ID), save(m.ID)
	p, err := db.PreviewCleanup(ctx, m.ID, 2, 0, check, objects)
	if err != nil || !p.TargetMet {
		t.Fatalf("preview: %+v, %v", p, err)
	}
	sizes, err := objects.RecoverySizes(ctx, b.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	review, err := db.ReviewCleanup(ctx, m.ID, p, []domain.RunID{b.Run}, check, objects)
	if err != nil || !slices.Equal(review.Runs, []domain.RunID{b.Run}) || review.EstimatedBytesAfterGC == nil || *review.EstimatedBytesAfterGC != sizes[b.Manifest] {
		t.Fatalf("review: %+v, %v", review, err)
	}
	unavailable := func(owner domain.MemberID, prev CleanupPreview, ids ...domain.RunID) {
		t.Helper()
		if got, e := db.ReviewCleanup(ctx, owner, prev, ids, check, objects); !errors.Is(e, ErrCleanupUnavailable) || len(got.Runs) > 0 {
			t.Fatalf("review: %+v, %v", got, e)
		}
	}
	other := mustCreateMember(t, db)
	unavailable(other.ID, p, a.Run)
	old := p
	old.member = other.ID
	unavailable(m.ID, old, a.Run)
	unavailable(m.ID, p)
	unavailable(m.ID, p, a.Run, a.Run)
	unavailable(m.ID, review, a.Run)
	allowed.Authorized = false
	unavailable(m.ID, p, a.Run, b.Run)
	allowed.Authorized = true
	if _, err = db.ReviewCleanup(ctx, m.ID, p, p.Runs, check, objects); err != nil {
		t.Fatal(err)
	}
	save(other.ID)
	unavailable(m.ID, p, a.Run, b.Run)
	if _, err = db.ReviewCleanup(ctx, m.ID, review, review.Runs, check, objects); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("UPDATE runs SET last_used_at=1 WHERE id=?", a.Run); err != nil {
		t.Fatal(err)
	}
	unavailable(m.ID, p, a.Run)
	if _, err = db.db.Exec("UPDATE runs SET vm_generation=vm_generation+1 WHERE id=?", b.Run); err != nil {
		t.Fatal(err)
	}
	unavailable(m.ID, review, b.Run)
	if _, err = db.db.Exec("UPDATE runs SET vm_generation=vm_generation-1 WHERE id=?", b.Run); err != nil {
		t.Fatal(err)
	}
	if _, err = db.db.Exec("INSERT INTO run_holds VALUES (?, 'provider','test',1,0,1)", b.Run); err != nil {
		t.Fatal(err)
	}
	unavailable(m.ID, review, b.Run)
	if _, err = db.db.Exec("DELETE FROM run_holds WHERE run_id=?", b.Run); err != nil {
		t.Fatal(err)
	}
	if _, err = db.CaptureState(ctx, objects, artifact.Capture{Run: b.Run, At: time.Now().Add(time.Hour)}, []string{"new"}, strings.NewReader("next")); err != nil {
		t.Fatal(err)
	}
	unavailable(m.ID, p, b.Run)
}

func TestCleanupReviewTargets(t *testing.T) {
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
	a := mustCreateRun(t, db, w.ID, m.ID, domain.RunCompleted)
	b := mustCreateRun(t, db, w.ID, m.ID, domain.RunCompleted)
	if err = db.SetRunsLastUsed(ctx, map[domain.RunID]time.Time{a.ID: time.Unix(1, 0), b.ID: time.Unix(2, 0)}); err != nil {
		t.Fatal(err)
	}
	check := func(domain.RunID) CleanupEvidence { return CleanupEvidence{true, true, true, true, true} }
	both, last := []domain.RunID{a.ID, b.ID}, []domain.RunID{b.ID}
	verify := func(count, targetBytes int64, wantBoth, wantLast bool) {
		t.Helper()
		p, previewErr := db.PreviewCleanup(ctx, m.ID, count, targetBytes, check, objects)
		if previewErr != nil || !slices.Equal(p.Runs, both) || p.TargetMet != wantBoth {
			t.Fatalf("preview count=%d bytes=%d: %+v, %v", count, targetBytes, p, previewErr)
		}
		for _, step := range []struct {
			ids []domain.RunID
			met bool
		}{{both, wantBoth}, {last, wantLast}, {last, wantLast}} {
			next, reviewErr := db.ReviewCleanup(ctx, m.ID, p, step.ids, check, objects)
			if reviewErr != nil || !slices.Equal(next.Runs, step.ids) || next.TargetMet != step.met {
				t.Errorf("review count=%d bytes=%d: got %v, target met %t, want %v, %t, error %v",
					count, targetBytes, next.Runs, next.TargetMet, step.ids, step.met, reviewErr)
			}
			p = next
		}
	}
	verify(2, 0, true, false)
	verify(3, 0, false, false)
	verify(0, 1, false, false)
	save := func(id domain.RunID) int64 {
		t.Helper()
		p, captureErr := db.CaptureState(ctx, objects, artifact.Capture{Run: id, At: time.Now()}, []string{"state"}, strings.NewReader("shared"))
		if captureErr != nil {
			t.Fatal(captureErr)
		}
		sizes, sizeErr := objects.RecoverySizes(ctx, p.Manifest)
		if sizeErr != nil {
			t.Fatal(sizeErr)
		}
		return sizes[p.Manifest] + sizes[p.Disk]
	}
	target := save(b.ID)
	verify(0, target, true, true)
	save(a.ID)
	verify(0, target, true, false)
}

func TestCleanupReviewStaleEligibility(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	for range 3 {
		mustCreateRun(t, db, w.ID, m.ID, domain.RunCompleted)
	}
	check := func(domain.RunID) CleanupEvidence { return CleanupEvidence{true, true, true, true, true} }
	p, err := db.PreviewCleanup(ctx, m.ID, 3, 0, check, objects)
	if err != nil || !p.TargetMet {
		t.Fatalf("preview: %+v, %v", p, err)
	}
	unpublished, reopened, held := p.Runs[0], p.Runs[1], p.Runs[2]
	if err = db.SetPublishRefusal(ctx, domain.PublishRefusal{Run: unpublished, Key: unpublished, Workspace: w.ID,
		Outcome: domain.PublishCheckoutKept, Failure: "unpublished work", UpdatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, status := range []domain.RunStatus{domain.RunRunning, domain.RunCompleted} {
		if _, err = db.UpdateRunStatus(ctx, reopened, status, "", "", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for reason, id := range map[string]domain.RunID{"unpublished": unpublished, "reopened": reopened, "held during review": held} {
		got, reviewErr := db.ReviewCleanup(ctx, m.ID, p, []domain.RunID{id}, func(run domain.RunID) CleanupEvidence {
			if run != id {
				t.Fatalf("checked an unselected session during %s", reason)
			}
			if run == held {
				now := time.Now()
				if holdErr := db.HoldRun(ctx, RunHold{Run: run, Source: HoldProvider, At: now},
					&AuditEntry{At: now, Via: "operator", Method: "operator.hold", Target: string(run), Security: true}); holdErr != nil {
					t.Fatal(holdErr)
				}
			}
			return check(run)
		}, objects)
		if !errors.Is(reviewErr, ErrCleanupUnavailable) || len(got.Runs) != 0 {
			t.Errorf("%s: stale review %+v, %v", reason, got, reviewErr)
		}
	}
	fresh, err := db.PreviewCleanup(ctx, m.ID, 3, 0, check, objects)
	if err != nil || !slices.Equal(fresh.Runs, []domain.RunID{reopened}) {
		t.Fatalf("fresh preview: %+v, %v", fresh, err)
	}
}
