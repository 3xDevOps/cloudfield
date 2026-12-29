package vm

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// diskBudgetTimeout bounds a call the scheduler makes on every disk check.
const diskBudgetTimeout = 5 * time.Second

var _ runtime.DiskBudgetRuntime = (*Runtime)(nil)

func (r *Runtime) SetDiskBudget(ctx context.Context, id runtime.ID, limit, used int64) error {
	if v, ok := r.onHost(id); ok {
		return v.notHere("set the disk budget of")
	}
	key, ok := vmKey(id)
	if !ok {
		return fmt.Errorf("vm runtime: %s is not a VM", id)
	}
	return r.vms.setDiskBudget(ctx, key, limit, used)
}

// setDiskBudget refuses at once a VM whose unit is frozen or whose vCPUs are
// stopped, whose guest would answer only once it runs again.
func (e *engine) setDiskBudget(ctx context.Context, key string, limit, used int64) error {
	ctx, cancel := context.WithTimeout(ctx, diskBudgetTimeout)
	defer cancel()
	if e.frozen(key) {
		return fmt.Errorf("vm runtime: set the disk budget of VM %s: it is frozen", key)
	}
	if _, err := e.requireRunning(ctx, key, "set the disk budget of"); err != nil {
		return err
	}
	if e.halted(ctx, key) {
		return fmt.Errorf("vm runtime: set the disk budget of VM %s: it is halted", key)
	}
	h, err := e.helper(key)
	if err != nil {
		return err
	}
	err = h.DiskBudget(ctx, max(limit, 0), max(used, 0))
	if errors.Is(err, errors.ErrUnsupported) {
		err = runtime.ErrDiskBudgetUnsupported
	}
	if err != nil {
		return fmt.Errorf("vm runtime: set the disk budget of VM %s: %w", key, err)
	}
	return nil
}
