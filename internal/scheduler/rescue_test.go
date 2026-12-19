package scheduler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type rescueKey struct{}

// rescueVM is a captureVM stopped at its wake whose checkouts a rescue VM
// reads: lane refuses the rescue before it starts, answer turns what visit
// returned into the rescue's answer, and ran moves the wake after it.
type rescueVM struct {
	*captureVM
	calls  int
	image  string
	lane   error
	answer func(error) error
	ran    bool
}

func (v *rescueVM) WithCheckoutRescue(ctx context.Context, _ runtime.ID, image string, visit func(context.Context, uint64) error) error {
	v.calls++
	v.image = image
	if v.lane != nil {
		return v.lane
	}
	err := visit(context.WithValue(ctx, rescueKey{}, true), v.wake)
	if v.ran {
		v.wake++
	}
	if v.answer != nil {
		return v.answer(err)
	}
	return err
}

// rescueGit reads the checkouts only through a rescue VM's context, and
// fails to with unreadable.
type rescueGit struct {
	*captureGit
	unreadable error
	reads      int
}

func (g *rescueGit) CaptureWork(ctx context.Context, r *domain.Run, c artifact.Capture) ([]artifact.Receipt, error) {
	g.reads++
	if ctx.Value(rescueKey{}) == nil || c.Wake != g.vm.wake {
		return nil, errors.New("no guest answers")
	}
	if g.unreadable != nil {
		return nil, g.unreadable
	}
	var out []artifact.Receipt
	for _, key := range checkoutKeys(r) {
		for _, kind := range []string{"tree", "carry"} {
			out = append(out, artifact.Receipt{
				Run: c.Run, Generation: c.Generation, Wake: c.Wake, Checkout: key, Kind: kind,
				Manifest: sha256.Sum256(fmt.Appendf(nil, "%s %s %d", key, kind, c.Wake)), Size: 1, At: c.At,
			})
		}
	}
	return out, nil
}

func (g *rescueGit) CanFlattenVMCheckout(domain.RunID) error { return nil }

// failingCaptures refuses to record a capture.
type failingCaptures struct{ captureStore }

func (failingCaptures) RecordCapture(context.Context, domain.RunID, int64, uint64, []domain.RunID, artifact.Digest, []artifact.Receipt) error {
	return errors.New("database is locked")
}

// rescueScheduler is f's scheduler with a timed release of the stopped VM
// under way, a rescue VM to read it and the stock image set.
func rescueScheduler(t *testing.T, f *capturedFixture) (*Scheduler, *supervised, *rescueVM, *rescueGit, timedIntent) {
	t.Helper()
	f.vm.saved = true
	s, entry := f.scheduler(t)
	vm := &rescueVM{captureVM: f.vm}
	git := &rescueGit{captureGit: f.git}
	s.cfg.Runtime, s.cfg.Git, s.capture, s.images = vm, git, git, git
	s.cfg.DefaultStandardImage = "stock"
	s.superCtx, s.capacityGate = t.Context(), make(chan struct{}, 1)
	return s, entry, vm, git, timed(s, entry)
}

// TestARescueVMReleasesASandboxWhoseGuestDidNotBoot reads, through a
// rescue VM of the stock image, the checkouts of a stopped VM that did not
// boot for its timed release, and releases it from what it read as from
// any capture: past the release's last check, with no boot.
func TestARescueVMReleasesASandboxWhoseGuestDidNotBoot(t *testing.T) {
	ctx := t.Context()
	f := newCapturedFixture(t)
	s, entry, vm, _, seen := rescueScheduler(t, f)
	f.writeState(t, s)
	intent := *entry.end
	captured, park := s.rescueRelease(ctx, entry, &intent, "vm")
	if !captured || park != nil || vm.calls != 1 || vm.image != "stock" {
		t.Fatalf("rescue: captured %t, park %v, calls %d, image %q", captured, park, vm.calls, vm.image)
	}
	if intent.Captured == nil || intent.Captured.Wake != 4 || entry.end.Captured == nil {
		t.Fatalf("release intent %+v; want one from the capture at wake 4", intent.Captured)
	}
	if ok, _ := s.proveTimed(ctx, entry, seen, "vm", true, nil); !ok {
		t.Fatal("the checks of the rescued release failed")
	}
	intent = *entry.end
	if !s.publishCaptured(ctx, entry, &intent, "vm") || len(f.git.published) != 1 {
		t.Fatalf("publish of the rescued work: %d", len(f.git.published))
	}
	if err := s.destroyWithState(ctx, f.run.ID, "vm"); err != nil || !f.vm.removed || f.vm.boots != 0 {
		t.Fatalf("removal: removed %t, boots %d, %v", f.vm.removed, f.vm.boots, err)
	}
}

