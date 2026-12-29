package store

import (
	"errors"
	"slices"
	"testing"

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
		if _, err := db.db.Exec("INSERT INTO state_points(run_id,generation,captured_at,manifest,point) VALUES (?,1,1,?,?)", id, manifest[:], []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	estimate := func(artifact.Digest) (map[artifact.Digest]int64, error) {
		return map[artifact.Digest]int64{{3}: 1_000_000_000}, nil
	}
	p, err = db.PreviewCleanup(ctx, m.ID, 0, 1, check, estimate)
	if err != nil || !p.TargetMet || !slices.Equal(p.Runs, ids[:2]) {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err = db.PreviewCleanup(ctx, m.ID, 0, 1, check, nil); !errors.Is(err, ErrCleanupUnavailable) {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("INSERT INTO run_holds VALUES (?, 'provider','test',1,0,1)", ids[1]); err != nil {
		t.Fatal(err)
	}
	p, err = db.PreviewCleanup(ctx, m.ID, 0, 1, check, estimate)
	if err != nil || p.TargetMet || !slices.Equal(p.Runs, ids[:1]) || *p.EstimatedBytesAfterGC != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := db.db.Exec("UPDATE state_points SET kept=1 WHERE run_id=?", ids[0]); err != nil {
		t.Fatal(err)
	}
	p, err = db.PreviewCleanup(ctx, m.ID, 1, 0, check, nil)
	if err != nil || len(p.Runs) != 0 || p.TargetMet {
		t.Fatalf("%+v %v", p, err)
	}
}
