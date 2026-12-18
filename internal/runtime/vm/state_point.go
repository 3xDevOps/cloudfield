package vm

import (
	"context"
	"errors"
	"os"

	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// WithStoppedState excludes a cold boot or restore until a local state
// disk saved without a reflink has been read in full.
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
	if err != nil || rec.State.Path == "" {
		return err
	}
	up, err := r.vms.running(ctx, key)
	if err != nil {
		return err
	}
	if up || !rec.Exited || rec.WakeCount == 0 {
		return errors.New("vm runtime: state disk is not ready to capture")
	}
	info, err := os.Lstat(rec.State.Path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("vm runtime: expected a regular state disk")
	}
	f, err := os.Open(rec.State.Path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return visit(f, rec.WakeCount, rec.CacheSynced)
}
