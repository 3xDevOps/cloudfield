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

func (r *Runtime) SetMemoryLimit(ctx context.Context, id runtime.ID, bytes int64) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("set the memory limit of")
	}
	key, ok := vmKey(id)
	if !ok {
		return errors.New("vm runtime: only a session VM takes a new memory limit; Docker containers cannot")
	}
	return r.vms.setMemoryLimit(ctx, key, bytes)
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
	rec, err := e.load(key)
	if err != nil {
		return err
	}
	st, err := e.units.State(ctx, unitName(key))
	if err != nil {
		return err
	}
	if st.Active || rec.Saved {
		return fmt.Errorf("vm runtime: VM %s runs or holds saved state; only a stopped VM takes a new memory limit", key)
	}
	if !rec.session() || len(rec.HelperEnv) != 0 || len(rec.HelperAddr) != 0 {
		return fmt.Errorf("vm runtime: %s requires an unshared session VM", key)
	}
	if rec.SwapMiB == 0 {
		rec.SwapMiB = rec.MemoryMiB
	}
	rec.Growth = nil
	rec.MemoryMiB = mib
	return e.store(rec)
}
