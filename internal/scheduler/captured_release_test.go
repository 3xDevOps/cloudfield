package scheduler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// captureVM is a session VM with a state disk at disk, empty for none, on
// its wake. Its guest answers while it runs; Pause freezes its session and
// Resume thaws it on a new wake, as the VM runtime's do. A boot for capture
// is counted and refused.
type captureVM struct {
	runtime.Runtime
	disk                   string
	wake                   uint64
	frozen, saved, removed bool
	boots, thaws           int
	failPause              bool
}

func (v *captureVM) Pause(context.Context, runtime.ID) error {
	if v.failPause || v.saved {
		return errors.New("pause refused")
	}
	v.frozen = true
	return nil
}

func (v *captureVM) Resume(context.Context, runtime.ID) error {
	v.frozen = false
	v.wake++
	v.thaws++
	return nil
}

func (v *captureVM) FrozenWake(context.Context, runtime.ID) (uint64, error) {
	if !v.frozen || v.saved {
		return 0, errors.New("not frozen")
	}
	return v.wake, nil
}

func (v *captureVM) visit(visit func(*os.File, uint64, bool) error) error {
	if v.disk == "" {
		return visit(nil, v.wake, true)
	}
	f, err := os.Open(v.disk)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return visit(f, v.wake, true)
}

func (v *captureVM) WithStoppedState(_ context.Context, _ runtime.ID, visit func(*os.File, uint64, bool) error) error {
	switch {
	case v.removed:
		return runtime.ErrNotFound
	case !v.saved:
		return errors.New("not stopped")
	}
	return v.visit(visit)
}

func (v *captureVM) DestroyWithState(_ context.Context, _ runtime.ID, visit func(*os.File, uint64, bool) error) error {
	if v.removed {
		return nil
	}
	if err := v.visit(visit); err != nil {
		return err
	}
	v.removed = true
	return nil
}

func (v *captureVM) BootForCapture(context.Context, runtime.ID) error {
	v.boots++
	return errors.New("booted")
}

func (v *captureVM) EndCapture(runtime.ID) {}

// captureGit proves the tree and carry of every checkout but skip,
// through the guest of vm, which must run with its session frozen.
type captureGit struct {
	GitEngine
	vm                      *captureVM
	skip                    domain.RunID
	failPublic, failCapture bool
	refusal                 error
	published               [][]artifact.Receipt
	removed                 []domain.RunID
}

func (g *captureGit) IsVMCheckout(domain.RunID) bool { return true }

func (g *captureGit) CaptureWork(_ context.Context, r *domain.Run, c artifact.Capture) ([]artifact.Receipt, error) {
	if g.failCapture || g.vm.saved || !g.vm.frozen || c.Wake != g.vm.wake {
		return nil, fmt.Errorf("%w: the guest cannot stage the session's work", guest.ErrVMNotRunning)
	}
	var out []artifact.Receipt
	for _, key := range checkoutKeys(r) {
		if key == g.skip {
			continue
		}
		for _, kind := range []string{"tree", "carry"} {
			out = append(out, artifact.Receipt{
				Run: c.Run, Generation: c.Generation, Wake: c.Wake, Checkout: key, Kind: kind,
				Manifest: sha256.Sum256(fmt.Appendf(nil, "%s %s %d", key, kind, c.Wake)), Size: 1, At: c.At, Clean: c.Clean,
			})
		}
	}
	return out, nil
}

func (g *captureGit) PublishCaptured(_ context.Context, _ *domain.Run, receipts []artifact.Receipt, _ string, _ domain.GitIdentity, _ []byte) (string, error) {
	g.published = append(g.published, receipts)
	if g.refusal != nil {
		return "", fmt.Errorf("checkout %s: %w", receipts[len(receipts)-1].Checkout, g.refusal)
	}
	if g.failPublic {
		return "0123456789abcdef0123456789abcdef01234567", errors.New("publish of an extra checkout failed")
	}
	return "0123456789abcdef0123456789abcdef01234567", nil
}

func (g *captureGit) RemoveParkedCheckouts(_ context.Context, _ domain.RunID, keys []domain.RunID) error {
	g.removed = keys
	return nil
}

func (g *captureGit) FlattenVMCheckout(_ context.Context, key domain.RunID, dst string) (gitengine.FlatDisk, error) {
	if !g.vm.saved || g.vm.removed {
		return gitengine.FlatDisk{}, errors.New("cannot read disk")
	}
	data := []byte("disk of " + key)
	return gitengine.FlatDisk{Path: dst, Digest: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}, os.WriteFile(dst, data, 0o600)
}

