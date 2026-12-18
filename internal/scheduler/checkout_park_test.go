package scheduler

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/artifact"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/gitengine"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

type parkRuntime struct {
	checkoutImages
	runtime.Runtime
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
	if err := visit(nil, 3, true); err != nil {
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
	db, err := store.OpenDurable(filepath.Join(data, "server.db"))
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
	s := &Scheduler{cfg: Config{Runtime: vm, StateDir: data, StateObjects: objects, Store: pointRunStore{run: r}}, parks: db, images: vm, runs: map[domain.RunID]*supervised{r.ID: entry}}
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
	req.At = req.At.Add(time.Hour)
	if err = s.destroyWithState(ctx, r.ID, "vm"); err == nil {
		t.Fatal("accepted a previous release")
	}
	reopened := gitengine.Reopened{{Key: r.ID, How: gitengine.ReopenReused}, {Key: extra, How: gitengine.ReopenAtTip}}
	if _, err = s.restoreCheckoutParks(ctx, &r, reopened, ""); err != nil || len(vm.restored) != 1 || vm.restored[extra] != "disk of "+string(extra) {
		t.Fatalf("restored %v: %v", vm.restored, err)
	}
}
