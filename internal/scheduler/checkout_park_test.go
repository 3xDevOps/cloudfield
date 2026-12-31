package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/gitengine"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

type parkRuntime struct {
	checkoutImages
	runtime.Runtime
	disk             *os.File
	stopped, removed bool
	fail             domain.RunID
	mu               sync.Mutex
	restored         map[domain.RunID]string
	resets           map[domain.RunID]string
	slow             func(context.Context, domain.RunID) error
}

func (v *parkRuntime) DestroyWithState(_ context.Context, _ runtime.ID, visit func(*os.File, uint64, bool) error) error {
	if v.removed {
		return nil
	}
	v.stopped = true
	if v.disk != nil {
		if _, err := v.disk.Seek(0, 0); err != nil {
			return err
		}
	}
	if err := visit(v.disk, 3, true); err != nil {
		return err
	}
	v.removed = true
	return nil
}

func (v *parkRuntime) FlattenVMCheckout(_ context.Context, key domain.RunID, dst string) (gitengine.FlatDisk, error) {
	if !v.stopped || v.removed || v.fail == key {
		return gitengine.FlatDisk{}, errors.New("cannot read disk")
	}
	data := []byte("disk of " + key)
	return gitengine.FlatDisk{Path: dst, Digest: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}, os.WriteFile(dst, data, 0o600)
}

func (v *parkRuntime) RestoreVMCheckoutDisk(ctx context.Context, key domain.RunID, src, digest, resetAfter, agent string) error {
	data, err := os.ReadFile(src)
	if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256(data)) {
		return errors.New("wrong disk")
	}
	if v.slow != nil {
		if err = v.slow(ctx, key); err != nil {
			return err
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.restored[key] = string(data)
	if resetAfter != "" {
		v.resets[key] = resetAfter + " for " + agent
	}
	return nil
}

func TestParkedReleaseWaitsForEveryCheckoutAndRestoresOnlyMissingDisks(t *testing.T) {
	ctx := t.Context()
	data := t.TempDir()
	db, err := storetest.OpenDurable(filepath.Join(data, "server.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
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
	extra := r.ID + "-r1"
	r.Extras = []domain.RunRepo{{Key: extra}}
	req := &parkRequest{At: time.Now().UTC()}
	entry := &supervised{runID: r.ID, end: &endIntent{Kind: endKindReleasing, Park: req}}
	vm := &parkRuntime{fail: extra, restored: make(map[domain.RunID]string)}
	s := &Scheduler{cfg: Config{Runtime: vm, StateDir: data, StateObjects: objects, StatePoints: db, Store: pointRunStore{run: r}}, parks: db, images: vm, runs: map[domain.RunID]*supervised{r.ID: entry}}
	prior, err := db.CaptureState(ctx, objects, artifact.Capture{
		Run: r.ID, Generation: r.VMGeneration, Wake: 2, At: req.At.Add(-time.Hour),
	}, []string{"agent/state"}, strings.NewReader("older"))
	if err != nil {
		t.Fatal(err)
	}
	dir := s.vmStateDir(r.ID, false)
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = writeStateDirs(dir, []string{"agent/state"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "disk.img")
	if err = os.WriteFile(path, []byte("newer"), 0o600); err != nil {
		t.Fatal(err)
	}
	vm.disk, err = os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = vm.disk.Close() }()
	if err = s.destroyWithState(ctx, r.ID, "vm"); err == nil || vm.removed {
		t.Fatalf("incomplete park removed %v: %v", vm.removed, err)
	}
	if parks, readErr := db.SelectedParks(ctx, r.ID); readErr != nil || len(parks) != 0 {
		t.Fatalf("partial park selected: %+v, %v", parks, readErr)
	}
	vm.fail = ""
	if err = s.destroyWithState(ctx, r.ID, "vm"); err != nil || !vm.removed {
		t.Fatalf("complete park removed %v: %v", vm.removed, err)
	}
	if err = s.destroyWithState(ctx, r.ID, "vm"); err != nil {
		t.Fatalf("retry after VM removal: %v", err)
	}
	points, err := db.StatePoints(ctx, r.ID)
	if err != nil || len(points) != 2 || points[1].Manifest != prior.Manifest || points[0].Disk == prior.Disk {
		t.Fatalf("retry did not retain the distinct fallback: %v, %v", points, err)
	}
	blocks, err := filepath.Glob(filepath.Join(data, "artifacts", "*", hex.EncodeToString(points[0].Disk[:])+"*"))
	if err != nil || len(blocks) != 1 {
		t.Fatalf("newest disk block: %v, %v", blocks, err)
	}
	if err = os.Remove(blocks[0]); err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err = s.restoreMissingState(ctx, &r); err != nil {
		t.Fatal(err)
	}
	if got, readErr := os.ReadFile(path); readErr != nil || string(got) != "older" {
		t.Fatalf("recovered state after retry: %q, %v", got, readErr)
	}
	req.At = req.At.Add(time.Hour)
	if err = s.destroyWithState(ctx, r.ID, "vm"); err == nil {
		t.Fatal("accepted a previous release")
	}
	reopened := gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenReused}, {Key: extra, How: gitengine.ReopenAtTip}}
	if _, err = s.restoreCheckoutParks(ctx, &r, reopened, ""); err != nil || len(vm.restored) != 1 || vm.restored[extra] != "disk of "+string(extra) {
		t.Fatalf("restored %v: %v", vm.restored, err)
	}
}

func TestStartupClearsParkScratch(t *testing.T) {
	e := newTestEnv(t, nil)
	if err := e.sched.Close(); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(e.cfg.StateDir, ".park-")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "disk.raw"), []byte("unfinished"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.CreateTemp(e.cfg.StateDir, ".park-*")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(e.cfg.StateDir, ".park-notes")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := e.newScheduler(t, e.rt, newFakePTY())
	if err := s.recoverRuns(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, f.Name()} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("park scratch %s after startup: %v", p, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal(err)
	}
}