// failingParks fails the first fails retirements of parked images.
type failingParks struct {
	checkoutParks
	fails int
}

func (p *failingParks) SupersedeParks(ctx context.Context, run domain.RunID, keys []domain.RunID) error {
	if p.fails > 0 {
		p.fails--
		return errors.New("database is locked")
	}
	return p.checkoutParks.SupersedeParks(ctx, run, keys)
}

func (g *captureGit) RestoreVMCheckoutDisk(context.Context, domain.RunID, string, string, string, string) error {
	return errors.New("no restore")
}

type capturedFixture struct {
	data    string
	db      *store.DB
	run     domain.Run
	vm      *captureVM
	git     *captureGit
	objects *artifact.Folder
}

func newCapturedFixture(t *testing.T) *capturedFixture {
	t.Helper()
	ctx := t.Context()
	f := &capturedFixture{data: t.TempDir(), vm: &captureVM{wake: 4}}
	f.git = &captureGit{vm: f.vm}
	f.reopen(t)
	var err error
	if f.objects, err = artifact.OpenLocal(f.data); err != nil {
		t.Fatal(err)
	}
	ws := &domain.Workspace{Name: "workspace", BaseBranch: "main"}
	if err = f.db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	member := &domain.Member{DisplayName: "Member", PublicKey: testPublicKey(t), Color: "#e6194b", Role: domain.RoleCollaborator}
	if err = f.db.CreateMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	f.run = domain.Run{WorkspaceID: ws.ID, MemberID: member.ID, Task: "capture", Harness: "fake", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err = f.db.CreateRun(ctx, &f.run); err != nil {
		t.Fatal(err)
	}
	f.run.Extras = []domain.RunRepo{{Key: f.run.ID + "-r1"}}
	return f
}

// parkStale selects an earlier image of every checkout, as an earlier
// release that parked them left for the sandbox's next start.
func (f *capturedFixture) parkStale(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	at := time.Now().UTC().Add(-time.Hour)
	keys := checkoutKeys(&f.run)
	var receipts []artifact.Receipt
	for _, key := range keys {
		data := "stale image of " + string(key)
		p := artifact.Park{
			Point:    artifact.Point{Capture: artifact.Capture{Run: f.run.ID, Generation: f.run.VMGeneration, At: at, Wake: 2}, Size: int64(len(data)), Disk: sha256.Sum256([]byte(data))},
			Checkout: key, Reason: "carry failed", Readable: true,
		}
		receipt, err := f.db.ParkCheckout(ctx, f.objects, p, strings.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		receipts = append(receipts, receipt)
	}
	if err := f.db.SelectParks(ctx, f.run.ID, f.run.VMGeneration, 2, keys, receipts); err != nil {
		t.Fatal(err)
	}
}

// reopen opens the database again, as a server restart does.
func (f *capturedFixture) reopen(t *testing.T) {
	t.Helper()
	if f.db != nil {
		if err := f.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	db, err := storetest.OpenDurable(filepath.Join(f.data, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.db = db
}

func (f *capturedFixture) writeState(t *testing.T, s *Scheduler) {
	t.Helper()
	dir := s.vmStateDir(f.run.ID, false)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStateDirs(dir, []string{"agent/state"}); err != nil {
		t.Fatal(err)
	}
	f.vm.disk = filepath.Join(dir, "disk.img")
	if err := os.WriteFile(f.vm.disk, []byte("state at wake 4"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sleep stages the session's work while it is frozen, saves the VM and
// reads it stopped, as a sleep does; staged reports whether work was
// staged.
func (f *capturedFixture) sleep(t *testing.T, s *Scheduler, entry *supervised) (staged bool) {
	t.Helper()
	work := s.stageWork(t.Context(), entry, "vm")
	f.vm.saved = true
	if err := s.captureStoppedState(t.Context(), f.run.ID, "vm", work); err != nil {
		t.Fatal(err)
	}
	return work != nil
}

// scheduler is the server as it starts, with a release of the session
// recorded and not yet begun.
func (f *capturedFixture) scheduler(t *testing.T) (*Scheduler, *supervised) {
	t.Helper()
	bus, err := events.NewInProc(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bus.Close() })
	entry := &supervised{runID: f.run.ID, containerID: "vm", end: &endIntent{Kind: endKindReleasing, Prefix: "wip: "}}
	s := &Scheduler{
		cfg: Config{
			Runtime: f.vm, Git: f.git, Bus: bus, StateDir: f.data,
			StateObjects: f.objects, StatePoints: f.db, Store: pointRunStore{Store: f.db, run: f.run},
			Now: time.Now,
		},
		capture: f.git, captures: f.db, images: f.git, parks: f.db,
		runs: map[domain.RunID]*supervised{f.run.ID: entry},
	}
	return s, entry
}

// TestACapturedReleaseRemovesTheStoppedSandboxWithoutABoot captures the
// work of a stopped VM at its save, restarts, and releases it: the final
// commit comes from the stored receipts, and the VM goes without a boot
// once its wake and state disk are checked again under its lock.
func TestACapturedReleaseRemovesTheStoppedSandboxWithoutABoot(t *testing.T) {
	ctx := t.Context()
	f := newCapturedFixture(t)
	s, entry := f.scheduler(t)
	f.writeState(t, s)
	if !f.sleep(t, s, entry) || !f.vm.frozen || f.vm.thaws != 0 {
		t.Fatalf("staged work leaves the session frozen through its save: frozen %t, thaws %d", f.vm.frozen, f.vm.thaws)
	}
	f.reopen(t)
	s, entry = f.scheduler(t)
	intent := *entry.end
	ok := s.releaseCaptured(ctx, entry, &intent, "vm")
	if !ok || f.vm.boots != 0 || intent.Captured == nil || intent.Published != "" || len(f.git.published) != 0 {
		t.Fatalf("captured release chosen: ok %t, boots %d, intent %+v, published %d", ok, f.vm.boots, intent, len(f.git.published))
	}
	if !s.publishCaptured(ctx, entry, &intent, "vm") || intent.Published == "" || entry.end.Published != intent.Published {
		t.Fatalf("captured release published: %+v", intent)
	}
	if len(f.git.published) != 1 || len(f.git.published[0]) != 4 ||
		slices.ContainsFunc(f.git.published[0], func(r artifact.Receipt) bool { return r.Kind == "state" }) {
		t.Fatalf("published from %+v; want the tree and carry of both checkouts", f.git.published)
	}
	if entry.end.Captured == nil || *entry.end.Captured != *intent.Captured {
		t.Fatalf("recorded intent %+v, want %+v", entry.end.Captured, intent.Captured)
	}
	if err := s.proveCaptured(ctx, f.run.ID, *intent.Captured); err != nil {
		t.Fatal(err)
	}
	if err := s.destroyWithState(ctx, f.run.ID, "vm"); err != nil || !f.vm.removed {
		t.Fatalf("removal: removed %t, %v", f.vm.removed, err)
	}
	if _, found, err := f.db.ReleasedTree(ctx, f.run.ID); err != nil || found {
		t.Fatalf("released before the checkouts went: %t, %v", found, err)
	}
	// A restart between the VM's removal and the checkouts' keeps the
	// receipts the removal checked; marking them is repeated safely.
	f.reopen(t)
	for range 2 {
		if err := f.db.ReleaseCapture(ctx, f.run.ID, f.run.VMGeneration, f.vm.wake, checkoutKeys(&f.run)); err != nil {
			t.Fatal(err)
		}
	}
	released := func() artifact.Receipt {
		t.Helper()
		tree, found, err := f.db.ReleasedTree(ctx, f.run.ID)
		if err != nil || !found || tree.Checkout != f.run.ID || tree.Kind != "tree" || tree.Wake != 4 {
			t.Fatalf("released tree %+v, %t, %v", tree, found, err)
		}
		return tree
	}
	kept := released()
	// A failed start of the next sandbox keeps what the release kept, and
	// no later release can take it for that sandbox's capture.
	if err := f.db.ForgetCapture(ctx, f.run.ID, false); err != nil {
		t.Fatal(err)
	}
	if released() != kept {
		t.Fatal("a failed start changed the released tree")
	}
	f.vm.removed = false
	s, entry = f.scheduler(t)
	intent = *entry.end
	if ok := s.releaseCaptured(ctx, entry, &intent, "vm"); ok {
		t.Fatal("a new sandbox was released from the work an earlier release kept")
	}
	if err := f.db.ForgetCapture(ctx, f.run.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, found, err := f.db.ReleasedTree(ctx, f.run.ID); err != nil || found {
		t.Fatalf("an earlier release's tree after a new sandbox: %t, %v", found, err)
	}
	if f.vm.boots != 0 {
		t.Fatalf("booted %d times", f.vm.boots)
	}
}

// TestACapturedReleaseRefusesStaleOrIncompleteWork leaves to a boot, or
// keeps, every sandbox whose captured work does not match it.
func TestACapturedReleaseRefusesStaleOrIncompleteWork(t *testing.T) {
	ctx := t.Context()
	t.Run("an extra checkout not captured", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.git.skip = f.run.Extras[0].Key
		s, entry := f.scheduler(t)
		f.sleep(t, s, entry)
		if got, err := f.db.CapturedWork(ctx, f.run.ID); err != nil || len(got) != 0 {
			t.Fatalf("incomplete capture recorded %d receipts, %v", len(got), err)
		}
		intent := *entry.end
		if ok := s.releaseCaptured(ctx, entry, &intent, "vm"); ok || len(f.git.published) != 0 {
			t.Fatal("released from an incomplete capture")
		}
	})
	t.Run("the sandbox woke since", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		f.sleep(t, s, entry)
		f.vm.wake++
		intent := *entry.end
		if ok := s.releaseCaptured(ctx, entry, &intent, "vm"); ok || len(f.git.published) != 0 {
			t.Fatal("released from the work of an earlier wake")
		}
	})
	t.Run("the state disk changed before removal", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		f.writeState(t, s)
		f.sleep(t, s, entry)
		intent := *entry.end
		if ok := s.releaseCaptured(ctx, entry, &intent, "vm"); !ok {
			t.Fatal("captured work refused")
		}
		if err := os.WriteFile(f.vm.disk, []byte("written after the capture"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := s.destroyWithState(ctx, f.run.ID, "vm"); err == nil || f.vm.removed {
			t.Fatalf("removed a VM whose state disk changed: %v", err)
		}
	})
	t.Run("the wake changed before removal", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		f.sleep(t, s, entry)
		intent := *entry.end
		if ok := s.releaseCaptured(ctx, entry, &intent, "vm"); !ok {
			t.Fatal("captured work refused")
		}
		f.vm.wake++
		if err := s.destroyWithState(ctx, f.run.ID, "vm"); err == nil || f.vm.removed {
			t.Fatalf("removed a VM that ran since its capture: %v", err)
		}
		if err := f.db.ReleaseCapture(ctx, f.run.ID, f.run.VMGeneration, f.vm.wake, checkoutKeys(&f.run)); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("released the work of another wake: %v", err)
		}
	})
	t.Run("a new sandbox forgets the capture", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		f.sleep(t, s, entry)
		if err := f.db.ForgetCapture(ctx, f.run.ID, false); err != nil {
			t.Fatal(err)
		}
		intent := *entry.end
		if ok := s.releaseCaptured(ctx, entry, &intent, "vm"); ok {
			t.Fatal("released from a forgotten capture")
		}
	})
	t.Run("a session on another machine", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.run.Machine = "worker-1"
		s, entry := f.scheduler(t)
		f.sleep(t, s, entry)
		intent := *entry.end
		if ok := s.releaseCaptured(ctx, entry, &intent, "vm"); ok {
			t.Fatal("released a remote sandbox from local captured work")
		}
	})
}

// TestStagingLeavesNoSessionFrozenAndNoStaleWork stages Git work only
// while the session is frozen and its guest answers, before the save, and
// keeps it only for the wake the save kept.
func TestStagingLeavesNoSessionFrozenAndNoStaleWork(t *testing.T) {
	ctx := t.Context()
	captured := func(t *testing.T, f *capturedFixture) int {
		t.Helper()
		got, err := f.db.CapturedWork(ctx, f.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	t.Run("the capture fails", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.git.failCapture = true
		s, entry := f.scheduler(t)
		if f.sleep(t, s, entry) || f.vm.frozen || f.vm.thaws != 1 || captured(t, f) != 0 {
			t.Fatalf("frozen %t, thaws %d after a failed capture", f.vm.frozen, f.vm.thaws)
		}
	})
	t.Run("the pause fails", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.vm.failPause = true
		s, entry := f.scheduler(t)
		if f.sleep(t, s, entry) || f.vm.frozen || f.vm.thaws != 0 || captured(t, f) != 0 {
			t.Fatalf("frozen %t, thaws %d after a refused pause", f.vm.frozen, f.vm.thaws)
		}
	})
	t.Run("the session was frozen already", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.vm.frozen = true
		s, entry := f.scheduler(t)
		if f.sleep(t, s, entry) || !f.vm.frozen || f.vm.thaws != 0 || captured(t, f) != 0 {
			t.Fatalf("frozen %t, thaws %d for a session frozen before", f.vm.frozen, f.vm.thaws)
		}
	})
	t.Run("the session ran between the capture and the save", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		work := s.stageWork(ctx, entry, "vm")
		if work == nil {
			t.Fatal("nothing staged")
		}
		s.thawStaged(ctx, f.run.ID, "vm")
		f.vm.saved = true
		if err := s.captureStoppedState(ctx, f.run.ID, "vm", work); err != nil {
			t.Fatal(err)
		}
		if captured(t, f) != 0 {
			t.Fatal("kept work staged before a thaw")
		}
	})
	t.Run("a save with nothing staged", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, _ := f.scheduler(t)
		f.vm.saved = true
		if err := s.captureStoppedState(ctx, f.run.ID, "vm", nil); err != nil {
			t.Fatal(err)
		}
		if captured(t, f) != 0 {
			t.Fatal("captured work of a VM its guest could no longer answer for")
		}
	})
}

