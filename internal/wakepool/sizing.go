// Package wakepool is one worker's account of the CPU floors its sessions
// hold, across every team on it, and of the floors it keeps free so that a
// sleeping session can wake without asking for a place again.
//
// A floor is the CPU kept for one awake session. A session holds one from
// the moment its start or wake is admitted until it sleeps or the attempt
// is given up; a sleeping session holds none. Instead the worker keeps a
// part of its free floors, the wake headroom, sized from how many sessions
// sleep on it: starts leave the headroom alone and wakes draw on it.
//
// The worker calls Restore once with what is on it, then Acquire before
// every start and wake, Awake when the sandbox is up, Release when the
// attempt failed or its wait was cancelled, and Sleep when the session
// stops being awake. Each start and wake has its own attempt number, and
// only a call that names it settles its floor. An attempt that is not
// admitted waits in its team's queue, which asks again and keeps its own
// order; Waiting lists such attempts so the worker can prompt their
// queues when a floor comes free. The pool keeps nothing on disk and
// starts no timer.
package wakepool

import (
	"errors"
	"fmt"
	"math"
)

// whole is 1.0 in thousandths.
const whole = 1000

// Budget is the figures the wake headroom is sized from. A placer that
// sizes the same worker uses the same Budget and gets the same Headroom.
type Budget struct {
	// CapacityMillicores is the CPU the worker has, in thousandths of a
	// physical core, HostMillicores the part kept for the machine itself
	// and MemberMillicores the part reserved for VMs that are no session.
	CapacityMillicores, HostMillicores, MemberMillicores int64
	// FloorMillicores is the CPU kept for each awake session.
	FloorMillicores int64
	// Awake counts the sessions awake on the worker and InFlight the
	// starts and wakes admitted and not yet up.
	Awake, InFlight int64
	// Sleepers counts the sessions asleep on the worker that can wake on
	// it, each once and none that Awake or InFlight counts.
	Sleepers int64
	// AllowanceThousandths is the part of a floor kept free for each
	// sleeper, 0 to 1000.
	AllowanceThousandths int64
}

// Headroom is a worker's free floors.
type Headroom struct {
	// Free is the whole floors nothing holds.
	Free int64
	// Protected is how many of them are kept for wakes.
	Protected int64
}

// Headroom sizes the wake headroom: the sleepers times the allowance,
// rounded up once to whole floors, and never more than the floors free.
func (b Budget) Headroom() (Headroom, error) {
	switch {
	case b.FloorMillicores <= 0:
		return Headroom{}, fmt.Errorf("wakepool: the floor is %d millicores, want more than 0", b.FloorMillicores)
	case b.CapacityMillicores < 0 || b.HostMillicores < 0 || b.MemberMillicores < 0:
		return Headroom{}, errors.New("wakepool: the worker has a negative CPU figure")
	case b.Awake < 0 || b.InFlight < 0 || b.Sleepers < 0:
		return Headroom{}, errors.New("wakepool: the worker has a negative session count")
	case b.AllowanceThousandths < 0 || b.AllowanceThousandths > whole:
		return Headroom{}, fmt.Errorf("wakepool: the wake allowance is %d thousandths, want 0 to %d", b.AllowanceThousandths, whole)
	case b.Awake > math.MaxInt64-b.InFlight:
		return Headroom{}, errors.New("wakepool: the worker's session count is out of range")
	}
	// Every operand is at least 0, so no step below can overflow.
	left := max(b.CapacityMillicores-b.HostMillicores, 0)
	left = max(left-b.MemberMillicores, 0)
	free := max(left/b.FloorMillicores-b.Awake-b.InFlight, 0)
	// Sleepers*allowance/1000 rounded up, with the product split so that
	// it stays in range for any count.
	rest := b.Sleepers % whole * b.AllowanceThousandths
	want := b.Sleepers/whole*b.AllowanceThousandths + (rest+whole-1)/whole
	return Headroom{Free: free, Protected: min(want, free)}, nil
}

// refuses says why the headroom has no floor for a start or a wake, or ""
// when it has one.
func (h Headroom) refuses(k Kind) Reason {
	switch {
	case h.Free <= 0:
		return ReasonNoFloor
	case k == Start && h.Free <= h.Protected:
		return ReasonHeadroom
	}
	return ""
}
