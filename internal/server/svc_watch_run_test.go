package server

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/acphost"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/github"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
	"github.com/cloudfield-ai/cloudfield/internal/watch"
)

type quietRuns struct{}

func (quietRuns) InputState(domain.RunID) ([]domain.RunInputRequest, bool) { return nil, false }
func (quietRuns) Paused(domain.RunID) bool                                 { return false }
func (quietRuns) ACPPending(domain.RunID) []acphost.Request                { return nil }
func (quietRuns) Stalled(domain.RunID, domain.RunActivity) domain.Stall    { return "" }
func (quietRuns) UsageLimited(domain.RunID) bool                           { return false }

// pullRequest is a pull request source whose one pull request's checks are
// running until done.
type pullRequest struct{ done atomic.Bool }

func (*pullRequest) Validate(context.Context, domain.MemberID, protocol.WatchTarget) (string, error) {
	return "", nil
}

func (*pullRequest) Evaluate(context.Context, watch.PRCheck) (watch.PRResult, error) {
	return watch.PRResult{}, nil
}

func (p *pullRequest) Snapshot(_ context.Context, _ domain.MemberID, repo string, number int, _, _ bool) (github.Snapshot, error) {
	run := github.CheckRun{ID: 1, Name: "test", Status: "in_progress", SuiteID: 9, App: "GitHub Actions"}
	if p.done.Load() {
		at := time.Now()
		run.Status, run.Conclusion, run.CompletedAt = "completed", "success", &at
	}
	return github.Snapshot{Repo: repo, Number: number, State: "open", HeadSHA: "1111111111111111111111111111111111111111",
		URL: "https://github.com/acme/app/pull/7", CheckRuns: []github.CheckRun{run}}, nil
}

func (*pullRequest) CommitSnapshot(context.Context, domain.MemberID, string, string, string, bool) (github.Snapshot, error) {
	return github.Snapshot{}, errors.New("no commit")
}

func (*pullRequest) MergeQueue(context.Context, domain.MemberID, string, int) (github.MergeQueue, error) {
	return github.MergeQueue{}, nil
}

type fullInbox struct{}

func (fullInbox) NotifyWait(context.Context, *store.WaitDelivery, domain.RunID, string, string) (bool, error) {
	return false, errors.New("coord: inbox write: disk full")
}

func (fullInbox) NotifyRun(context.Context, domain.RunID, domain.RunID, domain.RunID, string, string, string) (bool, error) {
	return false, errors.New("coord: inbox write: disk full")
}

// The scheduler reads a pull request wait as the watch service keeps it: a
// pending one with its fresh source read but not what the read found, and a resolved one whose wake
// cannot be written with that error and no delivery, which #604 judges a
// broken wait.
func TestTheSchedulerReadsTheRunsWaitConditions(t *testing.T) {
	ctx := t.Context()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	bus, err := events.NewInProc(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	member := &domain.Member{DisplayName: "Ada", TailnetLogin: "ada@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
	ws := &domain.Workspace{Name: "proj", BaseBranch: domain.DefaultBaseBranch}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "ship", Harness: "claude", Mode: domain.LaunchACP, ACP: true, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	var offset atomic.Int64
	now := func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
	svc, err := watch.New(watch.Config{Store: storetest.Unscoped{DB: db}, Bus: bus, Runs: quietRuns{}, Tick: 20 * time.Millisecond, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	pr := &pullRequest{}
	svc.UsePRSource(pr)
	svc.UseRunNotifier(fullInbox{})
	if err = svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	spec, err := protocol.ParseWaitSpec("pr:acme/app#7:checks")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.RegisterWait(ctx, run, &store.CoordStateReport{RunID: run.ID, IdempotencyKey: "k", Outcome: protocol.CoordOutcomeWaiting,
		Summary: "CI on #7", Until: []string{spec.Spec}}, []protocol.WaitSpec{spec}); err != nil {
		t.Fatal(err)
	}
	if err = db.MarkCoordStateReportApplied(ctx, run.ID, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SettleRunWaits(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	reader := storeWaitConditions{db}
	conditions, err := reader.RunWaits(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(conditions) != 1 {
		t.Fatalf("conditions = %+v, want one", conditions)
	}
	c := conditions[0]
	if c.Spec != spec.Spec || c.State != protocol.WaitPending || c.SourceCheckedAt.IsZero() || c.LastCheckedAt.IsZero() ||
		!c.NextCheckAt.After(c.SourceCheckedAt) || c.CreatedAt.IsZero() || !c.ResolvedAt.IsZero() {
		t.Fatalf("pending condition = %+v, want pending with its source read and next check", c)
	}

	pr.done.Store(true)
	offset.Add(int64(2 * watch.PRPollIdle))
	deadline := time.Now().Add(10 * time.Second)
	for {
		if conditions, err = reader.RunWaits(ctx, run.ID); err != nil {
			t.Fatal(err)
		}
		c = conditions[0]
		if waits, listErr := db.RunWaitConditions(ctx, run.ID); listErr != nil {
			t.Fatal(listErr)
		} else if waits[0].DeliveryError == "coord: inbox write: disk full" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("condition = %+v, want its wake failing", c)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if c.State != protocol.WaitResolved || c.ResolvedAt.IsZero() || !c.DeliveredAt.IsZero() {
		t.Fatalf("resolved condition = %+v, want resolved and undelivered", c)
	}
}

// The scheduler hears that a pull request stands ready from the observation
// the watch service stores, in the form it stores it, and only while the
// same observation says it is not queued.
func TestReadySinceReadsTheStoredObservation(t *testing.T) {
	at := time.Date(2026, 11, 29, 3, 12, 0, 0, time.UTC)
	read := at.Add(40 * time.Minute)
	no, yes := false, true
	for _, tc := range []struct {
		name     string
		observed protocol.WaitObserved
		want     time.Time
	}{
		{"ready and not queued", protocol.WaitObserved{InMergeQueue: &no, ReadySince: at.Format(time.RFC3339), QueueCheckedAt: read.Format(time.RFC3339)}, at},
		{"queued", protocol.WaitObserved{InMergeQueue: &yes, ReadySince: at.Format(time.RFC3339), QueueCheckedAt: read.Format(time.RFC3339)}, time.Time{}},
		{"the queue was never read", protocol.WaitObserved{ReadySince: at.Format(time.RFC3339)}, time.Time{}},
		{"not ready", protocol.WaitObserved{InMergeQueue: &no, QueueCheckedAt: read.Format(time.RFC3339)}, time.Time{}},
	} {
		raw, err := json.Marshal(tc.observed)
		if err != nil {
			t.Fatal(err)
		}
		got, checked := readySince(raw)
		if !got.Equal(tc.want) || !tc.want.IsZero() && !checked.Equal(read) {
			t.Errorf("%s: ready since %v, queue read at %v; want %v and %v", tc.name, got, checked, tc.want, read)
		}
	}
	if got, _ := readySince(json.RawMessage(`{"ready_since":`)); !got.IsZero() {
		t.Errorf("an observation that does not decode: ready since %v", got)
	}
}
