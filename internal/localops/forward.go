package localops

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
)

// ForwardSession is one local TCP listener forwarding to a target container.
type ForwardSession struct {
	Target    string `json:"target"`
	Port      int    `json:"port"`
	LocalPort int    `json:"local_port"`
	Conns     int    `json:"conns"`
	Scheme    string `json:"scheme,omitempty"`
}

type forwardKey struct {
	target string
	port   int
}

type forwardEntry struct {
	listener net.Listener
	scheme   string
	done     chan struct{}
	conns    map[*forwardConn]struct{}
	stopped  bool
	wg       sync.WaitGroup
}

type forwardConn struct {
	local  net.Conn
	remote io.ReadWriteCloser
}

// ForwardManager owns loopback listeners and their live port-forward streams.
type ForwardManager struct {
	mu       sync.Mutex
	sessions map[forwardKey]*forwardEntry
}

// NewForwardManager returns an empty forward manager.
func NewForwardManager() *ForwardManager {
	return &ForwardManager{sessions: make(map[forwardKey]*forwardEntry)}
}

// Start listens on the requested loopback port and forwards each accepted
// connection through a fresh stream returned by dial.
func (m *ForwardManager) Start(target string, port int, dial func() (io.ReadWriteCloser, error)) error {
	_, err := m.start(target, port, dial, false, "", 0)
	return err
}

// Ensure starts a forward or leaves the matching active forward in place.
// Dashboard link handling uses it because repeated OAuth-link clicks should
// not turn an already-ready callback into an error.
func (m *ForwardManager) Ensure(target string, port int, dial func() (io.ReadWriteCloser, error)) error {
	_, err := m.start(target, port, dial, true, "", 0)
	return err
}

// EnsureSite tries the previous mapping after a restart, then the original
// port, then a free port. OAuth callbacks never opt into this behavior.
func (m *ForwardManager) EnsureSite(target string, port, previous int, scheme string, dial func() (io.ReadWriteCloser, error)) (int, error) {
	if scheme != "http" && scheme != "https" {
		return 0, errors.New("localops: expected an HTTP or HTTPS website")
	}
	return m.start(target, port, dial, true, scheme, previous)
}

func (m *ForwardManager) start(target string, port int, dial func() (io.ReadWriteCloser, error), existingOK bool, scheme string, previous int) (int, error) {
	if target == "" {
		return 0, errors.New("localops: target is required")
	}
	if port < 1 || port > 65535 {
		return 0, errors.New("localops: port must be between 1 and 65535")
	}
	if dial == nil {
		return 0, errors.New("localops: dial is required")
	}

	key := forwardKey{target: target, port: port}
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry := m.sessions[key]; entry != nil {
		local := entry.listener.Addr().(*net.TCPAddr).Port
		if !existingOK || (scheme == "" && local != port) {
			return 0, fmt.Errorf("localops: forward for target %s port %d is already active on 127.0.0.1:%d", target, port, local)
		}
		if scheme != "" {
			entry.scheme = scheme
		}
		return local, nil
	}
	preferred := port
	if previous != 0 {
		preferred = previous
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(preferred)))
	if err != nil && preferred != port {
		listener, err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(port)))
	}
	if err != nil && scheme != "" {
		listener, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return 0, fmt.Errorf("localops: listen on 127.0.0.1:%d: %w", port, err)
	}
	entry := &forwardEntry{
		listener: listener,
		scheme:   scheme,
		done:     make(chan struct{}),
		conns:    make(map[*forwardConn]struct{}),
	}
	m.sessions[key] = entry
	local := listener.Addr().(*net.TCPAddr).Port
	if scheme == "http" {
		go m.serveSite(entry, dial, port, local)
	} else {
		go m.accept(entry, dial)
	}
	return local, nil
}

func (m *ForwardManager) accept(entry *forwardEntry, dial func() (io.ReadWriteCloser, error)) {
	defer func() {
		entry.wg.Wait()
		close(entry.done)
	}()
	for {
		conn, err := entry.listener.Accept()
		if err != nil {
			return
		}
		fc := m.track(entry, conn)
		if fc == nil {
			return
		}
		go m.forward(entry, fc, dial)
	}
}

