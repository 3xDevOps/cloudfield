package hostvm

import (
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/scheduler"
)

// reservationTTL is how long an admission holds room for the create that
// spends it; startHold how much longer a spent one holds it for a boot
// that is never asked for.
const (
	reservationTTL = 2 * time.Minute
	startHold      = 10 * time.Minute
)

// admission is the host's own: the machine as the scheduler measures it,
// less what admitted starts have yet to take. A reservation holds room
// from admit until its run's boot ends, the run's VM is destroyed or
// ended, or it expires unspent.
type admission struct {
	measure func() scheduler.MachineStatus
	now     func() time.Time

	mu    sync.Mutex
	held  map[string]*reservation // by token
	byRun map[string]*reservation // spent, until the run's boot ends
}

type reservation struct {
	token   string
	run     string
	expires time.Time
	spent   bool
}

func newAdmission(measure func() scheduler.MachineStatus, now func() time.Time) *admission {
	return &admission{measure: measure, now: now, held: map[string]*reservation{}, byRun: map[string]*reservation{}}
}

// admit refuses a start the machine has no room for, in the scheduler's
// words, and otherwise returns a token for run's create.
func (a *admission) admit(run string) ([]byte, time.Time, error) {
	m := a.measure()
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for token, r := range a.held {
		if now.After(r.expires) && (!r.spent || now.After(r.expires.Add(startHold))) {
			delete(a.held, token)
			if a.byRun[r.run] == r {
				delete(a.byRun, r.run)
			}
		}
	}
	inFlight := uint64(len(a.held))
	switch {
	case m.MemoryError != "":
		return nil, time.Time{}, fmt.Errorf("this machine cannot measure its memory: %s", m.MemoryError)
	case m.DiskError != "":
		return nil, time.Time{}, fmt.Errorf("this machine cannot measure its disk: %s", m.DiskError)
	case m.MemoryAvailableBytes < m.MemoryFloorBytes+m.StartMemoryBytes*(inFlight+1):
		return nil, time.Time{}, fmt.Errorf("this machine has %d bytes of memory available; it keeps %d, and %d starts need %d each",
			m.MemoryAvailableBytes, m.MemoryFloorBytes, inFlight+1, m.StartMemoryBytes)
	}
	for _, fs := range m.Filesystems {
		if fs.FreeBytes < fs.ReserveBytes+m.StartDiskBytes*(inFlight+1) {
			return nil, time.Time{}, fmt.Errorf("this machine's %s has %d bytes free; it keeps %d, and %d starts need %d each",
				fs.Name, fs.FreeBytes, fs.ReserveBytes, inFlight+1, m.StartDiskBytes)
		}
	}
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
	r.spent = true
	if old := a.byRun[run]; old != nil {
		delete(a.held, old.token)
	}
	a.byRun[run] = r
	return nil
}

// release lets go of the room run's start held.
func (a *admission) release(run string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.byRun[run]; r != nil {
		delete(a.held, r.token)
		delete(a.byRun, run)
	}
}