// TestAReclaimAfterTheCaptureKeepsTheCapturedRelease stops a saved VM for
// disk space after its work was captured, which records its state disk
// again on the same wake, later: the release still removes the VM and
// leaves a recovery point of that disk.
func TestAReclaimAfterTheCaptureKeepsTheCapturedRelease(t *testing.T) {
	ctx := t.Context()
	f := newCapturedFixture(t)
	s, entry := f.scheduler(t)
	f.writeState(t, s)
	if !f.sleep(t, s, entry) {
		t.Fatal("nothing staged")
	}
	time.Sleep(time.Millisecond)
	if err := s.captureStoppedState(ctx, f.run.ID, "vm", nil); err != nil {
		t.Fatal(err)
	}
	reclaimed, err := f.db.StatePoints(ctx, f.run.ID)
	if err != nil || len(reclaimed) != 2 || reclaimed[0].Wake != 4 || !reclaimed[0].At.After(reclaimed[1].At) {
		t.Fatalf("state points after the reclaim: %+v, %v", reclaimed, err)
	}
	f.reopen(t)
	s, entry = f.scheduler(t)
	intent := *entry.end
	if !s.releaseCaptured(ctx, entry, &intent, "vm") || intent.Captured == nil {
		t.Fatal("captured work refused after a reclaim on its wake")
	}
	if !s.publishCaptured(ctx, entry, &intent, "vm") {
		t.Fatal("captured work not published after a reclaim on its wake")
	}
	if err = s.destroyWithState(ctx, f.run.ID, "vm"); err != nil || !f.vm.removed {
		t.Fatalf("removal after a reclaim: removed %t, %v", f.vm.removed, err)
	}
	points, err := f.db.StatePoints(ctx, f.run.ID)
	if err != nil || len(points) == 0 || points[0].Wake != 4 || points[0].Disk != reclaimed[0].Disk {
		t.Fatalf("state points after the removal: %+v, %v", points, err)
	}
	if err = f.objects.CheckState(ctx, points[0]); err != nil {
		t.Fatalf("recovery point of the removed VM: %v", err)
	}
	if err = f.db.ReleaseCapture(ctx, f.run.ID, f.run.VMGeneration, 4, checkoutKeys(&f.run)); err != nil {
		t.Fatal(err)
	}
	if f.vm.boots != 0 {
		t.Fatalf("booted %d times", f.vm.boots)
	}
}

