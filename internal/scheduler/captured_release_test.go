package scheduler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// captureVM is a stopped VM with a state disk at disk, empty for none,
// on its wake. A boot for capture is counted and refused.
type captureVM struct {
	runtime.Runtime
	disk    string
	wake    uint64
	boots   int
	removed bool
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
	if v.removed {
		return runtime.ErrNotFound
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

// captureGit proves the tree and carry of every checkout but skip.
type captureGit struct {
	GitEngine
	skip      domain.RunID
	published [][]artifact.Receipt
	removed   []domain.RunID
}

func (g *captureGit) IsVMCheckout(domain.RunID) bool { return true }

func (g *captureGit) CaptureWork(_ context.Context, r *domain.Run, c artifact.Capture) ([]artifact.Receipt, error) {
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
	return "0123456789abcdef0123456789abcdef01234567", nil
}

func (g *captureGit) RemoveParkedCheckouts(_ context.Context, _ domain.RunID, keys []domain.RunID) error {
	g.removed = keys
	return nil
}

func (g *captureGit) FlattenVMCheckout(context.Context, domain.RunID, string) (gitengine.FlatDisk, error) {
	return gitengine.FlatDisk{}, errors.New("no flatten")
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
	f := &capturedFixture{data: t.TempDir(), vm: &captureVM{wake: 4}, git: &captureGit{}}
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

// reopen opens the database again, as a server restart does.
func (f *capturedFixture) reopen(t *testing.T) {
	t.Helper()
	if f.db != nil {
		if err := f.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.OpenDurable(filepath.Join(f.data, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.db = db
}

// writeState gives the session a state disk holding content.
func (f *capturedFixture) writeState(t *testing.T, s *Scheduler, content string) {
	t.Helper()
	dir := s.vmStateDir(f.run.ID, false)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeStateDirs(dir, []string{"agent/state"}); err != nil {
		t.Fatal(err)
	}
	f.vm.disk = filepath.Join(dir, "disk.img")
	if err := os.WriteFile(f.vm.disk, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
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
	s, _ := f.scheduler(t)
	f.writeState(t, s, "state at wake 4")
	if err := s.captureStoppedState(ctx, f.run.ID, "vm"); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	s, entry := f.scheduler(t)
	intent := *entry.end
	ok, saved := s.releaseCaptured(ctx, entry, &intent, "vm")
	if !ok || !saved || f.vm.boots != 0 || intent.Captured == nil || intent.Published == "" {
		t.Fatalf("captured release: ok %t, saved %t, boots %d, intent %+v", ok, saved, f.vm.boots, intent)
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
	if ok, _ := s.releaseCaptured(ctx, entry, &intent, "vm"); ok {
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
		if err := s.captureStoppedState(ctx, f.run.ID, "vm"); err != nil {
			t.Fatal(err)
		}
		if got, err := f.db.CapturedWork(ctx, f.run.ID); err != nil || len(got) != 0 {
			t.Fatalf("incomplete capture recorded %d receipts, %v", len(got), err)
		}
		intent := *entry.end
		if ok, _ := s.releaseCaptured(ctx, entry, &intent, "vm"); ok || len(f.git.published) != 0 {
			t.Fatal("released from an incomplete capture")
		}
	})
	t.Run("the sandbox woke since", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		if err := s.captureStoppedState(ctx, f.run.ID, "vm"); err != nil {
			t.Fatal(err)
		}
		f.vm.wake++
		intent := *entry.end
		if ok, _ := s.releaseCaptured(ctx, entry, &intent, "vm"); ok || len(f.git.published) != 0 {
			t.Fatal("released from the work of an earlier wake")
		}
	})
	t.Run("the state disk changed before removal", func(t *testing.T) {
		f := newCapturedFixture(t)
		s, entry := f.scheduler(t)
		f.writeState(t, s, "state at wake 4")
		if err := s.captureStoppedState(ctx, f.run.ID, "vm"); err != nil {
			t.Fatal(err)
		}
		intent := *entry.end
		if ok, _ := s.releaseCaptured(ctx, entry, &intent, "vm"); !ok {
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
		if err := s.captureStoppedState(ctx, f.run.ID, "vm"); err != nil {
			t.Fatal(err)
		}
		intent := *entry.end
		if ok, _ := s.releaseCaptured(ctx, entry, &intent, "vm"); !ok {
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
		if err := s.captureStoppedState(ctx, f.run.ID, "vm"); err != nil {
			t.Fatal(err)
		}
		if err := f.db.ForgetCapture(ctx, f.run.ID, false); err != nil {
			t.Fatal(err)
		}
		intent := *entry.end
		if ok, _ := s.releaseCaptured(ctx, entry, &intent, "vm"); ok {
			t.Fatal("released from a forgotten capture")
		}
	})
	t.Run("a session on another machine", func(t *testing.T) {
		f := newCapturedFixture(t)
		f.run.Machine = "worker-1"
		s, entry := f.scheduler(t)
		if err := s.captureStoppedState(ctx, f.run.ID, "vm"); err != nil {
			t.Fatal(err)
		}
		intent := *entry.end
		if ok, _ := s.releaseCaptured(ctx, entry, &intent, "vm"); ok {
			t.Fatal("released a remote sandbox from local captured work")
		}
	})
}
