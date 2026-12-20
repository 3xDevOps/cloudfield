package runtime

import (
	"context"
	"errors"
)

// DiskBudgetRuntime runs containers that can fail their own writes at a budget.
type DiskBudgetRuntime interface {
	// SetDiskBudget tells container id its disk limit and what the host
	// measured it holds, both in bytes; a limit of 0 lifts it.
	SetDiskBudget(ctx context.Context, id ID, limit, used int64) error
}

// ErrDiskBudgetUnsupported: the container's guest predates disk budgets.
var ErrDiskBudgetUnsupported = errors.New("runtime: this sandbox's guest does not enforce a disk limit")