// timed makes the release of entry a timed one whose checks pass, and
// returns what its check saw.
func timed(s *Scheduler, entry *supervised) timedIntent {
	asleep := time.Now().Add(-2 * time.Hour)
	s.cfg.Now = time.Now
	s.cfg.WorkProof, s.cfg.ReturnProof = &proofs{}, &proofs{}
	s.acp = newACPDriver(s)
	r := s.cfg.Store.(pointRunStore)
	r.run.Harness = "claude"
	s.cfg.Store = r
	s.cfg.FinishedReleaseAfter = time.Hour
	entry.status, entry.activity, entry.launchMode = domain.RunNeedsAttention, domain.ActivityFinished, r.run.Mode
	entry.agentSessionID = "conversation-1"
	entry.asleepSince, entry.lastUsed = asleep, asleep
	entry.timed = timedClock{Rule: timedFinished, Finished: asleep, Due: asleep.Add(s.cfg.FinishedReleaseAfter)}
	seen := timedIntent{Rule: timedFinished, Due: entry.timed.Due, Sandbox: sandboxInstance(entry), Asleep: asleep, Base: entry.lastUsed}
	entry.end.Timed = &seen
	return seen
}

// TestATimedCapturedReleasePublishesOnlyPastItsLastCheck moves no branch
// before the last check of a timed release has passed and its removal is
// recorded: a release taken back there leaves the branch where the
// sandbox's HEAD is.
func TestATimedCapturedReleasePublishesOnlyPastItsLastCheck(t *testing.T) {
	ctx := t.Context()
	t.Run("taken back", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		f.sleep(t, s, entry)
		seen := timed(s, entry)
		intent := *entry.end
		if !s.releaseCaptured(ctx, entry, &intent, "vm") {
			t.Fatal("captured work refused")
		}
		entry.end.StartAfter = true
		if ok, _ := s.proveTimed(ctx, entry, seen, "vm", true, nil); ok || entry.end != nil {
			t.Fatalf("a release a person took back went on: %t", ok)
		}
		if len(f.git.published) != 0 || f.vm.boots != 0 {
			t.Fatalf("published %d times, booted %d, for a release taken back", len(f.git.published), f.vm.boots)
		}
	})
	t.Run("checked", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		f.sleep(t, s, entry)
		seen := timed(s, entry)
		intent := *entry.end
		if !s.releaseCaptured(ctx, entry, &intent, "vm") {
			t.Fatal("captured work refused")
		}
		if ok, _ := s.proveTimed(ctx, entry, seen, "vm", true, nil); !ok {
			t.Fatal("the checks of a timed captured release failed")
		}
		sc, err := s.readSidecar(f.run.ID)
		if err != nil || sc.Ending == nil || sc.Ending.Step != protocol.SandboxStepRemove || sc.Ending.Captured == nil {
			t.Fatalf("recorded end %+v, %v; want its removal recorded with its capture", sc.Ending, err)
		}
		if len(f.git.published) != 0 {
			t.Fatal("published before the release passed its last check")
		}
		// A restart past that point publishes and removes, with no check
		// left to take it back.
		f.reopen(t)
		s, entry = f.scheduler(t)
		entry.end = sc.Ending
		intent = *entry.end
		if !s.publishCaptured(ctx, entry, &intent, "vm") || len(f.git.published) != 1 {
			t.Fatalf("publish after the recorded removal: %d", len(f.git.published))
		}
		if err = s.destroyWithState(ctx, f.run.ID, "vm"); err != nil || !f.vm.removed || f.vm.boots != 0 {
			t.Fatalf("removal: removed %t, booted %d, %v", f.vm.removed, f.vm.boots, err)
		}
	})
}