// TestARescueNeedsItsSettingsAndAStoppedLocalRelease starts no rescue VM
// without the stock image, a runtime that has one, a release under way or
// a local VM, or under an operator's hold.
func TestARescueNeedsItsSettingsAndAStoppedLocalRelease(t *testing.T) {
	cases := map[string]func(*Scheduler, *supervised, *endIntent){
		"no stock image": func(s *Scheduler, _ *supervised, _ *endIntent) { s.cfg.DefaultStandardImage = "" },
		"no rescue":      func(s *Scheduler, _ *supervised, _ *endIntent) { s.cfg.Runtime = s.cfg.Runtime.(*rescueVM).captureVM },
		"no capture":     func(s *Scheduler, _ *supervised, _ *endIntent) { s.capture = nil },
		"a close took over": func(_ *Scheduler, e *supervised, _ *endIntent) {
			e.end.Kind = endKindEnding
		},
		"an end": func(_ *Scheduler, _ *supervised, i *endIntent) { i.Kind = endKindEnding },
		"held": func(s *Scheduler, e *supervised, _ *endIntent) {
			s.operatorHolds = map[domain.RunID]store.RunHold{e.runID: {}}
		},
		"another machine": func(s *Scheduler, _ *supervised, _ *endIntent) {
			r := s.cfg.Store.(pointRunStore)
			r.run.Machine = "worker"
			s.cfg.Store = r
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCapturedFixture(t)
			s, entry, vm, git, _ := rescueScheduler(t, f)
			intent := *entry.end
			change(s, entry, &intent)
			if captured, park := s.rescueRelease(t.Context(), entry, &intent, "vm"); captured || park != nil || vm.calls != 0 || git.reads != 0 {
				t.Fatalf("rescue: captured %t, park %v, calls %d, reads %d", captured, park, vm.calls, git.reads)
			}
		})
	}
}

