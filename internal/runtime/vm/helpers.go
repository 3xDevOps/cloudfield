package vm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/guest"
)

// ErrNoHelpers is a VM whose guest runs no helpers beside its session: it
// booted while Config.Helpers was off or on an older helper binary, or it
// runs on another machine. Such a session's helper needs a VM of its own.
var ErrNoHelpers = errors.New("vm runtime: the VM runs no helpers beside its session")

// HelperClient returns the guest client of run's VM for the helper calls
// (engineering/vm-guest.md#helpers): StartHelper, FreezeHelper,
// QuiesceHelper, SetHelperFiles, CopyHelperHome, RemoveHelper, HelperStats,
// and Spawn with ProcessSpec.Helper set. Git returns the client for Cut and
// Park.
func (r *Runtime) HelperClient(ctx context.Context, run domain.RunID) (*guest.Client, error) {
	key := string(run)
	if _, ok := r.remote.on(key); ok {
		return nil, fmt.Errorf("%w: VM %s runs on another machine", ErrNoHelpers, key)
	}
	h, _, err := r.vms.reach(ctx, key)
	if err != nil {
		return nil, err
	}
	client, ok := h.(guestClient)
	if !ok {
		return nil, fmt.Errorf("%w: VM %s", ErrNoHelpers, key)
	}
	info, err := client.Ping(ctx)
	if err != nil {
		return nil, fmt.Errorf("vm runtime: ask VM %s about helpers: %w", key, err)
	}
	if !info.Helpers {
		return nil, fmt.Errorf("%w: VM %s", ErrNoHelpers, key)
	}
	return client.Client, nil
}

// freezeHelper freezes or thaws the processes of the helper at place
// alone: its session and the other helpers beside it run on. The guest
// keeps a freeze in memory, so the caller asks again after the VM's boot.
func (r *Runtime) freezeHelper(ctx context.Context, place execPlace, frozen bool) error {
	client, err := r.HelperClient(ctx, domain.RunID(place.key))
	if err != nil {
		return err
	}
	return client.FreezeHelper(ctx, place.helper, frozen)
}

// helperRelayDial bounds reaching a helper's host socket.
const helperRelayDial = 10 * time.Second

// helperRelay listens where the VM's monitor finds a vsock port and passes
// each connection on to a host socket. The monitor's unit sees its VM's
// own directory and the sockets its boot planned, so it reaches a socket
// named after the boot only through the server.
type helperRelay struct {
	target string
	ln     net.Listener
	conns  sync.WaitGroup
	stop   context.CancelFunc
	// served closes when the accept loop has returned, after which conns
	// gains no connection.
	served chan struct{}
}

// LinkHelperSockets makes each vsock port of run's VM reach the host
// socket links names for it, for the sockets of a helper StartHelper is
// about to get. The server relays them, in the VM's own directory, until
// UnlinkHelperSockets, the VM's next boot or its removal: after a boot the
// caller links again before it repeats StartHelper. A port another socket
// holds is refused.
func (r *Runtime) LinkHelperSockets(run domain.RunID, links map[uint32]string) error {
	key := string(run)
	if err := checkKey(key); err != nil {
		return err
	}
	rec, err := r.vms.load(key)
	if err != nil {
		return err
	}
	for port, target := range links {
		if err = r.vms.relayHelper(rec, port, target); err != nil {
			return err
		}
	}
	return nil
}

// UnlinkHelperSockets ends what LinkHelperSockets made for ports.
func (r *Runtime) UnlinkHelperSockets(run domain.RunID, ports []uint32) {
	for _, port := range ports {
		r.vms.stopHelperRelay(string(run), port)
	}
}

func (e *engine) relayHelper(rec *record, port uint32, target string) error {
	if port < guest.HelperPortBase {
		return fmt.Errorf("vm runtime: a helper's socket needs a port from %d up, not %d", guest.HelperPortBase, port)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if held := e.helperRelays[rec.Key][port]; held != nil {
		if held.target == target {
			return nil
		}
		return fmt.Errorf("vm runtime: port %d of VM %s already reaches another socket", port, rec.Key)
	}
	path := e.path(rec.Key, vsockSocket) + "_" + strconv.FormatUint(uint64(port), 10)
	// What an earlier server left there has no listener.
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("vm runtime: clear the socket of port %d: %w", port, err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return fmt.Errorf("vm runtime: listen for port %d of VM %s: %w", port, rec.Key, err)
	}
	// Only the VM's own monitor connects.
	if err = os.Chown(path, rec.UnitID, rec.UnitID); err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("vm runtime: give the socket of port %d to VM %s: %w", port, rec.Key, err)
	}
	ctx, stop := context.WithCancel(context.Background())
	relay := &helperRelay{target: target, ln: ln, stop: stop, served: make(chan struct{})}
	if e.helperRelays[rec.Key] == nil {
		e.helperRelays[rec.Key] = map[uint32]*helperRelay{}
	}
	e.helperRelays[rec.Key][port] = relay
	go relay.serve(ctx)
	return nil
}

func (h *helperRelay) serve(ctx context.Context) {
	defer close(h.served)
	for {
		conn, err := h.ln.Accept()
		if err != nil {
			return
		}
		h.conns.Go(func() {
			defer func() { _ = conn.Close() }()
			dialer := net.Dialer{Timeout: helperRelayDial}
			host, err := dialer.DialContext(ctx, "unix", h.target)
			if err != nil {
				return
			}
			defer func() { _ = host.Close() }()
			defer context.AfterFunc(ctx, func() { _ = conn.Close(); _ = host.Close() })()
			var wg sync.WaitGroup
			wg.Go(func() { halfCopy(h.target, host, conn) })
			wg.Go(func() { halfCopy(h.target, conn, host) })
			wg.Wait()
		})
	}
}

// shut stops the relay taking connections and removes its socket. Its
// caller holds the engine's lock, so that a relay made for the same port
// afterwards binds a path this one no longer removes.
func (h *helperRelay) shut() {
	h.stop()
	_ = h.ln.Close()
}

// drain waits for the connections a shut relay carried to end.
func (h *helperRelay) drain() {
	<-h.served
	h.conns.Wait()
}

func (e *engine) stopHelperRelay(key string, port uint32) {
	e.mu.Lock()
	relay := e.helperRelays[key][port]
	delete(e.helperRelays[key], port)
	if relay != nil {
		relay.shut()
	}
	e.mu.Unlock()
	if relay != nil {
		relay.drain()
	}
}

// stopHelperRelays ends every helper relay of key's VM, as before a boot,
// which makes the VM's socket links anew, and when the VM goes.
func (e *engine) stopHelperRelays(key string) {
	e.mu.Lock()
	relays := e.helperRelays[key]
	delete(e.helperRelays, key)
	for _, relay := range relays {
		relay.shut()
	}
	e.mu.Unlock()
	for _, relay := range relays {
		relay.drain()
	}
}
