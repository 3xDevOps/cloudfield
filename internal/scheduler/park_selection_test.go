package scheduler

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// selectionParks holds the selected image of each checkout, and records
// which checkouts were unselected and superseded.
type selectionParks struct {
	checkoutParks
	mu         sync.Mutex
	selected   map[domain.RunID]artifact.Park
	readErr    error
	superseded []domain.RunID
}

func (p *selectionParks) HasParkedCheckouts(ctx context.Context, id domain.RunID) (bool, error) {
	selected, err := p.SelectedParks(ctx, id)
	return len(selected) != 0, err
}

func (p *selectionParks) SelectedParks(context.Context, domain.RunID) (map[domain.RunID]artifact.Park, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.selected), p.readErr
}

func (p *selectionParks) UnselectParks(_ context.Context, _ domain.RunID, keys []domain.RunID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, key := range keys {
		delete(p.selected, key)
	}
	return nil
}

func (p *selectionParks) SupersedeParks(_ context.Context, _ domain.RunID, keys []domain.RunID) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.superseded = append(p.superseded, keys...)
	return nil
}

func (p *selectionParks) selection() map[domain.RunID]artifact.Park {
	p.mu.Lock()
	defer p.mu.Unlock()
	return maps.Clone(p.selected)
}

// parkGit answers the release proof with verify, and the check before a
// park with base.
type parkGit struct {
	verify, base error
}

func (g parkGit) VerifyReleaseWork(context.Context, *domain.Run) error { return g.verify }

func (g parkGit) CanFlattenVMCheckout(domain.RunID) error { return g.base }

type noImages struct{ checkoutImages }

// A release that removes a checkout once its check passed leaves nothing
// for the next sandbox to restore over the work it carried, whether a
// person or the idle rule released it. A checkout a failed start already
// dropped keeps its image selected.
func TestAReleaseThatRemovesACheckoutStopsItsImageFromBeingRestored(t *testing.T) {
	t.Parallel()
	manual := func(t *testing.T, e *testEnv, run domain.RunID) {
		if err := e.sched.Release(t.Context(), run, e.member.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		present bool
		release func(*testing.T, *testEnv, domain.RunID)
	}{
		{"a person's release", true, manual},
		{"an idle release", true, func(t *testing.T, e *testEnv, run domain.RunID) {
			e.unused(run)
			e.releasePasses(t, run)
		}},
		{"a checkout a failed start dropped", false, manual},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := releaseEnv(t)
			ctx := t.Context()
			run := e.idleSession(t)
			if tc.present {
				e.git.mu.Lock()
				e.git.keptCheckouts = map[domain.RunID]gitengine.KeptRunCheckout{run.ID: {Kept: true, VM: true, Confined: true}}
				e.git.mu.Unlock()
			}
			parks := &selectionParks{selected: map[domain.RunID]artifact.Park{
				run.ID: {Point: artifact.Point{Capture: artifact.Capture{Run: run.ID, Wake: 1}}, Checkout: run.ID, Readable: true},
			}}
			e.sched.mu.Lock()
			e.sched.parks = parks
			e.sched.mu.Unlock()
			tc.release(t, e, run.ID)
			e.waitReleased(t, run.ID)
			if selected := parks.selection(); tc.present != (len(selected) == 0) {
				t.Fatalf("selection after the release: %v", selected)
			}
			if !tc.present {
				return
			}
			row, err := e.db.GetRun(ctx, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.sched.restoreCheckoutParks(ctx, row, gitengine.Reopened{{Key: run.ID, How: gitengine.ReopenAtTip}}, ""); err != nil {
				t.Fatalf("restore after the release: %v", err)
			}
		})
	}
}

func TestReleaseWithRecoveryOffKeepsANewerCheckout(t *testing.T) {
	t.Parallel()
	e := releaseEnv(t)
	run := e.idleSession(t)
	e.git.mu.Lock()
	e.git.keptCheckouts = map[domain.RunID]gitengine.KeptRunCheckout{run.ID: {Kept: true, VM: true}}
	e.git.mu.Unlock()
	e.sched.mu.Lock()
	e.sched.parkIndex = &selectionParks{selected: map[domain.RunID]artifact.Park{run.ID: {Checkout: run.ID, Readable: true}}}
	e.sched.mu.Unlock()
	if err := e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitReleased(t, run.ID)
	if _, err := os.Stat(e.git.checkoutPath(run.ID)); err != nil {
		t.Fatalf("the newer checkout must stay while the old image remains selected: %v", err)
	}
}

