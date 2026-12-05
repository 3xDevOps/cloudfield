package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func TestLiveSessionLimitIsOffByDefault(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)

	if limit, err := db.MaxLiveSessionsPerMember(ctx); err != nil || limit != 0 {
		t.Fatalf("MaxLiveSessionsPerMember on a new server = %d, %v; want 0", limit, err)
	}
	for range 5 {
		if err := db.CreateRun(ctx, capRun(w, m)); err != nil {
			t.Fatalf("CreateRun with no limit: %v", err)
		}
	}
}

func TestLiveSessionLimitCountsLiveSessionsAndSubsessions(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, ada := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	bo := &domain.Member{DisplayName: "Bo", PublicKey: testKey(t, "bo@laptop"), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(ctx, bo); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 2); err != nil {
		t.Fatal(err)
	}

	lead := capRun(w, ada)
	if err := db.CreateRun(ctx, lead); err != nil {
		t.Fatal(err)
	}
	ended := capRun(w, ada)
	if err := db.CreateRun(ctx, ended); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateRunStatus(ctx, ended.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	spare := capRun(w, ada)
	spare.Spare = true
	if err := db.CreateRun(ctx, spare); err != nil {
		t.Fatalf("a spare is not a live session of its member: %v", err)
	}
	if err := db.CreateRun(ctx, capRun(w, bo)); err != nil {
		t.Fatal(err)
	}
	child := capRun(w, ada)
	child.ID = "run-child-1"
	if err := db.CreateRunWithID(ctx, child); err != nil {
		t.Fatalf("the second live session: %v", err)
	}
	if most, err := db.MostLiveSessionsOfAMember(ctx); err != nil || most != 2 {
		t.Fatalf("MostLiveSessionsOfAMember = %d, %v; want 2", most, err)
	}

	const want = "Ada has 2 live sessions, the limit; close one or ask a super admin"
	refused := map[string]error{
		"CreateRun":       db.CreateRun(ctx, capRun(w, ada)),
		"CreateRunWithID": db.CreateRunWithID(ctx, &domain.Run{ID: "run-child-2", WorkspaceID: w.ID, MemberID: ada.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued}),
		"Check":           db.CheckLiveSessionLimit(ctx, ada.ID),
	}
	claim := *spare
	refused["ClaimSpareRun"] = db.ClaimSpareRun(ctx, &claim)
	reopened, err := db.GetRun(ctx, ended.ID)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Status, reopened.FinishedAt = domain.RunRunning, nil
	refused["UpdateRun reopening"] = db.UpdateRun(ctx, reopened)
	for name, err := range refused {
		var limit *LiveSessionLimitError
		if !errors.As(err, &limit) || limit.Error() != want {
			t.Errorf("%s at the limit = %v; want %q", name, err, want)
		}
	}
	if err := db.CheckLiveSessionLimit(ctx, bo.ID); err != nil {
		t.Fatalf("another member's limit: %v", err)
	}

	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	const over = "Ada has 2 live sessions, more than the limit of 1; close 2 or ask a super admin"
	if err := db.CheckLiveSessionLimit(ctx, ada.ID); err == nil || err.Error() != over {
		t.Fatalf("CheckLiveSessionLimit over the limit = %v; want %q", err, over)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UpdateRunStatus(ctx, lead.ID, domain.RunAbandoned, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateRun(ctx, capRun(w, ada)); err != nil {
		t.Fatalf("CreateRun after one closed: %v", err)
	}
}

// Every transaction holds the write lock from its start, so launches at
// one below the limit cannot both count the same sessions.
func TestLiveSessionLimitAdmitsOneOfConcurrentLaunches(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 3); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.CreateRun(ctx, capRun(w, m)); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make([]error, 16)
	start := make(chan struct{})
	for i := range errs {
		wg.Go(func() {
			<-start
			errs[i] = db.CreateRun(ctx, capRun(w, m))
		})
	}
	close(start)
	wg.Wait()
	created := 0
	for _, err := range errs {
		var limit *LiveSessionLimitError
		switch {
		case err == nil:
			created++
		case !errors.As(err, &limit):
			t.Errorf("CreateRun = %v; want a session or the limit", err)
		}
	}
	if created != 1 {
		t.Fatalf("%d of %d concurrent launches at one below the limit were created; want 1", created, len(errs))
	}
}

func TestLiveSessionLimitIsSetOnlyByASuperAdmin(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada := mustCreateMember(t, db)
	sue := &domain.Member{DisplayName: "Sue", PublicKey: testKey(t, "sue@laptop"), Color: "#4363d8", Role: domain.RoleSuperAdmin}
	if err := db.CreateMember(ctx, sue); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, ada.ID, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetMaxLiveSessionsPerMember by a collaborator = %v; want ErrConflict", err)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, sue.ID, 8); err != nil {
		t.Fatal(err)
	}
	if limit, err := db.MaxLiveSessionsPerMember(ctx); err != nil || limit != 8 {
		t.Fatalf("MaxLiveSessionsPerMember = %d, %v; want 8", limit, err)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, sue.ID, -1); err == nil {
		t.Fatal("a negative limit was stored")
	}
}

func capRun(w *domain.Workspace, m *domain.Member) *domain.Run {
	return &domain.Run{WorkspaceID: w.ID, MemberID: m.ID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, CreatedAt: time.Now().UTC()}
}
