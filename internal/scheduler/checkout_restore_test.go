package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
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
	db, err := storetest.OpenDurable(filepath.Join(data, "server.db"))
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

// One disk fits the start budget. If two share the same bandwidth,
// neither finishes and every retry starts from scratch.
func TestCheckoutsRestoredBeforeAStartRanOutOfTimeStayRestored(t *testing.T) {
	s, vm, r := parkedSession(t, 2)
	selected, err := s.parks.SelectedParks(t.Context(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.parks = &selectionParks{selected: selected}
	synctest.Test(t, func(t *testing.T) {
		var active atomic.Int32
		vm.slow = func(ctx context.Context, _ domain.RunID) error {
			active.Add(1)
			defer active.Add(-1)
			for left := 7; left > 0; {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(buildTimeout / 5):
					left--
					if active.Load() == 1 {
						left--
					}
				}
			}
			return nil
		}
		var next gitengine.Reopened
		for _, key := range checkoutKeys(&r) {
			next = append(next, gitengine.ReopenedCheckout{Key: key, How: gitengine.ReopenAtTip})
		}
		cancelled, stop := context.WithCancel(t.Context())
		stop()
		if _, startErr := s.restoreCheckoutParks(cancelled, &r, next, ""); !errors.Is(startErr, context.Canceled) || len(vm.restored) != 0 {
			t.Fatalf("cancelled start restored %v: %v", vm.restored, startErr)
		}
		for attempt := 1; attempt <= len(next); attempt++ {
			ctx, cancel := context.WithTimeout(t.Context(), buildTimeout)
			got, startErr := s.restoreCheckoutParks(ctx, &r, next, "")
			cancel()
			if attempt < len(next) && !errors.Is(startErr, context.DeadlineExceeded) || attempt == len(next) && startErr != nil {
				t.Fatalf("start %d: %v", attempt, startErr)
			}
			for i, c := range got {
				if c.Restored {
					if next[i].How == gitengine.ReopenReused || vm.restored[c.Key] != "disk of "+string(c.Key) {
						t.Fatalf("start %d restored %+v over %+v", attempt, c, next[i])
					}
					next[i].How = gitengine.ReopenReused
				}
			}
			if len(vm.restored) != attempt {
				t.Fatalf("start %d restored %d disks in total, want %d", attempt, len(vm.restored), attempt)
			}
			if paths, globErr := filepath.Glob(filepath.Join(s.cfg.StateDir, ".park-*")); globErr != nil || len(paths) != 0 {
				t.Fatalf("temporary images %v: %v", paths, globErr)
			}
		}
	})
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
