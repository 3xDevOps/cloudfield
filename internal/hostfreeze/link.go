package hostfreeze

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/serversetup"
)

// The Group operations the primary sends.
const (
	OpFreeze = "freeze"
	OpThaw   = "thaw"
	OpState  = "state"
)

// keepTrying is how long the freeze service's freeze-group retries a
// freeze it could not confirm, the VMs fenced meanwhile.
const keepTrying = 10 * time.Minute

// feedInterval is how often FeedWhileFrozen reads the group, well inside the
// unit's 30 s watchdog.
const feedInterval = 2 * time.Second

// heldRestart is how long FeedLifted reads the group held, on a clock a
// suspend stops, before it says so.
const heldRestart = 5 * time.Second

// StoppedFreeze is the freeze the freeze service runs once the agent
// stopped: it exited, or systemd killed it because nothing fed its
// watchdog, as when the link is down.
func (f *Freezer) StoppedFreeze(ctx context.Context) error {
	return f.Freeze(ctx, "stopped", true, keepTrying)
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
// so it does not wait for the lock: only the freeze service's freeze can
// hold it.
func (f *Freezer) Start(ctx context.Context) error {
	err := f.Freeze(ctx, "agent-start", false, 0)
	if err != nil && f.fenced(ctx) {
		return nil
	}
	return err
}

// Up feeds the watchdog as a link comes up. An error ends the link.
func (f *Freezer) Up() error {
	f.mu.Lock()
	f.linked, f.thawed = false, false
	f.mu.Unlock()
	if err := f.feed(); err != nil {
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

// Answered feeds the watchdog after an answered heartbeat. A failed feed
// froze the group, and its error ends the link: no heartbeat goes out
// until a feed works again. A group frozen or fenced after the primary's
// thaw on this link (the sleep hook ran) ends the link too, so the
// primary's next link-up thaws it.
func (f *Freezer) Answered() error {
	if err := f.feed(); err != nil {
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

// Lift lets the group run and lifts the fence on a machine that freezes
// its VMs team by team: its caller froze every team that has a VM, in the
// team's own slice below the group, while the group was still frozen. No
// primary thaws such a machine's group.
func (f *Freezer) Lift(ctx context.Context) error { return f.lift(ctx, "teams-held") }

// Feed feeds the watchdog on a machine that answers to no one primary.
// Its caller feeds while what freezes each team is running, and stops when
// it is not: the freeze service then freezes the group. A failed feed
// freezes the group, as it does on a host.
func (f *Freezer) Feed() error { return f.feed() }

// FeedLifted is Feed on a machine whose group nothing but a new start
// lets run again: it is an error once the group was held for heldLimit
// after Lift, as the sleep hook leaves it. The machine is awake for all of
// that time, so a service started again does not lift the hold of a
// suspend that is about to begin.
func (f *Freezer) FeedLifted() error {
	b, err := os.ReadFile(filepath.Join(f.group, "cgroup.freeze"))
	held := err == nil && strings.TrimSpace(string(b)) == "1" || Unconfirmed(f.dataDir) != ""
	f.mu.Lock()
	switch {
	case !held:
		f.heldSince = time.Time{}
	case f.heldSince.IsZero():
		f.heldSince = time.Now()
	}
	since := f.heldSince
	f.mu.Unlock()
	if held && time.Since(since) >= f.heldLimit {
		return errors.New("every session VM is held, as before a suspend: starting again to let them run")
	}
	return f.feed()
}

// FeedWhileFrozen feeds the watchdog while the group reads frozen or does
// not exist and no engine operation runs, until ctx ends: with no VM
// running there is nothing to stop, so a host whose link is down is not
// killed over and over. An operation may be creating the group's first VM,
// so it is fed only by answered heartbeats then, as a running group is.
func (f *Freezer) FeedWhileFrozen(ctx context.Context) {
	for sleep(ctx, f.feedEvery) {
		if _, err := os.Stat(f.group); !errors.Is(err, fs.ErrNotExist) && !f.frozen() {
			continue
		}
		unlock, ok := f.tryExclusive()
		if !ok {
			continue
		}
		unlock()
		if err := f.notify("WATCHDOG=1"); err != nil {
			f.log(map[string]any{"event": "watchdog-failed", "error": err.Error()})
		}
	}
}

func (f *Freezer) feed() error {
	err := f.notify("WATCHDOG=1")
	if err == nil {
		return nil
	}
	f.log(map[string]any{"event": "watchdog-failed", "error": err.Error()})
	// The freeze waits for operations with no deadline of the link's, so
	// it runs on its own; the error ends the link now.
	if f.faulting.CompareAndSwap(false, true) {
		go func() {
			defer f.faulting.Store(false)
			_ = f.Freeze(context.Background(), "watchdog-fault", true, 0)
		}()
	}
	return fmt.Errorf("feed %s.service's watchdog: %w", serversetup.HostServiceName, err)
}

// notifySocket is the socket systemd gave this process. No command this
// process runs inherits it: systemctl would report its own exit there.
var notifySocket = sync.OnceValue(func() string {
	addr := os.Getenv("NOTIFY_SOCKET")
	_ = os.Unsetenv("NOTIFY_SOCKET")
	return addr
})

// sdNotify sends state to systemd on the socket it gave this process.
func sdNotify(state string) error {
	addr := notifySocket()
	if addr == "" {
		return errors.New("NOTIFY_SOCKET is not set: systemd did not start this process with a watchdog")
	}
	if addr[0] == '@' {
		addr = "\x00" + addr[1:]
	}
	conn, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		return err
	}
	_, err = conn.Write([]byte(state))
	return errors.Join(err, conn.Close())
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
