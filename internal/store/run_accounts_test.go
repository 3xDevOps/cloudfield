package store

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// A refused cross-member move must not even open the launch segment.
func TestSetRunAccountKeepsHistory(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	w := mustCreateWorkspace(t, db)
	ada, grace := mustCreateMember(t, db), mustCreateMember(t, db)
	r := mustCreateRun(t, db, w.ID, ada.ID, domain.RunRunning)

	if _, err := db.SetRunAccount(ctx, r.ID, domain.AccountOf(grace.ID), false, RunAccountManualReason, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("move to another member's account = %v, want ErrNotFound", err)
	}
	if segments, err := db.ListRunAccountSegments(ctx, r.ID); err != nil || len(segments) != 0 {
		t.Fatalf("segments after a refused move = %+v, %v", segments, err)
	}
	work := domain.Account{Member: ada.ID, Login: addLogin(t, db, ada.ID, "work").ID}
	seq, err := db.SetRunAccount(ctx, r.ID, work, false, RunAccountManualReason, time.Now())
	if err != nil || seq != 1 {
		t.Fatalf("SetRunAccount = %d, %v", seq, err)
	}
	got, err := db.GetRun(ctx, r.ID)
	if err != nil || got.AccountMember() != ada.ID || got.AccountLogin != work.Login || got.RequestedAccountMemberID != "" {
		t.Fatalf("moved run = %+v, %v", got, err)
	}
	if _, err = db.SetRunAccount(ctx, r.ID, domain.AccountOf(ada.ID), false, RunAccountManualReason, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err = db.GetRun(ctx, r.ID)
	segments, listErr := db.ListRunAccountSegments(ctx, r.ID)
	if err != nil || listErr != nil || got.RequestedAccountMemberID != "" || len(segments) != 3 ||
		segments[0].Account() != domain.AccountOf(ada.ID) || segments[1].Account() != work || segments[2].Account() != domain.AccountOf(ada.ID) {
		t.Fatalf("run back on its requested account = %+v %v, segments %+v %v", got, err, segments, listErr)
	}
}
