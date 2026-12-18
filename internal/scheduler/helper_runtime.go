package scheduler

import (
	"context"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// HelperGuest is what the scheduler asks the guest of a session's VM about
// the helpers beside that session (engineering/vm-guest.md#helpers).
// *guest.Client is one.
type HelperGuest interface {
	Ping(ctx context.Context) (guest.Info, error)
	StartHelper(ctx context.Context, spec guest.HelperSpec) error
	FreezeHelper(ctx context.Context, ref guest.HelperRef, frozen bool) error
	QuiesceHelper(ctx context.Context, ref guest.HelperRef) error
	CopyHelperHome(ctx context.Context, ref guest.HelperRef, discard bool) (guest.HelperCopy, error)
	RemoveHelper(ctx context.Context, ref guest.HelperRef) error
}

// HelperGit is the guest's git service for a helper's trees. *guest.Git is
// one.
type HelperGit interface {
	Cut(ctx context.Context, ref guest.HelperRef, key string) error
	Park(ctx context.Context, ref guest.HelperRef, key string, discard bool) (guest.Parked, error)
}

// HelperRuntime reaches the VM of the session host for its helpers. Each
// call fails for a VM that runs none.
type HelperRuntime interface {
	HelperGuest(ctx context.Context, host domain.RunID) (HelperGuest, error)
	HelperGit(ctx context.Context, host domain.RunID) (HelperGit, error)
	// LinkHelperSockets makes each vsock port of host's VM reach the host
	// socket links names, until UnlinkHelperSockets or the VM's next boot.
	LinkHelperSockets(host domain.RunID, links map[uint32]string) error
	UnlinkHelperSockets(host domain.RunID, ports []uint32)
	// HelperID is the runtime ID of the helper ref beside host's session:
	// commands the scheduler starts under it run in the helper, and a call
	// that is not made for helpers finds no sandbox by it.
	HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID
	// StartHelperMain starts the helper's main process, whose terminal
	// Attach reaches and whose end Wait reports.
	StartHelperMain(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) error
}
