package vm

import (
	"context"
	"fmt"
)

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
	if !rec.session() || rec.Helpers || len(rec.HelperEnv) != 0 || len(rec.HelperAddr) != 0 {
		return fmt.Errorf("vm runtime: %s requires an unshared session VM", key)
	}
	if rec.SwapMiB == 0 {
		rec.SwapMiB = rec.MemoryMiB
	}
	rec.MemoryMiB = mib
	return e.store(rec)
}
