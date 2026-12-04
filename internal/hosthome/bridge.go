package hosthome

import (
	"context"
	"fmt"
	"net"

	"github.com/3xDevOps/cloudfield/internal/guest/home"
	"github.com/3xDevOps/cloudfield/internal/hosttunnel"
)

// Dialer opens a stream to a port in the VM of a run over its host's link.
// *hosttunnel.Primary is one. Nothing on a one-machine primary gives a
// Manager a Dialer, so no bridge opens there; PR2's remote launch passes
// the primary and calls Start, which is what wakes this path.
type Dialer interface {
	DialGuest(ctx context.Context, run string, port uint32) (net.Conn, error)
}

// bridge is the running splice between a unit's home socket and its VM.
type bridge struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// openBridge connects the home unit of runID to its VM: a stream into the
// guest's home port, spliced to the unit's socket on this machine, so the
// guest's home requests flow up the link and the file bytes flow back
// down. Ending the bridge, or a cut link, closes both ends.
func (m *Manager) openBridge(runID string) error {
	m.closeBridge(runID)
	ctx, cancel := context.WithCancel(context.Background())
	guest, err := m.dialer.DialGuest(ctx, runID, home.Port)
	if err != nil {
		cancel()
		return fmt.Errorf("hosthome: open the home stream of %s: %w", runID, err)
	}
	sock, err := net.Dial("unix", Socket(m.dataDir, runID))
	if err != nil {
		cancel()
		_ = guest.Close()
		return fmt.Errorf("hosthome: dial the home socket of %s: %w", runID, err)
	}
	b := &bridge{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(b.done)
		hosttunnel.Pipe(ctx, guest, sock)
	}()
	m.mu.Lock()
	m.bridges[runID] = b
	m.mu.Unlock()
	return nil
}

// closeBridge ends runID's bridge and waits for its splice to finish, so no
// goroutine or descriptor outlives it. It is a no-op when none is open.
func (m *Manager) closeBridge(runID string) {
	m.mu.Lock()
	b := m.bridges[runID]
	delete(m.bridges, runID)
	m.mu.Unlock()
	if b == nil {
		return
	}
	b.cancel()
	<-b.done
}