// TestAFailedCapturedPublishKeepsTheSandboxAsleep keeps a release whose
// publish of any checkout failed on its captured work: it never boots the
// VM, whose HEAD may lag a branch the publish moved.
func TestAFailedCapturedPublishKeepsTheSandboxAsleep(t *testing.T) {
	ctx := t.Context()
	f := newCapturedFixture(t)
	f.git.failPublic = true
	s, entry := f.scheduler(t)
	f.sleep(t, s, entry)
	intent := *entry.end
	if !s.releaseCaptured(ctx, entry, &intent, "vm") || intent.Captured == nil || entry.end.Captured == nil {
		t.Fatal("captured work refused before any publish")
	}
	if f.vm.boots != 0 || f.vm.removed {
		t.Fatalf("booted %d times, removed %t", f.vm.boots, f.vm.removed)
	}
	if s.publishCaptured(ctx, entry, &intent, "vm") || intent.Published != "" || entry.end.Captured == nil || entry.end.Park != nil || entry.end.RetryAt.IsZero() {
		t.Fatalf("a failed publish went on: %+v", entry.end)
	}
	// The next try publishes the same receipts, from the same stopped VM.
	f.reopen(t)
	f.git.failPublic = false
	s, retried := f.scheduler(t)
	retried.end = entry.end
	intent = *retried.end
	if !s.publishCaptured(ctx, retried, &intent, "vm") || intent.Published == "" {
		t.Fatal("the publish was not tried again")
	}
	if len(f.git.published) != 2 || !slices.Equal(f.git.published[0], f.git.published[1]) {
		t.Fatalf("published %+v; want the same receipts twice", f.git.published)
	}
	if err := s.destroyWithState(ctx, f.run.ID, "vm"); err != nil || !f.vm.removed || f.vm.boots != 0 {
		t.Fatalf("removal: removed %t, booted %d, %v", f.vm.removed, f.vm.boots, err)
	}
}

