package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// The scheduler reads a session's saved checkout images through its
// database handle while recovery storage is off.
var _ parkIndex = (*store.DB)(nil)

var _ checkoutImages = (*gitengine.Engine)(nil)

// parkedSession is a session of 1+extras checkouts whose release saved an
// image of each and removed its VM.
func parkedSession(t *testing.T, extras int) (*Scheduler, *parkRuntime, domain.Run) {
	t.Helper()
	ctx := t.Context()
	data := t.TempDir()
	db, err := store.OpenDurable(filepath.Join(data, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	objects, err := artifact.OpenLocal(data)
	if err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", PublicKey: testPublicKey(t), Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	r := domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "park", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, &r); err != nil {
		t.Fatal(err)
	}
	for i := range extras {
		r.Extras = append(r.Extras, domain.RunRepo{Key: domain.RunID(string(r.ID) + "-r" + string(rune('1'+i)))})
	}
	entry := &supervised{runID: r.ID, end: &endIntent{Kind: endKindReleasing, Park: &parkRequest{At: time.Now().UTC()}}}
	vm := &parkRuntime{restored: make(map[domain.RunID]string), resets: make(map[domain.RunID]string)}
	s := &Scheduler{cfg: Config{Runtime: vm, StateDir: data, StateObjects: objects, Store: pointRunStore{run: r}}, parks: db, images: vm, runs: map[domain.RunID]*supervised{r.ID: entry}}
	if err = s.destroyWithState(ctx, r.ID, "vm"); err != nil || !vm.removed {
		t.Fatalf("park removed %v: %v", vm.removed, err)
	}
	return s, vm, r
}

// A server restarted with recovery off refuses to start a session whose
// only copy of a checkout is a saved image, and restores the image once
// recovery is on again.
func TestASavedCheckoutIsRefusedWhileRecoveryIsOffAndRestoredAfter(t *testing.T) {
	s, vm, r := parkedSession(t, 0)
	ctx := t.Context()
	missing := gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenAtTip, At: "tip"}}
	off := newTestEnv(t, func(cfg *Config) {
		cfg.Store = s.parks.(*store.DB).WithSpares()
	}).sched

	got, err := off.restoreCheckoutParks(ctx, &r, missing, "")
	if !errors.Is(err, errRecoveryOff) || len(vm.restored) != 0 || got[0].Restored {
		t.Fatalf("recovery off: restored %v, reopened %+v, %v; want the start refused", vm.restored, got, err)
	}
	if _, err = off.restoreCheckoutParks(ctx, &r, gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenReused}}, ""); err != nil {
		t.Fatalf("recovery off with the disk still there: %v", err)
	}

	got, err = s.restoreCheckoutParks(ctx, &r, missing, "sandbox-1")
	if err != nil || vm.restored[r.ID] != "disk of "+string(r.ID) {
		t.Fatalf("recovery on again: restored %v, %v", vm.restored, err)
	}
	if want := (gitengine.ReopenedCheckout{Key: r.ID, How: gitengine.ReopenAtTip, At: "tip", Restored: true}); got[0] != want {
		t.Errorf("reopened %+v, want %+v", got[0], want)
	}
	if missing[0].Restored {
		t.Error("the restore changed the record it was given")
	}
	if vm.resets[r.ID] != "sandbox-1 for fake" {
		t.Errorf("restore was told of the reset %q; want the confined sandbox and the session's agent", vm.resets[r.ID])
	}
}

// One slow image does not hold the others back, and the disks restored
// before a start ran out of time are not restored again by the next one.
func TestCheckoutsRestoredBeforeAStartRanOutOfTimeStayRestored(t *testing.T) {
	s, vm, r := parkedSession(t, 2)
	keys := checkoutKeys(&r)
	missing := gitengine.Reopened{
		{Key: keys[0], How: gitengine.ReopenAtTip},
		{Key: keys[1], How: gitengine.ReopenAtTip},
		{Key: keys[2], How: gitengine.ReopenAtTip},
	}
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	others := make(chan struct{}, 2)
	vm.slow = func(ctx context.Context, key domain.RunID) error {
		if key != keys[0] {
			others <- struct{}{}
			return nil
		}
		for range 2 {
			select {
			case <-others:
			case <-time.After(30 * time.Second):
				return errors.New("the other checkouts waited for this one")
			}
		}
		// The start's time ran out with this image still being read.
		stop(context.DeadlineExceeded)
		<-ctx.Done()
		return ctx.Err()
	}
	got, err := s.restoreCheckoutParks(ctx, &r, missing, "")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("restore past the start's time: %v; want it cancelled", err)
	}
	if got[0].Restored || !got[1].Restored || !got[2].Restored {
		t.Fatalf("reopened %+v; want the two finished disks marked restored", got)
	}

	// The next start finds those two disks on disk and restores the third.
	vm.slow, vm.restored = nil, make(map[domain.RunID]string)
	next := gitengine.Reopened{
		{Key: keys[0], How: gitengine.ReopenAtTip},
		{Key: keys[1], How: gitengine.ReopenReused},
		{Key: keys[2], How: gitengine.ReopenReused},
	}
	if got, err = s.restoreCheckoutParks(t.Context(), &r, next, ""); err != nil || !got[0].Restored {
		t.Fatalf("next start: reopened %+v, %v", got, err)
	}
	if len(vm.restored) != 1 || vm.restored[keys[0]] != "disk of "+string(keys[0]) {
		t.Fatalf("next start restored %v; want only %s", vm.restored, keys[0])
	}
}

// A checkout restored from its saved image is described as the one the
// session had, never as a new checkout at wherever its branch is now.
func TestNewSandboxLineForARestoredCheckoutNamesNoBranchTip(t *testing.T) {
	s := &Scheduler{}
	run := &domain.Run{ID: "run-1", Branch: "cf/task"}
	tip, published := strings.Repeat("b", 40), strings.Repeat("a", 40)
	line := s.newSandboxLine(run, gitengine.Reopened{{Key: run.ID, How: gitengine.ReopenAtTip, At: tip, Published: published, Restored: true}}, false)
	if strings.Contains(line, tip[:12]) || strings.Contains(line, "new checkout of") || strings.Contains(line, "moved") {
		t.Errorf("line %q claims a new checkout at the branch tip", line)
	}
	if !strings.Contains(line, "is the checkout of cf/task the session had, as it was left.") {
		t.Errorf("line %q; want the restored checkout described as the one the session had", line)
	}
}
