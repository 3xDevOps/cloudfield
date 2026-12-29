package scheduler

import (
	"context"
	"net/netip"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// HelperGuest is what the scheduler asks the guest of a session's VM about
// the helpers beside that session (engineering/vm-guest.md#helpers).
// *guest.Client is one.
type HelperGuest interface {
	Ping(ctx context.Context) (guest.Info, error)
	HelperStats(ctx context.Context) ([]guest.HelperSample, error)
	StartHelper(ctx context.Context, spec guest.HelperSpec) error
	FreezeHelper(ctx context.Context, ref guest.HelperRef, frozen bool) error
	QuiesceHelper(ctx context.Context, ref guest.HelperRef) error
	SetHelperFiles(ctx context.Context, ref guest.HelperRef, files []guest.HelperFile) error
	CopyHelperHome(ctx context.Context, ref guest.HelperRef, discard bool) (guest.HelperCopy, error)
	ReadHelperConversation(ctx context.Context, ref guest.HelperRef, patterns []string, take func(path string, data []byte) error) error
	WriteHomeFiles(ctx context.Context, home string, files func(send func(path string, data []byte) error) error) (written, kept []string, err error)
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
	// HelperAddress is the address the packets of the helper run leave
	// host's VM under, which the egress proxy counts as run's, until
	// ForgetHelper. It is the zero address where they leave under the
	// VM's own.
	HelperAddress(ctx context.Context, host, run domain.RunID) (netip.Addr, error)
	// HelperID is the runtime ID of the helper ref beside host's session:
	// commands the scheduler starts under it run in the helper, and a call
	// that is not made for helpers finds no sandbox by it.
	HelperID(host domain.RunID, ref guest.HelperRef) runtime.ID
	// StartHelperMain starts the helper's main process, whose terminal
	// Attach reaches and whose end Wait reports. Every later process of
	// the helper gets spec.Env over the VM's own environment. secret names
	// the variables of spec.Env whose values are secrets: a VM whose
	// record holds no such value refuses one that is not its own.
	StartHelperMain(ctx context.Context, id runtime.ID, spec runtime.ExecSpec, secret []string) error
	// HelperEnvKept reports whether the runtime still holds the
	// environment StartHelperMain gave it for the helper, without which
	// it starts no process of the helper.
	HelperEnvKept(id runtime.ID) (bool, error)
	// HelperValues reports why StartHelperMain would refuse env, whose
	// variables secret names hold secrets, for a helper beside host's
	// session. It names the variable and never a value.
	HelperValues(host domain.RunID, env, secret []string) error
	// HostFrozen reports whether the record of host's VM reads its session
	// as paused. A freeze is recorded before the guest is asked for it,
	// and one that failed and could not be undone stays recorded.
	HostFrozen(host domain.RunID) (bool, error)
	// ForgetHelper drops what the runtime keeps of a removed helper. It is
	// asked before the helper's slot is closed, and again by an end that
	// is made again. After its error the runtime may still keep some of
	// it, and the slot stays open.
	ForgetHelper(id runtime.ID) error
	// HelperUser is the user host's session runs as, which a helper of it
	// runs as too.
	HelperUser(ctx context.Context, host domain.RunID) (uid, gid int, err error)
	// HelperSockets lists the sockets a helper gets of mounts, each on one
	// of ports, and the host socket each port reaches.
	HelperSockets(mounts []runtime.Mount, ports []uint32) ([]guest.Socket, map[uint32]string, error)
}