func TestACapturedReleaseRetriesAnUnrecordedRemovalFromSave(t *testing.T) {
	f := newCapturedFixture(t)
	s, entry := f.scheduler(t)
	entry.end.Step = protocol.SandboxStepSave
	entry.end.Captured = &capturedRelease{Generation: f.run.VMGeneration, Wake: f.vm.wake}
	s.cfg.StateDir = filepath.Join(t.TempDir(), "missing")
	remove := func(i *endIntent) { i.Step = protocol.SandboxStepRemove }
	err := s.persistEnd(entry, remove)
	if err == nil {
		t.Fatal("recorded removal without a state directory")
	}
	s.retryEnd(entry, err)
	if entry.end.Step != protocol.SandboxStepSave || entry.end.Captured == nil {
		t.Fatalf("a retry would skip recording the release before publication: %+v", entry.end)
	}
	s.cfg.StateDir = f.data
	if err = s.persistEnd(entry, remove); err != nil {
		t.Fatal(err)
	}
	sc, err := s.readSidecar(f.run.ID)
	if err != nil || sc.Ending == nil || sc.Ending.Step != protocol.SandboxStepRemove || sc.Ending.Captured == nil {
		t.Fatalf("recorded end after retry = %+v, %v", sc.Ending, err)
	}
}