func (m *ForwardManager) track(entry *forwardEntry, conn net.Conn) *forwardConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.stopped {
		_ = conn.Close()
		return nil
	}
	fc := &forwardConn{local: conn}
	entry.conns[fc] = struct{}{}
	entry.wg.Add(1)
	return fc
}

func (m *ForwardManager) forward(entry *forwardEntry, fc *forwardConn, dial func() (io.ReadWriteCloser, error)) {
	remote, err := dial()
	if err != nil || remote == nil {
		_ = fc.local.Close()
		m.remove(entry, fc)
		return
	}
	m.mu.Lock()
	if entry.stopped {
		m.mu.Unlock()
		_ = fc.local.Close()
		_ = remote.Close()
		m.remove(entry, fc)
		return
	}
	fc.remote = remote
	m.mu.Unlock()
	pipeForward(fc.local, remote)
	_ = fc.local.Close()
	_ = remote.Close()
	m.remove(entry, fc)
}

func (m *ForwardManager) remove(entry *forwardEntry, fc *forwardConn) {
	m.mu.Lock()
	delete(entry.conns, fc)
	entry.wg.Done()
	m.mu.Unlock()
}

// Stop closes a listener and all of its active connections.
func (m *ForwardManager) Stop(target string, port int) error {
	return m.stop(target, port, false)
}

// StopSite retires a disappeared website without touching a manual TCP forward.
func (m *ForwardManager) StopSite(target string, port int) {
	_ = m.stop(target, port, true)
}

func (m *ForwardManager) stop(target string, port int, siteOnly bool) error {
	key := forwardKey{target: target, port: port}
	m.mu.Lock()
	entry, ok := m.sessions[key]
	if siteOnly && (!ok || entry.scheme == "") {
		m.mu.Unlock()
		return nil
	}
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("localops: no forward for target %s port %d", target, port)
	}
	entry.stopped = true
	delete(m.sessions, key)
	conns := make([]*forwardConn, 0, len(entry.conns))
	for fc := range entry.conns {
		conns = append(conns, fc)
	}
	m.mu.Unlock()

	_ = entry.listener.Close()
	for _, fc := range conns {
		_ = fc.local.Close()
		if fc.remote != nil {
			_ = fc.remote.Close()
		}
	}
	// Opening an SSH channel can block until Relink or Backend.Close.
	// A watch retiring its sites must not keep either from running. An
	// outstanding dial will see stopped and discard the returned stream.
	if entry.scheme == "" {
		<-entry.done
	}
	return nil
}

// Close stops every active forward.
func (m *ForwardManager) Close() {
	m.mu.Lock()
	keys := make([]forwardKey, 0, len(m.sessions))
	for key := range m.sessions {
		keys = append(keys, key)
	}
	m.mu.Unlock()
	for _, key := range keys {
		_ = m.Stop(key.target, key.port)
	}
}

// Status returns a snapshot of active forwards.
func (m *ForwardManager) Status() []ForwardSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ForwardSession, 0, len(m.sessions))
	for key, entry := range m.sessions {
		out = append(out, entry.status(key))
	}
	return out
}

// Lookup returns an active forward without copying the whole status list.
func (m *ForwardManager) Lookup(target string, port int) (ForwardSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := forwardKey{target, port}
	entry := m.sessions[key]
	if entry == nil {
		return ForwardSession{}, false
	}
	return entry.status(key), true
}

func (entry *forwardEntry) status(key forwardKey) ForwardSession {
	return ForwardSession{
		Target:    key.target,
		Port:      key.port,
		LocalPort: entry.listener.Addr().(*net.TCPAddr).Port,
		Conns:     len(entry.conns),
		Scheme:    entry.scheme,
	}
}

func pipeForward(local net.Conn, remote io.ReadWriteCloser) {
	done := make(chan error, 2)
	go func() {
		_, err := io.Copy(remote, local)
		if err == nil {
			halfClose(remote)
		}
		done <- err
	}()
	go func() {
		_, err := io.Copy(local, remote)
		if err == nil {
			halfClose(local)
		}
		done <- err
	}()
	if err := <-done; err != nil {
		_ = local.Close()
		_ = remote.Close()
	}
	if err := <-done; err != nil {
		_ = local.Close()
		_ = remote.Close()
	}
}

func halfClose(v any) {
	if c, ok := v.(interface{ CloseWrite() error }); ok {
		_ = c.CloseWrite()
	}
}