// TestARescueThatDoesNotFinishKeepsTheSandbox keeps the stopped VM, its
// checkouts and no capture when the rescue VM never read them, read them
// and then failed, saw the VM run, timed out, or read them while the
// capture could not be recorded: no earlier capture stands in.
func TestARescueThatDoesNotFinishKeepsTheSandbox(t *testing.T) {
	cases := map[string]func(*Scheduler, *rescueVM, *rescueGit){
		"no lane":  func(_ *Scheduler, v *rescueVM, _ *rescueGit) { v.lane = errors.New("the rescue lane is busy") },
		"updating": func(s *Scheduler, _ *rescueVM, _ *rescueGit) { s.startsClosed = true },
		"teardown": func(_ *Scheduler, v *rescueVM, _ *rescueGit) {
			v.answer = func(error) error { return errors.New("teardown failed") }
		},
		"teardown after a failed read": func(_ *Scheduler, v *rescueVM, g *rescueGit) {
			g.unreadable = errors.New("bad superblock")
			v.answer = func(err error) error { return errors.Join(err, errors.New("teardown failed")) }
		},
		"ran":       func(_ *Scheduler, v *rescueVM, _ *rescueGit) { v.ran = true },
		"timed out": func(_ *Scheduler, _ *rescueVM, g *rescueGit) { g.unreadable = context.DeadlineExceeded },
		"no record": func(s *Scheduler, _ *rescueVM, _ *rescueGit) { s.captures = failingCaptures{s.captures} },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			f := newCapturedFixture(t)
			s, entry, vm, git, seen := rescueScheduler(t, f)
			if name == "no record" {
				// An earlier capture of the same wake must not stand in.
				s.capture, f.vm.saved = f.git, false
				if !f.sleep(t, s, entry) {
					t.Fatal("no earlier capture")
				}
				s.capture = git
			}
			change(s, vm, git)
			intent := *entry.end
			if captured, park := s.rescueRelease(ctx, entry, &intent, "vm"); captured || park != nil {
				t.Fatalf("rescue: captured %t, park %v", captured, park)
			}
			if intent.Captured != nil || entry.end.Captured != nil {
				t.Fatalf("release intent %+v from an unfinished rescue", intent.Captured)
			}
			if ok, _ := s.proveTimed(ctx, entry, seen, "vm", false, nil); ok || entry.end != nil {
				t.Fatalf("a release with nothing saved went on: %t", ok)
			}
			if f.vm.removed || len(f.git.published) != 0 {
				t.Fatalf("removed %t, published %d", f.vm.removed, len(f.git.published))
			}
		})
	}
}

// TestARescueThatCannotReadTheCheckoutsParksThemWhole parks every
// checkout of the VM a rescue VM could not read, at the wake it read, and
// parks nothing of a VM that ran since.
func TestARescueThatCannotReadTheCheckoutsParksThemWhole(t *testing.T) {
	ctx := t.Context()
	for _, ran := range []bool{false, true} {
		t.Run(fmt.Sprintf("ran %t", ran), func(t *testing.T) {
			f := newCapturedFixture(t)
			s, entry, _, git, seen := rescueScheduler(t, f)
			git.unreadable = errors.New("bad superblock")
			intent := *entry.end
			captured, park := s.rescueRelease(ctx, entry, &intent, "vm")
			if captured || park == nil || park.wake != 4 {
				t.Fatalf("rescue: captured %t, park %+v", captured, park)
			}
			if ok, _ := s.proveTimed(ctx, entry, seen, "vm", true, park); !ok || entry.end.Park == nil || entry.end.Park.Wake != 4 {
				t.Fatalf("the park was not recorded: %t, %+v", ok, entry.end)
			}
			if ran {
				f.vm.wake++
			}
			err := s.destroyWithState(ctx, f.run.ID, "vm")
			if ran == (err == nil) || ran == f.vm.removed {
				t.Fatalf("removal of a VM that ran %t: removed %t, %v", ran, f.vm.removed, err)
			}
			parked, err := f.db.HasParkedCheckouts(ctx, f.run.ID)
			if err != nil || parked == ran || f.vm.boots != 0 || git.reads != 1 {
				t.Fatalf("parked %t, boots %d, reads %d, %v", parked, f.vm.boots, git.reads, err)
			}
		})
	}
}

// TestAPersonsUseTakesBackARescuedRelease takes back a rescued release a
// person used before its last check: nothing is published or removed.
func TestAPersonsUseTakesBackARescuedRelease(t *testing.T) {
	ctx := t.Context()
	f := newCapturedFixture(t)
	s, entry, _, _, seen := rescueScheduler(t, f)
	intent := *entry.end
	if captured, _ := s.rescueRelease(ctx, entry, &intent, "vm"); !captured {
		t.Fatal("rescue refused")
	}
	entry.end.StartAfter = true
	if ok, startAfter := s.proveTimed(ctx, entry, seen, "vm", true, nil); ok || !startAfter || entry.end != nil {
		t.Fatalf("a rescued release a person used went on: %t", ok)
	}
	if len(f.git.published) != 0 || f.vm.removed {
		t.Fatalf("published %d, removed %t", len(f.git.published), f.vm.removed)
	}
}