// TestACapturedReleaseRetiresAStaleParkBeforeRemoval removes no sandbox
// released from captured work while an earlier parked image of its
// checkouts is still selected: its next start would restore that image
// over the commit the release published.
func TestACapturedReleaseRetiresAStaleParkBeforeRemoval(t *testing.T) {
	ctx := t.Context()
	kept := func(t *testing.T, f *capturedFixture) bool {
		t.Helper()
		has, err := f.db.HasParkedCheckouts(ctx, f.run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return has
	}
	t.Run("the retirement fails once", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.parkStale(t)
		s, entry := f.scheduler(t)
		s.parks = &failingParks{checkoutParks: f.db, fails: 1}
		f.sleep(t, s, entry)
		intent := *entry.end
		if !s.releaseCaptured(ctx, entry, &intent, "vm") {
			t.Fatal("captured work refused")
		}
		if s.publishCaptured(ctx, entry, &intent, "vm") || !kept(t, f) || entry.end.RetryAt.IsZero() {
			t.Fatal("the release went on to removal with the stale park still selected")
		}
		if intent.Published == "" || entry.end.Published != intent.Published {
			t.Fatalf("the publish was not recorded: %+v", entry.end)
		}
		if !s.publishCaptured(ctx, entry, &intent, "vm") || kept(t, f) {
			t.Fatal("the next try did not retire the stale park")
		}
		if len(f.git.published) != 1 {
			t.Fatalf("published %d times; want once", len(f.git.published))
		}
	})
	t.Run("a restart after the publish", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.parkStale(t)
		s, entry := f.scheduler(t)
		f.writeState(t, s)
		f.sleep(t, s, entry)
		intent := *entry.end
		if !s.releaseCaptured(ctx, entry, &intent, "vm") {
			t.Fatal("captured work refused")
		}
		// The publish was recorded; the server stopped before the stale
		// park was retired.
		c := *intent.Captured
		f.reopen(t)
		s, entry = f.scheduler(t)
		entry.end.Step, entry.end.Captured, entry.end.Published = protocol.SandboxStepRemove, &c, "0123456789abcdef0123456789abcdef01234567"
		intent = *entry.end
		if !s.publishCaptured(ctx, entry, &intent, "vm") || kept(t, f) || len(f.git.published) != 0 {
			t.Fatalf("after a restart: stale park kept %t, published %d times", kept(t, f), len(f.git.published))
		}
		if err := s.destroyWithState(ctx, f.run.ID, "vm"); err != nil || !f.vm.removed {
			t.Fatalf("removal: removed %t, %v", f.vm.removed, err)
		}
		// The next start reopens the published commit, with the state
		// disk the capture checked.
		selected, err := f.db.SelectedParks(ctx, f.run.ID)
		if err != nil || len(selected) != 0 {
			t.Fatalf("selected parks after the release: %d, %v", len(selected), err)
		}
		points, err := f.db.StatePoints(ctx, f.run.ID)
		if err != nil || len(points) == 0 || points[0].Wake != 4 {
			t.Fatalf("state points after the release: %+v, %v", points, err)
		}
		if err = f.objects.CheckState(ctx, points[0]); err != nil {
			t.Fatal(err)
		}
	})
}

func TestACapturedPublishPastItsBoundParksTheCheckouts(t *testing.T) {
	checkCapturedPark(t, gitengine.ErrCapturePublishBound)
}

func TestACapturedPublishRefusedByObjectChecksParksTheCheckouts(t *testing.T) {
	checkCapturedPark(t, gitengine.ErrObjectsRefused)
}

