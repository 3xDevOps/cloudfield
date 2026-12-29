package workersample

import (
	"context"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// ErrStale is what a Session's ReadUsage returns when the VM it was bound
// to is gone or was replaced.
var ErrStale = errors.New("workersample: the session VM was replaced")

// SessionInventory is the machine's own record of its session VMs.
type SessionInventory interface {
	// Sessions returns every session VM the machine holds, a stopped one
	// with its disk kept included, and no other VM. It fails when it
	// cannot answer for all of them.
	Sessions(ctx context.Context) ([]Session, error)
}

// Session is one session VM in the inventory.
type Session struct {
	Team teamkey.Key
	// ID is unique within Team.
	ID string
	// Generation changes when the VM behind ID is replaced. It never
	// leaves the machine.
	Generation int64
	State      State
	// ReadUsage reads the VM of this ID and Generation, and returns
	// ErrStale when that VM is no longer the one the machine holds.
	ReadUsage func(ctx context.Context) (Usage, error)
}

// Usage is what one session VM has used. A nil field was not measured.
type Usage struct {
	// CPUUsec is the CPU time used since this unit started.
	CPUUsec *uint64
	// MemoryBytes is the machine's memory the VM holds, less its inactive
	// file cache.
	MemoryBytes *uint64
	// DiskBytes is what the VM's own files hold on the machine.
	DiskBytes *uint64
	// Helpers counts the sessions in the VM beside its first.
	Helpers *uint64
	// UnitInode identifies the cgroup that owns the CPU counter.
	UnitInode uint64
}
