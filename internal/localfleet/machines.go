package localfleet

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Class is the class of every session VM on a joined machine.
const Class = "standard"

// Need is what a new session asks of the place it is to run.
type Need struct {
	// Session is the whole run ID: Unpick and the session's create name
	// the pick by it.
	Session string
	// CPUMillis and MemoryBytes are the ceilings of the session's VM.
	CPUMillis, MemoryBytes int64
	// Pin is what the person asked for: a machine's id,
	// protocol.RunMachineServer, or empty for any place.
	Pin string
	// Among is the machines the session may go to. Without a pin nothing
	// outside it is picked, and with none of them the server is.
	Among []string
}

// Load is how full one place is. The totals are the whole machine's, and
// what is used counts each session's ceilings.
type Load struct {
	CPUMillis, MemoryBytes         int64
	UsedCPUMillis, UsedMemoryBytes int64
	// Full is why the place takes no new session now, for a person to
	// read, and empty when it does.
	Full string
}

// Measure is what a machine last read of itself.
type Measure struct {
	MemoryAvailable, MemoryFloor uint64
	DiskFree, DiskFloor          uint64
}

// The host modes that take a new session. A machine in any other keeps
// what it has.
const (
	modeAny    = "on"
	modePinned = "named"
	// modeJoined is a machine nobody has turned on: it is sent no order.
	modeJoined = "joined"
)

// Machine is one joined machine as the server's own record has it.
type Machine struct {
	// ID is the host's id, which is the worker's id everywhere.
	ID, Name string
	Mode     string
	// SessionCap is the most sessions the machine may hold; 0 is no cap.
	SessionCap int
	// Gone is when a person removed the machine or declared it lost.
	Gone *time.Time
}

// Machines is what an Issuer reads of the server's own state. Each is
// asked anew at every decision, so a machine that joins, changes mode or
// is removed needs no restart.
type Machines struct {
	// List is every joined machine. One that was removed may be left out.
	List func(ctx context.Context) ([]Machine, error)
	// Remove records that a machine was removed, by the server itself. It
	// is nil for one that already was.
	Remove func(ctx context.Context, machine string) error
	// Placed is the machine the server stored for session at its launch,
	// and empty for a session on the server.
	Placed func(ctx context.Context, session string) (string, error)
	// Measured is what machine last said of itself on the link it has now.
	Measured func(machine string) (Measure, bool)
	// Linked is nil while the server may create on machine's link.
	Linked func(machine string) error
	// Here is the server's own load.
	Here func(ctx context.Context) (Load, error)
}

// ErrPinned is a Pick for a machine that cannot take the session. The
// whole error names the machine and the reason, for the person who asked.
var ErrPinned = errors.New("the machine cannot take this session")

type pinRefused struct{ name, why string }

func (p pinRefused) Error() string {
	return fmt.Sprintf("%s cannot take this session: %s", p.name, p.why)
}

func (pinRefused) Is(target error) bool { return target == ErrPinned }