// A refusal can follow a successful publish of another checkout. Do not
// boot the VM or remove it before all checkouts are parked at this wake.
func checkCapturedPark(t *testing.T, refusal error) {
	t.Helper()
	ctx := t.Context()
	f := newCapturedFixture(t)
	f.git.refusal = refusal
	f.parkStale(t)
	s, entry := f.scheduler(t)
	f.writeState(t, s)
	f.sleep(t, s, entry)
	intent := *entry.end
	if !s.releaseCaptured(ctx, entry, &intent, "vm") {
		t.Fatal("captured work refused")
	}
	if err := s.persistEnd(entry, func(i *endIntent) { i.Step = protocol.SandboxStepRemove }); err != nil {
		t.Fatal(err)
	}
	intent = *entry.end
	if !s.publishCaptured(ctx, entry, &intent, "vm") || intent.Park == nil || intent.Published != "" || f.vm.boots != 0 {
		t.Fatalf("publish refused (%v): %+v, booted %d", refusal, intent, f.vm.boots)
	}
	sc, err := s.readSidecar(f.run.ID)
	if err != nil || sc.Ending == nil || sc.Ending.Park == nil || sc.Ending.Captured == nil || sc.Ending.Step != protocol.SandboxStepRemove ||
		!sc.Ending.Park.At.Equal(intent.Park.At) || sc.Ending.Park.Generation != f.run.VMGeneration || sc.Ending.Park.Reason == "" {
		t.Fatalf("recorded end %+v, %v; want the park recorded with the capture", sc.Ending, err)
	}
	// The park keeps the capture's checks: a VM that ran since stays.
	f.vm.wake++
	if err = s.destroyWithState(ctx, f.run.ID, "vm"); err == nil || f.vm.removed {
		t.Fatalf("parked and removed a VM that ran since its capture: %v", err)
	}
	f.vm.wake--
	// A restart takes up the recorded park and publishes nothing more.
	f.reopen(t)
	s, entry = f.scheduler(t)
	entry.end = sc.Ending
	intent = *entry.end
	published := len(f.git.published)
	if !s.publishCaptured(ctx, entry, &intent, "vm") || len(f.git.published) != published {
		t.Fatal("a recorded park was published again")
	}
	capture := newSchedulerEvidenceCapture(f.run.WorkspaceID)
	capture.refusal = errors.New("cannot stage evidence from a stopped VM")
	s.UseEvidence(capture)
	// A close can join the release before it removes the stopped VM.
	if err = s.captureFinishEvidence(ctx, f.run.ID, domain.RunMerged, "park"); err != nil || len(capture.reqs) != 0 {
		t.Errorf("close during parking: evidence requests %d, %v", len(capture.reqs), err)
	}
	if err = s.removeCheckoutByRule(ctx, &f.run, "cleanup:park"); !errors.Is(err, errIncompletePark) || len(f.git.removed) != 0 {
		t.Fatalf("checkout cleanup before this park was selected: removed %v, %v", f.git.removed, err)
	}
	if err = s.destroyWithState(ctx, f.run.ID, "vm"); err != nil || !f.vm.removed {
		t.Fatalf("removal: removed %t, %v", f.vm.removed, err)
	}
	selected, err := f.db.SelectedParks(ctx, f.run.ID)
	if err != nil || len(selected) != 2 {
		t.Fatalf("selected parks: %d, %v", len(selected), err)
	}
	for key, p := range selected {
		if p.Wake != 4 || !p.At.Equal(intent.Park.At) || !p.Readable {
			t.Fatalf("park of %s: %+v; want this release's image of wake 4", key, p)
		}
	}
	if err = s.checkParkSelection(ctx, f.run.ID, *intent.Park); err != nil {
		t.Fatal(err)
	}
	points, err := f.db.StatePoints(ctx, f.run.ID)
	if err != nil || len(points) == 0 || points[0].Wake != 4 {
		t.Fatalf("state points: %+v, %v", points, err)
	}
	if err = f.objects.CheckState(ctx, points[0]); err != nil {
		t.Fatal(err)
	}
	if err = s.removeCheckoutByRule(ctx, &f.run, "cleanup:park"); err != nil || !slices.Equal(f.git.removed, checkoutKeys(&f.run)) || len(capture.reqs) != 0 {
		t.Fatalf("parked checkout cleanup: removed %v, evidence requests %d, %v", f.git.removed, len(capture.reqs), err)
	}
	if f.vm.boots != 0 {
		t.Fatalf("booted %d times", f.vm.boots)
	}
}
