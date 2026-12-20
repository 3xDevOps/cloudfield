package vm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// WithStoppedState excludes a cold boot or restore until visit returns,
// so a local state disk saved without a reflink, and the stopped VM's
// checkout disks, are read as they were at wake. A nil file means the VM
// has no state disk.
func (r *Runtime) WithStoppedState(ctx context.Context, id runtime.ID, visit func(*os.File, uint64, bool) error) error {
	key, ok := vmKey(id)
	if !ok {
		return runtime.ErrNotFound
	}
	if v, remote := r.onHost(id); remote {
		return v.notHere("read the state disk of")
	}
	unlock, err := r.vms.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := r.vms.load(key)
	if err != nil {
		return err
	}
	up, err := r.vms.running(ctx, key)
	if err != nil {
		return err
	}
	if up || !rec.Exited || rec.WakeCount == 0 {
		if rec.State.Path == "" {
			return nil
		}
		return errors.New("vm runtime: state disk is not ready to capture")
	}
	if rec.State.Path == "" {
		return visit(nil, rec.WakeCount, rec.CacheSynced)
	}
	return visitState(rec, visit)
}

// DestroyWithState holds the VM lock from power-off through capture and
// removal. A nil file means the VM has no state disk to capture.
func (r *Runtime) DestroyWithState(ctx context.Context, id runtime.ID, visit func(*os.File, uint64, bool) error) error {
	key, local := vmKey(id)
	_, remote := r.onHost(id)
	_, stopped := r.stopped.Load(id)
	if !local || remote || stopped {
		return r.Destroy(ctx, id)
	}
	return r.vms.destroyWithState(ctx, key, visit)
}

func visitState(rec *record, visit func(*os.File, uint64, bool) error) error {
	info, err := os.Lstat(rec.State.Path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("vm runtime: expected a regular state disk")
	}
	f, err := os.OpenFile(rec.State.Path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return visit(f, rec.WakeCount, rec.CacheSynced)
}

// CloneRunningState takes an atomic reflink of an active disk. A clone
// can require journal recovery, so it never attests to a clean shutdown.
func (r *Runtime) CloneRunningState(ctx context.Context, id runtime.ID, source string) (*os.File, uint64, error) {
	key, ok := vmKey(id)
	if !ok {
		return nil, 0, runtime.ErrNotFound
	}
	if v, remote := r.onHost(id); remote {
		return nil, 0, v.notHere("clone the state disk of")
	}
	unlock, err := r.vms.lockCtx(ctx, key)
	if err != nil {
		return nil, 0, err
	}
	defer unlock()
	rec, err := r.vms.requireRunning(ctx, key, "clone the state disk of")
	if err != nil || rec.State.Path == "" {
		return nil, 0, err
	}
	if rec.State.Path != source || rec.WakeCount == 0 {
		return nil, 0, errors.New("vm runtime: state disk or wake does not match session")
	}
	r.vms.syncState(ctx, rec)
	if err = ctx.Err(); err != nil {
		return nil, 0, err
	}
	disk, err := os.OpenFile(source, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = disk.Close() }()
	clone, err := os.CreateTemp(filepath.Dir(source), ".point-*")
	if err != nil {
		return nil, 0, err
	}
	if err = os.Remove(clone.Name()); err == nil {
		err = unix.IoctlFileClone(int(clone.Fd()), int(disk.Fd()))
	}
	if err != nil {
		_ = clone.Close()
		return nil, 0, fmt.Errorf("vm runtime: clone state disk: %w", err)
	}
	return clone, rec.WakeCount, nil
}

// FrozenWake is the wake of a running VM whose session Pause froze, for
// work staged while it stays frozen. A save keeps the wake; any later
// start, restore or unhalt takes the next one.
func (r *Runtime) FrozenWake(ctx context.Context, id runtime.ID) (uint64, error) {
	key, ok := vmKey(id)
	if !ok {
		return 0, runtime.ErrNotFound
	}
	if v, remote := r.onHost(id); remote {
		return 0, v.notHere("read the wake of")
	}
	unlock, err := r.vms.lockCtx(ctx, key)
	if err != nil {
		return 0, err
	}
	defer unlock()
	rec, err := r.vms.requireRunning(ctx, key, "read the wake of")
	if err != nil {
		return 0, err
	}
	if !rec.Frozen || rec.WakeCount == 0 || rec.Saved {
		return 0, errors.New("vm runtime: the session is not frozen at a known wake")
	}
	return rec.WakeCount, nil
}
