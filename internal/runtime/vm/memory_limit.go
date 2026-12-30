package vm

import (
	"context"
	"errors"
	"fmt"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// HostMemory is the MemoryMax of the unit of a VM whose session's limit is
// limit bytes.
func (r *Runtime) HostMemory(limit int64) int64 {
	return unitMemoryMiB(&record{MemoryMiB: (limit + (1<<20 - 1)) >> 20}) << 20
}

func (r *Runtime) MemoryLimit(_ context.Context, id runtime.ID) (int64, error) {
	if v, ok := r.onHost(id); ok {
		return 0, v.notHere("read the memory limit of")
	}
	key, ok := vmKey(id)
	if !ok {
		return 0, errors.New("vm runtime: only a session VM reports the memory limit it starts with; Docker containers cannot")
	}
	unlock := r.vms.lock(key)
	defer unlock()
	rec, err := r.vms.load(key)
	if err != nil {
		return 0, err
	}
	if rec.Growth != nil {
		return 0, fmt.Errorf("vm runtime: VM %s: the increase to %d MiB is unconfirmed", key, rec.Growth.TargetMiB)
	}
	return rec.MemoryMiB << 20, nil
}

func (r *Runtime) sizeKey(id runtime.ID) (string, error) {
	if v, ok := r.onHost(id); ok {
		return "", v.notHere("set the memory limit of")
	}
	key, ok := vmKey(id)
	if !ok {
		return "", errors.New("vm runtime: only a session VM takes a new memory limit; Docker containers cannot")
	}
	return key, nil
}

// FinishSizeStop powers off a VM still serving its checkout so the stopped
// state disk can be read before the memory limit changes.
func (r *Runtime) FinishSizeStop(ctx context.Context, id runtime.ID) error {
	key, err := r.sizeKey(id)
	if err != nil {
		return err
	}
	unlock, err := r.vms.lockCtx(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = r.vms.finishSizeStopLocked(ctx, key)
	return err
}

func (r *Runtime) SetMemoryLimit(ctx context.Context, id runtime.ID, bytes int64) error {
	key, err := r.sizeKey(id)
	if err != nil {
		return err
	}
	return r.vms.setMemoryLimit(ctx, key, bytes)
}

func (e *engine) finishSizeStopLocked(ctx context.Context, key string) (*record, error) {
	rec, err := e.load(key)
	if err != nil {
		return nil, err
	}
	st, err := e.units.State(ctx, unitName(key))
	if err != nil {
		return nil, err
	}
	lingering := rec.Exited && len(rec.CheckoutDisks) != 0
	if rec.Saved || e.flag(e.captured, key) || (st.Active && !lingering) {
		return nil, fmt.Errorf("vm runtime: VM %s runs or holds saved state; only a stopped VM takes a new memory limit", key)
	}
	if !rec.session() || len(rec.HelperEnv) != 0 || len(rec.HelperAddr) != 0 {
		return nil, fmt.Errorf("vm runtime: %s requires an unshared session VM", key)
	}
	if st.Active {
		// Main exited but Git still serves the checkout. As in startLocked,
		// finish the shutdown on the old limit and keep the cache for boot.
		if e.groupFrozen(key) {
			return nil, fmt.Errorf("vm runtime: VM %s: %w", key, ErrGroupFrozen)
		}
		if err := e.shutDown(ctx, rec, false); err != nil {
			return nil, fmt.Errorf("vm runtime: power off VM %s: %w", key, err)
		}
		up, err := e.running(ctx, key)
		if err != nil {
			return nil, err
		}
		if up {
			return nil, fmt.Errorf("vm runtime: VM %s is still running after its power-off", key)
		}
	}
	return rec, nil
}

// setMemoryLimit gives the stopped VM key a memory limit of bytes for its
// next boot. Its swap file stays the size its first limit gave it, kept in
// the record's SwapMiB: the data disk was made with room for that one.
func (e *engine) setMemoryLimit(ctx context.Context, key string, bytes int64) error {
	if bytes <= 0 {
		return fmt.Errorf("vm runtime: a memory limit of %d bytes is not one a session VM can be given", bytes)
	}
	mib, err := memoryMiB(bytes)
	if err != nil {
		return err
	}
	unlock := e.lock(key)
	defer unlock()
	rec, err := e.finishSizeStopLocked(ctx, key)
	if err != nil {
		return err
	}
	if rec.SwapMiB == 0 {
		rec.SwapMiB = rec.MemoryMiB
	}
	rec.Growth = nil
	rec.MemoryMiB = mib
	return e.store(rec)
}
