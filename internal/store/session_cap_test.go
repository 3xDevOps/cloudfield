package store

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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

// An open session whose sandbox is gone does not count toward the limit
// until a sandbox is claimed for it again, which the limit can refuse.
func TestLiveSessionLimitCountsOnlySessionsWithASandbox(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	idle := capRun(w, m)
	if err := db.CreateRun(ctx, idle); err != nil {
		t.Fatal(err)
	}
	var limit *LiveSessionLimitError
	if err := db.CreateRun(ctx, capRun(w, m)); !errors.As(err, &limit) {
		t.Fatalf("CreateRun beside a session with a sandbox = %v; want the limit", err)
	}

	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if err := db.SetRunSandboxReleased(ctx, idle.ID, at); err != nil {
		t.Fatal(err)
	}
	if r, err := db.GetRun(ctx, idle.ID); err != nil || r.SandboxReleasedAt == nil || !r.SandboxReleasedAt.Equal(at) || r.Status != domain.RunQueued {
		t.Fatalf("session after its sandbox went = %+v, %v; want it queued, released at %s", r, err, at)
	}
	if most, err := db.MostLiveSessionsOfAMember(ctx); err != nil || most != 0 {
		t.Fatalf("MostLiveSessionsOfAMember = %d, %v; want 0", most, err)
	}
	busy := capRun(w, m)
	if err := db.CreateRun(ctx, busy); err != nil {
		t.Fatalf("CreateRun beside a session with no sandbox: %v", err)
	}
	if err := db.ClaimRunSandbox(ctx, &domain.Run{ID: idle.ID}); !errors.As(err, &limit) || limit.Live != 1 {
		t.Fatalf("ClaimRunSandbox at the limit = %v; want the limit with 1 live", err)
	}
	if r, err := db.GetRun(ctx, idle.ID); err != nil || r.SandboxReleasedAt == nil {
		t.Fatalf("session after the refused claim = %+v, %v; want its sandbox still released", r, err)
	}

	if _, err := db.UpdateRunStatus(ctx, busy.ID, domain.RunAbandoned, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimRunSandbox(ctx, &domain.Run{ID: idle.ID}); err != nil {
		t.Fatalf("ClaimRunSandbox under the limit: %v", err)
	}
	if r, err := db.GetRun(ctx, idle.ID); err != nil || r.SandboxReleasedAt != nil || r.Status != domain.RunQueued || r.HomeMemberID != m.ID {
		t.Fatalf("claimed session = %+v, %v; want it queued with a sandbox on its own home", r, err)
	}
	if err := db.ClaimRunSandbox(ctx, &domain.Run{ID: idle.ID}); err != nil {
		t.Fatalf("claiming again a session that counts: %v", err)
	}
	if err := db.SetRunSandboxReleased(ctx, "run-missing", at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetRunSandboxReleased of a missing session = %v; want ErrNotFound", err)
	}
	if err := db.ClaimRunSandbox(ctx, &domain.Run{ID: "run-missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ClaimRunSandbox of a missing session = %v; want ErrNotFound", err)
	}
}

// The refusal names the sessions that count, least recently used first (a
// session never used counts from its creation), each by its title or, while
// it has none, its task, so a person can pick one to free.
func TestLiveSessionLimitListsTheSessionsHoldingASandbox(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	add := func(task, title string, after time.Duration) *domain.Run {
		t.Helper()
		r := capRun(w, m)
		r.Task, r.Title, r.CreatedAt = task, title, at.Add(after)
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	titled := add("fix the login", "Login fix", 2*time.Minute)
	untitled := add("write the docs", "", time.Minute)
	used := add("review the plan", "Plan review", 0)
	if err := db.SetRunsLastUsed(ctx, map[domain.RunID]time.Time{used.ID: at.Add(3 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	released := add("idle", "", 0)
	if err := db.SetRunSandboxReleased(ctx, released.ID, at); err != nil {
		t.Fatal(err)
	}
	ended := add("done", "", 3*time.Minute)
	if _, err := db.UpdateRunStatus(ctx, ended.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 3); err != nil {
		t.Fatal(err)
	}
	want := []LiveSession{{ID: untitled.ID, Title: "write the docs"}, {ID: titled.ID, Title: "Login fix"}, {ID: used.ID, Title: "Plan review"}}
	var limit *LiveSessionLimitError
	if err := db.CheckLiveSessionLimit(ctx, m.ID); !errors.As(err, &limit) || limit.Live != 3 || !slices.Equal(limit.Holding, want) {
		t.Fatalf("CheckLiveSessionLimit = %#v; want the limit holding %+v", err, want)
	}
}

// A claim for an ended session writes it open in the same transaction,
// unarchived and on the home it names; a refused one leaves it as it was.
func TestClaimRunSandboxReopensAnEndedSession(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, ada := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	bo := &domain.Member{DisplayName: "Bo", PublicKey: testKey(t, "bo@laptop"), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := db.CreateMember(ctx, bo); err != nil {
		t.Fatal(err)
	}
	ended := capRun(w, ada)
	ended.HomeMemberID = bo.ID
	if err := db.CreateRun(ctx, ended); err != nil {
		t.Fatal(err)
	}
	finished := time.Now().UTC()
	if _, err := db.UpdateRunStatus(ctx, ended.ID, domain.RunMerged, "", "", nil, &finished); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.SetRunArchived(ctx, ended.ID, &finished); err != nil || !ok {
		t.Fatalf("SetRunArchived = %v, %v", ok, err)
	}
	if err := db.SetRunSandboxReleased(ctx, ended.ID, finished); err != nil {
		t.Fatal(err)
	}
	open := capRun(w, ada)
	if err := db.CreateRun(ctx, open); err != nil {
		t.Fatal(err)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 1); err != nil {
		t.Fatal(err)
	}
	before, readErr := db.GetRun(ctx, ended.ID)
	if readErr != nil {
		t.Fatal(readErr)
	}
	reopened := *before
	reopened.Status, reopened.Reason, reopened.FinishedAt, reopened.HomeMemberID = domain.RunNeedsAttention, "", nil, ada.ID
	var limit *LiveSessionLimitError
	if err := db.ClaimRunSandbox(ctx, &reopened); !errors.As(err, &limit) {
		t.Fatalf("ClaimRunSandbox at the limit = %v; want the limit", err)
	}
	if after, err := db.GetRun(ctx, ended.ID); err != nil || after.Status != domain.RunMerged || after.ArchivedAt == nil ||
		after.SandboxReleasedAt == nil || after.HomeMemberID != bo.ID || after.FinishedAt == nil || after.StatusSeq != before.StatusSeq {
		t.Fatalf("ended session after the refused claim = %+v, %v; want it as it was", after, err)
	}

	if _, err := db.UpdateRunStatus(ctx, open.ID, domain.RunAbandoned, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.ClaimRunSandbox(ctx, &reopened); err != nil {
		t.Fatalf("ClaimRunSandbox under the limit: %v", err)
	}
	after, err := db.GetRun(ctx, ended.ID)
	if err != nil || after.Status != domain.RunNeedsAttention || after.ArchivedAt != nil || after.SandboxReleasedAt != nil ||
		after.HomeMemberID != ada.ID || after.FinishedAt != nil || after.FinishUnopened {
		t.Fatalf("ended session after the claim = %+v, %v; want it open on Ada's home, unarchived, with a sandbox", after, err)
	}
	if reopened.StatusSeq != after.StatusSeq || reopened.ArchivedAt != nil || reopened.SandboxReleasedAt != nil {
		t.Fatalf("the claim's snapshot = %+v; want the stored row's", reopened)
	}
}

// Resumes of ended sessions and of open ones with no sandbox, and launches,
// race at one below the limit: one of them takes the last slot.
func TestTwoResumesCannotBothTakeTheLastSlot(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w, m := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	if err := db.CreateRun(ctx, capRun(w, m)); err != nil {
		t.Fatal(err)
	}
	var resumes []*domain.Run
	for i := range 16 {
		r := capRun(w, m)
		if err := db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		if i%2 == 1 {
			if err := db.SetRunSandboxReleased(ctx, r.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
			resumes = append(resumes, &domain.Run{ID: r.ID})
			continue
		}
		if _, err := db.UpdateRunStatus(ctx, r.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		ended, err := db.GetRun(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		ended.Status, ended.FinishedAt = domain.RunNeedsAttention, nil
		resumes = append(resumes, ended)
	}
	if err := db.SetMaxLiveSessionsPerMember(ctx, "", 2); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, len(resumes)+8)
	start := make(chan struct{})
	for i := range errs {
		wg.Go(func() {
			<-start
			if i < len(resumes) {
				errs[i] = db.ClaimRunSandbox(ctx, resumes[i])
				return
			}
			errs[i] = db.CreateRun(ctx, capRun(w, m))
		})
	}
	close(start)
	wg.Wait()
	took := 0
	for _, err := range errs {
		var limit *LiveSessionLimitError
		switch {
		case err == nil:
			took++
		case !errors.As(err, &limit):
			t.Errorf("claim or launch = %v; want a slot or the limit", err)
		}
	}
	if took != 1 {
		t.Fatalf("%d of %d racing resumes and launches took the last slot; want 1", took, len(errs))
	}
	if most, err := db.MostLiveSessionsOfAMember(ctx); err != nil || most != 2 {
		t.Fatalf("MostLiveSessionsOfAMember = %d, %v; want 2", most, err)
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
