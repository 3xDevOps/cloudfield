package hostfreeze

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/3xDevOps/cloudfield/internal/serversetup"
)

// The Group operations the primary sends.
const (
	OpFreeze = "freeze"
	OpThaw   = "thaw"
	OpState  = "state"
)

// keepTrying is how long the timer's freeze-group retries a freeze it
// could not confirm, the VMs fenced meanwhile.
const keepTrying = 10 * time.Minute

// TimerFreeze is the freeze the timer runs when the agent stopped pushing
// it back: the agent is dead or the link is down.
func (f *Freezer) TimerFreeze(ctx context.Context) error {
	return f.Freeze(ctx, "timer", true, keepTrying)
}

// SleepFreeze is the freeze the sleep hook runs before the machine
// suspends. It does not wait for engine operations, which would hold the
// suspend: a suspend stops their timers, and the VMs are fenced.
func (f *Freezer) SleepFreeze(ctx context.Context) error {
	return f.Freeze(ctx, "sleep", false, 0)
}

// Start freezes the group as `host serve` starts: only the primary's thaw
// on a link lets the VMs run. A freeze it cannot confirm leaves the VMs
// fenced, which is enough to link. No operation of this agent runs yet,
// so it does not wait for the lock: only a timer's freeze can hold it.
func (f *Freezer) Start(ctx context.Context) error {
	err := f.Freeze(ctx, "agent-start", false, 0)
	if err != nil && f.fenced(ctx) {
		return nil
	}
	return err
}

// Up arms the freeze timer as a link comes up. An error ends the link.
func (f *Freezer) Up() error {
	f.mu.Lock()
	f.linked, f.thawed = false, false
	f.mu.Unlock()
	if err := f.arm(); err != nil {
		return err
	}
	f.mu.Lock()
	f.link++
	f.linked = true
	f.mu.Unlock()
	return nil
}

// Link is the number of the link that is up, 0 when none is. The primary's
// thaw names the link it came on.
func (f *Freezer) Link() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.linked {
		return 0
	}
	return f.link
}

// Answered pushes the freeze timer back after an answered heartbeat. A
// failed push froze the group, and its error ends the link: no heartbeat
// goes out until a push works again. A group frozen or fenced after the
// primary's thaw on this link (the sleep hook ran) ends the link too, so
// the primary's next link-up thaws it.
func (f *Freezer) Answered() error {
	if err := f.arm(); err != nil {
		f.Down()
		return err
	}
	f.mu.Lock()
	thawed := f.thawed
	f.mu.Unlock()
	if !thawed {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if st := f.State(ctx); st.Frozen || st.Fenced {
		f.Down()
		return fmt.Errorf("the VMs were frozen or fenced while linked (frozen %t, fenced %t); linking again so the primary thaws them", st.Frozen, st.Fenced)
	}
	return nil
}

// Down ends the current link: no thaw is taken until the next Up.
func (f *Freezer) Down() {
	f.mu.Lock()
	f.linked, f.thawed = false, false
	f.mu.Unlock()
}

func (f *Freezer) arm() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := f.command(ctx, "", "systemctl", "restart", serversetup.HostFreezeTimer)
	if err == nil {
		return nil
	}
	f.log(map[string]any{"event": "timer-failed", "error": err.Error()})
	// The freeze waits for operations with no deadline of the link's, so
	// it runs on its own; the error ends the link now.
	if f.faulting.CompareAndSwap(false, true) {
		go func() {
			defer f.faulting.Store(false)
			_ = f.Freeze(context.Background(), "timer-fault", true, 0)
		}()
	}
	return fmt.Errorf("push the freeze timer back: %w", err)
}

// Group runs the primary's freeze, thaw or state of the group, sent on
// link (Link when that link came up). A thaw is taken only on the link
// that is up.
func (f *Freezer) Group(ctx context.Context, link uint64, op string) (GroupState, error) {
	switch op {
	case OpFreeze:
		f.mu.Lock()
		f.thawed = false
		f.mu.Unlock()
		if err := f.Freeze(ctx, "primary", true, 0); err != nil {
			return f.State(ctx), err
		}
	case OpThaw:
		if link == 0 || link != f.Link() {
			return f.State(ctx), errors.New("the link to the primary is not up; only the primary's thaw on a live link thaws the VMs")
		}
		if err := f.thaw(ctx); err != nil {
			return f.State(ctx), err
		}
		f.mu.Lock()
		f.thawed = f.linked && f.link == link
		f.mu.Unlock()
	case OpState:
	default:
		return GroupState{}, fmt.Errorf("unknown group operation %q (want freeze, thaw or state)", op)
	}
	return f.State(ctx), nil
}
