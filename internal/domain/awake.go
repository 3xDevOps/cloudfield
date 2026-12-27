package domain

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"time"
)

// AwakeSettings are a server's settings for sessions awake at once. A zero
// field keeps what the server does without the setting.
type AwakeSettings struct {
	// MaxAwakeSessions is the most sessions, leads and helpers alike, whose
	// sandboxes may be awake at once. 0 is no limit.
	MaxAwakeSessions int
	// MaxWaitingStarts is how many launches one member may have waiting,
	// at least MaxAwakeSessions. 0 is DefaultMaxWaitingStarts.
	MaxWaitingStarts int
	// StartWait is how long a start waits before it ends. 0 is
	// DefaultStartWait.
	StartWait time.Duration
	// CPUFloor is the CPUs kept for each awake session: a start that would
	// leave the awake sessions less waits for room. 0 is no floor.
	CPUFloor float64
	// HostCPUReserve is the CPUs the floor leaves to the host.
	HostCPUReserve float64
	// SessionSliceWeight is the CPU weight of the slice every session runs
	// in, 1 to 10000. 0 leaves the installed unit's.
	SessionSliceWeight int
	// MaxSpares is the most spare sessions the server keeps.
	// 0 is DefaultMaxSpares.
	MaxSpares int
	// StartBrakes limits how many new sessions start in a minute, an hour
	// and a day.
	StartBrakes bool
}

const (
	DefaultMaxWaitingStarts = 8
	DefaultStartWait        = 24 * time.Hour
	DefaultMaxSpares        = 16
	// MaxStartWait is the longest start wait a server takes: the most
	// whole seconds a time.Duration holds.
	MaxStartWait = math.MaxInt64 / time.Second * time.Second
)

// WaitingStarts is s.MaxWaitingStarts or its default, and never less than
// the sessions that may be awake at once.
func (s AwakeSettings) WaitingStarts() int {
	return max(cmp.Or(s.MaxWaitingStarts, DefaultMaxWaitingStarts), s.MaxAwakeSessions)
}

// Wait is s.StartWait or its default.
func (s AwakeSettings) Wait() time.Duration { return cmp.Or(s.StartWait, DefaultStartWait) }

// WaitText is how long a start waits, in the largest unit that says it
// exactly: 24 hours, 90 minutes, 45 seconds, 1 hour.
func WaitText(wait time.Duration) string {
	n, unit := int64(wait/time.Second), "second"
	switch {
	case wait%time.Hour == 0:
		n, unit = int64(wait/time.Hour), "hour"
	case wait%time.Minute == 0:
		n, unit = int64(wait/time.Minute), "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// Spares is s.MaxSpares or its default.
func (s AwakeSettings) Spares() int { return cmp.Or(s.MaxSpares, DefaultMaxSpares) }

// ErrNoAwakeSession is the refusal of a start that waits for an awake
// session, for a package the scheduler's own error is out of reach of.
var ErrNoAwakeSession = errors.New("scheduler: no awake session is free")

// ErrStartWaitOver is the refusal of a start that waited for an awake
// session longer than starts wait.
var ErrStartWaitOver = errors.New("scheduler: no awake session came free while the start waited")

// StartAsk is a start that needs an awake session: a launch, a helper's
// start, or the wake or new sandbox of a session that has none awake.
type StartAsk struct {
	// OnMachine says a launch has a place on a joined machine.
	OnMachine bool `json:"-"`
	// LocalRefusal lasts until the queue retries a launch that lacked local memory or disk.
	LocalRefusal bool `json:"-"`
	// Run is the session, or the ID reserved for it; empty for a launch
	// that has none yet, which keeps no place when it is refused.
	Run    RunID
	Member MemberID
	// Unattended says no person waits for it: a helper's start, a scheduled
	// launch, a wake for mail.
	Unattended bool
	// AskedAt is when it was first asked for; zero is now.
	AskedAt time.Time
}

// AwakeSession is a session that holds one of the server's awake sessions.
type AwakeSession struct {
	// OnMachine excludes a joined machine's session from the main server's CPU count.
	OnMachine bool `json:"-"`
	Run       RunID
	Member    MemberID
	// Since is when its start or wake was admitted.
	Since time.Time
	// Working says an agent turn, a request or an operation keeps it awake;
	// otherwise it lingers and sleeps when a start waits.
	Working bool
}