// A proof that fails parks the checkouts only when every one of them can
// be flattened; a verified carry supersedes the images of every checkout.
func TestReleaseProofParksOnlyWhatCanBeFlattened(t *testing.T) {
	t.Parallel()
	r := domain.Run{ID: "run-park", Extras: []domain.RunRepo{{Key: "run-park-r1"}}}
	unverified := errors.New("an unpushed nested repository")
	for _, tc := range []struct {
		name       string
		git        parkGit
		park, fail bool
	}{
		{"verified", parkGit{}, false, false},
		{"a disk that flattens", parkGit{verify: unverified}, true, true},
		{"a disk with no recorded base", parkGit{verify: unverified, base: errors.New("the base was not recorded")}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parks := &selectionParks{}
			err := releaseWork{git: tc.git, parks: parks, db: pointRunStore{run: r}, budget: time.Minute}.Prove(t.Context(), r.ID, "vm")
			var need *needsPark
			if (err != nil) != tc.fail || errors.As(err, &need) != tc.park {
				t.Fatalf("proof: %v", err)
			}
			if want := checkoutKeys(&r); !tc.fail && !slices.Equal(parks.superseded, want) {
				t.Fatalf("superseded %v, want %v", parks.superseded, want)
			}
			if tc.fail && len(parks.superseded) != 0 {
				t.Fatalf("superseded %v after a failed proof", parks.superseded)
			}
		})
	}
}

// A timed release whose checkout disk has no recorded base is taken back
// before its VM stops, as any failed proof is, and the session wakes.
func TestALegacyCheckoutDiskHoldsATimedReleaseInsteadOfParking(t *testing.T) {
	t.Parallel()
	parks := &selectionParks{}
	legacy := parkGit{verify: errors.New("an unpushed nested repository"), base: errors.New("the base of the checkout disk was not recorded")}
	e, _ := newACPEnv(t, func(cfg *Config) {
		cfg.RunSleepAfter, cfg.sleepAnyAgent = time.Nanosecond, true
		cfg.RunReleaseAfter = 0
		cfg.FinishedReleaseAfter = time.Hour
		cfg.WorkProof = releaseWork{git: legacy, parks: parks, db: cfg.Store, budget: time.Minute}
		cfg.ReturnProof = &proofs{}
	})
	e.sched.mu.Lock()
	e.sched.images, e.sched.parks = noImages{}, parks
	e.sched.mu.Unlock()
	ctx := t.Context()
	run := e.finishedAsleep(t, 2*time.Hour)
	waitFor(t, "the timed release taken back", func() bool {
		e.sched.releaseIdle(ctx)
		return strings.HasPrefix(e.timedHold(run), "F5: ")
	})
	if hold := e.timedHold(run); !strings.Contains(hold, "was not recorded") {
		t.Fatalf("held by %q", hold)
	}
	e.sched.mu.Lock()
	end := e.sched.runs[run].end
	e.sched.mu.Unlock()
	if end != nil {
		t.Fatalf("release still recorded: %+v", end)
	}
	if state := e.sched.Sandbox(run).State; state == protocol.SandboxReleasing || state == protocol.SandboxNone {
		t.Fatalf("sandbox %s after the release was taken back", state)
	}
	sc, err := e.sched.readSidecar(run)
	if err != nil || sc.Ending != nil {
		t.Fatalf("recorded end %+v, %v", sc.Ending, err)
	}
	if err = e.sched.WakeRun(ctx, run, e.member.ID); err != nil {
		t.Fatalf("wake after the release was taken back: %v", err)
	}
}

// An end whose VM went before every checkout was kept as an image, as a
// VM that never booted does, keeps the checkouts on disk instead of
// waiting for a park that can no longer happen, and the session deletes.
func TestAnEndWhoseVMWentBeforeItsParkFinishes(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run, _ := e.launchFake(t, "close during an unfinished park")
	e.sched.mu.Lock()
	sc := e.sched.runs[run.ID].sidecar()
	e.sched.mu.Unlock()
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	sc.Ending = &endIntent{
		Kind: endKindEnding, Outcome: domain.RunCompleted, Reason: "closed", Step: protocol.SandboxStepRemove,
		Park: &parkRequest{At: time.Now().UTC()},
	}
	if err := e.sched.writeSidecar(sc); err != nil {
		t.Fatal(err)
	}
	if err := e.rt.Destroy(ctx, runtime.ID(sc.ContainerID)); err != nil {
		t.Fatal(err)
	}
	s := e.newScheduler(t, e.rt, newFakePTY())
	s.mu.Lock()
	parks := &selectionParks{readErr: errors.New("selection unavailable")}
	s.parks = parks
	s.mu.Unlock()
	if err := s.recoverRuns(ctx); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	entry := s.runs[run.ID]
	s.mu.Unlock()
	s.runEnd(entry)
	s.mu.Lock()
	waiting := entry.end != nil && entry.end.Park != nil && entry.end.Failures != 0
	s.mu.Unlock()
	if !waiting {
		t.Fatal("an unavailable selection was treated as an incomplete park")
	}
	parks.mu.Lock()
	parks.readErr = nil
	parks.mu.Unlock()
	s.runEnd(entry)
	if err := s.DeleteRun(ctx, run.ID, e.member.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := e.db.GetRun(ctx, run.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("session after delete: %v", err)
	}
}
