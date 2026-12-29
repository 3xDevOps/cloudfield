package hostvm

import (
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/hostcall"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
)

// reservationTTL is how long an admission holds room for the create that
// spends it; startHold how long a made VM holds it for a boot that is never
// asked for. A create holds it for as long as it runs.
const (
	reservationTTL = 2 * time.Minute
	startHold      = 10 * time.Minute
)

// admission is the host's own: the machine as the scheduler measures it,
// less what admitted starts have yet to take. A reservation holds room
// from admit until its run's boot ends, the run's VM is destroyed or
// ended, or it expires unspent, or startHold after its create. A VM that
// is no session's holds the memory it was made with while it is made.
type admission struct {
	measure func() scheduler.MachineStatus
	now     func() time.Time

	mu    sync.Mutex
	held  map[string]*reservation // by token
	byRun map[string]*reservation // spent, until the run's boot ends
	// others is the memory of each VM reserve holds room for, by the
	// number reserve gave it.
	others map[uint64]uint64
	last   uint64
}

type reservation struct {
	token string
	run   string
	// expires is zero while the create that spent it runs.
	expires time.Time
	spent   bool
}

func newAdmission(measure func() scheduler.MachineStatus, now func() time.Time) *admission {
	return &admission{measure: measure, now: now, held: map[string]*reservation{}, byRun: map[string]*reservation{}, others: map[uint64]uint64{}}
}

// errUnmeasured is in every refusal of a machine that cannot measure
// itself, which is not a want of room.
var errUnmeasured = errors.New("this machine cannot measure")

// room refuses, in the scheduler's words, that many more starts and a VM
// of that much memory that is no session's: as a hostcall.NoRoom of the
// line it is past, or plainly when it cannot measure. Callers hold mu.
func (a *admission) room(starts, memory uint64) error {
	m := a.measure()
	now := a.now()
	for token, r := range a.held {
		if !r.expires.IsZero() && now.After(r.expires) {
			delete(a.held, token)
			if a.byRun[r.run] == r {
				delete(a.byRun, r.run)
			}
		}
	}
	starts += uint64(len(a.held))
	other := memory
	for _, bytes := range a.others {
		other += bytes
	}
	also := ""
	if other > 0 {
		also = fmt.Sprintf(", and VMs that are no session's need %d", other)
	}
	switch {
	case m.MemoryError != "":
		return fmt.Errorf("%w its memory: %s", errUnmeasured, m.MemoryError)
	case m.DiskError != "":
		return fmt.Errorf("%w its disk: %s", errUnmeasured, m.DiskError)
	case m.MemoryAvailableBytes < m.MemoryFloorBytes+m.StartMemoryBytes*starts+other:
		return &hostcall.NoRoom{Class: hostcall.ClassMemory, Err: fmt.Errorf("this machine has %d bytes of memory available; it keeps %d, and %d starts need %d each%s",
			m.MemoryAvailableBytes, m.MemoryFloorBytes, starts, m.StartMemoryBytes, also)}
	}
	vms := starts + uint64(len(a.others))
	if memory > 0 {
		vms++
	}
	for _, fs := range m.Filesystems {
		if fs.FreeBytes < fs.ReserveBytes+m.StartDiskBytes*vms {
			return &hostcall.NoRoom{Class: hostcall.ClassDisk, Err: fmt.Errorf("this machine's %s has %d bytes free; it keeps %d, and %d starts need %d each",
				fs.Name, fs.FreeBytes, fs.ReserveBytes, vms, m.StartDiskBytes)}
		}
	}
	return nil
}

// reserve refuses a VM of memory bytes that is no session's when the
// machine has no room for it beside what is held, and otherwise holds its
// room until release.
func (a *admission) reserve(memory uint64) (release func(), err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err = a.room(0, memory); err != nil {
		return nil, err
	}
	a.last++
	key := a.last
	a.others[key] = memory
	return func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		delete(a.others, key)
	}, nil
}

// admit refuses a start the machine has no room for, in the scheduler's
// words, and otherwise returns a token for run's create.
func (a *admission) admit(run string) ([]byte, time.Time, error) {
	// Measured under the lock: a boot that ends between a measure and the
	// lock leaves the measure without its VM and the count without its hold.
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.room(1, 0); err != nil {
		return nil, time.Time{}, err
	}
	now := a.now()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, time.Time{}, fmt.Errorf("make a reservation: %w", err)
	}
	r := &reservation{token: string(b[:]), run: run, expires: now.Add(reservationTTL)}
	a.held[r.token] = r
	return b[:], r.expires, nil
}

// spend takes the reservation of run's create.
func (a *admission) spend(run string, token []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	r := a.held[string(token)]
	switch {
	case r == nil || r.run != run:
		return errors.New("this create has no reservation from an admit on this machine; admit again")
	case r.spent:
		return errors.New("this create's reservation was spent by another create; admit again")
	case a.now().After(r.expires):
		delete(a.held, r.token)
		return fmt.Errorf("this create's reservation expired %s after its admit; admit again", reservationTTL)
	}
	r.spent, r.expires = true, time.Time{}
	if old := a.byRun[run]; old != nil {
		delete(a.held, old.token)
	}
	a.byRun[run] = r
	return nil
}

// starting refuses the first boot of run's VM when the machine has no room
// for it, and otherwise holds its room until release. Room the VM's create
// still holds is the boot's own and is counted once.
func (a *admission) starting(run string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	r, starts := a.byRun[run], uint64(1)
	var expires time.Time
	if r != nil && (r.expires.IsZero() || !a.now().After(r.expires)) {
		// Kept through the measure: a hold that ran out during it would
		// leave the boot counted as no start at all.
		starts, expires, r.expires = 0, r.expires, time.Time{}
	}
	if err := a.room(starts, 0); err != nil {
		if starts == 0 {
			r.expires = expires
		}
		return err
	}
	if starts == 1 {
		// No admit's token is this long, and release finds it by its run.
		r = &reservation{token: "first boot of " + run, run: run, spent: true}
		a.held[r.token], a.byRun[run] = r, r
	}
	return nil
}

// created starts startHold for the boot of run's VM.
func (a *admission) created(run string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.byRun[run]; r != nil {
		r.expires = a.now().Add(startHold)
	}
}

// release lets go of the room run's start held, spent or not.
func (a *admission) release(run string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for token, r := range a.held {
		if r.run == run {
			delete(a.held, token)
		}
	}
	delete(a.byRun, run)
}
