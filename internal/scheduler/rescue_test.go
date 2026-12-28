package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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
	probe  error
	answer func(error) error
	ran    bool
}

func (v *rescueVM) CheckReleaseGuest(context.Context, runtime.ID) error { return v.probe }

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
	legacy     domain.RunID
	kept       bool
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

func (g *rescueGit) CanFlattenVMCheckout(key domain.RunID) error {
	if key == g.legacy {
		return fmt.Errorf("checkout disk base %w", gitengine.ErrDiskBaseUnrecorded)
	}
	return nil
}

func (g *rescueGit) RemoveRunCheckout(ctx context.Context, run domain.RunID) error {
	if g.legacy != "" {
		g.kept = true
		return gitengine.ErrCheckoutKept
	}
	return g.captureGit.RemoveRunCheckout(ctx, run)
}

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
	s.cfg.hostMemory = func() (uint64, uint64, error) { return 8 << 30, 6 << 30, nil }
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
	captured, park, _ := s.rescueRelease(ctx, entry, &intent, "vm")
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
			if captured, park, _ := s.rescueRelease(t.Context(), entry, &intent, "vm"); captured || park != nil || vm.calls != 0 || git.reads != 0 {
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
		"updating": func(s *Scheduler, _ *rescueVM, _ *rescueGit) { s.startsClosed = 1 },
		"teardown": func(_ *Scheduler, v *rescueVM, _ *rescueGit) {
			v.answer = func(error) error { return errors.New("teardown failed") }
		},
		"teardown after a failed read": func(_ *Scheduler, v *rescueVM, g *rescueGit) {
			g.unreadable = errors.New("bad superblock")
			v.answer = func(err error) error { return errors.Join(err, errors.New("teardown failed")) }
		},
		"ran":       func(_ *Scheduler, v *rescueVM, _ *rescueGit) { v.ran = true },
		"timed out": func(_ *Scheduler, _ *rescueVM, g *rescueGit) { g.unreadable = context.DeadlineExceeded },
		"older disk on a timed release": func(s *Scheduler, v *rescueVM, g *rescueGit) {
			g.legacy = s.cfg.Store.(pointRunStore).run.ID
			v.lane = missingRescueImage{v.wake}
		},
		"timeout at another wake": func(_ *Scheduler, v *rescueVM, _ *rescueGit) {
			v.answer = func(error) error { return expiredRescue{rescueMountFailure{wake: v.wake + 1}} }
		},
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
			if captured, park, err := s.rescueRelease(ctx, entry, &intent, "vm"); captured || park != nil || err == nil {
				t.Fatalf("rescue: captured %t, park %v, error %v", captured, park, err)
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
			captured, park, _ := s.rescueRelease(ctx, entry, &intent, "vm")
			if captured || park == nil || park.wake != 4 {
				t.Fatalf("rescue: captured %t, park %+v", captured, park)
			}
			if ok, _ := s.proveTimed(ctx, entry, seen, "vm", true, park); !ok || entry.end.Park == nil || entry.end.Park.Wake != 4 {
				t.Fatalf("the park was not recorded: %t, %+v", ok, entry.end)
			}
			capture := newSchedulerEvidenceCapture(f.run.WorkspaceID)
			s.UseEvidence(capture)
			if err := s.captureFinishEvidence(ctx, f.run.ID, domain.RunMerged, "park"); err != nil || len(capture.reqs) != 0 {
				t.Errorf("close while parking: evidence requests %d, %v", len(capture.reqs), err)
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
			if !ran {
				other := *entry.end.Park
				other.Wake++
				if err = s.checkParkSelection(ctx, f.run.ID, other); !errors.Is(err, errIncompletePark) {
					t.Errorf("selected a park at another wake: %v", err)
				}
				if err = s.removeCheckoutByRule(ctx, &f.run, "cleanup:park"); err != nil || len(capture.reqs) != 0 || len(f.git.removed) != 2 {
					t.Errorf("park cleanup: removed %v, evidence requests %d, %v", f.git.removed, len(capture.reqs), err)
				}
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
	if captured, _, _ := s.rescueRelease(ctx, entry, &intent, "vm"); !captured {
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

func TestRescueRoomForOneBoot(t *testing.T) {
	ctx := t.Context()
	f := newCapturedFixture(t)
	s, entry, vm, _, _ := rescueScheduler(t, f)
	const total = 8 << 30
	floor := memoryFloor(total)
	available := floor + 1<<30 - 1
	s.cfg.hostMemory = func() (uint64, uint64, error) { return total, available, nil }
	intent := *entry.end
	if captured, park, _ := s.rescueRelease(ctx, entry, &intent, "vm"); captured || park != nil || vm.calls != 0 {
		t.Errorf("rescue without room: captured %t, park %v, calls %d", captured, park, vm.calls)
	}
	available++
	if err := s.fitMemory(ctx, available, floor, &memoryClaim{bytes: startupMemoryBytes}); !errors.Is(err, ErrMemoryPressure) {
		t.Errorf("ordinary start took the rescue reserve: %v", err)
	}
	if err := s.fitMemory(ctx, available+startupMemoryBytes, floor, &memoryClaim{bytes: startupMemoryBytes}); err != nil {
		t.Errorf("ordinary start with room for both: %v", err)
	}
	if captured, park, _ := s.rescueRelease(ctx, entry, &intent, "vm"); !captured || park != nil || vm.calls != 1 || s.admittedStarts() != 0 {
		t.Errorf("rescue at the limit: captured %t, park %v, calls %d, starts %d", captured, park, vm.calls, s.admittedStarts())
	}
	s.capture = nil
	if err := s.fitMemory(ctx, floor+startupMemoryBytes, floor, &memoryClaim{bytes: startupMemoryBytes}); err != nil {
		t.Errorf("reserved memory with capture off: %v", err)
	}
}

func TestRescueRoomAboveTheHostCPUReserve(t *testing.T) {
	cores := hostCores
	hostCores = func() (int, bool) { return 3, true }
	t.Cleanup(func() { hostCores = cores })
	ctx := t.Context()
	f := newCapturedFixture(t)
	s, _, _, _, _ := rescueScheduler(t, f)
	s.runs = nil
	s.awake.admitted = map[*domain.AwakeSession]struct{}{}
	if err := f.db.SetAwakeSettings(ctx, "", domain.AwakeSettings{CPUFloor: 1, HostCPUReserve: 1}); err != nil {
		t.Fatal(err)
	}
	first, err := s.admitAwake(ctx, domain.StartAsk{Run: "one", Member: f.run.MemberID})
	if err != nil {
		t.Fatal(err)
	}
	defer first.release()
	ask := domain.StartAsk{Run: "two", Member: f.run.MemberID}
	var refusal *AwakeRefusal
	if _, err = s.admitAwake(ctx, ask); !errors.As(err, &refusal) || !refusal.Room || refusal.Reserve != 2 {
		t.Fatalf("second start with rescue: %v", err)
	}
	s.cfg.Runtime = f.vm
	second, err := s.admitAwake(ctx, ask)
	if err != nil {
		t.Fatalf("second start without rescue: %v", err)
	}
	second.release()
}

func (v *rescueVM) Inspect(context.Context, runtime.ID) (runtime.ContainerInfo, error) {
	if v.removed {
		return runtime.ContainerInfo{}, runtime.ErrNotFound
	}
	return runtime.ContainerInfo{Exited: true}, nil
}

func TestARescueForAnExplicitRelease(t *testing.T) {
	for _, failure := range []string{"read", "teardown", "silent guest", "setup refused", "visit expired", "missing stock image", "older extra", "older extra after setup refusal", "older extra at another wake"} {
		t.Run(failure, func(t *testing.T) {
			f := newCapturedFixture(t)
			f.vm.saved = true
			vm := &rescueVM{captureVM: f.vm}
			git := &rescueGit{captureGit: f.git, unreadable: errors.New("cannot read checkout")}
			switch failure {
			case "older extra", "older extra after setup refusal", "older extra at another wake":
				git.legacy = f.run.Extras[0].Key
				switch failure {
				case "older extra after setup refusal":
					vm.lane = rescueMountFailure{wake: vm.wake}
				case "older extra at another wake":
					vm.lane = missingRescueImage{vm.wake - 1}
				default:
					vm.lane = missingRescueImage{vm.wake}
				}
			case "missing stock image":
				vm.lane = missingRescueImage{vm.wake}
			case "setup refused":
				vm.lane = rescueMountFailure{wake: vm.wake}
			case "visit expired":
				vm.answer = func(error) error { return expiredRescue{rescueMountFailure{wake: vm.wake}} }
			case "teardown":
				vm.answer = func(err error) error { return errors.Join(err, errors.New("stop failed")) }
			}
			e := newTestEnv(t, func(cfg *Config) {
				f.git.GitEngine, f.vm.Runtime = cfg.Git, cfg.Runtime
				cfg.Runtime, cfg.Git, cfg.StandardImage, cfg.DefaultStandardImage = vm, git, "pinned", "stock"
				cfg.StateObjects, cfg.StatePoints = f.objects, f.db
				cfg.Store = pointRunStore{Store: f.db, run: f.run}
				cfg.hostMemory = func() (uint64, uint64, error) { return 8 << 30, 6 << 30, nil }
			})
			s := e.sched
			entry := &supervised{
				runID: f.run.ID, workspaceID: f.run.WorkspaceID, memberID: f.run.MemberID,
				containerID: "vm", asleepSince: time.Now().Add(-time.Hour), status: domain.RunRunning,
				end: &endIntent{Kind: endKindReleasing, Actor: f.run.MemberID, Step: protocol.SandboxStepSave},
			}
			wantBoots := 1
			if failure == "silent guest" {
				entry.asleepSince, entry.exitObserved = time.Time{}, true
				vm.probe, wantBoots = errors.New("guest stopped answering"), 0
			}
			s.mu.Lock()
			s.runs[f.run.ID] = entry
			s.mu.Unlock()
			s.runEnd(entry)
			if vm.calls != 1 || vm.boots != wantBoots {
				t.Fatalf("boots %d, rescues %d", vm.boots, vm.calls)
			}
			if failure == "teardown" || failure == "older extra at another wake" {
				if vm.removed || len(git.removed) > 0 || entry.end == nil || entry.end.RetryAt.IsZero() {
					t.Fatalf("unconfirmed teardown: VM removed %t, checkouts removed %v, end %+v", vm.removed, git.removed, entry.end)
				}
				return
			}
			parks, err := f.db.SelectedParks(t.Context(), f.run.ID)
			if git.legacy != "" {
				if err != nil || len(parks) != 0 || !vm.removed || !git.kept || len(git.removed) != 0 || entry.end != nil {
					t.Fatalf("older checkout: parks %d, VM removed %t, kept %t, removed %v, end %+v, %v", len(parks), vm.removed, git.kept, git.removed, entry.end, err)
				}
				return
			}
			for _, p := range parks {
				if !p.Readable {
					t.Fatalf("no mount failed, yet %s is export only", p.Checkout)
				}
			}
			if err != nil || len(parks) != 2 || !vm.removed || len(git.removed) != 2 || entry.end != nil {
				t.Fatalf("parks %d, VM removed %t, checkouts removed %v, end %+v, %v", len(parks), vm.removed, git.removed, entry.end, err)
			}
		})
	}
}

type missingRescueImage struct{ wake uint64 }

func (missingRescueImage) Error() string                          { return "missing stock image" }
func (e missingRescueImage) RescueImageMissing() (string, uint64) { return "stock", e.wake }

type expiredRescue struct{ rescueMountFailure }

func (expiredRescue) Unwrap() error { return context.DeadlineExceeded }

type rescueMountFailure struct {
	wake uint64
	keys []string
}

func (e rescueMountFailure) Error() string                    { return "checkout mount failed" }
func (e rescueMountFailure) UnreadableCheckoutKeys() []string { return e.keys }
func (e rescueMountFailure) UnreadableCheckoutWake() uint64   { return e.wake }

func TestRescueParksOnlyTheUnmountedDiskForExport(t *testing.T) {
	ctx := t.Context()
	f := newCapturedFixture(t)
	s, entry, vm, git, seen := rescueScheduler(t, f)
	extra := f.run.Extras[0].Key
	failure := rescueMountFailure{vm.wake, []string{string(extra)}}
	intent := *entry.end
	for _, err := range []error{
		rescueMountFailure{0, failure.keys},
		errors.Join(rescueMountFailure{vm.wake, nil}, errors.New("teardown failed")),
		rescueMountFailure{vm.wake, []string{string(extra), string(extra)}},
		rescueMountFailure{vm.wake, []string{string(extra), "unknown"}},
		errors.Join(failure, errors.New("teardown failed")),
	} {
		vm.lane = err
		if captured, park, failureErr := s.rescueRelease(ctx, entry, &intent, "vm"); captured || park != nil || failureErr == nil {
			t.Fatalf("accepted incomplete result %#v", err)
		}
	}

	vm.lane = failure
	captured, park, err := s.rescueRelease(ctx, entry, &intent, "vm")
	if captured || park == nil || err != nil || git.reads != 0 {
		t.Fatalf("mount failure: captured %t, park %v, reads %d, err %v", captured, park, git.reads, err)
	}
	if ok, _ := s.proveTimed(ctx, entry, seen, "vm", true, park); !ok || entry.end.Park == nil {
		t.Fatal("missing park intent")
	}
	data, err := json.Marshal(entry.end.Park)
	if err != nil {
		t.Fatal(err)
	}
	var req parkRequest
	if err = json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	s, entry = f.scheduler(t)
	entry.end.Park = &req
	if err = s.destroyWithState(ctx, f.run.ID, "vm"); err != nil {
		t.Fatal(err)
	}
	parks, err := s.selectedParks(ctx, f.run.ID)
	if err != nil || len(parks) != 2 || parks[extra].Readable || !parks[f.run.ID].Readable {
		t.Fatalf("selected parks: %+v, err %v", parks, err)
	}
	if err = s.checkParkSelection(ctx, f.run.ID, req); err != nil {
		t.Fatal(err)
	}
	req.Unreadable = nil
	if err = s.checkParkSelection(ctx, f.run.ID, req); !errors.Is(err, errIncompletePark) {
		t.Fatalf("accepted mismatched readability after restart: %v", err)
	}
	if err = s.parks.SupersedeParks(ctx, f.run.ID, checkoutKeys(&f.run)); err != nil {
		t.Fatal(err)
	}
	parks, err = s.selectedParks(ctx, f.run.ID)
	if err != nil || len(parks) != 1 || parks[extra].Checkout != extra {
		t.Fatalf("after next carry: %+v, err %v", parks, err)
	}
}
