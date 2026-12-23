package localfleet

import (
	"context"
	"errors"
	"time"
)

// Need is what a new session asks of the machine it is to run on.
type Need struct {
	// Session is the whole run ID. A repeated Pick for one session counts
	// its room once.
	Session string
	// CPUMillis and MemoryBytes are the ceilings of the session's VM.
	CPUMillis, MemoryBytes int64
	// Pin is the machine the person asked for, or empty for any. The
	// caller answers a pin to this server itself, without a Pick.
	Pin string
}

// Room is what a machine has left for new sessions.
type Room struct {
	CPUMillis, MemoryBytes int64
}

// Mode is which new sessions a machine takes.
type Mode string

const (
	// ModeAny takes any session and ModePinned only one pinned to it.
	ModeAny    Mode = "on"
	ModePinned Mode = "named"
)

// Machine is one joined machine as the server's own record has it.
type Machine struct {
	// ID is the host's id, which is the worker's id everywhere.
	ID   string
	Name string
	// Mode is the host's mode. Any other than ModeAny and ModePinned takes
	// no new session.
	Mode Mode
	// SessionCap is the most sessions the machine may hold; 0 is no cap.
	SessionCap int
	// Gone is set once a person removed the machine or declared it lost.
	Gone bool
}

// Machines is what an Issuer reads of the server's own state. Each is
// asked anew at every decision, so a machine that joins, changes mode or
// is removed needs no restart.
type Machines struct {
	// List is every joined machine, gone ones included.
	List func(ctx context.Context) ([]Machine, error)
	// Placed is the machine the server stored for session at its launch,
	// and "" for a session on this server.
	Placed func(ctx context.Context, session string) (string, error)
	// Here is the room this server has for a session of its own.
	Here func(ctx context.Context) (Room, error)
}

var (
	// ErrPinned is a Pick for a machine that cannot take the session. Its
	// text names the machine and the reason, for the person who pinned it.
	ErrPinned = errors.New("the machine cannot take this session")
	// ErrNotPlaced is a create for a session the server stored no machine
	// for.
	ErrNotPlaced = errors.New("the session is not stored as on a joined machine")
)

// pickLife is how long a Pick holds its room for a session whose create
// has not reserved it yet.
const pickLife = 10 * time.Minute
